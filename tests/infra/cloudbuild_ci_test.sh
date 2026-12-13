#!/usr/bin/env bash
# Acceptance tests for CR-015 (Google Cloud Build CI offload for fast.yml in hugo-517401):
#   - AC1: cloudbuild-ci.yaml validation + cloudbuild-run.sh turnkey bootstrap (APIs, bucket,
#          lifecycle, SA selection), clean source archive (includes .git/HUGO, excludes junk),
#          async submit, log stream, artifact download, idempotent re-run, and fail-closed exit.
#   - AC2: Cancellation handling (--cancel-from-state on active vs terminal builds, SIGTERM trap),
#          stderr secret redaction, and fast.yml ci_backend routing + Draft-PR zero-burn contract.
#   - AC3: cloudbuild-worker.sh parallel lane execution, isolated CI_BASE/BASE_REF, clean workspace,
#          ANSI-sanitized JUnit XML & summary upload on both pass and fail-closed runs.
#   - AC4: deploy/terraform/modules/cloudbuild passes terraform fmt, validate, terraform test, and tflint.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
for _p in CLOUDBUILD_ HUGO_CLOUDBUILD_; do
  for _v in $(compgen -v "$_p" || true); do
    unset "$_v" || true
  done
done
unset HUGO_CLOUDBUILD HUGO_CI_BASE_REF CI_BASE BASE_REF PR_BODY GITHUB_STEP_SUMMARY \
  GOOGLE_APPLICATION_CREDENTIALS CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE || true

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
RUN_SH="${ROOT}/scripts/ci/cloudbuild-run.sh"
WORKER_SH="${ROOT}/scripts/ci/cloudbuild-worker.sh"
ADOPT_SH="${ROOT}/scripts/cloud/adopt-cloudbuild.sh"
CB_YAML="${ROOT}/scripts/ci/cloudbuild-ci.yaml"
FAST_YML="${ROOT}/.github/workflows/fast.yml"
CB_TF_DIR="${ROOT}/deploy/terraform/modules/cloudbuild"

TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

export TF_PLUGIN_CACHE_DIR="${TMPDIR_BASE}/plugin-cache"
mkdir -p "$TF_PLUGIN_CACHE_DIR"

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

assert_eq() {
  local got="$1" want="$2" label="${3:-value}"
  if [ "$got" != "$want" ]; then
    fail "expected ${label}='${want}', got '${got}'"
  fi
}

assert_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} to contain: ${needle}"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} NOT to contain: ${needle}"
  fi
}

