# TODO: Monitoring infrastructure

Status: **draft**

## Current implementation

`add_monitoring` is wired through the `monitoring` inventory
group and `playbooks/add-public-gateway.yml`. 

gateway(s) needs vpn and split DNS.

It deploys digest-pinned Uptime Kuma 2.x at `/opt/monitoring`, 
loopback-only, with persistent SQLite data, a consistent SQLite snapshot staging
directory, and a working restic backup plus admin scripts/timer.
See [`context/guides/monitoring-appliance.md`](guides/monitoring-appliance.md).

The public app is `rackview`, living in [`context/monitoring/`](monitoring/README.md):
a Go passwordless-auth web app that serves the `status.co3d.eu` rack view. Rack units
come from the declared inventory; blinkenlights come from Kuma `/metrics`.
Allowlist and session management are in the admin UI; there is no CLI. It builds
as a single static binary. `add_monitoring` compiles it on the controller, builds
a lightweight runtime image, and runs the `app` Compose service on
`127.0.0.1:3002`; Caddy proxies `status.co3d.eu` to it. Its SQLite database holds
identity only. The declared-inventory contract and export plan live in
[`context/monitoring/contracts/`](monitoring/contracts/README.md) and
[`context/llm/monitoring-inventory-export.md`](llm/monitoring-inventory-export.md).
`add_monitoring` generates the declared inventory on every monitoring host from
`monitoring` metadata on each host in `inventory/hosts.yml` (role and services;
exposure derives from the network shape, not role, and `managed` is false for
the `unmanaged` group). The JSON is written to
`/opt/monitoring/data/snapshots/inventory.declared.json`; it is regenerated on
deployment and is not backed up or restored.

## Goal

Build a monitoring layer that answers three questions:

1. **What is there?** Hosts, services, DNS, VPN, public endpoints.
2. **Is it up, running and actually working?** Backup freshness, retention, rclone sync, certificate expiry, update drift.
3. **Is it safe?** Actionable CVEs and pending security updates, with enough context to know which component and exposure they affect.

The layer also produces stable JSON contracts for a future inventory/CVE UI. That UI is a consumer of this plan, not part of it.

Triggers:

- backups were stale because `dockerhost2` could not reach `restic1`
- Immich was running behind the current release
- nginx CVEs with no clear answer to "which components use nginx?"

Non-goals:

- automatic remediation
- full SIEM or log aggregation
- replacing Proxmox or Docker-native health checks

## Model: declared vs observed

The repository is a build specification and a statement of readiness. It is not a live-state assertion. Keep the two planes separate:

| Plane | Source | Question answered |
| --- | --- | --- |
| Declared inventory | `inventory/`, playbooks | What exists, what role/services are intended, and what is its derived exposure? |
| Observed state | Collectors, probes, pushes | What is running, armed, reachable, fresh, or vulnerable right now? |

`dockerhost2/host.yml` declares `backup_schedule_enabled: false` while the production timers are active. That is **not drift**. The repo describes readiness; production is operating. Backup monitoring must use the observed snapshot age, not the repo flag.

Reserve "drift" for explicit assertions only:

- a pinned digest differs from the running digest
- a declared port is not listening
- a declared certificate SAN is missing
- a declared timer is expected to be armed and is not

Everything else is a side-by-side view, not an error.

## Topology

```text
public gateway (independent of the hypervisor)
┌─────────────────────────────────────────────────────────────┐
│ monitoring appliance: one Docker Compose project            │
│                                                             │
│  wireguard sidecar (dedicated peer, toggleable)             │
│      │  split tunnel: internal subnets only                 │
│      ├── Uptime Kuma  ──> notifications via host internet   │
│      ├── app (public UI + auth)                             │
│      └── snapshots (JSON volume or static server)           │
│                                                             │
│  data/                                                      │
│    kuma/       SQLite, backed up                             │
│    snapshots/  generated JSON (not backed up)               │
└─────────────────────────────────────────────────────────────┘
        │ public 443: app only, Caddy + auth
        ▼
   users / phones

external dead-man <── appliance heartbeat
```

The gateway is the chosen host because it survives home, Proxmox, and hypervisor outages. The appliance is a normal rootful Compose project, not the unprivileged `add_website` runtime, because it needs a VPN sidecar and persistent admin state.

