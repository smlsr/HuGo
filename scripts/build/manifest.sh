#!/usr/bin/env bash
# Writes deterministic dist/build.json with stamped build metadata and binary SHA-256 digests.
# Usage: scripts/build/manifest.sh [--dist DIR] [--out FILE] [--os GOOS] [--arch GOARCH]
#        [--version VER --build NUM --commit SHA --build-date RFC3339] [BIN ...]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="${BUILDINFO_ROOT:-$(cd "$SCRIPT_DIR/../.." && pwd)}"
BUILDINFO_SCRIPT="$SCRIPT_DIR/../buildinfo.sh"

VALID_BINS=(hugo hugo-boxd hugo-cloud hugo-fakes hugo-healthshim hugod)

dist_dir="$ROOT/dist"
out_file=""
target_os=""
target_arch=""
arg_version=""
arg_build=""
arg_commit=""
arg_build_date=""
requested_bins=()

usage() {
  echo "usage: scripts/build/manifest.sh [--dist DIR] [--out FILE] [--os GOOS] [--arch GOARCH] [--version VER --build NUM --commit SHA --build-date RFC3339] [BIN ...]" >&2
}

is_valid_bin() {
  local candidate="$1"
  local b
  for b in "${VALID_BINS[@]}"; do
    if [ "$b" = "$candidate" ]; then
      return 0
    fi
  done
  return 1
}

compute_sha256() {
  local file="$1"
  local digest=""
  if command -v sha256sum >/dev/null 2>&1; then
    digest="$(sha256sum "$file" | awk '{print tolower($1)}')"
  elif command -v shasum >/dev/null 2>&1; then
    digest="$(shasum -a 256 "$file" | awk '{print tolower($1)}')"
  elif command -v openssl >/dev/null 2>&1; then
    digest="$(openssl dgst -sha256 "$file" | awk '{print tolower($NF)}')"
  else
    echo "error: neither sha256sum, shasum, nor openssl found on PATH" >&2
    return 1
  fi
  if [[ ! "$digest" =~ ^[0-9a-f]{64}$ ]]; then
    echo "error: invalid sha256 digest '$digest' for $file" >&2
    return 1
  fi
  printf '%s\n' "$digest"
}

json_escape() {
  local s="$1"
  s="${s//\\/\\\\}"
  s="${s//\"/\\\"}"
  s="${s//$'\t'/\\t}"
  s="${s//$'\r'/\\r}"
  s="${s//$'\n'/\\n}"
  printf '%s' "$s"
}

while [ $# -gt 0 ]; do
  case "$1" in
    --dist)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      dist_dir="$2"
      shift 2
      ;;
    --out)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      out_file="$2"
      shift 2
      ;;
    --os)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      target_os="$2"
      shift 2
      ;;
    --arch)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      target_arch="$2"
      shift 2
      ;;
    --version)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      arg_version="$2"
      shift 2
      ;;
    --build)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      arg_build="$2"
      shift 2
      ;;
    --commit)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      arg_commit="$2"
      shift 2
      ;;
    --build-date)
      if [ $# -lt 2 ] || [ -z "$2" ]; then usage; exit 2; fi
      arg_build_date="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    --)
      shift
      while [ $# -gt 0 ]; do
        requested_bins+=("$1")
        shift
      done
      ;;
    -*)
      echo "error: unknown flag '$1'" >&2
      usage
      exit 2
      ;;
    *)
      requested_bins+=("$1")
      shift
      ;;
  esac
done

if [ -z "$out_file" ]; then
  out_file="$dist_dir/build.json"
fi

if [ -n "$arg_version" ] || [ -n "$arg_build" ] || [ -n "$arg_commit" ] || [ -n "$arg_build_date" ]; then
  if [ -z "$arg_version" ] || [ -z "$arg_build" ] || [ -z "$arg_commit" ] || [ -z "$arg_build_date" ]; then
    echo "error: --version, --build, --commit, and --build-date must be specified together" >&2
    exit 2
  fi
  version="$arg_version"
  build_num="$arg_build"
  commit_hash="$arg_commit"
  build_date="$arg_build_date"
else
  build_env="$(BUILDINFO_ROOT="$ROOT" "$BUILDINFO_SCRIPT" --env)"
  version=""
  build_num=""
  commit_hash=""
  build_date=""
  while IFS='=' read -r k v; do
    case "$k" in
      VERSION) version="$v" ;;
      BUILD_NUMBER) build_num="$v" ;;
      COMMIT_HASH) commit_hash="$v" ;;
      BUILD_DATE) build_date="$v" ;;
    esac
  done <<<"$build_env"
fi

if [ -z "$version" ] || [ -z "$build_num" ] || [ -z "$commit_hash" ] || [ -z "$build_date" ]; then
  echo "error: incomplete buildinfo output from $BUILDINFO_SCRIPT" >&2
  exit 1
