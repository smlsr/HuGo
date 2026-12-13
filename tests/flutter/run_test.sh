#!/usr/bin/env bash
# Offline hermetic test suite for VER-FL-INTEG (AC1-AC4).
# Exercises tests/flutter/run.sh, tests/flutter/cases.yaml, tests/flutter/generate_cases.py,
# and `make verify AREA=flutter` using deterministic tool shims and a local mock ingress.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
RUN_SH="${SCRIPT_DIR}/run.sh"

TMP_ROOT="$(mktemp -d)"
MOCK_PID=""
cleanup() {
  if [ -n "$MOCK_PID" ]; then
    kill "$MOCK_PID" >/dev/null 2>&1 || true
    wait "$MOCK_PID" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT

# Minimal valid 1x1 RGBA PNG helper written via Python stdlib.
write_png_script() {
  local dest="$1"
  cat >"$dest" <<'EOF'
#!/usr/bin/env python3
import sys
PNG = bytes([
    0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
    0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
    0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
    0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4,
    0x89, 0x00, 0x00, 0x00, 0x0A, 0x49, 0x44, 0x41,
    0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
    0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00,
    0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE,
    0x42, 0x60, 0x82,
])
if len(sys.argv) > 1 and sys.argv[1] != "-":
    with open(sys.argv[1], "wb") as fh:
        fh.write(PNG)
else:
    sys.stdout.buffer.write(PNG)
EOF
  chmod +x "$dest"
}

start_mock_ingress() {
  local port_file="${TMP_ROOT}/mock_port"
  python3 - "$port_file" <<'PYEOF' >/dev/null 2>&1 &
import http.server, json, sys

port_file = sys.argv[1]

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path in ("/_ready/ingress", "/healthz"):
            body = json.dumps({"status": "ok"}).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(404)
            self.end_headers()
    def log_message(self, fmt, *args):
        pass

srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(port_file, "w", encoding="utf-8") as fh:
    fh.write(str(srv.server_address[1]))
srv.serve_forever()
PYEOF
  MOCK_PID=$!
  local i=0
  while [ ! -s "$port_file" ] && [ "$i" -lt 50 ]; do
    sleep 0.05
    i=$((i + 1))
  done
  cat "$port_file"
}

make_fake_shims() {
  local bin_dir="$1"
  local call_log="$2"
  mkdir -p "$bin_dir"
  write_png_script "${bin_dir}/write-png"

  cat >"${bin_dir}/hugod" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
  chmod +x "${bin_dir}/hugod"

  cat >"${bin_dir}/xvfb-run" <<EOF
#!/usr/bin/env bash
set -euo pipefail
echo "xvfb-run \$*" >>"${call_log}"
while [ "\$#" -gt 0 ]; do
  case "\$1" in
    -a) shift ;;
    -s) shift 2 ;;
    --) shift; break ;;
    -*) shift ;;
    *) break ;;
  esac
done
export DISPLAY=":99"
exec "\$@"
EOF
  chmod +x "${bin_dir}/xvfb-run"

  cat >"${bin_dir}/flutter" <<EOF
