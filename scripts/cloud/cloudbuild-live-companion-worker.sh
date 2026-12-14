#!/usr/bin/env bash
# Worker executed inside Google Cloud Build (E2_HIGHCPU_32) for repeatable
# 0- LIVE Companion E2E verification (CR-039, CR-041).
#
# Restores warm GCS caches (Go 1.26.12, Node 22 + pnpm 10, Playwright Chromium),
# stamps real `bin/hugod` and `bin/hugo` binaries via `scripts/buildinfo.sh --ldflags`,
# runs `scripts/verify-live-companion-e2e.sh` against HUGO_BASE_URL with
# HUGO_VERIFY_GCP_LOGS=1, and always archives `artifacts/live-companion-e2e/` to
# CLOUDBUILD_ARTIFACTS_URI on exit (pass or fail).
set -euo pipefail

GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
REPO_ROOT="$(pwd -P)"
ARTIFACTS_DIR="${HUGO_E2E_ARTIFACTS_DIR:-${REPO_ROOT}/artifacts/live-companion-e2e}"
ARTIFACTS_URI="${CLOUDBUILD_ARTIFACTS_URI:-}"
CACHE_PREFIX="${CLOUDBUILD_CACHE_PREFIX:-}"
CACHE_DIR="${CLOUDBUILD_CACHE_DIR:-/cache}"
SKIP_TOOL_SETUP="${CLOUDBUILD_SKIP_TOOL_SETUP:-0}"
SAVE_CACHE="${CLOUDBUILD_SAVE_CACHE:-true}"

GO_VERSION="${HUGO_GO_VERSION:-1.26.12}"
NODE_MAJOR="${HUGO_NODE_MAJOR:-22}"
PNPM_VERSION="${HUGO_PNPM_VERSION:-10}"

WORK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/hugo-cb-live-e2e.XXXXXX")"
mkdir -p "$ARTIFACTS_DIR"

ARTIFACTS_UPLOADED=0
upload_artifacts() {
  if [ "$ARTIFACTS_UPLOADED" -eq 1 ]; then
    return 0
  fi
  ARTIFACTS_UPLOADED=1
  if [ -z "${ARTIFACTS_URI:-}" ] || [ ! -d "$ARTIFACTS_DIR" ]; then
    return 0
  fi
  local uri="${ARTIFACTS_URI%/}"
  if [ -n "$(ls -A "$ARTIFACTS_DIR" 2>/dev/null || true)" ]; then
    "$GCLOUD_BIN" storage cp --recursive --quiet "${ARTIFACTS_DIR}/." "${uri}/" >/dev/null 2>&1 || true
  fi
}

cleanup() {
  local rc=$?
  upload_artifacts || true
  rm -rf "$WORK_TMP"
  return "$rc"
}
trap cleanup EXIT

if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] && command -v git >/dev/null 2>&1; then
  git config --global --add safe.directory "$REPO_ROOT" 2>/dev/null || true
  git config --global --add safe.directory '*' 2>/dev/null || true
fi

resolve_python() {
  if command -v python3 >/dev/null 2>&1; then
    command -v python3
    return 0
  fi
  local cand
  for cand in /usr/lib/google-cloud-sdk/platform/bundledpythonunix/bin/python3 /usr/bin/python3; do
    if [ -x "$cand" ]; then
      printf '%s\n' "$cand"
      return 0
    fi
  done
  return 1
}

