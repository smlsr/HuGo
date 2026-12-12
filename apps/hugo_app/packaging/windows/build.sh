#!/usr/bin/env bash
# Windows desktop packaging and Authenticode signing pipeline (PKG-WINDOWS).
# Produces:
#   - MSIX package:      hugo-<version>-windows-<arch>.msix
#   - EXE installer:     hugo-<version>-windows-<arch>-setup.exe
#   - WinSparkle feed:   appcast-windows-<arch>.xml
#   - Package manifest:  windows-package-<version>.json
# Bundles `hugo_app.exe`, stamped `hugod.exe` sidecar, and named-pipe ACL helper.
#
# Usage:
#   apps/hugo_app/packaging/windows/build.sh [options]
#   apps/hugo_app/packaging/windows/build.sh --verify-only <dir>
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
    /*|[A-Za-z]:/*|[A-Za-z]:\\*)
      printf '%s' "$raw"
      ;;
    *)
      printf '%s/%s' "$CALLER_PWD" "$raw"
      ;;
  esac
}

ARCH="amd64"
OUT_DIR=""
APP_BUNDLE=""
HUGOD_BIN=""
SIGN_TOOL=""
VERIFY_TOOL=""
MAKEMSIX_BIN=""
ISCC_BIN=""
PFX_PATH=""
VERIFY_ONLY=""
DRY_RUN=0
LOG_JSON="${HUGO_LOG_JSON:-0}"
FEED_BASE_URL="${HUGO_WINSPARKLE_FEED_BASE_URL:-https://releases.hugo.ai/windows}"
TIMESTAMP_URL="${WINDOWS_SIGN_TIMESTAMP_URL:-http://timestamp.digicert.com}"
PUBLISHER="${WINDOWS_PUBLISHER:-CN=HUGO AI, O=HUGO AI, C=US}"
PIPE_NAME='\\.\pipe\hugod'
PIPE_SDDL='D:P(A;;GA;;;OW)(A;;GA;;;SY)(A;;GA;;;BA)'

usage() {
  cat <<'EOF'
Usage: apps/hugo_app/packaging/windows/build.sh [options]

Options:
  --arch <amd64|arm64>       Target Windows architecture (default: amd64)
  --out-dir <dir>            Output directory (default: dist/windows)
  --app-bundle <dir>         Pre-built Flutter Windows Release bundle directory
  --hugod-bin <path>         Pre-built Windows hugod.exe sidecar binary
  --sign-tool <path>         Custom Authenticode signing executable
  --verify-tool <path>       Custom Authenticode verification executable
  --makemsix <path>          Path to makeappx.exe / makemsix
  --iscc <path>              Path to Inno Setup ISCC.exe
  --pfx <path>               Path to Authenticode PFX certificate
  --verify-only <dir>        Verify Authenticode signatures for all binaries in <dir> and exit
  --feed-base-url <url>      Base URL for WinSparkle appcast enclosures
  --dry-run                  Hermetic dry-run build (no Windows toolchain required)
  --log-json                 Emit structured pkg.pkg_windows JSON log lines to stderr
  -h, --help                 Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --arch)
      ARCH="${2:?--arch requires a value}"
      shift 2
      ;;
    --out-dir)
      OUT_DIR="$(normalize_path "${2:?--out-dir requires a path}")"
      shift 2
      ;;
    --app-bundle)
      APP_BUNDLE="$(normalize_path "${2:?--app-bundle requires a path}")"
      shift 2
      ;;
    --hugod-bin)
      HUGOD_BIN="$(normalize_path "${2:?--hugod-bin requires a path}")"
      shift 2
      ;;
    --sign-tool)
      SIGN_TOOL="$(normalize_path "${2:?--sign-tool requires a path}")"
      shift 2
      ;;
    --verify-tool)
      VERIFY_TOOL="$(normalize_path "${2:?--verify-tool requires a path}")"
      shift 2
      ;;
    --makemsix)
      MAKEMSIX_BIN="$(normalize_path "${2:?--makemsix requires a path}")"
      shift 2
      ;;
    --iscc)
      ISCC_BIN="$(normalize_path "${2:?--iscc requires a path}")"
      shift 2
      ;;
    --pfx)
      PFX_PATH="$(normalize_path "${2:?--pfx requires a path}")"
      shift 2
      ;;
    --verify-only)
      VERIFY_ONLY="$(normalize_path "${2:?--verify-only requires a directory}")"
      shift 2
      ;;
    --feed-base-url)
      FEED_BASE_URL="${2:?--feed-base-url requires a URL}"
      shift 2
      ;;
    --dry-run)
      DRY_RUN=1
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
    *)
      printf 'pkg-windows build: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$ARCH" in
  amd64) MSIX_ARCH="x64" ;;
  arm64) MSIX_ARCH="arm64" ;;
  *)
    printf 'pkg-windows build: unsupported --arch %q (expected amd64 or arm64)\n' "$ARCH" >&2
    exit 2
    ;;
esac

if [ -z "$OUT_DIR" ]; then
  OUT_DIR="${REPO_ROOT}/dist/windows"
fi

TMP_WORKDIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-pkg-windows-build.XXXXXX")"
cleanup() {
  rm -rf "$TMP_WORKDIR"
}
trap cleanup EXIT INT TERM

# Compute 5-part version strictly from root VERSION / scripts/buildinfo.sh (never hard-coded).
VERSION=""
BASE_VERSION=""
BUILD_NUMBER=""
COMMIT_HASH=""
BUILD_DATE=""

load_buildinfo() {
  local env_out line key val
  env_out="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --env)"
  while IFS= read -r line; do
    [ -n "$line" ] || continue
    key="${line%%=*}"
    val="${line#*=}"
    case "$key" in
      VERSION) VERSION="$val" ;;
      BASE_VERSION) BASE_VERSION="$val" ;;
      BUILD_NUMBER) BUILD_NUMBER="$val" ;;
      COMMIT_HASH) COMMIT_HASH="$val" ;;
      BUILD_DATE) BUILD_DATE="$val" ;;
    esac
  done <<< "$env_out"

  if ! printf '%s' "$VERSION" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$'; then
    printf 'pkg-windows build: invalid 5-part version from scripts/buildinfo.sh: %q\n' "$VERSION" >&2
    exit 1
  fi
}

load_buildinfo

SHORT_HASH="${COMMIT_HASH:0:9}"
if [ "$COMMIT_HASH" = "unknown" ] || [ -z "$COMMIT_HASH" ]; then
  SHORT_HASH="dev"
fi
MSIX_REV="$((10#${BUILD_NUMBER} % 65536))"
MSIX_VERSION="${BASE_VERSION}.${MSIX_REV}"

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
    "service": "hugo-pkg-windows",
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

sha256_file() {
  local target="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$target" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$target" | awk '{print $1}'
  else
    python3 - "$target" <<'PYEOF'
import hashlib, sys
h = hashlib.sha256()
with open(sys.argv[1], "rb") as fh:
    for chunk in iter(lambda: fh.read(65536), b""):
        h.update(chunk)
print(h.hexdigest())
PYEOF
  fi
}

prepare_pfx_if_encoded() {
  if [ -n "$PFX_PATH" ]; then
    return 0
  fi
  if [ -n "${WINDOWS_SIGN_PFX_PATH:-}" ]; then
    PFX_PATH="$WINDOWS_SIGN_PFX_PATH"
    return 0
  fi
  if [ -n "${WINDOWS_SIGN_PFX_BASE64:-}" ]; then
    PFX_PATH="${TMP_WORKDIR}/signing-cert.pfx"
    umask 077
    python3 - "$PFX_PATH" <<'PYEOF'
import base64, os, sys
raw = os.environ.get("WINDOWS_SIGN_PFX_BASE64", "")
data = base64.b64decode(raw.encode("ascii"))
with open(sys.argv[1], "wb") as fh:
    fh.write(data)
PYEOF
    chmod 600 "$PFX_PATH"
  fi
}

sign_binary() {
  local target="$1"
  if [ ! -f "$target" ]; then
    printf 'pkg-windows build: cannot sign missing file: %s\n' "$target" >&2
    exit 1
  fi

  if [ -n "$SIGN_TOOL" ]; then
    "$SIGN_TOOL" "$target"
    return 0
  fi

  if [ "$DRY_RUN" -eq 1 ]; then
    local digest sig_file
    digest="$(sha256_file "$target")"
    sig_file="${target}.authenticode.json"
    python3 - "$sig_file" "$(basename "$target")" "$digest" "$PUBLISHER" "$TIMESTAMP_URL" "$VERSION" "$BUILD_DATE" <<'PYEOF'
import json, sys
sig_path, filename, digest, publisher, ts_url, version, build_date = sys.argv[1:8]
doc = {
    "format": "authenticode-dry-run",
    "status": "signed",
    "algorithm": "SHA256",
    "file": filename,
    "sha256": digest,
    "publisher": publisher,
    "timestampUrl": ts_url,
    "version": version,
    "signedAt": build_date,
}
with open(sig_path, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2, sort_keys=True)
    fh.write("\n")
PYEOF
    return 0
  fi

  local signtool_cmd=""
  if command -v signtool.exe >/dev/null 2>&1; then
    signtool_cmd="signtool.exe"
  elif command -v signtool >/dev/null 2>&1; then
    signtool_cmd="signtool"
  else
    printf 'pkg-windows build: signtool.exe not found on PATH (pass --sign-tool or use --dry-run)\n' >&2
    emit_log "error" "signtool missing for Authenticode signing" "signing_tool_missing"
    exit 1
  fi

  prepare_pfx_if_encoded
  if [ -n "$PFX_PATH" ]; then
    if [ -n "${WINDOWS_SIGN_PFX_PASSWORD:-}" ]; then
      "$signtool_cmd" sign /fd SHA256 /tr "$TIMESTAMP_URL" /td SHA256 /f "$PFX_PATH" /p "$WINDOWS_SIGN_PFX_PASSWORD" "$target" >/dev/null
    else
      "$signtool_cmd" sign /fd SHA256 /tr "$TIMESTAMP_URL" /td SHA256 /f "$PFX_PATH" "$target" >/dev/null
    fi
  elif [ -n "${WINDOWS_SIGN_CERT_THUMBPRINT:-}" ]; then
    "$signtool_cmd" sign /fd SHA256 /tr "$TIMESTAMP_URL" /td SHA256 /sha1 "$WINDOWS_SIGN_CERT_THUMBPRINT" "$target" >/dev/null
  else
    printf 'pkg-windows build: no Authenticode signing identity configured (set WINDOWS_SIGN_PFX_PATH, WINDOWS_SIGN_PFX_BASE64, or WINDOWS_SIGN_CERT_THUMBPRINT)\n' >&2
    emit_log "error" "missing Authenticode signing identity" "signing_identity_missing"
    exit 1
  fi
}

verify_signatures() {
  local scan_dir="$1"
  if [ ! -d "$scan_dir" ]; then
    printf 'pkg-windows verify-signatures: directory not found: %s\n' "$scan_dir" >&2
    return 1
  fi

  local binaries_list
  binaries_list="$(find "$scan_dir" -type f \( -name '*.exe' -o -name '*.dll' -o -name '*.msix' \) | LC_ALL=C sort)"
  if [ -z "$binaries_list" ]; then
    printf 'pkg-windows verify-signatures: no Windows binaries (*.exe, *.dll, *.msix) found in %s\n' "$scan_dir" >&2
    return 1
  fi

  local signtool_cmd=""
  if [ "$DRY_RUN" -eq 0 ] && [ -z "$VERIFY_TOOL" ]; then
    if command -v signtool.exe >/dev/null 2>&1; then
      signtool_cmd="signtool.exe"
    elif command -v signtool >/dev/null 2>&1; then
      signtool_cmd="signtool"
    fi
  fi

  local failed=0 checked=0 file
  while IFS= read -r file; do
    [ -n "$file" ] || continue
    checked=$((checked + 1))

    if [ -n "$VERIFY_TOOL" ]; then
      if ! "$VERIFY_TOOL" "$file" >/dev/null 2>&1; then
        printf 'pkg-windows verify-signatures FAIL: unsigned or invalid Authenticode signature: %s\n' "$file" >&2
        failed=1
      fi
      continue
    fi

    if [ -n "$signtool_cmd" ]; then
      if ! "$signtool_cmd" verify /pa /q "$file" >/dev/null 2>&1; then
        printf 'pkg-windows verify-signatures FAIL: unsigned or invalid Authenticode signature: %s\n' "$file" >&2
        failed=1
      fi
      continue
    fi

    local sig_file="${file}.authenticode.json"
    if [ ! -f "$sig_file" ]; then
      printf 'pkg-windows verify-signatures FAIL: unsigned binary (missing Authenticode signature): %s\n' "$file" >&2
      failed=1
      continue
    fi

    local actual_sha
    actual_sha="$(sha256_file "$file")"
    if ! python3 - "$sig_file" "$actual_sha" "$(basename "$file")" <<'PYEOF'
import json, sys
sig_path, actual_sha, expected_name = sys.argv[1:4]
try:
    doc = json.load(open(sig_path, encoding="utf-8"))
except Exception:
    sys.exit(1)
if not isinstance(doc, dict):
    sys.exit(1)
if doc.get("status") != "signed":
    sys.exit(1)
if doc.get("algorithm") != "SHA256":
    sys.exit(1)
if doc.get("sha256") != actual_sha:
    sys.exit(1)
if doc.get("file") != expected_name:
    sys.exit(1)
if not str(doc.get("publisher", "")).strip():
    sys.exit(1)
PYEOF
    then
      printf 'pkg-windows verify-signatures FAIL: invalid or tampered Authenticode signature: %s\n' "$file" >&2
      failed=1
    fi
  done <<< "$binaries_list"

  if [ "$failed" -ne 0 ]; then
    emit_log "error" "Authenticode signature verification failed" "signature_verification_failed"
    return 1
  fi

  printf 'pkg-windows verify-signatures OK: %d binary(ies) verified in %s\n' "$checked" "$scan_dir"
  return 0
}

if [ -n "$VERIFY_ONLY" ]; then
  verify_signatures "$VERIFY_ONLY"
  exit $?
fi

cd "$REPO_ROOT"
mkdir -p "$OUT_DIR"

STAGE_DIR="${TMP_WORKDIR}/stage"
MSIX_ROOT="${TMP_WORKDIR}/msix"
mkdir -p "$STAGE_DIR" "$MSIX_ROOT"

# 1. Stage Flutter Windows app bundle + stamped hugod.exe sidecar.
if [ "$DRY_RUN" -eq 1 ]; then
  if [ -n "$APP_BUNDLE" ] && [ -d "$APP_BUNDLE" ]; then
    cp -R "${APP_BUNDLE}/." "${STAGE_DIR}/"
  else
    printf 'HUGO-WINDOWS-APP-DRY-RUN version=%s commit=%s\n' "$VERSION" "$COMMIT_HASH" > "${STAGE_DIR}/hugo_app.exe"
    printf 'HUGO-FLUTTER-RUNTIME-DRY-RUN version=%s\n' "$VERSION" > "${STAGE_DIR}/flutter_windows.dll"
  fi

  if [ -n "$HUGOD_BIN" ] && [ -f "$HUGOD_BIN" ]; then
    cp "$HUGOD_BIN" "${STAGE_DIR}/hugod.exe"
  else
    printf 'HUGO-SIDECAR-DRY-RUN service=hugod version=%s commit=%s\n' "$VERSION" "$COMMIT_HASH" > "${STAGE_DIR}/hugod.exe"
  fi
else
  if [ -z "$APP_BUNDLE" ]; then
    make --no-print-directory app-build PLATFORM=windows
    APP_BUNDLE="${REPO_ROOT}/apps/hugo_app/build/windows/${MSIX_ARCH}/runner/Release"
  fi
  if [ ! -d "$APP_BUNDLE" ] || [ ! -f "${APP_BUNDLE}/hugo_app.exe" ]; then
    printf 'pkg-windows build: Flutter Windows bundle not found or missing hugo_app.exe at %s\n' "$APP_BUNDLE" >&2
    exit 1
  fi
  cp -R "${APP_BUNDLE}/." "${STAGE_DIR}/"

  if [ -z "$HUGOD_BIN" ]; then
    GOOS=windows GOARCH="$ARCH" make --no-print-directory build BIN=hugod
    HUGOD_BIN="${REPO_ROOT}/dist/windows_${ARCH}/hugod.exe"
  fi
  if [ ! -f "$HUGOD_BIN" ]; then
    printf 'pkg-windows build: stamped hugod.exe sidecar not found at %s\n' "$HUGOD_BIN" >&2
    exit 1
  fi
  cp "$HUGOD_BIN" "${STAGE_DIR}/hugod.exe"
fi

# Bundle named-pipe ACL script and stamped version stamp file alongside binaries.
cp "${SCRIPT_DIR}/named-pipe-acl.ps1" "${STAGE_DIR}/named-pipe-acl.ps1"
printf '%s\n' "$VERSION" > "${STAGE_DIR}/ui-version.txt"

# 2. Authenticode-sign every staged .exe and .dll (including hugo_app.exe and hugod.exe).
while IFS= read -r bin_file; do
  [ -n "$bin_file" ] || continue
  sign_binary "$bin_file"
done < <(find "$STAGE_DIR" -type f \( -name '*.exe' -o -name '*.dll' \) | LC_ALL=C sort)

# Verify staged bundle signatures before packaging (AC-2 gate).
verify_signatures "$STAGE_DIR"

# 3. Render MSIX AppxManifest.xml and package MSIX artifact.
cp -R "${STAGE_DIR}/." "${MSIX_ROOT}/"
cat > "${MSIX_ROOT}/AppxManifest.xml" <<EOF
<?xml version="1.0" encoding="utf-8"?>
<Package
  xmlns="http://schemas.microsoft.com/appx/manifest/foundation/windows10"
  xmlns:uap="http://schemas.microsoft.com/appx/manifest/uap/windows10"
  xmlns:rescap="http://schemas.microsoft.com/appx/manifest/foundation/windows10/restrictedcapabilities"
  IgnorableNamespaces="uap rescap">
  <Identity
    Name="ai.hugo.desktop"
    Publisher="${PUBLISHER}"
    Version="${MSIX_VERSION}"
    ProcessorArchitecture="${MSIX_ARCH}" />
  <Properties>
    <DisplayName>HUGO</DisplayName>
    <PublisherDisplayName>HUGO AI</PublisherDisplayName>
    <Description>HUGO Desktop Client (${VERSION}) with hugod sidecar (${PIPE_NAME}; ${PIPE_SDDL})</Description>
  </Properties>
  <Dependencies>
    <TargetDeviceFamily Name="Windows.Desktop" MinVersion="10.0.19041.0" MaxVersionTested="10.0.26100.0" />
  </Dependencies>
  <Resources>
    <Resource Language="en-us" />
  </Resources>
  <Applications>
    <Application Id="HugoDesktop" Executable="hugo_app.exe" EntryPoint="Windows.FullTrustApplication">
      <uap:VisualElements
        DisplayName="HUGO"
        Description="HUGO Desktop (${VERSION})"
        BackgroundColor="transparent"
        Square150x150Logo="Assets\Square150x150Logo.png"
        Square44x44Logo="Assets\Square44x44Logo.png" />
    </Application>
  </Applications>
  <Capabilities>
    <rescap:Capability Name="runFullTrust" />
  </Capabilities>
</Package>
EOF

MSIX_NAME="hugo-${VERSION}-windows-${ARCH}.msix"
MSIX_PATH="${OUT_DIR}/${MSIX_NAME}"

if [ -n "$MAKEMSIX_BIN" ]; then
  "$MAKEMSIX_BIN" pack /o /d "$MSIX_ROOT" /p "$MSIX_PATH" >/dev/null
elif [ "$DRY_RUN" -eq 0 ] && command -v makeappx.exe >/dev/null 2>&1; then
  makeappx.exe pack /o /d "$MSIX_ROOT" /p "$MSIX_PATH" >/dev/null
elif [ "$DRY_RUN" -eq 1 ]; then
  python3 - "$MSIX_ROOT" "$MSIX_PATH" <<'PYEOF'
import os, sys, zipfile
src_dir, out_zip = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(out_zip, "w", compression=zipfile.ZIP_DEFLATED) as zf:
    for root, dirs, files in os.walk(src_dir):
        dirs.sort()
        for name in sorted(files):
            full = os.path.join(root, name)
            arc = os.path.relpath(full, src_dir).replace(os.sep, "/")
            zf.write(full, arc)
PYEOF
else
  printf 'pkg-windows build: makeappx.exe not found on PATH (pass --makemsix or use --dry-run)\n' >&2
  exit 1
fi
sign_binary "$MSIX_PATH"

# 4. Render Inno Setup script and build EXE installer.
EXE_NAME="hugo-${VERSION}-windows-${ARCH}-setup.exe"
EXE_PATH="${OUT_DIR}/${EXE_NAME}"
ISS_PATH="${OUT_DIR}/hugo-setup.iss"

cat > "$ISS_PATH" <<EOF
; HUGO Windows EXE Installer definition (PKG-WINDOWS)
; Stamped strictly from VERSION / scripts/buildinfo.sh (never hand-edited).
[Setup]
AppId={{8F9F4A5B-62C1-4D8C-9F3C-19E7A8D1C6B2}
AppName=HUGO
AppVersion=${VERSION}
AppPublisher=HUGO AI
VersionInfoVersion=${MSIX_VERSION}
DefaultDirName={autopf}\\HUGO
DefaultGroupName=HUGO
OutputDir=${OUT_DIR}
OutputBaseFilename=hugo-${VERSION}-windows-${ARCH}-setup
Compression=lzma2
SolidCompression=yes
ArchitecturesAllowed=x64compatible
ArchitecturesInstallIn64BitMode=x64compatible
PrivilegesRequired=lowest

[Files]
Source: "${STAGE_DIR}\\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Registry]
Root: HKCU; Subkey: "Software\\HUGO AI\\HUGO\\WinSparkle"; ValueType: string; ValueName: "AppcastURL"; ValueData: "${FEED_BASE_URL}/appcast-windows-${ARCH}.xml"; Flags: uninsdeletekey

[Run]
Filename: "powershell.exe"; Parameters: "-NoProfile -ExecutionPolicy Bypass -File ""{app}\\named-pipe-acl.ps1"" -PipeName ""${PIPE_NAME}"" -ExpectedSddl ""${PIPE_SDDL}"""; Flags: runhidden waituntilterminated
Filename: "{app}\\hugo_app.exe"; Description: "Launch HUGO"; Flags: nowait postinstall skipifsilent
EOF

if [ -n "$ISCC_BIN" ]; then
  "$ISCC_BIN" "$ISS_PATH" >/dev/null
elif [ "$DRY_RUN" -eq 0 ] && command -v ISCC.exe >/dev/null 2>&1; then
  ISCC.exe "$ISS_PATH" >/dev/null
elif [ "$DRY_RUN" -eq 1 ]; then
  printf 'HUGO-WINDOWS-INSTALLER-DRY-RUN version=%s arch=%s msixVersion=%s pipe=%s\n' \
    "$VERSION" "$ARCH" "$MSIX_VERSION" "$PIPE_NAME" > "$EXE_PATH"
else
  printf 'pkg-windows build: ISCC.exe (Inno Setup) not found on PATH (pass --iscc or use --dry-run)\n' >&2
  exit 1
fi
sign_binary "$EXE_PATH"

# Copy staged bundle metadata into output dir for downstream verification.
mkdir -p "${OUT_DIR}/bundle"
cp -R "${STAGE_DIR}/." "${OUT_DIR}/bundle/"
cp "${MSIX_ROOT}/AppxManifest.xml" "${OUT_DIR}/AppxManifest.xml"

# 5. Run final Authenticode signature verification gate across all output binaries & bundle.
verify_signatures "$OUT_DIR"

# 6. Generate WinSparkle Appcast XML feed.
APPCAST_NAME="appcast-windows-${ARCH}.xml"
APPCAST_PATH="${OUT_DIR}/${APPCAST_NAME}"
MSIX_SHA256="$(sha256_file "$MSIX_PATH")"
EXE_SHA256="$(sha256_file "$EXE_PATH")"
EXE_BYTES="$(wc -c < "$EXE_PATH" | tr -d '[:space:]')"
MSIX_BYTES="$(wc -c < "$MSIX_PATH" | tr -d '[:space:]')"

python3 - "$APPCAST_PATH" "$VERSION" "$BUILD_DATE" "$FEED_BASE_URL" "$EXE_NAME" "$EXE_BYTES" "$EXE_SHA256" "$MSIX_NAME" "$MSIX_BYTES" "$MSIX_SHA256" <<'PYEOF'
import datetime, email.utils, sys, xml.etree.ElementTree as ET

(
    out_path,
    version,
    build_date,
    base_url,
    exe_name,
    exe_bytes,
    exe_sha256,
    msix_name,
    msix_bytes,
    msix_sha256,
) = sys.argv[1:11]

try:
    dt = datetime.datetime.strptime(build_date, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
except ValueError:
    dt = datetime.datetime.now(datetime.timezone.utc)
pub_date = email.utils.format_datetime(dt)

base = base_url.rstrip("/")
sparkle_ns = "http://www.andymatuschak.org/xml-namespaces/sparkle"
ET.register_namespace("sparkle", sparkle_ns)

rss = ET.Element("rss", {"version": "2.0"})
channel = ET.SubElement(rss, "channel")
ET.SubElement(channel, "title").text = "HUGO Desktop for Windows"
ET.SubElement(channel, "link").text = f"{base}/"
ET.SubElement(channel, "description").text = "HUGO Desktop signed Windows updates (WinSparkle)."
ET.SubElement(channel, "language").text = "en"

item = ET.SubElement(channel, "item")
ET.SubElement(item, "title").text = f"HUGO {version}"
ET.SubElement(item, "pubDate").text = pub_date
ET.SubElement(item, f"{{{sparkle_ns}}}version").text = version
ET.SubElement(item, f"{{{sparkle_ns}}}shortVersionString").text = version
ET.SubElement(item, f"{{{sparkle_ns}}}releaseNotesLink").text = f"{base}/notes/{version}.html"
ET.SubElement(
    item,
    "enclosure",
    {
        "url": f"{base}/{exe_name}",
        "length": exe_bytes,
        "type": "application/octet-stream",
        f"{{{sparkle_ns}}}os": "windows",
        f"{{{sparkle_ns}}}installerArguments": "/VERYSILENT /NORESTART",
        f"{{{sparkle_ns}}}sha256": exe_sha256,
    },
)
ET.SubElement(
    item,
    f"{{{sparkle_ns}}}msixPackage",
    {
        "url": f"{base}/{msix_name}",
        "length": msix_bytes,
        "sha256": msix_sha256,
    },
)

tree = ET.ElementTree(rss)
ET.indent(tree, space="  ")
tree.write(out_path, encoding="utf-8", xml_declaration=True)
PYEOF

# 7. Write deterministic package manifest.
MANIFEST_PATH="${OUT_DIR}/windows-package-${VERSION}.json"
APPCAST_SHA256="$(sha256_file "$APPCAST_PATH")"
HUGOD_SHA256="$(sha256_file "${OUT_DIR}/bundle/hugod.exe")"
APP_SHA256="$(sha256_file "${OUT_DIR}/bundle/hugo_app.exe")"

python3 - "$MANIFEST_PATH" "$VERSION" "$BASE_VERSION" "$BUILD_NUMBER" "$COMMIT_HASH" "$SHORT_HASH" "$BUILD_DATE" \
  "$ARCH" "$MSIX_VERSION" "$MSIX_NAME" "$MSIX_SHA256" "$EXE_NAME" "$EXE_SHA256" "$APPCAST_NAME" "$APPCAST_SHA256" \
  "$APP_SHA256" "$HUGOD_SHA256" "$PIPE_NAME" "$PIPE_SDDL" "$DRY_RUN" <<'PYEOF'
import json, sys

(
    manifest_path,
    version,
    base_version,
    build_number,
    commit_hash,
    short_hash,
    build_date,
    arch,
    msix_version,
    msix_name,
    msix_sha256,
    exe_name,
    exe_sha256,
    appcast_name,
    appcast_sha256,
    app_sha256,
    hugod_sha256,
    pipe_name,
    pipe_sddl,
    dry_run,
) = sys.argv[1:21]

doc = {
    "platform": "windows",
    "arch": arch,
    "version": version,
    "baseVersion": base_version,
    "build": int(build_number),
    "commit": commit_hash,
    "shortHash": short_hash,
    "buildDate": build_date,
    "msixVersion": msix_version,
    "dryRun": dry_run == "1",
    "signed": True,
    "artifacts": {
        "msix": {"file": msix_name, "sha256": msix_sha256, "signed": True},
        "exe": {"file": exe_name, "sha256": exe_sha256, "signed": True},
        "appcast": {"file": appcast_name, "sha256": appcast_sha256},
    },
    "bundle": {
        "app": {"file": "hugo_app.exe", "sha256": app_sha256, "signed": True},
        "sidecar": {
            "file": "hugod.exe",
            "sha256": hugod_sha256,
            "signed": True,
            "pipeName": pipe_name,
            "pipeSDDL": pipe_sddl,
        },
    },
}

with open(manifest_path, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2, sort_keys=True)
    fh.write("\n")
PYEOF

emit_log "info" "Windows desktop package built and signed" "built"
printf 'pkg-windows build OK: version=%s arch=%s out=%s\n' "$VERSION" "$ARCH" "$OUT_DIR"
