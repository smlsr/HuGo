#!/usr/bin/env bash
# Spec-sync gate (CON-SPEC-SYNC; docs/spec/DOCS-IN-CODE.md §0):
#   - Always fails any change under `HUGO/**` ("pack is read-only").
#   - Fails any API path change carrying a `Spec-Impact: none` trailer ("API changes cannot use Spec-Impact: none").
#   - Fails any mapped code change without a matching doc/spec/seed update or (for non-API changes only)
#     a valid `Spec-Impact: none — <reason of 10+ words>` trailer.
#
# Usage:
#   scripts/specsync/check.sh [--base REF] [--head REF] [--committed-only] [--repo DIR]
#                             [--map PATH] [--from-file PATH | --stdin | --files FILE...]
#                             [--message TEXT | --message-file PATH]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DEFAULT_REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

# Scrub repository-local Git env vars (e.g. GIT_DIR exported by git pre-push hooks in linked
# worktrees) so git -C "$REPO_ROOT" uses normal .git discovery.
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

REPO_ROOT="$DEFAULT_REPO_ROOT"
MAP_PATH="${SCRIPT_DIR}/map.yaml"
BASE_REF="origin/main"
BASE_EXPLICIT=0
if [ -n "${CI_BASE:-}" ]; then
  BASE_REF="$CI_BASE"
  BASE_EXPLICIT=1
fi
HEAD_REF="HEAD"
COMMITTED_ONLY=0
USE_STDIN=0
FROM_FILE=""
FILES_MODE=0
EXPLICIT_FILES=()
MESSAGE_EXPLICIT=0
MESSAGE_TEXT=""
MESSAGE_FILE=""

usage() {
  cat <<'EOF'
Usage: scripts/specsync/check.sh [options]

Options:
  --base REF             Base git ref for diff (default: $CI_BASE or origin/main)
  --head REF             Head git ref for diff (default: HEAD)
  --committed-only       Inspect only <base>...<head> (ignore working tree/index/untracked)
  --repo DIR             Git repository directory (default: repo root)
  --map PATH             Path to map.yaml (default: scripts/specsync/map.yaml)
  --from-file PATH       Read changed file paths (one per line) from PATH
  --stdin                Read changed file paths (one per line) from stdin
  --files FILE...        Provide changed file paths as remaining arguments
  --message TEXT         Explicit PR/commit message text to inspect for Spec-Impact trailer
  --message-file PATH    Read PR/commit message text from PATH
  -h, --help             Show this help
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --base)
      BASE_REF="${2:?--base requires a ref}"
      BASE_EXPLICIT=1
      shift 2
      ;;
    --head)
      HEAD_REF="${2:?--head requires a ref}"
      shift 2
      ;;
    --committed-only)
      COMMITTED_ONLY=1
      shift
      ;;
    --repo)
      REPO_ROOT="${2:?--repo requires a directory}"
      shift 2
      ;;
    --map)
      MAP_PATH="${2:?--map requires a path}"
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
        case "$1" in
          --)
            shift
            while [ $# -gt 0 ]; do
              EXPLICIT_FILES+=("$1")
              shift
            done
            break
            ;;
          --base|--head|--committed-only|--repo|--map|--from-file|--stdin|--files|--message|--message-file|-h|--help)
            break
            ;;
          *)
            EXPLICIT_FILES+=("$1")
            shift
            ;;
        esac
      done
      ;;
    --message)
      MESSAGE_TEXT="${2?--message requires text}"
      MESSAGE_EXPLICIT=1
      shift 2
      ;;
    --message-file)
      MESSAGE_FILE="${2:?--message-file requires a path}"
      MESSAGE_EXPLICIT=1
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'spec-sync: unknown option: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ ! -f "$MAP_PATH" ]; then
  printf 'spec-sync: map file not found: %s\n' "$MAP_PATH" >&2
  exit 1
fi

CHANGED_TMP="$(mktemp)"
MSG_TMP="$(mktemp)"
trap 'rm -f "$CHANGED_TMP" "$MSG_TMP"' EXIT

RESOLVED_BASE=""

