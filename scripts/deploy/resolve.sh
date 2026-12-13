#!/usr/bin/env bash
# Resolves REL=<build number|short hash|5-part version|latest> to a validated
# release.json from the GCS releases bucket (INF-IMAGES layout) or a local
# index mirror directory (--local-dir / RELEASE_INDEX_LOCAL_DIR).
#
# Exit codes:
#   0  resolved and validated release.json
#   1  operational / auth / bucket / invalid-manifest error
#   2  usage error, invalid REL, or release not built yet
#      (`not built: run make images PUSH=1 at <hash>`)
#
# Usage:
#   scripts/deploy/resolve.sh --rel <REL> [--bucket <bucket|gs://bucket>]
#     [--local-dir <dir>] [--env <env>] [--tf-outputs <file>] [--tf-dir <dir>]
#     [--out <file>] [--print-version]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="${BUILDINFO_ROOT:-$(cd "$SCRIPT_DIR/../.." && pwd)}"

usage() {
  cat >&2 <<'EOF'
Usage: scripts/deploy/resolve.sh --rel <REL> [options]

Options:
  --rel <REL>                    Release selector: build number | short hash | 5-part version | latest [required]
  --bucket <bucket|gs://bucket>  GCS releases bucket (or RELEASE_BUCKET / GCP_RELEASES_BUCKET)
  --local-dir <dir>              Local release index mirror directory (offline/hermetic testing)
  --env <env>                    Environment name for Terraform bucket auto-discovery
  --tf-outputs <file>            JSON file from `terraform output -json` for bucket discovery
  --tf-dir <dir>                 Terraform env directory (default: deploy/terraform/envs/<env>)
  --out <file>                   Write validated release.json atomically to <file>
  --print-version                Print resolved 5-part version to stdout (instead of JSON)
  --no-impersonate               Disable GCP service-account impersonation (e.g. under WIF)
  -h, --help                     Show this help text
EOF
}

REL="${REL:-}"
BUCKET="${RELEASE_BUCKET:-${GCP_RELEASES_BUCKET:-}}"
LOCAL_DIR="${RELEASE_INDEX_LOCAL_DIR:-}"
ENV_NAME="${ENV:-}"
TF_OUTPUTS_FILE="${TF_OUTPUTS:-}"
TF_DIR="${TF_DIR:-}"
OUT_FILE=""
PRINT_VERSION=0
GCLOUD_BIN="${GCLOUD_BIN:-gcloud}"
TF_BIN="${TERRAFORM_BIN:-${TF_BIN:-terraform}}"
RAW_IMPERSONATE_SA="${IMPERSONATE_SA:-}"
IMPERSONATE_SA="${RAW_IMPERSONATE_SA:-${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}}}"
NO_IMPERSONATE="${NO_IMPERSONATE:-${DEPLOY_NO_IMPERSONATE:-0}}"

cli_bucket=0
cli_local_dir=0

while [ $# -gt 0 ]; do
  case "$1" in
    --rel)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --rel requires a value" >&2; usage; exit 2; }
      REL="$2"
      shift 2
      ;;
    --rel=*)
      REL="${1#--rel=}"
      shift
      ;;
    --bucket)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --bucket requires a value" >&2; usage; exit 2; }
      BUCKET="$2"
      cli_bucket=1
      shift 2
      ;;
    --bucket=*)
      BUCKET="${1#--bucket=}"
      cli_bucket=1
      shift
      ;;
    --local-dir)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --local-dir requires a value" >&2; usage; exit 2; }
      LOCAL_DIR="$2"
      cli_local_dir=1
      shift 2
      ;;
    --local-dir=*)
      LOCAL_DIR="${1#--local-dir=}"
      cli_local_dir=1
      shift
      ;;
    --env)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --env requires a value" >&2; usage; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --tf-outputs)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --tf-outputs requires a value" >&2; usage; exit 2; }
      TF_OUTPUTS_FILE="$2"
      shift 2
      ;;
    --tf-outputs=*)
      TF_OUTPUTS_FILE="${1#--tf-outputs=}"
      shift
      ;;
    --tf-dir)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --tf-dir requires a value" >&2; usage; exit 2; }
      TF_DIR="$2"
      shift 2
      ;;
    --tf-dir=*)
      TF_DIR="${1#--tf-dir=}"
      shift
      ;;
    --out)
      [ $# -ge 2 ] && [ -n "$2" ] || { echo "error: --out requires a value" >&2; usage; exit 2; }
      OUT_FILE="$2"
      shift 2
      ;;
    --out=*)
      OUT_FILE="${1#--out=}"
      shift
      ;;
    --print-version)
      PRINT_VERSION=1
      shift
      ;;
    --no-impersonate)
      NO_IMPERSONATE=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown argument '$1'" >&2
      usage
      exit 2
      ;;
  esac
done

if [ "$cli_bucket" = "1" ] && [ "$cli_local_dir" = "1" ]; then
  echo "error: specify either --bucket or --local-dir, not both" >&2
  exit 2
fi
if [ "$cli_bucket" = "1" ]; then
  LOCAL_DIR=""
elif [ "$cli_local_dir" = "1" ]; then
  BUCKET=""
fi

if [ -z "$REL" ]; then
  echo "error: --rel <build number|short hash|5-part version|latest> is required" >&2
  usage
  exit 2
fi

if [ -n "$ENV_NAME" ] && [[ ! "$ENV_NAME" =~ ^[a-z0-9-]+$ ]]; then
  echo "error: invalid --env '$ENV_NAME' (expected ^[a-z0-9-]+$)" >&2
  exit 2
fi
if [ "$NO_IMPERSONATE" != "0" ] && [ "$NO_IMPERSONATE" != "1" ]; then
  echo "error: invalid NO_IMPERSONATE '$NO_IMPERSONATE' (expected 0 or 1)" >&2
  exit 2
fi
case "$(printf '%s' "$IMPERSONATE_SA" | tr '[:upper:]' '[:lower:]')" in
  none|false|0|off|no)
    NO_IMPERSONATE=1
    IMPERSONATE_SA=""
    ;;
esac

