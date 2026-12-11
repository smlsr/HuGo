#!/usr/bin/env bash
# HUGO secrets bootstrap: idempotently provisions missing secrets locally (config/local.env)
# or in GCP Secret Manager (ENV=dev|staging|prod). Never prints secret values.
#
# Usage:
#   scripts/secrets/bootstrap.sh [ENV=local|ci|dev|qa|uat|staging|prod] [PROJECT=<gcp-project>]
#                                [IMPERSONATE_SA=<sa-email|none>] [MANIFEST=<path>]
#                                [LOCAL_ENV_FILE=<path>] [DRY_RUN=0|1]
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
usage: scripts/secrets/bootstrap.sh [ENV=local|ci|dev|qa|uat|staging|prod] [PROJECT=<id>] [IMPERSONATE_SA=<sa>] [MANIFEST=<path>] [LOCAL_ENV_FILE=<path>] [DRY_RUN=0|1]
       scripts/secrets/bootstrap.sh [--env <env>] [--project <id>] [--impersonate-service-account <sa>] [--manifest <path>] [--env-file <path>] [--dry-run]
EOF
}

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

TARGET_ENV="${ENV:-local}"
PROJECT_ID="${PROJECT:-${GCP_PROJECT:-${GOOGLE_CLOUD_PROJECT:-}}}"
IMPERSONATE="${IMPERSONATE_SA:-${HUGO_IMPERSONATE_SA:-}}"
MANIFEST_PATH="${MANIFEST:-${SCRIPT_DIR}/manifest.yaml}"
ENV_FILE="${LOCAL_ENV_FILE:-${REPO_ROOT}/config/local.env}"
ENV_EXAMPLE="${LOCAL_ENV_EXAMPLE:-${REPO_ROOT}/config/local.env.example}"
BACKEND_FILE="${BACKEND_HCL:-}"
DRY="${DRY_RUN:-0}"

while [ $# -gt 0 ]; do
  case "$1" in
    ENV=*)
      TARGET_ENV="${1#ENV=}"
      shift
      ;;
    PROJECT=*|GCP_PROJECT=*)
      PROJECT_ID="${1#*=}"
      shift
      ;;
    IMPERSONATE_SA=*)
      IMPERSONATE="${1#IMPERSONATE_SA=}"
      shift
      ;;
    MANIFEST=*)
      MANIFEST_PATH="${1#MANIFEST=}"
      shift
      ;;
    LOCAL_ENV_FILE=*)
      ENV_FILE="${1#LOCAL_ENV_FILE=}"
      shift
      ;;
    LOCAL_ENV_EXAMPLE=*)
      ENV_EXAMPLE="${1#LOCAL_ENV_EXAMPLE=}"
      shift
      ;;
    BACKEND_HCL=*)
      BACKEND_FILE="${1#BACKEND_HCL=}"
      shift
      ;;
    DRY_RUN=*)
      DRY="${1#DRY_RUN=}"
      shift
      ;;
    --env=*)
      TARGET_ENV="${1#--env=}"
      shift
      ;;
    --env)
      [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; usage; exit 2; }
      TARGET_ENV="$2"
      shift 2
      ;;
    --project=*)
      PROJECT_ID="${1#--project=}"
      shift
      ;;
    --project)
      [ $# -ge 2 ] || { echo "error: --project requires a value" >&2; usage; exit 2; }
      PROJECT_ID="$2"
      shift 2
      ;;
    --impersonate-service-account=*)
      IMPERSONATE="${1#--impersonate-service-account=}"
      shift
      ;;
    --impersonate-service-account)
      [ $# -ge 2 ] || { echo "error: --impersonate-service-account requires a value" >&2; usage; exit 2; }
      IMPERSONATE="$2"
      shift 2
      ;;
    --manifest=*)
      MANIFEST_PATH="${1#--manifest=}"
      shift
      ;;
    --manifest)
      [ $# -ge 2 ] || { echo "error: --manifest requires a value" >&2; usage; exit 2; }
      MANIFEST_PATH="$2"
      shift 2
      ;;
    --env-file=*)
      ENV_FILE="${1#--env-file=}"
      shift
      ;;
    --env-file)
      [ $# -ge 2 ] || { echo "error: --env-file requires a value" >&2; usage; exit 2; }
      ENV_FILE="$2"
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
      echo "error: unknown argument '$1'" >&2
      usage
      exit 2
      ;;
  esac
done

case "$TARGET_ENV" in
  local|ci|dev|qa|uat|staging|prod)
    ;;
  *)
    echo "error: unsupported ENV '${TARGET_ENV}' (expected one of: local, ci, dev, qa, uat, staging, prod)" >&2
    exit 2
    ;;
