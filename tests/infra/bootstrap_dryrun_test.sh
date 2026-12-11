#!/usr/bin/env bash
# Acceptance tests for INF-GCP-BOOTSTRAP:
#   - AC1: Idempotent re-run reports every resource as existing and exits 0 (including large IAM policies and WIF state/drift).
#   - AC2: Missing resourcemanager.projects.setIamPolicy stops at first grant with permission named and redacts caller emails on auth refusal.
#   - AC3: --dry-run prints gcloud commands without calling gcloud; make cloud-init writes backend.hcl safely without polluting global Make variables.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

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
        if [ "${FAKE_AUTH_401:-0}" = "1" ]; then
          printf 'ERROR: (gcloud.services.enable) There was a problem refreshing your current auth tokens for account [%s]: invalid_grant (401 UNAUTHENTICATED)\n' \
            "$CALLER" >&2
          exit 1
        fi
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
        if [ "${FAKE_DENY_PROJECTS_DESCRIBE:-0}" = "1" ]; then
          printf 'ERROR: (gcloud.projects.describe) User [%s] does not have permission to access projects instance [%s] (403 PERMISSION_DENIED)\n' \
            "$CALLER" "${1:-unknown}" >&2
          exit 1
        fi
        if [ "${FAKE_PROJECTS_DESCRIBE_401:-0}" = "1" ]; then
          printf 'ERROR: (gcloud.projects.describe) Reauthentication failed for account [%s] (%s): 401 UNAUTHENTICATED\n' \
            "$CALLER" "$CALLER" >&2
          exit 1
        fi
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
        if [ "${FAKE_DENY_SET_IAM_POLICY_401_UUID:-0}" = "1" ]; then
          printf 'ERROR: (gcloud.projects.add-iam-policy-binding) PERMISSION_DENIED (request_id=a1b2-401-c3d4): User [%s] does not have permission to access projects instance [%s:setIamPolicy]\n' \
            "$CALLER" "${1:-unknown}" >&2
          exit 1
        fi
        if [ "${FAKE_CONFLICT_ON_SET_IAM_POLICY:-0}" = "1" ]; then
          printf 'ERROR: (gcloud.projects.add-iam-policy-binding) ABORTED: There were concurrent policy changes on [%s:setIamPolicy] (HTTP status 409 CONFLICT) for account [%s]; please retry\n' \
            "${1:-unknown}" "$CALLER" >&2
          exit 1
        fi
        if [ "${FAKE_GENERIC_ERROR_WITH_EMAIL:-0}" = "1" ]; then
          printf 'ERROR: (gcloud.projects.add-iam-policy-binding) Failed for account [%s] (contact %s): transient backend error\n' \
            "$CALLER" "$CALLER" >&2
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
              pstate="$(cat "$STATE/providers/${prov}.state" 2>/dev/null || echo "ACTIVE")"
              pcond="$(cat "$STATE/providers/${prov}.cond" 2>/dev/null || true)"
              printf '%s|%s\n' "$pstate" "$pcond"
              exit 0
              ;;
            create-oidc)
              prov="${1:-}"; shift
              cond=""
              while [ $# -gt 0 ]; do
                case "$1" in
                  --attribute-condition) cond="$2"; shift 2 ;;
                  --attribute-condition=*) cond="${1#--attribute-condition=}"; shift ;;
                  *) shift ;;
                esac
              done
              touch "$STATE/providers/$prov"
              echo "ACTIVE" > "$STATE/providers/${prov}.state"
              printf '%s\n' "$cond" > "$STATE/providers/${prov}.cond"
              exit 0
              ;;
            undelete)
              prov="${1:-}"
              echo "ACTIVE" > "$STATE/providers/${prov}.state"
              exit 0
              ;;
            update-oidc)
              prov="${1:-}"; shift
              cond=""
              while [ $# -gt 0 ]; do
                case "$1" in
                  --attribute-condition) cond="$2"; shift 2 ;;
                  --attribute-condition=*) cond="${1#--attribute-condition=}"; shift ;;
                  *) shift ;;
                esac
              done
              printf '%s\n' "$cond" > "$STATE/providers/${prov}.cond"
              exit 0
              ;;
          esac
        else
          case "$sub" in
            describe)
              pool="${1:-}"
              [ -f "$STATE/wip/$pool" ] || { echo "ERROR: not found" >&2; exit 1; }
              cat "$STATE/wip/${pool}.state" 2>/dev/null || echo "ACTIVE"
              exit 0
              ;;
            create)
              pool="${1:-}"
              touch "$STATE/wip/$pool"
              echo "ACTIVE" > "$STATE/wip/${pool}.state"
              exit 0
              ;;
            undelete)
              pool="${1:-}"
              echo "ACTIVE" > "$STATE/wip/${pool}.state"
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

  # Pad project_iam past Linux's 64KB pipe buffer (>128KB) to prove no SIGPIPE under pipefail.
  local i=0
  while [ "$i" -lt 2500 ]; do
    printf 'roles/viewer,user:filler-%04d@example-large-iam-policy.invalid\n' "$i"
    i=$((i + 1))
  done >> "$state/project_iam"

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

  # Verify WIF + serviceAccount caller idempotency across two runs.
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
  assert_not_contains "$(cat "$log")" "update-oidc" "wif run2 gcloud log"
  assert_not_contains "$(cat "$log")" "add-iam-policy-binding" "wif run2 gcloud log"

  # Verify soft-deleted (DELETED) WIF pool & provider are undeleted and --repo drift updates attributeCondition.
  echo "DELETED" > "$state/wip/hugo-ci.state"
  echo "DELETED" > "$state/providers/github.state"
  : > "$log"
  local out_wif_drift
  out_wif_drift="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_ACCOUNT="deployer@demo-proj.iam.gserviceaccount.com" \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 --repo other-org/other-repo 2>&1)"
  assert_contains "$out_wif_drift" "undeleted: workload identity pool hugo-ci" "wif drift output"
  assert_contains "$out_wif_drift" "undeleted: workload identity provider github" "wif drift output"
  assert_contains "$out_wif_drift" "updated: workload identity provider github" "wif drift output"
  assert_eq "$(cat "$state/providers/github.cond")" "assertion.repository=='other-org/other-repo'" "updated WIF attributeCondition"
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

  # Verify 401/UNAUTHENTICATED refusal redacts caller email.
  local out_401="" rc_401=0
  set +e
  out_401="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="${work}/state401" FAKE_GCLOUD_LOG="${work}/log401" \
    FAKE_GCLOUD_ACCOUNT="expired@acme.test" FAKE_AUTH_401=1 \
    bash -c 'mkdir -p "$FAKE_GCLOUD_STATE"/{apis,sas,buckets,wip,providers} && touch "$FAKE_GCLOUD_STATE"/{project_iam,sa_iam} "$FAKE_GCLOUD_LOG" && bash "$1" --project demo-proj --region us-central1' _ "$BOOTSTRAP" 2>&1)"
  rc_401=$?
  set -e
  if [ "$rc_401" -eq 0 ]; then
    fail "expected non-zero exit on 401 UNAUTHENTICATED"
  fi
  assert_contains "$out_401" "401/UNAUTHENTICATED" "401 error output"
  assert_not_contains "$out_401" "expired@acme.test" "401 error output must redact email"

  # Verify generic gcloud error redacts account [...] and bare email addresses.
  local out_gen="" rc_gen=0
  set +e
  out_gen="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_ACCOUNT="bob.smith@acme.test" FAKE_GENERIC_ERROR_WITH_EMAIL=1 \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 2>&1)"
  rc_gen=$?
  set -e
  if [ "$rc_gen" -eq 0 ]; then
    fail "expected non-zero exit on generic error"
  fi
  assert_not_contains "$out_gen" "bob.smith@acme.test" "generic error must redact email"
  assert_contains "$out_gen" "[redacted" "generic error must show redaction marker"

  # Verify gcloud projects describe refusal during --repo captures stderr and redacts caller email.
  local work_desc="${work}/desc"
  make_fake_gcloud "${work_desc}/bin" "${work_desc}/state" "${work_desc}/gcloud.log"
  local err_desc="" rc_desc=0
  set +e
  PATH="${work_desc}/bin:$PATH" FAKE_GCLOUD_STATE="${work_desc}/state" FAKE_GCLOUD_LOG="${work_desc}/gcloud.log" \
    FAKE_GCLOUD_ACCOUNT="carol@acme.test" FAKE_DENY_PROJECTS_DESCRIBE=1 \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 --repo smlsr/HuGo \
    >"${work_desc}/stdout" 2>"${work_desc}/stderr"
  rc_desc=$?
  set -e
  err_desc="$(cat "${work_desc}/stderr")"
  if [ "$rc_desc" -eq 0 ]; then
    fail "expected non-zero exit when gcloud projects describe is denied"
  fi
  assert_contains "$err_desc" "resourcemanager.projects.get" "projects describe denial stderr"
  assert_not_contains "$err_desc" "carol@acme.test" "projects describe denial stderr must redact caller email"

  # Verify PERMISSION_DENIED containing UUID a1b2-401-c3d4 reports resourcemanager.projects.setIamPolicy (not 401 auth refusal).
  local out_uuid="" rc_uuid=0
  : > "$log"
  set +e
  out_uuid="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_ACCOUNT="viewer@acme.test" FAKE_DENY_SET_IAM_POLICY_401_UUID=1 \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 2>&1)"
  rc_uuid=$?
  set -e
  if [ "$rc_uuid" -eq 0 ]; then
    fail "expected non-zero exit for PERMISSION_DENIED with 401 UUID"
  fi
  assert_contains "$out_uuid" "missing permission resourcemanager.projects.setIamPolicy" "401-UUID PERMISSION_DENIED output"
  assert_not_contains "$out_uuid" "401/UNAUTHENTICATED" "401-UUID PERMISSION_DENIED must not misclassify as auth refusal"
  assert_not_contains "$out_uuid" "viewer@acme.test" "401-UUID PERMISSION_DENIED must redact caller email"
  assert_eq "$(grep -c '^projects add-iam-policy-binding ' "$log" || true)" "1" "401-UUID PERMISSION_DENIED grant attempts"

  # Verify ABORTED/CONFLICT on setIamPolicy reports redacted conflict error rather than missing IAM permission.
  local out_conflict="" rc_conflict=0
  set +e
  out_conflict="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_ACCOUNT="ops@acme.test" FAKE_CONFLICT_ON_SET_IAM_POLICY=1 \
    bash "$BOOTSTRAP" --project demo-proj --region us-central1 2>&1)"
  rc_conflict=$?
  set -e
  if [ "$rc_conflict" -eq 0 ]; then
    fail "expected non-zero exit for ABORTED/CONFLICT on setIamPolicy"
  fi
  assert_contains "$out_conflict" "ABORTED" "setIamPolicy conflict output"
  assert_contains "$out_conflict" "CONFLICT" "setIamPolicy conflict output"
  assert_not_contains "$out_conflict" "missing permission resourcemanager.projects.setIamPolicy" "conflict must not misclassify as missing IAM permission"
  assert_not_contains "$out_conflict" "401/UNAUTHENTICATED" "conflict must not misclassify as auth refusal"
  assert_not_contains "$out_conflict" "ops@acme.test" "conflict output must redact caller email"
}

