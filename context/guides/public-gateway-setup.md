# Public Gateway Setup

This guide covers the public gateway playbook
[`playbooks/add-public-gateway.yml`](../../playbooks/add-public-gateway.yml).

The playbook configures an already provisioned cloud VM that is reachable over
SSH. It deliberately does **not** use:

- `playbooks/add-vm.yml`
- Proxmox or the `proxmox` inventory group
- the local PXE/autoinstall seed workflow
- the homelab CA or `.lan` DNS records

## Roles

| Role | Responsibility |
| --- | --- |
| `add_autoupdate` | Ubuntu unattended security updates |
| `add_docker` | Docker Engine and the Compose plugin |
| `add_firewall` | UFW and fail2ban |
| `add_caddy` | Caddy on 80/443 with host networking, generated `Caddyfile` |
| `add_website` | rootless website runtime, publish/backup keys, manifest-driven deploy agent |
| `add_vpn_gateway` | wg-easy only |
| `add_vpn_client` | dedicated WireGuard client for monitoring hosts |
| `add_monitoring` | rootful Kuma and rackview monitoring stack, loopback-only |

A host may run Caddy, public websites, and wg-easy together. Nothing in the
roles assumes the `vpn_gateway` and `website` groups are disjoint.

## Architecture

```text
gateway (groups: vpn_gateway, website, monitoring)
  /opt/caddy/
    docker-compose.yml          Caddy on host networking
    Caddyfile                   static routes plus website imports
    websites/                  generated per-website Caddy snippets
  /opt/vpn-gateway/             wg-easy only
  /opt/monitoring/              Uptime Kuma and rackview
  /srv/websites/               root-owned
    incoming/<name>/            publish bundle staging
      website.json
      <name>.tar.zst
      <name>.tar.zst.sha256
    triggers/
      <name>.deploy
      <name>.remove
    <name>/
      docker-compose.yml        host-generated, one project per website
      meta.json
      environment.env           optional, websites:0600
      data/                     mounted at /data
  /usr/local/sbin/website-deploy
  /etc/cron.d/website-deploy
```

Caddy runs rootful with host networking and binds 80/443 directly. Websites
run under a dedicated rootless Docker daemon as `websites` and publish only on
`127.0.0.1:<allocated-port>`. There is no shared Docker proxy network between
Caddy and websites; the rootless daemon cannot join a rootful bridge.

`wg-easy` stays rootful because it needs `NET_ADMIN` and kernel WireGuard. Its
UI is published only on host loopback and Caddy reaches it there.

Firewall exposure is intentionally host-local. Each gateway's `host.yml` lists
`add_firewall_allowed_tcp_ports`, `add_firewall_allowed_udp_ports`, and, for VPN hosts, `add_firewall_wireguard_ports`.

## Shared Gateway Backups

Gateway hosts share a common `gateway` rest-server user and repository
namespace so either host can restore the other's backups. The shared backup
definitions live in `inventory/group_vars/gateway/group.yml` and cover both
`monitoring` and `vpn-gateway`. Keep the matching
`add_restic_client_repository_credentials` entries in every gateway host's
`vault.yml` with the same shared `rest_username`, `rest_password`, and
per-repository `repository_password` values. Enable the backup timers only on
the active production host.

## DNS and Ports

Caddy obtains Let's Encrypt certificates over HTTP-01/TLS-ALPN, so every routed
name must resolve to the host before public TLS can succeed. For an internal or
pre-DNS test, set `add_caddy_use_internal_tls: true` temporarily, then set it
back to `false` and rerun.

Inbound ports on a public host:

| Port | Protocol | Purpose |
| --- | --- | --- |
| 22 (or `add_firewall_ssh_port`) | TCP | SSH |
| 80 (or `add_caddy_http_port`) | TCP | ACME HTTP challenge and HTTP-to-HTTPS redirect |
| 443 (or `add_caddy_https_port`) | TCP | HTTPS |
| 443 (or `add_caddy_https_port`) | UDP | HTTP/3, only when `add_caddy_http3` is true |
| 51820 (or `add_vpn_gateway_wg_easy_wg_port`) | UDP | WireGuard, VPN hosts only |

`add_firewall` has empty defaults, so an unconfigured host gets SSH only.
Exposure is host policy in each gateway's `host.yml`:

```yaml
add_firewall_allowed_tcp_ports:
  - 80
  - 443
add_firewall_allowed_udp_ports:
  - 443
add_firewall_wireguard_ports:
  - 51820
```

Omit `add_firewall_wireguard_ports` when the host does not run
`add_vpn_gateway`.

Keep these lists in sync with `add_caddy_http_port`,
`add_caddy_https_port`, `add_caddy_http3`, and
`add_vpn_gateway_wg_easy_wg_port` when those values change.

Caddy redirects every plaintext HTTP request to HTTPS, including unknown
hostnames. The automatic host-matched redirects run first; a catch-all
`http://` block handles the rest with a `308`.

