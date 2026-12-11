#!/usr/bin/env bash
# Reachability checks for hugo-cloud (INF-CLOUD-SKELETON, docs/spec/INFRA.md):
#   - /healthz and /readyz on every role (api, hub, scheduler, worker)
#   - migrations status (0 pending) on local Compose
#   - GET /api/v1/bots planned 501 (or 401 once AUTH/API-BOTS land) through ingress
#   - GET /api/v1/tunnel planned 501 (or 101/401/426 once TUN-HUB lands) through ingress
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
BASE_URL="${BASE_URL%/}"
API_BASE_URL="${HUGO_API_URL:-${BASE_URL}}"
API_BASE_URL="${API_BASE_URL%/}"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
PROJECT="${COMPOSE_PROJECT_NAME:-hugo}"
KUBE_NS="${KUBE_NAMESPACE:-hugo}"

EXPECTED_VERSION="${EXPECTED_VERSION:-}"
if [ -z "$EXPECTED_VERSION" ] && [ "$TARGET_ENV" = "local" ] && [ -x "$REPO_ROOT/scripts/buildinfo.sh" ]; then
  EXPECTED_VERSION="$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version 2>/dev/null || true)"
fi

CURL_ARGS=(-sS --max-time 5)
if [ "$TARGET_ENV" = "local" ] || [ "${READY_INSECURE:-0}" = "1" ]; then
  CURL_ARGS+=(-k)
fi

add_local_resolve() {
  local url="$1"
  local scheme rest authority host port
  scheme="${url%%://*}"
  rest="${url#*://}"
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
}

add_local_resolve "$API_BASE_URL"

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

role_url_override() {
  case "$1" in
    api) printf '%s' "${CLOUD_API_URL:-}" ;;
    hub) printf '%s' "${CLOUD_HUB_URL:-}" ;;
    scheduler) printf '%s' "${CLOUD_SCHEDULER_URL:-}" ;;
    worker) printf '%s' "${CLOUD_WORKER_URL:-}" ;;
    *) printf '' ;;
  esac
}

find_compose_container() {
  local service="$1"
  docker ps -q \
    --filter "label=com.docker.compose.project=${PROJECT}" \
    --filter "label=com.docker.compose.service=${service}" 2>/dev/null | head -n 1
}

header_value() {
  local file="$1" name="$2"
  awk -v want="$(printf '%s' "$name" | tr '[:upper:]' '[:lower:]')" '
    {
      line = $0
      gsub(/\r/, "", line)
      idx = index(line, ":")
      if (idx > 0) {
        key = tolower(substr(line, 1, idx - 1))
        if (key == want) {
          val = substr(line, idx + 1)
          sub(/^[[:space:]]+/, "", val)
          print val
          exit
        }
      }
    }
  ' "$file"
}

probe_role_via_http() {
  local role="$1" endpoint="$2" base="$3"
  local service="hugo-cloud-${role}"
  local check_id="cloud-${role}-${endpoint#/}"
  local hdr body code ver commit cc
  hdr="$(mktemp)"
  body="$(mktemp)"

  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${base%/}${endpoint}" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(header_value "$hdr" "x-hugo-version")"
  commit="$(header_value "$hdr" "x-hugo-commit")"
  cc="$(header_value "$hdr" "cache-control")"

  local ver_ok=1
  if [ -n "$EXPECTED_VERSION" ] && [ "$ver" != "$EXPECTED_VERSION" ]; then
    ver_ok=0
  fi

  if [ "$code" = "200" ] \
    && [ -n "$ver" ] \
    && [ -n "$commit" ] \
    && [ "$ver_ok" -eq 1 ] \
    && printf '%s' "$cc" | grep -qi 'no-store' \
    && grep -q "\"service\":\"${service}\"" "$body" \
    && grep -q '"status":"ok"' "$body"; then
    emit_check "$check_id" "true" "$code" "GET ${endpoint} on ${service} ok (X-Hugo-Version: ${ver}, X-Hugo-Commit: ${commit})" ""
  else
    failures=$((failures + 1))
    emit_check "$check_id" "false" "$code" "GET ${endpoint} on ${service} expected 200 JSON with service=${service}, status=ok, Cache-Control: no-store, X-Hugo-Version=${EXPECTED_VERSION:-<non-empty>} (got HTTP ${code}, ver='${ver}', commit='${commit}', cc='${cc}')" "Run 'make up' and inspect 'make logs S=${service}'"
  fi
  rm -f "$hdr" "$body"
}

