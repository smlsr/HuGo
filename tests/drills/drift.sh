#!/usr/bin/env bash
# Single-Service Version Drift Drill (VER-DEPLOY-DRILLS AC-2).
#
# Deploys (or observes) one non-API service on another 5-part build version and asserts:
#   1. GET /api/v1/healthz?all=true reports allVersionMatch == false (polled up to
#      --poll-timeout across fleet.Prober's 5s per-replica cache TTL and rollout time).
#   2. Target service row is UP (`status` in ok/up/ready, valid build version — not
#      down/unreachable) AND reports `versionMatch == false` (DRIFT on health-row-<service>
#      and system-health-drift-note).
#   3. When --web-url is supplied, checks rendered HTML for a concrete version drift or
#      `ui-version-update` marker (marking unexpanded `%VITE_HUGO_VERSION%` templates honestly
#      as not verified from static HTML).
#   4. Restores the service to the fleet build (mandatory when --deploy-cmd is set; guaranteed
#      via EXIT trap with loud error propagation) and polls until parity returns
#      (`allVersionMatch == true` and target row `status` up + `versionMatch == true`).
#
# Usage:
#   bash tests/drills/drift.sh [--api-url <url>] [--web-url <url>] [--service hugo-cloud-worker]
#                              [--deploy-cmd <cmd>] [--restore-cmd <cmd>]
#                              [--poll-timeout 120] [--poll-interval 2] [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$REPO_ROOT/scripts/drills/common.sh"

API_URL="${API_URL:-}"
WEB_URL="${WEB_URL:-}"
TARGET_SERVICE="hugo-cloud-worker"
DEPLOY_CMD=""
RESTORE_CMD=""
POLL_TIMEOUT="${DRILL_POLL_TIMEOUT:-120}"
POLL_INTERVAL="${DRILL_POLL_INTERVAL:-2}"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: tests/drills/drift.sh [options]

Options:
  --api-url <url>        API base URL exposing /api/v1/healthz?all=true (required outside --dry-run)
  --web-url <url>        Optional Web base URL to check rendered ui-version vs fleet reference
  --service <name>       Target non-API service expected to show DRIFT (default: hugo-cloud-worker)
  --deploy-cmd <cmd>     Command to deploy target service from another build (requires --restore-cmd)
  --restore-cmd <cmd>    Command to restore target service to the fleet build (runs in EXIT trap)
  --poll-timeout <sec>   Seconds to poll /api/v1/healthz?all=true across cache TTL & rollout (default: 120)
  --timeout <sec>        Alias for --poll-timeout
  --poll-interval <sec>  Seconds between parity polls (default: 2)
  --dry-run              Validate fleet parity contracts and emit drift drill plan
  --json                 Emit machine-readable JSON result on stdout
  -h, --help             Show this help text
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --api-url)
      [ $# -ge 2 ] || { echo "error: --api-url requires a value" >&2; exit 2; }
      API_URL="$2"
      shift 2
      ;;
    --api-url=*)
      API_URL="${1#--api-url=}"
      shift
      ;;
    --web-url)
      [ $# -ge 2 ] || { echo "error: --web-url requires a value" >&2; exit 2; }
      WEB_URL="$2"
      shift 2
      ;;
    --web-url=*)
      WEB_URL="${1#--web-url=}"
      shift
      ;;
    --service)
      [ $# -ge 2 ] || { echo "error: --service requires a value" >&2; exit 2; }
      TARGET_SERVICE="$2"
      shift 2
      ;;
    --service=*)
      TARGET_SERVICE="${1#--service=}"
      shift
      ;;
    --deploy-cmd)
      [ $# -ge 2 ] || { echo "error: --deploy-cmd requires a value" >&2; exit 2; }
      DEPLOY_CMD="$2"
      shift 2
      ;;
    --deploy-cmd=*)
      DEPLOY_CMD="${1#--deploy-cmd=}"
      shift
      ;;
    --restore-cmd)
      [ $# -ge 2 ] || { echo "error: --restore-cmd requires a value" >&2; exit 2; }
      RESTORE_CMD="$2"
      shift 2
      ;;
    --restore-cmd=*)
      RESTORE_CMD="${1#--restore-cmd=}"
      shift
      ;;
    --poll-timeout|--timeout)
      [ $# -ge 2 ] || { echo "error: $1 requires a value" >&2; exit 2; }
      POLL_TIMEOUT="$2"
      shift 2
      ;;
    --poll-timeout=*|--timeout=*)
      POLL_TIMEOUT="${1#*=}"
      shift
      ;;
    --poll-interval)
      [ $# -ge 2 ] || { echo "error: --poll-interval requires a value" >&2; exit 2; }
      POLL_INTERVAL="$2"
      shift 2
      ;;
    --poll-interval=*)
      POLL_INTERVAL="${1#--poll-interval=}"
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

