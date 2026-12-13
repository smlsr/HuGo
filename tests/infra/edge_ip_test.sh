#!/usr/bin/env bash
# Acceptance tests for CR-019 (configurable site domain, edge static IP, turnkey edge-ip workflow):
#   - AC1: scripts/cloud/provision-edge-ip.sh enables the APIs, reserves hugo-<env>-edge-ip with a
#          domain-independent description matching Terraform, ensures the bootstrap operator config
#          (preserving existing bootstrap_operator_email when OPERATOR_EMAIL is unset) and Google
#          OIDC client secret container, honors GCP_SA (isolated CLOUDSDK_CONFIG + 0600 key cleanup),
#          IMPERSONATE_SA / GOOGLE_IMPERSONATE_SERVICE_ACCOUNT, and backend.hcl fallback, scrubs
#          failed gcloud stderr with scripts/deploy/redact.py, prints the public IPv4 address and
#          the one DNS A record (stdout and $GITHUB_STEP_SUMMARY), is idempotent, and never prints
#          a secret value.
#   - AC2: Invalid env, project, site domain, operator e-mail and TTL exit 2 before any gcloud call.
#   - AC3: scripts/cloud/site_domain.sh resolves SITE_DOMAIN > TF_VAR_site_domain > state output >
#          default and rejects invalid hostnames; scripts/cloud/adopt-edge.sh imports a pre-reserved
#          address only when it exists and is not yet in state.
#   - AC4: scripts/deploy/set-domain.sh prints the static IP/A record first, runs cloud-up with the
#          new SITE_DOMAIN and SKIP_PUBLIC_SMOKE=1, prints the OAuth client URIs; `make help` lists
#          cloud-ip and set-domain; `make cloud-ip` dry-runs; values.sh with a valid release JSON
#          fixture renders global.siteDomain + edge.hosts and rejects an invalid --site-domain with
#          exit 2 due to hostname validation.
#   - AC5: .github/workflows/edge-ip.yml supports workflow_dispatch and path-scoped Ready-for-Review
#          pull_request (draft-guarded per CR-013, CR-020) on ubuntu-slim, authenticates with
#          secrets.GCP_SA via google-github-actions/auth@v2, and passes inputs through env, never `run`.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
unset GCP_SA PROJECT GCP_PROJECT_ID GOOGLE_CLOUD_PROJECT CLOUDSDK_CORE_PROJECT
unset IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT
unset NO_IMPERSONATE DEPLOY_NO_IMPERSONATE CLOUDSDK_CONFIG GOOGLE_APPLICATION_CREDENTIALS
unset CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE GCP_SERVICE_ACCOUNT OPERATOR_EMAIL SITE_DOMAIN TF_VAR_site_domain CLOUD_SEED SKIP_SEED

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PROVISION="${ROOT}/scripts/cloud/provision-edge-ip.sh"
SITE_DOMAIN_SH="${ROOT}/scripts/cloud/site_domain.sh"
ADOPT="${ROOT}/scripts/cloud/adopt-edge.sh"
SET_DOMAIN="${ROOT}/scripts/deploy/set-domain.sh"
WORKFLOW="${ROOT}/.github/workflows/edge-ip.yml"

TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

PASS=0
FAIL=0

fail() {
  echo "FAIL: $*" >&2
  return 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="$3"
  [[ "$haystack" == *"$needle"* ]] || fail "${label}: expected to find '${needle}' in: ${haystack}"
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="$3"
  [[ "$haystack" != *"$needle"* ]] || fail "${label}: must not contain '${needle}'"
}

# Fake gcloud with on-disk state: APIs, the global address, secrets and their versions.
make_fake_gcloud() {
  local bin_dir="$1"
  mkdir -p "$bin_dir"
  cat >"${bin_dir}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
st="${FAKE_GCLOUD_STATE:?}"
if [ -n "${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-}" ] && [ ! -r "$CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE" ]; then
  echo "ERROR: unreadable CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE: ${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE}" >&2
  exit 1
fi
printf '%s\n' "$*" >>"${st}/calls.log"
case "$1 $2" in
  "auth activate-service-account")
    shift 2
    key_file=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --key-file) key_file="$2"; shift 2 ;;
        --key-file=*) key_file="${1#--key-file=}"; shift ;;
        *) shift ;;
      esac
    done
    [ -n "$key_file" ] && [ -f "$key_file" ] || { echo "missing key file" >&2; exit 1; }
    mode="$(stat -c '%a' "$key_file" 2>/dev/null || stat -f '%Lp' "$key_file")"
    printf 'CLOUDSDK_CONFIG=%s KEY_FILE=%s MODE=%s GAC=%s OVERRIDE=%s\n' "${CLOUDSDK_CONFIG:-}" "$key_file" "$mode" "${GOOGLE_APPLICATION_CREDENTIALS:-}" "${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-}" >>"${st}/auth.log"
    ;;
  "config get-value")
    cat "${st}/active_account" 2>/dev/null || true
    ;;
  "services list") cat "${st}/apis" 2>/dev/null || true ;;
  "services enable")
    shift 2
    for a in "$@"; do case "$a" in --*) ;; *) printf '%s\n' "$a" >>"${st}/apis" ;; esac; done ;;
  "compute addresses")
    if [ "$3" = describe ]; then
      [ -f "${st}/ip" ] || { echo "ERROR: resource not found for operator@example.com" >&2; exit 1; }
      cat "${st}/ip"
    else
      printf '34.120.10.20\n' >"${st}/ip"
    fi ;;
  "secrets describe") [ -f "${st}/secret-$3" ] || exit 1; printf '%s\n' "$3" ;;
  "secrets create") touch "${st}/secret-$3" ;;
  "secrets versions")
    case "$3" in
      access) name="${5#--secret=}"; [ -f "${st}/version-${name}" ] || exit 1; cat "${st}/version-${name}" ;;
      add) file="${5#--data-file=}"; cp "$file" "${st}/version-$4"; printf '%s\n' "$4" >>"${st}/adds.log" ;;
      list) [ -f "${st}/version-$4" ] && printf 'projects/p/secrets/%s/versions/1\n' "$4" || true ;;
    esac ;;
  *) echo "fake gcloud: unexpected $*" >&2; exit 1 ;;
