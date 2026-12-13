package app

import (
	"errors"
	"net/http"
	"time"

	"homelab/monitoring/internal/store"
)

type userResponse struct {
	Email   string `json:"email"`
	Name    string `json:"name"`
	IsAdmin bool   `json:"isAdmin"`
}

func sessionUser(session *store.Session) userResponse {
	return userResponse{Email: session.Email, Name: session.Name, IsAdmin: session.IsAdmin}
}

func (a *App) requestLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email string `json:"email"`
	}
	if err := a.decodeJSON(w, r, &body); err != nil {
		a.fail(w, r, http.StatusBadRequest, "Invalid JSON body.")
		return
	}

	email := store.NormalizeEmail(body.Email)
	if !store.ValidEmail(email) {
		a.fail(w, r, http.StatusBadRequest, "Enter a valid e-mail address.")
		return
	}

	ip := a.clientIP(r)
	if !a.ipLimiter.allow(ip) || !a.requestLimiter.allow(ip+"|"+email) {
		w.Header().Set("Retry-After", "60")
		a.fail(w, r, http.StatusTooManyRequests, "Too many attempts. Try again later.")
		return
	}

	ctx := r.Context()
	now := time.Now().UTC()

	if _, err := a.store.UserByEmail(ctx, email); errors.Is(err, store.ErrNotFound) {
		// Unknown addresses are not told apart from known ones. They only
		// become a registration request for an administrator.
		_, notify, err := a.store.UpsertRegistrationRequest(ctx, email, now)
		if err != nil {
			a.internalError(w, r, err)
			return
		}
		if notify {
			admins, err := a.store.ListAdmins(ctx)
			if err != nil {
				a.log.Error("could not list administrators", "error", err)
			}
			if err := a.mailer.NotifyRegistration(ctx, email, admins); err != nil {
				a.log.Error("could not notify administrators about a registration request", "error", err)
			}
		}
		a.jsonResponse(w, http.StatusAccepted, map[string]bool{"ok": true})
		return
	} else if err != nil {
		a.internalError(w, r, err)
		return
	}

	raw, token, err := a.store.CreateLoginToken(
		ctx, email, r.UserAgent(), ip, time.Duration(a.cfg.PendingMinutes)*time.Minute, now)
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	code, err := a.store.CreateConfirmation(
		ctx, token.ID, time.Duration(a.cfg.ConfirmMinutes)*time.Minute, now)
	if err != nil {
		a.internalError(w, r, err)
		return
	}

	a.setSessionCookie(w, raw, a.cfg.PendingMinutes*60)

	if err := a.mailer.SendLoginCode(ctx, email, code, a.cfg.ConfirmMinutes); err != nil {
		// The response stays identical so the allowlist cannot be probed by the
		// presence or absence of a delivered message.
		a.log.Error("could not send a sign-in message", "error", err)
	}

	a.jsonResponse(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (a *App) confirmLogin(w http.ResponseWriter, r *http.Request) {
	raw := a.cookieToken(r)
	if raw == "" {
		a.message(w, http.StatusBadRequest, "Open this link in the same browser",
			"For safety, the sign-in link only works in the browser that asked for it. Start again from the sign-in page.")
		return
	}

	code := r.URL.Query().Get("c")
	if code == "" || len(code) > 512 {
		a.message(w, http.StatusBadRequest, "This sign-in link is incomplete",
			"The confirmation code is missing. Request a new sign-in link.")
		return
	}

	if _, err := a.store.ConfirmLogin(
		r.Context(), raw, code, a.sessionTTL(), time.Now().UTC()); err != nil {
		var authErr *store.AuthError
		if errors.As(err, &authErr) {
			a.message(w, http.StatusBadRequest, "Could not sign in", authErr.Message)
			return
		}
		a.internalError(w, r, err)
		return
	}

	a.setSessionCookie(w, raw, a.cfg.SessionDays*24*60*60)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *App) authStatus(w http.ResponseWriter, r *http.Request) {
	if session := a.sessionFrom(r); session != nil {
		a.jsonResponse(w, http.StatusOK, struct {
			Status string       `json:"status"`
			User   userResponse `json:"user"`
		}{Status: store.StatusAuthorized, User: sessionUser(session)})
		return
	}

	raw := a.cookieToken(r)
	if raw == "" {
		a.jsonResponse(w, http.StatusOK, map[string]string{"status": "none"})
		return
	}

	token, err := a.store.LoginTokenByRaw(r.Context(), raw)
	if errors.Is(err, store.ErrNotFound) {
		a.jsonResponse(w, http.StatusOK, map[string]string{"status": "none"})
		return
	}
	if err != nil {
		a.internalError(w, r, err)
		return
	}

	switch {
	case token.Status == store.StatusRevoked:
		a.jsonResponse(w, http.StatusOK, map[string]string{"status": "revoked"})
	case !token.ExpiresAt.After(time.Now().UTC()):
		a.jsonResponse(w, http.StatusOK, map[string]string{"status": "expired"})
	default:
		a.jsonResponse(w, http.StatusOK, map[string]string{"status": token.Status})
	}
}

func (a *App) sessionInfo(w http.ResponseWriter, r *http.Request) {
	session := a.sessionFrom(r)
	if session == nil {
		a.jsonResponse(w, http.StatusUnauthorized, map[string]bool{"authenticated": false})
		return
	}
	a.jsonResponse(w, http.StatusOK, struct {
		Authenticated bool         `json:"authenticated"`
		User          userResponse `json:"user"`
	}{Authenticated: true, User: sessionUser(session)})
}

func (a *App) logout(redirect bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if raw := a.cookieToken(r); raw != "" {
			if _, err := a.store.RevokeSessionByToken(r.Context(), raw); err != nil {
				a.log.Error("could not revoke session", "error", err)
			}
		}
		a.clearSessionCookie(w)

		if redirect {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		a.jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
