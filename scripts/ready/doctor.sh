#!/usr/bin/env bash
# HUGO environment doctor (INF-READY; docs/spec/INSTALL.md §Doctor).
# 1. Checks tool versions (go 1.26.12, node, pnpm, flutter, docker, terraform, helm, gcloud, kubectl).
# 2. Runs scripts/ready.sh (or reads --ready-file / DOCTOR_READY_FILE, or the existing ready.json
#    with --no-run-ready / DOCTOR_SKIP_READY=1; --run-ready forces a fresh run) and
#    prints every ready.json failure with its exact actionable fix command.
# 3. Lists `needs_terms` Vertex AI models from vertex-models.json (if present).
# 4. Lists unsigned artifacts from dist/release.json (if present).
#
# Usage:
#   scripts/ready/doctor.sh [--env <env>] [--out <ready.json>] [--dir <ready.d>]
#                           [--ready-file <path>] [--no-run-ready] [--run-ready]
set -euo pipefail
export PYTHONDONTWRITEBYTECODE=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

TARGET_ENV="${ENV:-${HUGO_ENV:-local}}"
OUT_FILE="${READY_OUT:-${READY_FILE:-${READY_JSON_PATH:-${REPO_ROOT}/ready.json}}}"
CHECKS_DIR="${READY_CHECKS_DIR:-${REPO_ROOT}/scripts/ready.d}"
READY_FILE_IN="${DOCTOR_READY_FILE:-}"
SKIP_READY="${DOCTOR_SKIP_READY:-0}"
VERTEX_FILE="${VERTEX_MODELS_FILE:-${REPO_ROOT}/vertex-models.json}"
RELEASE_FILE="${RELEASE_JSON_FILE:-${REPO_ROOT}/dist/release.json}"
REQUIRED_GO_VERSION="${GO_REQUIRED_VERSION:-1.26.12}"
LOCAL_ENV_FILE="${REPO_ROOT}/config/local.env"
COMPOSE_PROJECT="${COMPOSE_PROJECT_NAME:-}"
if [ -z "$COMPOSE_PROJECT" ] && [ -r "$LOCAL_ENV_FILE" ]; then
  # Same rules as ParseEnvFile (internal/secrets/env): `export` prefix, spaces around `=`, quotes
  # and escapes, `#` comments after whitespace, empty or __GENERATE*__ values unset, last wins.
  COMPOSE_PROJECT="$(python3 -c '
import re, sys
val = ""
for line in open(sys.argv[1], encoding="utf-8", errors="replace"):
    line = line.strip()
    if line.startswith("export "):
        line = line[len("export "):].strip()
    key, eq, raw = line.partition("=")
    if not eq or key.strip() != "COMPOSE_PROJECT_NAME":
        continue
    lead = raw[:1] in (" ", "\t")
    raw = raw.strip()
    if not raw or (lead and raw.startswith("#")):
        v = ""
    elif raw[0] == "\x27":
        end = raw.find("\x27", 1)
        v = raw[1:end] if end != -1 else ""
    elif raw[0] == "\"":
        out, esc, v = [], False, ""
        for c in raw[1:]:
            if esc:
                out.append({"n": "\n", "r": "\r", "t": "\t", "\\": "\\", "\"": "\""}.get(c, "\\" + c))
                esc = False
            elif c == "\\":
                esc = True
            elif c == "\"":
                v = "".join(out)
                break
            else:
                out.append(c)
    else:
        m = re.search(r"[ \t]#", raw)
        v = raw[: m.start()].strip() if m else raw
    val = "" if v.startswith("__GENERATE") and v.endswith("__") else v
print(val.strip())
' "$LOCAL_ENV_FILE" 2>/dev/null || true)"
fi
COMPOSE_PROJECT="${COMPOSE_PROJECT:-hugo}"

