#!/usr/bin/env bash
# Reachability checks for hugo-cloud (INF-CLOUD-SKELETON, docs/spec/INFRA.md):
#   - /healthz and /readyz on every role (api, hub, scheduler, worker)
#   - migrations status (0 pending) on local Compose
#   - GET /api/v1/bots planned 501 (or 401 once AUTH/API-BOTS land) through API ingress
#   - GET /api/v1/tunnel planned 501 (or 101/400/401/426 once TUN-HUB lands) through API ingress
#   - every probe requires X-Hugo-Version (or the kubectl /healthz and /readyz "version") to
#     equal EXPECTED_VERSION, else HUGO_EXPECTED_VERSION, else scripts/buildinfo.sh --version;
#     with none of them available the script fails closed
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
PROJECT="${COMPOSE_PROJECT_NAME:-hugo}"
KUBE_NS="${KUBE_NAMESPACE:-hugo}"

TF_ENVS_DIR="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}"
TF_ENV_DIR="${TF_ENVS_DIR}/${TARGET_ENV}"
TF_BIN="${TERRAFORM_BIN:-${TF_BIN:-terraform}}"
TF_OUTPUTS_FILE="${EDGE_TF_OUTPUTS_JSON:-}"
ENV_CONFIG_FILE="${CLOUD_ENV_CONFIG:-${REPO_ROOT}/config/env/${TARGET_ENV}.yaml}"

normalize_https_url() {
  local raw="$1"
  raw="$(printf '%s' "$raw" | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')"
  if [ -z "$raw" ]; then
    printf ''
    return 0
  fi
  case "$raw" in
    http://*|https://*) printf '%s' "${raw%/}" ;;
    *) printf 'https://%s' "${raw%/}" ;;
  esac
}

# NO_IMPERSONATE=1|true|yes, or an impersonation account of none|false|0|-,
# runs Terraform with the caller's own credentials (WIF without
# self-impersonation): no impersonation variable is exported and backend.hcl's
# impersonate_service_account is not read.
is_impersonation_sentinel() {
  case "$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')" in
    none|false|0|-) return 0 ;;
    *) return 1 ;;
  esac
}

impersonation_disabled() {
  case "$(printf '%s' "${NO_IMPERSONATE:-}" | tr '[:upper:]' '[:lower:]')" in
    1|true|yes) return 0 ;;
  esac
  local var
  for var in GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT IMPERSONATE_SA; do
    if [ -n "${!var:-}" ] && is_impersonation_sentinel "${!var}"; then
      return 0
    fi
  done
  return 1
}

discover_cloud_api_from_tf() {
  local raw_json=""
  if [ -n "$TF_OUTPUTS_FILE" ] && [ -r "$TF_OUTPUTS_FILE" ]; then
    raw_json="$(cat "$TF_OUTPUTS_FILE")"
  elif [ -d "$TF_ENV_DIR" ] && command -v "$TF_BIN" >/dev/null 2>&1; then
    local impersonate_sa="" no_impersonate=0
    if impersonation_disabled; then
      no_impersonate=1
    else
      impersonate_sa="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-${IMPERSONATE_SA:-}}}"
    fi
    local backend_hcl="${TF_ENV_DIR}/backend.hcl"
    if [ "$no_impersonate" -eq 0 ] && [ -z "$impersonate_sa" ] && [ -r "$backend_hcl" ]; then
      while IFS= read -r line || [ -n "$line" ]; do
        line="${line%$'\r'}"
        if [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
          impersonate_sa="${BASH_REMATCH[1]}"
          break
        fi
      done < "$backend_hcl"
    fi

    local tf_out=""
    set +e
    if [ "$no_impersonate" -eq 1 ]; then
      tf_out="$(env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
        "$TF_BIN" -chdir="$TF_ENV_DIR" output -json 2>/dev/null)"
    elif [ -n "$impersonate_sa" ]; then
      tf_out="$(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$impersonate_sa" "$TF_BIN" -chdir="$TF_ENV_DIR" output -json 2>/dev/null)"
    else
      tf_out="$("$TF_BIN" -chdir="$TF_ENV_DIR" output -json 2>/dev/null)"
    fi
    local rc=$?
    set -e
    if [ "$rc" -eq 0 ] && [ -n "$tf_out" ]; then
      raw_json="$tf_out"
    fi
  fi

  [ -n "$raw_json" ] || return 0
  command -v python3 >/dev/null 2>&1 || return 0

  python3 - "$raw_json" <<'PY' 2>/dev/null || true
