#!/usr/bin/env bash
# Installs rules and seeds live contracts and the living spec from the pack. Never overwrites an existing file.
# Usage: bash HUGO/bootstrap.sh [--rules] [--check]
set -euo pipefail
PACK="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"; ROOT="$(cd "$PACK/.." && pwd)"; MODE="${1:-}"
copied=0; skipped=0; drift=0
put() { # src dst [force]
  local src="$1" dst="$2" force="${3:-}"
  if [ "$MODE" = "--check" ]; then
    if [ ! -e "$dst" ]; then echo "missing  $dst"; drift=$((drift+1)); elif ! cmp -s "$src" "$dst"; then echo "differs  $dst"; drift=$((drift+1)); fi; return; fi
  if [ -e "$dst" ] && [ -z "$force" ]; then skipped=$((skipped+1)); return; fi
  mkdir -p "$(dirname "$dst")"; cp "$src" "$dst"; copied=$((copied+1)); }
seed_dir() { # packdir repodir
  [ -d "$1" ] || return 0
  (cd "$1" && find . -type f) | while read -r f; do put "$1/$f" "$ROOT/$2/$f"; done; }
FORCE=""; [ "$MODE" = "--rules" ] && FORCE=1
# rules (refreshable with --rules)
(cd "$PACK/repo-root" && find .cursor -type f) | while read -r f; do put "$PACK/repo-root/$f" "$ROOT/$f" "$FORCE"; done
put "$PACK/repo-root/AGENTS.md" "$ROOT/AGENTS.md" "$FORCE"; put "$PACK/repo-root/CLAUDE.md" "$ROOT/CLAUDE.md" "$FORCE"
for a in internal apps tests api; do put "$PACK/repo-root/nested-claude/$a/CLAUDE.md" "$ROOT/$a/CLAUDE.md" "$FORCE"; done
if [ "$MODE" != "--rules" ]; then
  # living spec (whole spec except generated baselines that have live homes)
  (cd "$PACK/spec" && find . -type f ! -path "./openapi/*" ! -path "./sql/*" ! -path "./casbin/*") | while read -r f; do put "$PACK/spec/$f" "$ROOT/docs/spec/$f"; done
  # live contracts
  seed_dir "$PACK/spec/openapi" "api/openapi"
seed_dir "$PACK/spec/sql" "db/migrations"
seed_dir "$PACK/spec/casbin" "config/casbin"
seed_dir "$PACK/testplan" "tests/plan"
seed_dir "$PACK/install" "install"
seed_dir "$PACK/examples" "examples"
  [ -e "$ROOT/VERSION" ] || { [ "$MODE" = "--check" ] || echo "0.1.0" > "$ROOT/VERSION"; }
fi
if [ "$MODE" = "--check" ]; then echo "drift: $drift file(s)"; else echo "bootstrap done (existing files are never overwritten; rerun is a no-op)"; fi
