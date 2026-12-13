#!/usr/bin/env bash
# Acceptance tests for INF-COMPOSE-CORE: Local stack core (Postgres, Redis, fake-gcs-server, mailpit, Caddy).
# Maps every acceptance criterion (AC-1..AC-4) to a named test function.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$REPO_ROOT"

ENV_FILE="$REPO_ROOT/config/local.env"
ENV_BACKUP=""
HAD_ENV_FILE=0
PASS_COUNT=0
FAIL_COUNT=0

cleanup() {
  if [ "$HAD_ENV_FILE" -eq 1 ] && [ -n "$ENV_BACKUP" ] && [ -f "$ENV_BACKUP" ]; then
    mv -f "$ENV_BACKUP" "$ENV_FILE"
  elif [ "$HAD_ENV_FILE" -eq 0 ]; then
    rm -f "$ENV_FILE"
    if [ -n "$ENV_BACKUP" ]; then
      rm -f "$ENV_BACKUP"
    fi
  fi
}
trap cleanup EXIT

if [ -f "$ENV_FILE" ]; then
  HAD_ENV_FILE=1
  ENV_BACKUP="$(mktemp)"
  cp -p "$ENV_FILE" "$ENV_BACKUP"
fi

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

# AC-1: Given Docker running, when `make up` runs twice, then the second run
# changes nothing and exits 0 in under 15 s.
test_AC1_make_up_idempotent_under_15s() {
  # Start from clean local.env absence to also verify secret generation on first `make up`.
  make --no-print-directory down >/dev/null 2>&1 || true
  rm -f "$ENV_FILE"

  make --no-print-directory up

  [ -f "$ENV_FILE" ] || fail "make up did not generate config/local.env"
  if grep -q '__GENERATE_HEX32__' "$ENV_FILE"; then
    fail "config/local.env still contains unreplaced __GENERATE_HEX32__ placeholders"
  fi

  # Verify generated secret keys are distinct 64-char hex strings.
  local secrets_seen=""
  local key val
  for key in KMS_KEY_DATA KMS_KEY_TOKENS SESSION_SIGNING_KEY BIFROST_ADMIN_KEY BILLING_WEBHOOK_SECRET MAIL_INBOUND_SECRET HUGO_GOOGLE_OIDC_CLIENT_SECRET; do
    val="$(awk -F= -v k="$key" '$1 == k { sub(/^[^=]*=/, ""); print; exit }' "$ENV_FILE")"
    if ! printf '%s' "$val" | grep -Eq '^[0-9a-f]{64}$'; then
      fail "generated secret $key is not a 64-char hex string"
    fi
    if printf '%s\n' "$secrets_seen" | grep -Fxq "$val"; then
      fail "generated secret $key collided with another secret"
    fi
    secrets_seen="${secrets_seen}"$'\n'"${val}"
  done

  # Verify all 5 core services are healthy and reachable.
  local svc
  for svc in postgres redis fake-gcs-server mailpit caddy; do
    local cid status
    cid="$(docker ps --filter "label=com.docker.compose.project=hugo" --filter "label=com.docker.compose.service=$svc" -q | head -n1)"
    [ -n "$cid" ] || fail "core service $svc is not running"
    status="$(docker inspect --format '{{.State.Health.Status}}' "$cid")"
    [ "$status" = "healthy" ] || fail "core service $svc health is '$status', expected 'healthy'"
  done

  # Verify buckets exist in fake-gcs-server, Postgres accepts queries, Redis answers PING, Mailpit answers readyz.
  docker exec "$(docker ps --filter 'label=com.docker.compose.project=hugo' --filter 'label=com.docker.compose.service=postgres' -q | head -n1)" \
    pg_isready -U hugo -d hugo >/dev/null || fail "postgres pg_isready failed"
  [ "$(docker exec "$(docker ps --filter 'label=com.docker.compose.project=hugo' --filter 'label=com.docker.compose.service=redis' -q | head -n1)" redis-cli ping)" = "PONG" ] ||
    fail "redis PING failed"
  local buckets_json
  buckets_json="$(curl -sf http://127.0.0.1:4443/storage/v1/b)" || fail "fake-gcs-server bucket list failed"
  local b
  for b in blobs releases plugins; do
    printf '%s' "$buckets_json" | grep -q "\"name\":\"$b\"" || fail "fake-gcs-server missing bucket '$b': $buckets_json"
  done
  curl -sf http://127.0.0.1:8025/readyz >/dev/null || fail "mailpit /readyz failed"

  # Snapshot state before second `make up`.
  local before_snapshot before_env_hash after_snapshot after_env_hash
  before_snapshot="$(container_state_snapshot)"
  before_env_hash="$(sha256sum "$ENV_FILE" | awk '{print $1}')"

  local start_ns end_ns elapsed_ms elapsed_s
  start_ns="$(date +%s%N)"
  make --no-print-directory up
  end_ns="$(date +%s%N)"
  elapsed_ms=$(( (end_ns - start_ns) / 1000000 ))
  elapsed_s=$(( elapsed_ms / 1000 ))

  after_snapshot="$(container_state_snapshot)"
  after_env_hash="$(sha256sum "$ENV_FILE" | awk '{print $1}')"

  printf '  second make up completed in %d ms\n' "$elapsed_ms"
  [ "$elapsed_ms" -lt 15000 ] || fail "second make up took ${elapsed_ms}ms (>= 15000ms)"
  [ "$before_snapshot" = "$after_snapshot" ] || fail "second make up changed containers:\nbefore:\n$before_snapshot\nafter:\n$after_snapshot"
  [ "$before_env_hash" = "$after_env_hash" ] || fail "second make up modified config/local.env"
}

