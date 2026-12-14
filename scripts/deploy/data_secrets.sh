#!/usr/bin/env bash
# Run scripts/secrets/bootstrap.sh with DATABASE_URL / REDIS_URL derived from this
# environment's Terraform outputs when the caller did not provide them.
#
# The data module creates the hugo-database-url and hugo-redis-url Secret Manager shells
# with no versions, and the manifest marks both `generator: provided`, so a fresh
# `make cloud-up` would stop at bootstrap. bootstrap.sh only adds a provided value when
# the secret has no ENABLED version, so values derived here seed a fresh install and never
# replace a live secret.
#
# The URLs match modules/data: Cloud SQL is private-IP only with ssl_mode ENCRYPTED_ONLY
# (sslmode=require), Memorystore has AUTH and transit_encryption_mode SERVER_AUTHENTICATION
# (rediss:// on its TLS port, with the AUTH string and the Google-managed server CA as
# unpadded URL-safe base64 in ?cacert_b64=, which hugo-cloud's /readyz ping and ready.sh read). REDIS_URL
# is only derived when all four are known: an unauthenticated or unverifiable URL would
# become the secret's first version. Terraform's JSON travels over a pipe only, and
# neither URL is printed or written to disk.
#
# The identity applies to `terraform output` and to bootstrap.sh alike (IMPERSONATE_SA=none|<sa>
# plus aligned GOOGLE_/CLOUDSDK_ impersonation env, which is unset whenever no SA is chosen).
# It comes from --no-impersonate / --impersonate-sa, else a bootstrap IMPERSONATE_SA=... or
# --impersonate-service-account argument after `--`, else NO_IMPERSONATE=1 / IMPERSONATE_SA
# from the environment (ignored when it names another project than PROJECT); `none` (or
# false/0/off/no) disables impersonation and is never exported or written into a backend
# config. Impersonation is also disabled when WIF, GCP_SERVICE_ACCOUNT or the active gcloud
# account already is the SA (scripts/deploy/impersonation.sh). A cached backend whose
# impersonation SA disagrees with this run is read through a mirror with that SA rewritten, and
# an uninitialized env dir with a backend.hcl is initialized in a mirror. A --tf-dir outside
# deploy/terraform/envs/<env> hands its backend.hcl to bootstrap.sh as BACKEND_HCL.
#
# PROJECT and ENV are read from every form bootstrap.sh takes (PROJECT=/GCP_PROJECT=/--project,
# ENV=/--env, else PROJECT/GCP_PROJECT/GOOGLE_CLOUD_PROJECT and ENV); the last one wins and an
# empty one clears the project, ambient ones included. A non-empty PROJECT, GCP_PROJECT,
# GOOGLE_CLOUD_PROJECT or --project is used as given (one that is neither a project ID nor
# <prefix>:<p> exits 2).
# Without one, the project is the one every source this run reads names (the --tf-outputs project_id, else
# the env dir's backend.hcl and cached backend, plus the backend file bootstrap.sh reads:
# BACKEND_HCL, the --tf-dir's or deploy/terraform/envs/<env>/backend.hcl); sources that
# disagree, or a backend whose state bucket and SA name two projects, exit 2.
# bootstrap.sh always gets PROJECT and its identity (IMPERSONATE_SA=<sa>|none) explicitly: the SA
# given, else the backend file's SA, else (without --tf-outputs, whose run never reads --tf-dir)
# backend.hcl's, else the cached backend's; every SA terraform or bootstrap.sh would impersonate
# passes the self-impersonation check above. A domain- or prefix-scoped <prefix>:<p> is the
# project of <sa>@<p>.<prefix>.iam.gserviceaccount.com and has no <p>-hugo-tfstate bucket.
# With a project, a cached backend or backend.hcl whose <x>-hugo-tfstate bucket or impersonate_service_account names
# another project is never read nor handed on (bootstrap.sh gets BACKEND_HCL=/dev/null): the
# mirror is initialized against <p>-hugo-tfstate, prefix hugo/<env>, as
# hugo-installer@<p> unless an SA was given (with --tf-outputs, only for bootstrap.sh's own
# backend file: terraform never reads --tf-dir). Outputs whose project_id is another project are
# never turned into URLs.
#
# usage: scripts/deploy/data_secrets.sh --tf-dir <dir> [--tf-outputs <file>] [--tf-bin <bin>]
#          [--impersonate-sa <sa> | --no-impersonate] [--bootstrap <script>] -- <bootstrap args...>
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"

tf_dir=""
tf_outputs=""
tf_bin="${TF_BIN:-terraform}"
impersonate_sa=""
no_impersonate="0"
bootstrap="${REPO_ROOT}/scripts/secrets/bootstrap.sh"

