#!/usr/bin/env bash
# Offline contract and integration tests for CR-021 turnkey GCP dev deploy:
#   AC1: make/cloud/tf.mk respects NO_IMPERSONATE=1 across tf-init, tf-plan, tf-apply, and kube.
#   AC2: scripts/cloud/dev-deploy.sh refuses ENV != dev and refuses TF_VAR_edge_manage_dns_zone=true.
#   AC3: scripts/cloud/dev-deploy.sh orchestrates phases (a)-(g) idempotently, rejects placeholder
#        digests, deploys with SKIP_PUBLIC_SMOKE=1, polls TLS PROVISIONING->ACTIVE, runs ready +
#        public HTTPS smoke, and invokes Playwright with HUGO_AUTH_MODE=dev-token without leaking
#        SESSION_SIGNING_KEY.
#   AC4: scripts/cloud/dev-deploy.sh reuses an already-indexed complete 7-image commit release.
#   AC5: .github/workflows/dev-deploy.yml enforces timeout, concurrency, safe triggers, pinned
#        dev variables, GCP_SA auth, and zero script injection.
#   AC6: scripts/deploy/deploy.sh dumps redacted hugo-cloud-migrate diagnostics strictly before
#        helm uninstall on a failed pre-install hook.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-dev-deploy-test.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

pass=0
fail=0

ok() {
  pass=$((pass + 1))
  printf 'PASS: %s\n' "$1"
}

bad() {
  fail=$((fail + 1))
  printf 'FAIL: %s\n' "$1" >&2
}

assert_eq() {
  local label="$1" got="$2" want="$3"
  if [ "$got" = "$want" ]; then
    ok "$label"
  else
    bad "$label (got='${got}' want='${want}')"
  fi
}

assert_contains() {
  local label="$1" file="$2" needle="$3"
  if grep -Fq -- "$needle" "$file"; then
    ok "$label"
  else
    bad "$label (missing '$needle' in $file)"
  fi
}

assert_not_contains() {
  local label="$1" file="$2" needle="$3"
  if grep -Fq -- "$needle" "$file"; then
    bad "$label (unexpectedly found '$needle' in $file)"
  else
    ok "$label"
  fi
}

# ---------------------------------------------------------------------------
# AC1: make/cloud/tf.mk NO_IMPERSONATE=1 across tf-init, tf-plan, tf-apply, kube
# ---------------------------------------------------------------------------
FAKE_BIN="${TMP_DIR}/bin"
mkdir -p "$FAKE_BIN"
TF_LOG="${TMP_DIR}/tf.log"
GCLOUD_LOG="${TMP_DIR}/gcloud.log"
: > "$TF_LOG"
: > "$GCLOUD_LOG"

cat > "${FAKE_BIN}/terraform" <<'EOF'
#!/usr/bin/env bash
printf 'IMP=%s ARGS=%s\n' "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-UNSET}" "$*" >> "${TEST_TF_LOG}"
if [ "${TEST_FORBID_IMPORT_FILE:-0}" = "1" ]; then
  for arg in "$@"; do
    case "$arg" in
      -chdir=*)
        d="${arg#-chdir=}"
        if [ -e "${d}/zz_adopt_cloudbuild_import.tf" ]; then
          echo "ERROR: stale zz_adopt_cloudbuild_import.tf was still present when terraform ran: $*" >&2
          exit 99
        fi
        ;;
    esac
  done
fi
for arg in "$@"; do
  if [ "$arg" = "output" ]; then
    printf '{"releases_bucket_name":{"value":"hugo-517401-dev-hugo-releases"},"edge_certificate_name":{"value":"hugo-dev-edge-cert-abc123"},"edge_public_ip":{"value":"34.160.60.200"},"vertex_bifrost_env":{"value":{"VERTEX_REGIONS":"us-central1","VERTEX_QUOTA_PROJECT_ID":"hugo-517401"}}}\n'
    exit 0
  fi
done
exit 0
EOF
chmod +x "${FAKE_BIN}/terraform"

cat > "${FAKE_BIN}/gcloud" <<'EOF'
#!/usr/bin/env bash
printf 'IMP=%s ARGS=%s\n' "${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-UNSET}" "$*" >> "${TEST_GCLOUD_LOG}"
exit 0
EOF
chmod +x "${FAKE_BIN}/gcloud"

FAKE_ENVS="${TMP_DIR}/envs"
mkdir -p "${FAKE_ENVS}/dev"
cat > "${FAKE_ENVS}/dev/backend.hcl" <<'EOF'
bucket                      = "hugo-517401-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@hugo-517401.iam.gserviceaccount.com"
EOF

TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" \
  HUGO_TF_SKIP_ADOPT=1 \
  GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="stale@example.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="stale@example.iam.gserviceaccount.com" \
  make --no-print-directory -C "$ROOT_DIR" tf-init \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 \
    TF_ENVS_DIR="$FAKE_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud"

assert_contains "AC1 tf-init unsets GOOGLE_IMPERSONATE_SERVICE_ACCOUNT" "$TF_LOG" "IMP=UNSET ARGS=-chdir=${FAKE_ENVS}/dev init"
assert_not_contains "AC1 tf-init omits impersonate_service_account backend-config" "$TF_LOG" "impersonate_service_account"

# Custom bucket/prefix in backend.hcl must be honored by tf-init when NO_IMPERSONATE=1 and PROJECT is omitted.
CUSTOM_ENVS="${TMP_DIR}/custom-envs"
mkdir -p "${CUSTOM_ENVS}/dev"
cat > "${CUSTOM_ENVS}/dev/backend.hcl" <<'EOF'
bucket                      = "custom-shared-tfstate"
prefix                      = "custom/prefix/dev"
impersonate_service_account = "hugo-installer@hugo-517401.iam.gserviceaccount.com"
EOF
: > "$TF_LOG"
TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" \
  HUGO_TF_SKIP_ADOPT=1 \
  make --no-print-directory -C "$ROOT_DIR" tf-init \
    ENV=dev REGION=us-central1 NO_IMPERSONATE=1 \
    TF_ENVS_DIR="$CUSTOM_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud"
assert_contains "AC1 tf-init parses custom bucket from backend.hcl under NO_IMPERSONATE=1" "$TF_LOG" "-backend-config=bucket=custom-shared-tfstate"
assert_contains "AC1 tf-init parses custom prefix from backend.hcl under NO_IMPERSONATE=1" "$TF_LOG" "-backend-config=prefix=custom/prefix/dev"
assert_not_contains "AC1 tf-init custom backend.hcl omits impersonate_service_account" "$TF_LOG" "impersonate_service_account"

: > "$TF_LOG"
TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" \
  HUGO_TF_SKIP_ADOPT=1 \
  make --no-print-directory -C "$ROOT_DIR" tf-apply \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 TF_AUTO_APPROVE=1 \
    TF_ENVS_DIR="$FAKE_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud"

assert_contains "AC1 tf-apply runs init + apply without impersonation" "$TF_LOG" "IMP=UNSET ARGS=-chdir=${FAKE_ENVS}/dev apply -input=false -auto-approve"
assert_not_contains "AC1 tf-apply omits impersonate_service_account" "$TF_LOG" "impersonate_service_account"

# Stale zz_adopt_cloudbuild_import.tf must be removed BEFORE terraform runs (and on EXIT)
# across tf-apply (HUGO_TF_SKIP_ADOPT=1), tf-apply (TF_PLAN_FILE=...), and tf-plan.
touch "${FAKE_ENVS}/dev/zz_adopt_cloudbuild_import.tf"
if TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" TEST_FORBID_IMPORT_FILE=1 \
  HUGO_TF_SKIP_ADOPT=1 \
  make --no-print-directory -C "$ROOT_DIR" tf-apply \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 TF_AUTO_APPROVE=1 \
    TF_ENVS_DIR="$FAKE_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud" \
  && [ ! -e "${FAKE_ENVS}/dev/zz_adopt_cloudbuild_import.tf" ]; then
  ok "AC1 tf-apply removes stale zz_adopt_cloudbuild_import.tf before terraform under HUGO_TF_SKIP_ADOPT=1"
else
  bad "AC1 tf-apply removes stale zz_adopt_cloudbuild_import.tf before terraform under HUGO_TF_SKIP_ADOPT=1"
fi

PLAN_STUB="${TMP_DIR}/dummy.tfplan"
: > "$PLAN_STUB"
touch "${FAKE_ENVS}/dev/zz_adopt_cloudbuild_import.tf"
if TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" TEST_FORBID_IMPORT_FILE=1 \
  make --no-print-directory -C "$ROOT_DIR" tf-apply \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 TF_PLAN_FILE="$PLAN_STUB" \
    TF_ENVS_DIR="$FAKE_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud" \
  && [ ! -e "${FAKE_ENVS}/dev/zz_adopt_cloudbuild_import.tf" ]; then
  ok "AC1 tf-apply removes stale zz_adopt_cloudbuild_import.tf before terraform under TF_PLAN_FILE"
else
  bad "AC1 tf-apply removes stale zz_adopt_cloudbuild_import.tf before terraform under TF_PLAN_FILE"
fi

touch "${FAKE_ENVS}/dev/zz_adopt_cloudbuild_import.tf"
if TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" TEST_FORBID_IMPORT_FILE=1 \
  HUGO_TF_SKIP_ADOPT=1 \
  make --no-print-directory -C "$ROOT_DIR" tf-plan \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 \
    TF_ENVS_DIR="$FAKE_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud" \
  && [ ! -e "${FAKE_ENVS}/dev/zz_adopt_cloudbuild_import.tf" ]; then
  ok "AC1 tf-plan removes stale zz_adopt_cloudbuild_import.tf before terraform under HUGO_TF_SKIP_ADOPT=1"
else
  bad "AC1 tf-plan removes stale zz_adopt_cloudbuild_import.tf before terraform under HUGO_TF_SKIP_ADOPT=1"
fi

: > "$GCLOUD_LOG"
TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" \
  make --no-print-directory -C "$ROOT_DIR" kube \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 \
    TF_ENVS_DIR="$FAKE_ENVS" GCLOUD_BIN="${FAKE_BIN}/gcloud"

assert_contains "AC1 kube calls get-credentials without impersonation" "$GCLOUD_LOG" "IMP=UNSET ARGS=container clusters get-credentials hugo-dev-gke --project hugo-517401 --region us-central1"
assert_not_contains "AC1 kube omits --impersonate-service-account" "$GCLOUD_LOG" "--impersonate-service-account"

# ---------------------------------------------------------------------------
# AC2: dev-deploy.sh guards ENV=dev and TF_VAR_edge_manage_dns_zone=false
# ---------------------------------------------------------------------------
set +e
bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" --env prod >/dev/null 2>&1
rc_prod=$?
TF_VAR_edge_manage_dns_zone=true bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" --env dev >/dev/null 2>&1
rc_dns=$?
set -e
assert_eq "AC2 dev-deploy.sh refuses ENV=prod" "$rc_prod" "2"
assert_eq "AC2 dev-deploy.sh refuses TF_VAR_edge_manage_dns_zone=true" "$rc_dns" "2"

# ---------------------------------------------------------------------------
# AC3: dev-deploy.sh full phase orchestration (a)-(g) with stubbed tools
# ---------------------------------------------------------------------------
STUB_BIN="${TMP_DIR}/stubs"
mkdir -p "$STUB_BIN"
CALL_LOG="${TMP_DIR}/calls.log"
TLS_COUNT_FILE="${TMP_DIR}/tls.count"
BUCKET_CREATED_FILE="${TMP_DIR}/tfstate.created"
INDEXED_DIR="${TMP_DIR}/gcs"
mkdir -p "$INDEXED_DIR"
: > "$CALL_LOG"
printf '0' > "$TLS_COUNT_FILE"

TEST_SECRET_VALUE="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
TEST_SECRETS_DIR="${TMP_DIR}/gsm"
mkdir -p "$TEST_SECRETS_DIR"
printf '%s' "$TEST_SECRET_VALUE" > "${TEST_SECRETS_DIR}/hugo-session-signing-key"
printf '%s' "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com" > "${TEST_SECRETS_DIR}/hugo-google-oidc-client-id"
printf '%s' "fake-google-client-secret-never-log" > "${TEST_SECRETS_DIR}/hugo-google-oidc-client-secret"

cat > "${STUB_BIN}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'GCLOUD %s\n' "$*" >> "${TEST_CALL_LOG}"
if [ "${1:-}" = "storage" ] && [ "${2:-}" = "buckets" ] && [ "${3:-}" = "describe" ]; then
  if [ -f "${TEST_BUCKET_CREATED_FILE}" ] || [[ "${4:-}" == *hugo-releases ]]; then
    printf '%s\n' "${4#gs://}"
    exit 0
  fi
  exit 1
fi
if [ "${1:-}" = "storage" ] && [ "${2:-}" = "buckets" ] && [ "${3:-}" = "create" ]; then
  touch "${TEST_BUCKET_CREATED_FILE}"
  exit 0
fi
if [ "${1:-}" = "storage" ] && [ "${2:-}" = "buckets" ] && [ "${3:-}" = "update" ]; then
  exit 0
fi
if [ "${1:-}" = "storage" ] && [ "${2:-}" = "cat" ]; then
  rel="${3#gs://*/}"
  if [ -f "${TEST_GCS_DIR}/${rel}" ]; then
    cat "${TEST_GCS_DIR}/${rel}"
    exit 0
  fi
  echo "HTTPError 404: matched no objects" >&2
  exit 1
fi
if [ "${1:-}" = "storage" ] && [ "${2:-}" = "objects" ] && [ "${3:-}" = "describe" ]; then
  rel="${4#gs://*/}"
  if [ -f "${TEST_GCS_DIR}/${rel}" ]; then
    echo "1"
    exit 0
  fi
  bkt="${4#gs://}"
  bkt="${bkt%%/*}"
  enc="${rel//\//%2F}"
  echo "ERROR: (gcloud.storage.objects.describe) gs://${bkt}/${enc} not found: 404." >&2
  exit 1
fi
if [ "${1:-}" = "storage" ] && [ "${2:-}" = "cp" ]; then
  src="${*: -2:1}"
  dst="${*: -1:1}"
  rel="${dst#gs://*/}"
  mkdir -p "$(dirname "${TEST_GCS_DIR}/${rel}")"
  cp "$src" "${TEST_GCS_DIR}/${rel}"
  exit 0
fi
if [ "${1:-}" = "certificate-manager" ]; then
  n="$(cat "${TEST_TLS_COUNT_FILE}")"
  n=$((n + 1))
  printf '%s' "$n" > "${TEST_TLS_COUNT_FILE}"
  if [ "$n" -eq 1 ]; then
    echo "PROVISIONING"
  else
    echo "ACTIVE"
  fi
  exit 0