resolve_git_base() {
  local root="$1" base="$2" base_explicit="$3" head="$4"

  if ! git -C "$root" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    printf 'spec-sync: %s is not a git working tree (pass --files/--stdin/--from-file for fixture mode)\n' "$root" >&2
    return 1
  fi

  if ! git -C "$root" rev-parse --verify --quiet "${head}^{commit}" >/dev/null 2>&1; then
    printf 'spec-sync: cannot resolve head ref %q\n' "$head" >&2
    return 1
  fi

  if git -C "$root" rev-parse --verify --quiet "${base}^{commit}" >/dev/null 2>&1; then
    RESOLVED_BASE="$base"
  elif [ "$base_explicit" -eq 0 ] && git -C "$root" rev-parse --verify --quiet "main^{commit}" >/dev/null 2>&1; then
    RESOLVED_BASE="main"
  else
    printf 'spec-sync: cannot resolve base ref %q (run '\''git fetch origin main'\'' or pass '\''--base <ref>'\'')\n' "$base" >&2
    return 1
  fi

  if ! git -C "$root" merge-base "$RESOLVED_BASE" "$head" >/dev/null 2>&1; then
    printf 'spec-sync: no common merge-base between %q and %q (shallow clone or unrelated history)\n' "$RESOLVED_BASE" "$head" >&2
    return 1
  fi
}

