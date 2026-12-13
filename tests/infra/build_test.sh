#!/usr/bin/env bash
# Acceptance tests for INF-MAKE-BUILD (make/build/build.mk, scripts/build/manifest.sh,
# bootstrap cmd/<bin>/main.go entrypoints).
# Maps every acceptance criterion (AC-1..AC-3) to a named test function.
set -euo pipefail

# Clear git hook local env vars and Make override vars so temp fixtures and
# subshells never inherit or mutate the caller's repository or Make state.
while IFS= read -r _git_var; do
  [ -n "$_git_var" ] && unset "$_git_var"
done < <(git rev-parse --local-env-vars 2>/dev/null || printf '%s\n' \
  GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR)
unset _git_var
unset MAKEFLAGS MFLAGS MAKEOVERRIDES BIN GOOS GOARCH DIST_DIR

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
MANIFEST_SCRIPT="$REPO_ROOT/scripts/build/manifest.sh"
BUILDINFO_SCRIPT="$REPO_ROOT/scripts/buildinfo.sh"
EXPECTED_BINS=(hugo hugo-boxd hugo-cloud hugo-fakes hugo-healthshim hugod)

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-build-test.XXXXXX")"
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

# Runs a command with git hook, Make override, and buildinfo env vars cleared,
# then applies any KEY=VAL assignments passed before the command.
run_clean_env() {
  env \
    -u GIT_DIR \
    -u GIT_WORK_TREE \
    -u GIT_INDEX_FILE \
    -u GIT_OBJECT_DIRECTORY \
    -u GIT_ALTERNATE_OBJECT_DIRECTORIES \
    -u GIT_COMMON_DIR \
    -u MAKEFLAGS \
    -u MFLAGS \
    -u MAKEOVERRIDES \
    -u BIN \
    -u GOOS \
    -u GOARCH \
    -u DIST_DIR \
    -u CGO_ENABLED \
    -u BUILDINFO \
    -u BUILDINFO_ROOT \
    -u BUILD_NUMBER \
    -u GITHUB_RUN_NUMBER \
    -u RELEASE_SHA \
    -u COMMIT_HASH \
    -u GITHUB_SHA \
    -u BUILD_DATE \
    "$@"
}

# Validates a build.json file against expected metadata, binary list, and actual file SHA-256 digests.
validate_manifest() {
  local manifest_path="$1"
  local dist_dir="$2"
  local want_version="$3"
  local want_build="$4"
  local want_commit="$5"
  local want_os="$6"
  local want_arch="$7"
  shift 7

  python3 - "$manifest_path" "$dist_dir" "$want_version" "$want_build" "$want_commit" "$want_os" "$want_arch" "$@" <<'PY'
import hashlib
import json
import os
import re
import sys

manifest_path, dist_dir, want_ver, want_build, want_commit, want_os, want_arch = sys.argv[1:8]
want_bins = sorted(sys.argv[8:])

with open(manifest_path, "r", encoding="utf-8") as f:
    data = json.load(f)

expected_top = {"version", "build", "commit", "buildDate", "binaries"}
if set(data.keys()) != expected_top:
    sys.exit(f"top-level keys = {sorted(data.keys())}, want {sorted(expected_top)}")

if data["version"] != want_ver:
    sys.exit(f"manifest version = {data['version']!r}, want {want_ver!r}")
if data["build"] != want_build:
    sys.exit(f"manifest build = {data['build']!r}, want {want_build!r}")
if data["commit"] != want_commit:
    sys.exit(f"manifest commit = {data['commit']!r}, want {want_commit!r}")
if not re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z", data["buildDate"]):
    sys.exit(f"manifest buildDate = {data['buildDate']!r}, want RFC 3339 UTC without fractions")

bins = data["binaries"]
if not isinstance(bins, list):
    sys.exit(f"manifest binaries is {type(bins).__name__}, want list")

got_names = [b.get("name") for b in bins]
if got_names != want_bins:
    sys.exit(f"manifest binary names = {got_names!r}, want sorted {want_bins!r}")

ext = ".exe" if want_os == "windows" else ""
expected_entry = {"name", "os", "arch", "sha256"}
for entry in bins:
    if set(entry.keys()) != expected_entry:
        sys.exit(f"entry {entry!r} keys != {sorted(expected_entry)}")
    if entry["os"] != want_os:
        sys.exit(f"entry {entry['name']} os = {entry['os']!r}, want {want_os!r}")
    if entry["arch"] != want_arch:
        sys.exit(f"entry {entry['name']} arch = {entry['arch']!r}, want {want_arch!r}")
    sha = entry["sha256"]
    if not re.fullmatch(r"[0-9a-f]{64}", sha):
        sys.exit(f"entry {entry['name']} sha256 = {sha!r}, want 64 lowercase hex chars")
    bin_file = os.path.join(dist_dir, f"{want_os}_{want_arch}", f"{entry['name']}{ext}")
    if not os.path.isfile(bin_file):
        sys.exit(f"missing binary file on disk: {bin_file}")
    h = hashlib.sha256()
    with open(bin_file, "rb") as bf:
        for chunk in iter(lambda: bf.read(65536), b""):
            h.update(chunk)
    actual_sha = h.hexdigest()
    if sha != actual_sha:
        sys.exit(f"entry {entry['name']} sha256 = {sha}, actual file sha256 = {actual_sha}")
PY
}

