#!/usr/bin/env bash
# Acceptance tests for PKG-MACOS (Desktop packaging and signing: macOS).
#   - AC1: Given a stamped build, when the macOS package is installed on a clean machine,
#          then the app starts, the sidecar is healthy and `ui-version` equals the build version.
#   - AC2: Given the notarization ticket is rejected, when the pipeline ends,
#          then it fails and publishes nothing.
#   - AC3: Verify: `apps/hugo_app/packaging/macos/verify.sh` on the build artifact reports
#          the app version and sidecar UP.
#   - AC4: Test: `bash apps/hugo_app/packaging/macos/verify.sh --dry-run` exits 0 from a clean
#          checkout and every AC above maps to one named test (`AC<n>` in the test name).
set -euo pipefail

scrub_test_env() {
  local local_vars var
  local_vars="$(git rev-parse --local-env-vars 2>/dev/null || printf 'GIT_DIR\nGIT_WORK_TREE\nGIT_INDEX_FILE\nGIT_COMMON_DIR\nGIT_OBJECT_DIRECTORY\nGIT_ALTERNATE_OBJECT_DIRECTORIES\nGIT_PREFIX\n')"
  while IFS= read -r var; do
    if [ -n "$var" ]; then
      unset "$var" || true
    fi
  done <<< "$local_vars"
  unset VERSION BASE_VERSION BUILD_NUMBER COMMIT_HASH BUILD_DATE RELEASE_SHA GITHUB_SHA GITHUB_RUN_NUMBER
  unset APPLE_SIGNING_IDENTITY APPLE_NOTARY_PROFILE APPLE_NOTARY_KEY APPLE_NOTARY_KEY_ID APPLE_NOTARY_ISSUER
  unset APPLE_ID APPLE_TEAM_ID APPLE_APP_PASSWORD SPARKLE_EDDSA_KEY SPARKLE_EDDSA_KEY_FILE SPARKLE_PUBLIC_ED_KEY
}
scrub_test_env

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"
BUILD_SH="${SCRIPT_DIR}/build.sh"
VERIFY_SH="${SCRIPT_DIR}/verify.sh"
WORKFLOW_YML="${REPO_ROOT}/.github/workflows/slow-pkg-macos.yml"

TMPDIR_BASE="$(mktemp -d "${TMPDIR:-/tmp}/hugo-pkg-macos-test.XXXXXX")"
trap 'rm -rf "$TMPDIR_BASE"' EXIT INT TERM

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

# Creates a hermetic mock macOS toolchain (go, lipo, dart, flutter, codesign, ditto,
# hdiutil, xcrun, spctl, sign_update) backed by real Python HTTP Unix-socket sidecar
# and real tar/zip archives so build.sh and verify.sh execute end-to-end on Linux or macOS.
create_mock_macos_toolchain() {
  local bin_dir="$1"
  local trace_log="$2"
  local notary_mode="${3:-accept}"
  mkdir -p "$bin_dir"

  cat > "${bin_dir}/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'go GOOS=%s GOARCH=%s %s\n' "${GOOS:-}" "${GOARCH:-}" "$*" >> "$MOCK_TRACE_LOG"
out=""
ver=""
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift 2 ;;
    -ldflags)
      ver="$(printf '%s' "$2" | sed -nE 's/.*buildinfo\.Version=([^ ]+).*/\1/p')"
      shift 2
      ;;
    *) shift ;;
  esac
done
[ -n "$out" ] || { echo "mock go: missing -o" >&2; exit 2; }
cat > "$out" <<HUGOD_SCRIPT
#!/usr/bin/env python3
import http.server, json, os, signal, socket, socketserver, sys

STAMPED_VERSION = "${ver}"
ARCH = "${GOARCH:-unknown}"

if len(sys.argv) > 1 and sys.argv[1] in ("--version", "version"):
    print(STAMPED_VERSION)
    sys.exit(0)

