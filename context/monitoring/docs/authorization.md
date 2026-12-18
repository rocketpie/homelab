# Authorization

Canonical design for `rackview`, the monitoring app. Adapted from the rack/status app; the
differences are listed at the end so the two implementations do not drift
silently.

Status: implemented in `internal/store/schema.sql`, `internal/store/store.go`,
and `internal/app/`. Scope is the public monitoring UI and `/api/state`. There
are no write APIs for monitoring data.

## Summary

Passwordless magic-link login. No passwords, JWT, OAuth, or session library.
Dependencies: the Go standard library (`net/http`, `net/smtp`, `crypto/rand`,
`crypto/sha256`) and one pure-Go SQLite driver (`modernc.org/sqlite`).

SQLite is the source of truth for users and sessions. A browser token (the
pending session cookie) and a separate confirmation code (in the e-mail) are two
independent 256-bit random values. Only SHA-256 hashes are stored. The
confirmation code is bound to the login token that requested it: opening the
e-mail link authorizes the requesting browser token, not the browser that opened
the link. Unknown e-mail addresses do not get a link; they become a registration
request that an administrator must approve.

The e-mail string is the identity everywhere. There is no `user_id` in the
session model, and deleting a `users` row immediately invalidates that address's
sessions.

## Data model

Schema: [`internal/store/schema.sql`](../internal/store/schema.sql).
`PRAGMA user_version` is `1`; open migrations by bumping that value. Timestamps
are stored as INTEGER Unix milliseconds in UTC. That keeps expiry comparisons
numeric and avoids textual format drift; the API renders ISO-8601 strings.

### `users`

| Column | Type | Notes |
| --- | --- | --- |
| `id` | integer PK | Internal only. Never used as an identity token. |
| `email` | text | `COLLATE NOCASE UNIQUE`, normalized to lower case. |
| `name` | text | Optional display name. |
| `is_admin` | integer | `0`/`1`, checked. Admin pages and admin APIs only. |
| `created_at` | integer | Unix milliseconds. |

### `login_tokens`

One row per sign-in attempt, which becomes one session after confirmation.

| Column | Type | Notes |
| --- | --- | --- |
| `id` | integer PK | |
| `token_hash` | text | `UNIQUE`. SHA-256 of the browser value; also derives the display login ID. |
| `email` | text | Requested address. |
| `status` | text | `pending`, `authorized`, or `revoked`. |
| `created_at` | integer | Unix milliseconds. |
| `expires_at` | integer | Pending: 60 minutes. Authorized: 30 days, slid forward. |
| `authorized_at` | integer | Set at confirmation. |
| `last_seen_at` | integer | Throttled to once per 5 minutes per session. |
| `user_agent`, `ip` | text | For admin oversight only. |

Indexed on `(email, status)` and `expires_at`. There is no unique constraint on
`email`: multiple browser tabs or devices may be pending at once.

### `login_confirmations`

| Column | Type | Notes |
| --- | --- | --- |
| `id` | integer PK | |
| `login_token_id` | integer FK | `ON DELETE CASCADE` to `login_tokens`. |
| `code_hash` | text | `UNIQUE`. SHA-256 of the e-mail value. |
| `created_at`, `expires_at` | integer | Unix milliseconds; 15-minute lifetime. |
| `used_at` | integer | Set exactly once; the single-use marker. |

Indexed on `login_token_id`.

### `registration_requests`

| Column | Type | Notes |
| --- | --- | --- |
| `id` | integer PK | |
| `email` | text | `COLLATE NOCASE UNIQUE`; repeated attempts update the row. |
| `created_at` | integer | Unix milliseconds; first request. |
| `last_requested_at` | integer | Unix milliseconds; most recent attempt. |

Kept separate from `login_tokens` on purpose. Approving a registration request
must not create an authenticated session; the requester still has to prove
mailbox ownership.

## Flows

### Known address

