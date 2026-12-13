#!/usr/bin/env bash
# Offline verification tests for CR-026 fresh-deploy credentials, signup secret
# Helm optional secretKeyRef wiring, and data_secrets.sh bootstrap password auto-minting.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
cd "$REPO_ROOT"

PASS=0
FAIL=0

pass() {
  echo "PASS: $1"
  PASS=$((PASS + 1))
}

fail() {
  echo "FAIL: $1" >&2
  FAIL=$((FAIL + 1))
}

assert_contains() {
  local haystack="$1" needle="$2" label="$3"
  if grep -Fq -- "$needle" <<<"$haystack"; then
    pass "$label"
  else
    fail "$label (expected substring '$needle')"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="$3"
  if ! grep -Fq -- "$needle" <<<"$haystack"; then
    pass "$label"
  else
    fail "$label (unexpected substring '$needle')"
  fi
}

TMP="$(mktemp -d "${TMPDIR:-/tmp}/hugo-creds-test.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

# --- AC1: scripts/stack/creds.sh prints local login URL and default or overridden password ---
out_local="$(env -u HUGO_BASE_URL -u HUGO_SEED_PASSWORD bash scripts/stack/creds.sh --env-file /dev/null)"
assert_contains "$out_local" "https://hugo.localtest.me/login" "AC1: local creds default login URL"
assert_contains "$out_local" "HugoLocalDev!2026" "AC1: local creds default password"
assert_contains "$out_local" "owner@acme.test" "AC1: local creds lists owner persona"
assert_contains "$out_local" "platform-admin@hugo.test" "AC1: local creds lists platform-admin persona"

out_override="$(HUGO_BASE_URL="https://dev.localtest.me" HUGO_SEED_PASSWORD="MyOverridePass!2026" bash scripts/stack/creds.sh --env-file /dev/null)"
assert_contains "$out_override" "https://dev.localtest.me/login" "AC1: local creds honors HUGO_BASE_URL override"
assert_contains "$out_override" "MyOverridePass!2026" "AC1: local creds honors HUGO_SEED_PASSWORD override"

# --- AC2: scripts/cloud/creds.sh fetches GSM secret with fallback and never leaks on error ---
mkdir -p "$TMP/bin" "$TMP/tf-envs/dev"
cat > "$TMP/tf-envs/dev/backend.hcl" <<'EOF'
bucket                      = "demo-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@demo-proj.iam.gserviceaccount.com"
EOF

cat > "$TMP/bin/gcloud-mock" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
cmd="$*"
if [ -n "${MOCK_LOG:-}" ]; then
  printf 'ENV_IMP=%s ARGS=%s\n' "${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" "$cmd" >> "$MOCK_LOG"
fi
if [[ "$cmd" == *"config get-value account"* ]] || [[ "$cmd" == *"auth list"* ]]; then
  echo "${MOCK_ACTIVE_ACCOUNT:-hugo-installer@demo-proj.iam.gserviceaccount.com}"
  exit 0
fi
if [[ "$cmd" == *"secrets versions access latest"* ]]; then
  if [[ "$cmd" == *"--secret=hugo-bootstrap-admin-password"* ]]; then
    if [ "${MOCK_MODE:-primary}" = "primary" ]; then
      printf 'MintedBootstrapPass!9988\n'
      exit 0
    fi
    if [ "${MOCK_MODE:-primary}" = "placeholder_primary" ]; then
      printf '  __GENERATE__  \n'
      exit 0
    fi
    if [ "${MOCK_MODE:-primary}" = "perm_denied" ]; then
      echo "ERROR: (gcloud.secrets.versions.access) PERMISSION_DENIED: caller lacks secretmanager.versions.access" >&2
      exit 1
    fi
    if [ "${MOCK_MODE:-primary}" = "destroyed_primary" ]; then
      echo "ERROR: (gcloud.secrets.versions.access) FAILED_PRECONDITION: Secret Version [projects/123/secrets/hugo-bootstrap-admin-password/versions/1] is in DESTROYED state." >&2
      exit 1
    fi
  fi
  if [[ "$cmd" == *"--secret=projects/demo-proj/secrets/custom-admin"* ]]; then
    printf 'FullResourcePass!4455\n'
    exit 0
  fi
  if [[ "$cmd" == *"--secret=hugo-admin-password"* ]]; then
    if [ "${MOCK_MODE:-primary}" = "fallback" ] || [ "${MOCK_MODE:-primary}" = "placeholder_primary" ] || [ "${MOCK_MODE:-primary}" = "destroyed_primary" ]; then
      printf 'LegacyAdminPass!7766\n'
      exit 0
    fi
  fi
  echo "ERROR: NOT_FOUND for secret" >&2
  exit 1
