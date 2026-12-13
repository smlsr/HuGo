#!/usr/bin/env bash
# Turnkey, idempotent reservation of the HuGo edge static IPv4 address plus bootstrap operator
# config (CR-019, D-078). Used by `make cloud-ip` and `.github/workflows/edge-ip.yml`.
#
#   1. Enables compute.googleapis.com and secretmanager.googleapis.com when not yet enabled.
#   2. Reserves (or reads) the global external IPv4 address hugo-<env>-edge-ip that the Terraform
#      edge module adopts (scripts/cloud/adopt-edge.sh) and the GKE Gateway serves on.
#   3. Ensures Secret Manager secret hugo-<env>-bootstrap-operator (non-secret operator/CI bootstrap
#      JSON read via gcloud, not by hugo-cloud-api: site domain, IP, sign-in method, OIDC callback,
#      bootstrap operator e-mail — preserving any existing site_domain and bootstrap_operator_email
#      when --site-domain / SITE_DOMAIN or --operator-email / OPERATOR_EMAIL are omitted, defaulting
#      site_domain to hugoai.smldev.net only on initial creation) and checks the IAM-bound
#      hugo-google-oidc-client-secret container (created with hugo-cloud-api secretAccessor IAM by
#      Terraform modules/data in `make cloud-up`; never pre-created here so Terraform never hits 409).
#      Secret values are never printed; only names and the access/add commands are.
#   4. Prints the public IPv4 address and the exact DNS A record, and writes them to
#      $GITHUB_STEP_SUMMARY (or --summary-file) as Markdown.
#
# Auth: honors GCP_SA (inline service-account JSON or key file path, activated in an isolated
# temporary CLOUDSDK_CONFIG), IMPERSONATE_SA / GOOGLE_IMPERSONATE_SERVICE_ACCOUNT (passed as
# --impersonate-service-account unless self-impersonating or --no-impersonate), and fallback
# project / impersonate_service_account from deploy/terraform/envs/<env>/backend.hcl.
#
# Usage:
#   scripts/cloud/provision-edge-ip.sh [--project <id>] [--env dev] [--site-domain hugoai.smldev.net]
#     [--operator-email <email>] [--expected-ip <ipv4>] [--dns-ttl 300] [--impersonate-sa <sa>]
#     [--no-impersonate] [--tf-envs-dir <dir>] [--skip-secrets] [--gcloud-bin gcloud]
#     [--summary-file <path>] [--dry-run]
#
# Exit codes: 0 success, 1 gcloud/auth/drift failure, 2 invalid arguments.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
REDACT_PY="${REPO_ROOT}/scripts/deploy/redact.py"
IMPERSONATION_SH="${REPO_ROOT}/scripts/deploy/impersonation.sh"

PROJECT_ID="${PROJECT:-${GCP_PROJECT_ID:-}}"
ENV_NAME="${ENV:-dev}"
DEFAULT_SITE_DOMAIN="hugoai.smldev.net"
SITE_DOMAIN="${SITE_DOMAIN:-}"
SITE_DOMAIN_EXPLICIT=0
[ -z "$SITE_DOMAIN" ] || SITE_DOMAIN_EXPLICIT=1
OPERATOR_EMAIL="${OPERATOR_EMAIL:-}"
EXPECTED_IP="${EXPECTED_EDGE_IP:-}"
DNS_TTL="${DNS_TTL:-300}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
SUMMARY_FILE="${GITHUB_STEP_SUMMARY:-}"
TF_ENVS_DIR="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}"
RAW_IMP_SA="${IMPERSONATE_SA:-}"
AMBIENT_IMP_SA="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}}"
NO_IMPERSONATE="${NO_IMPERSONATE:-${DEPLOY_NO_IMPERSONATE:-0}}"
SKIP_SECRETS=0
DRY_RUN=0
HOST_RE='^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$'
PROJ_RE='^[a-z][a-z0-9-]{4,28}[a-z0-9]$'
IPV4_RE='^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])$'

usage() { sed -n '2,28p' "$0" | sed 's/^# \{0,1\}//'; }