FORCE_RUN=0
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
    --ready-file)
      READY_FILE_IN="${2:?--ready-file requires a path}"
      FORCE_RUN=0
      shift 2
      ;;
    --ready-file=*)
      READY_FILE_IN="${1#--ready-file=}"
      [ -n "$READY_FILE_IN" ] || { printf 'doctor.sh: --ready-file requires a path\n' >&2; exit 2; }
      FORCE_RUN=0
      shift
      ;;
    --no-run-ready)
      SKIP_READY=1
      FORCE_RUN=0
      shift
      ;;
    --run-ready)
      FORCE_RUN=1
      READY_FILE_IN=""
      SKIP_READY=0
      shift
      ;;
    -h|--help)
      sed -n '2,10p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      printf 'doctor.sh: unknown argument: %s\n' "$1" >&2
      exit 2
      ;;
  esac
done
TARGET_ENV="$(printf '%s' "$TARGET_ENV" | tr '[:upper:]' '[:lower:]')"
# A ready file (--ready-file or DOCTOR_READY_FILE) is read, never regenerated, unless --run-ready.
if [ -n "$READY_FILE_IN" ] && [ "$FORCE_RUN" != "1" ]; then
  SKIP_READY=1
fi
aux_rc=0

echo "== Tool versions =="
check_tool() {
  local name="$1"
  local required_ver="$2"
  local hint="$3"
  shift 3
  if ! command -v "$name" >/dev/null 2>&1; then
    printf '  [MISS] %-10s not found on PATH — %s\n' "$name" "$hint"
    return 0
  fi
  local ver
  ver="$("$@" 2>/dev/null | head -n 1 || true)"
  ver="${ver:-installed}"
  if [ -n "$required_ver" ] && [[ "$ver" != *"$required_ver"* ]]; then
    printf '  [WARN] %-10s %s (expected %s) — %s\n' "$name" "$ver" "$required_ver" "$hint"
  else
    printf '  [OK]   %-10s %s\n' "$name" "$ver"
  fi
}

check_tool "go"        "$REQUIRED_GO_VERSION" "Install Go ${REQUIRED_GO_VERSION} (https://go.dev/dl/)" go version
check_tool "node"      "" "Install Node.js 22 LTS" node --version
check_tool "pnpm"      "" "Install pnpm 10 (corepack enable && corepack prepare pnpm@10 --activate)" pnpm --version
check_tool "flutter"   "" "Install Flutter stable SDK (https://docs.flutter.dev/get-started/install)" flutter --version
check_tool "docker"    "" "Install Docker Engine / Docker Desktop with Compose v2" docker --version
check_tool "terraform" "" "Install Terraform >= 1.7.0 (https://developer.hashicorp.com/terraform/install)" terraform version
check_tool "helm"      "" "Install Helm v3 (https://helm.sh/docs/intro/install/)" helm version --short
check_tool "gcloud"    "" "Install Google Cloud SDK + gke-gcloud-auth-plugin" gcloud --version
check_tool "kubectl"   "" "Install kubectl (gcloud components install kubectl gke-gcloud-auth-plugin)" kubectl version --client

echo ""
echo "== Workspace prerequisites =="
prereq_rc=0
for req_file in "VERSION" "config/local.env.example" "scripts/secrets/manifest.yaml"; do
  if [ -r "${REPO_ROOT}/${req_file}" ]; then
    printf '  [OK]   %s\n' "$req_file"
  else
    printf '  [FAIL] missing %s\n' "$req_file"
    prereq_rc=1
  fi
done

echo ""
echo "== Readiness (${TARGET_ENV}) =="

stack_running=0
if [ "$TARGET_ENV" = "local" ] && command -v docker >/dev/null 2>&1; then
  # `make up` reads config/local.env, so `ps` resolves the same project and interpolation.
  compose_env_args=()
  if [ -r "$LOCAL_ENV_FILE" ]; then
    compose_env_args=(--env-file "$LOCAL_ENV_FILE")
  fi
  compose_ids="$(docker compose ${compose_env_args[@]+"${compose_env_args[@]}"} -p "$COMPOSE_PROJECT" ps -q 2>/dev/null || true)"
  if [ -z "$compose_ids" ] && [ "$COMPOSE_PROJECT" = "hugo" ]; then
    compose_ids="$(docker compose ${compose_env_args[@]+"${compose_env_args[@]}"} -f "${REPO_ROOT}/deploy/compose/core/compose.yaml" ps -q 2>/dev/null || true)"
  fi
  if [ -n "$compose_ids" ]; then
    stack_running=1
  fi
