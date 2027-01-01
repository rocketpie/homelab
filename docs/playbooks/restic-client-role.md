# Restic Client Role

The `add_restic_client` role installs `restic`, renders backup and restore
scripts per configured repository, and installs disabled-by-default backup
timers that can be enabled later.

For the end-to-end procedure to add a new backup source and its server-side
retention entry, see
[`docs/guides/adding-a-restic-client-repo.md`](../guides/adding-a-restic-client-repo.md).

## Repository Config Shape

Non-secret metadata belongs in the host vars:

```yaml
add_restic_client_repositories:
  - name: "paperless"
    path: "/media/paperless-data/export"
    repository: "rest:http://{rest_username}:{rest_password}@backup.lan:8000/{rest_username}/paperless"
    backup_schedule_enabled: false
```

Repository credentials belong in the host vault:

```yaml
add_restic_client_repository_credentials:
  paperless:
    rest_username: "REST_SERVER_USERNAME"
    rest_password: "REST_SERVER_ACCESS_PASSWORD"
    repository_password: "RESTIC_REPOSITORY_PASSWORD"
```

## Repository Initialization

Run backup helpers as `add_restic_client_service_user`. 
See [Runtime Behavior](#runtime-behavior).

If the repository does not exist, the helper fails before the pre-backup
command with an instruction to initialize it explicitly:

```bash
restic-backup-<name> --init-if-missing
```

`--init-if-missing` runs `restic init` first and then continues 
with the normal pre-backup command and backup. 

Initialization is manual, so it's not accidental and silent by a scheduled backup.
Other errors, such as an incorrect password or an unreachable
server, are reported without attempting to initialize the repository.

## Runtime Behavior

Each configured repository gets:

- a `restic-backup-<name>` script
- a `restic-restore-<name>` script
- a `restic-backup-<name>.service` unit
- a `restic-backup-<name>.timer` unit

The scripts load `RESTIC_REPOSITORY`, `RESTIC_PASSWORD`, and the restore target
path from a root-managed env file.

Both helpers warn if not run as `add_restic_client_service_user`.


For backups, the generated helper also auto-discovers `.backupignore`
files in the repository `path` and its first child level, and passes each one
to restic with `--iexclude-file`. This mirrors the behavior of
`modules/restic-client/New-ResticSnapshot.ps1`.

If needed, a repository can also run one `backup_pre_command` before `restic
backup`. This is useful for applications like Paperless that need to refresh an
export directory before the filesystem backup runs.

The restore script restores with:
`restic restore <snapshot> --target / --include <path>`

It prints the configured restore target path (`RESTIC_RESTORE_PATH`) and
prompts before writing. Existing read-only files under the target are made
writable so restic can overwrite them.
The helper itself does not delete existing files, so
app-specific restore wrappers should build on it using the staged
verify-confirm-replace flow described in
[`docs/contributing/authoring-restore-scripts.md`](../contributing/authoring-restore-scripts.md):
point the repository at a staging path, invoke the helper with
`--foreground --yes <snapshot>`, verify the staged data, then prompt once and
own the live service stop, replace, ownership/permission fix, and restart.

Use `--yes` to skip the helper's confirmation prompt in non-interactive mode.
It is intended for wrappers that show their own confirmation or call the helper
from automation.

By default, `restic-restore-<name>` launches the restore in the background with
`nohup` so it keeps running if the SSH session disconnects. Output is written
under `add_restic_client_restore_log_dir`, which defaults to
`/var/log/restic-client`.

Use `--foreground` if you want to keep the restore attached to the current
terminal instead.

The backup timer is installed but disabled unless
`backup_schedule_enabled: true` is set for that repository.

Example:

```bash
restic-backup-paperless
restic-restore-paperless
restic-restore-paperless latest
restic-restore-paperless 7c9c4f15
restic-restore-paperless --foreground latest
restic-restore-paperless --foreground --yes latest
```

Example pre-backup hook:

```yaml
add_restic_client_repositories:
  - name: ...
    backup_pre_command: "/usr/local/bin/paperless-export-backup"
```

If the repository URL contains `{rest_username}` and `{rest_password}`, the role
replaces those placeholders from
`add_restic_client_repository_credentials.<name>` before writing the env file.
The helper scripts print a redacted repository string so the embedded password
is not echoed back to the terminal.

Example ignore file for excluding a generated subtree from snapshots:

```text
/thumbs
```

For hosts that also use `add_admin_scripts`, the same script name is installed
in the admin user's home directory as a wrapper, and timer start/stop helpers
are exposed as `start-restic-backup-<name>` and
`stop-restic-backup-<name>` through the normal service-group scripts.
