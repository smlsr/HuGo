#!/usr/bin/env bash
# Worker executed inside Google Cloud Build (E2_HIGHCPU_32) for turnkey GCP `dev`
# deploy + live public Playwright + post-deploy 0- LIVE Companion E2E (CR-021, CR-041).
#
# Preserves `.git` version metadata so `scripts/buildinfo.sh` stamps exact 5-part
# release versions (`0.1.0.<n>.<sha>`), runs bounded parallel Docker Buildx builds
# across 32 vCPUs with sequential Cosign signing + Terraform/Helm/seed/ready/public
# Playwright (`scripts/cloud/dev-deploy.sh`), then automatically runs
# `scripts/verify-live-companion-e2e.sh` against `https://${SITE_DOMAIN}` when
# `RUN_LIVE_COMPANION_E2E=1` (default on), and archives all release/Playwright/Companion
# artifacts to `CLOUDBUILD_ARTIFACTS_URI` on both pass and failure.
set -euo pipefail

GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
REPO_ROOT="$(pwd -P)"
ARTIFACTS_URI="${CLOUDBUILD_ARTIFACTS_URI:-}"
CACHE_PREFIX="${CLOUDBUILD_CACHE_PREFIX:-}"
CACHE_DIR="${CLOUDBUILD_CACHE_DIR:-/cache}"
SKIP_TOOL_SETUP="${CLOUDBUILD_SKIP_TOOL_SETUP:-0}"
SAVE_CACHE="${CLOUDBUILD_SAVE_CACHE:-true}"

ENV="${ENV:-dev}"
PROJECT="${PROJECT:-${GCP_PROJECT_ID:-hugo-517401}}"
REGION="${REGION:-${GCP_REGION:-us-central1}}"
SITE_DOMAIN="${SITE_DOMAIN:-hugoai.smldev.net}"
PLATFORMS="${PLATFORMS:-linux/amd64}"
IMAGE_BUILD_CONCURRENCY="${IMAGE_BUILD_CONCURRENCY:-4}"
SKIP_TF="${SKIP_TF:-0}"
SKIP_IMAGES="${SKIP_IMAGES:-0}"
SKIP_DEPLOY="${SKIP_DEPLOY:-0}"
SKIP_SEED="${SKIP_SEED:-0}"
SKIP_TLS_WAIT="${SKIP_TLS_WAIT:-0}"
SKIP_READY="${SKIP_READY:-0}"
SKIP_PLAYWRIGHT="${SKIP_PLAYWRIGHT:-0}"
RUN_LIVE_COMPANION_E2E="${RUN_LIVE_COMPANION_E2E:-1}"
SEAL_BOOTSTRAP_ONLY="${SEAL_BOOTSTRAP_ONLY:-0}"
UNSEAL_ONLY="${UNSEAL_ONLY:-0}"
PLAYWRIGHT_SPECS="${PLAYWRIGHT_SPECS:-specs/public-deploy.spec.ts}"

GO_VERSION="${HUGO_GO_VERSION:-1.26.12}"
NODE_MAJOR="${HUGO_NODE_MAJOR:-22}"
PNPM_VERSION="${HUGO_PNPM_VERSION:-10}"
TERRAFORM_VERSION="${HUGO_TERRAFORM_VERSION:-1.17.3}"
TFLINT_VERSION="${HUGO_TFLINT_VERSION:-0.55.1}"
HELM_VERSION="${HUGO_HELM_VERSION:-3.17.1}"
KUBECONFORM_VERSION="${HUGO_KUBECONFORM_VERSION:-0.6.7}"
COSIGN_VERSION="${HUGO_COSIGN_VERSION:-2.4.3}"
BUILDX_VERSION="${HUGO_BUILDX_VERSION:-0.22.0}"
DOCKER_CLI_VERSION="${HUGO_DOCKER_CLI_VERSION:-26.1.4}"

