#!/usr/bin/env bash
# Worker executed inside Google Cloud Build (E2_HIGHCPU_32) for HUGO CI fast-path segments (CR-015).
# Restores warm GCS-backed toolchain/dependency caches, runs all planned lanes in parallel across
# shared local SSD `/workspace`, generates per-segment JUnit XML + Markdown/JSON summaries, saves
# updated caches on green runs, and always uploads artifacts to GCS on exit.
#
# Usage:
#   scripts/ci/cloudbuild-worker.sh [--plan-file PATH] [--out-dir DIR] [--cache-dir DIR] [--artifacts-uri URI]
set -euo pipefail

GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
PLAN_FILE_ARG=""
OUT_DIR="${CLOUDBUILD_OUT_DIR:-/tmp/hugo-cloudbuild-out}"
CACHE_DIR_EXPLICIT=0
if [ -n "${CLOUDBUILD_CACHE_DIR:-}" ]; then
  CACHE_DIR="${CLOUDBUILD_CACHE_DIR}"
  CACHE_DIR_EXPLICIT=1
else
  CACHE_DIR="/cache"
fi
ARTIFACTS_URI="${CLOUDBUILD_ARTIFACTS_URI:-}"
CACHE_PREFIX="${CLOUDBUILD_CACHE_PREFIX:-}"
PLAN_URI="${CLOUDBUILD_PLAN_URI:-}"
SAVE_CACHE="${CLOUDBUILD_SAVE_CACHE:-true}"
SKIP_TOOL_SETUP="${CLOUDBUILD_SKIP_TOOL_SETUP:-0}"
MAX_PARALLEL="${CLOUDBUILD_MAX_PARALLEL:-8}"
if ! [[ "$MAX_PARALLEL" =~ ^[1-9][0-9]*$ ]]; then
  MAX_PARALLEL=8
fi
UNPACK_LANES="${CLOUDBUILD_UNPACK_LANES:-1}"

while [ $# -gt 0 ]; do
  case "$1" in
    --plan-file) PLAN_FILE_ARG="${2:?missing --plan-file value}"; shift 2 ;;
    --out-dir) OUT_DIR="${2:?missing --out-dir value}"; shift 2 ;;
    --cache-dir) CACHE_DIR="${2:?missing --cache-dir value}"; CACHE_DIR_EXPLICIT=1; shift 2 ;;
    --artifacts-uri) ARTIFACTS_URI="${2:?missing --artifacts-uri value}"; shift 2 ;;
    --cache-prefix) CACHE_PREFIX="${2:?missing --cache-prefix value}"; shift 2 ;;
    *)
      printf 'cloudbuild-worker.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

# Canonicalize OUT_DIR and CACHE_DIR to absolute paths so chdir-based runners (Vitest, Go) never resolve relative paths inside subpackages.
mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd -P)"
if [ "$SKIP_TOOL_SETUP" != "1" ] || [ "$CACHE_DIR_EXPLICIT" -eq 1 ]; then
  mkdir -p "$CACHE_DIR"
  CACHE_DIR="$(cd "$CACHE_DIR" && pwd -P)"
fi

REPO_ROOT="$(pwd -P)"
WORK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/hugo-cb-worker.XXXXXX")"
mkdir -p "$OUT_DIR/junit" "$OUT_DIR/lanes" "$OUT_DIR/logs"

ARTIFACTS_UPLOADED=0
upload_artifacts() {
  if [ "$ARTIFACTS_UPLOADED" -eq 1 ]; then
    return 0
  fi
  ARTIFACTS_UPLOADED=1
  if [ -z "${ARTIFACTS_URI:-}" ]; then
    return 0
  fi
  local uri="${ARTIFACTS_URI%/}"
  if [ -f "${OUT_DIR}/summary.md" ]; then
    "$GCLOUD_BIN" storage cp --quiet "${OUT_DIR}/summary.md" "${uri}/summary.md" >/dev/null 2>&1 || true
  fi
  if [ -f "${OUT_DIR}/summary.json" ]; then
    "$GCLOUD_BIN" storage cp --quiet "${OUT_DIR}/summary.json" "${uri}/summary.json" >/dev/null 2>&1 || true
  fi
  if compgen -G "${OUT_DIR}/junit/*.xml" >/dev/null 2>&1; then
    "$GCLOUD_BIN" storage cp --quiet "${OUT_DIR}/junit/"*.xml "${uri}/junit/" >/dev/null 2>&1 || true
  fi
  if compgen -G "${OUT_DIR}/logs/*.log" >/dev/null 2>&1; then
    "$GCLOUD_BIN" storage cp --quiet "${OUT_DIR}/logs/"*.log "${uri}/logs/" >/dev/null 2>&1 || true
  fi
}

cleanup() {
  local rc=$?
  upload_artifacts || true
  if [ -f "${WORK_TMP}/worktrees.list" ] && command -v git >/dev/null 2>&1; then
    local wt
    while IFS= read -r wt; do
      [ -n "$wt" ] || continue
      git -C "$REPO_ROOT" worktree remove --force "$wt" >/dev/null 2>&1 || true
    done < "${WORK_TMP}/worktrees.list"
    git -C "$REPO_ROOT" worktree prune >/dev/null 2>&1 || true
  fi
  rm -rf "$WORK_TMP"
  return "$rc"
}
trap cleanup EXIT

if [ "${HUGO_CLOUDBUILD:-0}" = "1" ]; then
  git config --global --add safe.directory "$REPO_ROOT" 2>/dev/null || true
  git config --global --add safe.directory '*' 2>/dev/null || true
fi

# 1. Load execution plan JSON (from --plan-file or GCS PLAN_URI).
PLAN_JSON_PATH="${WORK_TMP}/plan.json"
if [ -n "$PLAN_FILE_ARG" ]; then
  if [ ! -f "$PLAN_FILE_ARG" ]; then
    printf 'cloudbuild-worker.sh: plan file not found: %s\n' "$PLAN_FILE_ARG" >&2
    exit 1
  fi
  cp "$PLAN_FILE_ARG" "$PLAN_JSON_PATH"
elif [ -n "$PLAN_URI" ]; then
  "$GCLOUD_BIN" storage cp --quiet "$PLAN_URI" "$PLAN_JSON_PATH"
else
  printf 'cloudbuild-worker.sh: either --plan-file or CLOUDBUILD_PLAN_URI is required\n' >&2
  exit 2
fi

resolve_bootstrap_python() {
  if command -v python3 >/dev/null 2>&1; then
    command -v python3
    return 0
  fi
  if [ -n "${CLOUDSDK_PYTHON:-}" ] && [ -x "${CLOUDSDK_PYTHON}" ]; then
    printf '%s\n' "${CLOUDSDK_PYTHON}"
    return 0
  fi
  local candidate
  for candidate in /usr/lib/google-cloud-sdk/platform/bundledpythonunix/bin/python3 /usr/bin/python3; do
    if [ -x "$candidate" ]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  return 1
}

# Resolve a bootstrap python3 before parsing plan.json (`google-cloud-cli:slim` ships bundled
# python under /usr/lib/google-cloud-sdk rather than /usr/bin/python3; setup_toolchains_and_caches
# then installs system /usr/bin/python3 + python3-yaml for all downstream scripts).
BOOTSTRAP_PYTHON=""
if ! BOOTSTRAP_PYTHON="$(resolve_bootstrap_python)"; then
  if [ "$SKIP_TOOL_SETUP" != "1" ] && command -v apt-get >/dev/null 2>&1; then
    printf '[cloudbuild-worker] installing python3 + python3-yaml\n'
    DEBIAN_FRONTEND=noninteractive apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends python3 python3-yaml
    BOOTSTRAP_PYTHON="$(resolve_bootstrap_python)"
  else
    printf 'cloudbuild-worker.sh: python3 not found (and CLOUDSDK_PYTHON unset)\n' >&2
    exit 127
  fi
fi

# Parse top-level metadata and required kinds from plan.json.
PLAN_META_ENV="${WORK_TMP}/plan-meta.env"
"$BOOTSTRAP_PYTHON" - "$PLAN_JSON_PATH" "$PLAN_META_ENV" <<'PYEOF'
import json, shlex, sys

plan_path, env_path = sys.argv[1], sys.argv[2]
with open(plan_path, "r", encoding="utf-8") as fh:
    plan = json.load(fh)

if not isinstance(plan, dict):
    raise SystemExit("plan.json must be a JSON object")

matrix = plan.get("matrix")
if not isinstance(matrix, list):
    raise SystemExit("plan.json missing list field 'matrix'")

kinds = set()
for lane in matrix:
    for raw_k in str(lane.get("kinds_csv", "")).split(","):
        k = raw_k.strip()
        if k:
            kinds.add(k)
    segs_raw = lane.get("segments_json", "[]")
    segs = json.loads(segs_raw) if isinstance(segs_raw, str) else (segs_raw or [])
    for seg in segs:
        k = str(seg.get("kind", "")).strip()
        if k:
            kinds.add(k)

changed_go_dirs = plan.get("changed_go_dirs", ["*"])
if not isinstance(changed_go_dirs, list):
    changed_go_dirs = ["*"]

fields = {
    "PLAN_VERSION": str(plan.get("version", "") or ""),
    "PLAN_BASE_VERSION": str(plan.get("base_version", "") or ""),
    "PLAN_BUILD_NUMBER": str(plan.get("build_number", "") or ""),
    "PLAN_COMMIT_HASH": str(plan.get("commit_hash", "") or ""),
    "PLAN_BUILD_DATE": str(plan.get("build_date", "") or ""),
    "PLAN_BASE_REF": str(plan.get("base_ref", "origin/main") or "origin/main"),
    "PLAN_CALLER_EVENT": str(plan.get("caller_event_name", "pull_request") or "pull_request"),
    "PLAN_PR_BODY": str(plan.get("pr_body", "") or ""),
    "PLAN_RUN_KEY": str(plan.get("run_key", "") or ""),
    "PLAN_GITHUB_REPO": str(plan.get("github_repository", "") or ""),
    "PLAN_GITHUB_REF": str(plan.get("github_ref", "") or ""),
    "PLAN_ARTIFACTS_URI": str(plan.get("artifacts_uri", "") or ""),
    "PLAN_CACHE_PREFIX": str(plan.get("cache_prefix", "") or ""),
    "PLAN_CHANGED_GO_DIRS": json.dumps(changed_go_dirs, separators=(",", ":")),
    "PLAN_KINDS_CSV": "," + ",".join(sorted(kinds)) + "," if kinds else ",",
    "PLAN_LANE_COUNT": str(len(matrix)),
}

with open(env_path, "w", encoding="utf-8") as out:
    for k, v in fields.items():
        out.write(f"{k}={shlex.quote(v)}\n")
PYEOF

# shellcheck disable=SC1090
source "$PLAN_META_ENV"

if [ -z "$ARTIFACTS_URI" ] && [ -n "${PLAN_ARTIFACTS_URI:-}" ]; then
  ARTIFACTS_URI="$PLAN_ARTIFACTS_URI"
fi
if [ -z "$CACHE_PREFIX" ] && [ -n "${PLAN_CACHE_PREFIX:-}" ]; then
  CACHE_PREFIX="$PLAN_CACHE_PREFIX"
fi