hash_files_short() {
  local py
  py="$(resolve_python)"
  "$py" - "$@" <<'PYEOF'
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
    tmp_arc="${WORK_TMP}/restore-${label}-$(basename "$key")"
    mkdir -p "$(dirname "$dst")"
    stage_dst="${dst}.extract-${BASHPID:-$$}"
    rm -rf "$stage_dst"
    if "$GCLOUD_BIN" storage cp --quiet "${prefix}/${key}" "$tmp_arc" >/dev/null 2>&1; then
      if extract_archive "$tmp_arc" "$stage_dst" >/dev/null 2>&1; then
        rm -rf "$dst"
        mv "$stage_dst" "$dst"
        rm -f "$tmp_arc"
        printf '[live-companion-worker:cache] HIT %s (%s)\n' "$label" "$key"
        return 0
      fi
      rm -rf "$tmp_arc" "$stage_dst"
    fi
  done
  printf '[live-companion-worker:cache] MISS %s\n' "$label"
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
  [ -n "$(ls -A "$src" 2>/dev/null || true)" ] || return 0
  local prefix="${CACHE_PREFIX%/}"
  local targets=() key
  for key in "$@"; do
    if [ "$no_clobber" -eq 1 ] && "$GCLOUD_BIN" storage ls "${prefix}/${key}" >/dev/null 2>&1; then
      continue
    fi
    targets+=("$key")
  done
  [ "${#targets[@]}" -gt 0 ] || return 0
  local ext tmp_arc
  ext="$(archive_ext)"
  tmp_arc="${WORK_TMP}/save-${label}.${ext}"
  if create_archive "$src" "$tmp_arc" >/dev/null 2>&1; then
    local cp_flags=(--quiet)
    [ "$no_clobber" -eq 1 ] && cp_flags+=(--no-clobber)
    for key in "${targets[@]}"; do
      "$GCLOUD_BIN" storage cp "${cp_flags[@]}" "$tmp_arc" "${prefix}/${key}" >/dev/null 2>&1 || true
    done
    rm -f "$tmp_arc"
    printf '[live-companion-worker:cache] SAVED %s (%s)\n' "$label" "${targets[*]}"
  fi
}

TOOLS_GO_FRESH=0
TOOLS_NODE_FRESH=0
PW_BROWSERS_FRESH=0
GO_SUM_HASH="none"
PNPM_LOCK_HASH="none"

