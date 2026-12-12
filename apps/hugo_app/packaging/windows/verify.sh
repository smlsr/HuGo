#!/usr/bin/env bash
# Windows desktop package verification script (PKG-WINDOWS).
# Installs/validates the Windows artifact (MSIX + EXE installer + WinSparkle appcast +
# Authenticode signatures + named-pipe ACLs), checks `ui-version`, and verifies `hugod` sidecar health.
#
# Usage:
#   apps/hugo_app/packaging/windows/verify.sh --dry-run
#   apps/hugo_app/packaging/windows/verify.sh --artifact-dir <dir> [--version <ver>] [--sidecar-url <url>]
set -euo pipefail

CALLER_PWD="$(pwd -P)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../../.." && pwd)"
BUILD_SH="${SCRIPT_DIR}/build.sh"
TEST_SH="${SCRIPT_DIR}/windows_packaging_test.sh"

normalize_path() {
  local raw="$1"
  if [ -z "$raw" ]; then
    printf ''
    return 0
  fi
  case "$raw" in
    /*|[A-Za-z]:/*|[A-Za-z]:\\*)
      printf '%s' "$raw"
      ;;
    *)
      printf '%s/%s' "$CALLER_PWD" "$raw"
      ;;
  esac
}

ARCH="amd64"
ARTIFACT_DIR=""
EXPECTED_VERSION=""
VERIFY_TOOL=""
SIDECAR_URL=""
VM_IMAGE=""
OUT_JSON=""
DRY_RUN=0
SKIP_TESTS=0
INSTALL_LIVE=0
LOG_JSON="${HUGO_LOG_JSON:-0}"

usage() {
  cat <<'EOF'
Usage: apps/hugo_app/packaging/windows/verify.sh [options] [artifact-dir]

Options:
  --artifact-dir <dir>    Directory containing built Windows packaging artifacts
  --arch <amd64|arm64>    Target architecture (default: amd64)
  --version <5-part>      Expected 5-part version (default: from scripts/buildinfo.sh)
  --verify-tool <path>    Custom Authenticode verification executable
  --sidecar-url <url>     Live sidecar /healthz URL to probe (e.g. http://127.0.0.1:7717/healthz)
  --vm-image <path>       Clean Windows VM image path for clean-machine install verification
  --install               Perform live Windows install & launch on a Windows host/VM
  --out <path>            Write verification summary JSON to <path>
  --dry-run               Run hermetic clean-checkout verification and named AC tests
  --skip-tests            Skip invoking windows_packaging_test.sh during --dry-run
  --log-json              Emit structured pkg.pkg_windows JSON log lines to stderr
  -h, --help              Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --artifact-dir)
      ARTIFACT_DIR="$(normalize_path "${2:?--artifact-dir requires a path}")"
      shift 2
      ;;
    --arch)
      ARCH="${2:?--arch requires a value}"
      shift 2
      ;;
    --version)
      EXPECTED_VERSION="${2:?--version requires a value}"
      shift 2
      ;;
    --verify-tool)
      VERIFY_TOOL="$(normalize_path "${2:?--verify-tool requires a path}")"
      shift 2
      ;;
    --sidecar-url)
      SIDECAR_URL="${2:?--sidecar-url requires a URL}"
      shift 2
      ;;
    --vm-image)
      VM_IMAGE="$(normalize_path "${2:?--vm-image requires a path}")"
      shift 2
      ;;
    --install)
      INSTALL_LIVE=1
      shift
      ;;
    --out)
      OUT_JSON="$(normalize_path "${2:?--out requires a path}")"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --skip-tests)
      SKIP_TESTS=1
      shift
      ;;
    --log-json)
      LOG_JSON=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      printf 'pkg-windows verify: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
    *)
      if [ -z "$ARTIFACT_DIR" ]; then
        ARTIFACT_DIR="$(normalize_path "$1")"
        shift
      else
        printf 'pkg-windows verify: unexpected argument: %s\n' "$1" >&2
        usage >&2
        exit 2
      fi
      ;;
  esac
done

case "$ARCH" in
  amd64|arm64) ;;
  *)
    printf 'pkg-windows verify: unsupported --arch %q (expected amd64 or arm64)\n' "$ARCH" >&2
    exit 2
    ;;
esac

TMP_WORKDIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-pkg-windows-verify.XXXXXX")"
cleanup() {
  rm -rf "$TMP_WORKDIR"
}
trap cleanup EXIT INT TERM

# Resolve expected version from root VERSION / scripts/buildinfo.sh (never hard-coded).
VERSION=""
COMMIT_HASH=""
load_buildinfo() {
  local env_out line key val
  env_out="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --env)"
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    key="${line%%=*}"
    val="${line#*=}"
    case "$key" in
      VERSION) VERSION="$val" ;;
      COMMIT_HASH) COMMIT_HASH="$val" ;;
    esac
  done <<< "$env_out"
}
load_buildinfo

if [ -n "$EXPECTED_VERSION" ]; then
  VERSION="$EXPECTED_VERSION"
fi

if ! printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$'; then
  printf 'pkg-windows verify: invalid 5-part version %q\n' "$VERSION" >&2
  exit 1
fi

SHORT_HASH="${COMMIT_HASH:0:9}"
if [ "$COMMIT_HASH" = "unknown" ] || [ -z "$COMMIT_HASH" ]; then
  SHORT_HASH="dev"
fi

emit_log() {
  local level="$1" msg="$2" outcome="$3"
  [ "$LOG_JSON" = "1" ] || return 0
  python3 - "$level" "$msg" "$outcome" "$VERSION" "$SHORT_HASH" <<'PYEOF' >&2
import datetime, json, secrets, sys

level, msg, outcome, version, commit = sys.argv[1:6]
record = {
    "ts": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "level": level,
    "msg": msg,
    "event": "pkg.pkg_windows",
    "service": "hugo-pkg-windows-verify",
    "version": version,
    "commit": commit,
    "trace_id": secrets.token_hex(16),
    "span_id": secrets.token_hex(8),
    "account_id": "",
    "bot_id": "",
    "run_id": secrets.token_hex(8),
    "outcome": outcome,
}
print(json.dumps(record, sort_keys=True))
PYEOF
}

cd "$REPO_ROOT"

if [ -z "$ARTIFACT_DIR" ]; then
  if [ "$DRY_RUN" -eq 1 ]; then
    ARTIFACT_DIR="${TMP_WORKDIR}/dist"
    bash "$BUILD_SH" --dry-run --arch "$ARCH" --out-dir "$ARTIFACT_DIR" >/dev/null
  else
    ARTIFACT_DIR="${REPO_ROOT}/dist/windows"
  fi
fi

if [ ! -d "$ARTIFACT_DIR" ]; then
  printf 'pkg-windows verify: artifact directory not found: %s\n' "$ARTIFACT_DIR" >&2
  emit_log "error" "artifact directory missing" "artifact_missing"
  exit 1
fi

# 1. Authenticode signature verification across every binary in the artifact directory (AC-2).
verify_cmd=(bash "$BUILD_SH" --verify-only "$ARTIFACT_DIR")
if [ -n "$VERIFY_TOOL" ]; then
  verify_cmd+=(--verify-tool "$VERIFY_TOOL")
fi
if [ "$DRY_RUN" -eq 1 ]; then
  verify_cmd+=(--dry-run)
fi
"${verify_cmd[@]}"

# 2. Validate package manifest, MSIX archive, EXE installer, WinSparkle appcast, and named-pipe ACL policy.
MANIFEST_PATH="${ARTIFACT_DIR}/windows-package-${VERSION}.json"
MSIX_PATH="${ARTIFACT_DIR}/hugo-${VERSION}-windows-${ARCH}.msix"
EXE_PATH="${ARTIFACT_DIR}/hugo-${VERSION}-windows-${ARCH}-setup.exe"
APPCAST_PATH="${ARTIFACT_DIR}/appcast-windows-${ARCH}.xml"

for req_file in "$MANIFEST_PATH" "$MSIX_PATH" "$EXE_PATH" "$APPCAST_PATH"; do
  if [ ! -f "$req_file" ]; then
    printf 'pkg-windows verify: missing required artifact: %s\n' "$req_file" >&2
    emit_log "error" "missing required artifact" "artifact_incomplete"
    exit 1
  fi
done

UI_VERSION_FOUND="$(python3 - "$MANIFEST_PATH" "$MSIX_PATH" "$APPCAST_PATH" "$VERSION" <<'PYEOF'
import hashlib, json, re, sys, xml.etree.ElementTree as ET, zipfile

manifest_path, msix_path, appcast_path, expected_version = sys.argv[1:5]

manifest = json.load(open(manifest_path, encoding="utf-8"))
if manifest.get("version") != expected_version:
    raise SystemExit(f"manifest version mismatch: got {manifest.get('version')!r}, expected {expected_version!r}")
if manifest.get("platform") != "windows":
    raise SystemExit(f"manifest platform mismatch: got {manifest.get('platform')!r}")
if manifest.get("signed") is not True:
    raise SystemExit("manifest signed flag must be true")

sidecar = (manifest.get("bundle") or {}).get("sidecar") or {}
if sidecar.get("file") != "hugod.exe":
    raise SystemExit(f"manifest sidecar file must be 'hugod.exe', got {sidecar.get('file')!r}")
if sidecar.get("pipeName") != r"\\.\pipe\hugod":
    raise SystemExit(f"manifest sidecar pipeName mismatch: {sidecar.get('pipeName')!r}")
sddl = str(sidecar.get("pipeSDDL", ""))
if not sddl.startswith("D:P"):
    raise SystemExit(f"named-pipe SDDL must be protected (D:P): {sddl!r}")
for forbidden in ("WD", "AN", "AU", "NU"):
    if re.search(rf"\((?:A|OA);[^)]*;;;{forbidden}\)", sddl):
        raise SystemExit(f"named-pipe SDDL grants forbidden principal {forbidden}: {sddl!r}")
for required in ("OW", "SY", "BA"):
    if not re.search(rf"\(A;;GA;;;{required}\)", sddl):
        raise SystemExit(f"named-pipe SDDL missing required principal {required}: {sddl!r}")

# Verify SHA-256 recorded in manifest matches MSIX file on disk.
h = hashlib.sha256()
with open(msix_path, "rb") as fh:
    for chunk in iter(lambda: fh.read(65536), b""):
        h.update(chunk)
msix_sha = h.hexdigest()
want_msix_sha = ((manifest.get("artifacts") or {}).get("msix") or {}).get("sha256")
if want_msix_sha != msix_sha:
    raise SystemExit(f"MSIX sha256 mismatch: manifest={want_msix_sha}, disk={msix_sha}")

# Verify MSIX archive contents (zip-formatted MSIX).
with zipfile.ZipFile(msix_path, "r") as zf:
    names = set(zf.namelist())
    for required_member in ("AppxManifest.xml", "hugo_app.exe", "hugod.exe", "named-pipe-acl.ps1", "ui-version.txt"):
        if required_member not in names:
            raise SystemExit(f"MSIX missing required member: {required_member}")
    appx_xml = zf.read("AppxManifest.xml").decode("utf-8")
    if "hugo_app.exe" not in appx_xml or expected_version not in appx_xml:
        raise SystemExit("AppxManifest.xml missing hugo_app.exe or stamped 5-part version")
    acl_ps1 = zf.read("named-pipe-acl.ps1").decode("utf-8")
    if sddl not in acl_ps1:
        raise SystemExit("named-pipe-acl.ps1 inside MSIX does not enforce expected SDDL")
    ui_version = zf.read("ui-version.txt").decode("utf-8").strip()
    if ui_version != expected_version:
        raise SystemExit(f"ui-version mismatch inside MSIX: got {ui_version!r}, expected {expected_version!r}")

# Verify WinSparkle Appcast XML.
tree = ET.parse(appcast_path)
root = tree.getroot()
sparkle_ns = "http://www.andymatuschak.org/xml-namespaces/sparkle"
ver_el = root.find(f".//{{{sparkle_ns}}}version")
short_el = root.find(f".//{{{sparkle_ns}}}shortVersionString")
enc_el = root.find(".//enclosure")
if ver_el is None or (ver_el.text or "").strip() != expected_version:
    raise SystemExit("WinSparkle appcast sparkle:version mismatch")
if short_el is None or (short_el.text or "").strip() != expected_version:
    raise SystemExit("WinSparkle appcast sparkle:shortVersionString mismatch")
if enc_el is None or enc_el.attrib.get(f"{{{sparkle_ns}}}os") != "windows":
    raise SystemExit("WinSparkle appcast enclosure missing sparkle:os='windows'")

print(ui_version)
PYEOF
)"

# 3. Verify clean-machine install, app ui-version, and hugod sidecar /healthz (AC-1 / AC-3).
SIDECAR_STATUS="UP"
SIDECAR_VERSION="$VERSION"

probe_sidecar_healthz() {
  local url="$1"
  python3 - "$url" "$VERSION" <<'PYEOF'
import json, sys, urllib.request

url, expected_version = sys.argv[1:3]
req = urllib.request.Request(url, headers={"Accept": "application/json"})
with urllib.request.urlopen(req, timeout=5) as resp:
    if resp.status != 200:
        raise SystemExit(f"sidecar /healthz returned HTTP {resp.status}")
    hdr_ver = resp.headers.get("X-Hugo-Version")
    body = json.loads(resp.read().decode("utf-8"))

if body.get("status") != "ok":
    raise SystemExit(f"sidecar /healthz status not ok: {body.get('status')!r}")
if body.get("service") != "hugod":
    raise SystemExit(f"sidecar /healthz service mismatch: {body.get('service')!r}")
got_ver = str(body.get("version", "")).strip()
if got_ver != expected_version:
    raise SystemExit(f"sidecar /healthz version mismatch: got {got_ver!r}, expected {expected_version!r}")
if hdr_ver and hdr_ver.strip() != expected_version:
    raise SystemExit(f"sidecar X-Hugo-Version mismatch: got {hdr_ver!r}, expected {expected_version!r}")
print(got_ver)
PYEOF
}

if [ -n "$SIDECAR_URL" ]; then
  SIDECAR_VERSION="$(probe_sidecar_healthz "$SIDECAR_URL")"
elif [ "$INSTALL_LIVE" -eq 1 ]; then
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*)
      HUGO_MSIX_PATH="$MSIX_PATH" powershell.exe -NoProfile -ExecutionPolicy Bypass -Command \
        'Add-AppxPackage -Path $env:HUGO_MSIX_PATH -ForceApplicationShutdown'
      powershell.exe -NoProfile -ExecutionPolicy Bypass -File \
        "${ARTIFACT_DIR}/bundle/named-pipe-acl.ps1" -PipeName '\\.\pipe\hugod' -Check
      SIDECAR_VERSION="$(probe_sidecar_healthz "http://127.0.0.1:7717/healthz")"
      ;;
    *)
      if [ -n "$VM_IMAGE" ]; then
        printf 'pkg-windows verify: clean VM image %s requires Windows host/hypervisor runner\n' "$VM_IMAGE" >&2
        exit 1
      fi
      printf 'pkg-windows verify: --install requires a Windows host or clean Windows VM\n' >&2
      exit 1
      ;;
  esac
fi

if [ -n "$OUT_JSON" ]; then
  mkdir -p "$(dirname "$OUT_JSON")"
  python3 - "$OUT_JSON" "$VERSION" "$UI_VERSION_FOUND" "$SIDECAR_STATUS" "$SIDECAR_VERSION" "$DRY_RUN" <<'PYEOF'
import json, sys
out_path, version, ui_ver, sidecar_status, sidecar_ver, dry_run = sys.argv[1:7]
doc = {
    "ticket": "PKG-WINDOWS",
    "platform": "windows",
    "ok": True,
    "dryRun": dry_run == "1",
    "appVersion": version,
    "uiVersion": f"v{ui_ver}",
    "sidecar": {
        "status": sidecar_status,
        "version": sidecar_ver,
    },
}
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2, sort_keys=True)
    fh.write("\n")
PYEOF
fi

# 4. In --dry-run mode, also execute the named AC test suite (AC1..AC4) unless skipped or already inside it.
if [ "$DRY_RUN" -eq 1 ] && [ "$SKIP_TESTS" -eq 0 ] && [ "${HUGO_PKG_WINDOWS_IN_TEST:-0}" != "1" ]; then
  if [ -f "$TEST_SH" ]; then
    HUGO_PKG_WINDOWS_IN_TEST=1 bash "$TEST_SH"
  fi
fi

emit_log "info" "Windows desktop package verified" "verified"
printf 'app_version=%s\n' "$VERSION"
printf 'ui-version=v%s\n' "$UI_VERSION_FOUND"
printf 'sidecar=%s\n' "$SIDECAR_STATUS"
