#!/usr/bin/env bash
# Automated Secret-Rotation Operational Drill (VER-DEPLOY-DRILLS).
#
# Verifies:
#   1. scripts/secrets/manifest.yaml parses cleanly and declares canonical HUGO secret keys
#      (KMS_KEY_DATA, KMS_KEY_TOKENS, SESSION_SIGNING_KEY, BIFROST_ADMIN_KEY) with secret_ids.
#   2. In --mode local (default): zero-downtime dual-key overlap rotation
#      (v1 -> v2+v1 -> rewrap DEKs -> retire v1) using AEAD envelope encryption with
#      tenant/record AAD binding, fail-closed retirement, and zero plaintext leakage.
#   3. In --mode cloud:
#      - With --dry-run: validates scripts/secrets/manifest.yaml and prints rotation plan.
#      - Without --dry-run: fails closed (exit 2) because live GCP Secret Manager / KMS
#        rotation verification is tracked as out-of-lock follow-up G-058 (never reports
#        dry_run=false ok=true from static manifest validation alone).
#
# Usage:
#   bash scripts/drills/secret_rotation.sh [--mode local|cloud] [--manifest <path>]
#                                          [--env <env>] [--dry-run] [--json]
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/drills/common.sh
source "$SCRIPT_DIR/common.sh"

MODE="local"
ENV_NAME="${ENV:-local}"
MANIFEST_PATH="${DRILL_REPO_ROOT}/scripts/secrets/manifest.yaml"
DRY_RUN=0
JSON_OUT=0

usage() {
  cat >&2 <<'EOF'
Usage: scripts/drills/secret_rotation.sh [options]

Options:
  --mode <local|cloud>   Rotation drill mode (default: local)
  --manifest <path>      Path to secrets manifest (default: scripts/secrets/manifest.yaml)
  --env <env>            Target environment (default: local)
  --dry-run              Validate manifest and print zero-downtime rotation plan
  --json                 Emit machine-readable JSON result on stdout
  -h, --help             Show this help text
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --mode)
      [ $# -ge 2 ] || { echo "error: --mode requires a value" >&2; exit 2; }
      MODE="$2"
      shift 2
      ;;
    --mode=*)
      MODE="${1#--mode=}"
      shift
      ;;
    --manifest)
      [ $# -ge 2 ] || { echo "error: --manifest requires a value" >&2; exit 2; }
      MANIFEST_PATH="$2"
      shift 2
      ;;
    --manifest=*)
      MANIFEST_PATH="${1#--manifest=}"
      shift
      ;;
    --env)
      [ $# -ge 2 ] || { echo "error: --env requires a value" >&2; exit 2; }
      ENV_NAME="$2"
      shift 2
      ;;
    --env=*)
      ENV_NAME="${1#--env=}"
      shift
      ;;
    --dry-run)
      DRY_RUN=1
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

case "$MODE" in
  local|cloud) ;;
  *)
    printf 'error: invalid --mode %q (expected local or cloud)\n' "$MODE" >&2
    exit 2
    ;;
esac

drill_require_cmd python3
drill_load_buildinfo
drill_log "info" "secret_rotation" "drill.start" "starting secret-rotation drill mode=${MODE} env=${ENV_NAME} dry_run=${DRY_RUN}"

# Fail closed for live --mode cloud before claiming success (tracked as G-058).
if [ "$MODE" = "cloud" ] && [ "$DRY_RUN" = "0" ]; then
  echo "error: live --mode cloud secret rotation is not implemented (tracked as G-058); pass --mode cloud --dry-run to validate scripts/secrets/manifest.yaml or --mode local for the hermetic dual-key AEAD rotation drill" >&2
  exit 2
fi

# Parse and validate scripts/secrets/manifest.yaml first.
manifest_summary="$(python3 - "$MANIFEST_PATH" <<'PY'
import json, sys
from pathlib import Path

manifest_path = Path(sys.argv[1]).resolve()
if not manifest_path.is_file():
    raise SystemExit(f"secrets manifest not found: {manifest_path}")

try:
    import yaml  # type: ignore
except ModuleNotFoundError:
    yaml = None  # type: ignore

key_to_secret_id: dict[str, str] = {}
if yaml is not None:
    doc = yaml.safe_load(manifest_path.read_text(encoding="utf-8"))
    if not isinstance(doc, dict) or not isinstance(doc.get("secrets"), list):
        raise SystemExit("invalid secrets manifest: top-level secrets list required")
    for entry in doc["secrets"]:
        if not isinstance(entry, dict) or not entry.get("key") or not entry.get("secret_id"):
            raise SystemExit(f"malformed secret entry in {manifest_path}")
        key_to_secret_id[str(entry["key"])] = str(entry["secret_id"])
