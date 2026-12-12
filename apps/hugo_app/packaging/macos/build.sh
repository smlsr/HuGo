#!/usr/bin/env bash
# Build, sign, notarize, staple, and generate the Sparkle appcast for HUGO macOS (PKG-MACOS).
# Produces a universal (arm64 + x86_64) .app bundle containing the universal hugod sidecar
# at Contents/Helpers/hugod, signed with Hardened Runtime + Developer ID, notarized & stapled,
# and published atomically to --out-dir ONLY after every gate (including notarization) passes.
#
# Usage:
#   apps/hugo_app/packaging/macos/build.sh [options]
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

OUT_DIR=""
APP_BUNDLE_INPUT=""
HUGOD_BIN_INPUT=""
APP_ENTITLEMENTS="${SCRIPT_DIR}/entitlements.plist"
HUGOD_ENTITLEMENTS="${SCRIPT_DIR}/hugod-entitlements.plist"
SPARKLE_FEED_URL="${SPARKLE_FEED_URL:-https://releases.hugo.ai/macos/appcast.xml}"
DOWNLOAD_BASE_URL="${DOWNLOAD_BASE_URL:-https://releases.hugo.ai/macos}"
MIN_MACOS_VERSION="${MIN_MACOS_VERSION:-12.0}"
DRY_RUN=0
SKIP_SIGN=0
SKIP_NOTARIZE=0
SKIP_SPARKLE_SIGN=0
ALLOW_DEV_VERSION=0

usage() {
  cat <<'EOF'
Usage: apps/hugo_app/packaging/macos/build.sh [options]

Options:
  --out-dir DIR              Directory to publish verified artifacts (default: dist/macos)
  --app-bundle PATH          Pre-built HUGO.app bundle to package instead of running flutter build
  --hugod-bin PATH           Pre-built universal hugod binary instead of compiling darwin/arm64+amd64
  --entitlements PATH        App hardened-runtime entitlements plist
  --hugod-entitlements PATH  Sidecar hardened-runtime entitlements plist
  --sparkle-feed-url URL     Sparkle SUFeedURL (default: https://releases.hugo.ai/macos/appcast.xml)
  --download-base-url URL    Base URL for Sparkle enclosure links (default: https://releases.hugo.ai/macos)
  --min-macos-version VER    sparkle:minimumSystemVersion (default: 12.0)
  --skip-sign                Skip Developer ID codesign (local dev only; requires --skip-notarize)
  --skip-notarize            Skip Apple Notary Service submission and stapling (local dev only)
  --skip-sparkle-sign        Skip Sparkle EdDSA signature generation
  --allow-dev-version        Allow .dev shortHash when building outside a git commit
  --dry-run                  Resolve version, validate inputs, and print planned steps without building
  -h, --help                 Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --out-dir)
      OUT_DIR="$(normalize_path "${2:?--out-dir requires a directory}")"
      shift 2
      ;;
    --app-bundle)
      APP_BUNDLE_INPUT="$(normalize_path "${2:?--app-bundle requires a path}")"
      shift 2
      ;;
    --hugod-bin)
      HUGOD_BIN_INPUT="$(normalize_path "${2:?--hugod-bin requires a path}")"
      shift 2
      ;;
    --entitlements)
      APP_ENTITLEMENTS="$(normalize_path "${2:?--entitlements requires a path}")"
      shift 2
      ;;
    --hugod-entitlements)
      HUGOD_ENTITLEMENTS="$(normalize_path "${2:?--hugod-entitlements requires a path}")"
      shift 2
      ;;
    --sparkle-feed-url)
      SPARKLE_FEED_URL="${2:?--sparkle-feed-url requires a URL}"
      shift 2
      ;;
    --download-base-url)
      DOWNLOAD_BASE_URL="${2:?--download-base-url requires a URL}"
      shift 2
      ;;
    --min-macos-version)
      MIN_MACOS_VERSION="${2:?--min-macos-version requires a version}"
      shift 2
      ;;
    --skip-sign)
      SKIP_SIGN=1
      shift
      ;;
    --skip-notarize)
      SKIP_NOTARIZE=1
      shift
      ;;
    --skip-sparkle-sign)
      SKIP_SPARKLE_SIGN=1
      shift
      ;;
    --allow-dev-version)
      ALLOW_DEV_VERSION=1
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
      printf 'build.sh: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ -n "${APPLE_NOTARY_KEY:-}" ]; then
  APPLE_NOTARY_KEY="$(normalize_path "$APPLE_NOTARY_KEY")"
