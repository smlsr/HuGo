#!/usr/bin/env bash
# Offline CI regression tests for the stored 0- LIVE E2E Companion suite (CR-039).
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

SCRIPT="$ROOT_DIR/scripts/verify-live-companion-e2e.sh"
SPEC="$ROOT_DIR/tests/e2e/specs/live-companion-e2e.spec.ts"
TMP_OUT="$(mktemp -d "${TMPDIR:-/tmp}/live-companion-e2e-test.XXXXXX")"
trap 'rm -rf "$TMP_OUT"' EXIT

echo "=== AC1: Script syntax, executable bit, and --help ==="
test -x "$SCRIPT"
test -f "$SPEC"
bash -n "$SCRIPT"
help_out="$(bash "$SCRIPT" --help)"
printf '%s\n' "$help_out" | grep -q "HUGO_BASE_URL"
printf '%s\n' "$help_out" | grep -q -- "--self-test"

echo "=== AC2: --dry-run succeeds offline without remote network calls ==="
HUGO_E2E_ARTIFACTS_DIR="$TMP_OUT/dry" bash "$SCRIPT" --dry-run

echo "=== AC3: --self-test runs offline mock E2E flow and writes verified summary.json ==="
HUGO_E2E_ARTIFACTS_DIR="$TMP_OUT/self" bash "$SCRIPT" --self-test >/dev/null
test -f "$TMP_OUT/self/summary.json"
python3 - "$TMP_OUT/self/summary.json" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    s = json.load(fh)
assert s["status"] == "passed", f"expected passed summary, got {s}"
for key in (
    "account_provisioned",
    "companion_connected",
    "prompt_identity_interpolated",
    "task1_validated",
    "task2_validated",
    "multi_step_verified",
    "confidence_verified",
    "followup_verified",
    "history_persisted",
    "billing_metered",
    "companion_logs_clean",
):
    assert s["checks"].get(key) is True, f"check {key} was not True: {s['checks']}"
assert s["billing"]["total_tokens"] > 0
assert s["billing"]["jev_decision_dip_found"] is True
assert s["pipeline"]["max_steps_taken"] >= 2
assert s["pipeline"]["task1_final_percent_complete"] == 100
assert s["pipeline"]["task1_final_confidence_pct"] > 0
assert s["pipeline"]["task2_is_followup"] is True
assert s["companion_pipeline_log"]["logs_present"] is True
assert s["companion_pipeline_log"]["max_steps_taken"] >= 2
PYEOF

python3 - "$TMP_OUT/self/companion-log-check.json" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    c = json.load(fh)
assert c["passed"] is True, c
assert c["warn_count"] == 0 and c["error_count"] == 0, c
assert c["pipeline_multi_step_ok"] is True, c
assert c["pipeline_confidence_seen"] is True, c
assert c["pipeline_percent_progression_seen"] is True, c
assert c["pipeline_followup_seen"] is True, c
PYEOF

echo "=== AC4: Makefile target verify-live-companion delegates to scripts/verify-live-companion-e2e.sh ==="
make_plan="$(make --no-print-directory -n verify-live-companion)"
printf '%s\n' "$make_plan" | grep -q "scripts/verify-live-companion-e2e.sh"

echo "=== AC5: Playwright E2E spec structure, gating, tsconfig inclusion, and typecheck ==="
python3 - "$SPEC" "$ROOT_DIR/tests/playwright/tsconfig.e2e.json" <<'PYEOF'
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as fh:
    spec_src = fh.read()
for needle in (
    "HUGO_LIVE_COMPANION_E2E",
    "runtime-status-trigger",
    "/api/v1/prompt-preview",
    "assertNoTemplateLeaks",
    "hugo_assessment",
    "hugo-companion-service",
    "Plan Alpha",
    "99.75",
    "10,?800",
    "multi_step_verified",
    "confidence_verified",
    "followup_verified",
    "pipeline-runs.json",
    "/api/v1/billing/usage",
    "jev-decision-dip",
    "playwright-evidence.json",
):
    assert needle in spec_src, f"live-companion-e2e.spec.ts missing required assertion/marker: {needle}"

with open(sys.argv[2], "r", encoding="utf-8") as fh:
    tsconfig = json.load(fh)
includes = tsconfig.get("include") or []
assert "../e2e/specs/**/*.ts" in includes, f"tests/playwright/tsconfig.e2e.json must include ../e2e/specs/**/*.ts, got {includes}"
PYEOF

