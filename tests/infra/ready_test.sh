#!/usr/bin/env bash
# tests/infra/ready_test.sh — Verification suite for INF-READY (scripts/ready.sh,
# scripts/ready.d/00-core.sh, scripts/ready/schema.json, scripts/ready/validate.py,
# scripts/ready/doctor.sh, and make/stack/ready.mk).
#
# Runs hermetically without requiring a live container daemon so it always executes
# in CI's infra segment as well as locally.
set -euo pipefail

# Clear ambient HUGO config and secret env vars so a shell with config/local.env
# sourced cannot leak into hermetic readiness tests.
unset ENV HUGO_ENV HUGO_ENV_FILE READY_OUT READY_FILE READY_JSON_PATH READY_CHECKS_DIR \
  DOCTOR_READY_FILE DOCTOR_SKIP_READY DOCTOR_REQUIRE_READY VERTEX_MODELS_FILE RELEASE_JSON_FILE \
  HUGO_BASE_URL HUGO_API_URL HUGO_OTLP_URL READY_API_ME_URL READY_API_READYZ_URL \
  READY_REQUIRE_API_ME READY_REQUIRE_LIVE_ME READY_INSECURE \
  READY_POSTGRES_HOST READY_POSTGRES_PORT READY_POSTGRES_CMD \
  READY_REDIS_HOST READY_REDIS_PORT READY_REDIS_CMD READY_GCS_URL READY_MAILPIT_URL \
  READY_MIGRATE_CMD READY_HUGO_BIN READY_TF_OUTPUTS_JSON \
  DATABASE_URL POSTGRES_HOST POSTGRES_PORT POSTGRES_USER POSTGRES_PASSWORD POSTGRES_DB \
  REDIS_URL REDIS_HOST REDIS_PORT REDIS_TLS REDIS_TLS_CA_FILE REDIS_CA_CERT REDIS_CA_PEM REDIS_CA_B64 REDIS_TLS_INSECURE \
  FAKE_GCS_PORT MAILPIT_HTTP_PORT BLOBS_BUCKET RELEASES_BUCKET PLUGINS_BUCKET \
  SESSION_SIGNING_KEY BIFROST_ADMIN_KEY BIFROST_LOCAL_DEV_VK BIFROST_VK BIFROST_URL \
  INFERENCE_BIFROST_URL INFERENCE_BIFROST_VK BIFROST_VERTEX_VK \
  PROJECT PROJECT_ID GCP_PROJECT GCP_PROJECT_ID GOOGLE_CLOUD_PROJECT CLOUDSDK_CORE_PROJECT \
  IMPERSONATE_SA HUGO_IMPERSONATE_SA NO_IMPERSONATE GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT \
  TF_ENVS_DIR TF_OUTPUTS_JSON TF_OUTPUT_KEYS HUGO_K8S_NAMESPACE EXPECTED_VERSION HUGO_REPO_ROOT \
  HUGO_API_BASE_URL API_BASE_URL HUGO_TOKEN_ISSUER READY_UNRESOLVED_URL READY_CLOUD_UNRESOLVED \
  READY_CLOUD_FAKES READY_SKIP_CLOUD_FAKES HUGO_ALLOW_LOOPBACK_ISSUER READY_ENV \
  STUB_VERSION STUB_KUBECTL_PROXY STUB_KUBECTL_LOG STUB_KUBECTL_READYZ_BODY STUB_KUBECTL_HEALTHZ_VERSION \
  STUB_KUBECTL_PODS STUB_KUBECTL_JOB STUB_KUBECTL_WARN \
  HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY http_proxy https_proxy all_proxy no_proxy \
  BUILDINFO_ROOT BUILD_NUMBER GITHUB_RUN_NUMBER RELEASE_SHA COMMIT_HASH GITHUB_SHA \
  GIT_COMMON_DIR GIT_OBJECT_DIRECTORY GIT_ALTERNATE_OBJECT_DIRECTORIES \
  EDGE_BASE_DOMAIN EDGE_APP_URL EDGE_API_URL EDGE_OTLP_URL EDGE_CERT_NAME EDGE_TF_OUTPUTS_JSON \
  DOCKER_HOST DOCKER_CONTEXT ENV_FILE SECRETS_MANIFEST \
  GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE MAKEFLAGS MFLAGS MAKEOVERRIDES \
  GCLOUD_BIN KUBECTL_BIN TERRAFORM_BIN TF_BIN \
  READY_BUCKET_CMD READY_SECRETS_CMD READY_TOKEN_CMD READY_ME_OPENAPI_FILE READY_ALLOW_PLANNED \
  READY_ENV_CONFIG READY_SKIP_GCLOUD_CONFIG READY_SCHEMA SECRETS_MANIFEST \
  VERTEX_READY_FORCE VERTEX_READY_REPORT INFERENCE_VK_HEADER \
  KMS_KEY_DATA KMS_KEY_TOKENS BILLING_WEBHOOK_SECRET MAIL_INBOUND_SECRET HUGO_GOOGLE_OIDC_CLIENT_SECRET STORAGE_EMULATOR_HOST MAILPIT_UI_PORT \
  COMPOSE_PROJECT_NAME || true
export PYTHONDONTWRITEBYTECODE=1

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

TMPDIR_TEST="$(mktemp -d)"
STUB_PID=""
TLS_STUB_PID=""
cleanup() {
  for p in "$STUB_PID" "$TLS_STUB_PID"; do
    if [ -n "$p" ] && kill -0 "$p" 2>/dev/null; then
      kill "$p" 2>/dev/null || true
      wait "$p" 2>/dev/null || true
    fi
  done
  rm -rf "$TMPDIR_TEST"
}
trap cleanup EXIT

PASS_COUNT=0
FAIL_COUNT=0

pass() {
  PASS_COUNT=$((PASS_COUNT + 1))
  echo "PASS: $1"
}

fail() {
  FAIL_COUNT=$((FAIL_COUNT + 1))
  echo "FAIL: $1" >&2
  exit 1
}

# Build a real hugo CLI binary once for real token-mint AC testing.
HUGO_BIN="$TMPDIR_TEST/hugo"
"${GO:-go}" build -o "$HUGO_BIN" ./cmd/hugo

# Write hermetic multi-protocol local stub server (Ingress HTTP + /api/v1/me,
# Postgres SSLRequest wire responder, Redis RESP PING/AUTH responder with
# dynamic stop/start control, fake-gcs-server buckets, Mailpit /readyz).
cat >"$TMPDIR_TEST/stub_stack.py" <<'PYEOF'
import base64
import http.server
import json
import os
import socket
import socketserver
import sys
import threading

state_file = sys.argv[1]


class ReusableTCPServer(socketserver.ThreadingTCPServer):
    allow_reuse_address = True
    daemon_threads = True


class PostgresStubHandler(socketserver.BaseRequestHandler):
    def handle(self):
        try:
            data = self.request.recv(16)
            if len(data) >= 8 and data[4:8] == b"\x04\xd2\x16\x2f":
                # Standard PostgreSQL SSLRequest refusal ("N" = server alive, SSL not required)
                self.request.sendall(b"N")
            else:
                self.request.sendall(b"E")
        except OSError:
            pass


class RedisController:
    """Redis stub that stays bound while "stopped": it then hangs up on every client without a
    reply, so the port is never released to another process between stop and start."""

    def __init__(self, require_password: str = ""):
        self.require_password = require_password
        self.lock = threading.Lock()
        self.server = None
        self.thread = None
        self.port = 0
        self.stopped = threading.Event()

    def _make_handler(self):
        ctrl = self

        class RedisStubHandler(socketserver.BaseRequestHandler):
            def handle(self):
                if ctrl.stopped.is_set():
                    return
                authed = not bool(ctrl.require_password)
                self.request.settimeout(2.0)
                buf = b""
                try:
                    while True:
                        chunk = self.request.recv(4096)
                        if not chunk:
                            break
                        buf += chunk
                        if b"\r\n" not in buf:
                            continue
                        upper = buf.upper()
                        if b"AUTH" in upper:
                            if ctrl.require_password.encode("utf-8") in buf:
                                authed = True
                                self.request.sendall(b"+OK\r\n")
                            else:
                                self.request.sendall(b"-WRONGPASS invalid credentials\r\n")
                            buf = b""
                        if b"PING" in upper:
                            if not authed:
                                self.request.sendall(b"-NOAUTH Authentication required.\r\n")
                            else:
                                self.request.sendall(b"+PONG\r\n")
                            buf = b""
                            break
                except OSError:
                    pass

        return RedisStubHandler

    def start(self, port: int = 0):
        with self.lock:
            self.stopped.clear()
            if self.server is not None:
                return self.port
            srv = ReusableTCPServer(("127.0.0.1", port), self._make_handler())
            self.port = srv.server_address[1]
            self.server = srv
            self.thread = threading.Thread(target=srv.serve_forever, daemon=True)
            self.thread.start()
            return self.port

    def stop(self):
        self.stopped.set()

    def close(self):
        with self.lock:
            if self.server is None:
                return
            srv = self.server
            self.server = None
            srv.shutdown()
            srv.server_close()


pg_server = ReusableTCPServer(("127.0.0.1", 0), PostgresStubHandler)
pg_port = pg_server.server_address[1]
threading.Thread(target=pg_server.serve_forever, daemon=True).start()

redis_ctrl = RedisController()
redis_port = redis_ctrl.start(0)

BUCKETS = {"blobs", "releases", "plugins"}


class HttpStubHandler(http.server.BaseHTTPRequestHandler):
    def log_message(self, format, *args):
        return

    def _send(self, code: int, body: bytes, ctype: str = "application/json"):
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/_ready/ingress":
            self._send(200, b"ok\n", "text/plain")
            return
        # A healthy hugo-fakes behind the ingress (20-fakes.sh, 21-fakes-idp.sh, 21-fakes-providers.sh).
        # Header names are lowercase, as HTTP/2 through the ingress delivers them (GAP G-028).
        if self.path == "/_shim/fakes/healthz":
            body = b'{"service":"hugo-fakes","status":"ok"}'
            self.send_response(200)
            for name, value in (("content-type", "application/json"), ("content-length", str(len(body))),
                                ("x-hugo-version", os.environ["STUB_VERSION"]), ("x-hugo-commit", "abc123456"),
                                ("cache-control", "no-store")):
                self.send_header(name, value)
            self.end_headers()
            self.wfile.write(body)
            return
        if self.path == "/fake/llm/v1/models":
            self._send(200, b'{"object":"list","data":[{"id":"fake-fast"},{"id":"fake-smart"}]}')
            return
        if self.path == "/fake/idp/.well-known/openid-configuration":
            iss = f"http://{self.headers.get('Host', '')}/fake/idp"
            self._send(200, json.dumps({"issuer": iss, "jwks_uri": f"{iss}/jwks"}, separators=(",", ":")).encode())
            return
        if self.path in ("/fake/providers/fly/v1/apps/ready-probe/machines", "/fake/providers/e2b/sandboxes"):
            self._send(200, b"[]")
            return
        if self.path == "/readyz":
            self._send(200, b"ok\n", "text/plain")
            return
        if self.path in ("/cloud-readyz", "/cloud-readyz-stale"):
            version = os.environ["STUB_VERSION"] if self.path == "/cloud-readyz" else "0.0.0.1.0.stale"
            body = json.dumps({"status": "ok", "version": version, "checks": {"postgres": "ok", "redis": "ok"}}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Hugo-Version", version)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        if self.path == "/cloud-readyz-down":
            self._send(503, json.dumps({"status": "not_ready", "checks": {"postgres": "failed", "redis": "ok"}}).encode())
            return
        if self.path in ("/edge-api/api/v1/me", "/edge-api-loopback/api/v1/me"):
            # Cloud API host: accepts only tokens whose issuer is the app URL, never the API URL.
            # The loopback variant is a local CI harness whose app URL is this stub's own origin.
            want_iss = "https://app.dev.hugo.example"
            if self.path.startswith("/edge-api-loopback/"):
                want_iss = f"http://127.0.0.1:{self.server.server_address[1]}"
            auth = self.headers.get("Authorization", "")
            parts = auth[len("Bearer "):].strip().split(".") if auth.startswith("Bearer ") else []
            if len(parts) != 3:
                self._send(401, json.dumps({"error": "missing bearer"}).encode())
                return
            claims = json.loads(base64.urlsafe_b64decode(parts[1] + "=" * (-len(parts[1]) % 4)))
            if claims.get("iss") != want_iss:
                self._send(401, json.dumps({"error": "bad issuer"}).encode())
                return
            self._send(200, json.dumps({"account": claims.get("acct")}).encode())
            return
        if self.path == "/api/v1/me-planned-501":
            self._send(
                501,
                json.dumps({"code": "not_implemented", "status": 501, "x-ticket": "AUTH-ENFORCER"}).encode(),
                "application/problem+json",
            )
            return
        if self.path == "/api/v1/me-bad-501":
            self._send(501, b"not implemented", "text/plain")
            return
        if self.path == "/api/v1/me-html":
            self._send(200, b"<!doctype html><title>hugo-web</title>", "text/html; charset=utf-8")
            return
        if self.path == "/api/v1/me-json-list":
            self._send(200, b"[]")
            return
        if self.path == "/api/v1/me-401":
            self._send(401, json.dumps({"error": "unauthorized"}).encode())
            return
        if self.path == "/api/v1/me-403":
            self._send(403, json.dumps({"error": "forbidden"}).encode())
            return
        if self.path == "/api/v1/info":
            self._send(200, json.dumps({"version": "1.0.0"}).encode())
            return
        if self.path.startswith("/storage/v1/b/"):
            bname = self.path[len("/storage/v1/b/"):].split("?", 1)[0].strip("/")
            if bname in BUCKETS:
                self._send(200, json.dumps({"kind": "storage#bucket", "name": bname}).encode())
            else:
                self._send(404, json.dumps({"error": "not found"}).encode())
            return
        if self.path == "/api/v1/me":
            auth = self.headers.get("Authorization", "")
            if not auth.startswith("Bearer "):
                self._send(401, json.dumps({"error": "missing bearer"}).encode())
                return
            tok = auth[len("Bearer "):].strip()
            parts = tok.split(".")
            if len(parts) != 3:
                self._send(401, json.dumps({"error": "malformed jwt"}).encode())
                return
            pad = "=" * (-len(parts[1]) % 4)
            claims = json.loads(base64.urlsafe_b64decode(parts[1] + pad))
            if claims.get("acct") != "acme" or claims.get("token_use") != "test_session":
                self._send(403, json.dumps({"error": "bad claims"}).encode())
                return
            self._send(200, json.dumps({"account": "acme", "ok": True}).encode())
            return
        self._send(404, b'{"error":"not found"}')

    def do_POST(self):
        if self.path == "/admin/redis/stop":
            redis_ctrl.stop()
            self._send(200, b'{"redis":"stopped"}')
            return
        if self.path == "/admin/redis/start":
            redis_ctrl.start(redis_port)
            self._send(200, json.dumps({"redis": "started", "port": redis_port}).encode())
            return
        self._send(404, b'{"error":"not found"}')


http_server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), HttpStubHandler)
http_port = http_server.server_address[1]

with open(state_file, "w", encoding="utf-8") as fh:
    json.dump({"http_port": http_port, "pg_port": pg_port, "redis_port": redis_port}, fh)

http_server.serve_forever()
PYEOF

STUB_VERSION="$(bash "$ROOT/scripts/buildinfo.sh" --version)"
export STUB_VERSION
STATE_FILE="$TMPDIR_TEST/ports.json"
python3 "$TMPDIR_TEST/stub_stack.py" "$STATE_FILE" &
STUB_PID=$!

for _ in $(seq 1 50); do
  [ -s "$STATE_FILE" ] && break
  sleep 0.1
done
[ -s "$STATE_FILE" ] || fail "stub stack failed to start"

HTTP_PORT="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["http_port"])' "$STATE_FILE")"
PG_PORT="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["pg_port"])' "$STATE_FILE")"
REDIS_PORT="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["redis_port"])' "$STATE_FILE")"

# The local-required secret keys of scripts/secrets/manifest.yaml, read with PyYAML when it is
# installed and with a stdlib reader of the manifest's `- key:` / `required_in:` lists otherwise.
MANIFEST_KEYS_PY="$TMPDIR_TEST/manifest_keys.py"
cat >"$MANIFEST_KEYS_PY" <<'PYEOF'
import re


def local_required_keys(path):
    text = open(path, encoding="utf-8").read()
    try:
        import yaml
    except ImportError:
        keys, key, in_required, item_indent = [], None, False, None
        for line in text.splitlines():
            m = re.match(r"^(\s*)- key:\s*(\S+)", line)
            if m:
                key, in_required, item_indent = m.group(2), False, len(m.group(1)) + 2
                continue
            if key is None or not line.strip() or line.lstrip().startswith("#"):
                continue
            indent = len(line) - len(line.lstrip())
            field = re.match(r"^\s*([A-Za-z_]+):", line)
            if field and indent == item_indent:
                in_required = field.group(1) == "required_in"
                continue
            item = re.match(r"^\s*-\s*(\S+)\s*$", line)
            if in_required and item and item.group(1) == "local" and key not in keys:
                keys.append(key)
        return keys
    cfg = yaml.safe_load(text)
    return [e["key"] for e in cfg["secrets"] if "local" in (e.get("required_in") or [])]
PYEOF

# Generate a fixture config/local.env with every local-required secret from manifest.yaml.
FIXTURE_ENV="$TMPDIR_TEST/local.env"
python3 - "$ROOT/scripts/secrets/manifest.yaml" "$FIXTURE_ENV" "$PG_PORT" "$REDIS_PORT" "$TMPDIR_TEST" <<'PYEOF'
import secrets
import sys

manifest_path, out_path, pg_port, redis_port, helper_dir = sys.argv[1:6]
sys.path.insert(0, helper_dir)
from manifest_keys import local_required_keys

lines = [
    f"POSTGRES_PORT={pg_port}",
    f"REDIS_PORT={redis_port}",
]
for key in local_required_keys(manifest_path):
    lines.append(f"{key}={secrets.token_hex(32)}")
with open(out_path, "w", encoding="utf-8") as fh:
    fh.write("\n".join(lines) + "\n")
PYEOF

# Create an isolated ready.d directory containing 00-core.sh plus a sample drop-in
# to prove scripts/ready.sh discovers and merges all scripts in scripts/ready.d/.
ISOLATED_READY_D="$TMPDIR_TEST/ready.d"
mkdir -p "$ISOLATED_READY_D"
ln -s "$ROOT/scripts/ready.d/00-core.sh" "$ISOLATED_READY_D/00-core.sh"
cat >"$ISOLATED_READY_D/90-extra.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '{"id":"extra-dropin","ok":true,"status":"ok","detail":"sample drop-in passed for env %s","fix":""}\n' "${ENV:-local}"
EOF
chmod +x "$ISOLATED_READY_D/90-extra.sh"

# Stub migrate status helper matching `hugo-cloud migrate status` output.
STUB_MIGRATE="$TMPDIR_TEST/migrate-status.sh"
cat >"$STUB_MIGRATE" <<'EOF'
#!/usr/bin/env bash
echo "migrations: 3 applied, 0 pending"
exit 0
EOF
chmod +x "$STUB_MIGRATE"

# getMe OpenAPI fixtures, so token-mint tests do not depend on the live api/openapi/paths/me.yaml
# status (AUTH-ENFORCER flips it from planned to implemented).
ME_PLANNED_YAML="$TMPDIR_TEST/me-planned.yaml"
ME_IMPLEMENTED_YAML="$TMPDIR_TEST/me-implemented.yaml"
for me_status in planned implemented; do
  cat >"$TMPDIR_TEST/me-${me_status}.yaml" <<EOF
/api/v1/me:
  get:
    operationId: getMe
    x-status: ${me_status}
    x-ticket: AUTH-ENFORCER
EOF
done

# Cloud tool stubs. Every ENV!=local run goes through run_cloud_env so it never reaches a real
# gcloud, kubectl, terraform, Terraform env dir or developer dotenv.
MISSING_BIN="$TMPDIR_TEST/no-such-tool"
EMPTY_TF_ENVS_DIR="$TMPDIR_TEST/tf-envs-empty"
mkdir -p "$EMPTY_TF_ENVS_DIR"
CLOUD_ENV_FILE="$TMPDIR_TEST/cloud.env"
: >"$CLOUD_ENV_FILE"
GCLOUD_LOG="$TMPDIR_TEST/gcloud.log"
: >"$GCLOUD_LOG"

STUB_TERRAFORM="$TMPDIR_TEST/stub-terraform.sh"
printf '#!/usr/bin/env bash\necho "terraform must not run in ready tests" >&2\nexit 1\n' >"$STUB_TERRAFORM"
chmod +x "$STUB_TERRAFORM"

STUB_GCLOUD="$TMPDIR_TEST/stub-gcloud.sh"
cat >"$STUB_GCLOUD" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$STUB_GCLOUD_LOG"
case "$*" in
  *"secrets versions access latest"*)
    if [ "${STUB_GCLOUD_SM_FAIL:-0}" = "1" ]; then
      echo "PERMISSION_DENIED" >&2
      exit 1
    fi
    printf '0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef'
    exit 0
    ;;
  *"secrets versions describe latest"*)
    # STUB_GCLOUD_SM_LATEST: ok (latest ENABLED), disabled (latest DISABLED, as after a rotation
    # rollback that left only an older version enabled), denied, notfound.
    case "${STUB_GCLOUD_SM_LATEST:-ok}" in
      denied)
        echo "ERROR: (gcloud.secrets.versions.describe) PERMISSION_DENIED: Permission 'secretmanager.versions.get' denied. access_token=StubAccessTok123" >&2
        exit 1
        ;;
      notfound)
        echo "ERROR: (gcloud.secrets.versions.describe) NOT_FOUND: Secret Version [latest] not found." >&2
        exit 1
        ;;
      disabled)
        echo "DISABLED"
        exit 0
        ;;
    esac
    echo "ENABLED"
    exit 0
    ;;
  *"storage buckets describe"*)
    echo "bucket-ok"
    exit 0
    ;;
esac
exit 0
EOF
chmod +x "$STUB_GCLOUD"

# kubectl: the migrate hook Job is gone (deleted after success) unless STUB_KUBECTL_JOB holds its
# "<succeeded>\t<app.kubernetes.io/version>" jsonpath output; `get --raw` serves the api
# Service/pod /readyz through the API server proxy. STUB_KUBECTL_PROXY: ok (Service proxy works),
# svc-fail (only the pod proxy works), pod-down (only the Service proxy works), down (every proxy
# returns 503). STUB_KUBECTL_PODS=ready
# lists hugo-cloud-api-7f9c-abcde as Ready ("name\tdeletionTimestamp\tversion label\tReady"
# rows); =rollout lists, before it, a Ready pod of an older version and a terminating Ready pod,
# whose /readyz answers with the stale version; otherwise the pod list is empty. readyReplicas is
# always reported >=1 so tests prove it is never trusted. STUB_KUBECTL_WARN=1 writes a client
# warning to stderr on every call. Every call is logged to STUB_KUBECTL_LOG.
# STUB_KUBECTL_READYZ_BODY replaces the /readyz body; /healthz answers HealthInfo with
# STUB_KUBECTL_HEALTHZ_VERSION when set, else 404.
KUBECTL_LOG="$TMPDIR_TEST/kubectl.log"
: >"$KUBECTL_LOG"
STUB_KUBECTL="$TMPDIR_TEST/stub-kubectl.sh"
cat >"$STUB_KUBECTL" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "${STUB_KUBECTL_LOG:-/dev/null}"
[ "${STUB_KUBECTL_WARN:-0}" != "1" ] || echo 'Warning: kubectl client version skew exceeds the supported minor version' >&2
readyz_body() {
  if [ -n "${STUB_KUBECTL_READYZ_BODY:-}" ]; then
    printf '%s' "$STUB_KUBECTL_READYZ_BODY"
  else
    printf '{"status":"ok","version":"%s","checks":{"postgres":"ok","redis":"ok"}}' "$STUB_VERSION"
  fi
}
case "$*" in
  *"get job hugo-cloud-migrate"*)
    if [ -n "${STUB_KUBECTL_JOB:-}" ]; then
      printf '%b' "$STUB_KUBECTL_JOB"
      exit 0
    fi
    echo 'Error from server (NotFound): jobs.batch "hugo-cloud-migrate" not found' >&2
    exit 1
    ;;
  *"get --raw /api/v1/namespaces/hugo/services/"*"hugo-cloud-api:8080/proxy/readyz")
    case "${STUB_KUBECTL_PROXY:-ok}" in
      ok|pod-down) readyz_body; exit 0 ;;
      down) echo 'Error from server (ServiceUnavailable): the server is currently unable to handle the request' >&2; exit 1 ;;
      *) echo 'Error from server (NotFound): services "hugo-cloud-api" not found' >&2; exit 1 ;;
    esac
    ;;
  *"get pods -l app.kubernetes.io/name=hugo-cloud-api"*)
    case "${STUB_KUBECTL_PODS:-}" in
      ready)
        printf 'hugo-cloud-api-6d2b-zzzzz\t\t%s\tFalse\n' "$STUB_VERSION"
        printf 'hugo-cloud-api-7f9c-abcde\t\t%s\tTrue\n' "$STUB_VERSION"
        ;;
      rollout)
        printf 'hugo-cloud-api-5a1a-oldxx\t\t0.0.0.1.0\tTrue\n'
        printf 'hugo-cloud-api-4b4b-termx\t2026-12-11T10:00:00Z\t%s\tTrue\n' "$STUB_VERSION"
        printf 'hugo-cloud-api-7f9c-abcde\t\t%s\tTrue\n' "$STUB_VERSION"
        ;;
    esac
    exit 0
    ;;
  *"get --raw /api/v1/namespaces/hugo/pods/hugo-cloud-api-"*":8080/proxy/readyz")
    case "$*" in
      *"/pods/hugo-cloud-api-7f9c-abcde:"*) ;;
      *) printf '{"status":"ok","version":"0.0.0.1.0","checks":{"postgres":"ok","redis":"ok"}}'; exit 0 ;;
    esac
    case "${STUB_KUBECTL_PROXY:-ok}" in
      down|pod-down)
        echo 'Error from server (ServiceUnavailable): {"status":"not_ready","checks":{"postgres":"failed"}}' >&2
        exit 1
        ;;
    esac
    readyz_body
    exit 0
    ;;
  *"get --raw /api/v1/namespaces/hugo/"*"hugo-cloud-api"*":8080/proxy/healthz")
    if [ -n "${STUB_KUBECTL_HEALTHZ_VERSION:-}" ]; then
      printf '{"service":"hugo-cloud-api","version":"%s"}' "$STUB_KUBECTL_HEALTHZ_VERSION"
      exit 0
    fi
    echo 'Error from server (NotFound): the server could not find the requested resource' >&2
    exit 1
    ;;
  *"exec "*)
    echo "exec is not available in the distroless hugo-cloud image" >&2
    exit 126
    ;;
  *"get deployment hugo-cloud-api"*)
    printf '2'
    exit 0
    ;;
esac
exit 0
EOF
chmod +x "$STUB_KUBECTL"

# Common environment for an ENV!=local run: isolated Terraform dir, tool binaries, dotenv and
# config/env yaml. Callers override any of these by setting the variable before the call.
run_cloud_env() {
  local cloud_env="$1"
  shift
  ENV="$cloud_env" \
  HUGO_ENV="$cloud_env" \
  HUGO_ENV_FILE="${HUGO_ENV_FILE:-$CLOUD_ENV_FILE}" \
  READY_ENV_CONFIG="${READY_ENV_CONFIG:-$TMPDIR_TEST/no-env-config.yaml}" \
  TF_ENVS_DIR="${TF_ENVS_DIR:-$EMPTY_TF_ENVS_DIR}" \
  TERRAFORM_BIN="${TERRAFORM_BIN:-$STUB_TERRAFORM}" \
  TF_BIN="${TF_BIN:-$STUB_TERRAFORM}" \
  GCLOUD_BIN="${GCLOUD_BIN:-$STUB_GCLOUD}" \
  KUBECTL_BIN="${KUBECTL_BIN:-$STUB_KUBECTL}" \
  STUB_KUBECTL_LOG="${STUB_KUBECTL_LOG:-$KUBECTL_LOG}" \
  STUB_GCLOUD_LOG="${STUB_GCLOUD_LOG:-$GCLOUD_LOG}" \
  READY_SKIP_GCLOUD_CONFIG=1 \
  READY_HUGO_BIN="$HUGO_BIN" \
  READY_ME_OPENAPI_FILE="${READY_ME_OPENAPI_FILE:-$ME_PLANNED_YAML}" \
  "$@"
}

