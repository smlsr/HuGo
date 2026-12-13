#!/usr/bin/env bash
# Idempotent pre-plan/pre-apply Terraform adoption for pre-bootstrapped Cloud Build CI resources (CR-015).
#
# When `scripts/ci/cloudbuild-run.sh` bootstraps `gs://<project>-hugo-ci-cache` before Terraform
# has been applied to an environment composing `module "cloudbuild"`, a plain `terraform apply`
# would hit `409 Conflict`. This script inspects GCP and `terraform state list` and imports
# `module.cloudbuild.google_storage_bucket.ci_cache[0]` (and `worker[0]` if pre-existing)
# idempotently before plan/apply runs.
#
# Usage:
#   scripts/cloud/adopt-cloudbuild.sh --dir <env_dir> --project <project_id>
#     [--bucket <bucket>] [--worker-sa-id <id>] [--tf-bin <terraform>] [--gcloud-bin <gcloud>]
set -euo pipefail

if [ "${HUGO_TF_SKIP_ADOPT:-0}" = "1" ]; then
  exit 0
fi

ENV_DIR=""
PROJECT_ID=""
BUCKET_NAME=""
WORKER_SA_ID="hugo-ci-cloudbuild"
TF_BIN="${TF_BIN:-terraform}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"

while [ $# -gt 0 ]; do
  case "$1" in
    --dir) ENV_DIR="${2:?missing --dir}"; shift 2 ;;
    --project) PROJECT_ID="${2:?missing --project}"; shift 2 ;;
    --bucket) BUCKET_NAME="${2:?missing --bucket}"; shift 2 ;;
    --worker-sa-id) WORKER_SA_ID="${2:?missing --worker-sa-id}"; shift 2 ;;
    --tf-bin) TF_BIN="${2:?missing --tf-bin}"; shift 2 ;;
    --gcloud-bin) GCLOUD_BIN="${2:?missing --gcloud-bin}"; shift 2 ;;
    *)
      printf 'adopt-cloudbuild.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

[ -n "$ENV_DIR" ] && [ -n "$PROJECT_ID" ] || {
  echo "usage: adopt-cloudbuild.sh --dir <env_dir> --project <project_id>" >&2
  exit 2
}

# Only act on Terraform env directories that actually compose module "cloudbuild".
if [ ! -f "${ENV_DIR}/main.tf" ] || ! grep -qE '^[[:space:]]*module[[:space:]]+"cloudbuild"' "${ENV_DIR}/main.tf"; then
  exit 0
fi

if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1 || ! command -v "$TF_BIN" >/dev/null 2>&1; then
  exit 0
fi

if [ -z "$BUCKET_NAME" ]; then
  BUCKET_NAME="${PROJECT_ID}-hugo-ci-cache"
fi
WORKER_SA_EMAIL="${WORKER_SA_ID}@${PROJECT_ID}.iam.gserviceaccount.com"

gcloud_check() {
  local imp="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
  if [ -n "$imp" ]; then
    if "$GCLOUD_BIN" "$@" "--impersonate-service-account=${imp}" >/dev/null 2>&1; then
      return 0
    fi
  fi
  "$GCLOUD_BIN" "$@" >/dev/null 2>&1
}

resolve_tf_bool() {
  local var_name="$1"
  local env_key="TF_VAR_${var_name}"
  local env_val="${!env_key:-}"
  if [ -n "$env_val" ]; then
    case "$(printf '%s' "$env_val" | tr '[:upper:]' '[:lower:]')" in
      false|0) printf 'false\n'; return 0 ;;
      true|1) printf 'true\n'; return 0 ;;
    esac
  fi

  python3 - "$ENV_DIR" "$var_name" <<'PYEOF'
import glob, json, os, re, sys

env_dir, var_name = sys.argv[1], sys.argv[2]

def parse_hcl_bool(path, key):
    try:
        raw = open(path, "r", encoding="utf-8", errors="replace").read()
    except OSError:
        return None
    # Strip /* ... */ block comments first, then line comments (# or //).
    raw = re.sub(r"/\*.*?\*/", "", raw, flags=re.DOTALL)
    val = None
    pat = re.compile(r"^\s*" + re.escape(key) + r"\s*=\s*(true|false)\b", re.IGNORECASE)
    for line in raw.splitlines():
        line = re.split(r"(?:#|//)", line, maxsplit=1)[0]
        m = pat.match(line)
        if m:
            val = m.group(1).lower()
    return val