# AC-2: Given port 443 is taken, when `make up` runs, then it fails fast
# naming the port and the process holding it.
test_AC2_port_443_taken_fails_fast() {
  blocker_pid=""
  blocker_container=""
  cleanup_ac2() {
    if [ -n "${blocker_pid:-}" ]; then
      sudo -n kill "$blocker_pid" 2>/dev/null || kill "$blocker_pid" 2>/dev/null || true
      wait "$blocker_pid" 2>/dev/null || true
      blocker_pid=""
    fi
    if [ -n "${blocker_container:-}" ]; then
      docker rm -f "$blocker_container" >/dev/null 2>&1 || true
      blocker_container=""
    fi
  }
  trap cleanup_ac2 EXIT

  make --no-print-directory down >/dev/null

  local expected_proc=""
  if sudo -n true 2>/dev/null; then
    sudo -n python3 -c '
import socket, time, signal, sys
signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("0.0.0.0", 443))
s.listen(5)
while True:
    time.sleep(1)
' >/dev/null 2>&1 &
    blocker_pid=$!
    expected_proc="python3"
    local waited=0
    while ! ss -H -tln 'sport = :443' | grep -q ':443'; do
      waited=$((waited + 1))
      [ "$waited" -le 30 ] || fail "timed out waiting for test blocker to bind port 443"
      sleep 0.1
    done
  else
    blocker_container="hugo-ac2-blocker-$$"
    docker run -d --rm --name "$blocker_container" -p 443:80 alpine:3.21 sleep 60 >/dev/null
    expected_proc="$blocker_container"
  fi

  local out="" rc=0 start_ns end_ns elapsed_ms
  start_ns="$(date +%s%N)"
  out="$(make --no-print-directory up 2>&1)" || rc=$?
  end_ns="$(date +%s%N)"
  elapsed_ms=$(( (end_ns - start_ns) / 1000000 ))

  cleanup_ac2

  printf '  make up exited %d in %d ms with output:\n%s\n' "$rc" "$elapsed_ms" "$out"
  [ "$rc" -ne 0 ] || fail "make up succeeded even though port 443 was taken"
  [ "$elapsed_ms" -lt 5000 ] || fail "make up did not fail fast (${elapsed_ms}ms >= 5000ms)"
  printf '%s' "$out" | grep -q '443' || fail "failure output did not name port 443: $out"
  printf '%s' "$out" | grep -qi "$expected_proc" || fail "failure output did not name holding process '$expected_proc': $out"
}

