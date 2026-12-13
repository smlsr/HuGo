#!/bin/sh
# Wrapper entrypoint for hugo-bifrost: runs upstream Bifrost strictly on loopback
# (default 127.0.0.1:8081) behind hugo-healthshim (default :8080) so /healthz and
# all proxied responses carry HUGO's 5-part X-Hugo-Version / X-Hugo-Commit headers
# (VERSIONING.md V2.4) without colliding with upstream ENV APP_PORT=8080 or cloud PORT.
set -eu

resolve_shim_listen() {
  if [ -n "${LISTEN_ADDR:-}" ]; then
    printf '%s' "$LISTEN_ADDR"
  elif [ -n "${PORT:-}" ]; then
    case "$PORT" in
      :*) printf '%s' "$PORT" ;;
      *)  printf ':%s' "$PORT" ;;
    esac
  elif [ -n "${LISTEN:-}" ]; then
    printf '%s' "$LISTEN"
  else
    printf ':8080'
  fi
}

SHIM_LISTEN="$(resolve_shim_listen)"
SHIM_PORT="${SHIM_LISTEN##*:}"

case "${1:-}" in
  --version|-version|version)
    exec /usr/local/bin/hugo-healthshim --version
    ;;
  --healthcheck|-healthcheck|healthcheck)
    export LISTEN_ADDR="$SHIM_LISTEN"
    exec /usr/local/bin/hugo-healthshim --healthcheck
    ;;
esac

if [ -z "${BIFROST_ADMIN_KEY:-}" ] || [ "${BIFROST_ADMIN_KEY}" = "__GENERATE_HEX32__" ]; then
  echo "ERROR: BIFROST_ADMIN_KEY must be set to a non-empty secret (not __GENERATE_HEX32__) before starting hugo-bifrost" >&2
  exit 1
fi

# Always bind Bifrost strictly to loopback on a distinct internal port so upstream
# image ENV defaults (APP_HOST=0.0.0.0, APP_PORT=8080) or injected PORT never collide
# with hugo-healthshim or expose Bifrost directly.
BIFROST_HOST="${BIFROST_INTERNAL_HOST:-127.0.0.1}"
BIFROST_PORT="${BIFROST_INTERNAL_PORT:-8081}"
if [ "$BIFROST_PORT" = "$SHIM_PORT" ]; then
  if [ "$SHIM_PORT" = "8081" ]; then
    BIFROST_PORT="18081"
  else
    BIFROST_PORT="8081"
  fi
fi

export APP_DIR="${APP_DIR:-/app/data}"
export LISTEN_ADDR="$SHIM_LISTEN"
export SERVICE_NAME="${SERVICE_NAME:-hugo-bifrost}"
export UPSTREAM_URL="${UPSTREAM_URL:-http://${BIFROST_HOST}:${BIFROST_PORT}}"
export UPSTREAM_HEALTH_URL="${UPSTREAM_HEALTH_URL:-http://${BIFROST_HOST}:${BIFROST_PORT}/health}"

CONFIG_SRC="${BIFROST_CONFIG_SOURCE:-/etc/hugo-bifrost/config.json}"
BIFROST_BIN="${BIFROST_ENTRYPOINT:-/app/docker-entrypoint.sh}"
HEALTHSHIM_BIN="${HUGO_HEALTHSHIM_BIN:-/usr/local/bin/hugo-healthshim}"

sync_config() {
  if [ -f "$CONFIG_SRC" ]; then
    mkdir -p "$APP_DIR" 2>/dev/null || true
    if [ ! -f "$APP_DIR/config.json" ] || ! cmp -s "$CONFIG_SRC" "$APP_DIR/config.json" 2>/dev/null; then
      cp "$CONFIG_SRC" "$APP_DIR/config.json"
    fi
  fi
}

sync_config

BIFROST_PID=""
SHIM_PID=""
RELOAD_REQUESTED=0
RELOAD_IN_FLIGHT=0

start_bifrost() {
  # Launch Bifrost with PORT unset and APP_HOST/APP_PORT forced to loopback so
  # /app/docker-entrypoint.sh cannot inherit cloud PORT or bind 0.0.0.0.
  (
    unset PORT
    export APP_HOST="$BIFROST_HOST"
    export APP_PORT="$BIFROST_PORT"
    exec "$BIFROST_BIN"
  ) &
  BIFROST_PID=$!
}

request_reload() {
  RELOAD_REQUESTED=1
}

shutdown() {
  trap - TERM INT HUP USR1
  if [ -n "$SHIM_PID" ]; then
    kill "$SHIM_PID" 2>/dev/null || true
  fi
  if [ -n "$BIFROST_PID" ]; then
    kill "$BIFROST_PID" 2>/dev/null || true
  fi
  wait 2>/dev/null || true
  exit 0
}

trap shutdown TERM INT
trap request_reload HUP USR1

start_bifrost

"$HEALTHSHIM_BIN" &
SHIM_PID=$!

while kill -0 "$SHIM_PID" 2>/dev/null; do
  if [ "$RELOAD_REQUESTED" -eq 1 ]; then
    RELOAD_IN_FLIGHT=1
    waited=0
    if [ -n "$BIFROST_PID" ]; then
      kill -TERM "$BIFROST_PID" 2>/dev/null || true
      while kill -0 "$BIFROST_PID" 2>/dev/null; do
        kill -0 "$SHIM_PID" 2>/dev/null || break
        if [ "$waited" -ge "${BIFROST_RELOAD_GRACE_SECONDS:-15}" ]; then
          kill -KILL "$BIFROST_PID" 2>/dev/null || true
          break
        fi
        sleep 1 &
        wait $! || true
        waited=$((waited + 1))
      done
      if kill -0 "$BIFROST_PID" 2>/dev/null; then
        kill -KILL "$BIFROST_PID" 2>/dev/null || true
      fi
      wait "$BIFROST_PID" 2>/dev/null || true
    fi
    RELOAD_REQUESTED=0
    RELOAD_IN_FLIGHT=0
    kill -0 "$SHIM_PID" 2>/dev/null || break
    sync_config
    start_bifrost
    continue
  fi
  if ! kill -0 "$BIFROST_PID" 2>/dev/null; then
    if [ "$RELOAD_REQUESTED" -eq 1 ]; then
      continue
    fi
    break
  fi
  sleep 1 &
  wait $! || true
done

rc=1
if ! kill -0 "$BIFROST_PID" 2>/dev/null; then
  wait "$BIFROST_PID" || rc=$?
  kill "$SHIM_PID" 2>/dev/null || true
  wait "$SHIM_PID" 2>/dev/null || true
else
  wait "$SHIM_PID" || rc=$?
  kill -TERM "$BIFROST_PID" 2>/dev/null || true
  waited=0
  while kill -0 "$BIFROST_PID" 2>/dev/null; do
    if [ "$waited" -ge "${BIFROST_RELOAD_GRACE_SECONDS:-15}" ]; then
      kill -KILL "$BIFROST_PID" 2>/dev/null || true
      break
    fi
    sleep 1
    waited=$((waited + 1))
  done
  wait "$BIFROST_PID" 2>/dev/null || true
fi
exit "$rc"