[ -n "${PLAN_VERSION:-}" ] && export VERSION="$PLAN_VERSION"
[ -n "${PLAN_BASE_VERSION:-}" ] && export BASE_VERSION="$PLAN_BASE_VERSION"
[ -n "${PLAN_BUILD_NUMBER:-}" ] && export BUILD_NUMBER="$PLAN_BUILD_NUMBER"
[ -n "${PLAN_COMMIT_HASH:-}" ] && export COMMIT_HASH="$PLAN_COMMIT_HASH"
[ -n "${PLAN_BUILD_DATE:-}" ] && export BUILD_DATE="$PLAN_BUILD_DATE"
[ -n "${PLAN_GITHUB_REPO:-}" ] && export GITHUB_REPOSITORY="$PLAN_GITHUB_REPO"
[ -n "${PLAN_GITHUB_REF:-}" ] && export GITHUB_REF="$PLAN_GITHUB_REF"
export GITHUB_EVENT_NAME="${PLAN_CALLER_EVENT:-pull_request}"
export CI="true"
export CI_EVENT_NAME="${PLAN_CALLER_EVENT:-pull_request}"
export PR_BODY="${PLAN_PR_BODY:-}"
export HUGO_CI_BASE_REF="${PLAN_BASE_REF:-origin/main}"
export CHANGED_GO_DIRS="${PLAN_CHANGED_GO_DIRS:-[\"*\"]}"

printf '[cloudbuild-worker] run_key=%s version=%s lanes=%s kinds=%s event=%s\n' \
  "${PLAN_RUN_KEY:-local}" "${VERSION:-unknown}" "${PLAN_LANE_COUNT}" "${PLAN_KINDS_CSV}" "${CI_EVENT_NAME}"

has_kind() {
  [[ "${PLAN_KINDS_CSV}" == *",$1,"* ]]
}

# 2. Toolchain and warm GCS cache setup (skipped only when CLOUDBUILD_SKIP_TOOL_SETUP=1 for local unit tests).
GO_VERSION="${HUGO_GO_VERSION:-1.26.12}"
NODE_MAJOR="${HUGO_NODE_MAJOR:-22}"
PNPM_VERSION="${HUGO_PNPM_VERSION:-10}"
TERRAFORM_VERSION="${HUGO_TERRAFORM_VERSION:-1.17.3}"
TFLINT_VERSION="${HUGO_TFLINT_VERSION:-0.55.1}"
HELM_VERSION="${HUGO_HELM_VERSION:-3.17.1}"
KUBECONFORM_VERSION="${HUGO_KUBECONFORM_VERSION:-0.6.7}"

NEED_GO=0
NEED_NODE=0
NEED_PNPM=0
NEED_FLUTTER=0
NEED_OPENAPI=0
NEED_INFRA=0

if has_kind go || has_kind contract || has_kind infra; then NEED_GO=1; fi
if has_kind node || has_kind contract || has_kind infra; then NEED_NODE=1; fi
if has_kind node || has_kind contract; then NEED_PNPM=1; fi
if has_kind flutter || has_kind contract; then NEED_FLUTTER=1; fi
if has_kind contract; then NEED_OPENAPI=1; fi
if has_kind infra; then NEED_INFRA=1; fi

hash_files_short() {
  "${BOOTSTRAP_PYTHON:-python3}" - "$@" <<'PYEOF'
import hashlib, os, sys
h = hashlib.sha256()
found = 0
for p in sorted(sys.argv[1:]):
    if os.path.isfile(p):
        found += 1
        h.update(p.encode("utf-8") + b"\0")
        with open(p, "rb") as fh:
            for chunk in iter(lambda: fh.read(65536), b""):
                h.update(chunk)
print(h.hexdigest()[:16] if found else "none")
PYEOF
}

archive_ext() {
  if command -v zstd >/dev/null 2>&1; then
    printf 'tar.zst'
  else
    printf 'tar.gz'
  fi
}

extract_archive() {
  local src="$1" dst="$2"
  mkdir -p "$dst"
  case "$src" in
    *.tar.zst) tar -I 'zstd -d -T0' -xf "$src" -C "$dst" ;;
    *) tar -xzf "$src" -C "$dst" ;;
  esac
}

create_archive() {
  local src="$1" out="$2"
  case "$out" in
    *.tar.zst) tar -I 'zstd -1 -T0' -cf "$out" -C "$src" . ;;
    *) tar -czf "$out" -C "$src" . ;;
  esac
}

restore_gcs_cache() {
  local label="$1" dst="$2"
  shift 2
  [ -n "${CACHE_PREFIX:-}" ] || return 1
  local prefix="${CACHE_PREFIX%/}"
  local key tmp_arc stage_dst
  for key in "$@"; do
    # Preserve the archive extension (.tar.zst vs .tar.gz) so extract_archive selects the matching decompressor.
    tmp_arc="${WORK_TMP}/restore-${label}-$(basename "$key")"
    mkdir -p "$(dirname "$dst")"
    stage_dst="${dst}.extract-${BASHPID:-$$}"
    rm -rf "$stage_dst"
    if "$GCLOUD_BIN" storage cp --quiet "${prefix}/${key}" "$tmp_arc" >/dev/null 2>&1; then
      # Extract into a clean sibling staging directory first so corrupt/truncated archives never leave partial caches in $dst.
      if extract_archive "$tmp_arc" "$stage_dst" >/dev/null 2>&1; then
        rm -rf "$dst"
        mv "$stage_dst" "$dst"
        rm -f "$tmp_arc"
        printf '[cloudbuild-worker:cache] HIT %s (%s)\n' "$label" "$key"
        return 0
      fi
      rm -rf "$tmp_arc" "$stage_dst"
    fi
  done
  printf '[cloudbuild-worker:cache] MISS %s\n' "$label"
  return 1
}

save_gcs_cache() {
  local no_clobber=0
  if [ "${1:-}" = "--no-clobber" ]; then
    no_clobber=1
    shift
  fi
  local label="$1" src="$2"
  shift 2
  [ -n "${CACHE_PREFIX:-}" ] || return 0
  [ -d "$src" ] || return 0
  if [ -z "$(ls -A "$src" 2>/dev/null)" ]; then
    return 0
  fi
  local prefix="${CACHE_PREFIX%/}"
  local targets=() key
  for key in "$@"; do
    if [ "$no_clobber" -eq 1 ]; then
      if "$GCLOUD_BIN" storage ls "${prefix}/${key}" >/dev/null 2>&1; then
        printf '[cloudbuild-worker:cache] SKIP-EXISTS %s (%s)\n' "$label" "$key"
        continue
      fi
    fi
    targets+=("$key")
  done
  if [ "${#targets[@]}" -eq 0 ]; then
    return 0
  fi

  local ext
  ext="$(archive_ext)"
  local tmp_arc="${WORK_TMP}/save-${label}.${ext}"
  if create_archive "$src" "$tmp_arc" >/dev/null 2>&1; then
    local cp_flags=(--quiet)
    if [ "$no_clobber" -eq 1 ]; then
      cp_flags+=(--no-clobber)
    fi
    for key in "${targets[@]}"; do
      "$GCLOUD_BIN" storage cp "${cp_flags[@]}" "$tmp_arc" "${prefix}/${key}" >/dev/null 2>&1 || true
    done
    rm -f "$tmp_arc"
    printf '[cloudbuild-worker:cache] SAVED %s (%s)\n' "$label" "${targets[*]}"
  fi
}

GO_SUM_HASH="$(hash_files_short go.sum)"
PNPM_LOCK_HASH="$(hash_files_short pnpm-lock.yaml)"
PUBSPEC_HASH="$(hash_files_short apps/hugo_app/pubspec.lock packages/hugo_api/pubspec.lock packages/hugo_ui/pubspec.lock packages/hugo_chat/pubspec.lock)"
BASE_SHORT_SHA="$(git -C "$REPO_ROOT" rev-parse --short=12 "${PLAN_BASE_REF:-origin/main}^{commit}" 2>/dev/null || printf 'none')"
if ! [[ "$BASE_SHORT_SHA" =~ ^[0-9a-f]{7,40}$ ]]; then
  BASE_SHORT_SHA="none"
fi

TOOLS_GO_FRESH=0
TOOLS_NODE_FRESH=0
TOOLS_INFRA_FRESH=0
TOOLS_OPENAPI_FRESH=0
TOOLS_FLUTTER_FRESH=0

