#!/usr/bin/env bash
# Acceptance tests for INF-SECRETS:
#   - AC1: Given an empty project, when `scripts/secrets/bootstrap.sh ENV=dev` runs twice,
#          then the second run creates 0 versions (plus local idempotency & 0600 permissions).
#   - AC2: Given a `provided` secret is missing, when it runs, then it exits 2 naming the key
#          and the command to set it, and prints no secret value.
#   - AC3: Manifest covers every secret key in docs/spec/CONFIG-KEYS.md, .gitignore ignores
#          config/local.env, and generators produce valid random32, ed25519, and rsa-jwk values.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
unset ENV PROJECT GCP_PROJECT GOOGLE_CLOUD_PROJECT IMPERSONATE_SA HUGO_IMPERSONATE_SA
unset DATABASE_URL REDIS_URL FLY_API_TOKEN E2B_API_KEY APNS_KEY FCM_CREDENTIALS WEBPUSH_VAPID_PRIVATE HUGO_GOOGLE_OIDC_CLIENT_SECRET

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BOOTSTRAP="${ROOT}/scripts/secrets/bootstrap.sh"
MANIFEST="${ROOT}/scripts/secrets/manifest.yaml"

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
  mkdir -p "$bin_dir" "$state_dir/secrets" "$state_dir/versions"
  touch "$log_file"

  cat > "${bin_dir}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE="${FAKE_GCLOUD_STATE:?}"
LOG="${FAKE_GCLOUD_LOG:?}"
DEFAULT_PROJECT="${FAKE_GCLOUD_PROJECT:-demo-proj}"

# Log argv (never stdin) so tests can assert secret values never appear in argv.
printf '%s\n' "$*" >> "$LOG"

# Strip leading global flags such as --impersonate-service-account=...
ARGS=()
IMPERSONATE=""
for arg in "$@"; do
  case "$arg" in
    --impersonate-service-account=*)
      IMPERSONATE="${arg#--impersonate-service-account=}"
      ;;
    *)
      ARGS+=("$arg")
      ;;
  esac
done

set -- "${ARGS[@]}"

case "${1:-}" in
  config)
    if [ "${2:-}" = "get-value" ] && [ "${3:-}" = "project" ]; then
      printf '%s\n' "$DEFAULT_PROJECT"
      exit 0
    fi
    ;;

  secrets)
    sub="${2:-}"
    shift 2
    case "$sub" in
      describe)
        secret_id="${1:-}"
        if [ ! -f "$STATE/secrets/$secret_id" ]; then
          echo "ERROR: (gcloud.secrets.describe) NOT_FOUND: Secret [$secret_id] not found." >&2
          exit 1
        fi
        printf 'name: projects/%s/secrets/%s\n' "$DEFAULT_PROJECT" "$secret_id"
        exit 0
        ;;

      create)
        secret_id="${1:-}"
        if [ -f "$STATE/secrets/$secret_id" ]; then
          echo "ERROR: (gcloud.secrets.create) ALREADY_EXISTS: Secret [$secret_id] already exists." >&2
          exit 1
        fi
        touch "$STATE/secrets/$secret_id"
        mkdir -p "$STATE/versions/$secret_id"
        printf 'Created secret [%s].\n' "$secret_id"
        exit 0
        ;;

      versions)
        vsub="${1:-}"
        shift
        case "$vsub" in
          list)
            secret_id="${1:-}"
            if [ ! -d "$STATE/versions/$secret_id" ]; then
              exit 0
            fi
            for f in "$STATE/versions/$secret_id/"*.val; do
              [ -e "$f" ] || continue
              printf 'projects/%s/secrets/%s/versions/%s\n' "$DEFAULT_PROJECT" "$secret_id" "$(basename "$f" .val)"
              exit 0
            done
            exit 0
            ;;

          add)
            secret_id="${1:-}"
            shift
            data_file=""
            while [ $# -gt 0 ]; do
              case "$1" in
                --data-file=*) data_file="${1#--data-file=}"; shift ;;
                --data-file) data_file="$2"; shift 2 ;;
                *) shift ;;
              esac
            done
            if [ "$data_file" != "-" ]; then
              echo "ERROR: fake gcloud requires --data-file=- to prevent argv secret leaks" >&2
              exit 97
            fi
            if [ ! -f "$STATE/secrets/$secret_id" ]; then
              echo "ERROR: secret shell missing for $secret_id" >&2
              exit 1
            fi
            count="$(find "$STATE/versions/$secret_id" -maxdepth 1 -name '*.val' | wc -l | tr -d '[:space:]')"
            next=$((count + 1))
            cat > "$STATE/versions/$secret_id/${next}.val"
            chmod 600 "$STATE/versions/$secret_id/${next}.val"
            printf 'Created version [%d] of the secret [%s].\n' "$next" "$secret_id"
            exit 0
            ;;
        esac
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
  (
    set -euo pipefail
    unset ENV PROJECT GCP_PROJECT GOOGLE_CLOUD_PROJECT IMPERSONATE_SA HUGO_IMPERSONATE_SA
    unset DATABASE_URL REDIS_URL FLY_API_TOKEN E2B_API_KEY APNS_KEY FCM_CREDENTIALS WEBPUSH_VAPID_PRIVATE HUGO_GOOGLE_OIDC_CLIENT_SECRET
    "$name"
  )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    FAIL=$((FAIL + 1))
  fi
}

