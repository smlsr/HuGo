#!/usr/bin/env bash
# Named acceptance-criterion tests for G-API (AC-1 through AC-4).
# Invoked directly or via `bash scripts/gates/gapi.sh --dry-run`.
# Runs completely offline from a clean checkout without Docker or mutating gates/G-API.json.
set -euo pipefail
export PYTHONDONTWRITEBYTECODE=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
GAPI_SCRIPT="${REPO_ROOT}/scripts/gates/gapi.sh"
DOC_FILE="${REPO_ROOT}/docs/spec/VERIFICATION.md"
GO_BIN="${GAPI_GO_BIN:-${GO:-go}}"

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/gapi-gate-test.XXXXXX")"
chmod 700 "$TMP_ROOT"
PIDS_FILE="${TMP_ROOT}/server.pids"

cleanup() {
  if [ -f "$PIDS_FILE" ]; then
    local pid
    while IFS= read -r pid; do
      [ -n "$pid" ] || continue
      kill "$pid" 2>/dev/null || true
    done <"$PIDS_FILE"
  fi
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT INT TERM

FAILURES=0
PASSED=0

pass_test() {
  PASSED=$((PASSED + 1))
  printf '[PASS] %s\n' "$1"
}

fail_test() {
  FAILURES=$((FAILURES + 1))
  printf '[FAIL] %s: %s\n' "$1" "$2" >&2
}

# Build the gapi helper binary once with build-time version ldflags so shell tests stay fast.
BUILDINFO_LDFLAGS="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --ldflags)"
TEST_GAPI_BIN="${TMP_ROOT}/gapi"
(
  cd "$REPO_ROOT"
  "$GO_BIN" build -ldflags "$BUILDINFO_LDFLAGS" -o "$TEST_GAPI_BIN" ./scripts/gates/gapi
)

REAL_VERSION="$(bash "${REPO_ROOT}/scripts/buildinfo.sh" --version)"

make_stub() {
  local path="$1"
  local ver="$2"
  cat >"$path" <<EOF
#!/usr/bin/env bash
for arg in "\$@"; do
  if [ "\$arg" = "version" ]; then
    printf '%s\n' "${ver}"
    exit 0
  fi
done
exit 1
EOF
  chmod +x "$path"
}

write_fixture_spec() {
  local out_file="$1"
  local credits_status="${2:-implemented}"
  cat >"$out_file" <<EOF
openapi: 3.1.0
info:
  title: HuGo Gate Test API
  version: 0.1.0
paths:
  /api/v1/bots:
    get:
      operationId: listBots
      x-status: implemented
      x-ticket: BOT-API
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [items]
                properties:
                  items:
                    type: array
                    items:
                      type: object
        '401':
          description: Unauthorized
          content:
            application/problem+json:
              schema:
                type: object
  /api/v1/bots/{botId}:
    get:
      operationId: getBot
      x-status: implemented
      x-ticket: BOT-API
      parameters:
        - name: botId
          in: path
          required: true
          schema:
            type: string
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [id, name]
                properties:
                  id:
                    type: string
                  name:
                    type: string
        '403':
          description: Forbidden
          content:
            application/problem+json:
              schema:
                type: object
        '404':
          description: Not Found
          content:
            application/problem+json:
              schema:
                type: object
  /api/v1/credits:
    get:
      operationId: listCredits
      x-status: ${credits_status}
      x-ticket: INFER-CREDITS
      responses:
        '200':
          description: OK
          content:
            application/json:
              schema:
                type: object
                required: [balance]
                properties:
                  balance:
                    type: integer
        '403':
          description: Forbidden
          content:
            application/problem+json:
              schema:
                type: object
EOF
}

write_fixture_cases() {
  local cases_dir="$1"
  mkdir -p "$cases_dir"
  cat >"${cases_dir}/operations.yaml" <<'EOF'
cases:
  - operationId: listBots
    method: GET
    path: /api/v1/bots
    allow: [owner]
    deny: [anonymous]
  - operationId: getBot
    method: GET
    path: /api/v1/bots/{botId}
    allow: [owner]
    deny: [viewer]
    cross_tenant: "404"
  - operationId: listCredits
    method: GET
    path: /api/v1/credits
    allow: [owner]
    deny: [viewer]
EOF
}

# Start a stdlib Python HTTP server simulating the seeded HuGo ingress.
# Decodes the EdDSA JWT payload (without needing PyJWT) so allow/deny/cross-tenant work identically to live ingress.
start_mock_ingress() {
  local mode="$1"
  local port_file="$2"
  python3 - "$mode" "$port_file" <<'PY' >/dev/null 2>&1 &
import base64
import http.server
import json
import sys
from urllib.parse import urlparse

mode = sys.argv[1]
port_path = sys.argv[2]

def jwt_claims(auth_header):
    if not auth_header or not auth_header.startswith("Bearer "):
        return None
    tok = auth_header.split(" ", 1)[1].strip()
    parts = tok.split(".")
    if len(parts) < 2:
        return None
    pad = "=" * ((4 - len(parts[1]) % 4) % 4)
    try:
        return json.loads(base64.urlsafe_b64decode(parts[1] + pad).decode("utf-8"))
    except Exception:
        return None

class Handler(http.server.BaseHTTPRequestHandler):
    def send_json(self, status, payload, content_type="application/json", headers=None):
        raw = json.dumps(payload).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        if headers:
            for k, v in headers.items():
                self.send_header(k, v)
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        path = urlparse(self.path).path
        claims = jwt_claims(self.headers.get("Authorization", ""))
        email = (claims or {}).get("email", "")
        acct = (claims or {}).get("account", "") or (claims or {}).get("org", "")

        if path == "/api/v1/bots":
            if claims is None:
                self.send_json(401, {"type": "about:blank", "title": "Unauthorized", "status": 401, "code": "invalid_credentials"}, "application/problem+json")
                return
            self.send_json(200, {"items": [{"id": "atlas"}, {"id": "scout"}, {"id": "ledger"}, {"id": "relay"}]})
            return

        if path == "/api/v1/bots/atlas":
            if mode == "bare501":
                self.send_response(501)
                self.end_headers()
                return
            if claims is None:
                self.send_json(401, {"type": "about:blank", "title": "Unauthorized", "status": 401, "code": "invalid_credentials"}, "application/problem+json")
                return
            if "globex" in email or acct == "globex":
                self.send_json(404, {"type": "about:blank", "title": "Not Found", "status": 404, "code": "not_found"}, "application/problem+json")
                return
            if email.startswith("viewer@"):
                self.send_json(403, {"type": "about:blank", "title": "Forbidden", "status": 403, "code": "forbidden"}, "application/problem+json")
                return
            self.send_json(200, {"id": "atlas", "name": "Atlas"})
            return

        if path == "/api/v1/credits":
            if mode == "problem501":
                self.send_json(
                    501,
                    {
                        "type": "about:blank",
                        "title": "Not Implemented",
                        "status": 501,
                        "code": "not_implemented",
                        "detail": "operation listCredits is planned (x-ticket: INFER-CREDITS)",
                        "operation_id": "listCredits",
                        "x-ticket": "INFER-CREDITS",
                    },
                    "application/problem+json",
                    headers={"X-Ticket": "INFER-CREDITS"},
                )
                return
            if claims is None:
                self.send_json(401, {"type": "about:blank", "title": "Unauthorized", "status": 401, "code": "invalid_credentials"}, "application/problem+json")
                return
            if email.startswith("viewer@"):
                self.send_json(403, {"type": "about:blank", "title": "Forbidden", "status": 403, "code": "forbidden"}, "application/problem+json")
                return
            self.send_json(200, {"balance": 5000})
            return

        self.send_response(404)
        self.end_headers()

    def log_message(self, fmt, *args):
        return

srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
with open(port_path, "w", encoding="utf-8") as fh:
    fh.write(str(srv.server_address[1]))
srv.serve_forever()
PY
  local pid=$!
  printf '%s\n' "$pid" >>"$PIDS_FILE"
  local i=0
  while [ ! -s "$port_file" ] && [ "$i" -lt 60 ]; do
    sleep 0.05
    i=$((i + 1))
  done
  if [ ! -s "$port_file" ]; then
    echo "mock ingress server failed to start" >&2
    return 1
  fi
  cat "$port_file"
}

# AC-1: Zero planned operations + every contract case passes + real Casbin policy matrix passes -> exit 0 & valid gates/G-API.json.
test_AC1_gapi_zero_planned_all_contracts_and_policy_matrix_pass() {
  local tname="test_AC1_gapi_zero_planned_all_contracts_and_policy_matrix_pass"
  local dir="${TMP_ROOT}/ac1"
  mkdir -p "${dir}/caller" "${dir}/work"
  local spec="${dir}/hugo.v1.yaml"
  local cases="${dir}/cases"
  local mock_make="${dir}/mock-make"
  write_fixture_spec "$spec" "implemented"
  write_fixture_cases "$cases"
  make_stub "$mock_make" "$REAL_VERSION"

  local port
  port="$(start_mock_ingress "ok" "${dir}/port")"

  local rc=0
  (
    cd "${dir}/caller"
    GAPI_BIN="$TEST_GAPI_BIN" \
    GAPI_MAKE_BIN="$mock_make" \
    bash "$GAPI_SCRIPT" \
      --base-url "http://127.0.0.1:${port}" \
      --env local \
      --spec "$spec" \
      --cases-dir "$cases" \
      --work-dir "${dir}/work" \
      --out "out/G-API.json" >"${dir}/stdout.log" 2>"${dir}/stderr.log"
  ) || rc=$?

  if [ "$rc" -ne 0 ]; then
    fail_test "$tname" "expected exit 0, got ${rc}; stderr=$(cat "${dir}/stderr.log")"
    return
  fi

  local ev="${dir}/caller/out/G-API.json"
  if [ ! -f "$ev" ]; then
    fail_test "$tname" "expected relative --out file ${ev} to be written"
    return
  fi

  if ! python3 - "$ev" "$REAL_VERSION" <<'PY'; then
import json, re, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
want_ver = sys.argv[2]
assert doc["gate"] == "G-API", doc
assert doc["ticket"] == "G-API", doc
assert doc["ok"] is True, doc
assert doc["status"] == "pass", doc
assert doc["version"] == want_ver, (doc["version"], want_ver)
assert re.match(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$", doc["version"]), doc["version"]
assert doc["planned"]["ok"] is True and doc["planned"]["plannedOperations"] == 0, doc["planned"]
assert doc["contracts"]["ok"] is True and doc["contracts"]["total"] == 7 and doc["contracts"]["passed"] == 7, doc["contracts"]
assert doc["contracts"]["notImplemented"] == [], doc["contracts"]
assert doc["contracts"]["uncoveredOperations"] == [], doc["contracts"]
assert doc["policyMatrix"]["ok"] is True and doc["policyMatrix"]["exitCode"] == 0, doc["policyMatrix"]
assert doc["failures"] == [], doc["failures"]
PY
    fail_test "$tname" "gates/G-API.json failed schema or release-cut assertions"
    return
  fi

  pass_test "$tname"
}

# AC-2: Operation answering 501 (problem+json or bare 501) or still x-status: planned fails naming operationId and ticket.
test_AC2_gapi_fails_naming_operation_id_and_ticket_on_501_and_planned() {
  local tname="test_AC2_gapi_fails_naming_operation_id_and_ticket_on_501_and_planned"
  local dir="${TMP_ROOT}/ac2"
  mkdir -p "${dir}/work"
  local mock_make="${dir}/mock-make"
  make_stub "$mock_make" "$REAL_VERSION"

  # 2a: problem+json 501 with X-Ticket header.
  local spec_a="${dir}/spec_a.yaml"
  local cases_a="${dir}/cases_a"
  write_fixture_spec "$spec_a" "implemented"
  write_fixture_cases "$cases_a"
  local port_a
  port_a="$(start_mock_ingress "problem501" "${dir}/port_a")"

  local rc_a=0
  GAPI_BIN="$TEST_GAPI_BIN" \
  GAPI_MAKE_BIN="$mock_make" \
  bash "$GAPI_SCRIPT" \
    --base-url "http://127.0.0.1:${port_a}" \
    --env local \
    --spec "$spec_a" \
    --cases-dir "$cases_a" \
    --work-dir "${dir}/work" \
    --out "${dir}/G-API-a.json" >"${dir}/a.out" 2>"${dir}/a.err" || rc_a=$?

  if [ "$rc_a" -eq 0 ]; then
    fail_test "$tname" "2a: expected non-zero exit when operation returns 501 problem+json"
    return
  fi
  if ! grep -q "listCredits" "${dir}/a.err" || ! grep -q "INFER-CREDITS" "${dir}/a.err"; then
    fail_test "$tname" "2a: expected stderr to name listCredits and INFER-CREDITS; got: $(cat "${dir}/a.err")"
    return
  fi
  if ! python3 - "${dir}/G-API-a.json" <<'PY'; then
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is False and doc["status"] == "fail", doc
hits = doc["contracts"]["notImplemented"]
assert any(h["operationId"] == "listCredits" and h["ticket"] == "INFER-CREDITS" and h["status"] == 501 for h in hits), hits
PY
    fail_test "$tname" "2a: G-API.json did not attribute 501 to listCredits / INFER-CREDITS"
    return
  fi

  # 2b: bare 501 with empty body and no X-Ticket header (resolves via OpenAPI spec).
  local port_b
  port_b="$(start_mock_ingress "bare501" "${dir}/port_b")"
  local rc_b=0
  GAPI_BIN="$TEST_GAPI_BIN" \
  GAPI_MAKE_BIN="$mock_make" \
  bash "$GAPI_SCRIPT" \
    --base-url "http://127.0.0.1:${port_b}" \
    --env local \
    --spec "$spec_a" \
    --cases-dir "$cases_a" \
    --work-dir "${dir}/work" \
    --out "${dir}/G-API-b.json" >"${dir}/b.out" 2>"${dir}/b.err" || rc_b=$?

  if [ "$rc_b" -eq 0 ]; then
    fail_test "$tname" "2b: expected non-zero exit when operation returns bare 501"
    return
  fi
  if ! grep -q "getBot" "${dir}/b.err" || ! grep -q "BOT-API" "${dir}/b.err"; then
    fail_test "$tname" "2b: expected stderr to name getBot and BOT-API; got: $(cat "${dir}/b.err")"
    return
  fi

  # 2c: OpenAPI spec still declares x-status: planned.
  local spec_c="${dir}/spec_c.yaml"
  write_fixture_spec "$spec_c" "planned"
  local port_c
  port_c="$(start_mock_ingress "ok" "${dir}/port_c")"
  local rc_c=0
  GAPI_BIN="$TEST_GAPI_BIN" \
  GAPI_MAKE_BIN="$mock_make" \
  bash "$GAPI_SCRIPT" \
    --base-url "http://127.0.0.1:${port_c}" \
    --env local \
    --spec "$spec_c" \
    --cases-dir "$cases_a" \
    --work-dir "${dir}/work" \
    --out "${dir}/G-API-c.json" >"${dir}/c.out" 2>"${dir}/c.err" || rc_c=$?

  if [ "$rc_c" -eq 0 ]; then
    fail_test "$tname" "2c: expected non-zero exit when spec has x-status: planned"
    return
  fi
  if ! python3 - "${dir}/G-API-c.json" <<'PY'; then
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is False and doc["planned"]["ok"] is False and doc["planned"]["plannedOperations"] == 1, doc
item = doc["planned"]["items"][0]
assert item["operationId"] == "listCredits" and item["ticket"] == "INFER-CREDITS", item
PY
    fail_test "$tname" "2c: planned failure did not name listCredits / INFER-CREDITS"
    return
  fi

  pass_test "$tname"
}

# AC-3: Verify real `go run` path (GAPI_BIN unset), api.g_api structured logging, and fail-closed version check.
test_AC3_gapi_go_run_path_structured_log_and_version_guard() {
  local tname="test_AC3_gapi_go_run_path_structured_log_and_version_guard"
  local dir="${TMP_ROOT}/ac3"
  mkdir -p "${dir}/work"
  local spec="${dir}/spec.yaml"
  local cases="${dir}/cases"
  write_fixture_spec "$spec" "implemented"
  write_fixture_cases "$cases"
  local port
  port="$(start_mock_ingress "ok" "${dir}/port")"

  # 3a: Real go run path with --log-json enabled.
  local rc=0
  env -u GAPI_BIN \
  bash "$GAPI_SCRIPT" \
    --base-url "http://127.0.0.1:${port}" \
    --env local \
    --spec "$spec" \
    --cases-dir "$cases" \
    --work-dir "${dir}/work" \
    --log-json \
    --out "${dir}/G-API.json" >"${dir}/stdout.log" 2>"${dir}/stderr.log" || rc=$?

  if [ "$rc" -ne 0 ]; then
    fail_test "$tname" "3a: expected exit 0 via go run path, got ${rc}; stderr=$(cat "${dir}/stderr.log")"
    return
  fi

  if ! python3 - "${dir}/stderr.log" <<'PY'; then
import json, sys
lines = [ln.strip() for ln in open(sys.argv[1], encoding="utf-8") if ln.strip().startswith("{")]
assert lines, "missing api.g_api structured JSON log line"
rec = json.loads(lines[-1])
for k in ("ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"):
    assert rec.get(k), f"missing field {k}: {rec}"
assert rec["msg"] == "api.g_api" and rec["level"] == "info" and rec["outcome"] == "passed", rec
raw = json.dumps(rec)
assert "eyJ" not in raw and "@acme.test" not in raw and "@globex.test" not in raw, raw
PY
    fail_test "$tname" "3a: structured api.g_api log validation failed"
    return
  fi

  # 3b: Invalid version from make version fails closed.
  local bad_make="${dir}/bad-make"
  make_stub "$bad_make" "not-five-parts"
  local rc_bad=0
  GAPI_BIN="$TEST_GAPI_BIN" \
  GAPI_MAKE_BIN="$bad_make" \
  bash "$GAPI_SCRIPT" \
    --base-url "http://127.0.0.1:${port}" \
    --env local \
    --spec "$spec" \
    --cases-dir "$cases" \
    --work-dir "${dir}/work" \
    --out "${dir}/G-API-badver.json" >"${dir}/bad.out" 2>"${dir}/bad.err" || rc_bad=$?

  if [ "$rc_bad" -eq 0 ]; then
    fail_test "$tname" "3b: expected non-zero exit for invalid 5-part version"
    return
  fi

  # 3c: ENV + config/<env>.env HUGO_BASE_URL resolution (ParseEnvFile semantics:
  # last assignment wins, inline # comments stripped, matching quotes stripped, __GENERATE*__ ignored).
  local env_work="${dir}/env-work"
  mkdir -p "${env_work}/config"
  cat >"${env_work}/config/ci.env" <<EOF
# First value overridden by last assignment; inline comment stripped.
HUGO_BASE_URL="http://127.0.0.1:1" # stale first assignment
HUGO_BASE_URL=http://127.0.0.1:${port} # active CI ingress URL
SESSION_SIGNING_KEY=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
EOF
  cat >"${env_work}/config/dev.env" <<EOF
export HUGO_BASE_URL='http://127.0.0.1:${port}' # quoted dev ingress URL
SESSION_SIGNING_KEY=fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210
EOF

  local ok_make="${dir}/ok-make"
  make_stub "$ok_make" "$REAL_VERSION"

  local rc_env=0
  env -u HUGO_ENV -u HUGO_BASE_URL -u GAPI_BASE_URL \
    ENV=ci \
    GAPI_BIN="$TEST_GAPI_BIN" \
    GAPI_MAKE_BIN="$ok_make" \
    bash "$GAPI_SCRIPT" \
      --spec "$spec" \
      --cases-dir "$cases" \
      --work-dir "$env_work" \
      --out "${dir}/G-API-env.json" >"${dir}/env.out" 2>"${dir}/env.err" || rc_env=$?

  if [ "$rc_env" -ne 0 ]; then
    fail_test "$tname" "3c: expected exit 0 when ENV=ci resolves HUGO_BASE_URL from config/ci.env, got ${rc_env}; stderr=$(cat "${dir}/env.err")"
    return
  fi
  if ! python3 - "${dir}/G-API-env.json" "http://127.0.0.1:${port}" <<'PY'; then
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is True and doc["env"] == "ci" and doc["baseUrl"] == sys.argv[2], doc
PY
    fail_test "$tname" "3c: expected env=ci and baseUrl from config/ci.env in G-API.json"
    return
  fi

  # 3d: Explicit --env dev overrides ENV=ci BEFORE resolving BASE_URL from config/dev.env.
  cat >"${env_work}/config/ci.env" <<'EOF'
HUGO_BASE_URL="http://127.0.0.1:1"
EOF
  local rc_override=0
  env -u HUGO_ENV -u HUGO_BASE_URL -u GAPI_BASE_URL \
    ENV=ci \
    GAPI_BIN="$TEST_GAPI_BIN" \
    GAPI_MAKE_BIN="$ok_make" \
    bash "$GAPI_SCRIPT" \
      --env dev \
      --spec "$spec" \
      --cases-dir "$cases" \
      --work-dir "$env_work" \
      --out "${dir}/G-API-dev.json" >"${dir}/dev.out" 2>"${dir}/dev.err" || rc_override=$?

  if [ "$rc_override" -ne 0 ]; then
    fail_test "$tname" "3d: expected --env dev to resolve HUGO_BASE_URL from config/dev.env, got ${rc_override}; stderr=$(cat "${dir}/dev.err")"
    return
  fi
  if ! python3 - "${dir}/G-API-dev.json" "http://127.0.0.1:${port}" <<'PY'; then
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["ok"] is True and doc["env"] == "dev" and doc["baseUrl"] == sys.argv[2], doc
PY
    fail_test "$tname" "3d: expected env=dev and baseUrl from config/dev.env in G-API.json"
    return
  fi

  # 3e: __GENERATE*__ placeholder in config/<env>.env is ignored (falls back to default URL).
  cat >"${env_work}/config/ci.env" <<'EOF'
HUGO_BASE_URL="http://127.0.0.1:9999"
HUGO_BASE_URL=__GENERATE_BASE_URL__
EOF
  local stub_gapi="${dir}/stub-gapi-args"
  cat >"$stub_gapi" <<'STUB'
#!/usr/bin/env bash
printf '%s\n' "$@"
STUB
  chmod +x "$stub_gapi"
  local resolved_args=""
  resolved_args="$(
    env -u HUGO_ENV -u HUGO_BASE_URL -u GAPI_BASE_URL \
      ENV=ci \
      GAPI_BIN="$stub_gapi" \
      GAPI_MAKE_BIN="$ok_make" \
      bash "$GAPI_SCRIPT" \
        --spec "$spec" \
        --cases-dir "$cases" \
        --work-dir "$env_work" \
        --out "${dir}/G-API-placeholder.json"
  )"
  if ! printf '%s\n' "$resolved_args" | grep -qx 'https://hugo.localtest.me'; then
    fail_test "$tname" "3e: expected __GENERATE*__ placeholder to be ignored and fall back to https://hugo.localtest.me, got: ${resolved_args}"
    return
  fi

  pass_test "$tname"
}

# AC-4: Clean-checkout dry-run contract: syntax, go test -race, AC coverage, no gates/G-API.json mutation, and living spec doc.
test_AC4_gapi_dry_run_clean_checkout_go_race_coverage_and_spec() {
  local tname="test_AC4_gapi_dry_run_clean_checkout_go_race_coverage_and_spec"

  local had_live_ev=0
  local before_hash=""
  if [ -f "${REPO_ROOT}/gates/G-API.json" ]; then
    had_live_ev=1
    before_hash="$(sha256sum "${REPO_ROOT}/gates/G-API.json" | awk '{print $1}')"
  fi

  if ! bash -n "$GAPI_SCRIPT" "${SCRIPT_DIR}/gapi_test.sh"; then
    fail_test "$tname" "bash -n syntax check failed"
    return
  fi

  if ! (cd "$REPO_ROOT" && "$GO_BIN" test -race -count=1 ./scripts/gates/gapi/... >"${TMP_ROOT}/gotest.log" 2>&1); then
    fail_test "$tname" "go test -race ./scripts/gates/gapi/... failed: $(cat "${TMP_ROOT}/gotest.log")"
    return
  fi

  if ! (cd "$REPO_ROOT" && python3 scripts/testplan/coverage.py --ticket G-API >"${TMP_ROOT}/cov.log" 2>&1); then
    fail_test "$tname" "scripts/testplan/coverage.py --ticket G-API failed: $(cat "${TMP_ROOT}/cov.log")"
    return
  fi

  if ! python3 - "$DOC_FILE" <<'PY'; then
import sys
text = open(sys.argv[1], encoding="utf-8").read()
for needle in ("Gate G-API", "scripts/gates/gapi.sh", "gates/G-API.json", "--dry-run", "x-status: planned", "internal/authz/matrix"):
    assert needle in text, f"missing {needle!r} in docs/spec/VERIFICATION.md"
PY
    fail_test "$tname" "docs/spec/VERIFICATION.md missing Gate G-API documentation"
    return
  fi

  if [ "$had_live_ev" -eq 0 ] && [ -e "${REPO_ROOT}/gates/G-API.json" ]; then
    fail_test "$tname" "dry-run must not create repo gates/G-API.json"
    return
  fi
  if [ "$had_live_ev" -eq 1 ]; then
    local after_hash
    after_hash="$(sha256sum "${REPO_ROOT}/gates/G-API.json" | awk '{print $1}')"
    if [ "$before_hash" != "$after_hash" ]; then
      fail_test "$tname" "dry-run mutated existing gates/G-API.json"
      return
    fi
  fi

  pass_test "$tname"
}

test_AC1_gapi_zero_planned_all_contracts_and_policy_matrix_pass
test_AC2_gapi_fails_naming_operation_id_and_ticket_on_501_and_planned
test_AC3_gapi_go_run_path_structured_log_and_version_guard
test_AC4_gapi_dry_run_clean_checkout_go_race_coverage_and_spec

printf '\nG-API dry-run tests: %d passed, %d failed\n' "$PASSED" "$FAILURES"
[ "$FAILURES" -eq 0 ]