setup_toolchains() {
  if [ -z "${HOME:-}" ] || [ ! -d "${HOME}" ] || [ ! -w "${HOME}" ]; then
    export HOME="${WORK_TMP}/home"
    mkdir -p "$HOME"
  fi
  mkdir -p \
    "${CACHE_DIR}/tools" \
    "${CACHE_DIR}/go/pkg/mod" \
    "${CACHE_DIR}/go/build" \
    "${CACHE_DIR}/pnpm/store" \
    "${CACHE_DIR}/ms-playwright"

  export GOPATH="${CACHE_DIR}/go"
  export GOMODCACHE="${CACHE_DIR}/go/pkg/mod"
  export GOCACHE="${CACHE_DIR}/go/build"
  export PNPM_STORE_DIR="${CACHE_DIR}/pnpm/store"
  export npm_config_store_dir="${PNPM_STORE_DIR}"
  export PLAYWRIGHT_BROWSERS_PATH="${CACHE_DIR}/ms-playwright"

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
    command -v xz >/dev/null 2>&1 || apt_pkgs+=(xz-utils)
    command -v zstd >/dev/null 2>&1 || apt_pkgs+=(zstd)
    command -v openssl >/dev/null 2>&1 || apt_pkgs+=(openssl)
    python3 -c 'import yaml' >/dev/null 2>&1 || apt_pkgs+=(python3-yaml)
    if [ "${#apt_pkgs[@]}" -gt 0 ]; then
      printf '[live-companion-worker] installing OS packages: %s\n' "${apt_pkgs[*]}"
      DEBIAN_FRONTEND=noninteractive apt-get update -qq
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends "${apt_pkgs[@]}"
    fi
  fi

  if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] && command -v git >/dev/null 2>&1; then
    git config --global --add safe.directory "$REPO_ROOT" 2>/dev/null || true
    git config --global --add safe.directory '*' 2>/dev/null || true
  fi

  GO_SUM_HASH="$(hash_files_short go.sum)"
  PNPM_LOCK_HASH="$(hash_files_short pnpm-lock.yaml)"

  local ext
  ext="$(archive_ext)"

  local pids=()
  ( restore_gcs_cache "tools-go" "${CACHE_DIR}/tools/go" "tools-go-${GO_VERSION}-v1.${ext}" || true ) &
  pids+=($!)
  ( restore_gcs_cache "go-mod" "$GOMODCACHE" "go-mod-v1-${GO_SUM_HASH}.${ext}" "go-mod-v1-latest.${ext}" || true ) &
  pids+=($!)
  ( restore_gcs_cache "go-build" "$GOCACHE" "go-build-v1-${GO_SUM_HASH}.${ext}" "go-build-v1-latest.${ext}" || true ) &
  pids+=($!)
  ( restore_gcs_cache "tools-node" "${CACHE_DIR}/tools/node" "tools-node-${NODE_MAJOR}-pnpm-${PNPM_VERSION}-v1.${ext}" || true ) &
  pids+=($!)
  ( restore_gcs_cache "pnpm-store" "$PNPM_STORE_DIR" "pnpm-store-v1-${PNPM_LOCK_HASH}.${ext}" "pnpm-store-v1-latest.${ext}" || true ) &
  pids+=($!)
  local pw_hit_flag="${WORK_TMP}/pw-cache-hit"
  rm -f "$pw_hit_flag"
  if [ "$PNPM_LOCK_HASH" != "none" ]; then
    (
      if restore_gcs_cache "playwright-chromium" "$PLAYWRIGHT_BROWSERS_PATH" "playwright-chromium-v1-${PNPM_LOCK_HASH}.${ext}"; then
        touch "$pw_hit_flag"
      fi
    ) &
    pids+=($!)
  fi
  local pid
  for pid in "${pids[@]+"${pids[@]}"}"; do
    wait "$pid" || true
  done

  local install_pids=()
  if [ ! -x "${CACHE_DIR}/tools/go/bin/go" ]; then
    TOOLS_GO_FRESH=1
    (
      printf '[live-companion-worker] installing Go %s\n' "$GO_VERSION"
      rm -rf "${CACHE_DIR}/tools/go"
      mkdir -p "${CACHE_DIR}/tools"
      curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" -o "${WORK_TMP}/go.tar.gz"
      tar -xzf "${WORK_TMP}/go.tar.gz" -C "${CACHE_DIR}/tools"
      rm -f "${WORK_TMP}/go.tar.gz"
    ) &
    install_pids+=($!)
  fi

  if [ ! -x "${CACHE_DIR}/tools/node/bin/node" ] || [ ! -x "${CACHE_DIR}/tools/node/bin/pnpm" ]; then
    TOOLS_NODE_FRESH=1
    (
      printf '[live-companion-worker] installing Node %s + pnpm %s\n' "$NODE_MAJOR" "$PNPM_VERSION"
      rm -rf "${CACHE_DIR}/tools/node"
      mkdir -p "${CACHE_DIR}/tools/node"
      local node_tarball
      node_tarball="$(curl -fsSL "https://nodejs.org/dist/latest-v${NODE_MAJOR}.x/SHASUMS256.txt" | awk '/linux-x64\.tar\.xz$/ {print $2; exit}')"
      [ -n "$node_tarball" ] || { echo "failed to resolve Node ${NODE_MAJOR} tarball" >&2; exit 1; }
      curl -fsSL "https://nodejs.org/dist/latest-v${NODE_MAJOR}.x/${node_tarball}" -o "${WORK_TMP}/node.tar.xz"
      tar -xJf "${WORK_TMP}/node.tar.xz" --strip-components=1 -C "${CACHE_DIR}/tools/node"
      rm -f "${WORK_TMP}/node.tar.xz"
      PATH="${CACHE_DIR}/tools/node/bin:${PATH}" "${CACHE_DIR}/tools/node/bin/npm" install -g --no-audit --no-fund --prefix "${CACHE_DIR}/tools/node" "pnpm@${PNPM_VERSION}" >/dev/null
    ) &
    install_pids+=($!)
  fi

  for pid in "${install_pids[@]+"${install_pids[@]}"}"; do
    wait "$pid"
  done

  export GOROOT="${CACHE_DIR}/tools/go"
  export PATH="${CACHE_DIR}/tools/go/bin:${CACHE_DIR}/tools/node/bin:${PATH}"
  pnpm config set store-dir "$PNPM_STORE_DIR" >/dev/null 2>&1 || true

  printf '[live-companion-worker] installing JS workspace deps and Playwright Chromium\n'
  pnpm install --frozen-lockfile --prefer-offline
  pnpm --dir tests/playwright exec playwright install-deps chromium
  if [ ! -f "$pw_hit_flag" ] || [ -z "$(ls -A "$PLAYWRIGHT_BROWSERS_PATH" 2>/dev/null || true)" ]; then
    PW_BROWSERS_FRESH=1
    pnpm --dir tests/playwright exec playwright install chromium
  fi
  NODE_PATH="${REPO_ROOT}/tests/playwright/node_modules" node -e '
    const fs = require("fs");
    const { chromium } = require("@playwright/test");
    const p = chromium.executablePath();
    if (!p || !fs.existsSync(p)) {
      console.error("[live-companion-worker] ERROR: Playwright Chromium executable missing:", p);
      process.exit(1);
    }
    console.log("[live-companion-worker] verified Playwright Chromium:", p);
  '

  # Pre-flight verification that every required Live Companion E2E CLI is present on PATH.
  local req_tools=(gcloud python3 curl jq openssl git go node pnpm)
  local tool
  for tool in "${req_tools[@]}"; do
    if ! command -v "$tool" >/dev/null 2>&1; then
      printf '[live-companion-worker] ERROR: required CLI missing after setup: %s\n' "$tool" >&2
      exit 1
    fi
  done
  printf '[live-companion-worker] verified CLIs: %s\n' "${req_tools[*]}"
}

