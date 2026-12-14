#!/usr/bin/env bash
# Acceptance tests for INF-TF-FOUNDATION:
#   - AC1: Idempotent second apply shows no changes; make tf-init/tf-plan/tf-apply impersonate hugo-installer without polluting global Make variables.
#   - AC2: Required API enablement failure names the API and blocks every downstream network/registry/KMS resource (no partial unmanaged network).
#   - AC3: Clean checkout passes terraform fmt, init -backend=false, validate, terraform test, and tflint --recursive.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${ROOT}/deploy/terraform"
FOUNDATION_DIR="${TF_DIR}/modules/foundation"
DEV_DIR="${TF_DIR}/envs/dev"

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

assert_eq() {
  local got="$1" want="$2" label="${3:-value}"
  if [ "$got" != "$want" ]; then
    fail "expected ${label}='${want}', got '${got}'"
  fi
}

tf_init_with_retry() {
  local dir="$1"
  local attempt rc=0
  for attempt in 1 2 3; do
    if terraform -chdir="$dir" init -input=false -backend=false >/dev/null; then
      return 0
    else
      rc=$?
    fi
    if [ "$attempt" -lt 3 ]; then
      rm -rf "${dir}/.terraform"
      sleep $((attempt * 2))
    fi
  done
  return "$rc"
}

# Build a stateful fake terraform binary in $1 backed by state dir $2 and log $3.
make_fake_terraform() {
  local bin_dir="$1" state_dir="$2" log_file="$3"
  mkdir -p "$bin_dir" "$state_dir"
  touch "$log_file"

  cat > "${bin_dir}/terraform" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE="${FAKE_TF_STATE:?}"
LOG="${FAKE_TF_LOG:?}"

printf 'IMPERSONATE=%s TF_VAR_project_id=%s TF_VAR_region=%s ARGS=%s\n' \
  "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "${TF_VAR_project_id:-}" \
  "${TF_VAR_region:-}" \
  "$*" >> "$LOG"

chdir="."
args=()
for arg in "$@"; do
  case "$arg" in
    -chdir=*) chdir="${arg#-chdir=}" ;;
    *) args+=("$arg") ;;
  esac
done

sub="${args[0]:-}"
case "$sub" in
  init)
    mkdir -p "${chdir}/.terraform"
    backend_disabled=0
    bucket=""
    prefix=""
    sa=""
    for a in "${args[@]}"; do
      case "$a" in
        -backend=false)
          backend_disabled=1
          ;;
        -backend-config=backend.hcl)
          if [ -r "${chdir}/backend.hcl" ]; then
            while IFS= read -r line || [ -n "$line" ]; do
              line="${line%$'\r'}"
              if [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
                bucket="${BASH_REMATCH[1]}"
              elif [[ "$line" =~ ^[[:space:]]*prefix[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
                prefix="${BASH_REMATCH[1]}"
              elif [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
                sa="${BASH_REMATCH[1]}"
              fi
            done < "${chdir}/backend.hcl"
          fi
          ;;
        -backend-config=bucket=*)
          bucket="${a#-backend-config=bucket=}"
          ;;
        -backend-config=prefix=*)
          prefix="${a#-backend-config=prefix=}"
          ;;
        -backend-config=impersonate_service_account=*)
          sa="${a#-backend-config=impersonate_service_account=}"
          ;;
      esac
    done
    if [ "$backend_disabled" = "1" ]; then
      rm -f "${chdir}/.terraform/terraform.tfstate"
    else
      printf '{"version":3,"backend":{"type":"gcs","config":{"bucket":"%s","prefix":"%s","impersonate_service_account":"%s"}}}\n' \
        "$bucket" "$prefix" "$sa" > "${chdir}/.terraform/terraform.tfstate"
    fi
    printf 'initialized\n' > "${STATE}/init_done"
    echo "Terraform has been successfully initialized!"
    exit 0
    ;;
  plan)
    detailed=0
    for a in "${args[@]}"; do
      if [ "$a" = "-detailed-exitcode" ]; then
        detailed=1
      fi
    done
    if [ -f "${STATE}/applied" ]; then
      echo "No changes. Your infrastructure matches the configuration."
      exit 0
    fi
    echo "Plan: 27 to add, 0 to change, 0 to destroy."
    if [ "$detailed" = "1" ]; then
      exit 2
    fi
    exit 0
    ;;
  apply)
    if [ -n "${FAKE_TF_FAIL_API:-}" ]; then
      printf 'Error: Error enabling service %s: googleapi: Error 403: Permission denied enabling %s\n' \
        "$FAKE_TF_FAIL_API" "$FAKE_TF_FAIL_API" >&2
      printf '  with module.foundation.google_project_service.required["%s"]\n' "$FAKE_TF_FAIL_API" >&2
      exit 1
    fi
    if [ -f "${STATE}/applied" ]; then
      echo "Apply complete! Resources: 0 added, 0 changed, 0 destroyed."
      exit 0
    fi
    touch "${STATE}/applied"
    echo "Apply complete! Resources: 27 added, 0 changed, 0 destroyed."
    exit 0
    ;;
