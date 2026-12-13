#!/usr/bin/env bash
# Gate G-API runner (G-API): fails if any OpenAPI operation remains x-status: planned,
# runs every contract case in tests/plan/cases/api/ on the seeded stack through ingress,
# runs the Casbin policy matrix test, and writes gates/G-API.json.
#
# Usage:
#   bash scripts/gates/gapi.sh [--dry-run] [--out <gates/G-API.json>]
#                              [--base-url <url>] [--env <local|ci|dev|...>]
#                              [--spec <api/openapi/hugo.v1.yaml>]
#                              [--cases-dir <tests/plan/cases/api>]
#                              [--users-file <fixtures/data/idp/users.yaml>]
#                              [--matrix-pkg <./internal/authz/matrix/...>]
#                              [--timeout <15s>] [--insecure|--no-insecure]
#                              [--log-json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
TEST_SCRIPT="${SCRIPT_DIR}/gapi/gapi_test.sh"
BUILDINFO_SCRIPT="${REPO_ROOT}/scripts/buildinfo.sh"

CALLER_PWD="$PWD"
DRY_RUN=0
OUT_PATH="${GAPI_OUT:-${REPO_ROOT}/gates/G-API.json}"
BASE_URL="${GAPI_BASE_URL:-${HUGO_BASE_URL:-}}"
ENV_NAME="${HUGO_ENV:-${ENV:-local}}"
SPEC_PATH="${GAPI_SPEC:-${REPO_ROOT}/api/openapi/hugo.v1.yaml}"
CASES_DIR="${GAPI_CASES_DIR:-${REPO_ROOT}/tests/plan/cases/api}"
USERS_FILE="${GAPI_USERS_FILE:-${REPO_ROOT}/fixtures/data/idp/users.yaml}"
WORK_DIR="${GAPI_WORK_DIR:-}"
MATRIX_PKG="${GAPI_MATRIX_PKG:-./internal/authz/matrix/...}"
TIMEOUT_VAL="${GAPI_TIMEOUT:-15s}"
INSECURE_VAL=""
LOG_JSON="${GAPI_LOG_JSON:-0}"
MAKE_BIN="${GAPI_MAKE_BIN:-make}"
GO_BIN="${GAPI_GO_BIN:-${GO:-go}}"
GAPI_BIN="${GAPI_BIN:-}"