usage() {
  cat >&2 <<'EOF'
usage: scripts/deploy/data_secrets.sh --tf-dir <dir> [--tf-outputs <file>] [--tf-bin <bin>]
         [--impersonate-sa <sa> | --no-impersonate] [--bootstrap <script>] -- <bootstrap args...>
EOF
}

set_opt() {
  case "$1" in
    --tf-dir) tf_dir="$2" ;;
    --tf-outputs) tf_outputs="$2" ;;
    --tf-bin) tf_bin="$2" ;;
    --impersonate-sa) impersonate_sa="$2" ;;
    --bootstrap) bootstrap="$2" ;;
  esac
}

while [ $# -gt 0 ]; do
  case "$1" in
    --tf-dir|--tf-outputs|--tf-bin|--impersonate-sa|--bootstrap)
      if [ $# -lt 2 ] || [ "$2" = "--" ] || [ -z "$2" ]; then
        echo "error: $1 requires a value" >&2; usage; exit 2
      fi
      set_opt "$1" "$2"; shift 2 ;;
    --tf-dir=*|--tf-outputs=*|--tf-bin=*|--impersonate-sa=*|--bootstrap=*)
      [ -n "${1#*=}" ] || { echo "error: ${1%%=*} requires a value" >&2; usage; exit 2; }
      set_opt "${1%%=*}" "${1#*=}"; shift ;;
    --no-impersonate) no_impersonate="1"; shift ;;
    --) shift; break ;;
    -h|--help) usage; exit 0 ;;
    *) echo "error: unknown argument: $1" >&2; usage; exit 2 ;;
  esac
done

is_none() {
  case "$(printf '%s' "$1" | tr -d '[:space:]' | tr '[:upper:]' '[:lower:]')" in
    none|false|0|off|no) return 0 ;;
  esac
  return 1
}
if [ -n "$tf_outputs" ] && { [ ! -f "$tf_outputs" ] || [ ! -r "$tf_outputs" ]; }; then
  echo "error: Terraform outputs file $tf_outputs does not exist or is unreadable" >&2
  exit 2
fi
[ -z "$tf_dir" ] || [ ! -d "$tf_dir" ] || tf_dir="$(cd "$tf_dir" && pwd)"

