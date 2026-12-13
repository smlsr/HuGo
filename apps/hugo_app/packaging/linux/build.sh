#!/usr/bin/env bash
# Builds signed Linux desktop packages for HuGo:
#   - Debian package (.deb) with bundled hugod sidecar and systemd user unit
#   - AppImage with bundled hugod sidecar and systemd user unit
#   - GPG-signed apt repository metadata (Packages, Packages.gz, Release, Release.gpg, InRelease)
#
# Usage:
#   apps/hugo_app/packaging/linux/build.sh [options]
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

OUT_DIR_RAW="dist/linux"
ARCH="amd64"
BUNDLE_DIR_RAW=""
HUGOD_BIN_RAW=""
GPG_KEY="${HUGO_APT_GPG_KEY_ID:-${GPG_KEY_ID:-}}"
GPG_HOME_RAW="${GNUPGHOME:-}"
APPIMAGE_RUNTIME_FILE_RAW="${APPIMAGE_RUNTIME_FILE:-}"
ALLOW_UNSIGNED=0
ALLOW_PORTABLE_APPIMAGE="${HUGO_ALLOW_PORTABLE_APPIMAGE:-0}"
SUITE="stable"
COMPONENT="main"
DRY_RUN=0

usage() {
  cat <<'EOF'
Usage: apps/hugo_app/packaging/linux/build.sh [options]

Options:
  --out-dir DIR              Output directory (default: dist/linux)
  --arch ARCH                Target architecture: amd64 or arm64 (default: amd64)
  --bundle-dir DIR           Pre-built Flutter Linux release bundle directory
  --hugod-bin PATH           Pre-built stamped hugod Linux binary
  --gpg-key ID               GPG key ID/fingerprint for signing apt metadata
  --gpg-home DIR             Isolated GNUPGHOME directory
  --runtime-file PATH        Pinned AppImage type2-runtime binary passed to appimagetool --runtime-file
  --suite NAME               Apt distribution suite/codename (default: stable)
  --component NAME           Apt component name (default: main)
  --allow-unsigned           Permit unsigned output (recorded as signed=false)
  --allow-portable-appimage  Allow self-extracting AppImage fallback when appimagetool is absent
  --dry-run                  Validate inputs and print planned outputs without building
  -h, --help                 Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --out-dir)
      OUT_DIR_RAW="${2:?--out-dir requires a directory}"
      shift 2
      ;;
    --arch)
      ARCH="${2:?--arch requires amd64 or arm64}"
      shift 2
      ;;
    --bundle-dir)
      BUNDLE_DIR_RAW="${2:?--bundle-dir requires a directory}"
      shift 2
      ;;
    --hugod-bin)
      HUGOD_BIN_RAW="${2:?--hugod-bin requires a file path}"
      shift 2
      ;;
    --gpg-key)
      GPG_KEY="${2:?--gpg-key requires a key id}"
      shift 2
      ;;
    --gpg-home)
      GPG_HOME_RAW="${2:?--gpg-home requires a directory}"
      shift 2
      ;;
    --runtime-file)
      APPIMAGE_RUNTIME_FILE_RAW="${2:?--runtime-file requires a file path}"
      shift 2
      ;;
    --suite)
      SUITE="${2:?--suite requires a suite name}"
      shift 2
      ;;
    --component)
      COMPONENT="${2:?--component requires a component name}"
      shift 2
      ;;
    --allow-unsigned)
      ALLOW_UNSIGNED=1
      shift
      ;;
    --allow-portable-appimage)
      ALLOW_PORTABLE_APPIMAGE=1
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
      printf 'pkg-linux build: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$ARCH" in
  amd64|x86_64)
    DEB_ARCH="amd64"
    GO_ARCH="amd64"
    FLUTTER_ARCH="x64"
    APPIMAGE_ARCH="x86_64"
    ;;
  arm64|aarch64)
    DEB_ARCH="arm64"
    GO_ARCH="arm64"
    FLUTTER_ARCH="arm64"
    APPIMAGE_ARCH="aarch64"
    ;;
  *)
    printf 'pkg-linux build: unsupported --arch %q (expected amd64 or arm64)\n' "$ARCH" >&2
    exit 2
    ;;
