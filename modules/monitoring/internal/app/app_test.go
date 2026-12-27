package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	appkit "homelab/rackview/internal/app"
	"homelab/rackview/internal/config"
	"homelab/rackview/internal/kuma"
	"homelab/rackview/internal/state"
	"homelab/rackview/internal/store"
)

type sentCode struct {
	To      string
	LoginID string
	Code    string
}

type fakeMailer struct {
	mu            sync.Mutex
	codes         []sentCode
	notifications []string
}

func (m *fakeMailer) SendLoginCode(_ context.Context, to, loginID, code string, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.codes = append(m.codes, sentCode{To: to, LoginID: loginID, Code: code})
	return nil
}

func (m *fakeMailer) NotifyRegistration(_ context.Context, email string, _ []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.notifications = append(m.notifications, email)
	return nil
}

func (m *fakeMailer) lastCode(t *testing.T, email string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for index := len(m.codes) - 1; index >= 0; index-- {
		if m.codes[index].To == email {
			return m.codes[index].Code
		}
	}
	t.Fatalf("no sign-in code for %s", email)
	return ""
}

func (m *fakeMailer) lastLoginID(t *testing.T, email string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for index := len(m.codes) - 1; index >= 0; index-- {
		if m.codes[index].To == email {
			return m.codes[index].LoginID
		}
	}
	t.Fatalf("no sign-in code for %s", email)
	return ""
}

func (m *fakeMailer) countTo(email string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, message := range m.codes {
		if message.To == email {
			count++
		}
	}
	return count
}

func (m *fakeMailer) registrationCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.notifications)
}

type testResponse struct {
	status  int
	header  http.Header
	body    []byte
	cookies []*http.Cookie
}

func (e *testEnv) do(t *testing.T, method, path string, body any, cookie *http.Cookie, headers map[string]string) testResponse {
	t.Helper()

	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		payload = bytes.NewReader(encoded)
	}

	request, err := http.NewRequest(method, e.server.URL+path, payload)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()

	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return testResponse{
		status:  response.StatusCode,
		header:  response.Header,
		body:    data,
		cookies: response.Cookies(),
	}
}

func (r testResponse) json(t *testing.T, destination any) {
	t.Helper()
	if err := json.Unmarshal(r.body, destination); err != nil {
		t.Fatalf("decode %q: %v", string(r.body), err)
	}
}

