#!/usr/bin/env bash
# Uploads a validated release.json to gs://<bucket>/releases/<version>/release.json
# and writes immutable pointer objects releases/by-build/<build> and
# releases/by-hash/<shortHash> plus monotonically advancing releases/latest.
#
# Refuses to overwrite an already-indexed commit, version, or build number and
# prints the existing version (AC-3).
#
# Usage:
#   scripts/release/index.sh [--file dist/release.json] [--bucket <bucket|gs://bucket>]
#     [--local-dir <dir>]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="${BUILDINFO_ROOT:-$(cd "$SCRIPT_DIR/../.." && pwd)}"

release_file="${RELEASE_JSON:-$REPO_ROOT/dist/release.json}"
bucket="${RELEASE_BUCKET:-}"
local_dir="${RELEASE_INDEX_LOCAL_DIR:-}"
gcloud_bin="${GCLOUD_BIN:-gcloud}"
cli_bucket=0
cli_local_dir=0

usage() {
  cat >&2 <<'EOF'
usage: scripts/release/index.sh [--file dist/release.json] [--bucket <bucket|gs://bucket>] [--local-dir <dir>]
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --file)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      release_file="$2"
      shift 2
      ;;
    --bucket)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      bucket="$2"
      cli_bucket=1
      shift 2
      ;;
    --local-dir)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      local_dir="$2"
      cli_local_dir=1
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument '$1'" >&2
      usage
      exit 2
      ;;
  esac
done

if [ "$cli_bucket" = "1" ] && [ "$cli_local_dir" = "1" ]; then
  echo "error: specify either --bucket or --local-dir, not both" >&2
  exit 2
fi
if [ "$cli_bucket" = "1" ]; then
  local_dir=""
elif [ "$cli_local_dir" = "1" ]; then
  bucket=""
fi

if [ ! -r "$release_file" ]; then
  echo "error: release manifest not found or unreadable: $release_file" >&2
  exit 1
fi

# Validate release.json schema, strict 5-part non-.dev version regex, and all 6 digest image refs.
parsed_meta="$(python3 - "$release_file" <<'PY'
import json, re, sys

REQUIRED_IMAGES = (
    "hugo-cloud",
    "hugod",
    "hugo-boxd",
    "hugo-fakes",
    "hugo-healthshim",
    "web",
)

with open(sys.argv[1], "r", encoding="utf-8") as f:
    try:
        data = json.load(f)
    except json.JSONDecodeError as e:
        sys.exit(f"error: invalid JSON in {sys.argv[1]}: {e}")

if not isinstance(data, dict):
    sys.exit("error: release.json top-level must be a JSON object")

version = data.get("version")
build = data.get("build")
commit = data.get("commit")
images = data.get("images")

if not isinstance(version, str) or not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}", version):
    sys.exit(f"error: release.json version {version!r} does not match ^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9a-f]{{9}}$")

parts = version.split(".")
ver_build = parts[3]
ver_short = parts[4]

if not isinstance(build, int) or isinstance(build, bool) or build < 0:
    sys.exit(f"error: release.json build {build!r} must be a non-negative integer")
if str(build) != ver_build:
    sys.exit(f"error: release.json build {build!r} disagrees with version build segment {ver_build!r}")

if not isinstance(commit, str) or not re.fullmatch(r"[0-9a-f]{40}", commit):
    sys.exit(f"error: release.json commit {commit!r} must be a 40-char lowercase hex SHA")
if commit[:9] != ver_short:
    sys.exit(f"error: release.json commit prefix {commit[:9]!r} disagrees with version shortHash {ver_short!r}")

if not isinstance(images, dict):
    sys.exit("error: release.json images must be a JSON object")

missing = [name for name in REQUIRED_IMAGES if name not in images]
if missing:
    sys.exit(f"error: release.json missing required images: {', '.join(missing)}")

for name, ref in images.items():
    if not isinstance(ref, str) or not re.search(r"@sha256:[0-9a-f]{64}$", ref):
        sys.exit(f"error: image {name!r} reference {ref!r} must end with @sha256:<64 lowercase hex>")

print(f"{version}\t{build}\t{commit}\t{ver_short}")
PY
)"

IFS=$'\t' read -r version build_num commit_hash short_hash <<<"$parsed_meta"

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-index.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