Docker publishes container ports through its own iptables chains, which bypass
UFW for published ports. Public websites publish only on `127.0.0.1`, so they
are not reachable from the network. Caddy runs on host networking and binds
80/443 directly; UFW allows those ports. wg-easy publishes WireGuard UDP and a
loopback-only UI port.

## Bootstrap SSH Access (TODO: not specific to gateway, move out of here)

The playbook connects as `ansible_user: root` using the active environment's SSH identity.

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
public key to `/root/.ssh/authorized_keys` instead. The playbook uses
`ansible_user: root`, so no additional user is needed:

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

## Inventory and Host Vars

A host in `website` gets `add_website`; a host in `vpn_gateway`
gets `add_vpn_gateway`; a host in `monitoring` gets `add_monitoring` and, when a
VPN config is present, `add_vpn_client`. The website role installs the rootless
runtime, the publish/backup accounts, and the deploy agent. It does not need a
list of websites. `add_monitoring` is loopback-only and needs no Caddy route.

Every gateway host belongs in the `gateway` group. Shared gateway policy and
backup definitions live under `inventory/group_vars/gateway/`; keep only
host-local routes, VPN exposure, and vault templates in the host files.

Host vars contain **static policy**, not a per-website catalog:

```yaml
---
ansible_user: root
add_firewall_ssh_port: 22

add_caddy_acme_email: "lars@co3d.eu"

# Permanent routes only. Website routes are registered by the deploy agent.
add_caddy_routes: []

add_website_domain_suffixes:
  - co3d.eu
add_website_reserved_domains:
  - vpn.co3d.eu

add_website_backup_pull_host: "{{ ansible_host }}"
add_website_publish_key_rotate: false
```

### Adding a website

There is no host edit. CI publishes a bundle and marker:

```text
/srv/websites/incoming/<name>/website.json
/srv/websites/incoming/<name>/<name>.tar.zst
/srv/websites/incoming/<name>/<name>.tar.zst.sha256
/srv/websites/incoming/<name>/environment.env       # optional
/srv/websites/triggers/<name>.deploy
```

The deploy agent validates the manifest, loads the image, allocates a loopback
port, writes `/srv/websites/<name>/docker-compose.yml`, writes
`/opt/caddy/websites/<name>.caddy`, validates Caddy, and starts the container.
Removing the website is an empty `<name>.remove` marker; data is kept.

The manifest chooses the domain. Host policy chooses the allowed suffix,
reserved names, port range, resource caps, and runtime.

### Rules

- Permanent infrastructure routes stay in `add_caddy_routes`.
- Website routes stay in `/opt/caddy/websites/*.caddy` and are not edited by
  Ansible.
- `vpn.co3d.eu` is reserved by policy and cannot be claimed by a website.
- Caddy validates the whole imported config before every reload.
- Caddy runs on host networking; website upstreams are `127.0.0.1:<port>`.


### VPN

In the gateway host's `host.yml`:

```yaml
---
ansible_user: root
add_firewall_ssh_port: 22

add_caddy_acme_email: "lars@co3d.eu"
add_caddy_routes:
  - hostnames:
      - "vpn.co3d.eu"
    upstream: "127.0.0.1:51821"

add_vpn_gateway_wg_easy_init_host: "vpn.co3d.eu"
```

EITHER migrate an existing wg-easy.db OR add the initial wg-easy admin password to the host `vault.yml`:

```yaml
add_vpn_gateway_wg_easy_init_password: "a-long-initial-password"
```

The password is only used on the first start when no `wg-easy.db` exists.
After setup, the playbook stops rendering the `INIT_*` variables.

## Publishing Websites

Website CI must build an image and upload a compressed `docker save` archive,
a `website.json` manifest, an optional `environment.env`, and a deploy marker.
Environment-only changes can omit the image archive. The host never builds or
pulls from a registry. See [`website-publishing.md`](website-publishing.md) for
details. The same contract ships on each host as
`/root/website-publish.README.md`.

## Run

Activate an environment on the container host:

```powershell
# on the container host
pwsh Set-Environment.ps1 -Environment <name>
```

Inside the dev container:

```bash
pwsh tests/verify-devcontainer.ps1
pwsh tests/verify-public-gateway-config.ps1
pwsh tests/verify-public-deploy-script.ps1
pwsh run.ps1 add-public-gateway.yml -Limit <host>
```

## Validation

```bash
sudo docker compose -f /opt/caddy/docker-compose.yml ps
sudo docker compose -f /opt/caddy/docker-compose.yml logs --tail=100 caddy

sudo docker compose -f /opt/monitoring/docker-compose.yml ps
sudo curl -fsS http://127.0.0.1:3001/ >/dev/null && echo kuma-ok

sudo -u websites \
  env XDG_RUNTIME_DIR=/run/user/$(id -u websites) \
  DOCKER_HOST=unix:///run/user/$(id -u websites)/docker.sock \
  docker ps

sudo tail -100 /var/log/website-deploy.log
sudo ls -la /srv/websites /opt/caddy/websites

curl -I https://<website-domain>/
curl -I https://vpn.co3d.eu

sudo ufw status verbose
sudo fail2ban-client status sshd
```