usage() {
  sed -n '2,14p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

resolve_caller_path() {
  local raw="$1"
  case "$raw" in
    ""|/*) printf '%s' "$raw" ;;
    *) printf '%s/%s' "$CALLER_PWD" "$raw" ;;
  esac
}

resolve_caller_bin() {
  local raw="$1"
  case "$raw" in
    ""|/*) printf '%s' "$raw" ;;
    */*) printf '%s/%s' "$CALLER_PWD" "$raw" ;;
    *) printf '%s' "$raw" ;;
  esac
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --out)
      [ $# -ge 2 ] || { echo "gapi.sh: --out requires a path" >&2; exit 2; }
      OUT_PATH="$2"
      shift 2
      ;;
    --out=*)
      OUT_PATH="${1#--out=}"
      shift
      ;;
    --base-url)
      [ $# -ge 2 ] || { echo "gapi.sh: --base-url requires a URL" >&2; exit 2; }
      BASE_URL="$2"
      shift 2
      ;;
    --base-url=*)
      BASE_URL="${1#--base-url=}"
      shift
      ;;
    --env)
      [ $# -ge 2 ] || { echo "gapi.sh: --env requires a value" >&2; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --spec)
      [ $# -ge 2 ] || { echo "gapi.sh: --spec requires a path" >&2; exit 2; }
      SPEC_PATH="$2"
      shift 2
      ;;
    --spec=*)
      SPEC_PATH="${1#--spec=}"
      shift
      ;;
    --cases-dir)
      [ $# -ge 2 ] || { echo "gapi.sh: --cases-dir requires a directory" >&2; exit 2; }
      CASES_DIR="$2"
      shift 2
      ;;
    --cases-dir=*)
      CASES_DIR="${1#--cases-dir=}"
      shift
      ;;
    --users-file)
      [ $# -ge 2 ] || { echo "gapi.sh: --users-file requires a path" >&2; exit 2; }
      USERS_FILE="$2"
      shift 2
      ;;
    --users-file=*)
      USERS_FILE="${1#--users-file=}"
      shift
      ;;
    --work-dir)
      [ $# -ge 2 ] || { echo "gapi.sh: --work-dir requires a path" >&2; exit 2; }
      WORK_DIR="$2"
      shift 2
      ;;
    --work-dir=*)
      WORK_DIR="${1#--work-dir=}"
      shift
      ;;
    --matrix-pkg)
      [ $# -ge 2 ] || { echo "gapi.sh: --matrix-pkg requires a Go package pattern" >&2; exit 2; }
      MATRIX_PKG="$2"
      shift 2
      ;;
    --matrix-pkg=*)
      MATRIX_PKG="${1#--matrix-pkg=}"
      shift
      ;;
    --timeout)
      [ $# -ge 2 ] || { echo "gapi.sh: --timeout requires a Go duration" >&2; exit 2; }
      TIMEOUT_VAL="$2"
      shift 2
      ;;
    --timeout=*)
      TIMEOUT_VAL="${1#--timeout=}"
      shift
      ;;
    --insecure)
      INSECURE_VAL="true"
      shift
      ;;
    --no-insecure)
      INSECURE_VAL="false"
      shift
      ;;
    --log-json)
      LOG_JSON=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'gapi.sh: unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ "$DRY_RUN" -eq 1 ]; then
  exec bash "$TEST_SCRIPT"
fi

# Normalize caller-relative paths and binary overrides before changing cwd.
OUT_PATH="$(resolve_caller_path "$OUT_PATH")"
SPEC_PATH="$(resolve_caller_path "$SPEC_PATH")"
CASES_DIR="$(resolve_caller_path "$CASES_DIR")"
USERS_FILE="$(resolve_caller_path "$USERS_FILE")"
WORK_DIR="$(resolve_caller_path "$WORK_DIR")"
MAKE_BIN="$(resolve_caller_bin "$MAKE_BIN")"
GO_BIN="$(resolve_caller_bin "$GO_BIN")"
GAPI_BIN="$(resolve_caller_bin "$GAPI_BIN")"

read_env_file_key() {
  local env_file="$1"
  local target_key="$2"
  [ -f "$env_file" ] || return 1
  python3 - "$env_file" "$target_key" <<'PY'
import sys

env_path, target_key = sys.argv[1], sys.argv[2]

def is_placeholder(val: str) -> bool:
    return val.startswith("__GENERATE") and val.endswith("__")

def parse_env_value(raw: str):
    has_leading_space = len(raw) > 0 and raw[0] in (" ", "\t")
    raw = raw.strip()
    if raw == "":
        return ""
    if has_leading_space and raw.startswith("#"):
        return ""
    if raw[0] == "'":
        end = raw.find("'", 1)
        if end < 0:
            return None
        trailing = raw[end + 1:].strip()
        if trailing != "" and not trailing.startswith("#"):
            return None
        return raw[1:end]
    if raw[0] == '"':
        out = []
        escaped = False
        for i in range(1, len(raw)):
            c = raw[i]
            if escaped:
                out.append({"n": "\n", "r": "\r", "t": "\t", "\\": "\\", '"': '"'}.get(c, "\\" + c))
                escaped = False
                continue
            if c == "\\":
                escaped = True
                continue
            if c == '"':
                trailing = raw[i + 1:].strip()
                if trailing != "" and not trailing.startswith("#"):
                    return None
                return "".join(out)
            out.append(c)
        return None
    for i in range(1, len(raw)):
        if raw[i] == "#" and raw[i - 1] in (" ", "\t"):
            return raw[:i].strip()
    return raw

values = {}
with open(env_path, "r", encoding="utf-8-sig", errors="replace") as fh:
    for raw_line in fh:
        line = raw_line.strip()
        if line == "" or line.startswith("#"):
            continue
        if line.startswith("export ") or line.startswith("export\t"):
            line = line[6:].strip()
        if "=" not in line:
            continue
        key, raw_val = line.split("=", 1)
        key = key.strip()
        if not key:
            continue
        val = parse_env_value(raw_val)
        if val is None:
            continue
        if val == "" or is_placeholder(val):
            values.pop(key, None)
            continue
        values[key] = val

result = values.get(target_key, "")
if result:
    sys.stdout.write(result)
    sys.exit(0)
sys.exit(1)
PY
}

