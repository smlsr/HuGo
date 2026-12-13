#!/usr/bin/env bash
# Acceptance tests for INF-TF-EDGE:
#   - AC1: Edge Terraform module (global static IP, Cloud DNS zone/records, Certificate Manager
#          with deterministic hashed names decoupled from managed zone), Helm Gateway + HTTPRoutes
#          + GCPBackendPolicy, and scripts/ready.d/50-edge.sh report every cloud reachability row
#          green (both 401/101 post-feature and 501 G0-GATE planned responses with stamped
#          X-Hugo-Version, plus turnkey Terraform output/backend.hcl auto-discovery and ENV=local skip).
#   - AC2: When the Certificate Manager certificate is not yet ACTIVE (PROVISIONING / AUTHORIZING)
#          or TLS handshake is still propagating, 50-edge.sh fails with `certificate provisioning`
#          and an actionable retry hint; non-zero `gcloud` errors (PERMISSION_DENIED / NOT_FOUND)
#          fail explicitly with status="error" and redacted diagnostics instead of masking as PROVISIONING.
#   - AC3: Clean checkout passes `terraform fmt -check`, `terraform -chdir=deploy/terraform/envs/dev validate
#          && helm template deploy/helm/hugo >/dev/null`, `helm lint`, `terraform test`, and `tflint --recursive`.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${ROOT}/deploy/terraform"
HELM_DIR="${ROOT}/deploy/helm/hugo"
READY_SCRIPT="${ROOT}/scripts/ready.d/50-edge.sh"
MANIFEST="${ROOT}/scripts/secrets/manifest.yaml"

TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

export TF_PLUGIN_CACHE_DIR="${TMPDIR_BASE}/plugin-cache"
mkdir -p "$TF_PLUGIN_CACHE_DIR"

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} to contain: ${needle}"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} NOT to contain: ${needle}"
  fi
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    FAIL=$((FAIL + 1))
  fi
}

prepare_clean_checkout() {
  local dest="$1"
  mkdir -p "${dest}/deploy/helm" "${dest}/scripts/secrets"
  cp -R "$TF_DIR" "${dest}/deploy/terraform"
  cp -R "$HELM_DIR" "${dest}/deploy/helm/hugo"
  cp "$MANIFEST" "${dest}/scripts/secrets/manifest.yaml"
  cp "${ROOT}/.tflint.hcl" "${dest}/.tflint.hcl"
  find "${dest}/deploy/terraform" -type d -name '.terraform' -prune -exec rm -rf {} +
  find "${dest}/deploy/terraform/modules" -name '.terraform.lock.hcl' -delete
}

make_fake_gcloud() {
  local bin_dir="$1" state_value="$2" log_file="$3"
  mkdir -p "$bin_dir"
  touch "$log_file"
  cat > "${bin_dir}/gcloud" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "\$*" >> "${log_file}"
printf '%s\n' "${state_value}"
EOF
  chmod +x "${bin_dir}/gcloud"
}

make_failing_gcloud() {
  local bin_dir="$1" exit_code="$2" stderr_msg="$3" log_file="$4"
  mkdir -p "$bin_dir"
  touch "$log_file"
  cat > "${bin_dir}/gcloud" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "\$*" >> "${log_file}"
printf '%s\n' "${stderr_msg}" >&2
exit ${exit_code}
EOF
  chmod +x "${bin_dir}/gcloud"
}

start_mock_edge_server() {
  local port_file="$1" planned_code="$2" version_header="$3"
  python3 - "$port_file" "$planned_code" "$version_header" <<'PY' &
import http.server, json, socketserver, sys

port_file = sys.argv[1]
planned_code = int(sys.argv[2])
version_header = sys.argv[3]

class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass

    def _send(self, code, body, ctype="text/plain", extra=None):
        data = body.encode("utf-8") if isinstance(body, str) else body
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        if version_header:
            self.send_header("X-Hugo-Version", version_header)
        self.send_header("X-Hugo-Commit", "abcdef123")
        for k, v in (extra or {}).items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        if self.path == "/":
            self._send(200, '<!doctype html><html><body><span data-testid="ui-version">0.1.0</span></body></html>', "text/html")
        elif self.path == "/health":
            self._send(200, "<!doctype html><html><body>Health</body></html>", "text/html")
        elif self.path == "/healthz":
            self._send(200, json.dumps({"service": "hugo-web", "status": "ok"}), "application/json", {"Cache-Control": "no-store"})
        elif self.path == "/api/v1/healthz":
            self._send(200, json.dumps({"service": "hugo-cloud-api", "status": "ok"}), "application/json")
        elif self.path == "/api/v1/public/platform-status":
            self._send(200, json.dumps({"schemaVersion": 1, "cloud": {"status": "operational"}}), "application/json")
        elif self.path == "/api/v1/bots":
            self._send(planned_code, json.dumps({"code": "not_implemented" if planned_code == 501 else "unauthorized"}), "application/problem+json")
        elif self.path == "/scim/v2/Users":
            self._send(planned_code, json.dumps({"detail": "planned" if planned_code == 501 else "missing bearer token"}), "application/scim+json")
        elif self.path == "/api/v1/tunnel":
            self._send(planned_code, json.dumps({"code": "not_implemented" if planned_code == 501 else "unauthorized_device"}), "application/json")
        else:
            self._send(404, "not found")

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        if length:
            self.rfile.read(length)
        if self.path == "/otlp/v1/traces":
            self._send(200, "{}", "application/json")
        else:
            self._send(404, "not found")

httpd = socketserver.TCPServer(("127.0.0.1", 0), Handler)
with open(port_file, "w", encoding="utf-8") as fh:
    fh.write(str(httpd.server_address[1]))
httpd.serve_forever()
PY
  MOCK_PID=$!
  MOCK_PORT=""
  for _ in $(seq 1 50); do
    if [ -s "$port_file" ]; then
      MOCK_PORT="$(cat "$port_file")"
      break
    fi
    sleep 0.05
  done
  [ -n "$MOCK_PORT" ] || fail "mock edge HTTP server failed to start"
}

