#!/usr/bin/env bash
# Acceptance tests for CR-019 (configurable site domain, edge static IP, turnkey edge-ip workflow):
#   - AC1: scripts/cloud/provision-edge-ip.sh enables the APIs, reserves hugo-<env>-edge-ip, ensures
#          the bootstrap operator config and Google OIDC client secret container, prints the public
#          IPv4 address and the one DNS A record (stdout and $GITHUB_STEP_SUMMARY), is idempotent,
#          and never prints a secret value.
#   - AC2: Invalid env, project, site domain, operator e-mail and TTL exit 2 before any gcloud call.
#   - AC3: scripts/cloud/site_domain.sh resolves SITE_DOMAIN > TF_VAR_site_domain > state output >
#          default and rejects invalid hostnames; scripts/cloud/adopt-edge.sh imports a pre-reserved
#          address only when it exists and is not yet in state.
#   - AC4: scripts/deploy/set-domain.sh runs cloud-up with the new SITE_DOMAIN, prints the A record and
#          the OAuth client URIs; `make help` lists cloud-ip and set-domain; `make cloud-ip` dry-runs;
#          values.sh rejects an invalid --site-domain (tests/infra/resolve_test.sh AC1 covers deploy.sh
#          rendering global.siteDomain and refusing a domain that differs from Terraform's).
#   - AC5: .github/workflows/edge-ip.yml is workflow_dispatch only on ubuntu-slim, authenticates with
#          secrets.GCP_SA via google-github-actions/auth@v2, and passes inputs through env, never `run`.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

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
printf '%s\n' "$*" >>"${st}/calls.log"
case "$1 $2" in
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
  mkdir -p "${work}/state"
  make_fake_gcloud "${work}/bin"
  export FAKE_GCLOUD_STATE="${work}/state"
  printf 'GOCSPX-super-secret-client-value' >"${work}/state/version-hugo-dev-google-oidc-client-secret"
  touch "${work}/state/secret-hugo-dev-google-oidc-client-secret"

  local out summary="${work}/summary.md"
  out="$(GITHUB_STEP_SUMMARY="$summary" bash "$PROVISION" --project hugo-517401 --env dev \
    --site-domain hugoai.smldev.net --operator-email Owner@Acme.test --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "EDGE_IP=34.120.10.20" "edge IP line"
  assert_contains "$out" "DNS_RECORD=A hugoai.smldev.net 34.120.10.20 300" "DNS record line"
  assert_contains "$out" "hugoai.smldev.net.  300  IN  A  34.120.10.20" "zone-file record"
  assert_not_contains "$out" "GOCSPX-super-secret-client-value" "stdout secret leak"
  assert_not_contains "$out" "owner@acme.test" "stdout e-mail"

  local calls
  calls="$(cat "${work}/state/calls.log")"
  assert_contains "$calls" "services enable compute.googleapis.com secretmanager.googleapis.com --project=hugo-517401" "API enable"
  assert_contains "$calls" "compute addresses create hugo-dev-edge-ip --global --ip-version=IPV4" "address create"
  assert_contains "$calls" "secrets create hugo-dev-bootstrap-operator --replication-policy=automatic" "bootstrap secret create"

  python3 - "${work}/state/version-hugo-dev-bootstrap-operator" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["site_domain"] == "hugoai.smldev.net", doc
assert doc["edge_ip"] == "34.120.10.20", doc
assert doc["edge_ip_name"] == "hugo-dev-edge-ip", doc
assert doc["oidc_redirect_uri"] == "https://hugoai.smldev.net/api/v1/auth/sso/callback", doc
assert doc["oidc_javascript_origin"] == "https://hugoai.smldev.net", doc
assert doc["bootstrap_operator_email"] == "owner@acme.test", doc
assert doc["sign_in"] == "ssokit-oidc", doc
assert not any("password" in k for k in doc), doc
PY

  local sum
  sum="$(cat "$summary")"
  assert_contains "$sum" '| `A` | `hugoai.smldev.net` | `34.120.10.20` | `300` |' "summary A-record row"
  assert_contains "$sum" "gcloud secrets versions add hugo-dev-google-oidc-client-secret --data-file=- --project=hugo-517401" "summary secret add command"
  assert_contains "$sum" "(\`hugo-dev-google-oidc-client-secret\`): set" "summary OIDC secret state"
  assert_not_contains "$sum" "GOCSPX-super-secret-client-value" "summary secret leak"

  # Second run: nothing is created, enabled or re-versioned.
  : >"${work}/state/calls.log"
  out="$(bash "$PROVISION" --project hugo-517401 --env dev --site-domain hugoai.smldev.net \
    --operator-email owner@acme.test --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "exists: hugo-dev-edge-ip = 34.120.10.20" "idempotent address"
  assert_contains "$out" "exists: hugo-dev-bootstrap-operator latest version is current" "idempotent bootstrap config"
  calls="$(cat "${work}/state/calls.log")"
  for verb in "services enable" "addresses create" "secrets create" "versions add"; do
    assert_not_contains "$calls" "$verb" "second run must not call '$verb'"
  done
  [ "$(wc -l <"${work}/state/adds.log")" -eq 1 ] || fail "bootstrap config versioned more than once"

  # A new domain adds exactly one bootstrap config version and keeps the same address.
  out="$(bash "$PROVISION" --project hugo-517401 --env dev --site-domain hugo.example.org \
    --operator-email owner@acme.test --gcloud-bin "${work}/bin/gcloud" 2>&1)"
  assert_contains "$out" "DNS_RECORD=A hugo.example.org 34.120.10.20 300" "renamed domain keeps IP"
  [ "$(wc -l <"${work}/state/adds.log")" -eq 2 ] || fail "domain change did not version bootstrap config"

  # gcloud stderr is scrubbed of e-mail addresses on failure.
  local fail_bin="${work}/failbin"
  mkdir -p "$fail_bin"
  printf '#!/usr/bin/env bash\ncase "$1 $2" in "services list") exit 0;; "services enable") echo "PERMISSION_DENIED for operator@example.com" >&2; exit 1;; *) exit 1;; esac\n' >"${fail_bin}/gcloud"
  chmod +x "${fail_bin}/gcloud"
  local rc=0
  out="$(bash "$PROVISION" --project hugo-517401 --gcloud-bin "${fail_bin}/gcloud" 2>&1)" || rc=$?
  [ "$rc" -eq 1 ] || fail "gcloud failure should exit 1, got $rc"
  assert_contains "$out" "PERMISSION_DENIED for [REDACTED_EMAIL]" "scrubbed stderr"
  unset FAKE_GCLOUD_STATE
}