esac

if [ "$DRY" != "0" ] && [ "$DRY" != "1" ]; then
  echo "error: invalid DRY_RUN '${DRY}' (expected 0 or 1)" >&2
  exit 2
fi

if [ ! -r "$MANIFEST_PATH" ]; then
  echo "error: secrets manifest not found: ${MANIFEST_PATH}" >&2
  exit 1
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 is required to parse ${MANIFEST_PATH}" >&2
  exit 1
fi

ERR_FILE="$(mktemp)"
OUT_FILE="$(mktemp)"
trap 'rm -f "$ERR_FILE" "$OUT_FILE"' EXIT

redact_err() {
  sed -E \
    -e 's/[Uu]ser \[[^]]*\]/User [redacted]/g' \
    -e 's/[Aa]ccount \[[^]]*\]/account [redacted]/g' \
    -e 's/[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}/[redacted-email]/g' \
    -e 's/Bearer [A-Za-z0-9._~+\/=-]+/Bearer [redacted]/g' \
    <<< "$1"
}

is_auth_or_perm_error() {
  grep -qiE \
    '(^|[^[:alnum:]_])(PERMISSION_DENIED|UNAUTHENTICATED)([^[:alnum:]_]|$)|does not have permission|Reauthentication (required|failed)|not logged in|invalid_grant|(HTTP([[:space:]]+(status|code))?|status|code)[[:space:]:=]+(401|403)([^[:alnum:]_]|$)' \
    <<< "$1"
}

