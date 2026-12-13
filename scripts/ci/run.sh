#!/usr/bin/env bash
# Parallel local CI runner for HUGO segments (invoked by make/ci/ci.mk).
# Runs affected segments (or ALL=1 / SEGMENTS=...) in parallel inside a 10-minute budget.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
CONFIG_PATH="${SCRIPT_DIR}/segments.yaml"

# Scrub repository-local Git env vars (e.g. GIT_DIR, GIT_WORK_TREE, GIT_INDEX_FILE exported by
# git pre-push hooks in linked worktrees) so cd "$REPO_ROOT" uses normal .git discovery and
# child tools (flutter, go test, git -C <other-repo>) never inspect the active worktree.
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

maybe_install_hooks() {
  if [ -f "${SCRIPT_DIR}/install-hooks.sh" ]; then
    bash "${SCRIPT_DIR}/install-hooks.sh"
  fi
}
maybe_install_hooks

MODE="full"
BUDGET="${CI_BUDGET:-600}"
BASE_REF="origin/main"
BASE_EXPLICIT=0
if [ -n "${CI_BASE:-}" ]; then
  BASE_REF="$CI_BASE"
  BASE_EXPLICIT=1
fi
RUN_ALL="${CI_ALL:-0}"
EXPLICIT_SEGMENTS="${CI_SEGMENTS:-}"

export GO="${GO:-go}"

# Prevent outer Make flags/overrides (e.g. ALL=1, SEGMENTS=...) from leaking into child make calls.
unset MAKEFLAGS MFLAGS MAKEOVERRIDES ALL SEGMENTS CI_ALL CI_SEGMENTS || true

while [ $# -gt 0 ]; do
  case "$1" in
    --mode)
      MODE="${2:?--mode requires full or fast}"
      shift 2
      ;;
    --budget)
      BUDGET="${2:?--budget requires seconds}"
      shift 2
      ;;
    --base)
      BASE_REF="${2:?--base requires a ref}"
      BASE_EXPLICIT=1
      shift 2
      ;;
    --all)
      RUN_ALL=1
      shift
      ;;
    --segments)
      EXPLICIT_SEGMENTS="${2:?--segments requires comma-separated segment names}"
      shift 2
      ;;
    *)
      printf 'run.sh: unknown option: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done

if [ "$BASE_EXPLICIT" -eq 1 ]; then
  export CI_BASE="$BASE_REF"
else
  unset CI_BASE || true
fi

case "$MODE" in
  full)
    PHASES=("lint" "unit" "contract")
    MAKE_TARGET="ci-local"
    ;;
  fast)
    PHASES=("lint" "unit")
    MAKE_TARGET="ci-fast"
    ;;
  *)
    printf 'run.sh: invalid --mode %q (expected full or fast)\n' "$MODE" >&2
    exit 2
    ;;
esac

if ! [[ "$BUDGET" =~ ^[0-9]+$ ]] || [ "$BUDGET" -le 0 ]; then
  printf 'run.sh: CI_BUDGET must be a positive integer (seconds), got %q\n' "$BUDGET" >&2
  exit 2
fi

cd "$REPO_ROOT"

# Resolve all known segments from segments.yaml without process substitution (preserves exit status & Bash 3.2 compatibility).
raw_all_segments="$(bash "${SCRIPT_DIR}/affected.sh" --config "$CONFIG_PATH" --all)"
ALL_SEGMENTS=()
while IFS= read -r line; do
  [ -n "$line" ] && ALL_SEGMENTS+=("$line")
done <<< "$raw_all_segments"

# Resolve target segments for this run.
SEGMENTS=()
if [ -n "$EXPLICIT_SEGMENTS" ]; then
  IFS=',' read -r -a raw_segs <<< "${EXPLICIT_SEGMENTS// /,}"
  for s in "${raw_segs[@]}"; do
    [ -z "$s" ] && continue
    valid=0
    for known in "${ALL_SEGMENTS[@]}"; do
      if [ "$s" = "$known" ]; then
        valid=1
        break
      fi
    done
    if [ "$valid" -eq 0 ]; then
      printf '[%s] unknown segment %q (known: %s)\n' "$MAKE_TARGET" "$s" "${ALL_SEGMENTS[*]}" >&2
      exit 2
    fi
    SEGMENTS+=("$s")
  done
