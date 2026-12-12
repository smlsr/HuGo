#!/usr/bin/env bash
# Executes lint, unit, or contract checks for the infra CI segment.
# Usage: scripts/ci/infra-segment.sh <lint|unit|contract>
set -euo pipefail

phase="${1:?usage: infra-segment.sh <lint|unit|contract>}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

run_go_dirs_if_present() {
  local go_phase="$1"
  shift
  local found=()
  for d in "$@"; do
    if [ -d "$d" ] && [ -n "$(find "$d" -type f -name '*.go' -print -quit 2>/dev/null)" ]; then
      found+=("$d")
    fi
  done
  if [ "${#found[@]}" -gt 0 ]; then
    bash scripts/ci/go-segment.sh "$go_phase" "${found[@]}"
  fi
}

case "$phase" in
  lint)
    python3 - scripts/ci/segments.yaml lefthook.yml <<'PYEOF'
import sys

required_segments = [
    "go-core", "go-cloud", "go-bot", "go-box",
    "web", "extension", "flutter", "openapi", "infra", "spec",
]

try:
    import yaml  # type: ignore
except ModuleNotFoundError:
    sys.exit(0)

seg_cfg = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
if not isinstance(seg_cfg, dict):
    raise SystemExit("scripts/ci/segments.yaml must be a YAML mapping")

triggers = seg_cfg.get("all_triggers") or []
for req_trig in ("scripts/ci/segments.yaml", "make/**"):
    if req_trig not in triggers:
        raise SystemExit(f"scripts/ci/segments.yaml missing all_triggers entry: {req_trig}")

segs = seg_cfg.get("segments") or {}
for name in required_segments:
    if name not in segs:
        raise SystemExit(f"scripts/ci/segments.yaml missing required segment: {name}")
    s = segs[name]
    if not s.get("paths"):
        raise SystemExit(f"segment {name} missing paths")
    if s.get("kind") == "go":
        for req_go in ("go.mod", "go.sum"):
            if req_go not in s["paths"]:
                raise SystemExit(f"go segment {name} missing required path {req_go}")
    cmds = s.get("commands") or {}
    for ph in ("lint", "unit", "contract"):
        if not cmds.get(ph):
            raise SystemExit(f"segment {name} missing commands.{ph}")

lh = yaml.safe_load(open(sys.argv[2], encoding="utf-8"))
pre_push = (lh or {}).get("pre-push") or {}
cmds = pre_push.get("commands") or {}
if not cmds:
    raise SystemExit("lefthook.yml missing pre-push.commands")
joined = " ".join(str(c.get("run", "")) for c in cmds.values() if isinstance(c, dict))
if "make ci-local" not in joined or "HUGO_SKIP_CI" not in joined:
    raise SystemExit("lefthook.yml pre-push must call 'make ci-local' and honor HUGO_SKIP_CI")
print("[infra-segment:lint] segments.yaml and lefthook.yml valid")
PYEOF

    sh_dirs=()
    for d in scripts install deploy/compose make/core tests/infra tests/drills; do
      if [ -d "$d" ]; then
        sh_dirs+=("$d")
      fi
    done
    if [ "${#sh_dirs[@]}" -gt 0 ]; then
      sh_files="$(find "${sh_dirs[@]}" -type f -name '*.sh' | LC_ALL=C sort)"
      while IFS= read -r script; do
        if [ -n "$script" ]; then
          bash -n "$script"
        fi
      done <<< "$sh_files"
    fi
    echo "[infra-segment:lint] shell syntax checks passed"

    run_go_dirs_if_present lint tests/harness tests/security tests/e2e
    ;;

  unit)
    if [ "${HUGO_CI_SKIP_INFRA_TESTS:-0}" = "1" ]; then
      echo "[infra-segment:unit] skipping nested infra tests (HUGO_CI_SKIP_INFRA_TESTS=1)"
      exit 0
    fi

    shard_index=""
    shard_total=""
    if [ -z "${SHARD_INDEX:-}" ] && [ -z "${SHARD_TOTAL:-}" ]; then
      shard_index=1
      shard_total=1
    elif [ -n "${SHARD_INDEX:-}" ] && [ -n "${SHARD_TOTAL:-}" ]; then
      shard_index="${SHARD_INDEX}"
      shard_total="${SHARD_TOTAL}"
    else
      printf 'infra-segment.sh: SHARD_INDEX (%q) and SHARD_TOTAL (%q) must both be set or both unset\n' \
        "${SHARD_INDEX:-}" "${SHARD_TOTAL:-}" >&2
      exit 2
    fi

    if ! [[ "$shard_index" =~ ^[1-9][0-9]*$ ]] || ! [[ "$shard_total" =~ ^[1-9][0-9]*$ ]] || [ "$shard_index" -gt "$shard_total" ]; then
      printf 'infra-segment.sh: invalid shard %q/%q (require positive integers with 1 <= SHARD_INDEX <= SHARD_TOTAL)\n' \
        "$shard_index" "$shard_total" >&2
      exit 2
    fi

    if [ "${HUGO_CI_DOCKER_TESTS:-0}" != "1" ] && [ "$shard_index" -eq 1 ]; then
      all_infra_tests="$(bash "${SCRIPT_DIR}/shard.sh" infra 1/1 --include-docker tests/infra)"
      non_docker_tests="$(bash "${SCRIPT_DIR}/shard.sh" infra 1/1 tests/infra)"
      skipped_docker_tests="$(python3 -c '
