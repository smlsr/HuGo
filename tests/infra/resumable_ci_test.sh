#!/usr/bin/env bash
# Acceptance tests for CR-040: resumable incremental local CI, auto-installed pre-push gate,
# and pre-cloud gate in .github/workflows/fast.yml.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

TEST_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-cr040-test.XXXXXX")"
trap 'rm -rf "$TEST_ROOT"' EXIT

PASS_COUNT=0
FAIL_COUNT=0

fail() {
  printf 'FAIL: %s\n' "$1" >&2
  exit 1
}

assert_eq() {
  local want="$1" got="$2" msg="$3"
  if [ "$want" != "$got" ]; then
    printf 'FAIL: %s\n  want: %q\n  got:  %q\n' "$msg" "$want" "$got" >&2
    exit 1
  fi
}

assert_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if [[ "$haystack" != *"$needle"* ]]; then
    printf 'FAIL: %s\n  expected substring: %q\n  in output:\n%s\n' "$msg" "$needle" "$haystack" >&2
    exit 1
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" msg="$3"
  if [[ "$haystack" == *"$needle"* ]]; then
    printf 'FAIL: %s\n  unexpected substring: %q\n  in output:\n%s\n' "$msg" "$needle" "$haystack" >&2
    exit 1
  fi
}

run_test() {
  local name="$1" rc=0
  # Run outside `if` so `set -e` remains active inside the subshell (POSIX/Bash disables
  # errexit inside an `if` condition list even when `set -e` is invoked inside the subshell).
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS_COUNT=$((PASS_COUNT + 1))
  else
    printf 'FAIL %s (exit %d)\n' "$name" "$rc" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
  fi
}

# Create a hermetic temp git repository with origin/main and instrumented fast segment runners
# so tests verify exact execution counts without invoking heavy toolchains.
init_instrumented_repo() {
  local dir call_log bare_remote
  dir="$(mktemp -d "${TEST_ROOT}/repo.XXXXXX")"
  call_log="${dir}/.ci_calls.log"
  bare_remote=""
  if [ "${1:-}" = "--with-remote" ]; then
    bare_remote="$(mktemp -d "${TEST_ROOT}/remote.XXXXXX")"
    git init -q --bare -b main "$bare_remote"
  fi

  git -C "$dir" init -q -b main
  git -C "$dir" config user.email "test@acme.test"
  git -C "$dir" config user.name "CR040 Test"

  cp "${REPO_ROOT}/Makefile" "${dir}/Makefile"
  mkdir -p "${dir}/make/core" "${dir}/make/ci" "${dir}/.githooks" "${dir}/docs/spec" "${dir}/scripts"
  cp -R "${REPO_ROOT}/make/core/core.mk" "${dir}/make/core/core.mk"
  cp -R "${REPO_ROOT}/make/ci/ci.mk" "${dir}/make/ci/ci.mk"
  cp "${REPO_ROOT}/.githooks/pre-push" "${dir}/.githooks/pre-push"
  chmod +x "${dir}/.githooks/pre-push"
  cp -R "${REPO_ROOT}/scripts/ci" "${dir}/scripts/ci"

  cat >"${dir}/.gitignore" <<'EOF'
.ci_calls.log
.fail_*
EOF

  cat >"${dir}/go.mod" <<'EOF'
module github.com/hugo-ai/hugo

go 1.26.12
EOF

  mkdir -p "${dir}/pkg/ports" "${dir}/internal/mcp" "${dir}/internal/box" "${dir}/apps/web/src"
  cat >"${dir}/pkg/ports/ports.go" <<'EOF'
package ports

const Version = "v1"
EOF
  cat >"${dir}/internal/mcp/client.go" <<'EOF'
package mcp

import (
	"github.com/hugo-ai/hugo/pkg/ports"
)

func Name() string { return ports.Version }
EOF
  cat >"${dir}/internal/box/box.go" <<'EOF'
package box

func Ready() bool { return true }
EOF
  printf 'export const app = "v1";\n' >"${dir}/apps/web/src/app.ts"
  printf '# CICD\n' >"${dir}/docs/spec/CICD.md"

  # Instrumented fast fake runner used by all segments in this temp repo.
  cat >"${dir}/scripts/ci/fake-seg.sh" <<'SHEOF'
#!/usr/bin/env bash
set -euo pipefail
seg="$1"
phase="$2"
printf '%s:%s\n' "$seg" "$phase" >> .ci_calls.log
# Optional failure triggers: tracked file content or external flag file
if [ -f "internal/mcp/status.txt" ] && [ "$seg" = "go-bot" ] && [ "$phase" = "unit" ]; then
  if grep -qx 'FAIL' internal/mcp/status.txt; then
    printf 'simulated %s:%s failure from status.txt\n' "$seg" "$phase" >&2
    exit 1
  fi
fi
if [ -f ".fail_${seg}_${phase}" ]; then
  printf 'simulated transient %s:%s failure\n' "$seg" "$phase" >&2
  exit 1
fi
printf '[fake-seg] %s:%s OK\n' "$seg" "$phase"
SHEOF
  chmod +x "${dir}/scripts/ci/fake-seg.sh"

  cat >"${dir}/scripts/ci/segments.yaml" <<'EOF'
version: 1
budget_seconds: 600
all_triggers:
  - "scripts/ci/segments.yaml"
  - "Makefile"
  - "make/**"

segments:
  go-core:
    kind: go
    description: "Core Go ports"
    paths:
      - "pkg/ports/**"
      - "go.mod"
    commands:
      lint: "bash scripts/ci/fake-seg.sh go-core lint"
      unit: "bash scripts/ci/fake-seg.sh go-core unit"
      contract: "bash scripts/ci/fake-seg.sh go-core contract"
  go-bot:
    kind: go
    description: "Bot MCP package importing pkg/ports"
    paths:
      - "internal/mcp/**"
      - "go.mod"
    commands:
      lint: "bash scripts/ci/fake-seg.sh go-bot lint"
      unit: "bash scripts/ci/fake-seg.sh go-bot unit"
      contract: "bash scripts/ci/fake-seg.sh go-bot contract"
  go-box:
    kind: go
    description: "Standalone box package not importing pkg/ports"
    paths:
      - "internal/box/**"
      - "go.mod"
    commands:
      lint: "bash scripts/ci/fake-seg.sh go-box lint"
      unit: "bash scripts/ci/fake-seg.sh go-box unit"
      contract: "bash scripts/ci/fake-seg.sh go-box contract"
  web:
    kind: node
    description: "Web app"
    paths:
      - "apps/web/**"
    commands:
      lint: "bash scripts/ci/fake-seg.sh web lint"
      unit: "bash scripts/ci/fake-seg.sh web unit"
      contract: "bash scripts/ci/fake-seg.sh web contract"
  spec:
    kind: spec
    always: true
    description: "Spec sync"
    paths:
      - "docs/**"
    commands:
      lint: "bash scripts/ci/fake-seg.sh spec lint"
      unit: "bash scripts/ci/fake-seg.sh spec unit"
      contract: "bash scripts/ci/fake-seg.sh spec contract"
EOF

  git -C "$dir" add -A
  git -C "$dir" commit -q -m "initial base"
  if [ -n "$bare_remote" ]; then
    git -C "$dir" remote add origin "$bare_remote"
    git -C "$dir" push -q -u origin main
  else
    git -C "$dir" update-ref refs/remotes/origin/main HEAD
  fi
  git -C "$dir" checkout -q -b t/cr040-work
  printf '%s\n' "$dir"
}

