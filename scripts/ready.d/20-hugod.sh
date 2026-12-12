#!/usr/bin/env bash
# Reachability check for hugod (docs/spec/INFRA.md: hugod).
# Verifies /healthz over both the Unix socket and loopback 127.0.0.1:7717,
# /readyz SQLite schema readiness, token enforcement on /api/v1/* (401 without
# or with wrong token, 200 on local /api/v1/bots and 501 on still-planned
# operations with keychain install token), and
# `hugo --socket /run/hugo/hugod.sock version`.
#
# Emits one JSON check object conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
EXPECTED_VERSION="${EXPECTED_VERSION:-$(bash "$REPO_ROOT/scripts/buildinfo.sh" --version)}"
ENV_FILE="${HUGO_ENV_FILE:-$REPO_ROOT/config/local.env}"
SOCKET_PATH="${HUGOD_SOCKET:-/run/hugo/hugod.sock}"
LISTEN_ADDR="${HUGOD_LISTEN_ADDR:-127.0.0.1:7717}"

json_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | tr '\n' ' '
}

emit_check() {
  local id="$1" ok="$2" status="$3" detail="$4" fix="$5"
  printf '{"id":"%s","ok":%s,"status":"%s","detail":"%s","fix":"%s"}\n' \
    "$(json_escape "$id")" \
    "$ok" \
    "$(json_escape "$status")" \
    "$(json_escape "$detail")" \
    "$(json_escape "$fix")"
}

cli_version_matches() {
  local out="$1"
  printf '%s' "$out" | grep -Fq "$EXPECTED_VERSION" \
    && printf '%s' "$out" | grep -Fq "MATCH" \
    && ! printf '%s' "$out" | grep -Fq "DRIFT"
}

if [ "$TARGET_ENV" != "local" ]; then
  emit_check "hugod" "true" "skipped" "local-only hugod socket/loopback check skipped when ENV=${TARGET_ENV}" ""
  exit 0
fi

# Allow hermetic non-Docker testing when caller supplies HUGOD_PROBE_BIN.
if [ -n "${HUGOD_PROBE_BIN:-}" ]; then
  probe_args=(probe --socket "$SOCKET_PATH" --listen "$LISTEN_ADDR" --expected-version "$EXPECTED_VERSION")
  if [ -n "${HUGO_DATA_DIR:-}" ]; then
    probe_args+=(--data-dir "$HUGO_DATA_DIR")
  fi
  probe_err=""
  if ! probe_err="$("$HUGOD_PROBE_BIN" "${probe_args[@]}" 2>&1 >/dev/null)"; then
    emit_check "hugod" "false" "probe-failed" "hugod probe failed: ${probe_err}" "Check hugod daemon socket (${SOCKET_PATH}), loopback (${LISTEN_ADDR}), and data dir"
    exit 1
  fi
  if [ -n "${HUGO_CLI_BIN:-}" ]; then
    cli_out=""
    if ! cli_out="$("$HUGO_CLI_BIN" --socket "$SOCKET_PATH" version 2>&1)" || ! cli_version_matches "$cli_out"; then
      emit_check "hugod" "false" "cli-version-failed" "hugo --socket ${SOCKET_PATH} version expected ${EXPECTED_VERSION} with MATCH (got: ${cli_out})" "Verify hugo CLI and hugod socket ${SOCKET_PATH}"
      exit 1
    fi
  fi
  emit_check "hugod" "true" "200" "hugod socket (${SOCKET_PATH}) and loopback (${LISTEN_ADDR}) /healthz=200 (X-Hugo-Version=${EXPECTED_VERSION}), /api/v1/bots enforces 401/200" ""
  exit 0
fi

project="${COMPOSE_PROJECT_NAME:-}"
if [ -z "$project" ] && [ -f "$ENV_FILE" ]; then
  project="$(awk -F= '$1 == "COMPOSE_PROJECT_NAME" { sub(/^[^=]*=/, ""); print; exit }' "$ENV_FILE")"
fi
project="${project:-hugo}"

cid="$(docker ps \
  --filter "label=com.docker.compose.project=${project}" \
  --filter "label=com.docker.compose.service=hugod" \
  --filter "status=running" \
  -q | head -n1 || true)"

if [ -z "$cid" ]; then
  emit_check "hugod" "false" "down" "hugod container is not running in project ${project}" "Run 'make up' and inspect 'make logs S=hugod'"
  exit 1
fi

probe_err=""
if ! probe_err="$(docker exec "$cid" /usr/local/bin/hugod probe \
  --socket "$SOCKET_PATH" \
  --listen "$LISTEN_ADDR" \
  --data-dir /data \
  --expected-version "$EXPECTED_VERSION" 2>&1 >/dev/null)"; then
  emit_check "hugod" "false" "probe-failed" "hugod socket/loopback probe failed: ${probe_err}" "Run 'make up' and inspect 'make logs S=hugod'"
  exit 1
fi

cli_out=""
if ! cli_out="$(docker exec "$cid" /usr/local/bin/hugo --socket "$SOCKET_PATH" version 2>&1)" || ! cli_version_matches "$cli_out"; then
  emit_check "hugod" "false" "cli-version-failed" "hugo --socket ${SOCKET_PATH} version expected ${EXPECTED_VERSION} with MATCH (got: ${cli_out})" "Rebuild and restart hugod via 'make down && make up'"
  exit 1
fi

emit_check "hugod" "true" "200" "hugod socket (${SOCKET_PATH}) and loopback (${LISTEN_ADDR}) /healthz=200 (X-Hugo-Version=${EXPECTED_VERSION}), /api/v1/bots enforces 401/200, hugo --socket version matched" ""
