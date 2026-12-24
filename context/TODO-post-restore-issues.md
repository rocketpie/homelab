# Gateway1 PROD re-setup 
[x] backup websites on gateway1-agent
[x] backup monitoring on gateway1-agent
[x] backup vpn on gateway2
[x] move restic1 vault data (gateway1 -> gateway)
[x] update restic1 users and retention
[x] re-setup gateway1
[x] restore vpn (scp to /opt/vpn-gateway/wg-easy/wg-easy.db)
[x] restore monitoring
[x] activate backup timers on gateway1
[x] switch vpn dns to gatway1
[x] reconnect dns, dockerhost2, james, restic1
[x] deploy websites (restore backup)
[x] test / validate
[x] re-setup gateway2-agent

# Post-Restore Issues

Issues and proposals collected during the `gateway1` re-setup and restore
workflow. These are operational fixes discovered after the recovery run.

## Monitoring restore rejects a fresh host

`monitoring-restore` failed with:

```text
Missing live Kuma database: /opt/monitoring/data/kuma/kuma.db
```

The error came from the safety guard in
`playbooks/roles/add_monitoring/templates/monitoring-restore.sh.j2`. A fresh
gateway has no live `kuma.db` yet, so the guard blocks a recovery that is
supposed to create the live data from the snapshot.

The same pattern exists in
`playbooks/roles/add_vpn_gateway/templates/vpn-gateway-restore.sh.j2` for
`/opt/vpn-gateway/wg-easy/wg-easy.db`.

Additionally, `restic-restore-<name>` prompts that it restores into the live
target path, but actually restores only the staging path. The wrappers are what
replace live data afterwards.

### Proposal

Apply the general pattern in
[`context/llm/authoring-restore-scripts.md`](llm/authoring-restore-scripts.md):

- Remove the live-database existence guard from both restore wrappers.
- Restore into the staging directory first, without touching live data.
- Verify the staged database exists and is non-empty.
- Prompt once with an accurate warning that the live Kuma/rackview or wg-easy
  data will be replaced with the restored snapshot.
- On confirmation: stop the containers, sync staging to live,
  fix ownership and permissions, and start the containers.
- Use fixed per-project ownership and permissions from role defaults: 
  `root:root` for Kuma and wg-easy, and `add_monitoring_app_data_uid`/`add_monitoring_app_data_gid`
  (`10001:10001`) for the rackview app data.
- On cancellation, leave live data untouched.
- Update `monitoring-snapshot` and `vpn-gateway-backup` so staging does not
  retain stale SQLite sidecars (`-wal`, `-shm`, `-journal`).
- Add a non-interactive option to the shared restore helper so the wrapper owns
  the single live-replacement confirmation instead of showing two prompts.
- After implementation, update `context/guides/monitoring-appliance.md` and
  `context/guides/restic-client-role.md` to describe the staged
  verify-confirm-replace flow.

## SSH host-key reset in `ssh-connect`

Reinstalled hosts leave stale host keys in `~/.ssh/known_hosts`, which currently
requires a manual dance:

```bash
ssh-keygen -R <IP>
ssh-keyscan -H <IP> >> ~/.ssh/known_hosts
```

The Ansible failure is also hard to act on:

```text
Failed to connect to the host via ssh: ssh_askpass: exec(/usr/bin/ssh-askpass): No such file or directory Host key verification failed.
```

### Proposal

- Add a `-ResetTrust` switch to `ssh-connect.ps1`.
- Resolve the inventory address and port, then remove the old entry with
  `ssh-keygen -R` and add the new key with `ssh-keyscan -H`.
- Keep `-ResetTrust` in the wrapper and do not forward it to `ssh`.
- Detect host-key verification failures and print a clear error pointing to:

  ```text
  ./ssh-connect.ps1 <host> -ResetTrust
  ```

- Add the host-key failure and `ssh-connect -ResetTrust` remedy to the new
  guides/FAQ page.
- remove the manual keygen/keyscan instructions in `context/guides/public-gateway-setup.md`

## VPN gateway initial password is generated

`add_vpn_gateway` fails deployment when no `wg-easy.db` exists and
`add_vpn_gateway_wg_easy_init_password` is missing from the vault. For a
recovery workflow the VPN is often restored immediately afterwards, so the
configured initial password is discarded.

### Proposal

- Remove `add_vpn_gateway_wg_easy_init_password` entirely: no role default,
  vault variable, or playbook input.
- When init is required (no `wg-easy.db` exists):
  - generate a random password on the target host;
  - write it to a root-only file in the gateway admin user's home directory,
    for example `/root/wg-easy-init-password`, with mode `0600`;
  - print only the file path in the playbook output, never the password.
- Render the generated value into the temporary `INIT_*` Compose variables.
- Once `wg-easy.db` exists, stop rendering `INIT_*`. The generated password
  file is a one-off bootstrap artifact: no rotation, sync, or cleanup
  automation.