fi
if [ -n "${SPARKLE_EDDSA_KEY_FILE:-}" ]; then
  SPARKLE_EDDSA_KEY_FILE="$(normalize_path "$SPARKLE_EDDSA_KEY_FILE")"
fi

if [ -z "$OUT_DIR" ]; then
  OUT_DIR="${REPO_ROOT}/dist/macos"
fi

cd "$REPO_ROOT"

if [ ! -x "${REPO_ROOT}/scripts/buildinfo.sh" ] && [ ! -f "${REPO_ROOT}/scripts/buildinfo.sh" ]; then
  printf 'build.sh: missing scripts/buildinfo.sh at %s\n' "${REPO_ROOT}/scripts/buildinfo.sh" >&2
  exit 1
fi

BUILDINFO_JSON="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --json)"
BUILDINFO_LDFLAGS="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --ldflags)"

eval "$(python3 - "$BUILDINFO_JSON" <<'PYEOF'
import json, shlex, sys
info = json.loads(sys.argv[1])
for k, env_name in (
    ("version", "HUGO_VERSION"),
    ("baseVersion", "HUGO_BASE_VERSION"),
    ("build", "HUGO_BUILD_NUMBER"),
    ("commit", "HUGO_COMMIT_HASH"),
    ("shortHash", "HUGO_SHORT_HASH"),
    ("buildDate", "HUGO_BUILD_DATE"),
):
    val = str(info.get(k, "")).strip()
    if not val:
        raise SystemExit(f"buildinfo.sh --json missing required field: {k}")
    print(f"{env_name}={shlex.quote(val)}")
PYEOF
)"

