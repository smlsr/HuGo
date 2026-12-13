#!/usr/bin/env bash
# Prints the public site hostname Terraform should apply for one env dir (CR-019), so a domain set
# with `make set-domain` survives later `make cloud-up` / `make tf-apply` runs from any machine.
#
# Order: SITE_DOMAIN, then TF_VAR_site_domain, then the `site_domain` output already in the env's
# (remote) state, then nothing, so the env's variables.tf default applies.
#
# Usage:
#   scripts/cloud/site_domain.sh --dir <env_dir> [--tf-bin <terraform>]
# Exit codes: 0 printed (possibly empty), 2 invalid arguments or invalid hostname.
set -euo pipefail

ENV_DIR=""
TF_BIN="${TF_BIN:-terraform}"
HOST_RE='^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$'

while [ $# -gt 0 ]; do
  case "$1" in
    --dir) ENV_DIR="${2:?missing --dir}"; shift 2 ;;
    --tf-bin) TF_BIN="${2:?missing --tf-bin}"; shift 2 ;;
    -h|--help)
      sed -n '2,10p' "$0"
      exit 0
      ;;
    *)
      printf 'site_domain.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

[ -n "$ENV_DIR" ] || { echo "usage: site_domain.sh --dir <env_dir> [--tf-bin <terraform>]" >&2; exit 2; }

check() {
  local source="$1" value="$2"
  if [[ ! "$value" =~ $HOST_RE ]]; then
    printf 'error: invalid %s %s (expected a lowercase DNS hostname such as hugoai.smldev.net)\n' "$source" "'$value'" >&2
    exit 2
  fi
  printf '%s\n' "$value"
  exit 0
}

[ -z "${SITE_DOMAIN:-}" ] || check SITE_DOMAIN "$SITE_DOMAIN"
[ -z "${TF_VAR_site_domain:-}" ] || check TF_VAR_site_domain "$TF_VAR_site_domain"

if [ -f "${ENV_DIR}/main.tf" ] && grep -qE '^[[:space:]]*module[[:space:]]+"edge"' "${ENV_DIR}/main.tf" \
  && [ -d "${ENV_DIR}/.terraform" ] && command -v "$TF_BIN" >/dev/null 2>&1; then
  current="$("$TF_BIN" -chdir="$ENV_DIR" output -raw site_domain 2>/dev/null || true)"
  if [[ "$current" =~ $HOST_RE ]]; then
    printf '%s\n' "$current"
  fi
fi
