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

## Dedicated `-agent` hosts

The Agent environment is for playbook development and testing. It cannot update
DNS, and each host only needs one active WireGuard client profile. Use a
dedicated `-agent` host instead of configuring multiple profiles on one host.

### Proposal

- Use a dedicated `-agent` host as the test target for each host role that needs
  agentic development, for example `gateway-agent` (and `dockerhost-agent` when
  needed). Regular `gateway1` and `gateway2` remain PROD hosts with one fixed VPN
  profile and a scalar `network['vpn.lan']`.
- Gateway VPN client cleanup:
  - add the `gateway-agent` host when it is provisioned;
  - rename the wg-easy client `gateway1-agent` to `gateway-agent`;
  - drop the `gateway2-agent` client;
  - update `inventory/group_vars/all/dns.yml` so `gateway-agent.vpn.lan`
    replaces the misspelled `gatway1-agent.vpn.lan`, and remove
    `gatway2-agent.vpn.lan`.
- Keep DNS static per host from its single `network['vpn.lan']`; one VPN
  profile and one address per host.
- Create `context/guides/agentic-playbook-development.md` describing the
  workflow:
  1. Create an `-agent` host with its own single VPN client profile.
  2. Build and run the install playbook against the `-agent` host in the Agent
     environment until it is satisfactory.
  3. Install the regular host in PROD using the same playbook.

Whether/when `gateway-agent` is actually provisioned remains a separate ops
task.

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

- Add a one-off `--init-if-missing` parameter to the generated
  `restic-backup-<name>` helper instead of a per-repository inventory option.
- In the generated backup script, check whether the repository has a config
  before running the pre-command and backup; fail before the pre-command when
  the repository is missing, or run `restic init` first when
  `--init-if-missing` is passed.
- Document the behavior in the restic client guide and the new “adding a client
  repo” guide.
- Carry the same behavior into the planned unified PowerShell/Linux restic
  client refactor.

Decision: keep initialization explicit per invocation to avoid silently
creating a repository at a mistyped path, without requiring inventory edits and
playbook re-runs.

