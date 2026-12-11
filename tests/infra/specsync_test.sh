#!/usr/bin/env bash
# Acceptance tests for CON-SPEC-SYNC (spec-sync gate: code changes must change the living spec):
#   - AC1: Given a PR changing `internal/policy/` and `docs/spec/DOMAIN-FLOWS.md`, when the check runs,
#          then it passes (and fails without a matching doc, passes with >=10-word non-API trailer,
#          fails with <10-word trailer).
#   - AC2: Given a PR changing `api/openapi/paths/bots.yaml` with a `Spec-Impact: none` trailer,
#          when it runs, then it fails with `API changes cannot use Spec-Impact: none`.
#   - AC3: Given a PR editing `HUGO/spec/PRODUCT.md`, when it runs, then it fails with `pack is read-only`.
#   - AC4: Clean checkout checks, `.github/pull_request_template.md` required sections, `map.yaml`
#          schema validation, and `scripts/ci/spec-segment.sh unit` integration.
set -euo pipefail

scrub_test_env() {
  local local_vars var
  local_vars="$(git rev-parse --local-env-vars 2>/dev/null || printf 'GIT_DIR\nGIT_WORK_TREE\nGIT_INDEX_FILE\nGIT_COMMON_DIR\nGIT_OBJECT_DIRECTORY\nGIT_ALTERNATE_OBJECT_DIRECTORIES\nGIT_PREFIX\n')"
  while IFS= read -r var; do
    if [ -n "$var" ]; then
      unset "$var" || true
    fi
  done <<< "$local_vars"
  unset CI_BASE SPEC_SYNC_MESSAGE PR_BODY GITHUB_PR_BODY
}
scrub_test_env

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CHECK_SH="${ROOT}/scripts/specsync/check.sh"
MAP_YAML="${ROOT}/scripts/specsync/map.yaml"
PR_TEMPLATE="${ROOT}/.github/pull_request_template.md"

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
    fail "expected ${label} to contain: ${needle} (actual: ${haystack})"
  fi
}

assert_eq() {
  local got="$1" want="$2" label="${3:-value}"
  if [ "$got" != "$want" ]; then
    fail "expected ${label}='${want}', got '${got}'"
  fi
}

# Create a self-contained temp git repo with an `origin/main` branch and a feature branch.
init_fixture_repo() {
  local repo_dir="$1"
  mkdir -p "$repo_dir"
  git -C "$repo_dir" init -q -b main
  git -C "$repo_dir" config user.email "test@acme.test"
  git -C "$repo_dir" config user.name "Test Agent"
  mkdir -p "$repo_dir/internal/policy" "$repo_dir/docs/spec" "$repo_dir/api/openapi/paths" "$repo_dir/HUGO/spec"
  printf 'package policy\n' > "$repo_dir/internal/policy/decide.go"
  printf '# DOMAIN-FLOWS\n' > "$repo_dir/docs/spec/DOMAIN-FLOWS.md"
  printf '# SCREENS\n' > "$repo_dir/docs/spec/SCREENS.md"
  printf '# DESIGN\n' > "$repo_dir/docs/spec/DESIGN.md"
  printf 'paths: {}\n' > "$repo_dir/api/openapi/paths/bots.yaml"
  printf '# PRODUCT\n' > "$repo_dir/HUGO/spec/PRODUCT.md"
  git -C "$repo_dir" add -A
  git -C "$repo_dir" commit -q -m "base commit"
  git -C "$repo_dir" update-ref refs/remotes/origin/main HEAD
  git -C "$repo_dir" checkout -q -b t/TEST-fixture
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  printf '=== RUN   %s\n' "$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf '%s\n' "--- PASS: ${name}"
    PASS=$((PASS + 1))
  else
    printf '%s\n' "--- FAIL: ${name}"
    FAIL=$((FAIL + 1))
  fi
}

