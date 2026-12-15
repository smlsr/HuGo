#!/usr/bin/env bash
# Acceptance tests for INF-TF-OTEL (Cloud OTel collector exporting to Google Cloud):
#   - AC1: Cloud collector config (`collector.cloud.yaml`) receives OTLP gRPC/HTTP, preserves
#          `service.version` via resourcedetection `override: false`, exports to Google Cloud
#          (Trace/Logging/Monitoring + GMP), runs on GKE with Workload Identity KSA matching
#          INF-TF-GKE, and provisions drift alert policy + hugo-overview dashboard in Terraform.
#   - AC2: Collector-down resilience: Go services start and drop spans with a sampled warning
#          rather than blocking requests.
#   - AC3: Fleet /health registration (`health-row-hugo-otel-collector`), Dockerfile build-arg
#          version assert & OCI labels, and Helm Deployment `/healthz` shim probes.
#   - AC4: `scripts/ready.d/41-otel-cloud.sh` skips cleanly for ENV=local and verifies both
#          collector reachability (`/healthz` + version) and Cloud Monitoring alert policy for
#          ENV!=local (pass + fail drills).
#   - AC5: Clean checkout passes `helm lint`, `helm template deploy/helm/hugo | kubeconform -strict -ignore-missing-schemas -`,
#          `terraform fmt -check -recursive`, `terraform validate`, `terraform test` on
#          `modules/observability` and `envs/dev`, and `tflint --recursive`.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
HELM_DIR="${ROOT}/deploy/helm/hugo"
TF_DIR="${ROOT}/deploy/terraform"
OBS_DIR="${TF_DIR}/modules/observability"
DEV_DIR="${TF_DIR}/envs/dev"
READY_SCRIPT="${ROOT}/scripts/ready.d/41-otel-cloud.sh"

TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

export TF_PLUGIN_CACHE_DIR="${TMPDIR_BASE}/plugin-cache"
mkdir -p "$TF_PLUGIN_CACHE_DIR"

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} to contain: ${needle}"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} NOT to contain: ${needle}"
  fi
}

assert_eq() {
  local got="$1" want="$2" label="${3:-value}"
  if [ "$got" != "$want" ]; then
    fail "expected ${label}='${want}', got '${got}'"
  fi
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  printf '=== RUN   %s\n' "$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf '%s\n' "--- PASS: ${name}"
    PASS=$((PASS + 1))
  else
    printf '%s\n' "--- FAIL: ${name}"
    FAIL=$((FAIL + 1))
  fi
}

