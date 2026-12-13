#!/usr/bin/env bash
# Turnkey, idempotent reservation of the HuGo edge static IPv4 address plus bootstrap operator
# config (CR-019, D-078). Used by `make cloud-ip` and `.github/workflows/edge-ip.yml`.
#
#   1. Enables compute.googleapis.com and secretmanager.googleapis.com when not yet enabled.
#   2. Reserves (or reads) the global external IPv4 address hugo-<env>-edge-ip that the Terraform
#      edge module adopts (scripts/cloud/adopt-edge.sh) and the GKE Gateway serves on.
#   3. Ensures Secret Manager secrets hugo-<env>-bootstrap-operator (non-secret bootstrap JSON:
#      site domain, IP, sign-in method, OIDC callback, bootstrap operator e-mail) and an empty
#      hugo-<env>-google-oidc-client-secret container for the Google OAuth client secret.
#      Secret values are never printed; only names and the access/add commands are.
#   4. Prints the public IPv4 address and the exact DNS A record, and writes them to
#      $GITHUB_STEP_SUMMARY (or --summary-file) as Markdown.
#
# Usage:
#   scripts/cloud/provision-edge-ip.sh --project <id> [--env dev] [--site-domain hugoai.smldev.net]
#     [--operator-email <email>] [--dns-ttl 300] [--skip-secrets] [--gcloud-bin gcloud]
#     [--summary-file <path>] [--dry-run]
#
# Exit codes: 0 success, 1 gcloud failure, 2 invalid arguments.
set -euo pipefail

PROJECT_ID="${PROJECT:-${GCP_PROJECT_ID:-}}"
ENV_NAME="${ENV:-dev}"
SITE_DOMAIN="${SITE_DOMAIN:-hugoai.smldev.net}"
OPERATOR_EMAIL="${OPERATOR_EMAIL:-}"
DNS_TTL="${DNS_TTL:-300}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
SUMMARY_FILE="${GITHUB_STEP_SUMMARY:-}"
SKIP_SECRETS=0
DRY_RUN=0
HOST_RE='^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$'

usage() { sed -n '2,21p' "$0" | sed 's/^# \{0,1\}//'; }

need_value() {
  [ $# -ge 2 ] && [ -n "$2" ] && [ "${2#--}" = "$2" ] || { echo "error: $1 requires a value" >&2; exit 2; }
}

while [ $# -gt 0 ]; do
  case "$1" in
    --project) need_value "$@"; PROJECT_ID="$2"; shift 2 ;;
    --env) need_value "$@"; ENV_NAME="$2"; shift 2 ;;
    --site-domain) need_value "$@"; SITE_DOMAIN="$2"; shift 2 ;;
    --operator-email) need_value "$@"; OPERATOR_EMAIL="$2"; shift 2 ;;
    --dns-ttl) need_value "$@"; DNS_TTL="$2"; shift 2 ;;
    --gcloud-bin) need_value "$@"; GCLOUD_BIN="$2"; shift 2 ;;
    --summary-file) need_value "$@"; SUMMARY_FILE="$2"; shift 2 ;;
    --skip-secrets) SKIP_SECRETS=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "error: unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ ! "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: --project (or PROJECT) must be a valid GCP project ID, got '${PROJECT_ID}'" >&2
  exit 2
fi
if [[ ! "$ENV_NAME" =~ ^(ci|dev|qa|uat|staging|prod)$ ]]; then
  echo "error: --env must be one of ci, dev, qa, uat, staging, prod (got '${ENV_NAME}')" >&2
  exit 2
fi
if [[ ! "$SITE_DOMAIN" =~ $HOST_RE ]]; then
  echo "error: --site-domain must be a lowercase DNS hostname such as hugoai.smldev.net (got '${SITE_DOMAIN}')" >&2
  exit 2
fi
if [ -n "$OPERATOR_EMAIL" ] && [[ ! "$OPERATOR_EMAIL" =~ ^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$ ]]; then
  echo "error: --operator-email is not a valid e-mail address" >&2
  exit 2
fi
if [[ ! "$DNS_TTL" =~ ^[0-9]+$ ]] || [ "$DNS_TTL" -lt 60 ]; then
  echo "error: --dns-ttl must be an integer of at least 60" >&2
  exit 2
fi
OPERATOR_EMAIL="$(printf '%s' "$OPERATOR_EMAIL" | tr '[:upper:]' '[:lower:]')"