# Parse and validate manifest.yaml, emitting TSV rows for entries applicable to TARGET_ENV:
# key \t env_var \t secret_id \t generator \t required(0|1)
load_manifest_rows() {
  python3 - "$MANIFEST_PATH" "$TARGET_ENV" <<'PY'
import re
import sys

manifest_path, target_env = sys.argv[1], sys.argv[2]

def fallback_parse_yaml(text):
    """Minimal stdlib parser for the structured manifest.yaml schema when PyYAML is unavailable."""
    secrets = []
    cur = None
    cur_list_key = None
    for raw in text.splitlines():
        line = raw.split("#", 1)[0].rstrip()
        if not line.strip():
            continue
        indent = len(line) - len(line.lstrip(" "))
        stripped = line.strip()
        if indent == 0 and stripped.startswith("secrets:"):
            continue
        if stripped.startswith("- ") and indent <= 2:
            if cur is not None:
                secrets.append(cur)
            cur = {}
            cur_list_key = None
            rest = stripped[2:].strip()
            if ":" in rest:
                k, v = rest.split(":", 1)
                cur[k.strip()] = v.strip().strip("'\"")
            continue
        if cur is None:
            continue
        if stripped.startswith("- ") and cur_list_key is not None:
            cur[cur_list_key].append(stripped[2:].strip().strip("'\""))
            continue
        if ":" in stripped:
            k, v = stripped.split(":", 1)
            k = k.strip()
            v = v.strip()
            cur_list_key = None
            if v == "":
                cur[k] = []
                cur_list_key = k
            elif v.startswith("[") and v.endswith("]"):
                inner = v[1:-1].strip()
                cur[k] = [x.strip().strip("'\"") for x in inner.split(",") if x.strip()] if inner else []
            else:
                cur[k] = v.strip("'\"")
    if cur is not None:
        secrets.append(cur)
    return {"secrets": secrets}

with open(manifest_path, "r", encoding="utf-8") as fh:
    raw_text = fh.read()

try:
    import yaml  # type: ignore
    data = yaml.safe_load(raw_text)
except Exception:
    data = fallback_parse_yaml(raw_text)

if not isinstance(data, dict) or not isinstance(data.get("secrets"), list):
    sys.stderr.write(f"error: invalid manifest structure in {manifest_path}\n")
    sys.exit(1)

valid_generators = {"random32", "ed25519", "rsa-jwk", "provided"}
secret_id_re = re.compile(r"^[A-Za-z0-9_-]{1,255}$")
env_var_re = re.compile(r"^[A-Z][A-Z0-9_]*$")

seen_keys = set()
seen_env_vars = set()
seen_secret_ids = set()

for idx, entry in enumerate(data["secrets"]):
    if not isinstance(entry, dict):
        sys.stderr.write(f"error: manifest entry #{idx} must be a mapping\n")
        sys.exit(1)
    key = str(entry.get("key", "")).strip()
    env_var = str(entry.get("env_var", "")).strip()
    secret_id = str(entry.get("secret_id", "")).strip()
    gen = str(entry.get("generator", "")).strip()
    envs = entry.get("envs") or []
    required_in = entry.get("required_in") or []
    consumers = entry.get("consumers") or []

    if not key or not env_var or not secret_id:
        sys.stderr.write(f"error: manifest entry #{idx} missing key/env_var/secret_id\n")
        sys.exit(1)
    if not env_var_re.match(env_var):
        sys.stderr.write(f"error: invalid env_var '{env_var}' for key '{key}'\n")
        sys.exit(1)
    if not secret_id_re.match(secret_id):
        sys.stderr.write(f"error: invalid secret_id '{secret_id}' for key '{key}'\n")
        sys.exit(1)
    if gen not in valid_generators:
        sys.stderr.write(f"error: unsupported generator '{gen}' for key '{key}'\n")
        sys.exit(1)
    if not isinstance(consumers, list) or len(consumers) == 0:
        sys.stderr.write(f"error: manifest key '{key}' must list at least one consumer\n")
        sys.exit(1)
    if key in seen_keys:
        sys.stderr.write(f"error: duplicate manifest key '{key}'\n")
        sys.exit(1)
    if env_var in seen_env_vars:
        sys.stderr.write(f"error: duplicate manifest env_var '{env_var}'\n")
        sys.exit(1)
    if secret_id in seen_secret_ids:
        sys.stderr.write(f"error: duplicate manifest secret_id '{secret_id}'\n")
        sys.exit(1)
    seen_keys.add(key)
    seen_env_vars.add(env_var)
    seen_secret_ids.add(secret_id)

    if target_env in envs:
        req = "1" if target_env in required_in else "0"
        print(f"{key}\t{env_var}\t{secret_id}\t{gen}\t{req}")
PY
}

generate_secret_value() {
  local gen="$1"
  case "$gen" in
    random32)
      if command -v openssl >/dev/null 2>&1; then
        openssl rand -hex 32 | tr -d '\r\n'
      else
        python3 -c 'import secrets; print(secrets.token_hex(32), end="")'
      fi
      ;;
    ed25519)
      # 32-byte Ed25519 seed encoded as 64 lowercase hex characters (ed25519.NewKeyFromSeed),
      # matching config/local.env.example (__GENERATE_HEX32__), preflight.sh, and INF-TOKENS.
      if command -v openssl >/dev/null 2>&1; then
        openssl rand -hex 32 | tr -d '\r\n'
      else
        python3 -c 'import secrets; print(secrets.token_hex(32), end="")'
      fi
      ;;
    rsa-jwk)
      if ! command -v openssl >/dev/null 2>&1; then
        echo "error: openssl is required to generate rsa-jwk keys" >&2
        exit 1
      fi
      openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 2>/dev/null \
        | openssl pkey -outform DER 2>/dev/null \
        | python3 -c '
import base64
import hashlib
import json
import sys

der = sys.stdin.buffer.read()
if not der:
    sys.stderr.write("error: openssl produced empty RSA key\n")
    sys.exit(1)

def read_tlv(buf, offset):
    tag = buf[offset]
    offset += 1
    first_len = buf[offset]
    offset += 1
    if first_len & 0x80:
        nbytes = first_len & 0x7F
        length = int.from_bytes(buf[offset:offset + nbytes], "big")
        offset += nbytes
    else:
        length = first_len
    return tag, buf[offset:offset + length], offset + length

