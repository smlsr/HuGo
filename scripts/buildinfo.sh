#!/usr/bin/env bash
# Five-part version (Major.Minor.Rel.Build.Hash).
# Usage: scripts/buildinfo.sh [--version|--ldflags|--env|--json|--python FILE]
set -euo pipefail

root="${BUILDINFO_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
module="github.com/hugo-ai/hugo"
version_file="$root/VERSION"

if [ ! -f "$version_file" ]; then
  echo "VERSION file not found: $version_file" >&2
  exit 1
fi
base_version="$(tr -d '[:space:]' <"$version_file")"
if [ -z "$base_version" ]; then
  echo "VERSION file is empty: $version_file" >&2
  exit 1
fi

git_out() {
  [ -e "$root/.git" ] || return 0
  local out
  if out="$(
    unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR
    git -C "$root" "$@" 2>/dev/null
  )"; then
    printf '%s\n' "$out"
  fi
}

build="${BUILD_NUMBER:-${GITHUB_RUN_NUMBER:-}}"
if [ -z "$build" ]; then
  build="$(git_out rev-list --count HEAD)"
fi
build="${build:-0}"

commit="${RELEASE_SHA:-${COMMIT_HASH:-${GITHUB_SHA:-}}}"
if [ -z "$commit" ]; then
  commit="$(git_out rev-parse HEAD)"
fi
commit="$(printf '%s' "${commit:-unknown}" | tr '[:upper:]' '[:lower:]')"

if [ "$commit" = "unknown" ]; then
  short_hash="dev"
else
  short_hash="${commit:0:9}"
fi

version="${base_version}.${build}.${short_hash}"
build_date="${BUILD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"

case "${1:---version}" in
  --version)
    printf '%s\n' "$version"
    ;;
  --ldflags)
    pkg="$module/internal/buildinfo"
    printf '%s' "-X $pkg.Version=$version -X $pkg.BaseVersion=$base_version -X $pkg.BuildNumber=$build -X $pkg.CommitHash=$commit -X $pkg.BuildDate=$build_date"
    ;;
  --env)
    printf 'VERSION=%s\nBASE_VERSION=%s\nBUILD_NUMBER=%s\nCOMMIT_HASH=%s\nBUILD_DATE=%s\n' \
      "$version" "$base_version" "$build" "$commit" "$build_date"
    ;;
  --json)
    printf '{"version":"%s","baseVersion":"%s","build":"%s","commit":"%s","shortHash":"%s","buildDate":"%s"}\n' \
      "$version" "$base_version" "$build" "$commit" "$short_hash" "$build_date"
    ;;
  --python)
    if [ -z "${2:-}" ]; then
      echo "usage: buildinfo.sh --python FILE" >&2
      exit 2
    fi
    out="$2"
    printf 'VERSION = "%s"\nBASE_VERSION = "%s"\nBUILD_NUMBER = "%s"\nCOMMIT_HASH = "%s"\nBUILD_DATE = "%s"\n' \
      "$version" "$base_version" "$build" "$commit" "$build_date" >"$out"
    ;;
  *)
    echo "usage: buildinfo.sh [--version|--ldflags|--env|--json|--python FILE]" >&2
    exit 2
    ;;
esac
