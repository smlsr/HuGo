#!/usr/bin/env bash
# Acceptance tests for INF-TF-VERTEX:
#   - AC1: vertex_models.sh lists publisher models per region, enables only managed proprietary
#          serverless Google models (excluding open-weight/deployment-only entries), checks/accepts
#          partner models via project-level modelGardenEula:check/:accept, bifrost_render.sh renders
#          deterministic Bifrost v2.9.0 Vertex config (ADC, valid top-level CEL variables, meta/
#          MaaS publisher prefixes + aliases, weights, fallbacks), and 60-vertex.sh probes chat
#          families via /v1/chat/completions (max_tokens=1), embeddings via /v1/embeddings, and
#          non-chat media families (imagen, veo, chirp) via /v1/models (NEVER /v1/chat/completions).
#   - AC2: Partner models whose terms need one-time acceptance are recorded `needs_terms` with the
#          exact GCP Console Model Garden URL and the install continues (exit 0).
#   - AC3: When Bifrost's service account lacks roles/aiplatform.user, 60-vertex.sh fails the
#          `vertex` row explicitly naming `roles/aiplatform.user` (without leaking secrets/emails).
#   - AC4: Clean checkout passes terraform fmt -check, validate, terraform test (modules/vertex +
#          envs/dev, including separate quota_project_id targeting), tflint --recursive, and graph
#          dependency verification with zero static keys.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
VERTEX_SCRIPT="${ROOT}/scripts/cloud/vertex_models.sh"
RENDER_SCRIPT="${ROOT}/scripts/cloud/bifrost_render.sh"
READY_SCRIPT="${ROOT}/scripts/ready.d/60-vertex.sh"
TEMPLATE_FILE="${ROOT}/deploy/bifrost/config.tmpl.json"
TF_DIR="${ROOT}/deploy/terraform"

TMPDIR_BASE="$(mktemp -d)"
MOCK_PIDS=()

cleanup() {
  for pid in "${MOCK_PIDS[@]:-}"; do
    if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
  done
  rm -rf "$TMPDIR_BASE"
}
trap cleanup EXIT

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

assert_eq() {
  local got="$1" want="$2" label="${3:-value}"
  if [ "$got" != "$want" ]; then
    fail "expected ${label}='${want}', got '${got}'"
  fi
}

