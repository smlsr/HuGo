#!/usr/bin/env bash
# Render deploy/bifrost/config.tmpl.json + vertex-models.json into a deterministic,
# validated Bifrost v2.9.0 JSON configuration for the Vertex AI provider (ADC / Workload Identity,
# zero static keys, publisher-prefixed OpenAI-compatible MaaS IDs + aliases, regional key weights,
# and valid Bifrost v2.9.0 top-level CEL governance routing rules with fallbacks).
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

usage() {
  cat >&2 <<'EOF'
usage: bifrost_render.sh [options]

Options:
  --template <path>   Path to Bifrost template JSON (default: deploy/bifrost/config.tmpl.json)
  --models <path>     Path to vertex-models.json (default: vertex-models.json)
  --output <path>     Output JSON file path or '-' for stdout (default: deploy/bifrost/config.rendered.json)
  --project <id>      Override GCP project ID (default: project_id from vertex-models.json or VERTEX_PROJECT_ID)
  --region <region>   Override primary Vertex region (default: first region in vertex-models.json or VERTEX_REGION)
  --google-backend-mode <google_vertex|google_ai_studio>
                      Select explicit Gemini backend mode (default: google_vertex)
EOF
  exit 2
}

TEMPLATE_PATH="${BIFROST_CONFIG_TEMPLATE:-$REPO_ROOT/deploy/bifrost/config.tmpl.json}"
MODELS_PATH="${VERTEX_MODELS_FILE:-vertex-models.json}"
OUTPUT_PATH="${BIFROST_CONFIG_OUT:-$REPO_ROOT/deploy/bifrost/config.rendered.json}"
PROJECT_OVERRIDE="${VERTEX_PROJECT_ID:-}"
REGION_OVERRIDE="${VERTEX_REGION:-}"
GOOGLE_BACKEND_MODE="${GOOGLE_GEMINI_BACKEND_MODE:-google_vertex}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --template)
      [ "$#" -ge 2 ] || usage
      TEMPLATE_PATH="$2"
      shift 2
      ;;
    --models)
      [ "$#" -ge 2 ] || usage
      MODELS_PATH="$2"
      shift 2
      ;;
    --output)
      [ "$#" -ge 2 ] || usage
      OUTPUT_PATH="$2"
      shift 2
      ;;
    --project)
      [ "$#" -ge 2 ] || usage
      PROJECT_OVERRIDE="$2"
      shift 2
      ;;
    --region)
      [ "$#" -ge 2 ] || usage
      REGION_OVERRIDE="$2"
      shift 2
      ;;
    --google-backend-mode)
      [ "$#" -ge 2 ] || usage
      GOOGLE_BACKEND_MODE="$2"
      shift 2
      ;;
    -h|--help)
      usage
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage
      ;;
  esac
done

case "$GOOGLE_BACKEND_MODE" in
  google_vertex|google_ai_studio) ;;
  *)
    echo "error: --google-backend-mode must be google_vertex or google_ai_studio (got '${GOOGLE_BACKEND_MODE}')" >&2
    exit 2
    ;;
esac

if [ ! -r "$TEMPLATE_PATH" ]; then
  echo "error: Bifrost config template not found: ${TEMPLATE_PATH}" >&2
  exit 1
fi
if [ ! -r "$MODELS_PATH" ]; then
  echo "error: vertex models manifest not found: ${MODELS_PATH}" >&2
  exit 1
fi
if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 is required by bifrost_render.sh" >&2
  exit 1
fi

python3 - "$TEMPLATE_PATH" "$MODELS_PATH" "$OUTPUT_PATH" "$PROJECT_OVERRIDE" "$REGION_OVERRIDE" "$GOOGLE_BACKEND_MODE" <<'PY'
import copy
import json
import os
import re
import sys
import tempfile

template_path, models_path, output_path, project_override, region_override, google_backend_mode = sys.argv[1:7]