If the appliance carries its own VPN peer, the whole stack is portable: it can move to another always-on host without re-architecting internal reachability.

## Hosting: gateway appliance

Use one Compose project on the gateway rather than a single all-in-one image. Kuma, the app, the snapshots, and the VPN sidecar have different runtimes, upgrade cadence, health checks, and secrets; a supervisor image would make all of that worse.

| Service | Role | Exposure |
| --- | --- | --- |
| `wireguard` | Dedicated appliance peer; split tunnel to internal subnets; toggle/revoke like any peer | no public ports; VPN peer |
| `kuma` | Probes, push heartbeats, notifications, SQLite | loopback/VPN only |
| `app` | Inventory/CVE UI, auth, `/api/state`; reads Kuma on `127.0.0.1` | public 443 via Caddy |
| `snapshots` | Optional static JSON server, or the app serves the volume | internal only |
| backup job | Consistent Kuma DB backup plus snapshots | outbound to `restic1` |

Design rules:

- With the sidecar, Kuma, the app, and the snapshot server share its network namespace. The app reads Kuma at `127.0.0.1:3001`; no CORS, no extra proxy. With a host-level peer, publish both on loopback and keep the same exposure rules.
- Publish only loopback ports. Caddy on the host fronts the app; Kuma is never routed publicly.
- The app is the only public surface and keeps its own magic-link auth. Kuma's admin UI stays loopback/VPN-only.
- Use a **dedicated** peer per appliance, not a shared road-warrior profile. It can be disabled or revoked independently.
- Use `AllowedIPs` for internal subnets only. Keep the default route on the host so notifications still leave when the tunnel is down.
- The appliance is rootful Docker and the sidecar needs `NET_ADMIN` and `/dev/net/tun`. That is acceptable for a dedicated monitoring stack; it is not acceptable inside the website runtime.
- App image delivery is registry-pull or an Ansible-loaded image, not the rootless `add_website` publish key.
- One data directory, one backup unit, one Caddy route. The stack should be movable to another host with the same compose file and peer config.

## Uptime Kuma as the base

Kuma is the probe, heartbeat, notification, and optional status-page layer. Its API constraints shape the plan:

- **No official REST API for monitor CRUD.** Creating, editing, pausing, and deleting monitors happens over the internal Socket.IO interface. Community wrappers for the 2.x line are small and not a stable contract.
- **Supported write path:** `GET|POST /api/push/<pushToken>` with `status=up|down`, `msg`, and `ping`.
- **Supported read path:** `GET /metrics`, authenticated with an API key. The key is scoped to this endpoint only. Adding the first API key permanently disables basic-auth fallback for it.
- **Public status-page JSON:** `/api/status-page/<slug>` and its heartbeat/incident endpoints. It only contains monitors you deliberately published.
- **Badge endpoints:** read-only SVG.
- Pin the **2.x** line and a digest. The v3 migration is still beta.
- Monitor objects are click-ops. Document the monitor list in `context/` and back up Kuma's data volume; otherwise the configuration is not reproducible.

Use `/metrics` for the future UI, not the public status-page JSON, unless the UI is deliberately public and redacted.

## Components

| Component | Where | Responsibility |
| --- | --- | --- |
| Uptime Kuma | gateway appliance | Probes, push heartbeats, notifications, optional status page |
| WireGuard sidecar | gateway appliance | Dedicated, toggleable peer; split tunnel to internal subnets |
| rackview app | gateway appliance | Public inventory/CVE UI and `/api/state`; reads Kuma locally |
| Inventory export | Ansible/CI | Declared hosts, roles, services, exposure |
| Host collector | each managed host, systemd timer | Observed OS/kernel, containers and digests, ports, units, security updates, heartbeat |
| Backup checker | `restic1` | Snapshot age, size, and count per repo; retention and rclone status |
| Trivy scanner | gateway appliance (scheduled) | Scan running image digests and host rootfs; CVE summary plus SBOM artifacts |
| JSON publisher | gateway appliance | Read-only JSON for the app; volume or tiny static server |
| External heartbeat | outside | Detect that the appliance or gateway itself died |

## Check catalog