# Start a local Python mock HTTP server supporting real Vertex Model Garden v1beta1
# (including project-level modelGardenEula:check/:accept) + Bifrost v2.9.0 endpoints.
start_mock_server() {
  local mode="$1" port_file="$2" req_log="$3" expected_vk="${4:-vk-test-secret-value}" expected_token="${5:-ya29.mock-secret-token}"
  python3 - "$mode" "$port_file" "$req_log" "$expected_vk" "$expected_token" <<'PY' &
import http.server
import json
import socketserver
import sys
import urllib.parse

mode, port_file, req_log, expected_vk, expected_token = sys.argv[1:6]


def log_req(entry):
    with open(req_log, "a", encoding="utf-8") as fh:
        fh.write(json.dumps(entry) + "\n")


class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass

    def _send_json(self, code, payload):
        raw = json.dumps(payload).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        parsed = urllib.parse.urlparse(self.path)
        qs = urllib.parse.parse_qs(parsed.query)

        # Bifrost GET /v1/models catalog endpoint (used for non-chat media families).
        if parsed.path == "/v1/models":
            vk = self.headers.get("x-bf-vk", "")
            log_req({
                "method": "GET",
                "path": parsed.path,
                "has_expected_vk": vk == expected_vk,
            })
            if vk != expected_vk:
                self._send_json(401, {"error": {"type": "virtual_key_required", "message": "invalid virtual key"}})
                return
            if mode == "ac3_missing_role":
                self._send_json(403, {
                    "error": {
                        "code": 403,
                        "status": "PERMISSION_DENIED",
                        "message": "Caller lacks roles/aiplatform.user on Vertex Model Garden.",
                    }
                })
                return
            self._send_json(200, {
                "object": "list",
                "data": [
                    {"id": "vertex/gemini-2.5-flash", "object": "model"},
                    {"id": "vertex/gemini-2.5-pro", "object": "model"},
                    {"id": "vertex/text-embedding-005", "object": "model"},
                    {"id": "vertex/imagen-4.0-generate-001", "object": "model"},
                    {"id": "vertex/veo-3.0-generate-001", "object": "model"},
                    {"id": "vertex/chirp-3-hd", "object": "model"},
                    {"id": "vertex/meta/llama-3.3-70b-instruct-maas", "object": "model"},
                    {"id": "vertex/mistral-large-2411", "object": "model"},
                ],
            })
            return

        region = self.headers.get("X-Hugo-Vertex-Region", "us-central1")
        quota_proj = self.headers.get("x-goog-user-project", "")
        auth = self.headers.get("Authorization", "")
        log_req({
            "method": "GET",
            "path": parsed.path,
            "query": qs,
            "region": region,
            "quota_project": quota_proj,
            "has_expected_auth": auth == f"Bearer {expected_token}",
        })

        if auth != f"Bearer {expected_token}":
            self._send_json(401, {"error": {"code": 401, "status": "UNAUTHENTICATED", "message": "missing token"}})
            return

        if parsed.path == "/v1beta1/publishers/google/models":
            if qs.get("pageToken", [""])[0] == "page-2":
                self._send_json(200, {
                    "publisherModels": [
                        {"name": "publishers/google/models/text-embedding-005", "openSourceCategory": "PROPRIETARY"},
                        {"name": "publishers/google/models/imagen-4.0-generate-001", "openSourceCategory": "PROPRIETARY"},
                        {"name": "publishers/google/models/veo-3.0-generate-001", "openSourceCategory": "PROPRIETARY"},
                        {"name": "publishers/google/models/chirp-3-hd"},
                        # Open-weight / deployment-only Google models (MUST NOT become serverless enabled):
                        {"name": "publishers/google/models/gemma3", "openSourceCategory": "GOOGLE_OWNED_OSS_WITH_GOOGLE_CHECKPOINT"},
                        {"name": "publishers/google/models/codegemma"},
                        {"name": "publishers/google/models/paligemma"},
                        {"name": "publishers/google/models/shieldgemma"},
                        {"name": "publishers/google/models/medgemma"},
                        {"name": "publishers/google/models/txgemma"},
                        {"name": "publishers/google/models/t5-flan"},
                        {"name": "publishers/google/models/bert-base"},
                        # Deprecated / retired Google models:
                        {"name": "publishers/google/models/gemini-1.0-pro"},
                        {"name": "publishers/google/models/gemini-2.0-deprecated", "launchStage": "DEPRECATED"},
                    ]
                })
                return
            if region == "us-east5":
                self._send_json(200, {
                    "publisherModels": [
                        {"name": "publishers/google/models/gemini-2.5-flash", "openSourceCategory": "PROPRIETARY"},
                        {"name": "publishers/google/models/gemma3", "openSourceCategory": "GOOGLE_OWNED_OSS_WITH_GOOGLE_CHECKPOINT"},
                    ]
                })
                return
            self._send_json(200, {
                "publisherModels": [
                    {"name": "publishers/google/models/gemini-2.5-pro", "openSourceCategory": "PROPRIETARY"},
                    {"name": "publishers/google/models/gemini-2.5-flash", "openSourceCategory": "PROPRIETARY"},
                ],
                "nextPageToken": "page-2",
            })
            return

        if parsed.path == "/v1beta1/publishers/anthropic/models":
            self._send_json(200, {
                "publisherModels": [
                    {"name": "publishers/anthropic/models/claude-sonnet-4-5"},
                ]
            })
            return

        if parsed.path == "/v1beta1/publishers/meta/models":
            if region == "us-east5":
                self._send_json(200, {"publisherModels": []})
                return
            self._send_json(200, {
                "publisherModels": [
                    {"name": "publishers/meta/models/llama-3.3-70b-instruct-maas"},
                    # Self-deploy open-weight Meta entry without -maas suffix (not serverless):
                    {"name": "publishers/meta/models/llama3"},
                ]
            })
            return

        if parsed.path == "/v1beta1/publishers/mistralai/models":
            if region == "us-east5":
                self._send_json(200, {"publisherModels": []})
                return
            self._send_json(200, {
                "publisherModels": [
                    {"name": "publishers/mistralai/models/mistral-large-2411"},
                    {"name": "publishers/mistralai/models/mistral-regional-only"},
                ]
            })
            return

        self._send_json(404, {"error": {"code": 404, "status": "NOT_FOUND"}})

    def do_POST(self):
        parsed = urllib.parse.urlparse(self.path)
        length = int(self.headers.get("Content-Length", "0") or "0")
        raw_body = self.rfile.read(length).decode("utf-8", errors="replace") if length else "{}"
        try:
            body = json.loads(raw_body)
        except Exception:
            body = {}

        # Real GCP project-level Model Garden EULA check & accept endpoints:
        #   POST /v1beta1/projects/{project}/modelGardenEula:check
        #   POST /v1beta1/projects/{project}/modelGardenEula:accept
        if parsed.path.endswith("/modelGardenEula:check") or parsed.path.endswith("/modelGardenEula:accept"):
            region = self.headers.get("X-Hugo-Vertex-Region", "")
            quota_proj = self.headers.get("x-goog-user-project", "")
            auth = self.headers.get("Authorization", "")
            pub_model = str(body.get("publisherModel") or "")
            log_req({
                "method": "POST",
                "path": parsed.path,
                "publisherModel": pub_model,
                "region": region,
                "quota_project": quota_proj,
                "has_expected_auth": auth == f"Bearer {expected_token}",
            })
            if auth != f"Bearer {expected_token}":
                self._send_json(401, {"error": {"code": 401, "status": "UNAUTHENTICATED"}})
                return

            is_check = parsed.path.endswith(":check")
            if pub_model == "publishers/mistralai/models/mistral-large-2411":
                # Already acknowledged on :check (so :accept should not even be needed).
                self._send_json(200, {
                    "projectNumber": "123456789012",
                    "publisherModel": pub_model,
                    "publisherModelEulaAcked": True,
                })
                return

            if pub_model == "publishers/anthropic/models/claude-sonnet-4-5":
                if is_check:
                    # Proto3 omits false booleans on wire.
                    self._send_json(200, {
                        "projectNumber": "123456789012",
                        "publisherModel": pub_model,
                    })
                    return
                self._send_json(412, {
                    "error": {
                        "code": 412,
                        "status": "FAILED_PRECONDITION",
                        "message": "One-time terms acceptance is required in Model Garden Console before enabling this partner model.",
                    }
                })
                return

            if pub_model == "publishers/meta/models/llama-3.3-70b-instruct-maas":
                if is_check:
                    self._send_json(200, {
                        "projectNumber": "123456789012",
                        "publisherModel": pub_model,
                        "publisherModelEulaAcked": False,
                    })
                    return
                if mode == "ac2_strict_terms":
                    self._send_json(403, {
                        "error": {
                            "code": 403,
                            "status": "PERMISSION_DENIED",
                            "message": "Model Garden license agreement must be accepted in Google Cloud Console.",
                        }
                    })
                    return
                self._send_json(200, {
                    "projectNumber": "123456789012",
                    "publisherModel": pub_model,
                    "publisherModelEulaAcked": True,
                })
                return

            if pub_model == "publishers/mistralai/models/mistral-regional-only":
                self._send_json(404, {
                    "error": {
                        "code": 404,
                        "status": "NOT_FOUND",
                        "message": "Model not available in this region.",
                    }
                })
                return

            self._send_json(404, {"error": {"code": 404, "status": "NOT_FOUND"}})
            return

        # Record any accidental call to the non-existent regional :acceptEula route so tests fail loudly.
        if parsed.path.endswith(":acceptEula"):
            log_req({"method": "POST", "path": parsed.path, "forbidden_legacy_route": True})
            self._send_json(404, {"error": {"code": 404, "status": "NOT_FOUND", "message": "non-existent regional acceptEula route"}})
            return

        # Bifrost inference endpoints (/v1/chat/completions and /v1/embeddings)
        if parsed.path in ("/v1/chat/completions", "/v1/embeddings"):
            vk = self.headers.get("x-bf-vk", "")
            model_name = str(body.get("model") or "")
            log_req({
                "method": "POST",
                "path": parsed.path,
                "model": model_name,
                "max_tokens": body.get("max_tokens"),
                "has_expected_vk": vk == expected_vk,
            })
            if vk != expected_vk:
                self._send_json(401, {"error": {"type": "virtual_key_required", "message": "invalid virtual key"}})
                return
            if mode == "ac3_missing_role":
                self._send_json(403, {
                    "error": {
                        "code": 403,
                        "status": "PERMISSION_DENIED",
                        "message": "Permission 'aiplatform.endpoints.predict' denied on resource (or it may not exist). Caller lacks roles/aiplatform.user.",
                    }
                })
                return
            # Reject non-chat media models sent to /v1/chat/completions (mirrors real Vertex AI failure).
            if parsed.path == "/v1/chat/completions" and any(k in model_name.lower() for k in ("imagen", "veo", "chirp")):
                self._send_json(400, {
                    "error": {
                        "code": 400,
                        "status": "INVALID_ARGUMENT",
                        "message": f"Non-chat media model '{model_name}' does not support /v1/chat/completions.",
                    }
                })
                return
            # Reject Meta MaaS models missing the required `meta/` publisher prefix (mirrors real Vertex AI OpenAI endpoint).
            if parsed.path == "/v1/chat/completions" and "llama" in model_name.lower() and not model_name.startswith("vertex/meta/"):
                self._send_json(400, {
                    "error": {
                        "code": 400,
                        "status": "INVALID_ARGUMENT",
                        "message": f"Vertex OpenAI MaaS endpoint requires 'meta/' publisher prefix; got '{model_name}'.",
                    }
                })
                return
            if parsed.path == "/v1/embeddings":
                self._send_json(200, {"object": "list", "data": [{"embedding": [0.1, 0.2]}], "model": model_name})
                return
            self._send_json(200, {
                "id": "chatcmpl-vertex-ready",
                "model": model_name,
                "choices": [{"index": 0, "message": {"role": "assistant", "content": "ok"}, "finish_reason": "length"}],
                "usage": {"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
            })
            return

        self._send_json(404, {"error": {"code": 404, "message": "not found"}})


class ReusableTCPServer(socketserver.TCPServer):
    allow_reuse_address = True


srv = ReusableTCPServer(("127.0.0.1", 0), Handler)
port = srv.server_address[1]
with open(port_file, "w", encoding="utf-8") as fh:
    fh.write(str(port))
srv.serve_forever()
PY
  local pid=$!
  MOCK_PIDS+=("$pid")
  for _ in $(seq 1 50); do
    if [ -s "$port_file" ]; then
      return 0
    fi
    sleep 0.05
  done
  fail "mock server failed to start"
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

# AC-1: Discovery lists every publisher model per region, enables only managed proprietary
# serverless Google models (excluding open-weight/deployment-only entries), checks/accepts partner
# models via project-level modelGardenEula:check/:accept, renders deterministic Bifrost v2.9.0
# Vertex config (ADC, valid top-level CEL variables, meta/ prefixes + aliases, weights, fallbacks),
# and passes modality-aware probes per enabled family through Bifrost (chat -> /v1/chat/completions,
# embedding -> /v1/embeddings, imagen/veo/chirp -> /v1/models, NEVER /v1/chat/completions).
test_AC1_vertex_models_discovery_bifrost_render_and_family_probes() {
  local work="${TMPDIR_BASE}/ac1"
  mkdir -p "${work}/bin" "${work}/envs/dev"
  local port_file="${work}/port" req_log="${work}/requests.jsonl" gcloud_log="${work}/gcloud.log"
  local models_json="${work}/vertex-models.json"
  local rendered_a="${work}/bifrost-a.json" rendered_b="${work}/bifrost-b.json"
  local report_json="${work}/ready-report.json"
  local secret_token="ya29.super-secret-installer-token"
  local secret_vk="vk-super-secret-dev-key"

  start_mock_server "ac1_happy" "$port_file" "$req_log" "$secret_vk" "$secret_token"
  local port
  port="$(cat "$port_file")"

  # Fake gcloud returning installer access token to verify impersonation & zero token logging.
  cat > "${work}/bin/gcloud" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf 'ARGS=%s\n' "\$*" >> "${gcloud_log}"
if [ "\${1:-}" = "auth" ] && [ "\${2:-}" = "print-access-token" ]; then
  printf '%s\n' "${secret_token}"
  exit 0
fi
exit 98
EOF
  chmod +x "${work}/bin/gcloud"

  # 1. Verify make/cloud/vertex.mk does not pollute global Make variables.
  local probe_mk="${work}/probe.mk"
  cat > "$probe_mk" <<'EOF'
.PHONY: probe-vertex-origins
probe-vertex-origins:
	@echo "ENV=$(origin ENV) PROJECT=$(origin PROJECT) REGION=$(origin REGION) VERTEX_REGIONS=$(origin VERTEX_REGIONS) VERTEX_MODELS_OUT=$(origin VERTEX_MODELS_OUT) BIFROST_CONFIG_OUT=$(origin BIFROST_CONFIG_OUT)"
EOF
  local origins
  origins="$(env -u ENV -u PROJECT -u REGION -u VERTEX_REGIONS -u VERTEX_MODELS_OUT -u BIFROST_CONFIG_OUT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    make -C "$ROOT" --no-print-directory -f Makefile -f "$probe_mk" probe-vertex-origins)"
  assert_eq "$origins" \
    "ENV=undefined PROJECT=undefined REGION=undefined VERTEX_REGIONS=undefined VERTEX_MODELS_OUT=undefined BIFROST_CONFIG_OUT=undefined" \
    "global Make variable origins"

  # 2. Run make vertex ENV=dev via backend.hcl using fake gcloud + local mock API.
  cat > "${work}/envs/dev/backend.hcl" <<'EOF'
bucket                      = "demo-hugo-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@demo-hugo-proj.iam.gserviceaccount.com"
EOF

  local vertex_out
  vertex_out="$(env -u VERTEX_ACCESS_TOKEN -u PROJECT -u REGION -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${work}/bin:$PATH" \
    VERTEX_USE_GCLOUD=1 \
    VERTEX_API_BASE="http://127.0.0.1:${port}" \
    VERTEX_REGIONS="us-central1,us-east5" \
    VERTEX_QUOTA_PROJECT_ID="demo-hugo-quota" \
    VERTEX_MODELS_OUT="$models_json" \
    BIFROST_CONFIG_OUT="$rendered_a" \
    TF_ENVS_DIR="${work}/envs" \
    SOURCE_DATE_EPOCH="1765411200" \
    make -C "$ROOT" --no-print-directory vertex ENV=dev 2>&1)"

  assert_not_contains "$vertex_out" "$secret_token" "vertex stdout/stderr (neverLog)"
  assert_contains "$(cat "$gcloud_log")" "--impersonate-service-account=hugo-installer@demo-hugo-proj.iam.gserviceaccount.com" "gcloud impersonation"

  # Verify vertex-models.json contents, project-level EULA endpoints, and open-weight exclusion.
  python3 - "$models_json" "$req_log" <<'PY'
import json, sys

doc = json.load(open(sys.argv[1], encoding="utf-8"))
assert doc["project_id"] == "demo-hugo-proj", doc
assert doc["quota_project_id"] == "demo-hugo-quota", doc
assert doc["regions"] == ["us-central1", "us-east5"], doc

by_key = {(m["publisher"], m["model"], m["region"]): m for m in doc["models"]}

# All managed proprietary serverless Google models (including paginated media/embedding) are enabled.
for k in [
    ("google", "gemini-2.5-pro", "us-central1"),
    ("google", "gemini-2.5-flash", "us-central1"),
    ("google", "gemini-2.5-flash", "us-east5"),
    ("google", "text-embedding-005", "us-central1"),
    ("google", "imagen-4.0-generate-001", "us-central1"),
    ("google", "veo-3.0-generate-001", "us-central1"),
    ("google", "chirp-3-hd", "us-central1"),
]:
    assert k in by_key, f"missing Google serverless model {k}"
    assert by_key[k]["status"] == "enabled", by_key[k]

# Open-weight / deployment-only Google models & deprecated/retired models MUST NOT be serverless enabled.
for open_weight_model in [
    "gemma3",
    "codegemma",
    "paligemma",
    "shieldgemma",
    "medgemma",
    "txgemma",
    "t5-flan",
    "bert-base",
    "gemini-1.0-pro",
    "gemini-2.0-deprecated",
]:
    k = ("google", open_weight_model, "us-central1")
    assert k in by_key, f"expected open-weight/deprecated model {k} to be recorded"
    assert by_key[k]["status"] == "unavailable", f"open-weight/deprecated model must be unavailable: {by_key[k]}"
assert by_key[("google", "gemma3", "us-east5")]["status"] == "unavailable"

# Self-deploy Meta model without -maas suffix is unavailable; MaaS partner models check/accept EULA.
assert by_key[("meta", "llama3", "us-central1")]["status"] == "unavailable"
assert by_key[("meta", "llama-3.3-70b-instruct-maas", "us-central1")]["status"] == "enabled"
assert by_key[("mistralai", "mistral-large-2411", "us-central1")]["status"] == "enabled"
assert by_key[("mistralai", "mistral-regional-only", "us-central1")]["status"] == "unavailable"
assert by_key[("anthropic", "claude-sonnet-4-5", "us-central1")]["status"] == "needs_terms"
assert by_key[("anthropic", "claude-sonnet-4-5", "us-central1")]["console_url"] == (
    "https://console.cloud.google.com/vertex-ai/publishers/anthropic/model-garden/claude-sonnet-4-5?project=demo-hugo-proj"
)

reqs = [json.loads(line) for line in open(sys.argv[2], encoding="utf-8") if line.strip()]
# Verify ZERO calls to non-existent regional :acceptEula route.
assert not any(r.get("forbidden_legacy_route") or str(r.get("path", "")).endswith(":acceptEula") for r in reqs), (
    f"unexpected call to non-existent regional :acceptEula route: {reqs}"
)
# Verify project-level modelGardenEula:check and :accept were called with proper publisherModel payloads.
check_reqs = [r for r in reqs if r["path"] == "/v1beta1/projects/demo-hugo-proj/modelGardenEula:check"]
accept_reqs = [r for r in reqs if r["path"] == "/v1beta1/projects/demo-hugo-proj/modelGardenEula:accept"]
assert len(check_reqs) >= 4, check_reqs
assert {r["publisherModel"] for r in check_reqs} >= {
    "publishers/anthropic/models/claude-sonnet-4-5",
    "publishers/meta/models/llama-3.3-70b-instruct-maas",
    "publishers/mistralai/models/mistral-large-2411",
    "publishers/mistralai/models/mistral-regional-only",
}
# mistral-large-2411 was already acked on :check -> should NOT invoke :accept.
assert "publishers/mistralai/models/mistral-large-2411" not in {r["publisherModel"] for r in accept_reqs}, accept_reqs
assert "publishers/meta/models/llama-3.3-70b-instruct-maas" in {r["publisherModel"] for r in accept_reqs}, accept_reqs
assert "publishers/anthropic/models/claude-sonnet-4-5" in {r["publisherModel"] for r in accept_reqs}, accept_reqs
# Project-level EULA check is cached across regions (claude-sonnet-4-5 listed in both us-central1 and us-east5).
assert sum(1 for r in check_reqs if r["publisherModel"] == "publishers/anthropic/models/claude-sonnet-4-5") == 1

get_reqs = [r for r in reqs if r["method"] == "GET"]
assert len(get_reqs) > 0
assert all(r["quota_project"] == "demo-hugo-quota" for r in get_reqs), "x-goog-user-project header missing"
assert all(r["has_expected_auth"] for r in get_reqs), "Bearer auth header missing"
PY

  # 3. Verify bifrost_render.sh determinism, valid Bifrost v2.9.0 CEL expressions, and meta/ prefixing.
  bash "$RENDER_SCRIPT" --template "$TEMPLATE_FILE" --models "$models_json" --output "$rendered_b" >/dev/null
  cmp -s "$rendered_a" "$rendered_b" || fail "bifrost_render.sh output is not deterministic"

  python3 - "$rendered_a" <<'PY'
import json, re, sys

cfg = json.load(open(sys.argv[1], encoding="utf-8"))
assert cfg["client"]["allow_direct_keys"] is False
assert cfg["client"]["enforce_auth_on_inference"] is True
assert cfg["governance"]["is_vk_mandatory"] is True
assert cfg["auth_config"]["is_enabled"] is True
assert cfg["auth_config"]["admin_password"] == "env.BIFROST_ADMIN_KEY"
assert cfg["auth_config"]["disable_auth_on_inference"] is True

keys = cfg["providers"]["vertex"]["keys"]
assert [k["name"] for k in keys] == ["vertex-us-central1", "vertex-us-east5"], keys
assert keys[0]["weight"] == 1.0 and keys[1]["weight"] == 0.5
for k in keys:
    assert k["value"] == ""
    assert "auth_credentials" not in k["vertex_key_config"]
    assert k["vertex_key_config"]["project_id"] == "demo-hugo-proj"

# Enabled managed serverless models present; Meta MaaS carries required `meta/` publisher prefix + alias.
primary_models = set(keys[0]["models"])
assert {
    "gemini-2.5-pro",
    "gemini-2.5-flash",
    "text-embedding-005",
    "imagen-4.0-generate-001",
    "veo-3.0-generate-001",
    "chirp-3-hd",
    "meta/llama-3.3-70b-instruct-maas",
    "mistral-large-2411",
} == primary_models, primary_models
assert keys[0].get("aliases") == {
    "hugo/router-fast": "gemini-2.5-flash",
    "llama-3.3-70b-instruct-maas": "meta/llama-3.3-70b-instruct-maas",
    "router-fast": "gemini-2.5-flash",
}, keys[0]
assert keys[1].get("aliases") == {
    "hugo/router-fast": "gemini-2.5-flash",
    "router-fast": "gemini-2.5-flash",
}, keys[1]

# Open-weight Google models, needs_terms, unavailable, and bare unprefixed Meta IDs excluded from `models`.
for excluded in [
    "gemma3",
    "codegemma",
    "paligemma",
    "shieldgemma",
    "medgemma",
    "txgemma",
    "t5-flan",
    "bert-base",
    "gemini-1.0-pro",
    "gemini-2.0-deprecated",
    "claude-sonnet-4-5",
    "mistral-regional-only",
    "llama3",
    "meta/llama3",
    "llama-3.3-70b-instruct-maas",
]:
    assert excluded not in primary_models, f"unexpected model in primary key models: {excluded}"
assert keys[1]["models"] == ["gemini-2.5-flash"], keys[1]

# Validate EVERY routing rule CEL expression against Bifrost v2.9.0's CEL environment
# (top-level `provider` and `model` string vars; NEVER field selection on double var `request`).
bare_cel_re = re.compile(r'^provider == "vertex" && model == "([^"\\]+)"$')
alias_cel_re = re.compile(r'^provider == "vertex" && \(model == "([^"\\]+)" \|\| model == "([^"\\]+)"\)$')

rules = {r["id"]: r for r in cfg["governance"]["routing_rules"]}
assert len(rules) == len(primary_models) + 1, rules
assert "hugo-router-fast" in rules, rules
for rule_id, rule in rules.items():
    cel = rule["cel_expression"]
    assert "request." not in cel, f"invalid CEL field selection on double var `request` in {rule_id}: {cel}"
    if rule_id == "hugo-router-fast":
        assert cel == 'model == "hugo/router-fast" || model == "router-fast"', cel
    else:
        assert bare_cel_re.match(cel) or alias_cel_re.match(cel), f"invalid Bifrost v2.9.0 CEL in {rule_id}: {cel}"
    assert sum(t["weight"] for t in rule["targets"]) == 1.0, rule

router_rule = rules["hugo-router-fast"]
assert router_rule["targets"] == [{
    "provider": "vertex",
    "model": "gemini-2.5-flash",
    "provider_key_name": "vertex-us-central1",
    "weight": 1.0,
}], router_rule
assert {"provider": "vertex", "model": "gemini-2.5-flash", "provider_key_name": "vertex-us-east5"} in router_rule["fallbacks"]
assert "vertex/gemini-2.5-pro" in router_rule["fallbacks"]

flash_rule = rules["vertex-route-gemini-2-5-flash"]
assert flash_rule["cel_expression"] == 'provider == "vertex" && model == "gemini-2.5-flash"'
assert {"provider": "vertex", "model": "gemini-2.5-flash", "provider_key_name": "vertex-us-east5"} in flash_rule["fallbacks"]
assert "vertex/gemini-2.5-pro" in flash_rule["fallbacks"]

llama_rule = rules["vertex-route-meta-llama-3-3-70b-instruct-maas"]
assert llama_rule["targets"][0]["model"] == "meta/llama-3.3-70b-instruct-maas"
assert llama_rule["cel_expression"] == (
    'provider == "vertex" && (model == "meta/llama-3.3-70b-instruct-maas" || model == "llama-3.3-70b-instruct-maas")'
)
assert "vertex/gemini-2.5-flash" in llama_rule["fallbacks"]

# Non-chat media rules must NOT fall back to chat models.
for media_rule_id in (
    "vertex-route-imagen-4-0-generate-001",
    "vertex-route-veo-3-0-generate-001",
    "vertex-route-chirp-3-hd",
):
    assert "vertex/gemini-2.5-flash" not in rules[media_rule_id]["fallbacks"], rules[media_rule_id]
PY

  # 4. Verify 60-vertex.sh skips cleanly in ENV=local.
  local local_ready
  local_ready="$(ENV=local VERTEX_READY_FORCE=0 bash "$READY_SCRIPT")"
  python3 - "$local_ready" <<'PY'
import json, sys
row = json.loads(sys.argv[1])
assert row["id"] == "vertex" and row["ok"] is True and row["status"] == "skipped", row
PY

  # 5. Run 60-vertex.sh in ENV=dev against local mock Bifrost with enabled chat, embedding,
  #    and non-chat media families (imagen, veo, chirp); verify modality-aware probing + meta/ prefix.
  : > "$req_log"
  local dev_ready
  dev_ready="$(ENV=dev VERTEX_MODELS_FILE="$models_json" INFERENCE_BIFROST_URL="http://127.0.0.1:${port}" \
    INFERENCE_VK_HEADER="x-bf-vk" BIFROST_VK="$secret_vk" VERTEX_READY_REPORT="$report_json" \
    bash "$READY_SCRIPT")"
  assert_not_contains "$dev_ready" "$secret_vk" "60-vertex.sh stdout (neverLog)"
  assert_not_contains "$(cat "$report_json")" "$secret_vk" "60-vertex.sh report (neverLog)"

  python3 - "$dev_ready" "$report_json" "$req_log" <<'PY'
import json, sys

row = json.loads(sys.argv[1])
assert row["id"] == "vertex" and row["ok"] is True and row["status"] == "200", row

report = json.load(open(sys.argv[2], encoding="utf-8"))
families = {f["family"]: f for f in report["families"]}
assert set(families.keys()) == {"chirp", "embedding", "gemini", "imagen", "llama", "mistral", "veo"}, families
assert all(f["ok"] is True for f in families.values()), families

# Modality dispatch assertions:
for chat_fam in ("gemini", "llama", "mistral"):
    assert families[chat_fam]["endpoint"] == "/v1/chat/completions", families[chat_fam]
    assert families[chat_fam]["probe_type"] == "chat", families[chat_fam]
assert families["llama"]["model"] == "vertex/meta/llama-3.3-70b-instruct-maas", families["llama"]

assert families["embedding"]["endpoint"] == "/v1/embeddings", families["embedding"]
assert families["embedding"]["probe_type"] == "embedding", families["embedding"]

for media_fam in ("imagen", "veo", "chirp"):
    assert families[media_fam]["endpoint"] == "/v1/models", families[media_fam]
    assert families[media_fam]["probe_type"] == "models_catalog", families[media_fam]

reqs = [json.loads(line) for line in open(sys.argv[3], encoding="utf-8") if line.strip()]
chat_reqs = [r for r in reqs if r["path"] == "/v1/chat/completions"]
emb_reqs = [r for r in reqs if r["path"] == "/v1/embeddings"]
models_reqs = [r for r in reqs if r["path"] == "/v1/models"]

assert len(chat_reqs) == 3, chat_reqs
assert {r["model"] for r in chat_reqs} == {
    "vertex/gemini-2.5-flash",
    "vertex/meta/llama-3.3-70b-instruct-maas",
    "vertex/mistral-large-2411",
}, chat_reqs
assert all(r["max_tokens"] == 1 and r["has_expected_vk"] for r in chat_reqs), chat_reqs
# NEVER send /v1/chat/completions to non-chat media families!
assert not any(
    any(media in str(r.get("model") or "").lower() for media in ("imagen", "veo", "chirp"))
    for r in chat_reqs
), chat_reqs
assert len(emb_reqs) == 1 and emb_reqs[0]["has_expected_vk"], emb_reqs
assert len(models_reqs) == 1 and models_reqs[0]["has_expected_vk"], models_reqs
PY
}

