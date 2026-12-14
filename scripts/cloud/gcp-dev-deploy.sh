#!/usr/bin/env bash
# Turnkey GCP Cloud Build (E2_HIGHCPU_32) runner for GCP `dev` deploy + live public
# Playwright + post-deploy 0- LIVE Companion E2E (`make dev-deploy-gcp`, CR-021, CR-041).
#
# Offloads 100% of Docker Buildx, Cosign, Terraform, Helm, kubeconform, Go, Node/pnpm,
# and Playwright/Companion E2E compute onto a 32-vCPU E2_HIGHCPU_32 Cloud Build worker
# in `hugo-517401`, triggered from GitHub Actions or any host with `gcloud` or `GCP_SA`.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
SUBMITTER="${REPO_ROOT}/scripts/cloud/cloudbuild_submit.py"
CONFIG_FILE="${CLOUDBUILD_CONFIG:-${REPO_ROOT}/deploy/cloudbuild/dev-deploy.yaml}"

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
REL="${REL:-}"
COSIGN_KEY="${COSIGN_KEY:-}"
SEAL_PUBKEY_OUT="${SEAL_PUBKEY_OUT:-}"

STAGING_BUCKET="${CLOUDBUILD_STAGING_BUCKET:-${GCP_CI_BUCKET:-}}"
ARTIFACTS_BUCKET="${CLOUDBUILD_ARTIFACTS_BUCKET:-}"
CACHE_PREFIX="${CLOUDBUILD_CACHE_PREFIX:-}"
SERVICE_ACCOUNT="${CLOUDBUILD_SERVICE_ACCOUNT:-}"
STATE_FILE="${CLOUDBUILD_STATE_FILE:-${TMPDIR:-/tmp}/hugo-dev-deploy-cloudbuild.state}"
ARTIFACTS_DIR="${DEV_DEPLOY_ARTIFACTS_DIR:-${REPO_ROOT}/verification/dev-deploy-gcp}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
POLL_INTERVAL="${CLOUDBUILD_POLL_INTERVAL:-5}"
MAX_WAIT="${CLOUDBUILD_MAX_WAIT:-3720}"
PREFER_REST="${CLOUDBUILD_PREFER_REST:-0}"

DRY_RUN=0
VALIDATE_ONLY=0
CANCEL_ONLY=0