# The bootstrap arguments as bootstrap.sh reads them (its last occurrence wins). Its SA
# arguments are taken out: the identity chosen here is appended as IMPERSONATE_SA instead.
boot_env="${ENV:-}"
# bootstrap.sh takes PROJECT, else GCP_PROJECT, else GOOGLE_CLOUD_PROJECT: each one is explicit.
boot_project="${PROJECT:-${GCP_PROJECT:-${GOOGLE_CLOUD_PROJECT:-}}}"
boot_project_src="PROJECT"
[ -n "${PROJECT:-}" ] || [ -z "${GCP_PROJECT:-}" ] || boot_project_src="GCP_PROJECT"
[ -n "${PROJECT:-}${GCP_PROJECT:-}" ] || [ -z "${GOOGLE_CLOUD_PROJECT:-}" ] || boot_project_src="GOOGLE_CLOUD_PROJECT"
boot_project_explicit="0"
[ -z "$boot_project" ] || boot_project_explicit="1"
boot_project_arg="0" boot_project_cleared="0"
boot_hcl_arg=""
arg_sa="" arg_sa_set="0"
boot_args=()
# bootstrap.sh's last project argument wins, and an empty one clears the project (ambient
# PROJECT/GCP_PROJECT/GOOGLE_CLOUD_PROJECT included), leaving it to be inferred.
set_boot_project() {
  boot_project="$1" boot_project_src="PROJECT"
  if [ -n "$1" ]; then
    boot_project_arg="1" boot_project_cleared="0"
  else
    boot_project_arg="0" boot_project_cleared="1"
  fi
}
while [ $# -gt 0 ]; do
  case "$1" in
    ENV=*) boot_env="${1#ENV=}" ;;
    PROJECT=*|GCP_PROJECT=*) set_boot_project "${1#*=}" ;;
    BACKEND_HCL=*) boot_hcl_arg="${1#BACKEND_HCL=}" ;;
    --env=*) boot_env="${1#--env=}" ;;
    --project=*) set_boot_project "${1#--project=}" ;;
    IMPERSONATE_SA=*|--impersonate-service-account=*)
      arg_sa="${1#*=}" arg_sa_set="1"; shift; continue ;;
    --impersonate-service-account)
      arg_sa="${2:-}" arg_sa_set="1"; shift; [ $# -eq 0 ] || shift; continue ;;
    --env|--project|--manifest|--env-file)
      case "$1" in
        --env) boot_env="${2:-}" ;;
        --project) set_boot_project "${2:-}" ;;
      esac
      boot_args+=("$1")
      shift
      [ $# -eq 0 ] || { boot_args+=("$1"); shift; }
      continue ;;
  esac
  boot_args+=("$1")
  shift
done
unset -f set_boot_project
[ "$boot_project_cleared" != "1" ] || boot_project_explicit="0"
[ "$boot_project_arg" != "1" ] || boot_project_explicit="1"
# A project ID, or a prefix-scoped <prefix>:<project> (prefix: dot-separated DNS labels), at
# most 63 characters: the subset of bootstrap.sh's ^[a-z0-9][a-z0-9.:-]{2,62}$ whose installer
# SA (hugo-installer@<project>[.<prefix>].iam.gserviceaccount.com) sa_project maps back.
prefix_re='[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*'
project_re="^(${prefix_re}:)?[a-z][a-z0-9-]{4,28}[a-z0-9]\$"
valid_project() { [[ "$1" =~ $project_re ]] && [ "${#1}" -le 63 ]; }
# An explicit project (any form bootstrap.sh reads, GOOGLE_CLOUD_PROJECT included) is never
# replaced by one inferred from outputs or a backend; one bootstrap.sh would reject (or this
# script could not name an SA for) fails here, before anything is read.
if [ "$boot_project_explicit" = "1" ] && ! valid_project "$boot_project"; then
  echo "error: invalid ${boot_project_src} (expected a GCP project ID or <domain>:<project>)" >&2
  exit 2
fi

ambient_sa="0"
if [ "$no_impersonate" != "1" ] && [ -z "$impersonate_sa" ]; then
  if [ "$arg_sa_set" = "1" ]; then
    impersonate_sa="$arg_sa"
  elif [ "${NO_IMPERSONATE:-${DEPLOY_NO_IMPERSONATE:-0}}" = "1" ]; then
    no_impersonate="1"
  else
    impersonate_sa="${IMPERSONATE_SA:-${HUGO_IMPERSONATE_SA:-}}"
    ambient_sa="1"
  fi
fi
unset arg_sa arg_sa_set
if is_none "$impersonate_sa"; then
  no_impersonate="1"
fi
[ "$no_impersonate" != "1" ] || impersonate_sa=""

state_bucket_project() {
  if [[ "$1" =~ ^([a-z][a-z0-9-]{4,28}[a-z0-9])-hugo-tfstate$ ]]; then
    printf '%s' "${BASH_REMATCH[1]}"
  fi
}
# The project of an SA: <p> for sa@<p>.iam..., <prefix>:<p> for sa@<p>.<prefix>.iam...
sa_project() {
  local re="^[^@]+@([a-z][a-z0-9-]{4,28}[a-z0-9])(\\.(${prefix_re}))?\\.iam\\.gserviceaccount\\.com\$" p
  [[ "$1" =~ $re ]] || return 0
  p="${BASH_REMATCH[3]:+${BASH_REMATCH[3]}:}${BASH_REMATCH[1]}"
  ! valid_project "$p" || printf '%s' "$p"
}
installer_sa() {
  local p="$1"
  [[ "$p" != *:* ]] || p="${p#*:}.${p%%:*}"
  printf 'hugo-installer@%s.iam.gserviceaccount.com' "$p"
}
hcl_field() {
  sed -n "s/^[[:space:]]*$2[[:space:]]*=[[:space:]]*\"\\([^\"]*\\)\"[[:space:]]*\$/\\1/p" "$1" | head -n 1
}

tf_dir_hcl=""
[ -z "$tf_dir" ] || [ ! -r "${tf_dir}/backend.hcl" ] || tf_dir_hcl="${tf_dir}/backend.hcl"
cache_present="0" cache_unreadable="0" cached_bucket="" cached_sa=""
if [ -n "$tf_dir" ] && [ -r "${tf_dir}/.terraform/terraform.tfstate" ]; then
  cache_present="1"
  if cached_backend="$(python3 - "${tf_dir}/.terraform/terraform.tfstate" <<'PY' 2>/dev/null
import json, sys
cfg = (json.load(open(sys.argv[1], encoding="utf-8")).get("backend") or {}).get("config") or {}
for key in ("bucket", "impersonate_service_account"):
    print(str(cfg.get(key) or "").strip())
PY
)"; then
    { IFS= read -r cached_bucket || true; IFS= read -r cached_sa || true; } <<<"$cached_backend"
  else
    cache_unreadable="1"
  fi