setup_toolchains_and_caches() {
  if [ -z "${HOME:-}" ] || [ ! -d "${HOME}" ] || [ ! -w "${HOME}" ]; then
    export HOME="${WORK_TMP}/home"
    mkdir -p "$HOME"
  fi

  mkdir -p \
    "${CACHE_DIR}/tools" \
    "${CACHE_DIR}/go/pkg/mod" \
    "${CACHE_DIR}/go/build" \
    "${CACHE_DIR}/pnpm/store" \
    "${CACHE_DIR}/pub-cache" \
    "${CACHE_DIR}/terraform/plugins"

  export GOPATH="${CACHE_DIR}/go"
  export GOMODCACHE="${CACHE_DIR}/go/pkg/mod"
  export GOCACHE="${CACHE_DIR}/go/build"
  export PNPM_STORE_DIR="${CACHE_DIR}/pnpm/store"
  export npm_config_store_dir="${PNPM_STORE_DIR}"
  export PUB_CACHE="${CACHE_DIR}/pub-cache"
  export TF_PLUGIN_CACHE_DIR="${CACHE_DIR}/terraform/plugins"

  # Install minimal OS build/runtime dependencies needed on google-cloud-cli:slim.
  if command -v apt-get >/dev/null 2>&1; then
    local apt_pkgs=()
    command -v python3 >/dev/null 2>&1 || apt_pkgs+=(python3)
    command -v gcc >/dev/null 2>&1 || apt_pkgs+=(build-essential)
    command -v make >/dev/null 2>&1 || apt_pkgs+=(make)
    command -v git >/dev/null 2>&1 || apt_pkgs+=(git)
    command -v curl >/dev/null 2>&1 || apt_pkgs+=(curl ca-certificates)
    command -v jq >/dev/null 2>&1 || apt_pkgs+=(jq)
    command -v ps >/dev/null 2>&1 || apt_pkgs+=(procps)
    command -v diff >/dev/null 2>&1 || apt_pkgs+=(diffutils)
    command -v unzip >/dev/null 2>&1 || apt_pkgs+=(unzip)
    command -v zip >/dev/null 2>&1 || apt_pkgs+=(zip)
    command -v xz >/dev/null 2>&1 || apt_pkgs+=(xz-utils)
    command -v zstd >/dev/null 2>&1 || apt_pkgs+=(zstd)
    command -v openssl >/dev/null 2>&1 || apt_pkgs+=(openssl)
    python3 -c 'import yaml' >/dev/null 2>&1 || apt_pkgs+=(python3-yaml)
    if [ "$NEED_OPENAPI" -eq 1 ] && ! command -v java >/dev/null 2>&1; then
      apt_pkgs+=(default-jre-headless)
    fi
    if [ "$NEED_FLUTTER" -eq 1 ]; then
      command -v file >/dev/null 2>&1 || apt_pkgs+=(file)
      apt_pkgs+=(libglu1-mesa)
    fi
    if [ "${#apt_pkgs[@]}" -gt 0 ]; then
      printf '[cloudbuild-worker] installing OS packages: %s\n' "${apt_pkgs[*]}"
      DEBIAN_FRONTEND=noninteractive apt-get update -qq
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends "${apt_pkgs[@]}"
    fi
  fi

  # Re-apply git safe.directory now that git is guaranteed installed inside Cloud Build.
  if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] && command -v git >/dev/null 2>&1; then
    git config --global --add safe.directory "$REPO_ROOT" 2>/dev/null || true
    git config --global --add safe.directory '*' 2>/dev/null || true
  fi

  local ext
  ext="$(archive_ext)"

  # Restore warm dependency & tool caches in parallel from GCS.
  local restore_pids=()

  if [ "$NEED_GO" -eq 1 ]; then
    (
      restore_gcs_cache "tools-go" "${CACHE_DIR}/tools/go" "tools-go-${GO_VERSION}-v1.${ext}" || true
    ) &
    restore_pids+=($!)
    (
      restore_gcs_cache "go-mod" "$GOMODCACHE" \
        "go-mod-v1-${GO_SUM_HASH}.${ext}" \
        "go-mod-v1-latest.${ext}" || true
    ) &
    restore_pids+=($!)
    (
      go_build_keys=()
      if [ "${BASE_SHORT_SHA:-none}" != "none" ]; then
        go_build_keys+=("go-build-v1-base-${BASE_SHORT_SHA}.${ext}")
      fi
      if [ "$GO_SUM_HASH" != "none" ]; then
        go_build_keys+=("go-build-v1-${GO_SUM_HASH}.${ext}")
      fi
      go_build_keys+=("go-build-v1-latest.${ext}")
      restore_gcs_cache "go-build" "$GOCACHE" "${go_build_keys[@]}" || true
    ) &
    restore_pids+=($!)
  fi

  if [ "$NEED_NODE" -eq 1 ]; then
    (
      restore_gcs_cache "tools-node" "${CACHE_DIR}/tools/node" "tools-node-${NODE_MAJOR}-pnpm-${PNPM_VERSION}-v1.${ext}" || true
    ) &
    restore_pids+=($!)
  fi

  if [ "$NEED_PNPM" -eq 1 ]; then
    (
      restore_gcs_cache "pnpm-store" "$PNPM_STORE_DIR" \
        "pnpm-store-v1-${PNPM_LOCK_HASH}.${ext}" \
        "pnpm-store-v1-latest.${ext}" || true
    ) &
    restore_pids+=($!)
  fi

  if [ "$NEED_INFRA" -eq 1 ]; then
    (
      restore_gcs_cache "tools-infra" "${CACHE_DIR}/tools/infra" \
        "tools-infra-v1-tf${TERRAFORM_VERSION}-tflint${TFLINT_VERSION}-helm${HELM_VERSION}-kc${KUBECONFORM_VERSION}.${ext}" || true
    ) &
    restore_pids+=($!)
    (
      tf_plugin_keys=()
      if [ "${BASE_SHORT_SHA:-none}" != "none" ]; then
        tf_plugin_keys+=("tf-plugins-v1-base-${BASE_SHORT_SHA}.${ext}")
      fi
      tf_plugin_keys+=("tf-plugins-v1-latest.${ext}")
      restore_gcs_cache "tf-plugins" "$TF_PLUGIN_CACHE_DIR" "${tf_plugin_keys[@]}" || true
    ) &
    restore_pids+=($!)
  fi

  if [ "$NEED_OPENAPI" -eq 1 ]; then
    (
      restore_gcs_cache "tools-openapi" "${CACHE_DIR}/tools/openapi" \
        "tools-openapi-v2-oapi2.9.0-oas1.43.0-red2.90.0-ts7.13.0-gen7.28.0.${ext}" || true
    ) &
    restore_pids+=($!)
  fi

  if [ "$NEED_FLUTTER" -eq 1 ]; then
    (
      restore_gcs_cache "tools-flutter" "${CACHE_DIR}/tools/flutter" "tools-flutter-stable-v1.${ext}" || true
    ) &
    restore_pids+=($!)
    (
      restore_gcs_cache "pub-cache" "$PUB_CACHE" \
        "pub-cache-v1-${PUBSPEC_HASH}.${ext}" \
        "pub-cache-v1-latest.${ext}" || true
    ) &
    restore_pids+=($!)
  fi

  local pid
  for pid in "${restore_pids[@]+"${restore_pids[@]}"}"; do
    wait "$pid" || true
  done

  # Install any cold-cache missing base toolchains in parallel (Go, Node/pnpm, Flutter).
  local install_pids=()
  if [ "$NEED_GO" -eq 1 ] && [ ! -x "${CACHE_DIR}/tools/go/bin/go" ]; then
    TOOLS_GO_FRESH=1
    (
      printf '[cloudbuild-worker] installing Go %s\n' "$GO_VERSION"
      rm -rf "${CACHE_DIR}/tools/go"
      mkdir -p "${CACHE_DIR}/tools"
      curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" -o "${WORK_TMP}/go.tar.gz"
      tar -xzf "${WORK_TMP}/go.tar.gz" -C "${CACHE_DIR}/tools"
      rm -f "${WORK_TMP}/go.tar.gz"
    ) &
    install_pids+=($!)
  fi

  if [ "$NEED_NODE" -eq 1 ] && { [ ! -x "${CACHE_DIR}/tools/node/bin/node" ] || [ ! -x "${CACHE_DIR}/tools/node/bin/pnpm" ]; }; then
    TOOLS_NODE_FRESH=1
    (
      printf '[cloudbuild-worker] installing Node %s + pnpm %s\n' "$NODE_MAJOR" "$PNPM_VERSION"
      rm -rf "${CACHE_DIR}/tools/node"
      mkdir -p "${CACHE_DIR}/tools/node"
      node_tarball="$(curl -fsSL "https://nodejs.org/dist/latest-v${NODE_MAJOR}.x/SHASUMS256.txt" | awk '/linux-x64\.tar\.xz$/ {print $2; exit}')"
      [ -n "$node_tarball" ] || { echo "failed to resolve latest Node ${NODE_MAJOR} tarball" >&2; exit 1; }
      curl -fsSL "https://nodejs.org/dist/latest-v${NODE_MAJOR}.x/${node_tarball}" -o "${WORK_TMP}/node.tar.xz"
      tar -xJf "${WORK_TMP}/node.tar.xz" --strip-components=1 -C "${CACHE_DIR}/tools/node"
      rm -f "${WORK_TMP}/node.tar.xz"
      PATH="${CACHE_DIR}/tools/node/bin:${PATH}" "${CACHE_DIR}/tools/node/bin/npm" install -g --no-audit --no-fund --prefix "${CACHE_DIR}/tools/node" "pnpm@${PNPM_VERSION}" >/dev/null
    ) &
    install_pids+=($!)
  fi

  if [ "$NEED_FLUTTER" -eq 1 ] && [ ! -x "${CACHE_DIR}/tools/flutter/bin/flutter" ]; then
    TOOLS_FLUTTER_FRESH=1
    (
      printf '[cloudbuild-worker] installing Flutter stable SDK\n'
      rm -rf "${CACHE_DIR}/tools/flutter"
      git clone --depth 1 --branch stable https://github.com/flutter/flutter.git "${CACHE_DIR}/tools/flutter" >/dev/null 2>&1
      git config --global --add safe.directory "${CACHE_DIR}/tools/flutter" 2>/dev/null || true
      PATH="${CACHE_DIR}/tools/flutter/bin:${PATH}" FLUTTER_SUPPRESS_ANALYTICS=true "${CACHE_DIR}/tools/flutter/bin/flutter" --suppress-analytics --version >/dev/null
    ) &
    install_pids+=($!)
  fi

  for pid in "${install_pids[@]+"${install_pids[@]}"}"; do
    wait "$pid"
  done

  # Wire restored/installed base tools onto PATH.
  if [ "$NEED_GO" -eq 1 ]; then
    export GOROOT="${CACHE_DIR}/tools/go"
    export PATH="${CACHE_DIR}/tools/go/bin:${PATH}"
  fi
  if [ "$NEED_NODE" -eq 1 ]; then
    export PATH="${CACHE_DIR}/tools/node/bin:${PATH}"
    if [ "$NEED_PNPM" -eq 1 ]; then
      pnpm config set store-dir "$PNPM_STORE_DIR" >/dev/null 2>&1 || true
    fi
  fi
  if [ "$NEED_FLUTTER" -eq 1 ]; then
    export FLUTTER_SUPPRESS_ANALYTICS=true
    export PATH="${CACHE_DIR}/tools/flutter/bin:${PATH}"
    git config --global --add safe.directory "${CACHE_DIR}/tools/flutter" 2>/dev/null || true
  fi

  # Install cold-cache secondary tools (infra + OpenAPI, which depend on Go/Node) in parallel.
  local sec_pids=()
  if [ "$NEED_INFRA" -eq 1 ] && { \
    [ ! -x "${CACHE_DIR}/tools/infra/bin/terraform" ] || \
    [ ! -x "${CACHE_DIR}/tools/infra/bin/tflint" ] || \
    [ ! -x "${CACHE_DIR}/tools/infra/bin/helm" ] || \
    [ ! -x "${CACHE_DIR}/tools/infra/bin/kubeconform" ]; }; then
    TOOLS_INFRA_FRESH=1
    (
      printf '[cloudbuild-worker] installing infra tools (terraform %s, tflint %s, helm %s, kubeconform %s)\n' \
        "$TERRAFORM_VERSION" "$TFLINT_VERSION" "$HELM_VERSION" "$KUBECONFORM_VERSION"
      mkdir -p "${CACHE_DIR}/tools/infra/bin" "${WORK_TMP}/infra-dl"
      curl -fsSL "https://releases.hashicorp.com/terraform/${TERRAFORM_VERSION}/terraform_${TERRAFORM_VERSION}_linux_amd64.zip" \
        -o "${WORK_TMP}/infra-dl/terraform.zip"
      unzip -qo "${WORK_TMP}/infra-dl/terraform.zip" -d "${CACHE_DIR}/tools/infra/bin"

      curl -fsSL "https://github.com/terraform-linters/tflint/releases/download/v${TFLINT_VERSION}/tflint_linux_amd64.zip" \
        -o "${WORK_TMP}/infra-dl/tflint.zip"
      unzip -qo "${WORK_TMP}/infra-dl/tflint.zip" -d "${CACHE_DIR}/tools/infra/bin"

      curl -fsSL "https://get.helm.sh/helm-v${HELM_VERSION}-linux-amd64.tar.gz" \
        -o "${WORK_TMP}/infra-dl/helm.tar.gz"
      tar -xzf "${WORK_TMP}/infra-dl/helm.tar.gz" -C "${WORK_TMP}/infra-dl"
      mv "${WORK_TMP}/infra-dl/linux-amd64/helm" "${CACHE_DIR}/tools/infra/bin/helm"

      GOBIN="${CACHE_DIR}/tools/infra/bin" go install "github.com/yannh/kubeconform/cmd/kubeconform@v${KUBECONFORM_VERSION}"
      chmod +x "${CACHE_DIR}/tools/infra/bin/"*
      rm -rf "${WORK_TMP}/infra-dl"
    ) &
    sec_pids+=($!)
  fi

  if [ "$NEED_OPENAPI" -eq 1 ] && { \
    [ ! -x "${CACHE_DIR}/tools/openapi/bin/oapi-codegen" ] || \
    [ ! -x "${CACHE_DIR}/tools/openapi/bin/oasdiff" ] || \
    [ ! -x "${CACHE_DIR}/tools/openapi/bin/openapi-generator-cli" ]; }; then
    TOOLS_OPENAPI_FRESH=1
    (
      printf '[cloudbuild-worker] installing OpenAPI codegen tools\n'
      local obin="${CACHE_DIR}/tools/openapi/bin"
      local onpm="${CACHE_DIR}/tools/openapi/npm"
      mkdir -p "$obin" "$onpm"
      GOBIN="$obin" go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0
      GOBIN="$obin" go install github.com/oasdiff/oasdiff@v1.43.0
      npm install --prefix "$onpm" --no-audit --no-fund \
        @redocly/cli@2.90.0 \
        openapi-typescript@7.13.0 \
        @openapitools/openapi-generator-cli@2.44.1 >/dev/null
      (cd "$onpm" && ./node_modules/.bin/openapi-generator-cli version-manager set 7.28.0 >/dev/null)
      cat > "${obin}/openapi-generator-cli" <<'SHIMEOF'
#!/usr/bin/env bash
SHIM_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PATH="${SHIM_DIR}/../../node/bin:${PATH}"
exec "${SHIM_DIR}/../npm/node_modules/.bin/openapi-generator-cli" --openapitools "${SHIM_DIR}/../npm/openapitools.json" "$@"
SHIMEOF
      chmod +x "${obin}/openapi-generator-cli"
    ) &
    sec_pids+=($!)
  fi

  for pid in "${sec_pids[@]+"${sec_pids[@]}"}"; do
    wait "$pid"
  done

  if [ "$NEED_INFRA" -eq 1 ]; then
    export PATH="${CACHE_DIR}/tools/infra/bin:${PATH}"
  fi
  if [ "$NEED_OPENAPI" -eq 1 ]; then
    export PATH="${CACHE_DIR}/tools/openapi/bin:${CACHE_DIR}/tools/openapi/npm/node_modules/.bin:${PATH}"
  fi
}