test_CR040_AC1_resumable_skip_rerun_continue_and_stamp() {
  local repo stamp_file state_file out rc
  repo="$(init_instrumented_repo)"
  stamp_file="${repo}/.git/.hugo-ci-local-ok"
  state_file="${repo}/.git/.hugo-ci-local-state.json"

  # Touch Segment A (go-core), Segment B (go-bot, failing at unit), and Segment C (web).
  printf '\nconst ExtraA = "a1"\n' >>"${repo}/pkg/ports/ports.go"
  printf 'FAIL\n' >"${repo}/internal/mcp/status.txt"
  printf 'export const c = 1;\n' >"${repo}/apps/web/src/c.ts"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "touch A, B(failing), and C"

  # Step 1: Run partial SEGMENTS=go-core,go-bot (so Segment A passes, Segment B fails at unit,
  # Segment B contract never runs, and Segment C web never runs).
  : >"${repo}/.ci_calls.log"
  rc=0
  out="$(cd "$repo" && make --no-print-directory ci-local SEGMENTS=go-core,go-bot 2>&1)" || rc=$?
  if [ "$rc" -eq 0 ]; then
    fail "AC1 expected non-zero exit when go-bot fails"
  fi
  if [ -f "$stamp_file" ]; then
    fail "AC1 must NOT write .hugo-ci-local-ok on failed/partial run"
  fi
  if [ ! -f "$state_file" ]; then
    fail "AC1 expected .hugo-ci-local-state.json to be created"
  fi

  # Also verify a clean passing partial SEGMENTS=go-core run does NOT write .hugo-ci-local-ok.
  rc=0
  out="$(cd "$repo" && make --no-print-directory ci-local SEGMENTS=go-core 2>&1)" || rc=$?
  assert_eq "0" "$rc" "AC1 partial passing go-core exits 0"
  assert_contains "$out" "go-core:lint [cached-pass]" "AC1 partial re-check skips cached go-core:lint"
  assert_contains "$out" "SEGMENTS was overridden" "AC1 partial run notes SEGMENTS override"
  if [ -f "$stamp_file" ]; then
    fail "AC1 partial SEGMENTS=go-core must NOT write .hugo-ci-local-ok"
  fi

  # Step 2: Fix ONLY Segment B (go-bot) and resume full pipeline with `make ci-resume`.
  printf 'PASS\n' >"${repo}/internal/mcp/status.txt"
  git -C "$repo" add internal/mcp/status.txt
  git -C "$repo" commit -q -m "fix go-bot unit test"

  : >"${repo}/.ci_calls.log"
  out="$(cd "$repo" && make --no-print-directory ci-resume 2>&1)"
  assert_contains "$out" "go-core:lint [cached-pass]" "AC1 skips Segment A (go-core:lint)"
  assert_contains "$out" "go-core:unit [cached-pass]" "AC1 skips Segment A (go-core:unit)"
  assert_contains "$out" "go-core:contract [cached-pass]" "AC1 skips Segment A (go-core:contract)"
  assert_contains "$out" "go-bot:lint [re-run]" "AC1 re-runs Segment B (go-bot:lint)"
  assert_contains "$out" "go-bot:unit [re-run]" "AC1 re-runs Segment B (go-bot:unit)"
  assert_contains "$out" "go-bot:contract [continue]" "AC1 continues Segment B unrun phase (go-bot:contract)"
  assert_contains "$out" "web:lint [continue]" "AC1 continues Segment C (web:lint)"
  assert_contains "$out" "web:unit [continue]" "AC1 continues Segment C (web:unit)"
  assert_contains "$out" "web:contract [continue]" "AC1 continues Segment C (web:contract)"
  assert_contains "$out" "All 4 segment(s) passed." "AC1 summary reports all 4 affected segments passed"

  local calls
  calls="$(cat "${repo}/.ci_calls.log")"
  assert_not_contains "$calls" "go-core:" "AC1 Segment A commands were literally NOT executed on resume"
  assert_contains "$calls" "go-bot:lint" "AC1 Segment B lint executed"
  assert_contains "$calls" "go-bot:unit" "AC1 Segment B unit executed"
  assert_contains "$calls" "go-bot:contract" "AC1 Segment B contract executed"
  assert_contains "$calls" "web:lint" "AC1 Segment C lint executed"
  assert_contains "$calls" "web:unit" "AC1 Segment C unit executed"
  assert_contains "$calls" "web:contract" "AC1 Segment C contract executed"

  if [ ! -f "$stamp_file" ]; then
    fail "AC1 expected .hugo-ci-local-ok to be written once all affected segments are green"
  fi
  local stamp_content head_sha
  stamp_content="$(cat "$stamp_file")"
  head_sha="$(git -C "$repo" rev-parse HEAD)"
  assert_contains "$stamp_content" "head_sha=${head_sha}" "AC1 stamp records HEAD SHA"
  assert_contains "$stamp_content" "head_tree_oid=" "AC1 stamp records head_tree_oid"
  assert_contains "$stamp_content" "base_sha=" "AC1 stamp records base_sha"
  assert_contains "$stamp_content" "merge_tree_oid=" "AC1 stamp records merge_tree_oid"

  # Step 3: Verify per-step resume within a single segment (transient unit failure with unchanged files):
  # lint stays [cached-pass], only failed unit [re-run]s, and unrun contract [continue]s.
  rm -f "$state_file" "$stamp_file"
  touch "${repo}/.fail_go-bot_unit"
  rc=0
  (cd "$repo" && make --no-print-directory ci-local SEGMENTS=go-bot >/dev/null 2>&1) || rc=$?
  if [ "$rc" -eq 0 ]; then
    fail "AC1 expected transient go-bot:unit failure"
  fi
  rm -f "${repo}/.fail_go-bot_unit"
  : >"${repo}/.ci_calls.log"
  out="$(cd "$repo" && make --no-print-directory ci-retry SEGMENTS=go-bot 2>&1)"
  assert_contains "$out" "go-bot:lint [cached-pass]" "AC1 transient retry skips already-passed go-bot:lint"
  assert_contains "$out" "go-bot:unit [re-run]" "AC1 transient retry re-runs failed go-bot:unit"
  assert_contains "$out" "go-bot:contract [continue]" "AC1 transient retry continues unrun go-bot:contract"
  calls="$(cat "${repo}/.ci_calls.log")"
  assert_not_contains "$calls" "go-bot:lint" "AC1 transient retry literally skipped go-bot:lint"
  assert_contains "$calls" "go-bot:unit" "AC1 transient retry ran go-bot:unit"
  assert_contains "$calls" "go-bot:contract" "AC1 transient retry ran go-bot:contract"
}