elif [ "$RUN_ALL" = "1" ]; then
  SEGMENTS=("${ALL_SEGMENTS[@]}")
else
  affected_args=(--config "$CONFIG_PATH")
  if [ "$BASE_EXPLICIT" -eq 1 ]; then
    affected_args+=(--base "$BASE_REF")
  fi
  raw_segments="$(bash "${SCRIPT_DIR}/affected.sh" "${affected_args[@]}")"
  while IFS= read -r line; do
    [ -n "$line" ] && SEGMENTS+=("$line")
  done <<< "$raw_segments"
fi

write_ci_local_stamp() {
  local stamp_file head_sha head_tree_oid base_sha merge_out merge_rc merge_oid
  if [ "$MODE" != "full" ]; then
    return 0
  fi
  if [ -n "$EXPLICIT_SEGMENTS" ]; then
    printf '[%s] NOTE: skipped local ci freshness stamp because SEGMENTS was overridden (%s).\n' \
      "$MAKE_TARGET" "$EXPLICIT_SEGMENTS"
    return 0
  fi
  if [ "$BASE_REF" != "origin/main" ] && [ "$BASE_REF" != "refs/remotes/origin/main" ]; then
    printf '[%s] NOTE: skipped local ci freshness stamp because CI_BASE (%s) is not origin/main.\n' \
      "$MAKE_TARGET" "$BASE_REF"
    return 0
  fi
  if ! git -C "$REPO_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    return 0
  fi
  if [ -n "$(git -C "$REPO_ROOT" status --porcelain --untracked-files=no)" ]; then
    printf '[%s] NOTE: skipped local ci freshness stamp because tracked files have uncommitted changes.\n' \
      "$MAKE_TARGET"
    return 0
  fi
  if ! git -C "$REPO_ROOT" rev-parse --verify --quiet "origin/main^{commit}" >/dev/null 2>&1; then
    printf '[%s] NOTE: origin/main is unavailable; skipped local ci freshness stamp.\n' "$MAKE_TARGET"
    return 0
  fi

  head_sha="$(git -C "$REPO_ROOT" rev-parse HEAD)"
  head_tree_oid="$(git -C "$REPO_ROOT" write-tree)"
  base_sha="$(git -C "$REPO_ROOT" rev-parse origin/main)"
  set +e
  merge_out="$(git -C "$REPO_ROOT" merge-tree --write-tree --name-only --messages origin/main HEAD 2>&1)"
  merge_rc=$?
  set -e
  merge_oid="$(printf '%s\n' "$merge_out" | awk 'NR == 1 && /^[0-9a-f]{40}$/ { print; exit }')"
  if [ "$merge_rc" -ne 0 ] || [ -z "$merge_oid" ]; then
    printf '[%s] NOTE: skipped local ci freshness stamp because HEAD does not cleanly merge with origin/main.\n' "$MAKE_TARGET"
    return 0
  fi

  stamp_file="$(git -C "$REPO_ROOT" rev-parse --git-path .hugo-ci-local-ok)"
  case "$stamp_file" in
    /*) ;;
    *) stamp_file="${REPO_ROOT}/${stamp_file}" ;;
  esac
  cat > "$stamp_file" <<EOF
head_sha=$head_sha
head_tree_oid=$head_tree_oid
base_sha=$base_sha
merge_tree_oid=$merge_oid
EOF
  printf '[%s] Wrote local ci freshness stamp for HEAD %s (tree %s) vs origin/main %s.\n' \
    "$MAKE_TARGET" "${head_sha:0:12}" "${head_tree_oid:0:12}" "${base_sha:0:12}"
}

if [ "${#SEGMENTS[@]}" -eq 0 ]; then
  printf '[%s] No changed files detected against %s; nothing to run (use '\''make %s ALL=1'\'' to run all segments).\n' \
    "$MAKE_TARGET" "$BASE_REF" "$MAKE_TARGET"
  write_ci_local_stamp
  exit 0
fi

# Extract commands for the selected segments into shell-safe tab-delimited rows.
CMD_MAP_FILE="$(mktemp)"
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR" "$CMD_MAP_FILE"' EXIT

python3 - "$CONFIG_PATH" "${SEGMENTS[@]}" >"$CMD_MAP_FILE" <<'PYEOF'
import sys

config_path = sys.argv[1]
wanted = sys.argv[2:]

try:
    import yaml  # type: ignore
    with open(config_path, "r", encoding="utf-8") as fh:
        cfg = yaml.safe_load(fh)
except ModuleNotFoundError:
    cfg = {"segments": {}}
    in_seg = False
    cur = None
    in_cmd = False
    with open(config_path, "r", encoding="utf-8") as fh:
        for raw in fh:
            s = raw.strip()
            if not s or s.startswith("#"):
                continue
            indent = len(raw) - len(raw.lstrip(" "))
            if indent == 0:
                in_seg = s.startswith("segments:")
                cur = None
                in_cmd = False
            elif in_seg and indent == 2 and s.endswith(":"):
                cur = s[:-1].strip()
                cfg["segments"][cur] = {"commands": {}}
                in_cmd = False
            elif in_seg and cur and indent == 4:
                in_cmd = s == "commands:"
            elif in_seg and cur and in_cmd and indent == 6 and ":" in s:
                k, v = s.split(":", 1)
                v = v.strip()
                if len(v) >= 2 and v[0] in ('"', "'") and v[-1] == v[0]:
                    v = v[1:-1]
                cfg["segments"][cur]["commands"][k.strip()] = v

segments = cfg.get("segments") or {}
for seg in wanted:
    cmds = (segments.get(seg) or {}).get("commands") or {}
    for phase in ("lint", "unit", "contract"):
        cmd = cmds.get(phase, "")
        print(f"{seg}\t{phase}\t{cmd}")
PYEOF

get_segment_cmd() {
  local seg="$1"
  local phase="$2"
  awk -F'\t' -v s="$seg" -v p="$phase" '$1 == s && $2 == p { print $3; exit }' "$CMD_MAP_FILE"
}

run_with_budget() {
  local remaining="$1"
  local cmd="$2"
  if command -v timeout >/dev/null 2>&1; then
    timeout --signal=TERM --kill-after=10 "${remaining}s" bash -c "$cmd"
  else
    bash -c "$cmd"
  fi
}

START_TS="$(date +%s)"
DEADLINE_TS=$((START_TS + BUDGET))

printf '[%s] mode=%s budget=%ss segments=%s\n' "$MAKE_TARGET" "$MODE" "$BUDGET" "${SEGMENTS[*]}"

run_one_segment() {
  local seg="$1"
  local seg_start seg_end seg_dur
  local log_file="${WORK_DIR}/${seg}.log"
  local meta_file="${WORK_DIR}/${seg}.meta"
  seg_start="$(date +%s)"

  : >"$log_file"
  local unit_ran_go_dirs=""
  for phase in "${PHASES[@]}"; do
    local cmd now remaining rc exec_cmd
    cmd="$(get_segment_cmd "$seg" "$phase")"
    if [ -z "$cmd" ]; then
      continue
    fi
    now="$(date +%s)"
    remaining=$((DEADLINE_TS - now))
    if [ "$remaining" -le 0 ]; then
      seg_end="$(date +%s)"
      seg_dur=$((seg_end - seg_start))
      printf '=== [%s:%s] TIMEOUT (budget %ss exceeded before starting) ===\n' "$seg" "$phase" "$BUDGET" >>"$log_file"
      printf 'TIMEOUT\t124\t%s\t%s\t%s\n' "$phase" "$seg_dur" "$cmd" >"$meta_file"
      return 124
    fi

    exec_cmd="$cmd"
    if [ "$phase" = "contract" ] && [ -n "$unit_ran_go_dirs" ] && [[ "$cmd" == *"scripts/ci/go-segment.sh contract"* ]]; then
      exec_cmd="HUGO_GO_UNIT_ALREADY_RAN=1 HUGO_GO_UNIT_DIRS=$(printf '%q' "$unit_ran_go_dirs") ${cmd}"
    fi

    printf '=== [%s:%s] %s ===\n' "$seg" "$phase" "$cmd" >>"$log_file"
    set +e
    run_with_budget "$remaining" "$exec_cmd" >>"$log_file" 2>&1
    rc=$?
    set -e

    if [ "$rc" -ne 0 ]; then
      seg_end="$(date +%s)"
      seg_dur=$((seg_end - seg_start))
      local status="FAIL"
      if [ "$rc" -eq 124 ]; then
        status="TIMEOUT"
        printf '=== [%s:%s] TIMEOUT after %ss ===\n' "$seg" "$phase" "$BUDGET" >>"$log_file"
      fi
      printf '%s\t%s\t%s\t%s\t%s\n' "$status" "$rc" "$phase" "$seg_dur" "$cmd" >"$meta_file"
      return "$rc"
    fi

    if [ "$phase" = "unit" ] && [[ "$cmd" == *"scripts/ci/go-segment.sh unit "* ]]; then
      unit_ran_go_dirs="${cmd#*scripts/ci/go-segment.sh unit }"
    fi
  done

  seg_end="$(date +%s)"
  seg_dur=$((seg_end - seg_start))
  printf 'PASS\t0\t-\t%s\t-\n' "$seg_dur" >"$meta_file"
  return 0
}

PIDS=()
for seg in "${SEGMENTS[@]}"; do
  run_one_segment "$seg" &
  PIDS+=("$!")
done

OVERALL_RC=0
for pid in "${PIDS[@]}"; do
  rc=0
  wait "$pid" || rc=$?
  if [ "$rc" -ne 0 ] && [ "$OVERALL_RC" -eq 0 ]; then
    OVERALL_RC="$rc"
  fi
done

END_TS="$(date +%s)"
TOTAL_DUR=$((END_TS - START_TS))

printf '\n[%s] Summary (%ss / %ss budget):\n' "$MAKE_TARGET" "$TOTAL_DUR" "$BUDGET"
FAILED_SEGMENTS=()
for seg in "${SEGMENTS[@]}"; do
  meta_file="${WORK_DIR}/${seg}.meta"
  if [ -f "$meta_file" ]; then
    IFS=$'\t' read -r st rc phase dur cmd <"$meta_file"
  else
    st="FAIL"
    rc=1
    phase="unknown"
    dur=0
    cmd="make ${MAKE_TARGET} SEGMENTS=${seg}"
  fi
  printf '  %-12s %-8s (%ss)\n' "$seg" "$st" "$dur"
  if [ "$st" != "PASS" ]; then
    FAILED_SEGMENTS+=("$seg")
  fi
done

if [ "${#FAILED_SEGMENTS[@]}" -gt 0 ]; then
  printf '\n[%s] FAILED segments (%d):\n' "$MAKE_TARGET" "${#FAILED_SEGMENTS[@]}" >&2
  for seg in "${FAILED_SEGMENTS[@]}"; do
    meta_file="${WORK_DIR}/${seg}.meta"
    log_file="${WORK_DIR}/${seg}.log"
    if [ -f "$meta_file" ]; then
      IFS=$'\t' read -r st rc phase dur cmd <"$meta_file"
    else
      st="FAIL"
      rc=1
      phase="unknown"
      dur=0
      cmd="make ${MAKE_TARGET} SEGMENTS=${seg}"
    fi
    printf '\n--- %s (%s in phase %s, exit %s) ---\n' "$seg" "$st" "$phase" "$rc" >&2
    if [ -f "$log_file" ]; then
      cat "$log_file" >&2
    else
      printf '(no log output captured for segment %s)\n' "$seg" >&2
    fi
    printf '\nFAIL segment=%s phase=%s exit=%s\n' "$seg" "$phase" "$rc" >&2
    printf 'Rerun segment: make %s SEGMENTS=%s\n' "$MAKE_TARGET" "$seg" >&2
    printf 'Rerun command: %s\n' "$cmd" >&2
  done
  if [ "$OVERALL_RC" -eq 0 ]; then
    OVERALL_RC=1
  fi
  exit "$OVERALL_RC"
fi

printf '[%s] All %d segment(s) passed.\n' "$MAKE_TARGET" "${#SEGMENTS[@]}"
write_ci_local_stamp
exit 0
