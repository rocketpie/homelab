package app

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"homelab/rackview/internal/store"
)

type adminUserResponse struct {
	ID        int64  `json:"id"`
	Email     string `json:"email"`
	Name      string `json:"name"`
	IsAdmin   bool   `json:"isAdmin"`
	CreatedAt string `json:"createdAt"`
}

type registrationResponse struct {
	ID              int64  `json:"id"`
	Email           string `json:"email"`
	CreatedAt       string `json:"created_at"`
	LastRequestedAt string `json:"last_requested_at"`
}

type adminSessionResponse struct {
	ID           int64  `json:"id"`
	Email        string `json:"email"`
	AuthorizedAt string `json:"authorized_at"`
	LastSeenAt   string `json:"last_seen_at"`
	UserAgent    string `json:"user_agent"`
	IP           string `json:"ip"`
	Current      bool   `json:"current"`
}

type kumaStatusResponse struct {
	Available        bool   `json:"available"`
	URL              string `json:"url"`
	Username         string `json:"username"`
	APIKeyConfigured bool   `json:"apiKeyConfigured"`
	MonitorCount     int    `json:"monitorCount,omitempty"`
	Error            string `json:"error,omitempty"`
}

type pendingLoginResponse struct {
	ID        int64  `json:"id"`
	Email     string `json:"email"`
	LoginID   string `json:"login_id"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at"`
	UserAgent string `json:"user_agent"`
	IP        string `json:"ip"`
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339)
}

func adminUser(user store.User) adminUserResponse {
	return adminUserResponse{
		ID:        user.ID,
		Email:     user.Email,
		Name:      user.Name,
		IsAdmin:   user.IsAdmin,
		CreatedAt: formatTime(user.CreatedAt),
	}
}

func idFrom(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (a *App) loadUser(w http.ResponseWriter, r *http.Request) (store.User, bool) {
	id, ok := idFrom(r)
	if !ok {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "User not found."})
		return store.User{}, false
	}
	user, err := a.store.UserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "User not found."})
		return store.User{}, false
	}
	if err != nil {
		a.internalError(w, r, err)
		return store.User{}, false
	}
	return user, true
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique constraint")
}

func (a *App) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := a.store.ListUsers(r.Context())
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	result := make([]adminUserResponse, 0, len(users))
	for _, user := range users {
		result = append(result, adminUser(user))
	}
	a.jsonResponse(w, http.StatusOK, map[string]any{"users": result})
}

func (a *App) createUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Email   string `json:"email"`
		Name    string `json:"name"`
		IsAdmin bool   `json:"isAdmin"`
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

	if _, err := a.store.UserByEmail(r.Context(), email); err == nil {
		a.jsonResponse(w, http.StatusConflict, map[string]string{"error": "That address is already on the allowlist."})
		return
	} else if !errors.Is(err, store.ErrNotFound) {
		a.internalError(w, r, err)
		return
	}

	user, err := a.store.CreateUser(
		r.Context(), email, truncateRunes(strings.TrimSpace(body.Name), 100), body.IsAdmin, time.Now().UTC())
	if isUniqueViolation(err) {
		a.jsonResponse(w, http.StatusConflict, map[string]string{"error": "That address is already on the allowlist."})
		return
	}
	if err != nil {
		a.internalError(w, r, err)
		return
	}

	a.jsonResponse(w, http.StatusCreated, map[string]any{"user": adminUser(user)})
}

func (a *App) updateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name    *string `json:"name"`
		IsAdmin *bool   `json:"isAdmin"`
	}
	if err := a.decodeJSON(w, r, &body); err != nil {
		a.fail(w, r, http.StatusBadRequest, "Invalid JSON body.")
		return
	}

	target, ok := a.loadUser(w, r)
	if !ok {
		return
	}
	session := a.sessionFrom(r)

	if body.IsAdmin != nil {
		if strings.EqualFold(target.Email, session.Email) && !*body.IsAdmin {
			a.jsonResponse(w, http.StatusConflict, map[string]string{"error": "You cannot remove your own administrator flag."})
			return
		}
		if target.IsAdmin && !*body.IsAdmin {
			admins, err := a.store.CountAdmins(r.Context())
			if err != nil {
				a.internalError(w, r, err)
				return
			}
			if admins == 1 {
				a.jsonResponse(w, http.StatusConflict, map[string]string{"error": "At least one administrator must remain."})
				return
			}
		}
	}

	var name *string
	if body.Name != nil {
		trimmed := truncateRunes(strings.TrimSpace(*body.Name), 100)
		name = &trimmed
	}

	user, err := a.store.UpdateUser(r.Context(), target.ID, name, body.IsAdmin)
	if errors.Is(err, store.ErrNotFound) {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "User not found."})
		return
	}
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	a.jsonResponse(w, http.StatusOK, map[string]any{"user": adminUser(user)})
}