func cookieNamed(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

type fakeKuma struct {
	monitors []kuma.Monitor
	err      error
}

func (f fakeKuma) Monitors(context.Context) ([]kuma.Monitor, error) {
	return f.monitors, f.err
}

type testEnv struct {
	cfg    config.Config
	store  *store.Store
	mail   *fakeMailer
	kuma   kuma.Source
	logger *slog.Logger
	server *httptest.Server
}

func testConfig(t *testing.T, dir string, admins []string) config.Config {
	t.Helper()
	values := map[string]string{
		"MONITORING_DATA_DIR":               dir,
		"MONITORING_DB_PATH":                filepath.Join(dir, "app.db"),
		"MONITORING_SNAPSHOT_DIR":           filepath.Join(dir, "snapshots"),
		"MONITORING_PUBLIC_URL":             "http://127.0.0.1",
		"MONITORING_MAIL_MODE":              "log",
		"MONITORING_BOOTSTRAP_ADMIN_EMAILS": strings.Join(admins, ","),
	}
	cfg, err := config.Load(func(key string) string { return values[key] })
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	return cfg
}

func newTestEnv(t *testing.T, admins ...string) *testEnv {
	t.Helper()

	dir := t.TempDir()
	cfg := testConfig(t, dir, admins)

	database, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	if _, err := database.BootstrapAdmins(context.Background(), cfg.BootstrapAdminEmails, time.Now().UTC()); err != nil {
		database.Close()
		t.Fatalf("bootstrap admins: %v", err)
	}

	env := &testEnv{
		cfg:    cfg,
		store:  database,
		mail:   &fakeMailer{},
		kuma:   fakeKuma{},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	env.start(t)

	t.Cleanup(func() {
		env.server.Close()
		env.store.Close()
	})
	return env
}

func (e *testEnv) start(t *testing.T) {
	t.Helper()
	handler, err := appkit.New(e.cfg, e.store, e.mail, e.kuma, e.logger)
	if err != nil {
		t.Fatalf("build app: %v", err)
	}
	e.server = httptest.NewServer(handler)
}

func (e *testEnv) restart(t *testing.T) {
	t.Helper()
	e.server.Close()
	e.store.Close()

	database, err := store.Open(e.cfg.DBPath)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	e.store = database
	e.start(t)
}

func (e *testEnv) createUser(t *testing.T, email string, isAdmin bool) store.User {
	t.Helper()
	user, err := e.store.CreateUser(context.Background(), email, "", isAdmin, time.Now().UTC())
	if err != nil {
		t.Fatalf("create user %s: %v", email, err)
	}
	return user
}

func (e *testEnv) requestCode(t *testing.T, email string) (*http.Cookie, string) {
	t.Helper()
	response := e.do(t, "POST", "/api/auth/request", map[string]string{"email": email}, nil, nil)
	if response.status != http.StatusAccepted {
		t.Fatalf("request code for %s: status %d body %s", email, response.status, response.body)
	}
	cookie := cookieNamed(response.cookies, e.cfg.CookieName)
	if cookie == nil {
		t.Fatalf("request code for %s did not set a cookie", email)
	}
	return cookie, e.mail.lastCode(t, email)
}

func (e *testEnv) login(t *testing.T, email string) *http.Cookie {
	t.Helper()
	cookie, code := e.requestCode(t, email)
	response := e.do(t, "GET", "/auth/confirm?c="+url.QueryEscape(code), nil, cookie, nil)
	if response.status != http.StatusSeeOther {
		t.Fatalf("confirm %s: status %d body %s", email, response.status, response.body)
	}
	return cookie
}

func TestUnauthenticatedGuards(t *testing.T) {
	env := newTestEnv(t)

	if response := env.do(t, "GET", "/health", nil, nil, nil); response.status != http.StatusOK {
		t.Fatalf("health status %d", response.status)
	}

	login := env.do(t, "GET", "/login", nil, nil, nil)
	if login.status != http.StatusOK || !strings.Contains(string(login.body), "Send sign-in link") {
		t.Fatalf("unexpected login page: %d %s", login.status, login.body)
	}

	for _, path := range []string{"/", "/settings"} {
		response := env.do(t, "GET", path, nil, nil, nil)
		if response.status != http.StatusFound || response.header.Get("Location") != "/login" {
			t.Fatalf("%s: status %d location %q", path, response.status, response.header.Get("Location"))
		}
	}

	legacy := env.do(t, "GET", "/admin", nil, nil, nil)
	if legacy.status != http.StatusMovedPermanently || legacy.header.Get("Location") != "/settings" {
		t.Fatalf("/admin redirect: status %d location %q", legacy.status, legacy.header.Get("Location"))
	}

	stateResponse := env.do(t, "GET", "/api/state", nil, nil, nil)
	if stateResponse.status != http.StatusUnauthorized {
		t.Fatalf("state status %d", stateResponse.status)
	}
	var body map[string]string
	stateResponse.json(t, &body)
	if body["error"] != "Authentication required." {
		t.Fatalf("unexpected error: %v", body)
	}
}

func TestUnknownAddressBecomesRegistrationRequest(t *testing.T) {
	env := newTestEnv(t)
	const stranger = "stranger@example.com"

	response := env.do(t, "POST", "/api/auth/request", map[string]string{"email": stranger}, nil, nil)
	if response.status != http.StatusAccepted {
		t.Fatalf("status %d", response.status)
	}
	if cookieNamed(response.cookies, env.cfg.CookieName) != nil {
		t.Fatal("unknown address received a browser token")
	}
	if env.mail.countTo(stranger) != 0 {
		t.Fatal("unknown address received mail")
	}
	if env.mail.registrationCount() != 1 {
		t.Fatalf("expected one admin notification, got %d", env.mail.registrationCount())
	}
	var body struct {
		OK      bool   `json:"ok"`
		LoginID string `json:"loginId"`
	}
	response.json(t, &body)
	if !body.OK || body.LoginID == "" {
		t.Fatalf("unknown address response shape changed: %+v", body)
	}

	requests, err := env.store.ListRegistrationRequests(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 || requests[0].Email != stranger {
		t.Fatalf("unexpected registration requests: %+v", requests)
	}
}

func TestMagicLinkAuthorizesRequestingBrowser(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)

	requestCookie, code := env.requestCode(t, "admin@example.com")
	openerCookie, _ := env.requestCode(t, "admin@example.com")

	wrongCode := env.do(t, "GET", "/auth/confirm?c=wrong", nil, requestCookie, nil)
	if wrongCode.status != http.StatusBadRequest {
		t.Fatalf("wrong code status %d", wrongCode.status)
	}

	// Opening the link in another browser authorizes the requesting browser,
	// not the browser that opened the link.
	confirmed := env.do(t, "GET", "/auth/confirm?c="+url.QueryEscape(code), nil, openerCookie, nil)
	if confirmed.status != http.StatusOK || !strings.Contains(string(confirmed.body), "confirmed") {
		t.Fatalf("confirm from opener: %d %s", confirmed.status, confirmed.body)
	}

	if response := env.do(t, "GET", "/api/session", nil, openerCookie, nil); response.status != http.StatusUnauthorized {
		t.Fatalf("opener should not have a session, status %d", response.status)
	}
	sessionResponse := env.do(t, "GET", "/api/session", nil, requestCookie, nil)
	if sessionResponse.status != http.StatusOK {
		t.Fatalf("requesting browser session status %d", sessionResponse.status)
	}

	var session struct {
		Authenticated bool `json:"authenticated"`
		User          struct {
			Email   string `json:"email"`
			IsAdmin bool   `json:"isAdmin"`
		} `json:"user"`
	}
	sessionResponse.json(t, &session)
	if !session.Authenticated || session.User.Email != "admin@example.com" || !session.User.IsAdmin {
		t.Fatalf("unexpected session: %+v", session)
	}

	dashboard := env.do(t, "GET", "/", nil, requestCookie, nil)
	if dashboard.status != http.StatusOK || !strings.Contains(string(dashboard.body), `id="rack"`) {
		t.Fatalf("rack page: %d %s", dashboard.status, dashboard.body)
	}
	script := env.do(t, "GET", "/static/dashboard.js", nil, requestCookie, nil)
	if script.status != http.StatusOK {
		t.Fatalf("dashboard script: %d", script.status)
	}
}

func TestMagicLinkInRequestingBrowserRedirects(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)

	cookie, code := env.requestCode(t, "admin@example.com")
	confirmed := env.do(t, "GET", "/auth/confirm?c="+url.QueryEscape(code), nil, cookie, nil)
	if confirmed.status != http.StatusSeeOther || confirmed.header.Get("Location") != "/" {
		t.Fatalf("confirm: %d %q", confirmed.status, confirmed.header.Get("Location"))
	}
	if response := env.do(t, "GET", "/api/session", nil, cookie, nil); response.status != http.StatusOK {
		t.Fatalf("session status %d", response.status)
	}
}

func TestMagicLinkWithoutCookieStillAuthorizesRequestingBrowser(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)

	cookie, code := env.requestCode(t, "admin@example.com")
	confirmed := env.do(t, "GET", "/auth/confirm?c="+url.QueryEscape(code), nil, nil, nil)
	if confirmed.status != http.StatusOK || !strings.Contains(string(confirmed.body), "confirmed") {
		t.Fatalf("confirm without cookie: %d %s", confirmed.status, confirmed.body)
	}
	if response := env.do(t, "GET", "/api/session", nil, cookie, nil); response.status != http.StatusOK {
		t.Fatalf("requesting browser session status %d", response.status)
	}
}

