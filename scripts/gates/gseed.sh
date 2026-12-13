#!/usr/bin/env bash
# Gate G-SEED: demo loads and every persona signs in.
#
# Live mode:
#   1. Validates 5-part `make version`
#   2. Runs `make up` and `make seed -- --reset`
#   3. Runs `scripts/gates/seed_coverage.py` (tables, roles, screens, personas)
#   4. Signs in all 11 canonical personas via fake IdP SSO through ingress
#   5. Verifies `GET /` (200) and `GET /api/v1/bots` as owner@acme.test shows
#      the 4 seeded Acme bots (atlas, scout, ledger, relay)
#   6. Atomically writes `gates/G-SEED.json` compatible with `scripts/release/cut.sh`
#
# Dry-run mode (`--dry-run`):
#   Runs offline from a clean checkout without Docker and without creating or
#   mutating `gates/G-SEED.json`: validates shell/Python syntax, runs
#   `scripts/gates/seed_coverage.py`, and executes the AC1..AC4 test suite under
#   `scripts/gates/gseed/`.
set -euo pipefail

CALLER_PWD="$(pwd)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
HELPER_PY="${SCRIPT_DIR}/gseed/gate.py"
COVERAGE_PY="${SCRIPT_DIR}/seed_coverage.py"
TEST_SCRIPT="${SCRIPT_DIR}/gseed/gseed_test.sh"

# Scrub Make recursion variables so nested `make` invocations behave cleanly.
unset MAKEFLAGS MAKEOVERRIDES MFLAGS GNUMAKEFLAGS || true
export PYTHONDONTWRITEBYTECODE=1

MAKE_BIN="${GSEED_MAKE_BIN:-make}"
PYTHON_BIN="${GSEED_PYTHON_BIN:-python3}"

DRY_RUN=0
SKIP_UP=0
SKIP_SEED=0
BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
RETURN_TO=""
OUT_PATH="${GSEED_OUT:-}"
TARGET_REPO_ROOT=""
EXCLUSIONS_PATH="${GSEED_EXCLUSIONS:-}"
TIMEOUT="${GSEED_TIMEOUT:-15}"
INSECURE_MODE="auto"

