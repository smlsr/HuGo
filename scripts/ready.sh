#!/usr/bin/env bash
# HUGO readiness contract runner (INF-READY; docs/spec/INFRA.md).
# Executes every executable `scripts/ready.d/*.sh` check in deterministic order for
# ENV=local|<cloud env>, scrubs secrets/PII from diagnostics, validates output against
# `scripts/ready/schema.json`, atomically writes `ready.json`, and exits 0 iff ok==true.
#
# Usage:
#   scripts/ready.sh [--env <env>] [--out <ready.json>] [--dir <ready.d>]
#                    [--schema <schema.json>] [--base-url <url>] [--quiet]
set -euo pipefail
export PYTHONDONTWRITEBYTECODE=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

TARGET_ENV="${ENV:-${HUGO_ENV:-local}}"
OUT_FILE="${READY_OUT:-${REPO_ROOT}/ready.json}"
CHECKS_DIR="${READY_CHECKS_DIR:-${SCRIPT_DIR}/ready.d}"
SCHEMA_FILE="${READY_SCHEMA:-${SCRIPT_DIR}/ready/schema.json}"
BASE_URL_ARG="${HUGO_BASE_URL:-}"
QUIET=0

usage() {
  sed -n '2,9p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env)
      TARGET_ENV="${2:?--env requires a value}"
      shift 2
      ;;
    --env=*)
      TARGET_ENV="${1#--env=}"
      shift
      ;;
    ENV=*)
      TARGET_ENV="${1#ENV=}"
      shift
      ;;
    --out)
      OUT_FILE="${2:?--out requires a path}"
      shift 2
      ;;
    --out=*)
      OUT_FILE="${1#--out=}"
      shift
      ;;
    --dir)
      CHECKS_DIR="${2:?--dir requires a directory}"
      shift 2
      ;;
    --dir=*)
      CHECKS_DIR="${1#--dir=}"
      shift
      ;;
    --schema)
      SCHEMA_FILE="${2:?--schema requires a path}"
      shift 2
      ;;
    --schema=*)
      SCHEMA_FILE="${1#--schema=}"
      shift
      ;;
    --base-url)
      BASE_URL_ARG="${2:?--base-url requires a URL}"
      shift 2
      ;;
    --base-url=*)
      BASE_URL_ARG="${1#--base-url=}"
      shift
      ;;
    --quiet|-q)
      QUIET=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'ready.sh: unknown argument: %s\n' "$1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

TARGET_ENV="$(printf '%s' "$TARGET_ENV" | tr '[:upper:]' '[:lower:]')"
if [[ ! "$TARGET_ENV" =~ ^[a-z0-9]+(-[a-z0-9]+)*$ ]]; then
  printf 'ready.sh: invalid ENV %q (expected ^[a-z0-9]+(-[a-z0-9]+)*$, as in scripts/ready/schema.json)\n' "$TARGET_ENV" >&2
  exit 2
fi

if [ ! -d "$CHECKS_DIR" ]; then
  printf 'ready.sh: checks directory not found: %s\n' "$CHECKS_DIR" >&2
  exit 2
fi
# Drop-ins run with cwd=REPO_ROOT, so relative paths are resolved against the caller's cwd first.
CHECKS_DIR="$(cd "$CHECKS_DIR" && pwd)"

# Resolve 5-part build version once from root VERSION + scripts/buildinfo.sh (never hard-coded).
BUILD_VERSION="${EXPECTED_VERSION:-}"
if [ -z "$BUILD_VERSION" ]; then
  BUILD_VERSION="$(cd "$REPO_ROOT" && bash "${REPO_ROOT}/scripts/buildinfo.sh" --version)"
