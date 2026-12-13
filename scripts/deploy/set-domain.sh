#!/usr/bin/env bash
# One-command public site domain change for a cloud env (CR-019, D-078). Used by
# `make set-domain ENV=<env> SITE_DOMAIN=<host>`.
#
#   1. Reserves or reads the static IPv4 hugo-<env>-edge-ip and refreshes the bootstrap operator
#      config (scripts/cloud/provision-edge-ip.sh). The address does not change with the domain.
#   2. Runs `make cloud-up ENV=<env> SITE_DOMAIN=<host> REL=<rel> SKIP_SEED=1 SKIP_READY=1 SKIP_PUBLIC_SMOKE=1`:
#      Terraform re-issues the Google-managed certificate and certificate map entries for the new
#      host, then the Helm release re-renders Gateway hosts, HUGO_BASE_URL, HUGO_API_BASE_URL,
#      HUGO_PUBLIC_PORTAL_URL, HUGO_PUBLIC_CORS_ORIGINS and the OIDC callback
#      https://<host>/api/v1/auth/sso/callback in one `helm upgrade` and verifies in-cluster
#      tier-parity via kubectl proxy without rolling back while external DNS/TLS provisions.
#   3. Prints the one DNS A record to publish at the external DNS provider.
#   4. With --wait-dns <sec> (or DNS_WAIT_SEC), waits until <host> resolves to the edge IP and
#      then runs `make ready ENV=<env>`; otherwise prints that command.
#
# Usage:
#   scripts/deploy/set-domain.sh --env <env> --site-domain <host> [--project <id>] [--region <r>]
#     [--rel <REL>] [--wait-dns <sec>] [--make-bin make] [--dry-run]
# Exit codes: 0 success, 1 a step failed or DNS did not propagate in time, 2 invalid arguments.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

ENV_NAME="${ENV:-}"
SITE_DOMAIN="${SITE_DOMAIN:-}"
PROJECT_ID="${PROJECT:-}"
REGION_NAME="${REGION:-}"
REL="${REL:-latest}"
WAIT_DNS="${DNS_WAIT_SEC:-0}"
MAKE_BIN="${MAKE_BIN:-make}"
TF_ENVS_DIR="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}"
DRY_RUN=0
HOST_RE='^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$'

usage() { sed -n '2,19p' "$0" | sed 's/^# \{0,1\}//'; }

need_value() {
  [ $# -ge 2 ] && [ -n "$2" ] && [ "${2#--}" = "$2" ] || { echo "error: $1 requires a value" >&2; exit 2; }
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env) need_value "$@"; ENV_NAME="$2"; shift 2 ;;
    --site-domain) need_value "$@"; SITE_DOMAIN="$2"; shift 2 ;;
    --project) need_value "$@"; PROJECT_ID="$2"; shift 2 ;;
    --region) need_value "$@"; REGION_NAME="$2"; shift 2 ;;
    --rel) need_value "$@"; REL="$2"; shift 2 ;;
    --wait-dns) need_value "$@"; WAIT_DNS="$2"; shift 2 ;;
    --make-bin) need_value "$@"; MAKE_BIN="$2"; shift 2 ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "error: unknown argument: $1" >&2; usage >&2; exit 2 ;;
  esac
done

if [ -z "$ENV_NAME" ] || [ -z "$SITE_DOMAIN" ]; then
  echo "usage: make set-domain ENV=<env> SITE_DOMAIN=<host> [PROJECT=<gcp-project-id>] [REL=<release>] [DNS_WAIT_SEC=<sec>]" >&2
  exit 2
fi
if [[ ! "$ENV_NAME" =~ ^(ci|dev|qa|uat|staging|prod)$ ]]; then
  echo "error: invalid ENV '${ENV_NAME}' (expected ci, dev, qa, uat, staging or prod)" >&2
  exit 2
fi
if [[ ! "$SITE_DOMAIN" =~ $HOST_RE ]]; then
  echo "error: invalid SITE_DOMAIN '${SITE_DOMAIN}' (expected a lowercase DNS hostname such as hugoai.smldev.net)" >&2
  exit 2
fi
if [ -n "$REGION_NAME" ] && [[ ! "$REGION_NAME" =~ ^[a-z0-9-]+$ ]]; then
  echo "error: invalid REGION '${REGION_NAME}'" >&2
  exit 2
fi
if [[ ! "$WAIT_DNS" =~ ^[0-9]+$ ]]; then
  echo "error: --wait-dns must be a whole number of seconds" >&2
  exit 2
fi