func TestMagicLinkReplayIsIdempotent(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)

	cookie, code := env.requestCode(t, "admin@example.com")
	first := env.do(t, "GET", "/auth/confirm?c="+url.QueryEscape(code), nil, cookie, nil)
	if first.status != http.StatusSeeOther {
		t.Fatalf("first confirm status %d", first.status)
	}
	second := env.do(t, "GET", "/auth/confirm?c="+url.QueryEscape(code), nil, cookie, nil)
	if second.status != http.StatusSeeOther {
		t.Fatalf("replay confirm status %d", second.status)
	}
}

func TestSessionSurvivesRestart(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	cookie := env.login(t, "admin@example.com")

	if response := env.do(t, "GET", "/api/session", nil, cookie, nil); response.status != http.StatusOK {
		t.Fatalf("session before restart: %d", response.status)
	}
	env.restart(t)
	if response := env.do(t, "GET", "/api/session", nil, cookie, nil); response.status != http.StatusOK {
		t.Fatalf("session after restart: %d", response.status)
	}
}

func TestAdminApprovalOnlyAddsTheAddress(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	adminCookie := env.login(t, "admin@example.com")
	const stranger = "stranger@example.com"

	env.do(t, "POST", "/api/auth/request", map[string]string{"email": stranger}, nil, nil)

	var requests struct {
		Requests []struct {
			ID    int64  `json:"id"`
			Email string `json:"email"`
		} `json:"requests"`
	}
	env.do(t, "GET", "/api/admin/requests", nil, adminCookie, nil).json(t, &requests)
	if len(requests.Requests) != 1 || requests.Requests[0].Email != stranger {
		t.Fatalf("unexpected requests: %+v", requests)
	}

	response := env.do(t, "POST",
		"/api/admin/requests/"+itoa(requests.Requests[0].ID)+"/approve", nil, adminCookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("approve status %d body %s", response.status, response.body)
	}
	if _, err := env.store.UserByEmail(context.Background(), stranger); err != nil {
		t.Fatalf("approved address missing: %v", err)
	}
	if env.mail.countTo(stranger) != 0 {
		t.Fatal("approval signed the requester in or sent a login link")
	}

	// The address can now request a normal sign-in link.
	env.requestCode(t, stranger)
}