# Build a stateful fake gcloud binary in $1 backed by state dir $2.
make_fake_gcloud() {
  local bin_dir="$1" state_dir="$2"
  mkdir -p "$bin_dir" "$state_dir/gcs" "$state_dir/builds"
  : > "${state_dir}/calls.log"

  cat > "${bin_dir}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE="${FAKE_GCLOUD_STATE:?}"
printf '%s\n' "$*" >> "${STATE}/calls.log"

uri_to_path() {
  local uri="$1"
  local stripped="${uri#gs://}"
  printf '%s/gcs/%s' "$STATE" "$stripped"
}

cmd1="${1:-}"
cmd2="${2:-}"

case "${cmd1}:${cmd2}" in
  config:get-value)
    echo "${FAKE_GCLOUD_PROJECT:-hugo-517401}"
    exit 0
    ;;
  auth:list)
    echo "${FAKE_GCLOUD_ACTIVE_SA:-deployer@hugo-517401.iam.gserviceaccount.com}"
    exit 0
    ;;
  auth:print-access-token)
    echo "${FAKE_GCLOUD_ACCESS_TOKEN:-}"
    exit 0
    ;;
  projects:describe)
    echo "${FAKE_GCLOUD_PROJECT_NUMBER:-123456789012}"
    exit 0
    ;;
  projects:add-iam-policy-binding)
    if [ "${FAKE_GCLOUD_PROJECT_IAM_BIND_FAIL:-0}" = "1" ]; then
      echo "ERROR: PERMISSION_DENIED: cannot modify project IAM policy" >&2
      exit 1
    fi
    exit 0
    ;;
  services:list)
    if [ -f "${STATE}/enabled_apis" ]; then
      cat "${STATE}/enabled_apis"
    fi
    exit 0
    ;;
  services:enable)
    shift 2
    for arg in "$@"; do
      case "$arg" in
        --*) ;;
        *) printf '%s\n' "$arg" >> "${STATE}/enabled_apis" ;;
      esac
    done
    exit 0
    ;;
  iam:service-accounts)
    sub="${3:-}"
    sa="${4:-}"
    if [ "$sub" = "describe" ]; then
      if [ -f "${STATE}/dedicated_sa_exists" ] && [ "$sa" = "$(cat "${STATE}/dedicated_sa_exists")" ]; then
        echo "$sa"
        exit 0
      fi
      echo "ERROR: NOT_FOUND: service account ${sa} does not exist" >&2
      exit 1
    elif [ "$sub" = "create" ]; then
      if [ "${FAKE_GCLOUD_SA_CREATE_FAIL:-0}" = "1" ]; then
        echo "ERROR: PERMISSION_DENIED: cannot create service account ${sa}" >&2
        exit 1
      fi
      proj="hugo-517401"
      for a in "$@"; do
        case "$a" in
          --project=*) proj="${a#--project=}" ;;
        esac
      done
      printf '%s@%s.iam.gserviceaccount.com\n' "$sa" "$proj" > "${STATE}/dedicated_sa_exists"
      exit 0
    elif [ "$sub" = "add-iam-policy-binding" ]; then
      if [ "${FAKE_GCLOUD_ACTAS_BIND_FAIL:-0}" = "1" ]; then
        echo "ERROR: PERMISSION_DENIED: cannot modify IAM policy for ${sa}" >&2
        exit 1
      fi
      exit 0
    fi
    ;;
  storage:buckets)
    sub="${3:-}"
    bucket_uri="${4:-}"
    bdir="$(uri_to_path "${bucket_uri%/}")"
    case "$sub" in
      describe)
        if [ -d "$bdir" ]; then
          echo "${bucket_uri#gs://}"
          exit 0
        fi
        echo "ERROR: HTTPError 404: ${bucket_uri} not found" >&2
        exit 1
        ;;
      create)
        mkdir -p "$bdir"
        exit 0
        ;;
      update|add-iam-policy-binding)
        [ -d "$bdir" ] || { echo "bucket not found" >&2; exit 1; }
        exit 0
        ;;
    esac
    ;;
  storage:ls)
    shift 2
    uri=""
    for a in "$@"; do
      case "$a" in
        --*) ;;
        *) uri="$a" ;;
      esac
    done
    p="$(uri_to_path "$uri")"
    if [ -e "$p" ]; then
      echo "$uri"
      exit 0
    fi
    exit 1
    ;;
  storage:rm)
    shift 2
    for a in "$@"; do
      case "$a" in
        --*|-q|-r) ;;
        gs://*)
          p="$(uri_to_path "$a")"
          rm -f "$p"
          ;;
      esac
    done
    exit 0
    ;;
  storage:cp)
    shift 2
    no_clobber=0
    args=()
    for a in "$@"; do
      case "$a" in
        --quiet|-q) ;;
        --no-clobber|-n) no_clobber=1 ;;
        *) args+=("$a") ;;
      esac
    done
    nargs="${#args[@]}"
    dst="${args[$((nargs - 1))]}"
    srcs=("${args[@]:0:$((nargs - 1))}")
    if [[ "$dst" == gs://* ]]; then
      if [[ "$dst" == */ ]]; then
        dp="$(uri_to_path "${dst%/}")"
        mkdir -p "$dp"
        for src in "${srcs[@]}"; do
          target="${dp}/$(basename "$src")"
          if [ "$no_clobber" -eq 1 ] && [ -e "$target" ]; then
            continue
          fi
          cp "$src" "$target"
        done
      else
        dp="$(uri_to_path "$dst")"
        mkdir -p "$(dirname "$dp")"
        if [ "$no_clobber" -eq 1 ] && [ -e "$dp" ]; then
          exit 0
        fi
        cp "${srcs[0]}" "$dp"
        # Snapshot uploaded staging archives before EXIT cleanup deletes them so tests can inspect contents.
        if [[ "$dst" == */staging/*-source.tar.gz ]]; then
          cp "${srcs[0]}" "${STATE}/captured-source.tar.gz"
        elif [[ "$dst" == */staging/*-plan.json ]]; then
          cp "${srcs[0]}" "${STATE}/captured-plan.json"
        fi
      fi
    else
      for src in "${srcs[@]}"; do
        if [[ "$src" == *'*'* ]]; then
          src_dir="$(uri_to_path "$(dirname "$src")")"
          pat="$(basename "$src")"
          found=0
          mkdir -p "$dst"
          for f in "$src_dir"/$pat; do
            if [ -f "$f" ]; then
              cp "$f" "$dst/"
              found=1
            fi
          done
          [ "$found" -eq 1 ] || exit 1
        else
          sp="$(uri_to_path "$src")"
          [ -f "$sp" ] || exit 1
          if [ -d "$dst" ]; then
            cp "$sp" "$dst/"
          else
            mkdir -p "$(dirname "$dst")"
            cp "$sp" "$dst"
          fi
        fi
      done
    fi
    exit 0
    ;;
  builds:submit)
    if [ -n "${FAKE_GCLOUD_SUBMIT_FAIL_ONCE_FILE:-}" ] && [ -f "${FAKE_GCLOUD_SUBMIT_FAIL_ONCE_FILE}" ]; then
      cat "${FAKE_GCLOUD_SUBMIT_FAIL_ONCE_FILE}" >&2
      rm -f "${FAKE_GCLOUD_SUBMIT_FAIL_ONCE_FILE}"
      exit 1
    fi
    if [ -n "${FAKE_GCLOUD_SUBMIT_FAIL_STDERR:-}" ]; then
      printf '%s\n' "$FAKE_GCLOUD_SUBMIT_FAIL_STDERR" >&2
      exit 1
    fi
    bid="${FAKE_GCLOUD_BUILD_ID:-cb-build-001}"
    final_status="${FAKE_GCLOUD_BUILD_STATUS:-SUCCESS}"
    printf '%s\n' "$final_status" > "${STATE}/builds/${bid}.status"
    # Parse _ARTIFACTS_URI from --substitutions so we can seed mock artifacts in GCS.
    art_uri=""
    for a in "$@"; do
      case "$a" in
        --substitutions=*)
          subs="${a#--substitutions=}"
          IFS=',' read -r -a pairs <<< "$subs"
          for pair in "${pairs[@]}"; do
            if [[ "$pair" == _ARTIFACTS_URI=* ]]; then
              art_uri="${pair#_ARTIFACTS_URI=}"
            fi
          done
          ;;
      esac
    done
    if [ -n "$art_uri" ] && [ "${FAKE_GCLOUD_SEED_ARTIFACTS:-1}" = "1" ]; then
      adir="$(uri_to_path "$art_uri")"
      mkdir -p "${adir}/junit"
      printf '### Cloud Build Summary\n- Mock status: %s\n' "$final_status" > "${adir}/summary.md"
      printf '{"status":"%s"}\n' "$final_status" > "${adir}/summary.json"
      cat > "${adir}/junit/infra-shard-1.xml" <<'XMLEOF'
<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="0" errors="0" time="1">
  <testsuite name="infra-shard-1" tests="1" failures="0" errors="0" time="1">
    <testcase classname="infra" name="unit" time="1"/>
  </testsuite>
</testsuites>
XMLEOF
    fi
    echo "$bid"
    exit 0
    ;;
  builds:log)
    bid="${3:-}"
    if [ -n "${FAKE_GCLOUD_STREAM_SLEEP:-}" ]; then
      printf '[mock-cloudbuild] streaming %s...\n' "$bid"
      sleep "$FAKE_GCLOUD_STREAM_SLEEP"
    else
      printf '[mock-cloudbuild] build %s completed log stream\n' "$bid"
    fi
    exit 0
    ;;
  builds:describe)
    bid="${3:-}"
    if [ -f "${STATE}/builds/${bid}.status" ]; then
      cat "${STATE}/builds/${bid}.status"
      exit 0
    fi
    echo "UNKNOWN"
    exit 0
    ;;
  builds:cancel)
    bid="${3:-}"
    printf '%s\n' "$bid" >> "${STATE}/cancelled.log"
    printf 'CANCELLED\n' > "${STATE}/builds/${bid}.status"
    exit 0
    ;;
esac

echo "ERROR: unhandled fake gcloud command: $*" >&2
exit 99
EOF
  chmod +x "${bin_dir}/gcloud"
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    FAIL=$((FAIL + 1))
  fi
}

# AC1: Validate cloudbuild-ci.yaml and test turnkey bootstrap, source packaging, async submit,
# artifact download, idempotent repeat run, and fail-closed exit on FAILURE/TIMEOUT.
test_AC1_cloudbuild_config_bootstrap_submit_artifacts_and_fail_closed() {
  local work="${TMPDIR_BASE}/ac1"
  local fake_bin="${work}/bin" state="${work}/state"
  mkdir -p "$work"
  make_fake_gcloud "$fake_bin" "$state"

  # 1. Config schema validation passes on scripts/ci/cloudbuild-ci.yaml (with and without PyYAML, as on ubuntu-slim).
  local val_out
  val_out="$(bash "$RUN_SH" --validate-config "$CB_YAML")"
  assert_contains "$val_out" "machineType=E2_HIGHCPU_32" "validate-config output"
  assert_contains "$val_out" "timeout=3600s" "validate-config output"

  local no_yaml_dir="${work}/no-yaml"
  mkdir -p "$no_yaml_dir"
  cat > "${no_yaml_dir}/yaml.py" <<'PYEOF'
raise ModuleNotFoundError("No module named 'yaml'")
PYEOF
  local val_noyaml
  val_noyaml="$(PYTHONPATH="${no_yaml_dir}${PYTHONPATH:+:${PYTHONPATH}}" bash "$RUN_SH" --validate-config "$CB_YAML")"
  assert_contains "$val_noyaml" "machineType=E2_HIGHCPU_32" "validate-config without PyYAML"

  local bad_yaml="${work}/bad-cloudbuild.yaml"
  printf 'logsBucket: "gs://bad"\n' > "$bad_yaml"
  cat "$CB_YAML" >> "$bad_yaml"
  local bad_rc=0
  set +e
  PYTHONPATH="${no_yaml_dir}${PYTHONPATH:+:${PYTHONPATH}}" bash "$RUN_SH" --validate-config "$bad_yaml" >/dev/null 2>&1
  bad_rc=$?
  set -e
  if [ "$bad_rc" -eq 0 ]; then
    fail "validate-config without PyYAML must reject logsBucket"
  fi

  # 2. First run on fresh project hugo-517401 (no APIs, no bucket, missing project IAM, no dedicated SA yet).
  local state_file="${work}/cb-state.env"
  local art_dir="${work}/artifacts1"
  local summary_file="${work}/gh-summary.md"
  local matrix_json='[{"lane":"infra","lane_slug":"infra","segments_json":"[{\"segment\":\"infra\",\"kind\":\"infra\",\"shard\":1,\"total_shards\":1}]","segments_csv":",infra,","kinds_csv":",infra,","timeout_minutes":25}]'

  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_BUILD_ID="cb-fresh-001" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_TEST_PROJECT_IAM_CMD="exit 1" \
  CLOUDBUILD_IAM_CONFLICT_SLEEP="0" \
  CLOUDBUILD_SUBMIT_RETRY_SLEEP="0" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  GITHUB_STEP_SUMMARY="$summary_file" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  HUGO_CLOUDBUILD_REGION="us-central1" \
  SEGMENTS_JSON='["infra","spec"]' \
  MATRIX_JSON="$matrix_json" \
  CHANGED_GO_DIRS='[]' \
  BASE_REF="origin/main" \
  CALLER_EVENT_NAME="pull_request" \
  PR_BODY="API-Breaking: test breaking justification" \
  VERSION="0.1.0.99.abcdef123" \
  BASE_VERSION="0.1.0" \
  BUILD_NUMBER="99" \
  COMMIT_HASH="abcdef1234567890" \
  BUILD_DATE="2026-12-12T20:00:00Z" \
    bash "$RUN_SH" --state-file "$state_file" --artifacts-dir "$art_dir" --run-key "ac1-fresh" >/dev/null

  local calls
  calls="$(cat "${state}/calls.log")"
  assert_contains "$calls" "services enable cloudbuild.googleapis.com storage.googleapis.com cloudresourcemanager.googleapis.com iam.googleapis.com logging.googleapis.com --project=hugo-517401" "bootstrap 5 required APIs"
  assert_contains "$calls" "storage buckets create gs://hugo-517401-hugo-ci-cache --project=hugo-517401 --location=us-central1 --uniform-bucket-level-access --public-access-prevention" "bootstrap bucket create"
  assert_contains "$calls" "storage buckets update gs://hugo-517401-hugo-ci-cache --lifecycle-file=" "bootstrap bucket lifecycle"
  assert_contains "$calls" "projects add-iam-policy-binding hugo-517401 --member=serviceAccount:deployer@hugo-517401.iam.gserviceaccount.com --role=roles/serviceusage.serviceUsageConsumer --condition=None" "bootstrap submitter serviceUsageConsumer"
  assert_contains "$calls" "projects add-iam-policy-binding hugo-517401 --member=serviceAccount:deployer@hugo-517401.iam.gserviceaccount.com --role=roles/cloudbuild.builds.editor --condition=None" "bootstrap submitter builds.editor"
  assert_contains "$calls" "iam service-accounts create hugo-ci-cloudbuild --project=hugo-517401 --display-name=HuGo Cloud Build CI Worker" "bootstrap dedicated worker SA"
  assert_contains "$calls" "projects add-iam-policy-binding hugo-517401 --member=serviceAccount:hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com --role=roles/logging.logWriter --condition=None" "bootstrap worker logWriter"
  assert_contains "$calls" "--role=roles/storage.objectAdmin" "bootstrap bucket objectAdmin grant"
  assert_contains "$calls" "--role=roles/storage.legacyBucketReader" "bootstrap bucket legacyBucketReader grant"
  assert_contains "$calls" "--service-account=projects/hugo-517401/serviceAccounts/hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com" "uses newly created dedicated worker SA"
  assert_contains "$calls" "--gcs-source-staging-dir=gs://hugo-517401-hugo-ci-cache/staging" "regional GCS source staging dir"
  assert_contains "$calls" "--gcs-log-dir=gs://hugo-517401-hugo-ci-cache/logs/ac1-fresh" "regional GCS log dir"
  assert_contains "$calls" "--async" "async submit"
  assert_contains "$calls" "storage rm --quiet gs://hugo-517401-hugo-ci-cache/staging/ac1-fresh-source.tar.gz" "EXIT cleanup deletes staged source tarball"
  [ ! -e "${state}/gcs/hugo-517401-hugo-ci-cache/staging/ac1-fresh-source.tar.gz" ] || fail "staged source tarball should be removed on EXIT"

  # Inspect staged source tarball: includes .git/ and HUGO/, excludes node_modules/dist/.local/test-results.
  local staged_tar="${state}/captured-source.tar.gz"
  [ -f "$staged_tar" ] || fail "missing captured staged source tarball at ${staged_tar}"
  local tar_listing
  tar_listing="$(tar -tzf "$staged_tar")"
  assert_contains "$tar_listing" "./.git/HEAD" "tarball includes .git"
  assert_contains "$tar_listing" "./scripts/ci/cloudbuild-worker.sh" "tarball includes cloudbuild-worker.sh"
  assert_contains "$tar_listing" "./HUGO/" "tarball includes HUGO/"
  assert_not_contains "$tar_listing" "./node_modules/" "tarball excludes node_modules"
  assert_not_contains "$tar_listing" "./.local/" "tarball excludes .local"
  assert_not_contains "$tar_listing" "./dist/" "tarball excludes dist"

  # Inspect staged plan.json (including PR_BODY propagation).
  local staged_plan="${state}/captured-plan.json"
  python3 - "$staged_plan" <<'PYEOF'
import json, sys
plan = json.load(open(sys.argv[1], encoding="utf-8"))
assert plan["project_id"] == "hugo-517401"
assert plan["region"] == "us-central1"
assert plan["ci_bucket"] == "hugo-517401-hugo-ci-cache"
assert plan["version"] == "0.1.0.99.abcdef123"
assert plan["run_key"] == "ac1-fresh"
assert plan["pr_body"] == "API-Breaking: test breaking justification"
assert len(plan["matrix"]) == 1 and plan["matrix"][0]["lane"] == "infra"
PYEOF

  # Verify state file + downloaded artifacts + GitHub step summary.
  assert_contains "$(cat "$state_file")" "BUILD_ID=cb-fresh-001" "state file BUILD_ID"
  assert_eq "$(stat -c '%a' "$state_file")" "600" "state file permissions"
  [ -f "${art_dir}/infra-shard-1.xml" ] || fail "expected downloaded JUnit XML"
  [ -f "${art_dir}/cloudbuild-summary.md" ] || fail "expected downloaded summary.md"
  assert_contains "$(cat "$summary_file")" "cb-fresh-001" "GITHUB_STEP_SUMMARY"

  # 3. Steady-state repeat run when APIs, bucket, project IAM, and dedicated hugo-ci-cloudbuild@ SA
  #    all already exist: zero redundant API enables, bucket creates, SA creates, or IAM policy writes!
  printf 'hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com\n' > "${state}/dedicated_sa_exists"
  : > "${state}/calls.log"
  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_BUILD_ID="cb-warm-002" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_TEST_PROJECT_IAM_CMD="exit 0" \
  CLOUDBUILD_TEST_ACT_AS_CMD="exit 0" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["infra"]' \
  MATRIX_JSON="$matrix_json" \
  VERSION="0.1.0.100.123456789" \
    bash "$RUN_SH" --state-file "$state_file" --artifacts-dir "${work}/artifacts2" --run-key "ac1-warm" >/dev/null

  local warm_calls
  warm_calls="$(cat "${state}/calls.log")"
  assert_not_contains "$warm_calls" "services enable" "steady-state repeat skips services enable"
  assert_not_contains "$warm_calls" "storage buckets create" "steady-state repeat skips bucket create"
  assert_not_contains "$warm_calls" "iam service-accounts create" "steady-state repeat skips SA create"
  assert_not_contains "$warm_calls" "projects add-iam-policy-binding" "steady-state repeat does zero project IAM writes"
  assert_not_contains "$warm_calls" "storage buckets add-iam-policy-binding" "steady-state repeat does zero bucket IAM writes"
  assert_contains "$warm_calls" "--service-account=projects/hugo-517401/serviceAccounts/hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com" "dedicated worker SA preferred"

  # 4. Fail-closed on FAILURE and TIMEOUT while still downloading artifacts.
  local fail_status rc
  for fail_status in FAILURE TIMEOUT; do
    local fail_art="${work}/artifacts-${fail_status}"
    set +e
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_GCLOUD_BUILD_ID="cb-fail-${fail_status}" \
    FAKE_GCLOUD_BUILD_STATUS="$fail_status" \
    CLOUDBUILD_POLL_INTERVAL="0.05" \
    HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
    SEGMENTS_JSON='["infra"]' \
    MATRIX_JSON="$matrix_json" \
    VERSION="0.1.0.101.deadbeef0" \
      bash "$RUN_SH" --state-file "$state_file" --artifacts-dir "$fail_art" --run-key "ac1-${fail_status}" >/dev/null 2>&1
    rc=$?
    set -e
    if [ "$rc" -eq 0 ]; then
      fail "expected non-zero exit for Cloud Build status=${fail_status}"
    fi
    [ -f "${fail_art}/infra-shard-1.xml" ] || fail "expected JUnit XML downloaded even on ${fail_status}"
  done
}

# AC2: Cancellation (--cancel-from-state + SIGTERM trap), stderr secret redaction, and fast.yml routing.
test_AC2_cancellation_workflow_routing_and_secret_redaction() {
  local work="${TMPDIR_BASE}/ac2"
  local fake_bin="${work}/bin" state="${work}/state" repo="${work}/repo"
  mkdir -p "$work" "${repo}/scripts/ci" "${repo}/scripts/deploy"
  make_fake_gcloud "$fake_bin" "$state"

  # Run cloudbuild-run.sh from an isolated synthetic git repo so concurrent workspace activity never collides with tar.
  cp "$RUN_SH" "${repo}/scripts/ci/cloudbuild-run.sh"
  cp "$CB_YAML" "${repo}/scripts/ci/cloudbuild-ci.yaml"
  cp "${ROOT}/scripts/ci/plan.py" "${repo}/scripts/ci/plan.py"
  cp "${ROOT}/scripts/ci/segments.yaml" "${repo}/scripts/ci/segments.yaml"
  cp "${ROOT}/scripts/deploy/redact.py" "${repo}/scripts/deploy/redact.py"
  chmod +x "${repo}/scripts/ci/cloudbuild-run.sh"
  git -C "$repo" init -q -b main
  git -C "$repo" config user.email "test@acme.test"
  git -C "$repo" config user.name "Test"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "seed ac2 isolated repo"
  local iso_run_sh="${repo}/scripts/ci/cloudbuild-run.sh"

  # 1. --cancel-from-state cancels WORKING build and no-ops on terminal SUCCESS build.
  local st_active="${work}/active.env"
  cat > "$st_active" <<'EOF'
BUILD_ID=cb-working-123
PROJECT_ID=hugo-517401
REGION=us-central1
EOF
  printf 'WORKING\n' > "${state}/builds/cb-working-123.status"
  GCLOUD_BIN="${fake_bin}/gcloud" FAKE_GCLOUD_STATE="$state" \
    bash "$iso_run_sh" --cancel-from-state "$st_active" >/dev/null
  assert_contains "$(cat "${state}/cancelled.log")" "cb-working-123" "active build cancelled"

  : > "${state}/cancelled.log"
  local st_done="${work}/done.env"
  cat > "$st_done" <<'EOF'
BUILD_ID=cb-done-456
PROJECT_ID=hugo-517401
REGION=us-central1
EOF
  printf 'SUCCESS\n' > "${state}/builds/cb-done-456.status"
  GCLOUD_BIN="${fake_bin}/gcloud" FAKE_GCLOUD_STATE="$state" \
    bash "$iso_run_sh" --cancel-from-state "$st_done" >/dev/null
  assert_eq "$(wc -l < "${state}/cancelled.log" | tr -d '[:space:]')" "0" "terminal build not cancelled"

  # 2. SIGTERM while streaming logs immediately cancels the submitted Cloud Build.
  : > "${state}/cancelled.log"
  local sig_state="${work}/sig.env"
  local matrix_json='[{"lane":"infra","lane_slug":"infra","segments_json":"[{\"segment\":\"infra\",\"kind\":\"infra\",\"shard\":1,\"total_shards\":1}]","segments_csv":",infra,","kinds_csv":",infra,","timeout_minutes":25}]'
  printf 'cloudbuild.googleapis.com\nstorage.googleapis.com\n' > "${state}/enabled_apis"
  mkdir -p "${state}/gcs/hugo-517401-hugo-ci-cache"

  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_BUILD_ID="cb-sigterm-789" \
  FAKE_GCLOUD_BUILD_STATUS="WORKING" \
  FAKE_GCLOUD_STREAM_SLEEP="30" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["infra"]' \
  MATRIX_JSON="$matrix_json" \
  VERSION="0.1.0.102.cafebabe1" \
    bash "$iso_run_sh" --state-file "$sig_state" --artifacts-dir "${work}/sig-art" --run-key "ac2-sig" >/dev/null 2>&1 &
  local run_pid=$!

  local waited=0
  while [ ! -f "$sig_state" ] && [ "$waited" -lt 100 ]; do
    sleep 0.1
    waited=$((waited + 1))
  done
  [ -f "$sig_state" ] || fail "state file not written before SIGTERM"
  sleep 0.2
  kill -TERM "$run_pid" 2>/dev/null || true
  local sig_rc=0
  wait "$run_pid" || sig_rc=$?
  [ "$sig_rc" -ne 0 ] || fail "expected non-zero exit on SIGTERM"
  assert_contains "$(cat "${state}/cancelled.log")" "cb-sigterm-789" "SIGTERM trap cancelled Cloud Build"

  # 3. Secret redaction: private keys, Bearer tokens, and caller emails never appear on stderr.
  local leak_err="" leak_rc=0
  set +e
  leak_err="$(
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_GCLOUD_SUBMIT_FAIL_STDERR=$'ERROR: auth failed for deployer@hugo-517401.iam.gserviceaccount.com\nAuthorization: Bearer ya29.super-secret-oauth-token-12345\n-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSj\n-----END PRIVATE KEY-----' \
    HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
    SEGMENTS_JSON='["infra"]' \
    MATRIX_JSON="$matrix_json" \
    VERSION="0.1.0.103.feedface2" \
      bash "$iso_run_sh" --state-file "${work}/leak.env" --artifacts-dir "${work}/leak-art" --run-key "ac2-leak" 2>&1 >/dev/null
  )"
  leak_rc=$?
  set -e
  [ "$leak_rc" -ne 0 ] || fail "expected failure when submit fails"
  assert_not_contains "$leak_err" "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSj" "private key body redacted"
  assert_not_contains "$leak_err" "ya29.super-secret-oauth-token-12345" "bearer token redacted"
  assert_not_contains "$leak_err" "deployer@hugo-517401.iam.gserviceaccount.com" "caller email redacted"

  # 4. Verify fast.yml ci_backend routing logic and workflow step wiring.
  python3 - "$FAST_YML" "$work" <<'PYEOF'
import os, re, subprocess, sys, textwrap, yaml

fast_path, work_dir = sys.argv[1], sys.argv[2]
wf = yaml.safe_load(open(fast_path, encoding="utf-8"))

# Check workflow-level and job-level env/if context validity across fast.yml and cache-warm.yml:
# GitHub Actions rejects `secrets.*` and `runner.*` inside workflow-level env or job-level env/if.
disallowed_re = re.compile(r"\b(?:secrets|runner)\.")
for k, v in (wf.get("env") or {}).items():
    assert not disallowed_re.search(str(v)), f"fast.yml workflow env.{k} uses disallowed secrets/runner context: {v}"
for jid, job in (wf.get("jobs") or {}).items():
    assert not disallowed_re.search(str(job.get("if", ""))), f"fast.yml jobs.{jid}.if uses disallowed secrets/runner context: {job.get('if')}"
    for k, v in (job.get("env") or {}).items():
        assert not disallowed_re.search(str(v)), f"fast.yml jobs.{jid}.env.{k} uses disallowed secrets/runner context: {v}"

cache_warm_path = os.path.join(os.path.dirname(fast_path), "cache-warm.yml")
cw = yaml.safe_load(open(cache_warm_path, encoding="utf-8"))
cw_if = str((cw.get("jobs") or {}).get("warm-go-cache", {}).get("if", ""))
assert "vars.HUGO_CI_BACKEND == 'github'" in cw_if, f"cache-warm.yml warm-go-cache must be gated behind vars.HUGO_CI_BACKEND == 'github': {cw_if!r}"

# Check cloud-build job wiring.
# GitHub's single-CPU `ubuntu-slim` runner enforces a hard 15-minute job execution cap that
# `timeout-minutes` cannot extend; because Cloud Build runs up to 60m (`timeout: 3600s`),
# `cloud-build` must use `ubuntu-latest` (never `ubuntu-slim`).
cb_job = wf["jobs"]["cloud-build"]
assert cb_job["runs-on"] == "ubuntu-latest", f"cloud-build must use ubuntu-latest (ubuntu-slim hard-caps jobs at 15m): got {cb_job['runs-on']!r}"
assert 60 <= int(cb_job["timeout-minutes"]) <= 75, f"cloud-build timeout-minutes must cover Cloud Build 3600s timeout: {cb_job['timeout-minutes']!r}"
uses_list = [str(s.get("uses", "")) for s in cb_job["steps"]]
assert any(u.startswith("google-github-actions/auth@") for u in uses_list), f"missing GCP auth action: {uses_list}"
assert any(u.startswith("google-github-actions/setup-gcloud@") for u in uses_list), f"missing setup-gcloud action: {uses_list}"
checkout_step = next(s for s in cb_job["steps"] if str(s.get("uses", "")).startswith("actions/checkout@"))
assert (checkout_step.get("with") or {}).get("persist-credentials") is False, "cloud-build checkout must set persist-credentials: false"
auth_step = next(s for s in cb_job["steps"] if str(s.get("uses", "")).startswith("google-github-actions/auth@"))
assert "secrets.GCP_SA" in str((auth_step.get("with") or {}).get("credentials_json", "")), "auth step must use secrets.GCP_SA"
run_step = next(s for s in cb_job["steps"] if "scripts/ci/cloudbuild-run.sh" in str(s.get("run", "")) and "--cancel-from-state" not in str(s.get("run", "")))
assert "PR_BODY" in (run_step.get("env") or {}), "cloud-build Run step must pass PR_BODY env for breaking OpenAPI checks"
assert "RUNNER_TEMP" in str(run_step.get("run", "")), "cloud-build Run step must compute state file from RUNNER_TEMP inside run:"
cancel_steps = [s for s in cb_job["steps"] if str(s.get("if", "")).strip() == "cancelled()"]
assert cancel_steps and "--cancel-from-state" in str(cancel_steps[0].get("run", "")), "missing if: cancelled() cancel step"
assert "RUNNER_TEMP" in str(cancel_steps[0].get("run", "")), "cloud-build Cancel step must compute state file from RUNNER_TEMP inside run:"

# Regression guard: jobs.plan MUST NEVER reference secrets.* anywhere (multi-line JSON secrets
# such as GCP_SA register '{' and '}' in GitHub Actions' job masker and cause GHA to drop
# plan.outputs.matrix with "Skip output 'matrix' since it may contain secret").
plan_serialized = yaml.safe_dump(wf["jobs"]["plan"])
assert "secrets." not in plan_serialized, f"jobs.plan must never reference secrets.*: {plan_serialized}"

# Verify cloud-build fails fast with clear message when secrets.GCP_SA is absent.
verify_sa_idx = next(i for i, s in enumerate(cb_job["steps"]) if s.get("name") == "Verify GCP_SA secret is configured")
auth_idx = next(i for i, s in enumerate(cb_job["steps"]) if str(s.get("uses", "")).startswith("google-github-actions/auth@"))
assert verify_sa_idx < auth_idx, "Verify GCP_SA step must run before google-github-actions/auth"
assert "secrets.GCP_SA" in str((cb_job["steps"][verify_sa_idx].get("env") or {}).get("HAS_GCP_SA", "")), "Verify GCP_SA step must check secrets.GCP_SA"

# Extract plan step python script and verify ci_backend resolution across all 4 matrix cases.
plan_steps = wf["jobs"]["plan"]["steps"]
plan_step = next(s for s in plan_steps if s.get("name") == "Resolve base ref, affected segments, shard matrix, and HUGO_SKIP_CI")
m = re.search(r"<<'PYEOF'\n(.*?)\n\s*PYEOF", plan_step["run"], re.DOTALL)
assert m, "could not extract python block from fast.yml plan step"
py_path = os.path.join(work_dir, "plan_routing.py")
open(py_path, "w", encoding="utf-8").write(textwrap.dedent(m.group(1)))

cases = [
    ("nonfork-default", {"IS_FORK": "false", "VAR_CI_BACKEND": "", "INPUT_CI_BACKEND": "auto"}, "cloudbuild"),
    ("nonfork-var-github-optout", {"IS_FORK": "false", "VAR_CI_BACKEND": "github", "INPUT_CI_BACKEND": "auto"}, "github"),
    ("nonfork-dispatch-github", {"IS_FORK": "false", "VAR_CI_BACKEND": "", "INPUT_CI_BACKEND": "github"}, "github"),
    ("fork-pr-fallback", {"IS_FORK": "true", "VAR_CI_BACKEND": "", "INPUT_CI_BACKEND": "auto"}, "github"),
]
for label, env_patch, want in cases:
    out_file = os.path.join(work_dir, f"out-{label}.txt")
    env = dict(os.environ)
    env.update({"HUGO_SKIP_CI": "", "INPUT_HUGO_SKIP_CI": "", "PR_BODY": "", "PR_LABELS_JSON": "[]", "WORKFLOW_ALL": "true"})
    env.update(env_patch)
    subprocess.run(
        [sys.executable, py_path, "HEAD", '["infra","spec"]', out_file],
        env=env,
        check=True,
        stdout=subprocess.DEVNULL,
    )
    kv = dict(line.rstrip("\n").split("=", 1) for line in open(out_file, encoding="utf-8") if "=" in line)
    assert kv.get("ci_backend") == want, f"case {label}: expected ci_backend={want!r}, got {kv.get('ci_backend')!r}"
PYEOF

  # 5. Defense-in-depth: cloudbuild-run.sh derives matrix via scripts/ci/plan.py when MATRIX_JSON is empty.
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["go-core","spec"]' \
  MATRIX_JSON="" \
  VERSION="0.1.0.104.abcdef998" \
    bash "$iso_run_sh" --dry-run --run-key "ac2-derived-dry" >/dev/null

  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_BUILD_ID="cb-derived-matrix-001" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["infra","spec"]' \
  MATRIX_JSON="" \
  VERSION="0.1.0.104.abcdef999" \
    bash "$iso_run_sh" --state-file "${work}/derived.env" --artifacts-dir "${work}/derived-art" --run-key "ac2-derived" >/dev/null
  python3 - "${state}/captured-plan.json" <<'PYEOF'
import json, sys
plan = json.load(open(sys.argv[1], encoding="utf-8"))
assert len(plan["matrix"]) == 4, f"expected 4 derived infra shards on Cloud Build (CR-025), got {plan['matrix']}"
shards = [json.loads(l["segments_json"])[0] for l in plan["matrix"]]
assert all(s["segment"] == "infra" and s["total_shards"] == 4 for s in shards), shards
assert sorted(s["shard"] for s in shards) == [1, 2, 3, 4], shards
PYEOF
}

# AC3: cloudbuild-worker.sh runs lanes in parallel, isolates CI_BASE/BASE_REF to spec/openapi,
# keeps /workspace git-clean, writes ANSI-sanitized JUnit XML + summary, uploads artifacts, and fails closed.
test_AC3_cloudbuild_worker_parallel_lanes_junit_and_fail_closed() {
  local work="${TMPDIR_BASE}/ac3"
  local fake_bin="${work}/bin" state="${work}/state" repo="${work}/repo"
  mkdir -p "$repo/scripts/ci"
  make_fake_gcloud "$fake_bin" "$state"

  # Build minimal hermetic git repo with two synthetic segments to prove parallel execution + CI_BASE isolation.
  cp "$WORKER_SH" "$repo/scripts/ci/cloudbuild-worker.sh"
  chmod +x "$repo/scripts/ci/cloudbuild-worker.sh"

  cat > "$repo/scripts/ci/segments.yaml" <<'EOF'
version: 1
budget_seconds: 600
all_triggers:
  - "Makefile"
segments:
  infra:
    kind: infra
    description: "synthetic infra lane"
    paths: ["infra/**"]
    commands:
      lint: "bash scripts/ci/fake-seg.sh infra lint"
      unit: "bash scripts/ci/fake-seg.sh infra unit"
      contract: "bash scripts/ci/fake-seg.sh infra contract"
  openapi:
    kind: contract
    description: "synthetic openapi lane"
    paths: ["api/**"]
    commands:
      lint: "bash scripts/ci/fake-seg.sh openapi lint"
      unit: "bash scripts/ci/fake-seg.sh openapi unit"
      contract: "bash scripts/ci/fake-seg.sh openapi contract"
EOF

  cat > "$repo/scripts/ci/fake-seg.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
seg="$1"
phase="$2"
if [ "$seg" = "infra" ]; then
  if [ -n "${CI_BASE:-}" ] || [ -n "${BASE_REF:-}" ]; then
    echo "LEAKED CI_BASE/BASE_REF into infra!" >&2
    exit 1
  fi
elif [ "$seg" = "openapi" ]; then
  if [ "${CI_BASE:-}" != "origin/main" ] || [ "${BASE_REF:-}" != "origin/main" ]; then
    echo "MISSING CI_BASE/BASE_REF in openapi!" >&2
    exit 1
  fi
fi
if [ "${FAKE_FAIL_SEG:-}" = "$seg" ] && [ "$phase" = "unit" ]; then
  printf '\033[31mboom\033[0m: \000control-byte\007 synthetic failure in %s\n' "$seg"
  exit 1
fi
if [ "$phase" = "unit" ]; then
  # Record overlap timestamps and isolated workspace path so we verify parallel execution + worktree isolation.
  printf 'start %s %s %s\n' "$seg" "$(date +%s)" "$(pwd -P)" >> "${FAKE_PARALLEL_LOG:?}"
  # Write an untracked scratch file inside the lane workspace to prove it never leaks into /workspace.
  printf 'lane-scratch-%s\n' "$seg" > ".lane-scratch-${seg}.tmp"
  sleep 1
  printf 'end %s %s %s\n' "$seg" "$(date +%s)" "$(pwd -P)" >> "${FAKE_PARALLEL_LOG:?}"
fi
echo "[fake-seg] ${seg}:${phase} OK"
EOF
  chmod +x "$repo/scripts/ci/fake-seg.sh"

  git -C "$repo" init -q -b main
  git -C "$repo" config user.email "test@acme.test"
  git -C "$repo" config user.name "Test"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "init synthetic repo"

  local plan_pass="${work}/plan-pass.json"
  cat > "$plan_pass" <<'EOF'
{
  "version": "0.1.0.42.123456789",
  "base_version": "0.1.0",
  "build_number": "42",
  "commit_hash": "123456789abcdef",
  "build_date": "2026-12-12T20:00:00Z",
  "base_ref": "origin/main",
  "caller_event_name": "pull_request",
  "project_id": "hugo-517401",
  "region": "us-central1",
  "run_key": "ac3-pass",
  "artifacts_uri": "gs://hugo-517401-hugo-ci-cache/artifacts/ac3-pass",
  "changed_go_dirs": [],
  "segments": ["infra", "openapi"],
  "matrix": [
    {
      "lane": "infra",
      "lane_slug": "infra",
      "segments_json": "[{\"segment\":\"infra\",\"kind\":\"infra\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",infra,",
      "kinds_csv": ",infra,",
      "timeout_minutes": 15
    },
    {
      "lane": "openapi",
      "lane_slug": "openapi",
      "segments_json": "[{\"segment\":\"openapi\",\"kind\":\"contract\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",openapi,",
      "kinds_csv": ",contract,",
      "timeout_minutes": 15
    }
  ]
}
EOF

  local out_pass="${work}/out-pass"
  local plog="${work}/parallel.log"
  local worker_out=""
  : > "$plog"
  worker_out="$(
    cd "$repo"
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_PARALLEL_LOG="$plog" \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "$plan_pass" --out-dir "$out_pass"
  )"
  assert_contains "$worker_out" "cpu_budget total_cpus=" "worker logs per-lane CPU budget"
  assert_contains "$worker_out" "isolate_lanes=1" "worker isolates parallel lanes into dedicated git workspaces"

  # Repo working tree stays 100% clean (all outputs and scratch files isolated outside /workspace)
  # and zero dangling linked worktrees remain after worker exit.
  assert_eq "$(git -C "$repo" status --porcelain)" "" "repo working tree clean after worker"
  assert_eq "$(git -C "$repo" worktree list --porcelain | grep -c '^worktree ')" "1" "no leftover linked worktrees"

  # Verify parallel execution AND distinct isolated workspaces for infra vs openapi.
  python3 - "$plog" "$state/gcs/hugo-517401-hugo-ci-cache/artifacts/ac3-pass" "$repo" <<'PYEOF'
import json, os, sys, xml.etree.ElementTree as ET

plog, art_dir, repo_root = sys.argv[1], sys.argv[2], os.path.realpath(sys.argv[3])
lines = [l.strip().split(None, 3) for l in open(plog, encoding="utf-8") if l.strip()]
starts = {seg: int(ts) for act, seg, ts, _cwd in lines if act == "start"}
ends = {seg: int(ts) for act, seg, ts, _cwd in lines if act == "end"}
cwds = {seg: os.path.realpath(cwd) for act, seg, _ts, cwd in lines if act == "start"}
assert set(starts) == {"infra", "openapi"}, f"expected both lanes to run: {starts}"
assert max(starts.values()) <= min(ends.values()), f"expected parallel overlap, got starts={starts} ends={ends}"
assert cwds["infra"] != cwds["openapi"], f"parallel lanes must run in distinct isolated workspaces: {cwds}"
assert cwds["infra"] != repo_root and cwds["openapi"] != repo_root, f"lanes must not run directly in shared repo root: {cwds}"

# Verify uploaded summary.json, summary.md, and valid JUnit XMLs.
summary = json.load(open(os.path.join(art_dir, "summary.json"), encoding="utf-8"))
assert summary["status"] == "PASS" and summary["overall_rc"] == 0
assert sorted(s["segment"] for s in summary["segments"]) == ["infra", "openapi"]
assert os.path.isfile(os.path.join(art_dir, "summary.md"))
for xml_name in ("infra-shard-1.xml", "openapi-shard-1.xml"):
    root = ET.parse(os.path.join(art_dir, "junit", xml_name)).getroot()
    assert int(root.get("failures", "1")) == 0, f"expected 0 failures in {xml_name}"
PYEOF

  # Verify weighted 32-vCPU taskset core partitioning allocates disjoint ranges summing to 32 across 4 lanes.
  python3 - "$WORKER_SH" <<'PYEOF'
import re, sys
src = open(sys.argv[1], encoding="utf-8").read()
m = re.search(r"def lane_weight\(.*?\n\n(?:\s*try:)", src, re.S)
assert m, "could not extract lane_weight / partition_cores from cloudbuild-worker.sh"
ns = {}
exec(m.group(0).rsplit("\ntry:", 1)[0], ns)
weights = [ns["lane_weight"]({"go"}), ns["lane_weight"]({"node", "flutter"}), ns["lane_weight"]({"contract"}), ns["lane_weight"]({"infra"})]
alloc = ns["partition_cores"](weights, 32)
assert sum(alloc) == 32 and all(c >= 2 for c in alloc), f"bad 32-vCPU partition: {alloc}"
assert alloc == [13, 7, 7, 5], f"expected [13, 7, 7, 5] for go/clients/openapi/infra, got {alloc}"
weights_5 = [ns["lane_weight"]({"go"}), ns["lane_weight"]({"go"}), ns["lane_weight"]({"node", "flutter"}), ns["lane_weight"]({"contract"}), ns["lane_weight"]({"infra"})]
alloc_5 = ns["partition_cores"](weights_5, 32)
assert sum(alloc_5) == 32 and all(c >= 4 for c in alloc_5), f"bad 5-lane 32-vCPU partition: {alloc_5}"
assert alloc_5 == [9, 9, 5, 5, 4], f"expected [9, 9, 5, 5, 4] for go-cloud/go/clients/openapi/infra, got {alloc_5}"
PYEOF

  # Verify cloudbuild-run.sh default wait timeout covers Cloud Build's 3600s timeout.
  assert_contains "$(cat "$RUN_SH")" 'MAX_WAIT_SECONDS="${CLOUDBUILD_MAX_WAIT_SECONDS:-3720}"' "cloudbuild-run.sh MAX_WAIT_SECONDS >= 3600s"

  # Verify cloudbuild-worker.sh defaults CLOUDBUILD_MAX_PARALLEL=8 and partitions go test -race strictly
  # from cores_per_lane (`gomaxprocs=cores, -p=max(1, cores/2), -parallel=min(cores, max(2, cores/2))`, CR-027),
  # clamping cleanly on smaller hosts and honoring valid env overrides.
  assert_contains "$(cat "$WORKER_SH")" 'MAX_PARALLEL="${CLOUDBUILD_MAX_PARALLEL:-8}"' "cloudbuild-worker.sh defaults CLOUDBUILD_MAX_PARALLEL to 8"
  local race_check_script
  race_check_script="$(sed -n '/local go_test_timeout=/,/local race_flags=/p' "$WORKER_SH")"
  [ -n "$race_check_script" ] || fail "could not extract go test -race flag builder from cloudbuild-worker.sh"
  local got_flags
  got_flags="$(env -u CLOUDBUILD_GO_RACE_GOMAXPROCS -u CLOUDBUILD_GO_RACE_P -u CLOUDBUILD_GO_RACE_PARALLEL -u CLOUDBUILD_GO_TEST_TIMEOUT -u GOMAXPROCS -u TOTAL_CPUS -u CLOUDBUILD_TOTAL_CPUS -u HUGO_CLOUDBUILD_ACTIVE_LANES -u CONCURRENT_LANES \
    bash -c 'run_case() { '"$race_check_script"$'\nprintf "GOMAXPROCS=%s %s\n" "$race_gomaxprocs" "${race_flags[*]}"; }; GOMAXPROCS=4 run_case; GOMAXPROCS=8 run_case; GOMAXPROCS=16 run_case; GOMAXPROCS=32 run_case; GOMAXPROCS=6 run_case; GOMAXPROCS=2 run_case; GOMAXPROCS=1 run_case; TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=8 run_case; CLOUDBUILD_GO_RACE_GOMAXPROCS=3 CLOUDBUILD_GO_RACE_P=5 CLOUDBUILD_GO_RACE_PARALLEL=3 CLOUDBUILD_GO_TEST_TIMEOUT=20m GOMAXPROCS=4 run_case; CLOUDBUILD_GO_RACE_GOMAXPROCS=0 CLOUDBUILD_GO_RACE_P=0 CLOUDBUILD_GO_RACE_PARALLEL=abc CLOUDBUILD_GO_TEST_TIMEOUT=bogus GOMAXPROCS=4 run_case')"
  local expected_flags
  expected_flags="$(printf '%s\n' \
    "GOMAXPROCS=4 -race -timeout 15m -p 2 -parallel 2" \
    "GOMAXPROCS=8 -race -timeout 15m -p 4 -parallel 4" \
    "GOMAXPROCS=16 -race -timeout 15m -p 8 -parallel 8" \
    "GOMAXPROCS=32 -race -timeout 15m -p 16 -parallel 16" \
    "GOMAXPROCS=6 -race -timeout 15m -p 3 -parallel 3" \
    "GOMAXPROCS=2 -race -timeout 15m -p 1 -parallel 2" \
    "GOMAXPROCS=1 -race -timeout 15m -p 1 -parallel 1" \
    "GOMAXPROCS=4 -race -timeout 15m -p 2 -parallel 2" \
    "GOMAXPROCS=3 -race -timeout 20m -p 5 -parallel 3" \
    "GOMAXPROCS=4 -race -timeout 15m -p 2 -parallel 2")"
  if [ "$got_flags" != "$expected_flags" ]; then
    fail "unexpected go test -race flags:\nGOT:\n${got_flags}\nWANT:\n${expected_flags}"
  fi

  # End-to-end Go two-lane split + clients 0-7 / backend 8-31 CPU pool isolation + GOMAXPROCS=6 -p 4 -parallel 2 test.
  local go_repo="${work}/go-split-repo"
  mkdir -p "$go_repo/scripts/ci"
  cp "$WORKER_SH" "$go_repo/scripts/ci/cloudbuild-worker.sh"
  cat > "$go_repo/scripts/ci/segments.yaml" <<'EOF'
version: 1
budget_seconds: 600
segments:
  go-core:
    kind: go
    commands:
      lint: "true"
      unit: "bash scripts/ci/go-segment.sh unit ./internal/core/..."
      contract: "true"
  go-cloud:
    kind: go
    commands:
      lint: "true"
      unit: "bash scripts/ci/go-segment.sh unit ./internal/cloud/..."
      contract: "true"
  go-bot:
    kind: go
    commands:
      lint: "true"
      unit: "bash scripts/ci/go-segment.sh unit ./internal/bot/..."
      contract: "true"
  go-box:
    kind: go
    commands:
      lint: "true"
      unit: "bash scripts/ci/go-segment.sh unit ./internal/box/..."
      contract: "true"
  web:
    kind: node
    commands:
      lint: "true"
      unit: "sleep 1"
      contract: "true"
  flutter:
    kind: flutter
    commands:
      lint: "true"
      unit: "true"
      contract: "true"
  openapi:
    kind: contract
    commands:
      lint: "true"
      unit: "true"
      contract: "true"
  infra:
    kind: infra
    commands:
      lint: "true"
      unit: "true"
      contract: "true"
EOF
  cat > "$go_repo/scripts/ci/shard.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'example.com/hugo/%s\n' "${SEGMENT:?}"
EOF
  chmod +x "$go_repo/scripts/ci/shard.sh"
  cat > "$go_repo/scripts/ci/go-race-split.py" <<'EOF'
import argparse, pathlib
p = argparse.ArgumentParser()
p.add_argument("--event-name")
p.add_argument("--changed-dirs-json")
p.add_argument("--shard-pkgs-file")
p.add_argument("--race-out")
p.add_argument("--std-out")
a = p.parse_args()
pathlib.Path(a.race_out).write_text(pathlib.Path(a.shard_pkgs_file).read_text(encoding="utf-8"), encoding="utf-8")
pathlib.Path(a.std_out).write_text("", encoding="utf-8")
EOF
  local go_fake_bin="${work}/go-fake-bin"
  mkdir -p "$go_fake_bin"
  cat > "${go_fake_bin}/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "test" ]; then
  printf 'start %s %s %s %s %s\n' "${SEGMENT:?}" "$(date +%s)" "$(pwd -P)" "${GOMAXPROCS:-unset}" "$*" >> "${FAKE_GO_LOG:?}"
  sleep 1
  printf 'end %s %s %s\n' "${SEGMENT:?}" "$(date +%s)" "$(pwd -P)" >> "${FAKE_GO_LOG:?}"
  printf '{"Action":"pass","Package":"example.com/hugo/%s","Test":"TestFake","Elapsed":0.01}\n' "${SEGMENT:?}"
fi
EOF
  chmod +x "${go_fake_bin}/go"
  git -C "$go_repo" init -q -b main
  git -C "$go_repo" config user.email "test@acme.test"
  git -C "$go_repo" config user.name "Test"
  git -C "$go_repo" add -A
  git -C "$go_repo" commit -q -m "init go split test repo"

  # Verify exact lane planner cpuset assignments across modes:
  # - default `clients`: clients -> 0-7 (8 CPUs), go-cloud/go/openapi/infra -> 8-31 (24 shared CPUs, Go gomaxprocs=6)
  # - default `clients` with no clients lane: all backend lanes unpinned (`-`)
  # - opt-out `0`: all lanes unpinned (`-`)
  # - opt-in `1`: disjoint partitions [9, 9, 5, 5, 4]
  local plan_full_split="${work}/plan-full-split.json"
  cat > "$plan_full_split" <<'EOF'
{
  "version": "0.1.0.42.123456789",
  "base_ref": "origin/main",
  "caller_event_name": "pull_request",
  "project_id": "hugo-517401",
  "region": "us-central1",
  "run_key": "ac3-full-split",
  "artifacts_uri": "gs://hugo-517401-hugo-ci-cache/artifacts/ac3-full-split",
  "changed_go_dirs": ["*"],
  "segments": ["go-core", "go-cloud", "go-bot", "go-box", "web", "flutter", "openapi", "infra"],
  "matrix": [
    {
      "lane": "go",
      "lane_slug": "go",
      "segments_json": "[{\"segment\":\"go-core\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1},{\"segment\":\"go-cloud\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1},{\"segment\":\"go-bot\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1},{\"segment\":\"go-box\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",go-core,go-cloud,go-bot,go-box,",
      "kinds_csv": ",go,",
      "timeout_minutes": 45
    },
    {
      "lane": "clients",
      "lane_slug": "clients",
      "segments_json": "[{\"segment\":\"web\",\"kind\":\"node\",\"shard\":1,\"total_shards\":1},{\"segment\":\"flutter\",\"kind\":\"flutter\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",web,flutter,",
      "kinds_csv": ",flutter,node,",
      "timeout_minutes": 25
    },
    {
      "lane": "openapi",
      "lane_slug": "openapi",
      "segments_json": "[{\"segment\":\"openapi\",\"kind\":\"contract\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",openapi,",
      "kinds_csv": ",contract,",
      "timeout_minutes": 25
    },
    {
      "lane": "infra",
      "lane_slug": "infra",
      "segments_json": "[{\"segment\":\"infra\",\"kind\":\"infra\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",infra,",
      "kinds_csv": ",infra,",
      "timeout_minutes": 25
    }
  ]
}
EOF
  local plan_go_only="${work}/plan-go-only.json"
  cat > "$plan_go_only" <<'EOF'
{
  "version": "0.1.0.42.123456789",
  "base_ref": "origin/main",
  "caller_event_name": "pull_request",
  "project_id": "hugo-517401",
  "region": "us-central1",
  "run_key": "ac3-go-only",
  "artifacts_uri": "gs://hugo-517401-hugo-ci-cache/artifacts/ac3-go-only",
  "changed_go_dirs": ["*"],
  "segments": ["go-core", "go-cloud", "go-bot", "go-box"],
  "matrix": [
    {
      "lane": "go",
      "lane_slug": "go",
      "segments_json": "[{\"segment\":\"go-core\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1},{\"segment\":\"go-cloud\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1},{\"segment\":\"go-bot\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1},{\"segment\":\"go-box\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",go-core,go-cloud,go-bot,go-box,",
      "kinds_csv": ",go,",
      "timeout_minutes": 45
    }
  ]
}
EOF
  python3 - "$WORKER_SH" "$go_repo" "$plan_full_split" "$plan_go_only" "$work" <<'PYEOF'
import os, re, subprocess, sys

worker_sh, repo_dir, full_plan, go_only_plan, work_dir = sys.argv[1:6]
src = open(worker_sh, encoding="utf-8").read()
m = re.search(r'python3 - "\$PLAN_JSON_PATH"[^\n]*<<\x27PYEOF\x27\n(.*?)\nPYEOF', src, re.S)
assert m, "could not extract lane planner python block from cloudbuild-worker.sh"
planner_code = m.group(1)

def run_planner(plan_path, mode, bin_ok, unpack="1", max_parallel="8"):
    out_d = os.path.join(work_dir, f"plan-out-{os.path.basename(plan_path)}-{mode}-{bin_ok}-u{unpack}-mp{max_parallel}")
    os.makedirs(out_d, exist_ok=True)
    idx_f = os.path.join(out_d, "lanes-index.tsv")
    subprocess.run(
        [sys.executable, "-c", planner_code, plan_path, out_d, idx_f, "32", str(max_parallel), mode, str(bin_ok), unpack],
        cwd=repo_dir,
        check=True,
    )
    rows = {}
    for line in open(idx_f, encoding="utf-8"):
        parts = line.rstrip("\n").split("\t")
        rows[parts[1]] = (int(parts[4]), parts[5])
    return rows

# 1. Default CR-027 mode (`0` unpinned + `unpack=1` + `max_parallel=8`): unpacks all 8 segments into 8 active lanes,
#    strictly partitioning 32 vCPUs as `cores_per_lane = 32 // 8 = 4` (never half_cores=16).
r_default = run_planner(full_plan, "0", 0, "1", "8")
assert set(r_default.keys()) == {"go-core", "go-cloud", "go-bot", "go-box", "web", "flutter", "openapi", "infra"}, r_default
assert all(cpuset == "-" for _ncpus, cpuset in r_default.values()), f"default mode=0 must unpin all lanes: {r_default}"
for seg, (ncpus, _cpuset) in r_default.items():
    assert ncpus == 4, f"unpinned lane {seg} at active_lanes=8 on 32 vCPUs must get cores_per_lane=4: {r_default}"

# 2. Opt-in `clients` mode with legacy packed lanes (`unpack=0`): clients pinned 0-7 (8 CPUs), backend 8-31 (24 CPUs, Go=12).
r_clients = run_planner(full_plan, "clients", 1, "0", "8")
assert r_clients == {
    "go-cloud": (12, "8-31"),
    "go": (12, "8-31"),
    "clients": (8, "0-7"),
    "openapi": (6, "8-31"),
    "infra": (6, "8-31"),
}, f"unexpected clients-split cpusets: {r_clients}"

# 3. Opt-in `clients` mode when no clients lane exists (2 lanes): backend lanes use all CPUs (`-`), 32 // 2 = 16.
r_go_only = run_planner(go_only_plan, "clients", 1, "0", "8")
assert r_go_only == {"go-cloud": (16, "-"), "go": (16, "-")}, f"unexpected go-only cpusets: {r_go_only}"

# 4. Opt-in `1` disjoint partitions (`unpack=0`): [9, 9, 5, 5, 4].
r_disjoint = run_planner(full_plan, "1", 1, "0", "8")
assert r_disjoint == {
    "go-cloud": (9, "0-8"),
    "go": (9, "9-17"),
    "clients": (5, "18-22"),
    "openapi": (5, "23-27"),
    "infra": (4, "28-31"),
}, f"unexpected disjoint cpusets: {r_disjoint}"
PYEOF

  # End-to-end CR-027 default run: unpinned CFS (`taskset=0`), 8 active lanes partitioned strictly to 4 vCPUs each,
  # Go lanes get GOMAXPROCS=4 -race -timeout 15m -p 2 -parallel 2, and heavy lanes run at nice -n 5
  # alongside concurrent Flutter.
  local go_log="${work}/go-split.log" go_out_dir="${work}/go-split-out" go_worker_out=""
  : > "$go_log"
  go_worker_out="$(
    cd "$go_repo"
    PATH="${go_fake_bin}:${PATH}" \
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_GO_LOG="$go_log" \
    CLOUDBUILD_TOTAL_CPUS=32 \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "$plan_full_split" --out-dir "$go_out_dir"
  )"
  assert_contains "$go_worker_out" "max_parallel=8 resolved_lanes=8 concurrent_lanes=8 taskset=0 taskset_mode=0 isolate_lanes=1" "CR-027 default unpacks 8 active lanes unpinned with max_parallel=8"
  assert_contains "$go_worker_out" "active_lanes=8" "CR-027 logs active_lanes=8"
  assert_contains "$go_worker_out" "START lane=go-cloud (entries=1 cpus=all gomaxprocs=4 ws=isolated)" "go-cloud runs unpacked unpinned with gomaxprocs=4"
  assert_contains "$go_worker_out" "START lane=go-bot (entries=1 cpus=all gomaxprocs=4 ws=isolated)" "go-bot runs in its own isolated lane with gomaxprocs=4"
  assert_contains "$go_worker_out" "START lane=flutter (entries=1 cpus=all gomaxprocs=4 ws=isolated)" "flutter runs in its own isolated lane with gomaxprocs=4"
  assert_eq "$(git -C "$go_repo" worktree list --porcelain | grep -c '^worktree ')" "1" "no leftover linked worktrees after go-split worker"

  python3 - "$go_log" "$go_out_dir/summary.json" "$go_repo" <<'PYEOF'
import json, os, sys

log_path, summary_path, repo_root = sys.argv[1], sys.argv[2], os.path.realpath(sys.argv[3])
starts, ends, cwds, gomax, args = {}, {}, {}, {}, {}
for raw in open(log_path, encoding="utf-8"):
    parts = raw.strip().split(None, 5)
    if not parts:
        continue
    if parts[0] == "start":
        seg, ts, cwd, gm, argv = parts[1], int(parts[2]), os.path.realpath(parts[3]), parts[4], parts[5]
        starts[seg], cwds[seg], gomax[seg], args[seg] = ts, cwd, gm, argv
    elif parts[0] == "end":
        ends[parts[1]] = int(parts[2])

expected_segs = {"go-core", "go-cloud", "go-bot", "go-box"}
assert set(starts) == expected_segs, f"expected all 4 Go segments to run: {starts}"
# All 4 unpacked Go segments overlap in parallel across distinct isolated workspaces!
assert max(starts.values()) <= min(ends.values()), (
    f"all 4 unpacked Go segments must overlap in parallel: starts={starts} ends={ends}"
)
assert len(set(cwds.values())) == 4, f"each unpacked Go segment must have its own isolated workspace: {cwds}"
assert all(p != repo_root for p in cwds.values()), f"Go lanes must not run in shared repo root: {cwds}"
for seg in expected_segs:
    assert gomax[seg] == "4", f"{seg} expected GOMAXPROCS=4, got {gomax[seg]}"
    assert "-race -timeout 15m -p 2 -parallel 2" in args[seg], f"{seg} missing expected CR-027 -race flags: {args[seg]}"

summary = json.load(open(summary_path, encoding="utf-8"))
assert summary["status"] == "PASS" and summary["overall_rc"] == 0
lanes_by_seg = {s["segment"]: s["lane"] for s in summary["segments"]}
assert lanes_by_seg["go-cloud"] == "go-cloud" and lanes_by_seg["go-core"] == "go-core" and lanes_by_seg["go-bot"] == "go-bot" and lanes_by_seg["go-box"] == "go-box", lanes_by_seg
PYEOF

  # Verify opt-in CLOUDBUILD_TASKSET=clients + CLOUDBUILD_UNPACK_LANES=0 still preserves legacy 5-lane split + core pinning.
  local go_pinned_out=""
  go_pinned_out="$(
    cd "$go_repo"
    PATH="${go_fake_bin}:${PATH}" \
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_GO_LOG="${work}/go-split-pinned.log" \
    CLOUDBUILD_TOTAL_CPUS=32 \
    CLOUDBUILD_TASKSET=clients \
    CLOUDBUILD_UNPACK_LANES=0 \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "$plan_full_split" --out-dir "${work}/go-split-pinned-out"
  )"
  if command -v taskset >/dev/null 2>&1 && taskset -c 0 true 2>/dev/null; then
    assert_contains "$go_pinned_out" "concurrent_lanes=5 taskset=1 taskset_mode=clients isolate_lanes=1 nice_heavy=0" "opt-in clients mode isolates clients"
  else
    assert_contains "$go_pinned_out" "concurrent_lanes=5 taskset=0 taskset_mode=clients isolate_lanes=1" "opt-in clients mode degrades cleanly when taskset unavailable"
  fi
  assert_contains "$go_pinned_out" "START lane=clients (entries=2 " "legacy unpacked=0 keeps clients lane"

  # Fail-closed test: failing segment causes non-zero exit AND uploads sanitized JUnit XML + summary.
  local plan_fail="${work}/plan-fail.json"
  sed 's/ac3-pass/ac3-fail/g' "$plan_pass" > "$plan_fail"
  local out_fail="${work}/out-fail"
  local fail_rc=0
  set +e
  (
    cd "$repo"
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_PARALLEL_LOG="$plog" \
    FAKE_FAIL_SEG="openapi" \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "$plan_fail" --out-dir "$out_fail" >/dev/null 2>&1
  )
  fail_rc=$?
  set -e
  if [ "$fail_rc" -eq 0 ]; then
    fail "expected cloudbuild-worker.sh to fail closed when openapi segment fails"
  fi

  python3 - "$state/gcs/hugo-517401-hugo-ci-cache/artifacts/ac3-fail" <<'PYEOF'
import json, os, sys, xml.etree.ElementTree as ET

art_dir = sys.argv[1]
summary = json.load(open(os.path.join(art_dir, "summary.json"), encoding="utf-8"))
assert summary["status"] == "FAIL" and summary["overall_rc"] != 0
openapi_xml = os.path.join(art_dir, "junit", "openapi-shard-1.xml")
root = ET.parse(openapi_xml).getroot()
assert int(root.get("failures", "0")) >= 1, "expected recorded failure in openapi JUnit XML"
fail_texts = [el.text or "" for el in root.findall(".//failure")]
assert any("boom: control-byte synthetic failure in openapi" in t for t in fail_texts), f"ANSI/control bytes not sanitized: {fail_texts}"
PYEOF

  # Verify warm GCS cache save/restore preserves archive extension (.tar.zst or .tar.gz) and restores files.
  local cache_src="${work}/cache-src" cache_dst="${work}/cache-dst" cache_tmp="${work}/cache-tmp"
  mkdir -p "$cache_src" "$cache_dst" "$cache_tmp"
  printf 'warm-cache-payload\n' > "${cache_src}/sentinel.txt"
  local cache_out
  cache_out="$(
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    WORK_TMP="$cache_tmp" \
    CACHE_PREFIX="gs://hugo-517401-hugo-ci-cache/caches" \
    bash -c '
      set -euo pipefail
      eval "$(awk "/^archive_ext\(\)/,/^GO_SUM_HASH=/" "'"$WORKER_SH"'" | sed "\$d")"
      ext="$(archive_ext)"
      save_gcs_cache "roundtrip" "'"$cache_src"'" "roundtrip-v1.${ext}"
      restore_gcs_cache "roundtrip" "'"$cache_dst"'" "roundtrip-v1.${ext}"
    '
  )"
  assert_contains "$cache_out" "HIT roundtrip" "GCS cache round-trip HIT"
  assert_eq "$(cat "${cache_dst}/sentinel.txt")" "warm-cache-payload" "restored GCS cache payload"

  # Verify cloudbuild-worker.sh resolves CLOUDSDK_PYTHON when python3 is absent from PATH,
  # installs system python3/python3-yaml/procps/diffutils on slim images, and puts node/bin
  # onto PATH before invoking npm install -g pnpm (npm's shebang is `#!/usr/bin/env node`)
  # and inside the openapi-generator-cli shim.
  python3 - "$WORKER_SH" <<'PYEOF'
import sys
src = open(sys.argv[1], encoding="utf-8").read()
boot_idx = src.find("resolve_bootstrap_python")
plan_py_idx = src.find('"$BOOTSTRAP_PYTHON" - "$PLAN_JSON_PATH" "$PLAN_META_ENV"')
assert boot_idx != -1 and plan_py_idx != -1 and boot_idx < plan_py_idx, (
    f"bootstrap python resolver ({boot_idx}) must precede plan.json parse ({plan_py_idx})"
)
assert "procps" in src and "diffutils" in src, "worker must ensure procps and diffutils on slim image"
assert 'PATH="${CACHE_DIR}/tools/node/bin:${PATH}" "${CACHE_DIR}/tools/node/bin/npm"' in src, (
    "npm install -g pnpm must prepend tools/node/bin to PATH for #!/usr/bin/env node"
)
assert 'PATH="${CACHE_DIR}/tools/flutter/bin:${PATH}" FLUTTER_SUPPRESS_ANALYTICS=true' in src, (
    "flutter install subshell must prepend tools/flutter/bin to PATH and suppress analytics"
)
assert 'export PATH="${SHIM_DIR}/../../node/bin:${PATH}"' in src, (
    "openapi-generator-cli shim must prepend ../../node/bin to PATH for #!/usr/bin/env node"
)
assert 'git clone --quiet --local --no-hardlinks --no-checkout' in src, (
    "infra lane clone must pass --no-hardlinks so /workspace -> /tmp never fails with EXDEV"
)
PYEOF

  # Behavioral regression test 1: remove python3 from PATH while setting CLOUDSDK_PYTHON to real python3;
  # verify cloudbuild-worker.sh resolves BOOTSTRAP_PYTHON, parses plan.json, and hashes files cleanly.
  local real_py custom_py="${work}/custom-cloudsdk-python3" no_py_bin="${work}/no-py-bin"
  real_py="$(command -v python3)"
  ln -sf "$real_py" "$custom_py"
  mkdir -p "$no_py_bin"
  local cmd
  for cmd in bash sh env cat cp mv rm mkdir mktemp dirname basename sed awk grep sort tr date head tail wc stat chmod touch git tar gzip; do
    if command -v "$cmd" >/dev/null 2>&1; then
      ln -sf "$(command -v "$cmd")" "${no_py_bin}/${cmd}"
    fi
  done
  (
    cd "$repo"
    PATH="${no_py_bin}" \
    CLOUDSDK_PYTHON="$custom_py" \
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
    FAKE_PARALLEL_LOG="${work}/no-py-parallel.log" \
    bash -c '
      set -euo pipefail
      source <(sed -n "/^resolve_bootstrap_python()/,/^PLAN_META_ENV=/p" scripts/ci/cloudbuild-worker.sh | sed "\$d")
      [ "$BOOTSTRAP_PYTHON" = "'"$custom_py"'" ]
      "$BOOTSTRAP_PYTHON" -c "import json; print(json.load(open(\"'"$plan_pass"'\"))[\"run_key\"])"
    '
  ) | grep -Fxq "ac3-pass" || fail "cloudbuild-worker.sh failed to resolve CLOUDSDK_PYTHON when python3 is absent from PATH"

  # Behavioral regression test 2: with `node` absent from PATH, exercise `#!/usr/bin/env node`
  # through the exact npm install -g pnpm line and openapi-generator-cli shim in cloudbuild-worker.sh.
  local node_cache="${work}/node-shebang-cache"
  mkdir -p "${node_cache}/tools/node/bin" "${node_cache}/tools/openapi/bin" "${node_cache}/tools/openapi/npm/node_modules/.bin"
  cat > "${node_cache}/tools/node/bin/node" <<'EOF'
#!/usr/bin/env bash
script="$1"
shift
# Minimal fake node interpreter for shebang verification: echo the target basename and args.
printf 'FAKE_NODE:%s:%s\n' "$(basename "$script")" "$*"
EOF
  cat > "${node_cache}/tools/node/bin/npm" <<'EOF'
#!/usr/bin/env node
// Fake npm whose #!/usr/bin/env node shebang fails if tools/node/bin is not on PATH.
EOF
  cat > "${node_cache}/tools/openapi/npm/node_modules/.bin/openapi-generator-cli" <<'EOF'
#!/usr/bin/env node
// Fake openapi-generator-cli requiring #!/usr/bin/env node.
EOF
  chmod +x \
    "${node_cache}/tools/node/bin/node" \
    "${node_cache}/tools/node/bin/npm" \
    "${node_cache}/tools/openapi/npm/node_modules/.bin/openapi-generator-cli"

  # Without tools/node/bin on PATH, direct npm execution must fail with env: 'node' error.
  local bare_npm_err="" bare_npm_rc=0
  set +e
  bare_npm_err="$(PATH="${no_py_bin}" "${node_cache}/tools/node/bin/npm" --version 2>&1)"
  bare_npm_rc=$?
  set -e
  if [ "$bare_npm_rc" -eq 0 ]; then
    fail "expected bare npm without node on PATH to fail (test setup broken)"
  fi
  assert_contains "$bare_npm_err" "node" "bare npm failure mentions node"

  # Extract the exact npm install -g pnpm command from cloudbuild-worker.sh and execute it under PATH=no_py_bin.
  local npm_line npm_out
  npm_line="$(grep 'tools/node/bin/npm" install -g' "$WORKER_SH" | sed 's/ *>\/dev\/null$//')"
  [ -n "$npm_line" ] || fail "could not locate npm install -g pnpm line in cloudbuild-worker.sh"
  npm_out="$(
    PATH="${no_py_bin}" CACHE_DIR="$node_cache" PNPM_VERSION="10" \
      bash -euo pipefail -c "$npm_line"
  )"
  assert_contains "$npm_out" "FAKE_NODE:npm:install -g --no-audit --no-fund --prefix ${node_cache}/tools/node pnpm@10" "npm shebang resolves node from tools/node/bin"

  # Extract the exact openapi-generator-cli shim from cloudbuild-worker.sh and execute it under PATH=no_py_bin.
  awk '/cat > "\$\{obin\}\/openapi-generator-cli" <<'\''SHIMEOF'\''/{flag=1;next}/^SHIMEOF$/{flag=0}flag' "$WORKER_SH" \
    > "${node_cache}/tools/openapi/bin/openapi-generator-cli"
  chmod +x "${node_cache}/tools/openapi/bin/openapi-generator-cli"
  local oapi_out
  oapi_out="$(PATH="${no_py_bin}" "${node_cache}/tools/openapi/bin/openapi-generator-cli" version)"
  assert_contains "$oapi_out" "FAKE_NODE:openapi-generator-cli:--openapitools" "openapi-generator-cli shim resolves node from ../../node/bin"
}

# AC4: deploy/terraform/modules/cloudbuild passes terraform fmt, init -backend=false,
# validate, terraform test, and tflint --recursive from a clean checkout.
test_AC4_terraform_cloudbuild_module_fmt_validate_test_and_tflint() {
  local work="${TMPDIR_BASE}/ac4"
  mkdir -p "${work}/deploy/terraform/modules"
  cp -R "$CB_TF_DIR" "${work}/deploy/terraform/modules/cloudbuild"
  cp "${ROOT}/.tflint.hcl" "${work}/.tflint.hcl"
  rm -rf "${work}/deploy/terraform/modules/cloudbuild/.terraform" \
         "${work}/deploy/terraform/modules/cloudbuild/.terraform.lock.hcl"

  terraform fmt -check -recursive "${work}/deploy/terraform/modules/cloudbuild"
  terraform -chdir="${work}/deploy/terraform/modules/cloudbuild" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/cloudbuild" validate >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/cloudbuild" test >/dev/null
  (cd "$work" && tflint --recursive)
}

# AC1 (R1 security & IAM): Staging tarball scrubs gha-creds-*.json and credentialed .git/config
# without mutating live repo, cross-project SA uses its own project in --service-account, and
# missing actAs cleanly falls back to the default Cloud Build SA with objectAdmin + legacyBucketReader.
test_AC1_credential_scrubbing_actas_fallback_and_cross_project_sa() {
  local work="${TMPDIR_BASE}/ac1-sec"
  local fake_bin="${work}/bin" state="${work}/state" repo="${work}/repo"
  mkdir -p "${repo}/scripts/ci"
  make_fake_gcloud "$fake_bin" "$state"
  cp "$RUN_SH" "${repo}/scripts/ci/cloudbuild-run.sh"
  cp "$CB_YAML" "${repo}/scripts/ci/cloudbuild-ci.yaml"
  chmod +x "${repo}/scripts/ci/cloudbuild-run.sh"

  git -C "$repo" init -q -b main
  git -C "$repo" config user.email "test@acme.test"
  git -C "$repo" config user.name "Test"
  git -C "$repo" remote add origin "https://x-access-token:ghs_supersecret123@github.com/smlsr/HuGo.git"
  git -C "$repo" config "http.https://github.com/.extraheader" "AUTHORIZATION: basic Z2hzX3Rva2Vu"
  git -C "$repo" config "credential.helper" "store"
  git -C "$repo" config "url.https://x-access-token:ghs_urltok@github.com/.insteadOf" "https://github.com/"
  # Seed a tracked packages/tokens/dist/tokens.css file to confirm staging tar preserves tracked token dist files.
  mkdir -p "${repo}/packages/tokens/dist"
  printf ':root { --brand: #111; }\n' > "${repo}/packages/tokens/dist/tokens.css"

  git -C "$repo" add -A
  git -C "$repo" commit -q -m "seed synthetic repo"

  # Plant credential artifacts AND concurrent-lane Flutter/worktree build caches that must never enter staging tar.
  printf '{"private_key":"SECRET-GHA-KEY"}\n' > "${repo}/gha-creds-deadbeef1234.json"
  printf '{"private_key":"SECRET-GCP-KEY"}\n' > "${repo}/my-gcp-creds.json"
  printf 'SUPER_SECRET=1\n' > "${repo}/.env"
  mkdir -p "${repo}/packages/hugo_chat/build/test_cache" "${repo}/.git/worktrees/transient"
  printf 'dill-cache\n' > "${repo}/packages/hugo_chat/build/test_cache/test.dill"
  printf 'ref: refs/heads/main\n' > "${repo}/.git/worktrees/transient/HEAD"

  local matrix_json='[{"lane":"infra","lane_slug":"infra","segments_json":"[{\"segment\":\"infra\",\"kind\":\"infra\",\"shard\":1,\"total_shards\":1}]","segments_csv":",infra,","kinds_csv":",infra,","timeout_minutes":15}]'

  # 1. Cross-project active SA with verified actAs uses SA's own project (when dedicated SA unavailable)
  #    and scrubs staged tarball cleanly.
  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_ACTIVE_SA="ci-bot@shared-ci-999.iam.gserviceaccount.com" \
  FAKE_GCLOUD_SA_CREATE_FAIL="1" \
  FAKE_GCLOUD_BUILD_ID="cb-sec-001" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_TEST_ACT_AS_CMD="exit 0" \
  CLOUDBUILD_TEST_PROJECT_IAM_CMD="exit 0" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  GOOGLE_APPLICATION_CREDENTIALS="${repo}/gha-creds-deadbeef1234.json" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["infra"]' \
  MATRIX_JSON="$matrix_json" \
  VERSION="0.1.0.200.abcdef123" \
    bash "${repo}/scripts/ci/cloudbuild-run.sh" --state-file "${work}/sec1.env" --artifacts-dir "${work}/art1" --run-key "sec-xproj" >/dev/null

  local calls1
  calls1="$(cat "${state}/calls.log")"
  assert_contains "$calls1" "--service-account=projects/shared-ci-999/serviceAccounts/ci-bot@shared-ci-999.iam.gserviceaccount.com" "cross-project SA preserves its own project"
  assert_not_contains "$calls1" "--service-account=projects/hugo-517401/serviceAccounts/ci-bot@shared-ci-999.iam.gserviceaccount.com" "never hardcodes build project for cross-project SA"

  # Inspect extracted tarball: zero creds, clean git status, scrubbed .git/config, untouched live .git/config.
  local extracted="${work}/extracted"
  mkdir -p "$extracted"
  tar -xzf "${state}/captured-source.tar.gz" -C "$extracted"
  [ ! -e "${extracted}/gha-creds-deadbeef1234.json" ] || fail "gha-creds-*.json leaked into staged tarball"
  [ ! -e "${extracted}/my-gcp-creds.json" ] || fail "*creds*.json leaked into staged tarball"
  [ ! -e "${extracted}/.env" ] || fail ".env leaked into staged tarball"
  [ ! -e "${extracted}/packages/hugo_chat/build" ] || fail "packages/*/build leaked into staged tarball"
  [ ! -e "${extracted}/.git/worktrees" ] || fail ".git/worktrees leaked into staged tarball"
  [ -f "${extracted}/packages/tokens/dist/tokens.css" ] || fail "tracked packages/tokens/dist/tokens.css missing from staged tarball"
  local staged_git_cfg
  staged_git_cfg="$(cat "${extracted}/.git/config")"
  assert_not_contains "$staged_git_cfg" "extraheader" "extraheader scrubbed from staged .git/config"
  assert_not_contains "$staged_git_cfg" "AUTHORIZATION" "AUTHORIZATION scrubbed from staged .git/config"
  assert_not_contains "$staged_git_cfg" "ghs_supersecret123" "URL userinfo scrubbed from staged .git/config"
  assert_not_contains "$staged_git_cfg" "ghs_urltok" "credentialed insteadOf scrubbed from staged .git/config"
  assert_not_contains "$staged_git_cfg" "credential" "credential.* scrubbed from staged .git/config"
  assert_eq "$(git -C "$extracted" status --porcelain)" "" "extracted workspace is 100% git-clean"
  assert_contains "$(cat "${repo}/.git/config")" "AUTHORIZATION: basic Z2hzX3Rva2Vu" "live repo .git/config left unmutated"

  # 2. Active SA lacking actAs cleanly falls back to default Cloud Build SA (omitting --service-account
  #    and granting <projectNumber>@cloudbuild.gserviceaccount.com objectAdmin + legacyBucketReader).
  : > "${state}/calls.log"
  rm -rf "${state}/gcs/hugo-517401-hugo-ci-cache"
  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_ACTIVE_SA="restricted@hugo-517401.iam.gserviceaccount.com" \
  FAKE_GCLOUD_SA_CREATE_FAIL="1" \
  FAKE_GCLOUD_ACTAS_BIND_FAIL="1" \
  FAKE_GCLOUD_PROJECT_NUMBER="987654321098" \
  FAKE_GCLOUD_BUILD_ID="cb-sec-002" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_TEST_ACT_AS_CMD="exit 1" \
  CLOUDBUILD_TEST_PROJECT_IAM_CMD="exit 0" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["infra"]' \
  MATRIX_JSON="$matrix_json" \
  VERSION="0.1.0.201.abcdef123" \
    bash "${repo}/scripts/ci/cloudbuild-run.sh" --state-file "${work}/sec2.env" --artifacts-dir "${work}/art2" --run-key "sec-fallback" >/dev/null

  local calls2
  calls2="$(cat "${state}/calls.log")"
  assert_not_contains "$calls2" "--service-account=" "missing actAs omits --service-account to use default Cloud Build SA"
  assert_contains "$calls2" "serviceAccount:987654321098@cloudbuild.gserviceaccount.com --role=roles/storage.objectAdmin" "default Cloud Build SA granted objectAdmin"
  assert_contains "$calls2" "serviceAccount:987654321098@cloudbuild.gserviceaccount.com --role=roles/storage.legacyBucketReader" "default Cloud Build SA granted legacyBucketReader"

  # 3. Turnkey project IAM bootstrap + propagation retry when initial submit hits PERMISSION_DENIED
  #    for missing roles/serviceusage.serviceUsageConsumer, and fail-closed actionable error when caller lacks projectIamAdmin.
  : > "${state}/calls.log"
  local fail_once="${work}/submit-fail-once.err"
  printf 'ERROR: (gcloud.builds.submit) PERMISSION_DENIED: Grant the caller the roles/serviceusage.serviceUsageConsumer role\n' > "$fail_once"
  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_SA_CREATE_FAIL="1" \
  FAKE_GCLOUD_SUBMIT_FAIL_ONCE_FILE="$fail_once" \
  FAKE_GCLOUD_BUILD_ID="cb-iam-retry-001" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_TEST_ACT_AS_CMD="exit 0" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  CLOUDBUILD_IAM_CONFLICT_SLEEP="0" \
  CLOUDBUILD_SUBMIT_RETRY_SLEEP="0" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["infra"]' \
  MATRIX_JSON="$matrix_json" \
  VERSION="0.1.0.202.abcdef123" \
    bash "${repo}/scripts/ci/cloudbuild-run.sh" --state-file "${work}/iam-ok.env" --artifacts-dir "${work}/art-iam-ok" --run-key "iam-retry-ok" >/dev/null

  local calls3
  calls3="$(cat "${state}/calls.log")"
  assert_contains "$calls3" "projects add-iam-policy-binding hugo-517401 --member=serviceAccount:deployer@hugo-517401.iam.gserviceaccount.com --role=roles/serviceusage.serviceUsageConsumer --condition=None" "grants serviceUsageConsumer on PERMISSION_DENIED"
  assert_contains "$calls3" "projects add-iam-policy-binding hugo-517401 --member=serviceAccount:deployer@hugo-517401.iam.gserviceaccount.com --role=roles/cloudbuild.builds.editor --condition=None" "grants cloudbuild.builds.editor on PERMISSION_DENIED"
  assert_contains "$calls3" "projects add-iam-policy-binding hugo-517401 --member=serviceAccount:deployer@hugo-517401.iam.gserviceaccount.com --role=roles/logging.logWriter --condition=None" "grants logging.logWriter on PERMISSION_DENIED"

  local iam_fail_err="" iam_fail_rc=0
  set +e
  iam_fail_err="$(
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_GCLOUD_SA_CREATE_FAIL="1" \
    FAKE_GCLOUD_PROJECT_IAM_BIND_FAIL="1" \
    FAKE_GCLOUD_SUBMIT_FAIL_STDERR="ERROR: (gcloud.builds.submit) PERMISSION_DENIED: Grant the caller the roles/serviceusage.serviceUsageConsumer role" \
    CLOUDBUILD_TEST_ACT_AS_CMD="exit 0" \
    CLOUDBUILD_IAM_CONFLICT_SLEEP="0" \
    CLOUDBUILD_SUBMIT_RETRY_SLEEP="0" \
    HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
    SEGMENTS_JSON='["infra"]' \
    MATRIX_JSON="$matrix_json" \
    VERSION="0.1.0.203.abcdef123" \
      bash "${repo}/scripts/ci/cloudbuild-run.sh" --state-file "${work}/iam-fail.env" --artifacts-dir "${work}/art-iam-fail" --run-key "iam-retry-fail" 2>&1 >/dev/null
  )"
  iam_fail_rc=$?
  set -e
  [ "$iam_fail_rc" -ne 0 ] || fail "expected non-zero exit when both submit and project IAM bind fail"
  assert_contains "$iam_fail_err" "roles/serviceusage.serviceUsageConsumer" "actionable hint lists serviceUsageConsumer"
  assert_contains "$iam_fail_err" "roles/cloudbuild.builds.editor" "actionable hint lists cloudbuild.builds.editor"
}

# AC3 (R1 worker hardening): errexit preserved inside run_one_segment, PR_BODY propagation,
# relative --out-dir/--cache-dir canonicalization, CLOUDBUILD_* env scrub, atomic cache extract,
# PR cache non-clobber/isolation, and JUnit XML 1.0 numeric char ref sanitization on empty phases TSV.
test_AC3_errexit_pr_body_relative_paths_corrupt_cache_pr_noclobber_and_junit() {
  local work="${TMPDIR_BASE}/ac3-r1"
  local fake_bin="${work}/bin" state="${work}/state" repo="${work}/repo"
  mkdir -p "${repo}/scripts/ci"
  make_fake_gcloud "$fake_bin" "$state"
  cp "$WORKER_SH" "${repo}/scripts/ci/cloudbuild-worker.sh"
  chmod +x "${repo}/scripts/ci/cloudbuild-worker.sh"

  # 1. Verify errexit inside run_one_segment: inject an unhandled failure in scripts/ci/shard.sh
  #    (called directly inside run_one_segment for go segments) and prove worker exits non-zero.
  cat > "${repo}/scripts/ci/segments.yaml" <<'EOF'
version: 1
budget_seconds: 600
all_triggers:
  - "Makefile"
segments:
  go-core:
    kind: go
    description: "synthetic go segment"
    paths: ["pkg/**"]
    commands:
      lint: "true"
      unit: "true"
      contract: "true"
  openapi:
    kind: contract
    description: "synthetic openapi segment"
    paths: ["api/**"]
    commands:
      lint: "bash scripts/ci/check-pr-body.sh"
      unit: "true"
      contract: "true"
EOF

  cat > "${repo}/scripts/ci/shard.sh" <<'EOF'
#!/usr/bin/env bash
echo "synthetic unhandled shard failure" >&2
exit 42
EOF
  chmod +x "${repo}/scripts/ci/shard.sh"

  cat > "${repo}/scripts/ci/check-pr-body.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [ "${PR_BODY:-}" != "API-Breaking: CR-015 R1 propagation check" ]; then
  echo "PR_BODY mismatch: got '${PR_BODY:-}'" >&2
  exit 1
fi
EOF
  chmod +x "${repo}/scripts/ci/check-pr-body.sh"

  git -C "$repo" init -q -b main
  git -C "$repo" config user.email "test@acme.test"
  git -C "$repo" config user.name "Test"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "seed worker r1 repo"

  local plan_errexit="${work}/plan-errexit.json"
  cat > "$plan_errexit" <<'EOF'
{
  "version": "0.1.0.50.123456789",
  "base_ref": "origin/main",
  "caller_event_name": "pull_request",
  "project_id": "hugo-517401",
  "region": "us-central1",
  "run_key": "r1-errexit",
  "artifacts_uri": "gs://hugo-517401-hugo-ci-cache/artifacts/r1-errexit",
  "changed_go_dirs": [],
  "segments": ["go-core"],
  "matrix": [
    {
      "lane": "go-core-1",
      "lane_slug": "go-core-1",
      "segments_json": "[{\"segment\":\"go-core\",\"kind\":\"go\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",go-core,",
      "kinds_csv": ",go,",
      "timeout_minutes": 10
    }
  ]
}
EOF

  local er_rc=0
  set +e
  (
    cd "$repo"
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "$plan_errexit" --out-dir "${work}/out-errexit" >/dev/null 2>&1
  )
  er_rc=$?
  set -e
  if [ "$er_rc" -eq 0 ]; then
    fail "errexit was disabled inside run_one_segment: unhandled shard.sh failure exited 0!"
  fi

  # 2. Relative --out-dir and --cache-dir canonicalization + PR_BODY propagation into openapi.
  local plan_rel="${work}/plan-rel.json"
  cat > "$plan_rel" <<'EOF'
{
  "version": "0.1.0.51.123456789",
  "base_ref": "origin/main",
  "caller_event_name": "pull_request",
  "pr_body": "API-Breaking: CR-015 R1 propagation check",
  "project_id": "hugo-517401",
  "region": "us-central1",
  "run_key": "r1-rel",
  "artifacts_uri": "gs://hugo-517401-hugo-ci-cache/artifacts/r1-rel",
  "changed_go_dirs": [],
  "segments": ["openapi"],
  "matrix": [
    {
      "lane": "openapi",
      "lane_slug": "openapi",
      "segments_json": "[{\"segment\":\"openapi\",\"kind\":\"contract\",\"shard\":1,\"total_shards\":1}]",
      "segments_csv": ",openapi,",
      "kinds_csv": ",contract,",
      "timeout_minutes": 10
    }
  ]
}
EOF

  (
    cd "$repo"
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "$plan_rel" --out-dir "../rel-out" --cache-dir "../rel-cache" >/dev/null
  )
  [ -f "${work}/rel-out/summary.json" ] || fail "relative --out-dir did not resolve cleanly"
  assert_eq "$(git -C "$repo" status --porcelain)" "" "repo clean with relative --out-dir/--cache-dir"

  # 3. Verify inherited CLOUDBUILD_ARTIFACTS_URI env scrubbing guard at script startup.
  local leaked_check
  leaked_check="$(
    CLOUDBUILD_ARTIFACTS_URI="gs://outer-leak/artifacts" \
    HUGO_CLOUDBUILD_BUCKET="outer-leak-bucket" \
      bash -c '
        for _p in CLOUDBUILD_ HUGO_CLOUDBUILD_; do
          for _v in $(compgen -v "$_p" || true); do unset "$_v" || true; done
        done
        printf "%s|%s" "${CLOUDBUILD_ARTIFACTS_URI:-UNSET}" "${HUGO_CLOUDBUILD_BUCKET:-UNSET}"
      '
  )"
  assert_eq "$leaked_check" "UNSET|UNSET" "CLOUDBUILD_* and HUGO_CLOUDBUILD_* scrubbed cleanly"

  # 4. Corrupt archive in restore_gcs_cache must NOT clobber or partially pollute existing $dst.
  local corrupt_dst="${work}/corrupt-dst" corrupt_tmp="${work}/corrupt-tmp"
  mkdir -p "$corrupt_dst" "$corrupt_tmp" "${state}/gcs/hugo-517401-hugo-ci-cache/caches"
  printf 'preexisting-good-state\n' > "${corrupt_dst}/keep.txt"
  printf 'NOT-A-VALID-TARBALL-TRUNCATED' > "${state}/gcs/hugo-517401-hugo-ci-cache/caches/corrupt-v1.tar.gz"
  local corrupt_rc=0
  set +e
  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  WORK_TMP="$corrupt_tmp" \
  CACHE_PREFIX="gs://hugo-517401-hugo-ci-cache/caches" \
    bash -c '
      set -euo pipefail
      eval "$(awk "/^archive_ext\(\)/,/^GO_SUM_HASH=/" "'"$WORKER_SH"'" | sed "\$d")"
      restore_gcs_cache "corrupt" "'"$corrupt_dst"'" "corrupt-v1.tar.gz"
    ' >/dev/null 2>&1
  corrupt_rc=$?
  set -e
  [ "$corrupt_rc" -ne 0 ] || fail "expected restore_gcs_cache to fail on corrupt archive"
  assert_eq "$(cat "${corrupt_dst}/keep.txt")" "preexisting-good-state" "failed extract preserves existing dst untouched"
  assert_eq "$(find "$(dirname "$corrupt_dst")" -maxdepth 1 -name 'corrupt-dst.extract-*' | wc -l | tr -d '[:space:]')" "0" "no leftover extract staging dir"

  # 5. PR cache isolation (CR-025): pull_request uses --no-clobber on immutable lock-hash & base-SHA
  #    caches (seeding missing go-build/tf-plugins base-SHA keys so subsequent PR runs start warm),
  #    NEVER overwrites existing objects, and NEVER writes mutable *-latest; merge_group refreshes *-latest.
  local pr_cache_root="${work}/pr-caches"
  local gcs_caches="${state}/gcs/hugo-517401-hugo-ci-cache/caches"
  mkdir -p "${pr_cache_root}/gomod" "${pr_cache_root}/gobuild" "${pr_cache_root}/pnpm" "${pr_cache_root}/tf" "${pr_cache_root}/tmp" "$gcs_caches"
  printf 'new-pr-gomod\n' > "${pr_cache_root}/gomod/mod.txt"
  printf 'new-pr-gobuild\n' > "${pr_cache_root}/gobuild/obj.txt"
  printf 'new-pr-pnpm\n' > "${pr_cache_root}/pnpm/pkg.txt"
  printf 'new-pr-tf\n' > "${pr_cache_root}/tf/provider.txt"

  local ext
  ext="$(command -v zstd >/dev/null 2>&1 && printf 'tar.zst' || printf 'tar.gz')"
  printf 'EXISTING-IMMUTABLE-GOMOD\n' > "${gcs_caches}/go-mod-v1-aabbccdd11223344.${ext}"
  printf 'EXISTING-IMMUTABLE-GOBUILD\n' > "${gcs_caches}/go-build-v1-aabbccdd11223344.${ext}"

  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  WORK_TMP="${pr_cache_root}/tmp" \
  CACHE_PREFIX="gs://hugo-517401-hugo-ci-cache/caches" \
  CACHE_DIR="$pr_cache_root" \
  GOMODCACHE="${pr_cache_root}/gomod" \
  GOCACHE="${pr_cache_root}/gobuild" \
  PNPM_STORE_DIR="${pr_cache_root}/pnpm" \
  TF_PLUGIN_CACHE_DIR="${pr_cache_root}/tf" \
  PUB_CACHE="${pr_cache_root}/pub" \
  GO_SUM_HASH="aabbccdd11223344" \
  PNPM_LOCK_HASH="9988776655443322" \
  BASE_SHORT_SHA="deadbeef1234" \
  PUBSPEC_HASH="none" \
  NEED_GO=1 NEED_PNPM=1 NEED_INFRA=1 NEED_FLUTTER=0 \
  TOOLS_GO_FRESH=0 TOOLS_NODE_FRESH=0 TOOLS_INFRA_FRESH=0 TOOLS_OPENAPI_FRESH=0 TOOLS_FLUTTER_FRESH=0 \
  OVERALL_RC=0 SAVE_CACHE=true CI_EVENT_NAME="pull_request" \
    bash -c '
      set -euo pipefail
      eval "$(awk "/^archive_ext\(\)/,/^GO_SUM_HASH=/" "'"$WORKER_SH"'" | sed "\$d")"
      eval "$(awk "/^persist_caches\(\)/,/^if \[ \"\\\$SKIP_TOOL_SETUP\"/" "'"$WORKER_SH"'" | sed "\$d")"
      persist_caches
    ' >/dev/null

  assert_eq "$(cat "${gcs_caches}/go-mod-v1-aabbccdd11223344.${ext}")" "EXISTING-IMMUTABLE-GOMOD" "PR run must NOT overwrite existing go-mod lock-hash cache"
  assert_eq "$(cat "${gcs_caches}/go-build-v1-aabbccdd11223344.${ext}")" "EXISTING-IMMUTABLE-GOBUILD" "PR run must NOT overwrite existing go-build lock-hash cache"
  [ -f "${gcs_caches}/go-build-v1-base-deadbeef1234.${ext}" ] || fail "PR run should seed missing base-SHA go-build cache (--no-clobber)"
  [ -f "${gcs_caches}/tf-plugins-v1-base-deadbeef1234.${ext}" ] || fail "PR run should seed missing base-SHA tf-plugins cache (--no-clobber)"
  [ -f "${gcs_caches}/pnpm-store-v1-9988776655443322.${ext}" ] || fail "PR run should seed missing lock-hash pnpm cache"
  [ ! -e "${gcs_caches}/go-mod-v1-latest.${ext}" ] || fail "PR run must NOT write go-mod-v1-latest"
  [ ! -e "${gcs_caches}/go-build-v1-latest.${ext}" ] || fail "PR run must NOT write go-build-v1-latest"
  [ ! -e "${gcs_caches}/pnpm-store-v1-latest.${ext}" ] || fail "PR run must NOT write pnpm-store-v1-latest"
  [ ! -e "${gcs_caches}/tf-plugins-v1-latest.${ext}" ] || fail "PR run must NOT write tf-plugins-v1-latest"

  # Trusted merge_group run DOES refresh base-SHA, lock-hash, and *-latest caches.
  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  WORK_TMP="${pr_cache_root}/tmp" \
  CACHE_PREFIX="gs://hugo-517401-hugo-ci-cache/caches" \
  CACHE_DIR="$pr_cache_root" \
  GOMODCACHE="${pr_cache_root}/gomod" \
  GOCACHE="${pr_cache_root}/gobuild" \
  PNPM_STORE_DIR="${pr_cache_root}/pnpm" \
  TF_PLUGIN_CACHE_DIR="${pr_cache_root}/tf" \
  PUB_CACHE="${pr_cache_root}/pub" \
  GO_SUM_HASH="aabbccdd11223344" \
  PNPM_LOCK_HASH="9988776655443322" \
  BASE_SHORT_SHA="deadbeef1234" \
  PUBSPEC_HASH="none" \
  NEED_GO=1 NEED_PNPM=1 NEED_INFRA=1 NEED_FLUTTER=0 \
  TOOLS_GO_FRESH=0 TOOLS_NODE_FRESH=0 TOOLS_INFRA_FRESH=0 TOOLS_OPENAPI_FRESH=0 TOOLS_FLUTTER_FRESH=0 \
  OVERALL_RC=0 SAVE_CACHE=true CI_EVENT_NAME="merge_group" \
    bash -c '
      set -euo pipefail
      eval "$(awk "/^archive_ext\(\)/,/^GO_SUM_HASH=/" "'"$WORKER_SH"'" | sed "\$d")"
      eval "$(awk "/^persist_caches\(\)/,/^if \[ \"\\\$SKIP_TOOL_SETUP\"/" "'"$WORKER_SH"'" | sed "\$d")"
      persist_caches
    ' >/dev/null

  [ -f "${gcs_caches}/go-mod-v1-latest.${ext}" ] || fail "merge_group should write go-mod-v1-latest"
  [ -f "${gcs_caches}/go-build-v1-latest.${ext}" ] || fail "merge_group should write go-build-v1-latest"
  [ -f "${gcs_caches}/tf-plugins-v1-latest.${ext}" ] || fail "merge_group should write tf-plugins-v1-latest"

  # 6. JUnit XML sanitization on EMPTY phases_tsv with illegal XML 1.0 numeric character references (&#27;, &#x1b;, &#0;).
  local junit_xml="${work}/empty-phases.xml"
  local empty_tsv="${work}/empty.tsv"
  : > "$empty_tsv"
  cat > "$junit_xml" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<testsuites tests="1" failures="1" errors="0" time="1">
  <testsuite name="web-shard-2" tests="1" failures="1" errors="0" time="1">
    <testcase classname="web" name="renders" time="1">
      <failure message="boom">&#27;[31mred failure&#x1b;[0m &#0;nullref &#x07;bell</failure>
    </testcase>
  </testsuite>
</testsuites>
EOF

  bash -c '
    set -euo pipefail
    eval "$(awk "/^merge_phase_junit\(\)/,/^run_one_segment\(\)/" "'"$WORKER_SH"'" | sed "\$d")"
    merge_phase_junit "web" "2" "'"$junit_xml"'" "'"$empty_tsv"'"
  '

  python3 - "$junit_xml" <<'PYEOF'
import sys, xml.etree.ElementTree as ET
raw = open(sys.argv[1], encoding="utf-8").read()
assert "&#27;" not in raw and "&#x1b;" not in raw and "&#0;" not in raw and "&#x07;" not in raw, f"illegal char refs survived: {raw}"
root = ET.parse(sys.argv[1]).getroot()
failures = [el.text or "" for el in root.findall(".//failure")]
assert any("red failure" in t for t in failures), f"existing testcase failure dropped instead of sanitized: {failures}"
PYEOF
}

# AC4 (R1 Terraform adoption): scripts/cloud/adopt-cloudbuild.sh idempotently adopts pre-existing
# bootstrapped GCS CI bucket and worker SA before terraform plan/apply without 409 Conflict.
test_AC4_terraform_adopt_cloudbuild_idempotency() {
  local work="${TMPDIR_BASE}/ac4-adopt"
  local fake_bin="${work}/bin" state="${work}/state" tf_dir="${work}/env-dev" no_cb_dir="${work}/env-nocb"
  mkdir -p "$fake_bin" "$state" "$tf_dir" "$no_cb_dir"
  make_fake_gcloud "$fake_bin" "$state"

  cat > "${tf_dir}/main.tf" <<'EOF'
module "cloudbuild" {
  source = "../../modules/cloudbuild"
}
EOF
  cat > "${no_cb_dir}/main.tf" <<'EOF'
resource "null_resource" "none" {}
EOF

  # Fake stateful terraform supporting `state list` and `import`.
  : > "${state}/tf_state"
  : > "${state}/tf_calls.log"
  cat > "${fake_bin}/terraform" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
STATE="${FAKE_GCLOUD_STATE:?}"
printf '%s\n' "$*" >> "${STATE}/tf_calls.log"
# Strip leading -chdir=...
if [[ "${1:-}" == -chdir=* ]]; then shift; fi
case "${1:-}:${2:-}" in
  state:list)
    cat "${STATE}/tf_state"
    exit 0
    ;;
  import:*)
    shift
    addr=""
    for a in "$@"; do
      case "$a" in
        -*) ;;
        *)
          if [ -z "$addr" ]; then addr="$a"; fi
          ;;
      esac
    done
    printf '%s\n' "$addr" >> "${STATE}/tf_state"
    exit 0
    ;;
