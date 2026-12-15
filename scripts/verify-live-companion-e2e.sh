#!/usr/bin/env bash
# Stored 0- LIVE E2E Companion Validation Suite (CR-039).
# Provisions or reuses an individual account with HuGo Inference + AUTO routing,
# enrolls and connects a real local `hugod` companion daemon on this VM, runs
# Playwright UI + prompt-identity + two realistic Muse/Grok-Bot tasks, verifies
# persisted history, billing/metering, and companion logs, and writes
# structured evidence + summary.json.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

MODE="live"
HUGO_BASE_URL="${HUGO_BASE_URL:-https://hugoai.smldev.net}"
HUGO_ENV="${HUGO_ENV:-dev}"
HUGO_GCP_PROJECT="${HUGO_GCP_PROJECT:-${GCP_PROJECT_ID:-hugo-517401}}"
HUGO_E2E_ARTIFACTS_DIR="${HUGO_E2E_ARTIFACTS_DIR:-artifacts/live-companion-e2e}"
HUGO_ADMIN_EMAIL="${HUGO_ADMIN_EMAIL:-admin}"
HUGO_ADMIN_PASSWORD="${HUGO_ADMIN_PASSWORD:-${HUGO_BOOTSTRAP_ADMIN_PASSWORD:-}}"
HUGO_ADMIN_TOKEN="${HUGO_ADMIN_TOKEN:-}"
HUGO_E2E_USER_EMAIL="${HUGO_E2E_USER_EMAIL:-live-companion-e2e@hugoai.smldev.net}"
HUGO_E2E_USER_PASSWORD="${HUGO_E2E_USER_PASSWORD:-}"
HUGO_E2E_USER_TOKEN="${HUGO_E2E_USER_TOKEN:-}"
HUGO_SIGNUP_SECRET="${HUGO_SIGNUP_SECRET:-}"
HUGO_SESSION_SIGNING_KEY="${HUGO_SESSION_SIGNING_KEY:-${SESSION_SIGNING_KEY:-}}"
HUGO_BILLING_WEBHOOK_SECRET="${HUGO_BILLING_WEBHOOK_SECRET:-${BILLING_WEBHOOK_SECRET:-}}"
HUGO_E2E_BOT_NAME="${HUGO_E2E_BOT_NAME:-Muse Companion Validator}"
HUGO_E2E_COMPANION_NAME="${HUGO_E2E_COMPANION_NAME:-Live VM Companion}"
HUGO_HUGOD_BIN="${HUGO_HUGOD_BIN:-}"
HUGO_CLI_BIN="${HUGO_CLI_BIN:-}"
HUGO_VERIFY_GCP_LOGS="${HUGO_VERIFY_GCP_LOGS:-}"
HUGO_E2E_KEEP_COMPANION="${HUGO_E2E_KEEP_COMPANION:-0}"
HUGO_E2E_CONNECT_TIMEOUT_SEC="${HUGO_E2E_CONNECT_TIMEOUT_SEC:-60}"

usage() {
  cat <<'EOF'
Usage: scripts/verify-live-companion-e2e.sh [--help] [--dry-run] [--self-test]

Runs the stored 0- LIVE E2E validation suite against a live HuGo deployment
(default: HUGO_BASE_URL=https://hugoai.smldev.net) or offline self-test mode.

Modes:
  (default)     Run full 5-stage live companion E2E test with real hugod + Playwright.
  --dry-run     Validate prerequisites, keygen, workspace fixture, and print stages without remote calls.
  --self-test   Run end-to-end offline validation against an ephemeral local mock API server.
  --help        Show this help text.

Environment variables:
  HUGO_BASE_URL                  Target HuGo base URL (default: https://hugoai.smldev.net)
  HUGO_GCP_PROJECT               GCP project for Secret Manager & Cloud Logging when GCP_SA is set (default: hugo-517401)
  HUGO_E2E_ARTIFACTS_DIR         Output directory for summary.json, companion.log, screenshots
                                 (default: artifacts/live-companion-e2e)
  HUGO_ADMIN_EMAIL               Platform Admin login identifier (default: admin)
  HUGO_ADMIN_PASSWORD            Platform Admin password (auto-fetched from GSM when GCP_SA is set)
  HUGO_ADMIN_TOKEN               Optional pre-minted Platform Admin bearer token
  HUGO_E2E_USER_EMAIL            Individual test account email (default: live-companion-e2e@hugoai.smldev.net)
  HUGO_E2E_USER_PASSWORD         Individual test account password (auto-generated when needed)
  HUGO_E2E_USER_TOKEN            Optional pre-minted individual user bearer token
  HUGO_SIGNUP_SECRET             Optional signup secret for POST /api/v1/auth/signup (auto-checked in GSM when GCP_SA is set)
  HUGO_E2E_BOT_NAME              Companion bot display name (default: Muse Companion Validator)
  HUGO_E2E_COMPANION_NAME        Companion device name (default: Live VM Companion)
  HUGO_HUGOD_BIN                 Optional prebuilt hugod binary path (defaults to bin/hugod or stamped go build ./cmd/hugod)
  HUGO_CLI_BIN                   Optional prebuilt hugo CLI binary path (used for dev token fallback when signup secret is unset)
  HUGO_VERIFY_GCP_LOGS           Set to 1 to run GCP Cloud Logging clean-log sweep (defaults to 1 when GCP_SA is set in live mode, else 0)
  HUGO_E2E_KEEP_COMPANION        Set to 1 to skip revoking the test companion device on teardown
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --help|-h)
      usage
      exit 0
      ;;
    --dry-run)
      MODE="dry-run"
      ;;
    --self-test)
      MODE="self-test"
      ;;
    *)
      echo "verify-live-companion-e2e: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
  shift
done