if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 not found on PATH" >&2
  exit 1
fi

# Classify and strictly sanitize REL before touching GCS or the filesystem.
rel_kind=""
rel_norm=""
rel_hint=""

if [ "$REL" = "latest" ]; then
  rel_kind="latest"
  rel_norm="latest"
  head_short="$(git -C "$REPO_ROOT" rev-parse --short=9 HEAD 2>/dev/null || true)"
  rel_hint="${head_short:-latest}"
elif [[ "$REL" =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-fA-F]{9}$ ]]; then
  rel_kind="version"
  rel_norm="$(printf '%s' "$REL" | tr '[:upper:]' '[:lower:]')"
  rel_hint="${rel_norm##*.}"
elif [[ "$REL" =~ ^[0-9]+$ ]]; then
  rel_kind="build"
  rel_norm="$REL"
  rel_hint="$REL"
elif [[ "$REL" =~ ^[0-9a-fA-F]{7,40}$ ]]; then
  rel_kind="hash"
  rel_norm="$(printf '%s' "$REL" | tr '[:upper:]' '[:lower:]')"
  rel_hint="$rel_norm"
else
  echo "error: invalid REL '$REL' (expected build number, 7-40 char commit hash, 5-part version, or 'latest')" >&2
  exit 2
fi

tf_dir_given=0
[ -z "$TF_DIR" ] || [ ! -d "$TF_DIR" ] || tf_dir_given=1
if [ -z "$TF_DIR" ] && [ -n "$ENV_NAME" ]; then
  TF_DIR="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}/${ENV_NAME}"
fi
# Without --env, the env is TF_DIR's tfvars `env` (the last one Terraform loads), else the
# name of TF_DIR itself, when either is a valid env name.
if [ -z "$ENV_NAME" ] && [ -n "$TF_DIR" ] && [ -d "$TF_DIR" ]; then
  inferred_env="$(python3 - "$TF_DIR" <<'PY' 2>/dev/null || true
import glob, json, os, re, sys
d = sys.argv[1]
files = [os.path.join(d, "terraform.tfvars"), os.path.join(d, "terraform.tfvars.json")]
files += sorted(glob.glob(os.path.join(d, "*.auto.tfvars")) + glob.glob(os.path.join(d, "*.auto.tfvars.json")))
line_re = re.compile(r'^\s*env\s*=\s*"([^"]+)"\s*(?:(?:#|//).*)?$')
env = ""
for path in files:
    try:
        text = open(path, encoding="utf-8").read()
    except OSError:
        continue
    if path.endswith(".json"):
        try:
            val = json.loads(text).get("env")
        except Exception:
            continue
        if isinstance(val, str) and val.strip():
            env = val.strip()
        continue
    for line in text.splitlines():
        m = line_re.match(line.rstrip("\r"))
        if m:
            env = m.group(1)
print(env)
PY
)"
  [ -n "$inferred_env" ] || inferred_env="$(basename "$(cd "$TF_DIR" && pwd)")"
  if [[ "$inferred_env" =~ ^[a-z0-9]+(-[a-z0-9]+)*$ ]]; then
    ENV_NAME="$inferred_env"
  fi
fi

work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-resolve.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

