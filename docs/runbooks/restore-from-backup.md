# Runbook: Restore from Backup

- **Audience:** Operators and database administrators
- **Scope:** Cloud SQL Postgres 17 Point-in-Time Recovery (PITR), logical `pg_dump`/`pg_restore`, local Compose Postgres recovery, and local `hugod.db` SQLite recovery
- **Related specs:** [`docs/spec/INFRA.md`](../spec/INFRA.md), [`docs/spec/SCHEMA.md`](../spec/SCHEMA.md), [`docs/spec/SEED.md`](../spec/SEED.md)

## Backup Configuration

- **Cloud SQL Postgres 17 (`deploy/terraform/modules/data/`):**
  - `hugo-<env>-pg` runs with `point_in_time_recovery_enabled = true`, 7-day transaction log retention, 14 automated daily backups, private IP only (`ipv4_enabled = false`), and CMEK (`kms_key_data_id`).
  - `prod` enforces `REGIONAL` availability and `deletion_protection = true`.
- **GCS object buckets (`blobs`, `releases`, `plugins`):** Object versioning enabled with CMEK encryption (`kms_key_data_id`).
- **Local `hugod` SQLite (`${HUGO_DATA_DIR:-$HOME/.hugo}/hugod.db`):** WAL mode with `foreign_keys = ON`. Always back up using SQLite's online backup API (`sqlite3 "$DB" ".backup '$DEST'"`) rather than copying a live WAL file directly.

## Cloud SQL Postgres 17 PITR Procedure

1. Enable Platform Maintenance Mode (`S39`, `PUT /api/v1/platform/maintenance`) to drain writes and stop background scheduler/worker activity cleanly.
2. Clone the Cloud SQL instance to the exact recovery timestamp (RFC 3339 UTC) without overwriting the live instance first:

```bash
gcloud sql instances clone "hugo-${ENV}-pg" "hugo-${ENV}-pg-restore-$(date -u +%Y%m%d%H%M)" \
  --point-in-time="${RESTORE_TIMESTAMP_UTC}" \
  --project="${PROJECT}"
```

3. Verify schema migration status and zero pending migrations against the **restored clone** prior to cutover. Because the clone is private-IP only (`ipv4_enabled = false`), run this from inside the VPC or through the Cloud SQL Auth Proxy, and pass the clone URI via `DATABASE_URL` in the environment (do **not** use `--env "$ENV"`, which resolves the live Secret Manager `hugo-database-url`, and avoid `--dsn` on argv so credentials do not appear in `ps`; `--dsn` is only an alternative when argv exposure is acceptable):

```bash
DATABASE_URL="$CLONE_DATABASE_URL" hugo-cloud migrate status
```

4. Validate tenant integrity, per-account audit log hash-chain continuity (`audit_events.hash_prev` → `hash` ordered by ULID `id`, with `hash = sha256(hash_prev || canonical_json)` starting from genesis `000...000` per [`docs/spec/SCHEMA.md`](../spec/SCHEMA.md)), and key record counts before cutting over `DATABASE_URL` in Secret Manager (`hugo-database-url`).
5. Disable Maintenance Mode (`S39`) and verify:

```bash
make ready ENV="$ENV"
make verify-clean-logs ENV="$ENV"
```

## Local `hugod.db` SQLite Restore Procedure

1. Stop local `hugod` (`hugo service uninstall` or stop the daemon process).
2. Restore the snapshot atomically into `${HUGO_DATA_DIR:-$HOME/.hugo}/hugod.db` (default `HUGO_DATA_DIR` is `~/.hugo`), removing stale `-wal` and `-shm` sidecars from the corrupted instance.
3. Verify the restored bot SQLite schema with explicit `--dialect sqlite --dsn`. Note that `hugo-cloud migrate` requires the SQLite path to match `^[A-Za-z0-9._/-]+$` (or a `file:` URI — paths with spaces or Windows `C:\...` paths are rejected), and passing a nonexistent path silently creates an empty SQLite file that reports pending migrations:

```bash
hugo-cloud migrate status --dialect sqlite --dsn "${HUGO_DATA_DIR:-$HOME/.hugo}/hugod.db"
```

4. Restart `hugod` and verify bot readiness.

## Local Compose Postgres Restore Procedure

1. Stop the local stack (`make down`) or quiesce writes, restore the Postgres dump into the local Compose Postgres instance, and bring the stack back up (`make up`).
2. Verify Cloud Postgres schema status reports `0 pending` and confirm readiness:

```bash
hugo-cloud migrate status
make ready
```

## Automated Backup-Restore Drill

Execute the backup-restore drill (supports `--dry-run`, `--mode sqlite` synthetic model verification, and `--mode postgres` logical `pg_dump` + isolated scratch-DB `pg_restore` using `DATABASE_URL` from the environment):

```bash
bash scripts/drills/backup_restore.sh --dry-run
bash scripts/drills/backup_restore.sh --mode sqlite
```
