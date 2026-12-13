#!/usr/bin/env bash
# Automated Upgrade & Fleet Parity Operational Drill (VER-DEPLOY-DRILLS).
#
# Verifies digest-based release resolution (scripts/deploy/resolve.sh),
# Helm dry-run/upgrade workflow (scripts/deploy/deploy.sh), fleet version parity
# (/api/v1/healthz?all=true: allUp && allVersionMatch, X-Hugo-Version, X-Hugo-Commit),
# and web footer version alignment.
#
# Live mode requires an explicit --rel (or REL env var) — never silently defaults to `latest`
# or local worktree buildinfo — and resolves the expected 5-part version via:
#   1. --local-dir <dir>   -> scripts/deploy/resolve.sh --rel <REL> --local-dir <dir> --print-version
#   2. --bucket <bucket>   -> scripts/deploy/resolve.sh --rel <REL> --bucket <bucket> --env <env> --print-version
#   3. 5-part --rel        -> used directly as canonical 5-part version
#   4. Live fallback       -> scripts/deploy/resolve.sh --rel <REL> --env <env> --print-version
#                             (fails closed with exit 2 if release cannot be resolved)
#
# Usage:
#   bash scripts/drills/upgrade.sh [--env <env>] --rel <REL> [--local-dir <dir>]
#                                  [--bucket <gcs-bucket>] [--api-url <url>] [--web-url <url>]
#                                  [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$SCRIPT_DIR/common.sh"

ENV_NAME="${ENV:-ci}"
REL="${REL:-}"
LOCAL_DIR="${RELEASE_INDEX_LOCAL_DIR:-}"
BUCKET="${RELEASE_BUCKET:-${GCP_RELEASES_BUCKET:-}}"
API_URL="${API_URL:-}"
WEB_URL="${WEB_URL:-}"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/drills/upgrade.sh [options]

Options:
  --env <env>                    Target environment (default: ci)
  --rel <REL>                    Release selector: build | hash | 5-part version | latest (required in live mode)
  --local-dir <dir>              Local release index mirror directory for hermetic resolution
  --bucket <bucket|gs://bucket>  GCS releases bucket for cloud release resolution
  --api-url <url>                API base URL for live /api/v1/healthz?all=true parity verification
  --web-url <url>                Web base URL for live / ui-version verification
  --dry-run                      Validate deploy/resolve scripts, chart, and print upgrade plan
  --json                         Emit machine-readable JSON result on stdout
  -h, --help                     Show this help text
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
      BUCKET=""
      shift 2
      ;;
    --local-dir=*)
      LOCAL_DIR="${1#--local-dir=}"
      BUCKET=""
      shift
      ;;
    --bucket)
      [ $# -ge 2 ] || { echo "error: --bucket requires a value" >&2; exit 2; }
      BUCKET="$2"
      LOCAL_DIR=""
      shift 2
      ;;
    --bucket=*)
      BUCKET="${1#--bucket=}"
      LOCAL_DIR=""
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
drill_log "info" "upgrade" "drill.start" "starting upgrade drill env=${ENV_NAME} rel=${REL:-<unset>} dry_run=${DRY_RUN}"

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

if [ "$DRY_RUN" = "0" ] && [ -z "$REL" ]; then
  echo "error: live upgrade drill requires an explicit --rel <5-part-version|build|hash|latest> (or REL env var); refusing implicit latest default" >&2
  exit 2
fi

rel_display="${REL:-latest}"
resolved_version=""
target_version_source=""
if [ "$DRY_RUN" = "1" ]; then
  # Dry-run stays strictly offline: never call resolve.sh against a remote GCS bucket
  # even if RELEASE_BUCKET / GCP_RELEASES_BUCKET / --bucket is set.
  if [ -n "$LOCAL_DIR" ] && [ -n "$rel_display" ]; then
    resolved_version="$(bash "$DRILL_REPO_ROOT/scripts/deploy/resolve.sh" --rel "$rel_display" --local-dir "$LOCAL_DIR" --print-version)"
    target_version_source="local-dir"
  elif [[ "$rel_display" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-fA-F]{9}$ ]]; then
    resolved_version="$(printf '%s' "$rel_display" | tr '[:upper:]' '[:lower:]')"
    target_version_source="explicit-5part-rel"
  else
    resolved_version="$DRILL_VERSION"
    target_version_source="local-buildinfo"
  fi
