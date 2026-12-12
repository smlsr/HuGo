#!/usr/bin/env bash
# Turnkey Google Cloud Build CI driver for HUGO (CR-015, docs/spec/CICD.md).
# Invoked by `.github/workflows/fast.yml` (`cloud-build` job on `ubuntu-slim`) using `GCP_SA`.
#
# Responsibilities:
#   1. Idempotent turnkey bootstrap in GCP project `hugo-517401` (enables cloudbuild/storage APIs
#      if missing, ensures uniform-access GCS staging/cache/logs bucket + lifecycle rules exist,
#      grants storage.objectAdmin + storage.legacyBucketReader, resolves worker/active SA with
#      verified iam.serviceAccounts.actAs or falls back cleanly to project default Cloud Build SA).
#   2. Stages a credential-free copy of the repo (excluding gha-creds-*.json / *creds*.json /
#      heavy untracked directories and scrubbing any .git/config extraheader/userinfo tokens)
#      INCLUDING `.git` and `HUGO/`, uploads source + `plan.json` to GCS, and deletes staged
#      source/plan objects on EXIT once the build completes or cancels.
#   3. Submits `scripts/ci/cloudbuild-ci.yaml` asynchronously (`--async`), writes state file for
#      workflow cancellation, traps INT/TERM to cancel active builds, streams logs, polls until
#      terminal status, downloads JUnit XML + summary artifacts, and fails closed unless SUCCESS.
#
# Modes:
#   scripts/ci/cloudbuild-run.sh [options]
#   scripts/ci/cloudbuild-run.sh --cancel-from-state <state-file>
#   scripts/ci/cloudbuild-run.sh --validate-config [cloudbuild-ci.yaml]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
REDACT_PY="${REPO_ROOT}/scripts/deploy/redact.py"

GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
PROJECT_ID="${HUGO_CLOUDBUILD_PROJECT:-${GCP_PROJECT_ID:-}}"
REGION="${HUGO_CLOUDBUILD_REGION:-us-central1}"
CI_BUCKET="${HUGO_CLOUDBUILD_BUCKET:-}"
BUILD_SA="${HUGO_CLOUDBUILD_SA:-}"
CONFIG_PATH="${HUGO_CLOUDBUILD_CONFIG:-${REPO_ROOT}/scripts/ci/cloudbuild-ci.yaml}"
STATE_FILE="${CLOUDBUILD_STATE_FILE:-${RUNNER_TEMP:-/tmp}/hugo-cloudbuild-state.env}"
ARTIFACTS_DIR="${CLOUDBUILD_ARTIFACTS_DIR:-test-results}"
RUN_KEY="${HUGO_CLOUDBUILD_RUN_KEY:-}"
SAVE_CACHE="${CLOUDBUILD_SAVE_CACHE:-true}"
POLL_INTERVAL="${CLOUDBUILD_POLL_INTERVAL:-5}"
MAX_WAIT_SECONDS="${CLOUDBUILD_MAX_WAIT_SECONDS:-2820}"
SKIP_BOOTSTRAP="${CLOUDBUILD_SKIP_BOOTSTRAP:-0}"
DRY_RUN=0
MODE="run"
CANCEL_STATE_PATH=""

redact_stream() {
  if [ -f "$REDACT_PY" ]; then
    python3 "$REDACT_PY"
  else
    sed -E 's/(Bearer|Basic)[[:space:]]+[^[:space:]]+/\1 [REDACTED]/g'
  fi
}

log_info() {
  printf '[cloudbuild-run] %s\n' "$*"
}

log_err() {
  printf '[cloudbuild-run] ERROR: %s\n' "$*" | redact_stream >&2
}

