#!/usr/bin/env bash
# Print local Compose stack login URL and seeded persona credentials (CR-026).
#
# Usage:
#   scripts/stack/creds.sh [--env-file <path>]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

ENV_FILE="${STACK_ENV_FILE:-${REPO_ROOT}/config/local.env}"
ENV_EXAMPLE="${REPO_ROOT}/config/local.env.example"

usage() {
  cat >&2 <<'EOF'
usage: scripts/stack/creds.sh [--env-file <path>]
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env-file)
      [ $# -ge 2 ] || { echo "error: --env-file requires a value" >&2; usage; exit 2; }
      ENV_FILE="$2"
      shift 2
      ;;
    --env-file=*)
      ENV_FILE="${1#*=}"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage
      exit 2
      ;;
  esac
done

read_env_key() {
  local file="$1"
  local key="$2"
  [ -r "$file" ] || return 0
  python3 - "$file" "$key" <<'PY'
import sys
path, target = sys.argv[1], sys.argv[2]
val = ""
with open(path, "r", encoding="utf-8") as fh:
    for raw in fh:
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        if k.strip() == target:
            v = v.strip()
            if len(v) >= 2 and v[0] == v[-1] and v[0] in ("'", '"'):
                v = v[1:-1]
            val = v
print(val, end="")
PY
}

src_file="$ENV_FILE"
if [ ! -r "$src_file" ] && [ -r "$ENV_EXAMPLE" ]; then
  src_file="$ENV_EXAMPLE"
fi

base_url="${HUGO_BASE_URL:-}"
if [ -z "$base_url" ]; then
  base_url="$(read_env_key "$src_file" "HUGO_BASE_URL")"
fi
base_url="${base_url:-https://hugo.localtest.me}"
base_url="${base_url%/}"

seed_password="${HUGO_SEED_PASSWORD:-}"
if [ -z "$seed_password" ]; then
  seed_password="$(read_env_key "$src_file" "HUGO_SEED_PASSWORD")"
fi
seed_password="${seed_password:-HugoLocalDev!2026}"

cat <<EOF
HuGo Local Stack Credentials (make up && make seed)
  Login URL : ${base_url}/login
  Password  : ${seed_password}

Seeded Personas (284-password-credentials.yaml):
  - owner@acme.test          (username: owner,          role: Acme owner)
  - admin@acme.test          (username: acme-admin,     role: Acme admin)
  - member@acme.test         (username: member,         role: Acme member)
  - platform-admin@hugo.test (username: platform-admin, role: Platform Admin / operator)

Override local password before seeding with: HUGO_SEED_PASSWORD='<password>' make seed
EOF
