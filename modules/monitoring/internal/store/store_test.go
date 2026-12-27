package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	database, err := Open(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

func testUser(t *testing.T, database *Store, now time.Time) User {
	t.Helper()
	user, err := database.CreateUser(context.Background(), "admin@example.com", "", true, now)
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func newLogin(t *testing.T, database *Store, email string, now time.Time) (string, string, LoginToken) {
	t.Helper()
	raw, token, err := database.CreateLoginToken(context.Background(), email, "test-agent", "127.0.0.1", time.Hour, now)
	if err != nil {
		t.Fatalf("create login token: %v", err)
	}
	code, err := database.CreateConfirmation(context.Background(), token.ID, 15*time.Minute, now)
	if err != nil {
		t.Fatalf("create confirmation: %v", err)
	}
	return raw, code, token
}

func requireAuthError(t *testing.T, err error) {
	t.Helper()
	var authErr *AuthError
	if !errors.As(err, &authErr) {
		t.Fatalf("expected AuthError, got %v", err)
	}
}

func TestConfirmLoginFlow(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)
	raw, code, _ := newLogin(t, database, "admin@example.com", now)

	if _, err := database.ConfirmLogin(ctx, raw, "wrong-code", 30*24*time.Hour, now.Add(time.Minute)); err == nil {
		t.Fatal("wrong code was accepted")
	} else {
		requireAuthError(t, err)
	}

	confirmed, err := database.ConfirmLogin(ctx, raw, code, 30*24*time.Hour, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("confirm login: %v", err)
	}
	if confirmed.AlreadyAuthorized || !confirmed.OpenerMatches {
		t.Fatalf("unexpected confirmation result: %+v", confirmed)
	}

	session, err := database.SessionByToken(ctx, raw, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	if session.Email != "admin@example.com" || !session.IsAdmin {
		t.Fatalf("unexpected session: %+v", session)
	}

	replayed, err := database.ConfirmLogin(ctx, raw, code, 30*24*time.Hour, now.Add(2*time.Minute))
	if err != nil || !replayed.AlreadyAuthorized || !replayed.OpenerMatches {
		t.Fatalf("replayed confirmation: %+v err=%v", replayed, err)
	}
}

func TestConfirmationAuthorizesRequestingBrowserNotOpener(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)
	requestingRaw, requestingCode, _ := newLogin(t, database, "admin@example.com", now)
	openerRaw, _, _ := newLogin(t, database, "admin@example.com", now.Add(time.Minute))

	result, err := database.ConfirmLogin(
		ctx, openerRaw, requestingCode, 30*24*time.Hour, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("confirm from another browser: %v", err)
	}
	if result.OpenerMatches || result.AlreadyAuthorized {
		t.Fatalf("opener should not be matched or authorized: %+v", result)
	}

	if _, err := database.SessionByToken(ctx, requestingRaw, now.Add(2*time.Minute)); err != nil {
		t.Fatalf("requesting browser should be authorized: %v", err)
	}
	if _, err := database.SessionByToken(ctx, openerRaw, now.Add(2*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("opener browser should not have a session, got %v", err)
	}
	openerToken, err := database.LoginTokenByRaw(ctx, openerRaw)
	if err != nil {
		t.Fatalf("load opener token: %v", err)
	}
	if openerToken.Status != StatusPending {
		t.Fatalf("opener token should remain pending, got %q", openerToken.Status)
	}

	replayed, err := database.ConfirmLogin(
		ctx, openerRaw, requestingCode, 30*24*time.Hour, now.Add(3*time.Minute))
	if err != nil || !replayed.AlreadyAuthorized || replayed.OpenerMatches {
		t.Fatalf("replayed confirmation from opener: %+v err=%v", replayed, err)
	}
}

func TestAdminConfirmsPendingLoginRequest(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)
	raw, _, token := newLogin(t, database, "admin@example.com", now)

	pending, err := database.ListPendingLogins(ctx, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("list pending logins: %v", err)
	}
	if len(pending) != 1 || pending[0].ID != token.ID {
		t.Fatalf("unexpected pending logins: %+v", pending)
	}

	confirmed, err := database.ConfirmPendingLogin(ctx, token.ID, 30*24*time.Hour, now.Add(time.Minute))
	if err != nil || !confirmed {
		t.Fatalf("confirm pending login: confirmed=%v err=%v", confirmed, err)
	}
	if _, err := database.SessionByToken(ctx, raw, now.Add(time.Minute)); err != nil {
		t.Fatalf("confirmed browser should have a session: %v", err)
	}
	pending, err = database.ListPendingLogins(ctx, now.Add(time.Minute))
	if err != nil || len(pending) != 0 {
		t.Fatalf("confirmed request still pending: %+v err=%v", pending, err)
	}
}

func TestAdminRevokesPendingLoginRequest(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)
	raw, _, token := newLogin(t, database, "admin@example.com", now)

	revoked, err := database.RevokePendingLogin(ctx, token.ID)
	if err != nil || !revoked {
		t.Fatalf("revoke pending login: revoked=%v err=%v", revoked, err)
	}
	current, err := database.LoginTokenByRaw(ctx, raw)
	if err != nil || current.Status != StatusRevoked {
		t.Fatalf("token after revoke: %+v err=%v", current, err)
	}
}