| Check | Produced by | Suggested threshold |
| --- | --- | --- |
| Host reachable | Kuma ICMP/TCP | 3 failures / 3 min |
| Service reachable | Kuma HTTP/TCP | 2 failures / 2 min |
| DNS canary | Kuma or script | 3 failures / 5 min, through FritzBox and each Unbound |
| TLS expiry | Kuma HTTPS check or collector | 21 days warning, 7 days critical |
| Host heartbeat | Host collector | missing > 10 min |
| Backup snapshot age | `restic1` | per-repo `stale_warning_after` |
| Backup check missing | `restic1` | no check > 6h |
| Retention run missing | `restic1` | > 26h |
| Rclone sync missing | `restic1` | > 2x configured interval |
| Inventory stale | Host collector / exporter | > 48h |
| Actionable CVE | Trivy | critical + fixed + public/VPN exposure immediate; new high daily |
| Security updates pending | Host collector | > 0 for 7 days |
| Reboot required | Host collector | > 7 days |
| Major component update available | Update/feed check | behind latest security release |
| Disk usage | Host collector | 80% warning, 90% critical |

Run **two** backup rules:

- **Snapshot stale:** the latest snapshot is older than the SLO.
- **Check missing:** the backup checker has not reported recently.

The second rule is the dead-man switch that was missing when `dockerhost2` could not reach `restic1`.

## Monitor naming

Kuma exposes tags as labels on `/metrics`, but the monitor name is the stable
join key for the rack UI. Keep it stable and documented:

```text
host/<host>
host/<host>/<service>
dns/<resolver>
tls/<host>/<name>
backup/run
backup/fresh
backup/retention
backup/rclone
inventory/export
inventory/<host>
security/trivy
security/cve
update/<host>/reboot
update/<host>/security
update/<component>
```

The naming convention is canonical here and mirrored in
[`context/monitoring/README.md`](monitoring/README.md). Renaming a monitor means
updating the UI mapping in the same change. A paired check can warn when a
mapped monitor disappears from `/metrics`.

## Data contracts

Keep these boring and versioned. No secrets, no credential-bearing repository URLs, no unnecessary IPs.

```json
// inventory.declared.json
{
  "schemaVersion": 2,
  "generatedAt": "...",
  "commit": "...",
  "hosts": [
    {
      "id": "dockerhost2",
      "role": "docker",
      "exposure": "vpn",
      "managed": true,
      "services": ["immich", "paperless"]
    }
  ]
}
```

```json
// inventory.observed.json
{
  "schemaVersion": 1,
  "host": "dockerhost2",
  "collectedAt": "...",
  "containers": [
    { "name": "immich-server", "image": "...", "tag": "v3", "digest": "sha256:..." }
  ],
  "ports": [{ "port": 2283, "proto": "tcp", "process": "docker-proxy" }],
  "securityUpdates": 3,
  "rebootRequired": false
}
```

```json
// backups.json
{
  "schemaVersion": 1,
  "checkedAt": "...",
  "repos": [
    {
      "repo": "dockerhost2/immich",
      "lastSnapshot": "...",
      "ageSeconds": 5400,
      "snapshotCount": 42,
      "sizeBytes": 123456789,
      "checkStatus": "ok"
    }
  ]
}
```

```json
// security.json
{
  "schemaVersion": 1,
  "scannedAt": "...",
  "findings": [
    {
      "cve": "CVE-...",
      "severity": "HIGH",
      "package": "nginx",
      "installed": "1.24.0",
      "fixed": "1.26.0",
      "component": "immich-server",
      "exposure": "vpn",
      "firstSeen": "..."
    }
  ]
}
```

Trivy scans the **running digests** from the observed inventory, so no per-host agent is needed and floating tags still have identity. Full SBOMs stay as artifacts; `security.json` carries only actionable findings.

## Transport and network