# AC-1: Terraform plan graph ordering (cert decoupled from managed zone), Helm Gateway/HTTPRoute/
# GCPBackendPolicy rendering, local ENV skip, full cloud reachability probes (401 + 501 G0-GATE
# with X-Hugo-Version validation), and turnkey Terraform output/backend.hcl auto-discovery.
test_AC1_edge_terraform_helm_routes_and_ready_probes() {
  local work="${TMPDIR_BASE}/ac1"
  prepare_clean_checkout "$work"

  # 1. Verify Terraform plan graph dependency ordering in envs/dev (acyclic, API-gated,
  #    cert depends on dns_authorization and is decoupled from static google_dns_managed_zone.env).
  python3 - "${work}/deploy/terraform/envs/dev/versions.tf" <<'PY'
import sys
p = sys.argv[1]
txt = open(p, encoding="utf-8").read().replace('backend "gcs" {}', 'backend "local" {}')
open(p, "w", encoding="utf-8").write(txt)
PY
  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false >/dev/null
  local dot_graph="${work}/plan.dot"
  terraform -chdir="${work}/deploy/terraform/envs/dev" graph -type=plan > "$dot_graph"

  python3 - "$dot_graph" <<'PY'
import re, sys
from collections import defaultdict, deque

dot = open(sys.argv[1], encoding="utf-8").read()
edges = defaultdict(set)
nodes = set()
for m in re.finditer(r'"([^"]+)"\s*->\s*"([^"]+)"', dot):
    edges[m.group(1)].add(m.group(2))
    nodes.add(m.group(1))
    nodes.add(m.group(2))

def reaches(start, goal):
    seen, q = {start}, deque([start])
    while q:
        cur = q.popleft()
        if cur == goal:
            return True
        for nxt in edges.get(cur, ()):
            if nxt not in seen:
                seen.add(nxt)
                q.append(nxt)
    return False

required = [
    ("[root] module.edge.data.google_compute_global_address.existing (expand)", "[root] module.foundation.google_project_service.required (expand)"),
    ("[root] module.edge.google_compute_global_address.edge (expand)", "[root] module.foundation.google_project_service.required (expand)"),
    ("[root] module.edge.google_dns_managed_zone.env (expand)", "[root] module.foundation.google_project_service.required (expand)"),
    ("[root] module.edge.google_certificate_manager_dns_authorization.hosts (expand)", "[root] module.foundation.google_project_service.required (expand)"),
    ("[root] module.edge.google_dns_record_set.hosts (expand)", "[root] module.edge.data.google_compute_global_address.existing (expand)"),
    ("[root] module.edge.google_dns_record_set.hosts (expand)", "[root] module.edge.google_compute_global_address.edge (expand)"),
    ("[root] module.edge.google_dns_record_set.hosts (expand)", "[root] module.edge.google_dns_managed_zone.env (expand)"),
    ("[root] module.edge.google_dns_record_set.cert_auth (expand)", "[root] module.edge.google_certificate_manager_dns_authorization.hosts (expand)"),
    ("[root] module.edge.google_dns_record_set.cert_auth (expand)", "[root] module.edge.google_dns_managed_zone.env (expand)"),
    ("[root] module.edge.google_certificate_manager_certificate.edge (expand)", "[root] module.edge.google_certificate_manager_dns_authorization.hosts (expand)"),
    ("[root] module.edge.google_certificate_manager_certificate_map_entry.hosts (expand)", "[root] module.edge.google_certificate_manager_certificate.edge (expand)"),
    ("[root] module.edge.google_certificate_manager_certificate_map_entry.hosts (expand)", "[root] module.edge.google_certificate_manager_certificate_map.edge (expand)"),
    ("[root] module.edge.google_compute_security_policy.edge (expand)", "[root] module.foundation.google_project_service.required (expand)"),
]

for src, dst in required:
    if src not in nodes:
        sys.exit(f"missing source node: {src}")
    if dst not in nodes:
        sys.exit(f"missing target node: {dst}")
    if not reaches(src, dst):
        sys.exit(f"missing required apply-order dependency: {src} -> {dst}")

# Ensure create_before_destroy on certificate does NOT propagate upstream into static managed zone.
cert_node = "[root] module.edge.google_certificate_manager_certificate.edge (expand)"
zone_node = "[root] module.edge.google_dns_managed_zone.env (expand)"
if reaches(cert_node, zone_node):
    sys.exit(f"forbidden dependency (propagates create_before_destroy to static zone): {cert_node} -> {zone_node}")
PY

  # 2. Render Helm chart and verify Gateway, HTTPRoutes, and GCPBackendPolicy semantics.
  local rendered rendered_client_ip rendered_split
  rendered="$(helm template hugo "${work}/deploy/helm/hugo")"
  rendered_client_ip="$(helm template hugo "${work}/deploy/helm/hugo" --set edge.services.hub.sessionAffinity.type=CLIENT_IP)"
  rendered_split="$(helm template hugo "${work}/deploy/helm/hugo" --set global.siteDomain=hugo.example.org \
    --set edge.hosts.api=api.hugo.example.org --set edge.hosts.otlp=otlp.hugo.example.org)"

  python3 - "$rendered" "$rendered_client_ip" "$rendered_split" <<'PY'
import sys, yaml

docs = [d for d in yaml.safe_load_all(sys.argv[1]) if d]
by_key = {(d["kind"], d["metadata"]["name"]): d for d in docs}

gw = by_key[("Gateway", "hugo-edge")]
assert gw["spec"]["gatewayClassName"] == "gke-l7-global-external-managed"
assert gw["metadata"]["annotations"]["networking.gke.io/addresses"] == "hugo-dev-edge-ip"
assert gw["metadata"]["annotations"]["networking.gke.io/certmap"] == "hugo-dev-cert-map"
assert gw["spec"]["addresses"][0] == {"type": "NamedAddress", "value": "hugo-dev-edge-ip"}
listener_ports = {l["name"]: l["port"] for l in gw["spec"]["listeners"]}
assert listener_ports == {"https": 443, "http": 80}, listener_ports

site = "hugoai.smldev.net"
redirect_rt = by_key[("HTTPRoute", "hugo-https-redirect")]
assert redirect_rt["spec"]["hostnames"] == [site], redirect_rt["spec"]["hostnames"]

web_rt = by_key[("HTTPRoute", "hugo-web-route")]
assert web_rt["spec"]["hostnames"] == [site]
web_paths = {m["path"]["value"] for r in web_rt["spec"]["rules"] for m in r["matches"]}
assert {"/", "/health", "/healthz"}.issubset(web_paths), web_paths

api_rt = by_key[("HTTPRoute", "hugo-api-route")]
assert api_rt["spec"]["hostnames"] == [site]
api_paths = {m["path"]["value"] for r in api_rt["spec"]["rules"] for m in r["matches"]}
assert {"/api/", "/scim/"}.issubset(api_paths), api_paths

# One host: the API route already serves /api/ on the site host, so no duplicate portal route.
assert ("HTTPRoute", "hugo-portal-api-route") not in by_key

hub_rt = by_key[("HTTPRoute", "hugo-hub-tunnel-route")]
assert hub_rt["spec"]["hostnames"] == [site]
hub_paths = {m["path"]["value"] for r in hub_rt["spec"]["rules"] for m in r["matches"]}
assert "/api/v1/tunnel" in hub_paths
assert hub_rt["spec"]["rules"][0]["backendRefs"][0]["name"] == "hugo-cloud-hub"

hub_pol = by_key[("GCPBackendPolicy", "hugo-cloud-hub-policy")]
assert hub_pol["spec"]["default"]["timeoutSec"] == 86400
assert hub_pol["spec"]["default"]["sessionAffinity"]["type"] == "GENERATED_COOKIE"
assert hub_pol["spec"]["default"]["sessionAffinity"]["cookieTtlSec"] == 86400
assert hub_pol["spec"]["targetRef"]["name"] == "hugo-cloud-hub"

otlp_rt = by_key[("HTTPRoute", "hugo-otlp-route")]
assert otlp_rt["metadata"]["namespace"] == "hugo-system"
assert otlp_rt["spec"]["hostnames"] == [site]
otlp_paths = {m["path"]["value"] for r in otlp_rt["spec"]["rules"] for m in r["matches"]}
assert {"/otlp/", "/v1/traces", "/v1/metrics", "/v1/logs"}.issubset(otlp_paths), otlp_paths
assert "/v1/" not in otlp_paths, "a shared host must not send /v1/* outside OTLP to the collector"

assert hub_pol["spec"]["default"]["securityPolicy"] == "hugo-dev-edge-armor"
for pol_name, pol_ns, svc in (
    ("hugo-web-armor-policy", "hugo", "hugo-web"),
    ("hugo-cloud-api-armor-policy", "hugo", "hugo-cloud-api"),
    ("hugo-otel-collector-armor-policy", "hugo-system", "hugo-otel-collector"),
):
    pol = by_key[("GCPBackendPolicy", pol_name)]
    assert pol["metadata"]["namespace"] == pol_ns, pol
    assert pol["spec"]["default"]["securityPolicy"] == "hugo-dev-edge-armor", pol
    assert pol["spec"]["targetRef"]["name"] == svc, pol
assert otlp_rt["spec"]["rules"][0]["backendRefs"][0] == {"name": "hugo-otel-collector", "port": 4318}

# Verify GKE HealthCheckPolicy (networking.gke.io/v1) for all 4 Gateway backend Services,
# including hugo-otel-collector in hugo-system probing healthshim port 8080 /healthz.
expected_health_checks = [
    ("hugo-web-healthcheck", "hugo", "hugo-web", 8080, "/healthz"),
    ("hugo-cloud-api-healthcheck", "hugo", "hugo-cloud-api", 8080, "/healthz"),
    ("hugo-cloud-hub-healthcheck", "hugo", "hugo-cloud-hub", 8080, "/healthz"),
    ("hugo-otel-collector-healthcheck", "hugo-system", "hugo-otel-collector", 8080, "/healthz"),
]
for hc_name, hc_ns, svc_name, hc_port, hc_path in expected_health_checks:
    hc = by_key[("HealthCheckPolicy", hc_name)]
    assert hc["apiVersion"] == "networking.gke.io/v1", hc
    assert hc["metadata"]["namespace"] == hc_ns, hc
    assert hc["spec"]["default"]["config"] == {
        "type": "HTTP",
        "httpHealthCheck": {"port": hc_port, "requestPath": hc_path},
    }, hc
    assert hc["spec"]["targetRef"] == {"group": "", "kind": "Service", "name": svc_name}, hc

# Verify CLIENT_IP session affinity omits cookieTtlSec.
docs_ip = [d for d in yaml.safe_load_all(sys.argv[2]) if d]
pol_ip = {(d["kind"], d["metadata"]["name"]): d for d in docs_ip}[("GCPBackendPolicy", "hugo-cloud-hub-policy")]
assert pol_ip["spec"]["default"]["sessionAffinity"] == {"type": "CLIENT_IP"}, pol_ip["spec"]["default"]["sessionAffinity"]

# Host overrides split the edge back into app/api/otlp hosts.
split = {(d["kind"], d["metadata"]["name"]): d for d in yaml.safe_load_all(sys.argv[3]) if d}
assert split[("HTTPRoute", "hugo-web-route")]["spec"]["hostnames"] == ["hugo.example.org"]
assert split[("HTTPRoute", "hugo-api-route")]["spec"]["hostnames"] == ["api.hugo.example.org"]
assert split[("HTTPRoute", "hugo-portal-api-route")]["spec"]["hostnames"] == ["hugo.example.org"]
assert sorted(split[("HTTPRoute", "hugo-https-redirect")]["spec"]["hostnames"]) == ["api.hugo.example.org", "hugo.example.org", "otlp.hugo.example.org"]
split_otlp = {m["path"]["value"] for r in split[("HTTPRoute", "hugo-otlp-route")]["spec"]["rules"] for m in r["matches"]}
assert "/v1/" in split_otlp, split_otlp
PY

  # 3. Local ENV=local skips cleanly with exit 0.
  local local_out
  local_out="$(env -u EDGE_BASE_DOMAIN -u EDGE_APP_URL -u EDGE_API_URL -u EDGE_OTLP_URL -u EDGE_TF_OUTPUTS_JSON ENV=local bash "$READY_SCRIPT")"
  python3 - "$local_out" <<'PY'
import json, sys
rows = [json.loads(line) for line in sys.argv[1].strip().splitlines() if line.strip()]
assert len(rows) == 1 and rows[0]["id"] == "edge" and rows[0]["ok"] is True and rows[0]["status"] == "skipped", rows
PY

  # 4a. Run 50-edge.sh in ENV=dev against a mock HTTP edge server returning 401 on protected routes.
  start_mock_edge_server "${work}/port_401.txt" 401 "0.1.0.99.abcdef123"
  local srv401_pid="$MOCK_PID" srv401_port="$MOCK_PORT"
  trap 'kill "$srv401_pid" 2>/dev/null || true' RETURN

  local fake_bin="${work}/bin" gcloud_log="${work}/gcloud.log"
  make_fake_gcloud "$fake_bin" "ACTIVE" "$gcloud_log"

  local ready_out
  ready_out="$(PATH="${fake_bin}:$PATH" \
    ENV=dev \
    PROJECT=demo-hugo-proj \
    EXPECTED_VERSION="0.1.0.99.abcdef123" \
    EDGE_APP_URL="http://127.0.0.1:${srv401_port}" \
    EDGE_API_URL="http://127.0.0.1:${srv401_port}" \
    EDGE_OTLP_URL="http://127.0.0.1:${srv401_port}" \
    bash "$READY_SCRIPT")"

  assert_contains "$(cat "$gcloud_log")" "certificate-manager certificates describe hugo-dev-edge-cert --location=global --format=value(managed.state) --project demo-hugo-proj" "gcloud cert describe invocation"

  python3 - "$ready_out" <<'PY'