fi
exit 0
EOF
chmod +x "$TMP/bin/gcloud-mock"

# Self-impersonation guard: when active gcloud account already matches target SA, omit --impersonate-service-account.
: > "$TMP/self-imp.log"
out_cloud_primary="$(MOCK_MODE=primary MOCK_ACTIVE_ACCOUNT="hugo-installer@demo-proj.iam.gserviceaccount.com" MOCK_LOG="$TMP/self-imp.log" \
  bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --gcloud-bin "$TMP/bin/gcloud-mock")"
assert_contains "$out_cloud_primary" "https://hugoai.smldev.net/login" "AC2: cloud creds prints login URL"
assert_contains "$out_cloud_primary" "admin@hugoai.smldev.net" "AC2: cloud creds prints bootstrap email"
assert_contains "$out_cloud_primary" "MintedBootstrapPass!9988" "AC2: cloud creds fetches hugo-bootstrap-admin-password"
assert_contains "$out_cloud_primary" "GSM Secret : hugo-bootstrap-admin-password" "AC2: cloud creds reports GSM secret id"
assert_not_contains "$(cat "$TMP/self-imp.log")" "--impersonate-service-account" "AC2: self-impersonation guard skips --impersonate-service-account when active account equals target SA"

out_cloud_fallback="$(MOCK_MODE=fallback bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --gcloud-bin "$TMP/bin/gcloud-mock")"
assert_contains "$out_cloud_fallback" "LegacyAdminPass!7766" "AC2: cloud creds falls back to hugo-admin-password"
assert_contains "$out_cloud_fallback" "GSM Secret : hugo-admin-password" "AC2: cloud creds reports fallback GSM secret id"

out_cloud_placeholder="$(MOCK_MODE=placeholder_primary bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --gcloud-bin "$TMP/bin/gcloud-mock")"
assert_contains "$out_cloud_placeholder" "LegacyAdminPass!7766" "AC2: cloud creds skips __GENERATE__ placeholder and falls back"
assert_contains "$out_cloud_placeholder" "GSM Secret : hugo-admin-password" "AC2: cloud creds reports fallback after placeholder"

# Explicit --project override must ignore foreign backend.hcl SA and foreign TF_DIR site_domain.
printf 'site_domain = "foreign.example.com"\n' > "$TMP/tf-envs/dev/terraform.tfvars"
: > "$TMP/foreign-proj.log"
out_foreign="$(MOCK_MODE=primary MOCK_ACTIVE_ACCOUNT="operator@example.com" MOCK_LOG="$TMP/foreign-proj.log" \
  bash scripts/cloud/creds.sh --env dev --project other-proj --tf-dir "$TMP/tf-envs/dev" --gcloud-bin "$TMP/bin/gcloud-mock")"
foreign_log="$(cat "$TMP/foreign-proj.log")"
assert_contains "$foreign_log" "--impersonate-service-account=hugo-installer@other-proj.iam.gserviceaccount.com" "AC2: explicit --project ignores foreign backend.hcl SA"
assert_not_contains "$foreign_log" "demo-proj" "AC2: explicit --project never impersonates foreign backend.hcl project SA"
assert_not_contains "$out_foreign" "foreign.example.com" "AC2: explicit --project does not read site_domain from foreign TF_DIR"

