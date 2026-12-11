#!/usr/bin/env bash
# Acceptance and parity tests for INF-VERSION (VERSION, scripts/buildinfo.sh,
# tooling/buildinfo.mjs, make/version/version.mk).
set -euo pipefail

# Clear git hook local env vars (GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE, etc.)
# so temp git fixtures never inherit or mutate the caller's repository under hooks.
while IFS= read -r _git_var; do
  [ -n "$_git_var" ] && unset "$_git_var"
done < <(git rev-parse --local-env-vars 2>/dev/null || printf '%s\n' \
  GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR)
unset _git_var

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SH_SCRIPT="$REPO_ROOT/scripts/buildinfo.sh"
JS_SCRIPT="$REPO_ROOT/tooling/buildinfo.mjs"
FIXED_DATE="2026-10-27T14:00:00Z"
MODULE="github.com/hugo-ai/hugo"

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-buildinfo-test.XXXXXX")"
trap 'rm -rf "$TMP_ROOT"' EXIT

PASS_COUNT=0
FAIL_COUNT=0

fail() {
  printf '    FAIL: %s\n' "$*" >&2
  return 1
}

run_test() {
  local name="$1"
  local rc=0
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

# Runs a command with all buildinfo-related environment variables cleared,
# then applies the provided KEY=VAL assignments.
run_clean_env() {
  env \
    -u BUILDINFO_ROOT \
    -u BUILD_NUMBER \
    -u GITHUB_RUN_NUMBER \
    -u RELEASE_SHA \
    -u COMMIT_HASH \
    -u GITHUB_SHA \
    -u BUILD_DATE \
    -u GIT_DIR \
    -u GIT_WORK_TREE \
    -u GIT_INDEX_FILE \
    -u GIT_OBJECT_DIRECTORY \
    -u GIT_ALTERNATE_OBJECT_DIRECTORIES \
    -u GIT_COMMON_DIR \
    "$@"
}

# Asserts scripts/buildinfo.sh and tooling/buildinfo.mjs produce byte-identical
# output for every mode under the given env assignments.
assert_parity_all_modes() {
  local label="$1"
  local want_ver="$2"
  local want_base="$3"
  local want_build="$4"
  local want_commit="$5"
  local want_short="$6"
  local want_date="$7"
  shift 7

  local work="$TMP_ROOT/case-$RANDOM-$RANDOM"
  mkdir -p "$work"

  local mode
  for mode in "" "--version" "--ldflags" "--env" "--json"; do
    local sh_out="$work/sh.out"
    local js_out="$work/js.out"
    if [ -z "$mode" ]; then
      run_clean_env "$@" "$SH_SCRIPT" >"$sh_out"
      run_clean_env "$@" node "$JS_SCRIPT" >"$js_out"
    else
      run_clean_env "$@" "$SH_SCRIPT" "$mode" >"$sh_out"
      run_clean_env "$@" node "$JS_SCRIPT" "$mode" >"$js_out"
    fi

    if ! cmp -s "$sh_out" "$js_out"; then
      diff -u "$sh_out" "$js_out" >&2 || true
      fail "$label (${mode:-default}): bash and node outputs differ"
    fi

    local expected="$work/expected.out"
    case "${mode:---version}" in
      --version)
        printf '%s\n' "$want_ver" >"$expected"
        ;;
      --ldflags)
        local pkg="$MODULE/internal/buildinfo"
        printf '%s' "-X $pkg.Version=$want_ver -X $pkg.BaseVersion=$want_base -X $pkg.BuildNumber=$want_build -X $pkg.CommitHash=$want_commit -X $pkg.BuildDate=$want_date" >"$expected"
        ;;
      --env)
        printf 'VERSION=%s\nBASE_VERSION=%s\nBUILD_NUMBER=%s\nCOMMIT_HASH=%s\nBUILD_DATE=%s\n' \
          "$want_ver" "$want_base" "$want_build" "$want_commit" "$want_date" >"$expected"
        ;;
      --json)
        printf '{"version":"%s","baseVersion":"%s","build":"%s","commit":"%s","shortHash":"%s","buildDate":"%s"}\n' \
          "$want_ver" "$want_base" "$want_build" "$want_commit" "$want_short" "$want_date" >"$expected"
        ;;
    esac

    if ! cmp -s "$expected" "$sh_out"; then
      diff -u "$expected" "$sh_out" >&2 || true
      fail "$label (${mode:-default}): output mismatch against expected"
    fi
  done

  # --python FILE mode: stdout must be empty and file contents byte-identical.
  local sh_py="$work/sh_buildinfo.py"
  local js_py="$work/js_buildinfo.py"
  local sh_stdout="$work/sh_py.stdout"
  local js_stdout="$work/js_py.stdout"
  local want_py="$work/want_buildinfo.py"

  run_clean_env "$@" "$SH_SCRIPT" --python "$sh_py" >"$sh_stdout"
  run_clean_env "$@" node "$JS_SCRIPT" --python "$js_py" >"$js_stdout"

  if [ -s "$sh_stdout" ] || [ -s "$js_stdout" ]; then
    fail "$label (--python): expected empty stdout"
  fi
  if ! cmp -s "$sh_py" "$js_py"; then
    diff -u "$sh_py" "$js_py" >&2 || true
    fail "$label (--python): bash and node generated files differ"
  fi

  printf 'VERSION = "%s"\nBASE_VERSION = "%s"\nBUILD_NUMBER = "%s"\nCOMMIT_HASH = "%s"\nBUILD_DATE = "%s"\n' \
    "$want_ver" "$want_base" "$want_build" "$want_commit" "$want_date" >"$want_py"
  if ! cmp -s "$want_py" "$sh_py"; then
    diff -u "$want_py" "$sh_py" >&2 || true
    fail "$label (--python): generated file mismatch against expected"
  fi
}

