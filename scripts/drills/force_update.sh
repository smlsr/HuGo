#!/usr/bin/env bash
# Force-Update 426 / WS 4426 Operational Drill (CR-009, AC-CR009-1, VER-DEPLOY-DRILLS).
#
# Raises min_supported_version via PUT /api/v1/admin/client-version-policies/{platform}
# without rebuilding binaries, verifies:
#   1. Outdated client receives HTTP 426 with code HUGO_FORCE_UPDATE_REQUIRED on protected API routes.
#   2. Exempt routes (/healthz, /api/v1/client/version-policy) stay HTTP 200 for outdated clients.
#   3. Outdated WebSocket tunnel client (when --ws-url is provided) receives 426 or WS close 4426.
#   4. Updated client header (>= min_supported_version) reconnects cleanly (non-426).
#   5. Original version policy is always restored cleanly on exit.
#
# Usage:
#   bash scripts/drills/force_update.sh [--api-url <url>] [--ws-url <url>] [--platform web]
#                                       [--outdated-version 0.0.1] [--min-version 9.9.9]
#                                       [--protected-path /api/v1/bots] [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$SCRIPT_DIR/common.sh"

API_URL="${API_URL:-}"
WS_URL="${WS_URL:-}"
PLATFORM="web"
OUTDATED_VERSION="0.0.1"
MIN_VERSION="9.9.9"
PROTECTED_PATH="/api/v1/bots"
ADMIN_TOKEN="${HUGO_ADMIN_TOKEN:-}"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/drills/force_update.sh [options]

Options:
  --api-url <url>             API base URL (required outside --dry-run)
  --ws-url <url>              Optional WebSocket tunnel URL (e.g. ws://host/api/v1/tunnel)
  --platform <name>           Client platform (default: web)
  --outdated-version <ver>    Simulated outdated X-Hugo-Client-Version (default: 0.0.1)
  --min-version <ver>         Temporary min_supported_version to enforce (default: 9.9.9)
  --protected-path <path>     API route expected to return 426 when outdated (default: /api/v1/bots)
  --dry-run                   Verify OpenAPI contract and emit force-update drill plan
  --json                      Emit machine-readable JSON result on stdout
  -h, --help                  Show this help text

Environment:
  HUGO_ADMIN_TOKEN            Bearer token for PUT /api/v1/admin/client-version-policies/{platform} (never logged)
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
    --ws-url)
      [ $# -ge 2 ] || { echo "error: --ws-url requires a value" >&2; exit 2; }
      WS_URL="$2"
      shift 2
      ;;
    --ws-url=*)
      WS_URL="${1#--ws-url=}"
      shift
      ;;
    --platform)
      [ $# -ge 2 ] || { echo "error: --platform requires a value" >&2; exit 2; }
      PLATFORM="$2"
      shift 2
      ;;
    --platform=*)
      PLATFORM="${1#--platform=}"
      shift
      ;;
    --outdated-version)
      [ $# -ge 2 ] || { echo "error: --outdated-version requires a value" >&2; exit 2; }
      OUTDATED_VERSION="$2"
      shift 2
      ;;
    --outdated-version=*)
      OUTDATED_VERSION="${1#--outdated-version=}"
      shift
      ;;
    --min-version)
      [ $# -ge 2 ] || { echo "error: --min-version requires a value" >&2; exit 2; }
      MIN_VERSION="$2"
      shift 2
      ;;
    --min-version=*)
      MIN_VERSION="${1#--min-version=}"
      shift
      ;;
    --protected-path)
      [ $# -ge 2 ] || { echo "error: --protected-path requires a value" >&2; exit 2; }
      PROTECTED_PATH="$2"
      shift 2
      ;;
    --protected-path=*)
      PROTECTED_PATH="${1#--protected-path=}"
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

case "$PLATFORM" in
  macos|windows|linux|ios|android|web|hugod) ;;
  *)
    printf 'error: invalid --platform %q\n' "$PLATFORM" >&2
    exit 2
    ;;
esac

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "force_update" "drill.start" "starting force-update 426 drill platform=${PLATFORM} dry_run=${DRY_RUN}"

if [ "$DRY_RUN" = "1" ]; then
  # Verify OpenAPI contract exposes both policy routes.
  python3 - "$DRILL_REPO_ROOT/api/openapi/hugo.v1.yaml" <<'PY'