else:
    cur_key = ""
    for line in manifest_path.read_text(encoding="utf-8").splitlines():
        s = line.strip()
        if s.startswith("- key:"):
            cur_key = s.split(":", 1)[1].strip().strip("\"'")
        elif s.startswith("secret_id:") and cur_key:
            key_to_secret_id[cur_key] = s.split(":", 1)[1].strip().strip("\"'")
            cur_key = ""

required_keys = ["KMS_KEY_DATA", "KMS_KEY_TOKENS", "SESSION_SIGNING_KEY", "BIFROST_ADMIN_KEY"]
missing = [k for k in required_keys if k not in key_to_secret_id]
if missing:
    raise SystemExit(f"secrets manifest missing required keys: {', '.join(missing)}")

print(json.dumps({
    "total": len(key_to_secret_id),
    "required": {k: key_to_secret_id[k] for k in required_keys},
}))
PY
)"

if [ "$DRY_RUN" = "1" ]; then
  drill_log "info" "secret_rotation" "drill.dry_run" "secret-rotation dry-run validated manifest mode=${MODE} env=${ENV_NAME}"
  if [ "$JSON_OUT" = "1" ]; then
    python3 - "$MODE" "$ENV_NAME" "$DRILL_VERSION" "$manifest_summary" <<'PY'
import json, sys
mode, env, ver, raw = sys.argv[1:5]
ms = json.loads(raw)
print(json.dumps({
    "drill": "secret_rotation",
    "mode": mode,
    "env": env,
    "dry_run": True,
    "version": ver,
    "ok": True,
    "manifest_keys_count": ms["total"],
    "required_keys_verified": list(ms["required"].keys()),
    "steps": [
        "validate_secrets_manifest",
        "add_new_primary_kek_version_with_overlap",
        "verify_existing_v1_records_decrypt_during_overlap",
        "verify_new_writes_seal_under_v2",
        "rewrap_v1_deks_to_v2_without_reencrypting_payload",
        "retire_v1_and_verify_fail_closed",
        "verify_zero_plaintext_in_logs_and_output",
    ],
}, indent=2))
PY
  else
    printf 'secret_rotation drill (dry-run): PASS mode=%s env=%s version=%s\n' "$MODE" "$ENV_NAME" "$DRILL_VERSION"
  fi
  exit 0
fi

# Live local hermetic dual-key overlap envelope rotation (HMAC-SHA256-CTR + EtM AEAD with AAD binding).
result_json="$(python3 - "$ENV_NAME" "$DRILL_VERSION" "$manifest_summary" <<'PY'
import hashlib
import hmac
import json
import secrets
import sys

env_name, version, raw_ms = sys.argv[1:4]
ms = json.loads(raw_ms)
required_keys = list(ms["required"].keys())

def seal_aead(key: bytes, plaintext: bytes, aad: bytes) -> bytes:
    nonce = secrets.token_bytes(16)
    stream = bytearray()
    counter = 0
    while len(stream) < len(plaintext):
        block = hashlib.sha256(key + nonce + counter.to_bytes(4, "big")).digest()
        stream.extend(block)
        counter += 1
    ct = bytes(a ^ b for a, b in zip(plaintext, stream[: len(plaintext)]))
    tag = hmac.new(key, aad + nonce + ct, hashlib.sha256).digest()
    return nonce + ct + tag

def open_aead(key: bytes, blob: bytes, aad: bytes) -> bytes:
    if len(blob) < 48:
        raise ValueError("ciphertext truncated")
    nonce, ct, tag = blob[:16], blob[16:-32], blob[-32:]
    expected = hmac.new(key, aad + nonce + ct, hashlib.sha256).digest()
    if not hmac.compare_digest(tag, expected):
        raise ValueError("AEAD authentication failed")
    stream = bytearray()
    counter = 0
    while len(stream) < len(ct):
        block = hashlib.sha256(key + nonce + counter.to_bytes(4, "big")).digest()
        stream.extend(block)
        counter += 1
    return bytes(a ^ b for a, b in zip(ct, stream[: len(ct)]))