WORK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/hugo-cb-dev-deploy.XXXXXX")"
OUT_SUMMARY_DIR="${REPO_ROOT}/verification/dev-deploy"
COMPANION_ARTIFACTS_DIR="${REPO_ROOT}/artifacts/live-companion-e2e"
SEAL_PUBKEY_OUT="${SEAL_PUBKEY_OUT:-${OUT_SUMMARY_DIR}/seal-pubkey.pem}"
mkdir -p "$OUT_SUMMARY_DIR"

FAST_SECRET_MODE=0
if [ "$SEAL_BOOTSTRAP_ONLY" = "1" ] || [ "$UNSEAL_ONLY" = "1" ]; then
  FAST_SECRET_MODE=1
fi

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
  local f
  for f in \
    "${OUT_SUMMARY_DIR}/dev-deploy-cloudbuild-summary.md" \
    "${OUT_SUMMARY_DIR}/dev-deploy-cloudbuild-summary.json" \
    "${SEAL_PUBKEY_OUT}" \
    "${REPO_ROOT}/dist/release.json"; do
    if [ -f "$f" ]; then
      "$GCLOUD_BIN" storage cp --quiet "$f" "${uri}/$(basename "$f")" >/dev/null 2>&1 || true
    fi
  done
  if [ -d "${REPO_ROOT}/dist/releases" ] && [ -n "$(ls -A "${REPO_ROOT}/dist/releases" 2>/dev/null || true)" ]; then
    "$GCLOUD_BIN" storage cp --recursive --quiet "${REPO_ROOT}/dist/releases" "${uri}/dist/" >/dev/null 2>&1 || true
  fi
  if [ -d "${REPO_ROOT}/verification" ] && [ -n "$(ls -A "${REPO_ROOT}/verification" 2>/dev/null || true)" ]; then
    "$GCLOUD_BIN" storage cp --recursive --quiet "${REPO_ROOT}/verification" "${uri}/" >/dev/null 2>&1 || true
  fi
  if [ -d "${REPO_ROOT}/tests/playwright/playwright-report" ]; then
    "$GCLOUD_BIN" storage cp --recursive --quiet "${REPO_ROOT}/tests/playwright/playwright-report" "${uri}/playwright/" >/dev/null 2>&1 || true
  fi
  if [ -d "${REPO_ROOT}/tests/playwright/test-results" ]; then
    "$GCLOUD_BIN" storage cp --recursive --quiet "${REPO_ROOT}/tests/playwright/test-results" "${uri}/playwright/" >/dev/null 2>&1 || true
  fi
  if [ -d "${COMPANION_ARTIFACTS_DIR}" ] && [ -n "$(ls -A "${COMPANION_ARTIFACTS_DIR}" 2>/dev/null || true)" ]; then
    "$GCLOUD_BIN" storage cp --recursive --quiet "${COMPANION_ARTIFACTS_DIR}" "${uri}/" >/dev/null 2>&1 || true
  fi
}

cleanup() {
  local rc=$?
  if [ -n "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION:-}" ] && command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
    local sv_proj sv_sec sv_num
    sv_proj="$(printf '%s' "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" | awk -F/ '{print $2}')"
    sv_sec="$(printf '%s' "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" | awk -F/ '{print $4}')"
    sv_num="$(printf '%s' "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" | awk -F/ '{print $6}')"
    if [[ "$sv_proj" =~ ^[0-9]+$ ]] && [ -n "${PROJECT:-}" ]; then
      sv_proj="${PROJECT}"
    fi
    if [ -n "$sv_proj" ] && [ -n "$sv_sec" ] && [ -n "$sv_num" ] && [[ ! "$sv_proj" =~ ^[0-9]+$ ]]; then
      "$GCLOUD_BIN" secrets versions destroy "$sv_num" --secret="$sv_sec" --project="$sv_proj" --quiet >/dev/null 2>&1 || true
    else
      "$GCLOUD_BIN" secrets versions destroy "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" --quiet >/dev/null 2>&1 || true
    fi
  fi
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
        printf '[dev-deploy-worker:cache] HIT %s (%s)\n' "$label" "$key"
        return 0
      fi
      rm -rf "$tmp_arc" "$stage_dst"
    fi
  done
  printf '[dev-deploy-worker:cache] MISS %s\n' "$label"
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
    printf '[dev-deploy-worker:cache] SAVED %s (%s)\n' "$label" "${targets[*]}"
  fi
}

