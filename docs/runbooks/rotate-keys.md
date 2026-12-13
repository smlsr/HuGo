# Runbook: Rotate Keys and Secrets

- **Audience:** Operators and security engineers
- **Scope:** Zero-downtime rotation of `KMS_KEY_DATA`, `KMS_KEY_TOKENS`, `SESSION_SIGNING_KEY`, `BIFROST_ADMIN_KEY`, and platform secrets (`S41`)
- **Related specs:** [`docs/spec/CONFIG-KEYS.md`](../spec/CONFIG-KEYS.md), [`docs/spec/AUTH-TENANCY.md`](../spec/AUTH-TENANCY.md), [`scripts/secrets/manifest.yaml`](../../scripts/secrets/manifest.yaml)

## Security Rules

- **Never print, log, or pass plaintext secret values on CLI argv.** Always stream secrets via Secret Manager, `stdin`, or `0600` files.
- **Keep platform secrets separate from tenant BYOK credentials (`CR-014`).** Platform secrets live in `S41 Platform secrets` and GCP Secret Manager; tenant credentials live in `S32` / `internal/vault`.

## 1. Zero-Downtime Envelope KEK Rotation (`KMS_KEY_DATA` / `KMS_KEY_TOKENS`)

HUGO encrypts vault credentials, MCP OAuth tokens, SSO state, and staged inference payloads with per-record AES-256-GCM DEKs wrapped under `KMS_KEY_DATA` / `KMS_KEY_TOKENS`.

- **Cloud (GCP Cloud KMS):** Terraform configures automatic 90-day rotation (`rotation_period = 7776000s`, 30-day destroy window) on `hugo-<env>-keyring/{data,tokens}`. To rotate immediately:
  1. Create a new primary CryptoKeyVersion in Cloud KMS while keeping the previous version `ENABLED`.
  2. Run background DEK re-wrapping (`EnvelopeCipher.RewrapDEK`) so existing rows update `key_version` without re-encrypting payload ciphertexts.
  3. Confirm zero rows remain pinned to the old `key_version` before scheduling old version destruction.
- **Local / Key-Ring (`vault.LocalKeyRing`):**
  1. **Add overlap key:** Configure `KMS_KEY_DATA="v2=<new64hex>,v1=<old64hex>"` so `v2` is primary for new writes while `v1` continues unwrapping existing DEKs.
  2. **Re-wrap records:** Call `EnvelopeCipher.RewrapDEK` for each persisted record from `v1` to `v2`.
  3. **Retire old key:** Remove `v1` (`KMS_KEY_DATA="v2=<new64hex>"`) after verifying zero rows reference `v1`.

## 2. Session Signing Key Rotation (`SESSION_SIGNING_KEY`)

1. Generate a fresh 32-byte Ed25519 seed (64 lowercase hex chars) and publish a new enabled version to `hugo-session-signing-key` in GCP Secret Manager (or update `config/local.env` via `scripts/secrets/bootstrap.sh`).
2. Roll `hugo-cloud-api` and `hugo-cloud-hub` pods so both services load the new key version.
3. Because access JWTs have a 15-minute TTL, existing sessions cleanly refresh or re-authenticate under the new key. Verify with `make ready ENV="$ENV"` (the `secrets` check confirms `versions/latest` is `ENABLED`).

## 3. Platform Secrets (`S41`) & Upstream Provider Keys (`S43`)

1. Open `S41 Platform secrets` (`/admin/platform/secrets`) or call `POST /api/v1/platform/secrets/{secretId}/rotate`.
2. For Bifrost upstream provider keys (OpenAI, Anthropic, xAI, Google AI Studio), rotate from `S43 Platform Bifrost` (`bifrost-provider-secret-rotate`) and verify immediately with `bifrost-provider-test`.
3. Confirm immutable `audit_events` recorded the rotation with zero plaintext values.

## Automated Secret-Rotation Drill

```bash
bash scripts/drills/secret_rotation.sh --dry-run
bash scripts/drills/secret_rotation.sh --mode local
```
