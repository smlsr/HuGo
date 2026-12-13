#!/usr/bin/env bash
# Deploys an already-built HUGO release by build id, short hash, 5-part version,
# or `latest` using immutable @sha256: digests via Helm, waits for rollout, runs
# `tier-parity` against /api/v1/healthz?all=true, runs the smoke suite (a built-in
# cloud check of the API healthz, fleet report and web root unless --smoke-cmd), and
# automatically rolls back to the previous release (reporting both versions) on
# rollout, parity timeout, or smoke failure.
#
# Also supports standalone rollback via `--rollback`, and `--seed` (dev only), which runs
# `hugo-cloud seed --env dev` inside the deployed hugo-cloud-api pod, the only place that
# reaches the private-IP Cloud SQL instance.
#
# Usage:
#   scripts/deploy/deploy.sh --env <env> --rel <REL> [options]
#   scripts/deploy/deploy.sh --rollback --env <env> [--revision <rev>] [options]
#   scripts/deploy/deploy.sh --seed --env dev [options]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="${BUILDINFO_ROOT:-$(cd "$SCRIPT_DIR/../.." && pwd)}"

usage() {
  cat >&2 <<'EOF'
Usage:
  scripts/deploy/deploy.sh --env <env> --rel <REL> [options]
  scripts/deploy/deploy.sh --rollback --env <env> [--revision <rev>] [options]
  scripts/deploy/deploy.sh --seed --env dev [options]

Options:
  --env <env>                    Target environment (dev, ci, qa, staging, uat, prod) [required]
  --rel <REL>                    Release selector (build number | short hash | 5-part version | latest)
  --project <gcp-project-id>     GCP project ID for Terraform backend init & installer impersonation
  --region <region>              GCP region for Terraform / Vertex rendering
  --rollback                     Roll back the Helm release to the previous revision (or --revision)
  --revision <rev>               Explicit Helm revision to roll back to (with --rollback)
  --seed                         Run `hugo-cloud seed --env dev` in deploy/hugo-cloud-api (ENV=dev only)
  --bucket <bucket|gs://bucket>  Releases GCS bucket (or RELEASE_BUCKET / Terraform output)
  --local-dir <dir>              Local release index mirror directory (offline/hermetic testing)
  --tf-outputs <file>            Pre-rendered JSON from `terraform output -json` (or TF_OUTPUTS / HUGO_TF_OUTPUT_JSON)
  --tf-dir <dir>                 Terraform env directory (default: ${TF_ENVS_DIR:-deploy/terraform/envs}/<env>)
  --chart <dir>                  Helm chart directory (default: deploy/helm/hugo)
  --release-name <name>          Helm release name (default: hugo)
  --namespace <ns>               Kubernetes namespace (default: hugo, or from Terraform outputs)
  --api-url <url>                Override API base URL for tier-parity (/api/v1/healthz?all=true)
  --web-url <url>                Override Web base URL for smoke suite
  --site-domain <host>           Public site hostname (or SITE_DOMAIN); must equal Terraform's site_domain
                                 output (run `make set-domain ENV=<env> SITE_DOMAIN=<host>` to change it)
  --parity-timeout <sec>         Tier-parity timeout in seconds (default: 600 = 10 minutes)
  --parity-interval <sec>        Tier-parity poll interval in seconds (default: 5)
  --helm-timeout <duration>      Helm wait/rollback timeout (default: 10m)
  --smoke-cmd <cmd>              Override the built-in post-parity cloud smoke check
  --skip-smoke                   Skip post-parity smoke suite
  --skip-public-smoke            Verify tier-parity via in-cluster kubectl proxy and skip public HTTPS
                                 edge smoke (used during pre-DNS/pre-TLS domain cutovers so Terraform
                                 and Gateway updates do not roll back while DNS/TLS provisions)
  --bifrost-image <ref>          Override Bifrost image (@sha256:<64hex>) for values.sh
  --bifrost-config <file>        Rendered Bifrost Vertex JSON passed via --set-file workloads.bifrost.configJson
                                 (else VERTEX_MODELS_FILE, which must be readable, then
                                 deploy/bifrost/config.rendered.json when it has Vertex keys and every
                                 project_id matches the target project, then VERTEX_MODELS_OUT or
                                 vertex-models.json when it parses, lists an enabled model and its
                                 project_id matches, then the previous revision's configJson)
  --no-impersonate               Disable GCP service-account impersonation (e.g. under WIF)
  --no-kubectl-wait              Skip explicit `kubectl rollout status` after `helm upgrade --wait`
  --dry-run                      Resolve release, render/validate values, and run `helm upgrade --dry-run`
  -h, --help                     Show this help text
EOF
}

MODE="deploy"
ENV_NAME="${ENV:-}"
REL="${REL:-}"
PROJECT_ID="${PROJECT:-${GCP_PROJECT_ID:-}}"
REGION_NAME="${REGION:-${GCP_REGION:-}}"
ROLLBACK_REV="${REV:-}"
BUCKET="${RELEASE_BUCKET:-${GCP_RELEASES_BUCKET:-}}"
LOCAL_DIR="${RELEASE_INDEX_LOCAL_DIR:-}"
TF_OUTPUTS_FILE="${TF_OUTPUTS:-${HUGO_TF_OUTPUT_JSON:-}}"
TF_DIR="${TF_DIR:-}"
CHART_DIR="${CHART_DIR:-$REPO_ROOT/deploy/helm/hugo}"
RELEASE_NAME="${HELM_RELEASE:-hugo}"
NAMESPACE="${NAMESPACE:-}"
API_URL="${API_URL:-}"
WEB_URL="${WEB_URL:-}"
SITE_DOMAIN="${SITE_DOMAIN:-}"
PARITY_TIMEOUT_SEC="${PARITY_TIMEOUT_SEC:-600}"
PARITY_POLL_INTERVAL_SEC="${PARITY_POLL_INTERVAL_SEC:-5}"
HELM_TIMEOUT="${HELM_TIMEOUT:-10m}"
SMOKE_CMD="${DEPLOY_SMOKE_CMD:-${SMOKE_CMD:-}}"
SKIP_SMOKE="${SKIP_SMOKE:-0}"
SKIP_PUBLIC_SMOKE="${SKIP_PUBLIC_SMOKE:-0}"
BIFROST_IMAGE="${BIFROST_IMAGE:-}"
BIFROST_CONFIG_FILE="${BIFROST_CONFIG:-}"
VERTEX_MODELS_PATH="${VERTEX_MODELS_FILE:-}"
KUBECTL_WAIT="${DEPLOY_KUBECTL_WAIT:-1}"
DRY_RUN="${DRY_RUN:-0}"

HELM_BIN="${HELM_BIN:-helm}"
KUBECTL_BIN="${KUBECTL_BIN:-kubectl}"
CURL_BIN="${CURL_BIN:-curl}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
TF_BIN="${TERRAFORM_BIN:-${TF_BIN:-terraform}}"
RAW_IMPERSONATE_SA="${IMPERSONATE_SA:-}"
AMBIENT_IMPERSONATE_SA="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}}"
ambient_imp_set=0
[ -z "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" ] || ambient_imp_set=1
IMPERSONATE_SA="$RAW_IMPERSONATE_SA"
NO_IMPERSONATE="${NO_IMPERSONATE:-${DEPLOY_NO_IMPERSONATE:-0}}"

cli_bucket=0
cli_local_dir=0

while [ $# -gt 0 ]; do
  if [[ "$1" == --*=* ]] && [ -z "${1#*=}" ]; then
    echo "error: ${1%%=*} requires a value" >&2
    usage
    exit 2
  fi
  case "$1" in
    --rollback)
      MODE="rollback"
      shift
      ;;
    --seed)
      MODE="seed"
      shift
      ;;
    --revision)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --revision requires a value" >&2; usage; exit 2; }
      ROLLBACK_REV="$2"
      shift 2
      ;;
    --revision=*)
      ROLLBACK_REV="${1#--revision=}"
      shift
      ;;
    --env)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --env requires a value" >&2; usage; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --rel)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --rel requires a value" >&2; usage; exit 2; }
      REL="$2"
      shift 2
      ;;
    --rel=*)
      REL="${1#--rel=}"
      shift
      ;;
    --project)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --project requires a value" >&2; usage; exit 2; }
      PROJECT_ID="$2"
      shift 2
      ;;
    --project=*)
      PROJECT_ID="${1#--project=}"
      shift
      ;;
    --region)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --region requires a value" >&2; usage; exit 2; }
      REGION_NAME="$2"
      shift 2
      ;;
    --region=*)
      REGION_NAME="${1#--region=}"
      shift
      ;;
    --bucket)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --bucket requires a value" >&2; usage; exit 2; }
      BUCKET="$2"
      cli_bucket=1
      shift 2
      ;;
    --bucket=*)
      BUCKET="${1#--bucket=}"
      cli_bucket=1
      shift
      ;;
    --local-dir)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --local-dir requires a value" >&2; usage; exit 2; }
      LOCAL_DIR="$2"
      cli_local_dir=1
      shift 2
      ;;
    --local-dir=*)
      LOCAL_DIR="${1#--local-dir=}"
      cli_local_dir=1
      shift
      ;;
    --tf-outputs)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --tf-outputs requires a value" >&2; usage; exit 2; }
      TF_OUTPUTS_FILE="$2"
      shift 2
      ;;
    --tf-outputs=*)
      TF_OUTPUTS_FILE="${1#--tf-outputs=}"
      shift
      ;;
    --tf-dir)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --tf-dir requires a value" >&2; usage; exit 2; }
      TF_DIR="$2"
      shift 2
      ;;
    --tf-dir=*)
      TF_DIR="${1#--tf-dir=}"
      shift
      ;;
    --chart)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --chart requires a value" >&2; usage; exit 2; }
      CHART_DIR="$2"
      shift 2
      ;;
    --chart=*)
      CHART_DIR="${1#--chart=}"
      shift
      ;;
    --release-name)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --release-name requires a value" >&2; usage; exit 2; }
      RELEASE_NAME="$2"
      shift 2
      ;;
    --release-name=*)
      RELEASE_NAME="${1#--release-name=}"
      shift
      ;;
    --namespace)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --namespace requires a value" >&2; usage; exit 2; }
      NAMESPACE="$2"
      shift 2
      ;;
    --namespace=*)
      NAMESPACE="${1#--namespace=}"
      shift
      ;;
    --api-url)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --api-url requires a value" >&2; usage; exit 2; }
      API_URL="$2"
      shift 2
      ;;
    --api-url=*)
      API_URL="${1#--api-url=}"
      shift
      ;;
    --web-url)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --web-url requires a value" >&2; usage; exit 2; }
      WEB_URL="$2"
      shift 2
      ;;
    --web-url=*)
      WEB_URL="${1#--web-url=}"
      shift
      ;;
    --site-domain)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --site-domain requires a value" >&2; usage; exit 2; }
      SITE_DOMAIN="$2"
      shift 2
      ;;
    --site-domain=*)
      SITE_DOMAIN="${1#--site-domain=}"
      [ -n "$SITE_DOMAIN" ] || { echo "error: --site-domain requires a value" >&2; usage; exit 2; }
      shift
      ;;
    --parity-timeout)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --parity-timeout requires a value" >&2; usage; exit 2; }
      PARITY_TIMEOUT_SEC="$2"
      shift 2
      ;;
    --parity-timeout=*)
      PARITY_TIMEOUT_SEC="${1#--parity-timeout=}"
      shift
      ;;
    --parity-interval)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --parity-interval requires a value" >&2; usage; exit 2; }
      PARITY_POLL_INTERVAL_SEC="$2"
      shift 2
      ;;
    --parity-interval=*)
      PARITY_POLL_INTERVAL_SEC="${1#--parity-interval=}"
      shift
      ;;
    --helm-timeout)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --helm-timeout requires a value" >&2; usage; exit 2; }
      HELM_TIMEOUT="$2"
      shift 2
      ;;
    --helm-timeout=*)
      HELM_TIMEOUT="${1#--helm-timeout=}"
      shift
      ;;
    --smoke-cmd)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --smoke-cmd requires a value" >&2; usage; exit 2; }
      SMOKE_CMD="$2"
      shift 2
      ;;
    --smoke-cmd=*)
      SMOKE_CMD="${1#--smoke-cmd=}"
      shift
      ;;
    --skip-smoke)
      SKIP_SMOKE=1
      shift
      ;;
    --skip-public-smoke)
      SKIP_PUBLIC_SMOKE=1
      shift
      ;;
    --bifrost-image)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --bifrost-image requires a value" >&2; usage; exit 2; }
      BIFROST_IMAGE="$2"
      shift 2
      ;;
    --bifrost-image=*)
      BIFROST_IMAGE="${1#--bifrost-image=}"
      shift
      ;;
    --bifrost-config)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --bifrost-config requires a value" >&2; usage; exit 2; }
      BIFROST_CONFIG_FILE="$2"
      shift 2
      ;;
    --bifrost-config=*)
      BIFROST_CONFIG_FILE="${1#--bifrost-config=}"
      shift
      ;;
    --no-impersonate)
      NO_IMPERSONATE=1
      shift
      ;;
    --no-kubectl-wait)
      KUBECTL_WAIT=0
      shift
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
      echo "error: unknown argument '$1'" >&2
      usage
      exit 2
      ;;
  esac
