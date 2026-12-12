#!/usr/bin/env bash
# Prints CI segments touched by changes relative to origin/main (or an explicit file list).
# Usage:
#   scripts/ci/affected.sh [--base REF] [--committed-only] [--all] [--json]
#                          [--config PATH] [--from-file PATH | --stdin | --files FILE...]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# Scrub repository-local Git env vars (e.g. GIT_DIR exported by git pre-push hooks in linked
# worktrees) so git -C "$REPO_ROOT" uses normal .git discovery instead of an inherited GIT_DIR.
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
  if [ -f "${SCRIPT_DIR}/install-hooks.sh" ] && git -C "$REPO_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    bash "${SCRIPT_DIR}/install-hooks.sh" >/dev/null 2>&1 || true
  fi
}
maybe_install_hooks

BASE_REF="origin/main"
BASE_EXPLICIT=0
if [ -n "${CI_BASE:-}" ]; then
  BASE_REF="$CI_BASE"
  BASE_EXPLICIT=1
fi
CONFIG_PATH="${SCRIPT_DIR}/segments.yaml"
COMMITTED_ONLY=0
PRINT_ALL=0
JSON_OUT=0
USE_STDIN=0
FROM_FILE=""
FILES_MODE=0
EXPLICIT_FILES=()

resolve_base_ref() {
  local root="$1"
  local base="$2"
  local base_explicit="$3"
  if git -C "$root" rev-parse --verify --quiet "${base}^{commit}" >/dev/null 2>&1; then
    printf '%s\n' "$base"
    return 0
  fi
  if [ "$base_explicit" -eq 0 ] && git -C "$root" rev-parse --verify --quiet "main^{commit}" >/dev/null 2>&1; then
    printf 'main\n'
    return 0
  fi
  return 1
}

usage() {
  cat <<'EOF'
Usage: scripts/ci/affected.sh [options]

Options:
  --base REF         Base git ref for diff (default: origin/main)
  --committed-only   Only inspect git diff --name-only <base>... (ignore working tree)
  --all              Print every segment in scripts/ci/segments.yaml
  --json             Output segments as a JSON array
  --config PATH      Path to segments.yaml (default: scripts/ci/segments.yaml)
  --from-file PATH   Read changed file paths (one per line) from PATH
  --stdin            Read changed file paths (one per line) from stdin
  --files FILE...    Provide changed file paths as remaining arguments
  -h, --help         Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --base)
      BASE_REF="${2:?--base requires a ref}"
      BASE_EXPLICIT=1
      shift 2
      ;;
    --committed-only)
      COMMITTED_ONLY=1
      shift
      ;;
    --all)
      PRINT_ALL=1
      shift
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    --config)
      CONFIG_PATH="${2:?--config requires a path}"
      shift 2
      ;;
    --from-file)
      FROM_FILE="${2:?--from-file requires a path}"
      shift 2
      ;;
    --stdin)
      USE_STDIN=1
      shift
      ;;
    --files)
      FILES_MODE=1
      shift
      while [ $# -gt 0 ]; do
        EXPLICIT_FILES+=("$1")
        shift
      done
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'affected.sh: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ ! -f "$CONFIG_PATH" ]; then
  printf 'affected.sh: segments config not found: %s\n' "$CONFIG_PATH" >&2
  exit 1
fi

collect_git_files() {
  local root="$1"
  local base="$2"
  local base_explicit="$3"
  local committed_only="$4"
  local resolved_base=""

  if ! git -C "$root" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    printf 'affected.sh: %s is not a git working tree (pass --files/--stdin or --all)\n' "$root" >&2
    return 1
  fi

  if ! resolved_base="$(resolve_base_ref "$root" "$base" "$base_explicit")"; then
    printf 'affected.sh: cannot resolve base ref %q (run '\''git fetch origin main'\'', pass '\''--base <ref>'\'', or pass '\''--all'\'')\n' "$base" >&2
    return 1
  fi

  if ! git -C "$root" merge-base "$resolved_base" HEAD >/dev/null 2>&1; then
    printf 'affected.sh: no common merge-base between %q and HEAD (shallow clone or unrelated history; run '\''git fetch --unshallow'\'' or pass '\''--all'\'')\n' "$resolved_base" >&2
    return 1
  fi

  local committed_diff wt_diff staged_diff untracked_files
  committed_diff="$(git -C "$root" diff --no-renames --name-only "${resolved_base}...")" || {
    printf 'affected.sh: git diff --no-renames --name-only %s... failed\n' "$resolved_base" >&2
    return 1
  }

  wt_diff=""
  staged_diff=""
  untracked_files=""
  if [ "$committed_only" -eq 0 ]; then
    wt_diff="$(git -C "$root" diff --no-renames --name-only)" || {
      printf 'affected.sh: git diff --no-renames --name-only failed\n' >&2
      return 1
    }
    staged_diff="$(git -C "$root" diff --no-renames --cached --name-only)" || {
      printf 'affected.sh: git diff --no-renames --cached --name-only failed\n' >&2
      return 1
    }
    untracked_files="$(git -C "$root" ls-files --others --exclude-standard -- . \
      ':!node_modules' ':!node_modules/**' ':!**/node_modules' ':!**/node_modules/**' \
      ':!.dart_tool' ':!.dart_tool/**' ':!**/.dart_tool' ':!**/.dart_tool/**')" || {
      printf 'affected.sh: git ls-files --others --exclude-standard failed\n' >&2
      return 1
    }
  fi

  {
    printf '%s\n' "$committed_diff"
    printf '%s\n' "$wt_diff"
    printf '%s\n' "$staged_diff"
    printf '%s\n' "$untracked_files"
  } | awk 'NF && $0 !~ /(^|\/)(node_modules|\.dart_tool)(\/|$)/ && !seen[$0]++'
}