fi
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "describe" ]; then
  sec="${3:-}"
  [ -e "${TEST_SECRETS_DIR}/${sec}" ] || [ -e "${TEST_SECRETS_DIR}/${sec}.meta" ]
  exit $?
fi
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "create" ]; then
  sec="${3:-}"
  touch "${TEST_SECRETS_DIR}/${sec}.meta"
  exit 0
fi
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "add-iam-policy-binding" ]; then
  exit 0
fi
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "versions" ] && [ "${3:-}" = "add" ]; then
  sec="${4:-}"
  cat > "${TEST_SECRETS_DIR}/${sec}"
  exit 0
fi
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "versions" ] && [ "${3:-}" = "access" ]; then
  sec=""
  for arg in "$@"; do
    case "$arg" in
      --secret=*) sec="${arg#--secret=}" ;;
    esac
  done
  if [ -n "$sec" ] && [ -f "${TEST_SECRETS_DIR}/${sec}" ]; then
    cat "${TEST_SECRETS_DIR}/${sec}"
    exit 0
  fi
  exit 1
fi
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "versions" ] && [ "${3:-}" = "list" ]; then
  sec="${4:-}"
  if [ -n "$sec" ] && [ -s "${TEST_SECRETS_DIR}/${sec}" ]; then
    printf '1\n'
  fi
  exit 0
fi
exit 0
EOF
chmod +x "${STUB_BIN}/gcloud"

cat > "${STUB_BIN}/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'DOCKER %s\n' "$*" >> "${TEST_CALL_LOG}"
meta=""
tag=""
while [ $# -gt 0 ]; do
  case "$1" in
    --metadata-file) meta="$2"; shift 2 ;;
    --tag) tag="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -n "$meta" ]; then
  h="$(printf '%s' "$tag" | sha256sum | awk '{print $1}')"
  printf '{"containerimage.digest":"sha256:%s"}\n' "$h" > "$meta"
fi
exit 0
EOF
chmod +x "${STUB_BIN}/docker"

cat > "${STUB_BIN}/cosign" <<'EOF'
#!/usr/bin/env bash
printf 'COSIGN %s\n' "$*" >> "${TEST_CALL_LOG}"
exit 0
EOF
chmod +x "${STUB_BIN}/cosign"

cat > "${STUB_BIN}/make" <<'EOF'
#!/usr/bin/env bash
printf 'MAKE dns=%s ap=%s %s\n' "${TF_VAR_edge_manage_dns_zone:-}" "${TF_VAR_edge_enable_adaptive_protection:-}" "$*" >> "${TEST_CALL_LOG}"
exit 0
EOF
chmod +x "${STUB_BIN}/make"

cat > "${STUB_BIN}/curl" <<'EOF'
#!/usr/bin/env bash
printf 'CURL %s\n' "$*" >> "${TEST_CALL_LOG}"
method="GET"
hdr=""
body=""
data_arg=""
url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -X) method="$2"; shift 2 ;;
    -D) hdr="$2"; shift 2 ;;
    -o) body="$2"; shift 2 ;;
    --data|--data-binary) data_arg="$2"; shift 2 ;;
    -K|-H|-w|--max-time) shift 2 ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
if [[ "$url" == *"/api/governance/virtual-keys"* ]]; then
  if [ "$method" = "GET" ]; then
    [ -n "$body" ] && [ "$body" != "/dev/null" ] && printf '{"virtual_keys":[]}\n' > "$body"
    printf '200'
    exit 0
  fi
  if [ "$method" = "POST" ]; then
    [ -n "$body" ] && [ "$body" != "/dev/null" ] && printf '{"virtual_key":{"id":"vk-ready-1","name":"dev-ready-probe","value":"vk-live-ready-999","is_active":true,"allow_all_providers":true}}\n' > "$body"
    printf '201'
    exit 0
  fi
