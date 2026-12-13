#!/usr/bin/env bash
# Deterministically render deploy/helm/hugo values.<env>.yaml from Terraform
# outputs and INF-IMAGES release.json, enforcing @sha256: image digests and
# excluding all sensitive Terraform outputs.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/cloud/values.sh --env <env> --release <release.json> [options]

Options:
  --env <env>              Target environment (e.g. dev, ci, qa, staging, uat, prod) [required]
  --release <file>         Path to dist/release.json from INF-IMAGES [required]
  --tf-outputs <file>      Path to JSON produced by `terraform output -json`
                           (if omitted, runs `terraform -chdir=<tf-dir> output -json`)
  --tf-dir <dir>           Terraform environment directory (default: deploy/terraform/envs/<env>)
  --out <file>             Output values file path (default: values.<env>.yaml)
  --chart <dir>            Helm chart directory (default: deploy/helm/hugo)
  --bifrost-image <ref>    Override Bifrost upstream image (must include @sha256:<64hex>)
  --site-domain <host>     Public site hostname (default: Terraform output site_domain / edge_domain);
                           must match the hostname Terraform issued the edge certificate for
  --no-validate            Skip helm lint / helm template | kubeconform validation
  -h, --help               Show this help text
EOF
}

ENV_NAME=""
RELEASE_FILE=""
TF_OUTPUTS_FILE=""
TF_DIR=""
OUT_FILE=""
CHART_DIR="deploy/helm/hugo"
BIFROST_IMAGE=""
SITE_DOMAIN_ARG=""
VALIDATE=1

while [ $# -gt 0 ]; do
  case "$1" in
    --env)
      [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --release)
      [ $# -ge 2 ] || { echo "error: --release requires a value" >&2; exit 2; }
      RELEASE_FILE="$2"
      shift 2
      ;;
    --tf-outputs)
      [ $# -ge 2 ] || { echo "error: --tf-outputs requires a value" >&2; exit 2; }
      TF_OUTPUTS_FILE="$2"
      shift 2
      ;;
    --tf-dir)
      [ $# -ge 2 ] || { echo "error: --tf-dir requires a value" >&2; exit 2; }
      TF_DIR="$2"
      shift 2
      ;;
    --out)
      [ $# -ge 2 ] || { echo "error: --out requires a value" >&2; exit 2; }
      OUT_FILE="$2"
      shift 2
      ;;
    --chart)
      [ $# -ge 2 ] || { echo "error: --chart requires a value" >&2; exit 2; }
      CHART_DIR="$2"
      shift 2
      ;;
    --bifrost-image)
      [ $# -ge 2 ] || { echo "error: --bifrost-image requires a value" >&2; exit 2; }
      BIFROST_IMAGE="$2"
      shift 2
      ;;
    --site-domain)
      [ $# -ge 2 ] || { echo "error: --site-domain requires a value" >&2; exit 2; }
      SITE_DOMAIN_ARG="$2"
      shift 2
      ;;
    --no-validate)
      VALIDATE=0
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "error: unknown option '$1'" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ -z "$ENV_NAME" ] || [ -z "$RELEASE_FILE" ]; then
  echo "error: --env and --release are required" >&2
  usage >&2
  exit 2
fi

if [[ ! "$ENV_NAME" =~ ^[a-z0-9-]+$ ]]; then
  echo "error: invalid --env '$ENV_NAME' (expected ^[a-z0-9-]+$)" >&2
  exit 2
fi

if [ -n "$SITE_DOMAIN_ARG" ] && [[ ! "$SITE_DOMAIN_ARG" =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$ ]]; then
  echo "error: invalid --site-domain '$SITE_DOMAIN_ARG' (expected a lowercase DNS hostname such as hugoai.smldev.net)" >&2
  exit 2
fi

if [ ! -r "$RELEASE_FILE" ]; then
  echo "error: release file not readable: $RELEASE_FILE" >&2
  exit 2
fi

if [ ! -d "$CHART_DIR" ] || [ ! -r "$CHART_DIR/Chart.yaml" ]; then
  echo "error: helm chart directory not found: $CHART_DIR" >&2
  exit 2
fi