if [ "$TARGET_SERVICE" = "hugo-cloud-api" ]; then
  echo "error: --service hugo-cloud-api is invalid for drift drill (API self row defines the reference version); pick a downstream service such as hugo-cloud-worker" >&2
  exit 2
fi

if [[ ! "$POLL_TIMEOUT" =~ ^[0-9]+([.][0-9]+)?$ ]] || [[ ! "$POLL_INTERVAL" =~ ^[0-9]+([.][0-9]+)?$ ]]; then
  printf 'error: --poll-timeout (%q) and --poll-interval (%q) must be non-negative numbers\n' \
    "$POLL_TIMEOUT" "$POLL_INTERVAL" >&2
  exit 2
fi

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "drift" "drill.start" "starting version-drift drill service=${TARGET_SERVICE} dry_run=${DRY_RUN}"

if [ "$DRY_RUN" = "1" ]; then
  # Verify fleet package and observability gauge name exist in repo.
  python3 - "$REPO_ROOT" "$TARGET_SERVICE" <<'PY'
import sys
from pathlib import Path
root, svc = Path(sys.argv[1]), sys.argv[2]
reg = (root / "internal/cloud/fleet/registry.go").read_text(encoding="utf-8")
if svc not in reg:
    raise SystemExit(f"service {svc!r} not registered in internal/cloud/fleet/registry.go")
obs = (root / "docs/spec/OBSERVABILITY.md").read_text(encoding="utf-8")
if "hugo.fleet.version_match" not in obs:
    raise SystemExit("hugo.fleet.version_match gauge missing from docs/spec/OBSERVABILITY.md")
PY
  drill_log "info" "drift" "drill.dry_run" "version-drift dry-run verified fleet registry and gauge contract"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$TARGET_SERVICE" "$DRILL_VERSION" <<'PY'
import json, sys
svc, ver = sys.argv[1:3]
print(json.dumps({
    "drill": "drift",
    "service": svc,
    "version": ver,
    "dry_run": True,
    "ok": True,
    "assertions": [
        "baseline_allVersionMatch_true",
        f"drifted_row_health-row-{svc}_status_up_and_versionMatch_false",
        "system-health-drift-note_triggered",
        "hugo.fleet.version_match_gauge_0",
        "ui-version-update_prompt_when_web_drifted",
        "restored_allVersionMatch_true_gauge_1",
    ],
}, indent=2))
PY
  else
    printf 'drift drill (dry-run): PASS service=%s row=health-row-%s gauge=hugo.fleet.version_match\n' \
      "$TARGET_SERVICE" "$TARGET_SERVICE"
  fi
  exit 0
fi

if [ -z "$API_URL" ]; then
  echo "error: live drift drill requires --api-url <url> (or pass --dry-run)" >&2
  exit 2
fi

if [ -n "$DEPLOY_CMD" ] && [ -z "$RESTORE_CMD" ]; then
  echo "error: --deploy-cmd requires --restore-cmd so drift cannot be left active on the environment" >&2
  exit 2
fi

drill_require_cmd curl
work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-drift.XXXXXX")"
api="${API_URL%/}"
drift_injected=0

run_restore_cmd() {
  local err_log="$work_dir/restore.err"
  if bash -c "$RESTORE_CMD" >"$err_log" 2>&1; then
    drift_injected=0
    return 0
  fi
  local safe_err
  safe_err="$(drill_redact < "$err_log")"
  drill_log "error" "drift" "restore.failed" "restore command failed for service=${TARGET_SERVICE}: ${safe_err}"
  printf 'error: restore command failed for service=%s: %s\n' "$TARGET_SERVICE" "$safe_err" >&2
  return 1
}

