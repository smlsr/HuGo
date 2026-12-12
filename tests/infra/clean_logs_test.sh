#!/usr/bin/env bash
# Offline acceptance tests for CAP-CLEAN-LOG-SWEEP (AC1..AC4).
# Exercises clean_logs_check.py, scripts/ready.d/65-clean-logs.sh,
# make/verify/verify.mk (verify-clean-logs), fixtures/data/clean_logs/*,
# and scripts/gates/g0/gate.py without requiring a live container daemon.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CHECKER="${REPO_ROOT}/scripts/stack/clean_logs_check.py"
READY_HOOK="${REPO_ROOT}/scripts/ready.d/65-clean-logs.sh"
FIXTURES="${REPO_ROOT}/fixtures/data/clean_logs"
G0_GATE="${REPO_ROOT}/scripts/gates/g0/gate.py"

PASSED=0
FAILURES=0

pass_test() {
  PASSED=$((PASSED + 1))
  printf 'PASS: %s\n' "$1"
}

fail_test() {
  FAILURES=$((FAILURES + 1))
  printf 'FAIL: %s — %s\n' "$1" "$2" >&2
}

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

make_mock_docker() {
  local bin_path="$1"
  local log_file="$2"
  local args_out="$3"
  local env_out="$4"
  cat >"$bin_path" <<EOF
#!/usr/bin/env python3
import json, os, pathlib, sys
pathlib.Path(${args_out@Q}).write_text(json.dumps(sys.argv[1:]), encoding="utf-8")
pathlib.Path(${env_out@Q}).write_text(json.dumps({"COMPOSE_PROJECT_NAME": os.environ.get("COMPOSE_PROJECT_NAME", "")}), encoding="utf-8")
sys.stdout.write(pathlib.Path(${log_file@Q}).read_text(encoding="utf-8"))
EOF
  chmod +x "$bin_path"
}

make_mock_gcloud() {
  local bin_path="$1"
  local json_file="$2"
  local args_out="$3"
  cat >"$bin_path" <<EOF
#!/usr/bin/env python3
import json, pathlib, sys
pathlib.Path(${args_out@Q}).write_text(json.dumps(sys.argv[1:]), encoding="utf-8")
sys.stdout.write(pathlib.Path(${json_file@Q}).read_text(encoding="utf-8"))
EOF
  chmod +x "$bin_path"
}

# ---------------------------------------------------------------------------
# AC1: clean_logs_check.py --selftest passes in CI; syntax and make target ok.
# ---------------------------------------------------------------------------
test_AC1_clean_logs_selftest_passes_in_ci() {
  local tname="test_AC1_clean_logs_selftest_passes_in_ci"

  local out=""
  if ! out="$(python3 "$CHECKER" --selftest 2>&1)"; then
    fail_test "$tname" "--selftest exited non-zero: $out"
    return
  fi
  if [[ "$out" != *"selftest: ok"* ]]; then
    fail_test "$tname" "expected 'selftest: ok', got: $out"
    return
  fi

  if ! bash -n "$READY_HOOK"; then
    fail_test "$tname" "bash -n failed on $READY_HOOK"
    return
  fi

  local help_out=""
  if ! help_out="$(make -C "$REPO_ROOT" help 2>&1)" || [[ "$help_out" != *"verify-clean-logs"* ]]; then
    fail_test "$tname" "make help missing verify-clean-logs target"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC2: Clean local stack logs + OTel file logs pass checker, ready hook,
# verify-clean-logs, and verification/report.json patching.
# ---------------------------------------------------------------------------
test_AC2_clean_local_stack_and_verify_pass() {
  local tname="test_AC2_clean_local_stack_and_verify_pass"
  local mock_bin="${TMP_DIR}/mock-docker-clean"
  local args_out="${TMP_DIR}/docker-clean-args.json"
  local env_out="${TMP_DIR}/docker-clean-env.json"
  local report_json="${TMP_DIR}/report-clean.json"

  make_mock_docker "$mock_bin" "${FIXTURES}/compose_clean.log" "$args_out" "$env_out"

  cat >"$report_json" <<'JSON'
{
  "schema_version": "1.0",
  "passed": true,
  "summary": {"total": 1, "passed": 1, "failed": 0, "skipped": 0, "playwright": 0, "api": 1, "data": 0},
  "cases": [{"id": "smoke-1", "name": "Smoke", "source": "api", "status": "pass", "duration_ms": 12}]
}
JSON

  local json_out=""
  if ! json_out="$(
    DOCKER_BIN="$mock_bin" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" \
        --env local \
        --since-seconds 0 \
        --compose-project hugo-custom-proj \
        --otel-log-file "${FIXTURES}/otel_clean.jsonl" \
        --verify-report "$report_json" \
        --json
  )"; then
    fail_test "$tname" "clean_logs_check.py failed on clean fixtures: $json_out"
    return
  fi

  if ! python3 - "$json_out" "$args_out" "$env_out" "$report_json" <<'PY'
import json, pathlib, sys
summary = json.loads(sys.argv[1])
args = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))
env = json.loads(pathlib.Path(sys.argv[3]).read_text(encoding="utf-8"))
report = json.loads(pathlib.Path(sys.argv[4]).read_text(encoding="utf-8"))