# Bifrost v2.9.0 Vertex provider natively routes google (Gemini/Imagen/Veo/Embeddings/Chirp),
# anthropic (Claude), and mistralai (Mistral/Codestral) with bare model IDs.
# All other OpenAI-compatible MaaS partner publishers (meta, deepseek, qwen, ai21, etc.)
# route via Vertex's /endpoints/openapi/chat/completions endpoint where request.Model is
# copied verbatim and MUST carry the `<publisher>/<model>` prefix (e.g. `meta/llama-3.3-70b-instruct-maas`).
BARE_MODEL_PUBLISHERS = frozenset({"google", "anthropic", "mistralai"})
NON_CHAT_FAMILIES = frozenset({"embedding", "imagen", "veo", "chirp"})
NON_CHAT_GEMINI_TOKENS = (
    "-image",
    "-tts",
    "-live",
    "-computer-use",
    "-transcribe",
    "-robotics",
    "-nano-banana",
    "-omni",
    "embedding",
)
# Model Garden still lists retired Gemini 1.x / 2.0 / 2.5 text models as enabled
# even though Vertex AI returns HTTP 404 at inference time (CR-046).
RETIRED_VERTEX_GEMINI_PREFIXES = ("gemini-1.", "gemini-2.0", "gemini-2.5")
# Live fast Gemini models preferred ahead of alphabetical order for router-fast
# and primary fallback selection on Vertex AI global (CR-046).
PREFERRED_ROUTER_FAST_MODELS = (
    "gemini-3-flash-preview",
    "gemini-3.1-flash-lite",
    "gemini-3.5-flash-lite",
    "gemini-3.5-flash",
)


def format_bifrost_vertex_model(publisher: str, raw_model: str) -> str:
    pub = publisher.strip().lower()
    model = raw_model.strip()
    if "/" in model:
        return model
    if pub in BARE_MODEL_PUBLISHERS:
        return model
    return f"{pub}/{model}"


def cel_quote(value: str) -> str:
    return value.replace("\\", "\\\\").replace('"', '\\"')


def is_non_chat_gemini_variant(model_id: str) -> bool:
    low = model_id.lower()
    return any(tok in low for tok in NON_CHAT_GEMINI_TOKENS)


def is_chat_capable_gemini(model_id: str) -> bool:
    low = model_id.lower()
    if low.startswith(RETIRED_VERTEX_GEMINI_PREFIXES):
        return False
    return not is_non_chat_gemini_variant(low)


def is_global_first_gemini(model_id: str) -> bool:
    low = model_id.lower()
    return low.startswith(("gemini-3", "gemini-4"))


with open(template_path, "r", encoding="utf-8") as fh:
    template = json.load(fh)
if not isinstance(template, dict):
    sys.exit("error: Bifrost template must be a JSON object")

with open(models_path, "r", encoding="utf-8") as fh:
    raw_models = json.load(fh)

if isinstance(raw_models, list):
    manifest_project = ""
    manifest_regions = []
    model_entries = raw_models
elif isinstance(raw_models, dict):
    manifest_project = str(raw_models.get("project_id") or "").strip()
    manifest_regions = [str(r).strip() for r in (raw_models.get("regions") or []) if str(r).strip()]
    model_entries = raw_models.get("models") or []
else:
    sys.exit("error: vertex-models.json must be a JSON object or array")

project_id = project_override.strip() or manifest_project
if not project_id:
    sys.exit("error: GCP project_id could not be determined (set --project or project_id in vertex-models.json)")
if not re.match(r"^[a-z][a-z0-9-]{4,28}[a-z0-9]$", project_id):
    sys.exit(f"error: invalid GCP project_id '{project_id}'")