# Common environment for invoking make ready / make doctor against the hermetic stack.
run_ready_env() {
  ENV="${1:-local}" \
  HUGO_ENV="${1:-local}" \
  HUGO_ENV_FILE="${HUGO_ENV_FILE:-$FIXTURE_ENV}" \
  READY_ME_OPENAPI_FILE="${READY_ME_OPENAPI_FILE:-$ME_PLANNED_YAML}" \
  HUGO_BASE_URL="http://127.0.0.1:${HTTP_PORT}" \
  READY_CHECKS_DIR="$ISOLATED_READY_D" \
  READY_POSTGRES_HOST="127.0.0.1" \
  READY_POSTGRES_PORT="$PG_PORT" \
  READY_REDIS_HOST="127.0.0.1" \
  READY_REDIS_PORT="$REDIS_PORT" \
  READY_GCS_URL="http://127.0.0.1:${HTTP_PORT}" \
  READY_MAILPIT_URL="http://127.0.0.1:${HTTP_PORT}" \
  READY_MIGRATE_CMD="$STUB_MIGRATE" \
  READY_HUGO_BIN="$HUGO_BIN" \
  READY_API_ME_URL="${READY_API_ME_URL:-http://127.0.0.1:${HTTP_PORT}/api/v1/me}" \
  READY_REQUIRE_API_ME="1" \
  "${@:2}"
}

# doctor.sh reading a given ready.json, hermetic: ready.sh never runs, the host Docker daemon and
# slow CLIs are never reached (instant version stubs; the stub docker lists no Compose containers),
# and no workspace config/local.env, vertex-models.json or dist/release.json is read.
# Usage: run_doctor [VAR=value ...] -- <doctor.sh args>; VAR=value pairs override the defaults.
DOCTOR_FAST_BIN="$TMPDIR_TEST/doctor-fast-bin"
mkdir -p "$DOCTOR_FAST_BIN"
for _stub_tool in docker gcloud flutter kubectl helm terraform node pnpm; do
  printf '#!/usr/bin/env bash\ncase "${1:-}" in --version|version) echo "%s 0.0.0-stub" ;; esac\nexit 0\n' \
    "$_stub_tool" >"$DOCTOR_FAST_BIN/$_stub_tool"
  chmod +x "$DOCTOR_FAST_BIN/$_stub_tool"
done
run_doctor() {
  local overrides=()
  while [ "$#" -gt 0 ] && [ "$1" != "--" ]; do
    overrides+=("$1")
    shift
  done
  [ "${1:-}" != "--" ] || shift
  env -u DOCKER_HOST -u DOCKER_CONTEXT \
    PATH="$DOCTOR_FAST_BIN:$PATH" \
    ENV=local HUGO_ENV=local \
    COMPOSE_PROJECT_NAME="hugo-ready-test-doctor-$$" \
    DOCTOR_SKIP_READY=1 \
    HUGO_ENV_FILE="$TMPDIR_TEST/doctor-no-local.env" \
    RELEASE_JSON_FILE="$TMPDIR_TEST/doctor-no-release.json" \
    VERTEX_MODELS_FILE="$TMPDIR_TEST/doctor-no-vertex.json" \
    ${overrides[@]+"${overrides[@]}"} \
    bash "$ROOT/scripts/ready/doctor.sh" "$@"
}

# ---------------------------------------------------------------------------
# AC1: Given the local stack is up, when `make ready` runs, `ready.json`
# conforms to `scripts/ready/schema.json`, has `ok: true`, and has one
# passing entry per matrix row.
# ---------------------------------------------------------------------------
test_AC1_local_stack_up_writes_valid_ready_json_ok_true() {
  local out="$TMPDIR_TEST/ac1-ready.json"
  local rc=0
  run_ready_env local make -s ready READY_OUT="$out" || rc=$?
  [ "$rc" -eq 0 ] || fail "AC1: make ready exited $rc (expected 0)"
  [ -f "$out" ] || fail "AC1: ready.json was not written"

  python3 "$ROOT/scripts/ready/validate.py" "$out" "$ROOT/scripts/ready/schema.json" \
    || fail "AC1: ready.json failed schema validation"

  local expected_ver
  expected_ver="$(bash "$ROOT/scripts/buildinfo.sh" --version)"

  python3 - "$out" "$expected_ver" <<'PYEOF'
import json
import sys

doc = json.load(open(sys.argv[1], encoding="utf-8"))
expected_ver = sys.argv[2]

assert doc["env"] == "local", f"unexpected env: {doc['env']}"
assert doc["version"] == expected_ver, f"version mismatch: {doc['version']} != {expected_ver}"
assert doc["ok"] is True, f"expected ok=true, got {doc}"

by_id = {c["id"]: c for c in doc["checks"]}
required_rows = [
    "ingress",
    "postgres",
    "redis",
    "bucket-blobs",
    "bucket-releases",
    "bucket-plugins",
    "mail",
    "migrations",
    "secrets",
    "token-mint",
    "extra-dropin",
]
assert len(by_id) == len(doc["checks"]), "duplicate check ids detected"
for row in required_rows:
    assert row in by_id, f"missing matrix row {row}"
    assert by_id[row]["ok"] is True, f"row {row} not ok: {by_id[row]}"
    assert by_id[row]["status"] in ("ok", "200", "minted"), f"unexpected status for {row}: {by_id[row]}"
assert "/api/v1/me returned 200" in by_id["token-mint"]["detail"], by_id["token-mint"]
PYEOF

  # A fully configured prod run verifies every core dependency (stubbed gcloud and direct
  # Postgres/Redis probes); only mail and token-mint are out of scope outside local.
  local prod_out="$TMPDIR_TEST/ac1-prod-ready.json"
  : >"$GCLOUD_LOG"
  PROJECT="hugo-prod-proj1" \
    BLOBS_BUCKET="hugo-prod-proj1-blobs" \
    RELEASES_BUCKET="hugo-prod-proj1-releases" \
    PLUGINS_BUCKET="hugo-prod-proj1-plugins" \
    HUGO_BASE_URL="https://app.prod.hugo.example" \
    HUGO_API_URL="https://api.prod.hugo.example" \
    HUGO_OTLP_URL="https://otlp.prod.hugo.example" \
    READY_CHECKS_DIR="$ISOLATED_READY_D" \
    READY_POSTGRES_HOST="127.0.0.1" \
    READY_POSTGRES_PORT="$PG_PORT" \
    READY_REDIS_HOST="127.0.0.1" \
    READY_REDIS_PORT="$REDIS_PORT" \
    READY_MIGRATE_CMD="$STUB_MIGRATE" \
    run_cloud_env prod bash "$ROOT/scripts/ready.sh" --env prod --out "$prod_out" \
    || fail "AC1: configured ENV=prod run failed: $(cat "$prod_out" 2>/dev/null)"
  python3 "$ROOT/scripts/ready/validate.py" "$prod_out" "$ROOT/scripts/ready/schema.json"
  python3 - "$prod_out" "$GCLOUD_LOG" <<'PYEOF'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["env"] == "prod" and doc["ok"] is True, doc
by_id = {c["id"]: c for c in doc["checks"]}
for cid in ("postgres", "redis", "bucket-blobs", "bucket-releases", "bucket-plugins", "migrations", "secrets"):
    assert by_id[cid]["ok"] is True and by_id[cid]["status"] == "ok", by_id[cid]
assert by_id["mail"]["ok"] is True and by_id["mail"]["status"] == "skipped"
assert by_id["token-mint"]["ok"] is True and by_id["token-mint"]["status"] == "skipped"
log = open(sys.argv[2], encoding="utf-8").read()
assert "gs://hugo-prod-proj1-blobs" in log and "--project=hugo-prod-proj1" in log, log
assert "secrets versions describe latest --secret=" in log and "--project hugo-prod-proj1" in log, log
PYEOF

  pass "test_AC1_local_stack_up_writes_valid_ready_json_ok_true"
}

# ---------------------------------------------------------------------------
# AC1 (prod, negative): ENV=prod with no project, buckets, database, Redis, gcloud or kubectl
# must fail closed on every core dependency; none of them may report ok/skipped.
# ---------------------------------------------------------------------------
test_AC1_unconfigured_prod_fails_closed() {
  local out="$TMPDIR_TEST/ac1-prod-unconfigured.json"
  local rc=0
  READY_CHECKS_DIR="$ISOLATED_READY_D" \
    GCLOUD_BIN="$MISSING_BIN" \
    KUBECTL_BIN="$MISSING_BIN" \
    run_cloud_env prod bash "$ROOT/scripts/ready.sh" --env prod --out "$out" || rc=$?
  [ "$rc" -eq 1 ] || fail "AC1-neg: unconfigured ENV=prod exited $rc (expected 1)"
  python3 "$ROOT/scripts/ready/validate.py" "$out" "$ROOT/scripts/ready/schema.json"
  python3 - "$out" <<'PYEOF'
import json, sys
raw = open(sys.argv[1], encoding="utf-8").read()
assert "Traceback" not in raw, raw
doc = json.loads(raw)
assert doc["ok"] is False, doc
by_id = {c["id"]: c for c in doc["checks"]}
expected = {
    "postgres": "unverified",
    "redis": "unverified",
    "bucket-blobs": "missing-config",
    "bucket-releases": "missing-config",
    "bucket-plugins": "missing-config",
    "migrations": "missing-tool",
    "secrets": "missing-project",
}
for cid, status in expected.items():
    c = by_id[cid]
    assert c["ok"] is False and c["status"] == status, c
    assert c["fix"], c
PYEOF

  # gcloud present but missing, with the project and buckets resolved: buckets and secrets
  # report missing-tool (never a raw FileNotFoundError traceback).
  local out_tool="$TMPDIR_TEST/ac1-prod-no-gcloud.json"
  rc=0
  PROJECT="hugo-prod-proj1" \
    BLOBS_BUCKET="b1" RELEASES_BUCKET="b2" PLUGINS_BUCKET="b3" \
    READY_CHECKS_DIR="$ISOLATED_READY_D" \
    GCLOUD_BIN="$MISSING_BIN" \
    run_cloud_env prod bash "$ROOT/scripts/ready.sh" --env prod --out "$out_tool" || rc=$?
  [ "$rc" -eq 1 ] || fail "AC1-neg: ENV=prod without gcloud exited $rc (expected 1)"
  python3 - "$out_tool" <<'PYEOF'
import json, sys
raw = open(sys.argv[1], encoding="utf-8").read()
assert "Traceback" not in raw, raw
by_id = {c["id"]: c for c in json.loads(raw)["checks"]}
for cid in ("bucket-blobs", "bucket-releases", "bucket-plugins", "secrets"):
    assert by_id[cid]["ok"] is False and by_id[cid]["status"] == "missing-tool", by_id[cid]
for cid in ("postgres", "redis", "migrations"):
    assert by_id[cid]["ok"] is True, by_id[cid]
PYEOF

  # gcloud auth/IAM failures are reported as gcloud-error (redacted stderr), distinct from
  # missing secret versions.
  local out_denied="$TMPDIR_TEST/ac1-prod-sm-denied.json"
  rc=0
  PROJECT="hugo-prod-proj1" STUB_GCLOUD_SM_LATEST=denied \
    READY_CHECKS_DIR="$ISOLATED_READY_D" \
    run_cloud_env prod bash "$ROOT/scripts/ready.sh" --env prod --out "$out_denied" || rc=$?
  [ "$rc" -eq 1 ] || fail "AC1-neg: Secret Manager PERMISSION_DENIED exited $rc (expected 1)"
  python3 "$ROOT/scripts/ready/validate.py" "$out_denied" "$ROOT/scripts/ready/schema.json"
  python3 - "$out_denied" <<'PYEOF'
import json, sys
raw = open(sys.argv[1], encoding="utf-8").read()
assert "StubAccessTok123" not in raw, raw
c = {x["id"]: x for x in json.loads(raw)["checks"]}["secrets"]
assert c["ok"] is False and c["status"] == "gcloud-error", c
assert "PERMISSION_DENIED" in c["detail"] and "access_token=[REDACTED]" in c["detail"], c
PYEOF

  # A secret with no versions, or whose versions/latest is DISABLED (an older ENABLED version does
  # not help: runtime readers access latest), is missing.
  local sm_case out_sm
  for sm_case in notfound:no-versions disabled:"latest version DISABLED"; do
    out_sm="$TMPDIR_TEST/ac1-prod-sm-${sm_case%%:*}.json"
    rc=0
    PROJECT="hugo-prod-proj1" STUB_GCLOUD_SM_LATEST="${sm_case%%:*}" \
      READY_CHECKS_DIR="$ISOLATED_READY_D" \
      run_cloud_env prod bash "$ROOT/scripts/ready.sh" --env prod --out "$out_sm" || rc=$?
    [ "$rc" -eq 1 ] || fail "AC1-neg: Secret Manager ${sm_case%%:*} exited $rc (expected 1)"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["secrets"]; assert c["ok"] is False and c["status"]=="missing" and "versions/latest not ENABLED" in c["detail"] and sys.argv[2].replace("-", " ") in c["detail"], c' "$out_sm" "${sm_case#*:}"
  done

  pass "test_AC1_unconfigured_prod_fails_closed"
}

# ---------------------------------------------------------------------------
# AC2: Given Redis is stopped, when `make ready` runs, it exits 1, `ready.json`
# marks `redis` failed with the probe error (with secrets/passwords scrubbed),
# and `make doctor` prints the exact restart command.
# ---------------------------------------------------------------------------
test_AC2_redis_stopped_exits_1_marks_redis_failed_and_doctor_prints_restart() {
  local out="$TMPDIR_TEST/ac2-ready.json"

  # Stop the stub Redis service.
  curl -fsS -X POST "http://127.0.0.1:${HTTP_PORT}/admin/redis/stop" >/dev/null

  local rc=0
  REDIS_URL="redis://:TopSecretRedisPass99@127.0.0.1:${REDIS_PORT}/0" \
    run_ready_env local make -s ready READY_OUT="$out" || rc=$?
  [ "$rc" -ne 0 ] || fail "AC2: make ready exited 0 while Redis was stopped (expected 1)"
  [ -f "$out" ] || fail "AC2: ready.json was not written on failure"

  # Check direct scripts/ready.sh exit code is strictly 1.
  local direct_rc=0
  REDIS_URL="redis://:TopSecretRedisPass99@127.0.0.1:${REDIS_PORT}/0" \
    run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$out" || direct_rc=$?
  [ "$direct_rc" -eq 1 ] || fail "AC2: scripts/ready.sh exited $direct_rc (expected 1)"

  python3 "$ROOT/scripts/ready/validate.py" "$out" "$ROOT/scripts/ready/schema.json" \
    || fail "AC2: failing ready.json failed schema validation"

  python3 - "$out" <<'PYEOF'
import json
import sys

raw = open(sys.argv[1], encoding="utf-8").read()
assert "TopSecretRedisPass99" not in raw, "secret password leaked into ready.json!"

doc = json.loads(raw)
assert doc["ok"] is False, f"expected ok=false, got {doc}"
by_id = {c["id"]: c for c in doc["checks"]}

assert by_id["redis"]["ok"] is False, f"redis should be failed: {by_id['redis']}"
assert by_id["redis"]["status"] in ("down", "failed", "error"), f"unexpected redis status: {by_id['redis']}"
assert by_id["redis"]["detail"], "redis detail must contain probe error"
expected_cmd = "docker " + "compose -f deploy/compose/core/compose.yaml up -d redis"
assert expected_cmd in by_id["redis"]["fix"], f"missing exact restart command: {by_id['redis']['fix']}"

# Confirm all other checks still executed and passed (never stop on first failure).
for other in ("ingress", "postgres", "bucket-blobs", "mail", "migrations", "secrets", "token-mint"):
    assert by_id[other]["ok"] is True, f"other check {other} unexpectedly failed: {by_id[other]}"
PYEOF

  # Create fixture vertex-models.json (with a needs_terms model) and dist/release.json
  # (with an unsigned artifact) to verify every section of `make doctor`.
  local vertex_fixture="$TMPDIR_TEST/vertex-models.json"
  cat >"$vertex_fixture" <<'EOF'
{
  "models": [
    {
      "id": "claude-sonnet-4-5",
      "status": "needs_terms",
      "console_url": "https://console.cloud.google.com/vertex-ai/publishers/anthropic/model-garden/claude-sonnet-4-5"
    },
    {
      "id": "gemini-2.5-pro",
      "status": "ready"
    }
  ]
}
EOF

  local release_fixture="$TMPDIR_TEST/release.json"
  cat >"$release_fixture" <<'EOF'
{
  "version": "0.1.0+deadbee.0000000",
  "artifacts": [
    {"name": "hugo-cloud-linux-amd64", "signed": true},
    {"name": "hugo-darwin-arm64", "signed": false}
  ]
}
EOF

  local doctor_out="$TMPDIR_TEST/doctor.txt"
  local doc_rc=0
  REDIS_URL="redis://:TopSecretRedisPass99@127.0.0.1:${REDIS_PORT}/0" \
    VERTEX_MODELS_FILE="$vertex_fixture" \
    RELEASE_JSON_FILE="$release_fixture" \
    PATH="$DOCTOR_FAST_BIN:$PATH" run_ready_env local make -s doctor READY_OUT="$out" >"$doctor_out" 2>&1 || doc_rc=$?
  [ "$doc_rc" -ne 0 ] || fail "AC2: make doctor exited 0 while Redis was stopped (expected non-zero)"

  python3 - "$doctor_out" <<'PYEOF'
import sys

text = open(sys.argv[1], encoding="utf-8").read()
assert "TopSecretRedisPass99" not in text, "secret leaked into doctor output"
assert "== Tool versions ==" in text, text
assert "Failing checks and actionable fixes:" in text, text
assert "[FAIL] redis" in text, text
expected_cmd = "docker " + "compose -f deploy/compose/core/compose.yaml up -d redis"
assert expected_cmd in text, f"doctor output missing restart command:\n{text}"
assert "claude-sonnet-4-5" in text and "console.cloud.google.com" in text, f"doctor missing needs_terms URL:\n{text}"
assert "hugo-darwin-arm64" in text, f"doctor missing unsigned artifact:\n{text}"
PYEOF

  # Restart Redis and confirm `make ready` returns to ok: true.
  curl -fsS -X POST "http://127.0.0.1:${HTTP_PORT}/admin/redis/start" >/dev/null
  local recovery_rc=0
  run_ready_env local make -s ready READY_OUT="$out" || recovery_rc=$?
  [ "$recovery_rc" -eq 0 ] || fail "AC2: make ready failed after Redis restart (rc=$recovery_rc)"
  python3 - "$out" <<'PYEOF'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is True
by_id = {c["id"]: c for c in doc["checks"]}
assert by_id["redis"]["ok"] is True
PYEOF

  pass "test_AC2_redis_stopped_exits_1_marks_redis_failed_and_doctor_prints_restart"
}