test_AC2_invalid_inputs_exit_2_before_gcloud() {
  local work="${TMPDIR_BASE}/ac2"
  mkdir -p "${work}/state"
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
    bash "$PROVISION" $args --gcloud-bin "${work}/bin/gcloud" >/dev/null 2>&1 || rc=$?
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
  mkdir -p "${work}/bin"
  cat >"${work}/bin/make" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"${work}/make.log"
EOF
  chmod +x "${work}/bin/make"

  local out
  out="$(TF_ENVS_DIR="${work}/envs" bash "$SET_DOMAIN" --env dev --site-domain hugo.example.org \
    --project hugo-517401 --make-bin "${work}/bin/make" --dry-run 2>&1)"
  assert_contains "$out" "site domain: <unset> -> hugo.example.org" "domain transition line"
  assert_contains "$out" "cloud-up ENV=dev PROJECT=hugo-517401 REL=latest SITE_DOMAIN=hugo.example.org SKIP_SEED=1 SKIP_READY=1" "cloud-up invocation"
  assert_contains "$out" "dry-run: gcloud compute addresses create hugo-dev-edge-ip --global --ip-version=IPV4" "IP reservation step"
  assert_contains "$out" "redirect URI https://hugo.example.org/api/v1/auth/sso/callback" "OAuth redirect hint"
  assert_contains "$out" "after DNS propagates run: make ready ENV=dev" "readiness hint"

  local help
  help="$(make -C "$ROOT" --no-print-directory help 2>&1)"
  assert_contains "$help" "cloud-ip" "make help lists cloud-ip"
  assert_contains "$help" "set-domain" "make help lists set-domain"
  assert_not_contains "$help" "warning: overriding" "make help override warnings"

  local dry
  dry="$(make -C "$ROOT" --no-print-directory cloud-ip ENV=dev PROJECT=hugo-517401 SITE_DOMAIN=hugo.example.org DRY_RUN=1 2>&1)"
  assert_contains "$dry" "DNS_RECORD=A hugo.example.org <reserved-ip> 300" "make cloud-ip dry run"

  # values.sh: --site-domain sets global.siteDomain and collapses hosts onto it.
  python3 - "${work}/tf.json" <<'PY'
import json, sys
json.dump({
    "project_id": {"value": "hugo-517401"},
    "site_domain": {"value": "hugoai.smldev.net"},
    "edge_hosts": {"value": {"app": "hugoai.smldev.net", "api": "hugoai.smldev.net", "otlp": "hugoai.smldev.net"}},
    "edge_security_policy_name": {"value": "hugo-dev-edge-armor"},
}, open(sys.argv[1], "w", encoding="utf-8"))
PY
  local rc=0
  bash "${ROOT}/scripts/cloud/values.sh" --env dev --release /dev/null --tf-outputs "${work}/tf.json" \
    --site-domain 'Not A Host' --out "${work}/v.yaml" >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || fail "values.sh invalid --site-domain expected exit 2, got $rc"
}

test_AC5_edge_ip_workflow_contract() {
  python3 - "$WORKFLOW" <<'PY'
import re, sys, yaml
path = sys.argv[1]
text = open(path, encoding="utf-8").read()
doc = yaml.safe_load(text)
on = doc.get("on", doc.get(True))
assert set(on) == {"workflow_dispatch"}, on
inputs = on["workflow_dispatch"]["inputs"]
assert inputs["env"]["default"] == "dev", inputs
assert inputs["site_domain"]["default"] == "hugoai.smldev.net", inputs
assert doc["permissions"] == {"contents": "read"}, doc["permissions"]
job = doc["jobs"]["reserve"]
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
assert final["env"]["SITE_DOMAIN"] == "${{ inputs.site_domain }}", final
assert final["env"]["ENV"] == "${{ inputs.env }}", final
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
