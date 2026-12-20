package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"homelab/rackview/internal/config"
	"homelab/rackview/internal/inventory"
	"homelab/rackview/internal/kuma"
	"homelab/rackview/internal/mailer"
	"homelab/rackview/internal/rack"
	"homelab/rackview/internal/state"
	"homelab/rackview/internal/store"
	"homelab/rackview/internal/web"
)

const (
	rateLimitWindow = 15 * time.Minute
	touchInterval   = 5 * time.Minute
	maxRequestBody  = 16 << 10
)

type sessionContextKey struct{}

type App struct {
	cfg    config.Config
	store  *store.Store
	mailer mailer.Mailer
	kuma   kuma.Source
	log    *slog.Logger

	pages map[string][]byte

	requestLimiter *limiter
	ipLimiter      *limiter
}

func New(cfg config.Config, st *store.Store, m mailer.Mailer, kumaSource kuma.Source, logger *slog.Logger) (http.Handler, error) {
	staticFS, err := web.Static()
	if err != nil {
		return nil, err
	}

	pages := make(map[string][]byte, 3)
	for _, name := range []string{"login.html", "dashboard.html", "admin.html"} {
		page, err := web.Page(name)
		if err != nil {
			return nil, err
		}
		pages[name] = page
	}

	app := &App{
		cfg:            cfg,
		store:          st,
		mailer:         m,
		kuma:           kumaSource,
		log:            logger,
		pages:          pages,
		requestLimiter: newLimiter(5, rateLimitWindow),
		ipLimiter:      newLimiter(30, rateLimitWindow),
	}

	mux := http.NewServeMux()

	static := http.StripPrefix("/static/", http.FileServerFS(staticFS))
	mux.Handle("GET /static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// No directory listings; only the named assets are served.
		if strings.HasSuffix(r.URL.Path, "/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=300")
		static.ServeHTTP(w, r)
	}))

	mux.HandleFunc("GET /login", app.loginPage)
	mux.HandleFunc("POST /api/auth/request", app.withSameOrigin(app.requestLogin))
	mux.HandleFunc("GET /auth/confirm", app.confirmLogin)
	mux.HandleFunc("GET /api/auth/status", app.authStatus)
	mux.HandleFunc("GET /api/session", app.sessionInfo)
	mux.HandleFunc("POST /api/auth/logout", app.withSameOrigin(app.logout(false)))
	mux.HandleFunc("POST /logout", app.withSameOrigin(app.logout(true)))

	mux.HandleFunc("GET /{$}", app.requirePageSession(app.dashboardPage))
	mux.HandleFunc("GET /settings", app.requirePageSession(app.settingsPage))
	mux.HandleFunc("GET /admin", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/settings", http.StatusMovedPermanently)
	})
	mux.HandleFunc("GET /health", app.health)
	mux.HandleFunc("GET /api/state", app.requireAPISession(app.apiState))
	mux.HandleFunc("GET /api/rack", app.requireAPISession(app.apiRack))

	mux.HandleFunc("GET /api/admin/users", app.requireAdminAPI(app.listUsers))
	mux.HandleFunc("POST /api/admin/users", app.requireAdminAPI(app.withSameOrigin(app.createUser)))
	mux.HandleFunc("PATCH /api/admin/users/{id}", app.requireAdminAPI(app.withSameOrigin(app.updateUser)))
	mux.HandleFunc("DELETE /api/admin/users/{id}", app.requireAdminAPI(app.withSameOrigin(app.deleteUser)))

	mux.HandleFunc("GET /api/admin/requests", app.requireAdminAPI(app.listRequests))
	mux.HandleFunc("POST /api/admin/requests/{id}/approve", app.requireAdminAPI(app.withSameOrigin(app.approveRequest)))
	mux.HandleFunc("DELETE /api/admin/requests/{id}", app.requireAdminAPI(app.withSameOrigin(app.rejectRequest)))

	mux.HandleFunc("GET /api/admin/logins", app.requireAdminAPI(app.listLoginRequests))
	mux.HandleFunc("POST /api/admin/logins/{id}/confirm", app.requireAdminAPI(app.withSameOrigin(app.confirmLoginRequest)))
	mux.HandleFunc("DELETE /api/admin/logins/{id}", app.requireAdminAPI(app.withSameOrigin(app.revokeLoginRequest)))

	mux.HandleFunc("GET /api/admin/sessions", app.requireAdminAPI(app.listSessions))
	mux.HandleFunc("DELETE /api/admin/sessions/{id}", app.requireAdminAPI(app.withSameOrigin(app.revokeSession)))

	mux.HandleFunc("GET /api/admin/kuma", app.requireAdminAPI(app.kumaStatus))

	mux.HandleFunc("/", app.notFound)

	handler := app.recoverPanic(app.securityHeaders(app.withSession(mux)))
	return handler, nil
}

