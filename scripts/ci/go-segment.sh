#!/usr/bin/env bash
# Executes lint, unit, or contract checks for a Go CI segment's directories.
# Usage: scripts/ci/go-segment.sh <lint|unit|contract> [--build-all] <dir...>
set -euo pipefail

phase="${1:?usage: go-segment.sh <lint|unit|contract> [--build-all] <dir...>}"
shift

build_all=0
if [ "${1:-}" = "--build-all" ]; then
  build_all=1
  shift
fi

go_bin="${GO:-go}"
GO="$go_bin" bash make/core/check-go.sh

if [ -f go.work ]; then
  echo "go.work is not used in HUGO; remove go.work" >&2
  exit 1
fi

existing_dirs=()
pkg_patterns=()
for dir in "$@"; do
  if [ -d "$dir" ] && [ -n "$(find "$dir" -type f -name '*.go' -print -quit 2>/dev/null)" ]; then
    existing_dirs+=("$dir")
    pkg_patterns+=("./${dir}/...")
  fi
done

go_cb_gomaxprocs=""
go_cb_pkg_parallel=""
go_cb_test_parallel=""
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

  go_cb_gomaxprocs="$cb_cores_per_lane"
  if [[ "${CLOUDBUILD_GO_RACE_GOMAXPROCS:-}" =~ ^[1-9][0-9]*$ ]]; then
    go_cb_gomaxprocs="${CLOUDBUILD_GO_RACE_GOMAXPROCS}"
  fi
  export GOMAXPROCS="$go_cb_gomaxprocs"

  go_cb_pkg_parallel=$(( cb_cores_per_lane / 2 ))
  [ "$go_cb_pkg_parallel" -lt 1 ] && go_cb_pkg_parallel=1
  if [[ "${CLOUDBUILD_GO_RACE_P:-}" =~ ^[1-9][0-9]*$ ]]; then
    go_cb_pkg_parallel="${CLOUDBUILD_GO_RACE_P}"
  fi

  go_cb_test_parallel=$(( cb_cores_per_lane / 2 ))
  [ "$go_cb_test_parallel" -lt 2 ] && go_cb_test_parallel=2
  [ "$cb_cores_per_lane" -lt "$go_cb_test_parallel" ] && go_cb_test_parallel="$cb_cores_per_lane"
  if [[ "${CLOUDBUILD_GO_RACE_PARALLEL:-}" =~ ^[1-9][0-9]*$ ]]; then
    go_cb_test_parallel="${CLOUDBUILD_GO_RACE_PARALLEL}"
  fi
fi