# AC-2: Given partner models whose terms need one-time acceptance that the API refuses,
# vertex_models.sh records status="needs_terms" with the exact console URL and exits 0.
test_AC2_partner_needs_terms_records_console_url_and_continues() {
  local work="${TMPDIR_BASE}/ac2"
  mkdir -p "$work"
  local port_file="${work}/port" req_log="${work}/requests.jsonl"
  local models_json="${work}/vertex-models.json" rendered="${work}/bifrost.json"
  local token="ya29.ac2-token"

  start_mock_server "ac2_strict_terms" "$port_file" "$req_log" "vk-ac2" "$token"
  local port
  port="$(cat "$port_file")"

  local out
  out="$(VERTEX_ACCESS_TOKEN="$token" bash "$VERTEX_SCRIPT" \
    --project demo-hugo-proj \
    --regions us-central1 \
    --publishers google,anthropic,meta,mistralai \
    --api-base "http://127.0.0.1:${port}" \
    --output "$models_json" 2>&1)"

  assert_not_contains "$out" "$token" "vertex_models.sh output (neverLog)"
  assert_contains "$out" "needs_terms anthropic/claude-sonnet-4-5" "needs_terms notice"
  assert_contains "$out" "https://console.cloud.google.com/vertex-ai/publishers/anthropic/model-garden/claude-sonnet-4-5?project=demo-hugo-proj" "exact Anthropic console URL"

  python3 - "$models_json" "$req_log" <<'PY'
