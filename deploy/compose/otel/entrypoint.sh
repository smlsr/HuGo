#!/bin/sh
# Supervises otelcol-contrib and hugo-healthshim as non-root UID 10001 while
# ensuring the bind-mounted .local/otel output directory is writable
# (INF-COMPOSE-OTEL, CAP-PLAT-OTEL-SUPERVISOR).
#
# Reload/restart protocol (deterministic nonce request/ack + symlink switch):
#   - Collector always runs with --config=${OUT_DIR}/.active-collector.yaml;
#     repointing that symlink before SIGHUP lets hot reload switch between
#     OTEL_CONFIG_PATH and OTEL_RUNTIME_CONFIG_PATH without losing sighup_only.
#   - Supervisor writes ${OTEL_PID_FILE}.req (nonce, action, mode) atomically,
#     signals SIGHUP (reload) or SIGUSR1 (restart), and waits for a matching
#     nonce in ${OTEL_PID_FILE}.ack before probing /healthz.
#   - Entrypoint confirms SIGHUP only when upstream health_check reports a new
#     upSince generation stamp; otherwise it falls back to supervised restart
#     (under sighup_then_restart) or acks outcome=failed (leaving degraded
#     container up so rollback signals still reach the same PID).
set -eu

OUT_DIR="${OTEL_OUTPUT_DIR:-/var/lib/hugo/otel}"
CONFIG_PATH="${OTEL_CONFIG_PATH:-/etc/hugo/otel/collector.yaml}"
RUNTIME_CONFIG_PATH="${OTEL_RUNTIME_CONFIG_PATH:-}"
PID_FILE="${OTEL_PID_FILE:-$OUT_DIR/otelcol.pid}"
REQ_FILE="${PID_FILE}.req"
ACK_FILE="${PID_FILE}.ack"
ACTIVE_LINK="${OUT_DIR}/.active-collector.yaml"
RELOAD_MODE="${OTEL_CONFIG_RELOAD_MODE:-sighup_then_restart}"
OTELCOL_BIN="${OTELCOL_BIN:-/usr/local/bin/otelcol-contrib}"
HEALTHSHIM_BIN="${HEALTHSHIM_BIN:-/usr/local/bin/hugo-healthshim}"
UPSTREAM_HEALTH_URL="${UPSTREAM_HEALTH_URL:-http://127.0.0.1:13133/}"
RELOAD_TIMEOUT_SECS="${OTEL_RELOAD_TIMEOUT_SECS:-10}"
POLL_SECS="0.2"

mkdir -p "$OUT_DIR"
if [ "$(id -u)" -eq 0 ] && [ "${OTEL_SKIP_PRIV_DROP:-0}" != "1" ]; then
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

# Prints the collector generation stamp (health_check upSince) and exits 0 only
# when the upstream health endpoint answers 2xx.
health_stamp() {
  if [ -n "${OTEL_HEALTH_CHECK_CMD:-}" ]; then
    sh -c "$OTEL_HEALTH_CHECK_CMD" 2>/dev/null
    return $?
  fi
  if command -v curl >/dev/null 2>&1; then
    hs_body="$(curl -fsS --max-time 2 "$UPSTREAM_HEALTH_URL" 2>/dev/null)" || return 1
  elif command -v wget >/dev/null 2>&1; then
    hs_body="$(wget -q -T 2 -O - "$UPSTREAM_HEALTH_URL" 2>/dev/null)" || return 1
  else
    return 1
  fi
  printf '%s' "$hs_body" | sed -n 's/.*"upSince":"\([^"]*\)".*/\1/p'
}

config_digest() {
  cd_sum=""
  if command -v sha256sum >/dev/null 2>&1; then
    cd_sum="$(sha256sum "$1" 2>/dev/null | cut -d' ' -f1)" || cd_sum=""
  elif command -v shasum >/dev/null 2>&1; then
    cd_sum="$(shasum -a 256 "$1" 2>/dev/null | cut -d' ' -f1)" || cd_sum=""
  fi
  if [ -n "$cd_sum" ]; then
    printf 'sha256:%s' "$cd_sum"
  fi
}

otel_pid=""
shim_pid=""
reload_requested=0
restart_requested=0
active_target=""
degraded=0
req_nonce="none"
req_mode="$RELOAD_MODE"

# otelcol always runs --config=$ACTIVE_LINK; repointing the link before SIGHUP is
# what lets a hot reload switch from CONFIG_PATH to RUNTIME_CONFIG_PATH.
point_active_link() {
  active_target="$(resolve_config_path)"
  rm -f "${ACTIVE_LINK}.tmp.$$"
  ln -s "$active_target" "${ACTIVE_LINK}.tmp.$$"
  mv -f "${ACTIVE_LINK}.tmp.$$" "$ACTIVE_LINK"
}

start_otel() {
  "$OTELCOL_BIN" --config="$ACTIVE_LINK" &
  otel_pid=$!
}

