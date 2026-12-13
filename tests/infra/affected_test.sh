#!/usr/bin/env bash
# Acceptance tests and changed-file fixtures for INF-CI-LOCAL (scripts/ci/affected.sh, make/ci/ci.mk, .githooks/pre-push).
set -euo pipefail

# Prevent git hook and caller CI env vars (e.g. pre-push hooks or non-main CI_BASE) from poisoning temp git repos.
unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR GIT_PREFIX GIT_IMPLICIT_WORK_TREE \
  CI_BASE CI_ALL CI_SEGMENTS CI_BUDGET

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
AFFECTED="${REPO_ROOT}/scripts/ci/affected.sh"

GO_BIN="${GO:-$(command -v go 2>/dev/null || echo go)}"

PASS_COUNT=0
FAIL_COUNT=0

# Allocate a single parent temp root in the main shell so even subshell allocations are always cleaned up.
TEST_ROOT="$(mktemp -d)"
cleanup() {
  if [ -n "${TEST_ROOT:-}" ] && [ -d "$TEST_ROOT" ]; then
    rm -rf "$TEST_ROOT"
  fi
}
trap cleanup EXIT

make_tmp_dir() {
  mktemp -d "${TEST_ROOT}/case.XXXXXX"
}

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  return 1
}

assert_eq() {
  local expected="$1"
  local actual="$2"
  local label="$3"
  if [ "$expected" != "$actual" ]; then
    printf 'FAIL [%s]:\n  expected:\n%s\n  actual:\n%s\n' "$label" "$expected" "$actual" >&2
    return 1
  fi
}

assert_contains() {
  local haystack="$1"
  local needle="$2"
  local label="$3"
  if ! printf '%s' "$haystack" | grep -Fq -- "$needle"; then
    printf 'FAIL [%s]: expected output to contain %q\n--- output ---\n%s\n--------------\n' "$label" "$needle" "$haystack" >&2
    return 1
  fi
}

assert_not_contains() {
  local haystack="$1"
  local needle="$2"
  local label="$3"
  if printf '%s' "$haystack" | grep -Fq -- "$needle"; then
    printf 'FAIL [%s]: did not expect output to contain %q\n--- output ---\n%s\n--------------\n' "$label" "$needle" "$haystack" >&2
    return 1
  fi
}

init_temp_repo() {
  local dir
  dir="$(make_tmp_dir)"
  cp "${REPO_ROOT}/Makefile" "${dir}/Makefile"
  cp "${REPO_ROOT}/go.mod" "${dir}/go.mod"
  cp -R "${REPO_ROOT}/.githooks" "${dir}/.githooks"
  mkdir -p "${dir}/make" "${dir}/scripts" "${dir}/docs/spec" "${dir}/HUGO/spec"
  cp -R "${REPO_ROOT}/make/core" "${dir}/make/core"
  cp -R "${REPO_ROOT}/make/ci" "${dir}/make/ci"
  cp -R "${REPO_ROOT}/scripts/ci" "${dir}/scripts/ci"
  cp "${REPO_ROOT}/docs/spec/CICD.md" "${dir}/docs/spec/CICD.md"
  cp "${REPO_ROOT}/docs/spec/DECISIONS.md" "${dir}/docs/spec/DECISIONS.md"
  printf '# read-only pack fixture\n' >"${dir}/HUGO/spec/PRODUCT.md"

  git -C "$dir" init -q -b main
  git -C "$dir" config user.email "ci-test@acme.test"
  git -C "$dir" config user.name "HUGO CI Test"
  git -C "$dir" add -A
  git -C "$dir" commit -q -m "initial baseline"
  git -C "$dir" update-ref refs/remotes/origin/main HEAD
  git -C "$dir" checkout -q -b feature/test-branch
  printf '%s\n' "$dir"
}

run_test() {
  local name="$1"
  local rc=0
  # Avoid `if`/`||` around the subshell so Bash keeps `set -e` active inside the test body.
  set +e
  (
    set -euo pipefail
    "$name"
  )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    PASS_COUNT=$((PASS_COUNT + 1))
    printf 'PASS %s\n' "$name"
  else
    FAIL_COUNT=$((FAIL_COUNT + 1))
    printf 'FAIL %s (exit %d)\n' "$name" "$rc" >&2
  fi
}

# Verify the harness itself preserves set -e on non-final failing assertions.
verify_harness_enforces_errexit() {
  local rc=0
  local marker="${TEST_ROOT}/errexit_leaked"
  set +e
  (
    set -euo pipefail
    assert_eq "expected" "actual" "synthetic non-final failure" >/dev/null 2>&1
    touch "$marker"
  )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ] || [ -e "$marker" ]; then
    printf 'FAIL: test harness did not abort on non-final assertion failure (rc=%d)\n' "$rc" >&2
    exit 1
  fi
}

# AC-1: Given a change only under apps/web/, when scripts/ci/affected.sh runs,
# then it prints web and spec and nothing else.
test_AC1_web_only_prints_web_and_spec() {
  local expected
  expected="$(printf 'web\nspec')"

  local actual_fixture
  actual_fixture="$(printf 'apps/web/src/routes/login/route.tsx\n' | bash "$AFFECTED" --stdin)"
  assert_eq "$expected" "$actual_fixture" "AC1 fixture stdin"

  local repo
  repo="$(init_temp_repo)"
  mkdir -p "${repo}/apps/web/src"
  printf 'export const ok = true;\n' >"${repo}/apps/web/src/App.tsx"
  git -C "$repo" add apps/web/src/App.tsx
  git -C "$repo" commit -q -m "touch web only"

  local actual_git
  actual_git="$(bash "${repo}/scripts/ci/affected.sh" --base origin/main)"
  assert_eq "$expected" "$actual_git" "AC1 git diff against origin/main"
}