import json, sys
rows = [json.loads(line) for line in sys.argv[1].strip().splitlines() if line.strip()]
by_id = {r["id"]: r for r in rows}
expected = {"edge-tls", "web", "web-health-page", "web-healthz", "portal-public-status", "api-healthz", "api-planned", "scim", "tunnel", "otlp"}
assert set(by_id.keys()) == expected, f"unexpected check ids: {set(by_id.keys())}"
for cid in expected:
    assert by_id[cid]["ok"] is True, f"check {cid} failed: {by_id[cid]}"
assert "0.1.0.99.abcdef123" in by_id["web"]["detail"]
assert "0.1.0.99.abcdef123" in by_id["api-healthz"]["detail"]
PY

  kill "$srv401_pid" 2>/dev/null || true
  wait "$srv401_pid" 2>/dev/null || true
  trap - RETURN

  # 4b. G0-GATE planned routes returning HTTP 501 WITH stamped X-Hugo-Version MUST pass!
  start_mock_edge_server "${work}/port_501.txt" 501 "0.1.0.100.deadbeef1"
  local srv501_pid="$MOCK_PID" srv501_port="$MOCK_PORT"
  trap 'kill "$srv501_pid" 2>/dev/null || true' RETURN

  local out_501
  out_501="$(PATH="${fake_bin}:$PATH" \
    ENV=dev \
    PROJECT=demo-hugo-proj \
    EXPECTED_VERSION="0.1.0.100.deadbeef1" \
    EDGE_APP_URL="http://127.0.0.1:${srv501_port}" \
    EDGE_API_URL="http://127.0.0.1:${srv501_port}" \
    EDGE_OTLP_URL="http://127.0.0.1:${srv501_port}" \
    bash "$READY_SCRIPT")"

  python3 - "$out_501" <<'PY'
