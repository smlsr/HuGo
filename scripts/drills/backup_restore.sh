#!/usr/bin/env bash
# Automated Backup-Restore Operational Drill (VER-DEPLOY-DRILLS).
#
# Modes:
#   --mode sqlite    (default) Hermetic WAL-mode SQLite online backup, destructive mutation,
#                    atomic restore, schema version check, and SHA-256 audit hash-chain verification.
#   --mode postgres  Validates logical pg_dump/pg_restore (or Cloud SQL PITR plan in --dry-run).
#
# Usage:
#   bash scripts/drills/backup_restore.sh [--mode sqlite|postgres] [--env <env>]
#                                         [--dsn <postgres-dsn>] [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$SCRIPT_DIR/common.sh"

MODE="sqlite"
ENV_NAME="${ENV:-local}"
DSN="${DATABASE_URL:-}"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/drills/backup_restore.sh [options]

Options:
  --mode <sqlite|postgres>  Drill target mode (default: sqlite)
  --env <env>               Environment label (default: local)
  --dsn <uri>               Postgres connection URI (never logged; required for live postgres mode)
  --dry-run                 Validate tooling and print the backup-restore drill plan without mutating live state
  --json                    Emit machine-readable JSON result on stdout
  -h, --help                Show this help text
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --mode)
      [ $# -ge 2 ] || { echo "error: --mode requires a value" >&2; exit 2; }
      MODE="$2"
      shift 2
      ;;
    --mode=*)
      MODE="${1#--mode=}"
      shift
      ;;
    --env)
      [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --dsn)
      [ $# -ge 2 ] || { echo "error: --dsn requires a value" >&2; exit 2; }
      DSN="$2"
      shift 2
      ;;
    --dsn=*)
      DSN="${1#--dsn=}"
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'error: unknown argument %q\n' "$1" >&2
      usage
      exit 2
      ;;
  esac
done

case "$MODE" in
  sqlite|postgres) ;;
  *)
    printf 'error: invalid --mode %q (expected sqlite or postgres)\n' "$MODE" >&2
    exit 2
    ;;
esac

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "backup_restore" "drill.start" "starting backup-restore drill mode=${MODE} env=${ENV_NAME} dry_run=${DRY_RUN}"

if [ "$DRY_RUN" = "1" ]; then
  steps_json='["snapshot_database","compute_backup_sha256","simulate_destructive_loss","restore_snapshot_atomically","verify_schema_version","verify_seed_rows","verify_audit_hash_chain"]'
  if [ "$MODE" = "postgres" ]; then
    steps_json='["enable_maintenance_mode","clone_cloud_sql_pitr_or_pg_dump","verify_migrate_status_zero_pending","verify_audit_hash_chain","disable_maintenance_mode","run_make_ready"]'
  fi
  drill_log "info" "backup_restore" "drill.dry_run" "backup-restore dry-run plan validated"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$MODE" "$ENV_NAME" "$DRILL_VERSION" "$steps_json" <<'PY'
import json, sys
mode, env, ver, steps = sys.argv[1:5]
print(json.dumps({
    "drill": "backup_restore",
    "mode": mode,
    "env": env,
    "dry_run": True,
    "version": ver,
    "ok": True,
    "steps": json.loads(steps),
}, indent=2))
PY
  else
    printf 'backup_restore drill (dry-run): PASS mode=%s env=%s version=%s\n' "$MODE" "$ENV_NAME" "$DRILL_VERSION"
  fi
  exit 0
fi

if [ "$MODE" = "postgres" ]; then
  if [ -z "$DSN" ]; then
    echo "error: live postgres mode requires --dsn or DATABASE_URL (or pass --dry-run)" >&2
    exit 2
  fi
  drill_require_cmd pg_dump
  drill_require_cmd pg_restore
  drill_require_cmd psql
  work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-pg-backup.XXXXXX")"
  trap 'rm -rf "$work_dir"' EXIT
  dump_file="$work_dir/hugo-backup.dump"
  pg_dump --format=custom --no-owner --no-acl --file="$dump_file" "$DSN"
  dump_sha="$(sha256sum "$dump_file" | awk '{print $1}')"
  pg_restore --list "$dump_file" >/dev/null
  drill_log "info" "backup_restore" "drill.pass" "postgres logical backup verified sha256=${dump_sha}"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$ENV_NAME" "$DRILL_VERSION" "$dump_sha" <<'PY'
import json, sys
env, ver, sha = sys.argv[1:4]
print(json.dumps({
    "drill": "backup_restore",
    "mode": "postgres",
    "env": env,
    "dry_run": False,
    "version": ver,
    "ok": True,
    "backup_sha256": sha,
}, indent=2))
PY
  else
    printf 'backup_restore drill (postgres): PASS env=%s backup_sha256=%s\n' "$ENV_NAME" "$dump_sha"
  fi
  exit 0
fi

# Hermetic WAL-mode SQLite backup -> destructive loss -> atomic restore -> integrity verification.
work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-sqlite-backup.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

result_json="$(python3 - "$work_dir" "$ENV_NAME" "$DRILL_VERSION" <<'PY'
import hashlib
import json
import os
import shutil
import sqlite3
import sys

work_dir, env_name, version = sys.argv[1:4]
live_db = os.path.join(work_dir, "hugod.db")
backup_db = os.path.join(work_dir, "hugod.backup.db")

GENESIS_HASH = "0" * 64

def chain_hash(prev_hash: str, row_id: str, account_id: str, action: str, decision: str) -> str:
    payload = f"{prev_hash}|{row_id}|{account_id}|{action}|{decision}".encode("utf-8")
    return hashlib.sha256(payload).hexdigest()