test_CR040_AC2_invalidation_per_segment_dirty_untracked_and_go_reverse_deps() {
  local repo stamp_file out calls
  repo="$(init_instrumented_repo)"
  stamp_file="${repo}/.git/.hugo-ci-local-ok"

  # Touch all 4 code segments so all 5 segments (go-core, go-bot, go-box, web, spec) are affected.
  printf '\nconst Init = 1\n' >>"${repo}/pkg/ports/ports.go"
  printf '\nfunc Helper() string { return Name() }\n' >>"${repo}/internal/mcp/client.go"
  printf '\nfunc Ping() bool { return Ready() }\n' >>"${repo}/internal/box/box.go"
  printf 'export const init = true;\n' >>"${repo}/apps/web/src/app.ts"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "touch go-core, go-bot, go-box, web"

  # Warm cache cleanly.
  (cd "$repo" && make --no-print-directory ci-local >/dev/null 2>&1)
  [ -f "$stamp_file" ] || fail "AC2 expected initial stamp after clean full run"

  # 2a: Dirty edit in Segment A (web) invalidates ONLY web; go-core, go-bot, go-box remain cached.
  rm -f "$stamp_file"
  : >"${repo}/.ci_calls.log"
  printf 'export const dirty = 1;\n' >>"${repo}/apps/web/src/app.ts"
  out="$(cd "$repo" && make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "web:lint [re-run]" "AC2a dirty web edit invalidates web"
  assert_contains "$out" "go-core:lint [cached-pass]" "AC2a dirty web edit keeps go-core cached"
  assert_contains "$out" "go-bot:lint [cached-pass]" "AC2a dirty web edit keeps go-bot cached"
  assert_contains "$out" "go-box:lint [cached-pass]" "AC2a dirty web edit keeps go-box cached"
  assert_contains "$out" "uncommitted changes" "AC2a dirty tracked files skip stamp"
  [ ! -f "$stamp_file" ] || fail "AC2a must not write stamp while tracked files are dirty"
  calls="$(cat "${repo}/.ci_calls.log")"
  assert_contains "$calls" "web:unit" "AC2a web actually executed"
  assert_not_contains "$calls" "go-core:" "AC2a go-core skipped"
  assert_not_contains "$calls" "go-bot:" "AC2a go-bot skipped"
  assert_not_contains "$calls" "go-box:" "AC2a go-box skipped"

  # Commit web edit so all segments are clean & cached again.
  git -C "$repo" add apps/web/src/app.ts
  git -C "$repo" commit -q -m "commit web edit"
  (cd "$repo" && make --no-print-directory ci-local >/dev/null 2>&1)

  # 2b: Untracked file in web invalidates web without invalidating go-core/go-bot/go-box.
  : >"${repo}/.ci_calls.log"
  printf 'export const untracked = 1;\n' >"${repo}/apps/web/src/new_untracked.ts"
  out="$(cd "$repo" && make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "web:lint [re-run]" "AC2b untracked web file invalidates web"
  assert_contains "$out" "go-core:lint [cached-pass]" "AC2b untracked web file keeps go-core cached"
  assert_contains "$out" "go-bot:lint [cached-pass]" "AC2b untracked web file keeps go-bot cached"
  assert_contains "$out" "go-box:lint [cached-pass]" "AC2b untracked web file keeps go-box cached"
  rm -f "${repo}/apps/web/src/new_untracked.ts"
  (cd "$repo" && make --no-print-directory ci-local >/dev/null 2>&1)

  # 2c: Editing shared Go package pkg/ports/ports.go (owned by go-core, imported by go-bot,
  # NOT imported by go-box or web) MUST invalidate go-core AND go-bot while keeping go-box & web cached!
  : >"${repo}/.ci_calls.log"
  printf '\nconst SharedChange = "v2"\n' >>"${repo}/pkg/ports/ports.go"
  git -C "$repo" add pkg/ports/ports.go
  git -C "$repo" commit -q -m "modify shared pkg/ports"
  out="$(cd "$repo" && make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "go-core:lint [re-run]" "AC2c shared pkg/ports edit invalidates go-core"
  assert_contains "$out" "go-bot:lint [re-run]" "AC2c shared pkg/ports edit invalidates reverse-dependent go-bot"
  assert_contains "$out" "go-box:lint [cached-pass]" "AC2c non-importing go-box stays cached"
  assert_contains "$out" "web:lint [cached-pass]" "AC2c unrelated web stays cached"
  calls="$(cat "${repo}/.ci_calls.log")"
  assert_contains "$calls" "go-core:unit" "AC2c go-core ran"
  assert_contains "$calls" "go-bot:unit" "AC2c reverse-dependent go-bot ran"
  assert_not_contains "$calls" "go-box:" "AC2c non-importing go-box skipped"
  assert_not_contains "$calls" "web:" "AC2c unrelated web skipped"

  # 2d: When a command carries `--build-all` (like real go-core:contract), editing a non-test Go file
  # in an unrelated segment (`internal/box/box.go`) invalidates ONLY the `--build-all` step while
  # keeping go-core:lint and go-core:unit cached.
  sed -i 's|contract: "bash scripts/ci/fake-seg.sh go-core contract"|contract: "bash scripts/ci/fake-seg.sh go-core contract --build-all"|' \
    "${repo}/scripts/ci/segments.yaml"
  git -C "$repo" add scripts/ci/segments.yaml
  git -C "$repo" commit -q -m "enable --build-all on go-core:contract"
  (cd "$repo" && make --no-print-directory ci-local >/dev/null 2>&1)

  : >"${repo}/.ci_calls.log"
  printf '\nfunc BuildAllTrigger() bool { return true }\n' >>"${repo}/internal/box/box.go"
  git -C "$repo" add internal/box/box.go
  git -C "$repo" commit -q -m "modify go-box non-test Go file"
  out="$(cd "$repo" && make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "go-core:lint [cached-pass]" "AC2d --build-all keeps go-core:lint cached"
  assert_contains "$out" "go-core:unit [cached-pass]" "AC2d --build-all keeps go-core:unit cached"
  assert_contains "$out" "go-core:contract [re-run]" "AC2d --build-all invalidates go-core:contract on unrelated Go file change"
  assert_contains "$out" "go-box:lint [re-run]" "AC2d go-box re-runs"

  # 2e: Embedded Go asset subdirectories (`//go:embed manifests/*.yaml`) invalidate importing Go
  # segments and `--build-all` steps even when the subdirectory contains zero `.go` files.
  mkdir -p "${repo}/pkg/ports/manifests"
  printf 'schema_version: 1\n' >"${repo}/pkg/ports/manifests/demo.yaml"
  cat >"${repo}/pkg/ports/embed.go" <<'EOF'
package ports

import "embed"

//go:embed manifests/*.yaml
var Manifests embed.FS
EOF
  mkdir -p "${repo}/scripts/docs"
  printf '#!/usr/bin/env bash\necho v1\n' >"${repo}/scripts/docs/check.sh"
  git -C "$repo" add pkg/ports/embed.go pkg/ports/manifests/demo.yaml scripts/docs/check.sh
  git -C "$repo" commit -q -m "add go:embed manifest subdir and scripts/docs/check.sh"
  (cd "$repo" && make --no-print-directory ci-local >/dev/null 2>&1)

  : >"${repo}/.ci_calls.log"
  printf 'schema_version: 2\n' >"${repo}/pkg/ports/manifests/demo.yaml"
  git -C "$repo" add pkg/ports/manifests/demo.yaml
  git -C "$repo" commit -q -m "modify embedded manifest without touching .go files"
  out="$(cd "$repo" && make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "go-core:contract [re-run]" "AC2e embedded manifest edit invalidates go-core (--build-all)"
  assert_contains "$out" "go-bot:lint [re-run]" "AC2e embedded manifest edit invalidates importing go-bot"
  assert_contains "$out" "go-box:lint [cached-pass]" "AC2e non-importing go-box stays cached"

  # 2f: Editing scripts/docs/check.sh content on an already-touched file invalidates spec segment.
  : >"${repo}/.ci_calls.log"
  printf '#!/usr/bin/env bash\necho v2\n' >"${repo}/scripts/docs/check.sh"
  git -C "$repo" add scripts/docs/check.sh
  git -C "$repo" commit -q -m "modify scripts/docs/check.sh"
  out="$(cd "$repo" && make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "spec:contract [re-run]" "AC2f scripts/docs/check.sh edit invalidates spec segment"

  # 2g: When origin/main ref is absent (local-only clone without remotes), default base fallback
  # resolves cleanly against main without crashing state.py or run.sh (re-running once for the
  # changed base_ref fingerprint, then hitting [cached-pass] on the subsequent run).
  git -C "$repo" update-ref -d refs/remotes/origin/main
  : >"${repo}/.ci_calls.log"
  out="$(cd "$repo" && env -u CI_BASE -u BASE_REF make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "All 5 segment(s) passed." "AC2g missing origin/main falls back cleanly to main"
  : >"${repo}/.ci_calls.log"
  out="$(cd "$repo" && env -u CI_BASE -u BASE_REF make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "go-core:contract [cached-pass]" "AC2g second run under main fallback hits [cached-pass]"
}