def parse_seq(buf):
    tag, content, _ = read_tlv(buf, 0)
    if tag != 0x30:
        raise ValueError(f"expected ASN.1 SEQUENCE (0x30), got 0x{tag:02x}")
    items = []
    pos = 0
    while pos < len(content):
        t, val, pos = read_tlv(content, pos)
        items.append((t, val))
    return items

def b64u_int(raw_int_bytes):
    trimmed = raw_int_bytes.lstrip(b"\x00") or b"\x00"
    return base64.urlsafe_b64encode(trimmed).rstrip(b"=").decode("ascii")

top_items = parse_seq(der)
if len(top_items) >= 3 and top_items[2][0] == 0x04:
    pkcs1_items = parse_seq(top_items[2][1])
else:
    pkcs1_items = top_items

if len(pkcs1_items) < 9 or any(t != 0x02 for t, _ in pkcs1_items[:9]):
    raise ValueError("unexpected PKCS#1 RSAPrivateKey structure")

n = b64u_int(pkcs1_items[1][1])
e = b64u_int(pkcs1_items[2][1])
d = b64u_int(pkcs1_items[3][1])
p = b64u_int(pkcs1_items[4][1])
q = b64u_int(pkcs1_items[5][1])
dp = b64u_int(pkcs1_items[6][1])
dq = b64u_int(pkcs1_items[7][1])
qi = b64u_int(pkcs1_items[8][1])

thumb_input = json.dumps({"e": e, "kty": "RSA", "n": n}, separators=(",", ":")).encode("utf-8")
kid = base64.urlsafe_b64encode(hashlib.sha256(thumb_input).digest()[:16]).rstrip(b"=").decode("ascii")

jwk = {
    "kty": "RSA",
    "use": "sig",
    "alg": "RS256",
    "kid": kid,
    "n": n,
    "e": e,
    "d": d,
    "p": p,
    "q": q,
    "dp": dp,
    "dq": dq,
    "qi": qi,
}
sys.stdout.write(json.dumps(jwk, separators=(",", ":")))
'
      ;;
    *)
      echo "error: cannot generate value for generator '${gen}'" >&2
      exit 1
      ;;
  esac
}

# Read current unquoted value for an env var from a .env file (empty if absent or placeholder).
read_local_env_value() {
  local file="$1" var="$2"
  [ -f "$file" ] || return 0
  python3 - "$file" "$var" <<'PY'
import re
import sys

path, var = sys.argv[1], sys.argv[2]
pattern = re.compile(r"^\s*(?:export\s+)?" + re.escape(var) + r"=(.*)$")
found = ""
with open(path, "r", encoding="utf-8") as fh:
    for raw in fh:
        line = raw.rstrip("\r\n")
        if not line.strip() or line.lstrip().startswith("#"):
            continue
        m = pattern.match(line)
        if m:
            raw_val = m.group(1)
            stripped = raw_val.strip()
            if raw_val[:1] in (" ", "\t") and stripped.startswith("#"):
                val = ""
            elif len(stripped) >= 2 and stripped[0] == "'" and stripped[-1] == "'":
                val = stripped[1:-1]
            elif len(stripped) >= 2 and stripped[0] == '"' and stripped[-1] == '"':
                val = stripped[1:-1]
            else:
                val = re.split(r"\s+#", stripped, maxsplit=1)[0].strip()
            found = val
if found and not (found.startswith("__GENERATE") and found.endswith("__")):
    sys.stdout.write("PRESENT")
PY
}

