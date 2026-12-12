#!/usr/bin/env bash
# Clean-log verification gate for local Docker logs and cloud Google Logging.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TARGET_ENV="${ENV:-${HUGO_ENV:-local}}"
TARGET_PROJECT="${OTEL_GCP_PROJECT_ID:-${PROJECT:-${GCP_PROJECT:-${GCP_PROJECT_ID:-${GCP_CI_PROJECT_ID:-${GOOGLE_CLOUD_PROJECT:-${CLOUDSDK_CORE_PROJECT:-${PROJECT_ID:-${VERTEX_PROJECT_ID:-}}}}}}}}}"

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

cmd=(python3 "$REPO_ROOT/scripts/stack/clean_logs_check.py" --env "$TARGET_ENV")
if [ -n "$TARGET_PROJECT" ]; then
  cmd+=(--project "$TARGET_PROJECT")
fi

output="$(
  ENV="$TARGET_ENV" HUGO_ENV="$TARGET_ENV" GCLOUD_BIN="${GCLOUD_BIN:-gcloud}" \
    "${cmd[@]}" 2>&1
)" || rc=$?
rc="${rc:-0}"

if [ "$rc" -eq 0 ]; then
  emit_check "clean-logs" "true" "ok" "$output" ""
else
  emit_check "clean-logs" "false" "error" "$output" "Run 'python3 scripts/stack/clean_logs_check.py --env $TARGET_ENV' and resolve every unexpected WARN / ERROR before re-running make ready."
fi

[ "$rc" -eq 0 ]
