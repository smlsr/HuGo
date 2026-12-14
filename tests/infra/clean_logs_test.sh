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

MOCK_DOCKER_BIN="${TMP_DIR}/mock-docker"
cat >"$MOCK_DOCKER_BIN" <<'PY'
#!/usr/bin/env python3
import json, os, pathlib, sys
pathlib.Path(os.environ["MOCK_DOCKER_ARGS_OUT"]).write_text(json.dumps(sys.argv[1:]), encoding="utf-8")
pathlib.Path(os.environ["MOCK_DOCKER_ENV_OUT"]).write_text(
    json.dumps({"COMPOSE_PROJECT_NAME": os.environ.get("COMPOSE_PROJECT_NAME", "")}),
    encoding="utf-8",
)
sys.stdout.write(pathlib.Path(os.environ["MOCK_DOCKER_LOG_FILE"]).read_text(encoding="utf-8"))
PY
chmod +x "$MOCK_DOCKER_BIN"

MOCK_GCLOUD_BIN="${TMP_DIR}/mock-gcloud"
cat >"$MOCK_GCLOUD_BIN" <<'PY'
#!/usr/bin/env python3
import json, os, pathlib, sys
pathlib.Path(os.environ["MOCK_GCLOUD_ARGS_OUT"]).write_text(json.dumps(sys.argv[1:]), encoding="utf-8")
sys.stdout.write(pathlib.Path(os.environ["MOCK_GCLOUD_JSON_FILE"]).read_text(encoding="utf-8"))
PY
chmod +x "$MOCK_GCLOUD_BIN"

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
  local args_out="${TMP_DIR}/docker-clean-args.json"
  local env_out="${TMP_DIR}/docker-clean-env.json"
  local report_json="${TMP_DIR}/report-clean.json"
  local report_html="${TMP_DIR}/report-clean.html"

  cat >"$report_json" <<'JSON'
{
  "schema_version": "1.0",
  "generated_at": "2026-12-12T16:00:00Z",
  "env": "local",
  "base_url": "https://hugo.localtest.me",
  "version": "0.1.0.1.abcdef123",
  "commit": "abcdef123",
  "passed": true,
  "summary": {"total": 1, "passed": 1, "failed": 0, "skipped": 0, "playwright": 0, "api": 1, "data": 0},
  "cases": [{"id": "smoke-1", "name": "Smoke", "source": "api", "status": "pass", "duration_ms": 12}]
}
JSON

  local json_out=""
  if ! json_out="$(
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="${FIXTURES}/compose_clean.log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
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

  if ! python3 - "$json_out" "$args_out" "$env_out" "$report_json" "$report_html" <<'PY'
import json, pathlib, sys
summary = json.loads(sys.argv[1])
args = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))
env = json.loads(pathlib.Path(sys.argv[3]).read_text(encoding="utf-8"))
report = json.loads(pathlib.Path(sys.argv[4]).read_text(encoding="utf-8"))
html_doc = pathlib.Path(sys.argv[5]).read_text(encoding="utf-8")

assert summary["ok"] is True, summary
assert summary["unexpected"] == [], summary
assert summary["scanned"] == 13, summary
assert args[:3] == ["compose", "-p", "hugo-custom-proj"], args
assert env["COMPOSE_PROJECT_NAME"] == "hugo-custom-proj", env
assert report["passed"] is True, report
assert report["summary"]["total"] == 2 and report["summary"]["passed"] == 2 and report["summary"]["data"] == 1, report
clean_case = [c for c in report["cases"] if c["id"] == "clean-logs"][0]
assert clean_case["status"] == "pass" and "error" not in clean_case, clean_case
assert "STATUS: PASS" in html_doc and "<code>clean-logs</code>" in html_doc and 'id="failures"' not in html_doc, html_doc
assert '<div class="label">Failed</div><div class="value">0</div>' in html_doc, html_doc
assert '<div class="label">Skipped</div><div class="value">0</div>' in html_doc, html_doc
assert '<div class="label">Playwright</div><div class="value">0</div>' in html_doc, html_doc
PY
  then
    fail_test "$tname" "clean local summary/compose/report assertions failed"
    return
  fi

  local hook_out=""
  if ! hook_out="$(
    ENV=local \
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="${FIXTURES}/compose_clean.log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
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

  if ! DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="${FIXTURES}/compose_clean.log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
    make -s -C "$REPO_ROOT" verify-clean-logs \
      ENV=local \
      VERIFY_CLEAN_LOGS_ARGS="--since-seconds=0 --otel-log-file=${FIXTURES}/otel_clean.jsonl" \
      >"${TMP_DIR}/make-clean.out" 2>&1; then
    fail_test "$tname" "make verify-clean-logs failed: $(cat "${TMP_DIR}/make-clean.out")"
    return
  fi

  # Unavoidable local Compose third-party startup notices pass while ERRORs and first-party WARNs still fail closed.
  local upstream_clean_log="${TMP_DIR}/compose_upstream_notices.log"
  cat >"$upstream_clean_log" <<'LOG'
