# Refactor: Playbook Target Selection

Status: DRAFT
Scope: `run.ps1` target selection for playbooks that can target multiple hosts.

## Current behavior

```bash
pwsh run.ps1 <playbook> [-Limit <host>] [-Debug]
```

`-Limit` is passed straight through to `ansible-playbook --limit`. Without it,
Ansible targets every host matched by the playbook's `hosts:` pattern.

## Problem

Some playbooks intentionally target multiple hosts, for example
`add-public-gateway.yml` targets `vpn_gateway:website`. Running without a limit
can converge more hosts than intended. A prompt keeps target selection
interactive and easy to bypass or misuse in scripts.

Single-VM playbooks still use an in-play prompt and fall back to
`autoinstall_default_vm_name`; that is tracked as a separate open issue below.

## Proposed approach

Fail closed instead of prompting. Use `ansible-playbook --list-hosts` to
discover static targets without executing the playbook. `run.ps1` already builds
the real run arguments; add `--list-hosts` and parse the result.

```bash
ansible-playbook -i inventory/hosts.yml playbooks/add-public-gateway.yml \
  --vault-password-file <active-vault> \
  --extra-vars '<active-env-json>' \
  --list-hosts
```

Example output:

```text
playbook: playbooks/add-public-gateway.yml

  play #1 (vpn_gateway:website): Configure public gateway
    pattern: ['vpn_gateway:website']
    hosts (2):
      gateway1
      gateway-agent
```

Flow:

1. If `-Limit` was supplied, use it and skip discovery.
2. Otherwise run `--list-hosts` with the same inventory, vault, and extra-vars.
   Capture stdout and stderr separately.
3. If `--list-hosts` exits non-zero, fail with its output. Do not treat a
   non-zero exit as "zero hosts".
4. Parse the `hosts (N):` blocks from stdout only. Sort and de-duplicate the
   union of all plays.
5. If zero hosts are discovered, fail with the `--list-hosts` output.
6. If exactly one host is discovered, run normally.
7. If more than one host is discovered, fail before running with the discovered
   host list, the `--list-hosts` output, and instructions to pass
   `-Limit <host[,host]>` or `-Limit all`.

This respects inventory groups and patterns such as `vpn_gateway:website`.
There is no prompt, no `all`/`a` input handling, and no TTY/EOF behavior in
`run.ps1`.

`-Limit` is an explicit override and still short-circuits discovery, including
`-Limit all`. Because of that, an explicit `-Limit all` on a playbook whose
static host union is empty still reaches Ansible, which exits 0 with no hosts
matched. Without `-Limit`, zero discovered hosts is a hard failure.

## Open design points

- **Default selection convention (`# run-default-limit:`) is still open.**
  Decide whether to drop it in favor of always requiring an explicit `-Limit`,
  or keep a playbook-header opt-out such as:

  ```yaml
  # run-default-limit: gateway1
  ```

  If kept, decide whether `all` is allowed, whether it is limited to known
  multi-host playbooks, and how it is surfaced in `run.ps1` output/help.
  `autoinstall_default_vm_name` should not become a global run.ps1 default.

- **Localhost-first playbooks and in-play VM selection are still open.**
  `add-vm.yml`, `remove-vm.yml`, `set-vm-hardware.yml`, and
  `set-vm-network.yml` target `localhost` statically, so `--list-hosts` sees only
  `localhost` and the new multi-host rule does not protect them. They still use
  `ansible.builtin.pause` for target selection. `add-vm`/`remove-vm`/
  `set-vm-hardware` fall back to `autoinstall_default_vm_name` (currently only a
  commented example in `inventory/group_vars/all/autoinstall.yml`), and
  `set-vm-network` uses blank to mean all VMs. Note that `-Limit <vm>` cannot
  replace these prompts because limiting away the `localhost` play prevents the
  later dynamic `add_host` setup. Decide whether to introduce a non-interactive
  VM selection option/variable, align these playbooks later, or record them as
  intentional exceptions in the TODO.

- **Dynamic targets created with `add_host` are invisible to `--list-hosts`.**
  The wrapper cannot protect `configure-netcontroller.yml` or
  `set-vm-network.yml` with discovery alone. Known limitation; revisit
  separately if needed.

