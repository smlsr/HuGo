#!/usr/bin/env bash
# Acceptance tests for INF-IMAGES:
#   - AC1: `make images PUSH=1` builds all 6 multi-arch images, pushes by digest, signs with
#          cosign, writes valid release.json matching ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$,
#          and indexes `by-hash/<short C>` resolving to signed digests.
#   - AC2: Mismatched VERSION build arg fails at the Dockerfile assert line before compilation.
#   - AC3: Re-running `scripts/release/index.sh` for an already-indexed commit refuses to
#          overwrite and prints the existing version without mutating pointers.
#   - AC4: Clean checkout contracts: workflow triggers/WIF/no-deploy, Make variable scoping,
#          bash syntax, and gitignore hygiene.
set -euo pipefail

while IFS= read -r _git_var; do
  [ -n "$_git_var" ] && unset "$_git_var"
done < <(git rev-parse --local-env-vars 2>/dev/null || printf '%s\n' \
  GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR)
unset _git_var
unset MAKEFLAGS MFLAGS MAKEOVERRIDES PUSH IMAGES RELEASE_JSON IMAGE_REPO PROJECT REGION AR_REPO PLATFORMS RELEASE_BUCKET SKIP_INDEX RELEASE_INDEX_LOCAL_DIR

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
IMAGES_SCRIPT="${ROOT}/scripts/release/images.sh"
INDEX_SCRIPT="${ROOT}/scripts/release/index.sh"
GO_DOCKERFILE="${ROOT}/deploy/docker/go.Dockerfile"
WEB_DOCKERFILE="${ROOT}/deploy/docker/web.Dockerfile"
WORKFLOW_FILE="${ROOT}/.github/workflows/images.yml"

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-images-test.XXXXXX")"
trap 'rm -rf "$TMP_ROOT"' EXIT

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} to contain: ${needle}"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} NOT to contain: ${needle}"
  fi
}

assert_eq() {
  local got="$1" want="$2" label="${3:-value}"
  if [ "$got" != "$want" ]; then
    fail "expected ${label}='${want}', got '${got}'"
  fi
}

run_clean_env() {
  env \
    -u GIT_DIR -u GIT_WORK_TREE -u GIT_INDEX_FILE -u GIT_OBJECT_DIRECTORY \
    -u GIT_ALTERNATE_OBJECT_DIRECTORIES -u GIT_COMMON_DIR \
    -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    -u PUSH -u IMAGES -u RELEASE_JSON -u IMAGE_REPO -u PROJECT -u REGION -u AR_REPO \
    -u PLATFORMS -u RELEASE_BUCKET -u SKIP_INDEX -u RELEASE_INDEX_LOCAL_DIR \
    -u VERSION -u BASE_VERSION -u BUILD_NUMBER -u GITHUB_RUN_NUMBER \
    -u RELEASE_SHA -u COMMIT_HASH -u GITHUB_SHA -u BUILD_DATE \
    -u COSIGN_KEY -u DOCKER_BIN -u COSIGN_BIN -u GCLOUD_BIN \
    "$@"
}

# Build stateful fake docker, cosign, and gcloud CLIs in $1 backed by state dir $2.
make_fake_toolchain() {
  local bin_dir="$1" state_dir="$2"
  mkdir -p "$bin_dir" "$state_dir/registry" "$state_dir/sigs" "$state_dir/gcs"
  touch "$state_dir/docker.log" "$state_dir/cosign.log" "$state_dir/gcloud.log"

  cat >"${bin_dir}/docker" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE="${FAKE_STATE:?}"
printf 'docker %s\n' "$*" >> "$STATE/docker.log"

sub="${1:-}"
shift || true

compute_digest() {
  printf '%s' "$1" | sha256sum | awk '{print "sha256:" $1}'
}

if [ "$sub" = "buildx" ] && [ "${1:-}" = "build" ]; then
  shift
  platform="" dockerfile="" tag="" meta_file="" push=0
  build_args=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --platform) platform="$2"; shift 2 ;;
      --file|-f) dockerfile="$2"; shift 2 ;;
      --build-arg) build_args+=("$2"); shift 2 ;;
      --tag|-t) tag="$2"; shift 2 ;;
      --metadata-file) meta_file="$2"; shift 2 ;;
      --push) push=1; shift ;;
      *) shift ;;
    esac
  done
  [ "$push" = "1" ] || { echo "fake docker: expected --push" >&2; exit 91; }
  [ -n "$platform" ] || { echo "fake docker: expected --platform" >&2; exit 91; }
  [ -n "$tag" ] || { echo "fake docker: expected --tag" >&2; exit 91; }
  [ -n "$meta_file" ] || { echo "fake docker: expected --metadata-file" >&2; exit 91; }

  repo_no_tag="${tag%:*}"
  digest="$(compute_digest "push|${platform}|${dockerfile}|${tag}|${build_args[*]}")"
  ref="${repo_no_tag}@${digest}"
  key="$(printf '%s' "$ref" | sha256sum | awk '{print $1}')"
  printf '%s\n' "$ref" > "$STATE/registry/${key}"
  printf '{"containerimage.digest":"%s"}\n' "$digest" > "$meta_file"
  exit 0
elif [ "$sub" = "build" ]; then
  dockerfile="" tag="" iid_file=""
  build_args=()
  while [ $# -gt 0 ]; do
    case "$1" in
      --file|-f) dockerfile="$2"; shift 2 ;;
      --build-arg) build_args+=("$2"); shift 2 ;;
      --tag|-t) tag="$2"; shift 2 ;;
      --iidfile) iid_file="$2"; shift 2 ;;
      *) shift ;;
    esac
  done
  [ -n "$tag" ] || { echo "fake docker: expected --tag" >&2; exit 92; }
  digest="$(compute_digest "local|${dockerfile}|${tag}|${build_args[*]}")"
  if [ -n "$iid_file" ]; then
    printf '%s\n' "$digest" > "$iid_file"
  fi
  exit 0
fi

echo "fake docker: unsupported invocation: $sub $*" >&2
exit 93
EOF

  cat >"${bin_dir}/cosign" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE="${FAKE_STATE:?}"
printf 'cosign %s\n' "$*" >> "$STATE/cosign.log"

sub="${1:-}"
shift || true
if [ "$sub" != "sign" ]; then
  echo "fake cosign: unsupported subcommand '$sub'" >&2
  exit 94
fi

yes_flag=0
key_path=""
target=""
while [ $# -gt 0 ]; do
  case "$1" in
    --yes) yes_flag=1; shift ;;
    --key) key_path="$2"; shift 2 ;;
    *) target="$1"; shift ;;
  esac
done

[ "$yes_flag" = "1" ] || { echo "fake cosign: expected --yes" >&2; exit 94; }
[ -n "$target" ] || { echo "fake cosign: missing digest target" >&2; exit 94; }
[[ "$target" =~ @sha256:[0-9a-f]{64}$ ]] || { echo "fake cosign: target must be @sha256 digest: $target" >&2; exit 94; }

key="$(printf '%s' "$target" | sha256sum | awk '{print $1}')"
if [ ! -f "$STATE/registry/${key}" ]; then
  echo "fake cosign: digest does not exist in registry: $target" >&2
  exit 1
fi
printf 'signed:%s:%s\n' "${key_path:-keyless-oidc}" "$target" > "$STATE/sigs/${key}"
exit 0
EOF

  cat >"${bin_dir}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

STATE="${FAKE_STATE:?}"
printf 'gcloud %s\n' "$*" >> "$STATE/gcloud.log"

if [ -n "${FAKE_GCLOUD_PERM_DENIED:-}" ]; then
  echo "ERROR: (gcloud.storage) HTTPError 403: PERMISSION_DENIED caller@acme.test (hugo-installer@demo-proj.iam.gserviceaccount.com) does not have storage.objects.get access; Authorization: Bearer eyJhbGciOiJSUzI1NiJ9.secret token ya29.a0AfH6SM_secretToken123" >&2
  exit 1
fi
if [ -n "${FAKE_GCLOUD_NETWORK_ERR:-}" ]; then
  echo "ERROR: (gcloud.storage) URLError: temporary failure in name resolution for storage.googleapis.com" >&2
  exit 1
fi
if [ -n "${FAKE_GCLOUD_BUCKET_MISSING:-}" ]; then
  echo "ERROR: (gcloud.storage) HTTPError 404: The specified bucket does not exist." >&2
  exit 1
fi

[ "${1:-}" = "storage" ] || { echo "fake gcloud: expected 'storage', got '${1:-}'" >&2; exit 95; }
shift
op="${1:-}"
shift || true

