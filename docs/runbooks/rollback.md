# Runbook: Rollback a Release

- **Audience:** Operators and on-call engineers
- **Scope:** Automatic and manual rollback of a HUGO Helm release in GKE, plus expand-only schema verification
- **Related specs:** [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md), [`docs/spec/SCHEMA.md`](../spec/SCHEMA.md)

## When Rollback Happens Automatically

During `make deploy ENV=<env> REL=<rel>`, `scripts/deploy/deploy.sh` snapshots the last healthy deployed Helm revision and 5-part version before upgrading. It triggers `helm rollback` automatically when any of the following fail:

- `helm upgrade --install --wait --timeout <duration>`
- `kubectl rollout status` for `hugo-cloud-{api,hub,scheduler,worker}`, `hugo-web`, `hugo-bifrost`, or `hugo-system/hugo-otel-collector`
- `tier-parity` polling `GET /api/v1/healthz?all=true` (`allUp && allVersionMatch` for the target 5-part version)
- Post-deploy smoke verification (`builtin_cloud_smoke` or `--smoke-cmd`)

On automatic rollback, stderr logs both the failed 5-part version and the restored previous 5-part version.

## Manual Rollback Procedure

1. Preview the target revision without mutating cluster state:

```bash
bash scripts/deploy/deploy.sh --rollback --env "$ENV" --dry-run
```

2. Execute the rollback to the previous healthy Helm revision (or specify an explicit `REV=<n>`):

```bash
make rollback ENV="$ENV"
# Or target a specific Helm revision:
make rollback ENV="$ENV" REV=4
```

3. Verify cluster readiness, fleet version parity, and zero unexpected error logs:

```bash
make ready ENV="$ENV"
make verify-clean-logs ENV="$ENV"
```

4. Confirm `GET /api/v1/healthz?all=true` reports `allUp: true`, `allVersionMatch: true`, and the restored 5-part version in `X-Hugo-Version`.

## Schema Compatibility (N-1 Rule)

All cloud (`db/migrations/*.sql`) and bot (`db/migrations/bot/*.sql`) migrations are strictly **expand-only**. Never run destructive `DROP TABLE` or `DROP COLUMN` statements in `Up` migrations so an N-1 binary can safely run against an N schema during rollback.

Note: `hugo-cloud migrate` refuses to start if the database schema version exceeds a binary's embedded migrations (`schema is newer than this build`, `migrate.ErrSchemaNewer`). If a forward migration ran and you must roll back to an older binary that does not recognize the newer Goose migration number, validate compatibility with `scripts/drills/migration_rollback.sh` and restore or coordinate schema state per [Runbook: Restore from Backup](restore-from-backup.md).

## Automated Drills

```bash
bash tests/drills/rollback.sh --dry-run --env ci
bash scripts/drills/migration_rollback.sh --dry-run
```
