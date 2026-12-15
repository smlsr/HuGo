#!/usr/bin/env bash
# Turnkey, resumable GCP `dev` deployment and live public Playwright verification (CR-021).
#
# Phases (each idempotent and skippable via SKIP_* for fast targeted retries):
#   (a) Ensure remote GCS Terraform state bucket gs://<PROJECT>-hugo-tfstate exists.
#   (b) Apply Terraform ENV=dev with TF_VAR_edge_manage_dns_zone=false and
#       TF_VAR_edge_enable_adaptive_protection=false (adopts hugo-dev-edge-ip in place).
#   (c) Build & push linux/amd64 container images by digest (including hugo-otel-collector),
#       verify zero placeholder digests, and index release.json in GCS (reusing an
#       already-indexed complete 7-image release for the same commit when present).
#   (d) Configure GKE kubeconfig, bootstrap secrets from Terraform outputs, render Vertex
#       Bifrost config, and Helm-deploy with SKIP_PUBLIC_SMOKE=1 so initial bring-up verifies
#       in-cluster pods, migrations, Gateway, and tier-parity without rolling back while
#       Google-managed TLS is still PROVISIONING.
#   (e) Bootstrap/fetch `hugo-admin-password` in Secret Manager (never printed), run idempotent
#       in-cluster dev seed (`make cloud-seed ENV=dev`) when CLOUD_SEED=1, and reconcile cloud
#       OIDC providers (enabling Google with `gsm:hugo-google-oidc-client-secret` ONLY when both
#       `hugo-google-oidc-client-id` and `hugo-google-oidc-client-secret` have enabled Secret
#       Manager versions; otherwise disabling `idp=google`, and always disabling `idp=fake`).
#   (f) Poll Google Certificate Manager until ACTIVE and https://<SITE_DOMAIN>/healthz
#       answers 200 over verified TLS, ensure Bifrost's `dev-ready-probe` virtual key is
#       synced to Secret Manager `hugo-bifrost-vk`, then run `make ready ENV=dev` and public HTTPS smoke.
#   (g) Fetch hugo-session-signing-key and hugo-admin-password from Secret Manager (never printed)
#       and run Playwright against https://<SITE_DOMAIN> with HUGO_AUTH_MODE=dev-token and verified TLS.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="${BUILDINFO_ROOT:-$(cd "${SCRIPT_DIR}/../.." && pwd)}"

ENV_NAME="${ENV:-dev}"
PROJECT_ID="${PROJECT:-${GCP_PROJECT_ID:-hugo-517401}}"
REGION="${REGION:-${GCP_REGION:-us-central1}}"
SITE_DOMAIN="${SITE_DOMAIN:-hugoai.smldev.net}"
NO_IMPERSONATE="${NO_IMPERSONATE:-1}"
PLATFORMS="${PLATFORMS:-linux/amd64}"
CLOUD_SEED="${CLOUD_SEED:-1}"
TLS_TIMEOUT_SEC="${TLS_TIMEOUT_SEC:-1800}"
TLS_POLL_INTERVAL_SEC="${TLS_POLL_INTERVAL_SEC:-30}"
PLAYWRIGHT_SPECS="${PLAYWRIGHT_SPECS:-specs/public-deploy.spec.ts}"
PLAYWRIGHT_PROJECT="${PLAYWRIGHT_PROJECT:-chromium}"
RELEASE_JSON="${RELEASE_JSON:-${REPO_ROOT}/dist/release.json}"
SUMMARY_OUT="${SUMMARY_OUT:-${REPO_ROOT}/verification/dev-deploy/summary.json}"
TF_ENVS_DIR="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}"

SKIP_TF="${SKIP_TF:-0}"
SKIP_IMAGES="${SKIP_IMAGES:-0}"
SKIP_DEPLOY="${SKIP_DEPLOY:-0}"
SKIP_SEED="${SKIP_SEED:-0}"
SKIP_TLS_WAIT="${SKIP_TLS_WAIT:-0}"
SKIP_READY="${SKIP_READY:-0}"
SKIP_PLAYWRIGHT="${SKIP_PLAYWRIGHT:-0}"
SKIP_GOOGLE_OIDC_RECONCILE="${SKIP_GOOGLE_OIDC_RECONCILE:-0}"
SEAL_BOOTSTRAP_ONLY="${SEAL_BOOTSTRAP_ONLY:-0}"
UNSEAL_ONLY="${UNSEAL_ONLY:-0}"
SEAL_PRIVKEY_SECRET_ID="${SEAL_PRIVKEY_SECRET_ID:-hugo-bootstrap-seal-privkey}"
SEAL_PUBKEY_OUT="${SEAL_PUBKEY_OUT:-${RUNNER_TEMP:-${REPO_ROOT}/verification/dev-deploy}/seal-pubkey.pem}"
SEALED_GOOGLE_OIDC_SECRET_FILE="${SEALED_GOOGLE_OIDC_SECRET_FILE:-${REPO_ROOT}/.deploy/sealed-google-oidc-secret.b64}"
SEAL_GOOGLE_OIDC_CLIENT_ID_FILE="${SEAL_GOOGLE_OIDC_CLIENT_ID_FILE:-${REPO_ROOT}/.deploy/google-oidc-client-id.txt}"
FORCE_ROTATE_SEALED_OIDC_SECRET="${FORCE_ROTATE_SEALED_OIDC_SECRET:-0}"
OPENSSL_BIN="${OPENSSL_BIN:-openssl}"

GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
TF_BIN="${TF_BIN:-terraform}"
MAKE_BIN="${MAKE_BIN:-make}"
CURL_BIN="${CURL_BIN:-curl}"
PNPM_BIN="${PNPM_BIN:-pnpm}"
DOCKER_BIN="${DOCKER_BIN:-docker}"
COSIGN_BIN="${COSIGN_BIN:-cosign}"
KUBECTL_BIN="${KUBECTL_BIN:-kubectl}"
HUGO_BIN="${HUGO_BIN:-}"
K8S_NAMESPACE="${K8S_NAMESPACE:-hugo}"
GOOGLE_OIDC_PROVIDER_ID="01J00000000000000000000281"
GOOGLE_OIDC_CLIENT_ID="${HUGO_GOOGLE_OIDC_CLIENT_ID:-${GOOGLE_OIDC_CLIENT_ID:-}}"
GOOGLE_OIDC_CLIENT_ID_SECRET="${GOOGLE_OIDC_CLIENT_ID_SECRET:-hugo-google-oidc-client-id}"
GOOGLE_OIDC_CLIENT_SECRET_ID="${GOOGLE_OIDC_CLIENT_SECRET_ID:-hugo-google-oidc-client-secret}"
ADMIN_PASSWORD_SECRET_ID="${ADMIN_PASSWORD_SECRET_ID:-hugo-admin-password}"
BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID="${BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID:-hugo-bootstrap-admin-password}"
SIGNUP_SECRET_ID="${SIGNUP_SECRET_ID:-hugo-signup-secret}"
BIFROST_ADMIN_KEY_SECRET_ID="${BIFROST_ADMIN_KEY_SECRET_ID:-hugo-bifrost-admin-key}"
BIFROST_VK_SECRET_ID="${BIFROST_VK_SECRET_ID:-hugo-bifrost-vk}"
BIFROST_READY_VK_NAME="${BIFROST_READY_VK_NAME:-dev-ready-probe}"
SKIP_BIFROST_VK_BOOTSTRAP="${SKIP_BIFROST_VK_BOOTSTRAP:-0}"
CLOUD_OIDC_API_URL="${CLOUD_OIDC_API_URL:-}"

# Always protect external DNS and disable Managed Protection Plus Adaptive Protection in dev.
export TF_VAR_edge_manage_dns_zone="${TF_VAR_edge_manage_dns_zone:-false}"
export TF_VAR_edge_enable_adaptive_protection="${TF_VAR_edge_enable_adaptive_protection:-false}"

log() {
  printf '[dev-deploy %s] %s\n' "$(date -u +%H:%M:%SZ)" "$*"
}

die() {
  printf 'error: %s\n' "$*" >&2
  exit 1
}

usage() {
  cat >&2 <<'EOF'
usage: scripts/cloud/dev-deploy.sh [options]

Options:
  --env <env>              Target environment (must be dev)
  --project <project_id>   GCP project ID (default: hugo-517401)
  --region <region>        GCP region (default: us-central1)
  --site-domain <host>     Public HTTPS hostname (default: hugoai.smldev.net)
  --platforms <csv>        OCI build platforms (default: linux/amd64)
  --tls-timeout <sec>      Max seconds to wait for Google-managed TLS ACTIVE (default: 1800)
  --tls-interval <sec>     TLS poll interval seconds (default: 30)
  --playwright-specs <s>   Space-separated Playwright spec paths (default: specs/public-deploy.spec.ts)
  --skip-tf                Skip Terraform state bucket + tf-apply phase
  --skip-images            Skip image build/push/index phase (uses REL or latest)
  --skip-deploy            Skip kube/secrets/vertex/Helm deploy phase
  --skip-seed              Skip cloud-seed phase
  --skip-tls-wait          Skip TLS ACTIVE polling phase
  --skip-ready             Skip make ready + public HTTPS smoke phase
  --skip-playwright        Skip live public Playwright verification phase
  --seal-bootstrap-only    Bootstrap RSA-4096 seal keypair in Secret Manager and export seal-pubkey.pem only
  --unseal-only            Unseal .deploy/sealed-google-oidc-secret.b64 into Secret Manager + bootstrap hugo-admin-password only
  -h, --help               Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env) ENV_NAME="${2:?missing --env}"; shift 2 ;;
    --project) PROJECT_ID="${2:?missing --project}"; shift 2 ;;
    --region) REGION="${2:?missing --region}"; shift 2 ;;
    --site-domain) SITE_DOMAIN="${2:?missing --site-domain}"; shift 2 ;;
    --platforms) PLATFORMS="${2:?missing --platforms}"; shift 2 ;;
    --tls-timeout) TLS_TIMEOUT_SEC="${2:?missing --tls-timeout}"; shift 2 ;;
    --tls-interval) TLS_POLL_INTERVAL_SEC="${2:?missing --tls-interval}"; shift 2 ;;
    --playwright-specs) PLAYWRIGHT_SPECS="${2:?missing --playwright-specs}"; shift 2 ;;
    --skip-tf) SKIP_TF=1; shift ;;
    --skip-images) SKIP_IMAGES=1; shift ;;
    --skip-deploy) SKIP_DEPLOY=1; shift ;;
    --skip-seed) SKIP_SEED=1; shift ;;
    --skip-tls-wait) SKIP_TLS_WAIT=1; shift ;;
    --skip-ready) SKIP_READY=1; shift ;;
    --skip-playwright) SKIP_PLAYWRIGHT=1; shift ;;
    --seal-bootstrap-only) SEAL_BOOTSTRAP_ONLY=1; shift ;;
    --unseal-only) UNSEAL_ONLY=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "error: unknown argument '$1'" >&2; usage; exit 2 ;;
  esac
done

if [ "$ENV_NAME" != "dev" ]; then
  echo "error: dev-deploy.sh only targets ENV=dev (got '${ENV_NAME}')" >&2
  exit 2
