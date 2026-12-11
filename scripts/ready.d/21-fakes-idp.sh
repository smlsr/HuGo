#!/usr/bin/env bash
# Reachability check for hugo-fakes OIDC IdP (docs/spec/INFRA.md: fakes).
# Non-prod/dev/ci only: skips cleanly (ok: true, status: skipped, exit 0) when
# ENV/HUGO_ENV is not one of local, ci, dev.
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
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
      emit_check "fakes" "true" "skipped" "hugo-fakes OIDC IdP is not deployed by the GKE chart for ENV=${TARGET_ENV} (set READY_CLOUD_FAKES=1 when it is)" ""
      exit 0
    fi
    ;;
  *)
    emit_check "fakes" "true" "skipped" "hugo-fakes OIDC IdP is deployed only in local, ci, and dev (skipped for ENV=${TARGET_ENV})" ""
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

expected_issuer="${BASE_URL}/fake/idp"
hdr="$(mktemp)"
body="$(mktemp)"
trap 'rm -f "$hdr" "$body"' EXIT

code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${expected_issuer}/.well-known/openid-configuration" 2>/dev/null || true)"
if [ -z "$code" ]; then
  code="000"
fi

if [ "$code" = "200" ] \
  && grep -q "\"issuer\":\"${expected_issuer}\"" "$body" \
  && grep -q "\"jwks_uri\":\"${expected_issuer}/jwks\"" "$body"; then
  emit_check "fakes" "true" "$code" "GET /fake/idp/.well-known/openid-configuration returned issuer ${expected_issuer}" ""
  exit 0
fi

emit_check "fakes" "false" "$code" "GET /fake/idp/.well-known/openid-configuration expected 200 JSON with issuer ${expected_issuer} (got HTTP ${code})" "Run 'make up' and inspect 'make logs S=hugo-fakes'"
exit 1