esac
EOF
  chmod +x "${bin_dir}/gcloud"
}

test_AC1_provision_reserves_ip_prints_a_record_idempotently_without_secrets() {
  local work="${TMPDIR_BASE}/ac1"
  mkdir -p "${work}/state" "${work}/envs"
  make_fake_gcloud "${work}/bin"
  export FAKE_GCLOUD_STATE="${work}/state"
  printf 'GOCSPX-super-secret-client-value' >"${work}/state/version-hugo-google-oidc-client-secret"
  touch "${work}/state/secret-hugo-google-oidc-client-secret"

  local out summary="${work}/summary.md"
  out="$(GITHUB_STEP_SUMMARY="$summary" bash "$PROVISION" --project hugo-517401 --env dev \
    --site-domain hugoai.smldev.net --operator-email Owner@Acme.test \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "EDGE_IP=34.120.10.20" "edge IP line"
  assert_contains "$out" "DNS_RECORD=A hugoai.smldev.net 34.120.10.20 300" "DNS record line"
  assert_contains "$out" "hugoai.smldev.net.  300  IN  A  34.120.10.20" "zone-file record"
  assert_not_contains "$out" "GOCSPX-super-secret-client-value" "stdout secret leak"
  assert_not_contains "$out" "owner@acme.test" "stdout e-mail"

  local calls
  calls="$(cat "${work}/state/calls.log")"
  assert_contains "$calls" "services enable compute.googleapis.com secretmanager.googleapis.com --project=hugo-517401" "API enable"
  assert_contains "$calls" "compute addresses create hugo-dev-edge-ip --global --ip-version=IPV4 --description=Global external IPv4 address for the HUGO dev GKE Gateway. --project=hugo-517401" "domain-independent address description"
  assert_not_contains "$calls" "(hugoai.smldev.net)" "description must not embed site_domain"
  assert_contains "$calls" "secrets create hugo-dev-bootstrap-operator --replication-policy=automatic" "bootstrap secret create"
  assert_not_contains "$calls" "secrets create hugo-dev-google-oidc-client-secret" "must not create un-granted env-infixed OIDC secret"
  assert_not_contains "$calls" "secrets create hugo-google-oidc-client-secret" "must not pre-create Terraform-owned manifest OIDC secret"

  python3 - "${work}/state/version-hugo-dev-bootstrap-operator" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["site_domain"] == "hugoai.smldev.net", doc
assert doc["edge_ip"] == "34.120.10.20", doc
assert doc["edge_ip_name"] == "hugo-dev-edge-ip", doc
assert doc["oidc_redirect_uri"] == "https://hugoai.smldev.net/api/v1/auth/sso/callback", doc
assert doc["oidc_javascript_origin"] == "https://hugoai.smldev.net", doc
assert doc["google_oidc_client_secret"] == "hugo-google-oidc-client-secret", doc
assert doc["bootstrap_operator_email"] == "owner@acme.test", doc
assert doc["sign_in"] == "ssokit-oidc", doc
assert not any("password" in k for k in doc), doc
PY

  local sum
  sum="$(cat "$summary")"
  assert_contains "$sum" '| `A` | `hugoai.smldev.net` | `34.120.10.20` | `300` |' "summary A-record row"
  assert_contains "$sum" "gcloud secrets versions add hugo-google-oidc-client-secret --data-file=- --project=hugo-517401" "summary IAM-bound secret add command"
  assert_contains "$sum" "(\`hugo-google-oidc-client-secret\`): set" "summary OIDC secret state"
  assert_not_contains "$sum" "hugo-dev-google-oidc-client-secret" "summary must never reference un-granted env-infixed secret"
  assert_not_contains "$sum" "GOCSPX-super-secret-client-value" "summary secret leak"

  # Second run without --operator-email: preserves existing bootstrap_operator_email and mutates nothing.
  : >"${work}/state/calls.log"
  out="$(bash "$PROVISION" --project hugo-517401 --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "exists: hugo-dev-edge-ip = 34.120.10.20" "idempotent address"
  assert_contains "$out" "exists: hugo-dev-bootstrap-operator latest version is current" "idempotent bootstrap config without OPERATOR_EMAIL"
  calls="$(cat "${work}/state/calls.log")"
  for verb in "services enable" "addresses create" "secrets create" "versions add"; do
    assert_not_contains "$calls" "$verb" "second run must not call '$verb'"
  done
  [ "$(wc -l <"${work}/state/adds.log")" -eq 1 ] || fail "bootstrap config versioned more than once"

  # Domain rename without --operator-email: adds one version, keeps IP, and preserves bootstrap_operator_email.
  out="$(bash "$PROVISION" --project hugo-517401 --env dev --site-domain hugo.example.org \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "DNS_RECORD=A hugo.example.org 34.120.10.20 300" "renamed domain keeps IP"
  [ "$(wc -l <"${work}/state/adds.log")" -eq 2 ] || fail "domain change did not version bootstrap config"
  python3 - "${work}/state/version-hugo-dev-bootstrap-operator" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["site_domain"] == "hugo.example.org", doc
assert doc["bootstrap_operator_email"] == "owner@acme.test", f"lost bootstrap_operator_email: {doc}"
PY

  # GCP_SA activation: isolated CLOUDSDK_CONFIG, 0600 key cleaned up on exit, project_id inferred,
  # and inherited CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE is cleared for gcloud and impersonation.sh.
  local sa_state="${work}/sa-state"
  mkdir -p "$sa_state"
  export FAKE_GCLOUD_STATE="$sa_state"
  local sa_json='{"type":"service_account","project_id":"hugo-517401","client_email":"deployer@hugo-517401.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\nMIIFAKEKEYMATERIAL\n-----END PRIVATE KEY-----\n"}'
  local sa_sum="${work}/sa-summary.md"
  out="$(GITHUB_STEP_SUMMARY="$sa_sum" CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="/nonexistent/caller-cred.json" GCP_SA="$sa_json" \
    bash "$PROVISION" --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "EDGE_IP=34.120.10.20" "GCP_SA inferred project_id and reserved IP despite caller override"
  assert_not_contains "$out" "MIIFAKEKEYMATERIAL" "GCP_SA private_key must never leak"
  assert_not_contains "$(cat "${sa_state}/calls.log")" "secrets create hugo-google-oidc-client-secret" "fresh project must not pre-create Terraform-managed hugo-google-oidc-client-secret"
  assert_contains "$(cat "$sa_sum")" "created with hugo-cloud-api IAM access by make cloud-up" "fresh project summary explains Terraform owns hugo-google-oidc-client-secret"
  local auth_line key_path cfg_dir override_val
  auth_line="$(cat "${sa_state}/auth.log")"
  assert_contains "$auth_line" "MODE=600" "GCP_SA key file must be 0600"
  override_val="$(sed -nE 's/.*OVERRIDE=([^ ]*).*/\1/p' <<<"$auth_line")"
  [ -z "$override_val" ] || fail "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE must be unset when GCP_SA is active, got: ${override_val}"
  key_path="$(sed -nE 's/.*KEY_FILE=([^ ]+).*/\1/p' <<<"$auth_line")"
  cfg_dir="$(sed -nE 's/.*CLOUDSDK_CONFIG=([^ ]+).*/\1/p' <<<"$auth_line")"
  [ -n "$key_path" ] && [ ! -e "$key_path" ] || fail "GCP_SA temp key file not cleaned up: ${key_path}"
  [ -n "$cfg_dir" ] && [ ! -e "$cfg_dir" ] || fail "GCP_SA temp CLOUDSDK_CONFIG not cleaned up: ${cfg_dir}"

  # Inherited CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE pointing to another SA must not confuse impersonation.sh.
  local caller_cred="${work}/caller-other-sa.json"
  printf '{"type":"service_account","client_email":"other-sa@hugo-517401.iam.gserviceaccount.com"}\n' >"$caller_cred"
  : >"${sa_state}/calls.log"
  CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="$caller_cred" GCP_SA="$sa_json" \
    IMPERSONATE_SA="other-sa@hugo-517401.iam.gserviceaccount.com" \
    bash "$PROVISION" --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" >/dev/null 2>&1
  calls="$(cat "${sa_state}/calls.log")"
  assert_contains "$calls" "--impersonate-service-account=other-sa@hugo-517401.iam.gserviceaccount.com" "impersonation.sh must ignore cleared caller override"

  : >"${sa_state}/calls.log"
  CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="$caller_cred" GCP_SA="$sa_json" \
    IMPERSONATE_SA="deployer@hugo-517401.iam.gserviceaccount.com" \
    bash "$PROVISION" --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" >/dev/null 2>&1
  calls="$(cat "${sa_state}/calls.log")"
  assert_not_contains "$calls" "--impersonate-service-account=" "impersonation.sh must detect self-impersonation from staged GCP_SA"

  # SIGTERM cleans up staged GCP_SA key file and isolated CLOUDSDK_CONFIG before terminating.
  local sig_state="${work}/sig-state" sig_bin="${work}/sig-bin"
  mkdir -p "$sig_state" "$sig_bin"
  cat >"${sig_bin}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
st="${FAKE_SIG_STATE:?}"
case "$1 $2" in
  "auth activate-service-account") exit 0 ;;
  "services list")
    printf 'KEY_FILE=%s\nCLOUDSDK_CONFIG=%s\n' "${GOOGLE_APPLICATION_CREDENTIALS:-}" "${CLOUDSDK_CONFIG:-}" >"${st}/paths"
    : >"${st}/ready"
    for _ in $(seq 1 100); do
      [ -f "${st}/signaled" ] && break
      sleep 0.05
    done
    exit 0 ;;
  *) exit 0 ;;
