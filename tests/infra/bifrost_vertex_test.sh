#!/usr/bin/env bash
# Offline acceptance tests for CAP-PLAT-BIFROST-VERTEX infrastructure & turnkey scripts:
#   - AC1: vertex_provision.sh local hugo-fakes parity (zero static API key) + cloud --check/--apply
#          verifying aiplatform.googleapis.com enablement & roles/aiplatform.user IAM on hugo-517401
#   - AC2: explicit google_ai_studio backend rendering (env.GEMINI_API_KEY indirection, never plaintext)
#          and secret-ref gating without ever logging key material
#   - AC3: Helm lint + kubeconform + Compose/local.env config key wiring with zero static Vertex keys
#   - AC4: deploy/compose/bifrost/entrypoint.sh SIGHUP supervised child restart keeping healthshim alive
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PROVISION_SCRIPT="${ROOT}/scripts/cloud/vertex_provision.sh"
RENDER_SCRIPT="${ROOT}/scripts/cloud/bifrost_render.sh"
READY_SCRIPT="${ROOT}/scripts/ready.d/60-vertex.sh"
ENTRYPOINT_SCRIPT="${ROOT}/deploy/compose/bifrost/entrypoint.sh"
TEMPLATE_FILE="${ROOT}/deploy/bifrost/config.tmpl.json"

TMPDIR_BASE="$(mktemp -d)"
PIDS=()

cleanup() {
  for pid in "${PIDS[@]:-}"; do
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$TMPDIR_BASE"
}
trap cleanup EXIT

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} to contain: ${needle} (got: ${haystack})"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} NOT to contain: ${needle}"
  fi
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    FAIL=$((FAIL + 1))
  fi
}

test_AC1_vertex_provision_local_parity_and_cloud_enablement_iam() {
  local work="${TMPDIR_BASE}/ac1"
  mkdir -p "${work}/bin"
  local state_dir="${work}/state"
  mkdir -p "$state_dir"

  # 1. Local offline parity succeeds with zero static GEMINI_API_KEY and zero gcloud calls.
  local local_out
  local_out="$(env -u GEMINI_API_KEY -u GEMINI_API_KEY_SECRET_REF \
    ENV=local VERTEX_PROJECT_ID=hugo-517401 VERTEX_REGION=us-central1 \
    bash "$PROVISION_SCRIPT" --check --json)"
  python3 - "$local_out" <<'PY'
import json, sys
doc = json.loads(sys.argv[1])
assert doc["ok"] is True, doc
assert doc["google_backend_mode"] == "google_vertex", doc
assert doc["project_id"] == "hugo-517401", doc
assert doc["region"] == "us-central1", doc
assert doc["api_enabled"] is True and doc["iam_ready"] is True, doc
assert doc["static_key_required"] is False, doc
PY

  # 2. make vertex-provision ENV=local succeeds cleanly.
  local mk_out
  mk_out="$(env -u GEMINI_API_KEY -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    make -C "$ROOT" --no-print-directory vertex-provision ENV=local 2>&1)"
  assert_contains "$mk_out" "vertex-provision: ok" "make vertex-provision ENV=local"

  # 3. Cloud mode with mock gcloud: --check fails when API + IAM missing, --apply provisions both,
  #    subsequent --check succeeds idempotently.
  cat > "${work}/bin/gcloud" <<EOF
#!/usr/bin/env bash
set -euo pipefail
STATE="${state_dir}"
if [ "\${1:-}" = "services" ] && [ "\${2:-}" = "list" ]; then
  if [ -f "\${STATE}/api_enabled" ]; then
    echo "aiplatform.googleapis.com"
  fi
  exit 0
fi
if [ "\${1:-}" = "services" ] && [ "\${2:-}" = "enable" ]; then
  touch "\${STATE}/api_enabled"
  exit 0
fi
if [ "\${1:-}" = "projects" ] && [ "\${2:-}" = "get-iam-policy" ]; then
  if [ -f "\${STATE}/iam_ready" ]; then
    echo '{"bindings":[{"role":"roles/aiplatform.user","members":["serviceAccount:hugo-dev-bifrost@hugo-517401.iam.gserviceaccount.com"]}]}'
  else
    echo '{"bindings":[]}'
  fi
  exit 0
fi
if [ "\${1:-}" = "projects" ] && [ "\${2:-}" = "add-iam-policy-binding" ]; then
  printf '%s\n' "\$*" >> "\${STATE}/iam_args.log"
  touch "\${STATE}/iam_ready"
  exit 0
fi
exit 99
EOF
  chmod +x "${work}/bin/gcloud"

  local fail_out="" rc=0
  set +e
  fail_out="$(PATH="${work}/bin:$PATH" bash "$PROVISION_SCRIPT" --check --env dev --project hugo-517401 --region us-central1 --json 2>&1)"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected cloud --check to fail before API & IAM are provisioned"
  assert_contains "$fail_out" "aiplatform.googleapis.com" "missing API diagnostic"
  assert_contains "$fail_out" "roles/aiplatform.user" "missing IAM diagnostic"

  # 4. 60-vertex.sh with VERTEX_VERIFY_PROVISIONING=1 fails fast before probing models.
  rc=0
  set +e
  local ready_fail
  ready_fail="$(PATH="${work}/bin:$PATH" ENV=dev VERTEX_VERIFY_PROVISIONING=1 VERTEX_PROJECT_ID=hugo-517401 \
    bash "$READY_SCRIPT" 2>&1)"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected 60-vertex.sh with VERTEX_VERIFY_PROVISIONING=1 to fail before provisioning"
  assert_contains "$ready_fail" "provision-check-failed" "60-vertex.sh fast fail status"

  # 5. --apply provisions API + IAM binding, then --check passes!
  local apply_out
  apply_out="$(PATH="${work}/bin:$PATH" bash "$PROVISION_SCRIPT" --apply --env dev --project hugo-517401 --region us-central1 --json)"
  python3 - "$apply_out" <<'PY'
import json, sys
doc = json.loads(sys.argv[1])
assert doc["ok"] is True and doc["api_enabled"] is True and doc["iam_ready"] is True, doc
assert doc["static_key_required"] is False, doc
PY

  local check_ok
  check_ok="$(PATH="${work}/bin:$PATH" bash "$PROVISION_SCRIPT" --check --env dev --project hugo-517401 --region us-central1 --json)"
  python3 - "$check_ok" <<'PY'
import json, sys
doc = json.loads(sys.argv[1])
assert doc["ok"] is True and doc["api_enabled"] is True and doc["iam_ready"] is True, doc
PY
  assert_contains "$(cat "${state_dir}/iam_args.log")" \
    "serviceAccount:hugo-dev-bifrost@hugo-517401.iam.gserviceaccount.com" \
    "add-iam-policy-binding default GSA"
}

