#!/usr/bin/env bash
# Named acceptance-criterion tests for G0-GATE (AC-1 through AC-4).
# Invoked directly or via `bash scripts/gates/g0.sh --dry-run`.
# Runs completely offline from a clean checkout without Docker, live GCP, or mutating gates/G0.json.
set -euo pipefail
export PYTHONDONTWRITEBYTECODE=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
G0_SCRIPT="${REPO_ROOT}/scripts/gates/g0.sh"
OWNERS_FILE="${SCRIPT_DIR}/owners.json"
DOC_FILE="${REPO_ROOT}/docs/gates/G0.md"

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/g0-gate-test.XXXXXX")"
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

# Start a stdlib Python HTTP server serving /api/v1/healthz?all=true from a JSON config file.
# Prints "<pid> <port>" to stdout.
start_healthz_server() {
  local cfg_file="$1"
  local port_file="$2"
  python3 - "$cfg_file" "$port_file" <<'PY' >/dev/null 2>&1 &
import http.server
import json
import sys
from urllib.parse import urlparse

cfg_path = sys.argv[1]
port_path = sys.argv[2]

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        cfg = json.loads(open(cfg_path, encoding="utf-8").read())
        parsed = urlparse(self.path)
        if parsed.path == "/api/v1/healthz":
            status = int(cfg.get("httpStatus", 200))
            body = json.dumps(cfg.get("body", {})).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            hdr_ver = cfg.get("headerVersion", "")
            if hdr_ver:
                self.send_header("X-Hugo-Version", hdr_ver)
            self.send_header("Cache-Control", "no-store")
            self.end_headers()
            self.wfile.write(body)
        else:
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
  printf '%s\n' "$pid" >> "$PIDS_FILE"
  local i=0
  while [ ! -s "$port_file" ] && [ "$i" -lt 50 ]; do
    sleep 0.05
    i=$((i + 1))
  done
  if [ ! -s "$port_file" ]; then
    echo "mock healthz server failed to start" >&2
    return 1
  fi
  cat "$port_file"
}

write_ready_fixture() {
  local out_file="$1"
  local env_name="$2"
  local version="$3"
  local ok_flag="$4"
  local checks_json="$5"
  python3 - "$out_file" "$env_name" "$version" "$ok_flag" "$checks_json" <<'PY'
import json, pathlib, sys
out_path, env_name, version, ok_flag, checks_raw = sys.argv[1:6]
doc = {
    "env": env_name,
    "version": version,
    "ok": ok_flag == "true",
    "checkedAt": "2026-12-12T12:00:00Z",
    "checks": json.loads(checks_raw),
}
p = pathlib.Path(out_path)
p.parent.mkdir(parents=True, exist_ok=True)
p.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
PY
}

write_mock_make() {
  local path="$1"
  cat >"$path" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

# Strip leading flags like --no-print-directory or -C <dir>
args=()
while [ $# -gt 0 ]; do
  case "$1" in
    --no-print-directory|-s) shift ;;
    -C) shift 2 ;;
    *) args+=("$1"); shift ;;
  esac
done

target="${args[0]:-}"
env_arg=""
ready_out=""
for tok in "${args[@]}"; do
  case "$tok" in
    ENV=*) env_arg="${tok#ENV=}" ;;
    READY_OUT=*) ready_out="${tok#READY_OUT=}" ;;
  esac
done

printf '%s\n' "${args[*]}" >> "${MOCK_MAKE_LOG}"