esac
EOF
  chmod +x "${sig_bin}/gcloud"
  local sig_pid sig_rc=0 sig_key="" sig_cfg=""
  FAKE_SIG_STATE="$sig_state" GCP_SA="$sa_json" \
    bash "$PROVISION" --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${sig_bin}/gcloud" >/dev/null 2>&1 &
  sig_pid=$!
  for _ in $(seq 1 100); do
    [ -f "${sig_state}/ready" ] && break
    sleep 0.05
  done
  [ -f "${sig_state}/ready" ] || fail "SIGTERM test: fake gcloud never reached ready state"
  sig_key="$(sed -nE 's/^KEY_FILE=(.*)$/\1/p' "${sig_state}/paths")"
  sig_cfg="$(sed -nE 's/^CLOUDSDK_CONFIG=(.*)$/\1/p' "${sig_state}/paths")"
  [ -n "$sig_key" ] && [ -f "$sig_key" ] || fail "SIGTERM test: expected staged key file to exist before signal: ${sig_key}"
  [ -n "$sig_cfg" ] && [ -d "$sig_cfg" ] || fail "SIGTERM test: expected isolated CLOUDSDK_CONFIG to exist before signal: ${sig_cfg}"
  kill -TERM "$sig_pid" 2>/dev/null || true
  : >"${sig_state}/signaled"
  wait "$sig_pid" || sig_rc=$?
  [ "$sig_rc" -eq 143 ] || fail "SIGTERM test: expected exit status 143 (SIGTERM), got ${sig_rc}"
  [ ! -e "$sig_key" ] || fail "SIGTERM leaked staged GCP_SA key file: ${sig_key}"
  [ ! -e "$sig_cfg" ] || fail "SIGTERM leaked isolated CLOUDSDK_CONFIG: ${sig_cfg}"
  [ ! -e "$(dirname "$sig_key")" ] || fail "SIGTERM leaked TMP_DIR: $(dirname "$sig_key")"

  # Malformed GCP_SA fails closed without leaking raw secret content or calling gcloud.
  local bad_rc=0
  : >"${sa_state}/calls.log"
  out="$(GCP_SA="SECRET_RAW_BAD_SA_PAYLOAD_123" bash "$PROVISION" --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" 2>&1)" || bad_rc=$?
  [ "$bad_rc" -eq 1 ] || fail "malformed GCP_SA expected exit 1, got $bad_rc"
  assert_not_contains "$out" "SECRET_RAW_BAD_SA_PAYLOAD_123" "malformed GCP_SA leaked raw text"
  [ ! -s "${sa_state}/calls.log" ] || fail "gcloud called on malformed GCP_SA"

  # IMPERSONATE_SA and backend.hcl fallback (infers project and --impersonate-service-account).
  local imp_state="${work}/imp-state"
  mkdir -p "$imp_state" "${work}/envs/dev"
  cat >"${work}/envs/dev/backend.hcl" <<'EOF'