fi
if [[ "$url" == *"/api/v1/oidc-providers"* ]]; then
  if [ "$method" = "PATCH" ]; then
    pid="${url##*/}"
    if [[ "$data_arg" == @* ]]; then
      printf '%s %s\n' "$pid" "$(cat "${data_arg#@}")" >> "${TEST_OIDC_PATCH_LOG}"
    fi
    if [ -n "$body" ] && [ "$body" != "/dev/null" ]; then
      printf '{"id":"%s","idp":"google"}\n' "$pid" > "$body"
    fi
    printf '200'
    exit 0
  fi
  if [ -n "$body" ] && [ "$body" != "/dev/null" ]; then
    printf '{"items":[{"id":"01J00000000000000000000050","idp":"fake","issuer":"https://hugo.localtest.me/fake/idp","client_id":"hugo-local-client","enabled":true},{"id":"01J00000000000000000000281","idp":"google","issuer":"https://accounts.google.com","client_id":"hugo-web-google","enabled":true}]}\n' > "$body"
  fi
  printf '200'
  exit 0
fi
if [[ "$url" == *"/api/v1/auth/providers"* ]]; then
  if [ -n "$body" ] && [ "$body" != "/dev/null" ]; then
    printf '{"items":[{"idp":"google","provider_preset":"google","jit_provision":true}]}\n' > "$body"
  fi
  printf '200'
  exit 0
fi
n="$(cat "${TEST_TLS_COUNT_FILE}")"
if [ "$n" -le 1 ]; then
  printf '000'
  exit 35
fi
if [ -n "$hdr" ]; then
  printf 'HTTP/2 200\r\nX-Hugo-Version: %s\r\n\r\n' "${TEST_EXPECTED_VER:-}" > "$hdr"
fi
if [ -n "$body" ] && [ "$body" != "/dev/null" ]; then
  printf '{"status":"ok","schemaVersion":1}\n' > "$body"
fi
printf '200'
exit 0
EOF
chmod +x "${STUB_BIN}/curl"

cat > "${STUB_BIN}/pnpm" <<'EOF'
#!/usr/bin/env bash
printf 'PNPM auth=%s ignore=%s env=%s base=%s expected_ver=%s key_len=%d admin_pw_len=%d google_cid=%s %s\n' \
  "${HUGO_AUTH_MODE:-}" "${PLAYWRIGHT_IGNORE_HTTPS_ERRORS:-}" "${HUGO_ENV:-}" \
  "${PLAYWRIGHT_BASE_URL:-}" "${EXPECTED_VERSION:-UNSET}" "${#SESSION_SIGNING_KEY}" \
  "${#HUGO_BOOTSTRAP_ADMIN_PASSWORD}" "${HUGO_GOOGLE_OIDC_CLIENT_ID:-UNSET}" "$*" >> "${TEST_CALL_LOG}"
exit 0
EOF
chmod +x "${STUB_BIN}/pnpm"

cat > "${STUB_BIN}/hugo" <<'EOF'
#!/usr/bin/env bash
if [ "${1:-}" = "dev" ] && [ "${2:-}" = "token" ]; then
  printf 'eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJvd25lckBhY21lLnRlc3QifQ.fakesig-never-log\n'
  exit 0
fi
exit 0
EOF
chmod +x "${STUB_BIN}/hugo"

cat > "${STUB_BIN}/ready-ok.sh" <<'EOF'
#!/usr/bin/env bash
printf 'READY env=%s base=%s no_imp=%s blobs=%s plugins=%s bifrost=%s vk_len=%d\n' \
  "${HUGO_ENV:-}" "${HUGO_BASE_URL:-}" "${NO_IMPERSONATE:-}" \
  "${BLOBS_BUCKET:-UNSET}" "${PLUGINS_BUCKET:-UNSET}" \
  "${INFERENCE_BIFROST_URL:-UNSET}" "${#BIFROST_VK}" >> "${TEST_CALL_LOG}"
exit 0
EOF
chmod +x "${STUB_BIN}/ready-ok.sh"

TEST_VER="$(BUILDINFO_ROOT="$ROOT_DIR" bash "${ROOT_DIR}/scripts/buildinfo.sh" --version)"
OUT_LOG="${TMP_DIR}/run.out"
SUMMARY_FILE="${TMP_DIR}/summary.json"
REL_OUT="${TMP_DIR}/release.json"
OIDC_PATCH_LOG="${TMP_DIR}/oidc-patch.log"
rm -f "$OIDC_PATCH_LOG"
printf '%s' "fake-bifrost-admin-key-never-log" > "${TEST_SECRETS_DIR}/hugo-bifrost-admin-key"

if ! TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$INDEXED_DIR" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_PATCH_LOG="$OIDC_PATCH_LOG" \
TEST_EXPECTED_VER="$TEST_VER" \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
INFERENCE_BIFROST_URL="http://127.0.0.1:18081" \
READY_SCRIPT="${STUB_BIN}/ready-ok.sh" \
SECRETS_BOOTSTRAP_SCRIPT="${STUB_BIN}/ready-ok.sh" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${STUB_BIN}/curl" \
PNPM_BIN="${STUB_BIN}/pnpm" \
DOCKER_BIN="${STUB_BIN}/docker" \
COSIGN_BIN="${STUB_BIN}/cosign" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --project hugo-517401 \
    --region us-central1 \
    --site-domain hugoai.smldev.net \
    --tls-timeout 60 \
    --tls-interval 1 >"$OUT_LOG" 2>&1; then
  cat "$OUT_LOG" >&2
  exit 1
fi

assert_contains "AC3 phase (a) creates missing tfstate bucket" "$CALL_LOG" "GCLOUD storage buckets create gs://hugo-517401-hugo-tfstate"
assert_contains "AC3 phase (b) runs tf-apply with dns=false ap=false" "$CALL_LOG" "MAKE dns=false ap=false --no-print-directory -C ${ROOT_DIR} tf-apply"
assert_contains "AC3 phase (c) builds hugo-otel-collector image" "$CALL_LOG" "otel.Dockerfile"
assert_contains "AC3 phase (d) deploys with SKIP_PUBLIC_SMOKE=1" "$CALL_LOG" "SKIP_PUBLIC_SMOKE=1"
assert_contains "AC3 phase (e) runs cloud-seed ENV=dev" "$CALL_LOG" "cloud-seed ENV=dev"
assert_contains "AC3 phase (e) bootstraps hugo-admin-password in Secret Manager" "$OUT_LOG" "Bootstrapped Secret Manager secret hugo-admin-password"
assert_contains "AC3 phase (e) bootstraps hugo-signup-secret in Secret Manager" "$OUT_LOG" "Bootstrapped Secret Manager secret hugo-signup-secret"
assert_contains "AC3 phase (e) reconciles canonical cloud Google OIDC provider" "$OUT_LOG" "Reconciled canonical cloud Google OIDC provider 01J00000000000000000000281"
assert_contains "AC3 phase (f) polls PROVISIONING then ACTIVE" "$OUT_LOG" "state=PROVISIONING"
assert_contains "AC3 phase (f) detects ACTIVE + HTTP 200" "$OUT_LOG" "state=ACTIVE https_healthz=200"
assert_contains "AC3 phase (f) provisions Bifrost VK and passes to cloud_ready" "$CALL_LOG" "READY env=dev base=https://hugoai.smldev.net no_imp=1 blobs=UNSET plugins=UNSET bifrost=http://127.0.0.1:18081 vk_len=17"
assert_contains "AC3 phase (g) runs Playwright with dev-token, admin password, real Google client_id, and strict TLS" "$CALL_LOG" "PNPM auth=dev-token ignore=0 env=dev base=https://hugoai.smldev.net expected_ver=${TEST_VER} key_len=64 admin_pw_len=32 google_cid=358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com"
assert_contains "AC3 phase (g) scopes Playwright to chromium by default" "$CALL_LOG" "--project=chromium specs/public-deploy.spec.ts"
if [ -s "${TEST_SECRETS_DIR}/hugo-bootstrap-admin-password" ]; then
  ok "AC3 phase (e) mirrors hugo-admin-password into hugo-bootstrap-admin-password"
else
  bad "AC3 phase (e) mirrors hugo-admin-password into hugo-bootstrap-admin-password"
fi
if [ -s "${TEST_SECRETS_DIR}/hugo-signup-secret" ] && [ "${#TEST_SECRET_VALUE}" -gt 0 ]; then
  signup_val="$(cat "${TEST_SECRETS_DIR}/hugo-signup-secret")"
  if [[ "$signup_val" =~ ^[0-9a-f]{64}$ ]]; then
    ok "AC3 phase (e) stores 64-char hex random hugo-signup-secret"
  else
    bad "AC3 phase (e) hugo-signup-secret format invalid (len=${#signup_val})"
  fi
  assert_not_contains "AC3 signup secret never printed to stdout/stderr" "$OUT_LOG" "$signup_val"
  assert_not_contains "AC3 signup secret never written to summary.json" "$SUMMARY_FILE" "$signup_val"
else
  bad "AC3 phase (e) bootstraps hugo-signup-secret in Secret Manager"
fi
assert_not_contains "AC3 signing key never printed to stdout/stderr" "$OUT_LOG" "$TEST_SECRET_VALUE"
assert_not_contains "AC3 admin password never printed to stdout/stderr" "$OUT_LOG" "$(cat "${TEST_SECRETS_DIR}/hugo-admin-password")"
assert_not_contains "AC3 Bifrost admin key never passed on curl argv" "$CALL_LOG" "fake-bifrost-admin-key-never-log"
assert_not_contains "AC3 bearer token never passed on curl argv" "$CALL_LOG" "fakesig-never-log"
assert_not_contains "AC3 signing key never written to summary.json" "$SUMMARY_FILE" "$TEST_SECRET_VALUE"
assert_eq "AC3 phase (f) synced live Bifrost VK into Secret Manager hugo-bifrost-vk" "$(cat "${TEST_SECRETS_DIR}/hugo-bifrost-vk")" "vk-live-ready-999"

if python3 - "$OIDC_PATCH_LOG" <<'PY'; then
import json, sys
patches = {}
for line in open(sys.argv[1], encoding="utf-8"):
    pid, body = line.strip().split(" ", 1)
    patches[pid] = json.loads(body)
assert patches.get("01J00000000000000000000050") == {"enabled": False}, patches
g = patches.get("01J00000000000000000000281")
assert g is not None, patches
assert g["issuer"] == "https://accounts.google.com", g
assert g["client_id"] == "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com", g
assert g["secret_ref"] == "gsm:hugo-google-oidc-client-secret", g
assert g["redirect_uris"] == [
    "https://hugoai.smldev.net/api/v1/auth/sso/callback",
    "https://hugoai.smldev.net/",
], g
assert g["enabled"] is True, g
assert "provider_preset" not in g and "jit_provision" not in g, g
PY
  ok "AC3 phase (e) disables fake IdP and PATCHes canonical Google OIDC row to accounts.google.com with Secret Manager client_id + gsm:hugo-google-oidc-client-secret"
else
  bad "AC3 phase (e) disables fake IdP and PATCHes canonical Google OIDC row to accounts.google.com with Secret Manager client_id + gsm:hugo-google-oidc-client-secret"
fi
assert_contains "AC3 phase (e) grants hugo-dev-api GSA secretAccessor on hugo-google-oidc-client-secret" "$CALL_LOG" "GCLOUD secrets add-iam-policy-binding hugo-google-oidc-client-secret --project=hugo-517401 --member=serviceAccount:hugo-dev-api@hugo-517401.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor"
assert_not_contains "AC3 phase (e) does not use silent iam service-accounts describe prechecks" "$CALL_LOG" "GCLOUD iam service-accounts describe"

# Verify release.json carries all 7 images with real digests
if python3 - "$REL_OUT" <<'PY'; then
import json, re, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
imgs = doc.get("images") or {}
need = {"hugo-cloud", "hugod", "hugo-boxd", "hugo-fakes", "hugo-healthshim", "hugo-otel-collector", "web"}
assert set(imgs.keys()) == need, f"got {set(imgs.keys())}"
for k, ref in imgs.items():
    assert re.search(r"@sha256:[0-9a-f]{64}$", ref), f"bad ref {k}={ref}"
    assert not re.search(r"@sha256:0{56,}", ref), f"placeholder digest {k}={ref}"
PY
  ok "AC3 release.json carries all 7 real non-placeholder digests"
else
  bad "AC3 release.json carries all 7 real non-placeholder digests"
fi

# ---------------------------------------------------------------------------
# AC4: Idempotent commit resume reuses already-indexed 7-image release
# ---------------------------------------------------------------------------
: > "$CALL_LOG"
TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$INDEXED_DIR" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_SECRET_VALUE="$TEST_SECRET_VALUE" \
TEST_EXPECTED_VER="$TEST_VER" \
READY_SCRIPT="${STUB_BIN}/ready-ok.sh" \
SECRETS_BOOTSTRAP_SCRIPT="${STUB_BIN}/ready-ok.sh" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${STUB_BIN}/curl" \
PNPM_BIN="${STUB_BIN}/pnpm" \
DOCKER_BIN="${STUB_BIN}/docker" \
COSIGN_BIN="${STUB_BIN}/cosign" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-deploy --skip-seed --skip-tls-wait --skip-ready --skip-playwright >"$OUT_LOG" 2>&1

assert_contains "AC4 reuses already-indexed complete 7-image release" "$OUT_LOG" "Reusing already-indexed complete 7-image release"
assert_not_contains "AC4 skips redundant docker buildx on commit resume" "$CALL_LOG" "DOCKER"

# AC4b: SKIP_TF=1 on fresh runner runs tf-init to resolve hash-suffixed cert; SKIP_IMAGES=1 omits non-5-part EXPECTED_VERSION when unresolved
: > "$CALL_LOG"
EMPTY_GCS_DIR="${TMP_DIR}/empty-gcs"
mkdir -p "$EMPTY_GCS_DIR"
TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$EMPTY_GCS_DIR" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_SECRET_VALUE="$TEST_SECRET_VALUE" \
TEST_EXPECTED_VER="$TEST_VER" \
READY_SCRIPT="${STUB_BIN}/ready-ok.sh" \
SECRETS_BOOTSTRAP_SCRIPT="${STUB_BIN}/ready-ok.sh" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${STUB_BIN}/curl" \
PNPM_BIN="${STUB_BIN}/pnpm" \
DOCKER_BIN="${STUB_BIN}/docker" \
COSIGN_BIN="${STUB_BIN}/cosign" \
HUGO_BIN="${STUB_BIN}/hugo" \
REL="latest" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-seed --skip-ready >"$OUT_LOG" 2>&1
assert_contains "AC4b SKIP_TF=1 initializes tf backend on fresh runner" "$CALL_LOG" "tf-init ENV=dev"
assert_contains "AC4b SKIP_TF=1 polls hash-suffixed cert from tf outputs" "$OUT_LOG" "cert=hugo-dev-edge-cert-abc123"
assert_contains "AC4b SKIP_IMAGES=1 omits non-5-part EXPECTED_VERSION" "$CALL_LOG" "expected_ver=UNSET"

# AC4c: Existing incomplete/corrupt by-hash pointer fails fast instead of colliding in index.sh
: > "$CALL_LOG"
BROKEN_GCS_DIR="${TMP_DIR}/broken-gcs"
mkdir -p "${BROKEN_GCS_DIR}/releases/by-hash" "${BROKEN_GCS_DIR}/releases/${TEST_VER}"
TEST_SHORT_HASH="${TEST_VER##*.}"
printf '{"release":"releases/%s/release.json"}\n' "$TEST_VER" > "${BROKEN_GCS_DIR}/releases/by-hash/${TEST_SHORT_HASH}"
printf '{"version":"%s","images":{"hugo-cloud":"us-central1-docker.pkg.dev/p/hugo/hugo-cloud@sha256:%s"}}\n' "$TEST_VER" "$TEST_SECRET_VALUE" \
  > "${BROKEN_GCS_DIR}/releases/${TEST_VER}/release.json"
set +e
TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$BROKEN_GCS_DIR" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_SECRET_VALUE="$TEST_SECRET_VALUE" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${STUB_BIN}/curl" \
PNPM_BIN="${STUB_BIN}/pnpm" \
DOCKER_BIN="${STUB_BIN}/docker" \
COSIGN_BIN="${STUB_BIN}/cosign" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-deploy --skip-seed --skip-tls-wait --skip-ready --skip-playwright >"$OUT_LOG" 2>&1
rc_broken=$?
set -e
assert_eq "AC4c incomplete existing by-hash pointer fails fast" "$rc_broken" "1"
assert_contains "AC4c explains immutable by-hash collision clearly" "$OUT_LOG" "refusing to rebuild into an immutable by-hash collision"
assert_not_contains "AC4c does not invoke docker buildx on broken by-hash" "$CALL_LOG" "DOCKER"

# ---------------------------------------------------------------------------
# AC5: .github/workflows/dev-deploy.yml CR-041 Cloud Build offload & injection safety
# ---------------------------------------------------------------------------
if python3 - "${ROOT_DIR}/.github/workflows/dev-deploy.yml" <<'PY'; then
import re, sys, yaml

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    raw = fh.read()
doc = yaml.safe_load(raw)

triggers = doc.get("on") or doc.get(True)
assert isinstance(triggers, dict), "missing on: triggers"
assert "workflow_dispatch" in triggers, "missing workflow_dispatch"
wd_inputs = triggers["workflow_dispatch"].get("inputs") or {}
assert wd_inputs.get("run_live_companion_e2e", {}).get("default") is True, "run_live_companion_e2e must default to true"
assert triggers.get("push", {}).get("branches") == ["deploy/dev"], "push trigger must target deploy/dev only"
assert triggers.get("pull_request", {}).get("paths") == [".deploy/dev-trigger"], "pull_request trigger must be path-scoped"

val_job = doc["jobs"]["validate"]
assert val_job["runs-on"] == "ubuntu-slim", f"validate runs-on={val_job.get('runs-on')}"
assert val_job["timeout-minutes"] <= 10, f"validate timeout-minutes={val_job.get('timeout-minutes')}"
val_if = str(val_job.get("if") or "")
assert "draft == false" in val_if and "head.repo.full_name == github.repository" in val_if, f"unsafe PR guard: {val_if}"
assert "secrets." not in yaml.safe_dump(val_job), "validate job must never reference secrets.*"

job = doc["jobs"]["dev-deploy"]
assert job.get("needs") == "validate" or "validate" in (job.get("needs") or []), "dev-deploy must depend on validate"
assert job["timeout-minutes"] >= 70, f"timeout-minutes={job.get('timeout-minutes')} must exceed 3720s Cloud Build wait"
conc = job["concurrency"]
assert conc["group"] == "dev-deploy-hugo-517401", f"concurrency.group={conc.get('group')}"
assert conc["cancel-in-progress"] is False, "cancel-in-progress must be false"

env = job["env"]
assert env["TF_VAR_edge_manage_dns_zone"] == "false"
assert env["TF_VAR_edge_enable_adaptive_protection"] == "false"
assert "RUN_LIVE_COMPANION_E2E" in env
run_e2e_expr = str(env["RUN_LIVE_COMPANION_E2E"])
assert "workflow_dispatch" in run_e2e_expr, f"RUN_LIVE_COMPANION_E2E must guard workflow_dispatch so push/PR default to 1: {run_e2e_expr}"

auth_steps = [s for s in job["steps"] if str(s.get("uses", "")).startswith("google-github-actions/auth@")]
assert len(auth_steps) == 1, "expected exactly one google-github-actions/auth step"
assert "secrets.GCP_SA" in str(auth_steps[0].get("with", {}).get("credentials_json", ""))

# CR-041: Zero heavy Docker/Terraform/Helm/Go/Node/Playwright setup on GitHub Actions runners.
forbidden_uses = (
    "docker/setup-buildx-action",
    "sigstore/cosign-installer",
    "azure/setup-helm",
    "hashicorp/setup-terraform",
    "actions/setup-go",
    "actions/setup-node",
    "pnpm/action-setup",
)
for jname, jdoc in (doc.get("jobs") or {}).items():
    job_env_yaml = yaml.safe_dump(jdoc.get("env") or {})
    assert "runner." not in job_env_yaml, f"{jname}.env must not use runner.* context (GitHub Actions only allows runner.* in steps)"
    for step in jdoc.get("steps") or []:
        uses_val = str(step.get("uses") or "")
        for f in forbidden_uses:
            assert f not in uses_val, f"{jname} must not install heavy tool {f} on GitHub Actions"
        run_cmd = step.get("run")
        if isinstance(run_cmd, str):
            assert not re.search(r"\$\{\{\s*(inputs|github\.event)\.", run_cmd), f"inline expression in run: {step.get('name')}"
            assert "playwright install" not in run_cmd, "must not install Playwright on GitHub Actions"

run_cmds = "\n".join(str(s.get("run") or "") for s in job["steps"])
assert "scripts/cloud/gcp-dev-deploy.sh" in run_cmds, "dev-deploy job must invoke scripts/cloud/gcp-dev-deploy.sh"
cancel_steps = [s for s in job["steps"] if s.get("if") == "cancelled()" and "--cancel-from-state" in str(s.get("run") or "")]
assert len(cancel_steps) == 1, "dev-deploy job must cancel active Cloud Build on workflow cancellation"
PY
  ok "AC5 .github/workflows/dev-deploy.yml CR-041 Cloud Build offload and safety checks pass"
else
  bad "AC5 .github/workflows/dev-deploy.yml CR-041 Cloud Build offload and safety checks pass"
fi

# ---------------------------------------------------------------------------
# AC6: deploy.sh dumps redacted hugo-cloud-migrate diagnostics BEFORE fresh-install uninstall
# ---------------------------------------------------------------------------
DIAG_DIR="${TMP_DIR}/diag-test"
mkdir -p "${DIAG_DIR}/bin" "${DIAG_DIR}/mirror"
DIAG_ORDER_LOG="${DIAG_DIR}/order.log"
: > "$DIAG_ORDER_LOG"

cat > "${DIAG_DIR}/tf-outputs.json" <<JSON
{
  "project_id": {"value": "hugo-517401", "sensitive": false},
  "region": {"value": "us-central1", "sensitive": false},
  "sql_connection_name": {"value": "hugo-517401:us-central1:hugo-dev-pg", "sensitive": false},
  "sql_private_ip": {"value": "10.0.0.5", "sensitive": false},
  "sql_database_name": {"value": "hugo", "sensitive": false},
  "sql_database_user": {"value": "hugo", "sensitive": false},
  "redis_host": {"value": "10.0.0.6", "sensitive": false},
  "redis_port": {"value": 6379, "sensitive": false},
  "blobs_bucket_name": {"value": "hugo-517401-dev-hugo-blobs", "sensitive": false},
  "releases_bucket_name": {"value": "hugo-517401-dev-hugo-releases", "sensitive": false},
  "plugins_bucket_name": {"value": "hugo-517401-dev-hugo-plugins", "sensitive": false},
  "kms_key_data_id": {"value": "projects/hugo-517401/locations/us-central1/keyRings/r/cryptoKeys/data", "sensitive": false},
  "kms_key_tokens_id": {"value": "projects/hugo-517401/locations/us-central1/keyRings/r/cryptoKeys/tokens", "sensitive": false},
  "secret_ids": {"value": {"DATABASE_URL": "hugo-database-url", "REDIS_URL": "hugo-redis-url"}, "sensitive": false},
  "secret_names": {"value": {"DATABASE_URL": "projects/123/secrets/hugo-database-url"}, "sensitive": false},
  "workload_identities": {"value": {"api": {"namespace": "hugo", "ksa_name": "hugo-cloud-api"}, "otel": {"namespace": "hugo-system", "ksa_name": "hugo-otel-collector"}}, "sensitive": false},
  "site_domain": {"value": "hugoai.smldev.net", "sensitive": false}
}
JSON

DIAG_DIGEST="sha256:$(printf 'a%.0s' {1..64})"
DIAG_BUILD="$(python3 -c 'import sys; print(int(sys.argv[1].split(".")[3]))' "$TEST_VER")"
DIAG_HASH="${TEST_VER##*.}"
cat > "${DIAG_DIR}/release.json" <<JSON
{
  "version": "${TEST_VER}",
  "baseVersion": "0.1.0",
  "build": ${DIAG_BUILD},
  "shortHash": "${DIAG_HASH}",
  "commit": "${DIAG_HASH}0000000000000000000000000000000",
  "images": {
    "hugo-cloud": "us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-cloud@${DIAG_DIGEST}",
    "hugod": "us-central1-docker.pkg.dev/hugo-517401/hugo/hugod@${DIAG_DIGEST}",
    "hugo-boxd": "us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-boxd@${DIAG_DIGEST}",
    "hugo-fakes": "us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-fakes@${DIAG_DIGEST}",
    "hugo-healthshim": "us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-healthshim@${DIAG_DIGEST}",
    "hugo-otel-collector": "us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-otel-collector@${DIAG_DIGEST}",
    "web": "us-central1-docker.pkg.dev/hugo-517401/hugo/web@${DIAG_DIGEST}"
  }
}
JSON
bash "${ROOT_DIR}/scripts/release/index.sh" --file "${DIAG_DIR}/release.json" --local-dir "${DIAG_DIR}/mirror" >/dev/null

cat > "${DIAG_DIR}/bin/helm" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
case "${1:-}" in
  lint|template)
    # Delegate chart validation to real helm when available, else succeed minimally.
    if [ "${1:-}" = "template" ]; then
      printf 'image: "us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-cloud@sha256:%064d"\n' 1
    fi
    exit 0
    ;;
  history)
    echo "Error: release: not found" >&2
    exit 1
    ;;
  upgrade)
    echo "HELM_UPGRADE" >> "$DIAG_ORDER_LOG"
    echo "Error: failed pre-install: resource Job/hugo/hugo-cloud-migrate not ready. status: Failed, message: Job Failed. failed: 1/1" >&2
    exit 1
    ;;
  uninstall)
    echo "HELM_UNINSTALL" >> "$DIAG_ORDER_LOG"
    exit 0
    ;;
