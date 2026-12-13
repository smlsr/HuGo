#!/usr/bin/env bash
# Acceptance tests for CAP-PLAT-OTEL-SUPERVISOR (CR-014):
#   - AC1: Entrypoint nonce req/ack protocol, active symlink switch, SIGHUP hot reload,
#          supervised restart fallback, sighup_only failure, degraded-stays-up, and SIGUSR1 restart.
#   - AC2: Offline Compose file-exporter parity (otel_assert.py --selftest) and zero secrets.
#   - AC3: Managed cloud Helm defaults target GCP project hugo-517401 + global/otel precedence (helm lint + kubeconform).
#   - AC4: scripts/ready.d/25-otel.sh and 41-otel-cloud.sh fail closed when collector /healthz
#          is unhealthy after reload/restart.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ENTRYPOINT="${ROOT}/deploy/compose/otel/entrypoint.sh"
HELM_DIR="${ROOT}/deploy/helm/hugo"
READY_LOCAL="${ROOT}/scripts/ready.d/25-otel.sh"
READY_CLOUD="${ROOT}/scripts/ready.d/41-otel-cloud.sh"

TMPDIR_BASE="$(mktemp -d)"
PID_REGISTRY="${TMPDIR_BASE}/pids"
register_pid() { printf '%s\n' "$1" >> "$PID_REGISTRY"; }
cleanup() {
  if [ -f "$PID_REGISTRY" ]; then
    while read -r p; do
      [ -n "$p" ] && kill "$p" 2>/dev/null || true
    done < "$PID_REGISTRY"
  fi
  rm -rf "$TMPDIR_BASE"
}
trap cleanup EXIT

PASS=0
FAIL=0

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="$3"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "${label}: expected to contain '${needle}'"
  fi
}

assert_eq() {
  local got="$1" want="$2" label="$3"
  if [ "$got" != "$want" ]; then
    fail "${label}: got '${got}', want '${want}'"
  fi
}

run_test() {
  local name="$1" rc
  echo "--- RUN ${name}"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    echo "--- PASS ${name}"
    PASS=$((PASS + 1))
  else
    echo "--- FAIL ${name}"
    FAIL=$((FAIL + 1))
  fi
}