bucket                      = "hugo-517401-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@hugo-517401.iam.gserviceaccount.com"
EOF
  export FAKE_GCLOUD_STATE="$imp_state"
  out="$(bash "$PROVISION" --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "EDGE_IP=34.120.10.20" "backend.hcl inferred project"
  calls="$(cat "${imp_state}/calls.log")"
  assert_contains "$calls" "--impersonate-service-account=hugo-installer@hugo-517401.iam.gserviceaccount.com" "backend.hcl impersonation flag"

  : >"${imp_state}/calls.log"
  out="$(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="custom-sa@hugo-517401.iam.gserviceaccount.com" \
    bash "$PROVISION" --project hugo-517401 --env dev --site-domain hugoai.smldev.net \
    --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  calls="$(cat "${imp_state}/calls.log")"
  assert_contains "$calls" "--impersonate-service-account=custom-sa@hugo-517401.iam.gserviceaccount.com" "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT flag"

  # gcloud stderr is scrubbed via scripts/deploy/redact.py (emails, tokens, JSON secrets, PEM blocks).
  local fail_bin="${work}/failbin"
  mkdir -p "$fail_bin"
  cat >"${fail_bin}/gcloud" <<'EOF'
#!/usr/bin/env bash
case "$1 $2" in
  "config get-value") exit 0 ;;
  "services list") exit 0 ;;
  "services enable")
    cat >&2 <<'ERR'
PERMISSION_DENIED for operator@example.com with ya29.super_secret_oauth_token
{"client_secret": "GOCSPX-secret-json-val", "private_key": "raw-private-key-val"}
-----BEGIN PRIVATE KEY-----
MIISECRETBLOCKCONTENT
-----END PRIVATE KEY-----
ERR
    exit 1 ;;
  *) exit 1 ;;
esac
EOF
  chmod +x "${fail_bin}/gcloud"
  local rc=0
  out="$(bash "$PROVISION" --project hugo-517401 --tf-envs-dir "${work}/envs" --no-impersonate \
    --gcloud-bin "${fail_bin}/gcloud" 2>&1)" || rc=$?
  [ "$rc" -eq 1 ] || fail "gcloud failure should exit 1, got $rc"
  assert_contains "$out" "PERMISSION_DENIED for <redacted-email>" "redact.py scrubbed email"
  assert_contains "$out" "<redacted-token>" "redact.py scrubbed token/secret"
  assert_contains "$out" "<redacted-pem>" "redact.py scrubbed PEM block"
  assert_not_contains "$out" "operator@example.com" "email leaked"
  assert_not_contains "$out" "ya29.super_secret_oauth_token" "ya29 token leaked"
  assert_not_contains "$out" "GOCSPX-secret-json-val" "client_secret leaked"
  assert_not_contains "$out" "raw-private-key-val" "private_key leaked"
  assert_not_contains "$out" "MIISECRETBLOCKCONTENT" "PEM block leaked"
  unset FAKE_GCLOUD_STATE
}

