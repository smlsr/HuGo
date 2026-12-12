#!/usr/bin/env bash
# Publishes a signed staged desktop update feed per OS from release.json and a
# platform packaging directory.
#
# The generated feed embeds a canonical manifest containing one signed bundle
# artifact (Sparkle zip, Windows installer, or Linux AppImage) plus lockstep
# UI/sidecar version metadata. Rollout is controlled by --rollout and may be
# halted immediately with --halt.
set -euo pipefail

CALLER_PWD="$(pwd -P)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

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

usage() {
  cat <<'EOF'
Usage: scripts/release/feed.sh [options]

Options:
  --release FILE        release.json input (default: dist/release.json)
  --platform NAME       macos | windows | linux
  --artifacts-dir DIR   Packaging artifact directory for the chosen platform
  --out-dir DIR         Output directory for feed-<platform>-<channel>.json
  --channel NAME        Feed channel name (default: dev)
  --base-url URL        Base URL where bundle artifacts will be published
  --rollout N           Rollout percent 0..100 (default: 100)
  --halt                Publish a halted feed (no update offered)
  --signing-key FILE    Ed25519 private key PEM used to sign the canonical manifest
  --generated-at RFC3339
                        Override generatedAt timestamp (default: current UTC)
  --dry-run             Validate inputs and print feed path without writing
  -h, --help            Show this help
EOF
}

RELEASE_JSON="${RELEASE_JSON:-dist/release.json}"
PLATFORM=""
ARTIFACTS_DIR=""
OUT_DIR=""
CHANNEL="dev"
BASE_URL=""
ROLLOUT_PERCENT=100
HALTED=0
SIGNING_KEY=""
GENERATED_AT=""
DRY_RUN=0

while [ $# -gt 0 ]; do
  case "$1" in
    --release)
      RELEASE_JSON="$(normalize_path "${2:?--release requires a file}")"
      shift 2
      ;;
    --platform)
      PLATFORM="${2:?--platform requires a name}"
      shift 2
      ;;
    --artifacts-dir)
      ARTIFACTS_DIR="$(normalize_path "${2:?--artifacts-dir requires a directory}")"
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
    --base-url)
      BASE_URL="${2:?--base-url requires a URL}"
      shift 2
      ;;
    --rollout)
      ROLLOUT_PERCENT="${2:?--rollout requires an integer}"
      shift 2
      ;;
    --halt)
      HALTED=1
      shift
      ;;
    --signing-key)
      SIGNING_KEY="$(normalize_path "${2:?--signing-key requires a file}")"
      shift 2
      ;;
    --generated-at)
      GENERATED_AT="${2:?--generated-at requires an RFC3339 timestamp}"
      shift 2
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
      printf 'feed.sh: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$PLATFORM" in
  macos|windows|linux) ;;
  *)
    printf 'feed.sh: --platform must be one of macos, windows, linux\n' >&2
    exit 2
    ;;
esac

if [ -z "$OUT_DIR" ]; then
  OUT_DIR="${REPO_ROOT}/dist/update-feed"
fi

if [ -z "$ARTIFACTS_DIR" ]; then
  printf 'feed.sh: --artifacts-dir is required\n' >&2
  exit 2
fi

if [ -z "$BASE_URL" ]; then
  printf 'feed.sh: --base-url is required\n' >&2
  exit 2
fi

if [ ! -f "$RELEASE_JSON" ]; then
  printf 'feed.sh: release.json not found: %s\n' "$RELEASE_JSON" >&2
  exit 1
fi
if [ ! -d "$ARTIFACTS_DIR" ]; then
  printf 'feed.sh: artifacts dir not found: %s\n' "$ARTIFACTS_DIR" >&2
  exit 1
fi
if [ ! "$ROLLOUT_PERCENT" -eq "$ROLLOUT_PERCENT" ] 2>/dev/null || \
   [ "$ROLLOUT_PERCENT" -lt 0 ] || [ "$ROLLOUT_PERCENT" -gt 100 ]; then
  printf 'feed.sh: --rollout must be an integer between 0 and 100\n' >&2
  exit 2
fi
if [ "$DRY_RUN" -eq 0 ] && [ ! -f "$SIGNING_KEY" ]; then
  printf 'feed.sh: --signing-key PEM is required for signed feeds\n' >&2
  exit 2
fi

mkdir -p "$OUT_DIR"

if [ -z "$GENERATED_AT" ]; then
  GENERATED_AT="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
fi

OUTPUT_PATH="${OUT_DIR}/feed-${PLATFORM}-${CHANNEL}.json"

python3 - \
  "$RELEASE_JSON" \
  "$PLATFORM" \
  "$ARTIFACTS_DIR" \
  "$OUT_DIR" \
  "$CHANNEL" \
  "$BASE_URL" \
  "$ROLLOUT_PERCENT" \
  "$HALTED" \
  "$SIGNING_KEY" \
  "$GENERATED_AT" \
  "$OUTPUT_PATH" \
  "$DRY_RUN" <<'PYEOF'
import base64
import datetime as dt
import hashlib
import json
import os
import pathlib
import subprocess
import sys

(
    release_path,
    platform_name,
    artifacts_dir,
    out_dir,
    channel,
    base_url,
    rollout_percent,
    halted_flag,
    signing_key,
    generated_at,
    output_path,
    dry_run,
) = sys.argv[1:13]

artifacts_root = pathlib.Path(artifacts_dir)
release_doc = json.load(open(release_path, encoding="utf-8"))
version = str(release_doc.get("version", "")).strip()
if not version:
    raise SystemExit("feed.sh: release.json missing version")

