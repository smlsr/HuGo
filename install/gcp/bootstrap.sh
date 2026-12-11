#!/usr/bin/env bash
# HUGO cloud bootstrap: the ONE command a person runs. Everything after this is Terraform under hugo-installer.
# Usage: install/gcp/bootstrap.sh --project <id> [--region <region>] [--repo <owner/name>] [--dry-run]
set -euo pipefail

usage() {
  echo "usage: install/gcp/bootstrap.sh --project <id> [--region us-central1] [--repo owner/name] [--dry-run]" >&2
}

PROJECT=""
REGION="us-central1"
REPO=""
DRY=0

while [ $# -gt 0 ]; do
  case "$1" in
    --project)
      [ $# -ge 2 ] && [[ "$2" != -* ]] || { echo "error: --project requires a value" >&2; usage; exit 2; }
      PROJECT="$2"
      shift 2
      ;;
    --region)
      [ $# -ge 2 ] && [[ "$2" != -* ]] || { echo "error: --region requires a value" >&2; usage; exit 2; }
      REGION="$2"
      shift 2
      ;;
    --repo)
      [ $# -ge 2 ] && [[ "$2" != -* ]] || { echo "error: --repo requires a value" >&2; usage; exit 2; }
      REPO="$2"
      shift 2
      ;;
    --dry-run)
      DRY=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown arg $1" >&2
      usage
      exit 2
      ;;
  esac
done

[ -n "$PROJECT" ] || { usage; exit 2; }
if [ -n "$REPO" ] && [[ ! "$REPO" =~ ^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$ ]]; then
  echo "error: --repo must be in owner/name format (got '$REPO')" >&2
  exit 2
fi

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROLES_FILE="${HERE}/roles.txt"
if [ ! -r "$ROLES_FILE" ]; then
  echo "error: roles file not found: $ROLES_FILE" >&2
  exit 1
fi

if [ "$DRY" = 0 ] && ! command -v gcloud >/dev/null 2>&1; then
  echo "error: gcloud not found on PATH; install Google Cloud CLI and retry" >&2
  exit 1
fi

ERR_FILE="$(mktemp)"
OUT_FILE="$(mktemp)"
trap 'rm -f "$ERR_FILE" "$OUT_FILE"' EXIT

SA="hugo-installer"
SA_EMAIL="${SA}@${PROJECT}.iam.gserviceaccount.com"
BUCKET="${PROJECT}-hugo-tfstate"

BOOTSTRAP_APIS=(
  serviceusage.googleapis.com
  cloudresourcemanager.googleapis.com
  iam.googleapis.com
  iamcredentials.googleapis.com
  sts.googleapis.com
  storage.googleapis.com
)

