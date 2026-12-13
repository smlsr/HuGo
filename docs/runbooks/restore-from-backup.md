# Runbook: Restore from Backup

- **Audience:** Operators and database administrators
- **Scope:** Cloud SQL Postgres 17 Point-in-Time Recovery (PITR), logical `pg_dump`/`pg_restore`, and local `hugod.db` SQLite recovery
- **Related specs:** [`docs/spec/INFRA.md`](../spec/INFRA.md), [`docs/spec/SCHEMA.md`](../spec/SCHEMA.md), [`docs/spec/SEED.md`](../spec/SEED.md)

## Backup Configuration

- **Cloud SQL Postgres 17 (`deploy/terraform/modules/data/`):**
  - `hugo-<env>-pg` runs with `point_in_time_recovery_enabled = true`, 7-day transaction log retention, 14 automated daily backups, private IP only (`ipv4_enabled = false`), and CMEK (`kms_key_data_id`).
  - `prod` enforces `REGIONAL` availability and `deletion_protection = true`.
- **GCS object buckets (`blobs`, `releases`, `plugins`):** Object versioning enabled with CMEK encryption (`kms_key_data_id`).
- **Local `hugod` SQLite (`<dataDir>/hugod.db`):** WAL mode with `foreign_keys = ON`. Always back up using SQLite's online backup API (`sqlite3 "$DB" ".backup '$DEST'"`) rather than copying a live WAL file directly.

## Cloud SQL Postgres 17 PITR Procedure

1. Enable Platform Maintenance Mode (`S39`, `PUT /api/v1/platform/maintenance`) to drain writes and stop background scheduler/worker activity cleanly.
2. Clone the Cloud SQL instance to the exact recovery timestamp (RFC 3339 UTC) without overwriting the live instance first:

```bash
gcloud sql instances clone "hugo-${ENV}-pg" "hugo-${ENV}-pg-restore-$(date -u +%Y%m%d%H%M)" \
  --point-in-time="${RESTORE_TIMESTAMP_UTC}" \
  --project="${PROJECT}"
```

3. Verify schema migration status and zero pending migrations against the restored clone:

```bash
hugo-cloud migrate status --env "$ENV"
```

4. Validate tenant integrity, audit log hash-chain continuity (`audit_events.prev_hash` → `hash` starting from genesis), and key record counts before cutting over `DATABASE_URL` in Secret Manager (`hugo-database-url`).
5. Disable Maintenance Mode (`S39`) and verify:

```bash
make ready ENV="$ENV"
make verify-clean-logs ENV="$ENV"
```

## Local Stack / SQLite Restore Procedure

1. Stop local `hugod` (`hugo service uninstall` or stop the daemon process) or local Compose (`make down`).
2. Restore the snapshot atomically into `<dataDir>/hugod.db` (removing stale `-wal` and `-shm` sidecars from the corrupted instance).
3. Restart `hugod` / `make up`, verify `hugo-cloud migrate status` reports `0 pending`, and confirm `make ready` passes.

## Automated Backup-Restore Drill

Execute the hermetic backup-restore drill (supports `--dry-run`, `--mode sqlite`, and `--mode postgres`):

```bash
bash scripts/drills/backup_restore.sh --dry-run
bash scripts/drills/backup_restore.sh --mode sqlite
```