esac

echo "ERROR: unhandled fake terraform invocation: $*" >&2
exit 98
EOF
  chmod +x "${bin_dir}/terraform"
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

# AC-1: Given the bootstrap ran, when `make tf-apply ENV=dev` runs twice,
# then the second plan shows no changes; make/cloud/tf.mk impersonates hugo-installer
# and keeps Make variables strictly recipe-scoped.
test_AC1_idempotent_second_apply_and_make_tf_targets() {
  local work="${TMPDIR_BASE}/ac1"
  local fake_bin="${work}/bin" state="${work}/state" log="${work}/tf.log"
  local envs_dir="${work}/envs"
  mkdir -p "${envs_dir}/dev"
  make_fake_terraform "$fake_bin" "$state" "$log"

  # 1. Verify make/cloud/tf.mk does not pollute global Make variables.
  local probe_mk="${work}/probe.mk"
  cat > "$probe_mk" <<'EOF'
.PHONY: probe-tf-origins
probe-tf-origins:
	@echo "ENV=$(origin ENV) PROJECT=$(origin PROJECT) REGION=$(origin REGION) TF_BIN=$(origin TF_BIN) TF_ENVS_DIR=$(origin TF_ENVS_DIR) TF_BACKEND=$(origin TF_BACKEND) TF_SKIP_INIT=$(origin TF_SKIP_INIT) TF_AUTO_APPROVE=$(origin TF_AUTO_APPROVE) TF_DETAILED_EXITCODE=$(origin TF_DETAILED_EXITCODE)"
EOF
  local origins
  origins="$(env -u ENV -u PROJECT -u REGION -u TF_BIN -u TF_ENVS_DIR -u TF_BACKEND -u TF_SKIP_INIT -u TF_AUTO_APPROVE -u TF_DETAILED_EXITCODE -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    make -C "$ROOT" --no-print-directory -f Makefile -f "$probe_mk" probe-tf-origins)"
  assert_eq "$origins" \
    "ENV=undefined PROJECT=undefined REGION=undefined TF_BIN=undefined TF_ENVS_DIR=undefined TF_BACKEND=undefined TF_SKIP_INIT=undefined TF_AUTO_APPROVE=undefined TF_DETAILED_EXITCODE=undefined" \
    "global Make variable origins"

  # 2. Verify make help lists tf-init, tf-plan, tf-apply.
  local help_out
  help_out="$(env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES make -C "$ROOT" --no-print-directory help)"
  assert_contains "$help_out" "tf-init" "make help output"
  assert_contains "$help_out" "tf-plan" "make help output"
  assert_contains "$help_out" "tf-apply" "make help output"

  # 3. Write backend.hcl matching make cloud-init output and verify tf-init + two tf-apply runs + zero-drift tf-plan.
  cat > "${envs_dir}/dev/backend.hcl" <<'EOF'
# Generated by make cloud-init.
bucket                      = "demo-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@demo-proj.iam.gserviceaccount.com"
EOF

  local init_out
  init_out="$(env -u ENV -u PROJECT -u REGION -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    TF_VAR_project_id=stale-wrong-proj \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-init ENV=dev TF_ENVS_DIR="$envs_dir" 2>&1)"
  assert_contains "$init_out" "successfully initialized" "tf-init output"
  assert_contains "$(cat "$log")" "IMPERSONATE=hugo-installer@demo-proj.iam.gserviceaccount.com TF_VAR_project_id=demo-proj" "tf-init impersonation and unconditional TF_VAR_project_id"
  assert_contains "$(cat "$log")" "init -input=false -reconfigure -backend-config=backend.hcl" "tf-init reconfigure backend-config"

  # First tf-apply adds resources (already initialized against matching backend -> skips redundant init, overrides stale TF_VAR_project_id).
  : > "$log"
  local apply1
  apply1="$(env -u ENV -u PROJECT -u REGION -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    TF_VAR_project_id=stale-wrong-proj \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-apply ENV=dev TF_ENVS_DIR="$envs_dir" 2>&1)"
  assert_contains "$apply1" "27 added, 0 changed, 0 destroyed" "first tf-apply output"
  assert_contains "$(cat "$log")" "TF_VAR_project_id=demo-proj" "tf-apply overrides stale TF_VAR_project_id"
  assert_not_contains "$(cat "$log")" " init " "matching initialized backend skips redundant init"

  # Second tf-plan with -detailed-exitcode exits 0 (no changes) and resolves relative/absolute TF_PLAN_OUT against caller PWD.
  : > "$log"
  local plan2
  plan2="$(env -u ENV -u PROJECT -u REGION -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    TF_VAR_project_id=stale-wrong-proj \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-plan ENV=dev TF_ENVS_DIR="$envs_dir" TF_DETAILED_EXITCODE=1 TF_PLAN_OUT=tmp/dev.tfplan 2>&1)"
  assert_contains "$plan2" "No changes." "second tf-plan output"
  assert_contains "$(cat "$log")" "TF_VAR_project_id=demo-proj" "tf-plan overrides stale TF_VAR_project_id"
  assert_contains "$(cat "$log")" "-out=${ROOT}/tmp/dev.tfplan" "relative TF_PLAN_OUT resolved against PWD"

  : > "$log"
  env -u ENV -u PROJECT -u REGION -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-plan ENV=dev TF_ENVS_DIR="$envs_dir" TF_PLAN_OUT=/tmp/abs-dev.tfplan >/dev/null
  assert_contains "$(cat "$log")" "-out=/tmp/abs-dev.tfplan" "absolute TF_PLAN_OUT preserved"

  # Second tf-apply makes 0 changes; relative and absolute TF_PLAN_FILE paths resolve cleanly.
  : > "$log"
  local apply2
  apply2="$(env -u ENV -u PROJECT -u REGION -u TF_VAR_project_id -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-apply ENV=dev TF_ENVS_DIR="$envs_dir" TF_PLAN_FILE=tmp/dev.tfplan 2>&1)"
  assert_contains "$apply2" "0 added, 0 changed, 0 destroyed" "second tf-apply output"
  assert_contains "$(cat "$log")" "apply -input=false ${ROOT}/tmp/dev.tfplan" "relative TF_PLAN_FILE resolved against PWD"

  : > "$log"
  env -u ENV -u PROJECT -u REGION -u TF_VAR_project_id -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-apply ENV=dev TF_ENVS_DIR="$envs_dir" TF_PLAN_FILE=/tmp/abs-dev.tfplan >/dev/null
  assert_contains "$(cat "$log")" "apply -input=false /tmp/abs-dev.tfplan" "absolute TF_PLAN_FILE preserved"

  # 3b. After `terraform init -backend=false` (creating .terraform/ without terraform.tfstate),
  # `make tf-plan ENV=dev PROJECT=...` MUST run `terraform init -input=false -reconfigure` instead of skipping it.
  env -u ENV -u PROJECT -u REGION -u TF_VAR_project_id -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-init ENV=dev TF_BACKEND=false TF_ENVS_DIR="$envs_dir" >/dev/null
  [ -d "${envs_dir}/dev/.terraform" ] || fail "expected .terraform directory to exist after -backend=false"
  [ ! -e "${envs_dir}/dev/.terraform/terraform.tfstate" ] || fail "expected no terraform.tfstate after -backend=false"

  : > "$log"
  env -u ENV -u PROJECT -u REGION -u TF_VAR_project_id -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-plan ENV=dev PROJECT=demo-proj TF_ENVS_DIR="$envs_dir" >/dev/null
  local log_after_nobackend
  log_after_nobackend="$(cat "$log")"
  assert_contains "$log_after_nobackend" "init -input=false -reconfigure -backend-config=bucket=demo-proj-hugo-tfstate -backend-config=prefix=hugo/dev -backend-config=impersonate_service_account=hugo-installer@demo-proj.iam.gserviceaccount.com" "re-init after -backend=false"

  # 3c. Switching PROJECT when .terraform/terraform.tfstate points to an older bucket MUST trigger init -reconfigure.
  : > "$log"
  env -u ENV -u PROJECT -u REGION -u TF_VAR_project_id -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-apply ENV=dev PROJECT=switched-proj TF_ENVS_DIR="$envs_dir" >/dev/null
  local log_switched
  log_switched="$(cat "$log")"
  assert_contains "$log_switched" "init -input=false -reconfigure -backend-config=bucket=switched-proj-hugo-tfstate -backend-config=prefix=hugo/dev -backend-config=impersonate_service_account=hugo-installer@switched-proj.iam.gserviceaccount.com" "re-init on stale backend bucket"
  assert_contains "$log_switched" "IMPERSONATE=hugo-installer@switched-proj.iam.gserviceaccount.com TF_VAR_project_id=switched-proj" "switched project impersonation"

  # 3d. Verify google_service_networking_connection does NOT use deletion_policy = ABANDON (allows clean VPC teardown)
  # and Artifact Registry uses dynamic docker_config with immutable_tags defaulting to false (Cosign compatibility + zero drift).
  assert_not_contains "$(cat "${FOUNDATION_DIR}/main.tf")" 'deletion_policy         = "ABANDON"' "foundation main.tf PSA deletion_policy"
  assert_not_contains "$(cat "${FOUNDATION_DIR}/main.tf")" 'deletion_policy = "ABANDON"' "foundation main.tf PSA deletion_policy"
  assert_contains "$(cat "${FOUNDATION_DIR}/main.tf")" 'dynamic "docker_config"' "foundation main.tf dynamic docker_config"
  assert_contains "$(cat "${FOUNDATION_DIR}/variables.tf")" 'default     = false' "foundation artifact_registry_immutable_tags default"

  # 4. Explicit PROJECT + REGION without backend.hcl auto-inits with derived bucket and impersonation.
  mkdir -p "${envs_dir}/ci"
  : > "$log"
  local state_ci="${work}/state-ci"
  mkdir -p "$state_ci"
  env -u ENV -u PROJECT -u REGION -u TF_VAR_project_id -u TF_VAR_region -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state_ci" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-plan ENV=ci PROJECT=other-proj REGION=us-east1 TF_ENVS_DIR="$envs_dir" >/dev/null
  local log_ci
  log_ci="$(cat "$log")"
  assert_contains "$log_ci" "IMPERSONATE=hugo-installer@other-proj.iam.gserviceaccount.com TF_VAR_project_id=other-proj TF_VAR_region=us-east1" "explicit PROJECT/REGION env"
  assert_contains "$log_ci" "-backend-config=bucket=other-proj-hugo-tfstate" "derived state bucket"
  assert_contains "$log_ci" "-backend-config=prefix=hugo/ci" "derived state prefix"
  assert_contains "$log_ci" "-backend-config=impersonate_service_account=hugo-installer@other-proj.iam.gserviceaccount.com" "derived backend impersonation"

  # 5. Validation rejects missing ENV, missing project/backend.hcl, and unsafe injection before invoking terraform.
  : > "$log"
  local rc=0
  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-plan TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected missing ENV to fail"
  fi

  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-apply ENV=dev PROJECT='bad$(touch /tmp/pwn)' TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected unsafe PROJECT value to fail"
  fi

  # Mismatched backend.hcl bucket vs impersonate_service_account must fail fast before calling terraform.
  mkdir -p "${envs_dir}/bad"
  cat > "${envs_dir}/bad/backend.hcl" <<'EOF'
bucket                      = "proj-alpha-hugo-tfstate"
prefix                      = "hugo/bad"
impersonate_service_account = "hugo-installer@proj-beta.iam.gserviceaccount.com"
EOF
  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    make -C "$ROOT" --no-print-directory tf-plan ENV=bad TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected mismatched backend.hcl bucket/SA to fail"
  fi
  assert_eq "$(wc -l < "$log" | tr -d '[:space:]')" "0" "terraform must not be called on invalid inputs"
}