import json, sys

try:
    data = json.loads(sys.argv[1])
except Exception:
    sys.exit(0)
if not isinstance(data, dict):
    sys.exit(0)

def get_val(key):
    entry = data.get(key)
    if isinstance(entry, dict) and "value" in entry:
        return entry["value"]
    return entry

hosts = get_val("edge_hosts") or get_val("hosts") or {}
api_host = ""
if isinstance(hosts, dict):
    api_host = hosts.get("api") or ""
if not api_host:
    api_host = get_val("api_host") or ""
if not api_host:
    domain = get_val("edge_domain") or get_val("domain") or ""
    if isinstance(domain, str) and domain.strip():
        api_host = "api." + domain.strip()
if isinstance(api_host, str) and api_host.strip():
    print(api_host.strip())
PY
}

discover_cloud_api_from_env_yaml() {
  [ -r "$ENV_CONFIG_FILE" ] || return 0
  command -v python3 >/dev/null 2>&1 || return 0

  python3 - "$ENV_CONFIG_FILE" <<'PY' 2>/dev/null || true
import re, sys

path = sys.argv[1]
try:
    with open(path, "r", encoding="utf-8") as fh:
        text = fh.read()
except Exception:
    sys.exit(0)

def extract_from_dict(doc):
    if not isinstance(doc, dict):
        return ""
    edge = doc.get("edge")
    if isinstance(edge, dict):
        hosts = edge.get("hosts")
        if isinstance(hosts, dict):
            api = hosts.get("api")
            if isinstance(api, str) and api.strip():
                return api.strip()
        domain = edge.get("domain")
        if isinstance(domain, str) and domain.strip():
            return "https://api." + domain.strip()
    return ""

try:
    import yaml  # type: ignore
    res = extract_from_dict(yaml.safe_load(text))
    if res:
        print(res)
        sys.exit(0)
except Exception:
    pass

# Zero-dependency fallback parser for edge.hosts.api / edge.domain.
stack = []
api_val = ""
domain_val = ""
for raw_line in text.splitlines():
    stripped = raw_line.split("#", 1)[0].rstrip()
    if not stripped.strip():
        continue
    indent = len(raw_line) - len(raw_line.lstrip(" "))
    m = re.match(r"^\s*([A-Za-z0-9_.-]+)\s*:\s*(.*)$", stripped)
    if not m:
        continue
    key = m.group(1)
    val = m.group(2).strip().strip('"').strip("'")
    while stack and stack[-1][0] >= indent:
        stack.pop()
    path_keys = [k for _, k in stack] + [key]
    if val == "":
        stack.append((indent, key))
    else:
        if path_keys == ["edge", "hosts", "api"]:
            api_val = val
        elif path_keys == ["edge", "domain"]:
            domain_val = val

if api_val:
    print(api_val)
elif domain_val:
    print("https://api." + domain_val)
PY
}

resolve_api_base_url() {
  if [ "$TARGET_ENV" = "local" ]; then
    local base="${HUGO_BASE_URL:-https://hugo.localtest.me}"
    normalize_https_url "${HUGO_API_URL:-${HUGO_API_BASE_URL:-${base}}}"
    return 0
  fi

  # Cloud mode: NEVER fall back to https://hugo.localtest.me or web HUGO_BASE_URL.
  local candidate=""
  for val in "${HUGO_API_URL:-}" "${HUGO_API_BASE_URL:-}" "${EDGE_API_URL:-}"; do
    if [ -n "$val" ]; then
      candidate="$val"
      break
    fi
  done
  if [ -z "$candidate" ]; then
    candidate="$(discover_cloud_api_from_tf)"
  fi
  if [ -z "$candidate" ]; then
    candidate="$(discover_cloud_api_from_env_yaml)"
  fi
  normalize_https_url "$candidate"
}

API_BASE_URL="$(resolve_api_base_url)"

EXPECTED_VERSION="${EXPECTED_VERSION:-${HUGO_EXPECTED_VERSION:-}}"
if [ -z "$EXPECTED_VERSION" ] && [ -f "$REPO_ROOT/scripts/buildinfo.sh" ]; then
  EXPECTED_VERSION="$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version 2>/dev/null || true)"
fi

version_matches() {
  local ver="$1"
  [ -n "$ver" ] && [ -n "$EXPECTED_VERSION" ] && [ "$ver" = "$EXPECTED_VERSION" ]
}

