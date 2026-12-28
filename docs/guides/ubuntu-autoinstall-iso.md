# Build Ubuntu Server Autoinstall ISOs

Use this guide to prepare the generic Ubuntu master installer ISO used by
[`add-vm.yml`](../playbooks/add-vm.md), or build a VM seed ISO by hand.
The master has no VM-specific configuration baked in.
At boot, `ds=nocloud` makes cloud-init search for a local filesystem
labelled `CIDATA` (ISO 9660 or vfat) and read `user-data`, `meta-data`,
and `vendor-data` from its root.

## Requirements

- An official Ubuntu Server ISO from the
  [Ubuntu Server download page](https://ubuntu.com/download/server).
- Python 3 and `xorriso` (included in the dev container).
- Run the commands below from the repository root.
  Replace the ISO paths with relative paths to the repository root.

## Download, export, inspect, and patch the installer

1. Download the Ubuntu Server ISO.
2. Export the boot configuration files:

   ```bash
   python3 modules/autoinstall-iso-config/export-iso-grub.py \
     --input ubuntu-24.04.5-live-server-amd64.iso
   ```

3. Inspect the exported files and compare with the tracked overlays:

   ```bash
   diff -u \
     ubuntu-24.04.5-live-server-amd64/boot/grub/grub.cfg \
     modules/autoinstall-iso-config/iso/boot/grub/grub.cfg
   diff -u \
     ubuntu-24.04.5-live-server-amd64/boot/grub/loopback.cfg \
     modules/autoinstall-iso-config/iso/boot/grub/loopback.cfg
   ```

   The intended overlay change is the added installer kernel argument:

   ```diff
   + autoinstall ds=nocloud ---
   ```

   Check for upstream changes beyond this intended change. 
   If there are none, the tracked overlay can be reused as-is. 

4. Build the patched installer ISO:

   ```bash
   python3 modules/autoinstall-iso-config/patch-iso-grub.py \
     --input <official-ubuntu-server.iso> \
     --output <official-ubuntu-server-autoinstall.iso> \
     --source modules/autoinstall-iso-config/iso
   ```

5. Upload the new ISO to Proxmox.
   See [proxmox_api_iso_storage](../../inventory/group_vars/all/proxmox-api.yml)
   Set `proxmox_iso_filename` in each VM's `inventory/host_vars/<vm>/host.yml` 
   before (re-)provisioning the vm.

## Build and use a seed ISO manually

VM provisioning using seed .iso's is automated, see [`add-vm.yml` playbook guide](../playbooks/add-vm.md) 

For manual vm provisioning using the same master image, write appropriate `user-data`, `meta-data`, and `vendor-data`
into `/modules/autoinstall-iso-config/seeds/<vm-name>` then run from that directory:

```bash
xorriso -as mkisofs \
  -output <vm-name>-seed.iso \
  -volid CIDATA \
  -joliet \
  -rock \
  user-data meta-data vendor-data
```

The seed contains rendered account data and SSH keys; keep it private. 
Next: 
* upload the seed ISO to Proxmox.
* Create a VM, select the master image as OS ISO source. 
* After creation, add another DVD Drive 'ide3' using the seed .iso.
* Start the VM.
* ???
* Profit!
