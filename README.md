# homelab

this is my homelab automation project.

It builds on physical servers running Proxmox, 
Automating VM provisioning and configuration with Ansible.
Backup is relying on restic, with an rsync mirrored cloud storage.

It serves two goals: 
- document what i have set up and how
- making it reproduceable in case of hardware or catastrophic failure.

## Setup

### Host

The host is where the repository and the environment store lives. It needs:
- git to clone the repository,
- docker (and devcontainers/cli, or VSCode + Dev Containers) to run the dev container
- pwsh to use `Set-Environment.ps1` for interacting with the environment store.

### dev container

The dev container is the Ansible (and Agent) runtime. 
The image contains:

- PowerShell 7
- Python and Ansible tooling in `/opt/ansible/venv`
- all collections from `.devcontainer/collection-requirements.txt`
- `ansible-lint`, `sshpass`, `xorriso`, and `dig` (`dnsutils`)

There is no post-create install step; `postCreateCommand` only verifies the
image and the repository wiring:

```bash
pwsh tests/verify-devcontainer.ps1
```

## Run playbooks

Before running a playbook, activate an environment on the container host.
The active environment is the only source of the vault password, 
the SSH agent socket, and the Ansible public key:

```powershell
pwsh Set-Environment.ps1 -Environment <name>
```

Then, inside the dev container:

```bash
pwsh run.ps1 <playbook> [-Limit <host>[,<host>] | -Limit all] [-Tags <tag>] [-Debug]
pwsh run.ps1 -Help
```

`run.ps1` tab-completes playbook names and `-Limit` inventory hosts, and injects
the active environment's vault password, SSH agent socket, and public key.
Without an active environment it fails with instructions to use Set-Environment.

Playbooks that target more than one host fail unless `-Limit` is supplied.
Use `-Limit all` to target all applicable hosts. 
Localhost playbooks such as `add-vm.yml` actively prompt for the target VM.
[read why](context/llm/vm-name-prompting.md).

## Interactive SSH helper
For an interactive SSH session, use `ssh-connect.ps1`. It reads `ansible_user`
and `ansible_host` from the inventory and uses the same active agent:

```powershell
./ssh-connect.ps1 <host> [ssh-arguments]   # tab-completes inventory hosts in an interactive pwsh
./ssh-connect.ps1 gateway1
pwsh ssh-connect.ps1 -Help
```

Extra arguments are passed to `ssh`, for example
`./ssh-connect.ps1 gateway1 -A` or `./ssh-connect.ps1 gateway1 uptime`.

See [`context/guides/environment-switching.md`](context/guides/environment-switching.md)
for the host/container secret boundary and the `Set-Environment.ps1` workflow.

## Verification

PowerShell is kept for readable verification checks:

```bash
pwsh tests/verify-devcontainer.ps1
pwsh tests/verify-public-gateway-config.ps1
pwsh tests/verify-public-deploy-script.ps1
pwsh tests/verify-edit-vault-encrypt.ps1
pwsh tests/verify-vault-template-render.ps1
pwsh tests/verify-run-target-selection.ps1
```

`build.ps1` remains the lint and syntax-check entrypoint and also syncs vault template comments:

```bash
pwsh build.ps1
```

It requires an active environment when the repository contains encrypted
`vault.yml` files, because it decrypts them to sync the checked-in template comments.
