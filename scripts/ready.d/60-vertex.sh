#!/usr/bin/env bash
# Reachability check for Vertex AI through Bifrost (docs/spec/INFRA.md: vertex).
# - In ENV=local (default), skips cleanly (exit 0) unless VERTEX_READY_FORCE=1.
# - In cloud environments (ENV=dev|staging|prod|qa|uat|ci or VERTEX_READY_FORCE=1),
#   probes one representative enabled model per family from vertex-models.json through Bifrost
#   carrying the virtual key header (never logged, never on argv):
#     - chat/text families (gemini, claude, llama, mistral, ...): POST /v1/chat/completions (max_tokens=1)
#     - embedding family: POST /v1/embeddings
#     - non-chat media families (imagen, veo, chirp): verified via GET /v1/models (NEVER /v1/chat/completions)
# - Fails explicitly naming `roles/aiplatform.user` when Bifrost's service account lacks it (AC-3).
# Emits one JSON check object conforming to ready.json's checks[] entry schema:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
FORCE_RUN="${VERTEX_READY_FORCE:-0}"

json_escape() {
  printf '%s' "$1" | sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' -e 's/\t/\\t/g' | tr '\n' ' '
}

emit_check() {
  local id="$1" ok="$2" status="$3" detail="$4" fix="$5"
  printf '{"id":"%s","ok":%s,"status":"%s","detail":"%s","fix":"%s"}\n' \
    "$(json_escape "$id")" \
    "$ok" \
    "$(json_escape "$status")" \
    "$(json_escape "$detail")" \
    "$(json_escape "$fix")"
}

if [ "$TARGET_ENV" = "local" ] && [ "$FORCE_RUN" != "1" ]; then
  emit_check "vertex" "true" "skipped" "cloud-only Vertex AI check skipped when ENV=local" ""
  exit 0
fi

BACKEND_MODE="$(printf '%s' "${GOOGLE_GEMINI_BACKEND_MODE:-google_vertex}" | tr '[:upper:]' '[:lower:]')"
if [ "$BACKEND_MODE" = "google_ai_studio" ] && [ "$FORCE_RUN" != "1" ]; then
  if [ -n "${GEMINI_API_KEY:-}" ] || [ -n "${GEMINI_API_KEY_SECRET_REF:-}" ]; then
    emit_check "vertex" "true" "skipped" "GOOGLE_GEMINI_BACKEND_MODE=google_ai_studio selected; Vertex ADC probe skipped" ""
    exit 0
  fi
  emit_check "vertex" "false" "missing-gemini-key" "GOOGLE_GEMINI_BACKEND_MODE=google_ai_studio selected without GEMINI_API_KEY secret reference" "Rotate platform-managed GEMINI_API_KEY or switch GOOGLE_GEMINI_BACKEND_MODE=google_vertex"
  exit 1
fi

if [ "${VERTEX_VERIFY_PROVISIONING:-0}" = "1" ]; then
  prov_project="${PROJECT:-${VERTEX_PROJECT_ID:-hugo-517401}}"
  prov_region="${REGION:-${VERTEX_REGION:-us-central1}}"
  if ! prov_out="$(bash "$REPO_ROOT/scripts/cloud/vertex_provision.sh" --check --env "$TARGET_ENV" --project "$prov_project" --region "$prov_region" --backend-mode "$BACKEND_MODE" --force-cloud --json 2>&1)"; then
    emit_check "vertex" "false" "provision-check-failed" "Vertex AI startup provisioning check failed on ${prov_project}: ${prov_out}" "Run 'make vertex-provision ENV=${TARGET_ENV} PROJECT=${prov_project}' to enable aiplatform.googleapis.com and bind roles/aiplatform.user"
    exit 1
  fi
fi

if [ -n "${VERTEX_MODELS_FILE:-}" ]; then
  MODELS_FILE="$VERTEX_MODELS_FILE"
elif [ -r "vertex-models.json" ]; then
  MODELS_FILE="vertex-models.json"
else
  MODELS_FILE="$REPO_ROOT/vertex-models.json"
fi
BIFROST_URL="${INFERENCE_BIFROST_URL:-${BIFROST_URL:-http://hugo-bifrost:8080}}"
BIFROST_URL="${BIFROST_URL%/}"
VK_HEADER="${INFERENCE_VK_HEADER:-x-bf-vk}"
VK_VALUE="${BIFROST_VK:-${INFERENCE_BIFROST_VK:-${BIFROST_VERTEX_VK:-${BIFROST_LOCAL_DEV_VK:-}}}}"
REPORT_PATH="${VERTEX_READY_REPORT:-}"

if [ ! -r "$MODELS_FILE" ]; then
  emit_check "vertex" "false" "missing-manifest" "vertex-models.json not found at ${MODELS_FILE}" "Run 'make vertex ENV=${TARGET_ENV}' (scripts/cloud/vertex_models.sh) before ready"
  exit 1