TOOLS_GO_FRESH=0
TOOLS_NODE_FRESH=0
TOOLS_INFRA_FRESH=0
TOOLS_DEPLOY_FRESH=0
PW_BROWSERS_FRESH=0
GO_SUM_HASH="none"
PNPM_LOCK_HASH="none"

NEED_PLAYWRIGHT=0
if [ "$FAST_SECRET_MODE" -eq 0 ] && { [ "$SKIP_PLAYWRIGHT" != "1" ] || [ "$RUN_LIVE_COMPANION_E2E" = "1" ]; }; then
  NEED_PLAYWRIGHT=1
fi

setup_toolchains() {
  if [ -z "${HOME:-}" ] || [ ! -d "${HOME}" ] || [ ! -w "${HOME}" ]; then
    export HOME="${WORK_TMP}/home"
    mkdir -p "$HOME"
  fi

  if [ "$FAST_SECRET_MODE" -eq 1 ]; then
    if command -v apt-get >/dev/null 2>&1; then
      local fast_pkgs=()
      command -v python3 >/dev/null 2>&1 || fast_pkgs+=(python3)
      command -v openssl >/dev/null 2>&1 || fast_pkgs+=(openssl)
      command -v curl >/dev/null 2>&1 || fast_pkgs+=(curl ca-certificates)
      command -v jq >/dev/null 2>&1 || fast_pkgs+=(jq)
      command -v git >/dev/null 2>&1 || fast_pkgs+=(git)
      if [ "${#fast_pkgs[@]}" -gt 0 ]; then
        DEBIAN_FRONTEND=noninteractive apt-get update -qq
        DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends "${fast_pkgs[@]}"
      fi
    fi
    return 0
  fi

  mkdir -p \
    "${CACHE_DIR}/tools" \
    "${CACHE_DIR}/go/pkg/mod" \
    "${CACHE_DIR}/go/build" \
    "${CACHE_DIR}/pnpm/store" \
    "${CACHE_DIR}/terraform/plugins" \
    "${CACHE_DIR}/ms-playwright"

  export GOPATH="${CACHE_DIR}/go"
  export GOMODCACHE="${CACHE_DIR}/go/pkg/mod"
  export GOCACHE="${CACHE_DIR}/go/build"
  export PNPM_STORE_DIR="${CACHE_DIR}/pnpm/store"
  export npm_config_store_dir="${PNPM_STORE_DIR}"
  export TF_PLUGIN_CACHE_DIR="${CACHE_DIR}/terraform/plugins"
  export PLAYWRIGHT_BROWSERS_PATH="${CACHE_DIR}/ms-playwright"

  if command -v apt-get >/dev/null 2>&1; then
    local apt_pkgs=()
    local need_docker_apt=0
    command -v python3 >/dev/null 2>&1 || apt_pkgs+=(python3)
    command -v gcc >/dev/null 2>&1 || apt_pkgs+=(build-essential)
    command -v make >/dev/null 2>&1 || apt_pkgs+=(make)
    command -v git >/dev/null 2>&1 || apt_pkgs+=(git)
    command -v curl >/dev/null 2>&1 || apt_pkgs+=(curl ca-certificates)
    command -v jq >/dev/null 2>&1 || apt_pkgs+=(jq)
    command -v ps >/dev/null 2>&1 || apt_pkgs+=(procps)
    command -v unzip >/dev/null 2>&1 || apt_pkgs+=(unzip)
    command -v xz >/dev/null 2>&1 || apt_pkgs+=(xz-utils)
    command -v zstd >/dev/null 2>&1 || apt_pkgs+=(zstd)
    command -v openssl >/dev/null 2>&1 || apt_pkgs+=(openssl)
    python3 -c 'import yaml' >/dev/null 2>&1 || apt_pkgs+=(python3-yaml)
    command -v kubectl >/dev/null 2>&1 || apt_pkgs+=(kubectl)
    command -v gke-gcloud-auth-plugin >/dev/null 2>&1 || apt_pkgs+=(google-cloud-cli-gke-gcloud-auth-plugin)
    if [ "$SKIP_IMAGES" != "1" ] && ! command -v docker >/dev/null 2>&1; then
      need_docker_apt=1
    fi
    if [ "${#apt_pkgs[@]}" -gt 0 ] || [ "$need_docker_apt" -eq 1 ]; then
      DEBIAN_FRONTEND=noninteractive apt-get update -qq
      # Debian 13 (trixie) splits docker-cli out of docker.io's Recommends;
      # Cloud Build mounts host /var/run/docker.sock so only docker-cli is needed.
      # Require a real installable apt candidate (not virtual/none) before adding it.
      if [ "$need_docker_apt" -eq 1 ]; then
        local docker_cli_cand=""
        docker_cli_cand="$(apt-cache policy docker-cli 2>/dev/null | awk '/^[[:space:]]*Candidate:[[:space:]]*/ {print $2; exit}' || true)"
        if [ -n "$docker_cli_cand" ] && [ "$docker_cli_cand" != "(none)" ]; then
          apt_pkgs+=(docker-cli)
        fi
      fi
      if [ "${#apt_pkgs[@]}" -gt 0 ]; then
        printf '[dev-deploy-worker] installing OS packages: %s\n' "${apt_pkgs[*]}"
        DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-install-recommends "${apt_pkgs[@]}"
      fi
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

  # Restore warm GCS caches in parallel (reusing CI fast-path cache keys!).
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
  ( restore_gcs_cache "tools-infra" "${CACHE_DIR}/tools/infra" "tools-infra-v1-tf${TERRAFORM_VERSION}-tflint${TFLINT_VERSION}-helm${HELM_VERSION}-kc${KUBECONFORM_VERSION}.${ext}" || true ) &
  pids+=($!)
  ( restore_gcs_cache "tf-plugins" "$TF_PLUGIN_CACHE_DIR" "tf-plugins-v1-latest.${ext}" || true ) &
  pids+=($!)
  ( restore_gcs_cache "tools-deploy" "${CACHE_DIR}/tools/deploy" "tools-deploy-v1-cosign${COSIGN_VERSION}-buildx${BUILDX_VERSION}.${ext}" || true ) &
  pids+=($!)
  local pw_hit_flag="${WORK_TMP}/pw-cache-hit"
  rm -f "$pw_hit_flag"
  if [ "$NEED_PLAYWRIGHT" -eq 1 ] && [ "$PNPM_LOCK_HASH" != "none" ]; then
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

  # Install cold-cache base tools (Go, Node+pnpm, Cosign+Buildx) in parallel.
  local install_pids=()
  if [ ! -x "${CACHE_DIR}/tools/go/bin/go" ]; then
    TOOLS_GO_FRESH=1
    (
      printf '[dev-deploy-worker] installing Go %s\n' "$GO_VERSION"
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
      printf '[dev-deploy-worker] installing Node %s + pnpm %s\n' "$NODE_MAJOR" "$PNPM_VERSION"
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

  if [ ! -x "${CACHE_DIR}/tools/deploy/bin/cosign" ] || [ ! -x "${CACHE_DIR}/tools/deploy/cli-plugins/docker-buildx" ]; then
    TOOLS_DEPLOY_FRESH=1
    (
      printf '[dev-deploy-worker] installing cosign v%s + docker-buildx v%s\n' "$COSIGN_VERSION" "$BUILDX_VERSION"
      mkdir -p "${CACHE_DIR}/tools/deploy/bin" "${CACHE_DIR}/tools/deploy/cli-plugins"
      curl -fsSL "https://github.com/sigstore/cosign/releases/download/v${COSIGN_VERSION}/cosign-linux-amd64" \
        -o "${CACHE_DIR}/tools/deploy/bin/cosign"
      chmod 0755 "${CACHE_DIR}/tools/deploy/bin/cosign"
      curl -fsSL "https://github.com/docker/buildx/releases/download/v${BUILDX_VERSION}/buildx-v${BUILDX_VERSION}.linux-amd64" \
        -o "${CACHE_DIR}/tools/deploy/cli-plugins/docker-buildx"
      chmod 0755 "${CACHE_DIR}/tools/deploy/cli-plugins/docker-buildx"
    ) &
    install_pids+=($!)
  fi

  for pid in "${install_pids[@]+"${install_pids[@]}"}"; do
    wait "$pid"
  done

  export GOROOT="${CACHE_DIR}/tools/go"
  export PATH="${CACHE_DIR}/tools/go/bin:${CACHE_DIR}/tools/node/bin:${CACHE_DIR}/tools/deploy/bin:${PATH}"
  pnpm config set store-dir "$PNPM_STORE_DIR" >/dev/null 2>&1 || true

  # Install cold-cache infra tools (terraform, tflint, helm, kubeconform) if missed.
  # Keep the full toolset matching scripts/ci/cloudbuild-worker.sh so the shared
  # tools-infra-v1-* archive never omits tflint for CI infra lanes.
  if [ ! -x "${CACHE_DIR}/tools/infra/bin/terraform" ] \
    || [ ! -x "${CACHE_DIR}/tools/infra/bin/tflint" ] \
    || [ ! -x "${CACHE_DIR}/tools/infra/bin/helm" ] \
    || [ ! -x "${CACHE_DIR}/tools/infra/bin/kubeconform" ]; then
    TOOLS_INFRA_FRESH=1
    printf '[dev-deploy-worker] installing infra tools (terraform %s, tflint %s, helm %s, kubeconform %s)\n' \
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
  fi
  export PATH="${CACHE_DIR}/tools/infra/bin:${PATH}"

  # Ensure kubectl is installed even if apt repo omits the kubectl package.
  if ! command -v kubectl >/dev/null 2>&1; then
    printf '[dev-deploy-worker] installing kubectl binary fallback\n'
    mkdir -p "${CACHE_DIR}/tools/deploy/bin"
    local k_ver
    k_ver="$(curl -fsSL https://dl.k8s.io/release/stable.txt)"
    curl -fsSL "https://dl.k8s.io/release/${k_ver}/bin/linux/amd64/kubectl" \
      -o "${CACHE_DIR}/tools/deploy/bin/kubectl"
    chmod 0755 "${CACHE_DIR}/tools/deploy/bin/kubectl"
  fi

  # Wire Docker CLI (with static binary fallback), docker-buildx plugin,
  # Artifact Registry credentials, and Buildx builder.
  if [ "$SKIP_IMAGES" != "1" ]; then
    if ! command -v docker >/dev/null 2>&1; then
      printf '[dev-deploy-worker] docker CLI missing after apt; installing static Docker CLI v%s\n' "$DOCKER_CLI_VERSION"
      mkdir -p "${CACHE_DIR}/tools/deploy/bin" "${WORK_TMP}/docker-cli"
      curl -fsSL "https://download.docker.com/linux/static/stable/x86_64/docker-${DOCKER_CLI_VERSION}.tgz" \
        -o "${WORK_TMP}/docker-cli/docker.tgz"
      tar -xzf "${WORK_TMP}/docker-cli/docker.tgz" -C "${WORK_TMP}/docker-cli" docker/docker
      mv "${WORK_TMP}/docker-cli/docker/docker" "${CACHE_DIR}/tools/deploy/bin/docker"
      chmod 0755 "${CACHE_DIR}/tools/deploy/bin/docker"
      rm -rf "${WORK_TMP}/docker-cli"
    fi
    if ! command -v docker >/dev/null 2>&1; then
      printf '[dev-deploy-worker] ERROR: docker CLI not found on PATH after apt + static fallback\n' >&2
      exit 1
    fi
    if ! docker version >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
      printf '[dev-deploy-worker] ERROR: docker CLI cannot reach host Docker daemon (/var/run/docker.sock)\n' >&2
      docker version >&2 || true
      exit 1
    fi
    local docker_cfg_dir="${DOCKER_CONFIG:-${HOME}/.docker}"
    mkdir -p /usr/libexec/docker/cli-plugins /usr/lib/docker/cli-plugins "${docker_cfg_dir}/cli-plugins"
    cp "${CACHE_DIR}/tools/deploy/cli-plugins/docker-buildx" /usr/libexec/docker/cli-plugins/docker-buildx
    cp "${CACHE_DIR}/tools/deploy/cli-plugins/docker-buildx" /usr/lib/docker/cli-plugins/docker-buildx
    cp "${CACHE_DIR}/tools/deploy/cli-plugins/docker-buildx" "${docker_cfg_dir}/cli-plugins/docker-buildx"
    chmod 0755 \
      /usr/libexec/docker/cli-plugins/docker-buildx \
      /usr/lib/docker/cli-plugins/docker-buildx \
      "${docker_cfg_dir}/cli-plugins/docker-buildx"
    "$GCLOUD_BIN" auth configure-docker "${REGION}-docker.pkg.dev" --quiet
    docker buildx version
    if ! docker buildx inspect hugo-cb-builder >/dev/null 2>&1; then
      if ! docker buildx create --name hugo-cb-builder --driver docker-container --use --bootstrap >/dev/null; then
        printf '[dev-deploy-worker] ERROR: failed to create/bootstrap Buildx builder hugo-cb-builder\n' >&2
        exit 1
      fi
    else
      docker buildx use hugo-cb-builder >/dev/null
      docker buildx inspect --bootstrap >/dev/null
    fi
    cosign version >/dev/null
  fi

  if [ "$NEED_PLAYWRIGHT" -eq 1 ]; then
    printf '[dev-deploy-worker] installing JS workspace deps and Playwright Chromium\n'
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
        console.error("[dev-deploy-worker] ERROR: Playwright Chromium executable missing:", p);
        process.exit(1);
      }
      console.log("[dev-deploy-worker] verified Playwright Chromium:", p);
    '
  fi

  # Pre-flight verification that every required deploy/E2E CLI is present on PATH.
  local req_tools=(gcloud gke-gcloud-auth-plugin kubectl helm kubeconform terraform go node pnpm python3 jq openssl)
  if [ "$SKIP_IMAGES" != "1" ]; then
    req_tools+=(docker docker-credential-gcloud cosign)
  fi
  local tool
  for tool in "${req_tools[@]}"; do
    if ! command -v "$tool" >/dev/null 2>&1; then
      printf '[dev-deploy-worker] ERROR: required CLI missing after setup: %s\n' "$tool" >&2
      exit 1
    fi
  done
  printf '[dev-deploy-worker] verified CLIs: %s\n' "${req_tools[*]}"
}

