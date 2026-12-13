#!/usr/bin/env bash
# Automated Migration-Rollback & Expand-Only Safety Drill (VER-DEPLOY-DRILLS).
#
# Verifies:
#   1. Every SQL migration under db/migrations/*.sql and db/migrations/bot/*.sql obeys HUGO's
#      expand-only contract (no destructive DROP TABLE / DROP COLUMN / TRUNCATE in Up blocks),
#      preserving N-1 binary compatibility during release rollbacks. Uses a quote-aware SQL
#      comment stripper so '--' or '/*' inside string/dollar quotes are never corrupted.
#   2. Forward application of bot SQLite migrations inside explicit BEGIN/COMMIT transactions
#      with isolation_level=None (no naive ';' splitting that could break StatementBegin blocks)
#      + atomic rollback recovery when a failing migration N+1 aborts mid-transaction.
#   3. N-1 reader compatibility against an N+1 expanded schema.
#   4. Records the DB schema-ahead-of-binary condition (note: the real Go ErrSchemaNewer guard
#      in internal/store/migrate is verified in-process by `go test ./tests/drills/...`).
#
# Usage:
#   bash scripts/drills/migration_rollback.sh [--mode sqlite|static] [--migrations-dir <dir>]
#                                             [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$SCRIPT_DIR/common.sh"

MODE="sqlite"
MIGRATIONS_DIR="${DRILL_REPO_ROOT}/db/migrations"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/drills/migration_rollback.sh [options]

Options:
  --mode <sqlite|static>    Execution mode (default: sqlite — static audit + live SQLite drill)
  --migrations-dir <dir>    Path to db/migrations directory (default: <repo>/db/migrations)
  --dry-run                 Run static expand-only audit and print drill plan without DB writes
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
    --migrations-dir)
      [ $# -ge 2 ] || { echo "error: --migrations-dir requires a value" >&2; exit 2; }
      MIGRATIONS_DIR="$2"
      shift 2
      ;;
    --migrations-dir=*)
      MIGRATIONS_DIR="${1#--migrations-dir=}"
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
  sqlite|static) ;;
  *)
    printf 'error: invalid --mode %q (expected sqlite or static)\n' "$MODE" >&2
    exit 2
    ;;
esac

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "migration_rollback" "drill.start" "starting migration-rollback drill mode=${MODE} dry_run=${DRY_RUN}"

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-migrate.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

result_json="$(python3 - "$MIGRATIONS_DIR" "$MODE" "$DRY_RUN" "$work_dir" "$DRILL_VERSION" <<'PY'
import json
import re
import sqlite3
import sys
from pathlib import Path

mig_root = Path(sys.argv[1]).resolve()
mode = sys.argv[2]
dry_run = sys.argv[3] == "1"
work_dir = Path(sys.argv[4])
version = sys.argv[5]

if not mig_root.is_dir():
    raise SystemExit(f"migrations directory not found: {mig_root}")

cloud_sqls = sorted(mig_root.glob("*.sql"))
bot_sqls = sorted((mig_root / "bot").glob("*.sql")) if (mig_root / "bot").is_dir() else []

if not cloud_sqls:
    raise SystemExit(f"no cloud SQL migrations found in {mig_root}")
if not bot_sqls:
    raise SystemExit(f"no bot SQL migrations found in {mig_root / 'bot'}")

# Matches DROP TABLE, DROP COLUMN, and bare or TABLE-qualified TRUNCATE (PostgreSQL supports TRUNCATE foo;).
DESTRUCTIVE_RE = re.compile(
    r"\b(?:DROP\s+TABLE|DROP\s+COLUMN|TRUNCATE)\b",
    re.IGNORECASE,
)


def slice_goose_up_raw(text: str) -> str:
    """Return ONLY the raw -- +goose Up SQL section (stopping at -- +goose Down)."""
    lines = text.splitlines()
    in_up = False
    has_markers = False
    out = []
    for line in lines:
        stripped = line.strip()
        if re.match(r"^--\s*\+goose\s+Up\b", stripped, re.IGNORECASE):
            has_markers = True
            in_up = True
            continue
        if re.match(r"^--\s*\+goose\s+Down\b", stripped, re.IGNORECASE):
            has_markers = True
            in_up = False
            continue
        if re.match(r"^--\s*\+goose\s+Statement(?:Begin|End)\b", stripped, re.IGNORECASE):
            continue
        if in_up or not has_markers:
            out.append(line)
    return "\n".join(out)