func TestAdminListsAndConfirmsOpenLoginRequest(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	env.createUser(t, "user@example.com", false)
	adminCookie := env.login(t, "admin@example.com")
	userCookie, _ := env.requestCode(t, "user@example.com")

	var logins struct {
		Logins []struct {
			ID    int64  `json:"id"`
			Email string `json:"email"`
		} `json:"logins"`
	}
	env.do(t, "GET", "/api/admin/logins", nil, adminCookie, nil).json(t, &logins)
	if len(logins.Logins) != 1 || logins.Logins[0].Email != "user@example.com" {
		t.Fatalf("unexpected open logins: %+v", logins)
	}

	confirmed := env.do(t, "POST",
		"/api/admin/logins/"+itoa(logins.Logins[0].ID)+"/confirm", nil, adminCookie, nil)
	if confirmed.status != http.StatusOK {
		t.Fatalf("confirm login request status %d body %s", confirmed.status, confirmed.body)
	}
	if response := env.do(t, "GET", "/api/session", nil, userCookie, nil); response.status != http.StatusOK {
		t.Fatalf("confirmed browser session status %d", response.status)
	}
}

func TestAdminConfirmationUpgradesPendingCookie(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	env.createUser(t, "user@example.com", false)
	adminCookie := env.login(t, "admin@example.com")
	userCookie, _ := env.requestCode(t, "user@example.com")

	var logins struct {
		Logins []struct {
			ID int64 `json:"id"`
		} `json:"logins"`
	}
	env.do(t, "GET", "/api/admin/logins", nil, adminCookie, nil).json(t, &logins)
	if len(logins.Logins) != 1 {
		t.Fatalf("unexpected open logins: %+v", logins)
	}

	confirmed := env.do(t, "POST",
		"/api/admin/logins/"+itoa(logins.Logins[0].ID)+"/confirm", nil, adminCookie, nil)
	if confirmed.status != http.StatusOK {
		t.Fatalf("confirm login request status %d body %s", confirmed.status, confirmed.body)
	}

	status := env.do(t, "GET", "/api/auth/status", nil, userCookie, nil)
	if status.status != http.StatusOK {
		t.Fatalf("auth status %d body %s", status.status, status.body)
	}
	var body struct {
		Status string `json:"status"`
	}
	status.json(t, &body)
	if body.Status != store.StatusAuthorized {
		t.Fatalf("unexpected auth status: %+v", body)
	}
	upgraded := cookieNamed(status.cookies, env.cfg.CookieName)
	if upgraded == nil {
		t.Fatal("authorized status did not refresh the browser cookie")
	}
	if minimum := (env.cfg.SessionDays*24*60 - 60) * 60; upgraded.MaxAge < minimum {
		t.Fatalf("cookie was not upgraded to the session lifetime: MaxAge=%d", upgraded.MaxAge)
	}
	if upgraded.Expires.Before(time.Now().Add(29 * 24 * time.Hour)) {
		t.Fatalf("cookie Expires was not upgraded: %v", upgraded.Expires)
	}
}

