# Admin Host

An admin host (for example `admin1`) is a dedicated Ubuntu VM for running this
repo inside the homelab.

## Purpose

Use it when you want a Linux control node inside the lab that can:

- run the repo's `pwsh`-based workflow through the dev container
- provision VMs with `playbooks/add-vm.yml`
- keep a normal Git clone of this repo on a homelab host

## Provisioning Flow

1. Provision the VM itself with `pwsh run.ps1 add-vm.yml` and enter its VM name
   at the prompt
2. Configure the admin host with `pwsh run.ps1 install-admin.yml -Limit admin1`

The play installs:

- automatic security updates and host monitoring
- `pwsh`, Docker, and the devcontainer CLI on Ubuntu
- a Git clone of this repo in the `talos` user's home directory
  (`/home/talos/homelab`)
- helper commands that run the repo inside the dev container

It does **not** copy SSH keys or create missing local `vault.yml` files. The
first `homelab-run` builds the dev container image locally.

## Environment Store and Trust Model

The admin host does not receive an ad-hoc SSH key. Instead, copy the active
environment store from the container host:

```bash
# on the container host
scp -r ~/.homelab/environments/<name> talos@<admin-host>.lan:~/.homelab/environments/
```

Then activate it on the admin host:

```bash
ssh talos@<admin-host>.lan
pwsh ~/homelab/Set-Environment.ps1 -Environment <name>
```

`Set-Environment.ps1` publishes the vault password, SSH agent socket, and
Ansible public key exactly as it does on the container host. The copied store
contains the environment's SSH private key, so **treat the admin host as a
trusted execution host**. A compromise of the admin host is equivalent to a
compromise of the environment key (at least while it's decrypted).

Log out and back in once after the play adds `talos` to the `docker` group, or
`docker` will only work with `sudo`.

## Helper Commands

The play installs these in the `talos` user's home directory:

- `homelab-run` — `devcontainer up` then `devcontainer exec ... pwsh ./run.ps1`
- `homelab-lint` — the same wrapper around `./build.ps1`

## Backup and Restore

The admin host backs up `/home/talos` to the `restic` server, including the
`homelab` repository and the `~/.homelab/environments` store. The repository's
`.backupignore` excludes the cache and remote VS Code server directories. 

Enable the daily timer to schedule periodic backups:

```bash
~/start-restic-backup-talos-home
```

To restore into `/home/talos`, use the generated helper:

```bash
~/restic-restore-talos-home --foreground latest
```

Restores overwrite all files under `/home/talos`,
including the repository and environment store.

## VS Code Remote Connection

VS Code can connect to the dev container on the admin host over SSH. Install
the **Remote - SSH** and **Dev Containers** extensions locally, then:

1. Connect to `talos@<admin-host>.lan` with **Remote - SSH**.
2. Open the `~/homelab` folder on the remote host.
3. Use **Dev Containers: Reopen in Container** to start and enter the dev
   container through the remote VS Code server.

To connect to a container already started by `homelab-run`, use **Dev
Containers: Attach to Running Container** instead. The remote `talos` user
must be in the `docker` group, so log out and back in after the play if Docker
was just installed.

## Autoinstall Seed

VM provisioning builds a per-VM NoCloud seed ISO and attaches it to the VM as a
second CD-ROM. No seed HTTP server, Docker container, or execution-host helper
is needed. See the [`add-vm.yml` playbook guide](../playbooks/add-vm.md).