# Resolve default BASE_URL after --env and --work-dir are parsed:
# --base-url > GAPI_BASE_URL > HUGO_BASE_URL > config/<env>.env > default.
if [ -z "$BASE_URL" ]; then
  if [[ "$ENV_NAME" =~ ^[A-Za-z0-9._-]+$ ]] && [ -n "$WORK_DIR" ] && val="$(read_env_file_key "${WORK_DIR}/config/${ENV_NAME}.env" "HUGO_BASE_URL")"; then
    BASE_URL="$val"
  elif [[ "$ENV_NAME" =~ ^[A-Za-z0-9._-]+$ ]] && val="$(read_env_file_key "${REPO_ROOT}/config/${ENV_NAME}.env" "HUGO_BASE_URL")"; then
    BASE_URL="$val"
  else
    BASE_URL="https://hugo.localtest.me"
  fi
fi

cd "$REPO_ROOT"

# Prevent caller make/git environment variables from leaking into child commands.
unset MAKEFLAGS MAKEOVERRIDES MFLAGS GNUMAKEFLAGS
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR

VERSION_VAL=""
if version_out="$("$MAKE_BIN" --no-print-directory version 2>/dev/null)"; then
  VERSION_VAL="$(printf '%s' "$version_out" | tr -d '[:space:]')"
fi
if [ -z "$VERSION_VAL" ]; then
  VERSION_VAL="make-version-failed"
fi

COMMIT_VAL=""
LDFLAGS=""
if [ -f "$BUILDINFO_SCRIPT" ]; then
  while IFS='=' read -r k v; do
    case "$k" in
      COMMIT_HASH) COMMIT_VAL="$v" ;;
    esac
  done < <(bash "$BUILDINFO_SCRIPT" --env)
  LDFLAGS="$(bash "$BUILDINFO_SCRIPT" --ldflags)"
fi

args=(
  --repo-root "$REPO_ROOT"
  --base-url "$BASE_URL"
  --env "$ENV_NAME"
  --spec "$SPEC_PATH"
  --cases-dir "$CASES_DIR"
  --users-file "$USERS_FILE"
  --out "$OUT_PATH"
  --matrix-pkg "$MATRIX_PKG"
  --go-bin "$GO_BIN"
  --timeout "$TIMEOUT_VAL"
)

if [ -n "$VERSION_VAL" ]; then
  args+=(--version "$VERSION_VAL")
fi
if [ -n "$COMMIT_VAL" ]; then
  args+=(--commit "$COMMIT_VAL")
fi
if [ -n "$WORK_DIR" ]; then
  args+=(--work-dir "$WORK_DIR")
fi
if [ -n "$INSECURE_VAL" ]; then
  args+=(--insecure "$INSECURE_VAL")
fi
if [ "$LOG_JSON" = "1" ]; then
  args+=(--log-json)
fi

if [ -n "$GAPI_BIN" ]; then
  exec "$GAPI_BIN" "${args[@]}"
fi

if [ -n "$LDFLAGS" ]; then
  exec "$GO_BIN" run -ldflags "$LDFLAGS" ./scripts/gates/gapi "${args[@]}"
fi
exec "$GO_BIN" run ./scripts/gates/gapi "${args[@]}"
