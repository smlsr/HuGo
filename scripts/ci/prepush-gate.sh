#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

scrub_git_local_env() {
  local local_vars var
  local_vars="$(git rev-parse --local-env-vars 2>/dev/null || printf 'GIT_DIR\nGIT_WORK_TREE\nGIT_INDEX_FILE\nGIT_COMMON_DIR\nGIT_OBJECT_DIRECTORY\nGIT_ALTERNATE_OBJECT_DIRECTORIES\nGIT_PREFIX\n')"
  while IFS= read -r var; do
    if [ -n "$var" ]; then
      unset "$var" || true
    fi
  done <<< "$local_vars"
}

stamp_path() {
  local p
  p="$(git -C "$REPO_ROOT" rev-parse --git-path .hugo-ci-local-ok)"
  case "$p" in
    /*) printf '%s\n' "$p" ;;
    *) printf '%s/%s\n' "$REPO_ROOT" "$p" ;;
  esac
}

parse_merge_tree_output() {
  local raw="$1"
  MERGE_TREE_OID="$(printf '%s\n' "$raw" | awk 'NR == 1 && /^[0-9a-f]{40}$/ { print; exit }')"
  MERGE_TREE_CONFLICT_FILES="$(printf '%s\n' "$raw" | awk 'NR == 1 { next } NF == 0 { exit } { print }')"
}

compute_merge_tree() {
  local raw rc
  set +e
  raw="$(git -C "$REPO_ROOT" merge-tree --write-tree --name-only --messages origin/main HEAD 2>&1)"
  rc=$?
  set -e
  parse_merge_tree_output "$raw"
  if [ -z "${MERGE_TREE_OID:-}" ]; then
    printf 'prepush-gate: unable to parse git merge-tree output:\n%s\n' "$raw" >&2
    exit 1
  fi
  MERGE_TREE_RC="$rc"
  MERGE_TREE_RAW="$raw"
}

read_stamp() {
  local path="$1" line key value
  STAMP_HEAD_SHA=""
  STAMP_HEAD_TREE_OID=""
  STAMP_BASE_SHA=""
  STAMP_MERGE_TREE_OID=""
  if [ ! -f "$path" ]; then
    return 0
  fi
  while IFS= read -r line; do
    key="${line%%=*}"
    value="${line#*=}"
    case "$key" in
      head_sha) STAMP_HEAD_SHA="$value" ;;
      head_tree_oid) STAMP_HEAD_TREE_OID="$value" ;;
      base_sha) STAMP_BASE_SHA="$value" ;;
      merge_tree_oid) STAMP_MERGE_TREE_OID="$value" ;;
    esac
  done < "$path"
}

stamp_matches_current_merge() {
  [ -n "${STAMP_HEAD_SHA:-}" ] && \
  [ -n "${STAMP_HEAD_TREE_OID:-}" ] && \
  [ -n "${STAMP_BASE_SHA:-}" ] && \
  [ -n "${STAMP_MERGE_TREE_OID:-}" ] && \
  [ "$STAMP_HEAD_SHA" = "$HEAD_SHA" ] && \
  [ "$STAMP_HEAD_TREE_OID" = "$HEAD_TREE_OID" ] && \
  [ "$STAMP_MERGE_TREE_OID" = "$MERGE_TREE_OID" ]
}

ci_control_paths_changed() {
  local paths="$1" path
  while IFS= read -r path; do
    case "$path" in
      .github/*|.githooks/*|Makefile|make/*|scripts/ci/*|scripts/gates/*|scripts/lint/*|scripts/openapi/*|scripts/specsync/*|scripts/testplan/*)
        return 0
        ;;
    esac
  done <<EOF
$paths
EOF
  return 1
}

segments_json_for_current_head() {
  bash "$SCRIPT_DIR/affected.sh" --base origin/main --committed-only --json
}

segments_json_for_files() {
  local files="$1"
  if [ -z "$files" ]; then
    printf '[]\n'
    return 0
  fi
  printf '%s\n' "$files" | bash "$SCRIPT_DIR/affected.sh" --stdin --json
}

segments_overlap_non_spec() {
  python3 - "$1" "$2" <<'PYEOF'
import json
import sys

left = {str(v) for v in json.loads(sys.argv[1] or "[]") if str(v) != "spec"}
right = {str(v) for v in json.loads(sys.argv[2] or "[]") if str(v) != "spec"}
sys.exit(0 if left.intersection(right) else 1)
PYEOF
}

needs_ci_local_rerun() {
  if [ -z "${STAMP_HEAD_SHA:-}" ] || [ -z "${STAMP_HEAD_TREE_OID:-}" ] || [ -z "${STAMP_BASE_SHA:-}" ] || [ -z "${STAMP_MERGE_TREE_OID:-}" ]; then
    printf 'missing or malformed local ci stamp'
    return 0
  fi

  if [ "$STAMP_HEAD_SHA" != "$HEAD_SHA" ] || [ "$STAMP_HEAD_TREE_OID" != "$HEAD_TREE_OID" ]; then
    printf 'HEAD moved since the last local ci run'
    return 0
  fi

  if [ "$STAMP_MERGE_TREE_OID" = "$MERGE_TREE_OID" ]; then
    return 1
  fi

  if [ "$STAMP_BASE_SHA" = "$BASE_SHA" ]; then
    printf 'merge-tree changed without a matching fresh stamp'
    return 0
  fi

  local upstream_files
  upstream_files="$(git -C "$REPO_ROOT" diff --no-renames --name-only "${STAMP_BASE_SHA}..origin/main" --)"
  if ci_control_paths_changed "$upstream_files"; then
    printf 'origin/main advanced in shared CI control paths'
    return 0
  fi

  local local_segments_json upstream_segments_json
  if ! local_segments_json="$(segments_json_for_current_head)"; then
    printf 'unable to resolve current affected segments'
    return 0
  fi
  if ! upstream_segments_json="$(segments_json_for_files "$upstream_files")"; then
    printf 'unable to resolve upstream affected segments'
    return 0
  fi

  if segments_overlap_non_spec "$local_segments_json" "$upstream_segments_json"; then
    printf 'origin/main advanced in an affected non-spec segment'
    return 0
  fi

  return 1
}

print_conflict_failure() {
  local file
  printf '[hugo pre-push] HEAD conflicts with live origin/main; rebase locally before pushing.\n' >&2
  if [ -n "${MERGE_TREE_CONFLICT_FILES:-}" ]; then
    printf '[hugo pre-push] conflicting files:\n' >&2
    while IFS= read -r file; do
      [ -n "$file" ] && printf '  - %s\n' "$file" >&2
    done <<EOF
$MERGE_TREE_CONFLICT_FILES
EOF
  fi
  printf '[hugo pre-push] run: git fetch origin main && git rebase origin/main\n' >&2
}

selftest() {
  local tmp_dir conflict_input path
  tmp_dir="$(mktemp -d)"

  conflict_input="$(cat <<'EOF'
9a30ccbacc0170f402ab32220e04ea8d5a756869
cmd/hugo-cloud/wire.go
scripts/ci/segments.yaml

Auto-merging cmd/hugo-cloud/wire.go
CONFLICT (content): Merge conflict in cmd/hugo-cloud/wire.go
EOF
)"
  parse_merge_tree_output "$conflict_input"
  [ "$MERGE_TREE_OID" = "9a30ccbacc0170f402ab32220e04ea8d5a756869" ]
  [ "$MERGE_TREE_CONFLICT_FILES" = "$(printf 'cmd/hugo-cloud/wire.go\nscripts/ci/segments.yaml')" ]

  [ "$(ci_control_paths_changed "$(printf 'docs/spec/CICD.md\nscripts/ci/segments.yaml')" && printf yes || printf no)" = "yes" ]
  [ "$(ci_control_paths_changed "$(printf 'docs/spec/CICD.md\ncmd/hugod/main.go')" && printf yes || printf no)" = "no" ]

  segments_overlap_non_spec '["go-bot","spec"]' '["spec","go-bot"]'
  if segments_overlap_non_spec '["web","spec"]' '["infra","spec"]'; then
    printf 'selftest: unexpected segment overlap\n' >&2
    exit 1
  fi

  path="$tmp_dir/stamp"
  cat > "$path" <<'EOF'
head_sha=abc
head_tree_oid=tree123
base_sha=def
merge_tree_oid=ghi
EOF
  read_stamp "$path"
  [ "$STAMP_HEAD_SHA" = "abc" ]
  [ "$STAMP_HEAD_TREE_OID" = "tree123" ]
  [ "$STAMP_BASE_SHA" = "def" ]
  [ "$STAMP_MERGE_TREE_OID" = "ghi" ]

  printf 'prepush-gate selftest: PASS\n'
  rm -rf "$tmp_dir"
}

scrub_git_local_env

case "${1:-}" in
  selftest|--selftest)
    selftest
    exit 0
    ;;
esac

if ! git -C "$REPO_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  printf 'prepush-gate: %s is not a git working tree\n' "$REPO_ROOT" >&2
  exit 1
fi

HEAD_SHA="$(git -C "$REPO_ROOT" rev-parse HEAD)"
HEAD_TREE_OID="$(git -C "$REPO_ROOT" rev-parse 'HEAD^{tree}')"

if ! git -C "$REPO_ROOT" fetch origin main --quiet; then
  printf '[hugo pre-push] failed to fetch live origin/main; refusing to push.\n' >&2
  exit 1
fi

BASE_SHA="$(git -C "$REPO_ROOT" rev-parse origin/main)"
STAMP_FILE="$(stamp_path)"

compute_merge_tree
if [ "$MERGE_TREE_RC" -ne 0 ]; then
  print_conflict_failure
  exit 1
fi

read_stamp "$STAMP_FILE"
if stamp_matches_current_merge; then
  printf '[hugo pre-push] local ci stamp is fresh for HEAD %s vs origin/main %s.\n' \
    "${HEAD_SHA:0:12}" "${BASE_SHA:0:12}" >&2
  exit 0
fi

rerun_reason=""
if rerun_reason="$(needs_ci_local_rerun)"; then
  printf '[hugo pre-push] local ci stamp is stale (%s); running resumable make ci-local against live origin/main...\n' "$rerun_reason" >&2
  if ! (
    cd "$REPO_ROOT"
    CI_BASE=origin/main make ci-local
  ); then
    printf '[hugo pre-push] local ci failed; push blocked before cloud CI. Fix only the failing step(s) and run '\''make ci-resume'\'' or retry '\''git push'\'' (already-passed segments will skip via cache).\n' >&2
    exit 1
  fi
  HEAD_SHA="$(git -C "$REPO_ROOT" rev-parse HEAD)"
  HEAD_TREE_OID="$(git -C "$REPO_ROOT" rev-parse 'HEAD^{tree}')"
  BASE_SHA="$(git -C "$REPO_ROOT" rev-parse origin/main)"
  compute_merge_tree
  if [ "$MERGE_TREE_RC" -ne 0 ]; then
    print_conflict_failure
    exit 1
  fi
  read_stamp "$STAMP_FILE"
  if ! stamp_matches_current_merge; then
    printf '[hugo pre-push] make ci-local passed but did not leave a fresh local ci stamp.\n' >&2
    exit 1
  fi
  printf '[hugo pre-push] local ci stamp refreshed for HEAD %s vs origin/main %s.\n' \
    "${HEAD_SHA:0:12}" "${BASE_SHA:0:12}" >&2
  exit 0
fi

printf '[hugo pre-push] reusing local ci stamp from origin/main %s because upstream changes do not touch this branch'\''s non-spec segments.\n' \
  "${STAMP_BASE_SHA:0:12}" >&2