# Every project source is read first; the anchor project is PROJECT, else the project_id of
# --tf-outputs, else the name of an explicit <project>-<env>-hugo-releases bucket, else
# backend.hcl's, else the backend cached by the last `terraform init`, else TF_DIR's tfvars.
# Every SA, backend, cached state and bucket of another project than the anchor is ignored, so
# a stale env dir or an ambient impersonation variable never resolves a release from the
# wrong bucket or identity, and --tf-outputs is never paired with another project's TF_DIR.
explicit_project="${PROJECT:-${GCP_PROJECT_ID:-}}"
# gcloud and terraform read these ahead of any flag; they are put back below only when they
# name the project this run resolves against.
ambient_core_project="${CLOUDSDK_CORE_PROJECT:-}"
ambient_cloud_project="${GOOGLE_CLOUD_PROJECT:-}"
unset CLOUDSDK_CORE_PROJECT GOOGLE_CLOUD_PROJECT
if [ -n "$explicit_project" ] && [[ ! "$explicit_project" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: invalid PROJECT '$explicit_project'" >&2
  exit 2
fi
project_sa_re='^[^@]+@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$'

# An explicitly given outputs file is authoritative: a missing or unreadable one is a usage
# error (2), a malformed one fails (1), never a silent fallback to TF_DIR.
tf_file_bucket="" tf_file_project="" tf_file_project_raw="" tf_file_isolated=0
if [ -n "$TF_OUTPUTS_FILE" ]; then
  if [ ! -f "$TF_OUTPUTS_FILE" ] || [ ! -r "$TF_OUTPUTS_FILE" ]; then
    echo "error: Terraform outputs file $TF_OUTPUTS_FILE does not exist or is unreadable" >&2
    exit 2
  fi
  if ! tf_file_fields="$(python3 - "$TF_OUTPUTS_FILE" <<'PY' 2>/dev/null
import json, sys
data = json.load(open(sys.argv[1], encoding="utf-8"))
if not isinstance(data, dict):
    sys.exit(1)
def value(key):
    entry = data.get(key)
    if isinstance(entry, dict) and entry.get("sensitive") is True:
        return ""
    val = entry.get("value") if isinstance(entry, dict) else entry
    return val.strip() if isinstance(val, str) else ""
print(value("releases_bucket_name"))
print(value("project_id"))
PY
)"; then
    echo "error: Terraform outputs file $TF_OUTPUTS_FILE is not a valid JSON object" >&2
    exit 1
  fi
  {
    IFS= read -r tf_file_bucket || true
    IFS= read -r tf_file_project_raw || true
  } <<<"$tf_file_fields"
  [[ "$tf_file_project_raw" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]] || tf_file_project_raw=""
  if [ -z "$tf_file_project_raw" ] && [ -n "$ENV_NAME" ] \
    && [[ "$tf_file_bucket" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-${ENV_NAME}-hugo-releases$ ]]; then
    tf_file_project_raw="${BASH_REMATCH[1]}"
  fi
  tf_file_project="$tf_file_project_raw"
  # Outputs naming a bucket but no project cannot be checked against TF_DIR, so TF_DIR (and an
  # ambient impersonation SA) must not override that bucket. Outputs naming neither (e.g. edge
  # hosts only) leave discovery to TF_DIR and backend.hcl.
  if [ -z "$explicit_project" ] && [ -z "$tf_file_project" ] && [ -n "$tf_file_bucket" ]; then
    tf_file_isolated=1
  fi
fi

# An explicit releases bucket without PROJECT, --tf-outputs or --tf-dir is never paired with
# the env's default TF_DIR: a stale env dir must not anchor it on another project or pick its
# identity. Its own name then anchors it when it is <project>-<env>-hugo-releases; any other
# name anchors nothing. With any of the three, the bucket is only the artifact source.
explicit_bucket_name=""
if [ -z "$LOCAL_DIR" ] && [ -n "$BUCKET" ]; then
  explicit_bucket_name="${BUCKET#gs://}"
  explicit_bucket_name="${explicit_bucket_name%/}"
fi
bucket_project=""
if [ -n "$explicit_bucket_name" ] && [ -n "$ENV_NAME" ] && [ -z "$explicit_project$TF_OUTPUTS_FILE" ] \
  && [ "$tf_dir_given" != "1" ] \
  && [[ "$explicit_bucket_name" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-${ENV_NAME}-hugo-releases$ ]]; then
  bucket_project="${BASH_REMATCH[1]}"
fi
# An explicit --bucket is the artifact source whatever its name (a promotion reads the one
# build project's releases bucket) and never moves the target project. An ambient
# RELEASE_BUCKET named *-hugo-releases is kept only when it is <anchor>-<env>-hugo-releases
# (<anchor>-*-hugo-releases when the env is unknown); any other is stale and dropped for
# discovery. PROJECT or the --tf-outputs project_id anchor it here, TF_DIR once it is read.
drop_stale_ambient_bucket() {
  local anchor="$1" label="$2" ok=0
  [ -n "$explicit_bucket_name" ] && [ "$cli_bucket" != "1" ] && [ -n "$anchor" ] \
    && [[ "$explicit_bucket_name" == *-hugo-releases ]] || return 0
  if [ -n "$ENV_NAME" ]; then
    [[ "$explicit_bucket_name" != "${anchor}-${ENV_NAME}-hugo-releases" ]] || ok=1
  else
    [[ "$explicit_bucket_name" != "${anchor}-"*-hugo-releases ]] || ok=1
  fi
  if [ "$ok" != "1" ]; then
    printf 'resolve: ignoring RELEASE_BUCKET gs://%s: not a releases bucket of %s\n' \
      "$explicit_bucket_name" "$label" >&2
    BUCKET="" explicit_bucket_name="" bucket_project=""
  fi
}
if [ -n "$explicit_project" ]; then
  drop_stale_ambient_bucket "$explicit_project" "PROJECT=${explicit_project}"
elif [ -n "$tf_file_project" ]; then
  drop_stale_ambient_bucket "$tf_file_project" "project ${tf_file_project} from --tf-outputs"
fi
tf_dir_ignored="$tf_file_isolated"
if [ -n "$explicit_bucket_name" ] && [ -z "$explicit_project" ] && [ -z "$tf_file_project" ] \
  && [ "$tf_dir_given" != "1" ]; then
  tf_dir_ignored=1
fi

hcl_present=0 hcl_sa="" hcl_project=""
if [ "$tf_dir_ignored" != "1" ] && [ -n "$TF_DIR" ] && [ -r "${TF_DIR}/backend.hcl" ]; then
  hcl_present=1
  hcl_bucket_project=""
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      hcl_sa="${BASH_REMATCH[1]}"
    elif [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate\"[[:space:]]*$ ]]; then
      hcl_bucket_project="${BASH_REMATCH[1]}"
    fi
  done < "${TF_DIR}/backend.hcl"
  hcl_project="$hcl_bucket_project"
  if [ -z "$hcl_project" ] && [[ "$hcl_sa" =~ $project_sa_re ]]; then
    hcl_project="${BASH_REMATCH[1]}"
  fi
fi

cache_present=0 cached_bucket="" cached_sa="" cached_project=""
if [ "$tf_dir_ignored" != "1" ] && [ -n "$TF_DIR" ] && [ -r "${TF_DIR}/.terraform/terraform.tfstate" ]; then
  cache_present=1
  cached_backend="$(python3 - "${TF_DIR}/.terraform/terraform.tfstate" <<'PY' 2>/dev/null || true
import json, sys
cfg = (json.load(open(sys.argv[1], encoding="utf-8")).get("backend") or {}).get("config") or {}
for key in ("bucket", "impersonate_service_account"):
    print(str(cfg.get(key) or "").strip())
PY
)"
  {
    IFS= read -r cached_bucket || true
    IFS= read -r cached_sa || true
  } <<<"$cached_backend"
  if [[ "$cached_bucket" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
    cached_project="${BASH_REMATCH[1]}"
  elif [[ "$cached_sa" =~ $project_sa_re ]]; then
    cached_project="${BASH_REMATCH[1]}"
  fi
fi

# Terraform loads terraform.tfvars, terraform.tfvars.json, then *.auto.tfvars and
# *.auto.tfvars.json in lexical order; the last project_id wins.
tfvars_project=""
if [ "$tf_dir_ignored" != "1" ] && [ -n "$TF_DIR" ] && [ -d "$TF_DIR" ]; then
  tfvars_project="$(python3 - "$TF_DIR" <<'PY' 2>/dev/null || true
import glob, json, os, re, sys
d = sys.argv[1]
files = [os.path.join(d, "terraform.tfvars"), os.path.join(d, "terraform.tfvars.json")]
files += sorted(glob.glob(os.path.join(d, "*.auto.tfvars")) + glob.glob(os.path.join(d, "*.auto.tfvars.json")))
line_re = re.compile(r'^\s*project_id\s*=\s*"([^"]+)"\s*(?:(?:#|//).*)?$')
project = ""
for path in files:
    if not os.path.isfile(path):
        continue
    try:
        text = open(path, encoding="utf-8").read()
    except OSError:
        continue
    if path.endswith(".json"):
        try:
            val = json.loads(text).get("project_id")
        except Exception:
            continue
        if isinstance(val, str) and val.strip():
            project = val.strip()
        continue
    for line in text.splitlines():
        m = line_re.match(line.rstrip("\r"))
        if m:
            project = m.group(1)
print(project if re.fullmatch(r"[a-z][a-z0-9-]{4,28}[a-z0-9]", project) else "")
PY
)"
fi

# A copy of TF_DIR whose cached backend impersonates $1 (nobody when empty), so `terraform
# output` never authenticates as a cached SA this run must not use. Prints the copy's path.
mirror_tf_dir() {
  local sa="$1" src dst e modules
  src="$(cd "$TF_DIR" && pwd)"
  dst="${work_dir}/tf-envs/$(basename "$src")"
  rm -rf "$dst"
  mkdir -p "$dst/.terraform"
  for e in "$src"/* "$src"/.[!.]* "$src"/..?*; do
    [ -e "$e" ] || [ -L "$e" ] || continue
    [ "${e##*/}" = ".terraform" ] || ln -s "$e" "$dst/${e##*/}"
  done
  for e in "$src/.terraform"/* "$src/.terraform"/.[!.]*; do
    [ -e "$e" ] || [ -L "$e" ] || continue
    [ "${e##*/}" = "terraform.tfstate" ] || ln -s "$e" "$dst/.terraform/${e##*/}"
  done
  python3 - "$src/.terraform/terraform.tfstate" "$dst/.terraform/terraform.tfstate" "$sa" <<'PY'
import json, os, sys
src, dst, sa = sys.argv[1:4]
doc = json.load(open(src, encoding="utf-8"))
cfg = doc.setdefault("backend", {}).setdefault("config", {})
if sa:
    cfg["impersonate_service_account"] = sa
else:
    cfg.pop("impersonate_service_account", None)
fd = os.open(dst, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as fh:
    json.dump(doc, fh)
PY
  modules="$(cd "$src/../.." 2>/dev/null && pwd)/modules"
  [ -d "$modules" ] || modules="${REPO_ROOT}/deploy/terraform/modules"
  [ -e "$dst/../../modules" ] || ln -s "$modules" "$dst/../../modules"
  printf '%s' "$dst"
}
TF_RUN_DIR="$TF_DIR"

anchor_project="" anchor_label=""
if [ -n "$explicit_project" ]; then
  anchor_project="$explicit_project" anchor_label="PROJECT=${explicit_project}"
elif [ -n "$tf_file_project" ]; then
  anchor_project="$tf_file_project" anchor_label="project ${tf_file_project} from --tf-outputs"
elif [ -n "$bucket_project" ]; then
  anchor_project="$bucket_project" anchor_label="project ${bucket_project} from the releases bucket name"
elif [ -n "$hcl_project" ]; then
  anchor_project="$hcl_project" anchor_label="project ${hcl_project} from backend.hcl"
elif [ -n "$cached_project" ]; then
  anchor_project="$cached_project" anchor_label="project ${cached_project} from the cached backend"
elif [ -n "$tfvars_project" ]; then
  anchor_project="$tfvars_project" anchor_label="project ${tfvars_project} from ${TF_DIR} tfvars"
fi
# Nothing named a project yet: ask TF_DIR's state, without the ambient impersonation SA that
# is about to be checked against the answer, and through a mirror when the cached backend
# carries another SA.
if [ -z "$anchor_project" ] && [ "$tf_dir_ignored" != "1" ] && [ -n "$TF_DIR" ] && [ -d "$TF_DIR" ] \
  && command -v "$TF_BIN" >/dev/null 2>&1; then
  probe_sa=""
  if [ -n "$RAW_IMPERSONATE_SA" ] && [ "$NO_IMPERSONATE" != "1" ] \
    && [ "$(IMPERSONATE_SA="$RAW_IMPERSONATE_SA" NO_IMPERSONATE="$NO_IMPERSONATE" GCLOUD_BIN="$GCLOUD_BIN" \
      bash "${SCRIPT_DIR}/impersonation.sh" --target-sa "$RAW_IMPERSONATE_SA")" != "1" ]; then
    probe_sa="$RAW_IMPERSONATE_SA"
  fi
  probe_dir="$TF_DIR"
  if [ "$cache_present" = "1" ] && [ -n "$cached_sa" ] && [ "$cached_sa" != "$probe_sa" ]; then
    probe_dir="$(mirror_tf_dir "$probe_sa")"
  fi
  if [ -n "$probe_sa" ]; then
    tf_probe_project="$(env -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$probe_sa" \
      "$TF_BIN" -chdir="$probe_dir" output -raw project_id 2>/dev/null || true)"
  else
    tf_probe_project="$(env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT \
      "$TF_BIN" -chdir="$probe_dir" output -raw project_id 2>/dev/null || true)"
  fi
  if [[ "$tf_probe_project" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
    anchor_project="$tf_probe_project" anchor_label="project ${tf_probe_project} from ${TF_DIR} Terraform state"
  fi
fi
if [ -z "$explicit_project$tf_file_project" ] && [ "$anchor_project" != "$bucket_project" ]; then
  drop_stale_ambient_bucket "$anchor_project" "$anchor_label"
fi
# An explicit bucket's name vouches for its project only as far as checking an ambient SA
# against it; it is not a reason to impersonate that project's installer.
discovered_project="$anchor_project"
[ "$anchor_project" != "$bucket_project" ] || [ -n "$explicit_project$tf_file_project" ] || discovered_project=""
if [ -n "$anchor_project" ] && [ "$ambient_core_project" = "$anchor_project" ]; then
  export CLOUDSDK_CORE_PROJECT="$ambient_core_project"
fi
if [ -n "$anchor_project" ] && [ "$ambient_cloud_project" = "$anchor_project" ]; then
  export GOOGLE_CLOUD_PROJECT="$ambient_cloud_project"
fi

sa_in_project() {
  [ -z "$anchor_project" ] || [[ "$1" == *"@${anchor_project}.iam.gserviceaccount.com" ]]
}
# A releases bucket named by Terraform outputs is trusted unless those outputs carry another
# project's project_id (a custom bucket name included, under a PROJECT override too).
bucket_in_project() {
  local source_project="${2:-}"
  [ -z "$anchor_project" ] || [ -z "$source_project" ] || [ "$source_project" = "$anchor_project" ]
}

if [ "$tf_file_isolated" = "1" ] && [ -z "$explicit_bucket_name" ] && [ -z "$RAW_IMPERSONATE_SA" ] && [ -n "$IMPERSONATE_SA" ]; then
  printf 'resolve: %s names no project; ignoring %s and the ambient impersonation service account\n' \
    "$TF_OUTPUTS_FILE" "${TF_DIR:-TF_DIR}" >&2
  IMPERSONATE_SA=""
fi
if [ -z "$RAW_IMPERSONATE_SA" ] && [ -n "$IMPERSONATE_SA" ] && ! sa_in_project "$IMPERSONATE_SA"; then
  printf 'resolve: ignoring ambient impersonation service account from another project (%s)\n' "$anchor_label" >&2
  IMPERSONATE_SA=""
fi
if [ -z "$RAW_IMPERSONATE_SA" ] && [ -n "$IMPERSONATE_SA" ] && [ -z "$anchor_project" ] && [ -n "$BUCKET" ]; then
  printf 'resolve: nothing names the project of gs://%s; ignoring the ambient impersonation service account\n' \
    "${BUCKET#gs://}" >&2
  IMPERSONATE_SA=""
fi

if [ -n "$tf_file_bucket" ] && ! bucket_in_project "$tf_file_bucket" "$tf_file_project_raw"; then
  printf 'resolve: ignoring releases_bucket_name from %s (not in %s)\n' "$TF_OUTPUTS_FILE" "$anchor_label" >&2
  tf_file_bucket=""
fi

if [ "$hcl_present" = "1" ]; then
  if [ -z "$anchor_project" ] || [ "$hcl_project" = "$anchor_project" ]; then
    if [ -n "$hcl_sa" ] && ! sa_in_project "$hcl_sa"; then
      printf 'resolve: ignoring %s/backend.hcl impersonate_service_account from another project (%s)\n' "$TF_DIR" "$anchor_label" >&2
    elif [ "$NO_IMPERSONATE" != "1" ] && [ -z "$IMPERSONATE_SA" ] && [ -n "$hcl_sa" ]; then
      IMPERSONATE_SA="$hcl_sa"
    fi
  else
    printf 'resolve: ignoring %s/backend.hcl for project %s (%s)\n' "$TF_DIR" "${hcl_project:-unknown}" "$anchor_label" >&2
  fi
fi

# Terraform reuses .terraform/terraform.tfstate's backend for `terraform output`: one naming
# another project's bucket is skipped, and one whose SA is not this run's identity is read
# through a mirror with that SA rewritten (below, once the identity is decided).
tf_dir_usable=0
if [ "$tf_dir_ignored" != "1" ] && [ -n "$TF_DIR" ] && [ -d "$TF_DIR" ]; then
  tf_dir_usable=1
  if [ "$cache_present" = "1" ]; then
    if [ -n "$anchor_project" ] && [ -n "$cached_project" ] && [ "$cached_project" != "$anchor_project" ]; then
      printf 'resolve: ignoring %s cached Terraform backend %s (%s)\n' "$TF_DIR" "${cached_bucket:-unknown}" "$anchor_label" >&2
      tf_dir_usable=0
      cached_sa=""
    elif [ -n "$cached_sa" ] && ! sa_in_project "$cached_sa"; then
      printf 'resolve: ignoring %s cached impersonate_service_account from another project (%s)\n' "$TF_DIR" "$anchor_label" >&2
    elif [ "$NO_IMPERSONATE" != "1" ] && [ -z "$IMPERSONATE_SA" ] && [ -n "$cached_sa" ]; then
      IMPERSONATE_SA="$cached_sa"
    fi
  fi
fi
if [ "$NO_IMPERSONATE" != "1" ] && [ -z "$IMPERSONATE_SA" ] && [ -n "$discovered_project" ]; then
  IMPERSONATE_SA="hugo-installer@${discovered_project}.iam.gserviceaccount.com"
fi

# Prevent GCP WIF self-impersonation (FAILED_PRECONDITION): skip impersonation when
# explicitly disabled or when the active gcloud / WIF / GCP_SERVICE_ACCOUNT identity
# already equals IMPERSONATE_SA.
if [ "$(IMPERSONATE_SA="$RAW_IMPERSONATE_SA" NO_IMPERSONATE="$NO_IMPERSONATE" GCLOUD_BIN="$GCLOUD_BIN" \
  bash "${SCRIPT_DIR}/impersonation.sh" --target-sa "$IMPERSONATE_SA")" = "1" ]; then
  IMPERSONATE_SA=""
  NO_IMPERSONATE=1
fi
if [ "$tf_dir_usable" = "1" ] && [ "$cache_present" = "1" ] && [ -n "$cached_sa" ] && [ "$cached_sa" != "$IMPERSONATE_SA" ]; then
  TF_RUN_DIR="$(mirror_tf_dir "$IMPERSONATE_SA")"
fi
# IMPERSONATE_SA now carries the decision (passed to gcloud and terraform explicitly); an
# ambient variable would otherwise make gcloud impersonate on its own.
unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT

tf_raw_output() {
  if [ -n "$IMPERSONATE_SA" ]; then
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$IMPERSONATE_SA" "$TF_BIN" -chdir="$TF_RUN_DIR" output -raw "$1" 2>/dev/null || true
  else
    "$TF_BIN" -chdir="$TF_RUN_DIR" output -raw "$1" 2>/dev/null || true
  fi
}

# Auto-discover releases bucket when --local-dir and --bucket are not explicitly set.
if [ -z "$LOCAL_DIR" ] && [ -z "$BUCKET" ]; then
  BUCKET="$tf_file_bucket"
  if [ -z "$BUCKET" ] && [ "$tf_dir_usable" = "1" ] && command -v "$TF_BIN" >/dev/null 2>&1; then
    tf_out="$(tf_raw_output releases_bucket_name)"
    if [[ "$tf_out" =~ ^[a-z0-9][a-z0-9._-]{1,220}[a-z0-9]$ ]]; then
      tf_state_project=""
      [ -z "$anchor_project" ] || tf_state_project="$(tf_raw_output project_id)"
      [[ "$tf_state_project" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]] || tf_state_project=""
      if bucket_in_project "$tf_out" "$tf_state_project"; then
        BUCKET="$tf_out"
      else
        printf 'resolve: ignoring releases_bucket_name from %s Terraform state (not in %s)\n' "$TF_DIR" "$anchor_label" >&2
      fi
    fi
  fi
  if [ -z "$BUCKET" ] && [ -n "$discovered_project" ] && [ -n "$ENV_NAME" ]; then
    BUCKET="${discovered_project}-${ENV_NAME}-hugo-releases"
  fi
fi

redact_stderr() {
  python3 "${SCRIPT_DIR}/redact.py"
}

is_not_found_err() {
  local file="$1" uri="${2:-}" bucket_uri="${3:-}"
  python3 - "$file" "$uri" "$bucket_uri" <<'PY'
import re, sys, urllib.parse
err = open(sys.argv[1], encoding="utf-8", errors="replace").read()
for token in (sys.argv[2], sys.argv[3]):
    if token:
        err = err.replace(token, "<uri>")
        if token.startswith("gs://") and "/" in token[5:]:
            b, obj = token[5:].split("/", 1)
            err = err.replace(f"gs://{b}/{urllib.parse.quote(obj, safe='')}", "<uri>")
if re.search(r"The specified bucket does not exist|No such bucket", err, re.I):
    sys.exit(1)
if re.search(r"matched no objects|No URLs matched|HTTPError 404|status[=: ]*404|not found[: ]*404|\b404\b[^0-9]*not found|NotFoundException|The specified key does not exist", err, re.I):
    sys.exit(0)
sys.exit(1)
PY
}

not_built() {
  local hash_hint="${1:-$rel_hint}"
  printf 'not built: run make images PUSH=1 at %s\n' "$hash_hint" >&2
  exit 2
}

err_file="$work_dir/op.err"
ptr_file="$work_dir/pointer.json"
rel_file="$work_dir/release.json"

# Storage backend abstraction: --local-dir mirror vs GCS via gcloud storage.
if [ -n "$LOCAL_DIR" ]; then
  if [ ! -d "$LOCAL_DIR" ]; then
    echo "error: local release index directory not found: $LOCAL_DIR" >&2
    exit 1
  fi
  read_obj_to_file() {
    local rel_path="$1" dst="$2"
    : > "$err_file"
    : > "$dst"
    if [ -f "${LOCAL_DIR}/${rel_path}" ]; then
      cp "${LOCAL_DIR}/${rel_path}" "$dst"
      return 0
    fi
    return 1
  }
  list_hash_prefix() {
    local prefix="$1"
    local dir="${LOCAL_DIR}/releases/by-hash"
    [ -d "$dir" ] || return 0
    local entry
    for entry in "${dir}/${prefix}"*; do
      [ -f "$entry" ] || continue
      basename "$entry"
    done | LC_ALL=C sort
  }
else
  if [ -z "$BUCKET" ]; then
    echo "error: --bucket <bucket|gs://bucket> (or RELEASE_BUCKET / --local-dir) is required" >&2
    exit 2
  fi
  BUCKET="${BUCKET#gs://}"
  BUCKET="${BUCKET%/}"
  if [[ ! "$BUCKET" =~ ^[a-z0-9][a-z0-9._-]{1,220}[a-z0-9]$ ]]; then
    echo "error: invalid GCS bucket name '$BUCKET'" >&2
    exit 2
  fi
  if ! command -v "$GCLOUD_BIN" >/dev/null 2>&1; then
    echo "error: gcloud CLI not found on PATH ('$GCLOUD_BIN')" >&2
    exit 1
  fi

  gcloud_common=()
  if [ -n "$IMPERSONATE_SA" ]; then
    gcloud_common+=("--impersonate-service-account=${IMPERSONATE_SA}")
  fi

  : > "$err_file"
  if ! "$GCLOUD_BIN" ${gcloud_common[@]+"${gcloud_common[@]}"} storage buckets describe "gs://${BUCKET}" --format='value(name)' >/dev/null 2>"$err_file"; then
    printf 'error: releases bucket gs://%s is missing or inaccessible:\n' "$BUCKET" >&2
    redact_stderr < "$err_file" >&2
    exit 1
  fi

  read_obj_to_file() {
    local rel_path="$1" dst="$2"
    local uri="gs://${BUCKET}/${rel_path}"
    : > "$err_file"
    : > "$dst"
    if "$GCLOUD_BIN" ${gcloud_common[@]+"${gcloud_common[@]}"} storage cat "$uri" >"$dst" 2>"$err_file"; then
      return 0
    fi
    if is_not_found_err "$err_file" "$uri" "gs://${BUCKET}"; then
      return 1
    fi
    printf 'error: failed to read %s:\n' "$uri" >&2
    redact_stderr < "$err_file" >&2
    exit 1
  }

  list_hash_prefix() {
    local prefix="$1"
    local uri="gs://${BUCKET}/releases/by-hash/${prefix}*"
    local ls_out="$work_dir/ls.out"
    : > "$err_file"
    : > "$ls_out"
    if "$GCLOUD_BIN" ${gcloud_common[@]+"${gcloud_common[@]}"} storage ls "$uri" >"$ls_out" 2>"$err_file"; then
      sed 's#.*/##' "$ls_out" | LC_ALL=C sort
      return 0
    fi
    if is_not_found_err "$err_file" "$uri" "gs://${BUCKET}"; then
      return 0
    fi
    printf 'error: failed to list %s:\n' "$uri" >&2
    redact_stderr < "$err_file" >&2
    exit 1
  }
fi

extract_pointer_release_path() {
  local file="$1"
  python3 - "$file" <<'PY'
import json, re, sys

try:
    obj = json.load(open(sys.argv[1], encoding="utf-8"))
except (OSError, json.JSONDecodeError) as exc:
    sys.exit(f"error: invalid pointer JSON: {exc}")

if not isinstance(obj, dict):
    sys.exit("error: release pointer must be a JSON object")

rel_path = obj.get("release")
ver = obj.get("version")
if not isinstance(rel_path, str) or not rel_path:
    if isinstance(ver, str) and re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}", ver):
        rel_path = f"releases/{ver}/release.json"
    else:
        sys.exit("error: release pointer missing valid 'release' or 'version' field")

if not re.fullmatch(r"releases/[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}/release\.json", rel_path):
    sys.exit(f"error: unsafe or malformed release pointer path: {rel_path!r}")

print(rel_path)
PY
}

# Local commits whose hash starts with $1 (empty outside a git checkout).
local_commits_for() {
  local obj
  git -C "$REPO_ROOT" rev-parse --git-dir >/dev/null 2>&1 || return 0
  while IFS= read -r obj; do
    obj="${obj%% *}"
    [[ "$obj" =~ ^[0-9a-f]{40}$ ]] || continue
    [ "$(git -C "$REPO_ROOT" cat-file -t "$obj" 2>/dev/null)" = "commit" ] && printf '%s\n' "$obj"
  done < <(git -C "$REPO_ROOT" rev-parse --disambiguate="$1" 2>/dev/null || true)
}

json_commit() {
  python3 - "$1" <<'PY' 2>/dev/null || true
import json, re, sys
obj = json.load(open(sys.argv[1], encoding="utf-8"))
c = obj.get("commit") if isinstance(obj, dict) else None
print(c if isinstance(c, str) and re.fullmatch(r"[0-9a-f]{40}", c) else "")
PY
}

# Full commit of the release a by-hash pointer names: its own `commit`, else the `commit` of
# the release.json it points to (minimal pointers carry only `release` or `version`).
pointer_commit() {
  local ptr="$1" commit rel_path ref="$work_dir/pointer-release.json"
  commit="$(json_commit "$ptr")"
  if [ -z "$commit" ] && rel_path="$(extract_pointer_release_path "$ptr" 2>/dev/null)" \
    && read_obj_to_file "$rel_path" "$ref"; then
    commit="$(json_commit "$ref")"
  fi
  printf '%s' "$commit"
}

resolve_hash_pointer() {
  local raw_hash="$1"
  local candidate="" local_list="" local_commits=()
  local_list="$(local_commits_for "$raw_hash")"
  [ -z "$local_list" ] || mapfile -t local_commits <<<"$local_list"
  if [ "${#local_commits[@]}" -gt 1 ]; then
    printf 'error: ambiguous short hash %s matches %s local commits\n' "$raw_hash" "${#local_commits[@]}" >&2
    exit 1
  fi
  if [ "${#raw_hash}" -ge 9 ]; then
    # by-hash keys are 9 chars: the release they name must be the commit asked for, not
    # another one sharing those 9 chars.
    candidate="${raw_hash:0:9}"
    read_obj_to_file "releases/by-hash/${candidate}" "$ptr_file" || return 1
    local indexed_commit
    # Runs under `if`, where errexit is off: a failed read of the release.json must still
    # stop the run (exit 1) instead of passing as "no commit".
    indexed_commit="$(pointer_commit "$ptr_file")" || exit 1
    if [ -n "$indexed_commit" ]; then
      if [[ "$indexed_commit" != "$candidate"* ]]; then
        printf 'error: corrupt release index: by-hash/%s names commit %s\n' "$candidate" "$indexed_commit" >&2
        exit 1
      fi
      [[ "$indexed_commit" == "$raw_hash"* ]] || return 1
      if [ "${#local_commits[@]}" -eq 1 ] && [ "${local_commits[0]}" != "$indexed_commit" ]; then
        return 1
      fi
    fi
    return 0
  fi

  # 7- or 8-char short hash: every indexed release under that prefix (exact key and prefix
  # scan), deduplicated by the release each pointer names. More than one is ambiguous, none
  # is not built; a single one must also agree with the local repository, where the prefix
  # may name several commits or one commit that was never built.
  local keys=() key prefix_out=""
  if ! prefix_out="$(list_hash_prefix "$raw_hash")"; then
    exit 1
  fi
  keys+=("$raw_hash")
  if [ -n "$prefix_out" ]; then
    while IFS= read -r key; do
      [ -n "$key" ] && [ "$key" != "$raw_hash" ] && keys+=("$key")
    done <<< "$prefix_out"
  fi
  local releases=() rel_path found_key="" seen
  for key in "${keys[@]}"; do
    read_obj_to_file "releases/by-hash/${key}" "$ptr_file" || continue
    rel_path="$(extract_pointer_release_path "$ptr_file")" || exit 1
    seen=0
    for r in ${releases[@]+"${releases[@]}"}; do [ "$r" = "$rel_path" ] && seen=1; done
    if [ "$seen" = "0" ]; then
      releases+=("$rel_path")
      found_key="$key"
    fi
  done
  if [ "${#releases[@]}" -gt 1 ]; then
    printf 'error: ambiguous short hash %s matches multiple releases: %s\n' "$raw_hash" "${releases[*]}" >&2
    exit 1
  fi
  [ "${#releases[@]}" -eq 1 ] || return 1
  local indexed_short="${releases[0]#releases/}"
  indexed_short="${indexed_short%/release.json}"
  indexed_short="${indexed_short##*.}"

  read_obj_to_file "releases/by-hash/${found_key}" "$ptr_file"
  # The local commit must be the release's own commit, not another one sharing its 9 chars.
  local indexed_commit
  indexed_commit="$(pointer_commit "$ptr_file")" || exit 1
  if [ "${#local_commits[@]}" -eq 1 ]; then
    if { [ -n "$indexed_commit" ] && [ "${local_commits[0]}" != "$indexed_commit" ]; } \
      || { [ -z "$indexed_commit" ] && [ "${local_commits[0]:0:9}" != "$indexed_short" ]; }; then
      not_built "${local_commits[0]:0:9}"
    fi
  fi
}

canonical_rel=""
case "$rel_kind" in
  latest)
    if ! read_obj_to_file "releases/latest" "$ptr_file"; then
      not_built "$rel_hint"
    fi
    canonical_rel="$(extract_pointer_release_path "$ptr_file")"
    ;;
  version)
    canonical_rel="releases/${rel_norm}/release.json"
    ;;
  build)
    if read_obj_to_file "releases/by-build/${rel_norm}" "$ptr_file"; then
      canonical_rel="$(extract_pointer_release_path "$ptr_file")"
    elif [ "${#rel_norm}" -ge 7 ] && [ "${#rel_norm}" -le 40 ] && resolve_hash_pointer "$rel_norm"; then
      # All-digit commit hash fallback (e.g., 9-digit hex SHA prefix).
      rel_kind="hash"
      canonical_rel="$(extract_pointer_release_path "$ptr_file")"
    else
      not_built "$rel_hint"
    fi
    ;;
  hash)
    if ! resolve_hash_pointer "$rel_norm"; then
      not_built "$rel_hint"
    fi
    canonical_rel="$(extract_pointer_release_path "$ptr_file")"
    ;;
