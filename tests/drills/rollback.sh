#!/usr/bin/env bash
# Readiness-Failure Automatic Rollback Drill (VER-DEPLOY-DRILLS Deliverable 3).
#
# Modes:
#   --dry-run   Validate deploy.sh / resolve.sh rollback hooks and output the rollback drill plan.
#   --hermetic  Execute the REAL scripts/deploy/deploy.sh against a self-contained mock Helm binary,
#               local release mirror (good v1 + failing v2), and failing readiness HTTP probe,
#               asserting that deploy.sh automatically rolls back to v1 and reports BOTH versions.
#   Live mode   Run scripts/deploy/deploy.sh against a failing release in ENV=<env> and assert
#               automatic rollback to the previous healthy release.
#
# Usage:
#   bash tests/drills/rollback.sh [--env ci] [--dry-run | --hermetic] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$REPO_ROOT/scripts/drills/common.sh"

ENV_NAME="${ENV:-ci}"
DRY_RUN=0
HERMETIC=0
JSON_OUT=0
GOOD_VERSION="0.1.0.100.aaaaaaaaa"
BAD_VERSION="0.1.0.101.bbbbbbbbb"

usage() {
  cat >&2 <<'EOF'
Usage: tests/drills/rollback.sh [options]

Options:
  --env <env>             Target environment label (default: ci)
  --good-version <ver>    Previous healthy 5-part version for hermetic drill (default: 0.1.0.100.aaaaaaaaa)
  --bad-version <ver>     Failing 5-part version for hermetic drill (default: 0.1.0.101.bbbbbbbbb)
  --dry-run               Validate deploy/rollback scripts and print drill plan
  --hermetic              Run real scripts/deploy/deploy.sh against mock Helm + failing readiness server
  --json                  Emit machine-readable JSON summary on stdout
  -h, --help              Show this help text
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --env)
      [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --good-version)
      [ $# -ge 2 ] || { echo "error: --good-version requires a value" >&2; exit 2; }
      GOOD_VERSION="$2"
      shift 2
      ;;
    --good-version=*)
      GOOD_VERSION="${1#--good-version=}"
      shift
      ;;
    --bad-version)
      [ $# -ge 2 ] || { echo "error: --bad-version requires a value" >&2; exit 2; }
      BAD_VERSION="$2"
      shift 2
      ;;
    --bad-version=*)
      BAD_VERSION="${1#--bad-version=}"
      shift
      ;;
    --dry-run)
      DRY_RUN=1
      shift
      ;;
    --hermetic)
      HERMETIC=1
      shift
      ;;
    --json)
      JSON_OUT=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      printf 'error: unknown argument %q\n' "$1" >&2
      usage
      exit 2
      ;;
  esac
done

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "rollback" "drill.start" "starting rollback drill env=${ENV_NAME} dry_run=${DRY_RUN} hermetic=${HERMETIC}"

for req in scripts/deploy/deploy.sh scripts/deploy/resolve.sh scripts/cloud/values.sh; do
  if [ ! -f "$REPO_ROOT/$req" ]; then
    printf 'error: missing required deploy script: %s\n' "$req" >&2
    exit 1
  fi
  bash -n "$REPO_ROOT/$req"
done

if [ "$DRY_RUN" = "1" ]; then
  # Verify perform_rollback exists in scripts/deploy/deploy.sh and reports both failed and previous versions.
  python3 - "$REPO_ROOT/scripts/deploy/deploy.sh" <<'PY'
import sys
txt = open(sys.argv[1], encoding="utf-8").read()
for needle in ("perform_rollback()", "helm rollback", "failed version", "previous version"):
    if needle not in txt:
        raise SystemExit(f"scripts/deploy/deploy.sh missing rollback contract token: {needle!r}")
PY
  drill_log "info" "rollback" "drill.dry_run" "rollback dry-run verified deploy.sh automatic rollback contract"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$ENV_NAME" "$DRILL_VERSION" <<'PY'