# AC-2: Given a change to go.mod, when scripts/ci/affected.sh runs,
# then every Go segment is printed (without triggering unrelated web/flutter/openapi/infra segments),
# while explicit scripts/ci/segments.yaml file lists stay infra-only and make/ still triggers all segments.
test_AC2_gomod_change_prints_all_go_segments() {
  local all_expected go_expected
  all_expected="$(printf 'go-core\ngo-cloud\ngo-bot\ngo-box\nweb\nextension\nflutter\nopenapi\ninfra\nspec')"
  go_expected="$(printf 'go-core\ngo-cloud\ngo-bot\ngo-box\nspec')"

  local actual_gomod
  actual_gomod="$(bash "$AFFECTED" --files go.mod)"
  for go_seg in go-core go-cloud go-bot go-box; do
    assert_contains "$actual_gomod" "$go_seg" "AC2 go.mod contains ${go_seg}"
  done
  assert_eq "$go_expected" "$actual_gomod" "AC2 go.mod triggers all Go segments + spec only"

  local repo
  repo="$(init_temp_repo)"
  local actual_segments_yaml
  actual_segments_yaml="$(cd "$repo" && bash scripts/ci/affected.sh --files scripts/ci/segments.yaml)"
  assert_eq "$(printf 'infra\nspec')" "$actual_segments_yaml" "AC2 explicit segments.yaml file list stays infra + spec without diff context"

  local actual_make
  actual_make="$(bash "$AFFECTED" --files make/ci/ci.mk)"
  assert_eq "$all_expected" "$actual_make" "AC2 make/ triggers all segments"

  printf '\n// comment\n' >>"${repo}/go.mod"
  git -C "$repo" add go.mod
  git -C "$repo" commit -q -m "touch go.mod"

  local actual_git
  actual_git="$(bash "${repo}/scripts/ci/affected.sh" --base origin/main)"
  assert_eq "$go_expected" "$actual_git" "AC2 git diff go.mod triggers all Go segments + spec only"
}

# AC-3: Given a failing unit test in one segment, when make ci-local runs,
# then it exits non-zero and names the segment and the command to rerun.
test_AC3_failing_unit_test_exits_nonzero_and_names_segment_and_rerun() {
  local repo
  repo="$(init_temp_repo)"
  mkdir -p "${repo}/internal/mcp"
  cat >"${repo}/internal/mcp/failing_test.go" <<'GOEOF'
package mcp

import "testing"

func TestIntentionalFailure(t *testing.T) {
	t.Fatal("intentional unit failure for AC3")
}
GOEOF
  git -C "$repo" add internal/mcp/failing_test.go
  git -C "$repo" commit -q -m "add failing unit test in go-bot"

  local out rc
  set +e
  out="$(cd "$repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    make --no-print-directory ci-local GO="$GO_BIN" 2>&1)"
  rc=$?
  set -e

  if [ "$rc" -eq 0 ]; then
    printf 'FAIL [AC3]: expected make ci-local to exit non-zero on failing unit test\n%s\n' "$out" >&2
    return 1
  fi
  assert_contains "$out" "go-bot" "AC3 names failing segment"
  assert_contains "$out" "Rerun segment: make ci-local SEGMENTS=go-bot" "AC3 names rerun segment command"
  assert_contains "$out" "Rerun command: bash scripts/ci/go-segment.sh unit" "AC3 names rerun phase command"
  assert_contains "$out" "intentional unit failure for AC3" "AC3 includes failing test output"

  # Fix the test and verify make ci-local and make ci-fast both succeed.
  cat >"${repo}/internal/mcp/failing_test.go" <<'GOEOF'
package mcp

import "testing"

func TestPassingAfterFix(t *testing.T) {}
GOEOF
  git -C "$repo" add internal/mcp/failing_test.go
  git -C "$repo" commit -q -m "fix unit test in go-bot"

  local pass_out
  pass_out="$(cd "$repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    make --no-print-directory ci-local GO="$GO_BIN" 2>&1)"
  assert_contains "$pass_out" "All 2 segment(s) passed." "AC3 passing ci-local"

  local fast_out
  fast_out="$(cd "$repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    make --no-print-directory ci-fast GO="$GO_BIN" 2>&1)"
  assert_contains "$fast_out" "mode=fast" "AC3 ci-fast runs in fast mode"
  assert_contains "$fast_out" "All 2 segment(s) passed." "AC3 passing ci-fast"
}

