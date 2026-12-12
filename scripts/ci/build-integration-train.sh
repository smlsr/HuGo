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

usage() {
  cat <<'EOF'
Usage: scripts/ci/build-integration-train.sh [--name BRANCH] [--worktree DIR] <t/ID-slug>...

Builds an integration-train branch from live origin/main by merging 5-8 approved
ticket branches in the order provided. Each successful merge is verified with:

  make gen
  make ci-local

Branches that conflict or fail local CI are dropped automatically so one bad
branch does not stall the train. The resulting train worktree is left on disk
with one squashed commit whose message preserves every included Ticket trailer.

Options:
  --name BRANCH     Train branch name to create inside the temp worktree
  --worktree DIR    Existing-empty or new directory for the integration worktree
  --selftest        Run parser/collector selftests
  -h, --help        Show this help
EOF
}

append_unique() {
  local value="$1"
  shift
  local existing
  for existing in "$@"; do
    if [ "$existing" = "$value" ]; then
      return 1
    fi
  done
  return 0
}

collect_ticket_trailers() {
  local range="$1"
  git -C "$TRAIN_REPO_ROOT" log --format=%B "$range" | awk '
    BEGIN { IGNORECASE = 1 }
    /^Ticket:[[:space:]]*/ {
      value = $0
      sub(/^[Tt][Ii][Cc][Kk][Ee][Tt]:[[:space:]]*/, "", value)
      gsub(/[[:space:]]+$/, "", value)
      if (value != "" && !seen[value]++) {
        print value
      }
    }
  '
}

ensure_clean_merge_abort() {
  if git -C "$TRAIN_REPO_ROOT" rev-parse --verify --quiet MERGE_HEAD >/dev/null 2>&1; then
    git -C "$TRAIN_REPO_ROOT" merge --abort >/dev/null 2>&1 || true
  fi
}

reset_train_to() {
  local target="$1"
  git -C "$TRAIN_REPO_ROOT" reset --hard "$target" >/dev/null
  git -C "$TRAIN_REPO_ROOT" clean -fd >/dev/null
}

resolve_branch_ref() {
  local branch="$1"
  if git -C "$REPO_ROOT" show-ref --verify --quiet "refs/remotes/origin/${branch}"; then
    printf 'refs/remotes/origin/%s\n' "$branch"
    return 0
  fi
  if git -C "$REPO_ROOT" show-ref --verify --quiet "refs/heads/${branch}"; then
    printf 'refs/heads/%s\n' "$branch"
    return 0
  fi
  if git -C "$REPO_ROOT" fetch --quiet origin "${branch}:refs/remotes/origin/${branch}"; then
    printf 'refs/remotes/origin/%s\n' "$branch"
    return 0
  fi
  return 1
}