import json, sys

doc = json.load(open(sys.argv[1], encoding="utf-8"))
by_key = {(m["publisher"], m["model"]): m for m in doc["models"]}

# Anthropic (412 FAILED_PRECONDITION) and Meta (403 terms) both recorded as needs_terms with exact console_url.
anth = by_key[("anthropic", "claude-sonnet-4-5")]
assert anth["status"] == "needs_terms", anth
assert anth["console_url"] == "https://console.cloud.google.com/vertex-ai/publishers/anthropic/model-garden/claude-sonnet-4-5?project=demo-hugo-proj"

meta = by_key[("meta", "llama-3.3-70b-instruct-maas")]
assert meta["status"] == "needs_terms", meta
assert meta["console_url"] == "https://console.cloud.google.com/vertex-ai/publishers/meta/model-garden/llama-3.3-70b-instruct-maas?project=demo-hugo-proj"

# Unavailable & open-weight models recorded as unavailable.
assert by_key[("mistralai", "mistral-regional-only")]["status"] == "unavailable"
assert by_key[("google", "gemma3")]["status"] == "unavailable"
assert by_key[("meta", "llama3")]["status"] == "unavailable"

# Managed serverless Google models + already-acked Mistral remain enabled and install continues cleanly.
assert by_key[("google", "gemini-2.5-pro")]["status"] == "enabled"
assert by_key[("google", "gemini-2.5-flash")]["status"] == "enabled"
assert by_key[("mistralai", "mistral-large-2411")]["status"] == "enabled"
assert doc["summary"]["needs_terms"] == 2, doc["summary"]
assert doc["summary"]["enabled"] == 7, doc["summary"]