test_AC2_invalid_inputs_exit_2_before_gcloud() {
  local work="${TMPDIR_BASE}/ac2"
  mkdir -p "${work}/state" "${work}/envs"
  make_fake_gcloud "${work}/bin"
  export FAKE_GCLOUD_STATE="${work}/state"
  local args rc
  for args in \
    "--project hugo-517401 --env sandbox" \
    "--project BAD" \
    "--project hugo-517401 --site-domain Hugo_AI.example" \
    "--project hugo-517401 --site-domain https://hugoai.smldev.net" \
    "--project hugo-517401 --operator-email not-an-email" \
    "--project hugo-517401 --dns-ttl 5" \
    "--project hugo-517401 --site-domain"; do
    rc=0
    # shellcheck disable=SC2086
    bash "$PROVISION" $args --tf-envs-dir "${work}/envs" --gcloud-bin "${work}/bin/gcloud" >/dev/null 2>&1 || rc=$?
    [ "$rc" -eq 2 ] || fail "expected exit 2 for '$args', got $rc"
  done
  [ ! -s "${work}/state/calls.log" ] || fail "gcloud was called for invalid input: $(cat "${work}/state/calls.log")"

  rc=0
  bash "$SET_DOMAIN" --env dev --site-domain 'bad domain' --project hugo-517401 --dry-run >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || fail "set-domain invalid domain expected exit 2, got $rc"
  rc=0
  bash "$SET_DOMAIN" --env dev >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || fail "set-domain without SITE_DOMAIN expected exit 2, got $rc"
  unset FAKE_GCLOUD_STATE
}

test_AC3_site_domain_precedence_and_edge_ip_adoption() {
  local work="${TMPDIR_BASE}/ac3"
  local env_dir="${work}/envs/dev"
  mkdir -p "${env_dir}/.terraform" "${work}/bin"
  printf 'module "edge" {\n  source = "../../modules/edge"\n}\n' >"${env_dir}/main.tf"
  cat >"${work}/bin/terraform" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"${work}/tf.log"
case "\$*" in
  *"output -raw site_domain"*) printf 'state.example.org' ;;
  *"state list"*) cat "${work}/state.list" 2>/dev/null || true ;;
  *" import "*) printf 'imported\n' ;;
esac
EOF
  chmod +x "${work}/bin/terraform"
  local tf="${work}/bin/terraform" got rc

  got="$(env -u TF_VAR_site_domain SITE_DOMAIN=env.example.org bash "$SITE_DOMAIN_SH" --dir "$env_dir" --tf-bin "$tf")"
  [ "$got" = "env.example.org" ] || fail "SITE_DOMAIN should win, got '$got'"
  got="$(env -u SITE_DOMAIN TF_VAR_site_domain=tfvar.example.org bash "$SITE_DOMAIN_SH" --dir "$env_dir" --tf-bin "$tf")"
  [ "$got" = "tfvar.example.org" ] || fail "TF_VAR_site_domain should win over state, got '$got'"
  got="$(env -u SITE_DOMAIN -u TF_VAR_site_domain bash "$SITE_DOMAIN_SH" --dir "$env_dir" --tf-bin "$tf")"
  [ "$got" = "state.example.org" ] || fail "state output should be used, got '$got'"
  rm -rf "${env_dir}/.terraform"
  got="$(env -u SITE_DOMAIN -u TF_VAR_site_domain bash "$SITE_DOMAIN_SH" --dir "$env_dir" --tf-bin "$tf")"
  [ -z "$got" ] || fail "uninitialized env should fall back to the variables.tf default, got '$got'"
  rc=0
  SITE_DOMAIN='Bad..Domain' bash "$SITE_DOMAIN_SH" --dir "$env_dir" --tf-bin "$tf" >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || fail "invalid SITE_DOMAIN expected exit 2, got $rc"

  mkdir -p "${work}/gstate"
  make_fake_gcloud "${work}/gbin"
  export FAKE_GCLOUD_STATE="${work}/gstate"
  : >"${work}/tf.log"
  bash "$ADOPT" --dir "$env_dir" --project hugo-517401 --env dev --tf-bin "$tf" --gcloud-bin "${work}/gbin/gcloud"
  assert_not_contains "$(cat "${work}/tf.log")" "import" "no import when the address does not exist"

  printf '34.120.10.20\n' >"${work}/gstate/ip"
  bash "$ADOPT" --dir "$env_dir" --project hugo-517401 --env dev --tf-bin "$tf" --gcloud-bin "${work}/gbin/gcloud" >/dev/null
  assert_contains "$(cat "${work}/tf.log")" "import -input=false module.edge.google_compute_global_address.edge projects/hugo-517401/global/addresses/hugo-dev-edge-ip" "import of pre-reserved IP"

  : >"${work}/tf.log"
  printf 'module.edge.google_compute_global_address.edge\n' >"${work}/state.list"
  bash "$ADOPT" --dir "$env_dir" --project hugo-517401 --env dev --tf-bin "$tf" --gcloud-bin "${work}/gbin/gcloud"
  assert_not_contains "$(cat "${work}/tf.log")" "import" "no import when already in state"
  unset FAKE_GCLOUD_STATE
}