func TestSessionCookieSlidesWithServerSession(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	ctx := context.Background()
	now := time.Now().UTC()

	requestedAt := now.Add(-24*24*time.Hour - 5*time.Minute)
	raw, token, err := env.store.CreateLoginToken(
		ctx, "admin@example.com", "test-agent", "127.0.0.1", 60*time.Minute, requestedAt)
	if err != nil {
		t.Fatalf("create login token: %v", err)
	}
	code, err := env.store.CreateConfirmation(ctx, token.ID, 15*time.Minute, requestedAt)
	if err != nil {
		t.Fatalf("create confirmation: %v", err)
	}
	if _, err := env.store.ConfirmLogin(
		ctx, raw, code, 30*24*time.Hour, now.Add(-24*24*time.Hour)); err != nil {
		t.Fatalf("confirm login: %v", err)
	}

	cookie := &http.Cookie{Name: env.cfg.CookieName, Value: raw}
	response := env.do(t, "GET", "/api/session", nil, cookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("session status %d body %s", response.status, response.body)
	}
	refreshed := cookieNamed(response.cookies, env.cfg.CookieName)
	if refreshed == nil {
		t.Fatal("authenticated request did not refresh the browser cookie")
	}
	if minimum := (env.cfg.SessionDays*24*60 - 60) * 60; refreshed.MaxAge < minimum {
		t.Fatalf("slid cookie was not refreshed to the session lifetime: MaxAge=%d", refreshed.MaxAge)
	}
	if _, err := env.store.SessionByToken(ctx, raw, now.Add(20*24*time.Hour)); err != nil {
		t.Fatalf("session was not slid forward: %v", err)
	}
}

func TestLoginIDShownInResponseMailAndPendingLogins(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	env.createUser(t, "user@example.com", false)
	adminCookie := env.login(t, "admin@example.com")

	response := env.do(t, "POST", "/api/auth/request",
		map[string]string{"email": "user@example.com"}, nil, nil)
	if response.status != http.StatusAccepted {
		t.Fatalf("request status %d body %s", response.status, response.body)
	}
	var body struct {
		OK      bool   `json:"ok"`
		LoginID string `json:"loginId"`
	}
	response.json(t, &body)
	if !body.OK || !strings.Contains(body.LoginID, "-") {
		t.Fatalf("unexpected login ID response: %+v", body)
	}
	if mailed := env.mail.lastLoginID(t, "user@example.com"); mailed != body.LoginID {
		t.Fatalf("mail login ID %q does not match response %q", mailed, body.LoginID)
	}

	var logins struct {
		Logins []struct {
			Email   string `json:"email"`
			LoginID string `json:"login_id"`
		} `json:"logins"`
	}
	env.do(t, "GET", "/api/admin/logins", nil, adminCookie, nil).json(t, &logins)
	found := false
	for _, login := range logins.Logins {
		if login.Email == "user@example.com" {
			found = true
			if login.LoginID != body.LoginID {
				t.Fatalf("pending login ID %q does not match response %q", login.LoginID, body.LoginID)
			}
		}
	}
	if !found {
		t.Fatalf("pending login not listed: %+v", logins)
	}
}

func TestAdminRevokesOpenLoginRequest(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	env.createUser(t, "user@example.com", false)
	adminCookie := env.login(t, "admin@example.com")
	userCookie, _ := env.requestCode(t, "user@example.com")

	var logins struct {
		Logins []struct {
			ID int64 `json:"id"`
		} `json:"logins"`
	}
	env.do(t, "GET", "/api/admin/logins", nil, adminCookie, nil).json(t, &logins)
	if len(logins.Logins) != 1 {
		t.Fatalf("unexpected open logins: %+v", logins)
	}
	revoked := env.do(t, "DELETE",
		"/api/admin/logins/"+itoa(logins.Logins[0].ID), nil, adminCookie, nil)
	if revoked.status != http.StatusOK {
		t.Fatalf("revoke login request status %d body %s", revoked.status, revoked.body)
	}
	if response := env.do(t, "GET", "/api/session", nil, userCookie, nil); response.status != http.StatusUnauthorized {
		t.Fatalf("revoked browser session status %d", response.status)
	}
}

func TestNonAdminCannotOpenAdminSurfaces(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "user@example.com", false)
	cookie := env.login(t, "user@example.com")

	for _, path := range []string{"/api/admin/users", "/api/admin/logins", "/api/admin/requests", "/api/admin/sessions", "/api/admin/kuma"} {
		if response := env.do(t, "GET", path, nil, cookie, nil); response.status != http.StatusForbidden {
			t.Fatalf("%s status %d", path, response.status)
		}
	}

	page := env.do(t, "GET", "/settings", nil, cookie, nil)
	if page.status != http.StatusOK || !strings.Contains(string(page.body), "Sign out") {
		t.Fatalf("settings page: %d %s", page.status, page.body)
	}
}