make_git_fixture() {
  local dir="$1"
  local commits="$2"
  mkdir -p "$dir"
  cp "$REPO_ROOT/VERSION" "$dir/VERSION"
  git -C "$dir" init -q
  git -C "$dir" config user.email "test@acme.test"
  git -C "$dir" config user.name "HUGO Test"
  local i
  for ((i = 1; i <= commits; i++)); do
    printf 'commit %d\n' "$i" >"$dir/file-$i.txt"
    git -C "$dir" add "file-$i.txt"
    git -C "$dir" commit -q -m "commit $i"
  done
}

# AC-1: Given BUILD_NUMBER=184 and COMMIT_HASH=9d6463c87ba2689428e5228e939e458c44136826,
# when both scripts run with --version, then both print 0.1.0.184.9d6463c87.
test_AC1_version_with_build_number_and_commit_hash() {
  local sha="9d6463c87ba2689428e5228e939e458c44136826"
  local sh_out="$TMP_ROOT/ac1-sh.out"
  local js_out="$TMP_ROOT/ac1-js.out"
  local want="$TMP_ROOT/ac1-want.out"
  printf '0.1.0.184.9d6463c87\n' >"$want"

  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" "$SH_SCRIPT" --version >"$sh_out"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" "$JS_SCRIPT" --version >"$js_out"

  cmp -s "$want" "$sh_out" || {
    fail "scripts/buildinfo.sh --version got $(cat "$sh_out"), want 0.1.0.184.9d6463c87"
    return 1
  }
  cmp -s "$want" "$js_out" || {
    fail "tooling/buildinfo.mjs --version got $(cat "$js_out"), want 0.1.0.184.9d6463c87"
    return 1
  }
  cmp -s "$sh_out" "$js_out" || {
    fail "scripts/buildinfo.sh and tooling/buildinfo.mjs outputs differ"
    return 1
  }
}

# AC-2: Given no git directory and no env, when scripts/buildinfo.sh --version runs,
# then it prints 0.1.0.0.dev.
test_AC2_no_git_and_no_env_prints_dev() {
  local nogit="$TMP_ROOT/nogit"
  mkdir -p "$nogit"
  cp "$REPO_ROOT/VERSION" "$nogit/VERSION"

  local sh_out="$TMP_ROOT/ac2-sh.out"
  local js_out="$TMP_ROOT/ac2-js.out"
  local want="$TMP_ROOT/ac2-want.out"
  printf '0.1.0.0.dev\n' >"$want"

  run_clean_env BUILDINFO_ROOT="$nogit" "$SH_SCRIPT" --version >"$sh_out"
  run_clean_env BUILDINFO_ROOT="$nogit" "$JS_SCRIPT" --version >"$js_out"

  cmp -s "$want" "$sh_out" || {
    fail "no-git scripts/buildinfo.sh --version got $(cat "$sh_out"), want 0.1.0.0.dev"
    return 1
  }
  cmp -s "$want" "$js_out" || {
    fail "no-git tooling/buildinfo.mjs --version got $(cat "$js_out"), want 0.1.0.0.dev"
    return 1
  }

  # Also verify no-git nested inside a parent git repository does not leak parent git metadata.
  local parent_git="$TMP_ROOT/parent-git"
  make_git_fixture "$parent_git" 2
  local nested_nogit="$parent_git/nested-nogit"
  mkdir -p "$nested_nogit"
  cp "$REPO_ROOT/VERSION" "$nested_nogit/VERSION"

  assert_parity_all_modes "nested-no-git" \
    "0.1.0.0.dev" "0.1.0" "0" "unknown" "dev" "$FIXED_DATE" \
    BUILDINFO_ROOT="$nested_nogit" BUILD_DATE="$FIXED_DATE"
}