fi

if [ -z "$VK_VALUE" ] && [ "${VERTEX_READY_SKIP_GSM:-0}" != "1" ]; then
  gcloud_bin="${GCLOUD_BIN:-gcloud}"
  vk_project="${PROJECT:-${GCP_PROJECT_ID:-${GOOGLE_CLOUD_PROJECT:-${CLOUDSDK_CORE_PROJECT:-${PROJECT_ID:-${VERTEX_PROJECT_ID:-}}}}}}"
  vk_secret_id="${BIFROST_VK_SECRET_ID:-hugo-bifrost-vk}"
  if [ -n "$vk_project" ] && command -v "$gcloud_bin" >/dev/null 2>&1; then
    gsm_args=(secrets versions access latest "--secret=${vk_secret_id}" "--project=${vk_project}")
    use_imp=0
    if [ "${NO_IMPERSONATE:-0}" != "1" ]; then
      imp_sa="${IMPERSONATE_SA:-${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}}}"
      imp_sa_low="$(printf '%s' "$imp_sa" | tr '[:upper:]' '[:lower:]')"
      case "$imp_sa_low" in
        ""|"none"|"off"|"false"|"0")
          use_imp=0
          ;;
        *)
          gsm_args+=("--impersonate-service-account=${imp_sa}")
          use_imp=1
          ;;
      esac
    fi
    if [ "$use_imp" -eq 1 ]; then
      VK_VALUE="$("$gcloud_bin" "${gsm_args[@]}" 2>/dev/null | tr -d '\r\n' || true)"
    else
      VK_VALUE="$(env -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT "$gcloud_bin" "${gsm_args[@]}" 2>/dev/null | tr -d '\r\n' || true)"
    fi
  fi
fi

if [ -z "$VK_VALUE" ]; then
  emit_check "vertex" "false" "missing-vk" "Bifrost virtual key is not configured for Vertex readiness probe" "Provide BIFROST_VK (or INFERENCE_BIFROST_VK) or populate Secret Manager secret hugo-bifrost-vk before running ready"
  exit 1
fi

if ! command -v python3 >/dev/null 2>&1; then
  emit_check "vertex" "false" "missing-python3" "python3 is required to run Vertex readiness probes" "Install python3 on the runner"
  exit 1
fi

export _HUGO_BIFROST_VK="$VK_VALUE"
trap 'unset _HUGO_BIFROST_VK VK_VALUE' EXIT

python3 - "$TARGET_ENV" "$MODELS_FILE" "$BIFROST_URL" "$VK_HEADER" "$REPORT_PATH" <<'PY'
import json
import os
import sys
import urllib.error
import urllib.request

target_env, models_file, bifrost_url, vk_header, report_path = sys.argv[1:6]
vk_value = os.environ.get("_HUGO_BIFROST_VK", "")
timeout_sec = float(os.environ.get("VERTEX_READY_TIMEOUT", "15"))

BARE_MODEL_PUBLISHERS = frozenset({"google", "anthropic", "mistralai"})
NON_CHAT_MEDIA_FAMILIES = frozenset({"imagen", "veo", "chirp"})
NON_CHAT_GEMINI_TOKENS = (
    "-image",
    "-tts",
    "-live",
    "-computer-use",
    "-transcribe",
    "-robotics",
    "-nano-banana",
    "-omni",
    "-audio",
    "embedding",
)
RETIRED_VERTEX_GEMINI_PREFIXES = ("gemini-1.", "gemini-2.0", "gemini-2.5")
PREFERRED_GEMINI_PROBE_MODELS = (
    "gemini-3-flash-preview",
    "gemini-3.1-flash-lite",
    "gemini-3.5-flash-lite",
    "gemini-3.5-flash",
)
PREFERRED_GEMINI_PROBE_RANK = {m: idx for idx, m in enumerate(PREFERRED_GEMINI_PROBE_MODELS)}


def format_bifrost_vertex_model(publisher: str, raw_model: str) -> str:
    pub = publisher.strip().lower()
    model = raw_model.strip()
    if "/" in model or pub in BARE_MODEL_PUBLISHERS:
        return model
    return f"{pub}/{model}"


def emit(ok: bool, status: str, detail: str, fix: str):
    obj = {
        "id": "vertex",
        "ok": ok,
        "status": status,
        "detail": detail,
        "fix": fix,
    }
    print(json.dumps(obj, separators=(",", ":")))


try:
    with open(models_file, "r", encoding="utf-8") as fh:
        raw = json.load(fh)
except Exception as err:
    emit(False, "invalid-manifest", f"Failed to parse vertex-models.json: {type(err).__name__}", f"Re-run 'make vertex ENV={target_env}'")
    sys.exit(1)

