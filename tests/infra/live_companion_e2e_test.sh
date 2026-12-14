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
    "history_persisted",
    "billing_metered",
    "companion_logs_clean",
):
    assert s["checks"].get(key) is True, f"check {key} was not True: {s['checks']}"
assert s["billing"]["total_tokens"] > 0
assert s["billing"]["jev_decision_dip_found"] is True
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
    "hugo-companion-service",
    "99.75",
    "408",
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

echo "live_companion_e2e_test.sh: ALL PASS"