if [ -z "$TF_DIR" ]; then
  TF_DIR="deploy/terraform/envs/$ENV_NAME"
fi

if [ -z "$OUT_FILE" ]; then
  OUT_FILE="values.${ENV_NAME}.yaml"
fi

if ! command -v python3 >/dev/null 2>&1; then
  echo "error: python3 not found on PATH" >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
chmod 700 "$TMP_DIR"
DEST_TMP=""
cleanup() {
  if [ -n "${DEST_TMP:-}" ] && [ -e "$DEST_TMP" ]; then
    rm -f "$DEST_TMP"
  fi
  rm -rf "$TMP_DIR"
}
trap cleanup EXIT

TF_JSON_PATH="$TF_OUTPUTS_FILE"
if [ -z "$TF_JSON_PATH" ]; then
  TF_BIN="${TERRAFORM_BIN:-terraform}"
  if ! command -v "$TF_BIN" >/dev/null 2>&1; then
    echo "error: $TF_BIN not found on PATH (or pass --tf-outputs <file>)" >&2
    exit 1
  fi
  if [ ! -d "$TF_DIR" ]; then
    echo "error: terraform env directory not found: $TF_DIR" >&2
    exit 2
  fi
  TF_JSON_PATH="$TMP_DIR/tf-outputs.json"
  chmod 600 "$TF_JSON_PATH" 2>/dev/null || true
  if ! "$TF_BIN" -chdir="$TF_DIR" output -json >"$TF_JSON_PATH" 2>"$TMP_DIR/tf-stderr.log"; then
    echo "error: terraform output -json failed in $TF_DIR (ensure 'make tf-apply ENV=$ENV_NAME' has completed)" >&2
    exit 1
  fi
else
  if [ ! -r "$TF_JSON_PATH" ]; then
    echo "error: terraform outputs file not readable: $TF_JSON_PATH" >&2
    exit 2
  fi
fi

RENDERED_TMP="$TMP_DIR/values.${ENV_NAME}.yaml"

HUGO_SITE_DOMAIN_ARG="$SITE_DOMAIN_ARG" python3 - "$ENV_NAME" "$RELEASE_FILE" "$TF_JSON_PATH" "$CHART_DIR/values.yaml" "$BIFROST_IMAGE" "$RENDERED_TMP" <<'PY'
import json
import os
import re
import sys

env_name, release_path, tf_path, chart_values_path, cli_bifrost_image, out_path = sys.argv[1:7]

DIGEST_RE = re.compile(r"^[a-zA-Z0-9._-]+(:[0-9]+)?(/[a-zA-Z0-9._-]+)+@sha256:[0-9a-f]{64}$")
VERSION_RE = re.compile(r"^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\.[0-9a-f]{9}$")
SECRET_KEY_DENY_RE = re.compile(r"(password|auth_string|private_key|ca_cert|secret_value|token)", re.IGNORECASE)

def fail(msg: str, code: int = 2) -> None:
    sys.stderr.write(f"error: {msg}\n")
    sys.exit(code)

def validate_digest(label: str, ref: object) -> str:
    if not isinstance(ref, str) or not DIGEST_RE.match(ref):
        fail(f"image '{label}' must be pinned strictly by @sha256:<64hex> digest (got {ref!r})")
    return ref

def read_chart_defaults(values_yaml_path: str) -> tuple[str, str, str]:
    in_images = False
    in_otel = False
    in_otel_image = False
    bifrost_default = ""
    otel_repo = ""
    otel_digest = ""

    with open(values_yaml_path, encoding="utf-8") as fh:
        for raw_line in fh:
            line = raw_line.rstrip("\r\n")
            if re.match(r"^images:\s*$", line):
                in_images, in_otel, in_otel_image = True, False, False
                continue
            if re.match(r"^otel:\s*$", line):
                in_images, in_otel, in_otel_image = False, True, False
                continue
            if line and not line.startswith((" ", "\t", "#")):
                in_images, in_otel, in_otel_image = False, False, False
                continue

            if in_images:
                m = re.match(r'^\s+bifrost:\s*"?([^"\s#]+)"?\s*(#.*)?$', line)
                if m:
                    bifrost_default = m.group(1)
            elif in_otel:
                if re.match(r"^  image:\s*$", line):
                    in_otel_image = True
                    continue
                if re.match(r"^  [a-zA-Z]", line):
                    in_otel_image = False
                    continue
                if in_otel_image:
                    mr = re.match(r'^\s+repository:\s*"?([^"\s#]+)"?\s*(#.*)?$', line)
                    if mr:
                        otel_repo = mr.group(1)
                    md = re.match(r'^\s+digest:\s*"?([^"\s#]+)"?\s*(#.*)?$', line)
                    if md:
                        otel_digest = md.group(1)

    if not bifrost_default:
        fail(f"could not determine default images.bifrost digest from {values_yaml_path}")
    if not otel_repo or not otel_digest:
        fail(f"could not determine default otel.image repository/digest from {values_yaml_path}")
    return bifrost_default, otel_repo, otel_digest