test_AC1_collector_cloud_config_exports_gcp_preserving_service_version() {
  local collector_cfg="${HELM_DIR}/otel/collector.cloud.yaml"
  [ -f "$collector_cfg" ] || fail "missing ${collector_cfg}"

  local cfg_text
  cfg_text="$(cat "$collector_cfg")"
  assert_contains "$cfg_text" "endpoint: 0.0.0.0:4317" "collector.cloud.yaml"
  assert_contains "$cfg_text" "endpoint: 0.0.0.0:4318" "collector.cloud.yaml"
  assert_contains "$cfg_text" "endpoint: 127.0.0.1:13133" "collector.cloud.yaml"
  assert_contains "$cfg_text" "memory_limiter:" "collector.cloud.yaml"
  assert_contains "$cfg_text" "resourcedetection:" "collector.cloud.yaml"
  assert_contains "$cfg_text" "detectors: [env, gcp]" "collector.cloud.yaml"
  assert_contains "$cfg_text" "override: false" "collector.cloud.yaml (preserve service.version)"
  assert_contains "$cfg_text" "transform/gmp_gauges:" "collector.cloud.yaml (GMP unit-1 gauge normalization)"
  assert_contains "$cfg_text" 'set(unit, "") where type == METRIC_DATA_TYPE_GAUGE and unit == "1"' "collector.cloud.yaml (GMP unit-1 gauge normalization)"
  assert_contains "$cfg_text" "send_batch_size: 200" "collector.cloud.yaml (CR-052 batch size <= 200)"
  assert_contains "$cfg_text" "send_batch_max_size: 200" "collector.cloud.yaml (CR-052 batch max size <= 200)"
  assert_contains "$cfg_text" "timeout: 1s" "collector.cloud.yaml (CR-052 1s batch timeout prevents duplicate TimeSeries)"
  assert_contains "$cfg_text" "googlecloud:" "collector.cloud.yaml"
  assert_contains "$cfg_text" "googlemanagedprometheus:" "collector.cloud.yaml"
  assert_contains "$cfg_text" "exporters: [googlecloud]" "collector.cloud.yaml traces/logs/metrics"
  assert_contains "$cfg_text" "metrics/gmp:" "collector.cloud.yaml GMP pipeline"
  assert_contains "$cfg_text" "processors: [memory_limiter, resourcedetection, transform/gmp_gauges, batch]" "collector.cloud.yaml GMP processors"
  assert_contains "$cfg_text" "exporters: [googlemanagedprometheus]" "collector.cloud.yaml GMP exporter"

  # Render Helm chart and verify Deployment, Service, ConfigMap, and KSA parity with INF-TF-GKE.
  local rendered
  rendered="$(helm template hugo "$HELM_DIR" --set otel.gcpProjectId=demo-hugo-proj)"
  assert_contains "$rendered" "kind: ConfigMap" "rendered Helm chart"
  assert_contains "$rendered" "kind: Deployment" "rendered Helm chart"
  assert_contains "$rendered" "kind: Service" "rendered Helm chart"
  assert_contains "$rendered" "namespace: hugo-system" "rendered Helm chart"
  assert_contains "$rendered" "serviceAccountName: hugo-otel-collector" "rendered Helm chart"
  assert_contains "$rendered" "runAsNonRoot: true" "rendered Helm chart"
  assert_contains "$rendered" "readOnlyRootFilesystem: true" "rendered Helm chart"
  assert_contains "$rendered" "allowPrivilegeEscalation: false" "rendered Helm chart"
  assert_contains "$rendered" "OTEL_CONFIG_PATH" "rendered Helm chart"
  assert_contains "$rendered" "/etc/hugo/otel/collector.cloud.yaml" "rendered Helm chart"
  assert_contains "$rendered" "name: GOMEMLIMIT" "rendered Helm chart (CR-052 GOMEMLIMIT)"
  assert_contains "$rendered" 'value: "800MiB"' "rendered Helm chart (CR-052 otel GOMEMLIMIT)"
  assert_contains "$rendered" "port: 4317" "rendered Helm chart"
  assert_contains "$rendered" "port: 4318" "rendered Helm chart"
  assert_contains "$rendered" "port: 8080" "rendered Helm chart"

  # Verify Workload Identity KSA parity with INF-TF-GKE identity.tf.
  local gke_identity
  gke_identity="$(cat "${TF_DIR}/modules/gke/identity.tf")"
  assert_contains "$gke_identity" 'ksa_name       = "hugo-otel-collector"' "gke/identity.tf"
  assert_contains "$gke_identity" 'namespace      = "hugo-system"' "gke/identity.tf"

  # Verify Terraform observability module and dev wiring (zero duplicate IAM resources).
  local obs_main dev_main
  obs_main="$(cat "${OBS_DIR}/main.tf")"
  dev_main="$(cat "${DEV_DIR}/main.tf")"
  assert_contains "$obs_main" 'resource "google_project_iam_member" "otel_collector_roles"' "observability/main.tf"
  assert_contains "$obs_main" 'roles/monitoring.metricWriter' "observability/main.tf"
  assert_contains "$obs_main" 'roles/cloudtrace.agent' "observability/main.tf"
  assert_contains "$obs_main" 'roles/logging.logWriter' "observability/main.tf"
  assert_contains "$obs_main" 'resource "google_monitoring_alert_policy" "fleet_version_drift"' "observability/main.tf"
  assert_contains "$obs_main" 'hugo_fleet_version_match{upgrade_window!=\"true\"}' "observability/main.tf"
  assert_contains "$obs_main" 'resource "google_monitoring_dashboard" "hugo_overview"' "observability/main.tf"
  assert_contains "$obs_main" 'timeSeriesQuery = {' "observability/main.tf (Dashboard v1 schema)"
  assert_not_contains "$obs_main" 'direction = "BELOW"' "observability/main.tf (no Scorecard-only threshold direction on XyChart)"
  assert_contains "$dev_main" 'module "observability"' "envs/dev/main.tf"
  assert_contains "$dev_main" 'manage_collector_iam                 = false' "envs/dev/main.tf"
}

