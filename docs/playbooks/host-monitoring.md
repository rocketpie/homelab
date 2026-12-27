# Host Monitoring

The `add_host_monitoring` role installs a small read-only Go agent on
auto-update hosts. It exposes two status endpoints on the host's VPN address so
Uptime Kuma can probe them directly:

- `GET /autoupdate` on port `5747`
- `GET /reboot` on port `5747`

Both return `200` when healthy and `503` when the check fails. The status check
runs every 15 minutes in the background and responses are cached. A result
older than `checkMaxAge` also returns `503`, so a stopped checker cannot keep
reporting success.

## Automatic updates

`/autoupdate` does not invoke APT or refresh package lists. It reads systemd
state for the package-list and unattended-upgrade timers and services:

- Both timers must be enabled and active.
- A timer whose next scheduled run is overdue beyond `overdueGrace` fails.
- A service run triggered since the current boot must complete successfully.
- A run still inside `runGrace` is reported as awaiting completion.
- A failed run returns `503`; the latest `ERROR` line from the unattended
  upgrades log is included as diagnostic detail when available.

Because health follows the timers' own schedules, it does not assume a fixed
refresh interval. Missing log files do not fail a healthy run; the systemd
result is authoritative.

## Reboot required

`/reboot` returns `503` as soon as `/run/reboot-required` exists. There is no
grace period or age tracking. It returns `200` after the host reboots and the
marker disappears.

## Deployment

The role is included by the automatic-update plays:

- `playbooks/add-autoupdate.yml`
- `playbooks/add-vm.yml` when automatic updates are enabled for the VM
- `playbooks/add-public-gateway.yml`

It listens on `network.vpn.lan` by default, falling back to `127.0.0.1` when
the host has no VPN address. The operator still configures the matching Kuma
HTTP monitors; no push tokens or inbound forwarding are involved.