test_CR040_AC3_force_flag_bypasses_cache_and_reruns_all_affected() {
  local repo out calls
  repo="$(init_instrumented_repo)"

  printf '\nconst F = 1\n' >>"${repo}/pkg/ports/ports.go"
  printf 'export const f = 1;\n' >>"${repo}/apps/web/src/app.ts"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "touch go-core and web for force test"

  # Warm cache.
  (cd "$repo" && make --no-print-directory ci-local >/dev/null 2>&1)

  # Plain rerun should execute zero commands.
  : >"${repo}/.ci_calls.log"
  out="$(cd "$repo" && make --no-print-directory ci-local 2>&1)"
  assert_eq "" "$(cat "${repo}/.ci_calls.log")" "AC3 cached plain make ci-local executes 0 commands"
  assert_contains "$out" "go-core:lint [cached-pass]" "AC3 cached plain run reports [cached-pass]"

  # FORCE=1 make ci-local must bypass cache and run all affected segments and phases.
  : >"${repo}/.ci_calls.log"
  out="$(cd "$repo" && FORCE=1 make --no-print-directory ci-local 2>&1)"
  assert_contains "$out" "force=1" "AC3 FORCE=1 reports force=1"
  assert_contains "$out" "go-core:lint [re-run]" "AC3 FORCE=1 re-runs go-core"
  assert_contains "$out" "web:lint [re-run]" "AC3 FORCE=1 re-runs web"
  assert_contains "$out" "spec:lint [re-run]" "AC3 FORCE=1 re-runs spec"
  calls="$(cat "${repo}/.ci_calls.log")"
  for expected in go-core:lint go-core:unit go-core:contract web:lint web:unit web:contract spec:lint spec:unit spec:contract; do
    assert_contains "$calls" "$expected" "AC3 FORCE=1 executed $expected"
  done

  # Also verify `make ci-local FORCE=1` and `CI_FORCE=1 make ci-local` forms.
  : >"${repo}/.ci_calls.log"
  (cd "$repo" && make --no-print-directory ci-local FORCE=1 >/dev/null 2>&1)
  assert_contains "$(cat "${repo}/.ci_calls.log")" "go-core:contract" "AC3 make ci-local FORCE=1 executed commands"

  : >"${repo}/.ci_calls.log"
  (cd "$repo" && CI_FORCE=1 make --no-print-directory ci-local >/dev/null 2>&1)
  assert_contains "$(cat "${repo}/.ci_calls.log")" "web:contract" "AC3 CI_FORCE=1 make ci-local executed commands"
}