test_AC1_policy_change_with_domain_flows_passes() {
  local repo="${TMPDIR_BASE}/ac1-happy"
  init_fixture_repo "$repo"

  # 1. Happy path: internal/policy/ + docs/spec/DOMAIN-FLOWS.md -> PASS.
  printf '// policy change\n' >> "$repo/internal/policy/decide.go"
  printf '\nUpdated F2 policy flow.\n' >> "$repo/docs/spec/DOMAIN-FLOWS.md"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "[TEST-1] Update policy and DOMAIN-FLOWS"

  local out
  out="$(bash "$CHECK_SH" --repo "$repo" --map "$MAP_YAML" 2>&1)"
  assert_contains "$out" "PASS" "AC1 happy output"

  # 2. Negative path: internal/policy/ changed without matching spec/doc -> FAIL.
  local repo_missing="${TMPDIR_BASE}/ac1-missing-doc"
  init_fixture_repo "$repo_missing"
  printf '// policy change without spec\n' >> "$repo_missing/internal/policy/decide.go"
  printf '\nunrelated screen tweak\n' >> "$repo_missing/docs/spec/SCREENS.md"
  git -C "$repo_missing" add -A
  git -C "$repo_missing" commit -q -m "[TEST-2] Policy change with unrelated doc"

  local out_miss="" rc=0
  out_miss="$(bash "$CHECK_SH" --repo "$repo_missing" --map "$MAP_YAML" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || fail "expected missing matching doc to fail"
  assert_contains "$out_miss" "internal/policy/decide.go" "AC1 missing doc output"
  assert_contains "$out_miss" "docs/spec/DOMAIN-FLOWS.md" "AC1 missing doc output"

  # 3. Non-API change with valid Spec-Impact: none (>= 10 words) -> PASS.
  local repo_trailer_ok="${TMPDIR_BASE}/ac1-trailer-ok"
  init_fixture_repo "$repo_trailer_ok"
  printf '// pure internal rename\n' >> "$repo_trailer_ok/internal/policy/decide.go"
  git -C "$repo_trailer_ok" add -A
  git -C "$repo_trailer_ok" commit -q -m "[TEST-3] Rename private helper

Spec-Impact: none — Rename private helper function inside policy package with zero behavioral or contract changes."

  local out_trailer_ok
  out_trailer_ok="$(bash "$CHECK_SH" --repo "$repo_trailer_ok" --map "$MAP_YAML" 2>&1)"
  assert_contains "$out_trailer_ok" "PASS" "AC1 valid trailer output"

  # 4. Non-API change with too-short Spec-Impact: none (< 10 words) -> FAIL.
  local repo_trailer_short="${TMPDIR_BASE}/ac1-trailer-short"
  init_fixture_repo "$repo_trailer_short"
  printf '// short trailer\n' >> "$repo_trailer_short/internal/policy/decide.go"
  git -C "$repo_trailer_short" add -A
  git -C "$repo_trailer_short" commit -q -m "[TEST-4] Short trailer

Spec-Impact: none — minor internal code cleanup only"

  local out_short="" rc_short=0
  out_short="$(bash "$CHECK_SH" --repo "$repo_trailer_short" --map "$MAP_YAML" 2>&1)" || rc_short=$?
  [ "$rc_short" -ne 0 ] || fail "expected <10-word Spec-Impact: none trailer to fail"
  assert_contains "$out_short" "at least 10 words" "AC1 short trailer output"

  # 5. Non-API change with CRLF valid >=10-word Spec-Impact: none via --files ... --message-file ... -> PASS.
  local crlf_ok_msg="${TMPDIR_BASE}/ac1-crlf-ok.txt"
  printf 'Refactor helper\r\n\r\nSpec-Impact: none — Pure internal helper refactor with zero behavioral or contract changes to policy.\r\n' > "$crlf_ok_msg"
  local out_crlf_ok
  out_crlf_ok="$(bash "$CHECK_SH" --files internal/policy/decide.go --message-file "$crlf_ok_msg" --map "$MAP_YAML" 2>&1)"
  assert_contains "$out_crlf_ok" "PASS" "AC1 CRLF valid trailer output"
}

