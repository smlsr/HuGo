#!/usr/bin/env bash
# Wrapper invoking scripts/drills/force_update.sh (CR-009, AC-CR009-1, VER-DEPLOY-DRILLS).
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
exec bash "$REPO_ROOT/scripts/drills/force_update.sh" "$@"