#!/usr/bin/env bash
set -euo pipefail
device=""
test_file=""
has_version=0
has_live=0
prev=""
for arg in "\$@"; do
  if [ "\$prev" = "-d" ]; then
    device="\$arg"
  fi
  case "\$arg" in
    --dart-define=HUGO_VERSION=*) has_version=1 ;;
    --dart-define=INTEGRATION_LIVE=true) has_live=1 ;;
    integration_test/*_test.dart) test_file="\$arg" ;;
  esac
  prev="\$arg"
done
echo "flutter device=\${device} test=\${test_file} version=\${has_version} live=\${has_live} hugod=\${HUGOD_BIN:-}" >>"${call_log}"
if [ -n "\${FAKE_FLUTTER_FAIL_TEST:-}" ] && [ "\$test_file" = "\${FAKE_FLUTTER_FAIL_TEST}" ]; then
  echo "simulated failure for \${test_file} with Bearer should_be_redacted_token" >&2
  exit 1
fi
# Desktop writes screenshot directly; Android leaves it empty so run.sh exercises adb screencap fallback.
if [ "\$device" = "linux" ] && [ -n "\${HUGO_SCREENSHOT_PATH:-}" ] && [ "\${FAKE_SKIP_DESKTOP_SHOT:-0}" != "1" ]; then
  "${bin_dir}/write-png" "\${HUGO_SCREENSHOT_PATH}"
fi
exit 0
EOF
  chmod +x "${bin_dir}/flutter"

  cat >"${bin_dir}/adb" <<EOF
#!/usr/bin/env bash
set -euo pipefail
state_file="\${FAKE_ADB_STATE_FILE:-}"
case "\${1:-}" in
  devices)
    echo "List of devices attached"
    if [ -n "\$state_file" ] && [ ! -f "\$state_file" ]; then
      exit 0
    fi
    echo "emulator-5554	device"
    exit 0
    ;;
  -s)
    serial="\${2:-}"
    shift 2
    case "\${1:-}" in
      shell)
        echo "1"
        exit 0
        ;;
      exec-out)
        if [ "\${2:-}" = "screencap" ]; then
          "${bin_dir}/write-png" -
          exit 0
        fi
        ;;
      emu)
        echo "adb emu kill \${serial}" >>"${call_log}"
        exit 0
        ;;
    esac
    ;;
esac
exit 0
EOF
  chmod +x "${bin_dir}/adb"

  cat >"${bin_dir}/emulator" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if [ "\${1:-}" = "-list-avds" ]; then
  echo "hugo_pixel_api35"
  exit 0
fi
echo "emulator \$*" >>"${call_log}"
if [ -n "\${FAKE_ADB_STATE_FILE:-}" ]; then
  touch "\${FAKE_ADB_STATE_FILE}"
fi
# Stay alive briefly until run.sh cleans up on EXIT.
sleep 30 &
wait \$! || true
EOF
  chmod +x "${bin_dir}/emulator"
}

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

MOCK_PORT="$(start_mock_ingress)"
MOCK_URL="http://127.0.0.1:${MOCK_PORT}"
EXPECTED_TEST_COUNT="$(find "${REPO_ROOT}/apps/hugo_app/integration_test" -maxdepth 1 -type f -name '*_test.dart' | wc -l | tr -d '[:space:]')"
[ "$EXPECTED_TEST_COUNT" -gt 0 ] || fail "expected integration_test/*_test.dart files"

test_AC1_SeededStackRunsEveryIntegrationTestOnDesktopAndAndroid() {
  echo "=== test_AC1_SeededStackRunsEveryIntegrationTestOnDesktopAndAndroid ==="
  local case_dir="${TMP_ROOT}/ac1"
  local bin_dir="${case_dir}/bin"
  local call_log="${case_dir}/calls.log"
  local out_dir="${case_dir}/out"
  local results_json="${case_dir}/results.json"
  local adb_state="${case_dir}/emulator.booted"
  mkdir -p "$case_dir"
  make_fake_shims "$bin_dir" "$call_log"

  local stderr_log="${case_dir}/stderr.log"
  local stdout_log="${case_dir}/stdout.log"

  # Exercise cold-boot emulator launch (adb_state absent initially) + both desktop & android runs.
  HUGOD_BIN="${bin_dir}/hugod" \
  FLUTTER_BIN="${bin_dir}/flutter" \
  XVFB_RUN_BIN="${bin_dir}/xvfb-run" \
  ADB_BIN="${bin_dir}/adb" \
  EMULATOR_BIN="${bin_dir}/emulator" \
  FAKE_ADB_STATE_FILE="${adb_state}" \
  ANDROID_BOOT_POLL_SEC=1 \
  ANDROID_BOOT_TIMEOUT_SEC=10 \
  HUGO_BEARER_TOKEN="tok_ac1_secret_never_log_me" \
  HUGO_LOG_JSON=1 \
    bash "$RUN_SH" \
      --base-url "$MOCK_URL" \
      --out-dir "$out_dir" \
      --results-json "$results_json" >"$stdout_log" 2>"$stderr_log"

  local desktop_runs android_runs
  desktop_runs="$(grep -c '^flutter device=linux ' "$call_log" || true)"
  android_runs="$(grep -c '^flutter device=emulator-5554 ' "$call_log" || true)"
  [ "$desktop_runs" -eq "$EXPECTED_TEST_COUNT" ] || fail "desktop_runs=${desktop_runs}, want ${EXPECTED_TEST_COUNT}"
  [ "$android_runs" -eq "$EXPECTED_TEST_COUNT" ] || fail "android_runs=${android_runs}, want ${EXPECTED_TEST_COUNT}"
  grep -q '^emulator -avd hugo_pixel_api35 ' "$call_log" || fail "expected cold-boot emulator launch"
  grep -q '^adb emu kill emulator-5554' "$call_log" || fail "expected emulator teardown on exit"
  grep -q 'version=1 live=1' "$call_log" || fail "expected stamped HUGO_VERSION and INTEGRATION_LIVE=true"

  # Verify secret never leaked to stdout, stderr, or results JSON.
  if grep -q 'tok_ac1_secret_never_log_me' "$stdout_log" "$stderr_log" "$results_json"; then
    fail "secret bearer token leaked into output or logs"
  fi

  # Validate results JSON, PNG screenshots per screen on both targets, and structured ver.ver_fl_integ logs.
  python3 - "$results_json" "$out_dir" "$stderr_log" "$EXPECTED_TEST_COUNT" <<'PYEOF'
import json, os, sys
from pathlib import Path

results_path, out_dir, stderr_log, expected = Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3]), int(sys.argv[4])
data = json.loads(results_path.read_text(encoding="utf-8"))
cases = data["cases"]
assert len(cases) == expected * 2, f"expected {expected * 2} cases, got {len(cases)}"
for c in cases:
    assert c["source"] == "flutter", c
    assert c["area"] == "flutter", c
    assert c["status"] == "pass", c
    shot = out_dir / c["screenshot_path"]
    assert shot.is_file(), f"missing screenshot: {shot}"
    assert shot.read_bytes()[:8] == b"\x89PNG\r\n\x1a\n", f"invalid PNG: {shot}"

required_log_fields = {
    "ts", "level", "msg", "event", "service", "version", "commit",
    "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome",
}
log_lines = [json.loads(line) for line in stderr_log.read_text(encoding="utf-8").splitlines() if line.strip()]
assert log_lines, "expected structured ver.ver_fl_integ logs"
for rec in log_lines:
    assert rec["event"] == "ver.ver_fl_integ", rec
    assert required_log_fields.issubset(rec.keys()), rec
PYEOF
  echo "PASS: test_AC1_SeededStackRunsEveryIntegrationTestOnDesktopAndAndroid"
}

test_AC2_AbsentSidecarFailsFastWithExactMessage() {
  echo "=== test_AC2_AbsentSidecarFailsFastWithExactMessage ==="
  local case_dir="${TMP_ROOT}/ac2"
  local bin_dir="${case_dir}/bin"
  local call_log="${case_dir}/calls.log"
  local fail_json="${case_dir}/fail.json"
  local stderr_log="${case_dir}/stderr.log"
  mkdir -p "$case_dir"
  make_fake_shims "$bin_dir" "$call_log"
  : >"$call_log"

  local rc=0
  HUGOD_BIN="${case_dir}/does-not-exist/hugod" \
  FLUTTER_BIN="${bin_dir}/flutter" \
  XVFB_RUN_BIN="${bin_dir}/xvfb-run" \
  HUGO_LOG_JSON=1 \
    bash "$RUN_SH" \
      --target desktop \
      --base-url "$MOCK_URL" \
      --out-dir "${case_dir}/out" \
      --results-json "$fail_json" >/dev/null 2>"$stderr_log" || rc=$?

  [ "$rc" -ne 0 ] || fail "expected non-zero exit when hugod sidecar is absent"
  grep -Fq "hugod sidecar not found" "$stderr_log" || fail "expected 'hugod sidecar not found' in stderr: $(cat "$stderr_log")"
  [ ! -s "$call_log" ] || fail "desktop suite must fail fast before invoking xvfb-run or flutter"

  python3 - "$fail_json" <<'PYEOF'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
cases = doc["cases"]
assert len(cases) == 1 and cases[0]["status"] == "fail", cases
assert "hugod sidecar not found" in cases[0]["error"], cases
PYEOF
  echo "PASS: test_AC2_AbsentSidecarFailsFastWithExactMessage"
}

test_AC3_MakeVerifyAreaFlutterProducesReportAndScreenshots() {
  echo "=== test_AC3_MakeVerifyAreaFlutterProducesReportAndScreenshots ==="
  local case_dir="${TMP_ROOT}/ac3"
  local bin_dir="${case_dir}/bin"
  local call_log="${case_dir}/calls.log"
  local out_dir="${case_dir}/verification"
  mkdir -p "$case_dir"
  make_fake_shims "$bin_dir" "$call_log"

  (
    cd "$REPO_ROOT"
    HUGOD_BIN="${bin_dir}/hugod" \
    FLUTTER_BIN="${bin_dir}/flutter" \
    XVFB_RUN_BIN="${bin_dir}/xvfb-run" \
    ADB_BIN="${bin_dir}/adb" \
    EMULATOR_BIN="${bin_dir}/emulator" \
    HUGO_BEARER_TOKEN="tok_ac3_test" \
    HUGO_BASE_URL="$MOCK_URL" \
      make --no-print-directory verify AREA=flutter VERIFY_OUT_DIR="$out_dir" >/dev/null
  )

  local expected_ver
  expected_ver="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version)"

  python3 - "$out_dir" "$expected_ver" "$EXPECTED_TEST_COUNT" <<'PYEOF'
import json, sys
from pathlib import Path

out_dir = Path(sys.argv[1])
expected_ver = sys.argv[2]
expected_count = int(sys.argv[3])

report_json = out_dir / "report.json"
report_html = out_dir / "report.html"
assert report_json.is_file(), "missing verification/report.json"
assert report_html.is_file(), "missing verification/report.html"

rep = json.loads(report_json.read_text(encoding="utf-8"))
assert rep["passed"] is True, rep
assert rep["area"] == "flutter", rep
assert rep["version"] == expected_ver, (rep["version"], expected_ver)
assert rep["summary"]["total"] == expected_count * 2, rep["summary"]
assert rep["summary"]["passed"] == expected_count * 2, rep["summary"]
assert rep["summary"]["failed"] == 0, rep["summary"]

html = report_html.read_text(encoding="utf-8")
for c in rep["cases"]:
    rel_shot = c.get("screenshot_path", "")
    assert rel_shot.startswith("screenshots/"), c
    shot = out_dir / rel_shot
    assert shot.is_file() and shot.read_bytes()[:8] == b"\x89PNG\r\n\x1a\n", shot
    assert rel_shot in html, f"{rel_shot} missing from report.html"
PYEOF

  # Negative check: failing Flutter test must cause `make verify AREA=flutter` to exit non-zero and record failure.
  local fail_out="${case_dir}/verification-fail"
  local fail_rc=0
  (
    cd "$REPO_ROOT"
    HUGOD_BIN="${bin_dir}/hugod" \
    FLUTTER_BIN="${bin_dir}/flutter" \
    XVFB_RUN_BIN="${bin_dir}/xvfb-run" \
    ADB_BIN="${bin_dir}/adb" \
    EMULATOR_BIN="${bin_dir}/emulator" \
    FAKE_FLUTTER_FAIL_TEST="integration_test/login_test.dart" \
    HUGO_BEARER_TOKEN="tok_ac3_test" \
    HUGO_BASE_URL="$MOCK_URL" \
      make --no-print-directory verify AREA=flutter VERIFY_OUT_DIR="$fail_out" FLUTTER_ARGS="--target desktop --filter login_test" >/dev/null 2>&1
  ) || fail_rc=$?

  [ "$fail_rc" -ne 0 ] || fail "expected non-zero exit from make verify AREA=flutter when a test fails"
  python3 - "$fail_out/report.json" <<'PYEOF'
import json, sys
rep = json.load(open(sys.argv[1], encoding="utf-8"))
assert rep["passed"] is False, rep
assert rep["summary"]["failed"] == 1, rep["summary"]
assert "should_be_redacted_token" not in json.dumps(rep), "bearer token leaked into report.json"
PYEOF
  echo "PASS: test_AC3_MakeVerifyAreaFlutterProducesReportAndScreenshots"
}

test_AC4_ListExitsZeroFromCleanCheckoutAndCatalogMatchesScreens() {
  echo "=== test_AC4_ListExitsZeroFromCleanCheckoutAndCatalogMatchesScreens ==="
  local case_dir="${TMP_ROOT}/ac4"
  local clean_bin="${case_dir}/clean-bin"
  mkdir -p "$clean_bin"

  # Build a minimal PATH with zero Flutter/Dart/Android/Xvfb/hugod/Docker binaries.
  local tool
  for tool in bash python3 git date awk sed grep tr sort head tail cat mkdir rm mktemp dirname basename env uname find wc cut; do
    local p
    p="$(command -v "$tool" 2>/dev/null || true)"
    if [ -n "$p" ]; then
      ln -sf "$p" "${clean_bin}/${tool}"
    fi
  done

  local list_out="${case_dir}/list.txt"
  local list_json="${case_dir}/list.json"
  PATH="$clean_bin" bash "$RUN_SH" --list >"$list_out"
  PATH="$clean_bin" bash "$RUN_SH" --list --json >"$list_json"

  python3 - "$list_json" "$EXPECTED_TEST_COUNT" <<'PYEOF'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
expected = int(sys.argv[2])
assert d["integration_tests_count"] == expected, d
assert d["screens_count"] == 32, d
assert d["clickables_count"] >= 200, d
assert d["targets"] == ["linux-desktop", "android-emulator"], d
PYEOF

  # Catalog must stay strictly synced with docs/spec/SCREENS.md.
  python3 "${SCRIPT_DIR}/generate_cases.py" --check >/dev/null

  # Test-plan facet ui-flutter must be ready with live catalog count > 0.
  local plan_json="${case_dir}/plan.json"
  python3 "${REPO_ROOT}/tests/plan/runner/run.py" list --json >"$plan_json"
  python3 - "$plan_json" <<'PYEOF'
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
facet = next(f for f in data["facets"] if f["name"] == "ui-flutter")
assert facet["ready"] is True, facet
assert facet["missing_paths"] == [], facet
assert facet["catalog_count"] > 0, facet
PYEOF

  # Coverage gate for VER-FL-INTEG must report all ACs covered.
  python3 "${REPO_ROOT}/scripts/testplan/coverage.py" --ticket VER-FL-INTEG >/dev/null
  echo "PASS: test_AC4_ListExitsZeroFromCleanCheckoutAndCatalogMatchesScreens"
}

test_AC1_SeededStackRunsEveryIntegrationTestOnDesktopAndAndroid
test_AC2_AbsentSidecarFailsFastWithExactMessage
test_AC3_MakeVerifyAreaFlutterProducesReportAndScreenshots
test_AC4_ListExitsZeroFromCleanCheckoutAndCatalogMatchesScreens
echo "ALL VER-FL-INTEG TESTS PASSED (4/4)"
