# HUGO Operational Runbooks

Step-by-step operational procedures for HUGO cloud (`ci`, `dev`, `qa`, `uat`, `staging`, `prod`) and local Compose environments. Every runbook uses turnkey `make` targets or scripts under `scripts/` and `tests/drills/` — never hand-edited cluster manifests or plaintext secrets in shell history.

| Runbook | When to Use | Automated Drill |
| --- | --- | --- |
| [Deploy a Release](deploy.md) | Promote an already-built digest release (`REL=<build\|hash\|version\|latest>`) to an environment | [`scripts/drills/upgrade.sh`](../../scripts/drills/upgrade.sh) |
| [Rollback a Release](rollback.md) | Recover from a bad deployment, failed readiness, or post-deploy regression | [`tests/drills/rollback.sh`](../../tests/drills/rollback.sh) |
| [Failover](failover.md) | Handle host-to-companion bot failover, cloud provider fallback, or regional recovery | [`tests/drills/drift.sh`](../../tests/drills/drift.sh) |
| [Restore from Backup](restore-from-backup.md) | Restore Cloud SQL Postgres 17 (PITR or dump) or local `hugod.db` SQLite and verify audit chain | [`scripts/drills/backup_restore.sh`](../../scripts/drills/backup_restore.sh) |
| [Rotate Keys and Secrets](rotate-keys.md) | Zero-downtime rotation of KMS KEKs, `SESSION_SIGNING_KEY`, `BIFROST_ADMIN_KEY`, and platform secrets | [`scripts/drills/secret_rotation.sh`](../../scripts/drills/secret_rotation.sh) |
| [Revoke a Plugin](revoke-plugin.md) | Emergency revocation of a compromised plugin version or publisher signing key | — |
| [Inference Outage](inference-outage.md) | Triage Bifrost, Vertex AI, AI Studio, or upstream LLM provider outages | — |
| [Browser MCP BYOK & Corporate VPN](browser-mcp-byok-vpn.md) | Configure BYOK Browserbase/Kernel keys, revoke local DevTools tabs, and troubleshoot offline-laptop VPN queues (`CR-007`) | — |
| [Force-Update Version Gate](force-update-gate.md) | Raise or roll back `min_supported_version` (`426` / WS `4426`) without rebuilding binaries (`CR-009`) | [`scripts/drills/force_update.sh`](../../scripts/drills/force_update.sh) |

See also the [Operator Handbook](../operator/README.md) and [Technical Reference](../technical/README.md).
