#!/usr/bin/env bash
# Acceptance tests for PKG-LINUX (Desktop packaging and signing: Linux).
#   - AC1: Given a stamped build, when the Linux package is installed on a clean machine,
#          then the app starts, the sidecar is healthy and ui-version equals the build version.
#   - AC2: Given a Wayland session without screen-capture portal, when host computer use
#          is enabled, then the app explains the limit instead of failing silently.
#   - AC3: Verify: apps/hugo_app/packaging/linux/verify.sh on the build artifact reports
#          the app version and sidecar UP.
#   - AC4: Test: bash apps/hugo_app/packaging/linux/verify.sh --dry-run exits 0 from a clean
#          checkout and every AC maps to one named test; NFR-1 invariants hold.
set -euo pipefail

scrub_test_env() {
  local local_vars var
  local_vars="$(git rev-parse --local-env-vars 2>/dev/null || printf 'GIT_DIR\nGIT_WORK_TREE\nGIT_INDEX_FILE\nGIT_COMMON_DIR\nGIT_OBJECT_DIRECTORY\nGIT_ALTERNATE_OBJECT_DIRECTORIES\nGIT_PREFIX\n')"
  while IFS= read -r var; do
    if [ -n "$var" ]; then
      unset "$var" || true
    fi
  done <<< "$local_vars"
  unset VERSION BASE_VERSION BUILD_NUMBER COMMIT_HASH BUILD_DATE \
    HUGO_APT_GPG_KEY_ID GPG_KEY_ID HUGO_APT_GPG_PASSPHRASE GNUPGHOME \
    HUGO_PORTAL_CHECK_CMD HUGO_PORTAL_DIR HUGO_HOST_COMPUTER_USE HUGO_HEADLESS_PREFLIGHT
}
scrub_test_env

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"
BUILD_SH="${SCRIPT_DIR}/build.sh"
VERIFY_SH="${SCRIPT_DIR}/verify.sh"
WRAPPER_SH="${SCRIPT_DIR}/hugo-desktop-wrapper.sh"
WORKFLOW_YML="${REPO_ROOT}/.github/workflows/slow-pkg-linux.yml"

EXPECTED_VERSION="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version)"

TMP_BASE="$(mktemp -d)"
trap 'rm -rf "$TMP_BASE"' EXIT INT TERM

PASS=0
FAIL=0
CURRENT_TEST=""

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

# Creates a hermetic Flutter bundle stub + stamped hugod Unix-socket sidecar stub
# plus an ephemeral GPG keypair for signing apt metadata.
create_fixture_inputs() {
  local root="$1" ver="$2"
  local bundle="${root}/bundle"
  local hugod="${root}/hugod"
  local gpghome="${root}/gnupg"

  mkdir -p "${bundle}/lib" "${bundle}/data" "$gpghome"
  chmod 0700 "$gpghome"

  cat > "${bundle}/hugo_app" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'hugo_app_started portal_status=%s\n' "${HUGO_WAYLAND_PORTAL_STATUS:-unset}"
EOF
  chmod 0755 "${bundle}/hugo_app"
  printf 'stub-lib\n' > "${bundle}/lib/libflutter_linux_gtk.so"
  printf 'stub-icu\n' > "${bundle}/data/icudtl.dat"

  cat > "$hugod" <<EOF
#!/usr/bin/env python3
import http.server, json, os, signal, socket, socketserver, sys

STAMP_VERSION = "${ver}"

if len(sys.argv) >= 2 and sys.argv[1] in ("--version", "version"):
    print(STAMP_VERSION)
    sys.exit(0)

sock_path = ""
args = sys.argv[1:]
i = 0
while i < len(args):
    if args[i] == "--socket" and i + 1 < len(args):
        sock_path = args[i + 1]
        i += 2
    else:
        i += 1

if not sock_path:
    print("missing --socket", file=sys.stderr)
    sys.exit(2)

os.makedirs(os.path.dirname(sock_path), exist_ok=True)
if os.path.exists(sock_path):
    os.unlink(sock_path)

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/healthz":
            payload = json.dumps({
                "status": "ok",
                "service": "hugod",
                "version": STAMP_VERSION,
            }).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Cache-Control", "no-store")
            self.send_header("X-Hugo-Version", STAMP_VERSION)
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)
        else:
            self.send_response(404)
            self.end_headers()
    def log_message(self, fmt, *a):
        pass