reqs = [json.loads(line) for line in open(sys.argv[2], encoding="utf-8") if line.strip()]
assert not any(r.get("forbidden_legacy_route") or str(r.get("path", "")).endswith(":acceptEula") for r in reqs)
PY

  # Render succeeds with enabled models and excludes all needs_terms & open-weight models.
  bash "$RENDER_SCRIPT" --template "$TEMPLATE_FILE" --models "$models_json" --output "$rendered" >/dev/null
  python3 - "$rendered" <<'PY'
import json, sys
cfg = json.load(open(sys.argv[1], encoding="utf-8"))
models = cfg["providers"]["vertex"]["keys"][0]["models"]
assert "gemini-2.5-pro" in models and "gemini-2.5-flash" in models
assert "claude-sonnet-4-5" not in models
assert "llama-3.3-70b-instruct-maas" not in models
assert "meta/llama-3.3-70b-instruct-maas" not in models
assert "mistral-regional-only" not in models
assert "gemma3" not in models
PY
}

# AC-3: Given Bifrost's service account lacks roles/aiplatform.user, when ready runs,
# then the vertex row fails explicitly naming roles/aiplatform.user (and never logs secrets/emails).
test_AC3_ready_fails_naming_missing_aiplatform_user_role() {
  local work="${TMPDIR_BASE}/ac3"
  mkdir -p "$work"
  local port_file="${work}/port" req_log="${work}/requests.jsonl"
  local models_json="${work}/vertex-models.json"
  local secret_vk="vk-ac3-secret-do-not-log"

  cat > "$models_json" <<'EOF'
{
  "project_id": "demo-hugo-proj",
  "regions": ["us-central1"],
  "models": [
    {
      "model": "gemini-2.5-flash",
      "publisher": "google",
      "family": "gemini",
      "region": "us-central1",
      "status": "enabled"
    },
    {
      "model": "imagen-4.0-generate-001",
      "publisher": "google",
      "family": "imagen",
      "region": "us-central1",
      "status": "enabled"
    }
  ]
}
EOF

  start_mock_server "ac3_missing_role" "$port_file" "$req_log" "$secret_vk" "ya29.unused"
  local port
  port="$(cat "$port_file")"

  local out="" rc=0
  set +e
  out="$(ENV=dev VERTEX_MODELS_FILE="$models_json" INFERENCE_BIFROST_URL="http://127.0.0.1:${port}" \
    INFERENCE_VK_HEADER="x-bf-vk" BIFROST_VK="$secret_vk" \
    bash "$READY_SCRIPT" 2>&1)"
  rc=$?
  set -e

  [ "$rc" -ne 0 ] || fail "expected 60-vertex.sh to exit non-zero when roles/aiplatform.user is missing"
  assert_not_contains "$out" "$secret_vk" "60-vertex.sh failure output (neverLog)"

  python3 - "$out" <<'PY'