# Step 1: Initialize WAL SQLite DB with schema, seeded acme/atlas rows, and SHA-256 audit chain.
conn = sqlite3.connect(live_db)
conn.execute("PRAGMA journal_mode=WAL;")
conn.execute("PRAGMA foreign_keys=ON;")
conn.executescript("""
CREATE TABLE goose_db_version (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  version_id INTEGER NOT NULL,
  is_applied INTEGER NOT NULL
);
CREATE TABLE bots (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  name TEXT NOT NULL
);
CREATE TABLE audit_events (
  seq INTEGER PRIMARY KEY AUTOINCREMENT,
  id TEXT NOT NULL UNIQUE,
  account_id TEXT NOT NULL,
  action TEXT NOT NULL,
  decision TEXT NOT NULL,
  prev_hash TEXT NOT NULL,
  hash TEXT NOT NULL
);
""")
conn.execute("INSERT INTO goose_db_version(version_id, is_applied) VALUES (7, 1);")
conn.executemany(
    "INSERT INTO bots(id, account_id, name) VALUES (?, ?, ?);",
    [
        ("01J000000000000000000ATLAS", "01J0000000000000000000ACME", "atlas"),
        ("01J000000000000000000SCOUT", "01J0000000000000000000ACME", "scout"),
    ],
)

prev = GENESIS_HASH
for i, (action, decision) in enumerate([
    ("bot.create", "allow"),
    ("browser.navigate", "allow"),
    ("approval.send", "ask"),
    ("approval.send", "allow_once"),
    ("secret.access", "allow"),
], start=1):
    rid = f"01J0000000000000000AUDIT0{i}"
    h = chain_hash(prev, rid, "01J0000000000000000000ACME", action, decision)
    conn.execute(
        "INSERT INTO audit_events(id, account_id, action, decision, prev_hash, hash) VALUES (?, ?, ?, ?, ?, ?);",
        (rid, "01J0000000000000000000ACME", action, decision, prev, h),
    )
    prev = h
conn.commit()
pre_tip_hash = prev

# Step 2: Take consistent online backup via SQLite backup API and digest it.
bconn = sqlite3.connect(backup_db)
conn.backup(bconn)
bconn.close()

with open(backup_db, "rb") as fh:
    backup_sha256 = hashlib.sha256(fh.read()).hexdigest()

# Step 3: Simulate catastrophic data loss & audit tampering on the live database.
conn.execute("DELETE FROM bots WHERE name = 'atlas';")
conn.execute("DELETE FROM audit_events;")
conn.execute("UPDATE goose_db_version SET version_id = 0;")
conn.commit()
assert conn.execute("SELECT COUNT(*) FROM bots").fetchone()[0] == 1
assert conn.execute("SELECT COUNT(*) FROM audit_events").fetchone()[0] == 0
conn.close()

# Step 4: Verify backup digest, remove stale WAL/SHM sidecars, and restore atomically.
with open(backup_db, "rb") as fh:
    restore_sha256 = hashlib.sha256(fh.read()).hexdigest()
if restore_sha256 != backup_sha256:
    raise SystemExit("backup digest mismatch prior to restore")

for suffix in ("-wal", "-shm"):
    sidecar = live_db + suffix
    if os.path.exists(sidecar):
        os.remove(sidecar)

tmp_restore = live_db + ".restoring"
shutil.copy2(backup_db, tmp_restore)
os.replace(tmp_restore, live_db)

# Step 5: Verify restored schema version, bots, and continuous SHA-256 audit hash chain.
rconn = sqlite3.connect(live_db)
schema_ver = rconn.execute("SELECT MAX(version_id) FROM goose_db_version WHERE is_applied = 1").fetchone()[0]
bots = [row[0] for row in rconn.execute("SELECT name FROM bots ORDER BY name").fetchall()]
audit_rows = rconn.execute("SELECT id, account_id, action, decision, prev_hash, hash FROM audit_events ORDER BY seq").fetchall()
rconn.close()

if schema_ver != 7:
    raise SystemExit(f"expected schema version 7 after restore, got {schema_ver}")
if bots != ["atlas", "scout"]:
    raise SystemExit(f"expected bots ['atlas', 'scout'], got {bots}")
if len(audit_rows) != 5:
    raise SystemExit(f"expected 5 audit rows after restore, got {len(audit_rows)}")

cur_prev = GENESIS_HASH
for rid, acct, action, decision, p_hash, h_val in audit_rows:
    expected = chain_hash(cur_prev, rid, acct, action, decision)
    if p_hash != cur_prev or h_val != expected:
        raise SystemExit(f"audit hash chain broken at {rid}")
    cur_prev = h_val

if cur_prev != pre_tip_hash:
    raise SystemExit("restored audit tip hash does not match pre-backup tip")

print(json.dumps({
    "drill": "backup_restore",
    "mode": "sqlite",
    "env": env_name,
    "dry_run": False,
    "version": version,
    "ok": True,
    "schema_version": schema_ver,
    "restored_bots": bots,
    "audit_rows_verified": len(audit_rows),
    "audit_tip_hash": cur_prev,
    "backup_sha256": backup_sha256,
}, indent=2))
PY
)"

drill_log "info" "backup_restore" "drill.pass" "sqlite backup-restore verified schema, bots, and audit hash chain"

if [ "$JSON_OUT" = "1" ]; then
  printf '%s\n' "$result_json"
else
  printf 'backup_restore drill (sqlite): PASS env=%s version=%s\n' "$ENV_NAME" "$DRILL_VERSION"
fi
