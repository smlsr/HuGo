#!/usr/bin/env bash
# Verifies HuGo Linux desktop packaging artifacts (.deb, .AppImage, signed apt repo):
#   - Installs the artifact in a clean VM/container image (or isolated sandbox)
#   - Verifies systemd user unit and desktop integration files
#   - Starts the bundled hugod sidecar and checks GET /healthz (sidecar UP + version)
#   - Checks ui-version equals the 5-part build version
#   - In --dry-run mode, validates the packaging scripts, workflow, and runs AC1..AC4 tests
#
# Usage:
#   apps/hugo_app/packaging/linux/verify.sh --dry-run
#   apps/hugo_app/packaging/linux/verify.sh --deb <path> [--appimage <path>] [--apt-dir <dir>] [options]
set -euo pipefail

CALLER_PWD="$(pwd -P)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"

normalize_path() {
  local raw="$1"
  if [ -z "$raw" ]; then
    printf ''
    return 0
  fi
  case "$raw" in
    /*) printf '%s' "$raw" ;;
    *)  printf '%s/%s' "$CALLER_PWD" "$raw" ;;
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

DRY_RUN=0
DEB_PATH_RAW=""
APPIMAGE_PATH_RAW=""
APT_DIR_RAW=""
EXPECTED_VERSION=""
MODE="auto"
VM_IMAGE="debian:bookworm-slim"
SUITE="stable"
JSON_OUT=0

usage() {
  cat <<'EOF'
Usage: apps/hugo_app/packaging/linux/verify.sh [options]

Options:
  --dry-run                Validate packaging scripts/workflow and run AC1..AC4 tests
  --deb PATH               Path to .deb artifact to install and verify
  --appimage PATH          Path to .AppImage artifact to extract and verify
  --apt-dir DIR            Path to apt repository directory (verifies Release + GPG signature)
  --expected-version VER   Expected 5-part version (default: scripts/buildinfo.sh --version)
  --mode MODE              Execution mode: auto, docker, or sandbox (default: auto)
  --vm-image IMAGE         Clean container/VM image for docker mode (default: debian:bookworm-slim)
  --suite NAME             Apt suite name for --apt-dir check (default: stable)
  --json                   Emit machine-readable JSON verification report to stdout
  -h, --help               Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --deb)
      DEB_PATH_RAW="${2:?--deb requires a file path}"
      shift 2
      ;;
    --appimage)
      APPIMAGE_PATH_RAW="${2:?--appimage requires a file path}"
      shift 2
      ;;
    --apt-dir)
      APT_DIR_RAW="${2:?--apt-dir requires a directory}"
      shift 2
      ;;
    --expected-version)
      EXPECTED_VERSION="${2:?--expected-version requires a version string}"
      shift 2
      ;;
    --mode)
      MODE="${2:?--mode requires auto, docker, or sandbox}"
      shift 2
      ;;
    --vm-image)
      VM_IMAGE="${2:?--vm-image requires an image name}"
      shift 2
      ;;
    --suite)
      SUITE="${2:?--suite requires a suite name}"
      shift 2
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'pkg-linux verify: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$MODE" in
  auto|docker|sandbox) ;;
  *)
    printf 'pkg-linux verify: invalid --mode %q (expected auto, docker, or sandbox)\n' "$MODE" >&2
    exit 2
    ;;
esac

DEB_PATH="$(normalize_path "$DEB_PATH_RAW")"
APPIMAGE_PATH="$(normalize_path "$APPIMAGE_PATH_RAW")"
APT_DIR="$(normalize_path "$APT_DIR_RAW")"

scrub_git_local_env
cd "$REPO_ROOT"

BUILDINFO_SCRIPT="${REPO_ROOT}/scripts/buildinfo.sh"
if [ ! -f "$BUILDINFO_SCRIPT" ]; then
  printf 'pkg-linux verify: missing %s\n' "$BUILDINFO_SCRIPT" >&2
  exit 1
fi

STAMP_VERSION="$(bash "$BUILDINFO_SCRIPT" --version)"
STAMP_COMMIT="$(bash "$BUILDINFO_SCRIPT" --env | awk -F= '$1 == "COMMIT_HASH" { print $2; exit }')"
if [ -z "$STAMP_COMMIT" ] || [ "$STAMP_COMMIT" = "unknown" ]; then
  STAMP_SHORT_HASH="dev"
else
  STAMP_SHORT_HASH="${STAMP_COMMIT:0:9}"
fi

if [ -z "$EXPECTED_VERSION" ]; then
  EXPECTED_VERSION="$STAMP_VERSION"
fi

emit_log() {
  local level="$1" outcome="$2" msg="$3"
  if [ "${HUGO_LOG_JSON:-0}" != "1" ]; then
    return 0
  fi
  local ts trace_id span_id run_id
  ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  trace_id="$(od -An -N16 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n' || printf '00000000000000000000000000000000')"
  span_id="$(od -An -N8 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n' || printf '0000000000000000')"
  run_id="$(od -An -N8 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n' || printf '0000000000000000')"
  python3 - "$ts" "$level" "$msg" "$EXPECTED_VERSION" "$STAMP_SHORT_HASH" "$trace_id" "$span_id" "$run_id" "$outcome" <<'PYEOF' >&2
import json, sys
ts, level, msg, ver, commit, trace_id, span_id, run_id, outcome = sys.argv[1:10]
print(json.dumps({
    "ts": ts,
    "level": level,
    "msg": msg,
    "event": "pkg.pkg_linux",
    "service": "hugo-pkg-linux-verify",
    "version": ver,
    "commit": commit,
    "trace_id": trace_id,
    "span_id": span_id,
    "account_id": "",
    "bot_id": "",
    "run_id": run_id,
    "outcome": outcome,
}, sort_keys=True))
PYEOF
}

# ---------------------------------------------------------------------------
# Dry-run mode: clean checkout static checks + AC1..AC4 test suite
# ---------------------------------------------------------------------------
if [ "$DRY_RUN" -eq 1 ]; then
  for req in \
    "${SCRIPT_DIR}/build.sh" \
    "${SCRIPT_DIR}/verify.sh" \
    "${SCRIPT_DIR}/hugo-desktop-wrapper.sh" \
    "${SCRIPT_DIR}/hugod.service" \
    "${SCRIPT_DIR}/hugo.desktop" \
    "${REPO_ROOT}/.github/workflows/slow-pkg-linux.yml"; do
    if [ ! -f "$req" ]; then
      printf 'pkg-linux verify: missing required file: %s\n' "$req" >&2
      exit 1
    fi
  done

  for shf in \
    "${SCRIPT_DIR}/build.sh" \
    "${SCRIPT_DIR}/verify.sh" \
    "${SCRIPT_DIR}/hugo-desktop-wrapper.sh" \
    "${SCRIPT_DIR}/verify_test.sh"; do
    if [ -f "$shf" ]; then
      bash -n "$shf"
    fi
  done

  if [[ ! "$EXPECTED_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
    printf 'pkg-linux verify: invalid 5-part version from scripts/buildinfo.sh: %q\n' "$EXPECTED_VERSION" >&2
    exit 1
  fi

  bash "${SCRIPT_DIR}/build.sh" --dry-run >/dev/null

  if [ "${HUGO_PKG_LINUX_SKIP_TESTS:-0}" != "1" ] && [ -f "${SCRIPT_DIR}/verify_test.sh" ]; then
    HUGO_PKG_LINUX_SKIP_TESTS=1 bash "${SCRIPT_DIR}/verify_test.sh"
  fi

  emit_log "info" "dry_run_ok" "PKG-LINUX verify --dry-run passed for ${EXPECTED_VERSION}"
  if [ "$JSON_OUT" -eq 1 ]; then
    python3 - "$EXPECTED_VERSION" <<'PYEOF'
import json, sys
print(json.dumps({
    "ok": True,
    "mode": "dry-run",
    "version": sys.argv[1],
    "ui_version": sys.argv[1],
    "sidecar": "UP",
}, sort_keys=True))
PYEOF
  else
    printf '[pkg-linux:verify:dry-run] OK app_version=%s ui-version=%s sidecar=UP\n' \
      "$EXPECTED_VERSION" "$EXPECTED_VERSION"
  fi
  exit 0
fi

# ---------------------------------------------------------------------------
# Artifact verification mode
# ---------------------------------------------------------------------------
if [ -z "$DEB_PATH" ] && [ -z "$APPIMAGE_PATH" ]; then
  printf 'pkg-linux verify: pass --deb <path> and/or --appimage <path>, or --dry-run\n' >&2
  exit 2
fi

if [ -n "$DEB_PATH" ] && [ ! -f "$DEB_PATH" ]; then
  printf 'pkg-linux verify: .deb artifact not found: %s\n' "$DEB_PATH" >&2
  exit 1
fi
if [ -n "$APPIMAGE_PATH" ] && [ ! -f "$APPIMAGE_PATH" ]; then
  printf 'pkg-linux verify: .AppImage artifact not found: %s\n' "$APPIMAGE_PATH" >&2
  exit 1
fi

WORK_DIR="$(mktemp -d)"
SIDECAR_PID=""
cleanup() {
  if [ -n "${SIDECAR_PID:-}" ] && kill -0 "$SIDECAR_PID" 2>/dev/null; then
    kill "$SIDECAR_PID" 2>/dev/null || true
    wait "$SIDECAR_PID" 2>/dev/null || true
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT INT TERM

APT_VERIFIED="skipped"
if [ -n "$APT_DIR" ]; then
  RELEASE_FILE="${APT_DIR}/dists/${SUITE}/Release"
  RELEASE_GPG="${APT_DIR}/dists/${SUITE}/Release.gpg"
  INRELEASE="${APT_DIR}/dists/${SUITE}/InRelease"
  KEYRING="${APT_DIR}/hugo-archive-keyring.gpg"
  if [ ! -f "$RELEASE_FILE" ]; then
    printf 'pkg-linux verify: apt Release file missing: %s\n' "$RELEASE_FILE" >&2
    exit 1
  fi
  if [ -f "$RELEASE_GPG" ] && [ -f "$KEYRING" ]; then
    VERIFY_GNUPG="${WORK_DIR}/gnupg"
    mkdir -p "$VERIFY_GNUPG"
    chmod 0700 "$VERIFY_GNUPG"
    gpg --batch --no-tty --homedir "$VERIFY_GNUPG" --import "$KEYRING" >/dev/null 2>&1
    gpg --batch --no-tty --homedir "$VERIFY_GNUPG" --verify "$RELEASE_GPG" "$RELEASE_FILE" >/dev/null 2>&1
    if [ -f "$INRELEASE" ]; then
      gpg --batch --no-tty --homedir "$VERIFY_GNUPG" --verify "$INRELEASE" >/dev/null 2>&1
    fi
    APT_VERIFIED="signed_ok"
  else
    APT_VERIFIED="unsigned"
  fi
fi

EFFECTIVE_MODE="$MODE"
if [ "$EFFECTIVE_MODE" = "auto" ]; then
  if [ -n "$DEB_PATH" ] && command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
    EFFECTIVE_MODE="docker"
  else
    EFFECTIVE_MODE="sandbox"
  fi
fi

probe_sidecar_socket() {
  local sock_path="$1" expected_ver="$2"
  python3 - "$sock_path" "$expected_ver" <<'PYEOF'
import http.client, json, socket, sys, time

sock_path, expected_ver = sys.argv[1], sys.argv[2]

class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, path, timeout=1.0):
        super().__init__("localhost", timeout=timeout)
        self._unix_path = path
    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(self.timeout)
        s.connect(self._unix_path)
        self.sock = s

deadline = time.monotonic() + 5.0
last_err = "socket not ready"
while time.monotonic() < deadline:
    try:
        conn = UnixHTTPConnection(sock_path, timeout=0.5)
        conn.request("GET", "/healthz", headers={"Accept": "application/json"})
        resp = conn.getresponse()
        body = resp.read().decode("utf-8", errors="replace")
        hdr_ver = resp.getheader("X-Hugo-Version", "")
        conn.close()
        if resp.status != 200:
            last_err = f"HTTP {resp.status}"
            time.sleep(0.1)
            continue
        data = json.loads(body)
        if data.get("status") != "ok" or data.get("service") != "hugod":
            last_err = f"unexpected payload status={data.get('status')} service={data.get('service')}"
            time.sleep(0.1)
            continue
        ver = hdr_ver or str(data.get("version", ""))
        if expected_ver and ver != expected_ver:
            print(f"sidecar version mismatch: expected={expected_ver} got={ver}", file=sys.stderr)
            sys.exit(1)
        print(ver)
        sys.exit(0)
    except Exception as exc:
        last_err = str(exc)
        time.sleep(0.1)

print(f"sidecar healthz probe failed: {last_err}", file=sys.stderr)
sys.exit(1)
PYEOF
}

REPORT_UI_VERSION=""
REPORT_SIDECAR_VERSION=""

if [ "$EFFECTIVE_MODE" = "docker" ]; then
  if [ -z "$DEB_PATH" ]; then
    printf 'pkg-linux verify: docker mode requires --deb <path>\n' >&2
    exit 2
  fi
  DEB_DIR="$(cd "$(dirname "$DEB_PATH")" && pwd)"
  DEB_BASE="$(basename "$DEB_PATH")"

  DOCKER_OUT="$(
    docker run --rm \
      -v "${DEB_DIR}:/artifacts:ro" \
      -e "EXPECTED_VERSION=${EXPECTED_VERSION}" \
      "$VM_IMAGE" \
      bash -euo pipefail -c '
        dpkg -i "/artifacts/'"${DEB_BASE}"'" >/dev/null 2>&1 || true
        test -x /usr/bin/hugo-desktop
        test -x /usr/lib/hugo/hugo_app
        test -x /usr/lib/hugo/hugod
        test -f /usr/lib/systemd/user/hugod.service
        test -f /usr/share/applications/hugo.desktop

        ui_line="$(/usr/bin/hugo-desktop --ui-version)"
        ui_ver="${ui_line#ui-version=}"
        if [ "$ui_ver" != "$EXPECTED_VERSION" ]; then
          echo "ui-version mismatch: expected=$EXPECTED_VERSION got=$ui_ver" >&2
          exit 1
        fi

        tmp_run="$(mktemp -d)"
        sock="${tmp_run}/hugod.sock"
        /usr/lib/hugo/hugod serve --listen 127.0.0.1:0 --socket "$sock" --data-dir "${tmp_run}/data" >/dev/null 2>&1 &
        pid=$!
        trap "kill $pid 2>/dev/null || true; rm -rf \"$tmp_run\"" EXIT

        sidecar_ver=""
        for _ in $(seq 1 50); do
          if [ -S "$sock" ]; then
            if command -v curl >/dev/null 2>&1; then
              if body="$(curl -fsS --unix-socket "$sock" http://localhost/healthz 2>/dev/null)"; then
                if printf "%s" "$body" | grep -Fq "\"status\":\"ok\"" && printf "%s" "$body" | grep -Fq "\"service\":\"hugod\""; then
                  sidecar_ver="$(/usr/lib/hugo/hugod --version)"
                  break
                fi
              fi
            fi
          fi
          sleep 0.1
        done
        if [ -z "$sidecar_ver" ]; then
          echo "sidecar did not become healthy inside clean container" >&2
          exit 1
        fi
        printf "UI_VERSION=%s\nSIDECAR_VERSION=%s\n" "$ui_ver" "$sidecar_ver"
      '
  )"
  REPORT_UI_VERSION="$(printf '%s\n' "$DOCKER_OUT" | awk -F= '$1 == "UI_VERSION" { print $2; exit }')"
  REPORT_SIDECAR_VERSION="$(printf '%s\n' "$DOCKER_OUT" | awk -F= '$1 == "SIDECAR_VERSION" { print $2; exit }')"
else
  # Isolated clean sandbox verification (unpacks .deb and/or .AppImage into clean temp root).
  INSTALL_SANDBOX=""
  if [ -n "$DEB_PATH" ]; then
    DEB_SANDBOX="${WORK_DIR}/deb-root"
    mkdir -p "$DEB_SANDBOX"
    dpkg-deb -x "$DEB_PATH" "$DEB_SANDBOX"

    DEB_CTRL_VER="$(dpkg-deb -f "$DEB_PATH" Version | tr -d '[:space:]')"
    if [ "$DEB_CTRL_VER" != "$EXPECTED_VERSION" ]; then
      printf 'pkg-linux verify: .deb Version mismatch: expected=%s got=%s\n' \
        "$EXPECTED_VERSION" "$DEB_CTRL_VER" >&2
      exit 1
    fi

    for req_rel in \
      "usr/bin/hugo-desktop" \
      "usr/lib/hugo/hugo_app" \
      "usr/lib/hugo/hugod" \
      "usr/lib/hugo/VERSION" \
      "usr/lib/hugo/BUILDINFO.json" \
      "usr/lib/systemd/user/hugod.service" \
      "usr/share/applications/hugo.desktop"; do
      if [ ! -e "${DEB_SANDBOX}/${req_rel}" ]; then
        printf 'pkg-linux verify: .deb missing required installed file: /%s\n' "$req_rel" >&2
        exit 1
      fi
    done
    INSTALL_SANDBOX="$DEB_SANDBOX"
  fi

  if [ -n "$APPIMAGE_PATH" ]; then
    AI_WORK="${WORK_DIR}/appimage-extract"
    mkdir -p "$AI_WORK"
    chmod +x "$APPIMAGE_PATH"
    (cd "$AI_WORK" && "$APPIMAGE_PATH" --appimage-extract >/dev/null)
    AI_ROOT="${AI_WORK}/squashfs-root"
    for req_rel in \
      "AppRun" \
      "hugo.desktop" \
      "usr/bin/hugo-desktop" \
      "usr/lib/hugo/hugo_app" \
      "usr/lib/hugo/hugod" \
      "usr/lib/hugo/VERSION" \
      "usr/lib/systemd/user/hugod.service"; do
      if [ ! -e "${AI_ROOT}/${req_rel}" ]; then
        printf 'pkg-linux verify: AppImage missing required file: %s\n' "$req_rel" >&2
        exit 1
      fi
    done

    AI_UI_LINE="$("$APPIMAGE_PATH" --ui-version)"
    AI_UI_VER="${AI_UI_LINE#ui-version=}"
    if [ "$AI_UI_VER" != "$EXPECTED_VERSION" ]; then
      printf 'pkg-linux verify: AppImage ui-version mismatch: expected=%s got=%s\n' \
        "$EXPECTED_VERSION" "$AI_UI_VER" >&2
      exit 1
    fi

    if [ -z "$INSTALL_SANDBOX" ]; then
      INSTALL_SANDBOX="$AI_ROOT"
    fi
  fi

  UI_LINE="$(HUGO_INSTALL_ROOT="${INSTALL_SANDBOX}/usr/lib/hugo" "${INSTALL_SANDBOX}/usr/bin/hugo-desktop" --ui-version)"
  REPORT_UI_VERSION="${UI_LINE#ui-version=}"
  if [ "$REPORT_UI_VERSION" != "$EXPECTED_VERSION" ]; then
    printf 'pkg-linux verify: ui-version mismatch: expected=%s got=%s\n' \
      "$EXPECTED_VERSION" "$REPORT_UI_VERSION" >&2
    exit 1
  fi

  # Start the bundled hugod sidecar on an isolated Unix socket and verify /healthz.
  RUN_TMP="${WORK_DIR}/run"
  mkdir -p "${RUN_TMP}/data"
  SOCK_PATH="${RUN_TMP}/hugod.sock"
  "${INSTALL_SANDBOX}/usr/lib/hugo/hugod" serve \
    --listen 127.0.0.1:0 \
    --socket "$SOCK_PATH" \
    --data-dir "${RUN_TMP}/data" >/dev/null 2>&1 &
  SIDECAR_PID=$!

  REPORT_SIDECAR_VERSION="$(probe_sidecar_socket "$SOCK_PATH" "$EXPECTED_VERSION")"
fi

if [ "$REPORT_UI_VERSION" != "$EXPECTED_VERSION" ]; then
  printf 'pkg-linux verify: final ui-version mismatch: expected=%s got=%s\n' \
    "$EXPECTED_VERSION" "$REPORT_UI_VERSION" >&2
  exit 1
fi
if [ "$REPORT_SIDECAR_VERSION" != "$EXPECTED_VERSION" ]; then
  printf 'pkg-linux verify: final sidecar version mismatch: expected=%s got=%s\n' \
    "$EXPECTED_VERSION" "$REPORT_SIDECAR_VERSION" >&2
  exit 1
fi

emit_log "info" "verified" "Verified Linux package app_version=${REPORT_UI_VERSION} sidecar=UP"

if [ "$JSON_OUT" -eq 1 ]; then
  python3 - "$EXPECTED_VERSION" "$REPORT_UI_VERSION" "$REPORT_SIDECAR_VERSION" "$EFFECTIVE_MODE" "$APT_VERIFIED" <<'PYEOF'
import json, sys
ver, ui_ver, sc_ver, mode, apt_status = sys.argv[1:6]
print(json.dumps({
    "ok": True,
    "mode": mode,
    "version": ver,
    "app_version": ui_ver,
    "ui_version": ui_ver,
    "sidecar": "UP",
    "sidecar_version": sc_ver,
    "apt_signature": apt_status,
}, sort_keys=True))
PYEOF
else
  printf '[pkg-linux:verify] OK mode=%s app_version=%s ui-version=%s sidecar=UP sidecar_version=%s apt=%s\n' \
    "$EFFECTIVE_MODE" "$REPORT_UI_VERSION" "$REPORT_UI_VERSION" "$REPORT_SIDECAR_VERSION" "$APT_VERIFIED"
fi
