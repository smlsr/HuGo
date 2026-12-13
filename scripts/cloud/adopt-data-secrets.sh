#!/usr/bin/env bash
# Idempotent pre-plan/pre-apply Terraform adoption for pre-created module.data Secret Manager shells (CR-021).
#
# `scripts/cloud/dev-deploy.sh --unseal-only` (or `gsm_put_secret_if_changed`) can create the
# `hugo-google-oidc-client-secret` Secret Manager resource before `make tf-apply` runs. Without
# adoption, Terraform's `module.data.google_secret_manager_secret.manifest["HUGO_GOOGLE_OIDC_CLIENT_SECRET"]`
# would fail with `409 AlreadyExists`. This script inspects GCP Secret Manager and `terraform state list`
# and adopts the existing secret idempotently (via Terraform 1.5+ declarative `import {}` before GKE
# exists in state, or `terraform import` once GKE is in state).
#
# Usage:
#   scripts/cloud/adopt-data-secrets.sh --dir <env_dir> --project <project_id> [--env <env>]
#     [--tf-bin <terraform>] [--gcloud-bin <gcloud>]
set -euo pipefail

if [ "${HUGO_TF_SKIP_ADOPT:-0}" = "1" ]; then
  exit 0
fi

ENV_DIR=""
PROJECT_ID=""
ENV_NAME=""
TF_BIN="${TF_BIN:-terraform}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"

while [ $# -gt 0 ]; do
  case "$1" in
    --dir) ENV_DIR="${2:?missing --dir}"; shift 2 ;;
    --project) PROJECT_ID="${2:?missing --project}"; shift 2 ;;
    --env) ENV_NAME="${2:?missing --env}"; shift 2 ;;
    --tf-bin) TF_BIN="${2:?missing --tf-bin}"; shift 2 ;;
    --gcloud-bin) GCLOUD_BIN="${2:?missing --gcloud-bin}"; shift 2 ;;
    *)
      printf 'adopt-data-secrets.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

[ -n "$ENV_DIR" ] && [ -n "$PROJECT_ID" ] || {
  echo "usage: adopt-data-secrets.sh --dir <env_dir> --project <project_id> [--env <env>]" >&2
  exit 2
}

IMPORT_BLOCK_FILE="${ENV_DIR}/zz_adopt_data_secrets_import.tf"
rm -f "$IMPORT_BLOCK_FILE"

# Only act on Terraform env directories that actually compose module "data".
if [ ! -f "${ENV_DIR}/main.tf" ] || ! grep -qE '^[[:space:]]*module[[:space:]]+"data"' "${ENV_DIR}/main.tf"; then
  exit 0
fi

if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1 || ! command -v "$TF_BIN" >/dev/null 2>&1; then
  exit 0
fi

gcloud_check() {
  local imp="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
  if [ -n "$imp" ]; then
    if "$GCLOUD_BIN" "$@" "--impersonate-service-account=${imp}" >/dev/null 2>&1; then
      return 0
    fi
  fi
  "$GCLOUD_BIN" "$@" >/dev/null 2>&1
}

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
MANIFEST_PATH="${SECRETS_MANIFEST_PATH:-${REPO_ROOT}/scripts/secrets/manifest.yaml}"
TARGET_ENV="${ENV_NAME:-$(basename "$ENV_DIR")}"

CANDIDATE_SECRETS=()
if [ -r "$MANIFEST_PATH" ] && command -v python3 >/dev/null 2>&1; then
  while IFS= read -r pair; do
    [ -n "$pair" ] && CANDIDATE_SECRETS+=("$pair")
  done < <(python3 - "$MANIFEST_PATH" "$TARGET_ENV" <<'PY' 2>/dev/null || true
import sys

manifest_path, target_env = sys.argv[1], sys.argv[2]
try:
    import yaml
    data = yaml.safe_load(open(manifest_path, encoding="utf-8")) or {}
    for entry in data.get("secrets") or []:
        if not isinstance(entry, dict):
            continue
        envs = entry.get("envs") or []
        if target_env and target_env not in envs:
            continue
        key = str(entry.get("key") or "").strip()
        sid = str(entry.get("secret_id") or "").strip()
        if key and sid:
            print(f"{key}:{sid}")
except Exception:
    sys.exit(1)
PY
)
fi

