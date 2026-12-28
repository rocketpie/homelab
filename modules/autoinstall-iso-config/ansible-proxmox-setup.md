# Ubuntu Server Autoinstall ISO

This module contains the GRUB overlays and scripts used to prepare the generic
Ubuntu Server autoinstall installer image.

- [`export-iso-grub.py`](export-iso-grub.py) extracts boot configuration files
  from an official Ubuntu ISO for inspection.
- [`iso/`](iso/) contains the tracked replacement overlays. The intended
  installer entry boots with `autoinstall ds=nocloud ---`.
- [`patch-iso-grub.py`](patch-iso-grub.py) applies those overlays to a new ISO.

Follow the [Ubuntu Server autoinstall ISO guide](../../docs/guides/ubuntu-autoinstall-iso.md)
for the download, export, inspection, patch, upload, and manual seed ISO
procedures. For VM selection, prerequisites, and the automated flow, see the
[`add-vm.yml` playbook guide](../../docs/playbooks/add-vm.md).