test_AC2_api_change_with_spec_impact_none_trailer_fails() {
  # 1. API path change + Spec-Impact: none trailer in commit -> FAIL with exact required message.
  local repo="${TMPDIR_BASE}/ac2-api-trailer"
  init_fixture_repo "$repo"
  printf '# bot route update\n' >> "$repo/api/openapi/paths/bots.yaml"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "[TEST-API] Change bots OpenAPI path

Spec-Impact: none — Reformatting existing OpenAPI bot paths without changing any documented runtime API behavior."

  local out="" rc=0
  out="$(bash "$CHECK_SH" --repo "$repo" --map "$MAP_YAML" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || fail "expected API change with Spec-Impact: none trailer to fail"
  assert_contains "$out" "API changes cannot use Spec-Impact: none" "AC2 commit trailer output"

  # 2. API path change + Spec-Impact: none trailer even WITH a doc update -> STILL FAIL.
  printf '\nDocumented bot route.\n' >> "$repo/docs/spec/DESIGN.md"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "[TEST-API-2] Add doc but keep forbidden trailer"

  local out_with_doc="" rc2=0
  out_with_doc="$(bash "$CHECK_SH" --repo "$repo" --map "$MAP_YAML" 2>&1)" || rc2=$?
  [ "$rc2" -ne 0 ] || fail "expected API change with Spec-Impact: none trailer to fail even when docs changed"
  assert_contains "$out_with_doc" "API changes cannot use Spec-Impact: none" "AC2 with-doc output"

  # 3. API path change + Spec-Impact: none in commit + clean --message-file -> STILL FAIL (PR body never masks commit trailer).
  local out_masked="" rc_masked=0
  out_masked="$(bash "$CHECK_SH" --repo "$repo" --map "$MAP_YAML" --message-file "$PR_TEMPLATE" 2>&1)" || rc_masked=$?
  [ "$rc_masked" -ne 0 ] || fail "expected clean --message-file not to mask commit Spec-Impact: none on API change"
  assert_contains "$out_masked" "API changes cannot use Spec-Impact: none" "AC2 masked output"

  # 4. API path change + matching doc + HTML-commented PR template hint (not an active trailer) -> PASS.
  local repo_ok="${TMPDIR_BASE}/ac2-api-ok"
  init_fixture_repo "$repo_ok"
  printf '# bot route update\n' >> "$repo_ok/api/openapi/paths/bots.yaml"
  printf '\nDocumented bot route.\n' >> "$repo_ok/docs/spec/DESIGN.md"
  git -C "$repo_ok" add -A
  git -C "$repo_ok" commit -q -m "[TEST-API-OK] Update bots OpenAPI and DESIGN.md"

  local out_ok
  out_ok="$(bash "$CHECK_SH" --repo "$repo_ok" --map "$MAP_YAML" --message-file "$PR_TEMPLATE" 2>&1)"
  assert_contains "$out_ok" "PASS" "AC2 API change with doc and PR template comment"

  # 5. API path change + PR_BODY env carrying active Spec-Impact: none -> FAIL.
  local out_env="" rc_env=0
  out_env="$(PR_BODY="Spec-Impact: none — attempting to waive an OpenAPI contract modification via PR body." bash "$CHECK_SH" --repo "$repo_ok" --map "$MAP_YAML" 2>&1)" || rc_env=$?
  [ "$rc_env" -ne 0 ] || fail "expected PR_BODY Spec-Impact: none on API change to fail"
  assert_contains "$out_env" "API changes cannot use Spec-Impact: none" "AC2 PR_BODY env output"

  # 6. CRLF line endings and `--` without space cannot bypass API Spec-Impact: none guard.
  local crlf_msg="${TMPDIR_BASE}/ac2-crlf.txt"
  printf 'Summary line\r\n\r\nSpec-Impact: none\r\n' > "$crlf_msg"
  local out_crlf="" rc_crlf=0
  out_crlf="$(bash "$CHECK_SH" --files api/openapi/paths/bots.yaml docs/spec/DESIGN.md --message-file "$crlf_msg" --map "$MAP_YAML" 2>&1)" || rc_crlf=$?
  [ "$rc_crlf" -ne 0 ] || fail "expected bare CRLF Spec-Impact: none on API change to fail"
  assert_contains "$out_crlf" "API changes cannot use Spec-Impact: none" "AC2 bare CRLF output"

  local dash_msg="${TMPDIR_BASE}/ac2-dash.txt"
  printf 'Summary line\r\nSpec-Impact: none--no space before double hyphen still counts as forbidden trailer\r\n' > "$dash_msg"
  local out_dash="" rc_dash=0
  out_dash="$(bash "$CHECK_SH" --files api/openapi/paths/bots.yaml docs/spec/DESIGN.md --message-file "$dash_msg" --map "$MAP_YAML" 2>&1)" || rc_dash=$?
  [ "$rc_dash" -ne 0 ] || fail "expected Spec-Impact: none--... on API change to fail"
  assert_contains "$out_dash" "API changes cannot use Spec-Impact: none" "AC2 none-- output"

  # 7. --files followed by --message (option parsing does not swallow subsequent CLI flags).
  local out_files_msg="" rc_files_msg=0
  out_files_msg="$(bash "$CHECK_SH" --files api/openapi/paths/bots.yaml --message "Spec-Impact: none — trying to waive an OpenAPI change via trailing --message option" --map "$MAP_YAML" 2>&1)" || rc_files_msg=$?
  [ "$rc_files_msg" -ne 0 ] || fail "expected --files followed by --message to enforce API rule"
  assert_contains "$out_files_msg" "API changes cannot use Spec-Impact: none" "AC2 --files + --message output"

  # 8. Generated API client packages (packages/api-client-ts/**, packages/hugo_api/**):
  #    - Regenerating OpenAPI + Go/TS/Dart clients + DESIGN.md passes without UI spec edits.
  #    - Standalone edits to generated client packages are API changes and cannot use Spec-Impact: none.
  local out_gen_ok
  out_gen_ok="$(bash "$CHECK_SH" --files api/openapi/paths/bots.yaml api/gen/server.gen.go packages/api-client-ts/src/index.ts packages/hugo_api/lib/api.dart docs/spec/DESIGN.md --map "$MAP_YAML" 2>&1)"
  assert_contains "$out_gen_ok" "PASS" "AC2 generated API clients with DESIGN.md"

  local out_ts_api="" rc_ts_api=0
  out_ts_api="$(bash "$CHECK_SH" --files packages/api-client-ts/src/index.ts --message "Spec-Impact: none — attempting to waive generated TypeScript API client package changes" --map "$MAP_YAML" 2>&1)" || rc_ts_api=$?
  [ "$rc_ts_api" -ne 0 ] || fail "expected packages/api-client-ts with Spec-Impact: none to fail"
  assert_contains "$out_ts_api" "API changes cannot use Spec-Impact: none" "AC2 api-client-ts API guard"

  local out_dart_api="" rc_dart_api=0
  out_dart_api="$(bash "$CHECK_SH" --files packages/hugo_api/lib/api.dart --message "Spec-Impact: none — attempting to waive generated Dart API client package changes" --map "$MAP_YAML" 2>&1)" || rc_dart_api=$?
  [ "$rc_dart_api" -ne 0 ] || fail "expected packages/hugo_api with Spec-Impact: none to fail"
  assert_contains "$out_dart_api" "API changes cannot use Spec-Impact: none" "AC2 hugo_api API guard"

  # 9. Extended living spec targets on openapi and cloud-binaries rules (e.g., EXTENSIONS.md, OBSERVABILITY.md).
  local out_ext_ok
  out_ext_ok="$(bash "$CHECK_SH" --files api/openapi/paths/plugins.yaml docs/spec/EXTENSIONS.md --map "$MAP_YAML" 2>&1)"
  assert_contains "$out_ext_ok" "PASS" "AC2 openapi EXTENSIONS.md target"

  local out_cloud_ok
  out_cloud_ok="$(bash "$CHECK_SH" --files internal/cloud/plugins/handler.go docs/spec/EXTENSIONS.md --map "$MAP_YAML" 2>&1)"
  assert_contains "$out_cloud_ok" "PASS" "AC2 cloud-binaries EXTENSIONS.md target"
}

