# VM Autoinstall with Per-VM Seed ISOs

VM provisioning uses an ISO-only Ubuntu Server autoinstall flow. The installer
image is generic; each VM gets its own small NoCloud seed ISO attached as a
second CD-ROM. No HTTP seed server, Docker container, or seed hostname is
required.

## Master installer ISO

The master image has no seed URL baked in. Its GRUB menu entries boot with:

```text
autoinstall ds=nocloud ---
```

With `ds=nocloud`, cloud-init looks for a local filesystem labelled `CIDATA`
(ISO 9660 or vfat) and reads `user-data` and `meta-data` from its root.

The remastered image lives in Proxmox ISO storage
(`proxmox_api_iso_storage`, currently `local-pve-rpool-ISOs`). Configure which
ISO each VM uses with `proxmox_iso_filename` in
`inventory/host_vars/<vm>/host.yml`.

The GRUB overlays used to remaster the image live under
`modules/autoinstall-iso-config/iso/`. To update an existing image, edit those
files and run:

```bash
python3 modules/autoinstall-iso-config/export-iso-grub.py --input <ubuntu.iso>
python3 modules/autoinstall-iso-config/patch-iso-grub.py \
  --input <ubuntu.iso> \
  --output <ubuntu-nocloud.iso> \
  --source modules/autoinstall-iso-config/iso
```

Upload the result to Proxmox ISO storage. The master image only needs to be
rebuilt when GRUB or the base Ubuntu ISO changes.

## Per-VM provisioning flow

`pwsh run.ps1 add-vm.yml` runs these steps:

1. `export_autoinstall_seed` renders `user-data`, `meta-data`, and
   `vendor-data` under `modules/autoinstall-iso-config/seeds/<vm-name>/` and
   builds `modules/autoinstall-iso-config/seeds/<vm-name>-seed.iso` with
   `xorriso`, volume label `CIDATA`.
2. `test_proxmox_api` verifies token permissions.
3. `add_proxmox_vm` uploads the seed ISO to `proxmox_api_iso_storage`, attaches
   the installer ISO as `ide2` and the seed ISO as `ide3`, and starts the VM.
4. After autoinstall powers the VM off, Ansible removes both CD-ROMs, deletes
   the uploaded seed ISO from Proxmox storage, reconciles hardware, and starts
   the installed VM.

The generated seed directory and ISO are gitignored. They contain rendered
user password hashes and authorized SSH keys; keep the controller workspace
private. The uploaded copy is removed from Proxmox ISO storage after install.

## Proxmox API permissions

Uploading and deleting the per-VM seed ISO requires `Datastore.Allocate`,
`Datastore.AllocateSpace`, `Datastore.AllocateTemplate`, and
`Datastore.Audit` on `proxmox_api_iso_storage`. `playbooks/add-proxmox-api-user-ansible.yml`
grants the `PVEDatastoreAdmin` role on the ISO storage. Rerun that playbook
after upgrading an older environment whose token only had `PVEDatastoreUser`.

## Manual test

The same flow can be done by hand: build the master ISO with `ds=nocloud`, build
a seed ISO with `xorriso -as mkisofs -volid CIDATA -joliet -rock user-data meta-data vendor-data`,
upload both to Proxmox ISO storage, and attach them as two CD-ROMs. Remove both
CD-ROMs before booting the installed system.
