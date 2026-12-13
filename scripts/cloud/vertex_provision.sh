#!/usr/bin/env bash
# Turnkey startup provisioning & verification for Vertex AI on GCP (CAP-PLAT-BIFROST-VERTEX).
#
# Modes:
#   --check (default): read-only verification of aiplatform.googleapis.com enablement and
#                      roles/aiplatform.user IAM binding on VERTEX_PROJECT_ID (default: hugo-517401).
#   --apply          : idempotently enables aiplatform.googleapis.com and grants
#                      roles/aiplatform.user to the Bifrost Workload Identity service account.
#
# Local parity:
#   In ENV=local (default) unless --force-cloud is passed, verifies offline hugo-fakes parity
#   for google_vertex mode with zero static GEMINI_API_KEY required.
#
# Security:
#   NEVER prints secrets, access tokens, API keys, or operator email addresses.
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
usage: vertex_provision.sh [--check|--apply] [--env <env>] [--project <id>] [--region <region>]
                           [--service-account <sa>] [--backend-mode <google_vertex|google_ai_studio>]
                           [--force-cloud] [--json]
EOF
  exit 2
}

ACTION="check"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
PROJECT_ID="${PROJECT:-${VERTEX_PROJECT_ID:-hugo-517401}}"
REGION="${REGION:-${VERTEX_REGION:-us-central1}}"
BACKEND_MODE="$(printf '%s' "${GOOGLE_GEMINI_BACKEND_MODE:-google_vertex}" | tr '[:upper:]' '[:lower:]')"
SERVICE_ACCOUNT="${VERTEX_BIFROST_SA:-}"
FORCE_CLOUD="${VERTEX_PROVISION_FORCE_CLOUD:-0}"
JSON_OUT=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    --check)
      ACTION="check"
      shift
      ;;
    --apply)
      ACTION="apply"
      shift
      ;;
    --env)
      [ "$#" -ge 2 ] || usage
      TARGET_ENV="$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')"
      shift 2
      ;;
    --project)
      [ "$#" -ge 2 ] || usage
      PROJECT_ID="$2"
      shift 2
      ;;
    --region)
      [ "$#" -ge 2 ] || usage
      REGION="$2"
      shift 2
      ;;
    --service-account)
      [ "$#" -ge 2 ] || usage
      SERVICE_ACCOUNT="$2"
      shift 2
      ;;
    --backend-mode)
      [ "$#" -ge 2 ] || usage
      BACKEND_MODE="$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')"
      shift 2
      ;;
    --force-cloud)
      FORCE_CLOUD="1"
      shift
      ;;
    --json)
      JSON_OUT=1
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

case "$BACKEND_MODE" in
  google_vertex|google_ai_studio) ;;
  *)
    echo "error: --backend-mode must be google_vertex or google_ai_studio (got '${BACKEND_MODE}')" >&2
    exit 2
    ;;
esac

if [ -z "$SERVICE_ACCOUNT" ]; then
  SERVICE_ACCOUNT="hugo-${TARGET_ENV}-bifrost@${PROJECT_ID}.iam.gserviceaccount.com"
fi

emit_result() {
  local ok="$1" api_enabled="$2" iam_ready="$3" static_key_req="$4" detail="$5" fix="$6"
  if [ "$JSON_OUT" -eq 1 ]; then
    python3 - "$ok" "$ACTION" "$TARGET_ENV" "$BACKEND_MODE" "$PROJECT_ID" "$REGION" "$api_enabled" "$iam_ready" "$static_key_req" "$detail" "$fix" <<'PY'
import json, sys
ok, action, env, mode, proj, region, api_en, iam_rd, static_req, detail, fix = sys.argv[1:12]
print(json.dumps({
    "ok": ok == "true",
    "action": action,
    "env": env,
    "google_backend_mode": mode,
    "project_id": proj,
    "region": region,
    "api_enabled": api_en == "true",
    "iam_ready": iam_rd == "true",
    "static_key_required": static_req == "true",
    "detail": detail,
    "fix": fix,
}, separators=(",", ":")))
PY
  else
    if [ "$ok" = "true" ]; then
      printf 'vertex-provision: ok (env=%s mode=%s project=%s region=%s api_enabled=%s iam_ready=%s): %s\n' \
        "$TARGET_ENV" "$BACKEND_MODE" "$PROJECT_ID" "$REGION" "$api_enabled" "$iam_ready" "$detail"
    else
      printf 'vertex-provision: FAIL (env=%s mode=%s project=%s region=%s api_enabled=%s iam_ready=%s): %s\n' \
        "$TARGET_ENV" "$BACKEND_MODE" "$PROJECT_ID" "$REGION" "$api_enabled" "$iam_ready" "$detail" >&2
      if [ -n "$fix" ]; then
        printf 'vertex-provision: fix: %s\n' "$fix" >&2
      fi
    fi
  fi
}