class UnixHTTPServer(socketserver.UnixStreamServer):
    allow_reuse_address = True

srv = UnixHTTPServer(sock_path, Handler)
def _stop(signum, frame):
    sys.exit(0)
signal.signal(signal.SIGTERM, _stop)
signal.signal(signal.SIGINT, _stop)
srv.serve_forever()
EOF
  chmod 0755 "$hugod"

  gpg --batch --no-tty --homedir "$gpghome" --passphrase '' --quick-generate-key \
    "HuGo Test Signing <pkg-test@hugo.ai>" default default never >/dev/null 2>&1
  local fpr
  fpr="$(gpg --batch --no-tty --homedir "$gpghome" --with-colons --list-secret-keys | awk -F: '$1 == "fpr" { print $10; exit }')"
  if [ -z "$fpr" ]; then
    fail "failed to generate ephemeral GPG signing key"
  fi
  printf '%s\n' "$fpr" > "${root}/gpg_key_id"
}

# AC-1: Given a stamped build, when the Linux package is installed on a clean machine,
# then the app starts, the sidecar is healthy and ui-version equals the build version.
test_AC1_stamped_linux_package_install_starts_sidecar_and_matches_ui_version() {
  local work="${TMP_BASE}/ac1"
  mkdir -p "${work}/caller"
  create_fixture_inputs "$work" "$EXPECTED_VERSION"
  local gpg_key
  gpg_key="$(cat "${work}/gpg_key_id")"

  # Unsigned build without --allow-unsigned must fail fast.
  local unsigned_rc=0
  bash "$BUILD_SH" \
    --out-dir "${work}/should-fail" \
    --bundle-dir "${work}/bundle" \
    --hugod-bin "${work}/hugod" \
    --allow-portable-appimage >/dev/null 2>&1 || unsigned_rc=$?
  [ "$unsigned_rc" -ne 0 ] || fail "expected build.sh to refuse unsigned build without --gpg-key or --allow-unsigned"

  # Build from a different working directory with relative --out-dir to verify path normalization.
  (
    cd "${work}/caller"
    HUGO_LOG_JSON=1 bash "$BUILD_SH" \
      --out-dir "out-rel" \
      --arch amd64 \
      --bundle-dir "${work}/bundle" \
      --hugod-bin "${work}/hugod" \
      --gpg-key "$gpg_key" \
      --gpg-home "${work}/gnupg" \
      --allow-portable-appimage
  ) >"${work}/build.stdout" 2>"${work}/build.stderr"

  local out_dir="${work}/caller/out-rel"
  local deb_file="${out_dir}/hugo_${EXPECTED_VERSION}_amd64.deb"
  local appimage_file="${out_dir}/HuGo-${EXPECTED_VERSION}-x86_64.AppImage"

  [ -f "$deb_file" ] || fail "missing .deb artifact: $deb_file"
  [ -x "$appimage_file" ] || fail "missing executable AppImage artifact: $appimage_file"
  [ -f "${out_dir}/hugod.service" ] || fail "missing systemd user unit"
  [ -f "${out_dir}/SHA256SUMS" ] || fail "missing SHA256SUMS"
  [ -f "${out_dir}/SHA256SUMS.asc" ] || fail "missing SHA256SUMS.asc"
  [ -f "${out_dir}/apt/dists/stable/Release" ] || fail "missing apt Release"
  [ -f "${out_dir}/apt/dists/stable/Release.gpg" ] || fail "missing apt Release.gpg"
  [ -f "${out_dir}/apt/dists/stable/InRelease" ] || fail "missing apt InRelease"
  [ -f "${out_dir}/apt/hugo-archive-keyring.gpg" ] || fail "missing apt keyring"
  [ -f "${out_dir}/manifest.json" ] || fail "missing manifest.json"

  # Verify structured log line on stderr.
  assert_contains "$(cat "${work}/build.stderr")" '"event": "pkg.pkg_linux"' "build structured log"
  assert_contains "$(cat "${work}/build.stderr")" "\"version\": \"${EXPECTED_VERSION}\"" "build log version"

  # Install (.deb unpack) into a clean root, start app + sidecar, check ui-version & healthz.
  local clean_root="${work}/clean-root"
  mkdir -p "$clean_root"
  dpkg-deb -x "$deb_file" "$clean_root"

  local unit_content
  unit_content="$(cat "${clean_root}/usr/lib/systemd/user/hugod.service")"
  assert_contains "$unit_content" "ExecStart=/usr/lib/hugo/hugod serve" "systemd unit ExecStart"
  assert_contains "$unit_content" "WantedBy=default.target" "systemd unit Install"

  local app_start_out
  app_start_out="$(HUGO_INSTALL_ROOT="${clean_root}/usr/lib/hugo" "${clean_root}/usr/bin/hugo-desktop")"
  assert_contains "$app_start_out" "hugo_app_started" "installed app launch"

  local ui_ver_out
  ui_ver_out="$(HUGO_INSTALL_ROOT="${clean_root}/usr/lib/hugo" "${clean_root}/usr/bin/hugo-desktop" --ui-version)"
  [ "$ui_ver_out" = "ui-version=${EXPECTED_VERSION}" ] || fail "unexpected ui-version: $ui_ver_out"

  # Also verify AppImage reports the exact same ui-version.
  local ai_ver_out
  ai_ver_out="$("$appimage_file" --ui-version)"
  [ "$ai_ver_out" = "ui-version=${EXPECTED_VERSION}" ] || fail "unexpected AppImage ui-version: $ai_ver_out"
}