import json, sys
row = json.loads(sys.argv[1])
assert row["id"] == "vertex", row
assert row["ok"] is False, row
assert row["status"] == "403", row
assert "roles/aiplatform.user" in row["detail"], f"detail must name roles/aiplatform.user: {row}"
assert "roles/aiplatform.user" in row["fix"], f"fix must name roles/aiplatform.user: {row}"
PY

  # Also verify 401 unauthorized VK fails cleanly without leaking the virtual key.
  local bad_vk="vk-wrong-secret-never-log"
  rc=0
  set +e
  out="$(ENV=dev VERTEX_MODELS_FILE="$models_json" INFERENCE_BIFROST_URL="http://127.0.0.1:${port}" \
    INFERENCE_VK_HEADER="x-bf-vk" BIFROST_VK="$bad_vk" \
    bash "$READY_SCRIPT" 2>&1)"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected 60-vertex.sh to fail on 401 virtual key"
  assert_not_contains "$out" "$bad_vk" "60-vertex.sh 401 output (neverLog)"
}

# AC-4: Clean checkout passes terraform fmt -check, init -backend=false, validate,
# terraform test across modules/vertex and envs/dev, tflint --recursive, graph ordering,
# and forbids static service account keys.
test_AC4_terraform_vertex_validate_fmt_tflint_and_tests() {
  local work="${TMPDIR_BASE}/ac4"
  mkdir -p "${work}/deploy" "${work}/scripts/secrets"
  cp -R "$TF_DIR" "${work}/deploy/terraform"
  cp "${ROOT}/scripts/secrets/manifest.yaml" "${work}/scripts/secrets/manifest.yaml"
  cp "${ROOT}/.tflint.hcl" "${work}/.tflint.hcl"

  find "${work}/deploy/terraform" -type d -name '.terraform' -prune -exec rm -rf {} +
  find "${work}/deploy/terraform/modules" -name '.terraform.lock.hcl' -delete

  # No static service account keys anywhere under deploy/terraform/modules/vertex.
  if grep -rn --include='*.tf' 'google_service_account_key' "${TF_DIR}/modules/vertex" >/dev/null 2>&1; then
    fail "static google_service_account_key resource is forbidden"
  fi

  terraform fmt -check -recursive "${work}/deploy/terraform"

  terraform -chdir="${work}/deploy/terraform/modules/vertex" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/vertex" validate >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/vertex" test >/dev/null

  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" validate >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" test >/dev/null

  (cd "$work" && tflint --recursive)

  # Verify envs/dev plan graph wires module.vertex cleanly after module.gke and module.foundation
  # without duplicating roles/aiplatform.user on the same project.
  python3 - "${work}/deploy/terraform/envs/dev/versions.tf" <<'PY'
import sys
p = sys.argv[1]
txt = open(p, encoding="utf-8").read().replace('backend "gcs" {}', 'backend "local" {}')
open(p, "w", encoding="utf-8").write(txt)
PY
  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false >/dev/null
  local dev_dot="${work}/plan.dot"
  terraform -chdir="${work}/deploy/terraform/envs/dev" graph -type=plan > "$dev_dot"
  python3 - "$dev_dot" <<'PY'
import re, sys
from collections import defaultdict, deque

dot = open(sys.argv[1], encoding="utf-8").read()
edges = defaultdict(set)
for m in re.finditer(r'"([^"]+)"\s*->\s*"([^"]+)"', dot):
    edges[m.group(1)].add(m.group(2))

src = "[root] module.vertex.google_project_iam_member.bifrost_service_usage_consumer (expand)"
goals = [
    "[root] module.gke.google_service_account.workloads (expand)",
    "[root] module.foundation.google_project_service.required (expand)",
]

def reaches(start, goal):
    seen = {start}
    q = deque([start])
    while q:
        cur = q.popleft()
        if cur == goal:
            return True
        for nxt in edges.get(cur, ()):
            if nxt not in seen:
                seen.add(nxt)
                q.append(nxt)
    return False

for g in goals:
    if not reaches(src, g):
        sys.exit(f"expected {src} to depend on {g}")
PY
}