try:
    with open(release_path, encoding="utf-8") as fh:
        release = json.load(fh)
except Exception as exc:
    fail(f"failed to parse release JSON {release_path}: {exc}")

if not isinstance(release, dict):
    fail("release.json root must be a JSON object")

version = release.get("version")
if not isinstance(version, str) or not VERSION_RE.match(version):
    fail(f"release.json version must match ^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9a-f]{{9}}$ (got {version!r})")

rel_images = release.get("images")
if not isinstance(rel_images, dict):
    fail("release.json must contain an 'images' object")

default_bifrost_img, default_otel_repo, default_otel_digest = read_chart_defaults(chart_values_path)

hugo_cloud_img = validate_digest("images.hugo-cloud", rel_images.get("hugo-cloud"))
web_img = validate_digest("images.web", rel_images.get("web"))
healthshim_img = validate_digest("images.hugo-healthshim", rel_images.get("hugo-healthshim"))

if cli_bifrost_image:
    bifrost_img = validate_digest("--bifrost-image", cli_bifrost_image)
elif "hugo-bifrost" in rel_images:
    bifrost_img = validate_digest("images.hugo-bifrost", rel_images.get("hugo-bifrost"))
elif "bifrost" in rel_images:
    bifrost_img = validate_digest("images.bifrost", rel_images.get("bifrost"))
else:
    bifrost_img = validate_digest("default images.bifrost", default_bifrost_img)

if "hugo-otel-collector" in rel_images:
    otel_full = validate_digest("images.hugo-otel-collector", rel_images.get("hugo-otel-collector"))
    otel_repo, otel_digest = otel_full.split("@", 1)
elif "otel" in rel_images:
    otel_full = validate_digest("images.otel", rel_images.get("otel"))
    otel_repo, otel_digest = otel_full.split("@", 1)
else:
    validate_digest("default otel.image", f"{default_otel_repo}@{default_otel_digest}")
    otel_repo, otel_digest = default_otel_repo, default_otel_digest

try:
    with open(tf_path, encoding="utf-8") as fh:
        raw_tf = json.load(fh)
except Exception as exc:
    fail(f"failed to parse terraform outputs JSON {tf_path}: {exc}")

if not isinstance(raw_tf, dict):
    fail("terraform outputs JSON root must be an object")

# Strict allow-list of non-secret Terraform outputs; sensitive outputs are never read.
ALLOWED_TF_KEYS = {
    "project_id",
    "region",
    "artifact_registry_repository_url",
    "kms_key_data_id",
    "kms_key_tokens_id",
    "sql_connection_name",
    "sql_private_ip",
    "sql_database_name",
    "sql_database_user",
    "redis_host",
    "redis_port",
    "blobs_bucket_name",
    "releases_bucket_name",
    "plugins_bucket_name",
    "secret_ids",
    "secret_names",
    "gke_cluster_location",
    "gke_workload_identity_pool",
    "gke_namespaces",
    "workload_identities",
    "edge_static_ip_name",
    "edge_certificate_map_name",
    "edge_domain",
    "edge_hosts",
    "edge_gateway_class_name",
    "edge_security_policy_name",
    "site_domain",
}