- **Kuma push** for host-local and job facts. One token per monitor. Set the heartbeat interval above the job cadence and use retries to avoid flapping.
- **JSON snapshots** live on the appliance volume and are served read-only. The app reads them locally; external consumers need a deliberate route.
- **Optional Prometheus** later: scrape Kuma `/metrics` and receive collector metrics through Pushgateway. Keep Kuma as the alert path; do not add Alertmanager until grouping or dedupe is actually needed.
- **Internal reachability:** the appliance has one dedicated, toggleable VPN peer. Prefer push-first from internal hosts, which keeps the gateway from initiating broad LAN access. If Kuma probes actively, restrict the peer to the required subnets and ports with an internal firewall allowlist.
- **Split tunnel:** `AllowedIPs` covers only internal subnets. The default route stays on the host so Kuma can still send notifications if the tunnel is down.
- **Exposure:** only the app is public, via Caddy with auth. Kuma stays loopback/VPN-only.
- Do not put kernel WireGuard inside the `add_website` runtime. The appliance is a dedicated rootful Compose stack; it is not the website runtime.

## Alerting and dead-man

- **Primary channel: e-mail from Uptime Kuma**, using an SMTP relay reachable
  without the VPN.
- Optional additive app notification: Kuma webhook to loopback-only,
  authenticated `rackview`. It must not be in the alert path; if `rackview` is
  down or rejects a delivery, Kuma mail still fires.
- Include the outcome and last successful timestamp in the message.
- Use Kuma maintenance windows for planned work.
- Keep one alert path. If CVE volume later demands grouping, dedupe, or inhibition, add Prometheus/Alertmanager then; do not run both from day one.
- **External dead-man:** Kuma (or an outside cron) pings an external service. If Kuma or the appliance dies, the alert comes from outside.

## Operations and security

- Back up Kuma's SQLite database consistently (`sqlite3 ... ".backup"` or a brief stop). Uploads, screenshots, and regenerated JSON snapshots are not part of the backup.
- Pin Kuma to 2.x and a digest; pin the WireGuard sidecar image too.
- Ensure NTP on the gateway and `restic1`; age calculations depend on it.
- Enable a Kuma API key for `/metrics`; never put admin credentials in a scrape config.
- Keep Kuma admin loopback/VPN-only. The app is the only public surface and handles auth.
- Store push tokens, the API key, app auth secrets, and the WireGuard key in root-managed files with restrictive modes.
- Treat the appliance as a public host with a route into the private network: dedicated peer, narrow firewall allowlist, read-only credentials, and a documented revoke procedure.
- Retain JSON and SBOM artifacts long enough to compare scans and show history; define a retention limit so the gateway disk does not fill up.

## Existing gaps to resolve

- **Unmanaged hosts:** `dockerhost1`, `backup2`, and `james` now live in the `unmanaged` group in `inventory/hosts.yml` with their local and VPN addresses. Probe them as unmanaged hosts. `autoinstall-seed` remains a non-host DNS-only name.
- **Existing observability:** `grafana.lan` and an InfluxDB restic repo suggest a host outside this repo. Determine whether it is usable before deploying a duplicate stack, and bring it into the inventory.
- **Reusable host facts:** `host-status` and `/var/lib/homelab/deploy-history.yml` already provide systemd and deployment context. The host collector should reuse them rather than invent a parallel model.
- **Restic server metrics:** `add_restic_server_prometheus` exists but is disabled. Consider enabling it only when Prometheus is added.
- **Backup operating state:** document that production timers are active even though the repo declares them disabled. The observed backup check is the authority for freshness.

## Potential improvements

### Kuma UI over VPN

Expose Kuma's admin UI to VPN clients and link it from an admin-only `rackview`
`/kuma` route.

```text
rackview /kuma  ── redirect ──>  https://kuma.vpn.lan:8443/
                                         │
                                    Caddy (tls internal)
                                         │  only reachable over VPN
                                         ▼
                                 127.0.0.1:3001 (Kuma login)
```

- Add `kuma.vpn.lan` as a VPN-only alias for the gateway's VPN address.
- Add a Caddy site `https://kuma.vpn.lan:8443` with `tls internal` and
  `reverse_proxy 127.0.0.1:3001`.
- Add an admin-gated `/kuma` route in `rackview` that redirects to the
  configured `MONITORING_KUMA_UI_URL`.
- Keep Kuma bound to loopback and keep Kuma's own authentication enabled.
- Allow `8443/tcp` only on the VPN interface in UFW, and add assertions/tests
  rejecting a public allow.

