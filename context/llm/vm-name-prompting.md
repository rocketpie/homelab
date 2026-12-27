# VM Name Prompting for Localhost-First Playbooks

## Context

`playbooks/add-vm.yml`, `remove-vm.yml`, `set-vm-hardware.yml`, and
`set-vm-network.yml` start with a `hosts: localhost` play that selects the VM
target, then use `ansible.builtin.pause` to ask for the VM name. Some later
plays use `add_host` groups built from that selection.

The `run.ps1` target-selection refactor makes static multi-host playbooks
fail-closed: discover targets with `ansible-playbook --list-hosts`, and require
an explicit `-Limit` when more than one host is found. These localhost-first
playbooks are not covered by that rule because `--list-hosts` sees only
`localhost`.

`--limit <vm>` also cannot replace the prompt for them: `--limit` filters every
play, so it would exclude the initial `localhost` play and the later dynamic
`add_host` setup would never run. For example, `run.ps1 add-vm.yml -Limit admin1`
passes `--limit admin1` to Ansible, which skips the `localhost` provisioning play
and never builds the `provisioned_vms` group, so the later plays have nothing to
target even though `admin1` is in the inventory.

## Options considered

1. **Keep the in-play prompts (chosen).**
   - Works with the existing localhost-first and dynamic `add_host` shape.
   - Preserves `autoinstall_default_vm_name` fallback for `add-vm`,
     `remove-vm`, and `set-vm-hardware`.
   - Preserves `set-vm-network` blank meaning “all VMs”.
   - Cost: these playbooks remain interactive and are not protected by
     `run.ps1`'s fail-closed host discovery. That tradeoff is accepted for now.

2. **Reuse `-Limit` and translate it to `vm_name` via a playbook header marker**
   (for example `# run-limit-var: vm_name`).
   - Rejected as hidden magic. Behavior would depend on an easy-to-forget header
     comment, `-Limit` would mean different things in different playbooks, and
     a missing/wrong marker could silently leave the target unset or run an
     unintended set of hosts.
   - Localhost-first playbooks without a VM selector, such as
     `configure-netcontroller.yml`, would also need careful rejection logic so
     an injected unused variable does not silently do nothing.

3. **Add an explicit `run.ps1 -VmName` option.**
   - Forwarded as `--extra-vars vm_name=...`, with completion from inventory
     host names.
   - Rejected for now: adds a second target-selection concept alongside
     `-Limit`, still requires knowing which playbooks accept it, and would need
     playbook changes to remove prompts and assert the variable.
   - A generic `-ExtraVars` escape hatch was considered for the same reason and
     is not needed for this workflow.

4. **Refactor localhost-first playbooks to target real hosts directly.**
   - `set-vm-network.yml` is a good candidate because it does not really need
     a localhost selection play; targeting `vm` directly would let normal
     `-Limit` work.
   - Not viable as a uniform solution: `add-vm.yml` must provision before the
     VM exists, and `remove-vm.yml` destroys rather than configures a host.
   - Rejected for this refactor to keep the change focused.

5. **Use `--limit localhost,<vm>` and parse `ansible_limit`.**
   - Rejected as brittle and confusing: callers would need to include
     `localhost`, and parsing Ansible limit patterns is fragile.

## Decision

Keep target selection inside the playbooks via `ansible.builtin.pause`:

- `add-vm.yml`, `remove-vm.yml`, and `set-vm-hardware.yml` keep the prompt and
  `autoinstall_default_vm_name` fallback.
- `set-vm-network.yml` keeps its prompt, including blank = all VMs.
- Do not add `-VmName`, a playbook-header selector, or a `-Limit` translation
  convention for these playbooks.
- `configure-netcontroller.yml` is not a VM selector; its dynamic rollout
  groups remain a documented `--list-hosts` blind spot.

## Consequences

- `context/TODO-refactor-playbook-target-selection.md` treats these prompts as
  an intentional exception to the fail-closed `run.ps1` behavior.
- `context/guides/ansible-execution-vm.md` instructs entering `admin1` at the
  in-play prompt when provisioning the execution VM.
- `context/guides/vm-network-updates.md` continues to describe entering a VM
  name or pressing Enter for all VMs.
- `remove-vm.yml` also has a destructive confirmation prompt, separate from
  target selection.
- `autoinstall_default_vm_name` is currently only a commented example in
  `inventory/group_vars/all/autoinstall.yml`.
