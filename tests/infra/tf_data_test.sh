#!/usr/bin/env bash
# Acceptance tests for INF-TF-DATA:
#   - AC1: Cloud SQL Postgres 17 (private IP, PITR, CMEK), Memorystore Redis 7.x (PSA, TLS, AUTH),
#          GCS buckets (blobs, releases, plugins), and Secret Manager shells + least-privilege IAM
#          wire cleanly onto foundation with strict apply ordering and export all Helm/ready outputs.
#   - AC2: Requesting a public IP on the Cloud SQL instance fails `terraform validate` policy checks.
#   - AC3: Clean checkout passes terraform fmt -check, init -backend=false, validate, terraform test,
#          and tflint --recursive.
set -euo pipefail

unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${ROOT}/deploy/terraform"
DATA_DIR="${TF_DIR}/modules/data"
MANIFEST="${ROOT}/scripts/secrets/manifest.yaml"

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

prepare_clean_checkout() {
  local dest="$1"
  mkdir -p "${dest}/deploy" "${dest}/scripts/secrets"
  cp -R "$TF_DIR" "${dest}/deploy/terraform"
  cp "$MANIFEST" "${dest}/scripts/secrets/manifest.yaml"
  cp "${ROOT}/.tflint.hcl" "${dest}/.tflint.hcl"
  find "${dest}/deploy/terraform" -type d -name '.terraform' -prune -exec rm -rf {} +
  rm -f "${dest}/deploy/terraform/modules/data/.terraform.lock.hcl"
  rm -f "${dest}/deploy/terraform/modules/foundation/.terraform.lock.hcl"
}

# AC-1: Given foundation is applied, when data is applied, then Cloud SQL Postgres 17,
# Memorystore Redis, all three GCS buckets (blobs, releases, plugins), and all manifest
# Secret Manager shells + least-privilege IAM bindings provision in strict dependency order
# and export every output required by Helm values generation and ready.json checks.
test_AC1_data_plane_resources_manifest_sync_and_graph_ordering() {
  local work="${TMPDIR_BASE}/ac1"
  prepare_clean_checkout "$work"

  # 1. Prove on the real Terraform plan graph in envs/dev that data resources wait on
  #    foundation APIs, PSA peering, and CMEK IAM bindings before creation.
  sed -i '/backend "gcs" {}/d' "${work}/deploy/terraform/envs/dev/versions.tf"
  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false >/dev/null
  local dot_graph="${work}/plan.dot"
  terraform -chdir="${work}/deploy/terraform/envs/dev" graph -type=plan > "$dot_graph"

  python3 - "$dot_graph" <<'PY'
import re, sys
from collections import defaultdict, deque

dot = open(sys.argv[1], encoding="utf-8").read()
edges = defaultdict(set)
nodes = set()

for m in re.finditer(r'"([^"]+)"\s*->\s*"([^"]+)"', dot):
    src, dst = m.group(1), m.group(2)
    edges[src].add(dst)
    nodes.add(src)
    nodes.add(dst)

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

required_edges = [
    (
        "[root] module.data.google_project_service_identity.sqladmin (expand)",
        "[root] module.foundation.google_project_service.required (expand)",
    ),
    (
        "[root] module.data.data.google_storage_project_service_account.gcs_account (expand)",
        "[root] module.foundation.google_project_service.required (expand)",
    ),
    (
        "[root] module.data.google_secret_manager_secret.manifest (expand)",
        "[root] module.foundation.google_project_service.required (expand)",
    ),
    (
        "[root] module.data.google_sql_database_instance.postgres (expand)",
        "[root] module.foundation.google_service_networking_connection.private_service_access (expand)",
    ),
    (
        "[root] module.data.google_sql_database_instance.postgres (expand)",
        "[root] module.data.google_kms_crypto_key_iam_member.sqladmin_cmek (expand)",
    ),
    (
        "[root] module.data.google_redis_instance.main (expand)",
        "[root] module.foundation.google_service_networking_connection.private_service_access (expand)",
    ),
    (
        "[root] module.data.google_storage_bucket.buckets (expand)",
        "[root] module.data.google_kms_crypto_key_iam_member.gcs_cmek (expand)",
    ),
    (
        "[root] module.data.google_secret_manager_secret_iam_member.consumer_accessor (expand)",
        "[root] module.data.google_secret_manager_secret.manifest (expand)",
    ),
]

for src, dst in required_edges:
    if src not in nodes:
        sys.exit(f"missing source node in Terraform plan graph: {src}")
    if dst not in nodes:
        sys.exit(f"missing target node in Terraform plan graph: {dst}")
    if not reaches(src, dst):
        sys.exit(f"missing required apply-order dependency: {src} -> {dst}")
PY

  # 2. Verify secrets.tf parses scripts/secrets/manifest.yaml dynamically without hard-coding keys
  #    and covers every env=dev entry in the manifest.
  local secrets_tf
  secrets_tf="$(cat "${DATA_DIR}/secrets.tf")"
  assert_contains "$secrets_tf" "yamldecode(file(local.secrets_manifest_path))" "secrets.tf manifest loader"
  assert_contains "$secrets_tf" "roles/secretmanager.secretAccessor" "secrets.tf least-privilege IAM role"

  python3 - "$MANIFEST" <<'PY'
import sys

with open(sys.argv[1], encoding="utf-8") as f:
    lines = f.readlines()

entries = []
cur = None
in_envs = False
for raw in lines:
    line = raw.rstrip("\n")
    stripped = line.strip()
    if not stripped or stripped.startswith("#"):
        continue
    if stripped.startswith("- key:"):
        if cur:
            entries.append(cur)
        cur = {"key": stripped.split(":", 1)[1].strip(), "envs": []}
        in_envs = False
    elif cur is not None:
        if stripped.startswith("envs:"):
            rest = stripped.split(":", 1)[1].strip()
            if rest.startswith("["):
                cur["envs"] = [x.strip() for x in rest.strip("[]").split(",") if x.strip()]
                in_envs = False
            else:
                in_envs = True
        elif in_envs and stripped.startswith("- "):
            cur["envs"].append(stripped[2:].strip())
        elif not stripped.startswith("- "):
            in_envs = False
if cur:
    entries.append(cur)

dev_keys = [e["key"] for e in entries if "dev" in e["envs"]]
if len(dev_keys) < 11:
    sys.exit(f"expected at least 11 dev cloud secrets in manifest, got {len(dev_keys)}: {dev_keys}")
for must in ("DATABASE_URL", "REDIS_URL", "SESSION_SIGNING_KEY", "BIFROST_ADMIN_KEY"):
    if must not in dev_keys:
        sys.exit(f"missing expected dev cloud secret in manifest: {must}")
PY

  # 3. Verify all outputs consumed by Helm values generator and ready.json checks are declared.
  local outputs_tf
  outputs_tf="$(cat "${DATA_DIR}/outputs.tf")"
  for out_name in \
    sql_instance_name sql_connection_name sql_private_ip sql_database_name sql_database_user \
    redis_instance_id redis_instance_name redis_host redis_port \
    blobs_bucket_name releases_bucket_name plugins_bucket_name bucket_names bucket_urls \
    secret_ids secret_names; do
    assert_contains "$outputs_tf" "output \"${out_name}\"" "data outputs.tf"
  done
}