print_cmd() {
  local out="+" arg
  for arg in "$@"; do
    if [[ "$arg" =~ [[:space:]\'] ]] && [[ ! "$arg" =~ [\"\\\$] ]]; then
      out+=" \"${arg}\""
    elif [[ "$arg" =~ [[:space:]\"\'\\$\(\)\&\;\|\<\>] ]]; then
      out+=" $(printf '%q' "$arg")"
    else
      out+=" ${arg}"
    fi
  done
  printf '%s\n' "$out"
}

run() {
  if [ "$DRY" = 1 ]; then
    print_cmd "$@"
    return 0
  fi
  "$@"
}

is_auth_refused() {
  grep -qiE \
    '(^|[^[:alnum:]_])UNAUTHENTICATED([^[:alnum:]_]|$)|invalid_grant|Reauthentication (required|failed)|refreshing your current auth tokens|not have valid authentication|token has been expired|credentials were not found|not logged in|do not currently have an active account|gcloud auth login|(HTTP([[:space:]]+(status|code))?|status|code)[[:space:]:=]+401([^[:alnum:]_]|$)' \
    <<< "$1"
}

is_perm_denied() {
  grep -qiE \
    '(^|[^[:alnum:]_])PERMISSION_DENIED([^[:alnum:]_]|$)|does not have permission|Policy update access denied|Caller does not have required permission|Permission [^[:cntrl:]]*denied|(HTTP([[:space:]]+(status|code))?|status|code)[[:space:]:=]+403([^[:alnum:]_]|$)|(^|[^[:alnum:]_])Forbidden([^[:alnum:]_]|$)' \
    <<< "$1"
}

redact_err() {
  sed -E \
    -e 's/[Uu]ser \[[^]]*\]/User [redacted]/g' \
    -e 's/[Aa]ccount \[[^]]*\]/account [redacted]/g' \
    -e 's/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/[redacted-email]/g' \
    -e 's/Bearer [A-Za-z0-9._~+\/=-]+/Bearer [redacted]/g' \
    <<< "$1"
}

handle_gcloud_error() {
  local perm="$1" context="$2" err_msg="$3"
  if is_perm_denied "$err_msg"; then
    printf 'error: failed to %s: missing permission %s\n' "$context" "$perm" >&2
    printf 'hint: re-run as a project Owner or IAM Admin with %s\n' "$perm" >&2
    exit 1
  fi
  if is_auth_refused "$err_msg"; then
    printf 'error: failed to %s: authentication refused (401/UNAUTHENTICATED)\n' "$context" >&2
    printf "hint: run 'gcloud auth login' or refresh your active credentials\n" >&2
    exit 1
  fi
  printf 'error: failed to %s\n' "$context" >&2
  redact_err "$err_msg" >&2
  exit 1
}

run_with_perm_check() {
  local perm="$1" context="$2"
  shift 2
  if [ "$DRY" = 1 ]; then
    print_cmd "$@"
    return 0
  fi
  : > "$ERR_FILE"
  if "$@" >/dev/null 2>"$ERR_FILE"; then
    return 0
  fi
  handle_gcloud_error "$perm" "$context" "$(cat "$ERR_FILE")"
}

capture_with_perm_check() {
  local perm="$1" context="$2"
  shift 2
  : > "$OUT_FILE"
  : > "$ERR_FILE"
  if "$@" >"$OUT_FILE" 2>"$ERR_FILE"; then
    cat "$OUT_FILE"
    return 0
  fi
  handle_gcloud_error "$perm" "$context" "$(cat "$ERR_FILE")"
}

echo "== enabling bootstrap APIs"
if [ "$DRY" = 1 ]; then
  run gcloud services enable --project "$PROJECT" "${BOOTSTRAP_APIS[@]}"
else
  enabled_apis="$(gcloud services list --enabled --project "$PROJECT" --format='value(config.name)' 2>/dev/null || true)"
  missing_apis=()
  for api in "${BOOTSTRAP_APIS[@]}"; do
    if [ -n "$enabled_apis" ] && grep -Fxq -- "$api" <<< "$enabled_apis"; then
      echo "exists: api ${api}"
    else
      missing_apis+=("$api")
    fi
  done
  if [ "${#missing_apis[@]}" -gt 0 ]; then
    run_with_perm_check "serviceusage.services.enable" \
      "enable bootstrap APIs on project ${PROJECT}" \
      gcloud services enable --project "$PROJECT" "${missing_apis[@]}"
    for api in "${missing_apis[@]}"; do
      echo "enabled: api ${api}"
    done
  fi
fi

echo "== service account ${SA_EMAIL}"
if [ "$DRY" = 1 ]; then
  run gcloud iam service-accounts create "$SA" --project "$PROJECT" --display-name "HUGO installer"
else
  if gcloud iam service-accounts describe "$SA_EMAIL" --project "$PROJECT" >/dev/null 2>&1; then
    echo "exists: service account ${SA_EMAIL}"
  else
    run_with_perm_check "iam.serviceAccounts.create" \
      "create service account ${SA_EMAIL}" \
      gcloud iam service-accounts create "$SA" --project "$PROJECT" --display-name "HUGO installer"
    echo "created: service account ${SA_EMAIL}"
  fi
fi

echo "== roles"
project_iam=""
if [ "$DRY" = 0 ]; then
  project_iam="$(gcloud projects get-iam-policy "$PROJECT" \
    --flatten='bindings[].members' \
    --filter='NOT bindings.condition:*' \
    --format='csv[no-heading](bindings.role,bindings.members)' 2>/dev/null || true)"
fi

while IFS= read -r raw_role || [ -n "$raw_role" ]; do
  role="${raw_role%$'\r'}"
  role="${role#"${role%%[![:space:]]*}"}"
  role="${role%"${role##*[![:space:]]}"}"
  [ -z "$role" ] && continue
  [[ "$role" == \#* ]] && continue

  if [ "$DRY" = 1 ]; then
    run gcloud projects add-iam-policy-binding "$PROJECT" \
      --member "serviceAccount:${SA_EMAIL}" --role "$role" --condition=None --quiet
  elif [ -n "$project_iam" ] && grep -Fxq -- "${role},serviceAccount:${SA_EMAIL}" <<< "$project_iam"; then
    echo "exists: role ${role} -> serviceAccount:${SA_EMAIL}"
  else
    run_with_perm_check "resourcemanager.projects.setIamPolicy" \
      "grant role ${role} to serviceAccount:${SA_EMAIL} on project ${PROJECT}" \
      gcloud projects add-iam-policy-binding "$PROJECT" \
      --member "serviceAccount:${SA_EMAIL}" --role "$role" --condition=None --quiet
    echo "granted: role ${role} -> serviceAccount:${SA_EMAIL}"
  fi
done < "$ROLES_FILE"

echo "== terraform state bucket gs://${BUCKET}"
if [ "$DRY" = 1 ]; then
  run gcloud storage buckets create "gs://${BUCKET}" --project "$PROJECT" --location "$REGION" --uniform-bucket-level-access
  run gcloud storage buckets update "gs://${BUCKET}" --versioning
else
  if gcloud storage buckets describe "gs://${BUCKET}" --project "$PROJECT" >/dev/null 2>&1; then
    echo "exists: bucket gs://${BUCKET}"
  else
    run_with_perm_check "storage.buckets.create" \
      "create state bucket gs://${BUCKET} in project ${PROJECT}" \
      gcloud storage buckets create "gs://${BUCKET}" --project "$PROJECT" --location "$REGION" --uniform-bucket-level-access
    echo "created: bucket gs://${BUCKET}"
  fi

  versioning="$(gcloud storage buckets describe "gs://${BUCKET}" --project "$PROJECT" --format='value(versioning_enabled)' 2>/dev/null || true)"
  if [[ "$(tr '[:upper:]' '[:lower:]' <<< "$versioning")" == "true" ]]; then
    echo "exists: bucket versioning on gs://${BUCKET}"
  else
    run_with_perm_check "storage.buckets.update" \
      "enable versioning on bucket gs://${BUCKET}" \
      gcloud storage buckets update "gs://${BUCKET}" --versioning
    echo "enabled: bucket versioning on gs://${BUCKET}"
  fi
fi

echo "== allow the caller to impersonate the installer"
sa_iam=""
if [ "$DRY" = 1 ]; then
  CALLER_MEMBER="user:you@example.com"
  run gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" --project "$PROJECT" \
    --member "$CALLER_MEMBER" --role roles/iam.serviceAccountTokenCreator --quiet
else
  ME="$(gcloud config get-value account 2>/dev/null || true)"
  if [ -z "$ME" ] || [ "$ME" = "(unset)" ]; then
    echo "error: no active gcloud account; run 'gcloud auth login' and retry" >&2
    exit 1
  fi
  if [[ "$ME" == *.gserviceaccount.com ]]; then
    CALLER_MEMBER="serviceAccount:${ME}"
  else
    CALLER_MEMBER="user:${ME}"
  fi

  sa_iam="$(gcloud iam service-accounts get-iam-policy "$SA_EMAIL" --project "$PROJECT" \
    --flatten='bindings[].members' \
    --format='csv[no-heading](bindings.role,bindings.members)' 2>/dev/null || true)"

  if [ -n "$sa_iam" ] && grep -Fxq -- "roles/iam.serviceAccountTokenCreator,${CALLER_MEMBER}" <<< "$sa_iam"; then
    echo "exists: impersonation binding roles/iam.serviceAccountTokenCreator -> ${CALLER_MEMBER}"
  else
    run_with_perm_check "iam.serviceAccounts.setIamPolicy" \
      "grant impersonation binding on ${SA_EMAIL}" \
      gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" --project "$PROJECT" \
      --member "$CALLER_MEMBER" --role roles/iam.serviceAccountTokenCreator --quiet
    echo "granted: impersonation binding roles/iam.serviceAccountTokenCreator -> ${CALLER_MEMBER}"
  fi
fi

if [ -n "$REPO" ]; then
  echo "== workload identity federation for github.com/${REPO}"
  want_cond="assertion.repository=='${REPO}'"
  if [ "$DRY" = 1 ]; then
    run gcloud iam workload-identity-pools create hugo-ci --project "$PROJECT" --location global --display-name "HUGO CI"
    run gcloud iam workload-identity-pools providers create-oidc github --project "$PROJECT" --location global \
      --workload-identity-pool hugo-ci \
      --issuer-uri "https://token.actions.githubusercontent.com" \
      --attribute-mapping "google.subject=assertion.sub,attribute.repository=assertion.repository" \
      --attribute-condition "$want_cond"
    PN="000000000000"
    WIF_MEMBER="principalSet://iam.googleapis.com/projects/${PN}/locations/global/workloadIdentityPools/hugo-ci/attribute.repository/${REPO}"
    run gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" --project "$PROJECT" \
      --role roles/iam.workloadIdentityUser --member "$WIF_MEMBER" --quiet
  else
    pool_state=""
    if pool_state="$(gcloud iam workload-identity-pools describe hugo-ci --project "$PROJECT" --location global --format='value(state)' 2>/dev/null)"; then
      case "$pool_state" in
        DELETED)
          run_with_perm_check "iam.workloadIdentityPools.undelete" \
            "undelete workload identity pool hugo-ci in project ${PROJECT}" \
            gcloud iam workload-identity-pools undelete hugo-ci --project "$PROJECT" --location global
          echo "undeleted: workload identity pool hugo-ci"
          ;;
        ACTIVE|"")
          echo "exists: workload identity pool hugo-ci"
          ;;
        *)
          echo "error: workload identity pool hugo-ci is in unexpected state '${pool_state}'" >&2
          exit 1
          ;;
      esac
    else
      run_with_perm_check "iam.workloadIdentityPools.create" \
        "create workload identity pool hugo-ci in project ${PROJECT}" \
        gcloud iam workload-identity-pools create hugo-ci --project "$PROJECT" --location global --display-name "HUGO CI"
      echo "created: workload identity pool hugo-ci"
    fi

    prov_info=""
    if prov_info="$(gcloud iam workload-identity-pools providers describe github \
        --project "$PROJECT" --location global --workload-identity-pool hugo-ci \
        --format='value[separator=|](state,attributeCondition)' 2>/dev/null)"; then
      IFS='|' read -r prov_state prov_cond <<< "$prov_info"
      case "$prov_state" in
        DELETED)
          run_with_perm_check "iam.workloadIdentityPoolProviders.undelete" \
            "undelete workload identity provider github in project ${PROJECT}" \
            gcloud iam workload-identity-pools providers undelete github \
            --project "$PROJECT" --location global --workload-identity-pool hugo-ci
          echo "undeleted: workload identity provider github"
          ;;
        ACTIVE|"")
          ;;
        *)
          echo "error: workload identity provider github is in unexpected state '${prov_state}'" >&2
          exit 1
          ;;
      esac
      if [ "$prov_cond" != "$want_cond" ]; then
        run_with_perm_check "iam.workloadIdentityPoolProviders.update" \
          "update workload identity provider github in project ${PROJECT}" \
          gcloud iam workload-identity-pools providers update-oidc github \
          --project "$PROJECT" --location global --workload-identity-pool hugo-ci \
          --attribute-condition "$want_cond"
        echo "updated: workload identity provider github"
      elif [ "$prov_state" != "DELETED" ]; then
        echo "exists: workload identity provider github"
      fi
    else
      run_with_perm_check "iam.workloadIdentityPoolProviders.create" \
        "create workload identity provider github in project ${PROJECT}" \
        gcloud iam workload-identity-pools providers create-oidc github --project "$PROJECT" --location global \
        --workload-identity-pool hugo-ci \
        --issuer-uri "https://token.actions.githubusercontent.com" \
        --attribute-mapping "google.subject=assertion.sub,attribute.repository=assertion.repository" \
        --attribute-condition "$want_cond"
      echo "created: workload identity provider github"
    fi

    PN="$(capture_with_perm_check "resourcemanager.projects.get" \
      "describe project ${PROJECT}" \
      gcloud projects describe "$PROJECT" --format='value(projectNumber)')"
    if [ -z "$PN" ]; then
      echo "error: could not resolve projectNumber for project ${PROJECT}" >&2
      exit 1
    fi
    WIF_MEMBER="principalSet://iam.googleapis.com/projects/${PN}/locations/global/workloadIdentityPools/hugo-ci/attribute.repository/${REPO}"

    if [ -n "$sa_iam" ] && grep -Fxq -- "roles/iam.workloadIdentityUser,${WIF_MEMBER}" <<< "$sa_iam"; then
      echo "exists: workload identity binding roles/iam.workloadIdentityUser -> ${WIF_MEMBER}"
    else
      run_with_perm_check "iam.serviceAccounts.setIamPolicy" \
        "grant workload identity binding on ${SA_EMAIL}" \
        gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" --project "$PROJECT" \
        --role roles/iam.workloadIdentityUser --member "$WIF_MEMBER" --quiet
      echo "granted: workload identity binding roles/iam.workloadIdentityUser -> ${WIF_MEMBER}"
    fi
  fi
fi

cat <<MSG

Bootstrap complete. Next (no console steps):
  make cloud-init PROJECT=${PROJECT} REGION=${REGION}
  make cloud-up ENV=dev          # terraform apply, secrets, Vertex models, deploy latest, seed, ready
MSG
