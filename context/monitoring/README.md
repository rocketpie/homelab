# rackview (monitoring app)

The Go app behind `status.co3d.eu`: a rack with blinkenlights. The Compose
stack is the monitoring appliance; the app itself is `rackview`.

- The **rack** and its units/services come from the declared inventory generated
  by `add_monitoring`.
- The **blinkenlights** come from Uptime Kuma's Prometheus `/metrics` endpoint.
- The app is read-only. It never writes monitoring data and is not in the alert
  path.

The app's SQLite database holds identity and sessions only. Kuma stays the probe
and alert path, and its admin UI stays loopback/VPN-only.

## Runtime

Go 1.26 is the minimum because the SQLite driver requires it; 

## Layout

```text
context/monitoring/
  cmd/rackview/
    main.go            serve entry point and graceful shutdown
  internal/
    app/               routes, guards, auth, admin API, rate limiter
    config/            environment contract
    inventory/         declared inventory model
    kuma/              Kuma /metrics client and parser
    rack/               joins inventory hosts with monitor status
    store/             schema.sql and all identity/session queries
    mailer/            SMTP (STARTTLS/implicit TLS) or log transport
    state/             read-only JSON snapshot reader
    web/               embedded pages and static assets
  docs/
    authorization.md   canonical auth design and threat model
  Dockerfile
  go.mod
  go.sum
```

## Authentication

Passwordless magic link bound to the requesting browser token. No passwords,
OAuth, JWT, or session library.

- Browser cookies and confirmation codes are random values; only hashes are stored.
- Each sign-in shows a two-word login ID derived from the session token hash (no extra column).
- Unknown addresses become a registration request an administrator approves.
- Pages redirect to `/login`; settings is available to signed-in users, while admin APIs return 403 for non-admins.
- Sessions persist in SQLite, so a restart or redeploy does not sign anyone out.

Details: [`docs/authorization.md`](docs/authorization.md).

## Build and run locally

```bash
cd context/monitoring
go test ./...
go build -trimpath -o rackview ./cmd/rackview

MONITORING_DATA_DIR=./data \
MONITORING_PUBLIC_URL=http://127.0.0.1:3002 \
MONITORING_BOOTSTRAP_ADMIN_EMAILS=you@example.com \
MONITORING_MAIL_LOG_FILE=./data/mail.log \
MONITORING_KUMA_URL=http://127.0.0.1:3001 \
./rackview
```

Open `http://127.0.0.1:3002/login`. In `log` mail mode nobody is e-mailed; the
sign-in link is written to the process log and to
`MONITORING_MAIL_LOG_FILE`. Never leave log mode enabled on a public host.

If Kuma is not reachable, the rack still renders from inventory and the lights
are gray/unknown.

Verification:

```bash
go vet ./...
go mod verify
go test ./...
```

The dev container image includes Go 1.27.5. Do not install Go on the host.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `MONITORING_HOST` | `127.0.0.1` | Listener address. The appliance uses host networking so the app can reach loopback Kuma and Caddy can reach loopback app. |
| `MONITORING_PORT` | `3002` | Listener port. |
| `MONITORING_PUBLIC_URL` | `http://127.0.0.1:3002` | External URL; must match the Caddy route. An `https` URL enables `Secure` cookies. |
| `MONITORING_TRUST_PROXY` | `0` | Set to `1` behind Caddy. |
| `MONITORING_DATA_DIR` | `/data` | Parent of the database and snapshots. |
| `MONITORING_DB_PATH` | `<data>/app.db` | Identity database. |
| `MONITORING_SNAPSHOT_DIR` | `<data>/snapshots` | Generated JSON contracts, including `inventory.declared.json`. |
| `MONITORING_BACKUPS_URL` | — | Read-only HTTP URL for `backups.json`; defaults to the local snapshot file when unset. |
| `MONITORING_KUMA_URL` | `http://127.0.0.1:3001` | Kuma `/metrics` base URL. |
| `MONITORING_KUMA_API_KEY` | — | Kuma API key for `/metrics`. |
| `MONITORING_KUMA_USERNAME` | `api` | Basic-auth username; Kuma validates only the key. |
| `MONITORING_SESSION_DAYS` | `30` | Session lifetime; slides when fewer than 7 days remain. |
| `MONITORING_PENDING_MINUTES` | `60` | Pending browser-token lifetime. |
| `MONITORING_CONFIRM_MINUTES` | `15` | E-mail code lifetime. |
| `MONITORING_MAIL_MODE` | `log` | `log` or `smtp`. |
| `MONITORING_SMTP_URL` | — | Required for `smtp`; prefer `smtps://`. |
| `MONITORING_MAIL_FROM` | `monitoring@localhost` | Sender address or `Name <address>`; the envelope uses the bare address. |
| `MONITORING_MAIL_LOG_FILE` | — | Optional append-only file in `log` mode. |
| `MONITORING_BOOTSTRAP_ADMIN_EMAILS` | — | Comma-separated first administrators; only creates missing users. |

**Secrets belong in the host vault.yml**, to be used during deployment.
`add_monitoring_smtp` (`host`, `port`, `scheme`, `user`, `pass`, `from`) is
rendered into `MONITORING_SMTP_URL` and `MONITORING_MAIL_FROM`, and
`add_monitoring_app_kuma_api_key` into `MONITORING_KUMA_API_KEY`, in the
appliance `app.env` file by Ansible from `inventory/host_vars/<host>/vault.yml`.
They are never committed and never placed in `.env.example`; that file is for
local development only. Kuma reads the same SMTP details only through its
click-ops email notification UI, not through environment variables.

