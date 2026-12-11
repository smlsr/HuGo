#!/usr/bin/env bash
# Idempotently ensures the Bifrost bootstrap admin key and `local-dev` virtual key
# exist and writes them to config/local.env without printing secret values.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
ENV_FILE="${HUGO_ENV_FILE:-$REPO_ROOT/config/local.env}"
PROJECT="${COMPOSE_PROJECT_NAME:-}"
SERVICE="${BIFROST_SERVICE:-hugo-bifrost}"
VK_NAME="${BIFROST_VK_NAME:-local-dev}"
BOOTSTRAP_TIMEOUT="${BIFROST_BOOTSTRAP_TIMEOUT:-60}"
BIFROST_API_URL="${BIFROST_API_URL:-}"
PRE_UP_ONLY=0

if [ "${HUGO_STACK_PHASE:-}" = "pre-up" ]; then
  PRE_UP_ONLY=1
fi

while [ "$#" -gt 0 ]; do
  case "$1" in
    --pre-up)
      PRE_UP_ONLY=1
      shift
      ;;
    --post-up)
      PRE_UP_ONLY=0
      shift
      ;;
    *)
      echo "ERROR: unknown argument: $1 (supported: --pre-up, --post-up)" >&2
      exit 2
      ;;
  esac
done

gen_hex32() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import secrets; print(secrets.token_hex(32))'
  else
    od -An -N32 -tx1 /dev/urandom | tr -d ' \n'
    printf '\n'
  fi
}

read_env_value() {
  local file="$1"
  local key="$2"
  if [ ! -f "$file" ]; then
    return 0
  fi
  awk -F= -v k="$key" '$1 == k { sub(/^[^=]*=/, ""); print; exit }' "$file"
}

# Atomically sets KEY=VALUE in ENV_FILE only if missing or changed.
# Returns 0 if modified, 10 if unchanged.
upsert_env_value() {
  local file="$1"
  local key="$2"
  local val="$3"

  local cur
  cur="$(read_env_value "$file" "$key")"
  if [ "$cur" = "$val" ] && grep -Eq "^${key}=" "$file" 2>/dev/null; then
    return 10
  fi

  local dir tmp
  dir="$(dirname "$file")"
  mkdir -p "$dir"
  tmp="$(mktemp "$dir/.local.env.XXXXXX")"
  chmod 600 "$tmp"

  if [ -f "$file" ]; then
    python3 - "$file" "$tmp" "$key" "$val" <<'PY'
import sys
src, dst, key, val = sys.argv[1:5]
prefix = key + "="
found = False
with open(src, "r", encoding="utf-8") as fin:
    lines = fin.readlines()
out = []
for line in lines:
    if line.startswith(prefix) and not found:
        out.append(f"{key}={val}\n")
        found = True
    else:
        out.append(line)
if not found:
    if out and not out[-1].endswith("\n"):
        out[-1] = out[-1] + "\n"
    out.append(f"{key}={val}\n")
with open(dst, "w", encoding="utf-8") as fout:
    fout.writelines(out)
PY
  else
    printf '%s=%s\n' "$key" "$val" >"$tmp"
  fi

  chmod 600 "$tmp"
  mv "$tmp" "$file"
  return 0
}

# 1. Ensure config/local.env exists and has a valid BIFROST_ADMIN_KEY.
if [ ! -f "$ENV_FILE" ]; then
  if [ -f "$REPO_ROOT/deploy/compose/core/preflight.sh" ] && [ -f "$REPO_ROOT/config/local.env.example" ] && [ "$ENV_FILE" = "$REPO_ROOT/config/local.env" ]; then
    bash "$REPO_ROOT/deploy/compose/core/preflight.sh" ensure-env "$REPO_ROOT"
  else
    mkdir -p "$(dirname "$ENV_FILE")"
    touch "$ENV_FILE"
    chmod 600 "$ENV_FILE"
  fi
fi

if [ -z "$PROJECT" ]; then
  PROJECT="$(read_env_value "$ENV_FILE" "COMPOSE_PROJECT_NAME")"
  PROJECT="${PROJECT:-hugo}"
fi

env_admin_key="${BIFROST_ADMIN_KEY:-}"
if [ -n "$env_admin_key" ] && [ "$env_admin_key" != "__GENERATE_HEX32__" ]; then
  admin_key="$env_admin_key"
else
  admin_key="$(read_env_value "$ENV_FILE" "BIFROST_ADMIN_KEY")"
  if [ -z "$admin_key" ] || [ "$admin_key" = "__GENERATE_HEX32__" ]; then
    admin_key="$(gen_hex32)"
    upsert_env_value "$ENV_FILE" "BIFROST_ADMIN_KEY" "$admin_key" || true
  fi
fi

if [ "$PRE_UP_ONLY" -eq 1 ]; then
  exit 0
fi

# 2. Locate Bifrost transport (direct BIFROST_API_URL override or internal Compose container).
BIFROST_CID=""
if [ -z "$BIFROST_API_URL" ]; then
  BIFROST_CID="$(docker ps \
    --filter "label=com.docker.compose.project=${PROJECT}" \
    --filter "label=com.docker.compose.service=${SERVICE}" \
    --filter "status=running" \
    -q | head -n1 || true)"
  if [ -z "$BIFROST_CID" ]; then
    echo "ERROR: running ${SERVICE} container not found in compose project '${PROJECT}'; run 'make up' first" >&2
    exit 1
  fi
fi

curl_cfg_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g'
}