def sha256_file(path: pathlib.Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()

def canonical_json(value) -> str:
    return json.dumps(value, sort_keys=True, separators=(",", ":"))

def raw_ed25519_public_key_b64(private_key_path: str) -> str:
    der = subprocess.check_output(
        ["openssl", "pkey", "-in", private_key_path, "-pubout", "-outform", "DER"],
        stderr=subprocess.DEVNULL,
    )
    prefix = bytes.fromhex("302a300506032b6570032100")
    if not der.startswith(prefix) or len(der) != len(prefix) + 32:
        raise SystemExit("feed.sh: openssl returned an unexpected Ed25519 DER public key")
    return base64.b64encode(der[len(prefix):]).decode("ascii")

def sign_manifest(private_key_path: str, payload: bytes) -> str:
    import tempfile

    with tempfile.TemporaryDirectory() as td:
        manifest_path = os.path.join(td, "manifest.json")
        sig_path = os.path.join(td, "manifest.sig")
        with open(manifest_path, "wb") as fh:
            fh.write(payload)
        subprocess.check_call(
            [
                "openssl",
                "pkeyutl",
                "-sign",
                "-rawin",
                "-inkey",
                private_key_path,
                "-in",
                manifest_path,
                "-out",
                sig_path,
            ],
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        return base64.b64encode(open(sig_path, "rb").read()).decode("ascii")

def macos_bundle(version: str):
    manifest_path = artifacts_root / "manifest.json"
    manifest = json.load(open(manifest_path, encoding="utf-8"))
    if str(manifest.get("version", "")).strip() != version:
        raise SystemExit("feed.sh: macOS manifest version mismatch")
    bundle_name = next(
        (name for name in sorted(manifest.get("artifacts", {}).keys()) if name.endswith(".zip")),
        None,
    )
    if not bundle_name:
        raise SystemExit("feed.sh: macOS manifest has no .zip Sparkle artifact")
    bundle_meta = manifest["artifacts"][bundle_name]
    bundle_path = artifacts_root / bundle_name
    if not bundle_path.is_file():
        raise SystemExit(f"feed.sh: macOS bundle not found: {bundle_path}")
    return {
        "url": f"{base_url.rstrip('/')}/{bundle_name}",
        "sha256": str(bundle_meta["sha256"]).lower(),
        "bytes": int(bundle_meta["bytes"]),
        "format": "sparkle-zip",
    }

def windows_bundle(version: str):
    candidates = sorted(artifacts_root.glob(f"windows-package-{version}.json"))
    if not candidates:
        raise SystemExit("feed.sh: Windows package manifest not found")
    manifest = json.load(open(candidates[0], encoding="utf-8"))
    if str(manifest.get("version", "")).strip() != version:
        raise SystemExit("feed.sh: Windows manifest version mismatch")
    bundle_meta = (manifest.get("artifacts") or {}).get("exe")
    if not isinstance(bundle_meta, dict):
        raise SystemExit("feed.sh: Windows manifest missing artifacts.exe")
    bundle_name = str(bundle_meta.get("file", "")).strip()
    bundle_path = artifacts_root / bundle_name
    if not bundle_name or not bundle_path.is_file():
        raise SystemExit(f"feed.sh: Windows bundle not found: {bundle_path}")
    return {
        "url": f"{base_url.rstrip('/')}/{bundle_name}",
        "sha256": str(bundle_meta["sha256"]).lower(),
        "bytes": bundle_path.stat().st_size,
        "format": "inno-setup-exe",
    }

def linux_bundle(version: str):
    manifest_path = artifacts_root / "manifest.json"
    manifest = json.load(open(manifest_path, encoding="utf-8"))
    if str(manifest.get("version", "")).strip() != version:
        raise SystemExit("feed.sh: Linux manifest version mismatch")
    bundle_name = str((manifest.get("artifacts") or {}).get("appimage", "")).strip()
    bundle_path = artifacts_root / bundle_name
    if not bundle_name or not bundle_path.is_file():
        raise SystemExit(f"feed.sh: Linux AppImage not found: {bundle_path}")
    return {
        "url": f"{base_url.rstrip('/')}/{bundle_name}",
        "sha256": sha256_file(bundle_path),
        "bytes": bundle_path.stat().st_size,
        "format": "appimage",
    }

bundle = {
    "macos": macos_bundle,
    "windows": windows_bundle,
    "linux": linux_bundle,
}[platform_name](version)

manifest = {
    "version": version,
    "platform": platform_name,
    "channel": channel,
    "uiVersion": version,
    "sidecarVersion": version,
    "bundle": bundle,
}
manifest_bytes = canonical_json(manifest).encode("utf-8")
manifest_sha256 = hashlib.sha256(manifest_bytes).hexdigest()

signing_key_b64 = ""
manifest_signature_b64 = ""
if dry_run != "1":
    signing_key_b64 = raw_ed25519_public_key_b64(signing_key)
    manifest_signature_b64 = sign_manifest(signing_key, manifest_bytes)

feed = {
    "version": version,
    "platform": platform_name,
    "channel": channel,
    "generatedAt": generated_at,
    "rolloutPercent": int(rollout_percent),
    "halted": halted_flag == "1",
    "signingKey": signing_key_b64,
    "manifestSha256": manifest_sha256,
    "manifestSignature": manifest_signature_b64,
    "manifest": manifest,
}

if dry_run == "1":
    print(output_path)
    raise SystemExit(0)

with open(output_path, "w", encoding="utf-8") as fh:
    json.dump(feed, fh, indent=2, sort_keys=True)
    fh.write("\n")

print(output_path)
PYEOF