fi

records=()

if [ "${#requested_bins[@]}" -gt 0 ]; then
  go_bin="${GO:-go}"
  if [ -z "$target_os" ]; then
    target_os="${GOOS:-$("$go_bin" env GOOS)}"
  fi
  if [ -z "$target_arch" ]; then
    target_arch="${GOARCH:-$("$go_bin" env GOARCH)}"
  fi
  ext=""
  if [ "$target_os" = "windows" ]; then
    ext=".exe"
  fi
  for bin in "${requested_bins[@]}"; do
    if ! is_valid_bin "$bin"; then
      echo "error: unknown binary '$bin' (valid: ${VALID_BINS[*]})" >&2
      exit 1
    fi
    bin_path="$dist_dir/${target_os}_${target_arch}/${bin}${ext}"
    if [ ! -f "$bin_path" ]; then
      echo "error: built binary not found: $bin_path" >&2
      exit 1
    fi
    records+=("${bin}"$'\t'"${target_os}"$'\t'"${target_arch}"$'\t'"${bin_path}")
  done
else
  platform_dirs=()
  if [ -n "$target_os" ] && [ -n "$target_arch" ]; then
    if [ -d "$dist_dir/${target_os}_${target_arch}" ]; then
      platform_dirs+=("$dist_dir/${target_os}_${target_arch}")
    fi
  elif [ -n "$target_os" ] || [ -n "$target_arch" ]; then
    echo "error: --os and --arch must be specified together when auto-discovering binaries" >&2
    exit 2
  elif [ -d "$dist_dir" ]; then
    while IFS= read -r d; do
      [ -n "$d" ] && platform_dirs+=("$d")
    done < <(find "$dist_dir" -mindepth 1 -maxdepth 1 -type d -name '*_*' | LC_ALL=C sort)
  fi

  for pdir in "${platform_dirs[@]+"${platform_dirs[@]}"}"; do
    base="$(basename "$pdir")"
    p_os="${base%%_*}"
    p_arch="${base#*_}"
    if [ -z "$p_os" ] || [ -z "$p_arch" ] || [ "$p_os" = "$base" ]; then
      continue
    fi
    if [[ ! "$p_os" =~ ^[a-z0-9]+$ ]] || [[ ! "$p_arch" =~ ^[a-z0-9]+$ ]]; then
      continue
    fi
    ext=""
    if [ "$p_os" = "windows" ]; then
      ext=".exe"
    fi
    for bin in "${VALID_BINS[@]}"; do
      bin_path="$pdir/${bin}${ext}"
      if [ -f "$bin_path" ]; then
        records+=("${bin}"$'\t'"${p_os}"$'\t'"${p_arch}"$'\t'"${bin_path}")
      fi
    done
  done
fi

if [ "${#records[@]}" -eq 0 ]; then
  echo "error: no built binaries found in $dist_dir" >&2
  exit 1
fi

sorted_records=()
while IFS= read -r rec; do
  [ -n "$rec" ] && sorted_records+=("$rec")
done < <(printf '%s\n' "${records[@]}" | LC_ALL=C sort -u)

out_parent="$(dirname "$out_file")"
mkdir -p "$out_parent"
tmp_file="$(mktemp "${out_parent}/.build.json.XXXXXX")"
trap 'rm -f "$tmp_file"' EXIT

{
  printf '{\n'
  printf '  "version": "%s",\n' "$(json_escape "$version")"
  printf '  "build": "%s",\n' "$(json_escape "$build_num")"
  printf '  "commit": "%s",\n' "$(json_escape "$commit_hash")"
  printf '  "buildDate": "%s",\n' "$(json_escape "$build_date")"
  printf '  "binaries": [\n'

  total="${#sorted_records[@]}"
  idx=0
  for rec in "${sorted_records[@]}"; do
    IFS=$'\t' read -r b_name b_os b_arch b_path <<<"$rec"
    sha="$(compute_sha256 "$b_path")"
    idx=$((idx + 1))
    comma=","
    if [ "$idx" -eq "$total" ]; then
      comma=""
    fi
    printf '    {\n'
    printf '      "name": "%s",\n' "$(json_escape "$b_name")"
    printf '      "os": "%s",\n' "$(json_escape "$b_os")"
    printf '      "arch": "%s",\n' "$(json_escape "$b_arch")"
    printf '      "sha256": "%s"\n' "$(json_escape "$sha")"
    printf '    }%s\n' "$comma"
  done

  printf '  ]\n'
  printf '}\n'
} >"$tmp_file"

chmod 0644 "$tmp_file"
mv -f "$tmp_file" "$out_file"
trap - EXIT