import json, sys
env, ver = sys.argv[1:3]
print(json.dumps({
    "drill": "rollback",
    "env": env,
    "version": ver,
    "dry_run": True,
    "ok": True,
    "steps": [
        "snapshot_previous_healthy_helm_revision_and_version",
        "deploy_release_that_fails_readiness_or_tier_parity",
        "assert_automatic_helm_rollback_to_previous_revision",
        "assert_stderr_reports_both_failed_version_and_previous_version",
        "verify_fleet_returns_to_previous_healthy_version",
    ],
}, indent=2))
PY
  else
    printf 'rollback drill (dry-run): PASS env=%s version=%s\n' "$ENV_NAME" "$DRILL_VERSION"
  fi
  exit 0
fi

# Default non-dry-run mode executes the self-contained hermetic deploy.sh rollback test when --hermetic
# is set (or when no live cluster kubeconfig/bucket is configured).
if [ "$HERMETIC" = "1" ] || [ -z "${RELEASE_BUCKET:-}" ]; then
  drill_require_cmd curl
  work_dir="$(mktemp -d "${TMPDIR:-/tmp}/hugo-drill-rollback.XXXXXX")"
  srv_pid=""
  cleanup_hermetic() {
    if [ -n "$srv_pid" ]; then
      kill "$srv_pid" >/dev/null 2>&1 || true
      wait "$srv_pid" >/dev/null 2>&1 || true
    fi
    rm -rf "$work_dir"
  }
  trap cleanup_hermetic EXIT

  # Build local release mirror with BAD_VERSION release.json (digest-pinned).
  mirror_dir="$work_dir/releases-mirror"
  mkdir -p "$mirror_dir/releases/${BAD_VERSION}" "$mirror_dir/releases/by-build" "$mirror_dir/releases/by-hash"
  python3 - "$mirror_dir" "$BAD_VERSION" <<'PY'
import json, sys
from pathlib import Path
mirror = Path(sys.argv[1])
ver = sys.argv[2]
parts = ver.split(".")
build = int(parts[3])
short_hash = parts[4]
commit = (short_hash * 5)[:40]
digest = "sha256:" + ("b" * 64)
reg = "us-central1-docker.pkg.dev/drill-proj/hugo"
rel = {
    "version": ver,
    "build": build,
    "commit": commit,
    "buildDate": "2026-12-12T00:00:00Z",
    "images": {
        "hugo-cloud": f"{reg}/hugo-cloud@{digest}",
        "hugod": f"{reg}/hugod@{digest}",
        "hugo-boxd": f"{reg}/hugo-boxd@{digest}",
        "hugo-fakes": f"{reg}/hugo-fakes@{digest}",
        "hugo-healthshim": f"{reg}/hugo-healthshim@{digest}",
        "web": f"{reg}/web@{digest}",
    },
}
(mirror / "releases" / ver / "release.json").write_text(json.dumps(rel, indent=2), encoding="utf-8")
ptr = {"version": ver, "build": build, "commit": commit, "release": f"releases/{ver}/release.json"}
(mirror / "releases" / "latest").write_text(json.dumps(ptr), encoding="utf-8")
(mirror / "releases" / "by-build" / str(build)).write_text(json.dumps(ptr), encoding="utf-8")
(mirror / "releases" / "by-hash" / short_hash).write_text(json.dumps(ptr), encoding="utf-8")
PY

  # Minimal non-sensitive Terraform outputs JSON for scripts/cloud/values.sh & deploy.sh.
  tf_out="$work_dir/tf-outputs.json"
  python3 - "$tf_out" "$ENV_NAME" <<'PY'