# AC-2: Given a required API cannot be enabled, when apply runs, then it fails naming
# the API and no partial network is left unmanaged.
test_AC2_api_enable_failure_names_api_and_blocks_partial_network() {
  local work="${TMPDIR_BASE}/ac2"
  mkdir -p "$work"

  # 1. Verify all 18 GCP services from docs/spec/INFRA.md are enabled in foundation with disable_on_destroy = false.
  local expected_apis=(
    aiplatform.googleapis.com
    artifactregistry.googleapis.com
    certificatemanager.googleapis.com
    cloudkms.googleapis.com
    cloudtrace.googleapis.com
    compute.googleapis.com
    container.googleapis.com
    dns.googleapis.com
    iam.googleapis.com
    iamcredentials.googleapis.com
    logging.googleapis.com
    monitoring.googleapis.com
    redis.googleapis.com
    secretmanager.googleapis.com
    servicenetworking.googleapis.com
    sqladmin.googleapis.com
    storage.googleapis.com
    sts.googleapis.com
  )
  local main_tf
  main_tf="$(cat "${FOUNDATION_DIR}/main.tf")"
  for api in "${expected_apis[@]}"; do
    assert_contains "$main_tf" "\"${api}\"" "foundation main.tf required APIs"
  done
  assert_contains "$main_tf" "disable_on_destroy         = false" "foundation main.tf disable_on_destroy"

  # 2. Prove on the real Terraform plan graph that EVERY network, peering, NAT, registry, and KMS resource
  # depends (directly or transitively) on google_project_service.required (the complete API set).
  local mod_copy="${work}/foundation"
  cp -R "$FOUNDATION_DIR" "$mod_copy"
  rm -rf "${mod_copy}/.terraform" "${mod_copy}/.terraform.lock.hcl"
  tf_init_with_retry "$mod_copy"
  local dot_graph
  dot_graph="$(terraform -chdir="$mod_copy" graph -type=plan)"

  python3 - "$dot_graph" <<'PY'
import re, sys
from collections import defaultdict, deque

dot = sys.argv[1]
edges = defaultdict(set)
nodes = set()

for m in re.finditer(r'"([^"]+)"\s*->\s*"([^"]+)"', dot):
    src, dst = m.group(1), m.group(2)
    edges[src].add(dst)
    nodes.add(src)
    nodes.add(dst)

target = "[root] google_project_service.required (expand)"
required_dependents = [
    "[root] google_compute_network.main (expand)",
    "[root] google_compute_subnetwork.primary (expand)",
    "[root] google_compute_global_address.private_service_access (expand)",
    "[root] google_service_networking_connection.private_service_access (expand)",
    "[root] google_compute_router.main (expand)",
    "[root] google_compute_router_nat.main (expand)",
    "[root] google_artifact_registry_repository.hugo (expand)",
    "[root] google_kms_key_ring.main (expand)",
    "[root] google_kms_crypto_key.keys (expand)",
]

def reaches(start, goal):
    seen = {start}
    q = deque([start])
    while q:
        cur = q.popleft()
        if cur == goal:
            return True
        for nxt in edges.get(cur, ()):
            if nxt not in seen:
                seen.add(nxt)
                q.append(nxt)
    return False

if target not in nodes:
    sys.exit(f"missing graph node: {target}")

missing = [r for r in required_dependents if r not in nodes]
if missing:
    sys.exit(f"missing expected resources in graph: {missing}")

unprotected = [r for r in required_dependents if not reaches(r, target)]
if unprotected:
    sys.exit(f"resources not gated on all required APIs ({target}): {unprotected}")

# Ensure google_project_service.required does NOT depend on any network resource (no cycle / proper order).
for r in required_dependents:
    if reaches(target, r):
        sys.exit(f"unexpected reverse dependency from {target} to {r}")
PY

  # 3. Failure drill: when aiplatform.googleapis.com cannot be enabled during `make tf-apply ENV=dev`,
  # apply exits non-zero naming the API and leaves zero partial network state.
  local fake_bin="${work}/bin" state="${work}/state" log="${work}/tf.log" envs_dir="${work}/envs"
  mkdir -p "${envs_dir}/dev"
  make_fake_terraform "$fake_bin" "$state" "$log"
  cat > "${envs_dir}/dev/backend.hcl" <<'EOF'
bucket                      = "demo-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@demo-proj.iam.gserviceaccount.com"
EOF

  local out="" rc=0
  set +e
  out="$(env -u ENV -u PROJECT -u REGION -u TF_VAR_project_id -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_TF_STATE="$state" FAKE_TF_LOG="$log" \
    FAKE_TF_FAIL_API="aiplatform.googleapis.com" \
    make -C "$ROOT" --no-print-directory tf-apply ENV=dev TF_ENVS_DIR="$envs_dir" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected tf-apply to fail when aiplatform.googleapis.com cannot be enabled"
  fi
  assert_contains "$out" "aiplatform.googleapis.com" "AC2 failure output"
  if [ -e "${state}/applied" ]; then
    fail "partial network/apply state must not exist after API enablement failure"
  fi
}