validate_config() {
  local cfg="$1"
  python3 - "$cfg" <<'PYEOF'
import os, re, sys

cfg_path = sys.argv[1]
if not os.path.isfile(cfg_path):
    raise SystemExit(f"Cloud Build config not found: {cfg_path}")


def strip_scalar(val: str) -> str:
    val = val.strip()
    if len(val) >= 2 and val[0] in ('"', "'"):
        q = val[0]
        end = val.find(q, 1)
        if end != -1:
            return val[1:end]
    return re.sub(r"[ \t]+#.*$", "", val).strip()


def parse_cloudbuild_yaml_fallback(path: str) -> dict:
    """Zero-dependency fallback parser for scripts/ci/cloudbuild-ci.yaml on ubuntu-slim."""
    doc: dict = {"options": {}, "substitutions": {}, "steps": []}
    section = None
    cur_step = None
    step_list = None
    with open(path, "r", encoding="utf-8") as fh:
        for raw in fh:
            line = raw.rstrip("\r\n")
            stripped = line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            indent = len(line) - len(line.lstrip(" "))
            if indent == 0:
                cur_step = None
                step_list = None
                if ":" in stripped:
                    k, v = stripped.split(":", 1)
                    k = k.strip()
                    v = strip_scalar(v)
                    if k in ("options", "substitutions", "steps") and not v:
                        section = k
                    else:
                        section = None
                        doc[k] = v
                else:
                    section = None
            elif section in ("options", "substitutions") and indent == 2 and ":" in stripped:
                k, v = stripped.split(":", 1)
                doc[section][k.strip()] = strip_scalar(v)
            elif section == "steps":
                if indent == 2 and stripped.startswith("- "):
                    cur_step = {"args": [], "env": []}
                    doc["steps"].append(cur_step)
                    step_list = None
                    rest = stripped[2:].strip()
                    if ":" in rest:
                        k, v = rest.split(":", 1)
                        cur_step[k.strip()] = strip_scalar(v)
                elif cur_step is not None and indent == 4:
                    if stripped in ("args:", "env:"):
                        step_list = stripped[:-1]
                    elif ":" in stripped:
                        step_list = None
                        k, v = stripped.split(":", 1)
                        cur_step[k.strip()] = strip_scalar(v)
                elif cur_step is not None and indent == 6 and step_list and stripped.startswith("- "):
                    cur_step[step_list].append(strip_scalar(stripped[2:]))
    return doc


try:
    import yaml  # type: ignore
    with open(cfg_path, "r", encoding="utf-8") as fh:
        doc = yaml.safe_load(fh)
except ModuleNotFoundError:
    doc = parse_cloudbuild_yaml_fallback(cfg_path)

if not isinstance(doc, dict):
    raise SystemExit(f"{cfg_path} must be a YAML mapping")

timeout = str(doc.get("timeout", ""))
if not timeout.endswith("s") or not timeout[:-1].isdigit() or int(timeout[:-1]) < 600:
    raise SystemExit(f"{cfg_path} timeout must be >=600s duration string (e.g. '2700s'), got {timeout!r}")

if "logsBucket" in doc:
    raise SystemExit(f"{cfg_path} must omit logsBucket because cloudbuild-run.sh passes --gcs-log-dir")

opts = doc.get("options") or {}
mt = str(opts.get("machineType", ""))
if mt not in ("E2_HIGHCPU_8", "E2_HIGHCPU_32", "N1_HIGHCPU_8", "N1_HIGHCPU_32"):
    raise SystemExit(f"{cfg_path} options.machineType must be a high-CPU Cloud Build machine type, got {mt!r}")

if opts.get("logging") != "GCS_ONLY":
    raise SystemExit(f"{cfg_path} options.logging must be 'GCS_ONLY', got {opts.get('logging')!r}")

subs = doc.get("substitutions") or {}
for req_sub in ("_CI_BUCKET", "_RUN_KEY", "_PLAN_URI", "_ARTIFACTS_URI", "_CACHE_PREFIX", "_VERSION", "_SAVE_CACHE"):
    if req_sub not in subs:
        raise SystemExit(f"{cfg_path} missing required substitution {req_sub}")

steps = doc.get("steps") or []
if not isinstance(steps, list) or not steps:
    raise SystemExit(f"{cfg_path} must declare at least one step")

worker_found = False
for step in steps:
    args = step.get("args") or []
    if any("scripts/ci/cloudbuild-worker.sh" in str(a) for a in args):
        worker_found = True
        break
if not worker_found:
    raise SystemExit(f"{cfg_path} must invoke scripts/ci/cloudbuild-worker.sh")

print(f"[cloudbuild-run] config valid: {cfg_path} (machineType={mt}, timeout={timeout})")
PYEOF
}

# Parse safe KEY=VALUE state file without evaluating arbitrary shell expressions.
read_state_var() {
  local file="$1" key="$2"
  awk -F= -v k="$key" '$1 == k { sub(/^[^=]*=/, ""); print; exit }' "$file" 2>/dev/null || true
}

cancel_build_if_active() {
  local bid="$1" proj="$2" reg="$3"
  [ -n "$bid" ] && [ -n "$proj" ] && [ -n "$reg" ] || return 0

  local status=""
  status="$("$GCLOUD_BIN" builds describe "$bid" --project="$proj" --region="$reg" --format="value(status)" 2>/dev/null | tr -d '[:space:]' || true)"
  case "$status" in
    SUCCESS|FAILURE|INTERNAL_ERROR|TIMEOUT|CANCELLED|EXPIRED)
      log_info "build ${bid} already in terminal state (${status}); no cancel needed"
      return 0
      ;;
  esac

  log_info "cancelling active Cloud Build ${bid} (project=${proj}, region=${reg}, status=${status:-unknown})"
  local err=""
  if ! err="$("$GCLOUD_BIN" builds cancel "$bid" --project="$proj" --region="$reg" --quiet 2>&1)"; then
    log_err "cancel for ${bid} returned non-zero (may have already completed): ${err}"
  fi
  return 0
}

while [ $# -gt 0 ]; do
  case "$1" in
    --project) PROJECT_ID="${2:?missing --project value}"; shift 2 ;;
    --region) REGION="${2:?missing --region value}"; shift 2 ;;
    --bucket) CI_BUCKET="${2:?missing --bucket value}"; shift 2 ;;
    --service-account) BUILD_SA="${2:?missing --service-account value}"; shift 2 ;;
    --config) CONFIG_PATH="${2:?missing --config value}"; shift 2 ;;
    --state-file) STATE_FILE="${2:?missing --state-file value}"; shift 2 ;;
    --artifacts-dir) ARTIFACTS_DIR="${2:?missing --artifacts-dir value}"; shift 2 ;;
    --run-key) RUN_KEY="${2:?missing --run-key value}"; shift 2 ;;
    --dry-run) DRY_RUN=1; shift ;;
    --skip-bootstrap) SKIP_BOOTSTRAP=1; shift ;;
    --cancel-from-state)
      MODE="cancel"
      CANCEL_STATE_PATH="${2:?missing --cancel-from-state path}"
      shift 2
      ;;
    --validate-config)
      MODE="validate"
      if [ $# -ge 2 ] && [[ "${2}" != --* ]]; then
        CONFIG_PATH="$2"
        shift 2
      else
        shift
      fi
      ;;
    *)
      printf 'cloudbuild-run.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

if [ "$MODE" = "validate" ]; then
  validate_config "$CONFIG_PATH"
  exit 0
fi

if [ "$MODE" = "cancel" ]; then
  if [ ! -f "$CANCEL_STATE_PATH" ]; then
    log_info "no state file at ${CANCEL_STATE_PATH}; nothing to cancel"
    exit 0
  fi
  st_bid="$(read_state_var "$CANCEL_STATE_PATH" "BUILD_ID")"
  st_proj="$(read_state_var "$CANCEL_STATE_PATH" "PROJECT_ID")"
  st_reg="$(read_state_var "$CANCEL_STATE_PATH" "REGION")"
  cancel_build_if_active "$st_bid" "$st_proj" "$st_reg"
  exit 0