esac
exit 0
EOF
  chmod +x "${fake_bin}/terraform"

  # Pre-create bucket and worker SA in fake GCP.
  mkdir -p "${state}/gcs/hugo-517401-hugo-ci-cache"
  printf 'hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com\n' > "${state}/dedicated_sa_exists"

  # 1. First run adopts both bucket and worker SA into Terraform state.
  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" \
    bash "$ADOPT_SH" --dir "$tf_dir" --project "hugo-517401" >/dev/null
  local tf_calls1
  tf_calls1="$(cat "${state}/tf_calls.log")"
  assert_contains "$tf_calls1" "import -input=false module.cloudbuild.google_storage_bucket.ci_cache[0] hugo-517401-hugo-ci-cache" "adopts pre-existing CI cache bucket"
  assert_contains "$tf_calls1" "import -input=false module.cloudbuild.google_service_account.worker[0] projects/hugo-517401/serviceAccounts/hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com" "adopts pre-existing worker SA"

  # 2. Second run is an idempotent 0-import no-op because both resources are already in state.
  : > "${state}/tf_calls.log"
  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" \
    bash "$ADOPT_SH" --dir "$tf_dir" --project "hugo-517401" >/dev/null
  assert_not_contains "$(cat "${state}/tf_calls.log")" "import" "second adopt run is idempotent no-op"

  # 3. Env dir without module "cloudbuild" skips immediately with zero gcloud/terraform calls.
  : > "${state}/tf_calls.log"
  : > "${state}/calls.log"
  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" \
    bash "$ADOPT_SH" --dir "$no_cb_dir" --project "hugo-517401" >/dev/null
  assert_eq "$(wc -l < "${state}/tf_calls.log" | tr -d '[:space:]')" "0" "non-cloudbuild env makes zero terraform calls"
  assert_eq "$(wc -l < "${state}/calls.log" | tr -d '[:space:]')" "0" "non-cloudbuild env makes zero gcloud calls"

  # 4. Auto-loaded tfvars files (terraform.tfvars, terraform.tfvars.json, *.auto.tfvars, *.auto.tfvars.json)
  #    suppress import when cloudbuild_create_bucket/cloudbuild_create_worker_sa is false, while comments are ignored
  #    and later lexical *.auto.tfvars[.json] overrides earlier files.
  local tfvars_dir="${work}/env-tfvars"
  mkdir -p "$tfvars_dir"
  cp "${tf_dir}/main.tf" "${tfvars_dir}/main.tf"
  : > "${state}/tf_state"
  : > "${state}/tf_calls.log"
  : > "${state}/calls.log"

  cat > "${tfvars_dir}/terraform.tfvars" <<'EOF'