case "$phase" in
  lint)
    if [ "${#existing_dirs[@]}" -eq 0 ]; then
      echo "[go-segment:lint] no Go files yet in: $*"
      exit 0
    fi
    gofmt_bin="$("$go_bin" env GOROOT)/bin/gofmt"
    if [ ! -x "$gofmt_bin" ]; then
      gofmt_bin="gofmt"
    fi
    if [ "${HUGO_GO_SKIP_GOFMT:-0}" != "1" ]; then
      unformatted="$(find "${existing_dirs[@]}" -type f -name '*.go' -exec "$gofmt_bin" -l {} +)"
      if [ -n "$unformatted" ]; then
        printf 'unformatted Go files (run make fmt):\n%s\n' "$unformatted" >&2
        exit 1
      fi
    fi
    vet_patterns=("${pkg_patterns[@]}")
    if [ -n "${HUGO_GO_VET_PKGS_FILE:-}" ] && [ -f "${HUGO_GO_VET_PKGS_FILE}" ]; then
      vet_patterns=()
      while IFS= read -r pkg; do
        [ -n "$pkg" ] && vet_patterns+=("$pkg")
      done < "${HUGO_GO_VET_PKGS_FILE}"
    fi
    if [ "${#vet_patterns[@]}" -eq 0 ]; then
      echo "[go-segment:lint] no Go packages selected for go vet"
      exit 0
    fi
    go_vet_args=()
    if [ -n "$go_cb_pkg_parallel" ]; then
      go_vet_args+=("-p" "$go_cb_pkg_parallel")
    fi
    "$go_bin" vet "${go_vet_args[@]+"${go_vet_args[@]}"}" "${vet_patterns[@]}"
    ;;

  unit)
    if [ "${#pkg_patterns[@]}" -eq 0 ]; then
      echo "[go-segment:unit] no Go packages yet in: $*"
      exit 0
    fi
    go_test_args=()
    if [ -n "${GO_TEST_TIMEOUT:-}" ]; then
      go_test_args+=("-timeout" "${GO_TEST_TIMEOUT}")
    fi
    if [ -n "$go_cb_pkg_parallel" ]; then
      go_test_args+=("-p" "$go_cb_pkg_parallel")
    fi
    if [ -n "$go_cb_test_parallel" ]; then
      go_test_args+=("-parallel" "$go_cb_test_parallel")
    fi
    GO="$go_bin" "$go_bin" test "${go_test_args[@]+"${go_test_args[@]}"}" "${pkg_patterns[@]}"
    ;;

  contract)
    unit_dirs_norm=()
    if [ "${HUGO_GO_UNIT_ALREADY_RAN:-0}" = "1" ] && [ -n "${HUGO_GO_UNIT_DIRS:-}" ]; then
      read -r -a _raw_unit_dirs <<< "${HUGO_GO_UNIT_DIRS}"
      for _ud in "${_raw_unit_dirs[@]+"${_raw_unit_dirs[@]}"}"; do
        _ud="${_ud#./}"
        _ud="${_ud%/...}"
        _ud="${_ud%/}"
        [ -n "$_ud" ] && unit_dirs_norm+=("$_ud")
      done
    fi

    test_patterns=()
    skipped_dirs=()
    for dir in "$@"; do
      if [ -d "$dir" ] && [ -n "$(find "$dir" -type f -name '*_test.go' -print -quit 2>/dev/null)" ]; then
        if [ "${HUGO_GO_UNIT_ALREADY_RAN:-0}" = "1" ]; then
          if [ "${#unit_dirs_norm[@]}" -eq 0 ]; then
            skipped_dirs+=("$dir")
            continue
          fi
          _norm_dir="${dir#./}"
          _norm_dir="${_norm_dir%/...}"
          _norm_dir="${_norm_dir%/}"
          _covered=0
          for _ud in "${unit_dirs_norm[@]}"; do
            if [ "$_norm_dir" = "$_ud" ] || [[ "$_norm_dir" == "${_ud}/"* ]]; then
              _covered=1
              break
            fi
          done
          if [ "$_covered" -eq 1 ]; then
            skipped_dirs+=("$dir")
            continue
          fi
        fi
        test_patterns+=("./${dir}/...")
      fi
    done
    if [ "${#skipped_dirs[@]}" -gt 0 ]; then
      printf '[go-segment:contract] skipping redundant go test for unit-covered dir(s): %s (HUGO_GO_UNIT_ALREADY_RAN=1)\n' "${skipped_dirs[*]}"
    fi
    if [ "${#test_patterns[@]}" -gt 0 ]; then
      go_test_args=()
      if [ -n "${GO_TEST_TIMEOUT:-}" ]; then
        go_test_args+=("-timeout" "${GO_TEST_TIMEOUT}")
      fi
      if [ -n "$go_cb_pkg_parallel" ]; then
        go_test_args+=("-p" "$go_cb_pkg_parallel")
      fi
      if [ -n "$go_cb_test_parallel" ]; then
        go_test_args+=("-parallel" "$go_cb_test_parallel")
      fi
      GO="$go_bin" "$go_bin" test "${go_test_args[@]+"${go_test_args[@]}"}" "${test_patterns[@]}"
    elif [ "${#skipped_dirs[@]}" -eq 0 ]; then
      echo "[go-segment:contract] no contract test packages yet in: $*"
    fi
    if [ "$build_all" -eq 1 ]; then
      if [ -n "$(find . \( -path './.git' -o -path './HUGO' -o -path './node_modules' -o -path './dist' -o -path './.local' -o -path './vendor' \) -prune -o -type f -name '*.go' -print -quit)" ]; then
        go_build_args=()
        if [ -n "$go_cb_pkg_parallel" ]; then
          go_build_args+=("-p" "$go_cb_pkg_parallel")
        fi
        "$go_bin" build "${go_build_args[@]+"${go_build_args[@]}"}" ./...
      fi
    fi
    ;;

  *)
    printf 'go-segment.sh: unknown phase %q (expected lint, unit, or contract)\n' "$phase" >&2
    exit 2
    ;;
esac
