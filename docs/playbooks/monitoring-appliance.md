# Monitoring Appliance

## Goal

Build a monitoring system that answers three questions about the homelab:

1. **What is there?** Hosts, services, DNS, VPN, public endpoints.
2. **Is it up, running and actually working?** Backup freshness, retention, rclone sync, certificate expiry, update drift.
3. **Is it safe?** Actionable CVEs and pending security updates, with enough context to know which component and exposure they affect.


## What is there? 
**rackview with declared inventory**

The `rackview` app shows a virtual rack, with servers and components as mounted units.
Monitored heartbeats from Kuma are mapped on top as blinkenlights.

`add_monitoring` generates an inventory export:
`/opt/monitoring/data/snapshots/inventory.declared.json`. 

Hosts come from `inventory/hosts.yml`, with role and services declared on each
host; unmanaged hosts are in the `unmanaged` group. The primary function of
`role` is display and risk classification: rackview uses it for unit
ordering and label fallback. It does
not select Ansible roles or playbooks. Exposure is derived from the network
shape: no non-VPN address → `public`, local address + `network['vpn.lan']` →
`vpn`, local address only → `internal`. Image and package versions belong to the
observed inventory/SBOM, not this declaration.

It is written with `0644` files under a `0755` directory so the app can read it.
It is regenerated on every deployment and is not part of backup or restore. 
See [`docs/history/monitoring-inventory-export.md`](../history/monitoring-inventory-export.md).


## Is it up, running and actually working?
**Uptime Kuma**

Kuma's job is to collect heartbeats from everything we want to ensure. 
Like recent backups, and successful rclone syncs.

It is also the alerting provider. E-mail from Kuma is the primary notification
channel, and the SMTP relay must be reachable without the VPN. An optional
authenticated Kuma webhook to loopback `rackview` can add app notifications,
but it is additive and never in the alert path.

## Is it safe?
Tracks actionable CVEs and pending updates with asset risk and exposure
(hypervisor escape, public gateway RCE, backup/DNS integrity), plus reboot and
update signals for major components. Current policy and sources are planned in
[`docs/TODO-monitoring.md`](../TODO-monitoring.md).


## Topology

```text
public gateway (independent of the hypervisor, vpn connected)
┌─────────────────────────────────────────────────────────────┐
│ monitoring appliance: Docker Compose project                │
│      ├── Uptime Kuma (internal, notifications)              │
│      ├── rackview (public UI + auth)                        │
│      └── snapshots (static inventory data)                  │
│                                                             │
│  data/                                                      │
│    kuma/       SQLite, backed up                            │
│    snapshots/  generated JSON (not backed up)               │
└─────────────────────────────────────────────────────────────┘
        │ public 443: status.co3d.eu -> rackview
        ▼
   users / phones

external dead-man <- appliance heartbeat
```

# Networking

The appliance needs VPN access and DNS split, 
so that it can reach backup and probe hosts, while being able to send notifications when the internal network is down.

To reach Kuma directly, Use an SSH tunnel from the dev container or workstation:

```bash
./ssh-connect.ps1 <gateway-host> -L 3001:127.0.0.1:3001
```

Then open `http://127.0.0.1:3001` locally. 


## SMTP

Set `add_monitoring_smtp` in the host vault with `host`, `port`, `scheme`
(`smtp` or `smtps`), `user`, `pass`, and `from`. The role derives the rackview
SMTP URL and sender for `/opt/monitoring/app.env`; `from` may be a bare address
or `Name <address>`.

Kuma's `Email (SMTP)` notification is configured in its web UI because Kuma has
no SMTP environment variables or stable configuration API. Reuse the same
`add_monitoring_smtp` values there: `scheme: smtps` maps to TLS (465),
`scheme: smtp` maps to None/STARTTLS, and the user/password/from values map to
the matching notification fields.


## Host Filesystem

`add_monitoring` owns one rootful Compose project at `/opt/monitoring`:

```text
/opt/monitoring/
  docker-compose.yml        Kuma and rackview
  .env                      Kuma environment, mode 0600
  app.env                   rackview environment, mode 0600
  app-src/                  prebuilt rackview binary and runtime Dockerfile
  data/kuma/                SQLite database and Kuma state
  data/app/                 rackview identity database (app.db)
  data/snapshots/           published JSON contracts, including declared inventory
  backup/                   consistent staging copy for restic, mode 0700
```


## Backups

The backup timer is `restic-backup-monitoring.timer` (daily at 03:30 with a
15-minute randomized delay). The admin wrappers are installed in `/root`:

```text
restic-backup-monitoring
restic-restore-monitoring
monitoring-restore
start-restic-backup-monitoring
stop-restic-backup-monitoring
```

`monitoring-snapshot` runs as the restic pre-command and writes a consistent
copy to `/opt/monitoring/backup`:

- `kuma.db` via SQLite's online backup API
- `app/app.db` via SQLite's online backup API
- `docker-tls/`
- `db-config.json`

Stale SQLite sidecars (`-wal`, `-shm`, `-journal`) are removed from staging so
they cannot leak into a later snapshot. Uploads, screenshots, and regenerated
JSON snapshots are not backed up.

The restic client backs up that staging path to the `monitoring` repository on
the rest-server host:

```text
rest:http://<gateway>:<password>@backup.vpn.lan:8000/gateway/monitoring
```

`restic-restore-monitoring` restores the snapshot into the staging path
`/opt/monitoring/backup`; it does not touch live data. `monitoring-restore`
wraps it with a staged verify-confirm-replace flow:

1. Run `restic-restore-monitoring --foreground --yes latest` so the wrapper owns
   the single confirmation prompt. The restore does not require a live Kuma
   database, so it works on a fresh host.
2. Remove stale SQLite sidecars from staging and verify that `kuma.db` exists
   and is non-empty. A missing or empty staged database aborts before services
   stop.
3. Prompt once, naming the staging path and the live Kuma and rackview paths
   that will be replaced. Declining leaves live data and services untouched.
4. On confirmation, stop Kuma and rackview, sync staging to live with
   `rsync -a --delete`, apply fixed ownership (`root:root` for Kuma and the
   rackview data UID/GID, `10001:10001`, for app data) and permissions, and
   start both services again.

Run `restic-backup-monitoring` manually and confirm the snapshot exists before leaving the timer enabled.
