# Rest Server Role

The `add_restic_server` role builds and installs `rest-server` from the upstream
Git repository on the target host and manages it as a systemd service.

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

## Testing

Use `playbooks/test-restic-server.yml` for the first non-destructive validation
pass.

For client usage after the server is up, see `context/guides/use-restic-server.md`.

The `test_restic_server` role currently checks:

- the `rest-server` systemd unit is active
- the configured TCP port is listening
- unauthenticated HTTP access returns `401`
- authenticated HTTP access is no longer `401`

The authenticated probe targets a user-scoped path such as `/<username>/`.
That path works for the auth-only validation we want here, and avoids relying
on `add_restic_server` role defaults being in scope during a standalone
`test_restic_server` run. An authenticated request to `/` can still return
`401` when private repositories are enabled.