if [ "$SKIP_TOOL_SETUP" != "1" ]; then
  setup_toolchains_and_caches
fi

# 3. Segment execution helpers (matching .github/workflows/_segment.yml semantics).
write_empty_junit() {
  local junit_path="$1"
  local suite="$2"
  cat > "$junit_path" <<XMLEOF
<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="0" failures="0" errors="0" time="0">
  <testsuite name="${suite}" tests="0" failures="0" errors="0" time="0"/>
</testsuites>
XMLEOF
}

run_phase_recorded() {
  local seg="$1"
  local lane_dir="$2"
  local phases_tsv="$3"
  local phase_name="$4"
  local cmd="$5"
  local log_file="${lane_dir}/phase-${seg}-${phase_name}.log"
  local t0 t1 elapsed rc=0 had_e=0
  case $- in *e*) had_e=1 ;; esac
  t0="$(date +%s)"
  printf '=== [%s:%s] %s ===\n' "$seg" "$phase_name" "$cmd"
  # Redirect directly to a regular file (never `| tee`) so background child processes in tests
  # that inherit stdout/stderr FDs cannot hold a pipe open after the command exits.
  set +e
  if [ "${HUGO_NICE_HEAVY:-0}" = "1" ]; then
    nice -n 5 bash -o pipefail -c "$cmd" > "$log_file" 2>&1
  else
    bash -o pipefail -c "$cmd" > "$log_file" 2>&1
  fi
  rc=$?
  [ "$had_e" -eq 1 ] && set -e
  cat "$log_file"
  t1="$(date +%s)"
  elapsed=$((t1 - t0))
  printf '%s\t%s\t%s\t%s\n' "$phase_name" "$rc" "$elapsed" "$log_file" >> "$phases_tsv"
  return "$rc"
}

merge_phase_junit() {
  local seg="$1"
  local shard="$2"
  local junit_file="$3"
  local phases_tsv="$4"
  python3 - "$seg" "$shard" "$junit_file" "$phases_tsv" <<'PYEOF'
import os, re, sys, xml.etree.ElementTree as ET

ANSI_CSI_RE = re.compile(r"\x1b\[[0-9;?]*[ -/]*[@-~]")
XML_ILLEGAL_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x84\x86-\x9f\ud800-\udfff\ufffe\uffff]")
XML_CHARREF_RE = re.compile(r"&#(?:[xX]([0-9a-fA-F]+)|([0-9]+));")

def _is_legal_xml10_cp(cp: int) -> bool:
    if cp in (0x09, 0x0A, 0x0D):
        return True
    if 0x20 <= cp <= 0xD7FF:
        return not (0x7F <= cp <= 0x84 or 0x86 <= cp <= 0x9F)
    if 0xE000 <= cp <= 0xFFFD:
        return True
    if 0x10000 <= cp <= 0x10FFFF:
        return True
    return False

def _strip_illegal_charrefs(text: str) -> str:
    def _repl(m):
        try:
            cp = int(m.group(1), 16) if m.group(1) is not None else int(m.group(2), 10)
        except ValueError:
            return ""
        return m.group(0) if _is_legal_xml10_cp(cp) else ""
    return XML_CHARREF_RE.sub(_repl, text)

def sanitize_xml(text):
    if text is None:
        return ""
    cleaned = _strip_illegal_charrefs(str(text))
    cleaned = ANSI_CSI_RE.sub("", cleaned)
    return XML_ILLEGAL_RE.sub("", cleaned)

seg, shard, out_xml, tsv = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
rows = []
if os.path.isfile(tsv):
    with open(tsv, "r", encoding="utf-8") as fh:
        for line in fh:
            parts = line.rstrip("\n").split("\t")
            if len(parts) == 4:
                rows.append(parts)

if not rows and not os.path.isfile(out_xml):
    sys.exit(0)

failures = sum(1 for r in rows if r[1] != "0")
total_time = sum(int(r[2]) for r in rows)

def build_phase_suite(name):
    suite = ET.Element("testsuite", name=sanitize_xml(name), tests=str(len(rows)), failures=str(failures), errors="0", time=str(total_time))
    for phase, rc, elapsed, log_file in rows:
        tc = ET.SubElement(suite, "testcase", classname=sanitize_xml(seg), name=sanitize_xml(phase), time=sanitize_xml(elapsed))
        if rc != "0":
            fail = ET.SubElement(tc, "failure", message=sanitize_xml(f"phase {phase} exited {rc}"))
            if os.path.isfile(log_file):
                raw = open(log_file, encoding="utf-8", errors="replace").read()[-8000:]
                fail.text = sanitize_xml(raw)
    return suite

if os.path.isfile(out_xml):
    try:
        raw_xml = sanitize_xml(open(out_xml, encoding="utf-8", errors="replace").read())
        root = ET.fromstring(raw_xml)
    except ET.ParseError:
        root = ET.Element("testsuites")
    if root.tag == "testsuite":
        wrapped = ET.Element("testsuites")
        wrapped.append(root)
        root = wrapped
    elif root.tag != "testsuites":
        root = ET.Element("testsuites")
    if rows:
        root.append(build_phase_suite(f"{seg}-shard-{shard}-phases"))
    all_suites = root.findall("testsuite")
    root.set("tests", str(sum(int(float(s.get("tests", "0") or 0)) for s in all_suites)))
    root.set("failures", str(sum(int(float(s.get("failures", "0") or 0)) for s in all_suites)))
    root.set("errors", str(sum(int(float(s.get("errors", "0") or 0)) for s in all_suites)))
    root.set("time", f"{sum(float(s.get('time', '0') or 0) for s in all_suites):.3f}")
    ET.ElementTree(root).write(out_xml, encoding="utf-8", xml_declaration=True)
else:
    suites = ET.Element("testsuites", tests=str(len(rows)), failures=str(failures), errors="0", time=str(total_time))
    suites.append(build_phase_suite(f"{seg}-shard-{shard}"))
    ET.ElementTree(suites).write(out_xml, encoding="utf-8", xml_declaration=True)
PYEOF
}

