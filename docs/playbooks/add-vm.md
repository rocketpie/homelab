# Add a VM

`playbooks/add-vm.yml` provisions a new Ubuntu VM on Proxmox
and then configures the installed guest.
See [Build Ubuntu Server Autoinstall ISOs](../guides/ubuntu-autoinstall-iso.md) to
prepare and upload a master installer image.

## Preconditions

- The patched Ubuntu master ISO has been uploaded to Proxmox.
  The selected VM's `proxmox_iso_filename` matches its uploaded filename.
- The selected VM has an inventory host entry with the required VM settings,
  `ansible_host`, and `network.lan`. Its VM ID must be unused, and its static
  LAN address must be available.
- The Proxmox API token is set up [playbook](../../playbooks/add-proxmox-api-user-ansible.yml).

## Select the VM and run

Run inside the dev container with an active environment:

```powershell
pwsh run.ps1 add-vm.yml
```

The playbook prompts for a VM name, which must match a configured inventory host.
`-Limit` does not apply here, since it's a localhost-first playbook 
(see the [VM-name prompting decision](../history/vm-name-prompting.md))

## Provisioning flow

The playbook:

1. Renders per-VM `user-data`, `meta-data`, and `vendor-data`, 
   and builds a seed ISO labelled `CIDATA`.
2. Checks Proxmox API permissions, uploads the seed ISO, creates the VM with
   the installer ISO on `ide2` and seed ISO on `ide3`, and boots the installer.
3. Waits for autoinstall to power off the VM and removes both CD-ROMs. The
   uploaded seed ISO remains in Proxmox storage.
4. Reconciles the VM's final hardware and placement, starts it, waits for SSH,
   and configures the guest.

The uploaded seed ISO is deleted by `playbooks/remove-vm.yml` when the VM is destroyed.
