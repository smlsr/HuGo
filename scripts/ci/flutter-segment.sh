#!/usr/bin/env bash
# Executes lint, unit, or contract checks for the Flutter app and Dart packages.
# Usage: scripts/ci/flutter-segment.sh <lint|unit|contract> [app_dir]
set -euo pipefail

phase="${1:?usage: flutter-segment.sh <lint|unit|contract> [app_dir]}"
app_dir="${2:-apps/hugo_app}"

package_dirs=("$app_dir" "packages/hugo_api" "packages/hugo_ui" "packages/hugo_chat")

uses_flutter_sdk() {
  local pubspec="$1"
  grep -Eq '^[[:space:]]*sdk:[[:space:]]*flutter([[:space:]]|$)' "$pubspec"
}

flutter_strict_tools() {
  [ "${CI:-}" = "true" ] || [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || [ "${HUGO_REQUIRE_ALL_TOOLS:-0}" = "1" ]
}

REPO_ROOT="$(pwd -P)"
PUB_LOCK_DIR=""

release_pub_lock() {
  if [ -n "${PUB_LOCK_DIR:-}" ] && [ -d "$PUB_LOCK_DIR" ]; then
    rm -rf "$PUB_LOCK_DIR"
    PUB_LOCK_DIR=""
  fi
}

needs_pub_get() {
  local dir="$1"
  local config="${dir}/.dart_tool/package_config.json"
  if [ ! -f "$config" ]; then
    return 0
  fi
  if [ "$config" -ot "${dir}/pubspec.yaml" ]; then
    return 0
  fi
  if [ -f "${dir}/pubspec.lock" ] && [ "$config" -ot "${dir}/pubspec.lock" ]; then
    return 0
  fi
  return 1
}

ensure_pub_get() {
  local dir="$1"
  local tool="$2"
  local config="${dir}/.dart_tool/package_config.json"

  local lock_key lock_path waited=0 holder_pid=""
  lock_key="$(printf '%s' "$REPO_ROOT" | cksum | awk '{print $1 "-" $2}')"
  lock_path="${TMPDIR:-/tmp}/hugo-pub-get-${lock_key}.lock"

  while ! mkdir "$lock_path" 2>/dev/null; do
    if [ -f "${lock_path}/pid" ]; then
      holder_pid="$(cat "${lock_path}/pid" 2>/dev/null || true)"
      if [ -n "$holder_pid" ] && ! kill -0 "$holder_pid" 2>/dev/null; then
        rm -rf "$lock_path"
        continue
      fi
    fi
    waited=$((waited + 1))
    if [ "$waited" -ge 3000 ]; then
      printf 'timed out waiting for pub get lock at %s\n' "$lock_path" >&2
      exit 1
    fi
    sleep 0.1
  done

  PUB_LOCK_DIR="$lock_path"
  trap 'release_pub_lock' EXIT INT TERM
  printf '%s\n' "$$" > "${PUB_LOCK_DIR}/pid"

  if needs_pub_get "$dir"; then
    (cd "$dir" && "$tool" pub get)
    if [ -f "$config" ]; then
      touch "$config"
    fi
  fi

  release_pub_lock
  trap - EXIT INT TERM
}

resolve_test_concurrency() {
  local dir="$1"
  if [ -n "${FLUTTER_TEST_CONCURRENCY:-}" ]; then
    if ! [[ "${FLUTTER_TEST_CONCURRENCY}" =~ ^[1-9][0-9]*$ ]]; then
      printf 'flutter-segment.sh: FLUTTER_TEST_CONCURRENCY must be a positive integer (got %q)\n' "${FLUTTER_TEST_CONCURRENCY}" >&2
      exit 2
    fi
    printf '%s\n' "${FLUTTER_TEST_CONCURRENCY}"
    return 0
  fi
  # packages/hugo_chat runs the 33ms p95 / 66ms max scroll frame-budget benchmark alongside 2 other files;
  # keep its default concurrency at 1 so sibling test isolates never contend with frame timing.
  if [ "$dir" = "packages/hugo_chat" ]; then
    printf '1\n'
    return 0
  fi
  local cpus=""
  if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || [ -n "${HUGO_CLOUDBUILD_ACTIVE_LANES:-}" ]; then
    local total_cores="${CLOUDBUILD_TOTAL_CPUS:-$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf '4')}"
    if ! [[ "$total_cores" =~ ^[1-9][0-9]*$ ]]; then
      total_cores=4
    fi
    local active_lanes="${HUGO_CLOUDBUILD_ACTIVE_LANES:-1}"
    if ! [[ "$active_lanes" =~ ^[1-9][0-9]*$ ]]; then
      active_lanes=1
    fi
    if [ "$active_lanes" -le 1 ]; then
      cpus="$total_cores"
    else
      cpus=$(( total_cores / active_lanes ))
      [ "$cpus" -lt 2 ] && cpus=2
      [ "$total_cores" -lt "$cpus" ] && cpus="$total_cores"
    fi
    if [[ "${GOMAXPROCS:-}" =~ ^[1-9][0-9]*$ ]] && [ "$GOMAXPROCS" -lt "$cpus" ]; then
      cpus="$GOMAXPROCS"
    fi
    if [ "$active_lanes" -ge 4 ]; then
      if [ "$cpus" -ge 4 ]; then
        cpus=2
      else
        cpus=1
      fi
    fi
  else
    cpus="${GOMAXPROCS:-$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || printf '4')}"
    if ! [[ "$cpus" =~ ^[1-9][0-9]*$ ]]; then
      cpus=4
    fi
  fi
  if [ "$cpus" -gt 8 ]; then
    cpus=8
  fi
  printf '%s\n' "$cpus"
}

run_pkg_check() {
  local dir="$1"
  local pubspec="${dir}/pubspec.yaml"
  local concurrency=""

  if uses_flutter_sdk "$pubspec"; then
    if ! command -v flutter >/dev/null 2>&1; then
      if flutter_strict_tools; then
        printf 'flutter is required to run %s checks in %s\n' "$phase" "$dir" >&2
        exit 1
      fi
      printf '[flutter-segment:%s] SKIP (local): flutter not installed for %s (enforced when CI=true)\n' "$phase" "$dir"
      return 0
    fi
    case "$phase" in
      lint)
        ensure_pub_get "$dir" "flutter"
        (cd "$dir" && flutter analyze)
        ;;
      unit)
        if [ -d "${dir}/test" ] && [ -n "$(find "${dir}/test" -type f -name '*_test.dart' -print -quit 2>/dev/null)" ]; then
          ensure_pub_get "$dir" "flutter"
          concurrency="$(resolve_test_concurrency "$dir")"
          (cd "$dir" && flutter test --concurrency="${concurrency}")
        else
          printf '[flutter-segment:unit] no *_test.dart yet in %s/test; skipping\n' "$dir"
        fi
        ;;
    esac
  else
    local tool=""
    if command -v dart >/dev/null 2>&1; then
      tool="dart"
    elif command -v flutter >/dev/null 2>&1; then
      tool="flutter"
    else
      if flutter_strict_tools; then
        printf 'dart or flutter is required to run %s checks in %s\n' "$phase" "$dir" >&2
        exit 1
      fi
      printf '[flutter-segment:%s] SKIP (local): dart/flutter not installed for %s (enforced when CI=true)\n' "$phase" "$dir"
      return 0
    fi
    case "$phase" in
      lint)
        ensure_pub_get "$dir" "$tool"
        (cd "$dir" && "$tool" analyze)
        ;;
      unit)
        if [ -d "${dir}/test" ] && [ -n "$(find "${dir}/test" -type f -name '*_test.dart' -print -quit 2>/dev/null)" ]; then
          ensure_pub_get "$dir" "$tool"
          concurrency="$(resolve_test_concurrency "$dir")"
          (cd "$dir" && "$tool" test --concurrency="${concurrency}")
        else
          printf '[flutter-segment:unit] no *_test.dart yet in %s/test; skipping\n' "$dir"
        fi
        ;;
    esac
  fi
}

