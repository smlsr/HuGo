#!/usr/bin/env bash
# Hermetic verification suite for INF-DEPLOY:
#   - scripts/deploy/resolve.sh (REL resolution by build, short/full hash, 5-part version, latest; exit 2 on unbuilt)
#   - scripts/deploy/deploy.sh (values render + helm lint/kubeconform + helm upgrade + tier-parity + smoke + rollback)
#   - make/cloud/deploy.mk (deploy, rollback, cloud-up, cloud-down)
#   - .github/workflows/deploy.yml (workflow_dispatch-only, zero script injection)
#
# Maps one named test per acceptance criterion (AC1..AC8). Runs offline without
# external network access, live GCP credentials, or a Kubernetes cluster.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$REPO_ROOT"

PASS=0
FAIL=0

SUITE_TMP="$(mktemp -d)"
trap 'rm -rf "$SUITE_TMP"' EXIT
mkdir -p "$SUITE_TMP/bin"
cat >"$SUITE_TMP/bin/gcloud" <<'EOF'
#!/usr/bin/env bash
# Hermetic default: no active account, every other call fails like an unauthenticated SDK.
case "$*" in
  *"config get-value account"*) exit 0 ;;
esac
echo "ERROR: (gcloud) hermetic test stub: $*" >&2
exit 1
EOF
chmod +x "$SUITE_TMP/bin/gcloud"

# helm lint/template and kubeconform are deterministic: identical arguments, input files and
# stdin replay the first run's stdout, stderr and exit code, so every distinct render is still
# validated by the real binaries while the suite skips byte-identical repeats.
mkdir -p "$SUITE_TMP/validate-cache"
cat >"$SUITE_TMP/bin/validate-cache" <<EOF
#!/usr/bin/env bash
set -uo pipefail
real="\$1"
shift
work="\$(mktemp -d "$SUITE_TMP/validate-cache/.run.XXXXXX")"
{
  printf '%s\0' "\$real"
  for a in "\$@"; do
    if [ -f "\$a" ]; then
      printf 'file:'
      sha256sum <"\$a"
    elif [ -d "\$a" ]; then
      printf 'dir:%s\0' "\$a"
      (cd "\$a" && find . -type f -print0 | LC_ALL=C sort -z | xargs -0 sha256sum)
    else
      printf 'arg:%s\0' "\$a"
    fi
    if [ "\$a" = "-" ]; then
      cat >"\$work/stdin"
      printf 'stdin:'
      sha256sum <"\$work/stdin"
    fi
  done
} >"\$work/key"
key="$SUITE_TMP/validate-cache/\$(sha256sum <"\$work/key" | cut -c1-64)"
if [ -f "\$key.rc" ]; then
  cat "\$key.out"
  cat "\$key.err" >&2
  rm -rf "\$work"
  exit "\$(cat "\$key.rc")"
fi
if [ -f "\$work/stdin" ]; then
  "\$real" "\$@" <"\$work/stdin" >"\$work/out" 2>"\$work/err"
else
  "\$real" "\$@" >"\$work/out" 2>"\$work/err"
fi
rc=\$?
cat "\$work/out"
cat "\$work/err" >&2
printf '%s' "\$rc" >"\$work/rc"
mv "\$work/out" "\$key.out" && mv "\$work/err" "\$key.err" && mv "\$work/rc" "\$key.rc"
rm -rf "\$work"
exit "\$rc"
EOF
chmod +x "$SUITE_TMP/bin/validate-cache"
if real_kubeconform="$(command -v kubeconform)"; then
  printf '#!/usr/bin/env bash\nexec "%s" "%s" "$@"\n' "$SUITE_TMP/bin/validate-cache" "$real_kubeconform" >"$SUITE_TMP/bin/kubeconform"
  chmod +x "$SUITE_TMP/bin/kubeconform"
fi
unset real_kubeconform


# Caller identity, cluster and deploy overrides that would leak a real project, SA,
# kubeconfig or repo file into a test.
HERMETIC_UNSET_VARS=(
  PROJECT PROJECT_ID GCP_PROJECT_ID GOOGLE_CLOUD_PROJECT CLOUDSDK_CORE_PROJECT REGION GCP_REGION
  IMPERSONATE_SA NO_IMPERSONATE DEPLOY_NO_IMPERSONATE GOOGLE_IMPERSONATE_SERVICE_ACCOUNT
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE CLOUDSDK_CONFIG
  GOOGLE_APPLICATION_CREDENTIALS GCP_SERVICE_ACCOUNT ACTIONS_ID_TOKEN_REQUEST_URL ACTIONS_ID_TOKEN_REQUEST_TOKEN
  KUBECONFIG CLUSTER KUBE_INTERNAL_IP NAMESPACE SYS_NAMESPACE HELM_RELEASE HELM_BIN KUBECTL_BIN CURL_BIN
  TF_DIR TF_OUTPUTS TF_BIN TERRAFORM_BIN TF_SKIP_INIT TF_AUTO_APPROVE HUGO_TF_OUTPUT_JSON EDGE_TF_OUTPUTS_JSON
  RELEASE_BUCKET GCP_RELEASES_BUCKET RELEASE_INDEX_LOCAL_DIR REL API_URL WEB_URL EXPECTED_VERSION
  HUGO_BASE_URL HUGO_API_URL HUGO_API_BASE_URL HUGO_OTLP_URL EDGE_BASE_DOMAIN EDGE_APP_URL EDGE_API_URL EDGE_OTLP_URL
  DEPLOY_SMOKE_CMD SMOKE_CMD SKIP_SMOKE SKIP_HELM SKIP_KUBE SKIP_READY SKIP_SEED VERTEX_MODELS_FILE BIFROST_CONFIG
  DATABASE_URL REDIS_URL SECRETS_BOOTSTRAP_SCRIPT READY_SCRIPT READY_D_DIR READY_MAKE_BIN CONFIRM_DESTROY_PROD
  MAKEFLAGS MFLAGS MAKEOVERRIDES DRY_RUN ENV HUGO_ENV VERTEX_PROJECT_ID VERTEX_REGION GCP_PROJECT
  HUGO_IMPERSONATE_SA BIFROST_CONFIG_OUT BIFROST_CONFIG_TEMPLATE TF_VAR_project_id TF_VAR_region
  BIFROST_URL BIFROST_VK INFERENCE_BIFROST_URL INFERENCE_BIFROST_VK BIFROST_VERTEX_VK BIFROST_LOCAL_DEV_VK
  VERTEX_ACCESS_TOKEN VERTEX_REGIONS VERTEX_IMPERSONATE_SA VERTEX_USE_IMPERSONATION VERTEX_QUOTA_PROJECT_ID
  GOOGLE_CLOUD_QUOTA_PROJECT EDGE_CERT_STATE EDGE_CERT_NAME OTEL_ALERT_POLICY_JSON HUGO_OTEL_HEALTHZ_URL
  FORCE_MAKE_READY SKIP_MAKE_READY_PROBE CLOUD_READY_INCLUDE_FAKES REV DEPLOY_KUBECTL_WAIT TF_PLAN_FILE
  ENV_CONFIG_FILE POSTGRES_HOST BACKEND_HCL
)

# Each AC runs isolated (own temp dir, outputs and ephemeral ports), so the ACs run
# concurrently and report in order; RESOLVE_TEST_JOBS=1 runs them one at a time.
TEST_NAMES=()
TEST_PIDS=()
run_test() {
  local name="$1" n="${#TEST_NAMES[@]}"
  shift
  TEST_NAMES+=("$name")
  run_case "$@" >"$SUITE_TMP/case.${n}.log" 2>&1 &
  TEST_PIDS+=("$!")
  [ "${RESOLVE_TEST_JOBS:-0}" != "1" ] || report_tests
}

report_tests() {
  local i rc
  for i in "${!TEST_PIDS[@]}"; do
    [ -n "${TEST_PIDS[$i]}" ] || continue
    rc=0
    wait "${TEST_PIDS[$i]}" || rc=$?
    TEST_PIDS[$i]=""
    cat "$SUITE_TMP/case.${i}.log"
    if [ "$rc" -eq 0 ]; then
      printf '[PASS] %s\n' "${TEST_NAMES[$i]}"
      PASS=$((PASS + 1))
    else
      printf '[FAIL] %s (exit %d)\n' "${TEST_NAMES[$i]}" "$rc" >&2
      FAIL=$((FAIL + 1))
    fi
  done
}

run_case() {
  (
    set -euo pipefail
    unset "${HERMETIC_UNSET_VARS[@]}"
    # Unset, gcloud and kubectl fall back to the host's ~/.config/gcloud and ~/.kube/config.
    local test_tmp
    test_tmp="$(mktemp -d "$SUITE_TMP/test.XXXXXX")"
    mkdir -p "$test_tmp/gcloud"
    export CLOUDSDK_CONFIG="$test_tmp/gcloud"
    export KUBECONFIG="$test_tmp/kubeconfig"
    export GCLOUD_BIN="$SUITE_TMP/bin/gcloud"
    export PATH="$SUITE_TMP/bin:$PATH"
    # Per-test outputs: a test that writes one never leaks it into the next or the repo.
    mkdir -p "$test_tmp/tf-envs"
    export TF_ENVS_DIR="$test_tmp/tf-envs"
    export VERTEX_MODELS_OUT="$test_tmp/no-vertex-models.json"
    export BIFROST_RENDERED_CONFIG="$test_tmp/no-bifrost-config.rendered.json"
    export BIFROST_CONFIG_OUT="$test_tmp/bifrost-config.rendered.json"
    export ENV_CONFIG_FILE="$test_tmp/no-env-config.yaml"
    isolate_host_tools "$test_tmp" --no-cache
    "$@"
    assert_no_host_tools "$test_tmp"
  )
}

# For tests that deploy without a TF_DIR of their own, even when run outside run_test: the
# repo's gitignored deploy/terraform/envs/<env>/{backend.hcl,.terraform} and
# deploy/bifrost/config.rendered.json, and the host's terraform and gcloud, are never used.
# Any terraform call, and any gcloud call but the account lookup, lands in host-tools.log;
# the env dir carries a cached backend, as a real one would after `terraform init`, unless
# --no-cache (run_test, for every test) leaves the env dirs empty.
isolate_host_tools() {
  local dir="$1" tool
  mkdir -p "$dir/tf-envs" "$dir/host-bin"
  if [ "${2:-}" != "--no-cache" ]; then
    mkdir -p "$dir/tf-envs/dev/.terraform"
    printf '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate","prefix":"hugo/dev"}}}\n' \
      >"$dir/tf-envs/dev/.terraform/terraform.tfstate"
  fi
  unset TF_DIR TERRAFORM_BIN BIFROST_CONFIG VERTEX_MODELS_FILE
  export TF_ENVS_DIR="$dir/tf-envs"
  export VERTEX_MODELS_OUT="$dir/no-vertex-models.json"
  export BIFROST_RENDERED_CONFIG="$dir/no-bifrost-config.rendered.json"
  export BIFROST_CONFIG_OUT="$dir/bifrost-config.rendered.json"
  for tool in terraform gcloud; do
    cat >"$dir/host-bin/$tool" <<EOF
#!/usr/bin/env bash
case "\$*" in *"config get-value account"*) [ "$tool" = gcloud ] && exit 0 ;; esac
printf '%s %s\n' "$tool" "\$*" >>"$dir/host-tools.log"
exit 1
EOF
    chmod +x "$dir/host-bin/$tool"
  done
  export TF_BIN="$dir/host-bin/terraform" GCLOUD_BIN="$dir/host-bin/gcloud" PATH="$dir/host-bin:$PATH"
}

assert_no_host_tools() {
  [ ! -s "$1/host-tools.log" ] || { echo "host terraform/gcloud invoked: $(cat "$1/host-tools.log")" >&2; return 1; }
}

# Build a deterministic INF-IMAGES release.json fixture for testing.
write_release_json() {
  local out_path="$1"
  local build_num="$2"
  local commit_hex="$3"
  local digest_char="$4"
  local short_hash="${commit_hex:0:9}"
  local version="0.1.0.${build_num}.${short_hash}"
  local d64
  d64="$(python3 -c "print('${digest_char}' * 64)")"

  cat >"$out_path" <<EOF
{
  "version": "${version}",
  "build": ${build_num},
  "commit": "${commit_hex}",
  "createdAt": "2026-12-11T00:00:00Z",
  "registry": "us-central1-docker.pkg.dev/hugo-test-proj/hugo",
  "images": {
    "hugo-cloud": "us-central1-docker.pkg.dev/hugo-test-proj/hugo/hugo-cloud@sha256:${d64}",
    "hugod": "us-central1-docker.pkg.dev/hugo-test-proj/hugo/hugod@sha256:${d64}",
    "hugo-boxd": "us-central1-docker.pkg.dev/hugo-test-proj/hugo/hugo-boxd@sha256:${d64}",
    "hugo-fakes": "us-central1-docker.pkg.dev/hugo-test-proj/hugo/hugo-fakes@sha256:${d64}",
    "hugo-healthshim": "us-central1-docker.pkg.dev/hugo-test-proj/hugo/hugo-healthshim@sha256:${d64}",
    "web": "us-central1-docker.pkg.dev/hugo-test-proj/hugo/web@sha256:${d64}"
  }
}
EOF
}

# Write a deterministic Terraform outputs JSON fixture matching deploy/terraform/envs/dev/outputs.tf.
write_tf_outputs_json() {
  local out_path="$1"
  local env_name="${2:-dev}"
  cat >"$out_path" <<EOF
{
  "project_id": { "sensitive": false, "value": "hugo-test-proj" },
  "region": { "sensitive": false, "value": "us-central1" },
  "artifact_registry_repository_url": { "sensitive": false, "value": "us-central1-docker.pkg.dev/hugo-test-proj/hugo" },
  "kms_key_data_id": { "sensitive": false, "value": "projects/hugo-test-proj/locations/us-central1/keyRings/hugo-${env_name}/cryptoKeys/data" },
  "kms_key_tokens_id": { "sensitive": false, "value": "projects/hugo-test-proj/locations/us-central1/keyRings/hugo-${env_name}/cryptoKeys/tokens" },
  "sql_connection_name": { "sensitive": false, "value": "hugo-test-proj:us-central1:hugo-${env_name}-pg" },
  "sql_private_ip": { "sensitive": false, "value": "10.10.0.5" },
  "sql_database_name": { "sensitive": false, "value": "hugo" },
  "sql_database_user": { "sensitive": false, "value": "hugo" },
  "redis_host": { "sensitive": false, "value": "10.10.0.8" },
  "redis_port": { "sensitive": false, "value": 6379 },
  "blobs_bucket_name": { "sensitive": false, "value": "hugo-test-proj-${env_name}-hugo-blobs" },
  "releases_bucket_name": { "sensitive": false, "value": "hugo-test-proj-${env_name}-hugo-releases" },
  "plugins_bucket_name": { "sensitive": false, "value": "hugo-test-proj-${env_name}-hugo-plugins" },
  "secret_ids": { "sensitive": false, "value": { "BIFROST_DB_PASSWORD": "hugo-${env_name}-bifrost-db-password" } },
  "secret_names": { "sensitive": false, "value": { "BIFROST_DB_PASSWORD": "projects/hugo-test-proj/secrets/hugo-${env_name}-bifrost-db-password" } },
  "gke_cluster_name": { "sensitive": false, "value": "hugo-${env_name}-gke" },
  "gke_cluster_location": { "sensitive": false, "value": "us-central1" },
  "gke_workload_identity_pool": { "sensitive": false, "value": "hugo-test-proj.svc.id.goog" },
  "workload_identities": {
    "sensitive": false,
    "value": {
      "api": { "namespace": "hugo", "ksa_name": "hugo-cloud-api", "gsa_email": "hugo-${env_name}-api@hugo-test-proj.iam.gserviceaccount.com" },
      "hub": { "namespace": "hugo", "ksa_name": "hugo-cloud-hub", "gsa_email": "hugo-${env_name}-hub@hugo-test-proj.iam.gserviceaccount.com" },
      "scheduler": { "namespace": "hugo", "ksa_name": "hugo-cloud-scheduler", "gsa_email": "hugo-${env_name}-scheduler@hugo-test-proj.iam.gserviceaccount.com" },
      "worker": { "namespace": "hugo", "ksa_name": "hugo-cloud-worker", "gsa_email": "hugo-${env_name}-worker@hugo-test-proj.iam.gserviceaccount.com" },
      "bifrost": { "namespace": "hugo", "ksa_name": "hugo-bifrost", "gsa_email": "hugo-${env_name}-bifrost@hugo-test-proj.iam.gserviceaccount.com" },
      "otel": { "namespace": "hugo-system", "ksa_name": "hugo-otel-collector", "gsa_email": "hugo-${env_name}-otel@hugo-test-proj.iam.gserviceaccount.com" }
    }
  },
  "edge_static_ip_name": { "sensitive": false, "value": "hugo-${env_name}-edge-ip" },
  "edge_certificate_map_name": { "sensitive": false, "value": "hugo-${env_name}-cert-map" },
  "edge_domain": { "sensitive": false, "value": "${env_name}.hugo.example.test" },
  "edge_hosts": {
    "sensitive": false,
    "value": {
      "app": "app.${env_name}.hugo.example.test",
      "api": "api.${env_name}.hugo.example.test",
      "otlp": "otlp.${env_name}.hugo.example.test"
    }
  },
  "edge_gateway_class_name": { "sensitive": false, "value": "gke-l7-global-external-managed" }
}
EOF
}

# Create a hermetic mock `helm` binary that delegates `lint` and `template` to the
# real Helm binary (validating deploy/helm/hugo + values.schema.json + kubeconform!)
# while maintaining stateful cluster revisions in $MOCK_HELM_STATE_DIR.
create_mock_helm() {
  local bin_path="$1"
  local real_helm
  real_helm="$(command -v helm)"
  cat >"$bin_path" <<EOF
#!/usr/bin/env bash
set -euo pipefail
REAL_HELM="${real_helm}"
STATE_DIR="\${MOCK_HELM_STATE_DIR:?MOCK_HELM_STATE_DIR not set}"
mkdir -p "\$STATE_DIR"
LOG_FILE="\$STATE_DIR/helm.log"

printf '%s\n' "\$*" >>"\$LOG_FILE"
# Leading global flags come before the subcommand, like real helm.
while [ \$# -gt 0 ]; do
  case "\$1" in
    -n|--namespace|--kube-context|--kubeconfig) shift 2 ;;
    --namespace=*|--kube-context=*|--kubeconfig=*|--debug) shift ;;
    -*) echo "mock helm: unsupported global flag \$1" >&2; exit 1 ;;
    *) break ;;
  esac
done
subcmd="\${1:-}"
json_out() {
  local prev=""
  for a in "\$@"; do
    case "\$prev:\$a" in
      -o:json|--output:json|*:--output=json|*:-ojson) return 0 ;;
    esac
    prev="\$a"
  done
  return 1
}

case "\$subcmd" in
  lint|template)
    exec "${SUITE_TMP}/bin/validate-cache" "\$REAL_HELM" "\$@"
    ;;
  history)
    json_out "\$@" || { echo "mock helm: history requires -o json" >&2; exit 1; }
    if [ -n "\${MOCK_HELM_HISTORY_ERR:-}" ]; then
      printf '%s\n' "\${MOCK_HELM_HISTORY_ERR}" >&2
      exit 1
    fi
    if [ ! -f "\$STATE_DIR/history.json" ]; then
      echo "Error: release: not found" >&2
      exit 1
    fi
    cat "\$STATE_DIR/history.json"
    ;;
  upgrade)
    shift
    desc=""
    values_file=""
    bifrost_cfg_file=""
    is_dry_run=0
    args=("\$@")
    i=0
    while [ "\$i" -lt "\${#args[@]}" ]; do
      case "\${args[\$i]}" in
        --description)
          desc="\${args[\$((i+1))]}"
          i=\$((i+2))
          ;;
        -f|--values)
          values_file="\${args[\$((i+1))]}"
          i=\$((i+2))
          ;;
        --set-file)
          sf="\${args[\$((i+1))]}"
          if [[ "\$sf" == workloads.bifrost.configJson=* ]]; then
            bifrost_cfg_file="\${sf#workloads.bifrost.configJson=}"
          fi
          i=\$((i+2))
          ;;
        --dry-run)
          is_dry_run=1
          i=\$((i+1))
          ;;
        *)
          i=\$((i+1))
          ;;
      esac
    done
    if [ "\$is_dry_run" -eq 1 ]; then
      if [ -n "\$values_file" ] && [ -f "\$values_file" ]; then cp "\$values_file" "\$STATE_DIR/values-dry-run.yaml"; fi
      echo "Release \"hugo\" dry-run succeeded."
      exit 0
    fi
    if [ "\${MOCK_HELM_FAIL_UPGRADE:-0}" = "1" ]; then
      echo "Error: UPGRADE FAILED: simulated helm failure" >&2
      exit 1
    fi
    if [ -e "\$STATE_DIR/upgrade_busy" ]; then
      echo "Error: UPGRADE FAILED: another operation (install/upgrade/rollback) is in progress" >&2
      exit 1
    fi
    python3 - "\$STATE_DIR" "\$desc" "\$values_file" "\$bifrost_cfg_file" <<'PY'
import json, os, re, sys
state_dir, desc, values_file, bifrost_cfg_file = sys.argv[1:5]
hist_path = os.path.join(state_dir, "history.json")
rows = json.load(open(hist_path, encoding="utf-8")) if os.path.exists(hist_path) else []
if rows and not any(r.get("status") in ("deployed", "superseded") for r in rows):
    sys.stderr.write('Error: UPGRADE FAILED: "hugo" has no deployed releases\n')
    sys.exit(1)
for r in rows:
    if r.get("status") == "deployed":
        r["status"] = "superseded"
next_rev = (max((int(r["revision"]) for r in rows), default=0)) + 1
ver = ""
m = re.search(r"([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})", desc)
if m:
    ver = m.group(1)
elif values_file and os.path.isfile(values_file):
    txt = open(values_file, encoding="utf-8").read()
    m2 = re.search(r'releaseVersion:\s*"?([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})"?', txt)
    if m2:
        ver = m2.group(1)
rows.append({
    "revision": next_rev,
    "status": "deployed",
    "chart": "hugo-0.1.0",
    "app_version": "0.1.0",
    "description": desc or "Upgrade complete",
})
with open(hist_path, "w", encoding="utf-8") as fh:
    json.dump(rows, fh, indent=2)
with open(os.path.join(state_dir, "current_version"), "w", encoding="utf-8") as fh:
    fh.write(ver + "\n")
if values_file and os.path.isfile(values_file):
    with open(values_file, encoding="utf-8") as src, open(os.path.join(state_dir, f"values-rev-{next_rev}.yaml"), "w", encoding="utf-8") as dst:
        dst.write(src.read())
bf_dst = os.path.join(state_dir, f"bifrost-rev-{next_rev}.json")
if bifrost_cfg_file and os.path.isfile(bifrost_cfg_file):
    with open(bifrost_cfg_file, encoding="utf-8") as src, open(bf_dst, "w", encoding="utf-8") as dst:
        dst.write(src.read())
elif os.path.exists(bf_dst):
    os.remove(bf_dst)
PY
    echo "Release \"hugo\" has been upgraded. Happy Helming!"
    ;;
  rollback)
    shift
    target_rev="\${2:-}"
    python3 - "\$STATE_DIR" "\$target_rev" <<'PY'
import json, os, re, sys
state_dir, target_rev_str = sys.argv[1:3]
hist_path = os.path.join(state_dir, "history.json")
rows = json.load(open(hist_path, encoding="utf-8"))
target_rev = int(target_rev_str)
target_row = next((r for r in rows if int(r["revision"]) == target_rev), None)
if target_row is None:
    sys.stderr.write(f"Error: revision {target_rev} not found\n")
    sys.exit(1)
for r in rows:
    if r.get("status") == "deployed":
        r["status"] = "superseded"
next_rev = max(int(r["revision"]) for r in rows) + 1
# Real helm re-applies the target's stored values and chart: the new revision only says
# "Rollback to <n>" and carries the chart appVersion, never the release version.
ver = ""
rev_file = os.path.join(state_dir, f"rev-{target_rev}.version")
if os.path.exists(rev_file):
    ver = open(rev_file, encoding="utf-8").read().strip()
vals_src = os.path.join(state_dir, f"values-rev-{target_rev}.yaml")
if not ver and os.path.isfile(vals_src):
    m = re.search(r'releaseVersion:\s*"?([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})"?', open(vals_src, encoding="utf-8").read())
    ver = m.group(1) if m else ""
if not ver:
    m = re.search(r"([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})", str(target_row.get("description", "")))
    ver = m.group(1) if m else ""
rows.append({
    "revision": next_rev,
    "status": "deployed",
    "chart": target_row.get("chart", "hugo-0.1.0"),
    "app_version": target_row.get("app_version") or "0.1.0",
    "description": f"Rollback to {target_rev}",
})
with open(hist_path, "w", encoding="utf-8") as fh:
    json.dump(rows, fh, indent=2)
with open(os.path.join(state_dir, "current_version"), "w", encoding="utf-8") as fh:
    fh.write(ver + "\n")
for prefix, suffix in (("values-rev-", ".yaml"), ("bifrost-rev-", ".json"), ("rev-", ".version")):
    src = os.path.join(state_dir, f"{prefix}{target_rev}{suffix}")
    if os.path.isfile(src):
        with open(src, encoding="utf-8") as fh_src, open(os.path.join(state_dir, f"{prefix}{next_rev}{suffix}"), "w", encoding="utf-8") as fh_dst:
            fh_dst.write(fh_src.read())
PY
    echo "Rollback was a success! Happy Helming!"
    ;;
  get)
    shift
    if [ "\${1:-}" = "values" ]; then
      json_out "\$@" || { echo "mock helm: get values requires -o json" >&2; exit 1; }
      [ -f "\$STATE_DIR/history.json" ] || { echo "Error: release: not found" >&2; exit 1; }
      rev=""
      args=("\$@")
      i=0
      while [ "\$i" -lt "\${#args[@]}" ]; do
        if [ "\${args[\$i]}" = "--revision" ]; then
          rev="\${args[\$((i+1))]}"
          i=\$((i+2))
        else
          i=\$((i+1))
        fi
      done
      python3 - "\$STATE_DIR" "\$rev" <<'PY'
import json, os, re, sys
state_dir, rev = sys.argv[1:3]
ver = ""
hp = os.path.join(state_dir, "history.json")
if not rev and os.path.exists(hp):
    deployed = [r for r in json.load(open(hp, encoding="utf-8")) if r.get("status") == "deployed"]
    if deployed:
        rev = str(max(int(r["revision"]) for r in deployed))
vals_path = os.path.join(state_dir, f"values-rev-{rev}.yaml") if rev else ""
if vals_path and os.path.isfile(vals_path):
    m = re.search(r'releaseVersion:\s*"?([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})"?', open(vals_path, encoding="utf-8").read())
    ver = m.group(1) if m else ""
if rev and not ver:
    # Revision-specific: rev-<n>.version, else the matching history row; never current_version.
    rp = os.path.join(state_dir, f"rev-{rev}.version")
    if os.path.exists(rp):
        ver = open(rp, encoding="utf-8").read().strip()
    elif os.path.exists(hp):
        for row in json.load(open(hp, encoding="utf-8")):
            if str(row.get("revision")) != rev:
                continue
            m = re.search(r"([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9})", str(row.get("description", "")))
            app_ver = str(row.get("app_version") or "")
            if m:
                ver = m.group(1)
            elif re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}", app_ver):
                ver = app_ver
elif not rev:
    vp = os.path.join(state_dir, "current_version")
    if os.path.exists(vp):
        ver = open(vp, encoding="utf-8").read().strip()
doc = {"releaseVersion": ver}
if ver:
    doc["global"] = {"releaseVersion": ver}
if rev:
    bf_path = os.path.join(state_dir, f"bifrost-rev-{rev}.json")
    if os.path.isfile(bf_path):
        doc["workloads"] = {"bifrost": {"configJson": open(bf_path, encoding="utf-8").read()}}
print(json.dumps(doc))
PY
    else
      echo "{}"
    fi
    ;;
  uninstall)
    if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ] \
      && { [ -n "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" ] || [ -n "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" ]; }; then
      printf 'REJECTED uninstall: self-impersonation env present\n' >>"\$LOG_FILE"
      echo "Error: FAILED_PRECONDITION: gke-gcloud-auth-plugin cannot impersonate itself" >&2
      exit 1
    fi
    kc_state="missing"
    [ -s "\${KUBECONFIG:-/nonexistent}" ] && kc_state="present"
    printf 'uninstall-kubeconfig=%s (%s)\n' "\${KUBECONFIG:-}" "\$kc_state" >>"\$LOG_FILE"
    rm -f "\$STATE_DIR/history.json" "\$STATE_DIR/current_version" "\$STATE_DIR"/values-rev-*.yaml \
      "\$STATE_DIR"/bifrost-rev-*.json "\$STATE_DIR"/rev-*.version
    echo "release \"hugo\" uninstalled"
    ;;
  *)
    echo "mock helm: unsupported subcommand '\$subcmd'" >&2
    exit 1
    ;;
esac
EOF
  chmod +x "$bin_path"
}

# Create a mock `kubectl` binary that records rollout checks.
create_mock_kubectl() {
  local bin_path="$1"
  cat >"$bin_path" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
STATE_DIR="${MOCK_HELM_STATE_DIR:?MOCK_HELM_STATE_DIR not set}"
mkdir -p "$STATE_DIR"
printf '%s\n' "$*" >>"$STATE_DIR/kubectl.log"
case " $* " in
  *" exec "*)
    printf 'IMP=%s|%s ARGS=%s\n' "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" "$*" \
      >>"$STATE_DIR/kubectl-exec.log"
    if [ -n "${MOCK_KUBECTL_EXEC_ERR:-}" ]; then
      printf '%s\n' "$MOCK_KUBECTL_EXEC_ERR" >&2
      exit 1
    fi
    ;;
esac
exit 0
EOF
  chmod +x "$bin_path"
}

# Start a local HTTP server mimicking GET /api/v1/healthz?all=true backed by $STATE_DIR.
# If $STATE_DIR/stuck_service exists ("<service>:<version>"), that single service stays
# pinned on the old version with allVersionMatch=false to simulate AC-3 parity failure.
start_mock_fleet_server() {
  local state_dir="$1"
  local port_file="$state_dir/fleet.port"
  local pid_file="$state_dir/fleet.pid"

  stop_mock_fleet_server "$state_dir"
  python3 - "$state_dir" "$port_file" <<'PY' &
import http.server
import json
import os
import socketserver
import sys
from urllib.parse import parse_qs, urlsplit

state_dir, port_file = sys.argv[1:3]
SERVICES = [
    "hugo-cloud-api",
    "hugo-cloud-hub",
    "hugo-cloud-scheduler",
    "hugo-cloud-worker",
    "hugo-web",
    "hugo-bifrost",
    "hugo-otel-collector",
]

class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass

    def do_GET(self):
        url = urlsplit(self.path)
        if url.path == "/api/v1/healthz":
            fleet = parse_qs(url.query).get("all", [""])[-1] in ("true", "1")
            ver_path = os.path.join(state_dir, "current_version")
            cur_ver = open(ver_path, encoding="utf-8").read().strip() if os.path.exists(ver_path) else "0.0.0.0.000000000"
            stuck_path = os.path.join(state_dir, "stuck_service")
            stuck_svc, stuck_ver = "", ""
            if os.path.exists(stuck_path):
                raw = open(stuck_path, encoding="utf-8").read().strip()
                if ":" in raw:
                    stuck_svc, stuck_ver = raw.split(":", 1)

            rows = []
            all_match = True
            for svc in SERVICES:
                svc_ver = stuck_ver if (stuck_svc == svc and stuck_ver) else cur_ver
                vm = (svc_ver == cur_ver)
                if not vm:
                    all_match = False
                rows.append({
                    "service": svc,
                    "status": "ok",
                    "version": svc_ver,
                    "versionMatch": vm,
                    "commit": svc_ver.rsplit(".", 1)[-1] if "." in svc_ver else "",
                })

            payload = {
                "service": "hugo-cloud-api",
                "status": "ok",
                "version": cur_ver,
                "commit": cur_ver.rsplit(".", 1)[-1] if "." in cur_ver else "",
            }
            if fleet:
                payload.update({
                    "status": "ok" if all_match else "degraded",
                    "allUp": True,
                    "allVersionMatch": all_match,
                    "services": rows,
                })
            body = json.dumps(payload).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("X-Hugo-Version", cur_ver)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        elif self.path == "/":
            down = any(os.path.exists(os.path.join(state_dir, f)) for f in ("web_down", "web_root_down"))
            ver_path = os.path.join(state_dir, "web_version")
            if not os.path.exists(ver_path):
                ver_path = os.path.join(state_dir, "current_version")
            web_ver = open(ver_path, encoding="utf-8").read().strip() if os.path.exists(ver_path) else ""
            page = ('<!doctype html><html><body><div id="root"><footer><span data-testid="ui-version">v<b>'
                    + web_ver + '</b></span></footer></div><script type="module" src="/assets/index.js"></script></body></html>')
            body = b"down" if down else page.encode("utf-8")
            self.send_response(503 if down else 200)
            hdr_path = os.path.join(state_dir, "web_header_version")
            if os.path.exists(hdr_path):
                self.send_header("X-Hugo-Version", open(hdr_path, encoding="utf-8").read().strip())
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        elif self.path == "/health":
            down = os.path.exists(os.path.join(state_dir, "web_down"))
            body = b"down" if down else b"ok"
            self.send_response(503 if down else 200)
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        else:
            self.send_response(404)
            self.end_headers()

class Server(socketserver.TCPServer):
    allow_reuse_address = True

with Server(("127.0.0.1", 0), Handler) as httpd:
    port = httpd.server_address[1]
    with open(port_file, "w", encoding="utf-8") as fh:
        fh.write(str(port) + "\n")
    httpd.serve_forever()
PY
  echo $! >"$pid_file"

  local tries=0
  while [ ! -s "$port_file" ]; do
    tries=$((tries + 1))
    [ "$tries" -le 50 ] || { echo "error: mock fleet server failed to start" >&2; return 1; }
    sleep 0.1
  done
}

stop_mock_fleet_server() {
  local state_dir="$1" pid tries=0
  if [ -f "$state_dir/fleet.pid" ]; then
    pid="$(cat "$state_dir/fleet.pid")"
    kill "$pid" 2>/dev/null || true
    while kill -0 "$pid" 2>/dev/null && [ "$tries" -lt 50 ]; do
      tries=$((tries + 1))
      sleep 0.1
    done
    rm -f "$state_dir/fleet.pid"
  fi
  rm -f "$state_dir/fleet.port"
}

# Build a mock `gcloud` binary serving a local releases directory over gs://<bucket>/...
create_mock_gcloud_releases() {
  local bin_path="$1"
  local mirror_dir="$2"
  local bucket_name="$3"
  local log_file="$4"

  cat >"$bin_path" <<EOF
#!/usr/bin/env bash
set -euo pipefail
MIRROR_DIR="${mirror_dir}"
BUCKET="${bucket_name}"
LOG_FILE="${log_file}"
printf '%s\n' "\$*" >>"\$LOG_FILE"

# Strip global --impersonate-service-account / --quiet flags from argv
args=()
for a in "\$@"; do
  case "\$a" in
    --impersonate-service-account=*|--quiet) ;;
    *) args+=("\$a") ;;
  esac
done

if [ "\${args[0]:-}" = "storage" ] && [ "\${args[1]:-}" = "buckets" ] && [ "\${args[2]:-}" = "describe" ]; then
  if [ "\${MOCK_GCLOUD_AUTH_FAIL:-0}" = "1" ]; then
    echo "ERROR: (gcloud.storage.buckets.describe) User does not have storage.buckets.get access" >&2
    exit 1
  fi
  if [ "\${args[3]:-}" = "gs://\${BUCKET}" ]; then
    echo "storage_url: gs://\${BUCKET}/"
    exit 0
  fi
  echo "ERROR: HTTPError 404: The specified bucket does not exist." >&2
  exit 1
fi

if [ "\${args[0]:-}" = "storage" ] && [ "\${args[1]:-}" = "cat" ]; then
  uri="\${args[2]:-}"
  [[ "\$uri" == "gs://\${BUCKET}/"* ]] || { echo "ERROR: (gcloud.storage.cat) not a gs://\${BUCKET}/ URL: \${uri}" >&2; exit 1; }
  rel="\${uri#gs://\${BUCKET}/}"
  if [ -f "\${MIRROR_DIR}/\${rel}" ]; then
    cat "\${MIRROR_DIR}/\${rel}"
    exit 0
  fi
  echo "ERROR: (gcloud.storage.cat) The following URLs matched no objects or files: \${uri}" >&2
  exit 1
fi

if [ "\${args[0]:-}" = "storage" ] && [ "\${args[1]:-}" = "ls" ]; then
  if [ "\${MOCK_GCLOUD_LS_FAIL:-0}" = "1" ]; then
    echo "ERROR: (gcloud.storage.ls) HTTPError 403: caller@acme.test does not have storage.objects.list access Bearer ya29.secret_ls_token" >&2
    exit 1
  fi
  uri="\${args[2]:-}"
  [[ "\$uri" == "gs://\${BUCKET}/"* ]] || { echo "ERROR: (gcloud.storage.ls) not a gs://\${BUCKET}/ URL: \${uri}" >&2; exit 1; }
  rel="\${uri#gs://\${BUCKET}/}"
  rel="\${rel%/}"
  found=0
  shopt -s nullglob
  for f in \${MIRROR_DIR}/\${rel}; do
    if [ -d "\$f" ]; then
      for child in "\$f"/*; do
        [ -e "\$child" ] || continue
        echo "gs://\${BUCKET}/\${child#\${MIRROR_DIR}/}"
        found=1
      done
    elif [ -e "\$f" ]; then
      echo "gs://\${BUCKET}/\${f#\${MIRROR_DIR}/}"
      found=1
    fi
  done
  shopt -u nullglob
  if [ "\$found" -eq 1 ]; then
    exit 0
  fi
  echo "ERROR: (gcloud.storage.ls) One or more URLs matched no objects." >&2
  exit 1
fi

echo "mock gcloud: unexpected command: \$*" >&2
exit 1
EOF
  chmod +x "$bin_path"
}

# ==============================================================================
# AC1: Given builds 184 and 190 in Artifact Registry (releases bucket),
# `make deploy ENV=dev REL=184` deploys 184; fleet reports ...184.<hash> and
# smoke suite passes. Also verify every REL form (build, short/full hash,
# 5-part version, latest), GCS gcloud path, and input hardening.
# ==============================================================================
test_AC1_resolve_all_forms_and_deploy_build_184() {
  local tmp
  tmp="$(mktemp -d)"
  trap "stop_mock_fleet_server '$tmp/state'; rm -rf '$tmp'" EXIT

  local mirror="$tmp/mirror"
  local state="$tmp/state"
  mkdir -p "$mirror" "$state" "$tmp/bin"

  local hash184="a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
  local short184="${hash184:0:9}"
  local ver184="0.1.0.184.${short184}"

  local hash190="f9e8d7c6b5a4938271605f4e3d2c1b0a98765432"
  local short190="${hash190:0:9}"
  local ver190="0.1.0.190.${short190}"

  write_release_json "$tmp/release-184.json" 184 "$hash184" "a"
  write_release_json "$tmp/release-190.json" 190 "$hash190" "b"
  write_tf_outputs_json "$tmp/tf-outputs.json" "dev"

  # Index both builds 184 and 190 via the real INF-IMAGES indexer (latest becomes 190).
  bash scripts/release/index.sh --file "$tmp/release-184.json" --local-dir "$mirror" >/dev/null
  bash scripts/release/index.sh --file "$tmp/release-190.json" --local-dir "$mirror" >/dev/null

  # 1. Verify scripts/deploy/resolve.sh resolves every REL selector form accurately.
  local got
  got="$(bash scripts/deploy/resolve.sh --rel 184 --local-dir "$mirror" --print-version)"
  [ "$got" = "$ver184" ] || { echo "expected build 184 -> $ver184, got $got" >&2; return 1; }

  got="$(bash scripts/deploy/resolve.sh --rel "$short184" --local-dir "$mirror" --print-version)"
  [ "$got" = "$ver184" ] || { echo "expected 9-char hash -> $ver184, got $got" >&2; return 1; }

  got="$(bash scripts/deploy/resolve.sh --rel "${hash184:0:7}" --local-dir "$mirror" --print-version)"
  [ "$got" = "$ver184" ] || { echo "expected 7-char hash -> $ver184, got $got" >&2; return 1; }

  got="$(bash scripts/deploy/resolve.sh --rel "$hash184" --local-dir "$mirror" --print-version)"
  [ "$got" = "$ver184" ] || { echo "expected 40-char hash -> $ver184, got $got" >&2; return 1; }

  got="$(bash scripts/deploy/resolve.sh --rel "$ver184" --local-dir "$mirror" --print-version)"
  [ "$got" = "$ver184" ] || { echo "expected 5-part version -> $ver184, got $got" >&2; return 1; }

  got="$(bash scripts/deploy/resolve.sh --rel latest --local-dir "$mirror" --print-version)"
  [ "$got" = "$ver190" ] || { echo "expected latest -> $ver190, got $got" >&2; return 1; }

  # 2. Verify GCS gcloud path (including bucket auto-discovery from --tf-outputs,
  #    impersonation flag forwarding, and non-404 auth failure -> exit 1).
  create_mock_gcloud_releases "$tmp/bin/gcloud" "$mirror" "hugo-test-proj-dev-hugo-releases" "$state/gcloud.log"
  got="$(GCLOUD_BIN="$tmp/bin/gcloud" IMPERSONATE_SA="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
    bash scripts/deploy/resolve.sh --rel 184 --tf-outputs "$tmp/tf-outputs.json" --print-version)"
  [ "$got" = "$ver184" ] || { echo "expected GCS build 184 -> $ver184, got $got" >&2; return 1; }
  grep -q -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com' "$state/gcloud.log"

  got="$(GCLOUD_BIN="$tmp/bin/gcloud" \
    bash scripts/deploy/resolve.sh --rel "${hash190:0:7}" --bucket "gs://hugo-test-proj-dev-hugo-releases" --print-version)"
  [ "$got" = "$ver190" ] || { echo "expected GCS 7-char hash -> $ver190, got $got" >&2; return 1; }

  local auth_rc=0
  set +e
  GCLOUD_BIN="$tmp/bin/gcloud" MOCK_GCLOUD_AUTH_FAIL=1 \
    bash scripts/deploy/resolve.sh --rel 184 --bucket "hugo-test-proj-dev-hugo-releases" >/dev/null 2>"$tmp/auth.err"
  auth_rc=$?
  set -e
  [ "$auth_rc" -eq 1 ] || { echo "expected exit 1 on GCS auth error, got $auth_rc" >&2; return 1; }

  # 2b. Verify list_hash_prefix GCS 403/5xx errors propagate exit 1 (never swallowed into exit 2 not-built)
  #     and redact caller emails / tokens from stderr.
  local ls_rc=0
  set +e
  GCLOUD_BIN="$tmp/bin/gcloud" MOCK_GCLOUD_LS_FAIL=1 \
    bash scripts/deploy/resolve.sh --rel "${hash190:0:7}" --bucket "hugo-test-proj-dev-hugo-releases" >/dev/null 2>"$tmp/ls.err"
  ls_rc=$?
  set -e
  [ "$ls_rc" -eq 1 ] || { echo "expected exit 1 on GCS list_hash_prefix error, got $ls_rc (stderr: $(cat "$tmp/ls.err"))" >&2; return 1; }
  ! grep -Fq "caller@acme.test" "$tmp/ls.err" || { echo "unredacted email leaked in resolve.sh stderr" >&2; return 1; }
  ! grep -Fq "ya29.secret_ls_token" "$tmp/ls.err" || { echo "unredacted token leaked in resolve.sh stderr" >&2; return 1; }
  ! grep -Fq "not built:" "$tmp/ls.err" || { echo "GCS list error misclassified as not built" >&2; return 1; }

  # 2c. Bucket and installer SA discovery: TF_ENVS_DIR is honored, the backend cached by the
  #     last init names the project and SA when backend.hcl is absent, NO_IMPERSONATE never
  #     reuses a cached SA, and a PROJECT override ignores every other project's backend,
  #     cached state and outputs.
  local envs="$tmp/resolve-envs"
  mkdir -p "$envs/dev/.terraform"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"hugo-installer@hugo-test-proj.iam.gserviceaccount.com"}}}' \
    >"$envs/dev/.terraform/terraform.tfstate"
  cat >"$tmp/bin/tf-resolve" <<EOF
#!/usr/bin/env bash
printf 'SA=%s ARGS=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >>"$state/tf-resolve.log"
cache_sa="\$(grep -oE '"impersonate_service_account": ?"[^"]*"' "\${1#-chdir=}/.terraform/terraform.tfstate" 2>/dev/null | head -n 1 | cut -d'"' -f4)"
printf 'CACHE=%s DIR=%s\n' "\$cache_sa" "\${1#-chdir=}" >>"$state/tf-resolve-cache.log"
# MOCK_TF_BUCKET=none: the state has no releases_bucket_name output.
[[ " \$* " == *" output -raw releases_bucket_name "* ]] && [ "\${MOCK_TF_BUCKET:-}" = none ] && exit 1
[[ " \$* " == *" output -raw releases_bucket_name "* ]] && printf '%s' "\${MOCK_TF_BUCKET:-hugo-test-proj-dev-hugo-releases}"
[[ " \$* " == *" output -raw project_id "* ]] && printf '%s' "\${MOCK_TF_PROJECT:-}"
exit 0
EOF
  chmod +x "$tmp/bin/tf-resolve"
  local installer="hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
  resolve_disc() {
    rm -f "$state/tf-resolve.log" "$state/tf-resolve-cache.log"
    : >"$state/gcloud.log"
    env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" TF_ENVS_DIR="$envs" "$@" \
      bash scripts/deploy/resolve.sh --rel 184 --env dev --print-version 2>"$tmp/resolve-disc.err"
  }
  got="$(resolve_disc)"
  [ "$got" = "$ver184" ] || { echo "cached-backend discovery resolved '$got': $(cat "$tmp/resolve-disc.err")" >&2; return 1; }
  grep -Fxq "SA=${installer} ARGS=-chdir=$envs/dev output -raw releases_bucket_name" "$state/tf-resolve.log" \
    || { echo "resolve.sh ignored TF_ENVS_DIR or the cached SA: $(cat "$state/tf-resolve.log" 2>/dev/null)" >&2; return 1; }
  grep -Fq -- "--impersonate-service-account=${installer} storage buckets describe gs://hugo-test-proj-dev-hugo-releases" "$state/gcloud.log"

  got="$(resolve_disc NO_IMPERSONATE=1)"
  [ "$got" = "$ver184" ] || { echo "NO_IMPERSONATE discovery resolved '$got': $(cat "$tmp/resolve-disc.err")" >&2; return 1; }
  # The cached SA is rewritten out of a temporary mirror, never reused and never edited in place.
  grep -Eq '^SA= ARGS=-chdir=/.*/tf-envs/dev output -raw releases_bucket_name$' "$state/tf-resolve.log" \
    || { echo "NO_IMPERSONATE did not read TF_DIR through a mirror: $(cat "$state/tf-resolve.log" 2>/dev/null)" >&2; return 1; }
  ! grep -v '^CACHE= ' "$state/tf-resolve-cache.log" | grep -q . \
    || { echo "terraform output reused a cached SA under NO_IMPERSONATE: $(cat "$state/tf-resolve-cache.log")" >&2; return 1; }
  grep -Fq "\"impersonate_service_account\":\"${installer}\"" "$envs/dev/.terraform/terraform.tfstate" || return 1
  ! grep -q -- '--impersonate-service-account' "$state/gcloud.log" || return 1
  grep -Fq 'storage buckets describe gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log"

  local foreign_rc=0
  got="$(resolve_disc PROJECT=other-proj-1 TF_OUTPUTS="$tmp/tf-outputs.json")" || foreign_rc=$?
  [ "$foreign_rc" -eq 1 ] || { echo "foreign-project resolve expected exit 1 (missing bucket), got $foreign_rc" >&2; return 1; }
  grep -Fq "ignoring $envs/dev cached Terraform backend hugo-test-proj-hugo-tfstate (PROJECT=other-proj-1)" "$tmp/resolve-disc.err"
  grep -Fq "ignoring releases_bucket_name from $tmp/tf-outputs.json (not in PROJECT=other-proj-1)" "$tmp/resolve-disc.err" \
    || { echo "foreign Terraform outputs were not ignored: $(cat "$tmp/resolve-disc.err")" >&2; return 1; }
  [ ! -e "$state/tf-resolve.log" ] || { echo "terraform output read another project's cached state" >&2; return 1; }
  grep -Fq -- "--impersonate-service-account=hugo-installer@other-proj-1.iam.gserviceaccount.com storage buckets describe gs://other-proj-1-dev-hugo-releases" "$state/gcloud.log" \
    || { echo "PROJECT override did not derive its own SA and bucket: $(cat "$state/gcloud.log")" >&2; return 1; }
  ! grep -q 'hugo-test-proj' "$state/gcloud.log" || { echo "PROJECT override touched hugo-test-proj" >&2; return 1; }

  cat >"$envs/dev/backend.hcl" <<'EOF'
bucket                      = "stale-proj-1-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@stale-proj-1.iam.gserviceaccount.com"
EOF
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev"}}}' \
    >"$envs/dev/.terraform/terraform.tfstate"
  got="$(resolve_disc PROJECT=hugo-test-proj)"
  [ "$got" = "$ver184" ] || { echo "PROJECT override with a stale backend.hcl resolved '$got': $(cat "$tmp/resolve-disc.err")" >&2; return 1; }
  grep -Fq "ignoring $envs/dev/backend.hcl for project stale-proj-1 (PROJECT=hugo-test-proj)" "$tmp/resolve-disc.err"
  grep -Fxq "SA=${installer} ARGS=-chdir=$envs/dev output -raw releases_bucket_name" "$state/tf-resolve.log" \
    || { echo "PROJECT override did not derive hugo-installer@hugo-test-proj: $(cat "$state/tf-resolve.log" 2>/dev/null)" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/gcloud.log" "$state/tf-resolve.log" || return 1

  # 2d. Under a PROJECT override no SA of another project is impersonated: not an ambient
  #     GOOGLE_/CLOUDSDK_ impersonation variable, not a backend.hcl SA beside this project's
  #     bucket, not a cached SA; and a "<project>-other-..." bucket never passes as this
  #     project's, nor a bucket from state whose project_id is another project's.
  local other_sa="hugo-installer@other-proj-123.iam.gserviceaccount.com"
  cat >"$envs/dev/backend.hcl" <<EOF
bucket                      = "hugo-test-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "${other_sa}"
EOF
  got="$(resolve_disc PROJECT=hugo-test-proj GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$other_sa" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$other_sa")"
  [ "$got" = "$ver184" ] || { echo "cross-project SA resolve gave '$got': $(cat "$tmp/resolve-disc.err")" >&2; return 1; }
  grep -Fq 'ignoring ambient impersonation service account from another project (PROJECT=hugo-test-proj)' "$tmp/resolve-disc.err"
  grep -Fq "ignoring $envs/dev/backend.hcl impersonate_service_account from another project (PROJECT=hugo-test-proj)" "$tmp/resolve-disc.err"
  grep -Fxq "SA=${installer} ARGS=-chdir=$envs/dev output -raw releases_bucket_name" "$state/tf-resolve.log" \
    || { echo "terraform output impersonated another project's SA: $(cat "$state/tf-resolve.log")" >&2; return 1; }
  grep -Fq -- "--impersonate-service-account=${installer} storage buckets describe gs://hugo-test-proj-dev-hugo-releases" "$state/gcloud.log"
  ! grep -q 'other-proj-123' "$state/gcloud.log" "$state/tf-resolve.log" || return 1

  rm -f "$envs/dev/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' "$other_sa" \
    >"$envs/dev/.terraform/terraform.tfstate"
  got="$(resolve_disc PROJECT=hugo-test-proj)"
  [ "$got" = "$ver184" ] || { echo "cross-project cached SA resolve gave '$got': $(cat "$tmp/resolve-disc.err")" >&2; return 1; }
  grep -Fq "ignoring $envs/dev cached impersonate_service_account from another project (PROJECT=hugo-test-proj)" "$tmp/resolve-disc.err"
  # v14: read through a mirror whose cached backend impersonates this run's installer.
  grep -Eq "^SA=${installer} ARGS=-chdir=/.*/tf-envs/dev output -raw releases_bucket_name\$" "$state/tf-resolve.log" \
    || { echo "foreign cached SA was not mirrored: $(cat "$state/tf-resolve.log" 2>/dev/null)" >&2; return 1; }
  grep -q "^CACHE=${installer} DIR=/.*/tf-envs/dev\$" "$state/tf-resolve-cache.log" \
    && ! grep -q 'other-proj-123' "$state/tf-resolve-cache.log" "$state/tf-resolve.log" \
    || { echo "terraform output reused another project's cached SA: $(cat "$state/tf-resolve-cache.log")" >&2; return 1; }
  grep -Fq "\"impersonate_service_account\":\"${other_sa}\"" "$envs/dev/.terraform/terraform.tfstate" || return 1
  grep -Fq -- "--impersonate-service-account=${installer} storage buckets describe gs://hugo-test-proj-dev-hugo-releases" "$state/gcloud.log"
  ! grep -q 'other-proj-123' "$state/gcloud.log" || return 1

  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev"}}}' \
    >"$envs/dev/.terraform/terraform.tfstate"
  #     v16: the env dir's own state (its cached backend in PROJECT) naming a bucket but no
  #     project_id is trusted, whatever the bucket's name.
  : >"$state/gcloud.log"
  resolve_disc PROJECT=hugo-test-proj MOCK_TF_BUCKET=hugo-test-proj-other-dev-hugo-releases >/dev/null || true
  grep -Fq 'storage buckets describe gs://hugo-test-proj-other-dev-hugo-releases' "$state/gcloud.log" \
    && ! grep -Fq 'ignoring releases_bucket_name' "$tmp/resolve-disc.err" \
    || { echo "state bucket without a project_id was not trusted: $(cat "$state/gcloud.log" "$tmp/resolve-disc.err")" >&2; return 1; }
  got="$(resolve_disc PROJECT=hugo-test-proj MOCK_TF_PROJECT=other-proj-123)"
  [ "$got" = "$ver184" ] || return 1
  grep -Fq "ignoring releases_bucket_name from $envs/dev Terraform state (not in PROJECT=hugo-test-proj)" "$tmp/resolve-disc.err" \
    || { echo "bucket from state with another project_id was trusted: $(cat "$tmp/resolve-disc.err")" >&2; return 1; }
  python3 - "$tmp/tf-outputs-prefix.json" <<'PY'
import json, sys
json.dump({"releases_bucket_name": {"sensitive": False, "value": "hugo-test-proj-other-dev-hugo-releases"}}, open(sys.argv[1], "w"))
PY
  got="$(resolve_disc PROJECT=hugo-test-proj TF_OUTPUTS="$tmp/tf-outputs-prefix.json")"
  [ "$got" = "$ver184" ] || return 1
  grep -Fq "ignoring releases_bucket_name from $tmp/tf-outputs-prefix.json (not in PROJECT=hugo-test-proj)" "$tmp/resolve-disc.err"
  ! grep -q 'hugo-test-proj-other' "$state/gcloud.log" || return 1

  # 2e. --tf-outputs is read before impersonation is decided: with no PROJECT, backend.hcl or
  #     cached backend, its project_id alone yields the installer SA, the WIF guard and the
  #     <project>-<env>-hugo-releases fallback bucket.
  python3 - "$tmp/tf-outputs-projonly.json" <<'PY'
import json, sys
json.dump({"project_id": {"sensitive": False, "value": "hugo-test-proj"}}, open(sys.argv[1], "w"))
PY
  mkdir -p "$tmp/empty-envs"
  : >"$state/gcloud.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_ENVS_DIR="$tmp/empty-envs" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-outputs "$tmp/tf-outputs-projonly.json" --print-version 2>"$tmp/resolve-tfo.err")"
  [ "$got" = "$ver184" ] || { echo "--tf-outputs-only resolve gave '$got': $(cat "$tmp/resolve-tfo.err")" >&2; return 1; }
  grep -Fq -- "--impersonate-service-account=${installer} storage buckets describe gs://hugo-test-proj-dev-hugo-releases" "$state/gcloud.log" \
    || { echo "--tf-outputs project_id did not derive the SA and bucket: $(cat "$state/gcloud.log")" >&2; return 1; }
  : >"$state/gcloud.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_ENVS_DIR="$tmp/empty-envs" GCP_SERVICE_ACCOUNT="$installer" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-outputs "$tmp/tf-outputs-projonly.json" --print-version 2>"$tmp/resolve-tfo.err")"
  [ "$got" = "$ver184" ] || { echo "--tf-outputs-only WIF resolve gave '$got': $(cat "$tmp/resolve-tfo.err")" >&2; return 1; }
  ! grep -q -- '--impersonate-service-account' "$state/gcloud.log" \
    || { echo "WIF as hugo-installer still self-impersonated: $(cat "$state/gcloud.log")" >&2; return 1; }
  grep -Fq 'storage buckets describe gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log"

  # 2f. An explicit releases bucket without PROJECT never reads TF_DIR: a stale env dir of
  #     another project (backend.hcl, cached backend, tfvars) neither anchors it nor picks its
  #     identity. A <project>-<env>-hugo-releases name anchors it, so an ambient SA of that
  #     project is kept and one of another project is dropped.
  local stale_envs="$tmp/stale-envs" stale_sa="hugo-installer@stale-proj-1.iam.gserviceaccount.com"
  mkdir -p "$stale_envs/dev/.terraform"
  printf 'bucket = "stale-proj-1-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$stale_sa" \
    >"$stale_envs/dev/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' "$stale_sa" \
    >"$stale_envs/dev/.terraform/terraform.tfstate"
  printf 'project_id = "stale-proj-1"\n' >"$stale_envs/dev/terraform.tfvars"
  rm -f "$state/tf-resolve.log"
  : >"$state/gcloud.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" TF_ENVS_DIR="$stale_envs" \
    RELEASE_BUCKET=hugo-test-proj-dev-hugo-releases GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$installer" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --print-version 2>"$tmp/resolve-stale.err")"
  [ "$got" = "$ver184" ] || { echo "RELEASE_BUCKET with a stale TF_DIR resolved '$got': $(cat "$tmp/resolve-stale.err")" >&2; return 1; }
  [ ! -e "$state/tf-resolve.log" ] || { echo "RELEASE_BUCKET still read the stale TF_DIR: $(cat "$state/tf-resolve.log")" >&2; return 1; }
  grep -Fq -- "--impersonate-service-account=${installer} storage buckets describe gs://hugo-test-proj-dev-hugo-releases" "$state/gcloud.log" \
    || { echo "the bucket project's ambient SA was dropped: $(cat "$state/gcloud.log") $(cat "$tmp/resolve-stale.err")" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/gcloud.log" "$tmp/resolve-stale.err" || return 1
  : >"$state/gcloud.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" TF_ENVS_DIR="$stale_envs" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$stale_sa" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --bucket gs://hugo-test-proj-dev-hugo-releases --print-version 2>"$tmp/resolve-stale.err")"
  [ "$got" = "$ver184" ] || { echo "--bucket with a stale TF_DIR resolved '$got': $(cat "$tmp/resolve-stale.err")" >&2; return 1; }
  grep -Fq 'ignoring ambient impersonation service account from another project (project hugo-test-proj from the releases bucket name)' "$tmp/resolve-stale.err"
  ! grep -q -- '--impersonate-service-account' "$state/gcloud.log" \
    || { echo "--bucket impersonated a stale project's SA: $(cat "$state/gcloud.log")" >&2; return 1; }
  [ ! -e "$state/tf-resolve.log" ] || return 1

  #     With nothing else naming the project, TF_DIR's tfvars do (the last of terraform.tfvars
  #     then *.auto.tfvars wins, comments allowed): the installer SA and fallback bucket follow.
  local tfvars_envs="$tmp/tfvars-envs"
  mkdir -p "$tfvars_envs/dev"
  printf 'project_id = "stale-proj-1"\n' >"$tfvars_envs/dev/terraform.tfvars"
  printf 'project_id = "hugo-test-proj" # the live project\n' >"$tfvars_envs/dev/zz.auto.tfvars"
  rm -f "$state/tf-resolve.log"
  : >"$state/gcloud.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" TF_ENVS_DIR="$tfvars_envs" MOCK_TF_BUCKET=none \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --print-version 2>"$tmp/resolve-tfvars.err")"
  [ "$got" = "$ver184" ] || { echo "tfvars-only resolve gave '$got': $(cat "$tmp/resolve-tfvars.err")" >&2; return 1; }
  grep -Fq -- "--impersonate-service-account=${installer} storage buckets describe gs://hugo-test-proj-dev-hugo-releases" "$state/gcloud.log" \
    || { echo "tfvars project_id did not derive the SA and bucket: $(cat "$state/gcloud.log") $(cat "$tmp/resolve-tfvars.err")" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/gcloud.log" || return 1

  #     PROJECT (or the --tf-outputs project_id) outranks a bucket name: an ambient
  #     RELEASE_BUCKET / GCP_RELEASES_BUCKET of another project is dropped and the project's
  #     own bucket is discovered; an explicit --bucket of another project stops the run (2).
  #     A custom bucket name belongs to no project and is kept.
  local amb_var
  for amb_var in RELEASE_BUCKET GCP_RELEASES_BUCKET; do
    : >"$state/gcloud.log"
    got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" TF_ENVS_DIR="$tfvars_envs" MOCK_TF_BUCKET=none \
      PROJECT=hugo-test-proj "${amb_var}=stale-proj-1-dev-hugo-releases" \
      bash scripts/deploy/resolve.sh --rel 184 --env dev --print-version 2>"$tmp/resolve-ambb.err")"
    [ "$got" = "$ver184" ] || { echo "ambient ${amb_var} of another project resolved '$got': $(cat "$tmp/resolve-ambb.err")" >&2; return 1; }
    grep -Fq 'storage buckets describe gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log" \
      && ! grep -q 'stale-proj-1' "$state/gcloud.log" \
      || { echo "ambient ${amb_var} of another project was read: $(cat "$state/gcloud.log")" >&2; return 1; }
    grep -Fxq 'resolve: ignoring RELEASE_BUCKET gs://stale-proj-1-dev-hugo-releases: not a releases bucket of PROJECT=hugo-test-proj' "$tmp/resolve-ambb.err"
  done
  : >"$state/gcloud.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" MOCK_TF_BUCKET=none \
    RELEASE_BUCKET=stale-proj-1-dev-hugo-releases \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-outputs "$tmp/tf-outputs-projonly.json" --no-impersonate \
      --print-version 2>"$tmp/resolve-ambb.err")"
  [ "$got" = "$ver184" ] && ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    || { echo "ambient RELEASE_BUCKET outranked --tf-outputs: $got $(cat "$state/gcloud.log" "$tmp/resolve-ambb.err")" >&2; return 1; }
  grep -Fq 'resolve: ignoring RELEASE_BUCKET gs://stale-proj-1-dev-hugo-releases: not a releases bucket of project hugo-test-proj from --tf-outputs' "$tmp/resolve-ambb.err"
  #     v16: the ambient check is the anchor's exact name, not a greedy owner regex: a
  #     <PROJECT>-<other env> bucket is dropped too, and without an env any <PROJECT>-*-hugo-releases is kept.
  : >"$state/gcloud.log"
  env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" TF_ENVS_DIR="$tfvars_envs" MOCK_TF_BUCKET=none \
    PROJECT=hugo-test-proj RELEASE_BUCKET=hugo-test-proj-qa-hugo-releases \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --print-version >/dev/null 2>"$tmp/resolve-ambb.err" || true
  grep -Fxq 'resolve: ignoring RELEASE_BUCKET gs://hugo-test-proj-qa-hugo-releases: not a releases bucket of PROJECT=hugo-test-proj' "$tmp/resolve-ambb.err" \
    && ! grep -q 'hugo-test-proj-qa' "$state/gcloud.log" \
    || { echo "ambient bucket of another env was kept: $(cat "$state/gcloud.log" "$tmp/resolve-ambb.err")" >&2; return 1; }
  : >"$state/gcloud.log"
  env GCLOUD_BIN="$tmp/bin/gcloud" PROJECT=hugo-test-proj RELEASE_BUCKET=hugo-test-proj-dev-hugo-releases NO_IMPERSONATE=1 \
    bash scripts/deploy/resolve.sh --rel 184 --print-version >/dev/null 2>"$tmp/resolve-ambb.err" || true
  grep -Fq 'gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log" && ! grep -Fq 'ignoring RELEASE_BUCKET' "$tmp/resolve-ambb.err" \
    || { echo "ambient bucket of PROJECT without an env was dropped: $(cat "$tmp/resolve-ambb.err")" >&2; return 1; }
  #     v16: without --env, the env is TF_DIR's tfvars `env`, else TF_DIR's name: it names
  #     the fallback <project>-<env>-hugo-releases bucket.
  local infer_envs="$tmp/infer-envs"
  mkdir -p "$infer_envs/dev" "$infer_envs/stage-dir"
  printf 'project_id = "hugo-test-proj"\n' >"$infer_envs/dev/terraform.tfvars"
  printf 'project_id = "hugo-test-proj"\nenv = "dev" # from tfvars\n' >"$infer_envs/stage-dir/terraform.tfvars"
  local infer_dir
  for infer_dir in dev stage-dir; do
    : >"$state/gcloud.log"
    got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" MOCK_TF_BUCKET=none NO_IMPERSONATE=1 \
      bash scripts/deploy/resolve.sh --rel 184 --tf-dir "$infer_envs/$infer_dir" --print-version 2>"$tmp/resolve-infer.err")"
    [ "$got" = "$ver184" ] && grep -Fq 'storage buckets describe gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log" \
      || { echo "env not inferred from --tf-dir ${infer_dir}: '$got' $(cat "$state/gcloud.log" "$tmp/resolve-infer.err")" >&2; return 1; }
  done
  #     v16: an explicit --bucket is the artifact source whatever its project (cross-project
  #     promotion reads the build project's bucket, as deploy.yml passes PROJECT plus --bucket):
  #     it is read with the target project's identity and never moves the target PROJECT,
  #     with --tf-outputs or --tf-dir instead of PROJECT alike.
  local build_mirror="$tmp/build-mirror"
  mkdir -p "$build_mirror"
  cp -R "$mirror/." "$build_mirror/"
  create_mock_gcloud_releases "$tmp/bin/gcloud-build" "$build_mirror" "build-proj-1-dev-hugo-releases" "$state/gcloud-build.log"
  : >"$state/gcloud-build.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud-build" TF_BIN="$tmp/bin/tf-resolve" TF_ENVS_DIR="$tfvars_envs" PROJECT=hugo-test-proj \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --bucket gs://build-proj-1-dev-hugo-releases --print-version \
    2>"$tmp/resolve-clib.err")"
  [ "$got" = "$ver184" ] \
    || { echo "cross-project --bucket promotion resolved '$got': $(cat "$state/gcloud-build.log" "$tmp/resolve-clib.err")" >&2; return 1; }
  grep -Fq -- "--impersonate-service-account=${installer} storage buckets describe gs://build-proj-1-dev-hugo-releases" "$state/gcloud-build.log" \
    && ! grep -q 'build-proj-1\.iam' "$state/gcloud-build.log" && ! grep -q 'ignoring\|error' "$tmp/resolve-clib.err" \
    || { echo "cross-project --bucket moved the target project: $(cat "$state/gcloud-build.log" "$tmp/resolve-clib.err")" >&2; return 1; }
  : >"$state/gcloud-build.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud-build" TF_BIN="$tmp/bin/tf-resolve" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-outputs "$tmp/tf-outputs-projonly.json" \
      --bucket build-proj-1-dev-hugo-releases --print-version 2>"$tmp/resolve-clib.err")"
  [ "$got" = "$ver184" ] && grep -Fq -- "--impersonate-service-account=${installer} storage" "$state/gcloud-build.log" \
    || { echo "--bucket with --tf-outputs moved the target project: $(cat "$state/gcloud-build.log" "$tmp/resolve-clib.err")" >&2; return 1; }
  : >"$state/gcloud-build.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud-build" TF_BIN="$tmp/bin/tf-resolve" MOCK_TF_BUCKET=none \
    bash scripts/deploy/resolve.sh --rel 184 --tf-dir "$tfvars_envs/dev" \
      --bucket build-proj-1-dev-hugo-releases --print-version 2>"$tmp/resolve-clib.err")"
  [ "$got" = "$ver184" ] && grep -Fq -- "--impersonate-service-account=${installer} storage" "$state/gcloud-build.log" \
    || { echo "--bucket with --tf-dir moved the target project: $(cat "$state/gcloud-build.log" "$tmp/resolve-clib.err")" >&2; return 1; }
  : >"$state/gcloud.log"
  env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" PROJECT=hugo-test-proj NO_IMPERSONATE=1 \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --bucket gs://acme-custom-releases --print-version \
    >/dev/null 2>"$tmp/resolve-custom.err" || true
  grep -Fq 'gs://acme-custom-releases' "$state/gcloud.log" \
    || { echo "a custom --bucket was not used with PROJECT: $(cat "$state/gcloud.log" "$tmp/resolve-custom.err")" >&2; return 1; }
  #     v17: `make deploy` without PROJECT or TF_OUTPUTS: the --tf-dir it passes anchors the
  #     project (tfvars here), and an ambient bucket of another project is dropped then too;
  #     the env's own <project>-<env>-hugo-releases is still kept.
  : >"$state/gcloud.log"
  got="$(env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" MOCK_TF_BUCKET=none \
    RELEASE_BUCKET=stale-proj-1-dev-hugo-releases \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$tfvars_envs/dev" --no-impersonate \
      --print-version 2>"$tmp/resolve-ambtf.err")"
  [ "$got" = "$ver184" ] && ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    && grep -Fq "resolve: ignoring RELEASE_BUCKET gs://stale-proj-1-dev-hugo-releases: not a releases bucket of project hugo-test-proj from ${tfvars_envs}/dev tfvars" "$tmp/resolve-ambtf.err" \
    || { echo "stale ambient bucket kept with only --tf-dir: '$got' $(cat "$state/gcloud.log" "$tmp/resolve-ambtf.err")" >&2; return 1; }
  : >"$state/gcloud.log"
  env GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-resolve" MOCK_TF_BUCKET=none \
    RELEASE_BUCKET=hugo-test-proj-dev-hugo-releases \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$tfvars_envs/dev" --no-impersonate \
      --print-version >/dev/null 2>"$tmp/resolve-ambtf.err" || true
  grep -Fq 'gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log" && ! grep -Fq 'ignoring RELEASE_BUCKET' "$tmp/resolve-ambtf.err" \
    || { echo "the env's own ambient bucket was dropped with --tf-dir: $(cat "$tmp/resolve-ambtf.err")" >&2; return 1; }

  # 3. Verify unsafe REL input (injection / traversal) is rejected cleanly.
  local bad_rc=0
  set +e
  bash scripts/deploy/resolve.sh --rel '../etc/passwd' --local-dir "$mirror" >/dev/null 2>&1
  bad_rc=$?
  set -e
  [ "$bad_rc" -eq 2 ] || { echo "expected exit 2 for traversal REL, got $bad_rc" >&2; return 1; }

  # 4. Run `make deploy ENV=dev REL=184` end to end (using real scripts/cloud/values.sh +
  #    real helm lint/template + real kubeconform + mock helm upgrade + mock fleet server).
  create_mock_helm "$tmp/bin/helm"
  create_mock_kubectl "$tmp/bin/kubectl"
  start_mock_fleet_server "$state"
  local port
  port="$(cat "$state/fleet.port")"
  local api_url="http://127.0.0.1:${port}"
  local smoke_marker="$state/smoke-ran.txt"

  local smoke_script="$tmp/bin/smoke-check.sh"
  cat >"$smoke_script" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s' "\${EXPECTED_VERSION:-}" > "${smoke_marker}"
EOF
  chmod +x "$smoke_script"

  # Write a Vertex models manifest fixture so deploy.sh renders workloads.bifrost.configJson via bifrost_render.sh.
  cat >"$tmp/vertex-models.json" <<'EOF'
{
  "project_id": "hugo-test-proj",
  "regions": ["us-central1"],
  "models": [
    { "publisher": "google", "model": "gemini-2.5-pro", "region": "us-central1", "status": "enabled" },
    { "publisher": "google", "model": "gemini-2.5-flash", "region": "us-central1", "status": "enabled" }
  ]
}
EOF

  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  VERTEX_MODELS_FILE="$tmp/vertex-models.json" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=184 \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" \
      API_URL="$api_url" \
      WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 \
      PARITY_POLL_INTERVAL_SEC=1 \
      DEPLOY_SMOKE_CMD="$smoke_script" \
      >"$tmp/deploy184.out"

  # Assert smoke suite ran against exact 184 version.
  [ -f "$smoke_marker" ] || { echo "expected smoke suite to execute" >&2; return 1; }
  [ "$(cat "$smoke_marker")" = "$ver184" ] || { echo "smoke received wrong version: $(cat "$smoke_marker")" >&2; return 1; }

  # Assert fleet /api/v1/healthz?all=true reports 0.1.0.184.<hash> with allUp & allVersionMatch true.
  local fleet_json
  fleet_json="$(curl -fsS "${api_url}/api/v1/healthz?all=true")"
  python3 - "$fleet_json" "$ver184" <<'PY'
import json, sys
doc = json.loads(sys.argv[1])
expected = sys.argv[2]
assert doc["allUp"] is True, f"allUp not true: {doc}"
assert doc["allVersionMatch"] is True, f"allVersionMatch not true: {doc}"
assert doc["version"] == expected, f"fleet version {doc['version']!r} != {expected!r}"
assert len(doc["services"]) >= 6
for s in doc["services"]:
    assert s["version"] == expected, f"service {s['service']} on {s['version']} != {expected}"
    assert s["versionMatch"] is True
PY

  # Assert helm upgrade was invoked with digest-pinned rendered values AND Vertex workloads.bifrost.configJson.
  grep -Eq '^upgrade --install hugo (.*/)?deploy/helm/hugo' "$state/helm.log"
  grep -q "@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" "$state/values-rev-1.yaml"
  [ -s "$state/bifrost-rev-1.json" ] || { echo "expected --set-file workloads.bifrost.configJson on helm upgrade" >&2; return 1; }
  grep -Fq '"gemini-2.5-pro"' "$state/bifrost-rev-1.json"

  # Render REAL deploy/helm/hugo chart with values-rev-1.yaml + bifrost-rev-1.json to prove ConfigMap/hugo-bifrost-config
  # retains Vertex providers AND shared Postgres config_store (never empty providers: {}).
  helm template hugo deploy/helm/hugo -f "$state/values-rev-1.yaml" --set-file "workloads.bifrost.configJson=$state/bifrost-rev-1.json" >"$tmp/rendered-cm.yaml"
  grep -Fq '"gemini-2.5-pro"' "$tmp/rendered-cm.yaml"
  grep -Fq '"type": "postgres"' "$tmp/rendered-cm.yaml"

  # 5. Standalone follow-up deploy without VERTEX_MODELS_FILE or --bifrost-config must preserve
  #    workloads.bifrost.configJson from the existing Helm release instead of resetting providers to {}.
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=190 \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" \
      API_URL="$api_url" \
      WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 \
      PARITY_POLL_INTERVAL_SEC=1 \
      DEPLOY_SMOKE_CMD="$smoke_script" \
      >"$tmp/deploy190.out"
  [ -s "$state/bifrost-rev-2.json" ] || { echo "expected follow-up deploy to preserve workloads.bifrost.configJson" >&2; return 1; }
  grep -Fq '"gemini-2.5-pro"' "$state/bifrost-rev-2.json"

  # 5b. Without DEPLOY_SMOKE_CMD the built-in cloud smoke check runs: API healthz on the target
  #     version, fleet allUp/allVersionMatch, web root 200. A web outage rolls back.
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy ENV=dev REL=184 RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" API_URL="$api_url" WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 PARITY_POLL_INTERVAL_SEC=1 >"$tmp/deploy-builtin-smoke.out" 2>&1 \
    || { echo "built-in smoke deploy failed: $(cat "$tmp/deploy-builtin-smoke.out")" >&2; return 1; }
  grep -Fq "smoke: api /api/v1/healthz 200 version=${ver184}" "$tmp/deploy-builtin-smoke.out"
  grep -Fq "smoke: api /api/v1/healthz?all=true allUp=true allVersionMatch=true" "$tmp/deploy-builtin-smoke.out"
  grep -Fq "smoke: web / 200 version=${ver184}" "$tmp/deploy-builtin-smoke.out"
  grep -Fq "deploy: smoke suite PASS (env=dev, version=${ver184})" "$tmp/deploy-builtin-smoke.out"

  touch "$state/web_down"
  local smoke_rc=0
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy ENV=dev REL=190 RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" API_URL="$api_url" WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 PARITY_POLL_INTERVAL_SEC=1 >"$tmp/deploy-smoke-fail.out" 2>&1 || smoke_rc=$?
  rm -f "$state/web_down"
  [ "$smoke_rc" -ne 0 ] || { echo "web outage did not fail the built-in smoke check" >&2; return 1; }
  grep -Fq "smoke: web / returned HTTP 503" "$tmp/deploy-smoke-fail.out" \
    || { echo "built-in smoke failure not reported: $(cat "$tmp/deploy-smoke-fail.out")" >&2; return 1; }
  grep -Fq "post-deploy smoke suite failed" "$tmp/deploy-smoke-fail.out"
  [ "$(cat "$state/current_version")" = "$ver184" ] \
    || { echo "smoke failure did not roll back to $ver184 (now $(cat "$state/current_version"))" >&2; return 1; }
  python3 - "$state/history.json" <<'PY'
import json, sys
rows = json.load(open(sys.argv[1], encoding="utf-8"))
top = max(rows, key=lambda r: int(r["revision"]))
assert top["status"] == "deployed" and top["description"].startswith("Rollback to "), top
assert top["app_version"] == "0.1.0", top
PY

  # A broken web root is not hidden by a healthy /health; a page whose ui-version (read across
  # nested tags) shows another version fails even with a matching X-Hugo-Version, and so does a
  # stale X-Hugo-Version beside a matching page.
  local web_case
  for web_case in web_root_down web_version web_header; do
    case "$web_case" in
      web_version)
        printf '%s\n' "$ver184" >"$state/web_version"
        printf '%s\n' "$ver190" >"$state/web_header_version"
        ;;
      web_header) printf '%s\n' "$ver184" >"$state/web_header_version" ;;
      *) touch "$state/web_root_down" ;;
    esac
    smoke_rc=0
    MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
      make --no-print-directory deploy ENV=dev REL=190 RELEASE_INDEX_LOCAL_DIR="$mirror" \
        TF_OUTPUTS="$tmp/tf-outputs.json" API_URL="$api_url" WEB_URL="$api_url" \
        PARITY_TIMEOUT_SEC=10 PARITY_POLL_INTERVAL_SEC=1 >"$tmp/deploy-${web_case}.out" 2>&1 || smoke_rc=$?
    rm -f "$state/web_root_down" "$state/web_version" "$state/web_header_version"
    [ "$smoke_rc" -ne 0 ] || { echo "built-in smoke passed with ${web_case}: $(cat "$tmp/deploy-${web_case}.out")" >&2; return 1; }
    grep -Fq "post-deploy smoke suite failed" "$tmp/deploy-${web_case}.out"
    [ "$(cat "$state/current_version")" = "$ver184" ]
  done
  grep -Fq "smoke: web / returned HTTP 503" "$tmp/deploy-web_root_down.out"
  grep -Fq "smoke: web / data-testid=\"ui-version\" shows 'v${ver184}' (expected '${ver190}')" "$tmp/deploy-web_version.out" \
    || { echo "stale web root version not reported: $(cat "$tmp/deploy-web_version.out")" >&2; return 1; }
  grep -Fq "smoke: web / sends X-Hugo-Version '${ver184}' (expected '${ver190}')" "$tmp/deploy-web_header.out" \
    || { echo "stale web X-Hugo-Version not reported: $(cat "$tmp/deploy-web_header.out")" >&2; return 1; }

  # 6. Bifrost config precedence without --bifrost-config (dry runs; Terraform project is hugo-test-proj):
  #    explicit VERTEX_MODELS_FILE beats an auto-picked config.rendered.json, and a rendered
  #    config whose Vertex project_id belongs to another project is skipped.
  local rendered_dir="$tmp/rendered"
  mkdir -p "$rendered_dir"
  local proj
  for proj in hugo-test-proj other-proj; do
    cat >"$rendered_dir/${proj}.json" <<EOF
{"providers": {"vertex": {"keys": [{"name": "vertex", "vertex_key_config": {"project_id": "${proj}", "region": "us-central1"}}]}}}
EOF
  done
  deploy_dry_run() {
    MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
      make --no-print-directory deploy ENV=dev REL=190 RELEASE_INDEX_LOCAL_DIR="$mirror" \
        TF_OUTPUTS="$tmp/tf-outputs.json" DRY_RUN=1 "$@" 2>&1
  }

  #    make deploy hands an ambient RELEASE_BUCKET to resolve.sh as ambient, not as --bucket:
  #    one of another project than --tf-outputs is dropped, never fatal and never read.
  : >"$state/gcloud.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" GCLOUD_BIN="$tmp/bin/gcloud" \
    RELEASE_BUCKET=stale-proj-1-dev-hugo-releases \
    make --no-print-directory deploy ENV=dev REL=184 TF_OUTPUTS="$tmp/tf-outputs-projonly.json" NO_IMPERSONATE=1 DRY_RUN=1 \
    >"$tmp/deploy-ambb.out" 2>&1 \
    || { echo "make deploy with a foreign ambient RELEASE_BUCKET failed: $(cat "$tmp/deploy-ambb.out")" >&2; return 1; }
  grep -Fq 'storage buckets describe gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log" \
    && ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    || { echo "make deploy read a foreign ambient RELEASE_BUCKET: $(cat "$state/gcloud.log")" >&2; return 1; }
  grep -Fq 'resolve: ignoring RELEASE_BUCKET gs://stale-proj-1-dev-hugo-releases: not a releases bucket of ' "$tmp/deploy-ambb.out"

  : >"$state/helm.log"
  deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/other-proj.json" >"$tmp/bf-stale.out"
  grep -Fq "skipping $rendered_dir/other-proj.json: Vertex project_id other-proj does not match target project hugo-test-proj" "$tmp/bf-stale.out" \
    || { echo "stale config.rendered.json was not skipped: $(cat "$tmp/bf-stale.out")" >&2; return 1; }
  ! grep -Fq "configJson=$rendered_dir/other-proj.json" "$state/helm.log" \
    || { echo "stale cross-project Bifrost config reached helm" >&2; return 1; }
  grep -Fq "preserving workloads.bifrost.configJson from Helm revision" "$tmp/bf-stale.out"

  : >"$state/helm.log"
  deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/hugo-test-proj.json" >"$tmp/bf-match.out"
  grep -Fq "configJson=$rendered_dir/hugo-test-proj.json" "$state/helm.log" \
    || { echo "matching config.rendered.json was not used: $(cat "$tmp/bf-match.out")" >&2; return 1; }

  : >"$state/helm.log"
  VERTEX_MODELS_FILE="$tmp/vertex-models.json" \
    deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/hugo-test-proj.json" >"$tmp/bf-explicit.out"
  grep -Fq "rendered Vertex Bifrost config from $tmp/vertex-models.json" "$tmp/bf-explicit.out" \
    || { echo "explicit VERTEX_MODELS_FILE did not take precedence: $(cat "$tmp/bf-explicit.out")" >&2; return 1; }
  ! grep -Fq "configJson=$rendered_dir/hugo-test-proj.json" "$state/helm.log" \
    || { echo 'negative check matched: grep -Fq "configJson=$rendered_dir/hugo-test-proj.json" "$state/helm.log"' >&2; return 1; }

  # The default models manifest (VERTEX_MODELS_OUT) is only rendered when its project_id matches.
  sed 's/"project_id": "hugo-test-proj"/"project_id": "other-proj"/' "$tmp/vertex-models.json" >"$tmp/vertex-models-other.json"
  : >"$state/helm.log"
  VERTEX_MODELS_OUT="$tmp/vertex-models-other.json" \
    deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/other-proj.json" >"$tmp/bf-stale-models.out"
  grep -Fq "skipping $tmp/vertex-models-other.json: project_id other-proj does not match target project hugo-test-proj" "$tmp/bf-stale-models.out" \
    || { echo "stale default vertex-models.json was not skipped: $(cat "$tmp/bf-stale-models.out")" >&2; return 1; }
  ! grep -Fq "rendered Vertex Bifrost config from" "$tmp/bf-stale-models.out" \
    || { echo 'negative check matched: grep -Fq "rendered Vertex Bifrost config from" "$tmp/bf-stale-models.out"' >&2; return 1; }
  grep -Fq "preserving workloads.bifrost.configJson from Helm revision" "$tmp/bf-stale-models.out"

  : >"$state/helm.log"
  VERTEX_MODELS_OUT="$tmp/vertex-models.json" \
    deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/other-proj.json" >"$tmp/bf-default-models.out"
  grep -Fq "rendered Vertex Bifrost config from $tmp/vertex-models.json" "$tmp/bf-default-models.out" \
    || { echo "matching default vertex-models.json was not rendered: $(cat "$tmp/bf-default-models.out")" >&2; return 1; }

  # An unusable default manifest (bad JSON, no enabled model, or one that fails to render)
  # falls back to the live configJson; an explicit VERTEX_MODELS_FILE that fails still errors.
  printf '{"project_id": "hugo-test-proj", "models": [' >"$tmp/vertex-models-broken.json"
  printf '{"project_id": "hugo-test-proj", "models": [{"model": "gemini-2.5-pro", "region": "us-central1", "status": "disabled"}]}\n' \
    >"$tmp/vertex-models-none.json"
  printf '{"project_id": "hugo-test-proj", "models": [{"model": "gemini-2.5-pro", "region": "", "status": "enabled"}]}\n' \
    >"$tmp/vertex-models-unrenderable.json"
  local bad reason
  for bad in broken:"not valid JSON" none:"no enabled models" unrenderable:"render failed"; do
    reason="${bad#*:}"
    bad="${bad%%:*}"
    : >"$state/helm.log"
    VERTEX_MODELS_OUT="$tmp/vertex-models-${bad}.json" \
      deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/other-proj.json" >"$tmp/bf-${bad}.out" \
      || { echo "unusable default models (${bad}) aborted deploy: $(cat "$tmp/bf-${bad}.out")" >&2; return 1; }
    grep -Fq "skipping $tmp/vertex-models-${bad}.json: ${reason}" "$tmp/bf-${bad}.out" \
      || { echo "default models (${bad}) not skipped with '${reason}': $(cat "$tmp/bf-${bad}.out")" >&2; return 1; }
    grep -Fq "preserving workloads.bifrost.configJson from Helm revision" "$tmp/bf-${bad}.out"
  done
  local explicit_rc=0
  deploy_dry_run VERTEX_MODELS_FILE="$tmp/vertex-models-unrenderable.json" >"$tmp/bf-explicit-bad.out" || explicit_rc=$?
  [ "$explicit_rc" -ne 0 ] || { echo "explicit unrenderable VERTEX_MODELS_FILE did not fail" >&2; return 1; }
  grep -Fq "error: failed to render Bifrost config from VERTEX_MODELS_FILE $tmp/vertex-models-unrenderable.json" "$tmp/bf-explicit-bad.out"

  # An explicit VERTEX_MODELS_FILE that is missing or unreadable fails before Helm is called.
  local missing
  for missing in "$tmp/no-such-vertex-models.json" "$tmp/rendered"; do
    explicit_rc=0
    : >"$state/helm.log"
    deploy_dry_run VERTEX_MODELS_FILE="$missing" >"$tmp/bf-explicit-missing.out" || explicit_rc=$?
    [ "$explicit_rc" -ne 0 ] || { echo "explicit unreadable VERTEX_MODELS_FILE ($missing) did not fail" >&2; return 1; }
    grep -Fq "error: VERTEX_MODELS_FILE not found or not readable: $missing" "$tmp/bf-explicit-missing.out" \
      || { echo "missing VERTEX_MODELS_FILE error not reported: $(cat "$tmp/bf-explicit-missing.out")" >&2; return 1; }
    ! grep -q '^upgrade ' "$state/helm.log" || { echo "helm upgrade ran with a missing VERTEX_MODELS_FILE" >&2; return 1; }
  done

  # A rendered config with no Vertex keys, or a key without project_id, is never reused.
  printf '{"providers": {"vertex": {"keys": []}}}\n' >"$rendered_dir/empty-keys.json"
  printf '{"providers": {"vertex": {"keys": [{"name": "vertex", "vertex_key_config": {"region": "us-central1"}}]}}}\n' \
    >"$rendered_dir/no-project.json"
  : >"$state/helm.log"
  deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/empty-keys.json" >"$tmp/bf-empty.out"
  grep -Fq "skipping $rendered_dir/empty-keys.json: no providers.vertex.keys" "$tmp/bf-empty.out" \
    || { echo "keyless config.rendered.json was not skipped: $(cat "$tmp/bf-empty.out")" >&2; return 1; }
  ! grep -Fq "configJson=$rendered_dir/empty-keys.json" "$state/helm.log" || return 1
  grep -Fq "preserving workloads.bifrost.configJson from Helm revision" "$tmp/bf-empty.out"
  : >"$state/helm.log"
  deploy_dry_run BIFROST_RENDERED_CONFIG="$rendered_dir/no-project.json" >"$tmp/bf-noproj-key.out"
  grep -Fq "skipping $rendered_dir/no-project.json: Vertex project_id <unset> does not match target project hugo-test-proj" "$tmp/bf-noproj-key.out" \
    || { echo "project-less Vertex key was not skipped: $(cat "$tmp/bf-noproj-key.out")" >&2; return 1; }
  ! grep -Fq "configJson=$rendered_dir/no-project.json" "$state/helm.log" || return 1

  # --namespace reaches the rendered values, not just helm's --namespace flag.
  local ns_tmp="$tmp/ns-values"
  mkdir -p "$ns_tmp"
  : >"$state/helm.log"
  TMPDIR="$ns_tmp" MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
    bash scripts/deploy/deploy.sh --env dev --rel 190 --local-dir "$mirror" --tf-outputs "$tmp/tf-outputs.json" \
      --namespace hugo-canary --dry-run >"$tmp/ns.out" 2>&1
  grep -Eq '^upgrade --install hugo .* --namespace hugo-canary .*--dry-run' "$state/helm.log" \
    || { echo "helm dry-run did not target hugo-canary: $(cat "$state/helm.log")" >&2; return 1; }
  grep -Fq 'deploy: dry-run helm upgrade --install hugo (hugo-canary)' "$tmp/ns.out"
  python3 - "$state/values-dry-run.yaml" <<'PY'
import sys
block, seen = None, {}
for line in open(sys.argv[1], encoding="utf-8"):
    line = line.rstrip("\n")
    if line and not line.startswith(" "):
        block = line[:-1] if line.endswith(":") else None
    elif block in ("global", "namespaces") and line.startswith("  ") and not line.startswith("   "):
        key, _, val = line.strip().partition(":")
        seen[f"{block}.{key}"] = val.strip()
assert seen.get("global.namespace") == '"hugo-canary"', seen
assert seen.get("namespaces.app") == '"hugo-canary"', seen
assert seen.get("namespaces.system") == '"hugo-system"', seen
PY

  # Without a top-level project_id in the Terraform outputs, the guard still knows the target
  # project from values.yaml's global.gcpProjectId.
  python3 - "$tmp/tf-outputs.json" "$tmp/tf-outputs-noproj.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc.pop("project_id", None)
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  : >"$state/helm.log"
  deploy_dry_run TF_OUTPUTS="$tmp/tf-outputs-noproj.json" BIFROST_RENDERED_CONFIG="$rendered_dir/other-proj.json" \
    VERTEX_MODELS_OUT="$tmp/vertex-models-none.json" >"$tmp/bf-noproj.out"
  grep -Fq "skipping $rendered_dir/other-proj.json: Vertex project_id other-proj does not match target project hugo-test-proj" "$tmp/bf-noproj.out" \
    || { echo "cross-project guard skipped without a top-level project_id: $(cat "$tmp/bf-noproj.out")" >&2; return 1; }
  ! grep -Fq "configJson=$rendered_dir/other-proj.json" "$state/helm.log" \
    || { echo 'negative check matched: grep -Fq "configJson=$rendered_dir/other-proj.json" "$state/helm.log"' >&2; return 1; }
}

# ==============================================================================
# AC2: Deploying a commit hash that was never built exits 2 with exact message
# `not built: run make images PUSH=1 at <hash>` and changes nothing.
# ==============================================================================
test_AC2_unbuilt_hash_exits_2_and_changes_nothing() {
  local tmp
  tmp="$(mktemp -d)"
  trap "rm -rf '$tmp'" EXIT

  local mirror="$tmp/mirror"
  local state="$tmp/state"
  mkdir -p "$mirror" "$state" "$tmp/bin"

  write_release_json "$tmp/release-184.json" 184 "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678" "a"
  write_tf_outputs_json "$tmp/tf-outputs.json" "dev"
  bash scripts/release/index.sh --file "$tmp/release-184.json" --local-dir "$mirror" >/dev/null

  create_mock_helm "$tmp/bin/helm"
  create_mock_kubectl "$tmp/bin/kubectl"

  # 1. Unbuilt commit hash via make deploy -> exit 2, exact error message, zero helm/kubectl calls.
  local unbuilt_hash="deadbeef1"
  local rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy \
      ENV=dev \
      REL="$unbuilt_hash" \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" \
      >"$tmp/ac2.out" 2>"$tmp/ac2.err"
  rc=$?
  set -e

  # GNU Make wraps recipe non-zero exits as exit 2; also verify deploy.sh directly exits 2!
  [ "$rc" -ne 0 ] || { echo "expected non-zero from make deploy for unbuilt hash" >&2; return 1; }
  grep -Fq "not built: run make images PUSH=1 at ${unbuilt_hash}" "$tmp/ac2.err" \
    || { echo "missing exact AC-2 message in stderr: $(cat "$tmp/ac2.err")" >&2; return 1; }
  [ ! -e "$state/helm.log" ] || { echo "helm was invoked despite unbuilt hash!" >&2; return 1; }
  [ ! -e "$state/kubectl.log" ] || { echo "kubectl was invoked despite unbuilt hash!" >&2; return 1; }

  # 2. Verify deploy.sh and resolve.sh directly return exact exit code 2 (not 1).
  rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    bash scripts/deploy/deploy.sh \
      --env dev \
      --rel "$unbuilt_hash" \
      --local-dir "$mirror" \
      --tf-outputs "$tmp/tf-outputs.json" \
      >"$tmp/ac2-direct.out" 2>"$tmp/ac2-direct.err"
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || { echo "expected deploy.sh exit 2 for unbuilt hash, got $rc" >&2; return 1; }
  grep -Fq "not built: run make images PUSH=1 at ${unbuilt_hash}" "$tmp/ac2-direct.err"
  [ ! -e "$state/helm.log" ] || { echo "helm was invoked during direct deploy.sh unbuilt test!" >&2; return 1; }

  # 3. Also test unbuilt build number and unbuilt 5-part version via resolve.sh (exact exit 2).
  rc=0
  set +e
  bash scripts/deploy/resolve.sh --rel 999 --local-dir "$mirror" >/dev/null 2>"$tmp/ac2-build.err"
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || { echo "expected exit 2 for unbuilt build 999, got $rc" >&2; return 1; }
  grep -Fq "not built: run make images PUSH=1 at 999" "$tmp/ac2-build.err"

  rc=0
  set +e
  bash scripts/deploy/resolve.sh --rel "0.1.0.999.cafebabe1" --local-dir "$mirror" >/dev/null 2>"$tmp/ac2-ver.err"
  rc=$?
  set -e
  [ "$rc" -eq 2 ] || { echo "expected exit 2 for unbuilt version, got $rc" >&2; return 1; }
  grep -Fq "not built: run make images PUSH=1 at cafebabe1" "$tmp/ac2-ver.err"

  # 4. The same contract against the releases bucket (mocked `gcloud storage`): every unbuilt
  #    selector exits 2 with the exact message, and deploy.sh never reaches Helm.
  create_mock_gcloud_releases "$tmp/bin/gcloud" "$mirror" "hugo-test-proj-dev-hugo-releases" "$state/gcloud.log"
  local sel hint
  for sel in "${unbuilt_hash}:${unbuilt_hash}" "999:999" "0.1.0.999.cafebabe1:cafebabe1"; do
    hint="${sel##*:}"
    sel="${sel%:*}"
    rc=0
    GCLOUD_BIN="$tmp/bin/gcloud" bash scripts/deploy/resolve.sh --rel "$sel" \
      --tf-outputs "$tmp/tf-outputs.json" >/dev/null 2>"$tmp/ac2-gcs.err" || rc=$?
    [ "$rc" -eq 2 ] || { echo "expected GCS exit 2 for unbuilt ${sel}, got $rc: $(cat "$tmp/ac2-gcs.err")" >&2; return 1; }
    grep -Fq "not built: run make images PUSH=1 at ${hint}" "$tmp/ac2-gcs.err"
  done
  grep -Fq 'storage buckets describe gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud.log"
  rc=0
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" GCLOUD_BIN="$tmp/bin/gcloud" \
    bash scripts/deploy/deploy.sh --env dev --rel "$unbuilt_hash" --bucket "hugo-test-proj-dev-hugo-releases" \
      --tf-outputs "$tmp/tf-outputs.json" >/dev/null 2>"$tmp/ac2-gcs-deploy.err" || rc=$?
  [ "$rc" -eq 2 ] || { echo "expected deploy.sh GCS exit 2 for unbuilt hash, got $rc" >&2; return 1; }
  grep -Fq "not built: run make images PUSH=1 at ${unbuilt_hash}" "$tmp/ac2-gcs-deploy.err"
  [ ! -e "$state/helm.log" ] || { echo "helm was invoked for an unbuilt GCS release" >&2; return 1; }

  # 5. Short hashes: two indexed releases under one 7-char prefix are ambiguous (exit 1); one
  #    indexed release sharing the prefix of an unbuilt local commit is not that commit (exit 2).
  local amb="$tmp/mirror-amb"
  mkdir -p "$amb"
  write_release_json "$tmp/release-amb1.json" 201 "abcdef1111111111111111111111111111111111" "a"
  write_release_json "$tmp/release-amb2.json" 202 "abcdef1222222222222222222222222222222222" "b"
  bash scripts/release/index.sh --file "$tmp/release-amb1.json" --local-dir "$amb" >/dev/null
  bash scripts/release/index.sh --file "$tmp/release-amb2.json" --local-dir "$amb" >/dev/null
  rc=0
  bash scripts/deploy/resolve.sh --rel abcdef1 --local-dir "$amb" --print-version >/dev/null 2>"$tmp/ac2-amb.err" || rc=$?
  [ "$rc" -eq 1 ] || { echo "ambiguous short hash exited ${rc}: $(cat "$tmp/ac2-amb.err")" >&2; return 1; }
  grep -Fq "ambiguous short hash abcdef1 matches multiple releases" "$tmp/ac2-amb.err"
  local head_sha local_short indexed_hash
  head_sha="$(git -C "$REPO_ROOT" rev-parse HEAD)"
  local_short="${head_sha:0:7}"
  indexed_hash="${local_short}$(printf '%s' "${head_sha:7}" | tr '0-9a-f' '1-9a-f0')"
  if [ "$(git -C "$REPO_ROOT" rev-parse --disambiguate="$local_short" | wc -l)" -eq 1 ]; then
    local unb="$tmp/mirror-unbuilt-local"
    mkdir -p "$unb"
    write_release_json "$tmp/release-near.json" 203 "$indexed_hash" "a"
    bash scripts/release/index.sh --file "$tmp/release-near.json" --local-dir "$unb" >/dev/null
    rc=0
    bash scripts/deploy/resolve.sh --rel "$local_short" --local-dir "$unb" --print-version >/dev/null 2>"$tmp/ac2-near.err" || rc=$?
    [ "$rc" -eq 2 ] || { echo "unbuilt local commit resolved to another indexed release (exit ${rc}): $(cat "$tmp/ac2-near.err")" >&2; return 1; }
    grep -Fq "not built: run make images PUSH=1 at ${head_sha:0:9}" "$tmp/ac2-near.err"
    [ "$(bash scripts/deploy/resolve.sh --rel "${indexed_hash:0:9}" --local-dir "$unb" --print-version)" = "0.1.0.203.${indexed_hash:0:9}" ]
  fi

  #    A 10+ char hash names one commit: the indexed release sharing its first 9 chars but
  #    built from another commit is not it (exit 2), for full hashes too.
  local twin="$tmp/mirror-twin"
  mkdir -p "$twin"
  write_release_json "$tmp/release-twin.json" 204 "abcdef1234444444444444444444444444444444" "a"
  bash scripts/release/index.sh --file "$tmp/release-twin.json" --local-dir "$twin" >/dev/null
  for sel in abcdef1235 abcdef1235555555555555555555555555555555; do
    rc=0
    bash scripts/deploy/resolve.sh --rel "$sel" --local-dir "$twin" --print-version >/dev/null 2>"$tmp/ac2-twin.err" || rc=$?
    [ "$rc" -eq 2 ] || { echo "hash ${sel} resolved to another commit's release (exit ${rc}): $(cat "$tmp/ac2-twin.err")" >&2; return 1; }
    grep -Fq "not built: run make images PUSH=1 at" "$tmp/ac2-twin.err"
  done
  [ "$(bash scripts/deploy/resolve.sh --rel abcdef12344 --local-dir "$twin" --print-version)" = "0.1.0.204.abcdef123" ]

  # 6. A release.json that exists but disagrees with its path or pointer is corrupt (exit 1);
  #    only a missing pointer or manifest is "not built" (exit 2).
  local corrupt="$tmp/mirror-corrupt"
  cp -R "$mirror" "$corrupt"
  write_release_json "$tmp/release-190.json" 190 "f9e8d7c6b5a4938271605f4e3d2c1b0a98765432" "b"
  cp "$tmp/release-190.json" "$corrupt/releases/0.1.0.184.a1b2c3d4e/release.json"
  for sel in 184 latest a1b2c3d4e 0.1.0.184.a1b2c3d4e; do
    rc=0
    bash scripts/deploy/resolve.sh --rel "$sel" --local-dir "$corrupt" --print-version >/dev/null 2>"$tmp/ac2-corrupt.err" || rc=$?
    [ "$rc" -eq 1 ] || { echo "corrupt manifest for ${sel} exited ${rc}: $(cat "$tmp/ac2-corrupt.err")" >&2; return 1; }
    grep -Fq "corrupt release" "$tmp/ac2-corrupt.err"
  done
  rm -f "$corrupt/releases/0.1.0.184.a1b2c3d4e/release.json"
  rc=0
  bash scripts/deploy/resolve.sh --rel 184 --local-dir "$corrupt" --print-version >/dev/null 2>"$tmp/ac2-missing.err" || rc=$?
  [ "$rc" -eq 2 ] || { echo "missing manifest exited ${rc}" >&2; return 1; }

  # 7. An explicitly given Terraform outputs file that is missing (2) or malformed (1) fails closed.
  rc=0
  bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-outputs "$tmp/no-such-outputs.json" --print-version \
    >/dev/null 2>"$tmp/ac2-tfo-missing.err" || rc=$?
  [ "$rc" -eq 2 ] || { echo "missing --tf-outputs exited ${rc}" >&2; return 1; }
  grep -Fq "does not exist or is unreadable" "$tmp/ac2-tfo-missing.err"
  #    deploy.sh stops on it in every mode (2), before resolving, even with --local-dir, and
  #    resolve.sh rejects an invalid PROJECT the same way.
  rc=0
  HELM_BIN=/nonexistent/helm bash scripts/deploy/deploy.sh --env dev --rel 184 --local-dir "$corrupt" \
    --tf-outputs "$tmp/no-such-outputs.json" >/dev/null 2>"$tmp/ac2-deploy-tfo.err" || rc=$?
  [ "$rc" -eq 2 ] && grep -Fxq "error: --tf-outputs file not readable: $tmp/no-such-outputs.json" "$tmp/ac2-deploy-tfo.err" \
    || { echo "deploy.sh with a missing --tf-outputs exited ${rc}: $(cat "$tmp/ac2-deploy-tfo.err")" >&2; return 1; }
  rc=0
  PROJECT=Bad_Project bash scripts/deploy/resolve.sh --rel 184 --local-dir "$corrupt" --print-version \
    >/dev/null 2>"$tmp/ac2-badproj.err" || rc=$?
  [ "$rc" -eq 2 ] && grep -Fxq "error: invalid PROJECT 'Bad_Project'" "$tmp/ac2-badproj.err" \
    || { echo "resolve.sh with an invalid PROJECT exited ${rc}: $(cat "$tmp/ac2-badproj.err")" >&2; return 1; }
  printf '{"releases_bucket_name": ' >"$tmp/bad-outputs.json"
  rc=0
  TF_OUTPUTS="$tmp/bad-outputs.json" bash scripts/deploy/resolve.sh --rel 184 --env dev --print-version \
    >/dev/null 2>"$tmp/ac2-tfo-bad.err" || rc=$?
  [ "$rc" -eq 1 ] || { echo "malformed TF_OUTPUTS exited ${rc}" >&2; return 1; }
  grep -Fq "is not a valid JSON object" "$tmp/ac2-tfo-bad.err"

  # 8. Bugbot v13. A 7- or 8-char REL of an unbuilt local commit sharing all 9 indexed chars
  #    with a built release is still not built: full commits are compared.
  if [ "$(git -C "$REPO_ROOT" rev-parse --disambiguate="${head_sha:0:7}" | wc -l)" -eq 1 ]; then
    local near9="$tmp/mirror-near9" near9_hash
    near9_hash="${head_sha:0:9}$(printf '%s' "${head_sha:9}" | tr '0-9a-f' '1-9a-f0')"
    mkdir -p "$near9"
    write_release_json "$tmp/release-near9.json" 205 "$near9_hash" "a"
    bash scripts/release/index.sh --file "$tmp/release-near9.json" --local-dir "$near9" >/dev/null
    local near9_len
    for near9_len in 7 8; do
      rc=0
      bash scripts/deploy/resolve.sh --rel "${head_sha:0:$near9_len}" --local-dir "$near9" --print-version \
        >/dev/null 2>"$tmp/ac2-near9.err" || rc=$?
      [ "$rc" -eq 2 ] || { echo "${near9_len}-char REL of an unbuilt local commit resolved (exit ${rc}): $(cat "$tmp/ac2-near9.err")" >&2; return 1; }
      grep -Fq "not built: run make images PUSH=1 at ${head_sha:0:9}" "$tmp/ac2-near9.err"
    done
  fi

  #    A by-hash pointer carrying only `release` is checked against its release.json commit:
  #    another commit under the same 9 chars is not built (2), another prefix is corrupt (1).
  local minptr="$tmp/mirror-minptr"
  mkdir -p "$minptr"
  write_release_json "$tmp/release-minptr.json" 206 "abcdef1234444444444444444444444444444444" "a"
  bash scripts/release/index.sh --file "$tmp/release-minptr.json" --local-dir "$minptr" >/dev/null
  printf '%s\n' '{"release": "releases/0.1.0.206.abcdef123/release.json"}' >"$minptr/releases/by-hash/abcdef123"
  rc=0
  bash scripts/deploy/resolve.sh --rel abcdef1235 --local-dir "$minptr" --print-version >/dev/null 2>"$tmp/ac2-minptr.err" || rc=$?
  [ "$rc" -eq 2 ] || { echo "minimal pointer resolved another commit (exit ${rc}): $(cat "$tmp/ac2-minptr.err")" >&2; return 1; }
  [ "$(bash scripts/deploy/resolve.sh --rel abcdef12344 --local-dir "$minptr" --print-version)" = "0.1.0.206.abcdef123" ]
  write_release_json "$tmp/release-minptr-other.json" 207 "9999999999999999999999999999999999999999" "b"
  bash scripts/release/index.sh --file "$tmp/release-minptr-other.json" --local-dir "$minptr" >/dev/null
  printf '%s\n' '{"version": "0.1.0.207.999999999"}' >"$minptr/releases/by-hash/abcdef123"
  rc=0
  bash scripts/deploy/resolve.sh --rel abcdef1235 --local-dir "$minptr" --print-version >/dev/null 2>"$tmp/ac2-minptr.err" || rc=$?
  [ "$rc" -eq 1 ] || { echo "pointer to an unrelated commit exited ${rc}: $(cat "$tmp/ac2-minptr.err")" >&2; return 1; }
  grep -Fq "corrupt release index" "$tmp/ac2-minptr.err"

  #    The release.json a minimal pointer names is read under `if`, where errexit is off: a
  #    storage failure other than not-found (403 here, once) stops the run with exit 1 instead
  #    of passing as "no commit" and resolving on a later, successful read.
  local minptr_gcs="$tmp/mirror-minptr-gcs"
  mkdir -p "$minptr_gcs"
  bash scripts/release/index.sh --file "$tmp/release-minptr.json" --local-dir "$minptr_gcs" >/dev/null
  printf '%s\n' '{"release": "releases/0.1.0.206.abcdef123/release.json"}' >"$minptr_gcs/releases/by-hash/abcdef123"
  create_mock_gcloud_releases "$tmp/bin/gcloud-minptr" "$minptr_gcs" "hugo-test-proj-dev-hugo-releases" "$state/gcloud-minptr.log"
  cat >"$tmp/bin/gcloud-403" <<EOF
#!/usr/bin/env bash
if [[ " \$* " == *" storage cat gs://hugo-test-proj-dev-hugo-releases/releases/0.1.0.206.abcdef123/release.json "* ]] \\
  && [ ! -e "$tmp/gcloud-403.once" ]; then
  : >"$tmp/gcloud-403.once"
  echo "ERROR: HTTPError 403: caller does not have storage.objects.get access" >&2
  exit 1
fi
exec "$tmp/bin/gcloud-minptr" "\$@"
EOF
  chmod +x "$tmp/bin/gcloud-403"
  local ptr_rel
  for ptr_rel in abcdef12344 abcdef1; do
    rm -f "$tmp/gcloud-403.once"
    rc=0
    GCLOUD_BIN="$tmp/bin/gcloud-403" bash scripts/deploy/resolve.sh --rel "$ptr_rel" \
      --bucket hugo-test-proj-dev-hugo-releases --no-impersonate --print-version >/dev/null 2>"$tmp/ac2-ptr403.err" || rc=$?
    [ "$rc" -eq 1 ] || { echo "REL ${ptr_rel} with a failed pointer release.json read exited ${rc}: $(cat "$tmp/ac2-ptr403.err")" >&2; return 1; }
    grep -Fq "failed to read gs://hugo-test-proj-dev-hugo-releases/releases/0.1.0.206.abcdef123/release.json" "$tmp/ac2-ptr403.err"
  done

  #    Outputs naming neither a project nor a bucket leave discovery to TF_DIR's backend.hcl.
  printf '%s\n' '{"edge_hosts": {"sensitive": false, "type": "map", "value": {"app": "app.dev.example.test"}}}' >"$tmp/tf-edge-only.json"
  mkdir -p "$tmp/partial-env/dev"
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\n' >"$tmp/partial-env/dev/backend.hcl"
  [ "$(TF_BIN=/nonexistent/terraform GCLOUD_BIN="$tmp/bin/gcloud" bash scripts/deploy/resolve.sh --rel 184 --env dev \
    --tf-outputs "$tmp/tf-edge-only.json" --tf-dir "$tmp/partial-env/dev" --print-version 2>"$tmp/ac2-partial.err")" \
    = "0.1.0.184.a1b2c3d4e" ] \
    || { echo "outputs without project or bucket blocked TF_DIR discovery: $(cat "$tmp/ac2-partial.err")" >&2; return 1; }

  #    The TF_DIR probe never impersonates an SA this run already is.
  mkdir -p "$tmp/probe-env/dev"
  cat >"$tmp/bin/tf-probe" <<EOF
#!/usr/bin/env bash
printf 'SA=%s ARGS=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >>"$state/tf-probe.log"
case " \$* " in
  *" project_id "*) printf 'hugo-test-proj' ;;
  *" releases_bucket_name "*) printf 'hugo-test-proj-dev-hugo-releases' ;;
esac
exit 0
EOF
  chmod +x "$tmp/bin/tf-probe"
  local probe_sa="hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
  rm -f "$state/tf-probe.log"
  [ "$(IMPERSONATE_SA="$probe_sa" GCP_SERVICE_ACCOUNT="$probe_sa" TF_BIN="$tmp/bin/tf-probe" GCLOUD_BIN="$tmp/bin/gcloud" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$tmp/probe-env/dev" --print-version 2>"$tmp/ac2-probe.err")" \
    = "0.1.0.184.a1b2c3d4e" ] || { echo "probe case did not resolve: $(cat "$tmp/ac2-probe.err")" >&2; return 1; }
  grep -q 'output -raw project_id' "$state/tf-probe.log"
  ! grep -q "^SA=${probe_sa}" "$state/tf-probe.log" \
    || { echo "the TF_DIR probe impersonated the active identity: $(cat "$state/tf-probe.log")" >&2; return 1; }

  #    Ambient CLOUDSDK_CORE_PROJECT / GOOGLE_CLOUD_PROJECT reach gcloud only when they name
  #    the resolved project.
  cat >"$tmp/bin/gcloud-projenv" <<EOF
#!/usr/bin/env bash
printf 'CORE=%s CLOUD=%s\n' "\${CLOUDSDK_CORE_PROJECT:-}" "\${GOOGLE_CLOUD_PROJECT:-}" >>"$state/gcloud-projenv.log"
exec "$tmp/bin/gcloud" "\$@"
EOF
  chmod +x "$tmp/bin/gcloud-projenv"
  rm -f "$state/gcloud-projenv.log"
  PROJECT=hugo-test-proj CLOUDSDK_CORE_PROJECT=other-proj-123 GOOGLE_CLOUD_PROJECT=other-proj-123 GCLOUD_BIN="$tmp/bin/gcloud-projenv" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --bucket hugo-test-proj-dev-hugo-releases --no-impersonate --print-version >/dev/null
  [ "$(sort -u "$state/gcloud-projenv.log")" = "CORE= CLOUD=" ] \
    || { echo "another project's ambient project variables reached gcloud: $(sort -u "$state/gcloud-projenv.log")" >&2; return 1; }
  rm -f "$state/gcloud-projenv.log"
  PROJECT=hugo-test-proj CLOUDSDK_CORE_PROJECT=hugo-test-proj GCLOUD_BIN="$tmp/bin/gcloud-projenv" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --bucket hugo-test-proj-dev-hugo-releases --no-impersonate --print-version >/dev/null
  [ "$(sort -u "$state/gcloud-projenv.log")" = "CORE=hugo-test-proj CLOUD=" ]

  #    --bucket alone: a <project>-<env>-hugo-releases name vouches for its project, so an
  #    ambient SA of another project is dropped; any other name vouches for none, so an
  #    unverified ambient SA is dropped too.
  local amb_stale="hugo-installer@stale-proj-1.iam.gserviceaccount.com"
  : >"$state/gcloud.log"
  [ "$(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_stale" GCLOUD_BIN="$tmp/bin/gcloud" bash scripts/deploy/resolve.sh --rel 184 --env dev \
    --tf-dir "$tmp/no-such-env" --bucket hugo-test-proj-dev-hugo-releases --print-version 2>"$tmp/ac2-bucket-anchor.err")" \
    = "0.1.0.184.a1b2c3d4e" ] || { echo "bucket-anchored resolve failed: $(cat "$tmp/ac2-bucket-anchor.err")" >&2; return 1; }
  grep -Fq "ignoring ambient impersonation service account from another project (project hugo-test-proj from the releases bucket name)" \
    "$tmp/ac2-bucket-anchor.err"
  ! grep -q 'impersonate' "$state/gcloud.log" \
    || { echo "an ambient SA of another project reached gcloud: $(cat "$state/gcloud.log")" >&2; return 1; }
  create_mock_gcloud_releases "$tmp/bin/gcloud-custom" "$mirror" "acme-custom-releases" "$state/gcloud-custom.log"
  [ "$(GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_stale" GCLOUD_BIN="$tmp/bin/gcloud-custom" bash scripts/deploy/resolve.sh --rel 184 \
    --tf-dir "$tmp/no-such-env" --bucket gs://acme-custom-releases --print-version 2>"$tmp/ac2-bucket-custom.err")" \
    = "0.1.0.184.a1b2c3d4e" ] || { echo "custom-bucket resolve failed: $(cat "$tmp/ac2-bucket-custom.err")" >&2; return 1; }
  grep -Fq "nothing names the project of gs://acme-custom-releases; ignoring the ambient impersonation service account" \
    "$tmp/ac2-bucket-custom.err"
  ! grep -q 'impersonate' "$state/gcloud-custom.log" \
    || { echo "an unverified ambient SA reached gcloud: $(cat "$state/gcloud-custom.log")" >&2; return 1; }
}

# ==============================================================================
# AC3: When one service fails to reach the target version within the parity
# timeout, the deploy automatically rolls back to the previous release and
# reports both versions. Also verify smoke-failure rollback and `make rollback`.
# ==============================================================================
test_AC3_parity_timeout_rolls_back_and_reports_both_versions() {
  local tmp
  tmp="$(mktemp -d)"
  trap "stop_mock_fleet_server '$tmp/state'; rm -rf '$tmp'" EXIT

  local mirror="$tmp/mirror"
  local state="$tmp/state"
  mkdir -p "$mirror" "$state" "$tmp/bin"
  isolate_host_tools "$tmp"

  local hash184="a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
  local ver184="0.1.0.184.${hash184:0:9}"
  local hash190="f9e8d7c6b5a4938271605f4e3d2c1b0a98765432"
  local ver190="0.1.0.190.${hash190:0:9}"

  write_release_json "$tmp/release-184.json" 184 "$hash184" "a"
  write_release_json "$tmp/release-190.json" 190 "$hash190" "b"
  write_tf_outputs_json "$tmp/tf-outputs.json" "dev"

  bash scripts/release/index.sh --file "$tmp/release-184.json" --local-dir "$mirror" >/dev/null
  bash scripts/release/index.sh --file "$tmp/release-190.json" --local-dir "$mirror" >/dev/null

  create_mock_helm "$tmp/bin/helm"
  create_mock_kubectl "$tmp/bin/kubectl"
  start_mock_fleet_server "$state"
  local port
  port="$(cat "$state/fleet.port")"
  local api_url="http://127.0.0.1:${port}"

  # Step 1: Deploy build 184 cleanly (revision 1).
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=184 \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" \
      API_URL="$api_url" \
      WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 \
      PARITY_POLL_INTERVAL_SEC=1 \
      DEPLOY_SMOKE_CMD="true" \
      >/dev/null

  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ]

  # Step 2: Pin `hugo-cloud-worker` to old version 184 so tier-parity for 190 times out.
  printf 'hugo-cloud-worker:%s\n' "$ver184" >"$state/stuck_service"

  local rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    bash scripts/deploy/deploy.sh \
      --env dev \
      --rel 190 \
      --local-dir "$mirror" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --api-url "$api_url" \
      --web-url "$api_url" \
      --parity-timeout 2 \
      --parity-interval 1 \
      --smoke-cmd "true" \
      >"$tmp/ac3.out" 2>"$tmp/ac3.err"
  rc=$?
  set -e

  [ "$rc" -ne 0 ] || { echo "expected non-zero exit on parity timeout" >&2; return 1; }
  # Verify automatic Helm rollback to revision 1 ran and restored build 184.
  grep -q '^rollback hugo 1 ' "$state/helm.log" \
    || { echo "expected helm rollback to rev 1; log: $(cat "$state/helm.log")" >&2; return 1; }
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ] \
    || { echo "expected rolled-back cluster version $ver184, got $(cat "$state/current_version")" >&2; return 1; }

  # Verify BOTH the failed version and the previous version are reported.
  grep -Fq "$ver190" "$tmp/ac3.err" \
    || { echo "rollback report missing failed version $ver190: $(cat "$tmp/ac3.err")" >&2; return 1; }
  grep -Fq "$ver184" "$tmp/ac3.err" \
    || { echo "rollback report missing previous version $ver184: $(cat "$tmp/ac3.err")" >&2; return 1; }

  # Step 3: Clear stuck service, verify smoke-suite failure ALSO rolls back and reports both versions.
  rm -f "$state/stuck_service"
  rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    bash scripts/deploy/deploy.sh \
      --env dev \
      --rel 190 \
      --local-dir "$mirror" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --api-url "$api_url" \
      --web-url "$api_url" \
      --parity-timeout 5 \
      --parity-interval 1 \
      --smoke-cmd "echo simulated smoke failure >&2; exit 1" \
      >"$tmp/ac3-smoke.out" 2>"$tmp/ac3-smoke.err"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || { echo "expected non-zero exit on smoke failure" >&2; return 1; }
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ]
  grep -Fq "$ver190" "$tmp/ac3-smoke.err" \
    || { echo "smoke-failure report on stderr lacks failed version $ver190: $(cat "$tmp/ac3-smoke.err")" >&2; return 1; }
  grep -Fq "$ver184" "$tmp/ac3-smoke.err" \
    || { echo "smoke-failure report on stderr lacks rollback version $ver184: $(cat "$tmp/ac3-smoke.err")" >&2; return 1; }

  # Step 4: Deploy 190 cleanly, then test standalone `make rollback ENV=dev`.
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=190 \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" \
      API_URL="$api_url" \
      WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=5 \
      PARITY_POLL_INTERVAL_SEC=1 \
      DEPLOY_SMOKE_CMD="true" \
      >/dev/null
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver190" ]

  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev TF_OUTPUTS="$tmp/tf-outputs.json" >"$tmp/rollback.out" 2>&1
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ]
  grep -Fq "$ver190" "$tmp/rollback.out"
  grep -Fq "$ver184" "$tmp/rollback.out"

  # Step 5: Verify inspect_helm_history fails closed (exit 1, NEVER treated as fresh install) on
  # non-missing-release "not found" errors (e.g., gke-gcloud-auth-plugin missing) AND redacts
  # Bearer tokens, ya29 tokens, URL userinfo, and caller e-mails from stderr.
  local prev_log_lines
  prev_log_lines="$(wc -l < "$state/helm.log")"
  rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  MOCK_HELM_HISTORY_ERR='Error: exec plugin: gke-gcloud-auth-plugin: executable file not found in $PATH for alice@acme.test Bearer eyJhbGciOiJSUzI1NiJ9.secret ya29.a0AfB_live_token https://admin:s3cr3t@api.cluster.test' \
    bash scripts/deploy/deploy.sh \
      --env dev \
      --rel 190 \
      --local-dir "$mirror" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --api-url "$api_url" \
      --web-url "$api_url" \
      --smoke-cmd "true" \
      >"$tmp/ac3-hist.out" 2>"$tmp/ac3-hist.err"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || { echo "expected non-zero exit when helm history fails with plugin not found" >&2; return 1; }
  ! tail -n "+$((prev_log_lines + 1))" "$state/helm.log" | grep -q '^upgrade ' \
    || { echo "deploy proceeded to helm upgrade despite broken helm history!" >&2; return 1; }
  ! grep -Fq "alice@acme.test" "$tmp/ac3-hist.err" || { echo "email leaked in deploy.sh stderr" >&2; return 1; }
  ! grep -Fq "eyJhbGciOiJSUzI1NiJ9.secret" "$tmp/ac3-hist.err" || { echo "Bearer token leaked in deploy.sh stderr" >&2; return 1; }
  ! grep -Fq "ya29.a0AfB_live_token" "$tmp/ac3-hist.err" || { echo "ya29 token leaked in deploy.sh stderr" >&2; return 1; }
  ! grep -Fq "admin:s3cr3t" "$tmp/ac3-hist.err" || { echo "URL credentials leaked in deploy.sh stderr" >&2; return 1; }
  grep -Fq "<redacted-email>" "$tmp/ac3-hist.err"
  grep -Fq "<redacted-token>" "$tmp/ac3-hist.err"
  grep -Fq "<redacted-credentials>" "$tmp/ac3-hist.err"
  assert_no_host_tools "$tmp"
}

# ==============================================================================
# AC4: Verify `make deploy ENV=dev REL=latest` runs clean and
# `curl -s .../api/v1/healthz?all=true` reports `allUp` and `allVersionMatch`
# true; also verify `make cloud-up` orchestration & `make cloud-down` guard.
# ==============================================================================
test_AC4_deploy_latest_fleet_parity_and_cloud_lifecycle() {
  local tmp
  tmp="$(mktemp -d)"
  trap "stop_mock_fleet_server '$tmp/state'; rm -rf '$tmp'" EXIT

  local mirror="$tmp/mirror"
  local state="$tmp/state"
  mkdir -p "$mirror" "$state" "$tmp/bin" "$tmp/tf-envs/dev" "$tmp/tf-envs/prod"

  local hash184="a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
  local hash190="f9e8d7c6b5a4938271605f4e3d2c1b0a98765432"
  local ver190="0.1.0.190.${hash190:0:9}"

  write_release_json "$tmp/release-184.json" 184 "$hash184" "a"
  write_release_json "$tmp/release-190.json" 190 "$hash190" "b"
  write_tf_outputs_json "$tmp/tf-outputs.json" "dev"

  bash scripts/release/index.sh --file "$tmp/release-184.json" --local-dir "$mirror" >/dev/null
  bash scripts/release/index.sh --file "$tmp/release-190.json" --local-dir "$mirror" >/dev/null

  create_mock_helm "$tmp/bin/helm"
  create_mock_kubectl "$tmp/bin/kubectl"
  start_mock_fleet_server "$state"
  local port
  port="$(cat "$state/fleet.port")"
  local api_url="http://127.0.0.1:${port}"

  # 0. Verify DRY_RUN=1 resolves & validates Helm manifests without invoking helm upgrade.
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=latest \
      DRY_RUN=1 \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" \
      >"$tmp/dry-run.out"
  grep -Fq "deploy: dry-run succeeded for env=dev version=${ver190}" "$tmp/dry-run.out"
  grep -Eq '^upgrade --install hugo .* --dry-run$' "$state/helm.log"
  [ ! -e "$state/history.json" ] || { echo "dry-run mutated cluster release state!" >&2; return 1; }

  # 1. `make deploy ENV=dev REL=latest`
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=latest \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      TF_OUTPUTS="$tmp/tf-outputs.json" \
      API_URL="$api_url" \
      WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 \
      PARITY_POLL_INTERVAL_SEC=1 \
      DEPLOY_SMOKE_CMD="true" \
      >/dev/null

  # 2. Verify curl /api/v1/healthz?all=true reports allUp && allVersionMatch true for latest (190).
  local health_json
  health_json="$(curl -fsS "${api_url}/api/v1/healthz?all=true")"
  python3 - "$health_json" "$ver190" <<'PY'
import json, sys
doc = json.loads(sys.argv[1])
expected = sys.argv[2]
assert doc["allUp"] is True, f"expected allUp true: {doc}"
assert doc["allVersionMatch"] is True, f"expected allVersionMatch true: {doc}"
assert doc["version"] == expected, f"expected version {expected}, got {doc['version']}"
PY

  # 3. Verify `make cloud-down ENV=prod` refuses without CONFIRM_DESTROY_PROD=YES.
  local prod_rc=0
  set +e
  TF_ENVS_DIR="$tmp/tf-envs" make --no-print-directory cloud-down ENV=prod PROJECT=hugo-test-proj >/dev/null 2>"$tmp/prod-down.err"
  prod_rc=$?
  set -e
  [ "$prod_rc" -ne 0 ] || { echo "expected cloud-down ENV=prod to refuse without CONFIRM_DESTROY_PROD=YES" >&2; return 1; }
  grep -Fq "CONFIRM_DESTROY_PROD=YES" "$tmp/prod-down.err"

  # 4. Verify `make deploy` auto-initializes Terraform backend on a fresh checkout (.terraform/ absent)
  #    when PROJECT and REGION are supplied, before invoking `terraform output -json`.
  cat >"$tmp/bin/terraform" <<EOF
#!/usr/bin/env bash
set -euo pipefail
STATE_DIR="\${MOCK_HELM_STATE_DIR:?}"
printf 'SA=%s PROJECT=%s REGION=%s ARGS=%s\n' \
  "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "\${TF_VAR_project_id:-}" \
  "\${TF_VAR_region:-}" \
  "\$*" >>"\$STATE_DIR/terraform.log"
chdir=""
for a in "\$@"; do
  if [[ "\$a" == -chdir=* ]]; then
    chdir="\${a#-chdir=}"
  fi
done
if [[ " \$* " == *" init "* ]]; then
  mkdir -p "\${chdir}/.terraform"
  python3 - "\${chdir}" "\$@" <<'PYMOCK'
import json, os, sys
chdir, cfg = sys.argv[1], {}
for a in sys.argv[2:]:
    if not a.startswith("-backend-config="):
        continue
    v = a[len("-backend-config="):]
    if "=" in v:
        k, val = v.split("=", 1)
        cfg[k] = val
    elif os.path.isfile(os.path.join(chdir, v)):
        for line in open(os.path.join(chdir, v), encoding="utf-8"):
            if "=" in line:
                k, val = line.split("=", 1)
                cfg[k.strip()] = val.strip().strip('"')
with open(os.path.join(chdir, ".terraform", "terraform.tfstate"), "w", encoding="utf-8") as fh:
    json.dump({"backend": {"type": "gcs", "config": cfg}}, fh)
PYMOCK
  exit 0
fi
if [[ " \$* " == *" output -json"* ]]; then
  cat "${tmp}/tf-outputs.json"
  exit 0
fi
exit 0
EOF
  chmod +x "$tmp/bin/terraform"

  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  TF_BIN="$tmp/bin/terraform" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=latest \
      PROJECT=hugo-test-proj \
      REGION=us-central1 \
      TF_DIR="$tmp/tf-envs/dev" \
      RELEASE_INDEX_LOCAL_DIR="$mirror" \
      API_URL="$api_url" \
      WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 \
      PARITY_POLL_INTERVAL_SEC=1 \
      DEPLOY_SMOKE_CMD="true" \
      >/dev/null

  grep -q 'SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com PROJECT=hugo-test-proj REGION=us-central1.*init -input=false -reconfigure' "$state/terraform.log"
  grep -q 'output -json' "$state/terraform.log"

  # 5. Verify `make cloud-down ENV=dev` fetches hugo-dev-gke credentials into a throwaway
  #    KUBECONFIG, runs helm uninstall against it, then terraform destroy impersonating hugo-installer.
  cat >"$tmp/bin/gcloud-gke" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf 'KUBECONFIG=%s ARGS=%s\n' "\${KUBECONFIG:-}" "\$*" >>"${state}/gcloud-gke.log"
case "\$*" in
  *"config get-value account"*) exit 0 ;;
  *"container clusters get-credentials"*)
    if [ "\${MOCK_NO_CLUSTER:-0}" = "1" ]; then
      echo "ERROR: (gcloud.container.clusters.get-credentials) NOT_FOUND: cluster hugo-dev-gke" >&2
      exit 1
    fi
    printf 'apiVersion: v1\nkind: Config\ncurrent-context: gke_hugo-test-proj_us-central1_hugo-dev-gke\n' >"\${KUBECONFIG:?}"
    exit 0
    ;;
esac
exit 1
EOF
  chmod +x "$tmp/bin/gcloud-gke"
  local user_kc="$tmp/user-kubeconfig"
  printf 'current-context: someone-elses-cluster\n' >"$user_kc"

  : >"$state/helm.log"
  : >"$state/terraform.log"
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  TF_BIN="$tmp/bin/terraform" \
  GCLOUD_BIN="$tmp/bin/gcloud-gke" \
  KUBECONFIG="$user_kc" \
  TF_ENVS_DIR="$tmp/tf-envs" \
    make --no-print-directory cloud-down ENV=dev PROJECT=hugo-test-proj >/dev/null

  grep -q '^uninstall hugo -n hugo' "$state/helm.log"
  grep -Fq 'ARGS=container clusters get-credentials hugo-dev-gke --project hugo-test-proj --region us-central1 --impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com' "$state/gcloud-gke.log" \
    || { echo "cloud-down did not fetch hugo-dev-gke credentials: $(cat "$state/gcloud-gke.log")" >&2; return 1; }
  local kc_line kc_path
  kc_line="$(grep '^uninstall-kubeconfig=' "$state/helm.log")"
  kc_path="${kc_line#uninstall-kubeconfig=}"
  kc_path="${kc_path% (*}"
  [ -n "$kc_path" ] && [ "$kc_path" != "$user_kc" ] || { echo "helm uninstall used the caller's KUBECONFIG: $kc_line" >&2; return 1; }
  [[ "$kc_line" == *"(present)" ]] || { echo "helm uninstall ran without the fetched credentials: $kc_line" >&2; return 1; }
  [ ! -e "$kc_path" ] || { echo "temporary KUBECONFIG $kc_path was not removed" >&2; return 1; }
  grep -Fq 'current-context: someone-elses-cluster' "$user_kc"
  grep -q '^SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com PROJECT=hugo-test-proj .*destroy -input=false -auto-approve' "$state/terraform.log" \
    || { echo "cloud-down did not destroy as hugo-test-proj's installer: $(cat "$state/terraform.log")" >&2; return 1; }

  # 5b. With the cluster already gone, cloud-down skips helm uninstall and still destroys.
  : >"$state/helm.log"
  : >"$state/terraform.log"
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  TF_BIN="$tmp/bin/terraform" \
  GCLOUD_BIN="$tmp/bin/gcloud-gke" \
  MOCK_NO_CLUSTER=1 \
  TF_ENVS_DIR="$tmp/tf-envs" \
    make --no-print-directory cloud-down ENV=dev PROJECT=hugo-test-proj >/dev/null 2>"$tmp/down-nocluster.err"
  grep -Fq 'note: cluster hugo-dev-gke not reachable in hugo-test-proj/us-central1; skipping helm uninstall' "$tmp/down-nocluster.err"
  ! grep -q '^uninstall ' "$state/helm.log" || { echo "helm uninstall ran without a cluster" >&2; return 1; }
  grep -q 'destroy -input=false -auto-approve' "$state/terraform.log"
}

# ==============================================================================
# AC5: Workflow safety & clean-checkout lint checks:
#   - .github/workflows/deploy.yml is strictly workflow_dispatch only (no push/PR)
#   - untrusted inputs never interpolated inside `run:` shell blocks
#   - all deploy scripts pass `bash -n` and are executable
#   - `make help` exposes deploy, rollback, cloud-up, cloud-down with no warnings
# ==============================================================================
test_AC5_workflow_safety_and_clean_checkout_contracts() {
  local tmp
  tmp="$(mktemp -d)"
  trap "rm -rf '$tmp'" EXIT

  # 1. Verify scripts exist, are executable, and pass bash -n.
  for s in scripts/deploy/impersonation.sh scripts/deploy/cloud_ready.sh scripts/deploy/resolve.sh scripts/deploy/deploy.sh tests/infra/resolve_test.sh; do
    [ -x "$s" ] || { echo "expected executable script: $s" >&2; return 1; }
    bash -n "$s"
  done

  # 2. Verify .github/workflows/deploy.yml structure and script-injection safety, with
  #    PyYAML when installed and with the stdlib block-YAML fallback (PyYAML blocked).
  local wf_check="$tmp/check_deploy_yml.py"
  cat >"$wf_check" <<'PY'
import json, re, sys

path = sys.argv[1]
text = open(path, encoding="utf-8").read()


def parse_scalar(raw):
    val = raw.strip()
    if len(val) >= 2 and val[0] == val[-1] == "'":
        return val[1:-1].replace("''", "'")
    if len(val) >= 2 and val[0] == val[-1] == '"':
        return json.loads(val)
    val = re.sub(r"\s+#.*$", "", val)
    if val in ("", "~", "null"):
        return None
    if val in ("true", "True"):
        return True
    if val in ("false", "False"):
        return False
    if val == "{}":
        return {}
    if val == "[]":
        return []
    if re.fullmatch(r"-?[0-9]+", val):
        return int(val)
    return val


def load_block_yaml(src):
    """Stdlib parser for the block-style YAML subset GitHub workflows use."""
    lines = src.splitlines()

    def indent_of(line):
        return len(line) - len(line.lstrip(" "))

    def skip(i):
        while i < len(lines) and (not lines[i].strip() or lines[i].lstrip().startswith("#")):
            i += 1
        return i

    def block_scalar(i, parent_indent, style):
        body = []
        while i < len(lines) and (not lines[i].strip() or indent_of(lines[i]) > parent_indent):
            body.append(lines[i])
            i += 1
        while body and not body[-1].strip():
            body.pop()
        cut = min((indent_of(b) for b in body if b.strip()), default=0)
        body = [b[cut:] for b in body]
        out = "\n".join(body) if style.startswith("|") else " ".join(b.strip() for b in body)
        if not style.endswith("-") and body:
            out += "\n"
        return out, i

    def parse_node(i, indent):
        i = skip(i)
        if i < len(lines) and lines[i].lstrip().startswith("- ") or (i < len(lines) and lines[i].strip() == "-"):
            return parse_list(i, indent)
        return parse_map(i, indent)

    def parse_value(rest, i, indent):
        if rest in ("|", "|-", ">", ">-"):
            return block_scalar(i, indent, rest)
        if rest:
            return parse_scalar(rest), i
        j = skip(i)
        if j < len(lines) and (indent_of(lines[j]) > indent
                               or (indent_of(lines[j]) == indent and lines[j].lstrip().startswith("- "))):
            return parse_node(j, indent_of(lines[j]))
        return None, i

    def parse_map(i, indent):
        out = {}
        while True:
            i = skip(i)
            if i >= len(lines) or indent_of(lines[i]) != indent or lines[i].lstrip().startswith("- "):
                return out, i
            m = re.match(r"""^\s*("[^"]*"|'[^']*'|[^\s:#][^:]*?)\s*:(?:\s+(.*))?$""", lines[i])
            assert m, f"unsupported YAML line {i + 1}: {lines[i]!r}"
            key = m.group(1).strip("\"'")
            out[key], i = parse_value((m.group(2) or "").strip(), i + 1, indent)

    def parse_list(i, indent):
        out = []
        while True:
            i = skip(i)
            if i >= len(lines) or indent_of(lines[i]) != indent or not lines[i].lstrip().startswith("-"):
                return out, i
            content = lines[i].strip()[1:].strip()
            if not content:
                item, i = parse_node(i + 1, indent_of(lines[skip(i + 1)]))
            elif re.match(r"""^("[^"]*"|'[^']*'|[^\s:#'"][^:]*?)\s*:(\s|$)""", content):
                lines[i] = " " * (indent + 2) + content
                item, i = parse_map(i, indent + 2)
            else:
                item, i = parse_scalar(content), i + 1
            out.append(item)

    doc, _ = parse_node(0, 0)
    return doc


fallback_doc = load_block_yaml(text)
try:
    import yaml  # type: ignore
except ModuleNotFoundError:
    yaml = None
if yaml is not None:
    doc = yaml.safe_load(text)
    # PyYAML parses unquoted `on:` as boolean True in YAML 1.1.
    normalized = {("on" if k is True else k): v for k, v in doc.items()}
    assert normalized == fallback_doc, "stdlib YAML fallback disagrees with yaml.safe_load on deploy.yml"
else:
    doc = fallback_doc
assert isinstance(doc, dict), "deploy.yml must be a YAML mapping"

on_block = doc.get("on") if "on" in doc else doc.get(True)
assert isinstance(on_block, dict), f"deploy.yml missing 'on:' mapping: {doc.keys()}"
triggers = set(on_block.keys())
assert triggers == {"workflow_dispatch"}, f"deploy.yml MUST trigger only on workflow_dispatch, got {triggers}"
assert "push" not in triggers and "pull_request" not in triggers

inputs = (on_block.get("workflow_dispatch") or {}).get("inputs") or {}
assert "env" in inputs and "rel" in inputs, f"deploy.yml must define inputs.env and inputs.rel, got {inputs.keys()}"

perms = doc.get("permissions") or {}
assert perms.get("contents") == "read", f"expected contents: read permission, got {perms}"
assert perms.get("id-token") == "write", f"expected id-token: write permission for WIF, got {perms}"

jobs = doc.get("jobs") or {}
assert jobs, "deploy.yml must define at least one job"

expr_in_run_re = re.compile(r"\$\{\{\s*(inputs|github\.event)\.")
for jname, job in jobs.items():
    assert isinstance(job, dict)
    steps = job.get("steps") or []
    for idx, step in enumerate(steps):
        if isinstance(step, dict) and "run" in step:
            run_body = str(step["run"])
            m = expr_in_run_re.search(run_body)
            assert m is None, f"script injection risk in job {jname} step #{idx}: found {m.group(0)!r} inside run:"

    # Verify required pre-deploy setup steps exist before `make ... deploy`:
    #   - pnpm/action-setup + setup-node cache: pnpm + pnpm install --frozen-lockfile + playwright chromium
    #   - make tf-init ENV=... PROJECT=... REGION=...
    #   - make vertex ENV=... PROJECT=... REGION=... and BIFROST_CONFIG=... passed to make deploy
    uses_list = [str(s.get("uses", "")) for s in steps if isinstance(s, dict)]
    assert any(u.startswith("pnpm/action-setup@") for u in uses_list), "deploy.yml must install pnpm via pnpm/action-setup"
    node_steps = [s for s in steps if isinstance(s, dict) and str(s.get("uses", "")).startswith("actions/setup-node@")]
    assert node_steps and (node_steps[0].get("with") or {}).get("cache") == "pnpm", "setup-node must enable cache: pnpm"
    tf_steps = [s for s in steps if isinstance(s, dict) and str(s.get("uses", "")).startswith("hashicorp/setup-terraform@")]
    assert tf_steps, "deploy.yml must set up Terraform via hashicorp/setup-terraform"
    tf_with = tf_steps[0].get("with") or {}
    assert tf_with.get("terraform_wrapper") is False, (
        f"hashicorp/setup-terraform must set terraform_wrapper: false to avoid leaking sensitive outputs to GITHUB_OUTPUT, got {tf_with!r}"
    )
    assert tf_with.get("terraform_version"), "hashicorp/setup-terraform must pin terraform_version"

    def find_run_idx(pattern: str) -> int:
        for i, s in enumerate(steps):
            if isinstance(s, dict) and "run" in s and re.search(pattern, str(s["run"])):
                return i
        return -1

    idx_pnpm = find_run_idx(r"pnpm install --frozen-lockfile")
    idx_pw = find_run_idx(r"playwright install --with-deps chromium")
    idx_tf_init = find_run_idx(r"make\b.*tf-init")
    idx_vertex = find_run_idx(r"make\b.*vertex")
    idx_deploy = find_run_idx(r"make\b.*\bdeploy\b")

    assert idx_deploy >= 0, "deploy.yml missing make deploy step"
    assert 0 <= idx_pnpm < idx_deploy, "pnpm install --frozen-lockfile must run before make deploy"
    assert 0 <= idx_pw < idx_deploy, "playwright chromium install must run before make deploy"
    assert 0 <= idx_tf_init < idx_deploy, "make tf-init must run before make deploy"
    assert 0 <= idx_vertex < idx_deploy, "make vertex must run before make deploy"
    deploy_run = str(steps[idx_deploy]["run"])
    assert "BIFROST_CONFIG=" in deploy_run, "make deploy step must pass BIFROST_CONFIG="
    assert "PROJECT=" in deploy_run and "REGION=" in deploy_run, "make deploy step must pass PROJECT= and REGION="
    assert "NO_IMPERSONATE=1" in deploy_run, "deploy.yml must pass NO_IMPERSONATE=1 when WIF authenticates as hugo-installer"

    vertex_run = str(steps[idx_vertex]["run"])
    assert "VERTEX_USE_IMPERSONATION=0" in vertex_run, "deploy.yml must pass VERTEX_USE_IMPERSONATION=0 when WIF authenticates as hugo-installer"
    assert "output -json vertex_bifrost_env" in vertex_run, "make vertex must read regions and quota project from vertex_bifrost_env"
    assert re.search(r'GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="\$\{installer_sa\}" \\\n\s*terraform [^\n]*output -json vertex_bifrost_env', vertex_run), \
        "vertex_bifrost_env must be read as the installer SA when WIF is another identity"
    validate_run = str(steps[find_run_idx(r"invalid REL")]["run"])
    assert r"\.[0-9a-f]{9}$ ]]" in validate_run and "[0-9a-fA-F]{9}" not in validate_run, \
        "a 5-part version REL must end in 9 lowercase hex characters, as resolve.sh requires"
    assert 'export VERTEX_REGIONS="${vertex_regions:-${GCP_REGION}}"' in vertex_run, "VERTEX_REGIONS must fall back to GCP_REGION"
    assert 'export VERTEX_QUOTA_PROJECT_ID="${vertex_quota:-${GCP_PROJECT_ID}}"' in vertex_run, "VERTEX_QUOTA_PROJECT_ID must fall back to GCP_PROJECT_ID"

    checkout = [s for s in steps if isinstance(s, dict) and str(s.get("uses", "")).startswith("actions/checkout@")]
    assert checkout and (checkout[0].get("with") or {}).get("fetch-depth") == 0, (
        "actions/checkout must use fetch-depth: 0 so resolve.sh can check short hashes against every commit"
    )
    idx_resolve = find_run_idx(r"bash scripts/deploy/resolve\.sh .*resolve_args")
    assert idx_resolve >= 0, "deploy.yml must resolve REL with scripts/deploy/resolve.sh as a pre-flight"
    mutating = [i for i in (find_run_idx(r"gcloud container clusters get-credentials"), idx_tf_init, idx_vertex) if i >= 0]
    assert all(idx_resolve < i for i in mutating), "the resolve.sh pre-flight must run before kube, tf-init and make vertex"
    assert '--rel "${DEPLOY_REL}"' in str(steps[idx_resolve]["run"]), "the pre-flight must resolve inputs.rel through env"
    assert 'echo "RESOLVED_REL=${resolved}" >> "${GITHUB_ENV}"' in str(steps[idx_resolve]["run"]), \
        "the pre-flight must pin its resolved version for the deploy step"
    assert deploy_run.count('REL="${RESOLVED_REL}"') == 2 and "DEPLOY_REL" not in deploy_run, \
        "make deploy must install the version the pre-flight resolved, not re-resolve inputs.rel"

    tf_init_run = str(steps[idx_tf_init]["run"])
    assert "unset CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT GOOGLE_IMPERSONATE_SERVICE_ACCOUNT" in tf_init_run, (
        "deploy.yml tf-init step must unset impersonation env vars when WIF authenticates as hugo-installer"
    )
    idx_creds = find_run_idx(r"gcloud container clusters get-credentials")
    assert 0 <= idx_creds < idx_deploy, (
        "deploy.yml must run gcloud container clusters get-credentials before make deploy"
    )
    creds_run = str(steps[idx_creds]["run"])
    creds_lines = creds_run.splitlines()
    start = next(i for i, ln in enumerate(creds_lines) if "gcloud container clusters get-credentials" in ln)
    cmd = [creds_lines[start]]
    while cmd[-1].rstrip().endswith("\\") and start + len(cmd) < len(creds_lines):
        cmd.append(creds_lines[start + len(cmd)])
    assert "--impersonate-service-account" not in "\n".join(cmd), (
        "get-credentials must not impersonate when WIF authenticates directly as hugo-installer"
    )
    before = "\n".join(creds_lines[:start])
    guard = re.search(r'if \[ "\$\{active_sa\}" = "\$\{installer_sa\}" \]; then\s*\n\s*unset CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT GOOGLE_IMPERSONATE_SERVICE_ACCOUNT\s*$', before)
    assert guard, (
        "get-credentials must run only when WIF authenticates as hugo-installer, after unsetting the impersonation env vars"
    )
PY
  python3 "$wf_check" .github/workflows/deploy.yml
  mkdir -p "$tmp/no-yaml"
  printf '%s\n' "raise ModuleNotFoundError(\"No module named 'yaml' (blocked by test)\")" >"$tmp/no-yaml/yaml.py"
  PYTHONPATH="$tmp/no-yaml" python3 "$wf_check" .github/workflows/deploy.yml

  # 3. Verify `make help` exposes deploy, rollback, cloud-up, cloud-down with zero override warnings.
  local help_out
  help_out="$(make --no-print-directory help 2>&1)"
  if printf '%s\n' "$help_out" | grep -qi "overriding recipe\|ignoring old recipe"; then
    echo "make help emitted recipe override warning" >&2
    return 1
  fi
  for target in deploy rollback cloud-up cloud-down; do
    printf '%s\n' "$help_out" | grep -qE "^  ${target}[[:space:]]" \
      || { echo "make help missing target: $target" >&2; return 1; }
  done

  # 4. Verify `make cloud-up` contains the required orchestration stages.
  grep -q 'tf-apply' make/cloud/deploy.mk
  grep -q 'scripts/secrets/bootstrap.sh' make/cloud/deploy.mk
  grep -q 'vertex' make/cloud/deploy.mk
  grep -q 'deploy ENV=' make/cloud/deploy.mk
  grep -q 'deploy ENV="$${env_name}" REL="$${rel_val}" TF_DIR="$${env_dir}"' make/cloud/deploy.mk \
    || { echo "cloud-up must forward TF_DIR to the nested make deploy" >&2; return 1; }
  # v16: every child make gets the identity as command-line variables, so the caller's
  # MAKEFLAGS (make cloud-up IMPERSONATE_SA=...) cannot override it.
  [ "$(grep -cE '\$\(MAKE\) --no-print-directory (vertex|deploy|cloud-seed) .*"\$\$\{id_vars\[@\]\}"' make/cloud/deploy.mk)" -eq 3 ] \
    || { echo "cloud-up must pass id_vars to the vertex, deploy and cloud-seed child makes" >&2; return 1; }
  ! grep -qE '(NO_IMPERSONATE|VERTEX_USE_IMPERSONATION)=[01] \$\(MAKE\)' make/cloud/deploy.mk \
    || { echo "cloud-up still sets the child identity through the environment" >&2; return 1; }
  grep -q 'seed' make/cloud/deploy.mk
  grep -q 'ready' make/cloud/deploy.mk
}

# ==============================================================================
# AC6: Bugbot v2 regressions:
#   1. WIF no-self-impersonation (NO_IMPERSONATE=1, active gcloud account match,
#      external_account WIF JSON match) in deploy.sh, resolve.sh, and cloud-down
#   2. Empty-field preservation without IFS-whitespace column shifting
#      (sensitive/empty project_id keeping tf_region intact; empty cur_ver
#      keeping prev_rev intact in inspect_helm_history / make rollback)
#   3. JSON/single-quoted key-value secret + 3-part JWT redaction on stderr in
#      both deploy.sh and resolve.sh
# ==============================================================================
test_AC6_wif_no_self_impersonation_empty_fields_and_secret_redaction() {
  local tmp
  tmp="$(mktemp -d)"
  trap "stop_mock_fleet_server '$tmp/state'; rm -rf '$tmp'" EXIT

  local mirror="$tmp/mirror"
  local state="$tmp/state"
  mkdir -p "$mirror" "$state" "$tmp/bin" "$tmp/tf-envs/dev"
  isolate_host_tools "$tmp"

  local hash184="a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
  local ver184="0.1.0.184.${hash184:0:9}"
  local hash190="f9e8d7c6b5a4938271605f4e3d2c1b0a98765432"
  local ver190="0.1.0.190.${hash190:0:9}"

  write_release_json "$tmp/release-184.json" 184 "$hash184" "a"
  write_release_json "$tmp/release-190.json" 190 "$hash190" "b"
  write_tf_outputs_json "$tmp/tf-outputs.json" "dev"

  bash scripts/release/index.sh --file "$tmp/release-184.json" --local-dir "$mirror" >/dev/null
  bash scripts/release/index.sh --file "$tmp/release-190.json" --local-dir "$mirror" >/dev/null

  # backend.hcl with hugo-installer impersonation configured (typical local checkout).
  cat >"$tmp/tf-envs/dev/backend.hcl" <<'EOF'
bucket                      = "hugo-test-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
EOF

  create_mock_helm "$tmp/bin/helm"
  create_mock_kubectl "$tmp/bin/kubectl"
  start_mock_fleet_server "$state"
  local port
  port="$(cat "$state/fleet.port")"
  local api_url="http://127.0.0.1:${port}"

  # Mock gcloud that records invocations/impersonation flags and supports config get-value account + storage.
  cat >"$tmp/bin/gcloud" <<EOF
#!/usr/bin/env bash
set -euo pipefail
STATE_DIR="\${MOCK_HELM_STATE_DIR:?}"
printf 'ENV_IMP=%s ARGS=%s\n' "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >>"\$STATE_DIR/gcloud.log"
if [ "\${1:-}" = "config" ] && [ "\${2:-}" = "get-value" ] && [ "\${3:-}" = "account" ]; then
  printf '%s\n' "\${MOCK_GCLOUD_ACCOUNT:-}"
  exit 0
fi
if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ] && [ -n "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" ]; then
  echo "ERROR: FAILED_PRECONDITION: cannot self-impersonate via CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT" >&2
  exit 1
fi
args=()
for a in "\$@"; do
  case "\$a" in
    --impersonate-service-account=*)
      if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ]; then
        echo "ERROR: FAILED_PRECONDITION: cannot self-impersonate \$a" >&2
        exit 1
      fi
      ;;
    *) args+=("\$a") ;;
  esac
done
if [ -n "\${MOCK_GCLOUD_ERR:-}" ]; then
  printf '%s\n' "\$MOCK_GCLOUD_ERR" >&2
  exit 1
fi
if [ "\${args[0]:-}" = "storage" ] && [ "\${args[1]:-}" = "buckets" ] && [ "\${args[2]:-}" = "describe" ]; then
  printf 'hugo-test-releases\n'
  exit 0
fi
if [ "\${args[0]:-}" = "container" ] && [ "\${args[1]:-}" = "clusters" ] && [ "\${args[2]:-}" = "get-credentials" ]; then
  printf 'apiVersion: v1\nkind: Config\n' >"\${KUBECONFIG:?}"
  exit 0
fi
if [ "\${args[0]:-}" = "storage" ] && [ "\${args[1]:-}" = "cat" ]; then
  uri="\${args[2]}"
  rel_path="\${uri#gs://hugo-test-releases/}"
  if [ -f "${mirror}/\${rel_path}" ]; then
    cat "${mirror}/\${rel_path}"
    exit 0
  fi
  echo "ERROR: (gcloud.storage.cat) The following URLs matched no objects or files: \${uri}" >&2
  exit 1
fi
exit 1
EOF
  chmod +x "$tmp/bin/gcloud"

  # Mock terraform that rejects impersonation when MOCK_REJECT_SELF_IMP=1 and logs env + args.
  cat >"$tmp/bin/terraform" <<EOF
#!/usr/bin/env bash
set -euo pipefail
STATE_DIR="\${MOCK_HELM_STATE_DIR:?}"
printf 'SA=%s PROJECT=%s REGION=%s ARGS=%s\n' \
  "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "\${TF_VAR_project_id:-}" \
  "\${TF_VAR_region:-}" \
  "\$*" >>"\$STATE_DIR/terraform.log"
if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ]; then
  if [ -n "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" ] || [[ " \$* " == *"impersonate_service_account"* ]] || [[ " \$* " == *"-backend-config=backend.hcl"* ]]; then
    echo "ERROR: FAILED_PRECONDITION: Terraform attempted self-impersonation" >&2
    exit 1
  fi
fi
chdir=""
for a in "\$@"; do
  if [[ "\$a" == -chdir=* ]]; then
    chdir="\${a#-chdir=}"
  fi
done
if [[ " \$* " == *" init "* ]]; then
  mkdir -p "\${chdir}/.terraform"
  python3 - "\${chdir}" "\$@" <<'PYMOCK'
import json, os, sys
chdir, cfg = sys.argv[1], {}
for a in sys.argv[2:]:
    if not a.startswith("-backend-config="):
        continue
    v = a[len("-backend-config="):]
    if "=" in v:
        k, val = v.split("=", 1)
        cfg[k] = val
    elif os.path.isfile(os.path.join(chdir, v)):
        for line in open(os.path.join(chdir, v), encoding="utf-8"):
            if "=" in line:
                k, val = line.split("=", 1)
                cfg[k.strip()] = val.strip().strip('"')
with open(os.path.join(chdir, ".terraform", "terraform.tfstate"), "w", encoding="utf-8") as fh:
    json.dump({"backend": {"type": "gcs", "config": cfg}}, fh)
PYMOCK
  exit 0
fi
if [[ " \$* " == *" output -json"* ]]; then
  cat "${tmp}/tf-outputs.json"
  exit 0
fi
exit 0
EOF
  chmod +x "$tmp/bin/terraform"

  # --- 1A. Explicit NO_IMPERSONATE=1 under WIF (with stale impersonation env vars exported!) ---
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_REJECT_SELF_IMP=1 \
  GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  TF_BIN="$tmp/bin/terraform" \
    make --no-print-directory deploy \
      ENV=dev \
      REL=184 \
      NO_IMPERSONATE=1 \
      PROJECT=hugo-test-proj \
      REGION=us-central1 \
      RELEASE_BUCKET=hugo-test-releases \
      TF_DIR="$tmp/tf-envs/dev" \
      API_URL="$api_url" \
      WEB_URL="$api_url" \
      PARITY_TIMEOUT_SEC=10 \
      PARITY_POLL_INTERVAL_SEC=1 \
      DEPLOY_SMOKE_CMD="true" \
      >/dev/null

  grep -q '^SA= PROJECT=hugo-test-proj REGION=us-central1 ARGS=.*init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev$' "$state/terraform.log" \
    || { echo "expected non-impersonating terraform init under NO_IMPERSONATE=1; log: $(cat "$state/terraform.log")" >&2; return 1; }
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q 'impersonate' "$state/terraform.log" \
    || { echo "unexpected impersonation in terraform.log under NO_IMPERSONATE=1" >&2; return 1; }
  ! grep -q -- '--impersonate-service-account' "$state/gcloud.log" \
    || { echo "unexpected --impersonate-service-account in gcloud.log under NO_IMPERSONATE=1" >&2; return 1; }

  # --- 1B. Auto-detect self-impersonation via `gcloud config get-value account` (no NO_IMPERSONATE set) ---
  rm -rf "$tmp/tf-envs/dev/.terraform" "$state/terraform.log" "$state/gcloud.log"
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_REJECT_SELF_IMP=1 \
  MOCK_GCLOUD_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  TF_BIN="$tmp/bin/terraform" \
    bash scripts/deploy/deploy.sh \
      --env dev \
      --rel 190 \
      --project hugo-test-proj \
      --region us-central1 \
      --bucket hugo-test-releases \
      --tf-dir "$tmp/tf-envs/dev" \
      --api-url "$api_url" \
      --web-url "$api_url" \
      --parity-timeout 10 \
      --parity-interval 1 \
      --smoke-cmd "true" \
      >/dev/null

  grep -q '^SA= PROJECT=hugo-test-proj REGION=us-central1 ARGS=.*init -input=false -reconfigure' "$state/terraform.log" \
    || { echo "expected auto-detected no-impersonate terraform init; log: $(cat "$state/terraform.log")" >&2; return 1; }
  ! grep -q -- '--impersonate-service-account' "$state/gcloud.log" \
    || { echo "unexpected --impersonate-service-account when active gcloud account matches target SA" >&2; return 1; }

  # --- 1C. Auto-detect self-impersonation via WIF external_account JSON when gcloud account is (unset) ---
  cat >"$tmp/wif-creds.json" <<'EOF'
{
  "type": "external_account",
  "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/hugo-installer@hugo-test-proj.iam.gserviceaccount.com:generateAccessToken"
}
EOF
  rm -f "$state/gcloud.log"
  local wif_ver
  wif_ver="$(MOCK_HELM_STATE_DIR="$state" \
    MOCK_REJECT_SELF_IMP=1 \
    MOCK_GCLOUD_ACCOUNT="(unset)" \
    GOOGLE_APPLICATION_CREDENTIALS="$tmp/wif-creds.json" \
    IMPERSONATE_SA="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
    GCLOUD_BIN="$tmp/bin/gcloud" \
    bash scripts/deploy/resolve.sh --rel 184 --bucket hugo-test-releases --print-version)"
  [ "$wif_ver" = "$ver184" ]
  ! grep -q -- '--impersonate-service-account' "$state/gcloud.log" \
    || { echo "unexpected --impersonate-service-account when WIF cred JSON already targets hugo-installer" >&2; return 1; }
  ! grep -Eq '^ENV_IMP=[^ ]' "$state/gcloud.log" \
    || { echo "gcloud ran with CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT set under WIF: $(cat "$state/gcloud.log")" >&2; return 1; }
  # A service_account key whose client_email is the target is the target already; another SA's
  # key still impersonates.
  printf '{"type": "service_account", "client_email": "Hugo-Installer@hugo-test-proj.iam.gserviceaccount.com", "private_key_id": "k"}\n' \
    >"$tmp/sa-key.json"
  [ "$(MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="(unset)" GOOGLE_APPLICATION_CREDENTIALS="$tmp/sa-key.json" GCLOUD_BIN="$tmp/bin/gcloud" \
    bash scripts/deploy/impersonation.sh --target-sa hugo-installer@hugo-test-proj.iam.gserviceaccount.com)" = "1" ] \
    || { echo "SA key auth as the target SA would self-impersonate" >&2; return 1; }
  [ "$(MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="(unset)" CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="$tmp/sa-key.json" GCLOUD_BIN="$tmp/bin/gcloud" \
    bash scripts/deploy/impersonation.sh --target-sa hugo-installer@other-proj-123.iam.gserviceaccount.com)" = "0" ]

  # --- 1D. cloud-down reaches helm uninstall: NO_IMPERSONATE=1 hides the SA from the
  # gke-gcloud-auth-plugin helm calls; impersonating cloud-down hands it CLOUDSDK_AUTH_*. ---
  cat >"$tmp/bin/helm-env" <<EOF
#!/usr/bin/env bash
printf 'CLOUDSDK_IMP=%s GOOGLE_IMP=%s ARGS=%s\n' "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >>"\$MOCK_HELM_STATE_DIR/helm-env.log"
exec "$tmp/bin/helm" "\$@"
EOF
  chmod +x "$tmp/bin/helm-env"
  rm -f "$state/terraform.log" "$state/gcloud.log" "$state/helm.log" "$state/helm-env.log"
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_REJECT_SELF_IMP=1 \
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  HELM_BIN="$tmp/bin/helm-env" \
  TF_BIN="$tmp/bin/terraform" \
  TF_ENVS_DIR="$tmp/tf-envs" \
    make --no-print-directory cloud-down ENV=dev PROJECT=hugo-test-proj NO_IMPERSONATE=1 >/dev/null
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q 'impersonate' "$state/terraform.log" \
    || { echo "unexpected impersonation in cloud-down under NO_IMPERSONATE=1" >&2; return 1; }
  grep -q '^uninstall hugo ' "$state/helm.log" \
    || { echo "cloud-down NO_IMPERSONATE=1 never reached helm uninstall: $(cat "$state/gcloud.log" "$state/helm.log" 2>/dev/null)" >&2; return 1; }
  grep -q '^CLOUDSDK_IMP= GOOGLE_IMP= ARGS=uninstall hugo ' "$state/helm-env.log" \
    || { echo "helm uninstall saw an impersonation SA under NO_IMPERSONATE=1: $(cat "$state/helm-env.log")" >&2; return 1; }
  ! grep -Eq '^ENV_IMP=[^ ]' "$state/gcloud.log" \
    || { echo "cloud-down gcloud ran with CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT under NO_IMPERSONATE=1" >&2; return 1; }

  rm -f "$state/terraform.log" "$state/gcloud.log" "$state/helm.log" "$state/helm-env.log"
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_GCLOUD_ACCOUNT="ci-deployer@hugo-test-proj.iam.gserviceaccount.com" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  HELM_BIN="$tmp/bin/helm-env" \
  TF_BIN="$tmp/bin/terraform" \
  TF_ENVS_DIR="$tmp/tf-envs" \
    make --no-print-directory cloud-down ENV=dev PROJECT=hugo-test-proj NO_IMPERSONATE=0 >/dev/null
  grep -q '^CLOUDSDK_IMP=hugo-installer@hugo-test-proj.iam.gserviceaccount.com GOOGLE_IMP=hugo-installer@hugo-test-proj.iam.gserviceaccount.com ARGS=uninstall hugo ' "$state/helm-env.log" \
    || { echo "impersonating cloud-down did not hand CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT to helm uninstall: $(cat "$state/helm-env.log" 2>/dev/null)" >&2; return 1; }

  # --- 2A. Empty/sensitive project_id does NOT shift tf_region into tf_project_id ---
  python3 - "$tmp/tf-outputs.json" "$tmp/tf-outputs-empty-proj.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["project_id"] = {"sensitive": True, "value": "should-be-hidden"}
doc["region"] = {"sensitive": False, "value": "us-east4"}
with open(sys.argv[2], "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2)
PY

  cat >"$tmp/vertex-models.json" <<'EOF'
{
  "project_id": "vertex-proj-from-models",
  "generated_at": "2026-12-11T00:00:00Z",
  "regions": ["us-central1", "us-east4"],
  "models": [
    {
      "publisher": "google",
      "model": "gemini-2.5-flash",
      "region": "us-central1",
      "status": "enabled"
    },
    {
      "publisher": "google",
      "model": "gemini-2.5-flash",
      "region": "us-east4",
      "status": "enabled"
    }
  ]
}
EOF

  rm -f "$state/history.json" "$state/bifrost-rev-1.json"
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  VERTEX_MODELS_FILE="$tmp/vertex-models.json" \
    bash scripts/deploy/deploy.sh \
      --env dev \
      --rel 184 \
      --local-dir "$mirror" \
      --tf-outputs "$tmp/tf-outputs-empty-proj.json" \
      --api-url "$api_url" \
      --web-url "$api_url" \
      --parity-timeout 10 \
      --parity-interval 1 \
      --smoke-cmd "true" \
      >/dev/null

  # If tf_region ("us-east4") had shifted into tf_project_id, bifrost_render.sh would have received
  # `--project us-east4` (invalid or corrupting project_id to "us-east4") instead of `--region us-east4`.
  [ -f "$state/bifrost-rev-1.json" ] \
    || { echo "expected deploy.sh to render Bifrost config from vertex-models.json" >&2; return 1; }
  python3 - "$state/bifrost-rev-1.json" <<'PY'
import json, sys
cfg = json.load(open(sys.argv[1], encoding="utf-8"))
vtx = cfg["providers"]["vertex"]["keys"][0]["vertex_key_config"]
assert vtx["project_id"] == "vertex-proj-from-models", f"tf_region shifted into project_id: {vtx!r}"
assert vtx["region"] == "us-east4", f"expected tf_region us-east4 preserved, got: {vtx!r}"
PY

  # --- 2B. Empty cur_ver in inspect_helm_history does NOT shift prev_rev into cur_ver ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 2, "status": "deployed", "description": "manual edit without version", "app_version": ""}
]
EOF
  printf '%s\n' "$ver184" >"$state/rev-1.version"
  rm -f "$state/rev-2.version" "$state/values-rev-2.yaml"
  printf 'manual-unknown\n' >"$state/current_version"

  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev TF_OUTPUTS="$tmp/tf-outputs.json" >"$tmp/empty-curver-rb.out" 2>&1
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ] \
    || { echo "rollback with empty cur_ver failed to restore rev 1 ($ver184); got $(cat "$state/current_version")" >&2; return 1; }
  # Revision 2 has no version in history or in its stored values, so cur_ver stays empty
  # and the report falls back to the revision label instead of borrowing rev 1's version.
  grep -Fq "from version revision-2 (revision 2) to version ${ver184} (revision 1)" "$tmp/empty-curver-rb.out" \
    || { echo "rollback did not report an empty cur_ver for revision 2: $(cat "$tmp/empty-curver-rb.out")" >&2; return 1; }
  grep -Fq -- "--revision 2" "$state/helm.log" \
    || { echo "inspect_helm_history did not query revision 2's values for the empty cur_ver" >&2; return 1; }

  # --- 3. JSON/single-quoted key-value secret + 3-part JWT redaction on BOTH deploy.sh and resolve.sh ---
  local secret_payload
  secret_payload='auth error: {"access_token": "secret123", "refresh_token": "ref_secret_999", "secret": "top secret val"} '\
'and {'\''token'\'':'\''single_tok_abc'\'', '\''api_key'\'': '\''ak_live_777'\''} '\
'client_secret=cs_raw_42&password=p4ssw0rd '\
'jwt=eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJodWdvLWluc3RhbGxlciJ9.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c '\
'Bearer raw_bearer_xyz ya29.a0AfB_live_token alice@acme.test '\
'sql_user_password=sqlpw_raw_1 _token=under_tok_2 redis_auth_string: "redis_auth_3" '\
'{\"tls_private_key\":\"pk_escaped_4\",\"db_password\":\"dbpw_escaped_5\"}'

  local rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  MOCK_HELM_HISTORY_ERR="$secret_payload" \
    bash scripts/deploy/deploy.sh \
      --env dev \
      --rel 184 \
      --local-dir "$mirror" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --api-url "$api_url" \
      --web-url "$api_url" \
      --smoke-cmd "true" \
      >"$tmp/redact-deploy.out" 2>"$tmp/redact-deploy.err"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || { echo "expected non-zero exit for deploy.sh redaction test" >&2; return 1; }

  rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  MOCK_GCLOUD_ERR="$secret_payload" \
    bash scripts/deploy/resolve.sh \
      --rel 184 \
      --bucket hugo-test-releases \
      --no-impersonate \
      >"$tmp/redact-resolve.out" 2>"$tmp/redact-resolve.err"
  rc=$?
  set -e
  [ "$rc" -eq 1 ] || { echo "expected exit 1 for resolve.sh redaction test, got $rc" >&2; return 1; }

  local err_f leaked
  for err_f in "$tmp/redact-deploy.err" "$tmp/redact-resolve.err"; do
    for leaked in \
      "secret123" \
      "ref_secret_999" \
      "top secret val" \
      "single_tok_abc" \
      "ak_live_777" \
      "cs_raw_42" \
      "p4ssw0rd" \
      "eyJhbGciOiJSUzI1NiIsInR5cCI6IkpXVCJ9" \
      "SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c" \
      "raw_bearer_xyz" \
      "ya29.a0AfB_live_token" \
      "alice@acme.test" \
      "sqlpw_raw_1" \
      "under_tok_2" \
      "redis_auth_3" \
      "pk_escaped_4" \
      "dbpw_escaped_5"; do
      if grep -Fq "$leaked" "$err_f"; then
        echo "secret leaked ($leaked) in $err_f: $(cat "$err_f")" >&2
        return 1
      fi
    done
    grep -Fq '"access_token": "<redacted-token>"' "$err_f" \
      || { echo "expected JSON access_token redaction in $err_f: $(cat "$err_f")" >&2; return 1; }
    grep -Fq "'token':'<redacted-token>'" "$err_f" \
      || { echo "expected single-quoted token redaction in $err_f: $(cat "$err_f")" >&2; return 1; }
    grep -Fq "<redacted-email>" "$err_f"
    grep -Fq 'sql_user_password=<redacted-token>' "$err_f" \
      || { echo "expected prefixed key redaction in $err_f: $(cat "$err_f")" >&2; return 1; }
    grep -Fq '{\"tls_private_key\":\"<redacted-token>\"' "$err_f" \
      || { echo "expected escaped-JSON redaction in $err_f: $(cat "$err_f")" >&2; return 1; }
  done

  # Bugbot v15: URL userinfo is scrubbed up to its last '@' before key=value scrubbing, so a
  # '&', ';' or '@' inside a password never cuts it short; JSON object/array values, multiline
  # quoted values and unclosed quoted values are redacted whole.
  local redact_in redact_out
  redact_in="$(printf '%s\n' \
    'connect postgres://hugo:pa&ss;w@rd_url_1@10.20.0.3:5432/hugo?sslmode=require' \
    'DATABASE_URL=postgres://hugo:pw&url_0@10.20.0.3/hugo next=kept_0' \
    'dial redis://:au,th_url_2@10.30.0.4:6378/0 failed' \
    'rsa_jwk={"kty":"RSA","n":"jwk_mod_3","d":"jwk_priv_4"} next=kept_1' \
    'FCM_CREDENTIALS={"type":"service_account","nested":{"private_key":"fcm_key_5"},"list":["fcm_item_6"]} next=kept_2' \
    'client_secret="multi_line_7' \
    'multi_line_8" next=kept_3' \
    "api_key='unclosed_9 tail_10")"
  redact_out="$(printf '%s' "$redact_in" | python3 scripts/deploy/redact.py)"
  for leaked in url_0 hugo:pa 'ss;w' rd_url_1 ':au' th_url_2 jwk_mod_3 jwk_priv_4 fcm_key_5 fcm_item_6 multi_line_7 multi_line_8 unclosed_9 tail_10; do
    if printf '%s' "$redact_out" | grep -Fq -- "$leaked"; then
      echo "redact.py leaked ($leaked): $redact_out" >&2
      return 1
    fi
  done
  for kept in 'connect postgres://<redacted-credentials>@10.20.0.3:5432/hugo?sslmode=require' 'DATABASE_URL=<redacted-token> next=kept_0' \
    'redis://<redacted-credentials>@10.30.0.4:6378/0 failed' 'rsa_jwk=<redacted-token> next=kept_1' \
    'FCM_CREDENTIALS=<redacted-token> next=kept_2' 'client_secret="<redacted-token>" next=kept_3' "api_key='<redacted-token>"; do
    printf '%s' "$redact_out" | grep -Fq -- "$kept" \
      || { echo "redact.py lost '$kept': $redact_out" >&2; return 1; }
  done

  # Bugbot v16: a spaced empty value never swallows the next secret assignment (an unspaced
  # "password=api_token==" is one value); escaped quotes close by backslash-run parity, in
  # double and single quotes alike; a backslash inside a bare value is part of it; Basic
  # credentials and authorization / cookie / x-bf-vk headers are scrubbed whole.
  redact_in="$(printf '%s\n' \
    'password: api_token=empty_key_1 next=kept_4' \
    'password=api_token==unspaced_2' \
    'passwd:	--api-key=flag_val_3' \
    '{"cfg":"{\"password\":\"esc_a\\\"esc_b_4\",\"n\":\"kept_5\"}"}' \
    "{'cfg':'{\\'token\\':\\'sq_esc_5\\'}'}" \
    'password=back\slash_6 next=kept_6' \
    'curl -H "Authorization: Basic YmFzaWNfNw==" -H "X-Trace: kept_7"' \
    'Basic dXNlcjpiYXNpY184 rejected' \
    'Cookie: sid=cookie_9; csrf=cookie_10' \
    'x-bf-vk: vk_11 next=kept_8')"
  redact_out="$(printf '%s' "$redact_in" | python3 scripts/deploy/redact.py)"
  for leaked in empty_key_1 unspaced_2 flag_val_3 esc_a esc_b_4 sq_esc_5 slash_6 YmFzaWNfNw dXNlcjpiYXNpY184 cookie_9 cookie_10 vk_11; do
    if printf '%s' "$redact_out" | grep -Fq -- "$leaked"; then
      echo "redact.py v16 leaked ($leaked): $redact_out" >&2
      return 1
    fi
  done
  for kept in 'password: api_token=<redacted-token> next=kept_4' 'password=<redacted-token>' '\"n\":\"kept_5\"' \
    'password=<redacted-token> next=kept_6' '"Authorization: <redacted-token>" -H "X-Trace: kept_7"' \
    'Basic <redacted-token> rejected' 'Cookie: <redacted-token>' 'x-bf-vk: <redacted-token> next=kept_8'; do
    printf '%s' "$redact_out" | grep -Fq -- "$kept" \
      || { echo "redact.py v16 lost '$kept': $redact_out" >&2; return 1; }
  done

  # Bugbot v17: a header is one value even when it starts with a secret assignment, bare to
  # the line end, quoted to the quote that opened it (which stays, as does what follows).
  redact_in="$(printf '%s\n' \
    'Cookie: token=hdr_a1; session=hdr_a2' \
    'curl -H "Cookie: session=hdr_b1; other=hdr_b2" -H "X-Trace: kept_v17"' \
    "set-cookie: auth_token=hdr_c1; Path=/; sid=hdr_c2" \
    'Authorization: token=hdr_d1 hdr_d2')"
  redact_out="$(printf '%s' "$redact_in" | python3 scripts/deploy/redact.py)"
  for leaked in hdr_a1 hdr_a2 hdr_b1 hdr_b2 hdr_c1 hdr_c2 hdr_d1 hdr_d2; do
    if printf '%s' "$redact_out" | grep -Fq -- "$leaked"; then
      echo "redact.py v17 header leaked ($leaked): $redact_out" >&2
      return 1
    fi
  done
  for kept in 'Cookie: <redacted-token>' '-H "Cookie: <redacted-token>" -H "X-Trace: kept_v17"' \
    'set-cookie: <redacted-token>' 'Authorization: <redacted-token>'; do
    printf '%s' "$redact_out" | grep -Fq -- "$kept" \
      || { echo "redact.py v17 header lost '$kept': $redact_out" >&2; return 1; }
  done

  # Bugbot v18: a quoted string or a brace/bracket block inside a header value runs across
  # newlines; the header ends at the first newline after all of them close.
  redact_in="$(printf '%s\n' \
    'Cookie: session="ml_a1' 'ml_a2; x=ml_a3" tail_a' 'next_a=kept_a' \
    "Authorization: creds={\"k\": \"ml_b1\"," '  "j": ["ml_b2",' '    "ml_b3"]}' 'next_b=kept_b' \
    "curl -H 'Cookie: sid=ml_c1" "ml_c2' -H 'X-Trace: kept_c'" \
    "Cookie: note=don't ml_d1" 'next_d=kept_d')"
  redact_out="$(printf '%s' "$redact_in" | python3 scripts/deploy/redact.py)"
  for leaked in ml_a1 ml_a2 ml_a3 tail_a ml_b1 ml_b2 ml_b3 ml_c1 ml_c2 ml_d1; do
    if printf '%s' "$redact_out" | grep -Fq -- "$leaked"; then
      echo "redact.py v18 multiline header leaked ($leaked): $redact_out" >&2
      return 1
    fi
  done
  for kept in next_a=kept_a next_b=kept_b "-H 'X-Trace: kept_c'" next_d=kept_d; do
    printf '%s' "$redact_out" | grep -Fq -- "$kept" \
      || { echo "redact.py v18 multiline header lost '$kept': $redact_out" >&2; return 1; }
  done

  # Bugbot v19: the quote that opened a quoted header argument closes it whatever the value
  # left open, and a quoted string at column zero inside a multiline bracket stays a string.
  # Matrix: wrapper x header x unmatched opener x column-zero quoted '}'/']' line x a trailing
  # API_KEY="..."/TOKEN='...' on the same or the next line; no secret may survive, and the flag
  # after a closing quote is kept.
  python3 - scripts/deploy/redact.py <<'PY' || return 1
import importlib.util, itertools, json, re, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("redact", sys.argv[1])
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
openers = {"'": ["{", "[", '"'], '"': ["{", "[", "'", '\\"'], "": ["{", "[", "'", '"']}
# A column-zero line never holds the wrapper's own (unescaped) quote: that ends the argument.
col0 = {"'": ['"x}y",', '"]}"'], '"': ["'x]y',", '\\"x}y\\",'], "": ['"x}y",', "'x]y',", '"]}"']}
trail = ['API_KEY="s3cr3t_{n}"', "TOKEN='s3cr3t_{n}'"]
bad, n = [], 0
# A value may start with the opener, and in '...' a trailing backslash escapes nothing.
tails = {"'": ["", "\\"], '"': [""], "": [""]}
for wrap, header, tr, nextline, lead in itertools.product(("'", '"', ""), ("Cookie", "Authorization"), trail, (False, True), (True, False)):
    for opener, col, tail in itertools.product(openers[wrap], col0[wrap], tails[wrap]):
        n += 1
        secret = tr.format(n=n)
        value = f"v=hdr_a{n} {opener}[" if lead else f"{opener}[ hdr_a{n}"
        body = f"{header}: {value}\n{col}\nhdr_b{n}{tail}"
        if wrap:
            kept = f"-H {wrap}X-Trace: kept_{n}{wrap}"
            line = f"curl -H {wrap}{body}{wrap}" + ("\n" if nextline else " ") + f"{secret} {kept}"
        else:
            kept = ""
            line = f"{body}" + ("\n" if nextline else " ") + secret
        out = mod.redact(line)
        leaked = [s for s in (f"hdr_a{n}", f"s3cr3t_{n}") if s in out]
        if (wrap or opener in "{[") and f"hdr_b{n}" in out:
            leaked.append(f"hdr_b{n}")
        if leaked or (kept and kept not in out):
            bad.append(f"case {n} wrap={wrap!r} opener={opener!r} col0={col!r} next={nextline}: leaked={leaked} out={out!r}")
# Bugbot v20: an escaped-quoted key (\"authorization\" in serialized JSON) is a structured
# key: it owns only its value, keeps the fields after it, and never pairs a closing quote
# with the opening quote of a multiline secret on the next lines.
for key, esc in itertools.product(("authorization", "cookie", "Authorization", "Cookie"), ('\\"', "\\'")):
    n += 1
    line = f'{{"log": "{{{esc}{key}{esc}: {esc}val_{n}{esc}, {esc}next{esc}: {esc}kept_{n}{esc}}}", "lvl": "info_{n}"}}'
    out = mod.redact(line)
    if f"val_{n}" in out or f"kept_{n}" not in out or f"info_{n}" not in out:
        bad.append(f"case {n} escaped JSON key {esc}{key}{esc}: out={out!r}")
    n += 1
    line = f'"msg": "{esc}{key}{esc}: {esc}val_{n}{esc}, "\nAPI_KEY="ml1_{n}\nml2_{n}"\nnext=kept_{n}'
    out = mod.redact(line)
    if any(s in out for s in (f"val_{n}", f"ml1_{n}", f"ml2_{n}")) or f"next=kept_{n}" not in out:
        bad.append(f"case {n} escaped JSON key {esc}{key}{esc} + multiline secret: out={out!r}")
# Bugbot v22: a key's quote tokens are compared with their escape depth. An escaped header
# argument (\"Authorization: x\") ends at its own \" or at a line break, never pairing with a
# later secret's quote; a mismatched key ("Authorization\") or a quoted key with a bare value
# ("Cookie": a=1; session=x) is a header line that owns everything to its end.
ml = 'API_KEY="ml1_{n}\nml2_{n}"\nnext=kept_{n}'
v22 = [
    ('{{"cmd": "curl -H \\"Authorization: tok hdr_{n}\\" -v", "lvl": "info_{n}"}} ' + ml, ("-v\", \"lvl\": \"info_{n}\"",)),
    ('{{"cmd": "curl -H \\"Authorization: tok hdr_{n}\\" -v", "lvl": "info_{n}"}}\n' + ml, ("-v\", \"lvl\": \"info_{n}\"",)),
    ('log: \\"Authorization: tok hdr_{n}\n' + ml, ()),
    ('log: \\"Cookie: a=1; s=hdr_{n}\\\\n' + ml, ()),
    ('log: \\"Cookie: a=1; s=hdr_{n}\\n' + ml, ()),
    ('{{"log": "\\"Authorization: tok hdr_{n}", "lvl": "info_{n}"}}\n' + ml, ("\"lvl\": \"info_{n}\"",)),
    ('"x": "curl -H \\\'Cookie: a=it\'s hdr_{n} b=c\\\' -v", "lvl": "info_{n}"\n' + ml, ("-v\", \"lvl\": \"info_{n}\"",)),
    ('"cmd": "curl -H \\"Cookie: a=\\\\\\"x hdr_{n}\\\\\\"\\" -v", "lvl": "info_{n}"\n' + ml, ("-v\", \"lvl\": \"info_{n}\"",)),
    ('"Authorization\\": tok hdr_{n}\n' + ml, ()),
    ('"Cookie\\": "a=1" session=hdr_{n}\n' + ml, ()),
    ('{{"log": "\\"Cookie: a=1; s=hdr_{n}\\nlevel=info_{n}\\n"}}\n' + ml, ("\\nlevel=info_{n}\\n",)),
    ('\'Cookie": a=1; s=hdr_{n}\n' + ml, ()),
    ('"Cookie": a=1; session=hdr_{n}\n' + ml, ()),
    ('{{"Authorization": tok hdr_{n}, "b": 2}}\n' + ml, ()),
    ('{{"log": "{{\\"cookie\\": a=1; session=hdr_{n}}}"}}\n' + ml, ()),
]
for tpl, kept in v22:
    n += 1
    line = tpl.format(n=n)
    out = mod.redact(line)
    leaked = [s for s in (f"hdr_{n}", f"ml1_{n}", f"ml2_{n}") if s in out]
    lost = [s.format(n=n) for s in kept + ("next=kept_{n}",) if s.format(n=n) not in out]
    if leaked or lost:
        bad.append(f"case {n} v22 {line!r}: leaked={leaked} lost={lost} out={out!r}")
# Bugbot v23: every closed "..." literal is redacted at its own escape layer, so payloads
# nested 0-3 JSON-in-JSON layers deep, in single- or double-quoted logs, never leak, never
# cross their literal's closing quote, and leave the fields around them intact.
payloads = [
    ("Authorization: tok SEC_{n}", ()),
    ("Cookie: a=1; session=SEC_{n}", ()),
    ('curl -H "Authorization: tok SEC_{n}" -v KEEP_{n}', ("KEEP_{n}",)),
    ("curl -H 'Cookie: a=SEC_{n}' -v KEEP_{n}", ("KEEP_{n}",)),
    ('{{"authorization": null, "token": "SEC_{n}\\nSEC2_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}", r're:"authorization\\*": null')),
    # Bugbot v24: an unquoted header value after a quoted key owns the rest of its line.
    ('{{"authorization": 401, "token": "SEC_{n}", "k": "SEC2_{n}"}}', ()),
    ('{{"authorization": 401,\n"token": "SEC_{n}", "k": "KEEP_{n}"}}', ("nl:KEEP_{n}",)),
    ('{{"authorization": {{"bearer": "SEC_{n}"}}, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"Cookie": a=1; session=SEC_{n}, "k": "SEC2_{n}", "s": "x"}}', ()),
    ('{{"Cookie": a=1; session=SEC_{n},\n"k": "KEEP_{n}"}}', ("nl:KEEP_{n}",)),
    ('{{"Authorization": true, "password": "SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}", r're:"Authorization\\*": true')),
    ("key: -----BEGIN PRIVATE KEY-----\nSEC_{n}\nSEC2_{n}\n-----END PRIVATE KEY----- KEEP_{n}", ("KEEP_{n}",)),
    ("Authorization: tok SEC_{n}\nKEEP_{n}=1", ("nl:KEEP_{n}=1",)),
    ('password="SEC_{n}\nSEC2_{n}" KEEP_{n}', ("KEEP_{n}",)),
    ('Cookie: a="SEC_{n} b=\\"SEC2_{n}\\" c" d=SEC3_{n}\nKEEP_{n}=1', ("nl:KEEP_{n}=1",)),
    ('{{"cookie": "a=\\"SEC_{n}\\nSEC2_{n}\\"", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
]
# A quote left open inside a closed outer string is bounded by that string.
unclosed = [
    ('Cookie: a="SEC_{n}', ()),
    ('Authorization: "tok SEC_{n}', ()),
    ('{{"token": "SEC_{n}', ()),
]


def jstr(s):
    return json.dumps(s)[1:-1]


for (tpl, kept), depth, outer, trail in itertools.product(
        payloads + unclosed, range(4), ("", "single", "double"), ("same", "next")):
    if (tpl, kept) in unclosed and depth == 0 and outer == "":
        continue
    if outer == "single" and "'" in tpl:
        continue
    n += 1
    text, keep = tpl.format(n=n), [k.format(n=n) for k in kept]
    for level in range(depth):
        text = '{"log": "%s", "lvl": "KEEPW_%d_%d"}' % (jstr(text), n, level)
        keep.append("KEEPW_%d_%d" % (n, level))
    if outer == "single":
        text = "log='%s' lvl=KEEPS_%d" % (jstr(text), n)
        keep.append("KEEPS_%d" % n)
        if not depth:
            # A '...' shell string has no escape layer: there the payload's \n is not a line
            # break, so a field after it belongs to the header line before it.
            keep = [k for k in keep if not k.startswith("nl:")]
    elif outer == "double":
        text = 'msg: "%s" lvl=KEEPD_%d' % (jstr(text), n)
        keep.append("KEEPD_%d" % n)
    text += (" " if trail == "same" else "\n") + 'API_KEY="ML1_%d\nML2_%d"\nnext=KEEPT_%d' % (n, n, n)
    keep.append("next=KEEPT_%d" % n)
    out = mod.redact(text)
    leaked = [s for s in re.findall(r"(?:SEC\d?|ML[12])_%d\b" % n, text) if s in out]
    keep = [k[3:] if k.startswith("nl:") else k for k in keep]
    lost = [k for k in keep if not (re.search(k[3:], out) if k.startswith("re:") else k in out)]
    if leaked or lost:
        bad.append(f"case {n} v23 depth={depth} outer={outer} trail={trail} {tpl!r}: leaked={leaked} lost={lost} out={out!r}")
# Bugbot v24: literals are masked before any pattern runs; '...' has no escape layer and an
# apostrophe inside a word opens nothing; escaped header quotes are classified by escape depth
# and quote kind; a header that stops at a quote leaves a secret assignment whose value follows
# to it; quoted keys with bare values never swallow the next secret; output always encodes.
big = "x" * 20001
v24 = [
    ('{{"log": "curl -H \\"Authorization: tok SEC_{n}\\\\\\\\\\" -v next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('-H \\\'Cookie: a="x y" SEC_{n}\\\' -v next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('{{"log": "curl -H \\"Cookie: a=\\\\\'x\\\\\' SEC_{n}\\" -v next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('x="a {{"log": "\\"Authorization: tok SECsecret_{n}=" next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('{{"log": "curl -H \\"Cookie: a=1 API_KEY=\\"SEC_{n}\\" -v next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('{{"log": "curl -H \\"Cookie: a=1 API_KEY=\\"SEC_{n}\\" -v", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('-H \\\'Cookie: a="x y" SEC_{n}\nnext=KEEP_{n}', ("next=KEEP_{n}",)),
    ('{{"note": "token: ", "api_key": "SEC_{n}", "k": "KEEP_{n}"}}', ('{{"note": "token: ", "api_key": "<redacted-token>", "k": "KEEP_{n}"}}',)),
    ('\'{{"a": "\\\\", "token": "SEC_{n}", "k": "KEEP_{n}"}}\'', ("KEEP_{n}",)),
    ('echo \'a"b\' "token": "SEC_{n}"', ("echo 'a\"b'",)),
    ('x=\'-----BEGIN X-----\' "token": "SEC_{n}" k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('I don\'t know {{"msg": "a\\tb it\'s", "token": "SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}", "don't")),
    ('don\'t {{"token": "x\' SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('x="abc\\\n"token": "SEC_{n}", "k": "KEEP_{n}"', ("KEEP_{n}",)),
    ('{{"api\\u005fkey": "SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"https:\\/\\/u:SEC_{n}@h": 1, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"msg": "\\ud83d\\ude00 \\ud83d ' + big + ' token=SEC_{n}"}}', ("\\ud83d x",)),
    ('{{"token": SEC1_{n} api_key="SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"Cookie": a=1; s="SEC_{n}"}}', ()),
    ('{{"x": "Bearer tok\\u0041SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"cert": "-----BEGIN CERTIFICATE-----\\nSEC_{n}", "k": "KEEP_{n}"}}\nnext=KEEP2_{n}', ("KEEP_{n}", "next=KEEP2_{n}")),
    ('-----BEGIN X----- abc {{"k": "-----END X-----", "token": "SEC_{n}", "j": "KEEP_{n}"}}', ()),
]
# Bugbot v25: quote tokens are classified by escape depth (trailing ones of the backslash run)
# and an apostrophe inside a word is never a quote; '...' has no escape layer at any depth;
# a header quote hands its secret assignment over only when the quote opens a value; prefix
# literals resume at their closing quote; unclosed quotes hide no later literal; PEM blocks
# cross literals and an open one runs after the assignments; unquoted JSON values run to a
# delimiter.
v25 = [
    ('tokens: {{\\"a]}}\\": \\"SEC_{n}\\"}} next=KEEP_{n}', ("next=KEEP_{n}",)),
    ("tokens: {{\\\"it's ]\\\": \\\"SEC_{n}\\\"}} next=KEEP_{n}", ("next=KEEP_{n}",)),
    ('tokens: {{\\"a \\\\\\"]}}\\\\\\" b\\": \\"SEC_{n}\\"}} next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('"Authorization: abcSECtoken_{n}="| cat KEEP_{n}', ("| cat KEEP_{n}",)),
    ('"Authorization: abcSECtoken_{n}="> f KEEP_{n}', ("> f KEEP_{n}",)),
    ('"Authorization: abcSECtoken_{n}="&& echo KEEP_{n}', ("&& echo KEEP_{n}",)),
    ('x \\"Authorization: abcSECtoken_{n}=\\"\\nnext=KEEP_{n}', ("next=KEEP_{n}",)),
    ('"Authorization: Bearer SECtok_{n}==" | cat KEEP_{n}', ("| cat KEEP_{n}",)),
    ('-H "Authorization: api_key=";SEC_{n}" next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('x \\"Authorization: SEC_{n} api_key=\\\\\\\\\\" next=KEEP_{n}', ("\\\" next=KEEP_{n}",)),
    ("x \\'token: a\\\\nSEC_{n}\\' next=KEEP_{n}", ("next=KEEP_{n}",)),
    ("{{'cfg':'{{\\'token\\':\\'SEC_{n}\\'}}', 'k': 'KEEP_{n}'}}", ("KEEP_{n}",)),
    ("echo '-----BEGIN X----- 'abc api_key=SEC_{n} k=KEEP_{n}", ("k=KEEP_{n}",)),
    ("echo 'x Cookie: a 'b c=KEEP_{n}", ("c=KEEP_{n}",)),
    ('x=\\"abc\\nq \\"token\\": \\"SEC_{n}\\", \\"k\\": \\"KEEP_{n}\\"', ("KEEP_{n}",)),
    ('x "Cookie: a=1 api_key="SEC_{n}" "token": "SEC2_{n}", "k": "KEEP_{n}"', ("KEEP_{n}",)),
    ('x "a api_key="SEC_{n} x" "token": "SEC2_{n}", "k": "KEEP_{n}"', ("KEEP_{n}",)),
    ('x "a token="SEC_{n}" {{"k": "KEEP_{n}", "token": "SEC2_{n}"}}', ("KEEP_{n}",)),
    ('x "a api\\u005fkey="SEC_{n}" "k": "KEEP_{n}"', ('x "a api_key="', "KEEP_{n}")),
    ('{{"\\"api_key\\"": "VAL_{n}", "k": "KEEP_{n}"}}', ('{{"\\"api_key\\"": ', "KEEP_{n}")),
    ('{{"api\\u005fkey\\n": "VAL_{n}", "k": "KEEP_{n}"}}', ('{{"api\\u005fkey\\n": ', "KEEP_{n}")),
    ('"x \'-----BEGIN X-----\' api_key=SEC_{n} k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('"x \\"-----BEGIN X-----\\" api_key=SEC_{n} k=KEEP_{n}', ("k=KEEP_{n}",)),
    ("x b'-----BEGIN X-----' api_key=SEC_{n} k=KEEP_{n}", ("k=KEEP_{n}",)),
    ("curl -H'Authorization: x SEC_{n}' next=KEEP_{n}", ("next=KEEP_{n}",)),
    ("x b'token: SEC_{n}' next=KEEP_{n}", ("next=KEEP_{n}",)),
    ("x':'token: SEC_{n}' next=KEEP_{n}", ("next=KEEP_{n}",)),
    ('-----BEGIN RSA PRIVATE KEY-----\nMII\n"api_key": "SEC_{n}"', ()),
    ('Cookie: k=-----BEGIN RSA PRIVATE KEY-----\nMIISEC_{n}\nAAA', ()),
    ('api_key=-----BEGIN X-----\nMIISEC_{n}', ()),
    ('-----BEGIN RSA PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: "AES-128-CBC,SEC_{n}"\nMIISEC2_{n}\n-----END RSA PRIVATE KEY-----\nnext=KEEP_{n}', ("next=KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\n" "MIISEC_{n}\\n" "-----END X-----") next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('{{"secret": ;SEC_{n}, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": a;SEC_{n}, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": a SEC_{n}, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": 12345SEC_{n}}}', ()),
    ('{{"secret": a&SEC_{n} api_key=SEC2_{n}, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": true, "k": "KEEP_{n}", "b": false}}', ('{{"secret": true, ', '"b": false}}')),
]
# Bugbot v26: one single-quote rule (a contraction at any escape depth is never a quote; after
# a word only a CLI flag or Python prefix opens '...'); escaped line breaks by depth; ';' opens
# a value only with balanced quotes after it; \'...\' layers unescape \' and \\; unquoted JSON
# values keep masked literals whole and stop at embedded assignments; PEM chunks pair only
# with unpaired END lines; an open PEM is swept before tokens, keeping an open quote's closer.
v26 = [
    ("tokens: {{b'a]}}': 'SEC_{n}'}} next=KEEP_{n}", ("next=KEEP_{n}",)),
    ('x \\\\\\"Authorization: abcSECtoken_{n}=\\\\\\"\\\\nnext=KEEP_{n}', ("next=KEEP_{n}",)),
    ('"Authorization: abcSECtoken_{n}="; echo "hi KEEP_{n}"', ('echo "hi KEEP_{n}"',)),
    ('x \\"Authorization: tok b\'x\' SEC_{n}\\nnext=KEEP_{n}\\" z', ("next=KEEP_{n}",)),
    ("-H 'Authorization: x api_key=\\'SEC_{n}", ()),
    ('{{"secret": x(\'token\': \'SEC_{n}\'), "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('x don\\\'t {{"msg": "q\\"", "token": "SEC_{n}"}} can\\\'t k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('x \\\'don\\\'t {{"msg": "a\\\\"", "token": "SEC_{n}"}} can\\\'t\\\' k=KEEP_{n}', ("k=KEEP_{n}",)),
    ("x \\'{{\\\\\\'token\\\\\\':\\\\\\'SEC_{n}\\\\\\'}}\\' k=KEEP_{n}", ("k=KEEP_{n}",)),
    ("don't {{'secret': 'SEC_{n}'}} k=KEEP_{n}", ("k=KEEP_{n}",)),
    ("it's {{'token': 'SEC_{n}'}} and server's k=KEEP_{n}", ("k=KEEP_{n}",)),
    ('users\' {{"secret": "x\'y SEC_{n}"}} k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('x b\'a "token": "SEC_{n} b\' c" k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\n" "KEEP_{n}" "-----BEGIN X-----\\nA\\n-----END X-----")', ('"KEEP_{n}"',)),
    ('k = ("-----BEGIN A-----\\n" "-----BEGIN B-----\\nSEC_{n}" "-----END A-----" "SEC2_{n}" "-----END B-----") next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\n" "MIISEC_{n}\\n" "SEC2_{n}-----END\\u0020X-----tail") next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('{{"secret": a"SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": k="SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": a\\,SEC_{n}\\}}b, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ("{{\"secret\": x 'SEC_{n}', \"k\": \"KEEP_{n}\"}}", ("KEEP_{n}",)),
    ('{{"secret": x:api_key="SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": x Cookie: a, SEC_{n}}}', ()),
    ('{{"secret": x\' "k": "KEEP_{n}"}}', ('"k": "KEEP_{n}"',)),
    ('{{"secret": a "x token=1": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": a "token": "SEC_{n}", "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('Bearer -----BEGIN RSA PRIVATE KEY-----\nMIISEC_{n}\nAAA', ()),
    ('-H "Authorization: tok1\ntok2SEC_{n}\n-----BEGIN X-----\nMII\n"', ('"Authorization: <redacted-token>"',)),
]
# Bugbot v26: a prefixed ' opens whatever it holds unless a "..." around it is open; the ';'
# handoff pairs the strings on its logical line; a ' shell outer has no escapes; raw \x00N\x01 is
# never a placeholder; PEM BEGIN/END lines pair once in order; a scalar keeps its own ' and
# assignment-shaped value; every quote left open before an open PEM keeps its closer.
v27 = [
    ('r\'"\' "token": "SEC_{n} x" k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('u\'a"b\' {{"token": "SEC_{n}"}} \'c\' k=KEEP_{n}', ("k=KEEP_{n}",)),
    ("-H'X: \"a' -H 'Cookie: SEC_{n}' -d \"KEEP_{n} token=\" k=KEEP2_{n}", ('-d "KEEP_{n} token=" k=KEEP2_{n}',)),
    ('tokens: {{"a": r\'a}}"b\', "b": \'SEC_{n}\'}} next=KEEP_{n}', ("next=KEEP_{n}",)),
    ("tokens: {{b'SEC_{n}\n}} KEEP_{n}'}} next=KEEP2_{n}", ("KEEP_{n}'", "next=KEEP2_{n}")),
    ("tokens: {{b'SEC_{n}}} KEEP_{n}", ("KEEP_{n}",)),
    ("k=KEEP_{n} see https://h/b'x {{\"token\": \"SEC_{n}\"}} token=' SEC2_{n}", ("k=KEEP_{n}",)),
    ("x \\\"Authorization: tok b'SEC_{n}\\nnext=KEEP_{n}\\\" z", ("next=KEEP_{n}",)),
    ('msg="failed for b\' \n-----BEGIN X-----\nSEC_{n}\n" k=KEEP_{n}', ('<redacted-pem>"',)),
    ('"Authorization: abctoken=";SEC_{n}"; echo \'a"b\' k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('x \\"Authorization: abctoken=\\";SEC_{n}\\"\\nnext \\"x k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('"Authorization: abcSECtoken_{n}="; echo users\' "hi KEEP_{n}"', ('"hi KEEP_{n}"',)),
    ('x \\"Authorization: abcSECtoken_{n}=\\";x\\" y\\\\n \\"z KEEP_{n}', ('\\";x\\" y\\\\n \\"z KEEP_{n}',)),
    ("-H 'Authorization: x api_key=\\'SEC_{n}' k=KEEP_{n}", ("k=KEEP_{n}",)),
    ("-H 'X-Path: C:\\' -H 'Cookie: SEC_{n}' k=KEEP_{n}", ("k=KEEP_{n}",)),
    ("-H 'Authorization: x api_key=\\'SEC_{n} more KEEP_{n}", ("more KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\n" "A" "-----BEGIN Y-----\\nSEC_{n}" "-----END X-----" "SEC2_{n}" "-----END Y-----") next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\n-----BEGIN Y-----\\nA\\n-----END X-----SEC_{n}" "SEC2_{n}" "-----END Y-----") next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\n-----BEGIN X-----\\nA" "-----END X-----SEC_{n}" "SEC2_{n}-----END X-----") next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\nA" "-----END X-----KEEP_{n}-----END X-----") next=KEEP2_{n}', ("KEEP_{n}", "next=KEEP2_{n}")),
    ('k = ("-----BEGIN X-----\\n" "B" "-----END X----- KEEP2_{n} -----BEGIN Y-----\\n" "SEC_{n}" "-----END Y-----" "KEEP_{n}")', ('"KEEP_{n}"', "KEEP2_{n}")),
    ('tokens: {{"msg": "x", "u": users\' }} next=KEEP_{n}', ("next=KEEP_{n}",)),
    ('{{"secret": token=SEC_{n}, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": abc tokenSEC_{n}=, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ('{{"secret": tokenSEC_{n}=, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ("echo '\n{{\"secret\": a' k=KEEP_{n}", ("' k=KEEP_{n}",)),
    ('k = ("-----BEGIN X-----\\n-----BEGIN X-----\\nA" "-----END X-----SEC_{n}-----END X-----KEEP_{n}") next=KEEP2_{n}', ("KEEP_{n}", "next=KEEP2_{n}")),
    ('{{"secret": a \'SEC_{n}}} k=KEEP_{n}', ("k=KEEP_{n}",)),
    ('{{"secret": a b\'c SEC_{n}, "k": "KEEP_{n}"}}', ("KEEP_{n}",)),
    ("x '{{\"secret\": a' k=KEEP_{n}", ("' k=KEEP_{n}",)),
    ("' -H \"Authorization: tok\nSEC_{n}\n-----BEGIN X-----\nMII\n\"' k", ('"Authorization: <redacted-token>"\'',)),
    ("\"Authorization: tok \\\"x\nSEC_{n}\n-----BEGIN X-----\nMII\n\\\"\" k", ('"Authorization: <redacted-token>"',)),
    ("-H \"Authorization: tok b'x' \nSEC_{n}\n-----BEGIN X-----\nMII\n\"", ('"Authorization: <redacted-token>"',)),
]
# Bugbot v27: a prefixed ' that does not close on its line, or whose closer would open a value,
# is text (open_quotes alone lets an outer one span lines); the ';' handoff weighs the quote closing
# a string; a ' shell outer runs over its glued word; a following assignment defers only when it
# has a value; a quote closes every open one of its kind down to the shallowest it can close.
v28 = [
    ('msg="x token=";echo \'a"\' k=KEEP_{n} password=SEC2_{n}', (";echo 'a\"' k=KEEP_{n} password=<redacted-token>",)),
    ('x \\"token=\\";echo \\"hi \'a\' \\"z k=KEEP_{n} password=SEC2_{n}', (';echo \\"hi', "k=KEEP_{n} password=<redacted-token>")),
    ("-H 'Authorization: SECtok_{n}\nBearer '\"line1\nSEC_{n}\" k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nBasic ':SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ("-H 'Cookie: SECa_{n}\nSECb_{n}=',SEC_{n} k=KEEP_{n}", ("'Cookie: <redacted-token> k=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}'\"tail SEC_{n}\nnext=KEEP_{n}", ("'Authorization: <redacted-token>\nnext=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}',api_key= SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token>',api_key= <redacted-token> k=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nx'abc,api_key= SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token>\nx'abc,api_key= <redacted-token> k=KEEP_{n}",)),
    ("[-H 'Authorization: SECtok_{n}\nSECx_{n}'] KEEP_{n}", ("'Authorization: <redacted-token>'] KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}']SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ("-H 'Cookie: SECa_{n}\nSECb_{n}.'Cookie: SEC_{n}\nk=KEEP_{n}", ("'Cookie: <redacted-token>'Cookie: <redacted-token>\nk=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}',token= | KEEP_{n}", ("'Authorization: <redacted-token> | KEEP_{n}",)),
    ("$(curl -H 'Authorization: SECtok_{n}\nSECx_{n}')|grep KEEP_{n}", ("'Authorization: <redacted-token>')|grep KEEP_{n}",)),
    ("api_key = SECRETPASS_{n}== k=KEEP_{n}", ("api_key = <redacted-token> k=KEEP_{n}",)),
    ('{{"secret": SECa_{n} token="SEC_{n}\nSECb_{n}", "k": "KEEP_{n}"}}', ('"secret": <redacted-token> token="<redacted-token>", "k": "KEEP_{n}"',)),
    ("'a\npassword: SECtoken_{n}=' x k=KEEP_{n}", ("password: <redacted-token>' x k=KEEP_{n}",)),
    ('"a\n\'Authorization: SECx_{n}\n-----BEGIN X-----\nMIISEC2_{n}"SEC_{n}\n\' k=KEEP_{n}', ("'Authorization: <redacted-token>\n<redacted-pem>\"",)),
]
# Bugbot v28: an open quote stack closes past any quote but a shallower "..."; a prefixed ' stays shut
# only before a secret key's closed value; the ';' handoff stays on its logical line; a following
# assignment has a value only where scan_value finds one; a ' shell outer runs over escapes and
# glued strings and stops at shell operators and brackets opened before it.
v29 = [
    # has_value: padding first, then the value's own first characters; quoted key; line key.
    ('"x\ntoken: SECRETPASS_{n}==" y=KEEP_{n}', ('token: <redacted-token>" y=KEEP_{n}',)),
    ("'a\npassword: SECRETPASS_{n}==' k=KEEP_{n}", ("password: <redacted-token>' k=KEEP_{n}",)),
    ('{{"secret": SECa_{n} token="next": "v_{n}", "k": "KEEP_{n}"}}', ('"secret": <redacted-token>"next": "v_{n}", "k": "KEEP_{n}"',)),
    ('"token": Authorization:;SEC_{n}', ('"token": <redacted-token>',)),
    ("'Cookie='Cookie:- SEC_{n}", ("'Cookie=<redacted-token>'Cookie:<redacted-token>",)),
    # closing_quote: a deeper or other-kind quote left open inside closes with its outer one.
    ('token=SEC_{n} msg="a \'b\n-----BEGIN X-----\nMIISEC2_{n}\n" k', ('token=<redacted-token> msg="a \'b\n<redacted-pem>"',)),
    # can_open_single: only a secret key's closed value after the closer keeps a prefixed ' shut.
    ("x = b'a: ' token=SEC_{n} k=KEEP_{n}", ("b'a: ' token=<redacted-token> k=KEEP_{n}",)),
    ("x = b'api_key: 'SEC_{n}' k=KEEP_{n}", ("b'api_key: '<redacted-token>' k=KEEP_{n}",)),
    ('r\':\'{{"token":-\'SEC_{n} k=KEEP_{n}', ('r\':\'{{"token":<redacted-token>',)),
    # opens_value / left_open: the ';' handoff stays on its logical line.
    ('k="x token=";S\n"a" password=SEC_{n} z=KEEP_{n}', ('password=<redacted-token> z=KEEP_{n}',)),
    # outer_end: shell escapes, operators, glued empty strings, brackets opened before the header.
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}'\\ SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}'\\'SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}'>out_{n} k=KEEP_{n}", ("'Authorization: <redacted-token>'>out_{n} k=KEEP_{n}",)),
    ("-H 'Cookie: SECa_{n}\nSECb_{n}.'''SEC_{n}' k=KEEP_{n}", ("'Cookie: <redacted-token> k=KEEP_{n}",)),
    ("] {{ -H 'Authorization: SECtok_{n}\nSECx_{n}']SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ("{{ -H 'Authorization: SECtok_{n}\nSECx_{n}'}} k=KEEP_{n}", ("'Authorization: <redacted-token>'}} k=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}'\"SEC_{n} 'v_{n}' k=KEEP_{n}", ("'Authorization: <redacted-token>'v_{n}' k=KEEP_{n}",)),
    ("-H 'Authorization: SECtok_{n}\nSECx_{n}'(KEEP_{n})", ("'Authorization: <redacted-token>'(KEEP_{n})",)),
    ("[\n-H 'Authorization: SECtok_{n}\nSECx_{n}']SEC_{n} k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ("[ -H 'Authorization: SECtok_{n}\nSECx_{n}'[SEC_{n}]SEC2_{n} k=KEEP_{n}", ("'Authorization: <redacted-token> k=KEEP_{n}",)),
    ('{{"secret": =SEC_{n} token=="', ('{{"secret": <redacted-token>"',)),
]
for tpl, kept in v24 + v25 + v26 + v27 + v28 + v29:
    n += 1
    line = tpl.replace("{n}", str(n)).replace("{{", "{").replace("}}", "}")
    out = mod.redact(line)
    try:
        out.encode("utf-8")
    except UnicodeEncodeError as err:
        bad.append(f"case {n} output does not encode: {err}")
        continue
    leaked = [s for s in re.findall(r"SEC\w*_%d\b" % n, line) if s in out]
    lost = [k.format(n=n) for k in kept if k.format(n=n) not in out]
    if leaked or lost or "\x00" in out or "\x01" in out:
        bad.append(f"case {n} {line[:300]!r}: leaked={leaked} lost={lost} out={out[:400]!r}")
# Scanner invariants that masking keeps out of redact()'s reach: where a header or literal ends.
scans = [
    (mod.escaped_header_end, 'Authorization: x api_key=\\\\\\\\\\"SEC', 0, '\\"', 29),
    (mod.escaped_header_end, 'Authorization: x api_key=\\"SEC', 0, '\\"', 17),
    (mod.escaped_header_end, "Authorization: a 'x\\\\' y\\nnext\\\" z", 0, '\\"', 24),
    (mod.escaped_header_end, "Authorization: tok b' c\\nnext\\\" z", 0, '\\"', 23),
    (mod.escaped_header_end, "Cookie: a=b\\\"x\\nnext\\' z", 0, "\\'", 20),
    (mod.header_end, "Authorization: it's SEC' tail", 0, "'", 23),
    (mod.header_end, "Authorization: x api_key=\\\\' SEC", 0, "'", 27),
    (mod.header_end, "Authorization: x api_key=\\'SEC", 0, "'", 30),
    (mod.escaped_header_end, "Authorization: a\\\\'x\\nnext\\\" z", 0, '\\"', 26),
    (mod.literal_end, "'ab 'cd' x", 0, 0, (4, True)),
    (mod.literal_end, 'x \\"abc\\nq \\"token\\"', 3, 1, (7, False)),
    (mod.header_end, "Authorization: C:\\' -H 'Cookie: x'", 0, "'", 18),
    (mod.escaped_header_end, "Authorization: a '\x000\x01\nnext", 0, '\\"', 21),
    (mod.json_scalar_end, 'a "\x000\x01"x, b', 0, False, 1),
    (mod.json_scalar_end, 'a "\x000\x01"x, b', 0, True, 8),
    (mod.can_open_single, 'r\'"\'', 1, None, True),
    (mod.can_open_single, 'r\'"\'', 1, 0, False),
    (mod.can_open_single, "https://x/b'y'", 11, None, False),
    (mod.can_open_single, "(b'y'", 2, None, True),
    (lambda t, i, a: mod.is_contraction(t, i), "x b'SEC'", 3, None, False),
    (lambda t, i, a: mod.is_contraction(t, i), "don't", 3, None, True),
    (mod.is_escaped_break, "\\\\n", 1, 1, False),
    (mod.is_escaped_break, "\\\\n", 0, 2, True),
    (mod.opens_value, 'k=";S"; echo \'a"b\' z', 2, 0, True),
    (mod.opens_value, 'k=";S"; echo "hi', 2, 0, False),
    (mod.opens_value, 'k=\\";S\\"\\nnext \\"x', 3, 1, True),
    (mod.open_quote_closer, "' \"A\n-----BEGIN X-----\nM\n\"' z", 5, False, "\"'"),
    (mod.open_quotes, "\"a b' \n", 7, False, [('"', 0)]),
    (mod.opens_value, 'k=\\";S\\" " \\"x', 3, 1, True),
    (mod.opens_value, 'k=";S"; users\' "x \'y', 2, 0, False),
    (mod.can_open_single, "x b'a\nb' y", 3, None, False),
    (lambda t, i, a: mod.can_open_single(t, i, a, True), "x b'a\nb' y", 3, None, True),
    (lambda t, i, a: mod.can_open_single(t, i, a, True), "\"x b'a\nb' y", 4, 0, False),
    (mod.can_open_single, "b'a: 'x y", 1, None, True),
    (mod.can_open_single, "b'api_key: 'x' y", 1, None, False),
    (mod.can_open_single, "b'a: ' y", 1, None, True),
    (mod.can_open_single, "\\\"m b'a\\nb' \\\"", 5, 1, False),
    (mod.escaped_header_end, "Authorization: tok b'SEC\\nnext=KEEP' \\\" z", 0, '\\"', 24),
    (mod.opens_value, 'msg="x token=";echo \'a"\' k', 13, 0, False),
    (mod.opens_value, '";b\'"\'', 0, 0, False),
    (mod.open_quotes, '"a \\"b " x', 10, False, []),
    (mod.open_quote_closer, '"a \\"b\n-----BEGIN X-----\nM" x" z', 7, False, '"'),
    (mod.open_quote_closer, "'a\n-----BEGIN X-----\n'\x000\x01' z", 3, True, ""),
    (mod.open_quote_closer, '"a\n\'Authorization: x\n-----BEGIN X-----\nMII"abc\n\' k', 21, False, '"'),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), a), "api_key = SECRETPASS== z", 10, False, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), a), "token=| x", 0, False, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), a), "Cookie: ] x", 0, False, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), a), "Cookie: x", 0, False, True),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), a), "'a token=' x", 3, False, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), a), "token='x' y", 0, False, True),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), a), "Cookie: \nx", 0, False, False),
    (mod.can_open_single, "r':'\"token\"", 1, None, True),
    (mod.open_quotes, "u'a\nb", 5, False, [("'", 0)]),
    (mod.opens_value, 'k=";S"; echo \'a', 2, 0, True),
    (lambda t, i, a: [mod.opens_value(t, p, 1) for p in (1, i)][-1], "\\'; x \\' \\\"; y \\\" ' \\\"z", 10, None, False),
    (mod.opens_value, "\\'; x \\' b\\'a \" \\' z", 1, 1, True),
    (lambda t, i, a: [mod.open_quotes(t, e, a) for e in (5, 9, i)][-1], "'a' \"b\" c", 2, False, [("'", 0)]),
    (lambda t, i, a: [mod.open_quotes(t, i, m) for m in (False, True)][-1], '"a "\x000\x01" b', 5, None, [('"', 0)]),
    (lambda t, i, a: mod.closing_quote(a, t, i), '"', 0, [('"', 0), ("'", 0)], 0),
    (lambda t, i, a: mod.closing_quote(a, t, i), "'", 1, [("'", 1), ("'", 0)], 0),
    (lambda t, i, a: mod.closing_quote(a, t, i), "'", 1, [("'", 1), ('"', 0)], None),
    (lambda t, i, a: mod.closing_quote(a, t, i), '"', 0, [('"', 1), ("'", 2)], 0),
    (mod.open_quotes, '{"secret": "a \'b", "k": 1}', 19, False, []),
    (mod.can_open_single, "b'api_key: 'x y", 1, None, True),
    (mod.can_open_single, "b'token: ';y' ", 1, None, True),
    (lambda t, i, a: "<redacted-token>" in mod.redact(t * i), "b'x token: ';y' ", 3000, None, True),
    (mod.opens_value, 'k=";"\'"\\" a', 2, 0, False),
    (mod.opens_value, 'k=";"\\""\\\';', 2, 0, False),
    (mod.opens_value, 'k=";S"\n"a', 2, 0, True),
    (lambda t, i, a: mod.left_open(t, i, a, '"'), 'x "b\nc"', 0, 0, (4, ('"', 0), True)),
    (lambda t, i, a: mod.left_open(t, i, a, '"'), 'x \\"a" b\\" c', 0, 1, (5, ('"', 1), True)),
    (lambda t, i, a: mod.left_open(t, i, a, '"'), "x 'a' b", 0, 0, (7, None, False)),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), "token=ab", 0, 6, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), "token=ab", 0, 7, True),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), '"x\ntoken: SECRETPASS==" y', 10, None, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), 'token="next": 1', 0, None, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), "Cookie:;x", 0, None, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), "token=\\x", 0, 7, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), "token=\\x", 0, 8, True),
    (mod.outer_end, "'Authorization: a'\\", 15, 17, 19),
    (mod.outer_end, "'Authorization: a'\\'b c", 15, 17, 21),
    (mod.outer_end, "'Authorization: a'b>c", 15, 17, 19),
    (mod.outer_end, "[ 'Authorization: a']b", 17, 19, 19),
    (mod.outer_end, "] { 'Authorization: a']b c", 19, 21, 24),
    (mod.outer_end, "'Authorization: a'b,api_key=x", 15, 17, 19),
    (lambda t, i, a: mod.closing_quote(a, t, i), "'", 0, [("'", 0), ('"', 0)], 0),
    (lambda t, i, a: mod.closing_quote(a, t, i), "'", 0, [("'", 0), ('"', 1)], 0),
    (lambda t, i, a: [mod.left_open(t, i, 0, q) for q in "'\""][-1], "x 'a", 0, None, (4, ("'", 0), False)),
    (mod.opens_value, 'k="; x"\'" b\'c"', 2, 0, False),
    (lambda t, i, a: mod.has_value(t, mod.lead_re().match(t, i), False, a), 'x \\"Cookie: \\nnext\\" z', 4, None, False),
    (lambda t, i, a: mod.left_open(t, i, a, '"'), "x \\'a\" b\\' c", 0, 1, (5, ("'", 1), False)),
]
for fn, text, i, arg, want in scans:
    n += 1
    got = fn(text, i, arg)
    if got != want:
        bad.append(f"case {n} v25 {fn.__name__}({text!r}, {i}, {arg!r}) = {got!r}, want {want!r}")
if bad:
    print("redact.py v19 header matrix failed (%d of %d):\n%s" % (len(bad), n, "\n".join(bad[:5])), file=sys.stderr)
    sys.exit(1)
PY
  assert_no_host_tools "$tmp"
}

# ==============================================================================
# AC7: Bugbot v3 regressions:
#   1. Standalone --rollback / `make rollback` after a `failed` or `pending-*`
#      Helm revision defaults to the last healthy revision (cur_rev) with both
#      1 healthy revision and 2+ healthy revisions, and fails closed when zero
#      healthy revisions exist.
#   2. Unified WIF self-impersonation detection across BOTH `make cloud-up` and
#      `make cloud-down` (NO_IMPERSONATE=1, IMPERSONATE_SA=none,
#      GCP_SERVICE_ACCOUNT, CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE,
#      GOOGLE_APPLICATION_CREDENTIALS, and active gcloud account).
# ==============================================================================
test_AC7_rollback_after_failed_revision_and_unified_cloud_lifecycle_wif() {
  local tmp
  tmp="$(mktemp -d)"
  trap "stop_mock_fleet_server '$tmp/state'; rm -rf '$tmp'" EXIT

  local mirror="$tmp/mirror"
  local state="$tmp/state"
  mkdir -p "$mirror" "$state" "$tmp/bin" "$tmp/tf-envs/dev"

  local hash180="1111222233334444555566667777888899990000"
  local ver180="0.1.0.180.${hash180:0:9}"
  local hash184="a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"
  local ver184="0.1.0.184.${hash184:0:9}"
  local hash190="f9e8d7c6b5a4938271605f4e3d2c1b0a98765432"
  local ver190="0.1.0.190.${hash190:0:9}"

  write_release_json "$tmp/release-184.json" 184 "$hash184" "a"
  write_release_json "$tmp/release-190.json" 190 "$hash190" "b"
  write_tf_outputs_json "$tmp/tf-outputs.json" "dev"

  bash scripts/release/index.sh --file "$tmp/release-184.json" --local-dir "$mirror" >/dev/null
  bash scripts/release/index.sh --file "$tmp/release-190.json" --local-dir "$mirror" >/dev/null

  create_mock_helm "$tmp/bin/helm"
  create_mock_kubectl "$tmp/bin/kubectl"

  # --- 1A. Standalone --rollback with 1 healthy revision (rev 1) + 1 failed revision (rev 2) ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "deployed", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 2, "status": "failed", "description": "version=${ver190}", "app_version": "${ver190}"}
]
EOF
  printf '%s\n' "$ver190" >"$state/current_version"
  rm -f "$state/helm.log"

  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-failed-1h.out" 2>&1
  grep -q '^rollback hugo 1 ' "$state/helm.log" \
    || { echo "expected rollback to rev 1 after rev 2 failed; helm.log: $(cat "$state/helm.log")" >&2; return 1; }
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ]
  grep -Fq "$ver190" "$tmp/rb-failed-1h.out"
  grep -Fq "$ver184" "$tmp/rb-failed-1h.out"

  # --- 1B. Standalone --rollback with 2 healthy revisions (rev 1, rev 2) + 1 failed revision (rev 3) ---
  # Must roll back to rev 2 (ver184), NOT skip rev 2 to rev 1 (ver180)!
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver180}", "app_version": "${ver180}"},
  {"revision": 2, "status": "superseded", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 3, "status": "failed", "description": "version=${ver190}", "app_version": "${ver190}"}
]
EOF
  printf '%s\n' "$ver190" >"$state/current_version"
  rm -f "$state/helm.log"

  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-failed-2h.out" 2>&1
  grep -q '^rollback hugo 2 ' "$state/helm.log" \
    || { echo "expected rollback to rev 2 (not rev 1) after rev 3 failed; helm.log: $(cat "$state/helm.log")" >&2; return 1; }
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ]
  grep -Fq "$ver190" "$tmp/rb-failed-2h.out"
  grep -Fq "$ver184" "$tmp/rb-failed-2h.out"

  # --- 1C. Standalone --rollback with 1 healthy revision (rev 1) + 1 pending-upgrade revision (rev 2) ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "deployed", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 2, "status": "pending-upgrade", "description": "version=${ver190}", "app_version": "${ver190}"}
]
EOF
  printf '%s\n' "$ver190" >"$state/current_version"
  rm -f "$state/helm.log"

  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-pending.out" 2>&1
  grep -q '^rollback hugo 1 ' "$state/helm.log" \
    || { echo "expected rollback to rev 1 after rev 2 pending-upgrade; helm.log: $(cat "$state/helm.log")" >&2; return 1; }
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver184" ]

  # --- 1D. Standalone --rollback with zero healthy revisions (only failed rev 1) fails closed ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "failed", "description": "version=${ver190}", "app_version": "${ver190}"}
]
EOF
  local rc=0
  set +e
  MOCK_HELM_STATE_DIR="$state" \
  HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-0h.out" 2>"$tmp/rb-0h.err"
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || { echo "expected rollback to fail when zero healthy revisions exist" >&2; return 1; }
  grep -Fq "no healthy revision available" "$tmp/rb-0h.err"

  # --- 1F. After an automatic rollback (rev 4 "Rollback to 2"), the rolled-back-from rev 3 is
  #         superseded but broken: a later standalone --rollback goes to rev 1, never rev 3 ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver180}", "app_version": "${ver180}"},
  {"revision": 2, "status": "superseded", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 3, "status": "superseded", "description": "version=${ver190}", "app_version": "${ver190}"},
  {"revision": 4, "status": "deployed", "description": "Rollback to 2", "app_version": "0.1.0"}
]
EOF
  printf '%s\n' "$ver184" >"$state/current_version"
  rm -f "$state/helm.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-after-auto.out" 2>&1
  grep -q '^rollback hugo 1 ' "$state/helm.log" \
    || { echo "--rollback after an automatic rollback did not skip the broken rev 3: $(cat "$state/helm.log")" >&2; return 1; }
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver180" ]

  # --- 1G. --revision must be a positive integer ---
  rc=0
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/deploy.sh --rollback --env dev --revision 0 >/dev/null 2>"$tmp/rb-rev0.err" || rc=$?
  [ "$rc" -ne 0 ] || { echo "--revision 0 was accepted" >&2; return 1; }
  grep -Fq "invalid --revision '0' (expected positive integer)" "$tmp/rb-rev0.err"
  local empty_flag
  for empty_flag in --revision= --env= --rel= --project= --tf-dir= --tf-outputs= --helm-timeout= --chart= \
    --smoke-cmd= --api-url= --web-url=; do
    rc=0
    MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
      bash scripts/deploy/deploy.sh --rollback --env dev "$empty_flag" >/dev/null 2>"$tmp/rb-empty.err" || rc=$?
    [ "$rc" -eq 2 ] || { echo "${empty_flag} with an empty value exited ${rc}" >&2; return 1; }
    grep -Fq "error: ${empty_flag%=} requires a value" "$tmp/rb-empty.err"
  done

  # --- 1H. An explicit --tf-outputs that cannot be read fails rollback mode with 2 (as deploy
  #         mode does), even with --namespace given; a failed `helm rollback` is a failure (1).
  local rb_ns
  for rb_ns in "" hugo; do
    rc=0
    rm -f "$state/helm.log"
    MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" NAMESPACE="$rb_ns" \
      bash scripts/deploy/deploy.sh --rollback --env dev --tf-outputs "$tmp/no-such-outputs.json" >/dev/null 2>"$tmp/rb-unread.err" || rc=$?
    [ "$rc" -eq 2 ] || { echo "rollback with an unreadable --tf-outputs (namespace '${rb_ns}') exited ${rc}: $(cat "$tmp/rb-unread.err")" >&2; return 1; }
    grep -Fq "error: --tf-outputs file not readable: $tmp/no-such-outputs.json" "$tmp/rb-unread.err"
    ! grep -q 'rollback' "$state/helm.log" 2>/dev/null || return 1
  done
  cat >"$tmp/bin/helm-rb-fail" <<'EOF'
#!/usr/bin/env bash
echo "Error: rollback hugo failed: timed out waiting for the condition" >&2
exit 1
EOF
  chmod +x "$tmp/bin/helm-rb-fail"
  mkdir -p "$tmp/rb-fn"
  rc=0
  (
    set +e
    eval "$(sed -n '/^perform_rollback() {$/,/^}$/p' scripts/deploy/deploy.sh)"
    redact_cloud_stderr() { cat; }
    HELM_BIN="$tmp/bin/helm-rb-fail" NAMESPACE=hugo RELEASE_NAME=hugo HELM_TIMEOUT=5s work_dir="$tmp/rb-fn"
    perform_rollback "smoke failed" "0.1.0.190.aaaaaaaaa" 1 "0.1.0.184.bbbbbbbbb" 2>"$tmp/rb-fn.err"
  ) || rc=$?
  [ "$rc" -eq 1 ] || { echo "perform_rollback returned ${rc} after helm rollback failed" >&2; return 1; }
  grep -Fq 'error: helm rollback failed (failed version 0.1.0.190.aaaaaaaaa -> target previous version 0.1.0.184.bbbbbbbbb' "$tmp/rb-fn.err"

  # --- 1H. A manual rollback across healthy releases (rev 6 "Rollback to 3") leaves revs 2-3
  #         valid: the next --rollback goes to rev 2, the release before rev 3 ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver180}", "app_version": "${ver180}"},
  {"revision": 2, "status": "superseded", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 3, "status": "superseded", "description": "version=${ver190}", "app_version": "${ver190}"},
  {"revision": 4, "status": "superseded", "description": "Rollback to 1", "app_version": "0.1.0"},
  {"revision": 5, "status": "superseded", "description": "version=${ver190}", "app_version": "${ver190}"},
  {"revision": 6, "status": "deployed", "description": "Rollback to 3", "app_version": "0.1.0"}
]
EOF
  printf '%s\n' "$ver190" >"$state/current_version"
  rm -f "$state/helm.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-manual.out" 2>&1
  grep -q '^rollback hugo 2 ' "$state/helm.log" \
    || { echo "--rollback after a manual rollback skipped healthy rev 2: $(cat "$state/helm.log")" >&2; return 1; }

  # --- 1I. A failed rollback attempt that a later release superseded is never a target ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver180}", "app_version": "${ver180}"},
  {"revision": 2, "status": "superseded", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 3, "status": "superseded", "description": "Rollback \"hugo\" failed: timed out waiting for the condition", "app_version": "0.1.0"},
  {"revision": 4, "status": "deployed", "description": "version=${ver190}", "app_version": "${ver190}"}
]
EOF
  rm -f "$state/helm.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-failed-rb.out" 2>&1
  grep -q '^rollback hugo 2 ' "$state/helm.log" \
    || { echo "--rollback picked a failed rollback revision: $(cat "$state/helm.log")" >&2; return 1; }

  # --- 1J. make rollback DRY_RUN=1 reports the target and leaves Helm untouched ---
  rm -f "$state/helm.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev DRY_RUN=1 >"$tmp/rb-dry.out" 2>&1 \
    || { echo "make rollback DRY_RUN=1 failed: $(cat "$tmp/rb-dry.out")" >&2; return 1; }
  grep -Fq "rollback: dry-run would roll back hugo/hugo from version ${ver184} (revision 5) to version ${ver180} (revision 1)" "$tmp/rb-dry.out" \
    || { echo "make rollback DRY_RUN=1 did not report its target: $(cat "$tmp/rb-dry.out")" >&2; return 1; }
  ! grep -q '^rollback ' "$state/helm.log" || { echo "make rollback DRY_RUN=1 rolled back" >&2; return 1; }

  #     A failed "Rollback to N" row is not a copy of N: a later rollback onto it keeps rev 3 as
  #     its base, so the previous release is rev 2.
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver180}", "app_version": "${ver180}"},
  {"revision": 2, "status": "superseded", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 3, "status": "failed", "description": "Rollback to 1", "app_version": "0.1.0"},
  {"revision": 4, "status": "deployed", "description": "Rollback to 3", "app_version": "${ver190}"}
]
EOF
  rm -f "$state/helm.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev DRY_RUN=1 >"$tmp/rb-dry-failed-base.out" 2>&1 \
    || { echo "dry-run rollback over a failed rollback base failed: $(cat "$tmp/rb-dry-failed-base.out")" >&2; return 1; }
  grep -Fq "to version ${ver184} (revision 2)" "$tmp/rb-dry-failed-base.out" \
    || { echo "a failed rollback row was used as a rollback base: $(cat "$tmp/rb-dry-failed-base.out")" >&2; return 1; }

  # --- 1K. A deployed row is current whatever its description says; a superseded row left with
  #         an in-progress description (interrupted) is never a rollback target ---
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver180}", "app_version": "${ver180}"},
  {"revision": 2, "status": "superseded", "description": "Preparing upgrade", "app_version": "${ver184}"},
  {"revision": 3, "status": "deployed", "description": "Upgrade complete; post-upgrade hook failed to notify", "app_version": "${ver190}"}
]
EOF
  rm -f "$state/helm.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" \
    make --no-print-directory rollback ENV=dev DRY_RUN=1 >"$tmp/rb-dry-interrupted.out" 2>&1 \
    || { echo "dry-run rollback over an interrupted revision failed: $(cat "$tmp/rb-dry-interrupted.out")" >&2; return 1; }
  grep -Fq "from version ${ver190} (revision 3) to version ${ver180} (revision 1)" "$tmp/rb-dry-interrupted.out" \
    || { echo "deployed/interrupted revisions misclassified: $(cat "$tmp/rb-dry-interrupted.out")" >&2; return 1; }

  # --- 1E. Standalone --rollback finds the namespace the way `make deploy` does: from
  #         --tf-outputs / TF_OUTPUTS, else from an initialized --tf-dir, else `hugo` ---
  python3 - "$tmp/tf-outputs.json" "$tmp/tf-outputs-ns.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["workload_identities"]["value"]["api"]["namespace"] = "hugo-tf-ns"
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  rb_ns_reset() {
    cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "deployed", "description": "version=${ver184}", "app_version": "${ver184}"},
  {"revision": 2, "status": "failed", "description": "version=${ver190}", "app_version": "${ver190}"}
]
EOF
    printf '%s\n' "$ver190" >"$state/current_version"
    rm -f "$state/helm.log"
  }
  rb_ns_reset
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" TF_OUTPUTS="$tmp/tf-outputs-ns.json" \
    make --no-print-directory rollback ENV=dev >"$tmp/rb-ns-out.out" 2>&1
  grep -q '^history hugo -n hugo-tf-ns ' "$state/helm.log" \
    || { echo "--rollback ignored workload_identities.api.namespace from TF_OUTPUTS: $(cat "$state/helm.log")" >&2; return 1; }
  grep -q '^rollback hugo 1 -n hugo-tf-ns ' "$state/helm.log"

  local rb_tf="$tmp/tf-envs-rb/dev"
  mkdir -p "$rb_tf/.terraform"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"hugo-installer@hugo-test-proj.iam.gserviceaccount.com"}}}' \
    >"$rb_tf/.terraform/terraform.tfstate"
  cat >"$tmp/bin/tf-rb" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"$state/tf-rb.log"
if [[ " \$* " == *" output -json "* ]]; then
  [ ! -e "$state/tf-rb-fail" ] || { echo "Error: state lock" >&2; exit 1; }
  cat "$tmp/tf-outputs-ns.json"
fi
exit 0
EOF
  chmod +x "$tmp/bin/tf-rb"
  rb_ns_reset
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/tf-rb" \
    make --no-print-directory rollback ENV=dev TF_DIR="$rb_tf" >"$tmp/rb-ns-dir.out" 2>&1
  grep -q '^rollback hugo 1 -n hugo-tf-ns ' "$state/helm.log" \
    || { echo "--rollback ignored the namespace from --tf-dir outputs: $(cat "$state/helm.log") $(cat "$tmp/rb-ns-dir.out")" >&2; return 1; }
  grep -Fxq -- "-chdir=$rb_tf output -json" "$state/tf-rb.log"
  ! grep -q ' init' "$state/tf-rb.log" || { echo "--rollback re-initialized Terraform" >&2; return 1; }

  #    A fresh checkout (no .terraform) is initialized against this project's state before the
  #    namespace is read, and a failing `terraform output` stops the rollback instead of
  #    silently rolling back namespace `hugo`.
  local rb_fresh="$tmp/tf-envs-rb-fresh/dev"
  mkdir -p "$rb_fresh"
  rb_ns_reset
  rm -f "$state/tf-rb.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/tf-rb" \
    make --no-print-directory rollback ENV=dev PROJECT=hugo-test-proj TF_DIR="$rb_fresh" >"$tmp/rb-ns-fresh.out" 2>&1 \
    || { echo "--rollback on a fresh TF_DIR failed: $(cat "$tmp/rb-ns-fresh.out")" >&2; return 1; }
  grep -q -- "-chdir=$rb_fresh init -input=false -reconfigure .*-backend-config=bucket=hugo-test-proj-hugo-tfstate" "$state/tf-rb.log" \
    || { echo "--rollback did not initialize a fresh TF_DIR: $(cat "$state/tf-rb.log")" >&2; return 1; }
  grep -q '^rollback hugo 1 -n hugo-tf-ns ' "$state/helm.log"
  rb_ns_reset
  touch "$state/tf-rb-fail"
  rc=0
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/tf-rb" \
    make --no-print-directory rollback ENV=dev TF_DIR="$rb_tf" >"$tmp/rb-ns-fail.out" 2>&1 || rc=$?
  rm -f "$state/tf-rb-fail"
  [ "$rc" -ne 0 ] || { echo "--rollback ignored a failing terraform output" >&2; return 1; }
  grep -Fq "failed to read Terraform outputs from $rb_tf" "$tmp/rb-ns-fail.out"
  [ ! -e "$state/helm.log" ] || { echo "--rollback touched Helm after terraform output failed: $(cat "$state/helm.log")" >&2; return 1; }

  # A cached backend of another project is never read: TF_DIR is re-initialized against the
  # target project's state before its namespace is read.
  rb_ns_reset
  rm -f "$state/tf-rb.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/tf-rb" \
    bash scripts/deploy/deploy.sh --rollback --env dev --tf-dir "$rb_tf" --project other-proj-123 >"$tmp/rb-ns-foreign.out" 2>&1
  head -n1 "$state/tf-rb.log" | grep -q -- "-chdir=$rb_tf init -input=false -reconfigure -backend-config=bucket=other-proj-123-hugo-tfstate" \
    || { echo "--rollback read another project's cached backend: $(cat "$state/tf-rb.log")" >&2; return 1; }
  grep -q '^rollback hugo 1 -n hugo-tf-ns ' "$state/helm.log"

  # --- 2. Unified WIF self-impersonation detection in BOTH cloud-down and cloud-up ---
  cat >"$tmp/tf-envs/dev/backend.hcl" <<'EOF'
bucket                      = "hugo-test-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
EOF

  cat >"$tmp/wif-creds.json" <<'EOF'
{
  "type": "external_account",
  "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/hugo-installer@hugo-test-proj.iam.gserviceaccount.com:generateAccessToken"
}
EOF

  cat >"$tmp/bin/terraform" <<EOF
#!/usr/bin/env bash
set -euo pipefail
STATE_DIR="\${MOCK_HELM_STATE_DIR:?}"
printf 'SA=%s PROJECT=%s REGION=%s ARGS=%s\n' \
  "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "\${TF_VAR_project_id:-}" \
  "\${TF_VAR_region:-}" \
  "\$*" >>"\$STATE_DIR/terraform.log"
if [ -r "/proc/\$PPID/cmdline" ]; then
  caller="\$(tr '\0' ' ' <"/proc/\$PPID/cmdline" 2>/dev/null || true)"
else
  caller="\$(ps -o args= -p "\$PPID" 2>/dev/null || true)"
fi
printf 'CALLER=%s|ARGS=%s\n' "\$caller" "\$*" >>"\$STATE_DIR/terraform-callers.log"
if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ]; then
  if [ -n "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" ] || [[ " \$* " == *"impersonate_service_account"* ]] || [[ " \$* " == *"-backend-config=backend.hcl"* ]]; then
    echo "ERROR: FAILED_PRECONDITION: Terraform attempted self-impersonation" >&2
    exit 1
  fi
fi
chdir=""
for a in "\$@"; do
  if [[ "\$a" == -chdir=* ]]; then
    chdir="\${a#-chdir=}"
  fi
done
if [[ " \$* " == *" init "* ]]; then
  mkdir -p "\${chdir}/.terraform"
  python3 - "\${chdir}" "\$@" <<'PYMOCK'
import json, os, sys
chdir, cfg = sys.argv[1], {}
for a in sys.argv[2:]:
    if not a.startswith("-backend-config="):
        continue
    v = a[len("-backend-config="):]
    if "=" in v:
        k, val = v.split("=", 1)
        cfg[k] = val
    elif os.path.isfile(os.path.join(chdir, v)):
        for line in open(os.path.join(chdir, v), encoding="utf-8"):
            if "=" in line:
                k, val = line.split("=", 1)
                cfg[k.strip()] = val.strip().strip('"')
with open(os.path.join(chdir, ".terraform", "terraform.tfstate"), "w", encoding="utf-8") as fh:
    json.dump({"backend": {"type": "gcs", "config": cfg}}, fh)
PYMOCK
  exit 0
fi
if [[ " \$* " == *" output -json"* ]]; then
  cat "${tmp}/tf-outputs.json"
  exit 0
fi
exit 0
EOF
  chmod +x "$tmp/bin/terraform"

  cat >"$tmp/bin/gcloud" <<EOF
#!/usr/bin/env bash
set -euo pipefail
STATE_DIR="\${MOCK_HELM_STATE_DIR:?}"
printf 'ENV_IMP=%s ARGS=%s\n' "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >>"\$STATE_DIR/gcloud.log"
if [ "\${1:-}" = "config" ] && [ "\${2:-}" = "get-value" ] && [ "\${3:-}" = "account" ]; then
  printf '%s\n' "\${MOCK_GCLOUD_ACCOUNT:-}"
  exit 0
fi
for a in "\$@"; do
  case "\$a" in
    --impersonate-service-account=*)
      if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ]; then
        echo "ERROR: FAILED_PRECONDITION: gcloud attempted self-impersonation (\$a)" >&2
        exit 1
      fi
      ;;
  esac
done
if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ] && [ -n "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" ]; then
  echo "ERROR: FAILED_PRECONDITION: CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT leaked into gcloud" >&2
  exit 1
fi
case "\${1:-}" in --impersonate-service-account=*) shift ;; esac
if [ "\${1:-}" = "auth" ] && [ "\${2:-}" = "print-access-token" ]; then
  printf 'fake-wif-token\n'
  exit 0
fi
if [ "\${1:-}" = "container" ] && [ "\${2:-}" = "clusters" ] && [ "\${3:-}" = "get-credentials" ]; then
  exit 0
fi
if [ "\${1:-}" = "storage" ] && [ "\${2:-}" = "buckets" ] && [ "\${3:-}" = "describe" ]; then
  printf 'hugo-test-releases\n'
  exit 0
fi
if [ "\${1:-}" = "storage" ] && [ "\${2:-}" = "cat" ]; then
  uri="\${3}"
  rel_path="\${uri#gs://hugo-test-releases/}"
  if [ -f "${mirror}/\${rel_path}" ]; then
    cat "${mirror}/\${rel_path}"
    exit 0
  fi
  echo "ERROR: (gcloud.storage.cat) The following URLs matched no objects or files: \${uri}" >&2
  exit 1
fi
exit 1
EOF
  chmod +x "$tmp/bin/gcloud"

  # 2A. Test cloud-down under ALL WIF / self-impersonation signals (IMPERSONATE_SA=none,
  #     GCP_SERVICE_ACCOUNT, CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE, GOOGLE_APPLICATION_CREDENTIALS,
  #     and the active account of GCLOUD_BIN, which only reaches impersonation.sh via --gcloud-bin).
  local sig
  for sig in imp_none gcp_sa cloudsdk_cred google_adc gcloud_account; do
    rm -f "$state/terraform.log" "$state/gcloud.log" "$state/helm.log"
    case "$sig" in
      imp_none)
        MOCK_HELM_STATE_DIR="$state" MOCK_REJECT_SELF_IMP=1 MOCK_GCLOUD_ACCOUNT="(unset)" \
        GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
        CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
        IMPERSONATE_SA=none \
        GCLOUD_BIN="$tmp/bin/gcloud" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/terraform" \
        TF_ENVS_DIR="$tmp/tf-envs" \
          make --no-print-directory cloud-down ENV=dev PROJECT=hugo-test-proj >/dev/null
        ;;
      gcp_sa)
        MOCK_HELM_STATE_DIR="$state" MOCK_REJECT_SELF_IMP=1 MOCK_GCLOUD_ACCOUNT="(unset)" \
        GCP_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
        GCLOUD_BIN="$tmp/bin/gcloud" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/terraform" \
        TF_ENVS_DIR="$tmp/tf-envs" \
          make --no-print-directory cloud-down ENV=dev PROJECT=hugo-test-proj >/dev/null
        ;;
      cloudsdk_cred)
        MOCK_HELM_STATE_DIR="$state" MOCK_REJECT_SELF_IMP=1 MOCK_GCLOUD_ACCOUNT="(unset)" \
        CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="$tmp/wif-creds.json" \
        GCLOUD_BIN="$tmp/bin/gcloud" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/terraform" \
        TF_ENVS_DIR="$tmp/tf-envs" \
          make --no-print-directory cloud-down ENV=dev >/dev/null
        ;;
      google_adc)
        MOCK_HELM_STATE_DIR="$state" MOCK_REJECT_SELF_IMP=1 MOCK_GCLOUD_ACCOUNT="(unset)" \
        GOOGLE_APPLICATION_CREDENTIALS="$tmp/wif-creds.json" \
        GCLOUD_BIN="$tmp/bin/gcloud" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/terraform" \
        TF_ENVS_DIR="$tmp/tf-envs" \
          make --no-print-directory cloud-down ENV=dev >/dev/null
        ;;
      gcloud_account)
        MOCK_HELM_STATE_DIR="$state" MOCK_REJECT_SELF_IMP=1 \
        MOCK_GCLOUD_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
        GCLOUD_BIN="$tmp/bin/gcloud" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/terraform" \
        TF_ENVS_DIR="$tmp/tf-envs" \
          make --no-print-directory cloud-down ENV=dev PROJECT=hugo-test-proj >/dev/null
        grep -q 'ARGS=config get-value account' "$state/gcloud.log" \
          || { echo "cloud-down never asked GCLOUD_BIN for the active account: $(cat "$state/gcloud.log")" >&2; return 1; }
        ;;
    esac
    [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
    ! grep -q 'impersonate' "$state/terraform.log" \
      || { echo "cloud-down leaked impersonation under signal ${sig}: $(cat "$state/terraform.log")" >&2; return 1; }
    grep -q 'destroy -input=false -auto-approve' "$state/terraform.log"
    # helm uninstall runs only after impersonation is detected and unset (its failure is
    # swallowed by `|| true`, so the mock's REJECTED marker is the only evidence).
    grep -q '^uninstall hugo -n hugo --wait --ignore-not-found$' "$state/helm.log" \
      || { echo "cloud-down did not run helm uninstall under signal ${sig}: $(cat "$state/helm.log" 2>/dev/null)" >&2; return 1; }
    ! grep -q '^REJECTED' "$state/helm.log" \
      || { echo "cloud-down ran helm uninstall with impersonation env under signal ${sig}" >&2; return 1; }
  done

  # 2B. Test cloud-up end-to-end under WIF credential file + stale impersonation env vars!
  # Start mock fleet server AND tiny mock Vertex Model Garden API server.
  start_mock_fleet_server "$state"
  local port
  port="$(cat "$state/fleet.port")"
  local api_url="http://127.0.0.1:${port}"

  python3 - "$state" <<'PY' &
import http.server, json, os, socketserver, sys

state_dir = sys.argv[1]

class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass
    def do_GET(self):
        payload = {
            "publisherModels": [
                {"name": "publishers/google/models/gemini-2.5-flash", "versionId": "001"}
            ]
        }
        body = json.dumps(payload).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

class ReusableTCPServer(socketserver.TCPServer):
    allow_reuse_address = True

with ReusableTCPServer(("127.0.0.1", 0), Handler) as srv:
    p = srv.server_address[1]
    with open(os.path.join(state_dir, "vertex.port"), "w", encoding="utf-8") as fh:
        fh.write(str(p))
    srv.serve_forever()
PY
  local vertex_pid=$!
  printf '%s\n' "$vertex_pid" >"$state/vertex.pid"
  trap "kill '$vertex_pid' 2>/dev/null || true; stop_mock_fleet_server '$tmp/state'; rm -rf '$tmp'" EXIT

  for _ in $(seq 1 50); do
    [ -s "$state/vertex.port" ] && break
    sleep 0.05
  done
  local vport
  vport="$(cat "$state/vertex.port")"

  cat >"$tmp/bin/mock-secrets-bootstrap.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
STATE_DIR="${MOCK_HELM_STATE_DIR:?}"
printf 'ENV_GIMP=%s ENV_CIMP=%s ARGS=%s\n' \
  "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "$*" >>"$STATE_DIR/secrets.log"
EOF
  chmod +x "$tmp/bin/mock-secrets-bootstrap.sh"

  cat >"$tmp/bin/mock-cloud-up-ready.sh" <<EOF
#!/usr/bin/env bash
set -euo pipefail
{
  printf 'ENV=%s\n' "\${ENV:-}"
  printf 'HUGO_ENV=%s\n' "\${HUGO_ENV:-}"
  printf 'HUGO_BASE_URL=%s\n' "\${HUGO_BASE_URL:-}"
  printf 'HUGO_API_URL=%s\n' "\${HUGO_API_URL:-}"
  printf 'EDGE_API_URL=%s\n' "\${EDGE_API_URL:-}"
  printf 'EXPECTED_VERSION=%s\n' "\${EXPECTED_VERSION:-}"
  printf 'PROJECT=%s\n' "\${PROJECT:-}"
  printf 'NO_IMPERSONATE=%s\n' "\${NO_IMPERSONATE:-}"
  printf 'IMPERSONATE_SA_SET=%s\n' "\${IMPERSONATE_SA+set}"
  printf 'ENV_GIMP=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
  printf 'ENV_CIMP=%s\n' "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}"
  printf 'BACKEND_IMP=%s\n' "\$(grep -c impersonate_service_account "\${TF_ENVS_DIR}/\${ENV}/backend.hcl" || true)"
} >"${state}/cloud-up-ready.env"
EOF
  chmod +x "$tmp/bin/mock-cloud-up-ready.sh"

  rm -rf "$tmp/tf-envs/dev/.terraform" "$state/terraform.log" "$state/terraform-callers.log" "$state/gcloud.log" "$state/secrets.log" "$state/cloud-up-ready.env" "$state/history.json"
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_REJECT_SELF_IMP=1 \
  MOCK_GCLOUD_ACCOUNT="(unset)" \
  GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="$tmp/wif-creds.json" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  TF_BIN="$tmp/bin/terraform" \
  TF_ENVS_DIR="$tmp/tf-envs" \
  SECRETS_BOOTSTRAP_SCRIPT="$tmp/bin/mock-secrets-bootstrap.sh" \
  READY_SCRIPT="$tmp/bin/mock-cloud-up-ready.sh" \
  SKIP_MAKE_READY_PROBE=1 \
  VERTEX_API_BASE="http://127.0.0.1:${vport}" \
  VERTEX_USE_GCLOUD=1 \
  VERTEX_PUBLISHERS="google" \
  VERTEX_MODELS_OUT="$tmp/vertex-models.json" \
  BIFROST_CONFIG_OUT="$tmp/bifrost.rendered.json" \
  RELEASE_BUCKET="hugo-test-releases" \
  API_URL="$api_url" \
  PARITY_TIMEOUT_SEC=10 \
  PARITY_POLL_INTERVAL_SEC=1 \
  DEPLOY_SMOKE_CMD="true" \
  SKIP_SEED=1 \
    make --no-print-directory cloud-up ENV=dev PROJECT=hugo-test-proj REGION=us-central1 >/dev/null

  # Assert every single cloud-up stage ran WITHOUT self-impersonation!
  grep -q '^SA= PROJECT=hugo-test-proj REGION=us-central1 ARGS=.*init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev$' "$state/terraform.log" \
    || { echo "cloud-up terraform init unexpectedly impersonated; log: $(cat "$state/terraform.log")" >&2; return 1; }
  grep -q '^SA= PROJECT=hugo-test-proj REGION=us-central1 ARGS=.*apply -input=false -auto-approve$' "$state/terraform.log" \
    || { echo "cloud-up terraform apply missing or impersonated; log: $(cat "$state/terraform.log")" >&2; return 1; }
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q 'impersonate' "$state/terraform.log" \
    || { echo 'negative check matched: grep -q '\''impersonate'\'' "$state/terraform.log"' >&2; return 1; }
  grep -q '^ENV_IMP= ARGS=container clusters get-credentials hugo-dev-gke --project hugo-test-proj --region us-central1$' "$state/gcloud.log" \
    || { echo "cloud-up kubeconfig step missing or impersonated; log: $(cat "$state/gcloud.log")" >&2; return 1; }
  grep -q '^ENV_IMP= ARGS=auth print-access-token$' "$state/gcloud.log" \
    || { echo "cloud-up vertex step missing or impersonated; log: $(cat "$state/gcloud.log")" >&2; return 1; }
  grep -q '^ENV_IMP= ARGS=storage buckets describe gs://hugo-test-releases' "$state/gcloud.log" \
    || { echo "cloud-up deploy/resolve step missing or impersonated; log: $(cat "$state/gcloud.log")" >&2; return 1; }
  ! grep -q -- '--impersonate-service-account' "$state/gcloud.log" \
    || { echo 'negative check matched: grep -q -- '\''--impersonate-service-account'\'' "$state/gcloud.log"' >&2; return 1; }
  grep -q '^ENV_GIMP= ENV_CIMP= ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none BACKEND_HCL=/.*/tf-envs/dev/backend\.hcl$' "$state/secrets.log" \
    || { echo "cloud-up secrets bootstrap did not pass IMPERSONATE_SA=none; log: $(cat "$state/secrets.log")" >&2; return 1; }
  grep -Fxq 'ENV=dev' "$state/cloud-up-ready.env"
  grep -Fxq 'HUGO_ENV=dev' "$state/cloud-up-ready.env"
  grep -Fxq 'HUGO_BASE_URL=https://app.dev.hugo.example.test' "$state/cloud-up-ready.env"
  grep -Fxq 'HUGO_API_URL=https://api.dev.hugo.example.test' "$state/cloud-up-ready.env"
  grep -Fxq 'EDGE_API_URL=https://api.dev.hugo.example.test' "$state/cloud-up-ready.env"
  grep -Fxq "EXPECTED_VERSION=${ver190}" "$state/cloud-up-ready.env" \
    || { echo "cloud-up readiness did not expect the deployed release ${ver190}: $(cat "$state/cloud-up-ready.env")" >&2; return 1; }
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/cloud-up-ready.env"
  grep -Fxq 'NO_IMPERSONATE=1' "$state/cloud-up-ready.env"
  grep -Fxq 'IMPERSONATE_SA_SET=' "$state/cloud-up-ready.env"
  grep -Fxq 'ENV_GIMP=' "$state/cloud-up-ready.env"
  grep -Fxq 'ENV_CIMP=' "$state/cloud-up-ready.env"
  grep -Fxq 'BACKEND_IMP=0' "$state/cloud-up-ready.env"
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver190" ]
  # cloud-up forwards TF_DIR=<TF_ENVS_DIR>/<env> to the nested `make deploy` (only deploy.sh's
  # own calls count: data_secrets.sh and cloud_ready.sh read the same directory).
  grep 'scripts/deploy/deploy\.sh ' "$state/terraform-callers.log" | grep -Fq "|ARGS=-chdir=$tmp/tf-envs/dev output -json" \
    || { echo "cloud-up deploy did not read Terraform outputs from TF_ENVS_DIR/dev: $(cat "$state/terraform-callers.log")" >&2; return 1; }

  # 2C. Standalone `make deploy` derives its Terraform dir from TF_ENVS_DIR when TF_DIR is unset.
  rm -f "$state/terraform.log"
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_REJECT_SELF_IMP=1 \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  TF_BIN="$tmp/bin/terraform" \
  TF_ENVS_DIR="$tmp/tf-envs" \
  RELEASE_BUCKET="hugo-test-releases" \
    make --no-print-directory deploy ENV=dev REL=latest PROJECT=hugo-test-proj NO_IMPERSONATE=1 DRY_RUN=1 >/dev/null
  grep -Fq "ARGS=-chdir=$tmp/tf-envs/dev output -json" "$state/terraform.log" \
    || { echo "make deploy ignored TF_ENVS_DIR: $(cat "$state/terraform.log" 2>/dev/null)" >&2; return 1; }

  # 2D. Impersonating cloud-up (no WIF signal; project from backend.hcl) hands the resolved
  #     installer SA to scripts/secrets/bootstrap.sh; the mock stops cloud-up right after it.
  cat >"$tmp/bin/stop-after-secrets.sh" <<'EOF'
#!/usr/bin/env bash
printf 'ARGS=%s\n' "$*" >>"${MOCK_HELM_STATE_DIR:?}/secrets-imp.log"
exit 3
EOF
  chmod +x "$tmp/bin/stop-after-secrets.sh"
  rm -f "$state/secrets-imp.log" "$state/terraform.log"
  local imp_rc=0
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_GCLOUD_ACCOUNT="operator@example.test" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  TF_BIN="$tmp/bin/terraform" \
  TF_ENVS_DIR="$tmp/tf-envs" \
  TF_SKIP_INIT=1 \
  SKIP_KUBE=1 \
  SECRETS_BOOTSTRAP_SCRIPT="$tmp/bin/stop-after-secrets.sh" \
    make --no-print-directory cloud-up ENV=dev >/dev/null 2>&1 || imp_rc=$?
  [ "$imp_rc" -ne 0 ] || { echo "expected the stop-after-secrets mock to end cloud-up" >&2; return 1; }
  grep -q '^ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=hugo-installer@hugo-test-proj\.iam\.gserviceaccount\.com BACKEND_HCL=/.*/tf-envs/dev/backend\.hcl$' "$state/secrets-imp.log" \
    || { echo "cloud-up did not forward the resolved installer SA to bootstrap.sh: $(cat "$state/secrets-imp.log" 2>/dev/null)" >&2; return 1; }
  grep -q '^SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com .*ARGS=-chdir=.*/tf/envs/dev output -json$' "$state/terraform.log" \
    || { echo "cloud-up did not read data outputs for bootstrap through data_secrets.sh: $(cat "$state/terraform.log")" >&2; return 1; }

  # 2E. deploy.sh ignores a backend.hcl installer SA from another project when PROJECT is explicit.
  mkdir -p "$tmp/stale-env"
  cat >"$tmp/stale-env/backend.hcl" <<'EOF'
bucket                      = "stale-proj-1-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@stale-proj-1.iam.gserviceaccount.com"
EOF
  rm -f "$state/terraform.log" "$state/gcloud.log"
  MOCK_HELM_STATE_DIR="$state" \
  MOCK_GCLOUD_ACCOUNT="operator@example.test" \
  GCLOUD_BIN="$tmp/bin/gcloud" \
  HELM_BIN="$tmp/bin/helm" \
  KUBECTL_BIN="$tmp/bin/kubectl" \
  TF_BIN="$tmp/bin/terraform" \
  RELEASE_BUCKET="hugo-test-releases" \
    make --no-print-directory deploy ENV=dev REL=latest PROJECT=hugo-test-proj TF_DIR="$tmp/stale-env" DRY_RUN=1 \
    >/dev/null 2>"$tmp/stale-sa.err" || { cat "$tmp/stale-sa.err" >&2; return 1; }
  grep -Fq "ignoring $tmp/stale-env/backend.hcl impersonate_service_account from another project; using hugo-installer@hugo-test-proj" "$tmp/stale-sa.err"
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/gcloud.log" "$state/terraform.log" \
    || { echo "deploy.sh impersonated the stale project's SA: $(cat "$state/gcloud.log" "$state/terraform.log")" >&2; return 1; }
  grep -q '^SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com .*ARGS=-chdir=.*output -json' "$state/terraform.log" \
    || { echo "deploy.sh did not impersonate this project's installer: $(cat "$state/terraform.log")" >&2; return 1; }

  # 2F. deploy.sh re-inits whenever the cached backend (.terraform/terraform.tfstate) disagrees.
  local stale_deploy=(make --no-print-directory deploy ENV=dev REL=latest PROJECT=hugo-test-proj TF_DIR="$tmp/stale-env" DRY_RUN=1)
  run_stale_deploy() {
    rm -f "$state/terraform.log"
    env MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" GCLOUD_BIN="$tmp/bin/gcloud" \
      HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" TF_BIN="$tmp/bin/terraform" \
      RELEASE_BUCKET="hugo-test-releases" "$@" "${stale_deploy[@]}" >"$tmp/stale-init.out" 2>&1 \
      || { cat "$tmp/stale-init.out" >&2; return 1; }
  }
  run_stale_deploy
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q ' init ' "$state/terraform.log" \
    || { echo "deploy.sh re-initialized a matching cached backend: $(cat "$state/terraform.log")" >&2; return 1; }
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"hugo-installer@stale-proj-1.iam.gserviceaccount.com"}}}' \
    >"$tmp/stale-env/.terraform/terraform.tfstate"
  run_stale_deploy
  grep -Fq "deploy: initializing Terraform backend in $tmp/stale-env (cached backend bucket/impersonate_service_account differs)" "$tmp/stale-init.out"
  grep -q '^SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com .*ARGS=.* init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev -backend-config=impersonate_service_account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com$' "$state/terraform.log" \
    || { echo "stale cached backend was not re-initialized for hugo-test-proj: $(cat "$state/terraform.log")" >&2; return 1; }
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/terraform.log" \
    || { echo 'negative check matched: grep -q '\''stale-proj-1'\'' "$state/terraform.log"' >&2; return 1; }
  run_stale_deploy NO_IMPERSONATE=1
  grep -Fq "(cached backend impersonate_service_account differs)" "$tmp/stale-init.out"
  grep -q '^SA= .*ARGS=.* init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev$' "$state/terraform.log" \
    || { echo "NO_IMPERSONATE=1 did not re-init without the cached installer SA: $(cat "$state/terraform.log")" >&2; return 1; }
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q 'impersonate' "$state/terraform.log" \
    || { echo 'negative check matched: grep -q '\''impersonate'\'' "$state/terraform.log"' >&2; return 1; }
  ! grep -q 'impersonate_service_account' "$tmp/stale-env/.terraform/terraform.tfstate" \
    || { echo 'negative check matched: grep -q '\''impersonate_service_account'\'' "$tmp/stale-env/.terraform/terraform.tfstate"' >&2; return 1; }

  # 2F-ii. With neither PROJECT nor backend.hcl, the cached backend is the only record of the
  #        state bucket: deploy.sh keeps its bucket/prefix and SA, and under NO_IMPERSONATE or a
  #        WIF identity re-inits that same bucket without the SA.
  local cache_env="$tmp/cache-only-env/dev"
  mkdir -p "$cache_env/.terraform"
  write_cache_only_backend() {
    printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"hugo-installer@hugo-test-proj.iam.gserviceaccount.com"}}}' \
      >"$cache_env/.terraform/terraform.tfstate"
  }
  run_cache_deploy() {
    rm -f "$state/terraform.log"
    env MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" GCLOUD_BIN="$tmp/bin/gcloud" \
      HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" TF_BIN="$tmp/bin/terraform" \
      RELEASE_BUCKET="hugo-test-releases" "$@" \
      make --no-print-directory deploy ENV=dev REL=latest TF_DIR="$cache_env" DRY_RUN=1 >"$tmp/cache-init.out" 2>&1 \
      || { cat "$tmp/cache-init.out" >&2; return 1; }
  }
  write_cache_only_backend
  run_cache_deploy
  [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
  ! grep -q ' init ' "$state/terraform.log" \
    || { echo "deploy.sh re-initialized a cache-only backend it agrees with: $(cat "$state/terraform.log")" >&2; return 1; }
  grep -q '^SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com .*ARGS=-chdir=.*cache-only-env/dev output -json$' "$state/terraform.log" \
    || { echo "deploy.sh did not impersonate the cached installer SA: $(cat "$state/terraform.log")" >&2; return 1; }
  local wif_signal
  for wif_signal in NO_IMPERSONATE=1 GCP_SERVICE_ACCOUNT=hugo-installer@hugo-test-proj.iam.gserviceaccount.com; do
    write_cache_only_backend
    run_cache_deploy "$wif_signal"
    grep -Fq "deploy: initializing Terraform backend in $cache_env (cached backend impersonate_service_account differs)" "$tmp/cache-init.out" \
      || { echo "cache-only backend not re-initialized under $wif_signal: $(cat "$tmp/cache-init.out")" >&2; return 1; }
    grep -q '^SA= .*ARGS=.* init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev$' "$state/terraform.log" \
      || { echo "cache-only re-init under $wif_signal lost the bucket or kept the SA: $(cat "$state/terraform.log")" >&2; return 1; }
    [ -s "$state/terraform.log" ] || { echo "terraform.log is empty, so the negative check below proves nothing" >&2; return 1; }
    ! grep -q 'impersonate' "$state/terraform.log" || return 1
  done

  # 2G. scripts/deploy/data_secrets.sh seeds DATABASE_URL / REDIS_URL for bootstrap.sh from
  #     Terraform outputs (Cloud SQL ENCRYPTED_ONLY, Memorystore SERVER_AUTHENTICATION) when
  #     the caller did not set them, without printing either value.
  cat >"$tmp/tf-data-outputs.json" <<'EOF'
{
  "project_id": {"sensitive": false, "type": "string", "value": "hugo-test-proj"},
  "sql_private_ip": {"sensitive": false, "type": "string", "value": "10.20.0.3"},
  "sql_database_name": {"sensitive": false, "type": "string", "value": "hugo"},
  "sql_database_user": {"sensitive": false, "type": "string", "value": "hugo"},
  "sql_user_password": {"sensitive": true, "type": "string", "value": "fake-p@ss/w0rd"},
  "redis_host": {"sensitive": false, "type": "string", "value": "10.30.0.4"},
  "redis_port": {"sensitive": false, "type": "number", "value": 6378},
  "redis_auth_string": {"sensitive": true, "type": "string", "value": "fake-auth+str"},
  "redis_server_ca_certs": {"sensitive": true, "type": "list", "value": [{"cert": "-----BEGIN CERTIFICATE-----fake"}]}
}
EOF
  cat >"$tmp/bin/env-bootstrap.sh" <<'EOF'
#!/usr/bin/env bash
{
  printf 'ARGS=%s\n' "$*"
  printf 'DATABASE_URL=%s\n' "${DATABASE_URL:-}"
  printf 'REDIS_URL=%s\n' "${REDIS_URL:-}"
} >"${MOCK_HELM_STATE_DIR:?}/data-secrets.env"
EOF
  chmod +x "$tmp/bin/env-bootstrap.sh"
  cat >"$tmp/bin/tf-data" <<EOF
#!/usr/bin/env bash
printf 'SA=%s ARGS=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >>"${state}/tf-data.log"
[[ " \$* " == *" output -json"* ]] && cat "\${TF_DATA_FIXTURE:-$tmp/tf-data-outputs.json}"
exit 0
EOF
  chmod +x "$tmp/bin/tf-data"
  rm -f "$state/tf-data.log"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$tmp/tf-envs/dev" --tf-bin "$tmp/bin/tf-data" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none >"$tmp/data-secrets.out" 2>&1
  grep -q '^ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none BACKEND_HCL=/.*/dev/backend\.hcl$' "$state/data-secrets.env"
  grep -Fxq 'DATABASE_URL=postgres://hugo:fake-p%40ss%2Fw0rd@10.20.0.3:5432/hugo?sslmode=require' "$state/data-secrets.env" \
    || { echo "DATABASE_URL not derived from Terraform outputs: $(grep -c . "$state/data-secrets.env") lines" >&2; return 1; }
  local ca_b64
  ca_b64="$(python3 -c 'import base64; print(base64.urlsafe_b64encode(b"-----BEGIN CERTIFICATE-----fake\n").decode().rstrip("="))')"
  grep -Fxq "REDIS_URL=rediss://:fake-auth%2Bstr@10.30.0.4:6378/0?cacert_b64=${ca_b64}" "$state/data-secrets.env" \
    || { echo "REDIS_URL not derived from Terraform outputs" >&2; return 1; }
  grep -q "^SA= ARGS=-chdir=$tmp/tf-envs/dev output -json$" "$state/tf-data.log"
  grep -Fq 'derived DATABASE_URL from Terraform outputs' "$tmp/data-secrets.out"
  ! grep -Eq 'fake-p|fake-auth|10\.20\.0\.3|10\.30\.0\.4' "$tmp/data-secrets.out" \
    || { echo "data_secrets.sh printed a derived secret: $(cat "$tmp/data-secrets.out")" >&2; return 1; }
  # A caller-provided value wins; only the missing URL is derived (impersonating here).
  rm -f "$state/tf-data.log"
  env -u REDIS_URL MOCK_HELM_STATE_DIR="$state" DATABASE_URL="postgres://given@db.example.test/hugo" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$tmp/tf-envs/dev" --tf-bin "$tmp/bin/tf-data" \
      --impersonate-sa "hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >/dev/null 2>&1
  grep -Fxq 'DATABASE_URL=postgres://given@db.example.test/hugo' "$state/data-secrets.env"
  grep -Fxq "REDIS_URL=rediss://:fake-auth%2Bstr@10.30.0.4:6378/0?cacert_b64=${ca_b64}" "$state/data-secrets.env"
  grep -q '^SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com ARGS=.*output -json$' "$state/tf-data.log"
  # Both provided: Terraform is not read at all.
  rm -f "$state/tf-data.log"
  MOCK_HELM_STATE_DIR="$state" DATABASE_URL="postgres://given@db.example.test/hugo" REDIS_URL="rediss://given.example.test:6378/0" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$tmp/tf-envs/dev" --tf-bin "$tmp/bin/tf-data" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >/dev/null 2>&1
  [ ! -e "$state/tf-data.log" ]
  grep -Fxq 'REDIS_URL=rediss://given.example.test:6378/0' "$state/data-secrets.env"

  # The server CA may arrive as a list of {cert}, a list of PEM strings or one PEM string;
  # every form yields the same cacert_b64. Without AUTH or a CA no REDIS_URL is derived.
  local form
  for form in list-str str no-auth no-ca; do
    python3 - "$tmp/tf-data-outputs.json" "$tmp/tf-data-${form}.json" "$form" <<'PY'
import json, sys
src, dst, form = sys.argv[1:4]
doc = json.load(open(src, encoding="utf-8"))
pem = doc["redis_server_ca_certs"]["value"][0]["cert"]
if form == "list-str":
    doc["redis_server_ca_certs"]["value"] = [pem]
elif form == "str":
    doc["redis_server_ca_certs"]["value"] = pem
elif form == "no-auth":
    doc["redis_auth_string"]["value"] = ""
elif form == "no-ca":
    doc["redis_server_ca_certs"]["value"] = []
json.dump(doc, open(dst, "w", encoding="utf-8"))
PY
    env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" TF_DATA_FIXTURE="$tmp/tf-data-${form}.json" \
      bash scripts/deploy/data_secrets.sh --tf-dir "$tmp/tf-envs/dev" --tf-bin "$tmp/bin/tf-data" --no-impersonate \
        --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/data-secrets-${form}.out" 2>&1
    case "$form" in
      list-str|str)
        grep -Fxq "REDIS_URL=rediss://:fake-auth%2Bstr@10.30.0.4:6378/0?cacert_b64=${ca_b64}" "$state/data-secrets.env" \
          || { echo "REDIS_URL not derived from the ${form} CA form: $(grep -c . "$state/data-secrets.env") lines" >&2; return 1; }
        ;;
      *)
        grep -Fxq 'REDIS_URL=' "$state/data-secrets.env" \
          || { echo "REDIS_URL derived without ${form#no-}" >&2; return 1; }
        grep -Fq 'REDIS_URL not set and not derivable from Terraform outputs (needs redis_host, redis_port, redis_auth_string and redis_server_ca_certs)' "$tmp/data-secrets-${form}.out"
        ;;
    esac
    ! grep -Eq 'fake-auth|BEGIN CERTIFICATE|cacert_b64' "$tmp/data-secrets-${form}.out" \
      || { echo "data_secrets.sh printed Redis secret material (${form})" >&2; return 1; }
  done

  #     Value flags need a value; the identity reaches bootstrap.sh as IMPERSONATE_SA plus
  #     aligned GOOGLE_/CLOUDSDK_ env; a cached backend SA that disagrees is read through a
  #     rewritten mirror; an uninitialized dir is initialized in a mirror; and a failing
  #     `terraform output` stops before bootstrap.
  local ds_flag
  for ds_flag in "--tf-dir --" "--bootstrap" "--tf-outputs=" "--impersonate-sa "; do
    rc=0
    # shellcheck disable=SC2086
    bash scripts/deploy/data_secrets.sh $ds_flag >/dev/null 2>"$tmp/ds-flag.err" || rc=$?
    [ "$rc" -eq 2 ] || { echo "data_secrets.sh '${ds_flag}' exited ${rc}" >&2; return 1; }
    grep -q 'requires a value' "$tmp/ds-flag.err"
  done
  rc=0
  bash scripts/deploy/data_secrets.sh --impersonate-sa "" >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || { echo "data_secrets.sh --impersonate-sa '' exited ${rc}" >&2; return 1; }
  cat >"$tmp/bin/env-bootstrap.sh" <<'EOF'
#!/usr/bin/env bash
{
  printf 'ARGS=%s\n' "$*"
  printf 'IMP=%s|%s\n' "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}"
  printf 'DATABASE_URL=%s\n' "${DATABASE_URL:-}"
  printf 'REDIS_URL=%s\n' "${REDIS_URL:-}"
} >"${MOCK_HELM_STATE_DIR:?}/data-secrets.env"
EOF
  cat >"$tmp/bin/tf-ds" <<EOF
#!/usr/bin/env bash
dir=""
for a in "\$@"; do case "\$a" in -chdir=*) dir="\${a#-chdir=}" ;; esac; done
cache=""; [ ! -r "\$dir/.terraform/terraform.tfstate" ] || cache="\$(tr -d '\n ' <"\$dir/.terraform/terraform.tfstate")"
hcl=""; [ ! -r "\$dir/backend.hcl" ] || hcl="\$(tr '\n' ';' <"\$dir/backend.hcl")"
printf 'SA=%s DIR=%s ARGS=%s CACHE=%s HCL=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$dir" "\$*" "\$cache" "\$hcl" >>"${state}/tf-ds.log"
if [[ " \$* " == *" output -json"* ]]; then
  [ ! -e "${state}/tf-ds-fail" ] || { echo "Error: Failed to get existing workspaces: storage: object doesn't exist" >&2; exit 1; }
  cat "$tmp/tf-data-outputs.json"
fi
exit 0
EOF
  chmod +x "$tmp/bin/tf-ds"
  local ds_dir="$tmp/ds-env/dev" amb_imp="hugo-installer@stale-proj-1.iam.gserviceaccount.com"
  local inst_sa="hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
  mkdir -p "$ds_dir/.terraform/providers"
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$inst_sa" >"$ds_dir/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$inst_sa" >"$ds_dir/.terraform/terraform.tfstate"
  rm -f "$state/tf-ds.log"
  rm -rf "$tmp/ds-tmp"
  mkdir -p "$tmp/ds-tmp"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" TMPDIR="$tmp/ds-tmp" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-ds" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=hugo-test-proj >"$tmp/ds-noimp.out" 2>&1 \
    || { echo "data_secrets.sh --no-impersonate failed: $(cat "$tmp/ds-noimp.out")" >&2; return 1; }
  grep -q '^ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none BACKEND_HCL=/.*/ds-env/dev/backend\.hcl$' "$state/data-secrets.env"
  grep -Fxq 'IMP=|' "$state/data-secrets.env" \
    || { echo "--no-impersonate left impersonation env for bootstrap.sh: $(grep '^IMP=' "$state/data-secrets.env")" >&2; return 1; }
  grep -q '^DATABASE_URL=postgres://' "$state/data-secrets.env"
  grep -q "^SA= DIR=.*/tf/envs/dev ARGS=.*output -json CACHE=.*hugo-test-proj-hugo-tfstate" "$state/tf-ds.log" \
    || { echo "--no-impersonate did not read outputs through a mirror: $(cat "$state/tf-ds.log")" >&2; return 1; }
  ! grep -q "DIR=$ds_dir \|impersonate_service_account\":\"hugo-installer" "$state/tf-ds.log" \
    || { echo "--no-impersonate read the cached installer SA: $(cat "$state/tf-ds.log")" >&2; return 1; }
  [ -z "$(ls -A "$tmp/ds-tmp")" ] \
    || { echo "data_secrets.sh left its mirror behind: $(ls -A "$tmp/ds-tmp")" >&2; return 1; }

  rm -f "$state/tf-ds.log"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-ds" --impersonate-sa "$inst_sa" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev IMPERSONATE_SA=other@x.iam.gserviceaccount.com >/dev/null 2>&1
  grep -Fxq "ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=${inst_sa} BACKEND_HCL=$(cd "$ds_dir" && pwd -P)/backend.hcl" "$state/data-secrets.env"
  grep -Fxq "IMP=${inst_sa}|${inst_sa}" "$state/data-secrets.env"
  grep -q "^SA=${inst_sa} DIR=${ds_dir} ARGS=.*output -json" "$state/tf-ds.log"

  rm -rf "$ds_dir/.terraform" "$state/tf-ds.log"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-ds" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-init.out" 2>&1 \
    || { echo "data_secrets.sh on an uninitialized dir failed: $(cat "$tmp/ds-init.out")" >&2; return 1; }
  head -n1 "$state/tf-ds.log" | grep -q '^SA= DIR=.*/tf/envs/dev ARGS=.* init -input=false -reconfigure -backend-config=backend.hcl CACHE= HCL=bucket = "hugo-test-proj-hugo-tfstate";prefix = "hugo/dev";$' \
    || { echo "uninitialized dir not initialized without the installer SA: $(cat "$state/tf-ds.log")" >&2; return 1; }
  grep -q '^DATABASE_URL=postgres://' "$state/data-secrets.env"

  mkdir -p "$ds_dir/.terraform"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev"}}}\n' >"$ds_dir/.terraform/terraform.tfstate"
  rm -f "$state/data-secrets.env"
  touch "$state/tf-ds-fail"
  rc=0
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-ds" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-fail.out" 2>&1 || rc=$?
  rm -f "$state/tf-ds-fail"
  [ "$rc" -eq 1 ] || { echo "a failing terraform output exited ${rc}" >&2; return 1; }
  grep -Fq "failed to read Terraform outputs from ${ds_dir}" "$tmp/ds-fail.out"
  [ ! -e "$state/data-secrets.env" ] || { echo "bootstrap.sh ran after terraform output failed" >&2; return 1; }

  # Bugbot v13: `none` in every spelling (flag, NO_IMPERSONATE=1, post-`--` IMPERSONATE_SA)
  # disables impersonation for terraform and bootstrap.sh alike and never reaches a variable or
  # the backend config; a post-`--` SA is honoured by both.
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$inst_sa" >"$ds_dir/.terraform/terraform.tfstate"
  local ds_spelling
  for ds_spelling in flag env arg; do
    rm -f "$state/tf-ds.log" "$state/data-secrets.env"
    local ds_pre=() ds_post=(ENV=dev PROJECT=hugo-test-proj)
    case "$ds_spelling" in
      flag) ds_pre=(--impersonate-sa none) ;;
      env) ds_pre=() ;;
      arg) ds_post+=(IMPERSONATE_SA=none) ;;
    esac
    local ds_noimp="0"
    [ "$ds_spelling" != "env" ] || ds_noimp="1"
    env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" NO_IMPERSONATE="$ds_noimp" IMPERSONATE_SA="$amb_imp" \
      GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" \
      bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-ds" ${ds_pre[@]+"${ds_pre[@]}"} \
        --bootstrap "$tmp/bin/env-bootstrap.sh" -- "${ds_post[@]}" >"$tmp/ds-none.out" 2>&1 \
      || { echo "data_secrets.sh none (${ds_spelling}) failed: $(cat "$tmp/ds-none.out")" >&2; return 1; }
    grep -q '^ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none BACKEND_HCL=' "$state/data-secrets.env" \
      || { echo "none (${ds_spelling}) not passed to bootstrap.sh: $(grep '^ARGS=' "$state/data-secrets.env")" >&2; return 1; }
    grep -Fxq 'IMP=|' "$state/data-secrets.env" \
      || { echo "none (${ds_spelling}) left impersonation env for bootstrap.sh: $(grep '^IMP=' "$state/data-secrets.env")" >&2; return 1; }
    grep -q '^SA= DIR=.*/tf[-/]envs/dev ARGS=.*output -json' "$state/tf-ds.log" \
      || { echo "none (${ds_spelling}) impersonated terraform output: $(cat "$state/tf-ds.log")" >&2; return 1; }
    ! grep -q '^SA=[^ ]\|CACHE=[^ ]*impersonate_service_account\|"none"' "$state/tf-ds.log" \
      || { echo "none (${ds_spelling}) reached terraform or its backend config: $(cat "$state/tf-ds.log")" >&2; return 1; }
  done
  rm -f "$state/tf-ds.log" "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev IMPERSONATE_SA="$inst_sa" >"$tmp/ds-argsa.out" 2>&1 \
    || { echo "data_secrets.sh with a post-- SA failed: $(cat "$tmp/ds-argsa.out")" >&2; return 1; }
  grep -q "^ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=${inst_sa} BACKEND_HCL=" "$state/data-secrets.env"
  grep -Fxq "IMP=${inst_sa}|${inst_sa}" "$state/data-secrets.env"
  grep -q "^SA=${inst_sa} DIR=${ds_dir} ARGS=.*output -json" "$state/tf-ds.log" \
    || { echo "post-- IMPERSONATE_SA not used for terraform output: $(cat "$state/tf-ds.log")" >&2; return 1; }

  # An uninitialized dir initialized in a mirror still resolves ../../modules (sibling first).
  mkdir -p "$tmp/modules"
  : >"$tmp/modules/sibling-marker"
  cat >"$tmp/bin/tf-mod" <<EOF
#!/usr/bin/env bash
dir=""
for a in "\$@"; do case "\$a" in -chdir=*) dir="\${a#-chdir=}" ;; esac; done
if [[ " \$* " == *" init "* ]]; then
  [ -e "\$dir/../../modules/sibling-marker" ] && echo MODULES=sibling >>"${state}/tf-mod.log" || echo MODULES=missing >>"${state}/tf-mod.log"
fi
[[ " \$* " != *" output -json"* ]] || cat "$tmp/tf-data-outputs.json"
exit 0
EOF
  chmod +x "$tmp/bin/tf-mod"
  rm -rf "$ds_dir/.terraform" "$state/tf-mod.log"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-mod" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-mod.out" 2>&1 \
    || { echo "data_secrets.sh mirror init failed: $(cat "$tmp/ds-mod.out")" >&2; return 1; }
  grep -Fxq 'MODULES=sibling' "$state/tf-mod.log" \
    || { echo "mirrored init could not see ../../modules: $(cat "$state/tf-mod.log" 2>/dev/null)" >&2; return 1; }

  # Secrets in Terraform stderr are redacted with deploy.sh's full coverage.
  mkdir -p "$ds_dir/.terraform"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev"}}}\n' >"$ds_dir/.terraform/terraform.tfstate"
  cat >"$tmp/bin/tf-leak" <<'EOF'
#!/usr/bin/env bash
if [[ " $* " == *" output -json"* ]]; then
  {
    echo 'Error: {"sql_user_password": "fake-pw-1", "redis_auth_string": "fake-auth-2"}'
    echo 'database_url=postgres://hugo:fake-pw-3@10.0.0.3/hugo dsn: fake-dsn-4 api_key=fake-key-5'
    echo 'token eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.fake-sig-6 hugo-database-url: fake-pw-7'
    echo '-----BEGIN PRIVATE KEY-----'
    echo 'fake-pem-8'
    echo '-----END PRIVATE KEY-----'
  } >&2
  exit 1
fi
exit 0
EOF
  chmod +x "$tmp/bin/tf-leak"
  rc=0
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$ds_dir" --tf-bin "$tmp/bin/tf-leak" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-leak.out" 2>&1 || rc=$?
  [ "$rc" -eq 1 ] || { echo "a leaking terraform output exited ${rc}" >&2; return 1; }
  grep -q '<redacted-pem>' "$tmp/ds-leak.out" && grep -q '<redacted-token>' "$tmp/ds-leak.out" \
    || { echo "data_secrets.sh stderr not redacted: $(cat "$tmp/ds-leak.out")" >&2; return 1; }
  ! grep -q 'fake-pw-\|fake-auth-\|fake-dsn-\|fake-key-\|fake-sig-\|fake-pem-' "$tmp/ds-leak.out" \
    || { echo "data_secrets.sh leaked a secret: $(cat "$tmp/ds-leak.out")" >&2; return 1; }

  # Bugbot v14: with PROJECT=<p>, an env dir whose cached backend or backend.hcl is another
  # project's <x>-hugo-tfstate is never read nor handed to bootstrap.sh: a mirror is initialized
  # against <p>-hugo-tfstate / hugo/<env> instead (PROJECT from the bootstrap args or the env).
  local dsf_dir="$tmp/ds-foreign/dev"
  mkdir -p "$dsf_dir/.terraform"
  printf 'bucket = "stale-proj-1-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$amb_imp" >"$dsf_dir/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$amb_imp" >"$dsf_dir/.terraform/terraform.tfstate"
  rm -f "$state/tf-ds.log" "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL -u PROJECT MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsf_dir" --tf-bin "$tmp/bin/tf-ds" --impersonate-sa "$inst_sa" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=hugo-test-proj >"$tmp/ds-foreign.out" 2>&1 \
    || { echo "data_secrets.sh with a foreign env dir failed: $(cat "$tmp/ds-foreign.out")" >&2; return 1; }
  head -n1 "$state/tf-ds.log" | grep -q "^SA=${inst_sa} DIR=.*/tf/envs/dev ARGS=.* init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev -backend-config=impersonate_service_account=${inst_sa} CACHE= HCL=\$" \
    || { echo "foreign cached backend not re-initialized against hugo-test-proj-hugo-tfstate: $(cat "$state/tf-ds.log")" >&2; return 1; }
  grep -q "^SA=${inst_sa} DIR=.*/tf/envs/dev ARGS=.*output -json" "$state/tf-ds.log"
  ! grep -q "stale-proj-1\|DIR=${dsf_dir} " "$state/tf-ds.log" \
    || { echo "data_secrets.sh read another project's state: $(cat "$state/tf-ds.log")" >&2; return 1; }
  grep -Fxq "ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=${inst_sa} BACKEND_HCL=/dev/null" "$state/data-secrets.env" \
    || { echo "a foreign backend.hcl reached bootstrap.sh: $(grep '^ARGS=' "$state/data-secrets.env")" >&2; return 1; }
  grep -q '^DATABASE_URL=postgres://' "$state/data-secrets.env"
  grep -Fq "ignoring ${dsf_dir} cached Terraform backend: it belongs to project stale-proj-1, not hugo-test-proj" "$tmp/ds-foreign.out"
  rm -rf "$dsf_dir/.terraform"
  rm -f "$state/tf-ds.log" "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" PROJECT=hugo-test-proj \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsf_dir" --tf-bin "$tmp/bin/tf-ds" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-foreign.out" 2>&1 \
    || { echo "data_secrets.sh with a foreign backend.hcl failed: $(cat "$tmp/ds-foreign.out")" >&2; return 1; }
  head -n1 "$state/tf-ds.log" | grep -q '^SA= DIR=.*/tf/envs/dev ARGS=.* init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev CACHE= HCL=$' \
    || { echo "foreign backend.hcl not replaced by hugo-test-proj-hugo-tfstate: $(cat "$state/tf-ds.log")" >&2; return 1; }
  grep -Fxq 'ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none BACKEND_HCL=/dev/null' "$state/data-secrets.env" \
    || { echo "a foreign backend.hcl reached bootstrap.sh: $(grep '^ARGS=' "$state/data-secrets.env")" >&2; return 1; }
  grep -Fq "ignoring ${dsf_dir}/backend.hcl: it belongs to project stale-proj-1, not hugo-test-proj" "$tmp/ds-foreign.out"

  # Bugbot v15: credentials that already are the SA (here GCP_SERVICE_ACCOUNT) disable
  # impersonation without --no-impersonate: bootstrap.sh gets IMPERSONATE_SA=none and no
  # GOOGLE_/CLOUDSDK_ SA, and terraform reads a mirror with the cached SA stripped. The SA
  # checked is the explicit one, else the one the cached backend would use.
  local dsw_dir="$tmp/ds-wif/dev" dsw_pre
  mkdir -p "$dsw_dir/.terraform"
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$inst_sa" >"$dsw_dir/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$inst_sa" >"$dsw_dir/.terraform/terraform.tfstate"
  for dsw_pre in "" "--impersonate-sa=${inst_sa}"; do
    rm -f "$state/tf-ds.log" "$state/data-secrets.env"
    env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" GCP_SERVICE_ACCOUNT="$inst_sa" \
      GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$inst_sa" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$inst_sa" \
      bash scripts/deploy/data_secrets.sh --tf-dir "$dsw_dir" --tf-bin "$tmp/bin/tf-ds" ${dsw_pre:+"$dsw_pre"} \
        --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=hugo-test-proj >"$tmp/ds-wif.out" 2>&1 \
      || { echo "data_secrets.sh under WIF (${dsw_pre:-cached SA}) failed: $(cat "$tmp/ds-wif.out")" >&2; return 1; }
    grep -q '^ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none BACKEND_HCL=/.*/ds-wif/dev/backend\.hcl$' "$state/data-secrets.env" \
      && grep -Fxq 'IMP=|' "$state/data-secrets.env" \
      || { echo "WIF (${dsw_pre:-cached SA}) still impersonated in bootstrap.sh: $(cat "$state/data-secrets.env")" >&2; return 1; }
    grep -q '^SA= DIR=.*/tf/envs/dev ARGS=.*output -json CACHE=.*hugo-test-proj-hugo-tfstate' "$state/tf-ds.log" \
      && ! grep -q 'CACHE=[^ ]*impersonate_service_account\|^SA=[^ ]' "$state/tf-ds.log" \
      || { echo "WIF (${dsw_pre:-cached SA}) still impersonated terraform: $(cat "$state/tf-ds.log")" >&2; return 1; }
    grep -Fq "data-secrets: the active credentials already are the service account to impersonate; not impersonating" "$tmp/ds-wif.out"
  done

  # Every PROJECT/ENV form bootstrap.sh takes counts. With an env dir of another project and no
  # SA given, the run is hugo-installer@PROJECT (to terraform and, as IMPERSONATE_SA, to
  # bootstrap.sh); an ambient SA of another project is dropped. A cached backend on a custom bucket is foreign through its SA alone.
  local dsp_dir="$tmp/ds-project/dev" dsp_form
  mkdir -p "$dsp_dir/.terraform"
  printf '{"backend":{"type":"gcs","config":{"bucket":"acme-shared-state","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$amb_imp" >"$dsp_dir/.terraform/terraform.tfstate"
  for dsp_form in "--project hugo-test-proj --env dev" "GCP_PROJECT=hugo-test-proj --env=dev" "--project=hugo-test-proj ENV=dev"; do
    rm -f "$state/tf-ds.log" "$state/data-secrets.env"
    # shellcheck disable=SC2086
    env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" IMPERSONATE_SA="$amb_imp" \
      GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" \
      bash scripts/deploy/data_secrets.sh --tf-dir "$dsp_dir" --tf-bin "$tmp/bin/tf-ds" \
        --bootstrap "$tmp/bin/env-bootstrap.sh" -- $dsp_form >"$tmp/ds-project.out" 2>&1 \
      || { echo "data_secrets.sh with '${dsp_form}' failed: $(cat "$tmp/ds-project.out")" >&2; return 1; }
    head -n1 "$state/tf-ds.log" | grep -q "^SA=${inst_sa} DIR=.*/tf/envs/dev ARGS=.* init -input=false -reconfigure -backend-config=bucket=hugo-test-proj-hugo-tfstate -backend-config=prefix=hugo/dev -backend-config=impersonate_service_account=${inst_sa} CACHE= HCL=\$" \
      || { echo "'${dsp_form}' did not re-initialize as hugo-installer@hugo-test-proj: $(cat "$state/tf-ds.log")" >&2; return 1; }
    ! grep -q 'stale-proj-1\|acme-shared-state' "$state/tf-ds.log" \
      || { echo "'${dsp_form}' read another project's state or SA: $(cat "$state/tf-ds.log")" >&2; return 1; }
    grep -Eq "^ARGS=${dsp_form} IMPERSONATE_SA=${inst_sa}( BACKEND_HCL=/dev/null)?\$" "$state/data-secrets.env" \
      && grep -Fxq "IMP=${inst_sa}|${inst_sa}" "$state/data-secrets.env" \
      || { echo "'${dsp_form}' passed the wrong identity to bootstrap.sh: $(cat "$state/data-secrets.env")" >&2; return 1; }
    grep -Fq "data-secrets: ignoring ambient IMPERSONATE_SA from another project than hugo-test-proj" "$tmp/ds-project.out"
    grep -Fq "ignoring ${dsp_dir} cached Terraform backend: it belongs to project stale-proj-1, not hugo-test-proj" "$tmp/ds-project.out"
  done
  #     The same custom bucket with this project's SA is not foreign and is read in place.
  printf '{"backend":{"type":"gcs","config":{"bucket":"acme-shared-state","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$inst_sa" >"$dsp_dir/.terraform/terraform.tfstate"
  rm -f "$state/tf-ds.log"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsp_dir" --tf-bin "$tmp/bin/tf-ds" --impersonate-sa "$inst_sa" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- PROJECT=hugo-test-proj ENV=dev >"$tmp/ds-project.out" 2>&1
  grep -Fxq "SA=${inst_sa} DIR=${dsp_dir} ARGS=-chdir=${dsp_dir} output -json CACHE=$(tr -d '\n ' <"$dsp_dir/.terraform/terraform.tfstate") HCL=" "$state/tf-ds.log" \
    || { echo "a same-project custom state bucket was not read in place: $(cat "$state/tf-ds.log")" >&2; return 1; }
  #     No SA given: neither terraform nor bootstrap.sh inherit an ambient GOOGLE_/CLOUDSDK_ SA;
  #     terraform reads through the cached backend's SA, and (v17) bootstrap.sh is told it.
  rm -f "$state/tf-ds.log" "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$amb_imp" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsp_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-nosa.out" 2>&1
  grep -q "^SA= DIR=${dsp_dir} ARGS=-chdir=${dsp_dir} output -json" "$state/tf-ds.log" \
    && grep -Fxq "IMP=${inst_sa}|${inst_sa}" "$state/data-secrets.env" \
    && grep -Fxq "ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=${inst_sa}" "$state/data-secrets.env" \
    && ! grep -q 'stale-proj-1' "$state/data-secrets.env" \
    || { echo "an ambient SA leaked with no SA given: $(cat "$state/tf-ds.log" "$state/data-secrets.env")" >&2; return 1; }

  #     Bugbot v16: without an explicit project, every source this run reads must name one
  #     project: backend.hcl of one and a cached backend of another stop before terraform or
  #     bootstrap.sh (2); one agreeing source anchors the run and reaches bootstrap.sh as PROJECT.
  local dsd_dir="$tmp/ds-disagree/dev" dsd_rc=0
  mkdir -p "$dsd_dir/.terraform"
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\n' >"$dsd_dir/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate","prefix":"hugo/dev"}}}\n' \
    >"$dsd_dir/.terraform/terraform.tfstate"
  rm -f "$state/tf-ds.log" "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsd_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-disagree.out" 2>&1 || dsd_rc=$?
  [ "$dsd_rc" -eq 2 ] && [ ! -e "$state/tf-ds.log" ] && [ ! -e "$state/data-secrets.env" ] \
    || { echo "disagreeing project sources exited ${dsd_rc} or ran: $(cat "$tmp/ds-disagree.out")" >&2; return 1; }
  grep -Fq "error: no PROJECT given and the sources disagree: hugo-test-proj from ${dsd_dir}/backend.hcl, stale-proj-1 from ${dsd_dir}/.terraform/terraform.tfstate; pass PROJECT=<id>" "$tmp/ds-disagree.out"
  printf '%s\n' '{"project_id":{"value":"stale-proj-1"}}' >"$tmp/ds-disagree-out.json"
  rm -rf "$dsd_dir/.terraform"
  dsd_rc=0
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" BACKEND_HCL="$dsd_dir/backend.hcl" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsd_dir" --tf-outputs "$tmp/ds-disagree-out.json" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-disagree.out" 2>&1 || dsd_rc=$?
  [ "$dsd_rc" -eq 2 ] && [ ! -e "$state/data-secrets.env" ] \
    || { echo "--tf-outputs and BACKEND_HCL of different projects exited ${dsd_rc}: $(cat "$tmp/ds-disagree.out")" >&2; return 1; }
  #     The SA bootstrap.sh would read from its backend file is checked too: WIF already acting
  #     as it means IMPERSONATE_SA=none, so bootstrap.sh never self-impersonates; otherwise
  #     it gets that SA explicitly.
  local dsb_hcl="$tmp/ds-boot-backend.hcl"
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$inst_sa" >"$dsb_hcl"
  rm -f "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" BACKEND_HCL="$dsb_hcl" GCP_SERVICE_ACCOUNT="$inst_sa" \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-outputs.json" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-bootsa.out" 2>&1 \
    || { echo "data_secrets.sh with a bootstrap backend SA failed: $(cat "$tmp/ds-bootsa.out")" >&2; return 1; }
  grep -Fxq 'ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=none' "$state/data-secrets.env" && grep -Fxq 'IMP=|' "$state/data-secrets.env" \
    || { echo "bootstrap.sh would self-impersonate its backend SA: $(cat "$state/data-secrets.env" "$tmp/ds-bootsa.out")" >&2; return 1; }
  rm -f "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" BACKEND_HCL="$dsb_hcl" \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-outputs.json" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-bootsa.out" 2>&1
  grep -Fxq "ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=${inst_sa}" "$state/data-secrets.env" \
    && grep -Fxq "IMP=${inst_sa}|${inst_sa}" "$state/data-secrets.env" \
    || { echo "bootstrap.sh was not told its backend SA explicitly: $(cat "$state/data-secrets.env")" >&2; return 1; }

  #     Bugbot v17: an explicit PROJECT is never replaced by an inferred one: a project ID
  #     bootstrap.sh accepts (domain-scoped) reaches it as given, one it would reject stops
  #     here (2, value not echoed) before terraform or bootstrap.sh run.
  rm -f "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" BACKEND_HCL=/dev/null PROJECT="example.com:hugo-proj" \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-outputs.json" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-explicit.out" 2>&1 \
    || { echo "data_secrets.sh with a domain-scoped PROJECT failed: $(cat "$tmp/ds-explicit.out")" >&2; return 1; }
  grep -q '^ARGS=ENV=dev PROJECT=example.com:hugo-proj' "$state/data-secrets.env" \
    && ! grep -q 'PROJECT=hugo-test-proj' "$state/data-secrets.env" && ! grep -q 'project hugo-test-proj from' "$tmp/ds-explicit.out" \
    || { echo "an explicit PROJECT was replaced by an inferred one: $(cat "$state/data-secrets.env" "$tmp/ds-explicit.out")" >&2; return 1; }
  local dse_form dse_rc
  for dse_form in env arg; do
    rm -f "$state/data-secrets.env" "$state/tf-ds.log"
    dse_rc=0
    if [ "$dse_form" = "env" ]; then
      env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" PROJECT='Bad_Proj!' \
        bash scripts/deploy/data_secrets.sh --tf-dir "$dsd_dir" --tf-bin "$tmp/bin/tf-ds" \
          --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-explicit.out" 2>&1 || dse_rc=$?
    else
      env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
        bash scripts/deploy/data_secrets.sh --tf-dir "$dsd_dir" --tf-bin "$tmp/bin/tf-ds" \
          --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev --project 'Bad_Proj!' >"$tmp/ds-explicit.out" 2>&1 || dse_rc=$?
    fi
    [ "$dse_rc" -eq 2 ] && [ ! -e "$state/data-secrets.env" ] && [ ! -e "$state/tf-ds.log" ] \
      && grep -Fxq 'error: invalid PROJECT (expected a GCP project ID or <domain>:<project>)' "$tmp/ds-explicit.out" && ! grep -q 'Bad_Proj' "$tmp/ds-explicit.out" \
      || { echo "malformed explicit PROJECT (${dse_form}) exited ${dse_rc} or fell back: $(cat "$tmp/ds-explicit.out")" >&2; return 1; }
  done
  #     A backend whose <p>-hugo-tfstate bucket and SA name two projects is not a project source.
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "hugo-installer@stale-proj-1.iam.gserviceaccount.com"\n' \
    >"$dsd_dir/backend.hcl"
  rm -f "$state/data-secrets.env" "$state/tf-ds.log"
  dsd_rc=0
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsd_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-disagree.out" 2>&1 || dsd_rc=$?
  [ "$dsd_rc" -eq 2 ] && [ ! -e "$state/tf-ds.log" ] && [ ! -e "$state/data-secrets.env" ] \
    && grep -Fxq "error: no PROJECT given and ${dsd_dir}/backend.hcl names two projects: bucket hugo-test-proj, service account stale-proj-1; pass PROJECT=<id>" "$tmp/ds-disagree.out" \
    || { echo "a backend naming two projects exited ${dsd_rc}: $(cat "$tmp/ds-disagree.out")" >&2; return 1; }
  #     An env dir whose SA comes only from its cached backend hands that SA to bootstrap.sh.
  local dsc_dir="$tmp/ds-cached/dev"
  mkdir -p "$dsc_dir/.terraform"
  printf '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$inst_sa" >"$dsc_dir/.terraform/terraform.tfstate"
  rm -f "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" BACKEND_HCL=/dev/null \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsc_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-cached.out" 2>&1 \
    || { echo "data_secrets.sh with a cached backend SA failed: $(cat "$tmp/ds-cached.out")" >&2; return 1; }
  grep -Fxq "ARGS=ENV=dev PROJECT=hugo-test-proj IMPERSONATE_SA=${inst_sa}" "$state/data-secrets.env" \
    || { echo "bootstrap.sh ran without the cached backend SA: $(cat "$state/data-secrets.env" "$tmp/ds-cached.out")" >&2; return 1; }

  #     Bugbot v18: with --tf-outputs, terraform never reads --tf-dir, so neither its cached
  #     nor its backend.hcl SA is this run's identity.
  rm -f "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL -u IMPERSONATE_SA MOCK_HELM_STATE_DIR="$state" BACKEND_HCL=/dev/null \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsc_dir" --tf-outputs "$tmp/tf-data-outputs.json" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-tfo.out" 2>&1 \
    || { echo "data_secrets.sh with --tf-outputs and a cached --tf-dir failed: $(cat "$tmp/ds-tfo.out")" >&2; return 1; }
  grep -q '^ARGS=ENV=dev PROJECT=hugo-test-proj' "$state/data-secrets.env" && grep -Fxq 'IMP=|' "$state/data-secrets.env" \
    && ! grep -q "$inst_sa" "$state/data-secrets.env" \
    || { echo "--tf-outputs ran as --tf-dir's cached SA: $(cat "$state/data-secrets.env" "$tmp/ds-tfo.out")" >&2; return 1; }
  #     An empty project argument clears the project as bootstrap.sh does (the ambient ones
  #     included): it is inferred again and passed last, never the stale value.
  local dse_args
  for dse_form in 'PROJECT=' 'GCP_PROJECT=' '--project=' '--project'; do
    dse_args=(ENV=dev PROJECT=stale-proj-1 "$dse_form")
    [ "$dse_form" != "--project" ] || dse_args+=("")
    rm -f "$state/data-secrets.env"
    env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" BACKEND_HCL=/dev/null \
      PROJECT=stale-proj-1 GCP_PROJECT=stale-proj-1 GOOGLE_CLOUD_PROJECT=stale-proj-1 \
      bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-outputs.json" --no-impersonate \
        --bootstrap "$tmp/bin/env-bootstrap.sh" -- "${dse_args[@]}" >"$tmp/ds-clear.out" 2>&1 \
      || { echo "data_secrets.sh with an empty '${dse_form}' failed: $(cat "$tmp/ds-clear.out")" >&2; return 1; }
    grep -Eq "^ARGS=${dse_args[*]} PROJECT=hugo-test-proj( IMPERSONATE_SA=none)?\$" "$state/data-secrets.env" \
      && ! grep -q 'ignoring Terraform outputs' "$tmp/ds-clear.out" \
      || { echo "an empty '${dse_form}' did not clear the project: $(cat "$state/data-secrets.env" "$tmp/ds-clear.out")" >&2; return 1; }
  done
  #     A domain-scoped project maps to and from its SAs (x@<p>.<domain>.iam...), and no
  #     <domain>:<p>-hugo-tfstate bucket is ever synthesized.
  local dsx_dir="$tmp/ds-domain/dev" dom_sa="hugo-installer@hugo-proj.example.com.iam.gserviceaccount.com"
  mkdir -p "$dsx_dir"
  printf 'bucket = "acme-shared-state"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$amb_imp" >"$dsx_dir/backend.hcl"
  rm -f "$state/data-secrets.env" "$state/tf-ds.log"
  env -u DATABASE_URL -u REDIS_URL -u IMPERSONATE_SA MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsx_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=example.com:hugo-proj >"$tmp/ds-domain.out" 2>&1 \
    || { echo "data_secrets.sh with a domain-scoped PROJECT and a foreign backend failed: $(cat "$tmp/ds-domain.out")" >&2; return 1; }
  grep -Eq "^ARGS=ENV=dev PROJECT=example.com:hugo-proj IMPERSONATE_SA=${dom_sa}( BACKEND_HCL=[^ ]+)?\$" "$state/data-secrets.env" \
    && grep -Fq 'data-secrets: domain-scoped example.com:hugo-proj has no <project>-hugo-tfstate bucket; not reading Terraform outputs' "$tmp/ds-domain.out" \
    && ! grep -q 'example.com:hugo-proj-hugo-tfstate\|@example.com:' "$tmp/ds-domain.out" "$state/tf-ds.log" "$state/data-secrets.env" 2>/dev/null \
    || { echo "a domain-scoped PROJECT got a malformed SA or bucket: $(cat "$state/data-secrets.env" "$tmp/ds-domain.out" "$state/tf-ds.log" 2>/dev/null)" >&2; return 1; }
  printf 'bucket = "acme-shared-state"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$dom_sa" >"$dsx_dir/backend.hcl"
  rm -f "$state/data-secrets.env" "$state/tf-ds.log"
  env -u DATABASE_URL -u REDIS_URL -u IMPERSONATE_SA -u PROJECT -u GCP_PROJECT -u GOOGLE_CLOUD_PROJECT MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsx_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-domain.out" 2>&1 \
    || { echo "data_secrets.sh with a domain-scoped backend SA failed: $(cat "$tmp/ds-domain.out")" >&2; return 1; }
  grep -Eq "^ARGS=ENV=dev PROJECT=example.com:hugo-proj IMPERSONATE_SA=${dom_sa}( BACKEND_HCL=[^ ]+)?\$" "$state/data-secrets.env" \
    || { echo "a domain-scoped backend SA did not name its project: $(cat "$state/data-secrets.env" "$tmp/ds-domain.out")" >&2; return 1; }

  #     Bugbot v19: GOOGLE_CLOUD_PROJECT is as explicit as PROJECT (bootstrap.sh inherits it):
  #     a domain- or prefix-scoped one is kept, a malformed one stops here (2, unechoed).
  local gcp_form
  for gcp_form in example.com:hugo-proj acme:hugo-proj; do
    rm -f "$state/data-secrets.env"
    env -u DATABASE_URL -u REDIS_URL -u PROJECT -u GCP_PROJECT MOCK_HELM_STATE_DIR="$state" BACKEND_HCL=/dev/null \
      GOOGLE_CLOUD_PROJECT="$gcp_form" \
      bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-outputs.json" --no-impersonate \
        --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-gcp.out" 2>&1 \
      || { echo "data_secrets.sh with GOOGLE_CLOUD_PROJECT=${gcp_form} failed: $(cat "$tmp/ds-gcp.out")" >&2; return 1; }
    grep -Eq "^ARGS=ENV=dev PROJECT=${gcp_form}( IMPERSONATE_SA=none)?\$" "$state/data-secrets.env" \
      && grep -Fq "data-secrets: ignoring Terraform outputs of project hugo-test-proj, not ${gcp_form}" "$tmp/ds-gcp.out" \
      || { echo "an ambient GOOGLE_CLOUD_PROJECT=${gcp_form} was dropped: $(cat "$state/data-secrets.env" "$tmp/ds-gcp.out")" >&2; return 1; }
  done
  rm -f "$state/data-secrets.env"
  dse_rc=0
  env -u DATABASE_URL -u REDIS_URL -u PROJECT -u GCP_PROJECT MOCK_HELM_STATE_DIR="$state" BACKEND_HCL=/dev/null \
    GOOGLE_CLOUD_PROJECT='Bad_Proj!' \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-outputs.json" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-gcp.out" 2>&1 || dse_rc=$?
  [ "$dse_rc" -eq 2 ] && [ ! -e "$state/data-secrets.env" ] \
    && grep -Fxq 'error: invalid GOOGLE_CLOUD_PROJECT (expected a GCP project ID or <domain>:<project>)' "$tmp/ds-gcp.out" \
    && ! grep -q 'Bad_Proj' "$tmp/ds-gcp.out" \
    || { echo "a malformed GOOGLE_CLOUD_PROJECT exited ${dse_rc} or reached bootstrap.sh: $(cat "$tmp/ds-gcp.out")" >&2; return 1; }
  #     A prefix-scoped installer SA maps back to its project.
  printf 'bucket = "acme-shared-state"\nprefix = "hugo/dev"\nimpersonate_service_account = "hugo-installer@hugo-proj.acme.iam.gserviceaccount.com"\n' >"$dsx_dir/backend.hcl"
  rm -f "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL -u IMPERSONATE_SA -u PROJECT -u GCP_PROJECT -u GOOGLE_CLOUD_PROJECT MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsx_dir" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-domain.out" 2>&1 \
    || { echo "data_secrets.sh with a prefix-scoped backend SA failed: $(cat "$tmp/ds-domain.out")" >&2; return 1; }
  grep -Eq '^ARGS=ENV=dev PROJECT=acme:hugo-proj IMPERSONATE_SA=hugo-installer@hugo-proj\.acme\.iam\.gserviceaccount\.com( BACKEND_HCL=[^ ]+)?$' "$state/data-secrets.env" \
    || { echo "a prefix-scoped backend SA did not name its project: $(cat "$state/data-secrets.env" "$tmp/ds-domain.out")" >&2; return 1; }
  #     With --tf-outputs, a --tf-dir of another project (backend.hcl and cached backend) never
  #     makes this run hugo-installer@PROJECT: terraform never reads it.
  local dsf_dir="$tmp/ds-tfo-foreign/dev"
  mkdir -p "$dsf_dir/.terraform"
  printf 'bucket = "stale-proj-1-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$amb_imp" >"$dsf_dir/backend.hcl"
  printf '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"%s"}}}\n' \
    "$amb_imp" >"$dsf_dir/.terraform/terraform.tfstate"
  rm -f "$state/data-secrets.env" "$state/tf-ds.log"
  env -u DATABASE_URL -u REDIS_URL -u IMPERSONATE_SA MOCK_HELM_STATE_DIR="$state" BACKEND_HCL=/dev/null \
    bash scripts/deploy/data_secrets.sh --tf-dir "$dsf_dir" --tf-outputs "$tmp/tf-data-outputs.json" --tf-bin "$tmp/bin/tf-ds" \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=hugo-test-proj >"$tmp/ds-tfo.out" 2>&1 \
    || { echo "data_secrets.sh with --tf-outputs and a foreign --tf-dir failed: $(cat "$tmp/ds-tfo.out")" >&2; return 1; }
  grep -Eq '^ARGS=ENV=dev PROJECT=hugo-test-proj( BACKEND_HCL=/dev/null)?$' "$state/data-secrets.env" && grep -Fxq 'IMP=|' "$state/data-secrets.env" \
    && [ ! -e "$state/tf-ds.log" ] \
    || { echo "--tf-outputs with a foreign --tf-dir synthesized an installer SA: $(cat "$state/data-secrets.env" "$tmp/ds-tfo.out")" >&2; return 1; }

  #     Bugbot v20/v21: with BACKEND_HCL unset too, a non-default --tf-dir's backend.hcl and
  #     cached backend (foreign or not) play no part under --tf-outputs: no SA, no
  #     hugo-installer@PROJECT, no BACKEND_HCL handed on, and, with PROJECT omitted, no project
  #     inferred from them and no disagreement with the outputs' project_id.
  local dsf_sa dsf_proj
  for dsf_sa in "$amb_imp" "hugo-other@hugo-test-proj.iam.gserviceaccount.com"; do
    case "$dsf_sa" in
      *@stale-proj-1.*) printf 'bucket = "stale-proj-1-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$dsf_sa" ;;
      *) printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "%s"\n' "$dsf_sa" ;;
    esac >"$dsf_dir/backend.hcl"
    mkdir -p "$dsf_dir/.terraform"
    printf '{"version":3,"backend":{"type":"gcs","config":{"bucket":"%s","impersonate_service_account":"%s"}}}\n' \
      "$(sed -n 's/^bucket = "\(.*\)"$/\1/p' "$dsf_dir/backend.hcl")" "$dsf_sa" >"$dsf_dir/.terraform/terraform.tfstate"
    for dsf_proj in "PROJECT=hugo-test-proj" ""; do
      rm -f "$state/data-secrets.env" "$state/tf-ds.log"
      env -u DATABASE_URL -u REDIS_URL -u IMPERSONATE_SA -u BACKEND_HCL -u PROJECT -u GCP_PROJECT -u GOOGLE_CLOUD_PROJECT \
        MOCK_HELM_STATE_DIR="$state" \
        bash scripts/deploy/data_secrets.sh --tf-dir "$dsf_dir" --tf-outputs "$tmp/tf-data-outputs.json" --tf-bin "$tmp/bin/tf-ds" \
          --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=hugo-v20-noenv ${dsf_proj:+"$dsf_proj"} >"$tmp/ds-tfo.out" 2>&1 \
        || { echo "data_secrets.sh --tf-outputs with --tf-dir SA ${dsf_sa} and '${dsf_proj}' failed: $(cat "$tmp/ds-tfo.out")" >&2; return 1; }
      grep -Fxq 'ARGS=ENV=hugo-v20-noenv PROJECT=hugo-test-proj' "$state/data-secrets.env" && grep -Fxq 'IMP=|' "$state/data-secrets.env" \
        && [ ! -e "$state/tf-ds.log" ] && ! grep -Fq "$dsf_dir" "$tmp/ds-tfo.out" && ! grep -q 'disagree\|two projects' "$tmp/ds-tfo.out" \
        || { echo "--tf-outputs read --tf-dir's backend (${dsf_sa}, '${dsf_proj}'): $(cat "$state/data-secrets.env" "$tmp/ds-tfo.out")" >&2; return 1; }
    done
  done
  rm -rf "$dsf_dir/.terraform"

  #     Outputs of another project (by project_id) never become this project's URLs.
  python3 - "$tmp/tf-data-outputs.json" "$tmp/tf-data-foreign.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["project_id"]["value"] = "stale-proj-1"
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  rm -f "$state/data-secrets.env"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-foreign.json" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=hugo-test-proj >"$tmp/ds-foreign-out.out" 2>&1
  grep -Fxq 'DATABASE_URL=' "$state/data-secrets.env" && grep -Fxq 'REDIS_URL=' "$state/data-secrets.env" \
    || { echo "another project's outputs were turned into URLs: $(cat "$state/data-secrets.env")" >&2; return 1; }
  grep -Fq "data-secrets: ignoring Terraform outputs of project stale-proj-1, not hugo-test-proj" "$tmp/ds-foreign-out.out"
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-foreign.json" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev PROJECT=stale-proj-1 >/dev/null 2>&1
  grep -q '^DATABASE_URL=postgres://' "$state/data-secrets.env" \
    || { echo "matching outputs were not derived: $(cat "$state/data-secrets.env")" >&2; return 1; }

  #     --tf-dir . / .. are canonicalized and mirrored three levels below the temp dir, so the
  #     ../../modules link never lands outside it.
  local dsd_dir="$tmp/ds-dot/dev" dsd_tmp="$tmp/ds-dot-tmp" dsd_rel dsd_cwd
  mkdir -p "$dsd_dir/nested"
  cp "$ds_dir/backend.hcl" "$dsd_dir/backend.hcl"
  for dsd_rel in . ..; do
    dsd_cwd="$dsd_dir"
    [ "$dsd_rel" = . ] || dsd_cwd="$dsd_dir/nested"
    rm -rf "$dsd_tmp" "$state/tf-ds.log"
    mkdir -p "$dsd_tmp"
    (cd "$dsd_cwd" && env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" TMPDIR="$dsd_tmp" \
      bash "$REPO_ROOT/scripts/deploy/data_secrets.sh" --tf-dir "$dsd_rel" --tf-bin "$tmp/bin/tf-ds" --no-impersonate \
        --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev) >"$tmp/ds-dot.out" 2>&1 \
      || { echo "data_secrets.sh --tf-dir ${dsd_rel} failed: $(cat "$tmp/ds-dot.out")" >&2; return 1; }
    grep -q "^SA= DIR=${dsd_tmp}/hugo-data-secrets\.[^/]*/tf/envs/dev ARGS=.* init " "$state/tf-ds.log" \
      || { echo "--tf-dir ${dsd_rel} was not mirrored as tf/envs/dev: $(cat "$state/tf-ds.log")" >&2; return 1; }
    [ -z "$(ls -A "$dsd_tmp")" ] \
      || { echo "--tf-dir ${dsd_rel} left files outside its temp dir: $(ls -A "$dsd_tmp")" >&2; return 1; }
  done

  # An explicit --tf-outputs that cannot be read is an error (2), never a silent skip.
  rm -f "$state/data-secrets.env"
  rc=0
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/no-such-outputs.json" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >"$tmp/ds-unreadable.out" 2>&1 || rc=$?
  [ "$rc" -eq 2 ] || { echo "an unreadable --tf-outputs exited ${rc}: $(cat "$tmp/ds-unreadable.out")" >&2; return 1; }
  grep -Fq "error: Terraform outputs file $tmp/no-such-outputs.json does not exist or is unreadable" "$tmp/ds-unreadable.out"
  [ ! -e "$state/data-secrets.env" ] || { echo "bootstrap.sh ran with an unreadable --tf-outputs" >&2; return 1; }

  # IPv6 private addresses are bracketed in both URLs.
  python3 - "$tmp/tf-data-outputs.json" "$tmp/tf-data-v6.json" <<'PY2'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["sql_private_ip"]["value"] = "fd00:20::3"
doc["redis_host"]["value"] = "fd00:30::4"
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY2
  env -u DATABASE_URL -u REDIS_URL MOCK_HELM_STATE_DIR="$state" \
    bash scripts/deploy/data_secrets.sh --tf-outputs "$tmp/tf-data-v6.json" --no-impersonate \
      --bootstrap "$tmp/bin/env-bootstrap.sh" -- ENV=dev >/dev/null 2>&1
  grep -Fxq 'DATABASE_URL=postgres://hugo:fake-p%40ss%2Fw0rd@[fd00:20::3]:5432/hugo?sslmode=require' "$state/data-secrets.env" \
    || { echo "IPv6 Cloud SQL host not bracketed" >&2; return 1; }
  grep -Fxq "REDIS_URL=rediss://:fake-auth%2Bstr@[fd00:30::4]:6378/0?cacert_b64=${ca_b64}" "$state/data-secrets.env" \
    || { echo "IPv6 Memorystore host not bracketed" >&2; return 1; }

  # 2H. A full impersonating cloud-up (operator account, installer SA from backend.hcl) runs the
  #     real deploy and readiness with that SA; dev seeds, prod skips the seed. Only tf-apply,
  #     kube, vertex and seed are stubbed through $(MAKE).
  cat >"$tmp/bin/mock-make" <<EOF
#!/usr/bin/env bash
printf 'ARGS=%s\n' "\$*" >>"${state}/make-calls.log"
printf 'IMP=%s|%s|%s ARGS=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" "\${VERTEX_IMPERSONATE_SA:-}" "\$*" >>"${state}/make-imp.log"
printf 'ISA=%s ARGS=%s\n' "\${IMPERSONATE_SA-<unset>}" "\$*" >>"${state}/make-isa.log"
target=""
for a in "\$@"; do
  case "\$a" in -*|*=*) ;; *) target="\$a"; break ;; esac
done
case "\$target" in
  tf-apply|kube|vertex|seed) exit 0 ;;
  deploy) [ "\${MOCK_MAKE_STUB_DEPLOY:-0}" != "1" ] || exit 0 ;;
esac
exec make "\$@"
EOF
  cat >"$tmp/bin/mock-ready-make" <<EOF
#!/usr/bin/env bash
{
  printf 'ARGS=%s\n' "\$*"
  printf 'IMPERSONATE_SA=%s\n' "\${IMPERSONATE_SA:-}"
  printf 'NO_IMPERSONATE=%s\n' "\${NO_IMPERSONATE:-}"
  printf 'EXPECTED_VERSION=%s\n' "\${EXPECTED_VERSION:-}"
} >"${state}/imp-ready.env"
EOF
  chmod +x "$tmp/bin/mock-make" "$tmp/bin/mock-ready-make"
  printf '{"providers": {"vertex": {"keys": [{"name": "vertex", "vertex_key_config": {"project_id": "hugo-test-proj", "region": "us-central1"}}]}}}\n' \
    >"$tmp/bifrost-imp.json"
  mkdir -p "$tmp/tf-envs/prod"
  sed 's#hugo/dev#hugo/prod#' "$tmp/tf-envs/dev/backend.hcl" >"$tmp/tf-envs/prod/backend.hcl"
  run_imp_cloud_up() {
    local env_name="$1"
    shift
    rm -f "$state/make-calls.log" "$state/make-imp.log" "$state/make-isa.log" "$state/imp-ready.env" "$state/terraform.log" "$state/gcloud.log"
    env MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
      GCLOUD_BIN="$tmp/bin/gcloud" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
      TF_BIN="$tmp/bin/terraform" TF_ENVS_DIR="$tmp/tf-envs" \
      SECRETS_BOOTSTRAP_SCRIPT="$tmp/bin/mock-secrets-bootstrap.sh" \
      READY_MAKE_BIN="$tmp/bin/mock-ready-make" FORCE_MAKE_READY=1 \
      BIFROST_CONFIG_OUT="$tmp/bifrost-imp.json" RELEASE_BUCKET="hugo-test-releases" \
      API_URL="$api_url" PARITY_TIMEOUT_SEC=10 PARITY_POLL_INTERVAL_SEC=1 DEPLOY_SMOKE_CMD="true" \
      "$@" make --no-print-directory cloud-up ENV="$env_name" MAKE="$tmp/bin/mock-make" \
      >"$tmp/imp-cloud-up-${env_name}.out" 2>&1 \
      || { echo "impersonating cloud-up ENV=${env_name} failed: $(tail -n 20 "$tmp/imp-cloud-up-${env_name}.out")" >&2; return 1; }
  }
  local imp_sa="hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
  local id_args="IMPERSONATE_SA=${imp_sa} NO_IMPERSONATE=0 VERTEX_USE_IMPERSONATION=1 VERTEX_IMPERSONATE_SA=${imp_sa} GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=${imp_sa} CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT=${imp_sa}"
  rm -f "$state/history.json" "$state/current_version" "$state/kubectl-exec.log"
  run_imp_cloud_up dev
  grep -q '^ARGS=.*deploy ENV=dev REL=latest' "$state/make-calls.log"
  #    The project cloud-up resolved (backend.hcl here) reaches every sub-make; REGION only
  #    when set.
  local scoped_target
  for scoped_target in tf-apply kube deploy cloud-seed; do
    grep -Eq "^ARGS=--no-print-directory ${scoped_target} ENV=dev( .*)? PROJECT=hugo-test-proj\$" "$state/make-calls.log" \
      || { echo "cloud-up did not forward PROJECT to make ${scoped_target}: $(grep " ${scoped_target} " "$state/make-calls.log")" >&2; return 1; }
  done
  ! grep -q 'REGION=' "$state/make-calls.log" || return 1
  #    The dev seed runs inside the deployed API pod (Cloud SQL is private-IP only), as the
  #    installer SA, and never as the host-side `make seed` with a nonexistent config/dev.env.
  grep -Fxq "ARGS=--no-print-directory cloud-seed ENV=dev TF_DIR=$tmp/tf-envs/dev ${id_args} PROJECT=hugo-test-proj" "$state/make-calls.log" \
    || { echo "dev cloud-up did not run make cloud-seed: $(cat "$state/make-calls.log")" >&2; return 1; }
  grep -Fxq "IMP=${imp_sa}|${imp_sa} ARGS=-n hugo exec deploy/hugo-cloud-api -- /usr/local/bin/hugo-cloud seed --env dev" "$state/kubectl-exec.log" \
    || { echo "cloud-seed did not exec hugo-cloud seed in the API pod as the installer: $(cat "$state/kubectl-exec.log" 2>/dev/null)" >&2; return 1; }
  ! grep -Eq -- '--no-print-directory seed( |$)' "$state/make-calls.log" \
    || { echo "cloud-up ran the host-side make seed: $(cat "$state/make-calls.log")" >&2; return 1; }
  grep -Fq "seed: running hugo-cloud seed --env dev in hugo/deploy/hugo-cloud-api" "$tmp/imp-cloud-up-dev.out"
  grep -q "^SA=${imp_sa} .*ARGS=-chdir=$tmp/tf-envs/dev output -json" "$state/terraform.log" \
    || { echo "cloud-up deploy did not read outputs as the installer SA: $(cat "$state/terraform.log")" >&2; return 1; }
  grep -Fq "ARGS=--impersonate-service-account=${imp_sa} storage buckets describe gs://hugo-test-releases" "$state/gcloud.log" \
    || { echo "cloud-up release resolution did not impersonate the installer: $(cat "$state/gcloud.log")" >&2; return 1; }
  [ "$(tr -d '[:space:]' <"$state/current_version")" = "$ver190" ]
  grep -Fxq "IMPERSONATE_SA=${imp_sa}" "$state/imp-ready.env" \
    || { echo "readiness did not receive the installer SA: $(cat "$state/imp-ready.env")" >&2; return 1; }
  grep -Fq " IMPERSONATE_SA=${imp_sa}" "$state/imp-ready.env"
  grep -Fxq 'NO_IMPERSONATE=' "$state/imp-ready.env"
  grep -Fxq "EXPECTED_VERSION=${ver190}" "$state/imp-ready.env"

  #     A foreign ambient impersonation SA never reaches make vertex (or any later step).
  run_imp_cloud_up dev MOCK_MAKE_STUB_DEPLOY=1 SKIP_READY=1 SKIP_SEED=1 \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    VERTEX_IMPERSONATE_SA="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    IMPERSONATE_SA="hugo-installer@stale-proj-1.iam.gserviceaccount.com"
  grep -Fq "IMP=${imp_sa}|${imp_sa}|${imp_sa} ARGS=--no-print-directory vertex ENV=dev" "$state/make-imp.log" \
    || { echo "make vertex did not get the target project's installer SA: $(cat "$state/make-imp.log")" >&2; return 1; }
  [ -s "$state/make-imp.log" ] && ! grep -q 'stale-proj-1' "$state/make-imp.log" "$state/make-isa.log" \
    || { echo "cloud-up passed a foreign ambient SA to a child make: $(cat "$state/make-imp.log" "$state/make-isa.log")" >&2; return 1; }
  grep -q "^ISA=${imp_sa} ARGS=--no-print-directory vertex " "$state/make-isa.log" \
    || { echo "IMPERSONATE_SA was not rewritten with the GOOGLE_/CLOUDSDK_ variables: $(cat "$state/make-isa.log")" >&2; return 1; }

  #     v16: the caller's command-line identity (MAKEFLAGS, as `make cloud-up IMPERSONATE_SA=...`
  #     passes it down) never overrides the one cloud-up hands each child make.
  rm -f "$state/history.json" "$state/current_version"
  run_imp_cloud_up dev SKIP_READY=1 SKIP_SEED=1 \
    MAKEFLAGS=" -- IMPERSONATE_SA=hugo-installer@stale-proj-1.iam.gserviceaccount.com VERTEX_USE_IMPERSONATION=0"
  grep -Fq "ARGS=--impersonate-service-account=${imp_sa} storage buckets describe gs://hugo-test-releases" "$state/gcloud.log" \
    && ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    || { echo "MAKEFLAGS overrode the child make deploy identity: $(cat "$state/gcloud.log")" >&2; return 1; }
  grep -q "^ARGS=--no-print-directory vertex .* VERTEX_USE_IMPERSONATION=1 VERTEX_IMPERSONATE_SA=${imp_sa} " "$state/make-calls.log" \
    || { echo "make vertex did not get the identity on its command line: $(grep vertex "$state/make-calls.log")" >&2; return 1; }

  #     A same-project custom IMPERSONATE_SA is kept, and is what the self-impersonation guard
  #     checks: WIF already acting as it disables impersonation (IMPERSONATE_SA unset too).
  local ci_sa="ci-deployer@hugo-test-proj.iam.gserviceaccount.com"
  run_imp_cloud_up dev MOCK_MAKE_STUB_DEPLOY=1 SKIP_READY=1 SKIP_SEED=1 \
    IMPERSONATE_SA="$ci_sa" GCP_SERVICE_ACCOUNT="$ci_sa"
  grep -Fq "IMP=|| ARGS=--no-print-directory vertex ENV=dev" "$state/make-imp.log" \
    || { echo "cloud-up impersonated the custom SA it already runs as: $(cat "$state/make-imp.log")" >&2; return 1; }
  grep -q '^ISA=<unset> ARGS=--no-print-directory vertex ' "$state/make-isa.log" \
    || { echo "IMPERSONATE_SA survived disabled impersonation: $(cat "$state/make-isa.log")" >&2; return 1; }
  run_imp_cloud_up dev MOCK_MAKE_STUB_DEPLOY=1 SKIP_READY=1 SKIP_SEED=1 IMPERSONATE_SA="$ci_sa"
  grep -Fq "IMP=${ci_sa}|${ci_sa}|${ci_sa} ARGS=--no-print-directory vertex ENV=dev" "$state/make-imp.log" \
    || { echo "a same-project custom IMPERSONATE_SA was not kept: $(cat "$state/make-imp.log")" >&2; return 1; }

  #     make vertex gets PROJECT, and the regions and quota project of vertex_bifrost_env unless
  #     the caller set them; the raw outputs never touch disk.
  cp "$tmp/tf-outputs.json" "$tmp/tf-outputs.base.json"
  python3 - "$tmp/tf-outputs.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["vertex_bifrost_env"] = {"sensitive": False, "value": {
    "HUGO_ENV": "dev", "VERTEX_PROJECT_ID": "hugo-test-proj", "VERTEX_QUOTA_PROJECT_ID": "hugo-quota-proj",
    "VERTEX_REGION": "us-central1", "VERTEX_REGIONS": "us-central1,europe-west4", "GOOGLE_CLOUD_QUOTA_PROJECT": "hugo-quota-proj"}}
json.dump(doc, open(sys.argv[1], "w", encoding="utf-8"))
PY
  run_imp_cloud_up dev MOCK_MAKE_STUB_DEPLOY=1 SKIP_READY=1 SKIP_SEED=1
  grep -Fxq "ARGS=--no-print-directory vertex ENV=dev PROJECT=hugo-test-proj VERTEX_REGIONS=us-central1,europe-west4 VERTEX_QUOTA_PROJECT_ID=hugo-quota-proj ${id_args}" \
    "$state/make-calls.log" \
    || { echo "make vertex did not get the Terraform Vertex settings: $(grep vertex "$state/make-calls.log")" >&2; return 1; }
  run_imp_cloud_up dev MOCK_MAKE_STUB_DEPLOY=1 SKIP_READY=1 SKIP_SEED=1 VERTEX_REGIONS=asia-east1
  grep -Fxq "ARGS=--no-print-directory vertex ENV=dev PROJECT=hugo-test-proj VERTEX_QUOTA_PROJECT_ID=hugo-quota-proj ${id_args}" "$state/make-calls.log" \
    || { echo "cloud-up overrode the caller's VERTEX_REGIONS: $(grep vertex "$state/make-calls.log")" >&2; return 1; }
  mv "$tmp/tf-outputs.base.json" "$tmp/tf-outputs.json"

  #     Without PROJECT, a backend.hcl whose SA names another project than its bucket stops
  #     cloud-up before terraform apply and the secrets bootstrap, impersonating or not.
  local mismatch_envs="$tmp/mismatch-envs"
  mkdir -p "$mismatch_envs/dev"
  cat >"$mismatch_envs/dev/backend.hcl" <<'EOT'
bucket                      = "hugo-test-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@stale-proj-1.iam.gserviceaccount.com"
EOT
  local mm_cred
  for mm_cred in "$tmp/wif-creds.json" ""; do
    rm -f "$state/terraform.log" "$state/make-calls.log" "$state/data-secrets.env" "$state/secrets.log"
    rc=0
    env MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" GOOGLE_APPLICATION_CREDENTIALS="$mm_cred" \
      GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/terraform" TF_ENVS_DIR="$mismatch_envs" \
      SECRETS_BOOTSTRAP_SCRIPT="$tmp/bin/mock-secrets-bootstrap.sh" \
      make --no-print-directory cloud-up ENV=dev MAKE="$tmp/bin/mock-make" >"$tmp/mismatch.out" 2>&1 || rc=$?
    [ "$rc" -eq 2 ] || { echo "backend.hcl SA mismatch exited ${rc}: $(cat "$tmp/mismatch.out")" >&2; return 1; }
    grep -Fq "backend.hcl mismatch: impersonate_service_account 'hugo-installer@stale-proj-1.iam.gserviceaccount.com' does not match project 'hugo-test-proj'" "$tmp/mismatch.out"
    [ ! -e "$state/terraform.log" ] && [ ! -e "$state/make-calls.log" ] && [ ! -e "$state/data-secrets.env" ] \
      && [ ! -s "$state/secrets.log" ] \
      || { echo "cloud-up ran a step before rejecting backend.hcl" >&2; return 1; }
  done

  run_imp_cloud_up prod MOCK_MAKE_STUB_DEPLOY=1 SKIP_READY=1 REGION=us-east1
  grep -q '^ARGS=.*deploy ENV=prod REL=latest' "$state/make-calls.log"
  for scoped_target in tf-apply kube deploy; do
    grep -Eq "^ARGS=--no-print-directory ${scoped_target} ENV=prod( .*)? PROJECT=hugo-test-proj REGION=us-east1\$" "$state/make-calls.log" \
      || { echo "cloud-up did not forward PROJECT/REGION to make ${scoped_target}: $(grep " ${scoped_target} " "$state/make-calls.log")" >&2; return 1; }
  done
  ! grep -q '^ARGS=.*seed' "$state/make-calls.log" \
    || { echo "prod cloud-up seeded: $(cat "$state/make-calls.log")" >&2; return 1; }

  # 2I. make cloud-seed / deploy.sh --seed: ENV=dev only (refused before any kubectl call), the
  #     API pod's namespace from --tf-outputs, no impersonation under NO_IMPERSONATE (an ambient
  #     SA is dropped), dry-run, a redacted failure, and the host-side `make seed` (no
  #     config/dev.env) only when the caller exported DATABASE_URL or POSTGRES_HOST.
  local seed_env
  for seed_env in prod staging; do
    rm -f "$state/kubectl-exec.log"
    rc=0
    env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" \
      make --no-print-directory cloud-seed ENV="$seed_env" >"$tmp/cloud-seed-${seed_env}.out" 2>&1 || rc=$?
    [ "$rc" -eq 2 ] && grep -Fq "error: make cloud-seed only seeds ENV=dev (got '${seed_env}')" "$tmp/cloud-seed-${seed_env}.out" \
      || { echo "make cloud-seed ENV=${seed_env} exited ${rc}: $(cat "$tmp/cloud-seed-${seed_env}.out")" >&2; return 1; }
    rc=0
    env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" HELM_BIN="$tmp/no-helm" \
      bash scripts/deploy/deploy.sh --seed --env "$seed_env" --no-impersonate >"$tmp/deploy-seed-${seed_env}.out" 2>&1 || rc=$?
    [ "$rc" -eq 2 ] && grep -Fq "error: --seed loads demo data and only runs against ENV=dev (got '${seed_env}')" "$tmp/deploy-seed-${seed_env}.out" \
      || { echo "deploy.sh --seed --env ${seed_env} exited ${rc}: $(cat "$tmp/deploy-seed-${seed_env}.out")" >&2; return 1; }
    [ ! -e "$state/kubectl-exec.log" ] || { echo "a ${seed_env} seed reached kubectl: $(cat "$state/kubectl-exec.log")" >&2; return 1; }
  done
  printf '%s\n' '{"workload_identities":{"sensitive":false,"value":{"api":{"namespace":"hugo-alt"}}}}' >"$tmp/seed-outputs.json"
  rm -f "$state/kubectl-exec.log"
  env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" HELM_BIN="$tmp/no-helm" TF_OUTPUTS="$tmp/seed-outputs.json" \
    NO_IMPERSONATE=1 GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    make --no-print-directory cloud-seed ENV=dev >"$tmp/cloud-seed-ns.out" 2>&1 \
    || { echo "make cloud-seed with --tf-outputs failed: $(cat "$tmp/cloud-seed-ns.out")" >&2; return 1; }
  grep -Fxq "IMP=| ARGS=-n hugo-alt exec deploy/hugo-cloud-api -- /usr/local/bin/hugo-cloud seed --env dev" "$state/kubectl-exec.log" \
    || { echo "cloud-seed ignored the outputs namespace or NO_IMPERSONATE: $(cat "$state/kubectl-exec.log" 2>/dev/null)" >&2; return 1; }
  rm -f "$state/kubectl-exec.log"
  env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" HELM_BIN="$tmp/no-helm" \
    bash scripts/deploy/deploy.sh --seed --env dev --no-impersonate --dry-run >"$tmp/seed-dry.out" 2>&1
  grep -Fxq "seed: dry-run would run hugo-cloud seed --env dev in hugo/deploy/hugo-cloud-api" "$tmp/seed-dry.out" \
    && [ ! -e "$state/kubectl-exec.log" ] \
    || { echo "seed dry-run ran or misreported: $(cat "$tmp/seed-dry.out")" >&2; return 1; }
  rc=0
  env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" HELM_BIN="$tmp/no-helm" \
    MOCK_KUBECTL_EXEC_ERR='connect postgres://hugo:seed-pw-1@10.0.0.3:5432/hugo failed token=seed-tok-2' \
    bash scripts/deploy/deploy.sh --seed --env dev --no-impersonate >"$tmp/seed-fail.out" 2>&1 || rc=$?
  [ "$rc" -eq 1 ] && grep -Fq "error: hugo-cloud seed failed in hugo/deploy/hugo-cloud-api (exit 1):" "$tmp/seed-fail.out" \
    || { echo "a failed in-pod seed exited ${rc}: $(cat "$tmp/seed-fail.out")" >&2; return 1; }
  ! grep -q 'seed-pw-1\|seed-tok-2' "$tmp/seed-fail.out" \
    || { echo "a failed in-pod seed leaked a secret: $(cat "$tmp/seed-fail.out")" >&2; return 1; }
  local host_db
  for host_db in DATABASE_URL=postgres://hugo:pw@db.example.test/hugo POSTGRES_HOST=db.example.test; do
    rm -f "$state/make-calls.log" "$state/kubectl-exec.log"
    env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" "$host_db" \
      make --no-print-directory cloud-seed ENV=dev MAKE="$tmp/bin/mock-make" >"$tmp/cloud-seed-host.out" 2>&1 \
      || { echo "host-side cloud-seed (${host_db%%=*}) failed: $(cat "$tmp/cloud-seed-host.out")" >&2; return 1; }
    grep -Fxq "ARGS=--no-print-directory seed ENV= STACK_ENV_FILE=/dev/null SEED_ARGS=--env=dev" "$state/make-calls.log" \
      && [ ! -e "$state/kubectl-exec.log" ] \
      || { echo "cloud-seed with ${host_db%%=*} did not seed from this host: $(cat "$state/make-calls.log" 2>/dev/null)" >&2; return 1; }
    #   v16: DRY_RUN (1/true/yes) is honoured before the host-side seed, which never runs.
    local seed_dry
    for seed_dry in 1 true YES; do
      rm -f "$state/make-calls.log" "$state/kubectl-exec.log"
      env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" "$host_db" DRY_RUN="$seed_dry" \
        make --no-print-directory cloud-seed ENV=dev MAKE="$tmp/bin/mock-make" >"$tmp/cloud-seed-dry.out" 2>&1 \
        || { echo "cloud-seed DRY_RUN=${seed_dry} with ${host_db%%=*} failed: $(cat "$tmp/cloud-seed-dry.out")" >&2; return 1; }
      grep -q '^dry-run: cloud-seed would run make seed ' "$tmp/cloud-seed-dry.out" \
        && [ ! -e "$state/make-calls.log" ] && [ ! -e "$state/kubectl-exec.log" ] \
        || { echo "cloud-seed DRY_RUN=${seed_dry} with ${host_db%%=*} seeded: $(cat "$tmp/cloud-seed-dry.out" "$state/make-calls.log" 2>/dev/null)" >&2; return 1; }
    done
  done
  #   v17: one DRY_RUN rule on both paths: 1/true/yes is a dry run (the in-cluster path gets
  #   --dry-run and DRY_RUN=1, never a raw `true` deploy.sh would reject), ""/0/false/no is
  #   live, anything else exits 2 before either seed.
  for seed_dry in true Yes 1; do
    rm -f "$state/kubectl-exec.log"
    env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" HELM_BIN="$tmp/no-helm" NO_IMPERSONATE=1 DRY_RUN="$seed_dry" \
      make --no-print-directory cloud-seed ENV=dev >"$tmp/cloud-seed-dry.out" 2>&1 \
      || { echo "in-cluster cloud-seed DRY_RUN=${seed_dry} failed: $(cat "$tmp/cloud-seed-dry.out")" >&2; return 1; }
    grep -Fxq "seed: dry-run would run hugo-cloud seed --env dev in hugo/deploy/hugo-cloud-api" "$tmp/cloud-seed-dry.out" \
      && [ ! -e "$state/kubectl-exec.log" ] \
      || { echo "in-cluster cloud-seed DRY_RUN=${seed_dry} seeded or misreported: $(cat "$tmp/cloud-seed-dry.out")" >&2; return 1; }
  done
  for seed_dry in false NO 0; do
    rm -f "$state/kubectl-exec.log"
    env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" HELM_BIN="$tmp/no-helm" NO_IMPERSONATE=1 DRY_RUN="$seed_dry" \
      make --no-print-directory cloud-seed ENV=dev >"$tmp/cloud-seed-live.out" 2>&1 \
      || { echo "in-cluster cloud-seed DRY_RUN=${seed_dry} failed: $(cat "$tmp/cloud-seed-live.out")" >&2; return 1; }
    grep -Fxq "IMP=| ARGS=-n hugo exec deploy/hugo-cloud-api -- /usr/local/bin/hugo-cloud seed --env dev" "$state/kubectl-exec.log" \
      || { echo "cloud-seed DRY_RUN=${seed_dry} did not seed live: $(cat "$tmp/cloud-seed-live.out")" >&2; return 1; }
  done
  for host_db in "" POSTGRES_HOST=db.example.test; do
    rm -f "$state/make-calls.log" "$state/kubectl-exec.log"
    rc=0
    env MOCK_HELM_STATE_DIR="$state" KUBECTL_BIN="$tmp/bin/kubectl" HELM_BIN="$tmp/no-helm" NO_IMPERSONATE=1 DRY_RUN=maybe \
      ${host_db:+"$host_db"} make --no-print-directory cloud-seed ENV=dev MAKE="$tmp/bin/mock-make" >"$tmp/cloud-seed-bad.out" 2>&1 || rc=$?
    [ "$rc" -ne 0 ] && grep -Fq 'error: invalid DRY_RUN (expected 1/true/yes or 0/false/no)' "$tmp/cloud-seed-bad.out" \
      && [ ! -e "$state/make-calls.log" ] && [ ! -e "$state/kubectl-exec.log" ] \
      || { echo "cloud-seed DRY_RUN=maybe (${host_db:-cluster}) exited ${rc} or seeded: $(cat "$tmp/cloud-seed-bad.out")" >&2; return 1; }
  done

  # 3. Without PROJECT, resolve.sh anchors on the --tf-outputs project_id ahead of TF_DIR:
  #    another project's backend.hcl, cached backend and ambient impersonation SA are
  #    ignored, so the --tf-outputs bucket is read as that project's installer only.
  local anchor_dir="$tmp/anchor-tf/dev"
  mkdir -p "$anchor_dir/.terraform"
  cat >"$anchor_dir/backend.hcl" <<'EOF'
bucket                      = "stale-proj-1-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@stale-proj-1.iam.gserviceaccount.com"
EOF
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate","impersonate_service_account":"hugo-installer@stale-proj-1.iam.gserviceaccount.com"}}}' \
    >"$anchor_dir/.terraform/terraform.tfstate"
  printf '%s\n' '{"project_id":{"sensitive":false,"value":"hugo-test-proj"},"releases_bucket_name":{"sensitive":false,"value":"hugo-test-releases"}}' \
    >"$tmp/anchor-tf-outputs.json"
  rm -f "$state/gcloud.log" "$state/terraform.log"
  local anchor_ver
  anchor_ver="$(MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/terraform" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$anchor_dir" \
      --tf-outputs "$tmp/anchor-tf-outputs.json" --print-version 2>"$tmp/anchor-resolve.err")" \
    || { echo "resolve.sh anchored on --tf-outputs failed: $(cat "$tmp/anchor-resolve.err")" >&2; return 1; }
  [ "$anchor_ver" = "$ver184" ] || { echo "anchored resolve gave '$anchor_ver'" >&2; return 1; }
  grep -Fq "ignoring $anchor_dir/backend.hcl for project stale-proj-1 (project hugo-test-proj from --tf-outputs)" "$tmp/anchor-resolve.err" \
    || { echo "foreign backend.hcl not ignored behind --tf-outputs: $(cat "$tmp/anchor-resolve.err")" >&2; return 1; }
  grep -Fq "ignoring $anchor_dir cached Terraform backend stale-proj-1-hugo-tfstate (project hugo-test-proj from --tf-outputs)" "$tmp/anchor-resolve.err"
  grep -Fq "ignoring ambient impersonation service account from another project (project hugo-test-proj from --tf-outputs)" "$tmp/anchor-resolve.err"
  grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com' "$state/gcloud.log" \
    || { echo "--tf-outputs bucket not read as the anchor project's installer: $(cat "$state/gcloud.log")" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    || { echo "--tf-outputs bucket paired with another project's identity: $(cat "$state/gcloud.log")" >&2; return 1; }
  ! grep -q -- "-chdir=$anchor_dir" "$state/terraform.log" 2>/dev/null \
    || { echo "resolve.sh read another project's cached Terraform state: $(cat "$state/terraform.log")" >&2; return 1; }

  #    With backend.hcl as the anchor, a cached backend of another project still disables TF_DIR.
  cat >"$anchor_dir/backend.hcl" <<'EOF'
bucket = "hugo-test-proj-hugo-tfstate"
prefix = "hugo/dev"
EOF
  rm -f "$state/terraform.log"
  MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
    GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/terraform" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$anchor_dir" --print-version \
      >/dev/null 2>"$tmp/anchor-hcl.err" || true
  grep -Fq "ignoring $anchor_dir cached Terraform backend stale-proj-1-hugo-tfstate (project hugo-test-proj from backend.hcl)" "$tmp/anchor-hcl.err" \
    || { echo "stale cached backend not ignored behind backend.hcl: $(cat "$tmp/anchor-hcl.err")" >&2; return 1; }
  ! grep -q -- "-chdir=$anchor_dir" "$state/terraform.log" 2>/dev/null \
    || { echo "resolve.sh ran terraform output against a stale cached backend: $(cat "$state/terraform.log")" >&2; return 1; }

  #    --tf-outputs naming no project (sensitive project_id, custom bucket) is isolated from a
  #    foreign TF_DIR and an ambient SA: its bucket is read without impersonation.
  local iso_dir="$tmp/iso-tf/dev"
  mkdir -p "$iso_dir/.terraform"
  cat >"$iso_dir/backend.hcl" <<'EOF'
bucket                      = "stale-proj-1-hugo-tfstate"
impersonate_service_account = "hugo-installer@stale-proj-1.iam.gserviceaccount.com"
EOF
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"stale-proj-1-hugo-tfstate"}}}' >"$iso_dir/.terraform/terraform.tfstate"
  printf '%s\n' '{"project_id":{"sensitive":true,"value":"hidden"},"releases_bucket_name":{"sensitive":false,"value":"hugo-test-releases"}}' \
    >"$tmp/iso-tf-outputs.json"
  rm -f "$state/gcloud.log" "$state/terraform.log"
  local iso_ver
  iso_ver="$(MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/terraform" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$iso_dir" \
      --tf-outputs "$tmp/iso-tf-outputs.json" --print-version 2>"$tmp/iso-resolve.err")" \
    || { echo "resolve.sh with project-less --tf-outputs failed: $(cat "$tmp/iso-resolve.err")" >&2; return 1; }
  [ "$iso_ver" = "$ver184" ]
  grep -Fq "names no project; ignoring $iso_dir and the ambient impersonation service account" "$tmp/iso-resolve.err"
  grep -Fq 'storage cat gs://hugo-test-releases/' "$state/gcloud.log"
  ! grep -q 'stale-proj-1\|--impersonate-service-account' "$state/gcloud.log" \
    || { echo "project-less --tf-outputs paired with TF_DIR or ambient identity: $(cat "$state/gcloud.log")" >&2; return 1; }
  [ ! -e "$state/terraform.log" ] || { echo "resolve.sh read the foreign TF_DIR: $(cat "$state/terraform.log")" >&2; return 1; }

  #    A cached backend with a custom bucket names its project by its SA; with nothing cached,
  #    TF_DIR's own project_id output is the anchor. Either way a foreign ambient SA is rejected.
  local sa_dir="$tmp/sa-tf/dev"
  mkdir -p "$sa_dir/.terraform"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"acme-shared-state","impersonate_service_account":"hugo-installer@hugo-test-proj.iam.gserviceaccount.com"}}}' \
    >"$sa_dir/.terraform/terraform.tfstate"
  cat >"$tmp/bin/tf-sa" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >>"$state/tf-sa.log"
case " \$* " in
  *" output -raw releases_bucket_name "*) printf 'hugo-test-releases' ;;
  *" output -raw project_id "*) printf 'hugo-test-proj' ;;
esac
exit 0
EOF
  chmod +x "$tmp/bin/tf-sa"
  rm -f "$state/gcloud.log" "$state/tf-sa.log"
  local sa_ver
  sa_ver="$(MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-sa" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$sa_dir" --print-version \
      2>"$tmp/sa-resolve.err")" || { echo "resolve.sh with a cached SA failed: $(cat "$tmp/sa-resolve.err")" >&2; return 1; }
  [ "$sa_ver" = "$ver184" ] || { echo "cached-SA resolve printed '${sa_ver}'" >&2; return 1; }
  grep -Fq "ignoring ambient impersonation service account from another project (project hugo-test-proj from the cached backend)" "$tmp/sa-resolve.err" \
    || { echo "cached SA did not name the project: $(cat "$tmp/sa-resolve.err")" >&2; return 1; }
  grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com' "$state/gcloud.log" \
    || { echo "cached-SA resolve did not impersonate hugo-test-proj's installer: $(cat "$state/gcloud.log")" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    || { echo "cached-SA resolve used the ambient SA: $(cat "$state/gcloud.log")" >&2; return 1; }
  #    v16: an explicit custom --bucket is only the artifact source: an explicit --tf-dir still
  #    anchors the target project (its cached backend here), whose installer reads the bucket,
  #    and the ambient SA of another project is dropped.
  rm -f "$state/gcloud.log" "$state/tf-sa.log"
  sa_ver="$(MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-sa" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --bucket hugo-test-releases --tf-dir "$sa_dir" --print-version \
      2>"$tmp/sa-resolve.err")" || { echo "custom --bucket with a cached TF_DIR failed: $(cat "$tmp/sa-resolve.err")" >&2; return 1; }
  [ "$sa_ver" = "$ver184" ] || return 1
  grep -Fq "ignoring ambient impersonation service account from another project (project hugo-test-proj from the cached backend)" "$tmp/sa-resolve.err" \
    || { echo "--tf-dir did not anchor a custom --bucket: $(cat "$tmp/sa-resolve.err")" >&2; return 1; }
  grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com storage buckets describe gs://hugo-test-releases' "$state/gcloud.log" \
    && ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    || { echo "custom --bucket was not read as the --tf-dir project's installer: $(cat "$state/gcloud.log")" >&2; return 1; }
  ! grep -q 'releases_bucket_name' "$state/tf-sa.log" 2>/dev/null \
    || { echo "an explicit --bucket was replaced by TF_DIR's: $(cat "$state/tf-sa.log")" >&2; return 1; }
  #    A cached backend on a custom bucket names no project, so it is not foreign: under
  #    --no-impersonate TF_DIR still yields its releases_bucket_name.
  local custom_dir="$tmp/custom-tf/dev"
  mkdir -p "$custom_dir/.terraform"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"acme-shared-state","prefix":"hugo/dev"}}}' \
    >"$custom_dir/.terraform/terraform.tfstate"
  cat >"$tmp/bin/tf-custom" <<'EOF'
#!/usr/bin/env bash
case " $* " in
  *" output -raw releases_bucket_name "*) printf 'hugo-test-releases' ;;
  *" output -raw project_id "*) printf 'hugo-test-proj' ;;
esac
exit 0
EOF
  chmod +x "$tmp/bin/tf-custom"
  rm -f "$state/gcloud.log"
  [ "$(MOCK_HELM_STATE_DIR="$state" PROJECT=hugo-test-proj GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-custom" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$custom_dir" --no-impersonate --print-version 2>"$tmp/custom-resolve.err")" = "$ver184" ] \
    || { echo "custom-bucket cached backend was treated as foreign: $(cat "$tmp/custom-resolve.err")" >&2; return 1; }
  grep -q 'storage cat gs://hugo-test-releases/' "$state/gcloud.log"

  local probe_dir="$tmp/probe-tf/dev"
  mkdir -p "$probe_dir"
  cat >"$tmp/bin/tf-probe" <<'EOF'
#!/usr/bin/env bash
[[ "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" != *stale-proj-1* ]] || { echo "probe impersonated the ambient SA" >&2; exit 1; }
[[ " $* " == *" output -raw project_id "* ]] && printf 'hugo-test-proj'
[[ " $* " == *" output -raw releases_bucket_name "* ]] && printf 'hugo-test-releases'
exit 0
EOF
  chmod +x "$tmp/bin/tf-probe"
  rm -f "$state/gcloud.log"
  local probe_ver
  probe_ver="$(MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
    GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
    GCLOUD_BIN="$tmp/bin/gcloud" TF_BIN="$tmp/bin/tf-probe" \
    bash scripts/deploy/resolve.sh --rel 184 --env dev --tf-dir "$probe_dir" --print-version \
      2>"$tmp/probe-resolve.err")" || { echo "resolve.sh with a TF_DIR project_id probe failed: $(cat "$tmp/probe-resolve.err")" >&2; return 1; }
  [ "$probe_ver" = "$ver184" ] || { echo "probe resolve printed '${probe_ver}'" >&2; return 1; }
  grep -Fq "ignoring ambient impersonation service account from another project (project hugo-test-proj from $probe_dir Terraform state)" "$tmp/probe-resolve.err" \
    || { echo "TF_DIR project_id did not anchor before the ambient SA: $(cat "$tmp/probe-resolve.err")" >&2; return 1; }
  grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com' "$state/gcloud.log" \
    || { echo "probe resolve did not impersonate hugo-test-proj's installer: $(cat "$state/gcloud.log")" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/gcloud.log" \
    || { echo "probe resolve used the ambient SA: $(cat "$state/gcloud.log")" >&2; return 1; }

  # 4. A release with no deployed revision (failed first install) wedges `helm upgrade
  #    --install`: deploy uninstalls that record first, and a failed first install with
  #    nothing to roll back to is uninstalled so the next deploy is clean.
  cat >"$state/history.json" <<EOF
[
  {"revision": 1, "status": "failed", "description": "version=${ver190}", "app_version": "${ver190}"}
]
EOF
  rm -f "$state/helm.log"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
    bash scripts/deploy/deploy.sh --env dev --rel 184 --local-dir "$mirror" --tf-outputs "$tmp/tf-outputs.json" \
      --api-url "$api_url" --web-url "$api_url" --parity-timeout 10 --parity-interval 1 \
      --smoke-cmd true >"$tmp/deploy-wedged.out" 2>&1 \
    || { echo "deploy over a failed first install failed: $(cat "$tmp/deploy-wedged.out")" >&2; return 1; }
  grep -n '^uninstall hugo -n hugo$\|^upgrade --install ' "$state/helm.log" | head -2 | tr '\n' ' ' \
    | grep -Eq '^[0-9]+:uninstall hugo -n hugo [0-9]+:upgrade --install ' \
    || { echo "wedged release was not uninstalled before upgrade --install: $(cat "$state/helm.log")" >&2; return 1; }

  rm -f "$state/history.json" "$state/helm.log"
  rc=0
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
    bash scripts/deploy/deploy.sh --env dev --rel 190 --local-dir "$mirror" --tf-outputs "$tmp/tf-outputs.json" \
      --api-url "$api_url" --web-url "$api_url" --parity-timeout 10 --parity-interval 1 \
      --smoke-cmd false >"$tmp/deploy-first-fail.out" 2>&1 || rc=$?
  [ "$rc" -ne 0 ] || { echo "failing first install succeeded" >&2; return 1; }
  grep -q '^uninstall hugo -n hugo$' "$state/helm.log" \
    || { echo "failed first install was not uninstalled: $(cat "$state/helm.log")" >&2; return 1; }
  [ ! -e "$state/history.json" ] || { echo "failed first install left a release record" >&2; return 1; }

  #    A pending install/upgrade/rollback is another operation in flight: deploy neither
  #    uninstalls it nor rolls it back, and neither does an upgrade Helm refuses as busy.
  #    A pending-* latest revision stops deploy before `helm upgrade --install` (Bugbot v13).
  local pend_case
  for pend_case in pending-install pending-upgrade pending-rollback busy; do
    if [ "$pend_case" = "busy" ]; then
      printf '%s\n' '[{"revision": 1, "status": "deployed", "description": "version='"$ver184"'", "app_version": "'"$ver184"'"}]' \
        >"$state/history.json"
      touch "$state/upgrade_busy"
    elif [ "$pend_case" = "pending-install" ]; then
      printf '%s\n' '[{"revision": 1, "status": "pending-install", "description": "Initial install underway", "app_version": "'"$ver184"'"}]' \
        >"$state/history.json"
    else
      printf '%s\n' '[{"revision": 1, "status": "deployed", "description": "version='"$ver184"'", "app_version": "'"$ver184"'"},' \
        '{"revision": 2, "status": "'"$pend_case"'", "description": "Preparing upgrade", "app_version": "'"$ver190"'"}]' \
        >"$state/history.json"
    fi
    rm -f "$state/helm.log"
    rc=0
    MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" \
      bash scripts/deploy/deploy.sh --env dev --rel 190 --local-dir "$mirror" --tf-outputs "$tmp/tf-outputs.json" \
        --api-url "$api_url" --web-url "$api_url" --parity-timeout 10 --parity-interval 1 \
        --smoke-cmd true >"$tmp/deploy-${pend_case}.out" 2>&1 || rc=$?
    rm -f "$state/upgrade_busy"
    [ "$rc" -eq 1 ] || { echo "deploy over ${pend_case} exited ${rc}: $(cat "$tmp/deploy-${pend_case}.out")" >&2; return 1; }
    grep -Fq "another Helm operation is in progress on hugo/hugo" "$tmp/deploy-${pend_case}.out"
    ! grep -q '^uninstall \|^rollback ' "$state/helm.log" \
      || { echo "deploy disturbed a ${pend_case} release: $(cat "$state/helm.log")" >&2; return 1; }
    if [ "$pend_case" != "busy" ]; then
      grep -Fq "is ${pend_case}); not upgrading" "$tmp/deploy-${pend_case}.out" \
        || { echo "deploy over ${pend_case} did not stop before the upgrade: $(cat "$tmp/deploy-${pend_case}.out")" >&2; return 1; }
      ! grep -q '^upgrade ' "$state/helm.log" \
        || { echo "deploy ran helm upgrade over a ${pend_case} release: $(cat "$state/helm.log")" >&2; return 1; }
    fi
  done

  #    SMOKE_CMD is the documented alias of DEPLOY_SMOKE_CMD; a deployed revision whose
  #    description mentions a failure is still the previous release.
  printf '%s\n' '[{"revision": 1, "status": "superseded", "description": "version='"$ver180"'", "app_version": "'"$ver180"'"},' \
    '{"revision": 2, "status": "deployed", "description": "Upgrade complete; post-upgrade hook failed to notify", "app_version": "'"$ver184"'"}]' \
    >"$state/history.json"
  printf '#!/usr/bin/env bash\ntouch "%s/smoke-alias-ran"\n' "$state" >"$tmp/bin/smoke-alias.sh"
  chmod +x "$tmp/bin/smoke-alias.sh"
  rm -f "$state/smoke-alias-ran"
  MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm" KUBECTL_BIN="$tmp/bin/kubectl" SMOKE_CMD="$tmp/bin/smoke-alias.sh" \
    bash scripts/deploy/deploy.sh --env dev --rel 190 --local-dir "$mirror" --tf-outputs "$tmp/tf-outputs.json" \
      --api-url "$api_url" --web-url "$api_url" --parity-timeout 10 --parity-interval 1 >"$tmp/deploy-smoke-alias.out" 2>&1 \
    || { echo "deploy with SMOKE_CMD failed: $(cat "$tmp/deploy-smoke-alias.out")" >&2; return 1; }
  [ -e "$state/smoke-alias-ran" ] || { echo "SMOKE_CMD was not run: $(cat "$tmp/deploy-smoke-alias.out")" >&2; return 1; }
  grep -Fq "deploy: previous release snapshot: revision=2 version=${ver184}" "$tmp/deploy-smoke-alias.out" \
    || { echo "a deployed revision was not the previous release: $(grep 'snapshot\|fresh install' "$tmp/deploy-smoke-alias.out")" >&2; return 1; }

  #    An ambient impersonation SA of another project never reaches resolve.sh, helm or kubectl;
  #    one of the target project does, with GOOGLE_ and CLOUDSDK_ aligned.
  cat >"$tmp/bin/helm-env" <<EOF
#!/usr/bin/env bash
printf 'G=%s C=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" >>"$state/helm-env.log"
exec "$tmp/bin/helm" "\$@"
EOF
  chmod +x "$tmp/bin/helm-env"
  printf '%s\n' '[{"revision": 1, "status": "deployed", "description": "version='"$ver184"'", "app_version": "'"$ver184"'"}]' \
    >"$state/history.json"
  local amb_sa want_sa
  for amb_sa in "hugo-installer@stale-proj-1.iam.gserviceaccount.com" "deployer@hugo-test-proj.iam.gserviceaccount.com"; do
    want_sa="hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
    [[ "$amb_sa" == *@hugo-test-proj.* ]] && want_sa="$amb_sa"
    rm -f "$state/helm-env.log"
    MOCK_HELM_STATE_DIR="$state" HELM_BIN="$tmp/bin/helm-env" KUBECTL_BIN="$tmp/bin/kubectl" \
      GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="$amb_sa" CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="$amb_sa" \
      bash scripts/deploy/deploy.sh --env dev --rel 184 --project hugo-test-proj --local-dir "$mirror" \
        --tf-outputs "$tmp/tf-outputs.json" --dry-run >"$tmp/deploy-ambient.out" 2>&1 \
      || { echo "dry-run with ambient ${amb_sa} failed: $(cat "$tmp/deploy-ambient.out")" >&2; return 1; }
    [ "$(sort -u "$state/helm-env.log")" = "G=${want_sa} C=${want_sa}" ] \
      || { echo "ambient ${amb_sa} reached helm as: $(sort -u "$state/helm-env.log")" >&2; return 1; }
  done
  grep -Fq "ignoring ambient impersonation service account from another project" "$tmp/deploy-ambient.out" \
    && { echo "same-project ambient SA was ignored" >&2; return 1; }

  # 5. tf-init: a relative --tf-dir still delegates to `make tf-init` for hugo-installer, and a
  #    custom IMPERSONATE_SA initializes Terraform directly with that SA.
  mkdir -p "$tmp/rel-tf/dev"
  cp "$tmp/tf-envs/dev/backend.hcl" "$tmp/rel-tf/dev/backend.hcl"
  local tf_case
  for tf_case in installer custom; do
    rm -rf "$tmp/rel-tf/dev/.terraform" "$state/terraform.log"
    local case_sa="hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
    [ "$tf_case" = "installer" ] || case_sa="custom-deployer@hugo-test-proj.iam.gserviceaccount.com"
    (cd "$tmp" && MOCK_HELM_STATE_DIR="$state" MOCK_GCLOUD_ACCOUNT="operator@example.test" \
      IMPERSONATE_SA="$case_sa" GCLOUD_BIN="$tmp/bin/gcloud" HELM_BIN="$tmp/bin/helm" TF_BIN="$tmp/bin/terraform" \
      bash "$REPO_ROOT/scripts/deploy/deploy.sh" --env dev --rel 184 --local-dir "$mirror" --project hugo-test-proj \
        --tf-dir rel-tf/dev --api-url "$api_url" --web-url "$api_url" --dry-run) >"$tmp/tf-init-${tf_case}.out" 2>&1 \
      || { echo "dry run with relative --tf-dir (${tf_case}) failed: $(cat "$tmp/tf-init-${tf_case}.out")" >&2; return 1; }
    grep -q "^SA=${case_sa} .*init .*impersonate_service_account=${case_sa}" "$state/terraform.log" \
      || { echo "terraform init (${tf_case}) did not use ${case_sa}: $(cat "$state/terraform.log")" >&2; return 1; }
    [ -e "$tmp/rel-tf/dev/.terraform/terraform.tfstate" ]
  done
}

# ==============================================================================
# AC8: Bugbot v4/v5 regressions — `make cloud-up` readiness step (`cloud_ready.sh`):
#   1. Propagates ENV, HUGO_ENV, HUGO_BASE_URL, HUGO_API_URL, HUGO_OTLP_URL,
#      EDGE_BASE_DOMAIN / EDGE_APP_URL / EDGE_API_URL / EDGE_OTLP_URL (from Terraform
#      edge outputs OR config/env/<env>.yaml), EXPECTED_VERSION (newest deployed Helm
#      revision unless the caller set it), PROJECT and NO_IMPERSONATE=1 with
#      IMPERSONATE_SA / GOOGLE / CLOUDSDK impersonation vars unset and TF_ENVS_DIR
#      pointing at a backend.hcl without impersonate_service_account, across the
#      `make ready`, `scripts/ready.sh` and pre-INF-READY fallback paths, while
#      filtering sensitive Terraform outputs out of EDGE_TF_OUTPUTS_JSON.
#   An explicitly chosen READY_SCRIPT runs even when a `make ready` target exists.
#   2. Pre-INF-READY fallback skips local-Compose-only checks (15-healthshim,
#      20-fakes*, 22-bifrost), skips 10-web/25-otel when superseded by 50-edge
#      (or runs them with cloud URLs when 50-edge is absent), and skips
#      60-vertex unless BIFROST_URL + BIFROST_VK are configured.
#   3. Real `scripts/ready.d/41-otel-cloud.sh` and `scripts/ready.d/50-edge.sh`
#      run cleanly via `cloud_ready.sh --no-impersonate` against a backend.hcl
#      with `impersonate_service_account` without passing ANY
#      `--impersonate-service-account` flag to gcloud or terraform, both from the
#      fallback loop and through a `scripts/ready.sh`-style dispatcher reached by
#      `make ready` and by READY_SCRIPT.
# ==============================================================================
test_AC8_cloud_up_readiness_env_and_fallback_filtering() {
  local tmp
  tmp="$(mktemp -d)"
  trap "rm -rf '$tmp'" EXIT

  local mirror="$tmp/mirror"
  local state="$tmp/state"
  mkdir -p "$mirror" "$state" "$tmp/bin" "$tmp/tf-envs/dev" "$tmp/config/env"

  local hash190="f9e8d7c6b5a4938271605f4e3d2c1b0a98765432"
  local ver190="0.1.0.190.${hash190:0:9}"
  write_release_json "$tmp/release-190.json" 190 "$hash190" "b"
  bash scripts/release/index.sh --file "$tmp/release-190.json" --local-dir "$mirror" >/dev/null

  # Terraform outputs with both edge keys and sensitive secrets to verify filtering.
  cat >"$tmp/tf-outputs.json" <<'EOF'
{
  "project_id": {"value": "hugo-test-proj"},
  "edge_domain": {"value": "dev.hugo.example.com"},
  "edge_hosts": {"value": {"app": "app.dev.hugo.example.com", "api": "api.dev.hugo.example.com", "otlp": "otlp.dev.hugo.example.com"}},
  "edge_certificate_name": {"value": "hugo-dev-edge-cert"},
  "releases_bucket_name": {"value": "hugo-test-releases"},
  "sql_user_password": {"value": "super-secret-db-pw", "sensitive": true},
  "redis_auth_string": {"value": "super-secret-redis-pw", "sensitive": true}
}
EOF

  cat >"$tmp/tf-envs/dev/backend.hcl" <<'EOF'
bucket                      = "hugo-test-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
EOF
  printf 'project_id = "hugo-test-proj"\n' >"$tmp/tf-envs/dev/terraform.tfvars"

  cat >"$tmp/wif-creds.json" <<'EOF'
{
  "type": "external_account",
  "service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/hugo-installer@hugo-test-proj.iam.gserviceaccount.com:generateAccessToken"
}
EOF

  # Helm history: rev 2 is the deployed release; rev 3 failed and must not be expected.
  cat >"$state/helm-history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=0.1.0.184.a1b2c3d4e", "app_version": "0.1.0.184.a1b2c3d4e"},
  {"revision": 2, "status": "deployed", "description": "version=${ver190}", "app_version": "${ver190}"},
  {"revision": 3, "status": "failed", "description": "version=0.1.0.191.0f0f0f0f0", "app_version": "0.1.0.191.0f0f0f0f0"}
]
EOF
  cat >"$tmp/bin/helm" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "\$*" >>"${state}/helm.log"
if [ "\${1:-}" = "history" ]; then
  cat "${state}/helm-history.json"
  exit 0
fi
if [ "\${1:-}" = "get" ] && [ "\${2:-}" = "values" ] && [ -r "${state}/helm-values.json" ]; then
  cat "${state}/helm-values.json"
  exit 0
fi
exit 1
EOF
  chmod +x "$tmp/bin/helm"

  # Mock terraform that rejects impersonation when MOCK_REJECT_SELF_IMP=1.
  cat >"$tmp/bin/terraform" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if [ "\${MOCK_REJECT_SELF_IMP:-0}" = "1" ] && [ -n "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" ]; then
  echo "ERROR: FAILED_PRECONDITION: terraform impersonated \${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT}" >&2
  exit 1
fi
if [[ " \$* " == *" output -json"* ]]; then
  cat "${tmp}/tf-outputs.json"
  exit 0
fi
exit 0
EOF
  chmod +x "$tmp/bin/terraform"

  # --- 1. Path 1 (`make ready`) via cloud_ready.sh with Terraform edge outputs ---
  cat >"$tmp/bin/mock-make" <<EOF
#!/usr/bin/env bash
set -euo pipefail
{
  printf 'ARGS=%s\n' "\$*"
  printf 'ENV=%s\n' "\${ENV:-}"
  printf 'HUGO_ENV=%s\n' "\${HUGO_ENV:-}"
  printf 'HUGO_BASE_URL=%s\n' "\${HUGO_BASE_URL:-}"
  printf 'HUGO_API_URL=%s\n' "\${HUGO_API_URL:-}"
  printf 'HUGO_OTLP_URL=%s\n' "\${HUGO_OTLP_URL:-}"
  printf 'EDGE_BASE_DOMAIN=%s\n' "\${EDGE_BASE_DOMAIN:-}"
  printf 'EDGE_APP_URL=%s\n' "\${EDGE_APP_URL:-}"
  printf 'EDGE_API_URL=%s\n' "\${EDGE_API_URL:-}"
  printf 'EDGE_OTLP_URL=%s\n' "\${EDGE_OTLP_URL:-}"
  printf 'EXPECTED_VERSION=%s\n' "\${EXPECTED_VERSION:-}"
  printf 'PROJECT=%s\n' "\${PROJECT:-}"
  printf 'NO_IMPERSONATE=%s\n' "\${NO_IMPERSONATE:-}"
  printf 'IMPERSONATE_SA_SET=%s\n' "\${IMPERSONATE_SA+set}"
  printf 'IMPERSONATE_SA_VALUE=%s\n' "\${IMPERSONATE_SA:-}"
  printf 'GOOGLE_IMP=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
  printf 'CLOUDSDK_IMP=%s\n' "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}"
  printf 'BACKEND_IMP=%s\n' "\$(grep -c impersonate_service_account "\${TF_ENVS_DIR}/dev/backend.hcl" || true)"
  printf 'HAS_TF_CACHE=%s\n' "\$([ -e "\${TF_ENVS_DIR}/dev/.terraform" ] && echo 1 || echo 0)"
  printf 'CACHED_IMP=%s\n' "\$(grep -c impersonate_service_account "\${TF_ENVS_DIR}/dev/.terraform/terraform.tfstate" 2>/dev/null || true)"
  printf 'BACKEND_BUCKET=%s\n' "\$(grep -c hugo-test-proj-hugo-tfstate "\${TF_ENVS_DIR}/dev/backend.hcl" || true)"
  printf 'TFVARS=%s\n' "\$(cat "\${TF_ENVS_DIR}/dev/terraform.tfvars" 2>/dev/null || true)"
  printf 'TF_ENV_FILES=%s\n' "\$(ls -A "\${TF_ENVS_DIR}/dev" 2>/dev/null | tr '\n' ' ')"
  printf 'EDGE_TF_JSON=%s\n' "\${EDGE_TF_OUTPUTS_JSON:-}"
  printf 'RAW_TF_OUTPUTS=%s|%s\n' "\${TF_OUTPUTS:-}" "\${HUGO_TF_OUTPUT_JSON:-}"
  printf 'MAKE_ENV=%s|%s|%s\n' "\${MAKEFLAGS:-}" "\${MAKEOVERRIDES:-}" "\${MFLAGS:-}"
  printf 'TF_ENVS_DIR=%s\n' "\${TF_ENVS_DIR:-}"
  printf 'BINS=%s|%s\n' "\${TF_BIN:-}" "\${GCLOUD_BIN:-}"
  printf 'PROJECT_VARS=%s|%s|%s|%s\n' "\${GCP_PROJECT_ID:-}" "\${GOOGLE_CLOUD_PROJECT:-}" "\${CLOUDSDK_CORE_PROJECT:-}" "\${PROJECT_ID:-}"
  if [ -n "\${EDGE_TF_OUTPUTS_JSON:-}" ] && [ -r "\${EDGE_TF_OUTPUTS_JSON}" ]; then
    cp "\${EDGE_TF_OUTPUTS_JSON}" "${state}/captured-edge-tf.json"
  fi
} >"${state}/make-ready.env"
EOF
  chmod +x "$tmp/bin/mock-make"

  MOCK_REJECT_SELF_IMP=1 \
  GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  FORCE_MAKE_READY=1 \
  HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/cloud_ready.sh \
      --env dev \
      --project hugo-test-proj \
      --tf-envs-dir "$tmp/tf-envs" \
      --tf-bin "$tmp/bin/terraform" \
      --make-bin "$tmp/bin/mock-make" \
      --no-impersonate

  grep -Fxq 'ENV=dev' "$state/make-ready.env"
  grep -Fxq 'HUGO_ENV=dev' "$state/make-ready.env"
  grep -Fxq 'HUGO_BASE_URL=https://app.dev.hugo.example.com' "$state/make-ready.env"
  grep -Fxq 'HUGO_API_URL=https://api.dev.hugo.example.com' "$state/make-ready.env"
  grep -Fxq 'HUGO_OTLP_URL=https://otlp.dev.hugo.example.com/otlp' "$state/make-ready.env"
  grep -Fxq 'EDGE_BASE_DOMAIN=dev.hugo.example.com' "$state/make-ready.env"
  grep -Fxq 'EDGE_APP_URL=https://app.dev.hugo.example.com' "$state/make-ready.env"
  grep -Fxq 'EDGE_API_URL=https://api.dev.hugo.example.com' "$state/make-ready.env"
  grep -Fxq 'EDGE_OTLP_URL=https://otlp.dev.hugo.example.com' "$state/make-ready.env"
  grep -Fxq "EXPECTED_VERSION=${ver190}" "$state/make-ready.env" \
    || { echo "make ready did not get the deployed Helm version ${ver190}: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fq "EXPECTED_VERSION=${ver190}" <(grep '^ARGS=' "$state/make-ready.env")
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env"
  grep -Fxq 'NO_IMPERSONATE=1' "$state/make-ready.env"
  grep -Fxq 'GOOGLE_IMP=' "$state/make-ready.env"
  grep -Fxq 'CLOUDSDK_IMP=' "$state/make-ready.env"
  grep -Fxq 'IMPERSONATE_SA_SET=' "$state/make-ready.env"
  grep -Fxq 'BACKEND_IMP=0' "$state/make-ready.env"
  grep -Fxq 'BACKEND_BUCKET=1' "$state/make-ready.env"
  grep -Fxq 'TFVARS=project_id = "hugo-test-proj"' "$state/make-ready.env"
  ! grep -Fq 'IMPERSONATE_SA=none' "$state/make-ready.env" \
    || { echo "make ready must not receive IMPERSONATE_SA=none: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep '^ARGS=' "$state/make-ready.env" | grep -Fq ' NO_IMPERSONATE=1 IMPERSONATE_SA= TF_ENVS_DIR='
  # Sensitive Terraform outputs must never be copied into EDGE_TF_OUTPUTS_JSON!
  [ -s "$state/captured-edge-tf.json" ]
  ! grep -Fq 'super-secret-db-pw' "$state/captured-edge-tf.json" \
    || { echo 'negative check matched: grep -Fq '\''super-secret-db-pw'\'' "$state/captured-edge-tf.json"' >&2; return 1; }
  ! grep -Fq 'super-secret-redis-pw' "$state/captured-edge-tf.json" \
    || { echo 'negative check matched: grep -Fq '\''super-secret-redis-pw'\'' "$state/captured-edge-tf.json"' >&2; return 1; }
  grep -Fq 'app.dev.hugo.example.com' "$state/captured-edge-tf.json"

  # --- 2. Path 2 (`scripts/ready.sh`) resolving HUGO_BASE_URL from config/env/dev.yaml ---
  cat >"$tmp/config/env/dev.yaml" <<'EOF'
env: dev
edge:
  domain: dev.cfg.example.com
  hosts:
    api: gateway.dev.cfg.example.com
EOF
  cat >"$tmp/mock-ready.sh" <<EOF
#!/usr/bin/env bash
set -euo pipefail
{
  printf 'ENV=%s\n' "\${ENV:-}"
  printf 'HUGO_ENV=%s\n' "\${HUGO_ENV:-}"
  printf 'HUGO_BASE_URL=%s\n' "\${HUGO_BASE_URL:-}"
  printf 'HUGO_API_URL=%s\n' "\${HUGO_API_URL:-}"
  printf 'HUGO_OTLP_URL=%s\n' "\${HUGO_OTLP_URL:-}"
  printf 'EDGE_BASE_DOMAIN=%s\n' "\${EDGE_BASE_DOMAIN:-}"
  printf 'EDGE_APP_URL=%s\n' "\${EDGE_APP_URL:-}"
  printf 'EDGE_API_URL=%s\n' "\${EDGE_API_URL:-}"
  printf 'EDGE_OTLP_URL=%s\n' "\${EDGE_OTLP_URL:-}"
  printf 'EXPECTED_VERSION=%s\n' "\${EXPECTED_VERSION:-}"
  printf 'NO_IMPERSONATE=%s\n' "\${NO_IMPERSONATE:-}"
  printf 'IMPERSONATE_SA_SET=%s\n' "\${IMPERSONATE_SA+set}"
  printf 'GOOGLE_IMP=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}"
  printf 'CLOUDSDK_IMP=%s\n' "\${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}"
  printf 'BACKEND_IMP=%s\n' "\$(grep -c impersonate_service_account "\${TF_ENVS_DIR}/dev/backend.hcl" || true)"
  printf 'HAS_TF_CACHE=%s\n' "\$([ -e "\${TF_ENVS_DIR}/dev/.terraform" ] && echo 1 || echo 0)"
  printf 'CACHED_IMP=%s\n' "\$(grep -c impersonate_service_account "\${TF_ENVS_DIR}/dev/.terraform/terraform.tfstate" 2>/dev/null || true)"
} >"${state}/ready-sh.env"
EOF
  chmod +x "$tmp/mock-ready.sh"
  cat >"$tmp/bin/must-not-run-make" <<EOF
#!/usr/bin/env bash
echo "make ready ran although READY_SCRIPT was set explicitly" >"${state}/make-ran.marker"
exit 1
EOF
  chmod +x "$tmp/bin/must-not-run-make"

  # FORCE_MAKE_READY=1 simulates INF-READY's make/stack/ready.mk being merged.
  rm -f "$state/make-ran.marker"
  GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE="$tmp/wif-creds.json" \
  IMPERSONATE_SA="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
  FORCE_MAKE_READY=1 \
  READY_SCRIPT="$tmp/mock-ready.sh" \
  EXPECTED_VERSION="0.1.0.7.abcdef012" \
  HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/cloud_ready.sh \
      --env dev \
      --tf-envs-dir "$tmp/tf-envs" \
      --tf-bin "/nonexistent/terraform" \
      --make-bin "$tmp/bin/must-not-run-make" \
      --env-config "$tmp/config/env/dev.yaml"
  [ ! -e "$state/make-ran.marker" ] || { cat "$state/make-ran.marker" >&2; return 1; }

  grep -Fxq 'ENV=dev' "$state/ready-sh.env"
  grep -Fxq 'HUGO_ENV=dev' "$state/ready-sh.env"
  grep -Fxq 'HUGO_BASE_URL=https://app.dev.cfg.example.com' "$state/ready-sh.env"
  grep -Fxq 'HUGO_API_URL=https://gateway.dev.cfg.example.com' "$state/ready-sh.env"
  grep -Fxq 'HUGO_OTLP_URL=https://otlp.dev.cfg.example.com/otlp' "$state/ready-sh.env"
  grep -Fxq 'EDGE_BASE_DOMAIN=dev.cfg.example.com' "$state/ready-sh.env"
  grep -Fxq 'EDGE_APP_URL=https://app.dev.cfg.example.com' "$state/ready-sh.env"
  grep -Fxq 'EDGE_API_URL=https://gateway.dev.cfg.example.com' "$state/ready-sh.env"
  grep -Fxq 'EDGE_OTLP_URL=https://otlp.dev.cfg.example.com' "$state/ready-sh.env"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.7.abcdef012' "$state/ready-sh.env" \
    || { echo "caller's EXPECTED_VERSION was not kept: $(cat "$state/ready-sh.env")" >&2; return 1; }
  grep -Fxq 'NO_IMPERSONATE=1' "$state/ready-sh.env"
  grep -Fxq 'IMPERSONATE_SA_SET=' "$state/ready-sh.env"
  grep -Fxq 'GOOGLE_IMP=' "$state/ready-sh.env"
  grep -Fxq 'CLOUDSDK_IMP=' "$state/ready-sh.env"
  grep -Fxq 'BACKEND_IMP=0' "$state/ready-sh.env"

  # --- 2B. Explicit --project with a backend.hcl SA from another project (impersonating) ---
  mkdir -p "$tmp/tf-envs-stale/dev"
  cat >"$tmp/tf-envs-stale/dev/backend.hcl" <<'EOF'
bucket                      = "stale-proj-1-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@stale-proj-1.iam.gserviceaccount.com"
EOF
  FORCE_MAKE_READY=1 \
  HELM_BIN="$tmp/bin/helm" \
  GCLOUD_BIN="/nonexistent/gcloud" \
    bash scripts/deploy/cloud_ready.sh \
      --env dev \
      --project hugo-test-proj \
      --tf-envs-dir "$tmp/tf-envs-stale" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --make-bin "$tmp/bin/mock-make" 2>"$state/stale-sa.err"
  grep -Fq 'ignoring' "$state/stale-sa.err"
  grep -Fxq 'IMPERSONATE_SA_VALUE=hugo-installer@hugo-test-proj.iam.gserviceaccount.com' "$state/make-ready.env" \
    || { echo "readiness kept the stale project's SA: $(cat "$state/make-ready.env")" >&2; return 1; }
  # backend.hcl names another project's state bucket, so the mirror leaves it out entirely.
  grep -Fxq 'BACKEND_IMP=' "$state/make-ready.env" \
    || { echo "foreign backend.hcl reached readiness: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep '^ARGS=' "$state/make-ready.env" | grep -Fq ' IMPERSONATE_SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com TF_ENVS_DIR='
  ! grep -q 'stale-proj-1' "$state/make-ready.env" \
    || { echo 'negative check matched: grep -q '\''stale-proj-1'\'' "$state/make-ready.env"' >&2; return 1; }

  # --- 2C. After `helm rollback` the deployed revision only says "Rollback to <n>": the
  #         target is followed through history, then each revision's stored values are read,
  #         and every candidate must be a 5-part version.
  cp "$state/helm-history.json" "$state/helm-history.saved.json"
  ready_after_rollback() {
    : >"$state/helm.log"
    FORCE_MAKE_READY=1 HELM_BIN="$tmp/bin/helm" \
      bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$tmp/tf-envs" \
        --tf-outputs "$tmp/tf-outputs.json" --make-bin "$tmp/bin/mock-make" --no-impersonate
  }
  cat >"$state/helm-history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "version=${ver190}", "app_version": "0.1.0"},
  {"revision": 2, "status": "superseded", "description": "version=0.1.0.191.0f0f0f0f0", "app_version": "0.1.0"},
  {"revision": 3, "status": "deployed", "description": "Rollback to 1", "app_version": "0.1.0"}
]
EOF
  rm -f "$state/helm-values.json"
  ready_after_rollback
  grep -Fxq "EXPECTED_VERSION=${ver190}" "$state/make-ready.env" \
    || { echo "rollback target's version not followed through history: $(cat "$state/make-ready.env")" >&2; return 1; }
  ! grep -q '^get values' "$state/helm.log" || { echo "history already named the version" >&2; return 1; }

  cat >"$state/helm-history.json" <<EOF
[
  {"revision": 1, "status": "superseded", "description": "Install complete", "app_version": "0.1.0"},
  {"revision": 2, "status": "superseded", "description": "version=0.1.0.191.0f0f0f0f0", "app_version": "0.1.0"},
  {"revision": 3, "status": "deployed", "description": "Rollback to 1", "app_version": "0.1.0"}
]
EOF
  printf '{"global": {"releaseVersion": "latest"}, "releaseVersion": "%s"}\n' "$ver190" >"$state/helm-values.json"
  ready_after_rollback
  grep -Fxq "EXPECTED_VERSION=${ver190}" "$state/make-ready.env" \
    || { echo "rolled-back release version not read from Helm values: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fq 'get values hugo -n hugo --revision 3 -o json' "$state/helm.log"
  ! grep -Fq 'EXPECTED_VERSION=latest' "$state/make-ready.env" || return 1
  mv "$state/helm-history.saved.json" "$state/helm-history.json"
  rm -f "$state/helm-values.json"

  # --- 2D. Cached Terraform backend: readiness and cloud_ready.sh's own `terraform output`
  #         never reuse a cached installer SA under --no-impersonate, nor another project's
  #         cached bucket or outputs; `make ready` runs with -C <repo> from any directory.
  mkdir -p "$tmp/tf-envs-cache/dev/.terraform/providers"
  cp "$tmp/tf-envs/dev/backend.hcl" "$tmp/tf-envs-cache/dev/backend.hcl"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev","impersonate_service_account":"hugo-installer@hugo-test-proj.iam.gserviceaccount.com"}}}' \
    >"$tmp/tf-envs-cache/dev/.terraform/terraform.tfstate"
  cat >"$tmp/bin/tf-ready" <<EOF
#!/usr/bin/env bash
chdir=""
for a in "\$@"; do [[ "\$a" == -chdir=* ]] && chdir="\${a#-chdir=}"; done
printf 'SA=%s CHDIR=%s CACHE=%s ARGS=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$chdir" \
  "\$(cat "\$chdir/.terraform/terraform.tfstate" 2>/dev/null)" "\$*" >>"${state}/tf-ready.log"
[[ " \$* " == *" output -json"* ]] && cat "$tmp/tf-outputs.json"
exit 0
EOF
  chmod +x "$tmp/bin/tf-ready"
  rm -f "$state/tf-ready.log"
  (
    cd "$tmp"
    FORCE_MAKE_READY=1 HELM_BIN="$tmp/bin/helm" \
      bash "${REPO_ROOT}/scripts/deploy/cloud_ready.sh" --env dev --project hugo-test-proj \
        --tf-envs-dir "$tmp/tf-envs-cache" --tf-bin "$tmp/bin/tf-ready" \
        --make-bin "$tmp/bin/mock-make" --no-impersonate
  )
  grep '^ARGS=' "$state/make-ready.env" | grep -Fq "ARGS=--no-print-directory -C ${REPO_ROOT} ready ENV=dev " \
    || { echo "make ready was not run with -C <repo>: $(grep '^ARGS=' "$state/make-ready.env")" >&2; return 1; }
  grep -q '^SA= CHDIR=.*/tf-envs/dev CACHE=.*ARGS=-chdir=.* output -json$' "$state/tf-ready.log" \
    || { echo "cloud_ready.sh terraform output did not use the sanitized mirror: $(cat "$state/tf-ready.log")" >&2; return 1; }
  ! grep -q "CHDIR=$tmp/tf-envs-cache/dev " "$state/tf-ready.log" \
    || { echo 'negative check matched: grep -q "CHDIR=$tmp/tf-envs-cache/dev " "$state/tf-ready.log"' >&2; return 1; }
  ! grep -q 'impersonate_service_account' "$state/tf-ready.log" \
    || { echo 'negative check matched: grep -q '\''impersonate_service_account'\'' "$state/tf-ready.log"' >&2; return 1; }
  grep -q 'hugo-test-proj-hugo-tfstate' "$state/tf-ready.log"
  grep -Fxq 'HAS_TF_CACHE=1' "$state/make-ready.env"
  grep -Fxq 'CACHED_IMP=0' "$state/make-ready.env"
  grep -Fxq 'HUGO_BASE_URL=https://app.dev.hugo.example.com' "$state/make-ready.env"
  grep -q 'impersonate_service_account' "$tmp/tf-envs-cache/dev/.terraform/terraform.tfstate"

  # Explicit --project for another project: the cached bucket is someone else's state, so it
  # is neither read nor handed to readiness.
  rm -f "$state/tf-ready.log"
  FORCE_MAKE_READY=1 HELM_BIN="$tmp/bin/helm" GCLOUD_BIN="/nonexistent/gcloud" \
    bash scripts/deploy/cloud_ready.sh --env dev --project other-proj-123 \
      --tf-envs-dir "$tmp/tf-envs-cache" --tf-bin "$tmp/bin/tf-ready" \
      --make-bin "$tmp/bin/mock-make" 2>"$state/stale-cache.err"
  grep -Fq "cached backend bucket hugo-test-proj-hugo-tfstate is not other-proj-123-hugo-tfstate" "$state/stale-cache.err"
  [ ! -e "$state/tf-ready.log" ] || { echo "stale cached backend was read: $(cat "$state/tf-ready.log")" >&2; return 1; }
  grep -Fxq 'HAS_TF_CACHE=0' "$state/make-ready.env"
  grep -Fxq 'IMPERSONATE_SA_VALUE=hugo-installer@other-proj-123.iam.gserviceaccount.com' "$state/make-ready.env"
  grep -Fxq 'PROJECT=other-proj-123' "$state/make-ready.env"

  # Terraform outputs naming another project are dropped, not used for readiness URLs.
  python3 - "$tmp/tf-outputs.json" "$tmp/tf-outputs-other.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["project_id"] = {"sensitive": False, "type": "string", "value": "other-proj-123"}
doc["edge_hosts"] = {"sensitive": False, "type": "map", "value": {"app": "app.other.example.test", "api": "api.other.example.test", "otlp": "otlp.other.example.test"}}
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  #    Once the outputs are dropped the env dir's own `terraform output` is asked: tf-none is a
  #    terraform with no state, so neither the host's terraform nor its credentials are touched.
  printf '#!/usr/bin/env bash\nexit 1\n' >"$tmp/bin/tf-none"
  chmod +x "$tmp/bin/tf-none"
  FORCE_MAKE_READY=1 HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj \
      --tf-envs-dir "$tmp/tf-envs" --tf-outputs "$tmp/tf-outputs-other.json" --tf-bin "$tmp/bin/tf-none" \
      --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/other-outputs.err"
  grep -Fq 'ignoring Terraform outputs for project other-proj-123; target project is hugo-test-proj' "$state/other-outputs.err"
  ! grep -q 'other.example.test' "$state/make-ready.env" \
    || { echo "readiness used another project's Terraform outputs: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env"
  grep -Fxq 'EDGE_TF_JSON=' "$state/make-ready.env" \
    || { echo "rejected --tf-outputs reached readiness: $(grep EDGE_TF_JSON "$state/make-ready.env")" >&2; return 1; }
  # The same file through the caller's EDGE_TF_OUTPUTS_JSON is dropped too, not passed through.
  EDGE_TF_OUTPUTS_JSON="$tmp/tf-outputs-other.json" FORCE_MAKE_READY=1 HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj \
      --tf-envs-dir "$tmp/tf-envs" --tf-bin "$tmp/bin/tf-none" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/other-edge.err"
  grep -Fq 'ignoring Terraform outputs for project other-proj-123' "$state/other-edge.err"
  grep -Fxq 'EDGE_TF_JSON=' "$state/make-ready.env" \
    || { echo "caller's rejected EDGE_TF_OUTPUTS_JSON reached readiness: $(grep EDGE_TF_JSON "$state/make-ready.env")" >&2; return 1; }

  # IMPERSONATE_SA=off (any case, any spacing) disables impersonation like impersonation.sh.
  IMPERSONATE_SA=" Off " FORCE_MAKE_READY=1 HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj \
      --tf-envs-dir "$tmp/tf-envs" --tf-outputs "$tmp/tf-outputs.json" --make-bin "$tmp/bin/mock-make" 2>/dev/null
  grep -Fxq 'NO_IMPERSONATE=1' "$state/make-ready.env" \
    || { echo "IMPERSONATE_SA=Off did not disable impersonation: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'IMPERSONATE_SA_VALUE=' "$state/make-ready.env"

  # REL -> EXPECTED_VERSION: resolve.sh sees only outputs this script accepted, read through
  # the sanitized mirror (no cached SA under --no-impersonate); their custom releases bucket
  # (project_id = PROJECT) is trusted even though PROJECT is explicit.
  local rel_mirror="$tmp/rel-mirror"
  mkdir -p "$rel_mirror"
  write_release_json "$tmp/release-ready-184.json" 184 "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678" "a"
  bash scripts/release/index.sh --file "$tmp/release-ready-184.json" --local-dir "$rel_mirror" >/dev/null
  create_mock_gcloud_releases "$tmp/bin/gcloud-rel" "$rel_mirror" "hugo-test-releases" "$state/gcloud-rel.log"
  rm -f "$state/tf-ready.log" "$state/gcloud-rel.log"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --rel 184 \
      --tf-envs-dir "$tmp/tf-envs-cache" --tf-bin "$tmp/bin/tf-ready" --gcloud-bin "$tmp/bin/gcloud-rel" \
      --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/rel-ready.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" \
    || { echo "REL 184 not resolved for readiness: $(cat "$state/rel-ready.err")" >&2; return 1; }
  grep -q 'storage cat gs://hugo-test-releases/releases/by-build/184' "$state/gcloud-rel.log" \
    || { echo "resolve.sh ignored the accepted custom releases bucket: $(cat "$state/gcloud-rel.log")" >&2; return 1; }
  grep -q '^SA= CHDIR=.*/tf-envs/dev CACHE=.*ARGS=-chdir=.*/tf-envs/dev output -json$' "$state/tf-ready.log" \
    || { echo "cloud_ready.sh did not read outputs through the sanitized mirror: $(cat "$state/tf-ready.log")" >&2; return 1; }
  ! grep -q "CHDIR=$tmp/tf-envs-cache/dev " "$state/tf-ready.log" || return 1
  ! grep -q 'impersonate' "$state/tf-ready.log" "$state/gcloud-rel.log" || return 1
  create_mock_gcloud_releases "$tmp/bin/gcloud-rel" "$rel_mirror" "hugo-test-proj-dev-hugo-releases" "$state/gcloud-rel.log"
  python3 - "$tmp/tf-outputs.json" "$tmp/tf-outputs-rel.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["project_id"] = {"sensitive": False, "type": "string", "value": "hugo-test-proj"}
doc["releases_bucket_name"] = {"sensitive": False, "type": "string", "value": "hugo-test-proj-dev-hugo-releases"}
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  rm -f "$state/tf-ready.log"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --rel 184 \
      --tf-envs-dir "$tmp/tf-envs-cache" --tf-bin "$tmp/bin/tf-ready" --gcloud-bin "$tmp/bin/gcloud-rel" \
      --tf-outputs "$tmp/tf-outputs-rel.json" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/rel-ready.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" \
    || { echo "REL 184 not resolved from accepted outputs: $(cat "$state/rel-ready.err")" >&2; return 1; }
  [ ! -e "$state/tf-ready.log" ] || { echo "resolve.sh ignored the accepted releases_bucket_name: $(cat "$state/tf-ready.log")" >&2; return 1; }

  # A caller's TF_OUTPUTS that was rejected (another project) never reaches resolve.sh either.
  python3 - "$tmp/tf-outputs.json" "$tmp/tf-outputs-foreign-rel.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc["project_id"] = {"sensitive": False, "type": "string", "value": "other-proj-123"}
doc["releases_bucket_name"] = {"sensitive": False, "type": "string", "value": "other-proj-123-dev-hugo-releases"}
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  create_mock_gcloud_releases "$tmp/bin/gcloud-rel" "$rel_mirror" "hugo-test-releases" "$state/gcloud-rel.log"
  rm -f "$state/gcloud-rel.log"
  TF_OUTPUTS="$tmp/tf-outputs-foreign-rel.json" FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --rel 184 \
      --tf-envs-dir "$tmp/tf-envs-cache" --tf-bin "$tmp/bin/tf-ready" --gcloud-bin "$tmp/bin/gcloud-rel" \
      --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/rel-foreign.err"
  grep -Fq 'ignoring Terraform outputs for project other-proj-123' "$state/rel-foreign.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" \
    || { echo "REL 184 not resolved beside a rejected TF_OUTPUTS: $(cat "$state/rel-foreign.err")" >&2; return 1; }
  grep -Fq 'gs://hugo-test-releases' "$state/gcloud-rel.log"
  ! grep -q 'other-proj-123' "$state/gcloud-rel.log" \
    || { echo "resolve.sh read the rejected TF_OUTPUTS: $(cat "$state/gcloud-rel.log")" >&2; return 1; }

  # --- 2D2. tfvars alone name the project before the identity is decided: cloud_ready.sh's
  #          own `terraform output` impersonates that project's installer, and resolve.sh
  #          (reading the same tfvars) resolves REL to EXPECTED_VERSION.
  local tfvars_only="$tmp/tf-envs-tfvars-only"
  mkdir -p "$tfvars_only/dev"
  printf 'project_id = "hugo-test-proj" # dev\n' >"$tfvars_only/dev/terraform.tfvars"
  python3 - "$tmp/tf-outputs.json" "$tmp/tf-outputs-noproj.json" <<'PY2'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc.pop("project_id", None)
doc.pop("releases_bucket_name", None)
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY2
  cat >"$tmp/bin/tf-tfvars" <<EOF
#!/usr/bin/env bash
printf 'SA=%s ARGS=%s\n' "\${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT:-}" "\$*" >>"${state}/tf-tfvars.log"
[[ " \$* " == *" output -json"* ]] && cat "$tmp/tf-outputs-noproj.json"
exit 0
EOF
  chmod +x "$tmp/bin/tf-tfvars"
  create_mock_gcloud_releases "$tmp/bin/gcloud-rel" "$rel_mirror" "hugo-test-proj-dev-hugo-releases" "$state/gcloud-rel.log"
  rm -f "$state/tf-tfvars.log" "$state/gcloud-rel.log"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --rel 184 --tf-envs-dir "$tfvars_only" \
      --tf-bin "$tmp/bin/tf-tfvars" --gcloud-bin "$tmp/bin/gcloud-rel" --make-bin "$tmp/bin/mock-make" 2>"$state/tfvars-rel.err"
  grep -Fxq "SA=hugo-installer@hugo-test-proj.iam.gserviceaccount.com ARGS=-chdir=${tfvars_only}/dev output -json" "$state/tf-tfvars.log" \
    || { echo "tfvars project was adopted after terraform output: $(cat "$state/tf-tfvars.log")" >&2; return 1; }
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" \
    || { echo "REL 184 not resolved for a tfvars-only project: $(cat "$state/tfvars-rel.err") $(cat "$state/gcloud-rel.log" 2>/dev/null)" >&2; return 1; }
  grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com storage buckets describe gs://hugo-test-proj-dev-hugo-releases' "$state/gcloud-rel.log"
  #          A RELEASE_BUCKET of another project than PROJECT is dropped, as make deploy drops
  #          it, and REL resolves from the project's own bucket.
  rm -f "$state/tf-tfvars.log" "$state/gcloud-rel.log" "$state/make-ready.env"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    PROJECT=hugo-test-proj RELEASE_BUCKET=stale-proj-1-dev-hugo-releases FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --rel 184 --tf-envs-dir "$tfvars_only" \
      --tf-bin "$tmp/bin/tf-tfvars" --gcloud-bin "$tmp/bin/gcloud-rel" --make-bin "$tmp/bin/mock-make" 2>"$state/rb-amb.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" && ! grep -q 'stale-proj-1' "$state/gcloud-rel.log" \
    || { echo "a foreign ambient RELEASE_BUCKET broke readiness: $(cat "$state/rb-amb.err" "$state/gcloud-rel.log" 2>/dev/null)" >&2; return 1; }
  grep -Fq 'note: ignoring RELEASE_BUCKET gs://stale-proj-1-dev-hugo-releases: not a releases bucket of target project hugo-test-proj' "$state/rb-amb.err"
  #          v16: --release-bucket (make cloud-up RELEASE_BUCKET=... on the command line) is the
  #          artifact source whatever its project, read as the target project's installer.
  local rb_build_mirror="$tmp/rb-build-mirror"
  mkdir -p "$rb_build_mirror"
  cp -R "$rel_mirror/." "$rb_build_mirror/"
  create_mock_gcloud_releases "$tmp/bin/gcloud-rel-build" "$rb_build_mirror" "build-proj-1-dev-hugo-releases" "$state/gcloud-rel-build.log"
  rm -f "$state/make-ready.env" "$state/gcloud-rel-build.log"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    PROJECT=hugo-test-proj RELEASE_BUCKET=stale-proj-1-dev-hugo-releases FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --rel 184 --tf-envs-dir "$tfvars_only" --release-bucket build-proj-1-dev-hugo-releases \
      --tf-bin "$tmp/bin/tf-tfvars" --gcloud-bin "$tmp/bin/gcloud-rel-build" --make-bin "$tmp/bin/mock-make" 2>"$state/rb-cli.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" \
    && grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com storage buckets describe gs://build-proj-1-dev-hugo-releases' "$state/gcloud-rel-build.log" \
    && ! grep -q 'ignoring RELEASE_BUCKET' "$state/rb-cli.err" && grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" \
    || { echo "--release-bucket of the build project was not used for PROJECT: $(cat "$state/rb-cli.err" "$state/gcloud-rel-build.log" 2>/dev/null)" >&2; return 1; }
  grep -Fq 'if [ "$(origin RELEASE_BUCKET)" = "command line" ] && [ -n "$${RELEASE_BUCKET:-}" ]; then ready_args+=(--release-bucket "$${RELEASE_BUCKET}"); fi' make/cloud/deploy.mk \
    || { echo "cloud-up does not hand a command-line RELEASE_BUCKET to cloud_ready.sh as --release-bucket" >&2; return 1; }
  #          v16: `make ready` runs with -C the repo root, so a relative --tf-envs-dir and a
  #          relative --tf-bin / --gcloud-bin path reach it resolved against the caller's cwd.
  rm -f "$state/make-ready.env"
  (cd "$tmp" && env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    PROJECT=hugo-test-proj FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash "${REPO_ROOT}/scripts/deploy/cloud_ready.sh" --env dev --tf-envs-dir "${tfvars_only#"$tmp"/}" \
      --tf-bin bin/tf-tfvars --gcloud-bin bin/gcloud-rel --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/rel-paths.err")
  grep '^ARGS=' "$state/make-ready.env" | grep -Fq " TF_BIN=$tmp/bin/tf-tfvars GCLOUD_BIN=$tmp/bin/gcloud-rel" \
    && ! grep '^ARGS=' "$state/make-ready.env" | grep -q ' TF_ENVS_DIR=[^/]' \
    || { echo "relative paths reached make -C the repo root unresolved: $(grep '^ARGS=' "$state/make-ready.env") $(cat "$state/rel-paths.err")" >&2; return 1; }

  #          v17: the env dir's backend names the target before any RELEASE_BUCKET: a
  #          cross-project --release-bucket (the build project's, no --project or --tf-outputs)
  #          is only the artifact source, read as the target's installer, and never makes the
  #          env's own backend foreign; an ambient one of another project is dropped.
  local rb_envs="$tmp/tf-envs-release-bucket"
  mkdir -p "$rb_envs/dev"
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\nimpersonate_service_account = "hugo-installer@hugo-test-proj.iam.gserviceaccount.com"\n' \
    >"$rb_envs/dev/backend.hcl"
  rm -f "$state/gcloud-rel-build.log" "$state/make-ready.env"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA -u PROJECT \
    FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --rel 184 --tf-envs-dir "$rb_envs" --release-bucket build-proj-1-dev-hugo-releases \
      --tf-bin /nonexistent/terraform --gcloud-bin "$tmp/bin/gcloud-rel-build" --make-bin "$tmp/bin/mock-make" 2>"$state/rb-rel.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" \
    && grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com storage buckets describe gs://build-proj-1-dev-hugo-releases' "$state/gcloud-rel-build.log" \
    && ! grep -q 'build-proj-1\.iam' "$state/gcloud-rel-build.log" \
    || { echo "cross-project --release-bucket was not read as the target's installer: $(cat "$state/rb-rel.err" "$state/gcloud-rel-build.log" 2>/dev/null)" >&2; return 1; }
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" \
    && grep -Fxq 'IMPERSONATE_SA_VALUE=hugo-installer@hugo-test-proj.iam.gserviceaccount.com' "$state/make-ready.env" \
    && ! grep -q 'ignoring' "$state/rb-rel.err" \
    || { echo "cross-project --release-bucket moved the target or made its backend foreign: $(cat "$state/rb-rel.err"; grep 'PROJECT\|IMPERSONATE' "$state/make-ready.env")" >&2; return 1; }
  rm -f "$state/gcloud-rel-build.log" "$state/make-ready.env"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA -u PROJECT \
    RELEASE_BUCKET=build-proj-1-dev-hugo-releases FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --rel 184 --tf-envs-dir "$rb_envs" \
      --tf-bin /nonexistent/terraform --gcloud-bin "$tmp/bin/gcloud-rel-build" --make-bin "$tmp/bin/mock-make" 2>"$state/rb-rel.err"
  grep -Fxq 'note: ignoring RELEASE_BUCKET gs://build-proj-1-dev-hugo-releases: not a releases bucket of target project hugo-test-proj' "$state/rb-rel.err" \
    && ! grep -q 'build-proj-1' "$state/gcloud-rel-build.log" 2>/dev/null && grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" \
    || { echo "an ambient bucket of another project outranked the env's backend: $(cat "$state/rb-rel.err"; grep PROJECT "$state/make-ready.env")" >&2; return 1; }
  #          v18: the bucket is judged against the final target, after `terraform output`
  #          overrules a stale tfvars project_id: the env's own ambient bucket is kept, the
  #          stale tfvars project's is dropped, and a cross-project --release-bucket never
  #          becomes the anchor that would discard the env's own outputs.
  local st_envs="$tmp/tf-envs-stale-tfvars" ob_envs="$tmp/tf-envs-outputs-only" st_bucket
  mkdir -p "$st_envs/dev" "$ob_envs/dev"
  printf 'project_id = "stale-proj-1"\n' >"$st_envs/dev/terraform.tfvars"
  : >"$ob_envs/dev/main.tf"
  cat >"$tmp/bin/tf-out-proj" <<'TFEOF'
#!/usr/bin/env bash
[[ " $* " == *" output -json"* ]] && printf '%s\n' '{"project_id":{"value":"hugo-test-proj"}}'
exit 0
TFEOF
  chmod +x "$tmp/bin/tf-out-proj"
  for st_bucket in hugo-test-proj-dev-hugo-releases stale-proj-1-dev-hugo-releases; do
    rm -f "$state/make-ready.env"
    env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA -u PROJECT \
      RELEASE_BUCKET="$st_bucket" FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
      bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$st_envs" --tf-bin "$tmp/bin/tf-out-proj" \
        --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/st-rb.err"
    grep -Fq "note: ignoring ${st_envs}/dev tfvars: project_id stale-proj-1 is not hugo-test-proj" "$state/st-rb.err" \
      && grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" \
      || { echo "terraform output did not overrule stale tfvars (${st_bucket}): $(cat "$state/st-rb.err")" >&2; return 1; }
    if [ "$st_bucket" = "hugo-test-proj-dev-hugo-releases" ]; then
      ! grep -q 'ignoring RELEASE_BUCKET' "$state/st-rb.err" \
        || { echo "the target's own ambient bucket was dropped for a stale tfvars project: $(cat "$state/st-rb.err")" >&2; return 1; }
    else
      grep -Fxq 'note: ignoring RELEASE_BUCKET gs://stale-proj-1-dev-hugo-releases: not a releases bucket of target project hugo-test-proj' "$state/st-rb.err" \
        || { echo "the stale tfvars project's ambient bucket was kept: $(cat "$state/st-rb.err")" >&2; return 1; }
    fi
  done
  rm -f "$state/make-ready.env"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA -u PROJECT \
    FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$ob_envs" --tf-bin "$tmp/bin/tf-out-proj" \
      --release-bucket build-proj-1-dev-hugo-releases --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/ob-rb.err"
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" && ! grep -q 'ignoring' "$state/ob-rb.err" \
    || { echo "a cross-project --release-bucket discarded the env's own terraform output: $(cat "$state/ob-rb.err")" >&2; return 1; }
  #          A custom RELEASE_BUCKET names no project: it is read as the target's installer, and
  #          a backend.hcl SA of another project is never handed to resolve.sh beside it.
  create_mock_gcloud_releases "$tmp/bin/gcloud-rel" "$rel_mirror" "hugo-test-releases" "$state/gcloud-rel.log"
  rm -f "$state/gcloud-rel.log"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    RELEASE_BUCKET=gs://hugo-test-releases FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --rel 184 --tf-envs-dir "$rb_envs" \
      --tf-bin /nonexistent/terraform --gcloud-bin "$tmp/bin/gcloud-rel" --make-bin "$tmp/bin/mock-make" 2>"$state/rb-rel.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" \
    || { echo "REL 184 not resolved from a custom RELEASE_BUCKET: $(cat "$state/rb-rel.err") $(cat "$state/gcloud-rel.log" 2>/dev/null)" >&2; return 1; }
  grep -Fq -- '--impersonate-service-account=hugo-installer@hugo-test-proj.iam.gserviceaccount.com storage buckets describe gs://hugo-test-releases' "$state/gcloud-rel.log" \
    || { echo "a custom --bucket was not read as the target's installer: $(cat "$state/gcloud-rel.log")" >&2; return 1; }
  printf 'bucket = "acme-shared-state"\nprefix = "hugo/dev"\nimpersonate_service_account = "hugo-installer@other-proj-123.iam.gserviceaccount.com"\n' \
    >"$rb_envs/dev/backend.hcl"
  rm -f "$state/gcloud-rel.log"
  env -u GOOGLE_IMPERSONATE_SERVICE_ACCOUNT -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u IMPERSONATE_SA \
    PROJECT=hugo-test-proj RELEASE_BUCKET=gs://hugo-test-releases FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --rel 184 --tf-envs-dir "$rb_envs" \
      --tf-bin /nonexistent/terraform --gcloud-bin "$tmp/bin/gcloud-rel" --make-bin "$tmp/bin/mock-make" 2>"$state/rb-rel.err"
  grep -Fxq 'EXPECTED_VERSION=0.1.0.184.a1b2c3d4e' "$state/make-ready.env" && ! grep -q 'other-proj-123' "$state/gcloud-rel.log" \
    || { echo "a foreign backend.hcl SA was passed beside a custom --bucket: $(cat "$state/rb-rel.err" "$state/gcloud-rel.log")" >&2; return 1; }

  # --- 2E. With no PROJECT and no backend.hcl, the cached backend names the project and
  #         installer SA before impersonation is decided; ambient GOOGLE_/CLOUDSDK_
  #         impersonation variables never outrank that decision on any readiness path.
  local cache_only="$tmp/tf-envs-cacheonly"
  local installer_sa="hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
  mkdir -p "$cache_only/dev/.terraform"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev"}}}' \
    >"$cache_only/dev/.terraform/terraform.tfstate"
  rm -f "$state/tf-ready.log"
  GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
  CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="none" \
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$cache_only" --tf-bin "$tmp/bin/tf-ready" \
      --make-bin "$tmp/bin/mock-make" 2>"$state/cache-only.err"
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" \
    || { echo "cached backend did not name the project: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq "IMPERSONATE_SA_VALUE=${installer_sa}" "$state/make-ready.env" \
    || { echo "cached backend did not yield the installer SA: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq "GOOGLE_IMP=${installer_sa}" "$state/make-ready.env" \
    || { echo "ambient GOOGLE_IMPERSONATE_SERVICE_ACCOUNT outranked the installer SA: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq "CLOUDSDK_IMP=${installer_sa}" "$state/make-ready.env"
  grep '^ARGS=' "$state/make-ready.env" | grep -Fq " IMPERSONATE_SA=${installer_sa}"
  grep -q "^SA=${installer_sa} CHDIR=${cache_only}/dev " "$state/tf-ready.log" \
    || { echo "terraform output did not impersonate the cached project's installer: $(cat "$state/tf-ready.log")" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/make-ready.env" "$state/tf-ready.log" || return 1

  # The same cached backend under WIF already acting as that installer: no impersonation.
  rm -f "$state/tf-ready.log"
  GCP_SERVICE_ACCOUNT="$installer_sa" \
  GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@stale-proj-1.iam.gserviceaccount.com" \
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$cache_only" --tf-bin "$tmp/bin/tf-ready" \
      --make-bin "$tmp/bin/mock-make" 2>"$state/cache-only-wif.err"
  grep -Fxq 'NO_IMPERSONATE=1' "$state/make-ready.env" \
    || { echo "WIF self-impersonation not detected from the cached backend: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'GOOGLE_IMP=' "$state/make-ready.env"
  grep -Fxq 'CLOUDSDK_IMP=' "$state/make-ready.env"
  grep -Fxq 'IMPERSONATE_SA_VALUE=' "$state/make-ready.env"
  grep -q '^SA= CHDIR=' "$state/tf-ready.log"

  # --- 2F. Local state of another project never reaches the checks: with an explicit
  #         --project, backend.hcl, cached backend, local terraform.tfstate and tfvars of
  #         another project are left out of the clean env dir copy readiness gets.
  local foreign_envs="$tmp/tf-envs-foreign"
  mkdir -p "$foreign_envs/dev/.terraform"
  cat >"$foreign_envs/dev/backend.hcl" <<'EOF'
bucket                      = "other-proj-123-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@other-proj-123.iam.gserviceaccount.com"
EOF
  printf 'project_id = "other-proj-123"\n' >"$foreign_envs/dev/terraform.tfvars"
  printf '%s\n' '{"outputs":{"project_id":{"value":"other-proj-123"}}}' >"$foreign_envs/dev/terraform.tfstate"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"other-proj-123-hugo-tfstate","prefix":"hugo/dev"}}}' \
    >"$foreign_envs/dev/.terraform/terraform.tfstate"
  : >"$foreign_envs/dev/main.tf"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$foreign_envs" \
      --tf-outputs "$tmp/tf-outputs.json" --make-bin "$tmp/bin/mock-make" 2>"$state/foreign-env.err"
  grep -Fxq 'TF_ENV_FILES=main.tf ' "$state/make-ready.env" \
    || { echo "foreign state reached readiness: $(grep TF_ENV_FILES "$state/make-ready.env")" >&2; return 1; }
  grep '^ARGS=' "$state/make-ready.env" | grep -Fq " IMPERSONATE_SA=${installer_sa} TF_ENVS_DIR="
  ! grep -q "TF_ENVS_DIR=${foreign_envs}" "$state/make-ready.env" || return 1
  ! grep -q 'other-proj-123' "$state/make-ready.env" \
    || { echo "readiness saw another project: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fq "bucket other-proj-123-hugo-tfstate is not hugo-test-proj-hugo-tfstate" "$state/foreign-env.err"

  # --- 2G. Without PROJECT, a valid --tf-outputs project_id is the anchor: another project's
  #         backend.hcl (bucket first, even with a matching SA), cached backend, local state
  #         and tfvars are all left out, and the raw TF_OUTPUTS / HUGO_TF_OUTPUT_JSON never
  #         reach readiness beside the sanitized EDGE_TF_OUTPUTS_JSON.
  local anchor_envs="$tmp/tf-envs-anchor"
  mkdir -p "$anchor_envs/dev/.terraform"
  cat >"$anchor_envs/dev/backend.hcl" <<'EOF'
bucket                      = "other-proj-123-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
EOF
  printf 'project_id = "other-proj-123"\n' >"$anchor_envs/dev/terraform.tfvars"
  printf '%s\n' '{"outputs":{"project_id":{"value":"other-proj-123"}}}' >"$anchor_envs/dev/terraform.tfstate"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"other-proj-123-hugo-tfstate","prefix":"hugo/dev"}}}' \
    >"$anchor_envs/dev/.terraform/terraform.tfstate"
  : >"$anchor_envs/dev/main.tf"
  rm -f "$state/tf-ready.log"
  TF_OUTPUTS="$tmp/tf-outputs.json" HUGO_TF_OUTPUT_JSON="$tmp/tf-outputs.json" \
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$anchor_envs" --tf-bin "$tmp/bin/tf-ready" \
      --make-bin "$tmp/bin/mock-make" 2>"$state/anchor-env.err"
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" \
    || { echo "--tf-outputs project_id did not outrank a foreign backend.hcl: $(cat "$state/make-ready.env" "$state/anchor-env.err")" >&2; return 1; }
  grep -Fxq "IMPERSONATE_SA_VALUE=${installer_sa}" "$state/make-ready.env"
  grep -Fxq 'TF_ENV_FILES=main.tf ' "$state/make-ready.env" \
    || { echo "foreign state reached readiness without PROJECT: $(grep TF_ENV_FILES "$state/make-ready.env")" >&2; return 1; }
  ! grep -q 'other-proj-123' "$state/make-ready.env" \
    || { echo "readiness saw another project without PROJECT: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fq "bucket other-proj-123-hugo-tfstate is not hugo-test-proj-hugo-tfstate" "$state/anchor-env.err"
  grep -Fq "project_id other-proj-123 is not hugo-test-proj" "$state/anchor-env.err"
  [ ! -e "$state/tf-ready.log" ] \
    || { echo "cloud_ready.sh read another project's cached state: $(cat "$state/tf-ready.log")" >&2; return 1; }
  grep -Eq '^EDGE_TF_JSON=.+' "$state/make-ready.env" \
    || { echo "sanitized EDGE_TF_OUTPUTS_JSON missing: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'RAW_TF_OUTPUTS=|' "$state/make-ready.env" \
    || { echo "raw TF_OUTPUTS/HUGO_TF_OUTPUT_JSON reached readiness: $(grep RAW_TF_OUTPUTS "$state/make-ready.env")" >&2; return 1; }
  # backend.hcl alone names its project by its state bucket, not by the SA it impersonates.
  local bucket_first="$tmp/tf-envs-bucketfirst"
  mkdir -p "$bucket_first/dev"
  cp "$anchor_envs/dev/backend.hcl" "$bucket_first/dev/backend.hcl"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$bucket_first" --tf-bin "$tmp/bin/tf-ready" \
      --make-bin "$tmp/bin/mock-make" 2>"$state/bucket-first.err"
  grep -Fxq 'PROJECT=other-proj-123' "$state/make-ready.env" \
    || { echo "backend.hcl project not taken from its bucket: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'IMPERSONATE_SA_VALUE=hugo-installer@other-proj-123.iam.gserviceaccount.com' "$state/make-ready.env" \
    || { echo "backend.hcl SA of another project than its bucket was used: $(cat "$state/make-ready.env")" >&2; return 1; }

  # --- 2H. Project validation, foreign outputs vs. a valid env dir, custom state buckets,
  #         and inherited GNU Make overrides ---
  local rc=0
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project Bad_Project --tf-envs-dir "$tmp/tf-envs" \
      --make-bin "$tmp/bin/mock-make" >/dev/null 2>"$state/bad-project.err" || rc=$?
  [ "$rc" -eq 2 ] || { echo "invalid --project exited ${rc}" >&2; return 1; }
  grep -Fq "invalid PROJECT 'Bad_Project'" "$state/bad-project.err"
  rc=0
  PROJECT=Bad_Project FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$tmp/tf-envs" \
      --make-bin "$tmp/bin/mock-make" >/dev/null 2>"$state/bad-project.err" || rc=$?
  [ "$rc" -eq 2 ] || { echo "invalid PROJECT exited ${rc}" >&2; return 1; }

  # make ready gets the env dir and binaries this script used, and project variables
  # aligned to the resolved project (ambient ones from another project never survive).
  GCP_PROJECT_ID=stale-proj-1 GOOGLE_CLOUD_PROJECT=stale-proj-1 CLOUDSDK_CORE_PROJECT=stale-proj-1 PROJECT_ID=stale-proj-1 \
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$tmp/tf-envs" \
      --tf-bin "$tmp/bin/tf-ready" --gcloud-bin "$tmp/bin/gcloud-rel" \
      --tf-outputs "$tmp/tf-outputs.json" --make-bin "$tmp/bin/mock-make" 2>"$state/env-align.err"
  grep -Fxq "TF_ENVS_DIR=$tmp/tf-envs" "$state/make-ready.env" \
    || { echo "TF_ENVS_DIR not exported to make ready: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq "BINS=$tmp/bin/tf-ready|$tmp/bin/gcloud-rel" "$state/make-ready.env"
  grep -Fxq 'PROJECT_VARS=hugo-test-proj|hugo-test-proj|hugo-test-proj|hugo-test-proj' "$state/make-ready.env" \
    || { echo "project variables not aligned: $(cat "$state/make-ready.env")" >&2; return 1; }
  ! grep -q 'stale-proj-1' "$state/make-ready.env" || return 1
  local no_proj="$tmp/no-proj-envs"
  mkdir -p "$no_proj/dev"
  GCP_PROJECT_ID=stale-proj-1 GOOGLE_CLOUD_PROJECT=stale-proj-1 CLOUDSDK_CORE_PROJECT=stale-proj-1 PROJECT_ID=stale-proj-1 \
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$no_proj" --tf-bin /nonexistent/terraform \
      --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/env-unknown.err"
  grep -Fxq 'PROJECT_VARS=|||' "$state/make-ready.env" \
    || { echo "project variables survived an unknown project: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'PROJECT=' "$state/make-ready.env"

  # tfvars are read in Terraform's load order and the last project_id wins.
  local tfv_envs="$tmp/tfvars-order"
  mkdir -p "$tfv_envs/dev"
  printf 'project_id = "hugo-test-proj"\n' >"$tfv_envs/dev/terraform.tfvars"
  local late_tfvars
  for late_tfvars in a.auto.tfvars z.auto.tfvars.json; do
    if [ "$late_tfvars" = "a.auto.tfvars" ]; then
      printf 'project_id = "other-proj-123"\n' >"$tfv_envs/dev/a.auto.tfvars"
    else
      printf 'project_id = "hugo-test-proj"\n' >"$tfv_envs/dev/a.auto.tfvars"
      printf '%s\n' '{"project_id": "hugo-test-proj"}' >"$tfv_envs/dev/terraform.tfvars.json"
      printf '%s\n' '{"project_id": "other-proj-123"}' >"$tfv_envs/dev/z.auto.tfvars.json"
    fi
    FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
      bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$tfv_envs" \
        --tf-bin /nonexistent/terraform --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/tfvars-order.err"
    grep -Fq "ignoring ${tfv_envs}/dev tfvars: project_id other-proj-123 is not hugo-test-proj" "$state/tfvars-order.err" \
      || { echo "${late_tfvars} did not override terraform.tfvars: $(cat "$state/tfvars-order.err")" >&2; return 1; }
  done
  rm -f "$tfv_envs/dev/z.auto.tfvars.json"
  printf 'project_id = "other-proj-123"\n' >"$tfv_envs/dev/terraform.tfvars"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$tfv_envs" \
      --tf-bin /nonexistent/terraform --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/tfvars-order.err"
  ! grep -q 'tfvars: project_id' "$state/tfvars-order.err" \
    || { echo "terraform.tfvars overrode later tfvars files: $(cat "$state/tfvars-order.err")" >&2; return 1; }

  # Bugbot v13: a trailing `#` or `//` comment after the quoted project_id still counts.
  rm -f "$tfv_envs/dev/a.auto.tfvars" "$tfv_envs/dev/terraform.tfvars.json"
  local tfv_comment
  for tfv_comment in '# left over' '// left over'; do
    printf 'project_id = "other-proj-123"   %s\n' "$tfv_comment" >"$tfv_envs/dev/terraform.tfvars"
    FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
      bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$tfv_envs" \
        --tf-bin /nonexistent/terraform --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/tfvars-comment.err"
    grep -Fq "ignoring ${tfv_envs}/dev tfvars: project_id other-proj-123 is not hugo-test-proj" "$state/tfvars-comment.err" \
      || { echo "tfvars project_id with '${tfv_comment}' ignored: $(cat "$state/tfvars-comment.err")" >&2; return 1; }
  done
  #    With nothing else naming a project, tfvars do, and every project variable follows.
  printf 'project_id = "hugo-test-proj" # the dev project\n' >"$tfv_envs/dev/terraform.tfvars"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$tfv_envs" \
      --tf-bin /nonexistent/terraform --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/tfvars-only.err"
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env" \
    || { echo "tfvars project_id not used as the project: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'PROJECT_VARS=hugo-test-proj|hugo-test-proj|hugo-test-proj|hugo-test-proj' "$state/make-ready.env"
  #    With no anchor, tfvars disagreeing with the Terraform outputs are another project's.
  printf 'project_id = "other-proj-123"\n' >"$tfv_envs/dev/terraform.tfvars"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$tfv_envs" \
      --tf-bin "$tmp/bin/tf-ready" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/tfvars-cross.err"
  grep -Fq "ignoring ${tfv_envs}/dev tfvars: project_id other-proj-123 is not hugo-test-proj" "$state/tfvars-cross.err" \
    || { echo "tfvars not cross-checked against Terraform outputs: $(cat "$state/tfvars-cross.err")" >&2; return 1; }
  grep -Fxq 'PROJECT=hugo-test-proj' "$state/make-ready.env"
  grep -Fxq 'PROJECT_VARS=hugo-test-proj|hugo-test-proj|hugo-test-proj|hugo-test-proj' "$state/make-ready.env"
  grep -Fxq 'TFVARS=' "$state/make-ready.env" \
    || { echo "another project's tfvars reached readiness: $(grep TFVARS "$state/make-ready.env")" >&2; return 1; }

  # `terraform output` naming another project than PROJECT: the env dir's backend.hcl and
  # cached backend led there, so the readiness mirror keeps neither.
  local fo_envs="$tmp/tf-envs-foreign-out"
  mkdir -p "$fo_envs/dev/.terraform"
  : >"$fo_envs/dev/main.tf"
  printf 'bucket = "hugo-test-proj-hugo-tfstate"\nprefix = "hugo/dev"\n' >"$fo_envs/dev/backend.hcl"
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"hugo-test-proj-hugo-tfstate","prefix":"hugo/dev"}}}' \
    >"$fo_envs/dev/.terraform/terraform.tfstate"
  cat >"$tmp/bin/tf-foreign-out" <<EOF
#!/usr/bin/env bash
[[ " \$* " == *" output -json"* ]] && cat "$tmp/tf-outputs-other.json"
exit 0
EOF
  chmod +x "$tmp/bin/tf-foreign-out"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$fo_envs" \
      --tf-bin "$tmp/bin/tf-foreign-out" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/foreign-out.err"
  grep -Fq 'ignoring Terraform outputs for project other-proj-123; target project is hugo-test-proj' "$state/foreign-out.err"
  grep -Fxq 'HAS_TF_CACHE=0' "$state/make-ready.env" && grep -Fxq 'TF_ENV_FILES=main.tf ' "$state/make-ready.env" \
    || { echo "the mirror kept the backend that led to another project: $(grep 'TF_ENV_FILES\|HAS_TF_CACHE' "$state/make-ready.env")" >&2; return 1; }
  ! grep -q 'other.example.test' "$state/make-ready.env" || return 1
  printf '%s\n' '{"project_id":{"value":"Bad_Project!"},"edge_hosts":{"value":{"app":"app.bad.example.test"}}}' >"$tmp/tf-outputs-badproj.json"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$tmp/tf-envs" --tf-outputs "$tmp/tf-outputs-badproj.json" \
      --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/bad-tf-project.err"
  grep -Fq "ignoring Terraform outputs with invalid project_id" "$state/bad-tf-project.err"
  ! grep -q 'bad.example.test\|Bad_Project' "$state/make-ready.env" \
    || { echo "outputs with an invalid project_id reached readiness: $(cat "$state/make-ready.env")" >&2; return 1; }

  # A stale TF_OUTPUTS of another project is dropped, and the env dir's own tfvars and
  # `terraform output` are still used; outputs naming no project_id but another project's
  # releases bucket are dropped too.
  local own_envs="$tmp/tf-envs-own"
  mkdir -p "$own_envs/dev"
  cat >"$own_envs/dev/backend.hcl" <<'EOF'
bucket = "hugo-test-proj-hugo-tfstate"
prefix = "hugo/dev"
EOF
  printf 'project_id = "hugo-test-proj"\n' >"$own_envs/dev/terraform.tfvars"
  rm -f "$state/tf-ready.log"
  TF_OUTPUTS="$tmp/tf-outputs-other.json" FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$own_envs" \
      --tf-bin "$tmp/bin/tf-ready" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/own-env.err"
  grep -Fq 'ignoring Terraform outputs for project other-proj-123; target project is hugo-test-proj' "$state/own-env.err"
  grep -Fxq 'TFVARS=project_id = "hugo-test-proj"' "$state/make-ready.env" \
    || { echo "a foreign TF_OUTPUTS stripped the env dir's own tfvars: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -q 'output -json' "$state/tf-ready.log" \
    || { echo "env dir terraform output skipped beside a foreign TF_OUTPUTS: $(cat "$state/own-env.err")" >&2; return 1; }
  grep -Fxq 'HUGO_BASE_URL=https://app.dev.hugo.example.com' "$state/make-ready.env"
  python3 - "$tmp/tf-outputs-other.json" "$tmp/tf-outputs-bucketonly.json" <<'PY'
import json, sys
doc = json.load(open(sys.argv[1], encoding="utf-8"))
doc.pop("project_id", None)
doc["releases_bucket_name"] = {"sensitive": False, "type": "string", "value": "other-proj-123-dev-hugo-releases"}
json.dump(doc, open(sys.argv[2], "w", encoding="utf-8"))
PY
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$tmp/tf-envs" \
      --tf-outputs "$tmp/tf-outputs-bucketonly.json" --tf-bin "$tmp/bin/tf-none" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/bucket-only.err"
  grep -Fq 'ignoring Terraform outputs for project other-proj-123' "$state/bucket-only.err"
  ! grep -q 'other.example.test' "$state/make-ready.env" \
    || { echo "outputs with another project's releases bucket reached readiness: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'EDGE_TF_JSON=' "$state/make-ready.env"

  # A custom state bucket with this project's SA is kept; a cached custom bucket with another
  # project's SA is stale; a foreign backend.hcl SA is ignored even beside a caller SA.
  local custom_envs="$tmp/tf-envs-custom"
  mkdir -p "$custom_envs/dev/.terraform"
  cat >"$custom_envs/dev/backend.hcl" <<'EOF'
bucket                      = "acme-shared-state"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@hugo-test-proj.iam.gserviceaccount.com"
EOF
  printf '%s\n' '{"backend":{"type":"gcs","config":{"bucket":"acme-shared-state","impersonate_service_account":"hugo-installer@other-proj-123.iam.gserviceaccount.com"}}}' \
    >"$custom_envs/dev/.terraform/terraform.tfstate"
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$custom_envs" \
      --tf-bin "$tmp/bin/tf-ready" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>"$state/custom-bucket.err"
  ! grep -Fq "ignoring ${custom_envs}/dev/backend.hcl: bucket" "$state/custom-bucket.err" \
    || { echo "custom state bucket with this project's SA marked stale: $(cat "$state/custom-bucket.err")" >&2; return 1; }
  grep -Fq "cached backend bucket acme-shared-state is not hugo-test-proj-hugo-tfstate" "$state/custom-bucket.err" \
    || { echo "cached custom bucket with another project's SA not marked stale: $(cat "$state/custom-bucket.err")" >&2; return 1; }
  grep -Fxq 'HAS_TF_CACHE=0' "$state/make-ready.env"
  grep -q '^TF_ENV_FILES=backend.hcl ' "$state/make-ready.env"
  python3 - "$custom_envs/dev/backend.hcl" <<'PY'
import sys
path = sys.argv[1]
text = open(path, encoding="utf-8").read()
text = text.replace("hugo-installer@hugo-test-proj", "hugo-installer@other-proj-123", 1)
text = text.replace("acme-shared-state", "hugo-test-proj-hugo-tfstate", 1)
open(path, "w", encoding="utf-8").write(text)
PY
  rm -rf "$custom_envs/dev/.terraform"
  IMPERSONATE_SA="ci-deployer@hugo-test-proj.iam.gserviceaccount.com" GCLOUD_BIN="/nonexistent/gcloud" \
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$custom_envs" \
      --tf-bin "$tmp/bin/tf-ready" --make-bin "$tmp/bin/mock-make" 2>"$state/caller-sa.err"
  grep -Fq "ignoring ${custom_envs}/dev/backend.hcl impersonate_service_account from another project" "$state/caller-sa.err"
  grep -Fxq 'BACKEND_IMP=0' "$state/make-ready.env" \
    || { echo "foreign backend.hcl SA reached readiness beside a caller SA: $(cat "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'IMPERSONATE_SA_VALUE=ci-deployer@hugo-test-proj.iam.gserviceaccount.com' "$state/make-ready.env"

  # `make cloud-up TF_OUTPUTS=... IMPERSONATE_SA=...` reaches this script through MAKEFLAGS;
  # child `make ready` must not inherit those overrides.
  MAKEFLAGS=" -- TF_OUTPUTS=$tmp/tf-outputs-other.json IMPERSONATE_SA=hugo-installer@other-proj-123.iam.gserviceaccount.com" \
  MAKEOVERRIDES='${-*-command-variables-*-}' MFLAGS="-w" \
  FORCE_MAKE_READY=1 HELM_BIN="/nonexistent/helm" \
    bash scripts/deploy/cloud_ready.sh --env dev --project hugo-test-proj --tf-envs-dir "$tmp/tf-envs" \
      --tf-outputs "$tmp/tf-outputs.json" --make-bin "$tmp/bin/mock-make" --no-impersonate 2>/dev/null
  grep -Fxq 'MAKE_ENV=||' "$state/make-ready.env" \
    || { echo "make ready inherited GNU Make overrides: $(grep MAKE_ENV "$state/make-ready.env")" >&2; return 1; }
  grep -Fxq 'NO_IMPERSONATE=1' "$state/make-ready.env"

  # --- 3A. Pre-INF-READY fallback filtering (50-edge.sh present; BIFROST_URL/VK unset) ---
  local rd="$tmp/ready.d"
  mkdir -p "$rd"
  local s
  for s in 10-web.sh 15-healthshim.sh 20-fakes.sh 21-fakes-idp.sh 21-fakes-providers.sh 22-bifrost.sh 25-otel.sh 60-vertex.sh; do
    cat >"${rd}/${s}" <<EOF
#!/usr/bin/env bash
echo "${s} ENV=\${ENV:-} HUGO_ENV=\${HUGO_ENV:-} BASE=\${HUGO_BASE_URL:-} OTLP=\${HUGO_OTLP_URL:-} IMP=\${IMPERSONATE_SA:-}" >>"${state}/ran.log"
EOF
    chmod +x "${rd}/${s}"
  done
  for s in 41-otel-cloud.sh 50-edge.sh 70-custom-cloud.sh; do
    cat >"${rd}/${s}" <<EOF
#!/usr/bin/env bash
echo "${s} ENV=\${ENV:-} HUGO_ENV=\${HUGO_ENV:-} BASE=\${HUGO_BASE_URL:-} OTLP=\${HUGO_OTLP_URL:-} IMP=\${IMPERSONATE_SA:-} NO_IMP=\${NO_IMPERSONATE:-}" >>"${state}/ran.log"
EOF
    chmod +x "${rd}/${s}"
  done

  # v16: an explicit --ready-script (or READY_SCRIPT) that is missing or unreadable exits 2
  # with a redacted diagnostic, and never falls back to make ready, scripts/ready.sh or ready.d.
  local rs_rc rs_form
  for rs_form in flag env; do
    rm -f "$state/ran.log"
    rs_rc=0
    if [ "$rs_form" = flag ]; then
      SKIP_MAKE_READY_PROBE=1 HELM_BIN="$tmp/bin/helm" bash scripts/deploy/cloud_ready.sh --env dev \
        --tf-envs-dir "$tmp/tf-envs" --tf-outputs "$tmp/tf-outputs.json" --ready-d-dir "$rd" --no-impersonate \
        --ready-script "$tmp/token=s3cr3t-ready/does-not-exist.sh" >/dev/null 2>"$state/rs-missing.err" || rs_rc=$?
    else
      FORCE_MAKE_READY=1 READY_SCRIPT="$tmp/token=s3cr3t-ready/does-not-exist.sh" HELM_BIN="$tmp/bin/helm" \
        bash scripts/deploy/cloud_ready.sh --env dev --tf-envs-dir "$tmp/tf-envs" --tf-outputs "$tmp/tf-outputs.json" \
        --ready-d-dir "$rd" --make-bin "$tmp/bin/must-not-make" --no-impersonate >/dev/null 2>"$state/rs-missing.err" || rs_rc=$?
    fi
    [ "$rs_rc" -eq 2 ] && [ ! -e "$state/ran.log" ] \
      || { echo "missing ready script (${rs_form}) exited ${rs_rc} or fell back: $(cat "$state/rs-missing.err" "$state/ran.log" 2>/dev/null)" >&2; return 1; }
    grep -q '^error: ready script .*/token=<redacted-token> does not exist or is unreadable$' "$state/rs-missing.err" \
      && ! grep -q 's3cr3t-ready' "$state/rs-missing.err" \
      || { echo "missing ready script diagnostic (${rs_form}) wrong or unredacted: $(cat "$state/rs-missing.err")" >&2; return 1; }
  done

  # The repo's own scripts/ready.sh and `make ready` (INF-READY) exist: `--ready-script none`
  # is what reaches the ready.d fallback (a missing explicit script exits 2, above).
  [ -f scripts/ready.sh ] || { echo "expected INF-READY's scripts/ready.sh on this tree" >&2; return 1; }
  rm -f "$state/ran.log"
  SKIP_MAKE_READY_PROBE=1 \
  HELM_BIN="$tmp/bin/helm" \
  IMPERSONATE_SA="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
    bash scripts/deploy/cloud_ready.sh \
      --env dev \
      --tf-envs-dir "$tmp/tf-envs" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --ready-d-dir "$rd" \
      --ready-script none \
      --make-bin "$tmp/bin/must-not-make" \
      --no-impersonate 2>"$state/fallback-a.err"

  for s in 10-web.sh 15-healthshim.sh 20-fakes.sh 21-fakes-idp.sh 21-fakes-providers.sh 22-bifrost.sh 25-otel.sh 60-vertex.sh; do
    ! grep -q "^${s} " "$state/ran.log" \
      || { echo "expected ${s} to be skipped in cloud fallback; ran.log: $(cat "$state/ran.log")" >&2; return 1; }
  done
  for s in 41-otel-cloud.sh 50-edge.sh 70-custom-cloud.sh; do
    grep -Fxq "${s} ENV=dev HUGO_ENV=dev BASE=https://app.dev.hugo.example.com OTLP=https://otlp.dev.hugo.example.com/otlp IMP= NO_IMP=1" "$state/ran.log" \
      || { echo "unexpected env for ${s}; ran.log: $(cat "$state/ran.log")" >&2; return 1; }
  done

  # --- 3B. Fallback without 50-edge.sh + with BIFROST_URL & BIFROST_VK configured ---
  rm -f "${rd}/50-edge.sh" "$state/ran.log"
  READY_SCRIPT=none \
  BIFROST_URL="http://127.0.0.1:8080" \
  BIFROST_VK="vk-test-only" \
  HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/cloud_ready.sh \
      --env dev \
      --tf-envs-dir "$tmp/tf-envs" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --ready-d-dir "$rd" \
      --make-bin "$tmp/bin/must-not-make" \
      --no-impersonate 2>"$state/fallback-b.err"

  grep -Fxq '10-web.sh ENV=dev HUGO_ENV=dev BASE=https://app.dev.hugo.example.com OTLP=https://otlp.dev.hugo.example.com/otlp IMP=' "$state/ran.log"
  grep -Fxq '25-otel.sh ENV=dev HUGO_ENV=dev BASE=https://app.dev.hugo.example.com OTLP=https://otlp.dev.hugo.example.com/otlp IMP=' "$state/ran.log"
  grep -Fxq '60-vertex.sh ENV=dev HUGO_ENV=dev BASE=https://app.dev.hugo.example.com OTLP=https://otlp.dev.hugo.example.com/otlp IMP=' "$state/ran.log"
  ! grep -q '^20-fakes\.sh ' "$state/ran.log" \
    || { echo 'negative check matched: grep -q '\''^20-fakes\.sh '\'' "$state/ran.log"' >&2; return 1; }

  # --- 3C. Real repo scripts/ready.d/ (including real 41-otel-cloud.sh & 50-edge.sh) ---
  # Run the REAL unmodified scripts/ready.d/ with backend.hcl containing
  # impersonate_service_account under --no-impersonate and prove gcloud receives
  # ZERO --impersonate-service-account flags (neither hugo-installer@... nor none)!
  # The edge and collector report the deployed release (Helm rev 2), not this checkout's buildinfo.
  local expected_ver="$ver190"

  python3 - "$state" "$expected_ver" <<'PY' &
import http.server, json, os, socketserver, sys

state_dir, ver = sys.argv[1], sys.argv[2]

class Handler(http.server.BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass
    def _send(self, code, body, ctype="text/html; charset=utf-8", extra=None):
        raw = body.encode("utf-8") if isinstance(body, str) else body
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("X-Hugo-Version", ver)
        self.send_header("X-Hugo-Commit", "abcdef123")
        self.send_header("Cache-Control", "no-store")
        for k, v in (extra or {}).items():
            self.send_header(k, v)
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)
    def do_GET(self):
        if self.path == "/":
            self._send(200, "<!doctype html><html><body><span data-testid=\"ui-version\">" + ver + "</span></body></html>")
        elif self.path == "/health":
            self._send(200, "<!doctype html><html><body>health</body></html>")
        elif self.path == "/healthz":
            self._send(200, json.dumps({"service": "hugo-web", "status": "ok"}), "application/json")
        elif self.path == "/api/v1/healthz":
            self._send(200, json.dumps({"status": "ok"}), "application/json")
        elif self.path in ("/api/v1/bots", "/scim/v2/Users", "/api/v1/tunnel"):
            self._send(401, json.dumps({"error": "unauthorized"}), "application/json")
        else:
            self._send(404, "not found")
    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        if length:
            self.rfile.read(length)
        if self.path == "/otlp/v1/traces":
            self._send(200, "{}", "application/json")
        else:
            self._send(404, "not found")

class ReusableTCPServer(socketserver.TCPServer):
    allow_reuse_address = True

with ReusableTCPServer(("127.0.0.1", 0), Handler) as srv:
    p = srv.server_address[1]
    with open(os.path.join(state_dir, "edge.port"), "w", encoding="utf-8") as fh:
        fh.write(str(p))
    srv.serve_forever()
PY
  local edge_pid=$!
  trap "kill '$edge_pid' 2>/dev/null || true; rm -rf '$tmp'" EXIT

  for _ in $(seq 1 50); do
    [ -s "$state/edge.port" ] && break
    sleep 0.05
  done
  local eport
  eport="$(cat "$state/edge.port")"
  local edge_url="http://127.0.0.1:${eport}"

  # Mock gcloud that REJECTS any --impersonate-service-account flag (including =none!)
  cat >"$tmp/bin/gcloud" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf 'ARGS=%s\n' "\$*" >>"${state}/real-gcloud.log"
for a in "\$@"; do
  case "\$a" in
    --impersonate-service-account* )
      echo "ERROR: unexpected impersonation flag passed to gcloud: \$a" >&2
      exit 1
      ;;
  esac
done
if [ "\${1:-}" = "monitoring" ] && [ "\${2:-}" = "policies" ] && [ "\${3:-}" = "list" ]; then
  cat <<'JSON'
[
  {
    "displayName": "HUGO (dev) Fleet Version Drift",
    "enabled": true,
    "conditions": [
      {
        "conditionPrometheusQueryLanguage": {
          "query": "min by (service) (hugo_fleet_version_match{upgrade_window!=\"true\"}) < 1"
        }
      }
    ]
  }
]
JSON
  exit 0
fi
if [ "\${1:-}" = "certificate-manager" ] && [ "\${2:-}" = "certificates" ] && [ "\${3:-}" = "describe" ]; then
  printf 'ACTIVE\n'
  exit 0
fi
exit 1
EOF
  chmod +x "$tmp/bin/gcloud"

  cat >"$tmp/bin/kubectl" <<EOF
#!/usr/bin/env bash
set -euo pipefail
if [[ " \$* " == *"get deployment"* ]]; then
  printf '1\n'
  exit 0
fi
if [[ " \$* " == *"--raw"* ]]; then
  printf '{"service":"hugo-otel-collector","status":"ok","version":"%s"}\n' "${expected_ver}"
  exit 0
fi
exit 0
EOF
  chmod +x "$tmp/bin/kubectl"

  local stage="$tmp/ready-stage"
  mkdir -p "$stage"
  cp "${REPO_ROOT}/scripts/ready.d/41-otel-cloud.sh" "${REPO_ROOT}/scripts/ready.d/50-edge.sh" "$stage/"
  local dropin
  for dropin in 05-fakes.sh 20-hugod.sh 30-bifrost.sh 40-otel.sh; do
    printf '#!/usr/bin/env bash\nprintf "%%s\\n" "%s" >>"%s/must-not-run.log"\nexit 1\n' "$dropin" "$state" >"$stage/$dropin"
  done
  PATH="${tmp}/bin:${PATH}" \
  GCLOUD_BIN="${tmp}/bin/gcloud" \
  TF_BIN="${tmp}/bin/terraform" \
  MOCK_REJECT_SELF_IMP=1 \
  EDGE_APP_URL="$edge_url" \
  EDGE_API_URL="$edge_url" \
  EDGE_OTLP_URL="$edge_url" \
  SKIP_MAKE_READY_PROBE=1 \
  HELM_BIN="$tmp/bin/helm" \
    bash scripts/deploy/cloud_ready.sh \
      --env dev \
      --project hugo-test-proj \
      --tf-envs-dir "$tmp/tf-envs" \
      --tf-outputs "$tmp/tf-outputs.json" \
      --ready-d-dir "$stage" \
      --ready-script none \
      --no-impersonate >"$state/real-ready.out" 2>"$state/real-ready.err"

  [ ! -e "$state/must-not-run.log" ] \
    || { echo "local-only ready.d drop-ins ran for cloud ENV=dev: $(cat "$state/must-not-run.log")" >&2; return 1; }
  grep -Fq "skipping local-only check $stage/20-hugod.sh" "$state/real-ready.err"
  grep -Fq "skipping local-only check $stage/30-bifrost.sh" "$state/real-ready.err"
  grep -Fq "skipping local/CI fakes check $stage/05-fakes.sh" "$state/real-ready.err"
  grep -Fq "skipping $stage/40-otel.sh for cloud ENV=dev (superseded by $stage/50-edge.sh)" "$state/real-ready.err"

  grep -Fq '"id":"otel-cloud-collector","ok":true' "$state/real-ready.out"
  grep -Fq '"id":"otel-alert-policy","ok":true' "$state/real-ready.out"
  grep -Fq '"id":"edge-tls","ok":true' "$state/real-ready.out"
  grep -Fq '"id":"web","ok":true' "$state/real-ready.out"
  grep -Fq '"id":"otlp","ok":true' "$state/real-ready.out"
  grep -q '^ARGS=monitoring policies list --project=hugo-test-proj --format=json$' "$state/real-gcloud.log"
  grep -q '^ARGS=certificate-manager certificates describe hugo-dev-edge-cert --location=global --format=value(managed.state) --project hugo-test-proj$' "$state/real-gcloud.log"
  ! grep -q -- '--impersonate-service-account' "$state/real-gcloud.log" \
    || { echo 'negative check matched: grep -q -- '\''--impersonate-service-account'\'' "$state/real-gcloud.log"' >&2; return 1; }

  # --- 3D. Real 41-otel-cloud.sh + 50-edge.sh through a scripts/ready.sh-style dispatcher,
  #         reached both by `make ready` (path 2) and by an explicit READY_SCRIPT (path 1),
  #         with stale impersonation env from the caller.
  cat >"$tmp/dispatch-ready.sh" <<EOF
#!/usr/bin/env bash
rc=0
for check in "${REPO_ROOT}/scripts/ready.d/41-otel-cloud.sh" "${REPO_ROOT}/scripts/ready.d/50-edge.sh"; do
  bash "\$check" || rc=1
done
exit "\$rc"
EOF
  chmod +x "$tmp/dispatch-ready.sh"
  cat >"$tmp/bin/dispatch-make" <<EOF
#!/usr/bin/env bash
exec bash "$tmp/dispatch-ready.sh"
EOF
  chmod +x "$tmp/bin/dispatch-make"

  local via
  for via in make-ready ready-script; do
    rm -f "$state/real-gcloud.log"
    local -a via_env=(FORCE_MAKE_READY=1)
    [ "$via" = "ready-script" ] && via_env=(SKIP_MAKE_READY_PROBE=1 "READY_SCRIPT=$tmp/dispatch-ready.sh")
    env "${via_env[@]}" \
      PATH="${tmp}/bin:${PATH}" \
      GCLOUD_BIN="${tmp}/bin/gcloud" \
      TF_BIN="${tmp}/bin/terraform" \
      MOCK_REJECT_SELF_IMP=1 \
      IMPERSONATE_SA="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
      GOOGLE_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
      CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT="hugo-installer@hugo-test-proj.iam.gserviceaccount.com" \
      EDGE_APP_URL="$edge_url" \
      EDGE_API_URL="$edge_url" \
      EDGE_OTLP_URL="$edge_url" \
      HELM_BIN="$tmp/bin/helm" \
      bash scripts/deploy/cloud_ready.sh \
        --env dev \
        --project hugo-test-proj \
        --tf-envs-dir "$tmp/tf-envs" \
        --tf-outputs "$tmp/tf-outputs.json" \
        --make-bin "$tmp/bin/dispatch-make" \
        --no-impersonate >"$state/dispatch-${via}.out" 2>"$state/dispatch-${via}.err" \
      || { echo "dispatcher via ${via} failed: $(cat "$state/dispatch-${via}.out" "$state/dispatch-${via}.err")" >&2; return 1; }
    local id
    for id in otel-cloud-collector otel-alert-policy edge-tls web api-healthz otlp; do
      grep -Fq "\"id\":\"${id}\",\"ok\":true" "$state/dispatch-${via}.out" \
        || { echo "dispatcher via ${via}: ${id} not ok: $(cat "$state/dispatch-${via}.out")" >&2; return 1; }
    done
    grep -q '^ARGS=certificate-manager certificates describe hugo-dev-edge-cert ' "$state/real-gcloud.log"
    ! grep -q -- '--impersonate-service-account' "$state/real-gcloud.log" \
      || { echo "dispatcher via ${via} passed an impersonation flag to gcloud" >&2; return 1; }
  done
}

run_test "AC1: resolve all REL forms (build, short/full hash, 5-part version, latest, GCS) and deploy build 184" \
  test_AC1_resolve_all_forms_and_deploy_build_184
run_test "AC2: unbuilt commit hash / build / version exits 2 with exact message and changes nothing" \
  test_AC2_unbuilt_hash_exits_2_and_changes_nothing
run_test "AC3: parity timeout & smoke failure auto-rollback to previous release and report both versions" \
  test_AC3_parity_timeout_rolls_back_and_reports_both_versions
run_test "AC4: make deploy ENV=dev REL=latest reaches allUp & allVersionMatch true and cloud-down enforces prod guard" \
  test_AC4_deploy_latest_fleet_parity_and_cloud_lifecycle
run_test "AC5: deploy.yml is workflow_dispatch-only with zero script injection and Make/shell contracts pass" \
  test_AC5_workflow_safety_and_clean_checkout_contracts
run_test "AC6: WIF no-self-impersonation, empty-field preservation, and JSON/JWT secret redaction" \
  test_AC6_wif_no_self_impersonation_empty_fields_and_secret_redaction
run_test "AC7: standalone rollback after failed/pending revision and unified WIF guard in cloud-up/cloud-down" \
  test_AC7_rollback_after_failed_revision_and_unified_cloud_lifecycle_wif
run_test "AC8: cloud-up readiness unsets impersonation, propagates HUGO_*/EDGE_*/EXPECTED_VERSION on every path and filters ready.d fallback" \
  test_AC8_cloud_up_readiness_env_and_fallback_filtering

report_tests
printf '\nSummary: %d passed, %d failed\n' "$PASS" "$FAIL"
[ "$FAIL" -eq 0 ]
