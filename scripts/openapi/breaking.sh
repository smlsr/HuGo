#!/usr/bin/env bash
# Runs `oasdiff breaking` on the bundled OpenAPI document against the base branch
# (default: origin/main / main / HEAD~1). Any breaking change requires BOTH:
#   1. an `API-Breaking: <reason>` trailer (in branch commits or PR body), AND
#   2. a new `CR-nnn` or `D-nnn` entry in docs/spec/CHANGES.md or docs/spec/DECISIONS.md.
#
# Operational failures (build failures, invalid specs, missing tools, exit >= 2,
# or invalid/non-JSON oasdiff output) ALWAYS exit 2 unconditionally, even when
# API-Breaking trailers and CR/D entries are present.
#
# Usage: scripts/openapi/breaking.sh [--spec PATH] [--base-ref REF]
#        [--base-spec FILE] [--head-spec FILE] [--commit-msg-file FILE]
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR

SPEC_REL="api/openapi/hugo.v1.yaml"
BASE_REF="${BASE_REF:-}"
BASE_SPEC_FILE=""
HEAD_SPEC_FILE=""
COMMIT_MSG_FILE="${COMMIT_MSG_FILE:-}"
OASDIFF_VERSION="${OASDIFF_VERSION:-v1.43.0}"
REDOCLY_VERSION="${REDOCLY_VERSION:-2.90.0}"

usage() {
  echo "usage: scripts/openapi/breaking.sh [--spec PATH] [--base-ref REF] [--base-spec FILE] [--head-spec FILE] [--commit-msg-file FILE]" >&2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --spec)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      SPEC_REL="$2"
      shift 2
      ;;
    --base-ref)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      BASE_REF="$2"
      shift 2
      ;;
    --base-spec)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      BASE_SPEC_FILE="$2"
      shift 2
      ;;
    --head-spec)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      HEAD_SPEC_FILE="$2"
      shift 2
      ;;
    --commit-msg-file)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      COMMIT_MSG_FILE="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument '$1'" >&2
      usage
      exit 2
      ;;
  esac
done

canonicalize_spec_path() {
  local root_dir="$1"
  local spec_arg="$2"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$root_dir" "$spec_arg" <<'PY'
import os, sys

repo_root = os.path.realpath(sys.argv[1])
spec_arg = sys.argv[2]

if os.path.isabs(spec_arg):
    candidate = spec_arg
elif os.path.exists(spec_arg):
    candidate = os.path.abspath(spec_arg)
elif spec_arg in (".", "..") or spec_arg.startswith(("./", "../")):
    candidate = os.path.abspath(spec_arg)
else:
    candidate = os.path.abspath(os.path.join(repo_root, spec_arg))

spec_real = os.path.realpath(candidate)
rel = os.path.relpath(spec_real, repo_root)
if rel in (".", "..") or rel.startswith(".." + os.sep) or os.path.isabs(rel):
    sys.stderr.write(
        f"openapi breaking: --spec '{spec_arg}' resolves outside repository root '{repo_root}'\n"
    )
    sys.exit(2)
print(rel.replace(os.sep, "/"))
PY
  elif command -v node >/dev/null 2>&1; then
    node - "$root_dir" "$spec_arg" <<'JS'
const fs = require('node:fs');
const path = require('node:path');

const repoRoot = fs.realpathSync(process.argv[2]);
const specArg = process.argv[3];
let candidate;
if (path.isAbsolute(specArg)) {
  candidate = specArg;
} else if (
  fs.existsSync(specArg) ||
  specArg === '.' ||
  specArg === '..' ||
  specArg.startsWith('./') ||
  specArg.startsWith('../')
) {
  candidate = path.resolve(specArg);
} else {
  candidate = path.resolve(repoRoot, specArg);
}
let specReal;
try {
  specReal = fs.realpathSync(candidate);
} catch {
  const dirReal = fs.existsSync(path.dirname(candidate))
    ? fs.realpathSync(path.dirname(candidate))
    : path.dirname(candidate);
  specReal = path.join(dirReal, path.basename(candidate));
}
const rel = path.relative(repoRoot, specReal);
if (rel === '' || rel === '.' || rel === '..' || rel.startsWith('..' + path.sep) || path.isAbsolute(rel)) {
  process.stderr.write(
    `openapi breaking: --spec '${specArg}' resolves outside repository root '${repoRoot}'\n`,
  );
  process.exit(2);
}
process.stdout.write(rel.split(path.sep).join('/') + '\n');
JS
  else
    echo "openapi breaking: python3 or node is required to canonicalize --spec path" >&2
    return 2
  fi
}

