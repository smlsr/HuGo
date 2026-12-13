#!/usr/bin/env bash
# Retrieve fresh-deployment cloud login URL and bootstrap admin credentials from
# GCP Secret Manager without printing secrets in CI deploy logs (CR-026).
#
# Usage:
#   scripts/cloud/creds.sh --env <env> [--project <id>] [--site-domain <host>]
#                          [--impersonate-sa <sa> | --no-impersonate]
#                          [--secret-id <id>] [--tf-dir <dir>] [--gcloud-bin <bin>]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

ENV_NAME="${ENV:-dev}"
PROJECT_ID="${PROJECT:-${GCP_PROJECT:-}}"
SITE_DOMAIN_VAL="${SITE_DOMAIN:-}"
IMPERSONATE="${IMPERSONATE_SA:-}"
NO_IMPERSONATE_VAL="${NO_IMPERSONATE:-0}"
SECRET_ID_EXPLICIT="${BOOTSTRAP_SECRET_ID:-}"
TF_DIR_VAL="${TF_DIR:-}"
TF_ENVS_DIR_VAL="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}"
GCLOUD_BIN_VAL="${GCLOUD_BIN:-gcloud}"
BOOTSTRAP_EMAIL="${HUGO_BOOTSTRAP_ADMIN_EMAIL:-admin@hugoai.smldev.net}"
BOOTSTRAP_USERNAME="${HUGO_BOOTSTRAP_ADMIN_USERNAME:-admin}"

usage() {
  cat >&2 <<'EOF'
usage: scripts/cloud/creds.sh [--env <env>] [--project <gcp-project-id>] [--site-domain <host>]
                              [--impersonate-sa <sa> | --no-impersonate] [--secret-id <gsm-secret-id>]
                              [--tf-dir <dir>] [--gcloud-bin <bin>]
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env) [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; usage; exit 2; }; ENV_NAME="$2"; shift 2 ;;
    --env=*) ENV_NAME="${1#*=}"; shift ;;
    --project) [ $# -ge 2 ] || { echo "error: --project requires a value" >&2; usage; exit 2; }; PROJECT_ID="$2"; shift 2 ;;
    --project=*) PROJECT_ID="${1#*=}"; shift ;;
    --site-domain) [ $# -ge 2 ] || { echo "error: --site-domain requires a value" >&2; usage; exit 2; }; SITE_DOMAIN_VAL="$2"; shift 2 ;;
    --site-domain=*) SITE_DOMAIN_VAL="${1#*=}"; shift ;;
    --impersonate-sa) [ $# -ge 2 ] || { echo "error: --impersonate-sa requires a value" >&2; usage; exit 2; }; IMPERSONATE="$2"; shift 2 ;;
    --impersonate-sa=*) IMPERSONATE="${1#*=}"; shift ;;
    --no-impersonate) NO_IMPERSONATE_VAL="1"; shift ;;
    --secret-id) [ $# -ge 2 ] || { echo "error: --secret-id requires a value" >&2; usage; exit 2; }; SECRET_ID_EXPLICIT="$2"; shift 2 ;;
    --secret-id=*) SECRET_ID_EXPLICIT="${1#*=}"; shift ;;
    --tf-dir) [ $# -ge 2 ] || { echo "error: --tf-dir requires a value" >&2; usage; exit 2; }; TF_DIR_VAL="$2"; shift 2 ;;
    --tf-dir=*) TF_DIR_VAL="${1#*=}"; shift ;;
    --gcloud-bin) [ $# -ge 2 ] || { echo "error: --gcloud-bin requires a value" >&2; usage; exit 2; }; GCLOUD_BIN_VAL="$2"; shift 2 ;;
    --gcloud-bin=*) GCLOUD_BIN_VAL="${1#*=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "error: unknown argument: $1" >&2; usage; exit 2 ;;
  esac
done