fi
# The backend file bootstrap.sh reads: BACKEND_HCL, else a --tf-dir outside
# deploy/terraform/envs/<env> hands it its backend.hcl (never with --tf-outputs, whose run does
# not use --tf-dir), else deploy/terraform/envs/<env>/backend.hcl.
default_hcl="${REPO_ROOT}/deploy/terraform/envs/${boot_env}/backend.hcl"
tf_dir_is_default="0"
if [ -d "$tf_dir" ] && [ -n "$boot_env" ] \
  && [ "$(cd "$tf_dir" && pwd -P)" = "$(cd "${REPO_ROOT}/deploy/terraform/envs/${boot_env}" 2>/dev/null && pwd -P || true)" ]; then
  tf_dir_is_default="1"
fi
tf_dir_hands_hcl="0"
[ -z "$tf_dir_hcl" ] || [ "$tf_dir_is_default" = "1" ] || [ -n "$tf_outputs" ] || tf_dir_hands_hcl="1"
boot_hcl="${boot_hcl_arg:-${BACKEND_HCL:-}}"
if [ -z "$boot_hcl" ]; then
  if [ "$tf_dir_hands_hcl" = "1" ]; then
    boot_hcl="$tf_dir_hcl"
  elif [ -n "$boot_env" ]; then
    boot_hcl="$default_hcl"
  fi
fi
[ -z "$boot_hcl" ] || [ -r "$boot_hcl" ] || boot_hcl=""

# Without an explicit project, every source that this run reads (the --tf-outputs project_id, or
# the env dir's backend.hcl and cached backend, plus the backend file bootstrap.sh reads) must
# name the same project, so credentials of one project never write secrets into another.
if [ -z "$boot_project" ]; then
  project_sources=()
  # The project a backend (bucket $1, impersonation SA $2, file $3) names: the p of a
  # <p>-hugo-tfstate bucket and of its SA, which must agree. A custom bucket names none.
  add_backend_source() {
    local bp sp
    bp="$(state_bucket_project "$1")" sp="$(sa_project "$2")"
    if [ -n "$bp" ] && [ -n "$sp" ] && [ "$bp" != "$sp" ]; then
      echo "error: no PROJECT given and $3 names two projects: bucket ${bp}, service account ${sp}; pass PROJECT=<id>" >&2
      exit 2
    fi
    [ -z "${bp:-$sp}" ] || project_sources+=("${bp:-$sp}|$3")
  }
  if [ -n "$tf_outputs" ]; then
    p="$(python3 - "$tf_outputs" <<'PY' 2>/dev/null || true
import json, re, sys
entry = json.load(open(sys.argv[1], encoding="utf-8")).get("project_id")
val = entry.get("value") if isinstance(entry, dict) else entry
print(val if isinstance(val, str) and len(val) <= 63 and re.fullmatch(r"(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*:)?[a-z][a-z0-9-]{4,28}[a-z0-9]", val) else "")
PY
)"
    [ -z "$p" ] || project_sources+=("${p}|project_id of ${tf_outputs}")
  else
    if [ -n "$tf_dir_hcl" ]; then
      add_backend_source "$(hcl_field "$tf_dir_hcl" bucket)" "$(hcl_field "$tf_dir_hcl" impersonate_service_account)" "$tf_dir_hcl"
    fi
    add_backend_source "$cached_bucket" "$cached_sa" "${tf_dir}/.terraform/terraform.tfstate"
  fi
  if [ -n "$boot_hcl" ] && { [ -n "$tf_outputs" ] || [ "$boot_hcl" != "$tf_dir_hcl" ]; }; then
    add_backend_source "$(hcl_field "$boot_hcl" bucket)" "$(hcl_field "$boot_hcl" impersonate_service_account)" "$boot_hcl"
  fi
  for src in ${project_sources[@]+"${project_sources[@]}"}; do
    p="${src%%|*}"
    if [ -n "$boot_project" ] && [ "$p" != "$boot_project" ]; then
      echo "error: no PROJECT given and the sources disagree: ${boot_project} from ${boot_src}, ${p} from ${src#*|}; pass PROJECT=<id>" >&2
      exit 2
    fi
    boot_project="$p" boot_src="${src#*|}"
  done
  [ -z "$boot_project" ] || echo "data-secrets: project ${boot_project} from ${boot_src}" >&2
  unset project_sources src p
  unset -f add_backend_source
fi

# The other project a backend (bucket $1, impersonation SA $2) belongs to, if any: the x of a
# <x>-hugo-tfstate bucket or of an SA in x.
foreign_backend_owner() {
  local owner
  [ -n "$boot_project" ] || return 0
  for owner in "$(state_bucket_project "$1")" "$(sa_project "$2")"; do
    if [ -n "$owner" ] && [ "$owner" != "$boot_project" ]; then
      printf '%s' "$owner"
      return 0
    fi
  done
}

