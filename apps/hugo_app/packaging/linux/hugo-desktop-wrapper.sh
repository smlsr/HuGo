#!/usr/bin/env bash
# HuGo Linux desktop launcher wrapper.
# Resolves the bundled hugod sidecar, exposes build-stamped ui-version, and
# performs the Wayland ScreenCast portal preflight check when host computer use
# is enabled (PKG-LINUX AC-1, AC-2).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

resolve_install_root() {
  if [ -n "${HUGO_INSTALL_ROOT:-}" ] && [ -d "$HUGO_INSTALL_ROOT" ]; then
    printf '%s\n' "$HUGO_INSTALL_ROOT"
    return 0
  fi
  if [ -n "${APPDIR:-}" ] && [ -d "${APPDIR}/usr/lib/hugo" ]; then
    printf '%s\n' "${APPDIR}/usr/lib/hugo"
    return 0
  fi
  if [ -d "${SCRIPT_DIR}/../lib/hugo" ]; then
    (cd "${SCRIPT_DIR}/../lib/hugo" && pwd)
    return 0
  fi
  if [ -d "/usr/lib/hugo" ]; then
    printf '%s\n' "/usr/lib/hugo"
    return 0
  fi
  printf '%s\n' "$SCRIPT_DIR"
}

INSTALL_ROOT="$(resolve_install_root)"
APP_BIN="${HUGO_APP_BIN:-${INSTALL_ROOT}/hugo_app}"
VERSION_FILE="${INSTALL_ROOT}/VERSION"
BUILDINFO_JSON="${INSTALL_ROOT}/BUILDINFO.json"

read_stamped_version() {
  if [ -f "$VERSION_FILE" ]; then
    tr -d '[:space:]' < "$VERSION_FILE"
    return 0
  fi
  if [ -f "$BUILDINFO_JSON" ] && command -v python3 >/dev/null 2>&1; then
    python3 - "$BUILDINFO_JSON" <<'PYEOF'
import json, sys
try:
    data = json.load(open(sys.argv[1], encoding="utf-8"))
    ver = str(data.get("version", "")).strip()
    if ver:
        print(ver)
        sys.exit(0)
except Exception:
    pass
sys.exit(1)
PYEOF
    return $?
  fi
  printf '%s\n' "0.0.0.0.dev"
}

read_stamped_commit() {
  if [ -f "$BUILDINFO_JSON" ] && command -v python3 >/dev/null 2>&1; then
    python3 - "$BUILDINFO_JSON" <<'PYEOF'
import json, sys
try:
    data = json.load(open(sys.argv[1], encoding="utf-8"))
    print(str(data.get("shortHash", data.get("commit", "dev"))).strip() or "dev")
    sys.exit(0)
except Exception:
    pass
print("dev")
PYEOF
    return 0
  fi
  printf '%s\n' "dev"
}

emit_log() {
  local level="$1" outcome="$2" msg="$3"
  if [ "${HUGO_LOG_JSON:-0}" != "1" ]; then
    return 0
  fi
  local ver commit ts trace_id span_id run_id
  ver="$(read_stamped_version)"
  commit="$(read_stamped_commit)"
  ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  trace_id="$(od -An -N16 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n' || printf '00000000000000000000000000000000')"
  span_id="$(od -An -N8 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n' || printf '0000000000000000')"
  run_id="$(od -An -N8 -tx1 /dev/urandom 2>/dev/null | tr -d ' \n' || printf '0000000000000000')"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$ts" "$level" "$msg" "$ver" "$commit" "$trace_id" "$span_id" "$run_id" "$outcome" <<'PYEOF' >&2
import json, sys
ts, level, msg, ver, commit, trace_id, span_id, run_id, outcome = sys.argv[1:10]
print(json.dumps({
    "ts": ts,
    "level": level,
    "msg": msg,
    "event": "pkg.pkg_linux",
    "service": "hugo-desktop-linux",
    "version": ver,
    "commit": commit,
    "trace_id": trace_id,
    "span_id": span_id,
    "account_id": "",
    "bot_id": "",
    "run_id": run_id,
    "outcome": outcome,
}, sort_keys=True))
PYEOF
  fi
}

is_wayland_session() {
  local session_type
  session_type="$(printf '%s' "${XDG_SESSION_TYPE:-}" | tr '[:upper:]' '[:lower:]')"
  if [ "$session_type" = "wayland" ] || [ -n "${WAYLAND_DISPLAY:-}" ]; then
    return 0
  fi
  return 1
}