# ---------------------------------------------------------------------------
# AC3: Schema validation edge cases, secret scrubbing, drop-in fault tolerance,
# and verification that all repository scripts/ready.d/*.sh pass syntax checks.
# ---------------------------------------------------------------------------
test_AC3_schema_redaction_and_dropin_contract() {
  # 1. Verify scripts/ready/schema.json is valid JSON Draft 2020-12 schema.
  python3 - "$ROOT/scripts/ready/schema.json" <<'PYEOF'
import json, sys
schema = json.load(open(sys.argv[1], encoding="utf-8"))
assert schema["$schema"].endswith("2020-12/schema")
assert set(schema["required"]) == {"env", "version", "ok", "checkedAt", "checks"}
PYEOF

  # 2. Verify validate.py accepts valid 5-part (9-hex and .dev) payloads and rejects
  # every invalid case for the exact expected reason.
  python3 - "$ROOT/scripts/ready/validate.py" "$ROOT/scripts/ready/schema.json" "$TMPDIR_TEST" <<'PYEOF'
import json, os, subprocess, sys

val, schema, tmp = sys.argv[1:4]
base = {
    "env": "local",
    "version": "0.1.0.1.abc123456",
    "ok": True,
    "checkedAt": "2026-12-11T10:00:00Z",
    "checks": [{"id": "redis", "ok": True, "status": "ok", "detail": "PONG", "fix": ""}],
}

# Positive baseline checks (9-hex commit hash AND .dev fallback suffix).
for good_name, good_doc in [
    ("good-hex", base),
    ("good-dev", {**base, "version": "0.1.0.0.dev"}),
]:
    gp = os.path.join(tmp, f"{good_name}.json")
    with open(gp, "w", encoding="utf-8") as fh:
        json.dump(good_doc, fh)
    res = subprocess.run([sys.executable, val, gp, schema], capture_output=True, text=True)
    assert res.returncode == 0, f"validate.py rejected valid {good_name}: {res.stderr}"

bad_cases = [
    ("bad-version", {**base, "version": "1.0"}, "$.version"),
    ("extra-field", {**base, "unexpected": 1}, "unexpected additional property 'unexpected'"),
    ("ok-mismatch", {**base, "ok": False}, "top-level ok=False disagrees with checks all_ok=True"),
    ("dup-id", {**base, "checks": [base["checks"][0], base["checks"][0]]}, "duplicate check id 'redis'"),
    # v8 2G: calendar-valid checkedAt, env shape, skipped means ok, top-level ok parity both ways,
    # a leaking id, and a scrubbed duplicate id.
    ("bad-date", {**base, "checkedAt": "2026-02-30T10:00:00Z"}, "is not a valid RFC 3339 date-time"),
    ("bad-env", {**base, "env": "dev-"}, "$.env: value 'dev-' does not match pattern"),
    ("skipped-false", {**base, "ok": False, "checks": [{"id": "s", "ok": False, "status": "skipped", "detail": "", "fix": "x"}]},
     "a check with status 'skipped' must report ok=true"),
    ("ok-true-failing", {**base, "checks": [{"id": "f", "ok": False, "status": "down", "detail": "", "fix": "x"}]},
     "top-level ok=true requires every check to have ok=true"),
    ("ok-false-passing", {**base, "ok": False}, "top-level ok=false requires at least one check with ok=false"),
    ("id-leak", {**base, "checks": [{"id": "ya29.leakyid", "ok": True, "status": "ok", "detail": "", "fix": ""}]},
     "$.checks[0].id: appears to contain unredacted secret/credential"),
    ("dup-leak-id", {**base, "checks": [{"id": "ya29.dupid", "ok": True, "status": "ok", "detail": "", "fix": ""}] * 2},
     "duplicate check id '[REDACTED_TOKEN]'"),
    (
        "jwt-leak",
        {**base, "ok": False, "checks": [{"id": "t", "ok": False, "status": "failed", "detail": "eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiIxIn0.sig123", "fix": ""}]},
        "unredacted secret/credential",
    ),
    (
        "cred-url-leak",
        {**base, "ok": False, "checks": [{"id": "r", "ok": False, "status": "failed", "detail": "redis://:mysecret@127.0.0.1:6379", "fix": ""}]},
        "unredacted secret/credential",
    ),
    (
        "partial-at-dsn-leak",
        {**base, "ok": False, "checks": [{"id": "p", "ok": False, "status": "failed", "detail": "postgres://[REDACTED]@rest@db.example:5432/app", "fix": ""}]},
        "unredacted secret/credential",
    ),
    (
        "hugo-secret-key-leak",
        {**base, "ok": False, "checks": [{"id": "k", "ok": False, "status": "failed", "detail": 'SESSION_SIGNING_KEY=rawkeyvalue123', "fix": ""}]},
        "unredacted secret/credential",
    ),
    (
        "partial-bracket-leak",
        {**base, "ok": False, "checks": [{"id": "b", "ok": False, "status": "failed", "detail": 'password=[REDACTED]leftover', "fix": ""}]},
        "unredacted secret/credential",
    ),
    (
        "unclosed-quote-leak",
        {**base, "ok": False, "checks": [{"id": "u", "ok": False, "status": "failed", "detail": 'password="UnclosedLeakPrefix', "fix": ""}]},
        "unredacted secret/credential",
    ),
    # v9 3A/3B: a const/enum mismatch on an object quotes it scrubbed, and top-level strings are
    # leak-checked like check strings.
    ("ok-object-leak", {**base, "checks": [{"id": "o", "ok": {"password": "ObjSecret9"}, "status": "skipped", "detail": "", "fix": ""}]},
     "$.checks[0].ok: value {'password': '[REDACTED]'} must be True"),
    ("env-leak", {**base, "env": "password=EnvSecret9"}, "$.env: appears to contain unredacted secret/credential"),
    ("checkedat-leak", {**base, "checkedAt": "Bearer ya29.AtLeak9"}, "$.checkedAt: appears to contain unredacted secret/credential"),
    ("extra-string-leak", {**base, "note": "token=ghp_ExtraLeak12345"}, "$.note: appears to contain unredacted secret/credential"),
]
unprinted = ("ObjSecret9", "EnvSecret9", "AtLeak9", "ExtraLeak12345")
for i, leak in enumerate([
    '{\\"password\\": \\"EscapedJsonSecret\\"}',
    "apiKey=CamelApiKey1",
    'clientSecret: "CamelClientSecret"',
    "databaseUrl=postgres-host-only",
    "Authorization: Token RawTokenCred",
    "Authorization: ApiKey RawApiKeyCred",
    "Authorization: AWS4-HMAC-SHA256 Credential=AKID/2026/us/s3/aws4_request, Signature=abc",
    "authorization: Custom RawCustomCred",
    "Authorization: Custom part1 part2 part3",
    "Authorization: Bearer [REDACTED] SecondCredPart",
    '"Authorization": "Weird QuotedTok1 QuotedTok2"',
    '"Authorization": "Foo [REDACTED]"',
    "secret_value=SecretValue1",
    "password_hash: PasswordHash2",
    'rsa_jwk={"kty":"RSA","d":"JwkPrivate3"}',
    'fcm_credentials: [{"private_key":"Cred4"}]',
]):
    bad_cases.append((
        f"v4-leak-{i}",
        {**base, "ok": False, "checks": [{"id": "v", "ok": False, "status": "failed", "detail": leak, "fix": ""}]},
        "unredacted secret/credential",
    ))

# Already-redacted text must validate cleanly (no false positives on hostless DSNs or a
# detail truncated right after the userinfo marker).
for i, clean in enumerate([
    "dial postgresql://[REDACTED]@/hugo?host=/var/run/postgresql failed",
    "probe failed: redis://[REDACTED]@",
    '{\\"apiKey\\": \\"[REDACTED]\\"} Authorization: Digest [REDACTED]',
    "Authorization: [REDACTED] | then 401",
    '"Authorization": "Bearer [REDACTED]", "status": 401',
    'rsa_jwk=[REDACTED] tail {"fcm_credentials": [REDACTED], "ok": 1}',
    "gcloud Secret Manager lookup failed: secret hugo-dev-session-signing-key (exit 1) denied",
]):
    gp = os.path.join(tmp, f"v4-clean-{i}.json")
    with open(gp, "w", encoding="utf-8") as fh:
        json.dump({**base, "ok": False, "checks": [{"id": "c", "ok": False, "status": "failed", "detail": clean, "fix": "x"}]}, fh)
    res = subprocess.run([sys.executable, val, gp, schema], capture_output=True, text=True)
    assert res.returncode == 0, f"validate.py rejected already-redacted {clean!r}: {res.stderr}"

for name, payload, expected_err in bad_cases:
    p = os.path.join(tmp, f"{name}.json")
    with open(p, "w", encoding="utf-8") as fh:
        json.dump(payload, fh)
    res = subprocess.run([sys.executable, val, p, schema], capture_output=True, text=True)
    assert res.returncode != 0, f"validate.py unexpectedly accepted {name}"
    assert expected_err in res.stderr, f"{name}: expected {expected_err!r} in stderr, got: {res.stderr!r}"
    assert not any(sec in res.stderr for sec in unprinted), f"{name}: validate.py printed a secret: {res.stderr!r}"
PYEOF

  # 3. Verify ready.sh scrubs @-in-password DSNs, HUGO secret names, prefixed quoted JSON keys,
  # JWTs, PEMs, emails, and accepts .dev versions while handling crashing/silent drop-ins.
  local fault_d="$TMPDIR_TEST/fault-ready.d"
  mkdir -p "$fault_d"

  cat >"$fault_d/01-leaky.sh" <<'EOF'
#!/usr/bin/env bash
printf '%s\n' '{"id":"leaky","ok":false,"status":"failed","detail":"failed postgres://hugo:p@ss@word@db:5432/app \"db_password\": \"JsonSec1\" password=[abc,def]xyz token=a[b],c SESSION_SIGNING_KEY=SessSec2 BIFROST_ADMIN_KEY=BifSec3 x-bf-vk: VkSec4 KMS_KEY_DATA=KmsSec5 REDIS_URL=redis://:r@p@127.0.0.1:6379/0 eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiIxIn0.sig99 owner@acme.test \"apiKey\": \"CamelSec6\" accessToken=CamelSec7 Authorization: Token AuthTok8 Authorization: AWS4-HMAC-SHA256 Credential=AKIDX/2026, Signature=AwsSig9 {\\\"clientSecret\\\": \\\"EscSec10\\\"}","fix":"check token=ghp_1234567890abcdef1234567890"}'
exit 1
EOF

  cat >"$fault_d/02-crash.sh" <<'EOF'
#!/usr/bin/env bash
python3 - <<'PYEOF' >&2
import sys
# Exceed 400 chars with a secret placed across the truncation boundary and an unclosed quote.
pad = "a" * 355
sys.stderr.write(f"boom {pad} password=\"BoundarySecretLongValue999999\" token='UnclosedTailSecret\n")
PYEOF
exit 2
EOF

  cat >"$fault_d/03-silent.sh" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF

  cat >"$fault_d/04-good.sh" <<'EOF'
#!/usr/bin/env bash
printf '{"id":"still-ran","ok":true,"status":"ok","detail":"ran after failures","fix":""}\n'
EOF

  cat >"$fault_d/05-leaky-v5.sh" <<'EOF'
#!/usr/bin/env bash
python3 - <<'PY'
import json
detail = (
    "Authorization: Custom MultiA MultiB MultiC X-Next: 1 "
    "Authorization: Bearer BearerPart1 BearerPart2 | "
    "\"authorization\": \"Weird QuotedA QuotedB\", "
    "secret_value=SecretValue1 password_hash: PwHash2 "
    "rsa_jwk={\"kty\":\"RSA\",\"d\":\"JwkPriv3\",\"n\":[1,2]} "
    "\"fcm_credentials\": [{\"private_key\":\"Cred4\"},{\"x\":\"Cred5\"}], \"ok\": 1 "
    "api_key=Tok6\"tail7\" end"
)
print(json.dumps({"id": "leaky-v5", "ok": False, "status": "failed", "detail": detail, "fix": ""}))
PY
exit 1
EOF

  chmod +x "$fault_d"/*.sh

  local fault_out="$TMPDIR_TEST/fault-ready.json"
  local rc=0
  EXPECTED_VERSION="0.1.0.0.dev" READY_CHECKS_DIR="$fault_d" bash "$ROOT/scripts/ready.sh" --env local --out "$fault_out" || rc=$?
  [ "$rc" -eq 1 ] || fail "AC3: fault test expected exit 1, got $rc"

  python3 "$ROOT/scripts/ready/validate.py" "$fault_out" "$ROOT/scripts/ready/schema.json" \
    || fail "AC3: fault ready.json failed schema validation"

  python3 - "$fault_out" <<'PYEOF'
import json, sys
raw = open(sys.argv[1], encoding="utf-8").read()
for forbidden in (
    "p@ss", "word@db", "JsonSec1", "abc,def", "xyz", "a[b],c", "SessSec2", "BifSec3", "VkSec4", "KmsSec5",
    "r@p", "eyJhbGci", "owner@acme.test", "ghp_1234567890", "BoundarySecret", "UnclosedTailSecret",
    "CamelSec6", "CamelSec7", "AuthTok8", "AKIDX", "AwsSig9", "EscSec10",
):
    assert forbidden not in raw, f"secret {forbidden!r} leaked into ready.json: {raw}"

doc = json.loads(raw)
assert doc["version"] == "0.1.0.0.dev"
by_id = {c["id"]: c for c in doc["checks"]}
assert doc["ok"] is False
assert by_id["leaky"]["ok"] is False
assert "postgres://[REDACTED]@db:5432/app" in by_id["leaky"]["detail"], by_id["leaky"]
assert '"db_password": "[REDACTED]"' in by_id["leaky"]["detail"], by_id["leaky"]
assert by_id["leaky"]["fix"] == "check token=[REDACTED]", by_id["leaky"]
assert '\\"clientSecret\\": \\"[REDACTED]\\"' in by_id["leaky"]["detail"], by_id["leaky"]
assert "Authorization: Token [REDACTED]" in by_id["leaky"]["detail"], by_id["leaky"]
assert "Authorization: AWS4-HMAC-SHA256 Credential=[REDACTED], Signature=[REDACTED]" in by_id["leaky"]["detail"], by_id["leaky"]
assert by_id["crash-runner-error"]["ok"] is False and by_id["crash-runner-error"]["status"] == "error", by_id["crash-runner-error"]
assert 'password="[REDACTED]"' in by_id["crash-runner-error"]["detail"], by_id["crash-runner-error"]
assert by_id["silent"]["ok"] is False and by_id["silent"]["status"] == "no-output", by_id["silent"]
assert by_id["still-ran"]["ok"] is True
for forbidden in (
    "MultiA", "MultiB", "MultiC", "BearerPart1", "BearerPart2", "Weird", "QuotedA", "QuotedB",
    "SecretValue1", "PwHash2", "JwkPriv3", "kty", "Cred4", "Cred5", "Tok6", "tail7",
):
    assert forbidden not in raw, f"secret {forbidden!r} leaked into ready.json: {raw}"
v5 = by_id["leaky-v5"]["detail"]
for kept in (
    "Authorization: [REDACTED] X-Next: 1",
    "Authorization: Bearer [REDACTED] |",
    '"authorization": "[REDACTED]",',
    "secret_value=[REDACTED] password_hash: [REDACTED]",
    'rsa_jwk=[REDACTED] "fcm_credentials": [REDACTED], "ok": 1',
    "api_key=[REDACTED] end",
):
    assert kept in v5, f"expected {kept!r} in {v5!r}"
PYEOF

  # 4. Verify doctor.sh reports unsigned string-ref images from real scripts/release/images.sh format.
  local rel_unsigned="$TMPDIR_TEST/release-images-unsigned.json"
  cat >"$rel_unsigned" <<'EOF'
{
  "version": "0.1.0.46.3c747da98",
  "signed": false,
  "images": {
    "hugo-cloud": "us-central1-docker.pkg.dev/proj/hugo/hugo-cloud@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "web": "us-central1-docker.pkg.dev/proj/hugo/web@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
  }
}
EOF
  local doc_img_out="$TMPDIR_TEST/doctor-img-unsigned.txt"
  run_doctor RELEASE_JSON_FILE="$rel_unsigned" -- --ready-file "$TMPDIR_TEST/ac1-ready.json" >"$doc_img_out" 2>&1
  python3 - "$doc_img_out" <<'PYEOF'
import sys
txt = open(sys.argv[1], encoding="utf-8").read()
assert "unsigned artifact: hugo-cloud" in txt, txt
assert "unsigned artifact: web" in txt, txt
PYEOF

  local rel_signed="$TMPDIR_TEST/release-images-signed.json"
  sed 's/"signed": false/"signed": true/' "$rel_unsigned" >"$rel_signed"
  local doc_img_signed_out="$TMPDIR_TEST/doctor-img-signed.txt"
  run_doctor RELEASE_JSON_FILE="$rel_signed" -- --ready-file "$TMPDIR_TEST/ac1-ready.json" >"$doc_img_signed_out" 2>&1
  grep -q 'All 2 release artifact(s) in dist/release.json are signed.' "$doc_img_signed_out" \
    || fail "AC3: doctor.sh did not recognize top-level signed=true images"

  # 4b. Verify `make doctor` exits 0 on a clean unstarted workspace (slow-install.yml runs
  # `make doctor` BEFORE starting the local Compose stack) even if another stack is active on host.
  local clean_doc_out="$TMPDIR_TEST/doctor-clean-unstarted.txt"
  local clean_rc=0
  ENV=local \
  HUGO_ENV=local \
  COMPOSE_PROJECT_NAME="hugo-ready-test-unstarted-$$" \
  READY_FILE="$TMPDIR_TEST/nonexistent-ready.json" \
  READY_JSON_PATH="$TMPDIR_TEST/nonexistent-ready.json" \
  HUGO_ENV_FILE="$TMPDIR_TEST/nonexistent.env" \
  RELEASE_JSON_FILE="$TMPDIR_TEST/nonexistent-release.json" \
  VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" \
  PATH="$DOCTOR_FAST_BIN:$PATH" \
    make -s doctor READY_OUT="$TMPDIR_TEST/nonexistent-ready.json" >"$clean_doc_out" 2>&1 || clean_rc=$?
  [ "$clean_rc" -eq 0 ] || fail "AC3: make doctor on clean unstarted workspace exited $clean_rc (expected 0)"
  grep -q '== Tool versions ==' "$clean_doc_out" || fail "AC3: clean doctor missing Tool versions"
  grep -q '== Workspace prerequisites ==' "$clean_doc_out" || fail "AC3: clean doctor missing Workspace prerequisites"
  grep -q 'Local stack not started yet' "$clean_doc_out" || fail "AC3: clean doctor missing unstarted stack notice"

  # 4c. Verify `doctor.sh --ready-file` fails on top-level ok:false or empty checks (and runs validate.py).
  local bad_ok_false="$TMPDIR_TEST/bad-ok-false.json"
  cat >"$bad_ok_false" <<'EOF'
{"env":"local","version":"0.1.0.0.dev","ok":false,"checkedAt":"2026-04-01T00:00:00Z","checks":[{"id":"ingress","ok":true,"status":"200","detail":"ok","fix":""}]}
EOF
  local bad_ok_rc=0 bad_ok_out="$TMPDIR_TEST/doctor-bad-ok-false.txt"
  run_doctor -- --ready-file "$bad_ok_false" >"$bad_ok_out" 2>&1 || bad_ok_rc=$?
  [ "$bad_ok_rc" -eq 1 ] || fail "AC3: doctor.sh must fail when ready.json has top-level ok:false (got $bad_ok_rc)"
  grep -q 'schema error: \$: top-level ok=false requires at least one check with ok=false' "$bad_ok_out" \
    || fail "AC3: doctor.sh did not report the ok=false schema error: $(cat "$bad_ok_out")"
  grep -q 'ready.json has top-level ok=false despite no individual failed check entries' "$bad_ok_out" \
    || fail "AC3: doctor.sh did not explain top-level ok=false: $(cat "$bad_ok_out")"

  local bad_empty_checks="$TMPDIR_TEST/bad-empty-checks.json"
  cat >"$bad_empty_checks" <<'EOF'
{"env":"local","version":"0.1.0.0.dev","ok":true,"checkedAt":"2026-04-01T00:00:00Z","checks":[]}
EOF
  local bad_empty_rc=0 bad_empty_out="$TMPDIR_TEST/doctor-bad-empty-checks.txt"
  run_doctor -- --ready-file "$bad_empty_checks" >"$bad_empty_out" 2>&1 || bad_empty_rc=$?
  [ "$bad_empty_rc" -eq 1 ] || fail "AC3: doctor.sh must fail when ready.json has empty checks (got $bad_empty_rc)"
  grep -q 'schema error: \$.checks: length 0 < minItems 1' "$bad_empty_out" \
    || fail "AC3: doctor.sh did not report the minItems schema error: $(cat "$bad_empty_out")"
  grep -q 'ready.json contains no readiness checks' "$bad_empty_out" \
    || fail "AC3: doctor.sh did not explain empty checks: $(cat "$bad_empty_out")"

  # 4d. doctor.sh lowercases --env, and invalid vertex-models.json / dist/release.json produce a
  # clean [FAIL] (exit 1) instead of a Python traceback.
  local bad_json="$TMPDIR_TEST/not-json.json"
  printf '{"models": [' >"$bad_json"
  local doc_case_out="$TMPDIR_TEST/doctor-case.txt"
  run_doctor -- --env LOCAL --ready-file "$TMPDIR_TEST/ac1-ready.json" >"$doc_case_out" 2>&1 \
    || fail "AC3: doctor.sh --env LOCAL with a passing ready.json failed: $(cat "$doc_case_out")"
  grep -q '== Readiness (local) ==' "$doc_case_out" || fail "AC3: doctor.sh did not lowercase --env LOCAL"
  for bad_var in VERTEX_MODELS_FILE RELEASE_JSON_FILE; do
    local doc_bad_out="$TMPDIR_TEST/doctor-bad-${bad_var}.txt"
    local doc_bad_rc=0
    run_doctor "${bad_var}=${bad_json}" -- --ready-file "$TMPDIR_TEST/ac1-ready.json" >"$doc_bad_out" 2>&1 || doc_bad_rc=$?
    [ "$doc_bad_rc" -eq 1 ] || fail "AC3: doctor.sh with invalid ${bad_var} exited $doc_bad_rc (expected 1)"
    grep -q "\[FAIL\] ${bad_json} is not readable JSON" "$doc_bad_out" || fail "AC3: doctor.sh missing [FAIL] for invalid ${bad_var}: $(cat "$doc_bad_out")"
    if grep -q 'Traceback' "$doc_bad_out"; then
      fail "AC3: doctor.sh printed a traceback for invalid ${bad_var}"
    fi
  done

  # 4e. doctor.sh redacts every field of a ready.json that failed validation, fails on an
  # existing-but-unreadable (or dangling) vertex-models.json, and fails on non-object JSON.
  local leaky_ready="$TMPDIR_TEST/leaky-ready.json"
  cat >"$leaky_ready" <<'EOF'
{"env":"local","version":"0.1.0.0.dev","ok":false,"checkedAt":"2026-04-01T00:00:00Z","checks":[{"id":"ingress","ok":false,"status":"Bearer StatusTok77","detail":"dial failed password=DoctorPw55 user=bob","fix":"curl -H 'Authorization: Bearer FixTok66' https://x"},"raw token=EntryTok44"]}
EOF
  local doc_leak_out="$TMPDIR_TEST/doctor-leaky.txt" doc_leak_rc=0
  run_doctor -- --ready-file "$leaky_ready" >"$doc_leak_out" 2>&1 || doc_leak_rc=$?
  [ "$doc_leak_rc" -eq 1 ] || fail "AC3: doctor.sh must fail on a leaky ready.json (got $doc_leak_rc)"
  grep -q 'failed schema/redaction validation' "$doc_leak_out" || fail "AC3: doctor.sh did not report the validation failure: $(cat "$doc_leak_out")"
  if grep -Eq 'StatusTok77|DoctorPw55|FixTok66|EntryTok44' "$doc_leak_out"; then
    fail "AC3: doctor.sh printed a raw secret from a failed ready.json: $(cat "$doc_leak_out")"
  fi
  grep -q 'detail: dial failed password=\[REDACTED\] user=bob' "$doc_leak_out" || fail "AC3: doctor.sh redacted detail missing: $(cat "$doc_leak_out")"

  local unreadable_vertex="$TMPDIR_TEST/unreadable-vertex.json" dangling_vertex="$TMPDIR_TEST/dangling-vertex.json"
  printf '{"models": []}' >"$unreadable_vertex"
  chmod 000 "$unreadable_vertex"
  ln -sf "$TMPDIR_TEST/no-such-vertex-target.json" "$dangling_vertex"
  local vertex_case vertex_cases=("$dangling_vertex")
  [ -r "$unreadable_vertex" ] || vertex_cases+=("$unreadable_vertex")
  for vertex_case in "${vertex_cases[@]}"; do
    local doc_unr_out="$TMPDIR_TEST/doctor-unreadable.txt" doc_unr_rc=0
    run_doctor VERTEX_MODELS_FILE="$vertex_case" -- --ready-file "$TMPDIR_TEST/ac1-ready.json" >"$doc_unr_out" 2>&1 || doc_unr_rc=$?
    [ "$doc_unr_rc" -eq 1 ] || fail "AC3: doctor.sh must fail on unreadable VERTEX_MODELS_FILE ${vertex_case} (got $doc_unr_rc)"
    grep -q "\[FAIL\] ${vertex_case} is not readable JSON" "$doc_unr_out" || fail "AC3: doctor.sh treated unreadable ${vertex_case} as absent: $(cat "$doc_unr_out")"
  done
  chmod 600 "$unreadable_vertex"
  local non_object="$TMPDIR_TEST/non-object.json"
  printf '[{"status": "needs_terms"}]' >"$non_object"
  for bad_var in VERTEX_MODELS_FILE RELEASE_JSON_FILE; do
    local doc_list_out="$TMPDIR_TEST/doctor-list-${bad_var}.txt" doc_list_rc=0
    run_doctor "${bad_var}=${non_object}" -- --ready-file "$TMPDIR_TEST/ac1-ready.json" >"$doc_list_out" 2>&1 || doc_list_rc=$?
    [ "$doc_list_rc" -eq 1 ] || fail "AC3: doctor.sh with a JSON list in ${bad_var} exited $doc_list_rc (expected 1)"
    grep -q "\[FAIL\] ${non_object} must be a JSON object (got list)" "$doc_list_out" || fail "AC3: doctor.sh missing non-object [FAIL] for ${bad_var}: $(cat "$doc_list_out")"
  done

  # 4f. Scrubber: an unquoted value never crosses the quote that encloses it, escaped quotes count
  # backslash runs, Authorization arrays/maps are redacted, and scrub/truncate_safe are fixed points.
  python3 - "$ROOT/scripts/ready" <<'PYEOF'
import random, sys
sys.path.insert(0, sys.argv[1])
from redact import find_leak, redact, scrub, truncate_safe
cases = {
    '{"msg":"failed password=abc","token":"InvTok1"}': '{"msg":"failed password=[REDACTED]","token":"[REDACTED]"}',
    '"msg": "failed password=abc", "token": "InvTok2"': '"msg": "failed password=[REDACTED]", "token": "[REDACTED]"',
    "Run 'kubectl x token=abc' then password='p q'": "Run 'kubectl x token=[REDACTED]' then password='[REDACTED]'",
    '\\"password\\": \\"a\\\\\\"EscTok3 c\\" ok': '\\"password\\": \\"[REDACTED]\\" ok',
    'Authorization: ["ArrTok4"] ok': 'Authorization: [REDACTED] ok',
    '"Authorization":["Basic ArrTok5"],"x":1': '"Authorization":[REDACTED],"x":1',
    'map[Authorization:[Token MapTok6] Accept:[*/*]]': 'map[Authorization:[REDACTED] Accept:[*/*]]',
    'authorization_token: Bearer AuthTok7': 'authorization_token: Bearer [REDACTED]',
    '{\\"h\\": \\"Authorization: Token EscAuthTok9\\"}': '{\\"h\\": \\"Authorization: Token [REDACTED]\\"}',
}
for raw, want in cases.items():
    got = redact(raw)
    assert got == want, (raw, got, want)
    assert scrub(got) == got and not find_leak(got), got
frags = ['password=', 'token: ', '"secret": ', '\\"apiKey\\": ', 'Authorization: ', '"Authorization": ', 'Bearer ',
         '"', "'", '\\"', '\\\\\\"', '{', '}', '[', ']', ',', ' ', 'abc', 'x y', "can't", '=', ':', 'map[', '[REDACTED]',
         'postgres://u:p@h/db', 'owner@acme.test', 'eyJa.eyJb.c', 'ok']
rng = random.Random(20261211)
for _ in range(20000):
    once = scrub("".join(rng.choice(frags) for _ in range(rng.randint(1, 12))))
    assert scrub(once) == once, once
    for limit in (7, 19, 40):
        cut = truncate_safe(once, limit)
        assert scrub(cut) == cut and not find_leak(cut), (once, limit, cut)
PYEOF

  # 4g. validate.py: patterns must match the whole value (no trailing "\n"), and a leaked
  # credential in checks[].status is rejected.
  local val_case val_rc
  for val_case in trailing-newline status-leak; do
    python3 - "$TMPDIR_TEST/val-${val_case}.json" "$val_case" <<'PYEOF'
import json, sys
check = {"id": "ingress", "ok": True, "status": "200", "detail": "ok", "fix": ""}
doc = {"env": "local", "version": "0.1.0.0.dev", "ok": True, "checkedAt": "2026-04-01T00:00:00Z", "checks": [check]}
if sys.argv[2] == "trailing-newline":
    doc["env"] = "local\n"
else:
    check["status"] = "Bearer ValStatusTok8"
json.dump(doc, open(sys.argv[1], "w", encoding="utf-8"))
PYEOF
    val_rc=0
    python3 "$ROOT/scripts/ready/validate.py" "$TMPDIR_TEST/val-${val_case}.json" "$ROOT/scripts/ready/schema.json" \
      >"$TMPDIR_TEST/val-${val_case}.txt" 2>&1 || val_rc=$?
    [ "$val_rc" -eq 1 ] || fail "AC3: validate.py accepted ${val_case} (rc=$val_rc)"
    if grep -q 'ValStatusTok8' "$TMPDIR_TEST/val-${val_case}.txt"; then
      fail "AC3: validate.py echoed a raw secret"
    fi
  done
  grep -q '\$.env: value .* does not match pattern' "$TMPDIR_TEST/val-trailing-newline.txt" || fail "AC3: validate.py trailing newline error missing"
  grep -q 'checks\[0\].status: appears to contain unredacted' "$TMPDIR_TEST/val-status-leak.txt" || fail "AC3: validate.py status leak error missing: $(cat "$TMPDIR_TEST/val-status-leak.txt")"

  # 4h. cloud_context: inline READY_TF_OUTPUTS_JSON longer than a path name resolves, an explicit
  # missing path fails closed without running terraform, dotenv NO_IMPERSONATE suppresses the
  # backend.hcl SA, and that SA is never used for a different explicit PROJECT.
  local ctx_tf_dir="$TMPDIR_TEST/ctx-tf/envs" ctx_tf_log="$TMPDIR_TEST/ctx-terraform.log"
  mkdir -p "$ctx_tf_dir/dev"
  printf 'bucket = "hugo-ctx-proj1-hugo-tfstate"\nimpersonate_service_account = "hugo-installer@hugo-ctx-proj1.iam.gserviceaccount.com"\n' >"$ctx_tf_dir/dev/backend.hcl"
  printf '#!/usr/bin/env bash\necho "$*" >> "%s"\necho "{\\"project_id\\": {\\"value\\": \\"hugo-live-tf\\"}}"\n' "$ctx_tf_log" >"$TMPDIR_TEST/ctx-terraform.sh"
  chmod +x "$TMPDIR_TEST/ctx-terraform.sh"
  : >"$ctx_tf_log"
  printf 'NO_IMPERSONATE=1\n' >"$TMPDIR_TEST/ctx-noimp.env"
  : >"$TMPDIR_TEST/ctx-empty.env"
  python3 - "$ROOT" "$ctx_tf_dir" "$TMPDIR_TEST" "$ctx_tf_log" <<'PYEOF'
import json, os, subprocess, sys
root, tf_dir, tmp, tf_log = sys.argv[1:5]
base = {k: v for k, v in os.environ.items() if not k.startswith(("READY_", "EDGE_", "PROJECT", "GCP_", "GOOGLE_", "IMPERSONATE", "NO_IMPERSONATE"))}
base.update(TF_ENVS_DIR=tf_dir, TERRAFORM_BIN=f"{tmp}/ctx-terraform.sh", READY_SKIP_GCLOUD_CONFIG="1",
            READY_ENV_CONFIG=f"{tmp}/no-ctx-config.yaml", PYTHONDONTWRITEBYTECODE="1")

def ctx(env_file="ctx-empty.env", **extra):
    env = dict(base, **extra)
    out = subprocess.run([sys.executable, f"{root}/scripts/ready/cloud_context.py", root, "dev", f"{tmp}/{env_file}"],
                         env=env, capture_output=True, text=True, check=True).stdout
    return json.loads(out)

app_host = "app." + "x" * 300 + ".example"
inline = json.dumps({"edge_hosts": {"value": {"app": app_host}}})
assert len(inline) > 300
assert ctx(READY_TF_OUTPUTS_JSON=inline)["base_url"] == f"https://{app_host}"
missing = ctx(READY_TF_OUTPUTS_JSON=f"{tmp}/no-such-outputs.json", NO_IMPERSONATE="1")
assert missing["base_url"] == "" and missing["project"] == "hugo-ctx-proj1", missing
assert open(tf_log).read() == "", "terraform ran despite an explicit READY_TF_OUTPUTS_JSON"
assert ctx(READY_TF_OUTPUTS_JSON=inline)["impersonate_sa"] == "hugo-installer@hugo-ctx-proj1.iam.gserviceaccount.com"
assert ctx("ctx-noimp.env", READY_TF_OUTPUTS_JSON=inline)["impersonate_sa"] == ""
other = ctx(READY_TF_OUTPUTS_JSON=inline, PROJECT="hugo-other-proj")
assert other["project"] == "hugo-other-proj" and other["impersonate_sa"] == "", other
# v10 3.2: an explicit edge domain (env or env file) beats Terraform's edge_hosts for another
# domain, explicit URLs beat both, and Terraform's hosts for the same domain are kept.
tf_edge = json.dumps({"edge_domain": {"value": "tf.example"},
                      "edge_hosts": {"value": {"app": "web.tf.example", "api": "api.tf.example", "otlp": "otlp.tf.example"}}})
urls = lambda c: (c["base_url"], c["api_url"], c["otlp_url"])
assert urls(ctx(READY_TF_OUTPUTS_JSON=tf_edge)) == ("https://web.tf.example", "https://api.tf.example", "https://otlp.tf.example")
assert urls(ctx(READY_TF_OUTPUTS_JSON=tf_edge, EDGE_BASE_DOMAIN="env.example")) == (
    "https://app.env.example", "https://api.env.example", "https://otlp.env.example")
with open(f"{tmp}/ctx-domain.env", "w") as fh:
    fh.write("EDGE_BASE_DOMAIN=file.example\n")
assert urls(ctx("ctx-domain.env", READY_TF_OUTPUTS_JSON=tf_edge)) == (
    "https://app.file.example", "https://api.file.example", "https://otlp.file.example")
pinned = ctx(READY_TF_OUTPUTS_JSON=tf_edge, EDGE_BASE_DOMAIN="env.example", EDGE_API_URL="https://api.pinned.example")
assert urls(pinned) == ("https://app.env.example", "https://api.pinned.example", "https://otlp.env.example"), pinned
assert urls(ctx(READY_TF_OUTPUTS_JSON=tf_edge, EDGE_BASE_DOMAIN="tf.example"))[0] == "https://web.tf.example"
PYEOF

  # 4i. Scrubber: an unquoted value stops at `;`, `&`, `|` or `,` before the next assignment, an
  # Authorization value never eats the quote that encloses it, unclosed quoted values (trailing
  # `\`) redact to the end, ANSI colour codes never hide a key, and no generated secret survives.
  python3 - "$ROOT/scripts/ready" <<'PYEOF'
import json, random, string, sys
sys.path.insert(0, sys.argv[1])
from redact import find_leak, scrub
cases = {
    'password=abc;api_key="sec two" end': 'password=[REDACTED];api_key="[REDACTED]" end',
    'a=1&token="t w"|x': 'a=1&token="[REDACTED]"|x',
    'password=p1|secret=p2,token=p3 ok': 'password=[REDACTED]|secret=[REDACTED],token=[REDACTED] ok',
    'password=ab;cd token=x': 'password=[REDACTED] token=[REDACTED]',
    '{"h":"Authorization: Basic Zm9v=","x":"y"}': '{"h":"Authorization: Basic [REDACTED]","x":"y"}',
    'password="secret\\': 'password="[REDACTED]"',
    '"Authorization": "Bearer tok\\': '"Authorization": "Bearer [REDACTED]"',
    '\x1b[31mpassword=AnsiPw1\x1b[0m done': 'password=[REDACTED] done',
    'Authorization: LkAuth1;client_secret=\'LkCs2\' end': 'Authorization: [REDACTED];client_secret=\'[REDACTED]\' end',
    "Authorization: Bearer LkAuth3, password='p q' end": "Authorization: Bearer [REDACTED], password='[REDACTED]' end",
    # v8 2A-2C: an empty value never takes the next line or key, quoted and folded Authorization
    # credentials, Google OAuth access tokens and private JWK members.
    'password=\napi_key=realSecret': 'password=\napi_key=[REDACTED]',
    'password=;token=t1': 'password=;token=[REDACTED]',
    'password= api_key=k2': 'password= api_key=[REDACTED]',
    'Authorization: Bearer "sec_tok"': 'Authorization: Bearer [REDACTED]',
    "Authorization: Custom 'sec'": 'Authorization: [REDACTED]',
    'Authorization:\n  Basic dXNlcjpwYXNz': 'Authorization:\n  Basic [REDACTED]',
    'Authorization: Bearer\n  FoldedTok12345': 'Authorization: Bearer\n  [REDACTED]',
    'Authorization: Bearer abc\nnext: 1': 'Authorization: Bearer [REDACTED]\nnext: 1',
    'tok ya29.a0AfH6SM-x_y.z end': 'tok [REDACTED_TOKEN] end',
    '{"kty":"RSA","n":"pub","e":"AQAB","d":"D1","p":"P1","q":"Q1","dp":"DP1","dq":"DQ1","qi":"QI1"}':
        '{"kty":"RSA","n":"pub","e":"AQAB","d":"[REDACTED]","p":"[REDACTED]","q":"[REDACTED]","dp":"[REDACTED]","dq":"[REDACTED]","qi":"[REDACTED]"}',
    '{\\"kty\\":\\"oct\\",\\"k\\":\\"Symm1\\"}': '{\\"kty\\":\\"oct\\",\\"k\\":\\"[REDACTED]\\"}',
    '{"d":"not-a-jwk"}': '{"d":"not-a-jwk"}',
    # v9 1A: URL userinfo stops at delimiters, so the host stays and the next key's value redacts.
    'url=https://api.example.com password=sec@ret123': 'url=https://api.example.com password=[REDACTED]',
    '{"url":"https://a.test","password":"p@ssSecret9"}': '{"url":"https://a.test","password":"[REDACTED]"}',
    "{'url': 'https://a.test', 'password': 'p@ssSecret9'}": "{'url': 'https://a.test', 'password': '[REDACTED]'}",
    'https://a.test,password=p@ss9 end': 'https://a.test,password=[REDACTED] end',
    'redis://:pa;ss&w=rd@db:6379/0': 'redis://[REDACTED]@db:6379/0',
    # v9 1C: single-quoted private JWK members (repr(), YAML).
    "{'kty': 'RSA', 'n': 'pub', 'd': 'PrivD1', 'qi': 'PrivQi1'}": "{'kty': 'RSA', 'n': 'pub', 'd': '[REDACTED]', 'qi': '[REDACTED]'}",
    "kty: oct\n'k': SymmYaml1\n": "kty: oct\n'k': [REDACTED]\n",
    # v10 3.1: SAS credentials are `&`-joined, a quoted `;` stays inside a Digest parameter, and a
    # [REDACTED_TOKEN] marker an earlier pass put inside a credential never ends its span.
    'Authorization: SharedAccessSignature sr=https%3A%2F%2Fns.test&sig=SasSig1%3D&se=17&skn=RootKey end':
        'Authorization: SharedAccessSignature [REDACTED]',
    'Authorization: Digest username="u", realm="a;b=c", response="DigResp1" end': 'Authorization: Digest [REDACTED]',
    'Authorization: Bearer ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.TailPart9 end': 'Authorization: Bearer [REDACTED]',
    'msg bearer ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.TailPart9 end': 'msg bearer [REDACTED] end',
    'token=ghp_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.TailKey9 end': 'token=[REDACTED] end',
    # v11 1: a value never crosses the closing quote of the string it sits in, escaped-quote
    # params stay inside the Authorization value, and an unquoted Authorization value stops
    # before the next secret assignment, which is redacted on its own.
    '{"msg":"password=\'secret", "other":"x\'y"}': '{"msg":"password=\'[REDACTED]\'", "other":"x\'y"}',
    '{"h":"Authorization: \'Bearer tok", "x":"a\'b"}': '{"h":"Authorization: \'Bearer [REDACTED]\'", "x":"a\'b"}',
    'Authorization: Digest username=\\"u w\\", response=\\"DigR2\\" end': 'Authorization: Digest [REDACTED]',
    'Authorization: Bearer abc password=PwSecret1 tail': 'Authorization: Bearer [REDACTED] password=[REDACTED] tail',
    'Authorization: Token token=TokVal2 rest': 'Authorization: Token token=[REDACTED] rest',
    # v12 1: a value written right after the operator is the secret even when it looks like the
    # next key (`=`/`:` inside it); a marker an earlier pass left is part of the value, not a
    # JSON array, so the rest of the value is redacted with it.
    'api_key=my_secret_token== tail': 'api_key=[REDACTED] tail',
    'password=my_secret_key:123 tail': 'password=[REDACTED] tail',
    'password=token=SecTok1 tail': 'password=[REDACTED] tail',
    'password: token=xyz': 'password: token=[REDACTED]',
    'secret=[REDACTED_PRIVATE_KEY],tailsecret end': 'secret=[REDACTED] end',
    'secret=-----BEGIN PRIVATE KEY-----\nMIIk\n-----END PRIVATE KEY-----,tailsecret end': 'secret=[REDACTED] end',
    'Authorization: [REDACTED_JWT];extra end': 'Authorization: [REDACTED] end',
    'password=[REDACTED],other=1': 'password=[REDACTED],other=1',
}
for raw, want in cases.items():
    got = scrub(raw)
    assert got == want, (raw, got, want)
    assert scrub(got) == got, got
assert find_leak("\x1b[31mpassword=AnsiPw1\x1b[0m"), "find_leak missed a key behind an ANSI code"
assert find_leak("\x1b]0;title\x07token=OscTok2"), "find_leak missed a key behind an OSC sequence"
for leak in ("ya29.a0AfH6SMB", '{"kty":"EC","crv":"P-256","d":"EcPriv1"}', 'password=\napi_key=realSecret',
             'Authorization: Bearer "sec_tok"', "Authorization:\n Basic Zm9vOmJhcg=="):
    assert find_leak(leak), f"find_leak missed {leak!r}"

# v9 1B: a value ending in an escaped backslash closes at its own quote at every JSON escape depth,
# so the next key's value is redacted too.
for key in ("pw", "password"):
    for val in ("secret\\", "secret\\\\", 'q\\"x\\'):
        text = json.dumps({key: val, "api_key": "NextSecret9"})
        for depth in range(4):
            got = scrub(text)
            assert "NextSecret9" not in got and scrub(got) == got, (depth, text, got)
            if key == "password":
                assert "secret" not in got and "q" not in got.replace("api_key", "").replace("REDACTED", ""), (depth, text, got)
            text = json.dumps(text)

rng = random.Random(20261212)
keys = ["password", "api_key", "token", "secret", "client_secret", '"password"', "Authorization"]
seps = [";", "&", "|", ",", " ", "; ", ", ", " & "]
for _ in range(5000):
    parts, secrets_used = [], []
    for _ in range(rng.randint(1, 4)):
        sec = "Lk" + "".join(rng.choice(string.ascii_letters + string.digits) for _ in range(10))
        secrets_used.append(sec)
        key = rng.choice(keys)
        eq = ": " if key.startswith('"') or key == "Authorization" else "="
        auth_vals = [sec, f'"{sec} two"', f"'{sec}'", f"Bearer {sec}", f'Bearer "{sec}"', f"Custom '{sec}'", f"Basic\n  {sec}"]
        val = rng.choice(auth_vals) if key == "Authorization" else rng.choice([sec, f'"{sec} two"', f"'{sec}'"])
        roll = rng.random()
        if roll < 0.15:
            # An empty secret key right before a real one must not hide it.
            parts.append(rng.choice(["password=", "token:", "secret= ", '"password": ""']) + rng.choice(["\n", ";", " ", "&"]))
        if roll > 0.9:
            parts.append(f"ya29.{sec}")
        elif roll > 0.8:
            parts.append(rng.choice(['{"kty":"RSA","d":"%s","qi":"x"}', '{\\"kty\\":\\"oct\\",\\"k\\":\\"%s\\"}',
                                     "{'kty': 'EC', 'd': '%s'}"]) % sec)
        elif roll > 0.75:
            parts.append(rng.choice(['{"url":"https://h.test","password":"p@%s"}', "https://h.test,token=t@%s",
                                     json.dumps(json.dumps({"pw": "x\\", "secret": "%s"}))]) % sec)
        else:
            parts.append(f"{key}{eq}{val}")
    text = "".join(p + rng.choice(seps) for p in parts)
    if rng.random() < 0.3:
        text = "\x1b[1;33m" + text + "\x1b[0m"
    out = scrub(text)
    for sec in secrets_used:
        assert sec not in out, (text, out)
PYEOF

  # 4j. cloud_context: impersonation follows one precedence chain (a higher-precedence env SA beats
  # a dotenv disable, YAML false/null/0 disable), Terraform runs only in a tf dir whose backend and
  # cached backend agree with the anchor project, outputs for another project are discarded, and a
  # disabled run gets a tf mirror without impersonate_service_account.
  local iso_tf_dir="$TMPDIR_TEST/iso-tf/envs" iso_tf_log="$TMPDIR_TEST/iso-terraform.log"
  mkdir -p "$iso_tf_dir/dev/.terraform" "$iso_tf_dir/foreign/.terraform"
  printf 'bucket = "hugo-iso-proj1-hugo-tfstate"\nimpersonate_service_account = "hugo-installer@hugo-iso-proj1.iam.gserviceaccount.com"\n' >"$iso_tf_dir/dev/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-iso-proj1-hugo-tfstate","impersonate_service_account":"hugo-installer@hugo-iso-proj1.iam.gserviceaccount.com"}}}\n' >"$iso_tf_dir/dev/.terraform/terraform.tfstate"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-evil-proj-hugo-tfstate"}}}\n' >"$iso_tf_dir/foreign/.terraform/terraform.tfstate"
  cat >"$TMPDIR_TEST/iso-terraform.sh" <<'EOF'
#!/usr/bin/env bash
d="${1#-chdir=}"
{ echo "chdir=$d"; cat "$d/backend.hcl" "$d/.terraform/terraform.tfstate" 2>/dev/null; } >>"$ISO_TF_LOG"
printf '{"project_id":{"value":"%s"},"edge_hosts":{"value":{"app":"app.iso.example"}}}\n' "${ISO_TF_PROJECT:-hugo-iso-proj1}"
EOF
  chmod +x "$TMPDIR_TEST/iso-terraform.sh"
  printf 'NO_IMPERSONATE=1\n' >"$TMPDIR_TEST/iso-noimp.env"
  : >"$TMPDIR_TEST/iso-empty.env"
  python3 - "$ROOT" "$iso_tf_dir" "$TMPDIR_TEST" "$iso_tf_log" <<'PYEOF'
import json, os, subprocess, sys
root, tf_dir, tmp, tf_log = sys.argv[1:5]
base = {k: v for k, v in os.environ.items() if not k.startswith(("READY_", "EDGE_", "PROJECT", "GCP_", "GOOGLE_", "IMPERSONATE", "NO_IMPERSONATE", "CLOUDSDK_"))}
base.update(TF_ENVS_DIR=tf_dir, TERRAFORM_BIN=f"{tmp}/iso-terraform.sh", ISO_TF_LOG=tf_log, READY_SKIP_GCLOUD_CONFIG="1",
            PYTHONDONTWRITEBYTECODE="1")

def ctx(env_name="dev", env_file="iso-empty.env", yaml="{}\n", **extra):
    open(f"{tmp}/iso-config.yaml", "w", encoding="utf-8").write(yaml)
    open(tf_log, "w").close()
    env = dict(base, READY_ENV_CONFIG=f"{tmp}/iso-config.yaml", **extra)
    out = subprocess.run([sys.executable, f"{root}/scripts/ready/cloud_context.py", root, env_name, f"{tmp}/{env_file}"],
                         env=env, capture_output=True, text=True, check=True).stdout
    return json.loads(out), open(tf_log, encoding="utf-8").read()

sa = "hugo-installer@hugo-iso-proj1.iam.gserviceaccount.com"
c, log = ctx()
assert c["project"] == "hugo-iso-proj1" and c["impersonate_sa"] == sa and c["base_url"] == "https://app.iso.example", c
assert f"chdir={tf_dir}/dev" in log, log
# 3B: precedence and the stripped mirror.
c, _ = ctx(env_file="iso-noimp.env", GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="ops@hugo-iso-proj1.iam.gserviceaccount.com")
assert c["impersonate_sa"] == "ops@hugo-iso-proj1.iam.gserviceaccount.com" and not c["impersonate_disabled"], c
c, _ = ctx(NO_IMPERSONATE="1", GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="ops@hugo-iso-proj1.iam.gserviceaccount.com")
assert c["impersonate_sa"] == "" and c["impersonate_disabled"], c
for yaml in ("impersonate_sa: false\n", "impersonate_sa: ~\n", "impersonate_sa: 0\n", "gcp:\n  no_impersonate: true\n"):
    c, log = ctx(yaml=yaml)
    assert c["impersonate_disabled"] and c["impersonate_sa"] == "", (yaml, c)
    assert f"chdir={tf_dir}/dev" not in log and "chdir=" in log and "impersonate_service_account" not in log, (yaml, log)
    assert c["base_url"] == "https://app.iso.example", (yaml, c)
c, _ = ctx(yaml="no_impersonate: false\n")
assert c["impersonate_sa"] == sa and not c["impersonate_disabled"], c
# 3A: foreign config/state and foreign outputs.
c, log = ctx(PROJECT="hugo-other-proj")
assert log == "" and c["base_url"] == "" and c["impersonate_sa"] == "", (c, log)
c, log = ctx(env_name="foreign", PROJECT="hugo-iso-proj1")
assert log == "" and c["base_url"] == "", (c, log)
c, log = ctx(ISO_TF_PROJECT="hugo-evil-proj")
assert c["project"] == "hugo-iso-proj1" and c["base_url"] == "", c
foreign_outputs = json.dumps({"project_id": {"value": "hugo-evil-proj"}, "edge_hosts": {"value": {"app": "app.evil.example"}}})
for key in ("READY_TF_OUTPUTS_JSON", "EDGE_TF_OUTPUTS_JSON"):
    c, log = ctx(**{key: foreign_outputs})
    assert c["base_url"] == "" and log == "", (key, c, log)
    assert c["foreign_outputs_env"] == [key] and c["anchor_project"] == "hugo-iso-proj1", (key, c)

# v8 2D: terraform.tfvars is read before the cached backend, so it anchors the project; a cached
# backend for another project then makes the dir foreign, and outputs for another project drop.
os.makedirs(f"{tf_dir}/tfv", exist_ok=True)
open(f"{tf_dir}/tfv/terraform.tfvars", "w").write('project_id = "hugo-tfv-proj1"\n')
c, log = ctx(env_name="tfv")
assert c["project"] == "hugo-tfv-proj1" and c["anchor_project"] == "hugo-tfv-proj1", c
assert f"chdir={tf_dir}/tfv" in log and c["base_url"] == "", (c, log)
c, _ = ctx(env_name="tfv", READY_TF_OUTPUTS_JSON=foreign_outputs)
assert c["foreign_outputs_env"] == ["READY_TF_OUTPUTS_JSON"] and c["base_url"] == "", c
os.makedirs(f"{tf_dir}/tfvstale/.terraform", exist_ok=True)
open(f"{tf_dir}/tfvstale/terraform.tfvars", "w").write('project_id = "hugo-tfv-proj1"\n')
open(f"{tf_dir}/tfvstale/.terraform/terraform.tfstate", "w").write('{"backend":{"config":{"bucket":"hugo-old-proj-hugo-tfstate"}}}\n')
c, log = ctx(env_name="tfvstale")
assert c["project"] == "hugo-tfv-proj1" and c["tf_dir_foreign"] is True and log == "", (c, log)

# v9 2A: without backend.hcl, the SA `terraform init` cached for the anchor project is the one used,
# so Terraform runs in the env dir itself; a cached SA for another project is rejected.
os.makedirs(f"{tf_dir}/cachedsa/.terraform", exist_ok=True)
open(f"{tf_dir}/cachedsa/.terraform/terraform.tfstate", "w").write(json.dumps(
    {"backend": {"config": {"bucket": "hugo-iso-proj1-hugo-tfstate", "impersonate_service_account": sa}}}))
c, log = ctx(env_name="cachedsa")
assert c["impersonate_sa"] == sa and c["tf_dir_strip"] is False and c["tf_dir_foreign"] is False, c
assert f"chdir={tf_dir}/cachedsa" in log, log
c, log = ctx(env_name="cachedsa", PROJECT="hugo-iso-proj1")
assert c["impersonate_sa"] == sa and c["tf_dir_strip"] is False and f"chdir={tf_dir}/cachedsa" in log, (c, log)
os.makedirs(f"{tf_dir}/cachedevil/.terraform", exist_ok=True)
open(f"{tf_dir}/cachedevil/terraform.tfvars", "w").write('project_id = "hugo-tfv-proj1"\n')
open(f"{tf_dir}/cachedevil/.terraform/terraform.tfstate", "w").write(json.dumps(
    {"backend": {"config": {"impersonate_service_account": "ops@hugo-evil-proj.iam.gserviceaccount.com"}}}))
c, log = ctx(env_name="cachedevil")
assert c["impersonate_sa"] == "" and "ops@hugo-evil-proj.iam.gserviceaccount.com" in c["rejected_impersonate_sa"], c
assert c["tf_dir_foreign"] is True and log == "", (c, log)

# v9 2B: tfvars files load in Terraform's order and the last project_id wins; HCL lines may end in
# a `#` or `//` comment.
os.makedirs(f"{tf_dir}/tfvorder", exist_ok=True)
for name, body in (("terraform.tfvars", 'project_id = "hugo-first-proj" # base\n'),
                   ("terraform.tfvars.json", '{"project_id": "hugo-json-proj"}'),
                   ("b.auto.tfvars", 'project_id = "hugo-auto-b-proj"\n'),
                   ("a.auto.tfvars", 'region = "x"\nproject_id = "hugo-auto-a-proj" // a\n'),
                   ("z.auto.tfvars.json", '{"project_id": "hugo-last-proj"}')):
    open(f"{tf_dir}/tfvorder/{name}", "w").write(body)
c, _ = ctx(env_name="tfvorder")
assert c["anchor_project"] == "hugo-last-proj", c
os.remove(f"{tf_dir}/tfvorder/z.auto.tfvars.json")
c, _ = ctx(env_name="tfvorder")
assert c["anchor_project"] == "hugo-auto-b-proj", c
for name in ("a.auto.tfvars", "b.auto.tfvars"):
    os.remove(f"{tf_dir}/tfvorder/{name}")
c, _ = ctx(env_name="tfvorder")
assert c["anchor_project"] == "hugo-json-proj", c
os.remove(f"{tf_dir}/tfvorder/terraform.tfvars.json")
c, _ = ctx(env_name="tfvorder")
assert c["anchor_project"] == "hugo-first-proj", c
# v11 4: *.auto.tfvars and *.auto.tfvars.json are one lexically ordered set (m.json before z).
open(f"{tf_dir}/tfvorder/m.auto.tfvars.json", "w").write('{"project_id": "hugo-m-json-proj"}')
open(f"{tf_dir}/tfvorder/z.auto.tfvars", "w").write('project_id = "hugo-z-hcl-proj"\n')
c, _ = ctx(env_name="tfvorder")
assert c["anchor_project"] == "hugo-z-hcl-proj", c
os.remove(f"{tf_dir}/tfvorder/m.auto.tfvars.json")
os.remove(f"{tf_dir}/tfvorder/z.auto.tfvars")
os.makedirs(f"{tf_dir}/hclcomment", exist_ok=True)
open(f"{tf_dir}/hclcomment/backend.hcl", "w").write(
    'bucket = "hugo-cmt-proj1-hugo-tfstate" # state\nimpersonate_service_account = "hugo-installer@hugo-cmt-proj1.iam.gserviceaccount.com" // sa\n')
c, _ = ctx(env_name="hclcomment")
assert c["anchor_project"] == "hugo-cmt-proj1", c
assert c["impersonate_sa"] == "hugo-installer@hugo-cmt-proj1.iam.gserviceaccount.com", c

# An SA for another project than the explicit one, from a lower-precedence source, is discarded;
# backend.hcl's own SA (same project) is used instead.
evil_sa = "ops@hugo-evil-proj.iam.gserviceaccount.com"
open(f"{tmp}/iso-evil-sa.env", "w").write(f"GOOGLE_IMPERSONATE_SERVICE_ACCOUNT={evil_sa}\n")
c, _ = ctx(env_file="iso-evil-sa.env", PROJECT="hugo-iso-proj1")
assert c["impersonate_sa"] == sa and evil_sa in c["rejected_impersonate_sa"], c
open(f"{tmp}/iso-proj.env", "w").write("PROJECT=hugo-iso-proj1\n")
c, _ = ctx(env_file="iso-proj.env", yaml=f"impersonate_sa: {evil_sa}\n")
assert c["impersonate_sa"] == sa and evil_sa in c["rejected_impersonate_sa"], c
c, _ = ctx(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=evil_sa, PROJECT="hugo-iso-proj1")
assert c["impersonate_sa"] == evil_sa, c

# Another SA than the env dir's: Terraform runs in a mirror without impersonate_service_account.
ops_sa = "ops@hugo-iso-proj1.iam.gserviceaccount.com"
c, log = ctx(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=ops_sa)
assert c["impersonate_sa"] == ops_sa and c["tf_dir_strip"] is True, c
assert f"chdir={tf_dir}/dev" not in log and "chdir=" in log and "impersonate_service_account" not in log, log
c, _ = ctx()
assert c["tf_dir_strip"] is False and c["tf_dir_foreign"] is False, c
mirror = subprocess.run([sys.executable, f"{root}/scripts/ready/cloud_context.py", "--mirror-tf", f"{tf_dir}/dev", f"{tmp}/iso-mirror"],
                        capture_output=True, text=True, check=True).stdout.strip()
assert mirror == f"{tmp}/iso-mirror/dev", mirror
for rel in ("backend.hcl", ".terraform/terraform.tfstate"):
    body = open(f"{mirror}/{rel}", encoding="utf-8").read()
    assert "impersonate_service_account" not in body and "hugo-iso-proj1-hugo-tfstate" in body, (rel, body)

# v8 2E: config/env/<env>.yaml beats Terraform outputs for URLs, domain and cert name.
c, _ = ctx(yaml="base_url: https://yaml-app.iso.example\nedge:\n  domain: yaml.iso.example\n  certificate_name: yaml-cert\n")
assert c["base_url"] == "https://yaml-app.iso.example" and c["edge_domain"] == "yaml.iso.example" and c["edge_cert_name"] == "yaml-cert", c

# A YAML syntax error is reported (line only, never content) instead of read as an empty file.
try:
    import yaml  # noqa: F401
    have_yaml = True
except ImportError:
    have_yaml = False
if have_yaml:
    c, _ = ctx(yaml="edge_domain: [unclosed\npassword: SuperSecretYaml1\n")
    assert c["config_errors"] and "not valid YAML" in c["config_errors"][0], c
    assert "SuperSecretYaml1" not in json.dumps(c), c

# Without PyYAML the stdlib subset parser reads nested mappings, inline comments outside quotes and
# null/~/empty values, and an ImportError is the only reason to use it.
sys.path.insert(0, f"{root}/scripts/ready")
import cloud_context  # noqa: E402
text = ("gcp:\n  project: hugo-x-proj1  # the project\n  no_impersonate:\n  impersonate_sa: ~\n"
        "edge:\n  domain: 'a#b.example'\n  hosts:\n    app: \"https://app.x.example\" # app\n"
        "flag: true\nempty:\nnothing: null\n# comment: 1\n")
want = {"gcp": {"project": "hugo-x-proj1", "no_impersonate": None, "impersonate_sa": None},
        "edge": {"domain": "a#b.example", "hosts": {"app": "https://app.x.example"}},
        "flag": True, "empty": None, "nothing": None}
assert cloud_context.parse_simple_yaml(text) == want, cloud_context.parse_simple_yaml(text)
open(f"{tmp}/iso-fallback.yaml", "w").write(text)
saved = sys.modules.get("yaml")
sys.modules["yaml"] = None
try:
    assert cloud_context.load_yaml_file(cloud_context.Path(f"{tmp}/iso-fallback.yaml")) == want
finally:
    if saved is None:
        sys.modules.pop("yaml", None)
    else:
        sys.modules["yaml"] = saved
PYEOF

  # 4k. doctor.sh never reports a stale ready.json: a ready.sh that dies before writing removes the
  # old file, a non-zero ready.sh or validate.py exit blocks [OK], ready.json must be for the
  # requested env, and COMPOSE_PROJECT_NAME in config/local.env follows ParseEnvFile (last wins).
  local doc_root="$TMPDIR_TEST/doctor-root" doc_out_json="$TMPDIR_TEST/doctor-root-ready.json"
  mkdir -p "$doc_root/scripts/secrets" "$doc_root/config" "$TMPDIR_TEST/doctor-bin"
  ln -s "$ROOT/scripts/ready" "$doc_root/scripts/ready"
  # The workspace prerequisites are present, so every doctor failure below is ready.sh's.
  cp "$ROOT/VERSION" "$doc_root/VERSION"
  cp "$ROOT/config/local.env.example" "$doc_root/config/local.env.example"
  cp "$ROOT/scripts/secrets/manifest.yaml" "$doc_root/scripts/secrets/manifest.yaml"
  printf 'COMPOSE_PROJECT_NAME=hugo-first\nexport COMPOSE_PROJECT_NAME = "hugo-last" # comment\n' >"$doc_root/config/local.env"
  cat >"$doc_root/scripts/ready.sh" <<'EOF'
#!/usr/bin/env bash
out=""
while [ $# -gt 0 ]; do case "$1" in --out) out="$2"; shift 2 ;; *) shift ;; esac; done
echo "ran" >>"${DOCTOR_STUB_RAN:-/dev/null}"
case "$DOCTOR_STUB_MODE" in
  die) exit 3 ;;
  write-rc1) cp "$DOCTOR_STUB_SRC" "$out"; exit 1 ;;
  write-leak)
    python3 -c 'import json, sys; d = json.load(open(sys.argv[1])); d["checks"][0]["detail"] = "password=StagedLeak7"; json.dump(d, open(sys.argv[2], "w"))' "$DOCTOR_STUB_SRC" "$out"
    ;;
  *) cp "$DOCTOR_STUB_SRC" "$out" ;;
esac
EOF
  printf '#!/usr/bin/env bash\necho "docker $*" >> "%s"\n' "$TMPDIR_TEST/doctor-docker.log" >"$TMPDIR_TEST/doctor-bin/docker"
  chmod +x "$TMPDIR_TEST/doctor-bin/docker"
  local doc_mode doc_mode_out doc_mode_rc
  for doc_mode in die write-rc1 write-leak write-ok; do
    cp "$TMPDIR_TEST/ac1-ready.json" "$doc_out_json"
    : >"$TMPDIR_TEST/doctor-docker.log"
    doc_mode_out="$TMPDIR_TEST/doctor-root-${doc_mode}.txt"
    doc_mode_rc=0
    env -u COMPOSE_PROJECT_NAME -u DOCKER_HOST -u DOCKER_CONTEXT -u HUGO_ENV_FILE PATH="$TMPDIR_TEST/doctor-bin:$DOCTOR_FAST_BIN:$PATH" ENV=local HUGO_ENV=local \
      DOCTOR_STUB_MODE="$doc_mode" DOCTOR_STUB_SRC="$TMPDIR_TEST/ac1-ready.json" READY_OUT="$doc_out_json" \
      VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" RELEASE_JSON_FILE="$TMPDIR_TEST/nonexistent-release.json" \
      bash "$doc_root/scripts/ready/doctor.sh" >"$doc_mode_out" 2>&1 || doc_mode_rc=$?
    grep -q -- '-p hugo-last' "$TMPDIR_TEST/doctor-docker.log" || fail "AC3: doctor.sh did not use the last COMPOSE_PROJECT_NAME: $(cat "$TMPDIR_TEST/doctor-docker.log")"
    if grep -q '\[FAIL\] missing' "$doc_mode_out"; then
      fail "AC3: doctor.sh ${doc_mode} failed a workspace prerequisite: $(cat "$doc_mode_out")"
    fi
    if ls -d "$TMPDIR_TEST"/.doctor-ready.* >/dev/null 2>&1; then
      fail "AC3: doctor.sh ${doc_mode} left its staging dir behind"
    fi
    case "$doc_mode" in
      die)
        [ "$doc_mode_rc" -ne 0 ] || fail "AC3: doctor.sh passed although ready.sh wrote nothing"
        [ ! -e "$doc_out_json" ] || fail "AC3: doctor.sh kept a stale ready.json after ready.sh died"
        grep -q 'exited 3 without writing ready.json' "$doc_mode_out" || fail "AC3: doctor.sh missing the no-output failure: $(cat "$doc_mode_out")"
        ;;
      write-rc1)
        [ "$doc_mode_rc" -ne 0 ] || fail "AC3: doctor.sh passed although ready.sh exited 1"
        grep -q 'reports ok but scripts/ready.sh exited 1' "$doc_mode_out" || fail "AC3: doctor.sh missing the ready.sh rc failure: $(cat "$doc_mode_out")"
        ;;
      write-leak)
        # v8 2F: a staged file that fails validate.py is never published.
        [ "$doc_mode_rc" -ne 0 ] || fail "AC3: doctor.sh passed a leaking staged ready.json"
        [ ! -e "$doc_out_json" ] || fail "AC3: doctor.sh published a leaking staged ready.json"
        grep -q 'failed schema/redaction validation; not published' "$doc_mode_out" || fail "AC3: doctor.sh missing the staged validation failure: $(cat "$doc_mode_out")"
        if grep -q 'StagedLeak7' "$doc_mode_out"; then
          fail "AC3: doctor.sh printed the staged secret"
        fi
        ;;
      *)
        [ "$doc_mode_rc" -eq 0 ] || fail "AC3: doctor.sh write-ok exited $doc_mode_rc: $(cat "$doc_mode_out")"
        grep -q '\[OK\] All readiness checks passed.' "$doc_mode_out" || fail "AC3: doctor.sh did not pass a fresh ok ready.json: $(cat "$doc_mode_out")"
        ;;
    esac
    if [ "$doc_mode" != "write-ok" ] && grep -q '\[OK\] All readiness checks passed.' "$doc_mode_out"; then
      fail "AC3: doctor.sh printed [OK] for mode ${doc_mode}: $(cat "$doc_mode_out")"
    fi
  done
  local doc_env_case doc_env_file doc_env_rc
  for doc_env_case in wrong-env validate-fail; do
    doc_env_file="$TMPDIR_TEST/doctor-${doc_env_case}.json"
    python3 - "$TMPDIR_TEST/ac1-ready.json" "$doc_env_file" "$doc_env_case" <<'PYEOF'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
if sys.argv[3] == "wrong-env":
    doc["env"] = "dev"
else:
    doc["checks"][0]["status"] = "Bearer DoctorStatusTok9"
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PYEOF
    doc_env_rc=0
    if [ "$doc_env_case" = "wrong-env" ]; then
      run_doctor -- --ready-file="$doc_env_file" >"$TMPDIR_TEST/doctor-${doc_env_case}.txt" 2>&1 || doc_env_rc=$?
    else
      run_doctor -- --ready-file "$doc_env_file" >"$TMPDIR_TEST/doctor-${doc_env_case}.txt" 2>&1 || doc_env_rc=$?
    fi
    [ "$doc_env_rc" -eq 1 ] || fail "AC3: doctor.sh ${doc_env_case} exited $doc_env_rc (expected 1)"
    if grep -q '\[OK\] All readiness checks passed.' "$TMPDIR_TEST/doctor-${doc_env_case}.txt"; then
      fail "AC3: doctor.sh printed [OK] for ${doc_env_case}: $(cat "$TMPDIR_TEST/doctor-${doc_env_case}.txt")"
    fi
  done
  grep -q 'ready.json is for env=dev, expected env=local' "$TMPDIR_TEST/doctor-wrong-env.txt" || fail "AC3: doctor.sh missing the env mismatch: $(cat "$TMPDIR_TEST/doctor-wrong-env.txt")"
  if grep -q 'DoctorStatusTok9' "$TMPDIR_TEST/doctor-validate-fail.txt"; then
    fail "AC3: doctor.sh printed a raw secret from a failed ready.json"
  fi

  # v8 2F: DOCTOR_READY_FILE is read without running ready.sh unless --run-ready, and an
  # unwritable --out reports a clean failure instead of a `set -e` abort.
  local doc_skip_rc=0 doc_ran="$TMPDIR_TEST/doctor-stub-ran.log"
  : >"$doc_ran"
  env -u COMPOSE_PROJECT_NAME -u DOCKER_HOST -u DOCKER_CONTEXT -u HUGO_ENV_FILE PATH="$TMPDIR_TEST/doctor-bin:$DOCTOR_FAST_BIN:$PATH" ENV=local DOCTOR_STUB_MODE=die DOCTOR_STUB_RAN="$doc_ran" \
    DOCTOR_READY_FILE="$TMPDIR_TEST/ac1-ready.json" READY_OUT="$TMPDIR_TEST/doctor-unused.json" \
    VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" RELEASE_JSON_FILE="$TMPDIR_TEST/nonexistent-release.json" \
    bash "$doc_root/scripts/ready/doctor.sh" >"$TMPDIR_TEST/doctor-ready-file-env.txt" 2>&1 || doc_skip_rc=$?
  [ "$doc_skip_rc" -eq 0 ] && [ ! -s "$doc_ran" ] || fail "AC3: DOCTOR_READY_FILE did not skip ready.sh (rc=$doc_skip_rc): $(cat "$TMPDIR_TEST/doctor-ready-file-env.txt")"
  doc_skip_rc=0
  env -u COMPOSE_PROJECT_NAME -u DOCKER_HOST -u DOCKER_CONTEXT -u HUGO_ENV_FILE PATH="$TMPDIR_TEST/doctor-bin:$DOCTOR_FAST_BIN:$PATH" ENV=local DOCTOR_STUB_MODE=die DOCTOR_STUB_RAN="$doc_ran" \
    DOCTOR_READY_FILE="$TMPDIR_TEST/ac1-ready.json" READY_OUT="$TMPDIR_TEST/doctor-unused.json" \
    VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" RELEASE_JSON_FILE="$TMPDIR_TEST/nonexistent-release.json" \
    DOCTOR_REQUIRE_READY=1 bash "$doc_root/scripts/ready/doctor.sh" --run-ready >"$TMPDIR_TEST/doctor-run-ready.txt" 2>&1 || doc_skip_rc=$?
  [ "$doc_skip_rc" -ne 0 ] && [ -s "$doc_ran" ] || fail "AC3: --run-ready did not run ready.sh (rc=$doc_skip_rc)"
  # v10 3.3: --run-ready runs ready.sh even when the local stack is not started and no ready.json exists.
  : >"$doc_ran"
  doc_skip_rc=0
  env -u COMPOSE_PROJECT_NAME -u DOCKER_HOST -u DOCKER_CONTEXT -u HUGO_ENV_FILE -u DOCTOR_REQUIRE_READY -u DOCTOR_READY_FILE \
    PATH="$TMPDIR_TEST/doctor-bin:$DOCTOR_FAST_BIN:$PATH" ENV=local DOCTOR_STUB_MODE=write-ok DOCTOR_STUB_RAN="$doc_ran" \
    DOCTOR_STUB_SRC="$TMPDIR_TEST/ac1-ready.json" READY_OUT="$TMPDIR_TEST/doctor-forced-absent.json" \
    VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" RELEASE_JSON_FILE="$TMPDIR_TEST/nonexistent-release.json" \
    bash "$doc_root/scripts/ready/doctor.sh" --run-ready >"$TMPDIR_TEST/doctor-run-ready-unstarted.txt" 2>&1 || doc_skip_rc=$?
  [ -s "$doc_ran" ] || fail "AC3: --run-ready skipped ready.sh on an unstarted stack: $(cat "$TMPDIR_TEST/doctor-run-ready-unstarted.txt")"
  if grep -q 'Local stack not started yet' "$TMPDIR_TEST/doctor-run-ready-unstarted.txt"; then
    fail "AC3: --run-ready printed the unstarted-stack notice instead of running ready.sh"
  fi
  [ "$doc_skip_rc" -eq 0 ] || fail "AC3: --run-ready on an unstarted stack exited $doc_skip_rc: $(cat "$TMPDIR_TEST/doctor-run-ready-unstarted.txt")"
  local doc_bad_out_rc=0
  : >"$TMPDIR_TEST/doctor-not-a-dir"
  env -u COMPOSE_PROJECT_NAME -u DOCKER_HOST -u DOCKER_CONTEXT -u HUGO_ENV_FILE PATH="$TMPDIR_TEST/doctor-bin:$DOCTOR_FAST_BIN:$PATH" ENV=local DOCTOR_STUB_MODE=write-ok \
    DOCTOR_STUB_SRC="$TMPDIR_TEST/ac1-ready.json" READY_OUT="$TMPDIR_TEST/doctor-not-a-dir/ready.json" \
    VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" RELEASE_JSON_FILE="$TMPDIR_TEST/nonexistent-release.json" \
    DOCTOR_REQUIRE_READY=1 bash "$doc_root/scripts/ready/doctor.sh" >"$TMPDIR_TEST/doctor-bad-out.txt" 2>&1 || doc_bad_out_rc=$?
  [ "$doc_bad_out_rc" -eq 1 ] || fail "AC3: doctor.sh with an unwritable --out exited $doc_bad_out_rc (expected 1)"
  grep -q 'could not write ready.json to' "$TMPDIR_TEST/doctor-bad-out.txt" || fail "AC3: doctor.sh missing the unwritable --out failure: $(cat "$TMPDIR_TEST/doctor-bad-out.txt")"
  # v9 4A: a ready.sh that dies reports one failure, never a second "not found" for the removed
  # file; and a stale ready.json that cannot be removed (here a non-empty directory, which `rm -f`
  # refuses even as root) neither aborts doctor under `set -e` nor gets read.
  if grep -q 'ready.json not found\|exists but is not readable' "$TMPDIR_TEST/doctor-root-die.txt"; then
    fail "AC3: doctor.sh reported the removed ready.json a second time: $(cat "$TMPDIR_TEST/doctor-root-die.txt")"
  fi
  local doc_stale="$TMPDIR_TEST/doctor-stale-out" doc_stale_rc=0
  mkdir -p "$doc_stale/ready.json"
  : >"$doc_stale/ready.json/keep"
  env -u COMPOSE_PROJECT_NAME -u DOCKER_HOST -u DOCKER_CONTEXT -u HUGO_ENV_FILE PATH="$TMPDIR_TEST/doctor-bin:$DOCTOR_FAST_BIN:$PATH" ENV=local DOCTOR_STUB_MODE=die \
    READY_OUT="$doc_stale/ready.json" \
    VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" RELEASE_JSON_FILE="$TMPDIR_TEST/nonexistent-release.json" \
    DOCTOR_REQUIRE_READY=1 bash "$doc_root/scripts/ready/doctor.sh" >"$TMPDIR_TEST/doctor-stale.txt" 2>&1 || doc_stale_rc=$?
  [ "$doc_stale_rc" -eq 3 ] || fail "AC3: doctor.sh with an unremovable stale ready.json exited $doc_stale_rc (expected 3): $(cat "$TMPDIR_TEST/doctor-stale.txt")"
  grep -q 'exited 3 without writing ready.json' "$TMPDIR_TEST/doctor-stale.txt" || fail "AC3: doctor.sh aborted before reporting the dead ready.sh: $(cat "$TMPDIR_TEST/doctor-stale.txt")"
  grep -q 'could not remove the stale ready.json' "$TMPDIR_TEST/doctor-stale.txt" || fail "AC3: doctor.sh missing the stale-file warning: $(cat "$TMPDIR_TEST/doctor-stale.txt")"
  if grep -q 'ready.json not found\|exists but is not readable\|failed schema/redaction validation' "$TMPDIR_TEST/doctor-stale.txt"; then
    fail "AC3: doctor.sh read the stale ready.json: $(cat "$TMPDIR_TEST/doctor-stale.txt")"
  fi

  # 3A. The stdlib manifest reader used without PyYAML lists the same local-required keys.
  python3 - "$ROOT/scripts/secrets/manifest.yaml" "$TMPDIR_TEST" <<'PYEOF' || fail "AC3: stdlib manifest reader disagrees with PyYAML"
import sys
sys.path.insert(0, sys.argv[2])
import manifest_keys
with_yaml = manifest_keys.local_required_keys(sys.argv[1])
saved = sys.modules.get("yaml")
sys.modules["yaml"] = None
try:
    without_yaml = manifest_keys.local_required_keys(sys.argv[1])
finally:
    if saved is None:
        sys.modules.pop("yaml", None)
    else:
        sys.modules["yaml"] = saved
assert with_yaml and with_yaml == without_yaml, (with_yaml, without_yaml)
PYEOF

  # 5. Verify dotenv parsing parity (export, inline #, last-match-wins, __GENERATE*__ placeholders).
  local dotenv_fixture="$TMPDIR_TEST/dotenv-parity.env"
  python3 - "$ROOT/scripts/secrets/manifest.yaml" "$dotenv_fixture" "$TMPDIR_TEST" <<'PYEOF'
import secrets, sys
sys.path.insert(0, sys.argv[3])
from manifest_keys import local_required_keys
lines = []
for k in local_required_keys(sys.argv[1]):
    # First write a placeholder, then override with export + inline comment (last-match-wins).
    lines.append(f"{k}=__GENERATE_ED25519__")
    lines.append(f"export {k}={secrets.token_hex(32)} # inline comment")
with open(sys.argv[2], "w", encoding="utf-8") as fh:
    fh.write("\n".join(lines) + "\n")
PYEOF
  local dotenv_out="$TMPDIR_TEST/dotenv-ok.json"
  HUGO_ENV_FILE="$dotenv_fixture" run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$dotenv_out"
  python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); assert {c["id"]:c for c in d["checks"]}["secrets"]["ok"] is True' "$dotenv_out"

  # Appending a __GENERATE_ED25519__ placeholder later must override and fail secrets check.
  printf '\nSESSION_SIGNING_KEY=__GENERATE_ED25519__\n' >>"$dotenv_fixture"
  local dotenv_fail_out="$TMPDIR_TEST/dotenv-fail.json"
  local drc=0
  SESSION_SIGNING_KEY="" HUGO_ENV_FILE="$dotenv_fixture" run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$dotenv_fail_out" || drc=$?
  [ "$drc" -eq 1 ] || fail "AC3: expected __GENERATE_ED25519__ override to fail secrets check"
  python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); assert {c["id"]:c for c in d["checks"]}["secrets"]["ok"] is False' "$dotenv_fail_out"

  # 6. Verify planned /api/v1/me 501 application/problem+json passes pre-AUTH-ENFORCER,
  # while READY_REQUIRE_LIVE_ME=1 rejects 501 and non-problem+json 501 always fails.
  local planned_out="$TMPDIR_TEST/planned-501.json"
  READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
    run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$planned_out"
  python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["token-mint"]; assert c["ok"] is True and c["status"]=="501", c' "$planned_out"

  # Once getMe is x-status: implemented, a planned 501 is a failure.
  local impl_out="$TMPDIR_TEST/implemented-501.json"
  local irc=0
  READY_ME_OPENAPI_FILE="$ME_IMPLEMENTED_YAML" READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
    run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$impl_out" || irc=$?
  [ "$irc" -eq 1 ] || fail "AC3: implemented getMe must reject HTTP 501 (got rc=$irc)"
  python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["token-mint"]; assert c["ok"] is False and c["status"]=="501" and "planned=false" in c["detail"], c' "$impl_out"

  local live_req_out="$TMPDIR_TEST/live-501.json"
  local lrc=0
  READY_REQUIRE_LIVE_ME=1 READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
    run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$live_req_out" || lrc=$?
  [ "$lrc" -eq 1 ] || fail "AC3: READY_REQUIRE_LIVE_ME=1 should fail on HTTP 501"

  local bad501_out="$TMPDIR_TEST/bad-501.json"
  local brc=0
  READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-bad-501" \
    run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$bad501_out" || brc=$?
  [ "$brc" -eq 1 ] || fail "AC3: non-problem+json HTTP 501 should fail"

  # Live /api/v1/me MUST require HTTP 200 (never accept 401 or 403 as ok: true).
  for reject_code in 401 403; do
    local rej_out="$TMPDIR_TEST/live-${reject_code}.json"
    local rrc=0
    READY_REQUIRE_LIVE_ME=1 READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-${reject_code}" \
      run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$rej_out" || rrc=$?
    [ "$rrc" -eq 1 ] || fail "AC3: READY_REQUIRE_LIVE_ME=1 must fail on HTTP ${reject_code}"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["token-mint"]; assert c["ok"] is False and c["status"]==sys.argv[2], c' "$rej_out" "$reject_code"
  done

  # v11 3: a 200 that is not a JSON object (a web SPA's index.html, a JSON list) fails token-mint.
  local spa_case
  for spa_case in html json-list; do
    local spa_out="$TMPDIR_TEST/me-200-${spa_case}.json" spa_rc=0
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-${spa_case}" \
      run_ready_env local bash "$ROOT/scripts/ready.sh" --env local --out "$spa_out" || spa_rc=$?
    [ "$spa_rc" -eq 1 ] || fail "AC3: a 200 ${spa_case} /api/v1/me must fail token-mint (got rc=$spa_rc)"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["token-mint"]; assert c["ok"] is False and c["status"]=="not-json" and "non-JSON 200" in c["detail"], c' "$spa_out"
  done

  # v11 3 / v12 3: local Postgres probes the endpoint migrate.ResolveDSN connects to, host and port
  # from one source: READY_POSTGRES_* > an exported DATABASE_URL (its port, else 5432, never
  # POSTGRES_PORT) > POSTGRES_* from the environment or env file (127.0.0.1 default) > the env
  # file's DATABASE_URL > 127.0.0.1:5432. HUGO_BASE_URL comes only from the env file, and the
  # ingress check uses it. 00-core.sh runs alone; only its postgres and ingress lines are read.
  local pg_case pg_env pg_json pg_extra
  for pg_case in file-url file-pg-keys env-url url-over-host url-default-port; do
    pg_env="$TMPDIR_TEST/pg-${pg_case}.env" pg_extra=()
    printf 'HUGO_BASE_URL=http://127.0.0.1:%s\n' "$HTTP_PORT" >"$pg_env"
    case "$pg_case" in
      file-url) printf 'DATABASE_URL=postgres://hugo:FileOnlyPw3@localhost:%s/hugo\n' "$PG_PORT" >>"$pg_env" ;;
      file-pg-keys) printf 'POSTGRES_PORT=%s\nDATABASE_URL=postgres://hugo:hugo@postgres:5432/hugo\n' "$PG_PORT" >>"$pg_env" ;;
      env-url) pg_extra=(DATABASE_URL="postgres://hugo:EnvPw4@localhost:${PG_PORT}/hugo") ;;
      url-over-host) pg_extra=(DATABASE_URL="postgres://hugo:EnvPw5@localhost:${PG_PORT}/hugo" POSTGRES_HOST=pg.invalid POSTGRES_PORT=1) ;;
      url-default-port) pg_extra=(DATABASE_URL="postgres://hugo:EnvPw6@localhost/hugo" POSTGRES_PORT="$PG_PORT") ;;
    esac
    pg_json="$(env -u READY_POSTGRES_HOST -u READY_POSTGRES_PORT -u HUGO_BASE_URL ENV=local HUGO_ENV=local HUGO_ENV_FILE="$pg_env" \
      READY_REDIS_CMD=true READY_MIGRATE_CMD="$STUB_MIGRATE" READY_GCS_URL="http://127.0.0.1:${HTTP_PORT}" \
      READY_MAILPIT_URL="http://127.0.0.1:${HTTP_PORT}" \
      READY_HUGO_BIN="$HUGO_BIN" ${pg_extra[@]+"${pg_extra[@]}"} bash "$ROOT/scripts/ready.d/00-core.sh" 2>/dev/null || true)"
    printf '%s\n' "$pg_json" | python3 -c '
import json, sys
port, case, http_port = sys.argv[1], sys.argv[2], sys.argv[3]
rows = {r["id"]: r for r in (json.loads(l) for l in sys.stdin if l.strip().startswith("{"))}
pg, ing = rows["postgres"], rows["ingress"]
assert ing["ok"] is True and f"http://127.0.0.1:{http_port}/_ready/ingress" in ing["detail"], (case, ing)
if case == "url-default-port":
    # The URL has no port: 5432, not POSTGRES_PORT from another source.
    assert "localhost:5432" in pg["detail"] and f":{port}" not in pg["detail"], (case, pg)
else:
    host = "127.0.0.1" if case == "file-pg-keys" else "localhost"
    assert pg["ok"] is True and f"on {host}:{port}" in pg["detail"], (case, pg)
' "$PG_PORT" "$pg_case" "$HTTP_PORT" || fail "AC3: local postgres/ingress case ${pg_case} probed the wrong endpoint: ${pg_json}"
  done

  # 7. Verify cloud drop-in scoping, Terraform context resolution, EDGE_* + secret-stripped
  # EDGE_TF_OUTPUTS_JSON exports, WIF NO_IMPERSONATE=1 relative TF_ENVS_DIR & backend.hcl +
  # .terraform/terraform.tfstate stripping, cloud buckets/secrets impersonation, auto-deleted
  # migrate hook Job GKE fallbacks (--healthcheck /readyz, readyReplicas, explicit /readyz),
  # and dev Secret Manager signing key fetch (failing closed if GSM lookup fails).
  local cloud_tf_dir="$TMPDIR_TEST/tf-envs"
  mkdir -p "$cloud_tf_dir/dev/.terraform"
  cat >"$cloud_tf_dir/dev/backend.hcl" <<'EOF'
bucket                      = "hugo-dev-proj1-hugo-tfstate"
prefix                      = "env/dev"
impersonate_service_account = "hugo-installer@hugo-dev-proj1.iam.gserviceaccount.com"
EOF
  cat >"$cloud_tf_dir/dev/.terraform/terraform.tfstate" <<'EOF'
{
  "version": 3,
  "backend": {
    "type": "gcs",
    "config": {
      "bucket": "hugo-dev-proj1-hugo-tfstate",
      "prefix": "env/dev",
      "impersonate_service_account": "hugo-installer@hugo-dev-proj1.iam.gserviceaccount.com"
    }
  }
}
EOF

  local tf_outputs_file="$TMPDIR_TEST/tf-outputs.json"
  cat >"$tf_outputs_file" <<EOF
{
  "project_id": {"value": "hugo-dev-proj1"},
  "edge_domain": {"value": "dev.hugo.example"},
  "edge_certificate_name": {"value": "hugo-dev-edge-cert"},
  "edge_hosts": {"value": {"app": "app.dev.hugo.example", "api": "api.dev.hugo.example", "otlp": "otlp.dev.hugo.example"}},
  "blobs_bucket_name": {"value": "hugo-dev-proj1-blobs"},
  "releases_bucket_name": {"value": "hugo-dev-proj1-releases"},
  "plugins_bucket_name": {"value": "hugo-dev-proj1-plugins"},
  "sql_user_password": {"sensitive": true, "value": "SuperSensitiveSqlPassword"}
}
EOF

  local gcloud_log="$GCLOUD_LOG"

  local cloud_d="$TMPDIR_TEST/cloud-ready.d"
  local ran_dir="$TMPDIR_TEST/cloud-ran"
  mkdir -p "$cloud_d" "$ran_dir"
  ln -s "$ROOT/scripts/ready.d/00-core.sh" "$cloud_d/00-core.sh"
  # ready.sh runs every drop-in in every ENV (no name- or content-based pre-skips); each one
  # self-gates on ENV. These ENV-aware stubs record that they ran, including one whose body
  # mentions the local Compose CLI.
  local dropin
  for dropin in 10-cloud.sh 10-web.sh 15-healthshim.sh 20-fakes.sh 20-hugod.sh 22-bifrost.sh 25-otel.sh 60-vertex.sh; do
    python3 - "$cloud_d/$dropin" "$ran_dir" <<'PYEOF'
import pathlib, sys
path, ran_dir = pathlib.Path(sys.argv[1]), sys.argv[2]
stem = path.stem.split("-", 1)[1]
path.write_text(
    "#!/usr/bin/env bash\n"
    "# local variant would use " + "docker " + "compose\n"
    f"touch {ran_dir}/{path.name}\n"
    f'printf \'{{"id":"ran-{stem}","ok":true,"status":"skipped","detail":"{path.name} self-gated on ENV=%s","fix":""}}\\n\' "$ENV"\n'
)
path.chmod(0o755)
PYEOF
  done
  # 50-edge.sh verifies resolved cloud URLs, EDGE_* exports, secret-stripped 0600 EDGE_TF_OUTPUTS_JSON,
  # and WIF stripped backend.hcl + .terraform/terraform.tfstate:
  cat >"$cloud_d/50-edge.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[ "${HUGO_BASE_URL:-}" = "https://app.dev.hugo.example" ] || { echo "bad HUGO_BASE_URL=${HUGO_BASE_URL:-}" >&2; exit 1; }
[ "${HUGO_API_URL:-}" = "https://api.dev.hugo.example" ] || { echo "bad HUGO_API_URL=${HUGO_API_URL:-}" >&2; exit 1; }
[ "${HUGO_OTLP_URL:-}" = "https://otlp.dev.hugo.example" ] || { echo "bad HUGO_OTLP_URL=${HUGO_OTLP_URL:-}" >&2; exit 1; }
[ "${EDGE_BASE_DOMAIN:-}" = "dev.hugo.example" ] || { echo "bad EDGE_BASE_DOMAIN=${EDGE_BASE_DOMAIN:-}" >&2; exit 1; }
[ "${EDGE_APP_URL:-}" = "https://app.dev.hugo.example" ] || { echo "bad EDGE_APP_URL=${EDGE_APP_URL:-}" >&2; exit 1; }
[ "${EDGE_API_URL:-}" = "https://api.dev.hugo.example" ] || { echo "bad EDGE_API_URL=${EDGE_API_URL:-}" >&2; exit 1; }
[ "${EDGE_OTLP_URL:-}" = "https://otlp.dev.hugo.example" ] || { echo "bad EDGE_OTLP_URL=${EDGE_OTLP_URL:-}" >&2; exit 1; }
[ "${EDGE_CERT_NAME:-}" = "hugo-dev-edge-cert" ] || { echo "bad EDGE_CERT_NAME=${EDGE_CERT_NAME:-}" >&2; exit 1; }
[ -n "${EDGE_TF_OUTPUTS_JSON:-}" ] && [ -r "${EDGE_TF_OUTPUTS_JSON}" ] || { echo "missing EDGE_TF_OUTPUTS_JSON" >&2; exit 1; }
if grep -q 'SuperSensitiveSqlPassword' "${EDGE_TF_OUTPUTS_JSON}"; then
  echo "sensitive output leaked into EDGE_TF_OUTPUTS_JSON" >&2
  exit 1
fi
if [ "${NO_IMPERSONATE:-0}" = "1" ]; then
  [ -z "${IMPERSONATE_SA:-}" ] || { echo "IMPERSONATE_SA not empty under NO_IMPERSONATE=1" >&2; exit 1; }
  [ -z "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" ] || { echo "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT not empty" >&2; exit 1; }
  # `grep -q` on a missing file exits 2, which `if` reads as "not found"; check the mirror first.
  if [ ! -f "${TF_ENVS_DIR}/dev/backend.hcl" ] || [ ! -f "${TF_ENVS_DIR}/dev/.terraform/terraform.tfstate" ]; then
    echo "TF_ENVS_DIR mirror lacks backend.hcl or .terraform/terraform.tfstate under NO_IMPERSONATE=1" >&2
    exit 1
  fi
  if grep -q 'impersonate_service_account' "${TF_ENVS_DIR}/dev/backend.hcl"; then
    echo "backend.hcl still had impersonate_service_account under NO_IMPERSONATE=1" >&2
    exit 1
  fi
  if grep -q 'impersonate_service_account' "${TF_ENVS_DIR}/dev/.terraform/terraform.tfstate"; then
    echo "terraform.tfstate still had impersonate_service_account under NO_IMPERSONATE=1" >&2
    exit 1
  fi
fi
printf '{"id":"edge","ok":true,"status":"200","detail":"cloud edge verified","fix":""}\n'
EOF
  chmod +x "$cloud_d/50-edge.sh"

  # 7a. Run cloud dev WITH impersonation enabled (auto-discovered from backend.hcl + TF outputs;
  # GKE dependency and migration checks pass via the API server proxy to Service
  # hugo-cloud-api:8080 /readyz, never `kubectl exec` into the distroless image).
  : >"$gcloud_log"
  : >"$KUBECTL_LOG"
  local cloud_out_imp="$TMPDIR_TEST/cloud-dev-imp.json"
  TF_ENVS_DIR="$cloud_tf_dir" \
    READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$cloud_d" \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
    SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$cloud_out_imp" \
    || fail "AC3: cloud dev (impersonation) run failed: $(cat "$cloud_out_imp" 2>/dev/null)"

  python3 "$ROOT/scripts/ready/validate.py" "$cloud_out_imp" "$ROOT/scripts/ready/schema.json"
  python3 - "$cloud_out_imp" "$gcloud_log" "$ran_dir" "$KUBECTL_LOG" <<'PYEOF'
import json, os, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is True, doc
by_id = {c["id"]: c for c in doc["checks"]}
svc_proxy = "kubectl get --raw /api/v1/namespaces/hugo/services/http:hugo-cloud-api:8080/proxy/readyz"
for cid in ("postgres", "redis"):
    assert by_id[cid]["ok"] is True and by_id[cid]["status"] == "ok", by_id[cid]
    assert svc_proxy in by_id[cid]["detail"], by_id[cid]
assert by_id["bucket-blobs"]["ok"] is True and "hugo-dev-proj1-blobs" in by_id["bucket-blobs"]["detail"]
assert by_id["bucket-releases"]["ok"] is True
assert by_id["bucket-plugins"]["ok"] is True
mig = by_id["migrations"]
assert mig["ok"] is True and svc_proxy in mig["detail"] and "0 pending migrations" in mig["detail"], mig
assert by_id["secrets"]["ok"] is True
assert by_id["token-mint"]["ok"] is True and by_id["token-mint"]["status"] == "501"
assert by_id["edge"]["ok"] is True
assert "cloud-urls" not in by_id, by_id["cloud-urls"]
kube = open(sys.argv[4], encoding="utf-8").read()
assert "exec " not in kube, f"kubectl exec must never be used:\n{kube}"
assert kube.count("get --raw") == 1, f"/readyz must be fetched once and cached:\n{kube}"

ran = set(os.listdir(sys.argv[3]))
for name in ("10-cloud.sh", "10-web.sh", "15-healthshim.sh", "20-fakes.sh", "20-hugod.sh", "22-bifrost.sh", "25-otel.sh", "60-vertex.sh"):
    assert name in ran, f"{name} was not executed in ENV=dev (ran: {sorted(ran)})"
    cid = "ran-" + name[:-3].split("-", 1)[1]
    assert by_id[cid]["detail"] == f"{name} self-gated on ENV=dev", by_id[cid]

log = open(sys.argv[2], encoding="utf-8").read()
assert "--project=hugo-dev-proj1" in log, log
assert "--impersonate-service-account=hugo-installer@hugo-dev-proj1.iam.gserviceaccount.com" in log, log
assert "secrets versions access latest --secret=hugo-session-signing-key" in log, log
PYEOF

  # 7b. Run cloud dev WITH NO_IMPERSONATE=1 (WIF), stale GOOGLE_IMPERSONATE_SERVICE_ACCOUNT,
  # relative TF_ENVS_DIR, and every /readyz proxy returning 503: migrations, postgres and redis
  # fail closed even though the deployment reports ready replicas.
  : >"$gcloud_log"
  local cloud_out_wif="$TMPDIR_TEST/cloud-dev-wif.json"
  local rel_tf_dir
  rel_tf_dir="$(python3 -c 'import os,sys; print(os.path.relpath(os.path.realpath(sys.argv[1]), os.path.realpath(sys.argv[2])))' "$cloud_tf_dir" "$ROOT")"
  local wif_rc=0
  NO_IMPERSONATE=1 \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="stale@hugo-dev-proj1.iam.gserviceaccount.com" \
    TF_ENVS_DIR="$rel_tf_dir" \
    READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$cloud_d" \
    STUB_KUBECTL_PROXY=down \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
    SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$cloud_out_wif" || wif_rc=$?
  [ "$wif_rc" -eq 1 ] || fail "AC3: failing /readyz proxy must fail cloud dev (got rc=$wif_rc)"

  python3 "$ROOT/scripts/ready/validate.py" "$cloud_out_wif" "$ROOT/scripts/ready/schema.json"
  python3 - "$cloud_out_wif" "$gcloud_log" <<'PYEOF'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is False, doc
by_id = {c["id"]: c for c in doc["checks"]}
for cid in ("migrations", "postgres", "redis"):
    c = by_id[cid]
    assert c["ok"] is False and c["status"] == "not-ready", c
    assert "replica" not in c["detail"], c
assert by_id["edge"]["ok"] is True, by_id["edge"]
assert by_id["secrets"]["ok"] is True and by_id["token-mint"]["ok"] is True
log = open(sys.argv[2], encoding="utf-8").read()
assert "--impersonate-service-account" not in log, f"unexpected impersonation under NO_IMPERSONATE=1:\n{log}"
PYEOF

  # 7b-ii. Without kubectl, READY_API_READYZ_URL verifies postgres, redis and migrations from the
  # /readyz checks map, and a 503 not_ready payload fails all three.
  local core_only_d="$TMPDIR_TEST/core-only-ready.d"
  mkdir -p "$core_only_d"
  ln -s "$ROOT/scripts/ready.d/00-core.sh" "$core_only_d/00-core.sh"
  local readyz_out="$TMPDIR_TEST/cloud-dev-readyz-url.json"
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" KUBECTL_BIN="$MISSING_BIN" \
    READY_API_READYZ_URL="http://127.0.0.1:${HTTP_PORT}/cloud-readyz" \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$readyz_out" \
    || fail "AC3: READY_API_READYZ_URL cloud run failed: $(cat "$readyz_out" 2>/dev/null)"
  python3 -c 'import json,sys; b={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}; assert all(b[k]["ok"] is True and b[k]["status"]=="ok" for k in ("postgres","redis","migrations")), b' "$readyz_out"

  local readyz_down_out="$TMPDIR_TEST/cloud-dev-readyz-down.json"
  local down_rc=0
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" KUBECTL_BIN="$MISSING_BIN" \
    READY_API_READYZ_URL="http://127.0.0.1:${HTTP_PORT}/cloud-readyz-down" \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$readyz_down_out" || down_rc=$?
  [ "$down_rc" -eq 1 ] || fail "AC3: 503 /readyz must fail cloud dev (got rc=$down_rc)"
  python3 -c 'import json,sys; b={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}; assert all(b[k]["ok"] is False and b[k]["status"]=="not-ready" for k in ("postgres","redis","migrations")), b' "$readyz_down_out"

  # 7b-iii. READY_API_READYZ_URL wins even with a working kubectl on PATH: a 503 URL fails all
  # three checks without consulting the cluster, and a 200 from a different build fails on version.
  local url_case url_out url_rc
  for url_case in cloud-readyz-down cloud-readyz-stale; do
    url_out="$TMPDIR_TEST/cloud-dev-${url_case}-kubectl.json"
    url_rc=0
    : >"$KUBECTL_LOG"
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$core_only_d" \
      READY_API_READYZ_URL="http://127.0.0.1:${HTTP_PORT}/${url_case}" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$url_out" || url_rc=$?
    [ "$url_rc" -eq 1 ] || fail "AC3: READY_API_READYZ_URL=${url_case} must fail with kubectl on PATH (got rc=$url_rc)"
    python3 - "$url_out" "$KUBECTL_LOG" "$url_case" <<'PYEOF'
import json, sys
by_id = {c["id"]: c for c in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}
for cid in ("postgres", "redis", "migrations"):
    c = by_id[cid]
    assert c["ok"] is False and c["status"] == "not-ready" and "GET http://127.0.0.1:" in c["detail"], c
    if sys.argv[3] == "cloud-readyz-stale":
        assert "version 0.0.0.1.0.stale != expected" in c["detail"], c
kube = open(sys.argv[2], encoding="utf-8").read()
assert "get --raw" not in kube and "get job" not in kube, f"kubectl consulted despite READY_API_READYZ_URL:\n{kube}"
PYEOF
  done

  # 7b-iv. The Ready pod's proxy (never a listed non-Ready pod) answers /readyz, so the
  # unavailable Service proxy is not consulted.
  local pod_proxy_out="$TMPDIR_TEST/cloud-dev-pod-proxy.json"
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" STUB_KUBECTL_PROXY=svc-fail STUB_KUBECTL_PODS=ready \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$pod_proxy_out" \
    || fail "AC3: pod proxy /readyz fallback failed: $(cat "$pod_proxy_out" 2>/dev/null)"
  python3 -c 'import json,sys; b={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}; assert all(b[k]["ok"] is True and "/pods/hugo-cloud-api-7f9c-abcde:8080/proxy/readyz" in b[k]["detail"] for k in ("postgres","redis","migrations")), b' "$pod_proxy_out"

  # v10 2.5: a listed Ready pod's failing /readyz is the verdict; the Service proxy, which may
  # answer from another replica, is not asked to overrule it.
  local pod_down_out="$TMPDIR_TEST/cloud-dev-pod-down.json" pod_down_rc=0
  : >"$KUBECTL_LOG"
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" STUB_KUBECTL_PROXY=pod-down STUB_KUBECTL_PODS=ready \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$pod_down_out" || pod_down_rc=$?
  [ "$pod_down_rc" -eq 1 ] || fail "AC3: a failing pod /readyz was overruled (rc=$pod_down_rc): $(cat "$pod_down_out" 2>/dev/null)"
  if grep -q 'get --raw /api/v1/namespaces/hugo/services/' "$KUBECTL_LOG"; then
    fail "AC3: the Service proxy was asked after the Ready pod's /readyz failed: $(cat "$KUBECTL_LOG")"
  fi
  python3 -c 'import json,sys; b={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}; assert b["postgres"]["ok"] is False, b["postgres"]' "$pod_down_out"
  # With no Ready pod listed, the Service proxy answers.
  local svc_only_out="$TMPDIR_TEST/cloud-dev-svc-only.json"
  : >"$KUBECTL_LOG"
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" STUB_KUBECTL_PROXY=pod-down STUB_KUBECTL_PODS=none \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$svc_only_out" \
    || fail "AC3: the Service proxy fallback without a Ready pod failed: $(cat "$svc_only_out" 2>/dev/null)"
  grep -q 'get --raw /api/v1/namespaces/hugo/services/' "$KUBECTL_LOG" || fail "AC3: no Service proxy call without a Ready pod"

  # 7b-iv-b (v8 1A). During a rollout the pod proxy skips a terminating pod and prefers the Ready
  # pod whose app.kubernetes.io/version label is the expected version over an older Ready pod.
  local rollout_out="$TMPDIR_TEST/cloud-dev-pod-rollout.json" rollout_rc=0
  : >"$KUBECTL_LOG"
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" STUB_KUBECTL_PROXY=svc-fail STUB_KUBECTL_PODS=rollout \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$rollout_out" || rollout_rc=$?
  [ "$rollout_rc" -eq 0 ] || fail "AC3: rollout pod selection exited $rollout_rc: $(cat "$rollout_out" 2>/dev/null)"
  python3 - "$rollout_out" "$KUBECTL_LOG" <<'PYEOF' || fail "AC3: rollout pod selection picked a stale or terminating pod"
import json, sys
doc = json.load(open(sys.argv[1]))
b = {x["id"]: x for x in doc["checks"]}
assert doc["ok"] is True, doc
for k in ("postgres", "redis", "migrations"):
    assert b[k]["ok"] is True and "/pods/hugo-cloud-api-7f9c-abcde:8080/proxy/readyz" in b[k]["detail"], b[k]
kube = open(sys.argv[2], encoding="utf-8").read()
assert "4b4b-termx" not in kube and "5a1a-oldxx" not in kube, kube
PYEOF
  # With no expected-version pod, any Ready non-terminating pod is still used (never the
  # terminating one).
  python3 - "$ROOT/scripts/ready.d/00-core.sh" <<'PYEOF' || fail "AC3: cloud_api_ready_pod awk selection"
import re, subprocess, sys
src = open(sys.argv[1], encoding="utf-8").read()
prog = re.search(r"awk -F '\\t' -v want=\"\$\{EXPECTED_VERSION:-\}\" '(.*?)'", src, re.S).group(1)
rows = "a\t2026-01-01T00:00:00Z\t9\tTrue\nb\t\t1\tFalse\nc\t\t1\tTrue\nd\t\t2\tTrue\n"
def pick(want):
    return subprocess.run(["awk", "-F", "\t", "-v", f"want={want}", prog], input=rows, capture_output=True, text=True).stdout.strip()
assert pick("2") == "d", pick("2")
assert pick("9") == "c", pick("9")
assert pick("") == "c", pick("")
PYEOF

  # 7b-v. Hostless cloud DSNs (Cloud SQL Unix socket URI, keyword/value DSN, unix:// Redis) are
  # never probed on 127.0.0.1, even though the loopback stubs listen on the configured ports: with
  # no /readyz source they fail closed as unverified, and with kubectl the proxy decides.
  local dsn_case dsn_out dsn_rc
  for dsn_case in "postgresql://hugo@/hugo?host=/cloudsql/hugo-dev-proj1:us-central1:hugo" "host=/cloudsql/hugo-dev-proj1:us-central1:hugo dbname=hugo user=hugo"; do
    dsn_out="$TMPDIR_TEST/cloud-dev-hostless.json"
    dsn_rc=0
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$core_only_d" KUBECTL_BIN="$MISSING_BIN" \
      DATABASE_URL="$dsn_case" REDIS_URL="unix:///var/run/redis/redis.sock" \
      READY_POSTGRES_PORT="$PG_PORT" READY_REDIS_PORT="$REDIS_PORT" READY_MIGRATE_CMD="$STUB_MIGRATE" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$dsn_out" || dsn_rc=$?
    [ "$dsn_rc" -eq 1 ] || fail "AC3: hostless DSN without a /readyz source must fail closed (got rc=$dsn_rc)"
    python3 - "$dsn_out" <<'PYEOF'
import json, sys
by_id = {c["id"]: c for c in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}
for cid, src in (("postgres", "DATABASE_URL"), ("redis", "REDIS_URL")):
    c = by_id[cid]
    assert c["ok"] is False and c["status"] == "unverified", c
    assert f"{src} names no TCP host" in c["detail"] and "127.0.0.1" not in c["detail"], c
PYEOF
  done
  local dsn_proxy_out="$TMPDIR_TEST/cloud-dev-hostless-proxy.json"
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" \
    DATABASE_URL="postgresql://hugo@/hugo?host=/cloudsql/hugo-dev-proj1:us-central1:hugo" \
    REDIS_URL="unix:///var/run/redis/redis.sock" \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$dsn_proxy_out" \
    || fail "AC3: hostless DSNs with the /readyz proxy failed: $(cat "$dsn_proxy_out" 2>/dev/null)"
  python3 -c 'import json,sys; b={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}; assert all(b[k]["ok"] is True and "proxy/readyz" in b[k]["detail"] and "127.0.0.1" not in b[k]["detail"] for k in ("postgres","redis")), b' "$dsn_proxy_out"

  # v10 2.1-2.3 / v11 5: run from outside the repo with a relative READY_CHECKS_DIR and
  # HUGO_ENV_FILE. (i) The Postgres/Redis endpoints and credentials come only from that env file
  # and the run passes; (ii) READY_*_HOST/PORT beat the hosts of exported URLs. DSN credentials
  # never reach a python argv in either run.
  local argv_bin="$TMPDIR_TEST/argv-bin" argv_log="$TMPDIR_TEST/python-argv.log"
  mkdir -p "$argv_bin"
  printf '#!/usr/bin/env bash\nprintf "%%s\\n" "$*" >>"%s"\nexec "%s" "$@"\n' "$argv_log" "$(command -v python3)" >"$argv_bin/python3"
  chmod +x "$argv_bin/python3"
  : >"$argv_log"
  printf 'DATABASE_URL=postgresql://hugo:FilePgPass72@127.0.0.1:%s/hugo\nREDIS_URL=redis://:TopSecretRedisPass99@127.0.0.1:%s/0\n' \
    "$PG_PORT" "$REDIS_PORT" >"$TMPDIR_TEST/rel-cloud.env"
  local prec_case prec_out prec_rc
  for prec_case in file-only override; do
    prec_out="$TMPDIR_TEST/cloud-dev-${prec_case}.json"
    prec_rc=0
    (
      cd "$TMPDIR_TEST"
      if [ "$prec_case" = "override" ]; then
        export DATABASE_URL="postgresql://hugo:ArgvPgPass71@pg.invalid:6543/hugo"
        export REDIS_URL="redis://:TopSecretRedisPass99@redis.invalid:7654/0"
        export READY_POSTGRES_HOST=127.0.0.1 READY_POSTGRES_PORT="$PG_PORT"
        export READY_REDIS_HOST=127.0.0.1 READY_REDIS_PORT="$REDIS_PORT"
      fi
      # The file-only run names the env file through ENV_FILE alone (HUGO_ENV_FILE unset).
      env_file_args=(HUGO_ENV_FILE="rel-cloud.env")
      [ "$prec_case" = "override" ] || env_file_args=(-u HUGO_ENV_FILE ENV_FILE="rel-cloud.env")
      PATH="$argv_bin:$PATH" NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
        READY_CHECKS_DIR="core-only-ready.d" READY_MIGRATE_CMD="$STUB_MIGRATE" \
        READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
        run_cloud_env dev env "${env_file_args[@]}" bash "$ROOT/scripts/ready.sh" --env dev --out "$prec_out"
    ) >"$TMPDIR_TEST/cloud-dev-${prec_case}.txt" 2>&1 || prec_rc=$?
    [ "$prec_rc" -eq 0 ] || fail "AC3: ${prec_case} run from a relative READY_CHECKS_DIR/HUGO_ENV_FILE exited $prec_rc: $(cat "$TMPDIR_TEST/cloud-dev-${prec_case}.txt")"
    python3 - "$prec_out" "$PG_PORT" "$REDIS_PORT" <<'PYEOF' || fail "AC3: ${prec_case} endpoints were not the expected ones: $(cat "$prec_out")"
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is True, doc
by_id = {c["id"]: c for c in doc["checks"]}
for cid, port, bad in (("postgres", sys.argv[2], "pg.invalid"), ("redis", sys.argv[3], "redis.invalid")):
    c = by_id[cid]
    assert c["ok"] is True and f"127.0.0.1:{port}" in c["detail"] and bad not in c["detail"], c
PYEOF
  done
  [ -s "$argv_log" ] || fail "AC3: the python3 argv wrapper was never called"
  if grep -q 'ArgvPgPass71\|FilePgPass72\|TopSecretRedisPass99' "$argv_log"; then
    fail "AC3: a DSN credential reached a python argv"
  fi

  # v12 2: ENV must match scripts/ready/schema.json (no leading, trailing or doubled hyphen); a bad
  # one exits 2 before cloud_context.py or any drop-in runs.
  local bad_env bad_rc
  for bad_env in dev- -dev qa--2; do
    bad_rc=0
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env="$bad_env" --out "$TMPDIR_TEST/rejected-env-name.json" \
      >"$TMPDIR_TEST/rejected-env-name.txt" 2>&1 || bad_rc=$?
    [ "$bad_rc" -eq 2 ] && grep -q "invalid ENV" "$TMPDIR_TEST/rejected-env-name.txt" && [ ! -e "$TMPDIR_TEST/rejected-env-name.json" ] \
      || fail "AC3: ENV=${bad_env} must be rejected with exit 2 (got $bad_rc): $(cat "$TMPDIR_TEST/rejected-env-name.txt")"
  done

  # v12 2: the runner and the core checks stay runnable by macOS /bin/bash 3.2 (no associative
  # arrays, mapfile/readarray, case-modifying or nameref expansions).
  if grep -nE 'declare -A|local -A|mapfile|readarray|declare -n|local -n|\$\{[A-Za-z_][A-Za-z0-9_]*(,,|\^\^)' \
    "$ROOT/scripts/ready.sh" "$ROOT/scripts/ready.d/00-core.sh"; then
    fail "AC3: scripts/ready.sh or 00-core.sh uses a bash 4+ construct"
  fi

  # v12 2: from another cwd, a relative TF_ENVS_DIR and a preset relative EDGE_TF_OUTPUTS_JSON reach
  # the drop-ins (cwd=REPO_ROOT) as absolute paths, and the outputs only as a 0600 secret-stripped
  # copy, never the caller's file with its sensitive values.
  local tfp_d="$TMPDIR_TEST/tf-paths-ready.d"
  mkdir -p "$tfp_d"
  cat >"$tfp_d/10-tf-paths.sh" <<'EOF'
#!/usr/bin/env bash
bad() { printf '{"id":"tf-paths","ok":false,"status":"bad","detail":"%s","fix":""}\n' "$1"; exit 0; }
case "${TF_ENVS_DIR:-}" in /*) [ -f "$TF_ENVS_DIR/dev/backend.hcl" ] || bad "TF_ENVS_DIR has no dev/backend.hcl" ;; *) bad "TF_ENVS_DIR is not absolute" ;; esac
case "${EDGE_TF_OUTPUTS_JSON:-}" in /*) ;; *) bad "EDGE_TF_OUTPUTS_JSON is not absolute" ;; esac
[ "$EDGE_TF_OUTPUTS_JSON" != "$PRESET_TF_OUTPUTS" ] || bad "the preset outputs file reached the drop-in"
[ "$(python3 -c 'import os, sys; print(oct(os.stat(sys.argv[1]).st_mode & 0o777))' "$EDGE_TF_OUTPUTS_JSON")" = 0o600 ] || bad "outputs copy is not 0600"
! grep -q 'SuperSensitiveSqlPassword\|sql_user_password' "$EDGE_TF_OUTPUTS_JSON" || bad "a sensitive output reached the drop-in"
grep -q '"edge_domain"' "$EDGE_TF_OUTPUTS_JSON" || bad "safe outputs are missing"
[ "${IMPERSONATE_SA:-}" = "hugo-installer@hugo-dev-proj1.iam.gserviceaccount.com" ] || bad "backend.hcl in the relative TF_ENVS_DIR was not read"
printf '{"id":"tf-paths","ok":true,"status":"ok","detail":"absolute, stripped, 0600","fix":""}\n'
EOF
  chmod +x "$tfp_d/10-tf-paths.sh"
  cp "$tf_outputs_file" "$TMPDIR_TEST/preset-tf-outputs.json"
  local tfp_out="$TMPDIR_TEST/tf-paths.json"
  (
    cd "$TMPDIR_TEST"
    TF_ENVS_DIR="tf-envs" EDGE_TF_OUTPUTS_JSON="preset-tf-outputs.json" READY_CHECKS_DIR="$tfp_d" \
      PRESET_TF_OUTPUTS="$TMPDIR_TEST/preset-tf-outputs.json" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$tfp_out"
  ) >"$TMPDIR_TEST/tf-paths.txt" 2>&1 || true
  python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["tf-paths"]; assert c["ok"] is True, c' "$tfp_out" \
    || fail "AC3: relative TF_ENVS_DIR / preset EDGE_TF_OUTPUTS_JSON not normalized and stripped: $(cat "$TMPDIR_TEST/tf-paths.txt")"
  [ -f "$TMPDIR_TEST/preset-tf-outputs.json" ] || fail "AC3: ready.sh removed the caller's EDGE_TF_OUTPUTS_JSON"

  # v11 2: in cloud mode the drop-ins see IMPERSONATE_SA, GOOGLE_IMPERSONATE_SERVICE_ACCOUNT and
  # CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT all set to the resolved SA (the caller's GOOGLE_ one
  # beats its stale CLOUDSDK_ one), or all exported empty (disabled, or none resolved); drop-in
  # output that is not UTF-8 is decoded with replacement instead of crashing the runner.
  local imp_d="$TMPDIR_TEST/imp-sync-ready.d"
  mkdir -p "$imp_d"
  cat >"$imp_d/10-imp-sync.sh" <<'EOF'
#!/usr/bin/env bash
for v in IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT; do
  if [ "${!v-unset}" != "${IMP_WANT:-}" ]; then
    printf '{"id":"imp-sync","ok":false,"status":"mismatch","detail":"%s is not the resolved SA","fix":""}\n' "$v"
    exit 0
  fi
done
printf '{"id":"imp-sync","ok":true,"status":"ok","detail":"impersonation variables agree","fix":""}\n'
EOF
  cat >"$imp_d/20-bytes.sh" <<'EOF'
#!/usr/bin/env bash
printf '\377\376 stderr bytes\n' >&2
printf '{"id":"bytes-dropin","ok":true,"status":"ok","detail":"raw \377 byte","fix":""}\n'
EOF
  chmod +x "$imp_d"/*.sh
  local imp_case imp_out imp_want imp_tf imp_extra
  local caller_sa="hugo-ops@hugo-dev-proj1.iam.gserviceaccount.com" stale_sa="stale@hugo-old-proj.iam.gserviceaccount.com"
  for imp_case in resolved disabled none; do
    imp_out="$TMPDIR_TEST/imp-sync-${imp_case}.json"
    imp_want="" imp_tf="$cloud_tf_dir"
    imp_extra=(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$caller_sa" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$stale_sa")
    case "$imp_case" in
      resolved) imp_want="$caller_sa" ;;
      disabled) imp_extra+=(NO_IMPERSONATE=1) ;;
      none) imp_tf="$EMPTY_TF_ENVS_DIR" imp_extra=(PROJECT=hugo-dev-proj1) ;;
    esac
    TF_ENVS_DIR="$imp_tf" READY_TF_OUTPUTS_JSON="$tf_outputs_file" READY_CHECKS_DIR="$imp_d" IMP_WANT="$imp_want" \
      run_cloud_env dev env "${imp_extra[@]}" bash "$ROOT/scripts/ready.sh" --env dev --out "$imp_out" \
      >"$TMPDIR_TEST/imp-sync-${imp_case}.txt" 2>&1 || true
    python3 - "$imp_out" <<'PYEOF' || fail "AC3: impersonation variables not synced (${imp_case}): $(cat "$TMPDIR_TEST/imp-sync-${imp_case}.txt")"
import json, sys
by_id = {c["id"]: c for c in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}
assert by_id["imp-sync"]["ok"] is True, by_id["imp-sync"]
assert by_id["bytes-dropin"]["ok"] is True and "\ufffd" in by_id["bytes-dropin"]["detail"], by_id["bytes-dropin"]
PYEOF
  done

  # v11 3: a required entry without its secret_id is invalid-manifest, never skipped; without
  # PyYAML, a manifest whose entries cannot be parsed is invalid-manifest, never "no secrets".
  printf 'version: 1\nsecrets:\n  - key: NO_ID_SECRET\n    env_var: NO_ID_SECRET\n    envs: [dev]\n    required_in: [dev]\n' \
    >"$TMPDIR_TEST/no-id-manifest.yaml"
  printf 'version: 1\nsecrets:\n    - key: MISINDENTED\n      secret_id: hugo-misindented\n' >"$TMPDIR_TEST/misindented-manifest.yaml"
  mkdir -p "$TMPDIR_TEST/no-yaml/yaml"
  printf 'raise ModuleNotFoundError("PyYAML hidden by ready_test.sh")\n' >"$TMPDIR_TEST/no-yaml/yaml/__init__.py"
  # v12 3: the stdlib reader drops unquoted inline `#` comments and reads indentless sequences.
  printf 'version: 1 # v\nsecrets: # list\n  - key: COMMENTED # k\n    secret_id: hugo-commented # id\n    envs: # e\n    - dev # d\n    required_in:\n    - "dev" # r\n' \
    >"$TMPDIR_TEST/commented-manifest.yaml"
  printf -- '- key: LISTED\n  secret_id: hugo-listed\n  required_in: [dev]\n' >"$TMPDIR_TEST/list-root-manifest.yaml"
  local man_case man_file man_out man_py
  for man_case in no-secret-id fallback-unparsable fallback-comments fallback-root-list; do
    man_out="$TMPDIR_TEST/manifest-${man_case}.json" man_py=""
    man_file="$TMPDIR_TEST/no-id-manifest.yaml"
    case "$man_case" in
      fallback-unparsable) man_file="$TMPDIR_TEST/misindented-manifest.yaml" man_py="$TMPDIR_TEST/no-yaml" ;;
      fallback-comments) man_file="$TMPDIR_TEST/commented-manifest.yaml" man_py="$TMPDIR_TEST/no-yaml" ;;
      fallback-root-list) man_file="$TMPDIR_TEST/list-root-manifest.yaml" man_py="$TMPDIR_TEST/no-yaml" ;;
    esac
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$core_only_d" SECRETS_MANIFEST="$man_file" PYTHONPATH="$man_py" READY_MIGRATE_CMD="$STUB_MIGRATE" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$man_out" >"$TMPDIR_TEST/manifest-${man_case}.txt" 2>&1 || true
    python3 - "$man_out" "$man_case" <<'PYEOF' || fail "AC3: manifest ${man_case} was not read as expected: $(cat "$TMPDIR_TEST/manifest-${man_case}.txt")"
import json, sys
c = {x["id"]: x for x in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}["secrets"]
if sys.argv[2] == "fallback-comments":
    assert c["ok"] is True and "All 1 required Secret Manager secret(s)" in c["detail"], c
    sys.exit(0)
assert c["ok"] is False and c["status"] == "invalid-manifest", c
want = {
    "no-secret-id": "required entry NO_ID_SECRET for ENV=dev has no secret_id",
    "fallback-unparsable": "no secret entry could be parsed",
    "fallback-root-list": "manifest root is not a mapping",
}[sys.argv[2]]
assert want in c["detail"], c
PYEOF
  done

  # v13: a flush that cannot print the recorded checks (here its redact helper is broken) exits
  # non-zero and says so, never 0 with no output. The same run checks that a __GENERATE*__
  # placeholder in the environment does not shadow the env file's SESSION_SIGNING_KEY (the token
  # command records the key it was given).
  local brk_root="$TMPDIR_TEST/broken-helpers" brk_rc=0
  mkdir -p "$brk_root/ready.d" "$brk_root/ready"
  cp "$ROOT/scripts/ready.d/00-core.sh" "$brk_root/ready.d/00-core.sh"
  ln -s "$ROOT/scripts/ready/cloud_context.py" "$brk_root/ready/cloud_context.py"
  printf 'raise ImportError("broken redact helper")\n' >"$brk_root/ready/redact.py"
  printf 'SESSION_SIGNING_KEY=%s\n' "$(printf 'f%.0s' $(seq 64))" >"$TMPDIR_TEST/signing-key.env"
  env ENV=local HUGO_ENV=local HUGO_REPO_ROOT="$ROOT" HUGO_ENV_FILE="$TMPDIR_TEST/signing-key.env" \
    SESSION_SIGNING_KEY=__GENERATE_HEX32__ READY_TOKEN_CMD="printf %s \"\$SESSION_SIGNING_KEY\" >'$TMPDIR_TEST/signing-key.used'; exit 1" \
    READY_POSTGRES_CMD=true READY_REDIS_CMD=true READY_MIGRATE_CMD="$STUB_MIGRATE" \
    READY_GCS_URL="http://127.0.0.1:${HTTP_PORT}" READY_MAILPIT_URL="http://127.0.0.1:${HTTP_PORT}" \
    HUGO_BASE_URL="http://127.0.0.1:${HTTP_PORT}" \
    bash "$brk_root/ready.d/00-core.sh" >"$TMPDIR_TEST/broken-flush.out" 2>"$TMPDIR_TEST/broken-flush.err" || brk_rc=$?
  [ "$brk_rc" -ne 0 ] && [ ! -s "$TMPDIR_TEST/broken-flush.out" ] \
    && grep -q "could not print the recorded checks" "$TMPDIR_TEST/broken-flush.err" \
    || fail "AC3: a failed 00-core.sh flush must exit non-zero and say so (rc=$brk_rc): $(cat "$TMPDIR_TEST/broken-flush.err")"
  [ "$(cat "$TMPDIR_TEST/signing-key.used" 2>/dev/null)" = "$(printf 'f%.0s' $(seq 64))" ] \
    || fail "AC3: an env __GENERATE*__ SESSION_SIGNING_KEY shadowed the env file's key: '$(cat "$TMPDIR_TEST/signing-key.used" 2>/dev/null)'"

  # v10 2.4: malformed config (a list-rooted secrets manifest, non-numeric ports) is a structured
  # failing check, never a Python traceback.
  local bad_cfg_out="$TMPDIR_TEST/cloud-dev-bad-config.json" bad_cfg_log="$TMPDIR_TEST/cloud-dev-bad-config.txt"
  printf -- '- name: not-a-mapping\n' >"$TMPDIR_TEST/list-manifest.yaml"
  NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$core_only_d" SECRETS_MANIFEST="$TMPDIR_TEST/list-manifest.yaml" \
    DATABASE_URL="postgresql://hugo@127.0.0.1:5432/hugo" REDIS_URL="redis://127.0.0.1:6379/0" \
    READY_POSTGRES_PORT="not-a-port" READY_REDIS_PORT="99999999" READY_MIGRATE_CMD="$STUB_MIGRATE" \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$bad_cfg_out" >"$bad_cfg_log" 2>&1 || true
  if grep -q 'Traceback' "$bad_cfg_log"; then
    fail "AC3: malformed config produced a traceback: $(cat "$bad_cfg_log")"
  fi
  python3 - "$bad_cfg_out" <<'PYEOF' || fail "AC3: malformed config was not a structured failure: $(cat "$bad_cfg_log")"
import json, sys
by_id = {c["id"]: c for c in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}
assert by_id["secrets"]["ok"] is False and by_id["secrets"]["status"] == "invalid-manifest", by_id["secrets"]
assert "not a mapping" in by_id["secrets"]["detail"], by_id["secrets"]
for cid in ("postgres", "redis"):
    assert by_id[cid]["ok"] is False and "Traceback" not in by_id[cid]["detail"], by_id[cid]
PYEOF

  # 7c. Verify cloud dev FAILS CLOSED on token-mint if GSM signing key fetch fails (no DefaultLocalSigningKey fallback).
  local cloud_out_smfail="$TMPDIR_TEST/cloud-dev-smfail.json"
  local sm_rc=0
  NO_IMPERSONATE=1 \
    TF_ENVS_DIR="$cloud_tf_dir" \
    READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
    READY_CHECKS_DIR="$cloud_d" \
    STUB_GCLOUD_SM_FAIL=1 \
    READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
    SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$cloud_out_smfail" || sm_rc=$?
  [ "$sm_rc" -eq 1 ] || fail "AC3: expected cloud dev GSM signing key failure to exit 1, got $sm_rc"
  python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["token-mint"]; assert c["ok"] is False and c["status"]=="missing-signing-key", c' "$cloud_out_smfail"

  # 7d. Verify cloud Redis `rediss://` TLS + percent-decoded AUTH password (CA file, cacert_b64, sslmode=require, wrong password).
  if command -v openssl >/dev/null 2>&1; then
    local tls_cert="$TMPDIR_TEST/redis-tls.crt"
    local tls_key="$TMPDIR_TEST/redis-tls.key"
    openssl req -x509 -newkey rsa:2048 -nodes -days 1 \
      -keyout "$tls_key" -out "$tls_cert" \
      -subj "/CN=127.0.0.1" -addext "subjectAltName=IP:127.0.0.1,DNS:localhost" \
      -addext "basicConstraints=critical,CA:TRUE" \
      -addext "keyUsage=critical,keyCertSign,digitalSignature,keyEncipherment" >/dev/null 2>&1

    local tls_port_file="$TMPDIR_TEST/redis-tls-port"
    python3 - "$tls_cert" "$tls_key" "$tls_port_file" <<'PYEOF' &
import socket, ssl, sys, threading, time

cert_path, key_path, port_file = sys.argv[1:4]
expected_pw = "p@ss#word/1"

def read_resp_cmd(conn):
    buf = b""
    while b"\r\n" not in buf:
        chunk = conn.recv(4096)
        if not chunk:
            return None
        buf += chunk
    first, rest = buf.split(b"\r\n", 1)
    if not first.startswith(b"*"):
        return [first.decode("utf-8", errors="replace")]
    argc = int(first[1:])
    parts = []
    for _ in range(argc):
        while b"\r\n" not in rest:
            chunk = conn.recv(4096)
            if not chunk:
                return None
            rest += chunk
        hdr, rest = rest.split(b"\r\n", 1)
        n = int(hdr[1:])
        while len(rest) < n + 2:
            chunk = conn.recv(4096)
            if not chunk:
                return None
            rest += chunk
        parts.append(rest[:n].decode("utf-8", errors="replace"))
        rest = rest[n + 2:]
    return parts

def handle(raw):
    try:
        raw.settimeout(10)
        tls_conn = ctx.wrap_socket(raw, server_side=True)
    except Exception:
        raw.close()
        return
    try:
        authed = False
        while True:
            cmd = read_resp_cmd(tls_conn)
            if not cmd:
                break
            op = cmd[0].upper()
            if op == "AUTH":
                pw = cmd[-1]
                if pw == expected_pw:
                    authed = True
                    tls_conn.sendall(b"+OK\r\n")
                else:
                    tls_conn.sendall(b"-WRONGPASS invalid\r\n")
            elif op == "PING":
                if authed:
                    tls_conn.sendall(b"+PONG\r\n")
                else:
                    tls_conn.sendall(b"-NOAUTH required\r\n")
    except Exception:
        pass
    finally:
        try:
            tls_conn.close()
        except Exception:
            pass

ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
ctx.load_cert_chain(certfile=cert_path, keyfile=key_path)
srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("127.0.0.1", 0))
srv.listen(16)
with open(port_file, "w", encoding="utf-8") as fh:
    fh.write(str(srv.getsockname()[1]))

# Serve until the test (or the cleanup trap) kills this process, however many connections the
# probes open; handshakes run in handler threads so a stalled client never blocks accept().
srv.settimeout(1.0)
while True:
    try:
        raw, _ = srv.accept()
    except socket.timeout:
        continue
    except OSError:
        time.sleep(0.05)
        continue
    threading.Thread(target=handle, args=(raw,), daemon=True).start()
PYEOF
    TLS_STUB_PID=$!
    for _ in $(seq 1 50); do
      [ -s "$tls_port_file" ] && break
      sleep 0.1
    done
    [ -s "$tls_port_file" ] || fail "AC3: rediss:// TLS stub server failed to start"
    local tls_port
    tls_port="$(cat "$tls_port_file")"
    local ca_b64
    ca_b64="$(python3 -c 'import base64,sys,urllib.parse; print(urllib.parse.quote(base64.b64encode(open(sys.argv[1],"rb").read()).decode(), safe=""))' "$tls_cert")"
    local tls_only_d="$TMPDIR_TEST/redis-tls-d"
    mkdir -p "$tls_only_d"
    ln -s "$ROOT/scripts/ready.d/00-core.sh" "$tls_only_d/00-core.sh"

    # 7d-i: REDIS_TLS_CA_FILE + percent-encoded password (%40, %23, %2F)
    local tls_out1="$TMPDIR_TEST/redis-tls-cafile.json"
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$tls_only_d" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
      SESSION_SIGNING_KEY="" \
      REDIS_TLS_CA_FILE="$tls_cert" \
      REDIS_URL="rediss://:p%40ss%23word%2F1@127.0.0.1:${tls_port}/0" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$tls_out1"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["redis"]; assert c["ok"] is True and c["detail"].startswith("Redis (rediss) PING -> PONG on 127.0.0.1:") and "readyz" not in c["detail"], c' "$tls_out1"

    # 7d-ii: cacert_b64 query parameter (no disk CA file needed)
    local tls_out2="$TMPDIR_TEST/redis-tls-cab64.json"
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$tls_only_d" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
      SESSION_SIGNING_KEY="" \
      REDIS_URL="rediss://:p%40ss%23word%2F1@127.0.0.1:${tls_port}/0?cacert_b64=${ca_b64}" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$tls_out2"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["redis"]; assert c["ok"] is True and c["detail"].startswith("Redis (rediss) PING -> PONG on 127.0.0.1:") and "readyz" not in c["detail"], c' "$tls_out2"

    # 7d-iii: sslmode=require without CA file
    local tls_out3="$TMPDIR_TEST/redis-tls-require.json"
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$tls_only_d" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
      SESSION_SIGNING_KEY="" \
      REDIS_URL="rediss://:p%40ss%23word%2F1@127.0.0.1:${tls_port}/0?sslmode=require" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$tls_out3"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["redis"]; assert c["ok"] is True and c["detail"].startswith("Redis (rediss) PING -> PONG on 127.0.0.1:") and "readyz" not in c["detail"], c' "$tls_out3"

    # 7d-iv: wrong password must fail redis check
    local tls_out4="$TMPDIR_TEST/redis-tls-wrongpw.json"
    local tls_bad_rc=0
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$tls_only_d" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
      SESSION_SIGNING_KEY="" \
      REDIS_TLS_CA_FILE="$tls_cert" \
      REDIS_URL="rediss://:wrongpass@127.0.0.1:${tls_port}/0" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$tls_out4" || tls_bad_rc=$?
    [ "$tls_bad_rc" -eq 1 ] || fail "AC3: rediss:// wrong password must fail"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["redis"]; assert c["ok"] is False, c' "$tls_out4"

    # 7d-v: the self-signed certificate is untrusted without a CA, cacert_b64 or sslmode=require,
    # and with no kubectl or READY_API_READYZ_URL there is no /readyz fallback to mask it.
    local tls_out5="$TMPDIR_TEST/redis-tls-untrusted.json"
    local tls_untrusted_rc=0
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$tls_only_d" KUBECTL_BIN="$MISSING_BIN" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" \
      SESSION_SIGNING_KEY="" \
      REDIS_URL="rediss://:p%40ss%23word%2F1@127.0.0.1:${tls_port}/0" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$tls_out5" || tls_untrusted_rc=$?
    [ "$tls_untrusted_rc" -eq 1 ] || fail "AC3: rediss:// to an untrusted self-signed certificate must fail"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["redis"]; assert c["ok"] is False and c["status"] == "down" and "certificate verify failed" in c["detail"].lower() and "readyz" not in c["detail"], c' "$tls_out5"

    kill "$TLS_STUB_PID" 2>/dev/null || true
    wait "$TLS_STUB_PID" 2>/dev/null || true
    TLS_STUB_PID=""
  fi

  # 7e. The real local-only drop-ins self-skip in ENV=dev, and the real 60-vertex.sh runs and
  # fails closed (no vertex-models.json) instead of being pre-skipped by ready.sh.
  local real_d="$TMPDIR_TEST/real-cloud-ready.d"
  mkdir -p "$real_d"
  for dropin in 15-healthshim.sh 20-hugod.sh 22-bifrost.sh 60-vertex.sh; do
    ln -s "$ROOT/scripts/ready.d/$dropin" "$real_d/$dropin"
  done
  local real_out="$TMPDIR_TEST/real-cloud-dropins.json"
  local real_rc=0
  VERTEX_MODELS_FILE="$TMPDIR_TEST/nonexistent-vertex.json" READY_CHECKS_DIR="$real_d" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$real_out" || real_rc=$?
  [ "$real_rc" -eq 1 ] || fail "AC3: real cloud drop-ins expected exit 1 from 60-vertex.sh (got $real_rc)"
  python3 - "$real_out" <<'PYEOF'
import json, sys
by_id = {c["id"]: c for c in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}
for cid in ("healthshim", "hugod", "bifrost-healthz", "bifrost"):
    assert by_id[cid]["ok"] is True and by_id[cid]["status"] == "skipped", by_id[cid]
assert by_id["vertex"]["ok"] is False and by_id["vertex"]["status"] == "missing-manifest", by_id["vertex"]
PYEOF

  # 7f. The minted JWT's issuer is the app URL (HUGO_BASE_URL) while GET /api/v1/me goes to the
  # API URL (HUGO_API_BASE_URL); GCP_PROJECT alone resolves the Secret Manager project.
  : >"$gcloud_log"
  local issuer_out="$TMPDIR_TEST/cloud-dev-issuer.json"
  HUGO_BASE_URL="https://app.dev.hugo.example" \
    HUGO_API_BASE_URL="http://127.0.0.1:${HTTP_PORT}/edge-api" \
    HUGO_OTLP_URL="https://otlp.dev.hugo.example" \
    GCP_PROJECT="hugo-gcp-proj2" \
    BLOBS_BUCKET="b1" RELEASES_BUCKET="b2" PLUGINS_BUCKET="b3" \
    READY_ME_OPENAPI_FILE="$ME_IMPLEMENTED_YAML" \
    READY_CHECKS_DIR="$core_only_d" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$issuer_out" \
    || fail "AC3: issuer/API URL split run failed: $(cat "$issuer_out" 2>/dev/null)"
  python3 - "$issuer_out" "$gcloud_log" <<'PYEOF'
import json, sys
by_id = {c["id"]: c for c in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}
c = by_id["token-mint"]
assert c["ok"] is True and c["status"] == "200", c
log = open(sys.argv[2], encoding="utf-8").read()
assert "--secret=hugo-session-signing-key --project=hugo-gcp-proj2" in log, log
assert "--project hugo-gcp-proj2" in log, log
PYEOF

  # 7g. token-mint fails closed in a cloud ENV when (i) the API /api/v1/me URL cannot be resolved
  # (never "minted"), (ii) the minted JWT's iss differs from the app issuer (here: the API URL,
  # which must never be the issuer), or (iii) the only issuer is localtest.me or unresolved.
  local mint_env_file="$TMPDIR_TEST/mint-issuer.txt"
  local mint_out mint_rc
  mint_out="$TMPDIR_TEST/cloud-dev-no-api-url.json"
  mint_rc=0
  HUGO_BASE_URL="https://app.dev.hugo.example" HUGO_OTLP_URL="https://otlp.dev.hugo.example" \
    PROJECT="hugo-dev-proj1" READY_CHECKS_DIR="$core_only_d" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$mint_out" || mint_rc=$?
  [ "$mint_rc" -eq 1 ] || fail "AC3: unresolved API URL must fail token-mint (got rc=$mint_rc)"
  python3 - "$mint_out" <<'PYEOF'
import json, sys
by_id = {c["id"]: c for c in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}
c = by_id["token-mint"]
assert c["ok"] is False and c["status"] == "missing-api-url", c
assert "/api/v1/me URL could not be resolved" in c["detail"] and "iss=https://app.dev.hugo.example" in c["detail"], c
u = by_id["cloud-urls"]
assert u["ok"] is False and u["status"] == "unresolved" and u["detail"].startswith("HUGO_API_URL could not be resolved"), u
PYEOF

  local wrong_iss_cmd="$TMPDIR_TEST/mint-wrong-iss.sh"
  cat >"$wrong_iss_cmd" <<'EOF'
#!/usr/bin/env bash
printf '%s' "$HUGO_BASE_URL" > "$MINT_ISSUER_FILE"
python3 - "$WRONG_ISS" <<'PY'
import base64, json, sys
seg = lambda d: base64.urlsafe_b64encode(json.dumps(d).encode()).rstrip(b"=").decode()
print(seg({"alg": "EdDSA", "typ": "JWT"}) + "." + seg({"iss": sys.argv[1], "token_use": "test_session", "acct": "acme"}) + ".c2ln")
PY
EOF
  chmod +x "$wrong_iss_cmd"
  mint_out="$TMPDIR_TEST/cloud-dev-wrong-iss.json"
  mint_rc=0
  HUGO_BASE_URL="https://app.dev.hugo.example" HUGO_OTLP_URL="https://otlp.dev.hugo.example" \
    HUGO_API_BASE_URL="http://127.0.0.1:${HTTP_PORT}/edge-api" \
    WRONG_ISS="http://127.0.0.1:${HTTP_PORT}/edge-api" MINT_ISSUER_FILE="$mint_env_file" \
    READY_TOKEN_CMD="$wrong_iss_cmd" PROJECT="hugo-dev-proj1" READY_CHECKS_DIR="$core_only_d" SESSION_SIGNING_KEY="" \
    run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$mint_out" || mint_rc=$?
  [ "$mint_rc" -eq 1 ] || fail "AC3: JWT iss mismatch must fail token-mint (got rc=$mint_rc)"
  [ "$(cat "$mint_env_file")" = "https://app.dev.hugo.example" ] \
    || fail "AC3: token minted with HUGO_BASE_URL=$(cat "$mint_env_file"), expected the app issuer"
  python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["token-mint"]; assert c["ok"] is False and c["status"]=="invalid-token" and "edge-api != expected app issuer https://app.dev.hugo.example" in c["detail"], c' "$mint_out"

  local bad_issuer
  for bad_issuer in "" "https://hugo.localtest.me"; do
    mint_out="$TMPDIR_TEST/cloud-dev-bad-issuer.json"
    mint_rc=0
    HUGO_TOKEN_ISSUER="$bad_issuer" HUGO_API_BASE_URL="http://127.0.0.1:${HTTP_PORT}/edge-api" \
      HUGO_OTLP_URL="https://otlp.dev.hugo.example" PROJECT="hugo-dev-proj1" \
      READY_CHECKS_DIR="$core_only_d" SESSION_SIGNING_KEY="" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$mint_out" || mint_rc=$?
    [ "$mint_rc" -eq 1 ] || fail "AC3: issuer '${bad_issuer}' must fail token-mint (got rc=$mint_rc)"
    python3 -c 'import json,sys; c={x["id"]:x for x in json.load(open(sys.argv[1]))["checks"]}["token-mint"]; assert c["ok"] is False and c["status"]=="missing-issuer", c' "$mint_out"
  done

  # 7h. A cloud ENV with no resolvable app/API/OTLP URL records a failing cloud-urls check and
  # never sends a request to 127.0.0.1 or hugo.localtest.me (every curl argument is logged), and
  # hugo-fakes (not deployed by the GKE ENV=dev chart) is skipped unless READY_CLOUD_FAKES=1.
  local curl_shim_dir="$TMPDIR_TEST/curl-shim"
  local curl_log="$TMPDIR_TEST/curl.log"
  mkdir -p "$curl_shim_dir"
  printf '#!/usr/bin/env bash\nprintf "%%s\\n" "$*" >> "%s"\nexec "%s" "$@"\n' "$curl_log" "$(command -v curl)" >"$curl_shim_dir/curl"
  chmod +x "$curl_shim_dir/curl"
  local unresolved_d="$TMPDIR_TEST/unresolved-ready.d"
  mkdir -p "$unresolved_d"
  for dropin in 00-core.sh 10-web.sh 20-fakes.sh 21-fakes-idp.sh 21-fakes-providers.sh 25-otel.sh; do
    ln -s "$ROOT/scripts/ready.d/$dropin" "$unresolved_d/$dropin"
  done
  # ENV=ci is a GKE env too (slow-install runs `make ready ENV=ci`), so it gets the same guard.
  local unresolved_case unresolved_env fakes_flag unresolved_out unresolved_rc
  for unresolved_case in dev:0 dev:1 ci:0; do
    unresolved_env="${unresolved_case%%:*}"
    fakes_flag="${unresolved_case##*:}"
    : >"$curl_log"
    unresolved_out="$TMPDIR_TEST/cloud-${unresolved_env}-unresolved-${fakes_flag}.json"
    unresolved_rc=0
    PATH="$curl_shim_dir:$PATH" READY_CLOUD_FAKES="$fakes_flag" KUBECTL_BIN="$MISSING_BIN" \
      READY_CHECKS_DIR="$unresolved_d" SESSION_SIGNING_KEY="" \
      run_cloud_env "$unresolved_env" bash "$ROOT/scripts/ready.sh" --env "$unresolved_env" --out "$unresolved_out" || unresolved_rc=$?
    [ "$unresolved_rc" -eq 1 ] || fail "AC3: unresolved cloud URLs must fail (ENV=${unresolved_env}, READY_CLOUD_FAKES=${fakes_flag}, rc=$unresolved_rc)"
    python3 "$ROOT/scripts/ready/validate.py" "$unresolved_out" "$ROOT/scripts/ready/schema.json"
    python3 - "$unresolved_out" "$curl_log" "$fakes_flag" <<'PYEOF'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
by_id = {c["id"]: c for c in doc["checks"]}
u = by_id["cloud-urls"]
assert u["ok"] is False and u["status"] == "unresolved", u
assert "HUGO_BASE_URL, HUGO_API_URL, HUGO_OTLP_URL" in u["detail"] and "unresolved.invalid" in u["detail"], u
assert by_id["token-mint"]["status"] == "missing-issuer", by_id["token-mint"]
assert by_id["web"]["ok"] is False and by_id["otlp"]["ok"] is False, (by_id["web"], by_id["otlp"])
assert by_id["otel-healthz"]["status"] == "skipped", by_id["otel-healthz"]
fakes = ("fakes-llm", "fakes", "fakes-providers")
if sys.argv[3] == "0":
    for cid in fakes:
        assert by_id[cid]["ok"] is True and by_id[cid]["status"] == "skipped" and "READY_CLOUD_FAKES=1" in by_id[cid]["detail"], by_id[cid]
else:
    for cid in fakes:
        assert by_id[cid]["ok"] is False, by_id[cid]
text = json.dumps(doc)
assert "127.0.0.1" not in text and "localtest.me" not in text, text
calls = open(sys.argv[2], encoding="utf-8").read()
assert calls.strip(), "expected HTTP probes against the guard host"
assert "127.0.0.1" not in calls and "localtest.me" not in calls, f"cloud probe reached a local address:\n{calls}"
assert "unresolved.invalid" in calls, calls
if sys.argv[3] == "1":
    assert "unresolved.invalid/fake/" in calls, calls
else:
    assert "/fake/" not in calls, calls
PYEOF
  done

  # 7i. The fakes gate keys on READY_SKIP_CLOUD_FAKES, which ready.sh sets only for a non-local
  # ENV aimed at a non-loopback base: a direct drop-in run (ENV=dev, loopback base) and a ready.sh
  # ENV=ci run against loopback both probe hugo-fakes; READY_CLOUD_FAKES=1 overrides the skip.
  # ENV=local always probes, even with READY_SKIP_CLOUD_FAKES=1 exported (v8 1E); down points at
  # a closed port and must exit non-zero with ok=false.
  local fakes_case fakes_out fakes_rc fakes_env fakes_base
  for fakes_case in probe skip override local-skip down; do
    : >"$curl_log"
    fakes_out="$TMPDIR_TEST/fakes-direct-${fakes_case}.jsonl"
    fakes_rc=0
    fakes_env=dev
    fakes_base="http://127.0.0.1:${HTTP_PORT}"
    [ "$fakes_case" != "local-skip" ] || fakes_env=local
    [ "$fakes_case" != "down" ] || fakes_base="http://127.0.0.1:9"
    env PATH="$curl_shim_dir:$PATH" ENV="$fakes_env" HUGO_BASE_URL="$fakes_base" \
      READY_SKIP_CLOUD_FAKES="$([ "$fakes_case" = probe ] || [ "$fakes_case" = down ] && echo "" || echo 1)" \
      READY_CLOUD_FAKES="$([ "$fakes_case" = override ] && echo 1 || echo 0)" \
      bash "$ROOT/scripts/ready.d/20-fakes.sh" >"$fakes_out" || fakes_rc=$?
    python3 - "$fakes_out" "$curl_log" "$fakes_case" "$HTTP_PORT" "$fakes_rc" <<'PYEOF' || fail "AC3: fakes gate case $fakes_case (rc=$fakes_rc)"
import json, sys
c = json.loads(open(sys.argv[1], encoding="utf-8").read().splitlines()[0])
calls = open(sys.argv[2], encoding="utf-8").read()
case, rc = sys.argv[3], int(sys.argv[5])
if case == "skip":
    assert c["ok"] is True and c["status"] == "skipped" and "READY_CLOUD_FAKES=1" in c["detail"], c
    assert "/fake/" not in calls, calls
    assert rc == 0, rc
elif case == "down":
    assert c["ok"] is False and c["status"] != "skipped", c
    assert rc != 0, rc
else:
    assert c["status"] != "skipped", c
    assert f"127.0.0.1:{sys.argv[4]}/fake/llm" in calls, calls
    assert c["ok"] is True and rc == 0, (c, rc)
PYEOF
  done
  local fakes_only_d="$TMPDIR_TEST/fakes-only-ready.d"
  mkdir -p "$fakes_only_d"
  for dropin in 20-fakes.sh 21-fakes-idp.sh 21-fakes-providers.sh; do
    ln -s "$ROOT/scripts/ready.d/$dropin" "$fakes_only_d/$dropin"
  done
  : >"$curl_log"
  local fakes_ci_rc=0
  PATH="$curl_shim_dir:$PATH" HUGO_BASE_URL="http://127.0.0.1:${HTTP_PORT}" READY_CHECKS_DIR="$fakes_only_d" \
    HUGO_API_BASE_URL="http://127.0.0.1:${HTTP_PORT}" HUGO_OTLP_URL="http://127.0.0.1:${HTTP_PORT}/otlp" \
    run_cloud_env ci bash "$ROOT/scripts/ready.sh" --env ci --out "$TMPDIR_TEST/fakes-ci-loopback.json" || fakes_ci_rc=$?
  python3 - "$TMPDIR_TEST/fakes-ci-loopback.json" "$curl_log" "$HTTP_PORT" "$fakes_ci_rc" <<'PYEOF' || fail "AC3: ENV=ci fakes run (rc=$fakes_ci_rc)"
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
by_id = {c["id"]: c for c in doc["checks"]}
for cid in ("fakes-llm", "fakes", "fakes-providers"):
    assert by_id[cid]["status"] != "skipped" and by_id[cid]["ok"] is True, by_id[cid]
assert f"127.0.0.1:{sys.argv[3]}/fake/" in open(sys.argv[2], encoding="utf-8").read()
assert int(sys.argv[4]) == 0 and doc["ok"] is True, (sys.argv[4], doc)
PYEOF
  # ENV=local through ready.sh with READY_SKIP_CLOUD_FAKES=1 exported still probes every fake.
  : >"$curl_log"
  local fakes_local_rc=0
  PATH="$curl_shim_dir:$PATH" READY_SKIP_CLOUD_FAKES=1 HUGO_BASE_URL="http://127.0.0.1:${HTTP_PORT}" \
    READY_CHECKS_DIR="$fakes_only_d" ENV=local HUGO_ENV=local \
    bash "$ROOT/scripts/ready.sh" --env local --out "$TMPDIR_TEST/fakes-local-skip.json" || fakes_local_rc=$?
  python3 - "$TMPDIR_TEST/fakes-local-skip.json" "$fakes_local_rc" <<'PYEOF' || fail "AC3: ENV=local honoured READY_SKIP_CLOUD_FAKES (rc=$fakes_local_rc)"
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
for c in doc["checks"]:
    assert c["status"] != "skipped", c
assert int(sys.argv[2]) == 0 and doc["ok"] is True, (sys.argv[2], doc)
PYEOF

  # 7j. In every non-local ENV a loopback issuer fails token-mint as missing-issuer unless
  # HUGO_ALLOW_LOOPBACK_ISSUER=1 (local CI harnesses).
  # The /edge-api-loopback stub accepts only the loopback issuer, so the allowed run must mint a
  # token GET /api/v1/me accepts and exit 0.
  local loop_flag loop_out loop_rc
  for loop_flag in 0 1; do
    loop_out="$TMPDIR_TEST/ci-loopback-issuer-${loop_flag}.json"
    loop_rc=0
    HUGO_ALLOW_LOOPBACK_ISSUER="$loop_flag" HUGO_BASE_URL="http://127.0.0.1:${HTTP_PORT}" \
      HUGO_API_BASE_URL="http://127.0.0.1:${HTTP_PORT}/edge-api-loopback" PROJECT="hugo-dev-proj1" \
      HUGO_OTLP_URL="http://127.0.0.1:${HTTP_PORT}/otlp" NO_IMPERSONATE=1 READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$core_only_d" SESSION_SIGNING_KEY="" \
      run_cloud_env ci bash "$ROOT/scripts/ready.sh" --env ci --out "$loop_out" || loop_rc=$?
    if [ "$loop_flag" = "1" ]; then
      [ "$loop_rc" -eq 0 ] || fail "AC3: HUGO_ALLOW_LOOPBACK_ISSUER=1 must pass ready.sh (rc=$loop_rc): $(cat "$loop_out" 2>/dev/null)"
    else
      [ "$loop_rc" -eq 1 ] || fail "AC3: a loopback issuer without HUGO_ALLOW_LOOPBACK_ISSUER=1 must fail (rc=$loop_rc)"
    fi
    python3 - "$loop_out" "$loop_flag" <<'PYEOF'
import json, sys
c = {x["id"]: x for x in json.load(open(sys.argv[1], encoding="utf-8"))["checks"]}["token-mint"]
if sys.argv[2] == "1":
    assert c["ok"] is True and "GET /api/v1/me returned 200" in c["detail"], c
else:
    assert c["ok"] is False and c["status"] == "missing-issuer", c
PYEOF
  done

  # 7k. `kubectl get --raw` drops X-Hugo-Version: a /readyz body without "version" takes it from
  # /healthz on the same proxy target, a stale or absent /healthz version fails closed, and the
  # dependency verdict fails only on an explicitly failing postgres/db or redis entry (a body with
  # no per-component keys passes on status ok).
  local raw_case raw_out raw_body raw_hz raw_rc
  for raw_case in healthz-ok healthz-stale healthz-missing no-components db-error redis-false; do
    raw_body='{"status":"ok","checks":{"postgres":"ok","redis":"ok"}}'
    raw_hz="$STUB_VERSION"
    case "$raw_case" in
      healthz-stale) raw_hz="0.0.0.1.0.stale" ;;
      healthz-missing) raw_hz="" ;;
      no-components) raw_body="{\"status\":\"ok\",\"version\":\"${STUB_VERSION}\"}" ;;
      db-error) raw_body="{\"status\":\"ok\",\"version\":\"${STUB_VERSION}\",\"checks\":{\"db\":\"error\",\"redis\":\"ok\"}}" ;;
      redis-false) raw_body="{\"status\":\"ok\",\"version\":\"${STUB_VERSION}\",\"postgres\":\"ok\",\"redis\":false}" ;;
    esac
    raw_out="$TMPDIR_TEST/cloud-dev-raw-${raw_case}.json"
    raw_rc=0
    : >"$KUBECTL_LOG"
    NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
      READY_CHECKS_DIR="$core_only_d" STUB_KUBECTL_READYZ_BODY="$raw_body" STUB_KUBECTL_HEALTHZ_VERSION="$raw_hz" \
      READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501" SESSION_SIGNING_KEY="" \
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$raw_out" || raw_rc=$?
    python3 - "$raw_out" "$KUBECTL_LOG" "$raw_case" "$raw_rc" <<'PYEOF' || fail "AC3: raw readyz case $raw_case (rc=$raw_rc)"
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
by_id = {c["id"]: c for c in doc["checks"]}
kube, case = open(sys.argv[2], encoding="utf-8").read(), sys.argv[3]
rc = int(sys.argv[4])
if case in ("healthz-ok", "no-components"):
    assert rc == 0 and doc["ok"] is True, (rc, doc)
else:
    assert rc != 0 and doc["ok"] is False, (rc, doc)
hz = "kubectl get --raw /api/v1/namespaces/hugo/services/http:hugo-cloud-api:8080/proxy/healthz"
deps = ("postgres", "redis", "migrations")
if case == "healthz-ok":
    for cid in deps:
        assert by_id[cid]["ok"] is True and f"version from {hz}" in by_id[cid]["detail"], by_id[cid]
    assert kube.count("/proxy/healthz") == 1, kube
elif case in ("healthz-stale", "healthz-missing"):
    want = "version 0.0.0.1.0.stale != expected" if case == "healthz-stale" else "version missing != expected"
    for cid in deps:
        assert by_id[cid]["ok"] is False and want in by_id[cid]["detail"], by_id[cid]
elif case == "no-components":
    for cid in deps:
        assert by_id[cid]["ok"] is True and "no per-component keys" in by_id[cid]["detail"], by_id[cid]
    assert "/proxy/healthz" not in kube, kube
elif case == "db-error":
    for cid in ("postgres", "migrations"):
        assert by_id[cid]["ok"] is False and "db=error" in by_id[cid]["detail"], by_id[cid]
    assert by_id["redis"]["ok"] is True, by_id["redis"]
else:
    assert by_id["redis"]["ok"] is False and "redis=false" in by_id["redis"]["detail"], by_id["redis"]
    assert by_id["postgres"]["ok"] is True and by_id["migrations"]["ok"] is True, by_id
PYEOF
  done

  # 7l. A dist/<os_arch>/hugo-cloud from another build is skipped for `go run ./cmd/hugo-cloud`;
  # one that reports EXPECTED_VERSION is used. The repo root is a scratch copy, never this checkout.
  local dist_root="$TMPDIR_TEST/dist-root" dist_os_arch dist_log="$TMPDIR_TEST/dist.log"
  dist_os_arch="$(uname -s | tr '[:upper:]' '[:lower:]')_$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')"
  mkdir -p "$dist_root/dist/$dist_os_arch" "$dist_root/scripts"
  ln -s "$ROOT/scripts/secrets" "$dist_root/scripts/secrets"
  cat >"$dist_root/dist/$dist_os_arch/hugo-cloud" <<'EOF'
#!/usr/bin/env bash
case "$1" in
  version|--version) echo "$DIST_STUB_VERSION" ;;
  migrate) echo "dist migrate $*" >> "$DIST_LOG"; echo "0 pending (dist)" ;;
esac
EOF
  chmod +x "$dist_root/dist/$dist_os_arch/hugo-cloud"
  cat >"$dist_root/dist/$dist_os_arch/hugo" <<'EOF'
#!/usr/bin/env bash
case "$1" in
  version|--version) echo "$DIST_STUB_VERSION" ;;
  *) echo "dist hugo $*" >> "$DIST_LOG"; exec "$REAL_HUGO_BIN" "$@" ;;
esac
EOF
  chmod +x "$dist_root/dist/$dist_os_arch/hugo"
  cat >"$TMPDIR_TEST/go-stub.sh" <<'EOF'
#!/usr/bin/env bash
echo "go $*" >> "$DIST_LOG"
if [ "$1 $2" = "run ./cmd/hugo" ]; then
  shift 2
  exec "$REAL_HUGO_BIN" "$@"
fi
echo "${GO_STUB_OUT:-0 pending (go run)}"
EOF
  chmod +x "$TMPDIR_TEST/go-stub.sh"
  local dist_case
  for dist_case in stale current go-ten; do
    : >"$dist_log"
    env ENV=local HUGO_ENV=local HUGO_REPO_ROOT="$dist_root" EXPECTED_VERSION="$STUB_VERSION" \
      DIST_STUB_VERSION="$([ "$dist_case" = current ] && echo "$STUB_VERSION" || echo 0.0.0.1.0.stale)" \
      GO_STUB_OUT="$([ "$dist_case" = go-ten ] && echo '10 pending' || echo '0 pending (go run)')" \
      DIST_LOG="$dist_log" GO="$TMPDIR_TEST/go-stub.sh" REAL_HUGO_BIN="$HUGO_BIN" HUGO_BASE_URL="http://127.0.0.1:${HTTP_PORT}" \
      READY_POSTGRES_HOST=127.0.0.1 READY_POSTGRES_PORT="$PG_PORT" READY_REDIS_HOST=127.0.0.1 READY_REDIS_PORT="$REDIS_PORT" \
      READY_GCS_URL="http://127.0.0.1:${HTTP_PORT}" READY_MAILPIT_URL="http://127.0.0.1:${HTTP_PORT}" \
      HUGO_ENV_FILE="$FIXTURE_ENV" SESSION_SIGNING_KEY="$(sed -n 's/^SESSION_SIGNING_KEY=//p' "$FIXTURE_ENV")" \
      bash "$ROOT/scripts/ready.d/00-core.sh" >"$TMPDIR_TEST/dist-${dist_case}.jsonl" 2>/dev/null || true
    python3 - "$TMPDIR_TEST/dist-${dist_case}.jsonl" "$dist_log" "$dist_case" <<'PYEOF'
import json, sys
mig = next(json.loads(l) for l in open(sys.argv[1], encoding="utf-8") if '"migrations"' in l)
tok = next(json.loads(l) for l in open(sys.argv[1], encoding="utf-8") if '"token-mint"' in l)
log = open(sys.argv[2], encoding="utf-8").read()
# v8 1D: token-mint uses dist/<os_arch>/hugo only when it reports EXPECTED_VERSION.
assert tok["ok"] is True, tok
if sys.argv[3] == "current":
    assert "dist hugo dev token" in log and "go run ./cmd/hugo dev token" not in log, log
    assert "stale" not in tok["detail"], tok
else:
    assert "go run ./cmd/hugo dev token" in log and "dist hugo" not in log, log
    assert "skipped stale dist/" in tok["detail"] and "/hugo: version 0.0.0.1.0.stale" in tok["detail"], tok
if sys.argv[3] == "go-ten":
    assert mig["ok"] is False and log.startswith("go run ./cmd/hugo-cloud migrate status"), (mig, log)
    sys.exit(0)
assert mig["ok"] is True, mig
if sys.argv[3] == "stale":
    assert "skipped stale dist/" in mig["detail"] and "0.0.0.1.0.stale" in mig["detail"], mig
    assert log.startswith("go run ./cmd/hugo-cloud migrate status") and "dist migrate" not in log, log
else:
    assert "stale" not in mig["detail"], mig
    assert "dist migrate" in log and "go run ./cmd/hugo-cloud" not in log, log
PYEOF
  done

  # 7m. Migrations and the readyz verdict: "10 pending" is never "0 pending"; a succeeded migrate
  # Job counts only for EXPECTED_VERSION (an unlabeled one defers to /readyz); /readyz and /healthz
  # go to the same Ready pod; a kubectl warning on stderr never corrupts a body; and a top-level
  # "migrations" key is a migrations entry, not a reason to fail postgres as missing.
  local mig_case mig_out mig_rc
  for mig_case in cmd-ten job-stale job-current job-nolabel pod-first stderr-warn migrations-key migrations-pending; do
    mig_out="$TMPDIR_TEST/cloud-dev-mig-${mig_case}.json"
    mig_rc=0
    : >"$KUBECTL_LOG"
    (
      export NO_IMPERSONATE=1 TF_ENVS_DIR="$cloud_tf_dir" READY_TF_OUTPUTS_JSON="$tf_outputs_file" \
        READY_CHECKS_DIR="$core_only_d" SESSION_SIGNING_KEY="" \
        READY_API_ME_URL="http://127.0.0.1:${HTTP_PORT}/api/v1/me-planned-501"
      case "$mig_case" in
        cmd-ten) export READY_MIGRATE_CMD="echo '10 pending migrations'" ;;
        job-stale) export STUB_KUBECTL_JOB='1\t0.0.0.1.0.stale' ;;
        job-current) export STUB_KUBECTL_JOB="1\\t${STUB_VERSION}" ;;
        job-nolabel) export STUB_KUBECTL_JOB='1\t' ;;
        pod-first)
          export STUB_KUBECTL_PODS=ready STUB_KUBECTL_HEALTHZ_VERSION="$STUB_VERSION" \
            STUB_KUBECTL_READYZ_BODY='{"status":"ok","checks":{"postgres":"ok","redis":"ok"}}'
          ;;
        stderr-warn) export STUB_KUBECTL_WARN=1 STUB_KUBECTL_PODS=ready ;;
        migrations-key) export STUB_KUBECTL_READYZ_BODY="{\"status\":\"ok\",\"version\":\"${STUB_VERSION}\",\"migrations\":\"ok\"}" ;;
        migrations-pending)
          export STUB_KUBECTL_READYZ_BODY="{\"status\":\"ok\",\"version\":\"${STUB_VERSION}\",\"checks\":{\"postgres\":\"ok\",\"redis\":\"ok\",\"migrations\":\"pending\"}}"
          ;;
      esac
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$mig_out"
    ) || mig_rc=$?
    python3 - "$mig_out" "$KUBECTL_LOG" "$mig_case" "$mig_rc" <<'PYEOF' || fail "AC3: migrations case $mig_case (rc=$mig_rc)"
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
by_id = {c["id"]: c for c in doc["checks"]}
kube, case = open(sys.argv[2], encoding="utf-8").read(), sys.argv[3]
rc = int(sys.argv[4])
if case in ("cmd-ten", "job-stale", "migrations-pending"):
    assert rc != 0 and doc["ok"] is False, (rc, doc)
else:
    assert rc == 0 and doc["ok"] is True, (rc, [c for c in doc["checks"] if not c["ok"]])
mig, pg = by_id["migrations"], by_id["postgres"]
pod = "/api/v1/namespaces/hugo/pods/hugo-cloud-api-7f9c-abcde:8080/proxy"
if case == "cmd-ten":
    assert mig["ok"] is False, mig
elif case == "job-stale":
    assert mig["ok"] is False and mig["status"] == "stale-version" and "0.0.0.1.0.stale" in mig["detail"], mig
elif case == "job-current":
    assert mig["ok"] is True and "Job hugo-cloud-migrate succeeded (1) for version" in mig["detail"], mig
elif case == "job-nolabel":
    assert mig["ok"] is True and "no app.kubernetes.io/version label" in mig["detail"] and "confirms 0 pending" in mig["detail"], mig
elif case == "pod-first":
    raw = [l for l in kube.splitlines() if "get --raw" in l]
    assert raw and all(pod in l for l in raw), kube
    assert any(l.endswith("/proxy/readyz") for l in raw) and any(l.endswith("/proxy/healthz") for l in raw), kube
    for cid in ("postgres", "redis", "migrations"):
        assert by_id[cid]["ok"] is True and f"version from kubectl get --raw {pod}/healthz" in by_id[cid]["detail"], by_id[cid]
elif case == "stderr-warn":
    for cid in ("postgres", "redis", "migrations"):
        assert by_id[cid]["ok"] is True and "Warning" not in by_id[cid]["detail"], by_id[cid]
elif case == "migrations-key":
    assert pg["ok"] is True and "missing" not in pg["detail"], pg
    assert mig["ok"] is True and "migrations=ok" in mig["detail"], mig
else:
    assert mig["ok"] is False and "migrations=pending" in mig["detail"], mig
    assert pg["ok"] is True, pg
PYEOF
  done

  # 7n (v8 1B/1C). Runner contract: stray stdout is a failing <script>-parse-error check; a signal,
  # an exit 1 without a failing check, or an abort after stray output is a failing
  # <script>-runner-error; a normal `exit 1` after a failing check is reported once; "ok" must be a
  # JSON boolean ("false" is a failure, never truthy); a failing check that says "skipped" fails.
  local runner_d="$TMPDIR_TEST/runner-ready.d" runner_out="$TMPDIR_TEST/runner-ready.json" runner_rc=0
  mkdir -p "$runner_d"
  printf '#!/usr/bin/env bash\necho %s\necho "progress: probing"\n' "'{\"id\":\"junk\",\"ok\":true,\"status\":\"ok\",\"detail\":\"\",\"fix\":\"\"}'" >"$runner_d/01-junk.sh"
  printf '#!/usr/bin/env bash\necho %s\nkill -9 $$\n' "'{\"id\":\"midcrash-a\",\"ok\":true,\"status\":\"ok\",\"detail\":\"\",\"fix\":\"\"}'" >"$runner_d/02-midcrash.sh"
  printf '#!/usr/bin/env bash\necho %s\nexit 1\n' "'{\"id\":\"normal\",\"ok\":false,\"status\":\"down\",\"detail\":\"d\",\"fix\":\"f\"}'" >"$runner_d/03-normal.sh"
  printf '#!/usr/bin/env bash\necho %s\n' "'{\"id\":\"strok\",\"ok\":\"false\",\"status\":\"ok\",\"detail\":\"\",\"fix\":\"\"}'" >"$runner_d/04-strok.sh"
  printf '#!/usr/bin/env bash\necho %s\nexit 1\n' "'{\"id\":\"skipfail\",\"ok\":false,\"status\":\"skipped\",\"detail\":\"\",\"fix\":\"\"}'" >"$runner_d/05-skipfail.sh"
  printf '#!/usr/bin/env bash\necho %s\nexit 1\n' "'{\"id\":\"passexit\",\"ok\":true,\"status\":\"ok\",\"detail\":\"\",\"fix\":\"\"}'" >"$runner_d/06-passexit.sh"
  chmod +x "$runner_d"/*.sh
  EXPECTED_VERSION="0.1.0.0.dev" READY_CHECKS_DIR="$runner_d" bash "$ROOT/scripts/ready.sh" --env local --out "$runner_out" >/dev/null 2>&1 || runner_rc=$?
  [ "$runner_rc" -eq 1 ] || fail "AC3: runner contract run exited $runner_rc (expected 1)"
  python3 - "$runner_out" "$ROOT/scripts/ready/validate.py" "$ROOT/scripts/ready/schema.json" <<'PYEOF' || fail "AC3: runner contract"
import json, subprocess, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
b = {c["id"]: c for c in doc["checks"]}
assert doc["ok"] is False, doc
assert b["junk"]["ok"] is True, b
pe = b["junk-parse-error"]
assert pe["ok"] is False and pe["status"] == "parse-error" and "progress: probing" in pe["detail"], pe
assert "junk-runner-error" not in b, b
assert b["midcrash-a"]["ok"] is True, b
mc = b["midcrash-runner-error"]
assert mc["ok"] is False and "killed by signal 9 after recording 1 check(s)" in mc["detail"], mc
assert b["normal"]["ok"] is False and "normal-runner-error" not in b, b
so = b["strok"]
assert so["ok"] is False and so["status"] == "invalid-ok" and 'non-boolean "ok" (str)' in so["detail"], so
assert b["skipfail"]["ok"] is False and b["skipfail"]["status"] == "failed", b["skipfail"]
px = b["passexit-runner-error"]
assert px["ok"] is False and "exited 1 after recording 1 check(s)" in px["detail"], px
res = subprocess.run([sys.executable, sys.argv[2], sys.argv[1], sys.argv[3]], capture_output=True, text=True)
assert res.returncode == 0, res.stderr
PYEOF

  # 7o (v8 1F). ready.sh hands drop-ins (50-edge.sh, 41-otel-cloud.sh) only Terraform inputs that
  # agree with the resolved project: a foreign env dir becomes an empty TF_ENVS_DIR and foreign
  # READY_/EDGE_TF_OUTPUTS_JSON are unset; impersonation disabled in config/env/<env>.yaml exports
  # NO_IMPERSONATE=1 and a mirror without impersonate_service_account; a YAML syntax error fails a
  # cloud-config check.
  local inspect_d="$TMPDIR_TEST/inspect-ready.d" inspect_file="$TMPDIR_TEST/inspect.txt" inspect_case inspect_rc
  mkdir -p "$inspect_d"
  cat >"$inspect_d/99-inspect.sh" <<'EOF'
#!/usr/bin/env bash
{
  echo "TF_ENVS_DIR=${TF_ENVS_DIR:-}"
  echo "READY_TF_OUTPUTS_JSON=${READY_TF_OUTPUTS_JSON-<unset>}"
  echo "EDGE_TF_OUTPUTS_JSON=${EDGE_TF_OUTPUTS_JSON-<unset>}"
  echo "NO_IMPERSONATE=${NO_IMPERSONATE:-}"
  echo "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
  echo "LISTING=$(ls -A "${TF_ENVS_DIR:-/nonexistent}" 2>/dev/null | tr '\n' ' ')"
  cat "${TF_ENVS_DIR:-/nonexistent}/dev/backend.hcl" "${TF_ENVS_DIR:-/nonexistent}/dev/.terraform/terraform.tfstate" 2>/dev/null
} >"$INSPECT_FILE"
echo '{"id":"inspect","ok":true,"status":"ok","detail":"","fix":""}'
EOF
  chmod +x "$inspect_d/99-inspect.sh"
  printf 'no_impersonate: true\n' >"$TMPDIR_TEST/inspect-noimp.yaml"
  printf 'edge_domain: [unclosed\npassword: InspectYamlSecret1\n' >"$TMPDIR_TEST/inspect-bad.yaml"
  for inspect_case in foreign yaml-noimp bad-yaml; do
    : >"$inspect_file"
    inspect_rc=0
    (
      export TF_ENVS_DIR="$cloud_tf_dir" READY_CHECKS_DIR="$inspect_d" INSPECT_FILE="$inspect_file" \
        READY_TF_OUTPUTS_JSON="$tf_outputs_file" EDGE_TF_OUTPUTS_JSON="$tf_outputs_file"
      case "$inspect_case" in
        foreign) export PROJECT="hugo-other-proj" ;;
        yaml-noimp) export READY_ENV_CONFIG="$TMPDIR_TEST/inspect-noimp.yaml" ;;
        bad-yaml) export READY_ENV_CONFIG="$TMPDIR_TEST/inspect-bad.yaml" ;;
      esac
      run_cloud_env dev bash "$ROOT/scripts/ready.sh" --env dev --out "$TMPDIR_TEST/inspect-${inspect_case}.json" >/dev/null 2>&1
    ) || inspect_rc=$?
    python3 - "$inspect_file" "$inspect_case" "$cloud_tf_dir" "$tf_outputs_file" "$TMPDIR_TEST/inspect-${inspect_case}.json" "$inspect_rc" <<'PYEOF' || fail "AC3: sanitized Terraform context for drop-ins ($inspect_case)"
import json, sys
seen = open(sys.argv[1], encoding="utf-8").read()
case, tf_dir, outputs, out, rc = sys.argv[2], sys.argv[3], sys.argv[4], sys.argv[5], int(sys.argv[6])
env = dict(line.split("=", 1) for line in seen.splitlines() if "=" in line and line.split("=", 1)[0].isupper())
doc = json.load(open(out, encoding="utf-8"))
b = {c["id"]: c for c in doc["checks"]}
if case == "foreign":
    assert env["TF_ENVS_DIR"] and env["TF_ENVS_DIR"] != tf_dir and env["LISTING"].strip() == "", seen
    assert env["READY_TF_OUTPUTS_JSON"] == "<unset>" and env["EDGE_TF_OUTPUTS_JSON"] == "<unset>", seen
elif case == "yaml-noimp":
    assert env["NO_IMPERSONATE"] == "1" and env["GOOGLE_IMPERSONATE_SERVICE_ACCOUNT"] == "", seen
    assert env["TF_ENVS_DIR"] != tf_dir and "hugo-dev-proj1-hugo-tfstate" in seen, seen
    assert "impersonate_service_account" not in seen, seen
    assert env["READY_TF_OUTPUTS_JSON"] == outputs, seen
else:
    try:
        import yaml  # noqa: F401
    except ImportError:
        sys.exit(0)
    cc = b["cloud-config"]
    assert cc["ok"] is False and cc["status"] == "invalid-config" and "not valid YAML" in cc["detail"], cc
    assert rc != 0 and doc["ok"] is False, (rc, doc["ok"])
    assert "InspectYamlSecret1" not in json.dumps(doc), doc
PYEOF
  done

  # 8. Verify all committed scripts/ready.d/*.sh drop-ins are executable and syntax-clean.
  local count=0
  for s in "$ROOT"/scripts/ready.d/*.sh; do
    [ -x "$s" ] || fail "AC3: drop-in $s is not executable"
    bash -n "$s" || fail "AC3: bash syntax error in $s"
    count=$((count + 1))
  done
  [ "$count" -ge 1 ] || fail "AC3: no scripts/ready.d/*.sh drop-ins found"

  pass "test_AC3_schema_redaction_and_dropin_contract"
}

test_AC1_local_stack_up_writes_valid_ready_json_ok_true
test_AC1_unconfigured_prod_fails_closed
test_AC2_redis_stopped_exits_1_marks_redis_failed_and_doctor_prints_restart
test_AC3_schema_redaction_and_dropin_contract

echo "OK: ready_test.sh passed ($PASS_COUNT passed, $FAIL_COUNT failed)"
