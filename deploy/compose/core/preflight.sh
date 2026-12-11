#!/usr/bin/env bash
# Preflight and Compose wiring helpers for the HUGO local stack core.
set -euo pipefail

cmd="${1:-}"
shift || true

gen_hex32() {
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex 32
  elif command -v python3 >/dev/null 2>&1; then
    python3 -c 'import secrets; print(secrets.token_hex(32))'
  else
    od -An -N32 -tx1 /dev/urandom | tr -d ' \n'
    printf '\n'
  fi
}

cmd_check_docker() {
  if ! command -v docker >/dev/null 2>&1; then
    echo "ERROR: docker CLI not found on PATH; install Docker and retry 'make up'" >&2
    exit 1
  fi
  if ! docker info >/dev/null 2>&1; then
    echo "ERROR: Docker daemon is not reachable; start Docker and retry 'make up'" >&2
    exit 1
  fi
  if ! docker compose version >/dev/null 2>&1; then
    echo "ERROR: Docker Compose v2 ('docker compose') is not available; install docker-compose-v2 and retry" >&2
    exit 1
  fi
}

cmd_ensure_env() {
  local root="${1:?usage: preflight.sh ensure-env <repo_root>}"
  local example="$root/config/local.env.example"
  local target="$root/config/local.env"

  if [ -f "$target" ]; then
    return 0
  fi
  if [ ! -f "$example" ]; then
    echo "ERROR: missing $example" >&2
    exit 1
  fi

  local tmp
  tmp="$(mktemp "$root/config/.local.env.XXXXXX")"
  chmod 600 "$tmp"

  local line secret
  while IFS= read -r line || [ -n "$line" ]; do
    while [[ "$line" == *"__GENERATE_HEX32__"* ]]; do
      secret="$(gen_hex32)"
      line="${line/__GENERATE_HEX32__/$secret}"
    done
    printf '%s\n' "$line" >>"$tmp"
  done <"$example"

  mv "$tmp" "$target"
  echo "Generated config/local.env from config/local.env.example with fresh local secrets."
}

