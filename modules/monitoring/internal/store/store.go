package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"homelab/rackview/internal/loginid"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

const (
	SchemaVersion = 1

	StatusPending    = "pending"
	StatusAuthorized = "authorized"
	StatusRevoked    = "revoked"

	SessionRenewWindow = 7 * 24 * time.Hour
	RegistrationNotify = time.Hour
)

var (
	ErrNotFound = errors.New("not found")

	emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
)

// AuthError is safe to show to the browser.
type AuthError struct {
	Message string
}

func (e *AuthError) Error() string { return e.Message }

type User struct {
	ID        int64
	Email     string
	Name      string
	IsAdmin   bool
	CreatedAt time.Time
}

type RegistrationRequest struct {
	ID              int64
	Email           string
	CreatedAt       time.Time
	LastRequestedAt time.Time
}

type LoginToken struct {
	ID        int64
	Email     string
	Status    string
	ExpiresAt time.Time
}

// Session is the authenticated view of an authorized login token.
type Session struct {
	ID         int64
	Email      string
	Name       string
	IsAdmin    bool
	ExpiresAt  time.Time
	LastSeenAt time.Time
}

type SessionInfo struct {
	ID           int64
	Email        string
	AuthorizedAt time.Time
	LastSeenAt   *time.Time
	UserAgent    string
	IP           string
}

type CleanupResult struct {
	Pending  int64
	Sessions int64
	Requests int64
}

type Store struct {
	db *sql.DB
}

// Open creates the parent directory, opens SQLite, applies the embedded schema,
// and rejects an unknown schema version.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("database path is required")
	}

	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}

	dsn := path
	if !strings.HasPrefix(path, "file:") {
		dsn = "file:" + path
	}
	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	dsn += separator + "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	for _, pragma := range []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("apply %q: %w", pragma, err)
		}
	}
	if path != ":memory:" {
		var mode string
		if err := db.QueryRow("PRAGMA journal_mode = WAL").Scan(&mode); err != nil {
			db.Close()
			return nil, fmt.Errorf("enable WAL: %w", err)
		}
	}

	for _, statement := range strings.Split(schemaSQL, ";") {
		if statement = strings.TrimSpace(statement); statement == "" {
			continue
		}
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			return nil, fmt.Errorf("apply schema: %w", err)
		}
	}

	var version int
	if err := db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		db.Close()
		return nil, fmt.Errorf("read schema version: %w", err)
	}
	if version != 0 && version != SchemaVersion {
		db.Close()
		return nil, fmt.Errorf("unsupported database schema version %d", version)
	}
	if version == 0 {
		if _, err := db.Exec(fmt.Sprintf("PRAGMA user_version = %d", SchemaVersion)); err != nil {
			db.Close()
			return nil, fmt.Errorf("set schema version: %w", err)
		}
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

//
// Identity helpers
//

func NormalizeEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func ValidEmail(value string) bool {
	return len(value) > 3 && len(value) <= 254 && emailPattern.MatchString(value)
}

func HashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func RandomToken() (string, error) {
	buffer := make([]byte, 32) // 256 bits
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

//
// Users
//

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx,
		`SELECT id, email, name, is_admin, created_at FROM users WHERE email = ?`,
		NormalizeEmail(email)))
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(s.db.QueryRowContext(ctx,
		`SELECT id, email, name, is_admin, created_at FROM users WHERE id = ?`, id))
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, name, is_admin, created_at FROM users ORDER BY email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

func (s *Store) ListAdmins(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT email FROM users WHERE is_admin = 1 ORDER BY email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var emails []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		emails = append(emails, email)
	}
	return emails, rows.Err()
}

func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE is_admin = 1`).Scan(&count)
	return count, err
}

func (s *Store) CreateUser(ctx context.Context, email, name string, isAdmin bool, now time.Time) (User, error) {
	email = NormalizeEmail(email)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO users (email, name, is_admin, created_at) VALUES (?, ?, ?, ?)`,
		email, nullString(name), boolInt(isAdmin), now.UTC().UnixMilli())
	if err != nil {
		return User{}, err
	}
	return s.UserByEmail(ctx, email)
}