if [ "$SKIP_TOOL_SETUP" != "1" ]; then
  setup_toolchains
fi

# Verify exact 5-part stamped build version from preserved .git metadata.
eval "$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --env)"
printf '[live-companion-worker] version=%s base_url=%s project=%s env=%s verify_gcp_logs=%s\n' \
  "${VERSION}" "${HUGO_BASE_URL:-https://hugoai.smldev.net}" "${GCP_PROJECT_ID:-hugo-517401}" \
  "${HUGO_ENV:-dev}" "${HUGO_VERIFY_GCP_LOGS:-1}"
if [ -n "${EXPECTED_BUILD_VERSION:-}" ] && [ "${VERSION}" != "${EXPECTED_BUILD_VERSION}" ]; then
  printf '[live-companion-worker] WARN: stamped VERSION=%s differs from EXPECTED_BUILD_VERSION=%s\n' \
    "${VERSION}" "${EXPECTED_BUILD_VERSION}" >&2
fi

# Build version-stamped bin/hugod and bin/hugo binaries using 32 vCPUs.
mkdir -p "${REPO_ROOT}/bin"
BUILD_LDFLAGS="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --ldflags)"
printf '[live-companion-worker] building stamped bin/hugod and bin/hugo (%s)\n' "${VERSION}"
(
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w ${BUILD_LDFLAGS}" -o "${REPO_ROOT}/bin/hugod" ./cmd/hugod
) &
pid_hugod=$!
(
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w ${BUILD_LDFLAGS}" -o "${REPO_ROOT}/bin/hugo" ./cmd/hugo
) &
pid_hugo=$!
wait "$pid_hugod"
wait "$pid_hugo"