resolve_git_dir() {
  local repo_dir="$1" gd
  gd="$(git -C "$repo_dir" rev-parse --git-dir)"
  case "$gd" in
    /*) printf '%s\n' "$gd" ;;
    *) (cd "${repo_dir}/${gd}" && pwd -P) ;;
  esac
}

selftest() {
  local tmp tickets origin_git main_repo wt_dir train_git_dir commit_msg commit_count
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN

  # 1. Unit check for Ticket trailer deduplication.
  local unit_repo="${tmp}/unit"
  mkdir -p "$unit_repo"
  git -C "$unit_repo" init -q -b main
  git -C "$unit_repo" config user.name "HuGo Test"
  git -C "$unit_repo" config user.email "hugo-test@example.com"
  printf 'hello\n' > "${unit_repo}/file.txt"
  git -C "$unit_repo" add file.txt
  git -C "$unit_repo" commit -q -m $'First\n\nTicket: ABC-1'
  printf 'more\n' >> "${unit_repo}/file.txt"
  git -C "$unit_repo" add file.txt
  git -C "$unit_repo" commit -q -m $'Second\n\nTicket: ABC-2\nTicket: ABC-1'
  TRAIN_REPO_ROOT="$unit_repo"
  tickets="$(collect_ticket_trailers HEAD~1..HEAD)"
  [ "$tickets" = "$(printf 'ABC-2\nABC-1')" ] || {
    printf 'selftest: unexpected ticket trailer collection:\n%s\n' "$tickets" >&2
    return 1
  }

  # 2. End-to-end check on a real temporary linked git worktree (.git is a regular file).
  origin_git="${tmp}/origin.git"
  main_repo="${tmp}/repo"
  wt_dir="${tmp}/train-wt"
  git init --bare -q "$origin_git"
  mkdir -p "${main_repo}/scripts/ci"
  cp "${BASH_SOURCE[0]}" "${main_repo}/scripts/ci/build-integration-train.sh"
  chmod +x "${main_repo}/scripts/ci/build-integration-train.sh"
  cat > "${main_repo}/Makefile" <<'MKEOF'
.PHONY: gen ci-local
gen:
	@if [ -f needs_gen.txt ]; then printf 'generated\n' > generated.txt; fi
ci-local:
	@if [ -f fail_ci.txt ]; then echo "synthetic ci-local failure" >&2; exit 1; fi
	@echo "synthetic ci-local pass"
MKEOF
  printf 'base\n' > "${main_repo}/shared.txt"
  git -C "$main_repo" init -q -b main
  git -C "$main_repo" config user.name "HuGo Test"
  git -C "$main_repo" config user.email "hugo-test@example.com"
  git -C "$main_repo" remote add origin "$origin_git"
  git -C "$main_repo" add -A
  git -C "$main_repo" commit -q -m "initial baseline"
  git -C "$main_repo" push -q -u origin main

  # Branch 1: clean merge + triggers make gen auto-amend.
  git -C "$main_repo" checkout -q -b t/T-01-alpha main
  printf 'alpha\n' > "${main_repo}/alpha.txt"
  printf 'yes\n' > "${main_repo}/needs_gen.txt"
  git -C "$main_repo" add alpha.txt needs_gen.txt
  git -C "$main_repo" commit -q -m $'[T-01] alpha\n\nTicket: T-01'
  git -C "$main_repo" push -q origin t/T-01-alpha

  # Branch 2: clean merge editing shared.txt.
  git -C "$main_repo" checkout -q -b t/T-02-beta main
  printf 'beta\n' > "${main_repo}/shared.txt"
  git -C "$main_repo" add shared.txt
  git -C "$main_repo" commit -q -m $'[T-02] beta\n\nTicket: T-02'
  git -C "$main_repo" push -q origin t/T-02-beta

  # Branch 3: conflicts with t/T-02-beta on shared.txt -> must be dropped cleanly.
  git -C "$main_repo" checkout -q -b t/T-03-conflict main
  printf 'conflict\n' > "${main_repo}/shared.txt"
  git -C "$main_repo" add shared.txt
  git -C "$main_repo" commit -q -m $'[T-03] conflict\n\nTicket: T-03'
  git -C "$main_repo" push -q origin t/T-03-conflict

  # Branch 4: merges cleanly but fails make ci-local -> must be dropped cleanly.
  git -C "$main_repo" checkout -q -b t/T-04-badci main
  printf 'boom\n' > "${main_repo}/fail_ci.txt"
  git -C "$main_repo" add fail_ci.txt
  git -C "$main_repo" commit -q -m $'[T-04] bad ci\n\nTicket: T-04'
  git -C "$main_repo" push -q origin t/T-04-badci

  # Branch 5: clean merge after dropped branches.
  git -C "$main_repo" checkout -q -b t/T-05-gamma main
  printf 'gamma\n' > "${main_repo}/gamma.txt"
  git -C "$main_repo" add gamma.txt
  git -C "$main_repo" commit -q -m $'[T-05] gamma\n\nTicket: T-05'
  git -C "$main_repo" push -q origin t/T-05-gamma

  git -C "$main_repo" checkout -q main
  bash "${main_repo}/scripts/ci/build-integration-train.sh" \
    --name integration-train-selftest \
    --worktree "$wt_dir" \
    t/T-01-alpha t/T-02-beta t/T-03-conflict t/T-04-badci t/T-05-gamma >/dev/null

  [ -f "${wt_dir}/.git" ] && [ ! -d "${wt_dir}/.git" ] || {
    printf 'selftest: expected %s/.git to be a linked-worktree regular file\n' "$wt_dir" >&2
    return 1
  }
  train_git_dir="$(resolve_git_dir "$wt_dir")"
  [ -d "$train_git_dir" ] && [ -s "${train_git_dir}/.integration-train-message.txt" ] && [ -s "${train_git_dir}/.integration-train-report.txt" ] || {
    printf 'selftest: expected train metadata files inside resolved gitdir %s\n' "$train_git_dir" >&2
    return 1
  }
  [ -f "${wt_dir}/alpha.txt" ] && [ -f "${wt_dir}/generated.txt" ] && [ -f "${wt_dir}/gamma.txt" ] || {
    printf 'selftest: missing expected accepted files in train worktree\n' >&2
    return 1
  }
  [ ! -e "${wt_dir}/fail_ci.txt" ] || {
    printf 'selftest: dropped bad-ci file leaked into train worktree\n' >&2
    return 1
  }
  [ "$(cat "${wt_dir}/shared.txt")" = "beta" ] || {
    printf 'selftest: unexpected shared.txt contents: %s\n' "$(cat "${wt_dir}/shared.txt")" >&2
    return 1
  }
  [ -z "$(git -C "$wt_dir" status --porcelain)" ] || {
    printf 'selftest: train worktree is not clean\n' >&2
    return 1
  }
  commit_count="$(git -C "$wt_dir" rev-list --count origin/main..HEAD)"
  [ "$commit_count" = "1" ] || {
    printf 'selftest: expected 1 squashed commit ahead of origin/main, got %s\n' "$commit_count" >&2
    return 1
  }
  commit_msg="$(git -C "$wt_dir" log -1 --format=%B)"
  for expected in "Ticket: T-01" "Ticket: T-02" "Ticket: T-05" "t/T-03-conflict (merge conflict)" "t/T-04-badci (make ci-local failed)"; do
    printf '%s\n' "$commit_msg" | grep -Fq -- "$expected" || {
      printf 'selftest: combined commit message missing %q:\n%s\n' "$expected" "$commit_msg" >&2
      return 1
    }
  done
  for forbidden in "Ticket: T-03" "Ticket: T-04"; do
    if printf '%s\n' "$commit_msg" | grep -Fq -- "$forbidden"; then
      printf 'selftest: combined commit message leaked dropped trailer %q:\n%s\n' "$forbidden" "$commit_msg" >&2
      return 1
    fi
  done

  git -C "$main_repo" worktree remove --force "$wt_dir" >/dev/null 2>&1 || true
  printf 'build-integration-train selftest: PASS\n'
}

scrub_git_local_env
unset MAKEFLAGS MFLAGS MAKEOVERRIDES || true

TRAIN_BRANCH=""
WORKTREE_DIR=""
BRANCHES=()

while [ $# -gt 0 ]; do
  case "$1" in
    --name)
      TRAIN_BRANCH="${2:?--name requires a branch name}"
      shift 2
      ;;
    --worktree)
      WORKTREE_DIR="${2:?--worktree requires a directory}"
      shift 2
      ;;
    --selftest)
      selftest
      exit 0
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      while [ $# -gt 0 ]; do
        BRANCHES+=("$1")
        shift
      done
      ;;
    -*)
      printf 'build-integration-train: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
    *)
      BRANCHES+=("$1")
      shift
      ;;
  esac
done

if [ "${#BRANCHES[@]}" -lt 5 ] || [ "${#BRANCHES[@]}" -gt 8 ]; then
  printf 'build-integration-train: expected 5-8 ticket branches, got %d\n' "${#BRANCHES[@]}" >&2
  usage >&2
  exit 2
fi

for branch in "${BRANCHES[@]}"; do
  case "$branch" in
    t/*) ;;
    *)
      printf 'build-integration-train: invalid ticket branch %q (expected t/<ID>-<slug>)\n' "$branch" >&2
      exit 2
      ;;
  esac
done

if ! git -C "$REPO_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  printf 'build-integration-train: %s is not a git working tree\n' "$REPO_ROOT" >&2
  exit 1
fi

git -C "$REPO_ROOT" fetch --quiet origin main
BASE_MAIN_SHA="$(git -C "$REPO_ROOT" rev-parse origin/main)"
for branch in "${BRANCHES[@]}"; do
  if ! resolve_branch_ref "$branch" >/dev/null; then
    printf 'build-integration-train: unable to resolve branch %q from local refs or origin\n' "$branch" >&2
    exit 1
  fi
done

timestamp="$(date -u +%Y%m%d%H%M%S)"
TRAIN_BRANCH="${TRAIN_BRANCH:-integration-train-${timestamp}}"
WORKTREE_DIR="${WORKTREE_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/hugo-train.${timestamp}.XXXXXX")}"

if [ -e "$WORKTREE_DIR" ] && [ -n "$(ls -A "$WORKTREE_DIR" 2>/dev/null)" ]; then
  printf 'build-integration-train: worktree dir must be empty: %s\n' "$WORKTREE_DIR" >&2
  exit 1
fi
mkdir -p "$WORKTREE_DIR"

if git -C "$REPO_ROOT" show-ref --verify --quiet "refs/heads/${TRAIN_BRANCH}"; then
  printf 'build-integration-train: local branch %q already exists\n' "$TRAIN_BRANCH" >&2
  exit 1
fi

git -C "$REPO_ROOT" worktree add -b "$TRAIN_BRANCH" "$WORKTREE_DIR" "$BASE_MAIN_SHA" >/dev/null
TRAIN_REPO_ROOT="$WORKTREE_DIR"
TRAIN_GIT_DIR="$(resolve_git_dir "$WORKTREE_DIR")"
MESSAGE_FILE="${TRAIN_GIT_DIR}/.integration-train-message.txt"
REPORT_FILE="${TRAIN_GIT_DIR}/.integration-train-report.txt"
LOG_DIR="$(mktemp -d "${TMPDIR:-/tmp}/hugo-train-logs.XXXXXX")"
trap 'rm -rf "$LOG_DIR"' EXIT

included_branches=()
dropped_branches=()
ticket_ids=()

for branch in "${BRANCHES[@]}"; do
  branch_ref="$(resolve_branch_ref "$branch")"
  before_sha="$(git -C "$TRAIN_REPO_ROOT" rev-parse HEAD)"

  printf '[integration-train] merging %s onto %s\n' "$branch" "$TRAIN_BRANCH"
  if ! git -C "$TRAIN_REPO_ROOT" merge --no-ff --no-edit "$branch_ref" >"${LOG_DIR}/merge.log" 2>&1; then
    conflict_files="$(git -C "$TRAIN_REPO_ROOT" diff --name-only --diff-filter=U || true)"
    ensure_clean_merge_abort
    if [ -n "$conflict_files" ]; then
      dropped_branches+=("${branch}|merge conflict|$(printf '%s' "$conflict_files" | tr '\n' ',' | sed 's/,$//')")
    else
      dropped_branches+=("${branch}|merge failure|$(tr '\n' ' ' <"${LOG_DIR}/merge.log" | sed 's/[[:space:]]\+/ /g')")
    fi
    reset_train_to "$before_sha"
    continue
  fi

  if ! (cd "$TRAIN_REPO_ROOT" && make gen >"${LOG_DIR}/gen.log" 2>&1); then
    dropped_branches+=("${branch}|make gen failed|$(tr '\n' ' ' <"${LOG_DIR}/gen.log" | sed 's/[[:space:]]\+/ /g')")
    reset_train_to "$before_sha"
    continue
  fi

  if [ -n "$(git -C "$TRAIN_REPO_ROOT" status --porcelain)" ]; then
    git -C "$TRAIN_REPO_ROOT" add -A
    git -C "$TRAIN_REPO_ROOT" commit --amend --no-edit >/dev/null
  fi

  if ! (cd "$TRAIN_REPO_ROOT" && CI_BASE=origin/main make ci-local >"${LOG_DIR}/ci.log" 2>&1); then
    dropped_branches+=("${branch}|make ci-local failed|$(tr '\n' ' ' <"${LOG_DIR}/ci.log" | sed 's/[[:space:]]\+/ /g')")
    reset_train_to "$before_sha"
    continue
  fi

  branch_tickets=()
  while IFS= read -r ticket; do
    [ -n "$ticket" ] && branch_tickets+=("$ticket")
  done <<EOF
$(collect_ticket_trailers "${before_sha}..HEAD")
EOF
  if [ "${#branch_tickets[@]}" -eq 0 ]; then
    dropped_branches+=("${branch}|missing Ticket trailer|no Ticket: <ID> trailer found in merged commits")
    reset_train_to "$before_sha"
    continue
  fi

  included_branches+=("$branch")
  for ticket in "${branch_tickets[@]}"; do
    if [ "${#ticket_ids[@]}" -eq 0 ] || append_unique "$ticket" "${ticket_ids[@]}"; then
      ticket_ids+=("$ticket")
    fi
  done
done

if [ "${#included_branches[@]}" -eq 0 ]; then
  printf 'build-integration-train: no branches were accepted into the train\n' >&2
  if [ "${#dropped_branches[@]}" -gt 0 ]; then
    printf 'Dropped branches:\n' >&2
    for entry in "${dropped_branches[@]}"; do
      IFS='|' read -r dropped reason detail <<EOF
$entry
EOF
      printf '  - %s (%s)\n' "$dropped" "$reason" >&2
      [ -n "$detail" ] && printf '    %s\n' "$detail" >&2
    done
  fi
  exit 1
fi

subject="Integration train (${#included_branches[@]} branches)"
{
  printf '%s\n\n' "$subject"
  printf 'Included branches (merge order):\n'
  for branch in "${included_branches[@]}"; do
    printf -- '- %s\n' "$branch"
  done
  if [ "${#dropped_branches[@]}" -gt 0 ]; then
    printf '\nDropped branches:\n'
    for entry in "${dropped_branches[@]}"; do
      IFS='|' read -r dropped reason detail <<EOF
$entry
EOF
      printf -- '- %s (%s)\n' "$dropped" "$reason"
      [ -n "$detail" ] && printf '  %s\n' "$detail"
    done
  fi
  printf '\n'
  for ticket in "${ticket_ids[@]}"; do
    printf 'Ticket: %s\n' "$ticket"
  done
} > "$MESSAGE_FILE"

git -C "$TRAIN_REPO_ROOT" reset --soft "$BASE_MAIN_SHA"
git -C "$TRAIN_REPO_ROOT" commit -F "$MESSAGE_FILE" >/dev/null

{
  printf 'Integration train ready.\n'
  printf 'Branch: %s\n' "$TRAIN_BRANCH"
  printf 'Worktree: %s\n' "$WORKTREE_DIR"
  printf 'Commit: %s\n' "$(git -C "$TRAIN_REPO_ROOT" rev-parse HEAD)"
  printf '\nIncluded branches:\n'
  for branch in "${included_branches[@]}"; do
    printf '  - %s\n' "$branch"
  done
  if [ "${#dropped_branches[@]}" -gt 0 ]; then
    printf '\nDropped branches:\n'
    for entry in "${dropped_branches[@]}"; do
      IFS='|' read -r dropped reason detail <<EOF
$entry
EOF
      printf '  - %s (%s)\n' "$dropped" "$reason"
      [ -n "$detail" ] && printf '    %s\n' "$detail"
    done
  fi
  printf '\nCombined commit message:\n'
  cat "$MESSAGE_FILE"
} | tee "$REPORT_FILE"