fi

READY_PATH="${READY_FILE_IN:-$OUT_FILE}"
ready_rc=0
if [ "$SKIP_READY" != "1" ]; then
  if [ "$TARGET_ENV" = "local" ] \
    && [ "${DOCTOR_REQUIRE_READY:-0}" != "1" ] \
    && [ "$FORCE_RUN" -eq 0 ] \
    && [ -z "$READY_FILE_IN" ] \
    && [ ! -e "$OUT_FILE" ] && [ ! -L "$OUT_FILE" ] \
    && [ "$stack_running" -eq 0 ]; then
    echo "  [INFO] Local stack not started yet (no ready.json and no running Compose containers)."
    echo "         Run 'make up' then 'make ready' to verify live reachability."
    READY_PATH=""
  else
    # ready.sh writes to a staging path; only a written result replaces $OUT_FILE, and a run that
    # dies before writing removes the old one (or, if it cannot, skips it), so a stale ready.json is
    # never reported.
    # The staged file is published only after validate.py accepts it, so $OUT_FILE never holds an
    # invalid or secret-leaking report.
    out_dir="$(dirname "$OUT_FILE")"
    mkdir -p "$out_dir" 2>/dev/null || true
    stage_dir="$(mktemp -d "${out_dir}/.doctor-ready.XXXXXX" 2>/dev/null || mktemp -d)"
    trap 'rm -rf "$stage_dir"' EXIT
    trap 'rm -rf "$stage_dir"; exit 130' INT
    trap 'rm -rf "$stage_dir"; exit 143' TERM
    staged="${stage_dir}/ready.json"
    drop_stale_out() {
      rm -f "$OUT_FILE" 2>/dev/null || true
      if [ -e "$OUT_FILE" ] || [ -L "$OUT_FILE" ]; then
        printf '  [WARN] could not remove the stale ready.json at %s; it is not reported\n' "$OUT_FILE"
      fi
    }
    ENV="$TARGET_ENV" HUGO_ENV="$TARGET_ENV" READY_OUT="$staged" READY_CHECKS_DIR="$CHECKS_DIR" \
      bash "${REPO_ROOT}/scripts/ready.sh" --env "$TARGET_ENV" --out "$staged" --dir "$CHECKS_DIR" --quiet || ready_rc=$?
    READY_PATH="$OUT_FILE"
    stage_val=""
    if [ ! -s "$staged" ]; then
      drop_stale_out
      printf '  [FAIL] scripts/ready.sh exited %s without writing ready.json\n' "$ready_rc"
      [ "$ready_rc" -ne 0 ] || ready_rc=1
      READY_PATH=""
    elif ! stage_val="$(python3 "${SCRIPT_DIR}/validate.py" "$staged" "${SCRIPT_DIR}/schema.json" 2>&1)"; then
      drop_stale_out
      printf '  [FAIL] scripts/ready.sh wrote a ready.json that failed schema/redaction validation; not published to %s\n' "$OUT_FILE"
      printf '%s\n' "$stage_val" | python3 -c 'import sys; sys.path.insert(0, sys.argv[1]); from redact import redact
for line in sys.stdin:
    print("         " + redact(line))' "$SCRIPT_DIR"
      ready_rc=1
      READY_PATH=""
    elif ! mv -f "$staged" "$OUT_FILE" 2>/dev/null; then
      printf '  [FAIL] could not write ready.json to %s (read-only directory or file?)\n' "$OUT_FILE"
      printf '         fix: Make %s writable, or pass --out <path>\n' "$OUT_FILE"
      ready_rc=1
      READY_PATH=""
    fi
    rm -rf "$stage_dir"
    trap - EXIT INT TERM
  fi
fi