HUGOD_VER="$("${REPO_ROOT}/bin/hugod" --version 2>/dev/null | tr -d '\r\n' || true)"
printf '[live-companion-worker] built bin/hugod --version => %s\n' "${HUGOD_VER}"

# Execute the 5-stage live companion E2E suite.
E2E_RC=0
set +e
HUGO_CLOUDBUILD=1 \
HUGO_GCP_PROJECT="${GCP_PROJECT_ID:-hugo-517401}" \
HUGO_ENV="${HUGO_ENV:-dev}" \
HUGO_BASE_URL="${HUGO_BASE_URL:-https://hugoai.smldev.net}" \
HUGO_VERIFY_GCP_LOGS="${HUGO_VERIFY_GCP_LOGS:-1}" \
HUGO_HUGOD_BIN="${REPO_ROOT}/bin/hugod" \
HUGO_CLI_BIN="${REPO_ROOT}/bin/hugo" \
HUGO_E2E_ARTIFACTS_DIR="${ARTIFACTS_DIR}" \
  bash "${REPO_ROOT}/scripts/verify-live-companion-e2e.sh"
E2E_RC=$?
set -e

# Render concise Markdown summary alongside summary.json.
if [ -f "${ARTIFACTS_DIR}/summary.json" ]; then
  python3 - "${ARTIFACTS_DIR}/summary.json" "${ARTIFACTS_DIR}/summary.md" "${E2E_RC}" <<'PYEOF'
import json, sys
s = json.load(open(sys.argv[1], encoding="utf-8"))
rc = int(sys.argv[3])
checks = s.get("checks") or {}
device_id = s.get("companion_device_id") or ""
gcp_status = s.get("gcp_logs_status")
if not gcp_status:
    gcp_status = str(checks.get("gcp_logs_clean", "unknown"))
comp_clean = checks.get("companion_logs_clean", "unknown")
lines = [
    f"### 0- LIVE Companion E2E (`{s.get('version', 'unknown')}`)",
    "",
    f"- Status: **{'PASS' if rc == 0 else f'FAIL (exit {rc})'}**",
    f"- Base URL: `{s.get('base_url', '')}`",
    f"- User: `{s.get('user_email', '')}` | Companion: `{s.get('companion_name', '')}` (`{device_id}`)",
    f"- GCP clean logs: `{gcp_status}` | Companion clean logs: `{comp_clean}`",
    f"- Duration: `{s.get('duration_ms', 0)}ms`",
]
with open(sys.argv[2], "w", encoding="utf-8") as fh:
    fh.write("\n".join(lines) + "\n")
PYEOF
  cat "${ARTIFACTS_DIR}/summary.md"
fi

# Persist fresh immutable tool/browser caches back to GCS (--no-clobber).
if [ "$SKIP_TOOL_SETUP" != "1" ] && [ -n "${CACHE_PREFIX:-}" ] && [ "$SAVE_CACHE" = "true" ]; then
  ext="$(archive_ext)"
  save_pids=()
  if [ "$TOOLS_GO_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-go" "${CACHE_DIR}/tools/go" "tools-go-${GO_VERSION}-v1.${ext}" &
    save_pids+=($!)
  fi
  if [ "$TOOLS_NODE_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-node" "${CACHE_DIR}/tools/node" "tools-node-${NODE_MAJOR}-pnpm-${PNPM_VERSION}-v1.${ext}" &
    save_pids+=($!)
  fi
  if [ "$PW_BROWSERS_FRESH" -eq 1 ] && [ "$PNPM_LOCK_HASH" != "none" ]; then
    save_gcs_cache --no-clobber "playwright-chromium" "$PLAYWRIGHT_BROWSERS_PATH" \
      "playwright-chromium-v1-${PNPM_LOCK_HASH}.${ext}" &
    save_pids+=($!)
  fi
  for pid in "${save_pids[@]+"${save_pids[@]}"}"; do
    wait "$pid" || true
  done
fi

upload_artifacts
exit "$E2E_RC"
