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
| Role, exposure, services (managed) | `monitoring` on each host in `inventory/hosts.yml` |
| Unmanaged hosts | `homelab_dns_records`, minus names owned by managed hosts |
| Commit | `git rev-parse HEAD` on the controller |
| Generated time | controller time at render, UTC |

Role, exposure, and service list are facts about the declared host, so they live
in `inventory/hosts.yml` rather than being inferred from group names in the
template. The template only serializes those facts and derives unmanaged hosts
from DNS records.

## Derivation rules

### Hosts

- Managed: every host in `groups['all']`, excluding `localhost`. Every managed
  host must have `monitoring` with `role`, `exposure`, and `services`.
- Unmanaged: DNS records in `inventory/group_vars/all/dns.yml` whose base name
  is not an inventory host, a `dns_name`, or a `dns_aliases` entry.
- DNS names for the same unmanaged host across LAN and VPN IPs merge into one
  entry.
- Seed/PXE-only names such as `autoinstall-seed` are ignored.
- The first remaining alias becomes the id; other aliases become services.
  For example, `james`/`licht`/`grafana` produce one unmanaged `james` entry
  with `grafana` and `licht` services.
- Unmanaged hosts get role `unmanaged`, exposure `internal`, and
  `managed: false`.

## Pipeline

`add_monitoring` runs on every host in the `monitoring` group:

1. Create `/opt/monitoring/data/snapshots` as `root:root 0755`.
2. Validate that the monitoring group and every managed host's `monitoring`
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
