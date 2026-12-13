#!/usr/bin/env bash
# Clean-log verification gate for local Docker logs and cloud Google Logging.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
TARGET_PROJECT="${OTEL_GCP_PROJECT_ID:-${PROJECT:-${GCP_PROJECT:-${GCP_PROJECT_ID:-${GCP_CI_PROJECT_ID:-${GOOGLE_CLOUD_PROJECT:-${CLOUDSDK_CORE_PROJECT:-${PROJECT_ID:-${VERTEX_PROJECT_ID:-}}}}}}}}}"

emit_check() {
  local id="$1" ok="$2" status="$3" detail="$4" fix="$5"
  python3 - "$id" "$ok" "$status" "$detail" "$fix" <<'PY'
import json, re, sys
cid, ok_raw, status, detail, fix = sys.argv[1:6]
detail_clean = re.sub(r"\x1b\[[0-9;]*[a-zA-Z]", "", detail)
detail_clean = re.sub(r"[\r\n\t]+", " ", detail_clean)
detail_clean = re.sub(r"[\x00-\x1f\x7f]", "", detail_clean).strip()
print(json.dumps({
    "id": cid,
    "ok": ok_raw == "true",
    "status": status,
    "detail": detail_clean,
    "fix": fix,
}, separators=(",", ":")))
PY
}

cmd=(python3 "$REPO_ROOT/scripts/stack/clean_logs_check.py" --env "$TARGET_ENV")
if [ "$TARGET_ENV" != "local" ] && [ -n "$TARGET_PROJECT" ]; then
  cmd+=(--project "$TARGET_PROJECT")
fi

output="$(
  ENV="$TARGET_ENV" HUGO_ENV="$TARGET_ENV" GCLOUD_BIN="${GCLOUD_BIN:-gcloud}" DOCKER_BIN="${DOCKER_BIN:-docker}" \
    "${cmd[@]}" 2>&1
)" || rc=$?
rc="${rc:-0}"

if [ "$rc" -eq 0 ]; then
  emit_check "clean-logs" "true" "ok" "$output" ""
elif [ "$rc" -eq 1 ]; then
  emit_check "clean-logs" "false" "findings" "$output" "Run 'python3 scripts/stack/clean_logs_check.py --env $TARGET_ENV' and resolve every unexpected WARN / ERROR before re-running make ready."
else
  emit_check "clean-logs" "false" "error" "$output" "Run 'python3 scripts/stack/clean_logs_check.py --env $TARGET_ENV' and fix the log-collection or allowlist error before re-running make ready."
fi

[ "$rc" -eq 0 ]