canonical_rel="releases/${version}/release.json"
by_hash_rel="releases/by-hash/${short_hash}"
by_build_rel="releases/by-build/${build_num}"
latest_rel="releases/latest"

pointer_file="$work_dir/pointer.json"
python3 - "$pointer_file" "$version" "$build_num" "$commit_hash" "$short_hash" "$canonical_rel" <<'PY'
import json, sys
out_path, version, build_num, commit_hash, short_hash, canonical_rel = sys.argv[1:7]
payload = {
    "version": version,
    "build": int(build_num),
    "commit": commit_hash,
    "shortHash": short_hash,
    "release": canonical_rel,
}
with open(out_path, "w", encoding="utf-8") as f:
    json.dump(payload, f, indent=2)
    f.write("\n")
PY

redact_stderr() {
  python3 -c '
import re, sys
text = sys.stdin.read()
text = re.sub(r"(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+", "Bearer <redacted-token>", text)
text = re.sub(r"\bya29\.[A-Za-z0-9._-]+", "<redacted-token>", text)
text = re.sub(r"(?i)\b(access_token|id_token|refresh_token)(\s*[:=]\s*[\x27\"]?)[A-Za-z0-9._~+/=-]+", r"\1\2<redacted-token>", text)
text = re.sub(r"\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b", "<redacted-email>", text)
sys.stdout.write(text)
'
}

extract_existing_version() {
  local raw="$1"
  python3 - "$raw" <<'PY'
import json, sys
raw = sys.argv[1].strip()
if not raw:
    print("")
    sys.exit(0)
try:
    obj = json.loads(raw)
    if isinstance(obj, dict) and isinstance(obj.get("version"), str):
        print(obj["version"])
        sys.exit(0)
except json.JSONDecodeError:
    pass
print(raw.splitlines()[0].strip())
PY
}

# Compare two 5-part release versions by (major, minor, rel, build).
# Prints: "ge" if incoming >= current, "lt" if incoming < current, "invalid" if unparseable.
compare_release_versions() {
  local incoming="$1" current="$2"
  python3 - "$incoming" "$current" <<'PY'
import re, sys

def key(v: str):
    m = re.fullmatch(r"([0-9]+)\.([0-9]+)\.([0-9]+)\.([0-9]+)\.[0-9a-f]{9}", (v or "").strip())
    if not m:
        return None
    return tuple(int(g) for g in m.groups())

k_in = key(sys.argv[1])
k_cur = key(sys.argv[2])
if k_in is None or k_cur is None:
    print("invalid")
elif k_in >= k_cur:
    print("ge")
else:
    print("lt")
PY
}

is_not_found_err() {
  local file="$1" uri="${2:-}" bucket_uri="${3:-}"
  python3 - "$file" "$uri" "$bucket_uri" <<'PY'
import re, sys, urllib.parse
err = open(sys.argv[1], encoding="utf-8", errors="replace").read()
for token in (sys.argv[2], sys.argv[3]):
    if token:
        err = err.replace(token, "<uri>")
        if token.startswith("gs://") and "/" in token[5:]:
            b, obj = token[5:].split("/", 1)
            err = err.replace(f"gs://{b}/{urllib.parse.quote(obj, safe='')}", "<uri>")
if re.search(r"The specified bucket does not exist|No such bucket", err, re.I):
    sys.exit(1)
if re.search(r"matched no objects|No URLs matched|HTTPError 404|status[=: ]*404|not found[: ]*404|\b404\b[^0-9]*not found|NotFoundException|The specified key does not exist", err, re.I):
    sys.exit(0)
sys.exit(1)
PY
}

is_precondition_err() {
  local file="$1"
  grep -qiE 'HTTPError 412|status[=: ]*412|PreconditionFailed|pre-?conditions?.*did not hold|conditionNotMet|pre-?condition[^0-9]*412|412[^0-9]*pre-?condition' "$file"
}

err_file="$work_dir/op.err"
read_out="$work_dir/read.out"
gen_out="$work_dir/gen.out"
latest_status="updated"