IP_NAME="hugo-${ENV_NAME}-edge-ip"
BOOTSTRAP_SECRET="hugo-${ENV_NAME}-bootstrap-operator"
OIDC_SECRET="hugo-${ENV_NAME}-google-oidc-client-secret"
BASE_URL="https://${SITE_DOMAIN}"
CALLBACK_URL="${BASE_URL}/api/v1/auth/sso/callback"
LABELS="app=hugo,env=${ENV_NAME},managed-by=provision-edge-ip"

if [ "$DRY_RUN" -eq 0 ] && ! command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
  echo "error: ${GCLOUD_BIN} not found on PATH; install the Google Cloud SDK and retry" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
chmod 700 "$TMP_DIR"
trap 'rm -rf "$TMP_DIR"' EXIT

scrub() { sed -E 's/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/[REDACTED_EMAIL]/g; s/(ya29\.|Bearer )[A-Za-z0-9._-]+/\1[REDACTED]/g'; }

# Runs a mutating gcloud command (printed only under --dry-run); stderr is scrubbed on failure.
mutate() {
  if [ "$DRY_RUN" -eq 1 ]; then
    printf 'dry-run: gcloud %s\n' "$*"
    return 0
  fi
  if ! "$GCLOUD_BIN" "$@" >"$TMP_DIR/out" 2>"$TMP_DIR/err"; then
    printf 'error: gcloud %s %s failed:\n' "$1" "$2" >&2
    scrub <"$TMP_DIR/err" >&2
    exit 1
  fi
}

# Read-only gcloud query; prints stdout, returns gcloud's status, never prints stderr.
query() {
  [ "$DRY_RUN" -eq 0 ] || return 1
  "$GCLOUD_BIN" "$@" 2>/dev/null
}

log() { printf '[edge-ip] %s\n' "$*"; }

# 1. APIs.
enabled="$(query services list --enabled "--project=${PROJECT_ID}" '--format=value(config.name)' || true)"
missing=()
for api in compute.googleapis.com secretmanager.googleapis.com; do
  [ "$SKIP_SECRETS" -eq 1 ] && [ "$api" = "secretmanager.googleapis.com" ] && continue
  if ! grep -Fxq "$api" <<<"$enabled"; then
    missing+=("$api")
  fi
done
if [ "${#missing[@]}" -gt 0 ]; then
  log "enabling ${missing[*]} on ${PROJECT_ID}"
  mutate services enable "${missing[@]}" "--project=${PROJECT_ID}"
else
  log "exists: compute.googleapis.com and secretmanager.googleapis.com already enabled"
fi

# 2. Static global IPv4 address.
ip_describe=(compute addresses describe "$IP_NAME" --global "--project=${PROJECT_ID}" '--format=value(address)')
EDGE_IP="$(query "${ip_describe[@]}" || true)"
if [ -n "$EDGE_IP" ]; then
  log "exists: ${IP_NAME} = ${EDGE_IP}"
else
  log "reserving global external IPv4 address ${IP_NAME}"
  mutate compute addresses create "$IP_NAME" --global --ip-version=IPV4 \
    "--description=Global external IPv4 address for the HUGO ${ENV_NAME} GKE Gateway (${SITE_DOMAIN})." \
    "--project=${PROJECT_ID}"
  EDGE_IP="$(query "${ip_describe[@]}" || true)"
  if [ "$DRY_RUN" -eq 1 ]; then
    EDGE_IP="<reserved-ip>"
  elif [[ ! "$EDGE_IP" =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]]; then
    echo "error: ${IP_NAME} was created but its address could not be read" >&2
    exit 1
  fi
fi

# 3. Bootstrap operator config in Secret Manager (values never printed).
ensure_secret() {
  local name="$1"
  if query secrets describe "$name" "--project=${PROJECT_ID}" '--format=value(name)' >/dev/null; then
    log "exists: secret ${name}"
  else
    log "creating secret ${name}"
    mutate secrets create "$name" --replication-policy=automatic "--labels=${LABELS}" "--project=${PROJECT_ID}"
  fi
}

if [ "$SKIP_SECRETS" -eq 0 ]; then
  ensure_secret "$BOOTSTRAP_SECRET"
  python3 - "$TMP_DIR/bootstrap.json" "$ENV_NAME" "$SITE_DOMAIN" "$BASE_URL" "$CALLBACK_URL" "$IP_NAME" "$EDGE_IP" "$OPERATOR_EMAIL" "$OIDC_SECRET" <<'PY'
