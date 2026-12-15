#!/usr/bin/env bash
# Discover and enable Vertex AI Model Garden publisher models per region, writing vertex-models.json.
# - Managed serverless Google models (gemini-*, text-embedding-*, gemini-embedding-*,
#   multimodalembedding*, imagen-*, veo-*, chirp*) are enabled by default; open-weight /
#   deployment-only Model Garden entries (gemma*, codegemma*, t5*, bert*, etc.) and
#   deprecated models are classified `unavailable` rather than serverless `enabled`.
# - Partner models (e.g. anthropic, meta, mistralai) check and attempt enablement via the
#   project-level Model Garden EULA endpoints:
#     POST /v1beta1/projects/{project}/modelGardenEula:check
#     POST /v1beta1/projects/{project}/modelGardenEula:accept
#   If one-time terms acceptance is required and refused by the API, the model is recorded as
#   `needs_terms` with the exact GCP Console Model Garden URL and the install continues (AC-2).
# - Never prints access tokens, secrets, or user emails (neverLog).
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
usage: vertex_models.sh --project <gcp-project-id> [options]

Options:
  --project <id>         GCP project ID (or PROJECT / VERTEX_PROJECT_ID)
  --quota-project <id>   GCP quota project ID for x-goog-user-project (default: --project)
  --regions <csv>        Comma-separated Vertex regions (default: global,us-central1)
  --publishers <csv>     Comma-separated publishers (default: google,anthropic,meta,mistralai)
  --output <path>        Output JSON path (default: vertex-models.json)
  --api-base <url>       Override Vertex API base URL (supports {region} placeholder; for tests)
  --impersonate-sa <sa>  Service account email to impersonate with gcloud
  --no-impersonate       Disable default hugo-installer@<project> impersonation
EOF
  exit 2
}

PROJECT_ID="${PROJECT:-${VERTEX_PROJECT_ID:-}}"
QUOTA_PROJECT_ID="${VERTEX_QUOTA_PROJECT_ID:-${GOOGLE_CLOUD_QUOTA_PROJECT:-}}"
DEFAULT_REGION="${REGION:-us-central1}"
if [ "$DEFAULT_REGION" = "global" ]; then
  DEFAULT_REGIONS="global,us-central1"
else
  DEFAULT_REGIONS="global,${DEFAULT_REGION}"
fi
REGIONS="${VERTEX_REGIONS:-$DEFAULT_REGIONS}"
PUBLISHERS="${VERTEX_PUBLISHERS:-google,anthropic,meta,mistralai}"
OUTPUT_PATH="${VERTEX_MODELS_OUT:-vertex-models.json}"
API_BASE="${VERTEX_API_BASE:-}"
IMPERSONATE_SA="${VERTEX_IMPERSONATE_SA:-${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}}"
USE_IMPERSONATION="${VERTEX_USE_IMPERSONATION:-1}"
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --project)
      [ "$#" -ge 2 ] || usage
      PROJECT_ID="$2"
      shift 2
      ;;
    --quota-project)
      [ "$#" -ge 2 ] || usage
      QUOTA_PROJECT_ID="$2"
      shift 2
      ;;
    --regions)
      [ "$#" -ge 2 ] || usage
      REGIONS="$2"
      shift 2
      ;;
    --publishers)
      [ "$#" -ge 2 ] || usage
      PUBLISHERS="$2"
      shift 2
      ;;
    --output)
      [ "$#" -ge 2 ] || usage
      OUTPUT_PATH="$2"
      shift 2
      ;;
    --api-base)
      [ "$#" -ge 2 ] || usage
      API_BASE="$2"
      shift 2
      ;;
    --impersonate-sa)
      [ "$#" -ge 2 ] || usage
      IMPERSONATE_SA="$2"
      USE_IMPERSONATION="1"
      shift 2
      ;;
    --no-impersonate)
      USE_IMPERSONATION="0"
      IMPERSONATE_SA=""
      shift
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

if [ -z "$PROJECT_ID" ]; then
  echo "error: --project (or PROJECT / VERTEX_PROJECT_ID) is required" >&2
  usage
fi

