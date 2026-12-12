#!/usr/bin/env bash
# Acceptance tests for BOX-IMAGE: Computer image (Debian, Xvfb, Chromium, hugo-boxd, headless hugod).
# Maps every acceptance criterion (AC-1..AC-3) to a named test function.
set -euo pipefail

# Scrub git local env vars and buildinfo overrides so host/hook env never leaks.
while IFS= read -r _git_var; do
  [ -n "$_git_var" ] && unset "$_git_var"
done < <(git rev-parse --local-env-vars 2>/dev/null || printf '%s\n' \
  GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE GIT_OBJECT_DIRECTORY \
  GIT_ALTERNATE_OBJECT_DIRECTORIES GIT_COMMON_DIR)
unset _git_var
unset BUILDINFO_ROOT BUILD_NUMBER GITHUB_RUN_NUMBER RELEASE_SHA COMMIT_HASH GITHUB_SHA BUILD_DATE VERSION

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
BUILDINFO_SCRIPT="$REPO_ROOT/scripts/buildinfo.sh"
DOCKERFILE="$REPO_ROOT/images/computer/Dockerfile"
POLICY_FILE="$REPO_ROOT/images/computer/chrome-policy.json"
START_SCRIPT="$REPO_ROOT/images/computer/start.sh"

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-computer-image-test.XXXXXX")"
CONTAINERS_FILE="$TMP_ROOT/containers.txt"
: > "$CONTAINERS_FILE"

IMAGE_TAG="${HUGO_COMPUTER_IMAGE_TAG:-hugo-computer:test-$$}"
KEEP_IMAGE="${HUGO_COMPUTER_KEEP_IMAGE:-0}"
BUILT_IMAGE=0

PASS_COUNT=0
FAIL_COUNT=0