test_AC2_google_ai_studio_backend_mode_render_and_secret_ref_indirection() {
  local work="${TMPDIR_BASE}/ac2"
  mkdir -p "$work"
  local models_json="${work}/vertex-models.json"
  local rendered="${work}/bifrost-aistudio.json"
  local sentinel_key="AIzaSyInfraSentinelNeverLog0011223344"

  cat > "$models_json" <<'EOF'
{
  "project_id": "hugo-517401",
  "regions": ["us-central1"],
  "models": [
    {
      "model": "gemini-2.5-pro",
      "publisher": "google",
      "family": "gemini",
      "region": "us-central1",
      "status": "enabled"
    }
  ]
}
EOF

  bash "$RENDER_SCRIPT" \
    --template "$TEMPLATE_FILE" \
    --models "$models_json" \
    --google-backend-mode google_ai_studio \
    --output "$rendered" >/dev/null

  python3 - "$rendered" <<'PY'
import json, sys
cfg = json.load(open(sys.argv[1], encoding="utf-8"))
assert "gemini" in cfg["providers"], cfg["providers"].keys()
gkeys = cfg["providers"]["gemini"]["keys"]
assert len(gkeys) == 1, gkeys
assert gkeys[0]["value"] == "env.GEMINI_API_KEY", gkeys[0]
assert cfg["client"]["allow_direct_keys"] is False
assert cfg["governance"]["is_vk_mandatory"] is True
PY

  # Cloud google_ai_studio check fails when GEMINI_API_KEY / ref missing, succeeds when set, never logs secret.
  local rc=0
  set +e
  local missing_out
  missing_out="$(env -u GEMINI_API_KEY -u GEMINI_API_KEY_SECRET_REF \
    bash "$PROVISION_SCRIPT" --check --env dev --backend-mode google_ai_studio --json 2>&1)"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected cloud google_ai_studio check to fail without GEMINI_API_KEY"
  assert_contains "$missing_out" "GEMINI_API_KEY" "missing GEMINI_API_KEY detail"

  local ok_out
  ok_out="$(GEMINI_API_KEY="$sentinel_key" bash "$PROVISION_SCRIPT" --check --env dev --backend-mode google_ai_studio --json)"
  assert_not_contains "$ok_out" "$sentinel_key" "vertex_provision.sh stdout (neverLog)"
  python3 - "$ok_out" <<'PY'
import json, sys
doc = json.loads(sys.argv[1])
assert doc["ok"] is True and doc["google_backend_mode"] == "google_ai_studio", doc
PY
}