fi
if [[ ! "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: invalid GCP project ID '${PROJECT_ID}'" >&2
  exit 2
fi
if [[ ! "$REGION" =~ ^[a-z]+-[a-z]+[0-9]+$ ]]; then
  echo "error: invalid GCP region '${REGION}'" >&2
  exit 2
fi
if [[ ! "$SITE_DOMAIN" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]]; then
  echo "error: invalid SITE_DOMAIN '${SITE_DOMAIN}'" >&2
  exit 2
fi
if [ "$TF_VAR_edge_manage_dns_zone" != "false" ] && [ "${ALLOW_MANAGED_DNS:-0}" != "1" ]; then
  echo "error: refusing TF_VAR_edge_manage_dns_zone='${TF_VAR_edge_manage_dns_zone}' in dev (keep false to protect external Cloud DNS zone; set ALLOW_MANAGED_DNS=1 to override)" >&2
  exit 2
fi
if [[ ! "$TLS_TIMEOUT_SEC" =~ ^[0-9]+$ ]] || [[ ! "$TLS_POLL_INTERVAL_SEC" =~ ^[0-9]+$ ]] || [ "$TLS_POLL_INTERVAL_SEC" -lt 1 ]; then
  echo "error: TLS_TIMEOUT_SEC and TLS_POLL_INTERVAL_SEC must be positive integers" >&2
  exit 2
fi

if [ "$NO_IMPERSONATE" = "1" ]; then
  unset IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT VERTEX_IMPERSONATE_SA
  export NO_IMPERSONATE=1
  export VERTEX_USE_IMPERSONATION=0
fi

export PROJECT="$PROJECT_ID"
export GCP_PROJECT_ID="$PROJECT_ID"
export REGION
export SITE_DOMAIN
export TF_VAR_project_id="$PROJECT_ID"
export TF_VAR_region="$REGION"
export TF_VAR_site_domain="$SITE_DOMAIN"
export USE_GKE_GCLOUD_AUTH_PLUGIN="True"

TF_ENV_DIR="${TF_ENVS_DIR}/${ENV_NAME}"
TFSTATE_BUCKET="${TFSTATE_BUCKET:-${PROJECT_ID}-hugo-tfstate}"
RELEASES_BUCKET="${RELEASE_BUCKET:-${GCP_RELEASES_BUCKET:-${PROJECT_ID}-${ENV_NAME}-hugo-releases}}"
PUBLIC_BASE_URL="https://${SITE_DOMAIN}"

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-dev-deploy.XXXXXX")"
chmod 700 "$work_dir"
PF_PID=""
BIFROST_PF_PID=""
DEV_SIGNING_KEY=""
DEV_HUGO_CLI=""
DEV_ADMIN_PASSWORD="${HUGO_BOOTSTRAP_ADMIN_PASSWORD:-}"
DEV_ADMIN_EMAIL="${HUGO_BOOTSTRAP_ADMIN_EMAIL:-admin@${SITE_DOMAIN}}"
DEV_GOOGLE_OIDC_CLIENT_ID=""
DEV_GOOGLE_OIDC_SECRET_ENABLED="0"
DEV_GOOGLE_OIDC_READY="0"
DEV_BIFROST_URL="${INFERENCE_BIFROST_URL:-${BIFROST_URL:-}}"
DEV_BIFROST_VK="${BIFROST_VK:-${INFERENCE_BIFROST_VK:-${BIFROST_VERTEX_VK:-}}}"
DEV_BIFROST_ADMIN_KEY="${BIFROST_ADMIN_KEY:-}"

cleanup() {
  if [ -n "${PF_PID:-}" ]; then
    kill "$PF_PID" 2>/dev/null || true
    wait "$PF_PID" 2>/dev/null || true
    PF_PID=""
  fi
  if [ -n "${BIFROST_PF_PID:-}" ]; then
    kill "$BIFROST_PF_PID" 2>/dev/null || true
    wait "$BIFROST_PF_PID" 2>/dev/null || true
    BIFROST_PF_PID=""
  fi
  if [ -n "${work_dir:-}" ] && [ -f "${work_dir}/ram_dirs.list" ]; then
    local ram_d=""
    while IFS= read -r ram_d; do
      [ -n "$ram_d" ] && rm -rf "$ram_d"
    done <"${work_dir}/ram_dirs.list"
  fi
  unset DEV_SIGNING_KEY DEV_ADMIN_PASSWORD DEV_BIFROST_VK DEV_BIFROST_ADMIN_KEY || true
  if [ -n "${work_dir:-}" ]; then
    rm -rf "$work_dir"
  fi
}
trap cleanup EXIT
trap 'cleanup; exit 130' INT
trap 'cleanup; exit 143' TERM

redact_stream() {
  if [ -r "${REPO_ROOT}/scripts/deploy/redact.py" ]; then
    python3 "${REPO_ROOT}/scripts/deploy/redact.py"
  else
    cat
  fi
}

# Validate that a release.json contains all 7 deployed images with real (non-placeholder) digests.
validate_complete_release_json() {
  local file="$1"
  python3 - "$file" <<'PY'
import json, re, sys

REQUIRED = (
    "hugo-cloud",
    "hugod",
    "hugo-boxd",
    "hugo-fakes",
    "hugo-healthshim",
    "hugo-otel-collector",
    "web",
)
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    doc = json.load(fh)
if not isinstance(doc, dict):
    sys.exit("release.json must be a JSON object")
ver = doc.get("version")
if not isinstance(ver, str) or not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}", ver):
    sys.exit(f"invalid release version: {ver!r}")
images = doc.get("images")
if not isinstance(images, dict):
    sys.exit("release.json missing images map")
missing = [k for k in REQUIRED if k not in images]
if missing:
    sys.exit(f"release.json missing required images: {', '.join(missing)}")
for k in REQUIRED:
    ref = images[k]
    if not isinstance(ref, str) or not re.search(r"@sha256:[0-9a-f]{64}$", ref):
        sys.exit(f"image {k} does not carry a valid @sha256 digest: {ref!r}")
    digest_hex = ref.rsplit("@sha256:", 1)[1]
    if re.fullmatch(r"0{56,}[0-9a-f]+", digest_hex):
        sys.exit(f"image {k} carries a placeholder digest: {ref!r}")
print(ver)
PY
}

write_release_yaml_snapshot() {
  local src_json="$1"
  local rel_ver="$2"
  local out_yaml="${REPO_ROOT}/dist/releases/${rel_ver}.yaml"
  mkdir -p "$(dirname "$out_yaml")"
  python3 - "$src_json" "$out_yaml" <<'PY'
import json, sys

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    doc = json.load(fh)

lines = [
    f"version: \"{doc['version']}\"",
    f"baseVersion: \"{doc.get('baseVersion', '')}\"",
    f"build: {doc.get('build', 0)}",
    f"commit: \"{doc.get('commit', '')}\"",
    f"shortHash: \"{doc.get('shortHash', '')}\"",
    f"buildDate: \"{doc.get('buildDate', '')}\"",
    f"signed: {'true' if doc.get('signed') else 'false'}",
    "images:",
]
for name in sorted((doc.get("images") or {}).keys()):
    lines.append(f"  {name}: \"{doc['images'][name]}\"")
with open(sys.argv[2], "w", encoding="utf-8") as out:
    out.write("\n".join(lines) + "\n")
PY
}

# Phase (a): Ensure durable remote GCS Terraform state bucket exists.
ensure_tfstate_bucket() {
  log "Phase (a): Ensuring remote Terraform state bucket gs://${TFSTATE_BUCKET}"
  if "$GCLOUD_BIN" storage buckets describe "gs://${TFSTATE_BUCKET}" --project="$PROJECT_ID" --format='value(name)' >/dev/null 2>&1; then
    log "Phase (a): State bucket gs://${TFSTATE_BUCKET} already exists"
    return 0
  fi
  log "Phase (a): Creating state bucket gs://${TFSTATE_BUCKET} in ${REGION}"
  "$GCLOUD_BIN" storage buckets create "gs://${TFSTATE_BUCKET}" \
    --project="$PROJECT_ID" \
    --location="$REGION" \
    --uniform-bucket-level-access \
    --public-access-prevention
  "$GCLOUD_BIN" storage buckets update "gs://${TFSTATE_BUCKET}" \
    --project="$PROJECT_ID" \
    --versioning
}

# Read non-sensitive Terraform outputs over a pipe (never writing sensitive outputs to disk).
TF_EDGE_CERT_NAME=""
TF_EDGE_PUBLIC_IP=""
TF_VERTEX_REGIONS=""
TF_VERTEX_QUOTA=""
TF_BLOBS_BUCKET=""
TF_PLUGINS_BUCKET=""
TF_API_GSA=""

load_tf_outputs() {
  [ -d "$TF_ENV_DIR" ] || return 0
  command -v "$TF_BIN" >/dev/null 2>&1 || return 0
  local parsed=""
  parsed="$("$TF_BIN" -chdir="$TF_ENV_DIR" output -json 2>/dev/null | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
if not isinstance(d, dict):
    sys.exit(0)
def val(k):
    e = d.get(k)
    return e.get("value") if isinstance(e, dict) and "value" in e else e
bucket = val("releases_bucket_name") or ""
cert = val("edge_certificate_name") or val("certificate_name") or ""
ip = val("edge_public_ip") or val("static_ip_address") or ""
v = val("vertex_bifrost_env")
v = v if isinstance(v, dict) else {}
v_reg = str(v.get("VERTEX_REGIONS") or "")
v_quota = str(v.get("VERTEX_QUOTA_PROJECT_ID") or "")
b_names = val("bucket_names")
b_names = b_names if isinstance(b_names, dict) else {}
blobs = val("blobs_bucket_name") or b_names.get("blobs") or ""
plugins = val("plugins_bucket_name") or b_names.get("plugins") or ""
w_emails = val("workload_service_account_emails")
w_emails = w_emails if isinstance(w_emails, dict) else {}
api_gsa = str(w_emails.get("api") or "")
for item in (bucket, cert, ip, v_reg, v_quota, blobs, plugins, api_gsa):
    print(item.strip() if isinstance(item, str) else "")
' 2>/dev/null || true)"
  if [ -n "$parsed" ]; then
    local tf_bucket=""
    {
      IFS= read -r tf_bucket || true
      IFS= read -r TF_EDGE_CERT_NAME || true
      IFS= read -r TF_EDGE_PUBLIC_IP || true
      IFS= read -r TF_VERTEX_REGIONS || true
      IFS= read -r TF_VERTEX_QUOTA || true
      IFS= read -r TF_BLOBS_BUCKET || true
      IFS= read -r TF_PLUGINS_BUCKET || true
      IFS= read -r TF_API_GSA || true
    } <<<"$parsed"
    if [ -n "$tf_bucket" ]; then
      RELEASES_BUCKET="$tf_bucket"
    fi
  fi
}

# Initialize the Terraform backend when SKIP_TF=1 runs on a fresh runner without .terraform state.
init_tf_backend_if_needed() {
  [ -d "$TF_ENV_DIR" ] || return 0
  if [ -r "${TF_ENV_DIR}/.terraform/terraform.tfstate" ]; then
    return 0
  fi
  log "Phase (a)-(b): Initializing Terraform backend for output discovery (SKIP_TF=1)"
  "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" tf-init \
    ENV="$ENV_NAME" \
    PROJECT="$PROJECT_ID" \
    REGION="$REGION" \
    NO_IMPERSONATE="$NO_IMPERSONATE" \
    TF_ENVS_DIR="$TF_ENVS_DIR" \
    TF_BIN="$TF_BIN" \
    GCLOUD_BIN="$GCLOUD_BIN" || true
}

# Phase (b): Apply Terraform ENV=dev (external DNS, Adaptive Protection disabled).
run_tf_apply() {
  log "Phase (b): Running make tf-apply ENV=${ENV_NAME} PROJECT=${PROJECT_ID} SITE_DOMAIN=${SITE_DOMAIN} (edge_manage_dns_zone=${TF_VAR_edge_manage_dns_zone}, edge_enable_adaptive_protection=${TF_VAR_edge_enable_adaptive_protection})"
  "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" tf-apply \
    ENV="$ENV_NAME" \
    PROJECT="$PROJECT_ID" \
    REGION="$REGION" \
    SITE_DOMAIN="$SITE_DOMAIN" \
    NO_IMPERSONATE="$NO_IMPERSONATE" \
    TF_AUTO_APPROVE=1 \
    TF_ENVS_DIR="$TF_ENVS_DIR" \
    TF_BIN="$TF_BIN" \
    GCLOUD_BIN="$GCLOUD_BIN"
  load_tf_outputs
  log "Phase (b): Terraform ready (releases_bucket=${RELEASES_BUCKET}, edge_ip=${TF_EDGE_PUBLIC_IP:-unknown}, cert=${TF_EDGE_CERT_NAME:-unknown})"
}

# Phase (c): Build & push all 7 images by digest (reusing existing complete index for this commit).
RESOLVED_REL="${REL:-}"

run_images_and_index() {
  local build_env short_hash="" computed_ver=""
  build_env="$(BUILDINFO_ROOT="$REPO_ROOT" bash "${REPO_ROOT}/scripts/buildinfo.sh" --env)"
  while IFS='=' read -r k v; do
    case "$k" in
      VERSION) computed_ver="$v" ;;
      COMMIT_HASH) short_hash="${v:0:9}" ;;
    esac
  done <<<"$build_env"

  [ -n "$computed_ver" ] || die "could not compute version from scripts/buildinfo.sh"
  log "Phase (c): Resolving/building 7 digest-pinned images for version=${computed_ver} (short_hash=${short_hash}) -> gs://${RELEASES_BUCKET}"

  # Idempotent resume: if this commit is already indexed in GCS, reuse it only when complete and valid;
  # fail fast if an existing immutable by-hash pointer is corrupt or incomplete (avoiding index.sh collision).
  local ptr_file="${work_dir}/by-hash.json"
  local existing_manifest="${work_dir}/existing-release.json"
  if [ -n "$short_hash" ] && [ "$short_hash" != "unknown" ] \
    && "$GCLOUD_BIN" storage cat "gs://${RELEASES_BUCKET}/releases/by-hash/${short_hash}" >"$ptr_file" 2>/dev/null; then
    local existing_rel_path=""
    existing_rel_path="$(python3 - "$ptr_file" <<'PY' 2>/dev/null || true
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
print(str(doc.get("release") or "").strip())
PY
)"
    [ -n "$existing_rel_path" ] \
      || die "existing immutable index pointer gs://${RELEASES_BUCKET}/releases/by-hash/${short_hash} is missing a valid 'release' path; remove the corrupt pointer or cut a new commit before rebuilding"
    "$GCLOUD_BIN" storage cat "gs://${RELEASES_BUCKET}/${existing_rel_path}" >"$existing_manifest" 2>"${work_dir}/existing-rel.err" || {
      redact_stream <"${work_dir}/existing-rel.err" >&2
      die "existing index pointer gs://${RELEASES_BUCKET}/releases/by-hash/${short_hash} references unreadable manifest gs://${RELEASES_BUCKET}/${existing_rel_path}; fix or remove the broken index entry before rebuilding"
    }
    local existing_ver="" val_err=""
    if existing_ver="$(validate_complete_release_json "$existing_manifest" 2>"${work_dir}/existing-val.err")"; then
      mkdir -p "$(dirname "$RELEASE_JSON")"
      cp "$existing_manifest" "$RELEASE_JSON"
      write_release_yaml_snapshot "$RELEASE_JSON" "$existing_ver"
      RESOLVED_REL="$existing_ver"
      log "Phase (c): Reusing already-indexed complete 7-image release ${RESOLVED_REL} for commit ${short_hash}"
      return 0
    fi
    val_err="$(tr '\r\n' ' ' <"${work_dir}/existing-val.err" | sed 's/[[:space:]]\+/ /g')"
    die "existing immutable release at gs://${RELEASES_BUCKET}/releases/by-hash/${short_hash} (${existing_rel_path}) failed 7-image validation (${val_err}); refusing to rebuild into an immutable by-hash collision — cut a new commit or remove the incomplete index entry"
  fi

  log "Phase (c): Configuring Docker auth for ${REGION}-docker.pkg.dev"
  "$GCLOUD_BIN" auth configure-docker "${REGION}-docker.pkg.dev" --quiet

  log "Phase (c): Building, pushing (${PLATFORMS}), and signing all 7 images (concurrency=${IMAGE_BUILD_CONCURRENCY:-auto})"
  DOCKER_BIN="$DOCKER_BIN" \
  COSIGN_BIN="$COSIGN_BIN" \
  IMAGE_BUILD_CONCURRENCY="${IMAGE_BUILD_CONCURRENCY:-}" \
    bash "${REPO_ROOT}/scripts/release/images.sh" \
      --push \
      --project "$PROJECT_ID" \
      --region "$REGION" \
      --platforms "$PLATFORMS" \
      --out "$RELEASE_JSON"

  RESOLVED_REL="$(validate_complete_release_json "$RELEASE_JSON")" \
    || die "release manifest validation failed (missing required image or placeholder digest)"

  write_release_yaml_snapshot "$RELEASE_JSON" "$RESOLVED_REL"

  log "Phase (c): Indexing release ${RESOLVED_REL} in gs://${RELEASES_BUCKET}"
  GCLOUD_BIN="$GCLOUD_BIN" \
    bash "${REPO_ROOT}/scripts/release/index.sh" \
      --file "$RELEASE_JSON" \
      --bucket "$RELEASES_BUCKET"
}

