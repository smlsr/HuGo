#!/bin/sh
# Supervises otelcol-contrib and hugo-healthshim as non-root UID 10001 while
# ensuring the bind-mounted .local/otel output directory is writable
# (INF-COMPOSE-OTEL, CAP-PLAT-OTEL-SUPERVISOR).
#
# Reload/restart contract:
#   - SIGHUP: attempts hot reload (`kill -HUP` to otelcol-contrib) first when
#     OTEL_CONFIG_RELOAD_MODE is sighup_then_restart or sighup_only; verifies
#     collector liveness/health and falls back to supervised restart when
#     sighup_then_restart is active.
#   - SIGUSR1: triggers an immediate supervised restart of otelcol-contrib while
#     keeping hugo-healthshim up so /healthz reports 503 during downtime and 200
#     only once the collector passes upstream health checks.
set -eu

OUT_DIR="${OTEL_OUTPUT_DIR:-/var/lib/hugo/otel}"
CONFIG_PATH="${OTEL_CONFIG_PATH:-/etc/hugo/otel/collector.yaml}"
RUNTIME_CONFIG_PATH="${OTEL_RUNTIME_CONFIG_PATH:-}"
PID_FILE="${OTEL_PID_FILE:-$OUT_DIR/otelcol.pid}"
RELOAD_MODE="${OTEL_CONFIG_RELOAD_MODE:-sighup_then_restart}"
OTELCOL_BIN="${OTELCOL_BIN:-/usr/local/bin/otelcol-contrib}"
HEALTHSHIM_BIN="${HEALTHSHIM_BIN:-/usr/local/bin/hugo-healthshim}"
UPSTREAM_HEALTH_URL="${UPSTREAM_HEALTH_URL:-http://127.0.0.1:13133/}"
RELOAD_GRACE_SECS="${OTEL_RELOAD_GRACE_SECS:-1}"

mkdir -p "$OUT_DIR"
if [ "$(id -u)" -eq 0 ]; then
  chmod 0777 "$OUT_DIR" 2>/dev/null || true
  for f in metrics.jsonl traces.jsonl logs.jsonl; do
    if [ -e "$OUT_DIR/$f" ]; then
      chmod 0666 "$OUT_DIR/$f" 2>/dev/null || true
    fi
  done
  exec su -m -s /bin/sh otel -c 'exec /usr/local/bin/hugo-otel-entrypoint'
fi

umask 0000
for f in metrics.jsonl traces.jsonl logs.jsonl; do
  touch "$OUT_DIR/$f" 2>/dev/null || true
done

resolve_config_path() {
  if [ -n "$RUNTIME_CONFIG_PATH" ] && [ -s "$RUNTIME_CONFIG_PATH" ]; then
    printf '%s' "$RUNTIME_CONFIG_PATH"
  else
    printf '%s' "$CONFIG_PATH"
  fi
}

write_pid_file() {
  tmp_pid="${PID_FILE}.tmp.$$"
  printf '%s\n' "$$" > "$tmp_pid" 2>/dev/null || return 0
  mv -f "$tmp_pid" "$PID_FILE" 2>/dev/null || rm -f "$tmp_pid"
}

check_upstream_health() {
  if [ -n "${OTEL_HEALTH_CHECK_CMD:-}" ]; then
    sh -c "$OTEL_HEALTH_CHECK_CMD" >/dev/null 2>&1
    return $?
  fi
  if command -v curl >/dev/null 2>&1; then
    curl -fsS --max-time 2 "$UPSTREAM_HEALTH_URL" >/dev/null 2>&1
    return $?
  fi
  if command -v wget >/dev/null 2>&1; then
    wget -q -T 2 -O /dev/null "$UPSTREAM_HEALTH_URL" >/dev/null 2>&1
    return $?
  fi
  # Without an HTTP client in minimal scratch/busybox, fall back to process liveness.
  [ -n "$otel_pid" ] && kill -0 "$otel_pid" 2>/dev/null
}

otel_pid=""
shim_pid=""
reload_requested=0
restart_requested=0

start_otel() {
  active_cfg="$(resolve_config_path)"
  "$OTELCOL_BIN" --config="$active_cfg" &
  otel_pid=$!
}

stop_otel() {
  if [ -n "$otel_pid" ] && kill -0 "$otel_pid" 2>/dev/null; then
    kill -TERM "$otel_pid" 2>/dev/null || true
    wait "$otel_pid" 2>/dev/null || true
  fi
  otel_pid=""
}

supervised_restart_otel() {
  stop_otel
  start_otel
}

handle_reload() {
  reload_requested=0
  case "$RELOAD_MODE" in
    restart_only)
      supervised_restart_otel
      return 0
      ;;
    sighup_only|sighup_then_restart)
      ;;
    *)
      RELOAD_MODE="sighup_then_restart"
      ;;
  esac

  if [ -n "$otel_pid" ] && kill -0 "$otel_pid" 2>/dev/null; then
    kill -HUP "$otel_pid" 2>/dev/null || true
    sleep "$RELOAD_GRACE_SECS"
    if kill -0 "$otel_pid" 2>/dev/null && check_upstream_health; then
      return 0
    fi
  fi

  if [ "$RELOAD_MODE" = "sighup_then_restart" ]; then
    supervised_restart_otel
  fi
}

shutdown() {
  rm -f "$PID_FILE" 2>/dev/null || true
  if [ -n "$shim_pid" ]; then
    kill -TERM "$shim_pid" 2>/dev/null || true
  fi
  stop_otel
  wait 2>/dev/null || true
  exit 0
}

trap shutdown TERM INT
trap 'reload_requested=1' HUP
trap 'restart_requested=1' USR1

write_pid_file
start_otel

"$HEALTHSHIM_BIN" &
shim_pid=$!

while true; do
  if [ "$reload_requested" -ne 0 ]; then
    handle_reload
    continue
  fi
  if [ "$restart_requested" -ne 0 ]; then
    restart_requested=0
    supervised_restart_otel
    continue
  fi
  if [ -z "$otel_pid" ] || ! kill -0 "$otel_pid" 2>/dev/null; then
    break
  fi
  if [ -z "$shim_pid" ] || ! kill -0 "$shim_pid" 2>/dev/null; then
    break
  fi
  sleep 1 &
  wait $! 2>/dev/null || true
done

rm -f "$PID_FILE" 2>/dev/null || true
rc=1
if [ -n "$otel_pid" ] && ! kill -0 "$otel_pid" 2>/dev/null; then
  wait "$otel_pid" || rc=$?
  [ -n "$shim_pid" ] && kill -TERM "$shim_pid" 2>/dev/null || true
else
  [ -n "$shim_pid" ] && wait "$shim_pid" || rc=$?
  stop_otel
fi
wait 2>/dev/null || true
exit "${rc:-1}"