if isinstance(raw, list):
    entries = raw
    regions = []
elif isinstance(raw, dict):
    entries = raw.get("models") or []
    regions = raw.get("regions") or []
else:
    emit(False, "invalid-manifest", "vertex-models.json must be a JSON object or array", f"Re-run 'make vertex ENV={target_env}'")
    sys.exit(1)

region_rank = {r: idx for idx, r in enumerate(regions)}

enabled = [
    m for m in entries
    if isinstance(m, dict) and str(m.get("status") or "").lower() == "enabled" and str(m.get("model") or "").strip()
]

if not enabled:
    emit(False, "no-enabled-models", "No enabled Vertex models found in vertex-models.json", f"Run 'make vertex ENV={target_env}' and verify Vertex AI API enablement")
    sys.exit(1)


def model_selection_rank(item: dict):
    fam = str(item.get("family") or item.get("publisher") or "google").lower()
    model_name = str(item.get("model") or "")
    low = model_name.lower()
    region = str(item.get("region") or "")

    # Prefer live Gemini 3.x/4.x chat models on `global` ahead of retired Gemini 1.x/2.x
    # and non-chat media variants, while preferring regional endpoints (non-`global`) for
    # embeddings and media families (`imagen`, `veo`, `chirp`) (CR-046).
    if fam == "gemini":
        if any(tok in low for tok in NON_CHAT_GEMINI_TOKENS):
            tier = 4
        elif low.startswith(RETIRED_VERTEX_GEMINI_PREFIXES):
            tier = 3
        elif low in PREFERRED_GEMINI_PROBE_RANK:
            tier = 0
        elif "flash" in low:
            tier = 1
        else:
            tier = 2
        if low.startswith(("gemini-3", "gemini-4")):
            region_pref = 0 if region == "global" else 1
        else:
            region_pref = 1 if region == "global" else 0
        return (
            fam,
            tier,
            PREFERRED_GEMINI_PROBE_RANK.get(low, 999),
            region_pref,
            region_rank.get(region, 999),
            model_name,
        )

    specialized_penalty = 1 if ("preview" in low or "exp" in low) else 0
    region_pref = 1 if (fam in NON_CHAT_MEDIA_FAMILIES or fam == "embedding") and region == "global" else 0
    return (
        fam,
        specialized_penalty,
        0,
        region_pref,
        region_rank.get(region, 999),
        model_name,
    )


# Group enabled models per family (preferring standard primary-region models, deterministic order).
enabled.sort(key=model_selection_rank)

family_candidates = {}
for item in enabled:
    family = str(item.get("family") or item.get("publisher") or "google").lower()
    pub = str(item.get("publisher") or "google").lower()
    raw_model = str(item["model"]).strip()
    bifrost_model = format_bifrost_vertex_model(pub, raw_model)
    family_candidates.setdefault(family, []).append({
        "family": family,
        "raw_model": raw_model,
        "model": bifrost_model,
        "publisher": pub,
        "region": str(item.get("region") or ""),
    })


def is_missing_aiplatform_user(status_code: int, raw_body: str) -> bool:
    low = raw_body.lower()
    role_hints = (
        "roles/aiplatform.user",
        "aiplatform.user",
        "aiplatform.endpoints.predict",
        "permission_denied",
        "permission denied",
        "iam permission",
        "caller does not have permission",
    )
    vk_policy_hints = (
        "virtual_key",
        "virtual key",
        "budget exceeded",
        "rate_limit",
        "provider not allowed",
    )
    if any(h in low for h in role_hints):
        return True
    if status_code == 403 and not any(h in low for h in vk_policy_hints):
        return True
    return False


def http_request(method: str, url: str, payload=None):
    headers = {
        "Accept": "application/json",
        vk_header: vk_value,
    }
    data = None
    if payload is not None:
        data = json.dumps(payload).encode("utf-8")
        headers["Content-Type"] = "application/json"

    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout_sec) as resp:
            return resp.status, resp.read().decode("utf-8", errors="replace")
    except urllib.error.HTTPError as err:
        raw_err = err.read().decode("utf-8", errors="replace") if err.fp else ""
        return err.code, raw_err
    except urllib.error.URLError:
        return 0, "connection_failed"


models_catalog_cache = None


def fetch_models_catalog():
    global models_catalog_cache
    if models_catalog_cache is not None:
        return models_catalog_cache
    code, raw_body = http_request("GET", f"{bifrost_url}/v1/models")
    catalog_ids = set()
    if 200 <= code < 300:
        try:
            parsed = json.loads(raw_body) if raw_body.strip() else {}
            for entry in parsed.get("data") or []:
                if isinstance(entry, dict) and entry.get("id"):
                    catalog_ids.add(str(entry["id"]).strip())
        except Exception:
            pass
    models_catalog_cache = (code, raw_body, catalog_ids)
    return models_catalog_cache