probe_role_via_docker() {
  local role="$1" endpoint="$2"
  local service="hugo-cloud-${role}"
  local check_id="cloud-${role}-${endpoint#/}"
  local cid
  cid="$(find_compose_container "$service")"
  if [ -z "$cid" ]; then
    failures=$((failures + 1))
    emit_check "$check_id" "false" "missing" "container ${service} is not running in Compose project ${PROJECT}" "Run 'make up' and inspect 'make logs S=${service}'"
    return
  fi

  local probe_args=(--healthcheck --healthcheck-path "$endpoint" --expect-service "$service")
  if [ -n "$EXPECTED_VERSION" ]; then
    probe_args+=(--expect-version "$EXPECTED_VERSION")
  fi

  local out=""
  if out="$(docker exec "$cid" /usr/local/bin/hugo-cloud "${probe_args[@]}" 2>&1)"; then
    emit_check "$check_id" "true" "200" "${service} ${endpoint} healthy (${EXPECTED_VERSION:+version=${EXPECTED_VERSION}})" ""
  else
    failures=$((failures + 1))
    emit_check "$check_id" "false" "unhealthy" "${service} ${endpoint} probe failed: ${out}" "Inspect 'make logs S=${service}' and verify dependencies are healthy"
  fi
}

probe_role_via_kubectl() {
  local role="$1" endpoint="$2"
  local service="hugo-cloud-${role}"
  local check_id="cloud-${role}-${endpoint#/}"
  local raw=""
  if ! command -v kubectl >/dev/null 2>&1; then
    failures=$((failures + 1))
    emit_check "$check_id" "false" "no-kubectl" "kubectl not found to probe ${service} ${endpoint} in namespace ${KUBE_NS}" "Install kubectl and configure cluster context for ENV=${TARGET_ENV}"
    return
  fi

  if raw="$(kubectl get --raw "/api/v1/namespaces/${KUBE_NS}/services/http:${service}:8080/proxy${endpoint}" 2>&1)" \
    && printf '%s' "$raw" | grep -q "\"service\":\"${service}\"" \
    && printf '%s' "$raw" | grep -q '"status":"ok"'; then
    emit_check "$check_id" "true" "200" "kubectl proxy ${service} ${endpoint} ok" ""
  else
    failures=$((failures + 1))
    emit_check "$check_id" "false" "error" "kubectl proxy ${service} ${endpoint} failed: ${raw}" "Check pods and logs: kubectl -n ${KUBE_NS} logs deploy/${service}"
  fi
}

check_role_probes() {
  local role="$1"
  local url_override
  url_override="$(role_url_override "$role")"

  for endpoint in /healthz /readyz; do
    if [ -n "$url_override" ]; then
      probe_role_via_http "$role" "$endpoint" "$url_override"
    elif [ "$TARGET_ENV" = "local" ]; then
      probe_role_via_docker "$role" "$endpoint"
    else
      probe_role_via_kubectl "$role" "$endpoint"
    fi
  done
}

