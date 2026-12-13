#!/usr/bin/env bash
# Generates the unified multi-platform native release manifest
# (`native-release-manifest-<version>.json`) aggregating macOS, Windows, Linux,
# iOS, Android, and Browser Extension artifacts with SHA-256 checksums,
# optional Ed25519 manifest signature, and optional desktop update feeds via
# scripts/release/feed.sh.
set -euo pipefail

CALLER_PWD="$(pwd -P)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

normalize_path() {
  local raw="$1"
  case "$raw" in
    "") printf '%s' "" ;;
    /*) printf '%s' "$raw" ;;
    *) printf '%s/%s' "$CALLER_PWD" "$raw" ;;
  esac
}

usage() {
  cat <<'EOF'
Usage: scripts/pkg/release-manifest.sh [options]

Options:
  --artifacts-root DIR  Directory containing per-platform subdirectories
                        (macos/, windows/, linux/, ios/, android/, extension/)
  --out-dir DIR         Output directory for native-release-manifest-<ver>.json
                        and SHA256SUMS (default: dist/manifests)
  --channel NAME        Release channel: dev | beta | stable (default: stable)
  --rollout N           Staged rollout percent 0..100 (default: 100)
  --base-url URL        Base download URL (default: https://releases.hugo.ai)
  --version VER         Override 5-part version (default: scripts/buildinfo.sh --json)
  --signing-key FILE    Ed25519 private key PEM to sign canonical manifest JSON
  --release-json FILE   Optional dist/release.json to also emit per-OS desktop
                        update feeds via scripts/release/feed.sh
  --min-version VER     Optional minimum supported client version for 426 gate
  -h, --help            Show this help
EOF
}

ARTIFACTS_ROOT=""
OUT_DIR="${REPO_ROOT}/dist/manifests"
CHANNEL="stable"
ROLLOUT=100
BASE_URL="https://releases.hugo.ai"
VERSION_OVERRIDE=""
SIGNING_KEY=""
RELEASE_JSON=""
MIN_VERSION=""

while [ $# -gt 0 ]; do
  case "$1" in
    --artifacts-root)
      ARTIFACTS_ROOT="$(normalize_path "${2:?--artifacts-root requires a directory}")"
      shift 2
      ;;
    --out-dir)
      OUT_DIR="$(normalize_path "${2:?--out-dir requires a directory}")"
      shift 2
      ;;
    --channel)
      CHANNEL="${2:?--channel requires a value}"
      shift 2
      ;;
    --rollout)
      ROLLOUT="${2:?--rollout requires an integer}"
      shift 2
      ;;
    --base-url)
      BASE_URL="${2:?--base-url requires a URL}"
      shift 2
      ;;
    --version)
      VERSION_OVERRIDE="${2:?--version requires a 5-part version}"
      shift 2
      ;;
    --signing-key)
      SIGNING_KEY="$(normalize_path "${2:?--signing-key requires a PEM file}")"
      shift 2
      ;;
    --release-json)
      RELEASE_JSON="$(normalize_path "${2:?--release-json requires a file}")"
      shift 2
      ;;
    --min-version)
      MIN_VERSION="${2:?--min-version requires a version}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'release-manifest.sh: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ -z "$ARTIFACTS_ROOT" ] || [ ! -d "$ARTIFACTS_ROOT" ]; then
  printf 'release-manifest.sh: --artifacts-root must point to an existing directory\n' >&2
  exit 2
fi

case "$CHANNEL" in
  dev|beta|stable) ;;
  *)
    printf 'release-manifest.sh: invalid --channel %q (expected dev|beta|stable)\n' "$CHANNEL" >&2
    exit 2
    ;;
esac

if ! [[ "$ROLLOUT" =~ ^[0-9]+$ ]] || [ "$ROLLOUT" -lt 0 ] || [ "$ROLLOUT" -gt 100 ]; then
  printf 'release-manifest.sh: --rollout must be an integer 0..100, got %q\n' "$ROLLOUT" >&2
  exit 2
fi

BUILDINFO_JSON="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --json)"
read -r RESOLVED_VERSION BASE_VERSION BUILD_NUMBER COMMIT_HASH SHORT_HASH BUILD_DATE < <(
  python3 - "$BUILDINFO_JSON" "$VERSION_OVERRIDE" <<'PYEOF'
import json, re, sys
info = json.loads(sys.argv[1])
ver = sys.argv[2].strip() or info["version"]
if not re.match(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$", ver):
    sys.stderr.write(f"error: invalid 5-part version: {ver!r}\n")
    sys.exit(1)
print(ver, info["baseVersion"], info["build"], info["commit"], info["shortHash"], info["buildDate"])
PYEOF
)

mkdir -p "$OUT_DIR"
MANIFEST_PATH="${OUT_DIR}/native-release-manifest-${RESOLVED_VERSION}.json"
CANONICAL_PATH="${OUT_DIR}/native-release-manifest-${RESOLVED_VERSION}.canonical.json"

python3 - "$ARTIFACTS_ROOT" "$MANIFEST_PATH" "$CANONICAL_PATH" "$RESOLVED_VERSION" "$BASE_VERSION" "$BUILD_NUMBER" "$COMMIT_HASH" "$BUILD_DATE" "$CHANNEL" "$ROLLOUT" "$BASE_URL" "$MIN_VERSION" <<'PYEOF'
import hashlib, json, os, sys

(
    artifacts_root,
    manifest_path,
    canonical_path,
    version,
    base_ver,
    build_num,
    commit,
    build_date,
    channel,
    rollout_str,
    base_url,
    min_version,
) = sys.argv[1:13]

base_url = base_url.rstrip("/")
rollout = int(rollout_str)

KNOWN_PLATFORMS = ("macos", "windows", "linux", "ios", "android", "extension")
EXT_FORMAT = {
    ".dmg": "dmg",
    ".pkg": "pkg",
    ".zip": "zip",
    ".exe": "exe",
    ".msi": "msi",
    ".msix": "msix",
    ".deb": "deb",
    ".appimage": "appimage",
    ".ipa": "ipa",
    ".aab": "aab",
    ".apk": "apk",
    ".xml": "appcast",
    ".json": "json",
}

platforms = {}
total_artifacts = 0
for plat in KNOWN_PLATFORMS:
    plat_dir = os.path.join(artifacts_root, plat)
    if not os.path.isdir(plat_dir):
        continue
    items = []
    for root, dirs, files in os.walk(plat_dir):
        dirs.sort()
        files.sort()
        for fname in files:
            if fname in ("SHA256SUMS", ".DS_Store") or fname.endswith((".sig", ".sig.b64", ".asc")):
                continue
            full = os.path.join(root, fname)
            rel = os.path.relpath(full, plat_dir).replace(os.sep, "/")
            digest = hashlib.sha256(open(full, "rb").read()).hexdigest()
            size = os.path.getsize(full)
            lower = fname.lower()
            fmt = "binary"
            for ext, label in EXT_FORMAT.items():
                if lower.endswith(ext):
                    fmt = label
                    break
            items.append({
                "filename": rel,
                "url": f"{base_url}/{plat}/{rel}",
                "sha256": digest,
                "bytes": size,
                "format": fmt,
            })
            total_artifacts += 1
    if items:
        platforms[plat] = {
            "artifactCount": len(items),
            "artifacts": items,
        }

if total_artifacts == 0:
    sys.stderr.write(f"error: no platform artifacts found under {artifacts_root}\n")
    sys.exit(1)

doc = {
    "schemaVersion": 1,
    "version": version,
    "baseVersion": base_ver,
    "build": build_num,
    "commit": commit,
    "buildDate": build_date,
    "channel": channel,
    "rolloutPercent": rollout,
    "minSupportedVersion": min_version or base_ver,
    "platforms": platforms,
}

with open(manifest_path, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2, sort_keys=True)
    fh.write("\n")

canonical = json.dumps(doc, sort_keys=True, separators=(",", ":"))
with open(canonical_path, "w", encoding="utf-8") as fh:
    fh.write(canonical)
PYEOF

if [ -n "$SIGNING_KEY" ]; then
  if [ ! -f "$SIGNING_KEY" ]; then
    printf 'release-manifest.sh: signing key not found: %s\n' "$SIGNING_KEY" >&2
    exit 1
  fi
  SIG_BIN="${MANIFEST_PATH}.sig"
  SIG_B64="${MANIFEST_PATH}.sig.b64"
  openssl pkeyutl -sign -inkey "$SIGNING_KEY" -rawin -in "$CANONICAL_PATH" -out "$SIG_BIN"
  openssl base64 -A -in "$SIG_BIN" > "$SIG_B64"
fi

# Optionally publish per-OS staged desktop update feeds via scripts/release/feed.sh.
if [ -n "$RELEASE_JSON" ] && [ -f "$RELEASE_JSON" ]; then
  for desktop_os in macos windows linux; do
    if [ -d "${ARTIFACTS_ROOT}/${desktop_os}" ]; then
      feed_args=(
        --release "$RELEASE_JSON"
        --platform "$desktop_os"
        --artifacts-dir "${ARTIFACTS_ROOT}/${desktop_os}"
        --out-dir "$OUT_DIR"
        --channel "$CHANNEL"
        --base-url "${BASE_URL%/}/${desktop_os}"
        --rollout "$ROLLOUT"
      )
      if [ -n "$SIGNING_KEY" ]; then
        feed_args+=(--signing-key "$SIGNING_KEY")
      fi
      bash "${REPO_ROOT}/scripts/release/feed.sh" "${feed_args[@]}"
    fi
  done
fi

# Write SHA256SUMS for generated manifests/signatures.
(
  cd "$OUT_DIR"
  python3 - <<'PYEOF'
import hashlib, os
entries = []
for name in sorted(os.listdir(".")):
    if name == "SHA256SUMS" or not os.path.isfile(name):
        continue
    digest = hashlib.sha256(open(name, "rb").read()).hexdigest()
    entries.append(f"{digest}  {name}\n")
with open("SHA256SUMS", "w", encoding="utf-8") as fh:
    fh.writelines(entries)
PYEOF
)

printf 'release-manifest.sh: wrote %s (channel=%s rollout=%s%%)\n' "$MANIFEST_PATH" "$CHANNEL" "$ROLLOUT"