test_AC4_set_domain_make_targets_and_values() {
  local work="${TMPDIR_BASE}/ac4"
  mkdir -p "${work}/bin" "${work}/envs"
  cat >"${work}/bin/make" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"${work}/make.log"
EOF
  chmod +x "${work}/bin/make"

  local out
  out="$(TF_ENVS_DIR="${work}/envs" bash "$SET_DOMAIN" --env dev --site-domain hugo.example.org \
    --project hugo-517401 --make-bin "${work}/bin/make" --dry-run 2>&1)"
  assert_contains "$out" "site domain: <unset> -> hugo.example.org" "domain transition line"
  assert_contains "$out" "cloud-up ENV=dev PROJECT=hugo-517401 REL=latest SITE_DOMAIN=hugo.example.org SKIP_SEED=1 SKIP_READY=1 SKIP_PUBLIC_SMOKE=1" "cloud-up invocation with SKIP_PUBLIC_SMOKE=1"
  assert_contains "$out" "dry-run: gcloud compute addresses create hugo-dev-edge-ip --global --ip-version=IPV4 --description=Global external IPv4 address for the HUGO dev GKE Gateway." "IP reservation step with static description"
  assert_contains "$out" "redirect URI https://hugo.example.org/api/v1/auth/sso/callback" "OAuth redirect hint"
  assert_contains "$out" "after DNS propagates run: make ready ENV=dev" "readiness hint"
  python3 - "$out" <<'PY'
import sys
txt = sys.argv[1]
idx_dns = txt.index("DNS_RECORD=A hugo.example.org")
idx_up = txt.index("cloud-up ENV=dev")
assert idx_dns < idx_up, "DNS_RECORD must be printed before cloud-up runs"
PY

  local help
  help="$(make -C "$ROOT" --no-print-directory help 2>&1)"
  assert_contains "$help" "cloud-ip" "make help lists cloud-ip"
  assert_contains "$help" "set-domain" "make help lists set-domain"
  assert_not_contains "$help" "warning: overriding" "make help override warnings"

  local dry
  dry="$(make -C "$ROOT" --no-print-directory cloud-ip ENV=dev PROJECT=hugo-517401 SITE_DOMAIN=hugo.example.org TF_ENVS_DIR="${work}/envs" DRY_RUN=1 2>&1)"
  assert_contains "$dry" "DNS_RECORD=A hugo.example.org <reserved-ip> 300" "make cloud-ip dry run"

  # cloud-up custom SITE_DOMAIN auto-seed guard:
  #   - make -n cloud-up with custom SITE_DOMAIN skips automatic cloud-seed
  #   - custom SITE_DOMAIN (or Terraform state site_domain) skips automatic cloud-seed by default
  #   - local/unset SITE_DOMAIN still seeds dev unless CLOUD_SEED=0; CLOUD_SEED=1 opts in; invalid exits 2
  local cu_env="${work}/cu-envs/dev"
  mkdir -p "${cu_env}/.terraform" "${work}/cu-bin"
  printf 'module "edge" {\n  source = "../../modules/edge"\n}\n' >"${cu_env}/main.tf"
  cat >"${work}/cu-bin/terraform" <<'EOF'
#!/usr/bin/env bash
case "$*" in
  *"output -raw site_domain"*) printf '%s' "${FAKE_TF_SITE_DOMAIN:-}" ;;
  *"output -json"*) printf '{"project_id":{"value":"hugo-517401"}}\n' ;;
  *) exit 0 ;;
esac
EOF
  cat >"${work}/cu-bin/gcloud" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
  cat >"${work}/cu-bin/bootstrap.sh" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
  cat >"${work}/cu-bin/child-make" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"${work}/cu-make.log"
