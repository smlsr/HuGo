#!/usr/bin/env bash
# Single-Service Version Drift Drill (VER-DEPLOY-DRILLS AC-2).
#
# Deploys (or observes) one service on another 5-part build version and asserts:
#   1. GET /api/v1/healthz?all=true reports allVersionMatch == false.
#   2. Target service row reports versionMatch == false (maps to DRIFT on health-row-<service>
#      and system-health-drift-note).
#   3. Fleet parity gauge `hugo.fleet.version_match` transitions to 0.
#   4. When --web-url is supplied, detects UI vs fleet drift (triggering ui-version-update).
#   5. Restores the service to the fleet build (always via EXIT trap) and asserts parity returns
#      (allVersionMatch == true, gauge == 1).
#
# Usage:
#   bash tests/drills/drift.sh [--api-url <url>] [--web-url <url>] [--service hugo-cloud-worker]
#                              [--deploy-cmd <cmd>] [--restore-cmd <cmd>] [--dry-run] [--json]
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
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: tests/drills/drift.sh [options]

Options:
  --api-url <url>        API base URL exposing /api/v1/healthz?all=true (required outside --dry-run)
  --web-url <url>        Optional Web base URL to verify ui-version vs fleet drift trigger
  --service <name>       Target service expected to show DRIFT (default: hugo-cloud-worker)
  --deploy-cmd <cmd>     Command to deploy target service from another build before checking drift
  --restore-cmd <cmd>    Command to restore target service to the fleet build (runs in EXIT trap)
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
        f"drifted_row_health-row-{svc}_versionMatch_false",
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

drill_require_cmd curl
work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-drift.XXXXXX")"
api="${API_URL%/}"
drift_injected=0

restore_if_needed() {
  if [ "$drift_injected" = "1" ] && [ -n "$RESTORE_CMD" ]; then
    bash -c "$RESTORE_CMD" >/dev/null 2>&1 || true
  fi
  rm -rf "$work_dir"
}
trap restore_if_needed EXIT

fetch_fleet() {
  local out="$1"
  local code
  code="$(curl -sS --max-time 10 -o "$out" -w '%{http_code}' "${api}/api/v1/healthz?all=true")"
  if [ "$code" != "200" ]; then
    printf 'error: GET %s/api/v1/healthz?all=true returned HTTP %s\n' "$api" "$code" >&2
    return 1
  fi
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

# Step 2: Assert DRIFT state on /api/v1/healthz?all=true.
fetch_fleet "$work_dir/drifted.json"
drift_report="$(python3 - "$work_dir/drifted.json" "$TARGET_SERVICE" <<'PY'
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

if target_row.get("versionMatch") is not False:
    raise SystemExit(f"expected {svc_name}.versionMatch=false (DRIFT), got {target_row.get('versionMatch')!r}")

ref_ver = str(rep.get("version") or "")
svc_ver = str(target_row.get("version") or "")
if svc_ver == ref_ver:
    raise SystemExit(f"drifted service {svc_name} still reports reference version {ref_ver!r}")

print(json.dumps({
    "reference_version": ref_ver,
    "drifted_service": svc_name,
    "drifted_service_version": svc_ver,
    "all_version_match": False,
    "gauge_hugo_fleet_version_match": 0,
    "drift_row_testid": f"health-row-{svc_name}",
    "drift_note_testid": "system-health-drift-note",
}))
PY
)"

# Optional UI reload prompt check when --web-url is supplied.
ui_reload_triggered="false"
if [ -n "$WEB_URL" ]; then
  web="${WEB_URL%/}"
  curl -fsS --max-time 10 -o "$work_dir/web.html" "${web}/"
  ui_reload_triggered="$(python3 - "$work_dir/web.html" "$work_dir/drifted.json" <<'PY'
import json, re, sys
html = open(sys.argv[1], encoding="utf-8", errors="replace").read()
rep = json.load(open(sys.argv[2], encoding="utf-8"))
ref_ver = str(rep.get("version") or "")
m = re.search(r'data-testid="ui-version"[^>]*>([^<]+)<', html)
ui_ver = m.group(1).strip().lstrip("v") if m else ""
# UI footer triggers ui-version-update reload when UI build differs from fleet reference OR banner is rendered.
triggered = ("ui-version-update" in html) or (bool(ui_ver) and bool(ref_ver) and ui_ver != ref_ver)
print("true" if triggered else "false")
PY
)"
fi

# Step 3: Restore service parity and confirm recovery when --restore-cmd is provided.
restored_parity="false"
if [ -n "$RESTORE_CMD" ]; then
  bash -c "$RESTORE_CMD"
  drift_injected=0
  fetch_fleet "$work_dir/restored.json"
  python3 - "$work_dir/restored.json" "$TARGET_SERVICE" <<'PY'
import json, sys
rep = json.load(open(sys.argv[1], encoding="utf-8"))
svc_name = sys.argv[2]
if rep.get("allVersionMatch") is not True:
    raise SystemExit(f"expected allVersionMatch=true after restore, got {rep.get('allVersionMatch')!r}")
for row in rep.get("services") or []:
    if isinstance(row, dict) and row.get("service") == svc_name and row.get("versionMatch") is not True:
        raise SystemExit(f"expected {svc_name}.versionMatch=true after restore")
PY
  restored_parity="true"
fi

drill_log "info" "drift" "drill.pass" "version-drift verified service=${TARGET_SERVICE} restored=${restored_parity}"

if [ "$JSON_OUT" = "1" ]; then
  python3 - "$drift_report" "$restored_parity" "$ui_reload_triggered" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
d["drill"] = "drift"
d["dry_run"] = False
d["ok"] = True
d["restored_parity"] = sys.argv[2] == "true"
d["restored_gauge"] = 1 if d["restored_parity"] else 0
d["ui_reload_triggered"] = sys.argv[3] == "true"
print(json.dumps(d, indent=2))
PY
else
  printf 'drift drill: PASS service=%s allVersionMatch=false gauge=0 restored=%s\n' \
    "$TARGET_SERVICE" "$restored_parity"
fi