case "$phase" in
  lint|unit)
    found=0
    for dir in "${package_dirs[@]}"; do
      if [ -f "${dir}/pubspec.yaml" ]; then
        found=1
        run_pkg_check "$dir"
      fi
    done
    if [ "$found" -eq 0 ]; then
      printf '[flutter-segment:%s] no pubspec.yaml present yet in %s; skipping\n' "$phase" "${package_dirs[*]}"
    fi
    ;;

  contract)
    if [ ! -f "${app_dir}/pubspec.yaml" ]; then
      printf '[flutter-segment:contract] %s/pubspec.yaml not present yet; skipping\n' "$app_dir"
      exit 0
    fi
    if [ -d tests/flutter ] && [ -n "$(find tests/flutter -type f -name '*_test.dart' -print -quit 2>/dev/null)" ]; then
      if ! command -v flutter >/dev/null 2>&1; then
        if flutter_strict_tools; then
          echo "flutter is required to run flutter contract checks" >&2
          exit 1
        fi
        echo "[flutter-segment:contract] SKIP (local): flutter not installed for tests/flutter (enforced when CI=true)"
        exit 0
      fi
      ensure_pub_get "$app_dir" "flutter"
      contract_concurrency="$(resolve_test_concurrency "$app_dir")"
      (cd "$app_dir" && flutter test --concurrency="${contract_concurrency}" ../../tests/flutter)
    else
      echo "[flutter-segment:contract] no tests/flutter/*_test.dart yet; skipping"
    fi
    ;;

  *)
    printf 'flutter-segment.sh: unknown phase %q\n' "$phase" >&2
    exit 2
    ;;
esac
