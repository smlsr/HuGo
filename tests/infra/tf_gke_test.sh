#!/usr/bin/env bash
# Acceptance tests for INF-TF-GKE:
#   - AC1: GKE Autopilot cluster on private VPC, REGULAR channel, Gateway API, Workload Identity,
#          namespaces hugo + hugo-system, 6 least-privilege workload identities, and `make kube ENV=dev`
#          configuring kubeconfig via gcloud impersonating hugo-installer with zero static keys.
#   - AC2: Policy checks reject any workload or node configuration using the default Compute Engine
#          service account (`default` or `*-compute@developer.gserviceaccount.com`) and forbid static SA keys.
#   - AC3: Clean checkout passes terraform fmt -check, init -backend=false, validate, terraform test
#          across modules/gke, modules/gke/k8s, and envs/dev, and tflint --recursive.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${ROOT}/deploy/terraform"
GKE_DIR="${TF_DIR}/modules/gke"
GKE_K8S_DIR="${GKE_DIR}/k8s"
DEV_DIR="${TF_DIR}/envs/dev"

TMPDIR_BASE="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BASE"' EXIT

export TF_PLUGIN_CACHE_DIR="${TMPDIR_BASE}/plugin-cache"
mkdir -p "$TF_PLUGIN_CACHE_DIR"

PASS=0
FAIL=0

fail() {
  printf 'FAIL %s: %s\n' "${CURRENT_TEST:-unknown}" "$*" >&2
  exit 1
}

assert_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if ! grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} to contain: ${needle}"
  fi
}

assert_not_contains() {
  local haystack="$1" needle="$2" label="${3:-output}"
  if grep -Fq -- "$needle" <<< "$haystack"; then
    fail "expected ${label} NOT to contain: ${needle}"
  fi
}

assert_eq() {
  local got="$1" want="$2" label="${3:-value}"
  if [ "$got" != "$want" ]; then
    fail "expected ${label}='${want}', got '${got}'"
  fi
}

make_fake_gcloud_and_kubectl() {
  local bin_dir="$1" log_file="$2" kubeconfig_file="$3"
  mkdir -p "$bin_dir"
  touch "$log_file"

  cat > "${bin_dir}/gcloud" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

LOG="${FAKE_GCLOUD_LOG:?}"
KCFG="${KUBECONFIG:?}"

printf 'IMPERSONATE=%s USE_PLUGIN=%s GAC=%s ARGS=%s\n' \
  "${CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT:-}" \
  "${USE_GKE_GCLOUD_AUTH_PLUGIN:-}" \
  "${GOOGLE_APPLICATION_CREDENTIALS:-}" \
  "$*" >> "$LOG"

if [ "${1:-}" = "container" ] && [ "${2:-}" = "clusters" ] && [ "${3:-}" = "get-credentials" ]; then
  cluster="${4:-}"
  cat > "$KCFG" <<KUBE
apiVersion: v1
kind: Config
current-context: gke_${cluster}
contexts:
- name: other-context
  context:
    cluster: other-cluster
    user: other-user
- name: gke_${cluster}
  context:
    cluster: gke_${cluster}
    user: gke_${cluster}
users:
- name: other-user
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      command: gke-gcloud-auth-plugin
      env: null
- name: gke_${cluster}
  user:
    exec:
      apiVersion: client.authentication.k8s.io/v1beta1
      args: null
      command: gke-gcloud-auth-plugin
      env: null
      interactiveMode: IfAvailable
      provideClusterInfo: true
KUBE
  echo "Fetching cluster endpoint and auth data."
  echo "kubeconfig entry generated for ${cluster}."
  exit 0
fi

echo "ERROR: unhandled fake gcloud invocation: $*" >&2
exit 98
EOF
  chmod +x "${bin_dir}/gcloud"

  cat > "${bin_dir}/kubectl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail

KCFG="${KUBECONFIG:?}"
[ -r "$KCFG" ] || { echo "error: kubeconfig missing" >&2; exit 1; }
grep -Fq "command: gke-gcloud-auth-plugin" "$KCFG" || { echo "error: kubeconfig must use gke-gcloud-auth-plugin" >&2; exit 1; }
if grep -Eiq "client-key-data|private_key" "$KCFG"; then
  echo "error: static key found in kubeconfig" >&2
  exit 1
fi

python3 - "$KCFG" "${EXPECTED_IMPERSONATE_SA:-}" <<'PY'
import sys, yaml

kcfg_path, want_sa = sys.argv[1], sys.argv[2]
with open(kcfg_path, encoding="utf-8") as fh:
    doc = yaml.safe_load(fh)
cur = doc.get("current-context")
uname = next((c["context"]["user"] for c in doc["contexts"] if c["name"] == cur), None)
user_entry = next((u["user"] for u in doc["users"] if u["name"] == uname), None)
env_list = (user_entry.get("exec") or {}).get("env") or []
matches = [e for e in env_list if isinstance(e, dict) and e.get("name") == "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT"]
if len(matches) != 1:
    sys.exit(f"expected exactly 1 CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT entry in exec.env, got {matches!r}")
if want_sa and matches[0].get("value") != want_sa:
    sys.exit(f"expected impersonate SA {want_sa!r}, got {matches[0].get('value')!r}")
# Ensure unrelated user entry was not mutated.
other_entry = next((u["user"] for u in doc["users"] if u["name"] == "other-user"), None)
if other_entry and (other_entry.get("exec") or {}).get("env") is not None:
    sys.exit(f"unrelated kubeconfig user was mutated: {other_entry!r}")
PY

if [ "$*" = "get ns hugo" ]; then
  printf 'NAME   STATUS   AGE\nhugo   Active   1m\n'
  exit 0
fi

echo "ERROR: unhandled fake kubectl invocation: $*" >&2
exit 98
EOF
  chmod +x "${bin_dir}/kubectl"
}