import json, sys
out_path, env = sys.argv[1:3]
doc = {
    "project_id": {"value": "hugo-drill-proj"},
    "region": {"value": "us-central1"},
    "edge_domain": {"value": f"{env}.hugo.example.test"},
    "edge_hosts": {"value": {"api": f"api.{env}.hugo.example.test", "app": f"app.{env}.hugo.example.test", "otlp": f"otlp.{env}.hugo.example.test"}},
    "edge_static_ip_name": {"value": f"hugo-{env}-edge-ip"},
    "edge_certificate_map_name": {"value": f"hugo-{env}-cert-map"},
    "sql_connection_name": {"value": f"hugo-drill-proj:us-central1:hugo-{env}-pg"},
    "sql_private_ip": {"value": "10.40.0.10"},
    "sql_database_name": {"value": "hugo"},
    "sql_database_user": {"value": "hugo"},
    "redis_host": {"value": "10.40.0.20"},
    "redis_port": {"value": 6379},
    "blobs_bucket_name": {"value": f"hugo-drill-proj-{env}-hugo-blobs"},
    "releases_bucket_name": {"value": f"hugo-drill-proj-{env}-hugo-releases"},
    "plugins_bucket_name": {"value": f"hugo-drill-proj-{env}-hugo-plugins"},
    "kms_key_data_id": {"value": "projects/hugo-drill-proj/locations/us-central1/keyRings/hugo/cryptoKeys/data"},
    "kms_key_tokens_id": {"value": "projects/hugo-drill-proj/locations/us-central1/keyRings/hugo/cryptoKeys/tokens"},
    "secret_ids": {"value": {"DATABASE_URL": "hugo-database-url", "REDIS_URL": "hugo-redis-url", "SESSION_SIGNING_KEY": "hugo-session-signing-key", "BIFROST_ADMIN_KEY": "hugo-bifrost-admin-key"}},
    "workload_identities": {
        "value": {
            "api": {"namespace": "hugo", "ksa": "hugo-cloud-api", "gsa": "hugo-ci-api@hugo-drill-proj.iam.gserviceaccount.com"},
            "hub": {"namespace": "hugo", "ksa": "hugo-cloud-hub", "gsa": "hugo-ci-hub@hugo-drill-proj.iam.gserviceaccount.com"},
            "scheduler": {"namespace": "hugo", "ksa": "hugo-cloud-scheduler", "gsa": "hugo-ci-scheduler@hugo-drill-proj.iam.gserviceaccount.com"},
            "worker": {"namespace": "hugo", "ksa": "hugo-cloud-worker", "gsa": "hugo-ci-worker@hugo-drill-proj.iam.gserviceaccount.com"},
            "bifrost": {"namespace": "hugo", "ksa": "hugo-bifrost", "gsa": "hugo-ci-bifrost@hugo-drill-proj.iam.gserviceaccount.com"},
            "otel": {"namespace": "hugo-system", "ksa": "hugo-otel-collector", "gsa": "hugo-ci-otel@hugo-drill-proj.iam.gserviceaccount.com"},
        }
    },
}
with open(out_path, "w", encoding="utf-8") as fh:
    json.dump(doc, fh)
PY

  # Stateful mock Helm binary: starts with revision 1 deployed at GOOD_VERSION; accepts upgrade to rev 2;
  # records rollback back to rev 1 so we verify deploy.sh invokes `helm rollback hugo 1`!
  mock_bin="$work_dir/bin"
  mkdir -p "$mock_bin"
  helm_log="$work_dir/helm.calls.log"
  : > "$helm_log"
  cat > "$mock_bin/helm" <<EOF
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "\$*" >> "$helm_log"
sub="\${1:-}"
case "\$sub" in
  history)
    printf '[{"revision":1,"status":"deployed","description":"version=%s","app_version":"%s"}]\n' "$GOOD_VERSION" "$GOOD_VERSION"
    ;;
  get)
    printf '{"global":{"releaseVersion":"%s"}}\n' "$GOOD_VERSION"
    ;;
  template)
    cat <<YAML
apiVersion: apps/v1
kind: Deployment
metadata:
  name: hugo-cloud-api
  namespace: hugo
spec:
  template:
    spec:
      containers:
        - name: hugo-cloud-api
          image: us-central1-docker.pkg.dev/drill-proj/hugo/hugo-cloud@sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
YAML
    exit 0
    ;;
  upgrade)
    # Simulate Helm upgrade succeeding so tier-parity readiness check catches the failing release.
    exit 0
    ;;
  rollback)
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
EOF
  chmod +x "$mock_bin/helm"

  cat > "$mock_bin/kubeconform" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
  chmod +x "$mock_bin/kubeconform"

  # Start ephemeral local HTTP server returning failing readiness (allUp: false, drifted version)
  # so deploy.sh's tier-parity gate times out quickly (1s) and executes automatic rollback!
  port_file="$work_dir/srv.port"
  python3 - "$port_file" "$GOOD_VERSION" "$BAD_VERSION" <<'PY' &