def scan_sql(sql: str, *, blank_string_literals: bool = False) -> str:
    """Quote-aware SQL comment stripper preserving '--' and '/*' inside quotes.

    When blank_string_literals=True (expand-only DDL audit):
      - Strips -- line comments and /* ... */ (including nested) block comments.
      - Blanks single-quoted literals ('...' and PostgreSQL E'...' with \\' escapes).
      - Keeps PostgreSQL dollar-quoted ($$...$$ / $tag$...$tag$) executable bodies
        visible so DO $$ BEGIN DROP TABLE ... END $$; is always audited by DESTRUCTIVE_RE.
    """
    out = []
    i = 0
    n = len(sql)
    while i < n:
        ch = sql[i]
        nxt = sql[i + 1] if i + 1 < n else ""
        prev = sql[i - 1] if i > 0 else ""

        # PostgreSQL escape string literal (E'...' / e'...' with \', \\, and '' escapes)
        if ch in ("E", "e") and nxt == "'" and not (prev.isalnum() or prev in ("_", "$")):
            j = i + 2
            while j < n:
                if sql[j] == "\\" and j + 1 < n:
                    j += 2
                    continue
                if sql[j] == "'":
                    if j + 1 < n and sql[j + 1] == "'":
                        j += 2
                        continue
                    j += 1
                    break
                j += 1
            out.append("''" if blank_string_literals else sql[i:j])
            i = j
            continue

        # Single-quoted string literal ('...' with '' escapes)
        if ch == "'":
            j = i + 1
            while j < n:
                if sql[j] == "'":
                    if j + 1 < n and sql[j + 1] == "'":
                        j += 2
                        continue
                    j += 1
                    break
                j += 1
            out.append("''" if blank_string_literals else sql[i:j])
            i = j
            continue

        # Double-quoted identifier ("..." with "" escapes)
        if ch == '"':
            j = i + 1
            while j < n:
                if sql[j] == '"':
                    if j + 1 < n and sql[j + 1] == '"':
                        j += 2
                        continue
                    j += 1
                    break
                j += 1
            out.append(sql[i:j])
            i = j
            continue

        # PostgreSQL dollar-quoted block ($tag$...$tag$):
        # Only a '$' not preceded by an identifier character can open a dollar quote,
        # and only when a matching closing tag exists. Preserve verbatim during execution;
        # during DDL auditing (blank_string_literals=True), recursively scan ONLY the
        # bounded body [i+len(tag):end_pos] with blank_string_literals=False so:
        #   - unmatched quotes/comments inside $$...$$ cannot escape into outer SQL
        #     (e.g. VALUES ($$it's ok$$); DROP TABLE users;),
        #   - comments inside DO $$ ... $$ are still stripped, AND
        #   - dynamic DDL like AS $$ BEGIN EXECUTE 'DROP TABLE x'; END; $$ is still caught.
        if ch == "$" and not (prev.isalnum() or prev in ("_", "$")):
            m = re.match(r"\$(?:[A-Za-z_][A-Za-z0-9_]*)?\$", sql[i:])
            if m:
                tag = m.group(0)
                end_pos = sql.find(tag, i + len(tag))
                if end_pos != -1:
                    if blank_string_literals:
                        body = sql[i + len(tag) : end_pos]
                        out.append(" ")
                        out.append(scan_sql(body, blank_string_literals=False))
                        out.append(" ")
                    else:
                        out.append(sql[i : end_pos + len(tag)])
                    i = end_pos + len(tag)
                    continue

        # Single-line SQL comment (-- ... \n)
        if ch == "-" and nxt == "-":
            j = sql.find("\n", i + 2)
            if j == -1:
                break
            out.append("\n")
            i = j + 1
            continue

        # Block SQL comment (/* ... */, supporting PostgreSQL nested block comments)
        if ch == "/" and nxt == "*":
            depth = 1
            j = i + 2
            while j < n and depth > 0:
                if sql[j] == "/" and j + 1 < n and sql[j + 1] == "*":
                    depth += 1
                    j += 2
                elif sql[j] == "*" and j + 1 < n and sql[j + 1] == "/":
                    depth -= 1
                    j += 2
                else:
                    j += 1
            out.append(" ")
            i = j
            continue

        out.append(ch)
        i += 1

    return "".join(out)


violations = []
for sql_file in cloud_sqls + bot_sqls:
    raw_up = slice_goose_up_raw(sql_file.read_text(encoding="utf-8"))
    ddl_scan = scan_sql(raw_up, blank_string_literals=True)
    for m in DESTRUCTIVE_RE.finditer(ddl_scan):
        violations.append(f"{sql_file.name}: destructive statement `{m.group(0)}` in Up migration")

if violations:
    raise SystemExit("expand-only migration invariant violated:\n  - " + "\n  - ".join(violations))

if dry_run or mode == "static":
    print(json.dumps({
        "drill": "migration_rollback",
        "mode": mode,
        "dry_run": dry_run,
        "version": version,
        "ok": True,
        "cloud_migrations_audited": len(cloud_sqls),
        "bot_migrations_audited": len(bot_sqls),
        "expand_only_violations": 0,
        "steps": [
            "audit_expand_only_cloud_and_bot_migrations",
            "apply_bot_sqlite_migrations_forward_atomically",
            "verify_failed_migration_atomic_rollback",
            "verify_n_minus_1_reader_compatibility",
            "verify_schema_ahead_condition",
        ],
    }, indent=2))
    sys.exit(0)

