# Environment Switching

`Set-Environment.ps1` is the technical solution to the Problem: 
"how do I enable agentic testing, while effectively preventing any key compromises?" 

To achieve this, it removes secret key material from the repository and replaces it with test data.
This includes Ansible vaults, the vault key and SSH private identities. Public keys may stay in the repository.

Any set of keys and vault files are an `environment` such as `Test`, `Prod`, or `Agent`.
Set-Environment syncronizes them from a separate environment store.

Run it on the container host (eg. wsl), not inside the dev container. 
It makes only those secrets available to the container that belong to the selected environment.

The host needs PowerShell 7 plus the usual OpenSSH client tools (`ssh-agent`, `ssh-add`, `ssh-keygen`) and `chmod`.

## Goals

- The vault and ssh key passwords are never written to persistent disk.
- The container never receives an inactive environment's vaults, keys, or password.
- ssh private keys stay in a host-side `ssh-agent`; the container only gets the agent socket.
- Vault files are encrypted at rest in both the environment store and the repository.
- Switching is reversible and does not silently lose the current vault changes.

## Host / container boundary

```text
container host                                Dev container
~/.homelab/environments/                      <not accessible>
/dev/shm/homelab/control/                     <not accessible>

../homelab/                         <bind>    /workspaces/homelab
/dev/shm/homelab/homelab-active/    <bind>    ~/.homelab-active/
```

the host owns:
- `~/.homelab/environments/` the environment store
- `~/.homelab/environments/<name>/repo/` environment encrypted vault files mirroring repository paths.
- `~/.homelab/environments/<name>/ssh/` environment SSH identities.
- `~/.homelab/state/active-environment.json` persistent host-only record of the loaded environment (survives reboot).
- `/dev/shm/homelab/` tmpfs runtime directory
- `/dev/shm/homelab/control/` host-only tmpfs data. 
- `/dev/shm/homelab/homelab-active/` container-shared tmpfs data (bind source).
  Note: read-only mounting would break `active.sock`: connecting to a Unix socket requires write permission.

The container only sees:
- `/workspaces/homelab` the repository, containing the active environment's encrypted `vault.yml` files.
- `~/.homelab-active/`, containing `vault_pass`, `active.sock`, and `homelab-environment.json`

Because the environment store and the `control/` directory are **not** mounted
into the container, inactive environments and host control data remain inaccessible.

### Runtime root bootstrap

The host tmpfs runtime root is prepared by
[`.devcontainer/Initialize-HomelabRuntime.ps1`](../../.devcontainer/Initialize-HomelabRuntime.ps1),
which is wired as the dev container's `initializeCommand`. It runs on the host
before the container starts and guarantees that the runtime directory is set up correctly.

The runtime root is `/dev/shm/<HOMELAB_RUNTIME_DIRNAME>`; there must be no option to point the runtime at persistent storage.

## Environment Store layout

```text
~/.homelab/environments/Prod/
  repo/
    inventory/group_vars/all/vault.yml
    inventory/group_vars/proxmox/vault.yml
    inventory/host_vars/dockerhost2/vault.yml
    ...
  ssh/
    ansible
    ansible.pub
~/.homelab/environments/Test/
  ...
```

The `repo/` subtree mirrors the repository layout. A file at
`inventory/host_vars/dockerhost2/vault.yml` in the repository lives at
`~/.homelab/environments/Prod/repo/inventory/host_vars/dockerhost2/vault.yml`.

## First-time setup

Create the environment by invoking the switch for it:

```bash
pwsh Set-Environment.ps1 -Environment Prod
```

Existing environments are matched case-insensitive: `prod` switches to an existing `PROD` environment.

If the environment does not exist, the script creates its directories, reports
the next steps, and exits. Generate the environment key. The key must be the
identity authorized on that environment's hosts:

```bash
ssh-keygen -t ed25519 -f ~/.homelab/environments/Prod/ssh/ansible -C ansible
```

Populate the encrypted vaults or copy an existing encrypted set into
`~/.homelab/environments/Prod/repo/...`.

Then run the switch again:

```bash
pwsh Set-Environment.ps1 -Environment Prod
```

## What a switch does

If the target environment does not exist, the script creates its directories,
prints the key and vault setup steps, and exits before changing the active
environment.

If the target environment is already active, the script prints that and exits.

1. Validate that all target `vault.yml` files are encrypted.
2. Read the target vault password and SSH passphrase.
3. Save the current loaded environment's repository vaults to its store, remove
   them from the repository, stop the host `ssh-agent`, and clear the runtime state.
4. Load the target: load its stored `vault.yml` files into the repository
   and write its vault password to `vault_pass`, start a new host `ssh-agent` with the target environment's key.
5. Write the new state to `control/active-environment.json`, `homelab-active/homelab-environment.json`, and `~/.homelab/state/active-environment.json`.

Saving mirrors the repository: it copies all adds, edits and deletes into the store.

## Saving changes

`pwsh Set-Environment.ps1 -Save` copies the loaded environment's repository
vaults into its environment store and keeps the environment active. It does not
need the vault password or SSH agent, so it also works after a reboot while the
runtime is inactive. If vault files were edited or removed, the store is updated
to match the repository.