if [ "$SKIP_TOOL_SETUP" != "1" ]; then
  setup_toolchains
fi

# Verify preserved .git version metadata (exact 5-part stamped version).
eval "$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --env)"
printf '[dev-deploy-worker] version=%s env=%s project=%s region=%s domain=%s concurrency=%s run_live_companion=%s\n' \
  "${VERSION}" "${ENV}" "${PROJECT}" "${REGION}" "${SITE_DOMAIN}" "${IMAGE_BUILD_CONCURRENCY}" "${RUN_LIVE_COMPANION_E2E}"
if [ -n "${EXPECTED_BUILD_VERSION:-}" ] && [ "${VERSION}" != "${EXPECTED_BUILD_VERSION}" ]; then
  printf '[dev-deploy-worker] WARN: stamped VERSION=%s differs from EXPECTED_BUILD_VERSION=%s\n' \
    "${VERSION}" "${EXPECTED_BUILD_VERSION}" >&2
fi

# Phase 1: Turnkey dev deploy + migrations + seed + readiness + public Playwright + clean-logs.
DEPLOY_RC=0
set +e
ENV="${ENV}" \
PROJECT="${PROJECT}" \
REGION="${REGION}" \
SITE_DOMAIN="${SITE_DOMAIN}" \
PLATFORMS="${PLATFORMS}" \
IMAGE_BUILD_CONCURRENCY="${IMAGE_BUILD_CONCURRENCY}" \
NO_IMPERSONATE="1" \
CLOUD_SEED="1" \
TF_VAR_edge_manage_dns_zone="false" \
TF_VAR_edge_enable_adaptive_protection="false" \
USE_GKE_GCLOUD_AUTH_PLUGIN="True" \
SKIP_TF="${SKIP_TF}" \
SKIP_IMAGES="${SKIP_IMAGES}" \
SKIP_DEPLOY="${SKIP_DEPLOY}" \
SKIP_SEED="${SKIP_SEED}" \
SKIP_TLS_WAIT="${SKIP_TLS_WAIT}" \
SKIP_READY="${SKIP_READY}" \
SKIP_PLAYWRIGHT="${SKIP_PLAYWRIGHT}" \
SEAL_BOOTSTRAP_ONLY="${SEAL_BOOTSTRAP_ONLY}" \
UNSEAL_ONLY="${UNSEAL_ONLY}" \
SEAL_PUBKEY_OUT="${SEAL_PUBKEY_OUT}" \
PLAYWRIGHT_SPECS="${PLAYWRIGHT_SPECS}" \
REL="${REL:-}" \
COSIGN_KEY="${COSIGN_KEY:-}" \
HUGO_SIGSTORE_TOKEN_SECRET_VERSION="${HUGO_SIGSTORE_TOKEN_SECRET_VERSION:-}" \
COSIGN_YES="true" \
  bash "${REPO_ROOT}/scripts/cloud/dev-deploy.sh"