// UpdateUser applies only the fields that are non-nil. An empty name clears the
// display name.
func (s *Store) UpdateUser(ctx context.Context, id int64, name *string, isAdmin *bool) (User, error) {
	if name != nil {
		result, err := s.db.ExecContext(ctx,
			`UPDATE users SET name = ? WHERE id = ?`, nullString(*name), id)
		if err != nil {
			return User{}, err
		}
		if affected, _ := result.RowsAffected(); affected == 0 {
			return User{}, ErrNotFound
		}
	}
	if isAdmin != nil {
		result, err := s.db.ExecContext(ctx,
			`UPDATE users SET is_admin = ? WHERE id = ?`, boolInt(*isAdmin), id)
		if err != nil {
			return User{}, err
		}
		if affected, _ := result.RowsAffected(); affected == 0 {
			return User{}, ErrNotFound
		}
	}
	return s.UserByID(ctx, id)
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

// BootstrapAdmins only creates missing administrators on a fresh installation.
// The database remains the allowlist after that.
func (s *Store) BootstrapAdmins(ctx context.Context, emails []string, now time.Time) (int, error) {
	created := 0
	for _, email := range emails {
		email = NormalizeEmail(email)
		if !ValidEmail(email) {
			continue
		}
		if _, err := s.UserByEmail(ctx, email); err == nil {
			continue
		} else if !errors.Is(err, ErrNotFound) {
			return created, err
		}
		if _, err := s.CreateUser(ctx, email, "", true, now); err != nil {
			return created, err
		}
		created++
	}
	return created, nil
}

//
// Registration requests
//

// UpsertRegistrationRequest records an unknown address and reports whether
// admins should be notified. Repeated attempts within an hour stay quiet.
func (s *Store) UpsertRegistrationRequest(ctx context.Context, email string, now time.Time) (RegistrationRequest, bool, error) {
	email = NormalizeEmail(email)
	nowMillis := now.UTC().UnixMilli()

	var lastRequestedAt int64
	err := s.db.QueryRowContext(ctx,
		`SELECT last_requested_at FROM registration_requests WHERE email = ?`,
		email).Scan(&lastRequestedAt)

	notify := true
	switch {
	case err == nil:
		notify = now.Sub(time.UnixMilli(lastRequestedAt)) >= RegistrationNotify
	case errors.Is(err, sql.ErrNoRows):
		// First request for this address.
	default:
		return RegistrationRequest{}, false, err
	}

	// Upsert instead of insert-then-update so two concurrent first requests for
	// the same address cannot turn into a unique-constraint error.
	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO registration_requests (email, created_at, last_requested_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT (email) DO UPDATE SET last_requested_at = excluded.last_requested_at`,
		email, nowMillis, nowMillis); err != nil {
		return RegistrationRequest{}, false, err
	}

	request, err := s.registrationByEmail(ctx, email)
	return request, notify, err
}

func (s *Store) registrationByEmail(ctx context.Context, email string) (RegistrationRequest, error) {
	return scanRegistration(s.db.QueryRowContext(ctx,
		`SELECT id, email, created_at, last_requested_at FROM registration_requests WHERE email = ?`,
		email))
}

func (s *Store) ListRegistrationRequests(ctx context.Context) ([]RegistrationRequest, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, created_at, last_requested_at FROM registration_requests ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var requests []RegistrationRequest
	for rows.Next() {
		request, err := scanRegistration(rows)
		if err != nil {
			return nil, err
		}
		requests = append(requests, request)
	}
	return requests, rows.Err()
}

func (s *Store) RegistrationRequest(ctx context.Context, id int64) (RegistrationRequest, error) {
	return scanRegistration(s.db.QueryRowContext(ctx,
		`SELECT id, email, created_at, last_requested_at FROM registration_requests WHERE id = ?`,
		id))
}

func (s *Store) DeleteRegistrationRequest(ctx context.Context, id int64) error {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM registration_requests WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return ErrNotFound
	}
	return nil
}

//
// Login tokens, confirmations, sessions
//

func (s *Store) CreateLoginToken(ctx context.Context, email, userAgent, ip string, ttl time.Duration, now time.Time) (string, LoginToken, error) {
	raw, err := RandomToken()
	if err != nil {
		return "", LoginToken{}, err
	}

	email = NormalizeEmail(email)
	createdAt := now.UTC()
	expiresAt := createdAt.Add(ttl)

	result, err := s.db.ExecContext(ctx,
		`INSERT INTO login_tokens
		   (token_hash, email, status, created_at, expires_at, user_agent, ip)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		HashToken(raw), email, StatusPending, createdAt.UnixMilli(), expiresAt.UnixMilli(),
		nullString(truncateRunes(userAgent, 300)), nullString(truncateRunes(ip, 64)))
	if err != nil {
		return "", LoginToken{}, err
	}

	id, err := result.LastInsertId()
	if err != nil {
		return "", LoginToken{}, err
	}
	return raw, LoginToken{ID: id, Email: email, Status: StatusPending, ExpiresAt: expiresAt}, nil
}

func (s *Store) CreateConfirmation(ctx context.Context, loginTokenID int64, ttl time.Duration, now time.Time) (string, error) {
	raw, err := RandomToken()
	if err != nil {
		return "", err
	}
	createdAt := now.UTC()
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO login_confirmations
		   (login_token_id, code_hash, created_at, expires_at)
		 VALUES (?, ?, ?, ?)`,
		loginTokenID, HashToken(raw), createdAt.UnixMilli(), createdAt.Add(ttl).UnixMilli())
	if err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Store) LoginTokenByRaw(ctx context.Context, raw string) (LoginToken, error) {
	var token LoginToken
	var expiresAt int64

	err := s.db.QueryRowContext(ctx,
		`SELECT id, email, status, expires_at FROM login_tokens WHERE token_hash = ?`,
		HashToken(raw)).Scan(&token.ID, &token.Email, &token.Status, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return LoginToken{}, ErrNotFound
	}
	if err != nil {
		return LoginToken{}, err
	}
	token.ExpiresAt = time.UnixMilli(expiresAt).UTC()
	return token, nil
}

type ConfirmResult struct {
	OpenerMatches     bool
	AlreadyAuthorized bool
}

// ConfirmLogin marks the browser token that requested the login authorized when
// the confirmation code from its e-mail is presented. The browser that opens
// the link does not need to be the requester and only gets a session cookie if
// it already holds the requesting browser token.
func (s *Store) ConfirmLogin(ctx context.Context, openerTokenRaw, codeRaw string, sessionTTL time.Duration, now time.Time) (ConfirmResult, error) {
	if codeRaw == "" {
		return ConfirmResult{}, &AuthError{Message: "This sign-in link is incomplete."}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ConfirmResult{}, err
	}
	defer tx.Rollback()

	var (
		confirmationID        int64
		confirmationExpiresAt int64
		confirmationUsedAt    sql.NullInt64
		ownerID               int64
		ownerTokenHash        string
		ownerStatus           string
		ownerTokenExpiresAt   int64
	)
	err = tx.QueryRowContext(ctx,
		`SELECT c.id, c.expires_at, c.used_at, c.login_token_id,
		        t.token_hash, t.status, t.expires_at
		   FROM login_confirmations c
		   JOIN login_tokens t ON t.id = c.login_token_id
		  WHERE c.code_hash = ?`,
		HashToken(codeRaw)).Scan(
		&confirmationID, &confirmationExpiresAt, &confirmationUsedAt,
		&ownerID, &ownerTokenHash, &ownerStatus, &ownerTokenExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ConfirmResult{}, &AuthError{Message: "This confirmation code is invalid or expired."}
	}
	if err != nil {
		return ConfirmResult{}, err
	}

	openerMatches := openerTokenRaw != "" && HashToken(openerTokenRaw) == ownerTokenHash

	if confirmationUsedAt.Valid {
		if ownerStatus == StatusAuthorized {
			if err := tx.Commit(); err != nil {
				return ConfirmResult{}, err
			}
			return ConfirmResult{OpenerMatches: openerMatches, AlreadyAuthorized: true}, nil
		}
		return ConfirmResult{}, &AuthError{Message: "This confirmation code has already been used."}
	}

	if confirmationExpiresAt <= now.UTC().UnixMilli() ||
		ownerStatus != StatusPending ||
		ownerTokenExpiresAt <= now.UTC().UnixMilli() {
		return ConfirmResult{}, &AuthError{Message: "This confirmation code is invalid or expired."}
	}

	result, err := tx.ExecContext(ctx,
		`UPDATE login_confirmations SET used_at = ? WHERE id = ? AND used_at IS NULL`,
		now.UTC().UnixMilli(), confirmationID)
	if err != nil {
		return ConfirmResult{}, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return ConfirmResult{}, &AuthError{Message: "This confirmation code has already been used."}
	}

	authorizedAt := now.UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE login_tokens
		    SET status = ?, authorized_at = ?, expires_at = ?, last_seen_at = ?
		  WHERE id = ?`,
		StatusAuthorized, authorizedAt.UnixMilli(),
		authorizedAt.Add(sessionTTL).UnixMilli(), authorizedAt.UnixMilli(), ownerID); err != nil {
		return ConfirmResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return ConfirmResult{}, err
	}
	return ConfirmResult{OpenerMatches: openerMatches}, nil
}