# PERMISSION_DENIED on primary secret fails immediately without being hidden by fallback NOT_FOUND.
rc=0
MOCK_MODE=perm_denied bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --gcloud-bin "$TMP/bin/gcloud-mock" >/dev/null 2>"$TMP/perm.err" || rc=$?
if [ "$rc" -eq 1 ]; then
  pass "AC2: cloud creds fails closed on primary PERMISSION_DENIED"
else
  fail "AC2: expected exit 1 on PERMISSION_DENIED, got $rc"
fi
assert_contains "$(cat "$TMP/perm.err")" "PERMISSION_DENIED" "AC2: primary PERMISSION_DENIED error is preserved and not hidden by fallback NOT_FOUND"

# FAILED_PRECONDITION (e.g. latest version DISABLED/DESTROYED) falls back cleanly to hugo-admin-password.
out_destroyed="$(MOCK_MODE=destroyed_primary bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --gcloud-bin "$TMP/bin/gcloud-mock")"
assert_contains "$out_destroyed" "LegacyAdminPass!7766" "AC2: FAILED_PRECONDITION on destroyed primary secret falls back to hugo-admin-password"
assert_contains "$out_destroyed" "GSM Secret : hugo-admin-password" "AC2: destroyed primary secret fallback reports hugo-admin-password"

# Full Secret Manager resource path with slashes in --secret-id works safely without path errors or traversal.
out_slash_sid="$(MOCK_MODE=primary bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --secret-id projects/demo-proj/secrets/custom-admin --gcloud-bin "$TMP/bin/gcloud-mock")"
assert_contains "$out_slash_sid" "FullResourcePass!4455" "AC2: --secret-id with slashes resolves cleanly without temp-path errors"

sentinel_file="$TMP/sentinel-untouched.txt"
printf 'keep-me' > "$sentinel_file"
rc=0
MOCK_MODE=missing bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --secret-id "../../sentinel-untouched" --gcloud-bin "$TMP/bin/gcloud-mock" >/dev/null 2>&1 || rc=$?
if [ "$(cat "$sentinel_file")" = "keep-me" ]; then
  pass "AC2: --secret-id traversal cannot touch files outside TMP_DIR"
else
  fail "AC2: sentinel file was modified by --secret-id"
fi

# Ambient CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT must be scrubbed under --no-impersonate.
: > "$TMP/no-imp.log"
CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="stale@foreign-proj.iam.gserviceaccount.com" \
  MOCK_MODE=primary MOCK_ACTIVE_ACCOUNT="operator@example.com" MOCK_LOG="$TMP/no-imp.log" \
  bash scripts/cloud/creds.sh --env dev --no-impersonate --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --gcloud-bin "$TMP/bin/gcloud-mock" >/dev/null
no_imp_log="$(cat "$TMP/no-imp.log")"
assert_contains "$no_imp_log" "ENV_IMP= ARGS=secrets versions access latest" "AC2: --no-impersonate scrubs ambient CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"
assert_not_contains "$no_imp_log" "--impersonate-service-account" "AC2: --no-impersonate passes no impersonation flag"

rc=0
MOCK_MODE=missing bash scripts/cloud/creds.sh --env dev --tf-dir "$TMP/tf-envs/dev" --site-domain hugoai.smldev.net --gcloud-bin "$TMP/bin/gcloud-mock" >/dev/null 2>"$TMP/missing.err" || rc=$?
if [ "$rc" -eq 1 ]; then
  pass "AC2: cloud creds fails closed when no enabled GSM version exists"
else
  fail "AC2: expected exit 1 when missing GSM version, got $rc"
fi

