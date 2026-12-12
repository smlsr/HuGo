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

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
RUN_SH="${ROOT}/scripts/ci/cloudbuild-run.sh"
WORKER_SH="${ROOT}/scripts/ci/cloudbuild-worker.sh"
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
  storage:cp)
    shift 2
    args=()
    for a in "$@"; do
      case "$a" in
        --quiet|-q) ;;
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
          cp "$src" "$dp/"
        done
      else
        dp="$(uri_to_path "$dst")"
        mkdir -p "$(dirname "$dp")"
        cp "${srcs[0]}" "$dp"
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
  assert_contains "$val_out" "timeout=2700s" "validate-config output"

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

  # 2. First run on fresh project hugo-517401 (no APIs, no bucket, no dedicated SA yet).
  local state_file="${work}/cb-state.env"
  local art_dir="${work}/artifacts1"
  local summary_file="${work}/gh-summary.md"
  local matrix_json='[{"lane":"infra","lane_slug":"infra","segments_json":"[{\"segment\":\"infra\",\"kind\":\"infra\",\"shard\":1,\"total_shards\":1}]","segments_csv":",infra,","kinds_csv":",infra,","timeout_minutes":25}]'

  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_BUILD_ID="cb-fresh-001" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  GITHUB_STEP_SUMMARY="$summary_file" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  HUGO_CLOUDBUILD_REGION="us-central1" \
  SEGMENTS_JSON='["infra","spec"]' \
  MATRIX_JSON="$matrix_json" \
  CHANGED_GO_DIRS='[]' \
  BASE_REF="origin/main" \
  CALLER_EVENT_NAME="pull_request" \
  VERSION="0.1.0.99.abcdef123" \
  BASE_VERSION="0.1.0" \
  BUILD_NUMBER="99" \
  COMMIT_HASH="abcdef1234567890" \
  BUILD_DATE="2026-12-12T20:00:00Z" \
    bash "$RUN_SH" --state-file "$state_file" --artifacts-dir "$art_dir" --run-key "ac1-fresh" >/dev/null

  local calls
  calls="$(cat "${state}/calls.log")"
  assert_contains "$calls" "services enable cloudbuild.googleapis.com storage.googleapis.com --project=hugo-517401" "bootstrap API enable"
  assert_contains "$calls" "storage buckets create gs://hugo-517401-hugo-ci-cache --project=hugo-517401 --location=us-central1 --uniform-bucket-level-access --public-access-prevention" "bootstrap bucket create"
  assert_contains "$calls" "storage buckets update gs://hugo-517401-hugo-ci-cache --lifecycle-file=" "bootstrap bucket lifecycle"
  assert_contains "$calls" "--service-account=projects/hugo-517401/serviceAccounts/deployer@hugo-517401.iam.gserviceaccount.com" "fallback active SA"
  assert_contains "$calls" "--gcs-log-dir=gs://hugo-517401-hugo-ci-cache/logs/ac1-fresh" "regional GCS log dir"
  assert_contains "$calls" "--async" "async submit"

  # Inspect staged source tarball: includes .git/ and HUGO/, excludes node_modules/dist/.local/test-results.
  local staged_tar="${state}/gcs/hugo-517401-hugo-ci-cache/staging/ac1-fresh-source.tar.gz"
  [ -f "$staged_tar" ] || fail "missing staged source tarball at ${staged_tar}"
  local tar_listing
  tar_listing="$(tar -tzf "$staged_tar")"
  assert_contains "$tar_listing" "./.git/HEAD" "tarball includes .git"
  assert_contains "$tar_listing" "./scripts/ci/cloudbuild-worker.sh" "tarball includes cloudbuild-worker.sh"
  assert_contains "$tar_listing" "./HUGO/" "tarball includes HUGO/"
  assert_not_contains "$tar_listing" "./node_modules/" "tarball excludes node_modules"
  assert_not_contains "$tar_listing" "./.local/" "tarball excludes .local"
  assert_not_contains "$tar_listing" "./dist/" "tarball excludes dist"

  # Inspect staged plan.json.
  local staged_plan="${state}/gcs/hugo-517401-hugo-ci-cache/staging/ac1-fresh-plan.json"
  python3 - "$staged_plan" <<'PYEOF'