# AC-3: Verify: `curl -sk https://hugo.localtest.me/_ready/ingress` returns 200 through Caddy.
test_AC3_verify_ingress_ready_200() {
  make --no-print-directory up

  local resp body code
  resp="$(curl -sk -w '\n%{http_code}' https://hugo.localtest.me/_ready/ingress)"
  code="$(printf '%s' "$resp" | tail -n1)"
  body="$(printf '%s' "$resp" | sed '$d')"

  printf '  GET https://hugo.localtest.me/_ready/ingress -> HTTP %s %s\n' "$code" "$body"
  [ "$code" = "200" ] || fail "expected HTTP 200 from https://hugo.localtest.me/_ready/ingress, got $code"
  printf '%s' "$body" | grep -q '"status":"ok"' || fail "unexpected ingress readiness body: $body"

  # Also prove the TLS certificate is signed by Caddy's local CA.
  local ca_tmp caddy_cid
  ca_tmp="$(mktemp)"
  caddy_cid="$(docker ps --filter 'label=com.docker.compose.project=hugo' --filter 'label=com.docker.compose.service=caddy' -q | head -n1)"
  docker exec "$caddy_cid" cat /data/caddy/pki/authorities/local/root.crt >"$ca_tmp"
  if ! curl -sf --cacert "$ca_tmp" https://hugo.localtest.me/_ready/ingress >/dev/null; then
    rm -f "$ca_tmp"
    fail "TLS verification against Caddy local CA failed"
  fi
  rm -f "$ca_tmp"
}