tf = {}
for key, entry in raw_tf.items():
    if key not in ALLOWED_TF_KEYS:
        continue
    if SECRET_KEY_DENY_RE.search(key) and key not in ("secret_ids", "secret_names", "kms_key_tokens_id"):
        continue
    if isinstance(entry, dict) and "value" in entry:
        if entry.get("sensitive") is True:
            continue
        tf[key] = entry.get("value")
    else:
        tf[key] = entry

def get_str(mapping: dict, key: str, default: str = "") -> str:
    val = mapping.get(key)
    if val is None:
        return default
    if isinstance(val, str):
        return val
    return str(val)

def infer_project_id() -> str:
    pid = get_str(tf, "project_id")
    if pid:
        return pid
    wi_pool = get_str(tf, "gke_workload_identity_pool")
    if wi_pool.endswith(".svc.id.goog"):
        return wi_pool[: -len(".svc.id.goog")]
    sql_conn = get_str(tf, "sql_connection_name")
    if sql_conn.count(":") >= 2:
        return sql_conn.split(":", 1)[0]
    ar_url = get_str(tf, "artifact_registry_repository_url")
    parts = ar_url.split("/")
    if len(parts) >= 2 and parts[0].endswith("-docker.pkg.dev"):
        return parts[1]
    return ""

def infer_region() -> str:
    reg = get_str(tf, "region") or get_str(tf, "gke_cluster_location")
    if reg:
        return reg
    sql_conn = get_str(tf, "sql_connection_name")
    if sql_conn.count(":") >= 2:
        return sql_conn.split(":")[1]
    ar_url = get_str(tf, "artifact_registry_repository_url")
    if "-docker.pkg.dev/" in ar_url:
        return ar_url.split("-docker.pkg.dev/", 1)[0]
    return "us-central1"

workload_ids = tf.get("workload_identities")
if not isinstance(workload_ids, dict):
    workload_ids = {}

def wi_field(role: str, field: str, default: str) -> str:
    entry = workload_ids.get(role)
    if isinstance(entry, dict):
        val = entry.get(field)
        if isinstance(val, str) and val:
            return val
    return default

app_ns = wi_field("api", "namespace", "hugo")
sys_ns = wi_field("otel", "namespace", "hugo-system")
gcp_project_id = infer_project_id()
gcp_region = infer_region()

# CR-019: one public site hostname; every role serves on it unless Terraform's edge_hosts
# names a dedicated host. --site-domain replaces all three (deploy.sh refuses one that
# differs from Terraform's, since the edge certificate only covers Terraform's hostnames).
tf_site_domain = get_str(tf, "site_domain") or get_str(tf, "edge_domain")
site_domain_arg = os.environ.get("HUGO_SITE_DOMAIN_ARG", "").strip()
site_domain = site_domain_arg or tf_site_domain or "hugoai.smldev.net"
edge_hosts = tf.get("edge_hosts") if isinstance(tf.get("edge_hosts"), dict) else {}
if site_domain_arg and site_domain_arg != tf_site_domain:
    edge_hosts = {}
app_host = get_str(edge_hosts, "app") or site_domain
api_host = get_str(edge_hosts, "api") or site_domain
otlp_host = get_str(edge_hosts, "otlp") or site_domain

secret_ids_raw = tf.get("secret_ids") if isinstance(tf.get("secret_ids"), dict) else {}
secret_names_raw = tf.get("secret_names") if isinstance(tf.get("secret_names"), dict) else {}
secret_ids = {str(k): str(v) for k, v in sorted(secret_ids_raw.items()) if isinstance(v, str)}
secret_names = {str(k): str(v) for k, v in sorted(secret_names_raw.items()) if isinstance(v, str)}

redis_port_val = tf.get("redis_port", 6379)
try:
    redis_port = int(redis_port_val) if redis_port_val not in (None, "") else 6379
except (TypeError, ValueError):
    fail(f"invalid redis_port in terraform outputs: {redis_port_val!r}")

sql_private_ip = get_str(tf, "sql_private_ip")
bifrost_db_secret_name = secret_names.get("BIFROST_DB_PASSWORD", "")
if not bifrost_db_secret_name and gcp_project_id and secret_ids.get("BIFROST_DB_PASSWORD"):
    bifrost_db_secret_name = f"projects/{gcp_project_id}/secrets/{secret_ids['BIFROST_DB_PASSWORD']}"

