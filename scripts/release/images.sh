#!/usr/bin/env bash
# Builds HUGO container images once per commit, optionally pushes multi-arch
# images by digest to Artifact Registry and signs every pushed digest with
# cosign, then writes dist/release.json.
#
# Usage:
#   scripts/release/images.sh [--push] [--images csv] [--out FILE]
#     [--repo IMAGE_REPO] [--project GCP_PROJECT] [--region GCP_REGION]
#     [--ar-repo REPO_ID] [--platforms linux/amd64,linux/arm64]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="${BUILDINFO_ROOT:-$(cd "$SCRIPT_DIR/../.." && pwd)}"
BUILDINFO_SCRIPT="$REPO_ROOT/scripts/buildinfo.sh"

ALL_IMAGES=(hugo-cloud hugod hugo-boxd hugo-fakes hugo-healthshim hugo-otel-collector web)

push_mode="${PUSH:-0}"
out_file="${RELEASE_JSON:-$REPO_ROOT/dist/release.json}"
image_repo="${IMAGE_REPO:-}"
gcp_project="${PROJECT:-${GCP_PROJECT_ID:-}}"
gcp_region="${REGION:-${GCP_REGION:-us-central1}}"
ar_repo="${AR_REPO:-hugo}"
platforms="${PLATFORMS:-linux/amd64,linux/arm64}"
images_csv="${IMAGES:-}"
docker_bin="${DOCKER_BIN:-docker}"
cosign_bin="${COSIGN_BIN:-cosign}"
cosign_key="${COSIGN_KEY:-}"
concurrency="${IMAGE_BUILD_CONCURRENCY:-1}"

if [[ ! "$concurrency" =~ ^[1-9][0-9]*$ ]]; then
  echo "error: IMAGE_BUILD_CONCURRENCY must be a positive integer (got '$concurrency')" >&2
  exit 2
fi

usage() {
  cat >&2 <<'EOF'
usage: scripts/release/images.sh [--push] [--images csv] [--out FILE]
       [--repo IMAGE_REPO] [--project GCP_PROJECT] [--region GCP_REGION]
       [--ar-repo REPO_ID] [--platforms linux/amd64,linux/arm64]
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --push)
      push_mode=1
      shift
      ;;
    --no-push)
      push_mode=0
      shift
      ;;
    --images)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      images_csv="$2"
      shift 2
      ;;
    --out)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      out_file="$2"
      shift 2
      ;;
    --repo)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      image_repo="$2"
      shift 2
      ;;
    --project)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      gcp_project="$2"
      shift 2
      ;;
    --region)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      gcp_region="$2"
      shift 2
      ;;
    --ar-repo)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      ar_repo="$2"
      shift 2
      ;;
    --platforms)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      platforms="$2"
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

if [ "$push_mode" != "0" ] && [ "$push_mode" != "1" ]; then
  echo "error: PUSH must be 0 or 1 (got '$push_mode')" >&2
  exit 2
fi

is_valid_image() {
  local candidate="$1" img
  for img in "${ALL_IMAGES[@]}"; do
    if [ "$img" = "$candidate" ]; then
      return 0
    fi
  done
  return 1
}

selected_images=()
if [ -n "$images_csv" ]; then
  IFS=',' read -r -a raw_images <<<"$images_csv"
  for img in "${raw_images[@]}"; do
    img="${img#"${img%%[![:space:]]*}"}"
    img="${img%"${img##*[![:space:]]}"}"
    [ -n "$img" ] || continue
    if ! is_valid_image "$img"; then
      echo "error: unknown image '$img' (valid: ${ALL_IMAGES[*]})" >&2
      exit 2
    fi
    already=0
    for seen in "${selected_images[@]+"${selected_images[@]}"}"; do
      if [ "$seen" = "$img" ]; then
        already=1
        break
      fi
    done
    if [ "$already" -eq 0 ]; then
      selected_images+=("$img")
    fi
  done
  if [ "${#selected_images[@]}" -eq 0 ]; then
    echo "error: --images resolved to an empty image list" >&2
    exit 2
  fi
else
  selected_images=("${ALL_IMAGES[@]}")
fi

if [ ! -x "$BUILDINFO_SCRIPT" ]; then
  echo "error: buildinfo script not found or not executable: $BUILDINFO_SCRIPT" >&2
  exit 1
fi

# Evaluate scripts/buildinfo.sh once so every image shares one immutable stamp.
# Honor explicit VERSION from CI's version job after verifying it matches buildinfo.sh.
caller_version="${VERSION:-}"
build_env="$(BUILDINFO_ROOT="$REPO_ROOT" "$BUILDINFO_SCRIPT" --env)"
computed_version=""
base_version=""
build_number=""
commit_hash=""
build_date=""
while IFS='=' read -r k v; do
  case "$k" in
    VERSION) computed_version="$v" ;;
    BASE_VERSION) base_version="$v" ;;
    BUILD_NUMBER) build_number="$v" ;;
    COMMIT_HASH) commit_hash="$v" ;;
    BUILD_DATE) build_date="$v" ;;
  esac
done <<<"$build_env"

