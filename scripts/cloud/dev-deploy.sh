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
#   (e) Run idempotent in-cluster dev seed (`make cloud-seed ENV=dev`) when CLOUD_SEED=1.
#   (f) Poll Google Certificate Manager until ACTIVE and https://<SITE_DOMAIN>/healthz
#       answers 200 over verified TLS, then run `make ready ENV=dev` and public HTTPS smoke.
#   (g) Fetch hugo-session-signing-key from Secret Manager (never printed) and run Playwright
#       against https://<SITE_DOMAIN> with HUGO_AUTH_MODE=dev-token and verified TLS.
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
GOOGLE_OIDC_CLIENT_ID="${GOOGLE_OIDC_CLIENT_ID:-}"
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
DEV_SIGNING_KEY=""
DEV_HUGO_CLI=""

cleanup() {
  if [ -n "${PF_PID:-}" ]; then
    kill "$PF_PID" 2>/dev/null || true
    wait "$PF_PID" 2>/dev/null || true
    PF_PID=""
  fi
  unset DEV_SIGNING_KEY || true
  rm -rf "$work_dir"
}
trap cleanup EXIT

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
for item in (bucket, cert, ip, v_reg, v_quota):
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

  log "Phase (c): Building, pushing (${PLATFORMS}), and signing all 7 images"
  DOCKER_BIN="$DOCKER_BIN" \
  COSIGN_BIN="$COSIGN_BIN" \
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

# Phase (d): Configure kubeconfig, bootstrap secrets, render Vertex Bifrost config, deploy Helm (SKIP_PUBLIC_SMOKE=1).
run_deploy() {
  local rel_target="${RESOLVED_REL:-latest}"
  log "Phase (d): Configuring GKE kubeconfig for hugo-${ENV_NAME}-gke"
  "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" kube \
    ENV="$ENV_NAME" \
    PROJECT="$PROJECT_ID" \
    REGION="$REGION" \
    NO_IMPERSONATE="$NO_IMPERSONATE" \
    TF_ENVS_DIR="$TF_ENVS_DIR" \
    GCLOUD_BIN="$GCLOUD_BIN"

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
  local vertex_args=(
    ENV="$ENV_NAME"
    PROJECT="$PROJECT_ID"
    REGION="$REGION"
    NO_IMPERSONATE="$NO_IMPERSONATE"
    VERTEX_USE_IMPERSONATION="$( [ "$NO_IMPERSONATE" = "1" ] && echo 0 || echo 1 )"
  )
  [ -z "$TF_VERTEX_REGIONS" ] || vertex_args+=(VERTEX_REGIONS="$TF_VERTEX_REGIONS")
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

PRESERVED_GOOGLE_CLIENT_ID=""

snapshot_cloud_google_client_id() {
  PRESERVED_GOOGLE_CLIENT_ID=""
  local api_base="$1"
  local auth_cfg="${work_dir}/oidc-snap.curl"
  local resp_body="${work_dir}/oidc-snap.json"
  mint_dev_token_header_file "owner@acme.test" "acme" "$auth_cfg" || return 0
  local code=""
  code="$("$CURL_BIN" -sS --max-time 10 -K "$auth_cfg" -o "$resp_body" -w '%{http_code}' "${api_base}/api/v1/oidc-providers" 2>/dev/null || echo "000")"
  rm -f "$auth_cfg"
  if [ "$code" != "200" ]; then
    return 0
  fi
  PRESERVED_GOOGLE_CLIENT_ID="$(python3 - "$resp_body" "$GOOGLE_OIDC_PROVIDER_ID" <<'PY' 2>/dev/null || true
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
items = doc.get("items") if isinstance(doc, dict) else []
if not isinstance(items, list):
    sys.exit(0)
for item in items:
    if not isinstance(item, dict):
        continue
    if item.get("id") == sys.argv[2] or item.get("idp") == "google":
        issuer = str(item.get("issuer") or "").strip().rstrip("/")
        cid = str(item.get("client_id") or "").strip()
        if issuer == "https://accounts.google.com" and cid and cid != "hugo-web-google":
            print(cid)
            break
PY
  )"
}

