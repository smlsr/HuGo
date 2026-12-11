#!/usr/bin/env bash
# HUGO cloud bootstrap: the ONE command a person runs. Everything after this is Terraform under hugo-installer.
# Usage: install/gcp/bootstrap.sh --project <id> --region <region> [--repo owner/name] [--dry-run]
set -euo pipefail
PROJECT="" REGION="us-central1" REPO="" DRY=0
while [ $# -gt 0 ]; do case "$1" in
  --project) PROJECT="$2"; shift 2;; --region) REGION="$2"; shift 2;; --repo) REPO="$2"; shift 2;;
  --dry-run) DRY=1; shift;; *) echo "unknown arg $1" >&2; exit 2;; esac; done
[ -n "$PROJECT" ] || { echo "usage: bootstrap.sh --project <id> [--region r] [--repo owner/name] [--dry-run]" >&2; exit 2; }
HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SA="hugo-installer"; SA_EMAIL="${SA}@${PROJECT}.iam.gserviceaccount.com"; BUCKET="${PROJECT}-hugo-tfstate"
run() { if [ "$DRY" = 1 ]; then printf '+ %s\n' "$*" >&2; else "$@"; fi; }
exists() { [ "$DRY" = 1 ] && return 1; "$@" >/dev/null 2>&1; }

echo "== enabling bootstrap APIs"
run gcloud services enable --project "$PROJECT" serviceusage.googleapis.com cloudresourcemanager.googleapis.com iam.googleapis.com \
  iamcredentials.googleapis.com sts.googleapis.com storage.googleapis.com
echo "== service account $SA_EMAIL"
exists gcloud iam service-accounts describe "$SA_EMAIL" --project "$PROJECT" || \
  run gcloud iam service-accounts create "$SA" --project "$PROJECT" --display-name "HUGO installer"
echo "== roles"
while read -r role; do [ -z "$role" ] && continue
  run gcloud projects add-iam-policy-binding "$PROJECT" --member "serviceAccount:${SA_EMAIL}" --role "$role" --condition=None --quiet >/dev/null
done < "$HERE/roles.txt"
echo "== terraform state bucket gs://$BUCKET"
exists gcloud storage buckets describe "gs://$BUCKET" --project "$PROJECT" || \
  run gcloud storage buckets create "gs://$BUCKET" --project "$PROJECT" --location "$REGION" --uniform-bucket-level-access
run gcloud storage buckets update "gs://$BUCKET" --versioning
echo "== allow the caller to impersonate the installer"
ME="$( [ "$DRY" = 1 ] && echo you@example.com || gcloud config get-value account 2>/dev/null )"
run gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" --project "$PROJECT" \
  --member "user:${ME}" --role roles/iam.serviceAccountTokenCreator --quiet >/dev/null
if [ -n "$REPO" ]; then
  echo "== workload identity federation for github.com/$REPO"
  exists gcloud iam workload-identity-pools describe hugo-ci --project "$PROJECT" --location global || \
    run gcloud iam workload-identity-pools create hugo-ci --project "$PROJECT" --location global --display-name "HUGO CI"
  exists gcloud iam workload-identity-pools providers describe github --project "$PROJECT" --location global --workload-identity-pool hugo-ci || \
    run gcloud iam workload-identity-pools providers create-oidc github --project "$PROJECT" --location global --workload-identity-pool hugo-ci \
      --issuer-uri "https://token.actions.githubusercontent.com" \
      --attribute-mapping "google.subject=assertion.sub,attribute.repository=assertion.repository" \
      --attribute-condition "assertion.repository=='${REPO}'"
  PN="$( [ "$DRY" = 1 ] && echo 000000000000 || gcloud projects describe "$PROJECT" --format='value(projectNumber)' )"
  run gcloud iam service-accounts add-iam-policy-binding "$SA_EMAIL" --project "$PROJECT" --role roles/iam.workloadIdentityUser \
    --member "principalSet://iam.googleapis.com/projects/${PN}/locations/global/workloadIdentityPools/hugo-ci/attribute.repository/${REPO}" --quiet >/dev/null
fi
cat <<MSG

Bootstrap complete. Next (no console steps):
  make cloud-init PROJECT=$PROJECT REGION=$REGION
  make cloud-up ENV=dev          # terraform apply, secrets, Vertex models, deploy latest, seed, ready
MSG