DEPLOY_RC=$?
set -e

# Phase 2: Post-deploy 0- LIVE Companion E2E verification against https://${SITE_DOMAIN}
# (default on unless fast secret mode or RUN_LIVE_COMPANION_E2E=0).
COMPANION_STATUS="skipped"
COMPANION_RC=0
if [ "$DEPLOY_RC" -eq 0 ] && [ "$FAST_SECRET_MODE" -eq 0 ] && [ "$RUN_LIVE_COMPANION_E2E" = "1" ]; then
  printf '[dev-deploy-worker] Phase 2: Running post-deploy 0- LIVE Companion E2E against https://%s\n' "${SITE_DOMAIN}"
  mkdir -p "${REPO_ROOT}/bin" "${COMPANION_ARTIFACTS_DIR}"
  BUILD_LDFLAGS="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --ldflags)"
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

  set +e
  HUGO_CLOUDBUILD=1 \
  HUGO_GCP_PROJECT="${PROJECT}" \
  HUGO_ENV="${ENV}" \
  HUGO_BASE_URL="https://${SITE_DOMAIN}" \
  HUGO_VERIFY_GCP_LOGS="1" \
  HUGO_HUGOD_BIN="${REPO_ROOT}/bin/hugod" \
  HUGO_CLI_BIN="${REPO_ROOT}/bin/hugo" \
  HUGO_E2E_ARTIFACTS_DIR="${COMPANION_ARTIFACTS_DIR}" \
    bash "${REPO_ROOT}/scripts/verify-live-companion-e2e.sh"
  COMPANION_RC=$?
  set -e
  if [ "$COMPANION_RC" -eq 0 ]; then
    COMPANION_STATUS="passed"
  else
    COMPANION_STATUS="failed"
  fi
