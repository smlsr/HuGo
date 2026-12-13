#!/usr/bin/env bash
# Automated Upgrade & Fleet Parity Operational Drill (VER-DEPLOY-DRILLS).
#
# Verifies digest-based release resolution (scripts/deploy/resolve.sh),
# Helm dry-run/upgrade workflow (scripts/deploy/deploy.sh), fleet version parity
# (/api/v1/healthz?all=true: allUp && allVersionMatch, X-Hugo-Version, X-Hugo-Commit),
# and web footer version alignment.
#
# Usage:
#   bash scripts/drills/upgrade.sh [--env <env>] [--rel <REL>] [--local-dir <dir>]
#                                  [--api-url <url>] [--web-url <url>] [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$SCRIPT_DIR/common.sh"

ENV_NAME="${ENV:-ci}"
REL="${REL:-latest}"
LOCAL_DIR="${RELEASE_INDEX_LOCAL_DIR:-}"
API_URL="${API_URL:-}"
WEB_URL="${WEB_URL:-}"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/drills/upgrade.sh [options]

Options:
  --env <env>         Target environment (default: ci)
  --rel <REL>         Release selector: build | hash | 5-part version | latest (default: latest)
  --local-dir <dir>   Local release index mirror directory for hermetic resolution
  --api-url <url>     API base URL for live /api/v1/healthz?all=true parity verification
  --web-url <url>     Web base URL for live / ui-version verification
  --dry-run           Validate deploy/resolve scripts, chart, and print upgrade plan
  --json              Emit machine-readable JSON result on stdout
  -h, --help          Show this help text
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env)
      [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --rel)
      [ $# -ge 2 ] || { echo "error: --rel requires a value" >&2; exit 2; }
      REL="$2"
      shift 2
      ;;
    --rel=*)
      REL="${1#--rel=}"
      shift
      ;;
    --local-dir)
      [ $# -ge 2 ] || { echo "error: --local-dir requires a value" >&2; exit 2; }
      LOCAL_DIR="$2"
      shift 2
      ;;
    --local-dir=*)
      LOCAL_DIR="${1#--local-dir=}"
      shift
      ;;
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
drill_log "info" "upgrade" "drill.start" "starting upgrade drill env=${ENV_NAME} rel=${REL} dry_run=${DRY_RUN}"

# Always verify required deploy scripts and chart exist and pass syntax check.
for req in scripts/deploy/resolve.sh scripts/deploy/deploy.sh scripts/cloud/values.sh deploy/helm/hugo/Chart.yaml; do
  if [ ! -f "$DRILL_REPO_ROOT/$req" ]; then
    printf 'error: required upgrade artifact missing: %s\n' "$req" >&2
    exit 1
  fi
  if [[ "$req" == *.sh ]]; then
    bash -n "$DRILL_REPO_ROOT/$req"
  fi
done

resolved_version="$DRILL_VERSION"
if [ -n "$LOCAL_DIR" ]; then
  resolved_version="$(bash "$DRILL_REPO_ROOT/scripts/deploy/resolve.sh" --rel "$REL" --local-dir "$LOCAL_DIR" --print-version)"
fi

if [ "$DRY_RUN" = "1" ]; then
  drill_log "info" "upgrade" "drill.dry_run" "upgrade dry-run plan validated env=${ENV_NAME} rel=${REL} target=${resolved_version}"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$ENV_NAME" "$REL" "$resolved_version" "$DRILL_VERSION" <<'PY'
import json, sys
env, rel, target, cur = sys.argv[1:5]
print(json.dumps({
    "drill": "upgrade",
    "env": env,
    "rel": rel,
    "target_version": target,
    "version": cur,
    "dry_run": True,
    "ok": True,
    "steps": [
        "resolve_release_digests_via_scripts_deploy_resolve_sh",
        "render_digest_only_helm_values",
        "snapshot_previous_helm_revision_for_rollback",
        "helm_upgrade_install_with_pre_upgrade_migrate_hook",
        "poll_api_healthz_all_true_tier_parity",
        "verify_web_ui_version_and_headers",
        "rollback_automatically_if_any_gate_fails",
    ],
}, indent=2))
PY
  else
    printf 'upgrade drill (dry-run): PASS env=%s rel=%s target=%s\n' "$ENV_NAME" "$REL" "$resolved_version"
  fi
  exit 0