CHANGED_TMP="$(mktemp)"
trap 'rm -f "$CHANGED_TMP"' EXIT

if [ "$PRINT_ALL" -eq 0 ]; then
  if [ "$FILES_MODE" -eq 1 ]; then
    if [ "${#EXPLICIT_FILES[@]}" -gt 0 ]; then
      printf '%s\n' "${EXPLICIT_FILES[@]}" >"$CHANGED_TMP"
    fi
  elif [ -n "$FROM_FILE" ]; then
    if [ ! -f "$FROM_FILE" ]; then
      printf 'affected.sh: file list not found: %s\n' "$FROM_FILE" >&2
      exit 1
    fi
    cat "$FROM_FILE" >"$CHANGED_TMP"
  elif [ "$USE_STDIN" -eq 1 ]; then
    cat >"$CHANGED_TMP"
  else
    collect_git_files "$REPO_ROOT" "$BASE_REF" "$BASE_EXPLICIT" "$COMMITTED_ONLY" >"$CHANGED_TMP"
  fi
fi

RESOLVED_BASE_REF=""
if git -C "$REPO_ROOT" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  RESOLVED_BASE_REF="$(resolve_base_ref "$REPO_ROOT" "$BASE_REF" "$BASE_EXPLICIT" 2>/dev/null || true)"
fi

python3 - "$CONFIG_PATH" "$CHANGED_TMP" "$PRINT_ALL" "$JSON_OUT" "$REPO_ROOT" "$RESOLVED_BASE_REF" <<'PYEOF'
import json
import os
import re
import subprocess
import sys


def load_segments_yaml(path: str) -> dict:
    try:
        import yaml  # type: ignore
        with open(path, "r", encoding="utf-8") as fh:
            data = yaml.safe_load(fh)
        if not isinstance(data, dict):
            raise ValueError("segments.yaml must parse to a mapping")
        return data
    except ModuleNotFoundError:
        return parse_simple_segments_yaml(path)


def strip_quotes(val: str) -> str:
    val = val.strip()
    if len(val) >= 2 and ((val[0] == '"' and val[-1] == '"') or (val[0] == "'" and val[-1] == "'")):
        return val[1:-1]
    return val


def parse_simple_segments_yaml_lines(lines: list[str]) -> dict:
    data: dict = {"all_triggers": [], "segments": {}}
    section = None
    current_seg = None
    sub_section = None

    for raw_line in lines:
        stripped = raw_line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        indent = len(raw_line) - len(raw_line.lstrip(" "))
        if indent == 0:
            current_seg = None
            sub_section = None
            if stripped.startswith("all_triggers:"):
                section = "all_triggers"
            elif stripped.startswith("segments:"):
                section = "segments"
            else:
                section = None
                if ":" in stripped:
                    k, v = stripped.split(":", 1)
                    v = strip_quotes(v)
                    data[k.strip()] = int(v) if v.isdigit() else v
        elif section == "all_triggers" and indent == 2 and stripped.startswith("- "):
            data["all_triggers"].append(strip_quotes(stripped[2:]))
        elif section == "segments":
            if indent == 2 and stripped.endswith(":"):
                current_seg = stripped[:-1].strip()
                data["segments"][current_seg] = {"paths": [], "commands": {}}
                sub_section = None
            elif current_seg is not None and indent == 4:
                if stripped == "paths:":
                    sub_section = "paths"
                elif stripped == "commands:":
                    sub_section = "commands"
                elif ":" in stripped:
                    sub_section = None
                    k, v = stripped.split(":", 1)
                    v_clean = strip_quotes(v)
                    if v_clean == "true":
                        val = True
                    elif v_clean == "false":
                        val = False
                    else:
                        val = v_clean
                    data["segments"][current_seg][k.strip()] = val
            elif current_seg is not None and indent == 6:
                if sub_section == "paths" and stripped.startswith("- "):
                    data["segments"][current_seg]["paths"].append(strip_quotes(stripped[2:]))
                elif sub_section == "commands" and ":" in stripped:
                    k, v = stripped.split(":", 1)
                    data["segments"][current_seg]["commands"][k.strip()] = strip_quotes(v)
    return data


