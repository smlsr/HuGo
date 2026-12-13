#!/usr/bin/env bash
# Packages HUGO's browser extension (Chrome MV3 & Edge MV3) stamped with the
# canonical 5-part version from scripts/buildinfo.sh --json, producing signed-ready
# zip archives, extension-manifest-<version>.json, and SHA256SUMS.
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
Usage: scripts/pkg/package-extension.sh [options]

Options:
  --out-dir DIR       Output directory (default: dist/extension)
  --targets LIST      Comma-separated targets: chrome,edge (default: chrome,edge)
  --base-url URL      Base download URL for manifest entries (default: https://releases.hugo.ai/extension)
  --version VER       Override 5-part version (default: scripts/buildinfo.sh --json)
  --dry-run           Build hermetic stamped zip bundles without running pnpm/wxt build
  -h, --help          Show this help
EOF
}

OUT_DIR="${REPO_ROOT}/dist/extension"
TARGETS="chrome,edge"
BASE_URL="https://releases.hugo.ai/extension"
VERSION_OVERRIDE=""
DRY_RUN=0

while [ $# -gt 0 ]; do
  case "$1" in
    --out-dir)
      OUT_DIR="$(normalize_path "${2:?--out-dir requires a directory}")"
      shift 2
      ;;
    --targets)
      TARGETS="${2:?--targets requires a comma-separated list}"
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
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'package-extension.sh: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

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
TMP_STAGE="$(mktemp -d)"
trap 'rm -rf "$TMP_STAGE"' EXIT

IFS=',' read -r -a TARGET_ARR <<< "$TARGETS"
EXT_DIR="${REPO_ROOT}/apps/extension"
if [ ! -f "${EXT_DIR}/package.json" ]; then
  printf 'package-extension.sh: missing %s/package.json\n' "$EXT_DIR" >&2
  exit 1
fi

ARCHIVE_LIST=()
for raw_target in "${TARGET_ARR[@]}"; do
  target="$(printf '%s' "$raw_target" | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
  case "$target" in
    chrome|edge) ;;
    *)
      printf 'package-extension.sh: unsupported browser target: %s (expected chrome or edge)\n' "$target" >&2
      exit 2
      ;;
  esac

  archive_name="hugo-extension-${RESOLVED_VERSION}-${target}-mv3.zip"
  archive_path="${OUT_DIR}/${archive_name}"
  stage_dir="${TMP_STAGE}/${target}"
  mkdir -p "$stage_dir"

  if [ "$DRY_RUN" -eq 1 ]; then
    python3 - "$stage_dir" "$target" "$RESOLVED_VERSION" "$BASE_VERSION" "$BUILD_NUMBER" "$COMMIT_HASH" "$BUILD_DATE" <<'PYEOF'
import json, os, sys
stage, target, version, base_ver, build_num, commit, build_date = sys.argv[1:8]
manifest = {
    "manifest_version": 3,
    "name": "HUGO Companion Extension",
    "version": f"{base_ver}.{build_num}",
    "version_name": version,
    "description": "Connect your browser to HUGO bots with explicit policy approvals.",
    "hugo_build": {
        "target": target,
        "version": version,
        "commit": commit,
        "build_date": build_date,
    },
}
with open(os.path.join(stage, "manifest.json"), "w", encoding="utf-8") as fh:
    json.dump(manifest, fh, indent=2, sort_keys=True)
    fh.write("\n")
PYEOF
    cp -R "${EXT_DIR}/public/icon" "${stage_dir}/icon"
  else
    export BUILD_NUMBER="$BUILD_NUMBER"
    export COMMIT_HASH="$COMMIT_HASH"
    export RELEASE_SHA="$COMMIT_HASH"
    export BUILD_DATE="$BUILD_DATE"
    export HUGO_VERSION="$RESOLVED_VERSION"
    export HUGO_BASE_VERSION="$BASE_VERSION"
    export HUGO_BUILD="$BUILD_NUMBER"
    export HUGO_COMMIT="$COMMIT_HASH"
    export HUGO_SHORT_HASH="$SHORT_HASH"
    export HUGO_BUILD_DATE="$BUILD_DATE"
    if [ "$target" = "chrome" ]; then
      (cd "$EXT_DIR" && pnpm run build)
      built_dir="${EXT_DIR}/.output/chrome-mv3"
    else
      (cd "$EXT_DIR" && pnpm run build:edge)
      built_dir="${EXT_DIR}/.output/edge-mv3"
    fi
    if [ ! -d "$built_dir" ]; then
      printf 'package-extension.sh: expected WXT build output at %s\n' "$built_dir" >&2
      exit 1
    fi
    cp -R "${built_dir}/." "$stage_dir/"
  fi

  python3 - "$stage_dir" "$archive_path" <<'PYEOF'
import os, sys, zipfile
stage_dir, archive_path = sys.argv[1], sys.argv[2]
with zipfile.ZipFile(archive_path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
    for root, dirs, files in os.walk(stage_dir):
        dirs.sort()
        files.sort()
        for fname in files:
            full = os.path.join(root, fname)
            rel = os.path.relpath(full, stage_dir)
            zi = zipfile.ZipInfo(rel, date_time=(2026, 1, 1, 0, 0, 0))
            with open(full, "rb") as fh:
                zf.writestr(zi, fh.read(), compress_type=zipfile.ZIP_DEFLATED)
PYEOF

  ARCHIVE_LIST+=("$archive_name")
done

MANIFEST_PATH="${OUT_DIR}/extension-manifest-${RESOLVED_VERSION}.json"
python3 - "$OUT_DIR" "$MANIFEST_PATH" "$RESOLVED_VERSION" "$BASE_VERSION" "$BUILD_NUMBER" "$COMMIT_HASH" "$BUILD_DATE" "$BASE_URL" "${ARCHIVE_LIST[@]}" <<'PYEOF'
import hashlib, json, os, sys
out_dir, manifest_path, version, base_ver, build_num, commit, build_date, base_url = sys.argv[1:9]
archives = sys.argv[9:]
base_url = base_url.rstrip("/")

artifacts = []
sum_lines = []
for name in sorted(archives):
    path = os.path.join(out_dir, name)
    digest = hashlib.sha256(open(path, "rb").read()).hexdigest()
    size = os.path.getsize(path)
    target = "edge" if "-edge-" in name else "chrome"
    artifacts.append({
        "target": target,
        "filename": name,
        "url": f"{base_url}/{name}",
        "sha256": digest,
        "bytes": size,
        "format": "zip",
    })
    sum_lines.append(f"{digest}  {name}\n")

doc = {
    "schemaVersion": 1,
    "component": "hugo-extension",
    "version": version,
    "baseVersion": base_ver,
    "build": build_num,
    "commit": commit,
    "buildDate": build_date,
    "artifacts": artifacts,
}
with open(manifest_path, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2, sort_keys=True)
    fh.write("\n")

with open(os.path.join(out_dir, "SHA256SUMS"), "w", encoding="utf-8") as fh:
    fh.writelines(sum_lines)
PYEOF

printf 'package-extension.sh: packaged %d target(s) -> %s\n' "${#ARCHIVE_LIST[@]}" "$MANIFEST_PATH"