assert summary["ok"] is True, summary
assert summary["unexpected"] == [], summary
assert summary["scanned"] == 13, summary
assert args[:3] == ["compose", "-p", "hugo-custom-proj"], args
assert env["COMPOSE_PROJECT_NAME"] == "hugo-custom-proj", env
assert report["passed"] is True, report
assert report["summary"]["total"] == 2 and report["summary"]["passed"] == 2 and report["summary"]["data"] == 1, report
clean_case = [c for c in report["cases"] if c["id"] == "clean-logs"][0]
assert clean_case["status"] == "pass" and "error" not in clean_case, clean_case
PY
  then
    fail_test "$tname" "clean local summary/compose/report assertions failed"
    return
  fi

  local hook_out=""
  if ! hook_out="$(
    ENV=local \
    DOCKER_BIN="$mock_bin" \
    CLEAN_LOGS_SINCE_SECONDS=0 \
    CLEAN_LOGS_OTEL_FILE="${FIXTURES}/otel_clean.jsonl" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      bash "$READY_HOOK"
  )"; then
    fail_test "$tname" "65-clean-logs.sh failed on clean fixtures: $hook_out"
    return
  fi

  if ! python3 - "$hook_out" <<'PY'
import json, sys
doc = json.loads(sys.argv[1].strip())
assert doc["id"] == "clean-logs", doc
assert doc["ok"] is True, doc
assert doc["status"] == "ok", doc
PY
  then
    fail_test "$tname" "65-clean-logs.sh emitted unexpected JSON on pass: $hook_out"
    return
  fi

  if ! DOCKER_BIN="$mock_bin" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
    make -s -C "$REPO_ROOT" verify-clean-logs \
      ENV=local \
      VERIFY_CLEAN_LOGS_ARGS="--since-seconds=0 --otel-log-file=${FIXTURES}/otel_clean.jsonl" \
      >"${TMP_DIR}/make-clean.out" 2>&1; then
    fail_test "$tname" "make verify-clean-logs failed: $(cat "${TMP_DIR}/make-clean.out")"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC3: Injected WARN/ERROR fails non-zero naming source/record, allowlist is
# explicit and fail-closed, ready hook stays valid JSON, G0 owns CAP-CLEAN-LOG-SWEEP.
# ---------------------------------------------------------------------------
test_AC3_injected_warn_or_error_fails_naming_source_and_record() {
  local tname="test_AC3_injected_warn_or_error_fails_naming_source_and_record"
  local mock_bin="${TMP_DIR}/mock-docker-dirty"
  local args_out="${TMP_DIR}/docker-dirty-args.json"
  local env_out="${TMP_DIR}/docker-dirty-env.json"
  local report_json="${TMP_DIR}/report-dirty.json"

  make_mock_docker "$mock_bin" "${FIXTURES}/compose_dirty.log" "$args_out" "$env_out"

  cat >"$report_json" <<'JSON'
{
  "schema_version": "1.0",
  "passed": true,
  "summary": {"total": 1, "passed": 1, "failed": 0, "skipped": 0, "playwright": 0, "api": 1, "data": 0},
  "cases": [{"id": "smoke-1", "name": "Smoke", "source": "api", "status": "pass", "duration_ms": 12}]
}
JSON

  # 1. Fail-closed by default (no allowlist): all 4 WARN/ERROR findings reported.
  local rc=0
  local dirty_json=""
  dirty_json="$(
    DOCKER_BIN="$mock_bin" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" \
        --env local \
        --since-seconds 0 \
        --otel-log-file "${FIXTURES}/otel_dirty.jsonl" \
        --verify-report "$report_json" \
        --json
  )" || rc=$?

  if [ "$rc" -ne 1 ]; then
    fail_test "$tname" "expected exit 1 on injected WARN/ERROR, got rc=$rc output=$dirty_json"
    return
  fi

  if ! python3 - "$dirty_json" "$report_json" <<'PY'