esac

# Normalize caller-supplied paths before changing working directory.
OUT_DIR="$(normalize_path "$OUT_DIR_RAW")"
BUNDLE_DIR="$(normalize_path "$BUNDLE_DIR_RAW")"
HUGOD_BIN="$(normalize_path "$HUGOD_BIN_RAW")"
GPG_HOME="$(normalize_path "$GPG_HOME_RAW")"
APPIMAGE_RUNTIME_FILE="$(normalize_path "$APPIMAGE_RUNTIME_FILE_RAW")"

scrub_git_local_env
cd "$REPO_ROOT"

# Compute 5-part version strictly from root VERSION + scripts/buildinfo.sh.
BUILDINFO_SCRIPT="${REPO_ROOT}/scripts/buildinfo.sh"
if [ ! -f "$BUILDINFO_SCRIPT" ]; then
  printf 'pkg-linux build: missing %s\n' "$BUILDINFO_SCRIPT" >&2
  exit 1
fi

PRESET_VERSION="${VERSION:-}"
BUILDINFO_ENV="$(bash "$BUILDINFO_SCRIPT" --env)"
BUILDINFO_JSON_RAW="$(bash "$BUILDINFO_SCRIPT" --json)"

STAMP_VERSION=""
STAMP_BASE_VERSION=""
STAMP_BUILD_NUMBER=""
STAMP_COMMIT_HASH=""
STAMP_BUILD_DATE=""
while IFS='=' read -r k v; do
  case "$k" in
    VERSION)      STAMP_VERSION="$v" ;;
    BASE_VERSION) STAMP_BASE_VERSION="$v" ;;
    BUILD_NUMBER) STAMP_BUILD_NUMBER="$v" ;;
    COMMIT_HASH)  STAMP_COMMIT_HASH="$v" ;;
    BUILD_DATE)   STAMP_BUILD_DATE="$v" ;;
  esac
done <<< "$BUILDINFO_ENV"

if [ -n "$PRESET_VERSION" ] && [ "$PRESET_VERSION" != "$STAMP_VERSION" ]; then
  printf 'pkg-linux build: preset VERSION (%s) disagrees with scripts/buildinfo.sh (%s)\n' \
    "$PRESET_VERSION" "$STAMP_VERSION" >&2
  exit 1
fi

