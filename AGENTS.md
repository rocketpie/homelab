# AGENTS.md

This file is the entrypoint for coding agents working in this repository.
Make sure to read `README.md` as well.

## Start Here

Before making changes:

Prefer a fast initial scan and then task-specific reading.
Keep changes focused and minimal. The best code is the code never written. Solve problems with the least amount of new code.

## Directories

- [`context/guides/`](context/guides/) for human-oriented guides, workflows, and helper assets
  Current workflow notes worth checking:
  - `context/guides/pwsh-ansible-workflow.md` for the dev container + `pwsh` execution flow
  - `context/guides/naming-conventions.md` for playbook, role, and variable naming rules

- [`context/llm/`](context/llm/) for concise LLM-oriented context and summaries
- implementation notes that should be reusable across sessions

- [`inventory/`](inventory/) contains inventory, group vars, and host vars
- [`playbooks/`](playbooks/) contains playbooks and roles
- [`playbooks/add-vm.yml`](playbooks/add-vm.yml) is a central workflow for provisioning a VM on Proxmox
- [`tests`](tests/) as much setup, inventory, process and config validation as usefully possible.

## Working Conventions

- Use git in read-only mode, never stash, stage, unstage, branch, merge, commit or revert anything. 
- Do not overwrite changes unrelated to the task.
- Never use absolute paths anywhere. Paths should always be relative to the repository root, or relative to the file they appear in.
- The Ansible toolchain lives in a dev container. Do not install anything unless sure it's inside the container.
- Use the repository naming convention, or follow existing Ansible and PowerShell patterns already used in the repo.
- When troubleshooting, guess at most once.
  After the first guess, add explicit troubleshooting steps, name them with `troubleshoot`, capture the real output/log/response format, and use that evidence to drive the next change.
- When adding new roles, servers, or services, check if `service-admin-scripts.yml` applies.
- With every change, recommend a conventional commit message at the very end of the output.

## When Updating Docs

- When adding durable project knowledge, prefer `context/` over bloating this or other general purpose files.
- document how and why (how-to-use, intent, reasoning or tradeoffs). don't repeat what the code does.
- never document twice. Put it in one doc and only refer to it from everywhere else.

Update `context/` when:

- a workflow becomes stable enough to reuse
- a repo rule or constraint should be preserved for future sessions
- a non-obvious infrastructure assumption was uncovered during implementation

Keep `AGENTS.md` short. Put durable detail in `context/`.