if [ -x "$ROOT_DIR/tests/playwright/node_modules/.bin/tsc" ] || [ -x "$ROOT_DIR/node_modules/.bin/tsc" ]; then
  pnpm --filter playwright run typecheck
else
  echo "  (node_modules/.bin/tsc not installed in this infra-only container; skipping live tsc step here — covered by web/node segment)"
fi

echo "=== AC6: CR-041 GCP Cloud Build E2_HIGHCPU_32 Live Companion E2E runner, YAML, staging & fake-gcloud flow ==="
GCP_SCRIPT="$ROOT_DIR/scripts/cloud/gcp-live-companion-e2e.sh"
GCP_WORKER="$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
SUBMITTER="$ROOT_DIR/scripts/cloud/cloudbuild_submit.py"
CB_YAML="$ROOT_DIR/deploy/cloudbuild/live-companion-e2e.yaml"

test -x "$GCP_SCRIPT"
test -x "$GCP_WORKER"
test -x "$SUBMITTER"
test -f "$CB_YAML"
bash -n "$GCP_SCRIPT"
bash -n "$GCP_WORKER"

bash "$GCP_SCRIPT" --help | grep -q -- "--base-url"
bash "$GCP_SCRIPT" --validate-config
dry_gcp="$(bash "$GCP_SCRIPT" --dry-run --project hugo-517401 --base-url https://hugoai.smldev.net)"
printf '%s\n' "$dry_gcp" | grep -q "machine_type:[[:space:]]*E2_HIGHCPU_32"
printf '%s\n' "$dry_gcp" | grep -q "gs://hugo-517401-dev-hugo-releases/live-companion-e2e/"

make_gcp_plan="$(make --no-print-directory -n verify-live-companion-gcp)"
printf '%s\n' "$make_gcp_plan" | grep -q "scripts/cloud/gcp-live-companion-e2e.sh"

# Verify cloudbuild_submit.py stage preserves .git for buildinfo while scrubbing credentials & excluding secret files.
STAGE_REPO="$TMP_OUT/stage-repo"
mkdir -p "$STAGE_REPO/.git" "$STAGE_REPO/config" "$STAGE_REPO/node_modules/pkg" "$STAGE_REPO/artifacts"
printf 'ref: refs/heads/main\n' > "$STAGE_REPO/.git/HEAD"
cat > "$STAGE_REPO/.git/config" <<'EOF'
[core]
	repositoryformatversion = 0
[http "https://github.com/"]
	extraheader = AUTHORIZATION: basic c2VjcmV0dG9rZW4=
[remote "origin"]
	url = https://x-access-token:ghp_SecretToken1234567890@github.com/org/repo.git
[credential]
	helper = store
EOF
printf '0.1.0\n' > "$STAGE_REPO/VERSION"
printf '{"private_key":"secret"}\n' > "$STAGE_REPO/gha-creds-deadbeef.json"
printf 'SECRET=1\n' > "$STAGE_REPO/.env"
printf 'SECRET=1\n' > "$STAGE_REPO/config/local.env"
printf 'x\n' > "$STAGE_REPO/node_modules/pkg/index.js"
printf 'x\n' > "$STAGE_REPO/artifacts/old.png"

mkdir -p "$STAGE_REPO/.git/refs/heads" "$STAGE_REPO/.git/objects/info"
STAGE_TAR="$TMP_OUT/staged.tar.gz"
python3 "$SUBMITTER" stage --repo-root "$STAGE_REPO" --out "$STAGE_TAR" >/dev/null
python3 - "$STAGE_TAR" <<'PYEOF'
import sys, tarfile
with tarfile.open(sys.argv[1], "r:gz") as tf:
    names = set(tf.getnames())
    assert "./VERSION" in names and "./.git/HEAD" in names and "./.git/config" in names, names
    assert "./.git/refs" in names and "./.git/refs/heads" in names, f"empty .git/refs dropped: {names}"
    for bad in ("./gha-creds-deadbeef.json", "./.env", "./config/local.env", "./node_modules/pkg/index.js", "./artifacts/old.png"):
        assert bad not in names, f"forbidden file staged: {bad}"
    cfg_txt = tf.extractfile("./.git/config").read().decode("utf-8")
    assert "extraheader" not in cfg_txt.lower(), cfg_txt
    assert "ghp_SecretToken1234567890" not in cfg_txt, cfg_txt
    assert "x-access-token" not in cfg_txt, cfg_txt
    assert "[credential]" not in cfg_txt.lower(), cfg_txt
    assert "https://github.com/org/repo.git" in cfg_txt, cfg_txt
