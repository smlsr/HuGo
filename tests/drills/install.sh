#!/usr/bin/env bash
# Clean-Slate Cloud Install Drill (VER-DEPLOY-DRILLS AC-1, AC-3, AC-4; matrix facet `install`).
#
# Executes the turnkey empty-project lifecycle with zero manual steps:
#   1. make cloud-up ENV=<env>
#   2. make ready ENV=<env>
#   3. make verify-smoke ENV=<env>
#   4. make cloud-down ENV=<env>  (guaranteed via EXIT trap once cloud-up starts)
#
# Safety defaults:
#   - Defaults to dry-run (`DRY_RUN=1`) so `make test FACET=install ENV=ci` and `make test-all`
#     never destroy or mutate a live cloud project by accident.
#   - Live cloud execution requires explicit opt-in via `--live` or `DRILL_LIVE=1`
#     (overridden back to dry-run if `--dry-run` or `DRILL_DRY_RUN=1` is passed).
#   - Live execution refuses shared/non-ephemeral environments (`prod`, `staging`, `dev`,
#     `qa`, `uat`) unless `DRILL_ALLOW_CLOUD_DOWN=1` is also explicitly set.
#
# Usage:
#   bash tests/drills/install.sh --env ci [--project <gcp-project>] [--region <region>]
#                                [--rel <rel>] [--live|--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$REPO_ROOT/scripts/drills/common.sh"

ENV_NAME="${ENV:-ci}"
PROJECT_ID="${PROJECT:-${GCP_PROJECT_ID:-}}"
REGION_NAME="${REGION:-${GCP_REGION:-}}"
REL="${REL:-latest}"
# Safe by default: dry-run unless explicitly opted into live cloud mutation.
DRY_RUN=1
if [ "${DRILL_LIVE:-0}" = "1" ]; then
  DRY_RUN=0
fi
if [ "${DRILL_DRY_RUN:-0}" = "1" ]; then
  DRY_RUN=1
fi
JSON_OUT=0
MAKE_BIN="${INSTALL_MAKE_BIN:-make}"

usage() {
  cat >&2 <<'EOF'
Usage: tests/drills/install.sh [options]

Options:
  --env <env>         Target environment (default: ci)
  --project <id>      GCP project ID (required for live cloud install unless INSTALL_MAKE_BIN is mocked)
  --region <region>   Optional GCP region override
  --rel <REL>         Release selector for cloud-up (default: latest)
  --dry-run           Validate turnkey targets, scripts, and print install plan without touching cloud (default)
  --live              Opt in to live cloud execution (cloud-up -> ready -> verify-smoke -> cloud-down)
  --json              Emit machine-readable JSON summary on stdout
  -h, --help          Show this help text

Environment:
  DRILL_LIVE=1              Enable live mode (same as --live; overridden by --dry-run / DRILL_DRY_RUN=1)
  DRILL_DRY_RUN=1           Force dry-run mode
  DRILL_ALLOW_CLOUD_DOWN=1  Explicit override required to run live install/teardown on shared envs
                            (prod, staging, dev, qa, uat)
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env)
      [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --project)
      [ $# -ge 2 ] || { echo "error: --project requires a value" >&2; exit 2; }
      PROJECT_ID="$2"
      shift 2
      ;;
    --project=*)
      PROJECT_ID="${1#--project=}"
      shift
      ;;
    --region)
      [ $# -ge 2 ] || { echo "error: --region requires a value" >&2; exit 2; }
      REGION_NAME="$2"
      shift 2
      ;;
    --region=*)
      REGION_NAME="${1#--region=}"
      shift
      ;;
    --rel)
      [ $# -ge 2 ] || { echo "error: --rel requires a value" >&2; exit 2; }
      REL="$2"
      shift 2
      ;;
    --rel=*)
      REL="${1#--rel=}"
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --live)
      DRY_RUN=0
      shift
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'error: unknown argument %q\n' "$1" >&2
      usage
      exit 2
      ;;
  esac
done

# Enforce DRILL_DRY_RUN=1 AFTER CLI parsing so it always overrides --live per safety contract.
if [[ "${DRILL_DRY_RUN:-}" == "1" ]]; then
  DRY_RUN=1
fi

if [[ ! "$ENV_NAME" =~ ^[a-z0-9-]+$ ]]; then
  printf 'error: invalid --env %q (expected ^[a-z0-9-]+$)\n' "$ENV_NAME" >&2
  exit 2
fi

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "install" "drill.start" "starting clean-slate install drill env=${ENV_NAME} rel=${REL} dry_run=${DRY_RUN}"

# Verify required turnkey targets and scripts exist in the repo.
python3 - "$REPO_ROOT" <<'PY'
import re, sys
from pathlib import Path

root = Path(sys.argv[1])
targets = set()
for p in [root / "Makefile"] + sorted(root.glob("make/*/*.mk")):
    if not p.is_file():
        continue
    for line in p.read_text(encoding="utf-8").splitlines():
        m = re.match(r"^([a-zA-Z0-9_][a-zA-Z0-9_-]*)\s*:(?!=)", line)
        if m:
            targets.add(m.group(1))

for req in ("cloud-up", "ready", "verify-smoke", "cloud-down"):
    if req not in targets:
        raise SystemExit(f"required turnkey make target missing: {req}")

for rel_script in ("scripts/deploy/deploy.sh", "scripts/deploy/resolve.sh", "scripts/ready.sh"):
    if not (root / rel_script).is_file():
        raise SystemExit(f"required turnkey script missing: {rel_script}")