fi

# Resolve GCP project ID safely (never echoing credential contents).
resolve_project_id() {
  if [ -n "$PROJECT_ID" ]; then
    printf '%s\n' "$PROJECT_ID"
    return 0
  fi
  local creds_file="${GOOGLE_APPLICATION_CREDENTIALS:-${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-}}"
  if [ -n "$creds_file" ] && [ -r "$creds_file" ]; then
    local from_creds=""
    from_creds="$(python3 - "$creds_file" <<'PYEOF' 2>/dev/null || true
import json, sys
try:
    data = json.load(open(sys.argv[1], encoding="utf-8"))
    pid = str(data.get("project_id") or "").strip()
    if pid:
        print(pid)
except Exception:
    pass
PYEOF
)"
    if [ -n "$from_creds" ]; then
      printf '%s\n' "$from_creds"
      return 0
    fi
  fi
  if command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
    local from_gcloud=""
    from_gcloud="$("$GCLOUD_BIN" config get-value project 2>/dev/null | tr -d '[:space:]' || true)"
    if [ -n "$from_gcloud" ] && [ "$from_gcloud" != "(unset)" ]; then
      printf '%s\n' "$from_gcloud"
      return 0
    fi
  fi
  printf 'hugo-517401\n'
}

resolve_active_sa_email() {
  local creds_file="${GOOGLE_APPLICATION_CREDENTIALS:-${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-}}"
  if [ -n "$creds_file" ] && [ -r "$creds_file" ]; then
    local from_creds=""
    from_creds="$(python3 - "$creds_file" <<'PYEOF' 2>/dev/null || true
import json, sys
try:
    data = json.load(open(sys.argv[1], encoding="utf-8"))
    em = str(data.get("client_email") or "").strip()
    if em:
        print(em)
except Exception:
    pass
PYEOF
)"
    if [ -n "$from_creds" ]; then
      printf '%s\n' "$from_creds"
      return 0
    fi
  fi
  if command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
    "$GCLOUD_BIN" auth list --filter="status:ACTIVE" --format="value(account)" 2>/dev/null | head -n 1 | tr -d '[:space:]' || true
  fi
}