**Open decision: accept or mitigate the UFW public-allow risk.** UFW is
configuration that someone could later change to allow `8443` publicly, exposing
Kuma's login page. Possible mitigations include binding Caddy to the VPN IP
(possibly in a separate Caddy instance so a missing VPN interface cannot break
the public site), a Caddy `remote_ip` guard, declarative public/VPN port lists
with role assertions, and `ufw status`/`ss` verification in tests. Accepting
means relying on review discipline, defense-in-depth from Kuma auth, and the
existing config tests.

**Discarded options:**

- Serve Kuma under a `/kuma` subpath on `status.co3d.eu`.
- Expose Kuma on `kuma.status.co3d.eu` with Caddy `forward_auth` and a widened
  session cookie.
- Move rackview under `/rackview` and serve Kuma at the root of `status.co3d.eu`.
- Expose Kuma on a second public HTTPS port with short-lived rackview grants.
- Put a rackview connection-tracking reverse proxy in front of Kuma.
- Embed Kuma in an iframe at `status.co3d.eu/kuma` with Kuma auth disabled.
- Terminate TLS directly in the Go backend.

## Phases

### Phase 0 - Decisions and contracts

- [x] Confirm the appliance host, notification channel, and whether Prometheus is in or out for the first cut.
- [x] Freeze the monitor naming convention and publish it in `context/`.
- [x] Define the JSON schemas for declared inventory, observed inventory, backups, and security.
- [x] Define the CVE relevance policy: severity floor, fixed-only, exposure weighting, allowlist with expiry.

**Host**

- The appliance lives on the public gateway host(s) in the `monitoring` group.
  It stays independent of the hypervisor and home network so it can observe outages there.
- Prometheus is out of the first cut; Kuma stays the only alert path.
- The Compose project and host directory stay `monitoring` /
  `/opt/monitoring`. The stack is called the monitoring appliance.
- The Go app is **`rackview`**, declared-inventory
  service and public surface `https://status.co3d.eu`.
- Appliance-level names keep the `monitoring` prefix (`MONITORING_*` env vars,
  `/opt/monitoring`, `monitoring-snapshot`, `monitoring-restore`).

**Notifications**

- Primary channel: e-mail sent by Uptime Kuma. It carries up/down, heartbeat,
  and freshness alerts. The SMTP relay must be reachable without the VPN.
- Optional additive app notification: Kuma webhook to loopback-only,
  authenticated `rackview` using a shared secret from the host vault. It is
  not in the alert path: if `rackview` is down, slow, or rejects the delivery,
  Kuma still sends mail. Duplicate or out-of-order deliveries are idempotent.
  Deferred until the app service is deployed; no webhook route exists yet.

**Contract policy**

The JSON contracts are not frozen ahead of their producers.
`inventory.observed.json`, `backups.json`, and `security.json` follow the shape
their collectors and consumers need, and get documented/versioned when the
producer exists. `inventory.declared.json` already has a schema; image and
package versions are observed/SBOM data, not part of it.

Rules for every contract:

- Standalone document, versioned with `schemaVersion`; a shape change means a
  version bump and matching consumer change (`inventory.declared` is currently
  version 2).
- No secrets, vault values, credential-bearing repository URLs, or unnecessary
  IP addresses.
- Declared intent and observed reality stay separate documents.
- The producer validates JSON before publishing; examples get CI validation
  once a schema is fixed. A consumer rejects unsupported versions.

**CVE and update policy**

Risk is weighted by asset role and exposure, not raw CVSS alone.

| Asset | Priority concerns |
| --- | --- |
| Proxmox / hypervisor | Container or VM escape, host kernel/driver, virtualization daemon compromise. `n2`/`n5` must never be reachable from the gateway directly, including over VPN. Mitigation: no Proxmox VPN overlay or gateway VPN route to the Proxmox LAN; monitor them by Push from `admin1`. |
| Public gateway | RCE, auth bypass, path traversal, TLS/proxy request handling; Caddy, wg-easy, nginx, `rackview`, loopback Kuma |
| Docker / application hosts | RCE reachable from app exposure, container escape, data/secret disclosure, auth bypass |
| Backup, DNS, admin | Credential/backup integrity, repository tampering, DNS poisoning, RCE |
| Everything else | Severity plus exposure (`public` > `vpn` > `internal`) |

