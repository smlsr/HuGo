#!/usr/bin/env bash
# Acceptance tests for PKG-WINDOWS (Desktop packaging and signing: Windows).
#   - AC1: Given a stamped build, when the Windows package is installed on a clean machine,
#          then the app starts, the sidecar is healthy and `ui-version` equals the build version.
#   - AC2: Given an unsigned binary in the bundle, when the pipeline verifies signatures,
#          then it fails naming the file.
#   - AC3: Verify: `apps/hugo_app/packaging/windows/verify.sh` on the build artifact reports
#          the app version and sidecar UP.
#   - AC4: Test: `bash apps/hugo_app/packaging/windows/verify.sh --dry-run` exits 0 from a
#          clean checkout and every AC above maps to one named test (`AC<n>` in the test name).
set -euo pipefail

scrub_test_env() {
  local local_vars var
  local_vars="$(git rev-parse --local-env-vars 2>/dev/null || printf 'GIT_DIR\nGIT_WORK_TREE\nGIT_INDEX_FILE\nGIT_COMMON_DIR\nGIT_OBJECT_DIRECTORY\nGIT_ALTERNATE_OBJECT_DIRECTORIES\nGIT_PREFIX\n')"
  while IFS= read -r var; do
    if [ -n "$var" ]; then
      unset "$var" || true
    fi
  done <<< "$local_vars"
  unset VERSION BASE_VERSION BUILD_NUMBER COMMIT_HASH RELEASE_SHA GITHUB_SHA GITHUB_RUN_NUMBER BUILD_DATE BUILDINFO_ROOT
}
scrub_test_env

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"
BUILD_SH="${SCRIPT_DIR}/build.sh"
VERIFY_SH="${SCRIPT_DIR}/verify.sh"
ACL_PS1="${SCRIPT_DIR}/named-pipe-acl.ps1"
WORKFLOW_YML="${REPO_ROOT}/.github/workflows/slow-pkg-windows.yml"

TMPDIR_BASE="$(mktemp -d "${TMPDIR:-/tmp}/hugo-pkg-windows-test.XXXXXX")"
cleanup() {
  rm -rf "$TMPDIR_BASE"
}
trap cleanup EXIT INT TERM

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

