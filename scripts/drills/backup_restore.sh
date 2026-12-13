#!/usr/bin/env bash
# Automated Backup-Restore Operational Drill (VER-DEPLOY-DRILLS).
#
# Modes:
#   --mode sqlite    (default) Hermetic WAL-mode SQLite synthetic model drill: online backup,
#                    destructive mutation, atomic restore, schema version check, and SHA-256
#                    audit hash-chain (hash_prev -> hash) verification.
#   --mode postgres  Logical pg_dump -> isolated scratch DB pg_restore -> goose_db_version
#                    parity, audit_events row-count parity, and per-account hash_prev linkage
#                    verification (ordered by ULID id from genesis 64 zeros).
#                    Pass DATABASE_URL via environment (preferred over --dsn so credentials
#                    never appear on argv). Split into PG* env vars + 0600 PGPASSFILE for libpq;
#                    all command stderr is scrubbed through drill_redact.
#
# Usage:
#   DATABASE_URL="postgres://..." bash scripts/drills/backup_restore.sh --mode postgres [--env <env>] [--json]
#   bash scripts/drills/backup_restore.sh [--mode sqlite|postgres] [--env <env>] [--dry-run] [--json]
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
  --dsn <uri>               Postgres connection URI or libpq DSN (prefer DATABASE_URL env var to keep creds off argv)
  --dry-run                 Validate tooling and print the backup-restore drill plan without mutating live state
  --json                    Emit machine-readable JSON result on stdout
  -h, --help                Show this help text

Environment:
  DATABASE_URL              Preferred way to supply Postgres URI for live --mode postgres (never logged)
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
  steps_json='["snapshot_database","compute_backup_sha256","simulate_destructive_loss","restore_snapshot_atomically","verify_schema_version","verify_seed_rows","verify_audit_hash_chain_model"]'
  if [ "$MODE" = "postgres" ]; then
    steps_json='["enable_maintenance_mode","pg_dump_or_cloud_sql_pitr_clone","create_isolated_scratch_db","pg_restore_into_scratch_db","verify_goose_db_version_parity","verify_audit_events_count_and_hash_prev_linkage","drop_scratch_db","disable_maintenance_mode","run_make_ready"]'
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
    echo "error: live postgres mode requires DATABASE_URL env var or --dsn (or pass --dry-run)" >&2
    exit 2
  fi
  drill_require_cmd pg_dump
  drill_require_cmd pg_restore
  drill_require_cmd psql

  work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-pg-backup.XXXXXX")"
  chmod 0700 "$work_dir"
  pg_env_file="$work_dir/pg.env"
  pgpass_file="$work_dir/pgpass"
  err_file="$work_dir/cmd.err"
  scratch_db=""
  source_db=""

  cleanup_pg() {
    local rc=$?
    if [ -n "$scratch_db" ] && [ "$scratch_db" != "$source_db" ]; then
      psql --dbname=postgres -v ON_ERROR_STOP=1 \
        -c "DROP DATABASE IF EXISTS \"${scratch_db}\" WITH (FORCE);" >/dev/null 2>"$err_file" \
        || psql --dbname=postgres -v ON_ERROR_STOP=1 \
          -c "DROP DATABASE IF EXISTS \"${scratch_db}\";" >/dev/null 2>"$err_file" \
        || {
          local safe_err
          safe_err="$(drill_redact < "$err_file")"
          drill_log "error" "backup_restore" "scratch_db.cleanup_failed" "failed dropping scratch db ${scratch_db}: ${safe_err}"
          [ "$rc" -eq 0 ] && rc=1
        }
    fi
    rm -rf "$work_dir"
    exit "$rc"
  }
  trap cleanup_pg EXIT

  # Parse DSN via stdin (`python3 -c`, never argv and never a stdin-eating heredoc) into
  # 0600 PG* env vars + PGPASSFILE so credentials never touch process argv.
  if ! printf '%s' "$DSN" | python3 -c '
import os, re, shlex, sys, urllib.parse

env_path, pass_path = sys.argv[1:3]
dsn = sys.stdin.read().strip()
if not dsn:
    raise SystemExit("empty postgres DSN")

