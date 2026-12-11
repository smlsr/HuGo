#!/usr/bin/env bash
# Reachability check for hugo-healthshim through Caddy ingress (INF-HEALTHSHIM).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

json_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' | tr '\n' ' '
}

emit() {
  local ok="$1" status="$2" detail="$3" fix="$4"
  printf '{"id":"healthshim","ok":%s,"status":"%s","detail":"%s","fix":"%s"}\n' \
    "$ok" "$(json_escape "$status")" "$(json_escape "$detail")" "$(json_escape "$fix")"
}

target_env="${ENV:-${HUGO_ENV:-local}}"
if [ "$target_env" != "local" ]; then
  emit "true" "skipped" "local-only shim check skipped when ENV!=local" ""
  exit 0
fi

BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
EXPECTED_VERSION="${EXPECTED_VERSION:-$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)}"

check_endpoint() {
  local path="$1"
  local url="${BASE_URL%/}${path}"
  local hdr_file body_file http_code
  hdr_file="$(mktemp)"
  body_file="$(mktemp)"

  http_code="$(curl -sk --max-time 5 -D "$hdr_file" -o "$body_file" -w '%{http_code}' "$url" 2>/dev/null || printf '000')"
  local ver commit cache body
  ver="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/,""); sub(/\r$/,""); print; exit}' "$hdr_file")"
  commit="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-commit:/{sub(/^[^:]*:[[:space:]]*/,""); sub(/\r$/,""); print; exit}' "$hdr_file")"
  cache="$(awk 'BEGIN{IGNORECASE=1} /^cache-control:/{sub(/^[^:]*:[[:space:]]*/,""); sub(/\r$/,""); print; exit}' "$hdr_file")"
  body="$(cat "$body_file")"
  rm -f "$hdr_file" "$body_file"

  if [ "$http_code" != "200" ]; then
    emit "false" "$http_code" "GET ${path} returned HTTP ${http_code} (expected 200)" "Run 'make up' and inspect 'make logs S=hugo-healthshim'"
    return 1
  fi
  if [ "$ver" != "$EXPECTED_VERSION" ]; then
    emit "false" "version-mismatch" "GET ${path} X-Hugo-Version=${ver:-<empty>} expected ${EXPECTED_VERSION}" "Rebuild and restart stack with 'make down && make up'"
    return 1
  fi
  if [ -z "$commit" ]; then
    emit "false" "missing-commit" "GET ${path} missing X-Hugo-Commit header" "Ensure hugo-healthshim uses buildinfo.WriteHealthHeader"
    return 1
  fi
  if [ "$cache" != "no-store" ]; then
    emit "false" "bad-cache-control" "GET ${path} Cache-Control=${cache:-<empty>} expected no-store" "Ensure hugo-healthshim sets Cache-Control: no-store"
    return 1
  fi
  if ! printf '%s' "$body" | grep -q '"status":"ok"'; then
    emit "false" "not-ok" "GET ${path} body did not contain status=ok: ${body}" "Check upstream health for hugo-healthshim ('make logs S=hugo-healthshim')"
    return 1
  fi
  return 0
}

check_endpoint "/_shim/bifrost/healthz" || exit 1
check_endpoint "/_shim/healthshim/healthz" || exit 1

emit "true" "200" "GET /_shim/bifrost/healthz and /_shim/healthshim/healthz returned 200 with X-Hugo-Version=${EXPECTED_VERSION}" ""