esac
exit 0
EOF
chmod +x "${DIAG_DIR}/bin/helm"

cat > "${DIAG_DIR}/bin/kubeconform" <<'EOF'
#!/usr/bin/env bash
cat >/dev/null
exit 0
EOF
chmod +x "${DIAG_DIR}/bin/kubeconform"

cat > "${DIAG_DIR}/bin/kubectl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
echo "KUBECTL $*" >> "$DIAG_ORDER_LOG"
case " $* " in
  *" logs "*hugo-cloud-api-abc*--previous=true*)
    echo "[pod/hugo-cloud-api-abc/api] previous-crash: api panic before restart token=ya29.a0AfB_UnreadyPrevSecret"
    echo 'Error from server (BadRequest): previous terminated container "init-wait" in pod "hugo-cloud-api-abc" not found' >&2
    exit 1
    ;;
  *" logs "*hugo-cloud-api-abc*)
    echo "[pod/hugo-cloud-api-abc/api] current: waiting on readiness probe"
    exit 0
    ;;
  *" logs "*--previous=true*)
    echo "[pod/hugo-cloud-migrate-xyz/hugo-cloud-migrate] previous-crash: migrate failed on prior attempt dsn=postgres://hugo:PrevSecretPass42@10.0.0.5:5432/hugo"
    echo 'Error from server (BadRequest): previous terminated container "init-migrate" in pod "hugo-cloud-migrate-xyz" not found' >&2
    exit 1
    ;;
  *" logs "*)
    echo "[pod/hugo-cloud-migrate-xyz/hugo-cloud-migrate] error: migrate: up (postgres): partial migration error (type:sql,version:16): ERROR: syntax error at or near \"CASE\" (SQLSTATE 42601)"
    echo "leaked-dsn=postgres://hugo:SuperSecretPass99@10.0.0.5:5432/hugo?sslmode=require token=ya29.a0AfB_LiveSecretTok"
    exit 0
    ;;
  *" -n hugo get pods -o jsonpath="*"|"*)
    echo "hugo-cloud-migrate-xyz|Failed|False"
    echo "hugo-cloud-api-abc|Running|False"
    exit 0
    ;;
  *" get job hugo-cloud-migrate "*)
    echo "active=0 succeeded=0 failed=1 conditions=Failed=True(BackoffLimitExceeded: Job has reached the specified backoff limit); "
    exit 0
    ;;
  *" get jobs,pods "*)
    echo "NAME                          COMPLETIONS   DURATION"
    echo "job.batch/hugo-cloud-migrate  0/1           2m20s"
    exit 0
    ;;
esac
exit 0
EOF
chmod +x "${DIAG_DIR}/bin/kubectl"

DIAG_ERR="${DIAG_DIR}/deploy.err"
set +e
DIAG_ORDER_LOG="$DIAG_ORDER_LOG" \
HELM_BIN="${DIAG_DIR}/bin/helm" \
KUBECONFORM_BIN="${DIAG_DIR}/bin/kubeconform" \
KUBECTL_BIN="${DIAG_DIR}/bin/kubectl" \
  bash "${ROOT_DIR}/scripts/deploy/deploy.sh" \
    --env dev \
    --rel "$TEST_VER" \
    --local-dir "${DIAG_DIR}/mirror" \
    --tf-outputs "${DIAG_DIR}/tf-outputs.json" \
    --skip-public-smoke \
    --no-impersonate >"${DIAG_DIR}/deploy.out" 2>"$DIAG_ERR"
rc_diag=$?
set -e
assert_eq "AC6 deploy.sh exits 1 on failed pre-install hook" "$rc_diag" "1"
assert_contains "AC6 prints hugo-cloud-migrate diagnostics header" "$DIAG_ERR" "k8s diagnostics (namespace=hugo, kind=helm, target=hugo-cloud-migrate; before rollback)"
assert_contains "AC6 surfaces redacted migrate SQL failure in stderr" "$DIAG_ERR" "partial migration error (type:sql,version:16)"
assert_contains "AC6 prints partial selector previous logs despite non-zero kubectl exit" "$DIAG_ERR" "previous-crash: migrate failed on prior attempt"
assert_contains "AC6 prints partial unready-pod previous logs despite non-zero kubectl exit" "$DIAG_ERR" "previous-crash: api panic before restart"
assert_not_contains "AC6 redacts Postgres password from pod logs" "$DIAG_ERR" "SuperSecretPass99"
assert_not_contains "AC6 redacts Postgres password from previous logs" "$DIAG_ERR" "PrevSecretPass42"
assert_not_contains "AC6 redacts OAuth token from pod logs" "$DIAG_ERR" "ya29.a0AfB_LiveSecretTok"
assert_not_contains "AC6 redacts OAuth token from unready previous logs" "$DIAG_ERR" "ya29.a0AfB_UnreadyPrevSecret"
if python3 - "$DIAG_ORDER_LOG" <<'PY'; then
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
k_logs = [i for i, l in enumerate(lines) if l.startswith("KUBECTL ") and " logs " in l]
uninst = [i for i, l in enumerate(lines) if l == "HELM_UNINSTALL"]
assert len(k_logs) == 4, f"expected 4 kubectl logs calls (target current/prev + unready current/prev), got {len(k_logs)}: {[lines[i] for i in k_logs]}"
for idx in k_logs:
    assert "--ignore-errors=true" in lines[idx], f"missing --ignore-errors=true in: {lines[idx]}"
assert k_logs and uninst, f"expected kubectl logs and helm uninstall in {lines}"
assert max(k_logs) < min(uninst), f"kubectl logs ({k_logs}) must run before helm uninstall ({uninst})"
PY
  ok "AC6 all 4 kubectl logs calls pass --ignore-errors=true and run strictly before helm uninstall"
else
  bad "AC6 all 4 kubectl logs calls pass --ignore-errors=true and run strictly before helm uninstall"
fi

# ---------------------------------------------------------------------------
# AC7: Google OIDC disabled when either Secret Manager secret is absent
# ---------------------------------------------------------------------------
NO_GOOGLE_GSM="${TMP_DIR}/gsm-no-google"
mkdir -p "$NO_GOOGLE_GSM"
printf '%s' "$TEST_SECRET_VALUE" > "${NO_GOOGLE_GSM}/hugo-session-signing-key"
printf '%s' "existing-admin-pass-never-log" > "${NO_GOOGLE_GSM}/hugo-admin-password"
printf '%s' "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com" > "${NO_GOOGLE_GSM}/hugo-google-oidc-client-id"
# Deliberately omit hugo-google-oidc-client-secret!
NO_GOOGLE_PATCH_LOG="${TMP_DIR}/no-google-oidc-patch.log"
rm -f "$NO_GOOGLE_PATCH_LOG"
: > "$CALL_LOG"
if TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$INDEXED_DIR" \
TEST_SECRETS_DIR="$NO_GOOGLE_GSM" \
TEST_OIDC_PATCH_LOG="$NO_GOOGLE_PATCH_LOG" \
TEST_EXPECTED_VER="$TEST_VER" \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${STUB_BIN}/curl" \
PNPM_BIN="${STUB_BIN}/pnpm" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"$OUT_LOG" 2>&1; then
  if python3 - "$NO_GOOGLE_PATCH_LOG" <<'PY'; then
import json, sys
patches = {}
for line in open(sys.argv[1], encoding="utf-8"):
    pid, body = line.strip().split(" ", 1)
    patches[pid] = json.loads(body)
assert patches.get("01J00000000000000000000050") == {"enabled": False}, patches
assert patches.get("01J00000000000000000000281") == {"enabled": False}, patches
PY
    ok "AC7 missing hugo-google-oidc-client-secret disables both idp=google and idp=fake"
  else
    bad "AC7 missing hugo-google-oidc-client-secret disables both idp=google and idp=fake"
  fi
else
  cat "$OUT_LOG" >&2
  bad "AC7 dev-deploy.sh seed phase with missing Google OIDC secret exited non-zero"
fi

# ---------------------------------------------------------------------------
# AC8: Asymmetric RSA-4096 seal bootstrap + RSA-OAEP-SHA256 unseal round-trip
# ---------------------------------------------------------------------------
SEAL_GSM="${TMP_DIR}/gsm-seal"
mkdir -p "$SEAL_GSM"
SEAL_PUBKEY="${TMP_DIR}/seal-pubkey.pem"
SEAL_OUT="${TMP_DIR}/seal.out"
SEALED_B64="${TMP_DIR}/sealed-google-oidc-secret.b64"
SEAL_CID_FILE="${TMP_DIR}/google-oidc-client-id.txt"
printf '%s\n' "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com" > "$SEAL_CID_FILE"
PLAIN_GOOGLE_SECRET="GOCSPX-TestSealedSecret-NeverAppearInLogs-987654"

if TEST_CALL_LOG="$CALL_LOG" \
TEST_SECRETS_DIR="$SEAL_GSM" \
SEAL_PUBKEY_OUT="$SEAL_PUBKEY" \
SUMMARY_OUT="$SUMMARY_FILE" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" --seal-bootstrap-only >"$SEAL_OUT" 2>&1; then
  assert_contains "AC8 seal bootstrap writes RSA public key PEM" "$SEAL_PUBKEY" "BEGIN PUBLIC KEY"
  assert_not_contains "AC8 seal public key never contains private key" "$SEAL_PUBKEY" "PRIVATE KEY"
  assert_not_contains "AC8 seal bootstrap stdout never leaks private key" "$SEAL_OUT" "PRIVATE KEY"
  assert_contains "AC8 seal bootstrap stores private key in Secret Manager" "${SEAL_GSM}/hugo-bootstrap-seal-privkey" "BEGIN PRIVATE KEY"

  printf '%s' "$PLAIN_GOOGLE_SECRET" \
    | openssl pkeyutl -encrypt -pubin -inkey "$SEAL_PUBKEY" -pkeyopt rsa_padding_mode:oaep -pkeyopt rsa_oaep_md:sha256 \
    | base64 | tr -d '\r\n' > "$SEALED_B64"

  UNSEAL_OUT="${TMP_DIR}/unseal.out"
  : > "$CALL_LOG"
  if TEST_CALL_LOG="$CALL_LOG" \
  TEST_SECRETS_DIR="$SEAL_GSM" \
  SEALED_GOOGLE_OIDC_SECRET_FILE="$SEALED_B64" \
  SEAL_GOOGLE_OIDC_CLIENT_ID_FILE="$SEAL_CID_FILE" \
  SUMMARY_OUT="$SUMMARY_FILE" \
  GCLOUD_BIN="${STUB_BIN}/gcloud" \
    bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" --unseal-only >"$UNSEAL_OUT" 2>&1; then
    assert_eq "AC8 unseal stores exact client_secret without trailing newline" "$(cat "${SEAL_GSM}/hugo-google-oidc-client-secret")" "$PLAIN_GOOGLE_SECRET"
    assert_eq "AC8 unseal stores client_id in hugo-google-oidc-client-id" "$(cat "${SEAL_GSM}/hugo-google-oidc-client-id")" "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com"
    assert_contains "AC8 unseal grants hugo-dev-api GSA secretAccessor on hugo-google-oidc-client-secret" "$CALL_LOG" "GCLOUD secrets add-iam-policy-binding hugo-google-oidc-client-secret --project=hugo-517401 --member=serviceAccount:hugo-dev-api@hugo-517401.iam.gserviceaccount.com --role=roles/secretmanager.secretAccessor"
    assert_not_contains "AC8 unseal output never prints plaintext client_secret" "$UNSEAL_OUT" "$PLAIN_GOOGLE_SECRET"
    assert_not_contains "AC8 unseal output never prints private key" "$UNSEAL_OUT" "PRIVATE KEY"
    if [ -s "${SEAL_GSM}/hugo-admin-password" ]; then
      ok "AC8 unseal pass also bootstraps hugo-admin-password"
    else
      bad "AC8 unseal pass also bootstraps hugo-admin-password"
    fi
    if [ -s "${SEAL_GSM}/hugo-signup-secret" ]; then
      ok "AC8 unseal pass also bootstraps hugo-signup-secret"
      assert_not_contains "AC8 unseal output never prints plaintext hugo-signup-secret" "$UNSEAL_OUT" "$(cat "${SEAL_GSM}/hugo-signup-secret")"
    else
      bad "AC8 unseal pass also bootstraps hugo-signup-secret"
    fi
  else
    cat "$UNSEAL_OUT" >&2
    bad "AC8 --unseal-only failed"
  fi

  # AC8b: --unseal-only (--allow-missing-gsa) skips ONLY explicit missing-service-account error without describe prechecks
  NOGSA_BIN="${TMP_DIR}/nogsa-bin"
  mkdir -p "$NOGSA_BIN"
  cat > "${NOGSA_BIN}/gcloud" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = "secrets" ] && [ "\${2:-}" = "add-iam-policy-binding" ] && [ "\${3:-}" = "hugo-google-oidc-client-secret" ]; then
  printf 'GCLOUD %s\n' "\$*" >> "\${TEST_CALL_LOG}"
  echo "ERROR: (gcloud.secrets.add-iam-policy-binding) INVALID_ARGUMENT: Service account hugo-dev-api@hugo-517401.iam.gserviceaccount.com does not exist." >&2
  exit 1