test_AC3_compose_and_helm_plane_separation_and_schema_validation() {
  # 1. Helm lint + kubeconform + rendered ConfigMap contains explicit Gemini/Vertex/reload keys.
  helm lint "${ROOT}/deploy/helm/hugo" >/dev/null
  local rendered
  rendered="$(helm template hugo "${ROOT}/deploy/helm/hugo")"
  printf '%s\n' "$rendered" | kubeconform -strict -ignore-missing-schemas - >/dev/null
  assert_contains "$rendered" 'GOOGLE_GEMINI_BACKEND_MODE: "google_vertex"' "Helm rendered ConfigMap"
  assert_contains "$rendered" 'VERTEX_PROJECT_ID: "hugo-517401"' "Helm rendered ConfigMap"
  assert_contains "$rendered" 'VERTEX_REGION: "us-central1"' "Helm rendered ConfigMap"
  assert_contains "$rendered" 'BIFROST_CONFIG_RELOAD_MODE: "reload_or_restart"' "Helm rendered ConfigMap"

  # 2. Compose service fragment & local.env.example expose the same keys with zero static keys.
  local compose_txt env_txt
  compose_txt="$(cat "${ROOT}/deploy/compose/services.d/bifrost.yaml")"
  env_txt="$(cat "${ROOT}/config/local.env.example")"
  for key in GOOGLE_GEMINI_BACKEND_MODE VERTEX_PROJECT_ID VERTEX_REGION BIFROST_CONFIG_RELOAD_MODE; do
    assert_contains "$compose_txt" "$key" "deploy/compose/services.d/bifrost.yaml"
    assert_contains "$env_txt" "$key" "config/local.env.example"
  done

  # 3. Helm values.schema.json bifrost.reloadMode enum matches Go constants (R1 #19).
  python3 - "${ROOT}/deploy/helm/hugo/values.schema.json" <<'PY'
import json, sys
schema = json.load(open(sys.argv[1], encoding="utf-8"))
got = schema["properties"]["bifrost"]["properties"]["reloadMode"]["enum"]
want = ["reload_or_restart", "reload_only", "supervised_restart"]
assert got == want, f"values.schema.json bifrost.reloadMode enum = {got}, want {want}"
PY
}

test_AC4_entrypoint_sighup_supervised_restart_and_healthz_recovery() {
  local work="${TMPDIR_BASE}/ac4"
  mkdir -p "${work}/data" "${work}/etc" "${work}/bin"
  local cfg_src="${work}/etc/config.json"
  local bifrost_starts="${work}/bifrost_starts.log"
  local shim_pid_file="${work}/shim.pid"

  printf '{"revision":1,"google_backend_mode":"google_vertex"}\n' > "$cfg_src"

  cat > "${work}/bin/fake-bifrost" <<EOF
#!/bin/sh
echo "start:\$(cat "\$APP_DIR/config.json")" >> "${bifrost_starts}"
trap 'exit 0' TERM INT
while :; do sleep 1; done
EOF
  chmod +x "${work}/bin/fake-bifrost"

  cat > "${work}/bin/fake-shim" <<EOF
#!/bin/sh
echo "\$\$" > "${shim_pid_file}"
trap 'exit 0' TERM INT
while :; do sleep 1; done
EOF
  chmod +x "${work}/bin/fake-shim"

  BIFROST_ADMIN_KEY="test-admin-key-ac4" \
  APP_DIR="${work}/data" \
  BIFROST_CONFIG_SOURCE="$cfg_src" \
  BIFROST_ENTRYPOINT="${work}/bin/fake-bifrost" \
  HUGO_HEALTHSHIM_BIN="${work}/bin/fake-shim" \
  LISTEN_ADDR=":18080" \
  sh "$ENTRYPOINT_SCRIPT" &
  local ep_pid=$!
  PIDS+=("$ep_pid")

  for _ in $(seq 1 40); do
    [ -s "$bifrost_starts" ] && [ -s "$shim_pid_file" ] && break
    sleep 0.1
  done
  [ -s "$bifrost_starts" ] || fail "fake-bifrost did not start"
  [ -s "$shim_pid_file" ] || fail "fake-shim did not start"
  local shim_pid_before
  shim_pid_before="$(cat "$shim_pid_file")"
  assert_contains "$(cat "$bifrost_starts")" '"revision":1' "initial Bifrost start"

  # Update config and send SIGHUP: Bifrost child must restart with revision 2 while healthshim stays alive!
  printf '{"revision":2,"google_backend_mode":"google_ai_studio"}\n' > "$cfg_src"
  kill -HUP "$ep_pid"

  for _ in $(seq 1 50); do
    if grep -q '"revision":2' "$bifrost_starts" 2>/dev/null; then
      break
    fi
    sleep 0.1
  done
  assert_contains "$(cat "$bifrost_starts")" '"revision":2' "Bifrost child after SIGHUP reload"
  kill -0 "$shim_pid_before" 2>/dev/null || fail "hugo-healthshim died during supervised Bifrost restart"

  kill -TERM "$ep_pid"
  wait "$ep_pid" || fail "entrypoint did not exit 0 on SIGTERM"
}