import json, sys
plan = json.load(open(sys.argv[1], encoding="utf-8"))
assert plan["project_id"] == "hugo-517401"
assert plan["region"] == "us-central1"
assert plan["ci_bucket"] == "hugo-517401-hugo-ci-cache"
assert plan["version"] == "0.1.0.99.abcdef123"
assert plan["run_key"] == "ac1-fresh"
assert len(plan["matrix"]) == 1 and plan["matrix"][0]["lane"] == "infra"
PYEOF

  # Verify state file + downloaded artifacts + GitHub step summary.
  assert_contains "$(cat "$state_file")" "BUILD_ID=cb-fresh-001" "state file BUILD_ID"
  assert_eq "$(stat -c '%a' "$state_file")" "600" "state file permissions"
  [ -f "${art_dir}/infra-shard-1.xml" ] || fail "expected downloaded JUnit XML"
  [ -f "${art_dir}/cloudbuild-summary.md" ] || fail "expected downloaded summary.md"
  assert_contains "$(cat "$summary_file")" "cb-fresh-001" "GITHUB_STEP_SUMMARY"

  # 3. Repeat run after Terraform provisions dedicated hugo-ci-cloudbuild@ SA: zero redundant
  #    API enables or bucket creations, and dedicated worker SA is selected automatically.
  printf 'hugo-ci-cloudbuild@hugo-517401.iam.gserviceaccount.com\n' > "${state}/dedicated_sa_exists"
  : > "${state}/calls.log"
  GCLOUD_BIN="${fake_bin}/gcloud" \
  FAKE_GCLOUD_STATE="$state" \
  FAKE_GCLOUD_BUILD_ID="cb-warm-002" \
  FAKE_GCLOUD_BUILD_STATUS="SUCCESS" \
  CLOUDBUILD_POLL_INTERVAL="0.05" \
  HUGO_CLOUDBUILD_PROJECT="hugo-517401" \
  SEGMENTS_JSON='["infra"]' \
  MATRIX_JSON="$matrix_json" \
  VERSION="0.1.0.100.123456789" \
    bash "$RUN_SH" --state-file "$state_file" --artifacts-dir "${work}/artifacts2" --run-key "ac1-warm" >/dev/null

  local warm_calls
  warm_calls="$(cat "${state}/calls.log")"
  assert_not_contains "$warm_calls" "services enable" "idempotent repeat skips services enable"
  assert_not_contains "$warm_calls" "storage buckets create" "idempotent repeat skips bucket create"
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
  local fake_bin="${work}/bin" state="${work}/state"
  mkdir -p "$work"
  make_fake_gcloud "$fake_bin" "$state"

  # 1. --cancel-from-state cancels WORKING build and no-ops on terminal SUCCESS build.
  local st_active="${work}/active.env"
  cat > "$st_active" <<'EOF'
BUILD_ID=cb-working-123
PROJECT_ID=hugo-517401
REGION=us-central1
EOF
  printf 'WORKING\n' > "${state}/builds/cb-working-123.status"
  GCLOUD_BIN="${fake_bin}/gcloud" FAKE_GCLOUD_STATE="$state" \
    bash "$RUN_SH" --cancel-from-state "$st_active" >/dev/null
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
    bash "$RUN_SH" --cancel-from-state "$st_done" >/dev/null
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
    bash "$RUN_SH" --state-file "$sig_state" --artifacts-dir "${work}/sig-art" --run-key "ac2-sig" >/dev/null 2>&1 &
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
      bash "$RUN_SH" --state-file "${work}/leak.env" --artifacts-dir "${work}/leak-art" --run-key "ac2-leak" 2>&1 >/dev/null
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

# Check cloud-build job wiring.
cb_job = wf["jobs"]["cloud-build"]
assert cb_job["runs-on"] == "ubuntu-slim"
uses_list = [str(s.get("uses", "")) for s in cb_job["steps"]]
assert any(u.startswith("google-github-actions/auth@") for u in uses_list), f"missing GCP auth action: {uses_list}"
assert any(u.startswith("google-github-actions/setup-gcloud@") for u in uses_list), f"missing setup-gcloud action: {uses_list}"
auth_step = next(s for s in cb_job["steps"] if str(s.get("uses", "")).startswith("google-github-actions/auth@"))
assert "secrets.GCP_SA" in str((auth_step.get("with") or {}).get("credentials_json", "")), "auth step must use secrets.GCP_SA"
cancel_steps = [s for s in cb_job["steps"] if str(s.get("if", "")).strip() == "cancelled()"]
assert cancel_steps and "--cancel-from-state" in str(cancel_steps[0].get("run", "")), "missing if: cancelled() cancel step"