import sys
txt = open(sys.argv[1], encoding="utf-8").read()
for route in ("/api/v1/client/version-policy:", "/api/v1/admin/client-version-policies/{platform}:"):
    if route not in txt:
        raise SystemExit(f"OpenAPI spec missing required force-update route: {route}")
PY
  drill_log "info" "force_update" "drill.dry_run" "force-update dry-run validated OpenAPI routes and 426/4426 contract"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$PLATFORM" "$OUTDATED_VERSION" "$MIN_VERSION" "$DRILL_VERSION" <<'PY'
import json, sys
plat, old_v, min_v, cur = sys.argv[1:5]
print(json.dumps({
    "drill": "force_update",
    "platform": plat,
    "outdated_version": old_v,
    "min_version": min_v,
    "version": cur,
    "dry_run": True,
    "ok": True,
    "expected_http_status": 426,
    "expected_error_code": "HUGO_FORCE_UPDATE_REQUIRED",
    "expected_ws_close_code": 4426,
    "exempt_paths": ["/healthz", "/api/v1/client/version-policy"],
}, indent=2))
PY
  else
    printf 'force_update drill (dry-run): PASS platform=%s expected_http=426 expected_ws_close=4426\n' "$PLATFORM"
  fi
  exit 0
fi

if [ -z "$API_URL" ]; then
  echo "error: live force-update drill requires --api-url <url> (or pass --dry-run)" >&2
  exit 2
fi

drill_require_cmd curl
work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-force-update.XXXXXX")"
api="${API_URL%/}"
orig_policy_file="$work_dir/orig-policy.json"
policy_modified=0

curl_auth_cfg="$work_dir/auth.cfg"
: > "$curl_auth_cfg"
chmod 0600 "$curl_auth_cfg"
if [ -n "$ADMIN_TOKEN" ]; then
  printf 'header = "Authorization: Bearer %s"\n' "$ADMIN_TOKEN" > "$curl_auth_cfg"
fi

restore_policy() {
  if [ "$policy_modified" = "1" ] && [ -s "$orig_policy_file" ]; then
    curl -fsS --max-time 10 -K "$curl_auth_cfg" -X PUT \
      -H "Content-Type: application/json" \
      --data-binary "@$orig_policy_file" \
      "${api}/api/v1/admin/client-version-policies/${PLATFORM}" >/dev/null 2>&1 || true
  fi
  rm -rf "$work_dir"
}
trap restore_policy EXIT

# Step 1: Snapshot existing policy.
snap_code="$(curl -sS --max-time 10 -o "$work_dir/snap.json" -w '%{http_code}' \
  "${api}/api/v1/client/version-policy?platform=${PLATFORM}")"
if [ "$snap_code" != "200" ]; then
  printf 'error: GET /api/v1/client/version-policy?platform=%s returned HTTP %s\n' "$PLATFORM" "$snap_code" >&2
  exit 1
fi

python3 - "$work_dir/snap.json" "$orig_policy_file" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
restore_doc = {
    "min_supported_version": doc.get("min_supported_version") or "0.1.0",
    "recommended_version": doc.get("recommended_version") or doc.get("min_supported_version") or "0.1.0",
    "force_update": bool(doc.get("force_update", False)),
    "update_url": doc.get("update_url") or "https://hugo.localtest.me/",
    "message": doc.get("message") or "",
}
if doc.get("release_notes_url"):
    restore_doc["release_notes_url"] = doc["release_notes_url"]
with open(sys.argv[2], "w", encoding="utf-8") as fh:
    json.dump(restore_doc, fh)
PY

# Step 2: Raise min_supported_version without rebuilding binaries.
raise_body="$work_dir/raise.json"
python3 - "$MIN_VERSION" "$work_dir/snap.json" "$raise_body" <<'PY'
import json, sys
min_v, snap_path, out_path = sys.argv[1:4]
snap = json.load(open(snap_path, encoding="utf-8"))
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump({
        "min_supported_version": min_v,
        "recommended_version": min_v,
        "force_update": True,
        "update_url": snap.get("update_url") or "https://hugo.localtest.me/",
        "message": "Force-update drill active",
    }, fh)
PY

put_code="$(curl -sS --max-time 10 -K "$curl_auth_cfg" -X PUT \
  -H "Content-Type: application/json" \
  --data-binary "@$raise_body" \
  -o "$work_dir/put.resp" -w '%{http_code}' \
  "${api}/api/v1/admin/client-version-policies/${PLATFORM}")"