if [ -n "$READY_PATH" ]; then
  if [ ! -e "$READY_PATH" ] && [ ! -L "$READY_PATH" ]; then
    printf '  [FAIL] ready.json not found at %s\n' "$READY_PATH"
    printf '         fix: Run '\''make ready ENV=%s'\''\n' "$TARGET_ENV"
    ready_rc=1
  elif [ ! -r "$READY_PATH" ]; then
    printf '  [FAIL] ready.json at %s exists but is not readable\n' "$READY_PATH"
    printf '         fix: Fix its permissions or remove it, then run '\''make ready ENV=%s'\''\n' "$TARGET_ENV"
    ready_rc=1
  else
    val_out=""
    validate_rc=0
    if ! val_out="$(python3 "${SCRIPT_DIR}/validate.py" "$READY_PATH" "${SCRIPT_DIR}/schema.json" 2>&1)"; then
      printf '  [FAIL] ready.json failed schema/redaction validation (%s)\n' "$READY_PATH"
      printf '%s\n' "$val_out" | python3 -c 'import sys; sys.path.insert(0, sys.argv[1]); from redact import redact
for line in sys.stdin:
    print("         " + redact(line))' "$SCRIPT_DIR"
      printf '         fix: Re-generate via '\''make ready ENV=%s'\''\n' "$TARGET_ENV"
      validate_rc=1
      ready_rc=1
    fi
    python3 - "$READY_PATH" "$SCRIPT_DIR" "$TARGET_ENV" "$ready_rc" "$validate_rc" <<'PYEOF' || ready_rc=1
import json, sys

path, target_env = sys.argv[1], sys.argv[3]
ready_rc, validate_rc = int(sys.argv[4]), int(sys.argv[5])
sys.path.insert(0, sys.argv[2])
from redact import redact

# A ready.json that failed validation may carry raw secrets; every printed field is redacted.
try:
    doc = json.load(open(path, encoding="utf-8"))
except Exception as exc:
    print(f"  [FAIL] ready.json is not valid JSON: {exc}")
    sys.exit(1)

if not isinstance(doc, dict):
    print("  [FAIL] ready.json root must be a JSON object.")
    sys.exit(1)

checks = doc.get("checks")
if not isinstance(checks, list) or not checks:
    print("  [FAIL] ready.json contains no readiness checks.")
    sys.exit(1)

failed = [c for c in checks if not isinstance(c, dict) or not c.get("ok")]
passed = [c for c in checks if isinstance(c, dict) and c.get("ok") and c.get("status") != "skipped"]
skipped = [c for c in checks if isinstance(c, dict) and c.get("ok") and c.get("status") == "skipped"]
top_ok = doc.get("ok") is True

print(f"  ready.json: env={redact(doc.get('env'))} version={redact(doc.get('version'))} ok={str(top_ok).lower()} (passed={len(passed)}, skipped={len(skipped)}, failed={len(failed)})")
if doc.get("env") != target_env:
    print(f"  [FAIL] ready.json is for env={redact(doc.get('env'))}, expected env={redact(target_env)}.")
    print(f"         fix: Run 'make ready ENV={redact(target_env)}'")
    sys.exit(1)
if top_ok and not failed:
    if ready_rc == 0 and validate_rc == 0:
        print("  [OK] All readiness checks passed.")
        sys.exit(0)
    why = "schema/redaction validation failed" if validate_rc else f"scripts/ready.sh exited {ready_rc}"
    print(f"  [FAIL] ready.json reports ok but {why}.")
    sys.exit(1)

if not top_ok and not failed:
    print("  [FAIL] ready.json has top-level ok=false despite no individual failed check entries.")
    sys.exit(1)

print("")
print("  Failing checks and actionable fixes:")
for c in failed:
    if not isinstance(c, dict):
        print(f"  [FAIL] invalid check entry: {redact(repr(c))}")
        continue
    print(f"  [FAIL] {redact(c.get('id'))} (status={redact(c.get('status'))})")
    if c.get("detail"):
        print(f"         detail: {redact(c.get('detail'))}")
    fix = redact(c.get("fix")) or f"Inspect logs and re-run 'make ready ENV={redact(doc.get('env')) or 'local'}'"
    print(f"         fix:    {fix}")
sys.exit(1)
PYEOF
  fi
fi

echo ""
echo "== Vertex AI models (needs_terms) =="
if [ -e "$VERTEX_FILE" ] || [ -L "$VERTEX_FILE" ]; then
  python3 - "$VERTEX_FILE" <<'PYEOF' || aux_rc=1
import json, sys