import json, sys
rows = [json.loads(line) for line in sys.argv[1].strip().splitlines() if line.strip()]
by_id = {r["id"]: r for r in rows}
for cid in ("api-planned", "scim", "tunnel"):
    assert by_id[cid]["ok"] is True and by_id[cid]["status"] == "501", by_id[cid]
    assert "0.1.0.100.deadbeef1" in by_id[cid]["detail"], by_id[cid]
PY

  # 4c. HTTP 501 with mismatched EXPECTED_VERSION MUST fail!
  local out_501_bad="" rc_501_bad=0
  set +e
  out_501_bad="$(PATH="${fake_bin}:$PATH" \
    ENV=dev \
    PROJECT=demo-hugo-proj \
    EXPECTED_VERSION="9.9.9.9.mismatch" \
    EDGE_APP_URL="http://127.0.0.1:${srv501_port}" \
    EDGE_API_URL="http://127.0.0.1:${srv501_port}" \
    EDGE_OTLP_URL="http://127.0.0.1:${srv501_port}" \
    bash "$READY_SCRIPT" 2>&1)"
  rc_501_bad=$?
  set -e
  [ "$rc_501_bad" -ne 0 ] || fail "expected 50-edge.sh to fail when X-Hugo-Version mismatches EXPECTED_VERSION"
  assert_contains "$out_501_bad" '"id":"api-planned","ok":false' "501 version mismatch check"

  kill "$srv501_pid" 2>/dev/null || true
  wait "$srv501_pid" 2>/dev/null || true
  trap - RETURN

  # 4d. HTTP 501 WITHOUT X-Hugo-Version header MUST fail!
  start_mock_edge_server "${work}/port_501_nover.txt" 501 ""
  local srv_nover_pid="$MOCK_PID" srv_nover_port="$MOCK_PORT"
  trap 'kill "$srv_nover_pid" 2>/dev/null || true' RETURN

  local out_nover="" rc_nover=0
  set +e
  out_nover="$(PATH="${fake_bin}:$PATH" \
    ENV=dev \
    PROJECT=demo-hugo-proj \
    EDGE_APP_URL="http://127.0.0.1:${srv_nover_port}" \
    EDGE_API_URL="http://127.0.0.1:${srv_nover_port}" \
    EDGE_OTLP_URL="http://127.0.0.1:${srv_nover_port}" \
    bash "$READY_SCRIPT" 2>&1)"
  rc_nover=$?
  set -e
  [ "$rc_nover" -ne 0 ] || fail "expected 50-edge.sh to fail when X-Hugo-Version is missing on 501"
  assert_contains "$out_nover" '"id":"api-planned","ok":false' "501 missing X-Hugo-Version check"
  assert_contains "$out_nover" '"id":"scim","ok":false' "scim missing X-Hugo-Version check"
  assert_contains "$out_nover" '"id":"tunnel","ok":false' "tunnel missing X-Hugo-Version check"

  kill "$srv_nover_pid" 2>/dev/null || true
  wait "$srv_nover_pid" 2>/dev/null || true
  trap - RETURN

  # 5. Turnkey zero-env auto-discovery from deploy/terraform/envs/dev (backend.hcl + terraform output -json).
  local tf_envs="${work}/tf_envs"
  mkdir -p "${tf_envs}/dev"
  cat > "${tf_envs}/dev/backend.hcl" <<'EOF'
