#!/usr/bin/env bash
# Cloud readiness orchestrator for `make cloud-up ENV=<env>` (INF-DEPLOY).
#
# Resolves cloud readiness environment (HUGO_ENV, HUGO_BASE_URL, HUGO_API_URL,
# HUGO_OTLP_URL, EDGE_BASE_DOMAIN, EDGE_APP_URL, EDGE_API_URL, EDGE_OTLP_URL,
# EXPECTED_VERSION, PROJECT, EDGE_TF_OUTPUTS_JSON) from explicit env overrides,
# Terraform edge outputs, config/env/<env>.yaml and the deployed Helm release.
# When impersonation is disabled (WIF already authenticates as hugo-installer) every
# path below gets NO_IMPERSONATE=1, IMPERSONATE_SA / GOOGLE_IMPERSONATE_SERVICE_ACCOUNT /
# CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT unset, and TF_ENVS_DIR pointing at a copy of
# the env dir whose backend.hcl has no impersonate_service_account. Otherwise every path
# gets IMPERSONATE_SA, GOOGLE_IMPERSONATE_SERVICE_ACCOUNT and
# CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT set to the installer SA this run impersonates.
# Terraform state, backend.hcl or tfvars of another project never reach the checks: the env
# dir is then mirrored without them. Dispatch order:
#   1. READY_SCRIPT / --ready-script when the caller set it explicitly (missing or unreadable:
#      exit 2, never a fallback); `none` skips 1-3 and runs only the ready.d fallback
#   2. `make ready ENV=<env>` (once INF-READY delivers make/stack/ready.mk)
#   3. `scripts/ready.sh` (if present without a Makefile ready target)
#   4. Pre-INF-READY fallback running only cloud-applicable host-reachable
#      checks from scripts/ready.d/*.sh (never failing unconditionally on
#      local-Compose-only checks or unconfigured in-cluster-only probes).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

env_name="${ENV:-}"
explicit_project="${PROJECT:-}"
tf_envs_dir="${TF_ENVS_DIR:-${REPO_ROOT}/deploy/terraform/envs}"
tf_outputs_in="${TF_OUTPUTS:-${HUGO_TF_OUTPUT_JSON:-${EDGE_TF_OUTPUTS_JSON:-}}}"
tf_bin="${TF_BIN:-terraform}"
gcloud_bin="${GCLOUD_BIN:-gcloud}"
tf_bin_explicit="0"
[ -z "${TF_BIN:-}" ] || tf_bin_explicit="1"
gcloud_bin_explicit="0"
[ -z "${GCLOUD_BIN:-}" ] || gcloud_bin_explicit="1"
make_bin="${MAKE:-make}"
env_config_file="${ENV_CONFIG_FILE:-}"
ready_script="${READY_SCRIPT:-${REPO_ROOT}/scripts/ready.sh}"
ready_script_explicit="0"
[ -z "${READY_SCRIPT:-}" ] || ready_script_explicit="1"
ready_d_dir="${READY_D_DIR:-${REPO_ROOT}/scripts/ready.d}"
rel_val="${REL:-}"
expected_version="${EXPECTED_VERSION:-}"
helm_bin="${HELM_BIN:-helm}"
helm_release="${HELM_RELEASE:-hugo}"
helm_namespace="${NAMESPACE:-}"
no_impersonate_flag="0"
release_bucket_explicit="0"

usage() {
  cat >&2 <<'EOF'
usage: scripts/deploy/cloud_ready.sh --env <env> [options]

Options:
  --env <env>              Target environment (e.g. dev, staging, prod)
  --rel <REL>              Release that was deployed; resolves EXPECTED_VERSION when Helm cannot
  --expected-version <v>   Version every check must report (default: EXPECTED_VERSION, Helm, --rel)
  --helm-bin <bin>         helm binary (default: helm)
  --project <gcp-project>  GCP project ID override
  --tf-envs-dir <dir>      Terraform environments root (default: deploy/terraform/envs)
  --tf-outputs <file>      Pre-rendered terraform output -json file
  --tf-bin <bin>           Terraform binary (default: terraform)
  --gcloud-bin <bin>       gcloud binary (default: gcloud)
  --make-bin <bin>         make binary (default: make)
  --env-config <file>      Optional env config YAML (default: config/env/<env>.yaml)
  --ready-script <file>    Readiness dispatcher; when given (or READY_SCRIPT is set) it runs first
                           (`none`: skip make ready and scripts/ready.sh, run only --ready-d-dir)
  --ready-d-dir <dir>      Path to scripts/ready.d directory
  --release-bucket <b>     Releases bucket REL resolves from, of any project (an ambient
                           RELEASE_BUCKET of another project than PROJECT is ignored)
  --no-impersonate         Disable service-account impersonation (WIF safe)
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env)
      [ $# -ge 2 ] || { usage; exit 2; }
      env_name="$2"
      shift 2
      ;;
    --env=*)
      env_name="${1#--env=}"
      shift
      ;;
    --rel)
      [ $# -ge 2 ] || { usage; exit 2; }
      rel_val="$2"
      shift 2
      ;;
    --rel=*)
      rel_val="${1#--rel=}"
      shift
      ;;
    --expected-version)
      [ $# -ge 2 ] || { usage; exit 2; }
      expected_version="$2"
      shift 2
      ;;
    --expected-version=*)
      expected_version="${1#--expected-version=}"
      shift
      ;;
    --helm-bin)
      [ $# -ge 2 ] || { usage; exit 2; }
      helm_bin="$2"
      shift 2
      ;;
    --helm-bin=*)
      helm_bin="${1#--helm-bin=}"
      shift
      ;;
    --project)
      [ $# -ge 2 ] || { usage; exit 2; }
      explicit_project="$2"
      shift 2
      ;;
    --project=*)
      explicit_project="${1#--project=}"
      shift
      ;;
    --tf-envs-dir)
      [ $# -ge 2 ] || { usage; exit 2; }
      tf_envs_dir="$2"
      shift 2
      ;;
    --tf-envs-dir=*)
      tf_envs_dir="${1#--tf-envs-dir=}"
      shift
      ;;
    --tf-outputs)
      [ $# -ge 2 ] || { usage; exit 2; }
      tf_outputs_in="$2"
      shift 2
      ;;
    --tf-outputs=*)
      tf_outputs_in="${1#--tf-outputs=}"
      shift
      ;;
    --tf-bin)
      [ $# -ge 2 ] || { usage; exit 2; }
      tf_bin="$2"
      tf_bin_explicit="1"
      shift 2
      ;;
    --tf-bin=*)
      tf_bin="${1#--tf-bin=}"
      tf_bin_explicit="1"
      shift
      ;;
    --gcloud-bin)
      [ $# -ge 2 ] || { usage; exit 2; }
      gcloud_bin="$2"
      gcloud_bin_explicit="1"
      shift 2
      ;;
    --gcloud-bin=*)
      gcloud_bin="${1#--gcloud-bin=}"
      gcloud_bin_explicit="1"
      shift
      ;;
    --make-bin)
      [ $# -ge 2 ] || { usage; exit 2; }
      make_bin="$2"
      shift 2
      ;;
    --make-bin=*)
      make_bin="${1#--make-bin=}"
      shift
      ;;
    --env-config)
      [ $# -ge 2 ] || { usage; exit 2; }
      env_config_file="$2"
      shift 2
      ;;
    --env-config=*)
      env_config_file="${1#--env-config=}"
      shift
      ;;
    --ready-script)
      [ $# -ge 2 ] || { usage; exit 2; }
      ready_script="$2"
      ready_script_explicit="1"
      shift 2
      ;;
    --ready-script=*)
      ready_script="${1#--ready-script=}"
      ready_script_explicit="1"
      shift
      ;;
    --ready-d-dir)
      [ $# -ge 2 ] || { usage; exit 2; }
      ready_d_dir="$2"
      shift 2
      ;;
    --ready-d-dir=*)
      ready_d_dir="${1#--ready-d-dir=}"
      shift
      ;;
    --release-bucket)
      [ $# -ge 2 ] || { usage; exit 2; }
      export RELEASE_BUCKET="$2"
      release_bucket_explicit="1"
      shift 2
      ;;
    --release-bucket=*)
      export RELEASE_BUCKET="${1#--release-bucket=}"
      release_bucket_explicit="1"
      shift
      ;;
    --no-impersonate)
      no_impersonate_flag="1"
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