test_AC2_collector_down_non_blocking_sampled_warning() {
  (cd "$ROOT" && go test -count=1 -v ./internal/telemetry -run TestAC2_UnreachableCollectorStartsAndDropsWithRateLimitedWarning)
}

test_AC3_health_row_hugo_otel_collector_and_healthshim() {
  local buildinfo_ts health_page_tsx otel_df rendered
  buildinfo_ts="$(cat "${ROOT}/apps/web/src/lib/buildinfo.ts")"
  health_page_tsx="$(cat "${ROOT}/apps/web/src/pages/HealthPage.tsx")"
  otel_df="$(cat "${ROOT}/deploy/docker/otel.Dockerfile")"
  rendered="$(helm template hugo "$HELM_DIR")"

  assert_contains "$buildinfo_ts" "service: 'hugo-otel-collector'" "apps/web/src/lib/buildinfo.ts"
  assert_contains "$health_page_tsx" 'health-row-${row.service}' "apps/web/src/pages/HealthPage.tsx"
  assert_contains "$otel_df" "ARG VERSION" "deploy/docker/otel.Dockerfile"
  assert_contains "$otel_df" "ARG COMMIT_HASH" "deploy/docker/otel.Dockerfile"
  assert_contains "$otel_df" "ARG BUILD_DATE" "deploy/docker/otel.Dockerfile"
  assert_contains "$otel_df" "org.opencontainers.image.version" "deploy/docker/otel.Dockerfile"
  assert_contains "$otel_df" "hugo-healthshim" "deploy/docker/otel.Dockerfile"
  assert_contains "$rendered" "SERVICE_NAME" "rendered Helm chart"
  assert_contains "$rendered" "UPSTREAM_HEALTH_URL" "rendered Helm chart"
  assert_contains "$rendered" "path: /healthz" "rendered Helm chart"
}