cmd_check_port() {
  local port="${1:-443}"
  local project="${2:-hugo}"

  # Allow idempotent `make up` when HUGO's own running caddy container already owns the port.
  local caddy_cid ports_json
  caddy_cid="$(docker ps \
    --filter "label=com.docker.compose.project=${project}" \
    --filter "label=com.docker.compose.service=caddy" \
    --filter "status=running" \
    -q | head -n1 || true)"
  if [ -n "$caddy_cid" ]; then
    ports_json="$(docker inspect --format '{{json .NetworkSettings.Ports}}' "$caddy_cid" 2>/dev/null || true)"
    if printf '%s' "$ports_json" | grep -q "\"HostPort\":\"${port}\""; then
      return 0
    fi
  fi

  local in_use=0
  local holder=""
  local ss_out=""
  local lsof_out=""

  if command -v ss >/dev/null 2>&1; then
    ss_out="$(ss -H -tlnp "sport = :${port}" 2>/dev/null || true)"
    if [ -n "$ss_out" ]; then
      in_use=1
      if ! printf '%s' "$ss_out" | grep -q 'users:(('; then
        local sudo_ss=""
        sudo_ss="$(sudo -n ss -H -tlnp "sport = :${port}" 2>/dev/null || true)"
        if [ -n "$sudo_ss" ]; then
          ss_out="$sudo_ss"
        fi
      fi
      holder="$(printf '%s\n' "$ss_out" | sed -nE 's/.*users:\(\("([^"]+)",pid=([0-9]+).*/\1 (pid \2)/p' | sort -u | paste -sd ', ' -)"
    fi
  fi

  if [ -z "$holder" ] && command -v lsof >/dev/null 2>&1; then
    lsof_out="$(lsof -nP -iTCP:"${port}" -sTCP:LISTEN 2>/dev/null | awk 'NR>1 {print $1 " (pid " $2 ")"}' | sort -u | paste -sd ', ' - || true)"
    if [ -z "$lsof_out" ]; then
      lsof_out="$(sudo -n lsof -nP -iTCP:"${port}" -sTCP:LISTEN 2>/dev/null | awk 'NR>1 {print $1 " (pid " $2 ")"}' | sort -u | paste -sd ', ' - || true)"
    fi
    if [ -n "$lsof_out" ]; then
      in_use=1
      holder="$lsof_out"
    fi
  fi

  local docker_holder=""
  if command -v docker >/dev/null 2>&1; then
    docker_holder="$(docker ps --format '{{.Names}}\t{{.Ports}}' 2>/dev/null | awk -F'\t' -v p=":${port}->" 'index($2, p) > 0 {print $1}' | paste -sd ', ' - || true)"
    if [ -n "$docker_holder" ]; then
      in_use=1
    fi
  fi

  if [ "$in_use" -eq 1 ]; then
    local detail=""
    if [ -n "$holder" ] && [ -n "$docker_holder" ]; then
      detail="${holder} [docker container: ${docker_holder}]"
    elif [ -n "$holder" ]; then
      detail="${holder}"
    elif [ -n "$docker_holder" ]; then
      detail="docker container ${docker_holder}"
    else
      detail="unknown process (run 'sudo ss -tlnp sport = :${port}' to inspect)"
    fi
    printf 'ERROR: port %s is already in use by %s; stop that process before running '\''make up'\''\n' "$port" "$detail" >&2
    exit 1
  fi
}

cmd_render_includes() {
  local root="${1:?usage: preflight.sh render-includes <repo_root> [services_dir]}"
  local services_dir="${2:-$root/deploy/compose/services.d}"
  local fallback="$root/deploy/compose/core/empty.yaml"

  if [ ! -d "$services_dir" ]; then
    printf '%s\n' "$fallback"
    return 0
  fi

  local files=()
  local f
  while IFS= read -r f; do
    [ -n "$f" ] && files+=("$f")
  done < <(find "$services_dir" -maxdepth 1 -type f \( -name '*.yaml' -o -name '*.yml' \) | LC_ALL=C sort)

  if [ "${#files[@]}" -eq 0 ]; then
    printf '%s\n' "$fallback"
    return 0
  fi

  local key_hash
  key_hash="$(printf '%s:%s' "$root" "$services_dir" | sha256sum | awk '{print substr($1, 1, 16)}')"
  local out="${TMPDIR:-/tmp}/hugo-compose-services-${key_hash}.yaml"
  local tmp
  tmp="$(mktemp "${TMPDIR:-/tmp}/hugo-compose-services.XXXXXX")"

  {
    echo "# Auto-generated by deploy/compose/core/preflight.sh from deploy/compose/services.d/*.yaml"
    echo "include:"
    for f in "${files[@]}"; do
      printf '  - path: %s\n' "$f"
    done
  } >"$tmp"

  if [ -f "$out" ] && cmp -s "$tmp" "$out"; then
    rm -f "$tmp"
  else
    mv "$tmp" "$out"
  fi

  printf '%s\n' "$out"
}

cmd_routes_dir() {
  local root="${1:?usage: preflight.sh routes-dir <repo_root>}"
  if [ -d "$root/deploy/compose/routes.d" ]; then
    printf '%s\n' "$root/deploy/compose/routes.d"
  else
    printf '%s\n' "$root/deploy/compose/core/routes.empty.d"
  fi
}

case "$cmd" in
  check-docker)    cmd_check_docker "$@" ;;
  ensure-env)      cmd_ensure_env "$@" ;;
  check-port)      cmd_check_port "$@" ;;
  render-includes) cmd_render_includes "$@" ;;
  routes-dir)      cmd_routes_dir "$@" ;;
  *)
    echo "usage: preflight.sh <check-docker|ensure-env|check-port|render-includes|routes-dir> [args...]" >&2
    exit 2
    ;;
esac