KUBECONFIG_READY="0"

ensure_kubeconfig() {
  if [ "$KUBECONFIG_READY" = "1" ]; then
    return 0
  fi
  log "Configuring GKE kubeconfig for hugo-${ENV_NAME}-gke"
  "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" kube \
    ENV="$ENV_NAME" \
    PROJECT="$PROJECT_ID" \
    REGION="$REGION" \
    NO_IMPERSONATE="$NO_IMPERSONATE" \
    TF_ENVS_DIR="$TF_ENVS_DIR" \
    GCLOUD_BIN="$GCLOUD_BIN"
  KUBECONFIG_READY="1"
}

# Phase (d): Configure kubeconfig, bootstrap secrets, render Vertex Bifrost config, deploy Helm (SKIP_PUBLIC_SMOKE=1).
run_deploy() {
  local rel_target="${RESOLVED_REL:-latest}"
  ensure_kubeconfig

  log "Phase (d): Bootstrapping GCP Secret Manager entries from Terraform outputs"
  local data_args=(
    --tf-dir "$TF_ENV_DIR"
    --tf-bin "$TF_BIN"
    --bootstrap "${SECRETS_BOOTSTRAP_SCRIPT:-${REPO_ROOT}/scripts/secrets/bootstrap.sh}"
  )
  local boot_args=(ENV="$ENV_NAME" PROJECT="$PROJECT_ID")
  if [ "$NO_IMPERSONATE" = "1" ]; then
    data_args+=(--no-impersonate)
    boot_args+=(IMPERSONATE_SA=none)
  fi
  GCLOUD_BIN="$GCLOUD_BIN" \
    bash "${REPO_ROOT}/scripts/deploy/data_secrets.sh" "${data_args[@]}" -- "${boot_args[@]}"

  log "Phase (d): Rendering Vertex AI Bifrost configuration"
  local effective_vertex_regions="${VERTEX_REGIONS:-}"
  if [ -z "$effective_vertex_regions" ]; then
    local base_regions="${TF_VERTEX_REGIONS:-$REGION}"
    local regional_fallback="${REGION:-us-central1}"
    if [ "$regional_fallback" = "global" ]; then
      regional_fallback="us-central1"
    fi
    case ",${base_regions}," in
      ",global,") effective_vertex_regions="global,${regional_fallback}" ;;
      *,global,*) effective_vertex_regions="$base_regions" ;;
      *) effective_vertex_regions="global,${base_regions}" ;;
    esac
  fi
  local vertex_args=(
    ENV="$ENV_NAME"
    PROJECT="$PROJECT_ID"
    REGION="$REGION"
    VERTEX_REGIONS="$effective_vertex_regions"
    NO_IMPERSONATE="$NO_IMPERSONATE"
    VERTEX_USE_IMPERSONATION="$( [ "$NO_IMPERSONATE" = "1" ] && echo 0 || echo 1 )"
  )
  [ -z "$TF_VERTEX_QUOTA" ] || vertex_args+=(VERTEX_QUOTA_PROJECT_ID="$TF_VERTEX_QUOTA")
  "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" vertex "${vertex_args[@]}"

  log "Phase (d): Deploying Helm release REL=${rel_target} with SKIP_PUBLIC_SMOKE=1 (in-cluster readiness + Gateway creation; never rolls back on PROVISIONING TLS)"
  "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" deploy \
    ENV="$ENV_NAME" \
    REL="$rel_target" \
    PROJECT="$PROJECT_ID" \
    REGION="$REGION" \
    RELEASE_BUCKET="$RELEASES_BUCKET" \
    SITE_DOMAIN="$SITE_DOMAIN" \
    TF_DIR="$TF_ENV_DIR" \
    BIFROST_CONFIG="deploy/bifrost/config.rendered.json" \
    SKIP_PUBLIC_SMOKE=1 \
    NO_IMPERSONATE="$NO_IMPERSONATE"

  # Reload Terraform outputs in case deploy initialized or updated the backend cache.
  load_tf_outputs
}