test_R1_20_entrypoint_coalesced_sighup_and_shim_exit() {
  local work="${TMPDIR_BASE}/r1_20"
  mkdir -p "${work}/data" "${work}/etc" "${work}/bin"
  local cfg_src="${work}/etc/config.json"
  local lifecycle_log="${work}/lifecycle.log"
  local shim_pid_file="${work}/shim.pid"

  printf '{"revision":1}\n' > "$cfg_src"

  # Stub bifrost logs start/stop events and sleeps briefly on SIGTERM to test coalescing & non-overlap.
  cat > "${work}/bin/fake-bifrost" <<EOF
#!/bin/sh
trap 'trap - TERM INT; sleep 0.2; echo "stop:\$\$" >> "${lifecycle_log}"; exit 0' TERM INT
echo "start:\$\$" >> "${lifecycle_log}"
while :; do sleep 1 & wait \$! || true; done
EOF
  chmod +x "${work}/bin/fake-bifrost"

  cat > "${work}/bin/fake-shim" <<EOF
#!/bin/sh
echo "\$\$" > "${shim_pid_file}"
trap 'exit 0' TERM INT
while :; do sleep 1; done
EOF
  chmod +x "${work}/bin/fake-shim"

  BIFROST_ADMIN_KEY="test-admin-key-r1-20" \
  BIFROST_RELOAD_GRACE_SECONDS=2 \
  APP_DIR="${work}/data" \
  BIFROST_CONFIG_SOURCE="$cfg_src" \
  BIFROST_ENTRYPOINT="${work}/bin/fake-bifrost" \
  HUGO_HEALTHSHIM_BIN="${work}/bin/fake-shim" \
  LISTEN_ADDR=":18082" \
  sh "$ENTRYPOINT_SCRIPT" &
  local ep_pid=$!
  PIDS+=("$ep_pid")

  for _ in $(seq 1 40); do
    [ -s "$lifecycle_log" ] && [ -s "$shim_pid_file" ] && break
    sleep 0.1
  done
  [ -s "$lifecycle_log" ] || fail "fake-bifrost did not start"
  [ -s "$shim_pid_file" ] || fail "fake-shim did not start"
  local shim_pid
  shim_pid="$(cat "$shim_pid_file")"

  # Fire back-to-back HUP; HUP within 100ms: coalesced, <=2 restarts, zero overlapping lifetimes!
  printf '{"revision":2}\n' > "$cfg_src"
  kill -HUP "$ep_pid"
  sleep 0.05
  kill -HUP "$ep_pid"

  # Wait until at least one stop + second start have happened, then settle briefly.
  for _ in $(seq 1 50); do
    if [ "$(grep -c '^start:' "$lifecycle_log" 2>/dev/null || echo 0)" -ge 2 ]; then
      break
    fi
    sleep 0.1
  done
  sleep 0.4

  python3 - "$lifecycle_log" <<'PY'
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
starts = 0
active = None
for line in lines:
    kind, pid = line.split(":", 1)
    if kind == "start":
        assert active is None, f"overlapping bifrost lifetimes: {lines}"
        active = pid
        starts += 1
    elif kind == "stop":
        assert active == pid, f"unexpected stop for {pid} while active={active}: {lines}"
        active = None
restarts = starts - 1
assert 1 <= restarts <= 2, f"expected 1..2 restarts after back-to-back HUPs, got {restarts} ({lines})"
PY

  # Kill the healthshim: entrypoint MUST exit cleanly within 5s (not hang waiting on bifrost).
  kill -KILL "$shim_pid" 2>/dev/null || true
  local exited=0
  for _ in $(seq 1 50); do
    if ! kill -0 "$ep_pid" 2>/dev/null; then
      exited=1
      break
    fi
    sleep 0.1
  done
  [ "$exited" -eq 1 ] || fail "entrypoint did not exit within 5s after healthshim died"
  wait "$ep_pid" || true
}