import json, os, sys
path, env, domain, base, callback, ip_name, ip, email, oidc_secret = sys.argv[1:10]
doc = {
    "env": env,
    "site_domain": domain,
    "public_base_url": base,
    "edge_ip_name": ip_name,
    "edge_ip": ip,
    "sign_in": "ssokit-oidc",
    "oidc_redirect_uri": callback,
    "oidc_javascript_origin": base,
    "google_oidc_client_secret": oidc_secret,
    "bootstrap_operator_email": email,
}
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, sort_keys=True)
PY
  current="$(query secrets versions access latest "--secret=${BOOTSTRAP_SECRET}" "--project=${PROJECT_ID}" || true)"
  if [ "$current" = "$(cat "$TMP_DIR/bootstrap.json")" ]; then
    log "exists: ${BOOTSTRAP_SECRET} latest version is current"
  else
    log "adding a new version to ${BOOTSTRAP_SECRET}"
    mutate secrets versions add "$BOOTSTRAP_SECRET" "--data-file=${TMP_DIR}/bootstrap.json" "--project=${PROJECT_ID}"
  fi
  ensure_secret "$OIDC_SECRET"
  if query secrets versions list "$OIDC_SECRET" "--project=${PROJECT_ID}" '--filter=state=ENABLED' '--format=value(name)' --limit=1 | grep -q .; then
    OIDC_STATE="set"
  else
    OIDC_STATE="missing (add it with the command below)"
  fi
else
  OIDC_STATE="skipped (--skip-secrets)"
fi

# 4. Report.
operator_line="${OPERATOR_EMAIL:-not set (pass --operator-email / OPERATOR_EMAIL)}"
printf '\n'
printf 'EDGE_IP_NAME=%s\n' "$IP_NAME"
printf 'EDGE_IP=%s\n' "$EDGE_IP"
printf 'SITE_DOMAIN=%s\n' "$SITE_DOMAIN"
printf 'PUBLIC_BASE_URL=%s\n' "$BASE_URL"
printf 'DNS_RECORD=A %s %s %s\n' "$SITE_DOMAIN" "$EDGE_IP" "$DNS_TTL"
printf '\nPublish this record at your DNS provider:  %s.  %s  IN  A  %s\n' "$SITE_DOMAIN" "$DNS_TTL" "$EDGE_IP"
printf 'Then run: make cloud-up ENV=%s PROJECT=%s SITE_DOMAIN=%s\n' "$ENV_NAME" "$PROJECT_ID" "$SITE_DOMAIN"

if [ -n "$SUMMARY_FILE" ]; then
  {
    printf '## HuGo edge IP (%s)\n\n' "$ENV_NAME"
    printf 'Point the public site hostname at this static IPv4 address. It is the only DNS record needed.\n\n'
    printf '| Type | Name | Value | TTL |\n| --- | --- | --- | --- |\n'
    printf '| `A` | `%s` | `%s` | `%s` |\n\n' "$SITE_DOMAIN" "$EDGE_IP" "$DNS_TTL"
    printf -- '- Project: `%s`\n- Address resource: `%s` (global, external, IPv4)\n- Public URL: %s\n\n' "$PROJECT_ID" "$IP_NAME" "$BASE_URL"
    printf '### Sign-in and operator credentials\n\n'
    printf 'HuGo has no passwords: operators sign in with Google through `ssokit` OIDC (D-078).\n\n'
    printf -- '- Bootstrap operator e-mail: `%s`\n' "$operator_line"
    printf -- '- Google OAuth client: authorized JavaScript origin `%s`, authorized redirect URI `%s`\n' "$BASE_URL" "$CALLBACK_URL"
    printf -- '- Google OAuth client secret (`%s`): %s\n' "$OIDC_SECRET" "$OIDC_STATE"
    printf -- '- Add or rotate it: `gcloud secrets versions add %s --data-file=- --project=%s`\n' "$OIDC_SECRET" "$PROJECT_ID"
    printf -- '- Read the bootstrap config: `gcloud secrets versions access latest --secret=%s --project=%s`\n\n' "$BOOTSTRAP_SECRET" "$PROJECT_ID"
    printf 'Next: `make cloud-up ENV=%s PROJECT=%s SITE_DOMAIN=%s`\n' "$ENV_NAME" "$PROJECT_ID" "$SITE_DOMAIN"
  } >>"$SUMMARY_FILE"
fi