gcs_path_for() {
  local uri="$1"
  uri="${uri#gs://}"
  printf '%s/gcs/%s\n' "$STATE" "$uri"
}

gen_file_for() {
  local dst="$1"
  printf '%s.gen\n' "$dst"
}

current_gen_for() {
  local dst="$1"
  local gf
  gf="$(gen_file_for "$dst")"
  if [ ! -f "$dst" ]; then
    printf '0\n'
  elif [ -f "$gf" ]; then
    tr -d '[:space:]' < "$gf"
    printf '\n'
  else
    printf '1\n'
  fi
}

bump_gen_for() {
  local dst="$1"
  local cur gf
  cur="$(current_gen_for "$dst")"
  gf="$(gen_file_for "$dst")"
  printf '%d\n' "$((cur + 1))" > "$gf"
}

case "$op" in
  buckets)
    sub="${1:-}"
    shift || true
    [ "$sub" = "describe" ] || { echo "fake gcloud: unsupported buckets op '$sub'" >&2; exit 95; }
    uri=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --format=*|--raw|--additional-headers=*) shift ;;
        *) uri="$1"; shift ;;
      esac
    done
    [ -n "$uri" ] || { echo "fake gcloud: missing bucket uri" >&2; exit 95; }
    printf '%s\n' "${uri#gs://}"
    exit 0
    ;;
  objects)
    sub="${1:-}"
    shift || true
    [ "$sub" = "describe" ] || { echo "fake gcloud: unsupported objects op '$sub'" >&2; exit 95; }
    uri=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --format=*|--raw|--additional-headers=*) shift ;;
        *) uri="$1"; shift ;;
      esac
    done
    [ -n "$uri" ] || { echo "fake gcloud: missing object uri" >&2; exit 95; }
    f="$(gcs_path_for "$uri")"
    if [ ! -f "$f" ]; then
      echo "ERROR: (gcloud.storage.objects.describe) HTTPError 404: No such object: $uri" >&2
      exit 1
    fi
    current_gen_for "$f"
    exit 0
    ;;
  cat)
    uri="${1:?}"
    if [ -n "${FAKE_GCLOUD_CAT_ERR:-}" ]; then
      echo "ERROR: (gcloud.storage.cat) URLError: connection reset while reading $uri" >&2
      exit 1
    fi
    f="$(gcs_path_for "$uri")"
    if [ ! -f "$f" ]; then
      echo "ERROR: (gcloud.storage.cat) The following URLs matched no objects or files: $uri" >&2
      exit 1
    fi
    cat "$f"
    exit 0
    ;;
  cp)
    if_gen_match=""
    args=()
    while [ $# -gt 0 ]; do
      case "$1" in
        --if-generation-match=*) if_gen_match="${1#--if-generation-match=}"; shift ;;
        --content-type=*) shift ;;
        *) args+=("$1"); shift ;;
      esac
    done
    src="${args[0]:?}"
    dst_uri="${args[1]:?}"
    dst="$(gcs_path_for "$dst_uri")"
    mkdir -p "$(dirname "$dst")"

    # Optional one-shot concurrency injection: simulate another writer updating
    # releases/latest right before our conditional cp executes.
    if [[ "$dst_uri" == */releases/latest ]] && [ -n "${FAKE_GCLOUD_RACE_LATEST_FILE:-}" ] && [ -f "$FAKE_GCLOUD_RACE_LATEST_FILE" ] && [ ! -f "$STATE/race.injected" ]; then
      cp "$FAKE_GCLOUD_RACE_LATEST_FILE" "$dst"
      bump_gen_for "$dst"
      touch "$STATE/race.injected"
    fi

    if [ -n "$if_gen_match" ]; then
      cur_gen="$(current_gen_for "$dst")"
      if [ "$cur_gen" != "$if_gen_match" ]; then
        echo "ERROR: (gcloud.storage.cp) HTTPError 412: At least one of the pre-conditions you specified did not hold." >&2
        exit 1
      fi
    fi
    cp "$src" "$dst"
    bump_gen_for "$dst"
    exit 0
    ;;
  *)
    echo "fake gcloud: unsupported storage op '$op'" >&2
    exit 95
    ;;
esac
EOF

  chmod +x "${bin_dir}/docker" "${bin_dir}/cosign" "${bin_dir}/gcloud"
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    FAIL=$((FAIL + 1))
  fi
}

# AC-1: Given commit C on main, when images.yml / `make images PUSH=1` finishes, then
# `gs://.../releases/by-hash/<short C>` resolves to a release.json whose every image
# digest exists and is signed (and matches ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$).
test_AC1_images_build_push_sign_and_index_resolve_by_hash() {
  local work="${TMP_ROOT}/ac1"
  local fake_bin="${work}/bin" state="${work}/state"
  make_fake_toolchain "$fake_bin" "$state"

  local commit_c="9d6463c87ba2689428e5228e939e458c44136826"
  local short_c="9d6463c87"
  local build_date="2026-12-11T05:00:00Z"
  local base_ver
  base_ver="$(tr -d '[:space:]' < "${ROOT}/VERSION")"
  local want_ver="${base_ver}.184.${short_c}"
  local bucket="demo-hugo-proj-dev-hugo-releases"
  local out_json="${work}/release.json"

  # 1. Run `make images PUSH=1` with RELEASE_BUCKET set -> builds 6 multi-arch images,
  #    pushes by digest, signs with cosign keyless OIDC, writes release.json, indexes GCS.
  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    BUILD_NUMBER=184 COMMIT_HASH="$commit_c" BUILD_DATE="$build_date" \
    make -C "$ROOT" --no-print-directory images \
      PUSH=1 \
      PROJECT=demo-hugo-proj \
      REGION=us-central1 \
      RELEASE_BUCKET="$bucket" \
      RELEASE_JSON="$out_json" >/dev/null

  [ -f "$out_json" ] || fail "expected release.json at $out_json"

  # 2. Resolve gs://<bucket>/releases/by-hash/<short C> -> canonical release.json, verify schema,
  #    strict 5-part version regex, and prove every digest exists in registry AND is signed.
  python3 - "$state" "$bucket" "$short_c" "$want_ver" "$commit_c" "$build_date" "$out_json" <<'PY'
import hashlib, json, os, re, sys

state, bucket, short_c, want_ver, commit_c, build_date, local_json = sys.argv[1:8]
gcs_root = os.path.join(state, "gcs", bucket)

by_hash_path = os.path.join(gcs_root, "releases", "by-hash", short_c)
by_build_path = os.path.join(gcs_root, "releases", "by-build", "184")
latest_path = os.path.join(gcs_root, "releases", "latest")

for label, p in (("by-hash", by_hash_path), ("by-build", by_build_path), ("latest", latest_path)):
    if not os.path.isfile(p):
        sys.exit(f"missing {label} pointer object at {p}")
    ptr = json.load(open(p, encoding="utf-8"))
    if ptr.get("version") != want_ver:
        sys.exit(f"{label} pointer version = {ptr.get('version')!r}, want {want_ver!r}")
    if type(ptr.get("build")) is not int or ptr.get("build") != 184:
        sys.exit(f"{label} pointer build = {ptr.get('build')!r} (type {type(ptr.get('build')).__name__}), want int 184")
    if ptr.get("release") != f"releases/{want_ver}/release.json":
        sys.exit(f"{label} pointer release = {ptr.get('release')!r}")

resolved_rel = os.path.join(gcs_root, json.load(open(by_hash_path, encoding="utf-8"))["release"])
if not os.path.isfile(resolved_rel):
    sys.exit(f"by-hash pointer target missing: {resolved_rel}")

if open(resolved_rel, "rb").read() != open(local_json, "rb").read():
    sys.exit("uploaded release.json differs from local dist/release.json")

rel = json.load(open(resolved_rel, encoding="utf-8"))
if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}", rel.get("version", "")):
    sys.exit(f"version {rel.get('version')!r} fails strict 5-part regex")
if rel["version"] != want_ver or type(rel["build"]) is not int or rel["build"] != 184 or rel["commit"] != commit_c or rel["buildDate"] != build_date:
    sys.exit(f"unexpected release.json metadata: {rel}")
if rel.get("signed") is not True:
    sys.exit("expected signed=true for PUSH=1 release.json")

expected_images = sorted(["hugo-cloud", "hugod", "hugo-boxd", "hugo-fakes", "hugo-healthshim", "hugo-otel-collector", "web"])
images = rel.get("images")
if not isinstance(images, dict) or sorted(images.keys()) != expected_images:
    sys.exit(f"images keys = {sorted(images.keys()) if isinstance(images, dict) else images!r}, want {expected_images!r}")

