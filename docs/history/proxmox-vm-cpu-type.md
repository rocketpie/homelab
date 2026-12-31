# Proxmox VM CPU Type

## Context

Proxmox VMs use a legacy CPU model that lacks SSE4.2 and POPCNT, which
newer binaries such as OpenCode require. The default VM CPU type is configured
in `inventory/group_vars/all/proxmox-api.yml` as `proxmox_default_cpu_type`,
with per-VM overrides through `proxmox_cpu_type`.

Both pxe hosts support `x86-64-v3`: SSE4.2, POPCNT, AVX/AVX2, FMA, and BMI.
They do not support `x86-64-v4` (AVX-512).

## Decision

Use `x86-64-v3` as the default CPU type for all VMs.

- It provides the required flags plus AVX/AVX2.
- It stays portable across Proxmox nodes with compatible CPUs, unlike `host`.
- Use `host` only when all migration targets share compatible CPU features.

Existing VMs must be reconciled with `playbooks/set-vm-hardware.yml` and then
rebooted to apply the CPU model. Verify inside the guest with:

```bash
grep -oE 'sse4_2|popcnt' /proc/cpuinfo | sort -u
```
