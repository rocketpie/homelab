# Monitoring Appliance

This is the first cut of [`context/TODO-monitoring.md`](../TODO-monitoring.md)
on `gateway1`. It delivers the Uptime Kuma base plus the VPN and restic backup
path.

## What runs

`add_monitoring` owns one rootful Compose project at `/opt/monitoring`:

```text
/opt/monitoring/
  docker-compose.yml        Kuma only
  .env                      Kuma environment, mode 0600
  data/kuma/                SQLite database and uploads
  backup/                   consistent staging copy for restic, mode 0700
```

Uptime Kuma 2.5.13 is pinned by tag and manifest digest. The admin UI is
published on `127.0.0.1:3001` only; it never reaches the public network and
needs no firewall change.

`gateway1` is in the `monitoring` inventory group, so
`add-public-gateway.yml` deploys the role automatically. No permanent Caddy
route is created.

## VPN

`gateway1` gets a dedicated WireGuard client from `add_vpn_client`. The peer is
used for the backup path and for internal probes. 

DNS is split: the original WireGuard `DNS =` line is stripped, then the role
installs a `resolvectl` hook that sends only `~vpn.lan` queries to the VPN
resolvers. Public DNS stays on the physical link, so the host can still resolve
and send notifications when the tunnel is down.

Verify after a run:

```bash
ip -brief addr show co3d
resolvectl dns
resolvectl domain
resolvectl query backup.vpn.lan
resolvectl query example.com
curl -sS -o /dev/null -w '%{http_code}\n' http://backup.vpn.lan:8000/
```

A rest-server response of `401` is expected without credentials.

## Access

Use an SSH tunnel from the dev container or workstation:

```bash
./ssh-connect.ps1 gateway1 -L 3001:127.0.0.1:3001
```

Then open `http://127.0.0.1:3001` locally. The first visit shows Kuma's setup
wizard. Create the admin account and a notification channel there.

The monitor list is click-ops. Keep names stable using the convention in
`context/TODO-monitoring.md`; the name is the join key for later JSON/UI work.

## Validation

```bash
sudo docker compose -f /opt/monitoring/docker-compose.yml ps
sudo docker compose -f /opt/monitoring/docker-compose.yml logs --tail=100
sudo curl -fsS http://127.0.0.1:3001/ >/dev/null && echo kuma-ok
sudo ls -la /opt/monitoring /opt/monitoring/data/kuma
```

The image carries its own healthcheck, so `docker compose ps` should report
`healthy` after the start period.

## Backups

`/opt/monitoring/data/kuma` contains a live SQLite database in WAL mode. Do not
copy it directly.

`monitoring-snapshot` runs as the restic pre-command and writes a consistent
copy to `/opt/monitoring/backup`:

- `kuma.db` via SQLite's online backup API
- `upload/`, `screenshots/`, and `docker-tls/`
- `db-config.json`

The restic client backs up that staging path to the `monitoring` repository on
`restic1`:

```text
rest:http://<gateway1>:<password>@backup.vpn.lan:8000/gateway1/monitoring
```

The backup timer is `restic-backup-monitoring.timer` (daily at 03:30 with a
15-minute randomized delay). The admin wrappers are installed in `/root`:

```text
restic-backup-monitoring
restic-restore-monitoring
monitoring-restore
start-restic-backup-monitoring
stop-restic-backup-monitoring
```

`restic-restore-monitoring` restores the staging copy. `monitoring-restore`
wraps it, stops Kuma, copies the restored staging data into the live directory
with the container's ownership, removes stale WAL files, and starts Kuma again.

The rest-server needs a `gateway1` user and a `monitoring` repository. The same
rest password must be set in `gateway1`'s rest-server entry, and the restic
repository password must match the retention entry for `gateway1/monitoring`.

The code is wired, but on a fresh host the restic client and timer are not
enabled until those placeholders are replaced and the repository is initialized.

First-time setup:

1. Replace the placeholder credentials in the gateway1 and restic1 vaults.
2. Run `add-rest-server.yml -Limit restic1 -Tags restic_users` to 
update rest-server user and retention config without rebuilding rest-server.
3. Run `add-restic-client.yml -Limit gateway1` to install restic and the timer.
4. Initialize the repository once from gateway1:

```bash
sudo bash -c 'set -a; . /etc/restic-client/repos.d/monitoring.env; set +a; restic init'
```

5. Run `restic-backup-monitoring` manually and confirm the snapshot exists
   before leaving the timer enabled.

## Deliberately not in this cut

- public app and `/api/state`
- snapshot/JSON volume and static server
- host collector, backup checker, and Trivy
- external dead-man heartbeat
- broad LAN access from the gateway peer

## Next steps

1. Add the first notification channel and send a test alert.
2. Add availability probes for the public routes and DNS resolvers.
3. Add push heartbeats from internal hosts and `restic1`.
4. Add the external dead-man heartbeat before treating Kuma as the alert path.
5. Confirm restic retention and the pCloud mirror cover the new repository.