env_dir="${TF_ENVS_DIR}/${ENV_NAME}"
if [ -z "$PROJECT_ID" ] && [ -r "${env_dir}/backend.hcl" ]; then
  PROJECT_ID="$(sed -nE 's/^[[:space:]]*bucket[[:space:]]*=[[:space:]]*"([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate"[[:space:]]*$/\1/p' "${env_dir}/backend.hcl" | head -n1)"
fi
if [[ ! "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: could not determine the GCP project for ENV=${ENV_NAME}; pass PROJECT=<gcp-project-id>" >&2
  exit 2
fi

current="$(env -u SITE_DOMAIN -u TF_VAR_site_domain bash "${REPO_ROOT}/scripts/cloud/site_domain.sh" --dir "$env_dir" 2>/dev/null || true)"
printf '[set-domain] ENV=%s project=%s site domain: %s -> %s\n' "$ENV_NAME" "$PROJECT_ID" "${current:-<unset>}" "$SITE_DOMAIN"

run() {
  if [ "$DRY_RUN" -eq 1 ]; then
    printf 'dry-run:'
    printf ' %q' "$@"
    printf '\n'
    return 0
  fi
  "$@"
}

# 1. Static IP + bootstrap operator config (no secret values printed).
ip_args=(--env "$ENV_NAME" --project "$PROJECT_ID" --site-domain "$SITE_DOMAIN" --tf-envs-dir "$TF_ENVS_DIR")
[ "$DRY_RUN" -eq 0 ] || ip_args+=(--dry-run)
ip_out="$(bash "${REPO_ROOT}/scripts/cloud/provision-edge-ip.sh" "${ip_args[@]}")"
printf '%s\n' "$ip_out"
edge_ip="$(sed -n 's/^EDGE_IP=//p' <<<"$ip_out" | tail -n1)"

# 2. Terraform (certificate, certificate map, Cloud Armor) then Helm (Gateway hosts, URLs, CORS, OIDC).
#    SKIP_PUBLIC_SMOKE=1 verifies in-cluster tier-parity via kubectl proxy so deploy.sh does not roll
#    back the new domain before external DNS points at the static IP and the Google-managed TLS cert
#    finishes PROVISIONING.
up_vars=(ENV="$ENV_NAME" PROJECT="$PROJECT_ID" REL="$REL" SITE_DOMAIN="$SITE_DOMAIN" SKIP_SEED=1 SKIP_READY=1 SKIP_PUBLIC_SMOKE=1)
[ -z "$REGION_NAME" ] || up_vars+=(REGION="$REGION_NAME")
run "$MAKE_BIN" -C "$REPO_ROOT" --no-print-directory cloud-up "${up_vars[@]}"

# 3. DNS record.
printf '\n[set-domain] publish at your DNS provider:  %s.  300  IN  A  %s\n' "$SITE_DOMAIN" "$edge_ip"
if [ -n "$current" ] && [ "$current" != "$SITE_DOMAIN" ]; then
  printf '[set-domain] the old record for %s can be removed once %s serves traffic\n' "$current" "$SITE_DOMAIN"
fi
printf '[set-domain] also update the Google OAuth client: JavaScript origin https://%s, redirect URI https://%s/api/v1/auth/sso/callback\n' "$SITE_DOMAIN" "$SITE_DOMAIN"

# 4. Readiness once DNS points at the edge.
if [ "$WAIT_DNS" -eq 0 ] || [ "$DRY_RUN" -eq 1 ]; then
  printf '[set-domain] after DNS propagates run: make ready ENV=%s\n' "$ENV_NAME"
  exit 0
fi
deadline=$(( $(date +%s) + WAIT_DNS ))
while :; do
  if python3 - "$SITE_DOMAIN" "$edge_ip" <<'PY'
import socket, sys
try:
    addrs = {info[4][0] for info in socket.getaddrinfo(sys.argv[1], 443, socket.AF_INET)}
except OSError:
    sys.exit(1)
sys.exit(0 if sys.argv[2] in addrs else 1)
PY
  then
    printf '[set-domain] %s resolves to %s\n' "$SITE_DOMAIN" "$edge_ip"
    break
  fi
  if [ "$(date +%s)" -ge "$deadline" ]; then
    printf 'error: %s did not resolve to %s within %ss; publish the A record above, then run: make ready ENV=%s\n' "$SITE_DOMAIN" "$edge_ip" "$WAIT_DNS" "$ENV_NAME" >&2
    exit 1
  fi
  sleep 15
done
"$MAKE_BIN" -C "$REPO_ROOT" --no-print-directory ready ENV="$ENV_NAME"
