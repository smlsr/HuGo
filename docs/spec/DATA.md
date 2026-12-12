# DATA — storage and custody boundaries

## CR-014 two-plane credential boundary

`CR-014` introduces an explicit split between tenant-scoped BYOK data and platform-managed inference / operations data so implementation tickets never mix user credentials with HuGo's own upstream key pool.

### 1. Tenant / user BYOK plane

- Storage lives in the tenant domain (`acct:<id>`) using the tenant vault / `credentials` / `credential_grants` path.
- CRUD remains self-service for tenant owners/admins (and scoped members where allowed by `credential:*` Casbin actions).
- Records may contain provider secret refs, rotation metadata, username hints, allowed-bot scopes, and audit/version fields, but never cross into `platform_secrets` rows.
- Runs that resolve these credentials tag usage and receipts with `credential_source = tenant_byok`; they may be routed directly or via isolated pass-through, but they never consume HuGo platform quotas, rate-card markup, or shared Bifrost provider pools.

### 2. Platform managed inference / operations plane

- Storage lives only in the platform domain `*` as `platform_secrets`, platform config revisions, and platform audit rows.
- Access is restricted to the Platform Admin control plane (`operator` role in Phase 1, surfaced as Platform Admin / God Admin) through `platform_secret`, `platform_bifrost`, `platform_otel`, `platform_maintenance`, and `platform_admin` Casbin objects.
- Platform-managed refs back Bifrost upstream provider pools, OTel collector exporters, maintenance automation, and the platform Gemini mode selector (`google_vertex` via ADC / Workload Identity on `hugo-517401`, or `google_ai_studio` via platform secret ref).
- Runs that resolve these credentials tag usage and receipts with `credential_source = platform_managed` and may consume `price_list`-metered HuGo-managed quotas.

### 3. Export, API, and UI invariants

- No API response, UI payload, export, audit log, or event ever returns plaintext secret values from either plane.
- Tenant BYOK screens never list platform-managed refs; Platform Admin screens never expose tenant-scoped credential rows.
- Cross-plane moves are forbidden: a tenant credential cannot be promoted into a platform pool by mutation, and a platform secret cannot be attached to a tenant bot as a BYOK credential row.
- Billing, usage receipts, and structured logs must always carry enough metadata (`hosted_by`, `credential_source`, provider/model refs) to prove which plane funded the execution.

### 4. Implementation (`CAP-PLAT-ADMIN-STORE-API`)

- **Vault & storage isolation:** `internal/platform.Service` seals `platform_managed` secret values via `internal/store/vault.EnvelopeCipher` (backed by `KMS_KEY_DATA`) using fixed AAD scope `PlatformVaultAADScope = "platform_managed"` — cryptographically distinct from tenant `acct:<id>` AAD scopes so ciphertext can never be transplanted across planes.
- **Plane validation & fail-closed refusal:** `POST /api/v1/platform/secrets`, `POST /api/v1/platform/secrets/{secretId}/rotate`, and `POST /api/v1/platform/secrets/{secretId}/revoke` reject `plane != "platform_managed"` and cross-plane tenant fields (`account_id`, `tenant_id`, `credential_id`, `byok`) with `422 validation_failed` and record an immutable refusal row in `platform_admin_audit` before returning.
- **Zero-leak handling:** plaintext byte buffers are zeroed via `clear()` immediately after sealing; `PlatformSecret` and `PlatformSecretVersion` mark `Ciphertext`/`DEKWrapped` with `json:"-"` and implement `slog.LogValuer` redaction; HTTP responses return metadata/fingerprint/version/timestamps only with `Cache-Control: no-store`; `revokePlatformSecret` scrubs `ciphertext` and `dek_wrapped` at rest across the secret and all its versions.