# Full byte-identity across all modes and ESM exports.
test_AC3_byte_identity_all_modes_and_esm() {
  local sha="9d6463c87ba2689428e5228e939e458c44136826"
  assert_parity_all_modes "all-modes" \
    "0.1.0.184.9d6463c87" "0.1.0" "184" "$sha" "9d6463c87" "$FIXED_DATE" \
    BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE"

  # Verify ESM module exports resolveBuildInfo() and render() directly (consumed by Vite).
  local esm_json="$TMP_ROOT/esm.json"
  local sh_json="$TMP_ROOT/sh-esm.json"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    "$SH_SCRIPT" --json >"$sh_json"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    node --input-type=module -e "
      import { resolveBuildInfo, render } from '$JS_SCRIPT';
      const info = resolveBuildInfo(process.env);
      process.stdout.write(render(info, '--json'));
    " >"$esm_json"

  cmp -s "$sh_json" "$esm_json" || {
    fail "ESM resolveBuildInfo/render output differs from scripts/buildinfo.sh --json"
    diff -u "$sh_json" "$esm_json" >&2 || true
    return 1
  }
}

# Full precedence chain for build number:
# BUILD_NUMBER -> GITHUB_RUN_NUMBER -> git rev-list --count HEAD -> 0
test_precedence_build_number() {
  local repo3="$TMP_ROOT/git-3-commits"
  make_git_fixture "$repo3" 3
  local sha="1111111112222222223333333334444444445555"

  assert_parity_all_modes "build:BUILD_NUMBER-beats-GITHUB_RUN_NUMBER" \
    "0.1.0.99.111111111" "0.1.0" "99" "$sha" "111111111" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo3" BUILD_NUMBER=99 GITHUB_RUN_NUMBER=42 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "build:GITHUB_RUN_NUMBER-beats-git-count" \
    "0.1.0.42.111111111" "0.1.0" "42" "$sha" "111111111" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo3" BUILD_NUMBER="" GITHUB_RUN_NUMBER=42 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "build:git-count-when-env-unset" \
    "0.1.0.3.111111111" "0.1.0" "3" "$sha" "111111111" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo3" COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "build:explicit-zero-beats-git-count" \
    "0.1.0.0.111111111" "0.1.0" "0" "$sha" "111111111" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo3" BUILD_NUMBER=0 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE"

  local empty_git="$TMP_ROOT/git-empty"
  make_git_fixture "$empty_git" 0
  assert_parity_all_modes "build:zero-on-unborn-git-head" \
    "0.1.0.0.dev" "0.1.0" "0" "unknown" "dev" "$FIXED_DATE" \
    BUILDINFO_ROOT="$empty_git" BUILD_DATE="$FIXED_DATE"

  # Linked git worktree (.git is a file, not a directory) must resolve git count and commit.
  local wt_dir="$TMP_ROOT/git-worktree"
  git -C "$repo3" worktree add -q --detach "$wt_dir" HEAD
  cp "$REPO_ROOT/VERSION" "$wt_dir/VERSION"
  local wt_sha
  wt_sha="$(git -C "$wt_dir" rev-parse HEAD | tr '[:upper:]' '[:lower:]')"
  assert_parity_all_modes "build:git-worktree-dotgit-file" \
    "0.1.0.3.${wt_sha:0:9}" "0.1.0" "3" "$wt_sha" "${wt_sha:0:9}" "$FIXED_DATE" \
    BUILDINFO_ROOT="$wt_dir" BUILD_DATE="$FIXED_DATE"
  git -C "$repo3" worktree remove -f "$wt_dir"
}