- Update the vault template comments in `inventory/host_vars/*/host.yml`,
  `context/guides/public-gateway-setup.md`, and the assertion in
  `tests/verify-public-gateway-config.ps1` to drop the password template
  entry.

## Dual `-agent` and `-prod` VPN clients

Each host has two wg-easy client profiles with different overlay IPs:

- one `-agent` client;
- one `-prod` client.

Which client is configured depends on the active environment when the host was
installed. Because inventory only has one `network.vpn.lan` address, switching
environments requires editing tracked inventory or `add_vpn_client` fails:

```text
[ERROR]: Task failed: Action failed: add_vpn_client requires an Ubuntu host and a vaulted WireGuard client config with [Interface], [Peer], and an IPv4 Address entry that matches add_vpn_client_overlay_ipv4.
```

### Proposal

Make the active environment an explicit Ansible input and store both overlay
addresses in inventory:

- Pass the active environment name from `run.ps1` using the state published in
  `~/.homelab-active/homelab-environment.json` (for example as
  `homelab_environment`).
- Add a per-host non-secret address map separate from the scalar `network` map
  so existing loops do not break:

  ```yaml
  network:
    lan: 192.168.178.194
    vpn.lan: 10.13.0.16
  vpn_lan_addresses:
    prod: 10.13.0.16
    agent: 10.13.0.3
  ```

- Add a resolved per-host variable such as `homelab_vpn_ipv4` that selects the
  active environment's address, falling back to `network['vpn.lan']` when no
  map entry exists.
- Replace `network['vpn.lan']` consumers with the resolved value:
  - `add_vpn_client`
  - `add_host_monitoring`
  - `add_restic_monitoring`
  - `add_monitoring` inventory exposure
  - `add_unbound` validation and DNS generation where appropriate
- Keep the vaulted client config per environment; `add_vpn_client` validates it
  against the active environment's resolved IP.
- While touching the DNS records, review the existing `gatway1-agent` /
  `gatway2-agent` typo entries in `inventory/group_vars/all/dns.yml`.

Open decision: should inventory-derived `host.vpn.lan` DNS records and service
bindings follow the active environment, or should `vpn.lan` remain the prod
address while agent hosts use only their `-agent` names? Following the active
environment is preferred so services bind the interface that actually exists.

## Deprecated top-level Ansible facts

`add_website` triggers `INJECT_FACTS_AS_VARS` deprecation warnings for bare
`getent_passwd` references:

```text
[DEPRECATION WARNING]: INJECT_FACTS_AS_VARS default to `True` is deprecated, top-level facts will not be auto injected after the change.
Origin: playbooks/roles/add_website/tasks/main.yml
```

### Proposal

Replace the bare references in
`playbooks/roles/add_website/tasks/main.yml` with
`ansible_facts['getent_passwd'][add_website_runtime_user]` for UID, GID, and the
runtime directory path.

## Restic repository initialization on first backup

Adding a new client repository still requires a manual initialization step:

```bash
set -a
. /etc/restic-client/repos.d/vpn-gateway.env
set +a
restic init
```

The generated backup scripts only run `restic backup`, so the first run fails
with `unable to open config file: <config/> does not exist` until initialized
manually.

### Proposal

- Add an opt-in per-repository option such as `init_if_missing: false` in
  `add_restic_client_repositories`.
- In the generated backup script, check whether the repository has a config
  before running the pre-command and backup; when it is missing and the option
  is enabled, run `restic init` first.
- Add a generated `restic-init-<name>` admin script for explicit initialization.
- Document the behavior in the new “adding a client repo” guide and set the
  option for new repositories that should initialize automatically.
- Carry the same behavior into the planned unified PowerShell/Linux restic
  client refactor.

Open decision: keep initialization opt-in to avoid silently creating a
repository at a mistyped path, or make automatic initialization the default for
new client repositories?

## Related restic retention follow-ups

Observed while recovering `gateway1`:

- `restic-retention.service` failed because `lc3win/d` was locked by a
  concurrent backup from the Windows host. `forget --prune` requires an
  exclusive lock.
  - Add `--retry-lock <duration>` (configurable, e.g. `15m`) to the retention
    `restic` invocation and/or move the retention timer outside client backup
    windows.
- Every repository logs:

  ```text
  unable to open cache: mkdir /home/archivar: permission denied
  ```

  `restic-retention.service` runs as `archivar` with `ProtectHome=true`, while
  restic defaults its cache to `/home/archivar/.cache/restic`.
  - Add systemd `CacheDirectory=restic-retention` and
    `Environment=RESTIC_CACHE_DIR=/var/cache/restic-retention`, or pass
    `--no-cache` in the retention script.

## Decisions to confirm

1. Restic first-run init: opt-in per repository or automatic by default?
2. VPN dual profiles: should active-environment resolution drive all `vpn.lan`
   bindings and DNS, as proposed?
3. Restore wrappers: one confirmation after staging restore (recommended), or
   separate restore and replace confirmations?