run_redocly_bundle() {
  local in_file="$1"
  local out_file="$2"
  local log_file="$3"
  local bin="${REDOCLY:-redocly}"
  if command -v "$bin" >/dev/null 2>&1; then
    "$bin" bundle "$in_file" -o "$out_file" >"$log_file" 2>&1
  elif [ "$bin" = "redocly" ] && command -v npx >/dev/null 2>&1; then
    npx --yes "@redocly/cli@${REDOCLY_VERSION}" bundle "$in_file" -o "$out_file" >"$log_file" 2>&1
  else
    echo "error: redocly CLI '$bin' not found on PATH" >"$log_file"
    return 2
  fi
}

resolve_oasdiff_bin() {
  local bin="${OASDIFF:-oasdiff}"
  if command -v "$bin" >/dev/null 2>&1; then
    command -v "$bin"
    return 0
  fi

  if [ "$bin" = "oasdiff" ] && command -v "${GO:-go}" >/dev/null 2>&1; then
    local cache_dir="${OASDIFF_CACHE_DIR:-${XDG_CACHE_HOME:-${HOME:-/tmp}/.cache}/hugo/tools}"
    if ! mkdir -p "$cache_dir" 2>/dev/null || [ ! -w "$cache_dir" ]; then
      cache_dir="$tmp_dir/tools"
      mkdir -p "$cache_dir"
    fi
    local cached_bin="${cache_dir}/oasdiff-${OASDIFF_VERSION}"
    if [ -x "$cached_bin" ]; then
      printf '%s\n' "$cached_bin"
      return 0
    fi

    local stage_dir
    stage_dir="$(mktemp -d "${cache_dir}/.oasdiff-build.XXXXXX")"
    local build_log="$tmp_dir/oasdiff-build.log"
    if ! GOBIN="$stage_dir" "${GO:-go}" install "github.com/oasdiff/oasdiff@${OASDIFF_VERSION}" >"$build_log" 2>&1 || [ ! -x "$stage_dir/oasdiff" ]; then
      echo "openapi breaking: operational failure — failed to compile github.com/oasdiff/oasdiff@${OASDIFF_VERSION}:" >&2
      cat "$build_log" >&2
      rm -rf "$stage_dir"
      return 2
    fi
    mv -f "$stage_dir/oasdiff" "$cached_bin"
    rm -rf "$stage_dir"
    printf '%s\n' "$cached_bin"
    return 0
  fi

  echo "openapi breaking: operational failure — oasdiff binary '$bin' not found and Go toolchain unavailable" >&2
  return 2
}

validate_oasdiff_json() {
  local mode="$1"
  local json_file="$2"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$mode" "$json_file" <<'PY'
import json, sys

mode, path = sys.argv[1], sys.argv[2]
try:
    with open(path, "r", encoding="utf-8") as fh:
        raw = fh.read().strip()
    if not raw:
        sys.exit(1)
    data = json.loads(raw)
except Exception:
    sys.exit(1)

if not isinstance(data, list):
    sys.exit(1)

if mode == "breaking":
    if len(data) == 0:
        sys.exit(1)
    for item in data:
        if not isinstance(item, dict) or not isinstance(item.get("id"), str) or not isinstance(item.get("text"), str):
            sys.exit(1)
sys.exit(0)
PY
  elif command -v node >/dev/null 2>&1; then
    node - "$mode" "$json_file" <<'JS'
const fs = require('node:fs');
const [mode, file] = process.argv.slice(2);
let data;
try {
  const raw = fs.readFileSync(file, 'utf8').trim();
  if (!raw) process.exit(1);
  data = JSON.parse(raw);
} catch {
  process.exit(1);
}
if (!Array.isArray(data)) process.exit(1);
if (mode === 'breaking') {
  if (data.length === 0) process.exit(1);
  for (const item of data) {
    if (!item || typeof item !== 'object' || typeof item.id !== 'string' || typeof item.text !== 'string') {
      process.exit(1);
    }
  }
}
process.exit(0);
JS
  else
    echo "openapi breaking: python3 or node is required to validate oasdiff JSON output" >&2
    return 2
  fi
}

