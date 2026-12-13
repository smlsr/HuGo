#!/usr/bin/env bash
# Gate G-VERIFY: functional delivery green on local and cloud.
#
# Live mode (default):
#   1. Validates 5-part `make version` (scripts/buildinfo.sh)
#   2. Local flow: `make up`, `make seed -- --reset`, `make verify`, `make test-all`
#   3. Local assertions: fleet `allUp && allVersionMatch` (/api/v1/healthz?all=true),
#      footer `ui-version` equals fleet reference, and `verification/report.{json,html}`
#      covers every persona, screen, clickable, and route
#   4. Cloud flow (default ENV=dev REL=latest): `make deploy ENV=dev REL=latest`,
#      `make verify ENV=dev VERIFY_OUT_DIR=verification/dev`
#   5. Cloud assertions: dev fleet `allUp && allVersionMatch`, dev footer `ui-version`
#      equals dev fleet reference, and `verification/dev/report.{json,html}` green
#   6. Atomically writes `gates/G-VERIFY.json` compatible with `scripts/release/cut.sh`
#
# Dry-run mode (`--dry-run`):
#   Runs completely offline from a clean checkout without Docker and without creating
#   or mutating `gates/G-VERIFY.json`: validates shell/Python syntax, runs ticket AC
#   coverage for G-VERIFY, and executes the named AC1..AC4 suite in
#   `scripts/gates/gverify/gverify_test.sh`.
set -euo pipefail

CALLER_PWD="$(pwd)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
HELPER_PY="${SCRIPT_DIR}/gverify/gate.py"
TEST_SCRIPT="${SCRIPT_DIR}/gverify/gverify_test.sh"
BUILDINFO_SCRIPT="${REPO_ROOT}/scripts/buildinfo.sh"

# Scrub Make, git, and ambient ingress variables so nested `make` invocations behave deterministically.
unset MAKEFLAGS MAKEOVERRIDES MFLAGS GNUMAKEFLAGS || true
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR || true
unset HUGO_BASE_URL || true
export PYTHONDONTWRITEBYTECODE=1

MAKE_BIN="${GVERIFY_MAKE_BIN:-make}"
PYTHON_BIN="${GVERIFY_PYTHON_BIN:-python3}"

DRY_RUN=0
LOCAL_ONLY=0
SKIP_UP=0
SKIP_SEED=0
SKIP_LOCAL_VERIFY=0
SKIP_TEST_ALL=0
SKIP_DEV_DEPLOY=0
SKIP_DEV_VERIFY=0
REQUIRE_COVERAGE=1
LOG_JSON="${GVERIFY_LOG_JSON:-0}"

LOCAL_BASE_URL=""
LOCAL_BASE_URL_EXPLICIT=0
if [ -n "${GVERIFY_LOCAL_BASE_URL:-}" ]; then
  LOCAL_BASE_URL="$GVERIFY_LOCAL_BASE_URL"
  LOCAL_BASE_URL_EXPLICIT=1
fi
DEV_ENV="${GVERIFY_DEV_ENV:-dev}"
DEV_REL="${GVERIFY_DEV_REL:-latest}"
DEV_BASE_URL=""
DEV_BASE_URL_EXPLICIT=0
if [ -n "${GVERIFY_DEV_BASE_URL:-}" ]; then
  DEV_BASE_URL="$GVERIFY_DEV_BASE_URL"
  DEV_BASE_URL_EXPLICIT=1
fi
LOCAL_REPORT_DIR="${GVERIFY_LOCAL_REPORT_DIR:-}"
DEV_REPORT_DIR="${GVERIFY_DEV_REPORT_DIR:-}"
OUT_PATH="${GVERIFY_OUT:-}"
TARGET_REPO_ROOT=""
TIMEOUT="${GVERIFY_TIMEOUT:-15}"
INSECURE_MODE="auto"