# commented-out line should be ignored: cloudbuild_create_worker_sa = true
cloudbuild_create_bucket = false
EOF
  cat > "${tfvars_dir}/10-override.auto.tfvars.json" <<'EOF'
{
  "cloudbuild_create_worker_sa": false
}
EOF

  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" \
    bash "$ADOPT_SH" --dir "$tfvars_dir" --project "hugo-517401" >/dev/null
  assert_eq "$(wc -l < "${state}/tf_calls.log" | tr -d '[:space:]')" "0" "tfvars false skips terraform import for both bucket and SA"
  assert_eq "$(wc -l < "${state}/calls.log" | tr -d '[:space:]')" "0" "tfvars false skips gcloud checks for both bucket and SA"

  # Later lexical *.auto.tfvars re-enabling worker_sa causes ONLY worker_sa to be imported.
  cat > "${tfvars_dir}/20-enable-sa.auto.tfvars" <<'EOF'
cloudbuild_create_worker_sa = true // inline comment
EOF
  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" \
    bash "$ADOPT_SH" --dir "$tfvars_dir" --project "hugo-517401" >/dev/null
  local tf_calls_partial
  tf_calls_partial="$(cat "${state}/tf_calls.log")"
  assert_not_contains "$tf_calls_partial" "ci_cache[0]" "bucket remains skipped via terraform.tfvars false"
  assert_contains "$tf_calls_partial" "import -input=false module.cloudbuild.google_service_account.worker[0]" "lexical *.auto.tfvars override enables SA adoption"

  # 5. Verify make/cloud/deploy.mk wires adopt-cloudbuild.sh into cloud-up no_impersonate=1 path.
  local deploy_mk
  deploy_mk="$(cat "${ROOT}/make/cloud/deploy.mk")"
  assert_contains "$deploy_mk" "scripts/cloud/adopt-cloudbuild.sh" "make/cloud/deploy.mk invokes adopt-cloudbuild.sh in cloud-up"
}