test_AC4_ready_cloud_checks_otel_collector_and_alert_policy() {
  [ -x "$READY_SCRIPT" ] || fail "${READY_SCRIPT} must exist and be executable"

  local expected_ver
  expected_ver="$(bash "${ROOT}/scripts/buildinfo.sh" --version)"

  # 1. ENV=local skips both cloud checks cleanly.
  local out_local
  out_local="$(ENV=local bash "$READY_SCRIPT")"
  assert_contains "$out_local" '"id":"otel-cloud-collector","ok":true,"status":"skipped"' "ENV=local ready output"
  assert_contains "$out_local" '"id":"otel-alert-policy","ok":true,"status":"skipped"' "ENV=local ready output"

  # 2. ENV=dev via direct HTTP /healthz mock server + valid alert policy JSON passes.
  local port_file="${TMPDIR_BASE}/healthz_port"
  local srv_script="${TMPDIR_BASE}/mock_healthz.py"
  cat > "$srv_script" <<'PY'
import http.server, json, socketserver, sys

version = sys.argv[1]
port_file = sys.argv[2]

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/healthz":
            body = json.dumps({"service": "hugo-otel-collector", "status": "ok", "version": version}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Hugo-Version", version)
            self.send_header("X-Hugo-Commit", "abc1234")
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(body)
        elif self.path == "/healthz-bad":
            body = json.dumps({"service": "hugo-otel-collector", "status": "ok", "version": "0.0.0"}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Hugo-Version", "0.0.0")
            self.send_header("X-Hugo-Commit", "abc1234")
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(404)
            self.end_headers()
    def log_message(self, *args):
        pass

with socketserver.TCPServer(("127.0.0.1", 0), Handler) as srv:
    with open(port_file, "w") as f:
        f.write(str(srv.server_address[1]))
    srv.serve_forever()
PY
  python3 "$srv_script" "$expected_ver" "$port_file" </dev/null >/dev/null 2>&1 &
  local srv_pid=$!
  trap "kill '${srv_pid}' 2>/dev/null || true" EXIT

  local tries=0
  while [ ! -s "$port_file" ] && [ "$tries" -lt 50 ]; do
    sleep 0.05
    tries=$((tries + 1))
  done
  [ -s "$port_file" ] || fail "mock healthz server failed to bind"
  local port
  port="$(cat "$port_file")"

  local valid_policy_json
  valid_policy_json='[{"name":"projects/demo-hugo-proj/alertPolicies/123","displayName":"HUGO (dev) Fleet Version Drift","enabled":true,"conditions":[{"conditionPrometheusQueryLanguage":{"query":"min by (service) (hugo_fleet_version_match{upgrade_window!=\"true\"}) < 1","duration":"900s"}}]}]'

  local out_dev_ok
  out_dev_ok="$(ENV=dev HUGO_OTEL_HEALTHZ_URL="http://127.0.0.1:${port}/healthz" OTEL_ALERT_POLICY_JSON="$valid_policy_json" bash "$READY_SCRIPT")"
  assert_contains "$out_dev_ok" '"id":"otel-cloud-collector","ok":true' "ENV=dev HTTP pass"
  assert_contains "$out_dev_ok" '"id":"otel-alert-policy","ok":true' "ENV=dev alert pass"

  # 3. ENV=dev negative drill: missing alert policy fails non-zero.
  local out_missing_alert rc=0
  out_missing_alert="$(ENV=dev HUGO_OTEL_HEALTHZ_URL="http://127.0.0.1:${port}/healthz" OTEL_ALERT_POLICY_JSON='[]' bash "$READY_SCRIPT")" || rc=$?
  [ "$rc" -ne 0 ] || fail "expected missing alert policy to exit non-zero"
  assert_contains "$out_missing_alert" '"id":"otel-alert-policy","ok":false' "missing alert policy output"

  # 4. ENV=dev negative drill: version mismatch on /healthz fails non-zero.
  local out_bad_ver rc2=0
  out_bad_ver="$(ENV=dev HUGO_OTEL_HEALTHZ_URL="http://127.0.0.1:${port}/healthz-bad" OTEL_ALERT_POLICY_JSON="$valid_policy_json" bash "$READY_SCRIPT")" || rc2=$?
  [ "$rc2" -ne 0 ] || fail "expected wrong X-Hugo-Version to exit non-zero"
  assert_contains "$out_bad_ver" '"id":"otel-cloud-collector","ok":false' "wrong version output"

  # 5. ENV=dev via fake kubectl + fake gcloud on PATH passes, resolving project and
  #    hugo-installer impersonation SA from backend.hcl when gcloud has no default project.
  local fake_bin="${TMPDIR_BASE}/fake-bin"
  local fake_envs="${TMPDIR_BASE}/tf-envs"
  local gcloud_log="${TMPDIR_BASE}/gcloud.log"
  mkdir -p "$fake_bin" "${fake_envs}/dev"
  cat > "${fake_envs}/dev/backend.hcl" <<'HCL'
bucket                      = "demo-hugo-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@demo-hugo-proj.iam.gserviceaccount.com"
HCL
  cat > "${fake_bin}/kubectl" <<EOF
#!/usr/bin/env bash
if [[ "\$*" == *"jsonpath={.status.readyReplicas}"* ]]; then
  printf '1'
  exit 0
fi
if [[ "\$*" == *"/proxy/healthz"* ]]; then
  printf '{"service":"hugo-otel-collector","status":"ok","version":"%s"}' "${expected_ver}"
  exit 0
fi
exit 1
EOF
  cat > "${fake_bin}/gcloud" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${gcloud_log}"
if [ "\${1:-}" = "config" ] && [ "\${2:-}" = "get-value" ] && [ "\${3:-}" = "project" ]; then
  printf '(unset)\n'
  exit 0
fi
if [ "\${1:-}" = "monitoring" ] && [ "\${2:-}" = "policies" ] && [ "\${3:-}" = "list" ]; then
  printf '%s\n' '${valid_policy_json}'
  exit 0
fi
exit 1
EOF
  chmod +x "${fake_bin}/kubectl" "${fake_bin}/gcloud"

  local out_cli_ok
  out_cli_ok="$(env -u PROJECT -u GOOGLE_CLOUD_PROJECT -u GCP_PROJECT_ID -u PROJECT_ID -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    PATH="${fake_bin}:${PATH}" ENV=dev TF_ENVS_DIR="${fake_envs}" bash "$READY_SCRIPT")"
  assert_contains "$out_cli_ok" '"id":"otel-cloud-collector","ok":true' "ENV=dev kubectl pass"
  assert_contains "$out_cli_ok" '"id":"otel-alert-policy","ok":true' "ENV=dev gcloud pass"

  local gcloud_args_logged
  gcloud_args_logged="$(cat "$gcloud_log")"
  assert_contains "$gcloud_args_logged" "--project=demo-hugo-proj" "gcloud args from backend.hcl"
  assert_contains "$gcloud_args_logged" "--impersonate-service-account=hugo-installer@demo-hugo-proj.iam.gserviceaccount.com" "gcloud impersonation from backend.hcl"

  kill "$srv_pid" 2>/dev/null || true
}

test_AC5_clean_checkout_helm_kubeconform_terraform_tflint() {
  helm lint "$HELM_DIR" >/dev/null
  helm template "$HELM_DIR" | kubeconform -strict -ignore-missing-schemas - >/dev/null

  terraform fmt -check -recursive "$TF_DIR"

  local work_repo="${TMPDIR_BASE}/repo"
  mkdir -p "${work_repo}/deploy" "${work_repo}/scripts/secrets"
  cp -R "$TF_DIR" "${work_repo}/deploy/terraform"
  cp "${ROOT}/scripts/secrets/manifest.yaml" "${work_repo}/scripts/secrets/manifest.yaml"
  local work="${work_repo}/deploy/terraform"
  rm -rf "${work}/modules/observability/.terraform" "${work}/envs/dev/.terraform"

  terraform -chdir="${work}/modules/observability" init -backend=false -input=false >/dev/null
  terraform -chdir="${work}/modules/observability" validate >/dev/null
  terraform -chdir="${work}/modules/observability" test

  terraform -chdir="${work}/envs/dev" init -backend=false -input=false >/dev/null
  terraform -chdir="${work}/envs/dev" validate >/dev/null
  terraform -chdir="${work}/envs/dev" test

  tflint --chdir="$TF_DIR" --recursive
}

run_test test_AC1_collector_cloud_config_exports_gcp_preserving_service_version
run_test test_AC2_collector_down_non_blocking_sampled_warning
run_test test_AC3_health_row_hugo_otel_collector_and_healthshim
run_test test_AC4_ready_cloud_checks_otel_collector_and_alert_policy
run_test test_AC5_clean_checkout_helm_kubeconform_terraform_tflint

printf '\nSUMMARY: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