fi
exec "${STUB_BIN}/gcloud" "\$@"
EOF
  chmod +x "${NOGSA_BIN}/gcloud"
  : > "$CALL_LOG"
  if TEST_CALL_LOG="$CALL_LOG" \
  TEST_SECRETS_DIR="$SEAL_GSM" \
  SEALED_GOOGLE_OIDC_SECRET_FILE="$SEALED_B64" \
  SEAL_GOOGLE_OIDC_CLIENT_ID_FILE="$SEAL_CID_FILE" \
  SUMMARY_OUT="$SUMMARY_FILE" \
  GCLOUD_BIN="${NOGSA_BIN}/gcloud" \
    bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" --unseal-only >"${TMP_DIR}/unseal-nogsa.out" 2>&1; then
    assert_contains "AC8b pre-tf-apply --unseal-only invokes add-iam-policy-binding directly" \
      "$CALL_LOG" "GCLOUD secrets add-iam-policy-binding hugo-google-oidc-client-secret"
    assert_not_contains "AC8b pre-tf-apply --unseal-only never calls iam service-accounts describe" \
      "$CALL_LOG" "iam service-accounts describe"
    assert_contains "AC8b pre-tf-apply --unseal-only skips IAM cleanly when GCP reports GSA does not exist" \
      "${TMP_DIR}/unseal-nogsa.out" "does not exist yet (Terraform module.data will bind on tf-apply)"
  else
    cat "${TMP_DIR}/unseal-nogsa.out" >&2
    bad "AC8b pre-tf-apply --unseal-only failed when GSA was absent"
  fi

  # AC8c: --unseal-only (--allow-missing-gsa) fails closed on PERMISSION_DENIED / UNAUTHENTICATED
  PERM_DENIED_BIN="${TMP_DIR}/perm-denied-bin"
  mkdir -p "$PERM_DENIED_BIN"
  cat > "${PERM_DENIED_BIN}/gcloud" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = "secrets" ] && [ "\${2:-}" = "add-iam-policy-binding" ] && [ "\${3:-}" = "hugo-google-oidc-client-secret" ]; then
  echo "ERROR: (gcloud.secrets.add-iam-policy-binding) PERMISSION_DENIED: Permission 'secretmanager.secrets.setIamPolicy' denied on resource" >&2
  exit 1
fi
exec "${STUB_BIN}/gcloud" "\$@"
EOF
  chmod +x "${PERM_DENIED_BIN}/gcloud"
  set +e
  TEST_CALL_LOG="$CALL_LOG" \
  TEST_SECRETS_DIR="$SEAL_GSM" \
  SEALED_GOOGLE_OIDC_SECRET_FILE="$SEALED_B64" \
  SEAL_GOOGLE_OIDC_CLIENT_ID_FILE="$SEAL_CID_FILE" \
  SUMMARY_OUT="$SUMMARY_FILE" \
  GCLOUD_BIN="${PERM_DENIED_BIN}/gcloud" \
    bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" --unseal-only >"${TMP_DIR}/unseal-denied.out" 2>&1
  rc_ac8c=$?
  set -e
  assert_eq "AC8c --unseal-only fails closed on PERMISSION_DENIED from add-iam-policy-binding" "$rc_ac8c" "1"
  assert_contains "AC8c surfaces redacted PERMISSION_DENIED stderr" "${TMP_DIR}/unseal-denied.out" "PERMISSION_DENIED"

  # AC8d: post-deploy reconcile_cloud_google_oidc uses --strict and fails closed even on missing GSA
  set +e
  TEST_CALL_LOG="$CALL_LOG" \
  TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
  TEST_OIDC_PATCH_LOG="$OIDC_PATCH_LOG" \
  CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
  RELEASE_JSON="$REL_OUT" \
  SUMMARY_OUT="$SUMMARY_FILE" \
  TF_ENVS_DIR="$FAKE_ENVS" \
  GCLOUD_BIN="${NOGSA_BIN}/gcloud" \
  TF_BIN="${FAKE_BIN}/terraform" \
  MAKE_BIN="${STUB_BIN}/make" \
  CURL_BIN="${STUB_BIN}/curl" \
  HUGO_BIN="${STUB_BIN}/hugo" \
    bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
      --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"${TMP_DIR}/reconcile-strict-iam.out" 2>&1
  rc_ac8d=$?
  set -e
  assert_eq "AC8d reconcile_cloud_google_oidc (--strict) fails closed when GSA does not exist" "$rc_ac8d" "1"
  assert_contains "AC8d prints missing-GSA stderr in --strict mode" "${TMP_DIR}/reconcile-strict-iam.out" "does not exist"
else
  cat "$SEAL_OUT" >&2
  bad "AC8 --seal-bootstrap-only failed"
fi

# ---------------------------------------------------------------------------
# AC9: deploy.sh --seed ephemeral Pod + Secret path for distroless bootstrap env
# ---------------------------------------------------------------------------
SEED_TEST_DIR="${TMP_DIR}/seed-pod-test"
mkdir -p "${SEED_TEST_DIR}/bin"
SEED_KLOG="${SEED_TEST_DIR}/kubectl.log"
SEED_APPLIED="${SEED_TEST_DIR}/applied.ndjson"
: > "$SEED_KLOG"
: > "$SEED_APPLIED"

cat > "${SEED_TEST_DIR}/bin/kubectl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
echo "KUBECTL $*" >> "$SEED_KLOG"
case " $* " in
  *" get deployment hugo-cloud-api -o json "*)
    cat <<'JSON'
{"spec":{"template":{"spec":{"serviceAccountName":"hugo-cloud-api","securityContext":{"runAsNonRoot":true},"containers":[{"name":"hugo-cloud-api","image":"us-central1-docker.pkg.dev/hugo-517401/hugo/hugo-cloud@sha256:1111111111111111111111111111111111111111111111111111111111111111","args":["serve","--role","api"],"envFrom":[{"configMapRef":{"name":"hugo-config"}}],"livenessProbe":{"httpGet":{"path":"/healthz","port":"http"}},"ports":[{"name":"http","containerPort":8080}]}]}}}}
JSON
    exit 0
    ;;
  *" apply "*|*" --save-config "*)
    echo "error: forbidden kubectl apply/--save-config for ephemeral seed secret: $*" >&2
    exit 99
    ;;
  *" create -f - "*)
    cat >> "$SEED_APPLIED"
    printf '\n' >> "$SEED_APPLIED"
    exit 0
    ;;
  *" get pod "*" -o jsonpath="*"phase"*)
    printf '%s' "${SEED_TEST_POD_PHASE:-Succeeded}"
    exit 0
    ;;
  *" logs "*)
    printf 'seeded dev admin + org acme\n'
    exit 0
    ;;
esac
exit 0
EOF
chmod +x "${SEED_TEST_DIR}/bin/kubectl"

SEED_PW="SuperSecretBootstrapAdminPass-42!"
if SEED_KLOG="$SEED_KLOG" \
SEED_APPLIED="$SEED_APPLIED" \
KUBECTL_BIN="${SEED_TEST_DIR}/bin/kubectl" \
HUGO_BOOTSTRAP_ADMIN_PASSWORD="$SEED_PW" \
HUGO_BOOTSTRAP_ADMIN_EMAIL="admin@hugoai.smldev.net" \
HUGO_GOOGLE_OIDC_CLIENT_ID="358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com" \
SEED_POD_POLL_INTERVAL_SEC="0" \
  bash "${ROOT_DIR}/scripts/deploy/deploy.sh" \
    --seed --env dev --no-impersonate --tf-outputs "${DIAG_DIR}/tf-outputs.json" >"${SEED_TEST_DIR}/seed.out" 2>&1; then
  assert_not_contains "AC9 bootstrap admin password never passed on kubectl argv" "$SEED_KLOG" "$SEED_PW"
  assert_not_contains "AC9 never uses kubectl apply for ephemeral seed secret/pod" "$SEED_KLOG" " apply "
  assert_not_contains "AC9 never passes --save-config for ephemeral seed secret" "$SEED_KLOG" "--save-config"
  assert_contains "AC9 creates ephemeral seed resources via kubectl create -f -" "$SEED_KLOG" " create -f -"
  assert_contains "AC9 ephemeral seed pod is cleaned up" "$SEED_KLOG" "delete pod hugo-cloud-seed-"
  assert_contains "AC9 ephemeral seed secret is cleaned up" "$SEED_KLOG" "delete secret hugo-seed-env-"
  if python3 - "$SEED_APPLIED" "$SEED_PW" <<'PY'; then
import json, sys
objs = [json.loads(line) for line in open(sys.argv[1], encoding="utf-8") if line.strip()]
kinds = {o["kind"]: o for o in objs}
sec = kinds["Secret"]
assert sec["stringData"]["HUGO_BOOTSTRAP_ADMIN_PASSWORD"] == sys.argv[2]
assert sec["stringData"]["HUGO_BOOTSTRAP_ADMIN_EMAIL"] == "admin@hugoai.smldev.net"
pod = kinds["Pod"]
assert pod["spec"]["restartPolicy"] == "Never"
assert pod["spec"]["serviceAccountName"] == "hugo-cloud-api"
c = pod["spec"]["containers"][0]
assert c["args"] == ["seed", "--env", "dev"]
assert "livenessProbe" not in c and "ports" not in c
assert {"secretRef": {"name": sec["metadata"]["name"]}} in c["envFrom"]
PY
    ok "AC9 deploy.sh --seed runs ephemeral distroless seed pod with stdin Secret envFrom"
  else
    bad "AC9 deploy.sh --seed runs ephemeral distroless seed pod with stdin Secret envFrom"
  fi
else
  cat "${SEED_TEST_DIR}/seed.out" >&2
  bad "AC9 deploy.sh --seed ephemeral pod path failed"
fi

# AC9b: deploy.sh --seed traps INT and TERM and deletes ephemeral Pod + Secret on SIGTERM
assert_contains "AC9b deploy.sh traps INT for seed resource cleanup" "${ROOT_DIR}/scripts/deploy/deploy.sh" "trap 'cleanup_seed_resources; exit 130' INT"
assert_contains "AC9b deploy.sh traps TERM for seed resource cleanup" "${ROOT_DIR}/scripts/deploy/deploy.sh" "trap 'cleanup_seed_resources; exit 143' TERM"
SEED_TERM_KLOG="${SEED_TEST_DIR}/kubectl-term.log"
SEED_TERM_APPLIED="${SEED_TEST_DIR}/applied-term.ndjson"
: > "$SEED_TERM_KLOG"
: > "$SEED_TERM_APPLIED"
SEED_KLOG="$SEED_TERM_KLOG" \
SEED_APPLIED="$SEED_TERM_APPLIED" \
SEED_TEST_POD_PHASE="Running" \
KUBECTL_BIN="${SEED_TEST_DIR}/bin/kubectl" \
HUGO_BOOTSTRAP_ADMIN_PASSWORD="$SEED_PW" \
HUGO_BOOTSTRAP_ADMIN_EMAIL="admin@hugoai.smldev.net" \
SEED_POD_POLL_INTERVAL_SEC="1" \
  bash "${ROOT_DIR}/scripts/deploy/deploy.sh" \
    --seed --env dev --no-impersonate --tf-outputs "${DIAG_DIR}/tf-outputs.json" >"${SEED_TEST_DIR}/seed-term.out" 2>&1 &
seed_bg_pid=$!
for _ in $(seq 1 50); do
  if grep -q "get pod hugo-cloud-seed-" "$SEED_TERM_KLOG" 2>/dev/null; then
    break
  fi
  sleep 0.1
done
kill -TERM "$seed_bg_pid" 2>/dev/null || true
set +e
wait "$seed_bg_pid"
rc_ac9b=$?
set -e
assert_eq "AC9b SIGTERM exits cleanly with 143" "$rc_ac9b" "143"
assert_contains "AC9b SIGTERM cleans up ephemeral seed pod" "$SEED_TERM_KLOG" "delete pod hugo-cloud-seed-"
assert_contains "AC9b SIGTERM cleans up ephemeral seed secret" "$SEED_TERM_KLOG" "delete secret hugo-seed-env-"

# ---------------------------------------------------------------------------
# AC10: cloud_ready.sh passes blobs/plugins TF outputs & 60-vertex.sh falls back to Secret Manager
# ---------------------------------------------------------------------------
CLOUD_READY_TEST_DIR="${TMP_DIR}/cloud-ready-test"
mkdir -p "${CLOUD_READY_TEST_DIR}/bin" "${CLOUD_READY_TEST_DIR}/envs/dev"
cp "${DIAG_DIR}/tf-outputs.json" "${CLOUD_READY_TEST_DIR}/tf-outputs.json"
cat > "${CLOUD_READY_TEST_DIR}/bin/terraform" <<EOF
#!/usr/bin/env bash
case "\${1:-}" in -chdir=*) shift ;; esac
if [ "\${1:-}" = "output" ] && [ "\${2:-}" = "-json" ]; then
  cat "${CLOUD_READY_TEST_DIR}/tf-outputs.json"
  exit 0
fi
exit 0
EOF
chmod +x "${CLOUD_READY_TEST_DIR}/bin/terraform"
cat > "${CLOUD_READY_TEST_DIR}/bin/ready-capture.sh" <<EOF
#!/usr/bin/env bash
python3 - "\${EDGE_TF_OUTPUTS_JSON:-}" "${ROOT_DIR}/scripts/ready/cloud_context.py" > "${CLOUD_READY_TEST_DIR}/captured.txt" <<'PY'
import json, subprocess, sys
tf_json_path, ctx_script = sys.argv[1], sys.argv[2]
raw = json.load(open(tf_json_path, encoding="utf-8"))
blobs_val = (raw.get("blobs_bucket_name") or {}).get("value", "")
plugins_val = (raw.get("plugins_bucket_name") or {}).get("value", "")
print(f"BLOBS={blobs_val} PLUGINS={plugins_val}")
PY
exit 0
EOF
chmod +x "${CLOUD_READY_TEST_DIR}/bin/ready-capture.sh"
if bash "${ROOT_DIR}/scripts/deploy/cloud_ready.sh" \
  --env dev \
  --project hugo-517401 \
  --no-impersonate \
  --tf-envs-dir "${CLOUD_READY_TEST_DIR}/envs" \
  --tf-bin "${CLOUD_READY_TEST_DIR}/bin/terraform" \
  --gcloud-bin "${STUB_BIN}/gcloud" \
  --ready-script "${CLOUD_READY_TEST_DIR}/bin/ready-capture.sh" >/dev/null 2>&1; then
  assert_contains "AC10 cloud_ready.sh passes blobs_bucket_name and plugins_bucket_name from TF outputs" \
    "${CLOUD_READY_TEST_DIR}/captured.txt" "BLOBS=hugo-517401-dev-hugo-blobs PLUGINS=hugo-517401-dev-hugo-plugins"
else
  bad "AC10 cloud_ready.sh exited non-zero"
fi