if [[ ! "$PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: invalid project ID '${PROJECT_ID}'" >&2
  exit 2
fi

QUOTA_PROJECT_ID="${QUOTA_PROJECT_ID:-$PROJECT_ID}"
if [[ ! "$QUOTA_PROJECT_ID" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: invalid quota project ID '${QUOTA_PROJECT_ID}'" >&2
  exit 2
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 is required by vertex_models.sh" >&2
  exit 1
fi

# Resolve access token without logging or passing it on process argv.
ACCESS_TOKEN="${VERTEX_ACCESS_TOKEN:-}"
if [ -z "$ACCESS_TOKEN" ]; then
  if [ -z "$API_BASE" ] || [ "${VERTEX_USE_GCLOUD:-0}" = "1" ]; then
    if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
      echo "error: ${GCLOUD_BIN} not found on PATH; install Google Cloud SDK or set VERTEX_ACCESS_TOKEN" >&2
      exit 1
    fi
    gcloud_args=(auth print-access-token)
    if [ "$USE_IMPERSONATION" = "1" ]; then
      if [ -z "$IMPERSONATE_SA" ]; then
        IMPERSONATE_SA="hugo-installer@${PROJECT_ID}.iam.gserviceaccount.com"
      fi
      gcloud_args+=("--impersonate-service-account=${IMPERSONATE_SA}")
    fi
    if ! ACCESS_TOKEN="$("$GCLOUD_BIN" "${gcloud_args[@]}" 2>/dev/null)"; then
      echo "error: failed to acquire GCP access token via gcloud (check installer impersonation and roles/iam.serviceAccountTokenCreator)" >&2
      exit 1
    fi
    ACCESS_TOKEN="$(printf '%s' "$ACCESS_TOKEN" | tr -d '\r\n')"
    if [ -z "$ACCESS_TOKEN" ]; then
      echo "error: gcloud auth print-access-token returned an empty token" >&2
      exit 1
    fi
  fi
fi

export _HUGO_VERTEX_TOKEN="$ACCESS_TOKEN"
trap 'unset _HUGO_VERTEX_TOKEN ACCESS_TOKEN' EXIT

python3 - "$PROJECT_ID" "$QUOTA_PROJECT_ID" "$REGIONS" "$PUBLISHERS" "$OUTPUT_PATH" "$API_BASE" <<'PY'
import datetime
import json
import os
import re
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request

project_id, quota_project_id, regions_csv, publishers_csv, output_path, api_base = sys.argv[1:7]
token = os.environ.get("_HUGO_VERTEX_TOKEN", "")
timeout_sec = float(os.environ.get("VERTEX_HTTP_TIMEOUT", "15"))

regions = [r.strip() for r in regions_csv.split(",") if r.strip()]
publishers = [p.strip().lower() for p in publishers_csv.split(",") if p.strip()]

if not regions:
    sys.exit("error: at least one region is required")
if not publishers:
    sys.exit("error: at least one publisher is required")

region_re = re.compile(r"^(global|[a-z]+-[a-z]+[0-9]+)$")
pub_re = re.compile(r"^[a-z0-9-]+$")

for r in regions:
    if not region_re.match(r):
        sys.exit(f"error: invalid region '{r}'")
for p in publishers:
    if not pub_re.match(p):
        sys.exit(f"error: invalid publisher '{p}'")

# Managed proprietary Google serverless families that expose Vertex AI serverless prediction
# endpoints without manual Vertex Endpoint deployment. Open-weight Google entries (gemma*,
# codegemma*, paligemma*, shieldgemma*, medgemma*, txgemma*, t5*, bert*, etc.) require
# dedicated endpoint deployment and must NOT be classified as serverless `enabled`.
GOOGLE_SERVERLESS_PREFIXES = (
    "gemini-",
    "text-embedding-",
    "text-multilingual-embedding-",
    "gemini-embedding-",
    "multimodalembedding",
    "imagen-",
    "veo-",
    "chirp",
)

PROPRIETARY_OPEN_SOURCE_CATEGORIES = (
    "",
    "PROPRIETARY",
    "OPEN_SOURCE_CATEGORY_UNSPECIFIED",
)


def region_base_url(region: str) -> str:
    if api_base:
        base = api_base.rstrip("/")
        if "{region}" in base:
            return base.replace("{region}", region)
        return base
    if region == "global":
        return "https://aiplatform.googleapis.com"
    return f"https://{region}-aiplatform.googleapis.com"


def eula_base_url() -> str:
    # ModelGardenService exposes project-level EULA methods on the global endpoint:
    #   POST https://aiplatform.googleapis.com/v1beta1/projects/{project}/modelGardenEula:check
    #   POST https://aiplatform.googleapis.com/v1beta1/projects/{project}/modelGardenEula:accept
    if api_base:
        base = api_base.rstrip("/")
        if "{region}" in base:
            return base.replace("{region}", "global")
        return base
    return "https://aiplatform.googleapis.com"


def http_json(method: str, url: str, region: str, payload=None):
    headers = {
        "Accept": "application/json",
        "x-goog-user-project": quota_project_id,
    }
    if token:
        headers["Authorization"] = f"Bearer {token}"
    if api_base:
        headers["X-Hugo-Vertex-Region"] = region
    data = None
    if payload is not None:
        data = json.dumps(payload).encode("utf-8")
        headers["Content-Type"] = "application/json"

    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout_sec) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            body = json.loads(raw) if raw.strip() else {}
            return resp.status, body, raw
    except urllib.error.HTTPError as err:
        raw = err.read().decode("utf-8", errors="replace") if err.fp else ""
        try:
            body = json.loads(raw) if raw.strip() else {}
        except Exception:
            body = {"raw": raw}
        return err.code, body, raw
    except urllib.error.URLError as err:
        return 0, {"error": {"message": str(err.reason)}}, str(err.reason)


def infer_family(publisher: str, model_id: str, explicit_family=None) -> str:
    if isinstance(explicit_family, str) and explicit_family.strip():
        return explicit_family.strip().lower()
    m = model_id.lower()
    if "embedding" in m:
        return "embedding"
    if publisher == "google":
        if m.startswith("gemini"):
            return "gemini"
        if m.startswith("imagen"):
            return "imagen"
        if m.startswith("veo"):
            return "veo"
        if "gemma" in m:
            return "gemma"
        if m.startswith("chirp"):
            return "chirp"
        return "google"
    if publisher == "anthropic":
        return "claude" if m.startswith("claude") else "anthropic"
    if publisher == "meta":
        return "llama" if "llama" in m else "meta"
    if publisher == "mistralai":
        return "mistral" if (m.startswith("mistral") or m.startswith("codestral") or m.startswith("mixtral") or m.startswith("ministral")) else "mistralai"
    return publisher


def extract_model_id(item: dict, fallback_publisher: str):
    name = str(item.get("name") or "")
    pub = fallback_publisher
    model_id = str(item.get("modelId") or "").strip()
    m = re.match(r"^publishers/([^/]+)/models/([^/]+)$", name)
    if m:
        pub = m.group(1).lower()
        if not model_id:
            model_id = m.group(2)
    elif not model_id and name:
        model_id = name.rsplit("/", 1)[-1]
    return pub, model_id


def console_model_url(publisher: str, model_id: str) -> str:
    return (
        f"https://console.cloud.google.com/vertex-ai/publishers/"
        f"{urllib.parse.quote(publisher, safe='')}/model-garden/"
        f"{urllib.parse.quote(model_id, safe='')}?project={urllib.parse.quote(project_id, safe='')}"
    )


def extract_console_override(body: dict) -> str:
    if not isinstance(body, dict):
        return ""
    err_obj = body.get("error") if isinstance(body.get("error"), dict) else {}
    url_override = str(body.get("console_url") or err_obj.get("console_url") or "").strip()
    if url_override.startswith("https://console.cloud.google.com/"):
        return url_override
    return ""


def is_google_managed_serverless(model_id: str, item: dict) -> bool:
    low = model_id.lower()
    if low.startswith(("hf-", "huggingface-", "gemini-1.0")):
        return False
    if item.get("openWeight") is True or item.get("huggingFace"):
        return False
    open_source_category = str(item.get("openSourceCategory") or "").strip().upper()
    if open_source_category not in PROPRIETARY_OPEN_SOURCE_CATEGORIES:
        return False
    return low.startswith(GOOGLE_SERVERLESS_PREFIXES)


def is_partner_serverless_candidate(publisher: str, model_id: str, item: dict) -> bool:
    low = model_id.lower()
    if low.startswith(("hf-", "huggingface-")):
        return False
    if item.get("openWeight") is True or item.get("huggingFace"):
        return False
    # On Vertex AI Model Garden, Meta lists both self-deployed open-weight weights (e.g. llama3)
    # and serverless Model-as-a-Service endpoints (`*-maas`, e.g. llama-3.3-70b-instruct-maas).
    if publisher == "meta" and not low.endswith("-maas"):
        return False
    return True


def looks_like_no_eula_required(status_code: int, body: dict, raw: str) -> bool:
    if status_code not in (200, 400):
        return False
    text = raw.lower()
    return any(
        phrase in text
        for phrase in (
            "does not require eula",
            "no eula required",
            "does not have a eula",
            "eula is not required",
        )
    )


def looks_like_terms_error(status_code: int, body: dict, raw: str) -> bool:
    if status_code == 412:
        return True
    err_obj = body.get("error") if isinstance(body, dict) else {}
    err_status = str((err_obj or {}).get("status") or "").upper()
    text = f"{err_status} {raw}".lower()
    if err_status in ("FAILED_PRECONDITION", "NEEDS_TERMS"):
        return True
    terms_keywords = (
        "eula",
        "terms",
        "agreement",
        "accept",
        "model garden",
        "marketplace",
        "license",
        "one-time",
        "console",
        "enablement requires",
        "not accepted",
    )
    if status_code in (400, 403, 409) and any(k in text for k in terms_keywords):
        return True
    return False


def looks_like_unavailable(status_code: int, body: dict, raw: str) -> bool:
    if status_code in (404, 501):
        return True
    err_obj = body.get("error") if isinstance(body, dict) else {}
    err_status = str((err_obj or {}).get("status") or "").upper()
    text = f"{err_status} {raw}".lower()
    if err_status in ("NOT_FOUND", "UNIMPLEMENTED", "UNAVAILABLE"):
        return True
    unavail_keywords = ("not available", "unsupported region", "deprecated", "does not exist", "not found")
    return any(k in text for k in unavail_keywords)


eula_base = eula_base_url()
eula_check_url = f"{eula_base}/v1beta1/projects/{urllib.parse.quote(project_id, safe='')}/modelGardenEula:check"
eula_accept_url = f"{eula_base}/v1beta1/projects/{urllib.parse.quote(project_id, safe='')}/modelGardenEula:accept"
eula_cache = {}


def check_or_accept_partner_eula(publisher: str, model_id: str, region: str):
    cache_key = (publisher, model_id)
    if cache_key in eula_cache:
        return eula_cache[cache_key]

    payload = {"publisherModel": f"publishers/{publisher}/models/{model_id}"}
    ccode, cbody, craw = http_json("POST", eula_check_url, region, payload=payload)

    if 200 <= ccode < 300:
        if isinstance(cbody, dict) and cbody.get("publisherModelEulaAcked") is True:
            result = ("enabled", "")
            eula_cache[cache_key] = result
            return result
    elif looks_like_no_eula_required(ccode, cbody, craw):
        result = ("enabled", "")
        eula_cache[cache_key] = result
        return result
    elif looks_like_terms_error(ccode, cbody, craw):
        result = ("needs_terms", extract_console_override(cbody) or console_model_url(publisher, model_id))
        eula_cache[cache_key] = result
        return result

    # Not yet acknowledged (or :check returned 404 for no prior acceptance record):
    # attempt project-level Model Garden EULA acceptance.
    ecode, ebody, eraw = http_json("POST", eula_accept_url, region, payload=payload)
    if 200 <= ecode < 300:
        if isinstance(ebody, dict) and (
            ebody.get("publisherModelEulaAcked") is False
            or ("publisherModel" in ebody and ebody.get("publisherModelEulaAcked") is not True)
        ):
            result = ("needs_terms", extract_console_override(ebody) or console_model_url(publisher, model_id))
        else:
            result = ("enabled", "")
    elif looks_like_no_eula_required(ecode, ebody, eraw):
        result = ("enabled", "")
    elif looks_like_terms_error(ecode, ebody, eraw):
        result = ("needs_terms", extract_console_override(ebody) or console_model_url(publisher, model_id))
    elif looks_like_unavailable(ecode, ebody, eraw):
        result = ("unavailable", "")
    else:
        # Never block the install on a partner model enablement refusal (AC-2).
        result = ("needs_terms", extract_console_override(ebody) or console_model_url(publisher, model_id))

    eula_cache[cache_key] = result
    return result


discovered = []
seen_keys = set()

for region in regions:
    base = region_base_url(region)
    for publisher in publishers:
        page_token = ""
        while True:
            params = {"pageSize": "200"}
            if page_token:
                params["pageToken"] = page_token
            list_url = f"{base}/v1beta1/publishers/{urllib.parse.quote(publisher, safe='')}/models?{urllib.parse.urlencode(params)}"
            code, body, raw = http_json("GET", list_url, region)
            if code == 0:
                sys.exit(f"error: failed to reach Vertex Model Garden endpoint for region '{region}' publisher '{publisher}'")
            if code in (401, 403):
                if publisher == "google":
                    sys.exit(
                        f"error: Vertex Model Garden list refused with HTTP {code} for project '{project_id}' "
                        f"in region '{region}' (verify aiplatform.googleapis.com is enabled and installer/caller has Vertex permissions)"
                    )
                break
            if code == 404:
                break
            if code < 200 or code >= 300:
                if publisher == "google":
                    sys.exit(f"error: Vertex Model Garden list returned HTTP {code} for publisher 'google' in region '{region}'")
                break

            items = body.get("publisherModels") or body.get("models") or []
            for item in items:
                if not isinstance(item, dict):
                    continue
                pub, model_id = extract_model_id(item, publisher)
                if not model_id:
                    continue
                dedup_key = (pub, model_id, region)
                if dedup_key in seen_keys:
                    continue
                seen_keys.add(dedup_key)

                family = infer_family(pub, model_id, item.get("family"))
                supported_regions = item.get("supportedRegions") or item.get("regions") or []
                launch_stage = str(item.get("launchStage") or "").upper()
                explicit_status = str(item.get("status") or "").lower()
                available_flag = item.get("available")

                entry = {
                    "model": model_id,
                    "publisher": pub,
                    "family": family,
                    "region": region,
                    "status": "unavailable",
                }

                if (
                    available_flag is False
                    or launch_stage in ("DEPRECATED", "RETIRED")
                    or explicit_status in ("unavailable", "requires_deployment")
                    or (isinstance(supported_regions, list) and len(supported_regions) > 0 and region not in supported_regions)
                ):
                    entry["status"] = "unavailable"
                elif pub == "google":
                    # Only managed proprietary serverless Google models enter `enabled`;
                    # open-weight / deployment-only Model Garden entries remain `unavailable`.
                    if is_google_managed_serverless(model_id, item):
                        entry["status"] = "enabled"
                    else:
                        entry["status"] = "unavailable"
                else:
                    if not is_partner_serverless_candidate(pub, model_id, item):
                        entry["status"] = "unavailable"
                    else:
                        status, c_url = check_or_accept_partner_eula(pub, model_id, region)
                        entry["status"] = status
                        if status == "needs_terms" and c_url:
                            entry["console_url"] = c_url

                discovered.append(entry)

            page_token = str(body.get("nextPageToken") or "").strip()
            if not page_token:
                break

# Deterministic ordering: Google first-party first, then publisher, region order, model name.
region_rank = {r: idx for idx, r in enumerate(regions)}
discovered.sort(
    key=lambda x: (
        0 if x["publisher"] == "google" else 1,
        x["publisher"],
        region_rank.get(x["region"], 999),
        x["model"],
    )
)

source_epoch = os.environ.get("SOURCE_DATE_EPOCH", "").strip()
if source_epoch.isdigit():
    generated_at = datetime.datetime.fromtimestamp(int(source_epoch), tz=datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")
else:
    generated_at = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

enabled_count = sum(1 for m in discovered if m["status"] == "enabled")
needs_terms_count = sum(1 for m in discovered if m["status"] == "needs_terms")
unavailable_count = sum(1 for m in discovered if m["status"] == "unavailable")

doc = {
    "project_id": project_id,
    "quota_project_id": quota_project_id,
    "regions": regions,
    "generated_at": generated_at,
    "summary": {
        "total": len(discovered),
        "enabled": enabled_count,
        "needs_terms": needs_terms_count,
        "unavailable": unavailable_count,
    },
    "models": discovered,
}

out_dir = os.path.dirname(os.path.abspath(output_path))
os.makedirs(out_dir, exist_ok=True)
fd, tmp_path = tempfile.mkstemp(prefix=".vertex-models.", dir=out_dir)
try:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(doc, fh, indent=2)
        fh.write("\n")
    os.replace(tmp_path, output_path)
except Exception:
    if os.path.exists(tmp_path):
        os.unlink(tmp_path)
    raise

print(
    f"vertex-models: wrote {output_path} "
    f"(total={len(discovered)} enabled={enabled_count} needs_terms={needs_terms_count} unavailable={unavailable_count})"
)
for m in discovered:
    if m["status"] == "needs_terms":
        print(f"vertex-models: needs_terms {m['publisher']}/{m['model']} ({m['region']}) -> {m['console_url']}")
PY
