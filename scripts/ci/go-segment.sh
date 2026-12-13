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
    "$go_bin" vet "${vet_patterns[@]}"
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
    GO="$go_bin" "$go_bin" test "${go_test_args[@]}" "${pkg_patterns[@]}"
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
      GO="$go_bin" "$go_bin" test "${go_test_args[@]}" "${test_patterns[@]}"
    elif [ "${#skipped_dirs[@]}" -eq 0 ]; then
      echo "[go-segment:contract] no contract test packages yet in: $*"
    fi
    if [ "$build_all" -eq 1 ]; then
      if [ -n "$(find . \( -path './.git' -o -path './HUGO' -o -path './node_modules' -o -path './dist' -o -path './.local' -o -path './vendor' \) -prune -o -type f -name '*.go' -print -quit)" ]; then
        "$go_bin" build ./...
      fi
    fi
    ;;

  *)
    printf 'go-segment.sh: unknown phase %q (expected lint, unit, or contract)\n' "$phase" >&2
    exit 2
    ;;
esac