extract_sa_project() {
  local email="$1"
  if [[ "$email" =~ ^[^@]+@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
    printf '%s\n' "${BASH_REMATCH[1]}"
  else
    printf '%s\n' "$PROJECT_ID"
  fi
}

sa_cloudbuild_resource() {
  local email="$1"
  local sa_proj
  sa_proj="$(extract_sa_project "$email")"
  printf 'projects/%s/serviceAccounts/%s\n' "$sa_proj" "$email"
}

PROJECT_ID="$(resolve_project_id)"
if ! [[ "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  log_err "invalid GCP project_id: ${PROJECT_ID}"
  exit 2
fi

if ! [[ "$REGION" =~ ^[a-z]+-[a-z]+[0-9]+$ ]]; then
  log_err "invalid GCP region: ${REGION}"
  exit 2
fi

if [ -z "$CI_BUCKET" ]; then
  CI_BUCKET="${PROJECT_ID}-hugo-ci-cache"
fi
if ! [[ "$CI_BUCKET" =~ ^[a-z0-9][a-z0-9._-]{1,61}[a-z0-9]$ ]]; then
  log_err "invalid GCS bucket name: ${CI_BUCKET}"
  exit 2
fi

validate_config "$CONFIG_PATH" >/dev/null

WORK_TMP="$(mktemp -d "${TMPDIR:-/tmp}/hugo-cb-run.XXXXXX")"
BUILD_ID=""
LOG_STREAM_PID=""
CANCELLED_BY_SIGNAL=0
STAGING_SRC_URI=""
STAGING_PLAN_URI=""
STAGING_SRC_UPLOADED=0
STAGING_PLAN_UPLOADED=0

cleanup_tmp() {
  if [ "$STAGING_SRC_UPLOADED" -eq 1 ] && [ -n "$STAGING_SRC_URI" ]; then
    "$GCLOUD_BIN" storage rm --quiet "$STAGING_SRC_URI" >/dev/null 2>&1 || true
    STAGING_SRC_UPLOADED=0
  fi
  if [ "$STAGING_PLAN_UPLOADED" -eq 1 ] && [ -n "$STAGING_PLAN_URI" ]; then
    "$GCLOUD_BIN" storage rm --quiet "$STAGING_PLAN_URI" >/dev/null 2>&1 || true
    STAGING_PLAN_UPLOADED=0
  fi
  rm -rf "$WORK_TMP"
}

on_signal() {
  CANCELLED_BY_SIGNAL=1
  if [ -n "$LOG_STREAM_PID" ]; then
    kill "$LOG_STREAM_PID" 2>/dev/null || true
  fi
  if [ -n "$BUILD_ID" ]; then
    cancel_build_if_active "$BUILD_ID" "$PROJECT_ID" "$REGION" || true
  fi
  cleanup_tmp
  exit 130
}

trap cleanup_tmp EXIT
trap on_signal INT TERM

# Resolve git version/base metadata cleanly.
if [ -z "${VERSION:-}" ]; then
  eval "$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --env)"
fi
BASE_REF="${BASE_REF:-origin/main}"
CALLER_EVENT_NAME="${CALLER_EVENT_NAME:-${GITHUB_EVENT_NAME:-pull_request}}"
PR_BODY="${PR_BODY:-}"
SEGMENTS_JSON="${SEGMENTS_JSON:-[]}"
MATRIX_JSON="${MATRIX_JSON:-[]}"
CHANGED_GO_DIRS="${CHANGED_GO_DIRS:-[\"*\"]}"

short_sha="${COMMIT_HASH:-$(git -C "$REPO_ROOT" rev-parse --short=9 HEAD 2>/dev/null || printf 'unknown')}"
short_sha="${short_sha:0:9}"
if [ -z "$RUN_KEY" ]; then
  ts="$(date -u +%Y%m%d%H%M%S)"
  RUN_KEY="gh-${GITHUB_RUN_ID:-local}-${GITHUB_RUN_ATTEMPT:-1}-${short_sha}-${ts}"
fi
RUN_KEY="$(printf '%s' "$RUN_KEY" | tr '[:upper:]' '[:lower:]' | sed -E 's/[^a-z0-9._-]+/-/g')"

STAGING_SRC_URI="gs://${CI_BUCKET}/staging/${RUN_KEY}-source.tar.gz"
STAGING_PLAN_URI="gs://${CI_BUCKET}/staging/${RUN_KEY}-plan.json"
LOGS_URI="gs://${CI_BUCKET}/logs/${RUN_KEY}"
ARTIFACTS_URI="gs://${CI_BUCKET}/artifacts/${RUN_KEY}"
CACHE_PREFIX="gs://${CI_BUCKET}/caches"

# Write plan.json and validate matrix is non-empty (re-deriving matrix from SEGMENTS_JSON
# via scripts/ci/plan.py if MATRIX_JSON was omitted/empty as defense in depth).
PLAN_LOCAL="${WORK_TMP}/plan.json"
export PROJECT_ID REGION CI_BUCKET RUN_KEY ARTIFACTS_URI CACHE_PREFIX REPO_ROOT
export VERSION BASE_VERSION BUILD_NUMBER COMMIT_HASH BUILD_DATE
export BASE_REF CALLER_EVENT_NAME PR_BODY SEGMENTS_JSON MATRIX_JSON CHANGED_GO_DIRS
python3 - "$PLAN_LOCAL" <<'PYEOF'
import json, os, subprocess, sys

out_path = sys.argv[1]
segments = json.loads(os.environ.get("SEGMENTS_JSON", "[]") or "[]")
raw_matrix = (os.environ.get("MATRIX_JSON", "") or "").strip()
matrix = json.loads(raw_matrix) if raw_matrix else []
changed_go_dirs = json.loads(os.environ.get("CHANGED_GO_DIRS", '["*"]') or '["*"]')

if (
    (not isinstance(matrix, list) or len(matrix) == 0)
    and isinstance(segments, list)
    and any(s != "spec" for s in segments)
):
    repo_root = os.environ.get("REPO_ROOT", "")
    plan_py = os.path.join(repo_root, "scripts", "ci", "plan.py")
    seg_yaml = os.path.join(repo_root, "scripts", "ci", "segments.yaml")
    if os.path.isfile(plan_py) and os.path.isfile(seg_yaml):
        res = subprocess.run(
            [
                sys.executable,
                plan_py,
                "--segments-json",
                json.dumps(segments, separators=(",", ":")),
                "--segments-file",
                seg_yaml,
                "--max-lanes",
                "4",
                "--exclude-spec",
            ],
            capture_output=True,
            text=True,
            check=True,
        )
        matrix = json.loads(res.stdout)

if not isinstance(matrix, list) or len(matrix) == 0:
    raise SystemExit("MATRIX_JSON must be a non-empty JSON list of planned lanes")

plan = {
    "version": os.environ.get("VERSION", ""),
    "base_version": os.environ.get("BASE_VERSION", ""),
    "build_number": os.environ.get("BUILD_NUMBER", ""),
    "commit_hash": os.environ.get("COMMIT_HASH", ""),
    "build_date": os.environ.get("BUILD_DATE", ""),
    "base_ref": os.environ.get("BASE_REF", "origin/main"),
    "caller_event_name": os.environ.get("CALLER_EVENT_NAME", "pull_request"),
    "pr_body": os.environ.get("PR_BODY", ""),
    "github_repository": os.environ.get("GITHUB_REPOSITORY", ""),
    "github_ref": os.environ.get("GITHUB_REF", ""),
    "project_id": os.environ.get("PROJECT_ID", ""),
    "region": os.environ.get("REGION", ""),
    "ci_bucket": os.environ.get("CI_BUCKET", ""),
    "run_key": os.environ.get("RUN_KEY", ""),
    "artifacts_uri": os.environ.get("ARTIFACTS_URI", ""),
    "cache_prefix": os.environ.get("CACHE_PREFIX", ""),
    "segments": segments,
    "matrix": matrix,
    "changed_go_dirs": changed_go_dirs,
}

with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(plan, fh, indent=2)
    fh.write("\n")
PYEOF

# Ensure base ref exists in `.git` before staging so openapi-sync/spec diff checks work inside Cloud Build.
if [ -d "${REPO_ROOT}/.git" ] && [[ "$BASE_REF" == origin/* ]]; then
  branch_name="${BASE_REF#origin/}"
  if ! git -C "$REPO_ROOT" rev-parse --verify --quiet "${BASE_REF}^{commit}" >/dev/null 2>&1; then
    git -C "$REPO_ROOT" fetch --no-tags origin "${branch_name}:refs/remotes/${BASE_REF}" >/dev/null 2>&1 || true
  fi
fi

# Package a credential-free staging tarball INCLUDING `.git` and `HUGO/`, excluding any GHA/GCP
# credential JSON files, local secrets, and heavy untracked build caches, and scrubbing all
# credentials (http.*.extraheader, credential.*, embedded URL userinfo) from the staged `.git/config`
# without ever mutating the caller's live `$REPO_ROOT/.git/config`.
STAGE_DIR="${WORK_TMP}/stage-repo"
mkdir -p "$STAGE_DIR"

extra_excludes=()
for cred_env in "${GOOGLE_APPLICATION_CREDENTIALS:-}" "${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-}"; do
  if [ -n "$cred_env" ]; then
    cred_abs="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$cred_env" 2>/dev/null || true)"
    repo_abs="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$REPO_ROOT" 2>/dev/null || true)"
    if [ -n "$cred_abs" ] && [ -n "$repo_abs" ] && [[ "$cred_abs" == "${repo_abs}/"* ]]; then
      rel_cred="./${cred_abs#${repo_abs}/}"
      extra_excludes+=(--exclude="$rel_cred")
    fi
  fi
done

tar -C "$REPO_ROOT" \
  --exclude='./gha-creds-*.json' \
  --exclude='*/gha-creds-*.json' \
  --exclude='./*creds*.json' \
  --exclude='*/*creds*.json' \
  --exclude='./.env' \
  --exclude='./config/local.env' \
  --exclude='./node_modules' \
  --exclude='*/node_modules' \
  --exclude='./.local' \
  --exclude='./dist' \
  --exclude='./test-results' \
  --exclude='./verification' \
  --exclude='./.dart_tool' \
  --exclude='*/.dart_tool' \
  --exclude='./.terraform' \
  --exclude='*/.terraform' \
  --exclude='./apps/hugo_app/build' \
  --exclude='./RESULT.json' \
  --exclude='./.tmp' \
  "${extra_excludes[@]+"${extra_excludes[@]}"}" \
  -cf - . | tar -C "$STAGE_DIR" -xf -

# Scrub credential headers, credential helpers, and embedded URL userinfo from staged `.git/config`
# and fail closed if any credential artifact remains inside the staged tree.
python3 - "$STAGE_DIR" <<'PYEOF'
import os, re, sys

stage_dir = sys.argv[1]
git_cfg = os.path.join(stage_dir, ".git", "config")

if os.path.isfile(git_cfg):
    raw_lines = open(git_cfg, "r", encoding="utf-8", errors="replace").read().splitlines()
    out_lines = []
    cur_section = ""
    skip_section = False
    userinfo_re = re.compile(r"(https?://)([^/@\s]+)@")

    for line in raw_lines:
        stripped = line.strip()
        sec_m = re.match(r"^\[([^\]]+)\]$", stripped)
        if sec_m:
            cur_section = sec_m.group(1).strip()
            sec_lower = cur_section.lower()
            # Drop credential.* sections and url.* insteadOf sections that embed credentials.
            skip_section = sec_lower.startswith("credential") or (
                sec_lower.startswith("url ") and "@" in cur_section
            )
            if not skip_section:
                out_lines.append(line)
            continue

        if skip_section:
            continue

        key_m = re.match(r"^([A-Za-z0-9._-]+)\s*=\s*(.*)$", stripped)
        if key_m:
            k_lower = key_m.group(1).lower()
            val = key_m.group(2)
            # Strip GitHub Actions `http.*.extraheader` / `extraheader` tokens and any credential keys.
            if k_lower == "extraheader" or k_lower.endswith(".extraheader"):
                continue
            if k_lower in ("insteadOf".lower(), "pushInsteadOf".lower()) and "@" in val:
                continue
            # Strip embedded userinfo from remote URLs while keeping host/path intact.
            if k_lower in ("url", "pushurl") and userinfo_re.search(val):
                line = userinfo_re.sub(r"\1", line)

        out_lines.append(line)

    scrubbed = "\n".join(out_lines) + "\n"
    with open(git_cfg, "w", encoding="utf-8") as fh:
        fh.write(scrubbed)

    # Fail-closed verification: ensure no credential tokens survived in staged `.git/config`.
    for bad_pat in (
        r"(?i)extraheader",
        r"(?i)authorization\s*:",
        r"(?i)x-access-token",
        r"\bgh[psou]_[A-Za-z0-9_]{10,}\b",
        r"BEGIN [A-Z ]*PRIVATE KEY",
    ):
        if re.search(bad_pat, scrubbed):
            raise SystemExit(f"staged .git/config still matched forbidden credential pattern: {bad_pat}")

# Verify no gha-creds-*.json or service account key JSON was staged.
for root, _dirs, files in os.walk(stage_dir):
    if "/.git/" in root or root.endswith("/.git"):
        continue
    for name in files:
        low = name.lower()
        if low.startswith("gha-creds-") or ("creds" in low and low.endswith(".json")):
            raise SystemExit(f"refusing to archive credential file into Cloud Build source: {os.path.join(root, name)}")
PYEOF

SOURCE_LOCAL="${WORK_TMP}/source.tar.gz"
tar -C "$STAGE_DIR" -czf "$SOURCE_LOCAL" .
rm -rf "$STAGE_DIR"

if [ "$DRY_RUN" -eq 1 ]; then
  log_info "dry-run OK: project=${PROJECT_ID} region=${REGION} bucket=gs://${CI_BUCKET} run_key=${RUN_KEY} source=$(wc -c < "$SOURCE_LOCAL" | tr -d '[:space:]')B"
  exit 0
fi

if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
  log_err "gcloud CLI not found (${GCLOUD_BIN})"
  exit 1
fi

# Helper: grant both objectAdmin and legacyBucketReader (storage.buckets.get) on the CI bucket.
grant_bucket_iam() {
  local sa_email="$1"
  [ -n "$sa_email" ] || return 0
  local role
  for role in roles/storage.objectAdmin roles/storage.legacyBucketReader; do
    "$GCLOUD_BIN" storage buckets add-iam-policy-binding "gs://${CI_BUCKET}" \
      --member="serviceAccount:${sa_email}" \
      --role="$role" \
      --project="$PROJECT_ID" \
      --quiet >/dev/null 2>&1 || true
  done
}

# Verify whether the active identity holds iam.serviceAccounts.actAs on target_sa.
# Returns: 0 = verified granted, 1 = definitively denied, 2 = indeterminate (API unavailable).
test_act_as_permission() {
  local target_sa="$1"
  local had_e=0
  case $- in *e*) had_e=1 ;; esac
  if [ -n "${CLOUDBUILD_TEST_ACT_AS_CMD:-}" ]; then
    local hook_rc=0
    set +e
    bash -c "${CLOUDBUILD_TEST_ACT_AS_CMD}" _ "$target_sa" >/dev/null 2>&1
    hook_rc=$?
    [ "$had_e" -eq 1 ] && set -e
    return "$hook_rc"
  fi

  local token=""
  token="$("$GCLOUD_BIN" auth print-access-token 2>/dev/null | tr -d '[:space:]' || true)"
  if [ -z "$token" ]; then
    return 2
  fi

  local rc=0
  set +e
  python3 - "$target_sa" "$token" <<'PYEOF' >/dev/null 2>&1
import json, sys, urllib.error, urllib.parse, urllib.request

target_sa, token = sys.argv[1], sys.argv[2]
url = f"https://iam.googleapis.com/v1/projects/-/serviceAccounts/{urllib.parse.quote(target_sa, safe='')}:testIamPermissions"
payload = json.dumps({"permissions": ["iam.serviceAccounts.actAs"]}).encode("utf-8")
req = urllib.request.Request(
    url,
    data=payload,
    method="POST",
    headers={
        "Authorization": f"Bearer {token}",
        "Content-Type": "application/json",
    },
)
try:
    with urllib.request.urlopen(req, timeout=10) as resp:
        body = json.loads(resp.read().decode("utf-8"))
        perms = body.get("permissions") or []
        sys.exit(0 if "iam.serviceAccounts.actAs" in perms else 1)
except urllib.error.HTTPError as exc:
    if exc.code == 403:
        sys.exit(1)
    sys.exit(2)
except Exception:
    sys.exit(2)
PYEOF
  rc=$?
  [ "$had_e" -eq 1 ] && set -e
  return "$rc"
}

# Attempt idempotent roles/iam.serviceAccountUser grant (when needed) and confirm actAs.
ensure_act_as() {
  local target_sa="$1" active_sa="$2"
  local test_rc=0 had_e=0
  case $- in *e*) had_e=1 ;; esac
  set +e
  test_act_as_permission "$target_sa"
  test_rc=$?
  [ "$had_e" -eq 1 ] && set -e
  if [ "$test_rc" -eq 0 ]; then
    return 0
  fi

  local bind_ok=0
  if [ -n "$active_sa" ]; then
    local target_proj
    target_proj="$(extract_sa_project "$target_sa")"
    if "$GCLOUD_BIN" iam service-accounts add-iam-policy-binding "$target_sa" \
      --project="$target_proj" \
      --member="serviceAccount:${active_sa}" \
      --role="roles/iam.serviceAccountUser" \
      --quiet >/dev/null 2>&1; then
      bind_ok=1
    fi
  fi

  set +e
  test_act_as_permission "$target_sa"
  test_rc=$?
  [ "$had_e" -eq 1 ] && set -e
  if [ "$test_rc" -eq 0 ]; then
    return 0
  fi
  if [ "$test_rc" -eq 2 ] && [ "$bind_ok" -eq 1 ]; then
    return 0
  fi
  return 1
}

# Turnkey idempotent bootstrap: enable Cloud Build + Storage APIs, ensure GCS bucket + lifecycle,
# and resolve execution service account with verified actAs (or fallback to project default Cloud Build SA).
ACTIVE_SA_EMAIL="$(resolve_active_sa_email)"
BUILD_SA_EMAIL=""
BUILD_SA_RESOURCE=""
BUCKET_CREATED=0

bootstrap_gcp() {
  local enabled_raw="" missing_apis=() api err=""
  enabled_raw="$("$GCLOUD_BIN" services list --enabled --project="$PROJECT_ID" --format="value(config.name)" 2>/dev/null || true)"
  for api in cloudbuild.googleapis.com storage.googleapis.com; do
    if ! printf '%s\n' "$enabled_raw" | grep -Fxq "$api"; then
      missing_apis+=("$api")
    fi
  done
  if [ "${#missing_apis[@]}" -gt 0 ]; then
    log_info "enabling GCP API(s) on ${PROJECT_ID}: ${missing_apis[*]}"
    if ! err="$("$GCLOUD_BIN" services enable "${missing_apis[@]}" --project="$PROJECT_ID" --quiet 2>&1)"; then
      log_err "unable to enable ${missing_apis[*]} (continuing if already active): ${err}"
    fi
  fi

  if ! "$GCLOUD_BIN" storage buckets describe "gs://${CI_BUCKET}" --project="$PROJECT_ID" --format="value(name)" >/dev/null 2>&1; then
    log_info "creating Cloud Build CI cache/staging bucket gs://${CI_BUCKET} in ${REGION}"
    if err="$("$GCLOUD_BIN" storage buckets create "gs://${CI_BUCKET}" \
      --project="$PROJECT_ID" \
      --location="$REGION" \
      --uniform-bucket-level-access \
      --public-access-prevention \
      --quiet 2>&1)"; then
      BUCKET_CREATED=1
    else
      # Handle concurrent creation race cleanly.
      if ! "$GCLOUD_BIN" storage buckets describe "gs://${CI_BUCKET}" --project="$PROJECT_ID" --format="value(name)" >/dev/null 2>&1; then
        log_err "failed to create bucket gs://${CI_BUCKET}: ${err}"
        exit 1
      fi
    fi
  fi

  if [ "$BUCKET_CREATED" -eq 1 ]; then
    local lc_json="${WORK_TMP}/lifecycle.json"
    cat > "$lc_json" <<'JSONEOF'
{
  "rule": [
    {
      "action": { "type": "Delete" },
      "condition": {
        "age": 14,
        "matchesPrefix": ["staging/", "logs/", "artifacts/"]
      }
    },
    {
      "action": { "type": "Delete" },
      "condition": {
        "age": 30,
        "matchesPrefix": ["caches/"]
      }
    }
  ]
}
JSONEOF
    "$GCLOUD_BIN" storage buckets update "gs://${CI_BUCKET}" \
      --lifecycle-file="$lc_json" \
      --project="$PROJECT_ID" \
      --quiet >/dev/null 2>&1 || true
  fi
}

resolve_build_service_account() {
  local requested="${BUILD_SA}"
  if [ "$requested" = "default" ]; then
    BUILD_SA_EMAIL=""
    BUILD_SA_RESOURCE=""
    return 0
  fi

  if [ -n "$requested" ]; then
    if [[ "$requested" =~ compute@developer\.gserviceaccount\.com$ ]]; then
      log_err "refusing default Compute Engine service account for Cloud Build execution"
      exit 2
    fi
    local req_email="" req_resource=""
    if [[ "$requested" == projects/*/serviceAccounts/* ]]; then
      req_resource="$requested"
      req_email="${requested##*/}"
    else
      req_email="$requested"
      req_resource="$(sa_cloudbuild_resource "$requested")"
    fi
    if ! ensure_act_as "$req_email" "$ACTIVE_SA_EMAIL"; then
      log_err "active identity (${ACTIVE_SA_EMAIL:-unknown}) lacks iam.serviceAccounts.actAs on explicitly configured build SA ${req_email}; grant roles/iam.serviceAccountUser"
      exit 1
    fi
    BUILD_SA_EMAIL="$req_email"
    BUILD_SA_RESOURCE="$req_resource"
    return 0
  fi

  # 1. Prefer dedicated Terraform-managed worker SA when present and actAs is granted.
  local dedicated="hugo-ci-cloudbuild@${PROJECT_ID}.iam.gserviceaccount.com"
  if "$GCLOUD_BIN" iam service-accounts describe "$dedicated" --project="$PROJECT_ID" --format="value(email)" >/dev/null 2>&1; then
    if ensure_act_as "$dedicated" "$ACTIVE_SA_EMAIL"; then
      BUILD_SA_EMAIL="$dedicated"
      BUILD_SA_RESOURCE="$(sa_cloudbuild_resource "$dedicated")"
      return 0
    fi
    log_info "dedicated worker SA ${dedicated} exists but active identity lacks iam.serviceAccounts.actAs; trying fallback"
  fi

  # 2. Fallback for fresh projects before Terraform apply: active non-compute GCP_SA (cross-project aware)
  #    when self-actAs is verified.
  if [[ "$ACTIVE_SA_EMAIL" == *.iam.gserviceaccount.com ]] && ! [[ "$ACTIVE_SA_EMAIL" =~ compute@developer\.gserviceaccount\.com$ ]]; then
    if ensure_act_as "$ACTIVE_SA_EMAIL" "$ACTIVE_SA_EMAIL"; then
      BUILD_SA_EMAIL="$ACTIVE_SA_EMAIL"
      BUILD_SA_RESOURCE="$(sa_cloudbuild_resource "$ACTIVE_SA_EMAIL")"
      return 0
    fi
    log_info "active SA ${ACTIVE_SA_EMAIL} lacks iam.serviceAccounts.actAs on itself; falling back to project default Cloud Build SA"
  fi

  # 3. Graceful fallback: omit --service-account so Cloud Build uses <project-number>@cloudbuild.gserviceaccount.com.
  BUILD_SA_EMAIL=""
  BUILD_SA_RESOURCE=""
}

if [ "$SKIP_BOOTSTRAP" != "1" ]; then
  bootstrap_gcp
fi
resolve_build_service_account

if [ "$SKIP_BOOTSTRAP" != "1" ]; then
  if [ -n "$BUILD_SA_EMAIL" ]; then
    grant_bucket_iam "$BUILD_SA_EMAIL"
    if [ -n "$ACTIVE_SA_EMAIL" ] && [ "$ACTIVE_SA_EMAIL" != "$BUILD_SA_EMAIL" ]; then
      grant_bucket_iam "$ACTIVE_SA_EMAIL"
    fi
  else
    # When omitting --service-account, grant bucket objectAdmin + legacyBucketReader to the
    # project's default Cloud Build service account so GCS_ONLY logs and cache access work.
    proj_num="$("$GCLOUD_BIN" projects describe "$PROJECT_ID" --format="value(projectNumber)" 2>/dev/null | tr -d '[:space:]' || true)"
    if [[ "$proj_num" =~ ^[0-9]+$ ]]; then
      grant_bucket_iam "${proj_num}@cloudbuild.gserviceaccount.com"
    fi
    if [ -n "$ACTIVE_SA_EMAIL" ]; then
      grant_bucket_iam "$ACTIVE_SA_EMAIL"
    fi
  fi
fi

# Upload credential-free source archive and plan JSON to GCS.
log_info "uploading source archive and plan to gs://${CI_BUCKET}/staging/${RUN_KEY}-*"
if ! err="$("$GCLOUD_BIN" storage cp --quiet "$SOURCE_LOCAL" "$STAGING_SRC_URI" 2>&1)"; then
  log_err "failed to upload source archive: ${err}"
  exit 1
fi
STAGING_SRC_UPLOADED=1
if ! err="$("$GCLOUD_BIN" storage cp --quiet "$PLAN_LOCAL" "$STAGING_PLAN_URI" 2>&1)"; then
  log_err "failed to upload plan.json: ${err}"
  exit 1
fi
STAGING_PLAN_UPLOADED=1

# Submit Cloud Build asynchronously so we immediately record BUILD_ID for clean cancellation.
substitutions="_CI_BUCKET=${CI_BUCKET},_RUN_KEY=${RUN_KEY},_PLAN_URI=${STAGING_PLAN_URI},_ARTIFACTS_URI=${ARTIFACTS_URI},_CACHE_PREFIX=${CACHE_PREFIX},_VERSION=${VERSION},_SAVE_CACHE=${SAVE_CACHE}"

submit_args=(
  builds submit "$STAGING_SRC_URI"
  "--project=${PROJECT_ID}"
  "--region=${REGION}"
  "--config=${CONFIG_PATH}"
  "--gcs-log-dir=${LOGS_URI}"
  "--async"
  "--format=value(id)"
  "--substitutions=${substitutions}"
  "--quiet"
)
if [ -n "$BUILD_SA_RESOURCE" ]; then
  submit_args+=("--service-account=${BUILD_SA_RESOURCE}")
fi

log_info "submitting Cloud Build (project=${PROJECT_ID}, region=${REGION}, run_key=${RUN_KEY}, sa=${BUILD_SA_RESOURCE:-project-default})"
submit_err_file="${WORK_TMP}/submit.err"
if ! BUILD_ID="$("$GCLOUD_BIN" "${submit_args[@]}" 2>"$submit_err_file" | head -n 1 | tr -d '[:space:]')"; then
  log_err "gcloud builds submit failed: $(cat "$submit_err_file")"
  exit 1
fi
if [ -z "$BUILD_ID" ]; then
  log_err "gcloud builds submit returned empty build ID: $(cat "$submit_err_file")"
  exit 1
fi

# Persist state immediately so workflow `if: cancelled()` step can always cancel this build.
mkdir -p "$(dirname "$STATE_FILE")"
(
  umask 077
  cat > "$STATE_FILE" <<STATEEOF
BUILD_ID=${BUILD_ID}
PROJECT_ID=${PROJECT_ID}
REGION=${REGION}
CI_BUCKET=${CI_BUCKET}
RUN_KEY=${RUN_KEY}
STATEEOF
)

CONSOLE_URL="https://console.cloud.google.com/cloud-build/builds;region=${REGION}/${BUILD_ID}?project=${PROJECT_ID}"
log_info "submitted build_id=${BUILD_ID}"
log_info "console: ${CONSOLE_URL}"

# Stream Cloud Build logs until the build finishes (backgrounded + wait so INT/TERM traps fire immediately).
"$GCLOUD_BIN" builds log "$BUILD_ID" --project="$PROJECT_ID" --region="$REGION" --stream --quiet &
LOG_STREAM_PID=$!
wait "$LOG_STREAM_PID" || true
LOG_STREAM_PID=""

# Poll terminal status until completion or wait timeout.
FINAL_STATUS=""
WAIT_START="$(date +%s)"
while true; do
  if [ "$CANCELLED_BY_SIGNAL" -eq 1 ]; then
    exit 130
  fi
  FINAL_STATUS="$("$GCLOUD_BIN" builds describe "$BUILD_ID" --project="$PROJECT_ID" --region="$REGION" --format="value(status)" 2>/dev/null | tr -d '[:space:]' || true)"
  case "$FINAL_STATUS" in
    SUCCESS|FAILURE|INTERNAL_ERROR|TIMEOUT|CANCELLED|EXPIRED)
      break
      ;;
  esac
  elapsed=$(( $(date +%s) - WAIT_START ))
  if [ "$elapsed" -ge "$MAX_WAIT_SECONDS" ]; then
    log_err "wait timeout (${MAX_WAIT_SECONDS}s) exceeded for build ${BUILD_ID} (status=${FINAL_STATUS:-unknown}); cancelling"
    cancel_build_if_active "$BUILD_ID" "$PROJECT_ID" "$REGION" || true
    FINAL_STATUS="WAIT_TIMEOUT"
    break
  fi
  sleep "$POLL_INTERVAL" &
  wait $! || true
done

# Download summary & JUnit XML artifacts from GCS (best-effort on both success and failure).
mkdir -p "$ARTIFACTS_DIR"
"$GCLOUD_BIN" storage cp --quiet "${ARTIFACTS_URI}/summary.md" "${ARTIFACTS_DIR}/cloudbuild-summary.md" >/dev/null 2>&1 || true
"$GCLOUD_BIN" storage cp --quiet "${ARTIFACTS_URI}/summary.json" "${ARTIFACTS_DIR}/cloudbuild-summary.json" >/dev/null 2>&1 || true
"$GCLOUD_BIN" storage cp --quiet "${ARTIFACTS_URI}/junit/*.xml" "${ARTIFACTS_DIR}/" >/dev/null 2>&1 || true

if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  {
    echo "## Google Cloud Build Execution (\`${BUILD_ID}\`)"
    echo ""
    echo "- Project / Region: \`${PROJECT_ID}\` / \`${REGION}\`"
    echo "- Status: **${FINAL_STATUS:-UNKNOWN}**"
    echo "- Console: ${CONSOLE_URL}"
    echo ""
    if [ -f "${ARTIFACTS_DIR}/cloudbuild-summary.md" ]; then
      cat "${ARTIFACTS_DIR}/cloudbuild-summary.md"
    fi
  } >> "$GITHUB_STEP_SUMMARY"
fi

if [ "$FINAL_STATUS" = "SUCCESS" ]; then
  log_info "PASS build_id=${BUILD_ID} status=SUCCESS"
  exit 0
fi

log_err "FAIL build_id=${BUILD_ID} status=${FINAL_STATUS:-UNKNOWN} (${CONSOLE_URL})"
exit 1