collect_git_files() {
  local root="$1" resolved_base="$2" head="$3" committed_only="$4"
  local committed_diff wt_diff staged_diff untracked_files

  committed_diff="$(git -C "$root" -c core.quotepath=false diff --no-renames --name-only "${resolved_base}...${head}")" || {
    printf 'spec-sync: git diff --no-renames --name-only %s...%s failed\n' "$resolved_base" "$head" >&2
    return 1
  }

  wt_diff=""
  staged_diff=""
  untracked_files=""
  if [ "$committed_only" -eq 0 ] && [ "$head" = "HEAD" ]; then
    wt_diff="$(git -C "$root" -c core.quotepath=false diff --no-renames --name-only)" || {
      printf 'spec-sync: git diff --no-renames --name-only failed\n' >&2
      return 1
    }
    staged_diff="$(git -C "$root" -c core.quotepath=false diff --no-renames --cached --name-only)" || {
      printf 'spec-sync: git diff --no-renames --cached --name-only failed\n' >&2
      return 1
    }
    untracked_files="$(git -C "$root" -c core.quotepath=false ls-files --others --exclude-standard -- . \
      ':!node_modules' ':!node_modules/**' ':!**/node_modules' ':!**/node_modules/**' \
      ':!.dart_tool' ':!.dart_tool/**' ':!**/.dart_tool' ':!**/.dart_tool/**')" || {
      printf 'spec-sync: git ls-files --others --exclude-standard failed\n' >&2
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

FIXTURE_MODE=0
if [ "$FILES_MODE" -eq 1 ]; then
  FIXTURE_MODE=1
  if [ "${#EXPLICIT_FILES[@]}" -gt 0 ]; then
    printf '%s\n' "${EXPLICIT_FILES[@]}" >"$CHANGED_TMP"
  fi
elif [ -n "$FROM_FILE" ]; then
  FIXTURE_MODE=1
  if [ ! -f "$FROM_FILE" ]; then
    printf 'spec-sync: file list not found: %s\n' "$FROM_FILE" >&2
    exit 1
  fi
  cat "$FROM_FILE" >"$CHANGED_TMP"
elif [ "$USE_STDIN" -eq 1 ]; then
  FIXTURE_MODE=1
  cat >"$CHANGED_TMP"
else
  resolve_git_base "$REPO_ROOT" "$BASE_REF" "$BASE_EXPLICIT" "$HEAD_REF"
  collect_git_files "$REPO_ROOT" "$RESOLVED_BASE" "$HEAD_REF" "$COMMITTED_ONLY" >"$CHANGED_TMP"
fi

# Collect commit messages (in git mode) plus explicit PR/message text or env vars for trailer inspection.
if [ "$FIXTURE_MODE" -eq 0 ] && [ -n "$RESOLVED_BASE" ]; then
  git -C "$REPO_ROOT" log --format='%B' "${RESOLVED_BASE}..${HEAD_REF}" >"$MSG_TMP" 2>/dev/null || true
fi

if [ "$MESSAGE_EXPLICIT" -eq 1 ]; then
  if [ -n "$MESSAGE_FILE" ]; then
    if [ ! -f "$MESSAGE_FILE" ]; then
      printf 'spec-sync: message file not found: %s\n' "$MESSAGE_FILE" >&2
      exit 1
    fi
    printf '\n' >>"$MSG_TMP"
    cat "$MESSAGE_FILE" >>"$MSG_TMP"
  else
    printf '\n%s\n' "$MESSAGE_TEXT" >>"$MSG_TMP"
  fi
else
  for env_msg in "${SPEC_SYNC_MESSAGE:-}" "${PR_BODY:-}" "${GITHUB_PR_BODY:-}"; do
    if [ -n "$env_msg" ]; then
      printf '\n%s\n' "$env_msg" >>"$MSG_TMP"
    fi
  done
fi

python3 - "$MAP_PATH" "$CHANGED_TMP" "$MSG_TMP" <<'PYEOF'
import re
import sys


def strip_quotes(val: str) -> str:
    val = val.strip()
    if len(val) >= 2 and val[0] in ('"', "'"):
        q = val[0]
        end = val.find(q, 1)
        if end != -1:
            return val[1:end]
    # Unquoted value: drop trailing inline YAML comment preceded by whitespace.
    val = re.sub(r"[ \t]+#.*$", "", val).strip()
    return val


def parse_simple_map_yaml(path: str) -> dict:
    """Zero-dependency fallback parser for scripts/specsync/map.yaml."""
    data: dict = {"readonly_paths": [], "api_paths": [], "rules": []}
    section = None
    cur_rule = None
    sub_list = None

    with open(path, "r", encoding="utf-8") as fh:
        for raw_line in fh:
            stripped = raw_line.strip()
            if not stripped or stripped.startswith("#"):
                continue
            indent = len(raw_line) - len(raw_line.lstrip(" "))
            if indent == 0:
                cur_rule = None
                sub_list = None
                if stripped == "readonly_paths:":
                    section = "readonly_paths"
                elif stripped == "api_paths:":
                    section = "api_paths"
                elif stripped == "rules:":
                    section = "rules"
                else:
                    section = None
            elif section in ("readonly_paths", "api_paths") and indent == 2 and stripped.startswith("- "):
                data[section].append(strip_quotes(stripped[2:]))
            elif section == "rules":
                if indent == 2 and stripped.startswith("- "):
                    cur_rule = {"id": "", "api": False, "paths": [], "targets": []}
                    data["rules"].append(cur_rule)
                    sub_list = None
                    rest = stripped[2:].strip()
                    if ":" in rest:
                        k, v = rest.split(":", 1)
                        k = k.strip()
                        v = strip_quotes(v)
                        if k == "api":
                            cur_rule["api"] = v.lower() == "true"
                        else:
                            cur_rule[k] = v
                elif cur_rule is not None and indent == 4:
                    if stripped == "paths:":
                        sub_list = "paths"
                    elif stripped == "targets:":
                        sub_list = "targets"
                    elif ":" in stripped:
                        sub_list = None
                        k, v = stripped.split(":", 1)
                        k = k.strip()
                        v = strip_quotes(v)
                        if k == "api":
                            cur_rule["api"] = v.lower() == "true"
                        else:
                            cur_rule[k] = v
                elif cur_rule is not None and indent == 6 and sub_list in ("paths", "targets") and stripped.startswith("- "):
                    cur_rule[sub_list].append(strip_quotes(stripped[2:]))
    return data


def load_map(path: str) -> dict:
    try:
        import yaml  # type: ignore
        with open(path, "r", encoding="utf-8") as fh:
            data = yaml.safe_load(fh)
        if not isinstance(data, dict):
            raise ValueError("map.yaml must parse to a mapping")
        return data
    except ModuleNotFoundError:
        return parse_simple_map_yaml(path)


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


def parse_spec_impact_trailers(text: str):
    """Parse `Spec-Impact: none — <reason>` trailers after CRLF normalization and HTML comment stripping."""
    normalized = text.replace("\r\n", "\n").replace("\r", "\n")
    cleaned = re.sub(r"<!--.*?-->", "", normalized, flags=re.DOTALL)
    # Match any `Spec-Impact: none` trailer line broadly (including bare `Spec-Impact: none` and
    # `Spec-Impact: none--...` without whitespace) so API changes can never bypass the guard.
    trailer_re = re.compile(
        r"^[ \t]*Spec-Impact[ \t]*:[ \t]*none(?:\b|$)(.*)$",
        re.IGNORECASE | re.MULTILINE,
    )
    matches = list(trailer_re.finditer(cleaned))
    if not matches:
        return False, False, 0, ""

    best_words = 0
    best_line = ""
    for m in matches:
        raw_rest = m.group(1)
        # Accept em-dash, en-dash, double hyphen, colon (with or without leading space),
        # or single hyphen preceded by whitespace so `Spec-Impact: none-foo` cannot waive non-API rules.
        sep_match = re.match(r"^(?:[ \t]*(?:\u2014|\u2013|--|:)|[ \t]+-)[ \t]*(.*)$", raw_rest)
        reason = sep_match.group(1).strip() if sep_match else ""
        words = re.findall(r"[A-Za-z0-9][A-Za-z0-9'_-]*", reason)
        if len(words) >= best_words:
            best_words = len(words)
            best_line = m.group(0).strip()

    return True, best_words >= 10, best_words, best_line


def main() -> int:
    map_path, changed_path, msg_path = sys.argv[1], sys.argv[2], sys.argv[3]
    cfg = load_map(map_path)

    with open(changed_path, "r", encoding="utf-8") as fh:
        changed = []
        seen = set()
        for raw in fh:
            p = normalize_path(raw)
            if p and p not in seen:
                seen.add(p)
                changed.append(p)

    with open(msg_path, "r", encoding="utf-8") as fh:
        message_text = fh.read()

    if not changed:
        print("[spec-sync] PASS: no changed files")
        return 0

    # 1. Read-only pack guard: NEVER editable, no trailer can waive it (SPEC-SYNC-001 / AC-3).
    readonly_res = [glob_to_regex(p) for p in (cfg.get("readonly_paths") or ["HUGO/**"])]
    readonly_hits = [f for f in changed if any(rx.match(f) for rx in readonly_res)]
    if readonly_hits:
        print("spec-sync FAIL: pack is read-only — HUGO/** must not be edited:", file=sys.stderr)
        for f in readonly_hits:
            print(f"  - {f}", file=sys.stderr)
        return 1

    # 2. Detect API path changes and parse any `Spec-Impact: none` trailer.
    api_globs = list(cfg.get("api_paths") or [])
    rules = cfg.get("rules") or []
    for r in rules:
        if r.get("api"):
            api_globs.extend(r.get("paths") or [])
    api_res = [glob_to_regex(p) for p in api_globs]
    api_hits = [f for f in changed if any(rx.match(f) for rx in api_res)]

    trailer_present, trailer_valid, trailer_words, _trailer_line = parse_spec_impact_trailers(message_text)

    # API changes can NEVER use `Spec-Impact: none` (SPEC-SYNC-002 / AC-2).
    if api_hits and trailer_present:
        print("spec-sync FAIL: API changes cannot use Spec-Impact: none", file=sys.stderr)
        for f in api_hits:
            print(f"  - {f}", file=sys.stderr)
        print("Update the matching docs/spec/** page(s) and remove the Spec-Impact: none trailer.", file=sys.stderr)
        return 1

    # 3. Evaluate mapped rules.
    matched_rules = []
    unsatisfied = []
    for rule in rules:
        rule_id = rule.get("id") or "unnamed"
        path_res = [glob_to_regex(p) for p in (rule.get("paths") or [])]
        target_res = [glob_to_regex(p) for p in (rule.get("targets") or [])]

        code_hits = [f for f in changed if any(rx.match(f) for rx in path_res)]
        if not code_hits:
            continue
        matched_rules.append(rule_id)

        doc_hits = [f for f in changed if any(rx.match(f) for rx in target_res)]
        if not doc_hits:
            unsatisfied.append({
                "id": rule_id,
                "api": bool(rule.get("api")),
                "code_hits": code_hits,
                "targets": rule.get("targets") or [],
            })

    if not unsatisfied:
        if matched_rules:
            print(f"[spec-sync] PASS: matched rules satisfied ({', '.join(matched_rules)})")
        else:
            print("[spec-sync] PASS: no mapped code paths changed")
        return 0

    # Any unsatisfied API rule always fails (API paths cannot use Spec-Impact: none).
    unsatisfied_api = [u for u in unsatisfied if u["api"]]
    if unsatisfied_api:
        print("spec-sync FAIL: API changes require matching living spec/doc updates (API changes cannot use Spec-Impact: none):", file=sys.stderr)
        for u in unsatisfied_api:
            print(f"  rule '{u['id']}' matched: {', '.join(u['code_hits'])}", file=sys.stderr)
            print(f"    expected at least one of: {', '.join(u['targets'])}", file=sys.stderr)
        return 1

    # Non-API unsatisfied rules may be waived only by a valid `Spec-Impact: none — <10+ words>` trailer.
    if trailer_valid:
        waived = ", ".join(u["id"] for u in unsatisfied)
        print(f"[spec-sync] PASS: non-API rule(s) waived by valid Spec-Impact: none trailer ({trailer_words} words; rules: {waived})")
        return 0

    if trailer_present:
        print(
            f"spec-sync FAIL: invalid Spec-Impact: none trailer — reason must be at least 10 words (got {trailer_words} words).",
            file=sys.stderr,
        )
        print("Expected format: Spec-Impact: none — <reason of 10 or more words>", file=sys.stderr)
    else:
        print("spec-sync FAIL: mapped code changed without a matching living spec/doc/seed update:", file=sys.stderr)

    for u in unsatisfied:
        print(f"  rule '{u['id']}' matched: {', '.join(u['code_hits'])}", file=sys.stderr)
        print(f"    update at least one of: {', '.join(u['targets'])}", file=sys.stderr)
    print(
        "Fix: update the affected docs/spec/** page(s), docs, or seed manifests in this PR, "
        "or (for non-API changes only) add trailer `Spec-Impact: none — <reason of 10+ words>`.",
        file=sys.stderr,
    )
    return 1


if __name__ == "__main__":
    sys.exit(main())
PYEOF