func TestSettingsKumaStatusReportsErrorAndAvailability(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	adminCookie := env.login(t, "admin@example.com")

	env.kuma = fakeKuma{err: errKumaUnavailable}
	env.restart(t)
	var offline struct {
		Available bool   `json:"available"`
		URL       string `json:"url"`
		Error     string `json:"error"`
	}
	env.do(t, "GET", "/api/admin/kuma", nil, adminCookie, nil).json(t, &offline)
	if offline.Available || offline.Error == "" || offline.URL == "" {
		t.Fatalf("unexpected offline Kuma status: %+v", offline)
	}

	env.kuma = fakeKuma{monitors: []kuma.Monitor{{Name: "host/gateway1", Status: "up"}}}
	env.restart(t)
	var online struct {
		Available    bool `json:"available"`
		MonitorCount int  `json:"monitorCount"`
	}
	env.do(t, "GET", "/api/admin/kuma", nil, adminCookie, nil).json(t, &online)
	if !online.Available || online.MonitorCount != 1 {
		t.Fatalf("unexpected online Kuma status: %+v", online)
	}
}

func TestAdminUserManagementAndLockoutGuards(t *testing.T) {
	env := newTestEnv(t)
	admin := env.createUser(t, "admin@example.com", true)
	adminCookie := env.login(t, "admin@example.com")

	created := env.do(t, "POST", "/api/admin/users", map[string]any{
		"email": "extra@example.com", "name": "Extra", "isAdmin": false,
	}, adminCookie, nil)
	if created.status != http.StatusCreated {
		t.Fatalf("create user status %d body %s", created.status, created.body)
	}
	var createdBody struct {
		User struct {
			ID      int64 `json:"id"`
			IsAdmin bool  `json:"isAdmin"`
		} `json:"user"`
	}
	created.json(t, &createdBody)
	if createdBody.User.IsAdmin {
		t.Fatal("new user unexpectedly admin")
	}

	promoted := env.do(t, "PATCH", "/api/admin/users/"+itoa(createdBody.User.ID),
		map[string]bool{"isAdmin": true}, adminCookie, nil)
	if promoted.status != http.StatusOK {
		t.Fatalf("promote status %d body %s", promoted.status, promoted.body)
	}

	selfDemote := env.do(t, "PATCH", "/api/admin/users/"+itoa(admin.ID),
		map[string]bool{"isAdmin": false}, adminCookie, nil)
	if selfDemote.status != http.StatusConflict {
		t.Fatalf("self demote status %d", selfDemote.status)
	}

	selfDelete := env.do(t, "DELETE", "/api/admin/users/"+itoa(admin.ID), nil, adminCookie, nil)
	if selfDelete.status != http.StatusConflict {
		t.Fatalf("self delete status %d", selfDelete.status)
	}

	removed := env.do(t, "DELETE", "/api/admin/users/"+itoa(createdBody.User.ID), nil, adminCookie, nil)
	if removed.status != http.StatusOK {
		t.Fatalf("delete user status %d body %s", removed.status, removed.body)
	}
}

func TestAdminRevokesSession(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	env.createUser(t, "user@example.com", false)
	adminCookie := env.login(t, "admin@example.com")
	userCookie := env.login(t, "user@example.com")

	var sessions struct {
		Sessions []struct {
			ID      int64  `json:"id"`
			Email   string `json:"email"`
			Current bool   `json:"current"`
		} `json:"sessions"`
	}
	env.do(t, "GET", "/api/admin/sessions", nil, adminCookie, nil).json(t, &sessions)

	var target, currentID int64
	for _, session := range sessions.Sessions {
		if session.Email == "user@example.com" {
			target = session.ID
		}
		if session.Email == "admin@example.com" {
			if !session.Current {
				t.Fatalf("admin session was not marked current: %+v", sessions)
			}
			currentID = session.ID
		}
	}
	if target == 0 || currentID == 0 {
		t.Fatalf("sessions not listed: %+v", sessions)
	}

	if response := env.do(t, "DELETE", "/api/admin/sessions/"+itoa(currentID), nil, adminCookie, nil); response.status != http.StatusConflict {
		t.Fatalf("self revoke status %d body %s", response.status, response.body)
	}
	if response := env.do(t, "GET", "/api/session", nil, adminCookie, nil); response.status != http.StatusOK {
		t.Fatalf("admin session should survive self revoke attempt: %d", response.status)
	}

	if response := env.do(t, "DELETE", "/api/admin/sessions/"+itoa(target), nil, adminCookie, nil); response.status != http.StatusOK {
		t.Fatalf("revoke status %d body %s", response.status, response.body)
	}
	if response := env.do(t, "GET", "/api/session", nil, userCookie, nil); response.status != http.StatusUnauthorized {
		t.Fatalf("revoked session status %d", response.status)
	}
}

