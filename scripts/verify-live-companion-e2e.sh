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
HUGO_E2E_ARTIFACTS_DIR="${HUGO_E2E_ARTIFACTS_DIR:-artifacts/live-companion-e2e}"
HUGO_ADMIN_EMAIL="${HUGO_ADMIN_EMAIL:-admin}"
HUGO_ADMIN_PASSWORD="${HUGO_ADMIN_PASSWORD:-${HUGO_BOOTSTRAP_ADMIN_PASSWORD:-}}"
HUGO_ADMIN_TOKEN="${HUGO_ADMIN_TOKEN:-}"
HUGO_E2E_USER_EMAIL="${HUGO_E2E_USER_EMAIL:-live-companion-e2e@hugoai.smldev.net}"
HUGO_E2E_USER_PASSWORD="${HUGO_E2E_USER_PASSWORD:-}"
HUGO_E2E_USER_TOKEN="${HUGO_E2E_USER_TOKEN:-}"
HUGO_SIGNUP_SECRET="${HUGO_SIGNUP_SECRET:-}"
HUGO_E2E_BOT_NAME="${HUGO_E2E_BOT_NAME:-Muse Companion Validator}"
HUGO_E2E_COMPANION_NAME="${HUGO_E2E_COMPANION_NAME:-Live VM Companion}"
HUGO_HUGOD_BIN="${HUGO_HUGOD_BIN:-}"
HUGO_VERIFY_GCP_LOGS="${HUGO_VERIFY_GCP_LOGS:-0}"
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
  HUGO_E2E_ARTIFACTS_DIR         Output directory for summary.json, companion.log, screenshots
                                 (default: artifacts/live-companion-e2e)
  HUGO_ADMIN_EMAIL               Platform Admin login identifier (default: admin)
  HUGO_ADMIN_PASSWORD            Platform Admin password (or HUGO_BOOTSTRAP_ADMIN_PASSWORD)
  HUGO_ADMIN_TOKEN               Optional pre-minted Platform Admin bearer token
  HUGO_E2E_USER_EMAIL            Individual test account email (default: live-companion-e2e@hugoai.smldev.net)
  HUGO_E2E_USER_PASSWORD         Individual test account password
  HUGO_E2E_USER_TOKEN            Optional pre-minted individual user bearer token
  HUGO_SIGNUP_SECRET             Optional signup secret for POST /api/v1/auth/signup provisioning
  HUGO_E2E_BOT_NAME              Companion bot display name (default: Muse Companion Validator)
  HUGO_E2E_COMPANION_NAME        Companion device name (default: Live VM Companion)
  HUGO_HUGOD_BIN                 Optional prebuilt hugod binary path (defaults to `go build ./cmd/hugod`)
  HUGO_VERIFY_GCP_LOGS           Set to 1 to also run GCP Cloud Logging clean-log sweep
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

