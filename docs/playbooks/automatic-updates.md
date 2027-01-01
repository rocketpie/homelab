# Automatic Updates

Use `playbooks/add-autoupdate.yml` to enable Ubuntu unattended security updates on all managed hosts. No dedicated inventory group is needed.

New VMs created through `playbooks/add-vm.yml` also receive this role by default during guest configuration.

Current behavior:

- installs `unattended-upgrades`
- enables `apt-daily.timer` and `apt-daily-upgrade.timer`
- configures automatic package list refreshes and unattended upgrades
- limits unattended upgrades to the Ubuntu security origin by default
- removes unused dependencies and old kernel packages
- does not automatically reboot after upgrades unless overridden

Role defaults live under `playbooks/roles/add_autoupdate/defaults/main.yml`.

Override the role variables if a host or group needs different origins, cleanup timing, or reboot behavior.

Set `enable_autoupdate: false` in a host's vars to skip automatic update configuration during `playbooks/add-vm.yml` and `playbooks/add-autoupdate.yml`.

Successful runs also append a deployment entry on the host in `/var/lib/homelab/deploy-history.yml`.

Each automatic-update play also installs the `add_host_monitoring` agent, which exposes `/autoupdate` and `/reboot` on the host's VPN address for Uptime Kuma probes. See [`host-monitoring.md`](host-monitoring.md).