LIBPQ_MAP = {
    "host": "PGHOST",
    "hostaddr": "PGHOSTADDR",
    "port": "PGPORT",
    "user": "PGUSER",
    "password": "PGPASSWORD",
    "dbname": "PGDATABASE",
    "sslmode": "PGSSLMODE",
    "sslrootcert": "PGSSLROOTCERT",
    "sslcert": "PGSSLCERT",
    "sslkey": "PGSSLKEY",
    "options": "PGOPTIONS",
    "application_name": "PGAPPNAME",
    "connect_timeout": "PGCONNECT_TIMEOUT",
    "target_session_attrs": "PGTARGETSESSIONATTRS",
}


def parse_kv_dsn(s: str) -> dict[str, str]:
    parsed: dict[str, str] = {}
    i, n = 0, len(s)
    while i < n:
        while i < n and s[i].isspace():
            i += 1
        if i >= n:
            break
        k_start = i
        while i < n and not s[i].isspace() and s[i] != "=":
            i += 1
        key = s[k_start:i].lower()
        while i < n and s[i].isspace():
            i += 1
        if i >= n or s[i] != "=":
            raise SystemExit(f"malformed libpq DSN near keyword {key!r}: missing =")
        i += 1
        while i < n and s[i].isspace():
            i += 1
        if i >= n:
            val = ""
        elif s[i] == "\x27":
            i += 1
            chars: list[str] = []
            closed = False
            while i < n:
                if s[i] == "\\" and i + 1 < n:
                    chars.append(s[i + 1])
                    i += 2
                elif s[i] == "\x27":
                    i += 1
                    closed = True
                    break
                else:
                    chars.append(s[i])
                    i += 1
            if not closed:
                raise SystemExit(f"unterminated single-quoted value for libpq keyword {key!r}")
            val = "".join(chars)
        else:
            v_start = i
            while i < n and not s[i].isspace():
                if s[i] == "\\" and i + 1 < n:
                    i += 2
                else:
                    i += 1
            val = re.sub(r"\\(.)", r"\1", s[v_start:i])
        parsed[key] = val
    return parsed


cfg: dict[str, str] = {}
if "://" in dsn:
    u = urllib.parse.urlparse(dsn)
    if u.hostname:
        cfg["PGHOST"] = urllib.parse.unquote(u.hostname)
    if u.port is not None:
        cfg["PGPORT"] = str(u.port)
    if u.username:
        cfg["PGUSER"] = urllib.parse.unquote(u.username)
    if u.password is not None:
        cfg["PGPASSWORD"] = urllib.parse.unquote(u.password)
    db = u.path.lstrip("/")
    if db:
        cfg["PGDATABASE"] = urllib.parse.unquote(db)
    for part in u.query.split("&"):
        if not part or "=" not in part:
            continue
        raw_k, raw_v = part.split("=", 1)
        qk = urllib.parse.unquote(raw_k).strip().lower()
        qv = urllib.parse.unquote(raw_v)
        mapped = LIBPQ_MAP.get(qk)
        if mapped and qv != "":
            cfg[mapped] = qv
else:
    for k, v in parse_kv_dsn(dsn).items():
        mapped = LIBPQ_MAP.get(k)
        if mapped and v != "":
            cfg[mapped] = v

if not cfg.get("PGDATABASE"):
    raise SystemExit("postgres DSN must specify a database name")