if [[ ! "$STAMP_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
  printf 'pkg-linux build: invalid 5-part version %q\n' "$STAMP_VERSION" >&2
  exit 1
fi

if [ "$STAMP_COMMIT_HASH" = "unknown" ] || [ -z "$STAMP_COMMIT_HASH" ]; then
  STAMP_SHORT_HASH="dev"
else
  STAMP_SHORT_HASH="${STAMP_COMMIT_HASH:0:9}"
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
  python3 - "$ts" "$level" "$msg" "$STAMP_VERSION" "$STAMP_SHORT_HASH" "$trace_id" "$span_id" "$run_id" "$outcome" <<'PYEOF' >&2
import json, sys
ts, level, msg, ver, commit, trace_id, span_id, run_id, outcome = sys.argv[1:10]
print(json.dumps({
    "ts": ts,
    "level": level,
    "msg": msg,
    "event": "pkg.pkg_linux",
    "service": "hugo-pkg-linux-build",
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

# Validate required packaging assets exist.
UNIT_SRC="${SCRIPT_DIR}/hugod.service"
DESKTOP_SRC="${SCRIPT_DIR}/hugo.desktop"
WRAPPER_SRC="${SCRIPT_DIR}/hugo-desktop-wrapper.sh"
ICON_PNG_SRC="${REPO_ROOT}/assets/brand/icons/icon-512.png"
ICON_SVG_SRC="${REPO_ROOT}/assets/brand/hugo-icon.svg"

for req_file in "$UNIT_SRC" "$DESKTOP_SRC" "$WRAPPER_SRC" "$ICON_PNG_SRC" "$ICON_SVG_SRC"; do
  if [ ! -f "$req_file" ]; then
    printf 'pkg-linux build: required packaging asset missing: %s\n' "$req_file" >&2
    exit 1
  fi
done

DEB_FILENAME="hugo_${STAMP_VERSION}_${DEB_ARCH}.deb"
APPIMAGE_FILENAME="HuGo-${STAMP_VERSION}-${APPIMAGE_ARCH}.AppImage"
DEB_OUT="${OUT_DIR}/${DEB_FILENAME}"
APPIMAGE_OUT="${OUT_DIR}/${APPIMAGE_FILENAME}"
APT_DIR="${OUT_DIR}/apt"

if [ "$DRY_RUN" -eq 1 ]; then
  printf '[pkg-linux:build:dry-run] version=%s arch=%s\n' "$STAMP_VERSION" "$DEB_ARCH"
  printf '[pkg-linux:build:dry-run] deb=%s\n' "$DEB_OUT"
  printf '[pkg-linux:build:dry-run] appimage=%s\n' "$APPIMAGE_OUT"
  printf '[pkg-linux:build:dry-run] apt_repo=%s (suite=%s component=%s)\n' "$APT_DIR" "$SUITE" "$COMPONENT"
  printf '[pkg-linux:build:dry-run] systemd_unit=/usr/lib/systemd/user/hugod.service\n'
  if [ -n "$GPG_KEY" ]; then
    printf '[pkg-linux:build:dry-run] signing=gpg\n'
  elif [ "$ALLOW_UNSIGNED" -eq 1 ]; then
    printf '[pkg-linux:build:dry-run] signing=unsigned (--allow-unsigned)\n'
  else
    printf '[pkg-linux:build:dry-run] signing=required (pass --gpg-key / HUGO_APT_GPG_KEY_ID for real build)\n'
  fi
  emit_log "info" "dry_run_ok" "Linux packaging dry-run validated"
  exit 0
fi

# Enforce signing unless explicitly allowed unsigned.
SIGNED=0
if [ -n "$GPG_KEY" ]; then
  if ! command -v gpg >/dev/null 2>&1; then
    printf 'pkg-linux build: gpg is required to sign apt repository metadata\n' >&2
    exit 1
  fi
  SIGNED=1
elif [ "$ALLOW_UNSIGNED" -ne 1 ]; then
  printf 'pkg-linux build: refusing to build unsigned Linux package/apt metadata without --gpg-key / HUGO_APT_GPG_KEY_ID (pass --allow-unsigned only for local development)\n' >&2
  exit 1
fi

if ! command -v dpkg-deb >/dev/null 2>&1; then
  printf 'pkg-linux build: dpkg-deb is required to assemble .deb packages\n' >&2
  exit 1
fi

# Resolve or build Flutter Linux desktop bundle.
if [ -z "$BUNDLE_DIR" ]; then
  BUNDLE_DIR="${REPO_ROOT}/apps/hugo_app/build/linux/${FLUTTER_ARCH}/release/bundle"
  if [ ! -d "$BUNDLE_DIR" ]; then
    printf '[pkg-linux:build] building stamped Flutter Linux bundle...\n'
    VERSION="$STAMP_VERSION" \
    BASE_VERSION="$STAMP_BASE_VERSION" \
    BUILD_NUMBER="$STAMP_BUILD_NUMBER" \
    COMMIT_HASH="$STAMP_COMMIT_HASH" \
    BUILD_DATE="$STAMP_BUILD_DATE" \
    make --no-print-directory app-build PLATFORM=linux
  fi
fi

if [ ! -f "${BUNDLE_DIR}/hugo_app" ]; then
  printf 'pkg-linux build: Flutter bundle missing hugo_app executable at %s/hugo_app\n' "$BUNDLE_DIR" >&2
  exit 1
fi

# Resolve or build stamped hugod sidecar binary.
if [ -z "$HUGOD_BIN" ]; then
  HUGOD_BIN="${REPO_ROOT}/dist/linux_${GO_ARCH}/hugod"
  if [ ! -x "$HUGOD_BIN" ]; then
    printf '[pkg-linux:build] building stamped hugod sidecar (linux/%s)...\n' "$GO_ARCH"
    VERSION="$STAMP_VERSION" \
    BASE_VERSION="$STAMP_BASE_VERSION" \
    BUILD_NUMBER="$STAMP_BUILD_NUMBER" \
    COMMIT_HASH="$STAMP_COMMIT_HASH" \
    BUILD_DATE="$STAMP_BUILD_DATE" \
    make --no-print-directory build BIN=hugod GOOS=linux GOARCH="$GO_ARCH"
  fi
fi

if [ ! -x "$HUGOD_BIN" ]; then
  printf 'pkg-linux build: hugod sidecar binary not found or not executable: %s\n' "$HUGOD_BIN" >&2
  exit 1
fi

STAGE_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$STAGE_DIR"
}
trap cleanup EXIT INT TERM

mkdir -p "$OUT_DIR"

# ---------------------------------------------------------------------------
# 1. Assemble .deb package (with hugod sidecar + systemd user unit)
# ---------------------------------------------------------------------------
DEB_ROOT="${STAGE_DIR}/deb"
mkdir -p \
  "${DEB_ROOT}/DEBIAN" \
  "${DEB_ROOT}/usr/bin" \
  "${DEB_ROOT}/usr/lib/hugo" \
  "${DEB_ROOT}/usr/lib/systemd/user" \
  "${DEB_ROOT}/usr/share/applications" \
  "${DEB_ROOT}/usr/share/icons/hicolor/512x512/apps" \
  "${DEB_ROOT}/usr/share/icons/hicolor/scalable/apps"

cp -a "${BUNDLE_DIR}/." "${DEB_ROOT}/usr/lib/hugo/"
chmod 0755 "${DEB_ROOT}/usr/lib/hugo/hugo_app"
install -m 0755 "$HUGOD_BIN" "${DEB_ROOT}/usr/lib/hugo/hugod"
printf '%s\n' "$STAMP_VERSION" > "${DEB_ROOT}/usr/lib/hugo/VERSION"
printf '%s\n' "$BUILDINFO_JSON_RAW" > "${DEB_ROOT}/usr/lib/hugo/BUILDINFO.json"

install -m 0755 "$WRAPPER_SRC" "${DEB_ROOT}/usr/bin/hugo-desktop"
install -m 0644 "$UNIT_SRC" "${DEB_ROOT}/usr/lib/systemd/user/hugod.service"
install -m 0644 "$DESKTOP_SRC" "${DEB_ROOT}/usr/share/applications/hugo.desktop"
install -m 0644 "$ICON_PNG_SRC" "${DEB_ROOT}/usr/share/icons/hicolor/512x512/apps/hugo.png"
install -m 0644 "$ICON_SVG_SRC" "${DEB_ROOT}/usr/share/icons/hicolor/scalable/apps/hugo.svg"

INSTALLED_SIZE_KB="$(du -sk "${DEB_ROOT}/usr" | awk '{print $1}')"

cat > "${DEB_ROOT}/DEBIAN/control" <<EOF
Package: hugo
Version: ${STAMP_VERSION}
Section: utils
Priority: optional
Architecture: ${DEB_ARCH}
Installed-Size: ${INSTALLED_SIZE_KB}
Maintainer: HuGo Release Engineering <release@hugo.ai>
Depends: libgtk-3-0, liblzma5
Recommends: xdg-desktop-portal
Homepage: https://hugo.ai
Description: HuGo desktop client with bundled hugod sidecar
 HuGo Linux desktop client packaged with the build-stamped hugod local bot
 daemon sidecar and systemd user unit.
EOF

cat > "${DEB_ROOT}/DEBIAN/postinst" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
exit 0
EOF
chmod 0755 "${DEB_ROOT}/DEBIAN/postinst"

cat > "${DEB_ROOT}/DEBIAN/prerm" <<'EOF'
#!/bin/sh
set -e
exit 0
EOF
chmod 0755 "${DEB_ROOT}/DEBIAN/prerm"

if dpkg-deb --help 2>&1 | grep -Fq -- "--root-owner-group"; then
  dpkg-deb --root-owner-group --build "$DEB_ROOT" "$DEB_OUT" >/dev/null
else
  dpkg-deb --build "$DEB_ROOT" "$DEB_OUT" >/dev/null
fi
printf '[pkg-linux:build] built %s\n' "$DEB_OUT"

# ---------------------------------------------------------------------------
# 2. Assemble AppImage (with hugod sidecar + systemd user unit)
# ---------------------------------------------------------------------------
APPDIR="${STAGE_DIR}/HuGo.AppDir"
mkdir -p \
  "${APPDIR}/usr/bin" \
  "${APPDIR}/usr/lib/hugo" \
  "${APPDIR}/usr/lib/systemd/user" \
  "${APPDIR}/usr/share/applications" \
  "${APPDIR}/usr/share/icons/hicolor/512x512/apps" \
  "${APPDIR}/usr/share/icons/hicolor/scalable/apps"

cp -a "${BUNDLE_DIR}/." "${APPDIR}/usr/lib/hugo/"
chmod 0755 "${APPDIR}/usr/lib/hugo/hugo_app"
install -m 0755 "$HUGOD_BIN" "${APPDIR}/usr/lib/hugo/hugod"
printf '%s\n' "$STAMP_VERSION" > "${APPDIR}/usr/lib/hugo/VERSION"
printf '%s\n' "$BUILDINFO_JSON_RAW" > "${APPDIR}/usr/lib/hugo/BUILDINFO.json"

install -m 0755 "$WRAPPER_SRC" "${APPDIR}/usr/bin/hugo-desktop"
install -m 0644 "$UNIT_SRC" "${APPDIR}/usr/lib/systemd/user/hugod.service"
install -m 0644 "$ICON_PNG_SRC" "${APPDIR}/hugo.png"
ln -sf "hugo.png" "${APPDIR}/.DirIcon"
install -m 0644 "$ICON_PNG_SRC" "${APPDIR}/usr/share/icons/hicolor/512x512/apps/hugo.png"
install -m 0644 "$ICON_SVG_SRC" "${APPDIR}/usr/share/icons/hicolor/scalable/apps/hugo.svg"

sed 's|^Exec=.*|Exec=hugo-desktop %U|' "$DESKTOP_SRC" > "${APPDIR}/hugo.desktop"
chmod 0644 "${APPDIR}/hugo.desktop"
cp "${APPDIR}/hugo.desktop" "${APPDIR}/usr/share/applications/hugo.desktop"

cat > "${APPDIR}/AppRun" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export APPDIR="$HERE"
export HUGO_INSTALL_ROOT="${HERE}/usr/lib/hugo"
export LD_LIBRARY_PATH="${HERE}/usr/lib/hugo/lib${LD_LIBRARY_PATH:+:${LD_LIBRARY_PATH}}"
exec "${HERE}/usr/bin/hugo-desktop" "$@"
EOF
chmod 0755 "${APPDIR}/AppRun"

APPIMAGETOOL_BIN="${APPIMAGETOOL:-}"
if [ -z "$APPIMAGETOOL_BIN" ] && command -v appimagetool >/dev/null 2>&1; then
  APPIMAGETOOL_BIN="$(command -v appimagetool)"
fi

if [ -n "$APPIMAGETOOL_BIN" ] && [ -x "$APPIMAGETOOL_BIN" ]; then
  appimagetool_args=(--no-appstream)
  if [ -n "$APPIMAGE_RUNTIME_FILE" ]; then
    if [ ! -f "$APPIMAGE_RUNTIME_FILE" ]; then
      printf 'pkg-linux build: APPIMAGE_RUNTIME_FILE not found: %s\n' "$APPIMAGE_RUNTIME_FILE" >&2
      exit 1
    fi
    appimagetool_args+=(--runtime-file "$APPIMAGE_RUNTIME_FILE")
  elif [ "${CI:-}" = "true" ] || [ "${GITHUB_ACTIONS:-}" = "true" ]; then
    printf 'pkg-linux build: refusing to invoke appimagetool in CI without pinned APPIMAGE_RUNTIME_FILE (--runtime-file)\n' >&2
    exit 1
  fi
  APPIMAGE_EXTRACT_AND_RUN=1 ARCH="$APPIMAGE_ARCH" \
    "$APPIMAGETOOL_BIN" "${appimagetool_args[@]}" "$APPDIR" "$APPIMAGE_OUT" >/dev/null
  chmod 0755 "$APPIMAGE_OUT"
  printf '[pkg-linux:build] built %s (appimagetool)\n' "$APPIMAGE_OUT"
elif [ "$ALLOW_PORTABLE_APPIMAGE" = "1" ]; then
  # Self-extracting portable AppImage fallback for hermetic test environments
  # lacking FUSE/appimagetool; preserves --appimage-extract and AppRun semantics.
  TAR_PAYLOAD="${STAGE_DIR}/appdir.tar.gz"
  tar -czf "$TAR_PAYLOAD" -C "$APPDIR" .
  cat > "$APPIMAGE_OUT" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
SELF="$0"
MARKER_LINE="$(awk '/^__HUGO_APPIMAGE_ARCHIVE__$/ { print NR + 1; exit }' "$SELF")"
if [ -z "$MARKER_LINE" ]; then
  echo "corrupt portable AppImage archive" >&2
  exit 1
fi
if [ "${1:-}" = "--appimage-extract" ]; then
  dest="${PWD}/squashfs-root"
  rm -rf "$dest"
  mkdir -p "$dest"
  tail -n +"$MARKER_LINE" "$SELF" | tar -xzf - -C "$dest"
  printf '%s\n' "$dest"
  exit 0
fi
tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT INT TERM
tail -n +"$MARKER_LINE" "$SELF" | tar -xzf - -C "$tmp_dir"
exec "${tmp_dir}/AppRun" "$@"
__HUGO_APPIMAGE_ARCHIVE__
EOF
  cat "$TAR_PAYLOAD" >> "$APPIMAGE_OUT"
  chmod 0755 "$APPIMAGE_OUT"
  printf '[pkg-linux:build] built %s (portable self-extracting AppImage)\n' "$APPIMAGE_OUT"
else
  printf 'pkg-linux build: appimagetool not found on PATH (set APPIMAGETOOL or install appimagetool; pass --allow-portable-appimage only for offline tests)\n' >&2
  exit 1
fi

# ---------------------------------------------------------------------------
# 3. Generate apt repository metadata and sign with GPG
# ---------------------------------------------------------------------------
rm -rf "$APT_DIR"
POOL_REL="pool/${COMPONENT}/h/hugo/${DEB_FILENAME}"
BIN_REL="dists/${SUITE}/${COMPONENT}/binary-${DEB_ARCH}"
mkdir -p "${APT_DIR}/pool/${COMPONENT}/h/hugo" "${APT_DIR}/${BIN_REL}"

cp "$DEB_OUT" "${APT_DIR}/${POOL_REL}"

PACKAGES_FILE="${APT_DIR}/${BIN_REL}/Packages"
PACKAGES_GZ="${APT_DIR}/${BIN_REL}/Packages.gz"
RELEASE_FILE="${APT_DIR}/dists/${SUITE}/Release"

python3 - "$DEB_OUT" "$POOL_REL" "$PACKAGES_FILE" "$PACKAGES_GZ" "$RELEASE_FILE" "$SUITE" "$COMPONENT" "$DEB_ARCH" "$STAMP_VERSION" <<'PYEOF'
import email.utils
import gzip
import hashlib
import os
import subprocess
import sys

deb_path, pool_rel, pkg_path, pkg_gz_path, rel_path, suite, comp, arch, version = sys.argv[1:10]

control = subprocess.check_output(["dpkg-deb", "-f", deb_path], text=True).strip()
deb_bytes = open(deb_path, "rb").read()
deb_size = len(deb_bytes)
deb_md5 = hashlib.md5(deb_bytes).hexdigest()
deb_sha1 = hashlib.sha1(deb_bytes).hexdigest()
deb_sha256 = hashlib.sha256(deb_bytes).hexdigest()

entry = (
    f"{control}\n"
    f"Filename: {pool_rel}\n"
    f"Size: {deb_size}\n"
    f"MD5sum: {deb_md5}\n"
    f"SHA1: {deb_sha1}\n"
    f"SHA256: {deb_sha256}\n\n"
)
with open(pkg_path, "w", encoding="utf-8") as fh:
    fh.write(entry)

with gzip.GzipFile(filename=pkg_gz_path, mode="wb", mtime=0) as gz:
    gz.write(entry.encode("utf-8"))

suite_dir = os.path.dirname(rel_path)
rel_entries = []
for fpath in (pkg_path, pkg_gz_path):
    data = open(fpath, "rb").read()
    rname = os.path.relpath(fpath, suite_dir).replace("\\", "/")
    rel_entries.append((
        rname,
        len(data),
        hashlib.md5(data).hexdigest(),
        hashlib.sha1(data).hexdigest(),
        hashlib.sha256(data).hexdigest(),
    ))

now_rfc2822 = email.utils.formatdate(usegmt=True)
lines = [
    "Origin: HuGo",
    "Label: HuGo",
    f"Suite: {suite}",
    f"Codename: {suite}",
    f"Version: {version}",
    f"Date: {now_rfc2822}",
    f"Architectures: {arch}",
    f"Components: {comp}",
    "Description: HuGo Linux Desktop APT Repository",
    "MD5Sum:",
]
for rname, size, md5, _, _ in rel_entries:
    lines.append(f" {md5} {size:16d} {rname}")
lines.append("SHA1:")
for rname, size, _, sha1, _ in rel_entries:
    lines.append(f" {sha1} {size:16d} {rname}")
lines.append("SHA256:")
for rname, size, _, _, sha256 in rel_entries:
    lines.append(f" {sha256} {size:16d} {rname}")

with open(rel_path, "w", encoding="utf-8") as fh:
    fh.write("\n".join(lines) + "\n")
PYEOF

run_gpg() {
  local gpg_args=(--batch --yes --no-tty)
  if [ -n "$GPG_HOME" ]; then
    gpg_args+=(--homedir "$GPG_HOME")
  fi
  if [ -n "${HUGO_APT_GPG_PASSPHRASE:-}" ]; then
    gpg_args+=(--pinentry-mode loopback --passphrase-fd 0)
    printf '%s' "$HUGO_APT_GPG_PASSPHRASE" | gpg "${gpg_args[@]}" "$@"
  else
    gpg "${gpg_args[@]}" "$@"
  fi
}

RELEASE_GPG=""
INRELEASE=""
KEYRING_GPG=""
KEYRING_ASC=""
SHA256SUMS_ASC=""

if [ "$SIGNED" -eq 1 ]; then
  RELEASE_GPG="${APT_DIR}/dists/${SUITE}/Release.gpg"
  INRELEASE="${APT_DIR}/dists/${SUITE}/InRelease"
  KEYRING_GPG="${APT_DIR}/hugo-archive-keyring.gpg"
  KEYRING_ASC="${APT_DIR}/hugo-archive-keyring.asc"

  run_gpg --local-user "$GPG_KEY" --digest-algo SHA256 --armor --detach-sign \
    --output "$RELEASE_GPG" "$RELEASE_FILE"
  run_gpg --local-user "$GPG_KEY" --digest-algo SHA256 --clearsign \
    --output "$INRELEASE" "$RELEASE_FILE"
  run_gpg --export "$GPG_KEY" > "$KEYRING_GPG"
  run_gpg --armor --export "$GPG_KEY" > "$KEYRING_ASC"
  printf '[pkg-linux:build] signed apt metadata with GPG key %s\n' "$GPG_KEY"
fi

# Copy standalone systemd user unit for reference/inspection alongside artifacts.
install -m 0644 "$UNIT_SRC" "${OUT_DIR}/hugod.service"

# Write SHA256SUMS and optional signature.
SHA256SUMS_FILE="${OUT_DIR}/SHA256SUMS"
(
  cd "$OUT_DIR"
  sha256sum "$DEB_FILENAME" "$APPIMAGE_FILENAME" "hugod.service" > "$SHA256SUMS_FILE"
)
if [ "$SIGNED" -eq 1 ]; then
  SHA256SUMS_ASC="${OUT_DIR}/SHA256SUMS.asc"
  run_gpg --local-user "$GPG_KEY" --digest-algo SHA256 --armor --detach-sign \
    --output "$SHA256SUMS_ASC" "$SHA256SUMS_FILE"
fi

# Write packaging manifest.json.
MANIFEST_FILE="${OUT_DIR}/manifest.json"
python3 - \
  "$MANIFEST_FILE" \
  "$STAMP_VERSION" \
  "$STAMP_BASE_VERSION" \
  "$STAMP_BUILD_NUMBER" \
  "$STAMP_COMMIT_HASH" \
  "$STAMP_SHORT_HASH" \
  "$STAMP_BUILD_DATE" \
  "$DEB_ARCH" \
  "$SIGNED" \
  "$GPG_KEY" \
  "$DEB_FILENAME" \
  "$APPIMAGE_FILENAME" \
  "apt/dists/${SUITE}/Release" \
  "$([ "$SIGNED" -eq 1 ] && printf 'apt/dists/%s/Release.gpg' "$SUITE" || printf '')" \
  "$([ "$SIGNED" -eq 1 ] && printf 'apt/dists/%s/InRelease' "$SUITE" || printf '')" <<'PYEOF'
import json, sys

(
    out_path, version, base_version, build_num, commit, short_hash, build_date,
    arch, signed_flag, gpg_key, deb_file, appimage_file, rel_file, rel_gpg, inrel_file,
) = sys.argv[1:16]

manifest = {
    "platform": "linux",
    "arch": arch,
    "version": version,
    "baseVersion": base_version,
    "build": build_num,
    "commit": commit,
    "shortHash": short_hash,
    "buildDate": build_date,
    "signed": signed_flag == "1",
    "gpgKeyId": gpg_key if signed_flag == "1" else "",
    "artifacts": {
        "deb": deb_file,
        "appimage": appimage_file,
        "systemdUnit": "hugod.service",
        "sha256sums": "SHA256SUMS",
        "aptRelease": rel_file,
        "aptReleaseGpg": rel_gpg,
        "aptInRelease": inrel_file,
    },
}
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(manifest, fh, indent=2, sort_keys=True)
    fh.write("\n")
PYEOF

emit_log "info" "built" "Built Linux desktop packages (.deb, AppImage, apt repo) for ${STAMP_VERSION}"
printf '[pkg-linux:build] complete: version=%s signed=%s out=%s\n' "$STAMP_VERSION" "$([ "$SIGNED" -eq 1 ] && echo true || echo false)" "$OUT_DIR"
