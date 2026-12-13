#!/usr/bin/env bash
# HUGO Flutter integration test suite runner (VER-FL-INTEG).
# Runs every apps/hugo_app/integration_test/*_test.dart on Linux desktop under Xvfb
# and on an Android emulator against the seeded stack, collecting per-screen screenshots.
#
# Usage:
#   bash tests/flutter/run.sh --list [--json]
#   bash tests/flutter/run.sh [options]
#
# Options:
#   --list                     List discovered integration tests, targets, and catalog summary (exits 0 offline)
#   --json                     Emit machine-readable JSON when paired with --list
#   --target <all|desktop|android>  Target platform(s) to execute (default: all)
#   --env <env>                Target environment name (default: ${HUGO_ENV:-local})
#   --base-url <url>           Ingress base URL (default: ${HUGO_BASE_URL:-https://hugo.localtest.me})
#   --persona <email>          Seeded persona email (default: ${HUGO_PERSONA:-owner@acme.test})
#   --account-id <id>          Seeded account id (default: ${HUGO_ACCOUNT_ID:-acct_acme})
#   --account-slug <slug>      Seeded account slug for dev token minting (default: ${HUGO_ACCOUNT_SLUG:-acme})
#   --bot-id <id>              Seeded bot id (default: ${HUGO_BOT_ID:-bot_atlas})
#   --conversation-id <id>     Seeded conversation id (default: ${HUGO_CONVERSATION_ID:-conv_1})
#   --out-dir <dir>            Verification output root (default: ${HUGO_FLUTTER_OUT_DIR:-verification})
#   --screenshots-dir <dir>    Screenshot directory (default: <out-dir>/screenshots)
#   --results-json <path>      Optional CaseResult JSON output for tests/harness/cmd/verify
#   --shard <i/n>              1-indexed shard selector across integration tests
#   --filter <substr>          Run only integration test files matching substring
#   --log-json                 Emit structured ver.ver_fl_integ JSON logs to stderr
#   -h, --help                 Show this help message
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="${HUGO_REPO_ROOT:-$(cd "${SCRIPT_DIR}/../.." && pwd)}"
APP_DIR="${HUGO_FLUTTER_APP_DIR:-${REPO_ROOT}/apps/hugo_app}"
INTEGRATION_DIR="${APP_DIR}/integration_test"
CASES_FILE="${HUGO_FLUTTER_CASES_FILE:-${SCRIPT_DIR}/cases.yaml}"
BUILDINFO_SCRIPT="${REPO_ROOT}/scripts/buildinfo.sh"

# Injectable tool binaries for hermetic testing and host customization.
FLUTTER_BIN="${FLUTTER_BIN:-flutter}"
XVFB_RUN_BIN="${XVFB_RUN_BIN:-xvfb-run}"
ADB_BIN="${ADB_BIN:-adb}"
EMULATOR_BIN="${EMULATOR_BIN:-emulator}"
CURL_BIN="${CURL_BIN:-curl}"
GO_BIN="${GO_BIN:-go}"
DESKTOP_SCREENSHOT_BIN="${HUGO_DESKTOP_SCREENSHOT_BIN:-}"

# Runtime defaults.
MODE="run"
LIST_JSON=0
TARGET="all"
ENV_NAME="${HUGO_ENV:-local}"
BASE_URL="${HUGO_BASE_URL:-https://hugo.localtest.me}"
ANDROID_BASE_URL="${HUGO_ANDROID_BASE_URL:-}"
PERSONA="${HUGO_PERSONA:-owner@acme.test}"
ACCOUNT_ID="${HUGO_ACCOUNT_ID:-acct_acme}"
ACCOUNT_SLUG="${HUGO_ACCOUNT_SLUG:-acme}"
BOT_ID="${HUGO_BOT_ID:-bot_atlas}"
CONVERSATION_ID="${HUGO_CONVERSATION_ID:-conv_1}"
OUT_DIR="${HUGO_FLUTTER_OUT_DIR:-verification}"
SCREENSHOTS_DIR=""
RESULTS_JSON=""
SHARD="${SHARD:-}"
FILTER=""
LOG_JSON="${HUGO_LOG_JSON:-0}"
REQUIRE_SCREENSHOTS="${HUGO_FLUTTER_REQUIRE_SCREENSHOTS:-1}"
SKIP_STACK_CHECK="${HUGO_FLUTTER_SKIP_STACK_CHECK:-0}"
ANDROID_BOOT_TIMEOUT_SEC="${ANDROID_BOOT_TIMEOUT_SEC:-180}"
ANDROID_BOOT_POLL_SEC="${ANDROID_BOOT_POLL_SEC:-2}"

