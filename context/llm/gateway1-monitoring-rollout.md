# Gateway1 monitoring rollout

Date: 2026-12-13
Host: `gateway1` (`gateway1.co3d.eu`, `37.120.190.139`)
Playbook: `playbooks/add-public-gateway.yml -Limit gateway1`

## Deployed

- Uptime Kuma `2.5.13`, digest-pinned, loopback `127.0.0.1:3001`, healthy
- Dedicated WireGuard peer `co3d`, overlay `10.13.0.3/32`
- Route to `10.13.0.0/24` through `co3d`; public default route unchanged
- Split DNS for `~vpn.lan` through the WireGuard resolvers; no `/etc/hosts`
  entry
- `monitoring-snapshot` and `monitoring-restore` helpers under
  `/usr/local/sbin`
- `/opt/monitoring/backup` contains a consistent SQLite copy plus Kuma uploads,
  screenshots, Docker TLS material, and `db-config.json`
- restic client wiring and rest-server retention entry for
  `gateway1/monitoring`


The netcontroller VPN services were restarted and the split-DNS query now
resolves `backup.vpn.lan` through `co3d`.

## Backup status

The restic client and admin scripts are deployed on gateway1:

- repository `rest:http://***@backup.vpn.lan:8000/gateway1/monitoring`
- repository initialized successfully
- first snapshot `a41e35ce`
- `restic check`: no errors
- restore to a temporary target: restored integrity `ok`
- `restic-backup-monitoring.timer` enabled and active, next run 03:31

Admin scripts in `/root`:

```text
restic-backup-monitoring
restic-restore-monitoring
monitoring-restore
start-restic-backup-monitoring
stop-restic-backup-monitoring
host-status
```

The retention entry for `gateway1/monitoring` is present in the restic1 host
vars. Apply the user and retention changes without a full rebuild:

```bash
pwsh run.ps1 add-rest-server.yml -Limit restic1 -Tags restic_users
```

That path skips the apt/build tasks when restic is already installed, reconciles
the htpasswd user, and re-renders the retention repository list. The backup and
rclone mirror already work without it.

## Fix found during rollout

`add_admin_scripts` assumed the `getent` cleanup check always ran. When
`ansible_user` and `add_admin_scripts_user` are both `root`, that task is
skipped and its registered result has no `rc`. The role now checks `rc is
defined` and also guards the legacy-path stat before using it.
