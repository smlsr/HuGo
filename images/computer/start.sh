#!/usr/bin/env bash
# Companion computer container supervisor (BOX-IMAGE).
# Validates HUGO_BOX_TOKEN, runs as unprivileged user `hugo` (/home/hugo),
# starts hugo-boxd first, and then starts headless hugod when
# HUGO_COMPANION_LINK is set. Never logs tokens or secret values.
set -euo pipefail

trim_ws() {
  local val="$1"
  val="${val#"${val%%[![:space:]]*}"}"
  val="${val%"${val##*[![:space:]]}"}"
  printf '%s' "$val"
}

box_token="$(trim_ws "${HUGO_BOX_TOKEN:-}")"
if [ -z "$box_token" ]; then
  printf 'hugo-boxd: HUGO_BOX_TOKEN required\n' >&2
  exit 1
fi

if [ "$(id -u)" -eq 0 ]; then
  hugo_uid="$(id -u hugo)"
  hugo_gid="$(id -g hugo)"
  data_dir="${HUGO_DATA_DIR:-/home/hugo/.hugo}"
  socket_path="${HUGOD_SOCKET:-/run/hugo/hugod.sock}"
  mkdir -p /home/hugo /home/hugo/workspace /home/hugo/workspace/downloads "$data_dir" /run/hugo
  if [ -n "$socket_path" ] && [ "$(printf '%s' "$socket_path" | tr '[:upper:]' '[:lower:]')" != "none" ]; then
    socket_dir="$(dirname "$socket_path")"
    mkdir -p "$socket_dir"
    chown "${hugo_uid}:${hugo_gid}" "$socket_dir"
  fi
  chown "${hugo_uid}:${hugo_gid}" /home/hugo /home/hugo/workspace /home/hugo/workspace/downloads "$data_dir" /run/hugo
  chmod 0700 "$data_dir" /run/hugo 2>/dev/null || true
  export HOME=/home/hugo USER=hugo
  exec setpriv --reuid="$hugo_uid" --regid="$hugo_gid" --init-groups -- /usr/local/bin/hugo-computer-start "$@"
fi

export HOME="${HOME:-/home/hugo}"
export USER="${USER:-hugo}"

workspace_dir="${HUGO_WORKSPACE:-${HOME}/workspace}"
data_dir="${HUGO_DATA_DIR:-${HOME}/.hugo}"
socket_path="${HUGOD_SOCKET:-/run/hugo/hugod.sock}"
hugod_listen="${HUGOD_LISTEN_ADDR:-127.0.0.1:7717}"
boxd_listen="${HUGO_BOXD_LISTEN:-0.0.0.0:7718}"

mkdir -p "$workspace_dir" "${workspace_dir}/downloads" "$data_dir"
chmod 0700 "$data_dir" 2>/dev/null || true

if [ -n "$socket_path" ] && [ "$(printf '%s' "$socket_path" | tr '[:upper:]' '[:lower:]')" != "none" ]; then
  mkdir -p "$(dirname "$socket_path")"
fi

boxd_pid=""
hugod_pid=""
sleep_pid=""
shutting_down=0

shutdown() {
  if [ "$shutting_down" -eq 1 ]; then
    return
  fi
  shutting_down=1
  if [ -n "$sleep_pid" ]; then
    kill "$sleep_pid" 2>/dev/null || true
  fi
  if [ -n "$hugod_pid" ]; then
    kill -TERM "$hugod_pid" 2>/dev/null || true
  fi
  if [ -n "$boxd_pid" ]; then
    kill -TERM "$boxd_pid" 2>/dev/null || true
  fi
  if [ -n "$hugod_pid" ]; then
    wait "$hugod_pid" 2>/dev/null || true
  fi
  if [ -n "$boxd_pid" ]; then
    wait "$boxd_pid" 2>/dev/null || true
  fi
  exit 0
}

trap shutdown TERM INT

resolve_probe_url() {
  local addr="$1"
  local host port
  port="${addr##*:}"
  host="${addr%:*}"
  host="${host#[}"
  host="${host%]}"
  case "$host" in
    ""|"0.0.0.0")
      printf 'http://127.0.0.1:%s/healthz' "$port"
      ;;
    "::")
      printf 'http://[::1]:%s/healthz' "$port"
      ;;
    *:*)
      printf 'http://[%s]:%s/healthz' "$host" "$port"
      ;;
    *)
      printf 'http://%s:%s/healthz' "$host" "$port"
      ;;
  esac
}

/usr/local/bin/hugo-boxd --listen "$boxd_listen" &
boxd_pid=$!

companion_link="$(trim_ws "${HUGO_COMPANION_LINK:-}")"
if [ -n "$companion_link" ]; then
  probe_url="$(resolve_probe_url "$boxd_listen")"
  ready=0
  tries=0
  while [ "$tries" -lt 100 ]; do
    if ! kill -0 "$boxd_pid" 2>/dev/null; then
      rc=0
      wait "$boxd_pid" || rc=$?
      exit "${rc:-1}"
    fi
    if curl -fsS -g --max-time 1 "$probe_url" >/dev/null 2>&1; then
      ready=1
      break
    fi
    tries=$((tries + 1))
    sleep 0.1 &
    sleep_pid=$!
    wait "$sleep_pid" 2>/dev/null || true
    sleep_pid=""
  done

  if [ "$ready" -ne 1 ]; then
    printf 'hugo-boxd: failed to answer /healthz before starting hugod\n' >&2
    kill -TERM "$boxd_pid" 2>/dev/null || true
    wait "$boxd_pid" 2>/dev/null || true
    exit 1
  fi

  /usr/local/bin/hugod serve \
    --listen "$hugod_listen" \
    --socket "$socket_path" \
    --data-dir "$data_dir" &
  hugod_pid=$!
fi

while true; do
  if ! kill -0 "$boxd_pid" 2>/dev/null; then
    break
  fi
  if [ -n "$hugod_pid" ] && ! kill -0 "$hugod_pid" 2>/dev/null; then
    break
  fi
  sleep 0.2 &
  sleep_pid=$!
  wait "$sleep_pid" 2>/dev/null || true
  sleep_pid=""
done

if [ "$shutting_down" -eq 1 ]; then
  exit 0
fi

rc=1
if ! kill -0 "$boxd_pid" 2>/dev/null; then
  rc=0
  wait "$boxd_pid" || rc=$?
  if [ -n "$hugod_pid" ]; then
    kill -TERM "$hugod_pid" 2>/dev/null || true
    wait "$hugod_pid" 2>/dev/null || true
  fi
  exit "$rc"
fi

if [ -n "$hugod_pid" ] && ! kill -0 "$hugod_pid" 2>/dev/null; then
  rc=0
  wait "$hugod_pid" || rc=$?
  kill -TERM "$boxd_pid" 2>/dev/null || true
  wait "$boxd_pid" 2>/dev/null || true
  if [ "$rc" -eq 0 ]; then
    rc=1
  fi
  exit "$rc"
fi

exit 1