run_one_segment() {
  local LANE_DIR="$1"
  local SEGMENT="$2"
  local SEGMENT_KIND="$3"
  local SHARD_INDEX="$4"
  local SHARD_TOTAL="$5"
  local CMD_LINT="$6"
  local CMD_UNIT="$7"
  local CMD_CONTRACT="$8"

  export SEGMENT SEGMENT_KIND SHARD_INDEX SHARD_TOTAL
  unset CI_BASE BASE_REF

  local JUNIT_FILE="${OUT_DIR}/junit/${SEGMENT}-shard-${SHARD_INDEX}.xml"
  local PHASES_TSV="${LANE_DIR}/phases-${SEGMENT}-${SHARD_INDEX}.tsv"
  : > "$PHASES_TSV"
  local go_dirs_raw="" shard_pkgs_raw=""
  local shard_pkgs_file="${LANE_DIR}/${SEGMENT}-shard-${SHARD_INDEX}.pkgs"
  local race_pkgs_file="${LANE_DIR}/${SEGMENT}-shard-${SHARD_INDEX}.race.pkgs"
  local std_pkgs_file="${LANE_DIR}/${SEGMENT}-shard-${SHARD_INDEX}.std.pkgs"
  local race_count=0
  local std_count=0

  # Export CI_BASE and BASE_REF strictly for diff-aware segments (spec, openapi), never leaking
  # into go-* or infra unit/contract tests that create isolated single-commit temp git repos.
  if [ "$SEGMENT" = "spec" ] || [ "$SEGMENT" = "openapi" ]; then
    export CI_BASE="$HUGO_CI_BASE_REF"
    export BASE_REF="$HUGO_CI_BASE_REF"
  fi

  local overall_rc=0

  if [ "$SEGMENT_KIND" = "go" ]; then
    go_dirs_raw="${CMD_UNIT#*scripts/ci/go-segment.sh unit }"
    read -r -a go_dirs <<< "$go_dirs_raw"
    shard_pkgs_raw="$(bash scripts/ci/shard.sh go "${SHARD_INDEX}/${SHARD_TOTAL}" "${go_dirs[@]}")"
    : > "$shard_pkgs_file"
    while IFS= read -r pkg; do
      [ -n "$pkg" ] && printf '%s\n' "$pkg" >> "$shard_pkgs_file"
    done <<< "$shard_pkgs_raw"
    python3 scripts/ci/go-race-split.py \
      --event-name "${CI_EVENT_NAME:-pull_request}" \
      --changed-dirs-json "${CHANGED_GO_DIRS:-[]}" \
      --shard-pkgs-file "$shard_pkgs_file" \
      --race-out "$race_pkgs_file" \
      --std-out "$std_pkgs_file"
    race_count="$(wc -l < "$race_pkgs_file" | tr -d '[:space:]')"
    std_count="$(wc -l < "$std_pkgs_file" | tr -d '[:space:]')"
  fi

  # 1. Lint phase
  if [ "$SEGMENT_KIND" = "go" ]; then
    if [ "$SHARD_INDEX" -eq 1 ] || [ "$race_count" -gt 0 ] || [ "$std_count" -gt 0 ]; then
      local skip_gofmt="1"
      [ "$SHARD_INDEX" -eq 1 ] && skip_gofmt="0"
      local lint_cmd="HUGO_GO_VET_PKGS_FILE='${race_pkgs_file}' HUGO_GO_SKIP_GOFMT='${skip_gofmt}' ${CMD_LINT}"
      set +e
      run_phase_recorded "$SEGMENT" "$LANE_DIR" "$PHASES_TSV" "lint" "$lint_cmd"
      overall_rc=$?
      set -e
    fi
  elif [ "$SHARD_INDEX" -eq 1 ]; then
    set +e
    run_phase_recorded "$SEGMENT" "$LANE_DIR" "$PHASES_TSV" "lint" "$CMD_LINT"
    overall_rc=$?
    set -e
  fi

  # 2. Unit phase
  if [ "$overall_rc" -eq 0 ]; then
    if [ "$SEGMENT_KIND" = "go" ]; then
      if [ "$race_count" -eq 0 ] && [ "$std_count" -eq 0 ]; then
        printf '[%s:unit shard %s/%s] 0 packages assigned to this shard; skipping\n' "$SEGMENT" "$SHARD_INDEX" "$SHARD_TOTAL"
        write_empty_junit "$JUNIT_FILE" "${SEGMENT}-shard-${SHARD_INDEX}"
      else
        local race_pkgs=() std_pkgs=() pkg=""
        while IFS= read -r pkg; do
          [ -n "$pkg" ] && race_pkgs+=("$pkg")
        done < "$race_pkgs_file"
        while IFS= read -r pkg; do
          [ -n "$pkg" ] && std_pkgs+=("$pkg")
        done < "$std_pkgs_file"

        local go_test_timeout="${CLOUDBUILD_GO_TEST_TIMEOUT:-15m}"
        if [[ ! "$go_test_timeout" =~ ^[1-9][0-9]*(s|m|h)$ ]]; then
          go_test_timeout="15m"
        fi
        local avail_cpus="${GOMAXPROCS:-}"
        if [[ ! "$avail_cpus" =~ ^[1-9][0-9]*$ ]]; then
          local budget_total="${TOTAL_CPUS:-${CLOUDBUILD_TOTAL_CPUS:-$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf '4')}}"
          if [[ ! "$budget_total" =~ ^[1-9][0-9]*$ ]]; then
            budget_total=4
          fi
          local budget_active="${HUGO_CLOUDBUILD_ACTIVE_LANES:-${CONCURRENT_LANES:-1}}"
          if [[ ! "$budget_active" =~ ^[1-9][0-9]*$ ]]; then
            budget_active=1
          fi
          if [ "$budget_active" -le 1 ]; then
            avail_cpus="$budget_total"
          else
            avail_cpus=$(( budget_total / budget_active ))
            [ "$avail_cpus" -lt 2 ] && avail_cpus=2
            [ "$budget_total" -lt "$avail_cpus" ] && avail_cpus="$budget_total"
          fi
        fi
        local race_gomaxprocs="${CLOUDBUILD_GO_RACE_GOMAXPROCS:-}"
        if [[ ! "$race_gomaxprocs" =~ ^[1-9][0-9]*$ ]]; then
          race_gomaxprocs=""
        fi
        if [ -z "$race_gomaxprocs" ]; then
          race_gomaxprocs="$avail_cpus"
        fi
        local race_p="${CLOUDBUILD_GO_RACE_P:-}"
        if [[ ! "$race_p" =~ ^[1-9][0-9]*$ ]]; then
          race_p=""
        fi
        if [ -z "$race_p" ]; then
          race_p=$(( avail_cpus / 2 ))
          [ "$race_p" -lt 1 ] && race_p=1
        fi
        local race_parallel="${CLOUDBUILD_GO_RACE_PARALLEL:-}"
        if [[ ! "$race_parallel" =~ ^[1-9][0-9]*$ ]]; then
          race_parallel=""
        fi
        if [ -z "$race_parallel" ]; then
          race_parallel=$(( avail_cpus / 2 ))
          [ "$race_parallel" -lt 2 ] && race_parallel=2
          [ "$avail_cpus" -lt "$race_parallel" ] && race_parallel="$avail_cpus"
        fi
        local race_flags=(-race -timeout "$go_test_timeout" -p "$race_p" -parallel "$race_parallel")

        printf '=== [%s:unit shard %s/%s] go test -json (%d -race [gomaxprocs=%s p=%s parallel=%s timeout=%s], %d standard; event=%s) ===\n' \
          "$SEGMENT" "$SHARD_INDEX" "$SHARD_TOTAL" "${#race_pkgs[@]}" "$race_gomaxprocs" "$race_p" "$race_parallel" "$go_test_timeout" "${#std_pkgs[@]}" "${CI_EVENT_NAME:-pull_request}"
        local go_json_log="${LANE_DIR}/${SEGMENT}-shard-${SHARD_INDEX}.jsonl"
        : > "$go_json_log"
        local unit_rc=0
        local nice_cmd=()
        if [ "${HUGO_NICE_HEAVY:-0}" = "1" ]; then
          nice_cmd=(nice -n 5)
        fi
        if [ "${#race_pkgs[@]}" -gt 0 ]; then
          set +e
          GOMAXPROCS="$race_gomaxprocs" "${nice_cmd[@]+"${nice_cmd[@]}"}" go test "${race_flags[@]}" -json "${race_pkgs[@]}" >> "$go_json_log"
          unit_rc=$?
          set -e
        fi
        if [ "${#std_pkgs[@]}" -gt 0 ]; then
          local std_rc=0
          local std_p=$(( avail_cpus / 2 ))
          [ "$std_p" -lt 1 ] && std_p=1
          local std_parallel=$(( avail_cpus / 2 ))
          [ "$std_parallel" -lt 2 ] && std_parallel=2
          [ "$avail_cpus" -lt "$std_parallel" ] && std_parallel="$avail_cpus"
          set +e
          GOMAXPROCS="$avail_cpus" "${nice_cmd[@]+"${nice_cmd[@]}"}" go test -timeout "$go_test_timeout" -p "$std_p" -parallel "$std_parallel" -json "${std_pkgs[@]}" >> "$go_json_log"
          std_rc=$?
          set -e
          if [ "$unit_rc" -eq 0 ] && [ "$std_rc" -ne 0 ]; then
            unit_rc="$std_rc"
          fi
        fi
        python3 - "$SEGMENT" "$SHARD_INDEX" "$go_json_log" "$JUNIT_FILE" <<'PYEOF'
import json, re, sys, xml.etree.ElementTree as ET

ANSI_CSI_RE = re.compile(r"\x1b\[[0-9;?]*[ -/]*[@-~]")
XML_ILLEGAL_RE = re.compile(r"[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x84\x86-\x9f\ud800-\udfff\ufffe\uffff]")

def sanitize_xml(text):
    if text is None:
        return ""
    return XML_ILLEGAL_RE.sub("", ANSI_CSI_RE.sub("", str(text)))

seg, shard, jsonl_path, out_xml = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
cases = {}
order = []
with open(jsonl_path, "r", encoding="utf-8", errors="replace") as fh:
    for line in fh:
        line = line.strip()
        if not line or not line.startswith("{"):
            if line:
                print(line)
            continue
        try:
            ev = json.loads(line)
        except json.JSONDecodeError:
            print(line)
            continue
        action = ev.get("Action", "")
        pkg = ev.get("Package", seg)
        test = ev.get("Test", "")
        out = ev.get("Output", "")
        if out:
            sys.stdout.write(out)
        key = (pkg, test or "(package)")
        if test or action in ("fail", "pass", "skip"):
            if key not in cases:
                cases[key] = {"pkg": pkg, "name": test or "(package)", "status": "pass", "elapsed": 0.0, "out": []}
                order.append(key)
            if out:
                cases[key]["out"].append(out)
            if action in ("pass", "fail", "skip"):
                cases[key]["status"] = action
                if "Elapsed" in ev:
                    cases[key]["elapsed"] = float(ev["Elapsed"])

pkgs_with_tests = {k[0] for k in order if k[1] != "(package)"}
filtered = [cases[k] for k in order if not (k[1] == "(package)" and k[0] in pkgs_with_tests)]

failures = sum(1 for c in filtered if c["status"] == "fail")
skipped = sum(1 for c in filtered if c["status"] == "skip")
total_time = sum(c["elapsed"] for c in filtered)
suites = ET.Element("testsuites", tests=str(len(filtered)), failures=str(failures), skipped=str(skipped), errors="0", time=f"{total_time:.3f}")
suite = ET.SubElement(suites, "testsuite", name=sanitize_xml(f"{seg}-shard-{shard}"), tests=str(len(filtered)), failures=str(failures), skipped=str(skipped), errors="0", time=f"{total_time:.3f}")
for c in filtered:
    tc = ET.SubElement(suite, "testcase", classname=sanitize_xml(c["pkg"]), name=sanitize_xml(c["name"]), time=f"{c['elapsed']:.3f}")
    if c["status"] == "fail":
        f_el = ET.SubElement(tc, "failure", message=sanitize_xml(f"{c['pkg']}.{c['name']} failed"))
        f_el.text = sanitize_xml("".join(c["out"])[-8000:])
    elif c["status"] == "skip":
        ET.SubElement(tc, "skipped")
ET.ElementTree(suites).write(out_xml, encoding="utf-8", xml_declaration=True)
PYEOF
        if [ "$unit_rc" -ne 0 ]; then
          overall_rc="$unit_rc"
        fi
      fi
    elif [ "$SEGMENT" = "web" ] && [ "$SHARD_TOTAL" -gt 1 ]; then
      if [ -f pnpm-workspace.yaml ] && [ ! -f node_modules/.modules.yaml ]; then
        pnpm install --frozen-lockfile --prefer-offline
      fi
      local shard_files_raw shard_files=() tf=""
      shard_files_raw="$(bash scripts/ci/shard.sh vitest "${SHARD_INDEX}/${SHARD_TOTAL}" --relative apps/web)"
      while IFS= read -r tf; do
        [ -n "$tf" ] && shard_files+=("$tf")
      done <<< "$shard_files_raw"

      if [ "${#shard_files[@]}" -eq 0 ]; then
        printf '[web:unit shard %s/%s] 0 vitest files assigned to this shard; skipping\n' "$SHARD_INDEX" "$SHARD_TOTAL"
        write_empty_junit "$JUNIT_FILE" "${SEGMENT}-shard-${SHARD_INDEX}"
      else
        local vitest_workers="${VITEST_MAX_WORKERS:-}"
        if ! [[ "$vitest_workers" =~ ^[1-9][0-9]*$ ]]; then
          vitest_workers="${GOMAXPROCS:-4}"
          if ! [[ "$vitest_workers" =~ ^[1-9][0-9]*$ ]]; then
            vitest_workers=4
          fi
          [ "$vitest_workers" -gt 8 ] && vitest_workers=8
        fi
        printf '=== [web:unit shard %s/%s] vitest (%d files, maxWorkers=%s) ===\n' "$SHARD_INDEX" "$SHARD_TOTAL" "${#shard_files[@]}" "$vitest_workers"
        set +e
        pnpm --dir apps/web exec vitest run \
          --maxWorkers="${vitest_workers}" \
          --reporter=default \
          --reporter=junit \
          --outputFile="${JUNIT_FILE}" \
          "${shard_files[@]}"
        overall_rc=$?
        set -e
      fi
      if [ "$overall_rc" -eq 0 ] && [ "$SHARD_INDEX" -eq 1 ]; then
        local shared_dir phase_slug
        for shared_dir in packages/tokens packages/api-client-ts; do
          if [ -f "${shared_dir}/package.json" ]; then
            phase_slug="shared-${shared_dir//\//-}"
            set +e
            run_phase_recorded "$SEGMENT" "$LANE_DIR" "$PHASES_TSV" "$phase_slug" "pnpm --dir '${shared_dir}' run --if-present test"
            overall_rc=$?
            set -e
            if [ "$overall_rc" -ne 0 ]; then
              break
            fi
          fi
        done
      fi
    else
      set +e
      run_phase_recorded "$SEGMENT" "$LANE_DIR" "$PHASES_TSV" "unit" "$CMD_UNIT"
      overall_rc=$?
      set -e
    fi
  fi

  # 3. Contract phase (shard 1 only)
  if [ "$overall_rc" -eq 0 ] && [ "$SHARD_INDEX" -eq 1 ]; then
    local contract_cmd="$CMD_CONTRACT"
    if [ "$SEGMENT_KIND" = "go" ] && [ -n "$go_dirs_raw" ] && [[ "$CMD_CONTRACT" == *"scripts/ci/go-segment.sh contract"* ]]; then
      contract_cmd="HUGO_GO_UNIT_ALREADY_RAN=1 HUGO_GO_UNIT_DIRS=$(printf '%q' "$go_dirs_raw") ${CMD_CONTRACT}"
    fi
    set +e
    run_phase_recorded "$SEGMENT" "$LANE_DIR" "$PHASES_TSV" "contract" "$contract_cmd"
    overall_rc=$?
    set -e
  fi

  merge_phase_junit "$SEGMENT" "$SHARD_INDEX" "$JUNIT_FILE" "$PHASES_TSV"
  if [ ! -f "$JUNIT_FILE" ]; then
    write_empty_junit "$JUNIT_FILE" "${SEGMENT}-shard-${SHARD_INDEX}"
  fi

  return "$overall_rc"
}