for name, ref in images.items():
    want_prefix = f"us-central1-docker.pkg.dev/demo-hugo-proj/hugo/{name}@sha256:"
    if not ref.startswith(want_prefix) or not re.fullmatch(r"[0-9a-f]{64}", ref.split("@sha256:", 1)[1]):
        sys.exit(f"invalid digest ref for {name}: {ref!r}")
    key = hashlib.sha256(ref.encode("utf-8")).hexdigest()
    reg_file = os.path.join(state, "registry", key)
    sig_file = os.path.join(state, "sigs", key)
    if not os.path.isfile(reg_file):
        sys.exit(f"digest missing in registry for {name}: {ref}")
    if not os.path.isfile(sig_file):
        sys.exit(f"cosign signature missing for {name}: {ref}")
    sig = open(sig_file, encoding="utf-8").read().strip()
    if not sig.startswith("signed:keyless-oidc:"):
        sys.exit(f"unexpected signature record for {name}: {sig}")
PY

  # Verify multi-arch buildx args and go.Dockerfile BIN parameterization.
  local docker_log
  docker_log="$(cat "$state/docker.log")"
  assert_contains "$docker_log" "buildx build --platform linux/amd64,linux/arm64" "PUSH=1 docker log"
  assert_contains "$docker_log" "--build-arg BIN=hugo-cloud" "hugo-cloud BIN build-arg"
  assert_contains "$docker_log" "--build-arg BIN=hugod" "hugod BIN build-arg"
  assert_contains "$docker_log" "--build-arg BIN=hugo-boxd" "hugo-boxd BIN build-arg"
  assert_contains "$docker_log" "--build-arg BIN=hugo-fakes" "hugo-fakes BIN build-arg"
  assert_contains "$docker_log" "--build-arg BIN=hugo-healthshim" "hugo-healthshim BIN build-arg"
  assert_contains "$docker_log" "deploy/docker/otel.Dockerfile" "hugo-otel-collector Dockerfile"
  assert_contains "$docker_log" "deploy/docker/web.Dockerfile" "web Dockerfile"
  assert_contains "$docker_log" "--build-arg VERSION=${want_ver}" "VERSION build-arg"
  assert_contains "$docker_log" "--build-arg BUILD_DATE=${build_date}" "BUILD_DATE build-arg"

  # 3. Verify `make images` (PUSH=0 local daemon) + CLI BUILD_NUMBER=42 override:
  #    uses `docker build`, does NOT call cosign or gcloud, and sets signed=false.
  local local_state="${work}/local-state"
  local local_bin="${work}/local-bin"
  make_fake_toolchain "$local_bin" "$local_state"
  local local_json="${work}/local-release.json"

  run_clean_env PATH="${local_bin}:$PATH" FAKE_STATE="$local_state" \
    COMMIT_HASH="$commit_c" BUILD_DATE="$build_date" \
    make -C "$ROOT" --no-print-directory images \
      BUILD_NUMBER=42 \
      RELEASE_JSON="$local_json" >/dev/null

  assert_eq "$(wc -l < "$local_state/cosign.log" | tr -d '[:space:]')" "0" "PUSH=0 cosign invocations"
  assert_eq "$(wc -l < "$local_state/gcloud.log" | tr -d '[:space:]')" "0" "PUSH=0 gcloud invocations"
  assert_not_contains "$(cat "$local_state/docker.log")" "buildx" "PUSH=0 uses local docker build"
  python3 - "$local_json" "${base_ver}.42.${short_c}" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
if d["version"] != sys.argv[2] or type(d["build"]) is not int or d["build"] != 42 or d["signed"] is not False or len(d["images"]) != 7:
    sys.exit(f"unexpected PUSH=0 release.json: {d}")
PY

  # 4. Verify COSIGN_KEY override passes --key to cosign when explicitly set.
  local key_state="${work}/key-state" key_bin="${work}/key-bin"
  make_fake_toolchain "$key_bin" "$key_state"
  run_clean_env PATH="${key_bin}:$PATH" FAKE_STATE="$key_state" \
    BUILD_NUMBER=185 COMMIT_HASH="$commit_c" BUILD_DATE="$build_date" \
    COSIGN_KEY="/tmp/fake-cosign.key" \
    make -C "$ROOT" --no-print-directory images \
      PUSH=1 IMAGES=hugo-cloud \
      IMAGE_REPO="us-central1-docker.pkg.dev/demo-hugo-proj/hugo" \
      RELEASE_JSON="${work}/key-release.json" >/dev/null
  assert_contains "$(cat "$key_state/cosign.log")" "cosign sign --yes --key /tmp/fake-cosign.key" "COSIGN_KEY flag"
}