sock_path = ""
args = sys.argv[1:]
for i, a in enumerate(args):
    if a == "--socket" and i + 1 < len(args):
        sock_path = args[i + 1]

if not sock_path:
    sys.exit("mock hugod: missing --socket")

if os.path.exists(sock_path):
    os.unlink(sock_path)

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/healthz":
            body = json.dumps({
                "status": "ok",
                "service": "hugod",
                "version": STAMPED_VERSION,
                "arch": ARCH,
            }).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Cache-Control", "no-store")
            self.send_header("X-Hugo-Version", STAMPED_VERSION)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(404)
            self.end_headers()
    def log_message(self, fmt, *args):
        pass

class UnixServer(socketserver.UnixStreamServer):
    allow_reuse_address = True

srv = UnixServer(sock_path, Handler)
def stop_handler(signum, frame):
    raise SystemExit(0)
signal.signal(signal.SIGTERM, stop_handler)
signal.signal(signal.SIGINT, stop_handler)
try:
    srv.serve_forever()
except SystemExit:
    pass
finally:
    srv.server_close()
    if os.path.exists(sock_path):
        os.unlink(sock_path)
HUGOD_SCRIPT
chmod 0755 "$out"
EOF

  cat > "${bin_dir}/lipo" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'lipo %s\n' "$*" >> "$MOCK_TRACE_LOG"
if [ "${1:-}" = "-create" ]; then
  shift
  out=""
  src=""
  while [ $# -gt 0 ]; do
    if [ "$1" = "-output" ]; then
      out="$2"
      shift 2
    else
      if [ -z "$src" ]; then
        src="$1"
      fi
      shift
    fi
  done
  cp "$src" "$out"
  chmod 0755 "$out"
elif [ "${1:-}" = "-info" ]; then
  printf 'Architectures in the fat file: %s are: x86_64 arm64\n' "${2:-}"
else
  echo "mock lipo: unsupported args: $*" >&2
  exit 2
fi
EOF

  cat > "${bin_dir}/codesign" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'codesign %s\n' "$*" >> "$MOCK_TRACE_LOG"
exit 0
EOF

  cat > "${bin_dir}/spctl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'spctl %s\n' "$*" >> "$MOCK_TRACE_LOG"
exit 0
EOF

  cat > "${bin_dir}/ditto" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'ditto %s\n' "$*" >> "$MOCK_TRACE_LOG"
python3 - "$@" <<'PYEOF'
import os, sys, zipfile

args = sys.argv[1:]
if "-c" in args:
    # ditto -c -k --keepParent <src> <dst.zip>
    src = args[-2]
    dst = args[-1]
    base_parent = os.path.dirname(os.path.abspath(src))
    with zipfile.ZipFile(dst, "w", compression=zipfile.ZIP_DEFLATED) as zf:
        for root, dirs, files in os.walk(src):
            for f in files:
                full = os.path.join(root, f)
                arc = os.path.relpath(full, base_parent)
                zi = zipfile.ZipInfo(arc)
                zi.external_attr = (os.stat(full).st_mode & 0xFFFF) << 16
                with open(full, "rb") as fh:
                    zf.writestr(zi, fh.read())
elif "-x" in args:
    # ditto -x -k <src.zip> <dst_dir>
    src = args[-2]
    dst = args[-1]
    os.makedirs(dst, exist_ok=True)
    with zipfile.ZipFile(src, "r") as zf:
        for zi in zf.infolist():
            target = os.path.join(dst, zi.filename)
            if zi.is_dir():
                os.makedirs(target, exist_ok=True)
            else:
                os.makedirs(os.path.dirname(target), exist_ok=True)
                with open(target, "wb") as out:
                    out.write(zf.read(zi.filename))
                mode = (zi.external_attr >> 16) & 0o777
                if mode:
                    os.chmod(target, mode)
else:
    raise SystemExit(f"mock ditto: unsupported args {args}")
PYEOF
EOF

  cat > "${bin_dir}/hdiutil" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'hdiutil %s\n' "$*" >> "$MOCK_TRACE_LOG"
sub="${1:-}"
shift || true
case "$sub" in
  create)
    src=""
    out=""
    while [ $# -gt 0 ]; do
      case "$1" in
        -srcfolder) src="$2"; shift 2 ;;
        -volname|-format) shift 2 ;;
        -ov) shift ;;
        *) out="$1"; shift ;;
      esac
    done
    tar -cf "$out" -C "$src" .
    ;;
  attach)
    dmg="$1"; shift
    mnt=""
    while [ $# -gt 0 ]; do
      case "$1" in
        -mountpoint) mnt="$2"; shift 2 ;;
        *) shift ;;
      esac
    done
    mkdir -p "$mnt"
    tar -xf "$dmg" -C "$mnt"
    ;;
  detach)
    exit 0
    ;;
  *)
    echo "mock hdiutil: unsupported subcommand: $sub" >&2
    exit 2
    ;;
