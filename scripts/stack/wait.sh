#!/usr/bin/env bash
# Waits for every container in a HUGO Compose project to report healthy
# within a configurable budget (default 120 s) and prints the first failing service.
set -euo pipefail

PROJECT="${COMPOSE_PROJECT_NAME:-hugo}"
TIMEOUT="${WAIT_TIMEOUT:-120}"
INTERVAL="${WAIT_INTERVAL:-1}"

usage() {
  echo "usage: scripts/stack/wait.sh [--project <name>] [--timeout <seconds>]" >&2
  exit 2
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --project|-p)
      PROJECT="${2:-}"
      [ -n "$PROJECT" ] || usage
      shift 2
      ;;
    --timeout|-t)
      TIMEOUT="${2:-}"
      [ -n "$TIMEOUT" ] || usage
      shift 2
      ;;
    --help|-h)
      usage
      ;;
    *)
      usage
      ;;
  esac
done

report_failure() {
  local svc="$1"
  local cid="$2"
  local reason="$3"

  printf 'ERROR: first failing service: %s (%s)\n' "$svc" "$reason" >&2
  local last_health=""
  last_health="$(docker inspect --format '{{if .State.Health}}{{range .State.Health.Log}}{{.Output}}{{end}}{{end}}' "$cid" 2>/dev/null | tail -n 10 || true)"
  if [ -n "$last_health" ]; then
    printf '  healthcheck output:\n%s\n' "$last_health" >&2
  fi
  printf '  recent logs (%s):\n' "$svc" >&2
  docker logs --tail 20 "$cid" >&2 || true
}

deadline=$(( $(date +%s) + TIMEOUT ))

while true; do
  containers=()
  while IFS= read -r line; do
    [ -n "$line" ] && containers+=("$line")
  done < <(
    docker ps -a \
      --filter "label=com.docker.compose.project=${PROJECT}" \
      --format '{{.Label "com.docker.compose.service"}} {{.ID}}' |
      LC_ALL=C sort
  )

  if [ "${#containers[@]}" -eq 0 ]; then
    printf 'ERROR: no containers found for compose project "%s"\n' "$PROJECT" >&2
    exit 1
  fi

  total="${#containers[@]}"
  ready=0
  pending_svcs=()
  first_pending_svc=""
  first_pending_cid=""
  first_pending_reason=""
  healthy_names=()

  for entry in "${containers[@]}"; do
    svc="${entry%% *}"
    cid="${entry#* }"

    state_line="$(docker inspect --format '{{.State.Status}}|{{.State.ExitCode}}|{{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}}' "$cid" 2>/dev/null || printf 'missing|1|none')"
    IFS='|' read -r status exit_code health <<<"$state_line"

    if [ "$health" = "healthy" ]; then
      ready=$((ready + 1))
      healthy_names+=("$svc")
    elif [ "$health" = "unhealthy" ]; then
      report_failure "$svc" "$cid" "health=unhealthy status=${status}"
      exit 1
    elif [ "$health" = "none" ] && [ "$status" = "running" ]; then
      ready=$((ready + 1))
      healthy_names+=("$svc")
    elif [ "$health" = "none" ] && [ "$status" = "exited" ] && [ "$exit_code" = "0" ]; then
      ready=$((ready + 1))
      healthy_names+=("${svc}(done)")
    elif [ "$status" = "exited" ] || [ "$status" = "dead" ] || [ "$status" = "restarting" ]; then
      report_failure "$svc" "$cid" "status=${status} exit_code=${exit_code} health=${health}"
      exit 1
    else
      pending_svcs+=("${svc}(${status}/${health})")
      if [ -z "$first_pending_svc" ]; then
        first_pending_svc="$svc"
        first_pending_cid="$cid"
        first_pending_reason="status=${status} health=${health} after ${TIMEOUT}s"
      fi
    fi
  done

  if [ "$ready" -eq "$total" ]; then
    joined="$(printf '%s\n' "${healthy_names[@]}" | paste -sd ',' - | sed 's/,/, /g')"
    printf 'stack ready: %d/%d services healthy (%s)\n' "$ready" "$total" "$joined"
    exit 0
  fi

  now="$(date +%s)"
  if [ "$now" -ge "$deadline" ]; then
    report_failure "$first_pending_svc" "$first_pending_cid" "$first_pending_reason"
    printf 'ERROR: timed out after %ds waiting for services: %s\n' "$TIMEOUT" "${pending_svcs[*]}" >&2
    exit 1
  fi

  sleep "$INTERVAL"
done
