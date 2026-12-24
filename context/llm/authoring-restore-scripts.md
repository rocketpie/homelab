# Authoring Restore Scripts

Apps with mutable state such as SQLite databases and data directories need an
app-specific restore wrapper around the generic `restic-restore-<name>` helper.
The wrapper owns the live service lifecycle and must not restore directly over
live data.

## Restore Flow

1. **Restore into staging.**
   - Snapshots should target a staging path separate from live data.
   - Invoke the generic restore helper in foreground and non-interactive mode
     so the wrapper owns the only confirmation prompt.
   - Do not require the live database or directory to exist first. A recovery
     on a fresh host is supposed to create live data from the snapshot.
2. **Verify the staged data.**
   - Check that the required database or files exist in staging and are
     non-empty.
   - Run any cheap app-specific checks before touching live data.
   - On failure, exit non-zero and leave live data and services untouched.
3. **Prompt once with an accurate warning.**
   - Show the repository, snapshot, staging path, and the exact live paths that
     will be replaced.
   - State that the live data will be replaced and which services will stop and
     restart.
   - Default to no. Cancellation must leave live data untouched.
4. **On confirmation, replace and restart.**
   - Stop the application or containers.
   - Sync staging to live with `rsync -a --delete`, so stale live files
     including SQLite sidecars are removed.
   - Apply the fixed ownership and permissions for that project.
   - Start the application or containers again.

## Ownership and Permissions

Ownership and permissions are fixed project settings, not values derived from
an existing live file or directory. Define them in role defaults and render
them into the restore wrapper.
A fresh host has no live file, and an accidentally wrong live owner should be replaced by
the expected setting.

## Backup and Staging Hygiene

- Snapshot SQLite databases with SQLite's online backup API, not a raw file
  copy.
- Remove stale SQLite sidecars (`-wal`, `-shm`, `-journal`) from staging so a
  restore cannot pick up a leftover file from an earlier snapshot.
- Keep staging root-only (`0700` directories, `0600` files).

## Shared Restore Helper Contract

`restic-restore-<name>` should:

- restore the configured repository path into staging;
- support `--foreground`;
- support a non-interactive option such as `--yes`, so app wrappers can show a
  single confirmation covering live replacement;
- describe the restore target accurately instead of warning that it replaces
  live data when it only restores staging.

## Restore Wrapper Checklist

- [ ] Fresh host with no live database restores successfully.
- [ ] Missing or empty staged database aborts before services stop.
- [ ] Cancellation leaves live data untouched.
- [ ] Confirmed restore stops services, replaces live data, applies fixed
      ownership and permissions, and restarts services.
- [ ] Stale SQLite sidecars do not survive in staging or live data.

## Examples

- `playbooks/roles/add_monitoring/templates/monitoring-restore.sh.j2`
- `playbooks/roles/add_vpn_gateway/templates/vpn-gateway-restore.sh.j2`
