#!/usr/bin/env bash
# Force-Update 426 / WS 4426 Operational Drill (CR-009, AC-CR009-1, VER-DEPLOY-DRILLS).
#
# Raises min_supported_version via PUT /api/v1/admin/client-version-policies/{platform}
# without rebuilding binaries, verifies:
#   1. Outdated client receives HTTP 426 with JSON `code == HUGO_FORCE_UPDATE_REQUIRED` on
#      protected API routes (polled up to --poll-timeout across 15s policy cache TTL).
#   2. Exempt routes (/healthz, /api/v1/healthz, /api/v1/client/version-policy) stay HTTP 200
#      for outdated clients.
#   3. When --ws-url is provided, sends a real RFC 6455 Upgrade handshake: outdated client must
#      receive HTTP 426 with `code == HUGO_FORCE_UPDATE_REQUIRED` (Hub pre-upgrade gate) OR
#      WebSocket close code 4426 (post-auth/mock gate; note live Hub WS 4426 requires Ed25519
#      device auth — covered in Go tests, tracked in G-059), and upgraded client passes without
#      426/4426.
#   4. Updated client header (>= min_supported_version) receives an allowed non-426 status
#      (200/204 when authenticated, or 401/403 when unauthenticated — never 426, 404, 5xx, 000).
#   5. Original version policy is always restored cleanly (retried 3x; on failure preserves
#      orig-policy.json on disk, logs its path loudly, and exits non-zero), and previously
#      outdated client stops receiving 426 (polled up to --poll-timeout).
#
# Usage:
#   bash scripts/drills/force_update.sh [--api-url <url>] [--ws-url <url>] [--platform web]
#                                       [--outdated-version 0.0.1] [--min-version 9.9.9]
#                                       [--protected-path /api/v1/bots] [--poll-timeout 20]
#                                       [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$SCRIPT_DIR/common.sh"

API_URL="${API_URL:-}"
WS_URL="${WS_URL:-}"
PLATFORM="web"
OUTDATED_VERSION="0.0.1"
MIN_VERSION="9.9.9"
PROTECTED_PATH="/api/v1/bots"
POLL_TIMEOUT="${DRILL_POLL_TIMEOUT:-20}"
POLL_INTERVAL="${DRILL_POLL_INTERVAL:-1}"
ADMIN_TOKEN="${HUGO_ADMIN_TOKEN:-}"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/drills/force_update.sh [options]

Options:
  --api-url <url>             API base URL (required outside --dry-run)
  --ws-url <url>              Optional WebSocket tunnel URL (e.g. ws://host/api/v1/tunnel)
  --platform <name>           Client platform (default: web)
  --outdated-version <ver>    Simulated outdated X-Hugo-Client-Version (default: 0.0.1)
  --min-version <ver>         Temporary min_supported_version to enforce (default: 9.9.9)
  --protected-path <path>     API route expected to return 426 when outdated (default: /api/v1/bots)
  --poll-timeout <sec>        Seconds to poll policy propagation across 15s cache TTL (default: 20)
  --poll-interval <sec>       Seconds between polls (default: 1)
  --dry-run                   Verify OpenAPI contract and emit force-update drill plan
  --json                      Emit machine-readable JSON result on stdout
  -h, --help                  Show this help text

Environment:
  HUGO_ADMIN_TOKEN            Bearer token for PUT /api/v1/admin/client-version-policies/{platform} (never logged)
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --api-url)
      [ $# -ge 2 ] || { echo "error: --api-url requires a value" >&2; exit 2; }
      API_URL="$2"
      shift 2
      ;;
    --api-url=*)
      API_URL="${1#--api-url=}"
      shift
      ;;
    --ws-url)
      [ $# -ge 2 ] || { echo "error: --ws-url requires a value" >&2; exit 2; }
      WS_URL="$2"
      shift 2
      ;;
    --ws-url=*)
      WS_URL="${1#--ws-url=}"
      shift
      ;;
    --platform)
      [ $# -ge 2 ] || { echo "error: --platform requires a value" >&2; exit 2; }
      PLATFORM="$2"
      shift 2
      ;;
    --platform=*)
      PLATFORM="${1#--platform=}"
      shift
      ;;
    --outdated-version)
      [ $# -ge 2 ] || { echo "error: --outdated-version requires a value" >&2; exit 2; }
      OUTDATED_VERSION="$2"
      shift 2
      ;;
    --outdated-version=*)
      OUTDATED_VERSION="${1#--outdated-version=}"
      shift
      ;;
    --min-version)
      [ $# -ge 2 ] || { echo "error: --min-version requires a value" >&2; exit 2; }
      MIN_VERSION="$2"
      shift 2
      ;;
    --min-version=*)
      MIN_VERSION="${1#--min-version=}"
      shift
      ;;
    --protected-path)
      [ $# -ge 2 ] || { echo "error: --protected-path requires a value" >&2; exit 2; }
      PROTECTED_PATH="$2"
      shift 2
      ;;
    --protected-path=*)
      PROTECTED_PATH="${1#--protected-path=}"
      shift
      ;;
    --poll-timeout)
      [ $# -ge 2 ] || { echo "error: --poll-timeout requires a value" >&2; exit 2; }
      POLL_TIMEOUT="$2"
      shift 2
      ;;
    --poll-timeout=*)
      POLL_TIMEOUT="${1#--poll-timeout=}"
      shift
      ;;
    --poll-interval)
      [ $# -ge 2 ] || { echo "error: --poll-interval requires a value" >&2; exit 2; }
      POLL_INTERVAL="$2"
      shift 2
      ;;
    --poll-interval=*)
      POLL_INTERVAL="${1#--poll-interval=}"
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'error: unknown argument %q\n' "$1" >&2
      usage
      exit 2
      ;;
  esac