usage() {
  cat <<'EOF'
Usage: scripts/gates/gverify.sh [options]

Options:
  --dry-run                  Run offline syntax + AC1..AC4 tests without Docker or mutating gates/G-VERIFY.json
  --local-only               Run local verification only without cloud deploy (writes gates/G-VERIFY.local.json by default)
  --out <path>               Output JSON evidence path (default: gates/G-VERIFY.json, or gates/G-VERIFY.local.json with --local-only)
  --local-base-url <url>     Local ingress base URL (default: https://hugo.localtest.me)
  --dev-env <env>            Cloud target environment name (default: dev)
  --dev-rel <rel>            Cloud release tag/ref for make deploy (default: latest)
  --dev-base-url <url>       Cloud ingress base URL (default: HUGO_BASE_URL from config/<dev-env>.env)
  --local-report-dir <dir>   Local verification report dir (default: verification)
  --dev-report-dir <dir>     Cloud verification report dir (default: verification/<dev-env>)
  --repo-root <path>         Override target repository root
  --skip-up                  Skip `make up` (local stack already running)
  --skip-seed                Skip `make seed -- --reset` (local DB already seeded)
  --skip-local-verify        Skip running `make verify` (inspect existing local report dir)
  --skip-test-all            Skip `make test-all`
  --skip-dev-deploy          Skip `make deploy ENV=<dev-env> REL=<dev-rel>`
  --skip-dev-verify          Skip running `make verify ENV=<dev-env>` (inspect existing dev report dir)
  --no-require-coverage      Allow reports with subset coverage (e.g. smoke-only runs)
  --insecure                 Allow self-signed TLS certificates for all probes
  --no-insecure              Enforce strict TLS certificate verification for all probes
  --timeout <sec>            Per-HTTP-request probe timeout in seconds (default: 15)
  --log-json                 Emit structured ver.g_verify JSON log on stderr
  -h, --help                 Show this help
EOF
}

resolve_caller_path() {
  local raw="$1"
  if [ -z "$raw" ]; then
    printf ''
    return 0
  fi
  case "$raw" in
    /*) printf '%s\n' "$raw" ;;
    *) printf '%s/%s\n' "$CALLER_PWD" "$raw" ;;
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
    --dry-run) DRY_RUN=1; shift ;;
    --local-only) LOCAL_ONLY=1; shift ;;
    --skip-up) SKIP_UP=1; shift ;;
    --skip-seed) SKIP_SEED=1; shift ;;
    --skip-local-verify) SKIP_LOCAL_VERIFY=1; shift ;;
    --skip-test-all) SKIP_TEST_ALL=1; shift ;;
    --skip-dev-deploy) SKIP_DEV_DEPLOY=1; shift ;;
    --skip-dev-verify) SKIP_DEV_VERIFY=1; shift ;;
    --no-require-coverage) REQUIRE_COVERAGE=0; shift ;;
    --insecure) INSECURE_MODE="1"; shift ;;
    --no-insecure) INSECURE_MODE="0"; shift ;;
    --log-json) LOG_JSON=1; shift ;;
    --out)
      [ $# -ge 2 ] || { echo "gverify.sh: --out requires a path" >&2; exit 2; }
      OUT_PATH="$2"; shift 2 ;;
    --out=*) OUT_PATH="${1#--out=}"; shift ;;
    --local-base-url)
      [ $# -ge 2 ] || { echo "gverify.sh: --local-base-url requires a URL" >&2; exit 2; }
      LOCAL_BASE_URL="$2"; LOCAL_BASE_URL_EXPLICIT=1; shift 2 ;;
    --local-base-url=*) LOCAL_BASE_URL="${1#--local-base-url=}"; LOCAL_BASE_URL_EXPLICIT=1; shift ;;
    --dev-env)
      [ $# -ge 2 ] || { echo "gverify.sh: --dev-env requires a value" >&2; exit 2; }
      DEV_ENV="$2"; shift 2 ;;
    --dev-env=*) DEV_ENV="${1#--dev-env=}"; shift ;;
    --dev-rel)
      [ $# -ge 2 ] || { echo "gverify.sh: --dev-rel requires a value" >&2; exit 2; }
      DEV_REL="$2"; shift 2 ;;
    --dev-rel=*) DEV_REL="${1#--dev-rel=}"; shift ;;
    --dev-base-url)
      [ $# -ge 2 ] || { echo "gverify.sh: --dev-base-url requires a URL" >&2; exit 2; }
      DEV_BASE_URL="$2"; DEV_BASE_URL_EXPLICIT=1; shift 2 ;;
    --dev-base-url=*) DEV_BASE_URL="${1#--dev-base-url=}"; DEV_BASE_URL_EXPLICIT=1; shift ;;
    --local-report-dir)
      [ $# -ge 2 ] || { echo "gverify.sh: --local-report-dir requires a directory" >&2; exit 2; }
      LOCAL_REPORT_DIR="$2"; shift 2 ;;
    --local-report-dir=*) LOCAL_REPORT_DIR="${1#--local-report-dir=}"; shift ;;
    --dev-report-dir)
      [ $# -ge 2 ] || { echo "gverify.sh: --dev-report-dir requires a directory" >&2; exit 2; }
      DEV_REPORT_DIR="$2"; shift 2 ;;
    --dev-report-dir=*) DEV_REPORT_DIR="${1#--dev-report-dir=}"; shift ;;
    --repo-root)
      [ $# -ge 2 ] || { echo "gverify.sh: --repo-root requires a path" >&2; exit 2; }
      TARGET_REPO_ROOT="$2"; shift 2 ;;
    --repo-root=*) TARGET_REPO_ROOT="${1#--repo-root=}"; shift ;;
    --timeout)
      [ $# -ge 2 ] || { echo "gverify.sh: --timeout requires seconds" >&2; exit 2; }
      TIMEOUT="$2"; shift 2 ;;
    --timeout=*) TIMEOUT="${1#--timeout=}"; shift ;;
    -h|--help)
      usage
      exit 0 ;;
    *)
      printf 'gverify.sh: unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 2 ;;
  esac
done

MAKE_BIN="$(resolve_caller_bin "$MAKE_BIN")"
PYTHON_BIN="$(resolve_caller_bin "$PYTHON_BIN")"

if [ "$DRY_RUN" -eq 1 ]; then
  cd "$REPO_ROOT"
  bash -n "${SCRIPT_DIR}/gverify.sh" "$TEST_SCRIPT"
  "$PYTHON_BIN" -B -c '
import ast, pathlib, sys
for p in sys.argv[1:]:
    ast.parse(pathlib.Path(p).read_text(encoding="utf-8"), filename=p)
' "$HELPER_PY"
  "$PYTHON_BIN" -B "${REPO_ROOT}/scripts/testplan/coverage.py" --ticket G-VERIFY >/dev/null
  GVERIFY_IN_DRY_RUN=1 bash "$TEST_SCRIPT"
  exit 0
fi

if [ -n "$TARGET_REPO_ROOT" ]; then
  TARGET_REPO_ROOT="$(resolve_caller_path "$TARGET_REPO_ROOT")"
else
  TARGET_REPO_ROOT="$REPO_ROOT"
fi

if [ -n "$OUT_PATH" ]; then
  OUT_PATH="$(resolve_caller_path "$OUT_PATH")"
elif [ "$LOCAL_ONLY" -eq 1 ]; then
  OUT_PATH="${TARGET_REPO_ROOT}/gates/G-VERIFY.local.json"
else
  OUT_PATH="${TARGET_REPO_ROOT}/gates/G-VERIFY.json"
fi

if [ -n "$LOCAL_REPORT_DIR" ]; then
  LOCAL_REPORT_DIR="$(resolve_caller_path "$LOCAL_REPORT_DIR")"
else
  LOCAL_REPORT_DIR="${TARGET_REPO_ROOT}/verification"
fi

if [ -n "$DEV_REPORT_DIR" ]; then
  DEV_REPORT_DIR="$(resolve_caller_path "$DEV_REPORT_DIR")"
else
  DEV_REPORT_DIR="${TARGET_REPO_ROOT}/verification/${DEV_ENV}"
fi

read_env_file_key() {
  local env_file="$1"
  local target_key="$2"
  [ -f "$env_file" ] || return 1
  "$PYTHON_BIN" - "$env_file" "$target_key" <<'PY'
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
    for line in fh:
        s = line.strip()
        if not s or s.startswith("#"):
            continue
        if s.startswith("export ") or s.startswith("export\t"):
            s = s[6:].strip()
        if "=" not in s:
            continue
        k, v = s.split("=", 1)
        k = k.strip()
        val = parse_env_value(v)
        if not k or val is None:
            continue
        if val == "" or is_placeholder(val):
            values.pop(k, None)
            continue
        values[k] = val

res = values.get(target_key, "")
if res:
    sys.stdout.write(res)
    sys.exit(0)
sys.exit(1)
PY
}

normalize_base_url() {
  local val="$1"
  val="${val#"${val%%[![:space:]]*}"}"
  val="${val%"${val##*[![:space:]]}"}"
  while [ "${val%/}" != "$val" ]; do
    val="${val%/}"
  done
  printf '%s' "$val"
}

if [ "$LOCAL_BASE_URL_EXPLICIT" -eq 0 ] && [ -z "$LOCAL_BASE_URL" ]; then
  if val="$(read_env_file_key "${TARGET_REPO_ROOT}/config/local.env" "HUGO_BASE_URL")"; then
    LOCAL_BASE_URL="$val"
  else
    LOCAL_BASE_URL="https://hugo.localtest.me"
  fi
fi
LOCAL_BASE_URL="$(normalize_base_url "$LOCAL_BASE_URL")"
if [ "$LOCAL_ONLY" -eq 0 ] && [ "$DEV_BASE_URL_EXPLICIT" -eq 0 ] && [ -z "$DEV_BASE_URL" ]; then
  if [[ "$DEV_ENV" =~ ^[A-Za-z0-9._-]+$ ]] && val="$(read_env_file_key "${TARGET_REPO_ROOT}/config/${DEV_ENV}.env" "HUGO_BASE_URL")"; then
    DEV_BASE_URL="$val"
  fi
fi
DEV_BASE_URL="$(normalize_base_url "$DEV_BASE_URL")"

tls_flag_for_url() {
  local url="$1"
  if [ "$INSECURE_MODE" = "1" ]; then
    printf '%s' "--insecure"
    return 0
  fi
  if [ "$INSECURE_MODE" = "0" ]; then
    return 0
  fi
  case "$url" in
    https://*.localtest.me|https://*.localtest.me:*|https://localhost|https://localhost:*|https://127.0.0.1|https://127.0.0.1:*)
      printf '%s' "--insecure"
      ;;
  esac
}

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-gverify.XXXXXX")"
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
  local env_label="$1"
  local name="$2"
  shift 2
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
    --env "$env_label" \
    --name "$name" \
    --exit-code "$rc" \
    --duration-ms "$dur_ms" \
    --stdout-file "$out_file" \
    --stderr-file "$err_file" \
    --out "${STEPS_DIR}/${name}.json"
  return "$rc"
}

record_step_status() {
  local env_label="$1"
  local name="$2"
  local rc="$3"
  local detail="$4"
  local skipped_flag="${5:-}"
  local extra=()
  if [ "$skipped_flag" = "skipped" ]; then
    extra+=(--skipped)
  fi
  "$PYTHON_BIN" "$HELPER_PY" record-step \
    --env "$env_label" \
    --name "$name" \
    --exit-code "$rc" \
    --duration-ms 0 \
    --detail "$detail" \
    "${extra[@]}" \
    --out "${STEPS_DIR}/${name}.json"
}

# 1. Validate 5-part version stamped via scripts/buildinfo.sh
VERSION_OK=0
BUILD_VERSION=""
COMMIT_VAL=""
if run_step "global" "01_version" "$MAKE_BIN" --no-print-directory version; then
  BUILD_VERSION="$(tr -d '\r' <"${WORK_DIR}/01_version.stdout" | awk 'NF{gsub(/^[ \t]+|[ \t]+$/, ""); line=$0} END{print line}')"
  if [[ "$BUILD_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
    VERSION_OK=1
  else
    record_step_status "global" "01_version" 1 "make version did not return a 5-part version: ${BUILD_VERSION}"
  fi
fi

if [ -f "$BUILDINFO_SCRIPT" ]; then
  while IFS='=' read -r k v; do
    case "$k" in
      COMMIT_HASH) COMMIT_VAL="$v" ;;
    esac
  done < <(bash "$BUILDINFO_SCRIPT" --env)
fi

# 2. Local flow: make up && make seed -- --reset && make verify && make test-all
LOCAL_UP_OK=1
if [ "$SKIP_UP" -eq 1 ]; then
  record_step_status "local" "02_local_up" 0 "skipped via --skip-up" skipped
elif [ "$VERSION_OK" -eq 0 ]; then
  record_step_status "local" "02_local_up" 1 "skipped because make version failed"
  LOCAL_UP_OK=0
else
  if ! run_step "local" "02_local_up" "$MAKE_BIN" up; then
    LOCAL_UP_OK=0
  fi
fi

LOCAL_SEED_OK=1
if [ "$SKIP_SEED" -eq 1 ]; then
  record_step_status "local" "03_local_seed" 0 "skipped via --skip-seed" skipped
elif [ "$LOCAL_UP_OK" -eq 0 ]; then
  record_step_status "local" "03_local_seed" 1 "skipped because local make up failed"
  LOCAL_SEED_OK=0
else
  if ! run_step "local" "03_local_seed" "$MAKE_BIN" seed -- --reset; then
    LOCAL_SEED_OK=0
  fi
fi

if [ "$SKIP_LOCAL_VERIFY" -eq 1 ]; then
  record_step_status "local" "04_local_verify" 0 "skipped via --skip-local-verify" skipped
elif [ "$LOCAL_SEED_OK" -eq 0 ]; then
  record_step_status "local" "04_local_verify" 1 "skipped because upstream local setup failed"
elif [ -z "$LOCAL_BASE_URL" ]; then
  record_step_status "local" "04_local_verify" 1 "local: base URL not configured (pass --local-base-url or set HUGO_BASE_URL in config/local.env)"
else
  run_step "local" "04_local_verify" \
    env HUGO_BASE_URL="$LOCAL_BASE_URL" "$MAKE_BIN" verify ENV=local VERIFY_OUT_DIR="$LOCAL_REPORT_DIR" "HUGO_BASE_URL=${LOCAL_BASE_URL}" || true
fi

if [ "$SKIP_TEST_ALL" -eq 1 ]; then
  record_step_status "local" "05_local_test_all" 0 "skipped via --skip-test-all" skipped
elif [ "$LOCAL_SEED_OK" -eq 0 ]; then
  record_step_status "local" "05_local_test_all" 1 "skipped because upstream local setup failed"
else
  run_step "local" "05_local_test_all" "$MAKE_BIN" test-all || true
fi

# Local fleet parity + footer ui-version check
LOCAL_FLEET_JSON="${WORK_DIR}/local-fleet.json"
if [ -z "$LOCAL_BASE_URL" ]; then
  "$PYTHON_BIN" - "$LOCAL_FLEET_JSON" <<'PY'
import json, pathlib, sys
out_p = pathlib.Path(sys.argv[1])
out_p.write_text(json.dumps({
    "env": "local",
    "base_url": "",
    "ok": False,
    "errors": ["local: base URL not configured (pass --local-base-url or set HUGO_BASE_URL in config/local.env)"],
}, indent=2) + "\n", encoding="utf-8")
PY
else
  LOCAL_TLS_FLAG="$(tls_flag_for_url "$LOCAL_BASE_URL")"
  LOCAL_FLEET_CMD=(
    "$PYTHON_BIN" "$HELPER_PY" probe-fleet
    --env local
    --base-url "$LOCAL_BASE_URL"
    --timeout "$TIMEOUT"
    --out "$LOCAL_FLEET_JSON"
  )
  if [ "$VERSION_OK" -eq 1 ]; then
    LOCAL_FLEET_CMD+=(--expected-version "$BUILD_VERSION")
  fi
  if [ -n "$LOCAL_TLS_FLAG" ]; then
    LOCAL_FLEET_CMD+=("$LOCAL_TLS_FLAG")
  fi
  set +e
  "${LOCAL_FLEET_CMD[@]}"
  set -e
fi

# Always inspect local verification report.{json,html} so failures report exact case/persona/env
LOCAL_REPORT_INSPECT="${WORK_DIR}/local-report.json"
LOCAL_INSPECT_CMD=(
  "$PYTHON_BIN" "$HELPER_PY" inspect-report
  --env local
  --report-json "${LOCAL_REPORT_DIR}/report.json"
  --report-html "${LOCAL_REPORT_DIR}/report.html"
  --repo-root "$TARGET_REPO_ROOT"
  --out "$LOCAL_REPORT_INSPECT"
)
if [ "$VERSION_OK" -eq 1 ]; then
  LOCAL_INSPECT_CMD+=(--expected-version "$BUILD_VERSION")
fi
if [ -n "$LOCAL_BASE_URL" ]; then
  LOCAL_INSPECT_CMD+=(--expected-base-url "$LOCAL_BASE_URL")
fi
if [ "$REQUIRE_COVERAGE" -eq 1 ]; then
  LOCAL_INSPECT_CMD+=(--require-coverage)
fi
set +e
"${LOCAL_INSPECT_CMD[@]}"
set -e

# 3. Cloud flow: make deploy ENV=<dev-env> REL=<dev-rel> && make verify ENV=<dev-env>
DEV_FLEET_ARGS=()
DEV_REPORT_ARGS=()
DEV_REPORT_REL_ARGS=()

if [ "$LOCAL_ONLY" -eq 0 ]; then
  DEV_DEPLOY_OK=1
  if [ "$SKIP_DEV_DEPLOY" -eq 1 ]; then
    record_step_status "$DEV_ENV" "06_dev_deploy" 0 "skipped via --skip-dev-deploy" skipped
  elif [ "$VERSION_OK" -eq 0 ]; then
    record_step_status "$DEV_ENV" "06_dev_deploy" 1 "skipped because make version failed"
    DEV_DEPLOY_OK=0
  else
    if ! run_step "$DEV_ENV" "06_dev_deploy" "$MAKE_BIN" deploy "ENV=${DEV_ENV}" "REL=${DEV_REL}"; then
      DEV_DEPLOY_OK=0
    fi
  fi

  if [ "$SKIP_DEV_VERIFY" -eq 1 ]; then
    record_step_status "$DEV_ENV" "07_dev_verify" 0 "skipped via --skip-dev-verify" skipped
  elif [ "$DEV_DEPLOY_OK" -eq 0 ]; then
    record_step_status "$DEV_ENV" "07_dev_verify" 1 "skipped because make deploy ENV=${DEV_ENV} failed"
  elif [ -z "$DEV_BASE_URL" ]; then
    record_step_status "$DEV_ENV" "07_dev_verify" 1 "${DEV_ENV}: cloud base URL not configured (pass --dev-base-url or set HUGO_BASE_URL in config/${DEV_ENV}.env)"
  else
    run_step "$DEV_ENV" "07_dev_verify" \
      env HUGO_BASE_URL="$DEV_BASE_URL" "$MAKE_BIN" verify "ENV=${DEV_ENV}" "VERIFY_OUT_DIR=${DEV_REPORT_DIR}" "HUGO_BASE_URL=${DEV_BASE_URL}" || true
  fi

  DEV_FLEET_JSON="${WORK_DIR}/dev-fleet.json"
  if [ -z "$DEV_BASE_URL" ]; then
    "$PYTHON_BIN" - "$DEV_ENV" "$DEV_FLEET_JSON" <<'PY'
import json, pathlib, sys
env_name, out_p = sys.argv[1], pathlib.Path(sys.argv[2])
out_p.write_text(json.dumps({
    "env": env_name,
    "base_url": "",
    "ok": False,
    "errors": [f"{env_name}: cloud base URL not configured (pass --dev-base-url or set HUGO_BASE_URL in config/{env_name}.env)"],
}, indent=2) + "\n", encoding="utf-8")
PY
  else
    DEV_TLS_FLAG="$(tls_flag_for_url "$DEV_BASE_URL")"
    DEV_FLEET_CMD=(
      "$PYTHON_BIN" "$HELPER_PY" probe-fleet
      --env "$DEV_ENV"
      --base-url "$DEV_BASE_URL"
      --timeout "$TIMEOUT"
      --out "$DEV_FLEET_JSON"
    )
    if [[ "$DEV_REL" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
      DEV_FLEET_CMD+=(--expected-version "$DEV_REL")
    elif [ "$DEV_REL" = "latest" ] && [ "$VERSION_OK" -eq 1 ]; then
      DEV_FLEET_CMD+=(--expected-version "$BUILD_VERSION")
    fi
    if [ -n "$DEV_TLS_FLAG" ]; then
      DEV_FLEET_CMD+=("$DEV_TLS_FLAG")
    fi
    set +e
    "${DEV_FLEET_CMD[@]}"
    set -e
  fi
  DEV_FLEET_ARGS=(--dev-fleet-json "$DEV_FLEET_JSON")

  DEV_REPORT_INSPECT="${WORK_DIR}/dev-report.json"
  DEV_INSPECT_CMD=(
    "$PYTHON_BIN" "$HELPER_PY" inspect-report
    --env "$DEV_ENV"
    --report-json "${DEV_REPORT_DIR}/report.json"
    --report-html "${DEV_REPORT_DIR}/report.html"
    --repo-root "$TARGET_REPO_ROOT"
    --out "$DEV_REPORT_INSPECT"
  )
  if [[ "$DEV_REL" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
    DEV_INSPECT_CMD+=(--expected-version "$DEV_REL")
  elif [ "$DEV_REL" = "latest" ] && [ "$VERSION_OK" -eq 1 ]; then
    DEV_INSPECT_CMD+=(--expected-version "$BUILD_VERSION")
  fi
  if [ -n "$DEV_BASE_URL" ]; then
    DEV_INSPECT_CMD+=(--expected-base-url "$DEV_BASE_URL")
  fi
  if [ "$REQUIRE_COVERAGE" -eq 1 ]; then
    DEV_INSPECT_CMD+=(--require-coverage)
  fi
  set +e
  "${DEV_INSPECT_CMD[@]}"
  set -e
  DEV_REPORT_ARGS=(--dev-report-json "$DEV_REPORT_INSPECT")
  DEV_REPORT_REL_ARGS=(
    --dev-report-json-rel "${DEV_REPORT_DIR#${TARGET_REPO_ROOT}/}/report.json"
    --dev-report-html-rel "${DEV_REPORT_DIR#${TARGET_REPO_ROOT}/}/report.html"
  )
fi

TEST_ALL_SUMMARY_REL=""
if [ "$VERSION_OK" -eq 1 ] && [ -f "${TARGET_REPO_ROOT}/tests/plan/results/${BUILD_VERSION}/summary.json" ]; then
  TEST_ALL_SUMMARY_REL="tests/plan/results/${BUILD_VERSION}/summary.json"
fi

ASSEMBLE_CMD=(
  "$PYTHON_BIN" "$HELPER_PY" assemble
  --steps-dir "$STEPS_DIR"
  --version "$BUILD_VERSION"
  --commit "$COMMIT_VAL"
  --dev-env "$DEV_ENV"
  --local-fleet-json "$LOCAL_FLEET_JSON"
  --local-report-json "$LOCAL_REPORT_INSPECT"
  --local-report-json-rel "${LOCAL_REPORT_DIR#${TARGET_REPO_ROOT}/}/report.json"
  --local-report-html-rel "${LOCAL_REPORT_DIR#${TARGET_REPO_ROOT}/}/report.html"
  --test-all-summary-rel "$TEST_ALL_SUMMARY_REL"
  --out "$OUT_PATH"
)
if [ "$LOCAL_ONLY" -eq 1 ]; then
  ASSEMBLE_CMD+=(--local-only)
fi
if [ "${#DEV_FLEET_ARGS[@]}" -gt 0 ]; then
  ASSEMBLE_CMD+=("${DEV_FLEET_ARGS[@]}")
fi
if [ "${#DEV_REPORT_ARGS[@]}" -gt 0 ]; then
  ASSEMBLE_CMD+=("${DEV_REPORT_ARGS[@]}")
fi
if [ "${#DEV_REPORT_REL_ARGS[@]}" -gt 0 ]; then
  ASSEMBLE_CMD+=("${DEV_REPORT_REL_ARGS[@]}")
fi
if [ "$LOG_JSON" = "1" ]; then
  ASSEMBLE_CMD+=(--log-json)
fi

exec "${ASSEMBLE_CMD[@]}"
