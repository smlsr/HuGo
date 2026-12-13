#!/usr/bin/env bash
# Idempotent pre-plan/pre-apply edge static IP guard and adoption (CR-019, CR-020).
#
# Permanent mode (`edge_manage_static_ip = false`, default in CR-020):
#   - Terraform reads `hugo-<env>-edge-ip` via `data.google_compute_global_address.existing` so
#     `terraform destroy`, `make cloud-down`, and cluster re-creates can never delete or reprovision
#     the published DNS IP.
#   - Detaches any legacy `module.edge.google_compute_global_address.edge{,[0]}` resource lingering
#     in remote state from pre-CR-020 applies so switching to the read-only data source never
#     plans destruction of the live static IP.
#   - Verifies an existing `hugo-<env>-edge-ip` against any pinned `edge_expected_static_ip`
#     (automatically `34.160.60.200` for `dev` in `hugo-517401`) and refuses to proceed on drift.
#   - When `--ensure` is passed (`make tf-apply` / `make cloud-up`) and no pinned IP is missing,
#     idempotently reserves `hugo-<env>-edge-ip` via `scripts/cloud/provision-edge-ip.sh --skip-secrets`
#     if it does not yet exist (e.g. a brand-new sandbox or ephemeral `ci` project).
#
# Opt-in Terraform-managed mode (`edge_manage_static_ip = true`):
#   - Imports an existing `hugo-<env>-edge-ip` into `module.edge.google_compute_global_address.edge[0]`
#     before plan/apply so `terraform apply` never hits `409 alreadyExists`.
#
# Usage:
#   scripts/cloud/adopt-edge.sh --dir <env_dir> --project <project_id> [--env <env>]
#     [--expected-ip <ipv4>] [--ensure] [--tf-bin <terraform>] [--gcloud-bin <gcloud>]
set -euo pipefail

if [ "${HUGO_TF_SKIP_ADOPT:-0}" = "1" ]; then
  exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
REDACT_PY="${REPO_ROOT}/scripts/deploy/redact.py"

ENV_DIR=""
PROJECT_ID=""
ENV_NAME=""
EXPLICIT_EXPECTED_IP=""
ENSURE_MISSING=0
TF_BIN="${TF_BIN:-terraform}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
IPV4_RE='^((25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])\.){3}(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])$'

while [ $# -gt 0 ]; do
  case "$1" in
    --dir) ENV_DIR="${2:?missing --dir}"; shift 2 ;;
    --project) PROJECT_ID="${2:?missing --project}"; shift 2 ;;
    --env) ENV_NAME="${2:?missing --env}"; shift 2 ;;
    --expected-ip) EXPLICIT_EXPECTED_IP="${2:?missing --expected-ip}"; shift 2 ;;
    --ensure) ENSURE_MISSING=1; shift ;;
    --tf-bin) TF_BIN="${2:?missing --tf-bin}"; shift 2 ;;
    --gcloud-bin) GCLOUD_BIN="${2:?missing --gcloud-bin}"; shift 2 ;;
    *)
      printf 'adopt-edge.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

[ -n "$ENV_DIR" ] && [ -n "$PROJECT_ID" ] || {
  echo "usage: adopt-edge.sh --dir <env_dir> --project <project_id> [--env <env>] [--expected-ip <ipv4>] [--ensure]" >&2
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
if [ -n "$EXPLICIT_EXPECTED_IP" ] && [[ ! "$EXPLICIT_EXPECTED_IP" =~ $IPV4_RE ]]; then
  printf 'adopt-edge.sh: invalid --expected-ip %s\n' "'$EXPLICIT_EXPECTED_IP'" >&2
  exit 2
fi

IP_NAME="hugo-${ENV_NAME}-edge-ip"

scrub() {
  if [ -r "$REDACT_PY" ] && command -v python3 >/dev/null 2>&1; then
    python3 "$REDACT_PY"
  else
    printf '<redacted-stderr>\n'
  fi
}

resolve_tf_bool() {
  local var_name="$1" default_val="$2"
  local env_key="TF_VAR_${var_name}"
  local env_val="${!env_key:-}"
  local base_val="$default_val"
  if [ -n "$env_val" ]; then
    case "$(printf '%s' "$env_val" | tr '[:upper:]' '[:lower:]')" in
      false|0) base_val="false" ;;
      true|1) base_val="true" ;;
      *)
        printf 'error: adopt-edge.sh: invalid %s %s (expected true or false)\n' "$env_key" "'$env_val'" >&2
        exit 2
        ;;
    esac
  fi

  # Terraform precedence (lowest -> highest): default < TF_VAR_* < terraform.tfvars < terraform.tfvars.json < *.auto.tfvars[.json] (lexical).
  python3 - "$ENV_DIR" "$var_name" "$base_val" <<'PYEOF'