usage() {
  cat <<'EOF'
Usage: scripts/cloud/gcp-dev-deploy.sh [options]

Submits `deploy/cloudbuild/dev-deploy.yaml` to Google Cloud Build (E2_HIGHCPU_32 in
hugo-517401), streams logs until completion, and downloads release/Playwright/Companion
E2E artifacts from `gs://<artifacts-bucket>/dev-deploy/<run-key>/`.

Options:
  --env ENV                 Target environment (must be `dev`)
  --project ID              GCP project ID (default: hugo-517401)
  --region REGION           GCP region (default: us-central1)
  --site-domain HOST        Public HTTPS hostname (default: hugoai.smldev.net)
  --platforms CSV           OCI platforms (default: linux/amd64)
  --concurrency N           Parallel Docker image builds on 32 vCPUs (default: 4)
  --skip-tf                 Skip Terraform state bucket + tf-apply phase
  --skip-images             Skip Docker Buildx image build/push/sign phase
  --skip-deploy             Skip Helm rollout + migrations phase
  --skip-seed               Skip in-cluster cloud-seed phase
  --skip-tls-wait           Skip managed TLS cert polling
  --skip-ready              Skip post-deploy readiness checks
  --skip-playwright         Skip public Playwright verification phase
  --skip-live-companion     Disable post-deploy 0- LIVE Companion E2E phase
  --run-live-companion-e2e 0|1  Enable/disable post-deploy Live Companion E2E (default: 1)
  --seal-bootstrap-only     Bootstrap RSA-4096 seal keypair in Secret Manager only
  --unseal-only             Unseal .deploy/sealed-google-oidc-secret.b64 only
  --playwright-specs SPECS  Playwright specs under tests/playwright
  --rel VERSION             Pin release version (when --skip-images is set)
  --cosign-key REF          Optional KMS cosign key reference
  --staging-bucket BUCKET   GCS bucket for source staging, logs & cache (default: <project>-hugo-ci-cache)
  --artifacts-bucket BUCKET GCS bucket for deploy/E2E artifacts (default: <project>-dev-hugo-releases)
  --cache-prefix URI        GCS warm cache prefix (default: gs://<staging-bucket>/cache)
  --service-account SA      Cloud Build execution SA email/resource (default: active non-compute SA)
  --state-file PATH         File storing active BUILD_ID for cancel-from-state
  --artifacts-dir DIR       Local dir for downloaded Cloud Build artifacts
  --prefer-rest             Force pure-Python REST API transport (skip gcloud CLI)
  --poll-interval SEC       Status poll interval in seconds (default: 5)
  --max-wait SEC            Max wait timeout in seconds (default: 3720)
  --validate-config         Validate Cloud Build YAML contract offline and exit
  --dry-run                 Validate inputs and print planned Cloud Build submission
  --cancel-from-state       Cancel active build recorded in --state-file and exit
  -h, --help                Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV="${2:?missing --env}"; shift 2 ;;
    --project) PROJECT="${2:?missing --project}"; shift 2 ;;
    --region) REGION="${2:?missing --region}"; shift 2 ;;
    --site-domain) SITE_DOMAIN="${2:?missing --site-domain}"; shift 2 ;;
    --platforms) PLATFORMS="${2:?missing --platforms}"; shift 2 ;;
    --concurrency) IMAGE_BUILD_CONCURRENCY="${2:?missing --concurrency}"; shift 2 ;;
    --skip-tf) SKIP_TF=1; shift ;;
    --skip-images) SKIP_IMAGES=1; shift ;;
    --skip-deploy) SKIP_DEPLOY=1; shift ;;
    --skip-seed) SKIP_SEED=1; shift ;;
    --skip-tls-wait) SKIP_TLS_WAIT=1; shift ;;
    --skip-ready) SKIP_READY=1; shift ;;
    --skip-playwright) SKIP_PLAYWRIGHT=1; shift ;;
    --skip-live-companion) RUN_LIVE_COMPANION_E2E=0; shift ;;
    --run-live-companion-e2e) RUN_LIVE_COMPANION_E2E="${2:?missing --run-live-companion-e2e}"; shift 2 ;;
    --seal-bootstrap-only) SEAL_BOOTSTRAP_ONLY=1; shift ;;
    --unseal-only) UNSEAL_ONLY=1; shift ;;
    --playwright-specs) PLAYWRIGHT_SPECS="${2:?missing --playwright-specs}"; shift 2 ;;
    --rel) REL="${2:?missing --rel}"; shift 2 ;;
    --cosign-key) COSIGN_KEY="${2:?missing --cosign-key}"; shift 2 ;;
    --staging-bucket) STAGING_BUCKET="${2:?missing --staging-bucket}"; shift 2 ;;
    --artifacts-bucket) ARTIFACTS_BUCKET="${2:?missing --artifacts-bucket}"; shift 2 ;;
    --cache-prefix) CACHE_PREFIX="${2:?missing --cache-prefix}"; shift 2 ;;
    --service-account) SERVICE_ACCOUNT="${2:?missing --service-account}"; shift 2 ;;
    --state-file) STATE_FILE="${2:?missing --state-file}"; shift 2 ;;
    --artifacts-dir) ARTIFACTS_DIR="${2:?missing --artifacts-dir}"; shift 2 ;;
    --prefer-rest) PREFER_REST=1; shift ;;
    --poll-interval) POLL_INTERVAL="${2:?missing --poll-interval}"; shift 2 ;;
    --max-wait) MAX_WAIT="${2:?missing --max-wait}"; shift 2 ;;
    --validate-config) VALIDATE_ONLY=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    --cancel-from-state) CANCEL_ONLY=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) printf 'gcp-dev-deploy.sh: unknown argument: %s\n' "$1" >&2; exit 2 ;;
  esac
done

[ -n "$STAGING_BUCKET" ] || STAGING_BUCKET="${PROJECT}-hugo-ci-cache"
[ -n "$ARTIFACTS_BUCKET" ] || ARTIFACTS_BUCKET="${PROJECT}-dev-hugo-releases"
[ -n "$CACHE_PREFIX" ] || CACHE_PREFIX="gs://${STAGING_BUCKET}/caches"