provision_individual_account() {
  local base_url="$1"
  python3 - "$base_url" "$ADMIN_TOKEN" "$HUGO_E2E_USER_EMAIL" "$HUGO_E2E_USER_PASSWORD" "$HUGO_SIGNUP_SECRET" "$USER_TOKEN" "$ARTIFACTS_DIR/account.json" <<'PYEOF'
import json, sys, urllib.request, urllib.error

base_url, admin_token, user_email, user_pw, signup_secret, existing_user_token, out_path = sys.argv[1:8]

def req_json(method, path, token="", payload=None):
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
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

# 1. Try existing individual user password login first (idempotent reuse).
if not user_token and user_pw:
    st, body = req_json("POST", "/api/v1/auth/password/login", payload={"identifier": user_email, "password": user_pw})
    if st in (200, 201) and body.get("access_token"):
        user_token = body["access_token"]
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

# 2. If user does not exist yet and signup secret is available, sign up cleanly.
#    Note: gen.SignupRequest uses camelCase fields (displayName, signupSecret) with DisallowUnknownFields.
if not user_token and signup_secret and user_pw:
    st, body = req_json("POST", "/api/v1/auth/signup", payload={
        "email": user_email,
        "password": user_pw,
        "displayName": "Live Companion E2E",
        "signupSecret": signup_secret,
    })
    if st in (200, 201) and body.get("access_token"):
        user_token = body["access_token"]

if not user_token:
    sys.stderr.write(
        "ERROR: Could not authenticate or provision individual E2E user. "
        "Provide HUGO_E2E_USER_PASSWORD (plus HUGO_SIGNUP_SECRET for first-time signup) or HUGO_E2E_USER_TOKEN.\n"
    )
    sys.exit(1)

# 3. Inspect /api/v1/me to confirm individual/personal account tenancy.
st_me, me = req_json("GET", "/api/v1/me", token=user_token)
if st_me != 200:
    sys.stderr.write(f"ERROR: GET /api/v1/me failed with HTTP {st_me}\n")
    sys.exit(1)

account_id = me.get("account_id") or (me.get("account") or {}).get("id") or ""
account_kind = me.get("account_kind") or (me.get("account") or {}).get("kind") or "personal"
membership_type = me.get("membership_type") or ("individual" if account_kind == "personal" else "member")
if membership_type != "individual" and account_kind != "personal":
    sys.stderr.write(
        f"ERROR: Account {account_id} is not an individual/personal account (kind={account_kind}, membership_type={membership_type})\n"
    )
    sys.exit(1)

# 4. When Platform Admin token is available, ensure the account is on an active personal plan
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
            st_patch, _ = req_json("PATCH", f"/api/v1/platform/orgs/{account_id}", token=admin_token, payload={"plan_id": plan_id})
            if st_patch in (200, 204):
                plan_assigned = plan_id

summary = {
    "account_id": account_id,
    "account_kind": account_kind,
    "membership_type": membership_type,
    "user_email": user_email,
    "plan_assigned": plan_assigned,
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
fatal_errors = []

for idx, line in enumerate(lines, start=1):
    low = line.lower()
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
    )):
        heartbeat_or_ready = True
    # Detect fatal/unhandled ERROR lines (structured JSON level:"ERROR" or text ERROR/panic/FATAL).
    if re.search(r'"level"\s*:\s*"(ERROR|FATAL)"', line) or re.search(r'\b(FATAL|panic:)\b', line):
        fatal_errors.append({"line": idx, "text": line.strip()[:240]})