run_test() {
  local name="$1" rc=0
  CURRENT_TEST="$name"
  set +e
  ( set -euo pipefail; "$name" )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    printf 'PASS %s\n' "$name"
    PASS=$((PASS + 1))
  else
    FAIL=$((FAIL + 1))
  fi
}

# AC-1: `make kube ENV=dev` configures kubeconfig via gcloud impersonating hugo-installer
# with zero static keys, and `kubectl get ns hugo` succeeds; Make globals stay clean.
test_AC1_make_kube_impersonates_installer_with_no_static_keys() {
  local work="${TMPDIR_BASE}/ac1"
  local fake_bin="${work}/bin" log="${work}/gcloud.log" kcfg="${work}/kubeconfig"
  local envs_dir="${work}/envs"
  mkdir -p "${envs_dir}/dev"
  make_fake_gcloud_and_kubectl "$fake_bin" "$log" "$kcfg"

  # 1. Verify make/cloud/tf.mk does not pollute global Make variables for kube target.
  local probe_mk="${work}/probe.mk"
  cat > "$probe_mk" <<'EOF'
.PHONY: probe-kube-origins
probe-kube-origins:
	@echo "ENV=$(origin ENV) PROJECT=$(origin PROJECT) REGION=$(origin REGION) CLUSTER=$(origin CLUSTER) GCLOUD_BIN=$(origin GCLOUD_BIN) KUBE_INTERNAL_IP=$(origin KUBE_INTERNAL_IP) TF_ENVS_DIR=$(origin TF_ENVS_DIR)"
EOF
  local origins
  origins="$(env -u ENV -u PROJECT -u REGION -u CLUSTER -u GCLOUD_BIN -u KUBE_INTERNAL_IP -u TF_ENVS_DIR -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    make -C "$ROOT" --no-print-directory -f Makefile -f "$probe_mk" probe-kube-origins)"
  assert_eq "$origins" \
    "ENV=undefined PROJECT=undefined REGION=undefined CLUSTER=undefined GCLOUD_BIN=undefined KUBE_INTERNAL_IP=undefined TF_ENVS_DIR=undefined" \
    "global Make variable origins"

  # 2. Verify make help lists kube.
  local help_out
  help_out="$(env -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES make -C "$ROOT" --no-print-directory help)"
  assert_contains "$help_out" "kube" "make help output"

  # 3. Write backend.hcl matching make cloud-init output and invoke make kube ENV=dev with zero static keys.
  cat > "${envs_dir}/dev/backend.hcl" <<'EOF'
# Generated by make cloud-init.
bucket                      = "demo-proj-hugo-tfstate"
prefix                      = "hugo/dev"
impersonate_service_account = "hugo-installer@demo-proj.iam.gserviceaccount.com"
EOF

  local kube_out
  kube_out="$(env -u ENV -u PROJECT -u REGION -u CLUSTER -u GOOGLE_APPLICATION_CREDENTIALS -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    make -C "$ROOT" --no-print-directory kube ENV=dev TF_ENVS_DIR="$envs_dir" 2>&1)"
  assert_contains "$kube_out" "kubeconfig entry generated for hugo-dev-gke" "make kube output"

  local log_content
  log_content="$(cat "$log")"
  assert_contains "$log_content" "IMPERSONATE=hugo-installer@demo-proj.iam.gserviceaccount.com USE_PLUGIN=True GAC=" "make kube impersonation and no static key"
  assert_contains "$log_content" "container clusters get-credentials hugo-dev-gke --project demo-proj --region us-central1 --impersonate-service-account=hugo-installer@demo-proj.iam.gserviceaccount.com" "gcloud get-credentials command"
  assert_not_contains "$log_content" "--key-file" "no static key file flag"

  # 4. Verify kubeconfig persists CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT in user.exec.env (mode 0600, idempotent)
  # and kubectl get ns hugo succeeds using the generated kubeconfig without shell-level impersonation env.
  local kcfg_mode
  kcfg_mode="$(stat -c '%a' "$kcfg" 2>/dev/null || stat -f '%Lp' "$kcfg")"
  assert_eq "$kcfg_mode" "600" "kubeconfig permissions"

  local ns_out
  ns_out="$(env -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT KUBECONFIG="$kcfg" \
    EXPECTED_IMPERSONATE_SA="hugo-installer@demo-proj.iam.gserviceaccount.com" \
    "${fake_bin}/kubectl" get ns hugo)"
  assert_contains "$ns_out" "hugo" "kubectl get ns hugo output"
  assert_contains "$ns_out" "Active" "kubectl get ns hugo status"

  # Re-running make kube ENV=dev remains idempotent (exactly one CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT entry).
  env -u ENV -u PROJECT -u REGION -u CLUSTER -u GOOGLE_APPLICATION_CREDENTIALS -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    make -C "$ROOT" --no-print-directory kube ENV=dev TF_ENVS_DIR="$envs_dir" >/dev/null
  env -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT KUBECONFIG="$kcfg" \
    EXPECTED_IMPERSONATE_SA="hugo-installer@demo-proj.iam.gserviceaccount.com" \
    "${fake_bin}/kubectl" get ns hugo >/dev/null

  # 4b. Prove on the real Terraform plan graph that Workload Identity IAM bindings depend on
  # google_container_cluster.main so GKE registers <project>.svc.id.goog before IAM binding apply.
  local gke_copy="${work}/gke"
  cp -R "$GKE_DIR" "$gke_copy"
  find "$gke_copy" -type d -name '.terraform' -prune -exec rm -rf {} +
  find "$gke_copy" -name '.terraform.lock.hcl' -delete
  terraform -chdir="$gke_copy" init -input=false -backend=false >/dev/null
  local dot_graph
  dot_graph="$(terraform -chdir="$gke_copy" graph -type=plan)"
  python3 - "$dot_graph" <<'PY'
import re, sys
from collections import defaultdict, deque

dot = sys.argv[1]
edges = defaultdict(set)
for m in re.finditer(r'"([^"]+)"\s*->\s*"([^"]+)"', dot):
    edges[m.group(1)].add(m.group(2))

src = "[root] google_service_account_iam_member.workload_identity (expand)"
dst = "[root] google_container_cluster.main (expand)"

seen = {src}
q = deque([src])
found = False
while q:
    cur = q.popleft()
    if cur == dst:
        found = True
        break
    for nxt in edges.get(cur, ()):
        if nxt not in seen:
            seen.add(nxt)
            q.append(nxt)
if not found:
    sys.exit(f"expected {src} to depend on {dst} so .svc.id.goog pool exists before IAM bindings")
PY

  # 4c. Prove on the real envs/dev Terraform plan graph that module.gke_k8s Kubernetes resources
  # hold a true resource-level dependency on module.gke.google_container_cluster.main (via
  # terraform_data.cluster) so terraform destroy tears down K8s resources before the cluster.
  local dev_copy="${work}/dev-graph"
  mkdir -p "${dev_copy}/deploy" "${dev_copy}/scripts/secrets"
  cp -R "$TF_DIR" "${dev_copy}/deploy/terraform"
  cp "${ROOT}/scripts/secrets/manifest.yaml" "${dev_copy}/scripts/secrets/manifest.yaml"
  find "${dev_copy}/deploy/terraform" -type d -name '.terraform' -prune -exec rm -rf {} +
  find "${dev_copy}/deploy/terraform/modules" -name '.terraform.lock.hcl' -delete
  python3 - "${dev_copy}/deploy/terraform/envs/dev/versions.tf" <<'PY'
import sys
p = sys.argv[1]
txt = open(p, encoding="utf-8").read().replace('backend "gcs" {}', 'backend "local" {}')
open(p, "w", encoding="utf-8").write(txt)
PY
  terraform -chdir="${dev_copy}/deploy/terraform/envs/dev" init -input=false >/dev/null
  local dev_dot="${dev_copy}/plan.dot"
  terraform -chdir="${dev_copy}/deploy/terraform/envs/dev" graph -type=plan > "$dev_dot"
  python3 - "$dev_dot" <<'PY'
import re, sys
from collections import defaultdict, deque

dot = open(sys.argv[1], encoding="utf-8").read()
edges = defaultdict(set)
for m in re.finditer(r'"([^"]+)"\s*->\s*"([^"]+)"', dot):
    edges[m.group(1)].add(m.group(2))

dst = "[root] module.gke.google_container_cluster.main (expand)"
sources = [
    "[root] module.gke_k8s.terraform_data.cluster (expand)",
    "[root] module.gke_k8s.kubernetes_namespace_v1.namespaces (expand)",
    "[root] module.gke_k8s.kubernetes_service_account_v1.workloads (expand)",
]

def reaches(start, goal):
    seen = {start}
    q = deque([start])
    while q:
        cur = q.popleft()
        if cur == goal:
            return True
        for nxt in edges.get(cur, ()):
            if nxt not in seen:
                seen.add(nxt)
                q.append(nxt)
    return False

for src in sources:
    if not reaches(src, dst):
        sys.exit(f"expected {src} to depend on {dst} for safe terraform destroy and cluster ForceNew replacement")
PY

  # 5. Explicit PROJECT, REGION, CLUSTER, and KUBE_INTERNAL_IP=1 pass through cleanly.
  mkdir -p "${envs_dir}/prod"
  : > "$log"
  env -u ENV -u PROJECT -u REGION -u CLUSTER -u GOOGLE_APPLICATION_CREDENTIALS -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    make -C "$ROOT" --no-print-directory kube ENV=prod PROJECT=prod-proj REGION=us-east1 CLUSTER=hugo-prod-gke KUBE_INTERNAL_IP=1 TF_ENVS_DIR="$envs_dir" >/dev/null
  assert_contains "$(cat "$log")" "container clusters get-credentials hugo-prod-gke --project prod-proj --region us-east1 --impersonate-service-account=hugo-installer@prod-proj.iam.gserviceaccount.com --internal-ip" "explicit kube args with internal-ip"
  env -u CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT KUBECONFIG="$kcfg" \
    EXPECTED_IMPERSONATE_SA="hugo-installer@prod-proj.iam.gserviceaccount.com" \
    "${fake_bin}/kubectl" get ns hugo >/dev/null

  # 6. Validation rejects missing ENV, unsafe CLUSTER, invalid KUBE_INTERNAL_IP, and mismatched backend.hcl before calling gcloud.
  : > "$log"
  local rc=0
  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    make -C "$ROOT" --no-print-directory kube TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected missing ENV to fail"

  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    CLUSTER='bad$(id)' make -C "$ROOT" --no-print-directory kube ENV=dev TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected unsafe CLUSTER to fail"

  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    make -C "$ROOT" --no-print-directory kube ENV=dev CLUSTER='BAD_CLUSTER;id' TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected invalid CLUSTER syntax to fail"

  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    make -C "$ROOT" --no-print-directory kube ENV=dev KUBE_INTERNAL_IP=yes TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected invalid KUBE_INTERNAL_IP to fail"

  mkdir -p "${envs_dir}/bad"
  cat > "${envs_dir}/bad/backend.hcl" <<'EOF'
bucket                      = "proj-alpha-hugo-tfstate"
prefix                      = "hugo/bad"
impersonate_service_account = "hugo-installer@proj-beta.iam.gserviceaccount.com"
EOF
  set +e
  env -u ENV -u PROJECT -u MAKEFLAGS -u MFLAGS -u MAKEOVERRIDES \
    PATH="${fake_bin}:$PATH" FAKE_GCLOUD_LOG="$log" KUBECONFIG="$kcfg" \
    make -C "$ROOT" --no-print-directory kube ENV=bad TF_ENVS_DIR="$envs_dir" >/dev/null 2>&1
  rc=$?
  set -e
  [ "$rc" -ne 0 ] || fail "expected mismatched backend.hcl bucket/SA to fail"

  assert_eq "$(wc -l < "$log" | tr -d '[:space:]')" "0" "gcloud must not be called on invalid inputs"
}