if sql_private_ip and bifrost_db_secret_name:
    bifrost_workload = {
        "replicas": 2,
        "serviceAccountName": wi_field("bifrost", "ksa_name", "hugo-bifrost"),
        "configStore": {
            "type": "postgres",
            "dbPasswordSecretName": bifrost_db_secret_name,
            "sslMode": "require",
            "port": "5432",
        },
    }
else:
    bifrost_workload = {
        "replicas": 1,
        "serviceAccountName": wi_field("bifrost", "ksa_name", "hugo-bifrost"),
        "configStore": {
            "type": "sqlite",
        },
    }

doc = {
    "env": env_name,
    "releaseVersion": version,
    "namespaces": {
        "app": app_ns,
        "system": sys_ns,
    },
    "global": {
        "env": env_name,
        "namespace": app_ns,
        "systemNamespace": sys_ns,
        "releaseVersion": version,
        "gcpProjectId": gcp_project_id,
        "region": gcp_region,
        "siteDomain": site_domain,
        "baseUrl": f"https://{app_host}",
        "apiBaseUrl": f"https://{api_host}",
        "otlpEndpoint": f"http://hugo-otel-collector.{sys_ns}.svc.cluster.local:4317",
        "healthPublicDetail": env_name != "prod",
    },
    "images": {
        "hugoCloud": hugo_cloud_img,
        "web": web_img,
        "healthshim": healthshim_img,
        "bifrost": bifrost_img,
    },
    "data": {
        "sqlConnectionName": get_str(tf, "sql_connection_name"),
        "sqlPrivateIp": sql_private_ip,
        "sqlDatabaseName": get_str(tf, "sql_database_name", "hugo"),
        "sqlDatabaseUser": get_str(tf, "sql_database_user", "hugo"),
        "redisHost": get_str(tf, "redis_host"),
        "redisPort": redis_port,
        "blobsBucket": get_str(tf, "blobs_bucket_name"),
        "releasesBucket": get_str(tf, "releases_bucket_name"),
        "pluginsBucket": get_str(tf, "plugins_bucket_name"),
        "kmsKeyDataId": get_str(tf, "kms_key_data_id"),
        "kmsKeyTokensId": get_str(tf, "kms_key_tokens_id"),
    },
    "secrets": {
        "secretIds": secret_ids,
        "secretNames": secret_names,
    },
    "workloads": {
        "api": {
            "serviceAccountName": wi_field("api", "ksa_name", "hugo-cloud-api"),
        },
        "hub": {
            "serviceAccountName": wi_field("hub", "ksa_name", "hugo-cloud-hub"),
        },
        "scheduler": {
            "serviceAccountName": wi_field("scheduler", "ksa_name", "hugo-cloud-scheduler"),
        },
        "worker": {
            "serviceAccountName": wi_field("worker", "ksa_name", "hugo-cloud-worker"),
        },
        "bifrost": bifrost_workload,
    },
    "migrate": {
        "serviceAccountName": wi_field("api", "ksa_name", "hugo-cloud-api"),
    },
    "edge": {
        "gatewayClassName": get_str(tf, "edge_gateway_class_name", "gke-l7-global-external-managed"),
        "staticIpName": get_str(tf, "edge_static_ip_name", f"hugo-{env_name}-edge-ip"),
        "certificateMapName": get_str(tf, "edge_certificate_map_name", f"hugo-{env_name}-cert-map"),
        "securityPolicyName": get_str(tf, "edge_security_policy_name"),
        "hosts": {
            "app": app_host,
            "api": api_host,
            "otlp": otlp_host,
        },
        "services": {
            "otel": {
                "namespace": sys_ns,
            },
        },
    },
    "otel": {
        "serviceAccountName": wi_field("otel", "ksa_name", "hugo-otel-collector"),
        "gcpProjectId": gcp_project_id,
        "image": {
            "repository": otel_repo,
            "tag": "",
            "digest": otel_digest,
        },
    },
}