need_value() {
  [ $# -ge 2 ] && [ -n "$2" ] && [ "${2#--}" = "$2" ] || { echo "error: $1 requires a value" >&2; exit 2; }
}

while [ $# -gt 0 ]; do
  case "$1" in
    --project) need_value "$@"; PROJECT_ID="$2"; shift 2 ;;
    --env) need_value "$@"; ENV_NAME="$2"; shift 2 ;;
    --site-domain) need_value "$@"; SITE_DOMAIN="$2"; SITE_DOMAIN_EXPLICIT=1; shift 2 ;;
    --operator-email) need_value "$@"; OPERATOR_EMAIL="$2"; shift 2 ;;
    --expected-ip) need_value "$@"; EXPECTED_IP="$2"; shift 2 ;;
    --dns-ttl) need_value "$@"; DNS_TTL="$2"; shift 2 ;;
    --impersonate-sa) need_value "$@"; RAW_IMP_SA="$2"; shift 2 ;;
    --no-impersonate) NO_IMPERSONATE=1; shift ;;
    --tf-envs-dir) need_value "$@"; TF_ENVS_DIR="$2"; shift 2 ;;
    --gcloud-bin) need_value "$@"; GCLOUD_BIN="$2"; shift 2 ;;
    --summary-file) need_value "$@"; SUMMARY_FILE="$2"; shift 2 ;;
    --skip-secrets) SKIP_SECRETS=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "error: unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [[ ! "$ENV_NAME" =~ ^(ci|dev|qa|uat|staging|prod)$ ]]; then
  echo "error: --env must be one of ci, dev, qa, uat, staging, prod (got '${ENV_NAME}')" >&2
  exit 2
fi
if [ -n "$SITE_DOMAIN" ] && [[ ! "$SITE_DOMAIN" =~ $HOST_RE ]]; then
  echo "error: --site-domain must be a lowercase DNS hostname such as hugoai.smldev.net (got '${SITE_DOMAIN}')" >&2
  exit 2
fi
if [ -n "$OPERATOR_EMAIL" ] && [[ ! "$OPERATOR_EMAIL" =~ ^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$ ]]; then
  echo "error: --operator-email is not a valid e-mail address" >&2
  exit 2
fi
if [ -n "$EXPECTED_IP" ] && [[ ! "$EXPECTED_IP" =~ $IPV4_RE ]]; then
  echo "error: --expected-ip must be a valid IPv4 address (got '${EXPECTED_IP}')" >&2
  exit 2
fi
if [[ ! "$DNS_TTL" =~ ^[0-9]+$ ]] || [ "$DNS_TTL" -lt 60 ]; then
  echo "error: --dns-ttl must be an integer of at least 60" >&2
  exit 2
fi
if [ "$NO_IMPERSONATE" != "0" ] && [ "$NO_IMPERSONATE" != "1" ]; then
  echo "error: NO_IMPERSONATE must be 0 or 1 (got '${NO_IMPERSONATE}')" >&2
  exit 2
fi
OPERATOR_EMAIL="$(printf '%s' "$OPERATOR_EMAIL" | tr '[:upper:]' '[:lower:]')"

# Normalize caller impersonation setting.
IMP_SA="$RAW_IMP_SA"
case "$(printf '%s' "$IMP_SA" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')" in
  none|false|0|off|no)
    NO_IMPERSONATE=1
    IMP_SA=""
    ;;
esac
if [ -z "$IMP_SA" ] && [ "$NO_IMPERSONATE" != "1" ]; then
  IMP_SA="$AMBIENT_IMP_SA"
  case "$(printf '%s' "$IMP_SA" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')" in
    none|false|0|off|no)
      NO_IMPERSONATE=1
      IMP_SA=""
      ;;
  esac
fi

