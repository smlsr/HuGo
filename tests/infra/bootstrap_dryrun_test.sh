#!/usr/bin/env bash
# Acceptance tests for INF-GCP-BOOTSTRAP:
#   - AC1: Idempotent re-run reports every resource as existing and exits 0.
#   - AC2: Missing resourcemanager.projects.setIamPolicy stops at first grant with permission named.
#   - AC3: --dry-run prints gcloud commands without calling gcloud; make cloud-init writes backend.hcl.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BOOTSTRAP="${ROOT}/install/gcp/bootstrap.sh"
ROLES_FILE="${ROOT}/install/gcp/roles.txt"

TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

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

# Build a stateful fake gcloud binary in $1 backed by state directory $2 and call log $3.
make_fake_gcloud() {
  local bin_dir="$1" state_dir="$2" log_file="$3"
  mkdir -p "$bin_dir" "$state_dir/apis" "$state_dir/sas" "$state_dir/buckets" \
           "$state_dir/wip" "$state_dir/providers"
  touch "$state_dir/project_iam" "$state_dir/sa_iam" "$log_file"

  cat > "${bin_dir}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE="${FAKE_GCLOUD_STATE:?}"
LOG="${FAKE_GCLOUD_LOG:?}"
CALLER="${FAKE_GCLOUD_ACCOUNT:-owner@acme.test}"
PROJ_NUM="${FAKE_GCLOUD_PROJECT_NUMBER:-123456789012}"

printf '%s\n' "$*" >> "$LOG"

case "${1:-}" in
  config)
    if [ "${2:-}" = "get-value" ] && [ "${3:-}" = "account" ]; then
      printf '%s\n' "$CALLER"
      exit 0
    fi
    ;;

  services)
    sub="${2:-}"; shift 2
    case "$sub" in
      list)
        for f in "$STATE/apis/"*; do
          [ -e "$f" ] || continue
          basename "$f"
        done
        exit 0
        ;;
      enable)
        for arg in "$@"; do
          case "$arg" in
            --project) shift ;;
            --*) ;;
            *.googleapis.com) touch "$STATE/apis/$arg" ;;
          esac
        done
        exit 0
        ;;
    esac
    ;;

  projects)
    sub="${2:-}"; shift 2
    case "$sub" in
      describe)
        printf '%s\n' "$PROJ_NUM"
        exit 0
        ;;
      get-iam-policy)
        cat "$STATE/project_iam"
        exit 0
        ;;
      add-iam-policy-binding)
        if [ "${FAKE_DENY_SET_IAM_POLICY:-0}" = "1" ]; then
          printf 'ERROR: (gcloud.projects.add-iam-policy-binding) User [%s] does not have permission to access projects instance [%s:setIamPolicy] (or it may not exist): Policy update access denied.\n' \
            "$CALLER" "${1:-unknown}" >&2
          exit 1
        fi
        member="" role=""
        shift # project
        while [ $# -gt 0 ]; do
          case "$1" in
            --member) member="$2"; shift 2 ;;
            --member=*) member="${1#--member=}"; shift ;;
            --role) role="$2"; shift 2 ;;
            --role=*) role="${1#--role=}"; shift ;;
            --condition=*) shift ;;
            --condition) shift 2 ;;
            --quiet) shift ;;
            *) shift ;;
          esac
        done
        line="${role},${member}"
        grep -Fxq "$line" "$STATE/project_iam" || printf '%s\n' "$line" >> "$STATE/project_iam"
        exit 0
        ;;
    esac
    ;;

  storage)
    if [ "${2:-}" = "buckets" ]; then
      sub="${3:-}"; shift 3
      case "$sub" in
        describe)
          url="${1:-}"; shift || true
          name="${url#gs://}"
          if [ ! -f "$STATE/buckets/$name" ]; then
            echo "ERROR: bucket not found: $url" >&2
            exit 1
          fi
          for arg in "$@"; do
            if [[ "$arg" == --format*versioning_enabled* ]]; then
              cat "$STATE/buckets/${name}.versioning" 2>/dev/null || echo "False"
              exit 0
            fi
          done
          echo "name: $name"
          exit 0
          ;;
        create)
          url="${1:-}"
          name="${url#gs://}"
          touch "$STATE/buckets/$name"
          echo "False" > "$STATE/buckets/${name}.versioning"
          exit 0
          ;;
        update)
          url="${1:-}"; shift || true
          name="${url#gs://}"
          for arg in "$@"; do
            if [ "$arg" = "--versioning" ]; then
              echo "True" > "$STATE/buckets/${name}.versioning"
            fi
          done
          exit 0
          ;;
      esac
    fi
    ;;

  iam)
    res="${2:-}"; sub="${3:-}"; shift 3
    case "$res" in
      service-accounts)
        case "$sub" in
          describe)
            email="${1:-}"
            [ -f "$STATE/sas/$email" ] || { echo "ERROR: not found" >&2; exit 1; }
            echo "email: $email"
            exit 0
            ;;
          create)
            sa="${1:-}"; shift
            proj=""
            while [ $# -gt 0 ]; do
              case "$1" in
                --project) proj="$2"; shift 2 ;;
                --project=*) proj="${1#--project=}"; shift ;;
                *) shift ;;
              esac
            done
            touch "$STATE/sas/${sa}@${proj}.iam.gserviceaccount.com"
            exit 0
            ;;
          get-iam-policy)
            cat "$STATE/sa_iam"
            exit 0
            ;;
          add-iam-policy-binding)
            shift # sa email
            member="" role=""
            while [ $# -gt 0 ]; do
              case "$1" in
                --member) member="$2"; shift 2 ;;
                --member=*) member="${1#--member=}"; shift ;;
                --role) role="$2"; shift 2 ;;
                --role=*) role="${1#--role=}"; shift ;;
                *) shift ;;
              esac
            done
            line="${role},${member}"
            grep -Fxq "$line" "$STATE/sa_iam" || printf '%s\n' "$line" >> "$STATE/sa_iam"
            exit 0
            ;;
        esac
        ;;

      workload-identity-pools)
        if [ "$sub" = "providers" ]; then
          psub="${1:-}"; shift
          case "$psub" in
            describe)
              prov="${1:-}"
              [ -f "$STATE/providers/$prov" ] || { echo "ERROR: not found" >&2; exit 1; }
              echo "name: $prov"
              exit 0
              ;;
            create-oidc)
              prov="${1:-}"
              touch "$STATE/providers/$prov"
              exit 0
              ;;
          esac
        else
          case "$sub" in
            describe)
              pool="${1:-}"
              [ -f "$STATE/wip/$pool" ] || { echo "ERROR: not found" >&2; exit 1; }
              echo "name: $pool"
              exit 0
              ;;
            create)
              pool="${1:-}"
              touch "$STATE/wip/$pool"
              exit 0
              ;;
          esac
        fi
        ;;
    esac
    ;;
