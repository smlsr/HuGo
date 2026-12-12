#!/usr/bin/env bash
# Gate G0 Infra runner (G0-GATE): verifies local and cloud (ENV=dev) stacks end to end
# and writes gates/G0.json with ready.json and /api/v1/healthz?all=true evidence attached.
#
# Usage:
#   bash scripts/gates/g0.sh [--dry-run] [--out <gates/G0.json>]
#                            [--local-base-url <url>] [--dev-api-url <url>]
#                            [--project <gcp-project-id>]
set -euo pipefail
export PYTHONDONTWRITEBYTECODE=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
HELPER_PY="${SCRIPT_DIR}/g0/gate.py"
OWNERS_JSON="${SCRIPT_DIR}/g0/owners.json"
TEST_SCRIPT="${SCRIPT_DIR}/g0/g0_test.sh"

CALLER_PWD="$PWD"
DRY_RUN=0
OUT_PATH="${G0_OUT:-${REPO_ROOT}/gates/G0.json}"
LOCAL_BASE_URL_ARG="${G0_LOCAL_BASE_URL:-}"
DEV_API_URL_ARG="${G0_DEV_API_URL:-}"
PROJECT_ARG="${PROJECT:-}"
MAKE_BIN="${G0_MAKE_BIN:-make}"
GCLOUD_BIN="${G0_GCLOUD_BIN:-gcloud}"
PYTHON_BIN="${G0_PYTHON_BIN:-python3}"