# Verify 60-vertex.sh falls back to Secret Manager hugo-bifrost-vk when BIFROST_VK is unset
VERTEX_GSM="${TMP_DIR}/gsm-vertex"
mkdir -p "$VERTEX_GSM"
printf '%s' "vk-from-secret-manager-42" > "${VERTEX_GSM}/hugo-bifrost-vk"
cat > "${TMP_DIR}/vertex-models-min.json" <<'JSON'
{"schemaVersion":1,"models":[{"family":"imagen","publisher":"google","model":"imagen-3.0-generate-002","status":"enabled"}]}
JSON
VERTEX_MOCK_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
python3 - "$VERTEX_MOCK_PORT" >"${TMP_DIR}/vertex-mock.log" 2>&1 <<'PY' &
import http.server, json, sys
port = int(sys.argv[1])
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/v1/models" and self.headers.get("x-bf-vk") == "vk-from-secret-manager-42":
            body = json.dumps({"data": [{"id": "vertex/imagen-3.0-generate-002"}]}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(401)
            self.end_headers()
    def log_message(self, *args): pass
srv = http.server.HTTPServer(("127.0.0.1", port), H)
srv.timeout = 10
srv.handle_request()
PY
VERTEX_MOCK_PID=$!
sleep 0.3
if ENV=dev PROJECT=hugo-517401 NO_IMPERSONATE=1 \
  TEST_CALL_LOG="$CALL_LOG" TEST_SECRETS_DIR="$VERTEX_GSM" \
  GCLOUD_BIN="${STUB_BIN}/gcloud" \
  VERTEX_MODELS_FILE="${TMP_DIR}/vertex-models-min.json" \
  INFERENCE_BIFROST_URL="http://127.0.0.1:${VERTEX_MOCK_PORT}" \
  BIFROST_VK="" INFERENCE_BIFROST_VK="" BIFROST_VERTEX_VK="" BIFROST_LOCAL_DEV_VK="" \
  bash "${ROOT_DIR}/scripts/ready.d/60-vertex.sh" >"${TMP_DIR}/vertex-gsm.out" 2>&1; then
  assert_contains "AC10 60-vertex.sh resolves hugo-bifrost-vk from Secret Manager" "${TMP_DIR}/vertex-gsm.out" '"ok":true'
else
  cat "${TMP_DIR}/vertex-gsm.out" >&2
  bad "AC10 60-vertex.sh failed to resolve hugo-bifrost-vk from Secret Manager"
fi
kill "$VERTEX_MOCK_PID" 2>/dev/null || true
wait "$VERTEX_MOCK_PID" 2>/dev/null || true

# ---------------------------------------------------------------------------
# AC11: Google OIDC reconciliation preserves Google JIT & idempotency (never POST fallback on 404)
# ---------------------------------------------------------------------------
OIDC_FIX_DIR="${TMP_DIR}/oidc-fix"
mkdir -p "${OIDC_FIX_DIR}/bin"
OIDC_FIX_LOG="${OIDC_FIX_DIR}/requests.log"

cat > "${OIDC_FIX_DIR}/bin/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
method="GET"
body=""
data_arg=""
url=""
while [ $# -gt 0 ]; do
  case "$1" in
    -X) method="$2"; shift 2 ;;
    -o) body="$2"; shift 2 ;;
    --data|--data-binary) data_arg="$2"; shift 2 ;;
    -K|-H|-w|--max-time|-D) shift 2 ;;
    -*) shift ;;
    *) url="$1"; shift ;;
  esac
done
payload=""
if [[ "$data_arg" == @* ]]; then
  payload="$(cat "${data_arg#@}")"
fi
printf '%s %s %s\n' "$method" "$url" "$payload" >> "${TEST_OIDC_REQ_LOG}"
if [[ "$url" == *"/api/v1/oidc-providers"* ]]; then
  if [ "$method" = "GET" ]; then
    [ -n "$body" ] && [ "$body" != "/dev/null" ] && printf '%s\n' "${TEST_OIDC_LIST_JSON}" > "$body"
    printf '200'
    exit 0
  fi
  if [ "$method" = "PATCH" ]; then
    if [ "${TEST_OIDC_PATCH_404:-0}" = "1" ]; then
      [ -n "$body" ] && [ "$body" != "/dev/null" ] && printf '{"code":"not_found"}\n' > "$body"
      printf '404'
      exit 0
    fi
    [ -n "$body" ] && [ "$body" != "/dev/null" ] && printf '{"id":"%s","idp":"google"}\n' "${url##*/}" > "$body"
    printf '200'
    exit 0
  fi
  printf '500'
  exit 0
fi
if [[ "$url" == *"/api/v1/auth/providers"* ]]; then
  if [ -n "$body" ] && [ "$body" != "/dev/null" ]; then
    default_auth_json='{"items":[{"idp":"google","provider_preset":"google","jit_provision":true}]}'
    printf '%s\n' "${TEST_AUTH_PROVIDERS_JSON:-$default_auth_json}" > "$body"
  fi
  printf '%s' "${TEST_AUTH_PROVIDERS_CODE:-200}"
  exit 0
fi
printf '200'
EOF
chmod +x "${OIDC_FIX_DIR}/bin/curl"

# AC11a: Non-canonical idp=google row WITHOUT canonical 01J...281 disables stray enabled row and fails closed (never falls back to non-canonical PATCH or POST)
: > "$OIDC_FIX_LOG"
set +e
TEST_CALL_LOG="$CALL_LOG" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_REQ_LOG="$OIDC_FIX_LOG" \
TEST_OIDC_LIST_JSON='{"items":[{"id":"01J00000000000000000000999","idp":"google","issuer":"https://accounts.google.com","client_id":"old-cid","enabled":true}]}' \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${OIDC_FIX_DIR}/bin/curl" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"${OIDC_FIX_DIR}/ac11a.out" 2>&1
rc_ac11a=$?
set -e
assert_eq "AC11a missing canonical 01J...281 with only non-canonical idp=google row fails closed" "$rc_ac11a" "1"
assert_contains "AC11a disables stray enabled non-canonical idp=google row first" "$OIDC_FIX_LOG" 'PATCH http://127.0.0.1:18080/api/v1/oidc-providers/01J00000000000000000000999 {"enabled":false}'
assert_not_contains "AC11a never enables non-canonical idp=google row" "$OIDC_FIX_LOG" '"enabled": true'
assert_not_contains "AC11a never issues POST /api/v1/oidc-providers" "$OIDC_FIX_LOG" "POST "
assert_contains "AC11a explains canonical 01J...281 JIT requirement" "${OIDC_FIX_DIR}/ac11a.out" "make cloud-seed ENV=dev"

# AC11b: Duplicate enabled stray idp=google row is disabled BEFORE enabling canonical row 01J...281, then GET /api/v1/auth/providers is verified
: > "$OIDC_FIX_LOG"
if TEST_CALL_LOG="$CALL_LOG" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_REQ_LOG="$OIDC_FIX_LOG" \
TEST_OIDC_LIST_JSON='{"items":[{"id":"01J00000000000000000000281","idp":"google","issuer":"https://hugo.localtest.me/fake/idp/google","client_id":"hugo-web-google","enabled":false},{"id":"01J00000000000000000000888","idp":"google","issuer":"https://accounts.google.com","client_id":"dup","enabled":true}]}' \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${OIDC_FIX_DIR}/bin/curl" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"${OIDC_FIX_DIR}/ac11b.out" 2>&1; then
  if python3 - "$OIDC_FIX_LOG" <<'PY'; then
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
patches = [l for l in lines if l.startswith("PATCH ")]
assert len(patches) == 2, patches
assert "/01J00000000000000000000888" in patches[0] and '"enabled":false' in patches[0], patches
assert "/01J00000000000000000000281" in patches[1] and '"enabled": true' in patches[1], patches
assert not any(l.startswith("POST ") for l in lines), lines
assert any(l.startswith("GET ") and "/api/v1/auth/providers" in l for l in lines), lines
PY
    ok "AC11b disables stray duplicate idp=google row strictly before enabling canonical 01J...281 and verifies /api/v1/auth/providers"
  else
    bad "AC11b disables stray duplicate idp=google row strictly before enabling canonical 01J...281 and verifies /api/v1/auth/providers"
  fi
else
  cat "${OIDC_FIX_DIR}/ac11b.out" >&2
  bad "AC11b duplicate idp=google cleanup exited non-zero"
fi

# AC11c: Missing seeded Google row fails fast with actionable error and NEVER falls back to POST
: > "$OIDC_FIX_LOG"
set +e
TEST_CALL_LOG="$CALL_LOG" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_REQ_LOG="$OIDC_FIX_LOG" \
TEST_OIDC_LIST_JSON='{"items":[]}' \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${OIDC_FIX_DIR}/bin/curl" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"${OIDC_FIX_DIR}/ac11c.out" 2>&1
rc_ac11c=$?
set -e
assert_eq "AC11c missing seeded Google row exits 1 instead of POST fallback" "$rc_ac11c" "1"
assert_contains "AC11c error directs operator to make cloud-seed" "${OIDC_FIX_DIR}/ac11c.out" "refusing non-canonical or POST fallback"
assert_not_contains "AC11c never calls POST /api/v1/oidc-providers" "$OIDC_FIX_LOG" "POST "

# AC11d: PATCH 404 on canonical Google row fails fast with zero POST fallback
: > "$OIDC_FIX_LOG"
set +e
TEST_CALL_LOG="$CALL_LOG" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_REQ_LOG="$OIDC_FIX_LOG" \
TEST_OIDC_LIST_JSON='{"items":[{"id":"01J00000000000000000000281","idp":"google","enabled":true}]}' \
TEST_OIDC_PATCH_404=1 \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${OIDC_FIX_DIR}/bin/curl" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"${OIDC_FIX_DIR}/ac11d.out" 2>&1
rc_ac11d=$?
set -e
assert_eq "AC11d PATCH 404 exits 1 instead of POST fallback" "$rc_ac11d" "1"
assert_contains "AC11d PATCH 404 error explains provider_preset/jit_provision protection" "${OIDC_FIX_DIR}/ac11d.out" "refusing non-canonical or POST fallback"
assert_not_contains "AC11d PATCH 404 never calls POST /api/v1/oidc-providers" "$OIDC_FIX_LOG" "POST "

# AC11e: Post-PATCH GET /api/v1/auth/providers returning 200 without idp=google fails closed
: > "$OIDC_FIX_LOG"
set +e
TEST_CALL_LOG="$CALL_LOG" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_REQ_LOG="$OIDC_FIX_LOG" \
TEST_OIDC_LIST_JSON='{"items":[{"id":"01J00000000000000000000281","idp":"google","enabled":true}]}' \
TEST_AUTH_PROVIDERS_JSON='{"items":[]}' \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${OIDC_FIX_DIR}/bin/curl" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"${OIDC_FIX_DIR}/ac11e.out" 2>&1
rc_ac11e=$?
set -e
assert_eq "AC11e GET /api/v1/auth/providers 200 missing idp=google fails closed" "$rc_ac11e" "1"
assert_contains "AC11e explains missing idp=google from /api/v1/auth/providers" "${OIDC_FIX_DIR}/ac11e.out" "without idp=google"

# AC11f: Post-PATCH GET /api/v1/auth/providers returning idp=google with jit_provision=false fails closed
: > "$OIDC_FIX_LOG"
set +e
TEST_CALL_LOG="$CALL_LOG" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_REQ_LOG="$OIDC_FIX_LOG" \
TEST_OIDC_LIST_JSON='{"items":[{"id":"01J00000000000000000000281","idp":"google","enabled":true}]}' \
TEST_AUTH_PROVIDERS_JSON='{"items":[{"idp":"google","provider_preset":"generic","jit_provision":false}]}' \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${OIDC_FIX_DIR}/bin/curl" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-ready --skip-playwright >"${OIDC_FIX_DIR}/ac11f.out" 2>&1
rc_ac11f=$?
set -e
assert_eq "AC11f GET /api/v1/auth/providers 200 with jit_provision=false fails closed" "$rc_ac11f" "1"
assert_contains "AC11f explains preset/jit verification failure" "${OIDC_FIX_DIR}/ac11f.out" "jit_provision=true"

# ---------------------------------------------------------------------------
# AC12: Pre-tf-apply Terraform adoption of hugo-google-oidc-client-secret (adopt-data-secrets.sh)
# ---------------------------------------------------------------------------
ADOPT_DIR="${TMP_DIR}/adopt-data-secrets"
mkdir -p "${ADOPT_DIR}/bin" "${ADOPT_DIR}/env-pregke" "${ADOPT_DIR}/env-postgke"
ADOPT_TF_LOG="${ADOPT_DIR}/tf.log"
: > "$ADOPT_TF_LOG"

cat > "${ADOPT_DIR}/env-pregke/main.tf" <<'EOF'
module "data" {
  source = "../../modules/data"
}
provider "kubernetes" {}
EOF
cp "${ADOPT_DIR}/env-pregke/main.tf" "${ADOPT_DIR}/env-postgke/main.tf"

cat > "${ADOPT_DIR}/bin/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "describe" ] && [ "${3:-}" = "hugo-google-oidc-client-secret" ]; then
  printf 'projects/hugo-517401/secrets/hugo-google-oidc-client-secret\n'
  exit 0
fi
exit 1
EOF
chmod +x "${ADOPT_DIR}/bin/gcloud"

cat > "${ADOPT_DIR}/bin/terraform" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'TF %s\n' "$*" >> "${TEST_ADOPT_TF_LOG}"
case " $* " in
  *" state list "*)
    printf '%s\n' "${TEST_ADOPT_STATE_LIST:-}"
    exit 0
    ;;
esac
exit 0
EOF
chmod +x "${ADOPT_DIR}/bin/terraform"

# AC12a: Pre-GKE env emits declarative import block zz_adopt_data_secrets_import.tf
TEST_ADOPT_TF_LOG="$ADOPT_TF_LOG" TEST_ADOPT_STATE_LIST="" \
  bash "${ROOT_DIR}/scripts/cloud/adopt-data-secrets.sh" \
    --dir "${ADOPT_DIR}/env-pregke" --project hugo-517401 --env dev \
    --tf-bin "${ADOPT_DIR}/bin/terraform" --gcloud-bin "${ADOPT_DIR}/bin/gcloud" >/dev/null
assert_contains "AC12a pre-GKE stages declarative import to module.data manifest[HUGO_GOOGLE_OIDC_CLIENT_SECRET]" \
  "${ADOPT_DIR}/env-pregke/zz_adopt_data_secrets_import.tf" \
  'to = module.data.google_secret_manager_secret.manifest["HUGO_GOOGLE_OIDC_CLIENT_SECRET"]'
assert_contains "AC12a pre-GKE stages GCP secret resource ID" \
  "${ADOPT_DIR}/env-pregke/zz_adopt_data_secrets_import.tf" \
  'id = "projects/hugo-517401/secrets/hugo-google-oidc-client-secret"'