passed = enrolled_or_connected and heartbeat_or_ready and len(fatal_errors) == 0
res = {
    "log_file": log_path,
    "line_count": len(lines),
    "enrolled_or_connected": enrolled_or_connected,
    "heartbeat_or_ready": heartbeat_or_ready,
    "error_count": len(fatal_errors),
    "errors": fatal_errors[:20],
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
for needle in ("hugo-companion-service", "us-central1", "99.95"):
    if needle not in t1:
        raise AssertionError(f"Task 1 output missing expected workspace fact {needle!r}")
check_leaks(t1, "task1")

for num in ("500", "99.75", "408"):
    if num not in t2:
        raise AssertionError(f"Task 2 output missing expected deterministic value {num!r}")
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

checks = {
    "account_provisioned": bool(acct.get("account_id")),
    "companion_connected": bool(dev.get("id")) and bool(pw_checks.get("ui_companion_connected", True)),
    "prompt_identity_interpolated": bool(pw_checks.get("prompt_identity_interpolated")),
    "task1_validated": bool(pw_checks.get("task1_validated")),
    "task2_validated": bool(pw_checks.get("task2_validated")),
    "history_persisted": bool(pw_checks.get("history_persisted")),
    "billing_metered": bool(pw_checks.get("billing_metered")),
    "companion_logs_clean": bool(clog.get("passed")),
    "gcp_logs_clean": True if gcp_status in ("skipped", "passed") else False,
}

all_ok = (overall_passed == "1") and all(checks.values())
summary = {
    "suite": "0- LIVE E2E Companion Validation (CR-039)",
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
{"level":"INFO","msg":"run.finished","status":"done"}
EOF
  validate_companion_log "$ARTIFACTS_DIR/companion.log" "$ARTIFACTS_DIR/companion-log-check.json"

  T1_SAMPLE="$(printf '## Engineering Brief\nI am %s. Service `hugo-companion-service` runs in `us-central1` with SLO availability 99.95%% across 1200 requests.\n' "$HUGO_E2E_BOT_NAME")"
  T2_SAMPLE="$(printf '## Release Readiness Checklist\n- Verify companion tunnel heartbeat\n- Verify prompt identity interpolation\n- Verify billing ledger metering\n\nDeterministic checks: latency sum = 500 ms, success rate = 99.75%%, product = 408.\n')"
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
    "prompt_identity_interpolated": true,
    "task1_validated": true,
    "task2_validated": true,
    "history_persisted": true,
    "billing_metered": true
  },
  "billing": {
    "usage_event_count": 3,
    "total_tokens": 1420,
    "billed_micros": 850,
    "jev_decision_dip_found": true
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

# Stage 1: Platform Admin login (when password provided) & Individual Account + Plan Provisioning.
log "Stage 1: Provisioning / authenticating individual account (${HUGO_E2E_USER_EMAIL}) with HuGo Inference + AUTO mode"
if [ -z "$ADMIN_TOKEN" ] && [ -n "$HUGO_ADMIN_PASSWORD" ]; then
  ADMIN_TOKEN="$(api_login_token "$HUGO_BASE_URL" "$HUGO_ADMIN_EMAIL" "$HUGO_ADMIN_PASSWORD" "" || true)"
fi
USER_TOKEN="$(provision_individual_account "$HUGO_BASE_URL")"

# Stage 2: Build/locate real hugod binary, enroll Companion, connect live tunnel on this VM.
log "Stage 2: Building & enrolling real hugod companion (${HUGO_E2E_COMPANION_NAME})"
if [ -n "$HUGO_HUGOD_BIN" ] && [ -x "$HUGO_HUGOD_BIN" ]; then
  HUGOD_BIN="$HUGO_HUGOD_BIN"
else
  HUGOD_BIN="$TMP_WORK/bin/hugod"
  mkdir -p "$TMP_WORK/bin"
  go build -o "$HUGOD_BIN" ./cmd/hugod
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

HUGO_COMPANION_LINK="$COMPANION_LINK_BUNDLE" \
HUGO_COMPANION_NAME="$HUGO_E2E_COMPANION_NAME" \
HUGO_DEVICE_KIND="companion" \
HUGO_CLOUD_URL="$HUGO_BASE_URL" \
HUGO_DATA_DIR="$COMPANION_DATA_DIR" \
HUGO_WORKSPACE_DIR="$WORKSPACE_DIR" \
HUGO_ENV="$HUGO_ENV" \
  "$HUGOD_BIN" serve --listen "127.0.0.1:${COMPANION_PORT}" --socket none --data-dir "$COMPANION_DATA_DIR" \
  >"$COMPANION_LOG" 2>&1 &
COMPANION_PID=$!

log "Waiting up to ${HUGO_E2E_CONNECT_TIMEOUT_SEC}s for newly enrolled companion (${HUGO_E2E_COMPANION_NAME}) to connect to ${HUGO_BASE_URL}..."
CONNECTED=0
for _ in $(seq 1 "$HUGO_E2E_CONNECT_TIMEOUT_SEC"); do
  if ! kill -0 "$COMPANION_PID" 2>/dev/null; then
    echo "verify-live-companion-e2e: hugod companion process exited prematurely; see $COMPANION_LOG" >&2
    break
  fi
  DEV_MATCH="$(curl -sS -m 10 -H "Authorization: Bearer ${USER_TOKEN}" "${HUGO_BASE_URL}/api/v1/devices" 2>/dev/null \
    | python3 - "$HUGO_E2E_COMPANION_NAME" "$LINK_STARTED_ISO" "$EXISTING_DEVICE_IDS" <<'PYEOF'
import datetime, json, sys
want_name, started_iso, existing_raw = sys.argv[1:4]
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
    raw = json.load(sys.stdin)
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
  pnpm --filter playwright run e2e -- live-companion-e2e.spec.ts --project=chromium || PW_RC=$?

# Stage 5: Companion log audit + optional GCP Cloud Logging check + summary.json.
log "Stage 5: Auditing companion.log and emitting summary.json"
COMP_LOG_RC=0
validate_companion_log "$COMPANION_LOG" "$ARTIFACTS_DIR/companion-log-check.json" || COMP_LOG_RC=$?

GCP_STATUS="skipped"
GCP_RC=0
if [ "$HUGO_VERIFY_GCP_LOGS" = "1" ]; then
  if python3 "$ROOT_DIR/scripts/stack/clean_logs_check.py" --env="$HUGO_ENV" >"$ARTIFACTS_DIR/gcp-clean-logs.txt" 2>&1; then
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