case "$target" in
  version)
    printf '%s\n' "${MOCK_VERSION}"
    exit 0
    ;;
  up|verify-otel|openapi-sync|verify-smoke)
    rc_var="MOCK_RC_$(printf '%s' "$target" | tr 'a-z-' 'A-Z_')"
    rc="${!rc_var:-0}"
    if [ "$rc" -ne 0 ]; then
      printf '%s\n' "${MOCK_ERR_TEXT:-step ${target} failed}" >&2
    fi
    exit "$rc"
    ;;
  cloud-up)
    if [ -n "${MOCK_CLOUD_UP_ENV_LOG:-}" ]; then
      printf 'PROJECT=%s NO_IMPERSONATE=%s IMPERSONATE_SA=%s CLOUDSDK_CONFIG=%s GAC=%s\n' \
        "${PROJECT:-}" "${NO_IMPERSONATE:-}" "${IMPERSONATE_SA:-}" \
        "${CLOUDSDK_CONFIG:-}" "${GOOGLE_APPLICATION_CREDENTIALS:-}" > "${MOCK_CLOUD_UP_ENV_LOG}"
    fi
    rc="${MOCK_RC_CLOUD_UP:-0}"
    if [ "$rc" -ne 0 ]; then
      printf '%s\n' "${MOCK_ERR_TEXT:-cloud-up failed}" >&2
    fi
    exit "$rc"
    ;;
  ready)
    eff_env="${env_arg:-${ENV:-local}}"
    out_path="${ready_out:-${READY_OUT:-ready.json}}"
    if [ "$eff_env" = "local" ]; then
      [ -z "${MOCK_LOCAL_READY_SRC:-}" ] || cp "${MOCK_LOCAL_READY_SRC}" "$out_path"
      rc="${MOCK_RC_LOCAL_READY:-0}"
      if [ "$rc" -ne 0 ]; then
        printf '%s\n' "${MOCK_LOCAL_READY_ERR:-local ready failed}" >&2
      fi
      exit "$rc"
    else
      [ -z "${MOCK_DEV_READY_SRC:-}" ] || cp "${MOCK_DEV_READY_SRC}" "$out_path"
      rc="${MOCK_RC_DEV_READY:-0}"
      if [ "$rc" -ne 0 ]; then
        printf '%s\n' "${MOCK_DEV_READY_ERR:-dev ready failed}" >&2
      fi
      exit "$rc"
    fi
    ;;
  *)
    printf 'mock make: unexpected target %s\n' "$target" >&2
    exit 99
    ;;
esac
EOF
  chmod +x "$path"
}

write_mock_gcloud() {
  local path="$1"
  cat >"$path" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$*" >> "${MOCK_GCLOUD_LOG}"
case "${1:-} ${2:-} ${3:-}" in
  "auth activate-service-account "*)
    # Verify key file has strict 0600 permissions inside isolated CLOUDSDK_CONFIG.
    key_file=""
    prev=""
    for arg in "$@"; do
      if [ "$prev" = "--key-file" ]; then
        key_file="$arg"
      fi
      case "$arg" in
        --key-file=*) key_file="${arg#--key-file=}" ;;
      esac
      prev="$arg"
    done
    if [ -z "$key_file" ] || [ ! -r "$key_file" ]; then
      echo "mock gcloud: missing --key-file" >&2
      exit 1
    fi
    printf '%s\n' "$key_file" > "${MOCK_GCLOUD_KEY_PATH_LOG}"
    exit 0
    ;;
  "auth print-access-token"*)
    exit "${MOCK_GCLOUD_IMPERSONATE_RC:-1}"
    ;;
  "config get-value"*)
    printf '%s\n' "${MOCK_GCLOUD_ACCOUNT:-deployer@hugo-517401.iam.gserviceaccount.com}"
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
EOF
  chmod +x "$path"
}

make_fleet_payload() {
  local out_file="$1"
  local version="$2"
  local all_up="$3"
  local all_match="$4"
  local header_ver="${5-$version}"
  local http_status="${6:-200}"
  python3 - "$out_file" "$version" "$all_up" "$all_match" "$header_ver" "$http_status" <<'PY'
import json, sys
out_path, ver, all_up, all_match, hdr_ver, status = sys.argv[1:7]
svc_status = "ok" if all_up == "true" else "down"
svc_match = all_match == "true"
svc_ver = ver if svc_match else "0.0.1.0.deadbeef0"
doc = {
    "httpStatus": int(status),
    "headerVersion": hdr_ver,
    "body": {
        "status": "ok" if all_up == "true" else "degraded",
        "service": "hugo-cloud-api",
        "mode": "live",
        "version": ver,
        "commit": ver.rsplit(".", 1)[-1],
        "checkedAt": "2026-12-12T12:00:00Z",
        "allUp": all_up == "true",
        "allVersionMatch": all_match == "true",
        "totalServices": 2,
        "upServices": 2 if all_up == "true" else 1,
        "matchedServices": 2 if svc_match else 1,
        "services": [
            {"service": "hugo-cloud-api", "program": "Platform", "module": "API", "kind": "gateway", "status": "ok", "version": ver, "versionMatch": True},
            {"service": "hugo-web", "program": "Clients", "module": "WEB", "kind": "gateway", "status": svc_status, "version": svc_ver, "versionMatch": svc_match},
        ],
        "runnerd": [],
    },
}
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(doc, fh)
PY
}

