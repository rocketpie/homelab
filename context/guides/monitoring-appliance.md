# Monitoring Appliance

This is the first cut of [`context/TODO-monitoring.md`](../TODO-monitoring.md)
on `gateway1`. It delivers the Uptime Kuma base only.

## What runs

`add_monitoring` owns one rootful Compose project at `/opt/monitoring`:

```text
/opt/monitoring/
  docker-compose.yml        Kuma only
  .env                      Kuma environment, mode 0600
  data/kuma/                SQLite database and uploads
```

Uptime Kuma 2.5.13 is pinned by tag and manifest digest. The admin UI is
published on `127.0.0.1:3001` only; it never reaches the public network and
needs no firewall change.

`gateway1` is in the `monitoring` inventory group, so
`add-public-gateway.yml` deploys the role automatically. No permanent Caddy
route is created.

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

`/opt/monitoring/data/kuma` contains a live SQLite database. Do not copy it
blindly. Stop the container or use `sqlite3 ... ".backup"` before archiving.
Backup wiring is not part of this first cut.

## Deliberately not in this cut

- WireGuard sidecar; the plan prefers push-first heartbeats, and `gateway1` is
  not a VPN host
- public app and `/api/state`
- snapshot/JSON volume and static server
- host collector, backup checker, and Trivy
- external dead-man heartbeat
- Kuma backup job and retention limits

## Next steps

1. Add the first notification channel and send a test alert.
2. Add availability probes for the public routes and DNS resolvers.
3. Add push heartbeats from internal hosts and `restic1`.
4. Add the external dead-man heartbeat before treating Kuma as the alert path.
5. Decide where the appliance data directory is backed up.