func (a *App) deleteUser(w http.ResponseWriter, r *http.Request) {
	target, ok := a.loadUser(w, r)
	if !ok {
		return
	}
	session := a.sessionFrom(r)

	if strings.EqualFold(target.Email, session.Email) {
		a.jsonResponse(w, http.StatusConflict, map[string]string{"error": "You cannot remove your own account."})
		return
	}
	if target.IsAdmin {
		admins, err := a.store.CountAdmins(r.Context())
		if err != nil {
			a.internalError(w, r, err)
			return
		}
		if admins == 1 {
			a.jsonResponse(w, http.StatusConflict, map[string]string{"error": "At least one administrator must remain."})
			return
		}
	}

	if err := a.store.DeleteUser(r.Context(), target.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "User not found."})
			return
		}
		a.internalError(w, r, err)
		return
	}
	if _, err := a.store.RevokeSessionsForEmail(r.Context(), target.Email); err != nil {
		a.log.Error("could not revoke sessions for removed user", "error", err)
	}

	a.jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) listRequests(w http.ResponseWriter, r *http.Request) {
	requests, err := a.store.ListRegistrationRequests(r.Context())
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	result := make([]registrationResponse, 0, len(requests))
	for _, request := range requests {
		result = append(result, registrationResponse{
			ID:              request.ID,
			Email:           request.Email,
			CreatedAt:       formatTime(request.CreatedAt),
			LastRequestedAt: formatTime(request.LastRequestedAt),
		})
	}
	a.jsonResponse(w, http.StatusOK, map[string]any{"requests": result})
}

func (a *App) approveRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(r)
	if !ok {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Registration request not found."})
		return
	}

	request, err := a.store.RegistrationRequest(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Registration request not found."})
		return
	}
	if err != nil {
		a.internalError(w, r, err)
		return
	}

	user, err := a.store.UserByEmail(r.Context(), request.Email)
	if errors.Is(err, store.ErrNotFound) {
		user, err = a.store.CreateUser(r.Context(), request.Email, "", false, time.Now().UTC())
	}
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	if err := a.store.DeleteRegistrationRequest(r.Context(), request.ID); err != nil {
		a.log.Error("could not delete approved registration request", "error", err)
	}

	// Approval adds the address to the allowlist. The requester still has to
	// prove mailbox ownership through a normal sign-in link.
	a.jsonResponse(w, http.StatusOK, map[string]any{"user": adminUser(user)})
}

func (a *App) rejectRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(r)
	if !ok {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Registration request not found."})
		return
	}
	if err := a.store.DeleteRegistrationRequest(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Registration request not found."})
			return
		}
		a.internalError(w, r, err)
		return
	}
	a.jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) listLoginRequests(w http.ResponseWriter, r *http.Request) {
	logins, err := a.store.ListPendingLogins(r.Context(), time.Now().UTC())
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	result := make([]pendingLoginResponse, 0, len(logins))
	for _, login := range logins {
		result = append(result, pendingLoginResponse{
			ID:        login.ID,
			Email:     login.Email,
			LoginID:   login.LoginID,
			CreatedAt: formatTime(login.CreatedAt),
			ExpiresAt: formatTime(login.ExpiresAt),
			UserAgent: login.UserAgent,
			IP:        login.IP,
		})
	}
	a.jsonResponse(w, http.StatusOK, map[string]any{"logins": result})
}

func (a *App) confirmLoginRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(r)
	if !ok {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Login request not found."})
		return
	}
	confirmed, err := a.store.ConfirmPendingLogin(r.Context(), id, a.sessionTTL(), time.Now().UTC())
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	if !confirmed {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Login request not found."})
		return
	}
	a.jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) revokeLoginRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(r)
	if !ok {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Login request not found."})
		return
	}
	revoked, err := a.store.RevokePendingLogin(r.Context(), id)
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	if !revoked {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Login request not found."})
		return
	}
	a.jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *App) kumaStatus(w http.ResponseWriter, r *http.Request) {
	result := kumaStatusResponse{
		URL:              a.cfg.KumaURL,
		Username:         a.cfg.KumaUsername,
		APIKeyConfigured: a.cfg.KumaAPIKey != "",
	}
	if a.kuma != nil {
		monitors, err := a.kuma.Monitors(r.Context())
		if err != nil {
			result.Error = err.Error()
		} else {
			result.Available = true
			result.MonitorCount = len(monitors)
		}
	}
	a.jsonResponse(w, http.StatusOK, result)
}

func (a *App) listSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := a.store.ListSessions(r.Context(), time.Now().UTC())
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	current := a.sessionFrom(r)
	result := make([]adminSessionResponse, 0, len(sessions))
	for _, session := range sessions {
		lastSeen := ""
		if session.LastSeenAt != nil {
			lastSeen = formatTime(*session.LastSeenAt)
		}
		result = append(result, adminSessionResponse{
			ID:           session.ID,
			Email:        session.Email,
			AuthorizedAt: formatTime(session.AuthorizedAt),
			LastSeenAt:   lastSeen,
			UserAgent:    session.UserAgent,
			IP:           session.IP,
			Current:      current != nil && current.ID == session.ID,
		})
	}
	a.jsonResponse(w, http.StatusOK, map[string]any{"sessions": result})
}

func (a *App) revokeSession(w http.ResponseWriter, r *http.Request) {
	id, ok := idFrom(r)
	if !ok {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Session not found."})
		return
	}
	if current := a.sessionFrom(r); current != nil && current.ID == id {
		a.jsonResponse(w, http.StatusConflict, map[string]string{"error": "You cannot revoke your current session. Sign out instead."})
		return
	}
	revoked, err := a.store.RevokeSessionByID(r.Context(), id)
	if err != nil {
		a.internalError(w, r, err)
		return
	}
	if !revoked {
		a.jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Session not found."})
		return
	}
	a.jsonResponse(w, http.StatusOK, map[string]bool{"ok": true})
}