# ---------------------------------------------------------------------------
# AC-1: Given every INF and CON ticket is merged, when scripts/gates/g0.sh
# runs, then gates/G0.json has ok: true for local and dev with ready.json
# attached (and GCP_SA is honored automatically with temp-key cleanup).
# ---------------------------------------------------------------------------
test_AC1_g0_gate_local_and_dev_pass_with_ready_evidence() {
  local tname="test_AC1_g0_gate_local_and_dev_pass_with_ready_evidence"
  local dir="${TMP_ROOT}/ac1"
  mkdir -p "$dir/caller"

  local ver="0.1.0.50.0fe2029c7"
  local mock_make="${dir}/mock-make"
  local mock_gcloud="${dir}/mock-gcloud"
  write_mock_make "$mock_make"
  write_mock_gcloud "$mock_gcloud"

  write_ready_fixture "${dir}/local-ready.json" "local" "$ver" "true" \
    '[{"id":"ingress","ok":true,"status":"200","detail":"ok","fix":""},{"id":"web","ok":true,"status":"200","detail":"ok","fix":""}]'
  write_ready_fixture "${dir}/dev-ready.json" "dev" "$ver" "true" \
    '[{"id":"edge-tls","ok":true,"status":"ACTIVE","detail":"ok","fix":""},{"id":"api-healthz","ok":true,"status":"200","detail":"ok","fix":""}]'

  make_fleet_payload "${dir}/local-healthz.json" "$ver" "true" "true" "$ver" 200
  make_fleet_payload "${dir}/dev-healthz.json" "$ver" "true" "true" "$ver" 200
  local local_port dev_port
  local_port="$(start_healthz_server "${dir}/local-healthz.json" "${dir}/local.port")"
  dev_port="$(start_healthz_server "${dir}/dev-healthz.json" "${dir}/dev.port")"

  local sa_secret="FAKE_TEST_ONLY_NON_SECRET_KEY_MATERIAL_AC1"
  local gcp_sa_json
  gcp_sa_json="$(printf '{"type":"service_account","project_id":"hugo-517401","client_email":"deployer@hugo-517401.iam.gserviceaccount.com","private_key":"-----BEGIN PRIVATE KEY-----\\n%s\\n-----END PRIVATE KEY-----\\n"}' "$sa_secret")"

  local rc=0
  (
    cd "${dir}/caller"
    env -u PROJECT -u IMPERSONATE_SA -u NO_IMPERSONATE \
      -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT \
      -u GOOGLE_APPLICATION_CREDENTIALS -u CLOUDSDK_CONFIG \
      GCP_SA="$gcp_sa_json" \
      G0_MAKE_BIN="$mock_make" \
      G0_GCLOUD_BIN="$mock_gcloud" \
      G0_LOCAL_BASE_URL="http://127.0.0.1:${local_port}" \
      G0_DEV_API_URL="http://127.0.0.1:${dev_port}" \
      MOCK_VERSION="$ver" \
      MOCK_MAKE_LOG="${dir}/make.log" \
      MOCK_GCLOUD_LOG="${dir}/gcloud.log" \
      MOCK_GCLOUD_KEY_PATH_LOG="${dir}/keypath.log" \
      MOCK_CLOUD_UP_ENV_LOG="${dir}/cloudup.env" \
      MOCK_GCLOUD_IMPERSONATE_RC="1" \
      MOCK_LOCAL_READY_SRC="${dir}/local-ready.json" \
      MOCK_DEV_READY_SRC="${dir}/dev-ready.json" \
      bash "$G0_SCRIPT" --out "out/G0.json" >"${dir}/stdout.log" 2>"${dir}/stderr.log"
  ) || rc=$?

  if [ "$rc" -ne 0 ]; then
    fail_test "$tname" "expected exit 0, got ${rc}; stderr=$(cat "${dir}/stderr.log")"
    return
  fi

  local out_file="${dir}/caller/out/G0.json"
  if [ ! -f "$out_file" ]; then
    fail_test "$tname" "relative --out path not normalized to caller cwd (${out_file} missing)"
    return
  fi

  # Verify temp GCP_SA key file was cleaned up after script exit and never leaked.
  local key_path=""
  [ ! -f "${dir}/keypath.log" ] || key_path="$(cat "${dir}/keypath.log")"
  if [ -z "$key_path" ] || [ -e "$key_path" ]; then
    fail_test "$tname" "expected isolated GCP_SA key file to be created and cleaned up (key_path='${key_path}')"
    return
  fi
  if grep -q "$sa_secret" "$out_file" "${dir}/stdout.log" "${dir}/stderr.log"; then
    fail_test "$tname" "GCP_SA secret material leaked into output or G0.json"
    return
  fi

  if ! python3 - "$out_file" "${dir}/make.log" "${dir}/cloudup.env" "$ver" <<'PY'
import json, sys

g0 = json.loads(open(sys.argv[1], encoding="utf-8").read())
make_lines = [l.strip() for l in open(sys.argv[2], encoding="utf-8") if l.strip()]
cloudup_env = open(sys.argv[3], encoding="utf-8").read()
ver = sys.argv[4]

assert g0["gate"] == "G0", f"gate must be G0 for cut.sh, got {g0.get('gate')!r}"
assert g0["ticket"] == "G0-GATE", f"ticket mismatch: {g0.get('ticket')!r}"
assert g0["ok"] is True, f"expected ok=true, got {g0.get('ok')!r}"
assert g0["status"] == "pass", f"expected status=pass, got {g0.get('status')!r}"
assert g0["version"] == ver, f"version mismatch: {g0.get('version')!r}"
assert g0["failures"] == [], f"expected empty failures, got {g0.get('failures')!r}"

assert g0["local"]["ok"] is True
assert g0["local"]["ready"]["env"] == "local"
assert g0["local"]["ready"]["ok"] is True
assert len(g0["local"]["ready"]["checks"]) == 2
assert g0["local"]["healthz"]["allUp"] is True
assert g0["local"]["healthz"]["allVersionMatch"] is True

assert g0["dev"]["ok"] is True
assert g0["dev"]["ready"]["env"] == "dev"
assert g0["dev"]["ready"]["ok"] is True
assert len(g0["dev"]["ready"]["checks"]) == 2
assert g0["dev"]["healthz"]["allUp"] is True
assert g0["dev"]["healthz"]["allVersionMatch"] is True

targets = [line.split()[0] for line in make_lines]
expected_order = ["version", "up", "ready", "verify-otel", "openapi-sync", "verify-smoke", "cloud-up", "ready"]
assert targets == expected_order, f"expected make order {expected_order}, got {targets}"
assert "ENV=dev" in make_lines[6], f"cloud-up missing ENV=dev: {make_lines[6]}"
assert "ENV=dev" in make_lines[7], f"second ready missing ENV=dev: {make_lines[7]}"
assert "PROJECT=hugo-517401" in cloudup_env, f"GCP_SA project_id not propagated: {cloudup_env}"
assert "NO_IMPERSONATE=1" in cloudup_env, f"expected automatic NO_IMPERSONATE=1 fallback: {cloudup_env}"
PY
  then
    fail_test "$tname" "G0.json or command sequence assertions failed"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC-2: Given the cloud edge row is red, when the gate runs, then it exits 1,
# leaves local evidence intact and names INF-TF-EDGE as the owner (and scrubs
# any secrets in stderr via scripts/deploy/redact.py).
# ---------------------------------------------------------------------------
test_AC2_g0_gate_red_cloud_edge_exits_1_preserves_local_names_INF_TF_EDGE() {
  local tname="test_AC2_g0_gate_red_cloud_edge_exits_1_preserves_local_names_INF_TF_EDGE"
  local dir="${TMP_ROOT}/ac2"
  mkdir -p "$dir"

  local ver="0.1.0.50.0fe2029c7"
  local mock_make="${dir}/mock-make"
  write_mock_make "$mock_make"

  write_ready_fixture "${dir}/local-ready.json" "local" "$ver" "true" \
    '[{"id":"ingress","ok":true,"status":"200","detail":"local ingress ok","fix":""},{"id":"web","ok":true,"status":"200","detail":"local web ok","fix":""}]'
  write_ready_fixture "${dir}/dev-ready.json" "dev" "$ver" "false" \
    '[{"id":"edge-tls","ok":false,"status":"PROVISIONING","detail":"certificate provisioning for hugo-dev-edge-cert","fix":"Wait for DNS authorization"},{"id":"scim","ok":false,"status":"502","detail":"GET /scim/v2/Users returned 502","fix":"Check HTTPRoute hugo-api-route"}]'

  make_fleet_payload "${dir}/local-healthz.json" "$ver" "true" "true" "$ver" 200
  local local_port
  local_port="$(start_healthz_server "${dir}/local-healthz.json" "${dir}/local.port")"

  local rc=0
  env -u GCP_SA -u PROJECT \
    G0_MAKE_BIN="$mock_make" \
    G0_SKIP_GCP_AUTH="1" \
    G0_LOCAL_BASE_URL="http://127.0.0.1:${local_port}" \
    G0_DEV_API_URL="http://127.0.0.1:${local_port}" \
    MOCK_VERSION="$ver" \
    MOCK_MAKE_LOG="${dir}/make.log" \
    MOCK_LOCAL_READY_SRC="${dir}/local-ready.json" \
    MOCK_DEV_READY_SRC="${dir}/dev-ready.json" \
    MOCK_RC_DEV_READY="1" \
    MOCK_DEV_READY_ERR="edge probe failed Bearer super_secret_token_ac2" \
    bash "$G0_SCRIPT" --out "${dir}/G0.json" >"${dir}/stdout.log" 2>"${dir}/stderr.log" || rc=$?

  if [ "$rc" -ne 1 ]; then
    fail_test "$tname" "expected exit 1 on red cloud edge row, got ${rc}"
    return
  fi

  if ! grep -q "INF-TF-EDGE" "${dir}/stderr.log"; then
    fail_test "$tname" "stderr did not name INF-TF-EDGE: $(cat "${dir}/stderr.log")"
    return
  fi

  if grep -q "super_secret_token_ac2" "${dir}/stderr.log" "${dir}/G0.json"; then
    fail_test "$tname" "secret token leaked into stderr or G0.json"
    return
  fi

  if ! python3 - "${dir}/G0.json" <<'PY'
import json, sys
g0 = json.loads(open(sys.argv[1], encoding="utf-8").read())
assert g0["gate"] == "G0"
assert g0["ok"] is False
assert g0["status"] == "fail"
# Local evidence MUST remain intact even when dev fails.
assert g0["local"]["ok"] is True, "local.ok must remain true"
assert g0["local"]["ready"]["env"] == "local"
assert g0["local"]["ready"]["ok"] is True
assert len(g0["local"]["ready"]["checks"]) == 2
assert g0["local"]["healthz"]["allUp"] is True
assert g0["local"]["healthz"]["allVersionMatch"] is True
# Dev evidence & INF-TF-EDGE ownership.
assert g0["dev"]["ok"] is False
assert g0["dev"]["ready"]["env"] == "dev"
assert g0["dev"]["ready"]["ok"] is False
owners = {f["checkId"]: f["owner"] for f in g0["failures"]}
assert owners.get("edge-tls") == "INF-TF-EDGE", f"expected INF-TF-EDGE for edge-tls, got {owners}"
assert owners.get("scim") == "INF-TF-EDGE", f"expected INF-TF-EDGE for scim, got {owners}"
for f in g0["failures"]:
    assert f["action"], f"missing if-red action on failure {f}"
PY
  then
    fail_test "$tname" "G0.json assertions failed for red cloud edge"
    return
  fi

  # Subcase 2b: Malformed GCP_SA must fail closed on gcp-auth (INF-GCP-BOOTSTRAP),
  # preserve local evidence intact, and never leak raw GCP_SA text.
  local rc_bad_sa=0
  env -u PROJECT \
    GCP_SA="NOT_VALID_JSON_SECRET_TOKEN_AC2B" \
    G0_MAKE_BIN="$mock_make" \
    G0_LOCAL_BASE_URL="http://127.0.0.1:${local_port}" \
    MOCK_VERSION="$ver" \
    MOCK_MAKE_LOG="${dir}/make-2b.log" \
    MOCK_LOCAL_READY_SRC="${dir}/local-ready.json" \
    bash "$G0_SCRIPT" --out "${dir}/G0-2b.json" >"${dir}/2b.out" 2>"${dir}/2b.err" || rc_bad_sa=$?
  if [ "$rc_bad_sa" -ne 1 ] || ! grep -q "INF-GCP-BOOTSTRAP" "${dir}/2b.err"; then
    fail_test "$tname" "2b expected exit 1 with INF-GCP-BOOTSTRAP on malformed GCP_SA (rc=${rc_bad_sa})"
    return
  fi
  if grep -q "NOT_VALID_JSON_SECRET_TOKEN_AC2B" "${dir}/2b.err" "${dir}/G0-2b.json"; then
    fail_test "$tname" "2b malformed GCP_SA value leaked into stderr or G0.json"
    return
  fi
  if ! python3 - "${dir}/G0-2b.json" <<'PY'
import json, sys
g0 = json.loads(open(sys.argv[1], encoding="utf-8").read())
assert g0["ok"] is False and g0["local"]["ok"] is True and g0["dev"]["ok"] is False
assert any(f["checkId"] == "gcp-auth" and f["owner"] == "INF-GCP-BOOTSTRAP" for f in g0["failures"])
PY
  then
    fail_test "$tname" "2b G0.json assertions failed for malformed GCP_SA"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC-3: Verifies 5-part `make version` and `/api/v1/healthz?all=true`
# `allUp && allVersionMatch` checks (both passing and fail-closed rejections).
# ---------------------------------------------------------------------------
test_AC3_g0_gate_version_5part_and_healthz_all_up_and_version_match() {
  local tname="test_AC3_g0_gate_version_5part_and_healthz_all_up_and_version_match"
  local dir="${TMP_ROOT}/ac3"
  mkdir -p "$dir"

  local ver="0.1.0.50.0fe2029c7"
  local mock_make="${dir}/mock-make"
  write_mock_make "$mock_make"

  write_ready_fixture "${dir}/local-ready.json" "local" "$ver" "true" \
    '[{"id":"ingress","ok":true,"status":"200","detail":"ok","fix":""}]'
  write_ready_fixture "${dir}/dev-ready.json" "dev" "$ver" "true" \
    '[{"id":"edge-tls","ok":true,"status":"ACTIVE","detail":"ok","fix":""}]'

  # Subcase 3a: Non-5-part version MUST fail closed with owner INF-VERSION.
  local rc_bad_ver=0
  env -u GCP_SA G0_MAKE_BIN="$mock_make" G0_SKIP_GCP_AUTH="1" \
    MOCK_VERSION="0.1.0" \
    MOCK_MAKE_LOG="${dir}/make-3a.log" \
    bash "$G0_SCRIPT" --out "${dir}/G0-3a.json" >"${dir}/3a.out" 2>"${dir}/3a.err" || rc_bad_ver=$?
  if [ "$rc_bad_ver" -ne 1 ] || ! grep -q "INF-VERSION" "${dir}/3a.err"; then
    fail_test "$tname" "3a expected exit 1 with INF-VERSION for non-5-part version (rc=${rc_bad_ver})"
    return
  fi

  # Subcase 3b: Local /api/v1/healthz?all=true with allVersionMatch=false MUST fail with INF-FLEET
  # and MUST NOT proceed to cloud-up.
  make_fleet_payload "${dir}/h-drift.json" "$ver" "true" "false" "$ver" 200
  local drift_port
  drift_port="$(start_healthz_server "${dir}/h-drift.json" "${dir}/drift.port")"
  local rc_drift=0
  env -u GCP_SA G0_MAKE_BIN="$mock_make" G0_SKIP_GCP_AUTH="1" \
    G0_LOCAL_BASE_URL="http://127.0.0.1:${drift_port}" \
    MOCK_VERSION="$ver" \
    MOCK_MAKE_LOG="${dir}/make-3b.log" \
    MOCK_LOCAL_READY_SRC="${dir}/local-ready.json" \
    bash "$G0_SCRIPT" --out "${dir}/G0-3b.json" >"${dir}/3b.out" 2>"${dir}/3b.err" || rc_drift=$?
  if [ "$rc_drift" -ne 1 ] || ! grep -q "INF-FLEET" "${dir}/3b.err"; then
    fail_test "$tname" "3b expected exit 1 with INF-FLEET on local version drift (rc=${rc_drift})"
    return
  fi
  if grep -q "cloud-up" "${dir}/make-3b.log"; then
    fail_test "$tname" "3b must not run cloud-up after local healthz failure"
    return
  fi

  # Subcase 3c: Dev /api/v1/healthz?all=true with allUp=false MUST fail with INF-FLEET
  # while keeping local evidence intact.
  make_fleet_payload "${dir}/h-ok.json" "$ver" "true" "true" "$ver" 200
  make_fleet_payload "${dir}/h-down.json" "$ver" "false" "true" "$ver" 200
  local ok_port down_port
  ok_port="$(start_healthz_server "${dir}/h-ok.json" "${dir}/ok.port")"
  down_port="$(start_healthz_server "${dir}/h-down.json" "${dir}/down.port")"
  local rc_down=0
  env -u GCP_SA G0_MAKE_BIN="$mock_make" G0_SKIP_GCP_AUTH="1" \
    G0_LOCAL_BASE_URL="http://127.0.0.1:${ok_port}" \
    G0_DEV_API_URL="http://127.0.0.1:${down_port}" \
    MOCK_VERSION="$ver" \
    MOCK_MAKE_LOG="${dir}/make-3c.log" \
    MOCK_LOCAL_READY_SRC="${dir}/local-ready.json" \
    MOCK_DEV_READY_SRC="${dir}/dev-ready.json" \
    bash "$G0_SCRIPT" --out "${dir}/G0-3c.json" >"${dir}/3c.out" 2>"${dir}/3c.err" || rc_down=$?
  if [ "$rc_down" -ne 1 ] || ! grep -q "INF-FLEET" "${dir}/3c.err"; then
    fail_test "$tname" "3c expected exit 1 with INF-FLEET on dev allUp=false (rc=${rc_down})"
    return
  fi

  if ! python3 - "${dir}/G0-3b.json" "${dir}/G0-3c.json" <<'PY'
import json, sys
b = json.loads(open(sys.argv[1], encoding="utf-8").read())
c = json.loads(open(sys.argv[2], encoding="utf-8").read())
assert b["ok"] is False and b["local"]["ok"] is False
assert any(f["owner"] == "INF-FLEET" for f in b["failures"])
assert c["ok"] is False and c["local"]["ok"] is True and c["dev"]["ok"] is False
assert c["local"]["healthz"]["allUp"] is True and c["local"]["healthz"]["allVersionMatch"] is True
assert c["dev"]["healthz"]["allUp"] is False
assert any(f["owner"] == "INF-FLEET" and f["env"] == "dev" for f in c["failures"])
PY
  then
    fail_test "$tname" "3b/3c JSON assertions failed"
    return
  fi

  # Subcase 3d: Missing X-Hugo-Version header MUST fail closed with INF-FLEET.
  make_fleet_payload "${dir}/h-nohdr.json" "$ver" "true" "true" "" 200
  local nohdr_port
  nohdr_port="$(start_healthz_server "${dir}/h-nohdr.json" "${dir}/nohdr.port")"
  local rc_nohdr=0
  env -u GCP_SA G0_MAKE_BIN="$mock_make" G0_SKIP_GCP_AUTH="1" \
    G0_LOCAL_BASE_URL="http://127.0.0.1:${nohdr_port}" \
    MOCK_VERSION="$ver" \
    MOCK_MAKE_LOG="${dir}/make-3d.log" \
    MOCK_LOCAL_READY_SRC="${dir}/local-ready.json" \
    bash "$G0_SCRIPT" --out "${dir}/G0-3d.json" >"${dir}/3d.out" 2>"${dir}/3d.err" || rc_nohdr=$?
  if [ "$rc_nohdr" -ne 1 ] || ! grep -q "X-Hugo-Version" "${dir}/3d.err"; then
    fail_test "$tname" "3d expected exit 1 mentioning X-Hugo-Version on missing header (rc=${rc_nohdr})"
    return
  fi

  pass_test "$tname"
}

# ---------------------------------------------------------------------------
# AC-4: Clean-checkout dry-run contract, shell syntax, valid ticket IDs in
# owners.json, complete ready.d check ID mapping, and docs/gates/G0.md sync.
# ---------------------------------------------------------------------------
test_AC4_g0_gate_dry_run_clean_checkout_doc_owners_and_syntax() {
  local tname="test_AC4_g0_gate_dry_run_clean_checkout_doc_owners_and_syntax"

  if ! bash -n "$G0_SCRIPT" "${SCRIPT_DIR}/g0_test.sh"; then
    fail_test "$tname" "bash -n failed on g0 scripts"
    return
  fi

  if [ ! -f "$DOC_FILE" ] || [ ! -f "$OWNERS_FILE" ]; then
    fail_test "$tname" "missing required deliverable docs/gates/G0.md or scripts/gates/g0/owners.json"
    return
  fi

  if ! python3 - "$REPO_ROOT" "$OWNERS_FILE" "$DOC_FILE" <<'PY'
import json, pathlib, re, sys

repo_root = pathlib.Path(sys.argv[1])
owners_doc = json.loads(pathlib.Path(sys.argv[2]).read_text(encoding="utf-8"))
g0_md = pathlib.Path(sys.argv[3]).read_text(encoding="utf-8")

pack = json.loads((repo_root / "HUGO/tickets/HUGO_TICKETS.json").read_text(encoding="utf-8"))
tickets = pack if isinstance(pack, list) else pack.get("tickets", [])
valid_ids = {t["tempId"] for t in tickets if isinstance(t, dict) and t.get("tempId")}
infra_md = (repo_root / "docs/spec/INFRA.md").read_text(encoding="utf-8")
overlay_ids = set(re.findall(r"\bCAP-[A-Z0-9]+(?:-[A-Z0-9]+)*\b", infra_md))

# 1. Every owner ticket in owners.json must exist in HUGO_TICKETS.json (or be a documented CAP-* overlay
# ticket in docs/spec/INFRA.md) and every check/step must be documented in docs/gates/G0.md.
def check_entry(name, entry):
    owner = entry.get("owner", "")
    action = entry.get("action", "")
    assert owner in valid_ids or owner in overlay_ids, f"unknown owner ticket {owner!r} for {name!r}"
    assert action.strip(), f"empty if-red action for {name!r}"
    assert f"`{name}`" in g0_md, f"docs/gates/G0.md missing check/step `{name}`"
    if owner in valid_ids:
        assert owner in g0_md, f"docs/gates/G0.md missing owner ticket {owner}"
    else:
        assert owner in infra_md, f"docs/spec/INFRA.md missing overlay owner ticket {owner}"

# clean-logs ownership must point directly at the CAP-CLEAN-LOG-SWEEP sweep ticket.
clean_logs_entry = owners_doc["checks"].get("clean-logs", {})
assert clean_logs_entry.get("local", {}).get("owner") == "CAP-CLEAN-LOG-SWEEP", clean_logs_entry
assert clean_logs_entry.get("dev", {}).get("owner") == "CAP-CLEAN-LOG-SWEEP", clean_logs_entry

for env_key in ("local", "dev"):
    for step_name, entry in owners_doc["steps"][env_key].items():
        check_entry(step_name, entry)

for cid, entry in owners_doc["checks"].items():
    if "local" in entry or "dev" in entry:
        for env_key in ("local", "dev"):
            if env_key in entry:
                check_entry(cid, entry[env_key])
    else:
        check_entry(cid, entry)

# 2. Every static check ID emitted by scripts/ready.d/*.sh must be mapped in owners.json.
emit_re = re.compile(r'emit_(?:check|json)\s+"([a-z0-9][a-z0-9_-]*)"')
emitted_ids = set()
for sh in sorted((repo_root / "scripts/ready.d").glob("*.sh")):
    text = sh.read_text(encoding="utf-8")
    for m in emit_re.finditer(text):
        emitted_ids.add(m.group(1))
# Include synthetic ready.sh check IDs and dynamic cloud role checks.
emitted_ids.update({
    "cloud-config", "cloud-urls",
    "cloud-api-healthz", "cloud-api-readyz",
    "cloud-hub-healthz", "cloud-hub-readyz",
    "cloud-scheduler-healthz", "cloud-scheduler-readyz",
    "cloud-worker-healthz", "cloud-worker-readyz",
    "healthshim", "vertex",
})
missing = sorted(cid for cid in emitted_ids if cid not in owners_doc["checks"])
assert not missing, f"ready.d check IDs missing from owners.json: {missing}"

# 3. docs/gates/G0.md must document evidence files and dry-run command.
for required_snippet in ("gates/G0.json", "ready.json", "scripts/gates/g0.sh", "--dry-run", "INF-TF-EDGE"):
    assert required_snippet in g0_md, f"docs/gates/G0.md missing required section/reference: {required_snippet}"
PY
  then
    fail_test "$tname" "owner/doc/ready.d validation failed"
    return
  fi

  pass_test "$tname"
}

test_AC1_g0_gate_local_and_dev_pass_with_ready_evidence
test_AC2_g0_gate_red_cloud_edge_exits_1_preserves_local_names_INF_TF_EDGE
test_AC3_g0_gate_version_5part_and_healthz_all_up_and_version_match
test_AC4_g0_gate_dry_run_clean_checkout_doc_owners_and_syntax

printf '\n[g0-test] passed=%d failed=%d\n' "$PASSED" "$FAILURES"
[ "$FAILURES" -eq 0 ]