if [ "$ambient_sa" = "1" ] && [ -n "$impersonate_sa" ] && [ -n "$boot_project" ] \
  && [ "$(sa_project "$impersonate_sa")" != "$boot_project" ]; then
  echo "data-secrets: ignoring ambient IMPERSONATE_SA from another project than ${boot_project}" >&2
  impersonate_sa=""
fi

# --tf-dir's backend.hcl and cached backend matter only to a terraform run; --tf-outputs has none.
hcl_foreign="0" hcl_sa=""
if [ -z "$tf_outputs" ] && [ -n "$tf_dir_hcl" ]; then
  hcl_bucket="$(hcl_field "$tf_dir_hcl" bucket)"
  hcl_sa="$(hcl_field "$tf_dir_hcl" impersonate_service_account)"
  owner="$(foreign_backend_owner "$hcl_bucket" "$hcl_sa")"
  if [ -n "$owner" ]; then
    echo "data-secrets: ignoring ${tf_dir_hcl}: it belongs to project ${owner}, not ${boot_project}" >&2
    hcl_foreign="1" hcl_sa=""
  fi
fi
cache_foreign="0"
if [ -z "$tf_outputs" ] && [ "$cache_present" = "1" ]; then
  owner="$(foreign_backend_owner "$cached_bucket" "$cached_sa")"
  if [ -n "$owner" ]; then
    echo "data-secrets: ignoring ${tf_dir} cached Terraform backend: it belongs to project ${owner}, not ${boot_project}" >&2
    cache_foreign="1" cached_sa=""
  fi
fi
# The SA bootstrap.sh would take from its backend file; one of another project must not reach it.
boot_hcl_sa="" boot_hcl_foreign="0"
if [ -n "$boot_hcl" ]; then
  if [ -z "$tf_outputs" ] && [ "$boot_hcl" = "$tf_dir_hcl" ]; then
    boot_hcl_sa="$hcl_sa" boot_hcl_foreign="$hcl_foreign"
  else
    boot_hcl_sa="$(hcl_field "$boot_hcl" impersonate_service_account)"
    if [ -n "$(foreign_backend_owner "$(hcl_field "$boot_hcl" bucket)" "$boot_hcl_sa")" ]; then
      boot_hcl_foreign="1" boot_hcl_sa=""
    fi
  fi
fi

foreign_backends="${boot_hcl_foreign}${hcl_foreign}${cache_foreign}"
if [ "$no_impersonate" != "1" ] && [ -z "$impersonate_sa" ] && [ -n "$boot_project" ] \
  && [[ "$foreign_backends" == *1* ]]; then
  impersonate_sa="$(installer_sa "$boot_project")"
fi
# No self-impersonation (GCP FAILED_PRECONDITION): every SA terraform or bootstrap.sh would
# impersonate is checked, the chosen one, else the cached backend's and backend.hcl's (which a
# fresh init uses) and the one bootstrap.sh would read from its backend file.
if [ "$no_impersonate" != "1" ]; then
  wif_targets=("$impersonate_sa")
  if [ -z "$impersonate_sa" ]; then
    wif_targets=("$boot_hcl_sa")
    [ -n "$tf_outputs" ] || wif_targets+=("$hcl_sa" "$cached_sa")
  fi
  for target in "${wif_targets[@]}"; do
    [ -n "$target" ] || continue
    if [ "$(IMPERSONATE_SA="" NO_IMPERSONATE=0 DEPLOY_NO_IMPERSONATE=0 GCLOUD_BIN="${GCLOUD_BIN:-gcloud}" \
      bash "${SCRIPT_DIR}/impersonation.sh" --target-sa "$target")" = "1" ]; then
      echo "data-secrets: the active credentials already are the service account to impersonate; not impersonating" >&2
      no_impersonate="1" impersonate_sa=""
      break
    fi
  done
  unset wif_targets target
fi

work=""
trap '[ -z "$work" ] || rm -rf "$work"' EXIT

redact() {
  python3 "${SCRIPT_DIR}/redact.py"
}

# The mirror of the env dir, three levels below $work so its ../../modules link stays inside.
mirror_run_dir() {
  printf '%s' "${work}/tf/envs/${tf_dir##*/}"
}