//
// Middleware
//

func (a *App) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				a.log.Error("panic while serving request", "method", r.Method, "path", r.URL.Path, "panic", recovered)
				a.fail(w, r, http.StatusInternalServerError, "Internal server error.")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (a *App) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		if !strings.HasPrefix(r.URL.Path, "/static/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) withSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/static/") {
			next.ServeHTTP(w, r)
			return
		}

		raw := a.cookieToken(r)
		if raw != "" {
			now := time.Now().UTC()
			session, err := a.store.SessionByToken(r.Context(), raw, now)
			if err == nil {
				if session.LastSeenAt.IsZero() || now.Sub(session.LastSeenAt) > touchInterval {
					if err := a.store.TouchSession(r.Context(), session.ID, now, a.sessionTTL()); err != nil {
						a.log.Warn("could not touch session", "error", err)
					} else if session.ExpiresAt.Before(now.Add(store.SessionRenewWindow)) {
						session.ExpiresAt = now.Add(a.sessionTTL())
					}
				}

				// Keep the browser cookie in step with the server session. This
				// upgrades a pending cookie after out-of-band confirmation and
				// carries sliding renewals forward.
				if r.URL.Path != "/api/auth/logout" && r.URL.Path != "/logout" {
					maxAge := int(session.ExpiresAt.Sub(now) / time.Second)
					if maxAge < 1 {
						maxAge = 1
					}
					a.setSessionCookie(w, raw, maxAge)
				}

				ctx := context.WithValue(r.Context(), sessionContextKey{}, &session)
				r = r.WithContext(ctx)
			} else if !errors.Is(err, store.ErrNotFound) {
				a.log.Warn("could not load session", "error", err)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) withSameOrigin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.sameOrigin(r) {
			a.fail(w, r, http.StatusForbidden, "This request did not come from the monitoring page.")
			return
		}
		next(w, r)
	}
}

func (a *App) requireAPISession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.sessionFrom(r) == nil {
			a.jsonResponse(w, http.StatusUnauthorized, map[string]string{"error": "Authentication required."})
			return
		}
		next(w, r)
	}
}

func (a *App) requireAdminAPI(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		session := a.sessionFrom(r)
		if session == nil {
			a.jsonResponse(w, http.StatusUnauthorized, map[string]string{"error": "Authentication required."})
			return
		}
		if !session.IsAdmin {
			a.jsonResponse(w, http.StatusForbidden, map[string]string{"error": "Administrator access required."})
			return
		}
		next(w, r)
	}
}

func (a *App) requirePageSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.sessionFrom(r) == nil {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		next(w, r)
	}
}

//
// Pages and common routes
//