test_AC3_editing_hugo_pack_fails_pack_is_readonly() {
  # 1. Committed edit to HUGO/spec/PRODUCT.md -> FAIL with `pack is read-only`.
  local repo="${TMPDIR_BASE}/ac3-hugo-edit"
  init_fixture_repo "$repo"
  printf '\nillegal pack edit\n' >> "$repo/HUGO/spec/PRODUCT.md"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "[TEST-HUGO] Edit frozen pack

Spec-Impact: none — Attempting to edit frozen build pack with a valid ten word reason string."

  local out="" rc=0
  out="$(bash "$CHECK_SH" --repo "$repo" --map "$MAP_YAML" 2>&1)" || rc=$?
  [ "$rc" -ne 0 ] || fail "expected HUGO/spec/PRODUCT.md edit to fail"
  assert_contains "$out" "pack is read-only" "AC3 committed edit output"
  assert_contains "$out" "HUGO/spec/PRODUCT.md" "AC3 committed edit output"

  # 2. Untracked file under HUGO/ -> FAIL with `pack is read-only`.
  local repo_untracked="${TMPDIR_BASE}/ac3-hugo-untracked"
  init_fixture_repo "$repo_untracked"
  printf 'sneaky\n' > "$repo_untracked/HUGO/spec/EXTRA.md"

  local out_untracked="" rc2=0
  out_untracked="$(bash "$CHECK_SH" --repo "$repo_untracked" --map "$MAP_YAML" 2>&1)" || rc2=$?
  [ "$rc2" -ne 0 ] || fail "expected untracked file under HUGO/ to fail"
  assert_contains "$out_untracked" "pack is read-only" "AC3 untracked output"
}