# Backend mode: --local-dir (offline/filesystem mirror) vs GCS via gcloud storage.
if [ -n "$local_dir" ]; then
  read_obj_to_file() {
    local rel="$1" dst="$2"
    : > "$err_file"
    : > "$dst"
    if [ -f "${local_dir}/${rel}" ]; then
      cp "${local_dir}/${rel}" "$dst"
      return 0
    fi
    return 1
  }
  write_obj_once() {
    local src="$1" rel="$2"
    local dst="${local_dir}/${rel}"
    : > "$err_file"
    mkdir -p "$(dirname "$dst")" 2>"$err_file" || return 1
    if ( set -o noclobber; cat "$src" > "$dst" ) 2>"$err_file"; then
      chmod 0644 "$dst"
      return 0
    fi
    return 1
  }
  advance_latest_pointer() {
    local src="$1" rel="$2"
    local dst="${local_dir}/${rel}"
    mkdir -p "$(dirname "$dst")"
    if read_obj_to_file "$rel" "$read_out"; then
      local cur_ver cmp
      cur_ver="$(extract_existing_version "$(cat "$read_out")")"
      cmp="$(compare_release_versions "$version" "$cur_ver")"
      if [ "$cmp" = "lt" ]; then
        latest_status="kept:${cur_ver}"
        return 0
      elif [ "$cmp" = "invalid" ]; then
        printf 'error: existing %s/%s has unparseable version %s\n' "$target_prefix" "$rel" "$cur_ver" >&2
        exit 1
      fi
    fi
    local tmp
    tmp="$(mktemp "$(dirname "$dst")/.tmp.XXXXXX")"
    cp "$src" "$tmp"
    chmod 0644 "$tmp"
    mv -f "$tmp" "$dst"
    latest_status="updated"
  }
  target_prefix="${local_dir%/}"
else
  if [ -z "$bucket" ]; then
    echo "error: --bucket <bucket|gs://bucket> (or RELEASE_BUCKET) is required" >&2
    exit 2
  fi
  bucket="${bucket#gs://}"
  bucket="${bucket%/}"
  if [[ ! "$bucket" =~ ^[a-z0-9][a-z0-9._-]{1,220}[a-z0-9]$ ]]; then
    echo "error: invalid GCS bucket name '$bucket'" >&2
    exit 2
  fi
  if ! command -v "$gcloud_bin" >/dev/null 2>&1; then
    echo "error: gcloud CLI not found on PATH ('$gcloud_bin')" >&2
    exit 1
  fi

  # Verify releases bucket exists and is accessible up-front so downstream object
  # lookups cleanly separate missing objects from missing buckets or auth errors
  # regardless of substrings (such as "bucket" or "401") inside the bucket name.
  : > "$err_file"
  if ! "$gcloud_bin" storage buckets describe "gs://${bucket}" --format='value(name)' >/dev/null 2>"$err_file"; then
    printf 'error: releases bucket gs://%s is missing or inaccessible:\n' "$bucket" >&2
    redact_stderr < "$err_file" >&2
    exit 1
  fi

  read_obj_to_file() {
    local rel="$1" dst="$2"
    local uri="gs://${bucket}/${rel}"
    : > "$err_file"
    : > "$dst"
    if "$gcloud_bin" storage cat "$uri" >"$dst" 2>"$err_file"; then
      return 0
    fi
    if is_not_found_err "$err_file" "$uri" "gs://${bucket}"; then
      return 1
    fi
    printf 'error: failed to read %s:\n' "$uri" >&2
    redact_stderr < "$err_file" >&2
    exit 1
  }
  write_obj_once() {
    local src="$1" rel="$2"
    : > "$err_file"
    "$gcloud_bin" storage cp --if-generation-match=0 --content-type=application/json \
      "$src" "gs://${bucket}/${rel}" >/dev/null 2>"$err_file"
  }
  advance_latest_pointer() {
    local src="$1" rel="$2"
    local uri="gs://${bucket}/${rel}"
    local max_attempts=8 attempt=1
    while [ "$attempt" -le "$max_attempts" ]; do
      : > "$err_file"
      : > "$gen_out"
      local target_gen=""
      if "$gcloud_bin" storage objects describe "$uri" --format='value(generation)' >"$gen_out" 2>"$err_file"; then
        target_gen="$(tr -d '[:space:]' < "$gen_out")"
        if [[ ! "$target_gen" =~ ^[0-9]+$ ]]; then
          printf 'error: unexpected generation %q for %s\n' "$target_gen" "$uri" >&2
          exit 1
        fi
        if ! read_obj_to_file "$rel" "$read_out"; then
          attempt=$((attempt + 1))
          continue
        fi
        local cur_ver cmp
        cur_ver="$(extract_existing_version "$(cat "$read_out")")"
        cmp="$(compare_release_versions "$version" "$cur_ver")"
        if [ "$cmp" = "lt" ]; then
          latest_status="kept:${cur_ver}"
          return 0
        elif [ "$cmp" = "invalid" ]; then
          printf 'error: existing %s has unparseable version %s\n' "$uri" "$cur_ver" >&2
          exit 1
        fi
      elif is_not_found_err "$err_file" "$uri" "gs://${bucket}"; then
        target_gen="0"
      else
        printf 'error: failed to describe %s:\n' "$uri" >&2
        redact_stderr < "$err_file" >&2
        exit 1
      fi

      : > "$err_file"
      if "$gcloud_bin" storage cp "--if-generation-match=${target_gen}" --content-type=application/json \
        "$src" "$uri" >/dev/null 2>"$err_file"; then
        latest_status="updated"
        return 0
      fi
      if is_precondition_err "$err_file"; then
        attempt=$((attempt + 1))
        continue
      fi
      printf 'error: failed to upload %s:\n' "$uri" >&2
      redact_stderr < "$err_file" >&2
      exit 1
    done
    printf 'error: failed to advance %s after %d precondition-conflict retries\n' "$uri" "$max_attempts" >&2
    exit 1
  }
  target_prefix="gs://${bucket}"