# AC-2: Given build args whose VERSION differs from scripts/buildinfo.sh output,
# when an image builds, then the build fails at the assert line before compiling.
test_AC2_mismatched_version_build_arg_fails_at_assert_line() {
  local go_df web_df
  go_df="$(cat "$GO_DOCKERFILE")"
  web_df="$(cat "$WEB_DOCKERFILE")"

  # 1. Verify V8.9 structure in deploy/docker/go.Dockerfile and context allow-list in
  #    deploy/docker/go.Dockerfile.dockerignore (including api/, db/, config/casbin/, seed/).
  local go_ignore
  go_ignore="$(cat "${GO_DOCKERFILE}.dockerignore")"
  assert_contains "$go_ignore" "!api/**" "go.Dockerfile.dockerignore allow-lists api/"
  assert_contains "$go_ignore" "!db/**" "go.Dockerfile.dockerignore allow-lists db/"
  assert_contains "$go_ignore" "!config/casbin/**" "go.Dockerfile.dockerignore allow-lists config/casbin/"
  assert_contains "$go_ignore" "!config/releases/**" "go.Dockerfile.dockerignore allow-lists config/releases/"
  assert_contains "$go_ignore" "!seed/**" "go.Dockerfile.dockerignore allow-lists seed/"
  assert_contains "$go_ignore" "!internal/**" "go.Dockerfile.dockerignore allow-lists internal/"
  assert_contains "$go_ignore" "!pkg/**" "go.Dockerfile.dockerignore allow-lists pkg/"
  assert_contains "$go_ignore" "!cmd/**" "go.Dockerfile.dockerignore allow-lists cmd/"
  assert_contains "$go_ignore" "!fixtures/data/**" "go.Dockerfile.dockerignore allow-lists fixtures/data/"
  assert_contains "$go_ignore" "!HUGO/reference/ssokit/ssokit/**" "go.Dockerfile.dockerignore allow-lists HUGO/reference/ssokit/ssokit/"
  assert_contains "$go_df" "FROM --platform=\$BUILDPLATFORM golang:" "go.Dockerfile uses native BUILDPLATFORM cross-compilation"
  assert_contains "$go_df" "--mount=type=cache,id=hugo-go-mod,target=/go/pkg/mod" "go.Dockerfile shares BuildKit Go module cache mount"
  assert_contains "$go_df" "--mount=type=cache,id=hugo-go-build,target=/root/.cache/go-build" "go.Dockerfile shares BuildKit Go build cache mount"
  assert_contains "$go_df" "COPY . ." "go.Dockerfile copies allow-listed build context"
  assert_contains "$go_df" 'ln -s app "/out/usr/local/bin/${BIN}"' "go.Dockerfile creates /usr/local/bin/\${BIN} symlink"
  assert_contains "$go_df" "COPY --from=build /out/usr/local/bin/ /usr/local/bin/" "go.Dockerfile copies /usr/local/bin/ into runtime"
  assert_contains "$go_df" "ARG BIN=hugo-cloud" "go.Dockerfile BIN arg"
  assert_contains "$go_df" "ARG VERSION=0.1.0.0.dev" "go.Dockerfile VERSION arg"
  assert_contains "$go_df" 'test "$(./scripts/buildinfo.sh --version)" = "$VERSION"' "go.Dockerfile version assert"
  assert_contains "$go_df" './scripts/buildinfo.sh --ldflags' "go.Dockerfile buildinfo ldflags"
  assert_contains "$go_df" "FROM gcr.io/distroless/static-debian12:nonroot" "go.Dockerfile distroless runtime"
  assert_contains "$go_df" 'org.opencontainers.image.title="${BIN}"' "go.Dockerfile OCI title label"
  assert_contains "$go_df" 'org.opencontainers.image.version="${VERSION}"' "go.Dockerfile OCI version label"
  assert_contains "$go_df" 'org.opencontainers.image.revision="${COMMIT_HASH}"' "go.Dockerfile OCI revision label"
  assert_contains "$go_df" 'org.opencontainers.image.created="${BUILD_DATE}"' "go.Dockerfile OCI created label"
  assert_contains "$web_df" "FROM --platform=\$BUILDPLATFORM node:" "web.Dockerfile uses native BUILDPLATFORM for static web bundle"
  assert_contains "$web_df" "--mount=type=cache,id=hugo-pnpm-store,target=/root/.local/share/pnpm/store" "web.Dockerfile shares BuildKit pnpm store cache mount"
  assert_contains "$web_df" 'test "$(scripts/buildinfo.sh --version)" = "$VERSION"' "web.Dockerfile version assert"

  # 2. Extract the exact RUN script from deploy/docker/go.Dockerfile and execute it inside
  #    an isolated Docker-like build context (no .git, matching go.Dockerfile.dockerignore).
  local work="${TMP_ROOT}/ac2"
  local ctx="${work}/ctx"
  mkdir -p "$ctx" "$work/spy-bin"
  cp "${ROOT}/VERSION" "${ROOT}/go.mod" "$ctx/"
  [ -f "${ROOT}/go.sum" ] && cp "${ROOT}/go.sum" "$ctx/"
  mkdir -p "$ctx/scripts" "$ctx/config" "$ctx/fixtures"
  cp "${ROOT}/scripts/buildinfo.sh" "$ctx/scripts/buildinfo.sh"
  cp -R "${ROOT}/api" "${ROOT}/db" "${ROOT}/internal" "${ROOT}/pkg" "${ROOT}/cmd" "$ctx/"
  cp -R "${ROOT}/config/casbin" "$ctx/config/casbin"
  if [ -d "${ROOT}/config/releases" ]; then
    cp -R "${ROOT}/config/releases" "$ctx/config/releases"
  fi
  cp -R "${ROOT}/fixtures/data" "$ctx/fixtures/data"
  if [ -d "${ROOT}/HUGO/reference/ssokit/ssokit" ]; then
    mkdir -p "$ctx/HUGO/reference/ssokit"
    cp -R "${ROOT}/HUGO/reference/ssokit/ssokit" "$ctx/HUGO/reference/ssokit/ssokit"
  fi
  if [ -d "${ROOT}/seed" ]; then
    cp -R "${ROOT}/seed" "$ctx/seed"
  fi

  local run_script="${work}/go-dockerfile-run.sh"
  python3 - "$GO_DOCKERFILE" "$run_script" <<'PY'
import re, sys
lines = open(sys.argv[1], encoding="utf-8").read().splitlines()
buf = []
in_run = False
for line in lines:
    if not in_run and line.startswith("RUN "):
        in_run = True
        buf.append(line[4:])
        if not line.rstrip().endswith("\\"):
            break
    elif in_run:
        buf.append(line)
        if not line.rstrip().endswith("\\"):
            break
if not buf:
    sys.exit("failed to extract RUN block from go.Dockerfile")
# Strip leading BuildKit --mount=... directives so the verbatim shell body runs unprivileged on host.
cleaned = []
stripping_flags = True
for raw in buf:
    s = raw.strip()
    if stripping_flags and s.startswith("--mount="):
        continue
    if stripping_flags:
        s = re.sub(r"^(?:--mount=\S+\s+)+", "", raw.lstrip())
        stripping_flags = False
        cleaned.append(s)
    else:
        cleaned.append(raw)
script = "\n".join(cleaned)
# Redirect /out -> $OUT_DIR and /src -> $PWD so we execute the verbatim Dockerfile logic unprivileged.
script = script.replace("/out/", "$OUT_DIR/").replace("/src/", "$PWD/")
with open(sys.argv[2], "w", encoding="utf-8") as f:
    f.write("#!/usr/bin/env bash\nset -euo pipefail\n")
    f.write(script + "\n")
PY
  chmod +x "$run_script"

  # Spy `go` wrapper proves `go build` is NEVER reached when VERSION mismatches.
  local real_go sentinel="${work}/go-build-ran"
  real_go="$(command -v go)"
  cat >"${work}/spy-bin/go" <<EOF
#!/usr/bin/env bash
if [ "\${1:-}" = "build" ]; then
  touch "$sentinel"
  exit 99
fi
exec "$real_go" "\$@"
EOF
  chmod +x "${work}/spy-bin/go"

  local commit_c="9d6463c87ba2689428e5228e939e458c44136826"
  local rc=0
  set +e
  (
    cd "$ctx"
    run_clean_env PATH="${work}/spy-bin:$PATH" OUT_DIR="${work}/out-bad" \
      BIN=hugo-cloud VERSION="9.9.9.9.deadbeef0" BASE_VERSION="0.1.0" \
      BUILD_NUMBER=184 COMMIT_HASH="$commit_c" BUILD_DATE="2026-12-11T05:00:00Z" \
      TARGETOS=linux TARGETARCH="$(go env GOARCH)" \
      bash "$run_script"
  ) >/dev/null 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected go.Dockerfile RUN block to fail on mismatched VERSION=9.9.9.9.deadbeef0"
  fi
  [ ! -e "$sentinel" ] || fail "go build ran despite mismatched VERSION assert"

  # Also verify unsupported BIN fails before go build.
  set +e
  (
    cd "$ctx"
    run_clean_env PATH="${work}/spy-bin:$PATH" OUT_DIR="${work}/out-badbin" \
      BIN=not-a-bin VERSION="0.1.0.184.9d6463c87" BASE_VERSION="0.1.0" \
      BUILD_NUMBER=184 COMMIT_HASH="$commit_c" BUILD_DATE="2026-12-11T05:00:00Z" \
      TARGETOS=linux TARGETARCH="$(go env GOARCH)" \
      bash "$run_script"
  ) >/dev/null 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected go.Dockerfile RUN block to reject unsupported BIN"
  fi
  [ ! -e "$sentinel" ] || fail "go build ran despite unsupported BIN"

  # 3. Verify all 5 Go binaries pass the exact go.Dockerfile assert and compile stamped binaries.
  local base_ver want_ver bin out_dir got_ver
  base_ver="$(tr -d '[:space:]' < "${ROOT}/VERSION")"
  want_ver="${base_ver}.184.9d6463c87"
  for bin in hugo-cloud hugod hugo-boxd hugo-fakes hugo-healthshim; do
    out_dir="${work}/out-${bin}"
    (
      cd "$ctx"
      run_clean_env PATH="$PATH" OUT_DIR="$out_dir" \
        BIN="$bin" VERSION="$want_ver" BASE_VERSION="$base_ver" \
        BUILD_NUMBER=184 COMMIT_HASH="$commit_c" BUILD_DATE="2026-12-11T05:00:00Z" \
        TARGETOS="$(go env GOOS)" TARGETARCH="$(go env GOARCH)" \
        bash "$run_script"
    )
    got_ver="$("${out_dir}/usr/local/bin/app" --version)"
    assert_eq "$got_ver" "$want_ver" "${bin} /usr/local/bin/app --version from go.Dockerfile RUN"
    [ -L "${out_dir}/usr/local/bin/${bin}" ] || fail "expected symlink /usr/local/bin/${bin}"
    assert_eq "$(readlink "${out_dir}/usr/local/bin/${bin}")" "app" "/usr/local/bin/${bin} symlink target"
    got_ver="$("${out_dir}/usr/local/bin/${bin}" --version)"
    assert_eq "$got_ver" "$want_ver" "${bin} /usr/local/bin/${bin} --version from go.Dockerfile RUN"
    case "$bin" in
      hugo-fakes)
        [ -d "${out_dir}/app/fixtures/data" ] || fail "expected fixtures/data copied for hugo-fakes"
        [ ! -e "${out_dir}/app/config/casbin" ] || fail "unexpected config/casbin copied for hugo-fakes"
        [ ! -e "${out_dir}/app/seed/manifests" ] || fail "unexpected seed/manifests copied for hugo-fakes"
        ;;
      hugo-cloud|hugod)
        [ -f "${out_dir}/app/config/casbin/policy.csv" ] || fail "expected config/casbin/policy.csv staged for ${bin}"
        [ ! -e "${out_dir}/app/fixtures/data" ] || fail "unexpected fixtures/data copied for ${bin}"
        ;;
      *)
        [ ! -e "${out_dir}/app/fixtures/data" ] || fail "unexpected fixtures/data copied for ${bin}"
        [ ! -e "${out_dir}/app/config/casbin" ] || fail "unexpected config/casbin copied for ${bin}"
        [ ! -e "${out_dir}/app/seed/manifests" ] || fail "unexpected seed/manifests copied for ${bin}"
        ;;
    esac
  done

  # 3b. Verify seed/manifests is staged into /out/app/seed/manifests for hugo-cloud & hugod
  #     once SEED-* creates seed/manifests/, while staying absent from hugo-fakes.
  mkdir -p "$ctx/seed/manifests"
  printf 'manifests: []\n' > "$ctx/seed/manifests/000-index.yaml"
  for bin in hugo-cloud hugod hugo-fakes; do
    out_dir="${work}/out-with-seed-${bin}"
    (
      cd "$ctx"
      run_clean_env PATH="$PATH" OUT_DIR="$out_dir" \
        BIN="$bin" VERSION="$want_ver" BASE_VERSION="$base_ver" \
        BUILD_NUMBER=184 COMMIT_HASH="$commit_c" BUILD_DATE="2026-12-11T05:00:00Z" \
        TARGETOS="$(go env GOOS)" TARGETARCH="$(go env GOARCH)" \
        bash "$run_script"
    )
    if [ "$bin" = "hugo-fakes" ]; then
      [ ! -e "${out_dir}/app/seed/manifests" ] || fail "hugo-fakes must not stage seed/manifests"
    else
      [ -f "${out_dir}/app/seed/manifests/000-index.yaml" ] || fail "expected seed/manifests staged for ${bin}"
    fi
  done

  # 4. Verify web.Dockerfile version assert logic rejects mismatched VERSION.
  set +e
  (
    cd "$ctx"
    run_clean_env VERSION="9.9.9.9.deadbeef0" BUILD_NUMBER=184 COMMIT_HASH="$commit_c" \
      bash -euo pipefail -c 'test "$(scripts/buildinfo.sh --version)" = "$VERSION"'
  ) >/dev/null 2>&1
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected web.Dockerfile version assert to fail on mismatched VERSION"
  fi

  # 5. Verify images.sh itself refuses mismatched env VERSION before invoking docker.
  local fake_bin="${work}/fake-bin" state="${work}/fake-state"
  make_fake_toolchain "$fake_bin" "$state"
  local img_err=""
  set +e
  img_err="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    VERSION="9.9.9.9.deadbeef0" BUILD_NUMBER=184 COMMIT_HASH="$commit_c" \
    bash "$IMAGES_SCRIPT" --out "${work}/bad-release.json" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected images.sh to fail on mismatched env VERSION"
  fi
  assert_contains "$img_err" "VERSION mismatch" "images.sh mismatch error"
  assert_eq "$(wc -l < "$state/docker.log" | tr -d '[:space:]')" "0" "docker not called on VERSION mismatch"

  # 6. If a live Docker daemon with BuildKit (`docker buildx`) is reachable on this host,
  #    also exercise real `docker build` AC-2 and verify `/usr/local/bin/${BIN} --version`
  #    inside the built distroless container (go.Dockerfile uses BuildKit `$BUILDPLATFORM` + cache mounts).
  if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1 && docker buildx version >/dev/null 2>&1; then
    set +e
    DOCKER_BUILDKIT=1 docker build -f "$GO_DOCKERFILE" \
      --build-arg BIN=hugo-cloud \
      --build-arg VERSION="9.9.9.9.deadbeef0" \
      --build-arg BUILD_NUMBER=184 \
      --build-arg COMMIT_HASH="$commit_c" \
      --build-arg BUILD_DATE="2026-12-11T05:00:00Z" \
      "$ROOT" >/dev/null 2>&1
    rc=$?
    set -e
    if [ "$rc" -eq 0 ]; then
      fail "real docker build unexpectedly succeeded with mismatched VERSION"
    fi

    local test_tag="hugo-test-bin-path:${want_ver}"
    DOCKER_BUILDKIT=1 docker build -f "$GO_DOCKERFILE" \
      --build-arg BIN=hugo-cloud \
      --build-arg VERSION="$want_ver" \
      --build-arg BASE_VERSION="$base_ver" \
      --build-arg BUILD_NUMBER=184 \
      --build-arg COMMIT_HASH="$commit_c" \
      --build-arg BUILD_DATE="2026-12-11T05:00:00Z" \
      -t "$test_tag" \
      "$ROOT" >/dev/null
    local container_ver
    container_ver="$(docker run --rm --entrypoint /usr/local/bin/hugo-cloud "$test_tag" --version)"
    docker image rm -f "$test_tag" >/dev/null 2>&1 || true
    assert_eq "$container_ver" "$want_ver" "container /usr/local/bin/hugo-cloud --version"
  fi
}