def parse_json_bool(path, key):
    try:
        data = json.load(open(path, "r", encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if isinstance(data, dict) and key in data:
        v = data[key]
        if isinstance(v, bool):
            return "true" if v else "false"
        if isinstance(v, str) and v.lower() in ("true", "false"):
            return v.lower()
    return None

# Follow Terraform auto-loaded tfvars precedence (lowest to highest):
# terraform.tfvars -> terraform.tfvars.json -> *.auto.tfvars / *.auto.tfvars.json (lexical).
candidates = []
for fixed in ("terraform.tfvars", "terraform.tfvars.json"):
    p = os.path.join(env_dir, fixed)
    if os.path.isfile(p):
        candidates.append(p)
auto_files = sorted(
    glob.glob(os.path.join(env_dir, "*.auto.tfvars"))
    + glob.glob(os.path.join(env_dir, "*.auto.tfvars.json"))
)
candidates.extend(auto_files)

result = "true"
for path in candidates:
    parsed = parse_json_bool(path, var_name) if path.endswith(".json") else parse_hcl_bool(path, var_name)
    if parsed is not None:
        result = parsed
print(result)
PYEOF
}

NEED_BUCKET_CHECK=1
if [ "$(resolve_tf_bool cloudbuild_create_bucket)" = "false" ]; then
  NEED_BUCKET_CHECK=0
fi

NEED_SA_CHECK=1
if [ "$(resolve_tf_bool cloudbuild_create_worker_sa)" = "false" ]; then
  NEED_SA_CHECK=0
fi

BUCKET_EXISTS=0
if [ "$NEED_BUCKET_CHECK" -eq 1 ]; then
  if gcloud_check storage buckets describe "gs://${BUCKET_NAME}" --project="$PROJECT_ID" --format="value(name)"; then
    BUCKET_EXISTS=1
  fi
fi

SA_EXISTS=0
if [ "$NEED_SA_CHECK" -eq 1 ]; then
  if gcloud_check iam service-accounts describe "$WORKER_SA_EMAIL" --project="$PROJECT_ID" --format="value(email)"; then
    SA_EXISTS=1
  fi
fi

IMPORT_BLOCK_FILE="${ENV_DIR}/zz_adopt_cloudbuild_import.tf"
rm -f "$IMPORT_BLOCK_FILE"

# Exit cleanly without touching Terraform state if neither resource pre-exists in GCP.
if [ "$BUCKET_EXISTS" -eq 0 ] && [ "$SA_EXISTS" -eq 0 ]; then
  exit 0
fi

export TF_VAR_project_id="${TF_VAR_project_id:-$PROJECT_ID}"

STATE_LIST="$("$TF_BIN" -chdir="$ENV_DIR" state list 2>/dev/null || true)"

in_state() {
  local addr="$1"
  printf '%s\n' "$STATE_LIST" | grep -Fxq "$addr"
}

# Terraform's legacy `terraform import` CLI validates every root provider block up front and fails
# when `provider "kubernetes"` references an uncreated GKE cluster (`module.gke.cluster_endpoint`).
# Before GKE exists in state, emit Terraform 1.5+ declarative `import {}` blocks so the immediately
# following `terraform plan`/`terraform apply` adopts pre-bootstrapped resources in one clean pass.
USE_IMPORT_BLOCKS=0
if grep -qE '^[[:space:]]*provider[[:space:]]+"kubernetes"' "${ENV_DIR}/main.tf" && ! in_state 'module.gke.google_container_cluster.main'; then
  USE_IMPORT_BLOCKS=1
fi

append_import_block() {
  local addr="$1"
  local resource_id="$2"
  if [ ! -f "$IMPORT_BLOCK_FILE" ]; then
    cat > "$IMPORT_BLOCK_FILE" <<'EOF'
# Generated automatically by scripts/cloud/adopt-cloudbuild.sh for pre-GKE initial apply adoption.
# Removed automatically once the imported resources are present in Terraform state.
EOF
  fi
  cat >> "$IMPORT_BLOCK_FILE" <<EOF

import {
  to = ${addr}
  id = "${resource_id}"
}
EOF
}

if [ "$BUCKET_EXISTS" -eq 1 ]; then
  if ! in_state 'module.cloudbuild.google_storage_bucket.ci_cache[0]' && ! in_state 'module.cloudbuild.google_storage_bucket.ci_cache'; then
    if [ "$USE_IMPORT_BLOCKS" -eq 1 ]; then
      printf '[adopt-cloudbuild] staging declarative import for pre-existing bucket gs://%s -> module.cloudbuild.google_storage_bucket.ci_cache[0]\n' "$BUCKET_NAME"
      append_import_block 'module.cloudbuild.google_storage_bucket.ci_cache[0]' "$BUCKET_NAME"
    else
      printf '[adopt-cloudbuild] importing pre-existing bucket gs://%s into module.cloudbuild.google_storage_bucket.ci_cache[0]\n' "$BUCKET_NAME"
      "$TF_BIN" -chdir="$ENV_DIR" import -input=false 'module.cloudbuild.google_storage_bucket.ci_cache[0]' "$BUCKET_NAME"
    fi
  fi
fi

if [ "$SA_EXISTS" -eq 1 ]; then
  if ! in_state 'module.cloudbuild.google_service_account.worker[0]' && ! in_state 'module.cloudbuild.google_service_account.worker'; then
    if [ "$USE_IMPORT_BLOCKS" -eq 1 ]; then
      printf '[adopt-cloudbuild] staging declarative import for pre-existing worker SA %s -> module.cloudbuild.google_service_account.worker[0]\n' "$WORKER_SA_EMAIL"
      append_import_block 'module.cloudbuild.google_service_account.worker[0]' "projects/${PROJECT_ID}/serviceAccounts/${WORKER_SA_EMAIL}"
    else
      printf '[adopt-cloudbuild] importing pre-existing worker SA %s into module.cloudbuild.google_service_account.worker[0]\n' "$WORKER_SA_EMAIL"
      "$TF_BIN" -chdir="$ENV_DIR" import -input=false 'module.cloudbuild.google_service_account.worker[0]' "projects/${PROJECT_ID}/serviceAccounts/${WORKER_SA_EMAIL}"
    fi
  fi
fi