## HTTP surface

| Route | Access | Notes |
| --- | --- | --- |
| `GET /login` | public | Sign-in page. |
| `POST /api/auth/request` | public | Always `202`; sends a link for allowlisted addresses. |
| `GET /auth/confirm?c=` | browser token | Consumes the code and authorizes the session. |
| `GET /api/auth/status` | public | Pending/authorized/expired/revoked status. |
| `GET /api/session` | session | Current user, or `401`. |
| `POST /api/auth/logout`, `POST /logout` | session | Revoke the session. |
| `GET /` | session | Rack with blinkenlights. |
| `GET /api/rack` | session | Rack units, services, Kuma monitor status, and other checks. |
| `GET /api/state` | session | Raw JSON contracts; debugging only. |
| `GET /settings` | session page | Sign out; admin sections for Kuma API status, allowlist, open logins, registration requests, sessions. |
| `GET /admin` | redirect | Redirects to `/settings`. |
| `GET /health` | public | Liveness only. |
| `GET /api/admin/kuma` | admin API | Kuma metrics status, URL, key state, and error details. |
| `GET/POST/PATCH/DELETE /api/admin/users[/:id]` | admin API | Allowlist and admin flag. |
| `GET /api/admin/logins`, `POST …/:id/confirm`, `DELETE …/:id` | admin API | Open login requests. |
| `GET /api/admin/requests`, `POST …/:id/approve`, `DELETE …/:id` | admin API | Registration approval. |
| `GET /api/admin/sessions`, `DELETE …/:id` | admin API | Session oversight and revocation. |

Mutating API routes require a JSON body and reject cross-origin `Origin`
headers. Sign-in requests are rate limited per address and client.

## Rack and monitor naming

The rack is built only from the declared inventory. Every declared host is a
unit, including unmanaged hosts; each host's declared services become service
lights. Units are grouped into sections: gateways at the top, then unmanaged
hosts, then managed hosts, and proxmox hosts at the bottom. Labeled blanking
panels separate the sections. Within the managed section units are ordered by
role (dns, backup, admin, docker, server) and then by id; the other sections are
ordered by id.

Each unit renders a role-specific server front: gateways are 1U routers with a
small display and network ports, dns appliances are 1U port/grill units, admin
is a 1U Ansible unit, docker is 2U compute with drive bays and a Docker logo,
backup is a 2U disk shelf, proxmox/server are 2U compute, and unmanaged is a
plain 1U blank panel. Every front has a power button and two status LEDs: the
green LED lights only when the host is up, and the orange LED lights when the
host or any service monitor is down. Each declared service also gets a small
decorative front-panel LED showing that service's status, matching the service
chips in the details. The unit details are collapsed by default;
clicking a server front expands the name, exposure, service chips, and state
details, and a subtle left-edge status backlight keeps the unit state visible
while collapsed.

Kuma monitor names are the join key:

| Monitor | Meaning |
| --- | --- |
| `host/<id>` | Whole host/unit light |
| `host/<id>/<service>` | Service light, using the inventory service name |
| `dns/…`, `backup/…`, `tls/…`, `inventory/…`, `security/…`, `update/…` | Shown under Infrastructure checks |

Monitor status values are Kuma's: `1 = up`, `0 = down`, `2 = pending`,
`3 = maintenance`. A missing monitor is shown as `unknown`, not as down.

The parser reads `monitor_status`, `monitor_response_time`, and the
`monitor_uptime_ratio` line for `window="1d"`. Other monitors are never invented
or inferred.

Alerts go by e-mail from Kuma. An optional authenticated Kuma webhook into
`rackview` for in-app notifications is additive and never part of the alert
path.

## Storage

- SQLite holds only users, login tokens, confirmations, and registration
  requests.
- No uploads, screenshots, or media are stored by this app.
- `inventory.declared.json` is regenerated by `add_monitoring` on every
  deployment. It is not part of the Kuma backup and is not restored; a restore
  would only bring back stale declarations.
- Do not read or write Kuma's `kuma.db`.

## Deployment notes

- The app listens on loopback and is fronted by Caddy at `status.co3d.eu`.
- Run the app with `network_mode: host` so `127.0.0.1:3001` (Kuma) and
  `127.0.0.1:3002` (app) are both reachable. A bridge-network container would
  need a different Kuma address.
- `add_monitoring` builds the static binary on the controller, copies it to
  `/opt/monitoring/app-src`, builds the lightweight `rackview` runtime image
  tagged from `add_monitoring_app_version`, and runs the `app` Compose service.
  The app data directory is `/opt/monitoring/data/app`.
- The app data and snapshot directories are mounted into the container. The
  inventory file is `0644` under a `0755` directory so uid `10001` can read it.
- The Kuma API key must be created in Kuma's UI before the lights work.

## Security notes

- Cookies are `HttpOnly`, `SameSite=Lax`, persistent (`Max-Age` + `Expires`),
  and `Secure` on HTTPS. The cookie lifetime is refreshed to match the session
  on authenticated requests.
- Only token hashes are at rest. Logs contain live links only in `log` mail mode.
- Unknown addresses receive the same response as known ones.
- The app must not be exposed without the Caddy TLS front.
