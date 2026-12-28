# Host Autoinstall Config

Ubuntu Server 24.04 LTS is provisioned with an ISO-only unattended flow driven
by Ansible.

- ISO storage pool: `local-pve-rpool-ISOs`
- Proxmox bridge: `vmbr0`
- Installer kernel parameters: `autoinstall ds=nocloud ---`

`ds=nocloud` makes cloud-init look for a local filesystem labelled `CIDATA`.
Per-VM `user-data`, `meta-data`, and `vendor-data` are packed into a small seed
ISO and attached as a second CD-ROM. No HTTP seed server or seed hostname is
used. See [`docs/guides/vm-autoinstall.md`](../../docs/guides/vm-autoinstall.md)
for the automated workflow.

## Remaster the Ubuntu Server ISO (one-time)

The overlay files under `iso/` contain the GRUB configuration. `export-iso-grub.py`
extracts them from an upstream ISO, and `patch-iso-grub.py` writes the patched
files back into a new ISO.

```bash
python3 modules/autoinstall-iso-config/export-iso-grub.py --input <ubuntu.iso>

# Edit the extracted GRUB files under modules/autoinstall-iso-config/iso/:
#   boot/grub/grub.cfg
#   boot/grub/loopback.cfg
# and any EFI GRUB config present in the extracted ISO.
# The installer menu entry must include:
#   autoinstall ds=nocloud ---

python3 modules/autoinstall-iso-config/patch-iso-grub.py \
  --input <ubuntu.iso> \
  --output <ubuntu-nocloud.iso> \
  --source modules/autoinstall-iso-config/iso
```

Upload the resulting ISO to Proxmox ISO storage and point
`proxmox_iso_filename` in the VM host vars at it.

## Manual seed ISO test

Place the rendered files in a working directory and create the seed ISO:

```bash
xorriso -as mkisofs \
  -output <vm-name>-seed.iso \
  -volid CIDATA \
  -joliet -rock \
  user-data meta-data vendor-data
```

Upload it to Proxmox ISO storage, attach the installer ISO as one CD-ROM
(`ide2`) and the seed ISO as another (`ide3`), and boot the installer first.
After autoinstall powers the VM off, remove both CD-ROMs before booting the
installed system and delete the seed ISO from Proxmox storage.
