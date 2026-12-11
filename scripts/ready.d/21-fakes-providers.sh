#!/usr/bin/env bash
# Reachability check for hugo-fakes provider doubles (docs/spec/INFRA.md: fakes-providers).
# Non-prod/dev/ci only: skips cleanly (ok: true, status: skipped, exit 0) when
# ENV/HUGO_ENV is not one of local, ci, dev.
# Emits one JSON check object conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
BASE_URL="${BASE_URL%/}"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"

json_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | tr '\n' ' '
}

emit_check() {
  local id="$1"
  local ok="$2"
  local status="$3"
  local detail="$4"
  local fix="$5"
  printf '{"id":"%s","ok":%s,"status":"%s","detail":"%s","fix":"%s"}\n' \
    "$(json_escape "$id")" \
    "$ok" \
    "$(json_escape "$status")" \
    "$(json_escape "$detail")" \
    "$(json_escape "$fix")"
}

case "$TARGET_ENV" in
  local|ci|dev)
    # ready.sh sets READY_SKIP_CLOUD_FAKES=1 for a non-local ENV aimed at a cloud (non-loopback)
    # base; a direct invocation without it, or any ENV=local run, still probes.
    if [ "$TARGET_ENV" != "local" ] && [ "${READY_SKIP_CLOUD_FAKES:-0}" = "1" ] && [ "${READY_CLOUD_FAKES:-0}" != "1" ]; then
      emit_check "fakes-providers" "true" "skipped" "hugo-fakes provider doubles are not deployed by the GKE chart for ENV=${TARGET_ENV} (set READY_CLOUD_FAKES=1 when it is)" ""
      exit 0
    fi
    ;;
  *)
    emit_check "fakes-providers" "true" "skipped" "hugo-fakes provider doubles are deployed only in local, ci, and dev (skipped for ENV=${TARGET_ENV})" ""
    exit 0
    ;;
esac

CURL_ARGS=(-sS --max-time 5)
if [ "$TARGET_ENV" = "local" ] || [ "${READY_INSECURE:-0}" = "1" ]; then
  CURL_ARGS+=(-k)
fi

scheme="${BASE_URL%%://*}"
rest="${BASE_URL#*://}"
authority="${rest%%/*}"
host="${authority%%:*}"
if [ "$authority" != "$host" ]; then
  port="${authority#*:}"
elif [ "$scheme" = "http" ]; then
  port="80"
else
  port="443"
fi
if [ "$host" = "hugo.localtest.me" ]; then
  CURL_ARGS+=(--resolve "hugo.localtest.me:${port}:127.0.0.1")
fi

fly_body="$(mktemp)"
e2b_body="$(mktemp)"
trap 'rm -f "$fly_body" "$e2b_body"' EXIT

fly_code="$(curl "${CURL_ARGS[@]}" -o "$fly_body" -w '%{http_code}' "${BASE_URL}/fake/providers/fly/v1/apps/ready-probe/machines" 2>/dev/null || true)"
e2b_code="$(curl "${CURL_ARGS[@]}" -o "$e2b_body" -w '%{http_code}' "${BASE_URL}/fake/providers/e2b/sandboxes" 2>/dev/null || true)"
[ -n "$fly_code" ] || fly_code="000"
[ -n "$e2b_code" ] || e2b_code="000"

if [ "$fly_code" = "200" ] && [ "$e2b_code" = "200" ] \
  && grep -q '^\[' "$fly_body" \
  && grep -q '^\[' "$e2b_body"; then
  emit_check "fakes-providers" "true" "200" "GET /fake/providers/fly/v1/apps/ready-probe/machines and /fake/providers/e2b/sandboxes returned 200 JSON arrays" ""
  exit 0
fi

emit_check "fakes-providers" "false" "${fly_code}/${e2b_code}" "Expected 200 JSON arrays from Fly (${fly_code}) and E2B (${e2b_code}) provider doubles" "Run 'make up' and inspect 'make logs S=hugo-fakes'"
exit 1