# AC5 (CR-025): Verify Go unit/contract deduplication (preserving --build-all and non-unit dirs
# like tests/parity), parallel infra-segment.sh worker pool (overlapping runs + fail-closed +
# sequential Docker override), and Flutter --concurrency flags (isolating packages/hugo_chat).
test_AC5_cr025_go_dedup_parallel_infra_and_flutter_concurrency() {
  local work="${TMPDIR_BASE}/ac5-cr025"
  mkdir -p "$work"

  # 1. go-segment.sh contract deduplication: skips unit-covered dirs when HUGO_GO_UNIT_ALREADY_RAN=1,
  #    STILL runs --build-all and STILL runs uncovered dirs (e.g. tests/parity), and stays unchanged standalone.
  local go_dir="${work}/go-dedup"
  mkdir -p "${go_dir}/make/core" "${go_dir}/scripts/ci" "${go_dir}/pkg/ports" "${go_dir}/tests/parity" "${go_dir}/bin"
  cp "${ROOT}/scripts/ci/go-segment.sh" "${go_dir}/scripts/ci/go-segment.sh"
  printf '#!/usr/bin/env bash\nexit 0\n' > "${go_dir}/make/core/check-go.sh"
  chmod +x "${go_dir}/make/core/check-go.sh"
  printf 'package ports\n' > "${go_dir}/pkg/ports/ports.go"
  printf 'package ports\n' > "${go_dir}/pkg/ports/ports_test.go"
  printf 'package parity\n' > "${go_dir}/tests/parity/parity_test.go"

  local go_calls="${work}/fake-go-calls.log"
  cat > "${go_dir}/bin/go" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${go_calls}"
exit 0
EOF
  chmod +x "${go_dir}/bin/go"

  # 1a. Covered dir + --build-all with HUGO_GO_UNIT_ALREADY_RAN=1: skips go test, STILL runs go build ./...
  : > "$go_calls"
  local dedup_out
  dedup_out="$(cd "$go_dir" && GO="${go_dir}/bin/go" HUGO_GO_UNIT_ALREADY_RAN=1 HUGO_GO_UNIT_DIRS="pkg/ports internal/auth" \
    bash scripts/ci/go-segment.sh contract --build-all pkg/ports)"
  assert_contains "$dedup_out" "skipping redundant go test for unit-covered dir(s): pkg/ports" "logs skipped redundant contract dir"
  assert_not_contains "$(cat "$go_calls")" "test" "unit-covered dir must not rerun go test"
  assert_contains "$(cat "$go_calls")" "build ./..." "--build-all must still run go build ./..."

  # 1b. Uncovered dir (tests/parity) MUST still run even when HUGO_GO_UNIT_ALREADY_RAN=1!
  : > "$go_calls"
  (cd "$go_dir" && GO="${go_dir}/bin/go" HUGO_GO_UNIT_ALREADY_RAN=1 HUGO_GO_UNIT_DIRS="cmd/hugod internal/bot" \
    bash scripts/ci/go-segment.sh contract tests/parity) >/dev/null
  assert_contains "$(cat "$go_calls")" "test ./tests/parity/..." "non-unit dir tests/parity must still execute go test"

  # 1c. Standalone call (without HUGO_GO_UNIT_ALREADY_RAN=1) runs go test on pkg/ports as before.
  : > "$go_calls"
  (cd "$go_dir" && GO="${go_dir}/bin/go" \
    bash scripts/ci/go-segment.sh contract --build-all pkg/ports) >/dev/null
  assert_contains "$(cat "$go_calls")" "test ./pkg/ports/..." "standalone contract call runs go test"
  assert_contains "$(cat "$go_calls")" "build ./..." "standalone contract call runs go build ./..."

  # 2. infra-segment.sh parallel execution: 4 sleeping tests overlap when INFRA_TEST_JOBS=4 and fail closed on error.
  local inf_dir="${work}/infra-par" inf_log="${work}/infra-par.log"
  mkdir -p "${inf_dir}/scripts/ci" "${inf_dir}/tests/infra"
  cp "${ROOT}/scripts/ci/infra-segment.sh" "${inf_dir}/scripts/ci/infra-segment.sh"
  cp "${ROOT}/scripts/ci/shard.sh" "${inf_dir}/scripts/ci/shard.sh"
  chmod +x "${inf_dir}/scripts/ci/infra-segment.sh" "${inf_dir}/scripts/ci/shard.sh"
  : > "$inf_log"
  for n in 1 2 3 4; do
    cat > "${inf_dir}/tests/infra/p${n}_test.sh" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf 'start p${n} %s\n' "\$(date +%s)" >> "${inf_log}"
sleep 1
printf 'end p${n} %s\n' "\$(date +%s)" >> "${inf_log}"
echo "PASS p${n}"
EOF
    chmod +x "${inf_dir}/tests/infra/p${n}_test.sh"
  done
  local inf_out
  inf_out="$(cd "$inf_dir" && env -u HUGO_CI_SKIP_INFRA_TESTS -u SHARD_INDEX -u SHARD_TOTAL INFRA_TEST_JOBS=4 \
    bash scripts/ci/infra-segment.sh unit)"
  assert_contains "$inf_out" "running 4 test(s) in parallel (jobs=4)" "infra-segment logs parallel worker count"
  assert_contains "$inf_out" "PASS p1" "infra-segment prints buffered test log"
  assert_contains "$inf_out" "PASS p4" "infra-segment prints all test logs"
  python3 - "$inf_log" <<'PYEOF'
import sys
starts, ends = {}, {}
for line in open(sys.argv[1], encoding="utf-8"):
    act, name, ts = line.strip().split()
    (starts if act == "start" else ends)[name] = int(ts)
assert len(starts) == 4 and len(ends) == 4, (starts, ends)
assert max(starts.values()) <= min(ends.values()), f"expected all 4 infra tests to overlap in parallel: starts={starts} ends={ends}"
PYEOF

  # Fail-closed check: one failing test in parallel mode exits non-zero and prints failure output.
  cat > "${inf_dir}/tests/infra/p3_test.sh" <<'EOF'
#!/usr/bin/env bash
echo "synthetic-p3-failure" >&2
exit 7
EOF
  chmod +x "${inf_dir}/tests/infra/p3_test.sh"
  local fail_inf_rc=0 fail_inf_out=""
  set +e
  fail_inf_out="$(cd "$inf_dir" && env -u HUGO_CI_SKIP_INFRA_TESTS -u SHARD_INDEX -u SHARD_TOTAL INFRA_TEST_JOBS=4 \
    bash scripts/ci/infra-segment.sh unit 2>&1)"
  fail_inf_rc=$?
  set -e
  assert_eq "$fail_inf_rc" "7" "parallel infra-segment propagates failing test exit code"
  assert_contains "$fail_inf_out" "synthetic-p3-failure" "parallel infra-segment prints failing test stderr"

  # 3. flutter-segment.sh passes --concurrency=1 for packages/hugo_chat and --concurrency=<N> for apps/hugo_app.
  local fl_dir="${work}/flutter-conc" fl_calls="${work}/flutter-calls.log"
  mkdir -p "${fl_dir}/scripts/ci" "${fl_dir}/bin" \
    "${fl_dir}/apps/hugo_app/test" "${fl_dir}/apps/hugo_app/.dart_tool" \
    "${fl_dir}/packages/hugo_chat/test" "${fl_dir}/packages/hugo_chat/.dart_tool"
  cp "${ROOT}/scripts/ci/flutter-segment.sh" "${fl_dir}/scripts/ci/flutter-segment.sh"
  printf 'name: hugo_app\ndependencies:\n  flutter:\n    sdk: flutter\n' > "${fl_dir}/apps/hugo_app/pubspec.yaml"
  printf 'name: hugo_chat\ndependencies:\n  flutter:\n    sdk: flutter\n' > "${fl_dir}/packages/hugo_chat/pubspec.yaml"
  printf '{}\n' > "${fl_dir}/apps/hugo_app/.dart_tool/package_config.json"
  printf '{}\n' > "${fl_dir}/packages/hugo_chat/.dart_tool/package_config.json"
  printf 'void main() {}\n' > "${fl_dir}/apps/hugo_app/test/smoke_test.dart"
  printf 'void main() {}\n' > "${fl_dir}/packages/hugo_chat/test/bench_test.dart"
  cat > "${fl_dir}/bin/flutter" <<EOF
#!/usr/bin/env bash
printf '%s %s\n' "\$(basename "\$PWD")" "\$*" >> "${fl_calls}"
exit 0
EOF
  chmod +x "${fl_dir}/bin/flutter"

  : > "$fl_calls"
  (cd "$fl_dir" && PATH="${fl_dir}/bin:${PATH}" GOMAXPROCS=8 bash scripts/ci/flutter-segment.sh unit)
  assert_contains "$(cat "$fl_calls")" "hugo_app test --concurrency=8" "apps/hugo_app runs flutter test with --concurrency=8"
  assert_contains "$(cat "$fl_calls")" "hugo_chat test --concurrency=1" "packages/hugo_chat isolates frame-budget benchmark at --concurrency=1"

  : > "$fl_calls"
  (cd "$fl_dir" && PATH="${fl_dir}/bin:${PATH}" FLUTTER_TEST_CONCURRENCY=3 bash scripts/ci/flutter-segment.sh unit)
  assert_contains "$(cat "$fl_calls")" "hugo_app test --concurrency=3" "FLUTTER_TEST_CONCURRENCY override applies to hugo_app"
  assert_contains "$(cat "$fl_calls")" "hugo_chat test --concurrency=3" "FLUTTER_TEST_CONCURRENCY override applies to hugo_chat"

  # 4. openapi-segment.sh contract fail-closed behavior (Bugbot R1 regression tests):
  #    (4a) else-branch invalid YAML exits non-zero even when breaking.sh would pass,
  #    (4b) overlap path mirrors dirty broken OpenAPI edits into isolated worktree and fails closed,
  #    (4c) overlap path preserves errexit inside run_in_isolated_workspace if dirty-tree mirror fails.
  if python3 -c 'import yaml' >/dev/null 2>&1; then
    local oa_yaml_dir="${work}/openapi-bad-yaml"
    mkdir -p "${oa_yaml_dir}/scripts/ci" "${oa_yaml_dir}/scripts/openapi" "${oa_yaml_dir}/api/openapi"
    cp "${ROOT}/scripts/ci/openapi-segment.sh" "${oa_yaml_dir}/scripts/ci/openapi-segment.sh"
    printf 'openapi: [unclosed\n' > "${oa_yaml_dir}/api/openapi/broken.yaml"
    cat > "${oa_yaml_dir}/scripts/openapi/breaking.sh" <<EOF
#!/usr/bin/env bash
touch "${oa_yaml_dir}/breaking-ran"
exit 0
EOF
    chmod +x "${oa_yaml_dir}/scripts/openapi/breaking.sh"

    local oa_yaml_rc=0
    set +e
    (cd "$oa_yaml_dir" && bash scripts/ci/openapi-segment.sh contract) >/dev/null 2>&1
    oa_yaml_rc=$?
    set -e
    [ "$oa_yaml_rc" -ne 0 ] || fail "openapi-segment.sh contract must fail closed on invalid YAML in else branch"
    [ ! -e "${oa_yaml_dir}/breaking-ran" ] || fail "breaking.sh must not run after validate_yaml_files fails"
  fi

  local oa_repo="${work}/openapi-overlap"
  mkdir -p "${oa_repo}/scripts/ci" "${oa_repo}/scripts/openapi" "${oa_repo}/api/openapi" "${oa_repo}/tests/contract"
  cp "${ROOT}/scripts/ci/openapi-segment.sh" "${oa_repo}/scripts/ci/openapi-segment.sh"
  cat > "${oa_repo}/scripts/ci/go-segment.sh" <<'EOF'
#!/usr/bin/env bash
echo "[stub-go-segment] ran $*"
exit 0
EOF
  chmod +x "${oa_repo}/scripts/ci/go-segment.sh"
  printf 'package contract\n' > "${oa_repo}/tests/contract/stub_test.go"
  printf 'openapi: 3.1.0\ninfo:\n  title: clean\n' > "${oa_repo}/api/openapi/spec.yaml"
  cat > "${oa_repo}/scripts/openapi/sync.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [ -n "${SYNC_SENTINEL:-}" ]; then
  touch "$SYNC_SENTINEL"
fi
if grep -q 'BROKEN_DIRTY_EDIT' api/openapi/spec.yaml; then
  echo "sync detected broken dirty OpenAPI edit" >&2
  exit 11
fi
echo "sync clean"
EOF
  chmod +x "${oa_repo}/scripts/openapi/sync.sh"
  git -C "$oa_repo" init -q -b main
  git -C "$oa_repo" config user.email "test@acme.test"
  git -C "$oa_repo" config user.name "Test"
  git -C "$oa_repo" add -A
  git -C "$oa_repo" commit -q -m "base clean openapi"

  # 4b. Uncommitted broken edit is mirrored into isolated worktree and fails contract with exit 11.
  printf '\n# BROKEN_DIRTY_EDIT\n' >> "${oa_repo}/api/openapi/spec.yaml"
  local oa_dirty_out="" oa_dirty_rc=0
  set +e
  oa_dirty_out="$(cd "$oa_repo" && bash scripts/ci/openapi-segment.sh contract 2>&1)"
  oa_dirty_rc=$?
  set -e
  assert_eq "$oa_dirty_rc" "11" "openapi-segment.sh contract propagates sync.sh failure on dirty OpenAPI edit"
  assert_contains "$oa_dirty_out" "sync detected broken dirty OpenAPI edit" "dirty edit mirrored into isolated worktree"
  assert_contains "$oa_dirty_out" "[stub-go-segment] ran contract tests/contract" "overlapped tests/contract log still emitted"
  assert_eq "$(git -C "$oa_repo" worktree list --porcelain | grep -c '^worktree ')" "1" "isolated worktree cleaned up after dirty-edit failure"

  # 4c. Failure during dirty-tree mirror (git diff) aborts BEFORE running sync.sh (never silently falls back to clean HEAD).
  local oa_fake_bin="${work}/oa-fake-bin"
  local real_git
  real_git="$(command -v git)"
  mkdir -p "$oa_fake_bin"
  cat > "${oa_fake_bin}/git" <<EOF
#!/usr/bin/env bash
for arg in "\$@"; do
  if [ "\$arg" = "diff" ]; then
    echo "synthetic git diff failure during mirror" >&2
    exit 42
  fi
done
exec "${real_git}" "\$@"
EOF
  chmod +x "${oa_fake_bin}/git"

  local oa_mirror_sentinel="${work}/oa-mirror-sync-ran"
  local oa_mirror_rc=0
  set +e
  (cd "$oa_repo" && PATH="${oa_fake_bin}:${PATH}" SYNC_SENTINEL="$oa_mirror_sentinel" bash scripts/ci/openapi-segment.sh contract) >/dev/null 2>&1
  oa_mirror_rc=$?
  set -e
  [ "$oa_mirror_rc" -ne 0 ] || fail "openapi-segment.sh contract must fail closed when dirty-tree mirror fails"
  [ ! -e "$oa_mirror_sentinel" ] || fail "sync.sh must NOT run against clean HEAD when dirty-tree mirror fails"
  assert_eq "$(git -C "$oa_repo" worktree list --porcelain | grep -c '^worktree ')" "1" "isolated worktree cleaned up after mirror failure"
}

