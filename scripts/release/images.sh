#!/usr/bin/env bash
# Builds HUGO container images once per commit, optionally pushes multi-arch
# images by digest to Artifact Registry and signs every pushed digest with
# cosign, then writes dist/release.json.
#
# Usage:
#   scripts/release/images.sh [--push] [--images csv] [--out FILE]
#     [--repo IMAGE_REPO] [--project GCP_PROJECT] [--region GCP_REGION]
#     [--ar-repo REPO_ID] [--platforms linux/amd64,linux/arm64] [--jobs N]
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
image_build_jobs=""
image_build_jobs_explicit=0
if [ -n "${IMAGE_BUILD_JOBS:-}" ]; then
  image_build_jobs="${IMAGE_BUILD_JOBS}"
  image_build_jobs_explicit=1
elif [ -n "${IMAGE_BUILD_CONCURRENCY:-}" ]; then
  image_build_jobs="${IMAGE_BUILD_CONCURRENCY}"
  image_build_jobs_explicit=1
fi
docker_bin="${DOCKER_BIN:-docker}"
cosign_bin="${COSIGN_BIN:-cosign}"
cosign_key="${COSIGN_KEY:-}"

usage() {
  cat >&2 <<'EOF'
usage: scripts/release/images.sh [--push] [--images csv] [--out FILE]
       [--repo IMAGE_REPO] [--project GCP_PROJECT] [--region GCP_REGION]
       [--ar-repo REPO_ID] [--platforms linux/amd64,linux/arm64] [--jobs N]

Concurrency env vars: IMAGE_BUILD_JOBS or IMAGE_BUILD_CONCURRENCY (overridden by --jobs/-j).
Default auto-scales by free disk space: 4 (>=25 GiB), 2 (10-24 GiB), 1 (<10 GiB).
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
    --jobs|-j)
      [ $# -ge 2 ] && [ -n "$2" ] || { usage; exit 2; }
      image_build_jobs="$2"
      image_build_jobs_explicit=1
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

detect_free_disk_gb() {
  if [ -n "${HUGO_IMAGES_FREE_DISK_GB:-}" ]; then
    if [[ "${HUGO_IMAGES_FREE_DISK_GB}" =~ ^[0-9]+$ ]]; then
      printf '%s\n' "${HUGO_IMAGES_FREE_DISK_GB}"
      return 0
    fi
    return 1
  fi
  local probe_dir="$REPO_ROOT"
  if [ -d /var/lib/docker ] && [ -r /var/lib/docker ]; then
    probe_dir="/var/lib/docker"
  elif [ ! -d "$probe_dir" ]; then
    probe_dir="${TMPDIR:-/tmp}"
  fi
  local avail_kb=""
  avail_kb="$(df -Pk "$probe_dir" 2>/dev/null | awk 'NR==2 {print $4}')" || true
  if [[ "$avail_kb" =~ ^[0-9]+$ ]]; then
    printf '%s\n' "$((avail_kb / 1048576))"
    return 0
  fi
  return 1
}

if [ "$push_mode" != "0" ] && [ "$push_mode" != "1" ]; then
  echo "error: PUSH must be 0 or 1 (got '$push_mode')" >&2
  exit 2
fi
if [ "$image_build_jobs_explicit" -eq 0 ]; then
  image_build_jobs=4
  free_disk_gb=""
  if free_disk_gb="$(detect_free_disk_gb)"; then
    if [ "$free_disk_gb" -lt 10 ]; then
      image_build_jobs=1
      printf '[images] free disk %s GiB (< 10 GiB); auto-capping concurrency to 1 (override via IMAGE_BUILD_JOBS, IMAGE_BUILD_CONCURRENCY, or --jobs)\n' "$free_disk_gb" >&2
    elif [ "$free_disk_gb" -lt 25 ]; then
      image_build_jobs=2
      printf '[images] free disk %s GiB (< 25 GiB); auto-capping concurrency to 2 (override via IMAGE_BUILD_JOBS, IMAGE_BUILD_CONCURRENCY, or --jobs)\n' "$free_disk_gb" >&2
    fi
  fi
fi
if ! [[ "$image_build_jobs" =~ ^[1-9][0-9]*$ ]]; then
  echo "error: IMAGE_BUILD_JOBS/IMAGE_BUILD_CONCURRENCY/--jobs must be a positive integer (got '$image_build_jobs')" >&2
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

dockerfile_for_image() {
  local name="$1"
  if [ "$name" = "web" ]; then
    printf '%s\n' "$REPO_ROOT/deploy/docker/web.Dockerfile"
  elif [ "$name" = "hugo-otel-collector" ]; then
    printf '%s\n' "$REPO_ROOT/deploy/docker/otel.Dockerfile"
  else
    printf '%s\n' "$REPO_ROOT/deploy/docker/go.Dockerfile"
  fi
}

# Fail fast if any requested Dockerfile is missing before launching parallel workers.
for name in "${selected_images[@]}"; do
  dockerfile="$(dockerfile_for_image "$name")"
  if [ ! -f "$dockerfile" ]; then
    echo "error: Dockerfile not found for image '$name': $dockerfile" >&2
    exit 1
  fi
done

build_one_image() {
  local name="$1"
  local record_file="$2"
  local dockerfile extra_build_args=() tag_ref digest digest_ref
  dockerfile="$(dockerfile_for_image "$name")"
  if [ "$name" != "web" ] && [ "$name" != "hugo-otel-collector" ]; then
    extra_build_args+=(--build-arg "BIN=${name}")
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
    DOCKER_BUILDKIT=1 "$docker_bin" build \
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

  printf '%s=%s\n' "$name" "$digest_ref" > "$record_file"
}

fetch_sigstore_id_token() {
  if [ -n "${SIGSTORE_ID_TOKEN:-}" ]; then
    printf '%s' "${SIGSTORE_ID_TOKEN}"
    return 0
  fi
  # GitHub Actions OIDC is detected natively by cosign; do not override it.
  if [ -n "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ]; then
    return 1
  fi
  # Explicit test/override endpoint (for offline unit tests or custom metadata proxies).
  if [ -n "${HUGO_COSIGN_IDENTITY_TOKEN_URL:-}" ] && command -v curl >/dev/null 2>&1; then
    local tok=""
    tok="$(curl -fsSL --max-time 5 -H "Metadata-Flavor: Google" "${HUGO_COSIGN_IDENTITY_TOKEN_URL}" 2>/dev/null | tr -d '\r\n' || true)"
    if [ -n "$tok" ]; then
      printf '%s' "$tok"
      return 0
    fi
  fi
  # Inside Cloud Build or GCE: try IAM Credentials generateIdToken first (works on Cloud Build
  # where /default/identity is not served), then standard GCE /default/identity, then the
  # ephemeral Secret Manager token version staged by gcp-dev-deploy.sh (HUGO_SIGSTORE_TOKEN_SECRET_VERSION).
  if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || [ -n "${CLOUDBUILD_ARTIFACTS_URI:-}" ] || [ -n "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION:-}" ]; then
    local tok=""
    if command -v python3 >/dev/null 2>&1; then
      tok="$(python3 - <<'PYEOF' 2>/dev/null || true
import base64, json, os, sys, urllib.parse, urllib.request

meta_base = os.environ.get("HUGO_GCE_METADATA_BASE", "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default").rstrip("/")
iam_base = os.environ.get("HUGO_IAM_CREDENTIALS_BASE", "https://iamcredentials.googleapis.com/v1").rstrip("/")
sm_base = os.environ.get("HUGO_SECRET_MANAGER_BASE", "https://secretmanager.googleapis.com/v1").rstrip("/")
secret_ver = (os.environ.get("HUGO_SIGSTORE_TOKEN_SECRET_VERSION") or "").strip()

def meta_get(suffix: str) -> str:
    req = urllib.request.Request(f"{meta_base}/{suffix.lstrip('/')}", headers={"Metadata-Flavor": "Google"})
    with urllib.request.urlopen(req, timeout=3) as resp:
        return resp.read().decode("utf-8").strip()

# 1. IAM Credentials API generateIdToken using ambient Cloud Build / GCE access token.
access_tok = ""
try:
    access_tok = str(json.loads(meta_get("token")).get("access_token") or "").strip()
    email = meta_get("email")
    if access_tok and email:
        gen_url = f"{iam_base}/projects/-/serviceAccounts/{urllib.parse.quote(email, safe='')}:generateIdToken"
        greq = urllib.request.Request(
            gen_url,
            data=json.dumps({"audience": "sigstore", "includeEmail": True}).encode("utf-8"),
            headers={"Authorization": f"Bearer {access_tok}", "Content-Type": "application/json"},
            method="POST",
        )
        with urllib.request.urlopen(greq, timeout=10) as resp:
            tok = str(json.loads(resp.read().decode("utf-8")).get("token") or "").strip()
        if tok:
            sys.stdout.write(tok)
            sys.exit(0)
except Exception:
    pass

# 2. Standard GCE metadata /identity endpoint (standard GCE VMs).
try:
    tok = meta_get("identity?audience=sigstore")
    if tok:
        sys.stdout.write(tok)
        sys.exit(0)
except Exception:
    pass

# 3. Ephemeral aud=sigstore OIDC ID token version stored in Secret Manager by gcp-dev-deploy.sh.
if secret_ver and access_tok:
    try:
        surl = f"{sm_base}/{secret_ver.lstrip('/')}:access"
        sreq = urllib.request.Request(surl, headers={"Authorization": f"Bearer {access_tok}"})
        with urllib.request.urlopen(sreq, timeout=15) as resp:
            data = json.loads(resp.read().decode("utf-8")).get("payload", {}).get("data", "")
        tok = base64.b64decode(data).decode("utf-8").strip() if data else ""
        if tok:
            sys.stdout.write(tok)
            sys.exit(0)
    except Exception:
        pass

sys.exit(1)
PYEOF
)"
      if [ -n "$tok" ]; then
        printf '%s' "$tok"
        return 0
      fi
    fi
    if [ -n "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION:-}" ] && command -v "${GCLOUD_BIN:-gcloud}" >/dev/null 2>&1; then
      # Format: projects/<proj>/secrets/<secret>/versions/<ver>
      local sv_proj sv_sec sv_num
      sv_proj="$(printf '%s' "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" | awk -F/ '{print $2}')"
      sv_sec="$(printf '%s' "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" | awk -F/ '{print $4}')"
      sv_num="$(printf '%s' "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" | awk -F/ '{print $6}')"
      if [[ "$sv_proj" =~ ^[0-9]+$ ]] && [ -n "${PROJECT:-${GCP_PROJECT_ID:-}}" ]; then
        sv_proj="${PROJECT:-${GCP_PROJECT_ID:-}}"
      fi
      if [ -n "$sv_proj" ] && [ -n "$sv_sec" ] && [ -n "$sv_num" ] && [[ ! "$sv_proj" =~ ^[0-9]+$ ]]; then
        tok="$("${GCLOUD_BIN:-gcloud}" secrets versions access "$sv_num" --secret="$sv_sec" --project="$sv_proj" 2>/dev/null | tr -d '\r\n' || true)"
      else
        tok="$("${GCLOUD_BIN:-gcloud}" secrets versions access "${HUGO_SIGSTORE_TOKEN_SECRET_VERSION}" 2>/dev/null | tr -d '\r\n' || true)"
      fi
      if [ -n "$tok" ]; then
        printf '%s' "$tok"
        return 0
      fi
    fi
  fi
  # Fallback for non-GCE hosts carrying GCP_SA JSON (mints OIDC ID token with target_audience=sigstore).
  if [ -n "${GCP_SA:-}" ] && command -v python3 >/dev/null 2>&1 && command -v openssl >/dev/null 2>&1; then
    python3 - <<'PYEOF'
import base64, json, os, subprocess, sys, tempfile, time, urllib.parse, urllib.request
raw = (os.environ.get("GCP_SA") or "").strip()
if not raw:
    sys.exit(1)
try:
    if os.path.isfile(raw):
        sa = json.load(open(raw, "r", encoding="utf-8"))
    else:
        try:
            sa = json.loads(raw)
        except Exception:
            sa = json.loads(base64.b64decode(raw).decode("utf-8"))
    def b64u(b: bytes) -> str:
        return base64.urlsafe_b64encode(b).rstrip(b"=").decode("ascii")
    now = int(time.time())
    tok_uri = str(sa.get("token_uri") or "https://oauth2.googleapis.com/token")
    hdr = b64u(json.dumps({"alg": "RS256", "typ": "JWT"}).encode("utf-8"))
    clm = b64u(json.dumps({
        "iss": sa["client_email"],
        "target_audience": "sigstore",
        "aud": tok_uri,
        "iat": now,
        "exp": now + 3600,
    }).encode("utf-8"))
    si = f"{hdr}.{clm}".encode("ascii")
    with tempfile.NamedTemporaryFile("w", delete=False) as kf:
        kf.write(sa["private_key"])
        kp = kf.name
    try:
        os.chmod(kp, 0o600)
        sig = subprocess.check_output(["openssl", "dgst", "-sha256", "-sign", kp], input=si, stderr=subprocess.DEVNULL)
    finally:
        try:
            os.unlink(kp)
        except OSError:
            pass
    assertion = si.decode("ascii") + "." + b64u(sig)
    form = urllib.parse.urlencode({
        "grant_type": "urn:ietf:params:oauth:grant-type:jwt-bearer",
        "assertion": assertion,
    }).encode("utf-8")
    req = urllib.request.Request(tok_uri, data=form, headers={"Content-Type": "application/x-www-form-urlencoded"}, method="POST")
    with urllib.request.urlopen(req, timeout=15) as resp:
        tok = str(json.loads(resp.read().decode("utf-8")).get("id_token") or "").strip()
    if not tok:
        sys.exit(1)
    sys.stdout.write(tok)
except Exception:
    sys.exit(1)
PYEOF
    return $?
  fi
  return 1
}

RESOLVED_SIGSTORE_ID_TOKEN=""

sign_image_record() {
  local name="$1"
  local digest_ref="$2"
  if [ "$push_mode" = "1" ]; then
    printf '[images] signing %s\n' "$name"
    if [ -n "$cosign_key" ]; then
      "$cosign_bin" sign --yes --key "$cosign_key" "$digest_ref"
    else
      if [ -z "$RESOLVED_SIGSTORE_ID_TOKEN" ] && [ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ]; then
        RESOLVED_SIGSTORE_ID_TOKEN="$(fetch_sigstore_id_token || true)"
      fi
      if [ -n "$RESOLVED_SIGSTORE_ID_TOKEN" ]; then
        SIGSTORE_ID_TOKEN="$RESOLVED_SIGSTORE_ID_TOKEN" \
          "$cosign_bin" sign --yes --identity-token "$RESOLVED_SIGSTORE_ID_TOKEN" "$digest_ref"
      else
        "$cosign_bin" sign --yes "$digest_ref"
      fi
    fi
  fi
}

image_records=()

if [ "$image_build_jobs" -eq 1 ] || [ "${#selected_images[@]}" -le 1 ]; then
  for name in "${selected_images[@]}"; do
    rec_file="$work_dir/${name}.record"
    build_one_image "$name" "$rec_file"
    rec="$(cat "$rec_file")"
    sign_image_record "$name" "${rec#*=}"
    image_records+=("$rec")
  done
else
  printf '[images] building %d image(s) concurrently (jobs=%s, push=%s)\n' \
    "${#selected_images[@]}" "$image_build_jobs" "$push_mode"
  build_pids=()
  active_pids=()
  for i in "${!selected_images[@]}"; do
    while [ "${#active_pids[@]}" -ge "$image_build_jobs" ]; do
      next_active=()
      for apid in "${active_pids[@]}"; do
        if kill -0 "$apid" 2>/dev/null; then
          next_active+=("$apid")
        fi
      done
      active_pids=("${next_active[@]+"${next_active[@]}"}")
      [ "${#active_pids[@]}" -ge "$image_build_jobs" ] && sleep 0.05
    done
    name="${selected_images[$i]}"
    rec_file="$work_dir/${name}.record"
    log_file="$work_dir/${name}.log"
    ( build_one_image "$name" "$rec_file" ) > "$log_file" 2>&1 &
    pid=$!
    build_pids[$i]="$pid"
    active_pids+=("$pid")
  done

  build_rcs=()
  first_fail_rc=0
  for i in "${!selected_images[@]}"; do
    rc=0
    set +e
    wait "${build_pids[$i]}"
    rc=$?
    set -e
    build_rcs[$i]="$rc"
    if [ "$rc" -ne 0 ] && [ "$first_fail_rc" -eq 0 ]; then
      first_fail_rc="$rc"
    fi
  done

  for i in "${!selected_images[@]}"; do
    name="${selected_images[$i]}"
    log_file="$work_dir/${name}.log"
    if [ "${build_rcs[$i]}" -ne 0 ]; then
      printf '=== [images] FAIL %s (exit %s) ===\n' "$name" "${build_rcs[$i]}" >&2
      [ -f "$log_file" ] && cat "$log_file" >&2
    elif [ -s "$log_file" ]; then
      printf '=== [images] %s ===\n' "$name"
      cat "$log_file"
    fi
  done

  if [ "$first_fail_rc" -ne 0 ]; then
    exit "$first_fail_rc"
  fi

  for name in "${selected_images[@]}"; do
    rec_file="$work_dir/${name}.record"
    if [ ! -s "$rec_file" ]; then
      echo "error: missing build record for image '$name'" >&2
      exit 1
    fi
    rec="$(cat "$rec_file")"
    sign_image_record "$name" "${rec#*=}"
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