if [ -z "$computed_version" ] || [ -z "$base_version" ] || [ -z "$build_number" ] || [ -z "$commit_hash" ] || [ -z "$build_date" ]; then
  echo "error: incomplete buildinfo output from $BUILDINFO_SCRIPT" >&2
  exit 1
fi
if [[ ! "$build_number" =~ ^[0-9]+$ ]]; then
  echo "error: BUILD_NUMBER must be a non-negative integer (got '$build_number')" >&2
  exit 1
fi

version="$computed_version"
if [ -n "$caller_version" ] && [ "$caller_version" != "$computed_version" ]; then
  echo "error: VERSION mismatch: env VERSION='$caller_version' != buildinfo.sh '$computed_version'" >&2
  exit 1
fi

if [ "$commit_hash" = "unknown" ]; then
  short_hash="dev"
else
  short_hash="${commit_hash:0:9}"
fi

if [ "$push_mode" = "1" ]; then
  if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$ ]]; then
    echo "error: PUSH=1 requires a 5-part commit-stamped version matching ^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9a-f]{9}$ (got '$version')" >&2
    exit 1
  fi
  if [ -z "$image_repo" ]; then
    if [ -z "$gcp_project" ]; then
      echo "error: PUSH=1 requires --repo IMAGE_REPO or --project GCP_PROJECT (with optional --region)" >&2
      exit 2
    fi
    if [[ ! "$gcp_project" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
      echo "error: invalid GCP project ID '$gcp_project'" >&2
      exit 2
    fi
    if [[ ! "$gcp_region" =~ ^[a-z]+-[a-z]+[0-9]+$ ]]; then
      echo "error: invalid GCP region '$gcp_region'" >&2
      exit 2
    fi
    image_repo="${gcp_region}-docker.pkg.dev/${gcp_project}/${ar_repo}"
  fi
else
  if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
    echo "error: invalid 5-part version '$version'" >&2
    exit 1
  fi
  if [ -z "$image_repo" ]; then
    if [ -n "$gcp_project" ]; then
      image_repo="${gcp_region}-docker.pkg.dev/${gcp_project}/${ar_repo}"
    else
      image_repo="hugo-local"
    fi
  fi
fi

image_repo="${image_repo%/}"

if ! command -v "$docker_bin" >/dev/null 2>&1; then
  echo "error: docker CLI not found on PATH ('$docker_bin')" >&2
  exit 1
fi

if [ "$push_mode" = "1" ]; then
  if ! command -v "$cosign_bin" >/dev/null 2>&1; then
    echo "error: cosign CLI not found on PATH ('$cosign_bin'); required for PUSH=1 signing" >&2
    exit 1
  fi
fi

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-images.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

extract_metadata_digest() {
  local meta_file="$1"
  python3 - "$meta_file" <<'PY'
import json, re, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    data = json.load(f)
digest = data.get("containerimage.digest", "")
if not isinstance(digest, str) or not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
    sys.exit(f"missing or invalid containerimage.digest in metadata: {digest!r}")
print(digest)
PY
}

normalize_sha256_digest() {
  local raw="$1"
  raw="$(tr -d '[:space:]' <<<"$raw" | tr '[:upper:]' '[:lower:]')"
  if [[ "$raw" =~ ^[0-9a-f]{64}$ ]]; then
    raw="sha256:${raw}"
  fi
  if [[ ! "$raw" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    echo "error: invalid image digest '$raw'" >&2
    return 1
  fi
  printf '%s\n' "$raw"
}

build_one_image() {
  local name="$1"
  local dockerfile=""
  local extra_build_args=()
  if [ "$name" = "web" ]; then
    dockerfile="$REPO_ROOT/deploy/docker/web.Dockerfile"
  elif [ "$name" = "hugo-otel-collector" ]; then
    dockerfile="$REPO_ROOT/deploy/docker/otel.Dockerfile"
  else
    dockerfile="$REPO_ROOT/deploy/docker/go.Dockerfile"
    extra_build_args+=(--build-arg "BIN=${name}")
  fi

  if [ ! -f "$dockerfile" ]; then
    echo "error: Dockerfile not found for image '$name': $dockerfile" >&2
    return 1
  fi

  local tag_ref="${image_repo}/${name}:${version}"
  local digest=""
  local digest_ref=""

  if [ "$push_mode" = "1" ]; then
    local meta_file="$work_dir/${name}.metadata.json"
    "$docker_bin" buildx build \
      --platform "$platforms" \
      --file "$dockerfile" \
      "${extra_build_args[@]+"${extra_build_args[@]}"}" \
      --build-arg "VERSION=${version}" \
      --build-arg "BASE_VERSION=${base_version}" \
      --build-arg "BUILD_NUMBER=${build_number}" \
      --build-arg "COMMIT_HASH=${commit_hash}" \
      --build-arg "BUILD_DATE=${build_date}" \
      --tag "$tag_ref" \
      --push \
      --metadata-file "$meta_file" \
      "$REPO_ROOT"

    if [ ! -s "$meta_file" ]; then
      echo "error: buildx did not write metadata file for image '$name': $meta_file" >&2
      return 1
    fi
    digest="$(extract_metadata_digest "$meta_file")"
    digest_ref="${image_repo}/${name}@${digest}"
  else
    local iid_file="$work_dir/${name}.iid"
    "$docker_bin" build \
      --file "$dockerfile" \
      "${extra_build_args[@]+"${extra_build_args[@]}"}" \
      --build-arg "VERSION=${version}" \
      --build-arg "BASE_VERSION=${base_version}" \
      --build-arg "BUILD_NUMBER=${build_number}" \
      --build-arg "COMMIT_HASH=${commit_hash}" \
      --build-arg "BUILD_DATE=${build_date}" \
      --tag "$tag_ref" \
      --iidfile "$iid_file" \
      "$REPO_ROOT"

    local raw_id=""
    if [ -s "$iid_file" ]; then
      raw_id="$(cat "$iid_file")"
    else
      raw_id="$("$docker_bin" image inspect --format '{{.Id}}' "$tag_ref")"
    fi
    digest="$(normalize_sha256_digest "$raw_id")"
    digest_ref="${image_repo}/${name}@${digest}"
  fi

  printf '%s=%s\n' "$name" "$digest_ref" >"$work_dir/${name}.record"
}

image_records=()

if [ "$concurrency" -le 1 ] || [ "${#selected_images[@]}" -le 1 ]; then
  for name in "${selected_images[@]}"; do
    build_one_image "$name"
    rec="$(cat "$work_dir/${name}.record")"
    if [ "$push_mode" = "1" ]; then
      digest_ref="${rec#*=}"
      if [ -n "$cosign_key" ]; then
        "$cosign_bin" sign --yes --key "$cosign_key" "$digest_ref"
      else
        "$cosign_bin" sign --yes "$digest_ref"
      fi
    fi
    image_records+=("$rec")
  done
else
  printf 'building %d images with concurrency=%d\n' "${#selected_images[@]}" "$concurrency"
  active_pids=()
  active_names=()
  failed_images=()

  reap_finished() {
    local still_pids=() still_names=() i pid iname rc
    for i in "${!active_pids[@]}"; do
      pid="${active_pids[$i]}"
      iname="${active_names[$i]}"
      if kill -0 "$pid" 2>/dev/null; then
        still_pids+=("$pid")
        still_names+=("$iname")
      else
        rc=0
        wait "$pid" || rc=$?
        if [ "$rc" -ne 0 ]; then
          echo "error: image build failed for '${iname}' (exit ${rc}):" >&2
          cat "$work_dir/${iname}.log" >&2 || true
          failed_images+=("$iname")
        else
          printf '[images] built %s\n' "$iname"
        fi
      fi
    done
    active_pids=("${still_pids[@]+"${still_pids[@]}"}")
    active_names=("${still_names[@]+"${still_names[@]}"}")
  }

  for name in "${selected_images[@]}"; do
    while [ "${#active_pids[@]}" -ge "$concurrency" ]; do
      sleep 1
      reap_finished
    done
    printf '[images] starting %s\n' "$name"
    build_one_image "$name" >"$work_dir/${name}.log" 2>&1 &
    active_pids+=("$!")
    active_names+=("$name")
  done

  while [ "${#active_pids[@]}" -gt 0 ]; do
    sleep 1
    reap_finished
  done

  if [ "${#failed_images[@]}" -gt 0 ]; then
    echo "error: image builds failed: ${failed_images[*]}" >&2
    exit 1
  fi

  for name in "${selected_images[@]}"; do
    rec="$(cat "$work_dir/${name}.record")"
    if [ "$push_mode" = "1" ]; then
      digest_ref="${rec#*=}"
      printf '[images] signing %s\n' "$name"
      if [ -n "$cosign_key" ]; then
        "$cosign_bin" sign --yes --key "$cosign_key" "$digest_ref"
      else
        "$cosign_bin" sign --yes "$digest_ref"
      fi
    fi
    image_records+=("$rec")
  done
fi

out_parent="$(dirname "$out_file")"
mkdir -p "$out_parent"
tmp_out="$(mktemp "${out_parent}/.release.json.XXXXXX")"

python3 - "$tmp_out" "$version" "$base_version" "$build_number" "$commit_hash" "$short_hash" "$build_date" "$push_mode" "${image_records[@]}" <<'PY'
import json
import sys

out_path, version, base_ver, build_num, commit, short_hash, build_date, push_mode = sys.argv[1:9]
images = {}
for item in sys.argv[9:]:
    name, ref = item.split("=", 1)
    images[name] = ref

payload = {
    "version": version,
    "baseVersion": base_ver,
    "build": int(build_num),
    "commit": commit,
    "shortHash": short_hash,
    "buildDate": build_date,
    "signed": push_mode == "1",
    "images": dict(sorted(images.items())),
}

with open(out_path, "w", encoding="utf-8") as f:
    json.dump(payload, f, indent=2)
    f.write("\n")
PY

chmod 0644 "$tmp_out"
mv -f "$tmp_out" "$out_file"

printf 'wrote %s (version=%s, push=%s, images=%d)\n' "$out_file" "$version" "$push_mode" "${#image_records[@]}"