esac
EOF

  cat > "${bin_dir}/xcrun" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf 'xcrun %s\n' "\$*" >> "\$MOCK_TRACE_LOG"
tool="\${1:-}"
shift || true
case "\$tool" in
  notarytool)
    case "${notary_mode}" in
      accept)
        printf '{"id":"notary-001","message":"Processing complete","status":"Accepted"}\n'
        exit 0
        ;;
      reject)
        printf '{"id":"notary-002","message":"Package Invalid","status":"Invalid"}\n'
        exit 0
        ;;
      error)
        printf '{"id":"notary-003","message":"Rejected by Apple Notary","status":"Rejected"}\n'
        exit 1
        ;;
    esac
    ;;
  stapler)
    exit 0
    ;;
  *)
    echo "mock xcrun: unsupported tool: \$tool" >&2
    exit 2
    ;;
esac
EOF

  cat > "${bin_dir}/sign_update" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'sign_update invoked\n' >> "$MOCK_TRACE_LOG"
printf 'sparkle:edSignature="mockEdDSASigBase64==" length="1234"\n'
EOF

  chmod +x "${bin_dir}/go" "${bin_dir}/lipo" "${bin_dir}/codesign" "${bin_dir}/spctl" \
           "${bin_dir}/ditto" "${bin_dir}/hdiutil" "${bin_dir}/xcrun" "${bin_dir}/sign_update"
}

create_mock_app_bundle() {
  local app_dir="$1"
  local ui_ver_override="${2:-}"
  mkdir -p "${app_dir}/Contents/MacOS" "${app_dir}/Contents/Resources"
  cat > "${app_dir}/Contents/Info.plist" <<'PLIST'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleExecutable</key>
  <string>hugo_app</string>
  <key>CFBundleIdentifier</key>
  <string>ai.hugo.hugoApp</string>
  <key>CFBundleName</key>
  <string>hugo_app</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
</dict>
</plist>
PLIST

  cat > "${app_dir}/Contents/MacOS/hugo_app" <<APP_EOF
#!/usr/bin/env python3
import json, os, sys
override = "${ui_ver_override}"
if override:
    print(f"ui-version={override}")
    sys.exit(0)
bi_path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "Resources", "build-info.json")
bi = json.load(open(bi_path, encoding="utf-8"))
print(f"ui-version=v{bi['version']}")
APP_EOF
  chmod 0755 "${app_dir}/Contents/MacOS/hugo_app"
}

