#!/usr/bin/env bash
# Deterministic test sharding for HUGO Cloud CI (Go packages by hash, Vitest files, infra shell suites, or stdin streams).
#
# Usage:
#   go list ./... | scripts/ci/shard.sh <N/M> [--strategy hash|round-robin] [--json] [--count]
#   scripts/ci/shard.sh [--shard] <N/M> [--strategy hash|round-robin] [--json] [--count]
#   scripts/ci/shard.sh go <N/M> [dir...]
#   scripts/ci/shard.sh vitest <N/M> [--relative] [dir...]
#   scripts/ci/shard.sh infra <N/M> [--include-docker] [dir...]
#
# Shard N/M is 1-indexed (1 <= N <= M). Default strategy is stable SHA-256 hash partitioning
# so adding or removing a single test package does not reshuffle unrelated shards.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage:
  go list ./... | scripts/ci/shard.sh <N/M> [--strategy hash|round-robin] [--json] [--count]
  scripts/ci/shard.sh go <N/M> [--strategy hash|round-robin] [--json] [--count] [dir...]
  scripts/ci/shard.sh vitest <N/M> [--relative] [--strategy hash|round-robin] [--json] [--count] [dir...]
  scripts/ci/shard.sh infra <N/M> [--include-docker] [--strategy hash|round-robin] [--json] [--count] [dir...]

Options:
  <N/M>                    1-indexed shard spec (e.g. 1/8, 3/4)
  --strategy <mode>        hash (default, SHA-256 mod M) or round-robin
  --relative               (vitest) print paths relative to the first directory argument
  --include-docker         (infra) include Docker/live-stack tests normally skipped by default
  --json                   output selected items as a JSON array
  --count                  output only the number of selected items
  -h, --help               show this help
EOF
}

if [ $# -eq 0 ]; then
  usage >&2
  exit 2
fi

MODE="stdin"
case "${1:-}" in
  go)
    MODE="go"
    shift
    ;;
  vitest)
    MODE="vitest"
    shift
    ;;
  infra)
    MODE="infra"
    shift
    ;;
  -h|--help)
    usage
    exit 0
    ;;
esac

SHARD_SPEC=""
STRATEGY="hash"
JSON_OUT=0
COUNT_ONLY=0
RELATIVE_OUT=0
INCLUDE_DOCKER=0
DIRS=()

while [ $# -gt 0 ]; do
  case "$1" in
    --shard)
      SHARD_SPEC="${2:?--shard requires N/M}"
      shift 2
      ;;
    --strategy)
      STRATEGY="${2:?--strategy requires hash or round-robin}"
      shift 2
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    --count)
      COUNT_ONLY=1
      shift
      ;;
    --relative)
      RELATIVE_OUT=1
      shift
      ;;
    --include-docker)
      INCLUDE_DOCKER=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    -*)
      printf 'shard.sh: unknown option: %s\n' "$1" >&2
      exit 2
      ;;
    *)
      if [ -z "$SHARD_SPEC" ]; then
        SHARD_SPEC="$1"
      else
        DIRS+=("$1")
      fi
      shift
      ;;
  esac
done

if [ -z "$SHARD_SPEC" ]; then
  echo "shard.sh: missing shard specification <N/M>" >&2
  exit 2
fi

if [[ ! "$SHARD_SPEC" =~ ^([0-9]+)/([0-9]+)$ ]]; then
  printf 'shard.sh: invalid shard spec %q (expected N/M with positive integers)\n' "$SHARD_SPEC" >&2
  exit 2
fi

SHARD_INDEX="${BASH_REMATCH[1]}"
SHARD_TOTAL="${BASH_REMATCH[2]}"

if [ "$SHARD_TOTAL" -lt 1 ] || [ "$SHARD_INDEX" -lt 1 ] || [ "$SHARD_INDEX" -gt "$SHARD_TOTAL" ]; then
  printf 'shard.sh: shard index %d out of range for total %d (require 1 <= N <= M)\n' "$SHARD_INDEX" "$SHARD_TOTAL" >&2
  exit 2
fi

if [ "$STRATEGY" != "hash" ] && [ "$STRATEGY" != "round-robin" ]; then
  printf 'shard.sh: invalid strategy %q (expected hash or round-robin)\n' "$STRATEGY" >&2
  exit 2
fi

