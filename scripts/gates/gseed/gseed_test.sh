#!/usr/bin/env bash
# Offline test suite for Gate G-SEED (`scripts/gates/gseed.sh` & `scripts/gates/seed_coverage.py`).
# Exercises AC-1..AC-4 deterministically without Docker, live Postgres, or mutating gates/G-SEED.json.
set -euo pipefail

export PYTHONDONTWRITEBYTECODE=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
GSEED_SCRIPT="${REPO_ROOT}/scripts/gates/gseed.sh"
COVERAGE_PY="${REPO_ROOT}/scripts/gates/seed_coverage.py"
UNIT_TEST_PY="${SCRIPT_DIR}/test_seed_coverage.py"
EXCLUSIONS_YAML="${SCRIPT_DIR}/exclusions.yaml"

PASSED=0
FAILURES=0

pass_test() {
  printf '[gseed-test] PASS %s\n' "$1"
  PASSED=$((PASSED + 1))
}

fail_test() {
  printf '[gseed-test] FAIL %s: %s\n' "$1" "$2" >&2
  FAILURES=$((FAILURES + 1))
}

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-gseed-test.XXXXXX")"
chmod 700 "$TMP_ROOT"
MOCK_PIDS=()
cleanup() {
  for pid in "${MOCK_PIDS[@]:-}"; do
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT INT TERM

# Start a background mock ingress server (using test_seed_coverage.MockIngressServer)
# and print "<pid> <port>" via a ready file.
start_mock_ingress() {
  local mode="$1"
  local ready_file="$2"
  python3 - "$REPO_ROOT" "$UNIT_TEST_PY" "$mode" "$ready_file" <<'PY' &
import importlib.util, pathlib, signal, sys, time

repo_root = pathlib.Path(sys.argv[1])
test_py = pathlib.Path(sys.argv[2])
mode = sys.argv[3]
ready_file = pathlib.Path(sys.argv[4])

spec = importlib.util.spec_from_file_location("gseed_mock_mod", str(test_py))
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)

manifest_data = mod.seed_coverage.load_seed_manifests(repo_root / "seed/manifests")
personas = mod.seed_coverage.extract_seeded_personas(manifest_data)

kwargs = {"personas": personas}
if mode == "three_bots":
    kwargs["owner_bots"] = [
        {"id": "01J0SEED0000000000000B0T01", "name": "atlas"},
        {"id": "01J0SEED0000000000000B0T02", "name": "scout"},
        {"id": "01J0SEED0000000000000B0T03", "name": "ledger"},
    ]
elif mode == "foreign_leak":
    kwargs["owner_bots"] = [
        {"id": "01J0SEED0000000000000B0T01", "name": "atlas"},
        {"id": "01J0SEED0000000000000B0T02", "name": "scout"},
        {"id": "01J0SEED0000000000000B0T03", "name": "ledger"},
        {"id": "01J0SEED0000000000000B0T04", "name": "relay"},
        {"id": "01J0SEED0000000000000B0T11", "name": "nova"},
    ]
elif mode == "refuse_persona":
    kwargs["refuse_email"] = "member@globex.test"
    kwargs["refuse_body"] = '{"code":"invalid_credentials","detail":"refused member@globex.test Bearer leak-tok-999 eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.leak"}'
elif mode == "web_503":
    kwargs["web_root_status"] = 503

stop = False
def _handle(_sig, _frame):
    global stop
    stop = True

signal.signal(signal.SIGTERM, _handle)
signal.signal(signal.SIGINT, _handle)

with mod.MockIngressServer(**kwargs) as srv:
    ready_file.write_text(f"{srv.port}\n", encoding="utf-8")
    while not stop:
        time.sleep(0.05)
PY
  local pid=$!
  MOCK_PIDS+=("$pid")
  local waited=0
  while [ ! -s "$ready_file" ] && [ "$waited" -lt 100 ]; do
    sleep 0.05
    waited=$((waited + 1))
  done
  if [ ! -s "$ready_file" ]; then
    echo "mock ingress failed to start (mode=${mode})" >&2
    return 1
  fi
}

make_stub_make() {
  local stub_path="$1"
  local log_path="$2"
  cat >"$stub_path" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "\$*" >> "${log_path}"
if [ "\${1:-}" = "--no-print-directory" ]; then
  shift
fi
case "\${1:-}" in
  version)
    printf '0.1.0.42.abcdef123\n'
    ;;
  up)
    printf 'stack up ok\n'
    ;;
  seed)
    printf 'seed reset ok\n'
    ;;
  *)
    printf 'unexpected make target: %s\n' "\$*" >&2
    exit 2
    ;;