import sys
all_t = [l.strip() for l in sys.argv[1].splitlines() if l.strip()]
non_d = {l.strip() for l in sys.argv[2].splitlines() if l.strip()}
for t in all_t:
    if t not in non_d:
        print(t)
' "$all_infra_tests" "$non_docker_tests")"
      while IFS= read -r dt; do
        if [ -n "$dt" ]; then
          printf '[infra-segment:unit] skipping Docker stack test %s (set HUGO_CI_DOCKER_TESTS=1 to run)\n' "$dt"
        fi
      done <<< "$skipped_docker_tests"
    fi

    shard_args=(infra "${shard_index}/${shard_total}")
    if [ "${HUGO_CI_DOCKER_TESTS:-0}" = "1" ]; then
      shard_args+=(--include-docker)
    fi
    shard_args+=(tests/infra)

    shard_tests_raw="$(bash "${SCRIPT_DIR}/shard.sh" "${shard_args[@]}")"
    shard_tests=()
    while IFS= read -r t; do
      if [ -n "$t" ]; then
        shard_tests+=("$t")
      fi
    done <<< "$shard_tests_raw"

    if [ "${#shard_tests[@]}" -eq 0 ]; then
      if [ "$shard_total" -gt 1 ]; then
        printf '[infra-segment:unit shard %s/%s] 0 tests assigned to this shard; skipping\n' "$shard_index" "$shard_total"
      else
        echo "[infra-segment:unit] no non-Docker tests/infra/*_test.sh present yet"
      fi
    else
      if [ "$shard_total" -gt 1 ]; then
        printf '=== [infra-segment:unit shard %s/%s] running %d test(s) ===\n' "$shard_index" "$shard_total" "${#shard_tests[@]}"
      fi
      for t in "${shard_tests[@]}"; do
        printf '=== [infra-segment:unit] %s ===\n' "$t"
        env -u SHARD_INDEX -u SHARD_TOTAL HUGO_CI_SKIP_INFRA_TESTS=1 bash "$t"
      done
    fi

    if [ "$shard_index" -eq 1 ]; then
      run_go_dirs_if_present unit tests/harness

      go_bin="${GO:-go}"
      compile_patterns=()
      for d in tests/security tests/e2e; do
        if [ -d "$d" ] && [ -n "$(find "$d" -type f -name '*.go' -print -quit 2>/dev/null)" ]; then
          compile_patterns+=("./${d}/...")
        fi
      done
      if [ "${#compile_patterns[@]}" -gt 0 ]; then
        GO="$go_bin" bash make/core/check-go.sh
        GO="$go_bin" "$go_bin" test -run '^$' "${compile_patterns[@]}"
      fi
    fi
    ;;

  contract)
    out="$(make --no-print-directory help 2>&1)"
    if printf '%s\n' "$out" | grep -qi "overriding recipe\|ignoring old recipe"; then
      printf 'make help emitted GNU Make override warning:\n%s\n' "$out" >&2
      exit 1
    fi
    for target in help fmt lint ci-local ci-fast; do
      if ! printf '%s\n' "$out" | grep -qE "^  ${target}[[:space:]]"; then
        printf 'make help missing target %q:\n%s\n' "$target" "$out" >&2
        exit 1
      fi
    done
    echo "[infra-segment:contract] make help and target contracts passed"
    ;;

  *)
    printf 'infra-segment.sh: unknown phase %q\n' "$phase" >&2
    exit 2
    ;;
esac