has_screencast_portal() {
  # Testability hook for hermetic CI checks.
  if [ -n "${HUGO_PORTAL_CHECK_CMD:-}" ]; then
    bash -c "$HUGO_PORTAL_CHECK_CMD" >/dev/null 2>&1
    return $?
  fi

  # 1. Check live D-Bus session bus for org.freedesktop.portal.ScreenCast.
  if [ -n "${DBUS_SESSION_BUS_ADDRESS:-}" ]; then
    if command -v gdbus >/dev/null 2>&1; then
      if gdbus introspect --session \
        --dest org.freedesktop.portal.Desktop \
        --object-path /org/freedesktop/portal/desktop 2>/dev/null | \
        grep -Fq "interface org.freedesktop.portal.ScreenCast"; then
        return 0
      fi
    elif command -v dbus-send >/dev/null 2>&1; then
      if dbus-send --session --print-reply \
        --dest=org.freedesktop.portal.Desktop \
        /org/freedesktop/portal/desktop \
        org.freedesktop.DBus.Introspectable.Introspect 2>/dev/null | \
        grep -Fq "org.freedesktop.portal.ScreenCast"; then
        return 0
      fi
    fi
  fi

  # 2. Check installed xdg-desktop-portal backend descriptors for ScreenCast.
  local portal_dir="${HUGO_PORTAL_DIR:-/usr/share/xdg-desktop-portal/portals}"
  if [ -d "$portal_dir" ]; then
    local pf
    for pf in "$portal_dir"/*.portal; do
      if [ -f "$pf" ] && grep -Fq "org.freedesktop.impl.portal.ScreenCast" "$pf"; then
        return 0
      fi
    done
  fi

  return 1
}

WAYLAND_PORTAL_LIMIT_MSG="Host computer use is unavailable in this Wayland session because no Freedesktop ScreenCast portal (xdg-desktop-portal / org.freedesktop.portal.ScreenCast) is available. Install xdg-desktop-portal and your compositor's portal backend (for example xdg-desktop-portal-gnome, xdg-desktop-portal-kde, or xdg-desktop-portal-wlr), or sign in with an X11 session. Other HuGo features remain available."

check_wayland_portal() {
  if ! is_wayland_session; then
    export HUGO_WAYLAND_PORTAL_STATUS="not_wayland"
    return 0
  fi
  if has_screencast_portal; then
    export HUGO_WAYLAND_PORTAL_STATUS="available"
    return 0
  fi
  export HUGO_WAYLAND_PORTAL_STATUS="missing"
  export HUGO_WAYLAND_PORTAL_NOTICE="$WAYLAND_PORTAL_LIMIT_MSG"
  printf 'HuGo Wayland screen-capture limit: %s\n' "$WAYLAND_PORTAL_LIMIT_MSG" >&2
  emit_log "warn" "wayland_portal_missing" "$WAYLAND_PORTAL_LIMIT_MSG"
  return 78
}

HOST_COMPUTER_USE="${HUGO_HOST_COMPUTER_USE:-0}"
CHECK_PORTAL_ONLY=0
PRINT_VERSION=0
FORWARD_ARGS=()

for arg in "$@"; do
  case "$arg" in
    --version|--ui-version)
      PRINT_VERSION=1
      ;;
    --check-wayland-portal)
      CHECK_PORTAL_ONLY=1
      ;;
    --enable-host-computer-use)
      HOST_COMPUTER_USE=1
      FORWARD_ARGS+=("$arg")
      ;;
    *)
      FORWARD_ARGS+=("$arg")
      ;;
  esac
done

if [ "$PRINT_VERSION" -eq 1 ]; then
  ver="$(read_stamped_version)"
  printf 'ui-version=%s\n' "$ver"
  exit 0
fi

if [ "$CHECK_PORTAL_ONLY" -eq 1 ]; then
  rc=0
  check_wayland_portal || rc=$?
  if [ "$rc" -eq 0 ]; then
    printf 'wayland-portal=%s\n' "${HUGO_WAYLAND_PORTAL_STATUS:-available}"
  fi
  exit "$rc"
fi

if [ "$HOST_COMPUTER_USE" = "1" ] || [ "$HOST_COMPUTER_USE" = "true" ]; then
  portal_rc=0
  check_wayland_portal || portal_rc=$?
  if [ "$portal_rc" -ne 0 ] && [ "${HUGO_HEADLESS_PREFLIGHT:-0}" = "1" ]; then
    exit "$portal_rc"
  fi
fi

# Point the Flutter desktop sidecar supervisor to the bundled hugod binary
# unless the caller explicitly overrode HUGOD_BIN.
if [ -z "${HUGOD_BIN:-}" ] && [ -x "${INSTALL_ROOT}/hugod" ]; then
  export HUGOD_BIN="${INSTALL_ROOT}/hugod"
fi

if [ ! -x "$APP_BIN" ]; then
  printf 'hugo-desktop: application binary not found or not executable: %s\n' "$APP_BIN" >&2
  exit 127
fi

exec "$APP_BIN" ${FORWARD_ARGS[@]+"${FORWARD_ARGS[@]}"}