# Symlink every entry of env dir $1 into $2 except .terraform and backend.hcl. Env configs
# load ../../modules/... relative to the dir, so the mirror gets a sibling modules link too.
mirror_env_dir() {
  local src dst e modules
  src="$(cd "$1" && pwd)"
  dst="$2"
  mkdir -p "$dst"
  for e in "$src"/* "$src"/.[!.]* "$src"/..?*; do
    [ -e "$e" ] || [ -L "$e" ] || continue
    case "${e##*/}" in .terraform|backend.hcl) continue ;; esac
    ln -s "$e" "$dst/${e##*/}"
  done
  modules="$(cd "$src/../.." 2>/dev/null && pwd)/modules"
  [ -d "$modules" ] || modules="${REPO_ROOT}/deploy/terraform/modules"
  [ -e "$dst/../../modules" ] || ln -s "$modules" "$dst/../../modules"
}

tf_env() {
  if [ -n "$impersonate_sa" ]; then
    env "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=${impersonate_sa}" "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT=${impersonate_sa}" "$@"
  else
    env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT "$@"
  fi
}

# A mirror of $tf_dir initialized against PROJECT's own state bucket, for an env dir whose
# backend belongs to another project. Without an env name it reads nothing.
init_project_mirror() {
  local env_key="${boot_env:-}" run_dir
  run_dir="$(mirror_run_dir)"
  if [ -z "$env_key" ]; then
    echo "data-secrets: no ENV to locate ${boot_project}-hugo-tfstate; not reading Terraform outputs" >&2
    return 0
  fi
  if [[ "$boot_project" == *:* ]]; then
    echo "data-secrets: domain-scoped ${boot_project} has no <project>-hugo-tfstate bucket; not reading Terraform outputs" >&2
    return 0
  fi
  local -a init_args=(init -input=false -reconfigure "-backend-config=bucket=${boot_project}-hugo-tfstate"
    "-backend-config=prefix=hugo/${env_key}")
  [ -z "$impersonate_sa" ] || init_args+=("-backend-config=impersonate_service_account=${impersonate_sa}")
  mirror_env_dir "$tf_dir" "$run_dir"
  echo "data-secrets: initializing ${boot_project}-hugo-tfstate (hugo/${env_key}) in a temporary mirror" >&2
  if ! tf_env "$tf_bin" -chdir="$run_dir" "${init_args[@]}" >/dev/null 2>"${work}/tf-init.err"; then
    echo "error: failed to initialize the Terraform backend ${boot_project}-hugo-tfstate:" >&2
    redact <"${work}/tf-init.err" >&2
    return 1
  fi
  printf '%s' "$run_dir"
}

# The env dir terraform reads: $tf_dir itself, or a mirror under $work whose cached backend
# (or fresh init) uses this run's identity. Empty when the dir has neither a cached backend nor
# a backend.hcl. Runs in a command substitution, so it prints only the directory on stdout.
prepare_tf_run_dir() {
  local cached="${tf_dir}/.terraform/terraform.tfstate" run_dir e
  run_dir="$(mirror_run_dir)"
  if [ "$cache_foreign" = "1" ]; then
    init_project_mirror
    return
  fi
  if [ "$cache_present" = "1" ]; then
    if [ "$cache_unreadable" = "1" ]; then
      echo "data-secrets: unreadable cached backend ${cached}" >&2
      return 1
    fi
    if { [ "$no_impersonate" != "1" ] && [ -z "$impersonate_sa" ]; } || [ "$cached_sa" = "$impersonate_sa" ]; then
      printf '%s' "$tf_dir"
      return 0
    fi
    mirror_env_dir "$tf_dir" "$run_dir"
    [ ! -e "${tf_dir}/backend.hcl" ] || ln -s "${tf_dir}/backend.hcl" "$run_dir/backend.hcl"
    mkdir -p "$run_dir/.terraform"
    for e in "${tf_dir}/.terraform"/* "${tf_dir}/.terraform"/.[!.]*; do
      [ -e "$e" ] || [ -L "$e" ] || continue
      [ "${e##*/}" = "terraform.tfstate" ] || ln -s "$e" "$run_dir/.terraform/${e##*/}"
    done
    python3 - "$cached" "$run_dir/.terraform/terraform.tfstate" "$impersonate_sa" <<'PY'
import json, sys
src, dst, sa = sys.argv[1:4]
doc = json.load(open(src, encoding="utf-8"))
cfg = doc.setdefault("backend", {}).setdefault("config", {})
if sa:
    cfg["impersonate_service_account"] = sa
else:
    cfg.pop("impersonate_service_account", None)
json.dump(doc, open(dst, "w", encoding="utf-8"))
PY
    printf '%s' "$run_dir"
    return 0
  fi
  if [ "$hcl_foreign" = "1" ]; then
    init_project_mirror
    return
  fi
  if [ ! -r "${tf_dir}/backend.hcl" ]; then
    echo "data-secrets: ${tf_dir} has no initialized backend and no backend.hcl; not reading Terraform outputs" >&2
    return 0
  fi
  local -a init_args=(init -input=false -reconfigure -backend-config=backend.hcl)
  mirror_env_dir "$tf_dir" "$run_dir"
  if [ "$no_impersonate" = "1" ]; then
    grep -v '^[[:space:]]*impersonate_service_account[[:space:]]*=' "${tf_dir}/backend.hcl" >"$run_dir/backend.hcl" || true
  else
    ln -s "${tf_dir}/backend.hcl" "$run_dir/backend.hcl"
    [ -z "$impersonate_sa" ] || init_args+=("-backend-config=impersonate_service_account=${impersonate_sa}")
  fi
  echo "data-secrets: initializing the Terraform backend of ${tf_dir} in a temporary mirror" >&2
  if ! tf_env "$tf_bin" -chdir="$run_dir" "${init_args[@]}" >/dev/null 2>"${work}/tf-init.err"; then
    echo "error: failed to initialize the Terraform backend of ${tf_dir}:" >&2
    redact <"${work}/tf-init.err" >&2
    return 1
  fi
  printf '%s' "$run_dir"
}

