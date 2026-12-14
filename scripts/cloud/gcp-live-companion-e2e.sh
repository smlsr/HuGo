#!/usr/bin/env bash
# Turnkey GCP Cloud Build (E2_HIGHCPU_32) runner for repeatable 0- LIVE Companion E2E
# verification (`make verify-live-companion-gcp`, CR-039, CR-041).
#
# Works from ANY host with either authenticated `gcloud` CLI OR `GCP_SA` credential JSON
# (via pure-Python Cloud Build REST API + GCS source tarball upload when `gcloud` is absent).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
SUBMITTER="${REPO_ROOT}/scripts/cloud/cloudbuild_submit.py"
CONFIG_FILE="${CLOUDBUILD_CONFIG:-${REPO_ROOT}/deploy/cloudbuild/live-companion-e2e.yaml}"

PROJECT="${GCP_PROJECT_ID:-${PROJECT:-hugo-517401}}"
REGION="${GCP_REGION:-${REGION:-us-central1}}"
HUGO_ENV="${HUGO_ENV:-dev}"
BASE_URL="${HUGO_BASE_URL:-https://hugoai.smldev.net}"
STAGING_BUCKET="${CLOUDBUILD_STAGING_BUCKET:-${GCP_CI_BUCKET:-}}"
ARTIFACTS_BUCKET="${CLOUDBUILD_ARTIFACTS_BUCKET:-}"
CACHE_PREFIX="${CLOUDBUILD_CACHE_PREFIX:-}"
SERVICE_ACCOUNT="${CLOUDBUILD_SERVICE_ACCOUNT:-}"
STATE_FILE="${CLOUDBUILD_STATE_FILE:-${TMPDIR:-/tmp}/hugo-live-companion-e2e-cloudbuild.state}"
ARTIFACTS_DIR="${HUGO_E2E_ARTIFACTS_DIR:-${REPO_ROOT}/artifacts/live-companion-e2e}"
USER_EMAIL="${HUGO_E2E_USER_EMAIL:-live-companion-e2e@hugoai.smldev.net}"
BOT_NAME="${HUGO_E2E_BOT_NAME:-Muse Companion Validator}"
COMPANION_NAME="${HUGO_E2E_COMPANION_NAME:-Live VM Companion}"
VERIFY_GCP_LOGS="${HUGO_VERIFY_GCP_LOGS:-1}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
POLL_INTERVAL="${CLOUDBUILD_POLL_INTERVAL:-5}"
MAX_WAIT="${CLOUDBUILD_MAX_WAIT:-1920}"
PREFER_REST="${CLOUDBUILD_PREFER_REST:-0}"

DRY_RUN=0
VALIDATE_ONLY=0
CANCEL_ONLY=0

usage() {
  cat <<'EOF'
Usage: scripts/cloud/gcp-live-companion-e2e.sh [options]

Submits `deploy/cloudbuild/live-companion-e2e.yaml` to Google Cloud Build
(E2_HIGHCPU_32 in hugo-517401), streams logs until completion, and downloads
`artifacts/live-companion-e2e/` from GCS (`gs://<artifacts-bucket>/live-companion-e2e/<run-key>/`).

Options:
  --project ID              GCP project ID (default: hugo-517401)
  --region REGION           GCP region (default: us-central1)
  --env ENV                 Target environment name for GCP log checks (default: dev)
  --base-url URL            Target HUGO HTTPS base URL (default: https://hugoai.smldev.net)
  --staging-bucket BUCKET   GCS bucket for source staging, logs & cache (default: <project>-hugo-ci-cache)
  --artifacts-bucket BUCKET GCS bucket for archived E2E artifacts (default: <project>-dev-hugo-releases)
  --cache-prefix URI        GCS warm cache prefix (default: gs://<staging-bucket>/cache)
  --service-account SA      Cloud Build execution SA email/resource (default: active non-compute SA)
  --state-file PATH         File storing active BUILD_ID for cancel-from-state
  --artifacts-dir DIR       Local dir for downloaded E2E artifacts (default: artifacts/live-companion-e2e)
  --user-email EMAIL        Individual E2E user email
  --bot-name NAME           Bot display name
  --companion-name NAME     Companion device name
  --verify-gcp-logs 0|1     Run GCP Cloud Logging clean-logs assertion (default: 1)
  --prefer-rest             Force pure-Python REST API transport (skip gcloud CLI)
  --poll-interval SEC       Status poll interval in seconds (default: 5)
  --max-wait SEC            Max wait timeout in seconds (default: 1920)
  --validate-config         Validate Cloud Build YAML contract offline and exit
  --dry-run                 Validate inputs and print planned Cloud Build submission
  --cancel-from-state       Cancel active build recorded in --state-file and exit
  -h, --help                Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --project) PROJECT="${2:?missing --project}"; shift 2 ;;
    --region) REGION="${2:?missing --region}"; shift 2 ;;
    --env) HUGO_ENV="${2:?missing --env}"; shift 2 ;;
    --base-url) BASE_URL="${2:?missing --base-url}"; shift 2 ;;
    --staging-bucket) STAGING_BUCKET="${2:?missing --staging-bucket}"; shift 2 ;;
    --artifacts-bucket) ARTIFACTS_BUCKET="${2:?missing --artifacts-bucket}"; shift 2 ;;
    --cache-prefix) CACHE_PREFIX="${2:?missing --cache-prefix}"; shift 2 ;;
    --service-account) SERVICE_ACCOUNT="${2:?missing --service-account}"; shift 2 ;;
    --state-file) STATE_FILE="${2:?missing --state-file}"; shift 2 ;;
    --artifacts-dir) ARTIFACTS_DIR="${2:?missing --artifacts-dir}"; shift 2 ;;
    --user-email) USER_EMAIL="${2:?missing --user-email}"; shift 2 ;;
    --bot-name) BOT_NAME="${2:?missing --bot-name}"; shift 2 ;;
    --companion-name) COMPANION_NAME="${2:?missing --companion-name}"; shift 2 ;;
    --verify-gcp-logs) VERIFY_GCP_LOGS="${2:?missing --verify-gcp-logs}"; shift 2 ;;
    --prefer-rest) PREFER_REST=1; shift ;;
    --poll-interval) POLL_INTERVAL="${2:?missing --poll-interval}"; shift 2 ;;
    --max-wait) MAX_WAIT="${2:?missing --max-wait}"; shift 2 ;;
    --validate-config) VALIDATE_ONLY=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    --cancel-from-state) CANCEL_ONLY=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) printf 'gcp-live-companion-e2e.sh: unknown argument: %s\n' "$1" >&2; exit 2 ;;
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
  --require-step "scripts/cloud/cloudbuild-live-companion-worker.sh" \
  --require-sub "_BASE_URL" \
  --require-sub "_PROJECT_ID" \
  --require-sub "_ARTIFACTS_URI" \
  --require-sub "_VERIFY_GCP_LOGS" \
  --require-machine "E2_HIGHCPU_32"

