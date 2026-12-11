#!/usr/bin/env bash
# Acceptance tests for INF-COMPOSE-BIFROST: Local Bifrost wired to the fake LLM, wrapped by the shim.
# Maps every acceptance criterion (AC-1..AC-5) to one named test function.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$REPO_ROOT"

export PATH="/usr/local/go/bin:$PATH"

ENV_FILE="$REPO_ROOT/config/local.env"
PASS_COUNT=0
FAIL_COUNT=0

fail() {
  printf '  FAIL: %s\n' "$*" >&2
  exit 1
}

run_test() {
  local name="$1"
  printf '=== RUN %s ===\n' "$name"
  local rc=0
  (
    set -euo pipefail
    "$name"
  ) || rc=$?
  if [ "$rc" -eq 0 ]; then
    printf -- '--- PASS %s\n' "$name"
    PASS_COUNT=$((PASS_COUNT + 1))
  else
    printf -- '--- FAIL %s\n' "$name" >&2
    FAIL_COUNT=$((FAIL_COUNT + 1))
    return 1
  fi
}

read_env() {
  local key="$1"
  awk -F= -v k="$key" '$1 == k { sub(/^[^=]*=/, ""); print; exit }' "$ENV_FILE"
}

bifrost_cid() {
  docker ps \
    --filter "label=com.docker.compose.project=hugo" \
    --filter "label=com.docker.compose.service=hugo-bifrost" \
    --filter "status=running" \
    -q | head -n1
}

container_state_snapshot() {
  docker ps \
    --filter "label=com.docker.compose.project=hugo" \
    --format '{{.Label "com.docker.compose.service"}} {{.ID}}' |
    LC_ALL=C sort |
    while read -r svc cid; do
      started="$(docker inspect --format '{{.State.StartedAt}}' "$cid")"
      printf '%s %s %s\n' "$svc" "$cid" "$started"
    done
}

# AC-1: Given the stack is up, when a chat completion is sent to Bifrost with the
# `local-dev` virtual key, then the fake LLM's scripted reply is returned.
test_AC1_chat_completion_with_local_dev_vk() {
  make --no-print-directory up

  [ -f "$ENV_FILE" ] || fail "config/local.env was not created by make up"
  local admin_key vk vk_header
  admin_key="$(read_env BIFROST_ADMIN_KEY)"
  vk="$(read_env BIFROST_LOCAL_DEV_VK)"
  vk_header="$(read_env INFERENCE_VK_HEADER)"
  vk_header="${vk_header:-x-bf-vk}"

  [ -n "$admin_key" ] && [ "$admin_key" != "__GENERATE_HEX32__" ] || fail "BIFROST_ADMIN_KEY missing in config/local.env"
  printf '%s' "$vk" | grep -q '^sk-bf-' || fail "BIFROST_LOCAL_DEV_VK missing or does not start with sk-bf-"

  local cid expected_ver
  cid="$(bifrost_cid)"
  [ -n "$cid" ] || fail "hugo-bifrost container is not running"
  expected_ver="$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)"

  # Verify hugo-bifrost has NO host port bindings (admin/inference APIs stay internal-only).
  local host_ports
  host_ports="$(docker inspect --format '{{range $p, $conf := .NetworkSettings.Ports}}{{if $conf}}{{$p}} {{end}}{{end}}' "$cid")"
  [ -z "$host_ports" ] || fail "hugo-bifrost must not publish host ports, found: $host_ports"

  # Verify Bifrost admin API is NOT exposed through Caddy ingress.
  local caddy_admin_code
  caddy_admin_code="$(curl -sk --max-time 5 --resolve hugo.localtest.me:443:127.0.0.1 -o /dev/null -w '%{http_code}' https://hugo.localtest.me/_shim/bifrost/api/config || true)"
  [ "$caddy_admin_code" = "404" ] || fail "expected 404 on /_shim/bifrost/api/config through Caddy, got HTTP $caddy_admin_code"

  # Verify unauthenticated admin API calls fail with 401 internally.
  local unauth_admin_code
  unauth_admin_code="$(docker exec "$cid" curl -sS --max-time 5 -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/api/governance/virtual-keys || true)"
  [ "$unauth_admin_code" = "401" ] || fail "expected 401 on unauthenticated /api/governance/virtual-keys, got HTTP $unauth_admin_code"

  # Send chat completion with local-dev virtual key and assert scripted reply from hugo-fakes.
  local hdr_out raw code body got_ver
  hdr_out="$(mktemp)"
  raw="$(printf 'header = "%s: %s"\n' "$vk_header" "$vk" | docker exec -i "$cid" curl -sS --max-time 10 \
    -D - -X POST -K - \
    -H 'Content-Type: application/json' \
    --data-binary '{"model":"openai/fake-fast","messages":[{"role":"user","content":"hello"}]}' \
    -w '\n%{http_code}' \
    http://127.0.0.1:8080/v1/chat/completions)"
  code="$(printf '%s\n' "$raw" | tail -n1)"
  printf '%s\n' "$raw" | sed '$d' >"$hdr_out"

  [ "$code" = "200" ] || {
    cat "$hdr_out" >&2
    rm -f "$hdr_out"
    fail "expected HTTP 200 from Bifrost chat completion with local-dev VK, got HTTP $code"
  }

  got_ver="$(awk 'tolower($0) ~ /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr_out")"
  [ "$got_ver" = "$expected_ver" ] || {
    rm -f "$hdr_out"
    fail "proxied Bifrost response X-Hugo-Version='${got_ver}', expected '${expected_ver}'"
  }

  body="$(awk 'BEGIN{body=0} /^\r?$/{if(!body){body=1; next}} body{print}' "$hdr_out")"
  rm -f "$hdr_out"

  python3 - "$body" <<'PY' || fail "chat completion reply did not match fake LLM scripted response: $body"