pw = cfg.pop("PGPASSWORD", None)
if pw is not None:
    if "\n" in pw or "\r" in pw:
        raise SystemExit("postgres password cannot contain newline characters")
    esc = pw.replace("\\", "\\\\").replace(":", "\\:")
    fd = os.open(pass_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write(f"*:*:*:*:{esc}\n")
    cfg["PGPASSFILE"] = pass_path

fd = os.open(env_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as fh:
    for k, v in sorted(cfg.items()):
        fh.write(f"export {k}={shlex.quote(v)}\n")
' "$pg_env_file" "$pgpass_file" 2>"$err_file"; then
    safe_err="$(drill_redact < "$err_file")"
    printf 'error: failed to parse postgres DSN: %s\n' "$safe_err" >&2
    exit 2
  fi

  # Clear ambient PG* variables before sourcing the parsed DSN so caller environment
  # can never override or mix connection settings with the parsed DSN.
  unset PGHOST PGHOSTADDR PGPORT PGUSER PGPASSWORD PGPASSFILE PGDATABASE \
    PGSERVICE PGSERVICEFILE PGSSLMODE PGSSLROOTCERT PGSSLCERT PGSSLKEY \
    PGSSLCRL PGSSLNEGOTIATION PGOPTIONS PGAPPNAME PGCONNECT_TIMEOUT \
    PGTARGETSESSIONATTRS
  # shellcheck disable=SC1090
  source "$pg_env_file"
  source_db="${PGDATABASE:-}"
  unset DSN DATABASE_URL

  run_pg_cmd() {
    local desc="$1"
    shift
    : > "$err_file"
    if ! "$@" 2>"$err_file"; then
      local safe_err
      safe_err="$(drill_redact < "$err_file")"
      drill_log "error" "backup_restore" "postgres.cmd_failed" "${desc} failed: ${safe_err}"
      printf 'error: %s failed: %s\n' "$desc" "$safe_err" >&2
      return 1
    fi
  }

  # Snapshot source schema version and audit row count prior to dump.
  src_schema_ver="$(psql -v ON_ERROR_STOP=1 -At \
    -c "SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = true;" 2>"$err_file")" || {
      safe_err="$(drill_redact < "$err_file")"
      printf 'error: failed reading source goose_db_version: %s\n' "$safe_err" >&2
      exit 1
    }
  src_audit_count="$(psql -v ON_ERROR_STOP=1 -At \
    -c "SELECT COUNT(*) FROM audit_events;" 2>"$err_file")" || {
      safe_err="$(drill_redact < "$err_file")"
      printf 'error: failed reading source audit_events count: %s\n' "$safe_err" >&2
      exit 1
    }

  dump_file="$work_dir/hugo-backup.dump"
  run_pg_cmd "pg_dump" pg_dump --format=custom --no-owner --no-acl --file="$dump_file"

  # Portable SHA-256 digest (Linux + macOS via python3 hashlib).
  dump_sha="$(python3 -c '
import hashlib, sys
h = hashlib.sha256()
with open(sys.argv[1], "rb") as fh:
    for chunk in iter(lambda: fh.read(65536), b""):
        h.update(chunk)
print(h.hexdigest())
' "$dump_file")"
  run_pg_cmd "pg_restore --list" pg_restore --list "$dump_file" >/dev/null

  # Isolated restore into a brand-new temporary database (requires CREATEDB; dropped in EXIT trap).
  scratch_suffix="$(python3 -c 'import secrets, time; print(f"{int(time.time())}_{secrets.token_hex(4)}")')"
  scratch_db="hugo_drill_restore_${scratch_suffix}"
  if [ "$scratch_db" = "$source_db" ]; then
    echo "error: refusing to restore into source database" >&2
    exit 2
  fi
  if ! psql --dbname=postgres -v ON_ERROR_STOP=1 \
    -c "CREATE DATABASE \"${scratch_db}\";" >/dev/null 2>"$err_file"; then
    safe_err="$(drill_redact < "$err_file")"
    printf 'error: failed creating isolated scratch database (role requires CREATEDB privilege): %s\n' "$safe_err" >&2
    scratch_db=""
    exit 1
  fi

  run_pg_cmd "pg_restore into scratch database" pg_restore \
    --no-owner --no-acl --exit-on-error --dbname="$scratch_db" "$dump_file"

  # Verify restored goose_db_version matches source DB.
  restored_schema_ver="$(psql --dbname="$scratch_db" -v ON_ERROR_STOP=1 -At \
    -c "SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = true;" 2>"$err_file")" || {
      safe_err="$(drill_redact < "$err_file")"
      printf 'error: goose_db_version verification failed on restored DB: %s\n' "$safe_err" >&2
      exit 1
    }
  if [ -z "$restored_schema_ver" ] || [ "$restored_schema_ver" != "$src_schema_ver" ] || [ "$restored_schema_ver" -le 0 ]; then
    printf 'error: restored goose_db_version (%s) does not match source (%s)\n' \
      "${restored_schema_ver:-empty}" "${src_schema_ver:-empty}" >&2
    exit 1
  fi

  # Verify per-account audit_events row count parity and hash_prev -> hash linkage ordered by ULID id.
  audit_out="$work_dir/audit_chain.tsv"
  run_pg_cmd "query audit_events on restored database" psql --dbname="$scratch_db" -v ON_ERROR_STOP=1 -At -F $'\t' \
    -c "SELECT account_id, id, hash_prev, hash FROM audit_events ORDER BY account_id ASC, id ASC;" > "$audit_out"

  audit_rows_verified="$(python3 - "$audit_out" "$src_audit_count" <<'PY'
import sys

GENESIS = "0" * 64
audit_path, src_count = sys.argv[1], int(sys.argv[2])
by_acct: dict[str, list[tuple[str, str, str]]] = {}
total = 0
with open(audit_path, encoding="utf-8") as fh:
    for line in fh:
        line = line.rstrip("\r\n")
        if not line:
            continue
        parts = line.split("\t")
        if len(parts) != 4:
            raise SystemExit(f"malformed audit_events row: {parts!r}")
        acct, rid, hash_prev, hval = parts
        by_acct.setdefault(acct, []).append((rid, hash_prev, hval))
        total += 1

if total < src_count:
    raise SystemExit(f"restored audit_events row count ({total}) is less than pre-dump source count ({src_count})")

for acct, rows in by_acct.items():
    expected_prev = GENESIS
    for rid, hash_prev, hval in rows:
        if hash_prev != expected_prev:
            raise SystemExit(
                f"audit_events hash_prev chain broken for account {acct} at id {rid}: "
                f"got {hash_prev!r}, expected {expected_prev!r}"
            )
        if not hval:
            raise SystemExit(f"audit_events empty hash for account {acct} at id {rid}")
        expected_prev = hval

print(total)
PY
)"

  drill_log "info" "backup_restore" "drill.pass" \
    "postgres backup and isolated restore verified sha256=${dump_sha} schema_version=${restored_schema_ver} audit_rows=${audit_rows_verified}"

  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$ENV_NAME" "$DRILL_VERSION" "$dump_sha" "$restored_schema_ver" "$audit_rows_verified" "$scratch_db" <<'PY'
import json, sys
env, ver, sha, schema_v, audit_n, scratch = sys.argv[1:7]
print(json.dumps({
    "drill": "backup_restore",
    "mode": "postgres",
    "env": env,
    "dry_run": False,
    "version": ver,
    "ok": True,
    "backup_sha256": sha,
    "schema_version": int(schema_v),
    "audit_rows_verified": int(audit_n),
    "restored_scratch_db": scratch,
}, indent=2))
PY
  else
    printf 'backup_restore drill (postgres): PASS env=%s schema_version=%s audit_rows=%s backup_sha256=%s\n' \
      "$ENV_NAME" "$restored_schema_ver" "$audit_rows_verified" "$dump_sha"
  fi
  exit 0
fi

# Hermetic WAL-mode SQLite synthetic model drill: online backup -> destructive loss -> atomic restore -> integrity check.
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

def chain_hash(hash_prev: str, row_id: str, account_id: str, action: str, decision: str) -> str:
    payload = f"{hash_prev}|{row_id}|{account_id}|{action}|{decision}".encode("utf-8")
    return hashlib.sha256(payload).hexdigest()

# Step 1: Initialize WAL SQLite DB with synthetic model schema using canonical hash_prev column.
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
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  action TEXT NOT NULL,
  decision TEXT NOT NULL,
  hash_prev TEXT NOT NULL,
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
        "INSERT INTO audit_events(id, account_id, action, decision, hash_prev, hash) VALUES (?, ?, ?, ?, ?, ?);",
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

# Step 5: Verify restored schema version, bots, and continuous per-account SHA-256 hash_prev chain.
rconn = sqlite3.connect(live_db)
schema_ver = rconn.execute("SELECT MAX(version_id) FROM goose_db_version WHERE is_applied = 1").fetchone()[0]
bots = [row[0] for row in rconn.execute("SELECT name FROM bots ORDER BY name").fetchall()]
audit_rows = rconn.execute(
    "SELECT id, account_id, action, decision, hash_prev, hash FROM audit_events ORDER BY account_id ASC, id ASC"
).fetchall()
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
    "chain_verification": "synthetic_model",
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

drill_log "info" "backup_restore" "drill.pass" "sqlite backup-restore synthetic model verified schema, bots, and hash_prev chain"

if [ "$JSON_OUT" = "1" ]; then
  printf '%s\n' "$result_json"
else
  printf 'backup_restore drill (sqlite): PASS env=%s version=%s\n' "$ENV_NAME" "$DRILL_VERSION"
fi
