# VM SSH Bootstrap

Host setup playbooks for already-provisioned VMs (for example a cloud or netcup
VM, or the [public gateway](../playbooks/public-gateway-setup.md)) expect the
active environment's SSH identity to already be authorized. They connect as
`ansible_user: root` rather than provisioning the host through the homelab
Proxmox workflow.

If the environment key is not authorized on the new host, add it once from the
container host:

```bash
ssh-copy-id -i ~/.homelab/environments/<name>/ssh/ansible.pub root@<IP>
```

Then verify the agent identity works from inside the dev container:

```bash
ssh root@<IP> 'id'
```

After a reinstall, remove the old host key first:

```bash
ssh-keygen -R <IP>
ssh-keyscan -H <IP> >> ~/.ssh/known_hosts
```

If the provider can run a first-boot script, write the environment's Ansible
public key to `/root/.ssh/authorized_keys` instead. No additional user is
needed because the playbooks use `ansible_user: root`:

```sh
#!/bin/sh
set -eu

KEY='ssh-ed25519 AAAA... ansible'

install -d -m 0700 -o root -g root /root/.ssh
touch /root/.ssh/authorized_keys
chown root:root /root/.ssh/authorized_keys
chmod 0600 /root/.ssh/authorized_keys
grep -qxF "$KEY" /root/.ssh/authorized_keys || printf '%s\n' "$KEY" >> /root/.ssh/authorized_keys
```