# Full precedence chain for commit hash:
# RELEASE_SHA -> COMMIT_HASH -> GITHUB_SHA -> git rev-parse HEAD -> unknown (dev)
test_precedence_commit_hash() {
  local repo2="$TMP_ROOT/git-2-commits"
  make_git_fixture "$repo2" 2
  local head_sha
  head_sha="$(git -C "$repo2" rev-parse HEAD | tr '[:upper:]' '[:lower:]')"
  local head_short="${head_sha:0:9}"

  local rel_sha="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  local com_sha="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  local gh_sha="cccccccccccccccccccccccccccccccccccccccc"

  assert_parity_all_modes "commit:RELEASE_SHA-wins" \
    "0.1.0.7.aaaaaaaaa" "0.1.0" "7" "$rel_sha" "aaaaaaaaa" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo2" BUILD_NUMBER=7 RELEASE_SHA="$rel_sha" COMMIT_HASH="$com_sha" GITHUB_SHA="$gh_sha" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "commit:COMMIT_HASH-beats-GITHUB_SHA" \
    "0.1.0.7.bbbbbbbbb" "0.1.0" "7" "$com_sha" "bbbbbbbbb" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo2" BUILD_NUMBER=7 RELEASE_SHA="" COMMIT_HASH="$com_sha" GITHUB_SHA="$gh_sha" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "commit:GITHUB_SHA-beats-git-head" \
    "0.1.0.7.ccccccccc" "0.1.0" "7" "$gh_sha" "ccccccccc" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo2" BUILD_NUMBER=7 GITHUB_SHA="$gh_sha" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "commit:git-head-when-env-unset" \
    "0.1.0.2.$head_short" "0.1.0" "2" "$head_sha" "$head_short" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo2" BUILD_DATE="$FIXED_DATE"
}

# Upper-case SHA lowercasing and unknown commit -> dev.
test_uppercase_sha_and_unknown_commit() {
  local upper_sha="9D6463C87BA2689428E5228E939E458C44136826"
  local lower_sha="9d6463c87ba2689428e5228e939e458c44136826"

  assert_parity_all_modes "uppercase-sha" \
    "0.1.0.184.9d6463c87" "0.1.0" "184" "$lower_sha" "9d6463c87" "$FIXED_DATE" \
    BUILD_NUMBER=184 RELEASE_SHA="$upper_sha" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "unknown-commit-lower" \
    "0.1.0.12.dev" "0.1.0" "12" "unknown" "dev" "$FIXED_DATE" \
    BUILD_NUMBER=12 COMMIT_HASH="unknown" BUILD_DATE="$FIXED_DATE"

  assert_parity_all_modes "unknown-commit-upper" \
    "0.1.0.12.dev" "0.1.0" "12" "unknown" "dev" "$FIXED_DATE" \
    BUILD_NUMBER=12 COMMIT_HASH="UNKNOWN" BUILD_DATE="$FIXED_DATE"
}

# Unset BUILD_DATE defaults to RFC 3339 UTC without fractional seconds.
test_default_build_date_rfc3339() {
  local sh_date js_date
  sh_date="$(run_clean_env BUILD_NUMBER=1 COMMIT_HASH=abcdef01234567890abcdef01234567890abcdef "$SH_SCRIPT" --env | sed -n 's/^BUILD_DATE=//p')"
  js_date="$(run_clean_env BUILD_NUMBER=1 COMMIT_HASH=abcdef01234567890abcdef01234567890abcdef "$JS_SCRIPT" --env | sed -n 's/^BUILD_DATE=//p')"

  local re='^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'
  [[ "$sh_date" =~ $re ]] || {
    fail "scripts/buildinfo.sh default BUILD_DATE invalid: $sh_date"
    return 1
  }
  [[ "$js_date" =~ $re ]] || {
    fail "tooling/buildinfo.mjs default BUILD_DATE invalid: $js_date"
    return 1
  }
}