# AC6 (CR-027): Verify CLOUDBUILD_MAX_PARALLEL=8 default, HUGO_CLOUDBUILD_ACTIVE_LANES=min(lane_count, max_parallel),
# exact 32-vCPU / 32-GB partitioning for lane_count=16 (active=8 -> cores=4, p=2, parallel=2),
# lane_count=4 (active=4 -> cores=8, p=4, parallel=4), and lane_count=1 (active=1 -> cores=32, p=16, parallel=16),
# plus bounded worker concurrency in go-segment.sh, infra-segment.sh, node-segment.sh, and flutter-segment.sh.
test_AC6_cr027_cloudbuild_active_lane_cap_and_cpu_ram_partitioning() {
  local work="${TMPDIR_BASE}/ac6-cr027"
  local fake_bin="${work}/bin" state="${work}/state" repo="${work}/repo"
  mkdir -p "$fake_bin" "$state" "$repo/scripts/ci"
  make_fake_gcloud "$fake_bin" "$state"

  cp "$WORKER_SH" "$repo/scripts/ci/cloudbuild-worker.sh"
  cat > "$repo/scripts/ci/segments.yaml" <<'EOF'
version: 1
budget_seconds: 600
segments:
  go-cloud:
    kind: go
    commands:
      lint: "true"
      unit: "bash scripts/ci/go-segment.sh unit ./internal/cloud/..."
      contract: "true"
  go-bot:
    kind: go
    commands:
      lint: "true"
      unit: "bash scripts/ci/go-segment.sh unit ./internal/bot/..."
      contract: "true"
  go-core:
    kind: go
    commands:
      lint: "true"
      unit: "bash scripts/ci/go-segment.sh unit ./internal/core/..."
      contract: "true"
  infra:
    kind: infra
    commands:
      lint: "true"
      unit: "bash scripts/ci/fake-infra-lane.sh"
      contract: "true"
EOF
  cat > "$repo/scripts/ci/shard.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'example.com/hugo/%s/s%s\n' "${SEGMENT:?}" "${SHARD_INDEX:-1}"
EOF
  chmod +x "$repo/scripts/ci/shard.sh"
  cat > "$repo/scripts/ci/go-race-split.py" <<'EOF'
import argparse, pathlib
p = argparse.ArgumentParser()
p.add_argument("--event-name")
p.add_argument("--changed-dirs-json")
p.add_argument("--shard-pkgs-file")
p.add_argument("--race-out")
p.add_argument("--std-out")
a = p.parse_args()
pathlib.Path(a.race_out).write_text(pathlib.Path(a.shard_pkgs_file).read_text(encoding="utf-8"), encoding="utf-8")
pathlib.Path(a.std_out).write_text("", encoding="utf-8")
EOF
  cat > "$repo/scripts/ci/fake-infra-lane.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
slot="${FAKE_ACTIVE_DIR:?}/${SEGMENT}-s${SHARD_INDEX:-1}"
touch "$slot"
active_now="$(ls -1 "${FAKE_ACTIVE_DIR}" | wc -l | tr -d '[:space:]')"
printf 'infra %s/%s active_env=%s gomax=%s concurrent=%s\n' \
  "${SHARD_INDEX:-1}" "${SHARD_TOTAL:-1}" "${HUGO_CLOUDBUILD_ACTIVE_LANES:-unset}" "${GOMAXPROCS:-unset}" "$active_now" >> "${FAKE_EVENT_LOG:?}"
sleep 0.3
rm -f "$slot"
EOF
  chmod +x "$repo/scripts/ci/fake-infra-lane.sh"

  local go_bin_dir="${work}/go-bin"
  mkdir -p "$go_bin_dir"
  cat > "${go_bin_dir}/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "test" ]; then
  slot="${FAKE_ACTIVE_DIR:?}/${SEGMENT}-s${SHARD_INDEX:-1}"
  touch "$slot"
  active_now="$(ls -1 "${FAKE_ACTIVE_DIR}" | wc -l | tr -d '[:space:]')"
  printf 'go %s %s/%s active_env=%s gomax=%s concurrent=%s args=%s\n' \
    "${SEGMENT:?}" "${SHARD_INDEX:-1}" "${SHARD_TOTAL:-1}" "${HUGO_CLOUDBUILD_ACTIVE_LANES:-unset}" "${GOMAXPROCS:-unset}" "$active_now" "$*" >> "${FAKE_EVENT_LOG:?}"
  sleep 0.3
  rm -f "$slot"
  printf '{"Action":"pass","Package":"example.com/hugo/%s/s%s","Test":"TestBudget","Elapsed":0.01}\n' "${SEGMENT:?}" "${SHARD_INDEX:-1}"
fi
EOF
  chmod +x "${go_bin_dir}/go"

  git -C "$repo" init -q -b main
  git -C "$repo" config user.email "test@acme.test"
  git -C "$repo" config user.name "Test"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "init cr027 repo"

  # Helper to generate N-lane plan JSON (16 = 12 Go + 4 infra; 4 = 4 Go; 1 = 1 Go).
  python3 - "$work" <<'PYEOF'
import json, os, sys

work = sys.argv[1]

def write_plan(name, lanes):
    plan = {
        "version": "0.1.0.99.abcdef123",
        "base_ref": "origin/main",
        "caller_event_name": "pull_request",
        "project_id": "hugo-517401",
        "region": "us-central1",
        "run_key": f"cr027-{name}",
        "artifacts_uri": f"gs://hugo-517401-hugo-ci-cache/artifacts/cr027-{name}",
        "changed_go_dirs": ["*"],
        "segments": sorted({l["seg"] for l in lanes}),
        "matrix": [
            {
                "lane": f"{l['seg']} ({l['shard']}/{l['total']})" if l["total"] > 1 else l["seg"],
                "lane_slug": f"{l['seg']}-s{l['shard']}" if l["total"] > 1 else l["seg"],
                "segments_json": json.dumps([{"segment": l["seg"], "kind": l["kind"], "shard": l["shard"], "total_shards": l["total"]}]),
                "segments_csv": f",{l['seg']},",
                "kinds_csv": f",{l['kind']},",
                "timeout_minutes": 30,
            }
            for l in lanes
        ],
    }
    with open(os.path.join(work, f"plan-{name}.json"), "w", encoding="utf-8") as fh:
        json.dump(plan, fh, indent=2)

lanes_16 = (
    [{"seg": "go-cloud", "kind": "go", "shard": i, "total": 4} for i in range(1, 5)]
    + [{"seg": "go-bot", "kind": "go", "shard": i, "total": 4} for i in range(1, 5)]
    + [{"seg": "go-core", "kind": "go", "shard": i, "total": 4} for i in range(1, 5)]
    + [{"seg": "infra", "kind": "infra", "shard": i, "total": 4} for i in range(1, 5)]
)
write_plan("16", lanes_16)
write_plan("4", [{"seg": "go-cloud", "kind": "go", "shard": i, "total": 4} for i in range(1, 5)])
write_plan("1", [{"seg": "go-cloud", "kind": "go", "shard": 1, "total": 1}])
PYEOF

  # 1. lane_count=16 with default CLOUDBUILD_MAX_PARALLEL=8 on 32 vCPUs:
  #    active=8 -> cores_per_lane=4, GOMAXPROCS=4, -p 2, -parallel 2, max concurrent <= 8 across 2 waves.
  local log16="${work}/events-16.log" act16="${work}/active-16" out16="${work}/out-16" wout16=""
  mkdir -p "$act16"
  : > "$log16"
  wout16="$(
    cd "$repo"
    PATH="${go_bin_dir}:${PATH}" \
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_EVENT_LOG="$log16" \
    FAKE_ACTIVE_DIR="$act16" \
    CLOUDBUILD_TOTAL_CPUS=32 \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "${work}/plan-16.json" --out-dir "$out16"
  )"
  assert_contains "$wout16" "max_parallel=8 resolved_lanes=16 concurrent_lanes=8" "16 planned lanes capped to 8 active lanes by default"
  assert_contains "$wout16" "active_lanes=8" "16-lane run logs active_lanes=8"
  python3 - "$log16" "$out16/summary.json" <<'PYEOF'