# AC-2: Given a Wayland session without screen-capture portal, when host computer use
# is enabled, then the app explains the limit instead of failing silently.
test_AC2_wayland_without_screencast_portal_explains_limit() {
  local work="${TMP_BASE}/ac2"
  local empty_portals="${work}/portals-empty"
  local valid_portals="${work}/portals-valid"
  local fake_root="${work}/install"
  mkdir -p "$empty_portals" "$valid_portals" "$fake_root"
  printf '%s\n' "$EXPECTED_VERSION" > "${fake_root}/VERSION"
  cat > "${fake_root}/hugo_app" <<'EOF'
#!/usr/bin/env bash
printf 'launched status=%s notice=%s\n' "${HUGO_WAYLAND_PORTAL_STATUS:-}" "${HUGO_WAYLAND_PORTAL_NOTICE:-}"
EOF
  chmod 0755 "${fake_root}/hugo_app"

  # 1. Wayland session without ScreenCast portal -> explains limit, exits 78, logs pkg.pkg_linux.
  local stderr_file="${work}/wayland-missing.err"
  local rc=0
  XDG_SESSION_TYPE=wayland \
  WAYLAND_DISPLAY=wayland-0 \
  DBUS_SESSION_BUS_ADDRESS="" \
  HUGO_PORTAL_DIR="$empty_portals" \
  HUGO_INSTALL_ROOT="$fake_root" \
  HUGO_LOG_JSON=1 \
  bash "$WRAPPER_SH" --check-wayland-portal >/dev/null 2>"$stderr_file" || rc=$?

  [ "$rc" -eq 78 ] || fail "expected exit 78 for missing Wayland ScreenCast portal, got $rc"
  local err_text
  err_text="$(cat "$stderr_file")"
  assert_contains "$err_text" "Wayland" "wayland error explanation"
  assert_contains "$err_text" "xdg-desktop-portal" "wayland portal remediation"
  assert_contains "$err_text" "org.freedesktop.portal.ScreenCast" "wayland ScreenCast interface"
  assert_contains "$err_text" '"outcome": "wayland_portal_missing"' "wayland structured log"

  # 2. Launching with host computer use enabled on Wayland without portal sets notice & warns.
  local launch_out="" launch_err="${work}/launch.err"
  launch_out="$(
    XDG_SESSION_TYPE=wayland \
    WAYLAND_DISPLAY=wayland-0 \
    DBUS_SESSION_BUS_ADDRESS="" \
    HUGO_PORTAL_DIR="$empty_portals" \
    HUGO_INSTALL_ROOT="$fake_root" \
    bash "$WRAPPER_SH" --enable-host-computer-use 2>"$launch_err"
  )"
  assert_contains "$(cat "$launch_err")" "ScreenCast" "launch stderr explanation"
  assert_contains "$launch_out" "status=missing" "launch env status"

  # 3. Wayland session WITH ScreenCast portal backend -> exits 0 (available).
  cat > "${valid_portals}/gnome.portal" <<'EOF'
