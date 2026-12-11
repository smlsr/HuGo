#!/usr/bin/env bash
# Core readiness checks for HUGO (INF-READY; docs/spec/INFRA.md):
#   ingress, postgres, redis, bucket-blobs, bucket-releases, bucket-plugins,
#   mail, migrations, secrets, token-mint.
#
# Emits one JSON check object per line conforming to scripts/ready/schema.json:
#   { "id", "ok", "status", "detail", "fix" }
set -euo pipefail

# A `set -e` abort inside a check leaves a stderr line naming it, so ready.sh reports the checks
# that never ran instead of a clean exit 1.
_core_check="setup"
_core_done=0
export PYTHONDONTWRITEBYTECODE=1

SCRIPT_REAL="$(python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "${BASH_SOURCE[0]}")"
SCRIPT_DIR="$(cd "$(dirname "$SCRIPT_REAL")" && pwd)"
REPO_ROOT="${HUGO_REPO_ROOT:-$(cd "${SCRIPT_DIR}/../.." && pwd)}"
# The helpers ship next to this script; HUGO_REPO_ROOT may name a workspace without them.
READY_HELPER_DIR="$(cd "${SCRIPT_DIR}/../ready" && pwd)"

# Checks are buffered (NUL-separated fields) and printed by one redacting python3 run at exit,
# including after a `set -e` abort, so the checks recorded before it are never lost.
_core_emit_buf="$(mktemp)"
emit_json() {
  printf '%s\0' "$1" "$2" "$3" "$4" "$5" >>"$_core_emit_buf"
}
flush_checks() {
  [ -s "$_core_emit_buf" ] || return 0
  # Called as `flush_checks || ...`, so set -e does not apply here.
  python3 - "$READY_HELPER_DIR" "$_core_emit_buf" <<'PYEOF' || return 1
import json, sys

sys.path.insert(0, sys.argv[1])
from redact import redact

fields = open(sys.argv[2], encoding="utf-8", errors="replace").read().split("\0")[:-1]
for i in range(0, len(fields) - 4, 5):
    cid, ok_str, status, detail, fix = fields[i : i + 5]
    ok = ok_str.lower() == "true"
    obj = {"id": cid, "ok": ok, "status": redact(status), "detail": redact(detail), "fix": "" if ok else redact(fix)}
    print(json.dumps(obj, separators=(",", ":")))
PYEOF
  : >"$_core_emit_buf"
}
# A failed flush printed none of the recorded checks, so it never exits 0.
_core_exit() {
  local rc="$1" flush_rc=0
  flush_checks || flush_rc=$?
  rm -f "$_core_emit_buf"
  [ "$_core_done" = 1 ] || printf '00-core.sh: aborted (exit %s) in %s; later core checks did not run\n' "$rc" "${_core_check:-setup}" >&2
  if [ "$flush_rc" -ne 0 ]; then
    printf '00-core.sh: could not print the recorded checks (exit %s)\n' "$flush_rc" >&2
    [ "$rc" -ne 0 ] || exit 1
  fi
}
trap '_core_exit "$?"' EXIT
TARGET_ENV="$(printf '%s' "${ENV:-${HUGO_ENV:-local}}" | tr '[:upper:]' '[:lower:]')"
ENV_FILE="${HUGO_ENV_FILE:-${ENV_FILE:-}}"
if [ -z "$ENV_FILE" ]; then
  if [ -f "${REPO_ROOT}/config/${TARGET_ENV}.env" ]; then
    ENV_FILE="${REPO_ROOT}/config/${TARGET_ENV}.env"
  elif [ "$TARGET_ENV" = "local" ]; then
    ENV_FILE="${REPO_ROOT}/config/local.env"
  fi
fi
# The migrations check runs `go run` from REPO_ROOT, so a relative env file is made absolute here.
case "$ENV_FILE" in
  ""|/*) ;;
  *) ENV_FILE="${PWD}/${ENV_FILE}" ;;
esac
MANIFEST_FILE="${SECRETS_MANIFEST:-${REPO_ROOT}/scripts/secrets/manifest.yaml}"

CLOUD_PROJECT=""
CLOUD_IMPERSONATE_DISABLED="0"
CLOUD_IMPERSONATE_SA=""
CLOUD_BASE_URL=""
CLOUD_API_URL=""
CLOUD_BLOBS_BUCKET=""
CLOUD_RELEASES_BUCKET=""
CLOUD_PLUGINS_BUCKET=""

if [ "$TARGET_ENV" != "local" ] && [ -r "${READY_HELPER_DIR}/cloud_context.py" ]; then
  _cloud_ctx_json="$(python3 "${READY_HELPER_DIR}/cloud_context.py" "$REPO_ROOT" "$TARGET_ENV" "${ENV_FILE:-}")"
  {
    IFS= read -r -d '' CLOUD_PROJECT
    IFS= read -r -d '' CLOUD_IMPERSONATE_DISABLED
    IFS= read -r -d '' CLOUD_IMPERSONATE_SA
    IFS= read -r -d '' CLOUD_BASE_URL
    IFS= read -r -d '' CLOUD_API_URL
    IFS= read -r -d '' CLOUD_BLOBS_BUCKET
    IFS= read -r -d '' CLOUD_RELEASES_BUCKET
    IFS= read -r -d '' CLOUD_PLUGINS_BUCKET
  } < <(python3 -c 'import json, sys
d = json.loads(sys.argv[1])
for k in sys.argv[2:]:
    v = d.get(k, "")
    sys.stdout.write(("1" if v is True else ("0" if v is False else str(v or ""))) + "\0")' "$_cloud_ctx_json" \
    project impersonate_disabled impersonate_sa base_url api_url blobs_bucket releases_bucket plugins_bucket) || true
fi

# $ENV_FILE parsed once like internal/secrets/env.ParseEnvFile (export stripping, inline #
# comments, last-match-wins, __GENERATE*__ omitted) into _EFV_<key> (bash 3.2 has no associative
# arrays); env_file_get runs in `$(...)` subshells.
if [ -n "$ENV_FILE" ] && [ -r "$ENV_FILE" ]; then
  while IFS= read -r -d '' _ef_k && IFS= read -r -d '' _ef_v; do
    printf -v "_EFV_${_ef_k}" '%s' "$_ef_v"
  done < <(python3 - "$READY_HELPER_DIR" "$ENV_FILE" <<'PYEOF'
import pathlib, re, sys
sys.path.insert(0, sys.argv[1])
import cloud_context
for k, v in cloud_context.parse_dotenv_file(pathlib.Path(sys.argv[2])).items():
    if re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", k):
        sys.stdout.write(k + "\0" + v.replace("\0", "") + "\0")
PYEOF
  )
fi
env_file_get() {
  case "$1" in ""|[!A-Za-z_]*|*[!A-Za-z0-9_]*) return 0 ;; esac
  local _ef_var="_EFV_$1"
  printf '%s\n' "${!_ef_var:-}"
}

_explicit_api_url="${HUGO_API_URL:-${HUGO_API_BASE_URL:-${API_BASE_URL:-${EDGE_API_URL:-}}}}"
if [ "$TARGET_ENV" = "local" ]; then
  BASE_URL="${HUGO_BASE_URL:-$(env_file_get HUGO_BASE_URL)}"
  BASE_URL="${BASE_URL:-https://hugo.localtest.me}"
  API_BASE_URL="${_explicit_api_url:-$(env_file_get HUGO_API_URL)}"
  API_BASE_URL="${API_BASE_URL:-$(env_file_get HUGO_API_BASE_URL)}"
  API_BASE_URL="${API_BASE_URL:-$BASE_URL}"
else
  # The app host (JWT issuer) and the API host are separate edge hosts; neither stands in for
  # the other, and ready.sh's READY_UNRESOLVED_URL guard means "not resolved".
  BASE_URL="${HUGO_BASE_URL:-$CLOUD_BASE_URL}"
  API_BASE_URL="${_explicit_api_url:-$CLOUD_API_URL}"
  if [ -n "${READY_UNRESOLVED_URL:-}" ]; then
    [ "$BASE_URL" != "$READY_UNRESOLVED_URL" ] || BASE_URL=""
    [ "$API_BASE_URL" != "$READY_UNRESOLVED_URL" ] || API_BASE_URL=""
  fi
fi
BASE_URL="${BASE_URL%/}"
API_BASE_URL="${API_BASE_URL%/}"


failures=0

# Build curl args for local HTTPS ingress (resolving hugo.localtest.me to 127.0.0.1).
CURL_ARGS=(-sS --max-time 5)
if [ "$TARGET_ENV" = "local" ] || [ "${READY_INSECURE:-0}" = "1" ]; then
  CURL_ARGS+=(-k)
fi
_scheme="${BASE_URL%%://*}"
_rest="${BASE_URL#*://}"
_auth="${_rest%%/*}"
_host="${_auth%%:*}"
if [ "$_auth" != "$_host" ]; then
  _port="${_auth#*:}"
elif [ "$_scheme" = "http" ]; then
  _port="80"
else
  _port="443"
fi
if [ "$_host" = "hugo.localtest.me" ]; then
  CURL_ARGS+=(--resolve "hugo.localtest.me:${_port}:127.0.0.1")
fi

# Cloud fallbacks. Outside ENV=local every core check either verifies its dependency or fails
# closed; a missing tool, config value or endpoint is never reported as ok/skipped.
CLOUD_NS="${HUGO_K8S_NAMESPACE:-hugo}"
KUBECTL="${KUBECTL_BIN:-kubectl}"
CLOUD_API_SERVICE="hugo-cloud-api"
CLOUD_API_PORT="8080"
CLOUD_API_DEPLOY="deploy/${CLOUD_API_SERVICE}"
CLOUD_API_LOGS_FIX="Inspect 'kubectl -n ${CLOUD_NS} logs ${CLOUD_API_DEPLOY}'"

have_kubectl() { command -v "$KUBECTL" >/dev/null 2>&1; }

# GET /readyz of hugo-cloud-api (api/openapi/internal.yaml): 200 only when Postgres (including 0
# pending migrations) and Redis checks pass. Sources, first match wins: READY_API_READYZ_URL
# (port-forward or harness), else the Kubernetes API server proxy to one Ready hugo-cloud-api pod,
# or to Service hugo-cloud-api:8080 when none is listed, which needs no shell, curl or healthcheck flag in the distroless
# image. The public HTTPRoute only exposes /api/ and /scim/, so /readyz is never derived from the
# edge URL. Fetched once; call cloud_readyz_fetch directly (not in a subshell) so it is cached.
_readyz_done=0
_readyz_source=""
_readyz_code="000"
_readyz_body=""
_readyz_version=""
_readyz_version_source=""
_readyz_err=""

# Prints the string "version" of a JSON object, else nothing.
json_version() {
  python3 -c 'import json, sys
try:
    d = json.loads(sys.argv[1])
except ValueError:
    d = None
v = d.get("version") if isinstance(d, dict) else None
print(v.strip() if isinstance(v, str) else "")' "$1" 2>/dev/null || true
}

cloud_readyz_fetch() {
  [ "$_readyz_done" = "0" ] || return 0
  _readyz_done=1
  if [ -n "${READY_API_READYZ_URL:-}" ]; then
    _readyz_source="GET ${READY_API_READYZ_URL}"
    local hdr body
    hdr="$(mktemp)"
    body="$(mktemp)"
    _readyz_code="$(curl "${CURL_ARGS[@]}" -D "$hdr" -o "$body" -w '%{http_code}' "$READY_API_READYZ_URL" 2>/dev/null || true)"
    printf '%s' "$_readyz_code" | grep -Eq '^[0-9]{3}$' || _readyz_code="000"
    _readyz_body="$(head -c 65536 "$body")"
    _readyz_version="$(awk 'tolower($0) ~ /^x-hugo-version:/{sub(/^[^:]*:[[:space:]]*/, ""); gsub(/\r/, ""); print; exit}' "$hdr")"
    rm -f "$hdr" "$body"
    return 0
  fi
  have_kubectl || return 0
  local base="/api/v1/namespaces/${CLOUD_NS}"
  # /readyz and /healthz go to ONE Ready pod so a rollout cannot answer them from two replicas,
  # and that pod's answer (failing or not) is the verdict. Only when no Ready pod is listed (or
  # the listing fails) does the Service proxy answer; it may pick a different replica per request.
  local targets=() pod
  pod="$(cloud_api_ready_pod)"
  if [ -n "$pod" ]; then
    targets+=("${base}/pods/${pod}:${CLOUD_API_PORT}/proxy")
  else
    targets+=(
      "${base}/services/http:${CLOUD_API_SERVICE}:${CLOUD_API_PORT}/proxy"
      "${base}/services/${CLOUD_API_SERVICE}:${CLOUD_API_PORT}/proxy"
    )
  fi
  local t
  for t in "${targets[@]}"; do
    _readyz_source="kubectl get --raw ${t}/readyz"
    if kube_capture get --raw "${t}/readyz"; then
      _readyz_code="200"
      _readyz_body="${_kube_out:0:65536}"
      _readyz_err=""
      # `get --raw` drops response headers (X-Hugo-Version); a body without "version" takes it
      # from /healthz (HealthInfo) on the same proxy target.
      if [ -z "$(json_version "$_readyz_body")" ] && kube_capture get --raw "${t}/healthz"; then
        _readyz_version="$(json_version "${_kube_out:0:65536}")"
        [ -z "$_readyz_version" ] || _readyz_version_source="kubectl get --raw ${t}/healthz"
      fi
      return 0
    fi
    _readyz_err="$_kube_err"
  done
}

