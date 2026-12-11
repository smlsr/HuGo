#!/usr/bin/env bash
# Executes lint, unit, or contract checks for the spec CI segment.
# Always enforces the read-only HUGO/ pack rule; delegates to scripts/specsync/check.sh once CON-SPEC-SYNC lands.
# Usage: scripts/ci/spec-segment.sh <lint|unit|contract>
set -euo pipefail

phase="${1:?usage: spec-segment.sh <lint|unit|contract>}"

check_pack_readonly() {
  if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    echo "spec-segment: not inside a git working tree; cannot verify HUGO/ read-only rule" >&2
    exit 1
  fi

  local base_explicit=0
  local base_ref="origin/main"
  if [ -n "${CI_BASE:-}" ]; then
    base_ref="$CI_BASE"
    base_explicit=1
  fi

  local resolved_base=""
  if [ "$base_explicit" -eq 1 ]; then
    if ! git rev-parse --verify --quiet "${base_ref}^{commit}" >/dev/null 2>&1; then
      printf 'spec-segment: explicit CI_BASE %q cannot be resolved; cannot verify HUGO/ read-only rule (run '\''git fetch origin main'\'' or set CI_BASE to a valid ref)\n' "$base_ref" >&2
      exit 1
    fi
    if ! git merge-base "$base_ref" HEAD >/dev/null 2>&1; then
      printf 'spec-segment: no common merge-base between CI_BASE %q and HEAD (shallow clone or unrelated history; run '\''git fetch --unshallow'\'' or '\''git fetch origin main'\'')\n' "$base_ref" >&2
      exit 1
    fi
    resolved_base="$base_ref"
  else
    if git rev-parse --verify --quiet "origin/main^{commit}" >/dev/null 2>&1 && git merge-base origin/main HEAD >/dev/null 2>&1; then
      resolved_base="origin/main"
    elif git rev-parse --verify --quiet "main^{commit}" >/dev/null 2>&1 && git merge-base main HEAD >/dev/null 2>&1; then
      resolved_base="main"
    else
      printf 'spec-segment: cannot resolve origin/main or main with a common merge-base to verify HUGO/ read-only rule (run '\''git fetch origin main'\'' or set CI_BASE)\n' >&2
      exit 1
    fi
  fi

  local committed_diff wt_diff staged_diff untracked_files
  committed_diff="$(git diff --no-renames --name-only "${resolved_base}..." -- HUGO)" || {
    printf 'spec-segment: git diff --no-renames --name-only %s... -- HUGO failed\n' "$resolved_base" >&2
    exit 1
  }
  wt_diff="$(git diff --no-renames --name-only -- HUGO)" || {
    echo "spec-segment: git diff --no-renames --name-only -- HUGO failed" >&2
    exit 1
  }
  staged_diff="$(git diff --no-renames --cached --name-only -- HUGO)" || {
    echo "spec-segment: git diff --no-renames --cached --name-only -- HUGO failed" >&2
    exit 1
  }
  untracked_files="$(git ls-files --others --exclude-standard -- HUGO)" || {
    echo "spec-segment: git ls-files --others --exclude-standard -- HUGO failed" >&2
    exit 1
  }

  local hugo_changes=""
  hugo_changes="$({
    printf '%s\n' "$committed_diff"
    printf '%s\n' "$wt_diff"
    printf '%s\n' "$staged_diff"
    printf '%s\n' "$untracked_files"
  } | awk 'NF && !seen[$0]++')"

  if [ -n "$hugo_changes" ]; then
    printf 'pack is read-only: HUGO/** must not be edited:\n%s\n' "$hugo_changes" >&2
    exit 1
  fi
}

case "$phase" in
  lint)
    check_pack_readonly
    if [ ! -d docs/spec ]; then
      echo "docs/spec/ directory is missing" >&2
      exit 1
    fi
    echo "[spec-segment:lint] HUGO/ read-only and docs/spec/ checks passed"
    ;;
  unit)
    check_pack_readonly
    if [ -f scripts/specsync/check.sh ]; then
      bash scripts/specsync/check.sh
    else
      echo "[spec-segment:unit] scripts/specsync/check.sh not yet present (owned by CON-SPEC-SYNC)"
    fi
    ;;
  contract)
    if [ -f scripts/docs/check.sh ]; then
      bash scripts/docs/check.sh
    else
      echo "[spec-segment:contract] scripts/docs/check.sh not yet present; skipping"
    fi
    ;;
  *)
    printf 'spec-segment.sh: unknown phase %q\n' "$phase" >&2
    exit 2
    ;;
esac
