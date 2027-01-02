# Login Host Status (MOTD)

`playbooks/configure-motd.yml` applies the `configure_motd` role
to replace the stock Ubuntu MOTD with a custom login overview.

Run it with:

```powershell
pwsh run.ps1 configure-motd.yml -Limit <host>
```

## Output

`/etc/update-motd.d/60-host-status` is the only MOTD script left in
`/etc/update-motd.d`. It prints:

- **Host**: inventory hostname and installed roles from
  `/var/lib/homelab/deploy-history.yml` (normalised, e.g. `restic-client`)
- **Services**: every service planned in the inventory `monitoring.services`
  list shown as `installed` or `MISSING`, with its relevant systemd units
  indented below and their enabled/active state
- **Resources**: use and free space/percentage for `/` and `/media/*` mounts
- **Network**: inventory-defined addresses by label (`lan`, `vpn.lan`, ...),
  with `MISSING (<ip>)` when not present, and any other live non-loopback IPv4
  address labeled `unknown`
- **Updates**: apt timer unit status, last package-list refresh age, last
  unattended-upgrade age/result, and whether a reboot is required (with package
  names when readable)
- **Deployment history**: deployment count with the most recent entry and a
  single `cat` command for the full file

The script is self-contained and root-owned. It does not source files from a
user home, call `sudo`, run `apt`, or make network requests. Missing tools,
unreadable files, or missing timers degrade to `unknown`/`not configured`
instead of aborting login.

## Stock MOTD suppression

The role removes all existing entries in `/etc/update-motd.d` except
`60-host-status`, including `10-help-text`, `50-motd-news`, and
`50-landscape-sysinfo`. Re-running the role removes any stock snippets restored
by package updates.

## Home symlink

When `add_admin_scripts_user` is defined for the host, the role replaces
`~/host-status` with a symlink to `/etc/update-motd.d/60-host-status`. The
service start/stop scripts installed by `add_admin_scripts` call that symlink.