import json, sys
data = json.loads(sys.argv[1])
choices = data.get("choices") or []
assert len(choices) >= 1, f"missing choices: {data}"
content = choices[0].get("message", {}).get("content", "")
assert content == "Hello from HUGO fake LLM.", f"unexpected content: {content!r}"
PY
  printf '  Bifrost returned scripted reply with X-Hugo-Version=%s\n' "$got_ver"
}

# AC-2: Given no virtual key header, when the same request is sent, then Bifrost rejects it with 401.
test_AC2_missing_virtual_key_returns_401() {
  local cid
  cid="$(bifrost_cid)"
  [ -n "$cid" ] || fail "hugo-bifrost container is not running"

  local raw code body
  raw="$(docker exec "$cid" curl -sS --max-time 10 \
    -X POST \
    -H 'Content-Type: application/json' \
    --data-binary '{"model":"openai/fake-fast","messages":[{"role":"user","content":"hello"}]}' \
    -w '\n%{http_code}' \
    http://127.0.0.1:8080/v1/chat/completions)"
  code="$(printf '%s\n' "$raw" | tail -n1)"
  body="$(printf '%s\n' "$raw" | sed '$d')"

  [ "$code" = "401" ] || fail "expected HTTP 401 when virtual key header is omitted, got HTTP $code ($body)"
  printf '%s' "$body" | grep -q 'virtual_key_required' || fail "expected virtual_key_required in 401 body: $body"

  # Also verify invalid virtual key is rejected with 401.
  local bad_code
  bad_code="$(docker exec "$cid" curl -sS --max-time 10 \
    -X POST \
    -H 'Content-Type: application/json' \
    -H 'x-bf-vk: sk-bf-invalid-key' \
    --data-binary '{"model":"openai/fake-fast","messages":[{"role":"user","content":"hello"}]}' \
    -o /dev/null -w '%{http_code}' \
    http://127.0.0.1:8080/v1/chat/completions || true)"
  [ "$bad_code" = "401" ] || fail "expected HTTP 401 for invalid virtual key, got HTTP $bad_code"
  printf '  missing and invalid x-bf-vk rejected with HTTP 401\n'
}