# Usage and missing-VERSION error handling in both scripts.
test_error_handling() {
  local rc=0
  run_clean_env "$SH_SCRIPT" --bogus >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || { fail "scripts/buildinfo.sh --bogus exited $rc, want 2"; return 1; }

  rc=0
  run_clean_env "$JS_SCRIPT" --bogus >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || { fail "tooling/buildinfo.mjs --bogus exited $rc, want 2"; return 1; }

  rc=0
  run_clean_env "$SH_SCRIPT" --python >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || { fail "scripts/buildinfo.sh --python (no file) exited $rc, want 2"; return 1; }

  rc=0
  run_clean_env "$JS_SCRIPT" --python >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || { fail "tooling/buildinfo.mjs --python (no file) exited $rc, want 2"; return 1; }

  local missing_dir="$TMP_ROOT/missing-version"
  mkdir -p "$missing_dir"
  local sh_err="$TMP_ROOT/sh-missing.err"
  local js_err="$TMP_ROOT/js-missing.err"

  rc=0
  run_clean_env BUILDINFO_ROOT="$missing_dir" "$SH_SCRIPT" --version >/dev/null 2>"$sh_err" || rc=$?
  [ "$rc" -ne 0 ] || { fail "scripts/buildinfo.sh should fail when VERSION is missing"; return 1; }
  grep -q "VERSION file not found" "$sh_err" || {
    fail "scripts/buildinfo.sh missing VERSION stderr lacked 'VERSION file not found': $(cat "$sh_err")"
    return 1
  }

  rc=0
  run_clean_env BUILDINFO_ROOT="$missing_dir" "$JS_SCRIPT" --version >/dev/null 2>"$js_err" || rc=$?
  [ "$rc" -ne 0 ] || { fail "tooling/buildinfo.mjs should fail when VERSION is missing"; return 1; }
  grep -q "VERSION file not found" "$js_err" || {
    fail "tooling/buildinfo.mjs missing VERSION stderr lacked 'VERSION file not found': $(cat "$js_err")"
    return 1
  }

  local empty_ver_dir="$TMP_ROOT/empty-version"
  mkdir -p "$empty_ver_dir"
  printf '   \n' >"$empty_ver_dir/VERSION"
  rc=0
  run_clean_env BUILDINFO_ROOT="$empty_ver_dir" "$SH_SCRIPT" --version >/dev/null 2>"$sh_err" || rc=$?
  [ "$rc" -ne 0 ] || { fail "scripts/buildinfo.sh should fail when VERSION is empty"; return 1; }
  grep -q "VERSION file is empty" "$sh_err" || {
    fail "scripts/buildinfo.sh empty VERSION stderr lacked 'VERSION file is empty': $(cat "$sh_err")"
    return 1
  }

  rc=0
  run_clean_env BUILDINFO_ROOT="$empty_ver_dir" "$JS_SCRIPT" --version >/dev/null 2>"$js_err" || rc=$?
  [ "$rc" -ne 0 ] || { fail "tooling/buildinfo.mjs should fail when VERSION is empty"; return 1; }
  grep -q "VERSION file is empty" "$js_err" || {
    fail "tooling/buildinfo.mjs empty VERSION stderr lacked 'VERSION file is empty': $(cat "$js_err")"
    return 1
  }
}