is_five_part_version() {
  [[ "${1:-}" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]
}

resolve_skipped_images_rel() {
  local selector="${RESOLVED_REL:-latest}"
  if is_five_part_version "$selector"; then
    return 0
  fi
  local resolve_args=(
    --env "$ENV_NAME"
    --rel "$selector"
    --bucket "$RELEASES_BUCKET"
    --tf-dir "$TF_ENV_DIR"
  )
  [ "$NO_IMPERSONATE" != "1" ] || resolve_args+=(--no-impersonate)
  local resolved=""
  if resolved="$(GCLOUD_BIN="$GCLOUD_BIN" TF_BIN="$TF_BIN" bash "${REPO_ROOT}/scripts/deploy/resolve.sh" "${resolve_args[@]}" --print-version 2>/dev/null | tr -d '\r\n')" \
    && is_five_part_version "$resolved"; then
    RESOLVED_REL="$resolved"
    log "Phase (c): Resolved skipped-images selector '${selector}' -> ${RESOLVED_REL}"
  fi
}

ensure_dev_token_prereqs() {
  if [ -z "$DEV_SIGNING_KEY" ]; then
    log "Fetching hugo-session-signing-key from GCP Secret Manager (redacted)"
    DEV_SIGNING_KEY="$("$GCLOUD_BIN" secrets versions access latest \
      --secret=hugo-session-signing-key \
      --project="$PROJECT_ID" 2>"${work_dir}/secret.err" | tr -d '\r\n')" || {
      redact_stream <"${work_dir}/secret.err" >&2
      die "failed to read hugo-session-signing-key from project ${PROJECT_ID}"
    }
    [ -n "$DEV_SIGNING_KEY" ] || die "hugo-session-signing-key in project ${PROJECT_ID} is empty"
    if [ "${GITHUB_ACTIONS:-}" = "true" ]; then
      printf '::add-mask::%s\n' "$DEV_SIGNING_KEY"
    fi
  fi

  if [ -z "$DEV_HUGO_CLI" ]; then
    if [ -n "$HUGO_BIN" ]; then
      DEV_HUGO_CLI="$HUGO_BIN"
    else
      local built_hugo="${REPO_ROOT}/dist/hugo"
      if [ ! -x "$built_hugo" ]; then
        log "Building hugo CLI binary for dev-token minting"
        mkdir -p "${REPO_ROOT}/dist"
        (cd "$REPO_ROOT" && go build -o "$built_hugo" ./cmd/hugo)
      fi
      DEV_HUGO_CLI="$built_hugo"
    fi
  fi
}

mint_dev_token_header_file() {
  local email="$1"
  local account="$2"
  local out_cfg="$3"
  ensure_dev_token_prereqs
  local tok=""
  tok="$(SESSION_SIGNING_KEY="$DEV_SIGNING_KEY" HUGO_ENV="$ENV_NAME" HUGO_BASE_URL="$PUBLIC_BASE_URL" \
    "$DEV_HUGO_CLI" dev token --user "$email" --account "$account" --ttl 15m 2>"${work_dir}/devtok.err" | tr -d '\r\n')" || {
    redact_stream <"${work_dir}/devtok.err" >&2
    die "failed to mint dev token for ${email}"
  }
  [ -n "$tok" ] || die "hugo dev token returned an empty token"
  if [ "${GITHUB_ACTIONS:-}" = "true" ]; then
    printf '::add-mask::%s\n' "$tok"
  fi
  (
    umask 077
    printf 'header = "Authorization: Bearer %s"\n' "$tok" >"$out_cfg"
  )
  unset tok
}

CLOUD_OIDC_API_BASE=""

open_cloud_oidc_api_base() {
  CLOUD_OIDC_API_BASE=""
  if [ -n "$CLOUD_OIDC_API_URL" ]; then
    CLOUD_OIDC_API_BASE="${CLOUD_OIDC_API_URL%/}"
    return 0
  fi
  ensure_kubeconfig
  if command -v "$KUBECTL_BIN" >/dev/null 2>&1; then
    local pf_port=""
    pf_port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
    "$KUBECTL_BIN" -n "$K8S_NAMESPACE" port-forward svc/hugo-cloud-api "${pf_port}:8080" </dev/null >/dev/null 2>"${work_dir}/pf.err" &
    PF_PID=$!
    local attempt=0
    while [ "$attempt" -lt 20 ]; do
      if "$CURL_BIN" -sS --max-time 2 -o /dev/null "http://127.0.0.1:${pf_port}/healthz" 2>/dev/null; then
        CLOUD_OIDC_API_BASE="http://127.0.0.1:${pf_port}"
        return 0
      fi
      if ! kill -0 "$PF_PID" 2>/dev/null; then
        break
      fi
      sleep 1
      attempt=$((attempt + 1))
    done
    kill "$PF_PID" 2>/dev/null || true
    wait "$PF_PID" 2>/dev/null || true
    PF_PID=""
  fi
  CLOUD_OIDC_API_BASE="$PUBLIC_BASE_URL"
}

close_cloud_oidc_api_base() {
  if [ -n "${PF_PID:-}" ]; then
    kill "$PF_PID" 2>/dev/null || true
    wait "$PF_PID" 2>/dev/null || true
    PF_PID=""
  fi
}

close_bifrost_ready_tunnel() {
  if [ -n "${BIFROST_PF_PID:-}" ]; then
    kill "$BIFROST_PF_PID" 2>/dev/null || true
    wait "$BIFROST_PF_PID" 2>/dev/null || true
    BIFROST_PF_PID=""
  fi
}

bifrost_admin_request() {
  local base_url="$1"
  local method="$2"
  local path="$3"
  local body_file="$4"
  local out_file="$5"
  local escaped_key=""
  escaped_key="$(curl_cfg_escape "$DEV_BIFROST_ADMIN_KEY")"
  local -a curl_args=(-sS --max-time 15 -X "$method" -K - -o "$out_file" -w '%{http_code}')
  if [ -n "$body_file" ]; then
    curl_args+=(-H 'Content-Type: application/json' --data-binary "@${body_file}")
  fi
  printf 'user = "admin:%s"\n' "$escaped_key" \
    | "$CURL_BIN" "${curl_args[@]}" "${base_url%/}${path}" 2>/dev/null || echo "000"
}

# Opens an ephemeral port-forward to svc/hugo-bifrost when INFERENCE_BIFROST_URL is unset,
# idempotently ensures the `dev-ready-probe` virtual key exists in Bifrost, and syncs its
# value to Secret Manager (`hugo-bifrost-vk`) so both `cloud_ready.sh` and standalone
# `make ready ENV=dev` can probe Vertex AI through Bifrost.
ensure_dev_bifrost_ready_env() {
  if [ "$SKIP_BIFROST_VK_BOOTSTRAP" = "1" ]; then
    return 0
  fi

  if [ -z "$DEV_BIFROST_URL" ]; then
    ensure_kubeconfig
  fi
  if [ -z "$DEV_BIFROST_URL" ] && command -v "$KUBECTL_BIN" >/dev/null 2>&1; then
    local bf_port=""
    bf_port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()')"
    "$KUBECTL_BIN" -n "$K8S_NAMESPACE" port-forward svc/hugo-bifrost "${bf_port}:8080" </dev/null >/dev/null 2>"${work_dir}/bf-pf.err" &
    BIFROST_PF_PID=$!
    local attempt=0
    while [ "$attempt" -lt 20 ]; do
      if "$CURL_BIN" -sS --max-time 2 -o /dev/null "http://127.0.0.1:${bf_port}/healthz" 2>/dev/null; then
        DEV_BIFROST_URL="http://127.0.0.1:${bf_port}"
        break
      fi
      if ! kill -0 "$BIFROST_PF_PID" 2>/dev/null; then
        break
      fi
      sleep 1
      attempt=$((attempt + 1))
    done
    if [ -z "$DEV_BIFROST_URL" ]; then
      close_bifrost_ready_tunnel
    fi
  fi

  if [ -n "$DEV_BIFROST_VK" ]; then
    mask_secret "$DEV_BIFROST_VK"
    return 0
  fi

  if [ -n "$DEV_BIFROST_URL" ]; then
    if [ -z "$DEV_BIFROST_ADMIN_KEY" ] && gsm_has_enabled_version "$BIFROST_ADMIN_KEY_SECRET_ID"; then
      DEV_BIFROST_ADMIN_KEY="$(gsm_access_latest "$BIFROST_ADMIN_KEY_SECRET_ID")"
    fi
    if [ -n "$DEV_BIFROST_ADMIN_KEY" ]; then
      mask_secret "$DEV_BIFROST_ADMIN_KEY"
      local resp_file="${work_dir}/bf-vks.json"
      local payload_file="${work_dir}/bf-vk-req.json"
      local code=""
      code="$(bifrost_admin_request "$DEV_BIFROST_URL" "GET" "/api/governance/virtual-keys" "" "$resp_file")"
      if [ "$code" = "200" ]; then
        local existing_info="" vk_id="" vk_val="" vk_active="" vk_allow_all=""
        existing_info="$(python3 - "$resp_file" "$BIFROST_READY_VK_NAME" <<'PY' 2>/dev/null || true
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
target = sys.argv[2]
for vk in data.get("virtual_keys") or []:
    if isinstance(vk, dict) and vk.get("name") == target:
        print(vk.get("id", ""))
        print(vk.get("value", ""))
        print("1" if vk.get("is_active") else "0")
        print("1" if vk.get("allow_all_providers") else "0")
        sys.exit(0)
PY
)"
        if [ -n "$existing_info" ]; then
          {
            IFS= read -r vk_id || true
            IFS= read -r vk_val || true
            IFS= read -r vk_active || true
            IFS= read -r vk_allow_all || true
          } <<<"$existing_info"
        fi
        if [ -z "$vk_id" ]; then
          python3 - "$payload_file" "$BIFROST_READY_VK_NAME" <<'PY'
import json, sys
with open(sys.argv[1], "w", encoding="utf-8") as fh:
    json.dump({
        "name": sys.argv[2],
        "description": "Cloud dev readiness probe virtual key (HUGO dev-deploy)",
        "is_active": True,
        "allow_all_providers": True,
    }, fh)
PY
          code="$(bifrost_admin_request "$DEV_BIFROST_URL" "POST" "/api/governance/virtual-keys" "$payload_file" "$resp_file")"
          if [ "$code" = "200" ] || [ "$code" = "201" ]; then
            vk_val="$(python3 - "$resp_file" <<'PY' 2>/dev/null || true
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
vk = data.get("virtual_key") or data
print(vk.get("value", ""))
PY
)"
          fi
        elif [ "$vk_active" != "1" ] || [ "$vk_allow_all" != "1" ]; then
          python3 - "$payload_file" "$BIFROST_READY_VK_NAME" <<'PY'
import json, sys
with open(sys.argv[1], "w", encoding="utf-8") as fh:
    json.dump({
        "name": sys.argv[2],
        "description": "Cloud dev readiness probe virtual key (HUGO dev-deploy)",
        "is_active": True,
        "allow_all_providers": True,
    }, fh)
PY
          local put_code=""
          put_code="$(bifrost_admin_request "$DEV_BIFROST_URL" "PUT" "/api/governance/virtual-keys/${vk_id}" "$payload_file" "$resp_file")"
          if [ "$put_code" != "200" ] && [ "$put_code" != "201" ]; then
            log "Phase (f): warning: failed to reactivate Bifrost virtual key '${BIFROST_READY_VK_NAME}' (HTTP ${put_code:-000}); not syncing inactive key"
            vk_val=""
          fi
        fi
        rm -f "$resp_file" "$payload_file"
        if [ -n "$vk_val" ]; then
          DEV_BIFROST_VK="$vk_val"
          mask_secret "$DEV_BIFROST_VK"
          gsm_put_secret_if_changed "$BIFROST_VK_SECRET_ID" "$DEV_BIFROST_VK" \
            || log "Phase (f): warning: failed to sync ${BIFROST_VK_SECRET_ID} to Secret Manager; continuing with live virtual key"
          log "Phase (f): Provisioned Bifrost virtual key '${BIFROST_READY_VK_NAME}' and synced ${BIFROST_VK_SECRET_ID}"
          return 0
        fi
      fi
      rm -f "$resp_file" "$payload_file"
    fi
  fi

  if gsm_has_enabled_version "$BIFROST_VK_SECRET_ID"; then
    DEV_BIFROST_VK="$(gsm_access_latest "$BIFROST_VK_SECRET_ID")"
    mask_secret "$DEV_BIFROST_VK"
  fi
}

mask_secret() {
  local val="${1:-}"
  if [ "${GITHUB_ACTIONS:-}" = "true" ] && [ -n "$val" ]; then
    printf '::add-mask::%s\n' "$val"
  fi
}

curl_cfg_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'
}

gsm_has_enabled_version() {
  local secret_id="$1"
  local ver=""
  ver="$("$GCLOUD_BIN" secrets versions list "$secret_id" \
    --project="$PROJECT_ID" \
    --filter='state=ENABLED' \
    --format='value(name)' \
    --limit=1 2>/dev/null | tr -d '[:space:]' || true)"
  [ -n "$ver" ]
}

gsm_access_latest() {
  local secret_id="$1"
  "$GCLOUD_BIN" secrets versions access latest \
    --secret="$secret_id" \
    --project="$PROJECT_ID" 2>/dev/null | tr -d '\r\n' || true
}

gsm_put_secret_if_changed() {
  local secret_id="$1"
  local value="$2"
  if ! "$GCLOUD_BIN" secrets describe "$secret_id" --project="$PROJECT_ID" >/dev/null 2>&1; then
    "$GCLOUD_BIN" secrets create "$secret_id" \
      --project="$PROJECT_ID" \
      --replication-policy=automatic >/dev/null 2>"${work_dir}/gsm-create.err" || {
      if ! "$GCLOUD_BIN" secrets describe "$secret_id" --project="$PROJECT_ID" >/dev/null 2>&1; then
        redact_stream <"${work_dir}/gsm-create.err" >&2 || true
        return 1
      fi
    }
  fi
  if gsm_has_enabled_version "$secret_id"; then
    local existing=""
    existing="$(gsm_access_latest "$secret_id")"
    if [ "$existing" = "$value" ]; then
      unset existing
      return 0
    fi
    unset existing
  fi
  printf '%s' "$value" | "$GCLOUD_BIN" secrets versions add "$secret_id" \
    --project="$PROJECT_ID" \
    --data-file=- >/dev/null 2>"${work_dir}/gsm-add.err" || {
    redact_stream <"${work_dir}/gsm-add.err" >&2 || true
    return 1
  }
}