# AC-3: From a clean checkout, `terraform fmt -check`, `init -backend=false`, `validate`,
# `terraform test` (foundation + dev), and `tflint --recursive` all exit 0.
test_AC3_clean_checkout_validate_fmt_tflint_and_native_tests() {
  local work="${TMPDIR_BASE}/ac3"
  mkdir -p "${work}/deploy" "${work}/scripts/secrets"
  cp -R "$TF_DIR" "${work}/deploy/terraform"
  cp "${ROOT}/scripts/secrets/manifest.yaml" "${work}/scripts/secrets/manifest.yaml"
  cp "${ROOT}/.tflint.hcl" "${work}/.tflint.hcl"

  # Strip any local .terraform directories to prove a clean checkout succeeds.
  find "${work}/deploy/terraform" -type d -name '.terraform' -prune -exec rm -rf {} +
  rm -f "${work}/deploy/terraform/modules/foundation/.terraform.lock.hcl"

  terraform fmt -check -recursive "${work}/deploy/terraform"
  tf_init_with_retry "${work}/deploy/terraform/envs/dev"
  terraform -chdir="${work}/deploy/terraform/envs/dev" validate >/dev/null
  tf_init_with_retry "${work}/deploy/terraform/modules/foundation"
  terraform -chdir="${work}/deploy/terraform/modules/foundation" test >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" test >/dev/null

  (cd "$work" && tflint --recursive)
}

run_test test_AC1_idempotent_second_apply_and_make_tf_targets
run_test test_AC2_api_enable_failure_names_api_and_blocks_partial_network
run_test test_AC3_clean_checkout_validate_fmt_tflint_and_native_tests

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