# Extract plan step python script and verify ci_backend resolution across all 4 matrix cases.
plan_steps = wf["jobs"]["plan"]["steps"]
plan_step = next(s for s in plan_steps if s.get("name") == "Resolve base ref, affected segments, shard matrix, and HUGO_SKIP_CI")
m = re.search(r"<<'PYEOF'\n(.*?)\n\s*PYEOF", plan_step["run"], re.DOTALL)
assert m, "could not extract python block from fast.yml plan step"
py_path = os.path.join(work_dir, "plan_routing.py")
open(py_path, "w", encoding="utf-8").write(textwrap.dedent(m.group(1)))

cases = [
    ("nonfork-gcp-sa-default", {"HAS_GCP_SA": "true", "IS_FORK": "false", "VAR_CI_BACKEND": "", "INPUT_CI_BACKEND": "auto"}, "cloudbuild"),
    ("nonfork-var-github-optout", {"HAS_GCP_SA": "true", "IS_FORK": "false", "VAR_CI_BACKEND": "github", "INPUT_CI_BACKEND": "auto"}, "github"),
    ("nonfork-dispatch-github", {"HAS_GCP_SA": "true", "IS_FORK": "false", "VAR_CI_BACKEND": "", "INPUT_CI_BACKEND": "github"}, "github"),
    ("fork-pr-no-secret-fallback", {"HAS_GCP_SA": "false", "IS_FORK": "true", "VAR_CI_BACKEND": "", "INPUT_CI_BACKEND": "auto"}, "github"),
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
  # Record overlap timestamps so we verify parallel execution.
  printf 'start %s %s\n' "$seg" "$(date +%s)" >> "${FAKE_PARALLEL_LOG:?}"
  sleep 1
  printf 'end %s %s\n' "$seg" "$(date +%s)" >> "${FAKE_PARALLEL_LOG:?}"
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
  : > "$plog"
  (
    cd "$repo"
    GCLOUD_BIN="${fake_bin}/gcloud" \
    FAKE_GCLOUD_STATE="$state" \
    FAKE_PARALLEL_LOG="$plog" \
    CLOUDBUILD_SKIP_TOOL_SETUP=1 \
      bash scripts/ci/cloudbuild-worker.sh --plan-file "$plan_pass" --out-dir "$out_pass" >/dev/null
  )

  # Repo working tree stays 100% clean (all outputs written outside /workspace).
  assert_eq "$(git -C "$repo" status --porcelain)" "" "repo working tree clean after worker"

  # Verify parallel execution: both segments started before the second ended.
  python3 - "$plog" "$state/gcs/hugo-517401-hugo-ci-cache/artifacts/ac3-pass" <<'PYEOF'
import json, os, sys, xml.etree.ElementTree as ET

plog, art_dir = sys.argv[1], sys.argv[2]
lines = [l.strip().split() for l in open(plog, encoding="utf-8") if l.strip()]
starts = {seg: int(ts) for act, seg, ts in lines if act == "start"}
ends = {seg: int(ts) for act, seg, ts in lines if act == "end"}
assert set(starts) == {"infra", "openapi"}, f"expected both lanes to run: {starts}"
assert max(starts.values()) <= min(ends.values()), f"expected parallel overlap, got starts={starts} ends={ends}"

# Verify uploaded summary.json, summary.md, and valid JUnit XMLs.
summary = json.load(open(os.path.join(art_dir, "summary.json"), encoding="utf-8"))
assert summary["status"] == "PASS" and summary["overall_rc"] == 0
assert sorted(s["segment"] for s in summary["segments"]) == ["infra", "openapi"]
assert os.path.isfile(os.path.join(art_dir, "summary.md"))
for xml_name in ("infra-shard-1.xml", "openapi-shard-1.xml"):
    root = ET.parse(os.path.join(art_dir, "junit", xml_name)).getroot()
    assert int(root.get("failures", "1")) == 0, f"expected 0 failures in {xml_name}"
PYEOF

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

run_test test_AC1_cloudbuild_config_bootstrap_submit_artifacts_and_fail_closed
run_test test_AC2_cancellation_workflow_routing_and_secret_redaction
run_test test_AC3_cloudbuild_worker_parallel_lanes_junit_and_fail_closed
run_test test_AC4_terraform_cloudbuild_module_fmt_validate_test_and_tflint

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