# Ensures a strong dev bootstrap admin password exists in Secret Manager (`hugo-admin-password`
# and canonical CR-022/S41 manifest secret `hugo-bootstrap-admin-password`), grants `hugo-cloud-api`
# GSA secretAccessor on both when present, and loads it into DEV_ADMIN_PASSWORD without ever
# printing it or placing it on argv.
ensure_dev_admin_password() {
  local api_gsa="${HUGO_API_GSA:-${TF_API_GSA:-hugo-${ENV_NAME}-api@${PROJECT_ID}.iam.gserviceaccount.com}}"
  sync_bootstrap_admin_secret_mirror() {
    local val="$1"
    if [ -n "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID" ] && [ "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID" != "$ADMIN_PASSWORD_SECRET_ID" ]; then
      gsm_put_secret_if_changed "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID" "$val" \
        || log "warning: failed to mirror ${ADMIN_PASSWORD_SECRET_ID} to ${BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID}"
      "$GCLOUD_BIN" secrets add-iam-policy-binding "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID" \
        --project="$PROJECT_ID" \
        --member="serviceAccount:${api_gsa}" \
        --role="roles/secretmanager.secretAccessor" >/dev/null 2>&1 || true
    fi
  }
  if [ -n "$DEV_ADMIN_PASSWORD" ]; then
    mask_secret "$DEV_ADMIN_PASSWORD"
    return 0
  fi
  if gsm_has_enabled_version "$ADMIN_PASSWORD_SECRET_ID"; then
    DEV_ADMIN_PASSWORD="$(gsm_access_latest "$ADMIN_PASSWORD_SECRET_ID")"
    if [ -n "$DEV_ADMIN_PASSWORD" ]; then
      mask_secret "$DEV_ADMIN_PASSWORD"
      "$GCLOUD_BIN" secrets add-iam-policy-binding "$ADMIN_PASSWORD_SECRET_ID" \
        --project="$PROJECT_ID" \
        --member="serviceAccount:${api_gsa}" \
        --role="roles/secretmanager.secretAccessor" >/dev/null 2>&1 || true
      sync_bootstrap_admin_secret_mirror "$DEV_ADMIN_PASSWORD"
      return 0
    fi
  fi
  if [ -n "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID" ] && [ "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID" != "$ADMIN_PASSWORD_SECRET_ID" ] && gsm_has_enabled_version "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID"; then
    DEV_ADMIN_PASSWORD="$(gsm_access_latest "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID")"
    if [ -n "$DEV_ADMIN_PASSWORD" ]; then
      mask_secret "$DEV_ADMIN_PASSWORD"
      gsm_put_secret_if_changed "$ADMIN_PASSWORD_SECRET_ID" "$DEV_ADMIN_PASSWORD" || true
      "$GCLOUD_BIN" secrets add-iam-policy-binding "$ADMIN_PASSWORD_SECRET_ID" \
        --project="$PROJECT_ID" \
        --member="serviceAccount:${api_gsa}" \
        --role="roles/secretmanager.secretAccessor" >/dev/null 2>&1 || true
      "$GCLOUD_BIN" secrets add-iam-policy-binding "$BOOTSTRAP_ADMIN_PASSWORD_SECRET_ID" \
        --project="$PROJECT_ID" \
        --member="serviceAccount:${api_gsa}" \
        --role="roles/secretmanager.secretAccessor" >/dev/null 2>&1 || true
      return 0
    fi
  fi
  local generated=""
  generated="$(python3 -c 'import secrets; print(secrets.token_urlsafe(24))')"
  [ -n "$generated" ] || die "failed to generate bootstrap admin password"
  mask_secret "$generated"
  gsm_put_secret_if_changed "$ADMIN_PASSWORD_SECRET_ID" "$generated" \
    || die "failed to bootstrap Secret Manager secret '${ADMIN_PASSWORD_SECRET_ID}' in project ${PROJECT_ID}"
  "$GCLOUD_BIN" secrets add-iam-policy-binding "$ADMIN_PASSWORD_SECRET_ID" \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${api_gsa}" \
    --role="roles/secretmanager.secretAccessor" >/dev/null 2>&1 || true
  sync_bootstrap_admin_secret_mirror "$generated"
  DEV_ADMIN_PASSWORD="$generated"
  unset generated
  log "Bootstrapped Secret Manager secret ${ADMIN_PASSWORD_SECRET_ID} in project ${PROJECT_ID}"
}

# Idempotently ensures the GCP-secret-gated sign-up secret (`hugo-signup-secret`)
# has an enabled Secret Manager version on dev and grants `hugo-cloud-api` GSA
# secretAccessor without ever printing the secret value (CR-042).
ensure_dev_signup_secret() {
  [ -n "${SIGNUP_SECRET_ID:-}" ] || return 0
  local api_gsa="${HUGO_API_GSA:-${TF_API_GSA:-hugo-${ENV_NAME}-api@${PROJECT_ID}.iam.gserviceaccount.com}}"
  if gsm_has_enabled_version "$SIGNUP_SECRET_ID"; then
    "$GCLOUD_BIN" secrets add-iam-policy-binding "$SIGNUP_SECRET_ID" \
      --project="$PROJECT_ID" \
      --member="serviceAccount:${api_gsa}" \
      --role="roles/secretmanager.secretAccessor" >/dev/null 2>&1 || true
    return 0
  fi
  local generated=""
  generated="$(python3 -c 'import secrets; print(secrets.token_hex(32))')"
  [ -n "$generated" ] || die "failed to generate signup secret"
  mask_secret "$generated"
  gsm_put_secret_if_changed "$SIGNUP_SECRET_ID" "$generated" \
    || die "failed to bootstrap Secret Manager secret '${SIGNUP_SECRET_ID}' in project ${PROJECT_ID}"
  "$GCLOUD_BIN" secrets add-iam-policy-binding "$SIGNUP_SECRET_ID" \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${api_gsa}" \
    --role="roles/secretmanager.secretAccessor" >/dev/null 2>&1 || true
  unset generated
  log "Bootstrapped Secret Manager secret ${SIGNUP_SECRET_ID} in project ${PROJECT_ID}"
}

make_ram_dir() {
  local base="$work_dir"
  if [ -d "/dev/shm" ] && [ -w "/dev/shm" ]; then
    base="/dev/shm"
  fi
  local d=""
  d="$(mktemp -d "${base}/hugo-seal.XXXXXX")"
  chmod 700 "$d"
  printf '%s\n' "$d" >>"${work_dir}/ram_dirs.list"
  printf '%s' "$d"
}

# Ensures an RSA-4096 seal keypair exists in GCP Secret Manager (`hugo-bootstrap-seal-privkey`,
# private key NEVER printed or exported) and exports ONLY the public key PEM to SEAL_PUBKEY_OUT
# and verification/dev-deploy/seal-pubkey.pem for asymmetric secret sealing.
ensure_seal_keypair() {
  command -v "$OPENSSL_BIN" >/dev/null 2>&1 || die "openssl is required for asymmetric seal bootstrap"
  local ram_dir="" priv_file="" pub_file=""
  ram_dir="$(make_ram_dir)"
  priv_file="${ram_dir}/seal-privkey.pem"
  pub_file="${ram_dir}/seal-pubkey.pem"

  if gsm_has_enabled_version "$SEAL_PRIVKEY_SECRET_ID"; then
    (
      umask 077
      "$GCLOUD_BIN" secrets versions access latest \
        --secret="$SEAL_PRIVKEY_SECRET_ID" \
        --project="$PROJECT_ID" >"$priv_file" 2>"${work_dir}/seal-get.err"
    ) || {
      rm -rf "$ram_dir"
      redact_stream <"${work_dir}/seal-get.err" >&2 || true
      die "failed to read existing seal private key from Secret Manager (${SEAL_PRIVKEY_SECRET_ID})"
    }
    log "Loaded existing RSA seal keypair from Secret Manager (${SEAL_PRIVKEY_SECRET_ID})"
  else
    (
      umask 077
      "$OPENSSL_BIN" genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:4096 -out "$priv_file" 2>"${work_dir}/seal-gen.err"
    ) || {
      rm -rf "$ram_dir"
      redact_stream <"${work_dir}/seal-gen.err" >&2 || true
      die "failed to generate RSA-4096 seal private key"
    }
    if ! "$GCLOUD_BIN" secrets describe "$SEAL_PRIVKEY_SECRET_ID" --project="$PROJECT_ID" >/dev/null 2>&1; then
      "$GCLOUD_BIN" secrets create "$SEAL_PRIVKEY_SECRET_ID" \
        --project="$PROJECT_ID" \
        --replication-policy=automatic >/dev/null 2>"${work_dir}/seal-create.err" || {
        if ! "$GCLOUD_BIN" secrets describe "$SEAL_PRIVKEY_SECRET_ID" --project="$PROJECT_ID" >/dev/null 2>&1; then
          rm -rf "$ram_dir"
          redact_stream <"${work_dir}/seal-create.err" >&2 || true
          die "failed to create Secret Manager secret ${SEAL_PRIVKEY_SECRET_ID}"
        fi
      }
    fi
    "$GCLOUD_BIN" secrets versions add "$SEAL_PRIVKEY_SECRET_ID" \
      --project="$PROJECT_ID" \
      --data-file=- <"$priv_file" >/dev/null 2>"${work_dir}/seal-add.err" || {
      rm -rf "$ram_dir"
      redact_stream <"${work_dir}/seal-add.err" >&2 || true
      die "failed to store RSA seal private key in Secret Manager (${SEAL_PRIVKEY_SECRET_ID})"
    }
    log "Generated RSA-4096 seal keypair and stored private key in Secret Manager (${SEAL_PRIVKEY_SECRET_ID})"
  fi

  "$OPENSSL_BIN" pkey -in "$priv_file" -pubout -out "$pub_file" 2>"${work_dir}/seal-pub.err" || {
    rm -rf "$ram_dir"
    redact_stream <"${work_dir}/seal-pub.err" >&2 || true
    die "failed to derive RSA seal public key PEM"
  }
  rm -f "$priv_file"

  mkdir -p "$(dirname "$SEAL_PUBKEY_OUT")" "${REPO_ROOT}/verification/dev-deploy"
  cp "$pub_file" "$SEAL_PUBKEY_OUT"
  if [ "$SEAL_PUBKEY_OUT" != "${REPO_ROOT}/verification/dev-deploy/seal-pubkey.pem" ]; then
    cp "$pub_file" "${REPO_ROOT}/verification/dev-deploy/seal-pubkey.pem"
  fi
  rm -rf "$ram_dir"
  log "Exported RSA seal public key PEM to ${SEAL_PUBKEY_OUT}"
}

# Grants `roles/secretmanager.secretAccessor` on `hugo-google-oidc-client-secret` to the
# `hugo-cloud-api` workload GSA by invoking `gcloud secrets add-iam-policy-binding` directly
# (no `describe` prechecks that could mask PERMISSION_DENIED or auth failures).
#
# Modes:
#   --strict            (default) Any non-zero gcloud exit prints redacted stderr and fails.
#   --allow-missing-gsa Permits ONLY an explicit missing-service-account error before first
#                       `tf-apply` (e.g. `--unseal-only`); PERMISSION_DENIED, UNAUTHENTICATED,
#                       and all other errors print redacted stderr and fail.
ensure_google_oidc_secret_accessor_iam() {
  local mode="${1:---strict}"
  case "$mode" in
    --strict|--allow-missing-gsa) ;;
    *) die "ensure_google_oidc_secret_accessor_iam: invalid mode '${mode}'" ;;
  esac

  local api_gsa="${HUGO_API_GSA:-${TF_API_GSA:-hugo-${ENV_NAME}-api@${PROJECT_ID}.iam.gserviceaccount.com}}"
  local iam_err="${work_dir}/oidc-iam.err"
  : >"$iam_err"
  if "$GCLOUD_BIN" secrets add-iam-policy-binding "$GOOGLE_OIDC_CLIENT_SECRET_ID" \
    --project="$PROJECT_ID" \
    --member="serviceAccount:${api_gsa}" \
    --role="roles/secretmanager.secretAccessor" >/dev/null 2>"$iam_err"; then
    return 0
  fi

  if [ "$mode" = "--allow-missing-gsa" ]; then
    if grep -qiE '(does not exist|NOT_FOUND)' "$iam_err" \
      && ! grep -qiE '(PERMISSION_DENIED|UNAUTHENTICATED|FORBIDDEN|denied|unauthorized|Secret \[)' "$iam_err" \
      && { grep -Fq "$api_gsa" "$iam_err" || grep -qiE '(service account|serviceAccount)' "$iam_err"; }; then
      log "Skipping secretAccessor binding on ${GOOGLE_OIDC_CLIENT_SECRET_ID}: service account ${api_gsa} does not exist yet (Terraform module.data will bind on tf-apply)"
      return 0
    fi
  fi

  redact_stream <"$iam_err" >&2 || true
  die "failed to grant roles/secretmanager.secretAccessor on ${GOOGLE_OIDC_CLIENT_SECRET_ID} to ${api_gsa}"
}