# AC12b: Post-GKE env runs direct terraform import when secret not yet in state
: > "$ADOPT_TF_LOG"
TEST_ADOPT_TF_LOG="$ADOPT_TF_LOG" TEST_ADOPT_STATE_LIST="module.gke.google_container_cluster.main" \
  bash "${ROOT_DIR}/scripts/cloud/adopt-data-secrets.sh" \
    --dir "${ADOPT_DIR}/env-postgke" --project hugo-517401 --env dev \
    --tf-bin "${ADOPT_DIR}/bin/terraform" --gcloud-bin "${ADOPT_DIR}/bin/gcloud" >/dev/null
assert_contains "AC12b post-GKE imports pre-existing secret into Terraform state" \
  "$ADOPT_TF_LOG" \
  'import -input=false module.data.google_secret_manager_secret.manifest["HUGO_GOOGLE_OIDC_CLIENT_SECRET"] projects/hugo-517401/secrets/hugo-google-oidc-client-secret'
assert_eq "AC12b post-GKE does not leave declarative import block file" \
  "$([ ! -e "${ADOPT_DIR}/env-postgke/zz_adopt_data_secrets_import.tf" ] && echo clean || echo dirty)" "clean"

# AC12c: Already-in-state secret is a clean no-op
: > "$ADOPT_TF_LOG"
TEST_ADOPT_TF_LOG="$ADOPT_TF_LOG" \
TEST_ADOPT_STATE_LIST=$'module.gke.google_container_cluster.main\nmodule.data.google_secret_manager_secret.manifest["HUGO_GOOGLE_OIDC_CLIENT_SECRET"]' \
  bash "${ROOT_DIR}/scripts/cloud/adopt-data-secrets.sh" \
    --dir "${ADOPT_DIR}/env-postgke" --project hugo-517401 --env dev \
    --tf-bin "${ADOPT_DIR}/bin/terraform" --gcloud-bin "${ADOPT_DIR}/bin/gcloud" >/dev/null
assert_not_contains "AC12c skips import when secret is already in Terraform state" "$ADOPT_TF_LOG" "import -input=false"

# AC12d: make/cloud/tf.mk cleans stale zz_adopt_data_secrets_import.tf and wires adopt-data-secrets.sh
assert_contains "AC12d make/cloud/tf.mk invokes adopt-data-secrets.sh" "${ROOT_DIR}/make/cloud/tf.mk" "scripts/cloud/adopt-data-secrets.sh"
assert_contains "AC12d make/cloud/deploy.mk invokes adopt-data-secrets.sh" "${ROOT_DIR}/make/cloud/deploy.mk" "scripts/cloud/adopt-data-secrets.sh"
touch "${FAKE_ENVS}/dev/zz_adopt_data_secrets_import.tf"
if TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" \
  HUGO_TF_SKIP_ADOPT=1 \
  make --no-print-directory -C "$ROOT_DIR" tf-apply \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 TF_AUTO_APPROVE=1 \
    TF_ENVS_DIR="$FAKE_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud" \
  && [ ! -e "${FAKE_ENVS}/dev/zz_adopt_data_secrets_import.tf" ]; then
  ok "AC12d tf-apply removes stale zz_adopt_data_secrets_import.tf"
else
  bad "AC12d tf-apply removes stale zz_adopt_data_secrets_import.tf"
fi

# ---------------------------------------------------------------------------
# AC13: SKIP_DEPLOY=1 initializes KUBECONFIG via make kube exactly once before GKE phases
# ---------------------------------------------------------------------------
# AC13a: SKIP_DEPLOY=1 with BOTH run_seed and run_ready_and_public_smoke calls make kube once strictly before cloud-seed & cloud_ready
: > "$CALL_LOG"
rm -f "$OIDC_PATCH_LOG"
printf '2' > "$TLS_COUNT_FILE"
if TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$INDEXED_DIR" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_OIDC_PATCH_LOG="$OIDC_PATCH_LOG" \
TEST_EXPECTED_VER="$TEST_VER" \
CLOUD_OIDC_API_URL="http://127.0.0.1:18080" \
INFERENCE_BIFROST_URL="http://127.0.0.1:18081" \
READY_SCRIPT="${STUB_BIN}/ready-ok.sh" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${STUB_BIN}/curl" \
HUGO_BIN="${STUB_BIN}/hugo" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-tls-wait --skip-playwright >"${TMP_DIR}/ac13a.out" 2>&1; then
  if python3 - "$CALL_LOG" <<'PY'; then
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
kube_idx = [i for i, l in enumerate(lines) if " kube ENV=dev" in l]
seed_idx = [i for i, l in enumerate(lines) if " cloud-seed ENV=dev" in l]
ready_idx = [i for i, l in enumerate(lines) if l.startswith("READY env=dev")]
assert len(kube_idx) == 1, f"expected exactly 1 make kube call, got {kube_idx}: {lines}"
assert seed_idx and ready_idx, f"expected cloud-seed and READY calls in {lines}"
assert kube_idx[0] < seed_idx[0] < ready_idx[0], f"order mismatch: kube={kube_idx} seed={seed_idx} ready={ready_idx}"
PY
    ok "AC13a SKIP_DEPLOY=1 initializes kubeconfig exactly once before cloud-seed and cloud_ready"
  else
    bad "AC13a SKIP_DEPLOY=1 initializes kubeconfig exactly once before cloud-seed and cloud_ready"
  fi
else
  cat "${TMP_DIR}/ac13a.out" >&2
  bad "AC13a SKIP_DEPLOY=1 seed+ready run exited non-zero"
fi

# AC13b: SKIP_DEPLOY=1 + SKIP_SEED=1 still runs make kube once before cloud_ready
: > "$CALL_LOG"
if TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$INDEXED_DIR" \
TEST_SECRETS_DIR="$TEST_SECRETS_DIR" \
TEST_EXPECTED_VER="$TEST_VER" \
INFERENCE_BIFROST_URL="http://127.0.0.1:18081" \
READY_SCRIPT="${STUB_BIN}/ready-ok.sh" \
RELEASE_JSON="$REL_OUT" \
SUMMARY_OUT="$SUMMARY_FILE" \
TF_ENVS_DIR="$FAKE_ENVS" \
GCLOUD_BIN="${STUB_BIN}/gcloud" \
TF_BIN="${FAKE_BIN}/terraform" \
MAKE_BIN="${STUB_BIN}/make" \
CURL_BIN="${STUB_BIN}/curl" \
  bash "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" \
    --skip-tf --skip-images --skip-deploy --skip-seed --skip-tls-wait --skip-playwright >"${TMP_DIR}/ac13b.out" 2>&1; then
  if python3 - "$CALL_LOG" <<'PY'; then
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
kube_idx = [i for i, l in enumerate(lines) if " kube ENV=dev" in l]
ready_idx = [i for i, l in enumerate(lines) if l.startswith("READY env=dev")]
assert len(kube_idx) == 1, f"expected exactly 1 make kube call, got {kube_idx}: {lines}"
assert ready_idx and kube_idx[0] < ready_idx[0], f"kube must run before READY: {lines}"
PY
    ok "AC13b SKIP_DEPLOY=1 + SKIP_SEED=1 initializes kubeconfig once before cloud_ready"
  else
    bad "AC13b SKIP_DEPLOY=1 + SKIP_SEED=1 initializes kubeconfig once before cloud_ready"
  fi
else
  cat "${TMP_DIR}/ac13b.out" >&2
  bad "AC13b SKIP_DEPLOY=1 + SKIP_SEED=1 ready-only run exited non-zero"
fi

# ---------------------------------------------------------------------------
# AC14: CR-041 GCP Cloud Build E2_HIGHCPU_32 dev-deploy runner, YAML, guards & fake-gcloud submit
# ---------------------------------------------------------------------------
GCP_DEV_SCRIPT="${ROOT_DIR}/scripts/cloud/gcp-dev-deploy.sh"
GCP_DEV_WORKER="${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh"
CB_DEV_YAML="${ROOT_DIR}/deploy/cloudbuild/dev-deploy.yaml"
SUBMITTER_PY="${ROOT_DIR}/scripts/cloud/cloudbuild_submit.py"

if [ -x "$GCP_DEV_SCRIPT" ] && [ -x "$GCP_DEV_WORKER" ] && [ -f "$CB_DEV_YAML" ] \
  && bash -n "$GCP_DEV_SCRIPT" && bash -n "$GCP_DEV_WORKER"; then
  ok "AC14 gcp-dev-deploy.sh & cloudbuild-dev-deploy-worker.sh are executable and syntax-valid"
else
  bad "AC14 gcp-dev-deploy.sh & cloudbuild-dev-deploy-worker.sh are executable and syntax-valid"
fi

if bash "$GCP_DEV_SCRIPT" --validate-config >/dev/null 2>&1; then
  ok "AC14 deploy/cloudbuild/dev-deploy.yaml passes --validate-config (E2_HIGHCPU_32, GCS_ONLY)"
else
  bad "AC14 deploy/cloudbuild/dev-deploy.yaml passes --validate-config (E2_HIGHCPU_32, GCS_ONLY)"
fi

DEV_GCP_DRY="${TMP_DIR}/dev-gcp-dry.out"
bash "$GCP_DEV_SCRIPT" --dry-run --project hugo-517401 --site-domain hugoai.smldev.net >"$DEV_GCP_DRY"
assert_contains "AC14 --dry-run targets E2_HIGHCPU_32" "$DEV_GCP_DRY" "machine_type:            E2_HIGHCPU_32"
assert_contains "AC14 --dry-run defaults run_live_companion_e2e=1" "$DEV_GCP_DRY" "run_live_companion_e2e:  1"
assert_contains "AC14 --dry-run archives to dev-hugo-releases bucket" "$DEV_GCP_DRY" "gs://hugo-517401-dev-hugo-releases/dev-deploy/"

if make --no-print-directory -C "$ROOT_DIR" -n dev-deploy-gcp | grep -Fq "scripts/cloud/gcp-dev-deploy.sh"; then
  ok "AC14 Makefile target dev-deploy-gcp delegates to scripts/cloud/gcp-dev-deploy.sh"
else
  bad "AC14 Makefile target dev-deploy-gcp delegates to scripts/cloud/gcp-dev-deploy.sh"
fi

set +e
bash "$GCP_DEV_SCRIPT" --env prod --dry-run >/dev/null 2>&1
rc_gcp_prod=$?
TF_VAR_edge_manage_dns_zone=true bash "$GCP_DEV_SCRIPT" --env dev --dry-run >/dev/null 2>&1
rc_gcp_dns=$?
set -e
assert_eq "AC14 gcp-dev-deploy.sh refuses ENV=prod" "$rc_gcp_prod" "2"
assert_eq "AC14 gcp-dev-deploy.sh refuses TF_VAR_edge_manage_dns_zone=true" "$rc_gcp_dns" "2"

# Fake gcloud submission with multi-platform comma delimiter + seal-pubkey copy + cancel-from-state + compute SA refusal
CB_FAKE_BIN="${TMP_DIR}/cb-fake-bin"
mkdir -p "$CB_FAKE_BIN"
CB_FAKE_LOG="${TMP_DIR}/cb-fake-gcloud.log"
: > "$CB_FAKE_LOG"
cat > "${CB_FAKE_BIN}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'GCLOUD %s\n' "$*" >> "$TEST_CB_FAKE_LOG"
case "${1:-} ${2:-} ${3:-}" in
  "auth list "*)
    printf 'deployer@hugo-517401.iam.gserviceaccount.com\n'
    ;;
  "storage cp "*)
    if [[ "$*" == *"--recursive"* ]]; then
      dst="${*: -1:1}"
      mkdir -p "$dst"
      printf -- '-----BEGIN PUBLIC KEY-----\nTEST\n-----END PUBLIC KEY-----\n' > "$dst/seal-pubkey.pem"
    fi
    ;;
  "builds submit "*)
    printf 'cb-dev-deploy-4242\n'
    ;;
  "builds log "*)
    printf '[dev-deploy-worker] PASS\n'
    ;;
  "builds describe "*)
    printf '%s\n' "${TEST_CB_BUILD_STATUS:-SUCCESS}"
    ;;
  "builds cancel "*)
    printf 'cancelled\n'
    ;;
esac
EOF
chmod +x "${CB_FAKE_BIN}/gcloud"

CB_DEV_STATE="${TMP_DIR}/cb-dev.state"
CB_DEV_ART="${TMP_DIR}/cb-dev-art"
CB_SEAL_OUT="${TMP_DIR}/cb-seal-pubkey.pem"
if TEST_CB_FAKE_LOG="$CB_FAKE_LOG" \
GCLOUD_BIN="${CB_FAKE_BIN}/gcloud" \
SEAL_PUBKEY_OUT="$CB_SEAL_OUT" \
  bash "$GCP_DEV_SCRIPT" \
    --project hugo-517401 \
    --region us-central1 \
    --site-domain hugoai.smldev.net \
    --platforms "linux/amd64,linux/arm64" \
    --state-file "$CB_DEV_STATE" \
    --artifacts-dir "$CB_DEV_ART" \
    --poll-interval 1 >/dev/null 2>&1; then
  assert_contains "AC14 submits staged tarball to Cloud Build" "$CB_FAKE_LOG" "builds submit gs://hugo-517401-hugo-ci-cache/staging/"
  assert_contains "AC14 uses custom delimiter for comma-separated _PLATFORMS" "$CB_FAKE_LOG" "--substitutions=^|^"
  assert_contains "AC14 sets default CACHE_PREFIX to /caches matching CI lifecycle" "$CB_FAKE_LOG" "_CACHE_PREFIX=gs://hugo-517401-hugo-ci-cache/caches"
  assert_contains "AC14 sets non-compute serviceAccount" "$CB_FAKE_LOG" "--service-account=projects/hugo-517401/serviceAccounts/deployer@hugo-517401.iam.gserviceaccount.com"
  assert_contains "AC14 cleans up staged source tarball after build" "$CB_FAKE_LOG" "storage rm --quiet gs://hugo-517401-hugo-ci-cache/staging/"
  assert_contains "AC14 copies downloaded seal-pubkey.pem to SEAL_PUBKEY_OUT" "$CB_SEAL_OUT" "BEGIN PUBLIC KEY"
  assert_contains "AC14 records BUILD_ID in state file" "$CB_DEV_STATE" "BUILD_ID=cb-dev-deploy-4242"
else
  bad "AC14 fake-gcloud dev-deploy submit failed"
fi