redis-1         | 1:C 13 Dec 2026 13:52:45.475 # WARNING Memory overcommit must be enabled! Without it, a background save or replication may fail under low memory condition.
postgres-1      | 2026-12-13 13:52:45.812 UTC [34] WARNING:  no usable system locales were found
postgres-1      | initdb: warning: enabling "trust" authentication for local connections
caddy-1         | {"level":"warn","ts":1797169965.5499704,"logger":"tls","msg":"stapling OCSP","identifiers":["hugo.localtest.me"]}
hugo-bifrost-1  | {"level":"warn","time":"2026-12-13T13:53:00Z","message":"git binary not found — Claude Code / Codex marketplace routes disabled"}
LOG
  if ! DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="$upstream_clean_log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" --env local --since-seconds 0 --otel-log-file "${FIXTURES}/otel_clean.jsonl" --json \
      >"${TMP_DIR}/upstream-clean.json"; then
    fail_test "$tname" "expected local upstream startup notices to pass: $(cat "${TMP_DIR}/upstream-clean.json")"
    return
  fi

  local upstream_err_log="${TMP_DIR}/compose_upstream_err.log"
  cat >"$upstream_err_log" <<'LOG'
postgres-1      | 2026-12-13 13:54:03.119 UTC [195] ERROR:  duplicate key value violates unique constraint "uq_usage_budgets_account_bot"
hugo-cloud-api-1 | {"level":"warn","msg":"git binary not found — Claude Code / Codex marketplace routes disabled"}
LOG
  local upstream_rc=0
  local upstream_err_json=""
  upstream_err_json="$(
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="$upstream_err_log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" --env local --since-seconds 0 --otel-log-file "${FIXTURES}/otel_clean.jsonl" --json
  )" || upstream_rc=$?
  if [ "$upstream_rc" -ne 1 ] || ! python3 - "$upstream_err_json" <<'PY'
import json, sys
summary = json.loads(sys.argv[1])
assert summary["ok"] is False and len(summary["unexpected"]) == 2, summary
sources = {u["source"] for u in summary["unexpected"]}
assert sources == {"docker:postgres-1", "docker:hugo-cloud-api-1"}, sources
PY
  then
    fail_test "$tname" "expected postgres ERROR and first-party WARN to fail closed (rc=$upstream_rc): $upstream_err_json"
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
  local args_out="${TMP_DIR}/docker-dirty-args.json"
  local env_out="${TMP_DIR}/docker-dirty-env.json"
  local report_json="${TMP_DIR}/report-dirty.json"
  local report_html="${TMP_DIR}/report-dirty.html"

  cat >"$report_json" <<'JSON'
{
  "schema_version": "1.0",
  "generated_at": "2026-12-12T16:00:00Z",
  "env": "local",
  "base_url": "https://hugo.localtest.me",
  "version": "0.1.0.1.abcdef123",
  "commit": "abcdef123",
  "passed": true,
  "summary": {"total": 1, "passed": 1, "failed": 0, "skipped": 0, "playwright": 0, "api": 1, "data": 0},
  "cases": [{"id": "smoke-1", "name": "Smoke", "source": "api", "status": "pass", "duration_ms": 12}]
}
JSON
  printf '<html><body>stale pass</body></html>\n' >"$report_html"

  # 1. Fail-closed by default (no allowlist): all 4 WARN/ERROR findings reported + HTML report updated.
  local rc=0
  local dirty_json=""
  dirty_json="$(
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="${FIXTURES}/compose_dirty.log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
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

  if ! python3 - "$dirty_json" "$report_json" "$report_html" <<'PY'