if [ -z "$env_name" ]; then
  echo "error: --env is required" >&2
  usage
  exit 2
fi
if [[ ! "$env_name" =~ ^[a-z0-9-]+$ ]]; then
  echo "error: invalid ENV '$env_name'" >&2
  exit 2
fi
if [ -n "$explicit_project" ] && [[ ! "$explicit_project" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  echo "error: invalid PROJECT '$explicit_project'" >&2
  exit 2
fi
ready_dispatch="1"
if [ "$ready_script_explicit" = "1" ] && [ "$ready_script" = "none" ]; then
  ready_dispatch="0"
  ready_script_explicit="0"
fi
# An explicitly chosen dispatcher never falls back to another path.
if [ "$ready_script_explicit" = "1" ] && { [ ! -f "$ready_script" ] || [ ! -r "$ready_script" ]; }; then
  printf 'error: ready script %s does not exist or is unreadable\n' "$ready_script" \
    | python3 "${SCRIPT_DIR}/redact.py" >&2
  exit 2
fi
# `make ready` runs with -C the repo root: relative paths are the caller's.
case "$tf_envs_dir" in /*) ;; *) tf_envs_dir="${PWD}/${tf_envs_dir}" ;; esac
case "$tf_bin" in /*) ;; */*) tf_bin="${PWD}/${tf_bin}" ;; esac
case "$gcloud_bin" in /*) ;; */*) gcloud_bin="${PWD}/${gcloud_bin}" ;; esac
# Ambient project variables may name another project; they are set to the resolved
# project before any check runs, and never read before that.
unset GCP_PROJECT_ID GOOGLE_CLOUD_PROJECT CLOUDSDK_CORE_PROJECT PROJECT_ID

if [ -z "$env_config_file" ]; then
  env_config_file="${REPO_ROOT}/config/env/${env_name}.yaml"
fi

tmp_dir="$(mktemp -d)"
chmod 700 "$tmp_dir"
trap 'rm -rf "$tmp_dir"' EXIT

env_dir="${tf_envs_dir}/${env_name}"
backend_file="${env_dir}/backend.hcl"
tfstate_file="${env_dir}/.terraform/terraform.tfstate"