assert_contains "AC14 dev-deploy worker installs tflint in shared tools-infra cache" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "tflint_linux_amd64.zip"
assert_not_contains "AC14 dev-deploy worker does not fall back to stale playwright-chromium-v1-latest cache" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "playwright-chromium-v1-latest"
assert_contains "AC14c dev-deploy worker installs Debian 13 docker-cli package instead of daemon-only docker.io" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "apt_pkgs+=(docker-cli)"
assert_contains "AC14c dev-deploy worker validates real apt-cache policy candidate for docker-cli" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "apt-cache policy docker-cli"
assert_not_contains "AC14c dev-deploy worker never installs daemon-only docker.io under --no-install-recommends" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "apt_pkgs+=(docker.io)"
assert_contains "AC14c dev-deploy worker includes published 26.1.4 static Docker CLI binary fallback" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" 'HUGO_DOCKER_CLI_VERSION:-26.1.4'
assert_contains "AC14c dev-deploy worker downloads static Docker CLI from download.docker.com" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "https://download.docker.com/linux/static/stable/x86_64/docker-"
assert_contains "AC14c dev-deploy worker verifies host Docker daemon connectivity before Buildx setup" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "docker info >/dev/null 2>&1"
assert_contains "AC14c dev-deploy worker verifies docker-credential-gcloud in pre-flight CLI checks" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "req_tools+=(docker docker-credential-gcloud cosign)"
assert_contains "AC14c dev-deploy worker verifies Playwright Chromium executable after setup" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "chromium.executablePath()"
assert_not_contains "AC14c dev-deploy worker does not duplicate playwright --with-deps after install-deps" \
  "${ROOT_DIR}/scripts/cloud/cloudbuild-dev-deploy-worker.sh" "playwright install chromium --with-deps"

: > "$CB_FAKE_LOG"
TEST_CB_FAKE_LOG="$CB_FAKE_LOG" TEST_CB_BUILD_STATUS="WORKING" GCLOUD_BIN="${CB_FAKE_BIN}/gcloud" \
  bash "$GCP_DEV_SCRIPT" --cancel-from-state --state-file "$CB_DEV_STATE" >/dev/null 2>&1
assert_contains "AC14 --cancel-from-state cancels WORKING Cloud Build" "$CB_FAKE_LOG" "builds cancel cb-dev-deploy-4242 --project=hugo-517401 --region=us-central1"

# AC14b: unauthenticated gcloud with no GCP_SA must fail closed on --cancel-from-state (not silently return 0)
CB_UNAUTH_BIN="${TMP_DIR}/cb-unauth-bin"
mkdir -p "$CB_UNAUTH_BIN"
cat > "${CB_UNAUTH_BIN}/gcloud" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "${CB_UNAUTH_BIN}/gcloud"
set +e
GCP_SA="" GOOGLE_APPLICATION_CREDENTIALS="" CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="" \
  GCLOUD_BIN="${CB_UNAUTH_BIN}/gcloud" \
  bash "$GCP_DEV_SCRIPT" --cancel-from-state --state-file "$CB_DEV_STATE" >/dev/null 2>&1
rc_unauth_cancel=$?
set -e
if [ "$rc_unauth_cancel" -ne 0 ]; then
  ok "AC14b --cancel-from-state fails closed when gcloud has no active account and GCP_SA is unset"
else
  bad "AC14b --cancel-from-state fails closed when gcloud has no active account and GCP_SA is unset"
fi

set +e
TEST_CB_FAKE_LOG="$CB_FAKE_LOG" GCLOUD_BIN="${CB_FAKE_BIN}/gcloud" \
  bash "$GCP_DEV_SCRIPT" --service-account "123456-compute@developer.gserviceaccount.com" --state-file "$CB_DEV_STATE" --artifacts-dir "$CB_DEV_ART" >/dev/null 2>&1
rc_compute_sa=$?
set -e
if [ "$rc_compute_sa" -ne 0 ]; then
  ok "AC14 refuses default Compute Engine service account"
else
  bad "AC14 refuses default Compute Engine service account"
fi

# ---------------------------------------------------------------------------
# AC15: deploy/dev parity fixes (post-Phase-(d) CLEAN_LOGS_SINCE_SECONDS & sequential cosign sign)
# ---------------------------------------------------------------------------
assert_contains "AC15 dev-deploy.sh scopes CLEAN_LOGS_SINCE_SECONDS to post-Phase-(d) window" \
  "${ROOT_DIR}/scripts/cloud/dev-deploy.sh" "DEPLOY_COMPLETED_EPOCH"
assert_contains "AC15 images.sh runs sequential sign_image_record after builds complete" \
  "${ROOT_DIR}/scripts/release/images.sh" "sign_image_record"

# Verify sequential cosign signing runs strictly AFTER all docker buildx builds in parallel mode (-j 2).
SEQ_BIN="${TMP_DIR}/seq-bin"
mkdir -p "$SEQ_BIN"
SEQ_LOG="${TMP_DIR}/seq-order.log"
: > "$SEQ_LOG"
cat > "${SEQ_BIN}/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'DOCKER_BUILD %s\n' "$*" >> "$TEST_SEQ_LOG"
meta=""
tag=""
while [ $# -gt 0 ]; do
  case "$1" in
    --metadata-file) meta="$2"; shift 2 ;;
    --tag) tag="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -n "$meta" ]; then
  h="$(printf '%s' "$tag" | sha256sum | awk '{print $1}')"
  printf '{"containerimage.digest":"sha256:%s"}\n' "$h" > "$meta"
fi
EOF
chmod +x "${SEQ_BIN}/docker"
cat > "${SEQ_BIN}/cosign" <<'EOF'
#!/usr/bin/env bash
printf 'COSIGN_SIGN %s\n' "$*" >> "$TEST_SEQ_LOG"
EOF
chmod +x "${SEQ_BIN}/cosign"

if TEST_SEQ_LOG="$SEQ_LOG" DOCKER_BIN="${SEQ_BIN}/docker" COSIGN_BIN="${SEQ_BIN}/cosign" \
  bash "${ROOT_DIR}/scripts/release/images.sh" --push --images "hugo-cloud,hugod,web" --jobs 2 \
    --repo "us-central1-docker.pkg.dev/hugo-517401/hugo" --platforms "linux/amd64" \
    --out "${TMP_DIR}/seq-release.json" >/dev/null 2>&1; then
  if python3 - "$SEQ_LOG" <<'PY'; then
import sys
lines = [l.strip() for l in open(sys.argv[1], encoding="utf-8") if l.strip()]
builds = [i for i, l in enumerate(lines) if l.startswith("DOCKER_BUILD ")]
signs = [i for i, l in enumerate(lines) if l.startswith("COSIGN_SIGN ")]
assert len(builds) == 3 and len(signs) == 3, f"builds={len(builds)} signs={len(signs)}"
assert max(builds) < min(signs), f"cosign sign overlapped docker build: builds={builds} signs={signs}"
PY
    ok "AC15 images.sh --push --jobs 2 completes all docker builds strictly before sequential cosign signing"
  else
    bad "AC15 images.sh --push --jobs 2 completes all docker builds strictly before sequential cosign signing"
  fi
else
  bad "AC15 images.sh --push --jobs 2 failed"
fi

# AC15b: Non-interactive keyless cosign signing inside Cloud Build fetches fresh audience=sigstore OIDC ID token
SIG_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
SIG_FAKE_TOK="eyJhbGciOiJSUzI1NiJ9.eyJhdWQiOiJzaWdzdG9yZSJ9.fake-gce-sigstore-id-token-never-print"
python3 - "$SIG_PORT" "$SIG_FAKE_TOK" >"${TMP_DIR}/sig-meta.log" 2>&1 <<'PY' &
import http.server, sys
port, tok = int(sys.argv[1]), sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.headers.get("Metadata-Flavor") == "Google":
            b = tok.encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Length", str(len(b)))
            self.end_headers()
            self.wfile.write(b)
        else:
            self.send_response(403)
            self.end_headers()
    def log_message(self, *args): pass
srv = http.server.HTTPServer(("127.0.0.1", port), H)
srv.timeout = 10
srv.handle_request()
PY
SIG_SRV_PID=$!
sleep 0.2
SIG_CAPTURE="${TMP_DIR}/sig-cosign.capture"
cat > "${SEQ_BIN}/cosign-sig" <<'EOF'
#!/usr/bin/env bash
printf 'ENV_LEN=%d ARGS=%s\n' "${#SIGSTORE_ID_TOKEN}" "$*" > "$TEST_SIG_CAPTURE"
EOF
chmod +x "${SEQ_BIN}/cosign-sig"
SIG_OUT="${TMP_DIR}/sig-images.out"
if TEST_SEQ_LOG="$SEQ_LOG" TEST_SIG_CAPTURE="$SIG_CAPTURE" \
  HUGO_CLOUDBUILD=1 \
  ACTIONS_ID_TOKEN_REQUEST_URL="" \
  SIGSTORE_ID_TOKEN="" \
  HUGO_COSIGN_IDENTITY_TOKEN_URL="http://127.0.0.1:${SIG_PORT}/identity?audience=sigstore" \
  DOCKER_BIN="${SEQ_BIN}/docker" COSIGN_BIN="${SEQ_BIN}/cosign-sig" \
  bash "${ROOT_DIR}/scripts/release/images.sh" --push --images "hugod" --jobs 1 \
    --repo "us-central1-docker.pkg.dev/hugo-517401/hugo" --platforms "linux/amd64" \
    --out "${TMP_DIR}/sig-release.json" >"$SIG_OUT" 2>&1; then
  assert_contains "AC15b cosign receives fresh Sigstore ID token via SIGSTORE_ID_TOKEN env" "$SIG_CAPTURE" "ENV_LEN=${#SIG_FAKE_TOK}"
  assert_contains "AC15b cosign passes --identity-token for non-interactive Fulcio auth" "$SIG_CAPTURE" "--identity-token ${SIG_FAKE_TOK}"
  assert_not_contains "AC15b images.sh stdout/stderr never logs Sigstore ID token" "$SIG_OUT" "$SIG_FAKE_TOK"
else
  cat "$SIG_OUT" >&2
  bad "AC15b images.sh Cloud Build Sigstore OIDC ID token fetch failed"
fi
kill "$SIG_SRV_PID" 2>/dev/null || true
wait "$SIG_SRV_PID" 2>/dev/null || true

# AC15c: Real Cloud Build metadata server (no /identity endpoint, 403 generateIdToken) falls back cleanly to ephemeral Secret Manager aud=sigstore token
CB_META_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
CB_SIG_TOK="eyJhbGciOiJSUzI1NiJ9.eyJhdWQiOiJzaWdzdG9yZSJ9.ephemeral-secret-mgr-sigstore-token-never-print"
python3 - "$CB_META_PORT" "$CB_SIG_TOK" >"${TMP_DIR}/cb-meta.log" 2>&1 <<'PY' &
import base64, http.server, json, sys
port, tok = int(sys.argv[1]), sys.argv[2]
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/meta/token" and self.headers.get("Metadata-Flavor") == "Google":
            b = json.dumps({"access_token": "ya29.fake-cb-access-token"}).encode()
            self.send_response(200); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
        elif self.path == "/meta/email" and self.headers.get("Metadata-Flavor") == "Google":
            b = b"deployer@hugo-517401.iam.gserviceaccount.com"
            self.send_response(200); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
        elif self.path.startswith("/meta/identity"):
            self.send_response(404); self.end_headers()
        elif self.path == "/sm/projects/hugo-517401/secrets/hugo-cloudbuild-sigstore-token/versions/7:access" and self.headers.get("Authorization") == "Bearer ya29.fake-cb-access-token":
            b = json.dumps({"payload": {"data": base64.b64encode(tok.encode()).decode()}}).encode()
            self.send_response(200); self.send_header("Content-Length", str(len(b))); self.end_headers(); self.wfile.write(b)
        else:
            self.send_response(404); self.end_headers()
    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", "0") or 0))
        self.send_response(403); self.end_headers()
    def log_message(self, *args): pass
srv = http.server.HTTPServer(("127.0.0.1", port), H)
srv.serve_forever()
PY
CB_META_PID=$!
sleep 0.2
: > "$SIG_CAPTURE"
CB_SIG_OUT="${TMP_DIR}/cb-sig-images.out"
if TEST_SEQ_LOG="$SEQ_LOG" TEST_SIG_CAPTURE="$SIG_CAPTURE" \
  HUGO_CLOUDBUILD=1 \
  ACTIONS_ID_TOKEN_REQUEST_URL="" \
  SIGSTORE_ID_TOKEN="" \
  HUGO_GCE_METADATA_BASE="http://127.0.0.1:${CB_META_PORT}/meta" \
  HUGO_IAM_CREDENTIALS_BASE="http://127.0.0.1:${CB_META_PORT}/iam" \
  HUGO_SECRET_MANAGER_BASE="http://127.0.0.1:${CB_META_PORT}/sm" \
  HUGO_SIGSTORE_TOKEN_SECRET_VERSION="projects/hugo-517401/secrets/hugo-cloudbuild-sigstore-token/versions/7" \
  DOCKER_BIN="${SEQ_BIN}/docker" COSIGN_BIN="${SEQ_BIN}/cosign-sig" \
  bash "${ROOT_DIR}/scripts/release/images.sh" --push --images "hugod" --jobs 1 \
    --repo "us-central1-docker.pkg.dev/hugo-517401/hugo" --platforms "linux/amd64" \
    --out "${TMP_DIR}/cb-sig-release.json" >"$CB_SIG_OUT" 2>&1; then
  assert_contains "AC15c Cloud Build fallback fetches aud=sigstore token from Secret Manager version" "$SIG_CAPTURE" "--identity-token ${CB_SIG_TOK}"
  assert_not_contains "AC15c images.sh never prints Secret Manager sigstore token" "$CB_SIG_OUT" "$CB_SIG_TOK"
else
  cat "$CB_SIG_OUT" >&2
  bad "AC15c Cloud Build Secret Manager sigstore token fallback failed"
fi
kill "$CB_META_PID" 2>/dev/null || true
wait "$CB_META_PID" 2>/dev/null || true

# AC15d: canonicalize_secret_version_name replaces numeric project number with alphanumeric project ID
if python3 - "$ROOT_DIR/scripts/cloud/cloudbuild_submit.py" <<'PY'; then
import importlib.util, sys
spec = importlib.util.spec_from_file_location("cb_sub", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
got = mod.canonicalize_secret_version_name("projects/115763022108/secrets/hugo-cloudbuild-sigstore-token/versions/2", "hugo-517401")
assert got == "projects/hugo-517401/secrets/hugo-cloudbuild-sigstore-token/versions/2", got
PY
  ok "AC15d canonicalize_secret_version_name rewrites numeric project number to alphanumeric project ID"
else
  bad "AC15d canonicalize_secret_version_name rewrites numeric project number to alphanumeric project ID"
fi

printf '\nSummary: %d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