fi

refuse_existing() {
  local reason="$1" body_file="$2"
  local existing_ver
  existing_ver="$(extract_existing_version "$(cat "$body_file")")"
  if [ -z "$existing_ver" ]; then
    existing_ver="unknown"
  fi
  printf 'refusing to overwrite: %s already indexed (existing version: %s)\n' "$reason" "$existing_ver" >&2
  exit 1
}

handle_write_once_failure() {
  local reason="$1" rel="$2"
  local write_err="$work_dir/write.err"
  cp "$err_file" "$write_err" 2>/dev/null || : > "$write_err"
  if read_obj_to_file "$rel" "$read_out"; then
    refuse_existing "$reason" "$read_out"
  fi
  printf 'error: failed to upload %s/%s:\n' "$target_prefix" "$rel" >&2
  if [ -s "$write_err" ]; then
    redact_stderr < "$write_err" >&2
  fi
  exit 1
}

# Pre-flight immutability checks (AC-3): check by-hash, version, and by-build BEFORE any write
# so a duplicate commit never leaves orphaned manifests or mutates pointers.
if read_obj_to_file "$by_hash_rel" "$read_out"; then
  refuse_existing "commit ${short_hash} (${by_hash_rel})" "$read_out"
fi

if read_obj_to_file "$canonical_rel" "$read_out"; then
  refuse_existing "version ${version} (${canonical_rel})" "$read_out"
fi

if read_obj_to_file "$by_build_rel" "$read_out"; then
  refuse_existing "build ${build_num} (${by_build_rel})" "$read_out"
fi

# Atomic create-only writes: upload canonical release.json first so pointers never dangle.
if ! write_obj_once "$release_file" "$canonical_rel"; then
  handle_write_once_failure "version ${version} (${canonical_rel})" "$canonical_rel"
fi

if ! write_obj_once "$pointer_file" "$by_hash_rel"; then
  handle_write_once_failure "commit ${short_hash} (${by_hash_rel})" "$by_hash_rel"
fi

if ! write_obj_once "$pointer_file" "$by_build_rel"; then
  handle_write_once_failure "build ${build_num} (${by_build_rel})" "$by_build_rel"
fi

# Monotonically advance releases/latest via optimistic concurrency (never regresses to an older build).
advance_latest_pointer "$pointer_file" "$latest_rel"

if [[ "$latest_status" == kept:* ]]; then
  printf 'indexed %s -> %s/%s (by-build/%s, by-hash/%s; latest kept at %s)\n' \
    "$version" "$target_prefix" "$canonical_rel" "$build_num" "$short_hash" "${latest_status#kept:}"
else
  printf 'indexed %s -> %s/%s (by-build/%s, by-hash/%s, latest)\n' \
    "$version" "$target_prefix" "$canonical_rel" "$build_num" "$short_hash"
fi