# Resolve each lane's concrete segment commands from scripts/ci/segments.yaml, unpack multi-segment
# lanes into concurrent isolated lanes (`CLOUDBUILD_UNPACK_LANES=1` default), and default to dynamic
# unpinned Linux CFS sharing across all 32 vCPUs (`CLOUDBUILD_PIN_CORES=0` / `CLOUDBUILD_TASKSET=0`
# default so fast lanes release cores immediately; `CLOUDBUILD_TASKSET=clients` and `1` remain opt-in).
RESOLVED_LANES_DIR="${WORK_TMP}/resolved-lanes"
mkdir -p "$RESOLVED_LANES_DIR"
LANES_INDEX_TSV="${WORK_TMP}/lanes-index.tsv"

REAL_CPUS="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf '4')"
if ! [[ "$REAL_CPUS" =~ ^[0-9]+$ ]] || [ "$REAL_CPUS" -lt 1 ]; then
  REAL_CPUS=4
fi
TOTAL_CPUS="${CLOUDBUILD_TOTAL_CPUS:-$REAL_CPUS}"
if ! [[ "$TOTAL_CPUS" =~ ^[0-9]+$ ]] || [ "$TOTAL_CPUS" -lt 1 ]; then
  TOTAL_CPUS="$REAL_CPUS"
fi
CLOUDBUILD_PIN_CORES="${CLOUDBUILD_PIN_CORES:-0}"
if [ -z "${CLOUDBUILD_TASKSET:-}" ]; then
  case "$CLOUDBUILD_PIN_CORES" in
    clients) CLOUDBUILD_TASKSET="clients" ;;
    1) CLOUDBUILD_TASKSET="1" ;;
    *) CLOUDBUILD_TASKSET="0" ;;
  esac
fi
case "$CLOUDBUILD_TASKSET" in
  clients|1|0) ;;
  *) CLOUDBUILD_TASKSET="0" ;;
esac
TASKSET_BIN_OK=0
if [ "$CLOUDBUILD_TASKSET" != "0" ] && [ "$TOTAL_CPUS" -ge 16 ] && command -v taskset >/dev/null 2>&1 && taskset -c 0 true 2>/dev/null; then
  TASKSET_BIN_OK=1
fi

python3 - "$PLAN_JSON_PATH" "$RESOLVED_LANES_DIR" "$LANES_INDEX_TSV" "$TOTAL_CPUS" "$MAX_PARALLEL" "$CLOUDBUILD_TASKSET" "$TASKSET_BIN_OK" "$UNPACK_LANES" <<'PYEOF'
import json, os, re, sys

plan_path, out_dir, idx_path = sys.argv[1], sys.argv[2], sys.argv[3]
total_cpus = int(sys.argv[4])
max_parallel = max(1, int(sys.argv[5]))
taskset_mode = sys.argv[6]
taskset_bin_ok = int(sys.argv[7]) == 1
unpack_lanes = (sys.argv[8] if len(sys.argv) > 8 else "1") != "0"
cfg_path = "scripts/ci/segments.yaml"

def parse_yaml_fallback(path):
    segs = {}
    cur_seg = None
    in_segs = False
    in_cmds = False
    with open(path, "r", encoding="utf-8") as fh:
        for raw in fh:
            line = raw.rstrip("\r\n")
            stripped = line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            indent = len(line) - len(line.lstrip(" "))
            if indent == 0:
                in_segs = stripped.startswith("segments:")
                cur_seg = None
                in_cmds = False
                continue
            if not in_segs:
                continue
            if indent == 2 and stripped.endswith(":"):
                cur_seg = stripped[:-1].strip()
                segs[cur_seg] = {"commands": {}}
                in_cmds = False
            elif indent == 4 and cur_seg:
                in_cmds = stripped.startswith("commands:")
            elif indent == 6 and cur_seg and in_cmds and ":" in stripped:
                k, v = stripped.split(":", 1)
                segs[cur_seg]["commands"][k.strip()] = v.strip().strip('"').strip("'")
    return {"segments": segs}

def lane_weight(kinds_set):
    if "go" in kinds_set:
        return 4
    if "contract" in kinds_set:
        return 2
    if "flutter" in kinds_set or "node" in kinds_set:
        return 2
    return 1

def partition_cores(weights, cpus):
    n = len(weights)
    if n == 0:
        return []
    if n == 1:
        return [cpus]
    min_each = 2 if cpus >= 2 * n else 1
    rem = cpus - min_each * n
    wsum = sum(weights) or n
    raw = [(w * rem) / wsum for w in weights]
    alloc = [min_each + int(x) for x in raw]
    leftover = cpus - sum(alloc)
    order = sorted(range(n), key=lambda i: (raw[i] - int(raw[i]), weights[i], -i), reverse=True)
    for i in order[:leftover]:
        alloc[i] += 1
    return alloc

try:
    import yaml  # type: ignore
    with open(cfg_path, "r", encoding="utf-8") as fh:
        cfg = yaml.safe_load(fh)
except ModuleNotFoundError:
    cfg = parse_yaml_fallback(cfg_path)

with open(plan_path, "r", encoding="utf-8") as fh:
    plan = json.load(fh)

matrix = plan.get("matrix") or []
expanded_lanes = []
used_slugs = set()

def reserve_slug(preferred):
    slug = preferred
    n = 2
    while slug in used_slugs:
        slug = f"{preferred}-{n}"
        n += 1
    used_slugs.add(slug)
    return slug

for lane_idx, lane in enumerate(matrix):
    lane_name = str(lane.get("lane") or f"lane-{lane_idx}")
    lane_slug = str(lane.get("lane_slug") or lane_name).replace("/", "-").replace(" ", "-")
    raw_segs = lane.get("segments_json", "[]")
    entries = json.loads(raw_segs) if isinstance(raw_segs, str) else (raw_segs or [])
    resolved = []
    for entry in entries:
        seg_name = str(entry["segment"])
        seg_cfg = (cfg.get("segments") or {}).get(seg_name)
        if not seg_cfg:
            raise SystemExit(f"segment {seg_name!r} not found in {cfg_path}")
        cmds = seg_cfg.get("commands") or {}
        kind = str(entry.get("kind") or seg_cfg.get("kind", "infra"))
        item = {
            "segment": seg_name,
            "kind": kind,
            "shard": int(entry.get("shard", 1)),
            "total_shards": int(entry.get("total_shards", 1)),
        }
        for ph in ("lint", "unit", "contract"):
            val = str(cmds.get(ph, "")).strip()
            if not val:
                raise SystemExit(f"segment {seg_name!r} missing commands.{ph}")
            item[ph] = val
        resolved.append(item)

    if unpack_lanes and len(resolved) > 1:
        # Unpack any multi-segment lane into independent concurrent lanes so zero segments wait
        # sequentially behind another segment when 32 vCPUs are available (CR-025).
        for it in resolved:
            if it["total_shards"] > 1:
                it_name = f"{it['segment']} ({it['shard']}/{it['total_shards']})"
            else:
                it_name = str(it["segment"])
            it_slug = re.sub(r"[^a-z0-9]+", "-", it_name.lower()).strip("-") or "lane"
            expanded_lanes.append((it_name, reserve_slug(it_slug), [it]))
    else:
        # Legacy mode (CLOUDBUILD_UNPACK_LANES=0): split combined Go lanes containing `go-cloud`
        # plus other segment(s) into two parallel lanes (`go-cloud` and sibling `go`).
        go_cloud_items = [it for it in resolved if it["segment"] == "go-cloud"]
        other_items = [it for it in resolved if it["segment"] != "go-cloud"]
        if go_cloud_items and other_items:
            sibling_name = lane_name if lane_slug != "go-cloud" else "go"
            sibling_slug = lane_slug if lane_slug != "go-cloud" else "go"
            expanded_lanes.append(("go-cloud", reserve_slug("go-cloud"), go_cloud_items))
            expanded_lanes.append((sibling_name, reserve_slug(sibling_slug), other_items))
        else:
            expanded_lanes.append((lane_name, reserve_slug(lane_slug), resolved))

lanes_meta = []
for out_idx, (lane_name, lane_slug, resolved) in enumerate(expanded_lanes):
    kinds_set = {it["kind"] for it in resolved}
    lane_json = os.path.join(out_dir, f"{out_idx:02d}-{lane_slug}.json")
    with open(lane_json, "w", encoding="utf-8") as lfh:
        json.dump(resolved, lfh)
    lanes_meta.append((lane_name, lane_slug, lane_json, "," + ",".join(sorted(kinds_set)) + ",", lane_weight(kinds_set), kinds_set))

effective_concurrent = max(1, min(len(lanes_meta), max_parallel))

def is_client_lane(lane_slug, kinds_set):
    return lane_slug == "clients" or "flutter" in kinds_set or "node" in kinds_set

has_client_lane = any(is_client_lane(m[1], m[5]) for m in lanes_meta)
has_backend_lane = any(not is_client_lane(m[1], m[5]) for m in lanes_meta)
clients_split_enabled = (
    taskset_bin_ok
    and taskset_mode == "clients"
    and effective_concurrent > 1
    and total_cpus >= 16
    and has_client_lane
    and has_backend_lane
)
disjoint_pin_enabled = (
    taskset_bin_ok
    and taskset_mode == "1"
    and effective_concurrent > 1
    and total_cpus >= 16
    and len(lanes_meta) <= total_cpus
)