restore_if_needed() {
  local exit_rc=$?
  if [ "$drift_injected" = "1" ] && [ -n "$RESTORE_CMD" ]; then
    if ! run_restore_cmd; then
      [ "$exit_rc" -eq 0 ] && exit_rc=1
    fi
  fi
  rm -rf "$work_dir"
  exit "$exit_rc"
}
trap restore_if_needed EXIT

fetch_fleet() {
  local out="$1"
  local code
  code="$(curl -sS --max-time 10 -o "$out" -w '%{http_code}' "${api}/api/v1/healthz?all=true" 2>/dev/null || echo "000")"
  if [ "$code" != "200" ]; then
    printf 'error: GET %s/api/v1/healthz?all=true returned HTTP %s\n' "$api" "$code" >&2
    return 1
  fi
}

check_drifted() {
  python3 - "$1" "$TARGET_SERVICE" <<'PY'
import json, sys
rep = json.load(open(sys.argv[1], encoding="utf-8"))
svc_name = sys.argv[2]

if rep.get("allVersionMatch") is not False:
    raise SystemExit(f"expected allVersionMatch=false during drift, got {rep.get('allVersionMatch')!r}")

services = rep.get("services") or []
target_row = None
for row in services:
    if isinstance(row, dict) and row.get("service") == svc_name:
        target_row = row
        break

if target_row is None:
    raise SystemExit(f"service {svc_name!r} not found in fleet health report")

# Match internal/cloud/fleet.IsUpStatus: a down/crash-looping service MUST NOT pass as version drift!
row_status = str(target_row.get("status") or "").strip().lower()
if row_status not in ("ok", "up", "ready"):
    raise SystemExit(
        f"service {svc_name!r} is not healthy (status={row_status!r}); refusing to treat an outage as version drift"
    )

if target_row.get("versionMatch") is not False:
    raise SystemExit(f"expected {svc_name}.versionMatch=false (DRIFT), got {target_row.get('versionMatch')!r}")

ref_ver = str(rep.get("version") or "").strip()
svc_ver = str(target_row.get("version") or "").strip()
if svc_ver in ("", "unreachable", "—", "dev"):
    raise SystemExit(f"drifted service {svc_name!r} reported invalid/unreachable version {svc_ver!r}")
if svc_ver == ref_ver:
    raise SystemExit(f"drifted service {svc_name} still reports reference version {ref_ver!r}")

print(json.dumps({
    "reference_version": ref_ver,
    "drifted_service": svc_name,
    "drifted_service_status": row_status,
    "drifted_service_version": svc_ver,
    "all_version_match": False,
    "expected_gauge_during_drift": 0,
    "drift_row_testid": f"health-row-{svc_name}",
    "drift_note_testid": "system-health-drift-note",
}))
PY
}

check_restored() {
  python3 - "$1" "$TARGET_SERVICE" <<'PY'
import json, sys
rep = json.load(open(sys.argv[1], encoding="utf-8"))
svc_name = sys.argv[2]
if rep.get("allVersionMatch") is not True:
    raise SystemExit(f"expected allVersionMatch=true after restore, got {rep.get('allVersionMatch')!r}")
found = False
for row in rep.get("services") or []:
    if isinstance(row, dict) and row.get("service") == svc_name:
        found = True
        row_status = str(row.get("status") or "").strip().lower()
        if row_status not in ("ok", "up", "ready"):
            raise SystemExit(f"expected {svc_name} healthy after restore, got status={row_status!r}")
        if row.get("versionMatch") is not True:
            raise SystemExit(f"expected {svc_name}.versionMatch=true after restore")
if not found:
    raise SystemExit(f"service {svc_name!r} not found in fleet health report after restore")
PY
}

# Step 1: If a deploy command is given, verify clean baseline parity first and then inject drift.
if [ -n "$DEPLOY_CMD" ]; then
  fetch_fleet "$work_dir/baseline.json"
  python3 - "$work_dir/baseline.json" <<'PY'
import json, sys
rep = json.load(open(sys.argv[1], encoding="utf-8"))
if rep.get("allVersionMatch") is not True:
    raise SystemExit(f"expected clean baseline allVersionMatch=true, got {rep.get('allVersionMatch')!r}")
PY
  drift_injected=1
  bash -c "$DEPLOY_CMD"
fi

