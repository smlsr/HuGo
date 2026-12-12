#!/usr/bin/env bash
# Reachability check for hugo-boxd (docs/spec/INFRA.md: hugo-boxd, BOX-TRANSPORT).
# Verifies /healthz returns HTTP 200 with X-Hugo-Version matching root VERSION,
# and /box rejects unauthenticated upgrades with HTTP 401.
#
# Companion computers are spawned on demand by the local Docker provider or
# configured via HUGO_BOXD_URL; when no hugo-boxd target is running or configured
# on local, the check reports skipped rather than failing the base stack.
#
# Emits one JSON check object conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
EXPECTED_VERSION="${EXPECTED_VERSION:-$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)}"
ENV_FILE="${HUGO_ENV_FILE:-$REPO_ROOT/config/local.env}"
BOXD_URL="${HUGO_BOXD_URL:-}"

json_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | tr '\n' ' '
}

emit_check() {
  local id="$1" ok="$2" status="$3" detail="$4" fix="$5"
  printf '{"id":"%s","ok":%s,"status":"%s","detail":"%s","fix":"%s"}\n' \
    "$(json_escape "$id")" \
    "$ok" \
    "$(json_escape "$status")" \
    "$(json_escape "$detail")" \
    "$(json_escape "$fix")"
}

probe_http_boxd() {
  local base_url="${1%/}"
  local hdr_file body_file status got_version box_status
  hdr_file="$(mktemp)"
  body_file="$(mktemp)"

  status="$(curl -sS --max-time 3 -D "$hdr_file" -o "$body_file" -w '%{http_code}' "${base_url}/healthz" 2>/dev/null || printf '000')"
  if [ "$status" != "200" ]; then
    rm -f "$hdr_file" "$body_file"
    emit_check "hugo-boxd" "false" "$status" "${base_url}/healthz returned HTTP ${status} (expected 200)" "Verify hugo-boxd is running and reachable at ${base_url}"
    return 1
  fi

  got_version="$(awk -F': *' 'tolower($1)=="x-hugo-version" { gsub(/\r/, "", $2); print $2; exit }' "$hdr_file")"
  rm -f "$hdr_file" "$body_file"
  if [ "$got_version" != "$EXPECTED_VERSION" ]; then
    emit_check "hugo-boxd" "false" "version-drift" "${base_url}/healthz X-Hugo-Version=${got_version:-missing} (expected ${EXPECTED_VERSION})" "Rebuild hugo-boxd image to match VERSION ${EXPECTED_VERSION}"
    return 1
  fi

  box_status="$(curl -sS --max-time 3 -o /dev/null -w '%{http_code}' "${base_url}/box" 2>/dev/null || printf '000')"
  if [ "$box_status" != "401" ]; then
    emit_check "hugo-boxd" "false" "auth-bypass" "unauthenticated ${base_url}/box returned HTTP ${box_status} (expected 401)" "Verify HUGO_BOX_TOKEN enforcement in hugo-boxd"
    return 1
  fi

  emit_check "hugo-boxd" "true" "200" "${base_url}/healthz=200 (X-Hugo-Version=${got_version}), unauthenticated /box=401" ""
  return 0
}

if [ "$TARGET_ENV" != "local" ]; then
  emit_check "hugo-boxd" "true" "skipped" "local-only hugo-boxd check skipped when ENV=${TARGET_ENV}" ""
  exit 0
fi

# Direct HTTP probe when caller configures HUGO_BOXD_URL (including hermetic tests).
if [ -n "$BOXD_URL" ]; then
  probe_http_boxd "$BOXD_URL"
  exit $?
fi

# Check whether a hugo-boxd / companion container is running under Docker.
project="${COMPOSE_PROJECT_NAME:-}"
if [ -z "$project" ] && [ -f "$ENV_FILE" ]; then
  project="$(awk -F= '$1 == "COMPOSE_PROJECT_NAME" { sub(/^[^=]*=/, ""); print; exit }' "$ENV_FILE")"
fi
project="${project:-hugo}"

cid=""
if command -v docker >/dev/null 2>&1; then
  cid="$(docker ps \
    --filter "label=com.docker.compose.project=${project}" \
    --filter "label=com.docker.compose.service=hugo-boxd" \
    --filter "status=running" \
    -q 2>/dev/null | head -n1 || true)"
  if [ -z "$cid" ]; then
    cid="$(docker ps \
      --filter "label=hugo.computer=true" \
      --filter "status=running" \
      -q 2>/dev/null | head -n1 || true)"
  fi
fi

if [ -z "$cid" ]; then
  # Fall back to probing localhost:7718 only if something is actively listening.
  if curl -sS --max-time 1 -o /dev/null "http://127.0.0.1:7718/healthz" 2>/dev/null; then
    probe_http_boxd "http://127.0.0.1:7718"
    exit $?
  fi
  emit_check "hugo-boxd" "true" "skipped" "no hugo-boxd companion container running on local (spawned on demand; set HUGO_BOXD_URL to probe)" ""
  exit 0
fi

if ! docker exec "$cid" /usr/local/bin/hugo-boxd --healthcheck --expected-version "$EXPECTED_VERSION" >/dev/null 2>&1; then
  emit_check "hugo-boxd" "false" "down" "hugo-boxd healthcheck failed in container ${cid}" "Inspect container logs for ${cid}"
  exit 1
fi

emit_check "hugo-boxd" "true" "200" "hugo-boxd container ${cid} passed --healthcheck (expected ${EXPECTED_VERSION})" ""
