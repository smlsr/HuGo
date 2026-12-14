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

infra_strict_tools() {
  [ "${CI:-}" = "true" ] || [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || [ "${HUGO_REQUIRE_ALL_TOOLS:-0}" = "1" ]
}

# Maps tests/infra/*_test.sh scripts that invoke real unstubbed external IaC CLIs to the
# binaries they require. In strict CI (CI=true / HUGO_CLOUDBUILD=1 / HUGO_REQUIRE_ALL_TOOLS=1)
# every test always runs and fails hard if any tool is missing; locally on developer/Cursor
# Cloud VMs where those CLIs are not preinstalled, only tests requiring missing tools skip.
infra_test_required_tools() {
  case "$(basename "$1")" in
    bifrost_vertex_test.sh|helm_chart_test.sh|otel_supervisor_test.sh|resolve_test.sh)
      printf 'helm kubeconform'
      ;;
    cloudbuild_ci_test.sh|tf_data_test.sh|tf_foundation_test.sh|tf_gke_test.sh|vertex_models_test.sh)
      printf 'terraform tflint'
      ;;
    tf_edge_test.sh)
      printf 'terraform helm tflint'
      ;;
    tf_otel_test.sh)
      printf 'terraform helm tflint kubeconform'
      ;;
    *)
      printf ''
      ;;
  esac
}

case "$phase" in
  lint)
    python3 - scripts/ci/segments.yaml .githooks/pre-push <<'PYEOF'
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
for req_trig in ("Makefile", "make/**"):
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

hook = open(sys.argv[2], encoding="utf-8").read()
if "scripts/ci/prepush-gate.sh" not in hook:
    raise SystemExit(".githooks/pre-push must invoke scripts/ci/prepush-gate.sh")
