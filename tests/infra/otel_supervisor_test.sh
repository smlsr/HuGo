#!/usr/bin/env bash
# Acceptance tests for CAP-PLAT-OTEL-SUPERVISOR (CR-014):
#   - AC1: Entrypoint SIGHUP hot reload, supervised restart fallback, and SIGUSR1 restart.
#   - AC2: Offline Compose file-exporter parity (otel_assert.py --selftest) and zero secrets.
#   - AC3: Managed cloud Helm defaults target GCP project hugo-517401 (helm lint + kubeconform).
#   - AC4: scripts/ready.d/25-otel.sh and 41-otel-cloud.sh fail closed when collector /healthz
#          is unhealthy after reload/restart.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ENTRYPOINT="${ROOT}/deploy/compose/otel/entrypoint.sh"
HELM_DIR="${ROOT}/deploy/helm/hugo"
READY_LOCAL="${ROOT}/scripts/ready.d/25-otel.sh"
READY_CLOUD="${ROOT}/scripts/ready.d/41-otel-cloud.sh"

TMPDIR_BASE="$(mktemp -d)"
MOCK_PIDS=()
cleanup() {
  for p in "${MOCK_PIDS[@]:-}"; do
    kill "$p" 2>/dev/null || true
    wait "$p" 2>/dev/null || true
  done
  rm -rf "$TMPDIR_BASE"
}
trap cleanup EXIT

PASS=0
FAIL=0

fail() {
  echo "FAIL: $*" >&2
  FAIL=$((FAIL + 1))
  return 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="$3"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "${label}: expected to contain '${needle}'"
    return 1
  fi
}

run_test() {
  local name="$1"
  echo "--- RUN ${name}"
  if "$name"; then
    echo "--- PASS ${name}"
    PASS=$((PASS + 1))
  else
    echo "--- FAIL ${name}"
  fi
}

test_AC1_entrypoint_sighup_hot_reload_and_restart_fallback() {
  local work="${TMPDIR_BASE}/ac1"
  mkdir -p "$work/bin" "$work/out/runtime"
  local log="${work}/events.log"
  local health_flag="${work}/health.ok"
  printf 'ok\n' > "$health_flag"

  cat > "$work/base.yaml" <<'YAML'
extensions:
  health_check:
    endpoint: 127.0.0.1:13133
YAML
  cat > "$work/out/runtime/collector.yaml" <<'YAML'
extensions:
  health_check:
    endpoint: 127.0.0.1:13133
# runtime override
YAML

  cat > "$work/bin/mock-otelcol" <<EOF
#!/bin/sh
echo "START:\$\$:\$*" >> "$log"
trap 'echo "HUP:\$\$" >> "$log"' HUP
trap 'echo "TERM:\$\$" >> "$log"; exit 0' TERM INT
while true; do
  sleep 1 &
  wait \$! 2>/dev/null || true
done
EOF
  chmod +x "$work/bin/mock-otelcol"

  cat > "$work/bin/mock-healthshim" <<EOF
#!/bin/sh
echo "SHIM_START:\$\$" >> "$log"
trap 'echo "SHIM_TERM:\$\$" >> "$log"; exit 0' TERM INT
while true; do
  sleep 1 &
  wait \$! 2>/dev/null || true
done
EOF
  chmod +x "$work/bin/mock-healthshim"

  local pid_file="${work}/out/otelcol.pid"
  OTEL_OUTPUT_DIR="${work}/out" \
  OTEL_CONFIG_PATH="${work}/base.yaml" \
  OTEL_RUNTIME_CONFIG_PATH="${work}/out/runtime/collector.yaml" \
  OTEL_PID_FILE="$pid_file" \
  OTEL_CONFIG_RELOAD_MODE="sighup_then_restart" \
  OTEL_RELOAD_GRACE_SECS="0" \
  OTELCOL_BIN="${work}/bin/mock-otelcol" \
  HEALTHSHIM_BIN="${work}/bin/mock-healthshim" \
  OTEL_HEALTH_CHECK_CMD="test -f '$health_flag'" \
    /bin/sh "$ENTRYPOINT" &
  local sup_pid=$!
  MOCK_PIDS+=("$sup_pid")

  # Wait for PID file and initial startup.
  local i=0
  while [ ! -s "$pid_file" ] || ! grep -q '^START:' "$log" 2>/dev/null; do
    i=$((i + 1))
    [ "$i" -lt 40 ] || fail "entrypoint did not start mock-otelcol in time"
    sleep 0.1
  done

  local first_pid
  first_pid="$(awk -F: '/^START:/{print $2; exit}' "$log")"
  assert_contains "$(cat "$log")" "--config=${work}/out/runtime/collector.yaml" "runtime config resolution"

  # 1. Healthy SIGHUP -> hot reload without restart.
  kill -HUP "$sup_pid"
  i=0
  while ! grep -q "^HUP:${first_pid}\$" "$log"; do
    i=$((i + 1))
    [ "$i" -lt 40 ] || fail "mock-otelcol did not receive SIGHUP"
    sleep 0.1
  done
  sleep 0.2
  local start_count_after_hup
  start_count_after_hup="$(grep -c '^START:' "$log")"
  [ "$start_count_after_hup" -eq 1 ] || fail "healthy SIGHUP unexpectedly restarted otelcol (starts=${start_count_after_hup})"

  # 2. Unhealthy after SIGHUP -> fallback supervised restart while healthshim stays alive.
  rm -f "$health_flag"
  kill -HUP "$sup_pid"
  i=0
  while [ "$(grep -c '^START:' "$log")" -lt 2 ]; do
    i=$((i + 1))
    [ "$i" -lt 50 ] || fail "entrypoint did not fall back to supervised restart when SIGHUP health check failed"
    sleep 0.1
  done
  local shim_starts
  shim_starts="$(grep -c '^SHIM_START:' "$log")"
  [ "$shim_starts" -eq 1 ] || fail "healthshim should stay up across collector restart (shim_starts=${shim_starts})"

  # 3. SIGUSR1 -> explicit supervised restart spawns 3rd otelcol instance.
  printf 'ok\n' > "$health_flag"
  kill -USR1 "$sup_pid"
  i=0
  while [ "$(grep -c '^START:' "$log")" -lt 3 ]; do
    i=$((i + 1))
    [ "$i" -lt 50 ] || fail "SIGUSR1 did not trigger supervised restart"
    sleep 0.1
  done

  # 4. SIGTERM -> clean shutdown and PID file cleanup.
  kill -TERM "$sup_pid"
  wait "$sup_pid" || true
  [ ! -e "$pid_file" ] || fail "PID file was not cleaned up on shutdown"
}