format_oasdiff_changes() {
  local json_file="$1"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$json_file" <<'PY'
import json, sys

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    data = json.load(fh)
for item in data:
    op = item.get("operation", "")
    path = item.get("path", "")
    loc = f" {op} {path}".rstrip() if (op or path) else ""
    print(f"  [{item.get('id', 'unknown')}]{loc}: {item.get('text', '')}")
PY
  elif command -v node >/dev/null 2>&1; then
    node - "$json_file" <<'JS'
const fs = require('node:fs');
const data = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
for (const item of data) {
  const loc = item.operation || item.path ? ` ${item.operation || ''} ${item.path || ''}`.trimEnd() : '';
  console.log(`  [${item.id || 'unknown'}]${loc}: ${item.text || ''}`);
}
JS
  else
    cat "$json_file"
  fi
}

tmp_dir="$(mktemp -d)"
trap 'rm -rf "$tmp_dir"' EXIT

compare_base=""
compare_label=""
in_git=0
repo_root=""
if repo_root="$(git rev-parse --show-toplevel 2>/dev/null)"; then
  in_git=1
fi

if [ -z "$BASE_SPEC_FILE" ] && [ "$in_git" -eq 1 ]; then
  if ! SPEC_REL="$(canonicalize_spec_path "$repo_root" "$SPEC_REL")"; then
    exit 2
  fi
fi

if [ -z "$HEAD_SPEC_FILE" ]; then
  if [ "$in_git" -eq 1 ] && [ -z "$BASE_SPEC_FILE" ]; then
    HEAD_SPEC_FILE="${repo_root}/${SPEC_REL}"
  else
    HEAD_SPEC_FILE="$SPEC_REL"
  fi
fi

if [ ! -f "$HEAD_SPEC_FILE" ]; then
  echo "openapi breaking: head spec not found: $HEAD_SPEC_FILE" >&2
  exit 2
fi

if [ -n "$BASE_SPEC_FILE" ]; then
  if [ ! -f "$BASE_SPEC_FILE" ]; then
    echo "openapi breaking: base spec not found: $BASE_SPEC_FILE" >&2
    exit 2
  fi
  compare_label="$BASE_SPEC_FILE"
  if [ "$in_git" -eq 1 ]; then
    if [ -n "$BASE_REF" ] && git -C "$repo_root" rev-parse --verify "${BASE_REF}^{commit}" >/dev/null 2>&1; then
      compare_base="$(git -C "$repo_root" merge-base "$BASE_REF" HEAD 2>/dev/null || git -C "$repo_root" rev-parse "${BASE_REF}^{commit}")"
    elif git -C "$repo_root" rev-parse --verify "HEAD^{commit}" >/dev/null 2>&1; then
      compare_base="$(git -C "$repo_root" rev-parse "HEAD^{commit}")"
    fi
  fi
  if ! run_redocly_bundle "$BASE_SPEC_FILE" "$tmp_dir/base.bundled.yaml" "$tmp_dir/bundle-base.log"; then
    cat "$tmp_dir/bundle-base.log" >&2
    exit 2
  fi
