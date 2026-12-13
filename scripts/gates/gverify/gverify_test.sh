#!/usr/bin/env bash
# Offline acceptance test suite for Gate G-VERIFY (`scripts/gates/gverify.sh`).
# Exercises AC-1..AC-4 + NFR-1 deterministically without Docker or mutating gates/G-VERIFY.json.
set -euo pipefail

export PYTHONDONTWRITEBYTECODE=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
GVERIFY_SCRIPT="${REPO_ROOT}/scripts/gates/gverify.sh"
HELPER_PY="${SCRIPT_DIR}/gate.py"
BUILDINFO_SCRIPT="${REPO_ROOT}/scripts/buildinfo.sh"

PASSED=0
FAILURES=0

pass_test() {
  printf '[gverify-test] PASS %s\n' "$1"
  PASSED=$((PASSED + 1))
}

fail_test() {
  printf '[gverify-test] FAIL %s: %s\n' "$1" "$2" >&2
  FAILURES=$((FAILURES + 1))
}

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/hugo-gverify-test.XXXXXX")"
chmod 700 "$TMP_ROOT"
MOCK_PIDS=()
cleanup() {
  for pid in "${MOCK_PIDS[@]:-}"; do
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$TMP_ROOT"
}
trap cleanup EXIT INT TERM

STAMPED_VERSION="$(bash "$BUILDINFO_SCRIPT" --version)"

# Start a mock HTTP fleet/web server serving /api/v1/healthz?all=true and /.
start_mock_server() {
  local version="$1"
  local ui_version="$2"
  local all_up="$3"
  local all_match="$4"
  local ready_file="$5"

  python3 - "$version" "$ui_version" "$all_up" "$all_match" "$ready_file" <<'PY' &
import http.server, json, pathlib, signal, socketserver, sys

fleet_ver, ui_ver, all_up_s, all_match_s, ready_file = sys.argv[1:6]
all_up = all_up_s == "1"
all_match = all_match_s == "1"

class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        return

    def do_GET(self):
        if self.path.startswith("/api/v1/healthz"):
            svc_match = all_match
            payload = {
                "service": "hugo-cloud-api",
                "status": "ok" if all_up else "degraded",
                "version": fleet_ver,
                "shortHash": fleet_ver.rsplit(".", 1)[-1],
                "allUp": all_up,
                "allVersionMatch": all_match,
                "totalServices": 2,
                "upServices": 2 if all_up else 1,
                "matchedServices": 2 if all_match else 1,
                "services": [
                    {
                        "service": "hugo-cloud-api",
                        "status": "ok",
                        "version": fleet_ver,
                        "versionMatch": True,
                    },
                    {
                        "service": "hugo-web",
                        "status": "ok" if all_up else "down",
                        "version": fleet_ver if svc_match else "0.0.0.0.deadbeef0",
                        "versionMatch": svc_match,
                    },
                ],
            }
            raw = json.dumps(payload).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Hugo-Version", fleet_ver)
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)
            return
        if self.path == "/" or self.path.startswith("/?"):
            html_doc = (
                "<!doctype html><html><head>"
                f'<meta name="hugo-version" content="{ui_ver}" />'
                "</head><body><main>HuGo</main>"
                f'<footer><span data-testid="ui-version">v{ui_ver}</span></footer>'
                "</body></html>"
            ).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "text/html; charset=utf-8")
            self.send_header("X-Hugo-Version", ui_ver)
            self.send_header("Content-Length", str(len(html_doc)))
            self.end_headers()
            self.wfile.write(html_doc)
            return
        self.send_response(404)
        self.end_headers()

class Server(socketserver.TCPServer):
    allow_reuse_address = True

srv = Server(("127.0.0.1", 0), Handler)
port = srv.server_address[1]
pathlib.Path(ready_file).write_text(f"{port}\n", encoding="utf-8")

def _stop(_sig, _frame):
    raise SystemExit(0)

signal.signal(signal.SIGTERM, _stop)
signal.signal(signal.SIGINT, _stop)
try:
    srv.serve_forever()
except SystemExit:
    pass
finally:
    srv.server_close()
PY
  local pid=$!
  MOCK_PIDS+=("$pid")
  local waited=0
  while [ ! -s "$ready_file" ] && [ "$waited" -lt 100 ]; do
    sleep 0.05
    waited=$((waited + 1))
  done
  if [ ! -s "$ready_file" ]; then
    echo "mock server failed to start" >&2
    return 1
  fi
}