# Sends an authenticated request to Bifrost without placing credentials on argv.
bifrost_request() {
  local method="$1"
  local path="$2"
  local body="${3:-}"
  local out_file="$4"
  local base="${BIFROST_API_URL:-http://127.0.0.1:8080}"
  local url="${base%/}${path}"
  local escaped_key
  escaped_key="$(curl_cfg_escape "$admin_key")"
  local curl_args=(-sS --max-time 10 -X "$method" -K -)

  if [ -n "$body" ]; then
    curl_args+=(-H 'Content-Type: application/json' --data-binary "$body")
  fi

  local code=""
  if [ -n "$BIFROST_API_URL" ]; then
    code="$(printf 'user = "admin:%s"\n' "$escaped_key" | curl "${curl_args[@]}" -w '%{http_code}' -o "$out_file" "$url" 2>/dev/null || true)"
  else
    # Inside the container write response to stdout and status code on final line.
    local raw
    raw="$(printf 'user = "admin:%s"\n' "$escaped_key" | docker exec -i "$BIFROST_CID" curl "${curl_args[@]}" -w '\n%{http_code}' "$url" 2>/dev/null || true)"
    code="$(printf '%s\n' "$raw" | tail -n1)"
    printf '%s\n' "$raw" | sed '$d' >"$out_file"
  fi

  if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
    code="000"
  fi
  printf '%s' "$code"
}

bifrost_health_code() {
  local base="${BIFROST_API_URL:-http://127.0.0.1:8080}"
  local url="${base%/}/healthz"
  local code=""
  if [ -n "$BIFROST_API_URL" ]; then
    code="$(curl -sS --max-time 3 -o /dev/null -w '%{http_code}' "$url" 2>/dev/null || true)"
  else
    code="$(docker exec "$BIFROST_CID" curl -sS --max-time 3 -o /dev/null -w '%{http_code}' "$url" 2>/dev/null || true)"
  fi
  if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
    code="000"
  fi
  printf '%s' "$code"
}

# 3. Wait until hugo-bifrost /healthz reports 200 (meaning both shim and upstream Bifrost are up).
deadline=$(( $(date +%s) + BOOTSTRAP_TIMEOUT ))
while true; do
  if [ "$(bifrost_health_code)" = "200" ]; then
    break
  fi
  if [ "$(date +%s)" -ge "$deadline" ]; then
    echo "ERROR: timed out waiting for ${SERVICE} /healthz to return 200" >&2
    exit 1
  fi
  sleep 1
done

# 4. Query existing virtual keys and idempotently create/verify `local-dev`.
resp_file="$(mktemp)"
trap 'rm -f "$resp_file"' EXIT

code="$(bifrost_request "GET" "/api/governance/virtual-keys" "" "$resp_file")"
if [ "$code" != "200" ]; then
  echo "ERROR: GET /api/governance/virtual-keys returned HTTP ${code} (check BIFROST_ADMIN_KEY and hugo-bifrost logs)" >&2
  exit 1
fi

existing_info="$(python3 - "$resp_file" "$VK_NAME" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)
target = sys.argv[2]
for vk in data.get("virtual_keys") or []:
    if vk.get("name") == target:
        print(vk.get("id", ""))
        print(vk.get("value", ""))
        print("1" if vk.get("is_active") else "0")
        print("1" if vk.get("allow_all_providers") else "0")
        sys.exit(0)
PY
)"

vk_id=""
vk_value=""
vk_active=""
vk_allow_all=""
if [ -n "$existing_info" ]; then
  {
    IFS= read -r vk_id
    IFS= read -r vk_value
    IFS= read -r vk_active
    IFS= read -r vk_allow_all
  } <<<"$existing_info"
fi

if [ -z "$vk_id" ]; then
  create_payload="$(python3 - "$VK_NAME" <<'PY'
import json, sys
print(json.dumps({
    "name": sys.argv[1],
    "description": "Local development virtual key (HUGO bootstrap)",
    "is_active": True,
    "allow_all_providers": True,
}))
PY
)"
  code="$(bifrost_request "POST" "/api/governance/virtual-keys" "$create_payload" "$resp_file")"
  if [ "$code" != "200" ] && [ "$code" != "201" ]; then
    echo "ERROR: POST /api/governance/virtual-keys returned HTTP ${code}" >&2
    exit 1
  fi
  vk_value="$(python3 - "$resp_file" <<'PY'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)
vk = data.get("virtual_key") or data
print(vk.get("value", ""))
PY
)"
elif [ "$vk_active" != "1" ] || [ "$vk_allow_all" != "1" ]; then
  update_payload="$(python3 - "$VK_NAME" <<'PY'
import json, sys
print(json.dumps({
    "name": sys.argv[1],
    "description": "Local development virtual key (HUGO bootstrap)",
    "is_active": True,
    "allow_all_providers": True,
}))
PY
)"
  code="$(bifrost_request "PUT" "/api/governance/virtual-keys/${vk_id}" "$update_payload" "$resp_file")"
  if [ "$code" != "200" ]; then
    echo "ERROR: PUT /api/governance/virtual-keys/${vk_id} returned HTTP ${code}" >&2
    exit 1
  fi
fi

if [ -z "$vk_value" ]; then
  echo "ERROR: failed to obtain virtual key value for '${VK_NAME}'" >&2
  exit 1
fi

# 5. Write BIFROST_LOCAL_DEV_VK to config/local.env without modifying the file if already up to date.
rc=0
upsert_env_value "$ENV_FILE" "BIFROST_LOCAL_DEV_VK" "$vk_value" || rc=$?
if [ "$rc" -eq 10 ]; then
  echo "bifrost bootstrap: '${VK_NAME}' virtual key verified (config/local.env unchanged)"
elif [ "$rc" -eq 0 ]; then
  echo "bifrost bootstrap: '${VK_NAME}' virtual key written to config/local.env"
else
  exit "$rc"
fi