CURL_ARGS=(-sS --max-time 5)
if [ "$TARGET_ENV" = "local" ] || [ "${READY_INSECURE:-0}" = "1" ]; then
  CURL_ARGS+=(-k)
fi

add_local_resolve() {
  local url="$1"
  [ -n "$url" ] || return 0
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

failures=0

if [ -z "$EXPECTED_VERSION" ]; then
  emit_check "cloud-expected-version" "false" "unknown" "EXPECTED_VERSION, HUGO_EXPECTED_VERSION and scripts/buildinfo.sh --version are all empty; refusing to probe without a version to verify" "Set EXPECTED_VERSION (or HUGO_EXPECTED_VERSION) to the deployed version, or fix scripts/buildinfo.sh"
  exit 1
fi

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

  if [ "$code" = "200" ] \
    && version_matches "$ver" \
    && [ -n "$commit" ] \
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

  local version_ok=1
  if raw="$(kubectl get --raw "/api/v1/namespaces/${KUBE_NS}/services/http:${service}:8080/proxy${endpoint}" 2>&1)" \
    && printf '%s' "$raw" | grep -q "\"service\":\"${service}\"" \
    && printf '%s' "$raw" | grep -q '"status":"ok"'; then
    if ! printf '%s' "$raw" | grep -qF "\"version\":\"${EXPECTED_VERSION}\""; then
      version_ok=0
    fi
  else
    version_ok=-1
  fi
  if [ "$version_ok" -eq 1 ]; then
    emit_check "$check_id" "true" "200" "kubectl proxy ${service} ${endpoint} ok${EXPECTED_VERSION:+ (version=${EXPECTED_VERSION})}" ""
  elif [ "$version_ok" -eq 0 ]; then
    failures=$((failures + 1))
    emit_check "$check_id" "false" "version-mismatch" "kubectl proxy ${service} ${endpoint} did not report version ${EXPECTED_VERSION}: ${raw}" "Deploy the expected release or set EXPECTED_VERSION / HUGO_EXPECTED_VERSION to the deployed version"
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
  if out="$(docker exec "$cid" /usr/local/bin/hugo-cloud migrate status 2>&1)" && printf '%s' "$out" | grep -Eq '(^|[^0-9])0 pending'; then
    emit_check "migrations" "true" "0-pending" "hugo-cloud migrate status reports 0 pending migrations" ""
  else
    failures=$((failures + 1))
    emit_check "migrations" "false" "pending" "hugo-cloud migrate status failed or has pending migrations: ${out}" "Run 'make migrate' or inspect 'make logs S=hugo-cloud-migrate'"
  fi
}

check_api_planned() {
  if [ -z "$API_BASE_URL" ]; then
    failures=$((failures + 1))
    emit_check "api-planned" "false" "unconfigured" "unable to resolve cloud API ingress URL for ENV=${TARGET_ENV} (never falls back to web HUGO_BASE_URL or hugo.localtest.me)" "Set HUGO_API_URL, HUGO_API_BASE_URL, or EDGE_API_URL, apply Terraform edge outputs, or configure edge.hosts.api / edge.domain in config/env/${TARGET_ENV}.yaml"
    return 0
  fi

  local hdr body code ver ct
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${API_BASE_URL}/api/v1/bots" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(header_value "$hdr" "x-hugo-version")"
  ct="$(header_value "$hdr" "content-type")"

  if [ "$code" = "501" ] \
    && version_matches "$ver" \
    && printf '%s' "$ct" | grep -qi 'application/problem+json' \
    && grep -q '"code":"not_implemented"' "$body" \
    && grep -q '"x-ticket":"API-BOTS"' "$body"; then
    emit_check "api-planned" "true" "$code" "GET ${API_BASE_URL}/api/v1/bots returned 501 application/problem+json (not_implemented, x-ticket=API-BOTS, X-Hugo-Version=${ver})" ""
  elif [ "$code" = "501" ] && version_matches "$ver"; then
    emit_check "api-planned" "true" "$code" "GET ${API_BASE_URL}/api/v1/bots returned 501 unimplemented cloud fallback (X-Hugo-Version=${ver})" ""
  elif [ "$code" = "401" ] && version_matches "$ver"; then
    emit_check "api-planned" "true" "$code" "GET ${API_BASE_URL}/api/v1/bots returned 401 auth challenge (X-Hugo-Version=${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "api-planned" "false" "$code" "GET ${API_BASE_URL}/api/v1/bots expected 501 or 401 with X-Hugo-Version=${EXPECTED_VERSION:-<non-empty>} (got HTTP ${code}, ct='${ct}', ver='${ver}')" "Verify API ingress routing and inspect hugo-cloud-api logs"
  fi
  rm -f "$hdr" "$body"
}