- Fixed versions are actionable by default. No-fix findings escalate only for
  a high-risk asset or active exploitation, with a compensating control and
  review date.
- Critical/High with a fix and public or VPN exposure is immediate;
  internal-only and lower severity are batched.
- Allowlist entries name the finding/package, reason, owner, and expiry; expired
  entries re-alert. No permanent blanket ignores.
- Keep `firstSeen` to separate new findings from standing noise.
- Track concrete operational signals separately from CVEs: reboot required
  > 7 days, pending security updates > 7 days, and declared major components
  behind the latest security release (wg-easy, Caddy, nginx, Uptime Kuma,
  `rackview`, Immich, Paperless, restic/rest-server, rclone, base OS, primary
  runtime/npm production dependencies).
- First collector can use apt/Ubuntu security state, reboot flags, and Trivy
  against observed image digests; vendor feed checks cover components scanners
  cannot see.

**Publisher advisory and release sources**

Feeds feed the update/security check; they are not a second alert channel.
Prefer a machine-readable advisory/release feed, fall back to the official
advisory page.

| Component | Publisher source |
| --- | --- |
| Caddy | GitHub Security Advisories `https://github.com/caddyserver/caddy/security/advisories`; security fixes also in GitHub Releases (`https://github.com/caddyserver/caddy/releases.atom`); Go module advisories via OSV (`github.com/caddyserver/caddy/v2`). No separate Caddy security mailing list. |
| nginx | Official advisories `https://nginx.org/en/security_advisories.html` (CVE and fixed versions per branch). Old mailing lists retired in 2025; GitHub repo has no published advisories. |
| wg-easy | GitHub Releases `https://github.com/wg-easy/wg-easy/releases` and Security Advisories `https://github.com/wg-easy/wg-easy/security/advisories`; also in GitHub Advisory Database/OSV. |
| Uptime Kuma | GitHub Releases `https://github.com/louislam/uptime-kuma/releases` and Security Advisories `https://github.com/louislam/uptime-kuma/security/advisories`; release notes call out security fixes. |
| Immich | GitHub Security Advisories `https://github.com/immich-app/immich/security/advisories` and Releases. |
| Paperless-ngx | GitHub Security Advisories `https://github.com/paperless-ngx/paperless-ngx/security/advisories` and Releases. |
| `rackview` Go modules | `govulncheck` / OSV against `go.mod` and `go.sum`; Go security releases for the pinned toolchain. |
| Kuma bundled npm deps | Container SBOM plus OSV/GitHub Advisory Database; subscribe only to primary runtime packages, not every transitive package. |
| Host OS / packages | Ubuntu security notices and apt security updates; Trivy rootfs/package scan where practical. |
| Container images | Trivy scan of running digests from `inventory.observed.json` (OSV/GHSA/NVD data). |

### Phase 1 - Gateway appliance and Kuma base

- [ ] Choose the gateway and confirm CPU, memory, disk, and provider uptime are adequate.
- [x] Add an `add_monitoring` role (or equivalent) that owns `/opt/monitoring`, the Compose project, the data directory, and the `.env` file.
- [x] Add the WireGuard sidecar or a host-level peer. Use a dedicated peer, split tunnel, and a toggle/revoke procedure.
- [x] Run Kuma pinned to 2.x, with a persistent `/app/data` volume, loopback-only port, and healthcheck.
- [x] Add the app image delivery path: compile on the controller, copy the
      binary, and build the lightweight runtime image on the host.
- [x] Configure the Caddy route `status.co3d.eu` → `127.0.0.1:3002` and reserve
      the name from website publishing.
- [ ] Add the snapshots volume and decide whether the app or a tiny static service serves it.
- [ ] Configure one notification channel and send a test alert.
- [ ] Add an external dead-man heartbeat.
- [x] Back up the Kuma database; uploads/screenshots and regenerated JSON snapshots are excluded. Snapshot staging, restic client, admin scripts, timer, and a verified restore are live; the restic1 retention run is still pending.
- [ ] Document the monitor list and the click-ops reality.
- [ ] Test: gateway reboot, VPN down, and home/hypervisor outage. Alerts must still leave the appliance.

### Phase 2 - Availability