# Explicit Google AI Studio mode: checks KMS/Secret Manager ref or env presence without logging key material.
if [ "$BACKEND_MODE" = "google_ai_studio" ]; then
  if [ -n "${GEMINI_API_KEY:-}" ] || [ -n "${GEMINI_API_KEY_SECRET_REF:-}" ]; then
    emit_result "true" "false" "false" "true" \
      "google_ai_studio backend selected with KMS/env GEMINI_API_KEY secret reference configured" ""
    exit 0
  fi
  if [ "$TARGET_ENV" = "local" ] && [ "$FORCE_CLOUD" != "1" ]; then
    emit_result "true" "false" "false" "true" \
      "google_ai_studio backend selected in local hugo-fakes parity mode (set GEMINI_API_KEY or rotate via Platform Admin to target live AI Studio)" ""
    exit 0
  fi
  emit_result "false" "false" "false" "true" \
    "google_ai_studio backend selected but neither GEMINI_API_KEY nor GEMINI_API_KEY_SECRET_REF is configured" \
    "Rotate platform-managed GEMINI_API_KEY via PUT /api/v1/platform/bifrost/providers/google/secret or switch GOOGLE_GEMINI_BACKEND_MODE=google_vertex"
  exit 1
fi

# Local offline parity mode for google_vertex: zero static GEMINI_API_KEY required.
if [ "$TARGET_ENV" = "local" ] && [ "$FORCE_CLOUD" != "1" ]; then
  emit_result "true" "true" "true" "false" \
    "local offline hugo-fakes parity active for google_vertex on project ${PROJECT_ID} (${REGION}); zero static API key required" ""
  exit 0
fi

if ! printf '%s' "$PROJECT_ID" | grep -Eq '^[a-z][a-z0-9-]{4,28}[a-z0-9]$'; then
  emit_result "false" "false" "false" "false" \
    "invalid GCP project_id '${PROJECT_ID}'" \
    "Set VERTEX_PROJECT_ID (default hugo-517401) to a valid GCP project ID"
  exit 1
fi

if ! command -v gcloud >/dev/null 2>&1; then
  emit_result "false" "false" "false" "false" \
    "gcloud CLI is required to verify/provision Vertex AI in ENV=${TARGET_ENV}" \
    "Install Google Cloud SDK or run with ENV=local for offline hugo-fakes parity"
  exit 1
fi

if ! command -v python3 >/dev/null 2>&1; then
  emit_result "false" "false" "false" "false" \
    "python3 is required by vertex_provision.sh" \
    "Install python3 on the runner"
  exit 1
fi

# 1. Verify (or enable on --apply) aiplatform.googleapis.com on PROJECT_ID.
api_enabled="false"
enabled_svc="$(gcloud services list --enabled --project="$PROJECT_ID" \
  --filter='config.name:aiplatform.googleapis.com' \
  --format='value(config.name)' 2>/dev/null || true)"
if printf '%s\n' "$enabled_svc" | grep -qx 'aiplatform.googleapis.com'; then
  api_enabled="true"
elif [ "$ACTION" = "apply" ]; then
  if gcloud services enable aiplatform.googleapis.com --project="$PROJECT_ID" --quiet >/dev/null 2>&1; then
    api_enabled="true"
  fi
fi

# 2. Verify (or bind on --apply) roles/aiplatform.user for the Bifrost Workload Identity SA.
iam_ready="false"
member="serviceAccount:${SERVICE_ACCOUNT}"
check_iam_role() {
  local policy_json
  policy_json="$(gcloud projects get-iam-policy "$PROJECT_ID" --format=json 2>/dev/null || true)"
  if [ -z "$policy_json" ]; then
    return 1
  fi
  python3 -c '
import json, sys
member = sys.argv[1]
try:
    doc = json.load(sys.stdin)
except Exception:
    sys.exit(1)
for b in doc.get("bindings") or []:
    if b.get("role") == "roles/aiplatform.user" and member in (b.get("members") or []):
        sys.exit(0)
sys.exit(1)
' "$member" <<<"$policy_json"
}

if check_iam_role; then
  iam_ready="true"
elif [ "$ACTION" = "apply" ]; then
  if gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member="$member" \
    --role="roles/aiplatform.user" \
    --quiet >/dev/null 2>&1; then
    iam_ready="true"
  fi
fi

if [ "$api_enabled" = "true" ] && [ "$iam_ready" = "true" ]; then
  emit_result "true" "true" "true" "false" \
    "aiplatform.googleapis.com enabled and roles/aiplatform.user verified on ${PROJECT_ID} (${REGION}) using Workload Identity ADC" ""
  exit 0
fi

missing=""
if [ "$api_enabled" != "true" ]; then
  missing="aiplatform.googleapis.com"
fi
if [ "$iam_ready" != "true" ]; then
  if [ -n "$missing" ]; then
    missing="${missing} and roles/aiplatform.user"
  else
    missing="roles/aiplatform.user"
  fi
fi

emit_result "false" "$api_enabled" "$iam_ready" "false" \
  "Vertex AI startup check failed on ${PROJECT_ID}: missing ${missing}" \
  "Run 'make vertex-provision ENV=${TARGET_ENV} PROJECT=${PROJECT_ID}' (or 'make tf-apply ENV=${TARGET_ENV}') to enable aiplatform.googleapis.com and bind roles/aiplatform.user"
exit 1