func TestLoginAndConfirmationExpiry(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)

	raw, code, _ := newLogin(t, database, "admin@example.com", now)
	if _, err := database.ConfirmLogin(ctx, raw, code, 30*24*time.Hour, now.Add(16*time.Minute)); err == nil {
		t.Fatal("expired confirmation code was accepted")
	} else {
		requireAuthError(t, err)
	}

	raw, code, _ = newLogin(t, database, "admin@example.com", now)
	if _, err := database.ConfirmLogin(ctx, raw, code, 30*24*time.Hour, now.Add(61*time.Minute)); err == nil {
		t.Fatal("expired login token was accepted")
	} else {
		requireAuthError(t, err)
	}
}

func TestSessionExpirySlidesOnTouch(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)
	raw, code, token := newLogin(t, database, "admin@example.com", now)

	if _, err := database.ConfirmLogin(ctx, raw, code, 30*24*time.Hour, now); err != nil {
		t.Fatalf("confirm: %v", err)
	}
	if _, err := database.SessionByToken(ctx, raw, now.Add(31*24*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session should be expired, got %v", err)
	}

	// At day 24 there are six days left, so touching extends to day 54.
	if err := database.TouchSession(ctx, token.ID, now.Add(24*24*time.Hour), 30*24*time.Hour); err != nil {
		t.Fatalf("touch: %v", err)
	}
	if _, err := database.SessionByToken(ctx, raw, now.Add(40*24*time.Hour)); err != nil {
		t.Fatalf("session should have been extended: %v", err)
	}
}

func TestOnlyHashesAreStored(t *testing.T) {
	database := testStore(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)
	raw, code, token := newLogin(t, database, "admin@example.com", now)

	var storedTokenHash, storedCodeHash string
	if err := database.db.QueryRow(
		`SELECT token_hash FROM login_tokens WHERE id = ?`, token.ID).Scan(&storedTokenHash); err != nil {
		t.Fatalf("read token hash: %v", err)
	}
	if err := database.db.QueryRow(
		`SELECT code_hash FROM login_confirmations WHERE login_token_id = ?`, token.ID).Scan(&storedCodeHash); err != nil {
		t.Fatalf("read code hash: %v", err)
	}

	if storedTokenHash == raw || storedCodeHash == code {
		t.Fatal("raw token or code was stored")
	}
	if storedTokenHash != HashToken(raw) || storedCodeHash != HashToken(code) {
		t.Fatal("stored hashes do not match SHA-256 of the raw values")
	}
}

func TestDeletingUserInvalidatesSession(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	user := testUser(t, database, now)
	raw, code, _ := newLogin(t, database, user.Email, now)
	if _, err := database.ConfirmLogin(ctx, raw, code, 30*24*time.Hour, now); err != nil {
		t.Fatalf("confirm: %v", err)
	}

	if err := database.DeleteUser(ctx, user.ID); err != nil {
		t.Fatalf("delete user: %v", err)
	}
	if _, err := database.SessionByToken(ctx, raw, now.Add(time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("session should be invalid after user deletion, got %v", err)
	}
}

func TestRegistrationRequestNotificationIsThrottled(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	if _, notify, err := database.UpsertRegistrationRequest(ctx, "new@example.com", now); err != nil || !notify {
		t.Fatalf("first request: notify=%v err=%v", notify, err)
	}
	if _, notify, err := database.UpsertRegistrationRequest(ctx, "new@example.com", now.Add(time.Minute)); err != nil || notify {
		t.Fatalf("repeat request: notify=%v err=%v", notify, err)
	}
	if _, notify, err := database.UpsertRegistrationRequest(ctx, "new@example.com", now.Add(61*time.Minute)); err != nil || !notify {
		t.Fatalf("later request: notify=%v err=%v", notify, err)
	}
}

func TestCleanupExpired(t *testing.T) {
	database := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	testUser(t, database, now)
	if _, _, err := database.CreateLoginToken(ctx, "admin@example.com", "", "", time.Minute, now); err != nil {
		t.Fatalf("create token: %v", err)
	}

	result, err := database.CleanupExpired(ctx, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if result.Pending != 1 {
		t.Fatalf("expected one pending login removed, got %+v", result)
	}
}

func TestOpenRejectsUnknownSchemaVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	database, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := database.db.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatalf("set version: %v", err)
	}
	database.Close()

	if _, err := Open(path); err == nil {
		t.Fatal("expected an unsupported schema version error")
	}
}