func (a *App) loginPage(w http.ResponseWriter, r *http.Request) {
	if a.sessionFrom(r) != nil {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	a.page(w, http.StatusOK, "login.html")
}

func (a *App) dashboardPage(w http.ResponseWriter, r *http.Request) {
	a.page(w, http.StatusOK, "dashboard.html")
}

func (a *App) settingsPage(w http.ResponseWriter, r *http.Request) {
	a.page(w, http.StatusOK, "admin.html")
}

func (a *App) health(w http.ResponseWriter, r *http.Request) {
	if err := a.store.Ping(r.Context()); err != nil {
		a.jsonResponse(w, http.StatusServiceUnavailable, map[string]bool{"ok": false})
		return
	}
	a.jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) apiState(w http.ResponseWriter, r *http.Request) {
	a.jsonResponse(w, http.StatusOK, a.readState(r.Context(), time.Now()))
}

func (a *App) apiRack(w http.ResponseWriter, r *http.Request) {
	current := a.readState(r.Context(), time.Now())
	declared, err := inventory.Parse(current.Documents["inventoryDeclared"])
	if err != nil {
		a.jsonResponse(w, http.StatusOK, rack.Unavailable(
			"The declared inventory has not been generated yet. Run add_monitoring."))
		return
	}

	monitors := []kuma.Monitor{}
	kumaAvailable := false
	if a.kuma != nil {
		fetched, err := a.kuma.Monitors(r.Context())
		if err != nil {
			a.log.Warn("kuma metrics unavailable", "error", err)
		} else {
			monitors = fetched
			kumaAvailable = true
		}
	}

	view := rack.Build(declared, monitors, kumaAvailable)
	a.jsonResponse(w, http.StatusOK, view)
}

func (a *App) notFound(w http.ResponseWriter, r *http.Request) {
	a.fail(w, r, http.StatusNotFound, "That page does not exist.")
}

//
// Response helpers
//

func (a *App) readState(ctx context.Context, now time.Time) state.State {
	return state.ReadWithBackupsURL(ctx, a.cfg.SnapshotDir, a.cfg.BackupsURL, nil, now)
}

func (a *App) jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (a *App) page(w http.ResponseWriter, status int, name string) {
	body, ok := a.pages[name]
	if !ok {
		a.message(w, http.StatusInternalServerError, "Internal server error", "The page is not available.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (a *App) message(w http.ResponseWriter, status int, title, text string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_ = web.RenderMessage(w, title, text)
}

func (a *App) fail(w http.ResponseWriter, r *http.Request, status int, text string) {
	if isAPI(r) {
		a.jsonResponse(w, status, map[string]string{"error": text})
		return
	}
	a.message(w, status, "Request failed", text)
}

func (a *App) internalError(w http.ResponseWriter, r *http.Request, err error) {
	a.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "error", err)
	a.fail(w, r, http.StatusInternalServerError, "Internal server error.")
}

func isAPI(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/")
}

//
// Request helpers
//

func (a *App) sessionFrom(r *http.Request) *store.Session {
	session, _ := r.Context().Value(sessionContextKey{}).(*store.Session)
	return session
}

func (a *App) cookieToken(r *http.Request) string {
	cookie, err := r.Cookie(a.cfg.CookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (a *App) setSessionCookie(w http.ResponseWriter, raw string, maxAgeSeconds int) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.cfg.CookieName,
		Value:    raw,
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAgeSeconds,
		Expires:  time.Now().UTC().Add(time.Duration(maxAgeSeconds) * time.Second),
	})
}

func (a *App) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     a.cfg.CookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   a.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

func (a *App) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// Non-browser clients (curl) send no Origin. Mutating routes still
		// require an authenticated cookie.
		return true
	}

	parsed, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if parsed.Scheme == a.cfg.PublicURL.Scheme && parsed.Host == a.cfg.PublicURL.Host {
		return true
	}
	return parsed.Host != "" && parsed.Host == r.Host
}

func (a *App) sessionTTL() time.Duration {
	return time.Duration(a.cfg.SessionDays) * 24 * time.Hour
}

func (a *App) clientIP(r *http.Request) string {
	if a.cfg.TrustProxy {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			if first := strings.TrimSpace(strings.Split(forwarded, ",")[0]); first != "" {
				return first
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (a *App) decodeJSON(w http.ResponseWriter, r *http.Request, destination any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	return json.NewDecoder(r.Body).Decode(destination)
}

func truncateRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