`-Save` is standalone and cannot be combined with `-Environment` or `-Clear`.

## Clearing

`pwsh Set-Environment.ps1 -Clear` does not save. It deletes the repository
`vault.yml` files, stops the host `ssh-agent`, removes the runtime files, and
removes the persistent loaded-environment record. The container is left without
any active vault files, password, or agent socket.

If the repository vaults differ from the loaded environment's store, `-Clear`
refuses and lists the added, modified, or removed vaults. Run `-Save` first to
keep the changes, or use `-Clear -Force` to discard them.

Comparing the repository to the store uses the persistent loaded-environment
record, so after a reboot the script still knows which environment owned the
repository vaults. With no pending changes, clearing succeeds without an orphan
error. If repository vault files exist but no loaded-environment record exists
at all, the script refuses to guess; use `-Force` to discard them.


## `run.ps1` uses the active environment

`run.ps1` reads the published `homelab-environment.json` from `~/.homelab-active/`. 
Without an active environment it fails with `"No active environment. Run 'pwsh Set-Environment.ps1' on the container host."` 
and never prompts for a vault password or loads a key file.

With an active environment it:

- sets `SSH_AUTH_SOCK` to `~/.homelab-active/active.sock`;
- verifies that the host agent has a loaded key;
- uses `~/.homelab-active/vault_pass` as the Ansible Vault password file;
- overrides the inventory's key path so Ansible uses the agent rather than a key file;
- passes the active environment's public key as `ansible_admin_ssh_public_key`.

The active environment is the only source for the Ansible identity: no Ansible
private key path or Ansible public key literal lives in the repository.
Service-account public keys in `host_vars` are not the Ansible identity and stay
literal values.

## Creating and updating vaults

Use `Initialize-VaultTemplates.ps1` to create missing vaults from the template comments. It also encrypts any existing plaintext `vault.yml` under `inventory/`. New files are directly encrypted using the active vault password.

```bash
pwsh tools/Initialize-VaultTemplates.ps1
```

The `add_ansible_execution` role does not create `vault.yml` files on the execution VM. synchronize your environment store there instead;

`Set-Environment.ps1` refuses to copy a plaintext `vault.yml`. Encrypt it first with the active environment's password. (`Edit-Vault.ps1` auto-encrypts plaintext vault files)

Use `Edit-Vault.ps1` inside the dev container to edit an existing vault. Select
a vault by the name of its parent directory; tab-completion lists every
available name, such as `all`, `proxmox`, and `restic1`:

```bash
pwsh Edit-Vault.ps1 restic1
```

It uses the active environment's password through `tools/vault_pass.ps1` and sets
`ANSIBLE_LOCAL_TEMP=/dev/shm` so the editor's plaintext copy stays on tmpfs. 

## Security notes

- The container can use the active SSH key through the agent, but cannot read the
  private key and cannot reach an inactive environment's agent.
- The active vault password is readable by the container because Ansible needs
  it. Inactive passwords are never present.
- Remembered secrets live in the host session's environment. They are not
  mounted into the container, but every child process started from that session
  inherits them. Close the host session when the convenience is no longer needed.
- `<runtime>/homelab-active/` is mounted read-write so the container can
  connect to `active.sock`. The container can also rewrite `vault_pass` and the
  published `homelab-environment.json`; the host MUST NOT trust this copy,
  so this only affects commands run inside the container.
- `/dev/shm` is tmpfs, but swap can still page it unless swap is disabled or
  encrypted.
- The runtime root and files are owned by the container host user. The dev
  container runs as `vscode` (uid 1000) by default. If the host uid differs, the
  container cannot read the tmpfs password or connect to the agent socket; align
  the uid or adjust the container user.
- Running `Set-Environment.ps1` inside the dev container is rejected. The
  script requires the host's `~/.homelab` store and host `ssh-agent`.

## Troubleshooting

- **"must run on the container host"** — The entire purpose is to keep the secrets out of the container.
  Can't do that if you have access to the secret store inside it. Run the command from the host.
- **"Runtime root ... is not tmpfs"** — `/dev/shm` is not mounted as tmpfs.
  Fix the host mount; the runtime root must not be pointed at persistent storage.
- **"repository ... vault.yml file(s) but no loaded environment record"** — the
  script cannot attribute the repository vaults to any environment. This can
  happen if the record was deleted or the vaults were copied in manually. Move
  the vault files into their environment store, or use `-Force` to discard them.
- **"Pending vault changes"** — the repository vaults differ from the loaded
  environment's store. Run `-Save` to store them, or `-Clear -Force` to discard
  them before switching.
- **Runtime is not active after a reboot** — the persistent record still
  identifies the loaded environment and compares vaults. Run
  `Set-Environment.ps1 -Environment <name>` to reactivate the runtime.
- **"SSH agent socket not found"** — the active environment is stale, or the
  container was started without the `~/.homelab-active` mount. Run
  `Set-Environment.ps1 -Environment <name>` on the host and restart the
  container if the mount changed.
- **"vault password file not found"** — the active environment has vaults but
  no published password. Re-run `Set-Environment.ps1` and enter the password.
- **"Refusing plaintext vault file"** — encrypt the file with `ansible-vault`
  before switching.
