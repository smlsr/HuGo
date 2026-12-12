#!/usr/bin/env bash
# Reachability checks for cloud public edge (INF-TF-EDGE, docs/spec/INFRA.md):
#   - Auto-discovers edge_domain, edge_hosts, edge_certificate_name, PROJECT_ID, and
#     impersonate_service_account from deploy/terraform/envs/<env>/ (backend.hcl +
#     `terraform output -json`) so `make ready ENV=dev` needs zero manual exports.
#   - Verifies Certificate Manager certificate state BEFORE probing HTTPS:
#       * Non-zero `gcloud` exit (PERMISSION_DENIED, NOT_FOUND, auth/project error)
#         fails explicitly with redacted diagnostics instead of masking as PROVISIONING.
#       * Non-ACTIVE certificate state (PROVISIONING / AUTHORIZING / PENDING) or TLS
#         handshake propagation errors fail with `certificate provisioning` + retry hint (AC-2).
#   - Probes public hosts app.<domain>, api.<domain>, and otlp.<domain> across every
#     external reachability path, checking expected HTTP status (accepting 501 on
#     G0-GATE planned routes alongside 401/101) and stamped `X-Hugo-Version` (AC-1).
#   - Skips cleanly (ok: true, status: skipped, exit 0) on ENV=local unless an
#     explicit cloud edge target is provided.
#
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_OUTPUTS_FILE="${EDGE_TF_OUTPUTS_JSON:-}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --tf-outputs)
      if [ "$#" -lt 2 ]; then
        echo "usage: 50-edge.sh [--tf-outputs <json-file>]" >&2
        exit 2
      fi
      TF_OUTPUTS_FILE="$2"
      shift 2
      ;;
    --tf-outputs=*)
      TF_OUTPUTS_FILE="${1#--tf-outputs=}"
      shift
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"

json_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | tr '\n' ' '
}