# AC-1: Given an empty project, when `scripts/secrets/bootstrap.sh ENV=dev` runs twice,
# then the second run creates 0 versions. Also verifies local mode idempotency & 0600 mode.
test_AC1_cloud_empty_project_second_run_creates_zero_versions() {
  local work="${TMPDIR_BASE}/ac1"
  local fake_bin="${work}/bin" state="${work}/state" log="${work}/gcloud.log"
  make_fake_gcloud "$fake_bin" "$state" "$log"

  local backend_hcl="${work}/backend.hcl"
  cat > "$backend_hcl" <<'EOF'
bucket                      = "demo-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@demo-proj.iam.gserviceaccount.com"
EOF

  local db_secret="postgres://hugo:super-secret-db-pass-111@10.0.0.10:5432/hugo"
  local redis_secret="redis://:super-secret-redis-pass-222@10.0.0.11:6379/0"

  # Run 1 against an empty project using positional ENV=dev argument (per AC-1).
  local out1
  out1="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    DATABASE_URL="$db_secret" REDIS_URL="$redis_secret" \
    bash "$BOOTSTRAP" ENV=dev BACKEND_HCL="$backend_hcl" 2>&1)"

  assert_contains "$out1" "created: SESSION_SIGNING_KEY (hugo-session-signing-key)" "run1 output"
  assert_contains "$out1" "created: BIFROST_ADMIN_KEY (hugo-bifrost-admin-key)" "run1 output"
  assert_contains "$out1" "created: BILLING_WEBHOOK_SECRET (hugo-billing-webhook-secret)" "run1 output"
  assert_contains "$out1" "created: MAIL_INBOUND_SECRET (hugo-mail-inbound-secret)" "run1 output"
  assert_contains "$out1" "optional-unset: HUGO_GOOGLE_OIDC_CLIENT_SECRET (hugo-google-oidc-client-secret)" "run1 output"
  assert_contains "$out1" "created: DATABASE_URL (hugo-database-url)" "run1 output"
  assert_contains "$out1" "created: REDIS_URL (hugo-redis-url)" "run1 output"
  assert_contains "$out1" "created=6 existing=0" "run1 summary"

  # Confirm impersonation SA from backend.hcl was used and no secret appeared in gcloud argv or output.
  local log1
  log1="$(cat "$log")"
  assert_contains "$log1" "--impersonate-service-account=hugo-installer@demo-proj.iam.gserviceaccount.com" "run1 gcloud log"
  assert_not_contains "$out1" "$db_secret" "run1 output"
  assert_not_contains "$out1" "$redis_secret" "run1 output"
  assert_not_contains "$log1" "$db_secret" "run1 gcloud argv"
  assert_not_contains "$log1" "$redis_secret" "run1 gcloud argv"

  # Verify no generated secret payload leaked to stdout/stderr or gcloud argv.
  local f secret_val
  for f in "$state/versions/"*/*.val; do
    secret_val="$(cat "$f")"
    [ -n "$secret_val" ] || fail "empty secret payload stored in $f"
    assert_not_contains "$out1" "$secret_val" "run1 output (generated secret leak)"
    assert_not_contains "$log1" "$secret_val" "run1 gcloud argv (generated secret leak)"
  done

  local run1_adds
  run1_adds="$(grep -c 'secrets versions add ' "$log" || true)"
  assert_eq "$run1_adds" "6" "run1 versions added"

  # Verify SESSION_SIGNING_KEY in cloud Secret Manager is a 64-char lowercase hex Ed25519 seed.
  local cloud_signing_key
  cloud_signing_key="$(cat "$state/versions/hugo-session-signing-key/1.val")"
  if [[ ! "$cloud_signing_key" =~ ^[0-9a-f]{64}$ ]]; then
    fail "cloud SESSION_SIGNING_KEY must match ^[0-9a-f]{64}$ (32-byte Ed25519 seed)"
  fi

  # Run 2 against the same project (even with DATABASE_URL/REDIS_URL unset in caller env):
  # must create 0 versions and 0 secret shells.
  : > "$log"
  local out2
  out2="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    bash "$BOOTSTRAP" ENV=dev BACKEND_HCL="$backend_hcl" 2>&1)"

  assert_contains "$out2" "exists: SESSION_SIGNING_KEY (hugo-session-signing-key)" "run2 output"
  assert_contains "$out2" "exists: DATABASE_URL (hugo-database-url)" "run2 output"
  assert_contains "$out2" "exists: REDIS_URL (hugo-redis-url)" "run2 output"
  assert_contains "$out2" "created=0 existing=6" "run2 summary"

  local run2_adds run2_creates
  run2_adds="$(grep -c 'secrets versions add ' "$log" || true)"
  run2_creates="$(grep -c 'secrets create ' "$log" || true)"
  assert_eq "$run2_adds" "0" "run2 versions added"
  assert_eq "$run2_creates" "0" "run2 secrets created"

  # Also verify local mode (ENV=local): generates missing keys to config/local.env (0600) idempotently.
  local local_env="${work}/config/local.env"
  local loc_out1
  loc_out1="$(bash "$BOOTSTRAP" ENV=local LOCAL_ENV_FILE="$local_env" 2>&1)"
  [ -f "$local_env" ] || fail "local mode did not create ${local_env}"
  assert_contains "$loc_out1" "env=local created=6 existing=0" "local run1 summary"

  local perms
  perms="$(stat -c '%a' "$local_env")"
  assert_eq "$perms" "600" "local.env permissions"
  if grep -Eq '^[[:space:]]*[^#[:space:]][^#]*__GENERATE_HEX32__' "$local_env"; then
    fail "local.env still contains unreplaced __GENERATE_HEX32__ placeholder"
  fi

  # Verify no local secret value leaked in output, and SESSION_SIGNING_KEY is 64-char lowercase hex.
  local key val
  for key in KMS_KEY_DATA KMS_KEY_TOKENS SESSION_SIGNING_KEY BIFROST_ADMIN_KEY BILLING_WEBHOOK_SECRET MAIL_INBOUND_SECRET; do
    val="$(awk -F= -v k="$key" '$1 == k {sub(/^[^=]*=/, ""); print; exit}' "$local_env")"
    [ -n "$val" ] || fail "missing generated local secret for ${key}"
    if [[ ! "$val" =~ ^[0-9a-f]{64}$ ]]; then
      fail "local ${key} must match ^[0-9a-f]{64}$"
    fi
    assert_not_contains "$loc_out1" "$val" "local run1 output (${key} leak)"
  done

  # Second local run must be 100% idempotent (byte-for-byte identical file).
  local sha_before sha_after loc_out2
  sha_before="$(sha256sum "$local_env" | awk '{print $1}')"
  loc_out2="$(ENV=local bash "$BOOTSTRAP" LOCAL_ENV_FILE="$local_env" 2>&1)"
  sha_after="$(sha256sum "$local_env" | awk '{print $1}')"
  assert_eq "$sha_after" "$sha_before" "local.env idempotent sha256"
  assert_contains "$loc_out2" "env=local created=0 existing=6" "local run2 summary"

  # Verify operator-supplied vendor secret HUGO_GOOGLE_OIDC_CLIENT_SECRET is written verbatim
  # via stdin in cloud mode without fabricating a random value or leaking it.
  local op_work="${work}/google-provided"
  local op_bin="${op_work}/bin" op_state="${op_work}/state" op_log="${op_work}/gcloud.log"
  make_fake_gcloud "$op_bin" "$op_state" "$op_log"
  local op_google_secret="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ret-999"
  local op_out
  op_out="$(PATH="${op_bin}:$PATH" FAKE_GCLOUD_STATE="$op_state" FAKE_GCLOUD_LOG="$op_log" \
    DATABASE_URL="$db_secret" REDIS_URL="$redis_secret" \
    HUGO_GOOGLE_OIDC_CLIENT_SECRET="$op_google_secret" \
    bash "$BOOTSTRAP" ENV=dev BACKEND_HCL="$backend_hcl" 2>&1)"
  assert_contains "$op_out" "created: HUGO_GOOGLE_OIDC_CLIENT_SECRET (hugo-google-oidc-client-secret)" "operator-supplied google secret"
  assert_eq "$(cat "$op_state/versions/hugo-google-oidc-client-secret/1.val")" "$op_google_secret" "stored operator google secret"
  assert_not_contains "$op_out" "$op_google_secret" "operator google secret output leak"
  assert_not_contains "$(cat "$op_log")" "$op_google_secret" "operator google secret argv leak"
}

# AC-2: Given a `provided` secret is missing, when it runs, then it exits 2 naming the key
# and the command to set it, and prints no secret value.
test_AC2_missing_provided_secret_exits_2_names_key_and_command_no_leak() {
  local work="${TMPDIR_BASE}/ac2"
  local fake_bin="${work}/bin" state="${work}/state" log="${work}/gcloud.log"
  make_fake_gcloud "$fake_bin" "$state" "$log"

  local redis_sentinel="redis://:top-secret-redis-sentinel-999@10.0.0.5:6379/0"
  local stdout_file="${work}/stdout" stderr_file="${work}/stderr"
  local rc=0

  # DATABASE_URL is missing; REDIS_URL is provided; generated secrets are also created.
  set +e
  PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    FAKE_GCLOUD_PROJECT="demo-proj" \
    REDIS_URL="$redis_sentinel" \
    bash "$BOOTSTRAP" ENV=dev >"$stdout_file" 2>"$stderr_file"
  rc=$?
  set -e

  assert_eq "$rc" "2" "exit code when provided secret DATABASE_URL is missing"

  local out err combined
  out="$(cat "$stdout_file")"
  err="$(cat "$stderr_file")"
  combined="${out}"$'\n'"${err}"

  assert_contains "$err" "DATABASE_URL" "AC2 stderr must name missing key"
  assert_contains "$err" "hugo-database-url" "AC2 stderr must name secret ID"
  assert_contains "$err" "gcloud secrets versions add hugo-database-url --project=demo-proj --data-file=-" "AC2 stderr must print exact command to set secret"
  assert_not_contains "$err" "REDIS_URL" "AC2 stderr must not report already-provided REDIS_URL as missing"
  assert_not_contains "$combined" "$redis_sentinel" "AC2 output must never leak provided secret value"

  # Verify zero generated secrets leaked to stdout or stderr either.
  local f secret_val
  for f in "$state/versions/"*/*.val; do
    secret_val="$(cat "$f")"
    [ -n "$secret_val" ] || continue
    assert_not_contains "$combined" "$secret_val" "AC2 output must never leak generated secret value"
  done

  # Verify --env=staging and ENV=prod also exit 2 naming missing staging/prod-required provided secrets.
  local env_strict strict_err strict_rc
  for env_strict in staging prod; do
    strict_err=""
    strict_rc=0
    set +e
    strict_err="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
      FAKE_GCLOUD_PROJECT="demo-proj" \
      DATABASE_URL="postgres://${env_strict}-secret-777@db/hugo" \
      REDIS_URL="$redis_sentinel" \
      bash "$BOOTSTRAP" --env="$env_strict" 2>&1)"
    strict_rc=$?
    set -e
    assert_eq "$strict_rc" "2" "--env=${env_strict} exit code with missing provided secrets"
    assert_contains "$strict_err" "APNS_KEY" "${env_strict} stderr names APNS_KEY"
    assert_contains "$strict_err" "FLY_API_TOKEN" "${env_strict} stderr names FLY_API_TOKEN"
    assert_contains "$strict_err" "gcloud secrets versions add hugo-apns-key --project=demo-proj --data-file=-" "${env_strict} stderr command"
    assert_not_contains "$strict_err" "${env_strict}-secret-777" "${env_strict} output must not leak DATABASE_URL"
    assert_not_contains "$strict_err" "$redis_sentinel" "${env_strict} output must not leak REDIS_URL"
  done
}