# AC-3: Given a deploy of this build, when https://hugo.localtest.me/health loads,
# then health-row-hugo-bifrost shows status UP and parity MATCH.
test_AC3_health_row_and_version_parity() {
  local expected_ver expected_commit
  expected_ver="$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)"
  expected_commit="$(bash "$REPO_ROOT/scripts/buildinfo.sh" --env | awk -F= '$1=="COMMIT_HASH"{print $2}')"

  # Verify /health loads with HTTP 200 and web's fleet registry contains hugo-bifrost -> health-row-hugo-bifrost.
  local health_page_code
  health_page_code="$(curl -sk --max-time 5 --resolve hugo.localtest.me:443:127.0.0.1 -o /dev/null -w '%{http_code}' https://hugo.localtest.me/health || true)"
  [ "$health_page_code" = "200" ] || fail "GET https://hugo.localtest.me/health returned HTTP $health_page_code"
  grep -q "service: 'hugo-bifrost'" "$REPO_ROOT/apps/web/src/lib/buildinfo.ts" || fail "apps/web/src/lib/buildinfo.ts missing hugo-bifrost fleet target"
  grep -q 'health-row-${row.service}' "$REPO_ROOT/apps/web/src/pages/HealthPage.tsx" || fail "HealthPage.tsx missing health-row-<service> test id"
  grep -q '| `hugo-bifrost` |' "$REPO_ROOT/docs/spec/VERSIONING.md" || fail "docs/spec/VERSIONING.md missing hugo-bifrost fleet registry row"

  # Verify hugo-bifrost /healthz and hugo-healthshim /healthz both report UP and MATCH parity
  # against the current build's 5-part reference version (VERSIONING.md V4 VER-022).
  local bf_json shim_json expected_short
  expected_short="${expected_commit:0:9}"
  bf_json="$(curl -skf --max-time 5 --resolve hugo.localtest.me:443:127.0.0.1 https://hugo.localtest.me/_shim/bifrost/healthz)"
  shim_json="$(curl -skf --max-time 5 --resolve hugo.localtest.me:443:127.0.0.1 https://hugo.localtest.me/_shim/healthshim/healthz)"

  python3 - "$bf_json" "$shim_json" "$expected_ver" "$expected_short" <<'PY' || fail "hugo-bifrost health/parity check failed"
import json, sys
bf = json.loads(sys.argv[1])
shim = json.loads(sys.argv[2])
expected_ver = sys.argv[3]
expected_short = sys.argv[4]
assert bf.get("service") == "hugo-bifrost", f"unexpected service: {bf}"
assert bf.get("status") == "ok", f"expected status ok: {bf}"
assert bf.get("version") == expected_ver, f"bifrost version {bf.get('version')!r} != {expected_ver!r}"
assert bf.get("shortHash") == expected_short and bf["shortHash"] != "dev", f"unexpected shortHash: {bf}"
assert shim.get("status") == "ok", f"healthshim not ok: {shim}"
# Fleet parity check (VERSIONING.md V4 VER-022): exact 5-part version or shortHash match against reference build.
assert bf.get("version") == shim.get("version") and bf.get("shortHash") == shim.get("shortHash"), (
    f"version drift between hugo-bifrost ({bf.get('version')}) and hugo-healthshim ({shim.get('version')})"
)
PY

  # Verify OCI labels and --version CLI output on the built hugo-bifrost container/image.
  local cid img oci_ver oci_rev oci_created cli_ver
  cid="$(bifrost_cid)"
  img="$(docker inspect --format '{{.Config.Image}}' "$cid")"
  oci_ver="$(docker inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' "$img")"
  oci_rev="$(docker inspect --format '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$img")"
  oci_created="$(docker inspect --format '{{index .Config.Labels "org.opencontainers.image.created"}}' "$img")"
  [ "$oci_ver" = "$expected_ver" ] || fail "OCI version label '${oci_ver}' != '${expected_ver}'"
  [ "$oci_rev" = "$expected_commit" ] || fail "OCI revision label '${oci_rev}' != '${expected_commit}'"
  [ -n "$oci_created" ] || fail "OCI created label is empty"

  cli_ver="$(docker exec "$cid" /usr/local/bin/hugo-bifrost-entrypoint.sh --version)"
  [ "$cli_ver" = "$expected_ver" ] || fail "hugo-bifrost --version '${cli_ver}' != '${expected_ver}'"
  printf '  hugo-bifrost UP with parity MATCH (%s) and stamped OCI labels\n' "$expected_ver"
}