test_R2_03_entrypoint_shim_exit_during_reload_sigkills_wedged_bifrost() {
  local work="${TMPDIR_BASE}/r2_03"
  mkdir -p "${work}/data" "${work}/etc" "${work}/bin"
  local cfg_src="${work}/etc/config.json"
  local bf_pid_file="${work}/bifrost.pid"
  local shim_pid_file="${work}/shim.pid"

  printf '{"revision":1}\n' > "$cfg_src"

  # Wedged stub bifrost that ignores SIGTERM/SIGINT completely.
  cat > "${work}/bin/wedged-bifrost" <<EOF
#!/bin/sh
trap '' TERM INT
echo "\$\$" > "${bf_pid_file}"
while :; do sleep 1; done
EOF
  chmod +x "${work}/bin/wedged-bifrost"

  cat > "${work}/bin/fake-shim" <<EOF
#!/bin/sh
echo "\$\$" > "${shim_pid_file}"
trap 'exit 0' TERM INT
while :; do sleep 1; done
EOF
  chmod +x "${work}/bin/fake-shim"

  # Long grace (30s) so exiting within 5s proves SIGKILL escalation on shim death, not grace expiry.
  BIFROST_ADMIN_KEY="test-admin-key-r2-03" \
  BIFROST_RELOAD_GRACE_SECONDS=30 \
  APP_DIR="${work}/data" \
  BIFROST_CONFIG_SOURCE="$cfg_src" \
  BIFROST_ENTRYPOINT="${work}/bin/wedged-bifrost" \
  HUGO_HEALTHSHIM_BIN="${work}/bin/fake-shim" \
  LISTEN_ADDR=":18083" \
  sh "$ENTRYPOINT_SCRIPT" &
  local ep_pid=$!
  PIDS+=("$ep_pid")

  for _ in $(seq 1 40); do
    [ -s "$bf_pid_file" ] && [ -s "$shim_pid_file" ] && break
    sleep 0.1
  done
  [ -s "$bf_pid_file" ] || fail "wedged-bifrost did not start"
  [ -s "$shim_pid_file" ] || fail "fake-shim did not start"
  local bf_pid shim_pid
  bf_pid="$(cat "$bf_pid_file")"
  shim_pid="$(cat "$shim_pid_file")"

  # Trigger reload so entrypoint enters the 30s grace wait loop on wedged-bifrost.
  kill -HUP "$ep_pid"
  sleep 0.3

  # Kill healthshim mid-reload: entrypoint MUST escalate to SIGKILL on wedged-bifrost and exit < 5s!
  kill -KILL "$shim_pid" 2>/dev/null || true
  local exited=0
  for _ in $(seq 1 50); do
    if ! kill -0 "$ep_pid" 2>/dev/null; then
      exited=1
      break
    fi
    sleep 0.1
  done
  [ "$exited" -eq 1 ] || fail "entrypoint hung waiting on wedged bifrost after healthshim died during reload"
  wait "$ep_pid" || true

  if kill -0 "$bf_pid" 2>/dev/null; then
    kill -KILL "$bf_pid" 2>/dev/null || true
    fail "wedged bifrost (pid=${bf_pid}) survived entrypoint exit after healthshim died during reload"
  fi
}

run_test test_AC1_vertex_provision_local_parity_and_cloud_enablement_iam
run_test test_AC2_google_ai_studio_backend_mode_render_and_secret_ref_indirection
run_test test_AC3_compose_and_helm_plane_separation_and_schema_validation
run_test test_AC4_entrypoint_sighup_supervised_restart_and_healthz_recovery
run_test test_R1_20_entrypoint_coalesced_sighup_and_shim_exit
run_test test_R2_03_entrypoint_shim_exit_during_reload_sigkills_wedged_bifrost

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