results = []
missing_role_families = []
unauthorized_vk = False

for family in sorted(family_candidates.keys()):
    candidates = family_candidates[family][:3]
    target = candidates[0]
    model_ref = f"vertex/{target['model']}"
    endpoint = ""
    probe_type = ""
    code = 0
    raw_body = ""
    passed = False

    for cand in candidates:
        target = cand
        model_ref = f"vertex/{target['model']}"
        if family in NON_CHAT_MEDIA_FAMILIES:
            # Non-chat media families (imagen, veo, chirp) must NEVER be sent to /v1/chat/completions.
            # Verify provider/model availability through Bifrost's /v1/models catalog instead.
            endpoint = "/v1/models"
            probe_type = "models_catalog"
            code, raw_body, catalog_ids = fetch_models_catalog()
            if 200 <= code < 300:
                acceptable = {model_ref, target["model"], target["raw_model"]}
                passed = bool(catalog_ids & acceptable)
                if not passed:
                    code = 404
            else:
                passed = False
        elif family == "embedding":
            endpoint = "/v1/embeddings"
            probe_type = "embedding"
            code, raw_body = http_request(
                "POST",
                f"{bifrost_url}{endpoint}",
                payload={"model": model_ref, "input": "ping"},
            )
            passed = 200 <= code < 300
        else:
            endpoint = "/v1/chat/completions"
            probe_type = "chat"
            code, raw_body = http_request(
                "POST",
                f"{bifrost_url}{endpoint}",
                payload={
                    "model": model_ref,
                    "messages": [{"role": "user", "content": "ping"}],
                    "max_tokens": 1,
                },
            )
            passed = 200 <= code < 300

        if passed or code != 404:
            break

    missing_role = (not passed) and is_missing_aiplatform_user(code, raw_body)
    if missing_role:
        missing_role_families.append(family)
    if code == 401:
        unauthorized_vk = True

    results.append({
        "family": family,
        "publisher": target["publisher"],
        "model": model_ref,
        "endpoint": endpoint,
        "probe_type": probe_type,
        "region": target["region"],
        "http_status": code,
        "ok": passed,
        "partner_unavailable": False,
        "missing_role": "roles/aiplatform.user" if missing_role else "",
    })

# Third-party Model Garden partner publishers (e.g. anthropic, mistralai) appear in the
# regional publisher catalog even when their serverless endpoints are hosted in other
# regions (such as us-east5/global rather than us-central1). When core Google Vertex
# families pass and a partner family returns strictly HTTP 404 (not 401/403/5xx), record
# it as skipped/unavailable in region rather than failing readiness.
google_passed = any(r["ok"] and r["publisher"] == "google" for r in results)
if google_passed and not missing_role_families and not unauthorized_vk:
    for r in results:
        if not r["ok"] and r["publisher"] != "google" and r["http_status"] == 404:
            r["ok"] = True
            r["partner_unavailable"] = True

if report_path:
    with open(report_path, "w", encoding="utf-8") as fh:
        json.dump({"env": target_env, "families": results}, fh, indent=2)
        fh.write("\n")

summary_parts = []
for r in results:
    if r["partner_unavailable"]:
        summary_parts.append(f"{r['family']}=skip({r['model']},http=404,partner-unavailable)")
    elif r["ok"]:
        summary_parts.append(f"{r['family']}=pass({r['model']},{r['probe_type']})")
    elif r["missing_role"]:
        summary_parts.append(f"{r['family']}=fail({r['model']},http={r['http_status']},missing={r['missing_role']})")
    else:
        summary_parts.append(f"{r['family']}=fail({r['model']},http={r['http_status']})")
summary = ", ".join(summary_parts)

if all(r["ok"] for r in results):
    emit(
        True,
        "200",
        f"Vertex readiness probes passed for all enabled model families: {summary}",
        "",
    )
    sys.exit(0)

if missing_role_families:
    emit(
        False,
        "403",
        f"Bifrost service account lacks roles/aiplatform.user for Vertex AI inference ({summary})",
        f"Grant roles/aiplatform.user to the Bifrost workload identity service account via 'make tf-apply ENV={target_env}' (deploy/terraform/modules/vertex)",
    )
    sys.exit(1)

if unauthorized_vk:
    emit(
        False,
        "401",
        f"Bifrost rejected virtual key on Vertex probe ({summary})",
        "Verify BIFROST_VK matches an active virtual key allowed for provider vertex",
    )
    sys.exit(1)

first_fail_status = next((str(r["http_status"]) for r in results if not r["ok"]), "error")
emit(
    False,
    first_fail_status,
    f"Vertex readiness probe failed for one or more enabled model families ({summary})",
    f"Check Bifrost Vertex config and Vertex AI quotas; re-run 'make vertex ENV={target_env}'",
)
sys.exit(1)
PY