# Runs kubectl with stdout in _kube_out and the first 300 bytes of stderr in _kube_err, so a
# warning printed on stderr with exit 0 never reaches a JSON or integer parse. Returns its exit.
_kube_out=""
_kube_err=""
kube_capture() {
  local errf rc=0
  errf="$(mktemp)"
  _kube_out="$("$KUBECTL" "$@" 2>"$errf")" || rc=$?
  _kube_err="$(head -c 300 "$errf")"
  rm -f "$errf"
  return "$rc"
}

# Prints the hugo-cloud-api pod to probe, else nothing: a Ready pod without deletionTimestamp,
# preferring one labelled app.kubernetes.io/version=EXPECTED_VERSION, since a draining pod of the
# old ReplicaSet can stay Ready (and sort first) during a rollout.
cloud_api_ready_pod() {
  kube_capture -n "$CLOUD_NS" get pods \
    -l "app.kubernetes.io/name=${CLOUD_API_SERVICE},app.kubernetes.io/component=api" \
    -o 'jsonpath={range .items[*]}{.metadata.name}{"\t"}{.metadata.deletionTimestamp}{"\t"}{.metadata.labels.app\.kubernetes\.io/version}{"\t"}{range .status.conditions[?(@.type=="Ready")]}{.status}{end}{"\n"}{end}' \
    || return 0
  awk -F '\t' -v want="${EXPECTED_VERSION:-}" '
    $1 != "" && $2 == "" && $4 == "True" {
      if (want != "" && $3 == want) { print $1; found = 1; exit }
      if (first == "") first = $1
    }
    END { if (!found && first != "") print first }' <<<"$_kube_out"
}

# Prints "ok <evidence>" when the fetched /readyz is HTTP 200 JSON with status ok, dependency $1
# (postgres, also reported as db; redis; or migrations, falling back to postgres/db) not
# explicitly failing, and the reported version (X-Hugo-Version or /healthz, else the body's
# version) equal to EXPECTED_VERSION when that is set; otherwise prints why not. A body without
# per-service keys (postgres/db/redis) passes on status ok (the handler answers 200 only when
# every dependency passes); once services are listed, $1 must be one of them.
cloud_readyz_verdict() {
  python3 - "$_readyz_code" "$_readyz_body" "$_readyz_version" "${EXPECTED_VERSION:-}" "${1:-}" <<'PYEOF'
import json, sys
code, body, hdr_version, expected, name = sys.argv[1:6]
DEP_KEYS = {"postgres": ("postgres", "db"), "redis": ("redis",), "migrations": ("migrations", "migration")}
FALLBACK = {"migrations": "postgres"}
SERVICE_KEYS = ("postgres", "db", "redis")
COMPONENT_KEYS = SERVICE_KEYS + DEP_KEYS["migrations"]
OK_STATES = {"ok", "true", "up", "pass", "passed", "healthy"}
if code != "200":
    print(f"HTTP {code}")
    sys.exit(0)
try:
    doc = json.loads(body)
except ValueError:
    doc = None
if not isinstance(doc, dict):
    print("response is not a JSON object")
    sys.exit(0)
status = str(doc.get("status") or "").strip().lower()
if status != "ok":
    print(f"status={status or 'missing'}")
    sys.exit(0)
evidence = "status ok"
if name:
    sources = [s for s in (doc.get("checks"), doc.get("dependencies")) if isinstance(s, dict) and s]
    if any(k in doc for k in COMPONENT_KEYS):
        sources.append(doc)
    def find(dep):
        for src in sources:
            for k in DEP_KEYS.get(dep, (dep,)):
                if k in src:
                    return k, src[k]
        return None, None
    key, val = find(name)
    if key is None and name in FALLBACK:
        key, val = find(FALLBACK[name])
    if key is None:
        if any(k in src for src in sources for k in SERVICE_KEYS):
            print(f"{name}=missing")
            sys.exit(0)
        evidence = "status ok, no per-component keys"
    else:
        if isinstance(val, dict):
            if val.get("ok") is False or val.get("error"):
                val = "error" if val.get("error") else False
            else:
                val = val.get("status") or ("ok" if val.get("ok") is True else "failed")
        state = "true" if val is True else ("false" if val is False else str(val).strip().lower())
        if state not in OK_STATES:
            print(f"{key}={state or 'empty'}")
            sys.exit(0)
        evidence = f"status ok, {key}=ok"
version = hdr_version.strip() or (doc.get("version").strip() if isinstance(doc.get("version"), str) else "")
if expected and version != expected:
    print(f"version {version or 'missing'} != expected {expected}")
    sys.exit(0)
print(f"ok {evidence}")
PYEOF
}

# Verifies cloud dependency $1 (postgres|redis) from /readyz when no direct probe applies; with no
# READY_API_READYZ_URL and no kubectl it fails closed as unverified. $4 prefixes the detail.
cloud_dependency_fallback() {
  local id="$1" label="$2" direct_hint="$3" note="${4:+$4; }"
  cloud_readyz_fetch
  if [ -z "$_readyz_source" ]; then
    failures=$((failures + 1))
    emit_json "$id" "false" "unverified" "${note}Cloud ${label} could not be verified for ENV=${TARGET_ENV}: no ${direct_hint}, READY_API_READYZ_URL is unset, and '${KUBECTL}' was not found for the API server proxy to ${CLOUD_API_SERVICE} /readyz" "Install kubectl with credentials for the ${TARGET_ENV} cluster ('make kube ENV=${TARGET_ENV}'), or set ${direct_hint} or READY_API_READYZ_URL"
    return 0
  fi
  local verdict
  verdict="$(cloud_readyz_verdict "$id")"
  if [[ "$verdict" == "ok "* ]]; then
    emit_json "$id" "true" "ok" "${note}${label} verified by ${_readyz_source} (${verdict#ok }${_readyz_version_source:+; version from ${_readyz_version_source}})" ""
  else
    failures=$((failures + 1))
    emit_json "$id" "false" "not-ready" "${note}${_readyz_source} did not confirm ${label}: ${verdict}${_readyz_err:+ (${_readyz_err})}" "${CLOUD_API_LOGS_FIX} and ${label} connectivity, then re-run 'make ready ENV=${TARGET_ENV}'"
  fi
}