# AC-4: Verify: `curl -sk https://hugo.localtest.me/_shim/bifrost/healthz` returns 200.
test_AC4_verify_shim_bifrost_healthz_200() {
  local expected_ver hdr body code ver commit cc
  expected_ver="$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)"
  hdr="$(mktemp)"
  body="$(mktemp)"

  code="$(curl -sk --max-time 5 --resolve hugo.localtest.me:443:127.0.0.1 -D "$hdr" -o "$body" -w '%{http_code}' https://hugo.localtest.me/_shim/bifrost/healthz || true)"
  ver="$(awk 'tolower($0) ~ /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  commit="$(awk 'tolower($0) ~ /^x-hugo-commit:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
  cc="$(awk 'tolower($0) ~ /^cache-control:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"

  [ "$code" = "200" ] || { rm -f "$hdr" "$body"; fail "expected HTTP 200 from /_shim/bifrost/healthz, got HTTP $code"; }
  [ "$ver" = "$expected_ver" ] || { rm -f "$hdr" "$body"; fail "X-Hugo-Version='${ver}' expected '${expected_ver}'"; }
  [ -n "$commit" ] || { rm -f "$hdr" "$body"; fail "missing X-Hugo-Commit header"; }
  printf '%s' "$cc" | grep -qi 'no-store' || { rm -f "$hdr" "$body"; fail "Cache-Control='${cc}' expected no-store"; }
  grep -q '"service":"hugo-bifrost"' "$body" || { rm -f "$hdr" "$body"; fail "unexpected body: $(cat "$body")"; }
  rm -f "$hdr" "$body"

  # Run both healthshim and bifrost ready.d checks for local and verify non-local skip.
  bash "$REPO_ROOT/scripts/ready.d/15-healthshim.sh"
  bash "$REPO_ROOT/scripts/ready.d/22-bifrost.sh"

  local skip_out
  skip_out="$(ENV=prod bash "$REPO_ROOT/scripts/ready.d/22-bifrost.sh")"
  printf '%s' "$skip_out" | grep -q '"status":"skipped"' || fail "22-bifrost.sh did not skip cleanly when ENV=prod: $skip_out"
}

# AC-5: Idempotent re-runs of bifrost_bootstrap.sh & make up, Dockerfile VERSION assert,
# and clean Go lint/build checks.
test_AC5_idempotent_bootstrap_and_dockerfile() {
  # Verify Dockerfile has strict VERSION assert and non-empty runtime OCI arg defaults.
  grep -Fq 'test "$(./scripts/buildinfo.sh --version)" = "$VERSION"' "$REPO_ROOT/deploy/docker/bifrost.Dockerfile" ||
    fail "deploy/docker/bifrost.Dockerfile missing buildinfo VERSION assert"
  grep -Eq '^ARG VERSION=0\.' "$REPO_ROOT/deploy/docker/bifrost.Dockerfile" ||
    fail "deploy/docker/bifrost.Dockerfile missing non-empty runtime ARG VERSION default"

  local before_hash after_hash before_vk after_vk admin_key boot_out
  before_hash="$(sha256sum "$ENV_FILE" | awk '{print $1}')"
  before_vk="$(read_env BIFROST_LOCAL_DEV_VK)"
  admin_key="$(read_env BIFROST_ADMIN_KEY)"

  # Re-run bootstrap script directly and assert zero secret leakage & zero file changes.
  boot_out="$(bash "$REPO_ROOT/scripts/stack/bifrost_bootstrap.sh" 2>&1)"
  printf '  %s\n' "$boot_out"
  if printf '%s' "$boot_out" | grep -Fq "$before_vk"; then
    fail "bifrost_bootstrap.sh leaked BIFROST_LOCAL_DEV_VK in output"
  fi
  if printf '%s' "$boot_out" | grep -Fq "$admin_key"; then
    fail "bifrost_bootstrap.sh leaked BIFROST_ADMIN_KEY in output"
  fi

  after_hash="$(sha256sum "$ENV_FILE" | awk '{print $1}')"
  after_vk="$(read_env BIFROST_LOCAL_DEV_VK)"
  [ "$before_hash" = "$after_hash" ] || fail "second bifrost_bootstrap.sh modified config/local.env"
  [ "$before_vk" = "$after_vk" ] || fail "second bifrost_bootstrap.sh changed BIFROST_LOCAL_DEV_VK"

  # Assert only one `local-dev` virtual key exists in Bifrost after re-running bootstrap.
  local cid vk_count
  cid="$(bifrost_cid)"
  vk_count="$(printf 'user = "admin:%s"\n' "$admin_key" | docker exec -i "$cid" curl -sS -K - http://127.0.0.1:8080/api/governance/virtual-keys | python3 -c '
import json, sys
data = json.load(sys.stdin)
print(sum(1 for vk in (data.get("virtual_keys") or []) if vk.get("name") == "local-dev"))
')"
  [ "$vk_count" = "1" ] || fail "expected exactly 1 local-dev virtual key in Bifrost, found $vk_count"

  # Re-run `make up` and assert idempotency (no container changes, no env changes, < 15s).
  local before_snap after_snap start_ns end_ns elapsed_ms
  before_snap="$(container_state_snapshot)"
  start_ns="$(date +%s%N)"
  make --no-print-directory up
  end_ns="$(date +%s%N)"
  elapsed_ms=$(( (end_ns - start_ns) / 1000000 ))
  after_snap="$(container_state_snapshot)"
  after_hash="$(sha256sum "$ENV_FILE" | awk '{print $1}')"

  printf '  second make up completed in %d ms\n' "$elapsed_ms"
  [ "$elapsed_ms" -lt 15000 ] || fail "second make up took ${elapsed_ms}ms (>= 15000ms)"
  [ "$before_snap" = "$after_snap" ] || fail "second make up changed containers:\nbefore:\n$before_snap\nafter:\n$after_snap"
  [ "$before_hash" = "$after_hash" ] || fail "second make up modified config/local.env"

  # Verify Go lint, build, and related unit tests stay green.
  make --no-print-directory lint
  go test ./cmd/hugo-healthshim/... ./cmd/hugo-fakes/... ./internal/buildinfo/...
  go build ./...
}

# AC-6: Standalone docker run / cloud PORT injection has no port collision and keeps
# upstream Bifrost strictly on loopback (127.0.0.1).
test_AC6_standalone_port_isolation_and_cloud_port() {
  local cid img env_dump
  cid="$(bifrost_cid)"
  [ -n "$cid" ] || fail "hugo-bifrost container is not running"
  img="$(docker inspect --format '{{.Config.Image}}' "$cid")"

  # Verify Dockerfile image ENV overrides upstream APP_HOST=0.0.0.0 / APP_PORT=8080.
  env_dump="$(docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$img")"
  printf '%s\n' "$env_dump" | grep -Fxq 'APP_HOST=127.0.0.1' || fail "image ENV missing APP_HOST=127.0.0.1"
  printf '%s\n' "$env_dump" | grep -Fxq 'APP_PORT=8081' || fail "image ENV missing APP_PORT=8081"
  printf '%s\n' "$env_dump" | grep -Fxq 'LISTEN=:8080' || fail "image ENV missing LISTEN=:8080"

  # Non-local inside the run_test subshell so the EXIT trap can safely clean up.
  c1=""
  c2=""
  cleanup_standalone() {
    [ -n "${c1:-}" ] && docker rm -f "$c1" >/dev/null 2>&1 || true
    [ -n "${c2:-}" ] && docker rm -f "$c2" >/dev/null 2>&1 || true
  }
  trap cleanup_standalone EXIT

  # Case 1: standalone run with no APP_HOST/APP_PORT overrides and Cloud Run / K8s PORT=8080.
  c1="$(docker run -d --rm -e PORT=8080 -e BIFROST_ADMIN_KEY=standalone-test-key "$img")"
  local ready=0
  for _ in $(seq 1 30); do
    if docker exec "$c1" /usr/local/bin/hugo-bifrost-entrypoint.sh --healthcheck >/dev/null 2>&1; then
      ready=1
      break
    fi
    sleep 1
  done
  if [ "$ready" -ne 1 ]; then
    docker logs "$c1" >&2 || true
    fail "standalone hugo-bifrost with PORT=8080 did not become healthy"
  fi

  local h_body
  h_body="$(docker exec "$c1" curl -sSf --max-time 5 http://127.0.0.1:8080/healthz)"
  printf '%s' "$h_body" | grep -q '"service":"hugo-bifrost"' || fail "unexpected standalone /healthz body: $h_body"

  # Verify port 8081 (0x1F91) is listening ONLY on 127.0.0.1 (0100007F), NOT 0.0.0.0 (00000000).
  local tcp_listen
  tcp_listen="$(docker exec "$c1" cat /proc/net/tcp)"
  printf '%s\n' "$tcp_listen" | awk '$4 == "0A" && $2 == "0100007F:1F91" {found=1} END{exit !found}' || {
    printf '%s\n' "$tcp_listen" >&2
    fail "expected Bifrost to listen on 127.0.0.1:8081 in standalone run"
  }
  if printf '%s\n' "$tcp_listen" | awk '$4 == "0A" && $2 == "00000000:1F91" {found=1} END{exit !found}'; then
    fail "Bifrost unexpectedly bound 0.0.0.0:8081 in standalone run"
  fi

  # Case 2: standalone run with PORT=8081 (same as default internal port) auto-bumps Bifrost.
  c2="$(docker run -d --rm -e PORT=8081 -e BIFROST_ADMIN_KEY=standalone-test-key "$img")"
  ready=0
  for _ in $(seq 1 30); do
    if docker exec "$c2" /usr/local/bin/hugo-bifrost-entrypoint.sh --healthcheck >/dev/null 2>&1; then
      ready=1
      break
    fi
    sleep 1
  done
  if [ "$ready" -ne 1 ]; then
    docker logs "$c2" >&2 || true
    fail "standalone hugo-bifrost with PORT=8081 did not become healthy"
  fi
  h_body="$(docker exec "$c2" curl -sSf --max-time 5 http://127.0.0.1:8081/healthz)"
  printf '%s' "$h_body" | grep -q '"service":"hugo-bifrost"' || fail "unexpected PORT=8081 /healthz body: $h_body"
  printf '  standalone docker run with PORT=8080 and PORT=8081 verified with loopback isolation\n'
}