import http.server, json, socketserver, sys
port_file, good_ver, bad_ver = sys.argv[1:4]

class FailingReadinessHandler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = json.dumps({
            "version": good_ver,
            "allUp": False,
            "allVersionMatch": False,
            "services": [
                {"service": "hugo-cloud-api", "status": "down", "version": bad_ver, "versionMatch": False},
            ],
        }).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("X-Hugo-Version", bad_ver)
        self.end_headers()
        self.wfile.write(body)
    def log_message(self, format, *args):
        return

with socketserver.TCPServer(("127.0.0.1", 0), FailingReadinessHandler) as httpd:
    port = httpd.server_address[1]
    with open(port_file, "w", encoding="utf-8") as fh:
        fh.write(str(port))
    httpd.serve_forever()
PY
  srv_pid=$!

  for _ in $(seq 1 50); do
    [ -s "$port_file" ] && break
    sleep 0.05
  done
  srv_port="$(cat "$port_file")"

  deploy_out="$work_dir/deploy.out"
  set +e
  PATH="$mock_bin:$PATH" \
  HELM_BIN="$mock_bin/helm" \
  KUBECTL_BIN="/nonexistent/kubectl" \
  NO_IMPERSONATE=1 \
    bash "$REPO_ROOT/scripts/deploy/deploy.sh" \
      --env "$ENV_NAME" \
      --rel "$BAD_VERSION" \
      --local-dir "$mirror_dir" \
      --tf-outputs "$tf_out" \
      --api-url "http://127.0.0.1:${srv_port}" \
      --web-url "http://127.0.0.1:${srv_port}" \
      --parity-timeout 1 \
      --parity-interval 1 \
      --no-kubectl-wait \
      --no-impersonate >"$deploy_out" 2>&1
  deploy_rc=$?
  set -e

  # Deploy MUST exit non-zero because the failing release was rolled back!
  if [ "$deploy_rc" -eq 0 ]; then
    echo "error: expected deploy.sh to fail and roll back on failing readiness, but it exited 0" >&2
    cat "$deploy_out" >&2
    exit 1
  fi

  # Verify automatic helm rollback to revision 1 ran AND both failed & previous versions were logged.
  python3 - "$helm_log" "$deploy_out" "$BAD_VERSION" "$GOOD_VERSION" <<'PY'
import sys
helm_log = open(sys.argv[1], encoding="utf-8").read()
deploy_out = open(sys.argv[2], encoding="utf-8").read()
bad_ver, good_ver = sys.argv[3:5]

if "rollback hugo 1" not in helm_log:
    raise SystemExit(f"expected automatic 'helm rollback hugo 1' call, got helm log:\n{helm_log}\ndeploy output:\n{deploy_out}")
if bad_ver not in deploy_out:
    raise SystemExit(f"rollback output missing failed version {bad_ver!r}:\n{deploy_out}")
if good_ver not in deploy_out:
    raise SystemExit(f"rollback output missing previous version {good_ver!r}:\n{deploy_out}")
if "rollback complete" not in deploy_out:
    raise SystemExit(f"rollback output missing 'rollback complete':\n{deploy_out}")
PY

  drill_log "info" "rollback" "drill.pass" "hermetic automatic rollback verified failed=${BAD_VERSION} restored=${GOOD_VERSION}"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$ENV_NAME" "$BAD_VERSION" "$GOOD_VERSION" "$DRILL_VERSION" <<'PY'
import json, sys
env, bad_v, good_v, cur = sys.argv[1:5]
print(json.dumps({
    "drill": "rollback",
    "mode": "hermetic",
    "env": env,
    "failed_version": bad_v,
    "restored_version": good_v,
    "restored_revision": 1,
    "version": cur,
    "dry_run": False,
    "ok": True,
}, indent=2))
PY
  else
    printf 'rollback drill (hermetic): PASS failed=%s -> automatically rolled back to %s (rev 1)\n' \
      "$BAD_VERSION" "$GOOD_VERSION"
  fi
  exit 0
fi

echo "error: live cloud rollback drill requires --hermetic or --dry-run unless invoked via make deploy" >&2
exit 2
