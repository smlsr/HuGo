#!/usr/bin/env bash
# Reachability checks for hugo-otel-collector (docs/spec/INFRA.md: otel-healthz, otlp).
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
BASE_URL="${BASE_URL%/}"
TARGET_ENV="${ENV:-${HUGO_ENV:-local}}"

CURL_ARGS=(-sS --max-time 5)
if [ "$TARGET_ENV" = "local" ] || [ "${READY_INSECURE:-0}" = "1" ]; then
  CURL_ARGS+=(-k)
fi
if printf '%s' "$BASE_URL" | grep -q '^https://hugo\.localtest\.me\($\|[:/]\)'; then
  CURL_ARGS+=(--resolve "hugo.localtest.me:443:127.0.0.1")
fi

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

failures=0

check_otel_healthz() {
  if [ "$TARGET_ENV" != "local" ]; then
    emit_check "otel-healthz" "true" "skipped" "local-only /_shim/otel/healthz check skipped when ENV!=local" ""
    return 0
  fi

  local expected_version url hdr body code ver commit cc body_ok
  expected_version="${EXPECTED_VERSION:-$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)}"
  url="${HUGO_OTEL_HEALTHZ_URL:-${BASE_URL}/_shim/otel/healthz}"
  hdr="$(mktemp)"
  body="$(mktemp)"

  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(awk 'tolower($0) ~ /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  commit="$(awk 'tolower($0) ~ /^x-hugo-commit:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  cc="$(awk 'tolower($0) ~ /^cache-control:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  body_ok="$(python3 - "$body" <<'PY'
import json, sys
try:
    data = json.load(open(sys.argv[1], "r", encoding="utf-8"))
    if isinstance(data, dict) and data.get("service") == "hugo-otel-collector" and data.get("status") == "ok":
        print("true")
    else:
        print("false")
except Exception:
    print("false")
PY
  )"

  if [ "$code" = "200" ] \
    && [ "$ver" = "$expected_version" ] \
    && [ -n "$commit" ] \
    && printf '%s' "$cc" | grep -qi 'no-store' \
    && [ "$body_ok" = "true" ]; then
    emit_check "otel-healthz" "true" "$code" "GET ${url} returned 200 with service=hugo-otel-collector, status=ok, X-Hugo-Version=${ver}" ""
  else
    failures=$((failures + 1))
    emit_check "otel-healthz" "false" "$code" "GET ${url} expected 200 JSON with service=hugo-otel-collector, status=ok, and X-Hugo-Version=${expected_version} (got HTTP ${code}, ver='${ver}', commit='${commit}', cc='${cc}')" "Run 'make up' and inspect 'make logs S=hugo-otel-collector'"
  fi
  rm -f "$hdr" "$body"
}

check_otlp_ingest() {
  local otlp_base url body code
  otlp_base="${HUGO_OTLP_URL:-${BASE_URL}/otlp}"
  otlp_base="${otlp_base%/}"
  url="${otlp_base}/v1/traces"
  body="$(mktemp)"

  code="$(curl "${CURL_ARGS[@]}" -X POST -H 'Content-Type: application/json' -d '{"resourceSpans":[]}' -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"

  if [ "$code" = "200" ]; then
    emit_check "otlp" "true" "$code" "POST ${url} empty batch returned 200" ""
  else
    failures=$((failures + 1))
    emit_check "otlp" "false" "$code" "POST ${url} empty batch expected 200 (got HTTP ${code})" "Run 'make up' and inspect 'make logs S=hugo-otel-collector'"
  fi
  rm -f "$body"
}

check_otel_healthz
check_otlp_ingest

[ "$failures" -eq 0 ]