done

case "$PLATFORM" in
  macos|windows|linux|ios|android|web|hugod) ;;
  *)
    printf 'error: invalid --platform %q\n' "$PLATFORM" >&2
    exit 2
    ;;
esac

if [[ ! "$POLL_TIMEOUT" =~ ^[0-9]+([.][0-9]+)?$ ]] || [[ ! "$POLL_INTERVAL" =~ ^[0-9]+([.][0-9]+)?$ ]]; then
  printf 'error: --poll-timeout (%q) and --poll-interval (%q) must be non-negative numbers\n' \
    "$POLL_TIMEOUT" "$POLL_INTERVAL" >&2
  exit 2
fi

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "force_update" "drill.start" "starting force-update 426 drill platform=${PLATFORM} dry_run=${DRY_RUN}"

if [ "$DRY_RUN" = "1" ]; then
  # Verify OpenAPI contract exposes both policy routes.
  python3 - "$DRILL_REPO_ROOT/api/openapi/hugo.v1.yaml" <<'PY'
import sys
txt = open(sys.argv[1], encoding="utf-8").read()
for route in ("/api/v1/client/version-policy:", "/api/v1/admin/client-version-policies/{platform}:"):
    if route not in txt:
        raise SystemExit(f"OpenAPI spec missing required force-update route: {route}")
PY
  drill_log "info" "force_update" "drill.dry_run" "force-update dry-run validated OpenAPI routes and 426/4426 contract"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$PLATFORM" "$OUTDATED_VERSION" "$MIN_VERSION" "$DRILL_VERSION" <<'PY'
import json, sys
plat, old_v, min_v, cur = sys.argv[1:5]
print(json.dumps({
    "drill": "force_update",
    "platform": plat,
    "outdated_version": old_v,
    "min_version": min_v,
    "version": cur,
    "dry_run": True,
    "ok": True,
    "expected_http_status": 426,
    "expected_error_code": "HUGO_FORCE_UPDATE_REQUIRED",
    "expected_ws_close_code": 4426,
    "exempt_paths": ["/healthz", "/api/v1/healthz", "/api/v1/client/version-policy"],
}, indent=2))
PY
  else
    printf 'force_update drill (dry-run): PASS platform=%s expected_http=426 expected_ws_close=4426\n' "$PLATFORM"
  fi
  exit 0
fi

if [ -z "$API_URL" ]; then
  echo "error: live force-update drill requires --api-url <url> (or pass --dry-run)" >&2
  exit 2
fi

drill_require_cmd curl
work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-force-update.XXXXXX")"
chmod 0700 "$work_dir"
api="${API_URL%/}"
orig_policy_file="$work_dir/orig-policy.json"
policy_modified=0
preserve_orig_policy=0

curl_auth_cfg="$work_dir/auth.cfg"
: > "$curl_auth_cfg"
chmod 0600 "$curl_auth_cfg"
if [ -n "$ADMIN_TOKEN" ]; then
  printf 'header = "Authorization: Bearer %s"\n' "$ADMIN_TOKEN" > "$curl_auth_cfg"