# --- AC3: data_secrets.sh auto-mints strong HUGO_BOOTSTRAP_ADMIN_PASSWORD in memory without printing it ---
cat > "$TMP/tf-outputs.json" <<'EOF'
{
  "project_id": {"value": "demo-proj"},
  "sql_private_ip": {"value": "10.0.0.5"},
  "sql_database_user": {"value": "hugo"},
  "sql_user_password": {"value": "pg-secret-pw"},
  "sql_database_name": {"value": "hugo"}
}
EOF

cat > "$TMP/fake-bootstrap.sh" <<EOF
#!/usr/bin/env bash
printf '%s' "\${HUGO_BOOTSTRAP_ADMIN_PASSWORD:-}" > "$TMP/captured-admin-pw"
exit 0
EOF
chmod +x "$TMP/fake-bootstrap.sh"

ds_out="$(env -u HUGO_BOOTSTRAP_ADMIN_PASSWORD -u DATABASE_URL -u REDIS_URL \
  bash scripts/deploy/data_secrets.sh \
    --tf-outputs "$TMP/tf-outputs.json" \
    --no-impersonate \
    --bootstrap "$TMP/fake-bootstrap.sh" \
    -- ENV=dev PROJECT=demo-proj 2>&1)"
captured_pw="$(cat "$TMP/captured-admin-pw")"
if [ "${#captured_pw}" -ge 20 ]; then
  pass "AC3: data_secrets.sh auto-minted >=20-char HUGO_BOOTSTRAP_ADMIN_PASSWORD"
else
  fail "AC3: expected auto-minted password length >= 20, got ${#captured_pw}"
fi
assert_not_contains "$ds_out" "$captured_pw" "AC3: data_secrets.sh never prints minted bootstrap password"
assert_contains "$ds_out" "generated HUGO_BOOTSTRAP_ADMIN_PASSWORD in memory" "AC3: data_secrets.sh logs non-secret generation notice"

# Caller-supplied HUGO_BOOTSTRAP_ADMIN_PASSWORD is preserved verbatim.
HUGO_BOOTSTRAP_ADMIN_PASSWORD="OperatorSuppliedPass!2026" \
  bash scripts/deploy/data_secrets.sh \
    --tf-outputs "$TMP/tf-outputs.json" \
    --no-impersonate \
    --bootstrap "$TMP/fake-bootstrap.sh" \
    -- ENV=dev PROJECT=demo-proj >/dev/null 2>&1
if [ "$(cat "$TMP/captured-admin-pw")" = "OperatorSuppliedPass!2026" ]; then
  pass "AC3: data_secrets.sh preserves explicit caller HUGO_BOOTSTRAP_ADMIN_PASSWORD"
else
  fail "AC3: caller-supplied password was overwritten"
fi

# --- AC4: Helm chart renders optional secretKeyRef for HUGO_SIGNUP_SECRET and HUGO_BOOTSTRAP_ADMIN_PASSWORD ---
if command -v helm >/dev/null 2>&1; then
  helm_out="$(helm template hugo deploy/helm/hugo \
    --set secrets.k8sSecretName=hugo-runtime-secrets \
    --show-only templates/core.yaml)"
  assert_contains "$helm_out" "name: HUGO_SIGNUP_SECRET" "AC4: Helm renders HUGO_SIGNUP_SECRET env on hugo-cloud-api"
  assert_contains "$helm_out" "name: HUGO_BOOTSTRAP_ADMIN_PASSWORD" "AC4: Helm renders HUGO_BOOTSTRAP_ADMIN_PASSWORD env on hugo-cloud-api"
  assert_contains "$helm_out" "optional: true" "AC4: Helm marks HUGO_SIGNUP_SECRET secretKeyRef optional: true so pods start cleanly when unset"
else
  echo "SKIP: helm not on PATH for AC4"
fi

echo "creds_test.sh: ${PASS} passed, ${FAIL} failed"
[ "$FAIL" -eq 0 ]