usage() {
  sed -n '2,8p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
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
    /*) printf '%s' "$raw" ;;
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
      [ $# -ge 2 ] || { echo "g0.sh: --out requires a path" >&2; exit 2; }
      OUT_PATH="$2"
      shift 2
      ;;
    --out=*)
      OUT_PATH="${1#--out=}"
      shift
      ;;
    --local-base-url)
      [ $# -ge 2 ] || { echo "g0.sh: --local-base-url requires a URL" >&2; exit 2; }
      LOCAL_BASE_URL_ARG="$2"
      shift 2
      ;;
    --local-base-url=*)
      LOCAL_BASE_URL_ARG="${1#--local-base-url=}"
      shift
      ;;
    --dev-api-url)
      [ $# -ge 2 ] || { echo "g0.sh: --dev-api-url requires a URL" >&2; exit 2; }
      DEV_API_URL_ARG="$2"
      shift 2
      ;;
    --dev-api-url=*)
      DEV_API_URL_ARG="${1#--dev-api-url=}"
      shift
      ;;
    --project)
      [ $# -ge 2 ] || { echo "g0.sh: --project requires a GCP project ID" >&2; exit 2; }
      PROJECT_ARG="$2"
      shift 2
      ;;
    --project=*)
      PROJECT_ARG="${1#--project=}"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'g0.sh: unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ "$DRY_RUN" -eq 1 ]; then
  exec bash "$TEST_SCRIPT"
fi

# Normalize relative paths and binary overrides before changing cwd to REPO_ROOT.
OUT_PATH="$(resolve_caller_path "$OUT_PATH")"
MAKE_BIN="$(resolve_caller_bin "$MAKE_BIN")"
GCLOUD_BIN="$(resolve_caller_bin "$GCLOUD_BIN")"
PYTHON_BIN="$(resolve_caller_bin "$PYTHON_BIN")"

if [ -n "$PROJECT_ARG" ] && [[ ! "$PROJECT_ARG" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "g0.sh: invalid GCP project ID" >&2
  exit 2
fi

cd "$REPO_ROOT"

# Prevent caller MAKEFLAGS from leaking overrides into child make targets.
unset MAKEFLAGS MAKEOVERRIDES MFLAGS GNUMAKEFLAGS

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-g0-gate.XXXXXX")"
chmod 700 "$WORK_DIR"
GCLOUD_TMP_DIR=""
cleanup() {
  if [ -n "$GCLOUD_TMP_DIR" ] && [ -d "$GCLOUD_TMP_DIR" ]; then
    rm -rf "$GCLOUD_TMP_DIR"
  fi
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT INT TERM

LOCAL_STEPS="${WORK_DIR}/local.steps.jsonl"
DEV_STEPS="${WORK_DIR}/dev.steps.jsonl"
LOCAL_READY="${WORK_DIR}/local.ready.json"
DEV_READY="${WORK_DIR}/dev.ready.json"
LOCAL_HEALTHZ="${WORK_DIR}/local.healthz.json"
DEV_HEALTHZ="${WORK_DIR}/dev.healthz.json"

LOCAL_VERSION=""
DEV_VERSION=""

record_step() {
  local steps_file="$1" step_name="$2" ok_flag="$3" rc="$4" stderr_file="${5:-}" detail="${6:-}"
  "$PYTHON_BIN" "$HELPER_PY" record-step \
    "--file=${steps_file}" \
    "--step=${step_name}" \
    "--ok=${ok_flag}" \
    "--exit-code=${rc}" \
    "--stderr-file=${stderr_file}" \
    "--detail=${detail}"
}

finalize_and_exit() {
  local rc=0
  "$PYTHON_BIN" "$HELPER_PY" write-evidence \
    "--repo-root=${REPO_ROOT}" \
    "--state-dir=${WORK_DIR}" \
    "--owners=${OWNERS_JSON}" \
    "--out=${OUT_PATH}" \
    "--version=${LOCAL_VERSION}" \
    "--dev-version=${DEV_VERSION}" || rc=$?
  exit "$rc"
}

run_make_step() {
  local env_tag="$1" steps_file="$2" step_name="$3"
  shift 3
  local err_file="${WORK_DIR}/step-${env_tag}-${step_name}.stderr"
  local rc=0
  set +e
  "$MAKE_BIN" --no-print-directory "$@" 2>"$err_file"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    record_step "$steps_file" "$step_name" "1" "0" "" ""
    return 0
  fi
  if [ -s "$err_file" ]; then
    "$PYTHON_BIN" "$HELPER_PY" redact <"$err_file" >&2 || true
  fi
  record_step "$steps_file" "$step_name" "0" "$rc" "$err_file" ""
  return "$rc"
}

is_local_insecure_url() {
  local u="$1"
  [ "${G0_LOCAL_INSECURE:-0}" = "1" ] && return 0
  case "$u" in
    https://hugo.localtest.me|https://hugo.localtest.me:*|https://*.localtest.me|https://*.localtest.me:*|https://localhost|https://localhost:*|https://127.0.0.1|https://127.0.0.1:*)
      return 0
      ;;
    *)
      return 1
      ;;
  esac
}

# ---------------------------------------------------------------------------
# Phase 1: Local version + stack + readiness + OTel + OpenAPI + smoke + fleet
# ---------------------------------------------------------------------------
ver_err="${WORK_DIR}/version.stderr"
ver_rc=0
set +e
raw_ver="$("$MAKE_BIN" --no-print-directory version 2>"$ver_err")"
ver_rc=$?
set -e

if [ "$ver_rc" -ne 0 ]; then
  record_step "$LOCAL_STEPS" "version" "0" "$ver_rc" "$ver_err" "make version exited ${ver_rc}"
  finalize_and_exit
fi

val_err="${WORK_DIR}/version-val.stderr"
if ! LOCAL_VERSION="$("$PYTHON_BIN" "$HELPER_PY" validate-version "--version=${raw_ver}" 2>"$val_err")"; then
  LOCAL_VERSION="$(printf '%s' "$raw_ver" | tr -d '\r' | head -n 1)"
  record_step "$LOCAL_STEPS" "version" "0" "1" "$val_err" ""
  finalize_and_exit
fi
record_step "$LOCAL_STEPS" "version" "1" "0" "" "version=${LOCAL_VERSION}"

if ! run_make_step "local" "$LOCAL_STEPS" "up" up; then
  finalize_and_exit
fi

if ! run_make_step "local" "$LOCAL_STEPS" "ready" ready ENV=local "EXPECTED_VERSION=${LOCAL_VERSION}" "READY_OUT=${LOCAL_READY}"; then
  finalize_and_exit
fi

if ! run_make_step "local" "$LOCAL_STEPS" "verify-otel" verify-otel; then
  finalize_and_exit
fi

if ! run_make_step "local" "$LOCAL_STEPS" "openapi-sync" openapi-sync; then
  finalize_and_exit
fi

if ! run_make_step "local" "$LOCAL_STEPS" "verify-smoke" verify-smoke; then
  finalize_and_exit
fi

LOCAL_BASE_URL="$("$PYTHON_BIN" "$HELPER_PY" resolve-local-url "--repo-root=${REPO_ROOT}" "--explicit=${LOCAL_BASE_URL_ARG}")"
local_hz_args=(check-healthz "--url=${LOCAL_BASE_URL}" "--expected-version=${LOCAL_VERSION}" "--out=${LOCAL_HEALTHZ}")
if is_local_insecure_url "$LOCAL_BASE_URL"; then
  local_hz_args+=(--insecure)
fi
local_hz_err="${WORK_DIR}/local-healthz.stderr"
local_hz_rc=0
set +e
"$PYTHON_BIN" "$HELPER_PY" "${local_hz_args[@]}" 2>"$local_hz_err"
local_hz_rc=$?
set -e
if [ "$local_hz_rc" -eq 0 ]; then
  record_step "$LOCAL_STEPS" "healthz-fleet" "1" "0" "" "allUp=true allVersionMatch=true"
else
  record_step "$LOCAL_STEPS" "healthz-fleet" "0" "$local_hz_rc" "$local_hz_err" ""
  finalize_and_exit
fi

# ---------------------------------------------------------------------------
# Phase 2: Cloud ENV=dev (automatic GCP_SA handling + cloud-up + ready + fleet)
# ---------------------------------------------------------------------------
DEV_PROJECT="$PROJECT_ARG"
DEV_IMP_ARGS=()
GCP_SA_ACTIVE=0
CALLER_SET_IMP=0
if [ -n "${NO_IMPERSONATE+x}" ] || [ -n "${IMPERSONATE_SA+x}" ]; then
  CALLER_SET_IMP=1
fi

if [ "${G0_SKIP_GCP_AUTH:-0}" != "1" ] && [ -n "${GCP_SA:-}" ]; then
  GCLOUD_TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-g0-gcloud.XXXXXX")"
  chmod 700 "$GCLOUD_TMP_DIR"
  sa_key_file="${GCLOUD_TMP_DIR}/sa.json"
  sa_err="${WORK_DIR}/gcp-auth.stderr"
  sa_rc=0
  set +e
  sa_project="$("$PYTHON_BIN" "$HELPER_PY" gcp-sa-prepare "--key-out=${sa_key_file}" "--caller-cwd=${CALLER_PWD}" 2>"$sa_err")"
  sa_rc=$?
  set -e
  if [ "$sa_rc" -ne 0 ]; then
    record_step "$DEV_STEPS" "gcp-auth" "0" "$sa_rc" "$sa_err" ""
    finalize_and_exit
  fi

  if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
    record_step "$DEV_STEPS" "gcp-auth" "0" "1" "" "gcloud binary not found to activate GCP_SA"
    finalize_and_exit
  fi

  export CLOUDSDK_CONFIG="${GCLOUD_TMP_DIR}/cfg"
  mkdir -p "$CLOUDSDK_CONFIG"
  chmod 700 "$CLOUDSDK_CONFIG"
  export GOOGLE_APPLICATION_CREDENTIALS="$sa_key_file"

  act_rc=0
  set +e
  "$GCLOUD_BIN" auth activate-service-account --key-file "$sa_key_file" --quiet >/dev/null 2>"$sa_err"
  act_rc=$?
  set -e
  if [ "$act_rc" -ne 0 ]; then
    record_step "$DEV_STEPS" "gcp-auth" "0" "$act_rc" "$sa_err" ""
    finalize_and_exit
  fi

  GCP_SA_ACTIVE=1
  if [ -z "$DEV_PROJECT" ] && [ -n "$sa_project" ]; then
    DEV_PROJECT="$sa_project"
  fi
  if [ -n "$DEV_PROJECT" ]; then
    export PROJECT="$DEV_PROJECT"
    export CLOUDSDK_CORE_PROJECT="$DEV_PROJECT"
    "$GCLOUD_BIN" config set project "$DEV_PROJECT" --quiet >/dev/null 2>&1 || true
  fi
  record_step "$DEV_STEPS" "gcp-auth" "1" "0" "" "activated isolated GCP_SA credentials"
fi

if [ -z "$DEV_PROJECT" ]; then
  DEV_PROJECT="$("$PYTHON_BIN" "$HELPER_PY" resolve-dev-project "--repo-root=${REPO_ROOT}")"
fi

# Determine impersonation mode consistently for both cloud-up and ready (mitigates G-030).
if [ -n "$DEV_PROJECT" ]; then
  installer_sa="hugo-installer@${DEV_PROJECT}.iam.gserviceaccount.com"
  imp_no="0"
  if [ -x "${REPO_ROOT}/scripts/deploy/impersonation.sh" ] || [ -f "${REPO_ROOT}/scripts/deploy/impersonation.sh" ]; then
    imp_no="$(bash "${REPO_ROOT}/scripts/deploy/impersonation.sh" --target-sa "$installer_sa" --gcloud-bin "$GCLOUD_BIN" 2>/dev/null || printf '0')"
  fi
  if [ "$imp_no" = "0" ] && [ "$GCP_SA_ACTIVE" -eq 1 ] && [ "$CALLER_SET_IMP" -eq 0 ]; then
    # If GCP_SA cannot impersonate hugo-installer (e.g. deployer@ with direct project IAM),
    # fall back to direct SA auth rather than failing with IAM_PERMISSION_DENIED.
    if ! "$GCLOUD_BIN" auth print-access-token --impersonate-service-account="$installer_sa" >/dev/null 2>&1; then
      imp_no="1"
    fi
  fi
  if [ "$imp_no" = "1" ]; then
    export NO_IMPERSONATE=1
    unset IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT
    DEV_IMP_ARGS=(NO_IMPERSONATE=1 "IMPERSONATE_SA=")
  else
    export IMPERSONATE_SA="$installer_sa"
    export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$installer_sa"
    export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$installer_sa"
    DEV_IMP_ARGS=(NO_IMPERSONATE=0 "IMPERSONATE_SA=${installer_sa}")
  fi
fi

DEV_VERSION="${EXPECTED_VERSION:-$LOCAL_VERSION}"
dev_ver_err="${WORK_DIR}/dev-version-val.stderr"
if ! DEV_VERSION="$("$PYTHON_BIN" "$HELPER_PY" validate-version "--version=${DEV_VERSION}" 2>"$dev_ver_err")"; then
  record_step "$DEV_STEPS" "version" "0" "1" "$dev_ver_err" ""
  finalize_and_exit
fi

CLOUD_UP_ARGS=(cloud-up ENV=dev SKIP_READY=1)
DEV_READY_ARGS=(ready ENV=dev "EXPECTED_VERSION=${DEV_VERSION}" "READY_OUT=${DEV_READY}")
if [ -n "$DEV_PROJECT" ]; then
  CLOUD_UP_ARGS+=("PROJECT=${DEV_PROJECT}")
  DEV_READY_ARGS+=("PROJECT=${DEV_PROJECT}")
fi
if [ "${#DEV_IMP_ARGS[@]}" -gt 0 ]; then
  CLOUD_UP_ARGS+=("${DEV_IMP_ARGS[@]}")
  DEV_READY_ARGS+=("${DEV_IMP_ARGS[@]}")
fi

if ! run_make_step "dev" "$DEV_STEPS" "cloud-up" "${CLOUD_UP_ARGS[@]}"; then
  finalize_and_exit
fi

if ! run_make_step "dev" "$DEV_STEPS" "ready" "${DEV_READY_ARGS[@]}"; then
  finalize_and_exit
fi

DEV_API_URL="$("$PYTHON_BIN" "$HELPER_PY" resolve-dev-api-url \
  "--repo-root=${REPO_ROOT}" \
  "--explicit=${DEV_API_URL_ARG}" \
  "--ready-file=${DEV_READY}")"

if [ -z "$DEV_API_URL" ]; then
  record_step "$DEV_STEPS" "healthz-fleet" "0" "1" "" "dev API URL unresolved (set HUGO_API_URL/EDGE_API_URL or apply Terraform edge)"
  finalize_and_exit
fi

dev_hz_args=(check-healthz "--url=${DEV_API_URL}" "--expected-version=${DEV_VERSION}" "--out=${DEV_HEALTHZ}")
if [ "${G0_DEV_INSECURE:-0}" = "1" ]; then
  dev_hz_args+=(--insecure)
fi
dev_hz_err="${WORK_DIR}/dev-healthz.stderr"
dev_hz_rc=0
set +e
"$PYTHON_BIN" "$HELPER_PY" "${dev_hz_args[@]}" 2>"$dev_hz_err"
dev_hz_rc=$?
set -e
if [ "$dev_hz_rc" -eq 0 ]; then
  record_step "$DEV_STEPS" "healthz-fleet" "1" "0" "" "allUp=true allVersionMatch=true"
else
  record_step "$DEV_STEPS" "healthz-fleet" "0" "$dev_hz_rc" "$dev_hz_err" ""
fi

finalize_and_exit
