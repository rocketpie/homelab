# Rest Server Role

The `add_restic_server` role builds and installs `rest-server` from the upstream
Git repository on the target host and manages it as a systemd service.

For client usage after the server is up, see `context/guides/use-restic-server.md`.

## Assumptions

- target host is Linux `amd64`
- Go is installed from the official upstream tarball because `rest-server`
  currently requires Go 1.24+ to build
- repository data lives under `add_restic_server_data_dir`, which defaults to
  `/media/backups/restic` for `restic1`
- the systemd service writes logs to journald by default via `--log -`
- on `restic1`, the service stack runs as `archivar`, and the
  role preserves the existing `add_restic_server_service_user` instead of
  trying to convert it into a dedicated system account

## Auth required

Before running `playbooks/add-rest-server.yml`, provide
`add_restic_server_htpasswd_entries` in the host vault with plaintext `user` and `password` keys.

The role intentionally requires authentication and refuses to start
`rest-server` without htpasswd entries.

## Adding a repository user and retention without rebuilding

Adding a backup source does not require the full `add-rest-server.yml` run. The
repository itself is created from the client with `restic init`; the server only
needs the matching htpasswd user and, if retention is enabled, the retention
repository entry.

Use the normal runbook with the `restic_users` tag:

```bash
pwsh run.ps1 add-rest-server.yml -Limit restic1 -Tags restic_users
```

That path:

- reconciles the htpasswd file against the vault
- re-renders the retention repository list and password env files
- restarts `rest-server` or the retention timer only when their inputs change
- does not run `apt`, download Go, or rebuild `rest-server`
- skips the retention package install when `restic` is already installed

Use `-Tags restic_retention` for retention only.

The host vault must list every user that should remain in the htpasswd file.
The role is declarative, so a user missing from the vault is removed and an
existing password is replaced by the vault value.

## Backup age monitoring

The `add_restic_monitoring` role owns observed backup freshness for every
enabled repository. The design is pull-based and uses read-only HTTP status
endpoints instead of Kuma push tokens, access keys, or a gateway-side token map.

### Configuration

Repository metadata stays in `add_restic_retention_repositories`. Each enabled
repository carries its own acceptable backup age next to its retention policy:

```yaml
add_restic_retention_repositories:
  - user: "dockerhost"
    repository: "immich"
    enabled: true
    stale_warning_after: "2d"
    forget_args:
      - "--keep-within"
      - "7d"
      - "--keep-weekly"
      - "4"
      - "--keep-monthly"
      - "6"
      - "--prune"
```

`stale_warning_after` accepts a positive integer duration with an `h` or `d`
suffix, for example `36h`, `2d`, or `7d`. Only `enabled` repositories are
checked.

### Checker and data contract

A Go status service runs a check loop on a configurable interval. 
It runs `restic snapshots --json` against each enabled repository. 
It records the latest snapshot time, age, count, and size, plus the overall check
time and per-repo check status. results are kept in memory and served via http.

`GET /backups.json` serves the read-only observed status for `rackview`:

```json
{
  "schemaVersion": 1,
  "checkedAt": "...",
  "repos": [
    {
      "repo": "dockerhost/immich",
      "lastSnapshot": "...",
      "ageSeconds": 5400,
      "snapshotCount": 42,
      "sizeBytes": 123456789,
      "staleWarningAfterSeconds": 172800,
      "checkStatus": "ok"
    }
  ]
}
```

The document contains no secrets, vault values, credential-bearing repository
URLs, or host paths.

The checker also treats a missing or stale `checkedAt` as a failure, with a
default freshness window of 6h.

### Read-only HTTP listener

The `restic-monitoring` service binds only to its VPN address on port `5747`.
It needs no authentication because it exposes only non-secret status data,
and it is not reachable from the public internet.

Endpoints:

| Endpoint | Response |
| --- | --- |
| `GET /backup/run` | `200` if the checker recently completed and all `snapshots --json` checks succeeded; `503` if the checker is stale or a repo check failed. |
| `GET /backup/fresh` | `200` if every enabled repo's latest snapshot is at most its `stale_warning_after`; `503` if any repo is stale, missing, or errored. |
| `GET /backup/rclone` | `200` if the last `rclone-sync.service` run succeeded within `add_restic_monitoring_rclone_stale_after`; `503` if missing, failed, or stale. |
| `GET /backups.json` | `200` with the observed `backups.json` contract; `rackview` fetches this via `MONITORING_BACKUPS_URL`. |

The `/backup/run` and `/backup/fresh` failure responses use a short
human-readable text body naming the affected repo, its age, and its threshold,
for example:

```text
stale repositories:
dockerhost2/immich: 41h (max 2d)
```

### Kuma and rackview integration

Kuma on the gateway polls HTTP monitors, with no push tokens or per-repo
monitors:

| Monitor | URL |
| --- | --- |
| `backup/run` | `http://backup.vpn.lan:5747/backup/run` |
| `backup/fresh` | `http://backup.vpn.lan:5747/backup/fresh` |
| `backup/rclone` | `http://backup.vpn.lan:5747/backup/rclone` |

For both monitors:

- enable **Save HTTP error response for notifications**
- include `{{ heartbeatJSON.response }}` in the notification template so the
  failed repo details from the `503` body appear in the alert.

## Testing

Use `playbooks/test-restic-server.yml` for the first non-destructive validation
pass.

The `test_restic_server` role checks:
- the `rest-server` systemd unit is active
- the configured TCP port is listening
- unauthenticated HTTP access returns `401`
- authenticated HTTP access is no longer `401`