esac

if ! read_obj_to_file "$canonical_rel" "$rel_file"; then
  not_built "$rel_hint"
fi
ptr_used=1
[ "$rel_kind" != "version" ] || ptr_used=0

# Validate release.json strictly against INF-IMAGES schema and confirm it matches REL.
validation_out=""
set +e
validation_out="$(python3 - "$rel_file" "$rel_kind" "$rel_norm" "$rel_hint" "$canonical_rel" "$ptr_file" "$ptr_used" <<'PY'
import json, re, sys

REQUIRED_IMAGES = (
    "hugo-cloud",
    "hugod",
    "hugo-boxd",
    "hugo-fakes",
    "hugo-healthshim",
    "web",
)

rel_path, rel_kind, rel_norm, rel_hint, canonical_rel, ptr_path, ptr_used = sys.argv[1:8]

try:
    data = json.load(open(rel_path, encoding="utf-8"))
except (OSError, json.JSONDecodeError) as exc:
    sys.stderr.write(f"error: invalid release.json: {exc}\n")
    sys.exit(1)

if not isinstance(data, dict):
    sys.stderr.write("error: release.json top-level must be a JSON object\n")
    sys.exit(1)

version = data.get("version")
build = data.get("build")
commit = data.get("commit")
images = data.get("images")

