#!/usr/bin/env bash
# Reachability checks for hugo-web (docs/spec/INFRA.md: web, web-health-page, web-healthz).
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
BASE_URL="${BASE_URL%/}"
HUGO_ENV="${HUGO_ENV:-local}"

CURL_ARGS=(-sS --max-time 5)
if [ "$HUGO_ENV" = "local" ] || [ "${READY_INSECURE:-0}" = "1" ]; then
  CURL_ARGS+=(-k)
fi
if printf '%s' "$BASE_URL" | grep -q '^https://hugo\.localtest\.me\($\|[:/]\)'; then
  CURL_ARGS+=(--resolve "hugo.localtest.me:443:127.0.0.1")
fi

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

failures=0

check_web_root() {
  local hdr body code ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${BASE_URL}/" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  if [ "$code" = "200" ] && grep -q 'ui-version' "$body" && [ -n "$ver" ]; then
    emit_check "web" "true" "$code" "GET / returned HTML with ui-version and X-Hugo-Version: ${ver}" ""
  else
    failures=$((failures + 1))
    emit_check "web" "false" "$code" "GET / expected 200 HTML with ui-version and X-Hugo-Version (got HTTP ${code}, header='${ver}')" "Run 'make up' and inspect 'make logs S=hugo-web'"
  fi
  rm -f "$hdr" "$body"
}

check_web_health_page() {
  local hdr body code ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${BASE_URL}/health" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  if [ "$code" = "200" ] && grep -qi '<!doctype html>' "$body" && [ -n "$ver" ]; then
    emit_check "web-health-page" "true" "$code" "GET /health returned SPA HTML with X-Hugo-Version: ${ver}" ""
  else
    failures=$((failures + 1))
    emit_check "web-health-page" "false" "$code" "GET /health expected 200 HTML with X-Hugo-Version (got HTTP ${code}, header='${ver}')" "Run 'make up' and inspect 'make logs S=hugo-web' and 'make logs S=caddy'"
  fi
  rm -f "$hdr" "$body"
}

check_web_healthz() {
  local hdr body code ver commit cc
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${BASE_URL}/healthz" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  commit="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-commit:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  cc="$(awk 'BEGIN{IGNORECASE=1} /^cache-control:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  if [ "$code" = "200" ] \
    && grep -q '"service":"hugo-web"' "$body" \
    && grep -q '"status":"ok"' "$body" \
    && [ -n "$ver" ] \
    && [ -n "$commit" ] \
    && printf '%s' "$cc" | grep -qi 'no-store'; then
    emit_check "web-healthz" "true" "$code" "GET /healthz ok (X-Hugo-Version: ${ver}, X-Hugo-Commit: ${commit})" ""
  else
    failures=$((failures + 1))
    emit_check "web-healthz" "false" "$code" "GET /healthz expected 200 JSON with service=hugo-web, X-Hugo-Version, X-Hugo-Commit, Cache-Control: no-store (got HTTP ${code}, ver='${ver}', commit='${commit}', cc='${cc}')" "Run 'make up' and inspect 'make logs S=hugo-web'"
  fi
  rm -f "$hdr" "$body"
}

check_web_root
check_web_health_page
check_web_healthz

[ "$failures" -eq 0 ]