# AC-7: Pre-up BIFROST_ADMIN_KEY backfill on existing config/local.env (missing or
# __GENERATE_HEX32__) and process environment BIFROST_ADMIN_KEY precedence.
test_AC7_pre_up_backfill_and_env_precedence() {
  # Non-local inside the run_test subshell so the EXIT trap can safely clean up.
  tmp_dir="$(mktemp -d)"
  stub_pid=""
  cleanup_preup() {
    if [ -n "${stub_pid:-}" ]; then
      kill "$stub_pid" >/dev/null 2>&1 || true
      wait "$stub_pid" >/dev/null 2>&1 || true
    fi
    [ -n "${tmp_dir:-}" ] && rm -rf "$tmp_dir"
  }
  trap cleanup_preup EXIT

  # Case 1: existing local.env missing BIFROST_ADMIN_KEY -> --pre-up backfills 64-char hex.
  local env_missing="$tmp_dir/missing.env"
  printf 'COMPOSE_PROJECT_NAME=hugo\nEXISTING_KEY=keep-me\n' >"$env_missing"
  chmod 600 "$env_missing"
  HUGO_ENV_FILE="$env_missing" BIFROST_ADMIN_KEY="" bash "$REPO_ROOT/scripts/stack/bifrost_bootstrap.sh" --pre-up

  local key1
  key1="$(awk -F= '$1=="BIFROST_ADMIN_KEY"{print $2; exit}' "$env_missing")"
  printf '%s' "$key1" | grep -Eq '^[0-9a-f]{64}$' || fail "missing BIFROST_ADMIN_KEY was not backfilled with 64-hex: '$key1'"
  grep -Fxq 'EXISTING_KEY=keep-me' "$env_missing" || fail "--pre-up clobbered existing keys in env file"
  [ "$(stat -c '%a' "$env_missing")" = "600" ] || fail "env file permissions changed from 600"

  # Case 2: existing local.env with BIFROST_ADMIN_KEY=__GENERATE_HEX32__ -> replaced pre-up.
  local env_placeholder="$tmp_dir/placeholder.env"
  printf 'COMPOSE_PROJECT_NAME=hugo\nBIFROST_ADMIN_KEY=__GENERATE_HEX32__\n' >"$env_placeholder"
  chmod 600 "$env_placeholder"
  HUGO_ENV_FILE="$env_placeholder" HUGO_STACK_PHASE=pre-up BIFROST_ADMIN_KEY="" bash "$REPO_ROOT/scripts/stack/bifrost_bootstrap.sh"

  local key2
  key2="$(awk -F= '$1=="BIFROST_ADMIN_KEY"{print $2; exit}' "$env_placeholder")"
  printf '%s' "$key2" | grep -Eq '^[0-9a-f]{64}$' || fail "placeholder BIFROST_ADMIN_KEY was not replaced with 64-hex: '$key2'"

  # Case 3: caller process env BIFROST_ADMIN_KEY takes precedence over config/local.env.
  local env_override="$tmp_dir/override.env"
  printf 'COMPOSE_PROJECT_NAME=hugo\nBIFROST_ADMIN_KEY=stale-file-key\n' >"$env_override"
  chmod 600 "$env_override"
  local before_override_hash after_override_hash
  before_override_hash="$(sha256sum "$env_override" | awk '{print $1}')"
  HUGO_ENV_FILE="$env_override" BIFROST_ADMIN_KEY="caller-env-override-key" bash "$REPO_ROOT/scripts/stack/bifrost_bootstrap.sh" --pre-up
  after_override_hash="$(sha256sum "$env_override" | awk '{print $1}')"
  [ "$before_override_hash" = "$after_override_hash" ] || fail "--pre-up modified env file when caller supplied BIFROST_ADMIN_KEY"

  # Verify post-up authenticates using caller process env BIFROST_ADMIN_KEY (not stale file value).
  local port_file="$tmp_dir/stub.port"
  python3 - "$port_file" "caller-env-override-key" <<'PY' &
import base64, json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

port_file, expected_key = sys.argv[1], sys.argv[2]
expected_auth = "Basic " + base64.b64encode(f"admin:{expected_key}".encode()).decode()

class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass
    def do_GET(self):
        if self.path == "/healthz":
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b'{"status":"ok"}')
            return
        if self.path == "/api/governance/virtual-keys":
            if self.headers.get("Authorization") != expected_auth:
                self.send_response(401)
                self.end_headers()
                return
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.end_headers()
            self.wfile.write(json.dumps({
                "virtual_keys": [{
                    "id": "vk-1",
                    "name": "local-dev",
                    "value": "sk-bf-env-override-test",
                    "is_active": True,
                    "allow_all_providers": True,
                }]
            }).encode())
            return
        self.send_response(404)
        self.end_headers()

