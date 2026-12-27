# Naming Conventions

This repository follows a PowerShell-inspired verb-noun naming style.

## Playbooks

- Playbooks use kebab-case verb-noun names.
- Preferred verbs are action-oriented and operational, such as `add`, `configure`, `remove`, and `test`.
- Keep the noun specific to the thing being managed.

Examples:

- `playbooks/add-vm.yml`
- `playbooks/configure-netcontroller.yml`
- `playbooks/remove-vm.yml`
- `playbooks/add-proxmox-api-user-ansible.yml`
- `playbooks/test-unbound-from-controller.yml`

## Roles

- Roles use snake_case verb_noun names.
- This keeps them aligned with Ansible role naming conventions and `ansible-lint`.
- Role names should describe the responsibility of the role, not the implementation detail.

Examples:

- `playbooks/roles/add_unbound`
- `playbooks/roles/add_kea`
- `playbooks/roles/add_proxmox_vm`
- `playbooks/roles/test_proxmox_api`
- `playbooks/roles/configure_disks`
- `playbooks/roles/export_autoinstall_seed`

## Role-local Variables

- Variables defined inside a role should be prefixed with the full role name.
- Apply this to defaults, `set_fact`, and `register` names.
- This avoids cross-role collisions and keeps lint happy.

Examples:

- `add_unbound_service_name`
- `add_unbound_effective_dns_records`
- `add_proxmox_vm_active_node`
- `configure_disks_mounts`
- `export_autoinstall_seed_vm_users`

## General Notes

- Vault variables and template comments follow [vault-templating.md](../guides/vault-templating.md).
- Keep file and directory paths relative to the repository root or the current file.
- Prefer consistent verb choice across related playbooks and roles.
- Human-facing how-tos and workflows live under `docs/guides/`; they should be
  timeless and written without session-specific history.
- Playbook and role reference documentation lives under `docs/playbooks/`.
- Contributor conventions and authoring guidance live under
  `docs/contributing/`.
- Session history, decision records, temporary investigation notes, and
  LLM-oriented running context belong under `docs/history/`.