elif [ -n "$LOCAL_DIR" ] && [ -n "$rel_display" ]; then
  resolved_version="$(bash "$DRILL_REPO_ROOT/scripts/deploy/resolve.sh" --rel "$rel_display" --local-dir "$LOCAL_DIR" --print-version)"
  target_version_source="local-dir"
elif [ -n "$BUCKET" ] && [ -n "$rel_display" ]; then
  resolved_version="$(RELEASE_INDEX_LOCAL_DIR="" bash "$DRILL_REPO_ROOT/scripts/deploy/resolve.sh" --rel "$rel_display" --bucket "$BUCKET" --env "$ENV_NAME" --print-version)"
  target_version_source="gcs-bucket"
elif [[ "$rel_display" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-fA-F]{9}$ ]]; then
  resolved_version="$(printf '%s' "$rel_display" | tr '[:upper:]' '[:lower:]')"
  target_version_source="explicit-5part-rel"
else
  # Live mode: resolve through scripts/deploy/resolve.sh (GCS via Terraform/env discovery);
  # fail closed rather than silently comparing a live cloud fleet against local worktree buildinfo.
  if ! resolved_version="$(bash "$DRILL_REPO_ROOT/scripts/deploy/resolve.sh" --rel "$REL" --env "$ENV_NAME" --print-version)"; then
    printf 'error: cannot resolve target release REL=%s for ENV=%s; pass --local-dir, --bucket, or an explicit 5-part --rel\n' \
      "$REL" "$ENV_NAME" >&2
    exit 2
  fi
  target_version_source="resolve-env"
fi

if [ "$DRY_RUN" = "1" ]; then
  drill_log "info" "upgrade" "drill.dry_run" "upgrade dry-run plan validated env=${ENV_NAME} rel=${rel_display} target=${resolved_version} source=${target_version_source}"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$ENV_NAME" "$rel_display" "$resolved_version" "$target_version_source" "$DRILL_VERSION" <<'PY'
import json, sys
env, rel, target, source, cur = sys.argv[1:6]
print(json.dumps({
    "drill": "upgrade",
    "env": env,
    "rel": rel,
    "target_version": target,
    "target_version_source": source,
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
    printf 'upgrade drill (dry-run): PASS env=%s rel=%s target=%s source=%s\n' \
      "$ENV_NAME" "$rel_display" "$resolved_version" "$target_version_source"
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

curl_http_code() {
  local code
  code="$(curl -sS --max-time 10 "$@" -w '%{http_code}' 2>/dev/null || echo "000")"
  if [[ ! "$code" =~ ^[0-9]{3}$ ]]; then
    code="000"
  fi
  printf '%s' "$code"
}

api="${API_URL%/}"
hdr_file="$work_dir/healthz.hdr"
body_file="$work_dir/healthz.body"
http_code="$(curl_http_code -D "$hdr_file" -o "$body_file" "${api}/api/v1/healthz?all=true")"
if [ "$http_code" = "000" ]; then
  printf 'error: transport failure probing %s/api/v1/healthz?all=true\n' "$api" >&2
  exit 1
fi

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
  web_code="$(curl_http_code -D "$web_hdr" -o "$web_body" "${web}/")"
  if [ "$web_code" = "000" ]; then
    printf 'error: transport failure probing %s/\n' "$web" >&2
    exit 1
  fi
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

drill_log "info" "upgrade" "drill.pass" "upgrade parity verified target=${resolved_version} source=${target_version_source} web_checked=${web_checked}"

if [ "$JSON_OUT" = "1" ]; then
  python3 - "$ENV_NAME" "$REL" "$resolved_version" "$target_version_source" "$web_checked" "$verdict" <<'PY'
import json, sys
env, rel, target, source, web_checked, verdict_raw = sys.argv[1:7]
v = json.loads(verdict_raw)
print(json.dumps({
    "drill": "upgrade",
    "env": env,
    "rel": rel,
    "target_version": target,
    "target_version_source": source,
    "dry_run": False,
    "ok": True,
    "web_checked": web_checked == "true",
    "fleet": v,
}, indent=2))
PY
else
  printf 'upgrade drill: PASS env=%s version=%s source=%s\n' "$ENV_NAME" "$resolved_version" "$target_version_source"
fi