usage() {
  sed -n '2,28p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --list)
      MODE="list"
      shift
      ;;
    --json)
      LIST_JSON=1
      shift
      ;;
    --target)
      TARGET="${2:-}"
      shift 2
      ;;
    --target=*)
      TARGET="${1#*=}"
      shift
      ;;
    --env)
      ENV_NAME="${2:-}"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#*=}"
      shift
      ;;
    --base-url)
      BASE_URL="${2:-}"
      shift 2
      ;;
    --base-url=*)
      BASE_URL="${1#*=}"
      shift
      ;;
    --persona)
      PERSONA="${2:-}"
      shift 2
      ;;
    --persona=*)
      PERSONA="${1#*=}"
      shift
      ;;
    --account-id)
      ACCOUNT_ID="${2:-}"
      shift 2
      ;;
    --account-id=*)
      ACCOUNT_ID="${1#*=}"
      shift
      ;;
    --account-slug)
      ACCOUNT_SLUG="${2:-}"
      shift 2
      ;;
    --account-slug=*)
      ACCOUNT_SLUG="${1#*=}"
      shift
      ;;
    --bot-id)
      BOT_ID="${2:-}"
      shift 2
      ;;
    --bot-id=*)
      BOT_ID="${1#*=}"
      shift
      ;;
    --conversation-id)
      CONVERSATION_ID="${2:-}"
      shift 2
      ;;
    --conversation-id=*)
      CONVERSATION_ID="${1#*=}"
      shift
      ;;
    --out-dir)
      OUT_DIR="${2:-}"
      shift 2
      ;;
    --out-dir=*)
      OUT_DIR="${1#*=}"
      shift
      ;;
    --screenshots-dir)
      SCREENSHOTS_DIR="${2:-}"
      shift 2
      ;;
    --screenshots-dir=*)
      SCREENSHOTS_DIR="${1#*=}"
      shift
      ;;
    --results-json)
      RESULTS_JSON="${2:-}"
      shift 2
      ;;
    --results-json=*)
      RESULTS_JSON="${1#*=}"
      shift
      ;;
    --shard)
      SHARD="${2:-}"
      shift 2
      ;;
    --shard=*)
      SHARD="${1#*=}"
      shift
      ;;
    --filter)
      FILTER="${2:-}"
      shift 2
      ;;
    --filter=*)
      FILTER="${1#*=}"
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
      echo "tests/flutter/run.sh: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

case "$TARGET" in
  all|desktop|linux|linux-desktop|android|android-emulator) ;;
  *)
    echo "tests/flutter/run.sh: invalid --target '$TARGET' (expected: all, desktop, android)" >&2
    exit 2
    ;;
esac

RUN_DESKTOP=0
RUN_ANDROID=0
case "$TARGET" in
  all)
    RUN_DESKTOP=1
    RUN_ANDROID=1
    ;;
  desktop|linux|linux-desktop)
    RUN_DESKTOP=1
    ;;
  android|android-emulator)
    RUN_ANDROID=1
    ;;
esac