bucket                      = "auto-proj-123-hugo-tfstate"
prefix                      = "env/dev"
impersonate_service_account = "hugo-installer@auto-proj-123.iam.gserviceaccount.com"
EOF

  local auto_bin="${work}/auto_bin" auto_gcloud_log="${work}/auto_gcloud.log" auto_tf_log="${work}/auto_tf.log"
  make_fake_gcloud "$auto_bin" "PROVISIONING" "$auto_gcloud_log"
  cat > "${auto_bin}/terraform" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf 'SA=%s ARGS=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >> "${auto_tf_log}"
cat <<'JSON'
{
  "project_id": {"value": "auto-proj-123"},
  "edge_domain": {"value": "dev.auto.example.com"},
  "edge_hosts": {"value": {"app": "app.dev.auto.example.com", "api": "api.dev.auto.example.com", "otlp": "otlp.dev.auto.example.com"}},
  "edge_certificate_name": {"value": "hugo-dev-edge-cert-a1b2c3d4"}
}
JSON
EOF
  chmod +x "${auto_bin}/terraform"

  local auto_out="" auto_rc=0
  set +e
  auto_out="$(env -u PROJECT -u PROJECT_ID -u GOOGLE_CLOUD_PROJECT -u CLOUDSDK_CORE_PROJECT \
    -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    -u EDGE_BASE_DOMAIN -u EDGE_APP_URL -u EDGE_API_URL -u EDGE_OTLP_URL -u EDGE_CERT_NAME -u EDGE_CERT_STATE \
    PATH="${auto_bin}:$PATH" \
    ENV=dev \
    TF_ENVS_DIR="$tf_envs" \
    TERRAFORM_BIN="${auto_bin}/terraform" \
    bash "$READY_SCRIPT" 2>&1)"
  auto_rc=$?
  set -e
  [ "$auto_rc" -ne 0 ] || fail "expected auto-discovery test with PROVISIONING cert to exit non-zero"
  assert_contains "$(cat "$auto_tf_log")" "SA=hugo-installer@auto-proj-123.iam.gserviceaccount.com ARGS=-chdir=${tf_envs}/dev output -json" "terraform output impersonation"
  assert_contains "$(cat "$auto_gcloud_log")" "certificate-manager certificates describe hugo-dev-edge-cert-a1b2c3d4 --location=global --format=value(managed.state) --project auto-proj-123 --impersonate-service-account=hugo-installer@auto-proj-123.iam.gserviceaccount.com" "gcloud impersonation + hashed cert name"
  assert_contains "$auto_out" "hugo-dev-edge-cert-a1b2c3d4" "auto-discovered cert name in output"

  # 6. Verify `--tf-outputs <file>` auto-discovers hosts/cert name without EDGE_BASE_DOMAIN.
  local tf_json="${work}/tf_outputs.json"
  cat > "$tf_json" <<'EOF'
{
  "project_id": {"value": "file-proj-456"},
  "edge_domain": {"value": "dev.file.example.com"},
  "edge_hosts": {"value": {"app": "app.dev.file.example.com", "api": "api.dev.file.example.com", "otlp": "otlp.dev.file.example.com"}},
  "edge_certificate_name": {"value": "hugo-dev-edge-cert-beef1234"}
}
EOF
  local file_bin="${work}/file_bin" file_gcloud_log="${work}/file_gcloud.log"
  make_fake_gcloud "$file_bin" "PROVISIONING" "$file_gcloud_log"
  local file_out="" file_rc=0
  set +e
  file_out="$(env -u PROJECT -u PROJECT_ID -u GOOGLE_CLOUD_PROJECT -u EDGE_BASE_DOMAIN -u EDGE_CERT_NAME -u EDGE_CERT_STATE \
    PATH="${file_bin}:$PATH" ENV=dev bash "$READY_SCRIPT" --tf-outputs "$tf_json" 2>&1)"
  file_rc=$?
  set -e
  [ "$file_rc" -ne 0 ] || fail "expected --tf-outputs PROVISIONING test to fail"
  assert_contains "$(cat "$file_gcloud_log")" "hugo-dev-edge-cert-beef1234 --location=global --format=value(managed.state) --project file-proj-456" "--tf-outputs gcloud args"
}

