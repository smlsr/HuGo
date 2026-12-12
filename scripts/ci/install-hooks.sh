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
scrub_git_local_env

if ! git -C "$REPO_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  exit 0
fi

if [ ! -f "$REPO_ROOT/.githooks/pre-push" ]; then
  printf 'install-hooks.sh: missing %s\n' "$REPO_ROOT/.githooks/pre-push" >&2
  exit 1
fi

chmod +x "$REPO_ROOT/.githooks/pre-push"

current_hooks_path="$(git -C "$REPO_ROOT" config --local --get core.hooksPath 2>/dev/null || true)"
if [ "$current_hooks_path" != ".githooks" ]; then
  git -C "$REPO_ROOT" config --local core.hooksPath .githooks
  printf '[hooks] configured core.hooksPath=.githooks\n'
fi