# AC1: Given a stamped build, when the Windows package is installed on a clean machine,
# then the app starts, the sidecar is healthy and `ui-version` equals the build version.
test_AC1_stamped_windows_package_installs_starts_sidecar_healthy_and_ui_version_matches() {
  local expected_ver out_dir verify_out
  expected_ver="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version)"
  [ -n "$expected_ver" ] || fail "scripts/buildinfo.sh --version returned empty"

  out_dir="${TMPDIR_BASE}/ac1-out"
  bash "$BUILD_SH" --dry-run --arch amd64 --out-dir "$out_dir" >/dev/null

  # Verify MSIX, EXE installer, WinSparkle appcast, manifest, and sidecar bundle exist.
  [ -f "${out_dir}/hugo-${expected_ver}-windows-amd64.msix" ] || fail "missing MSIX named with 5-part version"
  [ -f "${out_dir}/hugo-${expected_ver}-windows-amd64-setup.exe" ] || fail "missing EXE installer named with 5-part version"
  [ -f "${out_dir}/appcast-windows-amd64.xml" ] || fail "missing WinSparkle appcast XML"
  [ -f "${out_dir}/windows-package-${expected_ver}.json" ] || fail "missing package manifest JSON"
  [ -f "${out_dir}/bundle/hugo_app.exe" ] || fail "missing hugo_app.exe in bundle"
  [ -f "${out_dir}/bundle/hugod.exe" ] || fail "missing hugod.exe sidecar in bundle"
  [ -f "${out_dir}/bundle/named-pipe-acl.ps1" ] || fail "missing named-pipe-acl.ps1 in bundle"

  # Verify named-pipe ACL policy and MSIX contents match stamped version.
  python3 - "$out_dir" "$expected_ver" <<'PYEOF'
import json, os, sys, xml.etree.ElementTree as ET, zipfile

out_dir, expected_ver = sys.argv[1:3]
manifest = json.load(open(os.path.join(out_dir, f"windows-package-{expected_ver}.json"), encoding="utf-8"))
assert manifest["version"] == expected_ver
assert manifest["signed"] is True
assert manifest["bundle"]["sidecar"]["file"] == "hugod.exe"
assert manifest["bundle"]["sidecar"]["pipeName"] == r"\\.\pipe\hugod"
assert manifest["bundle"]["sidecar"]["pipeSDDL"] == "D:P(A;;GA;;;OW)(A;;GA;;;SY)(A;;GA;;;BA)"

msix_path = os.path.join(out_dir, f"hugo-{expected_ver}-windows-amd64.msix")
with zipfile.ZipFile(msix_path, "r") as zf:
    names = set(zf.namelist())
    for req in ("AppxManifest.xml", "hugo_app.exe", "hugod.exe", "named-pipe-acl.ps1", "ui-version.txt"):
        assert req in names, f"MSIX missing {req}"
    assert zf.read("ui-version.txt").decode("utf-8").strip() == expected_ver

tree = ET.parse(os.path.join(out_dir, "appcast-windows-amd64.xml"))
ns = {"sparkle": "http://www.andymatuschak.org/xml-namespaces/sparkle"}
assert tree.find(".//sparkle:version", ns).text == expected_ver
assert tree.find(".//sparkle:shortVersionString", ns).text == expected_ver
PYEOF

  # Verify relative caller path works when invoked from outside repo root.
  local rel_work="${TMPDIR_BASE}/ac1-caller"
  mkdir -p "$rel_work"
  (cd "$rel_work" && bash "$BUILD_SH" --dry-run --out-dir "./rel-dist" >/dev/null)
  [ -f "${rel_work}/rel-dist/windows-package-${expected_ver}.json" ] || fail "relative --out-dir was not normalized against caller cwd"

  # Verify clean-machine dry-run install reports ui-version equal to build version and sidecar UP.
  verify_out="$(bash "$VERIFY_SH" --dry-run --skip-tests --artifact-dir "$out_dir")"
  assert_contains "$verify_out" "app_version=${expected_ver}" "AC1 verify output"
  assert_contains "$verify_out" "ui-version=v${expected_ver}" "AC1 verify output"
  assert_contains "$verify_out" "sidecar=UP" "AC1 verify output"
}

# AC2: Given an unsigned binary in the bundle, when the pipeline verifies signatures,
# then it fails naming the file.
test_AC2_unsigned_binary_in_bundle_fails_verification_naming_file() {
  local out_dir err_out rc=0
  out_dir="${TMPDIR_BASE}/ac2-out"
  bash "$BUILD_SH" --dry-run --arch amd64 --out-dir "$out_dir" >/dev/null

  # Case A: Remove Authenticode signature from bundled hugod.exe sidecar.
  rm -f "${out_dir}/bundle/hugod.exe.authenticode.json"

  set +e
  err_out="$(bash "$BUILD_SH" --dry-run --verify-only "$out_dir" 2>&1)"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected build.sh --verify-only to fail on unsigned hugod.exe"
  assert_contains "$err_out" "hugod.exe" "AC2 build verify error"

  # verify.sh must also fail naming hugod.exe.
  set +e
  err_out="$(bash "$VERIFY_SH" --dry-run --skip-tests --artifact-dir "$out_dir" 2>&1)"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected verify.sh to fail on unsigned hugod.exe"
  assert_contains "$err_out" "hugod.exe" "AC2 verify.sh error"

  # Case B: Drop an additional unsigned DLL into the bundle -> verify fails naming that DLL.
  local out_dir2="${TMPDIR_BASE}/ac2-out-dll"
  bash "$BUILD_SH" --dry-run --arch amd64 --out-dir "$out_dir2" >/dev/null
  printf 'UNSIGNED-DLL-PAYLOAD\n' > "${out_dir2}/bundle/untrusted_plugin.dll"

  set +e
  err_out="$(bash "$BUILD_SH" --dry-run --verify-only "$out_dir2" 2>&1)"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected build.sh --verify-only to fail on unsigned untrusted_plugin.dll"
  assert_contains "$err_out" "untrusted_plugin.dll" "AC2 unsigned DLL error"
}