# Atomically set or update a single KEY=VALUE line in ENV_FILE without ever passing the
# secret value in argv (reads value from stdin). Creates ENV_FILE with 0600 permissions.
write_local_env_key() {
  local file="$1" example="$2" var="$3"
  python3 -c '
import os
import re
import sys
import tempfile

target, example, var = sys.argv[1], sys.argv[2], sys.argv[3]
value = sys.stdin.read()

if not value:
    sys.stderr.write(f"error: empty secret value for {var}\n")
    sys.exit(1)
if "\n" in value or "\r" in value:
    sys.stderr.write(f"error: generated secret for {var} unexpectedly contains newline\n")
    sys.exit(1)

if re.search(r"[^A-Za-z0-9._:/+@=-]", value):
    if "\x27" in value:
        escaped = value.replace("\\", "\\\\").replace("\"", "\\\"")
        formatted = f"{var}=\"{escaped}\""
    else:
        formatted = f"{var}=\x27{value}\x27"
else:
    formatted = f"{var}={value}"

if os.path.exists(target):
    with open(target, "r", encoding="utf-8") as fh:
        lines = fh.read().splitlines()
elif example and os.path.exists(example):
    with open(example, "r", encoding="utf-8") as fh:
        lines = fh.read().splitlines()
else:
    lines = []

pattern = re.compile(r"^\s*(?:export\s+)?" + re.escape(var) + r"=")
replaced = False
out_lines = []
for line in lines:
    if not replaced and pattern.match(line):
        out_lines.append(formatted)
        replaced = True
    else:
        out_lines.append(line)

if not replaced:
    out_lines.append(formatted)

parent = os.path.dirname(os.path.abspath(target))
os.makedirs(parent, exist_ok=True)
fd, tmp_path = tempfile.mkstemp(prefix=".local.env.", dir=parent)
try:
    os.fchmod(fd, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        fh.write("\n".join(out_lines) + "\n")
    os.replace(tmp_path, target)
    os.chmod(target, 0o600)
except Exception:
    try:
        os.unlink(tmp_path)
    except OSError:
        pass
    raise
' "$file" "$example" "$var"
}

run_local() {
  local rows
  rows="$(load_manifest_rows)"

  local created=0 existing=0
  local missing_keys=()
  local missing_vars=()

  if [ ! -f "$ENV_FILE" ] && [ -f "$ENV_EXAMPLE" ] && [ "$DRY" = "0" ]; then
    local parent_dir tmp_seed
    parent_dir="$(dirname "$ENV_FILE")"
    mkdir -p "$parent_dir"
    tmp_seed="$(mktemp "${parent_dir}/.local.env.seed.XXXXXX")"
    chmod 600 "$tmp_seed"
    cp "$ENV_EXAMPLE" "$tmp_seed"
    mv "$tmp_seed" "$ENV_FILE"
    chmod 600 "$ENV_FILE"
  fi

  local key env_var secret_id gen req status val
  while IFS=$'\t' read -r key env_var secret_id gen req; do
    [ -z "$key" ] && continue
    status="$(read_local_env_value "$ENV_FILE" "$env_var")"
    if [ "$status" = "PRESENT" ]; then
      echo "exists: ${key} (local env ${env_var})"
      existing=$((existing + 1))
      continue
    fi

    if [ "$gen" = "provided" ]; then
      val="${!env_var:-}"
      if [ -n "$val" ]; then
        if [ "$DRY" = "1" ]; then
          echo "dry-run: would write provided secret ${key} -> ${ENV_FILE}"
        else
          printf '%s' "$val" | write_local_env_key "$ENV_FILE" "$ENV_EXAMPLE" "$env_var"
          echo "created: ${key} (local env ${env_var})"
        fi
        unset val
        created=$((created + 1))
      elif [ "$req" = "1" ]; then
        missing_keys+=("$key")
        missing_vars+=("$env_var")
      else
        echo "optional-unset: ${key} (local env ${env_var})"
      fi
      continue
    fi

    if [ "$DRY" = "1" ]; then
      echo "dry-run: would generate ${gen} secret ${key} -> ${ENV_FILE}"
      created=$((created + 1))
      continue
    fi

    val="$(generate_secret_value "$gen")"
    printf '%s' "$val" | write_local_env_key "$ENV_FILE" "$ENV_EXAMPLE" "$env_var"
    unset val
    echo "created: ${key} (local env ${env_var})"
    created=$((created + 1))
  done <<< "$rows"

  if [ -f "$ENV_FILE" ] && [ "$DRY" = "0" ]; then
    chmod 600 "$ENV_FILE"
  fi

  if [ "${#missing_keys[@]}" -gt 0 ]; then
    local i
    for ((i = 0; i < ${#missing_keys[@]}; i++)); do
      printf 'error: missing required provided secret %s\n' "${missing_keys[$i]}" >&2
      printf 'set it with:\n  %s='\''<value>'\'' scripts/secrets/bootstrap.sh ENV=local\n' "${missing_vars[$i]}" >&2
    done
    exit 2
  fi

  echo "secrets bootstrap complete: env=local created=${created} existing=${existing}"
}

resolve_cloud_config() {
  if [ -z "$BACKEND_FILE" ]; then
    BACKEND_FILE="${REPO_ROOT}/deploy/terraform/envs/${TARGET_ENV}/backend.hcl"
  fi

  if [ -r "$BACKEND_FILE" ]; then
    local hcl_sa hcl_bucket
    hcl_sa="$(sed -nE 's/^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' "$BACKEND_FILE" | head -n1 || true)"
    hcl_bucket="$(sed -nE 's/^[[:space:]]*bucket[[:space:]]*=[[:space:]]*"([^"]+)".*/\1/p' "$BACKEND_FILE" | head -n1 || true)"
    if [ -z "$IMPERSONATE" ] && [ -n "$hcl_sa" ]; then
      IMPERSONATE="$hcl_sa"
    fi
    if [ -z "$PROJECT_ID" ] && [ -n "$hcl_sa" ]; then
      PROJECT_ID="$(sed -nE 's/^[^@]+@([^.]+)\.iam\.gserviceaccount\.com$/\1/p' <<< "$hcl_sa" || true)"
    fi
    if [ -z "$PROJECT_ID" ] && [[ "$hcl_bucket" == *-hugo-tfstate ]]; then
      PROJECT_ID="${hcl_bucket%-hugo-tfstate}"
    fi
  fi

  if [ -z "$PROJECT_ID" ] && command -v gcloud >/dev/null 2>&1; then
    PROJECT_ID="$(gcloud config get-value project 2>/dev/null || true)"
    [ "$PROJECT_ID" = "(unset)" ] && PROJECT_ID=""
  fi

  if [ -z "$PROJECT_ID" ]; then
    echo "error: GCP project is required for ENV=${TARGET_ENV} (pass PROJECT=<id>, set GCP_PROJECT, or run make cloud-init)" >&2
    exit 2
  fi
  if [[ ! "$PROJECT_ID" =~ ^[a-z0-9][a-z0-9.:-]{2,62}$ ]]; then
    echo "error: invalid GCP PROJECT '${PROJECT_ID}'" >&2
    exit 2
  fi
  if [ -n "$IMPERSONATE" ] && [ "$IMPERSONATE" != "none" ] && [[ ! "$IMPERSONATE" =~ ^[A-Za-z0-9._@-]+$ ]]; then
    echo "error: invalid IMPERSONATE_SA '${IMPERSONATE}'" >&2
    exit 2
  fi
}

run_cloud() {
  if [ "$DRY" = "0" ] && ! command -v gcloud >/dev/null 2>&1; then
    echo "error: gcloud CLI not found on PATH; install Google Cloud CLI and retry" >&2
    exit 1
  fi

  resolve_cloud_config

  local gcloud_base=()
  if [ -n "$IMPERSONATE" ] && [ "$IMPERSONATE" != "none" ]; then
    gcloud_base+=(--impersonate-service-account="$IMPERSONATE")
  fi

  local rows
  rows="$(load_manifest_rows)"

  local created=0 existing=0
  local missing_keys=()
  local missing_ids=()

  local key env_var secret_id gen req enabled_ver val
  while IFS=$'\t' read -r key env_var secret_id gen req; do
    [ -z "$key" ] && continue

    if [ "$DRY" = "1" ]; then
      echo "dry-run: ensure secret ${secret_id} (key=${key} generator=${gen}) in project ${PROJECT_ID}"
      continue
    fi

    # Step 1: Ensure secret shell exists in Secret Manager.
    : > "$ERR_FILE"
    if ! gcloud ${gcloud_base[@]+"${gcloud_base[@]}"} secrets describe "$secret_id" \
        --project="$PROJECT_ID" >/dev/null 2>"$ERR_FILE"; then
      local desc_err
      desc_err="$(cat "$ERR_FILE")"
      if is_auth_or_perm_error "$desc_err"; then
        printf 'error: failed to inspect secret %s in project %s\n' "$secret_id" "$PROJECT_ID" >&2
        redact_err "$desc_err" >&2
        exit 1
      fi
      : > "$ERR_FILE"
      if ! gcloud ${gcloud_base[@]+"${gcloud_base[@]}"} secrets create "$secret_id" \
          --project="$PROJECT_ID" \
          --replication-policy=automatic \
          --labels="managed-by=hugo-secrets,env=${TARGET_ENV}" >/dev/null 2>"$ERR_FILE"; then
        printf 'error: failed to create secret %s in project %s\n' "$secret_id" "$PROJECT_ID" >&2
        redact_err "$(cat "$ERR_FILE")" >&2
        exit 1
      fi
    fi

    # Step 2: Check whether an ENABLED version already exists (idempotency guard).
    : > "$OUT_FILE"
    : > "$ERR_FILE"
    if ! gcloud ${gcloud_base[@]+"${gcloud_base[@]}"} secrets versions list "$secret_id" \
        --project="$PROJECT_ID" \
        --filter="state=ENABLED" \
        --format="value(name)" \
        --limit=1 >"$OUT_FILE" 2>"$ERR_FILE"; then
      printf 'error: failed to list versions for secret %s in project %s\n' "$secret_id" "$PROJECT_ID" >&2
      redact_err "$(cat "$ERR_FILE")" >&2
      exit 1
    fi
    enabled_ver="$(tr -d '[:space:]' < "$OUT_FILE")"

    if [ -n "$enabled_ver" ]; then
      echo "exists: ${key} (${secret_id})"
      existing=$((existing + 1))
      continue
    fi

    # Step 3: Populate initial version only when 0 enabled versions exist.
    if [ "$gen" = "provided" ]; then
      val="${!env_var:-}"
      if [ -n "$val" ]; then
        : > "$ERR_FILE"
        if ! printf '%s' "$val" | gcloud ${gcloud_base[@]+"${gcloud_base[@]}"} secrets versions add "$secret_id" \
            --project="$PROJECT_ID" \
            --data-file=- >/dev/null 2>"$ERR_FILE"; then
          unset val
          printf 'error: failed to add version for secret %s in project %s\n' "$secret_id" "$PROJECT_ID" >&2
          redact_err "$(cat "$ERR_FILE")" >&2
          exit 1
        fi
        unset val
        echo "created: ${key} (${secret_id})"
        created=$((created + 1))
      elif [ "$req" = "1" ]; then
        missing_keys+=("$key")
        missing_ids+=("$secret_id")
      else
        echo "optional-unset: ${key} (${secret_id})"
      fi
      continue
    fi

    val="$(generate_secret_value "$gen")"
    : > "$ERR_FILE"
    if ! printf '%s' "$val" | gcloud ${gcloud_base[@]+"${gcloud_base[@]}"} secrets versions add "$secret_id" \
        --project="$PROJECT_ID" \
        --data-file=- >/dev/null 2>"$ERR_FILE"; then
      unset val
      printf 'error: failed to add version for secret %s in project %s\n' "$secret_id" "$PROJECT_ID" >&2
      redact_err "$(cat "$ERR_FILE")" >&2
      exit 1
    fi
    unset val
    echo "created: ${key} (${secret_id})"
    created=$((created + 1))
  done <<< "$rows"

  if [ "${#missing_keys[@]}" -gt 0 ]; then
    local imp_flag=""
    if [ -n "$IMPERSONATE" ] && [ "$IMPERSONATE" != "none" ]; then
      imp_flag=" --impersonate-service-account=${IMPERSONATE}"
    fi
    local i
    for ((i = 0; i < ${#missing_keys[@]}; i++)); do
      printf 'error: missing required provided secret %s (Secret Manager secret: %s)\n' \
        "${missing_keys[$i]}" "${missing_ids[$i]}" >&2
      printf "set it with:\n  printf '%%s' '<value>' | gcloud secrets versions add %s --project=%s%s --data-file=-\n" \
        "${missing_ids[$i]}" "$PROJECT_ID" "$imp_flag" >&2
    done
    exit 2
  fi

  echo "secrets bootstrap complete: env=${TARGET_ENV} project=${PROJECT_ID} created=${created} existing=${existing}"
}

if [ "$TARGET_ENV" = "local" ]; then
  run_local
else
  run_cloud
fi