usage() {
  cat <<'EOF'
Usage: scripts/gates/gseed.sh [options]

Options:
  --dry-run            Run offline coverage + AC1..AC4 tests without Docker or mutating gates/G-SEED.json
  --out <path>         Output JSON evidence path (default: gates/G-SEED.json)
  --base-url <url>     Ingress base URL (default: https://hugo.localtest.me)
  --return-to <url>    Override SSO return_to callback URL (default: <base-url>/api/v1/auth/sso/callback)
  --repo-root <path>   Override target repository root for specs/migrations/manifests
  --exclusions <path>  Override seed coverage exclusions YAML path
  --skip-up            Skip `make up` (stack already running)
  --skip-seed          Skip `make seed -- --reset` (database already seeded)
  --insecure           Allow self-signed TLS certificates (default for *.localtest.me / localhost / 127.0.0.1)
  --no-insecure        Enforce strict TLS certificate verification
  --timeout <sec>      Per-HTTP-request timeout in seconds (default: 15)
  -h, --help           Show this help
EOF
}

resolve_caller_path() {
  local raw="$1"
  if [ -z "$raw" ]; then
    printf ''
    return 0
  fi
  if [[ "$raw" = /* ]]; then
    printf '%s\n' "$raw"
  else
    printf '%s/%s\n' "$CALLER_PWD" "$raw"
  fi
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --out)
      OUT_PATH="${2:?--out requires a path}"
      shift 2
      ;;
    --base-url)
      BASE_URL="${2:?--base-url requires a URL}"
      shift 2
      ;;
    --return-to)
      RETURN_TO="${2:?--return-to requires a URL}"
      shift 2
      ;;
    --repo-root)
      TARGET_REPO_ROOT="${2:?--repo-root requires a path}"
      shift 2
      ;;
    --exclusions)
      EXCLUSIONS_PATH="${2:?--exclusions requires a path}"
      shift 2
      ;;
    --skip-up)
      SKIP_UP=1
      shift
      ;;
    --skip-seed)
      SKIP_SEED=1
      shift
      ;;
    --insecure)
      INSECURE_MODE="1"
      shift
      ;;
    --no-insecure)
      INSECURE_MODE="0"
      shift
      ;;
    --timeout)
      TIMEOUT="${2:?--timeout requires seconds}"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'gseed.sh: unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ -n "$TARGET_REPO_ROOT" ]; then
  TARGET_REPO_ROOT="$(resolve_caller_path "$TARGET_REPO_ROOT")"
else
  TARGET_REPO_ROOT="$REPO_ROOT"
fi

if [ -n "$EXCLUSIONS_PATH" ]; then
  EXCLUSIONS_PATH="$(resolve_caller_path "$EXCLUSIONS_PATH")"
fi

if [ -n "$OUT_PATH" ]; then
  OUT_PATH="$(resolve_caller_path "$OUT_PATH")"
else
  OUT_PATH="${TARGET_REPO_ROOT}/gates/G-SEED.json"
fi

BASE_URL="${BASE_URL%/}"

if [ "$DRY_RUN" -eq 1 ]; then
  cd "$REPO_ROOT"
  bash -n "${SCRIPT_DIR}/gseed.sh" "$TEST_SCRIPT"
  "$PYTHON_BIN" -B -c '
import ast, pathlib, sys
for p in sys.argv[1:]:
    ast.parse(pathlib.Path(p).read_text(encoding="utf-8"), filename=p)
' "$COVERAGE_PY" "$HELPER_PY" "${SCRIPT_DIR}/gseed/test_seed_coverage.py"
  COV_ARGS=(--repo-root "$TARGET_REPO_ROOT")
  if [ -n "$EXCLUSIONS_PATH" ]; then
    COV_ARGS+=(--exclusions "$EXCLUSIONS_PATH")
  fi
  "$PYTHON_BIN" -B "$COVERAGE_PY" "${COV_ARGS[@]}"
  GSEED_IN_DRY_RUN=1 bash "$TEST_SCRIPT"
  exit 0
fi

# Determine TLS verification mode for live HTTPS requests.
INSECURE_FLAG=()
if [ "$INSECURE_MODE" = "1" ]; then
  INSECURE_FLAG=(--insecure)
elif [ "$INSECURE_MODE" = "auto" ]; then
  case "$BASE_URL" in
    https://*.localtest.me|https://*.localtest.me:*|https://localhost|https://localhost:*|https://127.0.0.1|https://127.0.0.1:*)
      INSECURE_FLAG=(--insecure)
      ;;
  esac
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-gseed.XXXXXX")"
chmod 700 "$WORK_DIR"
STEPS_DIR="${WORK_DIR}/steps"
mkdir -p "$STEPS_DIR"
cleanup() {
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT INT TERM

cd "$TARGET_REPO_ROOT"

now_ms() {
  "$PYTHON_BIN" -c 'import time; print(int(time.time() * 1000))'
}

run_step() {
  local name="$1"
  shift
  local start_ms end_ms dur_ms rc
  local out_file="${WORK_DIR}/${name}.stdout"
  local err_file="${WORK_DIR}/${name}.stderr"
  start_ms="$(now_ms)"
  set +e
  "$@" >"$out_file" 2>"$err_file"
  rc=$?
  set -e
  end_ms="$(now_ms)"
  dur_ms=$((end_ms - start_ms))
  "$PYTHON_BIN" "$HELPER_PY" record-step \
    --name "$name" \
    --exit-code "$rc" \
    --duration-ms "$dur_ms" \
    --stdout-file "$out_file" \
    --stderr-file "$err_file" \
    --out "${STEPS_DIR}/${name}.json"
  return "$rc"
}

record_skipped_step() {
  local name="$1"
  local detail="$2"
  "$PYTHON_BIN" "$HELPER_PY" record-step \
    --name "$name" \
    --exit-code 0 \
    --duration-ms 0 \
    --skipped \
    --detail "$detail" \
    --out "${STEPS_DIR}/${name}.json"
}

# 1. Validate 5-part version
VERSION_OK=0
BUILD_VERSION=""
if run_step "version" "$MAKE_BIN" --no-print-directory version; then
  BUILD_VERSION="$(tr -d '\r' <"${WORK_DIR}/version.stdout" | awk 'NF{gsub(/^[ \t]+|[ \t]+$/, ""); line=$0} END{print line}')"
  if [[ "$BUILD_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
    VERSION_OK=1
  else
    "$PYTHON_BIN" "$HELPER_PY" record-step \
      --name "version" \
      --exit-code 1 \
      --detail "make version did not return a 5-part version: ${BUILD_VERSION}" \
      --out "${STEPS_DIR}/version.json"
  fi
fi

# 2. Bring up local stack
UP_OK=1
if [ "$SKIP_UP" -eq 1 ]; then
  record_skipped_step "up" "skipped via --skip-up"
elif [ "$VERSION_OK" -eq 0 ]; then
  "$PYTHON_BIN" "$HELPER_PY" record-step \
    --name "up" \
    --exit-code 1 \
    --detail "skipped because make version failed" \
    --out "${STEPS_DIR}/up.json"
  UP_OK=0
else
  if ! run_step "up" "$MAKE_BIN" up; then
    UP_OK=0
  fi
fi

# 3. Reset & reload seed manifests
SEED_OK=1
if [ "$SKIP_SEED" -eq 1 ]; then
  record_skipped_step "seed" "skipped via --skip-seed"
elif [ "$UP_OK" -eq 0 ]; then
  "$PYTHON_BIN" "$HELPER_PY" record-step \
    --name "seed" \
    --exit-code 1 \
    --detail "skipped because upstream step failed" \
    --out "${STEPS_DIR}/seed.json"
  SEED_OK=0
else
  if ! run_step "seed" "$MAKE_BIN" seed -- --reset; then
    SEED_OK=0
  fi
fi

# 4. Seed coverage check (always runs so evidence reports every uncovered table/role/screen)
COVERAGE_JSON="${WORK_DIR}/coverage.json"
COV_CMD=("$PYTHON_BIN" "$COVERAGE_PY" --repo-root "$TARGET_REPO_ROOT" --out "$COVERAGE_JSON" --quiet)
if [ -n "$EXCLUSIONS_PATH" ]; then
  COV_CMD+=(--exclusions "$EXCLUSIONS_PATH")
fi
set +e
"${COV_CMD[@]}" >/dev/null 2>&1
set -e

# 5. Live fake IdP SSO login for all 11 personas + 4-bot check for owner@acme.test
LIVE_JSON="${WORK_DIR}/live.json"
LIVE_ARG=()
if [ "$UP_OK" -eq 1 ] && [ "$SEED_OK" -eq 1 ]; then
  LIVE_CMD=(
    "$PYTHON_BIN" "$HELPER_PY" run-live
    --repo-root "$TARGET_REPO_ROOT"
    --base-url "$BASE_URL"
    --version "$BUILD_VERSION"
    --timeout "$TIMEOUT"
    --out "$LIVE_JSON"
  )
  if [ -n "$RETURN_TO" ]; then
    LIVE_CMD+=(--return-to "$RETURN_TO")
  fi
  if [ "${#INSECURE_FLAG[@]}" -gt 0 ]; then
    LIVE_CMD+=("${INSECURE_FLAG[@]}")
  fi
  set +e
  "${LIVE_CMD[@]}"
  set -e
  LIVE_ARG=(--live-json "$LIVE_JSON")
fi

# 6. Assemble atomic gates/G-SEED.json and exit 0 iff all checks pass
"$PYTHON_BIN" "$HELPER_PY" assemble \
  --steps-dir "$STEPS_DIR" \
  --coverage-json "$COVERAGE_JSON" \
  "${LIVE_ARG[@]}" \
  --base-url "$BASE_URL" \
  --version "$BUILD_VERSION" \
  --out "$OUT_PATH"