import json, re, sys

lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
go_lines = [l for l in lines if l.startswith("go ")]
infra_lines = [l for l in lines if l.startswith("infra ")]
assert len(go_lines) == 12, f"expected 12 Go shard runs, got {len(go_lines)}: {lines}"
assert len(infra_lines) == 4, f"expected 4 infra shard runs, got {len(infra_lines)}: {lines}"
max_conc = 0
for l in lines:
    assert "active_env=8 " in l, f"expected HUGO_CLOUDBUILD_ACTIVE_LANES=8 in every lane: {l}"
    assert "gomax=4 " in l, f"expected GOMAXPROCS=4 in every lane: {l}"
    m = re.search(r"concurrent=(\d+)", l)
    assert m, l
    max_conc = max(max_conc, int(m.group(1)))
assert max_conc <= 8, f"expected peak concurrency <= 8 (2 waves), observed {max_conc}"
for l in go_lines:
    assert "-race -timeout 15m -p 2 -parallel 2" in l, f"expected -p 2 -parallel 2 at 8 active lanes: {l}"
summary = json.load(open(sys.argv[2], encoding="utf-8"))
assert summary["status"] == "PASS" and len(summary["segments"]) == 16, summary
PYEOF

  # 2. lane_count=4 on 32 vCPUs: active=4 -> cores_per_lane=8, GOMAXPROCS=8, -p 4, -parallel 4.
  local log4="${work}/events-4.log" act4="${work}/active-4" out4="${work}/out-4" wout4=""
  mkdir -p "$act4"
  : > "$log4"
  wout4="$(
    cd "$repo"
    PATH="${go_bin_dir}:${PATH}" \
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_EVENT_LOG="$log4" \
    FAKE_ACTIVE_DIR="$act4" \
    CLOUDBUILD_TOTAL_CPUS=32 \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "${work}/plan-4.json" --out-dir "$out4"
  )"
  assert_contains "$wout4" "max_parallel=8 resolved_lanes=4 concurrent_lanes=4" "4 planned lanes run with 4 active lanes"
  python3 - "$log4" <<'PYEOF'
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
assert len(lines) == 4, lines
for l in lines:
    assert "active_env=4 " in l and "gomax=8 " in l, l
    assert "-race -timeout 15m -p 4 -parallel 4" in l, l