else
  if [ "$in_git" -ne 1 ]; then
    echo "openapi breaking: not inside a git work tree and --base-spec was not provided; skipping"
    exit 0
  fi

  resolved_ref=""
  if [ -n "$BASE_REF" ]; then
    if ! git -C "$repo_root" rev-parse --verify "${BASE_REF}^{commit}" >/dev/null 2>&1; then
      echo "openapi breaking: requested BASE_REF '$BASE_REF' does not resolve to a commit" >&2
      exit 2
    fi
    resolved_ref="$BASE_REF"
  else
    if [ -n "${GITHUB_BASE_REF:-}" ] && git -C "$repo_root" rev-parse --verify "origin/${GITHUB_BASE_REF}^{commit}" >/dev/null 2>&1; then
      resolved_ref="origin/${GITHUB_BASE_REF}"
    elif git -C "$repo_root" rev-parse --verify "origin/main^{commit}" >/dev/null 2>&1; then
      resolved_ref="origin/main"
    elif git -C "$repo_root" rev-parse --verify "main^{commit}" >/dev/null 2>&1; then
      resolved_ref="main"
    elif git -C "$repo_root" rev-parse --verify "HEAD~1^{commit}" >/dev/null 2>&1; then
      resolved_ref="HEAD~1"
    elif git -C "$repo_root" rev-parse --verify "HEAD^{commit}" >/dev/null 2>&1; then
      # Shallow single-commit checkout: still compare uncommitted working-tree edits against HEAD.
      spec_dir_rel="$(dirname "$SPEC_REL")"
      if [ -n "$(git -C "$repo_root" status --porcelain -- "$spec_dir_rel" "$SPEC_REL")" ]; then
        resolved_ref="HEAD"
      else
        echo "openapi breaking: OK (no base ref in shallow single-commit checkout; no uncommitted spec edits)"
        exit 0
      fi
    else
      echo "openapi breaking: OK (repository has no commits yet; skipping base comparison)"
      exit 0
    fi
  fi

  compare_base="$(git -C "$repo_root" merge-base "$resolved_ref" HEAD 2>/dev/null || git -C "$repo_root" rev-parse "${resolved_ref}^{commit}")"
  compare_label="${resolved_ref} (${compare_base:0:9})"

  if ! git -C "$repo_root" cat-file -e "${compare_base}:${SPEC_REL}" 2>/dev/null; then
    echo "openapi breaking: OK (base spec ${SPEC_REL} did not exist at ${compare_label}; treating as initial spec)"
    exit 0
  fi

  mkdir -p "$tmp_dir/base"
  spec_dir="$(dirname "$SPEC_REL")"
  if [ "$spec_dir" = "." ]; then
    git -C "$repo_root" archive "$compare_base" | tar -x -C "$tmp_dir/base"
  else
    git -C "$repo_root" archive "$compare_base" "$spec_dir" | tar -x -C "$tmp_dir/base"
  fi
  if ! run_redocly_bundle "$tmp_dir/base/$SPEC_REL" "$tmp_dir/base.bundled.yaml" "$tmp_dir/bundle-base.log"; then
    cat "$tmp_dir/bundle-base.log" >&2
    exit 2
  fi
fi

if ! run_redocly_bundle "$HEAD_SPEC_FILE" "$tmp_dir/head.bundled.yaml" "$tmp_dir/bundle-head.log"; then
  cat "$tmp_dir/bundle-head.log" >&2
  exit 2
fi

if ! oasdiff_bin="$(resolve_oasdiff_bin)"; then
  exit 2
fi

diff_json="$tmp_dir/oasdiff.json"
diff_err="$tmp_dir/oasdiff.err"
rc=0
"$oasdiff_bin" breaking --fail-on ERR --format json "$tmp_dir/base.bundled.yaml" "$tmp_dir/head.bundled.yaml" >"$diff_json" 2>"$diff_err" || rc=$?

if [ "$rc" -eq 0 ]; then
  if ! validate_oasdiff_json ok "$diff_json"; then
    echo "openapi breaking: operational failure — oasdiff exited 0 with invalid JSON output:" >&2
    cat "$diff_json" >&2
    cat "$diff_err" >&2
    exit 2
  fi
  echo "openapi breaking: OK (no breaking changes vs ${compare_label})"
  exit 0