# AC-4: Clean deliverables check: compose include of services.d/*.yaml, Caddyfile routes & import,
# CONFIG-KEYS.md coverage, make help/logs/down VOLUMES=1, and wait.sh failing-service reporting.
test_AC4_core_deliverables_and_wait_failure() {
  # 1. Verify compose.yaml includes services.d/*.yaml via `include`.
  grep -q '^include:' "$REPO_ROOT/deploy/compose/core/compose.yaml" ||
    fail "deploy/compose/core/compose.yaml missing top-level include directive"

  local tmp_svcd tmp_inc rendered
  tmp_svcd="$(mktemp -d)"
  cat >"$tmp_svcd/sample.yaml" <<'EOF'
services:
  sample-addon:
    image: alpine:3.21
    command: ["sleep", "1"]
EOF
  tmp_inc="$(bash "$REPO_ROOT/deploy/compose/core/preflight.sh" render-includes "$REPO_ROOT" "$tmp_svcd")"
  rendered="$(HUGO_SERVICES_INDEX="$tmp_inc" docker compose --env-file "$ENV_FILE" -f "$REPO_ROOT/deploy/compose/core/compose.yaml" config)"
  rm -rf "$tmp_svcd" "$tmp_inc"
  printf '%s' "$rendered" | grep -q 'sample-addon:' ||
    fail "compose.yaml include did not load sample service from services.d/*.yaml"

  # 2. Verify Caddyfile validates inside Caddy and declares all required routes & routes.d import.
  local caddy_cid
  caddy_cid="$(docker ps --filter 'label=com.docker.compose.project=hugo' --filter 'label=com.docker.compose.service=caddy' -q | head -n1)"
  docker exec "$caddy_cid" caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile >/dev/null ||
    fail "Caddyfile failed caddy validate"

  local pat
  for pat in '/_ready/ingress' '/_shim/' '/api/v1/tunnel' '/api/' '/scim/' '/health' 'hugo-web:8080' 'hugo-cloud-api:8080' 'hugo-cloud-hub:8080' 'import /etc/caddy/routes.d/\*\.caddy'; do
    grep -Eq "$pat" "$REPO_ROOT/deploy/compose/core/Caddyfile" ||
      fail "Caddyfile missing expected route/directive matching: $pat"
  done

  # 3. Verify config/local.env.example covers every key from docs/spec/CONFIG-KEYS.md.
  local key
  for key in \
    HUGO_ENV HUGO_BASE_URL DATABASE_URL REDIS_URL \
    BLOBS_BUCKET RELEASES_BUCKET PLUGINS_BUCKET \
    KMS_KEY_DATA KMS_KEY_TOKENS SESSION_SIGNING_KEY \
    OTEL_EXPORTER_OTLP_ENDPOINT \
    HEALTH_PUBLIC_DETAIL FLEET_ENDPOINTS \
    BUILD_NUMBER COMMIT_HASH RELEASE_SHA BUILD_DATE \
    INFERENCE_BIFROST_URL INFERENCE_VK_HEADER BIFROST_ADMIN_KEY \
    ENGINE_ACP_CLAUDE_ENABLED SEED_DEMO \
    HUGO_BOX_TOKEN HUGO_COMPUTER_ID HUGO_COMPANION_LINK \
    FLY_API_TOKEN E2B_API_KEY \
    BILLING_WEBHOOK_SECRET MAIL_INBOUND_SECRET HUGO_GOOGLE_OIDC_CLIENT_SECRET \
    APNS_KEY FCM_CREDENTIALS WEBPUSH_VAPID_PRIVATE \
    HUGO_SKIP_CI HUGO_MODULE HUGO_REPO HUGO_IMPORT_NS; do
    grep -Eq "^#?[[:space:]]*${key}=" "$REPO_ROOT/config/local.env.example" ||
      fail "config/local.env.example missing key '$key' from CONFIG-KEYS.md"
  done

  # 4. Verify make help lists up/down/logs and make logs S=caddy works.
  local help_out
  help_out="$(make --no-print-directory help)"
  local tgt
  for tgt in up down logs; do
    printf '%s\n' "$help_out" | grep -Eq "^[[:space:]]+${tgt}[[:space:]]+" ||
      fail "make help missing target '$tgt'"
  done
  make --no-print-directory logs S=caddy LOGS_FLAGS="--tail=5" >/dev/null ||
    fail "make logs S=caddy failed"

  # 5. Verify scripts/stack/wait.sh fails and prints the first failing service name.
  neg_project="hugo-wait-neg-$$"
  trap 'docker rm -f "${neg_project:-}-failing-svc-1" >/dev/null 2>&1 || true' EXIT
  docker run -d \
    --name "${neg_project}-failing-svc-1" \
    --label "com.docker.compose.project=${neg_project}" \
    --label "com.docker.compose.service=failing-svc" \
    --health-cmd "exit 1" \
    --health-interval 1s \
    --health-retries 2 \
    --health-timeout 1s \
    alpine:3.21 sleep 30 >/dev/null

  local wait_out="" wait_rc=0
  wait_out="$(bash "$REPO_ROOT/scripts/stack/wait.sh" --project "$neg_project" --timeout 15 2>&1)" || wait_rc=$?
  docker rm -f "${neg_project}-failing-svc-1" >/dev/null 2>&1 || true
  trap - EXIT

  [ "$wait_rc" -ne 0 ] || fail "wait.sh exited 0 for an unhealthy service"
  printf '%s' "$wait_out" | grep -q 'failing-svc' ||
    fail "wait.sh output did not name failing service 'failing-svc': $wait_out"

  # 6. Verify make down VOLUMES=1 removes stack containers and named volumes.
  make --no-print-directory down VOLUMES=1 >/dev/null
  local remaining_containers remaining_volumes
  remaining_containers="$(docker ps -aq --filter 'label=com.docker.compose.project=hugo')"
  [ -z "$remaining_containers" ] || fail "make down VOLUMES=1 left containers behind: $remaining_containers"
  remaining_volumes="$(docker volume ls -q --filter 'label=com.docker.compose.project=hugo')"
  [ -z "$remaining_volumes" ] || fail "make down VOLUMES=1 left volumes behind: $remaining_volumes"
}

run_test test_AC1_make_up_idempotent_under_15s
run_test test_AC2_port_443_taken_fails_fast
run_test test_AC3_verify_ingress_ready_200
run_test test_AC4_core_deliverables_and_wait_failure

printf '\nPASS: %d/%d acceptance tests succeeded\n' "$PASS_COUNT" "$((PASS_COUNT + FAIL_COUNT))"