srv = HTTPServer(("127.0.0.1", 0), Handler)
with open(port_file, "w", encoding="utf-8") as f:
    f.write(str(srv.server_address[1]))
srv.serve_forever()
PY
  stub_pid=$!

  for _ in $(seq 1 30); do
    [ -s "$port_file" ] && break
    sleep 0.1
  done
  [ -s "$port_file" ] || fail "stub HTTP server did not start"
  local stub_port
  stub_port="$(cat "$port_file")"

  HUGO_ENV_FILE="$env_override" \
    BIFROST_API_URL="http://127.0.0.1:${stub_port}" \
    BIFROST_ADMIN_KEY="caller-env-override-key" \
    bash "$REPO_ROOT/scripts/stack/bifrost_bootstrap.sh"

  local got_vk
  got_vk="$(awk -F= '$1=="BIFROST_LOCAL_DEV_VK"{print $2; exit}' "$env_override")"
  [ "$got_vk" = "sk-bf-env-override-test" ] || fail "expected BIFROST_LOCAL_DEV_VK=sk-bf-env-override-test, got '$got_vk'"
  printf '  pre-up backfill (missing + __GENERATE_HEX32__) and process env precedence verified\n'
}

# AC-8: make down / make logs succeed without config/local.env, empty BIFROST_ADMIN_KEY=""
# does not desync `make up` vs bifrost_bootstrap.sh, and container fails fast on empty key.
test_AC8_down_without_env_and_empty_admin_key() {
  local cid img
  cid="$(bifrost_cid)"
  [ -n "$cid" ] || fail "hugo-bifrost container is not running"
  img="$(docker inspect --format '{{.Config.Image}}' "$cid")"

  # 1. Container startup fails fast with clear error when BIFROST_ADMIN_KEY is empty.
  local empty_out="" empty_rc=0
  empty_out="$(docker run --rm -e BIFROST_ADMIN_KEY="" "$img" 2>&1)" || empty_rc=$?
  [ "$empty_rc" -ne 0 ] || fail "expected hugo-bifrost container to exit non-zero when BIFROST_ADMIN_KEY is empty"
  printf '%s' "$empty_out" | grep -q 'BIFROST_ADMIN_KEY must be set' || fail "unexpected empty-key error output: $empty_out"

  # 2. make logs and make down succeed cleanly when config/local.env does not exist.
  backup_env=""
  restore_env() {
    if [ -n "${backup_env:-}" ] && [ -f "$backup_env" ]; then
      mv "$backup_env" "$ENV_FILE"
    fi
  }
  trap restore_env EXIT

  if [ -f "$ENV_FILE" ]; then
    backup_env="$(mktemp "$REPO_ROOT/config/.local.env.bak.XXXXXX")"
    mv "$ENV_FILE" "$backup_env"
  fi

  env -u BIFROST_ADMIN_KEY make --no-print-directory logs S=hugo-bifrost LOGS_FLAGS="--tail=1" >/dev/null ||
    fail "make logs failed without config/local.env"
  env -u BIFROST_ADMIN_KEY make --no-print-directory down >/dev/null ||
    fail "make down failed without config/local.env"

  restore_env
  backup_env=""

  # 3. Exported empty BIFROST_ADMIN_KEY="" does not desync docker compose up vs bifrost_bootstrap.sh.
  BIFROST_ADMIN_KEY="" make --no-print-directory up >/dev/null ||
    fail "BIFROST_ADMIN_KEY='' make up failed"
  bash "$REPO_ROOT/scripts/ready.d/22-bifrost.sh" >/dev/null ||
    fail "22-bifrost.sh failed after BIFROST_ADMIN_KEY='' make up"

  printf '  make down/logs without config/local.env and BIFROST_ADMIN_KEY=\"\" make up verified\n'
}

run_test test_AC1_chat_completion_with_local_dev_vk
run_test test_AC2_missing_virtual_key_returns_401
run_test test_AC3_health_row_and_version_parity
run_test test_AC4_verify_shim_bifrost_healthz_200
run_test test_AC5_idempotent_bootstrap_and_dockerfile
run_test test_AC6_standalone_port_isolation_and_cloud_port
run_test test_AC7_pre_up_backfill_and_env_precedence
run_test test_AC8_down_without_env_and_empty_admin_key

printf '\nPASS: %d/%d acceptance tests succeeded\n' "$PASS_COUNT" "$((PASS_COUNT + FAIL_COUNT))"