type PendingLogin struct {
	ID        int64
	Email     string
	LoginID   string
	CreatedAt time.Time
	ExpiresAt time.Time
	UserAgent string
	IP        string
}

func (s *Store) ListPendingLogins(ctx context.Context, now time.Time) ([]PendingLogin, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, token_hash, created_at, expires_at, user_agent, ip
		   FROM login_tokens
		  WHERE status = ? AND expires_at > ?
		  ORDER BY created_at DESC`,
		StatusPending, now.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logins []PendingLogin
	for rows.Next() {
		var login PendingLogin
		var tokenHash string
		var createdAt, expiresAt int64
		var userAgent, ip sql.NullString
		if err := rows.Scan(&login.ID, &login.Email, &tokenHash, &createdAt, &expiresAt, &userAgent, &ip); err != nil {
			return nil, err
		}
		login.LoginID = loginid.FromHash(tokenHash)
		login.CreatedAt = time.UnixMilli(createdAt).UTC()
		login.ExpiresAt = time.UnixMilli(expiresAt).UTC()
		login.UserAgent = userAgent.String
		login.IP = ip.String
		logins = append(logins, login)
	}
	return logins, rows.Err()
}

func (s *Store) ConfirmPendingLogin(ctx context.Context, id int64, sessionTTL time.Duration, now time.Time) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	authorizedAt := now.UTC()
	result, err := tx.ExecContext(ctx,
		`UPDATE login_tokens
		    SET status = ?, authorized_at = ?, expires_at = ?, last_seen_at = ?
		  WHERE id = ? AND status = ? AND expires_at > ?`,
		StatusAuthorized, authorizedAt.UnixMilli(),
		authorizedAt.Add(sessionTTL).UnixMilli(), authorizedAt.UnixMilli(),
		id, StatusPending, authorizedAt.UnixMilli())
	if err != nil {
		return false, err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE login_confirmations SET used_at = ? WHERE login_token_id = ? AND used_at IS NULL`,
		authorizedAt.UnixMilli(), id); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) RevokePendingLogin(ctx context.Context, id int64) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE login_tokens SET status = ? WHERE id = ? AND status = ?`,
		StatusRevoked, id, StatusPending)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

// SessionByToken resolves a browser token to a signed-in user. Deleting the
// allowlist entry immediately invalidates the session.
func (s *Store) SessionByToken(ctx context.Context, raw string, now time.Time) (Session, error) {
	var session Session
	var name sql.NullString
	var expiresAt int64
	var lastSeenAt sql.NullInt64

	err := s.db.QueryRowContext(ctx,
		`SELECT t.id, t.email, u.name, u.is_admin, t.expires_at, t.last_seen_at
		   FROM login_tokens t
		   JOIN users u ON u.email = t.email
		  WHERE t.token_hash = ?
		    AND t.status = ?
		    AND t.expires_at > ?`,
		HashToken(raw), StatusAuthorized, now.UTC().UnixMilli()).Scan(
		&session.ID, &session.Email, &name, &session.IsAdmin, &expiresAt, &lastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}

	session.Name = name.String
	session.ExpiresAt = time.UnixMilli(expiresAt).UTC()
	if lastSeenAt.Valid {
		session.LastSeenAt = time.UnixMilli(lastSeenAt.Int64).UTC()
	}
	return session, nil
}

// TouchSession records activity and slides the expiry when the session is in its
// last week.
func (s *Store) TouchSession(ctx context.Context, id int64, now time.Time, sessionTTL time.Duration) error {
	now = now.UTC()
	_, err := s.db.ExecContext(ctx,
		`UPDATE login_tokens
		    SET last_seen_at = ?,
		        expires_at = CASE WHEN expires_at < ? THEN ? ELSE expires_at END
		  WHERE id = ?`,
		now.UnixMilli(),
		now.Add(SessionRenewWindow).UnixMilli(),
		now.Add(sessionTTL).UnixMilli(),
		id)
	return err
}

func (s *Store) RevokeSessionByToken(ctx context.Context, raw string) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE login_tokens SET status = ? WHERE token_hash = ? AND status = ?`,
		StatusRevoked, HashToken(raw), StatusAuthorized)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

