# Monitoring contracts

Versioned JSON documents the app reads from `MONITORING_SNAPSHOT_DIR`. The app
only checks `schemaVersion === 1`; the schemas here are the full contract and
should be validated by the producer in CI.

| Document | Producer | Status |
| --- | --- | --- |
| `inventory.declared.json` | `add_monitoring` | implemented |
| `inventory.observed.json` | Host collector | planned |
| `backups.json` | Backup checker on `restic1` | planned |
| `security.json` | Trivy scan | planned |

Rules:

- No secrets, vault values, credential-bearing repository URLs, or unnecessary
  IP addresses.
- A new schema version means a new `schemaVersion` value and an app change. Do
  not silently change the shape of version 1.
- The declared inventory states intent; the observed inventory states reality.
  Never merge them into one document.

Generation plan:
[`context/llm/monitoring-inventory-export.md`](../../llm/monitoring-inventory-export.md).