# AC-3: Given the same commit built twice, when index.sh runs again, then it refuses to
# overwrite and prints the existing version (leaving bucket pointers untouched).
test_AC3_index_refuses_overwrite_on_duplicate_commit_and_prints_existing_version() {
  local work="${TMP_ROOT}/ac3"
  local fake_bin="${work}/bin" state="${work}/state"
  make_fake_toolchain "$fake_bin" "$state"

  local commit_c="abcdef0123456789abcdef0123456789abcdef01"
  local short_c="abcdef012"
  local other_commit="1111111112222222223333333334444444445555"
  local base_ver
  base_ver="$(tr -d '[:space:]' < "${ROOT}/VERSION")"
  local v1="${base_ver}.184.${short_c}"
  local v2="${base_ver}.185.${short_c}"
  local v_other="${base_ver}.184.111111111"
  local bucket="demo-hugo-proj-dev-hugo-releases"

  write_manifest() {
    local dst="$1" ver="$2" bld="$3" sha="$4"
    python3 - "$dst" "$ver" "$bld" "$sha" <<'PY'
import hashlib, json, sys
dst, ver, bld, sha = sys.argv[1:5]
names = ["hugo-boxd", "hugo-cloud", "hugo-fakes", "hugo-healthshim", "hugod", "web"]
imgs = {
    n: f"us-central1-docker.pkg.dev/demo-hugo-proj/hugo/{n}@sha256:{hashlib.sha256((ver + n).encode()).hexdigest()}"
    for n in names
}
json.dump({
    "version": ver,
    "baseVersion": ".".join(ver.split(".")[:3]),
    "build": int(bld),
    "commit": sha,
    "shortHash": sha[:9],
    "buildDate": "2026-12-11T05:00:00Z",
    "signed": True,
    "images": imgs,
}, open(dst, "w", encoding="utf-8"), indent=2)
PY
  }

  local m1="${work}/m1.json" m2="${work}/m2.json" m_other="${work}/m_other.json"
  write_manifest "$m1" "$v1" "184" "$commit_c"
  write_manifest "$m2" "$v2" "185" "$commit_c"
  write_manifest "$m_other" "$v_other" "184" "$other_commit"

  # 1. First index succeeds (via fake gcloud GCS backend).
  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m1" --bucket "gs://${bucket}" >/dev/null

  # 2. Exact duplicate run refuses to overwrite and prints existing version.
  local out="" rc=0
  set +e
  out="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m1" --bucket "$bucket" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected duplicate index.sh run (same version) to fail"
  fi
  assert_contains "$out" "refusing to overwrite" "AC3 exact duplicate refusal"
  assert_contains "$out" "$v1" "AC3 exact duplicate existing version"

  # 3. Same commit rebuilt with new build number (185) refuses to overwrite, prints existing
  #    version v1, and writes zero objects for v2 or by-build/185.
  set +e
  out="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m2" --bucket "$bucket" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected duplicate index.sh run (same commit, new build number) to fail"
  fi
  assert_contains "$out" "refusing to overwrite" "AC3 same-commit refusal"
  assert_contains "$out" "$v1" "AC3 same-commit existing version"

  local gcs_root="${state}/gcs/${bucket}"
  [ ! -e "${gcs_root}/releases/${v2}/release.json" ] || fail "must not write release.json for duplicate commit"
  [ ! -e "${gcs_root}/releases/by-build/185" ] || fail "must not write by-build/185 for duplicate commit"
  assert_contains "$(cat "${gcs_root}/releases/by-hash/${short_c}")" "$v1" "by-hash preserved"
  assert_contains "$(cat "${gcs_root}/releases/latest")" "$v1" "latest preserved"

  # 4. Different commit reusing build number 184 also refuses to overwrite and prints v1.
  set +e
  out="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m_other" --bucket "$bucket" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected duplicate build number to fail"
  fi
  assert_contains "$out" "refusing to overwrite" "AC3 duplicate build refusal"
  assert_contains "$out" "$v1" "AC3 duplicate build existing version"

  # 5. Also test --local-dir offline backend refusal + existing version print.
  local mirror="${work}/local-mirror"
  run_clean_env bash "$INDEX_SCRIPT" --file "$m1" --local-dir "$mirror" >/dev/null
  set +e
  out="$(run_clean_env bash "$INDEX_SCRIPT" --file "$m2" --local-dir "$mirror" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected --local-dir duplicate commit to fail"
  fi
  assert_contains "$out" "$v1" "AC3 local-dir existing version"
  [ ! -e "${mirror}/releases/${v2}/release.json" ] || fail "local-dir wrote duplicate release.json"

  # 5b. Commit shortHash/build containing "401"/"403" (e.g. 401deadbe, build 403) AND
  #     bucket names containing "bucket" (RELEASE_BUCKET=hugo-test-bucket) must index cleanly.
  local commit_401="401deadbeeff00d0123456789abcdef012345678"
  local short_401="401deadbe"
  local v_401="${base_ver}.403.${short_401}"
  local m_401="${work}/m_401.json"
  write_manifest "$m_401" "$v_401" "403" "$commit_401"
  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m_401" --bucket "$bucket" >/dev/null
  [ -f "${gcs_root}/releases/by-hash/${short_401}" ] || fail "expected 401deadbe shortHash to index cleanly"
  [ -f "${gcs_root}/releases/by-build/403" ] || fail "expected build 403 to index cleanly"

  local named_bucket="hugo-test-bucket"
  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    RELEASE_BUCKET="$named_bucket" \
    bash "$INDEX_SCRIPT" --file "$m_401" >/dev/null
  [ -f "${state}/gcs/${named_bucket}/releases/${v_401}/release.json" ] || fail "expected RELEASE_BUCKET=hugo-test-bucket to index cleanly"
  [ -f "${state}/gcs/${named_bucket}/releases/latest" ] || fail "expected releases/latest in hugo-test-bucket"

  # 5c. Monotonic releases/latest: indexing older build 12 after build 15 is at latest
  #     writes releases/0.1.0.12.<sha>/release.json without regressing releases/latest,
  #     while a higher semver (0.2.0.1.<sha>) advances releases/latest cleanly.
  local mono_bucket="hugo-mono-bucket"
  local mono_gcs="${state}/gcs/${mono_bucket}"
  local sha15="1515151515151515151515151515151515151515"
  local sha12="1212121212121212121212121212121212121212"
  local sha20="2020202020202020202020202020202020202020"
  local sha18="1818181818181818181818181818181818181818"
  local sha_next_minor="2222222222222222222222222222222222222222"
  local v15="${base_ver}.15.${sha15:0:9}"
  local v12="${base_ver}.12.${sha12:0:9}"
  local v18="${base_ver}.18.${sha18:0:9}"
  local v20="${base_ver}.20.${sha20:0:9}"
  local v_next_minor="0.2.0.1.${sha_next_minor:0:9}"
  local m15="${work}/m15.json" m12="${work}/m12.json" m18="${work}/m18.json" m_next="${work}/m_next.json"
  write_manifest "$m15" "$v15" "15" "$sha15"
  write_manifest "$m12" "$v12" "12" "$sha12"
  write_manifest "$m18" "$v18" "18" "$sha18"
  write_manifest "$m_next" "$v_next_minor" "1" "$sha_next_minor"

  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m15" --bucket "$mono_bucket" >/dev/null
  assert_contains "$(cat "${mono_gcs}/releases/latest")" "$v15" "latest initialized to build 15"

  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m12" --bucket "$mono_bucket" >/dev/null
  [ -f "${mono_gcs}/releases/${v12}/release.json" ] || fail "older build 12 release.json must still be written"
  [ -f "${mono_gcs}/releases/by-build/12" ] || fail "older build 12 by-build pointer must be written"
  [ -f "${mono_gcs}/releases/by-hash/${sha12:0:9}" ] || fail "older build 12 by-hash pointer must be written"
  assert_contains "$(cat "${mono_gcs}/releases/latest")" "$v15" "older build 12 must not regress latest from build 15"
  assert_not_contains "$(cat "${mono_gcs}/releases/latest")" "$v12" "latest must not point to older build 12"

  # 5d. Concurrent CAS race on releases/latest: build 18 sees latest at build 15, another
  #     writer advances latest to build 20 before build 18's conditional cp runs -> 412
  #     triggers retry, sees build 20 > 18, and keeps latest at build 20!
  local race_ptr="${work}/race-latest-v20.json"
  python3 - "$race_ptr" "$v20" "$sha20" <<'PY'
import json, sys
out, ver, sha = sys.argv[1:4]
json.dump({
    "version": ver,
    "build": 20,
    "commit": sha,
    "shortHash": sha[:9],
    "release": f"releases/{ver}/release.json",
}, open(out, "w", encoding="utf-8"), indent=2)
PY
  rm -f "$state/race.injected"
  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    FAKE_GCLOUD_RACE_LATEST_FILE="$race_ptr" \
    bash "$INDEX_SCRIPT" --file "$m18" --bucket "$mono_bucket" >/dev/null
  [ -f "$state/race.injected" ] || fail "expected CAS race injection to fire"
  [ -f "${mono_gcs}/releases/${v18}/release.json" ] || fail "build 18 release.json must be written"
  assert_contains "$(cat "${mono_gcs}/releases/latest")" "$v20" "CAS retry must keep concurrent newer build 20 in latest"
  assert_not_contains "$(cat "${mono_gcs}/releases/latest")" "$v18" "build 18 must not clobber concurrent build 20"

  # Higher semver (0.2.0.1) advances latest past 0.1.0.20.
  run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
    bash "$INDEX_SCRIPT" --file "$m_next" --bucket "$mono_bucket" >/dev/null
  assert_contains "$(cat "${mono_gcs}/releases/latest")" "$v_next_minor" "higher semver 0.2.0.1 must advance latest"

  # Also verify --local-dir monotonic latest behavior (build 12 after build 15 keeps 15).
  local mono_mirror="${work}/mono-mirror"
  run_clean_env bash "$INDEX_SCRIPT" --file "$m15" --local-dir "$mono_mirror" >/dev/null
  run_clean_env bash "$INDEX_SCRIPT" --file "$m12" --local-dir "$mono_mirror" >/dev/null
  [ -f "${mono_mirror}/releases/${v12}/release.json" ] || fail "local-dir older build 12 must still write release.json"
  assert_contains "$(cat "${mono_mirror}/releases/latest")" "$v15" "local-dir older build 12 must not regress latest"

  # 6. Storage 403 PERMISSION_DENIED must report the permission error, never false duplicate,
  #    AND must redact caller emails and bearer/OAuth tokens from gcloud stderr.
  set +e
  out="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" FAKE_GCLOUD_PERM_DENIED=1 \
    bash "$INDEX_SCRIPT" --file "$m1" --bucket "$bucket" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected 403 PERMISSION_DENIED to fail"
  fi
  assert_contains "$out" "PERMISSION_DENIED" "AC3 permission denied error surfaced"
  assert_not_contains "$out" "refusing to overwrite" "403 must not misreport overwrite"
  assert_contains "$out" "<redacted-email>" "AC3 email redacted from gcloud stderr"
  assert_contains "$out" "<redacted-token>" "AC3 token redacted from gcloud stderr"
  assert_not_contains "$out" "caller@acme.test" "caller email must not leak in stderr"
  assert_not_contains "$out" "hugo-installer@demo-proj.iam.gserviceaccount.com" "SA email must not leak in stderr"
  assert_not_contains "$out" "eyJhbGciOiJSUzI1NiJ9.secret" "Bearer token must not leak in stderr"
  assert_not_contains "$out" "ya29.a0AfH6SM_secretToken123" "OAuth ya29 token must not leak in stderr"

  # 6b. Non-404 network/DNS errors and missing-bucket 404s must abort rather than look like absent objects.
  set +e
  out="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" FAKE_GCLOUD_NETWORK_ERR=1 \
    bash "$INDEX_SCRIPT" --file "$m_other" --bucket "$bucket" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected network error to fail instead of treating object as absent"
  fi
  assert_contains "$out" "missing or inaccessible" "network error surfaced up-front"

  set +e
  out="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" FAKE_GCLOUD_CAT_ERR=1 \
    bash "$INDEX_SCRIPT" --file "$m_other" --bucket "$bucket" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected cat network error to fail instead of treating object as absent"
  fi
  assert_contains "$out" "failed to read" "cat network error surfaced as read failure"

  set +e
  out="$(run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" FAKE_GCLOUD_BUCKET_MISSING=1 \
    bash "$INDEX_SCRIPT" --file "$m_other" --bucket "$bucket" 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected missing bucket 404 to fail instead of treating object as absent"
  fi
  assert_contains "$out" "missing or inaccessible" "missing bucket surfaced up-front"

  # 7. Schema validation rejects dev version, tag instead of @sha256: digest, missing image,
  #    string build number, and boolean build number.
  local bad_dev="${work}/bad-dev.json" bad_tag="${work}/bad-tag.json" bad_missing="${work}/bad-missing.json"
  local bad_str_build="${work}/bad-str-build.json" bad_bool_build="${work}/bad-bool-build.json"
  cat >"$bad_dev" <<'EOF'
{"version":"0.1.0.0.dev","build":0,"commit":"unknown","images":{"hugo-cloud":"x@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}
EOF
  python3 - "$m1" "$bad_tag" "$bad_missing" "$bad_str_build" "$bad_bool_build" <<'PY'
import json, sys
base = json.load(open(sys.argv[1], encoding="utf-8"))
t = dict(base); t["images"] = dict(base["images"]); t["images"]["web"] = "us-central1-docker.pkg.dev/demo/hugo/web:0.1.0.184.abcdef012"
json.dump(t, open(sys.argv[2], "w", encoding="utf-8"))
m = dict(base); m["images"] = dict(base["images"]); del m["images"]["hugod"]
json.dump(m, open(sys.argv[3], "w", encoding="utf-8"))
sb = dict(base); sb["build"] = "184"
json.dump(sb, open(sys.argv[4], "w", encoding="utf-8"))
bb = dict(base); bb["build"] = True
json.dump(bb, open(sys.argv[5], "w", encoding="utf-8"))
PY

  for bad in "$bad_dev" "$bad_tag" "$bad_missing" "$bad_str_build" "$bad_bool_build"; do
    set +e
    run_clean_env PATH="${fake_bin}:$PATH" FAKE_STATE="$state" \
      bash "$INDEX_SCRIPT" --file "$bad" --bucket "$bucket" >/dev/null 2>&1
    rc=$?
    set -e
    if [ "$rc" -eq 0 ]; then
      fail "expected schema validation to reject $bad"
    fi
  done
}

# AC-4: Clean checkout contracts — script syntax/permissions, Make global-var hygiene,
# images.yml workflow structure (async push main + workflow_dispatch, WIF, never deploys),
# and dist/ gitignore hygiene.
test_AC4_clean_checkout_contracts_workflow_and_make_hygiene() {
  [ -x "$IMAGES_SCRIPT" ] || fail "scripts/release/images.sh must be executable"
  [ -x "$INDEX_SCRIPT" ] || fail "scripts/release/index.sh must be executable"
  [ -x "${ROOT}/tests/infra/release_json_test.sh" ] || fail "tests/infra/release_json_test.sh must be executable"
  bash -n "$IMAGES_SCRIPT"
  bash -n "$INDEX_SCRIPT"
  bash -n "${ROOT}/tests/infra/release_json_test.sh"

  # Verify dist/release.json is gitignored so local runs leave working tree clean.
  git -C "$ROOT" check-ignore -q dist/release.json || fail "dist/release.json must be gitignored"

  # Verify make/release/images.mk does not pollute global Make variables.
  local probe_mk="${TMP_ROOT}/probe-images.mk"
  cat >"$probe_mk" <<'EOF'
.PHONY: probe-images-origins
probe-images-origins:
	@echo "PUSH=$(origin PUSH) IMAGES=$(origin IMAGES) RELEASE_JSON=$(origin RELEASE_JSON) IMAGE_REPO=$(origin IMAGE_REPO) PROJECT=$(origin PROJECT) REGION=$(origin REGION) AR_REPO=$(origin AR_REPO) PLATFORMS=$(origin PLATFORMS) RELEASE_BUCKET=$(origin RELEASE_BUCKET) SKIP_INDEX=$(origin SKIP_INDEX)"
EOF
  local origins
  origins="$(run_clean_env make -C "$ROOT" --no-print-directory -f Makefile -f "$probe_mk" probe-images-origins)"
  assert_eq "$origins" \
    "PUSH=undefined IMAGES=undefined RELEASE_JSON=undefined IMAGE_REPO=undefined PROJECT=undefined REGION=undefined AR_REPO=undefined PLATFORMS=undefined RELEASE_BUCKET=undefined SKIP_INDEX=undefined" \
    "global Make variable origins"

  # Verify make help lists images target.
  local help_out
  help_out="$(run_clean_env make -C "$ROOT" --no-print-directory help)"
  grep -Eq '^  images ' <<<"$help_out" || fail "make help missing 'images' target"

  # Verify .github/workflows/images.yml contract: push main + workflow_dispatch, NOT pull_request,
  # OIDC id-token: write, GCP WIF auth (no static keys), single version job, NEVER deploys.
  [ -f "$WORKFLOW_FILE" ] || fail "missing .github/workflows/images.yml"
  local wf
  wf="$(grep -Ev '^[[:space:]]*#' "$WORKFLOW_FILE")"
  assert_contains "$wf" "push:" "workflow push trigger"
  assert_contains "$wf" "- main" "workflow main branch trigger"
  assert_contains "$wf" "workflow_dispatch:" "workflow_dispatch trigger"
  assert_not_contains "$wf" "pull_request" "workflow must not be a PR check"
  assert_contains "$wf" "id-token: write" "workflow OIDC id-token permission"
  assert_contains "$wf" "google-github-actions/auth@v2" "workflow GCP WIF auth action"
  assert_contains "$wf" "workload_identity_provider:" "workflow WIF provider"
  assert_not_contains "$wf" "credentials_json" "workflow must never use static GCP keys"
  assert_contains "$wf" "sigstore/cosign-installer" "workflow installs cosign"
  assert_contains "$wf" "make images" "workflow invokes make images"
  assert_contains "$wf" "PUSH=1" "workflow pushes multi-arch images"
  assert_not_contains "$wf" "make deploy" "workflow must never deploy"
  assert_not_contains "$wf" "helm upgrade" "workflow must never run helm upgrade"
  assert_not_contains "$wf" "kubectl apply" "workflow must never run kubectl apply"

  # Validate workflow YAML syntax if PyYAML is available, otherwise validate indentation/structure.
  python3 - "$WORKFLOW_FILE" <<'PY'
import sys
txt = open(sys.argv[1], encoding="utf-8").read()
try:
    import yaml
    doc = yaml.safe_load(txt)
    if not isinstance(doc, dict):
        sys.exit("workflow YAML did not parse to mapping")
    on_cfg = doc.get("on", doc.get(True))
    if not isinstance(on_cfg, dict) or "push" not in on_cfg or "workflow_dispatch" not in on_cfg or "pull_request" in on_cfg:
        sys.exit(f"unexpected workflow triggers: {on_cfg!r}")
    jobs = doc.get("jobs", {})
    if "version" not in jobs or "images" not in jobs:
        sys.exit(f"expected version and images jobs, got: {list(jobs.keys())!r}")
    if jobs["images"].get("needs") != "version":
        sys.exit("images job must depend on version job")

    # CR-004: gate push-to-main builds behind vars.HUGO_BUILD_IMAGES_ON_MAIN == 'true'
    # with zero-job skip when unset and push-scoped concurrency cancellation.
    want_ver_if = "github.event_name == 'workflow_dispatch' || vars.HUGO_BUILD_IMAGES_ON_MAIN == 'true'"
    got_ver_if = str(jobs["version"].get("if", "")).strip()
    if got_ver_if != want_ver_if:
        sys.exit(f"version job if mismatch: got {got_ver_if!r}, want {want_ver_if!r}")
    for ev, var_val, want_run in (
        ("push", "", False),
        ("push", "false", False),
        ("push", "true", True),
        ("workflow_dispatch", "", True),
        ("workflow_dispatch", "false", True),
    ):
        py_expr = (
            got_ver_if.replace("&&", " and ")
            .replace("||", " or ")
            .replace("github.event_name", repr(ev))
            .replace("vars.HUGO_BUILD_IMAGES_ON_MAIN", repr(var_val))
        )
        got_run = bool(eval(py_expr, {"__builtins__": {}}, {}))
        if got_run is not want_run:
            sys.exit(f"version.if eval mismatch for event={ev} var={var_val!r}: got {got_run}, want {want_run}")

    got_img_if = str(jobs["images"].get("if", "")).strip()
    if got_img_if != "needs.version.result == 'success'":
        sys.exit(f"images job must guard on needs.version.result == 'success', got {got_img_if!r}")

    conc = doc.get("concurrency") or {}
    want_group = "images-${{ github.event_name == 'push' && github.ref || github.sha }}"
    want_cancel = "${{ github.event_name == 'push' }}"
    if conc.get("group") != want_group:
        sys.exit(f"images.yml concurrency.group mismatch: got {conc.get('group')!r}, want {want_group!r}")
    if conc.get("cancel-in-progress") != want_cancel:
        sys.exit(f"images.yml concurrency.cancel-in-progress mismatch: got {conc.get('cancel-in-progress')!r}, want {want_cancel!r}")
except ImportError:
    if "\t" in txt:
        sys.exit("YAML must not contain literal tab characters")
PY
}

# AC-5 (CR-025): Parallel multi-image builds (`IMAGE_BUILD_JOBS` / `--jobs N`) overlap concurrently,
# produce identical deterministic release.json, reject invalid --jobs values, and fail closed without
# writing partial release.json when any concurrent build fails.
test_AC5_cr025_parallel_image_builds() {
  local work="${TMP_ROOT}/ac5-parallel"
  local fake_bin="${work}/bin" state="${work}/state"
  mkdir -p "$work" "$fake_bin" "$state"
  local timing_log="${state}/timing.log"
  : > "$timing_log"

  cat > "${fake_bin}/docker" <<EOF
#!/usr/bin/env bash
set -euo pipefail
sub="\${1:-}"; shift || true
[ "\$sub" = "build" ] || exit 91
tag="" iid_file=""
while [ \$# -gt 0 ]; do
  case "\$1" in
    --tag|-t) tag="\$2"; shift 2 ;;
    --iidfile) iid_file="\$2"; shift 2 ;;
    --file|-f|--build-arg) shift 2 ;;
    *) shift ;;
  esac