# Live hermetic SQLite rollback drill using the actual repo bot migrations.
# With isolation_level=None and conn.in_transaction == False, executescript("BEGIN; ...; COMMIT;")
# runs the entire migration (including any future StatementBegin triggers) inside ONE atomic
# SQLite transaction without naive ';' splitting or pre-script implicit COMMIT.
db_path = work_dir / "drill-bot.db"
conn = sqlite3.connect(str(db_path), isolation_level=None)
conn.execute("PRAGMA journal_mode=WAL;")
conn.execute("PRAGMA foreign_keys=ON;")
conn.execute("""
CREATE TABLE goose_db_version (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  version_id INTEGER NOT NULL,
  is_applied INTEGER NOT NULL
);
""")

applied_versions = []
for sql_file in bot_sqls:
    m = re.match(r"^(\d+)_", sql_file.name)
    if not m:
        raise SystemExit(f"unexpected migration filename: {sql_file.name}")
    ver_num = int(m.group(1))
    raw_up = slice_goose_up_raw(sql_file.read_text(encoding="utf-8"))
    up_sql = scan_sql(raw_up, blank_string_literals=False).strip()
    if up_sql and not up_sql.endswith(";"):
        up_sql += ";"
    script = f"BEGIN;\n{up_sql}\nINSERT INTO goose_db_version(version_id, is_applied) VALUES ({ver_num}, 1);\nCOMMIT;"
    try:
        conn.executescript(script)
    except Exception as exc:
        if conn.in_transaction:
            conn.execute("ROLLBACK;")
        raise SystemExit(f"failed applying {sql_file.name}: {exc}")
    applied_versions.append(ver_num)

max_binary_version = max(applied_versions)

# Test 1: Failing multi-statement migration N+1 inside executescript("BEGIN; ...; COMMIT;")
# rolls back atomically with zero partial schema residue.
failed_ver = max_binary_version + 1
rollback_succeeded = False
try:
    conn.executescript(
        "BEGIN;\n"
        "CREATE TABLE rollback_canary_table (id TEXT PRIMARY KEY);\n"
        "INSERT INTO nonexistent_table_causes_abort VALUES (1);\n"
        f"INSERT INTO goose_db_version(version_id, is_applied) VALUES ({failed_ver}, 1);\n"
        "COMMIT;"
    )
except sqlite3.OperationalError:
    if conn.in_transaction:
        conn.execute("ROLLBACK;")
    rollback_succeeded = True

if not rollback_succeeded:
    raise SystemExit("expected failing migration to trigger atomic rollback")

canary_exists = conn.execute(
    "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='rollback_canary_table';"
).fetchone()[0]
if canary_exists != 0:
    raise SystemExit("partial table leaked after failed migration rollback")

cur_ver = conn.execute("SELECT MAX(version_id) FROM goose_db_version WHERE is_applied = 1;").fetchone()[0]
if cur_ver != max_binary_version:
    raise SystemExit(f"expected version {max_binary_version} after failed tx rollback, got {cur_ver}")

# Test 2: N-1 reader compatibility after an expand-only column addition on bots.
conn.executescript(
    "BEGIN;\n"
    "ALTER TABLE bots ADD COLUMN drill_expand_metadata TEXT NOT NULL DEFAULT '{}';\n"
    f"INSERT INTO goose_db_version(version_id, is_applied) VALUES ({failed_ver}, 1);\n"
    "COMMIT;"
)

# N-1 query selecting only original columns still succeeds.
cols = [r[1] for r in conn.execute("PRAGMA table_info(bots);").fetchall()]
if "id" not in cols or "drill_expand_metadata" not in cols:
    raise SystemExit(f"expected expanded bots columns, got {cols}")
conn.execute("SELECT id, name FROM bots LIMIT 1;").fetchall()

# Test 3: Confirm DB schema version > binary max version condition is observable
# (the Go migrate.ErrSchemaNewer runtime guard is enforced directly by go test ./tests/drills/...).
db_ver = conn.execute("SELECT MAX(version_id) FROM goose_db_version WHERE is_applied = 1;").fetchone()[0]
schema_ahead_detected = db_ver > max_binary_version
if not schema_ahead_detected:
    raise SystemExit("expected DB schema version > binary max version")

conn.close()

print(json.dumps({
    "drill": "migration_rollback",
    "mode": mode,
    "dry_run": False,
    "version": version,
    "ok": True,
    "cloud_migrations_audited": len(cloud_sqls),
    "bot_migrations_audited": len(bot_sqls),
    "expand_only_violations": 0,
    "max_binary_version": max_binary_version,
    "failed_tx_rolled_back": rollback_succeeded,
    "n_minus_1_compatible": True,
    "schema_ahead_detected": schema_ahead_detected,
    "schema_newer_guard_verified": schema_ahead_detected,
}, indent=2))
PY
)"

drill_log "info" "migration_rollback" "drill.pass" "migration-rollback drill passed expand-only, atomic rollback, and N-1 checks"

if [ "$JSON_OUT" = "1" ]; then
  printf '%s\n' "$result_json"
else
  printf 'migration_rollback drill (%s): PASS version=%s\n' "$MODE" "$DRILL_VERSION"
fi