test_CR046_global_us_central1_filters_retired_and_non_chat_gemini() {
  local work="${TMPDIR_BASE}/cr046"
  mkdir -p "$work"
  local models_json="${work}/vertex-models.json"
  local rendered="${work}/bifrost-cr046.json"
  local report_json="${work}/ready-cr046.json"
  local port_file="${work}/port"
  local req_log="${work}/requests.jsonl"
  local secret_vk="vk-cr046-secret-never-log"

  # Realistic hugo-517401 multi-region manifest (global first, us-central1 second)
  # containing retired Gemini 1.x/2.x, non-chat variants (-image/-tts/-live/-computer-use/
  # -transcribe/-robotics/-nano-banana/-omni), live Gemini 3.x models, and regional-only
  # embedding/media models.
  cat > "$models_json" <<'EOF'
{
  "project_id": "hugo-517401",
  "regions": ["global", "us-central1"],
  "models": [
    {"model": "gemini-1.5-pro-002", "publisher": "google", "family": "gemini", "region": "global", "status": "enabled"},
    {"model": "gemini-2.0-flash", "publisher": "google", "family": "gemini", "region": "global", "status": "enabled"},
    {"model": "gemini-2.5-flash", "publisher": "google", "family": "gemini", "region": "global", "status": "enabled"},
    {"model": "gemini-2.5-flash", "publisher": "google", "family": "gemini", "region": "us-central1", "status": "enabled"},
    {"model": "gemini-2.5-flash-image", "publisher": "google", "family": "gemini", "region": "us-central1", "status": "enabled"},
    {"model": "gemini-2.5-flash-tts", "publisher": "google", "family": "gemini", "region": "us-central1", "status": "enabled"},
    {"model": "gemini-2.5-computer-use-preview", "publisher": "google", "family": "gemini", "region": "us-central1", "status": "enabled"},
    {"model": "gemini-2.5-pro", "publisher": "google", "family": "gemini", "region": "us-central1", "status": "enabled"},
    {"model": "gemini-3-flash-preview", "publisher": "google", "family": "gemini", "region": "global", "status": "enabled"},
    {"model": "gemini-3-flash-preview", "publisher": "google", "family": "gemini", "region": "us-central1", "status": "enabled"},
    {"model": "gemini-3.1-flash-lite", "publisher": "google", "family": "gemini", "region": "global", "status": "enabled"},
    {"model": "gemini-3.5-flash", "publisher": "google", "family": "gemini", "region": "global", "status": "enabled"},
    {"model": "gemini-3.1-pro-preview", "publisher": "google", "family": "gemini", "region": "global", "status": "enabled"},
    {"model": "gemini-embedding-001", "publisher": "google", "family": "embedding", "region": "global", "status": "enabled"},
    {"model": "gemini-embedding-001", "publisher": "google", "family": "embedding", "region": "us-central1", "status": "enabled"},
    {"model": "veo-3.1-fast-generate-001", "publisher": "google", "family": "veo", "region": "global", "status": "enabled"},
    {"model": "veo-3.1-fast-generate-001", "publisher": "google", "family": "veo", "region": "us-central1", "status": "enabled"},
    {"model": "chirp-2", "publisher": "google", "family": "chirp", "region": "us-central1", "status": "enabled"}
  ]
}
EOF

  bash "$RENDER_SCRIPT" --template "$TEMPLATE_FILE" --models "$models_json" --output "$rendered" >/dev/null

  python3 - "$rendered" <<'PY'
import json, sys

cfg = json.load(open(sys.argv[1], encoding="utf-8"))
keys = cfg["providers"]["vertex"]["keys"]
assert [k["name"] for k in keys] == ["vertex-global", "vertex-us-central1"], keys
assert keys[0]["weight"] == 1.0 and keys[0]["vertex_key_config"]["region"] == "global", keys[0]
assert keys[1]["weight"] == 0.5 and keys[1]["vertex_key_config"]["region"] == "us-central1", keys[1]
assert keys[0]["aliases"]["hugo/router-fast"] == "gemini-3-flash-preview", keys[0]
assert keys[0]["aliases"]["router-fast"] == "gemini-3-flash-preview", keys[0]

rules = {r["id"]: r for r in cfg["governance"]["routing_rules"]}

# 1. hugo-router-fast and Gemini 3.x models target vertex-global first.
router_rule = rules["hugo-router-fast"]
assert router_rule["targets"][0]["model"] == "gemini-3-flash-preview", router_rule
assert router_rule["targets"][0]["provider_key_name"] == "vertex-global", router_rule

for g3_id in (
    "vertex-route-gemini-3-flash-preview",
    "vertex-route-gemini-3-1-flash-lite",
    "vertex-route-gemini-3-5-flash",
    "vertex-route-gemini-3-1-pro-preview",
):
    assert rules[g3_id]["targets"][0]["provider_key_name"] == "vertex-global", rules[g3_id]

# 2. Regional-only embedding/media families target vertex-us-central1 first (never global!).
for reg_id in (
    "vertex-route-gemini-embedding-001",
    "vertex-route-veo-3-1-fast-generate-001",
    "vertex-route-chirp-2",
):
    assert rules[reg_id]["targets"][0]["provider_key_name"] == "vertex-us-central1", rules[reg_id]

# 3. ZERO retired (1.x/2.0/2.5) or non-chat (-image/-tts/-computer-use) models in ANY chat fallback list!
forbidden = (
    "gemini-1.5-pro-002",
    "gemini-2.0-flash",
    "gemini-2.5-flash",
    "gemini-2.5-flash-image",
    "gemini-2.5-flash-tts",
    "gemini-2.5-computer-use-preview",
    "gemini-2.5-pro",
)
for check_id in (
    "hugo-router-fast",
    "vertex-route-gemini-3-flash-preview",
    "vertex-route-gemini-3-1-flash-lite",
    "vertex-route-gemini-3-5-flash",
    "vertex-route-gemini-3-1-pro-preview",
):
    fb_str = json.dumps(rules[check_id]["fallbacks"])
    for bad in forbidden:
        assert bad not in fb_str, f"rule {check_id} leaked forbidden fallback {bad}: {rules[check_id]['fallbacks']}"
    # Live Gemini 3 siblings ARE included as fallbacks.
    assert any("gemini-3" in json.dumps(fb) for fb in rules[check_id]["fallbacks"]), rules[check_id]
PY

  # 4. Verify 60-vertex.sh probes vertex/gemini-3-flash-preview (global) and vertex/gemini-embedding-001 (us-central1),
  #    NEVER retired gemini-2.5-* or non-chat *-image!
  python3 - "$port_file" "$req_log" "$secret_vk" <<'PY' >/dev/null 2>&1 &
import http.server, json, socketserver, sys
port_file, req_log, expected_vk = sys.argv[1:4]
class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def _send(self, code, payload):
        raw = json.dumps(payload).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)
    def do_GET(self):
        if self.headers.get("x-bf-vk") != expected_vk:
            return self._send(401, {"error": "bad vk"})
        self._send(200, {"object": "list", "data": [
            {"id": "vertex/veo-3.1-fast-generate-001", "object": "model"},
            {"id": "vertex/chirp-2", "object": "model"},
        ]})
    def do_POST(self):
        if self.headers.get("x-bf-vk") != expected_vk:
            return self._send(401, {"error": "bad vk"})
        length = int(self.headers.get("Content-Length", "0") or "0")
        body = json.loads(self.rfile.read(length).decode("utf-8")) if length else {}
        with open(req_log, "a", encoding="utf-8") as fh:
            fh.write(json.dumps({"path": self.path, "model": body.get("model")}) + "\n")
        if self.path == "/v1/embeddings":
            return self._send(200, {"object": "list", "data": [{"embedding": [0.1]}]})
        self._send(200, {"id": "ok", "choices": [{"message": {"content": "ok"}}]})
