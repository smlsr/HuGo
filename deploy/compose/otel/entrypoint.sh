#!/bin/sh
# Supervises otelcol-contrib and hugo-healthshim as non-root UID 10001 while
# ensuring the bind-mounted .local/otel output directory is writable (INF-COMPOSE-OTEL).
set -eu

OUT_DIR="${OTEL_OUTPUT_DIR:-/var/lib/hugo/otel}"
CONFIG_PATH="${OTEL_CONFIG_PATH:-/etc/hugo/otel/collector.yaml}"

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

otel_pid=""
shim_pid=""

shutdown() {
  if [ -n "$shim_pid" ]; then
    kill -TERM "$shim_pid" 2>/dev/null || true
  fi
  if [ -n "$otel_pid" ]; then
    kill -TERM "$otel_pid" 2>/dev/null || true
  fi
  wait 2>/dev/null || true
  exit 0
}

trap shutdown TERM INT

/usr/local/bin/otelcol-contrib --config="$CONFIG_PATH" &
otel_pid=$!

/usr/local/bin/hugo-healthshim &
shim_pid=$!

while kill -0 "$otel_pid" 2>/dev/null && kill -0 "$shim_pid" 2>/dev/null; do
  sleep 1 &
  wait $! || true
done

rc=1
if ! kill -0 "$otel_pid" 2>/dev/null; then
  wait "$otel_pid" || rc=$?
  kill -TERM "$shim_pid" 2>/dev/null || true
else
  wait "$shim_pid" || rc=$?
  kill -TERM "$otel_pid" 2>/dev/null || true
fi
wait 2>/dev/null || true
exit "${rc:-1}"