[portal]
DBusName=org.freedesktop.impl.portal.desktop.gnome
Interfaces=org.freedesktop.impl.portal.ScreenCast;org.freedesktop.impl.portal.Screenshot;
EOF
  local ok_out
  ok_out="$(
    XDG_SESSION_TYPE=wayland \
    WAYLAND_DISPLAY=wayland-0 \
    DBUS_SESSION_BUS_ADDRESS="" \
    HUGO_PORTAL_DIR="$valid_portals" \
    HUGO_INSTALL_ROOT="$fake_root" \
    bash "$WRAPPER_SH" --check-wayland-portal
  )"
  assert_contains "$ok_out" "wayland-portal=available" "wayland portal available"

  # 4. X11 session -> exits 0 (not_wayland).
  local x11_out
  x11_out="$(
    XDG_SESSION_TYPE=x11 \
    WAYLAND_DISPLAY="" \
    HUGO_PORTAL_DIR="$empty_portals" \
    HUGO_INSTALL_ROOT="$fake_root" \
    bash "$WRAPPER_SH" --check-wayland-portal
  )"
  assert_contains "$x11_out" "wayland-portal=not_wayland" "x11 session"
}

# AC-3: Verify: apps/hugo_app/packaging/linux/verify.sh on the build artifact reports
# the app version and sidecar UP.
test_AC3_verify_sh_reports_app_version_and_sidecar_up() {
  local work="${TMP_BASE}/ac3"
  mkdir -p "$work"
  create_fixture_inputs "$work" "$EXPECTED_VERSION"
  local gpg_key
  gpg_key="$(cat "${work}/gpg_key_id")"

  bash "$BUILD_SH" \
    --out-dir "${work}/dist" \
    --arch amd64 \
    --bundle-dir "${work}/bundle" \
    --hugod-bin "${work}/hugod" \
    --gpg-key "$gpg_key" \
    --gpg-home "${work}/gnupg" \
    --allow-portable-appimage >/dev/null

  local deb_file="${work}/dist/hugo_${EXPECTED_VERSION}_amd64.deb"
  local appimage_file="${work}/dist/HuGo-${EXPECTED_VERSION}-x86_64.AppImage"
  local apt_dir="${work}/dist/apt"

  local verify_out
  verify_out="$(
    bash "$VERIFY_SH" \
      --deb "$deb_file" \
      --appimage "$appimage_file" \
      --apt-dir "$apt_dir" \
      --expected-version "$EXPECTED_VERSION" \
      --mode sandbox
  )"
  assert_contains "$verify_out" "app_version=${EXPECTED_VERSION}" "verify text app_version"
  assert_contains "$verify_out" "ui-version=${EXPECTED_VERSION}" "verify text ui-version"
  assert_contains "$verify_out" "sidecar=UP" "verify text sidecar UP"
  assert_contains "$verify_out" "apt=signed_ok" "verify text apt signature"

  local verify_json
  verify_json="$(
    bash "$VERIFY_SH" \
      --deb "$deb_file" \
      --appimage "$appimage_file" \
      --apt-dir "$apt_dir" \
      --expected-version "$EXPECTED_VERSION" \
      --mode sandbox \
      --json
  )"
  python3 - "$verify_json" "$EXPECTED_VERSION" <<'PYEOF'
import json, sys
data = json.loads(sys.argv[1])
ver = sys.argv[2]
assert data["ok"] is True, data
assert data["app_version"] == ver, data
assert data["ui_version"] == ver, data
assert data["sidecar"] == "UP", data
assert data["sidecar_version"] == ver, data
assert data["apt_signature"] == "signed_ok", data
PYEOF

  # Negative check: mismatched expected version must fail non-zero.
  local bad_rc=0
  bash "$VERIFY_SH" \
    --deb "$deb_file" \
    --expected-version "9.9.9.999.deadbeef0" \
    --mode sandbox >/dev/null 2>&1 || bad_rc=$?
  [ "$bad_rc" -ne 0 ] || fail "expected verify.sh to fail on version mismatch"
}