partition_stream() {
  python3 -c '
import hashlib
import json
import sys

shard_idx = int(sys.argv[1])
shard_total = int(sys.argv[2])
strategy = sys.argv[3]
json_out = sys.argv[4] == "1"
count_only = sys.argv[5] == "1"

raw_lines = [line.strip() for line in sys.stdin if line.strip()]
# Deduplicate and sort canonically so output is deterministic regardless of input order.
items = sorted(set(raw_lines))

selected = []
for pos, item in enumerate(items):
    if strategy == "round-robin":
        bucket = (pos % shard_total) + 1
    else:
        digest = hashlib.sha256(item.encode("utf-8")).digest()
        bucket = (int.from_bytes(digest[:8], "big") % shard_total) + 1
    if bucket == shard_idx:
        selected.append(item)

if count_only:
    print(len(selected))
elif json_out:
    print(json.dumps(selected))
else:
    for item in selected:
        print(item)
' "$SHARD_INDEX" "$SHARD_TOTAL" "$STRATEGY" "$JSON_OUT" "$COUNT_ONLY"
}

case "$MODE" in
  stdin)
    partition_stream
    ;;

  go)
    go_bin="${GO:-go}"
    pkg_patterns=()
    if [ "${#DIRS[@]}" -eq 0 ]; then
      pkg_patterns=("./...")
    else
      for dir in "${DIRS[@]}"; do
        clean="${dir#./}"
        clean="${clean%/}"
        if [ -d "$clean" ] && [ -n "$(find "$clean" -type f -name '*.go' -print -quit 2>/dev/null)" ]; then
          pkg_patterns+=("./${clean}/...")
        fi
      done
    fi
    if [ "${#pkg_patterns[@]}" -eq 0 ]; then
      printf '' | partition_stream
      exit 0
    fi
    pkg_list="$("$go_bin" list "${pkg_patterns[@]}")"
    printf '%s\n' "$pkg_list" | partition_stream
    ;;

  vitest)
    if [ "${#DIRS[@]}" -eq 0 ]; then
      DIRS=("apps/web")
    fi
    base_dir=""
    if [ "$RELATIVE_OUT" -eq 1 ]; then
      base_dir="${DIRS[0]}"
    fi
    files_out="$(python3 - "$base_dir" "${DIRS[@]}" <<'PYEOF'
import os
import re
import sys

base_dir = sys.argv[1]
search_dirs = sys.argv[2:]
SKIP_DIRS = {"node_modules", "dist", ".git", ".next", "build", "coverage", ".dart_tool", ".turbo"}
TEST_RE = re.compile(r"\.(test|spec)\.(ts|tsx|js|jsx|mts|mjs)$")

found = []
for root_dir in search_dirs:
    if not os.path.isdir(root_dir):
        continue
    for dirpath, dirnames, filenames in os.walk(root_dir):
        dirnames[:] = sorted(d for d in dirnames if d not in SKIP_DIRS)
        for name in sorted(filenames):
            if TEST_RE.search(name):
                rel = os.path.join(dirpath, name)
                if base_dir:
                    rel = os.path.relpath(rel, base_dir)
                else:
                    rel = os.path.normpath(rel)
                found.append(rel.replace(os.sep, "/"))

for item in sorted(set(found)):
    print(item)
PYEOF
)"
    printf '%s\n' "$files_out" | partition_stream
    ;;

  infra)
    if [ "${#DIRS[@]}" -eq 0 ]; then
      DIRS=("tests/infra")
    fi
    files_out="$(python3 - "$INCLUDE_DOCKER" "${DIRS[@]}" <<'PYEOF'
import os
import re
import sys

include_docker = sys.argv[1] == "1"
search_dirs = sys.argv[2:]
DOCKER_LINE_RE = re.compile(
    r"(^|[ \t\f\v])(make([ \t\f\v]+[^;|&]+)?[ \t\f\v]+up([ \t\f\v]|$)|docker[ \t\f\v]+(compose|build|run|ps|exec|stop|rm))"
)

def is_docker_infra_test(path: str) -> bool:
    base = os.path.basename(path)
    if (
        (base.startswith("stack_") and base.endswith("_test.sh"))
        or base == "computer_image_test.sh"
        or base.endswith("_local_test.sh")
    ):
        return True
    try:
        with open(path, "r", encoding="utf-8", errors="replace") as fh:
            for raw_line in fh:
                if DOCKER_LINE_RE.search(raw_line.rstrip("\r\n")):
                    return True
    except OSError:
        return False
    return False

found = []
for root_dir in search_dirs:
    if not os.path.isdir(root_dir):
        continue
    for name in sorted(os.listdir(root_dir)):
        if not name.endswith("_test.sh"):
            continue
        full = os.path.join(root_dir, name)
        if not os.path.isfile(full):
            continue
        if not include_docker and is_docker_infra_test(full):
            continue
        found.append(os.path.normpath(full).replace(os.sep, "/"))

for item in sorted(set(found)):
    print(item)
PYEOF
)"
    printf '%s\n' "$files_out" | partition_stream
    ;;
esac