EOF
  chmod +x "${work}/cu-bin/terraform" "${work}/cu-bin/gcloud" "${work}/cu-bin/bootstrap.sh" "${work}/cu-bin/child-make"

  run_cu() {
    : >"${work}/cu-make.log"
    local make_flags=()
    if [ "${1:-}" = "-n" ]; then
      make_flags=(-n)
      shift
    fi
    env -u SITE_DOMAIN -u TF_VAR_site_domain -u CLOUD_SEED -u SKIP_SEED \
      NO_IMPERSONATE=1 TF_SKIP_INIT=1 SKIP_KUBE=1 SKIP_READY=1 \
      TF_ENVS_DIR="${work}/cu-envs" TF_BIN="${work}/cu-bin/terraform" \
      GCLOUD_BIN="${work}/cu-bin/gcloud" SECRETS_BOOTSTRAP_SCRIPT="${work}/cu-bin/bootstrap.sh" \
      "$@" make -C "$ROOT" "${make_flags[@]}" --no-print-directory cloud-up ENV=dev PROJECT=hugo-517401 \
      MAKE="${work}/cu-bin/child-make" 2>&1
  }

  local plan_out cu_out
  plan_out="$(run_cu -n SITE_DOMAIN=hugoai.smldev.net)"
  assert_contains "$plan_out" "skipping automatic cloud-seed for custom SITE_DOMAIN=hugoai.smldev.net" "make -n cloud-up skips auto-seed for custom SITE_DOMAIN"
  assert_not_contains "$(cat "${work}/cu-make.log")" "cloud-seed" "make -n cloud-up must not invoke cloud-seed for custom SITE_DOMAIN"

  cu_out="$(run_cu SITE_DOMAIN=hugoai.smldev.net)"
  assert_contains "$cu_out" "skipping automatic cloud-seed for custom SITE_DOMAIN=hugoai.smldev.net" "cloud-up skips auto-seed for custom SITE_DOMAIN"
  assert_not_contains "$(cat "${work}/cu-make.log")" "cloud-seed" "cloud-seed must not run for custom SITE_DOMAIN by default"

  cu_out="$(run_cu FAKE_TF_SITE_DOMAIN=hugoai.smldev.net)"
  assert_contains "$cu_out" "skipping automatic cloud-seed for custom SITE_DOMAIN=hugoai.smldev.net" "cloud-up skips auto-seed when Terraform state holds custom site_domain"
  assert_not_contains "$(cat "${work}/cu-make.log")" "cloud-seed" "cloud-seed must not clobber cloud OIDC on repeat cloud-up"

  cu_out="$(run_cu)"
  assert_contains "$(cat "${work}/cu-make.log")" "cloud-seed ENV=dev" "dev cloud-up still seeds by default when SITE_DOMAIN is unset"

  cu_out="$(run_cu SITE_DOMAIN=hugo.localtest.me)"
  assert_contains "$(cat "${work}/cu-make.log")" "cloud-seed ENV=dev" "dev cloud-up still seeds for hugo.localtest.me"

  cu_out="$(run_cu CLOUD_SEED=0)"
  assert_not_contains "$(cat "${work}/cu-make.log")" "cloud-seed" "CLOUD_SEED=0 skips cloud-seed even when SITE_DOMAIN is unset"

  cu_out="$(run_cu SITE_DOMAIN=hugoai.smldev.net CLOUD_SEED=1)"
  assert_contains "$(cat "${work}/cu-make.log")" "cloud-seed ENV=dev" "CLOUD_SEED=1 explicitly enables cloud-seed on custom SITE_DOMAIN"

  local bad_seed_rc=0
  cu_out="$(run_cu SITE_DOMAIN=hugoai.smldev.net CLOUD_SEED=maybe)" || bad_seed_rc=$?
  [ "$bad_seed_rc" -eq 2 ] || fail "invalid CLOUD_SEED expected exit 2, got $bad_seed_rc"
  assert_contains "$cu_out" "error: invalid CLOUD_SEED 'maybe'" "invalid CLOUD_SEED error message"
  [ ! -s "${work}/cu-make.log" ] || fail "invalid CLOUD_SEED must fail before running sub-makes: $(cat "${work}/cu-make.log")"

  # Also verify Make CLI assignment (after `make`, not only ambient env) skips auto-seed:
  : >"${work}/cu-make.log"
  cu_out="$(env -u SITE_DOMAIN -u TF_VAR_site_domain -u CLOUD_SEED -u SKIP_SEED \
    NO_IMPERSONATE=1 TF_SKIP_INIT=1 SKIP_KUBE=1 SKIP_READY=1 \
    TF_ENVS_DIR="${work}/cu-envs" TF_BIN="${work}/cu-bin/terraform" \
    GCLOUD_BIN="${work}/cu-bin/gcloud" SECRETS_BOOTSTRAP_SCRIPT="${work}/cu-bin/bootstrap.sh" \
    make -C "$ROOT" --no-print-directory cloud-up ENV=dev PROJECT=hugo-517401 SITE_DOMAIN=hugoai.smldev.net \
    MAKE="${work}/cu-bin/child-make" 2>&1)"
  assert_contains "$cu_out" "skipping automatic cloud-seed for custom SITE_DOMAIN=hugoai.smldev.net" "Make CLI SITE_DOMAIN skips auto-seed"
  assert_not_contains "$(cat "${work}/cu-make.log")" "cloud-seed" "Make CLI SITE_DOMAIN must not invoke cloud-seed"

  # values.sh with a valid temporary minimal release JSON fixture (not /dev/null):
  #   1. valid --site-domain renders global.siteDomain and edge.hosts
  #   2. invalid --site-domain exits 2 specifically due to hostname validation
  python3 - "${work}/tf.json" "${work}/release.json" <<'PY'
import json, sys
json.dump({
    "project_id": {"value": "hugo-517401"},
    "site_domain": {"value": "hugoai.smldev.net"},
    "edge_hosts": {"value": {"app": "hugoai.smldev.net", "api": "hugoai.smldev.net", "otlp": "hugoai.smldev.net"}},
    "edge_security_policy_name": {"value": "hugo-dev-edge-armor"},
}, open(sys.argv[1], "w", encoding="utf-8"))
digest = "a" * 64
json.dump({
    "version": "0.1.0.192.abcdef123",
    "images": {
        "hugo-cloud": f"us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-cloud@sha256:{digest}",
        "web": f"us-central1-docker.pkg.dev/hugo-517401/hugo/web@sha256:{digest}",
        "hugo-healthshim": f"us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-healthshim@sha256:{digest}",
    },
}, open(sys.argv[2], "w", encoding="utf-8"))
PY
  bash "${ROOT}/scripts/cloud/values.sh" --env dev --release "${work}/release.json" \
    --tf-outputs "${work}/tf.json" --chart "${ROOT}/deploy/helm/hugo" \
    --site-domain hugoai.smldev.net --out "${work}/v.yaml" --no-validate >/dev/null
  python3 - "${work}/v.yaml" <<'PY'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
