#!/usr/bin/env bash
# Shared helper library for HUGO operational and deployment drills (VER-DEPLOY-DRILLS).
# Stamps every structured log event with the build's 5-part version and short commit hash
# from scripts/buildinfo.sh (never hard-coded) and scrubs accidental secret patterns.

DRILL_COMMON_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
DRILL_REPO_ROOT="${DRILL_REPO_ROOT:-$(cd "$DRILL_COMMON_DIR/../.." && pwd)}"

drill_load_buildinfo() {
  if [ -n "${DRILL_VERSION:-}" ] && [ -n "${DRILL_COMMIT:-}" ]; then
    return 0
  fi
  local bi_json=""
  if [ -x "$DRILL_REPO_ROOT/scripts/buildinfo.sh" ] || [ -f "$DRILL_REPO_ROOT/scripts/buildinfo.sh" ]; then
    bi_json="$(bash "$DRILL_REPO_ROOT/scripts/buildinfo.sh" --json 2>/dev/null || true)"
  fi
  if [ -n "$bi_json" ] && command -v python3 >/dev/null 2>&1; then
    local parsed
    parsed="$(python3 - "$bi_json" <<'PY' 2>/dev/null || true
import json, sys
try:
    d = json.loads(sys.argv[1])
    print(d.get("version") or "0.0.0.0.dev")
    print(d.get("shortHash") or "dev")
except Exception:
    print("0.0.0.0.dev")
    print("dev")
PY
)"
    DRILL_VERSION="$(printf '%s\n' "$parsed" | sed -n '1p')"
    DRILL_COMMIT="$(printf '%s\n' "$parsed" | sed -n '2p')"
  fi
  DRILL_VERSION="${DRILL_VERSION:-0.0.0.0.dev}"
  DRILL_COMMIT="${DRILL_COMMIT:-dev}"
  export DRILL_VERSION DRILL_COMMIT
}

# Scrubs bearer tokens, passwords, and hex/key assignments from arbitrary log text.
drill_redact() {
  local input="${1:-}"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$input" <<'PY'
import re, sys
s = sys.argv[1]
s = re.sub(r"(?i)(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+", r"\1 [REDACTED]", s)
s = re.sub(r"(?i)\b([A-Z0-9_]*(?:SECRET|TOKEN|PASSWORD|PASSWD|KEY|DSN)[A-Z0-9_]*)=([^\s,;\"']+)", r"\1=[REDACTED]", s)
s = re.sub(r"([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+):[^/\s@]+@", r"\1:[REDACTED]@", s)
sys.stdout.write(s)
PY
  else
    printf '%s' "$input"
  fi
}

# Emits one structured JSON log line to stderr (component: ver.ver_deploy_drills).
drill_log() {
  local level="$1"
  local drill_name="$2"
  local event="$3"
  local msg="$4"
  drill_load_buildinfo
  local safe_msg
  safe_msg="$(drill_redact "$msg")"
  local ts
  ts="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
  if command -v python3 >/dev/null 2>&1; then
    python3 - "$ts" "$level" "$drill_name" "$event" "$safe_msg" "$DRILL_VERSION" "$DRILL_COMMIT" <<'PY' >&2
import json, sys
ts, level, drill, event, msg, ver, commit = sys.argv[1:8]
print(json.dumps({
    "ts": ts,
    "level": level,
    "component": "ver.ver_deploy_drills",
    "drill": drill,
    "event": event,
    "version": ver,
    "commit": commit,
    "msg": msg,
}, separators=(",", ":")))
PY
  else
    printf '{"ts":"%s","level":"%s","component":"ver.ver_deploy_drills","drill":"%s","event":"%s","version":"%s","commit":"%s"}\n' \
      "$ts" "$level" "$drill_name" "$event" "$DRILL_VERSION" "$DRILL_COMMIT" >&2
  fi
}

drill_require_cmd() {
  local cmd="$1"
  if ! command -v "$cmd" >/dev/null 2>&1; then
    printf 'error: required command %q not found on PATH\n' "$cmd" >&2
    return 1
  fi
}