# AC-3: Manifest completeness against docs/spec/CONFIG-KEYS.md, .gitignore hygiene,
# and cryptographic validation of all generators (random32, ed25519, rsa-jwk).
test_AC3_manifest_completeness_and_generator_formats() {
  local work="${TMPDIR_BASE}/ac3"
  mkdir -p "$work"

  # 1. Verify .gitignore ignores /config/local.env and /.local/.
  assert_contains "$(cat "${ROOT}/.gitignore")" "/config/local.env" ".gitignore"
  assert_contains "$(cat "${ROOT}/.gitignore")" "/.local/" ".gitignore"

  # 2. Verify every secret key from docs/spec/CONFIG-KEYS.md is in scripts/secrets/manifest.yaml.
  python3 - "$MANIFEST" <<'PY'
import sys, yaml

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    doc = yaml.safe_load(fh)

expected_keys = {
    "DATABASE_URL",
    "REDIS_URL",
    "KMS_KEY_DATA",
    "KMS_KEY_TOKENS",
    "SESSION_SIGNING_KEY",
    "BIFROST_ADMIN_KEY",
    "BILLING_WEBHOOK_SECRET",
    "MAIL_INBOUND_SECRET",
    "HUGO_GOOGLE_OIDC_CLIENT_SECRET",
    "HUGO_BOX_TOKEN",
    "HUGO_COMPUTER_ID",
    "HUGO_COMPANION_LINK",
    "FLY_API_TOKEN",
    "E2B_API_KEY",
    "APNS_KEY",
    "FCM_CREDENTIALS",
    "WEBPUSH_VAPID_PRIVATE",
}

entries = doc.get("secrets", [])
got_keys = {e["key"] for e in entries}
missing = sorted(expected_keys - got_keys)
if missing:
    raise SystemExit(f"manifest.yaml missing CONFIG-KEYS.md secret keys: {missing}")

valid_gens = {"random32", "ed25519", "rsa-jwk", "provided"}
for e in entries:
    if e.get("generator") not in valid_gens:
        raise SystemExit(f"invalid generator for {e.get('key')}: {e.get('generator')}")
    if not e.get("env_var") or not e.get("secret_id") or not e.get("consumers"):
        raise SystemExit(f"incomplete manifest entry: {e}")
PY

  # 3. Exercise all 3 active generators (random32, ed25519, rsa-jwk) and validate formats cryptographically.
  local custom_manifest="${work}/generators.yaml"
  cat > "$custom_manifest" <<'EOF'
version: 1
secrets:
  - key: TEST_HEX32
    env_var: TEST_HEX32
    secret_id: hugo-test-hex32
    generator: random32
    envs: [local, dev]
    required_in: [local, dev]
    consumers: [hugo-cloud-api]
  - key: TEST_ED25519
    env_var: TEST_ED25519
    secret_id: hugo-test-ed25519
    generator: ed25519
    envs: [local, dev]
    required_in: [local, dev]
    consumers: [hugo-cloud-api]
  - key: TEST_RSA_JWK
    env_var: TEST_RSA_JWK
    secret_id: hugo-test-rsa-jwk
    generator: rsa-jwk
    envs: [local, dev]
    required_in: [local, dev]
    consumers: [hugo-cloud-api]
EOF

  local fake_bin="${work}/bin" state="${work}/state" log="${work}/gcloud.log"
  make_fake_gcloud "$fake_bin" "$state" "$log"

  # Cloud mode generation of random32, ed25519, and rsa-jwk (using --env dev flag too).
  local cloud_out
  cloud_out="$(PATH="${fake_bin}:$PATH" FAKE_GCLOUD_STATE="$state" FAKE_GCLOUD_LOG="$log" \
    bash "$BOOTSTRAP" --env dev --project demo-proj --manifest "$custom_manifest" 2>&1)"
  assert_contains "$cloud_out" "created=3 existing=0" "generator cloud run"

  # Validate random32: 64 lowercase hex characters.
  local hex_val
  hex_val="$(cat "$state/versions/hugo-test-hex32/1.val")"
  if [[ ! "$hex_val" =~ ^[0-9a-f]{64}$ ]]; then
    fail "random32 value does not match ^[0-9a-f]{64}$"
  fi
  assert_not_contains "$cloud_out" "$hex_val" "cloud output must not leak random32"

  # Validate ed25519: 32-byte Ed25519 seed as 64 lowercase hex characters (ed25519.NewKeyFromSeed).
  local ed_val
  ed_val="$(cat "$state/versions/hugo-test-ed25519/1.val")"
  if [[ ! "$ed_val" =~ ^[0-9a-f]{64}$ ]]; then
    fail "ed25519 seed must match ^[0-9a-f]{64}$"
  fi
  assert_not_contains "$cloud_out" "$ed_val" "cloud output must not leak ed25519"

  # Validate rsa-jwk: compact RFC 7517 JSON with mathematically valid 2048-bit RSA CRT parameters.
  local jwk_val
  jwk_val="$(cat "$state/versions/hugo-test-rsa-jwk/1.val")"
  if [[ "$jwk_val" == *$'\n'* ]]; then
    fail "rsa-jwk secret must be single-line compact JSON"
  fi
  assert_not_contains "$cloud_out" "$jwk_val" "cloud output must not leak rsa-jwk"

  python3 - "$jwk_val" <<'PY'
import base64, json, math, sys

jwk = json.loads(sys.argv[1])
assert jwk["kty"] == "RSA", jwk
assert jwk["use"] == "sig", jwk
assert jwk["alg"] == "RS256", jwk
assert len(jwk["kid"]) >= 16, jwk

def dec_int(field):
    s = jwk[field]
    pad = "=" * ((4 - len(s) % 4) % 4)
    return int.from_bytes(base64.urlsafe_b64decode(s + pad), "big")

n, e, d, p, q, dp, dq, qi = (dec_int(k) for k in ("n", "e", "d", "p", "q", "dp", "dq", "qi"))
assert n.bit_length() == 2048, f"expected 2048-bit RSA key, got {n.bit_length()}"
assert p * q == n, "p*q != n"
lam = math.lcm(p - 1, q - 1)
assert (d * e) % lam == 1, "d*e != 1 mod lcm(p-1, q-1)"
assert dp == d % (p - 1), "dp mismatch"
assert dq == d % (q - 1), "dq mismatch"
assert (qi * q) % p == 1, "qi mismatch"
PY

  # Also verify local mode writes rsa-jwk cleanly into a shell-sourceable local.env file.
  local local_gen_env="${work}/gen.local.env"
  bash "$BOOTSTRAP" --env=local MANIFEST="$custom_manifest" LOCAL_ENV_FILE="$local_gen_env" LOCAL_ENV_EXAMPLE="/nonexistent" >/dev/null
  local sourced_kty
  sourced_kty="$(bash -c 'set -a; source "$1"; set +a; python3 -c "import json, os; print(json.loads(os.environ[\"TEST_RSA_JWK\"])[\"kty\"])"' _ "$local_gen_env")"
  assert_eq "$sourced_kty" "RSA" "sourced local.env TEST_RSA_JWK kty"

  # 4. Verify ci, qa, and uat environments provision all expected secrets idempotently,
  #    and invalid --env=bogus / ENV=bogus fail closed with exit 2 and 0 gcloud calls.
  local env_name
  for env_name in ci qa uat; do
    local ework="${work}/env-${env_name}"
    local ebin="${ework}/bin" estate="${ework}/state" elog="${ework}/gcloud.log"
    make_fake_gcloud "$ebin" "$estate" "$elog"

    local eout1
    eout1="$(PATH="${ebin}:$PATH" FAKE_GCLOUD_STATE="$estate" FAKE_GCLOUD_LOG="$elog" \
      FAKE_GCLOUD_PROJECT="demo-proj" \
      DATABASE_URL="postgres://${env_name}@db/hugo" \
      REDIS_URL="redis://${env_name}@redis:6379/0" \
      bash "$BOOTSTRAP" --env="$env_name" 2>&1)"
    assert_contains "$eout1" "env=${env_name} project=demo-proj created=6 existing=0" "--env=${env_name} run1"
    assert_contains "$eout1" "optional-unset: FLY_API_TOKEN" "--env=${env_name} optional provider secret"
    assert_contains "$eout1" "optional-unset: HUGO_GOOGLE_OIDC_CLIENT_SECRET" "--env=${env_name} optional google oidc secret"

    local eseed
    eseed="$(cat "$estate/versions/hugo-session-signing-key/1.val")"
    if [[ ! "$eseed" =~ ^[0-9a-f]{64}$ ]]; then
      fail "--env=${env_name} SESSION_SIGNING_KEY must match ^[0-9a-f]{64}$"
    fi

    : > "$elog"
    local eout2
    eout2="$(PATH="${ebin}:$PATH" FAKE_GCLOUD_STATE="$estate" FAKE_GCLOUD_LOG="$elog" \
      FAKE_GCLOUD_PROJECT="demo-proj" \
      bash "$BOOTSTRAP" --env="$env_name" 2>&1)"
    assert_contains "$eout2" "env=${env_name} project=demo-proj created=0 existing=6" "--env=${env_name} run2"
    assert_eq "$(grep -c 'secrets versions add ' "$elog" || true)" "0" "--env=${env_name} run2 versions added"
  done

  local bogus_work="${work}/bogus"
  local bbin="${bogus_work}/bin" bstate="${bogus_work}/state" blog="${bogus_work}/gcloud.log"
  make_fake_gcloud "$bbin" "$bstate" "$blog"

  local bogus_out="" bogus_rc=0
  set +e
  bogus_out="$(PATH="${bbin}:$PATH" FAKE_GCLOUD_STATE="$bstate" FAKE_GCLOUD_LOG="$blog" \
    bash "$BOOTSTRAP" --env=bogus 2>&1)"
  bogus_rc=$?
  set -e
  assert_eq "$bogus_rc" "2" "exit code for --env=bogus"
  assert_contains "$bogus_out" "unsupported ENV 'bogus'" "bogus env error message"
  assert_eq "$(wc -l < "$blog" | tr -d '[:space:]')" "0" "gcloud calls for --env=bogus"

  local bogus_pos_rc=0
  set +e
  PATH="${bbin}:$PATH" FAKE_GCLOUD_STATE="$bstate" FAKE_GCLOUD_LOG="$blog" \
    bash "$BOOTSTRAP" ENV=bogus >/dev/null 2>&1
  bogus_pos_rc=$?
  set -e
  assert_eq "$bogus_pos_rc" "2" "exit code for positional ENV=bogus"
  assert_eq "$(wc -l < "$blog" | tr -d '[:space:]')" "0" "gcloud calls for positional ENV=bogus"
}

run_test test_AC1_cloud_empty_project_second_run_creates_zero_versions
run_test test_AC2_missing_provided_secret_exits_2_names_key_and_command_no_leak
run_test test_AC3_manifest_completeness_and_generator_formats

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