# AC3: Verify: `apps/hugo_app/packaging/windows/verify.sh` on the build artifact reports
# the app version and sidecar UP.
test_AC3_verify_script_reports_app_version_and_sidecar_up() {
  local expected_ver out_dir summary_json log_file
  expected_ver="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version)"
  out_dir="${TMPDIR_BASE}/ac3-out"
  summary_json="${TMPDIR_BASE}/ac3-summary.json"
  log_file="${TMPDIR_BASE}/ac3-log.jsonl"

  bash "$BUILD_SH" --dry-run --arch amd64 --out-dir "$out_dir" >/dev/null

  # Start a hermetic local mock hugod /healthz server to test live sidecar health probing.
  local port_file="${TMPDIR_BASE}/ac3-port.txt"
  python3 - "$expected_ver" "$port_file" <<'PYEOF' &
import http.server, json, sys

ver, port_file = sys.argv[1:3]

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/healthz":
            self.send_response(404)
            self.end_headers()
            return
        body = json.dumps({
            "status": "ok",
            "service": "hugod",
            "version": ver,
            "shortHash": ver.split(".")[-1],
        }).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Hugo-Version", ver)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, *args):
        pass

srv = http.server.HTTPServer(("127.0.0.1", 0), Handler)
with open(port_file, "w", encoding="utf-8") as fh:
    fh.write(str(srv.server_address[1]))
srv.handle_request()
srv.server_close()
PYEOF
  local srv_pid=$!

  local tries=0
  while [ ! -s "$port_file" ] && [ "$tries" -lt 50 ]; do
    sleep 0.05
    tries=$((tries + 1))
  done
  [ -s "$port_file" ] || { kill "$srv_pid" 2>/dev/null || true; fail "mock hugod server failed to bind port"; }
  local port
  port="$(cat "$port_file")"

  local verify_out
  verify_out="$(bash "$VERIFY_SH" --artifact-dir "$out_dir" --sidecar-url "http://127.0.0.1:${port}/healthz" --out "$summary_json" --log-json 2>"$log_file")"
  wait "$srv_pid" 2>/dev/null || true

  assert_contains "$verify_out" "app_version=${expected_ver}" "AC3 verify stdout"
  assert_contains "$verify_out" "ui-version=v${expected_ver}" "AC3 verify stdout"
  assert_contains "$verify_out" "sidecar=UP" "AC3 verify stdout"

  # Validate summary JSON and structured pkg.pkg_windows log record.
  python3 - "$summary_json" "$log_file" "$expected_ver" <<'PYEOF'
import json, sys

summary = json.load(open(sys.argv[1], encoding="utf-8"))
assert summary["ok"] is True
assert summary["appVersion"] == sys.argv[3]
assert summary["uiVersion"] == f"v{sys.argv[3]}"
assert summary["sidecar"]["status"] == "UP"
assert summary["sidecar"]["version"] == sys.argv[3]

lines = [l.strip() for l in open(sys.argv[2], encoding="utf-8") if l.strip()]
assert lines, "expected structured JSON log line"
rec = json.loads(lines[-1])
assert rec["event"] == "pkg.pkg_windows"
for req in ("ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"):
    assert req in rec, f"missing required log field: {req}"
assert rec["version"] == sys.argv[3]
PYEOF
}

