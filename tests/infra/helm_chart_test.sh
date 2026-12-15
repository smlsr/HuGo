#!/usr/bin/env bash
# Automated test suite for INF-HELM (deploy/helm/hugo + scripts/cloud/values.sh).
# One named test function per acceptance criterion (AC1, AC2, AC3).
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CHART_DIR="$ROOT_DIR/deploy/helm/hugo"
VALUES_SCRIPT="$ROOT_DIR/scripts/cloud/values.sh"

TMP_DIR="$(mktemp -d)"
cleanup() {
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

PASS=0
FAIL=0

# Run each test in an isolated subshell outside `if` so `set -euo pipefail`
# stays active for every intermediate command inside the test body.
run_test() {
  local name="$1"
  shift
  local rc=0
  set +e
  (
    set -euo pipefail
    "$@"
  )
  rc=$?
  set -e
  if [ "$rc" -eq 0 ]; then
    echo "PASS: $name"
    PASS=$((PASS + 1))
  else
    echo "FAIL: $name (exit $rc)" >&2
    FAIL=$((FAIL + 1))
  fi
}

make_fixtures() {
  local dir="$1"
  mkdir -p "$dir"

  cat >"$dir/release.json" <<'JSON'
{
  "version": "0.1.0.42.1a2b3c4d5",
  "baseVersion": "0.1.0",
  "build": 42,
  "commit": "1a2b3c4d5e6f789012345678901234567890abcd",
  "shortHash": "1a2b3c4d5",
  "buildDate": "2026-12-11T00:00:00Z",
  "signed": true,
  "images": {
    "hugo-cloud": "us-central1-docker.pkg.dev/demo-proj/hugo/hugo-cloud@sha256:1111111111111111111111111111111111111111111111111111111111111111",
    "hugod": "us-central1-docker.pkg.dev/demo-proj/hugo/hugod@sha256:2222222222222222222222222222222222222222222222222222222222222222",
    "hugo-boxd": "us-central1-docker.pkg.dev/demo-proj/hugo/hugo-boxd@sha256:3333333333333333333333333333333333333333333333333333333333333333",
    "hugo-fakes": "us-central1-docker.pkg.dev/demo-proj/hugo/hugo-fakes@sha256:4444444444444444444444444444444444444444444444444444444444444444",
    "hugo-healthshim": "us-central1-docker.pkg.dev/demo-proj/hugo/hugo-healthshim@sha256:5555555555555555555555555555555555555555555555555555555555555555",
    "web": "us-central1-docker.pkg.dev/demo-proj/hugo/web@sha256:6666666666666666666666666666666666666666666666666666666666666666"
  }
}
JSON

  cat >"$dir/tf-outputs.json" <<'JSON'
{
  "artifact_registry_repository_url": {
    "sensitive": false,
    "type": "string",
    "value": "us-central1-docker.pkg.dev/demo-proj/hugo"
  },
  "kms_key_data_id": {
    "sensitive": false,
    "type": "string",
    "value": "projects/demo-proj/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/data"
  },
  "kms_key_tokens_id": {
    "sensitive": false,
    "type": "string",
    "value": "projects/demo-proj/locations/us-central1/keyRings/hugo-dev-keyring/cryptoKeys/tokens"
  },
  "sql_connection_name": {
    "sensitive": false,
    "type": "string",
    "value": "demo-proj:us-central1:hugo-dev-pg"
  },
  "sql_private_ip": {
    "sensitive": false,
    "type": "string",
    "value": "10.40.0.10"
  },
  "sql_database_name": {
    "sensitive": false,
    "type": "string",
    "value": "hugo"
  },
  "sql_database_user": {
    "sensitive": false,
    "type": "string",
    "value": "hugo"
  },
  "sql_user_password": {
    "sensitive": true,
    "type": "string",
    "value": "SUPER-SECRET-SQL-PASSWORD-NEVER-LEAK"
  },
  "redis_host": {
    "sensitive": false,
    "type": "string",
    "value": "10.40.0.20"
  },
  "redis_port": {
    "sensitive": false,
    "type": "number",
    "value": 6379
  },
  "redis_auth_string": {
    "sensitive": true,
    "type": "string",
    "value": "SUPER-SECRET-REDIS-AUTH-NEVER-LEAK"
  },
  "redis_server_ca_certs": {
    "sensitive": true,
    "type": "list",
    "value": ["-----BEGIN CERTIFICATE-----SECRET"]
  },
  "blobs_bucket_name": {
    "sensitive": false,
    "type": "string",
    "value": "demo-proj-dev-hugo-blobs"
  },
  "releases_bucket_name": {
    "sensitive": false,
    "type": "string",
    "value": "demo-proj-dev-hugo-releases"
  },
  "plugins_bucket_name": {
    "sensitive": false,
    "type": "string",
    "value": "demo-proj-dev-hugo-plugins"
  },
  "secret_ids": {
    "sensitive": false,
    "type": "object",
    "value": {
      "BIFROST_ADMIN_KEY": "hugo-bifrost-admin-key",
      "DATABASE_URL": "hugo-database-url",
      "REDIS_URL": "hugo-redis-url"
    }
  },
  "secret_names": {
    "sensitive": false,
    "type": "object",
    "value": {
      "BIFROST_ADMIN_KEY": "projects/demo-proj/secrets/hugo-bifrost-admin-key",
      "DATABASE_URL": "projects/demo-proj/secrets/hugo-database-url",
      "REDIS_URL": "projects/demo-proj/secrets/hugo-redis-url"
    }
  },
  "gke_cluster_location": {
    "sensitive": false,
    "type": "string",
    "value": "us-central1"
  },
  "gke_workload_identity_pool": {
    "sensitive": false,
    "type": "string",
    "value": "demo-proj.svc.id.goog"
  },
  "gke_namespaces": {
    "sensitive": false,
    "type": "list",
    "value": ["hugo", "hugo-system"]
  },
  "workload_identities": {
    "sensitive": false,
    "type": "object",
    "value": {
      "api": {
        "gsa_email": "hugo-dev-api@demo-proj.iam.gserviceaccount.com",
        "ksa_name": "hugo-cloud-api",
        "namespace": "hugo"
      },
      "hub": {
        "gsa_email": "hugo-dev-hub@demo-proj.iam.gserviceaccount.com",
        "ksa_name": "hugo-cloud-hub",
        "namespace": "hugo"
      },
      "scheduler": {
        "gsa_email": "hugo-dev-scheduler@demo-proj.iam.gserviceaccount.com",
        "ksa_name": "hugo-cloud-scheduler",
        "namespace": "hugo"
      },
      "worker": {
        "gsa_email": "hugo-dev-worker@demo-proj.iam.gserviceaccount.com",
        "ksa_name": "hugo-cloud-worker",
        "namespace": "hugo"
      },
      "bifrost": {
        "gsa_email": "hugo-dev-bifrost@demo-proj.iam.gserviceaccount.com",
        "ksa_name": "hugo-bifrost",
        "namespace": "hugo"
      },
      "otel": {
        "gsa_email": "hugo-dev-otel@demo-proj.iam.gserviceaccount.com",
        "ksa_name": "hugo-otel-collector",
        "namespace": "hugo-system"
      }
    }
  }
}
JSON
}

# AC-1: Given a release.json, when `helm template` runs with rendered values from
# scripts/cloud/values.sh, every container image is referenced by @sha256: digest,
# sensitive Terraform outputs never leak, output is deterministic, OTLP targets
# gRPC :4317, Bifrost fetches BIFROST_ADMIN_KEY via Workload Identity into an
# in-memory volume, and shared Postgres config_store works for multi-replica HA.
test_AC1_values_render_and_digest_only_manifests() {
  local work="$TMP_DIR/ac1"
  make_fixtures "$work"

  local out1="$work/values.dev.yaml"
  local out2="$work/values.dev.second.yaml"

  bash "$VALUES_SCRIPT" \
    --env dev \
    --release "$work/release.json" \
    --tf-outputs "$work/tf-outputs.json" \
    --chart "$CHART_DIR" \
    --out "$out1" >/dev/null

  bash "$VALUES_SCRIPT" \
    --env dev \
    --release "$work/release.json" \
    --tf-outputs "$work/tf-outputs.json" \
    --chart "$CHART_DIR" \
    --out "$out2" >/dev/null

  # Determinism check
  cmp -s "$out1" "$out2" || { echo "values.sh output is not deterministic" >&2; return 1; }

  # Secret non-leakage check
  if grep -Eq 'SUPER-SECRET-SQL-PASSWORD|SUPER-SECRET-REDIS-AUTH|BEGIN CERTIFICATE' "$out1"; then
    echo "sensitive Terraform output leaked into rendered values file" >&2
    return 1
  fi

  # Render with helm template and validate strictly with kubeconform
  local rendered="$work/rendered.yaml"
  helm template hugo "$CHART_DIR" -f "$out1" >"$rendered"
  kubeconform -strict -ignore-missing-schemas - <"$rendered" >/dev/null

  # Verify every rendered image uses @sha256:<64hex>, expected >=6 core Deployments,
  # matching Services, OTLP gRPC :4317, Workload Identity KSAs, Bifrost Secret
  # Manager initContainer + single-replica sqlite guard, non-root securityContext,
  # probes, and pre-install/pre-upgrade migrate Job running `hugo-cloud migrate up`.
  python3 - "$rendered" <<'PY'
import re
import sys

text = open(sys.argv[1], encoding="utf-8").read()
docs = [d.strip() for d in re.split(r"(?m)^---\s*$", text) if d.strip()]

DIGEST_RE = re.compile(r"^[a-zA-Z0-9._-]+(:[0-9]+)?(/[a-zA-Z0-9._-]+)+@sha256:[0-9a-f]{64}$")

deployments = set()
services = set()
jobs = set()
images = []

for doc in docs:
    km = re.search(r"(?m)^kind:\s*(\S+)", doc)
    nm = re.search(r"(?m)^metadata:\n(?:  .*\n)*?  name:\s*(\S+)", doc)
    if not km or not nm:
        continue
    kind, name = km.group(1), nm.group(1)
    if kind == "Deployment":
        deployments.add(name)
        if "runAsNonRoot: true" not in doc:
            sys.exit(f"Deployment {name} missing runAsNonRoot: true")
        if "livenessProbe:" not in doc or "readinessProbe:" not in doc:
            sys.exit(f"Deployment {name} missing livenessProbe/readinessProbe")
        if "requests:" not in doc or "limits:" not in doc:
            sys.exit(f"Deployment {name} missing resources requests/limits")
    elif kind == "Service":
        services.add(name)
    elif kind == "Job":
        jobs.add(name)
        if '"helm.sh/hook": pre-install,pre-upgrade' not in doc:
            sys.exit(f"Job {name} missing pre-install,pre-upgrade hook annotation")
        if "- migrate\n            - up" not in doc:
            sys.exit(f"Job {name} missing args [migrate, up]")
        if "/usr/local/bin/hugo-cloud" not in doc:
            sys.exit(f"Job {name} missing hugo-cloud command")

    for m in re.finditer(r'(?m)^\s*image:\s*"?([^"\s]+)"?\s*$', doc):
        images.append((kind, name, m.group(1)))

expected_deployments = {
    "hugo-cloud-api",
    "hugo-cloud-hub",
    "hugo-cloud-scheduler",
    "hugo-cloud-worker",
    "hugo-web",
    "hugo-bifrost",
}
if not expected_deployments.issubset(deployments):
    sys.exit(f"missing core Deployments {sorted(expected_deployments - deployments)} (got {sorted(deployments)})")
if not expected_deployments.issubset(services):
    sys.exit(f"missing core Services {sorted(expected_deployments - services)} (got {sorted(services)})")
if "hugo-cloud-migrate" not in jobs:
    sys.exit(f"missing Job hugo-cloud-migrate (got {sorted(jobs)})")

# 4 cloud roles + web + bifrost + bifrost healthshim + migrate (+ optional initContainer/otel) >= 8
if len(images) < 8:
    sys.exit(f"expected at least 8 container images across core workloads, got {len(images)}: {images}")

for kind, name, img in images:
    if not DIGEST_RE.match(img):
        sys.exit(f"{kind}/{name} image is not pinned strictly by @sha256: digest: {img}")

# Confirm release.json digests were wired into the rendered manifests
expected_digests = [
    "sha256:1111111111111111111111111111111111111111111111111111111111111111",
    "sha256:5555555555555555555555555555555555555555555555555555555555555555",
    "sha256:6666666666666666666666666666666666666666666666666666666666666666",
]
for d in expected_digests:
    if d not in text:
        sys.exit(f"expected digest {d} missing from rendered manifests")

# Verify OTLP gRPC (:4317) matches internal/telemetry/setup.go
if 'OTEL_EXPORTER_OTLP_ENDPOINT: "http://hugo-otel-collector.hugo-system.svc.cluster.local:4317"' not in text:
    sys.exit("expected OTEL_EXPORTER_OTLP_ENDPOINT targeting gRPC :4317")
if 'OTEL_EXPORTER_OTLP_PROTOCOL: "grpc"' not in text:
    sys.exit("expected OTEL_EXPORTER_OTLP_PROTOCOL=grpc")
if 'OTEL_EXPORTER_OTLP_INSECURE: "true"' not in text:
    sys.exit("expected OTEL_EXPORTER_OTLP_INSECURE=true")

# Confirm dev config values
if 'HEALTH_PUBLIC_DETAIL: "true"' not in text:
    sys.exit("expected HEALTH_PUBLIC_DETAIL=true in dev")
if 'CLOUD_SQL_CONNECTION_NAME: "demo-proj:us-central1:hugo-dev-pg"' not in text:
    sys.exit("expected CLOUD_SQL_CONNECTION_NAME from terraform outputs")
if 'HUGO_RELEASE_VERSION: "0.1.0.42.1a2b3c4d5"' not in text:
    sys.exit("expected HUGO_RELEASE_VERSION from release.json")

# Verify Workload Identity KSAs, Bifrost secret initContainer, and single-replica sqlite safety
ksa_checks = {
    "hugo-cloud-api": 'serviceAccountName: "hugo-cloud-api"',
    "hugo-cloud-hub": 'serviceAccountName: "hugo-cloud-hub"',
    "hugo-cloud-scheduler": 'serviceAccountName: "hugo-cloud-scheduler"',
    "hugo-cloud-worker": 'serviceAccountName: "hugo-cloud-worker"',
    "hugo-bifrost": 'serviceAccountName: "hugo-bifrost"',
}
for doc in docs:
    km = re.search(r"(?m)^kind:\s*(\S+)", doc)
    nm = re.search(r"(?m)^metadata:\n(?:  .*\n)*?  name:\s*(\S+)", doc)
    if not km or not nm:
        continue
    kind, name = km.group(1), nm.group(1)
    if kind == "Deployment" and name in ksa_checks:
        if ksa_checks[name] not in doc:
            sys.exit(f"Deployment {name} missing {ksa_checks[name]}")
    if kind == "Deployment" and name == "hugo-web":
        if "automountServiceAccountToken: false" not in doc:
            sys.exit("Deployment hugo-web missing automountServiceAccountToken: false")
    if kind == "Deployment" and name == "hugo-bifrost":
        if 'value: "127.0.0.1"' not in doc or "wget -q -O /dev/null http://127.0.0.1:8081/health" not in doc:
            sys.exit("Deployment hugo-bifrost must bind 127.0.0.1 and use loopback exec probe")
        if "replicas: 1" not in doc or "type: Recreate" not in doc:
            sys.exit("Deployment hugo-bifrost must use replicas: 1 and Recreate strategy when configStore.type is sqlite")
        if "name: fetch-bifrost-secrets" not in doc:
            sys.exit("Deployment hugo-bifrost missing Workload Identity fetch-bifrost-secrets initContainer")
        if "medium: Memory" not in doc or "/run/hugo-secrets/bifrost.env" not in doc:
            sys.exit("Deployment hugo-bifrost missing in-memory /run/hugo-secrets/bifrost.env wiring")
        if 'value: "projects/demo-proj/secrets/hugo-bifrost-admin-key"' not in doc:
            sys.exit("Deployment hugo-bifrost initContainer missing BIFROST_ADMIN_KEY secret resource name")
    if kind == "Job" and name == "hugo-cloud-migrate":
        if 'serviceAccountName: "hugo-cloud-api"' not in doc:
            sys.exit("Job hugo-cloud-migrate missing serviceAccountName hugo-cloud-api")
        if "configMapRef:" in doc:
            sys.exit("Job hugo-cloud-migrate must not depend on ConfigMap/hugo-config during pre-install")
        if "hugo-database-url" not in doc:
            sys.exit("Job hugo-cloud-migrate missing HUGO_SECRET_IDS_JSON entries")
PY

  # Verify multi-replica Bifrost with shared Postgres config_store (when BIFROST_DB_PASSWORD is provided)
  python3 - "$work/tf-outputs.json" "$work/tf-outputs-pg.json" <<'PY'
import json, sys
d = json.load(open(sys.argv[1], encoding="utf-8"))
d["secret_ids"]["value"]["BIFROST_DB_PASSWORD"] = "hugo-bifrost-db-password"
d["secret_names"]["value"]["BIFROST_DB_PASSWORD"] = "projects/demo-proj/secrets/hugo-bifrost-db-password"
with open(sys.argv[2], "w", encoding="utf-8") as fh:
    json.dump(d, fh)
PY
  local pg_out="$work/values.pg.yaml"
  local pg_rendered="$work/rendered-pg.yaml"
  bash "$VALUES_SCRIPT" \
    --env dev \
    --release "$work/release.json" \
    --tf-outputs "$work/tf-outputs-pg.json" \
    --chart "$CHART_DIR" \
    --out "$pg_out" >/dev/null
  helm template hugo "$CHART_DIR" -f "$pg_out" >"$pg_rendered"
  kubeconform -strict -ignore-missing-schemas - <"$pg_rendered" >/dev/null
  python3 - "$pg_rendered" <<'PY'
import sys
text = open(sys.argv[1], encoding="utf-8").read()
for needle in (
    '"config_store"',
    '"type": "postgres"',
    '"host": "10.40.0.10"',
    '"port": "5432"',
    '"user": "hugo"',
    '"password": "env.BIFROST_DB_PASSWORD"',
    '"db_name": "hugo"',
    '"ssl_mode": "require"',
    'name: BIFROST_DB_PASSWORD_SECRET',
    'value: "projects/demo-proj/secrets/hugo-bifrost-db-password"',
):
    if needle not in text:
        sys.exit(f"Postgres Bifrost manifest missing expected content: {needle}")
PY

  # Verify prod sets healthPublicDetail: false
  local prod_out="$work/values.prod.yaml"
  bash "$VALUES_SCRIPT" \
    --env prod \
    --release "$work/release.json" \
    --tf-outputs "$work/tf-outputs.json" \
    --chart "$CHART_DIR" \
    --out "$prod_out" >/dev/null
  grep -q 'healthPublicDetail: false' "$prod_out" || {
    echo "expected healthPublicDetail: false for prod" >&2
    return 1
  }

  # Verify terraform CLI invocation path (without --tf-outputs) using a stub binary
  local tf_dir="$work/tf-env"
  mkdir -p "$tf_dir"
  cat >"$work/fake-terraform" <<EOF
#!/usr/bin/env bash
set -euo pipefail
cat "$work/tf-outputs.json"
EOF
  chmod +x "$work/fake-terraform"
  local live_out="$work/values.live.yaml"
  TERRAFORM_BIN="$work/fake-terraform" bash "$VALUES_SCRIPT" \
    --env dev \
    --tf-dir "$tf_dir" \
    --release "$work/release.json" \
    --chart "$CHART_DIR" \
    --out "$live_out" >/dev/null
  cmp -s "$out1" "$live_out" || {
    echo "values.sh output differed between --tf-outputs and TERRAFORM_BIN invocation" >&2
    return 1
  }

  # Verify failing terraform invocation never leaks stdout secrets
  cat >"$work/failing-terraform" <<'EOF'
#!/usr/bin/env bash
echo "SUPER-SECRET-LEAK-ON-FAILURE"
echo "SUPER-SECRET-STDERR-LEAK" >&2
exit 1
EOF
  chmod +x "$work/failing-terraform"
  local fail_log="$work/fail.log"
  if TERRAFORM_BIN="$work/failing-terraform" bash "$VALUES_SCRIPT" \
    --env dev \
    --tf-dir "$tf_dir" \
    --release "$work/release.json" \
    --chart "$CHART_DIR" \
    --out "$work/fail-out.yaml" >"$fail_log" 2>&1; then
    echo "values.sh unexpectedly succeeded when terraform failed" >&2
    return 1
  fi
  if grep -Eq 'SUPER-SECRET-LEAK' "$fail_log"; then
    echo "values.sh leaked terraform output on failure" >&2
    return 1
  fi
}

# AC-2: Given a values file with an image tag instead of a digest (or missing
# resources, or multi-replica sqlite Bifrost), when helm lint runs, then it fails
# on the schema or template guards. Also verify values.sh refuses tagged images.
test_AC2_schema_rejects_image_tags_and_missing_resources() {
  local work="$TMP_DIR/ac2"
  make_fixtures "$work"

  # 1. Tag instead of digest on images.hugoCloud
  cat >"$work/tag-latest.yaml" <<'YAML'
images:
  hugoCloud: "us-central1-docker.pkg.dev/demo-proj/hugo/hugo-cloud:latest"
YAML
  if helm lint "$CHART_DIR" -f "$work/tag-latest.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted :latest image tag" >&2
    return 1
  fi

  # 2. Version tag instead of digest on images.web
  cat >"$work/tag-semver.yaml" <<'YAML'
images:
  web: "us-central1-docker.pkg.dev/demo-proj/hugo/web:0.1.0"
YAML
  if helm lint "$CHART_DIR" -f "$work/tag-semver.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted :0.1.0 image tag" >&2
    return 1
  fi

  # 3. Tag + digest hybrid on workload image override
  cat >"$work/tag-override.yaml" <<'YAML'
workloads:
  worker:
    image: "us-central1-docker.pkg.dev/demo-proj/hugo/hugo-cloud:0.1.0@sha256:1111111111111111111111111111111111111111111111111111111111111111"
YAML
  if helm lint "$CHART_DIR" -f "$work/tag-override.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted tag+digest hybrid on workloads.worker.image" >&2
    return 1
  fi

  # 4. Missing resources on a workload (null removes key during Helm merge)
  cat >"$work/missing-resources.yaml" <<'YAML'
workloads:
  api:
    resources: null
YAML
  if helm lint "$CHART_DIR" -f "$work/missing-resources.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted missing workloads.api.resources" >&2
    return 1
  fi

  # 5. Missing resources.limits.memory on a workload
  cat >"$work/missing-limit-mem.yaml" <<'YAML'
workloads:
  web:
    resources:
      limits:
        memory: null
YAML
  if helm lint "$CHART_DIR" -f "$work/missing-limit-mem.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted missing workloads.web.resources.limits.memory" >&2
    return 1
  fi

  # 6. Missing migrate.resources
  cat >"$work/missing-migrate-resources.yaml" <<'YAML'
migrate:
  resources: null
YAML
  if helm lint "$CHART_DIR" -f "$work/missing-migrate-resources.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted missing migrate.resources" >&2
    return 1
  fi

  # 6b. Tag on images.bifrost, missing bifrost shimResources, and multi-replica sqlite Bifrost
  cat >"$work/tag-bifrost.yaml" <<'YAML'
images:
  bifrost: "maximhq/bifrost:v2.9.0"
YAML
  if helm lint "$CHART_DIR" -f "$work/tag-bifrost.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted tagged images.bifrost" >&2
    return 1
  fi
  cat >"$work/missing-shim-resources.yaml" <<'YAML'
workloads:
  bifrost:
    shimResources: null
YAML
  if helm lint "$CHART_DIR" -f "$work/missing-shim-resources.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted missing workloads.bifrost.shimResources" >&2
    return 1
  fi
  cat >"$work/bifrost-multi-sqlite.yaml" <<'YAML'
workloads:
  bifrost:
    replicas: 2
    configStore:
      type: sqlite
YAML
  if helm lint "$CHART_DIR" -f "$work/bifrost-multi-sqlite.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted replicas: 2 with pod-local sqlite configStore" >&2
    return 1
  fi

  # 6c. Tag-only otel.image (empty digest) rejected by values.schema.json
  cat >"$work/otel-no-digest.yaml" <<'YAML'
otel:
  image:
    tag: "0.1.0.0.dev"
    digest: ""
YAML
  if helm lint "$CHART_DIR" -f "$work/otel-no-digest.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted tag-only otel.image without sha256 digest" >&2
    return 1
  fi

  # 7. scripts/cloud/values.sh refuses tagged image in release.json, bad version, or tagged --bifrost-image
  sed 's/@sha256:1111111111111111111111111111111111111111111111111111111111111111/:0.1.0/' \
    "$work/release.json" >"$work/bad-release.json"
  if bash "$VALUES_SCRIPT" \
    --env dev \
    --release "$work/bad-release.json" \
    --tf-outputs "$work/tf-outputs.json" \
    --chart "$CHART_DIR" \
    --out "$work/should-not-exist.yaml" >/dev/null 2>&1; then
    echo "values.sh unexpectedly accepted tagged image in release.json" >&2
    return 1
  fi
  if [ -e "$work/should-not-exist.yaml" ]; then
    echo "values.sh wrote output file despite failing validation" >&2
    return 1
  fi

  sed 's/"0.1.0.42.1a2b3c4d5"/"0.1.0.42.dev"/' "$work/release.json" >"$work/bad-ver-release.json"
  if bash "$VALUES_SCRIPT" \
    --env dev \
    --release "$work/bad-ver-release.json" \
    --tf-outputs "$work/tf-outputs.json" \
    --chart "$CHART_DIR" \
    --out "$work/should-not-exist-ver.yaml" >/dev/null 2>&1; then
    echo "values.sh unexpectedly accepted non-9-hex version in release.json" >&2
    return 1
  fi

  if bash "$VALUES_SCRIPT" \
    --env dev \
    --release "$work/release.json" \
    --tf-outputs "$work/tf-outputs.json" \
    --chart "$CHART_DIR" \
    --bifrost-image "maximhq/bifrost:v2.9.0" \
    --out "$work/should-not-exist-bf.yaml" >/dev/null 2>&1; then
    echo "values.sh unexpectedly accepted tagged --bifrost-image" >&2
    return 1
  fi

  # 8. Sibling chart composability: edge: and otel: top-level values pass schema
  cat >"$work/sibling-compose.yaml" <<'YAML'
edge:
  enabled: true
  gatewayName: hugo-edge
  domain: dev.hugo.example.com
otel:
  enabled: true
  replicas: 2
  serviceAccountName: hugo-otel-collector
YAML
  helm lint "$CHART_DIR" -f "$work/sibling-compose.yaml" >/dev/null
}

# AC-3: From a clean checkout, `helm lint deploy/helm/hugo && helm template
# deploy/helm/hugo | kubeconform -strict -ignore-missing-schemas -` exits 0.
test_AC3_clean_checkout_lint_and_kubeconform() {
  (
    cd "$ROOT_DIR"
    helm lint deploy/helm/hugo >/dev/null
    helm template deploy/helm/hugo | kubeconform -strict -ignore-missing-schemas - >/dev/null
  )
}

# AC-4 (CR-052): Every Go container sets a valid Go IEC byte-suffix GOMEMLIMIT
# (rejecting Kubernetes Mi suffixes without trailing B), and hugo-web disables
# nginx access logging on /healthz while preserving version headers and / logs.
test_AC4_cr052_gomemlimit_and_web_healthz_access_log_off() {
  local work="$TMP_DIR/ac4-cr052"
  mkdir -p "$work"

  helm template hugo "$CHART_DIR" >"$work/rendered.yaml"

  python3 - "$work/rendered.yaml" <<'PY'
import re, sys, yaml

docs = [d for d in yaml.safe_load_all(open(sys.argv[1])) if d]
want = {
    "hugo-cloud-api": "850MiB",
    "hugo-cloud-hub": "850MiB",
    "hugo-cloud-scheduler": "425MiB",
    "hugo-cloud-worker": "850MiB",
    "hugo-cloud-migrate": "850MiB",
    "hugo-healthshim": "100MiB",
    "bifrost": "850MiB",
    "hugo-otel-collector": "800MiB",
}
valid_re = re.compile(r"^[1-9][0-9]*(B|KiB|MiB|GiB|TiB)$")
seen = {}
for doc in docs:
    if doc.get("kind") not in ("Deployment", "Job"):
        continue
    containers = doc["spec"]["template"]["spec"].get("containers", [])
    for c in containers:
        name = c["name"]
        env_map = {e["name"]: e.get("value") for e in c.get("env", [])}
        if name == "hugo-web":
            assert "GOMEMLIMIT" not in env_map, "nginx hugo-web must not set GOMEMLIMIT"
            continue
        if name in want:
            val = env_map.get("GOMEMLIMIT", "")
            assert valid_re.match(val or ""), f"{name} invalid GOMEMLIMIT={val!r}"
            assert val == want[name], f"{name} GOMEMLIMIT={val!r}, want {want[name]!r}"
            seen[name] = val

assert set(seen) == set(want), f"missing Go containers: {set(want) - set(seen)}"
PY

  # Kubernetes-style "850Mi" (missing trailing B) MUST be rejected by schema & template guard.
  cat >"$work/bad-gomemlimit-api.yaml" <<'YAML'
workloads:
  api:
    goMemLimit: "850Mi"
YAML
  if helm lint "$CHART_DIR" -f "$work/bad-gomemlimit-api.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted invalid Go GOMEMLIMIT '850Mi' on workloads.api" >&2
    return 1
  fi

  cat >"$work/bad-gomemlimit-otel.yaml" <<'YAML'
otel:
  goMemLimit: "800Mi"
YAML
  if helm lint "$CHART_DIR" -f "$work/bad-gomemlimit-otel.yaml" >/dev/null 2>&1; then
    echo "helm lint unexpectedly accepted invalid Go GOMEMLIMIT '800Mi' on otel" >&2
    return 1
  fi

  # P3: deploy/docker/web-entrypoint.sh silences nginx access logs on /healthz only.
  python3 - "$ROOT_DIR/deploy/docker/web-entrypoint.sh" <<'PY'
import re, sys

text = open(sys.argv[1]).read()
m = re.search(r"location = /healthz \{(.*?)\n    \}", text, re.S)
assert m, "missing location = /healthz block in web-entrypoint.sh"
healthz_block = m.group(1)
assert "access_log off;" in healthz_block, "missing access_log off; in location = /healthz"
assert "X-Hugo-Version" in healthz_block, "missing X-Hugo-Version in location = /healthz"
assert "X-Hugo-Commit" in healthz_block, "missing X-Hugo-Commit in location = /healthz"
assert 'Cache-Control "no-store"' in healthz_block, "missing Cache-Control no-store in location = /healthz"

m_root = re.search(r"location / \{(.*?)\n    \}", text, re.S)
assert m_root, "missing location / block in web-entrypoint.sh"
assert "access_log off;" not in m_root.group(1), "location / must keep normal access logging enabled"
PY
}

run_test "AC1: values.sh renders deterministic secret-free values and digest-only manifests" \
  test_AC1_values_render_and_digest_only_manifests
run_test "AC2: values.schema.json rejects image tags and missing resources (and composes with edge/otel)" \
  test_AC2_schema_rejects_image_tags_and_missing_resources
run_test "AC3: clean checkout helm lint && helm template | kubeconform -strict -ignore-missing-schemas - exits 0" \
  test_AC3_clean_checkout_lint_and_kubeconform
run_test "AC4: CR-052 Go GOMEMLIMIT defaults/validation and hugo-web /healthz access_log off" \
  test_AC4_cr052_gomemlimit_and_web_healthz_access_log_off

echo "Summary: $PASS passed, $FAIL failed"
[ "$FAIL" -eq 0 ]