stop_otel() {
  if [ -n "$otel_pid" ] && kill -0 "$otel_pid" 2>/dev/null; then
    kill -TERM "$otel_pid" 2>/dev/null || true
    wait "$otel_pid" 2>/dev/null || true
  fi
  otel_pid=""
}

# Polls until upstream is healthy and, when $1 is non-empty, reports a stamp
# different from $1; fails if the collector exits or the poll budget runs out.
await_health() {
  ah_prev="$1"
  ah_tries=$((RELOAD_TIMEOUT_SECS * 5))
  while [ "$ah_tries" -gt 0 ]; do
    if [ -z "$otel_pid" ] || ! kill -0 "$otel_pid" 2>/dev/null; then
      return 1
    fi
    if ah_cur="$(health_stamp)"; then
      if [ -z "$ah_prev" ]; then
        return 0
      fi
      if [ -n "$ah_cur" ] && [ "$ah_cur" != "$ah_prev" ]; then
        return 0
      fi
    fi
    ah_tries=$((ah_tries - 1))
    sleep "$POLL_SECS"
  done
  return 1
}

read_request() {
  req_nonce="none"
  req_mode=""
  if [ -s "$REQ_FILE" ]; then
    req_nonce="$(sed -n 's/^nonce=//p' "$REQ_FILE" | head -n 1)"
    req_mode="$(sed -n 's/^mode=//p' "$REQ_FILE" | head -n 1)"
  fi
  case "$req_nonce" in
    ''|*[!0-9a-f]*) req_nonce="none" ;;
  esac
  case "$req_mode" in
    sighup_then_restart|restart_only|sighup_only) ;;
    *)
      case "$RELOAD_MODE" in
        sighup_then_restart|restart_only|sighup_only) req_mode="$RELOAD_MODE" ;;
        *) req_mode="sighup_then_restart" ;;
      esac
      ;;
  esac
}

write_ack() {
  wa_digest="$(config_digest "$active_target")" || wa_digest=""
  if {
    printf 'nonce=%s\naction=%s\noutcome=%s\nmode=%s\n' "$req_nonce" "$1" "$2" "$3"
    printf 'config=%s\ndigest=%s\notel_pid=%s\n' "$active_target" "$wa_digest" "${otel_pid:-0}"
  } > "${ACK_FILE}.tmp.$$"; then
    mv -f "${ACK_FILE}.tmp.$$" "$ACK_FILE" || rm -f "${ACK_FILE}.tmp.$$"
  else
    rm -f "${ACK_FILE}.tmp.$$"
  fi
  if [ "$2" = "ok" ]; then
    degraded=0
  else
    degraded=1
  fi
}

supervised_restart_otel() {
  stop_otel
  point_active_link
  start_otel
  await_health ""
}

handle_reload() {
  reload_requested=0
  read_request
  if [ "$req_mode" = "restart_only" ]; then
    if supervised_restart_otel; then
      write_ack reload ok supervised_restart
    else
      write_ack reload failed supervised_restart
    fi
    return 0
  fi

  pre_stamp=""
  if [ -n "$otel_pid" ] && kill -0 "$otel_pid" 2>/dev/null; then
    pre_stamp="$(health_stamp)" || pre_stamp=""
  fi
  if [ -n "$pre_stamp" ]; then
    point_active_link
    kill -HUP "$otel_pid" 2>/dev/null || true
    if await_health "$pre_stamp"; then
      write_ack reload ok sighup
      return 0
    fi
  fi

  if [ "$req_mode" = "sighup_then_restart" ]; then
    if supervised_restart_otel; then
      write_ack reload ok supervised_restart
    else
      write_ack reload failed supervised_restart
    fi
  else
    write_ack reload failed sighup
  fi
}

handle_restart() {
  restart_requested=0
  read_request
  if supervised_restart_otel; then
    write_ack restart ok supervised_restart
  else
    write_ack restart failed supervised_restart
  fi
}

shutdown() {
  rm -f "$PID_FILE" "$REQ_FILE" "$ACK_FILE" "$ACTIVE_LINK" 2>/dev/null || true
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
point_active_link
start_otel

"$HEALTHSHIM_BIN" &
shim_pid=$!

while true; do
  if [ "$reload_requested" -ne 0 ]; then
    handle_reload
    continue
  fi
  if [ "$restart_requested" -ne 0 ]; then
    handle_restart
    continue
  fi
  if [ -z "$otel_pid" ] || ! kill -0 "$otel_pid" 2>/dev/null; then
    [ "$degraded" -eq 1 ] || break
  fi
  if [ -z "$shim_pid" ] || ! kill -0 "$shim_pid" 2>/dev/null; then
    break
  fi
  sleep 1 &
  wait $! 2>/dev/null || true
done

rm -f "$PID_FILE" "$REQ_FILE" "$ACK_FILE" "$ACTIVE_LINK" 2>/dev/null || true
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