class S(socketserver.TCPServer):
    allow_reuse_address = True
srv = S(("127.0.0.1", 0), H)
open(port_file, "w", encoding="utf-8").write(str(srv.server_address[1]))
srv.serve_forever()
PY
  local pid=$!
  trap 'kill "${pid:-}" 2>/dev/null || true; wait "${pid:-}" 2>/dev/null || true' EXIT RETURN
  for _ in $(seq 1 50); do [ -s "$port_file" ] && break; sleep 0.05; done
  local port
  port="$(cat "$port_file")"

  local ready_out
  ready_out="$(ENV=dev VERTEX_MODELS_FILE="$models_json" INFERENCE_BIFROST_URL="http://127.0.0.1:${port}" \
    INFERENCE_VK_HEADER="x-bf-vk" BIFROST_VK="$secret_vk" VERTEX_READY_REPORT="$report_json" \
    bash "$READY_SCRIPT")"

  python3 - "$ready_out" "$report_json" "$req_log" <<'PY'
import json, sys
row = json.loads(sys.argv[1])
assert row["ok"] is True and row["status"] == "200", row
rep = {f["family"]: f for f in json.load(open(sys.argv[2], encoding="utf-8"))["families"]}
assert rep["gemini"]["model"] == "vertex/gemini-3-flash-preview", rep["gemini"]
assert rep["gemini"]["region"] == "global", rep["gemini"]
assert rep["embedding"]["model"] == "vertex/gemini-embedding-001", rep["embedding"]
assert rep["embedding"]["region"] == "us-central1", rep["embedding"]
reqs = [json.loads(l) for l in open(sys.argv[3], encoding="utf-8") if l.strip()]
chat_models = [r["model"] for r in reqs if r["path"] == "/v1/chat/completions"]
assert chat_models == ["vertex/gemini-3-flash-preview"], chat_models
PY

  # 5. Even when a manifest lists us-central1 ahead of global, 60-vertex.sh still prefers global for Gemini 3.
  local reversed_models="${work}/vertex-models-reversed.json"
  local reversed_report="${work}/ready-cr046-reversed.json"
  python3 - "$models_json" "$reversed_models" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["regions"] = ["us-central1", "global"]
doc["models"] = list(reversed(doc["models"]))
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  ENV=dev VERTEX_MODELS_FILE="$reversed_models" INFERENCE_BIFROST_URL="http://127.0.0.1:${port}" \
    INFERENCE_VK_HEADER="x-bf-vk" BIFROST_VK="$secret_vk" VERTEX_READY_REPORT="$reversed_report" \
    bash "$READY_SCRIPT" >/dev/null
  python3 - "$reversed_report" <<'PY'
import json, sys
rep = {f["family"]: f for f in json.load(open(sys.argv[1], encoding="utf-8"))["families"]}
assert rep["gemini"]["model"] == "vertex/gemini-3-flash-preview", rep["gemini"]
assert rep["gemini"]["region"] == "global", rep["gemini"]
assert rep["embedding"]["region"] == "us-central1", rep["embedding"]
PY
}

run_test test_AC1_vertex_models_discovery_bifrost_render_and_family_probes
run_test test_AC2_partner_needs_terms_records_console_url_and_continues
run_test test_AC3_ready_fails_naming_missing_aiplatform_user_role
run_test test_CR046_global_us_central1_filters_retired_and_non_chat_gemini
run_test test_AC4_terraform_vertex_validate_fmt_tflint_and_tests

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