enabled_entries = []
for item in model_entries:
    if not isinstance(item, dict):
        continue
    if str(item.get("status") or "").lower() != "enabled":
        continue
    raw_model = str(item.get("model") or "").strip()
    region = str(item.get("region") or "").strip()
    publisher = str(item.get("publisher") or "google").strip().lower()
    family = str(item.get("family") or publisher).strip().lower()
    if not raw_model or not region:
        continue
    bifrost_model = format_bifrost_vertex_model(publisher, raw_model)
    enabled_entries.append({
        "raw_model": raw_model,
        "model": bifrost_model,
        "publisher": publisher,
        "family": family,
        "region": region,
    })

if not enabled_entries:
    sys.exit("error: vertex-models.json contains zero enabled models; cannot render Bifrost Vertex config")

# Determine region ordering: explicit --region first, then manifest regions, then remaining sorted.
region_order = []
if region_override.strip():
    region_order.append(region_override.strip())
for r in manifest_regions:
    if r not in region_order:
        region_order.append(r)
for entry in sorted(enabled_entries, key=lambda e: e["region"]):
    if entry["region"] not in region_order:
        region_order.append(entry["region"])

models_by_region = {}
aliases_by_region = {}
regions_by_model = {}
model_meta = {}

for entry in enabled_entries:
    r = entry["region"]
    m = entry["model"]
    raw_m = entry["raw_model"]
    models_by_region.setdefault(r, set()).add(m)
    if m != raw_m:
        aliases_by_region.setdefault(r, {})[raw_m] = m
    regions_by_model.setdefault(m, [])
    if r not in regions_by_model[m]:
        regions_by_model[m].append(r)
    if m not in model_meta:
        model_meta[m] = {
            "publisher": entry["publisher"],
            "family": entry["family"],
            "raw_model": raw_m,
        }

active_regions = [r for r in region_order if r in models_by_region]
if not active_regions:
    sys.exit("error: no active regions with enabled models")

# Build deterministic model ordering for fallback and router-fast target selection.
all_enabled_models = sorted(
    model_meta.keys(),
    key=lambda m: (0 if model_meta[m]["publisher"] == "google" else 1, model_meta[m]["family"], m),
)

models_by_family = {}
for m in all_enabled_models:
    fam = model_meta[m]["family"]
    models_by_family.setdefault(fam, []).append(m)

preferred_fast_rank = {name: idx for idx, name in enumerate(PREFERRED_ROUTER_FAST_MODELS)}

live_chat_geminis = [m for m in models_by_family.get("gemini", []) if is_chat_capable_gemini(m)]
if live_chat_geminis:
    chat_geminis = live_chat_geminis
else:
    # Synthetic minimal manifests that list only legacy Gemini text models (no Gemini 3.x/4.x)
    # still exclude non-chat media/embedding variants.
    chat_geminis = [m for m in models_by_family.get("gemini", []) if not is_non_chat_gemini_variant(m)]

chat_geminis = sorted(
    chat_geminis,
    key=lambda m: (
        0 if m.lower() in preferred_fast_rank else (1 if "flash" in m.lower() else 2),
        preferred_fast_rank.get(m.lower(), 999),
        m,
    ),
)

primary_gemini_fallback = chat_geminis[0] if chat_geminis else None

# Resolve logical fast-classifier alias target (`hugo/router-fast`, `router-fast`, D-066):
# prefer the primary chat-capable Gemini Flash model, falling back to the first enabled chat model.
router_fast_model = primary_gemini_fallback
if router_fast_model is None:
    for m in all_enabled_models:
        if model_meta[m]["family"] not in NON_CHAT_FAMILIES:
            router_fast_model = m
            break

# Register `hugo/router-fast` and `router-fast` aliases on every rendered regional
# Vertex key that serves router_fast_model so template aliases survive cloud renders.
if router_fast_model:
    for r in active_regions:
        if router_fast_model in models_by_region[r]:
            aliases_by_region.setdefault(r, {})["hugo/router-fast"] = router_fast_model
            aliases_by_region.setdefault(r, {})["router-fast"] = router_fast_model