import json, pathlib, sys
summary = json.loads(sys.argv[1])
report = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))
html_doc = pathlib.Path(sys.argv[3]).read_text(encoding="utf-8")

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
assert "STATUS: FAIL" in html_doc and 'id="failures"' in html_doc, html_doc
assert "<code>clean-logs</code>" in html_doc and "docker:hugo-cloud-hub-1" in html_doc, html_doc
assert "stale pass" not in html_doc, html_doc
PY
  then
    fail_test "$tname" "dirty local findings/report/HTML assertions failed"
    return
  fi

  # 2. Explicit allowlist manifest uses anchored message patterns, never matching source/severity prefix.
  rc=0
  local allow_json=""
  allow_json="$(
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="${FIXTURES}/compose_dirty.log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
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

  local prefix_allow="${TMP_DIR}/prefix-allow.yaml"
  cat >"$prefix_allow" <<'YAML'
version: 1
entries:
  - source: "^docker:hugo-cloud-hub-1$"
    pattern: "hugo-cloud-hub-1"
  - pattern: "ERROR"
YAML
  rc=0
  local prefix_json=""
  prefix_json="$(
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="${FIXTURES}/compose_dirty.log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" \
        --env local \
        --since-seconds 0 \
        --otel-log-file "${FIXTURES}/otel_dirty.jsonl" \
        --allowlist-file "$prefix_allow" \
        --json
  )" || rc=$?
  if [ "$rc" -ne 1 ] || ! python3 - "$prefix_json" <<'PY'
import json, sys
summary = json.loads(sys.argv[1])
assert summary["allowed_count"] == 0 and len(summary["unexpected"]) == 4, summary
PY
  then
    fail_test "$tname" "structured allowlist pattern unexpectedly matched source/severity prefix"
    return
  fi

  # 3. Invalid regex, missing allowlist file, and malformed manifests all fail closed with exit 2.
  rc=0
  DOCKER_BIN="$MOCK_DOCKER_BIN" python3 "$CHECKER" --env local --allow "[unclosed" >/dev/null 2>&1 || rc=$?
  if [ "$rc" -ne 2 ]; then
    fail_test "$tname" "invalid --allow regex expected exit 2, got rc=$rc"
    return
  fi
  rc=0
  DOCKER_BIN="$MOCK_DOCKER_BIN" python3 "$CHECKER" --env local --allowlist-file "${TMP_DIR}/missing.yaml" >/dev/null 2>&1 || rc=$?
  if [ "$rc" -ne 2 ]; then
    fail_test "$tname" "missing --allowlist-file expected exit 2, got rc=$rc"
    return
  fi

  local bad_unknown_key="${TMP_DIR}/bad-unknown-key.json"
  printf '{"entries":[{"pattern":"ok","typo_field":"x"}]}\n' >"$bad_unknown_key"
  local bad_blank_source="${TMP_DIR}/bad-blank-source.yaml"
  printf 'version: 1\nentries:\n  - source: ""\n    pattern: "ok"\n' >"$bad_blank_source"
  local bad_no_entries="${TMP_DIR}/bad-no-entries.json"
  printf '{"version": 1}\n' >"$bad_no_entries"
  local bad_yaml_line="${TMP_DIR}/bad-yaml-line.yaml"
  printf 'not a yaml mapping\n' >"$bad_yaml_line"

  local bad_file=""
  for bad_file in "$bad_unknown_key" "$bad_blank_source" "$bad_no_entries" "$bad_yaml_line"; do
    rc=0
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="${FIXTURES}/compose_clean.log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
      python3 "$CHECKER" --env local --allowlist-file "$bad_file" >/dev/null 2>&1 || rc=$?
    if [ "$rc" -ne 2 ]; then
      fail_test "$tname" "malformed allowlist ${bad_file} expected exit 2, got rc=$rc"
      return
    fi
  done

  # 4. Ready drop-in stays valid single-line JSON even when logs carry CR/ANSI/quotes.
  local nasty_log="${TMP_DIR}/nasty.log"
  printf 'hugo-cloud-api-1 | \033[31mERROR\033[0m "boom"\r\n' >"$nasty_log"
  rc=0
  local nasty_out=""
  nasty_out="$(
    ENV=local \
    DOCKER_BIN="$MOCK_DOCKER_BIN" \
    MOCK_DOCKER_LOG_FILE="$nasty_log" \
    MOCK_DOCKER_ARGS_OUT="$args_out" \
    MOCK_DOCKER_ENV_OUT="$env_out" \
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
  local args_clean="${TMP_DIR}/gcloud-clean-args.json"
  local args_dirty="${TMP_DIR}/gcloud-dirty-args.json"

  # 1. Clean Cloud Logging payload (kube-system coredns + GKE Autopilot kube-system otel-collector + HuGo INFO) passes.
  local clean_out=""
  if ! clean_out="$(
    GCLOUD_BIN="$MOCK_GCLOUD_BIN" \
    MOCK_GCLOUD_JSON_FILE="${FIXTURES}/gcp_clean.json" \
    MOCK_GCLOUD_ARGS_OUT="$args_clean" \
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
assert '(NOT resource.labels.namespace_name:* OR resource.labels.namespace_name=~"^hugo($|-)")' in args[2], args[2]
assert 'resource.labels.container_name=~"^(hugo|bifrost|hugo-otel)"' in args[2], args[2]
PY
  then
    fail_test "$tname" "gcp_clean assertions failed"
    return
  fi

  # 2. Dirty Cloud Logging payload fails exit 1 naming gcp:hugo-cloud-api and excludes kube-system coredns + otel-collector.
  local rc=0
  local dirty_out=""
  dirty_out="$(
    GCLOUD_BIN="$MOCK_GCLOUD_BIN" \
    MOCK_GCLOUD_JSON_FILE="${FIXTURES}/gcp_dirty.json" \
    MOCK_GCLOUD_ARGS_OUT="$args_dirty" \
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
    GCLOUD_BIN="$MOCK_GCLOUD_BIN" \
    MOCK_GCLOUD_JSON_FILE="${FIXTURES}/gcp_clean.json" \
    MOCK_GCLOUD_ARGS_OUT="$args_clean" \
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
  if ! GCLOUD_BIN="$MOCK_GCLOUD_BIN" \
    MOCK_GCLOUD_JSON_FILE="${FIXTURES}/gcp_clean.json" \
    MOCK_GCLOUD_ARGS_OUT="$args_clean" \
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

  # 5. GKE fluentbit stamps stderr lines severity=ERROR; honor explicit non-problem structured text levels
  #    (e.g. nginx [notice] graceful shutdown) while still failing real [error] stderr lines.
  local fluentbit_notice_json="${TMP_DIR}/gcp_fluentbit_notice.json"
  local fluentbit_error_json="${TMP_DIR}/gcp_fluentbit_error.json"
  cat >"$fluentbit_notice_json" <<'JSON'