if [[ ! "$ENV_NAME" =~ ^[a-z0-9-]+$ ]]; then
  echo "error: invalid ENV '$ENV_NAME'" >&2
  exit 2
fi

if [ -z "$TF_DIR_VAL" ]; then
  TF_DIR_VAL="${TF_ENVS_DIR_VAL}/${ENV_NAME}"
fi

# Resolve project and installer SA from backend.hcl when present; ignore any
# backend.hcl SA belonging to a different project than the resolved PROJECT_ID.
backend_sa=""
if [ -r "${TF_DIR_VAL}/backend.hcl" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate\"[[:space:]]*$ ]]; then
      [ -n "$PROJECT_ID" ] || PROJECT_ID="${BASH_REMATCH[1]}"
    elif [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      backend_sa="${BASH_REMATCH[1]}"
      if [ -z "$PROJECT_ID" ] && [[ "$backend_sa" =~ ^hugo-installer@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
        PROJECT_ID="${BASH_REMATCH[1]}"
      fi
    fi
  done < "${TF_DIR_VAL}/backend.hcl"
fi

if ! command -v "$GCLOUD_BIN_VAL" >/dev/null 2>&1; then
  echo "error: ${GCLOUD_BIN_VAL} not found on PATH; install Google Cloud SDK and retry" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-cloud-creds.XXXXXX")"
chmod 0700 "$TMP_DIR"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT INT TERM

# Support inline JSON or file-path GCP_SA in isolated temporary CLOUDSDK_CONFIG.
if [ -n "${GCP_SA:-}" ]; then
  export CLOUDSDK_CONFIG="${TMP_DIR}/gcloud"
  mkdir -p "$CLOUDSDK_CONFIG"
  chmod 0700 "$CLOUDSDK_CONFIG"
  sa_key="${TMP_DIR}/sa.json"
  if [ -r "$GCP_SA" ]; then
    cp "$GCP_SA" "$sa_key"
  else
    printf '%s' "$GCP_SA" > "$sa_key"
  fi
  chmod 0600 "$sa_key"
  env -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT \
    "$GCLOUD_BIN_VAL" auth activate-service-account --key-file="$sa_key" >/dev/null 2>"${TMP_DIR}/auth.err" || {
    echo "error: failed to activate GCP_SA service account" >&2
    if [ -r "${REPO_ROOT}/scripts/deploy/redact.py" ]; then
      python3 "${REPO_ROOT}/scripts/deploy/redact.py" < "${TMP_DIR}/auth.err" >&2 || true
    fi
    exit 1
  }
fi

if [ -z "$PROJECT_ID" ]; then
  PROJECT_ID="$(env -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT \
    "$GCLOUD_BIN_VAL" config get-value project 2>/dev/null | tr -d '[:space:]' || true)"
fi
if [ -z "$PROJECT_ID" ] || [ "$PROJECT_ID" = "(unset)" ]; then
  echo "error: could not determine GCP project; pass PROJECT=<gcp-project-id>" >&2
  exit 2
fi

# Drop backend.hcl SA when it belongs to a different project than PROJECT_ID.
if [ -n "$backend_sa" ] && [[ "$backend_sa" != *"@${PROJECT_ID}.iam.gserviceaccount.com" ]]; then
  backend_sa=""
fi

if [ -z "$SITE_DOMAIN_VAL" ]; then
  if [ -r "${REPO_ROOT}/scripts/cloud/site_domain.sh" ] && [ -d "$TF_DIR_VAL" ]; then
    SITE_DOMAIN_VAL="$(bash "${REPO_ROOT}/scripts/cloud/site_domain.sh" --dir "$TF_DIR_VAL" 2>/dev/null | tr -d '[:space:]' || true)"
  fi
  SITE_DOMAIN_VAL="${SITE_DOMAIN_VAL:-hugoai.smldev.net}"
fi

# Never allow ambient impersonation env vars to bypass --no-impersonate or the self-impersonation guard.
unset CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT GOOGLE_IMPERSONATE_SERVICE_ACCOUNT

# Resolve impersonation safely via shared self-impersonation guard.
gcloud_extra=()
if [ "$NO_IMPERSONATE_VAL" != "1" ]; then
  target_sa="${IMPERSONATE:-${backend_sa:-hugo-installer@${PROJECT_ID}.iam.gserviceaccount.com}}"
  case "$(printf '%s' "$target_sa" | tr '[:upper:]' '[:lower:]')" in
    ""|none|false|0|off|no) target_sa="" ;;
  esac
  if [ -n "$target_sa" ] && [ -r "${REPO_ROOT}/scripts/deploy/impersonation.sh" ]; then
    skip_imp="$(IMPERSONATE_SA="$IMPERSONATE" NO_IMPERSONATE="$NO_IMPERSONATE_VAL" \
      bash "${REPO_ROOT}/scripts/deploy/impersonation.sh" --target-sa "$target_sa" --gcloud-bin "$GCLOUD_BIN_VAL")"
    if [ "$skip_imp" != "1" ]; then
      gcloud_extra+=("--impersonate-service-account=${target_sa}")
    fi
  elif [ -n "$target_sa" ]; then
    gcloud_extra+=("--impersonate-service-account=${target_sa}")
  fi
fi

# Match internal/seed/cloud_hygiene.go isUsableBootstrapPassword exactly:
# skip empty, whitespace-only, or placeholder (__GENERATE*, changeme, etc.) payloads.
is_usable_password() {
  local trimmed="$1" lower
  [ -n "$trimmed" ] || return 1
  lower="$(printf '%s' "$trimmed" | tr '[:upper:]' '[:lower:]')"
  case "$lower" in
    __generate*|placeholder|changeme|replace-me|todo) return 1 ;;
  esac
  return 0
}

candidates=()
if [ -n "$SECRET_ID_EXPLICIT" ]; then
  candidates+=("$SECRET_ID_EXPLICIT")
else
  # Canonical lookup order matching internal/seed/cloud_hygiene.go ResolveBootstrapAdminPassword.
  candidates+=("hugo-bootstrap-admin-password" "hugo-admin-password")
fi

found_secret_id=""
found_password=""
for sid in "${candidates[@]}"; do
  raw_val="$("$GCLOUD_BIN_VAL" secrets versions access latest \
    --secret="$sid" \
    --project="$PROJECT_ID" \
    ${gcloud_extra[@]+"${gcloud_extra[@]}"} \
    2>"${TMP_DIR}/access.err" || true)"
  val="$(printf '%s' "$raw_val" | python3 -c 'import sys; sys.stdout.write(sys.stdin.read().strip())')"
  if is_usable_password "$val"; then
    found_secret_id="$sid"
    found_password="$val"
    break
  fi
done

if [ -z "$found_password" ]; then
  echo "error: no usable enabled bootstrap admin password version found in GCP Secret Manager (project=${PROJECT_ID}, tried: ${candidates[*]})" >&2
  echo "hint: run 'make cloud-up ENV=${ENV_NAME} PROJECT=${PROJECT_ID}' or add a version to hugo-bootstrap-admin-password" >&2
  if [ -s "${TMP_DIR}/access.err" ] && [ -r "${REPO_ROOT}/scripts/deploy/redact.py" ]; then
    python3 "${REPO_ROOT}/scripts/deploy/redact.py" < "${TMP_DIR}/access.err" >&2 || true
  fi
  exit 1
fi

cat <<EOF
HuGo Cloud Credentials (ENV=${ENV_NAME}, PROJECT=${PROJECT_ID})
  Login URL  : https://${SITE_DOMAIN_VAL}/login
  Email      : ${BOOTSTRAP_EMAIL}
  Username   : ${BOOTSTRAP_USERNAME}
  Password   : ${found_password}
  GSM Secret : ${found_secret_id}
EOF