# Verify VERSION file, executable bits, and make/version/version.mk targets.
test_make_version_targets_and_version_file() {
  local want_vfile="$TMP_ROOT/want-version-file"
  printf '0.1.0\n' >"$want_vfile"
  cmp -s "$want_vfile" "$REPO_ROOT/VERSION" || {
    fail "VERSION file must be exactly one line '0.1.0'"
    return 1
  }

  [ -x "$SH_SCRIPT" ] || { fail "scripts/buildinfo.sh must be executable"; return 1; }
  [ -x "$JS_SCRIPT" ] || { fail "tooling/buildinfo.mjs must be executable"; return 1; }

  local help_out
  help_out="$(make -C "$REPO_ROOT" --no-print-directory help)"
  grep -Eq '  version ' <<<"$help_out" || { fail "make help missing 'version' target"; return 1; }
  grep -Eq '  buildinfo-env ' <<<"$help_out" || { fail "make help missing 'buildinfo-env' target"; return 1; }

  local sha="9d6463c87ba2689428e5228e939e458c44136826"
  local mk_ver="$TMP_ROOT/mk-ver.out"
  local sh_ver="$TMP_ROOT/sh-ver.out"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    make -C "$REPO_ROOT" --no-print-directory version >"$mk_ver"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    "$SH_SCRIPT" --version >"$sh_ver"
  cmp -s "$sh_ver" "$mk_ver" || {
    fail "make version differs from scripts/buildinfo.sh --version"
    diff -u "$sh_ver" "$mk_ver" >&2 || true
    return 1
  }

  local mk_env="$TMP_ROOT/mk-env.out"
  local sh_env="$TMP_ROOT/sh-env.out"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    make -C "$REPO_ROOT" --no-print-directory buildinfo-env >"$mk_env"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    "$SH_SCRIPT" --env >"$sh_env"
  cmp -s "$sh_env" "$mk_env" || {
    fail "make buildinfo-env differs from scripts/buildinfo.sh --env"
    diff -u "$sh_env" "$mk_env" >&2 || true
    return 1
  }

  # Verify V8.10 CI GitHub Actions output transformation (POSIX-portable awk).
  local gh_out="$TMP_ROOT/gh-out.txt"
  local want_gh="$TMP_ROOT/want-gh.txt"
  awk -F= '{ key = tolower($1); sub(/^[^=]*=/, ""); print key "=" $0 }' "$mk_env" >"$gh_out"
  cat >"$want_gh" <<EOF
version=0.1.0.184.9d6463c87
base_version=0.1.0
build_number=184
commit_hash=$sha
build_date=$FIXED_DATE
EOF
  cmp -s "$want_gh" "$gh_out" || {
    diff -u "$want_gh" "$gh_out" >&2 || true
    fail "make buildinfo-env CI output transform mismatch"
    return 1
  }

  # Verify BUILDINFO Make variable expands to --ldflags (portable across GNU Make 3.81+).
  local mk_ld="$TMP_ROOT/mk-ld.out"
  local sh_ld="$TMP_ROOT/sh-ld.out"
  local probe_mk="$TMP_ROOT/print-buildinfo.mk"
  printf 'print-buildinfo:\n\t@printf "%%s" "$(BUILDINFO)"\n' >"$probe_mk"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    make -C "$REPO_ROOT" --no-print-directory -f Makefile -f "$probe_mk" print-buildinfo >"$mk_ld"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$sha" BUILD_DATE="$FIXED_DATE" \
    "$SH_SCRIPT" --ldflags >"$sh_ld"
  cmp -s "$sh_ld" "$mk_ld" || {
    diff -u "$sh_ld" "$mk_ld" >&2 || true
    fail "Make BUILDINFO variable differs from scripts/buildinfo.sh --ldflags"
    return 1
  }

  # Verify real repo checkout parity between bash and node with fixed BUILD_DATE,
  # including when invoked from a different working directory.
  local real_sh="$TMP_ROOT/real-sh.json"
  local real_js="$TMP_ROOT/real-js.json"
  (cd "$TMP_ROOT" && run_clean_env BUILD_DATE="$FIXED_DATE" "$SH_SCRIPT" --json >"$real_sh")
  (cd "$TMP_ROOT" && run_clean_env BUILD_DATE="$FIXED_DATE" "$JS_SCRIPT" --json >"$real_js")
  cmp -s "$real_sh" "$real_js" || {
    diff -u "$real_sh" "$real_js" >&2 || true
    fail "real repo checkout parity failed between bash and node"
    return 1
  }
}

# Verify scripts/buildinfo.sh and tooling/buildinfo.mjs ignore inherited git hook
# env vars (e.g. GIT_DIR, GIT_WORK_TREE) and resolve metadata from BUILDINFO_ROOT.
test_git_hook_env_isolation() {
  local repo2="$TMP_ROOT/git-hook-isolation"
  make_git_fixture "$repo2" 2
  local head_sha
  head_sha="$(git -C "$repo2" rev-parse HEAD | tr '[:upper:]' '[:lower:]')"
  local head_short="${head_sha:0:9}"

  assert_parity_all_modes "git-hook-poisoned-env" \
    "0.1.0.2.$head_short" "0.1.0" "2" "$head_sha" "$head_short" "$FIXED_DATE" \
    BUILDINFO_ROOT="$repo2" \
    BUILD_DATE="$FIXED_DATE" \
    GIT_DIR="/nonexistent/git-dir" \
    GIT_WORK_TREE="/nonexistent/work-tree" \
    GIT_INDEX_FILE="/nonexistent/index" \
    GIT_OBJECT_DIRECTORY="/nonexistent/objects" \
    GIT_ALTERNATE_OBJECT_DIRECTORIES="/nonexistent/alt-objects" \
    GIT_COMMON_DIR="/nonexistent/common-dir"
}

run_test test_AC1_version_with_build_number_and_commit_hash
run_test test_AC2_no_git_and_no_env_prints_dev
run_test test_AC3_byte_identity_all_modes_and_esm
run_test test_precedence_build_number
run_test test_precedence_commit_hash
run_test test_uppercase_sha_and_unknown_commit
run_test test_default_build_date_rfc3339
run_test test_error_handling
run_test test_make_version_targets_and_version_file
run_test test_git_hook_env_isolation

printf '\nSummary: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