test_CR040_AC4_prepush_hook_auto_install_blocks_failed_and_resumes_on_retry() {
  local repo out rc calls remote_dir
  repo="$(init_instrumented_repo --with-remote)"
  remote_dir="$(git -C "$repo" remote get-url origin)"

  # Verify .cursor/environment.json in the real repo is valid JSON and wires install-hooks.sh.
  python3 - "${REPO_ROOT}/.cursor/environment.json" <<'PYEOF'
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
assert isinstance(data, dict), ".cursor/environment.json must be a JSON object"
assert "scripts/ci/install-hooks.sh" in str(data.get("install", "")), "missing install hook bootstrap"
assert "scripts/ci/install-hooks.sh" in str(data.get("start", "")), "missing start hook bootstrap"
PYEOF

  # Verify auto-install of core.hooksPath=.githooks via make ci-fast (starting from unset hooksPath).
  git -C "$repo" config --local --unset core.hooksPath 2>/dev/null || true
  assert_eq "" "$(git -C "$repo" config --local --get core.hooksPath 2>/dev/null || true)" "AC4 hooksPath starts unset"
  (cd "$repo" && make --no-print-directory ci-fast >/dev/null 2>&1)
  assert_eq ".githooks" "$(git -C "$repo" config --local --get core.hooksPath)" "AC4 make ci-fast auto-installs core.hooksPath=.githooks"

  # Verify make/ci/ci.mk wires hooks prerequisite on fmt, lint, gen, verify, ci-fast, ci-local.
  local ci_mk_text
  ci_mk_text="$(cat "${REPO_ROOT}/make/ci/ci.mk")"
  for rule in "fmt: hooks" "lint: hooks" "gen: hooks" "verify: hooks" "ci-fast: hooks" "ci-local: hooks"; do
    assert_contains "$ci_mk_text" "$rule" "AC4 make/ci/ci.mk auto-installs hooks for '${rule}'"
  done

  # Create a commit touching go-core (passing) and go-bot (failing at unit).
  printf '\nconst PrePushA = "ok"\n' >>"${repo}/pkg/ports/ports.go"
  printf 'FAIL\n' >"${repo}/internal/mcp/status.txt"
  git -C "$repo" add -A
  git -C "$repo" commit -q -m "branch with passing go-core and failing go-bot"

  # First `git push` MUST be blocked by .githooks/pre-push before reaching remote origin!
  : >"${repo}/.ci_calls.log"
  rc=0
  out="$(cd "$repo" && env -u HUGO_SKIP_PREPUSH_GATE -u CI -u GITHUB_ACTIONS git push -u origin t/cr040-work 2>&1)" || rc=$?
  if [ "$rc" -eq 0 ]; then
    fail "AC4 expected git push to be blocked when local CI fails"
  fi
  assert_contains "$out" "push blocked before cloud CI" "AC4 pre-push explains blocked push"
  if git --git-dir="$remote_dir" rev-parse --verify --quiet refs/heads/t/cr040-work >/dev/null 2>&1; then
    fail "AC4 remote MUST NOT receive branch when pre-push local CI failed"
  fi
  assert_contains "$(cat "${repo}/.ci_calls.log")" "go-core:contract" "AC4 first push ran go-core to completion"
  assert_contains "$(cat "${repo}/.ci_calls.log")" "go-bot:unit" "AC4 first push ran failing go-bot:unit"

  # Fix ONLY go-bot, commit, and retry `git push`!
  # go-core MUST be skipped via [cached-pass], go-bot MUST [re-run], and push MUST succeed!
  printf 'PASS\n' >"${repo}/internal/mcp/status.txt"
  git -C "$repo" add internal/mcp/status.txt
  git -C "$repo" commit -q -m "fix go-bot failure"

  : >"${repo}/.ci_calls.log"
  out="$(cd "$repo" && env -u HUGO_SKIP_PREPUSH_GATE -u CI -u GITHUB_ACTIONS git push -u origin t/cr040-work 2>&1)"
  assert_contains "$out" "go-core:lint [cached-pass]" "AC4 retry push skips cached go-core"
  assert_contains "$out" "go-bot:unit [re-run]" "AC4 retry push re-runs fixed go-bot"
  assert_contains "$out" "local ci stamp refreshed" "AC4 retry push refreshes local CI stamp"

  calls="$(cat "${repo}/.ci_calls.log")"
  assert_not_contains "$calls" "go-core:" "AC4 retry push literally skipped go-core commands"
  assert_contains "$calls" "go-bot:unit" "AC4 retry push executed go-bot:unit"
  assert_contains "$calls" "go-bot:contract" "AC4 retry push continued go-bot:contract"

  local local_head remote_head
  local_head="$(git -C "$repo" rev-parse HEAD)"
  remote_head="$(git --git-dir="$remote_dir" rev-parse refs/heads/t/cr040-work)"
  assert_eq "$local_head" "$remote_head" "AC4 remote received branch once resumable pre-push CI passed"
}