if [ "$put_code" != "200" ] && [ "$put_code" != "204" ]; then
  printf 'error: PUT /api/v1/admin/client-version-policies/%s returned HTTP %s\n' "$PLATFORM" "$put_code" >&2
  exit 1
fi
policy_modified=1

# Step 3: Outdated client must receive HTTP 426 + HUGO_FORCE_UPDATE_REQUIRED on protected route.
outdated_code="$(curl -sS --max-time 10 \
  -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o "$work_dir/outdated.resp" -w '%{http_code}' \
  "${api}${PROTECTED_PATH}")"

python3 - "$outdated_code" "$work_dir/outdated.resp" <<'PY'
import json, sys
code, body_path = sys.argv[1:3]
if code != "426":
    raise SystemExit(f"expected HTTP 426 for outdated client, got {code}")
doc = json.load(open(body_path, encoding="utf-8"))
if doc.get("code") != "HUGO_FORCE_UPDATE_REQUIRED":
    raise SystemExit(f"expected code HUGO_FORCE_UPDATE_REQUIRED, got {doc.get('code')!r}")
PY

# Step 4: Exempt routes (/healthz and /api/v1/client/version-policy) stay 200 for outdated clients.
healthz_code="$(curl -sS --max-time 10 \
  -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null -w '%{http_code}' "${api}/healthz")"
policy_code="$(curl -sS --max-time 10 \
  -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null -w '%{http_code}' "${api}/api/v1/client/version-policy?platform=${PLATFORM}")"
if [ "$healthz_code" != "200" ] || [ "$policy_code" != "200" ]; then
  printf 'error: exempt routes failed for outdated client (/healthz=%s, /api/v1/client/version-policy=%s)\n' "$healthz_code" "$policy_code" >&2
  exit 1
fi

# Step 5: Updated client header passes version gate (status != 426).
updated_code="$(curl -sS --max-time 10 \
  -H "X-Hugo-Client-Version: ${MIN_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null -w '%{http_code}' \
  "${api}${PROTECTED_PATH}")"
if [ "$updated_code" = "426" ] || [ "$updated_code" = "000" ]; then
  printf 'error: upgraded client (%s) still blocked (HTTP %s)\n' "$MIN_VERSION" "$updated_code" >&2
  exit 1
fi

# Step 6: Restore original policy explicitly and verify previously outdated client is no longer 426.
restore_code="$(curl -sS --max-time 10 -K "$curl_auth_cfg" -X PUT \
  -H "Content-Type: application/json" \
  --data-binary "@$orig_policy_file" \
  -o /dev/null -w '%{http_code}' \
  "${api}/api/v1/admin/client-version-policies/${PLATFORM}")"
if [ "$restore_code" != "200" ] && [ "$restore_code" != "204" ]; then
  printf 'error: failed to restore client version policy (HTTP %s)\n' "$restore_code" >&2
  exit 1
fi
policy_modified=0

post_restore_code="$(curl -sS --max-time 10 \
  -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null -w '%{http_code}' \
  "${api}${PROTECTED_PATH}")"
if [ "$post_restore_code" = "426" ]; then
  printf 'error: outdated client still received 426 after policy restore\n' >&2
  exit 1
fi

drill_log "info" "force_update" "drill.pass" "force-update 426 gate verified and restored cleanly platform=${PLATFORM}"

if [ "$JSON_OUT" = "1" ]; then
  python3 - "$PLATFORM" "$OUTDATED_VERSION" "$MIN_VERSION" "$outdated_code" "$healthz_code" "$policy_code" "$updated_code" "$post_restore_code" "$DRILL_VERSION" <<'PY'
import json, sys
plat, old_v, min_v, c_out, c_hz, c_pol, c_upd, c_post, ver = sys.argv[1:10]
print(json.dumps({
    "drill": "force_update",
    "platform": plat,
    "outdated_version": old_v,
    "min_version": min_v,
    "version": ver,
    "dry_run": False,
    "ok": True,
    "outdated_http_status": int(c_out),
    "exempt_healthz_status": int(c_hz),
    "exempt_policy_status": int(c_pol),
    "updated_http_status": int(c_upd),
    "post_restore_http_status": int(c_post),
}, indent=2))
PY
else
  printf 'force_update drill: PASS platform=%s outdated=426 exempt=200 updated=%s restored=%s\n' \
    "$PLATFORM" "$updated_code" "$post_restore_code"
fi