if [ "$CANCEL_ONLY" -eq 1 ]; then
  cancel_args=(cancel-from-state --state-file "$STATE_FILE" --gcloud-bin "$GCLOUD_BIN")
  [ "$PREFER_REST" = "1" ] && cancel_args+=(--prefer-rest)
  exec python3 "$SUBMITTER" "${cancel_args[@]}"
fi

python3 "$SUBMITTER" validate-config \
  --config "$CONFIG_FILE" \
  --require-step "scripts/cloud/cloudbuild-dev-deploy-worker.sh" \
  --require-sub "_ENV" \
  --require-sub "_PROJECT_ID" \
  --require-sub "_SITE_DOMAIN" \
  --require-sub "_RUN_LIVE_COMPANION_E2E" \
  --require-sub "_ARTIFACTS_URI" \
  --require-machine "E2_HIGHCPU_32"

if [ "$VALIDATE_ONLY" -eq 1 ]; then
  exit 0
fi

# Safety guards matching scripts/cloud/dev-deploy.sh.
if [ "$ENV" != "dev" ]; then
  printf 'gcp-dev-deploy.sh: refuses ENV=%s (this script is strictly for dev)\n' "$ENV" >&2
  exit 2
fi
if [ "${TF_VAR_edge_manage_dns_zone:-false}" != "false" ]; then
  printf 'gcp-dev-deploy.sh: refuses TF_VAR_edge_manage_dns_zone=%s (must remain false for external DNS)\n' \
    "${TF_VAR_edge_manage_dns_zone}" >&2
  exit 2