# AC1: Given a stamped build, when the macOS package is installed on a clean machine,
# then the app starts, the sidecar is healthy and `ui-version` equals the build version.
test_AC1_stamped_macos_package_installs_starts_sidecar_up_and_ui_version_matches() {
  local work="${TMPDIR_BASE}/ac1"
  local bin_dir="${work}/bin"
  local trace="${work}/trace.log"
  local out_dir="${work}/out"
  local mock_app="${work}/HUGO.app"
  mkdir -p "$work"
  : > "$trace"

  create_mock_macos_toolchain "$bin_dir" "$trace" "accept"
  create_mock_app_bundle "$mock_app"

  local expected_ver
  expected_ver="$(cd "$REPO_ROOT" && bash scripts/buildinfo.sh --version)"

  local build_out
  build_out="$(
    PATH="${bin_dir}:${PATH}" \
    MOCK_TRACE_LOG="$trace" \
    APPLE_SIGNING_IDENTITY="Developer ID Application: HUGO Test (TEAM123456)" \
    APPLE_NOTARY_PROFILE="hugo-notary-test" \
    SPARKLE_EDDSA_KEY="mock-ed25519-key" \
    SPARKLE_PUBLIC_ED_KEY="mock-ed25519-pub" \
    HUGO_LOG_JSON=1 \
    bash "$BUILD_SH" --app-bundle "$mock_app" --out-dir "$out_dir"
  )"

  local dmg="${out_dir}/HUGO-${expected_ver}-macos-universal.dmg"
  local zip="${out_dir}/HUGO-${expected_ver}-macos-universal.zip"
  local appcast="${out_dir}/appcast.xml"
  local manifest="${out_dir}/manifest.json"
  [ -f "$dmg" ] || fail "missing dmg artifact: $dmg"
  [ -f "$zip" ] || fail "missing zip artifact: $zip"
  [ -f "$appcast" ] || fail "missing Sparkle appcast.xml: $appcast"
  [ -f "$manifest" ] || fail "missing manifest.json: $manifest"

  # Assert universal sidecar build, hardened runtime signing, notarization, and stapling occurred.
  local trace_content
  trace_content="$(cat "$trace")"
  assert_contains "$trace_content" "go GOOS=darwin GOARCH=arm64" "AC1 arm64 sidecar build"
  assert_contains "$trace_content" "go GOOS=darwin GOARCH=amd64" "AC1 amd64 sidecar build"
  assert_contains "$trace_content" "lipo -create" "AC1 universal lipo"
  assert_contains "$trace_content" "codesign --force --options runtime --timestamp" "AC1 hardened runtime codesign"
  assert_contains "$trace_content" "xcrun notarytool submit" "AC1 notarytool submit"
  assert_contains "$trace_content" "xcrun stapler staple" "AC1 stapler staple"

  # Assert Sparkle appcast carries exact 5-part version and EdDSA signature.
  local appcast_content
  appcast_content="$(cat "$appcast")"
  assert_contains "$appcast_content" "<sparkle:shortVersionString>${expected_ver}</sparkle:shortVersionString>" "AC1 appcast shortVersionString"
  assert_contains "$appcast_content" "HUGO-${expected_ver}-macos-universal.zip" "AC1 appcast enclosure URL"
  assert_contains "$appcast_content" 'sparkle:edSignature="mockEdDSASigBase64=="' "AC1 appcast edSignature"

  # Install on a clean environment via verify.sh and assert app starts, sidecar UP, ui-version matches.
  local verify_out
  verify_out="$(
    PATH="${bin_dir}:${PATH}" \
    MOCK_TRACE_LOG="$trace" \
    bash "$VERIFY_SH" --artifact "$dmg" --expected-version "$expected_ver"
  )"
  assert_contains "$verify_out" "app_version=${expected_ver}" "AC1 app_version"
  assert_contains "$verify_out" "ui_version=${expected_ver}" "AC1 ui_version"
  assert_contains "$verify_out" "sidecar_status=UP" "AC1 sidecar_status"
  assert_contains "$verify_out" "sidecar_version=${expected_ver}" "AC1 sidecar_version"
}