# Build Bifrost providers.vertex.keys (ADC / Workload Identity only — auth_credentials omitted).
# Primary region gets weight 1.0; secondary regions decay deterministically (0.5, 0.25, ...).
vertex_keys = []
for idx, r in enumerate(active_regions):
    weight = round(1.0 / (2 ** idx), 4)
    if weight < 0.1:
        weight = 0.1
    key_obj = {
        "name": f"vertex-{r}",
        "value": "",
        "models": sorted(models_by_region[r]),
        "weight": weight,
        "vertex_key_config": {
            "project_id": project_id,
            "region": r,
        },
    }
    region_aliases = aliases_by_region.get(r)
    if region_aliases:
        key_obj["aliases"] = dict(sorted(region_aliases.items()))
    vertex_keys.append(key_obj)

# Build governance.routing_rules with valid Bifrost v2.9.0 top-level CEL variables
# (`provider`, `model`), target weights summing to 1.0, and regional + model fallbacks.
region_rank = {r: idx for idx, r in enumerate(active_regions)}


def ordered_regions_for_model(model_name: str, family: str, available_regions: list) -> list:
    # Gemini 3.x / 4.x text models run on Vertex AI `global` (`aiplatform.googleapis.com`),
    # whereas non-chat media/embedding models (`embedding`, `imagen`, `veo`, `chirp`) run
    # on regional endpoints (such as `us-central1`) and 404 on `global` (CR-046).
    if family in NON_CHAT_FAMILIES:
        return sorted(
            available_regions,
            key=lambda r: (1 if r == "global" else 0, region_rank.get(r, 999)),
        )
    if family == "gemini" and is_global_first_gemini(model_name):
        return sorted(
            available_regions,
            key=lambda r: (0 if r == "global" else 1, region_rank.get(r, 999)),
        )
    return sorted(available_regions, key=lambda r: region_rank.get(r, 999))


routing_rules = []
for priority_idx, m in enumerate(all_enabled_models, start=1):
    fam = model_meta[m]["family"]
    m_regions = ordered_regions_for_model(m, fam, regions_by_model[m])
    primary_region = m_regions[0]
    raw_m = model_meta[m]["raw_model"]
    fallbacks = []

    # 1. Secondary region failover for the same model.
    for sec_region in m_regions[1:]:
        fallbacks.append({
            "provider": "vertex",
            "model": m,
            "provider_key_name": f"vertex-{sec_region}",
        })

    # 2. Intra-family fallback models (excluding self).
    # For Gemini text/chat routes, restrict siblings strictly to chat-capable Gemini models
    # so chat requests never fall back to image/TTS/live/computer-use variants or retired
    # Gemini 1.x/2.x models (CR-046).
    if fam == "gemini":
        if not is_non_chat_gemini_variant(m):
            for sibling in chat_geminis:
                if sibling != m:
                    entry_str = f"vertex/{sibling}"
                    if entry_str not in fallbacks:
                        fallbacks.append(entry_str)
    else:
        for sibling in models_by_family.get(fam, []):
            if sibling != m:
                entry_str = f"vertex/{sibling}"
                if entry_str not in fallbacks:
                    fallbacks.append(entry_str)

    # 3. Cross-family fallback to primary enabled Google Gemini chat model for chat families.
    if (
        fam not in NON_CHAT_FAMILIES
        and not (fam == "gemini" and is_non_chat_gemini_variant(m))
        and primary_gemini_fallback
        and primary_gemini_fallback != m
    ):
        g_str = f"vertex/{primary_gemini_fallback}"
        if g_str not in fallbacks:
            fallbacks.append(g_str)

    if raw_m != m:
        cel_expr = f'provider == "vertex" && (model == "{cel_quote(m)}" || model == "{cel_quote(raw_m)}")'
    else:
        cel_expr = f'provider == "vertex" && model == "{cel_quote(m)}"'

    slug = re.sub(r"[^a-z0-9-]+", "-", m.lower()).strip("-")
    rule = {
        "id": f"vertex-route-{slug}",
        "name": f"Vertex routing for {m}",
        "enabled": True,
        "priority": priority_idx,
        "scope": "global",
        "cel_expression": cel_expr,
        "targets": [
            {
                "provider": "vertex",
                "model": m,
                "provider_key_name": f"vertex-{primary_region}",
                "weight": 1.0,
            }
        ],
        "fallbacks": fallbacks,
    }
    routing_rules.append(rule)

