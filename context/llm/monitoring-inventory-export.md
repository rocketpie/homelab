# Declared inventory export

Status: **implemented in `add_monitoring`**. There is no separate declaration
file and no app-host gate. Every monitoring host generates the same declaration
from the repository during deployment. Managed host facts live on each host in
`inventory/hosts.yml` under `monitoring`.

Image, package, and SBOM data are **not** part of the declared inventory. Those
belong to the observed inventory and SBOM/security artifacts.

Related: [`context/TODO-monitoring.md`](../TODO-monitoring.md) Phase 5 and the
[`inventory.declared` contract](../monitoring/contracts/inventory.declared.schema.json).

## Goal

Produce `inventory.declared.json` from the existing repository and place it in
the app snapshot directory so `/api/state` answers:

> What do we intend to exist, with which role, exposure, and services?

## Declaration is not state

This document is the declared plane only. It describes the repository, not the
running appliance:

- no observed container digests, ports, process state, or update counts;
- no image tags, package versions, or SBOM contents;
- no host-specific runtime differences;
- no secrets, vault values, credentials, or IP addresses.

Both `gateway1` and `gateway2` run the monitoring appliance. One is the
dev/int instance and one is prod, but the declaration is identical because it
comes from the same repository. Observed differences belong in
`inventory.observed.json` later.

## Sources of truth

The export reads:

| Output field | Source |
| --- | --- |
| Host list | `groups['all']` from `inventory/hosts.yml`, excluding the controller |
| Role, services | `monitoring` on each host in `inventory/hosts.yml` |
| Managed flag | False when the host is in the `unmanaged` group |
| Exposure | Derived from `network`: no non-VPN address → `public`; local address + `network['vpn.lan']` → `vpn`; local address only → `internal` |
| Commit | `git rev-parse HEAD` on the controller |
| Generated time | controller time at render, UTC |

All homelab hosts, including unmanaged ones, live in `inventory/hosts.yml`.
`ansible_host` is the connection name; `network` maps DNS suffixes to IPv4
addresses (`lan`, `vpn.lan`, etc.). Role and service list are facts about the
declared host, so they live in the same host entry.

Exposure follows the network shape: a host without a non-VPN address is
`public`; a host with a local address and `network['vpn.lan']` is `vpn`; a host
with only a local address is `internal`. Public gateways intentionally have no
local `lan`/`pxe.lan` address. `role` does not affect exposure.

### Role semantics

The host `role` is a single primary classification for display and risk
classification. In the current rackview it provides section placement and
ordering within the managed section, plus the label fallback when a host has no
services. It is not used to decide which Ansible roles or playbooks run; those
come from host groups and playbooks.

`services` is the multi-valued list of monitored units. Each entry maps to the
Uptime Kuma monitor contract `host/<id>/<service>`.

## Derivation rules

### Hosts

- Every host in `groups['all']`, excluding `localhost`, must have `monitoring`
  with `role` and `services`.
- Exposure: `public` when no non-VPN network address is set, `vpn` when a local
  address and `network['vpn.lan']` are set, otherwise `internal`.
- Hosts in the `unmanaged` group get `managed: false`; the rest get
  `managed: true`. Unmanaged hosts still declare role, services, local IP, and
  optional overlay IP in `inventory/hosts.yml`.
- Non-host names such as `autoinstall-seed` or PXE records remain only in
  `homelab_dns_records` and are not part of the declared host list.

## Pipeline

`add_monitoring` runs on every host in the `monitoring` group:

1. Create `/opt/monitoring/data/snapshots` as `root:root 0755`.
2. Validate that the monitoring group and every inventory host's `monitoring`
   metadata are present.
3. Read the repository commit on the controller.
4. Render `playbooks/roles/add_monitoring/templates/inventory.declared.json.j2`
   to `/opt/monitoring/data/snapshots/inventory.declared.json`.
5. Validate the result with `python3 -m json.tool`.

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
role, exposure, and service data is identical; only `generatedAt` differs.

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
`add-public-gateway.yml` after inventory changes.

Add the Kuma monitor `inventory/export` after a successful deploy, with the
48-hour missing-export threshold from the check catalog. The app shows
`generatedAt`; a later UI warning can flag snapshots older than the threshold.

## Validation

1. Coverage is structural: hosts come from `groups['all']`, so a new host cannot
   be omitted, and every managed host must declare `monitoring`.
2. The role asserts the monitoring group and host metadata are present.
3. JSON syntax is validated on the host.
4. Full JSON Schema validation in CI is still planned.
5. The app accepts only the supported `schemaVersion`; a schema change is a code
   and contract change in the same commit.

## Failure modes

| Failure | Behaviour |
| --- | --- |
| A host is added to inventory without `monitoring` metadata | Deployment fails at the metadata assertion |
| A host is added to inventory | It appears automatically in the next declaration once metadata is added |
| A host is added to the `unmanaged` group | It appears with `managed: false` on the next deployment |
| Vault value or unknown field added | The template does not read vault values; schema validation is the remaining guard |
| Inventory write fails | Previous snapshot remains; monitor reports stale |
| App unavailable | Monitoring continues; dashboard is the only casualty |

## Open decisions

- Add full JSON Schema validation and an example-based test to CI.
- Add a periodic exporter for the case where the repository changes but no
  deployment runs.