test_AC1_entrypoint_sighup_hot_reload_and_restart_fallback() {
  local work="${TMPDIR_BASE}/ac1"
  mkdir -p "$work/bin" "$work/out/runtime"
  local log="${work}/events.log"
  local health_flag="${work}/health.ok"
  local stamp="${work}/up_since"
  local ignore_hup="${work}/ignore_hup"
  printf 'ok\n' > "$health_flag"

  cat > "$work/base.yaml" <<'YAML'
extensions:
  health_check:
    endpoint: 127.0.0.1:13133
YAML

  cat > "$work/bin/mock-otelcol" <<EOF
#!/bin/sh
echo "START:\$\$:\$*" >> "$log"
n=0
printf '%s:%s' "\$\$" "\$n" > "$stamp"
on_hup() {
  echo "HUP:\$\$" >> "$log"
  if [ ! -f "$ignore_hup" ]; then
    n=\$((n + 1))
    printf '%s:%s' "\$\$" "\$n" > "$stamp"
  fi
}
trap on_hup HUP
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
  local req_file="${pid_file}.req"
  local ack_file="${pid_file}.ack"
  local runtime_cfg="${work}/out/runtime/collector.yaml"
  local active_link="${work}/out/.active-collector.yaml"

  send_req() {
    local nonce="$1" mode="$2"
    printf 'nonce=%s\nmode=%s\n' "$nonce" "$mode" > "${req_file}.tmp"
    mv -f "${req_file}.tmp" "$req_file"
  }

  await_ack() {
    local want="$1" tries=0
    while [ "$tries" -lt 100 ]; do
      if [ -s "$ack_file" ] && grep -qx "nonce=${want}" "$ack_file" 2>/dev/null; then
        return 0
      fi
      tries=$((tries + 1))
      sleep 0.1
    done
    fail "timed out waiting for ack nonce=${want} (ack=$(cat "$ack_file" 2>/dev/null || echo missing))"
  }

  ack_field() {
    sed -n "s/^${1}=//p" "$ack_file" | head -n 1
  }

  # 1. Start with NO runtime config file yet -> active symlink points to base.yaml.
  OTEL_SKIP_PRIV_DROP=1 \
  OTEL_OUTPUT_DIR="${work}/out" \
  OTEL_CONFIG_PATH="${work}/base.yaml" \
  OTEL_RUNTIME_CONFIG_PATH="$runtime_cfg" \
  OTEL_PID_FILE="$pid_file" \
  OTEL_CONFIG_RELOAD_MODE="sighup_then_restart" \
  OTEL_RELOAD_TIMEOUT_SECS="2" \
  OTELCOL_BIN="${work}/bin/mock-otelcol" \
  HEALTHSHIM_BIN="${work}/bin/mock-healthshim" \
  OTEL_HEALTH_CHECK_CMD="test -f '$health_flag' && cat '$stamp'" \
    /bin/sh "$ENTRYPOINT" &
  local sup_pid=$!
  register_pid "$sup_pid"

  local i=0
  while [ ! -s "$pid_file" ] || [ ! -s "$stamp" ] || ! grep -q '^START:' "$log" 2>/dev/null; do
    i=$((i + 1))
    [ "$i" -lt 50 ] || fail "entrypoint did not start mock-otelcol in time"
    sleep 0.1
  done

  assert_eq "$(readlink "$active_link")" "${work}/base.yaml" "initial active symlink target"
  assert_contains "$(cat "$log")" "--config=${active_link}" "collector runs via active symlink"

  # 2. Write runtime override and SIGHUP -> symlink switches to runtime_cfg, hot reload succeeds (START stays 1).
  cat > "$runtime_cfg" <<'YAML'
extensions:
  health_check:
    endpoint: 127.0.0.1:13133
# runtime override
YAML
  local want_digest="sha256:$(sha256sum "$runtime_cfg" | cut -d' ' -f1)"
  send_req "aa01" "sighup_then_restart"
  kill -HUP "$sup_pid"
  await_ack "aa01"
  assert_eq "$(ack_field outcome)" "ok" "aa01 outcome"
  assert_eq "$(ack_field mode)" "sighup" "aa01 mode"
  assert_eq "$(ack_field config)" "$runtime_cfg" "aa01 config"
  assert_eq "$(ack_field digest)" "$want_digest" "aa01 digest"
  assert_eq "$(readlink "$active_link")" "$runtime_cfg" "active symlink switched to runtime override"
  assert_eq "$(grep -c '^START:' "$log")" "1" "healthy SIGHUP must not restart otelcol"

  # 3. Ignore HUP (stamp never advances) under sighup_then_restart -> supervised restart fallback (START=2, SHIM_START=1).
  touch "$ignore_hup"
  send_req "aa02" "sighup_then_restart"
  kill -HUP "$sup_pid"
  await_ack "aa02"
  assert_eq "$(ack_field outcome)" "ok" "aa02 outcome"
  assert_eq "$(ack_field mode)" "supervised_restart" "aa02 mode"
  assert_eq "$(grep -c '^START:' "$log")" "2" "fallback restart start count"
  assert_eq "$(grep -c '^SHIM_START:' "$log")" "1" "healthshim stays alive across collector restart"

  # 4. Ignore HUP under sighup_only -> fails closed without restarting (START stays 2).
  send_req "aa03" "sighup_only"
  kill -HUP "$sup_pid"
  await_ack "aa03"
  assert_eq "$(ack_field outcome)" "failed" "aa03 outcome"
  assert_eq "$(ack_field mode)" "sighup" "aa03 mode"
  assert_eq "$(grep -c '^START:' "$log")" "2" "sighup_only failure must not restart otelcol"

  # 5. Unhealthy restart via SIGUSR1 -> acks failed, supervisor stays up in degraded state so rollback can signal it.
  rm -f "$ignore_hup" "$health_flag"
  send_req "aa04" "restart_only"
  kill -USR1 "$sup_pid"
  await_ack "aa04"
  assert_eq "$(ack_field outcome)" "failed" "aa04 outcome"
  assert_eq "$(ack_field action)" "restart" "aa04 action"
  kill -0 "$sup_pid" 2>/dev/null || fail "entrypoint exited during degraded state; rollback signal would be lost"

  # 6. Restore health and SIGUSR1 -> acks ok via supervised_restart.
  printf 'ok\n' > "$health_flag"
  send_req "aa05" "restart_only"
  kill -USR1 "$sup_pid"
  await_ack "aa05"
  assert_eq "$(ack_field outcome)" "ok" "aa05 outcome"
  assert_eq "$(ack_field mode)" "supervised_restart" "aa05 mode"

  # 7. SIGTERM -> clean shutdown and PID file cleanup.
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

  # Precedence (F10): global.gcpProjectId overrides default when otel.gcpProjectId is empty.
  local global_rendered
  global_rendered="$(helm template hugo "$HELM_DIR" --set global.gcpProjectId=acme-proj-123)"
  assert_contains "$global_rendered" 'OTEL_GCP_PROJECT_ID: "acme-proj-123"' "ConfigMap inherits global.gcpProjectId"
  assert_contains "$global_rendered" 'value: "acme-proj-123"' "otel Deployment inherits global.gcpProjectId"

  # Explicit otel.gcpProjectId overrides global.gcpProjectId.
  local otel_override_rendered
  otel_override_rendered="$(helm template hugo "$HELM_DIR" --set global.gcpProjectId=acme-proj-123 --set otel.gcpProjectId=otel-proj-456)"
  assert_contains "$otel_override_rendered" 'OTEL_GCP_PROJECT_ID: "otel-proj-456"' "ConfigMap honors otel.gcpProjectId override"
  assert_contains "$otel_override_rendered" 'value: "otel-proj-456"' "otel Deployment honors otel.gcpProjectId override"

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
  register_pid "$mock_pid"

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