esac

echo "ERROR: unhandled fake gcloud invocation: $*" >&2
exit 98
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

# AC-1: Given a project where the caller is Owner, when `install/gcp/bootstrap.sh --project P --region us-central1`
# runs twice, then the second run reports every resource as existing and exits 0.
test_AC1_idempotent_second_run_reports_all_existing() {
  local work="${TMPDIR_BASE}/ac1"
  local fake_bin="${work}/bin" state="${work}/state" log="${work}/gcloud.log"
  make_fake_gcloud "$fake_bin" "$state" "$log"

  local out1
  out1="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 2>&1)"

  assert_contains "$out1" "enabled: api serviceusage.googleapis.com" "run1 output"
  assert_contains "$out1" "created: service account hugo-installer@demo-proj.iam.gserviceaccount.com" "run1 output"
  assert_contains "$out1" "created: bucket gs://demo-proj-hugo-tfstate" "run1 output"
  assert_contains "$out1" "enabled: bucket versioning on gs://demo-proj-hugo-tfstate" "run1 output"
  assert_contains "$out1" "granted: impersonation binding roles/iam.serviceAccountTokenCreator -> user:owner@acme.test" "run1 output"
  assert_contains "$out1" "make cloud-init PROJECT=demo-proj REGION=us-central1" "run1 output"

  # Second run against the exact same state: every resource reported as existing, zero mutations.
  : > "$log"
  local out2
  out2="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 2>&1)"

  for api in \
    serviceusage.googleapis.com \
    cloudresourcemanager.googleapis.com \
    iam.googleapis.com \
    iamcredentials.googleapis.com \
    sts.googleapis.com \
    storage.googleapis.com; do
    assert_contains "$out2" "exists: api ${api}" "run2 output"
  done

  assert_contains "$out2" "exists: service account hugo-installer@demo-proj.iam.gserviceaccount.com" "run2 output"

  local role_count=0
  while IFS= read -r role; do
    [ -z "$role" ] && continue
    assert_contains "$out2" "exists: role ${role} -> serviceAccount:hugo-installer@demo-proj.iam.gserviceaccount.com" "run2 output"
    role_count=$((role_count + 1))
  done < "$ROLES_FILE"
  if [ "$role_count" -lt 20 ]; then
    fail "expected at least 20 roles in roles.txt, got ${role_count}"
  fi

  assert_contains "$out2" "exists: bucket gs://demo-proj-hugo-tfstate" "run2 output"
  assert_contains "$out2" "exists: bucket versioning on gs://demo-proj-hugo-tfstate" "run2 output"
  assert_contains "$out2" "exists: impersonation binding roles/iam.serviceAccountTokenCreator -> user:owner@acme.test" "run2 output"

  local log2
  log2="$(cat "$log")"
  assert_not_contains "$log2" "services enable" "run2 gcloud log"
  assert_not_contains "$log2" "service-accounts create" "run2 gcloud log"
  assert_not_contains "$log2" "add-iam-policy-binding" "run2 gcloud log"
  assert_not_contains "$log2" "buckets create" "run2 gcloud log"
  assert_not_contains "$log2" "buckets update" "run2 gcloud log"

  # Also verify WIF + serviceAccount caller idempotency across two runs.
  local out_wif1 out_wif2
  out_wif1="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_ACCOUNT="deployer@demo-proj.iam.gserviceaccount.com" \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 --repo smlsr/HuGo 2>&1)"
  assert_contains "$out_wif1" "granted: impersonation binding roles/iam.serviceAccountTokenCreator -> serviceAccount:deployer@demo-proj.iam.gserviceaccount.com" "wif run1 output"
  assert_contains "$out_wif1" "created: workload identity pool hugo-ci" "wif run1 output"
  assert_contains "$out_wif1" "created: workload identity provider github" "wif run1 output"
  assert_contains "$out_wif1" "granted: workload identity binding roles/iam.workloadIdentityUser" "wif run1 output"

  : > "$log"
  out_wif2="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_ACCOUNT="deployer@demo-proj.iam.gserviceaccount.com" \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 --repo smlsr/HuGo 2>&1)"
  assert_contains "$out_wif2" "exists: impersonation binding roles/iam.serviceAccountTokenCreator -> serviceAccount:deployer@demo-proj.iam.gserviceaccount.com" "wif run2 output"
  assert_contains "$out_wif2" "exists: workload identity pool hugo-ci" "wif run2 output"
  assert_contains "$out_wif2" "exists: workload identity provider github" "wif run2 output"
  assert_contains "$out_wif2" "exists: workload identity binding roles/iam.workloadIdentityUser" "wif run2 output"
  assert_not_contains "$(cat "$log")" "create" "wif run2 gcloud log"
  assert_not_contains "$(cat "$log")" "add-iam-policy-binding" "wif run2 gcloud log"
}

