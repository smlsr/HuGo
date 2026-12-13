#!/usr/bin/env bash
# Idempotent pre-plan/pre-apply Terraform adoption of the edge static IPv4 address (CR-019).
#
# `scripts/cloud/provision-edge-ip.sh` (`make cloud-ip`, `.github/workflows/edge-ip.yml`) reserves
# `hugo-<env>-edge-ip` before Terraform runs so the operator can publish the DNS A record early, and
# `make cloud-down` keeps the address by dropping it from state. Without adoption, `terraform apply`
# would fail with `409 alreadyExists`, or a fresh address would break the published A record. This
# script imports the existing address into `module.edge.google_compute_global_address.edge`.
#
# Usage:
#   scripts/cloud/adopt-edge.sh --dir <env_dir> --project <project_id> [--env <env>]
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
ADDR='module.edge.google_compute_global_address.edge'

while [ $# -gt 0 ]; do
  case "$1" in
    --dir) ENV_DIR="${2:?missing --dir}"; shift 2 ;;
    --project) PROJECT_ID="${2:?missing --project}"; shift 2 ;;
    --env) ENV_NAME="${2:?missing --env}"; shift 2 ;;
    --tf-bin) TF_BIN="${2:?missing --tf-bin}"; shift 2 ;;
    --gcloud-bin) GCLOUD_BIN="${2:?missing --gcloud-bin}"; shift 2 ;;
    *)
      printf 'adopt-edge.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

[ -n "$ENV_DIR" ] && [ -n "$PROJECT_ID" ] || {
  echo "usage: adopt-edge.sh --dir <env_dir> --project <project_id> [--env <env>]" >&2
  exit 2
}

if [ ! -f "${ENV_DIR}/main.tf" ] || ! grep -qE '^[[:space:]]*module[[:space:]]+"edge"' "${ENV_DIR}/main.tf"; then
  exit 0
fi

if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1 || ! command -v "$TF_BIN" >/dev/null 2>&1; then
  exit 0
fi

[ -n "$ENV_NAME" ] || ENV_NAME="$(basename "$ENV_DIR")"
if [[ ! "$ENV_NAME" =~ ^[a-z0-9-]+$ ]]; then
  printf 'adopt-edge.sh: invalid env %s\n' "'$ENV_NAME'" >&2
  exit 2
fi
IP_NAME="hugo-${ENV_NAME}-edge-ip"

describe_args=(compute addresses describe "$IP_NAME" --global "--project=${PROJECT_ID}" "--format=value(address)")
imp="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
exists=0
if [ -n "$imp" ] && "$GCLOUD_BIN" "${describe_args[@]}" "--impersonate-service-account=${imp}" >/dev/null 2>&1; then
  exists=1
elif "$GCLOUD_BIN" "${describe_args[@]}" >/dev/null 2>&1; then
  exists=1
fi
[ "$exists" -eq 1 ] || exit 0

export TF_VAR_project_id="${TF_VAR_project_id:-$PROJECT_ID}"
if "$TF_BIN" -chdir="$ENV_DIR" state list 2>/dev/null | grep -Fxq "$ADDR"; then
  exit 0
fi

printf '[adopt-edge] importing pre-reserved static IP %s into %s\n' "$IP_NAME" "$ADDR"
"$TF_BIN" -chdir="$ENV_DIR" import -input=false "$ADDR" "projects/${PROJECT_ID}/global/addresses/${IP_NAME}"