if [ "${#CANDIDATE_SECRETS[@]}" -eq 0 ]; then
  CANDIDATE_SECRETS=(
    "HUGO_GOOGLE_OIDC_CLIENT_SECRET:hugo-google-oidc-client-secret"
    "HUGO_GOOGLE_OIDC_CLIENT_ID:hugo-google-oidc-client-id"
    "HUGO_BOOTSTRAP_ADMIN_PASSWORD:hugo-bootstrap-admin-password"
  )
fi

export TF_VAR_project_id="${TF_VAR_project_id:-$PROJECT_ID}"

STATE_ERR_FILE="$(mktemp)"
trap 'rm -f "$STATE_ERR_FILE"' EXIT
STATE_LIST=""
STATE_RC=0
STATE_LIST="$("$TF_BIN" -chdir="$ENV_DIR" state list 2>"$STATE_ERR_FILE")" || STATE_RC=$?
if [ "$STATE_RC" -ne 0 ]; then
  if grep -qiE 'no state file was found|no state' "$STATE_ERR_FILE"; then
    STATE_LIST=""
  else
    printf '[adopt-data-secrets] error: terraform state list failed (rc=%d):\n' "$STATE_RC" >&2
    cat "$STATE_ERR_FILE" >&2
    exit "$STATE_RC"
  fi
fi

in_state() {
  local addr="$1"
  printf '%s\n' "$STATE_LIST" | grep -Fxq "$addr"
}

# Terraform's legacy `terraform import` CLI validates every root provider block up front and fails
# when `provider "kubernetes"` references an uncreated GKE cluster (`module.gke.cluster_endpoint`).
# Before GKE exists in state, emit Terraform 1.5+ declarative `import {}` blocks so the immediately
# following `terraform plan`/`terraform apply` adopts pre-created secrets in one clean pass.
USE_IMPORT_BLOCKS=0
if grep -qE '^[[:space:]]*provider[[:space:]]+"kubernetes"' "${ENV_DIR}/main.tf" && ! in_state 'module.gke.google_container_cluster.main'; then
  USE_IMPORT_BLOCKS=1
fi

staged_header=0
for pair in "${CANDIDATE_SECRETS[@]}"; do
  SECRET_KEY="${pair%%:*}"
  SECRET_ID="${pair#*:}"
  ADDR="module.data.google_secret_manager_secret.manifest[\"${SECRET_KEY}\"]"
  RESOURCE_ID="projects/${PROJECT_ID}/secrets/${SECRET_ID}"

  if in_state "$ADDR"; then
    continue
  fi

  if ! gcloud_check secrets describe "$SECRET_ID" --project="$PROJECT_ID" --format="value(name)"; then
    continue
  fi

  if [ "$USE_IMPORT_BLOCKS" -eq 1 ]; then
    printf '[adopt-data-secrets] staging declarative import for pre-existing secret %s -> %s\n' "$SECRET_ID" "$ADDR"
    if [ "$staged_header" -eq 0 ]; then
      cat > "$IMPORT_BLOCK_FILE" <<'EOF'
# Generated automatically by scripts/cloud/adopt-data-secrets.sh for pre-GKE initial apply adoption.
# Removed automatically once the imported secrets are present in Terraform state.
EOF
      staged_header=1
    fi
    cat >> "$IMPORT_BLOCK_FILE" <<EOF

import {
  to = ${ADDR}
  id = "${RESOURCE_ID}"
}
EOF
  else
    printf '[adopt-data-secrets] importing pre-existing secret %s into %s\n' "$SECRET_ID" "$ADDR"
    "$TF_BIN" -chdir="$ENV_DIR" import -input=false "$ADDR" "$RESOURCE_ID"
  fi
done