# AC-2: Given the caller lacks `resourcemanager.projects.setIamPolicy`, when it runs,
# then it stops at the first grant with the missing permission named.
test_AC2_stops_at_first_grant_when_missing_setIamPolicy() {
  local work="${TMPDIR_BASE}/ac2"
  local fake_bin="${work}/bin" state="${work}/state" log="${work}/gcloud.log"
  make_fake_gcloud "$fake_bin" "$state" "$log"

  local first_role second_role
  first_role="$(sed -n '1p' "$ROLES_FILE")"
  second_role="$(sed -n '2p' "$ROLES_FILE")"

  local out="" rc=0
  set +e
  out="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_ACCOUNT="viewer@acme.test" FAKE_DENY_SET_IAM_POLICY=1 \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 2>&1)"
  rc=$?
  set -e

  if [ "$rc" -eq 0 ]; then
    fail "expected non-zero exit when lacking resourcemanager.projects.setIamPolicy"
  fi

  assert_contains "$out" "resourcemanager.projects.setIamPolicy" "AC2 error output"
  assert_contains "$out" "$first_role" "AC2 error output"
  assert_not_contains "$out" "viewer@acme.test" "AC2 error output (never log caller email on auth refusal)"

  local grant_calls
  grant_calls="$(grep -c '^projects add-iam-policy-binding ' "$log" || true)"
  assert_eq "$grant_calls" "1" "number of project IAM grant attempts"

  local log_text
  log_text="$(cat "$log")"
  assert_contains "$log_text" "$first_role" "AC2 gcloud log"
  assert_not_contains "$log_text" "$second_role" "AC2 gcloud log (must stop at first grant)"
  assert_not_contains "$log_text" "buckets create" "AC2 gcloud log (must not continue to bucket)"
}