# AC-2: Given a workload or node uses the default compute service account, when the policy test runs,
# then it fails; and no Terraform module creates static service account keys.
test_AC2_policy_rejects_default_compute_sa_and_forbids_static_keys() {
  local work="${TMPDIR_BASE}/ac2"
  mkdir -p "${work}/deploy" "${work}/scripts/secrets"
  cp -R "$TF_DIR" "${work}/deploy/terraform"
  cp "${ROOT}/scripts/secrets/manifest.yaml" "${work}/scripts/secrets/manifest.yaml"
  find "${work}/deploy/terraform" -type d -name '.terraform' -prune -exec rm -rf {} +
  find "${work}/deploy/terraform/modules" -name '.terraform.lock.hcl' -delete

  # 1. Run all negative AC2 policy tests across modules/gke, modules/gke/k8s, and envs/dev.
  terraform -chdir="${work}/deploy/terraform/modules/gke" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/gke" test -filter=tests/gke.tftest.hcl >/dev/null

  terraform -chdir="${work}/deploy/terraform/modules/gke/k8s" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/gke/k8s" test -filter=tests/k8s.tftest.hcl >/dev/null

  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" test -filter=tests/dev.tftest.hcl >/dev/null

  # 2. Prove no static service account key resources exist anywhere in deploy/terraform.
  if grep -rn --include='*.tf' 'google_service_account_key' "$TF_DIR" >/dev/null 2>&1; then
    fail "static google_service_account_key resource is forbidden"
  fi

  # 3. Verify all 6 workload GSAs and least-privilege roles are declared in identity.tf.
  local id_tf
  id_tf="$(cat "${GKE_DIR}/identity.tf")"
  for w in api hub scheduler worker bifrost otel; do
    assert_contains "$id_tf" "${w} = {" "identity.tf workload spec ${w}"
  done
  assert_contains "$id_tf" "roles/iam.workloadIdentityUser" "Workload Identity IAM binding"
  assert_contains "$id_tf" "roles/cloudsql.client" "api/scheduler/worker Cloud SQL role"
  assert_contains "$id_tf" "roles/cloudkms.cryptoKeyEncrypterDecrypter" "KMS cryptoKey role"
  assert_contains "$id_tf" "roles/storage.objectAdmin" "bucket-scoped Storage role"
  assert_contains "$id_tf" "roles/aiplatform.user" "bifrost Vertex AI role"
  assert_contains "$id_tf" "roles/monitoring.metricWriter" "otel monitoring role"
  assert_contains "$id_tf" "roles/cloudtrace.agent" "otel trace role"
  assert_contains "$id_tf" "roles/logging.logWriter" "otel logging role"
}