# AC2: Given the notarization ticket is rejected, when the pipeline ends,
# then it fails and publishes nothing.
test_AC2_notarization_rejection_fails_and_publishes_nothing() {
  local work="${TMPDIR_BASE}/ac2"
  local bin_dir="${work}/bin"
  local trace="${work}/trace.log"
  local out_dir="${work}/out"
  local mock_app="${work}/HUGO.app"
  mkdir -p "$work"
  : > "$trace"

  create_mock_macos_toolchain "$bin_dir" "$trace" "reject"
  create_mock_app_bundle "$mock_app"

  local rc=0
  local err_out=""
  set +e
  err_out="$(
    PATH="${bin_dir}:${PATH}" \
    MOCK_TRACE_LOG="$trace" \
    APPLE_SIGNING_IDENTITY="Developer ID Application: HUGO Test (TEAM123456)" \
    APPLE_ID="release-bot@acme.test" \
    APPLE_TEAM_ID="TEAM123456" \
    APPLE_APP_PASSWORD="super-secret-app-password" \
    HUGO_LOG_JSON=1 \
    bash "$BUILD_SH" --app-bundle "$mock_app" --out-dir "$out_dir" 2>&1
  )"
  rc=$?
  set -e

  [ "$rc" -ne 0 ] || fail "build.sh must exit non-zero when notarization ticket is rejected"
  assert_contains "$err_out" "notarization_rejected" "AC2 structured outcome"
  assert_not_contains "$err_out" "super-secret-app-password" "AC2 secret redaction"
  assert_not_contains "$err_out" "release-bot@acme.test" "AC2 email redaction"

  # Out directory must NOT contain any published artifacts.
  if [ -d "$out_dir" ] && [ -n "$(find "$out_dir" -mindepth 1 -print -quit)" ]; then
    fail "expected zero published files in ${out_dir} on notarization rejection, found: $(ls -la "$out_dir")"
  fi

  # Also verify workflow upload step never uses if: always() so pipeline publishes nothing on failure.
  python3 - "$WORKFLOW_YML" <<'PYEOF'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
steps = doc["jobs"]["package-macos"]["steps"]
upload_steps = [s for s in steps if str(s.get("uses", "")).startswith("actions/upload-artifact@")]
assert len(upload_steps) == 1, f"expected 1 upload-artifact step, got {len(upload_steps)}"
cond = str(upload_steps[0].get("if", ""))
assert "always()" not in cond, f"upload-artifact must never run on failure (got if={cond!r})"
PYEOF
}

# AC3: Verify: `apps/hugo_app/packaging/macos/verify.sh` on the build artifact reports
# the app version and sidecar UP (and fails closed on ui-version mismatch).
test_AC3_verify_script_reports_app_version_and_sidecar_up() {
  local work="${TMPDIR_BASE}/ac3"
  local bin_dir="${work}/bin"
  local trace="${work}/trace.log"
  local out_dir="${work}/out"
  local mock_app="${work}/HUGO.app"
  local bad_app="${work}/HUGO-bad.app"
  local bad_out="${work}/bad-out"
  mkdir -p "$work"
  : > "$trace"

  create_mock_macos_toolchain "$bin_dir" "$trace" "accept"
  create_mock_app_bundle "$mock_app"

  local expected_ver
  expected_ver="$(cd "$REPO_ROOT" && bash scripts/buildinfo.sh --version)"

  PATH="${bin_dir}:${PATH}" \
  MOCK_TRACE_LOG="$trace" \
  APPLE_SIGNING_IDENTITY="Developer ID Application: HUGO Test (TEAM123456)" \
  APPLE_NOTARY_PROFILE="hugo-notary-test" \
  bash "$BUILD_SH" --app-bundle "$mock_app" --out-dir "$out_dir" >/dev/null

  # Verify .zip Sparkle enclosure artifact as well as .dmg
  local zip="${out_dir}/HUGO-${expected_ver}-macos-universal.zip"
  local out_zip
  out_zip="$(
    PATH="${bin_dir}:${PATH}" \
    MOCK_TRACE_LOG="$trace" \
    bash "$VERIFY_SH" --artifact "$zip" --expected-version "$expected_ver"
  )"
  assert_contains "$out_zip" "app_version=${expected_ver}" "AC3 zip app_version"
  assert_contains "$out_zip" "sidecar_status=UP" "AC3 zip sidecar_status"

  # Negative check: mismatched ui-version must fail verify.sh
  create_mock_app_bundle "$bad_app" "9.9.9.999.deadbeef0"
  PATH="${bin_dir}:${PATH}" \
  MOCK_TRACE_LOG="$trace" \
  APPLE_SIGNING_IDENTITY="Developer ID Application: HUGO Test (TEAM123456)" \
  APPLE_NOTARY_PROFILE="hugo-notary-test" \
  bash "$BUILD_SH" --app-bundle "$bad_app" --out-dir "$bad_out" >/dev/null

  local bad_rc=0
  set +e
  PATH="${bin_dir}:${PATH}" \
  MOCK_TRACE_LOG="$trace" \
  bash "$VERIFY_SH" --artifact "${bad_out}/HUGO-${expected_ver}-macos-universal.dmg" --expected-version "$expected_ver" >/dev/null 2>&1
  bad_rc=$?
  set -e
  [ "$bad_rc" -ne 0 ] || fail "verify.sh must fail when ui-version does not equal build version"
}

