#!/usr/bin/env bash
# Cloud reachability and observability checks for hugo-otel-collector (docs/spec/INFRA.md, OBSERVABILITY.md).
# When ENV=local, emits skipped ok=true entries so local `make ready` stays green.
# When ENV!=local, checks:
#   1. otel-cloud-collector: hugo-otel-collector /healthz reachable with expected X-Hugo-Version / version.
#   2. otel-alert-policy: Cloud Monitoring drift alert policy on hugo.fleet.version_match is present & enabled.
# Emits one JSON check object per line conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ENV="${ENV:-${HUGO_ENV:-local}}"
OTEL_NAMESPACE="${HUGO_OTEL_NAMESPACE:-hugo-system}"
OTEL_SERVICE="${HUGO_OTEL_SERVICE:-hugo-otel-collector}"
EXPECTED_VERSION="${EXPECTED_VERSION:-$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)}"
EXPECTED_ALERT_NAME="${OTEL_ALERT_DISPLAY_NAME:-HUGO (${TARGET_ENV}) Fleet Version Drift}"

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

if [ "$TARGET_ENV" = "local" ]; then
  emit_check "otel-cloud-collector" "true" "skipped" "cloud otel-collector check skipped when ENV=local" ""
  emit_check "otel-alert-policy" "true" "skipped" "cloud monitoring alert-policy check skipped when ENV=local" ""
  exit 0
fi

failures=0

check_cloud_collector() {
  local fix_hint="Run 'make deploy ENV=${TARGET_ENV} REL=${EXPECTED_VERSION}' and verify 'kubectl -n ${OTEL_NAMESPACE} get pods -l app.kubernetes.io/name=${OTEL_SERVICE}'"

  if [ -n "${HUGO_OTEL_HEALTHZ_URL:-}" ]; then
    local url hdr body code ver commit cc
    url="${HUGO_OTEL_HEALTHZ_URL}"
    hdr="$(mktemp)"
    body="$(mktemp)"
    code="$(curl -sS --max-time 5 -D "$hdr" -o "$body" -w '%{http_code}' "$url" 2>/dev/null || true)"
    [ -n "$code" ] || code="000"
    ver="$(awk 'tolower($0) ~ /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
    commit="$(awk 'tolower($0) ~ /^x-hugo-commit:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
    cc="$(awk 'tolower($0) ~ /^cache-control:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

    local body_ok="false"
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
      && [ "$ver" = "$EXPECTED_VERSION" ] \
      && [ -n "$commit" ] \
      && printf '%s' "$cc" | grep -qi 'no-store' \
      && [ "$body_ok" = "true" ]; then
      emit_check "otel-cloud-collector" "true" "$code" "GET ${url} returned 200 with service=hugo-otel-collector and X-Hugo-Version=${ver}" ""
    else
      failures=$((failures + 1))
      emit_check "otel-cloud-collector" "false" "$code" "GET ${url} expected 200 JSON with service=hugo-otel-collector, status=ok, X-Hugo-Version=${EXPECTED_VERSION} (got HTTP ${code}, ver='${ver}', commit='${commit}', cc='${cc}')" "$fix_hint"
    fi
    rm -f "$hdr" "$body"
    return 0
  fi

  if ! command -v kubectl >/dev/null 2>&1; then
    failures=$((failures + 1))
    emit_check "otel-cloud-collector" "false" "missing-tool" "kubectl not found on PATH and HUGO_OTEL_HEALTHZ_URL is unset" "Install kubectl and configure GKE credentials via 'gcloud container clusters get-credentials' or set HUGO_OTEL_HEALTHZ_URL"
    return 0
  fi

  local ready_replicas body body_ok
  ready_replicas="$(kubectl -n "$OTEL_NAMESPACE" get deployment "$OTEL_SERVICE" -o jsonpath='{.status.readyReplicas}' 2>/dev/null || true)"
  body="$(kubectl get --raw "/api/v1/namespaces/${OTEL_NAMESPACE}/services/http:${OTEL_SERVICE}:8080/proxy/healthz" 2>/dev/null || true)"
  body_ok="$(EXPECTED_VERSION="$EXPECTED_VERSION" python3 - "$body" <<'PY'
import json, os, sys
try:
    data = json.loads(sys.argv[1])
    if (
        isinstance(data, dict)
        and data.get("service") == "hugo-otel-collector"
        and data.get("status") == "ok"
        and data.get("version") == os.environ["EXPECTED_VERSION"]
    ):
        print("true")
    else:
        print("false")
except Exception:
    print("false")
PY
  )"

  if [ -n "$ready_replicas" ] \
    && [ "$ready_replicas" -ge 1 ] 2>/dev/null \
    && [ "$body_ok" = "true" ]; then
    emit_check "otel-cloud-collector" "true" "200" "GKE ${OTEL_NAMESPACE}/${OTEL_SERVICE} has ${ready_replicas} ready replica(s) and /healthz reports version=${EXPECTED_VERSION}" ""
  else
    failures=$((failures + 1))
    emit_check "otel-cloud-collector" "false" "unhealthy" "GKE ${OTEL_NAMESPACE}/${OTEL_SERVICE} check failed (readyReplicas='${ready_replicas}', expected version='${EXPECTED_VERSION}')" "$fix_hint"
  fi
}