done
name="\${tag##*/}"
name="\${name%%:*}"
if [ "\${FAKE_FAIL_IMAGE:-}" = "\$name" ]; then
  echo "synthetic build failure for \$name" >&2
  exit 13
fi
printf 'start %s %s\n' "\$name" "\$(date +%s)" >> "${timing_log}"
sleep 1
printf 'end %s %s\n' "\$name" "\$(date +%s)" >> "${timing_log}"
digest="\$(printf 'par|%s' "\$tag" | sha256sum | awk '{print "sha256:" \$1}')"
printf '%s\n' "\$digest" > "\$iid_file"
EOF
  chmod +x "${fake_bin}/docker"

  local out_par="${work}/release-par.json"
  local out_seq="${work}/release-seq.json"

  # 1. Parallel run with --jobs 4 overlaps all 4 images in ~1s instead of >=4s.
  run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" \
    bash "$IMAGES_SCRIPT" --no-push --jobs 4 \
      --images "hugo-cloud,hugod,hugo-boxd,web" \
      --out "$out_par" >/dev/null
  [ -f "$out_par" ] || fail "parallel images.sh did not write release.json"
  python3 - "$timing_log" "$out_par" <<'PY'
import json, sys
starts, ends = {}, {}
for line in open(sys.argv[1], encoding="utf-8"):
    act, name, ts = line.strip().split()
    (starts if act == "start" else ends)[name] = int(ts)