try:
    with open(sys.argv[1], encoding="utf-8") as fh:
        doc = json.load(fh)
except (OSError, ValueError) as exc:
    print(f"  [FAIL] {sys.argv[1]} is not readable JSON ({type(exc).__name__}: {exc})")
    print("         fix: Re-generate it with 'make vertex ENV=<env>'")
    sys.exit(1)
if not isinstance(doc, dict):
    print(f"  [FAIL] {sys.argv[1]} must be a JSON object (got {type(doc).__name__})")
    print("         fix: Re-generate it with 'make vertex ENV=<env>'")
    sys.exit(1)
models = doc.get("models")
if not isinstance(models, list):
    models = []
needs = [m for m in models if isinstance(m, dict) and str(m.get("status", "")).lower() == "needs_terms"]
if not needs:
    print("  [OK] No models awaiting terms acceptance.")
else:
    for m in needs:
        mid = m.get("model") or m.get("id") or "unknown"
        pub = m.get("publisher") or ""
        label = f"{pub}/{mid}" if pub and "/" not in str(mid) else str(mid)
        url = m.get("console_url") or m.get("url") or "(see GCP Console Model Garden)"
        print(f"  [WARN] needs_terms: {label} -> {url}")
PYEOF
else
  echo "  [INFO] vertex-models.json not present (run 'make vertex ENV=<env>' for cloud Vertex model status)."
fi

echo ""
echo "== Release artifacts (signatures) =="
if [ -e "$RELEASE_FILE" ] || [ -L "$RELEASE_FILE" ]; then
  python3 - "$RELEASE_FILE" <<'PYEOF' || aux_rc=1
import json, sys

try:
    with open(sys.argv[1], encoding="utf-8") as fh:
        doc = json.load(fh)
except (OSError, ValueError) as exc:
    print(f"  [FAIL] {sys.argv[1]} is not readable JSON ({type(exc).__name__}: {exc})")
    print("         fix: Re-generate it with 'make images'")
    sys.exit(1)
if not isinstance(doc, dict):
    print(f"  [FAIL] {sys.argv[1]} must be a JSON object (got {type(doc).__name__})")
    print("         fix: Re-generate it with 'make images'")
    sys.exit(1)
top_signed = doc.get("signed")
items = []
if isinstance(doc, dict):
    imgs = doc.get("images")
    if isinstance(imgs, dict):
        for name, meta in sorted(imgs.items()):
            if isinstance(meta, dict):
                items.append((name, meta))
            elif isinstance(meta, str):
                items.append((name, {"ref": meta, "signed": top_signed}))
    elif isinstance(imgs, list):
        for meta in imgs:
            if isinstance(meta, dict):
                items.append((str(meta.get("name") or meta.get("image") or "image"), meta))
            elif isinstance(meta, str):
                items.append((meta, {"ref": meta, "signed": top_signed}))
    arts = doc.get("artifacts")
    if isinstance(arts, list):
        for meta in arts:
            if isinstance(meta, dict):
                items.append((str(meta.get("name") or "artifact"), meta))
            elif isinstance(meta, str):
                items.append((meta, {"ref": meta, "signed": top_signed}))

unsigned = []
for name, meta in items:
    signed = meta.get("signed")
    if signed is None and isinstance(top_signed, bool):
        signed = top_signed
    has_sig = bool(meta.get("signature") or meta.get("cosign") or meta.get("cosign_bundle"))
    if signed is False or (signed is None and not has_sig):
        unsigned.append((name, meta.get("digest") or meta.get("ref") or ""))

if not items:
    print("  [INFO] dist/release.json contains no image/artifact entries.")
elif not unsigned:
    print(f"  [OK] All {len(items)} release artifact(s) in dist/release.json are signed.")
else:
    for name, ref in unsigned:
        print(f"  [WARN] unsigned artifact: {name} ({ref}) — sign with 'make images PUSH=1' / cosign")
PYEOF
else
  echo "  [INFO] dist/release.json not present (run 'make images' to build/index container images)."
fi

if [ "$prereq_rc" -ne 0 ] || [ "$aux_rc" -ne 0 ]; then
  exit 1
fi
exit "$ready_rc"