# AC-4: Fixture matrix of changed-file lists -> expected segments, dotfile globs, fail-closed git checks,
# openapi-sync & shared package runners, hook installation, and HUGO/ read-only guard.
test_AC4_segment_fixtures_hooks_and_flags() {
  local -a fixture_cases=(
    "internal/mcp/registry/server.go|go-bot,spec"
    "examples/skills/linkedin-post/manifest.json|go-bot,spec"
    "cmd/hugo-cloud/main.go|go-cloud,spec"
    "internal/box/exec/exec.go|go-box,spec"
    "pkg/ports/bot.go|go-core,spec"
    "seed/manifests/001-accounts.yaml|go-core,go-cloud,spec"
    "fixtures/data/llm/chat.json|go-core,go-cloud,go-bot,go-box,web,infra,spec"
    "fixtures/data/engines/openai/text_stream.sse|go-core,go-cloud,go-bot,go-box,spec"
    "apps/extension/src/core/bg.ts|extension,spec"
    "apps/hugo_app/lib/main.dart|flutter,spec"
    "api/openapi/paths/bots.yaml|openapi,spec"
    "api/oapi-codegen.yaml|go-core,openapi,spec"
    "scripts/events/gen.go|go-core,openapi,spec"
    "deploy/compose/docker-compose.yaml|infra,spec"
    "scripts/stack/wait.sh|infra,spec"
    "scripts/build/manifest.sh|infra,spec"
    "scripts/buildinfo/stamp.sh|infra,spec"
    "config/local.env.example|infra,spec"
    "config/casbin/policy.csv|go-cloud,spec"
    ".github/workflows/fast.yml|infra,spec"
    "./.github/CODEOWNERS|infra,spec"
    ".cursor/rules/hugo/00-core.mdc|spec"
    "packages/api-client-ts/src/index.ts|web,extension,spec"
    "tooling/buildinfo.mjs|web,extension,infra,spec"
    "docs/spec/CICD.md|spec"
    "apps/web/src/App.tsx internal/cloud/api/bots/handler.go|go-cloud,web,spec"
    "cmd/hugo-boxd/main.go api/openapi/hugo.v1.yaml|go-box,openapi,spec"
  )

  for entry in "${fixture_cases[@]}"; do
    local files_part="${entry%%|*}"
    local expected_csv="${entry#*|}"
    local expected_lines
    expected_lines="$(printf '%s' "$expected_csv" | tr ',' '\n')"

    # shellcheck disable=SC2086
    local actual
    actual="$(bash "$AFFECTED" --files $files_part)"
    assert_eq "$expected_lines" "$actual" "AC4 fixture (${files_part})"
  done

  # Empty file list yields empty output.
  local empty_out
  empty_out="$(printf '' | bash "$AFFECTED" --stdin)"
  assert_eq "" "$empty_out" "AC4 empty input prints nothing"

  # --json outputs a valid JSON array.
  local json_out
  json_out="$(bash "$AFFECTED" --json --files apps/web/index.html)"
  assert_eq '["web", "spec"]' "$json_out" "AC4 --json output"

  # --all prints all 10 segments.
  local all_count
  all_count="$(bash "$AFFECTED" --all | wc -l | tr -d '[:space:]')"
  assert_eq "10" "$all_count" "AC4 --all prints 10 segments"

  # Fail closed when base ref does not exist (both --base, CI_BASE env var, and run.sh --base).
  local repo
  repo="$(init_temp_repo)"

  local bad_base_out bad_base_rc
  set +e
  bad_base_out="$(bash "${repo}/scripts/ci/affected.sh" --base refs/heads/does-not-exist 2>&1)"
  bad_base_rc=$?
  set -e
  if [ "$bad_base_rc" -eq 0 ]; then
    fail "AC4 expected affected.sh to fail closed for missing --base ref"
  fi
  assert_contains "$bad_base_out" "cannot resolve base ref" "AC4 missing --base diagnostic"

  local bad_env_out bad_env_rc
  set +e
  bad_env_out="$(CI_BASE=refs/heads/does-not-exist bash "${repo}/scripts/ci/affected.sh" 2>&1)"
  bad_env_rc=$?
  set -e
  if [ "$bad_env_rc" -eq 0 ]; then
    fail "AC4 expected affected.sh to fail closed for explicit invalid CI_BASE env var"
  fi
  assert_contains "$bad_env_out" "cannot resolve base ref" "AC4 invalid CI_BASE diagnostic"

  local bad_run_out bad_run_rc
  set +e
  bad_run_out="$(cd "$repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    bash scripts/ci/run.sh --base refs/heads/does-not-exist 2>&1)"
  bad_run_rc=$?
  set -e
  if [ "$bad_run_rc" -eq 0 ]; then
    fail "AC4 expected run.sh --base refs/heads/does-not-exist to exit non-zero"
  fi
  assert_contains "$bad_run_out" "cannot resolve base ref" "AC4 run.sh propagates affected.sh failure"

  # Verify .githooks/pre-push delegates to prepush-gate.sh, `make hooks` configures core.hooksPath
  # unconditionally (even under CI=true / GITHUB_ACTIONS=true), `.githooks/pre-push` cleanly no-ops
  # on GitHub runners or HUGO_SKIP_PREPUSH_GATE=1, affected.sh auto-installs hooks, train/help targets
  # stay wired, and the CI helper scripts ship passing selftests.
  local hook_path hooks_repo hooks_out hook_affected_out ci_hooks_out hook_noop_out hook_selftest_out train_selftest_out help_out stub_dir
  hook_path="${REPO_ROOT}/.githooks/pre-push"
  assert_contains "$(cat "$hook_path")" "scripts/ci/prepush-gate.sh" "AC4 .githooks/pre-push delegates to prepush-gate.sh"

  hooks_repo="$(init_temp_repo)"
  hooks_out="$(cd "$hooks_repo" && make --no-print-directory hooks 2>&1)"
  assert_eq ".githooks" "$(git -C "$hooks_repo" config --local --get core.hooksPath)" "AC4 make hooks configures core.hooksPath"
  assert_contains "$hooks_out" "core.hooksPath=.githooks" "AC4 make hooks reports first-time installation"

  git -C "$hooks_repo" config --local --unset core.hooksPath
  hook_affected_out="$(cd "$hooks_repo" && bash scripts/ci/affected.sh --files docs/spec/CICD.md 2>&1)"
  assert_eq "spec" "$hook_affected_out" "AC4 affected.sh still resolves spec after hook auto-install"
  assert_eq ".githooks" "$(git -C "$hooks_repo" config --local --get core.hooksPath)" "AC4 affected.sh auto-installs core.hooksPath"

  git -C "$hooks_repo" config --local --unset core.hooksPath
  ci_hooks_out="$(cd "$hooks_repo" && CI=true GITHUB_ACTIONS=true make --no-print-directory hooks 2>&1)"
  assert_eq ".githooks" "$(git -C "$hooks_repo" config --local --get core.hooksPath)" "AC4 make hooks still configures core.hooksPath under CI=true GITHUB_ACTIONS=true"
  assert_contains "$ci_hooks_out" "core.hooksPath=.githooks" "AC4 make hooks reports installation under CI=true"

  hook_noop_out="$(cd "$hooks_repo" && CI=true GITHUB_ACTIONS=true bash .githooks/pre-push 2>&1)"
  assert_eq "" "$hook_noop_out" "AC4 .githooks/pre-push cleanly no-ops on GitHub runners"
  hook_noop_out="$(cd "$hooks_repo" && HUGO_SKIP_PREPUSH_GATE=1 bash .githooks/pre-push 2>&1)"
  assert_eq "" "$hook_noop_out" "AC4 .githooks/pre-push honors HUGO_SKIP_PREPUSH_GATE=1"

  # Verify write_ci_local_stamp guards in scripts/ci/run.sh:
  #  - writes .hugo-ci-local-ok when affected legitimately returns 0 segments against origin/main
  #  - skips writing when SEGMENTS is overridden, CI_BASE != origin/main, or tracked files are dirty
  #  - writes head_sha, head_tree_oid, base_sha, and merge_tree_oid on clean full run against origin/main
  local stamp_repo stamp_file stamp_out
  stamp_repo="$(init_temp_repo)"
  stamp_file="$(git -C "$stamp_repo" rev-parse --git-path .hugo-ci-local-ok)"
  case "$stamp_file" in
    /*) ;;
    *) stamp_file="${stamp_repo}/${stamp_file}" ;;
  esac
  rm -f "$stamp_file"

  # 1. Clean 0-segment noop run against origin/main MUST write stamp (does not block valid noop pushes).
  stamp_out="$(cd "$stamp_repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    bash scripts/ci/run.sh --mode full 2>&1)"
  [ -f "$stamp_file" ] || fail "AC4 expected run.sh to write .hugo-ci-local-ok on clean 0-segment run against origin/main (${stamp_out})"
  assert_contains "$(cat "$stamp_file")" "head_sha=$(git -C "$stamp_repo" rev-parse HEAD)" "AC4 0-segment stamp records head_sha"
  assert_contains "$(cat "$stamp_file")" "head_tree_oid=$(git -C "$stamp_repo" rev-parse 'HEAD^{tree}')" "AC4 0-segment stamp records head_tree_oid"

  # Add a real docs/spec change on the branch.
  printf '\n<!-- stamp test -->\n' >> "${stamp_repo}/docs/spec/CICD.md"
  git -C "$stamp_repo" add docs/spec/CICD.md
  git -C "$stamp_repo" commit -q -m "docs: touch spec for stamp checks"

  # 2. SEGMENTS override must NOT write .hugo-ci-local-ok.
  rm -f "$stamp_file"
  stamp_out="$(cd "$stamp_repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    bash scripts/ci/run.sh --mode full --segments spec 2>&1)"
  [ ! -f "$stamp_file" ] || fail "AC4 run.sh must NOT write .hugo-ci-local-ok when SEGMENTS is overridden"
  assert_contains "$stamp_out" "SEGMENTS was overridden" "AC4 run.sh logs skipped stamp for SEGMENTS override"

  # 3. Non-origin/main CI_BASE must NOT write .hugo-ci-local-ok.
  rm -f "$stamp_file"
  stamp_out="$(cd "$stamp_repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    bash scripts/ci/run.sh --mode full --base HEAD~1 2>&1)"
  [ ! -f "$stamp_file" ] || fail "AC4 run.sh must NOT write .hugo-ci-local-ok when CI_BASE != origin/main"
  assert_contains "$stamp_out" "is not origin/main" "AC4 run.sh logs skipped stamp for non-origin/main base"

  # 4. Dirty tracked file must NOT write .hugo-ci-local-ok.
  rm -f "$stamp_file"
  printf '\n<!-- uncommitted edit -->\n' >> "${stamp_repo}/docs/spec/CICD.md"
  stamp_out="$(cd "$stamp_repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    bash scripts/ci/run.sh --mode full 2>&1)"
  [ ! -f "$stamp_file" ] || fail "AC4 run.sh must NOT write .hugo-ci-local-ok when tracked files are dirty"
  assert_contains "$stamp_out" "uncommitted changes" "AC4 run.sh logs skipped stamp for dirty tracked files"
  git -C "$stamp_repo" checkout -- docs/spec/CICD.md

  # 5. Clean full run against origin/main MUST write .hugo-ci-local-ok with head_tree_oid.
  rm -f "$stamp_file"
  stamp_out="$(cd "$stamp_repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES -u ALL -u SEGMENTS -u CI_ALL -u CI_SEGMENTS -u CI_BASE -u CI_BUDGET \
    bash scripts/ci/run.sh --mode full 2>&1)"
  [ -f "$stamp_file" ] || fail "AC4 expected clean full run.sh against origin/main to write .hugo-ci-local-ok (${stamp_out})"
  assert_contains "$(cat "$stamp_file")" "head_sha=$(git -C "$stamp_repo" rev-parse HEAD)" "AC4 full stamp records head_sha"
  assert_contains "$(cat "$stamp_file")" "head_tree_oid=$(git -C "$stamp_repo" rev-parse 'HEAD^{tree}')" "AC4 full stamp records head_tree_oid"
  assert_contains "$(cat "$stamp_file")" "base_sha=$(git -C "$stamp_repo" rev-parse origin/main)" "AC4 full stamp records base_sha"

  hook_selftest_out="$(cd "$hooks_repo" && bash scripts/ci/prepush-gate.sh selftest 2>&1)"
  assert_contains "$hook_selftest_out" "prepush-gate selftest: PASS" "AC4 prepush-gate selftest passes"
  train_selftest_out="$(cd "$hooks_repo" && bash scripts/ci/build-integration-train.sh --selftest 2>&1)"
  assert_contains "$train_selftest_out" "build-integration-train selftest: PASS" "AC4 integration-train selftest passes"
  help_out="$(cd "$hooks_repo" && make --no-print-directory help 2>&1)"
  assert_contains "$help_out" "hooks" "AC4 make help advertises hooks"
  assert_contains "$help_out" "integration-train" "AC4 make help advertises integration-train"

  stub_dir="$(make_tmp_dir)"

  # Verify flutter-segment.sh bootstraps pub get before dart analyze when .dart_tool/package_config.json
  # is missing, and skips pub get on subsequent runs once package_config.json exists.
  mkdir -p "${repo}/packages/hugo_api"
  printf 'name: hugo_api\nenvironment:\n  sdk: ">=3.0.0 <4.0.0"\n' >"${repo}/packages/hugo_api/pubspec.yaml"
  cat >"${stub_dir}/dart" <<'SHEOF'
#!/usr/bin/env bash
printf 'STUB_DART_CALLED:%s:%s\n' "$(basename "$PWD")" "$*"
if [ "${1:-}" = "pub" ] && [ "${2:-}" = "get" ]; then
  mkdir -p .dart_tool
  printf '{"configVersion":2,"packages":[]}\n' > .dart_tool/package_config.json
fi
SHEOF
  chmod +x "${stub_dir}/dart"
  local dart_out dart_out2 dart_out3 dart_out4
  dart_out="$(cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/flutter-segment.sh lint apps/hugo_app 2>&1)"
  assert_eq "$(printf '%s\n' "STUB_DART_CALLED:hugo_api:pub get" "STUB_DART_CALLED:hugo_api:analyze")" "$dart_out" "AC4 flutter-segment runs dart pub get before dart analyze on fresh checkout"
  dart_out2="$(cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/flutter-segment.sh lint apps/hugo_app 2>&1)"
  assert_eq "STUB_DART_CALLED:hugo_api:analyze" "$dart_out2" "AC4 flutter-segment skips dart pub get when package_config.json is fresh"
  # When pubspec.yaml or pubspec.lock is newer than package_config.json, pub get must re-run.
  touch -t 202001010000 "${repo}/packages/hugo_api/.dart_tool/package_config.json"
  touch "${repo}/packages/hugo_api/pubspec.lock"
  dart_out3="$(cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/flutter-segment.sh lint apps/hugo_app 2>&1)"
  assert_eq "$(printf '%s\n' "STUB_DART_CALLED:hugo_api:pub get" "STUB_DART_CALLED:hugo_api:analyze")" "$dart_out3" "AC4 flutter-segment re-runs pub get when pubspec.lock is newer than package_config.json"
  dart_out4="$(cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/flutter-segment.sh lint apps/hugo_app 2>&1)"
  assert_eq "STUB_DART_CALLED:hugo_api:analyze" "$dart_out4" "AC4 flutter-segment skips pub get after touching package_config.json"

  # Verify node-segment.sh runs shared package lint even before apps/web/package.json exists.
  mkdir -p "${repo}/packages/api-client-ts"
  printf '{"name":"@hugo/api-client-ts","scripts":{"lint":"echo ok"}}\n' >"${repo}/packages/api-client-ts/package.json"
  cat >"${stub_dir}/pnpm" <<'SHEOF'
#!/usr/bin/env bash
printf 'STUB_PNPM_CALLED:%s\n' "$*"
SHEOF
  chmod +x "${stub_dir}/pnpm"
  local node_out
  node_out="$(cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/node-segment.sh lint web apps/web 2>&1)"
  assert_contains "$node_out" "STUB_PNPM_CALLED:--dir packages/api-client-ts run --if-present lint" "AC4 node-segment runs shared package lint"

  # Verify concurrent web + extension node-segment.sh runs serialize fresh pnpm install --frozen-lockfile
  # so workspace bootstrap runs exactly once without racing, and re-runs when pnpm-lock.yaml becomes newer.
  printf 'packages:\n  - "apps/web"\n  - "apps/extension"\n  - "packages/*"\n' >"${repo}/pnpm-workspace.yaml"
  printf 'lockfileVersion: "9.0"\n' >"${repo}/pnpm-lock.yaml"
  mkdir -p "${repo}/apps/web" "${repo}/apps/extension"
  printf '{"name":"web","devDependencies":{"typescript":"5.9.3"},"scripts":{"lint":"echo ok"}}\n' >"${repo}/apps/web/package.json"
  printf '{"name":"extension","devDependencies":{"typescript":"5.9.3"},"scripts":{"lint":"echo ok"}}\n' >"${repo}/apps/extension/package.json"
  local pnpm_install_log="${repo}/.pnpm-install-calls.log"
  : >"$pnpm_install_log"
  cat >"${stub_dir}/pnpm" <<SHEOF
#!/usr/bin/env bash
set -euo pipefail
if [ "\${1:-}" = "--dir" ] && [ "\${3:-}" = "install" ]; then
  printf '%s\n' "\$*" >> "${pnpm_install_log}"
  mkdir -p "\$2/node_modules" "\$2/apps/web/node_modules" "\$2/apps/extension/node_modules"
  sleep 0.2
  printf 'hoistPattern: []\n' > "\$2/node_modules/.modules.yaml"
else
  printf 'STUB_PNPM_CALLED:%s\n' "\$*"
fi
SHEOF
  chmod +x "${stub_dir}/pnpm"
  local web_log="${repo}/.web.out" ext_log="${repo}/.ext.out"
  (cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/node-segment.sh lint web apps/web >"$web_log" 2>&1) &
  local web_pid=$!
  (cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/node-segment.sh lint extension apps/extension >"$ext_log" 2>&1) &
  local ext_pid=$!
  wait "$web_pid"
  wait "$ext_pid"
  local install_count
  install_count="$(wc -l <"$pnpm_install_log" | tr -d '[:space:]')"
  assert_eq "1" "$install_count" "AC4 concurrent node-segment runs serialize pnpm install to run exactly once"
  assert_contains "$(cat "$pnpm_install_log")" "install --frozen-lockfile" "AC4 node-segment uses --frozen-lockfile when pnpm-lock.yaml exists"
  assert_contains "$(cat "$web_log")" "STUB_PNPM_CALLED:--dir apps/web run --if-present lint" "AC4 web lint runs after serialized install"
  assert_contains "$(cat "$ext_log")" "STUB_PNPM_CALLED:--dir apps/extension run --if-present lint" "AC4 extension lint runs after serialized install"

  # Staleness: when pnpm-lock.yaml is newer than node_modules/.modules.yaml, node-segment re-runs install once.
  touch -t 202001010000 "${repo}/node_modules/.modules.yaml"
  touch "${repo}/pnpm-lock.yaml"
  (cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/node-segment.sh lint web apps/web >/dev/null 2>&1)
  install_count="$(wc -l <"$pnpm_install_log" | tr -d '[:space:]')"
  assert_eq "2" "$install_count" "AC4 node-segment re-runs pnpm install when pnpm-lock.yaml is newer than .modules.yaml"
  (cd "$repo" && PATH="${stub_dir}:${PATH}" bash scripts/ci/node-segment.sh lint web apps/web >/dev/null 2>&1)
  install_count="$(wc -l <"$pnpm_install_log" | tr -d '[:space:]')"
  assert_eq "2" "$install_count" "AC4 node-segment skips pnpm install once .modules.yaml is fresh"

  # Stress-test concurrent node-segment pnpm install serialization over 10 back-to-back iterations
  # across both kernel flock(2) paths: default (flock CLI on Linux) and python3 fcntl.flock (macOS/BSD).
  local stress_mode stress_i stress_count
  for stress_mode in auto pyflock; do
    for stress_i in $(seq 1 10); do
      rm -rf "${repo}/node_modules" "${repo}/apps/web/node_modules" "${repo}/apps/extension/node_modules"
      : >"$pnpm_install_log"
      (cd "$repo" && HUGO_NODE_LOCK_MODE="$stress_mode" PATH="${stub_dir}:${PATH}" bash scripts/ci/node-segment.sh lint web apps/web >"$web_log" 2>&1) &
      web_pid=$!
      (cd "$repo" && HUGO_NODE_LOCK_MODE="$stress_mode" PATH="${stub_dir}:${PATH}" bash scripts/ci/node-segment.sh lint extension apps/extension >"$ext_log" 2>&1) &
      ext_pid=$!
      wait "$web_pid"
      wait "$ext_pid"
      stress_count="$(wc -l <"$pnpm_install_log" | tr -d '[:space:]')"
      if [ "$stress_count" != "1" ]; then
        printf 'DEBUG (%s iter %s): pnpm_install_log:\n%s\n--- web_log ---\n%s\n--- ext_log ---\n%s\n' \
          "$stress_mode" "$stress_i" "$(cat "$pnpm_install_log")" "$(cat "$web_log")" "$(cat "$ext_log")" >&2
      fi
      assert_eq "1" "$stress_count" "AC4 concurrent stress (${stress_mode} iter ${stress_i}/10) runs pnpm install exactly once"
    done
  done

  # Verify affected.sh ignores nested untracked node_modules and .dart_tool artifacts even when un-gitignored.
  local nested_repo
  nested_repo="$(init_temp_repo)"
  mkdir -p "${nested_repo}/apps/web/node_modules/pkg" "${nested_repo}/apps/flutter/packages/core/.dart_tool"
  printf 'module.exports = {};\n' >"${nested_repo}/apps/web/node_modules/pkg/index.js"
  printf 'cache\n' >"${nested_repo}/apps/flutter/packages/core/.dart_tool/foo"
  local nested_out
  nested_out="$(cd "$nested_repo" && bash scripts/ci/affected.sh --base origin/main)"
  assert_eq "" "$nested_out" "AC4 affected.sh ignores nested untracked node_modules and .dart_tool files"

  # Verify pre-push gate selftest, run.sh, and affected.sh scrub GIT_DIR / git rev-parse --local-env-vars
  # in a linked git worktree so child tools (flutter, git -C <other-repo>) never inherit GIT_DIR.
  local wt_base wt_dir other_repo wt_git_dir wt_common_dir probe_file
  wt_base="$(init_temp_repo)"
  wt_dir="${TEST_ROOT}/linked_wt"
  other_repo="${TEST_ROOT}/other_sdk_repo"
  mkdir -p "$other_repo"
  git -C "$other_repo" init -q -b main
  git -C "$other_repo" config user.email "test@acme.test"
  git -C "$other_repo" config user.name "Test"
  printf 'sdk\n' >"${other_repo}/README.md"
  git -C "$other_repo" add README.md
  git -C "$other_repo" commit -q -m "init sdk repo"
  git -C "$wt_base" worktree add -q -b wt-branch "$wt_dir"
  mkdir -p "${wt_dir}/apps/hugo_app"
  printf 'name: hugo_app\n' >"${wt_dir}/apps/hugo_app/pubspec.yaml"
  git -C "$wt_dir" add apps/hugo_app/pubspec.yaml
  git -C "$wt_dir" commit -q -m "touch flutter in worktree"

  wt_git_dir="$(git -C "$wt_dir" rev-parse --git-dir)"
  wt_common_dir="$(git -C "$wt_dir" rev-parse --git-common-dir)"

  local wt_affected_out
  wt_affected_out="$(
    cd "$wt_dir"
    GIT_DIR="${other_repo}/.git" \
    GIT_WORK_TREE="$other_repo" \
      bash scripts/ci/affected.sh --base origin/main
  )"
  assert_eq "$(printf 'flutter\nspec')" "$wt_affected_out" "AC4 affected.sh scrubs inherited GIT_DIR and resolves worktree diff"

  probe_file="${TEST_ROOT}/git_env_probe.txt"
  cat >"${wt_dir}/scripts/ci/flutter-segment.sh" <<SHEOF
#!/usr/bin/env bash
set -euo pipefail
other_top="\$(git -C "${other_repo}" rev-parse --show-toplevel)"
printf 'GIT_DIR=%s|GIT_WORK_TREE=%s|GIT_INDEX_FILE=%s|GIT_COMMON_DIR=%s|OTHER=%s\n' \
  "\${GIT_DIR:-UNSET}" "\${GIT_WORK_TREE:-UNSET}" "\${GIT_INDEX_FILE:-UNSET}" "\${GIT_COMMON_DIR:-UNSET}" "\$other_top" \
  >"${probe_file}"
SHEOF
  chmod +x "${wt_dir}/scripts/ci/flutter-segment.sh"

  (
    cd "$wt_dir"
    GIT_DIR="$wt_git_dir" \
    GIT_WORK_TREE="$wt_dir" \
    GIT_INDEX_FILE="${wt_git_dir}/index" \
    GIT_COMMON_DIR="$wt_common_dir" \
      bash scripts/ci/run.sh --mode fast --segments flutter >/dev/null
  )
  local expected_other_top
  expected_other_top="$(cd "$other_repo" && pwd -P)"
  assert_eq "GIT_DIR=UNSET|GIT_WORK_TREE=UNSET|GIT_INDEX_FILE=UNSET|GIT_COMMON_DIR=UNSET|OTHER=${expected_other_top}" \
    "$(cat "$probe_file")" \
    "AC4 run.sh scrubs linked-worktree GIT_* env vars before running segments"

  local hook_git_out
  hook_git_out="$(
    cd "$wt_dir"
    GIT_DIR="$wt_git_dir" \
    GIT_WORK_TREE="$wt_dir" \
    GIT_INDEX_FILE="${wt_git_dir}/index" \
    GIT_COMMON_DIR="$wt_common_dir" \
      bash scripts/ci/prepush-gate.sh selftest 2>&1
  )"
  assert_contains "$hook_git_out" "prepush-gate selftest: PASS" "AC4 prepush-gate selftest survives linked-worktree GIT_* env vars"

  # Verify openapi-segment.sh invokes `make openapi-sync` inside an isolated detached git worktree
  # so it cannot mutate $REPO_ROOT in-place, resolves loose refs inside linked worktrees, mirrors
  # uncommitted edits, and survives concurrent directory/file churn in $REPO_ROOT.
  mkdir -p "${repo}/make/gen" "${repo}/api/openapi"
  local orig_cicd_hash
  orig_cicd_hash="$(sha256sum "${repo}/docs/spec/CICD.md" | awk '{print $1}')"
  cat >"${repo}/make/gen/openapi.mk" <<'MKEOF'
.PHONY: openapi-sync
openapi-sync:
	@echo "OPENAPI_SYNC_INVOKED"
	@printf 'OPENAPI_SYNC_PWD=%s\n' "$$(pwd -P)"
	@printf 'OPENAPI_SYNC_HEAD=%s\n' "$$(git rev-parse --verify HEAD)"
	@printf 'OPENAPI_SYNC_ORIGIN_MAIN=%s\n' "$$(git rev-parse --verify origin/main)"
	@git status --porcelain >/dev/null
	@mkdir -p api/openapi && printf 'mutated\n' > api/openapi/in_place_probe.txt
	@printf 'corrupted\n' >> docs/spec/CICD.md
MKEOF
  local oapi_out oapi_rc=0 repo_phys
  repo_phys="$(cd "$repo" && pwd -P)"
  # Concurrent file-churn loop creating/deleting files in $repo while openapi-segment.sh runs.
  local churn_stop="${TEST_ROOT}/churn.stop"
  rm -f "$churn_stop"
  (
    i=0
    while [ ! -f "$churn_stop" ] && [ "$i" -lt 400 ]; do
      f="${repo}/churn_${i}.tmp"
      printf 'churn\n' >"$f" 2>/dev/null || true
      rm -f "$f" 2>/dev/null || true
      i=$((i + 1))
    done
  ) &
  local churn_pid=$!
  set +e
  oapi_out="$(cd "$repo" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES bash scripts/ci/openapi-segment.sh contract 2>&1)"
  oapi_rc=$?
  set -e
  touch "$churn_stop"
  wait "$churn_pid" || true
  rm -f "${repo}"/churn_*.tmp
  assert_eq "0" "$oapi_rc" "AC4 openapi-segment contract exits 0 under concurrent churn (${oapi_out})"
  assert_contains "$oapi_out" "OPENAPI_SYNC_INVOKED" "AC4 openapi-segment contract runs make openapi-sync under concurrent churn"
  assert_not_contains "$oapi_out" "OPENAPI_SYNC_PWD=${repo_phys}" "AC4 openapi-sync runs in isolated temp worktree, not REPO_ROOT"
  if [ -e "${repo}/api/openapi/in_place_probe.txt" ]; then
    fail "AC4 openapi-sync mutated REPO_ROOT by creating api/openapi/in_place_probe.txt"
  fi
  assert_eq "$orig_cicd_hash" "$(sha256sum "${repo}/docs/spec/CICD.md" | awk '{print $1}')" "AC4 openapi-sync left REPO_ROOT files untouched"
  assert_not_contains "$(git -C "$repo" worktree list --porcelain)" "hugo-openapi-sync" "AC4 temporary openapi-sync worktree cleaned up"

  # Also verify isolated openapi-sync works inside a linked git worktree (.git is a file)
  # with LOOSE branch & origin/main refs (not packed) and mirrors uncommitted edits.
  git -C "$wt_base" branch -f loose-check HEAD
  git -C "$wt_base" update-ref refs/remotes/origin/main "$(git -C "$wt_base" rev-parse origin/main)"
  rm -f "${wt_base}/.git/packed-refs"
  mkdir -p "${wt_dir}/make/gen" "${wt_dir}/api/openapi"
  cat >"${wt_dir}/make/gen/openapi.mk" <<'MKEOF'
.PHONY: openapi-sync
openapi-sync:
	@echo "OPENAPI_SYNC_INVOKED"
	@printf 'OPENAPI_SYNC_PWD=%s\n' "$$(pwd -P)"
	@printf 'WT_HEAD=%s\n' "$$(git rev-parse --verify HEAD)"
	@printf 'WT_ORIGIN_MAIN=%s\n' "$$(git rev-parse --verify origin/main)"
	@printf 'WT_LOOSE=%s\n' "$$(git rev-parse --verify loose-check)"
	@grep -q 'UNCOMMITTED_MIRROR_PROBE' api/openapi/dirty_probe.yaml
	@printf 'mutated\n' > api/openapi/in_place_probe.txt
MKEOF
  printf 'UNCOMMITTED_MIRROR_PROBE\n' >"${wt_dir}/api/openapi/dirty_probe.yaml"
  local wt_oapi_out wt_phys wt_head_sha wt_main_sha wt_loose_sha
  wt_phys="$(cd "$wt_dir" && pwd -P)"
  wt_head_sha="$(git -C "$wt_dir" rev-parse --verify HEAD)"
  wt_main_sha="$(git -C "$wt_dir" rev-parse --verify origin/main)"
  wt_loose_sha="$(git -C "$wt_base" rev-parse --verify loose-check)"
  wt_oapi_out="$(cd "$wt_dir" && env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES bash scripts/ci/openapi-segment.sh contract 2>&1)"
  assert_contains "$wt_oapi_out" "OPENAPI_SYNC_INVOKED" "AC4 openapi-sync succeeds inside linked git worktree"
  assert_contains "$wt_oapi_out" "WT_HEAD=${wt_head_sha}" "AC4 linked worktree openapi-sync resolves HEAD"
  assert_contains "$wt_oapi_out" "WT_ORIGIN_MAIN=${wt_main_sha}" "AC4 linked worktree openapi-sync resolves loose origin/main"
  assert_contains "$wt_oapi_out" "WT_LOOSE=${wt_loose_sha}" "AC4 linked worktree openapi-sync resolves loose branch ref"
  assert_not_contains "$wt_oapi_out" "OPENAPI_SYNC_PWD=${wt_phys}" "AC4 openapi-sync isolates linked git worktree"
  if [ -e "${wt_dir}/api/openapi/in_place_probe.txt" ]; then
    fail "AC4 openapi-sync mutated linked worktree in-place"
  fi
  assert_not_contains "$(git -C "$wt_dir" worktree list --porcelain)" "hugo-openapi-sync" "AC4 linked worktree temporary openapi-sync worktree cleaned up"

  # Verify affected.sh detects BOTH source and destination paths on file renames (--no-renames),
  # including cross-segment moves (committed & staged) and renaming an all_triggers file.
  local rename_repo
  rename_repo="$(init_temp_repo)"
  mkdir -p "${rename_repo}/apps/web/src" "${rename_repo}/apps/extension/src" "${rename_repo}/apps/hugo_app/lib" "${rename_repo}/make/custom"
  printf 'shared content line 1\nshared content line 2\nshared content line 3\n' >"${rename_repo}/apps/web/src/movable.txt"
  printf 'all trigger makefile content\nline 2\nline 3\n' >"${rename_repo}/make/custom/trigger.mk"
  git -C "$rename_repo" add apps/web/src/movable.txt make/custom/trigger.mk
  git -C "$rename_repo" commit -q -m "seed rename fixtures on base"
  git -C "$rename_repo" update-ref refs/remotes/origin/main HEAD
  git -C "$rename_repo" branch -f main HEAD

  # Committed cross-segment rename: apps/web -> apps/extension must trigger BOTH web and extension.
  git -C "$rename_repo" mv apps/web/src/movable.txt apps/extension/src/movable.txt
  git -C "$rename_repo" commit -q -m "rename across web and extension"
  local rename_committed_out
  rename_committed_out="$(cd "$rename_repo" && bash scripts/ci/affected.sh --base origin/main)"
  assert_eq "$(printf 'web\nextension\nspec')" "$rename_committed_out" "AC4 committed rename triggers both source and destination segments"

  # Staged cross-segment rename: apps/extension -> apps/hugo_app must also include flutter.
  git -C "$rename_repo" mv apps/extension/src/movable.txt apps/hugo_app/lib/movable.txt
  local rename_staged_out
  rename_staged_out="$(cd "$rename_repo" && bash scripts/ci/affected.sh --base origin/main)"
  assert_eq "$(printf 'web\nextension\nflutter\nspec')" "$rename_staged_out" "AC4 staged rename triggers both source and destination segments"
  git -C "$rename_repo" reset -q --hard origin/main

  # Renaming an all_triggers file (make/** -> docs/spec/**) must still trigger all 10 segments.
  git -C "$rename_repo" mv make/custom/trigger.mk docs/spec/moved_trigger.md
  git -C "$rename_repo" commit -q -m "rename all_triggers file out of make/"
  local rename_all_out
  rename_all_out="$(cd "$rename_repo" && bash scripts/ci/affected.sh --base origin/main)"
  assert_eq "$(printf 'go-core\ngo-cloud\ngo-bot\ngo-box\nweb\nextension\nflutter\nopenapi\ninfra\nspec')" \
    "$rename_all_out" \
    "AC4 renaming an all_triggers file triggers all segments"

  # Verify diff-aware scripts/ci/segments.yaml handling: segment-block edits scope to the edited
  # segment + infra, while top-level keys still fan out to all segments.
  local segdiff_repo segtop_repo all_expected segdiff_out segtop_out
  all_expected="$(printf 'go-core\ngo-cloud\ngo-bot\ngo-box\nweb\nextension\nflutter\nopenapi\ninfra\nspec')"

  segdiff_repo="$(init_temp_repo)"
  python3 - "${segdiff_repo}/scripts/ci/segments.yaml" <<'PYEOF'
from pathlib import Path
path = Path(__import__("sys").argv[1])
text = path.read_text(encoding="utf-8")
needle = '      - "tests/parity/**"\n'
insert = '      - "tests/parity/**"\n      - "internal/mcp/selftest/**"\n'
if needle not in text:
    raise SystemExit("go-bot paths anchor not found")
path.write_text(text.replace(needle, insert, 1), encoding="utf-8")
PYEOF
  git -C "$segdiff_repo" add scripts/ci/segments.yaml
  git -C "$segdiff_repo" commit -q -m "expand go-bot paths in segments catalog"
  segdiff_out="$(cd "$segdiff_repo" && bash scripts/ci/affected.sh --base origin/main)"
  assert_eq "$(printf 'go-bot\ninfra\nspec')" "$segdiff_out" "AC4 segment-block segments.yaml edit scopes to go-bot + infra + spec"

  segtop_repo="$(init_temp_repo)"
  python3 - "${segtop_repo}/scripts/ci/segments.yaml" <<'PYEOF'
from pathlib import Path
path = Path(__import__("sys").argv[1])
text = path.read_text(encoding="utf-8")
path.write_text(text.replace("budget_seconds: 600", "budget_seconds: 601", 1), encoding="utf-8")
PYEOF
  git -C "$segtop_repo" add scripts/ci/segments.yaml
  git -C "$segtop_repo" commit -q -m "change top-level CI budget"
  segtop_out="$(cd "$segtop_repo" && bash scripts/ci/affected.sh --base origin/main)"
  assert_eq "$all_expected" "$segtop_out" "AC4 top-level segments.yaml edit still triggers all segments"

  # Verify spec segment catches HUGO/ edits in working tree AND in earlier commits on a multi-commit branch,
  # and fails closed when no base ref with merge-base exists.
  printf 'illegal edit\n' >>"${repo}/HUGO/spec/PRODUCT.md"
  local hugo_out hugo_rc
  set +e
  hugo_out="$(cd "$repo" && bash scripts/ci/spec-segment.sh lint 2>&1)"
  hugo_rc=$?
  set -e
  if [ "$hugo_rc" -eq 0 ]; then
    fail "AC4 expected spec-segment.sh lint to fail when HUGO/ is edited"
  fi
  assert_contains "$hugo_out" "pack is read-only" "AC4 spec-segment rejects working-tree HUGO/ edits"

  git -C "$repo" add HUGO/spec/PRODUCT.md
  git -C "$repo" commit -q -m "illegal HUGO edit in commit 1"
  printf '# innocent doc follow-up\n' >>"${repo}/docs/spec/CICD.md"
  git -C "$repo" add docs/spec/CICD.md
  git -C "$repo" commit -q -m "innocent follow-up commit 2"

  set +e
  hugo_out="$(cd "$repo" && bash scripts/ci/spec-segment.sh lint 2>&1)"
  hugo_rc=$?
  set -e
  if [ "$hugo_rc" -eq 0 ]; then
    fail "AC4 expected spec-segment.sh lint to catch HUGO/ edit in earlier branch commit"
  fi
  assert_contains "$hugo_out" "pack is read-only" "AC4 spec-segment catches earlier committed HUGO/ edit"

  # Without origin/main or main, spec-segment.sh must fail closed (never fall back to HEAD~1..HEAD).
  git -C "$repo" update-ref -d refs/remotes/origin/main
  git -C "$repo" branch -D main >/dev/null
  set +e
  hugo_out="$(cd "$repo" && bash scripts/ci/spec-segment.sh lint 2>&1)"
  hugo_rc=$?
  set -e
  if [ "$hugo_rc" -eq 0 ]; then
    fail "AC4 expected spec-segment.sh lint to fail closed when base refs are missing"
  fi
  assert_contains "$hugo_out" "git fetch origin main" "AC4 spec-segment fails closed with fetch guidance"
}

verify_harness_enforces_errexit

run_test test_AC1_web_only_prints_web_and_spec
run_test test_AC2_gomod_change_prints_all_go_segments
run_test test_AC3_failing_unit_test_exits_nonzero_and_names_segment_and_rerun
run_test test_AC4_segment_fixtures_hooks_and_flags

printf '\nResults: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