sa_project() {
  if [[ "$1" =~ ^[^@]+@([a-z][a-z0-9-]{4,28}[a-z0-9])\.iam\.gserviceaccount\.com$ ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
  fi
}
bucket_project() {
  if [[ "$1" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
  fi
}

# Every source of the target project and installer SA is read before impersonation is
# decided: PROJECT, backend.hcl, the backend cached by `terraform init` in
# .terraform/terraform.tfstate, and the project_id of --tf-outputs.
backend_sa=""
backend_bucket=""
if [ -r "$backend_file" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    line="${line%$'\r'}"
    if [[ "$line" =~ ^[[:space:]]*impersonate_service_account[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      [ -n "$backend_sa" ] || backend_sa="${BASH_REMATCH[1]}"
    elif [[ "$line" =~ ^[[:space:]]*bucket[[:space:]]*=[[:space:]]*\"([^\"]+)\"[[:space:]]*$ ]]; then
      [ -n "$backend_bucket" ] || backend_bucket="${BASH_REMATCH[1]}"
    fi
  done < "$backend_file"
fi
backend_project="$(bucket_project "$backend_bucket")"
[ -n "$backend_project" ] || backend_project="$(sa_project "$backend_sa")"

cached_bucket=""
cached_sa=""
if [ -r "$tfstate_file" ]; then
  cached_backend="$(python3 - "$tfstate_file" <<'PY' 2>/dev/null || true
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
cfg = (doc.get("backend") or {}).get("config") or {} if isinstance(doc, dict) else {}
print(str(cfg.get("bucket") or "").strip())
print(str(cfg.get("impersonate_service_account") or "").strip())
PY
)"
  {
    IFS= read -r cached_bucket || true
    IFS= read -r cached_sa || true
  } <<<"$cached_backend"
fi
cached_project="$(bucket_project "$cached_bucket")"
[ -n "$cached_project" ] || cached_project="$(sa_project "$cached_sa")"

# The project of a Terraform outputs document: its project_id, else the project its
# releases_bucket_name (<project>-<env>-hugo-releases) belongs to.
tf_outputs_project_py='
import json, re, sys
proj_re = r"[a-z][a-z0-9-]{4,28}[a-z0-9]"
try:
    doc = json.load(sys.stdin)
except Exception:
    sys.exit(0)
def value(key):
    entry = doc.get(key) if isinstance(doc, dict) else None
    if isinstance(entry, dict) and entry.get("sensitive") is True:
        return ""
    val = entry.get("value") if isinstance(entry, dict) else entry
    return val.strip() if isinstance(val, str) else ""
proj = value("project_id")
if re.fullmatch(proj_re, proj):
    print(proj)
else:
    m = re.fullmatch("(" + proj_re + ")-" + re.escape(sys.argv[1]) + "-hugo-releases", value("releases_bucket_name"))
    print(m.group(1) if m else "")
'
tf_file_project=""
if [ -n "$tf_outputs_in" ] && [ -r "$tf_outputs_in" ]; then
  tf_file_project="$(python3 -c "$tf_outputs_project_py" "$env_name" <"$tf_outputs_in" 2>/dev/null || true)"
fi

# Terraform loads terraform.tfvars, terraform.tfvars.json, then *.auto.tfvars and
# *.auto.tfvars.json in lexical order; a later file overrides an earlier one.
tfvars_project=""
if [ -d "$env_dir" ]; then
  tfvars_project="$(python3 - "$env_dir" <<'PY' 2>/dev/null || true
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
print(project)
PY
)"
fi

local_state_project=""
if [ -r "${env_dir}/terraform.tfstate" ]; then
  local_state_project="$(python3 - "${env_dir}/terraform.tfstate" <<'PY' 2>/dev/null || true
import json, re, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
out = (doc.get("outputs") or {}).get("project_id") if isinstance(doc, dict) else None
val = out.get("value") if isinstance(out, dict) else None
if isinstance(val, str) and re.fullmatch(r"[a-z][a-z0-9-]{4,28}[a-z0-9]", val.strip()):
    print(val.strip())
PY
)"
fi

# A RELEASE_BUCKET named <project>-<env>-hugo-releases belongs to that project; any other name
# says nothing about its project.
release_bucket_project=""
if [ -z "${RELEASE_INDEX_LOCAL_DIR:-}" ] && [ -n "${RELEASE_BUCKET:-}" ]; then
  release_bucket_name="${RELEASE_BUCKET#gs://}"
  release_bucket_name="${release_bucket_name%/}"
  if [[ "$release_bucket_name" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-${env_name}-hugo-releases$ ]]; then
    release_bucket_project="${BASH_REMATCH[1]}"
  fi
fi

# Everything else must belong to the anchor project: PROJECT, else the --tf-outputs
# project_id, else backend.hcl's project, else the cached backend's. The env dir's tfvars and
# its own `terraform output` come next (below); a RELEASE_BUCKET only names the project when
# all of them are empty, so a promotion's build bucket never takes the target environment's
# state or outputs for another project's.
anchor_project="$explicit_project"
[ -n "$anchor_project" ] || anchor_project="$tf_file_project"
[ -n "$anchor_project" ] || anchor_project="$backend_project"
[ -n "$anchor_project" ] || anchor_project="$cached_project"
project="$anchor_project"
# Outputs of another project are dropped; the env dir's own state is judged on its own.
if [ -n "$anchor_project" ] && [ -n "$tf_file_project" ] && [ "$tf_file_project" != "$anchor_project" ]; then
  echo "note: ignoring Terraform outputs for project ${tf_file_project}; target project is ${anchor_project}" >&2
  tf_outputs_in=""
  tf_file_project=""
fi

caller_sa="${IMPERSONATE_SA:-}"
case "$(printf '%s' "$caller_sa" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')" in
  none|false|0|off|no) caller_sa="" ;;
esac
backend_sa_stale="0"
backend_bucket_stale="0"
# A backend is another project's when its <project>-hugo-tfstate bucket names one, or, for a
# custom bucket, when its SA does; a custom bucket with this project's SA is kept.
backend_bucket_project="$(bucket_project "$backend_bucket")"
backend_sa_project="$(sa_project "$backend_sa")"
if [ -n "$anchor_project" ] && [ -n "$backend_bucket" ] \
  && { { [ -n "$backend_bucket_project" ] && [ "$backend_bucket_project" != "$anchor_project" ]; } \
    || { [ -z "$backend_bucket_project" ] && [ -n "$backend_sa_project" ] && [ "$backend_sa_project" != "$anchor_project" ]; }; }; then
  echo "note: ignoring ${backend_file}: bucket ${backend_bucket} is not ${anchor_project}-hugo-tfstate" >&2
  backend_bucket_stale="1"
  backend_sa_stale="1"
  backend_sa=""
fi
if [ -n "$anchor_project" ] && [ -n "$backend_sa" ] && [ "$backend_sa_project" != "$anchor_project" ]; then
  if [ -z "$caller_sa" ]; then
    echo "note: ignoring ${backend_file} impersonate_service_account from another project; using hugo-installer@${anchor_project}" >&2
  else
    echo "note: ignoring ${backend_file} impersonate_service_account from another project" >&2
  fi
  backend_sa=""
  backend_sa_stale="1"
fi
tf_state_stale="0"
cached_bucket_project="$(bucket_project "$cached_bucket")"
cached_sa_project="$(sa_project "$cached_sa")"
if [ -n "$anchor_project" ] \
  && { { [ -n "$cached_bucket_project" ] && [ "$cached_bucket_project" != "$anchor_project" ]; } \
    || { [ -z "$cached_bucket_project" ] && [ -n "$cached_sa_project" ] && [ "$cached_sa_project" != "$anchor_project" ]; }; }; then
  echo "note: ignoring ${tfstate_file}: cached backend bucket ${cached_bucket:-unknown} is not ${anchor_project}-hugo-tfstate" >&2
  tf_state_stale="1"
fi
# State of another project anywhere in the env dir: the readiness checks must get a clean
# copy without it, or 50-edge.sh's own `terraform output` would read that project.
foreign_state="0"
if [ "$backend_bucket_stale" = "1" ] || [ "$tf_state_stale" = "1" ]; then
  foreign_state="1"
fi
if [ -n "$anchor_project" ] && [ -n "$tfvars_project" ] && [ "$tfvars_project" != "$anchor_project" ]; then
  echo "note: ignoring ${env_dir} tfvars: project_id ${tfvars_project} is not ${anchor_project}" >&2
  foreign_state="1"
fi
if [ -n "$anchor_project" ] && [ -n "$local_state_project" ] && [ "$local_state_project" != "$anchor_project" ]; then
  echo "note: ignoring ${env_dir}/terraform.tfstate: project_id ${local_state_project} is not ${anchor_project}" >&2
  foreign_state="1"
fi

cached_sa_usable() {
  [ -n "$cached_sa" ] && [ "$tf_state_stale" != "1" ] \
    && { [ -z "$project" ] || [ "$(sa_project "$cached_sa")" = "$project" ]; }
}

no_impersonate="0"
expected_sa=""
desired_sa=""
# Decide impersonation for the current project: the caller's SA, else backend.hcl's, else
# the cached backend's, else hugo-installer@<project>; WIF already acting as it disables it.
resolve_impersonation() {
  expected_sa="$caller_sa"
  [ -n "$expected_sa" ] || expected_sa="$backend_sa"
  if [ -z "$expected_sa" ] && cached_sa_usable; then
    expected_sa="$cached_sa"
  fi
  if [ -z "$expected_sa" ] && [ -n "$project" ]; then
    expected_sa="hugo-installer@${project}.iam.gserviceaccount.com"
  fi
  local imp_args=(--target-sa "$expected_sa" --gcloud-bin "$gcloud_bin")
  [ "$no_impersonate_flag" != "1" ] || imp_args+=(--no-impersonate)
  no_impersonate="$(bash "${SCRIPT_DIR}/impersonation.sh" "${imp_args[@]}")"
  desired_sa=""
  [ "$no_impersonate" = "1" ] || desired_sa="$expected_sa"
  # gcloud, terraform, helm's auth plugin and the ready.d checks read these ahead of
  # IMPERSONATE_SA, so an ambient value must never outrank this run's decision.
  if [ -n "$desired_sa" ]; then
    export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$desired_sa"
    export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$desired_sa"
  else
    unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT
  fi
}
# With no anchor, the env dir's tfvars name the project before the identity is decided and
# the outputs are read; outputs naming another project overrule them below.
project_from_tfvars="0"
if [ -z "$project" ] && [[ "$tfvars_project" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
  project="$tfvars_project"
  project_from_tfvars="1"
fi
resolve_impersonation

mirror_env="0"
if [ "$no_impersonate" = "1" ] || [ "$backend_sa_stale" = "1" ] || [ "$foreign_state" = "1" ] \
  || { [ -n "$cached_sa" ] && [ "$cached_sa" != "$desired_sa" ]; }; then
  mirror_env="1"
fi

# The pre-INF-READY checks (41-otel-cloud.sh, 50-edge.sh) pass any IMPERSONATE_SA, or the
# backend.hcl impersonate_service_account, verbatim to gcloud/terraform. With impersonation
# disabled no readiness path may see an installer SA (WIF rejects self-impersonation); with
# a backend SA or cached backend from another project they must not see that project.
# The env dir is mirrored by symlink, with backend.hcl and .terraform/terraform.tfstate
# rewritten; a backend.hcl or cached backend for another project's bucket is left out
# entirely, and so are local state and tfvars whenever any state belongs to another project.
mirror_env_dir() {
  local mirror_dir="${tmp_dir}/tf-envs/${env_name}"
  local env_dir_abs entry name
  rm -rf "$mirror_dir"
  mkdir -p "$mirror_dir"
  if [ -d "$env_dir" ]; then
    env_dir_abs="$(cd "$env_dir" && pwd)"
    shopt -s dotglob nullglob
    for entry in "$env_dir_abs"/*; do
      name="$(basename "$entry")"
      case "$name" in backend.hcl|.terraform) continue ;; esac
      if [ "$foreign_state" = "1" ]; then
        case "$name" in
          *.tfstate|*.tfstate.backup|.terraform.tfstate.lock.info|*.tfvars|*.tfvars.json) continue ;;
        esac
      fi
      ln -s "$entry" "${mirror_dir}/${name}"
    done
    if [ -d "${env_dir_abs}/.terraform" ] && [ "$tf_state_stale" != "1" ]; then
      mkdir -p "${mirror_dir}/.terraform"
      for entry in "${env_dir_abs}/.terraform"/*; do
        name="$(basename "$entry")"
        [ "$name" = "terraform.tfstate" ] && continue
        ln -s "$entry" "${mirror_dir}/.terraform/${name}"
      done
      if [ -r "${env_dir_abs}/.terraform/terraform.tfstate" ]; then
        python3 - "${env_dir_abs}/.terraform/terraform.tfstate" "${mirror_dir}/.terraform/terraform.tfstate" "$desired_sa" <<'PY'
import json, os, sys
src, dst, sa = sys.argv[1:4]
doc = json.load(open(src, encoding="utf-8"))
cfg = (doc.get("backend") or {}).get("config") if isinstance(doc, dict) else None
if isinstance(cfg, dict):
    if sa:
        cfg["impersonate_service_account"] = sa
    else:
        cfg.pop("impersonate_service_account", None)
fd = os.open(dst, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
with os.fdopen(fd, "w", encoding="utf-8") as fh:
    json.dump(doc, fh)
PY
      fi
    fi
    shopt -u dotglob nullglob
  fi
  if [ -r "$backend_file" ] && [ "$backend_bucket_stale" != "1" ]; then
    { grep -Ev '^[[:space:]]*impersonate_service_account[[:space:]]*=' "$backend_file" || true; } \
      >"${mirror_dir}/backend.hcl"
  fi
  export TF_ENVS_DIR="${tmp_dir}/tf-envs"
}

tf_out_dir="$env_dir"
if [ "$mirror_env" = "1" ]; then
  mirror_env_dir
  tf_out_dir="${TF_ENVS_DIR}/${env_name}"
fi

# Capture non-sensitive edge outputs from Terraform (or --tf-outputs); the raw JSON holds
# DB/Redis passwords, so it only ever travels over a pipe.
tf_raw_json=""
if [ -n "$tf_outputs_in" ] && [ -r "$tf_outputs_in" ]; then
  tf_raw_json="$(cat "$tf_outputs_in")"
elif [ "$tf_state_stale" != "1" ] && [ -d "$tf_out_dir" ] && command -v "$tf_bin" >/dev/null 2>&1; then
  set +e
  if [ "$no_impersonate" = "1" ]; then
    tf_raw_json="$(env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT \
      "$tf_bin" -chdir="$tf_out_dir" output -json 2>/dev/null)"
  elif [ -n "$desired_sa" ]; then
    tf_raw_json="$(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$desired_sa" "$tf_bin" -chdir="$tf_out_dir" output -json 2>/dev/null)"
  else
    tf_raw_json="$("$tf_bin" -chdir="$tf_out_dir" output -json 2>/dev/null)"
  fi
  tf_rc=$?
  set -e
  if [ "$tf_rc" -ne 0 ]; then
    tf_raw_json=""
  fi
fi

tf_project=""
tf_domain=""
tf_app_host=""
tf_api_host=""
tf_otlp_host=""
tf_namespace=""
tf_bucket=""
edge_tf_outputs_file=""

if [ -n "$tf_raw_json" ] && command -v python3 >/dev/null 2>&1; then
  edge_tf_outputs_file="${tmp_dir}/edge-tf-outputs.json"
  tf_filter_py="$(cat <<'PY'
import json, os, sys

out_path = sys.argv[1]
try:
    data = json.load(sys.stdin)
except Exception:
    sys.exit(0)
if not isinstance(data, dict):
    sys.exit(0)

ALLOWED_KEYS = (
    "project_id",
    "edge_domain",
    "domain",
    "edge_hosts",
    "hosts",
    "app_host",
    "api_host",
    "otlp_host",
    "edge_certificate_id",
    "edge_certificate_name",
    "edge_certificate_map_name",
    "edge_static_ip_name",
    "edge_static_ip_address",
    "edge_gateway_class_name",
    "certificate_name",
    "blobs_bucket_name",
    "releases_bucket_name",
    "plugins_bucket_name",
    "bucket_names",
    "bucket_urls",
    "fleet_drift_alert_policy_id",
    "fleet_drift_alert_policy_name",
    "fleet_drift_alert_policy_display_name",
)
filtered = {k: data[k] for k in ALLOWED_KEYS if k in data}
if filtered:
    fd = os.open(out_path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(filtered, fh)

def get_val(key):
    entry = data.get(key)
    if isinstance(entry, dict) and "value" in entry:
        return entry["value"]
    return entry

proj = get_val("project_id") or ""
domain = get_val("edge_domain") or get_val("domain") or ""
hosts = get_val("edge_hosts") or get_val("hosts") or {}
if not isinstance(hosts, dict):
    hosts = {}
app_h = hosts.get("app") or get_val("app_host") or ""
api_h = hosts.get("api") or get_val("api_host") or ""
otlp_h = hosts.get("otlp") or get_val("otlp_host") or ""
wi = get_val("workload_identities") or {}
api_wi = wi.get("api") if isinstance(wi, dict) else None
ns = api_wi.get("namespace") if isinstance(api_wi, dict) else ""

bucket = get_val("releases_bucket_name") or ""
for v in (proj, domain, app_h, api_h, otlp_h, ns, bucket):
    print(v.strip() if isinstance(v, str) else "")
print("__END__")
PY
)"
  tf_parsed="$(printf '%s' "$tf_raw_json" | python3 -c "$tf_filter_py" "$edge_tf_outputs_file" 2>/dev/null || true)"
  if [ -n "$tf_parsed" ]; then
    tf_end=""
    {
      IFS= read -r tf_project || true
      IFS= read -r tf_domain || true
      IFS= read -r tf_app_host || true
      IFS= read -r tf_api_host || true
      IFS= read -r tf_otlp_host || true
      IFS= read -r tf_namespace || true
      IFS= read -r tf_bucket || true
      IFS= read -r tf_end || true
    } <<< "$tf_parsed"
    if [ -n "$tf_project" ] && [[ ! "$tf_project" =~ ^[a-z][a-z0-9-]{4,28}[a-z0-9]$ ]]; then
      echo "note: ignoring Terraform outputs with invalid project_id" >&2
      tf_end=""
      [ -z "$edge_tf_outputs_file" ] || rm -f "$edge_tf_outputs_file"
    fi
    if [ -z "$tf_project" ] && [[ "$tf_bucket" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-${env_name}-hugo-releases$ ]]; then
      tf_project="${BASH_REMATCH[1]}"
    fi
    if [ "$tf_end" != "__END__" ]; then
      tf_project=""
      tf_domain=""
      tf_app_host=""
      tf_api_host=""
      tf_otlp_host=""
      tf_namespace=""
    fi
  fi
  [ -s "$edge_tf_outputs_file" ] || edge_tf_outputs_file=""
fi
unset tf_raw_json

if [ -n "$anchor_project" ] && [ -n "$tf_project" ] && [ "$tf_project" != "$anchor_project" ]; then
  echo "note: ignoring Terraform outputs for project ${tf_project}; target project is ${anchor_project}" >&2
  tf_project=""
  tf_domain=""
  tf_app_host=""
  tf_api_host=""
  tf_otlp_host=""
  tf_namespace=""
  [ -z "$edge_tf_outputs_file" ] || rm -f "$edge_tf_outputs_file"
  edge_tf_outputs_file=""
  # The env dir's backend and cached state led to that project: the mirror keeps neither, so
  # no readiness check can read its outputs again.
  foreign_state="1"
  tf_state_stale="1"
  backend_bucket_stale="1"
  mirror_env="1"
  mirror_env_dir
  tf_out_dir="${TF_ENVS_DIR}/${env_name}"
fi

# The mirror is rebuilt whenever the identity changes, so its cached backend follows it.
adopt_project() {
  project="$1"
  if [ -z "$expected_sa" ]; then
    resolve_impersonation
    if [ "$mirror_env" = "1" ] || [ "$no_impersonate" = "1" ] \
      || { [ -n "$cached_sa" ] && [ "$cached_sa" != "$desired_sa" ]; }; then
      mirror_env="1"
      mirror_env_dir
      tf_out_dir="${TF_ENVS_DIR}/${env_name}"
    fi
  fi
}
# With no anchor, tfvars disagreeing with the Terraform outputs are another project's: they
# are left out of the mirror, and the identity derived from them is dropped.
if [ -z "$anchor_project" ] && [ -n "$tfvars_project" ] && [ -n "$tf_project" ] && [ "$tfvars_project" != "$tf_project" ]; then
  echo "note: ignoring ${env_dir} tfvars: project_id ${tfvars_project} is not ${tf_project}" >&2
  foreign_state="1"
  mirror_env="1"
  mirror_env_dir
  tf_out_dir="${TF_ENVS_DIR}/${env_name}"
  if [ "$project_from_tfvars" = "1" ]; then
    project=""
    expected_sa=""
  fi
fi
if [ -z "$project" ] && [ -n "$tf_project" ]; then
  adopt_project "$tf_project"
fi
# Exactly as resolve.sh does for make deploy, judged against the final target project:
# --release-bucket is the artifact source whatever its project and never moves the target;
# an ambient RELEASE_BUCKET named *-hugo-releases other than <target>-<env>-hugo-releases is
# dropped. Only with no other source does a <project>-<env>-hugo-releases bucket name it.
if [ -n "${release_bucket_name:-}" ] && [ -z "${RELEASE_INDEX_LOCAL_DIR:-}" ]; then
  if [ -z "$project" ] && [ -n "$release_bucket_project" ]; then
    adopt_project "$release_bucket_project"
  elif [ -n "$project" ] && [ "$release_bucket_explicit" = "1" ]; then
    [ "$release_bucket_project" = "$project" ] || release_bucket_project=""
  elif [ -n "$project" ] && [[ "$release_bucket_name" == *-hugo-releases ]] \
    && [ "$release_bucket_name" != "${project}-${env_name}-hugo-releases" ]; then
    echo "note: ignoring RELEASE_BUCKET gs://${release_bucket_name}: not a releases bucket of target project ${project}" >&2
    unset RELEASE_BUCKET GCP_RELEASES_BUCKET
    release_bucket_project=""
  fi
fi

# Parse optional config/env/<env>.yaml (base_url / domain / edge.hosts.*).
cfg_base_url=""
cfg_api_url=""
cfg_otlp_url=""
cfg_domain=""
cfg_app_host=""
cfg_api_host=""
cfg_otlp_host=""

if [ -r "$env_config_file" ] && command -v python3 >/dev/null 2>&1; then
  cfg_parsed="$(python3 - "$env_config_file" <<'PY' 2>/dev/null || true
import json, re, sys

path = sys.argv[1]
try:
    text = open(path, "r", encoding="utf-8").read()
except OSError:
    sys.exit(0)

flat = {}

def walk_obj(obj, prefix=""):
    if not isinstance(obj, dict):
        return
    for k, v in obj.items():
        key = f"{prefix}.{k}" if prefix else str(k)
        if isinstance(v, dict):
            walk_obj(v, key)
        elif isinstance(v, str):
            flat[key] = v.strip()

stripped = text.strip()
parsed_json = False
if stripped.startswith("{"):
    try:
        walk_obj(json.loads(stripped))
        parsed_json = True
    except Exception:
        parsed_json = False

if not parsed_json:
    stack = []
    for raw_line in text.splitlines():
        if not raw_line.strip() or raw_line.lstrip().startswith("#"):
            continue
        indent = len(raw_line) - len(raw_line.lstrip(" "))
        line = raw_line.strip()
        if line.startswith("- "):
            continue
        m = re.match(r"^([A-Za-z0-9_.-]+)\s*:\s*(.*)$", line)
        if not m:
            continue
        key, val = m.group(1), m.group(2).strip()
        while stack and stack[-1][0] >= indent:
            stack.pop()
        if val == "" or val.startswith("#"):
            stack.append((indent, key))
            continue
        if len(val) >= 2 and val[0] == val[-1] and val[0] in ("'", '"'):
            val = val[1:-1]
        else:
            val = re.sub(r"\s+#.*$", "", val).strip()
        full_key = ".".join([k for _, k in stack] + [key])
        flat[full_key] = val

def pick(*keys):
    for k in keys:
        v = flat.get(k, "").strip()
        if v:
            return v
    return ""

base_url = pick("hugo_base_url", "base_url", "baseUrl", "global.baseUrl", "app_url", "web_url")
api_url = pick("hugo_api_url", "api_url", "edge.api_url")
otlp_url = pick("hugo_otlp_url", "otlp_url", "edge.otlp_url")
domain = pick("edge.domain", "edge_domain", "domain", "base_domain")
app_host = pick("edge.hosts.app", "hosts.app", "app_host")
api_host = pick("edge.hosts.api", "hosts.api", "api_host")
otlp_host = pick("edge.hosts.otlp", "hosts.otlp", "otlp_host")

for v in (base_url, api_url, otlp_url, domain, app_host, api_host, otlp_host):
    print(v)
print("__END__")
PY
)"
  if [ -n "$cfg_parsed" ]; then
    cfg_end=""
    {
      IFS= read -r cfg_base_url || true
      IFS= read -r cfg_api_url || true
      IFS= read -r cfg_otlp_url || true
      IFS= read -r cfg_domain || true
      IFS= read -r cfg_app_host || true
      IFS= read -r cfg_api_host || true
      IFS= read -r cfg_otlp_host || true
      IFS= read -r cfg_end || true
    } <<< "$cfg_parsed"
    if [ "$cfg_end" != "__END__" ]; then
      cfg_base_url=""
      cfg_api_url=""
      cfg_otlp_url=""
      cfg_domain=""
      cfg_app_host=""
      cfg_api_host=""
      cfg_otlp_host=""
    fi
  fi
fi

ensure_https_url() {
  local val="${1%/}"
  case "$val" in
    http://*|https://*) printf '%s\n' "$val" ;;
    *) printf 'https://%s\n' "$val" ;;
  esac
}

# Resolve HUGO_BASE_URL: explicit env -> Terraform edge output -> config/env/<env>.yaml -> EDGE_BASE_DOMAIN.
ready_base_url="${HUGO_BASE_URL:-${EDGE_APP_URL:-${WEB_URL:-}}}"
if [ -z "$ready_base_url" ]; then
  if [ -n "$tf_app_host" ]; then
    ready_base_url="$(ensure_https_url "$tf_app_host")"
  elif [ -n "$tf_domain" ]; then
    ready_base_url="https://app.${tf_domain}"
  elif [ -n "$cfg_base_url" ]; then
    ready_base_url="$(ensure_https_url "$cfg_base_url")"
  elif [ -n "$cfg_app_host" ]; then
    ready_base_url="$(ensure_https_url "$cfg_app_host")"
  elif [ -n "$cfg_domain" ]; then
    ready_base_url="https://app.${cfg_domain}"
  elif [ -n "${EDGE_BASE_DOMAIN:-}" ]; then
    ready_base_url="https://app.${EDGE_BASE_DOMAIN}"
  fi
fi
ready_base_url="${ready_base_url%/}"

# Resolve HUGO_OTLP_URL (base path ending in /otlp for scripts/ready.d/25-otel.sh).
ready_otlp_url="${HUGO_OTLP_URL:-}"
if [ -z "$ready_otlp_url" ]; then
  if [ -n "${EDGE_OTLP_URL:-}" ]; then
    ready_otlp_url="${EDGE_OTLP_URL%/}/otlp"
  elif [ -n "$tf_otlp_host" ]; then
    ready_otlp_url="$(ensure_https_url "$tf_otlp_host")/otlp"
  elif [ -n "$tf_domain" ]; then
    ready_otlp_url="https://otlp.${tf_domain}/otlp"
  elif [ -n "$cfg_otlp_url" ]; then
    ready_otlp_url="$(ensure_https_url "$cfg_otlp_url")"
    case "$ready_otlp_url" in
      */otlp) ;;
      *) ready_otlp_url="${ready_otlp_url}/otlp" ;;
    esac
  elif [ -n "$cfg_otlp_host" ]; then
    ready_otlp_url="$(ensure_https_url "$cfg_otlp_host")/otlp"
  elif [ -n "$cfg_domain" ]; then
    ready_otlp_url="https://otlp.${cfg_domain}/otlp"
  elif [ -n "${EDGE_BASE_DOMAIN:-}" ]; then
    ready_otlp_url="https://otlp.${EDGE_BASE_DOMAIN}/otlp"
  fi
fi
ready_otlp_url="${ready_otlp_url%/}"

# Resolve HUGO_API_URL (EDGE_API_URL for 50-edge.sh, HUGO_API_URL for 10-cloud.sh).
ready_api_url="${HUGO_API_URL:-${EDGE_API_URL:-}}"
if [ -z "$ready_api_url" ]; then
  if [ -n "$tf_api_host" ]; then
    ready_api_url="$(ensure_https_url "$tf_api_host")"
  elif [ -n "$tf_domain" ]; then
    ready_api_url="https://api.${tf_domain}"
  elif [ -n "$cfg_api_url" ]; then
    ready_api_url="$(ensure_https_url "$cfg_api_url")"
  elif [ -n "$cfg_api_host" ]; then
    ready_api_url="$(ensure_https_url "$cfg_api_host")"
  elif [ -n "$cfg_domain" ]; then
    ready_api_url="https://api.${cfg_domain}"
  elif [ -n "${EDGE_BASE_DOMAIN:-}" ]; then
    ready_api_url="https://api.${EDGE_BASE_DOMAIN}"
  fi
fi
ready_api_url="${ready_api_url%/}"

ready_domain="${EDGE_BASE_DOMAIN:-${tf_domain:-${cfg_domain}}}"
helm_namespace="${helm_namespace:-${tf_namespace:-hugo}}"

version_re='^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$'

# Version of the newest `deployed` Helm revision. deploy.sh records `version=<v>` as the
# description; a `helm rollback` revision only says "Rollback to <n>", so the chain of
# rollback targets is followed through history, then each revision's stored values
# (global.releaseVersion) are read. Every candidate must be a 5-part version.
helm_deployed_version() {
  command -v "$helm_bin" >/dev/null 2>&1 || return 0
  local hist_file="${tmp_dir}/helm-history.json"
  local vals_file="${tmp_dir}/helm-values.json"
  "$helm_bin" history "$helm_release" -n "$helm_namespace" --max 50 -o json >"$hist_file" 2>/dev/null || return 0
  local parsed ver="" revs="" rev cand
  parsed="$(python3 - "$hist_file" <<'PY' 2>/dev/null || true
import json, re, sys
ver_re = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$")
desc_re = re.compile(r"(?:^|[\s(=])([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})(?=$|[\s),;])")
rb_re = re.compile(r"^\s*Rollback to (\d+)\b")
rows = json.load(open(sys.argv[1], encoding="utf-8"))
by_rev = {}
for r in rows if isinstance(rows, list) else []:
    try:
        by_rev[int(r.get("revision", 0))] = r
    except (AttributeError, TypeError, ValueError):
        continue
deployed = [n for n, r in by_rev.items() if str(r.get("status", "")).lower() == "deployed"]
if not deployed:
    sys.exit(0)
rev, chain, ver = max(deployed), [], ""
while rev in by_rev and rev not in chain:
    chain.append(rev)
    row = by_rev[rev]
    desc = str(row.get("description") or "")
    m = desc_re.search(desc)
    app_ver = str(row.get("app_version") or "").strip()
    if m:
        ver = m.group(1)
    elif ver_re.match(app_ver):
        ver = app_ver
    if ver:
        break
    rb = rb_re.match(desc)
    if not rb:
        break
    rev = int(rb.group(1))
print(ver)
print(" ".join(str(n) for n in chain))
PY
)"
  {
    IFS= read -r ver || true
    IFS= read -r revs || true
  } <<<"$parsed"
  [[ "$ver" =~ $version_re ]] || ver=""
  if [ -z "$ver" ]; then
    for rev in $revs; do
      "$helm_bin" get values "$helm_release" -n "$helm_namespace" --revision "$rev" -o json >"$vals_file" 2>/dev/null || continue
      while IFS= read -r cand; do
        if [[ "$cand" =~ $version_re ]]; then
          ver="$cand"
          break
        fi
      done < <(python3 - "$vals_file" <<'PY' 2>/dev/null || true
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
if isinstance(doc, dict):
    for scope, key in (("global", "releaseVersion"), (None, "releaseVersion"), ("hugo", "version")):
        holder = doc.get(scope) if scope else doc
        val = holder.get(key) if isinstance(holder, dict) else None
        if isinstance(val, str) and val.strip():
            print(val.strip())
PY
)
      [ -z "$ver" ] || break
    done
  fi
  printf '%s\n' "$ver"
}

# Version of REL from its release.json, resolved exactly as deploy.sh resolves it.
rel_release_version() {
  [ -n "$rel_val" ] || return 0
  local resolve_args=(--rel "$rel_val" --out "${tmp_dir}/release.json" --print-version) bucket_mode="0"
  if [ -n "${RELEASE_INDEX_LOCAL_DIR:-}" ]; then
    resolve_args+=(--local-dir "$RELEASE_INDEX_LOCAL_DIR")
  elif [ -n "${RELEASE_BUCKET:-}" ]; then
    resolve_args+=(--bucket "$RELEASE_BUCKET")
    bucket_mode="1"
  else
    resolve_args+=(--env "$env_name" --tf-dir "$tf_out_dir")
    if [ -n "$edge_tf_outputs_file" ]; then
      resolve_args+=(--tf-outputs "$edge_tf_outputs_file")
    fi
  fi
  local resolve_sa="$expected_sa" imp_env=()
  if [ "$no_impersonate" = "1" ]; then
    resolve_args+=(--no-impersonate)
    resolve_sa=""
  fi
  # A bucket only gets the caller's SA, or one of the target project (a cross-project
  # --release-bucket is read as the target environment's installer) or of the bucket's own
  # project by its name: never a backend.hcl, cached or derived SA of some other project.
  if [ "$bucket_mode" = "1" ] && [ -n "$resolve_sa" ] && [ "$resolve_sa" != "$caller_sa" ]; then
    local sa_proj
    sa_proj="$(sa_project "$resolve_sa")"
    if [ -z "$sa_proj" ] || { [ "$sa_proj" != "$project" ] && [ "$sa_proj" != "$release_bucket_project" ]; }; then
      resolve_sa=""
      imp_env=(-u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT)
    fi
  fi
  # Only outputs this script accepted reach resolve.sh, never the caller's TF_OUTPUTS.
  # A project this script only inferred is not forced on resolve.sh: it anchors on the
  # outputs, TF_DIR, backend and tfvars itself, and trusts a custom releases bucket they name.
  local project_env=(-u PROJECT)
  [ -z "$explicit_project" ] || project_env=("PROJECT=${explicit_project}")
  env -u TF_OUTPUTS -u EDGE_TF_OUTPUTS_JSON -u HUGO_TF_OUTPUT_JSON -u GCP_PROJECT_ID "${project_env[@]}" ${imp_env[@]+"${imp_env[@]}"} \
    IMPERSONATE_SA="$resolve_sa" NO_IMPERSONATE="$no_impersonate" \
    TF_BIN="$tf_bin" GCLOUD_BIN="$gcloud_bin" \
    bash "${SCRIPT_DIR}/resolve.sh" "${resolve_args[@]}" 2>/dev/null | tail -n 1 || true
}

# resolve.sh and the checks only ever see the sanitized outputs this script accepted; a rejected file (another
# project's, or unparseable) must not reach them through the caller's environment.
if [ -n "$edge_tf_outputs_file" ]; then
  export EDGE_TF_OUTPUTS_JSON="$edge_tf_outputs_file"
  unset TF_OUTPUTS HUGO_TF_OUTPUT_JSON
else
  unset EDGE_TF_OUTPUTS_JSON TF_OUTPUTS HUGO_TF_OUTPUT_JSON
fi

if [ -z "$expected_version" ]; then
  expected_version="$(helm_deployed_version)"
  [[ "$expected_version" =~ $version_re ]] || expected_version=""
fi
if [ -z "$expected_version" ]; then
  expected_version="$(rel_release_version)"
  [[ "$expected_version" =~ $version_re ]] || expected_version=""
fi
if [ -z "$expected_version" ]; then
  echo "warning: could not resolve the deployed release version for ENV=${env_name}; checks fall back to scripts/buildinfo.sh --version" >&2
fi

has_make_ready() {
  if [ "${FORCE_MAKE_READY:-0}" = "1" ]; then
    return 0
  fi
  if [ "${SKIP_MAKE_READY_PROBE:-0}" = "1" ]; then
    return 1
  fi
  grep -Eq '^ready:' "${REPO_ROOT}/Makefile" "${REPO_ROOT}"/make/*/*.mk 2>/dev/null
}

export ENV="$env_name"
export HUGO_ENV="$env_name"
if [ -n "$ready_base_url" ]; then
  export HUGO_BASE_URL="$ready_base_url"
  [ -n "${EDGE_APP_URL:-}" ] || export EDGE_APP_URL="$ready_base_url"
fi
if [ -n "$ready_api_url" ]; then
  export HUGO_API_URL="$ready_api_url"
  [ -n "${EDGE_API_URL:-}" ] || export EDGE_API_URL="$ready_api_url"
fi
if [ -n "$ready_otlp_url" ]; then
  export HUGO_OTLP_URL="$ready_otlp_url"
  [ -n "${EDGE_OTLP_URL:-}" ] || export EDGE_OTLP_URL="${ready_otlp_url%/otlp}"
fi
if [ -n "$ready_domain" ]; then
  export EDGE_BASE_DOMAIN="$ready_domain"
fi
if [ -n "$expected_version" ]; then
  export EXPECTED_VERSION="$expected_version"
fi
if [ -n "$project" ]; then
  export PROJECT="$project" GCP_PROJECT_ID="$project" GOOGLE_CLOUD_PROJECT="$project" \
    CLOUDSDK_CORE_PROJECT="$project" PROJECT_ID="$project"
else
  unset PROJECT GCP_PROJECT_ID GOOGLE_CLOUD_PROJECT CLOUDSDK_CORE_PROJECT PROJECT_ID
fi
# `make ready` and the ready.d drop-ins read the same env dir and binaries as this script.
[ "$mirror_env" = "1" ] || export TF_ENVS_DIR="$tf_envs_dir"
[ "$tf_bin_explicit" != "1" ] || export TF_BIN="$tf_bin"
[ "$gcloud_bin_explicit" != "1" ] || export GCLOUD_BIN="$gcloud_bin"

if [ "$no_impersonate" = "1" ]; then
  unset IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT
  export NO_IMPERSONATE=1
elif [ -n "$desired_sa" ]; then
  export IMPERSONATE_SA="$desired_sa"
  export GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$desired_sa"
  export CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$desired_sa"
else
  unset IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT
fi

# GNU Make passes the caller's command-line variables (`make cloud-up TF_OUTPUTS=...
# IMPERSONATE_SA=...`) down through MAKEFLAGS; they would override the exports above in
# every child make.
unset MAKEFLAGS MAKEOVERRIDES MFLAGS

run_ready_script() {
  local rc=0
  bash "$ready_script" || rc=$?
  exit "$rc"
}

# Path 1: an explicitly chosen dispatcher always wins over the `make ready` probe.
if [ "$ready_script_explicit" = "1" ]; then
  run_ready_script
fi

# Path 2: `make ready` (delivered by INF-READY).
if [ "$ready_dispatch" = "1" ] && has_make_ready; then
  make_args=(--no-print-directory -C "$REPO_ROOT" ready "ENV=${env_name}" "HUGO_ENV=${env_name}")
  [ -z "$ready_base_url" ] || make_args+=("HUGO_BASE_URL=${ready_base_url}")
  [ -z "$ready_api_url" ] || make_args+=("HUGO_API_URL=${ready_api_url}")
  [ -z "$ready_otlp_url" ] || make_args+=("HUGO_OTLP_URL=${ready_otlp_url}")
  [ -z "$expected_version" ] || make_args+=("EXPECTED_VERSION=${expected_version}")
  [ -z "$project" ] || make_args+=("PROJECT=${project}")
  if [ "$no_impersonate" = "1" ]; then
    make_args+=(NO_IMPERSONATE=1 "IMPERSONATE_SA=")
  else
    make_args+=("IMPERSONATE_SA=${desired_sa}")
  fi
  make_args+=("TF_ENVS_DIR=${TF_ENVS_DIR}")
  [ "$tf_bin_explicit" != "1" ] || make_args+=("TF_BIN=${tf_bin}")
  [ "$gcloud_bin_explicit" != "1" ] || make_args+=("GCLOUD_BIN=${gcloud_bin}")
  rc=0
  env -u MAKEFLAGS -u MAKEOVERRIDES -u MFLAGS -u TF_OUTPUTS -u HUGO_TF_OUTPUT_JSON \
    "$make_bin" "${make_args[@]}" || rc=$?
  exit "$rc"
fi

# Path 3: `scripts/ready.sh` (if present without a Make target).
if [ "$ready_dispatch" = "1" ] && [ -f "$ready_script" ]; then
  run_ready_script
fi

# Path 4: pre-INF-READY fallback over scripts/ready.d/*.sh, limited to checks a
# host outside the cluster can run against a cloud environment.
has_edge_check="0"
if [ -f "${ready_d_dir}/50-edge.sh" ]; then
  has_edge_check="1"
fi

failures=0
ran_any=0

for check in "${ready_d_dir}"/*.sh; do
  [ -f "$check" ] || continue
  base="$(basename "$check")"

  if [ "$env_name" != "local" ]; then
    case "$base" in
      [0-9]*-healthshim.sh|[0-9]*-bifrost.sh|[0-9]*-hugod.sh)
        echo "note: skipping local-only check ${check} for cloud ENV=${env_name}" >&2
        continue
        ;;
      [0-9]*-fakes.sh|[0-9]*-fakes-*.sh)
        if [ "${CLOUD_READY_INCLUDE_FAKES:-0}" != "1" ]; then
          echo "note: skipping local/CI fakes check ${check} for cloud ENV=${env_name} (set CLOUD_READY_INCLUDE_FAKES=1 if /fake/* is deployed)" >&2
          continue
        fi
        if [ -z "$ready_base_url" ]; then
          echo "note: skipping ${check} for cloud ENV=${env_name} (no cloud HUGO_BASE_URL resolved)" >&2
          continue
        fi
        ;;
      [0-9]*-web.sh)
        if [ "$has_edge_check" = "1" ]; then
          echo "note: skipping ${check} for cloud ENV=${env_name} (superseded by ${ready_d_dir}/50-edge.sh)" >&2
          continue
        fi
        if [ -z "$ready_base_url" ]; then
          echo "note: skipping ${check} for cloud ENV=${env_name} (no cloud HUGO_BASE_URL resolved; refusing to probe hugo.localtest.me)" >&2
          continue
        fi
        ;;
      [0-9]*-otel.sh)
        if [ "$has_edge_check" = "1" ]; then
          echo "note: skipping ${check} for cloud ENV=${env_name} (superseded by ${ready_d_dir}/50-edge.sh)" >&2
          continue
        fi
        if [ -z "$ready_otlp_url" ]; then
          echo "note: skipping ${check} for cloud ENV=${env_name} (no cloud HUGO_OTLP_URL resolved)" >&2
          continue
        fi
        ;;
      [0-9]*-vertex.sh)
        vertex_url="${INFERENCE_BIFROST_URL:-${BIFROST_URL:-}}"
        vertex_vk="${BIFROST_VK:-${INFERENCE_BIFROST_VK:-${BIFROST_VERTEX_VK:-${BIFROST_LOCAL_DEV_VK:-}}}}"
        if [ -z "$vertex_url" ] || [ -z "$vertex_vk" ]; then
          echo "note: skipping in-cluster Vertex probe ${check} for cloud ENV=${env_name} (set BIFROST_URL and BIFROST_VK to run from host)" >&2
          continue
        fi
        ;;
    esac
  fi

  ran_any=$((ran_any + 1))
  check_rc=0
  bash "$check" || check_rc=$?
  if [ "$check_rc" -ne 0 ]; then
    failures=$((failures + 1))
  fi
done

if [ "$ran_any" -eq 0 ] && [ "$env_name" != "local" ]; then
  echo "error: no cloud-applicable readiness checks ran from ${ready_d_dir} for ENV=${env_name}" >&2
  exit 1
fi

[ "$failures" -eq 0 ]