# AC-3: From a clean checkout, `terraform fmt -check`, `init -backend=false`, `validate`,
# `terraform test` (foundation + gke + gke/k8s + dev), and `tflint --recursive` all exit 0.
test_AC3_clean_checkout_validate_fmt_tflint_and_native_tests() {
  local work="${TMPDIR_BASE}/ac3"
  mkdir -p "${work}/deploy" "${work}/scripts/secrets"
  cp -R "$TF_DIR" "${work}/deploy/terraform"
  cp "${ROOT}/scripts/secrets/manifest.yaml" "${work}/scripts/secrets/manifest.yaml"
  cp "${ROOT}/.tflint.hcl" "${work}/.tflint.hcl"

  find "${work}/deploy/terraform" -type d -name '.terraform' -prune -exec rm -rf {} +
  find "${work}/deploy/terraform/modules" -name '.terraform.lock.hcl' -delete

  terraform fmt -check -recursive "${work}/deploy/terraform"
  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" validate >/dev/null

  terraform -chdir="${work}/deploy/terraform/modules/foundation" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/foundation" test >/dev/null

  terraform -chdir="${work}/deploy/terraform/modules/gke" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/gke" test >/dev/null

  terraform -chdir="${work}/deploy/terraform/modules/gke/k8s" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/gke/k8s" test >/dev/null

  terraform -chdir="${work}/deploy/terraform/envs/dev" test >/dev/null

  (cd "$work" && tflint --recursive)
}

run_test test_AC1_make_kube_impersonates_installer_with_no_static_keys
run_test test_AC2_policy_rejects_default_compute_sa_and_forbids_static_keys
run_test test_AC3_clean_checkout_validate_fmt_tflint_and_native_tests

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