[
  {
    "severity": "ERROR",
    "resource": {"labels": {"namespace_name": "hugo", "container_name": "hugo-web"}},
    "textPayload": "2026/12/13 18:00:00 [notice] 1#1: signal 15 (SIGTERM) received, exiting"
  }
]
JSON
  cat >"$fluentbit_error_json" <<'JSON'
[
  {
    "severity": "ERROR",
    "resource": {"labels": {"namespace_name": "hugo", "container_name": "hugo-web"}},
    "textPayload": "2026/12/13 18:00:00 [error] 1#1: upstream timed out"
  }
]
JSON
  if ! GCLOUD_BIN="$MOCK_GCLOUD_BIN" \
    MOCK_GCLOUD_JSON_FILE="$fluentbit_notice_json" \
    MOCK_GCLOUD_ARGS_OUT="$args_clean" \
    READY_SKIP_GCLOUD_CONFIG=1 \
    NO_IMPERSONATE=1 \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" --env dev --project hugo-dev-test --since-seconds 600 --json >/dev/null; then
    fail_test "$tname" "nginx [notice] textPayload stamped severity=ERROR by fluentbit should be skipped"
    return
  fi
  local fb_rc=0
  GCLOUD_BIN="$MOCK_GCLOUD_BIN" \
    MOCK_GCLOUD_JSON_FILE="$fluentbit_error_json" \
    MOCK_GCLOUD_ARGS_OUT="$args_dirty" \
    READY_SKIP_GCLOUD_CONFIG=1 \
    NO_IMPERSONATE=1 \
    CLEAN_LOGS_ALLOWLIST= \
    CLEAN_LOGS_ALLOWLIST_FILE= \
      python3 "$CHECKER" --env dev --project hugo-dev-test --since-seconds 600 --json >/dev/null || fb_rc=$?
  if [ "$fb_rc" -ne 1 ]; then
    fail_test "$tname" "nginx [error] textPayload stamped severity=ERROR must still fail (got rc=$fb_rc)"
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