import json, pathlib, sys
summary = json.loads(sys.argv[1])
report = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))

assert summary["ok"] is False, summary
assert summary["allowlist_rules"] == 0 and summary["allowed_count"] == 0, summary
items = {(u["source"], u["severity"], u["message"]) for u in summary["unexpected"]}
expected = {
    ("docker:hugo-cloud-api-1", "WARN", "transient cache warmup retry"),
    ("docker:hugo-cloud-hub-1", "ERROR", "unexpected websocket dial failure"),
    ("otel:hugo-cloud-api", "WARN", "expected otlp batch retry"),
    ("otel:hugo-cloud-api", "ERROR", "unhandled otlp exporter failure"),
}
assert items == expected, f"got {items}, expected {expected}"
assert report["passed"] is False, report
clean_case = [c for c in report["cases"] if c["id"] == "clean-logs"][0]
assert clean_case["status"] == "fail", clean_case
assert "docker:hugo-cloud-hub-1" in clean_case["error"], clean_case
PY
  then
    fail_test "$tname" "dirty local findings/report assertions failed"
    return
  fi

  # 2. Explicit allowlist manifest allows only matching source+pattern, still fails on unallowlisted ERRORs.
  rc=0
  local allow_json=""
  allow_json="$(
    DOCKER_BIN="$mock_bin" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" \
        --env local \
        --since-seconds 0 \
        --otel-log-file "${FIXTURES}/otel_dirty.jsonl" \
        --allowlist-file "${FIXTURES}/allowlist.yaml" \
        --json
  )" || rc=$?

  if [ "$rc" -ne 1 ]; then
    fail_test "$tname" "expected exit 1 with partial allowlist, got rc=$rc"
    return
  fi
  if ! python3 - "$allow_json" <<'PY'
import json, sys
summary = json.loads(sys.argv[1])
assert summary["ok"] is False, summary
assert summary["allowlist_rules"] == 2, summary
assert summary["allowed_count"] == 2, summary
items = {(u["source"], u["severity"], u["message"]) for u in summary["unexpected"]}
assert items == {
    ("docker:hugo-cloud-hub-1", "ERROR", "unexpected websocket dial failure"),
    ("otel:hugo-cloud-api", "ERROR", "unhandled otlp exporter failure"),
}, items
PY
  then
    fail_test "$tname" "allowlist filtering assertions failed"
    return
  fi

  # 3. Invalid regex and missing allowlist file both fail closed with exit 2.
  rc=0
  DOCKER_BIN="$mock_bin" python3 "$CHECKER" --env local --allow "[unclosed" >/dev/null 2>&1 || rc=$?
  if [ "$rc" -ne 2 ]; then
    fail_test "$tname" "invalid --allow regex expected exit 2, got rc=$rc"
    return
  fi
  rc=0
  DOCKER_BIN="$mock_bin" python3 "$CHECKER" --env local --allowlist-file "${TMP_DIR}/missing.yaml" >/dev/null 2>&1 || rc=$?
  if [ "$rc" -ne 2 ]; then
    fail_test "$tname" "missing --allowlist-file expected exit 2, got rc=$rc"
    return
  fi

  # 4. Ready drop-in stays valid single-line JSON even when logs carry CR/ANSI/quotes.
  local nasty_log="${TMP_DIR}/nasty.log"
  printf 'hugo-cloud-api-1 | \033[31mERROR\033[0m "boom"\r\n' >"$nasty_log"
  local mock_nasty="${TMP_DIR}/mock-docker-nasty"
  make_mock_docker "$mock_nasty" "$nasty_log" "$args_out" "$env_out"
  rc=0
  local nasty_out=""
  nasty_out="$(
    ENV=local \
    DOCKER_BIN="$mock_nasty" \
    CLEAN_LOGS_SINCE_SECONDS=0 \
    CLEAN_LOGS_OTEL_FILE="${FIXTURES}/otel_clean.jsonl" \
      bash "$READY_HOOK"
  )" || rc=$?
  if [ "$rc" -ne 1 ]; then
    fail_test "$tname" "expected 65-clean-logs.sh exit 1 on dirty log, got rc=$rc"
    return
  fi
  if ! python3 - "$nasty_out" <<'PY'