fi
if [[ ! "$BUILD_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.([0-9a-f]{9}|dev)$ ]]; then
  printf 'ready.sh: invalid 5-part build version %q\n' "$BUILD_VERSION" >&2
  exit 2
fi

# Resolve env file and default HUGO_BASE_URL / cloud context.
ENV_FILE="${HUGO_ENV_FILE:-${ENV_FILE:-}}"
if [ -z "$ENV_FILE" ]; then
  if [ -f "${REPO_ROOT}/config/${TARGET_ENV}.env" ]; then
    ENV_FILE="${REPO_ROOT}/config/${TARGET_ENV}.env"
  elif [ "$TARGET_ENV" = "local" ]; then
    ENV_FILE="${REPO_ROOT}/config/local.env"
  fi
fi
case "$ENV_FILE" in
  ""|/*) ;;
  *) ENV_FILE="${PWD}/${ENV_FILE}" ;;
esac
case "${TF_ENVS_DIR:-}" in
  ""|/*) ;;
  *) export TF_ENVS_DIR="${PWD}/${TF_ENVS_DIR}" ;;
esac
# EDGE_TF_OUTPUTS_JSON is a path or inline JSON (cloud_context.read_outputs_override).
case "${EDGE_TF_OUTPUTS_JSON:-}" in
  ""|/*|"{"*) ;;
  *) export EDGE_TF_OUTPUTS_JSON="${PWD}/${EDGE_TF_OUTPUTS_JSON}" ;;
esac

TEMP_TF_ENVS_DIR=""
TEMP_EDGE_TF_JSON=""
cleanup_ready_tmp() {
  if [ -n "$TEMP_TF_ENVS_DIR" ] && [ -d "$TEMP_TF_ENVS_DIR" ]; then
    rm -rf "$TEMP_TF_ENVS_DIR"
  fi
  if [ -n "$TEMP_EDGE_TF_JSON" ] && [ -f "$TEMP_EDGE_TF_JSON" ]; then
    rm -f "$TEMP_EDGE_TF_JSON"
  fi
}
trap cleanup_ready_tmp EXIT

if [ "$TARGET_ENV" = "local" ]; then
  if [ -z "$BASE_URL_ARG" ] && [ -n "$ENV_FILE" ] && [ -r "$ENV_FILE" ]; then
    BASE_URL_ARG="$(python3 -c 'import pathlib, sys; sys.path.insert(0, sys.argv[1]); import cloud_context; print(cloud_context.parse_dotenv_file(pathlib.Path(sys.argv[2])).get("HUGO_BASE_URL", ""))' "${SCRIPT_DIR}/ready" "$ENV_FILE")"
  fi
  if [ -z "$BASE_URL_ARG" ]; then
    BASE_URL_ARG="https://hugo.localtest.me"
  fi
else
  # cloud_context.py resolves impersonation (environment, env file, config/env/<env>.yaml,
  # backend.hcl) and the anchor project; drop-ins such as 50-edge.sh and 41-otel-cloud.sh then see
  # only inputs that agree with it (below).
  CLOUD_CTX_JSON="$(python3 "${SCRIPT_DIR}/ready/cloud_context.py" "$REPO_ROOT" "$TARGET_ENV" "${ENV_FILE:-}")"
  # Every scalar field, read once into _CTXV_<key> (bash 3.2 has no associative arrays):
  # booleans as 1/0, lists one item per line.
  while IFS= read -r -d '' _ctx_k && IFS= read -r -d '' _ctx_v; do
    printf -v "_CTXV_${_ctx_k}" '%s' "$_ctx_v"
  done < <(python3 -c 'import json, re, sys
for k, v in json.loads(sys.argv[1]).items():
    if isinstance(v, dict) or not re.fullmatch(r"[a-z_][a-z0-9_]*", k):
        continue
    v = "1" if v is True else ("0" if v is False else ("\n".join(map(str, v)) if isinstance(v, list) else str(v or "")))
    sys.stdout.write(k + "\0" + v.replace("\0", "") + "\0")' "$CLOUD_CTX_JSON")
  _ctx_get() { local _ctx_var="_CTXV_$1"; printf '%s\n' "${!_ctx_var:-}"; }
  _ctx_base="$(_ctx_get base_url)"
  _ctx_api="$(_ctx_get api_url)"
  _ctx_otlp="$(_ctx_get otlp_url)"
  _ctx_domain="$(_ctx_get edge_domain)"
  _ctx_cert="$(_ctx_get edge_cert_name)"
  _ctx_proj="$(_ctx_get project)"
  _ctx_imp_disabled="$(_ctx_get impersonate_disabled)"
  _ctx_imp_sa="$(_ctx_get impersonate_sa)"
  _ctx_blobs="$(_ctx_get blobs_bucket)"
  _ctx_releases="$(_ctx_get releases_bucket)"
  _ctx_plugins="$(_ctx_get plugins_bucket)"

  if [ -z "$BASE_URL_ARG" ] && [ -n "$_ctx_base" ]; then
    BASE_URL_ARG="$_ctx_base"
  fi
  if [ -n "$_ctx_api" ]; then
    export HUGO_API_URL="$_ctx_api"
  fi
  if [ -n "$_ctx_otlp" ]; then
    export HUGO_OTLP_URL="$_ctx_otlp"
  fi
  if [ -z "${EDGE_BASE_DOMAIN:-}" ] && [ -n "$_ctx_domain" ]; then
    export EDGE_BASE_DOMAIN="$_ctx_domain"
  fi
  if [ -z "${EDGE_APP_URL:-}" ] && [ -n "$BASE_URL_ARG" ]; then
    export EDGE_APP_URL="$BASE_URL_ARG"
  fi
  if [ -z "${EDGE_API_URL:-}" ] && [ -n "$_ctx_api" ]; then
    export EDGE_API_URL="$_ctx_api"
  fi
  if [ -z "${EDGE_OTLP_URL:-}" ] && [ -n "$_ctx_otlp" ]; then
    export EDGE_OTLP_URL="$_ctx_otlp"
  fi
  if [ -z "${EDGE_CERT_NAME:-}" ] && [ -n "$_ctx_cert" ]; then
    export EDGE_CERT_NAME="$_ctx_cert"
  fi
  if [ -n "$_ctx_proj" ]; then
    export PROJECT="$_ctx_proj"
  fi
  if [ -n "$_ctx_blobs" ]; then
    export BLOBS_BUCKET="$_ctx_blobs"
  fi
  if [ -n "$_ctx_releases" ]; then
    export RELEASES_BUCKET="$_ctx_releases"
  fi
  if [ -n "$_ctx_plugins" ]; then
    export PLUGINS_BUCKET="$_ctx_plugins"
  fi
  if [ "$_ctx_imp_disabled" = "1" ]; then
    export NO_IMPERSONATE=1
    export IMPERSONATE_SA=""
    export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=""
    export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT=""
  elif [ -n "$_ctx_imp_sa" ]; then
    export IMPERSONATE_SA="$_ctx_imp_sa"
    export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$_ctx_imp_sa"
    export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$_ctx_imp_sa"
  else
    # gcloud and the drop-ins read the GOOGLE_/CLOUDSDK_ names first, so a stale or foreign SA
    # left in the caller's environment must not survive a context that resolved none.
    export IMPERSONATE_SA=""
    export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=""
    export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT=""
  fi

  # A Terraform env dir whose backend.hcl, tfvars or cached backend names another project is
  # replaced by an empty dir; one whose impersonate_service_account must not be used (disabled,
  # or another SA chosen) by a mirror without it. Override outputs for another project are dropped.
  _src_env_dir="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}/${TARGET_ENV}"
  if [ "$(_ctx_get tf_dir_foreign)" = "1" ]; then
    TEMP_TF_ENVS_DIR="$(mktemp -d)"
    export TF_ENVS_DIR="$TEMP_TF_ENVS_DIR"
  elif [ "$(_ctx_get tf_dir_strip)" = "1" ] && [ -d "$_src_env_dir" ]; then
    TEMP_TF_ENVS_DIR="$(mktemp -d)"
    python3 "${SCRIPT_DIR}/ready/cloud_context.py" --mirror-tf "$_src_env_dir" "$TEMP_TF_ENVS_DIR" >/dev/null
    export TF_ENVS_DIR="$TEMP_TF_ENVS_DIR"
  fi
  while IFS= read -r _foreign_key; do
    [ -z "$_foreign_key" ] || unset "$_foreign_key"
  done <<<"$(_ctx_get foreign_outputs_env)"
  READY_CLOUD_CONFIG_ERRORS="$(_ctx_get config_errors)"
  export READY_CLOUD_CONFIG_ERRORS
  # Drop-ins only ever see the secret-stripped outputs of the anchor project, in a 0600 copy,
  # even when the caller preset EDGE_TF_OUTPUTS_JSON; with none, the variable is unset.
  TEMP_EDGE_TF_JSON="$(mktemp)"
  chmod 0600 "$TEMP_EDGE_TF_JSON"
  if python3 -c 'import json, sys
outs = json.loads(sys.argv[1]).get("safe_tf_outputs")
if not outs:
    sys.exit(1)
open(sys.argv[2], "w", encoding="utf-8").write(json.dumps(outs, indent=2))' "$CLOUD_CTX_JSON" "$TEMP_EDGE_TF_JSON"; then
    export EDGE_TF_OUTPUTS_JSON="$TEMP_EDGE_TF_JSON"
  else
    rm -f "$TEMP_EDGE_TF_JSON"
    TEMP_EDGE_TF_JSON=""
    unset EDGE_TF_OUTPUTS_JSON
  fi
fi

# In a cloud ENV a URL that did not resolve points at a reserved, never-resolving host
# (RFC 6761 .invalid), so no drop-in falls back to https://hugo.localtest.me or 127.0.0.1;
# the cloud-urls check names what is missing. ENV=ci is a GKE env too (slow-install runs
# `make ready ENV=ci`); an explicit --base-url/HUGO_BASE_URL is kept as given.
READY_CLOUD_UNRESOLVED=""
case "$TARGET_ENV" in
  local) ;;
  *)
    export READY_UNRESOLVED_URL="https://unresolved.invalid"
    if [ -z "$BASE_URL_ARG" ]; then
      BASE_URL_ARG="$READY_UNRESOLVED_URL"
      READY_CLOUD_UNRESOLVED="HUGO_BASE_URL"
    fi
    if [ -z "${HUGO_API_URL:-${HUGO_API_BASE_URL:-${API_BASE_URL:-${EDGE_API_URL:-}}}}" ]; then
      export HUGO_API_URL="$READY_UNRESOLVED_URL"
      READY_CLOUD_UNRESOLVED="${READY_CLOUD_UNRESOLVED:+${READY_CLOUD_UNRESOLVED} }HUGO_API_URL"
    fi
    if [ -z "${HUGO_OTLP_URL:-}" ]; then
      if [ -n "${EDGE_OTLP_URL:-}" ]; then
        export HUGO_OTLP_URL="$EDGE_OTLP_URL"
      else
        export HUGO_OTLP_URL="$READY_UNRESOLVED_URL"
        READY_CLOUD_UNRESOLVED="${READY_CLOUD_UNRESOLVED:+${READY_CLOUD_UNRESOLVED} }HUGO_OTLP_URL"
      fi
    fi
    ;;
esac
export READY_CLOUD_UNRESOLVED

export ENV="$TARGET_ENV"
export HUGO_ENV="$TARGET_ENV"
export HUGO_REPO_ROOT="$REPO_ROOT"
export EXPECTED_VERSION="$BUILD_VERSION"
if [ -n "$BASE_URL_ARG" ]; then
  export HUGO_BASE_URL="$BASE_URL_ARG"
fi

# hugo-fakes is a compose service; the GKE chart deploys it only when READY_CLOUD_FAKES=1. A
# non-local ENV aimed at a loopback/localtest base (a local harness) still probes the fakes.
_base_host="${BASE_URL_ARG#*://}"
_base_host="${_base_host%%[/?#]*}"
_base_host="${_base_host##*@}"
case "$_base_host" in
  \[*\]*) _base_host="${_base_host%%]*}]" ;;
  *) _base_host="${_base_host%%:*}" ;;
esac
_base_host="$(printf '%s' "$_base_host" | tr '[:upper:]' '[:lower:]')"
# The skip is for cloud ENVs only: a READY_SKIP_CLOUD_FAKES=1 left in the caller's shell never
# drops the local hugo-fakes checks.
if [ "$TARGET_ENV" = "local" ]; then
  READY_SKIP_CLOUD_FAKES=0
elif [ -z "${READY_SKIP_CLOUD_FAKES+x}" ]; then
  READY_SKIP_CLOUD_FAKES=0
  if [ "$TARGET_ENV" != "local" ] && [ "${READY_CLOUD_FAKES:-0}" != "1" ]; then
    case "$_base_host" in
      127.*|localhost|"[::1]"|::1|localtest.me|*.localtest.me) ;;
      *) READY_SKIP_CLOUD_FAKES=1 ;;
    esac
  fi
fi
export READY_SKIP_CLOUD_FAKES

if [ -n "$ENV_FILE" ]; then
  export HUGO_ENV_FILE="$ENV_FILE"
fi

python3 - "$REPO_ROOT" "$TARGET_ENV" "$BUILD_VERSION" "$CHECKS_DIR" "$OUT_FILE" "$SCHEMA_FILE" "$QUIET" <<'PYEOF'
import datetime
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

repo_root = Path(sys.argv[1])
target_env = sys.argv[2]
build_version = sys.argv[3]
checks_dir = Path(sys.argv[4])
out_file = Path(sys.argv[5])
schema_file = Path(sys.argv[6])
quiet = sys.argv[7] == "1"

sys.path.insert(0, str(repo_root / "scripts" / "ready"))
from redact import redact, truncate_safe  # type: ignore  # noqa: E402
import validate  # type: ignore  # noqa: E402


def sanitize_id(raw: str) -> str:
    cleaned = re.sub(r"[^a-z0-9._-]+", "-", raw.lower()).strip("._-")
    return cleaned or "check"


scripts = sorted(
    [p for p in checks_dir.iterdir() if p.is_file() and p.name.endswith(".sh") and os.access(p, os.X_OK)],
    key=lambda p: p.name,
)

if not scripts:
    sys.stderr.write(f"ready.sh: no executable *.sh checks found in {checks_dir}\n")
    raise SystemExit(2)

checks: list[dict] = []
by_id: dict[str, int] = {}

def record_check(entry: dict) -> None:
    cid = sanitize_id(str(entry.get("id") or "check"))
    raw_ok = entry.get("ok")
    # Only a JSON boolean counts: bool("false") is True and would also clear the fix.
    ok = raw_ok is True
    status = redact(str(entry.get("status") or ("ok" if ok else "error"))).strip() or ("ok" if ok else "error")
    detail = redact(str(entry.get("detail") or ""))
    fix = redact(str(entry.get("fix") or ""))
    if not isinstance(raw_ok, bool):
        status = "invalid-ok"
        detail = truncate_safe(redact(f"check emitted non-boolean \"ok\" ({type(raw_ok).__name__}); treated as failed"
                                      + (f": {detail}" if detail else "")), 400)
    if status == "skipped" and not ok:
        # schema.json: a skipped check is ok=true; a failing one that says "skipped" is a failure.
        status = "failed"
    if ok:
        fix = ""
    elif not fix:
        fix = f"Inspect logs and re-run 'make ready ENV={target_env}'"
    normalized = {
        "id": cid,
        "ok": ok,
        "status": status,
        "detail": detail,
        "fix": fix,
    }
    if cid in by_id:
        existing_idx = by_id[cid]
        # Never overwrite a failing entry with a later passing duplicate.
        if checks[existing_idx]["ok"] or not normalized["ok"]:
            checks[existing_idx] = normalized
    else:
        by_id[cid] = len(checks)
        checks.append(normalized)


config_errors = [e for e in os.environ.get("READY_CLOUD_CONFIG_ERRORS", "").splitlines() if e.strip()]
if config_errors:
    record_check({
        "id": "cloud-config",
        "ok": False,
        "status": "invalid-config",
        "detail": truncate_safe(redact("; ".join(config_errors)), 400) + "; its settings were ignored",
        "fix": f"Fix the YAML syntax of config/env/{target_env}.yaml (or READY_ENV_CONFIG)",
    })

unresolved = os.environ.get("READY_CLOUD_UNRESOLVED", "").split()
if unresolved:
    record_check({
        "id": "cloud-urls",
        "ok": False,
        "status": "unresolved",
        "detail": f"{', '.join(unresolved)} could not be resolved for ENV={target_env}; probes that need "
        f"them target {os.environ.get('READY_UNRESOLVED_URL', '')} and fail instead of reaching a local stack",
        "fix": f"Run 'make tf-apply ENV={target_env}' so the edge hosts resolve from Terraform, or export "
        f"{'/'.join(unresolved)}",
    })

# Every drop-in decides for itself (from ENV/HUGO_ENV) whether it applies, skips, or fails
# closed, so all of them run in lexical order for every environment.
for script in scripts:
    proc = subprocess.run(
        ["bash", str(script)],
        cwd=str(repo_root),
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    emitted: list[dict] = []
    parse_errors: list[str] = []
    for raw_line in proc.stdout.splitlines():
        line = raw_line.strip()
        if not line:
            continue
        try:
            obj = json.loads(line)
        except json.JSONDecodeError:
            parse_errors.append(line)
            continue
        if isinstance(obj, dict) and "id" in obj and "ok" in obj:
            emitted.append(obj)
        else:
            parse_errors.append(line)

    for obj in emitted:
        record_check(obj)

    stem = sanitize_id(re.sub(r"^[0-9]+-", "", script.stem))
    rel = script.relative_to(repo_root) if script.is_relative_to(repo_root) else script
    stderr_text = proc.stderr.strip()
    if parse_errors:
        record_check({
            "id": f"{stem}-parse-error",
            "ok": False,
            "status": "parse-error",
            "detail": truncate_safe(redact(f"{script.name} printed {len(parse_errors)} stdout line(s) that are not "
                                           f"check objects: " + "; ".join(parse_errors[:3])), 400),
            "fix": f"Make {script.name} print exactly one JSON check object per stdout line (diagnostics go to stderr)",
        })
    # A drop-in exits 1 after recording a failing check. Any other exit (signal, syntax error,
    # `set -e` abort), an exit without a failing check, or one that left stderr or stray stdout
    # behind means checks after the abort were never recorded.
    has_failure = any(obj.get("ok") is not True for obj in emitted)
    aborted = proc.returncode != 0 and (
        proc.returncode not in (0, 1) or not has_failure or bool(stderr_text) or bool(parse_errors)
    )
    if aborted:
        how = f"was killed by signal {-proc.returncode}" if proc.returncode < 0 else f"exited {proc.returncode}"
        if stderr_text:
            output = stderr_text
        elif parse_errors:
            output = "non-JSON output: " + "; ".join(parse_errors[:2])
        else:
            output = "no stderr"
        record_check({
            "id": f"{stem}-runner-error",
            "ok": False,
            "status": "error",
            "detail": truncate_safe(redact(output), 400)
            + f" — {script.name} {how} after recording {len(emitted)} check(s); later checks may not have run",
            "fix": f"Inspect and run 'bash {rel}'",
        })
    elif proc.returncode == 0 and not emitted:
        record_check({
            "id": stem,
            "ok": False,
            "status": "no-output",
            "detail": f"{script.name} exited 0 without emitting any JSON check lines",
            "fix": f"Ensure {script.name} emits one JSON object per check to stdout",
        })

overall_ok = bool(checks) and all(c["ok"] for c in checks)
checked_at = datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")

payload = {
    "env": target_env,
    "version": build_version,
    "ok": overall_ok,
    "checkedAt": checked_at,
    "checks": checks,
}

# Validate against scripts/ready/schema.json before writing atomically.
schema = json.loads(schema_file.read_text(encoding="utf-8"))
schema_errors = validate.validate_ready_doc(payload, schema)
if schema_errors:
    for err in schema_errors:
        sys.stderr.write(f"ready.sh: generated ready.json failed schema validation: {err}\n")
    raise SystemExit(2)

out_file.parent.mkdir(parents=True, exist_ok=True)
fd, tmp_name = tempfile.mkstemp(prefix=".ready.", suffix=".tmp", dir=str(out_file.parent))
try:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(payload, fh, indent=2)
        fh.write("\n")
    os.replace(tmp_name, out_file)
except Exception:
    if os.path.exists(tmp_name):
        os.unlink(tmp_name)
    raise

if not quiet:
    passed = sum(1 for c in checks if c["ok"] and c["status"] != "skipped")
    skipped = sum(1 for c in checks if c["ok"] and c["status"] == "skipped")
    failed = sum(1 for c in checks if not c["ok"])
    print(f"[ready] env={target_env} version={build_version} ok={str(overall_ok).lower()} passed={passed} skipped={skipped} failed={failed} out={out_file}")
    for c in checks:
        tag = "SKIP" if (c["ok"] and c["status"] == "skipped") else ("PASS" if c["ok"] else "FAIL")
        print(f"  [{tag}] {c['id']:22s} status={c['status']:10s} {c['detail']}")
        if not c["ok"] and c["fix"]:
            print(f"         fix: {c['fix']}")

raise SystemExit(0 if overall_ok else 1)
PYEOF