reconcile_cloud_google_oidc() {
  local api_base="$1"
  local preserved_client_id="${2:-}"
  local target_client_id="${GOOGLE_OIDC_CLIENT_ID:-${preserved_client_id:-hugo-web-google}}"
  local enabled_ver=""
  enabled_ver="$("$GCLOUD_BIN" secrets versions list hugo-google-oidc-client-secret \
    --project="$PROJECT_ID" \
    --filter='state=ENABLED' \
    --format='value(name)' \
    --limit=1 2>/dev/null | tr -d '[:space:]' || true)"
  local target_secret_ref="" secret_mode="pkce"
  if [ -n "$enabled_ver" ]; then
    target_secret_ref="gsm:hugo-google-oidc-client-secret"
    secret_mode="gsm"
  fi

  local auth_cfg="${work_dir}/oidc-patch.curl"
  local payload_file="${work_dir}/oidc-patch.json"
  local resp_body="${work_dir}/oidc-patch-resp.json"
  mint_dev_token_header_file "owner@acme.test" "acme" "$auth_cfg"
  python3 - "$payload_file" "$target_client_id" "$target_secret_ref" "$PUBLIC_BASE_URL" <<'PY'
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
  local idem_key="dev-deploy-google-oidc-$(date -u +%Y%m%dT%H%M%SZ)-$$"
  local code=""
  code="$("$CURL_BIN" -sS --max-time 15 \
    -X PATCH \
    -K "$auth_cfg" \
    -H "Content-Type: application/json" \
    -H "Idempotency-Key: ${idem_key}" \
    --data @"$payload_file" \
    -o "$resp_body" \
    -w '%{http_code}' \
    "${api_base}/api/v1/oidc-providers/${GOOGLE_OIDC_PROVIDER_ID}" 2>"${work_dir}/oidc-patch.err" || echo "000")"
  rm -f "$auth_cfg" "$payload_file"
  if [ "$code" != "200" ]; then
    redact_stream <"${work_dir}/oidc-patch.err" >&2 || true
    redact_stream <"$resp_body" >&2 || true
    die "Phase (e): PATCH /api/v1/oidc-providers/${GOOGLE_OIDC_PROVIDER_ID} failed with HTTP ${code}"
  fi
  log "Phase (e): Reconciled cloud Google OIDC provider ${GOOGLE_OIDC_PROVIDER_ID} (issuer=https://accounts.google.com, redirect_uris=[${PUBLIC_BASE_URL}/api/v1/auth/sso/callback, ${PUBLIC_BASE_URL}/], secret_ref_mode=${secret_mode})"
}

# Phase (e): Idempotent in-cluster dev seed + cloud Google OIDC reconciliation on non-local SITE_DOMAIN.
run_seed() {
  if [ "$CLOUD_SEED" != "1" ]; then
    log "Phase (e): Skipping cloud-seed (CLOUD_SEED=${CLOUD_SEED})"
    return 0
  fi

  local should_reconcile=0
  PRESERVED_GOOGLE_CLIENT_ID=""
  if [ "$SITE_DOMAIN" != "hugo.localtest.me" ] && [ "$SKIP_GOOGLE_OIDC_RECONCILE" != "1" ]; then
    should_reconcile=1
    open_cloud_oidc_api_base
    snapshot_cloud_google_client_id "$CLOUD_OIDC_API_BASE"
  fi

  log "Phase (e): Running idempotent make cloud-seed ENV=${ENV_NAME}"
  "$MAKE_BIN" --no-print-directory -C "$REPO_ROOT" cloud-seed \
    ENV="$ENV_NAME" \
    PROJECT="$PROJECT_ID" \
    TF_DIR="$TF_ENV_DIR" \
    NO_IMPERSONATE="$NO_IMPERSONATE"

  if [ "$should_reconcile" -eq 1 ]; then
    reconcile_cloud_google_oidc "$CLOUD_OIDC_API_BASE" "$PRESERVED_GOOGLE_CLIENT_ID"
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
  HUGO_BASE_URL="$PUBLIC_BASE_URL" \
  HUGO_API_URL="$PUBLIC_BASE_URL" \
  HUGO_OTLP_URL="${PUBLIC_BASE_URL}/otlp" \
  EDGE_APP_URL="$PUBLIC_BASE_URL" \
  EDGE_API_URL="$PUBLIC_BASE_URL" \
  EDGE_OTLP_URL="$PUBLIC_BASE_URL" \
    bash "${REPO_ROOT}/scripts/deploy/cloud_ready.sh" "${ready_args[@]}"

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

  local expected_ver=""
  if is_five_part_version "${RESOLVED_REL:-}"; then
    expected_ver="$RESOLVED_REL"
  fi

  log "Phase (g): Running Playwright against ${PUBLIC_BASE_URL} (HUGO_AUTH_MODE=dev-token, ignoreHTTPSErrors=false, specs=${PLAYWRIGHT_SPECS})"
  # Split PLAYWRIGHT_SPECS into spec arguments cleanly.
  local -a spec_args=()
  read -r -a spec_args <<<"$PLAYWRIGHT_SPECS"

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
    "$PNPM_BIN" --dir "$REPO_ROOT" --filter playwright exec playwright test "${spec_args[@]}"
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