import json, sys
doc = json.loads(sys.argv[1].strip())
assert doc["id"] == "clean-logs" and doc["ok"] is False and doc["status"] == "findings", doc
assert "docker:hugo-cloud-api-1" in doc["detail"], doc
assert "\r" not in doc["detail"] and "\x1b" not in doc["detail"], doc
PY
  then
    fail_test "$tname" "65-clean-logs.sh failed JSON sanitization on dirty log: $nasty_out"
    return
  fi

  # 5. G0 gate attributes red clean-logs directly to CAP-CLEAN-LOG-SWEEP.
  local g0_dir="${TMP_DIR}/g0"
  mkdir -p "$g0_dir"
  cat >"${g0_dir}/local.ready.json" <<'JSON'
{
  "env": "local",
  "version": "1.0.0-1-0000001",
  "ok": false,
  "checks": [
    {"id": "clean-logs", "ok": false, "status": "findings", "detail": "unexpected ERROR in docker:hugo-cloud-hub-1", "fix": "fix logs"}
  ]
}
JSON
  cat >"${g0_dir}/dev.ready.json" <<'JSON'
{
  "env": "dev",
  "version": "1.0.0-1-0000001",
  "ok": false,
  "checks": [
    {"id": "clean-logs", "ok": false, "status": "findings", "detail": "unexpected ERROR in gcp:hugo-cloud-api", "fix": "fix logs"}
  ]
}
JSON
  : >"${g0_dir}/local.steps.jsonl"
  : >"${g0_dir}/dev.steps.jsonl"
  local g0_out="${g0_dir}/G0.json"
  local g0_rc=0
  python3 "$G0_GATE" write-evidence \
    --repo-root "$REPO_ROOT" \
    --state-dir "$g0_dir" \
    --owners "${REPO_ROOT}/scripts/gates/g0/owners.json" \
    --out "$g0_out" \
    --version "1.0.0-1-0000001" \
    >/dev/null 2>&1 || g0_rc=$?
  if [ "$g0_rc" -ne 1 ]; then
    fail_test "$tname" "expected G0 gate exit 1 on red clean-logs, got rc=$g0_rc"
    return
  fi
  if ! python3 - "$g0_out" <<'PY'
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert doc["ok"] is False, doc
for env_name in ("local", "dev"):
    env_failures = [f for f in doc["failures"] if f.get("env") == env_name and f.get("checkId") == "clean-logs"]
    assert len(env_failures) == 1, f"missing {env_name} clean-logs failure: {doc['failures']}"
    assert env_failures[0]["owner"] == "CAP-CLEAN-LOG-SWEEP", env_failures[0]
PY
  then
    fail_test "$tname" "G0 gate did not attribute clean-logs to CAP-CLEAN-LOG-SWEEP"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC4: Cloud Logging filters strictly to HuGo-owned services, fails on
# unexpected WARN/ERROR, and honors anchor_project override propagation.
# ---------------------------------------------------------------------------
test_AC4_cloud_logging_filters_hugo_services_and_fails_on_unexpected() {
  local tname="test_AC4_cloud_logging_filters_hugo_services_and_fails_on_unexpected"
  local mock_clean="${TMP_DIR}/mock-gcloud-clean"
  local mock_dirty="${TMP_DIR}/mock-gcloud-dirty"
  local args_clean="${TMP_DIR}/gcloud-clean-args.json"
  local args_dirty="${TMP_DIR}/gcloud-dirty-args.json"

  make_mock_gcloud "$mock_clean" "${FIXTURES}/gcp_clean.json" "$args_clean"
  make_mock_gcloud "$mock_dirty" "${FIXTURES}/gcp_dirty.json" "$args_dirty"

  # 1. Clean Cloud Logging payload (only kube-system error mentioning hugo + HuGo INFO) passes.
  local clean_out=""
  if ! clean_out="$(
    GCLOUD_BIN="$mock_clean" \
    READY_SKIP_GCLOUD_CONFIG=1 \
    NO_IMPERSONATE=1 \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" --env dev --project hugo-dev-test --since-seconds 600 --json
  )"; then
    fail_test "$tname" "cloud clean_logs_check failed on gcp_clean.json: $clean_out"
    return
  fi
  if ! python3 - "$clean_out" "$args_clean" <<'PY'