# Helper to generate realistic verification report.json + report.html files.
write_synthetic_report() {
  local out_dir="$1"
  local env_name="$2"
  local version="$3"
  local mode="$4" # green | fail_clickable | truncated_html
  local base_url="${5:-https://${env_name}.hugo.test}"

  python3 - "$REPO_ROOT" "$out_dir" "$env_name" "$version" "$mode" "$base_url" <<'PY'
import html, json, pathlib, sys
import yaml

repo_root = pathlib.Path(sys.argv[1])
out_dir = pathlib.Path(sys.argv[2])
env_name = sys.argv[3]
version = sys.argv[4]
mode = sys.argv[5]
base_url = sys.argv[6]
out_dir.mkdir(parents=True, exist_ok=True)

users_doc = yaml.safe_load((repo_root / "fixtures/data/idp/users.yaml").read_text(encoding="utf-8"))
personas = []
for u in users_doc.get("users", []):
    if u.get("email_verified") is True and u.get("groups") and not (isinstance(u.get("accounts"), list) and len(u["accounts"]) > 1):
        personas.append(u["email"])

cases = []
for email in personas:
    slug = email.replace("@", "-").replace(".", "-")
    cases.append({
        "id": f"chromium:persona-{slug}",
        "name": f"personas > sign in {email}",
        "source": "playwright",
        "area": "web",
        "persona": email,
        "url": f"https://{env_name}.hugo.test/",
        "status": "pass",
        "duration_ms": 120,
    })

for i in range(1, 52):
    sid = f"S{i:02d}"
    cases.append({
        "id": f"chromium:screen-{sid}",
        "name": f"screens > {sid} ready state",
        "source": "playwright",
        "area": "web",
        "persona": "owner@acme.test",
        "url": f"https://{env_name}.hugo.test/",
        "status": "pass",
        "duration_ms": 40,
    })

click_status = "fail" if mode == "fail_clickable" else "pass"
click_case = {
    "id": "chromium:click-S02:roster-new-bot",
    "name": "clickables > S02:roster-new-bot opens create bot flow",
    "source": "playwright",
    "area": "web",
    "persona": "owner@acme.test",
    "url": f"https://{env_name}.hugo.test/bots",
    "status": click_status,
    "duration_ms": 55,
}
if click_status == "fail":
    click_case["error"] = "Timed out waiting for [data-testid='create-bot-submit'] after clicking S02:roster-new-bot"
cases.append(click_case)

cases.append({
    "id": "api-list-bots-acme-owner",
    "name": "GET /api/v1/bots (owner@acme.test)",
    "source": "api",
    "area": "bots",
    "persona": "owner@acme.test",
    "method": "GET",
    "url": f"https://{env_name}.hugo.test/api/v1/bots",
    "status": "pass",
    "duration_ms": 12,
})
cases.append({
    "id": "clean-logs",
    "name": "Clean logs gate (zero unexpected WARN/ERROR)",
    "source": "data",
    "area": "data",
    "status": "pass",
    "duration_ms": 25,
})

failed_count = sum(1 for c in cases if c["status"] == "fail")
passed_count = sum(1 for c in cases if c["status"] == "pass")
report = {
    "schema_version": "1.0",
    "generated_at": "2026-12-13T18:00:00Z",
    "env": env_name,
    "base_url": base_url,
    "version": version,
    "commit": version.rsplit(".", 1)[-1],
    "passed": failed_count == 0,
    "summary": {
        "total": len(cases),
        "passed": passed_count,
        "failed": failed_count,
        "skipped": 0,
        "playwright": sum(1 for c in cases if c["source"] == "playwright"),
        "api": sum(1 for c in cases if c["source"] == "api"),
        "data": sum(1 for c in cases if c["source"] == "data"),
    },
    "cases": cases,
}
(out_dir / "report.json").write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")

if mode == "truncated_html":
    html_body = f"<!doctype html><html><head><title>Empty</title></head><body>{version}</body></html>"
else:
    rows = []
    for c in cases:
        rows.append(
            f"<tr><td>{html.escape(c['id'])}</td><td>{html.escape(c['name'])}</td>"
            f"<td>{html.escape(c.get('persona', ''))}</td><td>{html.escape(c['status'])}</td></tr>"
        )
    html_body = (
        f"<!doctype html><html><head><title>HUGO Verification ({html.escape(env_name)})</title></head>"
        f"<body><h1>{html.escape(version)}</h1><table>{''.join(rows)}</table></body></html>"
    )
(out_dir / "report.html").write_text(html_body, encoding="utf-8")
PY
}