# Preserve logical fast-classifier routing rule (`hugo-router-fast`) bound to rendered
# regional Vertex keys (D-066 / CAP-MDL-SELECTOR).
if router_fast_model:
    rf_fam = model_meta[router_fast_model]["family"]
    rf_regions = ordered_regions_for_model(router_fast_model, rf_fam, regions_by_model[router_fast_model])
    rf_primary_region = rf_regions[0]
    rf_fallbacks = []
    for sec_region in rf_regions[1:]:
        rf_fallbacks.append({
            "provider": "vertex",
            "model": router_fast_model,
            "provider_key_name": f"vertex-{sec_region}",
        })
    rf_siblings = chat_geminis if rf_fam == "gemini" else models_by_family.get(rf_fam, [])
    for sibling in rf_siblings:
        if sibling != router_fast_model:
            entry_str = f"vertex/{sibling}"
            if entry_str not in rf_fallbacks:
                rf_fallbacks.append(entry_str)
    routing_rules.append({
        "id": "hugo-router-fast",
        "name": "HUGO fast model selector classifier alias",
        "enabled": True,
        "priority": len(routing_rules) + 1,
        "scope": "global",
        "cel_expression": 'model == "hugo/router-fast" || model == "router-fast"',
        "targets": [
            {
                "provider": "vertex",
                "model": router_fast_model,
                "provider_key_name": f"vertex-{rf_primary_region}",
                "weight": 1.0,
            }
        ],
        "fallbacks": rf_fallbacks,
    })

rendered = copy.deepcopy(template)

# Enforce Bifrost v2.9.0 security and governance invariants from D-021.
client_cfg = rendered.setdefault("client", {})
client_cfg["enable_logging"] = True
client_cfg["allow_direct_keys"] = False
client_cfg["enforce_auth_on_inference"] = True

auth_cfg = rendered.setdefault("auth_config", {})
auth_cfg["is_enabled"] = True
auth_cfg["admin_username"] = str(auth_cfg.get("admin_username") or "admin")
auth_cfg["admin_password"] = "env.BIFROST_ADMIN_KEY"
auth_cfg["disable_auth_on_inference"] = True

gov_cfg = rendered.setdefault("governance", {})
gov_cfg["is_vk_mandatory"] = True
gov_cfg["routing_rules"] = routing_rules

providers_cfg = rendered.setdefault("providers", {})
vertex_cfg = providers_cfg.setdefault("vertex", {})
vertex_cfg["keys"] = vertex_keys
net_cfg = vertex_cfg.setdefault("network_config", {})
net_cfg.setdefault("default_request_timeout_in_seconds", 60)
net_cfg.setdefault("max_retries", 2)

# When google_ai_studio is explicitly selected, configure Bifrost's Gemini AI Studio
# provider pool using env-secret indirection (NEVER plaintext keys in rendered config).
if google_backend_mode == "google_ai_studio":
    gemini_models = sorted(m for m in all_enabled_models if model_meta[m]["publisher"] == "google")
    gemini_cfg = providers_cfg.setdefault("gemini", {})
    gemini_cfg["keys"] = [
        {
            "name": "gemini-ai-studio-platform",
            "value": "env.GEMINI_API_KEY",
            "models": gemini_models or ["gemini-3-flash-preview", "gemini-3.1-pro-preview"],
            "weight": 1.0,
        }
    ]
    g_net = gemini_cfg.setdefault("network_config", {})
    g_net.setdefault("default_request_timeout_in_seconds", 60)
    g_net.setdefault("max_retries", 2)