need_db="0"
need_redis="0"
[ -n "${DATABASE_URL:-}" ] || need_db="1"
[ -n "${REDIS_URL:-}" ] || need_redis="1"

if [ "$need_db" = "1" ] || [ "$need_redis" = "1" ]; then
  tf_json=""
  if [ -n "$tf_outputs" ]; then
    tf_json="$(cat "$tf_outputs")"
  elif [ -n "$tf_dir" ] && [ -d "$tf_dir" ] && command -v "$tf_bin" >/dev/null 2>&1; then
    work="$(mktemp -d "${TMPDIR:-/tmp}/hugo-data-secrets.XXXXXX")"
    tf_run_dir="$(prepare_tf_run_dir)" || exit 1
    if [ -n "$tf_run_dir" ]; then
      if ! tf_json="$(tf_env "$tf_bin" -chdir="$tf_run_dir" output -json 2>"${work}/tf-output.err")"; then
        echo "error: failed to read Terraform outputs from ${tf_dir} (sensitive output suppressed):" >&2
        redact <"${work}/tf-output.err" >&2
        exit 1
      fi
    fi
  fi

  derived=""
  if [ -n "$tf_json" ]; then
    derived="$(printf '%s' "$tf_json" | python3 -c '
import base64, json, sys
from urllib.parse import quote

need_db, need_redis, project = sys.argv[1] == "1", sys.argv[2] == "1", sys.argv[3]
try:
    doc = json.load(sys.stdin)
except ValueError:
    sys.exit(0)
if not isinstance(doc, dict):
    sys.exit(0)

def val(key):
    entry = doc.get(key)
    if isinstance(entry, dict) and "value" in entry:
        entry = entry["value"]
    if entry is None:
        return ""
    return entry if isinstance(entry, (list, dict)) else str(entry).strip()

owner = val("project_id")
if project and isinstance(owner, str) and owner and owner != project:
    print("FOREIGN_PROJECT=%s" % owner)
    sys.exit(0)

def url_host(host):
    return "[%s]" % host if ":" in host and not host.startswith("[") else host

if need_db:
    host, user, pw, db = val("sql_private_ip"), val("sql_database_user"), val("sql_user_password"), val("sql_database_name")
    if host and user and pw and db:
        print("DATABASE_URL=postgres://%s:%s@%s:5432/%s?sslmode=require"
              % (quote(user, safe=""), quote(pw, safe=""), url_host(host), quote(db, safe="")))
def pem_certs(raw):
    if isinstance(raw, str):
        return [raw.strip()] if "BEGIN CERTIFICATE" in raw else []
    if isinstance(raw, dict):
        return pem_certs(raw.get("cert") or "")
    if isinstance(raw, list):
        return [c for item in raw for c in pem_certs(item)]
    return []

if need_redis:
    host, port, auth = val("redis_host"), val("redis_port"), val("redis_auth_string")
    certs = pem_certs(val("redis_server_ca_certs"))
    if host and port and auth and certs:
        pem = ("\n".join(certs) + "\n").encode("utf-8")
        ca = base64.urlsafe_b64encode(pem).decode("ascii").rstrip("=")
        print("REDIS_URL=rediss://:%s@%s:%s/0?cacert_b64=%s" % (quote(auth, safe=""), url_host(host), port, ca))