test_CR040_AC5_precloud_gate_blocks_skip_ci_and_runs_preflight_checks() {
  local fast_yml="${REPO_ROOT}/.github/workflows/fast.yml"
  local gate_script="${TEST_ROOT}/precloud_gate.sh"
  local plan_py="${TEST_ROOT}/plan_step.py"
  local summary_file="${TEST_ROOT}/step_summary.md"

  # 1. Inspect .github/workflows/fast.yml structure and extract both the plan Python block
  #    and the "Enforce pre-cloud local CI gate" step shell script.
  python3 - "$fast_yml" "$gate_script" "$plan_py" <<'PYEOF'
import re, sys, yaml

wf = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
plan = wf["jobs"]["plan"]
assert plan["runs-on"] == "ubuntu-slim", "jobs.plan must stay on ubuntu-slim"
assert "secrets." not in yaml.safe_dump(plan), "jobs.plan must never reference secrets.*"
assert "run_openapi" in plan.get("outputs", {}), "jobs.plan.outputs must export run_openapi"

steps = plan["steps"]
names = [s.get("name", "") for s in steps]
for req in (
    "Resolve base ref, affected segments, shard matrix, and HUGO_SKIP_CI",
    "Enforce pre-cloud local CI gate",
    "Run spec segment inline (lint, spec-sync, contract)",
    "Run openapi pre-cloud drift and lint check",
):
    assert req in names, f"jobs.plan missing required pre-cloud step: {req!r}"

assert names.index("Enforce pre-cloud local CI gate") < names.index("Run spec segment inline (lint, spec-sync, contract)"), (
    "pre-cloud local CI gate should run before heavy checks"
)

gate_step = next(s for s in steps if s.get("name") == "Enforce pre-cloud local CI gate")
assert "steps.plan.outputs.local_ci_skipped == 'true'" in str(gate_step.get("if", "")), (
    "Enforce pre-cloud local CI gate must trigger when local_ci_skipped == 'true'"
)
open(sys.argv[2], "w", encoding="utf-8").write(str(gate_step["run"]))

openapi_step = next(s for s in steps if s.get("name") == "Run openapi pre-cloud drift and lint check")
assert "steps.plan.outputs.run_openapi == 'true'" in str(openapi_step.get("if", "")), (
    "openapi pre-cloud step must trigger when run_openapi == 'true'"
)
assert "scripts/ci/precloud-openapi-check.sh" in str(openapi_step.get("run", "")), (
    "openapi pre-cloud step must invoke scripts/ci/precloud-openapi-check.sh"
)

# Verify cloud-build requires plan success (so failing pre-cloud gate prevents E2_HIGHCPU_32 launch).
cb_if = str(wf["jobs"]["cloud-build"].get("if", ""))
assert "needs.plan.result == 'success'" in cb_if, "cloud-build must require needs.plan.result == 'success'"

plan_step = next(s for s in steps if s.get("name") == "Resolve base ref, affected segments, shard matrix, and HUGO_SKIP_CI")
m = re.search(r"<<'PYEOF'\n(.*?)\n\s*PYEOF", str(plan_step["run"]), re.DOTALL)
assert m, "could not extract PYEOF block from plan step"
# Strip common indentation from YAML block scalar.
lines = m.group(1).splitlines()
non_empty = [ln for ln in lines if ln.strip()]
indent = min(len(ln) - len(ln.lstrip(" ")) for ln in non_empty)
open(sys.argv[3], "w", encoding="utf-8").write("\n".join(ln[indent:] for ln in lines) + "\n")
PYEOF

  # 2. Execute the extracted pre-cloud gate script across all 4 event/override combinations.
  local rc out
  : >"$summary_file"
  rc=0
  out="$(EVENT_NAME=pull_request INPUT_HUGO_SKIP_CI=false SKIP_REASON="commit trailer/message" \
    GITHUB_STEP_SUMMARY="$summary_file" bash "$gate_script" 2>&1)" || rc=$?
  assert_eq "1" "$rc" "AC5 pull_request with HUGO_SKIP_CI=1 MUST be blocked by pre-cloud gate"
  assert_contains "$out" "Pre-cloud gate blocked (HUGO_SKIP_CI=1)" "AC5 emits clear pre-cloud error"

  rc=0
  out="$(EVENT_NAME=merge_group INPUT_HUGO_SKIP_CI=false SKIP_REASON="commit trailer/message" \
    GITHUB_STEP_SUMMARY="$summary_file" bash "$gate_script" 2>&1)" || rc=$?
  assert_eq "1" "$rc" "AC5 merge_group with HUGO_SKIP_CI=1 MUST be blocked by pre-cloud gate"

  rc=0
  out="$(EVENT_NAME=workflow_dispatch INPUT_HUGO_SKIP_CI=false SKIP_REASON="commit trailer/message" \
    GITHUB_STEP_SUMMARY="$summary_file" bash "$gate_script" 2>&1)" || rc=$?
  assert_eq "1" "$rc" "AC5 workflow_dispatch WITHOUT hugo_skip_ci=true MUST still block HUGO_SKIP_CI=1"

  rc=0
  out="$(EVENT_NAME=workflow_dispatch INPUT_HUGO_SKIP_CI=true SKIP_REASON="env/input HUGO_SKIP_CI=1" \
    GITHUB_STEP_SUMMARY="$summary_file" bash "$gate_script" 2>&1)" || rc=$?
  assert_eq "0" "$rc" "AC5 workflow_dispatch WITH inputs.hugo_skip_ci=true permits audited override"
  assert_contains "$out" "explicitly authorized" "AC5 logs audited workflow_dispatch override"

  # 3. Verify plan step sets run_openapi=true when openapi is affected and false otherwise.
  local out_oapi="${TEST_ROOT}/plan_oapi.out" out_web="${TEST_ROOT}/plan_web.out"
  : >"$out_oapi"
  : >"$out_web"
  (
    cd "$REPO_ROOT"
    EVENT_NAME=pull_request HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$plan_py" "origin/main" '["openapi","spec"]' "$out_oapi" >/dev/null
    EVENT_NAME=pull_request HUGO_SKIP_CI="" INPUT_HUGO_SKIP_CI="" PR_BODY="" PR_LABELS_JSON="[]" \
      python3 "$plan_py" "origin/main" '["web","spec"]' "$out_web" >/dev/null
  )
  assert_contains "$(cat "$out_oapi")" "run_openapi=true" "AC5 plan sets run_openapi=true when openapi affected"
  assert_contains "$(cat "$out_web")" "run_openapi=false" "AC5 plan sets run_openapi=false when openapi unaffected"

  # 4. Run scripts/ci/precloud-openapi-check.sh on the live repo (both PyYAML and pure-stdlib modes)
  # and negative drift/broken-$ref fixtures.
  out="$(cd "$REPO_ROOT" && bash scripts/ci/precloud-openapi-check.sh 2>&1)"
  assert_contains "$out" "[pre-cloud:openapi] OK" "AC5 precloud-openapi-check passes on live repo"
  out="$(cd "$REPO_ROOT" && HUGO_PRECLOUD_DISABLE_PYYAML=1 bash scripts/ci/precloud-openapi-check.sh 2>&1)"
  assert_contains "$out" "[pre-cloud:openapi] OK (parser=stdlib" "AC5 precloud-openapi-check passes on live repo in stdlib mode (ubuntu-slim)"

  local bad_repo="${TEST_ROOT}/bad_openapi_repo"
  mkdir -p "${bad_repo}/scripts/ci" "${bad_repo}/api/openapi/paths" "${bad_repo}/api/gen" "${bad_repo}/config/casbin"
  cp "${REPO_ROOT}/scripts/ci/precloud-openapi-check.sh" "${bad_repo}/scripts/ci/precloud-openapi-check.sh"
  printf 'p, role:owner, *, bot, read\n' >"${bad_repo}/config/casbin/policy.csv"
  cat >"${bad_repo}/api/openapi/hugo.v1.yaml" <<'EOF'
openapi: 3.1.0
info:
  title: Test
  version: v1
paths:
  /api/v1/bots:
    $ref: './paths/bots.yaml'
EOF
  cat >"${bad_repo}/api/openapi/paths/bots.yaml" <<'EOF'
get:
  operationId: listBots
  x-authz:
    obj: bot
    act: read
  responses:
    '200':
      description: ok
EOF
  cat >"${bad_repo}/api/gen/authz.gen.go" <<'EOF'
package gen
var OperationAuthzTable = map[string]OperationAuthz{
	"listBots": {
		OperationID: "listBots",
		Method:      "GET",
		Path:        "/api/v1/bots",
		Obj:         "bot",
		Act:         "read",
	},
}
var PublicOperationAuthzTable = map[string]PublicOperationAuthz{}
EOF
  (cd "$bad_repo" && bash scripts/ci/precloud-openapi-check.sh >/dev/null 2>&1) || fail "AC5 clean synthetic openapi fixture should pass"
  (cd "$bad_repo" && HUGO_PRECLOUD_DISABLE_PYYAML=1 bash scripts/ci/precloud-openapi-check.sh >/dev/null 2>&1) || fail "AC5 clean synthetic openapi fixture should pass in stdlib mode"

  # Introduce authz.gen.go drift (missing listBots) -> must fail pre-cloud check in BOTH PyYAML and stdlib modes!
  cat >"${bad_repo}/api/gen/authz.gen.go" <<'EOF'
package gen
var OperationAuthzTable = map[string]OperationAuthz{}
var PublicOperationAuthzTable = map[string]PublicOperationAuthz{}
EOF
  rc=0
  out="$(cd "$bad_repo" && bash scripts/ci/precloud-openapi-check.sh 2>&1)" || rc=$?
  assert_eq "1" "$rc" "AC5 precloud-openapi-check catches authz.gen.go drift"
  assert_contains "$out" "api/gen/authz.gen.go" "AC5 drift failure names authz.gen.go"
  rc=0
  out="$(cd "$bad_repo" && HUGO_PRECLOUD_DISABLE_PYYAML=1 bash scripts/ci/precloud-openapi-check.sh 2>&1)" || rc=$?
  assert_eq "1" "$rc" "AC5 precloud-openapi-check catches authz.gen.go drift without PyYAML"
  assert_contains "$out" "api/gen/authz.gen.go" "AC5 stdlib drift failure names authz.gen.go"

  # Introduce broken $ref -> must fail pre-cloud check in BOTH PyYAML and stdlib modes!
  cat >"${bad_repo}/api/openapi/hugo.v1.yaml" <<'EOF'
openapi: 3.1.0
info:
  title: Test
  version: v1
paths:
  /api/v1/bots:
    $ref: './paths/does-not-exist.yaml'
EOF
  rc=0
  out="$(cd "$bad_repo" && bash scripts/ci/precloud-openapi-check.sh 2>&1)" || rc=$?
  assert_eq "1" "$rc" "AC5 precloud-openapi-check catches broken \$ref"
  assert_contains "$out" "broken \$ref" "AC5 broken \$ref failure clearly reported"
  rc=0
  out="$(cd "$bad_repo" && HUGO_PRECLOUD_DISABLE_PYYAML=1 bash scripts/ci/precloud-openapi-check.sh 2>&1)" || rc=$?
  assert_eq "1" "$rc" "AC5 precloud-openapi-check catches broken \$ref without PyYAML"
  assert_contains "$out" "broken \$ref" "AC5 stdlib broken \$ref failure clearly reported"
}