- **Playbooks with multiple plays** produce several host blocks. The decision is
  to use the sorted, de-duplicated union of all play hosts, because a single
  `--limit` applies to the whole run.

- **`run_once` plays get no special case.** `add-proxmox-api-user-ansible.yml`
  statically targets `n2` and `n5` and will require an explicit `-Limit` (for
  example `-Limit all` or `-Limit n2`). This is acceptable.

- **`--list-hosts` needs the active vault password** to parse inventory that
  contains encrypted `vault.yml` files, but it does not connect to any host.

- **Parsing `--list-hosts` output** should depend only on `hosts (N):` blocks and
  their indented host lines. Verified on Ansible core 2.21.7; play headers can
  include `TAGS: [...]`, which must be ignored. Keep the parser strict enough
  that stderr warnings and non-zero exits are not mistaken for host lists.

## Investigation (2026-11-02, reverified 2026-12-26)

Checked in the dev container against the current inventory. All commands used
the real run arguments from `run.ps1`.

### `--list-hosts` behavior

- Single play, multiple hosts (`add-public-gateway.yml`):
  `hosts (2):` followed by `gateway-agent` and `gateway1`.
- Multiple plays (`add-docker.yml`): one `play #N ...` block per play, each with
  its own `hosts (N):` block. The same host appears in all three blocks.
- `localhost` plays (`add-vm.yml`, `set-vm-network.yml`) list `localhost` and do
  not reach the later dynamic plays.
- Empty groups produce `hosts (0):` and exit 0 (`kea`, `provisioned_vms`).
- Running a playbook with only an empty static group exits 0 with
  `skipping: no hosts matched`. Failing discovery on zero hosts avoids a silent
  no-op.
- Host order is not the inventory order and is not stable. Sort and de-duplicate
  the union before displaying it.
- `--limit <unknown>` makes both `--list-hosts` and a real run exit 1 with
  `Specified inventory, host pattern and/or --limit leaves us with no hosts to
  target.` Exit 1 must not be treated as "zero hosts" automatically.
- `--tags` does not change the `--list-hosts` host list; no special handling
  needed for discovery.
- Ansible writes playbook deprecation warnings, cryptography warnings, and
  unmatched-pattern warnings to stderr. Parse stdout only; do not merge stderr
  into the host list.
- `--list-hosts` needs the vault password for inventory that contains encrypted
  `vault.yml` files, but it does not connect to any host.

### Target matrix

| Playbook | Static hosts seen by `--list-hosts` | New behavior |
| --- | --- | --- |
| `add-public-gateway.yml` | `gateway1`, `gateway-agent` | Fail unless `-Limit` provided |
| `add-vpn-client.yml` | 5 hosts in `vm` | Fail unless `-Limit` provided (or a default convention is added later) |
| `add-autoupdate.yml` | 5 hosts in `ubuntu_auto_update` | Fail unless `-Limit` provided (or a default convention is added later) |
| `add-proxmox-api-user-ansible.yml` | `n2`, `n5` | Fail unless `-Limit` provided; no `run_once` special case |
| `add-docker.yml` | `dockerhost2` in 3 plays | Run; union is 1 host |
| `add-ansible-execution.yml` | `admin1` | Run |
| `add-rest-server.yml` | `restic1` | Run |
| `add-restic-client.yml` | `dockerhost2` | Run |
| `test-restic-server.yml` | `restic1` | Run |
| `add-pwsh-ubuntu.yml` | 5 hosts in `vm` | Fail unless `-Limit` provided (or a default convention is added later) |
| `add-vm.yml` | `localhost` | No run.ps1 fail; existing in-play VM prompt remains (open) |
| `remove-vm.yml` | `localhost` | No run.ps1 fail; existing in-play VM prompt remains (open) |
| `set-vm-hardware.yml` | `localhost` | No run.ps1 fail; existing in-play VM prompt remains (open) |
| `set-vm-network.yml` | `localhost` | No run.ps1 fail; existing in-play VM prompt remains (open) |
| `configure-netcontroller.yml` | `localhost` only | No run.ps1 fail; later plays use runtime `add_host` groups |

### Findings