print("[infra-segment:lint] segments.yaml and .githooks/pre-push valid")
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
        if ! infra_strict_tools; then
          req_tools="$(infra_test_required_tools "$t")"
          if [ -n "$req_tools" ]; then
            missing_tools=()
            for tool in $req_tools; do
              if ! command -v "$tool" >/dev/null 2>&1; then
                missing_tools+=("$tool")
              fi
            done
            if [ "${#missing_tools[@]}" -gt 0 ]; then
              printf '[infra-segment:unit] SKIP (local): %s requires missing tool(s): %s (enforced when CI=true)\n' \
                "$t" "${missing_tools[*]}"
              continue
            fi
          fi
        fi
        shard_tests+=("$t")
      fi
    done <<< "$shard_tests_raw"

    cb_cores_per_lane=""
    if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || [ -n "${HUGO_CLOUDBUILD_ACTIVE_LANES:-}" ]; then
      cb_total_cores="${CLOUDBUILD_TOTAL_CPUS:-$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf '4')}"
      if ! [[ "$cb_total_cores" =~ ^[1-9][0-9]*$ ]]; then
        cb_total_cores=4
      fi
      cb_active_lanes="${HUGO_CLOUDBUILD_ACTIVE_LANES:-1}"
      if ! [[ "$cb_active_lanes" =~ ^[1-9][0-9]*$ ]]; then
        cb_active_lanes=1
      fi
      if [ "$cb_active_lanes" -le 1 ]; then
        cb_cores_per_lane="$cb_total_cores"
      else
        cb_cores_per_lane=$(( cb_total_cores / cb_active_lanes ))
        [ "$cb_cores_per_lane" -lt 2 ] && cb_cores_per_lane=2
        [ "$cb_total_cores" -lt "$cb_cores_per_lane" ] && cb_cores_per_lane="$cb_total_cores"
      fi
      if [[ "${GOMAXPROCS:-}" =~ ^[1-9][0-9]*$ ]] && [ "$GOMAXPROCS" -lt "$cb_cores_per_lane" ]; then
        cb_cores_per_lane="$GOMAXPROCS"
      fi
      export GOMAXPROCS="$cb_cores_per_lane"
    fi

    if [ "${#shard_tests[@]}" -eq 0 ]; then
      if [ "$shard_total" -gt 1 ]; then
        printf '[infra-segment:unit shard %s/%s] 0 tests assigned to this shard; skipping\n' "$shard_index" "$shard_total"
      else
        echo "[infra-segment:unit] no non-Docker tests/infra/*_test.sh present yet"
      fi
    else
      infra_jobs="${INFRA_TEST_JOBS:-}"
      if [ "${HUGO_CI_DOCKER_TESTS:-0}" = "1" ]; then
        # Docker stack tests share container names and host ports; always run sequentially.
        infra_jobs=1
      elif [ -z "$infra_jobs" ]; then
        if [ -n "$cb_cores_per_lane" ]; then
          avail_cpus="$cb_cores_per_lane"
        else
          avail_cpus="${GOMAXPROCS:-$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf '4')}"
          if ! [[ "$avail_cpus" =~ ^[1-9][0-9]*$ ]]; then
            avail_cpus=4
          fi
        fi
        default_cap=3
        if [ "$shard_total" -eq 1 ]; then
          default_cap=4
        fi
        if [ "$avail_cpus" -gt "$default_cap" ]; then
          infra_jobs="$default_cap"
        else
          infra_jobs="$avail_cpus"
        fi
      fi
      if ! [[ "$infra_jobs" =~ ^[1-9][0-9]*$ ]]; then
        printf 'infra-segment.sh: INFRA_TEST_JOBS must be a positive integer (got %q)\n' "$infra_jobs" >&2
        exit 2
      fi

      if [ "$shard_total" -gt 1 ]; then
        printf '=== [infra-segment:unit shard %s/%s] running %d test(s) (jobs=%s) ===\n' \
          "$shard_index" "$shard_total" "${#shard_tests[@]}" "$infra_jobs"
      elif [ "$infra_jobs" -gt 1 ] && [ "${#shard_tests[@]}" -gt 1 ]; then
        printf '=== [infra-segment:unit] running %d test(s) in parallel (jobs=%s) ===\n' \
          "${#shard_tests[@]}" "$infra_jobs"
      fi

      if [ "$infra_jobs" -eq 1 ] || [ "${#shard_tests[@]}" -le 1 ]; then
        for t in "${shard_tests[@]}"; do
          printf '=== [infra-segment:unit] %s ===\n' "$t"
          env -u SHARD_INDEX -u SHARD_TOTAL HUGO_CI_SKIP_INFRA_TESTS=1 bash "$t"
        done
      else
        infra_logs_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-infra-unit.XXXXXX")"
        trap 'rm -rf "${infra_logs_dir:-}"' EXIT
        has_cb_test=0
        for t in "${shard_tests[@]}"; do
          if [ "$t" = "tests/infra/cloudbuild_ci_test.sh" ]; then
            has_cb_test=1
            break
          fi
        done
        parallel_tests=()
        deferred_tests=()
        for t in "${shard_tests[@]}"; do
          # build_test.sh writes $REPO_ROOT/dist/build.json while cloudbuild_ci_test.sh tars $REPO_ROOT.
          if [ "$has_cb_test" -eq 1 ] && [ "$t" = "tests/infra/build_test.sh" ]; then
            deferred_tests+=("$t")
          else
            parallel_tests+=("$t")
          fi
        done

        infra_pids=()
        active_pids=()
        for i in "${!parallel_tests[@]}"; do
          while [ "${#active_pids[@]}" -ge "$infra_jobs" ]; do
            next_active=()
            for apid in "${active_pids[@]}"; do
              if kill -0 "$apid" 2>/dev/null; then
                next_active+=("$apid")
              fi
            done
            active_pids=("${next_active[@]+"${next_active[@]}"}")
            [ "${#active_pids[@]}" -ge "$infra_jobs" ] && sleep 0.05
          done
          t="${parallel_tests[$i]}"
          (
            env -u SHARD_INDEX -u SHARD_TOTAL GIT_OPTIONAL_LOCKS=0 HUGO_CI_SKIP_INFRA_TESTS=1 bash "$t" > "${infra_logs_dir}/${i}.log" 2>&1
          ) &
          pid=$!
          infra_pids[$i]="$pid"
          active_pids+=("$pid")
        done

        infra_rcs=()
        first_fail_rc=0
        for i in "${!parallel_tests[@]}"; do
          rc=0
          set +e
          wait "${infra_pids[$i]}"
          rc=$?
          set -e
          infra_rcs[$i]="$rc"
          if [ "$rc" -ne 0 ] && [ "$first_fail_rc" -eq 0 ]; then
            first_fail_rc="$rc"
          fi
        done

        for i in "${!parallel_tests[@]}"; do
          t="${parallel_tests[$i]}"
          printf '=== [infra-segment:unit] %s ===\n' "$t"
          cat "${infra_logs_dir}/${i}.log"
          if [ "${infra_rcs[$i]}" -ne 0 ]; then
            printf '=== [infra-segment:unit] FAIL %s (exit %s) ===\n' "$t" "${infra_rcs[$i]}" >&2
          fi
        done

        for t in "${deferred_tests[@]+"${deferred_tests[@]}"}"; do
          printf '=== [infra-segment:unit] %s ===\n' "$t"
          rc=0
          set +e
          env -u SHARD_INDEX -u SHARD_TOTAL GIT_OPTIONAL_LOCKS=0 HUGO_CI_SKIP_INFRA_TESTS=1 bash "$t"
          rc=$?
          set -e
          if [ "$rc" -ne 0 ]; then
            printf '=== [infra-segment:unit] FAIL %s (exit %s) ===\n' "$t" "$rc" >&2
            if [ "$first_fail_rc" -eq 0 ]; then
              first_fail_rc="$rc"
            fi
          fi
        done

        rm -rf "$infra_logs_dir"
        trap - EXIT
        if [ "$first_fail_rc" -ne 0 ]; then
          exit "$first_fail_rc"
        fi
      fi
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
        compile_args=()
        if [ -n "${cb_cores_per_lane:-}" ]; then
          cb_compile_p=$(( cb_cores_per_lane / 2 ))
          [ "$cb_compile_p" -lt 1 ] && cb_compile_p=1
          compile_args+=("-p" "$cb_compile_p")
        fi
        GO="$go_bin" "$go_bin" test "${compile_args[@]+"${compile_args[@]}"}" -run '^$' "${compile_patterns[@]}"
      fi
    fi
    ;;

  contract)
    out="$(make --no-print-directory help 2>&1)"
    if printf '%s\n' "$out" | grep -qi "overriding recipe\|ignoring old recipe"; then
      printf 'make help emitted GNU Make override warning:\n%s\n' "$out" >&2
      exit 1
    fi
    for target in help fmt lint hooks ci-local ci-fast; do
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