# Unseals `.deploy/sealed-google-oidc-secret.b64` in RAM using `hugo-bootstrap-seal-privkey` from
# GCP Secret Manager and stores the plaintext client secret (no trailing newline, masked) into
# `hugo-google-oidc-client-secret`, plus stores non-secret `client_id` into `hugo-google-oidc-client-id`.
unseal_google_oidc_secrets_if_present() {
  local cid_to_store=""
  if [ -n "$GOOGLE_OIDC_CLIENT_ID" ] && [ "$GOOGLE_OIDC_CLIENT_ID" != "hugo-web-google" ]; then
    cid_to_store="$GOOGLE_OIDC_CLIENT_ID"
  elif [ -r "$SEAL_GOOGLE_OIDC_CLIENT_ID_FILE" ]; then
    cid_to_store="$(tr -d '\r\n[:space:]' <"$SEAL_GOOGLE_OIDC_CLIENT_ID_FILE")"
  fi
  if [ -n "$cid_to_store" ] && [ "$cid_to_store" != "hugo-web-google" ]; then
    gsm_put_secret_if_changed "$GOOGLE_OIDC_CLIENT_ID_SECRET" "$cid_to_store" \
      || die "failed to store ${GOOGLE_OIDC_CLIENT_ID_SECRET} in Secret Manager (${PROJECT_ID})"
    log "Ensured Secret Manager secret ${GOOGLE_OIDC_CLIENT_ID_SECRET} is synced in ${PROJECT_ID}"
  fi

  if [ ! -r "$SEALED_GOOGLE_OIDC_SECRET_FILE" ]; then
    if gsm_has_enabled_version "$GOOGLE_OIDC_CLIENT_SECRET_ID"; then
      ensure_google_oidc_secret_accessor_iam --allow-missing-gsa
    fi
    return 0
  fi
  if [ "$FORCE_ROTATE_SEALED_OIDC_SECRET" != "1" ] && gsm_has_enabled_version "$GOOGLE_OIDC_CLIENT_SECRET_ID"; then
    ensure_google_oidc_secret_accessor_iam --allow-missing-gsa
    log "Secret Manager secret ${GOOGLE_OIDC_CLIENT_SECRET_ID} already has an enabled version; skipping unseal (set FORCE_ROTATE_SEALED_OIDC_SECRET=1 to rotate)"
    return 0
  fi
  command -v "$OPENSSL_BIN" >/dev/null 2>&1 || die "openssl is required to unseal ${SEALED_GOOGLE_OIDC_SECRET_FILE}"

  local ram_dir="" priv_file="" cipher_file="" plain_secret=""
  ram_dir="$(make_ram_dir)"
  priv_file="${ram_dir}/seal-privkey.pem"
  cipher_file="${ram_dir}/sealed.bin"

  (
    umask 077
    "$GCLOUD_BIN" secrets versions access latest \
      --secret="$SEAL_PRIVKEY_SECRET_ID" \
      --project="$PROJECT_ID" >"$priv_file" 2>"${work_dir}/unseal-get.err"
  ) || {
    rm -rf "$ram_dir"
    redact_stream <"${work_dir}/unseal-get.err" >&2 || true
    die "failed to read seal private key ${SEAL_PRIVKEY_SECRET_ID} from Secret Manager"
  }

  (
    umask 077
    python3 - "$SEALED_GOOGLE_OIDC_SECRET_FILE" "$cipher_file" <<'PY'
import base64, pathlib, sys
raw = pathlib.Path(sys.argv[1]).read_text(encoding="utf-8").strip()
pathlib.Path(sys.argv[2]).write_bytes(base64.b64decode(raw))
PY
  ) || {
    rm -rf "$ram_dir"
    die "failed to base64-decode ${SEALED_GOOGLE_OIDC_SECRET_FILE}"
  }

  plain_secret="$("$OPENSSL_BIN" pkeyutl -decrypt \
    -inkey "$priv_file" \
    -in "$cipher_file" \
    -pkeyopt rsa_padding_mode:oaep \
    -pkeyopt rsa_oaep_md:sha256 2>"${work_dir}/unseal-dec.err" | tr -d '\r\n')" || {
    rm -rf "$ram_dir"
    redact_stream <"${work_dir}/unseal-dec.err" >&2 || true
    die "failed to RSA-OAEP decrypt ${SEALED_GOOGLE_OIDC_SECRET_FILE}"
  }
  rm -rf "$ram_dir"
  [ -n "$plain_secret" ] || die "unsealed Google OIDC client secret was empty"
  mask_secret "$plain_secret"

  gsm_put_secret_if_changed "$GOOGLE_OIDC_CLIENT_SECRET_ID" "$plain_secret" || {
    unset plain_secret
    die "failed to store unsealed secret into ${GOOGLE_OIDC_CLIENT_SECRET_ID}"
  }
  unset plain_secret
  ensure_google_oidc_secret_accessor_iam --allow-missing-gsa
  log "Unsealed and stored ${GOOGLE_OIDC_CLIENT_SECRET_ID} version in Secret Manager (${PROJECT_ID})"
}

# Checks GCP Secret Manager (`hugo-517401`) for BOTH `hugo-google-oidc-client-id` (or explicit
# non-placeholder caller override) AND `hugo-google-oidc-client-secret` with ENABLED versions.
# Only when BOTH are present is DEV_GOOGLE_OIDC_READY=1; otherwise Google OIDC is disabled on dev.
resolve_dev_google_oidc_secrets() {
  DEV_GOOGLE_OIDC_CLIENT_ID=""
  DEV_GOOGLE_OIDC_SECRET_ENABLED="0"
  DEV_GOOGLE_OIDC_READY="0"

  if gsm_has_enabled_version "$GOOGLE_OIDC_CLIENT_SECRET_ID"; then
    DEV_GOOGLE_OIDC_SECRET_ENABLED="1"
  fi

  local cid="$GOOGLE_OIDC_CLIENT_ID"
  if [ -z "$cid" ] || [ "$cid" = "hugo-web-google" ]; then
    cid=""
    if gsm_has_enabled_version "$GOOGLE_OIDC_CLIENT_ID_SECRET"; then
      cid="$(gsm_access_latest "$GOOGLE_OIDC_CLIENT_ID_SECRET")"
    fi
  fi
  if [ "$cid" = "hugo-web-google" ]; then
    cid=""
  fi
  DEV_GOOGLE_OIDC_CLIENT_ID="$cid"

  if [ -n "$DEV_GOOGLE_OIDC_CLIENT_ID" ] && [ "$DEV_GOOGLE_OIDC_SECRET_ENABLED" = "1" ]; then
    DEV_GOOGLE_OIDC_READY="1"
  fi
}

patch_oidc_provider() {
  local api_base="$1"
  local provider_id="$2"
  local payload_file="$3"
  local auth_cfg="$4"
  local resp_body="$5"
  local idem_key="dev-deploy-oidc-${provider_id}-$(date -u +%Y%m%dT%H%M%SZ)-$$"
  "$CURL_BIN" -sS --max-time 15 \
    -X PATCH \
    -K "$auth_cfg" \
    -H "Content-Type: application/json" \
    -H "Idempotency-Key: ${idem_key}" \
    --data @"$payload_file" \
    -o "$resp_body" \
    -w '%{http_code}' \
    "${api_base}/api/v1/oidc-providers/${provider_id}" 2>"${work_dir}/oidc-patch.err" || echo "000"
}

reconcile_cloud_google_oidc() {
  local api_base="$1"
  local auth_cfg="${work_dir}/oidc-patch.curl"
  local list_body="${work_dir}/oidc-list.json"
  local payload_file="${work_dir}/oidc-patch.json"
  local resp_body="${work_dir}/oidc-patch-resp.json"
  mint_dev_token_header_file "owner@acme.test" "acme" "$auth_cfg"

  local list_code=""
  list_code="$("$CURL_BIN" -sS --max-time 15 -K "$auth_cfg" -o "$list_body" -w '%{http_code}' "${api_base}/api/v1/oidc-providers" 2>"${work_dir}/oidc-list.err" || echo "000")"
  if [ "$list_code" != "200" ]; then
    redact_stream <"${work_dir}/oidc-list.err" >&2 || true
    die "GET ${api_base}/api/v1/oidc-providers returned HTTP ${list_code}; refusing to skip OIDC provider cleanup"
  fi

  local fake_ids="" google_ids="" has_canonical_google="0" stray_google_enabled_ids=""
  {
    IFS= read -r fake_ids || true
    IFS= read -r google_ids || true
    IFS= read -r has_canonical_google || true
    IFS= read -r stray_google_enabled_ids || true
  } <<<"$(python3 - "$list_body" "$GOOGLE_OIDC_PROVIDER_ID" <<'PY' 2>/dev/null || printf '\n\n0\n\n'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
items = doc.get("items") if isinstance(doc, dict) else []
if not isinstance(items, list):
    items = []
canonical = sys.argv[2]
fake_enabled = []
google_enabled = []
stray_google_enabled = []
has_canon = "0"
for item in items:
    if not isinstance(item, dict):
        continue
    pid = str(item.get("id") or "").strip()
    idp = str(item.get("idp") or "").strip().lower()
    enabled = bool(item.get("enabled"))
    if pid == canonical:
        has_canon = "1"
    if idp == "fake" and enabled and pid:
        fake_enabled.append(pid)
    if (idp == "google" or pid == canonical) and enabled and pid:
        google_enabled.append(pid)
    if idp == "google" and enabled and pid and pid != canonical:
        stray_google_enabled.append(pid)

print(" ".join(fake_enabled))
print(" ".join(google_enabled))
print(has_canon)
print(" ".join(stray_google_enabled))
PY
)"

  # Always disable any enabled `idp=fake` provider on non-local ENV=dev so `/login` never renders Fake IdP.
  if [ -n "$fake_ids" ]; then
    printf '{"enabled":false}\n' >"$payload_file"
    local fid="" fcode=""
    for fid in $fake_ids; do
      fcode="$(patch_oidc_provider "$api_base" "$fid" "$payload_file" "$auth_cfg" "$resp_body")"
      if [ "$fcode" != "200" ] && [ "$fcode" != "404" ]; then
        rm -f "$auth_cfg" "$payload_file" "$list_body"
        redact_stream <"${work_dir}/oidc-patch.err" >&2 || true
        redact_stream <"$resp_body" >&2 || true
        die "Phase (e): disabling fake OIDC provider ${fid} failed with HTTP ${fcode}"
      fi
      log "Phase (e): Disabled non-local fake OIDC provider ${fid}"
    done
  fi

  if [ "$DEV_GOOGLE_OIDC_READY" = "1" ]; then
    ensure_google_oidc_secret_accessor_iam --strict

    # Disable any stray enabled non-canonical `idp=google` rows first to prevent 409 ErrDuplicateEnabledIDP
    # and ensure only canonical seeded row 01J00000000000000000000281 (provider_preset='google', jit_provision=true)
    # serves Google SSO.
    if [ -n "$stray_google_enabled_ids" ]; then
      printf '{"enabled":false}\n' >"$payload_file"
      local egid="" egcode=""
      for egid in $stray_google_enabled_ids; do
        egcode="$(patch_oidc_provider "$api_base" "$egid" "$payload_file" "$auth_cfg" "$resp_body")"
        if [ "$egcode" != "200" ] && [ "$egcode" != "404" ]; then
          rm -f "$auth_cfg" "$payload_file" "$list_body"
          redact_stream <"${work_dir}/oidc-patch.err" >&2 || true
          redact_stream <"$resp_body" >&2 || true
          die "Phase (e): disabling stray non-canonical Google OIDC provider ${egid} failed with HTTP ${egcode}"
        fi
        log "Phase (e): Disabled stray non-canonical Google OIDC provider ${egid}"
      done
    fi

    # UpdateOidcProvider / providers.Store.Put ignore provider_preset and jit_provision on PATCH/POST,
    # so ONLY canonical seeded row 01J00000000000000000000281 (seed/manifests/281-google-oidc-preset.yaml)
    # carries provider_preset='google' and jit_provision=true in Cloud SQL. Fail closed if absent.
    if [ "$list_code" = "200" ] && [ "$has_canonical_google" != "1" ]; then
      rm -f "$auth_cfg" "$payload_file" "$list_body"
      die "Phase (e): canonical seeded Google OIDC preset row ${GOOGLE_OIDC_PROVIDER_ID} not found in GET /api/v1/oidc-providers; refusing non-canonical or POST fallback because only seed/manifests/281-google-oidc-preset.yaml preserves provider_preset='google' and jit_provision=true — run 'make cloud-seed ENV=${ENV_NAME}' first"
    fi

    # `internal/secrets/gsm/gsm.go` resolves `gsm:<secret-id>` against GOOGLE_CLOUD_PROJECT (`hugo-517401`)
    # directly as `/v1/projects/<project>/secrets/<secret-id>/versions/latest:access`.
    local target_secret_ref="gsm:${GOOGLE_OIDC_CLIENT_SECRET_ID}"
    python3 - "$payload_file" "$DEV_GOOGLE_OIDC_CLIENT_ID" "$target_secret_ref" "$PUBLIC_BASE_URL" <<'PY'