fi

# Safe curl wrapper under `set -e`: returns HTTP status code or "000" on transport failure.
curl_http_code() {
  local code
  code="$(curl -sS --max-time 10 "$@" -w '%{http_code}' 2>/dev/null || echo "000")"
  if [[ ! "$code" =~ ^[0-9]{3}$ ]]; then
    code="000"
  fi
  printf '%s' "$code"
}

is_allowed_non_426_status() {
  case "$1" in
    200|204|401|403) return 0 ;;
    *) return 1 ;;
  esac
}

do_restore_policy() {
  local attempt code=""
  for attempt in 1 2 3; do
    code="$(curl_http_code -K "$curl_auth_cfg" -X PUT \
      -H "Content-Type: application/json" \
      --data-binary "@$orig_policy_file" \
      -o /dev/null \
      "${api}/api/v1/admin/client-version-policies/${PLATFORM}")"
    if [ "$code" = "200" ] || [ "$code" = "204" ]; then
      policy_modified=0
      return 0
    fi
    sleep "$attempt"
  done
  preserve_orig_policy=1
  drill_log "error" "force_update" "restore.failed" \
    "failed to restore client version policy after 3 attempts platform=${PLATFORM} last_http=${code} backup_policy_path=${orig_policy_file}"
  printf 'error: failed to restore client version policy for platform=%s after 3 attempts (last HTTP %s); original policy preserved at %s\n' \
    "$PLATFORM" "$code" "$orig_policy_file" >&2
  return 1
}

cleanup_force_update() {
  local exit_rc=$?
  if [ "$policy_modified" = "1" ] && [ -s "$orig_policy_file" ]; then
    if ! do_restore_policy; then
      [ "$exit_rc" -eq 0 ] && exit_rc=1
    fi
  fi
  if [ "$preserve_orig_policy" = "1" ]; then
    # Remove auth config (holds token), keep orig-policy.json intact for manual recovery.
    rm -f "$curl_auth_cfg"
  else
    rm -rf "$work_dir"
  fi
  exit "$exit_rc"
}
trap cleanup_force_update EXIT

