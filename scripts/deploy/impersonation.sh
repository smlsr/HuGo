#!/usr/bin/env bash
# Unified GCP WIF self-impersonation detector for INF-DEPLOY (deploy.sh,
# resolve.sh, make cloud-up, make cloud-down).
#
# Prints "1" when service-account impersonation must be skipped to avoid GCP
# IAM Credentials API FAILED_PRECONDITION self-impersonation errors, or "0"
# when impersonating the target service account is appropriate.
#
# Signals evaluated (any match -> "1"):
#   1. Explicit opt-out: --no-impersonate, NO_IMPERSONATE=1, DEPLOY_NO_IMPERSONATE=1
#   2. Env override: IMPERSONATE_SA=none|false|0|off|no (case-insensitive)
#   3. Workflow identity: GCP_SERVICE_ACCOUNT matches --target-sa
#   4. Credential file (CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE or
#      GOOGLE_APPLICATION_CREDENTIALS) that already is --target-sa: a WIF
#      external_account whose service_account_impersonation_url targets it, or a
#      service_account key whose client_email is it
#   5. Active gcloud identity (`gcloud config get-value account`) matches --target-sa
set -euo pipefail

target_sa=""
no_impersonate="${NO_IMPERSONATE:-${DEPLOY_NO_IMPERSONATE:-0}}"
gcloud_bin="${GCLOUD_BIN:-gcloud}"

while [ $# -gt 0 ]; do
  case "$1" in
    --target-sa)
      [ $# -ge 2 ] || { echo "error: --target-sa requires a value" >&2; exit 2; }
      target_sa="$2"
      shift 2
      ;;
    --target-sa=*)
      target_sa="${1#--target-sa=}"
      shift
      ;;
    --no-impersonate)
      no_impersonate="1"
      shift
      ;;
    --gcloud-bin)
      [ $# -ge 2 ] || { echo "error: --gcloud-bin requires a value" >&2; exit 2; }
      gcloud_bin="$2"
      shift 2
      ;;
    --gcloud-bin=*)
      gcloud_bin="${1#--gcloud-bin=}"
      shift
      ;;
    *)
      echo "error: unknown argument '$1'" >&2
      exit 2
      ;;
  esac
done

if [ "$no_impersonate" != "0" ] && [ "$no_impersonate" != "1" ]; then
  echo "error: invalid NO_IMPERSONATE '$no_impersonate' (expected 0 or 1)" >&2
  exit 2
fi

if [ "$no_impersonate" = "1" ]; then
  printf '1\n'
  exit 0
fi

imp_env_lc="$(printf '%s' "${IMPERSONATE_SA:-}" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')"
case "$imp_env_lc" in
  none|false|0|off|no)
    printf '1\n'
    exit 0
    ;;
esac

target_lc="$(printf '%s' "$target_sa" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')"
if [ -z "$target_lc" ]; then
  printf '0\n'
  exit 0
fi

# Signal 3: GCP_SERVICE_ACCOUNT (e.g. GitHub Actions WIF workflow env).
gcp_sa_lc="$(printf '%s' "${GCP_SERVICE_ACCOUNT:-}" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')"
if [ -n "$gcp_sa_lc" ] && [ "$gcp_sa_lc" = "$target_lc" ]; then
  printf '1\n'
  exit 0
fi

# Signal 4: credential JSON that already authenticates as the target SA.
for cred_file in "${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-}" "${GOOGLE_APPLICATION_CREDENTIALS:-}"; do
  [ -n "$cred_file" ] && [ -r "$cred_file" ] || continue
  if command -v python3 >/dev/null 2>&1; then
    wif_sa="$(python3 - "$cred_file" <<'PY' 2>/dev/null || true
import json, re, sys
try:
    doc = json.load(open(sys.argv[1], encoding="utf-8"))
except (OSError, json.JSONDecodeError):
    sys.exit(0)
if isinstance(doc, dict):
    url = str(doc.get("service_account_impersonation_url") or "")
    m = re.search(r"/serviceAccounts/([^/:]+):generateAccessToken", url)
    if m:
        print(m.group(1).strip().lower())
    elif str(doc.get("type") or "") == "service_account":
        print(str(doc.get("client_email") or "").strip().lower())
PY
)"
    if [ -n "$wif_sa" ] && [ "$wif_sa" = "$target_lc" ]; then
      printf '1\n'
      exit 0
    fi
  fi
done

# Signal 5: active gcloud account.
if command -v "$gcloud_bin" >/dev/null 2>&1; then
  active_acct="$(CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="" "$gcloud_bin" config get-value account 2>/dev/null | tr -d '\r\n' | tr '[:upper:]' '[:lower:]' || true)"
  if [ -n "$active_acct" ] && [ "$active_acct" != "(unset)" ] && [ "$active_acct" = "$target_lc" ]; then
    printf '1\n'
    exit 0
  fi
fi

printf '0\n'