esac
EOF
  chmod +x "$stub_path"
}

# Run Python unittest suite first (covers fine-grained AC1..AC4 edge cases)
if ! python3 -m unittest discover -s "$SCRIPT_DIR" -p 'test_*.py' -v; then
  fail_test "python_unittest_suite" "test_seed_coverage.py reported failures"
fi

# ---------------------------------------------------------------------------
# AC-1: Full seed coverage + all 11 personas sign in + gates/G-SEED.json pass
# ---------------------------------------------------------------------------
test_AC1_gseed_all_eleven_personas_signin_and_full_coverage() {
  local tname="test_AC1_gseed_all_eleven_personas_signin_and_full_coverage"
  local work="${TMP_ROOT}/ac1"
  mkdir -p "$work"
  local ready_file="${work}/port"
  local make_log="${work}/make.log"
  local stub_make="${work}/fake-make"
  local out_json="${work}/G-SEED.json"

  start_mock_ingress "happy" "$ready_file" || { fail_test "$tname" "failed to start mock ingress"; return; }
  local port
  port="$(tr -d '[:space:]' <"$ready_file")"
  make_stub_make "$stub_make" "$make_log"

  local run_out="${work}/stdout"
  local run_err="${work}/stderr"
  if ! GSEED_MAKE_BIN="$stub_make" bash "$GSEED_SCRIPT" \
      --base-url "http://127.0.0.1:${port}" \
      --out "$out_json" >"$run_out" 2>"$run_err"; then
    fail_test "$tname" "gseed.sh exited non-zero: $(cat "$run_err")"
    return
  fi

  if ! python3 - "$out_json" "$make_log" <<'PY'
import json, pathlib, sys

doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
make_calls = [ln.strip() for ln in pathlib.Path(sys.argv[2]).read_text(encoding="utf-8").splitlines() if ln.strip()]

assert doc["gate"] == "G-SEED", f"unexpected gate: {doc.get('gate')}"
assert doc["ticket"] == "G-SEED", f"unexpected ticket: {doc.get('ticket')}"
assert doc["ok"] is True, f"expected ok=true, got {doc}"
assert doc["status"] == "pass", f"expected status=pass, got {doc.get('status')}"
assert doc["version"] == "0.1.0.42.abcdef123", f"unexpected version: {doc.get('version')}"
assert doc["failures"] == [], f"unexpected failures: {doc.get('failures')}"

# Verify make targets invoked in exact order
assert make_calls == [
    "--no-print-directory version",
    "up",
    "seed -- --reset",
], f"unexpected make invocations: {make_calls}"

# Verify coverage
cov = doc["coverage"]
assert cov["ok"] is True
assert cov["uncovered_tables"] == []
assert cov["roles"]["uncovered_roles"] == []
assert cov["screens"]["uncovered"] == []
assert cov["personas"]["uncovered"] == []

# Verify 11 personas
per = doc["personas"]
assert per["ok"] is True
assert per["expected_count"] == 11
assert per["signed_in_count"] == 11
assert len(per["results"]) == 11
assert all(r["ok"] is True and r["sso_status"] == 200 and r["me_status"] == 200 for r in per["results"])

# Verify 4 bots for owner@acme.test
bots = doc["ownerBots"]
assert bots["ok"] is True
assert bots["web_root_status"] == 200
assert bots["api_bots_status"] == 200
assert bots["observed_bots"] == ["atlas", "ledger", "relay", "scout"]
assert bots["missing_bots"] == []
assert bots["unexpected_foreign_bots"] == []
PY
  then
    fail_test "$tname" "G-SEED.json assertions failed"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC-2: Uncovered table without manifest or exclusion fails closed naming table
# ---------------------------------------------------------------------------
test_AC2_gseed_uncovered_table_fails_closed_naming_table() {
  local tname="test_AC2_gseed_uncovered_table_fails_closed_naming_table"
  local work="${TMP_ROOT}/ac2"
  mkdir -p "$work"
  local ready_file="${work}/port"
  local stub_make="${work}/fake-make"
  local make_log="${work}/make.log"
  local out_json="${work}/G-SEED.json"

  # Build mutated repo copy with an uncovered table in SCHEMA.md and a second one in migrations
  python3 - "$REPO_ROOT" "$work/repo" <<'PY'
import pathlib, shutil, sys

src_root = pathlib.Path(sys.argv[1])
dst_root = pathlib.Path(sys.argv[2])
for rel in (
    "docs/spec/SCHEMA.md",
    "docs/spec/SCREENS.md",
    "docs/spec/AUTH-TENANCY.md",
    "docs/spec/SEED.md",
    "config/casbin/policy.csv",
    "fixtures/data/idp/users.yaml",
    "scripts/gates/gseed/exclusions.yaml",
):
    dst = dst_root / rel
    dst.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(src_root / rel, dst)
shutil.copytree(src_root / "db/migrations", dst_root / "db/migrations")
shutil.copytree(src_root / "seed/manifests", dst_root / "seed/manifests")

schema_p = dst_root / "docs/spec/SCHEMA.md"
schema_p.write_text(
    schema_p.read_text(encoding="utf-8").replace(
        "| `accounts` | global |",
        "| `accounts` | global |\n| `orphan_unseeded_widgets` | tenant | `id` ulid pk |",
        1,
    ),
    encoding="utf-8",
)
PY

  start_mock_ingress "happy" "$ready_file" || { fail_test "$tname" "failed to start mock ingress"; return; }
  local port
  port="$(tr -d '[:space:]' <"$ready_file")"
  make_stub_make "$stub_make" "$make_log"

  local run_err="${work}/stderr"
  set +e
  GSEED_MAKE_BIN="$stub_make" bash "$GSEED_SCRIPT" \
    --repo-root "$work/repo" \
    --base-url "http://127.0.0.1:${port}" \
    --out "$out_json" >/dev/null 2>"$run_err"
  local rc=$?
  set -e

  if [ "$rc" -eq 0 ]; then
    fail_test "$tname" "expected non-zero exit when table orphan_unseeded_widgets lacks manifest and exclusion"
    return
  fi

  if ! grep -q "orphan_unseeded_widgets" "$run_err"; then
    fail_test "$tname" "stderr did not name uncovered table orphan_unseeded_widgets: $(cat "$run_err")"
    return
  fi

  if ! python3 - "$out_json" <<'PY'
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert doc["ok"] is False
assert doc["status"] == "fail"
assert "orphan_unseeded_widgets" in doc["coverage"]["uncovered_tables"]
assert any("orphan_unseeded_widgets" in f["detail"] for f in doc["failures"])
PY
  then
    fail_test "$tname" "G-SEED.json did not record orphan_unseeded_widgets failure"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC-3: Ingress 4-bot check for owner@acme.test (missing bot, leak, web 503,
# and zero secret/email leak on auth refusal)
# ---------------------------------------------------------------------------
test_AC3_gseed_ingress_four_bots_and_auth_refusal_redaction() {
  local tname="test_AC3_gseed_ingress_four_bots_and_auth_refusal_redaction"
  local work="${TMP_ROOT}/ac3"
  mkdir -p "$work"
  local stub_make="${work}/fake-make"
  local make_log="${work}/make.log"
  make_stub_make "$stub_make" "$make_log"

  # 3a: Only 3 bots returned -> fails naming missing bot `relay`
  local ready_3="${work}/port3"
  local out_3="${work}/gseed-3.json"
  local err_3="${work}/err-3"
  start_mock_ingress "three_bots" "$ready_3" || { fail_test "$tname" "failed to start three_bots mock"; return; }
  local port_3
  port_3="$(tr -d '[:space:]' <"$ready_3")"
  set +e
  GSEED_MAKE_BIN="$stub_make" bash "$GSEED_SCRIPT" \
    --skip-up --skip-seed \
    --base-url "http://127.0.0.1:${port_3}" \
    --out "$out_3" >/dev/null 2>"$err_3"
  local rc_3=$?
  set -e
  if [ "$rc_3" -eq 0 ]; then
    fail_test "$tname" "expected failure when only 3 bots returned"
    return
  fi
  if ! python3 - "$out_3" <<'PY'
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert doc["ok"] is False
assert doc["ownerBots"]["ok"] is False
assert doc["ownerBots"]["missing_bots"] == ["relay"]
PY
  then
    fail_test "$tname" "3-bot failure evidence mismatch"
    return
  fi

  # 3b: Cross-tenant foreign bot `nova` returned -> fails naming `nova`
  local ready_leak="${work}/port_leak"
  local out_leak="${work}/gseed-leak.json"
  start_mock_ingress "foreign_leak" "$ready_leak" || { fail_test "$tname" "failed to start foreign_leak mock"; return; }
  local port_leak
  port_leak="$(tr -d '[:space:]' <"$ready_leak")"
  set +e
  GSEED_MAKE_BIN="$stub_make" bash "$GSEED_SCRIPT" \
    --skip-up --skip-seed \
    --base-url "http://127.0.0.1:${port_leak}" \
    --out "$out_leak" >/dev/null 2>&1
  local rc_leak=$?
  set -e
  if [ "$rc_leak" -eq 0 ]; then
    fail_test "$tname" "expected failure on cross-tenant foreign bot leak"
    return
  fi
  if ! python3 - "$out_leak" <<'PY'
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert doc["ok"] is False
assert doc["ownerBots"]["unexpected_foreign_bots"] == ["nova"]
PY
  then
    fail_test "$tname" "foreign bot leak evidence mismatch"
    return
  fi

  # 3c: Persona auth refusal MUST NOT leak email, Bearer token, or JWT into G-SEED.json or stderr
  local ready_ref="${work}/port_ref"
  local out_ref="${work}/gseed-ref.json"
  local err_ref="${work}/err-ref"
  start_mock_ingress "refuse_persona" "$ready_ref" || { fail_test "$tname" "failed to start refuse_persona mock"; return; }
  local port_ref
  port_ref="$(tr -d '[:space:]' <"$ready_ref")"
  set +e
  GSEED_MAKE_BIN="$stub_make" bash "$GSEED_SCRIPT" \
    --skip-up --skip-seed \
    --base-url "http://127.0.0.1:${port_ref}" \
    --out "$out_ref" >/dev/null 2>"$err_ref"
  local rc_ref=$?
  set -e
  if [ "$rc_ref" -eq 0 ]; then
    fail_test "$tname" "expected failure when persona sign-in is refused"
    return
  fi
  if grep -qE 'member@globex\.test|leak-tok-999|eyJhbGciOiJIUzI1NiJ9' "$out_ref" "$err_ref"; then
    fail_test "$tname" "auth refusal leaked email or token in evidence/stderr"
    return
  fi

  # 3d: Web root `/` 503 -> fails ownerBots check
  local ready_503="${work}/port_503"
  local out_503="${work}/gseed-503.json"
  start_mock_ingress "web_503" "$ready_503" || { fail_test "$tname" "failed to start web_503 mock"; return; }
  local port_503
  port_503="$(tr -d '[:space:]' <"$ready_503")"
  set +e
  GSEED_MAKE_BIN="$stub_make" bash "$GSEED_SCRIPT" \
    --skip-up --skip-seed \
    --base-url "http://127.0.0.1:${port_503}" \
    --out "$out_503" >/dev/null 2>&1
  local rc_503=$?
  set -e
  if [ "$rc_503" -eq 0 ]; then
    fail_test "$tname" "expected failure when GET / returns 503"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC-4: Clean-checkout --dry-run contract, syntax, AC coverage, no G-SEED.json mutation
# ---------------------------------------------------------------------------
test_AC4_gseed_dry_run_clean_checkout_and_ac_coverage() {
  local tname="test_AC4_gseed_dry_run_clean_checkout_and_ac_coverage"
  local gate_json="${REPO_ROOT}/gates/G-SEED.json"
  local pre_exists=0
  [ -e "$gate_json" ] && pre_exists=1

  if ! bash -n "$GSEED_SCRIPT" "${SCRIPT_DIR}/gseed_test.sh"; then
    fail_test "$tname" "bash -n syntax check failed"
    return
  fi

  if [ ! -f "$COVERAGE_PY" ] || [ ! -f "$EXCLUSIONS_YAML" ]; then
    fail_test "$tname" "missing seed_coverage.py or exclusions.yaml"
    return
  fi

  if ! python3 "${REPO_ROOT}/scripts/testplan/coverage.py" --ticket G-SEED >/dev/null; then
    fail_test "$tname" "scripts/testplan/coverage.py --ticket G-SEED reported uncovered ACs"
    return
  fi

  # When invoked standalone (outside gseed.sh --dry-run), verify gseed.sh --dry-run exits 0 cleanly.
  if [ "${GSEED_IN_DRY_RUN:-0}" != "1" ]; then
    if ! bash "$GSEED_SCRIPT" --dry-run >/dev/null; then
      fail_test "$tname" "bash scripts/gates/gseed.sh --dry-run failed"
      return
    fi
  fi

  if [ "$pre_exists" -eq 0 ] && [ -e "$gate_json" ]; then
    fail_test "$tname" "--dry-run unexpectedly created gates/G-SEED.json"
    return
  fi

  pass_test "$tname"
}

test_AC1_gseed_all_eleven_personas_signin_and_full_coverage
test_AC2_gseed_uncovered_table_fails_closed_naming_table
test_AC3_gseed_ingress_four_bots_and_auth_refusal_redaction
test_AC4_gseed_dry_run_clean_checkout_and_ac_coverage

printf '\n[gseed-test] passed=%d failed=%d\n' "$PASSED" "$FAILURES"
[ "$FAILURES" -eq 0 ]