# AC-2: When the certificate is not yet active (PROVISIONING / AUTHORIZING / TLS handshake
# still propagating), ready fails with `certificate provisioning` and the retry hint;
# when `gcloud` itself exits non-zero (PERMISSION_DENIED / NOT_FOUND), ready fails
# explicitly with status="error" and redacted diagnostics instead of masking as PROVISIONING.
test_AC2_inactive_certificate_and_gcloud_error_reporting() {
  local work="${TMPDIR_BASE}/ac2"
  mkdir -p "$work"

  # Case 1: Certificate Manager reports PROVISIONING -> fails immediately without running curl.
  local bin1="${work}/bin1" log1="${work}/gcloud1.log"
  make_fake_gcloud "$bin1" "PROVISIONING" "$log1"

  local out1="" rc1=0
  set +e
  out1="$(PATH="${bin1}:$PATH" ENV=dev PROJECT=demo-hugo-proj EDGE_BASE_DOMAIN=dev.hugo.example.com bash "$READY_SCRIPT" 2>&1)"
  rc1=$?
  set -e
  [ "$rc1" -ne 0 ] || fail "expected 50-edge.sh to fail when certificate state is PROVISIONING"

  python3 - "$out1" <<'PY'
import json, sys
rows = [json.loads(line) for line in sys.argv[1].strip().splitlines() if line.strip()]
assert len(rows) == 1, rows
r = rows[0]
assert r["id"] == "edge-tls" and r["ok"] is False and r["status"] == "PROVISIONING", r
assert "certificate provisioning" in r["detail"], r
assert "gcloud certificate-manager certificates describe hugo-dev-edge-cert" in r["fix"], r
assert "make ready ENV=dev" in r["fix"], r
PY

  # Case 2: Certificate Manager reports AUTHORIZING -> fails with `certificate provisioning` + retry hint.
  local bin2="${work}/bin2" log2="${work}/gcloud2.log"
  make_fake_gcloud "$bin2" "AUTHORIZING" "$log2"

  local out2="" rc2=0
  set +e
  out2="$(PATH="${bin2}:$PATH" ENV=dev PROJECT=demo-hugo-proj EDGE_BASE_DOMAIN=dev.hugo.example.com bash "$READY_SCRIPT" 2>&1)"
  rc2=$?
  set -e
  [ "$rc2" -ne 0 ] || fail "expected 50-edge.sh to fail when certificate state is AUTHORIZING"
  assert_contains "$out2" "certificate provisioning" "AC2 AUTHORIZING detail"
  assert_contains "$out2" "retry 'make ready ENV=dev'" "AC2 AUTHORIZING retry hint"

  # Case 3: gcloud exits non-zero (PERMISSION_DENIED with email & bearer token in stderr) ->
  # MUST fail with status="error", NEVER mask as PROVISIONING, and MUST redact email & token!
  local bin_perm="${work}/bin_perm" log_perm="${work}/gcloud_perm.log"
  make_failing_gcloud "$bin_perm" 1 "ERROR: (gcloud.certificate-manager.certificates.describe) PERMISSION_DENIED: caller admin@acme.test with Bearer ya29.secret_token_123 lacks certificatemanager.certs.get" "$log_perm"

  local out_perm="" rc_perm=0
  set +e
  out_perm="$(PATH="${bin_perm}:$PATH" ENV=dev PROJECT=demo-hugo-proj EDGE_BASE_DOMAIN=dev.hugo.example.com bash "$READY_SCRIPT" 2>&1)"
  rc_perm=$?
  set -e
  [ "$rc_perm" -ne 0 ] || fail "expected 50-edge.sh to fail on gcloud PERMISSION_DENIED"
  assert_not_contains "$out_perm" "certificate provisioning" "PERMISSION_DENIED must not be masked as provisioning"
  assert_not_contains "$out_perm" "admin@acme.test" "email must be redacted from gcloud error"
  assert_not_contains "$out_perm" "ya29.secret_token_123" "bearer token must be redacted from gcloud error"
  python3 - "$out_perm" <<'PY'
import json, sys
rows = [json.loads(line) for line in sys.argv[1].strip().splitlines() if line.strip()]
assert len(rows) == 1, rows
r = rows[0]
assert r["id"] == "edge-tls" and r["ok"] is False and r["status"] == "error", r
assert "PERMISSION_DENIED" in r["detail"], r
assert "[REDACTED_EMAIL]" in r["detail"], r
assert "Bearer [REDACTED]" in r["detail"], r
PY

  # Case 4: gcloud exits non-zero (NOT_FOUND) -> MUST fail with status="error", NOT PROVISIONING.
  local bin_nf="${work}/bin_nf" log_nf="${work}/gcloud_nf.log"
  make_failing_gcloud "$bin_nf" 1 "ERROR: (gcloud.certificate-manager.certificates.describe) NOT_FOUND: Resource 'projects/demo-hugo-proj/locations/global/certificates/hugo-dev-edge-cert' was not found" "$log_nf"

  local out_nf="" rc_nf=0
  set +e
  out_nf="$(PATH="${bin_nf}:$PATH" ENV=dev PROJECT=demo-hugo-proj EDGE_BASE_DOMAIN=dev.hugo.example.com bash "$READY_SCRIPT" 2>&1)"
  rc_nf=$?
  set -e
  [ "$rc_nf" -ne 0 ] || fail "expected 50-edge.sh to fail on gcloud NOT_FOUND"
  assert_not_contains "$out_nf" "certificate provisioning" "NOT_FOUND must not be masked as provisioning"
  assert_contains "$out_nf" '"status":"error"' "NOT_FOUND status"
  assert_contains "$out_nf" "NOT_FOUND" "NOT_FOUND detail"

  # Case 5: Edge LB TLS handshake still failing (plain TCP port answering non-TLS to https://)
  # -> curl TLS exit code is translated into `certificate provisioning` + retry hint.
  local port_file="${work}/tls_port.txt"
  python3 - "$port_file" <<'PY' &
import socket, sys
s = socket.socket()
s.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
s.bind(("127.0.0.1", 0))
s.listen(16)
with open(sys.argv[1], "w", encoding="utf-8") as fh:
    fh.write(str(s.getsockname()[1]))
for _ in range(16):
    conn, _ = s.accept()
    conn.sendall(b"HTTP/1.1 400 Bad Request\r\n\r\n")
    conn.close()
PY
  local tcp_pid=$!
  trap 'kill "$tcp_pid" 2>/dev/null || true' RETURN

  local tls_port=""
  for _ in $(seq 1 50); do
    if [ -s "$port_file" ]; then
      tls_port="$(cat "$port_file")"
      break
    fi
    sleep 0.05
  done
  [ -n "$tls_port" ] || fail "plain TCP listener failed to start"

  local out3="" rc3=0
  set +e
  out3="$(ENV=dev PROJECT=demo-hugo-proj EDGE_CERT_STATE=ACTIVE EDGE_TIMEOUT_SEC=2 \
    EDGE_APP_URL="https://127.0.0.1:${tls_port}" \
    EDGE_API_URL="https://127.0.0.1:${tls_port}" \
    EDGE_OTLP_URL="https://127.0.0.1:${tls_port}" \
    bash "$READY_SCRIPT" 2>&1)"
  rc3=$?
  set -e
  [ "$rc3" -ne 0 ] || fail "expected 50-edge.sh to fail when TLS handshake fails"
  assert_contains "$out3" "certificate provisioning" "AC2 TLS fallback detail"
  assert_contains "$out3" "make ready ENV=dev" "AC2 TLS fallback retry hint"

  kill "$tcp_pid" 2>/dev/null || true
  wait "$tcp_pid" 2>/dev/null || true
  trap - RETURN
}

# AC-3: From a clean checkout, `terraform fmt -check`, `terraform -chdir=deploy/terraform/envs/dev validate
# && helm template deploy/helm/hugo >/dev/null`, `helm lint`, `terraform test`, and `tflint --recursive` exit 0.
test_AC3_clean_checkout_terraform_validate_helm_template_tflint_and_tests() {
  local work="${TMPDIR_BASE}/ac3"
  prepare_clean_checkout "$work"

  terraform fmt -check -recursive "${work}/deploy/terraform"
  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" validate >/dev/null
  helm lint "${work}/deploy/helm/hugo" >/dev/null
  helm template "${work}/deploy/helm/hugo" >/dev/null

  terraform -chdir="${work}/deploy/terraform/modules/edge" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/edge" test >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" test >/dev/null

  (cd "$work" && tflint --recursive)
}

run_test test_AC1_edge_terraform_helm_routes_and_ready_probes
run_test test_AC2_inactive_certificate_and_gcloud_error_reporting
run_test test_AC3_clean_checkout_terraform_validate_helm_template_tflint_and_tests

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