import json, pathlib, sys
summary = json.loads(sys.argv[1])
args = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))
assert summary["ok"] is True and summary["unexpected"] == [], summary
assert summary["scanned"] == 1, summary
assert "--project=hugo-dev-test" in args, args
assert "severity>=WARNING" in args[2], args
PY
  then
    fail_test "$tname" "gcp_clean assertions failed"
    return
  fi

  # 2. Dirty Cloud Logging payload fails exit 1 naming gcp:hugo-cloud-api and excludes kube-system.
  local rc=0
  local dirty_out=""
  dirty_out="$(
    GCLOUD_BIN="$mock_dirty" \
    READY_SKIP_GCLOUD_CONFIG=1 \
    NO_IMPERSONATE=1 \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" --env dev --project hugo-dev-test --since-seconds 600 --json
  )" || rc=$?
  if [ "$rc" -ne 1 ]; then
    fail_test "$tname" "expected exit 1 on gcp_dirty.json, got rc=$rc output=$dirty_out"
    return
  fi
  if ! python3 - "$dirty_out" <<'PY'
import json, sys
summary = json.loads(sys.argv[1])
assert summary["ok"] is False, summary
assert summary["scanned"] == 1, summary
assert len(summary["unexpected"]) == 1, summary
item = summary["unexpected"][0]
assert item["source"] == "gcp:hugo-cloud-api", item
assert item["severity"] == "ERROR", item
assert "cloud sql connection refused" in item["message"], item
PY
  then
    fail_test "$tname" "gcp_dirty assertions failed: $dirty_out"
    return
  fi

  # 3. Ready hook on ENV=dev propagates --project and emits valid JSON on pass/fail.
  local hook_pass=""
  if ! hook_pass="$(
    ENV=dev \
    PROJECT=hugo-dev-test \
    GCLOUD_BIN="$mock_clean" \
    READY_SKIP_GCLOUD_CONFIG=1 \
    NO_IMPERSONATE=1 \
      bash "$READY_HOOK"
  )"; then
    fail_test "$tname" "65-clean-logs.sh failed on ENV=dev clean: $hook_pass"
    return
  fi
  if ! python3 - "$hook_pass" <<'PY'
import json, sys
doc = json.loads(sys.argv[1].strip())
assert doc["id"] == "clean-logs" and doc["ok"] is True and doc["status"] == "ok", doc
PY
  then
    fail_test "$tname" "65-clean-logs.sh ENV=dev clean JSON mismatch: $hook_pass"
    return
  fi

  # 4. Carried CR-014 fix: explicit --project overrides foreign TF backend.hcl SA via sub_env["PROJECT"].
  local fake_tf="${TMP_DIR}/tf-envs"
  mkdir -p "${fake_tf}/dev"
  cat >"${fake_tf}/dev/backend.hcl" <<'HCL'
bucket = "hugo-other-99-hugo-tfstate"
impersonate_service_account = "deployer@hugo-other-99.iam.gserviceaccount.com"
HCL
  if ! GCLOUD_BIN="$mock_clean" \
    TF_ENVS_DIR="$fake_tf" \
    PROJECT="hugo-other-99" \
    READY_SKIP_GCLOUD_CONFIG=1 \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" --env dev --project hugo-dev-override --since-seconds 600 --json >/dev/null; then
    fail_test "$tname" "cloud check failed with explicit --project override"
    return
  fi
  if ! python3 - "$args_clean" <<'PY'
import json, pathlib, sys
args = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert "--project=hugo-dev-override" in args, args
assert not any(a.startswith("--impersonate-service-account=") for a in args), f"foreign SA leaked: {args}"
PY
  then
    fail_test "$tname" "foreign backend.hcl SA was not rejected under --project override"
    return
  fi

  pass_test "$tname"
}

test_AC1_clean_logs_selftest_passes_in_ci
test_AC2_clean_local_stack_and_verify_pass
test_AC3_injected_warn_or_error_fails_naming_source_and_record
test_AC4_cloud_logging_filters_hugo_services_and_fails_on_unexpected

printf '\n[clean-logs-test] passed=%d failed=%d\n' "$PASSED" "$FAILURES"
[ "$FAILURES" -eq 0 ]