if [ "$ALLOW_DEV_VERSION" -eq 1 ] || [ "$DRY_RUN" -eq 1 ]; then
  if ! [[ "$HUGO_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
    printf 'build.sh: invalid 5-part version from scripts/buildinfo.sh: %s\n' "$HUGO_VERSION" >&2
    exit 1
  fi
else
  if ! [[ "$HUGO_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
    printf 'build.sh: release macOS package requires stamped 5-part version with 9-hex commit hash, got: %s\n' "$HUGO_VERSION" >&2
    exit 1
  fi
fi

if [ ! -f "$APP_ENTITLEMENTS" ]; then
  printf 'build.sh: app entitlements plist not found: %s\n' "$APP_ENTITLEMENTS" >&2
  exit 1
fi
if [ ! -f "$HUGOD_ENTITLEMENTS" ]; then
  printf 'build.sh: hugod entitlements plist not found: %s\n' "$HUGOD_ENTITLEMENTS" >&2
  exit 1
fi

python3 - "$APP_ENTITLEMENTS" "$HUGOD_ENTITLEMENTS" <<'PYEOF'
import plistlib, sys
for p in sys.argv[1:]:
    with open(p, "rb") as fh:
        data = plistlib.load(fh)
    if not isinstance(data, dict):
        raise SystemExit(f"entitlements plist must be a dict: {p}")
PYEOF

if [ "$SKIP_SIGN" -eq 1 ] && [ "$SKIP_NOTARIZE" -eq 0 ] && [ "$DRY_RUN" -eq 0 ]; then
  printf 'build.sh: --skip-sign cannot be combined with notarization; pass --skip-notarize for unsigned dev builds\n' >&2
  exit 2
fi

log_event() {
  local level="$1" outcome="$2" msg="$3"
  if [ "${HUGO_LOG_JSON:-0}" = "1" ]; then
    python3 - "$level" "$outcome" "$msg" "$HUGO_VERSION" "$HUGO_COMMIT_HASH" <<'PYEOF' >&2
import datetime, json, secrets, sys
level, outcome, msg, ver, commit = sys.argv[1:6]
rec = {
    "ts": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "level": level,
    "msg": msg,
    "event": "pkg.pkg_macos",
    "service": "hugo-pkg-macos",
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
  printf '[pkg-macos:build] %s (%s): %s\n' "$level" "$outcome" "$msg"
}

ARCHIVE_BASE="HUGO-${HUGO_VERSION}-macos-universal"
ARCHIVE_ZIP="${ARCHIVE_BASE}.zip"
ARCHIVE_DMG="${ARCHIVE_BASE}.dmg"

if [ "$DRY_RUN" -eq 1 ]; then
  log_event "info" "dry_run" "validated macOS packaging plan for version ${HUGO_VERSION}"
  printf 'version=%s\n' "$HUGO_VERSION"
  printf 'base_version=%s\n' "$HUGO_BASE_VERSION"
  printf 'build_number=%s\n' "$HUGO_BUILD_NUMBER"
  printf 'commit=%s\n' "$HUGO_COMMIT_HASH"
  printf 'artifact_dmg=%s\n' "$ARCHIVE_DMG"
  printf 'artifact_zip=%s\n' "$ARCHIVE_ZIP"
  printf 'sparkle_feed=%s\n' "$SPARKLE_FEED_URL"
  printf 'out_dir=%s\n' "$OUT_DIR"
  exit 0
fi

FLUTTER_BIN="${FLUTTER_BIN:-flutter}"
DART_BIN="${DART_BIN:-dart}"
GO_BIN="${GO_BIN:-go}"
LIPO_BIN="${LIPO_BIN:-lipo}"
CODESIGN_BIN="${CODESIGN_BIN:-codesign}"
HDIUTIL_BIN="${HDIUTIL_BIN:-hdiutil}"
DITTO_BIN="${DITTO_BIN:-ditto}"
XCRUN_BIN="${XCRUN_BIN:-xcrun}"
SPCTL_BIN="${SPCTL_BIN:-spctl}"
SIGN_UPDATE_BIN="${SIGN_UPDATE_BIN:-sign_update}"

require_tool() {
  local tool="$1"
  if ! command -v "$tool" >/dev/null 2>&1; then
    printf 'build.sh: required tool not found on PATH: %s\n' "$tool" >&2
    exit 1
  fi
}

STAGE_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-pkg-macos-build.XXXXXX")"
PUBLISH_STAGE="${STAGE_DIR}/publish"
mkdir -p "$PUBLISH_STAGE"
cleanup() {
  rm -rf "$STAGE_DIR"
}
trap cleanup EXIT INT TERM

# 1. Build universal hugod sidecar (darwin/arm64 + darwin/amd64)
HUGOD_UNIVERSAL="${STAGE_DIR}/hugod"
if [ -n "$HUGOD_BIN_INPUT" ]; then
  if [ ! -f "$HUGOD_BIN_INPUT" ]; then
    printf 'build.sh: --hugod-bin not found: %s\n' "$HUGOD_BIN_INPUT" >&2
    exit 1
  fi
  cp "$HUGOD_BIN_INPUT" "$HUGOD_UNIVERSAL"
  chmod 0755 "$HUGOD_UNIVERSAL"
else
  require_tool "$GO_BIN"
  require_tool "$LIPO_BIN"
  log_event "info" "build_sidecar" "building universal hugod sidecar (darwin/arm64 + darwin/amd64)"
  CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 "$GO_BIN" build -trimpath -ldflags "-s -w ${BUILDINFO_LDFLAGS}" -o "${STAGE_DIR}/hugod-arm64" ./cmd/hugod
  CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 "$GO_BIN" build -trimpath -ldflags "-s -w ${BUILDINFO_LDFLAGS}" -o "${STAGE_DIR}/hugod-amd64" ./cmd/hugod
  "$LIPO_BIN" -create -output "$HUGOD_UNIVERSAL" "${STAGE_DIR}/hugod-arm64" "${STAGE_DIR}/hugod-amd64"
  chmod 0755 "$HUGOD_UNIVERSAL"
  lipo_info="$("$LIPO_BIN" -info "$HUGOD_UNIVERSAL")"
  if ! printf '%s\n' "$lipo_info" | grep -q 'arm64' || ! printf '%s\n' "$lipo_info" | grep -q 'x86_64'; then
    printf 'build.sh: hugod sidecar is not a universal arm64+x86_64 binary: %s\n' "$lipo_info" >&2
    exit 1
  fi
fi

# 2. Build or copy Flutter macOS .app bundle
APP_STAGE="${STAGE_DIR}/HUGO.app"
if [ -n "$APP_BUNDLE_INPUT" ]; then
  if [ ! -d "$APP_BUNDLE_INPUT" ]; then
    printf 'build.sh: --app-bundle directory not found: %s\n' "$APP_BUNDLE_INPUT" >&2
    exit 1
  fi
  cp -R "$APP_BUNDLE_INPUT" "$APP_STAGE"
else
  require_tool "$FLUTTER_BIN"
  require_tool "$DART_BIN"
  log_event "info" "build_flutter" "building stamped Flutter macOS release bundle"
  defines=()
  while IFS= read -r flag; do
    [ -n "$flag" ] && defines+=("$flag")
  done < <(cd "${REPO_ROOT}/apps/hugo_app" && "$DART_BIN" run tool/buildinfo.dart --dart-defines)
  build_args=()
  while IFS= read -r flag; do
    [ -n "$flag" ] && build_args+=("$flag")
  done < <(cd "${REPO_ROOT}/apps/hugo_app" && "$DART_BIN" run tool/buildinfo.dart --build-args)
  (
    cd "${REPO_ROOT}/apps/hugo_app"
    "$FLUTTER_BIN" build macos --release ${defines[@]+"${defines[@]}"} ${build_args[@]+"${build_args[@]}"}
  )
  built_app="$(find "${REPO_ROOT}/apps/hugo_app/build/macos/Build/Products/Release" -maxdepth 1 -type d -name '*.app' | LC_ALL=C sort | head -n 1)"
  if [ -z "$built_app" ] || [ ! -d "$built_app" ]; then
    printf 'build.sh: Flutter macOS build produced no .app bundle under apps/hugo_app/build/macos/Build/Products/Release\n' >&2
    exit 1
  fi
  cp -R "$built_app" "$APP_STAGE"
fi

# 3. Assemble sidecar, build-info.json, brand icon, and Info.plist metadata
mkdir -p "${APP_STAGE}/Contents/Helpers" "${APP_STAGE}/Contents/Resources"
cp "$HUGOD_UNIVERSAL" "${APP_STAGE}/Contents/Helpers/hugod"
chmod 0755 "${APP_STAGE}/Contents/Helpers/hugod"
printf '%s\n' "$BUILDINFO_JSON" > "${APP_STAGE}/Contents/Resources/build-info.json"

ICON_SRC="${REPO_ROOT}/assets/brand/icons/icon-1024.png"
if [ -f "$ICON_SRC" ] && command -v sips >/dev/null 2>&1 && command -v iconutil >/dev/null 2>&1; then
  ICONSET_DIR="${STAGE_DIR}/AppIcon.iconset"
  mkdir -p "$ICONSET_DIR"
  for sz in 16 32 128 256 512; do
    sips -z "$sz" "$sz" "$ICON_SRC" --out "${ICONSET_DIR}/icon_${sz}x${sz}.png" >/dev/null
    sz2=$((sz * 2))
    sips -z "$sz2" "$sz2" "$ICON_SRC" --out "${ICONSET_DIR}/icon_${sz}x${sz}@2x.png" >/dev/null
  done
  iconutil -c icns "$ICONSET_DIR" -o "${APP_STAGE}/Contents/Resources/AppIcon.icns"
fi

INFO_PLIST="${APP_STAGE}/Contents/Info.plist"
if [ ! -f "$INFO_PLIST" ]; then
  printf 'build.sh: missing Info.plist in app bundle: %s\n' "$INFO_PLIST" >&2
  exit 1
fi

python3 - "$INFO_PLIST" "$HUGO_VERSION" "$HUGO_BASE_VERSION" "$HUGO_BUILD_NUMBER" "$HUGO_COMMIT_HASH" "$HUGO_SHORT_HASH" "$HUGO_BUILD_DATE" "$SPARKLE_FEED_URL" "${SPARKLE_PUBLIC_ED_KEY:-}" <<'PYEOF'
import plistlib, sys
(
    plist_path, version, base_version, build_num,
    commit_hash, short_hash, build_date, feed_url, pub_ed_key,
) = sys.argv[1:10]
with open(plist_path, "rb") as fh:
    data = plistlib.load(fh)
data["CFBundleName"] = "HUGO"
data["CFBundleDisplayName"] = "HUGO"
data["CFBundleShortVersionString"] = base_version
data["CFBundleVersion"] = build_num
data["HugoFullVersion"] = version
data["HugoCommit"] = commit_hash
data["HugoShortHash"] = short_hash
data["HugoBuildDate"] = build_date
data["SUFeedURL"] = feed_url
data["SUEnableAutomaticChecks"] = True
if pub_ed_key:
    data["SUPublicEDKey"] = pub_ed_key
with open(plist_path, "wb") as fh:
    plistlib.dump(data, fh, fmt=plistlib.FMT_XML)
PYEOF

# 4. Developer ID signing with Hardened Runtime (inside-out)
SIGNED_BOOL="false"
if [ "$SKIP_SIGN" -eq 0 ]; then
  require_tool "$CODESIGN_BIN"
  if [ -z "${APPLE_SIGNING_IDENTITY:-}" ]; then
    printf 'build.sh: APPLE_SIGNING_IDENTITY must be set for Developer ID signing (or pass --skip-sign --skip-notarize for local dev)\n' >&2
    exit 1
  fi
  log_event "info" "sign" "signing sidecar and app bundle with hardened runtime"
  "$CODESIGN_BIN" --force --options runtime --timestamp \
    --entitlements "$HUGOD_ENTITLEMENTS" \
    --sign "$APPLE_SIGNING_IDENTITY" \
    "${APP_STAGE}/Contents/Helpers/hugod"

  for nested_dir in "${APP_STAGE}/Contents/Frameworks" "${APP_STAGE}/Contents/PlugIns"; do
    if [ -d "$nested_dir" ]; then
      while IFS= read -r item; do
        [ -n "$item" ] || continue
        "$CODESIGN_BIN" --force --options runtime --timestamp \
          --sign "$APPLE_SIGNING_IDENTITY" "$item"
      done < <(find "$nested_dir" \( -name '*.dylib' -o -name '*.framework' -o -name '*.appex' \) | LC_ALL=C sort)
    fi
  done

  "$CODESIGN_BIN" --force --options runtime --timestamp \
    --entitlements "$APP_ENTITLEMENTS" \
    --sign "$APPLE_SIGNING_IDENTITY" \
    "$APP_STAGE"

  "$CODESIGN_BIN" --verify --deep --strict --verbose=2 "$APP_STAGE"
  SIGNED_BOOL="true"
fi

# 5. Package Sparkle .zip and installer .dmg inside private staging directory
require_tool "$DITTO_BIN"
require_tool "$HDIUTIL_BIN"
log_event "info" "package" "creating versioned zip and dmg archives"

"$DITTO_BIN" -c -k --keepParent "$APP_STAGE" "${PUBLISH_STAGE}/${ARCHIVE_ZIP}"

DMG_ROOT="${STAGE_DIR}/dmg-root"
mkdir -p "$DMG_ROOT"
cp -R "$APP_STAGE" "${DMG_ROOT}/HUGO.app"
ln -s /Applications "${DMG_ROOT}/Applications"

"$HDIUTIL_BIN" create \
  -volname "HUGO ${HUGO_VERSION}" \
  -srcfolder "$DMG_ROOT" \
  -ov -format UDZO \
  "${PUBLISH_STAGE}/${ARCHIVE_DMG}"

if [ "$SKIP_SIGN" -eq 0 ]; then
  "$CODESIGN_BIN" --force --timestamp --sign "$APPLE_SIGNING_IDENTITY" "${PUBLISH_STAGE}/${ARCHIVE_DMG}"
fi

# 6. Apple Notary Service submission & stapling (fail closed, publish nothing on rejection)
NOTARIZED_BOOL="false"
STAPLED_BOOL="false"

submit_notary() {
  local target_file="$1"
  local label="$2"
  local notary_args=(notarytool submit "$target_file" --wait --output-format json)

  if [ -n "${APPLE_NOTARY_PROFILE:-}" ]; then
    notary_args+=(--keychain-profile "$APPLE_NOTARY_PROFILE")
  elif [ -n "${APPLE_NOTARY_KEY:-}" ] && [ -n "${APPLE_NOTARY_KEY_ID:-}" ] && [ -n "${APPLE_NOTARY_ISSUER:-}" ]; then
    notary_args+=(--key "$APPLE_NOTARY_KEY" --key-id "$APPLE_NOTARY_KEY_ID" --issuer "$APPLE_NOTARY_ISSUER")
  elif [ -n "${APPLE_ID:-}" ] && [ -n "${APPLE_TEAM_ID:-}" ] && [ -n "${APPLE_APP_PASSWORD:-}" ]; then
    notary_args+=(--apple-id "$APPLE_ID" --team-id "$APPLE_TEAM_ID" --password "$APPLE_APP_PASSWORD")
  else
    log_event "error" "notarization_config_missing" "Apple notarization credentials are not configured"
    printf 'build.sh: notarization credentials missing (set APPLE_NOTARY_PROFILE, or APPLE_NOTARY_KEY+KEY_ID+ISSUER, or APPLE_ID+TEAM_ID+APP_PASSWORD)\n' >&2
    return 1
  fi

  local out_file="${STAGE_DIR}/notary-${label}.json"
  local rc=0
  set +e
  "$XCRUN_BIN" "${notary_args[@]}" >"$out_file" 2>"${STAGE_DIR}/notary-${label}.err"
  rc=$?
  set -e

  local status=""
  if [ -s "$out_file" ]; then
    status="$(python3 - "$out_file" <<'PYEOF'
import json, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
    if isinstance(doc, dict):
        print(str(doc.get("status", "")).strip())
except Exception:
    pass
PYEOF
)"
  fi

  if [ "$rc" -ne 0 ] || [ "$status" != "Accepted" ]; then
    log_event "error" "notarization_rejected" "notarization rejected for ${label} (exit=${rc}, status=${status:-unknown}); publishing nothing"
    printf 'build.sh: notarization failed for %s (exit=%d, status=%s); aborting with zero published artifacts\n' "$label" "$rc" "${status:-unknown}" >&2
    return 1
  fi
  return 0
}

if [ "$SKIP_NOTARIZE" -eq 0 ]; then
  require_tool "$XCRUN_BIN"
  log_event "info" "notarize" "submitting dmg and zip to Apple Notary Service"
  submit_notary "${PUBLISH_STAGE}/${ARCHIVE_DMG}" "dmg"
  submit_notary "${PUBLISH_STAGE}/${ARCHIVE_ZIP}" "zip"
  NOTARIZED_BOOL="true"

  log_event "info" "staple" "stapling notarization tickets"
  "$XCRUN_BIN" stapler staple "${PUBLISH_STAGE}/${ARCHIVE_DMG}"
  "$XCRUN_BIN" stapler validate "${PUBLISH_STAGE}/${ARCHIVE_DMG}"
  "$XCRUN_BIN" stapler staple "$APP_STAGE"
  "$XCRUN_BIN" stapler validate "$APP_STAGE"
  STAPLED_BOOL="true"

  # Re-pack the Sparkle zip from the stapled .app bundle so Sparkle installs carry the ticket.
  rm -f "${PUBLISH_STAGE}/${ARCHIVE_ZIP}"
  "$DITTO_BIN" -c -k --keepParent "$APP_STAGE" "${PUBLISH_STAGE}/${ARCHIVE_ZIP}"

  if command -v "$SPCTL_BIN" >/dev/null 2>&1; then
    "$SPCTL_BIN" --assess --type execute --verbose=2 "$APP_STAGE"
  fi
fi

# 7. Generate Sparkle 2.x appcast.xml
SPARKLE_ED_SIG=""
if [ "$SKIP_SPARKLE_SIGN" -eq 0 ] && command -v "$SIGN_UPDATE_BIN" >/dev/null 2>&1; then
  if [ -n "${SPARKLE_EDDSA_KEY_FILE:-}" ] && [ -f "$SPARKLE_EDDSA_KEY_FILE" ]; then
    sig_raw="$("$SIGN_UPDATE_BIN" --ed-key-file "$SPARKLE_EDDSA_KEY_FILE" "${PUBLISH_STAGE}/${ARCHIVE_ZIP}")"
    SPARKLE_ED_SIG="$(printf '%s\n' "$sig_raw" | sed -nE 's/.*sparkle:edSignature="([^"]+)".*/\1/p' | head -n 1)"
  elif [ -n "${SPARKLE_EDDSA_KEY:-}" ]; then
    sig_raw="$(printf '%s' "$SPARKLE_EDDSA_KEY" | "$SIGN_UPDATE_BIN" --ed-key-file - "${PUBLISH_STAGE}/${ARCHIVE_ZIP}")"
    SPARKLE_ED_SIG="$(printf '%s\n' "$sig_raw" | sed -nE 's/.*sparkle:edSignature="([^"]+)".*/\1/p' | head -n 1)"
  fi
fi

python3 - \
  "${PUBLISH_STAGE}/appcast.xml" \
  "${PUBLISH_STAGE}/${ARCHIVE_ZIP}" \
  "$ARCHIVE_ZIP" \
  "$DOWNLOAD_BASE_URL" \
  "$SPARKLE_FEED_URL" \
  "$HUGO_VERSION" \
  "$HUGO_BUILD_NUMBER" \
  "$HUGO_BUILD_DATE" \
  "$MIN_MACOS_VERSION" \
  "$SPARKLE_ED_SIG" <<'PYEOF'
import datetime, email.utils, os, sys
import xml.sax.saxutils as saxutils

(
    out_path, zip_path, zip_name, base_url, feed_url,
    version, build_num, build_date, min_macos, ed_sig,
) = sys.argv[1:11]

length = os.path.getsize(zip_path)
enclosure_url = base_url.rstrip("/") + "/" + zip_name
try:
    dt = datetime.datetime.strptime(build_date, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
except ValueError:
    dt = datetime.datetime.now(datetime.timezone.utc)
pub_date = email.utils.format_datetime(dt, usegmt=True)

sig_attr = f' sparkle:edSignature={saxutils.quoteattr(ed_sig)}' if ed_sig else ""
xml_doc = f"""<?xml version="1.0" encoding="utf-8"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle" xmlns:dc="http://purl.org/dc/elements/1.1/">
  <channel>
    <title>HUGO macOS Releases</title>
    <link>{saxutils.escape(feed_url)}</link>
    <description>Signed, notarized HUGO macOS desktop releases.</description>
    <language>en</language>
    <item>
      <title>HUGO {saxutils.escape(version)}</title>
      <pubDate>{saxutils.escape(pub_date)}</pubDate>
      <sparkle:version>{saxutils.escape(build_num)}</sparkle:version>
      <sparkle:shortVersionString>{saxutils.escape(version)}</sparkle:shortVersionString>
      <sparkle:minimumSystemVersion>{saxutils.escape(min_macos)}</sparkle:minimumSystemVersion>
      <enclosure url={saxutils.quoteattr(enclosure_url)} length="{length}" type="application/octet-stream"{sig_attr} />
    </item>
  </channel>
</rss>
"""
with open(out_path, "w", encoding="utf-8") as fh:
    fh.write(xml_doc)
PYEOF

# 8. Write checksums.txt and manifest.json, then publish atomically into OUT_DIR
python3 - \
  "$PUBLISH_STAGE" \
  "$ARCHIVE_DMG" \
  "$ARCHIVE_ZIP" \
  "$BUILDINFO_JSON" \
  "$SIGNED_BOOL" \
  "$NOTARIZED_BOOL" \
  "$STAPLED_BOOL" \
  "$SPARKLE_FEED_URL" <<'PYEOF'
import hashlib, json, os, sys

stage, dmg_name, zip_name, bi_json, signed, notarized, stapled, feed_url = sys.argv[1:9]
info = json.loads(bi_json)

def sha256_file(path):
    h = hashlib.sha256()
    with open(path, "rb") as fh:
        for chunk in iter(lambda: fh.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()

files = [dmg_name, zip_name, "appcast.xml"]
checksum_lines = []
artifacts = {}
for name in files:
    full = os.path.join(stage, name)
    digest = sha256_file(full)
    size = os.path.getsize(full)
    checksum_lines.append(f"{digest}  {name}\n")
    artifacts[name] = {"sha256": digest, "bytes": size}

with open(os.path.join(stage, "checksums.txt"), "w", encoding="utf-8") as fh:
    fh.writelines(checksum_lines)

manifest = {
    "version": info["version"],
    "baseVersion": info["baseVersion"],
    "build": int(info["build"]),
    "commit": info["commit"],
    "shortHash": info["shortHash"],
    "buildDate": info["buildDate"],
    "platform": "macos",
    "arch": "universal",
    "signed": signed == "true",
    "notarized": notarized == "true",
    "stapled": stapled == "true",
    "sparkleFeedUrl": feed_url,
    "artifacts": artifacts,
}
with open(os.path.join(stage, "manifest.json"), "w", encoding="utf-8") as fh:
    json.dump(manifest, fh, indent=2, sort_keys=True)
    fh.write("\n")
PYEOF

mkdir -p "$OUT_DIR"
for fname in "$ARCHIVE_DMG" "$ARCHIVE_ZIP" "appcast.xml" "checksums.txt" "manifest.json"; do
  mv -f "${PUBLISH_STAGE}/${fname}" "${OUT_DIR}/${fname}"
done

log_event "info" "packaged" "published verified macOS package ${HUGO_VERSION} to ${OUT_DIR}"
printf 'published_dir=%s\n' "$OUT_DIR"
printf 'artifact_dmg=%s/%s\n' "$OUT_DIR" "$ARCHIVE_DMG"
printf 'artifact_zip=%s/%s\n' "$OUT_DIR" "$ARCHIVE_ZIP"
printf 'sparkle_appcast=%s/appcast.xml\n' "$OUT_DIR"