PYEOF

# Fake gcloud CLI round-trip for gcp-live-companion-e2e.sh (submit, stream, download artifacts, cleanup, cancel-from-state).
FAKE_GC_BIN="$TMP_OUT/fake-bin"
mkdir -p "$FAKE_GC_BIN"
FAKE_GC_LOG="$TMP_OUT/fake-gcloud.log"
: > "$FAKE_GC_LOG"
cat > "$FAKE_GC_BIN/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf 'GCLOUD %s\n' "$*" >> "$TEST_FAKE_GC_LOG"
case "${1:-} ${2:-} ${3:-}" in
  "auth list "*)
    printf 'deployer@hugo-517401.iam.gserviceaccount.com\n'
    ;;
  "storage cp "*)
    if [[ "$*" == *"--recursive"* ]]; then
      dst="${*: -1:1}"
      mkdir -p "$dst"
      printf '{"status":"passed","version":"0.1.0.1.abc1234"}\n' > "$dst/summary.json"
    fi
    ;;
  "builds submit "*)
    printf 'cb-live-e2e-9999\n'
    ;;
  "builds log "*)
    printf '[live-companion-worker] PASS\n'
    ;;
  "builds describe "*)
    printf '%s\n' "${TEST_BUILD_STATUS:-SUCCESS}"
    ;;
  "builds cancel "*)
    printf 'cancelled\n'
    ;;
esac
EOF
chmod +x "$FAKE_GC_BIN/gcloud"

CB_STATE="$TMP_OUT/live.state"
CB_ART="$TMP_OUT/downloaded-art"
TEST_FAKE_GC_LOG="$FAKE_GC_LOG" \
GCLOUD_BIN="$FAKE_GC_BIN/gcloud" \
  bash "$GCP_SCRIPT" \
    --project hugo-517401 \
    --region us-central1 \
    --base-url https://hugoai.smldev.net \
    --state-file "$CB_STATE" \
    --artifacts-dir "$CB_ART" \
    --poll-interval 1 >/dev/null

grep -Fq "builds submit gs://hugo-517401-hugo-ci-cache/staging/" "$FAKE_GC_LOG"
grep -Fq "_CACHE_PREFIX=gs://hugo-517401-hugo-ci-cache/caches" "$FAKE_GC_LOG"
grep -Fq -- "--service-account=projects/hugo-517401/serviceAccounts/deployer@hugo-517401.iam.gserviceaccount.com" "$FAKE_GC_LOG"
grep -Fq "storage rm --quiet gs://hugo-517401-hugo-ci-cache/staging/" "$FAKE_GC_LOG"
grep -Fq "BUILD_ID=cb-live-e2e-9999" "$CB_STATE"
test -f "$CB_ART/summary.json"
grep -Fq "companion_device_id" "$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
grep -Fq "gcp_logs_status" "$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
grep -Fq "companion_logs_clean" "$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
! grep -Fq "playwright-chromium-v1-latest" "$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
! grep -Fq "playwright install chromium --with-deps" "$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
grep -Fq "chromium.executablePath()" "$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
grep -Fq "verified CLIs:" "$ROOT_DIR/scripts/cloud/cloudbuild-live-companion-worker.sh"
grep -Fq -- "--since-seconds=" "$ROOT_DIR/scripts/verify-live-companion-e2e.sh"
grep -Fq "os.path.isfile(sa_raw)" "$ROOT_DIR/scripts/verify-live-companion-e2e.sh"
! grep -Fq 'if [ -z "$USER_TOKEN" ] && [ -z "$HUGO_SIGNUP_SECRET" ]' "$ROOT_DIR/scripts/verify-live-companion-e2e.sh"

: > "$FAKE_GC_LOG"
TEST_FAKE_GC_LOG="$FAKE_GC_LOG" TEST_BUILD_STATUS="WORKING" GCLOUD_BIN="$FAKE_GC_BIN/gcloud" \
  bash "$GCP_SCRIPT" --cancel-from-state --state-file "$CB_STATE" >/dev/null
grep -Fq "builds cancel cb-live-e2e-9999 --project=hugo-517401 --region=us-central1" "$FAKE_GC_LOG"

echo "live_companion_e2e_test.sh: ALL PASS"