if [ "$VALIDATE_ONLY" -eq 1 ]; then
  exit 0
fi

if [[ ! "$PROJECT" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  printf 'gcp-live-companion-e2e.sh: invalid GCP project ID: %s\n' "$PROJECT" >&2
  exit 2
fi
if [[ ! "$REGION" =~ ^[a-z]+-[a-z]+[0-9]+$ ]]; then
  printf 'gcp-live-companion-e2e.sh: invalid GCP region: %s\n' "$REGION" >&2
  exit 2
fi
if [[ ! "$BASE_URL" =~ ^https?://[^[:space:]]+$ ]]; then
  printf 'gcp-live-companion-e2e.sh: invalid --base-url: %s\n' "$BASE_URL" >&2
  exit 2
fi

VERSION_STR="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version 2>/dev/null || cat "${REPO_ROOT}/VERSION" | tr -d '[:space:]')"
SHA_SHORT="$(git -C "$REPO_ROOT" rev-parse --short=7 HEAD 2>/dev/null || printf 'local')"
RUN_KEY="${CLOUDBUILD_RUN_KEY:-live-companion-$(date -u +%Y%m%d-%H%M%S)-${SHA_SHORT}-$$}"
ARTIFACTS_URI="gs://${ARTIFACTS_BUCKET}/live-companion-e2e/${RUN_KEY}"

if [ "$DRY_RUN" -eq 1 ]; then
  cat <<EOF
[gcp-live-companion-e2e] DRY RUN
  config:           ${CONFIG_FILE}
  machine_type:     E2_HIGHCPU_32
  project:          ${PROJECT}
  region:           ${REGION}
  env:              ${HUGO_ENV}
  version:          ${VERSION_STR}
  base_url:         ${BASE_URL}
  staging_bucket:   ${STAGING_BUCKET}
  artifacts_uri:    ${ARTIFACTS_URI}
  cache_prefix:     ${CACHE_PREFIX}
  service_account:  ${SERVICE_ACCOUNT:-auto(active non-compute SA)}
  verify_gcp_logs:  ${VERIFY_GCP_LOGS}
  artifacts_dir:    ${ARTIFACTS_DIR}
  state_file:       ${STATE_FILE}
EOF
  exit 0
fi

WORK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/hugo-gcp-live-e2e.XXXXXX")"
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
  --sub "_ENV=${HUGO_ENV}"
  --sub "_PROJECT_ID=${PROJECT}"
  --sub "_REGION=${REGION}"
  --sub "_BASE_URL=${BASE_URL}"
  --sub "_USER_EMAIL=${USER_EMAIL}"
  --sub "_BOT_NAME=${BOT_NAME}"
  --sub "_COMPANION_NAME=${COMPANION_NAME}"
  --sub "_VERIFY_GCP_LOGS=${VERIFY_GCP_LOGS}"
  --sub "_ARTIFACTS_URI=${ARTIFACTS_URI}"
  --sub "_CACHE_PREFIX=${CACHE_PREFIX}"
  --sub "_VERSION=${VERSION_STR}"
)
[ -n "$SERVICE_ACCOUNT" ] && submit_args+=(--service-account "$SERVICE_ACCOUNT")
[ "$PREFER_REST" = "1" ] && submit_args+=(--prefer-rest)

python3 "$SUBMITTER" "${submit_args[@]}"