import json, sys
out, cid, sref, base = sys.argv[1:5]
payload = {
    "issuer": "https://accounts.google.com",
    "client_id": cid,
    "secret_ref": sref,
    "redirect_uris": [
        f"{base}/api/v1/auth/sso/callback",
        f"{base}/",
    ],
    "enabled": True,
}
with open(out, "w", encoding="utf-8") as fh:
    json.dump(payload, fh)
PY
    local code=""
    code="$(patch_oidc_provider "$api_base" "$GOOGLE_OIDC_PROVIDER_ID" "$payload_file" "$auth_cfg" "$resp_body")"
    rm -f "$auth_cfg" "$payload_file" "$list_body"
    if [ "$code" = "404" ]; then
      die "Phase (e): canonical Google OIDC preset row ${GOOGLE_OIDC_PROVIDER_ID} returned HTTP 404; refusing non-canonical or POST fallback because only seed/manifests/281-google-oidc-preset.yaml preserves provider_preset='google' and jit_provision=true — run 'make cloud-seed ENV=${ENV_NAME}' first"
    fi
    if [ "$code" != "200" ]; then
      redact_stream <"${work_dir}/oidc-patch.err" >&2 || true
      redact_stream <"$resp_body" >&2 || true
      die "Phase (e): reconciling canonical Google OIDC provider ${GOOGLE_OIDC_PROVIDER_ID} failed with HTTP ${code}"
    fi

    # Verify public auth-providers discovery advertises idp=google (and provider_preset=google /
    # jit_provision=true when populated by hugo-cloud-api). Pre-CR-022 servers without the route
    # return 404/501 and are tolerated; malformed 200 JSON, missing idp=google, or 5xx fails closed.
    local pub_body="${work_dir}/auth-providers.json"
    local pub_code=""
    pub_code="$("$CURL_BIN" -sS --max-time 15 -o "$pub_body" -w '%{http_code}' "${api_base}/api/v1/auth/providers" 2>"${work_dir}/auth-providers.err" || echo "000")"
    if [ "$pub_code" = "200" ]; then
      if ! python3 - "$pub_body" <<'PY'; then
import json, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
except (OSError, ValueError):
    sys.exit(1)
if not isinstance(doc, dict):
    sys.exit(1)
items = doc.get("items") if isinstance(doc.get("items"), list) else doc.get("providers")
if not isinstance(items, list):
    sys.exit(1)
google_ok = False
for p in items:
    if not isinstance(p, dict):
        continue
    if str(p.get("idp") or "").strip().lower() != "google":
        continue
    if "provider_preset" in p and str(p.get("provider_preset") or "").strip().lower() != "google":
        continue
    if "jit_provision" in p and p.get("jit_provision") is not True:
        continue
    google_ok = True
    break
if not google_ok:
    sys.exit(1)
PY
        redact_stream <"$pub_body" >&2 || true
        rm -f "$pub_body"
        die "Phase (e): GET /api/v1/auth/providers returned HTTP 200 without idp=google (preset=google, jit_provision=true) after enabling ${GOOGLE_OIDC_PROVIDER_ID}"
      fi
    elif [ "$pub_code" != "404" ] && [ "$pub_code" != "501" ]; then
      redact_stream <"${work_dir}/auth-providers.err" >&2 || true
      redact_stream <"$pub_body" >&2 || true
      rm -f "$pub_body"
      die "Phase (e): GET /api/v1/auth/providers verification failed with HTTP ${pub_code} after enabling ${GOOGLE_OIDC_PROVIDER_ID}"
    fi
    rm -f "$pub_body"
    log "Phase (e): Reconciled canonical cloud Google OIDC provider ${GOOGLE_OIDC_PROVIDER_ID} (issuer=https://accounts.google.com, redirect_uris=[${PUBLIC_BASE_URL}/api/v1/auth/sso/callback, ${PUBLIC_BASE_URL}/], secret_ref=${target_secret_ref}, enabled=true)"
  else
    # Either hugo-google-oidc-client-id or hugo-google-oidc-client-secret is absent in Secret Manager:
    # disable idp=google so /login never renders a broken Google SSO button.
    printf '{"enabled":false}\n' >"$payload_file"
    local disable_targets="$google_ids"
    if [ -z "$disable_targets" ] && [ "$has_canonical_google" = "1" ]; then
      disable_targets="$GOOGLE_OIDC_PROVIDER_ID"
    fi
    if [ -z "$disable_targets" ] && [ "$list_code" != "200" ]; then
      disable_targets="$GOOGLE_OIDC_PROVIDER_ID"
    fi
    local gid="" gcode=""
    for gid in $disable_targets; do
      gcode="$(patch_oidc_provider "$api_base" "$gid" "$payload_file" "$auth_cfg" "$resp_body")"
      if [ "$gcode" != "200" ] && [ "$gcode" != "404" ]; then
        rm -f "$auth_cfg" "$payload_file" "$list_body"
        redact_stream <"${work_dir}/oidc-patch.err" >&2 || true
        redact_stream <"$resp_body" >&2 || true
        die "Phase (e): disabling Google OIDC provider ${gid} failed with HTTP ${gcode}"
      fi
    done
    rm -f "$auth_cfg" "$payload_file" "$list_body"
    log "Phase (e): Google OIDC secrets incomplete in Secret Manager (${GOOGLE_OIDC_CLIENT_ID_SECRET} / ${GOOGLE_OIDC_CLIENT_SECRET_ID}); ensured idp=google enabled=false on ENV=${ENV_NAME}"
  fi
}

# Phase (e): Unseal any staged Google OIDC secret, bootstrap dev admin password, run idempotent
# in-cluster dev seed, and reconcile cloud OIDC providers.
run_seed() {
  if [ "$CLOUD_SEED" != "1" ]; then
    log "Phase (e): Skipping cloud-seed (CLOUD_SEED=${CLOUD_SEED})"
    return 0
  fi

  ensure_kubeconfig
  unseal_google_oidc_secrets_if_present
  ensure_dev_admin_password
  ensure_dev_signup_secret
  resolve_dev_google_oidc_secrets

  local seed_google_cid=""
  if [ "$DEV_GOOGLE_OIDC_READY" = "1" ]; then
    seed_google_cid="$DEV_GOOGLE_OIDC_CLIENT_ID"
  fi

  log "Phase (e): Running idempotent make cloud-seed ENV=${ENV_NAME} (admin_email=${DEV_ADMIN_EMAIL}, google_oidc_ready=${DEV_GOOGLE_OIDC_READY})"
  HUGO_BOOTSTRAP_ADMIN_PASSWORD="$DEV_ADMIN_PASSWORD" \
  HUGO_BOOTSTRAP_ADMIN_EMAIL="$DEV_ADMIN_EMAIL" \
  HUGO_GOOGLE_OIDC_CLIENT_ID="$seed_google_cid" \
    "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" cloud-seed \
      ENV="$ENV_NAME" \
      PROJECT="$PROJECT_ID" \
      TF_DIR="$TF_ENV_DIR" \
      NO_IMPERSONATE="$NO_IMPERSONATE"

  if [ "$SITE_DOMAIN" != "hugo.localtest.me" ] && [ "$SKIP_GOOGLE_OIDC_RECONCILE" != "1" ]; then
    open_cloud_oidc_api_base
    reconcile_cloud_google_oidc "$CLOUD_OIDC_API_BASE"
    close_cloud_oidc_api_base
  fi
}

# Phase (f): Poll Google Certificate Manager ACTIVE + verified HTTPS /healthz, then run make ready + public smoke.
wait_for_tls_and_https() {
  local cert_name="${EDGE_CERT_NAME:-${TF_EDGE_CERT_NAME:-hugo-${ENV_NAME}-edge-cert}}"
  log "Phase (f): Polling Certificate Manager '${cert_name}' and ${PUBLIC_BASE_URL}/healthz (timeout=${TLS_TIMEOUT_SEC}s, interval=${TLS_POLL_INTERVAL_SEC}s)"
  local start_ts now_ts elapsed state http_code
  start_ts="$(date +%s)"
  while true; do
    now_ts="$(date +%s)"
    elapsed=$((now_ts - start_ts))
    state="$("$GCLOUD_BIN" certificate-manager certificates describe "$cert_name" \
      --location=global \
      --project="$PROJECT_ID" \
      --format='value(managed.state)' 2>/dev/null | tr -d '[:space:]' | tr '[:lower:]' '[:upper:]' || true)"
    [ -n "$state" ] || state="UNKNOWN"

    http_code="$("$CURL_BIN" -sS --max-time 10 -o /dev/null -w '%{http_code}' "${PUBLIC_BASE_URL}/healthz" 2>/dev/null || echo "000")"
    log "Phase (f): elapsed=${elapsed}s/${TLS_TIMEOUT_SEC}s cert=${cert_name} state=${state} https_healthz=${http_code}"

    if [ "$state" = "ACTIVE" ] && [ "$http_code" = "200" ]; then
      log "Phase (f): Public TLS is ACTIVE and ${PUBLIC_BASE_URL}/healthz returned 200"
      return 0
    fi
    if [ "$state" = "FAILED" ]; then
      die "Certificate Manager certificate ${cert_name} entered FAILED state"
    fi
    if [ "$elapsed" -ge "$TLS_TIMEOUT_SEC" ]; then
      die "timed out after ${TLS_TIMEOUT_SEC}s waiting for TLS ACTIVE + HTTPS 200 on ${PUBLIC_BASE_URL}/healthz (last state=${state}, http=${http_code})"
    fi
    sleep "$TLS_POLL_INTERVAL_SEC"
  done
}