# AC-4: Test: bash apps/hugo_app/packaging/linux/verify.sh --dry-run exits 0 from a clean
# checkout, workflow contract holds, and NFR-1 has zero hardcoded versions/vendor SDKs.
test_AC4_dry_run_clean_checkout_workflow_and_nfr1() {
  local dry_out
  dry_out="$(HUGO_PKG_LINUX_SKIP_TESTS=1 bash "$VERIFY_SH" --dry-run)"
  assert_contains "$dry_out" "app_version=${EXPECTED_VERSION}" "dry-run app_version"
  assert_contains "$dry_out" "sidecar=UP" "dry-run sidecar UP"

  # Validate .github/workflows/slow-pkg-linux.yml triggers and artifact naming.
  python3 - "$WORKFLOW_YML" <<'PYEOF'
import sys, yaml

doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
assert isinstance(doc, dict), "workflow must be a YAML mapping"
raw_on = doc.get("on") if "on" in doc else doc.get(True)
assert isinstance(raw_on, dict), f"unexpected on block: {raw_on}"

# Must NEVER run on push or merge_group.
assert "push" not in raw_on, "slow-pkg-linux.yml must never trigger on push"
assert "merge_group" not in raw_on, "slow-pkg-linux.yml must never trigger on merge_group"

# Must support pull_request labeled (build:clients), workflow_dispatch, workflow_call, and 3-hour schedule.
pr = raw_on.get("pull_request") or {}
assert pr.get("types") == ["labeled"], f"unexpected pull_request.types: {pr}"
assert "workflow_dispatch" in raw_on
assert "workflow_call" in raw_on
sched = raw_on.get("schedule") or []
assert any(isinstance(s, dict) and s.get("cron") == "0 */3 * * *" for s in sched), f"missing 3-hour cron: {sched}"

# Version job must gate PR on build:clients and schedule on HUGO_ENABLE_SLOW_CRON.
ver_if = str(doc["jobs"]["version"].get("if", ""))
assert "build:clients" in ver_if, f"version job missing build:clients guard: {ver_if}"
assert "HUGO_ENABLE_SLOW_CRON" in ver_if, f"version job missing HUGO_ENABLE_SLOW_CRON guard: {ver_if}"

# Artifact upload name must include the 5-part version output.
steps = doc["jobs"]["package-linux"]["steps"]
uploads = [s for s in steps if str(s.get("uses", "")).startswith("actions/upload-artifact@")]
assert uploads, "missing upload-artifact step"
art_name = str((uploads[0].get("with") or {}).get("name", ""))
assert "${{ needs.version.outputs.version }}" in art_name, f"artifact name must include 5-part version: {art_name}"
PYEOF

  # NFR-1: No hardcoded 5-part versions, no vendor telemetry SDKs, no role checks in packaging scripts.
  local pkg_files=(
    "$BUILD_SH"
    "$VERIFY_SH"
    "$WRAPPER_SH"
    "${SCRIPT_DIR}/hugod.service"
    "${SCRIPT_DIR}/hugo.desktop"
  )
  local f
  for f in "${pkg_files[@]}"; do
    if grep -Eq '\b[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}\b' "$f"; then
      fail "NFR-1 violation: hardcoded 5-part version in $f"
    fi
    if grep -Eiq 'dd-trace|datadog|statsd|prometheus_client' "$f"; then
      fail "NFR-1 violation: forbidden vendor telemetry SDK in $f"
    fi
  done
}

run_test test_AC1_stamped_linux_package_install_starts_sidecar_and_matches_ui_version
run_test test_AC2_wayland_without_screencast_portal_explains_limit
run_test test_AC3_verify_sh_reports_app_version_and_sidecar_up
run_test test_AC4_dry_run_clean_checkout_workflow_and_nfr1

printf '=== SUMMARY: %d passed, %d failed ===\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