cleanup() {
  if [ -f "$CONTAINERS_FILE" ]; then
    while IFS= read -r cid; do
      if [ -n "$cid" ]; then
        docker rm -f "$cid" >/dev/null 2>&1 || true
      fi
    done < "$CONTAINERS_FILE"
  fi
  if [ "$BUILT_IMAGE" -eq 1 ] && [ "$KEEP_IMAGE" != "1" ]; then
    docker rmi -f "$IMAGE_TAG" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT

track_container() {
  printf '%s\n' "$1" >> "$CONTAINERS_FILE"
}

fail() {
  printf '    FAIL: %s\n' "$*" >&2
  return 1
}

run_test() {
  local name="$1"
  printf '=== RUN %s ===\n' "$name"
  local rc=0
  set +e
  (
    set -euo pipefail
    "$name"
  )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    PASS_COUNT=$((PASS_COUNT + 1))
    printf -- '--- PASS %s\n' "$name"
  else
    FAIL_COUNT=$((FAIL_COUNT + 1))
    printf -- '--- FAIL %s (exit %d)\n' "$name" "$rc" >&2
  fi
}

command -v docker >/dev/null 2>&1 || {
  echo "docker CLI not found on PATH" >&2
  exit 1
}
docker info >/dev/null 2>&1 || {
  echo "docker daemon is not reachable" >&2
  exit 1
}

build_env="$(BUILDINFO_ROOT="$REPO_ROOT" "$BUILDINFO_SCRIPT" --env)"
BUILD_VERSION="$(awk -F= '$1 == "VERSION" { print $2; exit }' <<<"$build_env")"
BUILD_BASE_VERSION="$(awk -F= '$1 == "BASE_VERSION" { print $2; exit }' <<<"$build_env")"
BUILD_NUM="$(awk -F= '$1 == "BUILD_NUMBER" { print $2; exit }' <<<"$build_env")"
BUILD_COMMIT="$(awk -F= '$1 == "COMMIT_HASH" { print $2; exit }' <<<"$build_env")"
BUILD_DATE="$(awk -F= '$1 == "BUILD_DATE" { print $2; exit }' <<<"$build_env")"
if [ "$BUILD_COMMIT" = "unknown" ]; then
  BUILD_SHORT_HASH="dev"
else
  BUILD_SHORT_HASH="${BUILD_COMMIT:0:9}"
fi

if [[ ! "$BUILD_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
  echo "invalid 5-part version from buildinfo.sh: '$BUILD_VERSION'" >&2
  exit 1
fi

printf 'Building %s (version=%s)...\n' "$IMAGE_TAG" "$BUILD_VERSION"
docker build \
  --file "$DOCKERFILE" \
  --build-arg "VERSION=${BUILD_VERSION}" \
  --build-arg "BASE_VERSION=${BUILD_BASE_VERSION}" \
  --build-arg "BUILD_NUMBER=${BUILD_NUM}" \
  --build-arg "COMMIT_HASH=${BUILD_COMMIT}" \
  --build-arg "BUILD_DATE=${BUILD_DATE}" \
  --tag "$IMAGE_TAG" \
  "$REPO_ROOT"
BUILT_IMAGE=1

# AC-1: Given the image, when a container starts with HUGO_BOX_TOKEN, then
# hugo-boxd answers `/healthz` with the image's 5-part version within 10 s.
test_AC1_container_starts_with_token_and_healthz_answers_5part_version() {
  local cname="hugo-box-ac1-$$"
  local secret_token="box_tok_ac1_secret_do_not_log_9f8e7d6c"
  track_container "$cname"

  local start_s deadline_s
  start_s="$(date +%s)"
  deadline_s=$((start_s + 10))

  docker run -d \
    --name "$cname" \
    -e "HUGO_BOX_TOKEN=${secret_token}" \
    -p "127.0.0.1::7718" \
    "$IMAGE_TAG" >/dev/null

  local host_port=""
  local port_tries=0
  while [ "$port_tries" -lt 30 ]; do
    host_port="$(docker port "$cname" 7718/tcp 2>/dev/null | awk -F: 'NR==1 { print $NF }')"
    if [ -n "$host_port" ]; then
      break
    fi
    port_tries=$((port_tries + 1))
    sleep 0.1
  done
  [ -n "$host_port" ] || fail "failed to resolve published host port for 7718/tcp"

  local health_url="http://127.0.0.1:${host_port}/healthz"
  local headers_file="$TMP_ROOT/ac1-headers.txt"
  local body_file="$TMP_ROOT/ac1-body.json"
  local answered=0

  while true; do
    local now_s
    now_s="$(date +%s)"
    if [ "$now_s" -gt "$deadline_s" ]; then
      break
    fi
    local running
    running="$(docker inspect --format '{{.State.Running}}' "$cname" 2>/dev/null || printf 'false')"
    if [ "$running" != "true" ]; then
      fail "container exited before /healthz answered; logs: $(docker logs "$cname" 2>&1 || true)"
    fi
    if curl -fsS --max-time 2 -D "$headers_file" -o "$body_file" "$health_url" 2>/dev/null; then
      answered=1
      break
    fi
    sleep 0.1
  done

  local elapsed_s
  elapsed_s=$(( $(date +%s) - start_s ))
  [ "$answered" -eq 1 ] || fail "hugo-boxd /healthz did not answer within 10 s (logs: $(docker logs "$cname" 2>&1 || true))"
  [ "$elapsed_s" -le 10 ] || fail "hugo-boxd /healthz took ${elapsed_s}s (> 10 s)"
  printf '  /healthz answered in %ds on 127.0.0.1:%s\n' "$elapsed_s" "$host_port"

  python3 - "$headers_file" "$body_file" "$BUILD_VERSION" "$BUILD_BASE_VERSION" "$BUILD_NUM" "$BUILD_COMMIT" "$BUILD_SHORT_HASH" "$BUILD_DATE" <<'PY'
import json
import re
import sys

hdr_path, body_path, want_ver, want_base, want_build, want_commit, want_short, want_date = sys.argv[1:9]

headers = {}
with open(hdr_path, "r", encoding="utf-8", errors="replace") as f:
    for line in f:
        if ":" in line:
            k, v = line.split(":", 1)
            headers[k.strip().lower()] = v.strip()

got_hdr_ver = headers.get("x-hugo-version", "")
if got_hdr_ver != want_ver:
    sys.exit(f"X-Hugo-Version={got_hdr_ver!r}, want {want_ver!r}")
if not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)", got_hdr_ver):
    sys.exit(f"X-Hugo-Version is not 5-part: {got_hdr_ver!r}")
if headers.get("x-hugo-commit", "") != want_short:
    sys.exit(f"X-Hugo-Commit={headers.get('x-hugo-commit')!r}, want {want_short!r}")
if "no-store" not in headers.get("cache-control", "").lower():
    sys.exit(f"Cache-Control={headers.get('cache-control')!r}, want no-store")

with open(body_path, "r", encoding="utf-8") as f:
    payload = json.load(f)

expected = {
    "status": "ok",
    "service": "hugo-boxd",
    "version": want_ver,
    "baseVersion": want_base,
    "build": want_build,
    "commit": want_commit,
    "shortHash": want_short,
    "buildDate": want_date,
}
for k, v in expected.items():
    if payload.get(k) != v:
        sys.exit(f"/healthz body {k}={payload.get(k)!r}, want {v!r}")
PY

  # Verify HEAD 200 and POST 405 with version headers.
  local head_code post_code post_hdr="$TMP_ROOT/ac1-post-headers.txt"
  head_code="$(curl -sS -I -o /dev/null -w '%{http_code}' "$health_url")"
  [ "$head_code" = "200" ] || fail "HEAD /healthz returned HTTP $head_code, want 200"
  post_code="$(curl -sS -X POST -D "$post_hdr" -o /dev/null -w '%{http_code}' "$health_url")"
  [ "$post_code" = "405" ] || fail "POST /healthz returned HTTP $post_code, want 405"
  grep -qi "^x-hugo-version:[[:space:]]*${BUILD_VERSION}" "$post_hdr" || \
    fail "POST /healthz 405 missing X-Hugo-Version header"

  # Verify hugod is NOT running when HUGO_COMPANION_LINK is unset.
  if docker exec "$cname" pgrep -x hugod >/dev/null 2>&1; then
    fail "hugod should not start when HUGO_COMPANION_LINK is unset"
  fi

  # Verify HUGO_BOX_TOKEN is never leaked to container logs.
  local logs
  logs="$(docker logs "$cname" 2>&1 || true)"
  if printf '%s' "$logs" | grep -Fq "$secret_token"; then
    fail "container logs leaked HUGO_BOX_TOKEN"
  fi

  # Verify graceful SIGTERM shutdown exits 0.
  docker stop -t 5 "$cname" >/dev/null
  local exit_code
  exit_code="$(docker inspect --format '{{.State.ExitCode}}' "$cname")"
  [ "$exit_code" = "0" ] || fail "expected graceful SIGTERM exit code 0, got $exit_code"

  docker rm -f "$cname" >/dev/null 2>&1 || true
}

# AC-2: Given no HUGO_BOX_TOKEN, when it starts, then hugo-boxd exits 1 with
# `HUGO_BOX_TOKEN required`.
test_AC2_missing_box_token_exits_1_with_required_message() {
  local out rc

  # 1. HUGO_BOX_TOKEN unset
  rc=0
  out="$(docker run --rm "$IMAGE_TAG" 2>&1)" || rc=$?
  [ "$rc" -eq 1 ] || fail "unset HUGO_BOX_TOKEN exited $rc, want 1 (output: $out)"
  printf '%s' "$out" | grep -Fq "HUGO_BOX_TOKEN required" || \
    fail "unset HUGO_BOX_TOKEN output missing 'HUGO_BOX_TOKEN required': $out"

  # 2. HUGO_BOX_TOKEN empty string
  rc=0
  out="$(docker run --rm -e "HUGO_BOX_TOKEN=" "$IMAGE_TAG" 2>&1)" || rc=$?
  [ "$rc" -eq 1 ] || fail "empty HUGO_BOX_TOKEN exited $rc, want 1 (output: $out)"
  printf '%s' "$out" | grep -Fq "HUGO_BOX_TOKEN required" || \
    fail "empty HUGO_BOX_TOKEN output missing 'HUGO_BOX_TOKEN required': $out"

  # 3. HUGO_BOX_TOKEN whitespace-only
  rc=0
  out="$(docker run --rm -e "HUGO_BOX_TOKEN=   " "$IMAGE_TAG" 2>&1)" || rc=$?
  [ "$rc" -eq 1 ] || fail "whitespace HUGO_BOX_TOKEN exited $rc, want 1 (output: $out)"
  printf '%s' "$out" | grep -Fq "HUGO_BOX_TOKEN required" || \
    fail "whitespace HUGO_BOX_TOKEN output missing 'HUGO_BOX_TOKEN required': $out"
}

# AC-3: Clean checkout deliverables — OCI labels, build version mismatch guard,
# unprivileged user `hugo` (/home/hugo), conditional headless `hugod` when
# HUGO_COMPANION_LINK is set, managed Chrome policy, Chromium headless launch,
# Xvfb/fluxbox/xdotool/x11vnc/Node/Python(venv)/Bash/git/bubblewrap, and AC coverage.
test_AC3_image_deliverables_policy_unprivileged_user_hugod_and_headless_chromium() {
  # 1. Shell syntax checks on deliverables.
  [ -x "$START_SCRIPT" ] || fail "images/computer/start.sh must be executable"
  [ -x "$REPO_ROOT/tests/infra/computer_image_test.sh" ] || fail "tests/infra/computer_image_test.sh must be executable"
  bash -n "$START_SCRIPT"
  bash -n "$REPO_ROOT/tests/infra/computer_image_test.sh"

  # 2. Verify OCI labels stamped on the built image.
  local labels_json
  labels_json="$(docker image inspect --format '{{json .Config.Labels}}' "$IMAGE_TAG")"
  python3 - "$labels_json" "$BUILD_VERSION" "$BUILD_COMMIT" "$BUILD_DATE" <<'PY'
import json
import sys

labels = json.loads(sys.argv[1])
want_ver, want_commit, want_date = sys.argv[2:5]
expected = {
    "org.opencontainers.image.title": "hugo-computer",
    "org.opencontainers.image.source": "https://github.com/smlsr/HuGo",
    "org.opencontainers.image.version": want_ver,
    "org.opencontainers.image.revision": want_commit,
    "org.opencontainers.image.created": want_date,
}
for k, v in expected.items():
    if labels.get(k) != v:
        sys.exit(f"OCI label {k}={labels.get(k)!r}, want {v!r}")
PY

  # 3. Verify version mismatch fails the Dockerfile build stage before compiling.
  local bad_rc=0
  local bad_out=""
  bad_out="$(docker build \
    --target build \
    --file "$DOCKERFILE" \
    --build-arg "VERSION=9.9.9.999.deadbeef0" \
    --build-arg "BASE_VERSION=${BUILD_BASE_VERSION}" \
    --build-arg "BUILD_NUMBER=${BUILD_NUM}" \
    --build-arg "COMMIT_HASH=${BUILD_COMMIT}" \
    --build-arg "BUILD_DATE=${BUILD_DATE}" \
    "$REPO_ROOT" 2>&1)" || bad_rc=$?
  [ "$bad_rc" -ne 0 ] || fail "Dockerfile build stage unexpectedly succeeded with mismatched VERSION"

  # 4. Start container with both HUGO_BOX_TOKEN and HUGO_COMPANION_LINK set.
  local cname="hugo-box-ac3-$$"
  local secret_token="box_tok_ac3_secret_do_not_log_112233"
  local secret_link="comp_link_ac3_secret_do_not_log_445566"
  track_container "$cname"

  docker run -d \
    --name "$cname" \
    -e "HUGO_BOX_TOKEN=${secret_token}" \
    -e "HUGO_COMPANION_LINK=${secret_link}" \
    -p "127.0.0.1::7718" \
    "$IMAGE_TAG" >/dev/null

  # Wait for both hugo-boxd and hugod to be healthy inside the container.
  local ready=0
  local tries=0
  while [ "$tries" -lt 100 ]; do
    if docker exec "$cname" curl -fsS --max-time 1 http://127.0.0.1:7718/healthz >/dev/null 2>&1 \
      && docker exec "$cname" /usr/local/bin/hugod --healthcheck >/dev/null 2>&1; then
      ready=1
      break
    fi
    tries=$((tries + 1))
    sleep 0.1
  done
  [ "$ready" -eq 1 ] || fail "hugo-boxd + hugod did not become ready with HUGO_COMPANION_LINK (logs: $(docker logs "$cname" 2>&1 || true))"

  # 5. Verify unprivileged user `hugo` and `/home/hugo` workspace & permissions.
  local uid uname home_dir
  uid="$(docker exec "$cname" id -u)"
  uname="$(docker exec "$cname" id -un)"
  home_dir="$(docker exec "$cname" printenv HOME)"
  [ "$uname" = "hugo" ] || fail "container user is '$uname', want 'hugo'"
  [ "$uid" != "0" ] || fail "container must not run as UID 0"
  [ "$home_dir" = "/home/hugo" ] || fail "HOME is '$home_dir', want '/home/hugo'"
  docker exec "$cname" bash -euo pipefail -c '
    test -d /home/hugo/workspace
    test -w /home/hugo/workspace
    test -d /home/hugo/workspace/downloads
    test -w /home/hugo/workspace/downloads
    touch /home/hugo/workspace/.write-probe && rm -f /home/hugo/workspace/.write-probe
  '

  # 6. Verify both stamped binaries and /etc/hugo/bundle.json report the 5-part version.
  local boxd_ver hugod_ver bundle_json hugod_health
  boxd_ver="$(docker exec "$cname" /usr/local/bin/hugo-boxd --version)"
  hugod_ver="$(docker exec "$cname" /usr/local/bin/hugod --version)"
  [ "$boxd_ver" = "$BUILD_VERSION" ] || fail "hugo-boxd --version='$boxd_ver', want '$BUILD_VERSION'"
  [ "$hugod_ver" = "$BUILD_VERSION" ] || fail "hugod --version='$hugod_ver', want '$BUILD_VERSION'"

  bundle_json="$(docker exec "$cname" cat /etc/hugo/bundle.json)"
  hugod_health="$(docker exec "$cname" curl -fsS http://127.0.0.1:7717/healthz)"
  python3 - "$bundle_json" "$hugod_health" "$BUILD_VERSION" "$BUILD_COMMIT" "$BUILD_DATE" <<'PY'
import json
import sys

bundle = json.loads(sys.argv[1])
hugod = json.loads(sys.argv[2])
want_ver, want_commit, want_date = sys.argv[3:6]

if bundle.get("name") != "computer-image":
    sys.exit(f"bundle.json name={bundle.get('name')!r}, want 'computer-image'")
if bundle.get("version") != want_ver:
    sys.exit(f"bundle.json version={bundle.get('version')!r}, want {want_ver!r}")
if bundle.get("commit") != want_commit:
    sys.exit(f"bundle.json commit={bundle.get('commit')!r}, want {want_commit!r}")
if bundle.get("buildDate") != want_date:
    sys.exit(f"bundle.json buildDate={bundle.get('buildDate')!r}, want {want_date!r}")
if not isinstance(bundle.get("items"), list) or "hugo-boxd" not in bundle["items"] or "hugod" not in bundle["items"]:
    sys.exit(f"bundle.json items missing expected binaries: {bundle.get('items')!r}")

if hugod.get("service") != "hugod" or hugod.get("status") != "ok":
    sys.exit(f"hugod /healthz unexpected payload: {hugod!r}")
if hugod.get("version") != want_ver:
    sys.exit(f"hugod /healthz version={hugod.get('version')!r}, want {want_ver!r}")
PY

  # 7. Verify all required runtime binaries and Python venv + Bash work as `hugo`.
  docker exec "$cname" bash -euo pipefail -c '
    for cmd in Xvfb fluxbox chromium xdotool x11vnc node npm python3 git bwrap bash curl tini; do
      command -v "$cmd" >/dev/null 2>&1 || { echo "missing required binary: $cmd" >&2; exit 1; }
    done
    python3 -m venv /tmp/hugo-venv-test
    /tmp/hugo-venv-test/bin/python -c "import sys; assert sys.version_info >= (3, 11)"
    rm -rf /tmp/hugo-venv-test
  '

  # 8. Verify managed Chromium policy JSON matches source and enforces required controls.
  local container_policy
  container_policy="$(docker exec "$cname" cat /etc/chromium/policies/managed/hugo-policy.json)"
  python3 - "$POLICY_FILE" "$container_policy" <<'PY'
import json
import sys

with open(sys.argv[1], "r", encoding="utf-8") as f:
    src = json.load(f)
dst = json.loads(sys.argv[2])

if src != dst:
    sys.exit("container /etc/chromium/policies/managed/hugo-policy.json differs from images/computer/chrome-policy.json")

if dst.get("PromotionalTabsEnabled") is not False or dst.get("DefaultBrowserSettingEnabled") is not False:
    sys.exit("chrome policy must disable first-run/default-browser prompts")
if dst.get("BrowserSignin") != 0 or dst.get("SyncDisabled") is not True:
    sys.exit("chrome policy must disable sign-in and sync")
if dst.get("ExtensionInstallBlocklist") != ["*"] or not isinstance(dst.get("ExtensionInstallAllowlist"), list):
    sys.exit("chrome policy must block extensions outside allowlist")
if dst.get("DownloadDirectory") != "/home/hugo/workspace/downloads" or dst.get("PromptForDownloadLocation") is not False:
    sys.exit("chrome policy must direct downloads to /home/hugo/workspace/downloads without prompting")
PY

  # 9. Verify Chromium launches headless inside the container as unprivileged `hugo`.
  local dom_out
  dom_out="$(docker exec "$cname" chromium \
    --headless=new \
    --disable-gpu \
    --no-sandbox \
    --disable-dev-shm-usage \
    --user-data-dir=/tmp/hugo-chrome-ac3 \
    --dump-dom \
    'data:text/html,<h1>HUGO-CHROMIUM-OK</h1>' 2>/dev/null)"
  docker exec "$cname" rm -rf /tmp/hugo-chrome-ac3 >/dev/null 2>&1 || true
  printf '%s' "$dom_out" | grep -Fq "HUGO-CHROMIUM-OK" || \
    fail "headless Chromium did not render expected DOM (got: $dom_out)"

  # 10. Verify Xvfb starts cleanly as unprivileged `hugo` and shuts down cleanly.
  docker exec "$cname" bash -euo pipefail -c '
    Xvfb :99 -screen 0 1280x720x24 -nolisten tcp >/dev/null 2>&1 &
    xvfb_pid=$!
    trap "kill $xvfb_pid 2>/dev/null || true; wait $xvfb_pid 2>/dev/null || true" EXIT
    tries=0
    while [ "$tries" -lt 30 ]; do
      if [ -S /tmp/.X11-unix/X99 ]; then
        break
      fi
      tries=$((tries + 1))
      sleep 0.1
    done
    test -S /tmp/.X11-unix/X99
    DISPLAY=:99 xdotool getdisplaygeometry | grep -q "1280 720"
  '

  # 11. Verify secrets are never logged.
  local logs
  logs="$(docker logs "$cname" 2>&1 || true)"
  if printf '%s' "$logs" | grep -Fq "$secret_token"; then
    fail "container logs leaked HUGO_BOX_TOKEN"
  fi
  if printf '%s' "$logs" | grep -Fq "$secret_link"; then
    fail "container logs leaked HUGO_COMPANION_LINK"
  fi

  docker stop -t 5 "$cname" >/dev/null
  docker rm -f "$cname" >/dev/null 2>&1 || true

  # 12. Verify root-override privilege drop still executes hugo-boxd as `hugo`.
  local root_cname="hugo-box-ac3-root-$$"
  track_container "$root_cname"
  docker run -d \
    --name "$root_cname" \
    --user 0:0 \
    -e "HUGO_BOX_TOKEN=box_tok_ac3_root_drop" \
    "$IMAGE_TAG" >/dev/null

  local root_ready=0
  tries=0
  while [ "$tries" -lt 50 ]; do
    if docker exec "$root_cname" curl -fsS --max-time 1 http://127.0.0.1:7718/healthz >/dev/null 2>&1; then
      root_ready=1
      break
    fi
    tries=$((tries + 1))
    sleep 0.1
  done
  [ "$root_ready" -eq 1 ] || fail "root-started container did not become ready after dropping privileges"

  local boxd_user
  boxd_user="$(docker exec "$root_cname" ps -o user= -C hugo-boxd | tr -d '[:space:]')"
  [ "$boxd_user" = "hugo" ] || fail "hugo-boxd ran as '$boxd_user' under --user 0:0, want 'hugo'"

  docker stop -t 5 "$root_cname" >/dev/null
  docker rm -f "$root_cname" >/dev/null 2>&1 || true

  # 13. Verify AC coverage check for BOX-IMAGE passes.
  python3 "$REPO_ROOT/scripts/testplan/coverage.py" --ticket BOX-IMAGE >/dev/null
}

run_test test_AC1_container_starts_with_token_and_healthz_answers_5part_version
run_test test_AC2_missing_box_token_exits_1_with_required_message
run_test test_AC3_image_deliverables_policy_unprivileged_user_hugod_and_headless_chromium

printf '\nSummary: %d passed, %d failed\n' "$PASS_COUNT" "$FAIL_COUNT"
[ "$FAIL_COUNT" -eq 0 ]