func TestLogoutRevokesAndClearsCookie(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	cookie := env.login(t, "admin@example.com")

	response := env.do(t, "POST", "/api/auth/logout", nil, cookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("logout status %d", response.status)
	}
	cleared := cookieNamed(response.cookies, env.cfg.CookieName)
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("cookie was not cleared: %+v", cleared)
	}
	if session := env.do(t, "GET", "/api/session", nil, cookie, nil); session.status != http.StatusUnauthorized {
		t.Fatalf("session after logout status %d", session.status)
	}

	pageLogout := env.do(t, "POST", "/logout", nil, nil, nil)
	if pageLogout.status != http.StatusSeeOther || pageLogout.header.Get("Location") != "/login" {
		t.Fatalf("page logout: %d %q", pageLogout.status, pageLogout.header.Get("Location"))
	}
}

func TestCrossOriginWritesAreRejected(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)

	response := env.do(t, "POST", "/api/auth/request", map[string]string{"email": "admin@example.com"},
		nil, map[string]string{"Origin": "https://evil.example"})
	if response.status != http.StatusForbidden {
		t.Fatalf("cross-origin status %d", response.status)
	}
}

func TestStateIncludesPublishedContracts(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	cookie := env.login(t, "admin@example.com")

	if err := os.MkdirAll(env.cfg.SnapshotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	document := `{"schemaVersion":1,"generatedAt":"2026-01-01T00:00:00Z","repos":[{"repo":"dockerhost2/immich"}]}`
	if err := os.WriteFile(filepath.Join(env.cfg.SnapshotDir, "backups.json"), []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}

	response := env.do(t, "GET", "/api/state", nil, cookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("state status %d", response.status)
	}
	var result state.State
	response.json(t, &result)
	if _, ok := result.Documents["backups"]; !ok {
		t.Fatalf("backups document missing: %+v", result)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected state errors: %+v", result.Errors)
	}
}

func TestStateFetchesRemoteBackupsContract(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	cookie := env.login(t, "admin@example.com")

	document := `{"schemaVersion":1,"checkedAt":"2026-01-01T00:00:00Z","repos":[{"repo":"dockerhost2/immich"}]}`
	backupServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backups.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(document))
	}))
	defer backupServer.Close()

	env.cfg.BackupsURL = backupServer.URL + "/backups.json"
	env.restart(t)

	response := env.do(t, "GET", "/api/state", nil, cookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("state status %d", response.status)
	}
	var result state.State
	response.json(t, &result)
	if _, ok := result.Documents["backups"]; !ok {
		t.Fatalf("remote backups document missing: %+v", result)
	}
	if len(result.Errors) != 0 {
		t.Fatalf("unexpected state errors: %+v", result.Errors)
	}

	backupServer.Close()
	response = env.do(t, "GET", "/api/state", nil, cookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("state status after failure %d", response.status)
	}
	result = state.State{}
	response.json(t, &result)
	if _, ok := result.Documents["backups"]; ok {
		t.Fatal("unavailable remote document should not be present")
	}
	if len(result.Errors) != 1 || result.Errors[0].File != "backups.json" {
		t.Fatalf("unexpected state errors after failure: %+v", result.Errors)
	}
}

func TestSignInRateLimit(t *testing.T) {
	env := newTestEnv(t, "admin@example.com")

	var statuses []int
	for attempt := 0; attempt < 6; attempt++ {
		response := env.do(t, "POST", "/api/auth/request",
			map[string]string{"email": "admin@example.com"}, nil, nil)
		statuses = append(statuses, response.status)
		if response.status == http.StatusTooManyRequests {
			if response.header.Get("Retry-After") != "60" {
				t.Fatalf("missing Retry-After: %q", response.header.Get("Retry-After"))
			}
		}
	}

	expected := []int{
		http.StatusAccepted, http.StatusAccepted, http.StatusAccepted,
		http.StatusAccepted, http.StatusAccepted, http.StatusTooManyRequests,
	}
	for index := range expected {
		if statuses[index] != expected[index] {
			t.Fatalf("statuses %v, expected %v", statuses, expected)
		}
	}
}

func itoa(value int64) string {
	return strconv.FormatInt(value, 10)
}