redact_diagnostic() {
  printf '%s' "$1" \
    | tr '\r\n' '  ' \
    | sed -E \
      -e 's/Bearer[[:space:]]+[A-Za-z0-9._~+\/-]+=*/Bearer [REDACTED]/g' \
      -e 's/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/[REDACTED_EMAIL]/g' \
      -e 's/[[:space:]]+/ /g' \
      -e 's/^[[:space:]]+//; s/[[:space:]]+$//'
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

# Local compose stack uses local Caddy ingress (https://hugo.localtest.me); skip unless
# an explicit cloud edge domain, host URL, or Terraform outputs file is provided.
if [ "$TARGET_ENV" = "local" ] \
  && [ -z "${EDGE_BASE_DOMAIN:-}" ] \
  && [ -z "${EDGE_APP_URL:-}" ] \
  && [ -z "${EDGE_API_URL:-}" ] \
  && [ -z "${EDGE_OTLP_URL:-}" ] \
  && [ -z "$TF_OUTPUTS_FILE" ]; then
  emit_check "edge" "true" "skipped" "cloud edge checks skipped for ENV=local (local stack uses Caddy ingress)" ""
  exit 0
fi

TF_ENVS_DIR="${TF_ENVS_DIR:-${ROOT_DIR}/deploy/terraform/envs}"
TF_ENV_DIR="${TF_ENVS_DIR}/${TARGET_ENV}"
TF_BIN="${TERRAFORM_BIN:-${TF_BIN:-terraform}}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
TIMEOUT_SEC="${EDGE_TIMEOUT_SEC:-10}"
EXPECTED_VERSION="${EXPECTED_VERSION:-${EDGE_EXPECTED_VERSION:-${HUGO_EXPECTED_VERSION:-}}}"

# Resolve PROJECT_ID and IMPERSONATE_SA from env vars, backend.hcl, and terraform.tfvars.
PROJECT_ID="${PROJECT:-${PROJECT_ID:-${GOOGLE_CLOUD_PROJECT:-${CLOUDSDK_CORE_PROJECT:-}}}}"
IMPERSONATE_SA="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-${IMPERSONATE_SA:-}}}"

BACKEND_HCL="${TF_ENV_DIR}/backend.hcl"
if [ -r "$BACKEND_HCL" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      if [ -z "$IMPERSONATE_SA" ]; then
        IMPERSONATE_SA="${BASH_REMATCH[1]}"
      fi
      if [ -z "$PROJECT_ID" ] && [[ "${BASH_REMATCH[1]}" =~ @([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
        PROJECT_ID="${BASH_REMATCH[1]}"
      fi
    elif [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      if [ -z "$PROJECT_ID" ] && [[ "${BASH_REMATCH[1]}" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
        PROJECT_ID="${BASH_REMATCH[1]}"
      fi
    fi
  done < "$BACKEND_HCL"
fi

TFVARS_FILE="${TF_ENV_DIR}/terraform.tfvars"
if [ -z "$PROJECT_ID" ] && [ -r "$TFVARS_FILE" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*project_id[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      PROJECT_ID="${BASH_REMATCH[1]}"
      break
    fi
  done < "$TFVARS_FILE"
fi

# Auto-discover edge outputs from Terraform (`output -json` or injected `--tf-outputs`) when
# any of domain, host URLs, certificate name, or project_id is unset.
TF_PROJECT_ID=""
TF_DOMAIN=""
TF_APP_HOST=""
TF_API_HOST=""
TF_OTLP_HOST=""
TF_CERT_NAME=""

load_tf_outputs() {
  local raw_json=""
  if [ -n "$TF_OUTPUTS_FILE" ]; then
    if [ -r "$TF_OUTPUTS_FILE" ]; then
      raw_json="$(cat "$TF_OUTPUTS_FILE")"
    fi
  elif [ -d "$TF_ENV_DIR" ] && command -v "$TF_BIN" >/dev/null 2>&1; then
    local tf_out=""
    set +e
    if [ -n "$IMPERSONATE_SA" ]; then
      tf_out="$(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$IMPERSONATE_SA" "$TF_BIN" -chdir="$TF_ENV_DIR" output -json 2>/dev/null)"
    else
      tf_out="$("$TF_BIN" -chdir="$TF_ENV_DIR" output -json 2>/dev/null)"
    fi
    if [ $? -eq 0 ] && [ -n "$tf_out" ]; then
      raw_json="$tf_out"
    fi
    set -e
  fi

  [ -n "$raw_json" ] || return 0
  command -v python3 >/dev/null 2>&1 || return 0

  local parsed=""
  parsed="$(python3 - "$raw_json" <<'PY' 2>/dev/null || true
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

proj = get_val("project_id") or ""
domain = get_val("edge_domain") or get_val("domain") or ""
hosts = get_val("edge_hosts") or get_val("hosts") or {}
if not isinstance(hosts, dict):
    hosts = {}
app_h = hosts.get("app") or get_val("app_host") or ""
api_h = hosts.get("api") or get_val("api_host") or ""
otlp_h = hosts.get("otlp") or get_val("otlp_host") or ""
cert = get_val("edge_certificate_name") or get_val("certificate_name") or ""

for v in (proj, domain, app_h, api_h, otlp_h, cert):
    print(v if isinstance(v, str) else "")
PY
)"
  if [ -n "$parsed" ]; then
    {
      IFS= read -r TF_PROJECT_ID || true
      IFS= read -r TF_DOMAIN || true
      IFS= read -r TF_APP_HOST || true
      IFS= read -r TF_API_HOST || true
      IFS= read -r TF_OTLP_HOST || true
      IFS= read -r TF_CERT_NAME || true
    } <<< "$parsed"
  fi
}

if [ -n "$TF_OUTPUTS_FILE" ] \
  || [ -z "$PROJECT_ID" ] \
  || [ -z "${EDGE_CERT_NAME:-}" ] \
  || { [ -z "${EDGE_BASE_DOMAIN:-}" ] && { [ -z "${EDGE_APP_URL:-}" ] || [ -z "${EDGE_API_URL:-}" ] || [ -z "${EDGE_OTLP_URL:-}" ]; }; }; then
  load_tf_outputs
fi

if [ -z "$PROJECT_ID" ] && [ -n "$TF_PROJECT_ID" ]; then
  PROJECT_ID="$TF_PROJECT_ID"
fi

CERT_NAME="${EDGE_CERT_NAME:-${TF_CERT_NAME:-hugo-${TARGET_ENV}-edge-cert}}"

describe_cmd="gcloud certificate-manager certificates describe ${CERT_NAME} --location=global"
if [ -n "$PROJECT_ID" ]; then
  describe_cmd="${describe_cmd} --project=${PROJECT_ID}"
fi
RETRY_HINT="Wait for Certificate Manager DNS authorization and certificate activation, check '${describe_cmd}', then retry 'make ready ENV=${TARGET_ENV}'"

# Step 1: Verify Certificate Manager state before probing HTTPS.
cert_state=""
if [ -n "${EDGE_CERT_STATE:-}" ]; then
  cert_state="$(printf '%s' "$EDGE_CERT_STATE" | tr -d '[:space:]' | tr '[:lower:]' '[:upper:]')"
else
  if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
    emit_check \
      "edge-tls" \
      "false" \
      "error" \
      "cannot verify Certificate Manager certificate ${CERT_NAME}: gcloud CLI not found" \
      "Install Google Cloud SDK or set EDGE_CERT_STATE, then retry 'make ready ENV=${TARGET_ENV}'"
    exit 1
  fi

  gcloud_args=(certificate-manager certificates describe "$CERT_NAME" --location=global --format="value(managed.state)")
  if [ -n "$PROJECT_ID" ]; then
    gcloud_args+=(--project "$PROJECT_ID")
  fi
  if [ -n "$IMPERSONATE_SA" ]; then
    gcloud_args+=("--impersonate-service-account=${IMPERSONATE_SA}")
  fi

  gcloud_stdout="$(mktemp)"
  gcloud_stderr="$(mktemp)"
  gcloud_rc=0
  set +e
  "$GCLOUD_BIN" "${gcloud_args[@]}" >"$gcloud_stdout" 2>"$gcloud_stderr"
  gcloud_rc=$?
  set -e

  if [ "$gcloud_rc" -ne 0 ]; then
    raw_err="$(cat "$gcloud_stderr")"
    [ -n "$raw_err" ] || raw_err="$(cat "$gcloud_stdout")"
    redacted_err="$(redact_diagnostic "$raw_err")"
    [ -n "$redacted_err" ] || redacted_err="no diagnostic output"
    rm -f "$gcloud_stdout" "$gcloud_stderr"
    emit_check \
      "edge-tls" \
      "false" \
      "error" \
      "gcloud certificate-manager describe failed for ${CERT_NAME} (exit ${gcloud_rc}): ${redacted_err}" \
      "Verify project (${PROJECT_ID:-unset}), installer impersonation, and Certificate Manager resource '${CERT_NAME}' via '${describe_cmd}'"
    exit 1
  fi

  cert_state="$(tr -d '[:space:]' < "$gcloud_stdout" | tr '[:lower:]' '[:upper:]')"
  rm -f "$gcloud_stdout" "$gcloud_stderr"
fi

if [ "$cert_state" != "ACTIVE" ]; then
  shown_state="${cert_state:-PROVISIONING}"
  emit_check \
    "edge-tls" \
    "false" \
    "$shown_state" \
    "certificate provisioning (state=${shown_state}) for ${CERT_NAME} — TLS is not yet active on the public edge" \
    "$RETRY_HINT"
  exit 1
fi

emit_check "edge-tls" "true" "ACTIVE" "Certificate Manager certificate ${CERT_NAME} is ACTIVE" ""

# Step 2: Resolve public edge host URLs (env override -> Terraform outputs -> error).
DOMAIN="${EDGE_BASE_DOMAIN:-${TF_DOMAIN:-}}"
APP_URL="${EDGE_APP_URL:-${TF_APP_HOST:+https://${TF_APP_HOST}}}"
API_URL="${EDGE_API_URL:-${TF_API_HOST:+https://${TF_API_HOST}}}"
OTLP_URL="${EDGE_OTLP_URL:-${TF_OTLP_HOST:+https://${TF_OTLP_HOST}}}"

[ -n "$APP_URL" ] || APP_URL="${DOMAIN:+https://app.${DOMAIN}}"
[ -n "$API_URL" ] || API_URL="${DOMAIN:+https://api.${DOMAIN}}"
[ -n "$OTLP_URL" ] || OTLP_URL="${DOMAIN:+https://otlp.${DOMAIN}}"

APP_URL="${APP_URL%/}"
API_URL="${API_URL%/}"
OTLP_URL="${OTLP_URL%/}"

if [ -z "$APP_URL" ] || [ -z "$API_URL" ] || [ -z "$OTLP_URL" ]; then
  emit_check \
    "edge-config" \
    "false" \
    "error" \
    "could not resolve public edge hosts from deploy/terraform/envs/${TARGET_ENV} outputs or EDGE_BASE_DOMAIN" \
    "Run 'make tf-apply ENV=${TARGET_ENV}' (or set EDGE_BASE_DOMAIN) and retry 'make ready ENV=${TARGET_ENV}'"
  exit 1
fi

CURL_ARGS=(-sS --max-time "$TIMEOUT_SEC")
if [ "${READY_INSECURE:-0}" = "1" ]; then
  CURL_ARGS+=(-k)
fi

extract_header() {
  local file="$1" header="$2"
  awk -v h="$header" 'BEGIN{IGNORECASE=1} tolower($0) ~ "^" tolower(h) ":" {sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$file"
}

version_valid() {
  local got="$1"
  [ -n "$got" ] || return 1
  if [ -n "$EXPECTED_VERSION" ]; then
    [ "$got" = "$EXPECTED_VERSION" ]
    return $?
  fi
  [[ "$got" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-zA-Z._-]+$ ]]
}

is_tls_curl_exit() {
  case "$1" in
    35|51|58|60|77|83|90|91) return 0 ;;
    *) return 1 ;;
  esac
}

failures=0

run_probe() {
  local hdr="$1" body="$2"
  shift 2
  PROBE_RC=0
  PROBE_CODE=""
  set +e
  PROBE_CODE="$(curl "${CURL_ARGS[@]}" "$@" -D "$hdr" -o "$body" -w '%{http_code}' 2>/dev/null)"
  PROBE_RC=$?
  set -e
  [ -n "$PROBE_CODE" ] || PROBE_CODE="000"
}

check_web_root() {
  local hdr body ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" "${APP_URL}/"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "web" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${APP_URL}/ (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif [ "$PROBE_CODE" = "200" ] && grep -q 'ui-version' "$body" && version_valid "$ver"; then
    emit_check "web" "true" "$PROBE_CODE" "GET ${APP_URL}/ ok (ui-version present, X-Hugo-Version: ${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "web" "false" "$PROBE_CODE" "GET ${APP_URL}/ expected 200 HTML with ui-version and stamped X-Hugo-Version (got HTTP ${PROBE_CODE}, X-Hugo-Version='${ver}')" "Verify Gateway hugo-edge, HTTPRoute hugo-web-route, and hugo-web pods in namespace hugo"
  fi
  rm -f "$hdr" "$body"
}

check_web_health_page() {
  local hdr body ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" "${APP_URL}/health"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "web-health-page" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${APP_URL}/health (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif [ "$PROBE_CODE" = "200" ] && version_valid "$ver"; then
    emit_check "web-health-page" "true" "$PROBE_CODE" "GET ${APP_URL}/health ok (X-Hugo-Version: ${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "web-health-page" "false" "$PROBE_CODE" "GET ${APP_URL}/health expected 200 with stamped X-Hugo-Version (got HTTP ${PROBE_CODE}, X-Hugo-Version='${ver}')" "Verify HTTPRoute hugo-web-route rule for /health and hugo-web pods"
  fi
  rm -f "$hdr" "$body"
}

check_web_healthz() {
  local hdr body ver commit cc
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" "${APP_URL}/healthz"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"
  commit="$(extract_header "$hdr" "X-Hugo-Commit")"
  cc="$(extract_header "$hdr" "Cache-Control")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "web-healthz" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${APP_URL}/healthz (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif [ "$PROBE_CODE" = "200" ] \
    && grep -q '"service"[[:space:]]*:[[:space:]]*"hugo-web"' "$body" \
    && grep -q '"status"[[:space:]]*:[[:space:]]*"ok"' "$body" \
    && version_valid "$ver" \
    && [ -n "$commit" ] \
    && printf '%s' "$cc" | grep -qi 'no-store'; then
    emit_check "web-healthz" "true" "$PROBE_CODE" "GET ${APP_URL}/healthz ok (X-Hugo-Version: ${ver}, X-Hugo-Commit: ${commit})" ""
  else
    failures=$((failures + 1))
    emit_check "web-healthz" "false" "$PROBE_CODE" "GET ${APP_URL}/healthz expected 200 JSON service=hugo-web with stamped X-Hugo-Version, X-Hugo-Commit, Cache-Control: no-store (got HTTP ${PROBE_CODE}, ver='${ver}', commit='${commit}', cc='${cc}')" "Verify HTTPRoute hugo-web-route /healthz and hugo-web deployment"
  fi
  rm -f "$hdr" "$body"
}

check_api_healthz() {
  local hdr body ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" "${API_URL}/api/v1/healthz"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "api-healthz" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${API_URL}/api/v1/healthz (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif [ "$PROBE_CODE" = "200" ] && version_valid "$ver"; then
    emit_check "api-healthz" "true" "$PROBE_CODE" "GET ${API_URL}/api/v1/healthz ok (X-Hugo-Version: ${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "api-healthz" "false" "$PROBE_CODE" "GET ${API_URL}/api/v1/healthz expected 200 with stamped X-Hugo-Version (got HTTP ${PROBE_CODE}, X-Hugo-Version='${ver}')" "Verify HTTPRoute hugo-api-route and hugo-cloud-api deployment"
  fi
  rm -f "$hdr" "$body"
}

check_api_planned() {
  local hdr body ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" "${API_URL}/api/v1/bots"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "api-planned" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${API_URL}/api/v1/bots (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif { [ "$PROBE_CODE" = "401" ] || [ "$PROBE_CODE" = "501" ]; } && version_valid "$ver"; then
    emit_check "api-planned" "true" "$PROBE_CODE" "GET ${API_URL}/api/v1/bots answered HTTP ${PROBE_CODE} (X-Hugo-Version: ${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "api-planned" "false" "$PROBE_CODE" "GET ${API_URL}/api/v1/bots expected 401 or 501 with stamped X-Hugo-Version (got HTTP ${PROBE_CODE}, X-Hugo-Version='${ver}')" "Verify hugo-cloud-api auth/planned middleware and HTTPRoute hugo-api-route /api/"
  fi
  rm -f "$hdr" "$body"
}

check_scim() {
  local hdr body ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" "${API_URL}/scim/v2/Users"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "scim" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${API_URL}/scim/v2/Users (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif { [ "$PROBE_CODE" = "401" ] || [ "$PROBE_CODE" = "501" ]; } && version_valid "$ver"; then
    emit_check "scim" "true" "$PROBE_CODE" "GET ${API_URL}/scim/v2/Users answered HTTP ${PROBE_CODE} (X-Hugo-Version: ${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "scim" "false" "$PROBE_CODE" "GET ${API_URL}/scim/v2/Users expected 401 or 501 with stamped X-Hugo-Version (got HTTP ${PROBE_CODE}, X-Hugo-Version='${ver}')" "Verify HTTPRoute hugo-api-route /scim/ and hugo-cloud-api SCIM middleware"
  fi
  rm -f "$hdr" "$body"
}

check_tunnel() {
  local hdr body ver
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" \
    --http1.1 \
    -H "Connection: Upgrade" \
    -H "Upgrade: websocket" \
    -H "Sec-WebSocket-Version: 13" \
    -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" \
    "${API_URL}/api/v1/tunnel"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "tunnel" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${API_URL}/api/v1/tunnel (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif { [ "$PROBE_CODE" = "101" ] || [ "$PROBE_CODE" = "401" ] || [ "$PROBE_CODE" = "501" ]; } && version_valid "$ver"; then
    emit_check "tunnel" "true" "$PROBE_CODE" "WebSocket probe ${API_URL}/api/v1/tunnel answered HTTP ${PROBE_CODE} (X-Hugo-Version: ${ver})" ""
  else
    failures=$((failures + 1))
    emit_check "tunnel" "false" "$PROBE_CODE" "WebSocket probe ${API_URL}/api/v1/tunnel expected 101, 401, or 501 with stamped X-Hugo-Version (got HTTP ${PROBE_CODE}, X-Hugo-Version='${ver}')" "Verify HTTPRoute hugo-hub-tunnel-route, GCPBackendPolicy hugo-cloud-hub-policy, and hugo-cloud-hub pods"
  fi
  rm -f "$hdr" "$body"
}

check_otlp() {
  local hdr body
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" \
    -X POST \
    -H "Content-Type: application/json" \
    -d '{}' \
    "${OTLP_URL}/otlp/v1/traces"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "otlp" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${OTLP_URL}/otlp/v1/traces (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif [ "$PROBE_CODE" = "200" ]; then
    emit_check "otlp" "true" "$PROBE_CODE" "POST ${OTLP_URL}/otlp/v1/traces empty batch returned 200" ""
  else
    failures=$((failures + 1))
    emit_check "otlp" "false" "$PROBE_CODE" "POST ${OTLP_URL}/otlp/v1/traces expected 200 (got HTTP ${PROBE_CODE})" "Verify HTTPRoute hugo-otlp-route and hugo-otel-collector service in namespace hugo-system"
  fi
  rm -f "$hdr" "$body"
}

check_portal_public_status() {
  local hdr body ver commit
  hdr="$(mktemp)"
  body="$(mktemp)"
  run_probe "$hdr" "$body" "${APP_URL}/api/v1/public/platform-status"
  ver="$(extract_header "$hdr" "X-Hugo-Version")"
  commit="$(extract_header "$hdr" "X-Hugo-Commit")"

  if is_tls_curl_exit "$PROBE_RC"; then
    failures=$((failures + 1))
    emit_check "portal-public-status" "false" "PROVISIONING" "certificate provisioning: TLS handshake not yet ready on ${APP_URL}/api/v1/public/platform-status (curl exit ${PROBE_RC})" "$RETRY_HINT"
  elif [ "$PROBE_CODE" = "200" ] && grep -Eq '"schemaVersion"[[:space:]]*:[[:space:]]*1([^0-9]|$)' "$body" && version_valid "$ver" && [ -n "$commit" ]; then
    emit_check "portal-public-status" "true" "$PROBE_CODE" "GET ${APP_URL}/api/v1/public/platform-status ok (X-Hugo-Version: ${ver}, X-Hugo-Commit: ${commit})" ""
  else
    failures=$((failures + 1))
    emit_check "portal-public-status" "false" "$PROBE_CODE" "GET ${APP_URL}/api/v1/public/platform-status expected 200 JSON with schemaVersion and stamped X-Hugo-Version/X-Hugo-Commit (got HTTP ${PROBE_CODE}, ver='${ver}', commit='${commit}')" "Verify HTTPRoute hugo-portal-api-route (/api/ on portal host) and hugo-cloud-api deployment"
  fi
  rm -f "$hdr" "$body"
}

check_web_root
check_web_health_page
check_web_healthz
check_portal_public_status
check_api_healthz
check_api_planned
check_scim
check_tunnel
check_otlp

[ "$failures" -eq 0 ]