fi

OVERALL_RC=0
if [ "$DEPLOY_RC" -ne 0 ]; then
  OVERALL_RC="$DEPLOY_RC"
elif [ "$COMPANION_RC" -ne 0 ]; then
  OVERALL_RC="$COMPANION_RC"
fi

# Generate combined summary JSON + Markdown.
python3 - "${OUT_SUMMARY_DIR}" "${VERSION}" "${ENV}" "${PROJECT}" "${REGION}" "${SITE_DOMAIN}" \
  "${DEPLOY_RC}" "${COMPANION_STATUS}" "${COMPANION_RC}" "${OVERALL_RC}" "${ARTIFACTS_URI}" <<'PYEOF'
import json, os, sys
out_dir, ver, env, proj, reg, domain = sys.argv[1:7]
dep_rc, comp_st, comp_rc, ov_rc = int(sys.argv[7]), sys.argv[8], int(sys.argv[9]), int(sys.argv[10])
art_uri = sys.argv[11]
doc = {
    "version": ver,
    "env": env,
    "project_id": proj,
    "region": reg,
    "site_domain": domain,
    "deploy_rc": dep_rc,
    "live_companion_e2e_status": comp_st,
    "live_companion_e2e_rc": comp_rc,
    "overall_rc": ov_rc,
    "status": "PASS" if ov_rc == 0 else "FAIL",
    "artifacts_uri": art_uri,
}
with open(os.path.join(out_dir, "dev-deploy-cloudbuild-summary.json"), "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2)
    fh.write("\n")

lines = [
    f"### GCP Cloud Build `dev-deploy` (`{ver}`)",
    "",
    f"- Status: **{doc['status']}** (`E2_HIGHCPU_32` in `{proj}` / `{reg}`)",
    f"- Site: `https://{domain}`",
    f"- `dev-deploy.sh` exit code: `{dep_rc}`",
    f"- Post-deploy Live Companion E2E: **{comp_st}** (exit `{comp_rc}`)",
]
if art_uri:
    lines.append(f"- Artifacts: `{art_uri}/`")
with open(os.path.join(out_dir, "dev-deploy-cloudbuild-summary.md"), "w", encoding="utf-8") as fh:
    fh.write("\n".join(lines) + "\n")
PYEOF
cat "${OUT_SUMMARY_DIR}/dev-deploy-cloudbuild-summary.md"

# Persist freshly installed immutable tool/browser caches back to GCS (--no-clobber).
if [ "$SKIP_TOOL_SETUP" != "1" ] && [ "$FAST_SECRET_MODE" -eq 0 ] && [ -n "${CACHE_PREFIX:-}" ] && [ "$SAVE_CACHE" = "true" ]; then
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
  if [ "$TOOLS_INFRA_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-infra" "${CACHE_DIR}/tools/infra" \
      "tools-infra-v1-tf${TERRAFORM_VERSION}-tflint${TFLINT_VERSION}-helm${HELM_VERSION}-kc${KUBECONFORM_VERSION}.${ext}" &
    save_pids+=($!)
  fi
  if [ "$TOOLS_DEPLOY_FRESH" -eq 1 ]; then
    save_gcs_cache --no-clobber "tools-deploy" "${CACHE_DIR}/tools/deploy" \
      "tools-deploy-v1-cosign${COSIGN_VERSION}-buildx${BUILDX_VERSION}.${ext}" &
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
exit "$OVERALL_RC"