check_hub_tunnel() {
  if [ -z "$API_BASE_URL" ]; then
    failures=$((failures + 1))
    emit_check "hub-tunnel" "false" "unconfigured" "unable to resolve cloud API ingress URL for ENV=${TARGET_ENV} (never falls back to web HUGO_BASE_URL or hugo.localtest.me)" "Set HUGO_API_URL, HUGO_API_BASE_URL, or EDGE_API_URL, apply Terraform edge outputs, or configure edge.hosts.api / edge.domain in config/env/${TARGET_ENV}.yaml"
    return 0
  fi

  local hdr body code ver ct
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${API_BASE_URL}/api/v1/tunnel" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(header_value "$hdr" "x-hugo-version")"
  ct="$(header_value "$hdr" "content-type")"

  if [ "$code" = "501" ] \
    && version_matches "$ver" \
    && printf '%s' "$ct" | grep -qi 'application/problem+json' \
    && grep -q '"code":"not_implemented"' "$body" \
    && grep -q '"x-ticket":"TUN-HUB"' "$body"; then
    emit_check "hub-tunnel" "true" "$code" "GET ${API_BASE_URL}/api/v1/tunnel returned 501 application/problem+json (not_implemented, x-ticket=TUN-HUB, X-Hugo-Version=${ver})" ""
  elif { [ "$code" = "400" ] || [ "$code" = "401" ] || [ "$code" = "426" ] || [ "$code" = "101" ]; } && version_matches "$ver"; then
    emit_check "hub-tunnel" "true" "$code" "GET ${API_BASE_URL}/api/v1/tunnel reachable on hugo-cloud-hub (HTTP ${code}, X-Hugo-Version=${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "hub-tunnel" "false" "$code" "GET ${API_BASE_URL}/api/v1/tunnel expected 501 application/problem+json (not_implemented, TUN-HUB) or 101/400/401/426 with X-Hugo-Version=${EXPECTED_VERSION:-<non-empty>} (got HTTP ${code}, ct='${ct}', ver='${ver}')" "Verify hub tunnel ingress routing and inspect hugo-cloud-hub logs"
  fi
  rm -f "$hdr" "$body"
}

check_public_platform_status() {
  if [ -z "$API_BASE_URL" ]; then
    failures=$((failures + 1))
    emit_check "public-platform-status" "false" "unconfigured" "unable to resolve cloud API ingress URL for ENV=${TARGET_ENV} (never falls back to web HUGO_BASE_URL or hugo.localtest.me)" "Set HUGO_API_URL, HUGO_API_BASE_URL, or EDGE_API_URL, apply Terraform edge outputs, or configure edge.hosts.api / edge.domain in config/env/${TARGET_ENV}.yaml"
    return 0
  fi

  local hdr body code ver commit
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "${API_BASE_URL}/api/v1/public/platform-status" 2>/dev/null || true)"
  [ -n "$code" ] || code="000"
  ver="$(header_value "$hdr" "x-hugo-version")"
  commit="$(header_value "$hdr" "x-hugo-commit")"

  if [ "$code" = "200" ] \
    && version_matches "$ver" \
    && [ -n "$commit" ] \
    && grep -Eq '"schemaVersion"[[:space:]]*:[[:space:]]*1([^0-9]|$)' "$body"; then
    emit_check "public-platform-status" "true" "$code" "GET ${API_BASE_URL}/api/v1/public/platform-status ok (schemaVersion=1, X-Hugo-Version=${ver}, X-Hugo-Commit=${commit})" ""
  else
    failures=$((failures + 1))
    emit_check "public-platform-status" "false" "$code" "GET ${API_BASE_URL}/api/v1/public/platform-status expected 200 JSON with schemaVersion=1, X-Hugo-Version=${EXPECTED_VERSION:-<non-empty>}, X-Hugo-Commit (got HTTP ${code}, ver='${ver}', commit='${commit}')" "Verify hugo-cloud-api public platform-status route and API ingress routing"
  fi
  rm -f "$hdr" "$body"
}

for role in api hub scheduler worker; do
  check_role_probes "$role"
done

check_migrations_local
check_api_planned
check_public_platform_status
check_hub_tunnel

[ "$failures" -eq 0 ]