# AC-3: --dry-run prints gcloud commands without calling them; make cloud-init writes backend.hcl safely.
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

  # Verify make/cloud/init.mk does not pollute global Make variables (ENV, REGION, REPO, DRY_RUN, PROJECT).
  local probe_mk="${work}/probe.mk"
  cat > "$probe_mk" <<'EOF'
.PHONY: probe-origins
probe-origins:
	@echo "ENV=$(origin ENV) REGION=$(origin REGION) REPO=$(origin REPO) DRY_RUN=$(origin DRY_RUN) PROJECT=$(origin PROJECT)"
EOF
  local origins
  origins="$(env -u ENV -u REGION -u REPO -u DRY_RUN -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    make -C "$ROOT" --no-print-directory -f Makefile -f "$probe_mk" probe-origins)"
  assert_eq "$origins" "ENV=undefined REGION=undefined REPO=undefined DRY_RUN=undefined PROJECT=undefined" "global Make variable origins"

  # Verify make help lists cloud-init.
  local help_out
  help_out="$(env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES make -C "$ROOT" --no-print-directory help)"
  assert_contains "$help_out" "cloud-init" "make help output"

  # Verify missing PROJECT fails fast under scrubbed env + trap PATH + isolated TF_ENVS_DIR.
  local missing_rc=0
  set +e
  env -u PROJECT -u ENV -u REGION -u REPO -u DRY_RUN -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${trap_bin}:$PATH" \
    make -C "$ROOT" --no-print-directory cloud-init TF_ENVS_DIR="${work}/missing-envs" >/dev/null 2>&1
  missing_rc=$?
  set -e
  if [ "$missing_rc" -eq 0 ]; then
    fail "expected make cloud-init without PROJECT to fail"
  fi
  if [ -e "$trap_hit" ] || [ -e "${work}/missing-envs" ]; then
    fail "missing PROJECT must not call gcloud or create TF_ENVS_DIR"
  fi

  # Verify strict validation rejects unsafe PROJECT / ENV values (no shell injection).
  local bad_rc=0
  set +e
  env -u PROJECT -u ENV -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${trap_bin}:$PATH" \
    make -C "$ROOT" --no-print-directory cloud-init \
    PROJECT='bad$(touch /tmp/pwn)' ENV='dev' DRY_RUN=1 TF_ENVS_DIR="${work}/bad-envs" >/dev/null 2>&1
  bad_rc=$?
  set -e
  if [ "$bad_rc" -eq 0 ]; then
    fail "expected unsafe PROJECT value to be rejected"
  fi
  if [ -e "$trap_hit" ]; then
    fail "unsafe PROJECT must fail validation before calling gcloud"
  fi

  # Verify make cloud-init DRY_RUN=1 does not invoke gcloud and does not write files.
  local mk_dry_out
  mk_dry_out="$(env -u PROJECT -u ENV -u REGION -u REPO -u DRY_RUN -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${trap_bin}:$PATH" make -C "$ROOT" --no-print-directory cloud-init \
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

  env -u PROJECT -u ENV -u REGION -u REPO -u DRY_RUN -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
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
  env -u PROJECT -u ENV -u REGION -u REPO -u DRY_RUN -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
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