- [ ] Add host reachability checks for every managed host.
- [ ] Forward PXE monitoring through Push from `admin1`; `n2`/`n5` must never be reachable from the gateway, including over VPN.
- [ ] Add service checks for Paperless, Immich, Grafana, Caddy public sites, the VPN UI, the rest-server, and both Unbound resolvers.
- [ ] Add DNS canaries through the FritzBox and each Unbound resolver.
- [ ] Add TLS expiry checks for public and internal names.
- [ ] Add the unmanaged hosts (`dockerhost1`, `backup2`, `james`) as probes.

### Phase 3 - Job heartbeats

- [ ] Install a host collector heartbeat on each managed host.
- [ ] Add the backup check heartbeat from `restic1`.
- [ ] Add retention and rclone heartbeats from `restic1`.
- [ ] Add inventory export and Trivy scan heartbeats.
- [ ] Confirm that a missing heartbeat alerts, not just a pushed `down`.

### Phase 4 - Backup freshness

- [x] On `restic1`, run `restic snapshots --json` for every configured repo on a schedule inside the Go status service.
- [x] Expose `backup/run` and `backup/fresh` over read-only HTTP; monitor URLs are documented in [`context/guides/rest-server-role.md`](guides/rest-server-role.md).
- [x] Publish `backups.json` with age, count, size, and check status over HTTP for `rackview`.
- [x] Add the two-rule alert policy: stale snapshot and missing check.
- [ ] Verify that the rclone off-site-copy is recent
- [x] Verify that no repository password leaves `restic1`.

### Phase 5 - Inventory

- [x] Define the `inventory.declared.json` contract and the export plan; see
      [`context/monitoring/contracts/`](monitoring/contracts/README.md) and
      [`context/llm/monitoring-inventory-export.md`](llm/monitoring-inventory-export.md).
- [x] Generate the declared inventory during `add_monitoring` from
      `monitoring` metadata in `inventory/hosts.yml`, with exposure derived
      from the network shape and unmanaged status from the `unmanaged` group.
- [ ] Consider declaring public `co3d.eu` network info in `hosts.yml` instead of
      inferring public exposure from the absence of a non-VPN network address.
- [x] Publish `inventory.declared.json` into the app snapshot directory.
      It is regenerated on every deployment and deliberately not backed up or
      restored.
- [x] Generate the same declaration on every monitoring host; no app-host gate.
- [x] Declare unmanaged hosts in `inventory/hosts.yml` under the `unmanaged` group so local and VPN addresses share the host inventory.
- [ ] Add full JSON Schema validation and an example-based test to CI.
- [ ] Add the host collector for observed state: OS, kernel, containers and digests, ports, units, security updates, reboot flag.
- [ ] Publish `inventory.observed.json`.
- [ ] Reconcile the declared/observed split for backup timers and document it.

### Phase 6 - Security and CVE

- [ ] Run Trivy centrally against the running image digests from the observed inventory.
- [ ] Scan the host rootfs where practical, or use pending security updates as the host-package signal.
- [ ] Publish `security.json` with first-seen timestamps and fixed versions.
- [ ] Add the relevance policy and allowlist.
- [ ] Weight findings by asset role and exposure.
- [ ] Add concrete operational signals: reboot required, pending security updates, and major component update drift using publisher advisory/release feeds from the Phase 0 decision record.
- [ ] Add SBOM retention and a query path for "which components use nginx?"

### Phase 7 - Optional history

- [ ] Add Prometheus only if trends, history, or grouping are needed.
- [ ] Scrape Kuma `/metrics` and receive collector metrics through Pushgateway.
- [ ] Keep Kuma as the alert path until Alertmanager is justified.
- [ ] Add Grafana only as a read layer; do not duplicate probes.

### Phase 8 - App integration

- [x] Implement the app auth foundation under `context/monitoring`: magic link,
      allowlist, registration approval, admin users/sessions, logout, tests.
      Design: [`context/monitoring/docs/authorization.md`](monitoring/docs/authorization.md).
- [x] Make the app the `status.co3d.eu` rack view: rack units from declared
      inventory, blinkenlights from Kuma `/metrics`.
