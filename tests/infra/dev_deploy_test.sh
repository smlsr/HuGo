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
    bad "$label (got=${got!r} want=${want!r})"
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

: > "$TF_LOG"
TEST_TF_LOG="$TF_LOG" TEST_GCLOUD_LOG="$GCLOUD_LOG" \
  HUGO_TF_SKIP_ADOPT=1 \
  make --no-print-directory -C "$ROOT_DIR" tf-apply \
    ENV=dev PROJECT=hugo-517401 REGION=us-central1 NO_IMPERSONATE=1 TF_AUTO_APPROVE=1 \
    TF_ENVS_DIR="$FAKE_ENVS" TF_BIN="${FAKE_BIN}/terraform" GCLOUD_BIN="${FAKE_BIN}/gcloud"

assert_contains "AC1 tf-apply runs init + apply without impersonation" "$TF_LOG" "IMP=UNSET ARGS=-chdir=${FAKE_ENVS}/dev apply -input=false -auto-approve"
assert_not_contains "AC1 tf-apply omits impersonate_service_account" "$TF_LOG" "impersonate_service_account"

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
  echo "HTTPError 404: matched no objects" >&2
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
if [ "${1:-}" = "secrets" ] && [ "${2:-}" = "versions" ] && [ "${3:-}" = "access" ]; then
  printf '%s' "${TEST_SECRET_VALUE}"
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
hdr=""
body=""
while [ $# -gt 0 ]; do
  case "$1" in
    -D) hdr="$2"; shift 2 ;;
    -o) body="$2"; shift 2 ;;
    *) shift ;;
  esac
done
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
printf 'PNPM auth=%s ignore=%s env=%s base=%s key_len=%d %s\n' \
  "${HUGO_AUTH_MODE:-}" "${PLAYWRIGHT_IGNORE_HTTPS_ERRORS:-}" "${HUGO_ENV:-}" \
  "${PLAYWRIGHT_BASE_URL:-}" "${#SESSION_SIGNING_KEY}" "$*" >> "${TEST_CALL_LOG}"
exit 0
EOF
chmod +x "${STUB_BIN}/pnpm"

cat > "${STUB_BIN}/hugo" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
chmod +x "${STUB_BIN}/hugo"

cat > "${STUB_BIN}/ready-ok.sh" <<'EOF'
#!/usr/bin/env bash
printf 'READY env=%s base=%s no_imp=%s\n' "${HUGO_ENV:-}" "${HUGO_BASE_URL:-}" "${NO_IMPERSONATE:-}" >> "${TEST_CALL_LOG}"
exit 0
EOF
chmod +x "${STUB_BIN}/ready-ok.sh"

TEST_VER="$(BUILDINFO_ROOT="$ROOT_DIR" bash "${ROOT_DIR}/scripts/buildinfo.sh" --version)"
OUT_LOG="${TMP_DIR}/run.out"
SUMMARY_FILE="${TMP_DIR}/summary.json"
REL_OUT="${TMP_DIR}/release.json"

if ! TEST_CALL_LOG="$CALL_LOG" \
TEST_TLS_COUNT_FILE="$TLS_COUNT_FILE" \
TEST_BUCKET_CREATED_FILE="$BUCKET_CREATED_FILE" \
TEST_GCS_DIR="$INDEXED_DIR" \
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
assert_contains "AC3 phase (f) polls PROVISIONING then ACTIVE" "$OUT_LOG" "state=PROVISIONING"
assert_contains "AC3 phase (f) detects ACTIVE + HTTP 200" "$OUT_LOG" "state=ACTIVE https_healthz=200"
assert_contains "AC3 phase (f) runs cloud_ready" "$CALL_LOG" "READY env=dev base=https://hugoai.smldev.net no_imp=1"
assert_contains "AC3 phase (g) runs Playwright with dev-token and strict TLS" "$CALL_LOG" "PNPM auth=dev-token ignore=0 env=dev base=https://hugoai.smldev.net key_len=64"
assert_not_contains "AC3 signing key never printed to stdout/stderr" "$OUT_LOG" "$TEST_SECRET_VALUE"
assert_not_contains "AC3 signing key never written to summary.json" "$SUMMARY_FILE" "$TEST_SECRET_VALUE"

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

# ---------------------------------------------------------------------------
# AC5: .github/workflows/dev-deploy.yml contract and injection safety
# ---------------------------------------------------------------------------
if python3 - "${ROOT_DIR}/.github/workflows/dev-deploy.yml" <<'PY'; then
import re, sys, yaml

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    raw = fh.read()
doc = yaml.safe_load(raw)

triggers = doc.get("on") or doc.get(True)
assert isinstance(triggers, dict), "missing on: triggers"
assert "workflow_dispatch" in triggers, "missing workflow_dispatch"
assert triggers.get("push", {}).get("branches") == ["deploy/dev"], "push trigger must target deploy/dev only"
assert triggers.get("pull_request", {}).get("paths") == [".deploy/dev-trigger"], "pull_request trigger must be path-scoped"

job = doc["jobs"]["dev-deploy"]
assert job["timeout-minutes"] == 120, f"timeout-minutes={job.get('timeout-minutes')}"
conc = job["concurrency"]
assert conc["group"] == "dev-deploy-hugo-517401", f"concurrency.group={conc.get('group')}"
assert conc["cancel-in-progress"] is False, "cancel-in-progress must be false"

job_if = str(job.get("if") or "")
assert "draft == false" in job_if and "head.repo.full_name == github.repository" in job_if, f"unsafe PR guard: {job_if}"

env = job["env"]
assert env["NO_IMPERSONATE"] == "1"
assert env["CLOUD_SEED"] == "1"
assert env["TF_VAR_edge_manage_dns_zone"] == "false"
assert env["TF_VAR_edge_enable_adaptive_protection"] == "false"

auth_steps = [s for s in job["steps"] if str(s.get("uses", "")).startswith("google-github-actions/auth@")]
assert len(auth_steps) == 1, "expected exactly one google-github-actions/auth step"
assert "secrets.GCP_SA" in str(auth_steps[0].get("with", {}).get("credentials_json", ""))

for step in job["steps"]:
    run_cmd = step.get("run")
    if isinstance(run_cmd, str):
        assert not re.search(r"\$\{\{\s*(inputs|github\.event)\.", run_cmd), f"inline expression in run: {step.get('name')}"
PY
  ok "AC5 .github/workflows/dev-deploy.yml contract and safety checks pass"
else
  bad "AC5 .github/workflows/dev-deploy.yml contract and safety checks pass"
fi

printf '\nSummary: %d passed, %d failed\n' "$pass" "$fail"
[ "$fail" -eq 0 ]
