#!/usr/bin/env bash
# Reachability checks for hugo-fakes (docs/spec/INFRA.md: fakes-healthz, fakes-llm).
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
      emit_check "fakes-llm" "true" "skipped" "hugo-fakes is not deployed by the GKE chart for ENV=${TARGET_ENV} (set READY_CLOUD_FAKES=1 when it is)" ""
      exit 0
    fi
    ;;
  *)
    emit_check "fakes-llm" "true" "skipped" "hugo-fakes is deployed only in local, ci, and dev (skipped for ENV=${TARGET_ENV})" ""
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

failures=0

check_fakes_healthz() {
  local hdr body code ver commit cc
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${BASE_URL}/_shim/fakes/healthz" 2>/dev/null || true)"
  if [ -z "$code" ]; then
    code="000"
  fi
  ver="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  commit="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-commit:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  cc="$(awk 'BEGIN{IGNORECASE=1} /^cache-control:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  if [ "$code" = "200" ] \
    && grep -q '"service":"hugo-fakes"' "$body" \
    && grep -q '"status":"ok"' "$body" \
    && [ -n "$ver" ] \
    && [ -n "$commit" ] \
    && printf '%s' "$cc" | grep -qi 'no-store'; then
    emit_check "fakes-healthz" "true" "$code" "GET /_shim/fakes/healthz ok (X-Hugo-Version: ${ver}, X-Hugo-Commit: ${commit})" ""
  else
    failures=$((failures + 1))
    emit_check "fakes-healthz" "false" "$code" "GET /_shim/fakes/healthz expected 200 JSON with service=hugo-fakes, X-Hugo-Version, X-Hugo-Commit, Cache-Control: no-store (got HTTP ${code}, ver='${ver}', commit='${commit}', cc='${cc}')" "Run 'make up' and inspect 'make logs S=hugo-fakes'"
  fi
  rm -f "$hdr" "$body"
}

check_fakes_llm() {
  local hdr body code ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${BASE_URL}/fake/llm/v1/models" 2>/dev/null || true)"
  if [ -z "$code" ]; then
    code="000"
  fi
  ver="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  if [ "$code" = "200" ] \
    && grep -q '"object":"list"' "$body" \
    && grep -q '"fake-fast"' "$body" \
    && grep -q '"fake-smart"' "$body"; then
    local detail="GET /fake/llm/v1/models returned fake-fast and fake-smart"
    if [ -n "$ver" ]; then
      detail="${detail} (X-Hugo-Version: ${ver})"
    fi
    emit_check "fakes-llm" "true" "$code" "$detail" ""
  else
    failures=$((failures + 1))
    emit_check "fakes-llm" "false" "$code" "GET /fake/llm/v1/models expected 200 list with fake-fast and fake-smart (got HTTP ${code})" "Run 'make up' and inspect 'make logs S=hugo-fakes'"
  fi
  rm -f "$hdr" "$body"
}

if [ "$TARGET_ENV" = "local" ]; then
  check_fakes_healthz
fi
check_fakes_llm

[ "$failures" -eq 0 ]