Before DNS or public TLS is ready, check the website on its loopback port:

```bash
port=$(sudo jq -r .loopbackPort /srv/websites/<name>/meta.json)
curl -I "http://127.0.0.1:$port/"
```

A 502 is expected when Caddy is up but the website is not running. A
certificate error for one website does not affect other routes.

## Testing Before DNS Cutover

Set the temporary host var:

```yaml
add_caddy_use_internal_tls: true
```

Rerun the playbook, verify the handshake with `curl -k`, then set it back to
`false` and rerun once DNS points at the host.

## Migrating wg-easy Data

If the new stack already created an empty database, remove it first:

```bash
sudo rm -f /opt/vpn-gateway/wg-easy/wg-easy.db \
  /opt/vpn-gateway/wg-easy/wg-easy.db-wal \
  /opt/vpn-gateway/wg-easy/wg-easy.db-shm
```

wg-easy v15 stores its state in a SQLite database at `/etc/wireguard/wg-easy.db` inside the container. 
Stop the old container before copying so SQLite has no pending writes:

```bash
cd /path/to/old/wg-easy
sudo docker compose stop wg-easy

# Find the host path behind the container's /etc/wireguard mount.
sudo docker inspect wg-easy --format '{{range .Mounts}}{{if eq .Destination "/etc/wireguard"}}{{.Source}}{{end}}{{end}}'
```

Copy `wg-easy.db` from the host path or named volume,
eg. `sudo docker run --rm -v <volume>:/data -v "$PWD":/backup alpine cp /data/wg-easy.db /backup/`
then set:

```yaml
add_vpn_gateway_wg_easy_migration_source: "{{ lookup('env', 'HOME') }}/wg-easy-backup/wg-easy.db"
```

Run the playbook.
The file is seeded into `/opt/vpn-gateway/wg-easy/wg-easy.db` before the  container starts, 
so the existing admin login and clients are preserved and unattended setup is skipped.

After the migration:

1. Log in to the new wg-easy UI.
2. If the public hostname or WireGuard UDP port changed, update them in the
   wg-easy admin panel so newly generated client configs use the new server.
3. Remove the `add_vpn_gateway_wg_easy_migration_source` host var so future
   runs do not depend on the backup file.



## Updates

Host packages use Ubuntu unattended-upgrades through `add_autoupdate`. 
Docker Engine comes from Docker's apt repository and is not covered by the Ubuntu security origin; 
Update it manually or extend the allowed origins.

Caddy and wg-easy images are pinned:

```bash
cd /opt/caddy && sudo docker compose pull && sudo docker compose up -d
cd /opt/vpn-gateway && sudo docker compose pull && sudo docker compose up -d
cd /opt/monitoring && sudo docker compose pull && sudo docker compose up -d
```

Keep the wg-easy major version pinned (`15.x`) to avoid a breaking upgrade.
Public website images are not pulled from a registry; update them by
publishing a new archive and `<name>.deploy` marker.

## Troubleshooting

Check the moving parts in order:

```bash
sudo ufw status verbose
sudo fail2ban-client status sshd
sudo docker compose -f /opt/caddy/docker-compose.yml ps
sudo docker compose -f /opt/vpn-gateway/docker-compose.yml ps

sudo docker compose -f /opt/caddy/docker-compose.yml logs --tail=100 caddy
sudo tail -100 /var/log/website-deploy.log
sudo ls -la /srv/websites /srv/websites/incoming /srv/websites/triggers
sudo ls -la /opt/caddy/websites

sudo -u websites \
  env XDG_RUNTIME_DIR=/run/user/$(id -u websites) \
  DOCKER_HOST=unix:///run/user/$(id -u websites)/docker.sock \
  docker ps
```

| Symptom | Check |
| --- | --- |
| Caddy certificate errors | every routed name resolves here, inbound TCP 80/443 open, Caddy retries; one failed site does not break others |
| Caddy cannot bind 80/443 | a legacy Caddy or other service still runs; stop it first |
| Website returns 502 | website running, route snippet upstream matches the loopback port in `meta.json` |
| Website cannot write `/data` | manifest `runAs` matches the image user; data owner uses the rootless subordinate UID |
| Website restarting with `exec ... operation not permitted` | image uses `setcap`/file capabilities; rebuild without them |
| Publish did nothing | marker uploaded, cron enabled, `website-deploy.log` |
| Publish rejected | manifest valid, domain allowed and not reserved, image tag and labels follow the contract |
| Backup misses files | website writes `0600`; use `0640` so the backup ACL applies |
| wg-easy shows the setup wizard | `/opt/vpn-gateway/wg-easy/wg-easy.db` was absent on first start |
| wg-easy UI returns 502 | wg-easy loopback UI port published, Caddy upstream `127.0.0.1:51821` |
| fail2ban sees nothing | `sudo fail2ban-client -d \| grep -i sshd` and `journalctl -u ssh.service` |

A lockout after enabling UFW usually means `add_firewall_ssh_port` does not
match the real SSH port. The role allows SSH before enabling UFW, but only for
the configured port.