- [ ] Derive rackview display types from role (router, server, storage, etc.).
- [x] Keep the app out of the monitoring data path: it only reads the JSON
      contracts and Kuma metrics, and never writes Kuma state.
- [x] Remove the CLI; allowlist and session management are in the admin web UI.
- [x] Remove Kuma uploads/screenshots from backups and stop restoring
      regenerated snapshot JSON.
- [x] Document that app secrets belong in the host `vault.yml` and add the
      placeholder vault keys.
- [x] Store identity and sessions in a separate `app.db` with SQLite via a
      pure-Go driver; document that it is not a monitoring data store.
- [x] Add the Go toolchain to the dev container and verify it in
      `tests/verify-devcontainer.ps1`.
- [x] Choose the public hostname `status.co3d.eu`; add the Caddy route to
      `127.0.0.1:3002` and reserve the name from website publishing.
- [x] Generate the declared inventory identically on every monitoring host and
      include it in the snapshot; no per-host declaration difference.
- [ ] Decide the SMTP relay. It must be reachable without the VPN, otherwise a
      tunnel outage also locks people out.
- [x] Build the app image from the controller-compiled binary and add the
      `app` service to `/opt/monitoring/docker-compose.yml` on loopback.
- [x] Render `app.env` from the host vault
      (`add_monitoring_smtp`, `add_monitoring_app_kuma_api_key`) during
      deployment; never commit those values.
- [ ] Add `/opt/monitoring/data/app/app.db` to `monitoring-snapshot` with
      SQLite's online backup API and verify a restore.
- [x] Add the Kuma `/metrics` reader and map `host/<id>` and
      `host/<id>/<service>` monitors to rack lights.
- [x] Confirm that the app consumes only Kuma `/metrics` and the JSON contracts on localhost.
- [ ] Keep Kuma admin private; the app is the only public surface.
- [ ] Verify that the app can be rebuilt or upgraded without restarting Kuma or
      losing sessions. The auth test covers the session half; the deploy test is
      still missing.

## Open decisions

| Decision | Recommendation |
| --- | --- |
| Internal reachability | Push-first from hosts; active probes only with a narrow firewall allowlist |
| Artifact retention | Define a limit for JSON and SBOMs before enabling Trivy |

- **Split tunnel is mandatory for alerting.** If all traffic goes through the VPN, a tunnel failure also silences notifications.
- **The backup check depends on `restic1`.** The "check missing" rule must alert when the checker itself dies.


> - `upload/`, `screenshots/`,
Why is there upload and screenshots?

> 3. Run `add-restic-client.yml -Limit gateway1` to install restic and the timer.
TODO / check

- README.md
> Rack and monitor naming
TODO: read

## Risks

- **Proxmox reachability.** `n2`/`n5` must never be reachable from the gateway directly, including over VPN. Mitigation: no Proxmox VPN overlay or gateway route to the Proxmox LAN; forward PXE monitoring through Push from `admin1`. The public gateway inventory verification warns if a Proxmox host declares a `.vpn.lan` address or a gateway VPN `AllowedIPs` covers it.
- **Kuma has no CRUD API.** Monitor and SMTP notification configuration is click-ops. Mitigate with a documented list, the shared `add_monitoring_smtp` values as the source of truth, and a backed-up data volume.
- **Kuma SQLite backup consistency.** The snapshot script uses SQLite's online
  backup API; do not copy a live database directly.
- **CVE noise.** Without fixed-only, severity, exposure, first-seen, and an allowlist, the alerts will be ignored.
- **Inventory export can leak secrets.** Whitelist fields; never export vault values or credential-bearing URLs.
- **Time drift breaks age math.** Ensure NTP.
- **Gateway disk.** SBOMs and JSON history need retention.
- **The pure-Go SQLite driver pulls a sizeable module tree.** Pin `go.mod` and
  `go.sum`, run `go mod verify` in the image build, and rebuild on Go security
  releases. Keep the identity schema tiny.

## Suggested commits

```text
docs: add monitoring infrastructure plan
feat(monitoring): deploy gateway monitoring appliance
feat(monitoring): add availability probes
feat(restic): push backup freshness from restic1
feat(monitoring): export declared and observed inventory
feat(monitoring): scan running images with trivy
feat(monitoring): add app auth foundation
```