case "$OUT_DIR" in
  /*) ;;
  *) OUT_DIR="${REPO_ROOT}/${OUT_DIR}" ;;
esac
if [ -z "$SCREENSHOTS_DIR" ]; then
  SCREENSHOTS_DIR="${OUT_DIR}/screenshots"
else
  case "$SCREENSHOTS_DIR" in
    /*) ;;
    *) SCREENSHOTS_DIR="${REPO_ROOT}/${SCREENSHOTS_DIR}" ;;
  esac
fi
if [ -n "$RESULTS_JSON" ]; then
  case "$RESULTS_JSON" in
    /*) ;;
    *) RESULTS_JSON="${REPO_ROOT}/${RESULTS_JSON}" ;;
  esac
fi

# Resolve 5-part version strictly from scripts/buildinfo.sh (never hard-coded).
if [ ! -f "$BUILDINFO_SCRIPT" ]; then
  echo "tests/flutter/run.sh: missing buildinfo script: $BUILDINFO_SCRIPT" >&2
  exit 1
fi
BUILDINFO_VERSION=""
BUILDINFO_BASE_VERSION=""
BUILDINFO_BUILD_NUMBER=""
BUILDINFO_COMMIT_HASH=""
BUILDINFO_BUILD_DATE=""
while IFS='=' read -r k v; do
  case "$k" in
    VERSION) BUILDINFO_VERSION="$v" ;;
    BASE_VERSION) BUILDINFO_BASE_VERSION="$v" ;;
    BUILD_NUMBER) BUILDINFO_BUILD_NUMBER="$v" ;;
    COMMIT_HASH) BUILDINFO_COMMIT_HASH="$v" ;;
    BUILD_DATE) BUILDINFO_BUILD_DATE="$v" ;;
  esac
done < <(BUILDINFO_ROOT="$REPO_ROOT" bash "$BUILDINFO_SCRIPT" --env)
BUILDINFO_SHORT_HASH="${BUILDINFO_COMMIT_HASH:0:9}"

hex_rand() {
  local bytes="$1"
  python3 -c 'import secrets,sys; print(secrets.token_hex(int(sys.argv[1])))' "$bytes"
}

TRACE_ID="${HUGO_TRACE_ID:-$(hex_rand 16)}"
RUN_ID="${HUGO_RUN_ID:-$(hex_rand 8)}"

redact_text() {
  python3 - "$1" <<'PYEOF'
import re, sys
text = sys.argv[1]
text = re.sub(r"(?i)(Bearer|Basic)\s+[A-Za-z0-9._~+/-]+=*", r"\1 [REDACTED]", text)
text = re.sub(r"(?i)(token|secret|password|authorization)\s*[:=]\s*[^\s,;\"']+", r"\1=[REDACTED]", text)
text = re.sub(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}", "[REDACTED_EMAIL]", text)
sys.stdout.write(text)
PYEOF
}

emit_log() {
  local level="$1"
  local outcome="$2"
  local msg="$3"
  if [ "$LOG_JSON" != "1" ]; then
    return 0
  fi
  local safe_msg span_id
  safe_msg="$(redact_text "$msg")"
  span_id="$(hex_rand 8)"
  python3 - "$level" "$safe_msg" "$BUILDINFO_VERSION" "$BUILDINFO_COMMIT_HASH" \
    "$TRACE_ID" "$span_id" "$ACCOUNT_ID" "$BOT_ID" "$RUN_ID" "$outcome" <<'PYEOF' >&2
import datetime, json, sys
level, msg, version, commit, trace_id, span_id, account_id, bot_id, run_id, outcome = sys.argv[1:]
rec = {
    "ts": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%S.%fZ"),
    "level": level,
    "msg": msg,
    "event": "ver.ver_fl_integ",
    "service": "hugo-flutter-verify",
    "version": version,
    "commit": commit,
    "trace_id": trace_id,
    "span_id": span_id,
    "account_id": account_id,
    "bot_id": bot_id,
    "run_id": run_id,
    "outcome": outcome,
}
print(json.dumps(rec, separators=(",", ":")))
PYEOF
}

if [ ! -f "$CASES_FILE" ]; then
  echo "tests/flutter/run.sh: missing catalog file: $CASES_FILE" >&2
  exit 1
fi
if [ ! -d "$INTEGRATION_DIR" ]; then
  echo "tests/flutter/run.sh: missing Flutter integration_test directory: $INTEGRATION_DIR" >&2
  exit 1
fi

# Parse shard specification (if provided).
SHARD_INDEX=0
SHARD_TOTAL=0
if [ -n "$SHARD" ]; then
  if [[ ! "$SHARD" =~ ^([0-9]+)/([0-9]+)$ ]]; then
    echo "tests/flutter/run.sh: invalid --shard '$SHARD' (expected i/n)" >&2
    exit 2
  fi
  SHARD_INDEX="${BASH_REMATCH[1]}"
  SHARD_TOTAL="${BASH_REMATCH[2]}"
  if [ "$SHARD_TOTAL" -lt 1 ] || [ "$SHARD_INDEX" -lt 1 ] || [ "$SHARD_INDEX" -gt "$SHARD_TOTAL" ]; then
    echo "tests/flutter/run.sh: shard out of range '$SHARD'" >&2
    exit 2
  fi
fi

# Discover integration tests and join metadata from tests/flutter/cases.yaml.
DISCOVERED_TSV="$(
  python3 - "$REPO_ROOT" "$INTEGRATION_DIR" "$CASES_FILE" "$FILTER" "$SHARD_INDEX" "$SHARD_TOTAL" <<'PYEOF'
import os, sys
from pathlib import Path
import yaml

repo_root = Path(sys.argv[1]).resolve()
integ_dir = Path(sys.argv[2]).resolve()
cases_file = Path(sys.argv[3]).resolve()
filt = sys.argv[4]
shard_idx = int(sys.argv[5])
shard_total = int(sys.argv[6])

doc = yaml.safe_load(cases_file.read_text(encoding="utf-8"))
if not isinstance(doc, dict) or not isinstance(doc.get("screens"), list) or not isinstance(doc.get("clickables"), list):
    raise SystemExit(f"invalid Flutter cases catalog: {cases_file}")

test_map = doc.get("integration_test_map") or {}
files = sorted(integ_dir.glob("*_test.dart"), key=lambda p: p.name)
if filt:
    files = [p for p in files if filt in p.name]

if not files:
    raise SystemExit(f"no *_test.dart files found in {integ_dir}")

selected = []
for i, f in enumerate(files):
    if shard_total > 0 and (i % shard_total) != (shard_idx - 1):
        continue
    try:
        rel = f.resolve().relative_to(repo_root).as_posix()
    except ValueError:
        rel = f.as_posix()
    meta = test_map.get(rel) or {}
    screen_id = str(meta.get("screen") or "EXTRA")
    route = str(meta.get("route") or "/")
    slug = str(meta.get("screenshot_slug") or f.stem.removesuffix("_test").replace("_", "-"))
    selected.append((rel, f.name, screen_id, route, slug))

for row in selected:
    print("\t".join(row))
PYEOF
)"

if [ "$MODE" = "list" ]; then
  DISCOVERED_TSV="$DISCOVERED_TSV" python3 - "$CASES_FILE" "$BUILDINFO_VERSION" "$LIST_JSON" "$TARGET" <<'PYEOF'
import json, os, sys
from pathlib import Path
import yaml

cases_file = Path(sys.argv[1])
version = sys.argv[2]
as_json = sys.argv[3] == "1"
target = sys.argv[4]

doc = yaml.safe_load(cases_file.read_text(encoding="utf-8"))
screens = doc.get("screens") or []
clickables = doc.get("clickables") or []
targets = list((doc.get("targets") or {"linux-desktop": {}, "android-emulator": {}}).keys())
if target in ("desktop", "linux", "linux-desktop"):
    targets = ["linux-desktop"]
elif target in ("android", "android-emulator"):
    targets = ["android-emulator"]

tests = []
for line in os.environ.get("DISCOVERED_TSV", "").splitlines():
    line = line.rstrip("\n")
    if not line:
        continue
    rel, name, screen_id, route, slug = line.split("\t")
    tests.append({
        "file": rel,
        "name": name,
        "screen": screen_id,
        "route": route,
        "screenshot_slug": slug,
    })

if as_json:
    print(json.dumps({
        "version": version,
        "catalog": str(cases_file),
        "screens_count": len(screens),
        "clickables_count": len(clickables),
        "targets": targets,
        "integration_tests_count": len(tests),
        "integration_tests": tests,
    }, indent=2))
else:
    print(f"HUGO Flutter Integration Suite (version={version})")
    print(f"Catalog: {cases_file} (screens={len(screens)}, clickables={len(clickables)})")
    print(f"Targets: {', '.join(targets)}")
    print(f"Integration tests ({len(tests)}):")
    for t in tests:
        print(f"  - {t['file']} [{t['screen']}] ({t['route']}) -> {t['screenshot_slug']}.png")
PYEOF
  emit_log "info" "pass" "listed flutter integration suite"
  exit 0
fi

# Scratch JSONL for CaseResult aggregation.
TMP_DIR="$(mktemp -d)"
CASES_JSONL="${TMP_DIR}/cases.jsonl"
: > "$CASES_JSONL"
STARTED_EMULATOR_PID=""
STARTED_EMULATOR_SERIAL=""

cleanup() {
  if [ -n "$STARTED_EMULATOR_PID" ]; then
    if [ -n "$STARTED_EMULATOR_SERIAL" ] && command -v "$ADB_BIN" >/dev/null 2>&1; then
      "$ADB_BIN" -s "$STARTED_EMULATOR_SERIAL" emu kill >/dev/null 2>&1 || true
    fi
    kill "$STARTED_EMULATOR_PID" >/dev/null 2>&1 || true
    wait "$STARTED_EMULATOR_PID" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

append_case_result() {
  local id="$1"
  local name="$2"
  local project="$3"
  local url="$4"
  local status="$5"
  local duration_ms="$6"
  local shot_abs="$7"
  local err_msg="$8"

  local safe_err=""
  if [ -n "$err_msg" ]; then
    safe_err="$(redact_text "$err_msg")"
  fi

  python3 - "$CASES_JSONL" "$OUT_DIR" "$id" "$name" "$project" "$PERSONA" "$url" \
    "$status" "$duration_ms" "$shot_abs" "$safe_err" <<'PYEOF'
import json, os, sys
from pathlib import Path

jsonl_path, out_dir, cid, name, project, persona, url, status, dur_ms, shot_abs, err_msg = sys.argv[1:]
shot_rel = ""
if shot_abs and os.path.isfile(shot_abs):
    try:
        shot_rel = Path(shot_abs).resolve().relative_to(Path(out_dir).resolve()).as_posix()
    except ValueError:
        shot_rel = shot_abs

rec = {
    "id": cid,
    "name": name,
    "source": "flutter",
    "area": "flutter",
    "project": project,
    "persona": persona,
    "url": url,
    "status": status,
    "duration_ms": int(dur_ms),
}
if shot_rel:
    rec["screenshot_path"] = shot_rel
if err_msg:
    rec["error"] = err_msg

with open(jsonl_path, "a", encoding="utf-8") as fh:
    fh.write(json.dumps(rec, separators=(",", ":")) + "\n")
PYEOF
}

flush_results_json() {
  if [ -z "$RESULTS_JSON" ]; then
    return 0
  fi
  mkdir -p "$(dirname "$RESULTS_JSON")"
  python3 - "$CASES_JSONL" "$RESULTS_JSON" <<'PYEOF'
import json, os, sys, tempfile
from pathlib import Path

jsonl_path, out_path = sys.argv[1], sys.argv[2]
cases = []
if os.path.isfile(jsonl_path):
    with open(jsonl_path, "r", encoding="utf-8") as fh:
        for line in fh:
            line = line.strip()
            if line:
                cases.append(json.loads(line))

payload = {"cases": cases}
out_p = Path(out_path)
fd, tmp_name = tempfile.mkstemp(prefix=".flutter-results-", suffix=".json", dir=str(out_p.parent))
try:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(payload, fh, indent=2)
        fh.write("\n")
    os.replace(tmp_name, out_p)
finally:
    if os.path.exists(tmp_name):
        os.unlink(tmp_name)
PYEOF
}

now_ms() {
  python3 -c 'import time; print(int(time.time() * 1000))'
}

verify_png() {
  local path="$1"
  python3 - "$path" <<'PYEOF'
import os, sys
p = sys.argv[1]
if not os.path.isfile(p):
    sys.exit(1)
with open(p, "rb") as fh:
    hdr = fh.read(8)
sys.exit(0 if hdr == b"\x89PNG\r\n\x1a\n" else 1)
PYEOF
}

resolve_hugod_sidecar() {
  # If HUGOD_BIN is explicitly provided in the environment (even if empty),
  # honor it strictly so callers/tests can deterministically point to or omit the sidecar.
  if [ "${HUGOD_BIN+x}" = "x" ]; then
    if [ -n "$HUGOD_BIN" ] && [ -f "$HUGOD_BIN" ] && [ -x "$HUGOD_BIN" ]; then
      printf '%s\n' "$HUGOD_BIN"
      return 0
    fi
    return 1
  fi

  local host_arch go_arch fl_arch
  host_arch="$(uname -m)"
  case "$host_arch" in
    x86_64|amd64) go_arch="amd64"; fl_arch="x64" ;;
    aarch64|arm64) go_arch="arm64"; fl_arch="arm64" ;;
    *) go_arch="$host_arch"; fl_arch="$host_arch" ;;
  esac

  local candidates=(
    "${REPO_ROOT}/dist/linux_${go_arch}/hugod"
    "${APP_DIR}/build/linux/${fl_arch}/release/bundle/hugod"
    "${APP_DIR}/build/linux/${fl_arch}/debug/bundle/hugod"
    "/usr/lib/hugo/hugod"
    "/usr/libexec/hugod"
    "/usr/bin/hugod"
  )
  local cand
  for cand in "${candidates[@]}"; do
    if [ -f "$cand" ] && [ -x "$cand" ]; then
      printf '%s\n' "$cand"
      return 0
    fi
  done

  if [ "${HUGOD_DISABLE_PATH_LOOKUP:-0}" != "1" ]; then
    local found=""
    found="$(command -v hugod 2>/dev/null || true)"
    if [ -n "$found" ] && [ -f "$found" ] && [ -x "$found" ]; then
      printf '%s\n' "$found"
      return 0
    fi
  fi

  return 1
}

# AC-2: Fail fast before starting the desktop run when the hugod sidecar is absent.
RESOLVED_HUGOD=""
if [ "$RUN_DESKTOP" -eq 1 ]; then
  if ! RESOLVED_HUGOD="$(resolve_hugod_sidecar)"; then
    echo "hugod sidecar not found" >&2
    emit_log "error" "fail" "hugod sidecar not found"
    append_case_result \
      "flutter:linux-desktop:sidecar" \
      "Flutter desktop sidecar check (hugod)" \
      "linux-desktop" \
      "${BASE_URL}/" \
      "fail" \
      0 \
      "" \
      "hugod sidecar not found"
    flush_results_json
    exit 1
  fi
fi

# Verify ingress reachability against the seeded stack unless explicitly skipped.
if [ "$SKIP_STACK_CHECK" != "1" ]; then
  if ! command -v "$CURL_BIN" >/dev/null 2>&1; then
    echo "tests/flutter/run.sh: curl not found ($CURL_BIN)" >&2
    exit 1
  fi
  ready_url="${BASE_URL%/}/_ready/ingress"
  health_url="${BASE_URL%/}/healthz"
  if ! "$CURL_BIN" -fsSk --max-time 10 "$ready_url" >/dev/null 2>&1 &&
     ! "$CURL_BIN" -fsSk --max-time 10 "$health_url" >/dev/null 2>&1; then
    echo "tests/flutter/run.sh: seeded stack ingress not reachable at ${BASE_URL} (run 'make up && make seed' first)" >&2
    emit_log "error" "fail" "seeded stack ingress unreachable"
    append_case_result \
      "flutter:stack:ready" \
      "Flutter verification stack readiness" \
      "stack" \
      "$ready_url" \
      "fail" \
      0 \
      "" \
      "seeded stack ingress unreachable at ${BASE_URL}"
    flush_results_json
    exit 1
  fi
fi

# Resolve non-prod bearer/access token for live integration tests without ever printing it.
LIVE_TOKEN="${HUGO_BEARER_TOKEN:-${HUGO_ACCESS_TOKEN:-}}"
if [ -z "$LIVE_TOKEN" ] && [ "${INTEGRATION_LIVE:-true}" != "false" ] && [ "${INTEGRATION_LIVE:-true}" != "0" ]; then
  if command -v "$GO_BIN" >/dev/null 2>&1; then
    LIVE_TOKEN="$(
      cd "$REPO_ROOT" &&
      HUGO_ENV="$ENV_NAME" HUGO_BASE_URL="$BASE_URL" \
        "$GO_BIN" run ./cmd/hugo dev token --user "$PERSONA" --account "$ACCOUNT_SLUG" 2>/dev/null | tr -d '\r\n'
    )" || LIVE_TOKEN=""
  fi
fi

# Parse discovered integration tests into arrays.
TEST_RELS=()
TEST_NAMES=()
TEST_SCREENS=()
TEST_ROUTES=()
TEST_SLUGS=()
while IFS=$'\t' read -r rel name screen_id route slug; do
  [ -z "$rel" ] && continue
  TEST_RELS+=("$rel")
  TEST_NAMES+=("$name")
  TEST_SCREENS+=("$screen_id")
  TEST_ROUTES+=("$route")
  TEST_SLUGS+=("$slug")
done <<<"$DISCOVERED_TSV"

if [ "${#TEST_RELS[@]}" -eq 0 ]; then
  emit_log "info" "pass" "empty shard selected 0 flutter integration tests"
  flush_results_json
  exit 0
fi

# Verify Flutter binary before running targets.
if ! command -v "$FLUTTER_BIN" >/dev/null 2>&1; then
  echo "tests/flutter/run.sh: flutter binary not found ($FLUTTER_BIN)" >&2
  emit_log "error" "fail" "flutter binary not found"
  exit 1
fi

build_dart_defines() {
  local target_url="$1"
  local shot_dir="$2"
  local shot_path="$3"
  local live_flag="${INTEGRATION_LIVE:-true}"

  DART_DEFINES=(
    "--dart-define=HUGO_VERSION=${BUILDINFO_VERSION}"
    "--dart-define=HUGO_BASE_VERSION=${BUILDINFO_BASE_VERSION}"
    "--dart-define=HUGO_BUILD=${BUILDINFO_BUILD_NUMBER}"
    "--dart-define=HUGO_COMMIT=${BUILDINFO_COMMIT_HASH}"
    "--dart-define=HUGO_SHORT_HASH=${BUILDINFO_SHORT_HASH}"
    "--dart-define=HUGO_BUILD_DATE=${BUILDINFO_BUILD_DATE}"
    "--dart-define=INTEGRATION_LIVE=${live_flag}"
    "--dart-define=HUGO_BASE_URL=${target_url}"
    "--dart-define=HUGO_ACCOUNT_ID=${ACCOUNT_ID}"
    "--dart-define=HUGO_BOT_ID=${BOT_ID}"
    "--dart-define=HUGO_CONVERSATION_ID=${CONVERSATION_ID}"
    "--dart-define=HUGO_SCREENSHOT_DIR=${shot_dir}"
    "--dart-define=HUGO_SCREENSHOT_PATH=${shot_path}"
  )
  if [ -n "$LIVE_TOKEN" ]; then
    DART_DEFINES+=(
      "--dart-define=HUGO_BEARER_TOKEN=${LIVE_TOKEN}"
      "--dart-define=HUGO_ACCESS_TOKEN=${LIVE_TOKEN}"
    )
  fi
}

mkdir -p "$OUT_DIR" "$SCREENSHOTS_DIR"

OVERALL_RC=0

run_desktop_target() {
  if ! command -v "$XVFB_RUN_BIN" >/dev/null 2>&1; then
    echo "tests/flutter/run.sh: xvfb-run not found ($XVFB_RUN_BIN) for Linux desktop target" >&2
    emit_log "error" "fail" "xvfb-run not found"
    return 1
  fi

  local shot_dir="${SCREENSHOTS_DIR}/flutter/linux-desktop"
  mkdir -p "$shot_dir"

  echo "[flutter:linux-desktop] running ${#TEST_RELS[@]} integration tests (hugod=${RESOLVED_HUGOD}, version=${BUILDINFO_VERSION})"
  emit_log "info" "running" "starting linux-desktop integration suite"

  local idx test_rel test_name screen_id route slug shot_path t0 t1 dur rc err_msg log_file
  for idx in "${!TEST_RELS[@]}"; do
    test_rel="${TEST_RELS[$idx]}"
    test_name="${TEST_NAMES[$idx]}"
    screen_id="${TEST_SCREENS[$idx]}"
    route="${TEST_ROUTES[$idx]}"
    slug="${TEST_SLUGS[$idx]}"
    shot_path="${shot_dir}/${slug}.png"
    log_file="${TMP_DIR}/desktop-${idx}.log"
    rm -f "$shot_path" "$log_file"

    build_dart_defines "$BASE_URL" "$shot_dir" "$shot_path"
    t0="$(now_ms)"
    rc=0
    (
      cd "$APP_DIR"
      export HUGOD_BIN="$RESOLVED_HUGOD"
      export HUGO_BASE_URL="$BASE_URL"
      export HUGO_ACCOUNT_ID="$ACCOUNT_ID"
      export HUGO_BOT_ID="$BOT_ID"
      export HUGO_CONVERSATION_ID="$CONVERSATION_ID"
      export HUGO_SCREENSHOT_DIR="$shot_dir"
      export HUGO_SCREENSHOT_PATH="$shot_path"
      if [ "${INTEGRATION_LIVE:-true}" != "false" ] && [ "${INTEGRATION_LIVE:-true}" != "0" ]; then
        export INTEGRATION_LIVE="1"
      else
        export INTEGRATION_LIVE="0"
      fi
      if [ -n "$LIVE_TOKEN" ]; then
        export HUGO_BEARER_TOKEN="$LIVE_TOKEN"
        export HUGO_ACCESS_TOKEN="$LIVE_TOKEN"
      fi

      "$XVFB_RUN_BIN" -a -s "-screen 0 1280x960x24" \
        bash -c '
          set -euo pipefail
          flutter_bin="$1"
          shot_path="$2"
          capture_bin="$3"
          shift 3
          rc=0
          "$flutter_bin" "$@" || rc=$?
          if [ ! -s "$shot_path" ]; then
            if [ -n "$capture_bin" ] && command -v "$capture_bin" >/dev/null 2>&1; then
              "$capture_bin" "$shot_path" >/dev/null 2>&1 || true
            elif command -v import >/dev/null 2>&1 && [ -n "${DISPLAY:-}" ]; then
              import -window root "$shot_path" >/dev/null 2>&1 || true
            fi
          fi
          exit "$rc"
        ' _ "$FLUTTER_BIN" "$shot_path" "$DESKTOP_SCREENSHOT_BIN" \
        test -d linux "${DART_DEFINES[@]}" "integration_test/${test_name}"
    ) >"$log_file" 2>&1 || rc=$?
    t1="$(now_ms)"
    dur=$((t1 - t0))

    err_msg=""
    if [ "$rc" -ne 0 ]; then
      err_msg="$(tail -n 12 "$log_file" | tr '\n' ' ' | cut -c1-400)"
      [ -z "$err_msg" ] && err_msg="flutter desktop test exited ${rc}"
      echo "  [FAIL] linux-desktop ${test_name} (${screen_id}, ${dur}ms)"
      OVERALL_RC=1
    elif [ "$REQUIRE_SCREENSHOTS" = "1" ] && ! verify_png "$shot_path"; then
      rc=1
      err_msg="missing or invalid PNG screenshot at ${shot_path}"
      echo "  [FAIL] linux-desktop ${test_name} (${screen_id}): ${err_msg}"
      OVERALL_RC=1
    else
      echo "  [PASS] linux-desktop ${test_name} (${screen_id}, ${dur}ms)"
    fi

    append_case_result \
      "flutter:linux-desktop:${test_name%.dart}" \
      "Flutter linux-desktop: ${test_name} (${screen_id})" \
      "linux-desktop" \
      "${BASE_URL%/}${route}" \
      "$([ "$rc" -eq 0 ] && printf pass || printf fail)" \
      "$dur" \
      "$shot_path" \
      "$err_msg"
  done
}

RESOLVED_ANDROID_SERIAL=""

resolve_or_start_android_emulator() {
  RESOLVED_ANDROID_SERIAL=""
  if ! command -v "$ADB_BIN" >/dev/null 2>&1; then
    echo "tests/flutter/run.sh: adb not found ($ADB_BIN) for Android emulator target" >&2
    return 1
  fi

  local serial="${ANDROID_SERIAL:-}"
  if [ -z "$serial" ]; then
    serial="$("$ADB_BIN" devices 2>/dev/null | awk '$1 ~ /^emulator-/ && $2 == "device" {print $1; exit}')"
  fi

  if [ -z "$serial" ]; then
    if ! command -v "$EMULATOR_BIN" >/dev/null 2>&1; then
      echo "tests/flutter/run.sh: no running Android emulator and emulator binary not found ($EMULATOR_BIN)" >&2
      return 1
    fi
    local avd="${ANDROID_AVD:-}"
    if [ -z "$avd" ]; then
      avd="$("$EMULATOR_BIN" -list-avds 2>/dev/null | awk 'NF {print $1; exit}')"
    fi
    if [ -z "$avd" ]; then
      echo "tests/flutter/run.sh: no Android AVD configured (set ANDROID_AVD or create an AVD)" >&2
      return 1
    fi
    echo "[flutter:android-emulator] starting Android AVD '${avd}'"
    "$EMULATOR_BIN" -avd "$avd" -no-window -no-audio -no-boot-anim -gpu swiftshader_indirect \
      </dev/null >"${TMP_DIR}/android-emulator.log" 2>&1 &
    STARTED_EMULATOR_PID=$!

    local waited=0
    while [ "$waited" -lt "$ANDROID_BOOT_TIMEOUT_SEC" ]; do
      if ! kill -0 "$STARTED_EMULATOR_PID" >/dev/null 2>&1; then
        echo "tests/flutter/run.sh: Android emulator exited unexpectedly before boot" >&2
        return 1
      fi
      serial="$("$ADB_BIN" devices 2>/dev/null | awk '$1 ~ /^emulator-/ && $2 == "device" {print $1; exit}')"
      if [ -n "$serial" ]; then
        local booted=""
        booted="$("$ADB_BIN" -s "$serial" shell getprop sys.boot_completed 2>/dev/null | tr -d '\r\n' || true)"
        if [ "$booted" = "1" ]; then
          STARTED_EMULATOR_SERIAL="$serial"
          break
        fi
      fi
      sleep "$ANDROID_BOOT_POLL_SEC"
      waited=$((waited + ANDROID_BOOT_POLL_SEC))
    done

    if [ -z "$STARTED_EMULATOR_SERIAL" ]; then
      echo "tests/flutter/run.sh: timed out waiting for Android emulator boot (${ANDROID_BOOT_TIMEOUT_SEC}s)" >&2
      return 1
    fi
  fi

  RESOLVED_ANDROID_SERIAL="$serial"
}

run_android_target() {
  if ! resolve_or_start_android_emulator; then
    emit_log "error" "fail" "android emulator unavailable"
    append_case_result \
      "flutter:android-emulator:device" \
      "Flutter Android emulator availability" \
      "android-emulator" \
      "${BASE_URL}/" \
      "fail" \
      0 \
      "" \
      "android emulator unavailable"
    return 1
  fi
  local serial="$RESOLVED_ANDROID_SERIAL"

  local target_url="${ANDROID_BASE_URL:-$BASE_URL}"
  local shot_dir="${SCREENSHOTS_DIR}/flutter/android-emulator"
  mkdir -p "$shot_dir"

  echo "[flutter:android-emulator] running ${#TEST_RELS[@]} integration tests (serial=${serial}, version=${BUILDINFO_VERSION})"
  emit_log "info" "running" "starting android-emulator integration suite"

  local idx test_rel test_name screen_id route slug shot_path t0 t1 dur rc err_msg log_file
  for idx in "${!TEST_RELS[@]}"; do
    test_rel="${TEST_RELS[$idx]}"
    test_name="${TEST_NAMES[$idx]}"
    screen_id="${TEST_SCREENS[$idx]}"
    route="${TEST_ROUTES[$idx]}"
    slug="${TEST_SLUGS[$idx]}"
    shot_path="${shot_dir}/${slug}.png"
    log_file="${TMP_DIR}/android-${idx}.log"
    rm -f "$shot_path" "$log_file"

    build_dart_defines "$target_url" "$shot_dir" "$shot_path"
    t0="$(now_ms)"
    rc=0
    (
      cd "$APP_DIR"
      export ANDROID_SERIAL="$serial"
      export HUGO_BASE_URL="$target_url"
      export HUGO_ACCOUNT_ID="$ACCOUNT_ID"
      export HUGO_BOT_ID="$BOT_ID"
      export HUGO_CONVERSATION_ID="$CONVERSATION_ID"
      export HUGO_SCREENSHOT_DIR="$shot_dir"
      export HUGO_SCREENSHOT_PATH="$shot_path"
      if [ "${INTEGRATION_LIVE:-true}" != "false" ] && [ "${INTEGRATION_LIVE:-true}" != "0" ]; then
        export INTEGRATION_LIVE="1"
      else
        export INTEGRATION_LIVE="0"
      fi
      if [ -n "$LIVE_TOKEN" ]; then
        export HUGO_BEARER_TOKEN="$LIVE_TOKEN"
        export HUGO_ACCESS_TOKEN="$LIVE_TOKEN"
      fi

      "$FLUTTER_BIN" test -d "$serial" "${DART_DEFINES[@]}" "integration_test/${test_name}"
    ) >"$log_file" 2>&1 || rc=$?

    if [ ! -s "$shot_path" ]; then
      "$ADB_BIN" -s "$serial" exec-out screencap -p >"$shot_path" 2>/dev/null || true
    fi
    t1="$(now_ms)"
    dur=$((t1 - t0))

    err_msg=""
    if [ "$rc" -ne 0 ]; then
      err_msg="$(tail -n 12 "$log_file" | tr '\n' ' ' | cut -c1-400)"
      [ -z "$err_msg" ] && err_msg="flutter android test exited ${rc}"
      echo "  [FAIL] android-emulator ${test_name} (${screen_id}, ${dur}ms)"
      OVERALL_RC=1
    elif [ "$REQUIRE_SCREENSHOTS" = "1" ] && ! verify_png "$shot_path"; then
      rc=1
      err_msg="missing or invalid PNG screenshot at ${shot_path}"
      echo "  [FAIL] android-emulator ${test_name} (${screen_id}): ${err_msg}"
      OVERALL_RC=1
    else
      echo "  [PASS] android-emulator ${test_name} (${screen_id}, ${dur}ms)"
    fi

    append_case_result \
      "flutter:android-emulator:${test_name%.dart}" \
      "Flutter android-emulator: ${test_name} (${screen_id})" \
      "android-emulator" \
      "${target_url%/}${route}" \
      "$([ "$rc" -eq 0 ] && printf pass || printf fail)" \
      "$dur" \
      "$shot_path" \
      "$err_msg"
  done
}

if [ "$RUN_DESKTOP" -eq 1 ]; then
  run_desktop_target || OVERALL_RC=1
fi

if [ "$RUN_ANDROID" -eq 1 ]; then
  run_android_target || OVERALL_RC=1
fi

flush_results_json

if [ "$OVERALL_RC" -eq 0 ]; then
  emit_log "info" "pass" "flutter integration suite passed"
else
  emit_log "error" "fail" "flutter integration suite failed"
fi

exit "$OVERALL_RC"