# Pure-stdlib RFC 6455 WebSocket probe used when --ws-url is provided.
# Verifies HTTP 426 with JSON `code == HUGO_FORCE_UPDATE_REQUIRED` (Hub pre-upgrade gate)
# OR WS close frame 4426 (post-auth/mock gate) when outdated; and non-426/non-4426 when upgraded.
probe_ws_version() {
  local ws_url="$1"
  local client_ver="$2"
  local platform="$3"
  local expect_mode="$4" # "blocked" or "allowed"
  python3 - "$ws_url" "$client_ver" "$platform" "$expect_mode" <<'PY'
import base64
import json
import os
import socket
import ssl
import struct
import sys
import urllib.parse

ws_url, client_ver, platform, expect_mode = sys.argv[1:5]
u = urllib.parse.urlparse(ws_url)
if u.scheme not in ("ws", "wss"):
    raise SystemExit(f"unsupported --ws-url scheme {u.scheme!r} (expected ws or wss)")
host = u.hostname or "127.0.0.1"
port = u.port or (443 if u.scheme == "wss" else 80)
path = u.path or "/"
if u.query:
    path = f"{path}?{u.query}"

raw_sock = socket.create_connection((host, port), timeout=10)
sock = raw_sock
if u.scheme == "wss":
    ctx = ssl.create_default_context()
    if os.environ.get("HUGO_DRILL_INSECURE_TLS") == "1":
        ctx.check_hostname = False
        ctx.verify_mode = ssl.CERT_NONE
    sock = ctx.wrap_socket(raw_sock, server_hostname=host)

try:
    ws_key = base64.b64encode(os.urandom(16)).decode("ascii")
    host_hdr = f"{host}:{port}" if u.port else host
    req = (
        f"GET {path} HTTP/1.1\r\n"
        f"Host: {host_hdr}\r\n"
        f"Upgrade: websocket\r\n"
        f"Connection: Upgrade\r\n"
        f"Sec-WebSocket-Key: {ws_key}\r\n"
        f"Sec-WebSocket-Version: 13\r\n"
        f"X-Hugo-Client-Version: {client_ver}\r\n"
        f"X-Hugo-Platform: {platform}\r\n"
        f"\r\n"
    ).encode("ascii")
    sock.sendall(req)

    buf = b""
    while b"\r\n\r\n" not in buf:
        chunk = sock.recv(4096)
        if not chunk:
            break
        buf += chunk
    if b"\r\n\r\n" not in buf:
        raise SystemExit("incomplete HTTP response on WebSocket handshake")
    head, rest = buf.split(b"\r\n\r\n", 1)
    header_lines = head.decode("latin1").split("\r\n")
    parts = header_lines[0].split()
    http_status = int(parts[1]) if len(parts) >= 2 and parts[1].isdigit() else 0
    headers = {}
    for line in header_lines[1:]:
        if ":" in line:
            k, v = line.split(":", 1)
            headers[k.strip().lower()] = v.strip()

    def recv_exact(n: int) -> bytes:
        global rest
        while len(rest) < n:
            chunk = sock.recv(4096)
            if not chunk:
                raise EOFError("unexpected EOF reading WS bytes")
            rest += chunk
        out, rest = rest[:n], rest[n:]
        return out

    result = {"http_status": http_status, "ws_close_code": None, "upgraded": http_status == 101, "error_code": None}

    if http_status == 426:
        # Read HTTP response body and require HUGO_FORCE_UPDATE_REQUIRED so a generic 426
        # (e.g. missing Upgrade header) can never produce a false pass.
        body_bytes = rest
        cl = headers.get("content-length")
        if cl and cl.isdigit():
            need = int(cl)
            while len(body_bytes) < need:
                chunk = sock.recv(4096)
                if not chunk:
                    break
                body_bytes += chunk
            body_bytes = body_bytes[:need]
        else:
            sock.settimeout(1)
            try:
                while True:
                    chunk = sock.recv(4096)
                    if not chunk:
                        break
                    body_bytes += chunk
            except (TimeoutError, socket.timeout):
                pass
        try:
            body_doc = json.loads(body_bytes.decode("utf-8", errors="replace"))
            result["error_code"] = body_doc.get("code")
        except Exception:
            result["error_code"] = None
    elif http_status == 101:
        sock.settimeout(5)
        for _ in range(8):
            try:
                hdr = recv_exact(2)
            except (EOFError, TimeoutError, socket.timeout):
                break
            opcode = hdr[0] & 0x0F
            masked = (hdr[1] & 0x80) != 0
            length = hdr[1] & 0x7F
            if length == 126:
                length = struct.unpack("!H", recv_exact(2))[0]
            elif length == 127:
                length = struct.unpack("!Q", recv_exact(8))[0]
            mask_key = recv_exact(4) if masked else b""
            payload = recv_exact(length) if length else b""
            if masked and payload:
                payload = bytes(b ^ mask_key[i % 4] for i, b in enumerate(payload))
            if opcode == 0x8:
                if len(payload) >= 2:
                    result["ws_close_code"] = struct.unpack("!H", payload[:2])[0]
                break
            if opcode in (0x1, 0x2) and expect_mode == "allowed":
                break

    if expect_mode == "blocked":
        ok_http = result["http_status"] == 426 and result["error_code"] == "HUGO_FORCE_UPDATE_REQUIRED"
        ok_ws = result["ws_close_code"] == 4426
        if not (ok_http or ok_ws):
            raise SystemExit(
                f"expected WS outdated rejection (HTTP 426 + HUGO_FORCE_UPDATE_REQUIRED or WS close 4426), got {result!r}"
            )
    elif expect_mode == "allowed":
        if result["http_status"] == 426 or result["ws_close_code"] == 4426 or result["http_status"] == 0 or result["http_status"] >= 500:
            raise SystemExit(
                f"expected WS upgraded client to pass version gate (non-426, non-4426, <500), got {result!r}"
            )
    print(json.dumps(result))
finally:
    sock.close()
PY
}

# Step 1: Snapshot existing policy.
snap_code="$(curl_http_code -o "$work_dir/snap.json" \
  "${api}/api/v1/client/version-policy?platform=${PLATFORM}")"
if [ "$snap_code" != "200" ]; then
  printf 'error: GET /api/v1/client/version-policy?platform=%s returned HTTP %s\n' "$PLATFORM" "$snap_code" >&2
  exit 1
fi

python3 - "$work_dir/snap.json" "$orig_policy_file" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
restore_doc = {
    "min_supported_version": doc.get("min_supported_version") or "0.1.0",
    "recommended_version": doc.get("recommended_version") or doc.get("min_supported_version") or "0.1.0",
    "force_update": bool(doc.get("force_update", False)),
    "update_url": doc.get("update_url") or "https://hugo.localtest.me/",
    "message": doc.get("message") or "",
}
if doc.get("release_notes_url"):
    restore_doc["release_notes_url"] = doc["release_notes_url"]