# AC4: Test: `bash apps/hugo_app/packaging/windows/verify.sh --dry-run` exits 0 from a
# clean checkout, workflow triggers & artifact naming conform, and NFR-1 holds.
test_AC4_clean_checkout_dry_run_workflow_and_nfr_guards() {
  # 1. Bash syntax checks on all packaging scripts.
  bash -n "$BUILD_SH"
  bash -n "$VERIFY_SH"
  bash -n "${BASH_SOURCE[0]}"

  # 2. Named AC tests AC1..AC4 exist in this file.
  local self_path="${BASH_SOURCE[0]}"
  for ac in AC1 AC2 AC3 AC4; do
    grep -qE "^test_${ac}_" "$self_path" || fail "missing named test for ${ac}"
  done

  # 3. Clean-checkout verify.sh --dry-run exits 0.
  local dry_out
  dry_out="$(HUGO_PKG_WINDOWS_IN_TEST=1 bash "$VERIFY_SH" --dry-run)"
  assert_contains "$dry_out" "sidecar=UP" "AC4 clean-checkout dry-run output"

  # 4. Validate .github/workflows/slow-pkg-windows.yml contract.
  [ -f "$WORKFLOW_YML" ] || fail "missing ${WORKFLOW_YML}"
  python3 - "$WORKFLOW_YML" <<'PYEOF'
import re, sys, yaml

path = sys.argv[1]
doc = yaml.safe_load(open(path, encoding="utf-8"))
raw_on = doc.get("on") if "on" in doc else doc.get(True)
assert isinstance(raw_on, dict), "workflow triggers must be a mapping"
assert set(raw_on.keys()) == {"pull_request", "workflow_dispatch", "workflow_call"}, \
    f"unexpected triggers: {set(raw_on.keys())}"
assert "push" not in raw_on and "merge_group" not in raw_on
assert (raw_on["pull_request"] or {}).get("types") == ["labeled"]

conc = doc.get("concurrency") or {}
assert "build:clients" in str(conc.get("group", "")) and "github.run_id" in str(conc.get("group", ""))
assert "build:clients" in str(conc.get("cancel-in-progress", ""))

jobs = doc.get("jobs") or {}
assert "version" in jobs and "package-windows" in jobs
for jname, jdef in jobs.items():
    cond = str(jdef.get("if", ""))
    assert "build:clients" in cond and "github.event_name != 'pull_request'" in cond, \
        f"job {jname} must guard pull_request with build:clients"

pkg_job = jobs["package-windows"]
assert pkg_job.get("runs-on") == "windows-latest"
upload_step = next(s for s in pkg_job["steps"] if str(s.get("uses", "")).startswith("actions/upload-artifact@"))
art_name = str((upload_step.get("with") or {}).get("name", ""))
assert "${{ needs.version.outputs.version }}" in art_name, \
    f"artifact name must include 5-part version, got {art_name!r}"

raw_text = open(path, encoding="utf-8").read()
assert not re.search(r"\$\{\{\s*github\.event\.pull_request\.(body|title)\b", raw_text), \
    "workflow must never interpolate untrusted PR title/body"
assert not re.search(r"\$\{\{\s*secrets\.", "\n".join(str(s.get("run", "")) for s in pkg_job["steps"])), \
    "secrets must be passed via env:, never interpolated directly into run:"
PYEOF

  # 5. NFR-1: no hardcoded 5-part versions, no vendor telemetry SDK, no role checks.
  local file
  for file in "$BUILD_SH" "$VERIFY_SH" "$ACL_PS1" "$WORKFLOW_YML"; do
    if grep -Eq '[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}' "$file"; then
      fail "hard-coded 5-part version found in ${file}"
    fi
    if grep -Eiq 'dd-trace|datadog|statsd|promhttp' "$file"; then
      fail "disallowed vendor telemetry reference found in ${file}"
    fi
  done
}

run_test test_AC1_stamped_windows_package_installs_starts_sidecar_healthy_and_ui_version_matches
run_test test_AC2_unsigned_binary_in_bundle_fails_verification_naming_file
run_test test_AC3_verify_script_reports_app_version_and_sidecar_up
run_test test_AC4_clean_checkout_dry_run_workflow_and_nfr_guards

printf '\nSUMMARY: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