fi

if [ "$rc" -ne 1 ]; then
  echo "openapi breaking: operational failure — oasdiff exited with status ${rc}:" >&2
  cat "$diff_err" >&2
  cat "$diff_json" >&2
  exit 2
fi

if ! validate_oasdiff_json breaking "$diff_json"; then
  echo "openapi breaking: operational failure — oasdiff exited 1 without valid breaking-change JSON output:" >&2
  cat "$diff_err" >&2
  cat "$diff_json" >&2
  exit 2
fi

# Confirmed exit code 1 with valid breaking-change JSON output. Verify both governance requirements:
#   1. `API-Breaking: <reason>` trailer
#   2. New `CR-nnn` or `D-nnn` entry in docs/spec/CHANGES.md or docs/spec/DECISIONS.md
trailer_text="$tmp_dir/trailers.txt"
: >"$trailer_text"

if [ "$in_git" -eq 1 ] && [ -n "$compare_base" ]; then
  git -C "$repo_root" log --format=%B "${compare_base}..HEAD" >>"$trailer_text" 2>/dev/null || true
fi
if [ -n "$COMMIT_MSG_FILE" ] && [ -f "$COMMIT_MSG_FILE" ]; then
  printf '\n' >>"$trailer_text"
  cat "$COMMIT_MSG_FILE" >>"$trailer_text"
fi
if [ -n "${PR_BODY_FILE:-}" ] && [ -f "${PR_BODY_FILE}" ]; then
  printf '\n' >>"$trailer_text"
  cat "${PR_BODY_FILE}" >>"$trailer_text"
fi
if [ -n "${PR_BODY:-}" ]; then
  printf '\n%s\n' "${PR_BODY}" >>"$trailer_text"
fi
if [ -n "${GITHUB_PR_BODY:-}" ]; then
  printf '\n%s\n' "${GITHUB_PR_BODY}" >>"$trailer_text"
fi

has_breaking_trailer=0
if grep -Eq '^[[:space:]]*API-Breaking:[[:space:]]+[^[:space:]].*$' "$trailer_text"; then
  has_breaking_trailer=1
fi

spec_diff="$tmp_dir/spec-diff.txt"
: >"$spec_diff"
if [ "$in_git" -eq 1 ] && [ -n "$compare_base" ]; then
  git -C "$repo_root" diff --unified=0 "$compare_base" -- docs/spec/CHANGES.md docs/spec/DECISIONS.md >>"$spec_diff" 2>/dev/null || true
  for f in docs/spec/CHANGES.md docs/spec/DECISIONS.md; do
    if [ -f "${repo_root}/${f}" ] && ! git -C "$repo_root" cat-file -e "${compare_base}:${f}" 2>/dev/null; then
      sed 's/^/+/' "${repo_root}/${f}" >>"$spec_diff"
    fi
  done
fi

has_spec_entry=0
if grep -Ev '^\+\+\+' "$spec_diff" | grep -Eq '^\+[[:space:]]*(\|[[:space:]]*)?(#{1,6}[[:space:]]*)?(CR|D)-[0-9]{3,}\b'; then
  has_spec_entry=1
fi

if [ "$has_breaking_trailer" -eq 1 ] && [ "$has_spec_entry" -eq 1 ]; then
  echo "openapi breaking: OK (breaking changes vs ${compare_label} approved by API-Breaking trailer and CR/D spec entry)"
  exit 0
fi

echo "openapi breaking: FAILED — breaking API change(s) detected vs ${compare_label}:" >&2
format_oasdiff_changes "$diff_json" >&2
if [ "$has_breaking_trailer" -ne 1 ]; then
  echo "  - missing required 'API-Breaking: <reason>' trailer in commit messages or PR description" >&2
fi
if [ "$has_spec_entry" -ne 1 ]; then
  echo "  - missing required CR-nnn or D-nnn entry in docs/spec/CHANGES.md or docs/spec/DECISIONS.md" >&2
fi
exit 1