if not isinstance(version, str) or not re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}", version):
    sys.stderr.write(f"error: release.json version {version!r} is invalid\n")
    sys.exit(1)

parts = version.split(".")
ver_build = parts[3]
ver_short = parts[4]

if not isinstance(build, int) or isinstance(build, bool) or build < 0 or str(build) != ver_build:
    sys.stderr.write(f"error: release.json build {build!r} disagrees with version {version!r}\n")
    sys.exit(1)

if not isinstance(commit, str) or not re.fullmatch(r"[0-9a-f]{40}", commit) or commit[:9] != ver_short:
    sys.stderr.write(f"error: release.json commit {commit!r} disagrees with version {version!r}\n")
    sys.exit(1)

# The manifest exists, so any disagreement with its path, its pointer or the selector is a
# corrupt index (exit 1), never "not built".
if canonical_rel != f"releases/{version}/release.json":
    sys.stderr.write(f"error: corrupt release manifest: {canonical_rel} holds version {version!r}\n")
    sys.exit(1)
if ptr_used == "1":
    try:
        ptr = json.load(open(ptr_path, encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        ptr = {}
    ptr = ptr if isinstance(ptr, dict) else {}
    if "version" in ptr and ptr.get("version") != version:
        sys.stderr.write(f"error: corrupt release index: pointer version {ptr.get('version')!r} disagrees with {version!r}\n")
        sys.exit(1)
    if "build" in ptr and str(ptr.get("build")) != str(build):
        sys.stderr.write(f"error: corrupt release index: pointer build {ptr.get('build')!r} disagrees with {build!r}\n")
        sys.exit(1)
if (rel_kind == "version" and version != rel_norm) or (rel_kind == "build" and str(build) != rel_norm) \
        or (rel_kind == "hash" and not commit.startswith(rel_norm)):
    sys.stderr.write(f"error: corrupt release index: {rel_hint} resolved to {version}\n")
    sys.exit(1)

# If images are absent or incomplete, treat the commit as not built yet (AC-2).
if not isinstance(images, dict) or not images:
    sys.stderr.write(f"not built: run make images PUSH=1 at {ver_short}\n")
    sys.exit(2)

missing = [name for name in REQUIRED_IMAGES if name not in images]
if missing:
    sys.stderr.write(f"not built: run make images PUSH=1 at {ver_short}\n")
    sys.exit(2)

for name, ref in images.items():
    if not isinstance(ref, str) or not re.search(r"@sha256:[0-9a-f]{64}$", ref):
        sys.stderr.write(f"error: image {name!r} reference {ref!r} is not pinned by @sha256:<64hex>\n")
        sys.exit(1)

print(version)
PY
)"
val_rc=$?
set -e

if [ "$val_rc" -ne 0 ]; then
  exit "$val_rc"
fi

resolved_version="$validation_out"

if [ -n "$OUT_FILE" ]; then
  mkdir -p "$(dirname "$OUT_FILE")"
  tmp_out="$(mktemp "$(dirname "$OUT_FILE")/.release.json.XXXXXX")"
  cp "$rel_file" "$tmp_out"
  chmod 0644 "$tmp_out"
  mv -f "$tmp_out" "$OUT_FILE"
  if [ "$PRINT_VERSION" = "1" ]; then
    printf '%s\n' "$resolved_version"
  else
    printf '%s\n' "$resolved_version"
  fi
else
  if [ "$PRINT_VERSION" = "1" ]; then
    printf '%s\n' "$resolved_version"
  else
    cat "$rel_file"
  fi
fi