assert doc["global"]["siteDomain"] == "hugoai.smldev.net", doc["global"]
assert doc["global"]["baseUrl"] == "https://hugoai.smldev.net", doc["global"]
assert doc["global"]["apiBaseUrl"] == "https://hugoai.smldev.net", doc["global"]
assert doc["edge"]["hosts"] == {"app": "hugoai.smldev.net", "api": "hugoai.smldev.net", "otlp": "hugoai.smldev.net"}, doc["edge"]
assert doc["edge"]["securityPolicyName"] == "hugo-dev-edge-armor", doc["edge"]
PY

  bash "${ROOT}/scripts/cloud/values.sh" --env dev --release "${work}/release.json" \
    --tf-outputs "${work}/tf.json" --chart "${ROOT}/deploy/helm/hugo" \
    --site-domain hugo.example.org --out "${work}/v-rename.yaml" --no-validate >/dev/null
  python3 - "${work}/v-rename.yaml" <<'PY'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
assert doc["global"]["siteDomain"] == "hugo.example.org", doc["global"]
assert doc["edge"]["hosts"] == {"app": "hugo.example.org", "api": "hugo.example.org", "otlp": "hugo.example.org"}, doc["edge"]
PY

  local rc=0 bad_err=""
  bad_err="$(bash "${ROOT}/scripts/cloud/values.sh" --env dev --release "${work}/release.json" \
    --tf-outputs "${work}/tf.json" --chart "${ROOT}/deploy/helm/hugo" \
    --site-domain 'Not A Host' --out "${work}/v-bad.yaml" --no-validate 2>&1)" || rc=$?
  [ "$rc" -eq 2 ] || fail "values.sh invalid --site-domain expected exit 2, got $rc"
  assert_contains "$bad_err" "invalid --site-domain" "values.sh exit 2 must come from hostname validation"
}

test_AC5_edge_ip_workflow_contract() {
  python3 - "$WORKFLOW" <<'PY'
import re, sys, yaml
path = sys.argv[1]
text = open(path, encoding="utf-8").read()
doc = yaml.safe_load(text)
on = doc.get("on", doc.get(True))
assert set(on) == {"workflow_dispatch", "pull_request"}, on
inputs = on["workflow_dispatch"]["inputs"]
assert inputs["env"]["default"] == "dev", inputs
assert inputs["site_domain"]["default"] == "hugoai.smldev.net", inputs
assert "operator_email" in inputs, inputs
pr = on["pull_request"]
assert pr["types"] == ["opened", "synchronize", "reopened", "ready_for_review"], pr
assert pr["paths"] == [".github/workflows/edge-ip.yml", "scripts/cloud/provision-edge-ip.sh"], pr
assert doc["permissions"] == {"contents": "read"}, doc["permissions"]
assert doc["concurrency"]["group"] == "edge-ip-${{ inputs.env || 'dev' }}", doc["concurrency"]
job = doc["jobs"]["reserve"]
assert job["if"] == "github.event_name != 'pull_request' || github.event.pull_request.draft == false", job
assert job["runs-on"] == "ubuntu-slim", job["runs-on"]
steps = job["steps"]
auth = [s for s in steps if str(s.get("uses", "")).startswith("google-github-actions/auth@")]
assert auth and auth[0]["uses"] == "google-github-actions/auth@v2", auth
assert auth[0]["with"] == {"credentials_json": "${{ secrets.GCP_SA }}"}, auth
assert any(str(s.get("uses", "")).startswith("google-github-actions/setup-gcloud@") for s in steps)
run_steps = [s for s in steps if "run" in s]
for s in run_steps:
    assert not re.search(r"\$\{\{\s*(inputs|github\.event|secrets)\.", s["run"]), f"interpolated expression in run: {s['run']}"
final = run_steps[-1]
assert final["run"].strip() == "bash scripts/cloud/provision-edge-ip.sh", final
assert final["env"]["SITE_DOMAIN"] == "${{ inputs.site_domain || 'hugoai.smldev.net' }}", final
assert final["env"]["ENV"] == "${{ inputs.env || 'dev' }}", final
assert final["env"]["OPERATOR_EMAIL"] == "${{ inputs.operator_email || '' }}", final
assert "make deploy" not in text, "edge-ip.yml must never deploy"
PY
}

run_test() {
  local name="$1" rc=0
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    printf 'FAIL %s\n' "$name"
    FAIL=$((FAIL + 1))
  fi
}

run_test test_AC1_provision_reserves_ip_prints_a_record_idempotently_without_secrets
run_test test_AC2_invalid_inputs_exit_2_before_gcloud
run_test test_AC3_site_domain_precedence_and_edge_ip_adoption
run_test test_AC4_set_domain_make_targets_and_values
run_test test_AC5_edge_ip_workflow_contract

if [ "$FAIL" -ne 0 ]; then
  echo "FAILED (${PASS} passed, ${FAIL} failed)"
  exit 1
fi
echo "ALL PASSED (${PASS} tests)"