# AC-3: --dry-run prints gcloud commands without calling them; make cloud-init writes backend.hcl.
test_AC3_dryrun_prints_gcloud_without_calling_and_cloud_init_writes_backend_hcl() {
  local work="${TMPDIR_BASE}/ac3"
  local trap_bin="${work}/trap-bin"
  local trap_hit="${work}/gcloud-was-called"
  mkdir -p "$trap_bin"

  cat > "${trap_bin}/gcloud" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${trap_hit}"
exit 99
EOF
  chmod +x "${trap_bin}/gcloud"

  # Verify roles.txt hygiene (one role per line, no blanks, no duplicates, valid roles/* prefix).
  local total_roles unique_roles invalid_roles
  total_roles="$(wc -l < "$ROLES_FILE" | tr -d '[:space:]')"
  unique_roles="$(sort -u "$ROLES_FILE" | wc -l | tr -d '[:space:]')"
  assert_eq "$total_roles" "$unique_roles" "roles.txt unique line count"
  invalid_roles="$(grep -cvE '^roles/[a-zA-Z0-9._]+$' "$ROLES_FILE" || true)"
  assert_eq "$invalid_roles" "0" "roles.txt invalid lines"

  # --dry-run must succeed and never call gcloud.
  local out
  out="$(PATH="${trap_bin}:$PATH" bash "$BOOTSTRAP" \
    --project demo-proj --region us-central1 --repo smlsr/HuGo --dry-run 2>&1)"

  if [ -e "$trap_hit" ]; then
    fail "gcloud was called during --dry-run: $(cat "$trap_hit")"
  fi

  assert_contains "$out" "gcloud services enable --project demo-proj" "dry-run output"
  assert_contains "$out" "gcloud iam service-accounts create hugo-installer --project demo-proj" "dry-run output"
  assert_contains "$out" "gcloud storage buckets create gs://demo-proj-hugo-tfstate --project demo-proj --location us-central1 --uniform-bucket-level-access" "dry-run output"
  assert_contains "$out" "gcloud storage buckets update gs://demo-proj-hugo-tfstate --versioning" "dry-run output"
  assert_contains "$out" "roles/iam.serviceAccountTokenCreator" "dry-run output"
  assert_contains "$out" "gcloud iam workload-identity-pools create hugo-ci --project demo-proj --location global" "dry-run output"
  assert_contains "$out" "gcloud iam workload-identity-pools providers create-oidc github" "dry-run output"
  assert_contains "$out" "assertion.repository=='smlsr/HuGo'" "dry-run output"
  assert_contains "$out" "roles/iam.workloadIdentityUser" "dry-run output"
  assert_contains "$out" "make cloud-init PROJECT=demo-proj REGION=us-central1" "dry-run output"

  while IFS= read -r role; do
    [ -z "$role" ] && continue
    assert_contains "$out" "--role ${role}" "dry-run role binding"
  done < "$ROLES_FILE"

  # Verify make help lists cloud-init and missing PROJECT fails fast.
  local help_out
  help_out="$(make -C "$ROOT" --no-print-directory help)"
  assert_contains "$help_out" "cloud-init" "make help output"

  local missing_rc=0
  set +e
  make -C "$ROOT" --no-print-directory cloud-init >/dev/null 2>&1
  missing_rc=$?
  set -e
  if [ "$missing_rc" -eq 0 ]; then
    fail "expected make cloud-init without PROJECT to fail"
  fi

  # Verify make cloud-init DRY_RUN=1 does not invoke gcloud and does not write files.
  local mk_dry_out
  mk_dry_out="$(PATH="${trap_bin}:$PATH" make -C "$ROOT" --no-print-directory cloud-init \
    PROJECT=demo-proj REGION=us-central1 ENV=dev DRY_RUN=1 TF_ENVS_DIR="${work}/dry-envs" 2>&1)"
  if [ -e "$trap_hit" ]; then
    fail "gcloud was called during make cloud-init DRY_RUN=1"
  fi
  if [ -e "${work}/dry-envs/dev/backend.hcl" ]; then
    fail "DRY_RUN=1 should not write backend.hcl"
  fi
  assert_contains "$mk_dry_out" 'bucket                      = "demo-proj-hugo-tfstate"' "make cloud-init DRY_RUN=1 output"

  # Verify make cloud-init executes bootstrap.sh and writes deploy/terraform/envs/<env>/backend.hcl idempotently.
  local fake_bin="${work}/fake-bin" state="${work}/state" log="${work}/gcloud.log"
  make_fake_gcloud "$fake_bin" "$state" "$log"

  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    make -C "$ROOT" --no-print-directory cloud-init \
    PROJECT=demo-proj REGION=us-central1 ENV=dev TF_ENVS_DIR="${work}/envs" >/dev/null

  local backend_file="${work}/envs/dev/backend.hcl"
  [ -f "$backend_file" ] || fail "expected ${backend_file} to be created"
  local hcl
  hcl="$(cat "$backend_file")"
  assert_contains "$hcl" 'bucket                      = "demo-proj-hugo-tfstate"' "backend.hcl"
  assert_contains "$hcl" 'prefix                      = "hugo/dev"' "backend.hcl"
  assert_contains "$hcl" 'impersonate_service_account = "hugo-installer@demo-proj.iam.gserviceaccount.com"' "backend.hcl"

  if command -v terraform >/dev/null 2>&1; then
    terraform fmt -check - < "$backend_file" >/dev/null || fail "backend.hcl is not canonically formatted (terraform fmt -check failed)"
  fi

  # Re-run make cloud-init: idempotent, identical backend.hcl.
  local before_sha after_sha
  before_sha="$(sha256sum "$backend_file" | awk '{print $1}')"
  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    make -C "$ROOT" --no-print-directory cloud-init \
    PROJECT=demo-proj REGION=us-central1 ENV=dev TF_ENVS_DIR="${work}/envs" >/dev/null
  after_sha="$(sha256sum "$backend_file" | awk '{print $1}')"
  assert_eq "$after_sha" "$before_sha" "backend.hcl idempotent sha256"
}

run_test test_AC1_idempotent_second_run_reports_all_existing
run_test test_AC2_stops_at_first_grant_when_missing_setIamPolicy
run_test test_AC3_dryrun_prints_gcloud_without_calling_and_cloud_init_writes_backend_hcl

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
