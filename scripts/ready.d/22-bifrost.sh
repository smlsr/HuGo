#!/usr/bin/env bash
# Reachability checks for hugo-bifrost (docs/spec/INFRA.md: bifrost-healthz, bifrost).
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
BASE_URL="${BASE_URL%/}"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
EXPECTED_VERSION="${EXPECTED_VERSION:-$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)}"
ENV_FILE="${HUGO_ENV_FILE:-$REPO_ROOT/config/local.env}"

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

if [ "$TARGET_ENV" != "local" ]; then
  emit_check "bifrost-healthz" "true" "skipped" "local-only /_shim/bifrost/healthz check skipped when ENV=${TARGET_ENV}" ""
  emit_check "bifrost" "true" "skipped" "local Compose Bifrost chat probe skipped when ENV=${TARGET_ENV} (probed from api pod in cloud)" ""
  exit 0
fi

CURL_ARGS=(-sS -k --max-time 5)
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

check_bifrost_healthz() {
  local hdr body code ver commit cc
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${BASE_URL}/_shim/bifrost/healthz" 2>/dev/null || true)"
  if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
    code="000"
  fi
  ver="$(awk 'tolower($0) ~ /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  commit="$(awk 'tolower($0) ~ /^x-hugo-commit:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  cc="$(awk 'tolower($0) ~ /^cache-control:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  if [ "$code" = "200" ] \
    && grep -q '"service":"hugo-bifrost"' "$body" \
    && grep -q '"status":"ok"' "$body" \
    && [ "$ver" = "$EXPECTED_VERSION" ] \
    && [ -n "$commit" ] \
    && printf '%s' "$cc" | grep -qi 'no-store'; then
    emit_check "bifrost-healthz" "true" "$code" "GET /_shim/bifrost/healthz ok (service=hugo-bifrost, X-Hugo-Version=${ver}, X-Hugo-Commit=${commit})" ""
  else
    failures=$((failures + 1))
    emit_check "bifrost-healthz" "false" "$code" "GET /_shim/bifrost/healthz expected 200 JSON with service=hugo-bifrost, status=ok, X-Hugo-Version=${EXPECTED_VERSION}, X-Hugo-Commit, Cache-Control: no-store (got HTTP ${code}, ver='${ver}', commit='${commit}', cc='${cc}')" "Run 'make up' and inspect 'make logs S=hugo-bifrost'"
  fi
  rm -f "$hdr" "$body"
}

check_bifrost_chat() {
  local project vk_header vk cid raw code body
  project="${COMPOSE_PROJECT_NAME:-}"
  if [ -z "$project" ] && [ -f "$ENV_FILE" ]; then
    project="$(awk -F= '$1 == "COMPOSE_PROJECT_NAME" { sub(/^[^=]*=/, ""); print; exit }' "$ENV_FILE")"
  fi
  project="${project:-hugo}"

  vk_header="${INFERENCE_VK_HEADER:-}"
  if [ -z "$vk_header" ] && [ -f "$ENV_FILE" ]; then
    vk_header="$(awk -F= '$1 == "INFERENCE_VK_HEADER" { sub(/^[^=]*=/, ""); print; exit }' "$ENV_FILE")"
  fi
  vk_header="${vk_header:-x-bf-vk}"

  vk="${BIFROST_LOCAL_DEV_VK:-}"
  if [ -z "$vk" ] && [ -f "$ENV_FILE" ]; then
    vk="$(awk -F= '$1 == "BIFROST_LOCAL_DEV_VK" { sub(/^[^=]*=/, ""); print; exit }' "$ENV_FILE")"
  fi

  if [ -z "$vk" ]; then
    failures=$((failures + 1))
    emit_check "bifrost" "false" "missing-vk" "BIFROST_LOCAL_DEV_VK is missing from config/local.env" "Run 'make bifrost-bootstrap' (or 'make up')"
    return 0
  fi

  cid="$(docker ps \
    --filter "label=com.docker.compose.project=${project}" \
    --filter "label=com.docker.compose.service=hugo-bifrost" \
    --filter "status=running" \
    -q | head -n1 || true)"
  if [ -z "$cid" ]; then
    failures=$((failures + 1))
    emit_check "bifrost" "false" "down" "hugo-bifrost container is not running" "Run 'make up' and inspect 'make logs S=hugo-bifrost'"
    return 0
  fi

  raw="$(printf 'header = "%s: %s"\n' "$vk_header" "$vk" | docker exec -i "$cid" curl -sS --max-time 10 \
    -X POST -K - \
    -H 'Content-Type: application/json' \
    --data-binary '{"model":"openai/fake-fast","messages":[{"role":"user","content":"hello"}]}' \
    -w '\n%{http_code}' \
    http://127.0.0.1:8080/v1/chat/completions 2>/dev/null || true)"
  code="$(printf '%s\n' "$raw" | tail -n1)"
  body="$(printf '%s\n' "$raw" | sed '$d')"
  if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
    code="000"
  fi

  if [ "$code" = "200" ] && printf '%s' "$body" | grep -q 'Hello from HUGO fake LLM.'; then
    emit_check "bifrost" "true" "$code" "POST /v1/chat/completions with local-dev virtual key returned fake LLM scripted reply" ""
  else
    failures=$((failures + 1))
    emit_check "bifrost" "false" "$code" "POST /v1/chat/completions expected 200 with scripted fake LLM reply (got HTTP ${code})" "Run 'make up' and 'make bifrost-bootstrap'; inspect 'make logs S=hugo-bifrost' and 'make logs S=hugo-fakes'"
  fi
}

check_bifrost_healthz
check_bifrost_chat

[ "$failures" -eq 0 ]