def yaml_scalar(value: object) -> str:
    if value is None:
        return "null"
    if isinstance(value, bool):
        return "true" if value else "false"
    if isinstance(value, int):
        return str(value)
    if isinstance(value, str):
        return json.dumps(value)
    fail(f"unsupported YAML scalar type: {type(value).__name__}", code=1)
    return ""

def dump_yaml(obj: object, indent: int = 0) -> list[str]:
    pad = "  " * indent
    lines: list[str] = []
    if isinstance(obj, dict):
        if not obj:
            return [f"{pad}{{}}"]
        for k, v in obj.items():
            key_str = str(k)
            if isinstance(v, dict):
                if not v:
                    lines.append(f"{pad}{key_str}: {{}}")
                else:
                    lines.append(f"{pad}{key_str}:")
                    lines.extend(dump_yaml(v, indent + 1))
            elif isinstance(v, list):
                if not v:
                    lines.append(f"{pad}{key_str}: []")
                else:
                    lines.append(f"{pad}{key_str}:")
                    lines.extend(dump_yaml(v, indent + 1))
            else:
                lines.append(f"{pad}{key_str}: {yaml_scalar(v)}")
        return lines
    if isinstance(obj, list):
        for item in obj:
            if isinstance(item, (dict, list)):
                lines.append(f"{pad}-")
                lines.extend(dump_yaml(item, indent + 1))
            else:
                lines.append(f"{pad}- {yaml_scalar(item)}")
        return lines
    return [f"{pad}{yaml_scalar(obj)}"]

header = [
    "# Generated by scripts/cloud/values.sh (deterministic; zero secrets).",
    f"# env: {env_name}",
    f"# releaseVersion: {version}",
    "",
]
content = "\n".join(header + dump_yaml(doc)) + "\n"

with open(out_path, "w", encoding="utf-8") as fh:
    fh.write(content)
PY

if [ "$VALIDATE" = "1" ]; then
  HELM_BIN="${HELM_BIN:-helm}"
  KUBECONFORM_BIN="${KUBECONFORM_BIN:-kubeconform}"

  if ! command -v "$HELM_BIN" >/dev/null 2>&1; then
    echo "error: $HELM_BIN not found on PATH (install Helm or pass --no-validate)" >&2
    exit 1
  fi
  if ! command -v "$KUBECONFORM_BIN" >/dev/null 2>&1; then
    echo "error: $KUBECONFORM_BIN not found on PATH (install kubeconform or pass --no-validate)" >&2
    exit 1
  fi

  "$HELM_BIN" lint "$CHART_DIR" -f "$RENDERED_TMP" >/dev/null

  RENDERED_MANIFESTS="$TMP_DIR/rendered.yaml"
  "$HELM_BIN" template hugo "$CHART_DIR" -f "$RENDERED_TMP" >"$RENDERED_MANIFESTS"
  "$KUBECONFORM_BIN" -strict -ignore-missing-schemas - <"$RENDERED_MANIFESTS" >/dev/null

  python3 - "$RENDERED_MANIFESTS" <<'PY'
import re
import sys

DIGEST_RE = re.compile(r"^[a-zA-Z0-9._-]+(:[0-9]+)?(/[a-zA-Z0-9._-]+)+@sha256:[0-9a-f]{64}$")
images = []
with open(sys.argv[1], encoding="utf-8") as fh:
    for line in fh:
        m = re.match(r'^\s*image:\s*"?([^"\s]+)"?\s*$', line)
        if m:
            images.append(m.group(1))

if not images:
    sys.stderr.write("error: no container images found in rendered manifests\n")
    sys.exit(1)

bad = [img for img in images if not DIGEST_RE.match(img)]
if bad:
    sys.stderr.write(f"error: rendered manifests contain non-digest image references: {bad}\n")
    sys.exit(1)
PY
fi

OUT_DIR="$(dirname "$OUT_FILE")"
mkdir -p "$OUT_DIR"
DEST_TMP="$(mktemp "${OUT_DIR}/.values.XXXXXX")"
chmod 644 "$DEST_TMP"
cp "$RENDERED_TMP" "$DEST_TMP"
mv "$DEST_TMP" "$OUT_FILE"

echo "rendered $OUT_FILE (env=$ENV_NAME)"