check_migrations_local() {
  if [ "$TARGET_ENV" != "local" ] || [ -n "${CLOUD_API_URL:-}" ] || [ "${CLOUD_SKIP_MIGRATION_CHECK:-0}" = "1" ]; then
    return 0
  fi

  local cid
  cid="$(find_compose_container "hugo-cloud-api")"
  if [ -z "$cid" ]; then
    failures=$((failures + 1))
    emit_check "migrations" "false" "missing" "hugo-cloud-api container not running to check migration status" "Run 'make up' and inspect 'make logs S=hugo-cloud-migrate'"
    return
  fi

  local out=""
  if out="$(docker exec "$cid" /usr/local/bin/hugo-cloud migrate status 2>&1)" && printf '%s' "$out" | grep -q '0 pending'; then
    emit_check "migrations" "true" "0-pending" "hugo-cloud migrate status reports 0 pending migrations" ""
  else
    failures=$((failures + 1))
    emit_check "migrations" "false" "pending" "hugo-cloud migrate status failed or has pending migrations: ${out}" "Run 'make migrate' or inspect 'make logs S=hugo-cloud-migrate'"
  fi
}

check_api_planned() {
  local hdr body code ver ct
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${API_BASE_URL}/api/v1/bots" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(header_value "$hdr" "x-hugo-version")"
  ct="$(header_value "$hdr" "content-type")"

  if [ "$code" = "501" ] \
    && [ -n "$ver" ] \
    && printf '%s' "$ct" | grep -qi 'application/problem+json' \
    && grep -q '"code":"not_implemented"' "$body" \
    && grep -q '"x-ticket":"API-BOTS"' "$body"; then
    emit_check "api-planned" "true" "$code" "GET /api/v1/bots returned 501 application/problem+json (not_implemented, x-ticket=API-BOTS, X-Hugo-Version=${ver})" ""
  elif [ "$code" = "401" ] && [ -n "$ver" ]; then
    emit_check "api-planned" "true" "$code" "GET /api/v1/bots returned 401 auth challenge (X-Hugo-Version=${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "api-planned" "false" "$code" "GET ${API_BASE_URL}/api/v1/bots expected 501 application/problem+json (not_implemented, API-BOTS) or 401 with X-Hugo-Version (got HTTP ${code}, ct='${ct}', ver='${ver}')" "Run 'make up' and inspect 'make logs S=hugo-cloud-api' and 'make logs S=caddy'"
  fi
  rm -f "$hdr" "$body"
}

check_hub_tunnel() {
  local hdr body code ver ct
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${API_BASE_URL}/api/v1/tunnel" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(header_value "$hdr" "x-hugo-version")"
  ct="$(header_value "$hdr" "content-type")"

  if [ "$code" = "501" ] \
    && [ -n "$ver" ] \
    && printf '%s' "$ct" | grep -qi 'application/problem+json' \
    && grep -q '"code":"not_implemented"' "$body" \
    && grep -q '"x-ticket":"TUN-HUB"' "$body"; then
    emit_check "hub-tunnel" "true" "$code" "GET /api/v1/tunnel returned 501 application/problem+json (not_implemented, x-ticket=TUN-HUB, X-Hugo-Version=${ver})" ""
  elif { [ "$code" = "401" ] || [ "$code" = "426" ] || [ "$code" = "101" ]; } && [ -n "$ver" ]; then
    emit_check "hub-tunnel" "true" "$code" "GET /api/v1/tunnel reachable on hugo-cloud-hub (HTTP ${code}, X-Hugo-Version=${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "hub-tunnel" "false" "$code" "GET ${API_BASE_URL}/api/v1/tunnel expected 501 application/problem+json (not_implemented, TUN-HUB) or 101/401/426 with X-Hugo-Version (got HTTP ${code}, ct='${ct}', ver='${ver}')" "Run 'make up' and inspect 'make logs S=hugo-cloud-hub' and 'make logs S=caddy'"
  fi
  rm -f "$hdr" "$body"
}

for role in api hub scheduler worker; do
  check_role_probes "$role"
done

check_migrations_local
check_api_planned
check_hub_tunnel

[ "$failures" -eq 0 ]