# Validate rendered JSON invariants before writing.
serialized = json.dumps(rendered, indent=2) + "\n"
parsed = json.loads(serialized)

if parsed["governance"].get("is_vk_mandatory") is not True:
    sys.exit("error: rendered config failed validation: governance.is_vk_mandatory must be true")
if parsed["client"].get("allow_direct_keys") is not False:
    sys.exit("error: rendered config failed validation: client.allow_direct_keys must be false")
if not parsed["providers"]["vertex"]["keys"]:
    sys.exit("error: rendered config failed validation: providers.vertex.keys is empty")

for k in parsed["providers"]["vertex"]["keys"]:
    vkc = k.get("vertex_key_config") or {}
    if "auth_credentials" in vkc and vkc["auth_credentials"]:
        sys.exit("error: rendered config must not contain static auth_credentials (Workload Identity ADC only)")
    if k.get("value"):
        sys.exit("error: rendered Vertex key value must be empty (Workload Identity ADC only)")
    if not vkc.get("project_id") or not vkc.get("region"):
        sys.exit("error: rendered Vertex key missing project_id or region")
    if float(k.get("weight", 0)) <= 0:
        sys.exit("error: rendered Vertex key weight must be positive")

rendered_key_names = {k["name"] for k in parsed["providers"]["vertex"]["keys"]}
for rule in parsed["governance"].get("routing_rules") or []:
    cel_expr = str(rule.get("cel_expression") or "").strip()
    if not cel_expr:
        sys.exit(f"error: routing rule '{rule.get('id')}' has empty cel_expression")
    if re.search(r"\brequest\.(provider|model)\b", cel_expr):
        sys.exit(
            f"error: routing rule '{rule.get('id')}' uses invalid Bifrost v2.9.0 CEL field selection "
            f"on double variable `request`: {cel_expr}"
        )
    if rule.get("id") == "hugo-router-fast":
        if 'model == "hugo/router-fast"' not in cel_expr:
            sys.exit(f"error: routing rule 'hugo-router-fast' cel_expression must match hugo/router-fast: {cel_expr}")
    elif 'provider == "vertex"' not in cel_expr or "model ==" not in cel_expr:
        sys.exit(f"error: routing rule '{rule.get('id')}' cel_expression must match top-level provider and model: {cel_expr}")
    targets = rule.get("targets") or []
    for t in targets:
        pk = t.get("provider_key_name")
        if pk and pk not in rendered_key_names:
            sys.exit(f"error: routing rule '{rule.get('id')}' references unknown provider_key_name '{pk}'")
    for fb in rule.get("fallbacks") or []:
        if isinstance(fb, dict):
            pk = fb.get("provider_key_name")
            if pk and pk not in rendered_key_names:
                sys.exit(f"error: routing rule '{rule.get('id')}' fallback references unknown provider_key_name '{pk}'")
    total_w = round(sum(float(t.get("weight", 0)) for t in targets), 6)
    if total_w != 1.0:
        sys.exit(f"error: routing rule '{rule.get('id')}' target weights sum to {total_w}, expected 1.0")

if output_path == "-":
    sys.stdout.write(serialized)
else:
    out_dir = os.path.dirname(os.path.abspath(output_path))
    os.makedirs(out_dir, exist_ok=True)
    fd, tmp_path = tempfile.mkstemp(prefix=".bifrost-config.", dir=out_dir)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as fh:
            fh.write(serialized)
        os.replace(tmp_path, output_path)
    except Exception:
        if os.path.exists(tmp_path):
            os.unlink(tmp_path)
        raise
    print(
        f"bifrost-render: wrote {output_path} "
        f"(project={project_id} regions={','.join(active_regions)} models={len(all_enabled_models)} rules={len(routing_rules)})"
    )
PY