run_ready_and_public_smoke() {
  local rel_target="${RESOLVED_REL:-latest}"
  ensure_kubeconfig
  ensure_dev_bifrost_ready_env
  log "Phase (f): Running cloud_ready.sh (make ready ENV=${ENV_NAME})"
  local ready_args=(
    --env "$ENV_NAME"
    --project "$PROJECT_ID"
    --rel "$rel_target"
    --tf-envs-dir "$TF_ENVS_DIR"
    --tf-bin "$TF_BIN"
    --gcloud-bin "$GCLOUD_BIN"
    --make-bin "$MAKE_BIN"
  )
  [ "$NO_IMPERSONATE" != "1" ] || ready_args+=(--no-impersonate)
  [ -z "$RELEASES_BUCKET" ] || ready_args+=(--release-bucket "$RELEASES_BUCKET")
  local ready_rc=0
  local deploy_clean_logs_allowlist="${CLEAN_LOGS_ALLOWLIST:-}"
  if [ -z "$deploy_clean_logs_allowlist" ] && [ -z "${CLEAN_LOGS_ALLOWLIST_FILE:-}" ]; then
    # Narrow allowlist for expected benign post-deploy rollout & readiness-probe warnings:
    # - tun.tun_hub: emitted by hugo-cloud-hub when 10-cloud.sh/50-edge.sh probe /api/v1/tunnel
    # - Bifrost MCP / git binary / $schema / maxprocs / 4xx probe request completed: upstream Bifrost startup & 60-vertex partner-404 probes
    # - nginx "user" directive: non-root nginx container startup banner
    # - Liveness/Readiness/Startup probe failed, FailedScheduling, otel Exporting failed, telemetry export dropped: transient GKE rollout transitions
    # - compute heartbeat metering failed: seeded dev accounts without live billing meter provider
    deploy_clean_logs_allowlist=$'tun\\.tun_hub\n\\[Bifrost MCP\\] the Bifrost MCP spec is unavailable\ngit binary not found .*marketplace routes disabled\ndoes not include a "\\$schema" location\nmaxprocs: Updating GOMAXPROCS=\ngcp:bifrost WARN request completed$\nthe "user" directive makes sense only if the master process runs with super-user privileges\nExporting failed\\. Dropping data\\.\ntelemetry export dropped; collector unreachable\ncompute heartbeat metering failed for account\n(?:Liveness|Readiness|Startup) probe failed:\n0/[0-9]+ nodes are available:'
  fi
  local deploy_clean_logs_since="${CLEAN_LOGS_SINCE_SECONDS:-}"
  if [ -z "$deploy_clean_logs_since" ] && [ -n "${DEPLOY_COMPLETED_EPOCH:-}" ]; then
    local now_epoch elapsed_since_deploy
    now_epoch="$(date +%s)"
    elapsed_since_deploy=$(( now_epoch - DEPLOY_COMPLETED_EPOCH ))
    if [ "$elapsed_since_deploy" -lt 30 ]; then
      elapsed_since_deploy=30
    elif [ "$elapsed_since_deploy" -gt 900 ]; then
      elapsed_since_deploy=900
    fi
    deploy_clean_logs_since="$elapsed_since_deploy"
    log "Phase (f): Scoping clean-logs window to ${deploy_clean_logs_since}s (post-Phase (d) rollout)"
  fi
  HUGO_BASE_URL="$PUBLIC_BASE_URL" \
  HUGO_API_URL="$PUBLIC_BASE_URL" \
  HUGO_OTLP_URL="${PUBLIC_BASE_URL}/otlp" \
  EDGE_APP_URL="$PUBLIC_BASE_URL" \
  EDGE_API_URL="$PUBLIC_BASE_URL" \
  EDGE_OTLP_URL="$PUBLIC_BASE_URL" \
  BLOBS_BUCKET="${BLOBS_BUCKET:-${TF_BLOBS_BUCKET}}" \
  PLUGINS_BUCKET="${PLUGINS_BUCKET:-${TF_PLUGINS_BUCKET}}" \
  INFERENCE_BIFROST_URL="${DEV_BIFROST_URL}" \
  BIFROST_VK="${DEV_BIFROST_VK}" \
  CLEAN_LOGS_ALLOWLIST="$deploy_clean_logs_allowlist" \
  CLEAN_LOGS_SINCE_SECONDS="${deploy_clean_logs_since:-900}" \
    bash "${REPO_ROOT}/scripts/deploy/cloud_ready.sh" "${ready_args[@]}" || ready_rc=$?
  close_bifrost_ready_tunnel
  if [ "$ready_rc" -ne 0 ]; then
    return "$ready_rc"
  fi

  log "Phase (f): Verifying public HTTPS endpoints over verified TLS on ${PUBLIC_BASE_URL}"
  local ep hdr body code ver
  for ep in "/healthz" "/api/v1/healthz?all=true" "/api/v1/public/platform-status" "/"; do
    hdr="${work_dir}/smoke.hdr"
    body="${work_dir}/smoke.body"
    code="$("$CURL_BIN" -sS --max-time 15 -D "$hdr" -o "$body" -w '%{http_code}' "${PUBLIC_BASE_URL}${ep}")"
    ver="$(awk 'BEGIN{IGNORECASE=1} /^x-hugo-version:/ {sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
    if [ "$code" != "200" ]; then
      die "public HTTPS smoke GET ${PUBLIC_BASE_URL}${ep} expected HTTP 200, got ${code}"
    fi
    if is_five_part_version "$RESOLVED_REL" && [ -n "$ver" ] && [ "$ver" != "$RESOLVED_REL" ]; then
      die "public HTTPS smoke GET ${PUBLIC_BASE_URL}${ep} X-Hugo-Version='${ver}' != expected '${RESOLVED_REL}'"
    fi
    log "Phase (f): GET ${PUBLIC_BASE_URL}${ep} -> HTTP ${code} (X-Hugo-Version=${ver:-n/a})"
  done
}

# Phase (g): Mint short-lived dev persona tokens using Secret Manager signing key and run live Playwright.
run_public_playwright() {
  ensure_dev_token_prereqs
  ensure_dev_admin_password
  resolve_dev_google_oidc_secrets

  local expected_ver=""
  if is_five_part_version "${RESOLVED_REL:-}"; then
    expected_ver="$RESOLVED_REL"
  fi
  local pw_google_cid=""
  if [ "$DEV_GOOGLE_OIDC_READY" = "1" ]; then
    pw_google_cid="$DEV_GOOGLE_OIDC_CLIENT_ID"
  fi

  log "Phase (g): Running Playwright against ${PUBLIC_BASE_URL} (HUGO_AUTH_MODE=dev-token, ignoreHTTPSErrors=false, google_oidc_ready=${DEV_GOOGLE_OIDC_READY}, project=${PLAYWRIGHT_PROJECT}, specs=${PLAYWRIGHT_SPECS})"
  # Split PLAYWRIGHT_SPECS into spec arguments cleanly.
  local -a spec_args=()
  read -r -a spec_args <<<"$PLAYWRIGHT_SPECS"
  local -a project_args=()
  if [ -n "${PLAYWRIGHT_PROJECT:-}" ] && [ "$PLAYWRIGHT_PROJECT" != "all" ]; then
    project_args=(--project="$PLAYWRIGHT_PROJECT")
  fi

  # Clear stale cached storageState from any prior run so fresh 15m dev tokens are minted.
  rm -rf "${REPO_ROOT}/tests/playwright/.auth"

  SESSION_SIGNING_KEY="$DEV_SIGNING_KEY" \
  HUGO_ENV="$ENV_NAME" \
  HUGO_BASE_URL="$PUBLIC_BASE_URL" \
  PLAYWRIGHT_BASE_URL="$PUBLIC_BASE_URL" \
  HUGO_AUTH_MODE="dev-token" \
  PLAYWRIGHT_IGNORE_HTTPS_ERRORS="0" \
  EXPECTED_VERSION="$expected_ver" \
  HUGO_BIN="$DEV_HUGO_CLI" \
  HUGO_BOOTSTRAP_ADMIN_PASSWORD="$DEV_ADMIN_PASSWORD" \
  HUGO_BOOTSTRAP_ADMIN_EMAIL="$DEV_ADMIN_EMAIL" \
  HUGO_GOOGLE_OIDC_CLIENT_ID="$pw_google_cid" \
    "$PNPM_BIN" --dir "$REPO_ROOT" --filter playwright exec playwright test ${project_args[@]+"${project_args[@]}"} ${spec_args[@]+"${spec_args[@]}"}
}

write_summary() {
  mkdir -p "$(dirname "$SUMMARY_OUT")"
  python3 - "$SUMMARY_OUT" "$ENV_NAME" "$PROJECT_ID" "$REGION" "$SITE_DOMAIN" \
    "${RESOLVED_REL:-latest}" "$RELEASES_BUCKET" "${TF_EDGE_PUBLIC_IP:-}" "${TF_EDGE_CERT_NAME:-}" <<'PY'
import json, sys, datetime
out, env_name, proj, reg, domain, rel, bucket, ip, cert = sys.argv[1:10]
payload = {
    "env": env_name,
    "project": proj,
    "region": reg,
    "siteDomain": domain,
    "publicBaseUrl": f"https://{domain}",
    "release": rel,
    "releasesBucket": bucket,
    "edgePublicIp": ip,
    "edgeCertificateName": cert,
    "completedAt": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
}
with open(out, "w", encoding="utf-8") as fh:
    json.dump(payload, fh, indent=2)
    fh.write("\n")
PY
}

main() {
  if [ "$SEAL_BOOTSTRAP_ONLY" = "1" ]; then
    ensure_seal_keypair
    write_summary
    log "Seal bootstrap complete: public key exported to ${SEAL_PUBKEY_OUT}"
    return 0
  fi

  if [ "$UNSEAL_ONLY" = "1" ]; then
    unseal_google_oidc_secrets_if_present
    ensure_dev_admin_password
    ensure_dev_signup_secret
    resolve_dev_google_oidc_secrets
    write_summary
    log "Unseal bootstrap complete: google_oidc_ready=${DEV_GOOGLE_OIDC_READY} (project=${PROJECT_ID})"
    return 0
  fi

  if [ "$SKIP_TF" != "1" ]; then
    ensure_tfstate_bucket
    run_tf_apply
  else
    init_tf_backend_if_needed
    load_tf_outputs
    log "Phase (a)-(b): Skipped (SKIP_TF=1, releases_bucket=${RELEASES_BUCKET}, cert=${TF_EDGE_CERT_NAME:-unknown})"
  fi

  if [ "$SKIP_IMAGES" != "1" ]; then
    run_images_and_index
  else
    resolve_skipped_images_rel
    log "Phase (c): Skipped (SKIP_IMAGES=1, REL=${RESOLVED_REL:-latest})"
  fi

  if [ "$SKIP_DEPLOY" != "1" ]; then
    run_deploy
    DEPLOY_COMPLETED_EPOCH="$(date +%s)"
  else
    log "Phase (d): Skipped (SKIP_DEPLOY=1)"
  fi

  if [ "$SKIP_SEED" != "1" ]; then
    run_seed
  else
    log "Phase (e): Skipped (SKIP_SEED=1)"
  fi

  if [ "$SKIP_TLS_WAIT" != "1" ]; then
    wait_for_tls_and_https
  else
    log "Phase (f-tls): Skipped (SKIP_TLS_WAIT=1)"
  fi

  if [ "$SKIP_READY" != "1" ]; then
    run_ready_and_public_smoke
  else
    log "Phase (f-ready): Skipped (SKIP_READY=1)"
  fi

  if [ "$SKIP_PLAYWRIGHT" != "1" ]; then
    run_public_playwright
  else
    log "Phase (g): Skipped (SKIP_PLAYWRIGHT=1)"
  fi

  write_summary
  log "Turnkey dev deploy complete: ${PUBLIC_BASE_URL} (release=${RESOLVED_REL:-latest}, summary=${SUMMARY_OUT})"
}

main