with open(sys.argv[2], "w", encoding="utf-8") as fh:
    json.dump(restore_doc, fh)
PY

# Step 2: Raise min_supported_version without rebuilding binaries.
raise_body="$work_dir/raise.json"
python3 - "$MIN_VERSION" "$work_dir/snap.json" "$raise_body" <<'PY'
import json, sys
min_v, snap_path, out_path = sys.argv[1:4]
snap = json.load(open(snap_path, encoding="utf-8"))
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump({
        "min_supported_version": min_v,
        "recommended_version": min_v,
        "force_update": True,
        "update_url": snap.get("update_url") or "https://hugo.localtest.me/",
        "message": "Force-update drill active",
    }, fh)
PY

put_code="$(curl_http_code -K "$curl_auth_cfg" -X PUT \
  -H "Content-Type: application/json" \
  --data-binary "@$raise_body" \
  -o "$work_dir/put.resp" \
  "${api}/api/v1/admin/client-version-policies/${PLATFORM}")"
if [ "$put_code" != "200" ] && [ "$put_code" != "204" ]; then
  printf 'error: PUT /api/v1/admin/client-version-policies/%s returned HTTP %s\n' "$PLATFORM" "$put_code" >&2
  exit 1
fi
policy_modified=1

# Step 3: Poll protected route until outdated client receives HTTP 426 + HUGO_FORCE_UPDATE_REQUIRED
# (handles multi-replica 15s policy cache TTL + Bus fan-out).
outdated_code="000"
deadline="$(python3 -c 'import sys, time; print(time.monotonic() + float(sys.argv[1]))' "$POLL_TIMEOUT")"
while :; do
  outdated_code="$(curl_http_code -K "$curl_auth_cfg" \
    -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
    -H "X-Hugo-Platform: ${PLATFORM}" \
    -o "$work_dir/outdated.resp" \
    "${api}${PROTECTED_PATH}")"
  if python3 - "$outdated_code" "$work_dir/outdated.resp" <<'PY' 2>"$work_dir/outdated.err"
import json, sys
code, body_path = sys.argv[1:3]
if code != "426":
    raise SystemExit(f"expected HTTP 426 for outdated client, got {code}")
doc = json.load(open(body_path, encoding="utf-8"))
if doc.get("code") != "HUGO_FORCE_UPDATE_REQUIRED":
    raise SystemExit(f"expected code HUGO_FORCE_UPDATE_REQUIRED, got {doc.get('code')!r}")
PY
  then
    break
  fi
  if python3 -c 'import sys, time; sys.exit(0 if time.monotonic() >= float(sys.argv[1]) else 1)' "$deadline"; then
    printf 'error: outdated client did not receive HTTP 426 HUGO_FORCE_UPDATE_REQUIRED within %ss (%s)\n' \
      "$POLL_TIMEOUT" "$(cat "$work_dir/outdated.err" 2>/dev/null || true)" >&2
    exit 1
  fi
  sleep "$POLL_INTERVAL"
done

# Step 3b: When --ws-url is provided, verify outdated WS gets 426/4426 and upgraded WS passes.
ws_checked="false"
ws_outdated_json="null"
ws_updated_json="null"
if [ -n "$WS_URL" ]; then
  ws_deadline="$(python3 -c 'import sys, time; print(time.monotonic() + float(sys.argv[1]))' "$POLL_TIMEOUT")"
  while :; do
    if ws_outdated_json="$(probe_ws_version "$WS_URL" "$OUTDATED_VERSION" "$PLATFORM" "blocked" 2>"$work_dir/ws.err")"; then
      break
    fi
    if python3 -c 'import sys, time; sys.exit(0 if time.monotonic() >= float(sys.argv[1]) else 1)' "$ws_deadline"; then
      printf 'error: WS outdated probe failed within %ss: %s\n' \
        "$POLL_TIMEOUT" "$(cat "$work_dir/ws.err" 2>/dev/null || true)" >&2
      exit 1
    fi
    sleep "$POLL_INTERVAL"
  done
  ws_updated_json="$(probe_ws_version "$WS_URL" "$MIN_VERSION" "$PLATFORM" "allowed")"
  ws_checked="true"