```text
browser                         app                            smtp
   |  POST /api/auth/request      |                              |
   |  {email} ------------------->|  users lookup                |
   |                              |  login_tokens: pending (A)   |
   |                              |  login_confirmations (B)     |
   |<-- 202 + cookie A -----------|                              |
   |                              |  mail "link?c=B" ----------->|
   |                              |                              |
   |  GET /auth/confirm?c=B       |                              |
   |  any browser --------------->|  lookup confirmation B       |
   |                              |  mark B used, token A        |
   |                              |  authorized server-side      |
   |<-- confirmed / session ------|                              |
   |  GET /api/auth/status        |                              |
   |  cookie A ------------------>|  token A is authorized       |
   |  (polling)                   |                              |
   |<-- 200 authorized + session -|                              |
```

- A and B are generated from 32 bytes of `crypto/rand` and are independent.
- Each confirmation code is bound to its requesting login token. The browser
  that opens the link only receives a session cookie if it already holds token
  A; otherwise it gets a confirmation page and token A signs in when it polls.
- Another browser's pending token is not authorized or revoked when it opens a
  different request's link.
- Opening the confirmation link twice after the requesting token is already
  authorized is idempotent.
- The route is a `GET` because it is an e-mail link. Mail scanners or link
  previewers can complete a login that was requested, so the pending-browser
  token remains the only way to receive the session in that browser.

### Unknown address

```text
POST /api/auth/request {unknown}
  -> upsert registration_requests(email)
  -> notify admins by e-mail (at most once per hour per address)
  -> 202 {ok:true}, no cookie, no mail to the requester
```

The response is identical to the known-address response. No allowlist membership
is revealed.

Approval (`POST /api/admin/requests/:id/approve`) inserts a `users` row and
deletes the request. It does not create a `login_token`. The requester must sign
in normally afterward.

### Logout and revocation

- `POST /api/auth/logout` and `POST /logout` set the current token to `revoked`
  and clear the cookie (`Max-Age=0`).
- Deleting a user revokes that address's authorized sessions and removes the
  allowlist entry, so existing cookies stop working on the next request.
- An administrator can revoke any active session from `/settings`.
- Expired pending tokens, expired sessions, and registration requests older than
  30 days are cleaned up at startup and hourly.

### Session lifetime

- Pending browser token: 60 minutes.
- E-mail code: 15 minutes, single use.
- Authorized session: 30 days. When fewer than 7 days remain, a request slides
  the expiry back to 30 days. `last_seen_at` is updated at most every 5 minutes.
  The browser cookie is refreshed to match the server expiry on authenticated
  requests, including when a pending cookie is upgraded after out-of-band
  confirmation.
- Every request re-checks `status = 'authorized'`, `expires_at > now`, and that
  the `users` row still exists.

## Admin model

`is_admin` is a single boolean. There is no per-user data scoping because the
monitoring data is the same for every signed-in user.

Admins can:

- add, rename, promote/demote, and remove allowlist entries;
- view open login requests and confirm or revoke them;
- approve or reject registration requests;
- list active sessions and revoke them.

Guards:

- an administrator cannot remove their own admin flag;
- an administrator cannot delete their own account;
- the last administrator cannot be demoted or deleted;
- cross-origin mutating requests are rejected;
- deletes tolerate stale IDs and return `404` instead of failing.


## Threat model