test_AC4_clean_checkout_template_and_spec_segment_integration() {
  [ -x "$CHECK_SH" ] || fail "${CHECK_SH} must exist and be executable"
  [ -f "$MAP_YAML" ] || fail "${MAP_YAML} must exist"
  [ -f "$PR_TEMPLATE" ] || fail "${PR_TEMPLATE} must exist"

  # 1. Shell syntax check on check.sh.
  bash -n "$CHECK_SH"

  # 2. PR template contains all 4 required sections.
  local tpl
  tpl="$(cat "$PR_TEMPLATE")"
  assert_contains "$tpl" "## Ticket" "PR template"
  assert_contains "$tpl" "## Spec & docs updated" "PR template"
  assert_contains "$tpl" "## Seed updated" "PR template"
  assert_contains "$tpl" "## Verify evidence" "PR template"

  # 3. Validate map.yaml structure without requiring PyYAML (zero-dependency fallback parser
  #    and parity check when PyYAML is installed).
  python3 - "$MAP_YAML" "$CHECK_SH" <<'PYEOF'
import re, sys

map_path, check_sh_path = sys.argv[1], sys.argv[2]

# Extract parse_simple_map_yaml + strip_quotes directly from check.sh so we test the live fallback parser.
src = open(check_sh_path, encoding="utf-8").read()
py_block = src.split("<<'PYEOF'\n", 1)[1].rsplit("\nPYEOF", 1)[0]
ns = {"re": re}
exec(compile(py_block, check_sh_path, "exec"), ns)
cfg = ns["parse_simple_map_yaml"](map_path)

assert isinstance(cfg, dict), "map.yaml must parse to a mapping"
assert "HUGO/**" in (cfg.get("readonly_paths") or []), "readonly_paths must include HUGO/**"
api_paths = cfg.get("api_paths") or []
for req_api in ("api/openapi/**", "api/asyncapi/**", "api/gen/**", "packages/api-client-ts/**", "packages/hugo_api/**"):
    assert req_api in api_paths, f"api_paths must include {req_api}"
rules = cfg.get("rules") or []
assert len(rules) >= 15, f"expected comprehensive map.yaml rules, got {len(rules)}"
ids = [r["id"] for r in rules]
assert len(ids) == len(set(ids)), "duplicate rule ids in map.yaml"
by_id = {r["id"]: r for r in rules}
assert "packages/api-client-ts/**" not in by_id["web-client"]["paths"], "generated TS client belongs in openapi, not web-client"
assert "packages/hugo_api/**" not in by_id["flutter-client"]["paths"], "generated Dart client belongs in openapi, not flutter-client"
for r in rules:
    assert r.get("paths"), f"rule {r['id']} missing paths"
    assert r.get("targets"), f"rule {r['id']} missing targets"

# If PyYAML is installed, verify fallback parser parity with yaml.safe_load.
try:
    import yaml  # type: ignore
except ModuleNotFoundError:
    yaml = None
if yaml is not None:
    ycfg = yaml.safe_load(open(map_path, encoding="utf-8"))
    assert cfg["readonly_paths"] == ycfg["readonly_paths"], "fallback readonly_paths mismatch"
    assert cfg["api_paths"] == ycfg["api_paths"], "fallback api_paths mismatch"
    assert cfg["rules"] == ycfg["rules"], "fallback rules mismatch"
PYEOF

  # 4. Execute check.sh with PyYAML blocked via stub PYTHONPATH to verify zero-dependency runtime path.
  local no_yaml_dir="${TMPDIR_BASE}/no-yaml"
  mkdir -p "$no_yaml_dir"
  cat > "${no_yaml_dir}/yaml.py" <<'PYEOF'
raise ModuleNotFoundError("No module named 'yaml' (blocked by test)")
PYEOF

  local out_noyaml_ok
  out_noyaml_ok="$(PYTHONPATH="${no_yaml_dir}" bash "$CHECK_SH" --files internal/policy/decide.go docs/spec/DOMAIN-FLOWS.md --map "$MAP_YAML" 2>&1)"
  assert_contains "$out_noyaml_ok" "PASS" "AC4 no-PyYAML AC1 pass"

  local out_noyaml_api="" rc_noyaml_api=0
  out_noyaml_api="$(PYTHONPATH="${no_yaml_dir}" bash "$CHECK_SH" --files api/openapi/paths/bots.yaml --message "Spec-Impact: none — attempting waiver without PyYAML installed on runner" --map "$MAP_YAML" 2>&1)" || rc_noyaml_api=$?
  [ "$rc_noyaml_api" -ne 0 ] || fail "expected no-PyYAML API guard to fail"
  assert_contains "$out_noyaml_api" "API changes cannot use Spec-Impact: none" "AC4 no-PyYAML AC2 fail"

  local out_noyaml_hugo="" rc_noyaml_hugo=0
  out_noyaml_hugo="$(PYTHONPATH="${no_yaml_dir}" bash "$CHECK_SH" --files HUGO/spec/PRODUCT.md --map "$MAP_YAML" 2>&1)" || rc_noyaml_hugo=$?
  [ "$rc_noyaml_hugo" -ne 0 ] || fail "expected no-PyYAML HUGO guard to fail"
  assert_contains "$out_noyaml_hugo" "pack is read-only" "AC4 no-PyYAML AC3 fail"

  # 5. Clean git checkout with zero changes exits 0, and --committed-only ignores unstaged edits.
  local clean_repo="${TMPDIR_BASE}/ac4-clean"
  init_fixture_repo "$clean_repo"
  local out_clean
  out_clean="$(bash "$CHECK_SH" --repo "$clean_repo" --map "$MAP_YAML" 2>&1)"
  assert_contains "$out_clean" "PASS" "AC4 clean checkout output"

  printf '// unstaged edit\n' >> "$clean_repo/internal/policy/decide.go"
  local out_committed
  out_committed="$(bash "$CHECK_SH" --repo "$clean_repo" --map "$MAP_YAML" --committed-only 2>&1)"
  assert_contains "$out_committed" "PASS" "AC4 committed-only output"

  # 6. Isolated fixture integration for scripts/ci/spec-segment.sh (lint + unit delegation).
  local seg_repo="${TMPDIR_BASE}/ac4-spec-segment"
  init_fixture_repo "$seg_repo"
  mkdir -p "${seg_repo}/scripts/ci" "${seg_repo}/scripts/specsync"
  cp "${ROOT}/scripts/ci/spec-segment.sh" "${seg_repo}/scripts/ci/spec-segment.sh"
  cp "$CHECK_SH" "${seg_repo}/scripts/specsync/check.sh"
  cp "$MAP_YAML" "${seg_repo}/scripts/specsync/map.yaml"
  chmod +x "${seg_repo}/scripts/ci/spec-segment.sh" "${seg_repo}/scripts/specsync/check.sh"
  git -C "$seg_repo" add -A
  git -C "$seg_repo" commit -q -m "install spec-segment and specsync"
  git -C "$seg_repo" update-ref refs/remotes/origin/main HEAD

  # 6a. Valid policy + DOMAIN-FLOWS change passes spec-segment.sh lint and unit.
  printf '// policy change\n' >> "${seg_repo}/internal/policy/decide.go"
  printf '\nDocumented policy flow.\n' >> "${seg_repo}/docs/spec/DOMAIN-FLOWS.md"
  git -C "$seg_repo" add -A
  git -C "$seg_repo" commit -q -m "valid policy and spec update"

  local out_seg_lint out_seg_unit
  out_seg_lint="$(cd "$seg_repo" && bash scripts/ci/spec-segment.sh lint 2>&1)"
  assert_contains "$out_seg_lint" "spec-segment:lint" "AC4 spec-segment lint"
  out_seg_unit="$(cd "$seg_repo" && bash scripts/ci/spec-segment.sh unit 2>&1)"
  assert_contains "$out_seg_unit" "PASS" "AC4 spec-segment unit pass"

  # 6b. HUGO/ edit fails spec-segment.sh unit via scripts/specsync/check.sh delegation.
  printf '\nforbidden edit\n' >> "${seg_repo}/HUGO/spec/PRODUCT.md"
  local out_seg_fail="" rc_seg_fail=0
  out_seg_fail="$(cd "$seg_repo" && bash scripts/ci/spec-segment.sh unit 2>&1)" || rc_seg_fail=$?
  [ "$rc_seg_fail" -ne 0 ] || fail "expected spec-segment.sh unit to fail on HUGO/ edit"
  assert_contains "$out_seg_fail" "pack is read-only" "AC4 spec-segment unit fail"
}

run_test test_AC1_policy_change_with_domain_flows_passes
run_test test_AC2_api_change_with_spec_impact_none_trailer_fails
run_test test_AC3_editing_hugo_pack_fails_pack_is_readonly
run_test test_AC4_clean_checkout_template_and_spec_segment_integration

printf '\nSUMMARY: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
