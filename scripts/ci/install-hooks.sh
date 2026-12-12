#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

if [ "${CI:-}" = "true" ] && [ "${GITHUB_ACTIONS:-}" = "true" ]; then
  exit 0
fi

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