cpusets = []
core_counts = []
if clients_split_enabled:
    client_cpus = 8
    backend_cpus = total_cpus - client_cpus
    backend_count = sum(1 for m in lanes_meta if not is_client_lane(m[1], m[5]))
    backend_other_cpus = max(2, backend_cpus // max(1, backend_count))
    for _lane_name, lane_slug, _lane_json, _kinds_csv, _weight, kinds_set in lanes_meta:
        if is_client_lane(lane_slug, kinds_set):
            cpusets.append(f"0-{client_cpus - 1}")
            core_counts.append(client_cpus)
        else:
            cpusets.append(f"{client_cpus}-{total_cpus - 1}")
            core_counts.append(min(backend_cpus, 12) if "go" in kinds_set else backend_other_cpus)
elif disjoint_pin_enabled:
    core_counts = partition_cores([m[4] for m in lanes_meta], total_cpus)
    cursor = 0
    for ncpus in core_counts:
        start_c = cursor
        end_c = cursor + ncpus - 1
        cpusets.append(f"{start_c}-{end_c}" if end_c > start_c else f"{start_c}")
        cursor = end_c + 1
else:
    if effective_concurrent <= 1:
        cores_per_lane = total_cpus
    else:
        cores_per_lane = min(total_cpus, max(2, total_cpus // effective_concurrent))
    for _m in lanes_meta:
        cpusets.append("-")
        core_counts.append(cores_per_lane)

with open(idx_path, "w", encoding="utf-8") as idx_fh:
    for (lane_name, lane_slug, lane_json, kinds_csv, _weight, _kinds_set), ncpus, cpuset in zip(lanes_meta, core_counts, cpusets):
        idx_fh.write(f"{lane_name}\t{lane_slug}\t{lane_json}\t{kinds_csv}\t{ncpus}\t{cpuset}\n")
PYEOF

RESOLVED_LANE_COUNT="$(wc -l < "$LANES_INDEX_TSV" | tr -d '[:space:]')"
CONCURRENT_LANES="${RESOLVED_LANE_COUNT:-1}"
if [ "$CONCURRENT_LANES" -gt "$MAX_PARALLEL" ]; then
  CONCURRENT_LANES="$MAX_PARALLEL"
fi
if [ "$CONCURRENT_LANES" -lt 1 ]; then
  CONCURRENT_LANES=1
fi
export HUGO_CLOUDBUILD_ACTIVE_LANES="$CONCURRENT_LANES"
TASKSET_AVAILABLE=0
if awk -F'\t' '$6 != "-" && $6 != "" { found=1; exit } END { exit (found ? 0 : 1) }' "$LANES_INDEX_TSV" 2>/dev/null; then
  TASKSET_AVAILABLE=1
fi
USE_NICE_FOR_HEAVY=0
if [ "$CONCURRENT_LANES" -gt 1 ] && [ "$NEED_FLUTTER" -eq 1 ] && [ "$TASKSET_AVAILABLE" -eq 0 ] && command -v nice >/dev/null 2>&1 && nice -n 5 true 2>/dev/null; then
  USE_NICE_FOR_HEAVY=1
fi

# Isolate each parallel lane in its own lightweight git workspace under $WORK_TMP/lane-ws/<slug>
# so concurrent lanes (e.g. flutter test writing packages/*/build, pnpm writing node_modules,
# openapi creating worktrees, and infra running cloudbuild-run.sh tar) never collide on /workspace.
LANE_WS_MAP_TSV="${WORK_TMP}/lanes-ws.tsv"
: > "$LANE_WS_MAP_TSV"
: > "${WORK_TMP}/worktrees.list"

ISOLATE_LANES=0
if [ "$CONCURRENT_LANES" -gt 1 ] \
  && command -v git >/dev/null 2>&1 \
  && git -C "$REPO_ROOT" rev-parse --verify --quiet HEAD >/dev/null 2>&1 \
  && [ -z "$(git -C "$REPO_ROOT" status --porcelain 2>/dev/null || true)" ]; then
  ISOLATE_LANES=1
  mkdir -p "${WORK_TMP}/lane-ws"
fi

BASE_REF_SHA=""
HEAD_SHA=""
if [ "$ISOLATE_LANES" -eq 1 ]; then
  HEAD_SHA="$(git -C "$REPO_ROOT" rev-parse --verify --quiet HEAD 2>/dev/null || true)"
  if [[ "${HUGO_CI_BASE_REF:-}" == origin/* ]]; then
    BASE_REF_SHA="$(git -C "$REPO_ROOT" rev-parse --verify --quiet "${HUGO_CI_BASE_REF}^{commit}" 2>/dev/null || true)"
  fi
fi

# Prepare isolated lane workspaces: infra `git clone --local --no-hardlinks` jobs run concurrently
# (read-only against $REPO_ROOT/.git) while `git worktree add` runs sequentially to avoid `.git/worktrees`
# lock contention, cutting 16-lane workspace setup latency cleanly.
ws_prep_pids=()
ws_safe_dirs=()
while IFS=$'\t' read -r lname lslug ljson lkinds lcpus lcpuset; do
  [ -n "$lslug" ] || continue
  lws="$REPO_ROOT"
  if [ "$ISOLATE_LANES" -eq 1 ]; then
    lws="${WORK_TMP}/lane-ws/${lslug}"
    if [[ "$lkinds" == *",infra,"* ]]; then
      (
        # infra runs cloudbuild_ci_test.sh which inspects a real .git/ directory (not a linked-worktree .git file).
        # Use --no-hardlinks because Cloud Build mounts /workspace and /tmp on separate filesystems (EXDEV).
        git clone --quiet --local --no-hardlinks --no-checkout "$REPO_ROOT" "$lws"
        if [ -n "$HEAD_SHA" ] && ! git -C "$lws" rev-parse --verify --quiet "${HEAD_SHA}^{commit}" >/dev/null 2>&1; then
          git -C "$lws" fetch --quiet --no-tags "$REPO_ROOT" "$HEAD_SHA"
        fi
        git -C "$lws" checkout --quiet --detach "${HEAD_SHA:-HEAD}"
        if [ -n "$BASE_REF_SHA" ]; then
          git -C "$lws" update-ref "refs/remotes/${HUGO_CI_BASE_REF}" "$BASE_REF_SHA" 2>/dev/null || true
        fi
      ) &
      ws_prep_pids+=($!)
    else
      git -C "$REPO_ROOT" worktree add --quiet --detach "$lws" "${HEAD_SHA:-HEAD}"
      printf '%s\n' "$lws" >> "${WORK_TMP}/worktrees.list"
    fi
    ws_safe_dirs+=("$lws")
  fi
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$lname" "$lslug" "$ljson" "$lkinds" "$lcpus" "$lcpuset" "$lws" >> "$LANE_WS_MAP_TSV"
done < "$LANES_INDEX_TSV"

for pid in "${ws_prep_pids[@]+"${ws_prep_pids[@]}"}"; do
  wait "$pid"
done
if [ "${HUGO_CLOUDBUILD:-0}" = "1" ]; then
  for _sdir in "${ws_safe_dirs[@]+"${ws_safe_dirs[@]}"}"; do
    git config --global --add safe.directory "$_sdir" 2>/dev/null || true
  done
fi

# Pre-warm shared dependency caches (GOMODCACHE + per-node-lane node_modules backed by PNPM_STORE_DIR)
# in parallel before fanning out lanes, keeping $REPO_ROOT 100% clean.
if [ "$SKIP_TOOL_SETUP" != "1" ]; then
  prewarm_pids=()
  if [ "$NEED_GO" -eq 1 ] && [ -f "${REPO_ROOT}/go.mod" ]; then
    ( cd "$REPO_ROOT" && go mod download ) &
    prewarm_pids+=($!)
  fi
  while IFS=$'\t' read -r _lname _lslug _ljson lkinds _lcpus _lcpuset lws; do
    if [[ "$lkinds" == *",node,"* ]] && [ -f "${lws}/pnpm-workspace.yaml" ] && [ ! -f "${lws}/node_modules/.modules.yaml" ]; then
      ( cd "$lws" && pnpm install --frozen-lockfile --prefer-offline ) &
      prewarm_pids+=($!)
    fi
  done < "$LANE_WS_MAP_TSV"
  for pid in "${prewarm_pids[@]+"${prewarm_pids[@]}"}"; do
    wait "$pid"
  done
fi

run_lane() {
  local lane_name="$1"
  local lane_slug="$2"
  local lane_json="$3"
  local lane_cpus="$4"
  local lane_cpuset="$5"
  local lane_ws="$6"
  local lane_dir="${OUT_DIR}/lanes/${lane_slug}"
  local lane_log="${OUT_DIR}/logs/${lane_slug}.log"
  local results_tsv="${lane_dir}/results.tsv"
  mkdir -p "$lane_dir"
  : > "$results_tsv"
  : > "$lane_log"

  cd "$lane_ws"
  local pinned_label="all"
  if [ "$lane_cpuset" != "-" ] && [ "$TOTAL_CPUS" -le "$REAL_CPUS" ] && command -v taskset >/dev/null 2>&1; then
    if taskset -pc "$lane_cpuset" "$BASHPID" >/dev/null 2>&1; then
      pinned_label="$lane_cpuset"
    fi
  fi

  local seg_count ws_mode="shared"
  [ "$lane_ws" != "$REPO_ROOT" ] && ws_mode="isolated"
  seg_count="$(python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1]))))' "$lane_json")"
  printf '[cloudbuild-worker] START lane=%s (entries=%s cpus=%s gomaxprocs=%s ws=%s)\n' \
    "$lane_slug" "$seg_count" "$pinned_label" "$lane_cpus" "$ws_mode"

  local lane_rc=0 idx
  for idx in $(seq 0 $((seg_count - 1))); do
    local seg seg_kind seg_shard seg_total cmd_lint cmd_unit cmd_contract
    IFS=$'\t' read -r seg seg_kind seg_shard seg_total cmd_lint cmd_unit cmd_contract < <(
      python3 - "$lane_json" "$idx" <<'PYEOF'
import json, sys
item = json.load(open(sys.argv[1], encoding="utf-8"))[int(sys.argv[2])]
fields = [
    item["segment"],
    item["kind"],
    str(item["shard"]),
    str(item["total_shards"]),
    item["lint"],
    item["unit"],
    item["contract"],
]
print("\t".join(f.replace("\t", " ").replace("\n", " ") for f in fields))
PYEOF
    )

    local seg_t0 seg_elapsed seg_rc=0
    seg_t0="$(date +%s)"
    printf '[cloudbuild-worker]   lane=%s running %s (kind=%s shard=%s/%s)\n' \
      "$lane_slug" "$seg" "$seg_kind" "$seg_shard" "$seg_total"
    # Never place `( run_one_segment ... )` on the left of `||`: Bash disables `set -e` inside the
    # entire subshell/function tree when a list is evaluated for `||`/`&&`/`if`.
    set +e
    (
      set -euo pipefail
      export HUGO_CLOUDBUILD_ACTIVE_LANES="${CONCURRENT_LANES:-1}"
      export GOMAXPROCS="${lane_cpus}"
      export UV_THREADPOOL_SIZE="${lane_cpus}"
      if [ "${CONCURRENT_LANES:-1}" -gt 1 ] && [ "${USE_NICE_FOR_HEAVY:-0}" -eq 1 ] && [ "$seg_kind" != "flutter" ]; then
        export HUGO_NICE_HEAVY="1"
      else
        unset HUGO_NICE_HEAVY
      fi
      run_one_segment "$lane_dir" "$seg" "$seg_kind" "$seg_shard" "$seg_total" "$cmd_lint" "$cmd_unit" "$cmd_contract"
    ) >> "$lane_log" 2>&1
    seg_rc=$?
    set -e
    seg_elapsed=$(( $(date +%s) - seg_t0 ))
    printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' \
      "$lane_name" "$seg" "$seg_kind" "$seg_shard" "$seg_total" "$seg_rc" "$seg_elapsed" >> "$results_tsv"
    if [ "$seg_rc" -eq 0 ]; then
      printf '[cloudbuild-worker]   lane=%s PASS %s (%s/%s) in %ss\n' \
        "$lane_slug" "$seg" "$seg_shard" "$seg_total" "$seg_elapsed"
    else
      lane_rc="$seg_rc"
      printf '[cloudbuild-worker]   lane=%s FAIL %s (%s/%s) exit=%s in %ss\n' \
        "$lane_slug" "$seg" "$seg_shard" "$seg_total" "$seg_rc" "$seg_elapsed"
    fi
  done

  printf '%s\n' "$lane_rc" > "${lane_dir}/exit_code"
  return "$lane_rc"
}

# 4. Launch all planned lanes in bounded waves of MAX_PARALLEL across their isolated workspaces.
printf '[cloudbuild-worker] cpu_budget total_cpus=%s max_parallel=%s resolved_lanes=%s concurrent_lanes=%s taskset=%s taskset_mode=%s isolate_lanes=%s nice_heavy=%s active_lanes=%s\n' \
  "$TOTAL_CPUS" "$MAX_PARALLEL" "${RESOLVED_LANE_COUNT:-1}" "$CONCURRENT_LANES" "$TASKSET_AVAILABLE" "$CLOUDBUILD_TASKSET" "$ISOLATE_LANES" "$USE_NICE_FOR_HEAVY" "$HUGO_CLOUDBUILD_ACTIVE_LANES"

LANE_NAMES=()
LANE_SLUGS=()
LANE_PIDS=()
ACTIVE_PIDS=()
TOTAL_START="$(date +%s)"

while IFS=$'\t' read -r lname lslug ljson _lkinds lcpus lcpuset lws; do
  [ -n "$lslug" ] || continue
  while [ "${#ACTIVE_PIDS[@]}" -ge "$MAX_PARALLEL" ]; do
    next_active=()
    for apid in "${ACTIVE_PIDS[@]}"; do
      if kill -0 "$apid" 2>/dev/null; then
        next_active+=("$apid")
      fi
    done
    ACTIVE_PIDS=("${next_active[@]+"${next_active[@]}"}")
    [ "${#ACTIVE_PIDS[@]}" -ge "$MAX_PARALLEL" ] && sleep 0.2
  done

  run_lane "$lname" "$lslug" "$ljson" "$lcpus" "$lcpuset" "$lws" &
  lpid=$!
  LANE_NAMES+=("$lname")
  LANE_SLUGS+=("$lslug")
  LANE_PIDS+=("$lpid")
  ACTIVE_PIDS+=("$lpid")
done < "$LANE_WS_MAP_TSV"

OVERALL_RC=0
FAILED_SLUGS=()
for i in "${!LANE_PIDS[@]}"; do
  lrc=0
  set +e
  wait "${LANE_PIDS[$i]}"
  lrc=$?
  set -e
  if [ "$lrc" -ne 0 ]; then
    OVERALL_RC=1
    FAILED_SLUGS+=("${LANE_SLUGS[$i]}")
  fi
done

TOTAL_ELAPSED=$(( $(date +%s) - TOTAL_START ))

# 5. Generate summary.md and summary.json from all lane results.
python3 - "$OUT_DIR" "$PLAN_JSON_PATH" "$OVERALL_RC" "$TOTAL_ELAPSED" <<'PYEOF'
import glob, json, os, sys

out_dir, plan_path, overall_rc, total_elapsed = sys.argv[1], sys.argv[2], int(sys.argv[3]), int(sys.argv[4])
plan = json.load(open(plan_path, encoding="utf-8"))

segments = []
for tsv in sorted(glob.glob(os.path.join(out_dir, "lanes", "*", "results.tsv"))):
    with open(tsv, "r", encoding="utf-8") as fh:
        for line in fh:
            parts = line.rstrip("\n").split("\t")
            if len(parts) == 7:
                segments.append({
                    "lane": parts[0],
                    "segment": parts[1],
                    "kind": parts[2],
                    "shard": int(parts[3]),
                    "total_shards": int(parts[4]),
                    "exit_code": int(parts[5]),
                    "elapsed_seconds": int(parts[6]),
                    "status": "PASS" if int(parts[5]) == 0 else f"FAIL (exit {parts[5]})",
                })

summary = {
    "version": plan.get("version", ""),
    "run_key": plan.get("run_key", ""),
    "project_id": plan.get("project_id", ""),
    "region": plan.get("region", ""),
    "overall_rc": overall_rc,
    "status": "PASS" if overall_rc == 0 else "FAIL",
    "elapsed_seconds": total_elapsed,
    "segments": segments,
}

with open(os.path.join(out_dir, "summary.json"), "w", encoding="utf-8") as fh:
    json.dump(summary, fh, indent=2)
    fh.write("\n")

lines = [
    f"### Google Cloud Build CI Lanes (`{summary['version'] or 'unknown'}`)",
    "",
    f"- Status: **{summary['status']}** (`{total_elapsed}s`, project `{summary['project_id'] or 'unknown'}`, region `{summary['region'] or 'unknown'}`)",
    f"- Run key: `{summary['run_key'] or 'local'}`",
    "",
    "| Lane | Segment | Kind | Shard | Result | Duration |",
    "| --- | --- | --- | --- | --- | --- |",
]
for s in segments:
    lines.append(
        f"| `{s['lane']}` | `{s['segment']}` | `{s['kind']}` | {s['shard']}/{s['total_shards']} | {s['status']} | {s['elapsed_seconds']}s |"
    )

with open(os.path.join(out_dir, "summary.md"), "w", encoding="utf-8") as fh:
    fh.write("\n".join(lines) + "\n")
PYEOF

# Print failing lane logs cleanly so errors are immediately readable in Cloud Build & GitHub logs.
if [ "${#FAILED_SLUGS[@]}" -gt 0 ]; then
  for slug in "${FAILED_SLUGS[@]}"; do
    printf '\n==================== FAILED LANE LOG: %s ====================\n' "$slug"
    cat "${OUT_DIR}/logs/${slug}.log"
    printf '==================== END FAILED LANE LOG: %s ====================\n\n' "$slug"
  done
fi

cat "${OUT_DIR}/summary.md"

# 6. Persist warm caches to GCS (best-effort; never fail a green build on cache save error).
# Security/isolation rule: immutable versioned tool bundles always use --no-clobber; pull_request
# runs ONLY seed missing exact lock-hash dependency caches (--no-clobber) and NEVER overwrite
# shared mutable *-latest or go-build caches (only trusted refs refresh *-latest / go-build).
persist_caches() {
  local ext
  ext="$(archive_ext)"
  local save_pids=()

  # Always cache freshly downloaded immutable tool bundles (--no-clobber) even if a test failed.
  if [ "$TOOLS_GO_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-go" "${CACHE_DIR}/tools/go" "tools-go-${GO_VERSION}-v1.${ext}" &
    save_pids+=($!)
  fi
  if [ "$TOOLS_NODE_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-node" "${CACHE_DIR}/tools/node" "tools-node-${NODE_MAJOR}-pnpm-${PNPM_VERSION}-v1.${ext}" &
    save_pids+=($!)
  fi
  if [ "$TOOLS_INFRA_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-infra" "${CACHE_DIR}/tools/infra" \
      "tools-infra-v1-tf${TERRAFORM_VERSION}-tflint${TFLINT_VERSION}-helm${HELM_VERSION}-kc${KUBECONFORM_VERSION}.${ext}" &
    save_pids+=($!)
  fi
  if [ "$TOOLS_OPENAPI_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-openapi" "${CACHE_DIR}/tools/openapi" \
      "tools-openapi-v2-oapi2.9.0-oas1.43.0-red2.90.0-ts7.13.0-gen7.28.0.${ext}" &
    save_pids+=($!)
  fi
  if [ "$TOOLS_FLUTTER_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-flutter" "${CACHE_DIR}/tools/flutter" "tools-flutter-stable-v1.${ext}" &
    save_pids+=($!)
  fi

  # Save dependency/build caches only on green runs when SAVE_CACHE=true.
  if [ "$OVERALL_RC" -eq 0 ] && [ "$SAVE_CACHE" = "true" ]; then
    if [ "${CI_EVENT_NAME:-pull_request}" = "pull_request" ]; then
      # Green same-repo PR runs only populate absent immutable lock-hash / base-SHA caches
      # (--no-clobber); never overwrite existing caches and never touch shared mutable *-latest.
      if [ "$NEED_GO" -eq 1 ]; then
        if [ "$GO_SUM_HASH" != "none" ]; then
          save_gcs_cache --no-clobber "go-mod" "$GOMODCACHE" "go-mod-v1-${GO_SUM_HASH}.${ext}" &
          save_pids+=($!)
        fi
        local pr_go_build_keys=()
        if [ "${BASE_SHORT_SHA:-none}" != "none" ]; then
          pr_go_build_keys+=("go-build-v1-base-${BASE_SHORT_SHA}.${ext}")
        fi
        if [ "$GO_SUM_HASH" != "none" ]; then
          pr_go_build_keys+=("go-build-v1-${GO_SUM_HASH}.${ext}")
        fi
        if [ "${#pr_go_build_keys[@]}" -gt 0 ]; then
          save_gcs_cache --no-clobber "go-build" "$GOCACHE" "${pr_go_build_keys[@]}" &
          save_pids+=($!)
        fi
      fi
      if [ "$NEED_PNPM" -eq 1 ] && [ "$PNPM_LOCK_HASH" != "none" ]; then
        save_gcs_cache --no-clobber "pnpm-store" "$PNPM_STORE_DIR" "pnpm-store-v1-${PNPM_LOCK_HASH}.${ext}" &
        save_pids+=($!)
      fi
      if [ "$NEED_INFRA" -eq 1 ] && [ "${BASE_SHORT_SHA:-none}" != "none" ]; then
        save_gcs_cache --no-clobber "tf-plugins" "$TF_PLUGIN_CACHE_DIR" "tf-plugins-v1-base-${BASE_SHORT_SHA}.${ext}" &
        save_pids+=($!)
      fi
      if [ "$NEED_FLUTTER" -eq 1 ] && [ "$PUBSPEC_HASH" != "none" ]; then
        save_gcs_cache --no-clobber "pub-cache" "$PUB_CACHE" "pub-cache-v1-${PUBSPEC_HASH}.${ext}" &
        save_pids+=($!)
      fi
    else
      # Trusted refs (merge_group, push, workflow_dispatch) refresh base-SHA, hash-scoped, and *-latest caches.
      if [ "$NEED_GO" -eq 1 ]; then
        if [ "$GO_SUM_HASH" != "none" ]; then
          save_gcs_cache --no-clobber "go-mod-hash" "$GOMODCACHE" "go-mod-v1-${GO_SUM_HASH}.${ext}" &
          save_pids+=($!)
        fi
        save_gcs_cache "go-mod-latest" "$GOMODCACHE" "go-mod-v1-latest.${ext}" &
        save_pids+=($!)
        local trusted_go_build_keys=()
        if [ "${BASE_SHORT_SHA:-none}" != "none" ]; then
          trusted_go_build_keys+=("go-build-v1-base-${BASE_SHORT_SHA}.${ext}")
        fi
        if [ "$GO_SUM_HASH" != "none" ]; then
          trusted_go_build_keys+=("go-build-v1-${GO_SUM_HASH}.${ext}")
        fi
        trusted_go_build_keys+=("go-build-v1-latest.${ext}")
        save_gcs_cache "go-build" "$GOCACHE" "${trusted_go_build_keys[@]}" &
        save_pids+=($!)
      fi
      if [ "$NEED_PNPM" -eq 1 ]; then
        if [ "$PNPM_LOCK_HASH" != "none" ]; then
          save_gcs_cache --no-clobber "pnpm-store-hash" "$PNPM_STORE_DIR" "pnpm-store-v1-${PNPM_LOCK_HASH}.${ext}" &
          save_pids+=($!)
        fi
        save_gcs_cache "pnpm-store-latest" "$PNPM_STORE_DIR" "pnpm-store-v1-latest.${ext}" &
        save_pids+=($!)
      fi
      if [ "$NEED_INFRA" -eq 1 ]; then
        local trusted_tf_keys=()
        if [ "${BASE_SHORT_SHA:-none}" != "none" ]; then
          trusted_tf_keys+=("tf-plugins-v1-base-${BASE_SHORT_SHA}.${ext}")
        fi
        trusted_tf_keys+=("tf-plugins-v1-latest.${ext}")
        save_gcs_cache "tf-plugins" "$TF_PLUGIN_CACHE_DIR" "${trusted_tf_keys[@]}" &
        save_pids+=($!)
      fi
      if [ "$NEED_FLUTTER" -eq 1 ]; then
        if [ "$PUBSPEC_HASH" != "none" ]; then
          save_gcs_cache --no-clobber "pub-cache-hash" "$PUB_CACHE" "pub-cache-v1-${PUBSPEC_HASH}.${ext}" &
          save_pids+=($!)
        fi
        save_gcs_cache "pub-cache-latest" "$PUB_CACHE" "pub-cache-v1-latest.${ext}" &
        save_pids+=($!)
      fi
    fi
  fi

  local pid
  for pid in "${save_pids[@]+"${save_pids[@]}"}"; do
    wait "$pid" || true
  done
}

if [ "$SKIP_TOOL_SETUP" != "1" ] && [ -n "${CACHE_PREFIX:-}" ]; then
  persist_caches
fi

upload_artifacts
exit "$OVERALL_RC"