# Prints "<host> <port>" (port empty when the URL has none) when $1 is a URL whose authority names
# a TCP host, else nothing (Cloud SQL Unix-socket URIs, keyword/value DSNs and unix:// Redis URLs
# have none, and neither does a malformed URL). The URL travels in the environment, never argv.
url_tcp_endpoint() {
  _READY_PROBE_URL="$1" python3 -c 'import os
from urllib.parse import urlparse
url = os.environ.get("_READY_PROBE_URL", "")
try:
    u = urlparse(url)
    host = u.hostname or ""
except Exception:
    host, u = "", None
# A URL without :port means the default port of its scheme, never a port from another setting.
defaults = {"postgres": 5432, "postgresql": 5432, "redis": 6379, "rediss": 6379}
try:
    port = (u.port or defaults.get((u.scheme or "").lower(), "")) if u is not None else ""
except ValueError:
    port = "invalid"
if "://" in url and host:
    print(f"{host} {port}")' 2>/dev/null || true
}


# 1. ingress (local Caddy /_ready/ingress; cloud edge ingress is checked by 50-edge.sh)
check_ingress() {
  if [ "$TARGET_ENV" != "local" ]; then
    emit_json "ingress" "true" "skipped" "local Caddy /_ready/ingress check skipped when ENV=${TARGET_ENV} (cloud edge checked by 50-edge.sh)" ""
    return 0
  fi

  local body code
  body="$(mktemp)"
  code="$(curl "${CURL_ARGS[@]}" -o "$body" -w '%{http_code}' "${BASE_URL}/_ready/ingress" 2>/dev/null || true)"
  if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
    code="000"
  fi
  if [ "$code" = "200" ]; then
    emit_json "ingress" "true" "$code" "GET ${BASE_URL}/_ready/ingress returned 200" ""
  else
    failures=$((failures + 1))
    emit_json "ingress" "false" "$code" "GET ${BASE_URL}/_ready/ingress expected 200 (got HTTP ${code})" "Run 'make up' and inspect 'make logs S=caddy'"
  fi
  rm -f "$body"
}