test_AC2_local_offline_file_exporter_parity_and_no_secrets() {
  python3 "${ROOT}/scripts/stack/otel_assert.py" --selftest >/dev/null \
    || fail "otel_assert.py --selftest failed"

  local local_cfg compose_svc
  local_cfg="$(cat "${ROOT}/deploy/compose/otel/collector.yaml")"
  compose_svc="$(cat "${ROOT}/deploy/compose/services.d/otel.yaml")"

  assert_contains "$local_cfg" "file/metrics:" "compose collector.yaml"
  assert_contains "$local_cfg" "file/traces:" "compose collector.yaml"
  assert_contains "$local_cfg" "file/logs:" "compose collector.yaml"
  assert_contains "$local_cfg" "health_check:" "compose collector.yaml"
  assert_contains "$compose_svc" "OTEL_CONFIG_RELOAD_MODE" "compose services.d/otel.yaml"
  assert_contains "$compose_svc" "hugo-517401" "compose services.d/otel.yaml"

  if grep -Eq '(sk-proj-|sk-ant-|AIzaSy|BEGIN PRIVATE KEY)' "${ROOT}/deploy/compose/otel/collector.yaml" "${ROOT}/deploy/helm/hugo/otel/collector.cloud.yaml"; then
    fail "collector config templates must never contain plaintext secrets"
  fi
}

test_AC3_helm_default_gcp_project_hugo_517401_and_kubeconform() {
  helm lint "$HELM_DIR" >/dev/null || fail "helm lint failed"

  local rendered
  rendered="$(helm template hugo "$HELM_DIR")"
  assert_contains "$rendered" "name: GOOGLE_CLOUD_PROJECT" "helm default otel Deployment"
  assert_contains "$rendered" "name: OTEL_GCP_PROJECT_ID" "helm default otel Deployment"
  assert_contains "$rendered" "name: OTEL_CONFIG_RELOAD_MODE" "helm default otel Deployment"
  assert_contains "$rendered" '"hugo-517401"' "helm default GCP project hugo-517401"
  assert_contains "$rendered" '"sighup_then_restart"' "helm default reload mode"
  assert_contains "$rendered" 'project: ${env:GOOGLE_CLOUD_PROJECT:-hugo-517401}' "collector.cloud.yaml default GCP project"
  assert_contains "$rendered" 'OTEL_HEALTHZ_URL: "http://hugo-otel-collector.hugo-system.svc.cluster.local:8080/healthz"' "hugo configMap OTEL_HEALTHZ_URL"

  if command -v kubeconform >/dev/null 2>&1; then
    printf '%s\n' "$rendered" | kubeconform -strict -ignore-missing-schemas - >/dev/null \
      || fail "kubeconform failed on default Helm render"
  fi
}