# Fallback project and impersonate_service_account from deploy/terraform/envs/<env>/backend.hcl.
BACKEND_FILE="${TF_ENVS_DIR}/${ENV_NAME}/backend.hcl"
BACKEND_PROJECT=""
BACKEND_SA=""
if [ -r "$BACKEND_FILE" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*($|#|//) ]]; then
      bkt="${BASH_REMATCH[1]}"
      if [ -z "$BACKEND_PROJECT" ] && [[ "$bkt" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
        BACKEND_PROJECT="${BASH_REMATCH[1]}"
      fi
    elif [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*($|#|//) ]]; then
      [ -n "$BACKEND_SA" ] || BACKEND_SA="${BASH_REMATCH[1]}"
    fi
  done <"$BACKEND_FILE"
  if [ -z "$BACKEND_PROJECT" ] && [[ "$BACKEND_SA" =~ ^[^@]+@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
    BACKEND_PROJECT="${BASH_REMATCH[1]}"
  fi
fi

# Reject an explicitly passed invalid --project before touching credentials or gcloud.
if [ -n "$PROJECT_ID" ] && [[ ! "$PROJECT_ID" =~ $PROJ_RE ]]; then
  echo "error: --project (or PROJECT) must be a valid GCP project ID, got '${PROJECT_ID}'" >&2
  exit 2
fi

TMP_DIR="$(mktemp -d)"
chmod 700 "$TMP_DIR"
cleanup_tmp() {
  if [ -n "${TMP_DIR:-}" ]; then
    rm -rf -- "$TMP_DIR" 2>/dev/null || true
  fi
}
trap cleanup_tmp EXIT
trap 'cleanup_tmp; trap - HUP; kill -HUP $$' HUP
trap 'cleanup_tmp; trap - INT; kill -INT $$' INT
trap 'cleanup_tmp; trap - TERM; kill -TERM $$' TERM

scrub() {
  if [ -r "$REDACT_PY" ] && command -v python3 >/dev/null 2>&1; then
    python3 "$REDACT_PY"
  else
    printf '<redacted-stderr>\n'
  fi
}

# Validate and stage GCP_SA (inline JSON or file path) into a 0600 file inside TMP_DIR.
GCP_SA_KEY_FILE=""
GCP_SA_PROJECT=""
if [ -n "${GCP_SA:-}" ]; then
  GCP_SA_KEY_FILE="${TMP_DIR}/sa.json"
  if ! GCP_SA_PROJECT="$(python3 - "$GCP_SA_KEY_FILE" <<'PY'
import json, os, re, sys

key_out = sys.argv[1]
raw = os.environ.get("GCP_SA", "").strip()
try:
    if raw.startswith("{"):
        doc = json.loads(raw)
    else:
        if not os.path.isfile(raw):
            sys.stderr.write("error: GCP_SA path does not exist or is unreadable\n")
            sys.exit(1)
        with open(raw, encoding="utf-8") as fh:
            doc = json.load(fh)
except (OSError, ValueError):
    sys.stderr.write("error: GCP_SA is not valid service-account JSON\n")
    sys.exit(1)

if not isinstance(doc, dict) or doc.get("type") != "service_account":
    sys.stderr.write("error: GCP_SA JSON must have type=service_account\n")
    sys.exit(1)
client_email = str(doc.get("client_email") or "").strip()
private_key = str(doc.get("private_key") or "").strip()
if not client_email or not private_key:
    sys.stderr.write("error: GCP_SA JSON missing client_email or private_key\n")
    sys.exit(1)

fd = os.open(key_out, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as fh:
    json.dump(doc, fh)

proj = str(doc.get("project_id") or "").strip()
if re.fullmatch(r"[a-z][a-z0-9-]{4,28}[a-z0-9]", proj):
    print(proj)
PY
  )"; then
    exit 1
  fi
fi

# Project precedence: explicit --project/PROJECT -> GCP_SA project_id -> backend.hcl.
[ -n "$PROJECT_ID" ] || PROJECT_ID="$GCP_SA_PROJECT"
[ -n "$PROJECT_ID" ] || PROJECT_ID="$BACKEND_PROJECT"
if [[ ! "$PROJECT_ID" =~ $PROJ_RE ]]; then
  echo "error: --project (or PROJECT, GCP_SA, or ${BACKEND_FILE}) must provide a valid GCP project ID, got '${PROJECT_ID}'" >&2
  exit 2
fi

# Choose impersonation SA (explicit caller setting, else backend.hcl SA for this project when GCP_SA is not active).
TARGET_IMP_SA=""
if [ "$NO_IMPERSONATE" != "1" ]; then
  if [ -n "$IMP_SA" ]; then
    TARGET_IMP_SA="$IMP_SA"
  elif [ -z "$GCP_SA_KEY_FILE" ] && [ -n "$BACKEND_SA" ] && [[ "$BACKEND_SA" =~ @${PROJECT_ID}\.iam\.gserviceaccount\.com$ ]]; then
    TARGET_IMP_SA="$BACKEND_SA"
  fi
fi
if [ -n "$TARGET_IMP_SA" ] && [[ ! "$TARGET_IMP_SA" =~ ^[A-Za-z0-9._-]+@[a-z0-9.-]+\.iam\.gserviceaccount\.com$ ]]; then
  echo "error: invalid impersonation service account '${TARGET_IMP_SA}'" >&2
  exit 2
fi

IP_NAME="hugo-${ENV_NAME}-edge-ip"
BOOTSTRAP_SECRET="hugo-${ENV_NAME}-bootstrap-operator"
OIDC_SECRET="hugo-google-oidc-client-secret"
LABELS="app=hugo,env=${ENV_NAME},managed-by=provision-edge-ip"

if [ "$DRY_RUN" -eq 0 ] && ! command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
  echo "error: ${GCLOUD_BIN} not found on PATH; install the Google Cloud SDK and retry" >&2
  exit 1
fi

# Activate GCP_SA inside an isolated temporary CLOUDSDK_CONFIG so host credentials are untouched.
if [ "$DRY_RUN" -eq 0 ] && [ -n "$GCP_SA_KEY_FILE" ]; then
  export CLOUDSDK_CONFIG="${TMP_DIR}/gcloud-cfg"
  mkdir -p "$CLOUDSDK_CONFIG"
  chmod 700 "$CLOUDSDK_CONFIG"
  unset CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE
  export GOOGLE_APPLICATION_CREDENTIALS="$GCP_SA_KEY_FILE"
  if ! CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="" "$GCLOUD_BIN" auth activate-service-account --key-file "$GCP_SA_KEY_FILE" --quiet >/dev/null 2>"$TMP_DIR/err"; then
    echo "error: gcloud auth activate-service-account failed:" >&2
    scrub <"$TMP_DIR/err" >&2
    exit 1
  fi
fi

# Avoid self-impersonation FAILED_PRECONDITION when the active credential already is TARGET_IMP_SA.
GCLOUD_IMP_ARGS=()
if [ "$NO_IMPERSONATE" = "1" ]; then
  unset CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT GOOGLE_IMPERSONATE_SERVICE_ACCOUNT
elif [ -n "$TARGET_IMP_SA" ]; then
  skip_imp="0"
  if [ "$DRY_RUN" -eq 0 ] && [ -r "$IMPERSONATION_SH" ]; then
    skip_imp="$(IMPERSONATE_SA="$TARGET_IMP_SA" bash "$IMPERSONATION_SH" --target-sa "$TARGET_IMP_SA" --gcloud-bin "$GCLOUD_BIN" 2>/dev/null || printf '0')"
  fi
  if [ "$skip_imp" = "1" ]; then
    unset CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT GOOGLE_IMPERSONATE_SERVICE_ACCOUNT
  else
    GCLOUD_IMP_ARGS=("--impersonate-service-account=${TARGET_IMP_SA}")
  fi
fi

# Runs a mutating gcloud command (printed only under --dry-run); stderr is scrubbed on failure.
mutate() {
  local cmd=("$@" ${GCLOUD_IMP_ARGS[@]+"${GCLOUD_IMP_ARGS[@]}"})
  if [ "$DRY_RUN" -eq 1 ]; then
    printf 'dry-run: gcloud %s\n' "${cmd[*]}"
    return 0
  fi
  if ! "$GCLOUD_BIN" "${cmd[@]}" >"$TMP_DIR/out" 2>"$TMP_DIR/err"; then
    printf 'error: gcloud %s %s failed:\n' "$1" "$2" >&2
    scrub <"$TMP_DIR/err" >&2
    exit 1
  fi
}

# Read-only gcloud query; prints stdout, returns gcloud's status, never prints stderr.
query() {
  [ "$DRY_RUN" -eq 0 ] || return 1
  "$GCLOUD_BIN" "$@" ${GCLOUD_IMP_ARGS[@]+"${GCLOUD_IMP_ARGS[@]}"} 2>/dev/null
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

# 2. Static global IPv4 address (description matches module.edge.google_compute_global_address.edge).
ip_describe=(compute addresses describe "$IP_NAME" --global "--project=${PROJECT_ID}" '--format=value(address)')
EDGE_IP=""
if [ "$DRY_RUN" -eq 0 ]; then
  : >"$TMP_DIR/ip.out"
  : >"$TMP_DIR/ip.err"
  if "$GCLOUD_BIN" "${ip_describe[@]}" ${GCLOUD_IMP_ARGS[@]+"${GCLOUD_IMP_ARGS[@]}"} >"$TMP_DIR/ip.out" 2>"$TMP_DIR/ip.err"; then
    EDGE_IP="$(tr -d '[:space:]' <"$TMP_DIR/ip.out")"
  elif grep -qiE 'not[ _-]?found|was not found|404' "$TMP_DIR/ip.err" || [ ! -s "$TMP_DIR/ip.err" ]; then
    EDGE_IP=""
  else
    echo "error: gcloud compute addresses describe ${IP_NAME} failed:" >&2
    scrub <"$TMP_DIR/ip.err" >&2
    exit 1
  fi
fi
if [ -n "$EDGE_IP" ]; then
  if [ -n "$EXPECTED_IP" ] && [ "$EDGE_IP" != "$EXPECTED_IP" ]; then
    echo "error: ${IP_NAME} resolved to ${EDGE_IP}, which does not match pinned --expected-ip (${EXPECTED_IP}); refusing to drift DNS" >&2
    exit 1
  fi
  log "exists: ${IP_NAME} = ${EDGE_IP}"
else
  if [ -n "$EXPECTED_IP" ] && [ "$DRY_RUN" -eq 0 ]; then
    echo "error: ${IP_NAME} does not exist in ${PROJECT_ID}, but --expected-ip (${EXPECTED_IP}) is pinned; refusing to allocate a replacement IP" >&2
    exit 1
  fi
  log "reserving global external IPv4 address ${IP_NAME}"
  mutate compute addresses create "$IP_NAME" --global --ip-version=IPV4 \
    "--description=Global external IPv4 address for the HUGO ${ENV_NAME} GKE Gateway." \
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
  current="$(query secrets versions access latest "--secret=${BOOTSTRAP_SECRET}" "--project=${PROJECT_ID}" || true)"
  if [ "$SITE_DOMAIN_EXPLICIT" -eq 0 ] && [ -n "$current" ]; then
    preserved_domain="$(printf '%s' "$current" | python3 -c 'import json, re, sys
try:
    doc = json.load(sys.stdin)
except ValueError:
    sys.exit(0)
if isinstance(doc, dict):
    dom = doc.get("site_domain")
    if isinstance(dom, str):
        dom = dom.strip().lower()
        if re.fullmatch(r"[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+", dom):
            print(dom)
' 2>/dev/null || true)"
    if [ -n "$preserved_domain" ]; then
      SITE_DOMAIN="$preserved_domain"
    fi
  fi
  [ -n "$SITE_DOMAIN" ] || SITE_DOMAIN="$DEFAULT_SITE_DOMAIN"
  BASE_URL="https://${SITE_DOMAIN}"
  CALLBACK_URL="${BASE_URL}/api/v1/auth/sso/callback"
  if [ -z "$OPERATOR_EMAIL" ] && [ -n "$current" ]; then
    preserved_email="$(printf '%s' "$current" | python3 -c 'import json, sys
try:
    doc = json.load(sys.stdin)
except ValueError:
    sys.exit(0)
if isinstance(doc, dict):
    email = doc.get("bootstrap_operator_email")
    if isinstance(email, str) and email.strip():
        print(email.strip().lower())
' 2>/dev/null || true)"
    if [ -n "$preserved_email" ]; then
      OPERATOR_EMAIL="$preserved_email"
    fi
  fi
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
  if [ "$current" = "$(cat "$TMP_DIR/bootstrap.json")" ]; then
    log "exists: ${BOOTSTRAP_SECRET} latest version is current"
  else
    log "adding a new version to ${BOOTSTRAP_SECRET}"
    mutate secrets versions add "$BOOTSTRAP_SECRET" "--data-file=${TMP_DIR}/bootstrap.json" "--project=${PROJECT_ID}"
  fi
  if query secrets describe "$OIDC_SECRET" "--project=${PROJECT_ID}" '--format=value(name)' >/dev/null; then
    if query secrets versions list "$OIDC_SECRET" "--project=${PROJECT_ID}" '--filter=state=ENABLED' '--format=value(name)' --limit=1 | grep -q .; then
      OIDC_STATE="set"
    else
      OIDC_STATE="missing (add it with the command below)"
    fi
  else
    OIDC_STATE="created with hugo-cloud-api IAM access by make cloud-up (then add a version with the command below)"
  fi
else
  [ -n "$SITE_DOMAIN" ] || SITE_DOMAIN="$DEFAULT_SITE_DOMAIN"
  BASE_URL="https://${SITE_DOMAIN}"
  CALLBACK_URL="${BASE_URL}/api/v1/auth/sso/callback"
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