func (s *Store) ListSessions(ctx context.Context, now time.Time) ([]SessionInfo, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, email, authorized_at, last_seen_at, user_agent, ip
		   FROM login_tokens
		  WHERE status = ? AND expires_at > ?
		  ORDER BY authorized_at DESC`,
		StatusAuthorized, now.UTC().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sessions []SessionInfo
	for rows.Next() {
		var session SessionInfo
		var authorizedAt int64
		var lastSeenAt sql.NullInt64
		var userAgent, ip sql.NullString

		if err := rows.Scan(&session.ID, &session.Email, &authorizedAt, &lastSeenAt, &userAgent, &ip); err != nil {
			return nil, err
		}
		session.AuthorizedAt = time.UnixMilli(authorizedAt).UTC()
		if lastSeenAt.Valid {
			value := time.UnixMilli(lastSeenAt.Int64).UTC()
			session.LastSeenAt = &value
		}
		session.UserAgent = userAgent.String
		session.IP = ip.String
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

func (s *Store) RevokeSessionByID(ctx context.Context, id int64) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE login_tokens SET status = ? WHERE id = ? AND status = ?`,
		StatusRevoked, id, StatusAuthorized)
	if err != nil {
		return false, err
	}
	affected, _ := result.RowsAffected()
	return affected == 1, nil
}