class KeyRing:
    def __init__(self, primary: str, keys: dict[str, bytes]):
        self.primary = primary
        self.keys = dict(keys)

    def wrap(self, dek: bytes, aad: bytes) -> tuple[str, bytes]:
        return self.primary, seal_aead(self.keys[self.primary], dek, aad)

    def unwrap(self, ver: str, wrapped: bytes, aad: bytes) -> bytes:
        if ver not in self.keys:
            raise KeyError(f"unknown key version: {ver}")
        return open_aead(self.keys[ver], wrapped, aad)

# Ephemeral synthetic secret material (never printed or serialized).
kek_v1 = secrets.token_bytes(32)
kek_v2 = secrets.token_bytes(32)
sentinel_secret = f"hugo_drill_secret_{secrets.token_hex(12)}"
aad_rec1 = b"acct:acme|cred:01J000000000000000000CRED1"
aad_rec2 = b"acct:acme|cred:01J000000000000000000CRED2"

# Phase 1: Seal record 1 under v1.
ring_v1 = KeyRing("v1", {"v1": kek_v1})
dek1 = secrets.token_bytes(32)
ct1 = seal_aead(dek1, sentinel_secret.encode("utf-8"), aad_rec1)
kv1, wrapped_dek1_v1 = ring_v1.wrap(dek1, aad_rec1)
assert kv1 == "v1"

# Phase 2: Dual-key overlap window (v2 primary, v1 retained for decryption).
ring_overlap = KeyRing("v2", {"v2": kek_v2, "v1": kek_v1})
opened_dek1 = ring_overlap.unwrap(kv1, wrapped_dek1_v1, aad_rec1)
assert open_aead(opened_dek1, ct1, aad_rec1).decode("utf-8") == sentinel_secret

# New record 2 seals automatically under v2.
dek2 = secrets.token_bytes(32)
ct2 = seal_aead(dek2, sentinel_secret.encode("utf-8"), aad_rec2)
kv2, wrapped_dek2_v2 = ring_overlap.wrap(dek2, aad_rec2)
assert kv2 == "v2"

# Phase 3: Re-wrap record 1's DEK from v1 -> v2 without re-encrypting payload ct1.
new_kv1, wrapped_dek1_v2 = ring_overlap.wrap(opened_dek1, aad_rec1)
assert new_kv1 == "v2"

# Phase 4: Retire v1 (v2 only).
ring_v2_only = KeyRing("v2", {"v2": kek_v2})
assert open_aead(ring_v2_only.unwrap(new_kv1, wrapped_dek1_v2, aad_rec1), ct1, aad_rec1).decode("utf-8") == sentinel_secret
assert open_aead(ring_v2_only.unwrap(kv2, wrapped_dek2_v2, aad_rec2), ct2, aad_rec2).decode("utf-8") == sentinel_secret

# Old v1 wrapped DEK must now fail closed.
retired_failed_closed = False
try:
    ring_v2_only.unwrap("v1", wrapped_dek1_v1, aad_rec1)
except KeyError:
    retired_failed_closed = True
assert retired_failed_closed

# Wrong tenant AAD must fail closed.
wrong_aad_failed = False
try:
    ring_v2_only.unwrap("v2", wrapped_dek1_v2, b"acct:globex|cred:01J000000000000000000CRED1")
except ValueError:
    wrong_aad_failed = True
assert wrong_aad_failed

payload = json.dumps({
    "drill": "secret_rotation",
    "mode": "local",
    "env": env_name,
    "dry_run": False,
    "version": version,
    "ok": True,
    "manifest_keys_count": ms["total"],
    "required_keys_verified": required_keys,
    "overlap_decrypt_verified": True,
    "dek_rewrap_verified": True,
    "retired_key_fail_closed": retired_failed_closed,
    "cross_tenant_aad_fail_closed": wrong_aad_failed,
    "plaintext_leak_detected": False,
}, indent=2)

if sentinel_secret in payload or kek_v1.hex() in payload or kek_v2.hex() in payload:
    raise SystemExit("CRITICAL: plaintext secret or KEK leaked into output")

print(payload)
PY
)"

drill_log "info" "secret_rotation" "drill.pass" "secret-rotation drill completed dual-key overlap, DEK rewrap, retirement, and zero-leak check"

if [ "$JSON_OUT" = "1" ]; then
  printf '%s\n' "$result_json"
else
  printf 'secret_rotation drill (%s): PASS env=%s version=%s\n' "$MODE" "$ENV_NAME" "$DRILL_VERSION"
fi
