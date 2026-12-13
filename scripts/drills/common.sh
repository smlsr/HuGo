#!/usr/bin/env bash
# Shared helper library for HUGO operational and deployment drills (VER-DEPLOY-DRILLS).
# Stamps every structured log event with the build's 5-part version and short commit hash
# from scripts/buildinfo.sh (never hard-coded) and scrubs accidental secret patterns
# via scripts/ready/redact.py strictly over stdin (`python3 -c`, never argv and never
# a heredoc that collides with stdin).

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
    parsed="$(printf '%s' "$bi_json" | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
    print(d.get("version") or "0.0.0.0.dev")
    print(d.get("shortHash") or "dev")
except Exception:
    print("0.0.0.0.dev")
    print("dev")
' 2>/dev/null || true)"
    DRILL_VERSION="$(printf '%s\n' "$parsed" | sed -n '1p')"
    DRILL_COMMIT="$(printf '%s\n' "$parsed" | sed -n '2p')"
  fi
  DRILL_VERSION="${DRILL_VERSION:-0.0.0.0.dev}"
  DRILL_COMMIT="${DRILL_COMMIT:-dev}"
  export DRILL_VERSION DRILL_COMMIT
}

# Scrubs secrets via scripts/ready/redact.py (scrub) plus CLI secret flags and
# platform-prefixed tokens (hugo_, whsec_, Basic). Accepts input via $1 or stdin;
# never passes secret-bearing text on child process argv, and fails closed
# (`[REDACTED]`) if python3 is unavailable.
drill_redact() {
  local has_arg=0
  local input=""
  if [ $# -ge 1 ]; then
    has_arg=1
    input="$1"
  fi
  _drill_redact_stream() {
    if command -v python3 >/dev/null 2>&1; then
      python3 -B -c '
import re, sys
sys.path.insert(0, sys.argv[1])
from redact import scrub

s = sys.stdin.read()
s = scrub(s)
s = re.sub(r"(?i)\b(Basic)\s+[A-Za-z0-9._~+/=-]+", r"\1 [REDACTED]", s)
s = re.sub(
    r"(?i)(--(?:dsn|token|secret|password|passwd|api[-_]?key|auth[-_]?token|admin[-_]?token|signing[-_]?key))(\s*=\s*|\s+)(?:\"[^\"]*\"|\x27[^\x27]*\x27|[^\s]+)",
    r"\1\2[REDACTED]",
    s,
)
s = re.sub(r"\b(?:sk-[A-Za-z0-9_-]{10,}|hugo_[A-Za-z0-9_-]{8,}|whsec_[A-Za-z0-9_-]{8,})\b", "[REDACTED]", s)
s = scrub(s)
sys.stdout.write(s)
' "$DRILL_REPO_ROOT/scripts/ready"
    else
      # Fail closed when python3 is absent instead of emitting raw text.
      cat >/dev/null
      printf '[REDACTED]'
    fi
  }
  if [ "$has_arg" = "1" ]; then
    printf '%s' "$input" | _drill_redact_stream
  else
    _drill_redact_stream
  fi
}

# Emits one structured JSON log line to stderr (component: ver.ver_deploy_drills).
# Passes the redacted message on stdin to python3 -c so sensitive substrings never touch argv.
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
    printf '%s' "$safe_msg" | python3 -c '
import json, sys
ts, level, drill, event, ver, commit = sys.argv[1:7]
msg = sys.stdin.read()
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
' "$ts" "$level" "$drill_name" "$event" "$DRILL_VERSION" "$DRILL_COMMIT" >&2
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