test_AC4_ready_scripts_fail_closed_when_collector_unhealthy() {
  local work="${TMPDIR_BASE}/ac4"
  mkdir -p "$work"
  local state_file="${work}/mock_state.json"
  local port_file="${work}/mock.port"
  local expected_ver
  expected_ver="$(bash "${ROOT}/scripts/buildinfo.sh" --version)"

  printf '{"code":200,"body":{"service":"hugo-otel-collector","status":"ok","version":"%s"}}\n' "$expected_ver" > "$state_file"

  python3 - "$state_file" "$port_file" "$expected_ver" <<'PY' &
import http.server, json, socketserver, sys

state_path, port_path, expected_ver = sys.argv[1], sys.argv[2], sys.argv[3]

class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass
    def do_GET(self):
        st = json.load(open(state_path, "r", encoding="utf-8"))
        payload = json.dumps(st["body"]).encode("utf-8")
        self.send_response(int(st["code"]))
        self.send_header("Content-Type", "application/json")
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Hugo-Version", expected_ver)
        self.send_header("X-Hugo-Commit", "abcdef123")
        self.end_headers()
        self.wfile.write(payload)
    def do_POST(self):
        st = json.load(open(state_path, "r", encoding="utf-8"))
        code = 200 if int(st["code"]) == 200 else 503
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b"{}")

with socketserver.TCPServer(("127.0.0.1", 0), Handler) as httpd:
    port = httpd.server_address[1]
    open(port_path, "w", encoding="utf-8").write(str(port))
    httpd.serve_forever()
PY
  local mock_pid=$!
  MOCK_PIDS+=("$mock_pid")

  local i=0
  while [ ! -s "$port_file" ]; do
    i=$((i + 1))
    [ "$i" -lt 40 ] || fail "mock healthz server did not bind a port"
    sleep 0.1
  done
  local port
  port="$(cat "$port_file")"
  local base="http://127.0.0.1:${port}"

  # 1. Healthy collector -> 25-otel.sh exits 0 and reports ok:true.
  local out_ok
  out_ok="$(ENV=local HUGO_BASE_URL="$base" HUGO_OTLP_URL="${base}/otlp" EXPECTED_VERSION="$expected_ver" bash "$READY_LOCAL")" \
    || fail "25-otel.sh failed on healthy mock collector: $out_ok"
  assert_contains "$out_ok" '"id":"otel-healthz","ok":true' "25-otel.sh healthy"
  assert_contains "$out_ok" '"id":"otlp","ok":true' "25-otel.sh otlp healthy"

  # 2. Post-reload 503 unhealthy -> 25-otel.sh MUST fail closed (exit non-zero, ok:false).
  printf '{"code":503,"body":{"service":"hugo-otel-collector","status":"down"}}\n' > "$state_file"
  local out_503 rc_503=0
  out_503="$(ENV=local HUGO_BASE_URL="$base" HUGO_OTLP_URL="${base}/otlp" EXPECTED_VERSION="$expected_ver" bash "$READY_LOCAL")" || rc_503=$?
  [ "$rc_503" -ne 0 ] || fail "25-otel.sh did not fail closed on HTTP 503"
  assert_contains "$out_503" '"id":"otel-healthz","ok":false' "25-otel.sh 503 fail-closed"

  # 3. HTTP 200 with status=degraded -> 25-otel.sh MUST still fail closed!
  printf '{"code":200,"body":{"service":"hugo-otel-collector","status":"degraded"}}\n' > "$state_file"
  local out_deg rc_deg=0
  out_deg="$(ENV=local HUGO_BASE_URL="$base" HUGO_OTLP_URL="${base}/otlp" EXPECTED_VERSION="$expected_ver" bash "$READY_LOCAL")" || rc_deg=$?
  [ "$rc_deg" -ne 0 ] || fail "25-otel.sh did not fail closed on status=degraded"
  assert_contains "$out_deg" '"id":"otel-healthz","ok":false' "25-otel.sh degraded fail-closed"

  # 4. Cloud readiness 41-otel-cloud.sh MUST fail closed when collector /healthz is unhealthy!
  printf '{"code":503,"body":{"service":"hugo-otel-collector","status":"down"}}\n' > "$state_file"
  local out_cloud rc_cloud=0
  out_cloud="$(ENV=dev HUGO_OTEL_HEALTHZ_URL="${base}/healthz" EXPECTED_VERSION="$expected_ver" bash "$READY_CLOUD" 2>&1)" || rc_cloud=$?
  [ "$rc_cloud" -ne 0 ] || fail "41-otel-cloud.sh did not fail closed on unhealthy /healthz"
  assert_contains "$out_cloud" '"id":"otel-cloud-collector","ok":false' "41-otel-cloud.sh fail-closed"
}

run_test test_AC1_entrypoint_sighup_hot_reload_and_restart_fallback
run_test test_AC2_local_offline_file_exporter_parity_and_no_secrets
run_test test_AC3_helm_default_gcp_project_hugo_517401_and_kubeconform
run_test test_AC4_ready_scripts_fail_closed_when_collector_unhealthy

echo "Summary: PASS=${PASS} FAIL=${FAIL}"
[ "$FAIL" -eq 0 ]
