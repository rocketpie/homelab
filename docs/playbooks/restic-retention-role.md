# Restic Retention Role

The `add_restic_retention` role installs `restic`, renders a single
maintenance script that loops over configured repositories, and schedules it
with a systemd timer.

## Assumptions

- the role runs on Linux hosts
- retention operates on the local on-disk repository paths under
  `add_restic_retention_root_dir`
- the service runs as `add_restic_retention_service_user`
- repository passwords are provided from the host vault through
  `add_restic_retention_repository_passwords`
- the timer is enabled after install

## Configuration

Repository entries and password configuration are documented in
[`use-restic-server.md`](../guides/use-restic-server.md#server-side-retention-config).

## Warnings

The role warns when:

- an enabled repository has no repository password configured yet
- a configured repository does not exist yet
- an existing on-disk repository has no retention configuration

Repositories without passwords and configured-but-missing repositories are
skipped by the runtime maintenance script until they are fully ready.