PY

for s in scripts/deploy/deploy.sh scripts/deploy/resolve.sh scripts/ready.sh; do
  bash -n "$REPO_ROOT/$s"
done

common_make_vars=("ENV=${ENV_NAME}")
[ -n "$PROJECT_ID" ] && common_make_vars+=("PROJECT=${PROJECT_ID}")
[ -n "$REGION_NAME" ] && common_make_vars+=("REGION=${REGION_NAME}")

if [ "$DRY_RUN" = "1" ]; then
  drill_log "info" "install" "drill.dry_run" "clean-slate install drill dry-run verified turnkey pipeline env=${ENV_NAME}"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$ENV_NAME" "$REL" "$DRILL_VERSION" <<'PY'
import json, sys
env, rel, ver = sys.argv[1:4]
print(json.dumps({
    "drill": "install",
    "env": env,
    "rel": rel,
    "version": ver,
    "dry_run": True,
    "ok": True,
    "steps": [
        f"make cloud-up ENV={env} REL={rel}",
        f"make ready ENV={env}",
        f"make verify-smoke ENV={env}",
        f"make cloud-down ENV={env}",
    ],
}, indent=2))
PY
  else
    printf 'install drill (dry-run): PASS env=%s rel=%s version=%s\n' "$ENV_NAME" "$REL" "$DRILL_VERSION"
    printf '  1. make cloud-up ENV=%s REL=%s\n' "$ENV_NAME" "$REL"
    printf '  2. make ready ENV=%s\n' "$ENV_NAME"
    printf '  3. make verify-smoke ENV=%s\n' "$ENV_NAME"
    printf '  4. make cloud-down ENV=%s\n' "$ENV_NAME"
  fi
  exit 0
fi

# Ephemeral-environment guard: refuse destructive live cloud-up/cloud-down on shared envs
# unless the operator explicitly opts in with DRILL_ALLOW_CLOUD_DOWN=1.
case "$ENV_NAME" in
  prod|production|staging|dev|qa|uat)
    if [ "${DRILL_ALLOW_CLOUD_DOWN:-0}" != "1" ]; then
      printf 'error: refusing live install/cloud-down drill against shared environment ENV=%s; use an ephemeral env (e.g. ci or drill-*) or set DRILL_ALLOW_CLOUD_DOWN=1 explicitly\n' \
        "$ENV_NAME" >&2
      exit 2
    fi
    ;;
esac

# Guard against running live cloud-up accidentally without an installer project context.
if [ "$MAKE_BIN" = "make" ] && [ -z "$PROJECT_ID" ] && [ ! -r "$REPO_ROOT/deploy/terraform/envs/${ENV_NAME}/backend.hcl" ]; then
  printf 'error: live install drill for ENV=%s requires --project <gcp-project> (or deploy/terraform/envs/%s/backend.hcl); pass --dry-run for offline validation\n' \
    "$ENV_NAME" "$ENV_NAME" >&2
  exit 2
fi

cloud_up_started=0
teardown_done=0

cleanup_cloud_env() {
  local exit_rc=$?
  if [ "$cloud_up_started" = "1" ] && [ "$teardown_done" = "0" ]; then
    drill_log "info" "install" "step.cloud_down" "running guaranteed teardown: make cloud-down ENV=${ENV_NAME}"
    if "$MAKE_BIN" -C "$REPO_ROOT" cloud-down "${common_make_vars[@]}"; then
      teardown_done=1
    else
      drill_log "error" "install" "step.cloud_down.failed" "cloud-down failed during cleanup"
      [ "$exit_rc" -eq 0 ] && exit_rc=1
    fi
  fi
  exit "$exit_rc"
}
trap cleanup_cloud_env EXIT

drill_log "info" "install" "step.cloud_up" "executing make cloud-up ENV=${ENV_NAME} REL=${REL}"
cloud_up_started=1
"$MAKE_BIN" -C "$REPO_ROOT" cloud-up "${common_make_vars[@]}" "REL=${REL}"

drill_log "info" "install" "step.ready" "executing make ready ENV=${ENV_NAME}"
"$MAKE_BIN" -C "$REPO_ROOT" ready "${common_make_vars[@]}"

drill_log "info" "install" "step.verify_smoke" "executing make verify-smoke ENV=${ENV_NAME}"
"$MAKE_BIN" -C "$REPO_ROOT" verify-smoke "${common_make_vars[@]}"

drill_log "info" "install" "step.cloud_down" "executing make cloud-down ENV=${ENV_NAME}"
"$MAKE_BIN" -C "$REPO_ROOT" cloud-down "${common_make_vars[@]}"
teardown_done=1

drill_log "info" "install" "drill.pass" "clean-slate install drill completed end-to-end env=${ENV_NAME}"

if [ "$JSON_OUT" = "1" ]; then
  python3 - "$ENV_NAME" "$REL" "$DRILL_VERSION" <<'PY'
import json, sys
env, rel, ver = sys.argv[1:4]
print(json.dumps({
    "drill": "install",
    "env": env,
    "rel": rel,
    "version": ver,
    "dry_run": False,
    "ok": True,
    "steps_completed": ["cloud-up", "ready", "verify-smoke", "cloud-down"],
}, indent=2))
PY
else
  printf 'install drill: PASS env=%s rel=%s version=%s\n' "$ENV_NAME" "$REL" "$DRILL_VERSION"
fi