fi
if [[ ! "$PROJECT" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  printf 'gcp-dev-deploy.sh: invalid GCP project ID: %s\n' "$PROJECT" >&2
  exit 2
fi
if [[ ! "$REGION" =~ ^[a-z]+-[a-z]+[0-9]+$ ]]; then
  printf 'gcp-dev-deploy.sh: invalid GCP region: %s\n' "$REGION" >&2
  exit 2
fi
if [[ ! "$SITE_DOMAIN" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]]; then
  printf 'gcp-dev-deploy.sh: invalid SITE_DOMAIN: %s\n' "$SITE_DOMAIN" >&2
  exit 2
fi

# Honor repo marker files matching .github/workflows/dev-deploy.yml.
if [ -f "${REPO_ROOT}/.deploy/seal-bootstrap-only" ]; then
  SEAL_BOOTSTRAP_ONLY=1
fi
if [ -f "${REPO_ROOT}/.deploy/unseal-only" ]; then
  UNSEAL_ONLY=1
fi

VERSION_STR="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version 2>/dev/null || cat "${REPO_ROOT}/VERSION" | tr -d '[:space:]')"
SHA_SHORT="$(git -C "$REPO_ROOT" rev-parse --short=7 HEAD 2>/dev/null || printf 'local')"
RUN_KEY="${CLOUDBUILD_RUN_KEY:-dev-deploy-$(date -u +%Y%m%d-%H%M%S)-${SHA_SHORT}-$$}"
ARTIFACTS_URI="gs://${ARTIFACTS_BUCKET}/dev-deploy/${RUN_KEY}"

if [ "$DRY_RUN" -eq 1 ]; then
  cat <<EOF
[gcp-dev-deploy] DRY RUN
  config:                  ${CONFIG_FILE}
  machine_type:            E2_HIGHCPU_32
  env:                     ${ENV}
  project:                 ${PROJECT}
  region:                  ${REGION}
  site_domain:             ${SITE_DOMAIN}
  version:                 ${VERSION_STR}
  platforms:               ${PLATFORMS}
  image_build_concurrency: ${IMAGE_BUILD_CONCURRENCY}
  skip_tf:                 ${SKIP_TF}
  skip_images:             ${SKIP_IMAGES}
  skip_deploy:             ${SKIP_DEPLOY}
  skip_seed:               ${SKIP_SEED}
  skip_playwright:         ${SKIP_PLAYWRIGHT}
  run_live_companion_e2e:  ${RUN_LIVE_COMPANION_E2E}
  seal_bootstrap_only:     ${SEAL_BOOTSTRAP_ONLY}
  unseal_only:             ${UNSEAL_ONLY}
  staging_bucket:          ${STAGING_BUCKET}
  artifacts_uri:           ${ARTIFACTS_URI}
  cache_prefix:            ${CACHE_PREFIX}
  service_account:         ${SERVICE_ACCOUNT:-auto(active non-compute SA)}
  artifacts_dir:           ${ARTIFACTS_DIR}
  state_file:              ${STATE_FILE}
EOF
  exit 0
fi

WORK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/hugo-gcp-dev-deploy.XXXXXX")"
trap 'rm -rf "$WORK_TMP"' EXIT
SOURCE_TAR="${WORK_TMP}/source.tar.gz"

python3 "$SUBMITTER" stage --repo-root "$REPO_ROOT" --out "$SOURCE_TAR"

submit_args=(
  submit
  --config "$CONFIG_FILE"
  --source-tar "$SOURCE_TAR"
  --project "$PROJECT"
  --region "$REGION"
  --staging-bucket "$STAGING_BUCKET"
  --run-key "$RUN_KEY"
  --artifacts-uri "$ARTIFACTS_URI"
  --artifacts-dir "$ARTIFACTS_DIR"
  --state-file "$STATE_FILE"
  --gcloud-bin "$GCLOUD_BIN"
  --poll-interval "$POLL_INTERVAL"
  --max-wait "$MAX_WAIT"
  --sub "_ENV=${ENV}"
  --sub "_PROJECT_ID=${PROJECT}"
  --sub "_REGION=${REGION}"
  --sub "_SITE_DOMAIN=${SITE_DOMAIN}"
  --sub "_PLATFORMS=${PLATFORMS}"
  --sub "_IMAGE_BUILD_CONCURRENCY=${IMAGE_BUILD_CONCURRENCY}"
  --sub "_SKIP_TF=${SKIP_TF}"
  --sub "_SKIP_IMAGES=${SKIP_IMAGES}"
  --sub "_SKIP_DEPLOY=${SKIP_DEPLOY}"
  --sub "_SKIP_SEED=${SKIP_SEED}"
  --sub "_SKIP_TLS_WAIT=${SKIP_TLS_WAIT}"
  --sub "_SKIP_READY=${SKIP_READY}"
  --sub "_SKIP_PLAYWRIGHT=${SKIP_PLAYWRIGHT}"
  --sub "_RUN_LIVE_COMPANION_E2E=${RUN_LIVE_COMPANION_E2E}"
  --sub "_SEAL_BOOTSTRAP_ONLY=${SEAL_BOOTSTRAP_ONLY}"
  --sub "_UNSEAL_ONLY=${UNSEAL_ONLY}"
  --sub "_PLAYWRIGHT_SPECS=${PLAYWRIGHT_SPECS}"
  --sub "_REL=${REL}"
  --sub "_COSIGN_KEY=${COSIGN_KEY}"
  --sub "_ARTIFACTS_URI=${ARTIFACTS_URI}"
  --sub "_CACHE_PREFIX=${CACHE_PREFIX}"
  --sub "_VERSION=${VERSION_STR}"
)
[ -n "$SERVICE_ACCOUNT" ] && submit_args+=(--service-account "$SERVICE_ACCOUNT")
[ "$PREFER_REST" = "1" ] && submit_args+=(--prefer-rest)
if [ "$SKIP_IMAGES" != "1" ] && [ "$SEAL_BOOTSTRAP_ONLY" != "1" ] && [ "$UNSEAL_ONLY" != "1" ] && [ -z "$COSIGN_KEY" ]; then
  submit_args+=(--mint-sigstore-token-secret "${CLOUDBUILD_SIGSTORE_TOKEN_SECRET:-hugo-cloudbuild-sigstore-token}")
fi

rc=0
set +e
python3 "$SUBMITTER" "${submit_args[@]}"
rc=$?
set -e

if [ -n "$SEAL_PUBKEY_OUT" ] && [ -f "${ARTIFACTS_DIR}/seal-pubkey.pem" ]; then
  mkdir -p "$(dirname "$SEAL_PUBKEY_OUT")"
  cp "${ARTIFACTS_DIR}/seal-pubkey.pem" "$SEAL_PUBKEY_OUT"
fi

exit "$rc"
