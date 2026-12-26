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