test_CR040_AC4_local_missing_toolchains_skip_and_ci_strict_fails() {
  local work="${TEST_ROOT}/missing_tools_repo"
  local minimal_bin="${TEST_ROOT}/minimal_bin"
  mkdir -p "${work}/scripts/ci" "${work}/apps/hugo_app" "${work}/tests/infra" "${minimal_bin}"

  # Build a minimal PATH directory exposing standard POSIX utilities + python3 + git + bash
  # while excluding flutter, dart, terraform, tflint, helm, kubeconform, redocly.
  for cmd in bash sh env dirname basename mkdir rm cp cat grep sed awk find sort tr head tail wc mktemp python3 git make; do
    local resolved
    resolved="$(command -v "$cmd" 2>/dev/null || true)"
    if [ -n "$resolved" ]; then
      ln -sf "$resolved" "${minimal_bin}/${cmd}"
    fi
  done

  cp "${REPO_ROOT}/scripts/ci/flutter-segment.sh" "${work}/scripts/ci/flutter-segment.sh"
  cp "${REPO_ROOT}/scripts/ci/infra-segment.sh" "${work}/scripts/ci/infra-segment.sh"
  cp "${REPO_ROOT}/scripts/ci/shard.sh" "${work}/scripts/ci/shard.sh"
  chmod +x "${work}/scripts/ci/flutter-segment.sh" "${work}/scripts/ci/infra-segment.sh" "${work}/scripts/ci/shard.sh"

  cat >"${work}/apps/hugo_app/pubspec.yaml" <<'EOF'
name: hugo_app
dependencies:
  flutter:
    sdk: flutter
EOF

  # 1. flutter-segment.sh skips locally when flutter is absent, but fails hard when CI=true.
  local out rc=0
  out="$(cd "$work" && env -u CI -u HUGO_CLOUDBUILD -u HUGO_REQUIRE_ALL_TOOLS PATH="${minimal_bin}" bash scripts/ci/flutter-segment.sh lint 2>&1)"
  assert_contains "$out" "SKIP (local): flutter not installed" "local flutter-segment skips missing flutter cleanly"

  rc=0
  out="$(cd "$work" && CI=true PATH="${minimal_bin}" bash scripts/ci/flutter-segment.sh lint 2>&1)" || rc=$?
  assert_eq "1" "$rc" "CI=true flutter-segment MUST fail hard when flutter is missing"
  assert_contains "$out" "flutter is required" "CI=true flutter-segment reports missing flutter error"

  # 2. infra-segment.sh skips terraform/helm tests locally when missing, runs non-IaC tests, and fails hard when CI=true.
  cat >"${work}/tests/infra/tf_data_test.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
terraform version
EOF
  cat >"${work}/tests/infra/helm_chart_test.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
helm version
EOF
  cat >"${work}/tests/infra/hermetic_check_test.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
echo "HERMETIC_CHECK_OK"
EOF
  chmod +x "${work}/tests/infra/"*.sh

  out="$(cd "$work" && env -u CI -u HUGO_CLOUDBUILD -u HUGO_REQUIRE_ALL_TOOLS -u HUGO_CI_SKIP_INFRA_TESTS PATH="${minimal_bin}" bash scripts/ci/infra-segment.sh unit 2>&1)"
  assert_contains "$out" "SKIP (local): tests/infra/tf_data_test.sh requires missing tool(s): terraform tflint" "local infra-segment skips tf_data_test.sh"
  assert_contains "$out" "SKIP (local): tests/infra/helm_chart_test.sh requires missing tool(s): helm kubeconform" "local infra-segment skips helm_chart_test.sh"
  assert_contains "$out" "HERMETIC_CHECK_OK" "local infra-segment still runs hermetic tests"

  rc=0
  out="$(cd "$work" && env -u HUGO_CI_SKIP_INFRA_TESTS CI=true PATH="${minimal_bin}" bash scripts/ci/infra-segment.sh unit 2>&1)" || rc=$?
  if [ "$rc" -eq 0 ]; then
    fail "CI=true infra-segment MUST fail hard when terraform/helm are missing"
  fi
  assert_not_contains "$out" "SKIP (local):" "CI=true infra-segment must never skip missing-tool tests"

  # 3. state.py invalidates cached local-skip entries when CI=true is toggled on.
  local fp_local fp_ci
  git -C "$work" init -q -b main
  git -C "$work" config user.email "test@acme.test"
  git -C "$work" config user.name "Test"
  cat >"${work}/scripts/ci/segments.yaml" <<'EOF'
all_triggers: []
segments:
  infra:
    kind: infra
    paths: ["tests/infra/**"]
    commands:
      lint: "true"
      unit: "bash scripts/ci/infra-segment.sh unit"
      contract: "true"
EOF
  git -C "$work" add -A
  git -C "$work" commit -q -m "seed"
  fp_local="$(env -u CI -u HUGO_CLOUDBUILD -u HUGO_REQUIRE_ALL_TOOLS PATH="${minimal_bin}" python3 "${REPO_ROOT}/scripts/ci/state.py" plan \
    --repo-root "$work" --config "${work}/scripts/ci/segments.yaml" --state-file "${work}/.state.json" \
    --base-ref main --base-explicit 1 --phases unit --force 0 -- infra | cut -f5)"
  fp_ci="$(CI=true PATH="${minimal_bin}" python3 "${REPO_ROOT}/scripts/ci/state.py" plan \
    --repo-root "$work" --config "${work}/scripts/ci/segments.yaml" --state-file "${work}/.state.json" \
    --base-ref main --base-explicit 1 --phases unit --force 0 -- infra | cut -f5)"
  if [ "$fp_local" = "$fp_ci" ]; then
    fail "state.py infra fingerprint must change between local mode and CI=true strict mode"
  fi
}

run_test test_CR040_AC1_resumable_skip_rerun_continue_and_stamp
run_test test_CR040_AC2_invalidation_per_segment_dirty_untracked_and_go_reverse_deps
run_test test_CR040_AC3_force_flag_bypasses_cache_and_reruns_all_affected
run_test test_CR040_AC4_prepush_hook_auto_install_blocks_failed_and_resumes_on_retry
run_test test_CR040_AC4_local_missing_toolchains_skip_and_ci_strict_fails
run_test test_CR040_AC5_precloud_gate_blocks_skip_ci_and_runs_preflight_checks

printf '\nResults: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