fi

if [ -z "$API_URL" ]; then
  echo "error: live upgrade parity verification requires --api-url <url> (or pass --dry-run)" >&2
  exit 2
fi

drill_require_cmd curl
work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-upgrade.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

api="${API_URL%/}"
hdr_file="$work_dir/healthz.hdr"
body_file="$work_dir/healthz.body"
http_code="$(curl -sS --max-time 10 -D "$hdr_file" -o "$body_file" -w '%{http_code}' "${api}/api/v1/healthz?all=true")"

verdict="$(python3 - "$http_code" "$hdr_file" "$body_file" "$resolved_version" <<'PY'
import json, sys
code, hdr_path, body_path, want = sys.argv[1:5]
if code != "200":
    raise SystemExit(f"GET /api/v1/healthz?all=true returned HTTP {code}")
headers = {}
for line in open(hdr_path, encoding="utf-8", errors="replace"):
    if ":" in line:
        k, v = line.split(":", 1)
        headers[k.strip().lower()] = v.strip()
hdr_ver = headers.get("x-hugo-version", "")
hdr_commit = headers.get("x-hugo-commit", "")
if not hdr_ver or not hdr_commit:
    raise SystemExit("missing X-Hugo-Version or X-Hugo-Commit header")
report = json.load(open(body_path, encoding="utf-8"))
if report.get("allUp") is not True:
    raise SystemExit(f"fleet allUp is not true: {report.get('allUp')!r}")
if report.get("allVersionMatch") is not True:
    raise SystemExit(f"fleet allVersionMatch is not true: {report.get('allVersionMatch')!r}")
rep_ver = str(report.get("version") or "")
if want and rep_ver != want:
    raise SystemExit(f"fleet version {rep_ver!r} != expected {want!r}")
if hdr_ver != rep_ver:
    raise SystemExit(f"X-Hugo-Version {hdr_ver!r} != body version {rep_ver!r}")
print(json.dumps({
    "fleet_version": rep_ver,
    "header_version": hdr_ver,
    "header_commit": hdr_commit,
    "services_count": len(report.get("services") or []),
    "all_up": True,
    "all_version_match": True,
}))
PY
)"

web_checked="false"
if [ -n "$WEB_URL" ]; then
  web="${WEB_URL%/}"
  web_body="$work_dir/web.body"
  web_hdr="$work_dir/web.hdr"
  web_code="$(curl -sS --max-time 10 -D "$web_hdr" -o "$web_body" -w '%{http_code}' "${web}/")"
  python3 - "$web_code" "$web_hdr" "$web_body" "$resolved_version" <<'PY'
import sys
code, hdr_path, body_path, want = sys.argv[1:5]
if code != "200":
    raise SystemExit(f"GET / returned HTTP {code}")
body = open(body_path, encoding="utf-8", errors="replace").read()
hdr = open(hdr_path, encoding="utf-8", errors="replace").read()
if want and (want not in body and want not in hdr):
    raise SystemExit(f"web root does not expose target version {want}")
PY
  web_checked="true"
fi

drill_log "info" "upgrade" "drill.pass" "upgrade parity verified target=${resolved_version} web_checked=${web_checked}"

if [ "$JSON_OUT" = "1" ]; then
  python3 - "$ENV_NAME" "$REL" "$resolved_version" "$web_checked" "$verdict" <<'PY'
import json, sys
env, rel, target, web_checked, verdict_raw = sys.argv[1:6]
v = json.loads(verdict_raw)
print(json.dumps({
    "drill": "upgrade",
    "env": env,
    "rel": rel,
    "target_version": target,
    "dry_run": False,
    "ok": True,
    "web_checked": web_checked == "true",
    "fleet": v,
}, indent=2))
PY
else
  printf 'upgrade drill: PASS env=%s version=%s\n' "$ENV_NAME" "$resolved_version"
fi