func TestRackJoinsDeclaredInventoryAndKuma(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	cookie := env.login(t, "admin@example.com")

	if err := os.MkdirAll(env.cfg.SnapshotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	declared := `{
	  "schemaVersion": 2,
	  "generatedAt": "2026-12-13T20:00:00Z",
	  "commit": "6454dbb",
	  "hosts": [
	    {
	      "id": "gateway1",
	      "role": "gateway",
	      "exposure": "public",
	      "managed": true,
	      "services": ["caddy", "uptime-kuma"]
	    },
	    {
	      "id": "james",
	      "role": "unmanaged",
	      "exposure": "internal",
	      "managed": false,
	      "services": ["grafana"]
	    }
	  ]
	}`
	if err := os.WriteFile(filepath.Join(env.cfg.SnapshotDir, "inventory.declared.json"), []byte(declared), 0o600); err != nil {
		t.Fatal(err)
	}

	env.kuma = fakeKuma{monitors: []kuma.Monitor{
		{Name: "host/gateway1", Status: "up"},
		{Name: "host/gateway1/caddy", Status: "down"},
		{Name: "host/james/grafana", Status: "up"},
		{Name: "backup/run/restic1", Status: "pending"},
	}}
	env.restart(t)

	response := env.do(t, "GET", "/api/rack", nil, cookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("rack status %d body %s", response.status, response.body)
	}

	var view struct {
		InventoryAvailable bool `json:"inventoryAvailable"`
		KumaAvailable      bool `json:"kumaAvailable"`
		Hosts              []struct {
			ID       string `json:"id"`
			Managed  bool   `json:"managed"`
			Section  string `json:"section"`
			Status   string `json:"status"`
			Services []struct {
				Name   string `json:"name"`
				Status string `json:"status"`
			} `json:"services"`
		} `json:"hosts"`
		OtherMonitors []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"otherMonitors"`
	}
	response.json(t, &view)

	if !view.InventoryAvailable || !view.KumaAvailable {
		t.Fatalf("unexpected availability: %+v", view)
	}
	if len(view.Hosts) != 2 {
		t.Fatalf("unexpected hosts: %+v", view.Hosts)
	}
	gateway, unmanaged := view.Hosts[0], view.Hosts[1]
	if gateway.ID != "gateway1" || gateway.Status != "up" || gateway.Section != "gateway" || !gateway.Managed {
		t.Fatalf("unexpected gateway host: %+v", gateway)
	}
	if len(gateway.Services) != 2 {
		t.Fatalf("unexpected services: %+v", gateway.Services)
	}
	if gateway.Services[0].Name != "caddy" || gateway.Services[0].Status != "down" {
		t.Fatalf("caddy light: %+v", gateway.Services[0])
	}
	if gateway.Services[1].Status != "unknown" {
		t.Fatalf("missing monitor should be unknown: %+v", gateway.Services[1])
	}
	if unmanaged.ID != "james" || unmanaged.Status != "up" || unmanaged.Section != "unmanaged" || unmanaged.Managed {
		t.Fatalf("unexpected unmanaged host: %+v", unmanaged)
	}
	if len(unmanaged.Services) != 1 || unmanaged.Services[0].Name != "grafana" || unmanaged.Services[0].Status != "up" {
		t.Fatalf("unmanaged service light: %+v", unmanaged.Services)
	}
	if len(view.OtherMonitors) != 1 || view.OtherMonitors[0].Name != "backup/run/restic1" {
		t.Fatalf("other monitors: %+v", view.OtherMonitors)
	}
}

func TestRackWithoutInventoryOrKuma(t *testing.T) {
	env := newTestEnv(t)
	env.createUser(t, "admin@example.com", true)
	cookie := env.login(t, "admin@example.com")

	env.kuma = fakeKuma{err: errKumaUnavailable}
	env.restart(t)

	response := env.do(t, "GET", "/api/rack", nil, cookie, nil)
	if response.status != http.StatusOK {
		t.Fatalf("rack status %d", response.status)
	}
	var view struct {
		InventoryAvailable bool   `json:"inventoryAvailable"`
		KumaAvailable      bool   `json:"kumaAvailable"`
		Message            string `json:"message"`
	}
	response.json(t, &view)
	if view.InventoryAvailable {
		t.Fatal("inventory should be unavailable")
	}
	if view.Message == "" {
		t.Fatal("expected an explanatory message")
	}
}

var errKumaUnavailable = errors.New("kuma unavailable")