import glob, json, os, re, sys

env_dir, var_name, default_val = sys.argv[1], sys.argv[2], sys.argv[3]

def parse_hcl_bool(path, key):
    try:
        raw = open(path, "r", encoding="utf-8", errors="replace").read()
    except OSError:
        return None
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

candidates = []
for fixed in ("terraform.tfvars", "terraform.tfvars.json"):
    p = os.path.join(env_dir, fixed)
    if os.path.isfile(p):
        candidates.append(p)
candidates.extend(sorted(
    glob.glob(os.path.join(env_dir, "*.auto.tfvars"))
    + glob.glob(os.path.join(env_dir, "*.auto.tfvars.json"))
))

result = default_val
for path in candidates:
    parsed = parse_json_bool(path, var_name) if path.endswith(".json") else parse_hcl_bool(path, var_name)
    if parsed is not None:
        result = parsed
print(result)
PYEOF
}

resolve_tf_string() {
  local var_name="$1"
  local env_key="TF_VAR_${var_name}"
  local base_val="${!env_key:-}"

  # Terraform precedence (lowest -> highest): TF_VAR_* < terraform.tfvars < terraform.tfvars.json < *.auto.tfvars[.json] (lexical).
  python3 - "$ENV_DIR" "$var_name" "$base_val" <<'PYEOF'
import glob, json, os, re, sys

env_dir, var_name, default_val = sys.argv[1], sys.argv[2], sys.argv[3]

def parse_hcl_str(path, key):
    try:
        raw = open(path, "r", encoding="utf-8", errors="replace").read()
    except OSError:
        return None
    raw = re.sub(r"/\*.*?\*/", "", raw, flags=re.DOTALL)
    val = None
    pat = re.compile(r'^\s*' + re.escape(key) + r'\s*=\s*"([^"]*)"')
    for line in raw.splitlines():
        line = re.split(r"(?:#|//)", line, maxsplit=1)[0]
        m = pat.match(line)
        if m:
            val = m.group(1).strip()
    return val

def parse_json_str(path, key):
    try:
        data = json.load(open(path, "r", encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if isinstance(data, dict) and isinstance(data.get(key), str):
        return data[key].strip()
    return None

candidates = []
for fixed in ("terraform.tfvars", "terraform.tfvars.json"):
    p = os.path.join(env_dir, fixed)
    if os.path.isfile(p):
        candidates.append(p)
candidates.extend(sorted(
    glob.glob(os.path.join(env_dir, "*.auto.tfvars"))
    + glob.glob(os.path.join(env_dir, "*.auto.tfvars.json"))
))

result = default_val.strip()
for path in candidates:
    parsed = parse_json_str(path, var_name) if path.endswith(".json") else parse_hcl_str(path, var_name)
    if parsed is not None:
        result = parsed
print(result)
PYEOF
}

TMP_DIR="$(mktemp -d)"
trap 'rm -rf -- "$TMP_DIR" 2>/dev/null || true' EXIT

read_state_list() {
  local rc=0
  : >"${TMP_DIR}/state.out"
  : >"${TMP_DIR}/state.err"
  if "$TF_BIN" -chdir="$ENV_DIR" state list >"${TMP_DIR}/state.out" 2>"${TMP_DIR}/state.err"; then
    cat "${TMP_DIR}/state.out"
    return 0
  else
    rc=$?
  fi
  if grep -qiE 'no state file was found|state file is empty' "${TMP_DIR}/state.err"; then
    return 0
  fi
  echo "error: adopt-edge.sh: terraform state list failed (exit ${rc}); refusing to continue without verifying static IP state:" >&2
  scrub <"${TMP_DIR}/state.err" >&2
  exit 1
}

MANAGE_STATIC_IP="$(resolve_tf_bool edge_manage_static_ip false)"
EXPECTED_IP="$EXPLICIT_EXPECTED_IP"
if [ -z "$EXPECTED_IP" ]; then
  EXPECTED_IP="$(resolve_tf_string edge_expected_static_ip)"
fi
if [ -z "$EXPECTED_IP" ] && [ "$ENV_NAME" = "dev" ] && [ "$PROJECT_ID" = "hugo-517401" ] && [ -r "${ENV_DIR}/main.tf" ] && grep -Fq '"34.160.60.200"' "${ENV_DIR}/main.tf"; then
  EXPECTED_IP="34.160.60.200"
fi
if [ -n "$EXPECTED_IP" ] && [[ ! "$EXPECTED_IP" =~ $IPV4_RE ]]; then
  printf 'error: adopt-edge.sh: invalid edge_expected_static_ip %s\n' "'$EXPECTED_IP'" >&2
  exit 2
fi

export TF_VAR_project_id="${TF_VAR_project_id:-$PROJECT_ID}"

describe_args=(compute addresses describe "$IP_NAME" --global --quiet "--project=${PROJECT_ID}" "--format=value(address)")
imp="${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
if [ -n "$imp" ]; then
  describe_args+=("--impersonate-service-account=${imp}")
fi
IP_STATUS="missing"
ACTUAL_IP=""
: >"${TMP_DIR}/desc.out"
: >"${TMP_DIR}/desc.err"
if "$GCLOUD_BIN" "${describe_args[@]}" >"${TMP_DIR}/desc.out" 2>"${TMP_DIR}/desc.err"; then
  ACTUAL_IP="$(tr -d '[:space:]' <"${TMP_DIR}/desc.out")"
  if [[ "$ACTUAL_IP" =~ $IPV4_RE ]]; then
    IP_STATUS="exists"
  else
    IP_STATUS="stub"
  fi
elif grep -qiE 'not[ _-]?found|was not found|404' "${TMP_DIR}/desc.err" || [ ! -s "${TMP_DIR}/desc.err" ]; then
  IP_STATUS="missing"
elif [ "$ENSURE_MISSING" -eq 1 ] && [ -z "$EXPECTED_IP" ] && grep -qiE 'SERVICE_DISABLED|API \[compute\.googleapis\.com\] not enabled|Compute Engine API has not been used|compute\.googleapis\.com.*not enabled' "${TMP_DIR}/desc.err"; then
  if [ "$MANAGE_STATIC_IP" = "false" ]; then
    printf '[adopt-edge] compute.googleapis.com is not yet enabled on %s; delegating API enablement and IP reservation to provision-edge-ip.sh\n' "$PROJECT_ID"
  else
    printf '[adopt-edge] compute.googleapis.com is not yet enabled on %s; deferring API enablement and static IP creation to terraform apply\n' "$PROJECT_ID"
  fi
  IP_STATUS="missing"
else
  echo "error: adopt-edge.sh: gcloud compute addresses describe ${IP_NAME} failed:" >&2
  scrub <"${TMP_DIR}/desc.err" >&2
  exit 1
fi

if [ "$MANAGE_STATIC_IP" = "false" ]; then
  # Detach any legacy managed global address resource in remote state so switching to the
  # read-only data source never plans destruction of the live static IP.
  STATE_LIST="$(read_state_list)"
  for legacy_addr in 'module.edge.google_compute_global_address.edge' 'module.edge.google_compute_global_address.edge[0]'; do
    if printf '%s\n' "$STATE_LIST" | grep -Fxq "$legacy_addr"; then
      printf '[adopt-edge] detaching legacy state address %s so %s stays permanent under read-only data source\n' "$legacy_addr" "$IP_NAME"
      "$TF_BIN" -chdir="$ENV_DIR" state rm "$legacy_addr" >/dev/null
    fi
  done

  if [ "$IP_STATUS" = "exists" ]; then
    if [ -n "$EXPECTED_IP" ] && [ "$ACTUAL_IP" != "$EXPECTED_IP" ]; then
      printf 'error: adopt-edge.sh: %s resolved to %s, which does not match pinned expected IP %s; refusing to drift DNS\n' "$IP_NAME" "$ACTUAL_IP" "$EXPECTED_IP" >&2
      exit 1
    fi
    printf '[adopt-edge] exists: %s = %s (permanent read-only data source; immune to terraform destroy)\n' "$IP_NAME" "$ACTUAL_IP"
    exit 0
  fi

  if [ "$IP_STATUS" = "stub" ]; then
    exit 0
  fi

  # IP is missing in GCP.
  if [ "$ENSURE_MISSING" -eq 1 ]; then
    if [ -n "$EXPECTED_IP" ]; then
      printf 'error: adopt-edge.sh: pinned static IP %s (%s) does not exist in %s; refusing to allocate a replacement IP\n' "$IP_NAME" "$EXPECTED_IP" "$PROJECT_ID" >&2
      exit 1
    fi
    printf '[adopt-edge] reserving permanent static IP %s before terraform apply\n' "$IP_NAME"
    prov_args=(--project "$PROJECT_ID" --env "$ENV_NAME" --skip-secrets --gcloud-bin "$GCLOUD_BIN")
    if [ -n "$imp" ]; then
      prov_args+=(--impersonate-sa "$imp")
    else
      prov_args+=(--no-impersonate)
    fi
    bash "${SCRIPT_DIR}/provision-edge-ip.sh" "${prov_args[@]}"
  else
    printf '[adopt-edge] note: %s does not exist yet in %s (run make cloud-ip or make cloud-up to reserve it idempotently)\n' "$IP_NAME" "$PROJECT_ID" >&2
  fi
  exit 0
fi

# Opt-in Terraform-managed mode (`edge_manage_static_ip = true`).
[ "$IP_STATUS" = "exists" ] || exit 0
if [ -n "$EXPECTED_IP" ] && [ "$ACTUAL_IP" != "$EXPECTED_IP" ]; then
  printf 'error: adopt-edge.sh: %s resolved to %s, which does not match pinned expected IP %s; refusing to drift DNS\n' "$IP_NAME" "$ACTUAL_IP" "$EXPECTED_IP" >&2
  exit 1
fi

STATE_LIST="$(read_state_list)"
if printf '%s\n' "$STATE_LIST" | grep -Fxq 'module.edge.google_compute_global_address.edge[0]'; then
  exit 0
fi
if printf '%s\n' "$STATE_LIST" | grep -Fxq 'module.edge.google_compute_global_address.edge'; then
  printf '[adopt-edge] moving legacy state address module.edge.google_compute_global_address.edge -> module.edge.google_compute_global_address.edge[0]\n'
  "$TF_BIN" -chdir="$ENV_DIR" state mv 'module.edge.google_compute_global_address.edge' 'module.edge.google_compute_global_address.edge[0]' >/dev/null
  exit 0
fi

ADDR='module.edge.google_compute_global_address.edge[0]'
printf '[adopt-edge] importing pre-reserved static IP %s into %s\n' "$IP_NAME" "$ADDR"
"$TF_BIN" -chdir="$ENV_DIR" import -input=false "$ADDR" "projects/${PROJECT_ID}/global/addresses/${IP_NAME}"