# Build a stub `make` binary for hermetic end-to-end orchestration tests.
make_stub_make() {
  local stub_path="$1"
  local log_path="$2"
  local version="$3"
  local local_mode="$4"
  local dev_mode="$5"

  cat >"$stub_path" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf 'ENV_HUGO_BASE_URL=%s %s\n' "\${HUGO_BASE_URL:-}" "\$*" >> "${log_path}"
if [ "\${1:-}" = "--no-print-directory" ]; then
  shift
fi
target="\${1:-}"
shift || true
case "\$target" in
  version)
    printf '%s\n' "${version}"
    ;;
  up|seed|test-all|deploy)
    exit 0
    ;;
  verify)
    env_val="local"
    out_dir="${TMP_ROOT}/unused"
    for arg in "\$@"; do
      case "\$arg" in
        ENV=*) env_val="\${arg#ENV=}" ;;
        VERIFY_OUT_DIR=*) out_dir="\${arg#VERIFY_OUT_DIR=}" ;;
      esac
    done
    mode="${local_mode}"
    if [ "\$env_val" != "local" ]; then
      mode="${dev_mode}"
    fi
    if [ "\$mode" = "fail_clickable" ]; then
      exit 1
    fi
    exit 0
    ;;
  *)
    printf 'unexpected make target: %s\n' "\$target" >&2
    exit 2
    ;;
esac
EOF
  chmod +x "$stub_path"
}