func (s *Store) RevokeSessionsForEmail(ctx context.Context, email string) (int64, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE login_tokens SET status = ? WHERE email = ? AND status = ?`,
		StatusRevoked, NormalizeEmail(email), StatusAuthorized)
	if err != nil {
		return 0, err
	}
	affected, _ := result.RowsAffected()
	return affected, nil
}

// CleanupExpired removes abandoned pending logins, expired sessions, and
// registration requests older than 30 days.
func (s *Store) CleanupExpired(ctx context.Context, now time.Time) (CleanupResult, error) {
	now = now.UTC()
	var result CleanupResult

	exec := func(query string, args ...any) (int64, error) {
		res, err := s.db.ExecContext(ctx, query, args...)
		if err != nil {
			return 0, err
		}
		affected, _ := res.RowsAffected()
		return affected, nil
	}

	var err error
	if result.Pending, err = exec(
		`DELETE FROM login_tokens WHERE status = ? AND expires_at <= ?`,
		StatusPending, now.UnixMilli()); err != nil {
		return result, err
	}
	if result.Sessions, err = exec(
		`DELETE FROM login_tokens WHERE status = ? AND expires_at <= ?`,
		StatusAuthorized, now.UnixMilli()); err != nil {
		return result, err
	}
	if result.Requests, err = exec(
		`DELETE FROM registration_requests WHERE last_requested_at <= ?`,
		now.Add(-30*24*time.Hour).UnixMilli()); err != nil {
		return result, err
	}
	return result, nil
}

//
// Scanning helpers
//

type scanner interface {
	Scan(dest ...any) error
}

func scanUser(row scanner) (User, error) {
	var user User
	var name sql.NullString
	var createdAt int64

	err := row.Scan(&user.ID, &user.Email, &name, &user.IsAdmin, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	user.Name = name.String
	user.CreatedAt = time.UnixMilli(createdAt).UTC()
	return user, nil
}

func scanRegistration(row scanner) (RegistrationRequest, error) {
	var request RegistrationRequest
	var createdAt, lastRequestedAt int64

	err := row.Scan(&request.ID, &request.Email, &createdAt, &lastRequestedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return RegistrationRequest{}, ErrNotFound
	}
	if err != nil {
		return RegistrationRequest{}, err
	}
	request.CreatedAt = time.UnixMilli(createdAt).UTC()
	request.LastRequestedAt = time.UnixMilli(lastRequestedAt).UTC()
	return request, nil
}

func nullString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func truncateRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}