resolve_gcp_context() {
  local tf_envs_dir="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}"
  local tf_env_dir="${tf_envs_dir}/${TARGET_ENV}"
  local backend_file="${tf_env_dir}/backend.hcl"
  local project="${PROJECT:-${GOOGLE_CLOUD_PROJECT:-${GCP_PROJECT_ID:-${PROJECT_ID:-}}}}"
  local impersonate_sa="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-${IMPERSONATE_SA:-}}"

  if [ -r "$backend_file" ]; then
    local line bucket_val
    while IFS= read -r line || [ -n "$line" ]; do
      line="${line%$'\r'}"
      if [ -z "$impersonate_sa" ] && [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
        impersonate_sa="${BASH_REMATCH[1]}"
      elif [ -z "$project" ] && [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
        bucket_val="${BASH_REMATCH[1]}"
        if [[ "$bucket_val" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
          project="${BASH_REMATCH[1]}"
        fi
      fi
    done < "$backend_file"
  fi

  if [ -z "$project" ] && [[ "$impersonate_sa" =~ ^[^@]+@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
    project="${BASH_REMATCH[1]}"
  fi

  if [ -z "$project" ] && [ -d "$tf_env_dir" ]; then
    local tfvars_file
    for tfvars_file in "${tf_env_dir}/terraform.tfvars" "${tf_env_dir}"/*.auto.tfvars; do
      [ -r "$tfvars_file" ] || continue
      while IFS= read -r line || [ -n "$line" ]; do
        line="${line%$'\r'}"
        if [[ "$line" =~ ^[[:space:]]*project_id[[:space:]]*=[[:space:]]*\"([a-z][a-z0-9-]{4,28}[a-z0-9])\"[[:space:]]*$ ]]; then
          project="${BASH_REMATCH[1]}"
          break 2
        fi
      done < "$tfvars_file"
    done
  fi

  if [ -z "$project" ] && [ -d "$tf_env_dir" ] && command -v terraform >/dev/null 2>&1; then
    local tf_out=""
    tf_out="$(terraform -chdir="$tf_env_dir" output -raw project_id 2>/dev/null || true)"
    if [[ "$tf_out" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
      project="$tf_out"
    else
      tf_out="$(terraform -chdir="$tf_env_dir" output -raw fleet_drift_alert_policy_name 2>/dev/null || true)"
      if [[ "$tf_out" =~ ^projects/([a-z][a-z0-9-]{4,28}[a-z0-9])/alertPolicies/ ]]; then
        project="${BASH_REMATCH[1]}"
      fi
    fi
  fi

  if [ -z "$project" ] && command -v gcloud >/dev/null 2>&1; then
    local gcloud_proj
    gcloud_proj="$(gcloud config get-value project 2>/dev/null || true)"
    if [ -n "$gcloud_proj" ] && [ "$gcloud_proj" != "(unset)" ]; then
      project="$gcloud_proj"
    fi
  fi

  RESOLVED_PROJECT_ID="$project"
  RESOLVED_IMPERSONATE_SA="$impersonate_sa"
}

check_alert_policy() {
  local fix_hint="Run 'make cloud-up ENV=${TARGET_ENV}' to provision deploy/terraform/modules/observability alert policy '${EXPECTED_ALERT_NAME}'"
  local policies_json=""

  if [ -n "${OTEL_ALERT_POLICY_JSON:-}" ]; then
    policies_json="$OTEL_ALERT_POLICY_JSON"
  else
    if ! command -v gcloud >/dev/null 2>&1; then
      failures=$((failures + 1))
      emit_check "otel-alert-policy" "false" "missing-tool" "gcloud not found on PATH to verify Cloud Monitoring alert policy '${EXPECTED_ALERT_NAME}'" "Install Google Cloud CLI and authenticate, then re-run 'make ready ENV=${TARGET_ENV}'"
      return 0
    fi
    RESOLVED_PROJECT_ID=""
    RESOLVED_IMPERSONATE_SA=""
    resolve_gcp_context
    local project_id="$RESOLVED_PROJECT_ID"
    local impersonate_sa="$RESOLVED_IMPERSONATE_SA"
    if [ -z "$project_id" ]; then
      failures=$((failures + 1))
      emit_check "otel-alert-policy" "false" "missing-project" "Could not resolve GCP project from PROJECT/GCP_PROJECT_ID, deploy/terraform/envs/${TARGET_ENV}/{backend.hcl,*.tfvars}, terraform output, or gcloud config" "Run 'make cloud-init PROJECT=<project-id> ENV=${TARGET_ENV}' or set PROJECT=<project-id> and re-run 'make ready ENV=${TARGET_ENV}'"
      return 0
    fi
    local gcloud_args=(monitoring policies list "--project=${project_id}" --format=json)
    if [ -n "$impersonate_sa" ]; then
      gcloud_args+=("--impersonate-service-account=${impersonate_sa}")
    fi
    if ! policies_json="$(gcloud "${gcloud_args[@]}" 2>/dev/null)"; then
      failures=$((failures + 1))
      emit_check "otel-alert-policy" "false" "api-error" "Failed to query Cloud Monitoring alert policies in project '${project_id}'" "$fix_hint"
      return 0
    fi
  fi

  local parse_result
  parse_result="$(
    EXPECTED_ALERT_NAME="$EXPECTED_ALERT_NAME" python3 - "$policies_json" <<'PY'
import json, os, sys

expected = os.environ["EXPECTED_ALERT_NAME"]
raw = sys.argv[1]
try:
    policies = json.loads(raw)
except Exception as exc:
    print(f"ERR:invalid JSON from alert policy query: {exc}")
    sys.exit(0)

if not isinstance(policies, list):
    print("ERR:expected JSON array of alert policies")
    sys.exit(0)

matches = [p for p in policies if isinstance(p, dict) and p.get("displayName") == expected]
if not matches:
    print(f"ERR:alert policy '{expected}' not found among {len(policies)} policies")
    sys.exit(0)

policy = matches[0]
if not policy.get("enabled", False):
    print(f"ERR:alert policy '{expected}' exists but is disabled")
    sys.exit(0)

conditions = policy.get("conditions") or []
has_fleet_match = False
duration = ""
for cond in conditions:
    pql = cond.get("conditionPrometheusQueryLanguage") or {}
    query = str(pql.get("query", ""))
    if "hugo_fleet_version_match" in query and "upgrade_window" in query:
        has_fleet_match = True
        duration = str(pql.get("duration", ""))
        break

if not has_fleet_match:
    print(f"ERR:alert policy '{expected}' does not evaluate hugo_fleet_version_match with upgrade_window exemption")
    sys.exit(0)

name = policy.get("name", expected)
print(f"OK:{name} (duration={duration or 'unknown'})")
PY
  )"

  if printf '%s' "$parse_result" | grep -q '^OK:'; then
    local detail="${parse_result#OK:}"
    emit_check "otel-alert-policy" "true" "enabled" "Cloud Monitoring alert policy '${EXPECTED_ALERT_NAME}' is active: ${detail}" ""
  else
    failures=$((failures + 1))
    local err="${parse_result#ERR:}"
    emit_check "otel-alert-policy" "false" "missing" "$err" "$fix_hint"
  fi
}

check_cloud_collector
check_alert_policy

[ "$failures" -eq 0 ]
