#!/usr/bin/env bash
# Verify a packaged macOS HUGO artifact (.dmg, .zip, or .app) in a clean environment or VM image
# (PKG-MACOS): installs the artifact, verifies code signature/staple, starts the bundled hugod
# sidecar and app, and checks that `ui-version` equals the stamped build version and sidecar is UP.
#
# Usage:
#   apps/hugo_app/packaging/macos/verify.sh --dry-run
#   apps/hugo_app/packaging/macos/verify.sh --artifact <path.dmg|path.zip|HUGO.app> [options]
set -euo pipefail

CALLER_PWD="$(pwd)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"

normalize_path() {
  local raw="$1"
  if [ -z "$raw" ]; then
    printf '%s' ""
    return 0
  fi
  case "$raw" in
    /*) printf '%s' "$raw" ;;
    *) printf '%s/%s' "$CALLER_PWD" "$raw" ;;
  esac
}

scrub_git_local_env() {
  local local_vars var
  local_vars="$(git rev-parse --local-env-vars 2>/dev/null || printf 'GIT_DIR\nGIT_WORK_TREE\nGIT_INDEX_FILE\nGIT_COMMON_DIR\nGIT_OBJECT_DIRECTORY\nGIT_ALTERNATE_OBJECT_DIRECTORIES\nGIT_PREFIX\n')"
  while IFS= read -r var; do
    if [ -n "$var" ]; then
      unset "$var" || true
    fi
  done <<< "$local_vars"
}
scrub_git_local_env

ARTIFACT=""
EXPECTED_VERSION=""
VM_IMAGE=""
STARTUP_TIMEOUT=15
DRY_RUN=0
SKIP_SIGNATURE_CHECK=0

usage() {
  cat <<'EOF'
Usage: apps/hugo_app/packaging/macos/verify.sh [options]

Options:
  --artifact PATH           Path to .dmg, .zip, or .app artifact to install and verify
  --expected-version VER    Expected 5-part build version (default: scripts/buildinfo.sh --version)
  --vm-image IMAGE          Clean macOS VM image name (runs install/check inside tart VM if set)
  --startup-timeout SEC     Seconds to wait for hugod /healthz (default: 15)
  --skip-signature-check    Skip codesign/spctl/stapler checks (for unsigned local dev builds)
  --dry-run                 Validate clean-checkout packaging contract and run AC test suite
  -h, --help                Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --artifact)
      ARTIFACT="$(normalize_path "${2:?--artifact requires a path}")"
      shift 2
      ;;
    --expected-version)
      EXPECTED_VERSION="${2:?--expected-version requires a version}"
      shift 2
      ;;
    --vm-image)
      VM_IMAGE="${2:?--vm-image requires an image name}"
      shift 2
      ;;
    --startup-timeout)
      STARTUP_TIMEOUT="${2:?--startup-timeout requires seconds}"
      shift 2
      ;;
    --skip-signature-check)
      SKIP_SIGNATURE_CHECK=1
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'verify.sh: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

cd "$REPO_ROOT"

BUILDINFO_JSON="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --json)"
eval "$(python3 - "$BUILDINFO_JSON" <<'PYEOF'
import json, shlex, sys
info = json.loads(sys.argv[1])
print(f"STAMPED_VERSION={shlex.quote(str(info['version']).strip())}")
print(f"STAMPED_COMMIT={shlex.quote(str(info['commit']).strip())}")
PYEOF
)"

if [ -z "$EXPECTED_VERSION" ]; then
  EXPECTED_VERSION="$STAMPED_VERSION"
fi

log_event() {
  local level="$1" outcome="$2" msg="$3"
  if [ "${HUGO_LOG_JSON:-0}" = "1" ]; then
    python3 - "$level" "$outcome" "$msg" "$EXPECTED_VERSION" "$STAMPED_COMMIT" <<'PYEOF' >&2
import datetime, json, secrets, sys
level, outcome, msg, ver, commit = sys.argv[1:6]
rec = {
    "ts": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "level": level,
    "msg": msg,
    "event": "pkg.pkg_macos",
    "service": "hugo-pkg-macos-verify",
    "version": ver,
    "commit": commit,
    "trace_id": secrets.token_hex(16),
    "span_id": secrets.token_hex(8),
    "account_id": "",
    "bot_id": "",
    "run_id": secrets.token_hex(8),
    "outcome": outcome,
}
print(json.dumps(rec, sort_keys=True))
PYEOF
  fi
  printf '[pkg-macos:verify] %s (%s): %s\n' "$level" "$outcome" "$msg"
}

if [ "$DRY_RUN" -eq 1 ]; then
  # 1. Validate shell syntax of packaging scripts
  bash -n "${SCRIPT_DIR}/build.sh"
  bash -n "${SCRIPT_DIR}/verify.sh"
  if [ -f "${SCRIPT_DIR}/macos_packaging_test.sh" ]; then
    bash -n "${SCRIPT_DIR}/macos_packaging_test.sh"
  fi

  # 2. Validate build.sh dry-run (version resolution, entitlements plists, artifact names)
  bash "${SCRIPT_DIR}/build.sh" --dry-run >/dev/null

  # 3. Validate slow-pkg-macos.yml contract
  WORKFLOW_PATH="${REPO_ROOT}/.github/workflows/slow-pkg-macos.yml"
  if [ ! -f "$WORKFLOW_PATH" ]; then
    printf 'verify.sh: missing workflow %s\n' "$WORKFLOW_PATH" >&2
    exit 1
  fi
  python3 - "$WORKFLOW_PATH" <<'PYEOF'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
assert isinstance(doc, dict), "slow-pkg-macos.yml must be a YAML mapping"
on_cfg = doc.get("on") if "on" in doc else doc.get(True)
assert isinstance(on_cfg, dict), "slow-pkg-macos.yml missing on: triggers"
assert "push" not in on_cfg, "slow-pkg-macos.yml must never trigger on push"
assert "merge_group" not in on_cfg, "slow-pkg-macos.yml must never trigger on merge_group"
assert set(on_cfg.keys()) == {"pull_request", "workflow_dispatch", "workflow_call"}, \
    f"unexpected triggers: {set(on_cfg.keys())}"
PYEOF

  # 4. Run named AC test suite when not already invoked from within the test suite
  if [ "${HUGO_PKG_MACOS_IN_TEST:-0}" != "1" ] && [ -f "${SCRIPT_DIR}/macos_packaging_test.sh" ]; then
    bash "${SCRIPT_DIR}/macos_packaging_test.sh"
  fi

  log_event "info" "dry_run_passed" "macOS packaging verification dry-run passed for version ${EXPECTED_VERSION}"
  printf 'dry_run=ok\n'
  printf 'expected_version=%s\n' "$EXPECTED_VERSION"
  exit 0
fi

if [ -z "$ARTIFACT" ]; then
  printf 'verify.sh: --artifact PATH is required unless --dry-run is specified\n' >&2
  usage >&2
  exit 2
fi

if [ ! -e "$ARTIFACT" ]; then
  printf 'verify.sh: artifact not found: %s\n' "$ARTIFACT" >&2
  exit 1
fi

HDIUTIL_BIN="${HDIUTIL_BIN:-hdiutil}"
DITTO_BIN="${DITTO_BIN:-ditto}"
CODESIGN_BIN="${CODESIGN_BIN:-codesign}"
XCRUN_BIN="${XCRUN_BIN:-xcrun}"
SPCTL_BIN="${SPCTL_BIN:-spctl}"
TART_BIN="${TART_BIN:-tart}"

# Optional clean macOS VM mode using tart
if [ -n "$VM_IMAGE" ]; then
  if ! command -v "$TART_BIN" >/dev/null 2>&1; then
    printf 'verify.sh: --vm-image requested but tart is not on PATH\n' >&2
    exit 1
  fi
  VM_NAME="hugo-verify-$$"
  vm_cleanup() {
    "$TART_BIN" stop "$VM_NAME" >/dev/null 2>&1 || true
    "$TART_BIN" delete "$VM_NAME" >/dev/null 2>&1 || true
  }
  trap vm_cleanup EXIT INT TERM
  log_event "info" "vm_clone" "cloning clean macOS VM image ${VM_IMAGE}"
  "$TART_BIN" clone "$VM_IMAGE" "$VM_NAME"
  "$TART_BIN" run --no-graphics --dir="artifact:$(dirname "$ARTIFACT"):ro" --dir="repo:${REPO_ROOT}:ro" "$VM_NAME" &
  VM_PID=$!
  VM_IP="$("$TART_BIN" ip --wait 60 "$VM_NAME")"
  REMOTE_CMD="$(python3 - "$(basename "$ARTIFACT")" "$EXPECTED_VERSION" <<'PYEOF'
import shlex, sys
art_base, expected = sys.argv[1], sys.argv[2]
art_path = f"/Volumes/My Shared Files/artifact/{art_base}"
script_path = "/Volumes/My Shared Files/repo/apps/hugo_app/packaging/macos/verify.sh"
print(f"bash {shlex.quote(script_path)} --artifact {shlex.quote(art_path)} --expected-version {shlex.quote(expected)}")
PYEOF
)"
  ssh -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null "admin@${VM_IP}" "$REMOTE_CMD"
  kill "$VM_PID" >/dev/null 2>&1 || true
  exit 0
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-pkg-macos-verify.XXXXXX")"
MOUNT_DIR="${WORK_DIR}/mnt"
INSTALL_APPS="${WORK_DIR}/Applications"
CLEAN_HOME="${WORK_DIR}/home"
DATA_DIR="${WORK_DIR}/data"
SOCKET_PATH="${WORK_DIR}/hugod.sock"
mkdir -p "$MOUNT_DIR" "$INSTALL_APPS" "$CLEAN_HOME" "$DATA_DIR"

HUGOD_PID=""
DMG_MOUNTED=0

cleanup() {
  if [ -n "${HUGOD_PID:-}" ] && kill -0 "$HUGOD_PID" 2>/dev/null; then
    kill "$HUGOD_PID" 2>/dev/null || true
    wait "$HUGOD_PID" 2>/dev/null || true
  fi
  if [ "$DMG_MOUNTED" -eq 1 ]; then
    "$HDIUTIL_BIN" detach "$MOUNT_DIR" -quiet 2>/dev/null || true
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT INT TERM

# 1. Install artifact into clean Applications directory
case "$ARTIFACT" in
  *.dmg)
    if [ "$SKIP_SIGNATURE_CHECK" -eq 0 ] && command -v "$XCRUN_BIN" >/dev/null 2>&1; then
      "$XCRUN_BIN" stapler validate "$ARTIFACT"
    fi
    "$HDIUTIL_BIN" attach "$ARTIFACT" -nobrowse -readonly -mountpoint "$MOUNT_DIR" >/dev/null
    DMG_MOUNTED=1
    src_app="$(find "$MOUNT_DIR" -maxdepth 1 -type d -name '*.app' | LC_ALL=C sort | head -n 1)"
    if [ -z "$src_app" ] || [ ! -d "$src_app" ]; then
      printf 'verify.sh: no .app bundle found inside DMG %s\n' "$ARTIFACT" >&2
      exit 1
    fi
    cp -R "$src_app" "${INSTALL_APPS}/HUGO.app"
    "$HDIUTIL_BIN" detach "$MOUNT_DIR" -quiet
    DMG_MOUNTED=0
    ;;
  *.zip)
    "$DITTO_BIN" -x -k "$ARTIFACT" "$INSTALL_APPS"
    found_app="$(find "$INSTALL_APPS" -maxdepth 2 -type d -name '*.app' | LC_ALL=C sort | head -n 1)"
    if [ -z "$found_app" ] || [ ! -d "$found_app" ]; then
      printf 'verify.sh: no .app bundle found inside ZIP %s\n' "$ARTIFACT" >&2
      exit 1
    fi
    if [ "$found_app" != "${INSTALL_APPS}/HUGO.app" ]; then
      mv "$found_app" "${INSTALL_APPS}/HUGO.app"
    fi
    ;;
  *.app)
    cp -R "$ARTIFACT" "${INSTALL_APPS}/HUGO.app"
    ;;
  *)
    printf 'verify.sh: unsupported artifact extension (expected .dmg, .zip, or .app): %s\n' "$ARTIFACT" >&2
    exit 2
    ;;
esac

INSTALLED_APP="${INSTALL_APPS}/HUGO.app"
HUGOD_BIN="${INSTALLED_APP}/Contents/Helpers/hugod"
INFO_PLIST="${INSTALLED_APP}/Contents/Info.plist"
BUILD_INFO_FILE="${INSTALLED_APP}/Contents/Resources/build-info.json"

if [ ! -f "$INFO_PLIST" ]; then
  printf 'verify.sh: installed app missing Contents/Info.plist\n' >&2
  exit 1
fi
if [ ! -x "$HUGOD_BIN" ]; then
  printf 'verify.sh: installed app missing executable sidecar at Contents/Helpers/hugod\n' >&2
  exit 1
fi

# 2. Verify Developer ID signature, Gatekeeper, and notarization staple
if [ "$SKIP_SIGNATURE_CHECK" -eq 0 ]; then
  if ! command -v "$CODESIGN_BIN" >/dev/null 2>&1; then
    printf 'verify.sh: codesign not found on PATH (pass --skip-signature-check only for unsigned local dev artifacts)\n' >&2
    exit 1
  fi
  "$CODESIGN_BIN" --verify --deep --strict --verbose=2 "$INSTALLED_APP"
  if command -v "$SPCTL_BIN" >/dev/null 2>&1; then
    "$SPCTL_BIN" --assess --type execute --verbose=2 "$INSTALLED_APP"
  fi
  if command -v "$XCRUN_BIN" >/dev/null 2>&1; then
    "$XCRUN_BIN" stapler validate "$INSTALLED_APP"
  fi
fi

# 3. Inspect bundle version metadata and resolve CFBundleExecutable
eval "$(python3 - "$INFO_PLIST" "$BUILD_INFO_FILE" "$EXPECTED_VERSION" <<'PYEOF'
import json, os, plistlib, shlex, sys

plist_path, bi_path, expected = sys.argv[1:4]
with open(plist_path, "rb") as fh:
    plist = plistlib.load(fh)

exe_name = str(plist.get("CFBundleExecutable", "")).strip()
if not exe_name:
    raise SystemExit("Info.plist missing CFBundleExecutable")

plist_ver = str(plist.get("HugoFullVersion", "")).strip()
if plist_ver != expected:
    raise SystemExit(f"Info.plist HugoFullVersion mismatch: got {plist_ver!r}, expected {expected!r}")

if not os.path.isfile(bi_path):
    raise SystemExit(f"missing build-info.json at {bi_path}")
bi = json.load(open(bi_path, encoding="utf-8"))
bi_ver = str(bi.get("version", "")).strip()
if bi_ver != expected:
    raise SystemExit(f"build-info.json version mismatch: got {bi_ver!r}, expected {expected!r}")

print(f"APP_EXE_NAME={shlex.quote(exe_name)}")
print(f"BUNDLE_APP_VERSION={shlex.quote(plist_ver)}")
PYEOF
)"

APP_BIN="${INSTALLED_APP}/Contents/MacOS/${APP_EXE_NAME}"
if [ ! -x "$APP_BIN" ]; then
  printf 'verify.sh: app executable not found or not executable: %s\n' "$APP_BIN" >&2
  exit 1
fi

# 4. Start bundled hugod sidecar on isolated Unix socket and verify /healthz
HOME="$CLEAN_HOME" "$HUGOD_BIN" serve \
  --listen "127.0.0.1:0" \
  --socket "$SOCKET_PATH" \
  --data-dir "$DATA_DIR" \
  >"${WORK_DIR}/hugod.log" 2>&1 &
HUGOD_PID=$!

SIDECAR_VERSION="$(python3 - "$SOCKET_PATH" "$EXPECTED_VERSION" "$STARTUP_TIMEOUT" "$HUGOD_PID" <<'PYEOF'
import http.client, json, os, socket, sys, time

sock_path, expected_ver, timeout_s, pid = sys.argv[1], sys.argv[2], float(sys.argv[3]), int(sys.argv[4])

class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, path, timeout=1.0):
        super().__init__("localhost", timeout=timeout)
        self._unix_path = path

    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(self.timeout)
        s.connect(self._unix_path)
        self.sock = s

deadline = time.monotonic() + timeout_s
last_err = "socket not ready"
while time.monotonic() < deadline:
    try:
        os.kill(pid, 0)
    except OSError:
        raise SystemExit("hugod exited prematurely before becoming healthy")

    if os.path.exists(sock_path):
        conn = None
        try:
            conn = UnixHTTPConnection(sock_path, timeout=1.0)
            conn.request("GET", "/healthz", headers={"Accept": "application/json"})
            resp = conn.getresponse()
            raw = resp.read().decode("utf-8", errors="replace")
            if resp.status == 200:
                payload = json.loads(raw)
                hdr_ver = (resp.getheader("X-Hugo-Version") or "").strip()
                body_ver = str(payload.get("version", "")).strip()
                if payload.get("status") != "ok" or payload.get("service") != "hugod":
                    raise SystemExit(f"unexpected /healthz payload: status={payload.get('status')!r} service={payload.get('service')!r}")
                if hdr_ver and hdr_ver != body_ver:
                    raise SystemExit(f"hugod /healthz header/body version mismatch: header={hdr_ver!r} body={body_ver!r}")
                resolved = hdr_ver or body_ver
                if resolved != expected_ver:
                    raise SystemExit(f"hugod version mismatch: got {resolved!r}, expected {expected_ver!r}")
                print(resolved)
                sys.exit(0)
            last_err = f"HTTP {resp.status}"
        except SystemExit:
            raise
        except Exception as exc:
            last_err = str(exc)
        finally:
            if conn is not None:
                conn.close()
    time.sleep(0.1)

raise SystemExit(f"hugod /healthz did not become UP within {timeout_s}s ({last_err})")
PYEOF
)"

# 5. Start the app against the isolated clean home & sidecar socket and verify ui-version
UI_VERSION="$(python3 - "$APP_BIN" "$CLEAN_HOME" "$SOCKET_PATH" "$EXPECTED_VERSION" "$STARTUP_TIMEOUT" <<'PYEOF'
import os, re, subprocess, sys

app_bin, clean_home, sock_path, expected, timeout_s = (
    sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4], float(sys.argv[5]),
)
env = dict(os.environ)
env["HOME"] = clean_home
env["HUGOD_SOCKET"] = sock_path
env["HUGO_VERIFY_UI_VERSION"] = "1"

try:
    proc = subprocess.run(
        [app_bin, "--verify-ui-version"],
        env=env,
        capture_output=True,
        text=True,
        timeout=timeout_s,
        check=False,
    )
except subprocess.TimeoutExpired:
    raise SystemExit(f"app did not exit within {timeout_s}s during --verify-ui-version")

out = (proc.stdout or "") + "\n" + (proc.stderr or "")
if proc.returncode != 0:
    raise SystemExit(f"app exited with code {proc.returncode}: {out.strip()}")

m = re.search(r"(?:^|\s)ui-version=([^\s]+)", out, re.MULTILINE)
if not m:
    m = re.search(r'"ui-version"\s*:\s*"([^"]+)"', out)
if not m:
    raise SystemExit(f"app output did not report ui-version=<version>: {out.strip()!r}")
found = m.group(1).strip()
if found.startswith("v") and found[1:] == expected:
    found = found[1:]
if found != expected:
    raise SystemExit(f"ui-version mismatch: got {found!r}, expected {expected!r}")
print(found)
PYEOF
)"

log_event "info" "verified" "verified macOS artifact ${EXPECTED_VERSION}: app started, ui-version matched, sidecar UP"
printf 'app_version=%s\n' "$BUNDLE_APP_VERSION"
printf 'ui_version=%s\n' "$UI_VERSION"
printf 'sidecar_status=UP\n'
printf 'sidecar_version=%s\n' "$SIDECAR_VERSION"