def parse_simple_segments_yaml(path: str) -> dict:
    """Zero-dependency fallback parser for the scripts/ci/segments.yaml schema."""
    with open(path, "r", encoding="utf-8") as fh:
        return parse_simple_segments_yaml_lines(fh.readlines())


def load_segments_yaml_text(text: str) -> dict:
    try:
        import yaml  # type: ignore

        data = yaml.safe_load(text) or {}
        if not isinstance(data, dict):
            raise ValueError("segments.yaml text must parse to a mapping")
        return data
    except ModuleNotFoundError:
        return parse_simple_segments_yaml_lines(text.splitlines())


def normalize_path(p: str) -> str:
    p = p.strip().replace("\\", "/")
    while p.startswith("./"):
        p = p[2:]
    return p.lstrip("/")


def glob_to_regex(pattern: str) -> re.Pattern:
    pattern = normalize_path(pattern)
    i = 0
    n = len(pattern)
    out = ["^"]
    while i < n:
        c = pattern[i]
        if c == "*":
            if i + 1 < n and pattern[i + 1] == "*":
                if i + 2 < n and pattern[i + 2] == "/":
                    out.append("(?:.*/)?")
                    i += 3
                else:
                    out.append(".*")
                    i += 2
            else:
                out.append("[^/]*")
                i += 1
        elif c == "?":
            out.append("[^/]")
            i += 1
        else:
            out.append(re.escape(c))
            i += 1
    out.append("$")
    return re.compile("".join(out))


def classify_segments_yaml_change(repo_root: str, base_ref: str, current_cfg: dict) -> tuple[bool, list[str]]:
    if not repo_root or not base_ref:
        return True, []
    show = subprocess.run(
        ["git", "-C", repo_root, "show", f"{base_ref}:scripts/ci/segments.yaml"],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    )
    if show.returncode != 0:
        return True, []

    previous_cfg = load_segments_yaml_text(show.stdout)
    for top_key in ("version", "budget_seconds", "all_triggers"):
        if previous_cfg.get(top_key) != current_cfg.get(top_key):
            return True, []

    previous_segments = previous_cfg.get("segments") or {}
    current_segments = current_cfg.get("segments") or {}
    changed_segments = sorted(
        name
        for name in set(previous_segments) | set(current_segments)
        if (previous_segments.get(name) or {}) != (current_segments.get(name) or {})
    )
    return False, changed_segments


def main() -> int:
    config_path = sys.argv[1]
    changed_path = sys.argv[2]
    print_all = sys.argv[3] == "1"
    json_out = sys.argv[4] == "1"
    repo_root = sys.argv[5]
    resolved_base_ref = sys.argv[6]

    cfg = load_segments_yaml(config_path)
    segments = cfg.get("segments") or {}
    seg_order = list(segments.keys())

    if print_all:
        selected = seg_order
    else:
        with open(changed_path, "r", encoding="utf-8") as fh:
            changed = [normalize_path(line) for line in fh if normalize_path(line)]

        if not changed:
            selected = []
        else:
            all_trigger_patterns = [normalize_path(str(p)) for p in (cfg.get("all_triggers") or [])]
            all_trigger_res = [
                glob_to_regex(p)
                for p in all_trigger_patterns
                if p != "scripts/ci/segments.yaml"
            ]
            trigger_all = any(rx.match(f) for f in changed for rx in all_trigger_res)
            changed_segments_yaml = "scripts/ci/segments.yaml" in changed
            segments_yaml_trigger_all = False
            segments_yaml_segments: list[str] = []
            if changed_segments_yaml:
                segments_yaml_trigger_all, segments_yaml_segments = classify_segments_yaml_change(
                    repo_root,
                    resolved_base_ref,
                    cfg,
                )
                trigger_all = trigger_all or segments_yaml_trigger_all

            if trigger_all:
                selected = seg_order
            else:
                matched = set()
                for seg_name, seg_cfg in segments.items():
                    if seg_cfg.get("always"):
                        matched.add(seg_name)
                        continue
                    path_res = [glob_to_regex(p) for p in (seg_cfg.get("paths") or [])]
                    if any(rx.match(f) for f in changed for rx in path_res):
                        matched.add(seg_name)
                if changed_segments_yaml and segments_yaml_segments:
                    matched.update(segments_yaml_segments)
                    matched.add("infra")
                selected = [s for s in seg_order if s in matched]

    if json_out:
        print(json.dumps(selected))
    else:
        for seg in selected:
            print(seg)
    return 0


if __name__ == "__main__":
    sys.exit(main())
PYEOF