# AC-1: Given every ticket is merged, when the gate runs, then both reports are green
# and gates/G-VERIFY.json records the 5-part version verified.
test_AC1_gverify_both_reports_green_writes_5part_version() {
  local case_dir="${TMP_ROOT}/ac1"
  mkdir -p "${case_dir}/local" "${case_dir}/dev" "${case_dir}/gates"

  start_mock_server "$STAMPED_VERSION" "$STAMPED_VERSION" 1 1 "${case_dir}/local.port"
  start_mock_server "$STAMPED_VERSION" "$STAMPED_VERSION" 1 1 "${case_dir}/dev.port"
  local local_port dev_port
  local_port="$(tr -d '[:space:]' <"${case_dir}/local.port")"
  dev_port="$(tr -d '[:space:]' <"${case_dir}/dev.port")"

  local local_url="http://127.0.0.1:${local_port}"
  local dev_url="http://127.0.0.1:${dev_port}"

  write_synthetic_report "${case_dir}/local" "local" "$STAMPED_VERSION" "green" "$local_url"
  # Trailing slash verifies rstrip('/') normalization in inspect-report.
  write_synthetic_report "${case_dir}/dev" "dev" "$STAMPED_VERSION" "green" "${dev_url}/"

  local stub_make="${case_dir}/stub-make.sh"
  local make_log="${case_dir}/make.log"
  make_stub_make "$stub_make" "$make_log" "$STAMPED_VERSION" "green" "green"

  local out_json="${case_dir}/gates/G-VERIFY.json"
  local stderr_log="${case_dir}/stderr.log"

  # Export a poisoned ambient HUGO_BASE_URL to prove gverify.sh clears it and forwards
  # explicit per-environment HUGO_BASE_URL as both env and make variable.
  if ! HUGO_BASE_URL="https://ambient-wrong.example.test" GVERIFY_MAKE_BIN="$stub_make" bash "$GVERIFY_SCRIPT" \
    --local-base-url "${local_url}/" \
    --dev-base-url "${dev_url}/" \
    --local-report-dir "${case_dir}/local" \
    --dev-report-dir "${case_dir}/dev" \
    --out "$out_json" \
    --log-json >"${case_dir}/stdout.log" 2>"$stderr_log"; then
    fail_test "AC1" "gverify.sh exited non-zero on green local + dev reports: $(cat "$stderr_log")"
    return
  fi

  if ! python3 - "$out_json" "$STAMPED_VERSION" "$make_log" "$stderr_log" "$local_url" "$dev_url" <<'PY'; then
import json, pathlib, re, sys

doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
expected_ver = sys.argv[2]
make_log = pathlib.Path(sys.argv[3]).read_text(encoding="utf-8")
stderr_log = pathlib.Path(sys.argv[4]).read_text(encoding="utf-8")
local_url = sys.argv[5]
dev_url = sys.argv[6]

assert doc["gate"] == "G-VERIFY", doc
assert doc["ticket"] == "G-VERIFY", doc
assert doc["ok"] is True, doc
assert doc["status"] == "pass", doc
assert doc["cloud_verified"] is True, doc
assert doc["version"] == expected_ver, (doc["version"], expected_ver)
assert re.match(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$", doc["version"]), doc["version"]
assert doc["environments"]["local"]["ok"] is True
assert doc["environments"]["dev"]["ok"] is True
assert doc["environments"]["local"]["fleet"]["allUp"] is True
assert doc["environments"]["local"]["fleet"]["allVersionMatch"] is True
assert doc["environments"]["local"]["fleet"]["ui_version_match"] is True
assert doc["environments"]["dev"]["fleet"]["allUp"] is True
assert doc["environments"]["dev"]["fleet"]["allVersionMatch"] is True
assert doc["environments"]["dev"]["fleet"]["ui_version_match"] is True
assert doc["environments"]["local"]["report"]["base_url"] == local_url
assert doc["environments"]["dev"]["report"]["base_url"] == dev_url
assert doc["failures"] == [], doc["failures"]

assert "ambient-wrong.example.test" not in make_log, f"ambient HUGO_BASE_URL leaked into make:\n{make_log}"
lines = [line.split() for line in make_log.splitlines() if line.strip()]
assert any(toks == ["ENV_HUGO_BASE_URL=", "up"] for toks in lines), make_log
assert any(toks == ["ENV_HUGO_BASE_URL=", "seed", "--", "--reset"] for toks in lines), make_log
assert any(toks == ["ENV_HUGO_BASE_URL=", "test-all"] for toks in lines), make_log
assert any(toks == ["ENV_HUGO_BASE_URL=", "deploy", "ENV=dev", "REL=latest"] for toks in lines), make_log

local_verify_lines = [
    toks for toks in lines if len(toks) > 1 and toks[1] == "verify" and "ENV=local" in toks[2:]
]
assert len(local_verify_lines) == 1, make_log
assert local_verify_lines[0][0] == f"ENV_HUGO_BASE_URL={local_url}", local_verify_lines[0]
assert f"HUGO_BASE_URL={local_url}" in local_verify_lines[0][2:], local_verify_lines[0]

dev_verify_lines = [
    toks for toks in lines if len(toks) > 1 and toks[1] == "verify" and "ENV=dev" in toks[2:]
]
assert len(dev_verify_lines) == 1, make_log
assert dev_verify_lines[0][0] == f"ENV_HUGO_BASE_URL={dev_url}", dev_verify_lines[0]
assert f"HUGO_BASE_URL={dev_url}" in dev_verify_lines[0][2:], dev_verify_lines[0]

assert '"event": "ver.g_verify"' in stderr_log, stderr_log
PY
    fail_test "AC1" "gates/G-VERIFY.json assertion failed"
    return
  fi

  pass_test "AC1_gverify_both_reports_green_writes_5part_version"
}

# AC-2: Given one clickable case fails in cloud only, when the gate ends, then it fails
# and the report names the case, persona and environment. Also verifies fleet/UI drift fail closed.
test_AC2_gverify_cloud_only_clickable_failure_names_case_persona_env() {
  local case_dir="${TMP_ROOT}/ac2"
  mkdir -p "${case_dir}/local" "${case_dir}/dev" "${case_dir}/gates"

  start_mock_server "$STAMPED_VERSION" "$STAMPED_VERSION" 1 1 "${case_dir}/local.port"
  start_mock_server "$STAMPED_VERSION" "$STAMPED_VERSION" 1 1 "${case_dir}/dev.port"
  local local_port dev_port
  local_port="$(tr -d '[:space:]' <"${case_dir}/local.port")"
  dev_port="$(tr -d '[:space:]' <"${case_dir}/dev.port")"

  local local_url="http://127.0.0.1:${local_port}"
  local dev_url="http://127.0.0.1:${dev_port}"

  write_synthetic_report "${case_dir}/local" "local" "$STAMPED_VERSION" "green" "$local_url"
  write_synthetic_report "${case_dir}/dev" "dev" "$STAMPED_VERSION" "fail_clickable" "$dev_url"

  local stub_make="${case_dir}/stub-make.sh"
  make_stub_make "$stub_make" "${case_dir}/make.log" "$STAMPED_VERSION" "green" "fail_clickable"

  local out_json="${case_dir}/gates/G-VERIFY.json"
  local stderr_log="${case_dir}/stderr.log"

  local rc=0
  GVERIFY_MAKE_BIN="$stub_make" bash "$GVERIFY_SCRIPT" \
    --local-base-url "$local_url" \
    --dev-base-url "$dev_url" \
    --local-report-dir "${case_dir}/local" \
    --dev-report-dir "${case_dir}/dev" \
    --out "$out_json" >"${case_dir}/stdout.log" 2>"$stderr_log" || rc=$?

  if [ "$rc" -eq 0 ]; then
    fail_test "AC2" "expected non-zero exit when cloud clickable fails"
    return
  fi

  if ! python3 - "$out_json" "$stderr_log" <<'PY'; then
import json, pathlib, sys

doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
stderr_txt = pathlib.Path(sys.argv[2]).read_text(encoding="utf-8")

assert doc["ok"] is False, doc
assert doc["status"] == "fail", doc
assert doc["environments"]["local"]["ok"] is True, doc["environments"]["local"]
assert doc["environments"]["dev"]["ok"] is False, doc["environments"]["dev"]

case_failures = [f for f in doc["failures"] if f.get("kind") == "case"]
assert len(case_failures) == 1, doc["failures"]
cf = case_failures[0]
assert cf["case_id"] == "chromium:click-S02:roster-new-bot", cf
assert cf["persona"] == "owner@acme.test", cf
assert cf["environment"] == "dev", cf

assert "chromium:click-S02:roster-new-bot" in stderr_txt, stderr_txt
assert "owner@acme.test" in stderr_txt, stderr_txt
assert "env=dev" in stderr_txt, stderr_txt
PY
    fail_test "AC2" "cloud-only clickable failure did not name case, persona, and environment"
    return
  fi

  # Negative sub-check 1: fleet allVersionMatch=false fails closed.
  start_mock_server "$STAMPED_VERSION" "$STAMPED_VERSION" 1 0 "${case_dir}/drift-fleet.port"
  local drift_fleet_port drift_fleet_url
  drift_fleet_port="$(tr -d '[:space:]' <"${case_dir}/drift-fleet.port")"
  drift_fleet_url="http://127.0.0.1:${drift_fleet_port}"
  write_synthetic_report "${case_dir}/dev-green-fleet" "dev" "$STAMPED_VERSION" "green" "$drift_fleet_url"
  local stub_make_ok="${case_dir}/stub-make-ok.sh"
  make_stub_make "$stub_make_ok" "${case_dir}/make-ok.log" "$STAMPED_VERSION" "green" "green"

  local fleet_rc=0
  GVERIFY_MAKE_BIN="$stub_make_ok" bash "$GVERIFY_SCRIPT" \
    --local-base-url "$local_url" \
    --dev-base-url "$drift_fleet_url" \
    --local-report-dir "${case_dir}/local" \
    --dev-report-dir "${case_dir}/dev-green-fleet" \
    --out "${case_dir}/gates/G-VERIFY-fleet-drift.json" >"${case_dir}/fdrift.out" 2>"${case_dir}/fdrift.err" || fleet_rc=$?

  if [ "$fleet_rc" -eq 0 ]; then
    fail_test "AC2" "expected non-zero exit when fleet allVersionMatch is false"
    return
  fi
  if ! grep -q "allVersionMatch" "${case_dir}/fdrift.err"; then
    fail_test "AC2" "fleet allVersionMatch drift error missing from stderr: $(cat "${case_dir}/fdrift.err")"
    return
  fi

  # Negative sub-check 2: footer ui-version mismatch fails closed.
  start_mock_server "$STAMPED_VERSION" "0.1.0.999.deadbeef0" 1 1 "${case_dir}/drift-ui.port"
  local drift_ui_port drift_ui_url
  drift_ui_port="$(tr -d '[:space:]' <"${case_dir}/drift-ui.port")"
  drift_ui_url="http://127.0.0.1:${drift_ui_port}"
  write_synthetic_report "${case_dir}/dev-green-ui" "dev" "$STAMPED_VERSION" "green" "$drift_ui_url"

  local drift_rc=0
  GVERIFY_MAKE_BIN="$stub_make_ok" bash "$GVERIFY_SCRIPT" \
    --local-base-url "$local_url" \
    --dev-base-url "$drift_ui_url" \
    --local-report-dir "${case_dir}/local" \
    --dev-report-dir "${case_dir}/dev-green-ui" \
    --out "${case_dir}/gates/G-VERIFY-drift.json" >"${case_dir}/drift.out" 2>"${case_dir}/drift.err" || drift_rc=$?

  if [ "$drift_rc" -eq 0 ]; then
    fail_test "AC2" "expected non-zero exit on footer ui-version mismatch"
    return
  fi
  if ! grep -q "ui-version" "${case_dir}/drift.err"; then
    fail_test "AC2" "footer ui-version drift error missing from stderr: $(cat "${case_dir}/drift.err")"
    return
  fi

  # Negative sub-check 3: empty DEV_BASE_URL fails closed BEFORE invoking 07_dev_verify.
  local stub_make_empty_dev="${case_dir}/stub-make-empty-dev.sh"
  local empty_dev_make_log="${case_dir}/make-empty-dev.log"
  make_stub_make "$stub_make_empty_dev" "$empty_dev_make_log" "$STAMPED_VERSION" "green" "green"

  local empty_dev_rc=0
  HUGO_BASE_URL="https://ambient-wrong.example.test" GVERIFY_MAKE_BIN="$stub_make_empty_dev" bash "$GVERIFY_SCRIPT" \
    --local-base-url "$local_url" \
    --dev-env "unconfigured-env" \
    --local-report-dir "${case_dir}/local" \
    --dev-report-dir "${case_dir}/dev-empty" \
    --out "${case_dir}/gates/G-VERIFY-empty-dev.json" >"${case_dir}/empty-dev.out" 2>"${case_dir}/empty-dev.err" || empty_dev_rc=$?

  if [ "$empty_dev_rc" -eq 0 ]; then
    fail_test "AC2" "expected non-zero exit when DEV_BASE_URL is empty"
    return
  fi
  if ! python3 - "${case_dir}/gates/G-VERIFY-empty-dev.json" "$empty_dev_make_log" <<'PY'; then
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
make_log = pathlib.Path(sys.argv[2]).read_text(encoding="utf-8")
assert doc["ok"] is False, doc
assert doc["cloud_verified"] is False, doc
assert "verify ENV=unconfigured-env" not in make_log, f"07_dev_verify must not run with empty DEV_BASE_URL:\n{make_log}"
assert "ambient-wrong.example.test" not in make_log, make_log
step_failures = [f for f in doc["failures"] if f.get("kind") == "step" and f.get("step") == "07_dev_verify"]
assert len(step_failures) == 1, doc["failures"]
assert "cloud base URL not configured" in step_failures[0]["detail"], step_failures[0]
PY
    fail_test "AC2" "empty DEV_BASE_URL refusal did not fail closed before 07_dev_verify"
    return
  fi

  # Negative sub-check 4: empty explicit LOCAL_BASE_URL fails closed BEFORE invoking 04_local_verify.
  local stub_make_empty_local="${case_dir}/stub-make-empty-local.sh"
  local empty_local_make_log="${case_dir}/make-empty-local.log"
  make_stub_make "$stub_make_empty_local" "$empty_local_make_log" "$STAMPED_VERSION" "green" "green"

  local empty_local_rc=0
  HUGO_BASE_URL="https://ambient-wrong.example.test" GVERIFY_MAKE_BIN="$stub_make_empty_local" bash "$GVERIFY_SCRIPT" \
    --local-only \
    --local-base-url "   " \
    --local-report-dir "${case_dir}/local" \
    --out "${case_dir}/gates/G-VERIFY-empty-local.json" >"${case_dir}/empty-local.out" 2>"${case_dir}/empty-local.err" || empty_local_rc=$?

  if [ "$empty_local_rc" -eq 0 ]; then
    fail_test "AC2" "expected non-zero exit when explicit LOCAL_BASE_URL is empty"
    return
  fi
  if ! python3 - "${case_dir}/gates/G-VERIFY-empty-local.json" "$empty_local_make_log" <<'PY'; then
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
make_log = pathlib.Path(sys.argv[2]).read_text(encoding="utf-8")
assert doc["ok"] is False, doc
assert "verify ENV=local" not in make_log, f"04_local_verify must not run with empty LOCAL_BASE_URL:\n{make_log}"
assert "ambient-wrong.example.test" not in make_log, make_log
step_failures = [f for f in doc["failures"] if f.get("kind") == "step" and f.get("step") == "04_local_verify"]
assert len(step_failures) == 1, doc["failures"]
assert "base URL not configured" in step_failures[0]["detail"], step_failures[0]
PY
    fail_test "AC2" "empty explicit LOCAL_BASE_URL refusal did not fail closed before 04_local_verify"
    return
  fi

  # Negative sub-check 5: report.json base_url mismatch against expected ingress fails closed.
  write_synthetic_report "${case_dir}/dev-wrong-url" "dev" "$STAMPED_VERSION" "green" "https://hugo.localtest.me"
  local url_mismatch_rc=0
  GVERIFY_MAKE_BIN="$stub_make_ok" bash "$GVERIFY_SCRIPT" \
    --local-base-url "$local_url" \
    --dev-base-url "$dev_url" \
    --local-report-dir "${case_dir}/local" \
    --dev-report-dir "${case_dir}/dev-wrong-url" \
    --out "${case_dir}/gates/G-VERIFY-url-mismatch.json" >"${case_dir}/url-mismatch.out" 2>"${case_dir}/url-mismatch.err" || url_mismatch_rc=$?

  if [ "$url_mismatch_rc" -eq 0 ]; then
    fail_test "AC2" "expected non-zero exit when dev report.json base_url mismatches --dev-base-url"
    return
  fi
  if ! python3 - "${case_dir}/gates/G-VERIFY-url-mismatch.json" "${case_dir}/url-mismatch.err" "$dev_url" <<'PY'; then
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
stderr_txt = pathlib.Path(sys.argv[2]).read_text(encoding="utf-8")
dev_url = sys.argv[3]
assert doc["ok"] is False, doc
assert doc["cloud_verified"] is False, doc
assert doc["environments"]["local"]["ok"] is True, doc["environments"]["local"]
assert doc["environments"]["dev"]["ok"] is False, doc["environments"]["dev"]
assert "base_url" in stderr_txt and "https://hugo.localtest.me" in stderr_txt and dev_url in stderr_txt, stderr_txt
PY
    fail_test "AC2" "inspect-report did not fail closed on report.json base_url mismatch"
    return
  fi

  # Negative sub-check 6: missing, null, empty, or whitespace report.json base_url fails closed.
  for variant in missing null empty whitespace; do
    local vdir="${case_dir}/dev-missing-url-${variant}"
    write_synthetic_report "$vdir" "dev" "$STAMPED_VERSION" "green" "$dev_url"
    python3 - "${vdir}/report.json" "$variant" <<'PY'
import json, pathlib, sys
p = pathlib.Path(sys.argv[1])
variant = sys.argv[2]
doc = json.loads(p.read_text(encoding="utf-8"))
if variant == "missing":
    doc.pop("base_url", None)
elif variant == "null":
    doc["base_url"] = None
elif variant == "empty":
    doc["base_url"] = ""
elif variant == "whitespace":
    doc["base_url"] = "   "
p.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
PY
    local miss_rc=0
    GVERIFY_MAKE_BIN="$stub_make_ok" bash "$GVERIFY_SCRIPT" \
      --local-base-url "$local_url" \
      --dev-base-url "$dev_url" \
      --local-report-dir "${case_dir}/local" \
      --dev-report-dir "$vdir" \
      --out "${case_dir}/gates/G-VERIFY-missing-url-${variant}.json" \
      >"${case_dir}/missing-url-${variant}.out" 2>"${case_dir}/missing-url-${variant}.err" || miss_rc=$?
    if [ "$miss_rc" -eq 0 ]; then
      fail_test "AC2" "expected non-zero exit when dev report.json base_url is ${variant}"
      return
    fi
    if ! python3 - "${case_dir}/gates/G-VERIFY-missing-url-${variant}.json" "${case_dir}/missing-url-${variant}.err" "$dev_url" <<'PY'; then
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
stderr_txt = pathlib.Path(sys.argv[2]).read_text(encoding="utf-8")
dev_url = sys.argv[3]
assert doc["ok"] is False, doc
assert doc["cloud_verified"] is False, doc
assert doc["environments"]["local"]["ok"] is True, doc["environments"]["local"]
assert doc["environments"]["dev"]["ok"] is False, doc["environments"]["dev"]
assert "missing required base_url" in stderr_txt and dev_url in stderr_txt, stderr_txt
PY
      fail_test "AC2" "inspect-report did not fail closed when report.json base_url is ${variant}"
      return
    fi
  done

  pass_test "AC2_gverify_cloud_only_clickable_failure_names_case_persona_env"
}

# AC-3: Verify: scripts/gates/gverify.sh exits 0 and verification/report.html shows
# every persona, screen, clickable and route (and fails closed if report.html omits them).
test_AC3_gverify_report_html_shows_every_persona_screen_clickable_route() {
  local case_dir="${TMP_ROOT}/ac3"
  mkdir -p "${case_dir}/local" "${case_dir}/dev" "${case_dir}/gates"

  start_mock_server "$STAMPED_VERSION" "$STAMPED_VERSION" 1 1 "${case_dir}/local.port"
  local local_port local_url
  local_port="$(tr -d '[:space:]' <"${case_dir}/local.port")"
  local_url="http://127.0.0.1:${local_port}"

  write_synthetic_report "${case_dir}/local" "local" "$STAMPED_VERSION" "green" "$local_url"
  local stub_make="${case_dir}/stub-make.sh"
  make_stub_make "$stub_make" "${case_dir}/make.log" "$STAMPED_VERSION" "green" "green"

  local ok_out="${case_dir}/gates/G-VERIFY.local.json"
  if ! GVERIFY_MAKE_BIN="$stub_make" bash "$GVERIFY_SCRIPT" \
    --local-only \
    --local-base-url "$local_url" \
    --local-report-dir "${case_dir}/local" \
    --out "$ok_out" >"${case_dir}/ok.out" 2>"${case_dir}/ok.err"; then
    fail_test "AC3" "local-only gate failed on full report.html: $(cat "${case_dir}/ok.err")"
    return
  fi

  if ! python3 - "$ok_out" <<'PY'; then
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert doc["ok"] is True, doc
assert doc["scope"] == "local-only", doc
assert doc["cloud_verified"] is False, doc
cov = doc["environments"]["local"]["report"]["coverage"]
assert cov["personas_expected"] == 11, cov
assert cov["personas_missing"] == [], cov
assert cov["screens_count"] >= 51, cov
assert cov["clickables_count"] >= 1, cov
assert cov["routes_count"] >= 1, cov
assert cov["html_verified"] is True, cov
PY
    fail_test "AC3" "coverage assertions on verification/report.html failed"
    return
  fi

  # Negative check: truncated report.html missing persona/screen/clickable/route entries fails closed.
  write_synthetic_report "${case_dir}/truncated" "local" "$STAMPED_VERSION" "truncated_html" "$local_url"
  local trunc_rc=0
  GVERIFY_MAKE_BIN="$stub_make" bash "$GVERIFY_SCRIPT" \
    --local-only \
    --local-base-url "$local_url" \
    --local-report-dir "${case_dir}/truncated" \
    --out "${case_dir}/gates/G-VERIFY.trunc.json" >"${case_dir}/trunc.out" 2>"${case_dir}/trunc.err" || trunc_rc=$?

  if [ "$trunc_rc" -eq 0 ]; then
    fail_test "AC3" "expected non-zero exit when verification/report.html omits rendered coverage"
    return
  fi

  pass_test "AC3_gverify_report_html_shows_every_persona_screen_clickable_route"
}

# AC-4 + NFR-1: Dry-run clean-checkout contract, AC coverage mapping, no vendor telemetry /
# hand-written role checks / hard-coded versions, and release cut gate schema compatibility.
test_AC4_gverify_dry_run_clean_checkout_and_nfr1() {
  local before_exists=0
  local before_sha=""
  if [ -f "${REPO_ROOT}/gates/G-VERIFY.json" ]; then
    before_exists=1
    before_sha="$(sha256sum "${REPO_ROOT}/gates/G-VERIFY.json" | awk '{print $1}')"
  fi

  if [ "${GVERIFY_IN_DRY_RUN:-0}" != "1" ]; then
    if ! bash "$GVERIFY_SCRIPT" --dry-run >/dev/null; then
      fail_test "AC4" "gverify.sh --dry-run exited non-zero"
      return
    fi
  fi

  if [ "$before_exists" -eq 0 ] && [ -f "${REPO_ROOT}/gates/G-VERIFY.json" ]; then
    fail_test "AC4" "--dry-run must not create gates/G-VERIFY.json"
    return
  fi
  if [ "$before_exists" -eq 1 ]; then
    local after_sha
    after_sha="$(sha256sum "${REPO_ROOT}/gates/G-VERIFY.json" | awk '{print $1}')"
    if [ "$before_sha" != "$after_sha" ]; then
      fail_test "AC4" "--dry-run mutated existing gates/G-VERIFY.json"
      return
    fi
  fi

  # Verify NFR-1 on scripts/gates/gverify.sh and scripts/gates/gverify/gate.py.
  if ! python3 - "$GVERIFY_SCRIPT" "$HELPER_PY" <<'PY'; then
import pathlib, re, sys

forbidden_patterns = [
    (r"\b(statsd|dd-trace|datadog|prometheus_client)\b", "vendor telemetry import"),
    (r"\bif\s+role\s*==", "hand-written role check"),
    (r"['\"]0\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}['\"]", "hard-coded 5-part version"),
]
for p_str in sys.argv[1:]:
    text = pathlib.Path(p_str).read_text(encoding="utf-8")
    for pat, label in forbidden_patterns:
        m = re.search(pat, text)
        assert m is None, f"{p_str}: forbidden {label}: {m.group(0)!r}"
PY
    fail_test "AC4" "NFR-1 static check failed"
    return
  fi

  # Verify ticket AC coverage maps all 4 G-VERIFY ACs.
  if ! python3 "${REPO_ROOT}/scripts/testplan/coverage.py" --ticket G-VERIFY >/dev/null; then
    fail_test "AC4" "scripts/testplan/coverage.py --ticket G-VERIFY failed"
    return
  fi

  # Verify scripts/release/cut.sh gate validator accepts our gates/G-VERIFY.json schema.
  local ac1_json="${TMP_ROOT}/ac1/gates/G-VERIFY.json"
  if [ -f "$ac1_json" ]; then
    if ! python3 - "$ac1_json" <<'PY'; then
import json, pathlib, sys
doc = json.loads(pathlib.Path(sys.argv[1]).read_text(encoding="utf-8"))
assert (doc.get("gate") or doc.get("id")) == "G-VERIFY"
assert doc.get("ok") is True
assert str(doc.get("status", "")).lower() in {"pass", "passed", "green", "ok"}
PY
      fail_test "AC4" "gates/G-VERIFY.json schema incompatible with scripts/release/cut.sh"
      return
    fi
  fi

  pass_test "AC4_gverify_dry_run_clean_checkout_and_nfr1"
}

test_AC1_gverify_both_reports_green_writes_5part_version
test_AC2_gverify_cloud_only_clickable_failure_names_case_persona_env
test_AC3_gverify_report_html_shows_every_persona_screen_clickable_route
test_AC4_gverify_dry_run_clean_checkout_and_nfr1

printf '[gverify-test] summary: %d passed, %d failed\n' "$PASSED" "$FAILURES"
[ "$FAILURES" -eq 0 ]