# AC-1: Given a clean tree, when `make build` runs, then every binary's `--version`
# output equals `make version` and `dist/build.json` lists six binaries with sha256.
test_AC1_make_build_stamps_all_binaries_and_writes_manifest() {
  local want_version want_build want_commit host_os host_arch
  want_version="$(run_clean_env make -C "$REPO_ROOT" --no-print-directory version)"
  if [[ ! "$want_version" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
    fail "make version returned invalid 5-part version: '$want_version'"
  fi

  local env_out
  env_out="$(run_clean_env "$BUILDINFO_SCRIPT" --env)"
  want_build="$(awk -F= '$1 == "BUILD_NUMBER" { print $2; exit }' <<<"$env_out")"
  want_commit="$(awk -F= '$1 == "COMMIT_HASH" { print $2; exit }' <<<"$env_out")"

  host_os="$(run_clean_env go env GOOS)"
  host_arch="$(run_clean_env go env GOARCH)"
  local ext=""
  if [ "$host_os" = "windows" ]; then ext=".exe"; fi

  rm -rf "$REPO_ROOT/dist"
  run_clean_env make -C "$REPO_ROOT" --no-print-directory build

  local bin_dir="$REPO_ROOT/dist/${host_os}_${host_arch}"
  local bin got_ver got_sub_ver
  for bin in "${EXPECTED_BINS[@]}"; do
    local bin_path="$bin_dir/${bin}${ext}"
    [ -x "$bin_path" ] || fail "expected executable binary at $bin_path"

    got_ver="$("$bin_path" --version)"
    if [ "$got_ver" != "$want_version" ]; then
      fail "$bin --version = '$got_ver', want '$want_version'"
    fi

    got_sub_ver="$("$bin_path" version)"
    if [ "$got_sub_ver" != "$want_version" ]; then
      fail "$bin version = '$got_sub_ver', want '$want_version'"
    fi
  done

  [ -f "$REPO_ROOT/dist/build.json" ] || fail "dist/build.json was not written"
  validate_manifest \
    "$REPO_ROOT/dist/build.json" \
    "$REPO_ROOT/dist" \
    "$want_version" \
    "$want_build" \
    "$want_commit" \
    "$host_os" \
    "$host_arch" \
    "${EXPECTED_BINS[@]}"

  # Verify dist/ is gitignored so builds leave working tree clean.
  git -C "$REPO_ROOT" check-ignore -q dist || fail "dist/ must be ignored in .gitignore"

  # Verify `make build BIN=hugod` builds only hugod and records only hugod in build.json.
  local single_dist="$TMP_ROOT/single-bin-dist"
  run_clean_env make -C "$REPO_ROOT" --no-print-directory build BIN=hugod DIST_DIR="$single_dist"

  local single_bin_dir="$single_dist/${host_os}_${host_arch}"
  [ -x "$single_bin_dir/hugod${ext}" ] || fail "make build BIN=hugod did not produce hugod"
  for bin in "${EXPECTED_BINS[@]}"; do
    if [ "$bin" = "hugod" ]; then continue; fi
    if [ -e "$single_bin_dir/${bin}${ext}" ]; then
      fail "make build BIN=hugod unexpectedly built $bin"
    fi
  done

  got_ver="$("$single_bin_dir/hugod${ext}" --version)"
  if [ "$got_ver" != "$want_version" ]; then
    fail "BIN=hugod --version = '$got_ver', want '$want_version'"
  fi

  validate_manifest \
    "$single_dist/build.json" \
    "$single_dist" \
    "$want_version" \
    "$want_build" \
    "$want_commit" \
    "$host_os" \
    "$host_arch" \
    hugod

  # Verify `make build BIN=hugod` over a populated dist/ does not falsely stamp stale binaries.
  local stale_dist="$TMP_ROOT/stale-dist"
  cp -R "$REPO_ROOT/dist" "$stale_dist"
  local sha_override="abcdef0123456789abcdef0123456789abcdef01"
  run_clean_env BUILD_NUMBER=999 COMMIT_HASH="$sha_override" \
    make -C "$REPO_ROOT" --no-print-directory build BIN=hugod DIST_DIR="$stale_dist"

  validate_manifest \
    "$stale_dist/build.json" \
    "$stale_dist" \
    "0.1.0.999.abcdef012" \
    "999" \
    "$sha_override" \
    "$host_os" \
    "$host_arch" \
    hugod

  # Verify invalid BIN fails cleanly before compiling.
  local bad_dist="$TMP_ROOT/bad-bin-dist"
  local bad_err="$TMP_ROOT/bad-bin.err"
  local rc=0
  run_clean_env make -C "$REPO_ROOT" --no-print-directory build BIN=not-a-real-bin DIST_DIR="$bad_dist" \
    >/dev/null 2>"$bad_err" || rc=$?
  [ "$rc" -ne 0 ] || fail "make build BIN=not-a-real-bin unexpectedly exited 0"
  grep -q "unknown BIN 'not-a-real-bin'" "$bad_err" || fail "missing invalid BIN diagnostic: $(cat "$bad_err")"
  [ ! -e "$bad_dist" ] || fail "make build with invalid BIN created dist directory"
}

# Copies the repo workspace needed for `make build` into an isolated temp git repo.
make_isolated_repo_copy() {
  local dest="$1"
  mkdir -p "$dest"
  cp "$REPO_ROOT/Makefile" "$REPO_ROOT/go.mod" "$dest/"
  if [ -f "$REPO_ROOT/go.sum" ]; then
    cp "$REPO_ROOT/go.sum" "$dest/"
  fi
  cp -R "$REPO_ROOT/make" "$REPO_ROOT/scripts" "$REPO_ROOT/cmd" "$REPO_ROOT/internal" "$dest/"
  git -C "$dest" init -q
  git -C "$dest" config user.email "test@acme.test"
  git -C "$dest" config user.name "HUGO Test"
  git -C "$dest" add -A
  git -C "$dest" commit -q -m "isolated copy"
}

# AC-2: Given the VERSION file is missing, when `make build` runs, then it stops
# before compiling with `VERSION file not found`.
test_AC2_missing_version_stops_before_compiling() {
  local work_repo="$TMP_ROOT/no-version-repo"
  make_isolated_repo_copy "$work_repo"
  rm -f "$work_repo/VERSION"

  # Spy wrapper around `go`: allows `version`/`env` (for check-go) but records and fails if `build` runs.
  local real_go spy_dir sentinel
  real_go="$(command -v go)"
  spy_dir="$TMP_ROOT/spy-go-bin"
  sentinel="$TMP_ROOT/go-build-invoked"
  mkdir -p "$spy_dir"
  cat >"$spy_dir/go" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = "build" ]; then
  touch "$sentinel"
  echo "ERROR: go build was invoked despite missing VERSION" >&2
  exit 99
fi
exec "$real_go" "\$@"
EOF
  chmod +x "$spy_dir/go"

  local err_file="$TMP_ROOT/ac2-missing.err"
  local rc=0
  run_clean_env PATH="$spy_dir:$PATH" \
    make -C "$work_repo" --no-print-directory build >/dev/null 2>"$err_file" || rc=$?

  [ "$rc" -ne 0 ] || fail "make build exited 0 when VERSION was missing"
  grep -q "VERSION file not found" "$err_file" || \
    fail "stderr did not contain 'VERSION file not found': $(cat "$err_file")"
  [ ! -e "$sentinel" ] || fail "go build was invoked even though VERSION was missing"
  [ ! -e "$work_repo/dist" ] || fail "dist/ was created despite missing VERSION"

  # Also verify an empty VERSION file stops before compiling.
  printf '   \n' >"$work_repo/VERSION"
  local empty_err="$TMP_ROOT/ac2-empty.err"
  rc=0
  run_clean_env PATH="$spy_dir:$PATH" \
    make -C "$work_repo" --no-print-directory build >/dev/null 2>"$empty_err" || rc=$?

  [ "$rc" -ne 0 ] || fail "make build exited 0 when VERSION was empty"
  grep -q "VERSION file is empty" "$empty_err" || \
    fail "stderr did not contain 'VERSION file is empty': $(cat "$empty_err")"
  [ ! -e "$sentinel" ] || fail "go build was invoked even though VERSION was empty"
  [ ! -e "$work_repo/dist" ] || fail "dist/ was created despite empty VERSION"
}

# AC-3: Clean checkout contracts — `make help`, cross-arch & Windows `.exe` builds,
# manifest determinism, `shasum -a 256` portability, git hook env isolation,
# and stamped daemon `/healthz` parity with `dist/build.json`.
test_AC3_manifest_determinism_cross_arch_healthz_and_portability() {
  [ -x "$MANIFEST_SCRIPT" ] || fail "scripts/build/manifest.sh must be executable"
  [ -x "$REPO_ROOT/tests/infra/build_test.sh" ] || fail "tests/infra/build_test.sh must be executable"

  # Verify make help lists the build target.
  local help_out
  help_out="$(run_clean_env make -C "$REPO_ROOT" --no-print-directory help)"
  grep -Eq '^  build ' <<<"$help_out" || fail "make help missing 'build' target"

  local fixed_sha="9d6463c87ba2689428e5228e939e458c44136826"
  local fixed_date="2026-10-27T14:00:00Z"
  local fixed_ver="0.1.0.184.9d6463c87"

  # Cross-arch build: linux/arm64.
  local arm_dist="$TMP_ROOT/arm64-dist"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$fixed_sha" BUILD_DATE="$fixed_date" \
    make -C "$REPO_ROOT" --no-print-directory build BIN=hugo GOOS=linux GOARCH=arm64 DIST_DIR="$arm_dist"
  validate_manifest "$arm_dist/build.json" "$arm_dist" "$fixed_ver" "184" "$fixed_sha" "linux" "arm64" hugo

  # Windows build: windows/amd64 (.exe suffix on disk, plain binary name in manifest).
  local win_dist="$TMP_ROOT/win-dist"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$fixed_sha" BUILD_DATE="$fixed_date" \
    make -C "$REPO_ROOT" --no-print-directory build BIN=hugo GOOS=windows GOARCH=amd64 DIST_DIR="$win_dist"
  [ -f "$win_dist/windows_amd64/hugo.exe" ] || fail "windows build did not produce hugo.exe"
  validate_manifest "$win_dist/build.json" "$win_dist" "$fixed_ver" "184" "$fixed_sha" "windows" "amd64" hugo

  # Deterministic manifest generation: repeated runs and standalone auto-discovery produce byte-identical output.
  local man1="$TMP_ROOT/manifest-1.json"
  local man2="$TMP_ROOT/manifest-2.json"
  local man_auto="$TMP_ROOT/manifest-auto.json"
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$fixed_sha" BUILD_DATE="$fixed_date" \
    "$MANIFEST_SCRIPT" --dist "$arm_dist" --out "$man1" --os linux --arch arm64 hugo
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$fixed_sha" BUILD_DATE="$fixed_date" \
    "$MANIFEST_SCRIPT" --dist "$arm_dist" --out "$man2" --os linux --arch arm64 hugo
  run_clean_env BUILD_NUMBER=184 COMMIT_HASH="$fixed_sha" BUILD_DATE="$fixed_date" \
    "$MANIFEST_SCRIPT" --dist "$arm_dist" --out "$man_auto"

  cmp -s "$man1" "$man2" || fail "manifest.sh output is not deterministic across repeated runs"
  cmp -s "$man1" "$man_auto" || fail "manifest.sh auto-discovery output differs from explicit-bin output"

  # Portability check: verify `shasum -a 256` fallback when `sha256sum` is unavailable on PATH.
  if command -v shasum >/dev/null 2>&1; then
    local no_sha256sum_dir="$TMP_ROOT/no-sha256sum-path"
    mkdir -p "$no_sha256sum_dir"
    local tool tool_path
    for tool in bash env dirname basename awk tr date find sort mkdir mktemp chmod mv rm git shasum; do
      if tool_path="$(command -v "$tool" 2>/dev/null)"; then
        ln -sf "$tool_path" "$no_sha256sum_dir/$tool"
      fi
    done
    local man_shasum="$TMP_ROOT/manifest-shasum.json"
    run_clean_env PATH="$no_sha256sum_dir" BUILD_NUMBER=184 COMMIT_HASH="$fixed_sha" BUILD_DATE="$fixed_date" \
      "$MANIFEST_SCRIPT" --dist "$arm_dist" --out "$man_shasum" --os linux --arch arm64 hugo
    cmp -s "$man1" "$man_shasum" || fail "manifest.sh output via shasum -a 256 differs from sha256sum"
  fi

  # Git hook env isolation: poisoned GIT_DIR/GIT_WORK_TREE must not corrupt stamped version.
  local hook_dist="$TMP_ROOT/hook-dist"
  local want_version host_os host_arch ext=""
  want_version="$(run_clean_env make -C "$REPO_ROOT" --no-print-directory version)"
  host_os="$(run_clean_env go env GOOS)"
  host_arch="$(run_clean_env go env GOARCH)"
  if [ "$host_os" = "windows" ]; then ext=".exe"; fi

  run_clean_env GIT_DIR="/nonexistent/git-dir" GIT_WORK_TREE="/nonexistent/work-tree" \
    make -C "$REPO_ROOT" --no-print-directory build BIN=hugo DIST_DIR="$hook_dist"
  local hook_ver
  hook_ver="$("$hook_dist/${host_os}_${host_arch}/hugo${ext}" --version)"
  if [ "$hook_ver" != "$want_version" ]; then
    fail "poisoned GIT_DIR build version = '$hook_ver', want '$want_version'"
  fi
  local env_out want_build want_commit
  env_out="$(run_clean_env "$BUILDINFO_SCRIPT" --env)"
  want_build="$(awk -F= '$1 == "BUILD_NUMBER" { print $2; exit }' <<<"$env_out")"
  want_commit="$(awk -F= '$1 == "COMMIT_HASH" { print $2; exit }' <<<"$env_out")"
  validate_manifest "$hook_dist/build.json" "$hook_dist" "$want_version" "$want_build" "$want_commit" "$host_os" "$host_arch" hugo

  # Verify Make CLI variable overrides (e.g. `make build BIN=hugo BUILD_NUMBER=42`)
  # stamp binaries and dist/build.json identically on GNU Make < 4.4 and >= 4.4.
  local cli_dist="$TMP_ROOT/cli-override-dist"
  local want_short="${want_commit:0:9}"
  if [ "$want_commit" = "unknown" ]; then want_short="dev"; fi
  local want_cli_ver="0.1.0.42.${want_short}"
  run_clean_env make -C "$REPO_ROOT" --no-print-directory build BIN=hugo BUILD_NUMBER=42 DIST_DIR="$cli_dist"
  local cli_ver
  cli_ver="$("$cli_dist/${host_os}_${host_arch}/hugo${ext}" --version)"
  if [ "$cli_ver" != "$want_cli_ver" ]; then
    fail "CLI override make build BIN=hugo BUILD_NUMBER=42 binary --version = '$cli_ver', want '$want_cli_ver'"
  fi
  validate_manifest "$cli_dist/build.json" "$cli_dist" "$want_cli_ver" "42" "$want_commit" "$host_os" "$host_arch" hugo

  # Verify explicit BUILDINFO CLI override stamps binary and dist/build.json identically.
  local explicit_dist="$TMP_ROOT/explicit-buildinfo-dist"
  local explicit_sha="deadbeef1234567890abcdef1234567890abcdef"
  local explicit_ver="2.3.4.88.deadbeef1"
  local explicit_pkg="github.com/hugo-ai/hugo/internal/buildinfo"
  local explicit_ld="-X ${explicit_pkg}.Version=${explicit_ver} -X ${explicit_pkg}.BaseVersion=2.3.4 -X ${explicit_pkg}.BuildNumber=88 -X ${explicit_pkg}.CommitHash=${explicit_sha} -X ${explicit_pkg}.BuildDate=${fixed_date}"
  run_clean_env make -C "$REPO_ROOT" --no-print-directory build BIN=hugo DIST_DIR="$explicit_dist" BUILDINFO="$explicit_ld"
  local explicit_got
  explicit_got="$("$explicit_dist/${host_os}_${host_arch}/hugo${ext}" --version)"
  if [ "$explicit_got" != "$explicit_ver" ]; then
    fail "explicit BUILDINFO override binary --version = '$explicit_got', want '$explicit_ver'"
  fi
  validate_manifest "$explicit_dist/build.json" "$explicit_dist" "$explicit_ver" "88" "$explicit_sha" "$host_os" "$host_arch" hugo

  # Verify partial + uppercase BUILDINFO override normalizes CommitHash and recomputes
  # Version identically across compiled binaries (`hugo --version` and `hugod /healthz`)
  # and `dist/build.json`.
  local partial_dist="$TMP_ROOT/partial-buildinfo-dist"
  local partial_ld="-X ${explicit_pkg}.BuildNumber=77 -X ${explicit_pkg}.CommitHash=ABCDEF123"
  local partial_want_ver="0.1.0.77.abcdef123"
  local partial_want_commit="abcdef123"

  run_clean_env make -C "$REPO_ROOT" --no-print-directory build BIN=hugo DIST_DIR="$partial_dist" BUILDINFO="$partial_ld"
  local partial_hugo_ver
  partial_hugo_ver="$("$partial_dist/${host_os}_${host_arch}/hugo${ext}" --version)"
  if [ "$partial_hugo_ver" != "$partial_want_ver" ]; then
    fail "partial BUILDINFO override hugo --version = '$partial_hugo_ver', want '$partial_want_ver'"
  fi
  validate_manifest "$partial_dist/build.json" "$partial_dist" "$partial_want_ver" "77" "$partial_want_commit" "$host_os" "$host_arch" hugo

  local partial_daemon_dist="$TMP_ROOT/partial-daemon-dist"
  run_clean_env make -C "$REPO_ROOT" --no-print-directory build BIN=hugod DIST_DIR="$partial_daemon_dist" BUILDINFO="$partial_ld"
  validate_manifest "$partial_daemon_dist/build.json" "$partial_daemon_dist" "$partial_want_ver" "77" "$partial_want_commit" "$host_os" "$host_arch" hugod

  local partial_hugod="$partial_daemon_dist/${host_os}_${host_arch}/hugod${ext}"
  local partial_log="$TMP_ROOT/partial-hugod.log"
  : >"$TMP_ROOT/partial-hugod.stdout"
  : >"$partial_log"
  "$partial_hugod" --listen 127.0.0.1:0 >"$TMP_ROOT/partial-hugod.stdout" 2>"$partial_log" &
  local partial_pid=$!
  trap 'kill "$partial_pid" 2>/dev/null || true; wait "$partial_pid" 2>/dev/null || true' EXIT

  local partial_url=""
  local ptries=0
  while [ "$ptries" -lt 50 ]; do
    if [ -f "$partial_log" ]; then
      partial_url="$(sed -n 's/^hugod: listening on \(http:\/\/[^ ]*\)$/\1/p' "$partial_log" | head -n1)"
    fi
    if [ -n "$partial_url" ]; then
      break
    fi
    ptries=$((ptries + 1))
    sleep 0.1
  done
  [ -n "$partial_url" ] || fail "partial BUILDINFO hugod --listen did not report URL; log: $(cat "$partial_log")"

  python3 - "$partial_url/healthz" "$partial_daemon_dist/build.json" "$partial_want_ver" "$partial_want_commit" <<'PY'
import json
import sys
import urllib.request

url, manifest_path, want_ver, want_commit = sys.argv[1:5]
with open(manifest_path, "r", encoding="utf-8") as f:
    manifest = json.load(f)

with urllib.request.urlopen(url, timeout=5) as resp:
    if resp.status != 200:
        sys.exit(f"partial /healthz status = {resp.status}, want 200")
    if resp.headers.get("X-Hugo-Version") != want_ver:
        sys.exit(f"partial X-Hugo-Version = {resp.headers.get('X-Hugo-Version')!r}, want {want_ver!r}")
    if resp.headers.get("X-Hugo-Commit") != want_commit:
        sys.exit(f"partial X-Hugo-Commit = {resp.headers.get('X-Hugo-Commit')!r}, want {want_commit!r}")
    payload = json.loads(resp.read().decode("utf-8"))

for key in ("version", "build", "commit", "buildDate"):
    if payload.get(key) != manifest.get(key):
        sys.exit(f"partial /healthz {key} = {payload.get(key)!r} != build.json {key} = {manifest.get(key)!r}")
if payload.get("commit") != want_commit:
    sys.exit(f"partial /healthz commit = {payload.get('commit')!r}, want {want_commit!r}")
PY

  kill "$partial_pid" 2>/dev/null || true
  wait "$partial_pid" 2>/dev/null || true
  trap - EXIT

  # Verify a compiled daemon binary serves /healthz matching dist/build.json (including buildDate).
  local health_dist="$TMP_ROOT/health-dist"
  run_clean_env make -C "$REPO_ROOT" --no-print-directory build BIN=hugod DIST_DIR="$health_dist"

  local hugod_bin="$health_dist/${host_os}_${host_arch}/hugod${ext}"
  local srv_log="$TMP_ROOT/hugod.log"
  : >"$TMP_ROOT/hugod.stdout"
  : >"$srv_log"
  "$hugod_bin" --listen 127.0.0.1:0 >"$TMP_ROOT/hugod.stdout" 2>"$srv_log" &
  local srv_pid=$!
  trap 'kill "$srv_pid" 2>/dev/null || true; wait "$srv_pid" 2>/dev/null || true' EXIT

  local listen_url=""
  local tries=0
  while [ "$tries" -lt 50 ]; do
    if [ -f "$srv_log" ]; then
      listen_url="$(sed -n 's/^hugod: listening on \(http:\/\/[^ ]*\)$/\1/p' "$srv_log" | head -n1)"
    fi
    if [ -n "$listen_url" ]; then
      break
    fi
    tries=$((tries + 1))
    sleep 0.1
  done
  [ -n "$listen_url" ] || fail "hugod --listen did not report listen URL; log: $(cat "$srv_log")"

  python3 - "$listen_url/healthz" "$health_dist/build.json" "$want_version" <<'PY'
import json
import sys
import urllib.request

url, manifest_path, want_ver = sys.argv[1:4]
with open(manifest_path, "r", encoding="utf-8") as f:
    manifest = json.load(f)

with urllib.request.urlopen(url, timeout=5) as resp:
    if resp.status != 200:
        sys.exit(f"GET /healthz status = {resp.status}, want 200")
    hdr_ver = resp.headers.get("X-Hugo-Version")
    if hdr_ver != want_ver:
        sys.exit(f"X-Hugo-Version = {hdr_ver!r}, want {want_ver!r}")
    payload = json.loads(resp.read().decode("utf-8"))

for key in ("version", "build", "commit", "buildDate"):
    if payload.get(key) != manifest.get(key):
        sys.exit(f"/healthz {key} = {payload.get(key)!r} != build.json {key} = {manifest.get(key)!r}")
if payload.get("service") != "hugod":
    sys.exit(f"/healthz service = {payload.get('service')!r}, want 'hugod'")
PY

  kill "$srv_pid" 2>/dev/null || true
  wait "$srv_pid" 2>/dev/null || true
  trap - EXIT
}

run_test test_AC1_make_build_stamps_all_binaries_and_writes_manifest
run_test test_AC2_missing_version_stops_before_compiling
run_test test_AC3_manifest_determinism_cross_arch_healthz_and_portability

printf '\nSummary: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