# Step 2: Poll /api/v1/healthz?all=true until healthy DRIFT is observed (handles 5s cache TTL + rollout).
drift_report=""
last_err=""
deadline="$(python3 -c 'import sys, time; print(time.monotonic() + float(sys.argv[1]))' "$POLL_TIMEOUT")"
while :; do
  if fetch_fleet "$work_dir/drifted.json" 2>"$work_dir/poll.err"; then
    if drift_report="$(check_drifted "$work_dir/drifted.json" 2>"$work_dir/poll.err")"; then
      break
    fi
  fi
  last_err="$(cat "$work_dir/poll.err" 2>/dev/null || true)"
  if python3 -c 'import sys, time; sys.exit(0 if time.monotonic() >= float(sys.argv[1]) else 1)' "$deadline"; then
    printf 'error: timed out after %ss waiting for healthy DRIFT on %s: %s\n' \
      "$POLL_TIMEOUT" "$TARGET_SERVICE" "$last_err" >&2
    exit 1
  fi
  sleep "$POLL_INTERVAL"
done

# Optional UI reload prompt check when --web-url is supplied.
ui_reload_status="not_checked"
ui_reload_triggered="false"
if [ -n "$WEB_URL" ]; then
  web="${WEB_URL%/}"
  web_code="$(curl -sS --max-time 10 -o "$work_dir/web.html" -w '%{http_code}' "${web}/" 2>/dev/null || echo "000")"
  if [ "$web_code" != "200" ]; then
    printf 'error: GET %s/ returned HTTP %s\n' "$web" "$web_code" >&2
    exit 1
  fi
  ui_out="$(python3 - "$work_dir/web.html" "$work_dir/drifted.json" <<'PY'
import json, re, sys
html = open(sys.argv[1], encoding="utf-8", errors="replace").read()
rep = json.load(open(sys.argv[2], encoding="utf-8"))
ref_ver = str(rep.get("version") or "").strip()
if "%VITE_HUGO_VERSION%" in html:
    print("not_verified_static_template false")
    sys.exit(0)
m = re.search(r'data-testid="ui-version"[^>]*>([^<]+)<', html)
ui_ver = m.group(1).strip().lstrip("v") if m else ""
if "ui-version-update" in html or (bool(ui_ver) and bool(ref_ver) and ui_ver != ref_ver):
    print("verified_drift true")
else:
    print("no_drift_observed false")
PY
)"
  ui_reload_status="${ui_out%% *}"
  ui_reload_triggered="${ui_out##* }"
fi

# Step 3: Restore service parity and poll until recovery when --restore-cmd is provided.
restored_parity="false"
if [ -n "$RESTORE_CMD" ]; then
  run_restore_cmd
  deadline="$(python3 -c 'import sys, time; print(time.monotonic() + float(sys.argv[1]))' "$POLL_TIMEOUT")"
  while :; do
    if fetch_fleet "$work_dir/restored.json" 2>"$work_dir/poll.err"; then
      if check_restored "$work_dir/restored.json" 2>"$work_dir/poll.err"; then
        break
      fi
    fi
    last_err="$(cat "$work_dir/poll.err" 2>/dev/null || true)"
    if python3 -c 'import sys, time; sys.exit(0 if time.monotonic() >= float(sys.argv[1]) else 1)' "$deadline"; then
      printf 'error: timed out after %ss waiting for parity recovery on %s: %s\n' \
        "$POLL_TIMEOUT" "$TARGET_SERVICE" "$last_err" >&2
      exit 1
    fi
    sleep "$POLL_INTERVAL"
  done
  restored_parity="true"
fi

drill_log "info" "drift" "drill.pass" "version-drift verified service=${TARGET_SERVICE} restored=${restored_parity}"

if [ "$JSON_OUT" = "1" ]; then
  python3 - "$drift_report" "$restored_parity" "$ui_reload_triggered" "$ui_reload_status" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
d["drill"] = "drift"
d["dry_run"] = False
d["ok"] = True
d["restored_parity"] = sys.argv[2] == "true"
d["expected_gauge_after_restore"] = 1 if d["restored_parity"] else 0
d["ui_reload_triggered"] = sys.argv[3] == "true"
d["ui_reload_status"] = sys.argv[4]
print(json.dumps(d, indent=2))
PY
else
  printf 'drift drill: PASS service=%s allVersionMatch=false restored=%s ui_reload=%s\n' \
    "$TARGET_SERVICE" "$restored_parity" "$ui_reload_status"
fi
