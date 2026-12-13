# Declared inventory export

Status: **implemented in `add_monitoring`**. There is no separate declaration
file and no app-host gate. Every monitoring host generates the same declaration
from the repository during deployment.

Related: [`context/TODO-monitoring.md`](../TODO-monitoring.md) Phase 5 and the
[`inventory.declared` contract](../monitoring/contracts/inventory.declared.schema.json).

## Goal

Produce `inventory.declared.json` from the existing repository and place it in
the app snapshot directory so `/api/state` answers:

> What do we intend to exist, with which services, exposure, and pins?

## Declaration is not state

This document is the declared plane only. It describes the repository, not the
running appliance:

- no observed container digests, ports, process state, or update counts;
- no host-specific runtime differences;
- no secrets, vault values, credentials, or IP addresses.

Both `gateway1` and `gateway2` run the monitoring appliance. One is the
dev/int instance and one is prod, but the declaration is identical because it
comes from the same repository. Observed differences belong in
`inventory.observed.json` later.

## Sources of truth

Nothing is hand-maintained in a parallel inventory file. The export reads:

| Output field | Source |
| --- | --- |
| Host list | `groups['all']` from `inventory/hosts.yml`, excluding the controller |
| Unmanaged hosts | `homelab_dns_records`, minus names owned by managed hosts |
| Role | group priority (see below) |
| Exposure | group membership rules |
| Services | group membership mapped to service names |
| Images and versions | service role defaults loaded with `include_vars`, with host vars taking precedence |
| Commit | `git rev-parse HEAD` on the controller |
| Generated time | controller time at render, UTC |

The only structural list in the role is `add_monitoring_export_roles`, which
names the role defaults files used for image and version pins. It contains no
values; changing a pin changes the role default itself.

## Derivation rules

### Hosts

- Managed: every host in `groups['all']`, excluding `localhost`.
- Unmanaged: DNS records in `inventory/group_vars/all/dns.yml` whose base name
  is not an inventory host, a `dns_name`, or a `dns_aliases` entry.
- DNS names for the same unmanaged host across LAN and VPN IPs merge into one
  entry.
- Seed/PXE-only names such as `autoinstall-seed` are ignored.
- The first remaining alias becomes the id; other aliases become services.
  For example, `james`/`licht`/`grafana` produce one unmanaged `james` entry
  with `grafana` and `licht` services.

### Role and exposure

| Condition | Role | Exposure |
| --- | --- | --- |
| `website` or `vpn_gateway` | `gateway` | `public` |
| `restic_server` | `backup` | `vpn` |
| `ansible_execution` | `admin` | `vpn` |
| `proxmox` | `proxmox` | `internal` |
| `docker` | `docker` | `vpn` |
| `unbound` or `kea` | `dns` | `internal` |
| everything else | `server` | `vpn` |

### Services

Group membership maps to service names in the template:

```text
docker           docker
paperless        paperless
immich           immich
monitoring       monitoring-app, uptime-kuma
website          caddy, website
vpn_gateway      vpn-gateway
restic_server    restic-server
restic_client    restic-client
unbound          dns-resolver
kea              dhcp
ansible_execution ansible-execution
proxmox          proxmox
ubuntu_auto_update automatic-updates
```

`rclone` and `restic-retention` are added when their host vars are present.

### Images and versions

The role loads these defaults files into prefixed variables:

```yaml
add_monitoring_export_roles:
  - add_caddy
  - add_monitoring
  - add_vpn_gateway
  - add_immich
  - add_paperless
  - add_restic_server
  - add_rclone
```

The template then selects pins only for groups a host belongs to, for example:

- `website` → `add_caddy_image`
- `monitoring` → `add_monitoring_kuma_image`, monitoring-app version
- `vpn_gateway` → `add_vpn_gateway_wg_easy_image`
- `immich` → `add_immich_version` and the declared images
- `paperless` → paperless image pins
- `restic_server` → rest-server version; rclone version when configured

Host vars override the loaded defaults: `hostvars[host].add_caddy_image` wins
over the role default, and likewise for the other pins.

## Pipeline

`add_monitoring` runs on every host in the `monitoring` group:

1. Create `/opt/monitoring/data/snapshots` as `root:root 0755`.
2. Load the service role defaults named by `add_monitoring_export_roles`.
3. Validate that the required defaults and the monitoring group are present.
4. Read the repository commit on the controller.
5. Render `playbooks/roles/add_monitoring/templates/inventory.declared.json.j2`
   to `/opt/monitoring/data/snapshots/inventory.declared.json`.
6. Validate the result with `python3 -m json.tool`.

The app reads the file on every `/api/rack` and `/api/state` request. No restart
is needed.

### Verify

```bash
# On either monitoring host
sudo cat /opt/monitoring/data/snapshots/inventory.declared.json | python3 -m json.tool

# After signing in
curl -s https://status.co3d.eu/api/rack
```

A focused deployment run was used to compare both gateways: the generated host,
service, image, and version data is identical; only `generatedAt` differs.

## Why generation runs in add_monitoring

| Option | Verdict |
| --- | --- |
| `add_monitoring` (chosen) | Every appliance gets the declaration on deployment; no separate step; no per-host gate |
| Dedicated export playbook | Another process to remember and wire into deploys |
| Host collector on the appliance | Wrong direction: it would need repository access from the public host |

Trade-off: the declaration reflects the last deployed commit, not every local
edit. That is correct for a build specification; a stale declaration means the
deployment is stale.

## Permissions and lifecycle

- Snapshots directory: `/opt/monitoring/data/snapshots`, `root:root 0755`.
- JSON files: `0644`; the app container mounts the directory read-only.
- The declaration is regenerated on every deployment.
- It is not included in the Kuma restic backup and not restored. A restore would
  only bring back a stale declaration; deployment is the source.
- Do not use the monitoring DB for snapshots.

## Scheduling and freshness

The refresh point is the monitoring deployment itself. Re-run
`add-public-gateway.yml` after inventory or role-default changes.

Add the Kuma monitor `inventory/export` after a successful deploy, with the
48-hour missing-export threshold from the check catalog. The app shows
`generatedAt`; a later UI warning can flag snapshots older than the threshold.

## Validation

1. Coverage is structural: hosts come from `groups['all']`, so a new host cannot
   be omitted.
2. The role asserts the required role defaults exist before rendering.
3. JSON syntax is validated on the host.
4. Full JSON Schema validation in CI is still planned.
5. The app accepts only `schemaVersion: 1`; a schema change is a code and
   contract change in the same commit.

## Failure modes

| Failure | Behaviour |
| --- | --- |
| A service role default file disappears | Deployment fails at the export assertion |
| A host is added to inventory | It appears automatically in the next declaration |
| A DNS-only host is added | It appears as unmanaged on the next deployment |
| Vault value or unknown field added | The template does not read vault values; schema validation is the remaining guard |
| Inventory write fails | Previous snapshot remains; monitor reports stale |
| App unavailable | Monitoring continues; dashboard is the only casualty |

## Open decisions

- Add full JSON Schema validation and an example-based test to CI.
- Add a periodic exporter for the case where the repository changes but no
  deployment runs.
- Decide whether unmanaged DNS aliases should remain services (`james` →
  `grafana`, `licht`) or be reduced to names only.
- Extend the group/service and image maps when new roles are added.