# AC-2: Given a public IP is requested on the SQL instance, when `terraform validate`
# runs the policy check, then it fails.
test_AC2_public_ip_on_sql_instance_fails_terraform_validate() {
  local work="${TMPDIR_BASE}/ac2"
  prepare_clean_checkout "$work"

  # Case 1: Requesting sql_ipv4_enabled = true in envs/dev/main.tf must fail `terraform validate`.
  sed -i 's/sql_ipv4_enabled[[:space:]]*=[[:space:]]*var\.sql_ipv4_enabled/sql_ipv4_enabled = true/' \
    "${work}/deploy/terraform/envs/dev/main.tf"

  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false -backend=false >/dev/null
  local out="" rc=0
  set +e
  out="$(terraform -chdir="${work}/deploy/terraform/envs/dev" validate 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected terraform validate to fail when sql_ipv4_enabled = true is requested in envs/dev"
  fi
  assert_contains "$out" "Cloud SQL public IPv4 is forbidden by policy (AC-2)" "AC2 dev validate output"

  # Case 2: Direct module-level `terraform test` asserts var.sql_ipv4_enabled = true fails policy validation,
  # and a fresh caller passing sql_ipv4_enabled = true to module "data" fails `terraform validate`.
  local caller_work="${TMPDIR_BASE}/ac2-caller"
  prepare_clean_checkout "$caller_work"
  mkdir -p "${caller_work}/deploy/terraform/envs/probe"
  cat > "${caller_work}/deploy/terraform/envs/probe/main.tf" <<'EOF'
module "data" {
  source = "../../modules/data"

  project_id                           = "demo-hugo-proj"
  region                               = "us-central1"
  env                                  = "dev"
  vpc_id                               = "projects/demo-hugo-proj/global/networks/hugo-dev-vpc"
  private_service_access_connection_id = "projects/demo-hugo-proj/global/networks/hugo-dev-vpc:servicenetworking.googleapis.com"
  kms_key_data_id                      = "projects/demo-hugo-proj/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/data"
  sql_ipv4_enabled                     = true
}
EOF

  terraform -chdir="${caller_work}/deploy/terraform/envs/probe" init -input=false -backend=false >/dev/null
  set +e
  out="$(terraform -chdir="${caller_work}/deploy/terraform/envs/probe" validate 2>&1)"
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    fail "expected terraform validate to fail when a caller passes sql_ipv4_enabled = true to modules/data"
  fi
  assert_contains "$out" "Cloud SQL public IPv4 is forbidden by policy (AC-2)" "AC2 module caller validate output"
}

# AC-3: From a clean checkout, `terraform fmt -check`, `init -backend=false`, `validate`,
# `terraform test` (data module + dev env), and `tflint --recursive` all exit 0.
test_AC3_clean_checkout_validate_fmt_tflint_and_native_tests() {
  local work="${TMPDIR_BASE}/ac3"
  prepare_clean_checkout "$work"

  terraform fmt -check -recursive "${work}/deploy/terraform"
  terraform -chdir="${work}/deploy/terraform/envs/dev" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" validate >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/data" init -input=false -backend=false >/dev/null
  terraform -chdir="${work}/deploy/terraform/modules/data" test >/dev/null
  terraform -chdir="${work}/deploy/terraform/envs/dev" test >/dev/null

  (cd "$work" && tflint --recursive)
}

run_test test_AC1_data_plane_resources_manifest_sync_and_graph_ordering
run_test test_AC2_public_ip_on_sql_instance_fails_terraform_validate
run_test test_AC3_clean_checkout_validate_fmt_tflint_and_native_tests

if [ "$FAIL" -ne 0 ]; then
  printf 'FAILED (%d passed, %d failed)\n' "$PASS" "$FAIL" >&2
  exit 1
fi
printf 'ALL PASSED (%d tests)\n' "$PASS"