done

if [ "$cli_bucket" = "1" ] && [ "$cli_local_dir" = "1" ]; then
  echo "error: specify either --bucket or --local-dir, not both" >&2
  exit 2
fi
if [ "$cli_bucket" = "1" ]; then
  LOCAL_DIR=""
elif [ "$cli_local_dir" = "1" ]; then
  BUCKET=""
fi

if [ -z "$ENV_NAME" ]; then
  echo "error: --env <env> is required" >&2
  usage
  exit 2
fi
if [[ ! "$ENV_NAME" =~ ^[a-z0-9-]+$ ]]; then
  echo "error: invalid --env '$ENV_NAME' (expected ^[a-z0-9-]+$)" >&2
  exit 2
fi
if [ "$MODE" = "seed" ] && [ "$ENV_NAME" != "dev" ]; then
  echo "error: --seed loads demo data and only runs against ENV=dev (got '$ENV_NAME')" >&2
  exit 2
fi
if [ -n "$PROJECT_ID" ] && [[ ! "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: invalid --project '$PROJECT_ID' (expected ^[a-z][a-z0-9-]{4,28}[a-z0-9]$)" >&2
  exit 2
fi
if [ -n "$REGION_NAME" ] && [[ ! "$REGION_NAME" =~ ^[a-z0-9-]+$ ]]; then
  echo "error: invalid --region '$REGION_NAME' (expected ^[a-z0-9-]+$)" >&2
  exit 2
fi
if [[ ! "$RELEASE_NAME" =~ ^[a-z0-9][a-z0-9.-]{0,52}$ ]]; then
  echo "error: invalid --release-name '$RELEASE_NAME'" >&2
  exit 2
fi
if [ -n "$NAMESPACE" ] && [[ ! "$NAMESPACE" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]]; then
  echo "error: invalid --namespace '$NAMESPACE'" >&2
  exit 2
fi
if [ -n "$ROLLBACK_REV" ] && [[ ! "$ROLLBACK_REV" =~ ^[1-9][0-9]*$ ]]; then
  echo "error: invalid --revision '$ROLLBACK_REV' (expected positive integer)" >&2
  exit 2
fi
if [[ ! "$PARITY_TIMEOUT_SEC" =~ ^[0-9]+$ ]] || [ "$PARITY_TIMEOUT_SEC" -lt 1 ]; then
  echo "error: invalid --parity-timeout '$PARITY_TIMEOUT_SEC' (expected integer >= 1)" >&2
  exit 2
fi
if [[ ! "$PARITY_POLL_INTERVAL_SEC" =~ ^[0-9]+$ ]] || [ "$PARITY_POLL_INTERVAL_SEC" -lt 1 ]; then
  echo "error: invalid --parity-interval '$PARITY_POLL_INTERVAL_SEC' (expected integer >= 1)" >&2
  exit 2
fi
if [ "$DRY_RUN" != "0" ] && [ "$DRY_RUN" != "1" ]; then
  echo "error: invalid DRY_RUN '$DRY_RUN' (expected 0 or 1)" >&2
  exit 2
fi
if [ -n "$TF_OUTPUTS_FILE" ] && { [ ! -r "$TF_OUTPUTS_FILE" ] || [ -d "$TF_OUTPUTS_FILE" ]; }; then
  echo "error: --tf-outputs file not readable: $TF_OUTPUTS_FILE" >&2
  exit 2
fi
if [ "$SKIP_SMOKE" != "0" ] && [ "$SKIP_SMOKE" != "1" ]; then
  echo "error: invalid SKIP_SMOKE '$SKIP_SMOKE' (expected 0 or 1)" >&2
  exit 2
fi
if [ "$SKIP_PUBLIC_SMOKE" != "0" ] && [ "$SKIP_PUBLIC_SMOKE" != "1" ]; then
  echo "error: invalid SKIP_PUBLIC_SMOKE '$SKIP_PUBLIC_SMOKE' (expected 0 or 1)" >&2
  exit 2
fi
if [ "$NO_IMPERSONATE" != "0" ] && [ "$NO_IMPERSONATE" != "1" ]; then
  echo "error: invalid NO_IMPERSONATE '$NO_IMPERSONATE' (expected 0 or 1)" >&2
  exit 2
fi
case "$(printf '%s' "$IMPERSONATE_SA" | tr '[:upper:]' '[:lower:]')" in
  none|false|0|off|no)
    NO_IMPERSONATE=1
    IMPERSONATE_SA=""
    ;;
esac

if [ "$MODE" = "deploy" ] && [ -z "$REL" ]; then
  echo "error: --rel <build number|short hash|5-part version|latest> is required" >&2
  usage
  exit 2
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 not found on PATH" >&2
  exit 1
fi
if [ "$MODE" != "seed" ] && ! command -v "$HELM_BIN" >/dev/null 2>&1; then
  echo "error: helm not found on PATH ('$HELM_BIN')" >&2
  exit 1
fi

if [ -z "$TF_DIR" ]; then
  TF_DIR="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}/${ENV_NAME}"
fi

# Discover backend coordinates and impersonation SA from backend.hcl or --project.
backend_bucket=""
backend_prefix=""
if [ -r "${TF_DIR}/backend.hcl" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      backend_sa="${BASH_REMATCH[1]}"
      if [ "$NO_IMPERSONATE" != "1" ] && [ -z "$IMPERSONATE_SA" ]; then
        if [ -n "$PROJECT_ID" ] && [[ "$backend_sa" != *"@${PROJECT_ID}.iam.gserviceaccount.com" ]]; then
          printf 'deploy: ignoring %s/backend.hcl impersonate_service_account from another project; using hugo-installer@%s\n' \
            "$TF_DIR" "$PROJECT_ID" >&2
        else
          IMPERSONATE_SA="$backend_sa"
        fi
      fi
    elif [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      [ -z "$backend_bucket" ] && backend_bucket="${BASH_REMATCH[1]}"
    elif [[ "$line" =~ ^[[:space:]]*prefix[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      [ -z "$backend_prefix" ] && backend_prefix="${BASH_REMATCH[1]}"
    fi
  done < "${TF_DIR}/backend.hcl"
fi
# With neither --project nor backend.hcl, the backend of the last init is the only record of
# where this env's state lives: keep its bucket/prefix and identity so `terraform output`
# re-inits only when this run's identity differs (WIF strips the SA below).
backend_from_cache=0
if [ -z "$PROJECT_ID" ] && [ ! -r "${TF_DIR}/backend.hcl" ] && [ -r "${TF_DIR}/.terraform/terraform.tfstate" ]; then
  cached_backend="$(python3 - "${TF_DIR}/.terraform/terraform.tfstate" <<'PY' 2>/dev/null || true
import json, sys
cfg = (json.load(open(sys.argv[1], encoding="utf-8")).get("backend") or {}).get("config") or {}
for key in ("bucket", "prefix", "impersonate_service_account"):
    print(str(cfg.get(key) or "").strip())
PY
)"
  cached_bucket="" cached_prefix="" cached_sa=""
  {
    IFS= read -r cached_bucket || true
    IFS= read -r cached_prefix || true
    IFS= read -r cached_sa || true
  } <<<"$cached_backend"
  if [ -n "$cached_bucket" ]; then
    backend_from_cache=1
    backend_bucket="$cached_bucket"
    backend_prefix="$cached_prefix"
    if [ "$NO_IMPERSONATE" != "1" ] && [ -z "$IMPERSONATE_SA" ]; then
      if [ -n "$cached_sa" ]; then
        IMPERSONATE_SA="$cached_sa"
      elif [[ "$cached_bucket" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
        IMPERSONATE_SA="hugo-installer@${BASH_REMATCH[1]}.iam.gserviceaccount.com"
      fi
    fi
  fi
fi
# An ambient GOOGLE_/CLOUDSDK_ impersonation SA wins over backend.hcl and the cache only when it
# belongs to the target project (PROJECT, else the state bucket's, else the backend SA's).
if [ "$NO_IMPERSONATE" != "1" ] && [ -z "$RAW_IMPERSONATE_SA" ] && [ -n "$AMBIENT_IMPERSONATE_SA" ]; then
  target_project="$PROJECT_ID"
  if [ -z "$target_project" ] && [[ "$backend_bucket" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
    target_project="${BASH_REMATCH[1]}"
  fi
  if [ -z "$target_project" ] && [[ "$IMPERSONATE_SA" =~ @([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
    target_project="${BASH_REMATCH[1]}"
  fi
  ambient_project=""
  if [[ "$AMBIENT_IMPERSONATE_SA" =~ @([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
    ambient_project="${BASH_REMATCH[1]}"
  fi
  if [ -n "$target_project" ] && [ "$ambient_project" != "$target_project" ]; then
    printf 'deploy: ignoring ambient impersonation service account from another project (target project %s)\n' \
      "$target_project" >&2
  else
    IMPERSONATE_SA="$AMBIENT_IMPERSONATE_SA"
  fi
fi
if [ "$NO_IMPERSONATE" != "1" ] && [ -z "$IMPERSONATE_SA" ] && [ -n "$PROJECT_ID" ]; then
  IMPERSONATE_SA="hugo-installer@${PROJECT_ID}.iam.gserviceaccount.com"
fi

# Prevent GCP WIF self-impersonation (FAILED_PRECONDITION): skip impersonation when
# explicitly disabled or when the active gcloud / WIF / GCP_SERVICE_ACCOUNT identity
# already equals IMPERSONATE_SA.
if [ "$(IMPERSONATE_SA="$RAW_IMPERSONATE_SA" NO_IMPERSONATE="$NO_IMPERSONATE" GCLOUD_BIN="$GCLOUD_BIN" \
  bash "${SCRIPT_DIR}/impersonation.sh" --target-sa "$IMPERSONATE_SA")" = "1" ]; then
  IMPERSONATE_SA=""
  NO_IMPERSONATE=1
fi
# resolve.sh, gcloud, helm and kubectl see one identity: this run's SA, or none.
if [ "$NO_IMPERSONATE" = "1" ] || [ -z "$IMPERSONATE_SA" ]; then
  unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT
elif [ "$ambient_imp_set" = "1" ]; then
  export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$IMPERSONATE_SA" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$IMPERSONATE_SA"
fi

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-deploy.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

# Scrub tokens, JWTs, secrets, URL credentials, and caller emails from external tool stderr (Telemetry neverLog).
redact_cloud_stderr() {
  python3 "${SCRIPT_DIR}/redact.py"
}

extract_version_from_helm_values() {
  local rev="$1"
  local vals_json="$work_dir/vals-${rev}.json"
  if "$HELM_BIN" get values "$RELEASE_NAME" -n "$NAMESPACE" --revision "$rev" -o json >"$vals_json" 2>/dev/null; then
    python3 - "$vals_json" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
except (OSError, json.JSONDecodeError):
    sys.exit(0)
if isinstance(doc, dict):
    g = doc.get("global")
    if isinstance(g, dict) and isinstance(g.get("releaseVersion"), str) and g["releaseVersion"].strip():
        print(g["releaseVersion"].strip())
        sys.exit(0)
    if isinstance(doc.get("releaseVersion"), str) and doc["releaseVersion"].strip():
        print(doc["releaseVersion"].strip())
PY
  fi
}

extract_bifrost_config_from_helm_values() {
  local rev="$1"
  local out_path="$2"
  local vals_json="$work_dir/bifrost-vals-${rev}.json"
  if ! "$HELM_BIN" get values "$RELEASE_NAME" -n "$NAMESPACE" --revision "$rev" -o json >"$vals_json" 2>/dev/null; then
    return 1
  fi
  python3 - "$vals_json" "$out_path" <<'PY'
import json, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
except (OSError, json.JSONDecodeError):
    sys.exit(1)
if not isinstance(doc, dict):
    sys.exit(1)
wl = doc.get("workloads")
if not isinstance(wl, dict):
    sys.exit(1)
bf = wl.get("bifrost")
if not isinstance(bf, dict):
    sys.exit(1)
cfg_raw = bf.get("configJson")
if not isinstance(cfg_raw, str) or not cfg_raw.strip():
    sys.exit(1)
try:
    parsed = json.loads(cfg_raw)
except json.JSONDecodeError:
    sys.exit(1)
if not isinstance(parsed, dict):
    sys.exit(1)
with open(sys.argv[2], "w", encoding="utf-8") as fh:
    json.dump(parsed, fh, indent=2)
    fh.write("\n")
PY
}

# Read Helm release history. Prints 8 newline-delimited lines:
#   cur_rev, cur_ver, prev_rev, prev_ver, latest_rev, latest_status, latest_ver, __END__
# (never tab-delimited, so empty fields never collapse or shift under Bash IFS).
# Returns 0 with empty fields ONLY when Helm reports a missing release; fails closed with exit 1 on all other errors.
inspect_helm_history() {
  local hist_json="$work_dir/helm-history.json"
  local hist_err="$work_dir/helm-history.err"
  : > "$hist_json"
  : > "$hist_err"

  if ! "$HELM_BIN" history "$RELEASE_NAME" -n "$NAMESPACE" --max 50 -o json >"$hist_json" 2>"$hist_err"; then
    if grep -qiE '(^|[[:space:]:])release: not found([[:space:]]|$)' "$hist_err"; then
      printf '\n\n\n\n\n\n\n__END__\n'
      return 0
    fi
    printf 'error: failed to read Helm history for %s/%s:\n' "$NAMESPACE" "$RELEASE_NAME" >&2
    redact_cloud_stderr < "$hist_err" >&2
    return 1
  fi

  local parsed
  parsed="$(python3 - "$hist_json" <<'PY'
import json, re, sys

try:
    rows = json.load(open(sys.argv[1], encoding="utf-8"))
except (OSError, json.JSONDecodeError) as exc:
    sys.exit(f"error: invalid helm history JSON: {exc}")

if not isinstance(rows, list) or not rows:
    print("\n\n\n\n\n\n\n__END__")
    sys.exit(0)

ver_re = re.compile(r"\b([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})\b")

def clean_line(val):
    return str(val).replace("\r", "").replace("\n", "").strip()

def extract_ver(row):
    desc = str(row.get("description") or "")
    m = ver_re.search(desc)
    if m:
        return m.group(1)
    app_ver = clean_line(row.get("app_version") or "")
    if ver_re.fullmatch(app_ver):
        return app_ver
    return app_ver

rows_sorted = sorted(rows, key=lambda r: int(r.get("revision", 0)))
latest = rows_sorted[-1]

# Helm describes a successful rollback revision R as "Rollback to G" (a copy of G). A release
# an automated failure-rollback replaced sits right below R, so it is never "the release
# before" anything later; manual rollbacks across healthy releases leave those releases
# valid targets. A failed install, upgrade or rollback keeps its failure description even
# after a later release supersedes it.
rollback_re = re.compile(r"^\s*Rollback to ([0-9]+)\s*$", re.IGNORECASE)
failed_desc_re = re.compile(r"\bfailed\b", re.IGNORECASE)
# Descriptions Helm writes while an operation runs; a revision still carrying one was interrupted.
interrupted_desc_re = re.compile(r"^\s*(Initial install underway|Preparing upgrade|Performing rollback)\b", re.IGNORECASE)
rollback_base = {}
for r in rows_sorted:
    m = rollback_re.match(str(r.get("description") or ""))
    if m and str(r.get("status", "")).lower() in ("deployed", "superseded"):
        rollback_base[int(r.get("revision", 0))] = int(m.group(1))

latest_rev = str(int(latest.get("revision", 0)))
latest_status = clean_line(latest.get("status") or "").lower()
latest_ver = clean_line(extract_ver(latest))

healthy_statuses = ("deployed", "superseded")
deployed = [r for r in rows_sorted if str(r.get("status", "")).lower() == "deployed"]
def is_healthy(r):
    status = str(r.get("status", "")).lower()
    desc = str(r.get("description") or "")
    if status == "deployed":
        return True
    return status == "superseded" and not failed_desc_re.search(desc) and not interrupted_desc_re.search(desc)

healthy = [r for r in rows_sorted if is_healthy(r)]
deployed = [r for r in deployed if r in healthy]
cur = deployed[-1] if deployed else (healthy[-1] if healthy else None)
if cur is None:
    for field in ("", "", "", "", latest_rev, latest_status, latest_ver, "__END__"):
        print(field)
    sys.exit(0)

cur_rev = str(int(cur.get("revision", 0)))
cur_ver = clean_line(extract_ver(cur))

# A rollback revision is a copy of its base, so the previous release is the one before that base.
cur_base = int(cur_rev)
while cur_base in rollback_base:
    cur_base = rollback_base[cur_base]
earlier = [r for r in healthy if int(r.get("revision", 0)) < cur_base]
prev = earlier[-1] if earlier else None
prev_rev = str(int(prev.get("revision", 0))) if prev else ""
prev_ver = clean_line(extract_ver(prev)) if prev else ""

for field in (cur_rev, cur_ver, prev_rev, prev_ver, latest_rev, latest_status, latest_ver, "__END__"):
    print(field)
PY
)"
  local cur_rev="" cur_ver="" prev_rev="" prev_ver="" latest_rev="" latest_status="" latest_ver=""
  {
    IFS= read -r cur_rev || true
    IFS= read -r cur_ver || true
    IFS= read -r prev_rev || true
    IFS= read -r prev_ver || true
    IFS= read -r latest_rev || true
    IFS= read -r latest_status || true
    IFS= read -r latest_ver || true
  } <<<"$parsed"

  # Enrich with exact 5-part releaseVersion from stored Helm values when history lacks it.
  if [ -n "$cur_rev" ] && [[ ! "$cur_ver" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
    local v
    v="$(extract_version_from_helm_values "$cur_rev")"
    [ -n "$v" ] && cur_ver="$v"
  fi
  if [ -n "$prev_rev" ] && [[ ! "$prev_ver" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
    local v
    v="$(extract_version_from_helm_values "$prev_rev")"
    [ -n "$v" ] && prev_ver="$v"
  fi
  if [ -n "$latest_rev" ] && [[ ! "$latest_ver" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
    if [ "$latest_rev" = "$cur_rev" ] && [ -n "$cur_ver" ]; then
      latest_ver="$cur_ver"
    else
      local v
      v="$(extract_version_from_helm_values "$latest_rev")"
      [ -n "$v" ] && latest_ver="$v"
    fi
  fi

  printf '%s\n%s\n%s\n%s\n%s\n%s\n%s\n__END__\n' \
    "$cur_rev" "$cur_ver" "$prev_rev" "$prev_ver" "$latest_rev" "$latest_status" "$latest_ver"
}

# Collect redacted, secret-free Kubernetes status, warning events, and container log tails
# BEFORE rollback or uninstall deletes failed hook Jobs or Pods. Never dumps Secret objects,
# pod specs, or container env blocks; every byte of output passes through redact_cloud_stderr.
dump_k8s_failure_diagnostics() {
  local ns="$1"
  local kind="$2"
  local target="$3"

  command -v "$KUBECTL_BIN" >/dev/null 2>&1 || return 0
  [ -n "$ns" ] || return 0

  local diag_file="$work_dir/k8s-diag.log"
  local events_file="$work_dir/k8s-events.log"
  : > "$diag_file"

  local status_jp='jsonpath={range .items[*]}{.metadata.name} phase={.status.phase} init=[{range .status.initContainerStatuses[*]}{.name}:ready={.ready},restarts={.restartCount},state={.state},lastState={.lastState};{end}] containers=[{range .status.containerStatuses[*]}{.name}:ready={.ready},restarts={.restartCount},state={.state},lastState={.lastState};{end}]{"\n"}{end}'
  local selector="app.kubernetes.io/name=${target}"

  {
    printf '=== k8s diagnostics (namespace=%s, kind=%s, target=%s; before rollback) ===\n' "$ns" "$kind" "$target"

    if [ "$kind" = "helm" ]; then
      printf '[jobs & pods in %s]\n' "$ns"
      "$KUBECTL_BIN" -n "$ns" get jobs,pods -o wide --request-timeout=15s 2>&1 || true

      if [ -n "$target" ]; then
        printf '[job/%s status]\n' "$target"
        "$KUBECTL_BIN" -n "$ns" get job "$target" \
          -o 'jsonpath=active={.status.active} succeeded={.status.succeeded} failed={.status.failed} conditions={range .status.conditions[*]}{.type}={.status}({.reason}: {.message}); {end}{"\n"}' \
          --request-timeout=15s 2>&1 || true
      fi
    else
      printf '[pods for %s in %s]\n' "$target" "$ns"
      "$KUBECTL_BIN" -n "$ns" get pods -l "$selector" -o wide --request-timeout=15s 2>&1 || true
    fi

    if [ -n "$target" ]; then
      printf '[pod container statuses (%s)]\n' "$selector"
      "$KUBECTL_BIN" -n "$ns" get pods -l "$selector" -o "$status_jp" --request-timeout=15s 2>&1 || true
    fi

    : > "$events_file"
    "$KUBECTL_BIN" -n "$ns" get events --field-selector=type!=Normal --sort-by=.lastTimestamp --request-timeout=15s >"$events_file" 2>&1 || true
    if [ -s "$events_file" ]; then
      printf '[recent warning events in %s]\n' "$ns"
      tail -n 30 "$events_file" || true
    fi

    if [ -n "$target" ]; then
      printf '[container logs (%s, current)]\n' "$selector"
      "$KUBECTL_BIN" -n "$ns" logs -l "$selector" --all-containers=true --ignore-errors=true --prefix=true --tail=120 --request-timeout=15s 2>&1 || true

      local prev_logs=""
      prev_logs="$("$KUBECTL_BIN" -n "$ns" logs -l "$selector" --all-containers=true --ignore-errors=true --previous=true --prefix=true --tail=120 --request-timeout=15s 2>/dev/null || true)"
      if [ -n "$prev_logs" ]; then
        printf '[container logs (%s, previous)]\n' "$selector"
        printf '%s\n' "$prev_logs"
      fi
    fi

    if [ "$kind" = "helm" ]; then
      local check_ns pod_rows pod_name pod_phase pod_ready shown=0
      local -a diag_namespaces=("$ns")
      if [ -n "${SYS_NAMESPACE:-}" ] && [ "$SYS_NAMESPACE" != "$ns" ]; then
        diag_namespaces+=("$SYS_NAMESPACE")
      fi
      for check_ns in "${diag_namespaces[@]}"; do
        pod_rows="$("$KUBECTL_BIN" -n "$check_ns" get pods \
          -o 'jsonpath={range .items[*]}{.metadata.name}|{.status.phase}|{range .status.conditions[?(@.type=="Ready")]}{.status}{end}{"\n"}{end}' \
          --request-timeout=15s 2>/dev/null || true)"
        [ -n "$pod_rows" ] || continue
        while IFS='|' read -r pod_name pod_phase pod_ready; do
          [ -n "$pod_name" ] || continue
          [ "$pod_phase" = "Succeeded" ] && continue
          [ "$pod_ready" = "True" ] && continue
          if [ -n "$target" ]; then
            case "$pod_name" in
              "${target}"-*) continue ;;
            esac
          fi
          [ "$shown" -lt 6 ] || break
          shown=$((shown + 1))
          printf '[unready pod %s/%s (phase=%s, ready=%s)]\n' "$check_ns" "$pod_name" "${pod_phase:-unknown}" "${pod_ready:-False}"
          "$KUBECTL_BIN" -n "$check_ns" get pod "$pod_name" \
            -o 'jsonpath=init=[{range .status.initContainerStatuses[*]}{.name}:ready={.ready},restarts={.restartCount},state={.state},lastState={.lastState};{end}] containers=[{range .status.containerStatuses[*]}{.name}:ready={.ready},restarts={.restartCount},state={.state},lastState={.lastState};{end}]{"\n"}' \
            --request-timeout=15s 2>&1 || true
          "$KUBECTL_BIN" -n "$check_ns" logs "$pod_name" --all-containers=true --ignore-errors=true --prefix=true --tail=80 --request-timeout=15s 2>&1 || true
          local unready_prev=""
          unready_prev="$("$KUBECTL_BIN" -n "$check_ns" logs "$pod_name" --all-containers=true --ignore-errors=true --previous=true --prefix=true --tail=80 --request-timeout=15s 2>/dev/null || true)"
          if [ -n "$unready_prev" ]; then
            printf '[unready pod %s/%s previous logs]\n' "$check_ns" "$pod_name"
            printf '%s\n' "$unready_prev"
          fi
        done <<<"$pod_rows"
      done
    fi

    printf '=== end k8s diagnostics ===\n'
  } >"$diag_file" 2>&1 || true

  if [ -s "$diag_file" ]; then
    redact_cloud_stderr < "$diag_file" >&2 || true
  fi
}

perform_rollback() {
  local reason="$1"
  local failed_ver="$2"
  local target_rev="$3"
  local target_ver="$4"

  if [ -z "$target_rev" ]; then
    printf 'error: %s (failed version: %s; no previous deployed Helm revision to roll back to)\n' \
      "$reason" "$failed_ver" >&2
    # A failed first install leaves a release with no deployed revision, which makes the
    # next `helm upgrade --install` abort with "has no deployed releases".
    printf 'rollback: uninstalling %s/%s so the next deploy is a clean install\n' "$NAMESPACE" "$RELEASE_NAME" >&2
    "$HELM_BIN" uninstall "$RELEASE_NAME" -n "$NAMESPACE" >/dev/null 2>&1 || true
    return 1
  fi

  local display_prev="${target_ver:-revision-${target_rev}}"
  printf 'rollback: %s — rolling back %s/%s from failed version %s to previous version %s (helm revision %s)\n' \
    "$reason" "$NAMESPACE" "$RELEASE_NAME" "$failed_ver" "$display_prev" "$target_rev" >&2

  local rb_err="$work_dir/helm-rollback.err"
  : > "$rb_err"
  local rb_args=(rollback "$RELEASE_NAME" "$target_rev" -n "$NAMESPACE" --wait --timeout "$HELM_TIMEOUT")
  # Helm 4 enables Server-Side Apply by default; GKE Gateway Controller claims
  # `.metadata.annotations.networking.gke.io/addresses` on Gateway/hugo-edge, so pass
  # `--force-conflicts` on Helm 4 to avoid SSA 409 conflicts on rollback.
  if "$HELM_BIN" version --short 2>/dev/null | grep -qE '^v4\.'; then
    rb_args+=(--force-conflicts)
  fi
  if "$HELM_BIN" "${rb_args[@]}" 2>"$rb_err"; then
    printf 'rollback complete: failed version %s -> previous version %s (helm revision %s)\n' \
      "$failed_ver" "$display_prev" "$target_rev" >&2
  else
    printf 'error: helm rollback failed (failed version %s -> target previous version %s, helm revision %s):\n' \
      "$failed_ver" "$display_prev" "$target_rev" >&2
    redact_cloud_stderr < "$rb_err" >&2
    return 1
  fi
}

# .terraform/terraform.tfstate caches the backend of the last init and `terraform output`
# reuses it, so a cache for another bucket, prefix or identity reads the wrong state or
# self-impersonates under WIF: re-init whenever it disagrees with this run.
ensure_tf_backend() {
  local want_bucket want_prefix want_sa tf_init_reason tf_init_err tf_dir_abs tf_dir_base tf_envs_parent
  local init_bucket init_prefix
  local -a init_make_args tf_init_args tf_env_args
  want_bucket="${backend_bucket:-}"
  want_prefix="${backend_prefix:-hugo/${ENV_NAME}}"
  if [ -n "$PROJECT_ID" ]; then
    want_bucket="${PROJECT_ID}-hugo-tfstate"
    want_prefix="hugo/${ENV_NAME}"
  fi
  want_sa=""
  [ "$NO_IMPERSONATE" = "1" ] || want_sa="$IMPERSONATE_SA"
  tf_init_reason=""
  if [ ! -r "${TF_DIR}/.terraform/terraform.tfstate" ]; then
    tf_init_reason="no cached backend"
  else
    tf_init_reason="$(python3 - "${TF_DIR}/.terraform/terraform.tfstate" "$want_bucket" "$want_prefix" "$want_sa" <<'PY' 2>/dev/null || echo "unreadable cached backend"
import json, sys
path, bucket, prefix, sa = sys.argv[1:5]
doc = json.load(open(path, encoding="utf-8"))
cfg = (doc.get("backend") or {}).get("config") or {}
diff = []
if bucket and str(cfg.get("bucket") or "") != bucket:
    diff.append("bucket")
if bucket and str(cfg.get("prefix") or "") != prefix:
    diff.append("prefix")
if str(cfg.get("impersonate_service_account") or "") != sa:
    diff.append("impersonate_service_account")
print("cached backend " + "/".join(diff) + " differs" if diff else "")
PY
)"
  fi
  if [ -n "$tf_init_reason" ]; then
    printf 'deploy: initializing Terraform backend in %s (%s)\n' "$TF_DIR" "$tf_init_reason"
    tf_init_err="$work_dir/tf-init.err"
    : > "$tf_init_err"
    tf_dir_abs="$(cd "$TF_DIR" && pwd)"
    tf_dir_base="$(basename "$tf_dir_abs")"
    tf_envs_parent="$(dirname "$tf_dir_abs")"
    # make tf-init impersonates hugo-installer@PROJECT itself; any other SA, or no PROJECT,
    # initializes directly so a custom IMPERSONATE_SA is neither rejected nor overwritten.
    if [ "$NO_IMPERSONATE" != "1" ] && [ -n "$IMPERSONATE_SA" ] && [ "$backend_from_cache" != "1" ] \
      && [ -n "$PROJECT_ID" ] && [ "$IMPERSONATE_SA" = "hugo-installer@${PROJECT_ID}.iam.gserviceaccount.com" ] \
      && [ "$tf_dir_base" = "$ENV_NAME" ] && [ -r "${REPO_ROOT}/make/cloud/tf.mk" ]; then
      init_make_args=(--no-print-directory -C "$REPO_ROOT" tf-init "ENV=${ENV_NAME}" "TF_BIN=${TF_BIN}" "TF_ENVS_DIR=${tf_envs_parent}")
      [ -n "$PROJECT_ID" ] && init_make_args+=("PROJECT=${PROJECT_ID}")
      [ -n "$REGION_NAME" ] && init_make_args+=("REGION=${REGION_NAME}")
      if ! make "${init_make_args[@]}" >/dev/null 2>"$tf_init_err"; then
        echo "error: failed to initialize Terraform backend for ENV=${ENV_NAME} in ${TF_DIR}:" >&2
        redact_cloud_stderr < "$tf_init_err" >&2
        exit 1
      fi
    else
      tf_init_args=(init -input=false -reconfigure)
      init_bucket="$want_bucket"
      init_prefix="$want_prefix"
      if [ "$NO_IMPERSONATE" != "1" ] && [ -r "${TF_DIR}/backend.hcl" ] && [ -z "$PROJECT_ID" ]; then
        tf_init_args+=(-backend-config=backend.hcl)
        [ -z "$IMPERSONATE_SA" ] || tf_init_args+=("-backend-config=impersonate_service_account=${IMPERSONATE_SA}")
      elif [ -n "$init_bucket" ]; then
        tf_init_args+=(
          "-backend-config=bucket=${init_bucket}"
          "-backend-config=prefix=${init_prefix}"
        )
        if [ "$NO_IMPERSONATE" != "1" ] && [ -n "$IMPERSONATE_SA" ]; then
          tf_init_args+=("-backend-config=impersonate_service_account=${IMPERSONATE_SA}")
        fi
      fi
      tf_env_args=()
      [ -n "$PROJECT_ID" ] && tf_env_args+=("TF_VAR_project_id=${PROJECT_ID}")
      [ -n "$REGION_NAME" ] && tf_env_args+=("TF_VAR_region=${REGION_NAME}")
      if [ -n "$IMPERSONATE_SA" ]; then
        if ! env "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=${IMPERSONATE_SA}" ${tf_env_args[@]+"${tf_env_args[@]}"} \
          "$TF_BIN" -chdir="$TF_DIR" "${tf_init_args[@]}" >/dev/null 2>"$tf_init_err"; then
          echo "error: failed to initialize Terraform backend in ${TF_DIR}:" >&2
          redact_cloud_stderr < "$tf_init_err" >&2
          exit 1
        fi
      else
        if ! env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT \
          ${tf_env_args[@]+"${tf_env_args[@]}"} \
          "$TF_BIN" -chdir="$TF_DIR" "${tf_init_args[@]}" >/dev/null 2>"$tf_init_err"; then
          echo "error: failed to initialize Terraform backend in ${TF_DIR}:" >&2
          redact_cloud_stderr < "$tf_init_err" >&2
          exit 1
        fi
      fi
    fi
  fi
}

tf_output_json() {
  if [ -n "$IMPERSONATE_SA" ]; then
    env "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=${IMPERSONATE_SA}" "$TF_BIN" -chdir="$TF_DIR" output -json 2>"$work_dir/tf.err"
  else
    env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT "$TF_BIN" -chdir="$TF_DIR" output -json 2>"$work_dir/tf.err"
  fi
}

# Standalone `--rollback` and `--seed` modes.
if [ "$MODE" = "rollback" ] || [ "$MODE" = "seed" ]; then
  # Same namespace as `make deploy`: workload_identities.api.namespace from --tf-outputs, else
  # from an already-initialized --tf-dir whose cached backend is this project's, else `hugo`.
  if [ -z "$NAMESPACE" ]; then
    rb_ns_py='
import json, re, sys
try:
    raw = json.load(sys.stdin)
except Exception:
    sys.exit(0)
wi = raw.get("workload_identities") if isinstance(raw, dict) else None
if isinstance(wi, dict) and "value" in wi:
    wi = None if wi.get("sensitive") is True else wi["value"]
api = wi.get("api") if isinstance(wi, dict) else None
ns = api.get("namespace") if isinstance(api, dict) else None
if isinstance(ns, str) and re.fullmatch(r"[a-z0-9][a-z0-9-]{0,62}", ns.strip()):
    print(ns.strip())
'
    if [ -n "$TF_OUTPUTS_FILE" ]; then
      NAMESPACE="$(python3 -c "$rb_ns_py" <"$TF_OUTPUTS_FILE" 2>/dev/null || true)"
    elif [ -d "$TF_DIR" ] && command -v "$TF_BIN" >/dev/null 2>&1 \
      && { [ -n "$PROJECT_ID" ] || [ -r "${TF_DIR}/backend.hcl" ] || [ -r "${TF_DIR}/.terraform/terraform.tfstate" ]; }; then
      ensure_tf_backend
      : > "$work_dir/tf.err"
      if ! NAMESPACE="$(tf_output_json | python3 -c "$rb_ns_py")"; then
        echo "error: failed to read Terraform outputs from $TF_DIR (sensitive output suppressed):" >&2
        redact_cloud_stderr < "$work_dir/tf.err" >&2
        exit 1
      fi
    fi
    NAMESPACE="${NAMESPACE:-hugo}"
  fi
fi

# Cloud SQL is private-IP only, so the seed runs inside the cluster, with the kubeconfig and
# identity this script already settled on. When bootstrap env vars are supplied (e.g.
# HUGO_BOOTSTRAP_ADMIN_PASSWORD, HUGO_BOOTSTRAP_ADMIN_EMAIL, HUGO_GOOGLE_OIDC_CLIENT_ID),
# hugo-cloud-api is distroless (no /bin/sh or env), so we run a one-shot Pod cloned from
# deploy/hugo-cloud-api with an ephemeral Secret mounted via envFrom (never on argv) and
# delete both resources immediately on completion.
if [ "$MODE" = "seed" ]; then
  if ! command -v "$KUBECTL_BIN" >/dev/null 2>&1; then
    echo "error: kubectl not found on PATH ('$KUBECTL_BIN')" >&2
    exit 1
  fi
  has_seed_env=0
  if [ -n "${HUGO_BOOTSTRAP_ADMIN_PASSWORD:-}" ] || [ -n "${HUGO_BOOTSTRAP_ADMIN_EMAIL:-}" ] || [ -n "${HUGO_GOOGLE_OIDC_CLIENT_ID:-}" ]; then
    has_seed_env=1
  fi
  if [ "$has_seed_env" = "1" ]; then
    if [ "$DRY_RUN" = "1" ]; then
      printf 'seed: dry-run would run hugo-cloud seed --env %s in %s via ephemeral seed pod with bootstrap env\n' "$ENV_NAME" "$NAMESPACE"
      exit 0
    fi
    seed_suffix="$(python3 -c 'import secrets; print(secrets.token_hex(4))')"
    seed_pod="hugo-cloud-seed-${seed_suffix}"
    seed_secret="hugo-seed-env-${seed_suffix}"
    seed_cleaned=0
    cleanup_seed_resources() {
      if [ "$seed_cleaned" = "1" ]; then
        return 0
      fi
      seed_cleaned=1
      "$KUBECTL_BIN" -n "$NAMESPACE" delete pod "$seed_pod" --ignore-not-found=true --wait=false >/dev/null 2>&1 || true
      "$KUBECTL_BIN" -n "$NAMESPACE" delete secret "$seed_secret" --ignore-not-found=true --wait=false >/dev/null 2>&1 || true
      rm -rf "$work_dir"
    }
    trap 'cleanup_seed_resources' EXIT
    trap 'cleanup_seed_resources; exit 130' INT
    trap 'cleanup_seed_resources; exit 143' TERM

    if ! "$KUBECTL_BIN" -n "$NAMESPACE" get deployment hugo-cloud-api -o json >"$work_dir/api-deploy.json" 2>"$work_dir/seed.err"; then
      echo "error: failed to inspect ${NAMESPACE}/deploy/hugo-cloud-api for seed pod template:" >&2
      redact_cloud_stderr < "$work_dir/seed.err" >&2
      exit 1
    fi

    # Use `kubectl create -f -` (never `apply` or `--save-config`) so cleartext
    # stringData is never copied into `kubectl.kubernetes.io/last-applied-configuration`.
    if ! python3 - "$NAMESPACE" "$seed_secret" <<'PY' | "$KUBECTL_BIN" -n "$NAMESPACE" create -f - >/dev/null 2>"$work_dir/seed.err"
import json, os, sys
ns, secret_name = sys.argv[1], sys.argv[2]
data = {}
for k in ("HUGO_BOOTSTRAP_ADMIN_PASSWORD", "HUGO_BOOTSTRAP_ADMIN_EMAIL", "HUGO_GOOGLE_OIDC_CLIENT_ID"):
    v = os.environ.get(k, "")
    if v:
        data[k] = v
manifest = {
    "apiVersion": "v1",
    "kind": "Secret",
    "metadata": {
        "name": secret_name,
        "namespace": ns,
        "labels": {"app.kubernetes.io/part-of": "hugo", "app.kubernetes.io/component": "seed"},
    },
    "type": "Opaque",
    "stringData": data,
}
print(json.dumps(manifest))
PY
    then
      echo "error: failed to create ephemeral seed env secret in ${NAMESPACE}:" >&2
      redact_cloud_stderr < "$work_dir/seed.err" >&2
      exit 1
    fi

    if ! python3 - "$work_dir/api-deploy.json" "$NAMESPACE" "$seed_pod" "$seed_secret" "$ENV_NAME" <<'PY' | "$KUBECTL_BIN" -n "$NAMESPACE" create -f - >/dev/null 2>"$work_dir/seed.err"
import copy, json, os, sys
deploy_path, ns, pod_name, secret_name, env_name = sys.argv[1:6]
deploy = json.load(open(deploy_path, encoding="utf-8"))
tmpl_spec = copy.deepcopy(((deploy.get("spec") or {}).get("template") or {}).get("spec") or {})
containers = tmpl_spec.get("containers") or []
if not containers:
    sys.exit("deployment hugo-cloud-api has no containers")
c = containers[0]
c["name"] = "hugo-cloud-seed"
c["args"] = ["seed", "--env", env_name]
for drop_key in ("livenessProbe", "readinessProbe", "startupProbe", "ports", "lifecycle"):
    c.pop(drop_key, None)
injected_keys = {
    k for k in ("HUGO_BOOTSTRAP_ADMIN_PASSWORD", "HUGO_BOOTSTRAP_ADMIN_EMAIL", "HUGO_GOOGLE_OIDC_CLIENT_ID")
    if os.environ.get(k, "")
}
if isinstance(c.get("env"), list) and injected_keys:
    c["env"] = [e for e in c["env"] if not (isinstance(e, dict) and e.get("name") in injected_keys)]
env_from = list(c.get("envFrom") or [])
env_from.append({"secretRef": {"name": secret_name}})
c["envFrom"] = env_from
pod_spec = {
    "restartPolicy": "Never",
    "containers": [c],
}
for keep_key in ("serviceAccountName", "automountServiceAccountToken", "securityContext", "volumes", "imagePullSecrets", "nodeSelector", "tolerations"):
    if keep_key in tmpl_spec:
        pod_spec[keep_key] = tmpl_spec[keep_key]
manifest = {
    "apiVersion": "v1",
    "kind": "Pod",
    "metadata": {
        "name": pod_name,
        "namespace": ns,
        "labels": {"app.kubernetes.io/part-of": "hugo", "app.kubernetes.io/component": "seed"},
    },
    "spec": pod_spec,
}
print(json.dumps(manifest))
PY
    then
      echo "error: failed to create ephemeral seed pod ${NAMESPACE}/${seed_pod}:" >&2
      redact_cloud_stderr < "$work_dir/seed.err" >&2
      exit 1
    fi

    printf 'seed: running hugo-cloud seed --env %s in %s/pod/%s (bootstrap env mounted)\n' "$ENV_NAME" "$NAMESPACE" "$seed_pod"
    seed_timeout="${SEED_POD_TIMEOUT_SEC:-180}"
    seed_interval="${SEED_POD_POLL_INTERVAL_SEC:-2}"
    seed_start="$(date +%s)"
    seed_phase=""
    while true; do
      seed_phase="$("$KUBECTL_BIN" -n "$NAMESPACE" get pod "$seed_pod" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
      if [ "$seed_phase" = "Succeeded" ] || [ "$seed_phase" = "Failed" ]; then
        break
      fi
      if [ $(( $(date +%s) - seed_start )) -ge "$seed_timeout" ]; then
        echo "error: timed out after ${seed_timeout}s waiting for ${NAMESPACE}/pod/${seed_pod} (last phase=${seed_phase:-unknown})" >&2
        "$KUBECTL_BIN" -n "$NAMESPACE" describe pod "$seed_pod" 2>&1 | redact_cloud_stderr >&2 || true
        "$KUBECTL_BIN" -n "$NAMESPACE" logs "$seed_pod" --ignore-errors=true 2>&1 | redact_cloud_stderr >&2 || true
        exit 1
      fi
      sleep "$seed_interval"
    done

    "$KUBECTL_BIN" -n "$NAMESPACE" logs "$seed_pod" --ignore-errors=true >"$work_dir/seed.out" 2>"$work_dir/seed.err" || true
    redact_cloud_stderr < "$work_dir/seed.out"
    if [ -s "$work_dir/seed.err" ]; then
      redact_cloud_stderr < "$work_dir/seed.err" >&2
    fi
    if [ "$seed_phase" != "Succeeded" ]; then
      echo "error: hugo-cloud seed pod ${NAMESPACE}/${seed_pod} finished with phase=${seed_phase}" >&2
      exit 1
    fi
    exit 0
  fi

  seed_cmd=("$KUBECTL_BIN" -n "$NAMESPACE" exec deploy/hugo-cloud-api -- /usr/local/bin/hugo-cloud seed --env "$ENV_NAME")
  if [ "$DRY_RUN" = "1" ]; then
    printf 'seed: dry-run would run hugo-cloud seed --env %s in %s/deploy/hugo-cloud-api\n' "$ENV_NAME" "$NAMESPACE"
    exit 0
  fi
  printf 'seed: running hugo-cloud seed --env %s in %s/deploy/hugo-cloud-api\n' "$ENV_NAME" "$NAMESPACE"
  seed_rc=0
  "${seed_cmd[@]}" 2>"$work_dir/seed.err" || seed_rc=$?
  if [ "$seed_rc" -ne 0 ]; then
    echo "error: hugo-cloud seed failed in ${NAMESPACE}/deploy/hugo-cloud-api (exit ${seed_rc}):" >&2
    redact_cloud_stderr < "$work_dir/seed.err" >&2
    exit 1
  fi
  redact_cloud_stderr < "$work_dir/seed.err" >&2
  exit 0
fi

if [ "$MODE" = "rollback" ]; then
  hist_info="$(inspect_helm_history)"
  cur_rev="" cur_ver="" prev_rev="" prev_ver="" latest_rev="" latest_status="" latest_ver=""
  {
    IFS= read -r cur_rev || true
    IFS= read -r cur_ver || true
    IFS= read -r prev_rev || true
    IFS= read -r prev_ver || true
    IFS= read -r latest_rev || true
    IFS= read -r latest_status || true
    IFS= read -r latest_ver || true
  } <<<"$hist_info"
  if [ -z "$cur_rev" ] && [ -z "$latest_rev" ]; then
    echo "error: no Helm release '${RELEASE_NAME}' found in namespace '${NAMESPACE}'" >&2
    exit 1
  fi
  if [ -n "$ROLLBACK_REV" ]; then
    target_rev="$ROLLBACK_REV"
    from_rev="${latest_rev:-$cur_rev}"
    from_ver="${latest_ver:-$cur_ver}"
    if [ "$target_rev" = "$cur_rev" ]; then
      target_ver="$cur_ver"
    elif [ "$target_rev" = "$prev_rev" ]; then
      target_ver="$prev_ver"
    else
      target_ver="$(extract_version_from_helm_values "$target_rev")"
    fi
  elif [ -n "$latest_rev" ] && [ -n "$cur_rev" ] && [ "$latest_rev" != "$cur_rev" ]; then
    # Latest revision is non-healthy (e.g. failed or pending-upgrade) above the last
    # healthy revision: roll back to cur_rev rather than skipping it to prev_rev.
    from_rev="$latest_rev"
    from_ver="$latest_ver"
    target_rev="$cur_rev"
    target_ver="$cur_ver"
  elif [ -z "$cur_rev" ]; then
    printf 'error: no healthy revision available to roll back %s/%s (latest revision: %s, status: %s)\n' \
      "$NAMESPACE" "$RELEASE_NAME" "$latest_rev" "${latest_status:-unknown}" >&2
    exit 1
  else
    from_rev="$cur_rev"
    from_ver="$cur_ver"
    target_rev="$prev_rev"
    target_ver="$prev_ver"
  fi
  if [ -z "$target_rev" ]; then
    printf 'error: no previous revision available to roll back %s/%s (current revision: %s, version: %s)\n' \
      "$NAMESPACE" "$RELEASE_NAME" "$from_rev" "${from_ver:-unknown}" >&2
    exit 1
  fi
  display_cur="${from_ver:-revision-${from_rev}}"
  display_target="${target_ver:-revision-${target_rev}}"
  if [ "$DRY_RUN" = "1" ]; then
    printf 'rollback: dry-run would roll back %s/%s from version %s (revision %s) to version %s (revision %s)\n' \
      "$NAMESPACE" "$RELEASE_NAME" "$display_cur" "$from_rev" "$display_target" "$target_rev"
    exit 0
  fi
  printf 'rolling back %s/%s from version %s (revision %s) to version %s (revision %s)\n' \
    "$NAMESPACE" "$RELEASE_NAME" "$display_cur" "$from_rev" "$display_target" "$target_rev"
  rb_err="$work_dir/helm-rollback-standalone.err"
  : > "$rb_err"
  rb_standalone_args=(rollback "$RELEASE_NAME" "$target_rev" -n "$NAMESPACE" --wait --timeout "$HELM_TIMEOUT")
  if "$HELM_BIN" version --short 2>/dev/null | grep -qE '^v4\.'; then
    rb_standalone_args+=(--force-conflicts)
  fi
  if ! "$HELM_BIN" "${rb_standalone_args[@]}" 2>"$rb_err"; then
    printf 'error: helm rollback failed:\n' >&2
    redact_cloud_stderr < "$rb_err" >&2
    exit 1
  fi
  printf 'rollback complete: previous version %s -> restored version %s (helm revision %s)\n' \
    "$display_cur" "$display_target" "$target_rev"
  exit 0
fi

# --- DEPLOY MODE ---
if [ ! -d "$CHART_DIR" ] || [ ! -r "$CHART_DIR/Chart.yaml" ]; then
  echo "error: helm chart directory not found: $CHART_DIR" >&2
  exit 2
fi

# Step 1: Resolve REL BEFORE touching Helm or mutating cluster state (AC-2).
resolved_json="$work_dir/release.json"
resolve_args=(--rel "$REL" --out "$resolved_json" --print-version)
if [ -n "$LOCAL_DIR" ]; then
  resolve_args+=(--local-dir "$LOCAL_DIR")
elif [ "$cli_bucket" = "1" ]; then
  resolve_args+=(--bucket "$BUCKET")
else
  # An ambient RELEASE_BUCKET / GCP_RELEASES_BUCKET reaches resolve.sh from the environment,
  # so it is dropped there when PROJECT, the --tf-outputs project_id or TF_DIR name another project.
  resolve_args+=(--env "$ENV_NAME" --tf-dir "$TF_DIR")
  if [ -n "$TF_OUTPUTS_FILE" ]; then
    resolve_args+=(--tf-outputs "$TF_OUTPUTS_FILE")
  fi
fi

if [ "$NO_IMPERSONATE" = "1" ]; then
  resolve_args+=(--no-impersonate)
fi

set +e
TARGET_VERSION="$(PROJECT="$PROJECT_ID" IMPERSONATE_SA="$IMPERSONATE_SA" NO_IMPERSONATE="$NO_IMPERSONATE" bash "${SCRIPT_DIR}/resolve.sh" "${resolve_args[@]}")"
resolve_rc=$?
set -e
if [ "$resolve_rc" -ne 0 ]; then
  exit "$resolve_rc"
fi

if [[ ! "$TARGET_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
  echo "error: resolved version '${TARGET_VERSION}' is not a valid 5-part version" >&2
  exit 1
fi

printf 'deploy: resolved REL=%s -> version=%s (env=%s)\n' "$REL" "$TARGET_VERSION" "$ENV_NAME"

# Step 2: Acquire Terraform outputs (only non-secret fields are read by values.sh).
# Sensitive outputs (DB/Redis passwords) never reach the work dir.
write_non_sensitive_tf_outputs() {
  python3 -c '
import json, os, sys
doc = json.load(sys.stdin)
if isinstance(doc, dict):
    doc = {k: v for k, v in doc.items() if not (isinstance(v, dict) and v.get("sensitive") is True)}
fd = os.open(sys.argv[1], os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as fh:
    json.dump(doc, fh)
' "$1"
}
# On a fresh checkout where .terraform/ is absent, initialize the partial GCS backend first.
tf_json_path="$TF_OUTPUTS_FILE"
if [ -z "$tf_json_path" ]; then
  if [ ! -d "$TF_DIR" ]; then
    echo "error: terraform env directory not found: $TF_DIR (pass --tf-outputs <file> or --tf-dir <dir>)" >&2
    exit 2
  fi
  if ! command -v "$TF_BIN" >/dev/null 2>&1; then
    echo "error: terraform not found on PATH ('$TF_BIN')" >&2
    exit 1
  fi
  ensure_tf_backend
  tf_json_path="$work_dir/tf-outputs.json"
  : > "$work_dir/tf.err"
  if ! tf_output_json | write_non_sensitive_tf_outputs "$tf_json_path"; then
    echo "error: failed to read Terraform outputs from $TF_DIR (sensitive output suppressed):" >&2
    redact_cloud_stderr < "$work_dir/tf.err" >&2
    exit 1
  fi
elif [ ! -r "$tf_json_path" ]; then
  echo "error: --tf-outputs file not readable: $tf_json_path" >&2
  exit 2
fi

# Extract non-secret deployment coordinates from Terraform outputs.
coords="$(python3 - "$tf_json_path" "$ENV_NAME" <<'PY'
import json, sys

raw = json.load(open(sys.argv[1], encoding="utf-8"))
env_name = sys.argv[2]

def unwrap(key, default=""):
    if not isinstance(raw, dict):
        return default
    entry = raw.get(key)
    if isinstance(entry, dict) and "value" in entry:
        if entry.get("sensitive") is True:
            return default
        val = entry["value"]
    else:
        val = entry
    return default if val is None else val

wi = unwrap("workload_identities", {})
ns = "hugo"
sys_ns = "hugo-system"
if isinstance(wi, dict):
    if isinstance(wi.get("api"), dict):
        ns_val = wi["api"].get("namespace")
        if isinstance(ns_val, str) and ns_val.strip():
            ns = ns_val.strip()
    if isinstance(wi.get("otel"), dict):
        sys_val = wi["otel"].get("namespace")
        if isinstance(sys_val, str) and sys_val.strip():
            sys_ns = sys_val.strip()

site_domain = unwrap("site_domain", "")
if not isinstance(site_domain, str):
    site_domain = ""
site_domain = site_domain.strip()
raw_edge_domain = unwrap("edge_domain", "")
if not isinstance(raw_edge_domain, str):
    raw_edge_domain = ""
raw_edge_domain = raw_edge_domain.strip()
edge_domain = raw_edge_domain or f"{env_name}.hugo.example.com"
tf_site_domain = site_domain or raw_edge_domain
edge_hosts = unwrap("edge_hosts", {})
api_host = ""
app_host = ""
if isinstance(edge_hosts, dict):
    if isinstance(edge_hosts.get("api"), str) and edge_hosts["api"].strip():
        api_host = edge_hosts["api"].strip()
    if isinstance(edge_hosts.get("app"), str) and edge_hosts["app"].strip():
        app_host = edge_hosts["app"].strip()
if not api_host:
    api_host = site_domain or f"api.{edge_domain}"
if not app_host:
    app_host = site_domain or f"app.{edge_domain}"

proj = unwrap("project_id", "")
if not isinstance(proj, str):
    proj = ""
reg = unwrap("region", "") or unwrap("gke_cluster_location", "")
if not isinstance(reg, str):
    reg = ""

def clean_line(val):
    return str(val).replace("\r", "").replace("\n", "").strip()

for field in (
    ns,
    sys_ns,
    f"https://{api_host}",
    f"https://{app_host}",
    proj,
    reg,
    tf_site_domain,
    "__END__",
):
    print(clean_line(field))
PY
)"
tf_ns="" tf_sys_ns="" tf_api_url="" tf_web_url="" tf_project_id="" tf_region="" tf_site_domain=""
{
  IFS= read -r tf_ns || true
  IFS= read -r tf_sys_ns || true
  IFS= read -r tf_api_url || true
  IFS= read -r tf_web_url || true
  IFS= read -r tf_project_id || true
  IFS= read -r tf_region || true
  IFS= read -r tf_site_domain || true
} <<<"$coords"
[ "$tf_site_domain" != "__END__" ] || tf_site_domain=""

# CR-019: the edge certificate and Gateway hosts come from Terraform's site_domain, so a deploy
# may only restate it; renaming goes through `make set-domain` (Terraform first, then Helm).
if [ -n "$SITE_DOMAIN" ]; then
  if [[ ! "$SITE_DOMAIN" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$ ]]; then
    echo "error: invalid SITE_DOMAIN '$SITE_DOMAIN' (expected a lowercase DNS hostname such as hugoai.smldev.net)" >&2
    exit 2
  fi
  if [ -n "$tf_site_domain" ] && [ "$SITE_DOMAIN" != "$tf_site_domain" ]; then
    echo "error: SITE_DOMAIN '$SITE_DOMAIN' differs from Terraform site_domain '$tf_site_domain' for ENV=$ENV_NAME; run 'make set-domain ENV=$ENV_NAME SITE_DOMAIN=$SITE_DOMAIN' to move the certificate, load balancer and Helm release together" >&2
    exit 2
  fi
  if [ -z "$tf_site_domain" ]; then
    tf_api_url="https://${SITE_DOMAIN}"
    tf_web_url="https://${SITE_DOMAIN}"
  fi
fi

NAMESPACE="${NAMESPACE:-$tf_ns}"
SYS_NAMESPACE="${SYS_NAMESPACE:-$tf_sys_ns}"
API_URL="${API_URL:-$tf_api_url}"
WEB_URL="${WEB_URL:-$tf_web_url}"
API_URL="${API_URL%/}"
WEB_URL="${WEB_URL%/}"

# Step 3: Render and validate secret-free digest-only values.<env>.yaml via INF-HELM's values.sh.
values_file="$work_dir/values.${ENV_NAME}.yaml"
values_args=(
  --env "$ENV_NAME"
  --release "$resolved_json"
  --tf-outputs "$tf_json_path"
  --chart "$CHART_DIR"
  --out "$values_file"
)
if [ -n "$BIFROST_IMAGE" ]; then
  values_args+=(--bifrost-image "$BIFROST_IMAGE")
fi
if [ -n "$SITE_DOMAIN" ]; then
  values_args+=(--site-domain "$SITE_DOMAIN")
fi
bash "${REPO_ROOT}/scripts/cloud/values.sh" "${values_args[@]}"
# values.sh takes the app namespace from Terraform; --namespace must reach the chart too, or
# Helm installs into one namespace while the manifests name another.
if [ -n "$NAMESPACE" ]; then
  python3 - "$values_file" "$NAMESPACE" <<'PY'
import json, sys
path, ns = sys.argv[1:3]
lines = open(path, encoding="utf-8").read().split("\n")
block = None
for i, line in enumerate(lines):
    if line and not line.startswith(" "):
        block = line[:-1] if line.endswith(":") else None
        continue
    if block == "global" and line.startswith("  namespace:"):
        lines[i] = "  namespace: " + json.dumps(ns)
    elif block == "namespaces" and line.startswith("  app:"):
        lines[i] = "  app: " + json.dumps(ns)
open(path, "w", encoding="utf-8").write("\n".join(lines))
PY
fi

# Step 4: Snapshot previous deployed revision and version for automatic rollback (AC-3).
# Fails closed with redacted stderr on any Helm/cluster error other than missing release.
hist_before="$(inspect_helm_history)"
PREV_REVISION="" PREV_VERSION="" hist_prev_rev="" hist_latest_rev="" hist_latest_status=""
{
  IFS= read -r PREV_REVISION || true
  IFS= read -r PREV_VERSION || true
  IFS= read -r hist_prev_rev || true
  IFS= read -r _ || true
  IFS= read -r hist_latest_rev || true
  IFS= read -r hist_latest_status || true
} <<<"$hist_before"
release_wedged=0
release_pending=0
case "$hist_latest_status" in
  pending-*) release_pending=1 ;;
esac
# A pending-* latest revision is an install/upgrade/rollback still running: never upgrade,
# roll back or uninstall underneath it.
if [ "$release_pending" = "1" ]; then
  printf 'error: another Helm operation is in progress on %s/%s (latest revision %s is %s); not upgrading\n' \
    "$NAMESPACE" "$RELEASE_NAME" "${hist_latest_rev:-unknown}" "${hist_latest_status:-unknown}" >&2
  exit 1
fi
if [ -n "$hist_latest_rev" ] && [ -z "$PREV_REVISION" ] && [ -z "$hist_prev_rev" ]; then
  release_wedged=1
  printf 'deploy: release %s/%s has no deployed revision (latest revision %s is %s)\n' \
    "$NAMESPACE" "$RELEASE_NAME" "$hist_latest_rev" "${hist_latest_status:-unknown}"
fi
if [ -n "$PREV_REVISION" ]; then
  printf 'deploy: previous release snapshot: revision=%s version=%s\n' "$PREV_REVISION" "${PREV_VERSION:-unknown}"
else
  printf 'deploy: fresh install (no previous Helm revision in %s/%s)\n' "$NAMESPACE" "$RELEASE_NAME"
fi

# Step 4b: Resolve, render, or preserve Vertex AI Bifrost config (`workloads.bifrost.configJson`)
# so `helm upgrade --install` never resets ConfigMap/hugo-bifrost-config to empty `providers: {}`.
bifrost_config_resolved=""
validate_json_file() {
  python3 - "$1" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
if not isinstance(doc, dict):
    sys.exit("Bifrost config must be a JSON object")
PY
}

# Prints the distinct providers.vertex.keys[*].vertex_key_config.project_id values, one per line.
bifrost_config_vertex_projects() {
  python3 - "$1" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
keys = ((doc.get("providers") or {}).get("vertex") or {}).get("keys") or []
seen = []
for key in keys if isinstance(keys, list) else []:
    cfg = key.get("vertex_key_config") if isinstance(key, dict) else None
    proj = str((cfg or {}).get("project_id") or "").strip() if isinstance(cfg, dict) else ""
    proj = proj or "<unset>"
    if proj not in seen:
        seen.append(proj)
print("\n".join(seen))
PY
}

render_bifrost_config_from_models() {
  local models_file="$1"
  rendered_bf="$work_dir/bifrost-config.rendered.json"
  local render_args=(
    --template "${REPO_ROOT}/deploy/bifrost/config.tmpl.json"
    --models "$models_file"
    --output "$rendered_bf"
  )
  [ -n "$eff_proj" ] && render_args+=(--project "$eff_proj")
  [ -n "$eff_reg" ] && render_args+=(--region "$eff_reg")
  bash "${REPO_ROOT}/scripts/cloud/bifrost_render.sh" "${render_args[@]}" >/dev/null || return 1
  bifrost_config_resolved="$rendered_bf"
  printf 'deploy: rendered Vertex Bifrost config from %s\n' "$models_file"
}

bifrost_render_tools_present() {
  [ -r "${REPO_ROOT}/scripts/cloud/bifrost_render.sh" ] && [ -r "${REPO_ROOT}/deploy/bifrost/config.tmpl.json" ]
}

eff_proj="${PROJECT_ID:-$tf_project_id}"
# The stale-config guards also need a project when the outputs carry no top-level
# project_id; values.sh infers one from gke_workload_identity_pool, sql_connection_name or
# artifact_registry_repository_url. It only guards: rendering keeps eff_proj.
guard_proj="$eff_proj"
if [ -z "$guard_proj" ] && [ -r "$values_file" ]; then
  guard_proj="$(python3 - "$values_file" <<'PY' 2>/dev/null || true
import json, sys
in_global = False
for line in open(sys.argv[1], encoding="utf-8"):
    line = line.rstrip("\n")
    if not line.strip() or line.lstrip().startswith("#"):
        continue
    if not line.startswith(" "):
        in_global = line == "global:"
        continue
    if in_global and line.startswith("  gcpProjectId:"):
        raw = line.split(":", 1)[1].strip()
        try:
            val = json.loads(raw)
        except ValueError:
            val = raw.strip("'\"")
        print(val.strip() if isinstance(val, str) else "")
        break
PY
)"
fi
eff_reg="${REGION_NAME:-$tf_region}"
repo_rendered_bf="${BIFROST_RENDERED_CONFIG:-${REPO_ROOT}/deploy/bifrost/config.rendered.json}"

# A repo-level config.rendered.json is only reused when it has Vertex keys and every key
# targets this environment's project, so an empty render or one left over from another
# project never replaces the live provider config.
repo_rendered_bf_usable() {
  [ -r "$repo_rendered_bf" ] || return 1
  validate_json_file "$repo_rendered_bf" >/dev/null 2>&1 || return 1
  local proj stale="" keyed=0
  while IFS= read -r proj; do
    [ -n "$proj" ] || continue
    keyed=1
    if [ "$proj" = "<unset>" ]; then
      stale="${stale:+${stale}, }${proj}"
    elif [ -n "$guard_proj" ] && [ "$proj" != "$guard_proj" ]; then
      stale="${stale:+${stale}, }${proj}"
    fi
  done < <(bifrost_config_vertex_projects "$repo_rendered_bf" 2>/dev/null || true)
  if [ "$keyed" -eq 0 ]; then
    printf 'deploy: skipping %s: no providers.vertex.keys\n' "$repo_rendered_bf" >&2
    return 1
  fi
  if [ -n "$stale" ]; then
    printf 'deploy: skipping %s: Vertex project_id %s does not match target project %s\n' \
      "$repo_rendered_bf" "$stale" "${guard_proj:-<unknown>}" >&2
    return 1
  fi
  return 0
}

# The default models manifest (where `make vertex` writes it) is only an implicit input:
# it is used when it parses, lists an enabled model and targets this project, so a broken
# or foreign manifest falls back to the live config instead of failing or re-keying it.
default_models="${VERTEX_MODELS_OUT:-${REPO_ROOT}/vertex-models.json}"
default_models_usable() {
  [ -r "$default_models" ] || return 1
  local verdict
  verdict="$(python3 - "$default_models" "$guard_proj" <<'PY' 2>/dev/null || echo "not valid JSON"
import json, sys
path, want = sys.argv[1], sys.argv[2]
try:
    doc = json.load(open(path, encoding="utf-8"))
except ValueError:
    print("not valid JSON")
    sys.exit(0)
if isinstance(doc, dict):
    proj, models = str(doc.get("project_id") or "").strip(), doc.get("models")
elif isinstance(doc, list):
    proj, models = "", doc
else:
    print("not a JSON object or array")
    sys.exit(0)
enabled = [m for m in (models if isinstance(models, list) else [])
           if isinstance(m, dict) and str(m.get("status") or "").lower() == "enabled"]
if not enabled:
    print("no enabled models")
elif want and proj and proj != want:
    print(f"project_id {proj} does not match target project {want}")
PY
)"
  if [ -n "$verdict" ]; then
    printf 'deploy: skipping %s: %s\n' "$default_models" "$verdict" >&2
    return 1
  fi
  return 0
}

if [ -n "$BIFROST_CONFIG_FILE" ]; then
  if [ ! -r "$BIFROST_CONFIG_FILE" ]; then
    echo "error: --bifrost-config file not readable: $BIFROST_CONFIG_FILE" >&2
    exit 2
  fi
  if ! validate_json_file "$BIFROST_CONFIG_FILE" >/dev/null 2>&1; then
    echo "error: --bifrost-config is not a valid JSON object: $BIFROST_CONFIG_FILE" >&2
    exit 2
  fi
  bifrost_config_resolved="$BIFROST_CONFIG_FILE"
  printf 'deploy: using explicit Bifrost config: %s\n' "$bifrost_config_resolved"
elif [ -n "$VERTEX_MODELS_PATH" ]; then
  if [ ! -f "$VERTEX_MODELS_PATH" ] || [ ! -r "$VERTEX_MODELS_PATH" ]; then
    echo "error: VERTEX_MODELS_FILE not found or not readable: ${VERTEX_MODELS_PATH}" >&2
    exit 2
  fi
  if ! bifrost_render_tools_present; then
    echo "error: VERTEX_MODELS_FILE set but scripts/cloud/bifrost_render.sh or deploy/bifrost/config.tmpl.json is missing" >&2
    exit 1
  fi
  if ! render_bifrost_config_from_models "$VERTEX_MODELS_PATH"; then
    echo "error: failed to render Bifrost config from VERTEX_MODELS_FILE ${VERTEX_MODELS_PATH}" >&2
    exit 1
  fi
elif repo_rendered_bf_usable; then
  bifrost_config_resolved="$repo_rendered_bf"
  printf 'deploy: using rendered Vertex Bifrost config: %s\n' "$bifrost_config_resolved"
else
  if [ -z "$VERTEX_MODELS_PATH" ] && default_models_usable && bifrost_render_tools_present \
    && ! render_bifrost_config_from_models "$default_models" 2>"$work_dir/bf-render.err"; then
    printf 'deploy: skipping %s: render failed: %s\n' "$default_models" "$(tr '\n' ' ' <"$work_dir/bf-render.err")" >&2
  fi
  if [ -z "$bifrost_config_resolved" ] && [ -n "$PREV_REVISION" ]; then
    preserved_bf="$work_dir/bifrost-config.preserved.json"
    if extract_bifrost_config_from_helm_values "$PREV_REVISION" "$preserved_bf"; then
      bifrost_config_resolved="$preserved_bf"
      printf 'deploy: preserving workloads.bifrost.configJson from Helm revision %s\n' "$PREV_REVISION"
    fi
  fi
fi

helm_upgrade_args=(
  upgrade --install "$RELEASE_NAME" "$CHART_DIR"
  --namespace "$NAMESPACE"
  -f "$values_file"
  --description "version=${TARGET_VERSION}"
)
# Helm 4 enables Server-Side Apply by default; GKE Gateway Controller claims
# `.metadata.annotations.networking.gke.io/addresses` on Gateway/hugo-edge, so pass
# `--force-conflicts` on Helm 4 to avoid SSA 409 conflicts on upgrade.
if "$HELM_BIN" version --short 2>/dev/null | grep -qE '^v4\.'; then
  helm_upgrade_args+=(--force-conflicts)
fi
if [ -n "$bifrost_config_resolved" ]; then
  helm_upgrade_args+=(--set-file "workloads.bifrost.configJson=${bifrost_config_resolved}")
fi

if [ "$DRY_RUN" = "1" ]; then
  printf 'deploy: dry-run helm upgrade --install %s (%s) version=%s\n' "$RELEASE_NAME" "$NAMESPACE" "$TARGET_VERSION"
  dry_err="$work_dir/helm-dry-run.err"
  : > "$dry_err"
  if ! "$HELM_BIN" "${helm_upgrade_args[@]}" --dry-run >/dev/null 2>"$dry_err"; then
    printf 'error: helm upgrade --dry-run failed:\n' >&2
    redact_cloud_stderr < "$dry_err" >&2
    exit 1
  fi
  printf 'deploy: dry-run succeeded for env=%s version=%s\n' "$ENV_NAME" "$TARGET_VERSION"
  exit 0
fi

# Step 5: Move digests with `helm upgrade --install` (never rebuilds).
if [ "$release_wedged" = "1" ]; then
  printf 'deploy: uninstalling the release record left by a failed install so this is a clean install\n'
  "$HELM_BIN" uninstall "$RELEASE_NAME" -n "$NAMESPACE" >/dev/null 2>&1 || true
fi
printf 'deploy: upgrading %s/%s to version %s (timeout=%s)\n' "$NAMESPACE" "$RELEASE_NAME" "$TARGET_VERSION" "$HELM_TIMEOUT"
helm_err="$work_dir/helm-upgrade.err"
: > "$helm_err"
if ! "$HELM_BIN" "${helm_upgrade_args[@]}" --wait --timeout "$HELM_TIMEOUT" 2>"$helm_err"; then
  if [ -s "$helm_err" ]; then
    redact_cloud_stderr < "$helm_err" >&2
  fi
  # Another install/upgrade/rollback owns the release: rolling it back would fight that rollout.
  if grep -qiE 'another operation \(install/upgrade/rollback\) is in progress' "$helm_err"; then
    printf 'error: another Helm operation is in progress on %s/%s (latest revision %s is %s); not rolling back\n' \
      "$NAMESPACE" "$RELEASE_NAME" "${hist_latest_rev:-unknown}" "${hist_latest_status:-unknown}" >&2
    exit 1
  fi
  dump_k8s_failure_diagnostics "$NAMESPACE" "helm" "hugo-cloud-migrate"
  perform_rollback "helm upgrade failed" "$TARGET_VERSION" "$PREV_REVISION" "$PREV_VERSION"
  exit 1
fi

# Step 6: Wait for core and collector Deployment rollouts explicitly when kubectl is available.
if [ "$KUBECTL_WAIT" = "1" ] && command -v "$KUBECTL_BIN" >/dev/null 2>&1; then
  kubectl_err="$work_dir/kubectl.err"
  for dep in hugo-cloud-api hugo-cloud-hub hugo-cloud-scheduler hugo-cloud-worker hugo-web hugo-bifrost; do
    : > "$kubectl_err"
    if ! "$KUBECTL_BIN" -n "$NAMESPACE" rollout status "deployment/${dep}" --timeout="$HELM_TIMEOUT" 2>"$kubectl_err"; then
      [ -s "$kubectl_err" ] && redact_cloud_stderr < "$kubectl_err" >&2
      dump_k8s_failure_diagnostics "$NAMESPACE" "deployment" "$dep"
      perform_rollback "deployment/${dep} rollout failed" "$TARGET_VERSION" "$PREV_REVISION" "$PREV_VERSION"
      exit 1
    fi
  done
  : > "$kubectl_err"
  if ! "$KUBECTL_BIN" -n "$SYS_NAMESPACE" rollout status "deployment/hugo-otel-collector" --timeout="$HELM_TIMEOUT" 2>"$kubectl_err"; then
    [ -s "$kubectl_err" ] && redact_cloud_stderr < "$kubectl_err" >&2
    dump_k8s_failure_diagnostics "$SYS_NAMESPACE" "deployment" "hugo-otel-collector"
    perform_rollback "deployment/hugo-otel-collector rollout failed" "$TARGET_VERSION" "$PREV_REVISION" "$PREV_VERSION"
    exit 1
  fi
fi

# Step 7: `tier-parity` — poll /api/v1/healthz?all=true until every fleet service reports TARGET_VERSION.
# When SKIP_PUBLIC_SMOKE=1 (used during pre-DNS/pre-TLS domain cutovers such as `make set-domain`),
# query the in-cluster hugo-cloud-api Service through the Kubernetes API server proxy instead of the
# public HTTPS edge so Terraform + Gateway changes are not rolled back while DNS/TLS provisions.
fleet_url=""
fleet_proxy_path=""
if [ "$SKIP_PUBLIC_SMOKE" = "1" ]; then
  if ! command -v "$KUBECTL_BIN" >/dev/null 2>&1; then
    echo "error: kubectl not found on PATH ('$KUBECTL_BIN')" >&2
    exit 1
  fi
  fleet_proxy_path="/api/v1/namespaces/${NAMESPACE}/services/http:hugo-cloud-api:8080/proxy/api/v1/healthz?all=true"
  printf 'tier-parity: waiting up to %ss for in-cluster %s to report allUp && allVersionMatch for %s (SKIP_PUBLIC_SMOKE=1)\n' \
    "$PARITY_TIMEOUT_SEC" "$fleet_proxy_path" "$TARGET_VERSION"
else
  if ! command -v "$CURL_BIN" >/dev/null 2>&1; then
    echo "error: curl not found on PATH ('$CURL_BIN')" >&2
    exit 1
  fi
  fleet_url="${API_URL}/api/v1/healthz?all=true"
  printf 'tier-parity: waiting up to %ss for %s to report allUp && allVersionMatch for %s\n' \
    "$PARITY_TIMEOUT_SEC" "$fleet_url" "$TARGET_VERSION"
fi

start_ts="$(date +%s)"
deadline_ts=$((start_ts + PARITY_TIMEOUT_SEC))
parity_ok=0
last_diag="no response received"
fleet_body="$work_dir/fleet.json"

while :; do
  : > "$fleet_body"
  fetch_ok=0
  if [ "$SKIP_PUBLIC_SMOKE" = "1" ]; then
    if "$KUBECTL_BIN" get --raw "$fleet_proxy_path" >"$fleet_body" 2>"$work_dir/curl.err"; then
      fetch_ok=1
    fi
  else
    if "$CURL_BIN" -fsS --max-time 10 "$fleet_url" >"$fleet_body" 2>"$work_dir/curl.err"; then
      fetch_ok=1
    fi
  fi
  if [ "$fetch_ok" -eq 1 ]; then
    set +e
    diag="$(python3 - "$fleet_body" "$TARGET_VERSION" <<'PY'
import json, sys

body_path, expected = sys.argv[1:3]
try:
    report = json.load(open(body_path, encoding="utf-8"))
except (OSError, json.JSONDecodeError) as exc:
    print(f"invalid JSON from fleet health endpoint: {exc}")
    sys.exit(1)

if not isinstance(report, dict):
    print("fleet health response is not a JSON object")
    sys.exit(1)

all_up = report.get("allUp")
all_match = report.get("allVersionMatch")
top_ver = report.get("version")
services = report.get("services")

problems = []
if all_up is not True:
    problems.append(f"allUp={all_up!r}")
if all_match is not True:
    problems.append(f"allVersionMatch={all_match!r}")
if top_ver != expected:
    problems.append(f"referenceVersion={top_ver!r} (expected {expected!r})")

if not isinstance(services, list) or len(services) == 0:
    problems.append("services list is empty")
else:
    up_states = {"ok", "up", "ready"}
    for idx, row in enumerate(services):
        if not isinstance(row, dict):
            problems.append(f"services[{idx}] not an object")
            continue
        svc = row.get("service", f"index-{idx}")
        st = str(row.get("status", "")).lower()
        ver = row.get("version")
        vm = row.get("versionMatch")
        if st not in up_states:
            problems.append(f"{svc}:status={row.get('status')!r}")
        if ver != expected:
            problems.append(f"{svc}:version={ver!r}")
        if vm is False:
            problems.append(f"{svc}:versionMatch=false")

if problems:
    print("; ".join(problems))
    sys.exit(1)

print(f"allUp=true allVersionMatch=true services={len(services)} version={expected}")
sys.exit(0)
PY
)"
    check_rc=$?
    set -e
    last_diag="$diag"
    if [ "$check_rc" -eq 0 ]; then
      parity_ok=1
      printf 'tier-parity: PASS (%s)\n' "$diag"
      break
    fi
  else
    curl_err="$(redact_cloud_stderr < "$work_dir/curl.err" | tr '\r\n' ' ' | sed -E 's/[[:space:]]+/ /g; s/^[[:space:]]+//; s/[[:space:]]+$//')"
    if [ "$SKIP_PUBLIC_SMOKE" = "1" ]; then
      last_diag="in-cluster healthz proxy failed: ${curl_err:-unknown error}"
    else
      last_diag="HTTP fetch failed: ${curl_err:-unknown error}"
    fi
  fi

  now_ts="$(date +%s)"
  remaining=$((deadline_ts - now_ts))
  if [ "$remaining" -le 0 ]; then
    break
  fi
  sleep_sec="$PARITY_POLL_INTERVAL_SEC"
  if [ "$sleep_sec" -gt "$remaining" ]; then
    sleep_sec="$remaining"
  fi
  sleep "$sleep_sec"
done

if [ "$parity_ok" -ne 1 ]; then
  perform_rollback \
    "tier-parity timed out after ${PARITY_TIMEOUT_SEC}s (${last_diag})" \
    "$TARGET_VERSION" "$PREV_REVISION" "$PREV_VERSION"
  exit 1
fi

smoke_get() {
  local url="$1" body="$2" hdr="$3" code
  : >"$body"
  : >"$hdr"
  code="$("$CURL_BIN" -sS --max-time 10 -D "$hdr" -o "$body" -w '%{http_code}' "$url" 2>>"$work_dir/smoke.err")" || code="000"
  printf '%s' "${code:-000}"
}

# Default cloud smoke: the API answers /api/v1/healthz with the target version, the fleet
# report is allUp/allVersionMatch on it, and the web root serves a 200 HTML page whose
# data-testid="ui-version" element shows the target version (index.html renders it before
# React mounts) and whose X-Hugo-Version, when sent, is the target version. A page without
# that element must send X-Hugo-Version equal to the target and be the app shell.
builtin_cloud_smoke() {
  if [ -z "$API_URL" ] || [ -z "$WEB_URL" ]; then
    echo "smoke: API and web URLs are unknown (pass --api-url/--web-url or set Terraform edge_hosts)" >&2
    return 1
  fi
  local api="${API_URL%/}" web="${WEB_URL%/}" body="$work_dir/smoke.body" hdr="$work_dir/smoke.hdr" code verdict
  : >"$work_dir/smoke.err"

  code="$(smoke_get "$api/api/v1/healthz" "$body" "$hdr")"
  verdict="$(python3 - "$code" "$body" "$hdr" "$TARGET_VERSION" <<'PY'
import json, sys
code, body, hdr, want = sys.argv[1:5]
if code != "200":
    print(f"GET /api/v1/healthz returned HTTP {code}")
    sys.exit(1)
version = ""
for line in open(hdr, encoding="utf-8", errors="replace"):
    name, _, value = line.partition(":")
    if name.strip().lower() == "x-hugo-version":
        version = value.strip()
if not version:
    try:
        doc = json.load(open(body, encoding="utf-8"))
        version = str(doc.get("version") or "") if isinstance(doc, dict) else ""
    except (OSError, ValueError):
        version = ""
if version != want:
    print(f"GET /api/v1/healthz reports version {version!r} (expected {want!r})")
    sys.exit(1)
PY
)" || { echo "smoke: ${verdict}" >&2; return 1; }
  printf 'smoke: api /api/v1/healthz 200 version=%s\n' "$TARGET_VERSION"

  code="$(smoke_get "$api/api/v1/healthz?all=true" "$body" "$hdr")"
  verdict="$(python3 - "$code" "$body" "$TARGET_VERSION" <<'PY'
import json, sys
code, body, want = sys.argv[1:4]
if code != "200":
    print(f"GET /api/v1/healthz?all=true returned HTTP {code}")
    sys.exit(1)
try:
    doc = json.load(open(body, encoding="utf-8"))
except (OSError, ValueError):
    print("GET /api/v1/healthz?all=true did not return JSON")
    sys.exit(1)
if not isinstance(doc, dict):
    print("GET /api/v1/healthz?all=true did not return a JSON object")
    sys.exit(1)
problems = []
if doc.get("allUp") is not True:
    problems.append(f"allUp={doc.get('allUp')!r}")
if doc.get("allVersionMatch") is not True:
    problems.append(f"allVersionMatch={doc.get('allVersionMatch')!r}")
if doc.get("version") != want:
    problems.append(f"version={doc.get('version')!r} (expected {want!r})")
if problems:
    print("GET /api/v1/healthz?all=true: " + "; ".join(problems))
    sys.exit(1)
PY
)" || { echo "smoke: ${verdict}" >&2; return 1; }
  printf 'smoke: api /api/v1/healthz?all=true allUp=true allVersionMatch=true\n'

  code="$(smoke_get "$web/" "$body" "$hdr")"
  verdict="$(python3 - "$code" "$body" "$hdr" "$TARGET_VERSION" <<'PY'
import re, sys
from html.parser import HTMLParser
code, body, hdr, want = sys.argv[1:5]
if code != "200":
    print(f"web / returned HTTP {code}")
    sys.exit(1)
header = None
for line in open(hdr, encoding="utf-8", errors="replace"):
    name, _, value = line.partition(":")
    if name.strip().lower() == "x-hugo-version":
        header = value.strip()
if header is not None and header != want:
    print(f"web / sends X-Hugo-Version {header!r} (expected {want!r})")
    sys.exit(1)
page = open(body, encoding="utf-8", errors="replace").read()
if not re.search(r"<html[\s>]", page, re.IGNORECASE):
    print("web / did not return an HTML page")
    sys.exit(1)

class UiVersion(HTMLParser):
    VOID = {"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "source", "track", "wbr"}

    def __init__(self):
        super().__init__(convert_charrefs=True)
        self.texts, self.depth, self.buf, self.root, self.script = [], 0, [], False, False

    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        self.root = self.root or a.get("id") == "root"
        self.script = self.script or (tag == "script" and bool(a.get("src")))
        if tag in self.VOID:
            return
        if self.depth:
            self.depth += 1
        elif a.get("data-testid") == "ui-version":
            self.depth, self.buf = 1, []

    def handle_endtag(self, tag):
        if self.depth and tag not in self.VOID:
            self.depth -= 1
            if not self.depth:
                self.texts.append(" ".join("".join(self.buf).split()))

    def handle_data(self, data):
        if self.depth:
            self.buf.append(data)

p = UiVersion()
p.feed(page)
if p.texts:
    if not any(want in t for t in p.texts):
        print(f"web / data-testid=\"ui-version\" shows {p.texts[0]!r} (expected {want!r})")
        sys.exit(1)
elif header != want or not (p.root and p.script):
    print(f"web / renders no data-testid=\"ui-version\" with {want} and is not an app shell stamped X-Hugo-Version {want}")
    sys.exit(1)
PY
)" || { echo "smoke: ${verdict}" >&2; return 1; }
  printf 'smoke: web / 200 version=%s\n' "$TARGET_VERSION"
}

# Step 8: Post-deploy smoke suite (failure rolls back to previous release).
if [ "$SKIP_PUBLIC_SMOKE" = "1" ] && [ "$SKIP_SMOKE" != "1" ]; then
  printf "deploy: skipping public HTTPS smoke (SKIP_PUBLIC_SMOKE=1; run 'make ready ENV=%s' once DNS and TLS are active)\n" "$ENV_NAME"
elif [ "$SKIP_SMOKE" != "1" ]; then
  printf 'deploy: running post-deploy smoke suite (env=%s, version=%s)\n' "$ENV_NAME" "$TARGET_VERSION"
  smoke_rc=0
  if [ -n "$SMOKE_CMD" ]; then
    HUGO_ENV="$ENV_NAME" \
    HUGO_BASE_URL="$WEB_URL" \
    HUGO_API_BASE_URL="$API_URL" \
    EXPECTED_VERSION="$TARGET_VERSION" \
    DEPLOY_RELEASE_JSON="$resolved_json" \
      bash -c "$SMOKE_CMD" || smoke_rc=$?
  else
    builtin_cloud_smoke || smoke_rc=$?
  fi
  if [ "$smoke_rc" -ne 0 ]; then
    perform_rollback \
      "post-deploy smoke suite failed (exit ${smoke_rc})" \
      "$TARGET_VERSION" "$PREV_REVISION" "$PREV_VERSION"
    exit 1
  fi
  printf 'deploy: smoke suite PASS (env=%s, version=%s)\n' "$ENV_NAME" "$TARGET_VERSION"
fi

printf 'deploy complete: env=%s version=%s\n' "$ENV_NAME" "$TARGET_VERSION"