# AC4: Test: `bash apps/hugo_app/packaging/macos/verify.sh --dry-run` exits 0 from a clean
# checkout, every AC maps to one named test, and workflow/versioning contracts hold.
test_AC4_verify_dry_run_exits_zero_and_all_ac_tests_covered() {
  local dry_out
  dry_out="$(HUGO_PKG_MACOS_IN_TEST=1 bash "$VERIFY_SH" --dry-run)"
  assert_contains "$dry_out" "dry_run=ok" "AC4 dry_run=ok"

  local expected_ver
  expected_ver="$(cd "$REPO_ROOT" && bash scripts/buildinfo.sh --version)"
  assert_contains "$dry_out" "expected_version=${expected_ver}" "AC4 stamped expected_version"

  # Verify workflow contract: only build:clients PR label, workflow_dispatch, workflow_call;
  # artifact named with 5-part version; no push or merge_group.
  python3 - "$WORKFLOW_YML" <<'PYEOF'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
on_cfg = doc.get("on") if "on" in doc else doc.get(True)
assert set(on_cfg.keys()) == {"pull_request", "workflow_dispatch", "workflow_call"}
assert (on_cfg["pull_request"] or {}).get("types") == ["labeled"]
assert "push" not in on_cfg and "merge_group" not in on_cfg

for jname, jdef in doc["jobs"].items():
    cond = str(jdef.get("if", ""))
    assert "build:clients" in cond and "github.event_name != 'pull_request'" in cond, \
        f"job {jname} missing build:clients PR label gate: {cond!r}"

pkg_steps = doc["jobs"]["package-macos"]["steps"]
upload = next(s for s in pkg_steps if str(s.get("uses", "")).startswith("actions/upload-artifact@"))
name_val = str((upload.get("with") or {}).get("name", ""))
assert "${{ needs.version.outputs.version }}" in name_val, \
    f"artifact name must include 5-part version, got {name_val!r}"
PYEOF

  # Verify no hardcoded 5-part version in packaging scripts or workflow.
  for f in "$BUILD_SH" "$VERIFY_SH" "$WORKFLOW_YML"; do
    if grep -Eq '[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}' "$f"; then
      fail "found hardcoded 5-part version in $f"
    fi
  done

  # Verify coverage.py confirms all PKG-MACOS ACs are covered.
  (cd "$REPO_ROOT" && python3 scripts/testplan/coverage.py --ticket PKG-MACOS >/dev/null)
}

run_test test_AC1_stamped_macos_package_installs_starts_sidecar_up_and_ui_version_matches
run_test test_AC2_notarization_rejection_fails_and_publishes_nothing
run_test test_AC3_verify_script_reports_app_version_and_sidecar_up
run_test test_AC4_verify_dry_run_exits_zero_and_all_ac_tests_covered

printf '\nSUMMARY: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
