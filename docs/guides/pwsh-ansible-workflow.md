# PowerShell Ansible Workflow

## Dev container

The repository dev container is the only supported Ansible runtime.
It mounts the repository at the standard dev container path
`/workspaces/${localWorkspaceFolderBasename}` (for this repo
`/workspaces/homelab`), which keeps the repo directory name visible and is also
the workspace folder that terminals and the OpenCode service open by default.
Open the repo in the dev container, then run:

```bash
pwsh run.ps1 <playbook.yml>
```

The image provides `ansible-playbook`, `ansible-vault`, `ansible-lint`, the
required collections, PowerShell, Go, `sshpass`, `xorriso`, and `dig`
(`dnsutils`).

Verify the toolchain with:

```bash
pwsh tests/verify-devcontainer.ps1
```

## Environment switching

Vaults and the Ansible SSH key can be switched between environments such as
`Test`, `Prod`, and `Agent` from the container host. The host owns the
environment store and the active tmpfs secrets; the dev container sees only the
active environment.

`run.ps1` requires an active environment:

```bash
pwsh Set-Environment.ps1 -Environment <name>
```

See [`environment-switching.md`](environment-switching.md) for the first-time
setup, the active key source, and the host/container boundary.

## What `run.ps1` does for you

`run.ps1` is a convenience wrapper around `ansible-playbook`. Per `pwsh` session it adds:

- tab-completion on playbook names from `playbooks/`
- tab-completion on `-Limit` from inventory host names
- the active environment's `SSH_AUTH_SOCK` and vault password file
- the active environment's public key as `ansible_admin_ssh_public_key`
- `-Debug`, which forwards `-v` to `ansible-playbook`

Without an active environment, `run.ps1` fails with instructions instead of
prompting for a vault password or loading a key. The environment store is
host-only; see [`environment-switching.md`](environment-switching.md).

## Target Selection: -Limit required

Without `-Limit`, `run.ps1` checks `ansible-playbook --list-hosts`, and:

- runs normally when exactly one static host is found
- fails and prints the `--list-hosts` output when zero hosts are found
- fails and prints the host list plus `--list-hosts` output when more than one
  host is found, until `-Limit` is supplied
- fails with the discovery output when `--list-hosts` exits non-zero

`-Limit` short-circuits discovery entirely and is passed through to
`ansible-playbook --limit`. Use `-Limit <host>[,<host>]` for explicit hosts or
`-Limit all` to intentionally target every matched host.

Some playbooks start with a `localhost` play and use `ansible.builtin.pause` to
select a VM (eg. `add-vm.yml`).
`--list-hosts` only sees `localhost` for those, so target selection stays in the play prompt.
[read why](../history/vm-name-prompting.md).

Playbooks that build dynamic `add_host` groups, such as
`configure-netcontroller.yml`, are also invisible to `--list-hosts`.