PYEOF

  # 3. lane_count=1 on 32 vCPUs: active=1 -> cores_per_lane=32, GOMAXPROCS=32, -p 16, -parallel 16.
  local log1="${work}/events-1.log" act1="${work}/active-1" out1="${work}/out-1" wout1=""
  mkdir -p "$act1"
  : > "$log1"
  wout1="$(
    cd "$repo"
    PATH="${go_bin_dir}:${PATH}" \
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_EVENT_LOG="$log1" \
    FAKE_ACTIVE_DIR="$act1" \
    CLOUDBUILD_TOTAL_CPUS=32 \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "${work}/plan-1.json" --out-dir "$out1"
  )"
  assert_contains "$wout1" "max_parallel=8 resolved_lanes=1 concurrent_lanes=1" "1 planned lane runs with 1 active lane"
  python3 - "$log1" <<'PYEOF'
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
assert len(lines) == 1, lines
assert "active_env=1 " in lines[0] and "gomax=32 " in lines[0], lines[0]
assert "-race -timeout 15m -p 16 -parallel 16" in lines[0], lines[0]
PYEOF

  # 4. Explicit CLOUDBUILD_MAX_PARALLEL=16 override on lane_count=16: active=16 -> cores=2, -p 1, -parallel 2.
  local log16o="${work}/events-16-override.log" act16o="${work}/active-16-override" out16o="${work}/out-16-override"
  mkdir -p "$act16o"
  : > "$log16o"
  (
    cd "$repo"
    PATH="${go_bin_dir}:${PATH}" \
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_EVENT_LOG="$log16o" \
    FAKE_ACTIVE_DIR="$act16o" \
    CLOUDBUILD_TOTAL_CPUS=32 \
    CLOUDBUILD_MAX_PARALLEL=16 \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "${work}/plan-16.json" --out-dir "$out16o" >/dev/null
  )
  python3 - "$log16o" <<'PYEOF'
import sys
go_lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.startswith("go ")]
assert len(go_lines) == 12, go_lines
for l in go_lines:
    assert "active_env=16 " in l and "gomax=2 " in l, l
    assert "-race -timeout 15m -p 1 -parallel 2" in l, l
PYEOF

  # 5. go-segment.sh standalone Cloud Build partitioning (lint, unit, contract --build-all).
  local go_seg_dir="${work}/go-seg" go_seg_calls="${work}/go-seg-calls.log"
  mkdir -p "${go_seg_dir}/make/core" "${go_seg_dir}/scripts/ci" "${go_seg_dir}/pkg/ports" "${go_seg_dir}/bin"
  cp "${ROOT}/scripts/ci/go-segment.sh" "${go_seg_dir}/scripts/ci/go-segment.sh"
  printf '#!/usr/bin/env bash\nexit 0\n' > "${go_seg_dir}/make/core/check-go.sh"
  chmod +x "${go_seg_dir}/make/core/check-go.sh"
  printf 'package ports\n' > "${go_seg_dir}/pkg/ports/p.go"
  printf 'package ports\n' > "${go_seg_dir}/pkg/ports/p_test.go"
  cat > "${go_seg_dir}/bin/go" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = "env" ] && [ "\${2:-}" = "GOROOT" ]; then
  printf '/nonexistent\n'
  exit 0
fi
printf 'GOMAXPROCS=%s %s\n' "\${GOMAXPROCS:-unset}" "\$*" >> "${go_seg_calls}"
exit 0
EOF
  chmod +x "${go_seg_dir}/bin/go"

  # 5a. active=8 on 32 vCPUs (even with stale caller GOMAXPROCS=16): clamped to 4, -p 2 -parallel 2.
  : > "$go_seg_calls"
  (cd "$go_seg_dir" && GO="${go_seg_dir}/bin/go" HUGO_GO_SKIP_GOFMT=1 CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=8 GOMAXPROCS=16 \
    bash scripts/ci/go-segment.sh lint pkg/ports) >/dev/null
  (cd "$go_seg_dir" && GO="${go_seg_dir}/bin/go" CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=8 GOMAXPROCS=16 \
    bash scripts/ci/go-segment.sh unit pkg/ports) >/dev/null
  (cd "$go_seg_dir" && GO="${go_seg_dir}/bin/go" CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=8 GOMAXPROCS=16 \
    bash scripts/ci/go-segment.sh contract --build-all pkg/ports) >/dev/null
  assert_contains "$(cat "$go_seg_calls")" "GOMAXPROCS=4 vet -p 2 ./pkg/ports/..." "go-segment lint bounds go vet to -p 2 at 8 active lanes"
  assert_contains "$(cat "$go_seg_calls")" "GOMAXPROCS=4 test -p 2 -parallel 2 ./pkg/ports/..." "go-segment unit/contract bounds go test to GOMAXPROCS=4 -p 2 -parallel 2"
  assert_contains "$(cat "$go_seg_calls")" "GOMAXPROCS=4 build -p 2 ./..." "go-segment --build-all bounds go build to -p 2"

  # 5b. active=4 on 32 vCPUs -> GOMAXPROCS=8 -p 4 -parallel 4; active=1 -> GOMAXPROCS=32 -p 16 -parallel 16.
  : > "$go_seg_calls"
  (cd "$go_seg_dir" && env -u GOMAXPROCS GO="${go_seg_dir}/bin/go" CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=4 \
    bash scripts/ci/go-segment.sh unit pkg/ports) >/dev/null
  (cd "$go_seg_dir" && env -u GOMAXPROCS GO="${go_seg_dir}/bin/go" CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=1 \
    bash scripts/ci/go-segment.sh unit pkg/ports) >/dev/null
  assert_contains "$(cat "$go_seg_calls")" "GOMAXPROCS=8 test -p 4 -parallel 4 ./pkg/ports/..." "go-segment at 4 active lanes uses GOMAXPROCS=8 -p 4 -parallel 4"
  assert_contains "$(cat "$go_seg_calls")" "GOMAXPROCS=32 test -p 16 -parallel 16 ./pkg/ports/..." "go-segment at 1 active lane uses GOMAXPROCS=32 -p 16 -parallel 16"

  # 6. infra-segment.sh bounds default infra_jobs and GOMAXPROCS to cores_per_lane under HUGO_CLOUDBUILD_ACTIVE_LANES.
  local inf_dir="${work}/infra-cb"
  mkdir -p "${inf_dir}/scripts/ci" "${inf_dir}/tests/infra"
  cp "${ROOT}/scripts/ci/infra-segment.sh" "${inf_dir}/scripts/ci/infra-segment.sh"
  cp "${ROOT}/scripts/ci/shard.sh" "${inf_dir}/scripts/ci/shard.sh"
  for n in 1 2 3; do
    cat > "${inf_dir}/tests/infra/cb${n}_test.sh" <<'EOF'
#!/usr/bin/env bash
printf 'INFRA_GOMAX=%s\n' "${GOMAXPROCS:-unset}"
EOF
    chmod +x "${inf_dir}/tests/infra/cb${n}_test.sh"
  done
  local inf_cb16="" inf_cb8=""
  inf_cb16="$(cd "$inf_dir" && env -u GOMAXPROCS -u INFRA_TEST_JOBS -u HUGO_CI_SKIP_INFRA_TESTS -u SHARD_INDEX -u SHARD_TOTAL \
    CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=16 bash scripts/ci/infra-segment.sh unit)"
  assert_contains "$inf_cb16" "running 3 test(s) in parallel (jobs=2)" "infra-segment caps default jobs to cores_per_lane=2 when active_lanes=16"
  assert_contains "$inf_cb16" "INFRA_GOMAX=2" "infra-segment exports GOMAXPROCS=2 when active_lanes=16"

  inf_cb8="$(cd "$inf_dir" && env -u GOMAXPROCS -u INFRA_TEST_JOBS -u HUGO_CI_SKIP_INFRA_TESTS \
    SHARD_INDEX=1 SHARD_TOTAL=2 CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=8 bash scripts/ci/infra-segment.sh unit)"
  assert_contains "$inf_cb8" "jobs=3" "sharded infra-segment keeps jobs=3 (<= cores_per_lane=4) when active_lanes=8"
  assert_contains "$inf_cb8" "INFRA_GOMAX=4" "infra-segment exports GOMAXPROCS=4 when active_lanes=8"

  # 7. node-segment.sh bounds Vitest --maxWorkers and UV_THREADPOOL_SIZE to cores_per_lane under HUGO_CLOUDBUILD_ACTIVE_LANES.
  local node_dir="${work}/node-cb" node_calls="${work}/node-cb-calls.log"
  mkdir -p "${node_dir}/scripts/ci" "${node_dir}/bin" "${node_dir}/apps/extension" "${node_dir}/packages/tokens"
  cp "${ROOT}/scripts/ci/node-segment.sh" "${node_dir}/scripts/ci/node-segment.sh"
  printf '{"name":"extension","scripts":{"test":"vitest run"}}\n' > "${node_dir}/apps/extension/package.json"
  printf '{"name":"@hugo/tokens","scripts":{"test":"node build.test.mjs"}}\n' > "${node_dir}/packages/tokens/package.json"
  cat > "${node_dir}/bin/pnpm" <<EOF
#!/usr/bin/env bash
printf 'UV=%s VMW=%s %s\n' "\${UV_THREADPOOL_SIZE:-unset}" "\${VITEST_MAX_WORKERS:-unset}" "\$*" >> "${node_calls}"
exit 0
EOF
  chmod +x "${node_dir}/bin/pnpm"

  : > "$node_calls"
  (cd "$node_dir" && env -u GOMAXPROCS -u VITEST_MAX_WORKERS -u UV_THREADPOOL_SIZE PATH="${node_dir}/bin:${PATH}" \
    CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=8 bash scripts/ci/node-segment.sh unit extension apps/extension)
  assert_contains "$(cat "$node_calls")" "UV=4 VMW=4 --dir apps/extension run test --maxWorkers=4" "node-segment passes --maxWorkers=4 to Vitest at 8 active lanes"
  assert_contains "$(cat "$node_calls")" "UV=4 VMW=4 --dir packages/tokens run --if-present test" "node-segment does not pass --maxWorkers to non-Vitest shared package"

  : > "$node_calls"
  (cd "$node_dir" && env -u GOMAXPROCS -u VITEST_MAX_WORKERS -u UV_THREADPOOL_SIZE PATH="${node_dir}/bin:${PATH}" \
    CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=16 bash scripts/ci/node-segment.sh unit extension apps/extension)
  assert_contains "$(cat "$node_calls")" "UV=2 VMW=2 --dir apps/extension run test --maxWorkers=2" "node-segment passes --maxWorkers=2 to Vitest at 16 active lanes"

  # 8. flutter-segment.sh bounds --concurrency tightly when HUGO_CLOUDBUILD_ACTIVE_LANES >= 4
  #    (cores >= 4 -> 2, cores < 4 -> 1) while keeping packages/hugo_chat benchmark isolated at 1.
  local fl_dir="${work}/flutter-cb" fl_calls="${work}/flutter-cb-calls.log"
  mkdir -p "${fl_dir}/scripts/ci" "${fl_dir}/bin" \
    "${fl_dir}/apps/hugo_app/test" "${fl_dir}/apps/hugo_app/.dart_tool" \
    "${fl_dir}/packages/hugo_chat/test" "${fl_dir}/packages/hugo_chat/.dart_tool"
  cp "${ROOT}/scripts/ci/flutter-segment.sh" "${fl_dir}/scripts/ci/flutter-segment.sh"
  printf 'name: hugo_app\ndependencies:\n  flutter:\n    sdk: flutter\n' > "${fl_dir}/apps/hugo_app/pubspec.yaml"
  printf 'name: hugo_chat\ndependencies:\n  flutter:\n    sdk: flutter\n' > "${fl_dir}/packages/hugo_chat/pubspec.yaml"
  printf '{}\n' > "${fl_dir}/apps/hugo_app/.dart_tool/package_config.json"
  printf '{}\n' > "${fl_dir}/packages/hugo_chat/.dart_tool/package_config.json"
  printf 'void main() {}\n' > "${fl_dir}/apps/hugo_app/test/smoke_test.dart"
  printf 'void main() {}\n' > "${fl_dir}/packages/hugo_chat/test/bench_test.dart"
  cat > "${fl_dir}/bin/flutter" <<EOF
#!/usr/bin/env bash
printf '%s %s\n' "\$(basename "\$PWD")" "\$*" >> "${fl_calls}"
exit 0
EOF
  chmod +x "${fl_dir}/bin/flutter"

  : > "$fl_calls"
  (cd "$fl_dir" && env -u GOMAXPROCS -u FLUTTER_TEST_CONCURRENCY PATH="${fl_dir}/bin:${PATH}" \
    CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=8 bash scripts/ci/flutter-segment.sh unit)
  assert_contains "$(cat "$fl_calls")" "hugo_app test --concurrency=2" "flutter-segment tightens apps/hugo_app to --concurrency=2 at 8 active lanes (cores=4)"
  assert_contains "$(cat "$fl_calls")" "hugo_chat test --concurrency=1" "flutter-segment keeps packages/hugo_chat isolated at --concurrency=1"

  : > "$fl_calls"
  (cd "$fl_dir" && env -u GOMAXPROCS -u FLUTTER_TEST_CONCURRENCY PATH="${fl_dir}/bin:${PATH}" \
    CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=16 bash scripts/ci/flutter-segment.sh unit)
  assert_contains "$(cat "$fl_calls")" "hugo_app test --concurrency=1" "flutter-segment tightens apps/hugo_app to --concurrency=1 at 16 active lanes (cores=2)"

  : > "$fl_calls"
  (cd "$fl_dir" && env -u GOMAXPROCS -u FLUTTER_TEST_CONCURRENCY PATH="${fl_dir}/bin:${PATH}" \
    CLOUDBUILD_TOTAL_CPUS=32 HUGO_CLOUDBUILD_ACTIVE_LANES=2 bash scripts/ci/flutter-segment.sh unit)
  assert_contains "$(cat "$fl_calls")" "hugo_app test --concurrency=8" "flutter-segment allows up to --concurrency=8 when active_lanes=2 (cores=16)"
}

run_test test_AC1_cloudbuild_config_bootstrap_submit_artifacts_and_fail_closed
run_test test_AC1_credential_scrubbing_actas_fallback_and_cross_project_sa
run_test test_AC2_cancellation_workflow_routing_and_secret_redaction
run_test test_AC3_cloudbuild_worker_parallel_lanes_junit_and_fail_closed
run_test test_AC3_errexit_pr_body_relative_paths_corrupt_cache_pr_noclobber_and_junit
run_test test_AC4_terraform_cloudbuild_module_fmt_validate_test_and_tflint
run_test test_AC4_terraform_adopt_cloudbuild_idempotency
run_test test_AC5_cr025_go_dedup_parallel_infra_and_flutter_concurrency
run_test test_AC6_cr027_cloudbuild_active_lane_cap_and_cpu_ram_partitioning

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