- Multiple plays do not imply multiple targets. `add-docker.yml` has three plays
  but one host. Use the sorted union of all play host blocks, not per-play
  checks: a single `--limit` applies to the whole run, so a per-play choice is
  not expressible through Ansible.
- Dynamic targets are invisible to `--list-hosts`.
  `configure-netcontroller.yml` builds `unbound_rollout_passive` and
  `unbound_rollout_active` with `add_host` in play #1, so `--list-hosts` warns
  about unmatched patterns and reports zero hosts for those plays. The wrapper
  must not claim those plays have no targets, and this refactor cannot protect
  them. `set-vm-network.yml` has the same shape.
- In-play VM prompts are a separate case. `add-vm.yml`, `remove-vm.yml`,
  `set-vm-hardware.yml`, and `set-vm-network.yml` prompt after `--list-hosts`
  has already seen only `localhost`. The old VM name selection is still in
  place, including the `autoinstall_default_vm_name` fallback and the
  `set-vm-network` blank-for-all behavior. Do not change this as an accidental
  side effect of the `run.ps1` discovery refactor.
- The prompt flow from earlier drafts is dropped. It needs no EOF/TTY handling.
  The failure path is a normal error with the discovered host list and
  `--list-hosts` output.
- `-Limit` short-circuits discovery entirely. It is the explicit override and
  the safest path for scripts and runbooks.

### Runbook impact

| Runbook | Impact |
| --- | --- |
| `context/guides/public-gateway-setup.md` | Already uses `-Limit <host>`; add the `-Limit all` case for every public host and document the discovery failure. The old "omit `-Limit`" wording is no longer present. |
| `context/guides/vpn-client-role.md` | `pwsh run.ps1 add-vpn-client.yml` now fails on 5 static hosts. Update to `-Limit all` or an explicit host once the default-convention decision is made. |
| `context/guides/vm-network-updates.md` | Says press Enter to update all affected VMs. That prompt lives in `set-vm-network.yml`, not `run.ps1`; follow the open VM-selection decision. |
| `context/guides/pwsh-ansible-workflow.md` | Must describe fail-closed discovery, `-Limit` completion from inventory hosts, and `-Limit all` for explicit all-host runs. No prompt/`a` selector. |
| `README.md` and `run.ps1 -Help` | Usage text should mention that multi-host playbooks require `-Limit`, completion for `-Limit`, and `-Limit all` for explicit all-host runs. |
| `context/guides/automatic-updates.md` | No command today; if a manual `add-autoupdate.yml` command is added it needs `-Limit all` or an explicit host unless a default convention is added. |
| `context/guides/dns-records-guide.md`, `context/guides/network/design.md` | `configure-netcontroller.yml` stays non-interactive because its real targets are dynamic. Mention that `--list-hosts` cannot see them if the warning output becomes operator-facing. |
| `context/guides/docker-hosts.md`, `context/guides/use-restic-server.md` | Single-host targets today; no behavior change. `add-docker.yml` would start requiring `-Limit` if the `docker`, `paperless`, and `immich` groups ever diverge. |
| `context/guides/ansible-execution-vm.md` | Says to provision with `vm_name=admin1`, but `run.ps1` has no extra-vars option; tie into the open VM-selection decision. |
| `context/llm/gateway1-public-publishing-rollout.md` | Uses `-Limit gateway1`, so it skips discovery and is unaffected. |

## Remaining steps

- [ ] Decide the default convention (`# run-default-limit:` vs explicit `-Limit`
      only). Still open.
- [ ] Decide how to handle localhost-first in-play VM prompts
      (`add-vm.yml`, `remove-vm.yml`, `set-vm-hardware.yml`,
      `set-vm-network.yml`) and update `context/guides/vm-network-updates.md`.
      Still open.
- [ ] Implement `--list-hosts` discovery, union parsing, zero/multi-host failure
      with captured output, and `-Limit` bypass in `run.ps1`.
- [ ] Add a PowerShell test with mocked `ansible-playbook --list-hosts` output,
      including stderr warnings, exit 1, zero hosts, duplicate hosts across
      plays, and `-Limit` bypass. Test autocomplete helper/comma-prefix behavior.
- [ ] Update `context/guides/pwsh-ansible-workflow.md` and the affected runbooks
      with the final behavior.