# 2. postgres
check_postgres() {
  if [ -n "${READY_POSTGRES_CMD:-}" ]; then
    local out rc=0
    out="$(bash -c "$READY_POSTGRES_CMD" 2>&1)" || rc=$?
    if [ "$rc" -eq 0 ]; then
      emit_json "postgres" "true" "ok" "Postgres probe succeeded via READY_POSTGRES_CMD" ""
    else
      failures=$((failures + 1))
      emit_json "postgres" "false" "down" "Postgres probe failed (exit ${rc}): ${out}" "Restart Postgres with 'docker compose -f deploy/compose/core/compose.yaml up -d postgres' (or 'make up') and inspect 'make logs S=postgres'"
    fi
    return 0
  fi

  if [ "$TARGET_ENV" != "local" ]; then
    # Only a TCP host named by DATABASE_URL or READY_POSTGRES_HOST/POSTGRES_HOST is probed
    # directly; never a loopback default. Host and port come from one source: READY_POSTGRES_HOST
    # (port READY_POSTGRES_PORT, else 5432), else DATABASE_URL (its port, else 5432), else
    # POSTGRES_HOST (POSTGRES_PORT, else 5432); READY_POSTGRES_PORT overrides any of them.
    local pg_dsn="${DATABASE_URL:-$(env_file_get DATABASE_URL)}"
    local pg_host="" pg_port="" pg_note="" pg_ep="" pg_url_host="" pg_url_port=""
    if [ -n "$pg_dsn" ]; then
      pg_ep="$(url_tcp_endpoint "$pg_dsn")"
      if [ -n "$pg_ep" ]; then
        pg_url_host="${pg_ep% *}"
        pg_url_port="${pg_ep##* }"
      else
        pg_note="DATABASE_URL names no TCP host (Cloud SQL Unix socket or keyword/value DSN)"
      fi
    fi
    if [ -n "${READY_POSTGRES_HOST:-}" ]; then
      pg_host="$READY_POSTGRES_HOST" pg_port=5432
    elif [ -n "$pg_url_host" ]; then
      pg_host="$pg_url_host" pg_port="$pg_url_port"
    else
      pg_host="${POSTGRES_HOST:-}" pg_port="${POSTGRES_PORT:-5432}"
    fi
    case "$pg_host" in /*) pg_host="" ;; esac
    pg_port="${READY_POSTGRES_PORT:-${pg_port:-5432}}"
    if [ -n "$pg_host" ]; then
      local res rc=0
      res="$(python3 - "$pg_host" "$pg_port" <<'PYEOF'
import socket, sys

host, port = sys.argv[1], sys.argv[2] or "5432"
try:
    port = int(port)
    with socket.create_connection((host, port), timeout=5) as sock:
        # PostgreSQL SSLRequest message (length=8, code=80877103).
        sock.sendall(b"\x00\x00\x00\x08\x04\xd2\x16\x2f")
        resp = sock.recv(1)
        if resp in (b"S", b"N"):
            print(f"Postgres protocol handshake OK on {host}:{port}")
            sys.exit(0)
        print(f"Unexpected Postgres SSLRequest response on {host}:{port}: {resp!r}")
        sys.exit(1)
except Exception as exc:
    print(f"Postgres probe failed on {host}:{port}: {type(exc).__name__}: {exc}")
    sys.exit(1)
PYEOF
      )" || rc=$?
      if [ "$rc" -eq 0 ]; then
        emit_json "postgres" "true" "ok" "$res" ""
      else
        failures=$((failures + 1))
        emit_json "postgres" "false" "down" "$res" "Verify Cloud SQL connectivity and run 'make kube ENV=${TARGET_ENV}'"
      fi
    else
      cloud_dependency_fallback "postgres" "Postgres" "READY_POSTGRES_CMD, TCP DATABASE_URL or READY_POSTGRES_HOST/POSTGRES_HOST" "$pg_note"
    fi
    return 0
  fi

  # Local: the endpoint migrate.ResolveDSN (check_migrations) connects to, host and port from
  # one source: READY_POSTGRES_HOST (READY_POSTGRES_PORT, else 5432); else an exported
  # DATABASE_URL; else, when the environment or env file sets any POSTGRES_* key, POSTGRES_HOST
  # and POSTGRES_PORT (environment, then env file, else 127.0.0.1 and 5432; config/local.env's
  # DATABASE_URL names the Compose-internal "postgres" host); else the env file's DATABASE_URL;
  # else 127.0.0.1:5432. READY_POSTGRES_PORT overrides the port. URLs are read from the
  # environment, never argv.
  local pg_host="" pg_port="" pg_ep="" pg_key pg_has_keys=0
  for pg_key in POSTGRES_HOST POSTGRES_PORT POSTGRES_USER POSTGRES_PASSWORD POSTGRES_DB POSTGRES_SSLMODE; do
    if [ -n "${!pg_key:-}" ] || [ -n "$(env_file_get "$pg_key")" ]; then
      pg_has_keys=1
    fi
  done
  if [ -n "${READY_POSTGRES_HOST:-}" ]; then
    pg_host="$READY_POSTGRES_HOST"
  elif [ -n "${DATABASE_URL:-}" ] && pg_ep="$(url_tcp_endpoint "$DATABASE_URL")" && [ -n "$pg_ep" ]; then
    pg_host="${pg_ep% *}" pg_port="${pg_ep##* }"
  elif [ "$pg_has_keys" -eq 1 ]; then
    pg_host="${POSTGRES_HOST:-$(env_file_get POSTGRES_HOST)}"
    pg_host="${pg_host:-127.0.0.1}"
    pg_port="${POSTGRES_PORT:-$(env_file_get POSTGRES_PORT)}"
  elif [ -n "$(env_file_get DATABASE_URL)" ] && pg_ep="$(url_tcp_endpoint "$(env_file_get DATABASE_URL)")" && [ -n "$pg_ep" ]; then
    pg_host="${pg_ep% *}" pg_port="${pg_ep##* }"
  else
    pg_host="127.0.0.1"
  fi
  pg_port="${READY_POSTGRES_PORT:-${pg_port:-5432}}"

  local res rc=0
  res="$(python3 - "$pg_host" "$pg_port" <<'PYEOF'
import socket, sys
host, port = sys.argv[1], sys.argv[2]
try:
    port = int(port)
    with socket.create_connection((host, port), timeout=5) as sock:
        sock.settimeout(5)
        # PostgreSQL SSLRequest wire probe (length=8, request code=80877103).
        sock.sendall(b"\x00\x00\x00\x08\x04\xd2\x16\x2f")
        resp = sock.recv(1)
        if resp in (b"S", b"N"):
            print(f"Postgres accepting connections on {host}:{port}")
            sys.exit(0)
        print(f"Unexpected Postgres probe response on {host}:{port}: {resp!r}")
        sys.exit(1)
except Exception as exc:
    print(f"Postgres probe failed on {host}:{port}: {type(exc).__name__}: {exc}")
    sys.exit(1)
PYEOF
  )" || rc=$?

  if [ "$rc" -eq 0 ]; then
    emit_json "postgres" "true" "ok" "$res" ""
  else
    failures=$((failures + 1))
    emit_json "postgres" "false" "down" "$res" "Restart Postgres with 'docker compose -f deploy/compose/core/compose.yaml up -d postgres' (or 'make up') and inspect 'make logs S=postgres'"
  fi
}

# 3. redis
check_redis() {
  if [ -n "${READY_REDIS_CMD:-}" ]; then
    local out rc=0
    out="$(bash -c "$READY_REDIS_CMD" 2>&1)" || rc=$?
    if [ "$rc" -eq 0 ]; then
      emit_json "redis" "true" "ok" "Redis probe succeeded via READY_REDIS_CMD" ""
    else
      failures=$((failures + 1))
      emit_json "redis" "false" "down" "Redis probe failed (exit ${rc}): ${out}" "Restart Redis with 'docker compose -f deploy/compose/core/compose.yaml up -d redis' (or 'make up') and inspect 'make logs S=redis'"
    fi
    return 0
  fi

  local redis_host redis_port redis_url redis_ep="" redis_url_host="" redis_url_port=""
  redis_url="${REDIS_URL:-$(env_file_get REDIS_URL)}"
  if [ -n "$redis_url" ]; then
    redis_ep="$(url_tcp_endpoint "$redis_url")"
    if [ -n "$redis_ep" ]; then
      redis_url_host="${redis_ep% *}"
      redis_url_port="${redis_ep##* }"
    fi
  fi
  if [ "$TARGET_ENV" = "local" ]; then
    # Host and port from one source: READY_REDIS_HOST (READY_REDIS_PORT, else 6379), else
    # REDIS_HOST, else the host of a REDIS_URL from the environment (its port, else 6379; the env
    # file's URL names the Compose service, reached on the published port), else 127.0.0.1; the
    # REDIS_HOST and 127.0.0.1 cases use REDIS_PORT (environment, then env file, else 6379).
    # READY_REDIS_PORT overrides the port.
    if [ -n "${READY_REDIS_HOST:-}" ]; then
      redis_host="$READY_REDIS_HOST" redis_port=6379
    elif [ -z "${REDIS_HOST:-}" ] && [ -n "${REDIS_URL:-}" ] && [ -n "$redis_url_host" ]; then
      redis_host="$redis_url_host" redis_port="$redis_url_port"
    else
      redis_host="${REDIS_HOST:-127.0.0.1}"
      redis_port="${REDIS_PORT:-$(env_file_get REDIS_PORT)}"
    fi
    redis_port="${READY_REDIS_PORT:-${redis_port:-6379}}"
  else
    # As for Postgres, host and port from one source: READY_REDIS_HOST (else 6379), else REDIS_URL
    # (its port, else 6379), else REDIS_HOST (REDIS_PORT, else 6379); never loopback.
    local redis_note=""
    if [ -n "$redis_url" ] && [ -z "$redis_ep" ]; then
      redis_note="REDIS_URL names no TCP host (Unix socket)"
      redis_url=""
    fi
    if [ -n "${READY_REDIS_HOST:-}" ]; then
      redis_host="$READY_REDIS_HOST" redis_port=6379
    elif [ -n "$redis_url_host" ]; then
      redis_host="$redis_url_host" redis_port="$redis_url_port"
    else
      redis_host="${REDIS_HOST:-}" redis_port="${REDIS_PORT:-6379}"
    fi
    case "$redis_host" in /*) redis_host="" ;; esac
    redis_port="${READY_REDIS_PORT:-${redis_port:-6379}}"
    if [ -z "$redis_host" ]; then
      cloud_dependency_fallback "redis" "Redis" "READY_REDIS_CMD, TCP REDIS_URL or READY_REDIS_HOST/REDIS_HOST" "$redis_note"
      return 0
    fi
  fi

  local res rc=0
  res="$(REDIS_PROBE_URL="${redis_url}" python3 - "$TARGET_ENV" "$redis_host" "$redis_port" <<'PYEOF'
import base64, os, socket, ssl, sys
from urllib.parse import parse_qs, unquote, urlparse

target_env, host, port_s = sys.argv[1:4]
url = os.environ.get("REDIS_PROBE_URL", "")
username = ""
password = ""
use_tls = os.environ.get("REDIS_TLS", "").strip().lower() in ("1", "true", "yes")
qs: dict[str, str] = {}

try:
    port = int(port_s or 6379)
    if url:
        u = urlparse(url)
        if (u.scheme or "").lower() == "rediss":
            use_tls = True
        username = unquote(u.username) if u.username is not None else ""
        password = unquote(u.password) if u.password is not None else ""
        qs = {k.lower(): vals[-1] for k, vals in parse_qs(u.query).items() if vals}
except Exception as exc:
    print(f"Redis probe configuration is invalid ({type(exc).__name__}) for {host or '<no host>'}:{port_s}")
    sys.exit(1)
if not host:
    print("Redis probe has no TCP host")
    sys.exit(1)

def resp_cmd(*parts: str) -> bytes:
    chunks = [f"*{len(parts)}\r\n".encode("utf-8")]
    for p in parts:
        b = p.encode("utf-8")
        chunks.append(f"${len(b)}\r\n".encode("utf-8") + b + b"\r\n")
    return b"".join(chunks)

def build_ssl_context() -> ssl.SSLContext:
    ca_file = (
        os.environ.get("REDIS_TLS_CA_FILE", "").strip()
        or qs.get("cacert", "").strip()
        or qs.get("sslrootcert", "").strip()
    )
    ca_pem = (
        os.environ.get("REDIS_CA_PEM", "").strip()
        or os.environ.get("REDIS_CA_CERT", "").strip()
        or qs.get("cacert_pem", "").strip()
    )
    if not ca_pem:
        ca_b64 = (
            os.environ.get("REDIS_CA_B64", "").strip()
            or qs.get("cacert_b64", "").strip()
        )
        if ca_b64:
            norm = ca_b64.replace(" ", "+").replace("-", "+").replace("_", "/")
            pad = (-len(norm)) % 4
            ca_pem = base64.b64decode(norm + ("=" * pad)).decode("utf-8")

    insecure = (
        os.environ.get("REDIS_TLS_INSECURE", "").strip().lower() in ("1", "true", "yes")
        or qs.get("insecure_skip_verify", "").strip().lower() in ("1", "true", "yes")
        or qs.get("ssl_cert_reqs", "").strip().lower() in ("none", "0", "false")
        or (qs.get("sslmode", "").strip().lower() == "require" and not ca_file and not ca_pem)
    )

    if ca_file or ca_pem:
        ctx = ssl.create_default_context(cafile=ca_file or None, cadata=ca_pem or None)
    else:
        ctx = ssl.create_default_context()
    if insecure:
        ctx.check_hostname = False
        ctx.verify_mode = ssl.CERT_NONE
    return ctx

try:
    raw_sock = socket.create_connection((host, port), timeout=5)
    raw_sock.settimeout(5)
    sock = build_ssl_context().wrap_socket(raw_sock, server_hostname=host) if use_tls else raw_sock
    with sock:
        sock.settimeout(5)
        if password:
            auth_cmd = resp_cmd("AUTH", username, password) if username else resp_cmd("AUTH", password)
            sock.sendall(auth_cmd)
            auth_resp = sock.recv(256).decode("utf-8", errors="replace").strip()
            if not auth_resp.startswith("+OK"):
                print(f"Redis AUTH failed on {host}:{port}")
                sys.exit(1)
        sock.sendall(resp_cmd("PING"))
        reply = sock.recv(256).decode("utf-8", errors="replace").strip()
        if reply.startswith("+PONG"):
            proto = "rediss" if use_tls else "redis"
            print(f"Redis ({proto}) PING -> PONG on {host}:{port}")
            sys.exit(0)
        print(f"Unexpected Redis PING reply on {host}:{port}: {reply}")
        sys.exit(1)
except Exception as exc:
    print(f"Redis probe failed on {host}:{port}: {type(exc).__name__}: {exc}")
    sys.exit(1)
PYEOF
  )" || rc=$?

  if [ "$rc" -eq 0 ]; then
    emit_json "redis" "true" "ok" "$res" ""
  else
    failures=$((failures + 1))
    if [ "$TARGET_ENV" = "local" ]; then
      emit_json "redis" "false" "down" "$res" "Restart Redis with 'docker compose -f deploy/compose/core/compose.yaml up -d redis' (or 'make up') and inspect 'make logs S=redis'"
    else
      emit_json "redis" "false" "down" "$res" "Verify Memorystore Redis connectivity and run 'make kube ENV=${TARGET_ENV}'"
    fi
  fi
}

# 4. Object store buckets: bucket-blobs, bucket-releases, bucket-plugins
check_buckets() {
  if [ "$TARGET_ENV" = "local" ]; then
    local blobs releases plugins
    blobs="${BLOBS_BUCKET:-$(env_file_get BLOBS_BUCKET)}"
    releases="${RELEASES_BUCKET:-$(env_file_get RELEASES_BUCKET)}"
    plugins="${PLUGINS_BUCKET:-$(env_file_get PLUGINS_BUCKET)}"
    blobs="${blobs:-blobs}"
    releases="${releases:-releases}"
    plugins="${plugins:-plugins}"

    local gcs_port gcs_url
    gcs_port="${FAKE_GCS_PORT:-$(env_file_get FAKE_GCS_PORT)}"
    gcs_port="${gcs_port:-4443}"
    gcs_url="${READY_GCS_URL:-http://127.0.0.1:${gcs_port}}"
    gcs_url="${gcs_url%/}"

    local pair id bname body code
    for pair in "bucket-blobs:${blobs}" "bucket-releases:${releases}" "bucket-plugins:${plugins}"; do
      id="${pair%%:*}"
      bname="${pair#*:}"
      body="$(mktemp)"
      code="$(curl -sS --max-time 5 -o "$body" -w '%{http_code}' "${gcs_url}/storage/v1/b/${bname}" 2>/dev/null || true)"
      if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
        code="000"
      fi
      if [ "$code" = "200" ] && grep -q "\"${bname}\"" "$body"; then
        emit_json "$id" "true" "$code" "GET ${gcs_url}/storage/v1/b/${bname} returned 200" ""
      else
        failures=$((failures + 1))
        emit_json "$id" "false" "$code" "Object store bucket '${bname}' probe at ${gcs_url}/storage/v1/b/${bname} returned HTTP ${code}" "Restart fake-gcs-server with 'docker compose -f deploy/compose/core/compose.yaml up -d fake-gcs-server' (or 'make up') and inspect 'make logs S=fake-gcs-server'"
      fi
      rm -f "$body"
    done
    return 0
  fi

  # Cloud mode: resolve bucket names from env / ENV_FILE / config/env/<env>.yaml / Terraform outputs.
  # Never probe literal global gs://blobs if unset; pass --project and --impersonate-service-account.
  local gcloud_bin="${GCLOUD_BIN:-gcloud}"
  local pair id bname env_var out rc
  for pair in \
    "bucket-blobs:BLOBS_BUCKET:${CLOUD_BLOBS_BUCKET}" \
    "bucket-releases:RELEASES_BUCKET:${CLOUD_RELEASES_BUCKET}" \
    "bucket-plugins:PLUGINS_BUCKET:${CLOUD_PLUGINS_BUCKET}"; do
    id="${pair%%:*}"
    local rest="${pair#*:}"
    env_var="${rest%%:*}"
    bname="${rest#*:}"
    if [ -z "$bname" ]; then
      failures=$((failures + 1))
      emit_json "$id" "false" "missing-config" "Cloud GCS bucket for ${id} is unresolved for ENV=${TARGET_ENV}: ${env_var} is unset and not found in config/env/${TARGET_ENV}.yaml or Terraform outputs" "Run 'make tf-apply ENV=${TARGET_ENV}' or export ${env_var}=<bucket> before 'make ready ENV=${TARGET_ENV}'"
      continue
    fi
    if ! command -v "$gcloud_bin" >/dev/null 2>&1; then
      failures=$((failures + 1))
      emit_json "$id" "false" "missing-tool" "Cannot verify GCS bucket gs://${bname}: '${gcloud_bin}' not found" "Install the Google Cloud CLI (or set GCLOUD_BIN) and authenticate before 'make ready ENV=${TARGET_ENV}'"
      continue
    fi
    local gcloud_args=(storage buckets describe "gs://${bname}" --format="value(name)")
    if [ -n "$CLOUD_PROJECT" ]; then
      gcloud_args+=("--project=${CLOUD_PROJECT}")
    fi
    if [ "$CLOUD_IMPERSONATE_DISABLED" != "1" ] && [ -n "$CLOUD_IMPERSONATE_SA" ]; then
      gcloud_args+=("--impersonate-service-account=${CLOUD_IMPERSONATE_SA}")
    fi
    rc=0
    out="$("$gcloud_bin" "${gcloud_args[@]}" 2>&1)" || rc=$?
    if [ "$rc" -eq 0 ]; then
      emit_json "$id" "true" "ok" "GCS bucket gs://${bname} accessible" ""
    else
      failures=$((failures + 1))
      emit_json "$id" "false" "error" "GCS bucket gs://${bname} check failed: ${out}" "Run 'make tf-apply ENV=${TARGET_ENV}' and verify bucket IAM"
    fi
  done
}

# 5. mail (local Mailpit UI/readyz; cloud uses external mail provider)
check_mail() {
  if [ "$TARGET_ENV" != "local" ]; then
    emit_json "mail" "true" "skipped" "local Mailpit check skipped when ENV=${TARGET_ENV}" ""
    return 0
  fi

  local mail_port mail_url body code
  mail_port="${MAILPIT_UI_PORT:-$(env_file_get MAILPIT_UI_PORT)}"
  mail_port="${mail_port:-8025}"
  mail_url="${READY_MAILPIT_URL:-http://127.0.0.1:${mail_port}}"
  mail_url="${mail_url%/}"

  body="$(mktemp)"
  code="$(curl -sS --max-time 5 -o "$body" -w '%{http_code}' "${mail_url}/readyz" 2>/dev/null || true)"
  if [ "$code" != "200" ]; then
    code="$(curl -sS --max-time 5 -o "$body" -w '%{http_code}' "${mail_url}/api/v1/info" 2>/dev/null || true)"
  fi
  if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
    code="000"
  fi
  if [ "$code" = "200" ]; then
    emit_json "mail" "true" "$code" "Mailpit probe at ${mail_url} returned 200" ""
  else
    failures=$((failures + 1))
    emit_json "mail" "false" "$code" "Mailpit probe at ${mail_url} expected 200 (got HTTP ${code})" "Restart Mailpit with 'docker compose -f deploy/compose/core/compose.yaml up -d mailpit' (or 'make up') and inspect 'make logs S=mailpit'"
  fi
  rm -f "$body"
}

# Cloud migrations verdict from /readyz: its migrations entry, else its postgres check (which
# includes 0 pending migrations).
migrations_from_readyz() {
  local prefix="$1" fix="$2" verdict
  cloud_readyz_fetch
  verdict="$(cloud_readyz_verdict migrations)"
  if [[ "$verdict" == "ok "* ]]; then
    emit_json "migrations" "true" "ok" "${prefix}${_readyz_source} confirms 0 pending migrations (${verdict#ok }${_readyz_version_source:+; version from ${_readyz_version_source}})" ""
  else
    failures=$((failures + 1))
    emit_json "migrations" "false" "not-ready" "${prefix}${_readyz_source} did not confirm 0 pending migrations: ${verdict}${_readyz_err:+ (${_readyz_err})}" "$fix"
  fi
}

# 6. migrations (hugo-cloud migrate status -> 0 pending)
check_migrations() {
  if [ -n "${READY_MIGRATE_CMD:-}" ]; then
    local out rc=0
    out="$(bash -c "$READY_MIGRATE_CMD" 2>&1)" || rc=$?
    if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -qiE '(^|[^0-9])0 pending'; then
      emit_json "migrations" "true" "ok" "Postgres migrations up to date (0 pending)" ""
    else
      failures=$((failures + 1))
      emit_json "migrations" "false" "pending" "Migration status check failed (exit ${rc}): ${out}" "Run 'make migrate' to apply pending database migrations"
    fi
    return 0
  fi

  if [ "$TARGET_ENV" != "local" ]; then
    local deploy_fix="Run 'make deploy ENV=${TARGET_ENV} REL=<release>' and inspect 'kubectl -n ${CLOUD_NS} logs ${CLOUD_API_DEPLOY}'"
    if [ -n "${READY_API_READYZ_URL:-}" ]; then
      migrations_from_readyz "" "$deploy_fix"
      return 0
    fi
    if have_kubectl; then
      local rc=0 succeeded job_version
      kube_capture -n "$CLOUD_NS" get job hugo-cloud-migrate \
        -o 'jsonpath={.status.succeeded}{"\t"}{.metadata.labels.app\.kubernetes\.io/version}' || rc=$?
      succeeded="${_kube_out%%$'\t'*}"
      job_version=""
      [[ "$_kube_out" != *$'\t'* ]] || job_version="${_kube_out#*$'\t'}"
      if [ "$rc" -eq 0 ] && [ "$succeeded" -ge 1 ] 2>/dev/null; then
        # A succeeded Job proves only that ITS release migrated; the chart labels it with
        # app.kubernetes.io/version (images are digest-pinned, so no tag to read).
        if [ -z "${EXPECTED_VERSION:-}" ] || [ "$job_version" = "$EXPECTED_VERSION" ]; then
          emit_json "migrations" "true" "ok" "Kubernetes Job hugo-cloud-migrate succeeded (${succeeded})${job_version:+ for version ${job_version}}" ""
        elif [ -z "$job_version" ]; then
          migrations_from_readyz "Job hugo-cloud-migrate succeeded (${succeeded}) but has no app.kubernetes.io/version label; " "$deploy_fix"
        else
          failures=$((failures + 1))
          emit_json "migrations" "false" "stale-version" "Kubernetes Job hugo-cloud-migrate succeeded for version ${job_version}, expected ${EXPECTED_VERSION}" "$deploy_fix"
        fi
      elif [ "$rc" -eq 0 ]; then
        failures=$((failures + 1))
        emit_json "migrations" "false" "pending" "Kubernetes Job hugo-cloud-migrate not succeeded (${succeeded:-0})" "Run 'make deploy ENV=${TARGET_ENV} REL=<release>' or inspect 'kubectl -n ${CLOUD_NS} logs job/hugo-cloud-migrate'"
      elif printf '%s' "$_kube_err" | grep -qiE 'not\s*found|NotFound'; then
        # The Helm hook Job (hook-delete-policy before-hook-creation,hook-succeeded) is deleted after
        # success, so the api pod's /readyz (0 pending migrations) decides.
        migrations_from_readyz "Job hugo-cloud-migrate is absent (Helm hook deleted after success); " "$deploy_fix"
      else
        failures=$((failures + 1))
        emit_json "migrations" "false" "error" "kubectl get job hugo-cloud-migrate failed (exit ${rc}): ${_kube_err}" "Run 'make kube ENV=${TARGET_ENV}' to refresh cluster credentials and RBAC"
      fi
      return 0
    fi

    failures=$((failures + 1))
    emit_json "migrations" "false" "missing-tool" "Cloud migrations could not be verified for ENV=${TARGET_ENV}: '${KUBECTL}' not found and READY_API_READYZ_URL/READY_MIGRATE_CMD are unset" "Install kubectl with credentials for the ${TARGET_ENV} cluster ('make kube ENV=${TARGET_ENV}'), or set READY_API_READYZ_URL"
    return 0
  fi

  local mig_env_file="$ENV_FILE"
  if [ -z "$mig_env_file" ] || [ ! -r "$mig_env_file" ]; then
    mig_env_file="${REPO_ROOT}/config/local.env.example"
  fi

  local out rc=0 go_bin="${GO:-go}" dist_note
  # A dist/ build from an older commit may not know the newest migrations.
  current_dist_bin hugo-cloud
  dist_note="$_dist_note"
  if [ -n "$_dist_bin" ]; then
    out="$("$_dist_bin" migrate status --env-file "$mig_env_file" 2>&1)" || rc=$?
  else
    out="$(cd "$REPO_ROOT" && "$go_bin" run ./cmd/hugo-cloud migrate status --env-file "$mig_env_file" 2>&1)" || rc=$?
  fi

  if [ "$rc" -eq 0 ] && printf '%s' "$out" | grep -qiE '(^|[^0-9])0 pending'; then
    emit_json "migrations" "true" "ok" "hugo-cloud migrate status reports 0 pending${dist_note}" ""
  else
    failures=$((failures + 1))
    emit_json "migrations" "false" "pending" "hugo-cloud migrate status failed or has pending migrations (exit ${rc})${dist_note}: ${out}" "Run 'make migrate' to apply pending migrations (ensure Postgres is up via 'make up')"
  fi
}

# Sets _dist_bin to dist/<os>_<arch>/$1 when it is executable and reports EXPECTED_VERSION (any
# version when that is unset), else to ""; _dist_note says why a stale build was skipped.
_dist_bin=""
_dist_note=""
current_dist_bin() {
  local name="$1" os_arch bin ver
  os_arch="$(uname -s | tr '[:upper:]' '[:lower:]')_$(uname -m | sed -e 's/x86_64/amd64/' -e 's/aarch64/arm64/')"
  bin="${REPO_ROOT}/dist/${os_arch}/${name}"
  _dist_bin=""
  _dist_note=""
  [ -x "$bin" ] || return 0
  if [ -n "${EXPECTED_VERSION:-}" ]; then
    ver="$("$bin" version 2>/dev/null | head -n 1 | tr -d '\r' || true)"
    [ -n "$ver" ] || ver="$("$bin" --version 2>/dev/null | head -n 1 | tr -d '\r' || true)"
    if [ "$ver" != "$EXPECTED_VERSION" ]; then
      _dist_note=" (skipped stale dist/${os_arch}/${name}: version ${ver:-unknown} != expected ${EXPECTED_VERSION}; used go run)"
      return 0
    fi
  fi
  _dist_bin="$bin"
}

# 7. secrets (every required key in scripts/secrets/manifest.yaml resolves for TARGET_ENV)
check_secrets() {
  if [ ! -r "$MANIFEST_FILE" ]; then
    failures=$((failures + 1))
    emit_json "secrets" "false" "missing-manifest" "Secrets manifest not found at ${MANIFEST_FILE}" "Restore scripts/secrets/manifest.yaml"
    return 0
  fi

  local res rc=0
  res="$(python3 - "$TARGET_ENV" "$MANIFEST_FILE" "${ENV_FILE:-}" "${READY_SECRETS_CMD:-}" "$READY_HELPER_DIR" "$CLOUD_PROJECT" "$CLOUD_IMPERSONATE_DISABLED" "$CLOUD_IMPERSONATE_SA" <<'PYEOF'
import os, pathlib, re, shutil, subprocess, sys

target_env, manifest_path, env_file, custom_cmd, helper_dir, cloud_project, imp_disabled, imp_sa = sys.argv[1:9]
sys.path.insert(0, helper_dir)
import cloud_context
from redact import redact, truncate_safe

# Exit codes mapped to status/fix by check_secrets: 0 ok, 1 missing, 4 gcloud-error,
# 5 missing-tool, 6 missing-project, 7 invalid-manifest, 8 error.


def _strip_comment(line: str) -> str:
    """`line` without an unquoted ` #` comment (YAML: `#` opens one only after a blank)."""
    quote = ""
    for i, ch in enumerate(line):
        if quote:
            if ch == quote:
                quote = ""
        elif ch in "\"'":
            quote = ch
        elif ch == "#" and (i == 0 or line[i - 1] in " \t"):
            return line[:i].rstrip()
    return line


def parse_manifest_fallback(path: str) -> list[dict]:
    entries: list[dict] = []
    cur: dict | None = None
    cur_list: str | None = None
    root_seen = False
    with open(path, "r", encoding="utf-8") as fh:
        for raw in fh:
            line = _strip_comment(raw.rstrip("\r\n"))
            s = line.strip()
            if not s:
                continue
            indent = len(line) - len(line.lstrip(" "))
            if not root_seen:
                # Like the yaml.safe_load path: the document must be a mapping.
                if indent != 0 or s.startswith("-") or ":" not in s:
                    raise ValueError("manifest root is not a mapping")
                root_seen = True
            # A block sequence under a 4-space key may be indented (6) or indentless (4).
            if indent in (4, 6) and s.startswith("- ") and cur is not None and cur_list:
                cur.setdefault(cur_list, []).append(s[2:].strip().strip('"').strip("'"))
                continue
            if indent == 2 and s.startswith("- "):
                if cur is not None:
                    entries.append(cur)
                cur = {"envs": [], "required_in": []}
                cur_list = None
                rest = s[2:].strip()
                if ":" in rest:
                    k, v = rest.split(":", 1)
                    cur[k.strip()] = v.strip().strip('"').strip("'")
            elif cur is not None and indent == 4 and ":" in s:
                k, v = s.split(":", 1)
                k = k.strip()
                v = v.strip()
                if v == "":
                    cur[k] = []
                    cur_list = k
                elif v.startswith("[") and v.endswith("]"):
                    inner = v[1:-1].strip()
                    cur[k] = [x.strip().strip('"').strip("'") for x in inner.split(",") if x.strip()] if inner else []
                    cur_list = None
                else:
                    cur[k] = v.strip('"').strip("'")
                    cur_list = None
    if cur is not None:
        entries.append(cur)
    return entries


try:
    try:
        import yaml  # type: ignore
    except ModuleNotFoundError:
        entries = parse_manifest_fallback(manifest_path)
        listed = sum(1 for raw in open(manifest_path, encoding="utf-8")
                     if raw[:1] in " \t" and raw.strip() and not raw.strip().startswith("#"))
        if listed and not any(e.get("secret_id") or e.get("env_var") or e.get("key") for e in entries):
            raise ValueError("no secret entry could be parsed from its 'secrets' list")
    else:
        cfg = yaml.safe_load(open(manifest_path, encoding="utf-8"))
        if cfg is None:
            cfg = {}
        if not isinstance(cfg, dict):
            raise ValueError(f"top level is a {type(cfg).__name__}, not a mapping")
        secrets_list = cfg.get("secrets") or []
        if not isinstance(secrets_list, list):
            raise ValueError(f"'secrets' is a {type(secrets_list).__name__}, not a list")
        entries = secrets_list
except Exception as exc:
    mark = getattr(exc, "problem_mark", None)
    where = f" (line {mark.line + 1})" if mark is not None else ""
    print(f"Secrets manifest {manifest_path} is not valid{where}: {type(exc).__name__}"
          + (f": {exc}" if isinstance(exc, ValueError) else ""))
    sys.exit(7)

def _unexpected(exc_type, exc, tb) -> None:
    print(f"secrets check failed unexpectedly: {exc_type.__name__}")
    sys.exit(8)


sys.excepthook = _unexpected


def _listed(e: dict, field: str) -> list:
    val = e.get(field) or []
    return val if isinstance(val, list) else [val]


required = [
    e for e in entries
    if isinstance(e, dict)
    and target_env in _listed(e, "envs")
    and target_env in _listed(e, "required_in")
]

if not required:
    print(f"No required secrets declared in manifest for ENV={target_env}")
    sys.exit(0)

# A required entry the check cannot look up is a manifest error, never a silently skipped secret.
id_field = "env_var" if target_env == "local" else "secret_id"
for idx, e in enumerate(required):
    ident = e.get("env_var") or e.get("key") if target_env == "local" else e.get("secret_id")
    if not str(ident or "").strip():
        name = str(e.get("key") or e.get("env_var") or e.get("secret_id") or f"#{idx + 1}")
        print(f"Secrets manifest {manifest_path} is not valid: required entry {name} for ENV={target_env} has no {id_field}")
        sys.exit(7)

if custom_cmd:
    proc = subprocess.run(["bash", "-c", custom_cmd], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    if proc.returncode == 0:
        print(f"Verified {len(required)} required secret(s) via READY_SECRETS_CMD")
        sys.exit(0)
    print(f"Secret check failed (exit {proc.returncode}): {proc.stdout.strip()}")
    sys.exit(1)

if target_env == "local":
    file_vals: dict[str, str] = {}
    if env_file and os.path.isfile(env_file):
        file_vals = cloud_context.parse_dotenv_file(pathlib.Path(env_file))

    missing: list[str] = []
    for e in required:
        env_var = str(e.get("env_var") or e.get("key") or "").strip()
        raw_env = os.environ.get(env_var, "").strip()
        if raw_env and not cloud_context.is_placeholder(raw_env):
            val = raw_env
        else:
            val = file_vals.get(env_var, "")
        if not val or cloud_context.is_placeholder(val):
            missing.append(env_var)

    if missing:
        print(f"Missing or placeholder local secret(s) in {env_file or 'config/local.env'}: {', '.join(missing)}")
        sys.exit(1)
    print(f"All {len(required)} required local secret(s) from scripts/secrets/manifest.yaml resolve")
    sys.exit(0)

# Cloud environment: verify each Secret Manager versions/latest using the resolved project & impersonation SA.
project = (
    cloud_project
    or os.environ.get("PROJECT")
    or os.environ.get("GCP_PROJECT")
    or os.environ.get("GOOGLE_CLOUD_PROJECT")
    or os.environ.get("PROJECT_ID")
    or ""
)
if not project:
    print(f"Cannot verify {len(required)} required Secret Manager secret(s) for ENV={target_env}: GCP project is unresolved")
    sys.exit(6)

gcloud = os.environ.get("GCLOUD_BIN", "gcloud")
gcloud_path = shutil.which(gcloud)
if not gcloud_path:
    print(f"Cannot verify {len(required)} required Secret Manager secret(s) in project {project}: '{gcloud}' not found")
    sys.exit(5)

# Runtime readers (internal/secrets/gsm, the hugo-bifrost init container, token-mint) access
# versions/latest, the highest-numbered version, which fails FAILED_PRECONDITION when that
# version is DISABLED or DESTROYED even if an older one is ENABLED; so latest itself is checked.
NOT_FOUND_RE = re.compile(r"NOT_FOUND|was not found|does not exist", re.IGNORECASE)
missing_sm: list[str] = []
errors: list[str] = []
for e in required:
    sid = str(e.get("secret_id")).strip()
    cmd = [
        gcloud_path, "secrets", "versions", "describe", "latest",
        f"--secret={sid}",
        "--project", project,
        "--format=value(state)",
    ]
    if imp_disabled != "1" and imp_sa:
        cmd.append(f"--impersonate-service-account={imp_sa}")
    try:
        res = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, timeout=60)
    except (OSError, subprocess.SubprocessError) as exc:
        errors.append(f"secret {sid} ({type(exc).__name__})")
        continue
    if res.returncode == 0:
        state = res.stdout.strip().upper()
        if state != "ENABLED":
            missing_sm.append(f"{sid} (latest version {state or 'state unknown'})")
    elif NOT_FOUND_RE.search(res.stderr or ""):
        missing_sm.append(f"{sid} (no versions)")
    else:
        errors.append(f"secret {sid} (exit {res.returncode}) {truncate_safe(redact(res.stderr), 200)}")

if errors:
    print(f"gcloud Secret Manager lookup failed in project {project} (auth, IAM or CLI error): {'; '.join(errors[:3])}")
    sys.exit(4)
if missing_sm:
    print(f"Secret Manager versions/latest not ENABLED in project {project}: {', '.join(missing_sm)}")
    sys.exit(1)
print(f"All {len(required)} required Secret Manager secret(s) have an ENABLED versions/latest in {project}")
sys.exit(0)
PYEOF
  )" || rc=$?

  local status fix
  case "$rc" in
    0)
      emit_json "secrets" "true" "ok" "$res" ""
      return 0
      ;;
    4)
      status="gcloud-error"
      fix="Run 'gcloud auth login' (or check the impersonated service account's roles/secretmanager.viewer) for ENV=${TARGET_ENV}"
      ;;
    5)
      status="missing-tool"
      fix="Install the Google Cloud CLI (or set GCLOUD_BIN) before 'make ready ENV=${TARGET_ENV}'"
      ;;
    6)
      status="missing-project"
      fix="Set PROJECT=<gcp-project> (or run 'make tf-apply ENV=${TARGET_ENV}' so it resolves from Terraform)"
      ;;
    7)
      status="invalid-manifest"
      fix="Fix ${MANIFEST_FILE}: a YAML mapping whose 'secrets' list gives every required entry its secret_id (cloud) or env_var (local)"
      ;;
    8)
      status="error"
      fix="Run 'bash scripts/ready.d/00-core.sh' with ENV=${TARGET_ENV} and inspect the secrets check"
      ;;
    *)
      status="missing"
      fix="Run 'bash scripts/secrets/bootstrap.sh ENV=${TARGET_ENV}' (or 'make up' locally)"
      ;;
  esac
  failures=$((failures + 1))
  emit_json "secrets" "false" "$status" "$res" "$fix"
}

# 8. token-mint (non-prod only: local, ci, dev)
check_token_mint() {
  local token_dist_note=""
  case "$TARGET_ENV" in
    local|ci|dev)
      ;;
    *)
      emit_json "token-mint" "true" "skipped" "hugo dev token is disabled outside local, ci, and dev (skipped for ENV=${TARGET_ENV})" ""
      return 0
      ;;
  esac

  # The JWT `iss` is the app URL (HUGO_TOKEN_ISSUER, else HUGO_BASE_URL) that hugo-cloud-api
  # validates; the API host only serves the /api/v1/me probe and is never the issuer.
  local issuer_url="${HUGO_TOKEN_ISSUER:-$BASE_URL}"
  issuer_url="${issuer_url%/}"
  # HUGO_ALLOW_LOOPBACK_ISSUER=1 is for test harnesses that run a non-local ENV against loopback.
  if [ "$TARGET_ENV" != "local" ] && [ "${HUGO_ALLOW_LOOPBACK_ISSUER:-0}" != "1" ]; then
    local issuer_host
    issuer_host="$(python3 -c 'import sys; from urllib.parse import urlparse; print((urlparse(sys.argv[1]).hostname or "").lower())' "$issuer_url" 2>/dev/null || true)"
    case "$issuer_host" in
      ""|localhost|127.*|::1|localtest.me|*.localtest.me|unresolved.invalid)
        failures=$((failures + 1))
        emit_json "token-mint" "false" "missing-issuer" "No app issuer URL for ENV=${TARGET_ENV} (HUGO_TOKEN_ISSUER/HUGO_BASE_URL resolved to '${issuer_url:-<empty>}'); refusing to mint a token whose iss hugo-cloud-api would reject" "Export HUGO_BASE_URL (or HUGO_TOKEN_ISSUER) to the ${TARGET_ENV} app URL, or run 'make tf-apply ENV=${TARGET_ENV}' so it resolves from Terraform"
        return 0
        ;;
    esac
  fi
  local expected_iss="${issuer_url:-https://hugo.localtest.me}"

  local signing_key token_out rc=0
  # A __GENERATE*__ placeholder in the environment does not shadow the env file's key.
  signing_key="${SESSION_SIGNING_KEY:-}"
  [[ "$signing_key" != __GENERATE*__ ]] || signing_key=""
  [ -n "$signing_key" ] || signing_key="$(env_file_get SESSION_SIGNING_KEY)"
  [[ "$signing_key" != __GENERATE*__ ]] || signing_key=""

  # In cloud non-prod (dev/ci), fetch hugo-session-signing-key from Secret Manager when unset locally.
  # Never silently fall back to DefaultLocalSigningKey if GSM lookup fails in cloud.
  if [ -z "$signing_key" ] && [ "$TARGET_ENV" != "local" ]; then
    if [ -z "$CLOUD_PROJECT" ]; then
      failures=$((failures + 1))
      emit_json "token-mint" "false" "missing-signing-key" "SESSION_SIGNING_KEY is unset and GCP PROJECT could not be resolved to fetch hugo-session-signing-key for ENV=${TARGET_ENV}" "Set PROJECT=<gcp-project> (or SESSION_SIGNING_KEY) and ensure 'hugo-session-signing-key' exists in Secret Manager"
      return 0
    fi
    local gcloud_bin="${GCLOUD_BIN:-gcloud}"
    if ! command -v "$gcloud_bin" >/dev/null 2>&1; then
      failures=$((failures + 1))
      emit_json "token-mint" "false" "missing-signing-key" "SESSION_SIGNING_KEY is unset and gcloud is unavailable to fetch hugo-session-signing-key for ENV=${TARGET_ENV}" "Install Google Cloud CLI or export SESSION_SIGNING_KEY before running 'make ready ENV=${TARGET_ENV}'"
      return 0
    fi
    local sm_args=(secrets versions access latest --secret=hugo-session-signing-key "--project=${CLOUD_PROJECT}")
    if [ "$CLOUD_IMPERSONATE_DISABLED" != "1" ] && [ -n "$CLOUD_IMPERSONATE_SA" ]; then
      sm_args+=("--impersonate-service-account=${CLOUD_IMPERSONATE_SA}")
    fi
    local sm_key sm_rc=0
    sm_key="$("$gcloud_bin" "${sm_args[@]}" 2>/dev/null)" || sm_rc=$?
    if [ "$sm_rc" -ne 0 ] || [ -z "$sm_key" ]; then
      failures=$((failures + 1))
      emit_json "token-mint" "false" "missing-signing-key" "Failed to fetch hugo-session-signing-key from Secret Manager in project ${CLOUD_PROJECT} (exit ${sm_rc}); refusing DefaultLocalSigningKey fallback for ENV=${TARGET_ENV}" "Run 'bash scripts/secrets/bootstrap.sh ENV=${TARGET_ENV}' and verify Secret Manager access for hugo-session-signing-key"
      return 0
    fi
    signing_key="$sm_key"
  fi

  if [ -n "${READY_TOKEN_CMD:-}" ]; then
    token_out="$(HUGO_ENV="$TARGET_ENV" HUGO_BASE_URL="$issuer_url" SESSION_SIGNING_KEY="$signing_key" bash -c "$READY_TOKEN_CMD" 2>&1)" || rc=$?
  elif [ -n "${READY_HUGO_BIN:-}" ]; then
    token_out="$(HUGO_ENV="$TARGET_ENV" HUGO_BASE_URL="$issuer_url" SESSION_SIGNING_KEY="$signing_key" "$READY_HUGO_BIN" dev token --user owner@acme.test --account acme --ttl 5m 2>&1)" || rc=$?
  else
    local go_bin="${GO:-go}"
    # A stale dist/ hugo may mint with an older issuer or claim set; go run builds this commit.
    current_dist_bin hugo
    token_dist_note="$_dist_note"
    if [ -n "$_dist_bin" ]; then
      token_out="$(HUGO_ENV="$TARGET_ENV" HUGO_BASE_URL="$issuer_url" SESSION_SIGNING_KEY="$signing_key" "$_dist_bin" dev token --user owner@acme.test --account acme --ttl 5m 2>&1)" || rc=$?
    else
      token_out="$(cd "$REPO_ROOT" && HUGO_ENV="$TARGET_ENV" HUGO_BASE_URL="$issuer_url" SESSION_SIGNING_KEY="$signing_key" "$go_bin" run ./cmd/hugo dev token --user owner@acme.test --account acme --ttl 5m 2>&1)" || rc=$?
    fi
  fi

  if [ "$rc" -ne 0 ]; then
    failures=$((failures + 1))
    emit_json "token-mint" "false" "error" "hugo dev token failed (exit ${rc})${token_dist_note}: ${token_out}" "Run 'bash scripts/secrets/bootstrap.sh ENV=${TARGET_ENV}' and verify 'go run ./cmd/hugo dev token --user <seed-persona-email>'"
    return 0
  fi

  local token
  token="$(printf '%s\n' "$token_out" | tail -n 1 | tr -d '\r\n ')"
  local jwt_check jwt_rc=0
  jwt_check="$(_MINTED_TOKEN="$token" _EXPECTED_ISS="$expected_iss" python3 - <<'PYEOF'
import base64, json, os, sys

tok = os.environ.get("_MINTED_TOKEN", "")
expected_iss = os.environ.get("_EXPECTED_ISS", "").rstrip("/")
parts = tok.split(".")
if len(parts) != 3 or not all(parts):
    print("minted token is not a valid 3-part JWT")
    sys.exit(1)

def b64json(seg: str) -> dict:
    pad = "=" * ((4 - len(seg) % 4) % 4)
    return json.loads(base64.urlsafe_b64decode(seg + pad).decode("utf-8"))

try:
    hdr = b64json(parts[0])
    claims = b64json(parts[1])
except Exception as exc:
    print(f"failed to decode minted JWT: {exc}")
    sys.exit(1)

if hdr.get("alg") != "EdDSA":
    print(f"expected JWT alg=EdDSA, got {hdr.get('alg')!r}")
    sys.exit(1)
if claims.get("token_use") != "test_session" or claims.get("acct") != "acme":
    print(f"unexpected JWT claims (token_use={claims.get('token_use')!r}, acct={claims.get('acct')!r})")
    sys.exit(1)
iss = str(claims.get("iss") or "").rstrip("/")
if iss != expected_iss:
    print(f"JWT iss {iss or '<missing>'} != expected app issuer {expected_iss}")
    sys.exit(1)
print(f"EdDSA test_session JWT validated for acct=acme, iss={iss}")
PYEOF
  )" || jwt_rc=$?

  if [ "$jwt_rc" -ne 0 ]; then
    failures=$((failures + 1))
    emit_json "token-mint" "false" "invalid-token" "hugo dev token produced invalid JWT: ${jwt_check}" "Inspect cmd/hugo/dev/token.go and SESSION_SIGNING_KEY"
    return 0
  fi

  # Probe GET /api/v1/me when cloud API is deployed (or READY_API_ME_URL / READY_REQUIRE_API_ME=1 is set).
  local should_probe_api=0
  local me_url="${READY_API_ME_URL:-}"
  if [ -z "$me_url" ] && [ -n "$API_BASE_URL" ]; then
    me_url="${API_BASE_URL}/api/v1/me"
  fi
  if [ -n "${READY_API_ME_URL:-}" ] || [ "${READY_REQUIRE_API_ME:-0}" = "1" ] || [ -f "${REPO_ROOT}/deploy/compose/services.d/cloud.yaml" ] || [ "$TARGET_ENV" != "local" ]; then
    should_probe_api=1
  fi

  if [ "$should_probe_api" -eq 0 ]; then
    emit_json "token-mint" "true" "minted" "hugo dev token minted valid ${jwt_check} (/api/v1/me deferred until hugo-cloud-api URL is deployed)${token_dist_note}" ""
    return 0
  fi
  if [ -z "$me_url" ]; then
    failures=$((failures + 1))
    emit_json "token-mint" "false" "missing-api-url" "hugo dev token minted valid ${jwt_check}, but the API /api/v1/me URL could not be resolved for ENV=${TARGET_ENV} (HUGO_API_URL/EDGE_API_URL/READY_API_ME_URL unset and no Terraform api_url)" "Export HUGO_API_URL (or READY_API_ME_URL), or run 'make tf-apply ENV=${TARGET_ENV}' so the API host resolves"
    return 0
  fi

  # Determine whether getMe in api/openapi/paths/me.yaml is still x-status: planned.
  local me_openapi="${READY_ME_OPENAPI_FILE:-${REPO_ROOT}/api/openapi/paths/me.yaml}"
  local me_is_planned="false"
  if [ "${READY_REQUIRE_LIVE_ME:-0}" != "1" ] && [ -r "$me_openapi" ]; then
    me_is_planned="$(python3 - "$me_openapi" <<'PYEOF'
import sys
path = sys.argv[1]
try:
    import yaml  # type: ignore
    doc = yaml.safe_load(open(path, encoding="utf-8")) or {}
    status = (((doc.get("/api/v1/me") or {}).get("get") or {}).get("x-status") or "")
    print("true" if str(status).strip().lower() == "planned" else "false")
except Exception:
    in_me = False
    planned = False
    for raw in open(path, encoding="utf-8"):
        if raw.startswith("/api/v1/me:"):
            in_me = True
        elif in_me and raw.startswith("/"):
            break
        elif in_me and "x-status:" in raw and "planned" in raw:
            planned = True
            break
    print("true" if planned else "false")
PYEOF
    )"
  fi

  local hdr body code
  hdr="$(mktemp)"
  body="$(mktemp)"
  code="$(printf 'header = "Authorization: Bearer %s"\n' "$token" | curl "${CURL_ARGS[@]}" -K - -D "$hdr" -o "$body" -w '%{http_code}' "$me_url" 2>/dev/null || true)"
  if ! printf '%s' "$code" | grep -Eq '^[0-9]{3}$'; then
    code="000"
  fi

  if [ "$code" = "200" ]; then
    # A web SPA fallback also answers 200 (text/html index.html); only a JSON object is a /me answer.
    local me_json
    me_json="$(python3 - "$hdr" "$body" <<'PYEOF'
import json, sys
ctype = ""
for line in open(sys.argv[1], encoding="utf-8", errors="replace"):
    name, sep, value = line.partition(":")
    if sep and name.strip().lower() == "content-type":
        ctype = value.split(";", 1)[0].strip().lower()
if ctype != "application/json":
    print(f"Content-Type {ctype or '<missing>'} is not application/json")
    sys.exit(0)
try:
    data = json.load(open(sys.argv[2], encoding="utf-8"))
except Exception as exc:
    print(f"body is not JSON ({type(exc).__name__})")
    sys.exit(0)
print("" if isinstance(data, dict) else f"body is a JSON {type(data).__name__}, not an object")
PYEOF
    )" || me_json="body could not be checked"
    rm -f "$hdr" "$body"
    if [ -z "$me_json" ]; then
      emit_json "token-mint" "true" "$code" "hugo dev token minted valid EdDSA JWT and GET /api/v1/me returned 200 application/json${token_dist_note}" ""
    else
      failures=$((failures + 1))
      emit_json "token-mint" "false" "not-json" "hugo dev token minted valid JWT, but GET /api/v1/me returned a non-JSON 200 (${me_json}); a web or SPA fallback answered instead of hugo-cloud-api" "Point HUGO_API_URL (or READY_API_ME_URL) at hugo-cloud-api, not the web app, and inspect 'make logs S=hugo-cloud-api'"
    fi
  elif [ "$code" = "501" ] && { [ "$me_is_planned" = "true" ] || [ "${READY_ALLOW_PLANNED:-0}" = "1" ]; }; then
    local problem_ok
    problem_ok="$(python3 - "$hdr" "$body" <<'PYEOF'
import json, sys
hdr_text = open(sys.argv[1], encoding="utf-8", errors="replace").read().lower()
has_ct = "application/problem+json" in hdr_text
try:
    data = json.load(open(sys.argv[2], encoding="utf-8"))
except Exception:
    data = {}
valid_body = isinstance(data, dict) and (data.get("code") == "not_implemented" or data.get("status") == 501)
print("true" if (has_ct and valid_body) else "false")
PYEOF
    )"
    rm -f "$hdr" "$body"
    if [ "$problem_ok" = "true" ]; then
      emit_json "token-mint" "true" "$code" "hugo dev token minted valid EdDSA JWT and GET /api/v1/me returned planned 501 application/problem+json (pre-AUTH-ENFORCER)${token_dist_note}" ""
    else
      failures=$((failures + 1))
      emit_json "token-mint" "false" "$code" "hugo dev token minted valid JWT, but GET /api/v1/me returned invalid 501 (expected application/problem+json with code=not_implemented)" "Inspect hugo-cloud-api planned route handler via 'make logs S=hugo-cloud-api'"
    fi
  else
    rm -f "$hdr" "$body"
    failures=$((failures + 1))
    emit_json "token-mint" "false" "$code" "hugo dev token minted valid JWT, but GET /api/v1/me expected 200 (got HTTP ${code}, planned=${me_is_planned})" "Run 'make up' (or 'make deploy ENV=${TARGET_ENV} REL=<release>') and inspect 'make logs S=hugo-cloud-api'"
  fi
}

for _core_check in check_ingress check_postgres check_redis check_buckets check_mail check_migrations check_secrets check_token_mint; do
  "$_core_check"
done
_core_done=1

[ "$failures" -eq 0 ]