assert set(starts) == {"hugo-cloud", "hugod", "hugo-boxd", "web"}, starts
assert max(starts.values()) <= min(ends.values()), f"expected parallel overlap across 4 images: starts={starts} ends={ends}"
doc = json.load(open(sys.argv[2], encoding="utf-8"))
assert sorted(doc["images"].keys()) == ["hugo-boxd", "hugo-cloud", "hugod", "web"], doc["images"]
PY

  # 2. Sequential --jobs 1 produces identical image digests map.
  run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" \
    bash "$IMAGES_SCRIPT" --no-push --jobs 1 \
      --images "hugo-cloud,hugod,hugo-boxd,web" \
      --out "$out_seq" >/dev/null
  python3 - "$out_par" "$out_seq" <<'PY'
import json, sys
a, b = json.load(open(sys.argv[1])), json.load(open(sys.argv[2]))
assert a["images"] == b["images"], f"parallel vs sequential release.json mismatch: {a['images']} != {b['images']}"
PY

  # 3. Fail-closed on concurrent image error: non-zero exit AND no release.json written.
  local out_fail="${work}/release-fail.json" fail_rc=0 fail_err=""
  set +e
  fail_err="$(run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" FAKE_FAIL_IMAGE="hugod" \
    bash "$IMAGES_SCRIPT" --no-push --jobs 4 --images "hugo-cloud,hugod,web" --out "$out_fail" 2>&1)"
  fail_rc=$?
  set -e
  assert_eq "$fail_rc" "13" "parallel failure exit code"
  assert_contains "$fail_err" "synthetic build failure for hugod" "parallel failure prints failing image log"
  [ ! -e "$out_fail" ] || fail "release.json must not be written when a parallel image build fails"

  # 4. Invalid --jobs / IMAGE_BUILD_CONCURRENCY values exit 2.
  local bad_rc=0
  for bad in 0 -1 abc; do
    set +e
    run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" \
      bash "$IMAGES_SCRIPT" --no-push --jobs "$bad" --images "web" --out "${work}/bad.json" >/dev/null 2>&1
    bad_rc=$?
    set -e
    assert_eq "$bad_rc" "2" "invalid --jobs=${bad} must exit 2"
  done

  set +e
  run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" IMAGE_BUILD_CONCURRENCY="0" \
    bash "$IMAGES_SCRIPT" --no-push --images "web" --out "${work}/bad-conc.json" >/dev/null 2>&1
  bad_rc=$?
  set -e
  assert_eq "$bad_rc" "2" "invalid IMAGE_BUILD_CONCURRENCY=0 must exit 2"

  # 5. Disk-aware concurrency auto-scaling (CR-025 live dev-deploy telemetry):
  #    - < 25 GiB free disk (e.g. 14 GiB GitHub ubuntu-latest) auto-caps to 2.
  #    - < 10 GiB free disk auto-caps to 1.
  #    - >= 25 GiB free disk defaults to 4.
  #    - Explicit IMAGE_BUILD_CONCURRENCY / --jobs overrides disk auto-cap.
  local disk14_out disk8_out disk60_out override_out
  disk14_out="$(run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" HUGO_IMAGES_FREE_DISK_GB=14 \
    bash "$IMAGES_SCRIPT" --no-push --images "hugo-cloud,hugod,web" --out "${work}/disk14.json" 2>&1)"
  assert_contains "$disk14_out" "auto-capping concurrency to 2" "14 GiB free disk auto-caps to 2"
  assert_contains "$disk14_out" "(jobs=2," "14 GiB free disk runs jobs=2"

  disk8_out="$(run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" HUGO_IMAGES_FREE_DISK_GB=8 \
    bash "$IMAGES_SCRIPT" --no-push --images "hugo-cloud,hugod" --out "${work}/disk8.json" 2>&1)"
  assert_contains "$disk8_out" "auto-capping concurrency to 1" "8 GiB free disk auto-caps to 1"
  assert_not_contains "$disk8_out" "concurrently" "jobs=1 runs sequentially"

  disk60_out="$(run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" HUGO_IMAGES_FREE_DISK_GB=60 \
    bash "$IMAGES_SCRIPT" --no-push --images "hugo-cloud,hugod,web" --out "${work}/disk60.json" 2>&1)"
  assert_contains "$disk60_out" "(jobs=4," "60 GiB free disk defaults to jobs=4"

  override_out="$(run_clean_env PATH="${fake_bin}:$PATH" DOCKER_BIN="${fake_bin}/docker" HUGO_IMAGES_FREE_DISK_GB=14 IMAGE_BUILD_CONCURRENCY=3 \
    bash "$IMAGES_SCRIPT" --no-push --images "hugo-cloud,hugod,web" --out "${work}/override.json" 2>&1)"
  assert_not_contains "$override_out" "auto-capping" "explicit IMAGE_BUILD_CONCURRENCY skips disk auto-cap"
  assert_contains "$override_out" "(jobs=3," "explicit IMAGE_BUILD_CONCURRENCY=3 honored"
}

run_test test_AC1_images_build_push_sign_and_index_resolve_by_hash
run_test test_AC2_mismatched_version_build_arg_fails_at_assert_line
run_test test_AC3_index_refuses_overwrite_on_duplicate_commit_and_prints_existing_version
run_test test_AC4_clean_checkout_contracts_workflow_and_make_hygiene
run_test test_AC5_cr025_parallel_image_builds

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