HUGO_BASE_URL="${HUGO_BASE_URL%/}"
case "$HUGO_E2E_ARTIFACTS_DIR" in
  /*) ARTIFACTS_DIR="$HUGO_E2E_ARTIFACTS_DIR" ;;
  *)  ARTIFACTS_DIR="$ROOT_DIR/$HUGO_E2E_ARTIFACTS_DIR" ;;
esac

mkdir -p "$ARTIFACTS_DIR"
TMP_WORK="$(mktemp -d "${TMPDIR:-/tmp}/hugo-live-companion-e2e.XXXXXX")"
COMPANION_PID=""
MOCK_PID=""
COMPANION_DEVICE_ID=""
USER_TOKEN="$HUGO_E2E_USER_TOKEN"
ADMIN_TOKEN="$HUGO_ADMIN_TOKEN"

cleanup() {
  local rc=$?
  if [ -n "$COMPANION_PID" ] && kill -0 "$COMPANION_PID" 2>/dev/null; then
    kill -TERM "$COMPANION_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5; do
      kill -0 "$COMPANION_PID" 2>/dev/null || break
      sleep 0.5
    done
    kill -KILL "$COMPANION_PID" 2>/dev/null || true
    wait "$COMPANION_PID" 2>/dev/null || true
  fi
  if [ -n "$MOCK_PID" ] && kill -0 "$MOCK_PID" 2>/dev/null; then
    kill -TERM "$MOCK_PID" 2>/dev/null || true
    wait "$MOCK_PID" 2>/dev/null || true
  fi
  if [ "$MODE" = "live" ] && [ "$HUGO_E2E_KEEP_COMPANION" != "1" ] && [ -n "$COMPANION_DEVICE_ID" ] && [ -n "$USER_TOKEN" ]; then
    curl -sS -m 10 -X POST \
      -H "Authorization: Bearer ${USER_TOKEN}" \
      "${HUGO_BASE_URL}/api/v1/devices/${COMPANION_DEVICE_ID}/revoke" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_WORK"
  exit "$rc"
}
trap cleanup EXIT INT TERM

log() {
  printf '[live-companion-e2e] %s\n' "$*"
}

resolve_version() {
  if [ -x "$ROOT_DIR/scripts/buildinfo.sh" ]; then
    bash "$ROOT_DIR/scripts/buildinfo.sh" --version 2>/dev/null || cat "$ROOT_DIR/VERSION" 2>/dev/null || echo "0.0.0.0.dev"
  elif [ -f "$ROOT_DIR/VERSION" ]; then
    tr -d '[:space:]' < "$ROOT_DIR/VERSION"
  else
    echo "0.0.0.0.dev"
  fi
}

generate_ed25519_keypair() {
  local priv_pem="$1"
  local pub_b64_file="$2"
  if command -v openssl >/dev/null 2>&1; then
    openssl genpkey -algorithm ED25519 -out "$priv_pem" 2>/dev/null
    chmod 600 "$priv_pem"
    # RFC 8410 Ed25519 SubjectPublicKeyInfo DER is 44 bytes; trailing 32 bytes are raw public key.
    openssl pkey -in "$priv_pem" -pubout -outform DER 2>/dev/null | tail -c 32 | base64 | tr -d '\r\n' > "$pub_b64_file"
  else
    # Pure-Go fallback using crypto/ed25519.
    cat > "$TMP_WORK/keygen.go" <<'GOEOF'
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"os"
)

func main() {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		panic(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(os.Args[1], pemBytes, 0o600); err != nil {
		panic(err)
	}
	if err := os.WriteFile(os.Args[2], []byte(base64.StdEncoding.EncodeToString(pub)), 0o600); err != nil {
		panic(err)
	}
}
GOEOF
    go run "$TMP_WORK/keygen.go" "$priv_pem" "$pub_b64_file"
  fi
}

seed_companion_workspace() {
  local ws_dir="$1"
  mkdir -p "$ws_dir"
  cat > "$ws_dir/README.md" <<'EOF'
# Companion Validation Sandbox

Workspace fixture generated by `scripts/verify-live-companion-e2e.sh` (CR-039)
for live companion task execution and deterministic output verification.
EOF
  cat > "$ws_dir/service-config.yaml" <<'EOF'
service: hugo-companion-service
region: us-central1
slo_availability_pct: 99.95
max_concurrent_tasks: 12
routing_mode: auto
EOF
  cat > "$ws_dir/metrics.json" <<'EOF'
{
  "window_requests": 1200,
  "failed_requests": 3,
  "stage_latency_ms": {
    "parse": 145,
    "inference": 280,
    "persist": 75
  }
}
EOF
}

pick_free_port() {
  python3 - <<'PYEOF'
import socket
s = socket.socket()
s.bind(('127.0.0.1', 0))
print(s.getsockname()[1])
s.close()
PYEOF
}

api_login_token() {
  local base_url="$1"
  local identifier="$2"
  local password="$3"
  local prefer_kind="${4:-}"
  python3 - "$base_url" "$identifier" "$password" "$prefer_kind" <<'PYEOF'
import json, sys, urllib.request, urllib.error

base_url, identifier, password, prefer_kind = sys.argv[1:5]
def post_json(url, payload):
    data = json.dumps(payload).encode("utf-8")
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json"}, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return resp.status, json.loads(resp.read().decode("utf-8") or "{}")
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", errors="replace")
        try:
            body = json.loads(raw) if raw else {}
        except Exception:
            body = {"raw": raw}
        return e.code, body

status, body = post_json(f"{base_url}/api/v1/auth/password/login", {
    "identifier": identifier,
    "password": password,
})
if status in (200, 201) and body.get("access_token"):
    print(body["access_token"])
    sys.exit(0)
if status == 202 and body.get("accounts"):
    accounts = body["accounts"]
    chooser_ticket = body.get("chooser_ticket") or ""
    chosen = None
    if prefer_kind:
        for a in accounts:
            if str(a.get("kind", "")).lower() == prefer_kind.lower():
                chosen = a
                break
    if chosen is None:
        chosen = accounts[0]
    acct_id = chosen.get("account_id") or chosen.get("id")
    if chooser_ticket and acct_id:
        status2, body2 = post_json(f"{base_url}/api/v1/auth/choose-account", {
            "chooser_ticket": chooser_ticket,
            "account_id": acct_id,
        })
        if status2 in (200, 201) and body2.get("access_token"):
            print(body2["access_token"])
            sys.exit(0)
sys.exit(1)
PYEOF
}

gcp_gsm_read_secret() {
  local secret_id="$1"
  if [ -n "${GCP_SA:-}" ]; then
    python3 - "$HUGO_GCP_PROJECT" "$secret_id" <<'PYEOF'
import base64, json, os, subprocess, sys, tempfile, time, urllib.request, urllib.error

project, secret_id = sys.argv[1:3]
sa_raw = os.environ.get("GCP_SA", "").strip()
if not sa_raw:
    sys.exit(1)
if os.path.isfile(sa_raw):
    with open(sa_raw, "r", encoding="utf-8") as fh:
        sa = json.load(fh)
else:
    try:
        sa = json.loads(sa_raw)
    except Exception:
        sa = json.loads(base64.b64decode(sa_raw).decode("utf-8"))

if not project:
    project = str(sa.get("project_id") or "").strip()
if not project:
    sys.exit(1)

def b64u(b: bytes) -> str:
    return base64.urlsafe_b64encode(b).rstrip(b"=").decode("ascii")

now = int(time.time())
tok_uri = sa.get("token_uri", "https://oauth2.googleapis.com/token")
hdr = b64u(json.dumps({"alg": "RS256", "typ": "JWT"}).encode("utf-8"))
clm = b64u(json.dumps({
    "iss": sa["client_email"],
    "scope": "https://www.googleapis.com/auth/cloud-platform",
    "aud": tok_uri,
    "iat": now,
    "exp": now + 3600,
}).encode("utf-8"))
signing_input = f"{hdr}.{clm}".encode("ascii")

with tempfile.NamedTemporaryFile("w", delete=False) as kf:
    kf.write(sa["private_key"])
    key_path = kf.name
try:
    os.chmod(key_path, 0o600)
    sig = subprocess.check_output(
        ["openssl", "dgst", "-sha256", "-sign", key_path],
        input=signing_input,
        stderr=subprocess.DEVNULL,
    )
finally:
    try:
        os.unlink(key_path)
    except OSError:
        pass

assertion = signing_input.decode("ascii") + "." + b64u(sig)
tok_req = urllib.request.Request(
    tok_uri,
    data=f"grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer&assertion={assertion}".encode("utf-8"),
    headers={"Content-Type": "application/x-www-form-urlencoded"},
    method="POST",
)
try:
    with urllib.request.urlopen(tok_req, timeout=20) as resp:
        access_token = json.loads(resp.read().decode("utf-8"))["access_token"]
    url = f"https://secretmanager.googleapis.com/v1/projects/{project}/secrets/{secret_id}/versions/latest:access"
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {access_token}"})
    with urllib.request.urlopen(req, timeout=20) as resp:
        body = json.loads(resp.read().decode("utf-8"))
        val = base64.b64decode(body["payload"]["data"]).decode("utf-8").strip()
        if not val:
            sys.exit(1)
        sys.stdout.write(val)
except Exception:
    sys.exit(1)
PYEOF
    return $?
  fi

  if command -v gcloud >/dev/null 2>&1 && [ -n "${HUGO_GCP_PROJECT:-}" ]; then
    local val=""
    val="$(gcloud secrets versions access latest --secret="$secret_id" --project="$HUGO_GCP_PROJECT" 2>/dev/null | tr -d '\r\n' || true)"
    if [ -n "$val" ]; then
      printf '%s' "$val"
      return 0
    fi
  fi

  if [ "${HUGO_CLOUDBUILD:-0}" = "1" ] && [ -n "${HUGO_GCP_PROJECT:-}" ]; then
    python3 - "$HUGO_GCP_PROJECT" "$secret_id" <<'PYEOF'
import base64, json, sys, urllib.request
project, secret_id = sys.argv[1:3]
try:
    mreq = urllib.request.Request(
        "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token",
        headers={"Metadata-Flavor": "Google"},
    )
    with urllib.request.urlopen(mreq, timeout=5) as resp:
        tok = json.loads(resp.read().decode("utf-8"))["access_token"]
    url = f"https://secretmanager.googleapis.com/v1/projects/{project}/secrets/{secret_id}/versions/latest:access"
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {tok}"})
    with urllib.request.urlopen(req, timeout=20) as resp:
        body = json.loads(resp.read().decode("utf-8"))
        val = base64.b64decode(body["payload"]["data"]).decode("utf-8").strip()
        if not val:
            sys.exit(1)
        sys.stdout.write(val)
except Exception:
    sys.exit(1)
PYEOF
    return $?
  fi

  return 1
}

gcp_verify_clean_logs() {
  local since_iso="$1"
  local out_file="$2"
  local since_seconds
  since_seconds="$(python3 - "$since_iso" <<'PYEOF'
import datetime as dt, sys
raw = sys.argv[1].strip()
try:
    t0 = dt.datetime.fromisoformat(raw.replace("Z", "+00:00"))
    elapsed = int((dt.datetime.now(dt.timezone.utc) - t0).total_seconds()) + 2
    print(max(15, min(900, elapsed)))
except Exception:
    print(300)
PYEOF
)"

  if [ -z "${GCP_SA:-}" ] && command -v gcloud >/dev/null 2>&1; then
    local active_acct=""
    active_acct="$(gcloud auth list --filter=status:ACTIVE --format='value(account)' 2>/dev/null | head -n1 || true)"
    if [ -n "$active_acct" ]; then
      python3 "$ROOT_DIR/scripts/stack/clean_logs_check.py" \
        --env="$HUGO_ENV" \
        --project="$HUGO_GCP_PROJECT" \
        --since-seconds="$since_seconds" >"$out_file" 2>&1
      return $?
    fi
  fi

  python3 - "$ROOT_DIR" "$HUGO_GCP_PROJECT" "$since_iso" >"$out_file" 2>&1 <<'PYEOF'
import base64, importlib.util, json, os, subprocess, sys, tempfile, time, urllib.request, urllib.error

root_dir, project, since_iso = sys.argv[1:4]
spec = importlib.util.spec_from_file_location(
    "clean_logs_check",
    os.path.join(root_dir, "scripts", "stack", "clean_logs_check.py"),
)
mod = importlib.util.module_from_spec(spec)
sys.modules["clean_logs_check"] = mod
spec.loader.exec_module(mod)

sa_raw = (os.environ.get("GCP_SA") or "").strip()
if not sa_raw:
    for env_key in ("GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE"):
        cand = (os.environ.get(env_key) or "").strip()
        if cand and os.path.isfile(cand):
            sa_raw = cand
            break

access_token = ""
if sa_raw:
    if os.path.isfile(sa_raw):
        sa = json.load(open(sa_raw, "r", encoding="utf-8"))
    elif sa_raw.startswith("{"):
        sa = json.loads(sa_raw)
    else:
        sa = json.loads(base64.b64decode(sa_raw).decode("utf-8"))
    if not project:
        project = str(sa.get("project_id") or "").strip()

    def b64u(b: bytes) -> str:
        return base64.urlsafe_b64encode(b).rstrip(b"=").decode("ascii")

    now = int(time.time())
    tok_uri = sa.get("token_uri", "https://oauth2.googleapis.com/token")
    hdr = b64u(json.dumps({"alg": "RS256", "typ": "JWT"}).encode("utf-8"))
    clm = b64u(json.dumps({
        "iss": sa["client_email"],
        "scope": "https://www.googleapis.com/auth/cloud-platform",
        "aud": tok_uri,
        "iat": now,
        "exp": now + 3600,
    }).encode("utf-8"))
    signing_input = f"{hdr}.{clm}".encode("ascii")

    with tempfile.NamedTemporaryFile("w", delete=False) as kf:
        kf.write(sa["private_key"])
        key_path = kf.name
    try:
        os.chmod(key_path, 0o600)
        sig = subprocess.check_output(
            ["openssl", "dgst", "-sha256", "-sign", key_path],
            input=signing_input,
            stderr=subprocess.DEVNULL,
        )
    finally:
        try:
            os.unlink(key_path)
        except OSError:
            pass

    tok_req = urllib.request.Request(
        tok_uri,
        data=f"grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer&assertion={signing_input.decode('ascii')}.{b64u(sig)}".encode("utf-8"),
        headers={"Content-Type": "application/x-www-form-urlencoded"},
        method="POST",
    )
    with urllib.request.urlopen(tok_req, timeout=20) as resp:
        access_token = json.loads(resp.read().decode("utf-8"))["access_token"]
else:
    try:
        mreq = urllib.request.Request(
            "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token",
            headers={"Metadata-Flavor": "Google"},
        )
        with urllib.request.urlopen(mreq, timeout=5) as mresp:
            access_token = str(json.loads(mresp.read().decode("utf-8")).get("access_token") or "")
    except Exception:
        access_token = ""

if not access_token:
    print("gcp_verify_clean_logs: neither authenticated gcloud, GCP_SA, nor GCE metadata token available")
    sys.exit(1)

filter_expr = mod.build_gcp_logging_filter(since_iso)
payload = {
    "resourceNames": [f"projects/{project}"],
    "filter": filter_expr,
    "orderBy": "timestamp desc",
    "pageSize": 500,
}
req = urllib.request.Request(
    "https://logging.googleapis.com/v2/entries:list",
    data=json.dumps(payload).encode("utf-8"),
    headers={
        "Authorization": f"Bearer {access_token}",
        "Content-Type": "application/json",
    },
    method="POST",
)
with urllib.request.urlopen(req, timeout=30) as resp:
    body = json.loads(resp.read().decode("utf-8") or "{}")

entries = body.get("entries") or []
problems = []
scanned = 0
for entry in entries:
    if not isinstance(entry, dict) or not mod.keep_cloud_entry(entry):
        continue
    scanned += 1
    severity, _ = mod.classify_mapping_severity(entry)
    if not severity:
        continue
    json_payload = entry.get("jsonPayload")
    text_payload = str(entry.get("textPayload", "")).strip()
    if not isinstance(json_payload, dict) and text_payload:
        structured_sev, structured_explicit = mod._classify_structured_text_line(text_payload)
        if structured_explicit and not structured_sev:
            continue
    src = mod._cloud_entry_source(entry)
    msg = ""
    if isinstance(json_payload, dict):
        msg = str(json_payload.get("msg") or json_payload.get("message") or json_payload.get("error") or json.dumps(json_payload))[:240]
    else:
        msg = text_payload[:240]
    problems.append({
        "timestamp": entry.get("timestamp"),
        "severity": severity,
        "source": src,
        "message": mod.sanitize_report_error(msg) if hasattr(mod, "sanitize_report_error") else msg,
    })

print(f"GCP Cloud Logging clean-log sweep: project={project} since={since_iso} raw_entries={len(entries)} scanned={scanned} problems={len(problems)}")
for p in problems[:25]:
    print(f"  [{p['severity']}] {p['timestamp']} {p['source']}: {p['message']}")
sys.exit(0 if len(problems) == 0 else 1)
PYEOF
}

resolve_hugo_cli_bin() {
  if [ -n "$HUGO_CLI_BIN" ] && [ -x "$HUGO_CLI_BIN" ]; then
    printf '%s' "$HUGO_CLI_BIN"
    return 0
  fi
  if [ -x "$ROOT_DIR/bin/hugo" ]; then
    printf '%s' "$ROOT_DIR/bin/hugo"
    return 0
  fi
  local built="$TMP_WORK/bin/hugo"
  mkdir -p "$TMP_WORK/bin"
  local ldflags
  ldflags="$(bash "$ROOT_DIR/scripts/buildinfo.sh" --ldflags 2>/dev/null || true)"
  if [ -n "$ldflags" ]; then
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $ldflags" -o "$built" ./cmd/hugo
  else
    CGO_ENABLED=0 go build -trimpath -o "$built" ./cmd/hugo
  fi
  printf '%s' "$built"
}

provision_individual_account() {
  local base_url="$1"
  local hugo_cli="${2:-}"
  HUGO_E2E_ADMIN_TOKEN="$ADMIN_TOKEN" \
  HUGO_E2E_USER_PASSWORD_ENV="$HUGO_E2E_USER_PASSWORD" \
  HUGO_E2E_SIGNUP_SECRET_ENV="$HUGO_SIGNUP_SECRET" \
  HUGO_E2E_USER_TOKEN_ENV="$USER_TOKEN" \
  HUGO_E2E_SESSION_SIGNING_KEY_ENV="$HUGO_SESSION_SIGNING_KEY" \
  HUGO_E2E_BILLING_WEBHOOK_SECRET_ENV="$HUGO_BILLING_WEBHOOK_SECRET" \
  python3 - "$base_url" "$HUGO_E2E_USER_EMAIL" "$hugo_cli" \
    "$HUGO_ENV" "$ARTIFACTS_DIR/account.json" <<'PYEOF'
import hashlib, hmac, json, os, secrets, subprocess, sys, time, urllib.parse, urllib.request, urllib.error

base_url, user_email, hugo_cli, hugo_env, out_path = sys.argv[1:6]
admin_token = os.environ.get("HUGO_E2E_ADMIN_TOKEN", "")
user_pw = os.environ.get("HUGO_E2E_USER_PASSWORD_ENV", "")
signup_secret = os.environ.get("HUGO_E2E_SIGNUP_SECRET_ENV", "")
existing_user_token = os.environ.get("HUGO_E2E_USER_TOKEN_ENV", "")
session_signing_key = os.environ.get("HUGO_E2E_SESSION_SIGNING_KEY_ENV", "")
billing_webhook_secret = os.environ.get("HUGO_E2E_BILLING_WEBHOOK_SECRET_ENV", "")

def req_json(method, path, token="", payload=None, extra_headers=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if extra_headers:
        headers.update(extra_headers)
    data = json.dumps(payload).encode("utf-8") if payload is not None else None
    req = urllib.request.Request(f"{base_url}{path}", data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=25) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            return resp.status, (json.loads(raw) if raw.strip() else {})
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", errors="replace")
        try:
            body = json.loads(raw) if raw.strip() else {}
        except Exception:
            body = {"raw": raw}
        return e.code, body

user_token = existing_user_token
auth_method = "provided_token" if user_token else ""

# 1. Try existing individual user password login first (idempotent reuse).
if not user_token and user_pw:
    st, body = req_json("POST", "/api/v1/auth/password/login", payload={"identifier": user_email, "password": user_pw})
    if st in (200, 201) and body.get("access_token"):
        user_token = body["access_token"]
        auth_method = "password_login"
    elif st == 202 and body.get("accounts"):
        chooser_ticket = body.get("chooser_ticket") or ""
        personal = next(
            (a for a in body["accounts"] if str(a.get("kind", "")).lower() == "personal"),
            body["accounts"][0],
        )
        acct_choice = personal.get("account_id") or personal.get("id")
        if chooser_ticket and acct_choice:
            st2, body2 = req_json("POST", "/api/v1/auth/choose-account", payload={
                "chooser_ticket": chooser_ticket,
                "account_id": acct_choice,
            })
            if st2 in (200, 201) and body2.get("access_token"):
                user_token = body2["access_token"]
                auth_method = "password_login"

# 2. If user does not exist yet and signup secret is available, sign up cleanly.
#    Only generate an ephemeral signup password when dev-token fallback is available
#    for subsequent runs; otherwise require an explicit HUGO_E2E_USER_PASSWORD so
#    repeat runs against non-dev environments never lock out HUGO_E2E_USER_EMAIL.
#    Note: gen.SignupRequest uses camelCase fields (displayName, signupSecret) with DisallowUnknownFields.
can_dev_token = bool(admin_token and session_signing_key and hugo_cli and hugo_env in ("local", "ci", "dev"))
if not user_token and signup_secret and (user_pw or can_dev_token):
    pw_for_signup = user_pw or ("HugoE2E!" + secrets.token_urlsafe(18))
    st, body = req_json("POST", "/api/v1/auth/signup", payload={
        "email": user_email,
        "password": pw_for_signup,
        "displayName": "Live Companion E2E",
        "signupSecret": signup_secret,
    })
    if st in (200, 201) and body.get("access_token"):
        user_token = body["access_token"]
        auth_method = "signup"

# 3. Fallback for non-prod cloud envs (local/ci/dev) when hugo-signup-secret has no version
#    or user already exists (409 Conflict):
#    provision or reuse standalone individual user via Platform Admin POST /api/v1/platform/users
#    (CR-034) and mint a short-lived 15m EdDSA test_session JWT via `hugo dev token`.
diag = {
    "has_admin_token": bool(admin_token),
    "has_signup_secret": bool(signup_secret),
    "has_session_signing_key": bool(session_signing_key),
    "has_hugo_cli": bool(hugo_cli),
    "hugo_env": hugo_env,
}
if not user_token and admin_token and session_signing_key and hugo_cli and hugo_env in ("local", "ci", "dev"):
    q_email = urllib.parse.quote(user_email, safe="")
    st_list, list_body = req_json("GET", f"/api/v1/platform/users?membership_type=individual&q={q_email}", token=admin_token)
    diag["list_status"] = st_list
    items = list_body if isinstance(list_body, list) else (list_body.get("items") or [])
    matched = next((u for u in items if str(u.get("email", "")).lower() == user_email.lower()), None)
    if matched is None:
        st_create, created = req_json(
            "POST",
            "/api/v1/platform/users",
            token=admin_token,
            payload={
                "email": user_email,
                "display_name": "Live Companion E2E",
                "membership_type": "individual",
            },
            extra_headers={"Idempotency-Key": f"live-e2e-user-{int(time.time())}"},
        )
        diag["create_status"] = st_create
        if st_create in (200, 201):
            matched = created
        elif st_create == 409:
            # User exists already; re-query across all users.
            st_all, list_all = req_json("GET", f"/api/v1/platform/users?q={q_email}", token=admin_token)
            diag["list_all_status"] = st_all
            all_items = list_all if isinstance(list_all, list) else (list_all.get("items") or [])
            matched = next((u for u in all_items if str(u.get("email", "")).lower() == user_email.lower()), None)
    if matched is not None:
        acct_ref = str(matched.get("primary_account_slug") or matched.get("primary_account_id") or "").strip()
        if not acct_ref:
            for m in (matched.get("memberships") or []):
                if str(m.get("account_kind", "")).lower() == "personal":
                    acct_ref = str(m.get("account_slug") or m.get("account_id") or "").strip()
                    break
        diag["acct_ref"] = acct_ref
        if acct_ref:
            mint_env = os.environ.copy()
            mint_env["SESSION_SIGNING_KEY"] = session_signing_key
            mint_env["HUGO_ENV"] = hugo_env
            mint_env["HUGO_BASE_URL"] = base_url
            proc = subprocess.run(
                [hugo_cli, "dev", "token", "--user", user_email, "--account", acct_ref, "--ttl", "15m"],
                env=mint_env,
                capture_output=True,
                text=True,
                timeout=20,
            )
            diag["mint_rc"] = proc.returncode
            if proc.returncode == 0 and proc.stdout.strip():
                user_token = proc.stdout.strip()
                auth_method = "dev_token"
            else:
                diag["mint_stderr"] = proc.stderr.strip()[:200]

if not user_token:
    sys.stderr.write(
        "ERROR: Could not authenticate or provision individual E2E user. "
        "Provide HUGO_E2E_USER_PASSWORD (plus HUGO_SIGNUP_SECRET for first-time signup), "
        f"HUGO_E2E_USER_TOKEN, or GCP_SA (on dev/local/ci). diag={json.dumps(diag)}\n"
    )
    sys.exit(1)

# 4. Inspect /api/v1/me to confirm individual/personal account tenancy.
st_me, me = req_json("GET", "/api/v1/me", token=user_token)
if st_me != 200:
    sys.stderr.write(f"ERROR: GET /api/v1/me failed with HTTP {st_me}\n")
    sys.exit(1)

account_id = me.get("account_id") or (me.get("account") or {}).get("id") or ""
account_kind = str(me.get("account_kind") or (me.get("account") or {}).get("kind") or "personal").lower()
membership_type = str(me.get("membership_type") or ("individual" if account_kind == "personal" else "member")).lower()
if membership_type != "individual" and account_kind != "personal":
    sys.stderr.write(
        f"ERROR: Account {account_id} is not an individual/personal account (kind={account_kind}, membership_type={membership_type})\n"
    )
    sys.exit(1)

# 5. When Platform Admin token is available, ensure the account is on an active personal plan
#    with HuGo Cloud Inference enabled and >= 1 companion allowed (gen.PlatformPlan.quotas).
plan_assigned = ""
if admin_token and account_id:
    st_plans, plans_body = req_json("GET", "/api/v1/platform/plans", token=admin_token)
    plans = plans_body if isinstance(plans_body, list) else plans_body.get("items") or plans_body.get("plans") or []
    chosen_plan = None
    for p in plans:
        status = str(p.get("status", "active")).lower()
        kind = str(p.get("kind", "")).lower()
        if status != "active":
            continue
        if kind and kind not in ("personal", "individual"):
            continue
        quotas = p.get("quotas") or {}
        if quotas.get("hugo_inference_enabled") is True and int(quotas.get("max_companions") or 0) >= 1:
            if str(p.get("slug", "")).lower() in ("pro", "individual-pro", "personal-pro", "plus"):
                chosen_plan = p
                break
            if chosen_plan is None:
                chosen_plan = p
    if chosen_plan is not None:
        plan_id = chosen_plan.get("id") or chosen_plan.get("slug") or ""
        if plan_id:
            st_patch, _ = req_json(
                "PATCH",
                f"/api/v1/platform/orgs/{account_id}",
                token=admin_token,
                payload={"plan_id": plan_id, "cloud_inference_enabled": True},
            )
            if st_patch in (200, 204):
                plan_assigned = plan_id

# 6. Automatic prepaid credit top-up via signed POST /api/v1/billing/webhook when
#    balance < $5.00 and billing_webhook_secret is available (set HUGO_E2E_WEBHOOK_TOPUP=0 to opt out).
topup_applied = False
st_bal, bal_body = req_json("GET", "/api/v1/billing/balance", token=user_token)
avail_micros = int(bal_body.get("available_micros", bal_body.get("balance_micros", 0)) or 0) if st_bal == 200 else 0
if account_id and avail_micros < 5_000_000 and billing_webhook_secret and os.environ.get("HUGO_E2E_WEBHOOK_TOPUP", "1") != "0":
    ev_payload = json.dumps({
        "event_id": f"evt_live_e2e_topup_{account_id}_{int(time.time())}",
        "type": "checkout.session.completed",
        "account_id": account_id,
        "amount_micros": 25_000_000,
        "currency": "usd",
    }).encode("utf-8")
    sig_hex = hmac.new(billing_webhook_secret.encode("utf-8"), ev_payload, hashlib.sha256).hexdigest()
    wh_req = urllib.request.Request(
        f"{base_url}/api/v1/billing/webhook",
        data=ev_payload,
        headers={
            "Content-Type": "application/json",
            "X-Hugo-Signature": f"sha256={sig_hex}",
        },
        method="POST",
    )
    try:
        with urllib.request.urlopen(wh_req, timeout=20) as wh_resp:
            if wh_resp.status in (200, 201):
                topup_applied = True
    except urllib.error.HTTPError as wh_err:
        print(f"verify-live-companion-e2e: billing webhook top-up returned HTTP {wh_err.code}", file=sys.stderr)
    except Exception as wh_exc:
        print(f"verify-live-companion-e2e: billing webhook top-up error: {wh_exc}", file=sys.stderr)

summary = {
    "account_id": account_id,
    "account_kind": account_kind,
    "membership_type": membership_type,
    "user_email": user_email,
    "auth_method": auth_method,
    "plan_assigned": plan_assigned,
    "topup_applied": topup_applied,
}
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(summary, fh, indent=2)
    fh.write("\n")

print(user_token)
PYEOF
}

validate_companion_log() {
  local log_file="$1"
  local out_json="$2"
  python3 - "$log_file" "$out_json" <<'PYEOF'
import json, re, sys

log_path, out_path = sys.argv[1:3]
with open(log_path, "r", encoding="utf-8", errors="replace") as fh:
    lines = fh.readlines()

enrolled_or_connected = False
heartbeat_or_ready = False
warn_lines = []
error_lines = []
pipeline_stage_events = 0
pipeline_complete_events = 0
pipeline_stage_hits = {}
pipeline_max_steps_taken = 0
pipeline_followup_seen = False
pipeline_confidence_seen = False
pipeline_intermediate_pct_seen = False
pipeline_final_100_seen = False

for idx, line in enumerate(lines, start=1):
    stripped = line.strip()
    if not stripped:
        continue
    low = stripped.lower()
    if any(k in low for k in (
        "ha.ha_companion",
        "tun.tun_client",
        "tunnel.connected",
        "companion.linked",
        "device.linked",
        "connected",
    )):
        enrolled_or_connected = True
    if any(k in low for k in (
        "inf.inf_hugod_skeleton",
        "tun.tun_client",
        "heartbeat",
        "connected",
        "listening",
        "serving",
        "run.finished",
        "message.created",
        "agent.pipeline.complete",
    )):
        heartbeat_or_ready = True

    parsed = None
    if stripped.startswith("{") and stripped.endswith("}"):
        try:
            obj = json.loads(stripped)
            if isinstance(obj, dict):
                parsed = obj
        except Exception:
            parsed = None

    if parsed is not None:
        lvl = str(parsed.get("level") or parsed.get("severity") or "").strip().upper()
        if lvl in ("WARN", "WARNING"):
            warn_lines.append({"line": idx, "level": lvl, "text": stripped[:240]})
        elif lvl in ("ERROR", "FATAL", "CRITICAL", "PANIC"):
            error_lines.append({"line": idx, "level": lvl, "text": stripped[:240]})

        msg = str(parsed.get("msg") or parsed.get("message") or "").strip()
        if msg == "agent.pipeline.stage":
            pipeline_stage_events += 1
            st = str(parsed.get("stage") or "").strip().lower()
            if st:
                pipeline_stage_hits[st] = pipeline_stage_hits.get(st, 0) + 1
            if bool(parsed.get("is_followup")) or st == "followup":
                pipeline_followup_seen = True
            pct = int(parsed.get("percent_complete") or 0)
            conf = int(parsed.get("confidence_pct") or 0)
            if conf > 0:
                pipeline_confidence_seen = True
            if 0 < pct < 100:
                pipeline_intermediate_pct_seen = True
            if pct >= 100:
                pipeline_final_100_seen = True
        elif msg == "agent.pipeline.complete":
            pipeline_complete_events += 1
            steps = int(parsed.get("steps_taken") or 0)
            if steps > pipeline_max_steps_taken:
                pipeline_max_steps_taken = steps
            if bool(parsed.get("is_followup")):
                pipeline_followup_seen = True
            final_conf = int(parsed.get("final_confidence_pct") or 0)
            final_pct = int(parsed.get("final_percent_complete") or 0)
            if final_conf > 0:
                pipeline_confidence_seen = True
            if final_pct >= 100:
                pipeline_final_100_seen = True
    else:
        if re.search(r"\b(ERROR|FATAL|CRITICAL)\b", stripped) or "panic:" in stripped:
            error_lines.append({"line": idx, "level": "ERROR", "text": stripped[:240]})
        elif re.search(r"\b(WARN|WARNING)\b", stripped):
            warn_lines.append({"line": idx, "level": "WARN", "text": stripped[:240]})

pipeline_logs_present = (pipeline_stage_events > 0 or pipeline_complete_events > 0)
pipeline_exec_hits = (
    pipeline_stage_hits.get("research", 0)
    + pipeline_stage_hits.get("decide", 0)
    + pipeline_stage_hits.get("execute", 0)
)
pipeline_multi_step_ok = (
    pipeline_max_steps_taken >= 2
    and pipeline_stage_hits.get("plan", 0) >= 1
    and pipeline_exec_hits >= 2
    and pipeline_stage_hits.get("evaluate", 0) >= 2
    and pipeline_stage_hits.get("conclude", 0) >= 1
)
pipeline_percent_progression_seen = (
    pipeline_intermediate_pct_seen and pipeline_final_100_seen
)

problems = error_lines + warn_lines
passed = (
    enrolled_or_connected
    and heartbeat_or_ready
    and len(problems) == 0
    and (not pipeline_logs_present or pipeline_multi_step_ok)
)
res = {
    "log_file": log_path,
    "line_count": len(lines),
    "enrolled_or_connected": enrolled_or_connected,
    "heartbeat_or_ready": heartbeat_or_ready,
    "warn_count": len(warn_lines),
    "error_count": len(error_lines),
    "problem_count": len(problems),
    "warnings": warn_lines[:20],
    "errors": error_lines[:20],
    "pipeline_logs_present": pipeline_logs_present,
    "pipeline_stage_events": pipeline_stage_events,
    "pipeline_complete_events": pipeline_complete_events,
    "pipeline_stage_hits": pipeline_stage_hits,
    "pipeline_max_steps_taken": pipeline_max_steps_taken,
    "pipeline_multi_step_ok": pipeline_multi_step_ok,
    "pipeline_followup_seen": pipeline_followup_seen,
    "pipeline_confidence_seen": pipeline_confidence_seen,
    "pipeline_percent_progression_seen": pipeline_percent_progression_seen,
    "passed": passed,
}
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(res, fh, indent=2)
    fh.write("\n")
sys.exit(0 if passed else 1)
PYEOF
}

validate_task_outputs_python() {
  local preview_json="$1"
  local task1_text="$2"
  local task2_text="$3"
  local bot_name="$4"
  local bot_id="$5"
  python3 - "$preview_json" "$task1_text" "$task2_text" "$bot_name" "$bot_id" <<'PYEOF'
import json, re, sys

preview_path, t1, t2, bot_name, bot_id = sys.argv[1:6]
leak_patterns = [
    re.compile(r"<no value>", re.I),
    re.compile(r"\{\{[^{}]+\}\}"),
    re.compile(r"\{(?:bot_name|display_name|user_name|owner_name|org_name|account_name|companion_name|routing_mode|current_time)\}", re.I),
    re.compile(r"</?hugo_assessment>", re.I),
]

def check_leaks(text, label):
    for pat in leak_patterns:
        m = pat.search(text)
        if m:
            raise AssertionError(f"{label} leaked unresolved token: {m.group(0)}")

with open(preview_path, "r", encoding="utf-8") as fh:
    preview = json.load(fh)
blocks = preview.get("blocks") or []
combined = "\n".join(str(b.get("text") or "") for b in blocks)
identity = "\n".join(str(b.get("text") or "") for b in blocks if b.get("slot_id") == "core.identity")
soul = "\n".join(str(b.get("text") or "") for b in blocks if b.get("slot_id") == "core.soul")

if bot_name not in identity:
    raise AssertionError(f"core.identity missing bot display name {bot_name!r}")
if f"You are {bot_id}" in identity:
    raise AssertionError(f"core.identity surfaced raw bot ULID {bot_id!r}")
if bot_name not in soul:
    raise AssertionError(f"core.soul missing interpolated bot name {bot_name!r}")
check_leaks(combined, "prompt-preview")

if bot_name not in t1:
    raise AssertionError(f"Task 1 output missing bot display name {bot_name!r}")
for needle in ("hugo-companion-service", "us-central1", "99.95", "500", "99.75"):
    if needle not in t1:
        raise AssertionError(f"Task 1 output missing expected workspace fact {needle!r}")
for label, pat in (
    ("winning plan (Plan Alpha)", r"plan\s+alpha"),
    ("Plan Alpha monthly cost ($2,160)", r"2,?160"),
    ("Plan Alpha budget headroom ($340)", r"\b340\b"),
    ("Plan Alpha throughput capacity (7,200 req/min)", r"7,?200"),
):
    if not re.search(pat, t1, re.I):
        raise AssertionError(f"Task 1 output missing {label}")
check_leaks(t1, "task1")

for label, pat in (
    ("required peak capacity with 20% margin (10,800)", r"10,?800"),
    ("scaled total nodes (18)", r"\b18\b"),
    ("additional nodes (6)", r"\b6\b"),
    ("new monthly cost ($3,240)", r"3,?240"),
    ("budget delta ($740)", r"\b740\b"),
):
    if not re.search(pat, t2, re.I):
        raise AssertionError(f"Task 2 follow-up output missing {label}")
if not re.search(r"(^|\n)\s*([-*]|\d+\.)\s+", t2):
    raise AssertionError("Task 2 output missing structured markdown checklist")
check_leaks(t2, "task2")
PYEOF
}

write_summary_json() {
  local started_at="$1"
  local finished_at="$2"
  local duration_ms="$3"
  local version="$4"
  local account_json="$5"
  local device_json="$6"
  local pw_json="$7"
  local comp_log_json="$8"
  local gcp_status="$9"
  local overall_passed="${10}"
  local out_file="${11}"

  python3 - "$started_at" "$finished_at" "$duration_ms" "$version" "$HUGO_BASE_URL" \
    "$account_json" "$device_json" "$pw_json" "$comp_log_json" "$gcp_status" "$overall_passed" "$out_file" <<'PYEOF'
import json, os, sys

(
    started_at, finished_at, duration_ms, version, base_url,
    account_path, device_path, pw_path, comp_log_path, gcp_status, overall_passed, out_path,
) = sys.argv[1:13]

def load_opt(p):
    if p and os.path.exists(p):
        with open(p, "r", encoding="utf-8") as fh:
            return json.load(fh)
    return {}

acct = load_opt(account_path)
dev = load_opt(device_path)
pw = load_opt(pw_path)
clog = load_opt(comp_log_path)
pw_checks = pw.get("checks") or {}
pw_pipe = pw.get("pipeline") or {}
clog_has_pipe = bool(clog.get("pipeline_logs_present"))

multi_step_verified = bool(pw_checks.get("multi_step_verified")) and (
    not clog_has_pipe or bool(clog.get("pipeline_multi_step_ok"))
)
confidence_verified = bool(pw_checks.get("confidence_verified")) and (
    not clog_has_pipe
    or (bool(clog.get("pipeline_confidence_seen")) and bool(clog.get("pipeline_percent_progression_seen")))
)
followup_verified = bool(pw_checks.get("followup_verified")) and (
    not clog_has_pipe or bool(clog.get("pipeline_followup_seen"))
)

checks = {
    "account_provisioned": bool(acct.get("account_id")),
    "companion_connected": bool(dev.get("id")) and bool(pw_checks.get("ui_companion_connected")),
    "ui_devices_verified": bool(pw_checks.get("ui_devices_verified")),
    "prompt_identity_interpolated": bool(pw_checks.get("prompt_identity_interpolated")),
    "task1_validated": bool(pw_checks.get("task1_validated")),
    "task2_validated": bool(pw_checks.get("task2_validated")),
    "multi_step_verified": multi_step_verified,
    "confidence_verified": confidence_verified,
    "followup_verified": followup_verified,
    "history_persisted": bool(pw_checks.get("history_persisted")),
    "billing_metered": bool(pw_checks.get("billing_metered")),
    "jev_decision_dip_billed": bool((pw.get("billing") or {}).get("jev_decision_dip_found")),
    "companion_logs_clean": bool(clog.get("passed")),
    "gcp_logs_clean": True if gcp_status in ("skipped", "passed") else False,
}

all_ok = (overall_passed == "1") and all(checks.values())
summary = {
    "suite": "0- LIVE E2E Companion Validation (CR-039 / CR-048)",
    "status": "passed" if all_ok else "failed",
    "version": version,
    "base_url": base_url,
    "started_at": started_at,
    "finished_at": finished_at,
    "duration_ms": int(duration_ms),
    "account_id": acct.get("account_id") or pw.get("account_id") or "",
    "user_email": acct.get("user_email") or pw.get("user_email") or "",
    "companion_device_id": dev.get("id") or pw.get("companion_device_id") or "",
    "companion_name": dev.get("name") or pw.get("companion_name") or "",
    "bot_id": pw.get("bot_id") or "",
    "bot_name": pw.get("bot_name") or "",
    "conversation_id": pw.get("conversation_id") or "",
    "task_run_ids": pw.get("task_run_ids") or [],
    "auto_selected_models": pw.get("auto_selected_models") or [],
    "pipeline": pw_pipe,
    "companion_pipeline_log": {
        "logs_present": clog_has_pipe,
        "stage_events": int(clog.get("pipeline_stage_events") or 0),
        "complete_events": int(clog.get("pipeline_complete_events") or 0),
        "max_steps_taken": int(clog.get("pipeline_max_steps_taken") or 0),
        "stage_hits": clog.get("pipeline_stage_hits") or {},
    },
    "billing": pw.get("billing") or {},
    "gcp_logs_status": gcp_status,
    "checks": checks,
    "artifacts": {
        "summary_json": out_path,
        "companion_log": clog.get("log_file") or "",
        "account_json": account_path if os.path.exists(account_path) else "",
        "device_json": device_path if os.path.exists(device_path) else "",
        "playwright_evidence_json": pw_path if os.path.exists(pw_path) else "",
        "screenshots": pw.get("screenshots") or [],
    },
}

tmp_out = out_path + ".tmp"
with open(tmp_out, "w", encoding="utf-8") as fh:
    json.dump(summary, fh, indent=2)
    fh.write("\n")
os.replace(tmp_out, out_path)
print(json.dumps(summary, indent=2))
sys.exit(0 if all_ok else 1)
PYEOF
}

if [ "$MODE" = "dry-run" ]; then
  log "Dry-run mode: verifying local prerequisites, Ed25519 keygen, and sandbox workspace fixture..."
  command -v bash >/dev/null
  command -v python3 >/dev/null
  command -v curl >/dev/null
  command -v go >/dev/null
  generate_ed25519_keypair "$TMP_WORK/companion.key.pem" "$TMP_WORK/companion.pub.b64"
  seed_companion_workspace "$TMP_WORK/companion-workspace"
  pub_len="$(tr -d '\r\n' < "$TMP_WORK/companion.pub.b64" | base64 -d | wc -c | tr -d '[:space:]')"
  if [ "$pub_len" != "32" ]; then
    echo "verify-live-companion-e2e: expected 32-byte Ed25519 public key, got $pub_len bytes" >&2
    exit 1
  fi
  test -f "$ROOT_DIR/tests/e2e/specs/live-companion-e2e.spec.ts"
  log "Dry-run checks passed:"
  log "  Version:       $(resolve_version)"
  log "  Target URL:    $HUGO_BASE_URL"
  log "  Artifacts Dir: $ARTIFACTS_DIR"
  log "  User Email:    $HUGO_E2E_USER_EMAIL"
  log "  Bot Name:      $HUGO_E2E_BOT_NAME"
  log "  Companion:     $HUGO_E2E_COMPANION_NAME (Ed25519 pubkey=32 bytes OK)"
  log "  Playwright:    tests/e2e/specs/live-companion-e2e.spec.ts"
  exit 0
fi

if [ "$MODE" = "self-test" ]; then
  log "Self-test mode: running full offline pipeline verification against an ephemeral local mock API server..."
  STARTED_AT="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
  START_MS="$(python3 -c 'import time; print(int(time.time()*1000))')"
  VERSION_STR="$(resolve_version)"
  MOCK_PORT="$(pick_free_port)"
  HUGO_BASE_URL="http://127.0.0.1:${MOCK_PORT}"
  HUGO_E2E_USER_PASSWORD="selftest-password-123"
  ADMIN_TOKEN="selftest-admin-token"
  HUGO_BILLING_WEBHOOK_SECRET=""
  HUGO_SESSION_SIGNING_KEY=""
  HUGO_VERIFY_GCP_LOGS="0"
  GCP_SA=""

  python3 - "$MOCK_PORT" "$HUGO_E2E_USER_EMAIL" "$HUGO_E2E_BOT_NAME" "$HUGO_E2E_COMPANION_NAME" <<'PYEOF' &
import json, sys
from http.server import BaseHTTPRequestHandler, HTTPServer

port = int(sys.argv[1])
user_email = sys.argv[2]
bot_name = sys.argv[3]
comp_name = sys.argv[4]
bot_id = "01J0E2E0000000000000B0T01"
acct_id = "01J0E2E0000000000000ACCT1"
dev_id = "01J0E2E0000000000000DEV01"
conv_id = "01J0E2E0000000000000CNV01"
state = {"linked": False}

class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        return
    def _read_json(self):
        ln = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(ln) if ln > 0 else b"{}"
        return json.loads(raw.decode("utf-8") or "{}")
    def _send(self, code, obj):
        body = json.dumps(obj).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def do_GET(self):
        if self.path.startswith("/api/v1/healthz"):
            self._send(200, {"status": "ok"})
        elif self.path.startswith("/api/v1/me"):
            self._send(200, {"account_id": acct_id, "account_kind": "personal", "membership_type": "individual", "email": user_email})
        elif self.path.startswith("/api/v1/platform/plans"):
            self._send(200, {
                "items": [
                    {"id": "free-no-infer", "slug": "free", "kind": "personal", "status": "active", "quotas": {"hugo_inference_enabled": False, "max_companions": 0}},
                    {"id": "org-team", "slug": "team", "kind": "org", "status": "active", "quotas": {"hugo_inference_enabled": True, "max_companions": 10}},
                    {"id": "archived-pro", "slug": "pro", "kind": "personal", "status": "archived", "quotas": {"hugo_inference_enabled": True, "max_companions": 5}},
                    {"id": "pro-personal", "slug": "pro", "kind": "personal", "status": "active", "quotas": {"hugo_inference_enabled": True, "max_companions": 5}},
                ]
            })
        elif self.path.startswith("/api/v1/devices"):
            items = [{"id": dev_id, "name": comp_name, "kind": "companion", "revoked_at": None, "last_seen_at": "2026-12-14T16:00:00Z"}] if state["linked"] else []
            self._send(200, {"items": items})
        else:
            self._send(404, {"error": "not_found"})
    def do_PATCH(self):
        _ = self._read_json()
        self._send(200, {"id": acct_id, "plan_id": "pro"})
    def do_POST(self):
        _ = self._read_json()
        if self.path == "/api/v1/auth/password/login":
            self._send(200, {"access_token": "selftest-user-token"})
        elif self.path == "/api/v1/devices/link/start":
            self._send(200, {"device_code": "dc-selftest-1", "user_code": "USER-1234", "expires_at": "2026-12-14T17:00:00Z"})
        elif self.path == "/api/v1/devices/link/approve":
            state["linked"] = True
            self._send(200, {"device_id": dev_id, "status": "approved"})
        elif self.path == "/api/v1/prompt-preview":
            self._send(200, {
                "pack_sha": "sha256-selftest",
                "blocks": [
                    {"slot_id": "core.identity", "text": f"## Identity\nYou are {bot_name} (@muse-companion-validator) for Live Companion E2E (individual) on HuGo.\nExecution node: {comp_name} (companion)\nRouting mode: auto (model: auto)"},
                    {"slot_id": "core.soul", "text": f"## Standing Instructions (SOUL.md)\nYou are {bot_name} operating on {comp_name} in auto mode."},
                ],
            })
        else:
            self._send(200, {"ok": True})

HTTPServer(("127.0.0.1", port), Handler).serve_forever()
PYEOF
  MOCK_PID=$!

  for _ in $(seq 1 30); do
    if curl -sSf "${HUGO_BASE_URL}/api/v1/healthz" >/dev/null 2>&1; then
      break
    fi
    sleep 0.2
  done

  USER_TOKEN="$(provision_individual_account "$HUGO_BASE_URL")"
  generate_ed25519_keypair "$TMP_WORK/companion.key.pem" "$TMP_WORK/companion.pub.b64"
  seed_companion_workspace "$TMP_WORK/companion-workspace"

  PUB_B64="$(tr -d '\r\n' < "$TMP_WORK/companion.pub.b64")"
  START_JSON="$(curl -sSf -X POST -H "Content-Type: application/json" \
    -d "{\"public_key\":\"${PUB_B64}\",\"name\":\"${HUGO_E2E_COMPANION_NAME}\",\"kind\":\"companion\",\"version\":\"${VERSION_STR}\"}" \
    "${HUGO_BASE_URL}/api/v1/devices/link/start")"
  USER_CODE="$(printf '%s' "$START_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["user_code"])')"
  curl -sSf -X POST -H "Authorization: Bearer ${USER_TOKEN}" -H "Content-Type: application/json" \
    -d "{\"user_code\":\"${USER_CODE}\",\"name\":\"${HUGO_E2E_COMPANION_NAME}\"}" \
    "${HUGO_BASE_URL}/api/v1/devices/link/approve" >/dev/null

  curl -sSf -H "Authorization: Bearer ${USER_TOKEN}" "${HUGO_BASE_URL}/api/v1/devices" \
    | python3 -c 'import json,sys; items=json.load(sys.stdin)["items"]; print(json.dumps(items[0], indent=2))' \
    > "$ARTIFACTS_DIR/device.json"

  curl -sSf -X POST -H "Authorization: Bearer ${USER_TOKEN}" -H "Content-Type: application/json" \
    -d '{"bot_id":"01J0E2E0000000000000B0T01","scenario":"chat"}' \
    "${HUGO_BASE_URL}/api/v1/prompt-preview" > "$ARTIFACTS_DIR/prompt-preview.json"

  cat > "$ARTIFACTS_DIR/companion.log" <<'EOF'
{"level":"INFO","msg":"companion.linked","device":"Live VM Companion"}
{"level":"INFO","msg":"tunnel.connected","cloud_url":"http://127.0.0.1"}
{"level":"INFO","msg":"tunnel.heartbeat","status":"ok"}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"pre_ai","step_index":0,"max_steps":3,"percent_complete":0,"confidence_pct":0,"next_action":"plan","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":2.1}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"plan","step_index":0,"max_steps":3,"percent_complete":0,"confidence_pct":0,"next_action":"research","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":0.3}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"research","step_index":1,"max_steps":3,"percent_complete":35,"confidence_pct":62,"next_action":"decide_option","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":410.5}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"evaluate","step_index":1,"max_steps":3,"percent_complete":35,"confidence_pct":62,"next_action":"decide_option","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":0.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"decide","step_index":2,"max_steps":3,"percent_complete":72,"confidence_pct":82,"next_action":"execute_rollout","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":390.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"evaluate","step_index":2,"max_steps":3,"percent_complete":72,"confidence_pct":82,"next_action":"execute_rollout","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":0.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"execute","step_index":3,"max_steps":3,"percent_complete":100,"confidence_pct":96,"next_action":"conclude","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":435.0}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"evaluate","step_index":3,"max_steps":3,"percent_complete":100,"confidence_pct":96,"next_action":"conclude","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":0.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"conclude","step_index":3,"max_steps":3,"percent_complete":100,"confidence_pct":96,"next_action":"conclude","is_followup":false,"multi_step":true,"outcome":"ok","duration_ms":0.1}
{"level":"INFO","msg":"agent.pipeline.complete","steps_taken":3,"stage_hits":{"pre_ai":1,"plan":1,"research":1,"decide":1,"execute":1,"evaluate":3,"conclude":1},"final_percent_complete":100,"final_confidence_pct":96,"is_followup":false,"multi_step":true,"concluded_by":"threshold_met"}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"pre_ai","step_index":0,"max_steps":3,"percent_complete":0,"confidence_pct":0,"next_action":"plan","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":1.8}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"followup","step_index":0,"max_steps":3,"percent_complete":0,"confidence_pct":0,"next_action":"plan","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":0.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"plan","step_index":0,"max_steps":3,"percent_complete":0,"confidence_pct":0,"next_action":"followup","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":0.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"followup","step_index":1,"max_steps":3,"percent_complete":50,"confidence_pct":78,"next_action":"compute_scaled_rollout","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":360.0}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"evaluate","step_index":1,"max_steps":3,"percent_complete":50,"confidence_pct":78,"next_action":"compute_scaled_rollout","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":0.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"execute","step_index":2,"max_steps":3,"percent_complete":100,"confidence_pct":95,"next_action":"conclude","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":395.0}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"evaluate","step_index":2,"max_steps":3,"percent_complete":100,"confidence_pct":95,"next_action":"conclude","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":0.2}
{"level":"INFO","msg":"agent.pipeline.stage","stage":"conclude","step_index":2,"max_steps":3,"percent_complete":100,"confidence_pct":95,"next_action":"conclude","is_followup":true,"multi_step":true,"outcome":"ok","duration_ms":0.1}
{"level":"INFO","msg":"agent.pipeline.complete","steps_taken":2,"stage_hits":{"pre_ai":1,"followup":2,"plan":1,"execute":1,"evaluate":2,"conclude":1},"final_percent_complete":100,"final_confidence_pct":95,"is_followup":true,"multi_step":true,"concluded_by":"threshold_met"}
{"level":"INFO","msg":"run.finished","status":"done"}
EOF
  validate_companion_log "$ARTIFACTS_DIR/companion.log" "$ARTIFACTS_DIR/companion-log-check.json"

  T1_SAMPLE="$(printf '## Capacity & Plan Decision\nI am %s. Service `hugo-companion-service` runs in `us-central1` with SLO availability 99.95%% across 1200 requests (baseline latency 500 ms, success rate 99.75%%).\n\nWinning plan: **Plan Alpha** (12 nodes, monthly cost $2,160, budget headroom $340, total capacity 7,200 req/min). Plan Beta ($3,040/mo) is disqualified.\n' "$HUGO_E2E_BOT_NAME")"
  T2_SAMPLE="$(printf '## Follow-Up Traffic Spike Rollout\n- Provision 6 additional nodes to reach 18 total nodes for 10,800 req/min required capacity\n- Approve updated monthly cost of $3,240 ($740 above the $2,500 budget cap)\n- Verify companion tunnel heartbeat and post-scale SLO latency\n')"
  validate_task_outputs_python "$ARTIFACTS_DIR/prompt-preview.json" "$T1_SAMPLE" "$T2_SAMPLE" "$HUGO_E2E_BOT_NAME" "01J0E2E0000000000000B0T01"

  cat > "$ARTIFACTS_DIR/playwright-evidence.json" <<EOF
{
  "base_url": "${HUGO_BASE_URL}",
  "user_email": "${HUGO_E2E_USER_EMAIL}",
  "account_id": "01J0E2E0000000000000ACCT1",
  "companion_device_id": "01J0E2E0000000000000DEV01",
  "companion_name": "${HUGO_E2E_COMPANION_NAME}",
  "bot_id": "01J0E2E0000000000000B0T01",
  "bot_name": "${HUGO_E2E_BOT_NAME}",
  "conversation_id": "01J0E2E0000000000000CNV01",
  "task_run_ids": ["run-selftest-1", "run-selftest-2"],
  "auto_selected_models": ["cloud:gemini-3-flash-preview", "cloud:gemini-3-flash-preview"],
  "checks": {
    "ui_companion_connected": true,
    "ui_devices_verified": true,
    "prompt_identity_interpolated": true,
    "task1_validated": true,
    "task2_validated": true,
    "multi_step_verified": true,
    "confidence_verified": true,
    "followup_verified": true,
    "history_persisted": true,
    "billing_metered": true
  },
  "pipeline": {
    "runs": [
      {
        "run_id": "run-selftest-1",
        "task": "task1_multistep_plan_decision",
        "multi_step": true,
        "is_followup": false,
        "steps_taken": 3,
        "max_steps": 3,
        "target_confidence": 85,
        "stage_hits": {"pre_ai": 1, "plan": 1, "research": 1, "decide": 1, "execute": 1, "evaluate": 3, "conclude": 1},
        "stages": [
          {"step_index": 1, "stage": "research", "percent_complete": 35, "confidence_pct": 62, "next_action": "decide_option"},
          {"step_index": 2, "stage": "decide", "percent_complete": 72, "confidence_pct": 82, "next_action": "execute_rollout"},
          {"step_index": 3, "stage": "execute", "percent_complete": 100, "confidence_pct": 96, "next_action": "conclude"}
        ],
        "final_percent_complete": 100,
        "final_confidence_pct": 96,
        "concluded_by": "threshold_met"
      },
      {
        "run_id": "run-selftest-2",
        "task": "task2_followup_traffic_spike",
        "multi_step": true,
        "is_followup": true,
        "steps_taken": 2,
        "max_steps": 3,
        "target_confidence": 85,
        "stage_hits": {"pre_ai": 1, "followup": 2, "plan": 1, "execute": 1, "evaluate": 2, "conclude": 1},
        "stages": [
          {"step_index": 1, "stage": "followup", "percent_complete": 50, "confidence_pct": 78, "next_action": "compute_scaled_rollout"},
          {"step_index": 2, "stage": "execute", "percent_complete": 100, "confidence_pct": 95, "next_action": "conclude"}
        ],
        "final_percent_complete": 100,
        "final_confidence_pct": 95,
        "concluded_by": "threshold_met"
      }
    ],
    "stage_hits_total": {"pre_ai": 2, "plan": 2, "research": 1, "decide": 1, "followup": 2, "execute": 2, "evaluate": 5, "conclude": 2},
    "max_steps_taken": 3,
    "task1_steps_taken": 3,
    "task1_final_percent_complete": 100,
    "task1_final_confidence_pct": 96,
    "task2_is_followup": true,
    "task2_steps_taken": 2,
    "task2_final_percent_complete": 100,
    "task2_final_confidence_pct": 95
  },
  "billing": {
    "usage_event_count": 3,
    "total_tokens": 1420,
    "billed_micros": 850,
    "jev_decision_dip_found": true,
    "jev_dip_count": 2
  },
  "screenshots": []
}
EOF

  FINISHED_AT="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
  END_MS="$(python3 -c 'import time; print(int(time.time()*1000))')"
  DURATION_MS="$((END_MS - START_MS))"
  write_summary_json "$STARTED_AT" "$FINISHED_AT" "$DURATION_MS" "$VERSION_STR" \
    "$ARTIFACTS_DIR/account.json" "$ARTIFACTS_DIR/device.json" \
    "$ARTIFACTS_DIR/playwright-evidence.json" "$ARTIFACTS_DIR/companion-log-check.json" \
    "skipped" "1" "$ARTIFACTS_DIR/summary.json"
  log "Self-test PASSED."
  exit 0
fi

# ==============================================================================
# LIVE MODE: 5-stage 0- LIVE E2E Companion Validation
# ==============================================================================
STARTED_AT="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
START_MS="$(python3 -c 'import time; print(int(time.time()*1000))')"
VERSION_STR="$(resolve_version)"

log "Starting 0- LIVE E2E Companion Validation (version=${VERSION_STR}, base_url=${HUGO_BASE_URL})"

# Stage 0: Reachability & server health probe.
log "Stage 0: Probing ${HUGO_BASE_URL}/api/v1/healthz"
curl -sSf -m 15 "${HUGO_BASE_URL}/api/v1/healthz" > "$ARTIFACTS_DIR/healthz.json"

# Auto-populate GCP Secret Manager credentials when GCP_SA, Cloud Build, or gcloud is present and env vars are unset.
if [ -n "${GCP_SA:-}" ] || [ "${HUGO_CLOUDBUILD:-0}" = "1" ] || command -v gcloud >/dev/null 2>&1; then
  if [ -z "$ADMIN_TOKEN" ] && [ -z "$HUGO_ADMIN_PASSWORD" ]; then
    HUGO_ADMIN_PASSWORD="$(gcp_gsm_read_secret "hugo-bootstrap-admin-password" || gcp_gsm_read_secret "hugo-admin-password" || true)"
  fi
  if [ -z "$HUGO_SIGNUP_SECRET" ]; then
    HUGO_SIGNUP_SECRET="$(gcp_gsm_read_secret "hugo-signup-secret" || true)"
  fi
  if [ -z "$HUGO_SESSION_SIGNING_KEY" ] && { [ "$HUGO_ENV" = "local" ] || [ "$HUGO_ENV" = "ci" ] || [ "$HUGO_ENV" = "dev" ]; }; then
    HUGO_SESSION_SIGNING_KEY="$(gcp_gsm_read_secret "hugo-session-signing-key" || true)"
  fi
  if [ -z "$HUGO_BILLING_WEBHOOK_SECRET" ]; then
    HUGO_BILLING_WEBHOOK_SECRET="$(gcp_gsm_read_secret "hugo-billing-webhook-secret" || true)"
  fi
  if [ -z "$HUGO_VERIFY_GCP_LOGS" ] && { [ -n "${GCP_SA:-}" ] || [ "${HUGO_CLOUDBUILD:-0}" = "1" ]; }; then
    HUGO_VERIFY_GCP_LOGS="1"
  fi
fi
HUGO_VERIFY_GCP_LOGS="${HUGO_VERIFY_GCP_LOGS:-0}"

# Stage 1: Platform Admin login (when password provided) & Individual Account + Plan Provisioning.
log "Stage 1: Provisioning / authenticating individual account (${HUGO_E2E_USER_EMAIL}) with HuGo Inference + AUTO mode"
if [ -z "$ADMIN_TOKEN" ] && [ -n "$HUGO_ADMIN_PASSWORD" ]; then
  ADMIN_TOKEN="$(api_login_token "$HUGO_BASE_URL" "$HUGO_ADMIN_EMAIL" "$HUGO_ADMIN_PASSWORD" "" || true)"
fi
HUGO_CLI_RESOLVED=""
if [ -z "$USER_TOKEN" ] && [ -n "$HUGO_SESSION_SIGNING_KEY" ]; then
  HUGO_CLI_RESOLVED="$(resolve_hugo_cli_bin)"
fi
USER_TOKEN="$(provision_individual_account "$HUGO_BASE_URL" "$HUGO_CLI_RESOLVED")"

# Stage 2: Build/locate version-stamped real hugod binary, enroll Companion, connect live tunnel on this VM.
log "Stage 2: Building & enrolling real hugod companion (${HUGO_E2E_COMPANION_NAME})"
if [ -n "$HUGO_HUGOD_BIN" ] && [ -x "$HUGO_HUGOD_BIN" ]; then
  HUGOD_BIN="$HUGO_HUGOD_BIN"
elif [ -x "$ROOT_DIR/bin/hugod" ] && [ "$("$ROOT_DIR/bin/hugod" --version 2>/dev/null | tr -d '\r\n')" = "$VERSION_STR" ]; then
  HUGOD_BIN="$ROOT_DIR/bin/hugod"
else
  HUGOD_BIN="$TMP_WORK/bin/hugod"
  mkdir -p "$TMP_WORK/bin"
  BUILD_LDFLAGS="$(bash "$ROOT_DIR/scripts/buildinfo.sh" --ldflags 2>/dev/null || true)"
  if [ -n "$BUILD_LDFLAGS" ]; then
    CGO_ENABLED=0 go build -trimpath -ldflags "-s -w ${BUILD_LDFLAGS}" -o "$HUGOD_BIN" ./cmd/hugod
  else
    CGO_ENABLED=0 go build -trimpath -o "$HUGOD_BIN" ./cmd/hugod
  fi
fi

WORKSPACE_DIR="$TMP_WORK/companion-workspace"
seed_companion_workspace "$WORKSPACE_DIR"

PRIV_PEM="$TMP_WORK/companion.key.pem"
PUB_B64_FILE="$TMP_WORK/companion.pub.b64"
generate_ed25519_keypair "$PRIV_PEM" "$PUB_B64_FILE"
PUB_B64="$(tr -d '\r\n' < "$PUB_B64_FILE")"

LINK_STARTED_ISO="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
EXISTING_DEVICE_IDS="$(curl -sS -m 15 -H "Authorization: Bearer ${USER_TOKEN}" "${HUGO_BASE_URL}/api/v1/devices" 2>/dev/null \
  | python3 -c 'import json,sys
try:
    raw = json.load(sys.stdin)
except Exception:
    raw = []
items = raw if isinstance(raw, list) else raw.get("items") or raw.get("devices") or []
print("\n".join(str(d.get("id", "")) for d in items if d.get("id")))' || true)"

LINK_START_JSON="$(curl -sSf -m 20 -X POST \
  -H "Content-Type: application/json" \
  -d "{\"public_key\":\"${PUB_B64}\",\"name\":\"${HUGO_E2E_COMPANION_NAME}\",\"kind\":\"companion\",\"version\":\"${VERSION_STR}\"}" \
  "${HUGO_BASE_URL}/api/v1/devices/link/start")"

DEVICE_CODE="$(printf '%s' "$LINK_START_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["device_code"])')"
USER_CODE="$(printf '%s' "$LINK_START_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["user_code"])')"

curl -sSf -m 20 -X POST \
  -H "Authorization: Bearer ${USER_TOKEN}" \
  -H "Content-Type: application/json" \
  -d "{\"user_code\":\"${USER_CODE}\",\"name\":\"${HUGO_E2E_COMPANION_NAME}\"}" \
  "${HUGO_BASE_URL}/api/v1/devices/link/approve" >/dev/null

COMPANION_LINK_BUNDLE="$(python3 - "$DEVICE_CODE" "$HUGO_BASE_URL" "$HUGO_E2E_COMPANION_NAME" "$PRIV_PEM" <<'PYEOF'
import json, sys
device_code, cloud_url, name, pem_path = sys.argv[1:5]
with open(pem_path, "r", encoding="utf-8") as fh:
    priv = fh.read()
print(json.dumps({
    "device_code": device_code,
    "cloud_url": cloud_url,
    "name": name,
    "private_key": priv,
}))
PYEOF
)"

COMPANION_PORT="$(pick_free_port)"
COMPANION_DATA_DIR="$TMP_WORK/hugod-data"
mkdir -p "$COMPANION_DATA_DIR"
COMPANION_LOG="$ARTIFACTS_DIR/companion.log"

COMPANION_OTEL_DISABLED="${OTEL_SDK_DISABLED:-}"
if [ -z "$COMPANION_OTEL_DISABLED" ] && [ -z "${OTEL_EXPORTER_OTLP_ENDPOINT:-}" ]; then
  COMPANION_OTEL_DISABLED="true"
fi
COMPANION_KMS_KEY_TOKENS="${KMS_KEY_TOKENS:-$(python3 -c 'import secrets; print(secrets.token_hex(32))')}"

HUGO_COMPANION_LINK="$COMPANION_LINK_BUNDLE" \
HUGO_COMPANION_NAME="$HUGO_E2E_COMPANION_NAME" \
HUGO_DEVICE_KIND="companion" \
HUGO_CLOUD_URL="$HUGO_BASE_URL" \
HUGO_DATA_DIR="$COMPANION_DATA_DIR" \
HUGO_WORKSPACE_DIR="$WORKSPACE_DIR" \
HUGO_ENV="$HUGO_ENV" \
OTEL_SDK_DISABLED="$COMPANION_OTEL_DISABLED" \
KMS_KEY_TOKENS="$COMPANION_KMS_KEY_TOKENS" \
  "$HUGOD_BIN" serve --listen "127.0.0.1:${COMPANION_PORT}" --socket none --data-dir "$COMPANION_DATA_DIR" \
  >"$COMPANION_LOG" 2>&1 &
COMPANION_PID=$!
unset COMPANION_KMS_KEY_TOKENS

log "Waiting up to ${HUGO_E2E_CONNECT_TIMEOUT_SEC}s for newly enrolled companion (${HUGO_E2E_COMPANION_NAME}) to connect to ${HUGO_BASE_URL}..."
CONNECTED=0
for _ in $(seq 1 "$HUGO_E2E_CONNECT_TIMEOUT_SEC"); do
  if ! kill -0 "$COMPANION_PID" 2>/dev/null; then
    echo "verify-live-companion-e2e: hugod companion process exited prematurely; see $COMPANION_LOG" >&2
    break
  fi
  DEV_LIST_RAW="$(curl -sS -m 10 -H "Authorization: Bearer ${USER_TOKEN}" "${HUGO_BASE_URL}/api/v1/devices" 2>/dev/null || true)"
  DEV_MATCH="$(python3 - "$HUGO_E2E_COMPANION_NAME" "$LINK_STARTED_ISO" "$EXISTING_DEVICE_IDS" "$DEV_LIST_RAW" <<'PYEOF'
import datetime, json, sys
want_name, started_iso, existing_raw, raw_json = sys.argv[1:5]
existing_ids = {line.strip() for line in existing_raw.splitlines() if line.strip()}
def parse_ts(s):
    if not s:
        return None
    try:
        return datetime.datetime.fromisoformat(s.replace("Z", "+00:00"))
    except Exception:
        return None
started_dt = parse_ts(started_iso)
try:
    raw = json.loads(raw_json) if raw_json.strip() else []
except Exception:
    sys.exit(0)
items = raw if isinstance(raw, list) else raw.get("items") or raw.get("devices") or []
for d in items:
    dev_id = str(d.get("id", "")).strip()
    if not dev_id or dev_id in existing_ids:
        continue
    if str(d.get("kind", "")).lower() != "companion" or d.get("revoked_at"):
        continue
    if d.get("name") != want_name:
        continue
    seen_dt = parse_ts(str(d.get("last_seen_at") or ""))
    if seen_dt is not None and (started_dt is None or seen_dt >= started_dt - datetime.timedelta(seconds=5)):
        print(json.dumps(d))
        sys.exit(0)
PYEOF
  )"
  if [ -n "$DEV_MATCH" ]; then
    printf '%s\n' "$DEV_MATCH" > "$ARTIFACTS_DIR/device.json"
    COMPANION_DEVICE_ID="$(printf '%s' "$DEV_MATCH" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')"
    CONNECTED=1
    break
  fi
  sleep 1
done

if [ "$CONNECTED" != "1" ]; then
  echo "verify-live-companion-e2e: companion did not register online within ${HUGO_E2E_CONNECT_TIMEOUT_SEC}s" >&2
  exit 1
fi
log "Companion connected online (device_id=${COMPANION_DEVICE_ID})."

# Stage 3 & 4: Run Playwright UI + Companion Task 1 & 2 + History + Billing spec.
log "Stage 3 & 4: Running Playwright Live Companion E2E spec (tests/e2e/specs/live-companion-e2e.spec.ts)"
PW_RC=0
HUGO_LIVE_COMPANION_E2E=1 \
PLAYWRIGHT_TEST_DIR="../e2e/specs" \
PLAYWRIGHT_BASE_URL="$HUGO_BASE_URL" \
HUGO_BASE_URL="$HUGO_BASE_URL" \
HUGO_E2E_ARTIFACTS_DIR="$ARTIFACTS_DIR" \
HUGO_E2E_USER_EMAIL="$HUGO_E2E_USER_EMAIL" \
HUGO_E2E_USER_PASSWORD="$HUGO_E2E_USER_PASSWORD" \
HUGO_E2E_USER_TOKEN="$USER_TOKEN" \
HUGO_E2E_COMPANION_NAME="$HUGO_E2E_COMPANION_NAME" \
HUGO_E2E_COMPANION_DEVICE_ID="$COMPANION_DEVICE_ID" \
HUGO_E2E_BOT_NAME="$HUGO_E2E_BOT_NAME" \
HUGO_E2E_WORKSPACE_DIR="$WORKSPACE_DIR" \
PLAYWRIGHT_JSON_OUTPUT="$ARTIFACTS_DIR/playwright-results.json" \
PLAYWRIGHT_HTML_OUTPUT="$ARTIFACTS_DIR/playwright-report" \
PLAYWRIGHT_ARTIFACTS_DIR="$ARTIFACTS_DIR/playwright-artifacts" \
  pnpm --filter playwright run e2e live-companion-e2e.spec.ts --project=chromium || PW_RC=$?

# Stage 5: Companion log audit + optional GCP Cloud Logging check + summary.json.
log "Stage 5: Auditing companion.log and emitting summary.json"
COMP_LOG_RC=0
validate_companion_log "$COMPANION_LOG" "$ARTIFACTS_DIR/companion-log-check.json" || COMP_LOG_RC=$?

GCP_STATUS="skipped"
GCP_RC=0
if [ "$HUGO_VERIFY_GCP_LOGS" = "1" ]; then
  if gcp_verify_clean_logs "$STARTED_AT" "$ARTIFACTS_DIR/gcp-clean-logs.txt"; then
    GCP_STATUS="passed"
  else
    GCP_STATUS="failed"
    GCP_RC=1
  fi
fi

OVERALL_OK=1
if [ "$PW_RC" -ne 0 ] || [ "$COMP_LOG_RC" -ne 0 ] || [ "$GCP_RC" -ne 0 ]; then
  OVERALL_OK=0
fi

FINISHED_AT="$(date -u +"%Y-%m-%dT%H:%M:%SZ")"
END_MS="$(python3 -c 'import time; print(int(time.time()*1000))')"
DURATION_MS="$((END_MS - START_MS))"

write_summary_json "$STARTED_AT" "$FINISHED_AT" "$DURATION_MS" "$VERSION_STR" \
  "$ARTIFACTS_DIR/account.json" "$ARTIFACTS_DIR/device.json" \
  "$ARTIFACTS_DIR/playwright-evidence.json" "$ARTIFACTS_DIR/companion-log-check.json" \
  "$GCP_STATUS" "$OVERALL_OK" "$ARTIFACTS_DIR/summary.json"
