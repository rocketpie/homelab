-- Identity and session state only.
--
-- Monitoring data stays where it is produced: Uptime Kuma keeps its own SQLite
-- database, collectors and scanners publish JSON snapshots. This database is
-- never a second source of truth for probes, backups, inventory, or findings.
--
-- A login token is a browser-bound session. It starts as 'pending' and becomes
-- 'authorized' only after the confirmation code created for that token is
-- presented, or an administrator confirms the pending request. Opening the
-- e-mail link in another browser authorizes the requesting browser token, not
-- the opener. Only SHA-256 hashes are stored.
--
-- Timestamps are Unix milliseconds (UTC). PRAGMA user_version is 1.

CREATE TABLE IF NOT EXISTS users (
  id         INTEGER PRIMARY KEY,
  email      TEXT NOT NULL COLLATE NOCASE UNIQUE,
  name       TEXT,
  is_admin   INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS login_tokens (
  id            INTEGER PRIMARY KEY,
  token_hash    TEXT NOT NULL UNIQUE,
  email         TEXT NOT NULL COLLATE NOCASE,
  status        TEXT NOT NULL DEFAULT 'pending'
                CHECK (status IN ('pending', 'authorized', 'revoked')),
  created_at    INTEGER NOT NULL,
  expires_at    INTEGER NOT NULL,
  authorized_at INTEGER,
  last_seen_at  INTEGER,
  user_agent    TEXT,
  ip            TEXT
);

CREATE INDEX IF NOT EXISTS login_tokens_email_status
  ON login_tokens (email, status);
CREATE INDEX IF NOT EXISTS login_tokens_expires_at
  ON login_tokens (expires_at);

CREATE TABLE IF NOT EXISTS login_confirmations (
  id             INTEGER PRIMARY KEY,
  login_token_id INTEGER NOT NULL
                 REFERENCES login_tokens (id) ON DELETE CASCADE,
  code_hash      TEXT NOT NULL UNIQUE,
  created_at     INTEGER NOT NULL,
  expires_at     INTEGER NOT NULL,
  used_at        INTEGER
);

CREATE INDEX IF NOT EXISTS login_confirmations_token
  ON login_confirmations (login_token_id);

-- Unknown addresses become a request an admin can approve. Approval only adds
-- the address to the allowlist - it does not authenticate the requester.
CREATE TABLE IF NOT EXISTS registration_requests (
  id                INTEGER PRIMARY KEY,
  email             TEXT NOT NULL COLLATE NOCASE UNIQUE,
  created_at        INTEGER NOT NULL,
  last_requested_at INTEGER NOT NULL
);
