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

run_pkg_check() {
  local dir="$1"
  local pubspec="${dir}/pubspec.yaml"

  if uses_flutter_sdk "$pubspec"; then
    if ! command -v flutter >/dev/null 2>&1; then
      printf 'flutter is required to run %s checks in %s\n' "$phase" "$dir" >&2
      exit 1
    fi
    case "$phase" in
      lint)
        ensure_pub_get "$dir" "flutter"
        (cd "$dir" && flutter analyze)
        ;;
      unit)
        if [ -d "${dir}/test" ] && [ -n "$(find "${dir}/test" -type f -name '*_test.dart' -print -quit 2>/dev/null)" ]; then
          ensure_pub_get "$dir" "flutter"
          (cd "$dir" && flutter test)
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
      printf 'dart or flutter is required to run %s checks in %s\n' "$phase" "$dir" >&2
      exit 1
    fi
    case "$phase" in
      lint)
        ensure_pub_get "$dir" "$tool"
        (cd "$dir" && "$tool" analyze)
        ;;
      unit)
        if [ -d "${dir}/test" ] && [ -n "$(find "${dir}/test" -type f -name '*_test.dart' -print -quit 2>/dev/null)" ]; then
          ensure_pub_get "$dir" "$tool"
          (cd "$dir" && "$tool" test)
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
        echo "flutter is required to run flutter contract checks" >&2
        exit 1
      fi
      ensure_pub_get "$app_dir" "flutter"
      (cd "$app_dir" && flutter test ../../tests/flutter)
    else
      echo "[flutter-segment:contract] no tests/flutter/*_test.dart yet; skipping"
    fi
    ;;

  *)
    printf 'flutter-segment.sh: unknown phase %q\n' "$phase" >&2
    exit 2
    ;;
esac