fi

# Step 4: Exempt routes (/healthz, /api/v1/healthz, /api/v1/client/version-policy) stay 200 for outdated clients.
healthz_code="$(curl_http_code \
  -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null "${api}/healthz")"
api_healthz_code="$(curl_http_code \
  -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null "${api}/api/v1/healthz")"
policy_code="$(curl_http_code \
  -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null "${api}/api/v1/client/version-policy?platform=${PLATFORM}")"
if [ "$healthz_code" != "200" ] || [ "$api_healthz_code" != "200" ] || [ "$policy_code" != "200" ]; then
  printf 'error: exempt routes failed for outdated client (/healthz=%s, /api/v1/healthz=%s, /api/v1/client/version-policy=%s)\n' \
    "$healthz_code" "$api_healthz_code" "$policy_code" >&2
  exit 1
fi

# Step 5: Updated client header passes version gate (200/204 authenticated, or 401/403 unauthenticated;
# rejects 426, 404, 5xx, and transport failure 000).
updated_code="$(curl_http_code -K "$curl_auth_cfg" \
  -H "X-Hugo-Client-Version: ${MIN_VERSION}" \
  -H "X-Hugo-Platform: ${PLATFORM}" \
  -o /dev/null \
  "${api}${PROTECTED_PATH}")"
if ! is_allowed_non_426_status "$updated_code"; then
  printf 'error: upgraded client (%s) expected HTTP 200/204/401/403 on %s, got HTTP %s\n' \
    "$MIN_VERSION" "$PROTECTED_PATH" "$updated_code" >&2
  exit 1
fi

# Step 6: Restore original policy with retries and poll until outdated client passes version gate.
do_restore_policy

post_restore_code="000"
deadline="$(python3 -c 'import sys, time; print(time.monotonic() + float(sys.argv[1]))' "$POLL_TIMEOUT")"
while :; do
  post_restore_code="$(curl_http_code -K "$curl_auth_cfg" \
    -H "X-Hugo-Client-Version: ${OUTDATED_VERSION}" \
    -H "X-Hugo-Platform: ${PLATFORM}" \
    -o /dev/null \
    "${api}${PROTECTED_PATH}")"
  if is_allowed_non_426_status "$post_restore_code"; then
    break
  fi
  if python3 -c 'import sys, time; sys.exit(0 if time.monotonic() >= float(sys.argv[1]) else 1)' "$deadline"; then
    printf 'error: outdated client expected HTTP 200/204/401/403 after policy restore on %s within %ss, last HTTP %s\n' \
      "$PROTECTED_PATH" "$POLL_TIMEOUT" "$post_restore_code" >&2
    exit 1
  fi
  sleep "$POLL_INTERVAL"
done

drill_log "info" "force_update" "drill.pass" \
  "force-update 426 gate verified and restored cleanly platform=${PLATFORM} ws_checked=${ws_checked}"

if [ "$JSON_OUT" = "1" ]; then
  python3 - "$PLATFORM" "$OUTDATED_VERSION" "$MIN_VERSION" "$outdated_code" "$healthz_code" "$api_healthz_code" "$policy_code" "$updated_code" "$post_restore_code" "$ws_checked" "$ws_outdated_json" "$ws_updated_json" "$DRILL_VERSION" <<'PY'
import json, sys
plat, old_v, min_v, c_out, c_hz, c_ahz, c_pol, c_upd, c_post, ws_chk, ws_old, ws_upd, ver = sys.argv[1:14]
out = {
    "drill": "force_update",
    "platform": plat,
    "outdated_version": old_v,
    "min_version": min_v,
    "version": ver,
    "dry_run": False,
    "ok": True,
    "outdated_http_status": int(c_out),
    "exempt_healthz_status": int(c_hz),
    "exempt_api_healthz_status": int(c_ahz),
    "exempt_policy_status": int(c_pol),
    "updated_http_status": int(c_upd),
    "post_restore_http_status": int(c_post),
    "ws_checked": ws_chk == "true",
}
if ws_chk == "true":
    out["ws_outdated"] = json.loads(ws_old)
    out["ws_updated"] = json.loads(ws_upd)
print(json.dumps(out, indent=2))
PY
else
  printf 'force_update drill: PASS platform=%s outdated=426 exempt=200 updated=%s restored=%s ws_checked=%s\n' \
    "$PLATFORM" "$updated_code" "$post_restore_code" "$ws_checked"
fi