| Threat | Mitigation | Residual risk |
| --- | --- | --- |
| Link prefetch / scanner in a mail gateway | The opener gets no session; only the pending requesting browser token is authorized | A scanner can complete a login a user requested |
| Forwarded or leaked e-mail | Opening the link authorizes only the pending requesting browser token, never the opener | An attacker with the link can authorize a request the victim started |
| Opened in another browser | The opener only receives a confirmation page; sessions require the requesting browser token | Cookie theft (`HttpOnly` blocks script access, not malware) |
| Database or backup leak | Only SHA-256 hashes; 256-bit random values | Offline guessing is infeasible |
| Address enumeration | Identical `202` for known and unknown; no mail and no cookie for unknown | Timing differences are theoretically observable |
| CSRF | `SameSite=Lax` cookie, JSON-only mutating APIs, `Origin` check | A same-site XSS would bypass it; CSP and external scripts reduce that |
| Brute forcing codes | 256-bit codes, 15-minute expiry, single use, per-address and per-IP limits | None practical |
| Session fixation | Server-generated token bound to the e-mail code | None |
| Registration spam | Unique request rows, one admin notification per hour, rate limits | An admin can still be nudged once per hour per address |
| XSS in the UI | No inline scripts, strict CSP, `textContent` for all dynamic values | Dependency vulnerabilities; keep the tree minimal and pinned |
| Mail relay compromise | Attacker can request links for allowlisted addresses | Relay can read the code; use a trusted relay over TLS |
| Clock drift | Unix-millisecond UTC comparisons | NTP is required on the appliance |

The app never stores a raw token or code. The only exception is `log` mail mode,
which writes the message (and therefore a live link) to the process log for local
smoke tests. Do not use it on a public host.

## Differences from the source app

1. **Registration requests have their own table.** The source app reuses the
   login/session path. Here approval only edits the allowlist, so there is no way
   for admin approval alone to authenticate someone.
2. **No push subscriptions.** Admin notification is e-mail plus the admin page.
   Adding Web Push later is additive and does not change the login model.
3. **No per-user sessions API.** A user can only log out their current cookie;
   admins get the oversight list. If multi-device "sign out everywhere" is
   wanted later, add it as an authenticated self-service route, never an
   unauthenticated identifier.
4. **Explicit rate limiting and origin checks** are in this implementation.
5. **Go instead of Node.** The auth model is unchanged; the runtime is a single
   static binary using the standard library and one pure-Go SQLite driver. This
   removes the bundled JavaScript runtime from the appliance.
6. **Timestamps are integers.** The source app uses ISO text; here Unix
   milliseconds are stored, and only the JSON API renders ISO strings.

## Operational requirements

- **SMTP is mandatory for production.** Set `MONITORING_MAIL_MODE=smtp` and a
  `MONITORING_SMTP_URL` that is reachable from the appliance, including when the
  VPN tunnel is down. Prefer `smtps://`; `smtp://` requires STARTTLS unless the
  relay is loopback.
- **Bootstrap the first admin** with
  `MONITORING_BOOTSTRAP_ADMIN_EMAILS`. It only creates missing users; after that
  the database is authoritative.
- **Back up app.db.** Add `/opt/monitoring/data/app/app.db` to the monitoring
  snapshot using SQLite's online backup API, as with `kuma.db`. A `-wal` file
  copied without the backup API is not a backup.
- **Keep the listener on loopback.** Caddy terminates TLS and sets
  `MONITORING_PUBLIC_URL` to the public HTTPS origin. `Secure` cookies are
  derived from that URL.
- **Pin the build toolchain, not every developer tool.** `go.mod` declares the
  minimum supported Go (`1.26`, driven by the SQLite driver); the dev container
  and image pin `1.27.5`. Keep `go.sum` committed, run `go mod verify` in the
  image build, and rebuild on Go security releases.
- **NTP** must be healthy; sessions and code lifetimes are absolute timestamps.

## Invariants for future changes

1. Never store a raw token or confirmation code.
2. Never send a link to an address that is not on the allowlist.
3. Approval of a registration request must not create a session.
4. Re-check the user row on every request, not just at login.
5. Mutating routes are `POST`/`PATCH`/`DELETE`, parse JSON, and pass the origin
   check. `GET` is for reads and the e-mail confirmation only.
6. The e-mail string is the identity. Do not introduce a per-session user id that
   can outlive the allowlist entry.
7. Keep this database limited to identity. Monitoring data belongs to Kuma and
   the JSON snapshot volume.
8. Migrate with `PRAGMA user_version`; never rewrite a table in place without a
   tested backup and restore path.