' "$need_db" "$need_redis" "$boot_project" 2>/dev/null || true)"
  fi
  unset tf_json

  while IFS= read -r line; do
    case "$line" in
      DATABASE_URL=*)
        export DATABASE_URL="${line#DATABASE_URL=}"
        echo "data-secrets: derived DATABASE_URL from Terraform outputs (Cloud SQL private IP, sslmode=require)"
        ;;
      REDIS_URL=*)
        export REDIS_URL="${line#REDIS_URL=}"
        echo "data-secrets: derived REDIS_URL from Terraform outputs (Memorystore AUTH, rediss with server CA)"
        ;;
      FOREIGN_PROJECT=*)
        echo "data-secrets: ignoring Terraform outputs of project ${line#FOREIGN_PROJECT=}, not ${boot_project}" >&2
        ;;
    esac
  done <<<"$derived"
  unset derived line

  [ -n "${DATABASE_URL:-}" ] || echo "data-secrets: DATABASE_URL not set and not derivable from Terraform outputs (needs sql_private_ip, sql_database_user, sql_user_password and sql_database_name)" >&2
  [ -n "${REDIS_URL:-}" ] || echo "data-secrets: REDIS_URL not set and not derivable from Terraform outputs (needs redis_host, redis_port, redis_auth_string and redis_server_ca_certs)" >&2
fi

# Auto-mint a strong bootstrap admin password in memory when the caller did not
# supply HUGO_BOOTSTRAP_ADMIN_PASSWORD. bootstrap.sh only stores a provided value
# when hugo-bootstrap-admin-password has zero ENABLED versions in GSM, so a fresh
# cloud deployment always gets working login credentials without ever overwriting
# an existing live secret or printing any secret bytes (CR-026).
if [ -z "${HUGO_BOOTSTRAP_ADMIN_PASSWORD:-}" ]; then
  gen_admin_pw="$(python3 -c '
import secrets, string
upper = string.ascii_uppercase
lower = string.ascii_lowercase
digits = string.digits
symbols = "!@#%^&*-_"
alphabet = upper + lower + digits
chars = [
    secrets.choice(upper),
    secrets.choice(lower),
    secrets.choice(digits),
    secrets.choice(symbols),
] + [secrets.choice(alphabet) for _ in range(20)]
secrets.SystemRandom().shuffle(chars)
print("".join(chars), end="")
' 2>/dev/null || true)"
  if [ -n "$gen_admin_pw" ]; then
    export HUGO_BOOTSTRAP_ADMIN_PASSWORD="$gen_admin_pw"
    unset gen_admin_pw
    echo "data-secrets: generated HUGO_BOOTSTRAP_ADMIN_PASSWORD in memory (stored in GSM only if hugo-bootstrap-admin-password has no enabled version)"
  fi
fi

bootstrap_args=(${boot_args[@]+"${boot_args[@]}"})
[ "$boot_project_arg" = "1" ] || [ -z "$boot_project" ] || bootstrap_args+=("PROJECT=${boot_project}")
# bootstrap.sh is always told its identity, so it never falls back to an SA from a backend file.
boot_sa=""
# With --tf-outputs, terraform never reads --tf-dir, so its backend SAs are not this run's.
if [ "$no_impersonate" != "1" ]; then
  if [ -n "$tf_outputs" ]; then
    boot_sa="${impersonate_sa:-$boot_hcl_sa}"
  else
    boot_sa="${impersonate_sa:-${boot_hcl_sa:-${hcl_sa:-$cached_sa}}}"
  fi
fi
if [ "$no_impersonate" = "1" ]; then
  unset GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT HUGO_IMPERSONATE_SA
  export IMPERSONATE_SA=none
  bootstrap_args+=(IMPERSONATE_SA=none)
elif [ -n "$boot_sa" ]; then
  unset HUGO_IMPERSONATE_SA
  export IMPERSONATE_SA="$boot_sa" GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$boot_sa" \
    CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$boot_sa"
  bootstrap_args+=("IMPERSONATE_SA=${boot_sa}")
else
  unset IMPERSONATE_SA HUGO_IMPERSONATE_SA GOOGLE_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT
fi
# bootstrap.sh falls back to deploy/terraform/envs/<env>/backend.hcl when BACKEND_HCL is unset;
# an empty (always readable) /dev/null keeps it from reading another project's backend there.
if [ -z "${BACKEND_HCL:-}${boot_hcl_arg}" ]; then
  if [ "$hcl_foreign" = "1" ] || [ "$boot_hcl_foreign" = "1" ]; then
    bootstrap_args+=("BACKEND_HCL=/dev/null")
  elif [ "$tf_dir_hands_hcl" = "1" ]; then
    bootstrap_args+=("BACKEND_HCL=$(cd "$tf_dir" && pwd -P)/backend.hcl")
  fi
fi
[ -z "$work" ] || rm -rf "$work"
exec bash "$bootstrap" ${bootstrap_args[@]+"${bootstrap_args[@]}"}
