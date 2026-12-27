# Monitoring contracts

Versioned JSON documents the app reads from `MONITORING_SNAPSHOT_DIR`, or from
`MONITORING_BACKUPS_URL` for `backups.json` when configured. The app
checks the supported `schemaVersion` for each document. The schema for
`inventory.declared.json` is the full contract (currently version 2); the other
schemas are deliberately not frozen yet and will follow the collectors that
produce them. The producer validates JSON before publishing, and CI validates
examples once a schema is fixed.

| Document | Producer | Status |
| --- | --- | --- |
| `inventory.declared.json` | `add_monitoring` | implemented |
| `inventory.observed.json` | Host collector | planned; schema deferred to producer |
| `backups.json` | `add_restic_monitoring` on the rest-server host; `rackview` fetches it over HTTP | implemented; schema deferred to producer |
| `security.json` | Trivy scan / security collector | planned; schema deferred to producer |

Rules:

- No secrets, vault values, credential-bearing repository URLs, or unnecessary
  IP addresses.
- A new schema version means a new `schemaVersion` value and an app change. Do
  not silently change the shape of version 1.
- The declared inventory states intent; the observed inventory states reality.
  Never merge them into one document.
- Do not freeze a schema ahead of the function; document it when the producer
  is implemented and keep it versioned.

Generation plan:
[`../../history/monitoring-inventory-export.md`](../../../docs/history/monitoring-inventory-export.md).
