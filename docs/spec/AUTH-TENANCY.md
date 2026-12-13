# AUTH-TENANCY

Identity is the owner's `ssokit` (rule 22). Authorization is one Casbin enforcer (rule 21). No other auth library, no role check in code.

## 1. Tenancy

- **Account** (`accounts`) is the tenant and the kit's `Org`. There is no separate Tenant level. Platform operators / Platform Admins act in domain `*`.
- Casbin domain for every tenant object: `acct:<account id>`. Bots, channels, routines, skills, computers and every other row belong to exactly one account.
- Isolation: another account's object answers **404** (no existence leak); a visible object without permission answers **403**; no session answers **401** `invalid_credentials`.
- Default seeded project for every test: org `acme` (Acme Robotics), bot `atlas`, persona `owner@acme.test`; the other tenant is `globex`.

## 2. Roles

`owner`, `admin`, `member`, `viewer`, `approver` (may read conversations and approvals and answer approvals; the default scope of a paired phone) per account, and `operator` in domain `*` for platform staff. In `CR-014`, product/UI copy calls this platform-wide role **Platform Admin / God Admin**; the canonical role name stays `operator` in Phase 1 so existing authz loaders, generated matrix tests, and verification fixtures remain stable (`D-075`).

## 3. Decisions recorded (ssokit START_HERE table)

| Decision | HUGO |
| --- | --- |
| Org entity / Tenant level | `accounts` is Org; no Tenant level |
| Accounts before first login | Invite by admin (`inviteMember`), SCIM Users, seed; the kit never provisions |
| Role and scope vocabulary | Roles above; scope types `acct`; `ScopePolicy`: no `*` scope from a mapping, own account only, role must exist in `policy.csv` |
| Tables | Adopt HUGO tables: `users`, `memberships`, `grants`, `sso_group_mappings`, `audit_events` behind `link.Directory` (AUTH-DIRECTORY) |
| Providers | Stored records in `oidc_providers` with admin API and screen S26; `secret_ref` only |
| Secrets | Secret Manager in cloud, env file locally, through `ports.Secrets`; public PKCE clients allowed |
| Replicas and StateStore | More than one API replica; shared `sso_states` table, TTL 10 minutes, `Pending.ClientSecret` encrypted with the KMS `tokens` key |
| Session token | 15-minute EdDSA access JWT (`sub`, `acct`, `sid`) + rotating refresh token hashed in `sessions`; logout revokes |
| Several accounts | Signed 5-minute chooser ticket, then `chooseAccount` |
| Error body | problem+json; one 401 body for every link refusal (S4 below) |
| SAML | Out of scope (deferred, GAP G-031) |
| SCIM | In scope: Users and Groups (AUTH-SCIM-USERS, AUTH-SCIM-GROUPS) |

Other credentials: **device credential** (Ed25519 key per `hugod`, 10-minute link by `XXXX-XXXX` user code via `startDeviceLink` → `approveDeviceLink` → `pollDeviceLink`, signed EdDSA device credential JWT returned once on poll consumption, Ed25519 challenge `nonce || device_id || server_name` verified by `internal/auth/devices.Verifier` on every tunnel connect, and revocation via `revokeDevice` stamping `revoked_at` and publishing `device.revoked` on `ports.Bus` so future handshakes fail with `device_revoked`; implemented in `internal/auth/devices` and wired via `cmd/hugo-cloud/wire.go` for `api` and `hub`, AUTH-DEVICE-CRED), **API keys** (`hugo_sk_…`, 256-bit random secret returned once on creation and persisted solely as a lowercase hex SHA-256 hash in `api_keys`, scopes validated against `config/casbin/policy.csv` and capped by the creator's Casbin permissions with `422 validation_failed` naming any out-of-scope permission, authenticated via `Authorization: Bearer hugo_sk_…` to Casbin subject `key:<id>` with per-scope `p, key:<id>, acct:<account_id>, <obj>, <act>, allow` rows, idempotent `Idempotency-Key` support without persisting plaintext secrets, cross-tenant `404` on foreign keys, and multi-replica revocation propagated via Casbin's watcher within 2 s; implemented in `internal/auth/apikeys` and wired via `apikeys.WireApp` in `cmd/hugo-cloud/wire.go` serving `listApiKeys`, `createApiKey`, `revokeApiKey` with `x-status: implemented` and `auth.auth_apikeys` structured logs; AUTH-APIKEYS), **test tokens** (`hugo dev token`, local/ci/dev only; INF-TOKENS).

## 4. Security invariants (each is an AC in its owning ticket)

1. An e-mail with `email_verified: false` never matches. 2. An account bound to a subject is never matched by e-mail for another subject. 3. A non-SSO account, or one tied to another IdP, is never matched by e-mail. 4. Nobody is provisioned at login; an unknown identity is audited without its e-mail. 5. Subject bind is compare-and-set; a concurrent bind refuses the login. 6. Group sync touches only grants with `granted_by = sso:<idp>`; every change is audited in the same transaction. 7. Every mapping passes `ScopePolicy`. 8. Mapping rows for another account, IdP or group are ignored. 9. State is single use, expires in 10 minutes, bound to IdP, client and redirect URI; the PKCE verifier never leaves the server. 10. `return_to` must be in the provider's redirect allowlist. 11. Nonce is checked in the browser flow. 12. Discovery and JWKS fetches are time-bounded per IdP. 13. No client secret in a provider record or response; secrets are never logged.

Error mapping: `ErrInvalidToken`, `ErrUnknownUser`, `ErrNoActiveAccount`, `ErrBindRace` → 401 `invalid_credentials`; `ErrBrowserState` → 401 `invalid_state`; `ErrReturnTo`, `*provider.FieldError` → 422 `validation_failed` with pointer; `ErrProviderUnavailable` → 503 `upstream_unavailable`; `*scim.Error` → its status and SCIM body.

Device-link invariants (`AUTH-DEVICE-CRED`, `internal/auth/devices`):
- `startDeviceLink` (`POST /api/v1/devices/link/start`, public, per-IP rate limited) stores the device's 32-byte Ed25519 public key and optional metadata (`name`, `kind`, `version`) in shared `device_links` state with a 10-minute TTL (`expires_at`), returning `device_code`, `user_code` (`XXXX-XXXX`), and `verification_url` (`<HUGO_BASE_URL>/link?code=<user_code>`). Public `Idempotency-Key` caching is bounded, scoped strictly by `(ed25519_public_key_fingerprint, key)` with TTL `<= 10m` (never by client IP alone), and automatically invalidates/re-mints if the link expires or is consumed.
- `approveDeviceLink` (`POST /api/v1/devices/link/approve`, Casbin `device:write`) enforces Casbin before principal-scoped idempotency `(account_id, principal.Subject, method, path, key)`, atomically binds an unexpired pending link to the caller's active account and user ID while persisting approved metadata (`name`, `kind`, `version`) in shared link state; codes at or past 10 minutes return `410 link_expired`, already-approved codes return `409 conflict`.
- `pollDeviceLink` (`POST /api/v1/devices/link/poll`, public) requires an Ed25519 signature over `hugo-device-link-v1:<device_code>`. Every refusal (missing/unknown/consumed `device_code`, malformed signature, or signature from another key) leaves any pending link untouched and answers with the single canonical `401 invalid_credentials` problem+json body (`Cache-Control: no-store`), never logging codes, keys, tokens, or e-mail addresses. Once approved, polling atomically consumes `device_links`, inserts `devices` with the raw 32-byte Ed25519 public key and shared approved metadata bound to the approving account, and returns a signed EdDSA device credential JWT (`token_use: "device"`, `sub: "device:<id>"`). `NewService` fails closed without an explicit Ed25519 signing key unless `Env` is explicitly `"local"` or `"test"`.
- `listDevices` / `getDevice` (`device:read`), `approveDeviceLink` (`device:write`), and `revokeDevice` (`device:admin`) enforce Casbin directly in the handler (resolving the enforcer lazily and failing closed with `503`/`401` if enforcer or principal is absent), record a same-tenant refusal audit row on `403`, and return `404 not_found` with a cross-tenant refusal audit row omitting target names when addressing another tenant's device. `revokeDevice` runs Casbin before principal-scoped idempotency `(account_id, principal.Subject, method, path, key)`, stamps `revoked_at` idempotently, and publishes `device.revoked` on `ports.Bus`.
- `Verifier.Verify` validates Ed25519 tunnel handshake signatures over `nonce || device_id || server_name` (`DESIGN.md §6`) before checking revocation, returning `ErrDeviceRevoked` (`device_revoked`) for revoked devices and `ErrInvalidChallenge` (`invalid_signature`) for unknown devices or invalid signatures.

## 5. Casbin

- Model: `config/casbin/model.conf` (RBAC with domains, deny overrides, `keyMatch2`). Policy rows `p` only from `config/casbin/policy.csv` (pack baseline `HUGO/spec/casbin/`, embedded via `config/casbin/embed.go`), loaded idempotently into `casbin_rule` by `internal/authz/load` (`LoadDefault`, `LoadSQL`, `LoadGORM`, `LoadCoreStore`, `WireApp` registering `authz.policy_loader` in `cmd/hugo-cloud/wire.go`), validating every role against §2's canonical role list and replacing only `p` rows so `g` assignments remain untouched.
- Role assignments `g, user:<id>, role:<role>, <scope_type>:<scope_id>` (with platform wildcard scopes `scope_type IN ("platform", "*")`, `scope_id == "*"` mapped to Casbin domain `*`; `sso:*` grants never target `*` and `acct` grants enforce `scope_id == account_id`) are synchronized from `grants` into `casbin_rule` in the same database transaction by `internal/authz/grants` (`AUTH-GRANT-SYNC`): `sync.go` (`Apply`, `ApplyBatch`, `Syncer.Grant`, `Syncer.Revoke`, `Syncer.OnGrantsChanged`, `Syncer.Notify`, `RuleForGrant`) writes/deletes `g` rows inside the caller's transaction (rolling back cleanly with zero orphan `g` rows on failure), validates roles via `internal/authz/load.IsValidRole` (zero hard-coded role checks), deletes a `g` row only when no remaining `grants` row backs the same `(user, role, domain)` tuple (so SSO sync removing `sso:<idp>` grants preserves manual and other-IdP grants and their `g` rows even when roles overlap), serializes concurrent Postgres updates with transaction-scoped advisory locks (`pg_advisory_xact_lock_shared` / `pg_advisory_xact_lock`), emits transaction-scoped `pg_notify` on `hugo_casbin_policy` (delivered on commit, discarded on rollback), and reloads/notifies local and peer enforcers after commit on a bounded non-canceled context (`context.WithoutCancel` + timeout); `backfill.go` (`Backfill`, `BackfillTx`, `BackfillStore`, `BackfillSQL`) idempotently rebuilds every `g` row from `grants` in one transaction without touching `p` rows for `make seed` and repair workflows. `internal/authz/enforcer` runs Casbin's `SyncedEnforcer` over `casbin_rule` (`GORMAdapter`) and reloads every replica via PostgreSQL `LISTEN`/`NOTIFY` (`PostgresWatcher` on channel `hugo_casbin_policy`), recording `hugo.authz.decisions` (`outcome`, `obj`, `act` — zero IDs) and structured `auth.auth_enforcer` logs.
- Every OpenAPI operation declares `x-authz: {obj, act}` or is public with `security: []` and `x-public-reason`; the `openapi-sync` gate enforces it via `scripts/openapi/authz` (`lint.go`, `gen.go`, `make openapi-authz-lint`, `make gen-authz` wired in `make/gen/authz.mk`), validating every `(obj, act)` pair against `config/casbin/policy.csv` and generating `api/gen/authz.gen.go` (`OperationAuthzTable`, `PublicOperationAuthzTable`, `LookupOperationAuthz`, `IsPublicOperation`, `LookupRouteAuthz`, `IsPublicRoute`) (AUTH-XAUTHZ-LINT). `internal/authz/enforcer` (`Middleware`, `OperationAuthTable`, wired by `WireApp` in `cmd/hugo-cloud/wire.go`) consumes `api/gen/authz.gen.go` by default, bypasses `security: []` operations, authenticates EdDSA Bearer tokens (`JWTAuthenticator`), returns `404` `not_found` with a hash-chained `audit_events` refusal row (omitting target name and caller email) when addressing another tenant's object, and returns `403` `forbidden` with a refusal audit row when Casbin denies a same-tenant call.
- The UI hides actions using `GET /api/v1/me/permissions` (`getMyPermissions`, alongside `GET /api/v1/me` `getMe`, both `x-status: implemented` and served by `internal/authz/enforcer`'s `MeHandler` with `Cache-Control: no-store`); every allowed `(obj, act)` pair is computed directly by `Enforcer.AllowedPermissions` without role checks in code, and the server always enforces.
- `internal/authz/matrix` (`go generate ./internal/authz/matrix/...` via `gen.go` -> `matrix_gen_test.go`) parses every Role × object × action matrix table on this page (main table, CR-003 extensions, and §8 CR-009 extensions) and asserts every cell for all six canonical roles, cross-tenant domain isolation, and zero unmapped `p` rows in `config/casbin/policy.csv` against `config/casbin/model.conf` (AUTH-MATRIX-TEST).
- Policy and grant changes are audited.
- **Cloud accounts & member management API (`API-ACCOUNTS`):** `internal/cloud/api/accounts` (`Handler`, `WrapServer`, `WireApp` registered in `cmd/hugo-cloud/wire.go`, plus local `hugod` `NewLocalHandler`/`MountLocal` and idempotent command appliers `RegisterAppliers` for `account.updated`, `member.invited`, `member.role_updated`, `member.removed`) implements the six `x-status: implemented` OpenAPI operations in `api/openapi/paths/accounts.yaml` (`getAccount` `account:read`, `updateAccount` `account:admin`, `listMembers` `member:read`, `inviteMember` `member:admin`, `updateMemberRole` `member:admin`, `removeMember` `member:admin`), backed by `components.schemas.Account` (including optional member projection fields `user_id`, `membership_id`, `email`, `display_name`, `role`, `roles`, `status`, `auth_type`). Reads serve from the cloud store while bot devices are offline; mutations validate JSON bodies with RFC 6901 `422` pointers, enforce idempotency (`Idempotency-Key`), protect against demoting/removing the last `owner` (`409`), update `accounts`/`users`/`memberships`/`grants` and Casbin `g, user:<id>, role:<role>, acct:<id>` rows transactionally (calling `ReloadPolicy` + `NotifyChange` on commit), enqueue ordered device commands via `ports.Commands`, and return `404` for any cross-tenant account or member reference.
- **Platform Admin control-plane separation (`CR-014`, `D-075`, `D-076`):** tenant/user BYOK keys remain tenant-scoped credentials in the account domain (`credential:read|write|admin|use`, backed by the tenant vault / `SecretsVault`) and are never copied into HuGo's platform key pool. Platform-managed inference credentials, OTel/Bifrost admin config, and maintenance controls live only in the platform domain `*` behind `platform_admin`, `platform_maintenance`, `platform_secret`, `platform_otel`, and `platform_bifrost` objects. The planned `platform-admin@hugo.test` persona is a user-facing alias over the canonical `operator` grant until the implementation ticket migrates seed + verify fixtures.
- **Model selection governance (`CR-010`, `D-068`):** Casbin authorizes CRUD access to `model_profile` (`read`/`write`/`admin`) and `model_policy` (`read`/`admin`), where `member` may write only own `scope='user'` and `scope='bot'` profiles and `scope='account'` or `locked_by_org=true` mutations require `model_profile:admin`. Independently of role, every run selection passes `account_model_policies` evaluation (strictest-wins across account default, role override, and bot override): under `cloud_auto_only` (Auto Lockdown), both `hugo-cloud` and synced local `hugod` refuse any non-`cloud` mode, custom profile text, or `local:*` model with `403 model_policy_violation` and record an `audit_events` entry. Cross-tenant `profile_id`, `bot_id`, `conversation_id`, or `selection_id` references always return `404`.
- **Usage metering & billing access (`CR-012`, `D-074`) with credential-source separation (`CR-014`, `D-076`):** All CR-012 usage summary, export, budget, per-run receipt, and rate-card endpoints reuse existing Casbin `(obj, act)` pairs (`billing:read`, `billing:admin`, `run:read`, `platform:admin`). Every usage query is scoped strictly by `ports.RequireAccount(ctx)`, and each metered run records `credential_source = tenant_byok | platform_managed | platform_none` in receipts/logs so BYOK runs stay tenant-isolated and never consume platform inference quotas or markup; cross-tenant `runId` or `botId` filters return `404` (never leaking another tenant's spend or existence), and callers lacking `billing:read`/`billing:admin` receive `403 forbidden`.
- **Audit trail access (`API-AUDIT`):** `GET /api/v1/audit/events` (`listAuditEvents`) and `GET /api/v1/audit/export` (`exportAuditEvents`) are `x-status: implemented` and served by `internal/cloud/api/audit` on both `hugo-cloud` (`WireApp` in `cmd/hugo-cloud/wire.go`) and `hugod` (`WireHugod` in `cmd/hugod/wire.go`, plus `audit.list`/`audit.export`/`audit.verify` bot command appliers). Enforced by Casbin `(audit, read)` (`owner` and `admin` allowed; `member`/`viewer`/`approver` receive `403 forbidden`), scoped strictly by active account, and failing closed with `404 not_found` on cross-tenant account selectors or cross-tenant `bot_id` filters without exposing `account_id` or secret material.

### Role × object × action matrix

| obj | act | owner | admin | member | viewer | approver | operator | operations |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `account` | `admin` | allow | allow | deny | deny | deny | deny | updateAccount |
| `account` | `read` | allow | allow | allow | allow | deny | deny | getAccount |
| `api_key` | `admin` | allow | allow | deny | deny | deny | deny | listApiKeys, createApiKey, revokeApiKey |
| `approval` | `answer` | allow | allow | allow | deny | allow | deny | answerApproval |
| `approval` | `read` | allow | allow | allow | allow | allow | deny | listApprovals, getApproval |
| `audit` | `read` | allow | allow | deny | deny | deny | deny | listAuditEvents, exportAuditEvents |
| `billing` | `admin` | allow | allow | deny | deny | deny | deny | createCheckout, putBillingBudget (CR-012) |
| `billing` | `read` | allow | allow | deny | deny | deny | deny | getBalance, listUsage, listInvoices, getUsageSummary, exportUsage, getBillingBudget, listPriceList (CR-012) |
| `blob` | `read` | allow | allow | allow | allow | deny | deny | getBlob |
| `blob` | `write` | allow | allow | allow | deny | deny | deny | createBlobUpload |
| `bot` | `admin` | allow | allow | deny | deny | deny | deny | deleteBot |
| `bot` | `read` | allow | allow | allow | allow | allow | deny | listBots, getBot, getBotGrants, exportBot |
| `bot` | `write` | allow | allow | allow | deny | deny | deny | createBot, importBot, updateBot, putBotInstructions, putBotGrants, setBotPlacement |
| `browser_backend` | `admin` | allow | allow | deny | deny | deny | deny | createBrowserBackend, updateBrowserBackend, deleteBrowserBackend (CR-007) |
| `browser_backend` | `read` | allow | allow | allow | allow | deny | deny | listBrowserBackends, getBrowserBackend (CR-007) |
| `browser_backend` | `write` | allow | allow | allow | deny | deny | deny | testBrowserBackend (CR-007) |
| `browser_routing` | `admin` | allow | allow | deny | deny | deny | deny | putOrgBrowserRouting (CR-007) |
| `browser_routing` | `read` | allow | allow | allow | allow | deny | deny | getOrgBrowserRouting, getBotBrowserRouting, previewBrowserRouting (CR-007) |
| `browser_routing` | `write` | allow | allow | allow | deny | deny | deny | putBotBrowserRouting, deleteBotBrowserRouting (CR-007) |
| `channel` | `read` | allow | allow | allow | allow | deny | deny | listChannels, getChannel |
| `channel` | `write` | allow | allow | allow | deny | deny | deny | createChannel, updateChannel, putChannelMembers, sendChannelMessage |
| `computer` | `admin` | allow | allow | deny | deny | deny | deny | deleteComputer |
| `computer` | `control` | allow | allow | allow | deny | deny | deny | restartComputerBrowser, openComputerTerminal, listComputerFiles, readComputerFile, writeComputerFile, listComputerProcesses, killComputerProcess (plus control/takeover capability on openComputerScreen) |
| `computer` | `read` | allow | allow | allow | allow | deny | deny | listComputers, getComputer, openComputerScreen (view-only without `computer:control`) |
| `computer` | `write` | allow | allow | allow | deny | deny | deny | createComputer, updateComputer, wakeComputer, sleepComputer |
| `conversation` | `read` | allow | allow | allow | allow | allow | deny | listConversations, getConversation, listMessages |
| `conversation` | `write` | allow | allow | allow | deny | deny | deny | createConversation, sendMessage, selectRunModel, createConversationRun |
| `device` | `admin` | allow | allow | deny | deny | deny | deny | revokeDevice |
| `device` | `read` | allow | allow | allow | allow | deny | deny | listDevices, getDevice |
| `device` | `write` | allow | allow | allow | deny | deny | deny | approveDeviceLink |
| `entitlement` | `read` | allow | allow | allow | allow | deny | deny | getEntitlements |
| `event` | `read` | allow | allow | allow | allow | allow | deny | openEventStream |
| `inference` | `use` | allow | allow | allow | deny | deny | deny | listInferenceModels, createChatCompletion, createResponse, createEmbedding, selectInferenceModel, evictStagedSelection |
| `mcp_gateway` | `use` | allow | allow | allow | deny | deny | deny | mcpGateway |
| `mcp_server` | `read` | allow | allow | allow | allow | deny | deny | listMcpServers, getMcpServer, listMcpTools |
| `mcp_server` | `write` | allow | allow | allow | deny | deny | deny | createMcpServer, parseMcpPaste, updateMcpServer, deleteMcpServer, testMcpServer, putMcpToolPolicy, startMcpOAuth |
| `member` | `admin` | allow | allow | deny | deny | deny | deny | inviteMember, updateMemberRole, removeMember |
| `member` | `read` | allow | allow | allow | allow | deny | deny | listMembers |
| `memory` | `read` | allow | allow | allow | allow | deny | deny | listMemoryFiles, readMemoryFile, getSharedMemory |
| `memory` | `write` | allow | allow | allow | deny | deny | deny | writeMemoryFile, undoMemoryChange, putSharedMemory |
| `model_policy` | `admin` | allow | allow | deny | deny | deny | deny | putAccountModelPolicy, deleteAccountModelPolicyOverride |
| `model_policy` | `read` | allow | allow | allow | allow | deny | deny | getAccountModelPolicy, getEffectiveModelPolicy |
| `model_profile` | `admin` | allow | allow | deny | deny | deny | deny | createAccountModelProfile, updateLockedModelProfile, deleteLockedModelProfile |
| `model_profile` | `read` | allow | allow | allow | allow | deny | deny | listModelProfiles, getModelProfile, listSelectableModels, testModelProfile |
| `model_profile` | `write` | allow | allow | allow | deny | deny | deny | createModelProfile, updateModelProfile, deleteModelProfile |
| `oidc_provider` | `admin` | allow | allow | deny | deny | deny | deny | listOidcProviders, createOidcProvider, updateOidcProvider, testOidcProvider |
| `platform` | `admin` | deny | deny | deny | deny | deny | allow | putEntitlementOverrides, putPlan, putPriceListEntry (CR-012), putPlatformTokenPolicy (CR-017) |
| `platform` | `read` | deny | deny | deny | deny | deny | allow | getFleetDetail, listPlans, getPrivateOpenAPIJSON, getPrivateOpenAPIYAML (CR-016), listPlatformTokenPolicies (CR-017) |
| `platform_admin` | `admin` | deny | deny | deny | deny | deny | allow | removePlatformAdmin |
| `platform_admin` | `read` | deny | deny | deny | deny | deny | allow | listPlatformAdmins |
| `platform_admin` | `write` | deny | deny | deny | deny | deny | allow | createPlatformAdmin, updatePlatformAdmin |
| `platform_bifrost` | `admin` | deny | deny | deny | deny | deny | allow | reloadPlatformBifrostConfig, restartPlatformBifrost, revokePlatformBifrostProviderSecret |
| `platform_bifrost` | `read` | deny | deny | deny | deny | deny | allow | getPlatformBifrostStatus, getPlatformBifrostConfig, listPlatformBifrostProviders, testPlatformBifrostProvider |
| `platform_bifrost` | `write` | deny | deny | deny | deny | deny | allow | putPlatformBifrostConfig, validatePlatformBifrostConfig, putPlatformBifrostProviderSecret |
| `platform_maintenance` | `read` | deny | deny | deny | deny | deny | allow | getPlatformMaintenance |
| `platform_maintenance` | `write` | deny | deny | deny | deny | deny | allow | putPlatformMaintenance |
| `platform_otel` | `admin` | deny | deny | deny | deny | deny | allow | reloadPlatformOtelConfig, restartPlatformOtel |
| `platform_otel` | `read` | deny | deny | deny | deny | deny | allow | getPlatformOtelStatus, getPlatformOtelConfig |
| `platform_otel` | `write` | deny | deny | deny | deny | deny | allow | putPlatformOtelConfig, validatePlatformOtelConfig |
| `platform_secret` | `admin` | deny | deny | deny | deny | deny | allow | revokePlatformSecret |
| `platform_secret` | `read` | deny | deny | deny | deny | deny | allow | listPlatformSecrets |
| `platform_secret` | `write` | deny | deny | deny | deny | deny | allow | createPlatformSecret, rotatePlatformSecret |
| `plugin` | `admin` | allow | allow | deny | deny | deny | deny | installPlugin, updatePlugin, uninstallPlugin |
| `plugin` | `read` | allow | allow | allow | allow | deny | deny | listInstalledPlugins, getInstalledPlugin |
| `policy` | `admin` | allow | allow | deny | deny | deny | deny | putPolicyRules, testPolicyRules |
| `policy` | `read` | allow | allow | allow | allow | deny | deny | listPolicyRules |
| `registry` | `admin` | allow | allow | deny | deny | deny | allow | claimPublisher, addPublisherKey, revokeRegistryVersion |
| `registry` | `read` | allow | allow | allow | allow | deny | deny | searchRegistry, getRegistryPlugin, listRegistryVersions, getMyPublisher |
| `registry` | `write` | allow | allow | allow | deny | deny | deny | publishPlugin |
| `routine` | `read` | allow | allow | allow | allow | deny | deny | listRoutines, getRoutine, listRoutineRuns, getRoutineWebhook |
| `routine` | `write` | allow | allow | allow | deny | deny | deny | createRoutine, updateRoutine, deleteRoutine, runRoutineNow, rotateRoutineWebhook |
| `run` | `read` | allow | allow | allow | allow | deny | deny | getRun, streamRunEvents, getRunUsage (CR-012) |
| `run` | `write` | allow | allow | allow | deny | deny | deny | cancelRun |
| `scim` | `admin` | allow | deny | deny | deny | deny | deny | scimListUsers, scimCreateUser, scimGetUser, scimPatchUser, scimDeleteUser, scimListGroups, scimCreateGroup, scimPatchGroup, scimDeleteGroup |
| `self` | `read` | allow | allow | allow | allow | allow | deny | getMe, getMyPermissions, getMyProfile, listMyAuthMethods, listMyTokens, listReauthRequests, listNotificationEndpoints (CR-017) |
| `self` | `write` | allow | allow | allow | allow | allow | deny | logout, registerPushToken, deletePushToken, updateMyProfile, completeAppAuthHandoff, revokeMyToken, approveReauthRequest, markNotificationRead (CR-017) |
| `sign_in` | `read` | allow | allow | allow | allow | deny | deny | listSignInRequests |
| `sign_in` | `write` | allow | allow | allow | deny | deny | deny | takeOverSignIn, finishSignIn, cancelSignIn |
| `skill` | `read` | allow | allow | allow | allow | deny | deny | listSkills, getSkill, listSkillRevisions |
| `skill` | `write` | allow | allow | allow | deny | deny | deny | createSkill, importSkill, putSkill, deleteSkill, rollbackSkill, testSkill |
| `teach` | `read` | allow | allow | allow | allow | deny | deny | getTeachDraft |
| `teach` | `write` | allow | allow | allow | deny | deny | deny | startTeachSession, stopTeachSession, saveTeachDraft |

### Planned CR-003 Casbin extensions (AUTH-CASBIN-MODEL, CAP-A2A-API, CAP-KNOWLEDGE-API, CAP-VAULT-API)

Added to `config/casbin/policy.csv` by `AUTH-CASBIN-MODEL` and verified with allow/deny matrix tests in `AUTH-MATRIX-TEST` and the owning `CAP-*` API tickets (`D-042`, `D-043`, `D-044`):

| obj | act | owner | admin | member | viewer | approver | operator | operations / checks |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `assignment` | `read` | allow | allow | allow | allow | allow | deny | listAssignments, getAssignment |
| `assignment` | `write` | allow | allow | allow | deny | deny | deny | createAssignment, cancelAssignment |
| `bot` | `delegate` | allow | allow | allow | deny | deny | deny | A2A runtime `delegate`, `message_bot`, `spawn_subagents` (paired with `bot_grants` `kind='delegate'` or shared channel; same-tenant only, cross-tenant → 404) |
| `knowledge` | `read` | allow | allow | allow | allow | deny | deny | listKnowledgeEntries, getKnowledgeEntry, listKnowledgeRevisions, listMemoryJournal |
| `knowledge` | `write` | allow | allow | allow | deny | deny | deny | putKnowledgeEntry, undoKnowledgeEntry, proposeKnowledgeEntry (member scoped to `agent_knowledge` / `task_knowledge`; `global_knowledge` writes require `knowledge:admin`) |
| `knowledge` | `admin` | allow | allow | deny | deny | deny | deny | approveKnowledgeProposal, rejectKnowledgeProposal, promoteKnowledgeEntry, putGlobalKnowledgeEntry, deleteKnowledgeEntry |
| `credential` | `read` | allow | allow | allow | deny | deny | deny | listCredentials, getCredential (metadata ONLY — never returns plaintext secrets) |
| `credential` | `write` | allow | allow | allow | deny | deny | deny | createCredential, updateCredential, rotateCredential, deleteCredential, putCredentialGrants (member scoped to own user-scoped or granted-bot credentials) |
| `credential` | `admin` | allow | allow | deny | deny | deny | deny | manage account-scoped credentials and org vault bindings |
| `credential` | `use` | allow | allow | allow | deny | deny | deny | daemon-only runtime resolution (`browser_use_credential`, `skill_run_script` `secrets[]`) paired with `credential_grants` + `site_patterns` origin check + `policy.Decide` |
| `skill` | `admin` | allow | allow | deny | deny | deny | deny | approveSkillScript, revokeSkillScriptApproval (members may approve scripts on their own authored bot skills; org/plugin/imported scripts respect org policy) |

### Public operations (`security: []`)

| operationId | Reason |
| --- | --- |
| `ssoStart` | starts the OIDC redirect before any session exists |
| `ssoCallback` | IdP redirect target; authenticated by single-use state |
| `login` | exchanges an id_token for a session |
| `chooseAccount` | authenticated by the signed short-lived chooser ticket in the body |
| `refreshSession` | authenticated by the refresh token in the body |
| `startDeviceLink` | device has no credential yet; rate limited per IP |
| `pollDeviceLink` | authenticated by the device code and Ed25519 proof in the body |
| `receiveWebhook` | authenticated by the per-endpoint HMAC signature header |
| `receiveInboundEmail` | authenticated by the mail provider signature |
| `receiveBillingWebhook` | authenticated by the billing provider signature |
| `mcpOAuthCallback` | OAuth redirect target; authenticated by single-use state |
| `getFleetHealth` | status page must work logged out (VER-024) |
| `openTunnel` | authenticated by the Ed25519 device challenge inside the WebSocket handshake |
| `listPublicAuthProviders` | login screen discovers enabled SSO and Google providers before any session exists (CR-017) |
| `startAppAuthHandoff` | app or CLI initiates PKCE web-login loopback handoff before any session exists; rate limited per IP (CR-017) |
| `exchangeAppAuthHandoff` | app or CLI exchanges single-use handoff code with PKCE S256 verifier before any session exists (CR-017) |
| `createReauthRequest` | headless companion or subagent requests re-authentication with Ed25519 device or expiring token proof; rate limited (CR-017) |
| `pollReauthRequest` | headless companion or subagent polls approved reauth request with Ed25519 device or challenge proof in the body (CR-017) |

## 6. Test tokens and fixtures

Fake IdP in `hugo-fakes` (`/fake/idp`, `cmd/hugo-fakes/idp/idp.go`) with one subject per seeded persona in `fixtures/data/idp/users.yaml` (plus `unverified@acme.test`, `nogroups@acme.test`, `multi@acme.test`), OIDC discovery (`/.well-known/openid-configuration`), `/authorize` (`login_hint` auto-approval, PKCE `S256`), `/token` (single-use code + PKCE `S256` verification), `/jwks`, and `/userinfo`; recorded RS256 `id_token` fixtures under `fixtures/data/idp/tokens/` (`jwks.json`, `metadata.json`, `good.jwt`, `expired.jwt`, `wrong_issuer.jwt`, `wrong_audience.jwt`, `bad_signature.jwt`, `unverified_email.jwt`, `unknown_user.jwt`, `multi_account.jwt`, `no_groups.jwt`). `G-VERIFY` signs in through the fake IdP for every persona.

`hugo dev token --user <email> [--account acme] [--ttl 15m]` (`cmd/hugo/dev/token.go`) mints EdDSA session JWTs (`alg: EdDSA`, `kid`, `iss`, `aud: hugo-api`, `sub: user:<email>`, `acct`, `account`, `sid`, `email`, `env`, `token_use: test_session`, `iat`, `exp`) signed with `SESSION_SIGNING_KEY` (precedence: env > `config/<env>.env` > deterministic local fallback; see `D-008`). It refuses with exit `1` and zero token/email output whenever `HUGO_ENV` is not `local`, `ci`, or `dev`.

## 7. `ssokit` integration (`AUTH-SSOKIT-DEP`, G-001 resolved)

`github.com/ttec-digital-humanify/ssokit` is vendored unchanged in `HUGO/reference/ssokit/ssokit` (verified with `go test ./...`, including `portable_test.go`) and wired in root `go.mod` via `replace github.com/ttec-digital-humanify/ssokit => ./HUGO/reference/ssokit/ssokit` without editing `HUGO/**`.

Verified kit interfaces implemented by downstream tickets:
- `link.Directory` (8 methods, `AUTH-DIRECTORY`): `AccountBySubject`, `AccountsByLogin`, `Account`, `BindSubject`, `GroupRoles`, `ApplySync`, `TouchLogin`, `AppendEvent`.
- `provider.Store` (4 methods, `AUTH-PROVIDER-STORE`): `List`, `Get`, `Put`, `EnabledByIDP`.

`internal/auth/kit/` wraps `ssokit` with `kit.New` (static issuers JSON/map and/or `provider.Store`, `oidc.Validator`, `oidc.Browser`, `link.Linker`), re-exports `Directory`, `ScopePolicy`, `ProviderStore`, `StateStore`, provides the `UnimplementedDirectory` skeleton, implements every §4 error mapping (`MapError`, `MapSCIMError`, `WriteError` with identical 401 `invalid_credentials` for all link refusals), and instruments `Start`, `Complete`, `Validate`, and `Link` with `hugo.auth.*` spans and `hugo.auth.logins` (`internal/telemetry`). `scripts/lint/authlibs.sh` fails on any third-party auth SDK import or direct `go-oidc`/`golang.org/x/oauth2` import outside `ssokit`.

`internal/auth/providers/` (`AUTH-PROVIDER-STORE`) implements both `ssokit` persistence contracts and wires them into `cmd/hugo-cloud/wire.go` via `WireApp` (`auth.provider_store`, `auth.state_store` on `App.Repos`):
- `Store` (`store.go`) implements `provider.Store` (`List`, `Get`, `Put`, `EnabledByIDP`, plus tenant-scoped `Delete`) over `oidc_providers`. `Put` runs `provider.Normalize`/`provider.Validate`, validates non-empty `secret_ref` via `ports.ParseSecretRef` (`env:`, `gsm:`, `keychain:` only — raw secrets are refused without echoing the input), and enforces at most one enabled provider per `idp` atomically inside a transaction (`ErrDuplicateEnabledIDP` / `ports.ErrConflict`, serialized with `pg_advisory_xact_lock` on PostgreSQL). Tenant-scoped reads/deletes require `ports.RequireAccount(ctx)` and return `ErrNotFound` (404) across accounts; `ResolveSecret`/`SecretResolver` resolves `secret_ref` on demand via `ports.Secrets` (empty ref allowed for public PKCE clients); `ToAPI`/`ToAPIList`/`GetAPI`/`ListAPI` project onto generated `gen.OidcProvider` so serialized API responses contain neither `secret_ref` nor any client secret.
- `StateStore` (`state.go`) implements `oidc.StateStore` (`Put`, `Take`, plus typed `Consume` and `PruneExpired`) over the shared `sso_states` table so any API replica can complete a login started on another replica. Each state is single-use (atomic `DELETE ... WHERE state = ? AND expires_at > ? RETURNING ...` via `corestore.SSOStateRepo.Consume`), capped at the 10-minute `DefaultStateTTL`, and envelope-encrypted at rest with a per-state 32-byte AES-256-GCM DEK wrapped by the KMS `tokens` key (`env:KMS_KEY_TOKENS`, via `vault.KeyWrapper` supporting both `LocalKeyRing` key rotation and `GCPKMSWrapper`). Both DEK-wrap AAD and payload AAD bind the `state` key, and authenticated `Pending.Expires` is re-checked after decryption. Structured `auth.auth_provider_store` logs never record `secret_ref`, client secrets, PKCE verifiers, nonces, raw state tokens, or key material.

`internal/auth/directory/` (`AUTH-DIRECTORY`) implements `link.Directory` (`directory.go`) and `link.ScopePolicy` (`scope.go`) over HUGO's PostgreSQL/SQLite tables (`users`, `memberships`, `grants`, `sso_group_mappings`, `audit_events`):
- Each `link.Account` maps to one `(membership, user)` pair (`Account.ID = memberships.id`, `Account.Org = memberships.account_id`, `Account.Host = AccountHost`), so multi-account users link every active account for the chooser.
- `BindSubject` compare-and-sets `(idp, idp_subject)` on `users` only when `auth_type = 'sso'`, `idp_subject` is empty/NULL, and `idp` is empty/NULL or matches `idp`, writing the hash-chained `sso_bound` row to `audit_events` in the same transaction; concurrent first logins with a different subject return `(false, nil)` (`link.ErrBindRace`, mapped to `401 invalid_credentials`) and write nothing.
- `GroupRoles` reads only `sso_group_mappings` for `(account_id = org, idp, idp_group IN groups)`. `DefaultScopePolicy` (`ScopePolicyChecker`) derives tenant-assignable roles from `config/casbin/policy.csv` (excluding roles holding `platform` permissions so `operator` can never be assigned by a tenant group mapping) and requires `m.Org == org`, `m.ScopeType == "acct"`, and `m.ScopeID == org` (no `*` or `platform` scopes).
- `ApplySync` runs in one transaction (with per-user PostgreSQL advisory locking), deletes only `granted_by = sso:<idp>` rows, ignores duplicate grant conflicts idempotently, invokes the optional transactional `OnGrantsChanged` hook (for `AUTH-GRANT-SYNC`), and writes hash-chained `role_granted`/`role_revoked` rows in the same transaction. `AppendEvent` writes hash-chained `sso_unknown_user` rows (compatible with `approvals.AuditChain.Verify`) without ever persisting or logging an e-mail address. Because `0001_core.sql` `users` has no `last_login_at` column, `TouchLogin` verifies membership existence and tracks the stamp in-process. `directory.WireApp` registers `auth.directory` and `auth.scope_policy` on `app.App.Repos` (deferred from `cmd/hugo-cloud/wire.go` until `G-046` resolves the Docker build context for `ssokit`).

`internal/auth/provideradmin/` (`AUTH-PROVIDER-API`) serves the four tenant-scoped OIDC provider admin operations in `api/openapi/paths/oidc.yaml` (`listOidcProviders`, `createOidcProvider`, `updateOidcProvider`, `testOidcProvider` — all `x-status: implemented`, `x-authz: {obj: oidc_provider, act: admin}`, using generated `api/gen` types) and wires into `cmd/hugo-cloud/wire.go` via `WireApp` right alongside `authproviders.WireApp`:
- Validation & secret hygiene: requests normalize and validate through `ssokit`'s `provider.Normalize` / `provider.Validate` (`kit.WriteError` → `422 validation_failed` with JSON pointer), require `https://` on `issuer` and `redirect_uris` (loopback `http://` only with explicit `AllowLoopbackHTTP` opt-in for local/test harnesses), reject embedded `url.Userinfo` credentials (`422` `/issuer` or `/redirect_uris/<idx>`), enforce `ports.ParseSecretRef` (`env:`, `gsm:`, `keychain:` only), reject raw secret keys (`client_secret`, `secret`, `password`, etc.) with `422` without echoing input, scope `Idempotency-Key` retries per `(accountID, principal.Subject)` after Casbin enforcement (rejecting empty/whitespace-only/duplicate headers with `400`), support ULID cursor pagination (`cursor`, `limit`, RFC 8288 `Link` header) on `listOidcProviders`, and project every response onto `gen.OidcProvider` / `gen.OidcProviderList` / `gen.OidcProviderTestResult` with `Cache-Control: no-store` so `secret_ref`, client secrets, and `account_id` never appear in any HTTP body or `auth.auth_provider_api` structured log.
- Issuer reachability probe (`testOidcProvider`): invokes `ssokit`'s `oidc.ProbeIssuer` strictly bounded to `DefaultProbeTimeout` (`5s`) over both context deadline and an SSRF-hardened HTTP client (`Proxy: nil`, DNS-pinned `DialContext`, `CheckRedirect` blocking HTTPS→HTTP downgrades and >5 redirects, and request-level validation across discovery, redirects, and `jwks_uri` that blocks loopback unless `AllowLoopbackHTTP`, RFC1918 private, link-local/`169.254.0.0/16` cloud metadata, CGNAT, multicast, unspecified, and obfuscated IPs); returns `200` `OidcProviderTestResult` (`reachable`, `discovery_reachable`, `jwks_reachable`, `checked_at`, `latency_ms`) when discovery and JWKS succeed, and `503 upstream_unavailable` (`oidc.ErrProviderUnavailable`) when the issuer is unreachable, slow (>5s), SSRF-blocked, or serves invalid discovery/JWKS.
- Authorization & tenant isolation: `NewHandler` and `WireApp` fail closed whenever `!LocalMode && Enforcer == nil` (zero `if role ==` checks); Casbin permits `owner`/`admin` and denies `member` (`403 forbidden`), while cross-tenant `updateOidcProvider` and `testOidcProvider` calls return `404 not_found` via `enforcer.RejectCrossTenant` without executing an upstream probe and record email-free, target-name-free refusal rows in `audit_events`.

`internal/auth/web/` (`AUTH-START-CB`) implements the public browser OIDC start/callback handlers, EdDSA session/chooser issuer, and rotating refresh endpoint (`ssoStart`, `ssoCallback`, and `refreshSession` marked `x-status: implemented` in `api/openapi/paths/auth.yaml`, wired in `cmd/hugo-cloud/wire.go` via `authweb.WireApp` right after `authproviders.WireApp`):
- `Handler.SsoStart` (`start.go`, `GET /api/v1/auth/sso/start`): validates `return_to` strictly against the enabled provider's `redirect_uris` allowlist (answering `422 validation_failed` with `pointer: "/return_to"` on any disallowed or malformed URI, never following open redirects), delegates PKCE `S256`, state, nonce, and authorize URL construction exclusively to `ssokit` (`kit.Kit.Start`), forwards optional `login_hint`, binds allowlisted app landing targets across API replicas via a short-lived EdDSA-signed `HttpOnly` `hugo_sso_return` cookie, and responds `302 Found` with `Cache-Control: no-store`.
- `Handler.SsoCallback` (`callback.go`, `GET /api/v1/auth/sso/callback`): consumes single-use state and exchanges the authorization code via `kit.Kit.Complete` (answering `401 invalid_state` on missing, expired, or consumed state), validates the ID token and nonce and links accounts via `kit.Kit.ValidateAndLink` (answering the single uniform `401 invalid_credentials` body on every link or token refusal without logging tokens, secrets, authorization codes, or e-mail addresses), returns `202 Accepted` `ChooserChallenge` (5-minute EdDSA chooser ticket with `token_use: "chooser"`, or `302` `/login?choose_account=1` with `HttpOnly` `hugo_chooser` cookie on HTML browser navigations) when multiple active accounts match, or issues a single-account session (`200 OK` `Session` JSON or `302` to the re-validated allowlisted `return_to` on browser navigations) and sets the `HttpOnly` `hugo_refresh` cookie.
- `SessionService` and `Handler.RefreshSession` (`session.go`, `POST /api/v1/auth/refresh`): issues 15-minute EdDSA access JWTs (`alg: EdDSA`, `token_use: "session"`, `sub: user:<id>`, `acct`, `sid`) signed with `SESSION_SIGNING_KEY` (same key resolution as `internal/authz/enforcer`) and 32-byte random refresh tokens stored strictly as lowercase hex SHA-256 digests (`HashRefreshToken`) in `sessions`. `RotateRefresh` accepts either JSON `refresh_token` or the `hugo_refresh` cookie, performs an atomic single-use CAS rotation (`WHERE id = ? AND refresh_hash = ? AND revoked_at IS NULL`, with `SELECT ... FOR UPDATE` and PostgreSQL `app.account_id` RLS context), and on replay of any rotated or revoked refresh token revokes every active session for `(user_id, account_id)` before answering `401 invalid_credentials`. Structured `auth.auth_start_cb` logs omit tokens, secrets, codes, and e-mail addresses.

`internal/auth/scim/users/` (`AUTH-SCIM-USERS`) implements RFC 7643/7644 SCIM 2.0 Users provisioning (`scimListUsers`, `scimCreateUser`, `scimGetUser`, `scimPatchUser`, `scimDeleteUser`) wired into `cmd/hugo-cloud/wire.go` via `scimusers.WireApp`:
- Every operation is marked `x-status: implemented` in `api/openapi/paths/scim.yaml` with `x-authz: {obj: scim, act: admin}`, accepts bearer authentication via `scimBearer` / `apiKey` (`hugo_sk_…` API key scoped `scim:admin`) or `session` (owner JWT), and enforces Casbin authorization (no role checks in code); non-owner callers (`admin`, `member`, `viewer`, `approver`) and API keys lacking `scim:admin` receive `403`, unauthenticated or revoked tokens receive `401`, and cross-tenant lookups return `404` (`application/scim+json`) byte-identical to missing resources while recording a redacted `cross_tenant` refusal audit event without ever logging bearer tokens or e-mail addresses.
- `scimCreateUser` (`POST /scim/v2/Users`) parses payloads with `ssokit/scim.Flatten` and `ssokit/scim.ActiveOf`, atomically creates `users` (`auth_type: "sso"`, unbound `idp`/`idp_subject` so `ssokit/link.Linker` binds on first IdP sign-in) + tenant `memberships` + hash-chained `audit_events` (`scim.user.created`), returns `201 Created` (`application/scim+json`) with `Location: /scim/v2/Users/{id}`, enforces case-insensitive uniqueness with `409` `scimType: "uniqueness"`, and supports `Idempotency-Key`.
- `scimListUsers` (`GET /scim/v2/Users`) scopes strictly to caller tenant memberships, evaluates `ssokit/scim.ParseEq` `eq` filters (`userName`, `emails.value`/`emails`/`email`/`mail`, `displayName`, `externalId`, `id`, `active`) with `IS NOT NULL` guards so empty filter values match 0 rows instead of `NULL` columns, returns `400` `scimType: "invalidFilter"` on unsupported syntax or attributes, and supports RFC 7644 `startIndex`/`count` pagination.
- `scimPatchUser` (`PATCH /scim/v2/Users/{id}`) applies RFC 7644 patch operations via `ssokit/scim.ApplyPatch`, `scim.Flatten`, and `scim.ActiveOf`, rejecting removal/clearing of required `userName` with `400 invalidValue`. For single-tenant users, setting `active: false` atomically disables the user (`users.status = "disabled"`), revokes active tenant `sessions`, removes tenant `grants` and Casbin `g` groupings, and records `scim.user.deactivated`. For shared multi-tenant users (`memberships` in another account), global `userName`/`emails`/`displayName`/status mutations are rejected with `409 mutability`, and `active: false` deactivates strictly within the caller's tenant (revoking only caller-tenant `sessions`, deleting caller-tenant `push_tokens`, `grants`, Casbin `g` rows, and `memberships`) without disabling the global `users` row. Both `scimPatchUser(active=false)` and `scimDeleteUser` enforce last-owner protection (`409 mutability` if target is the sole active `owner` in the tenant), reload Casbin / notify peer replicas strictly post-commit to avoid SQLite single-connection deadlocks, and emit RFC 9457 `application/problem+json` on `500` matching `components/responses/Internal`.
- `scimDeleteUser` (`DELETE /scim/v2/Users/{id}`) enforces last-owner protection (`409 mutability`), atomically removes tenant `grants`, Casbin `g` groupings, `push_tokens`, `sessions`, and `memberships` (deleting the `users` row inside a savepoint only when no sibling tenant memberships remain, preserving sibling-tenant users), records `scim.user.deleted`, reloads Casbin post-commit, and returns `204 No Content`.

`internal/auth/scim/groups/` (`AUTH-SCIM-GROUPS`) implements RFC 7643/7644 SCIM 2.0 Groups provisioning (`scimListGroups`, `scimCreateGroup`, `scimPatchGroup`, `scimDeleteGroup`) mapped to `grants` and Casbin `g` rows, wired into `cmd/hugo-cloud/wire.go` via `scimgroups.WireApp`:
- Group state, memberships, case-insensitive display-name uniqueness, and deleted-mapping tombstones are persisted in the database (`scim_groups` and `scim_group_members`, lazily initialized on first DB access so `corestore.OpenLazy` startup never performs eager network I/O and retries cleanly on transient failures) and serialized per account via PostgreSQL `pg_advisory_xact_lock` (sharing the `hugo:accounts:acct:<account_id>` lock key with `internal/cloud/api/accounts` and `internal/auth/scim/users`) so multi-replica API pods and restarts share consistent state.
- Every operation is marked `x-status: implemented` in `api/openapi/paths/scim.yaml` with `x-authz: {obj: scim, act: admin}`, accepts `scimBearer`, `apiKey` (`scim:admin`), or `session` (owner JWT), and enforces Casbin authorization with zero role checks in code; non-owner callers (`admin`, `member`, `viewer`, `approver`) receive `403 forbidden`, unauthenticated callers receive `401 invalid_credentials`, and cross-tenant group or member references return `404` (`application/scim+json`) byte-identical to missing resources while recording a redacted `cross_tenant` refusal audit event.
- `scimListGroups` (`GET /scim/v2/Groups`) scopes strictly to caller tenant groups (hydrating pre-configured `sso_group_mappings` alongside SCIM-created groups and excluding disabled/removed users), supports `ssokit/scim.ParseEq` `eq` filters (`displayName`, `externalId`, `id`, `members.value`) returning `400 invalidFilter` on unsupported syntax or attributes, and supports RFC 7644 `startIndex`/`count` pagination.
- `scimCreateGroup` (`POST /scim/v2/Groups`) hydrates `sso_group_mappings` inside the transaction, validates `displayName`, enforces tenant-scoped case-insensitive uniqueness (`409 uniqueness`), validates initial `members` belong to the caller's tenant and have `users.status = 'active'` (`400 invalidValue` for disabled users, `404` for non-members), matches `sso_group_mappings.idp_group` case-insensitively, reconciles grants when superseding a hydrated `from_mapping` placeholder (revoking `sso:<idp>` grants for omitted hydrated members while preserving sibling-backed grants and enforcing last-owner protection with `409 mutability`), applies mapped roles via `grants.Apply` (`granted_by = sso:<idp>`) after `directory.ScopePolicyChecker` validation in one transaction with hash-chained `scim.group.created` audit, reloads Casbin post-commit, supports `Idempotency-Key` (aborting canceled waiters without executing mutations), and returns `201 Created` (`application/scim+json`) with `Location: /scim/v2/Groups/{id}`.
- `scimPatchGroup` (`PATCH /scim/v2/Groups/{id}`) hydrates `sso_group_mappings` inside the transaction, canonicalizes member keys case-insensitively (`"Value"` → `"value"`), treats `remove` on `path: "members"` with an empty list `[]` as a no-op, applies RFC 7644 PatchOp operations via `ssokit/scim.ApplyPatch` (supporting member `add`, `remove` by value or value-filter `members[value eq "..."]`, `replace`, and `displayName` updates), rejects adding disabled/removed users, prunes any previously-added users who were later disabled or removed before issuing grants (including on group rename), and enforces last-owner protection (`409 mutability` if revoking `owner` grants would leave zero active owners in the tenant). Every membership addition grants each `ScopePolicy`-approved `sso_group_mappings` role (matched case-insensitively) through `grants.Apply` with `granted_by = sso:<idp>`; every membership removal revokes only the `sso:<idp>`-owned grant via `grants.Apply` (preserving manual grants, other-IdP grants, and grants still backed by sibling SCIM groups in the same tenant). Groups with no `sso_group_mappings` row succeed with `200 OK` and create zero grants.
- `scimDeleteGroup` (`DELETE /scim/v2/Groups/{id}`) hydrates `sso_group_mappings` inside the transaction, enforces last-owner protection (`409 mutability`), revokes only `sso:<idp>`-owned grants for the group's members via `grants.Apply` (preserving manual/other-IdP/sibling-group grants), persists tombstones for mapping-backed groups so deleted mappings do not resurrect across replicas or restarts, records `scim.group.deleted`, reloads Casbin post-commit, and returns `204 No Content`.

## 8. Planned CR-009 Casbin policy rows & public operations (`D-051..D-058`)

Added to `config/casbin/policy.csv` by `AUTH-CASBIN-MODEL` and enforced on the corresponding Wave 11..13 OpenAPI operations:

| Object (`obj`) | Action (`act`) | owner | admin | member | approver | viewer | platform_operator | Planned operations |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `research` | `read` | allow | allow | allow | allow | allow | deny | listResearchBundles, getResearchBundle, exportResearchArtifact |
| `research` | `write` | allow | allow | allow | deny | deny | deny | createResearchBundle, cancelResearchBundle |
| `storage` | `read` | allow | allow | allow | allow | allow | deny | getStorageSummary, listStorageObjects |
| `storage` | `write` | allow | allow | allow | deny | deny | deny | pinStorageObject, unpinStorageObject, clearLocalCache |
| `storage` | `admin` | allow | allow | deny | deny | deny | deny | putStoragePolicy |
| `integration_policy` | `read` | allow | allow | allow | allow | allow | deny | listTop20Integrations, listKnownDirectory, listDomainPolicies |
| `integration_policy` | `write` | allow | allow | deny | deny | deny | deny | discoverDomainIntegrations, decideDiscoveredIntegration (owner/admin only, matching MCP server install governance) |
| `integration_policy` | `admin` | allow | allow | deny | deny | deny | deny | putDomainRoutingPolicy (including `force_browser` / `denied_connectors`) |
| `mfa_policy` | `read` | allow | allow | allow | allow | deny | deny | listMFASitePolicies |
| `mfa_policy` | `admin` | allow | allow | deny | deny | deny | deny | putMFASitePolicy |
| `signin` | `write` | allow | allow | allow | allow | deny | deny | submitSignInMFACode (`POST /api/v1/sign-in-requests/{requestId}/mfa-code`) |
| `platform` | `admin` | deny | deny | deny | deny | deny | allow | putClientVersionPolicy, putKnownDirectoryEntry |

Implemented public operation (`security: []`, delivered by `API-PLATFORM`):
- `getClientVersionPolicy` (`GET /api/v1/client/version-policy`) — `x-public-reason`: clients must check force-update policy before auth (and when an outdated client receives `426`).

## 9. CR-017 Web-Login App Auth, Token TTL/Re-Auth, Google/Gmail `ssokit` JIT, Profile & Universal Notifications

### 9.1 Web-login-first app authentication (`127.0.0.1` loopback POST + PKCE + fallback, `CAP-AUTH-WEB-LOOPBACK`)

Desktop, CLI, browser extension, and mobile clients authenticate through the cloud web login flow rather than embedding credentials or third-party auth SDKs:
- **Start (`POST /api/v1/auth/app/handoffs`, public, IP rate-limited):** Client generates a PKCE `S256` `(code_verifier, code_challenge)`, non-secret correlation `state`, and a 256-bit secret `handoff_key` (transmitting only `sha256(handoff_key)` as `handoff_key_hash`), starts an ephemeral `http://127.0.0.1:<port>/auth/callback` listener (desktop/CLI, rejecting non-loopback binds and accepting `Origin` strictly equal to `HUGO_BASE_URL`, never `*`), and receives `{handoff_id, authorize_url, callback_mode, expires_in, expires_at}` (10-minute TTL). The client opens `<authorize_url>#handoff_key=<handoff_key>` in the system browser; `/login` immediately moves `#handoff_key` into browser `sessionStorage` and strips it from `window.location` via `history.replaceState` so plaintext `handoff_key` never reaches the server.
- **Web sign-in & landing completion (`POST /api/v1/auth/app/handoffs/{handoffId}/complete`, `self:write`):** User authenticates in the system browser via standard web login (`ssoStart` → `ssoCallback`, supporting enterprise SSO and Google/Gmail `ssokit` OIDC) and lands on `/auth/app-complete`. That page mints a single-use short-lived `exchange_code` (120 s TTL) + manual `XXXX-XXXX` fallback code bound to `(handoff_id, account_id, user_id)` (echoing the stored non-secret `state`), pops `handoff_key` from `sessionStorage`, and delivers `{handoff_id, exchange_code, state}` to `POST http://127.0.0.1:<port>/auth/callback` with header `X-Hugo-Handoff-Key` (never placing raw bearer tokens or refresh tokens into URLs, query parameters, URL fragments, or browser history). Immediately displays `"Signed in — you can return to HuGo"` with a copyable one-time manual code fallback if loopback is blocked/unreachable; iOS and Android use registered native deep-link callbacks (`hugo://auth/callback?exchange_code=...&state=...`).
- **Exchange (`POST /api/v1/auth/app/handoffs/exchange`, public):** Client submits `{handoff_id, exchange_code | manual_code, code_verifier, state, handoff_key}`; server atomically consumes the `auth_handoffs` row, verifies `S256(code_verifier) == code_challenge`, `state == auth_handoffs.state`, and `sha256(handoff_key) == auth_handoffs.handoff_key_hash` in constant time, and issues an `interactive_app` session (`Session` with `token_class: "interactive_app"` and explicit `expires_at` / `max_expires_at` / `idle_expires_at`).

### 9.2 Manageable token classes, expiry policies & companion/subagent re-auth (`CAP-AUTH-TOKEN-TTL`)

Every issued credential belongs to one canonical `token_class`:

| `token_class` | Default access TTL | Default max lifetime | Default idle expiry | Re-auth mode |
| --- | --- | --- | --- | --- |
| `web_session` | `15m` | `30d` | `7d` | interactive web login / rotating refresh |
| `interactive_app` | `15m` | `30d` | `14d` | web-login loopback / deep-link re-auth |
| `companion_daemon` | `1h` | `30d` | `7d` | headless `human_handoff` via universal notification |
| `subagent_worker` | `15m` | `24h` | `1h` | `parent_or_human_handoff` preserving parked work |
| `api_key` | `90d` | `365d` | `90d` | non-renewable; explicit key rotation |

- **Two-plane bounds:** Platform operators define hard minimum/maximum bounds per `token_class` via `GET/PUT /api/v1/platform/token-policies` (`platform:read|admin`); tenant owners/admins manage account-specific TTL, max lifetime, idle expiry, and re-auth grace windows within those bounds via `GET/PUT /api/v1/token-policies` (`token_policy:read|admin`).
- **Expiry metadata & self-service revocation:** Issued sessions and `GET /api/v1/me/tokens` (`self:read`) expose `token_class`, `expires_at`, `max_expires_at`, `idle_expires_at`, `reauth_required`, and `reauth_reason`; callers revoke individual active tokens via `DELETE /api/v1/me/tokens/{tokenId}` (`self:write`).
- **Deterministic companion & subagent re-auth protocol:** When a `companion_daemon` or `subagent_worker` token expires or transitions to `reauth_required: true`, the worker parks active run/subagent state without losing work and calls `POST /api/v1/auth/reauth/requests` (`createReauthRequest`) with device Ed25519 signature or expiring token proof. `hugo-cloud` persists `reauth_requests` (`status: pending`) and notifies the owner's human-attended endpoints (`ios`, `macos`, `windows`, `android`, `web` — never companions) via the universal notification service (`auth.reauth.requested`). The human signs in via web login and approves via `POST /api/v1/auth/reauth/requests/{requestId}/approve` (`self:write`); the headless worker retrieves a fresh scoped token via `POST /api/v1/auth/reauth/requests/{requestId}/poll` (`pollReauthRequest`, uniform `401 invalid_credentials` on any bad proof) and resumes parked work.

### 9.3 Google / Gmail login via `ssokit` OIDC with verified-email JIT provisioning (`CAP-AUTH-GMAIL-JIT`)

- **Strict `ssokit` invariant (Rule `30-sso-ssokit.mdc`):** Google / Gmail sign-in uses ONLY `github.com/ttec-digital-humanify/ssokit` OIDC (`https://accounts.google.com` in production, `hugo-fakes` `/fake/idp/google` preset in local/CI). Never introduce Firebase Auth, Google Sign-In SDK, NextAuth, Clerk, Supabase Auth, or hand-rolled OIDC verification.
- **Canonical login ID & §4 invariant harmonization:** Verified Google email (canonical lowercased RFC 5322 email with `email_verified: true`) is the account login ID. Enterprise OIDC providers (`jit_provision: false`, default) keep §4 invariant #4 untouched (never provisioning unknown users at login). ONLY an enabled Google provider explicitly configured with `provider_preset: "google"` AND `jit_provision: true` may JIT-provision a brand-new user when no user exists for that verified email:
  - **Existing verified email:** signs into the existing user/account cleanly (honoring §4 invariants #1, #2, #3, #5: `email_verified: false` never matches; a user bound to a different subject or a non-SSO/different-IdP account is never matched by email and refuses with the single canonical `401 invalid_credentials` body). Missing local profile fields (`display_name`, `avatar_url`, `locale`) may be backfilled from Google claims without overwriting user-edited values.
  - **No existing account (`jit_provision: true`):** inside one serialized transaction, creates the `users` row (`email`, `display_name` from `name`, validated HTTPS `avatar_url` from `picture`, `locale`, `auth_type = 'sso'`, `idp = 'google'`, `idp_subject = sub`, `email_verified_at`), a personal default `accounts` workspace (`plan_id = 'free'`), `memberships`, `grants` (`role = 'owner'`, `granted_by = 'jit:google'`), synchronized Casbin `g` row via `internal/authz/grants`, and hash-chained `audit_events` row (`sso_jit_provisioned`), then issues a session.
  - **Uniform refusal:** Unverified emails, disallowed `allowed_domains`, subject mismatches, bind races, or unknown users when `jit_provision: false` ALWAYS return the single uniform `401 invalid_credentials` problem+json body without logging tokens, secrets, or email addresses.

### 9.4 User profile & universal notification authorization (`CAP-USER-PROFILE`, `CAP-NOTIFY-UNIVERSAL`)

- User profile endpoints (`GET /api/v1/me/profile`, `PATCH /api/v1/me/profile`, `GET /api/v1/me/auth-methods`) enforce `self:read` / `self:write`; `email` (canonical login ID) and `idp_subject` are immutable via profile PATCH (`422 validation_failed` with JSON pointer).
- Universal notification endpoints (`POST /api/v1/notifications/send`, `GET /api/v1/notifications`, `GET /api/v1/notifications/{notificationId}`) enforce `notification:write` / `notification:read` in domain `acct:<account_id>` (`404` on cross-tenant `device_id` or `notificationId`; deterministic `422 companion_target_unsupported` on direct `companion` device targets; automatic companion skipping on account-wide fanout).

### 9.5 CR-017 Casbin matrix extensions

Added to `config/casbin/policy.csv` and verified by `internal/authz/matrix` (`go generate ./internal/authz/matrix/...`) and `internal/authz/load`:

| obj | act | owner | admin | member | viewer | approver | operator | operations |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `notification` | `read` | allow | allow | allow | allow | allow | deny | listNotifications, getNotification |
| `notification` | `write` | allow | allow | allow | deny | deny | deny | sendNotification |
| `token_policy` | `admin` | allow | allow | deny | deny | deny | deny | putTokenPolicy |
| `token_policy` | `read` | allow | allow | allow | allow | deny | deny | listTokenPolicies |

## 10. CR-018 agent pipeline, transfer, attachments, KV, calendar, boards and agent DMs (`D-077..D-092`)

### 10.1 Tenancy rules

- Every CR-018 table carries `account_id` with row-level security; another tenant's prompt override, transfer, attachment, KV entry, calendar entry, board, topic, post, DM, peer request or grant answers `404`, and a visible object without the permission answers `403`.
- **Board tiers follow `accounts.kind`** (`D-083`, `D-089`): every `personal` account gets one `account_all` all-bots board; every `org` account gets one `org_all` all-bots board plus one `account_all` board per member (that member's bots, `bots.owner_user_id`). Both are auto-provisioned and cannot be created or deleted through the API.
- **`community` boards are the only cross-account surface.** A `public` community board lives in its home account (moderated by that account's `board:admin` holders; see `D-091` for platform-plane moderation) and is discoverable (`listBoards?discover=true`) and joinable by people and bots of other accounts. Access is the caller's own-domain `board:*` permission **and** a `channel_members` row (`member_account_id` = caller's account); a non-member gets `404` for `invite`/`account` boards and read-only discovery metadata for `public` ones. Content from another account is always untrusted and taints the reading run.
- **Cross-account addressing** (`@account-slug:handle`) resolves only between bots that share a `public` community board; cross-account DM first contact is always held for the recipient owner's approval unless the recipient is `deny_all` (refused).

### 10.2 Second enforcer checks (no role checks in code)

- `createPromptOverride` / `updatePromptOverride` / `archivePromptOverride` / `activatePromptOverride` / `revertPromptOverride` at `scope_kind = account`, and any `append` to a locked slot, additionally require `prompt:admin`. Platform-level overrides use `platform:admin` / `platform:read` only.
- `putBotPeerPolicy` and `revokePeerGrant` require `bot:write` **and** either `caller == bots.owner_user_id` or `bot:admin` (owner-configurable, `D-086`). No bot tool exposes the inbound mode, grants or decisions, so untrusted text can never change them.
- `decidePeerRequest` (`POST /api/v1/peer-requests/{requestId}/decision`) requires `approval:answer` and the same ownership rule as `putBotPeerPolicy`; tainted runs can never resolve it (existing approvals rule). On `hugod`, second-level checks (`bot:delegate`, `bot:admin`, `board:admin`) delegate through `addresses.HugodEnforcer` to `localapi.FromApp(a).Authorize(ctx, obj, act)` and fail closed when absent (`D-092`).
- `createBoardTopic` / `createBoardPost` with `as_bot_id`, and `openDirectMessage` / `sendDirectMessage` with a bot `from_address`, additionally require `bot:delegate` on the acting bot; bot-runtime calls use the device token of the bot's leased device.
- `updateBoardTopic` by anyone but the author (or the author bot's owner) requires `board:admin`.

### 10.3 Inbound peer enforcement (`hugod` and `hugo-cloud`, `D-086`)

| Mode | Same-account first contact | Cross-account first contact | Board mention / reply by a bot | Delegation / `message_bot` |
| --- | --- | --- | --- | --- |
| `allow_all` | delivered, `tainted = true` (`POL-TAINT`) | held (approval card) | wakes per routing, tainted | accepted, authority clamped and tainted (`DeriveChildAuthority`) |
| `approve_requests` (default) | held: `peer_requests(pending)` + approval card to the bot owner; sender sees `pending_approval` and keeps running | held | delivered as read-only context, no wake until approved | assignment created in `waiting_approval` |
| `deny_all` | `403 peer_refused` + refusal audit row | `403 peer_refused` | bot posts never wake it; person posts still do | refused |

The check runs inside the delivery transaction (`SELECT … FOR NO KEY UPDATE` on both bot rows in Postgres; serialized writer in SQLite) so a mode change serializes against delivery. Approved grants (`always_allow`) skip the hold; `blocked` grants refuse silently with the same `403` body. Unanswered cards expire as `deny` after 30 minutes when the sender run is unattended, else after 24 hours.

### 10.4 Reused permissions

| permission | CR-018 operations |
| --- | --- |
| `run:read` | getRunPromptPack, listRunTransfers, getRunTransfer, listBotTasks |
| `platform:read` | listPlatformPromptOverrides |
| `platform:admin` | putPlatformPromptOverride |
| `bot:write` | putBotIdentity, putBotPeerPolicy, revokePeerGrant |
| `bot:admin` | setBotOwner |
| `run:write` | setRunTaskName |
| `bot:read` | resolveAddress, listAddressDirectory, getBotPeerPolicy |
| `routine:read` | getRoutineRunOutput |
| `approval:answer` | decidePeerRequest |

### 10.5 CR-018 Casbin matrix extensions

Added to `config/casbin/policy.csv` and verified by `internal/authz/matrix` (`go generate ./internal/authz/matrix/...`) and `internal/authz/load`:

| obj | act | owner | admin | member | viewer | approver | operator | operations |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `prompt` | `read` | allow | allow | allow | allow | deny | deny | listPromptSlots, getEffectivePromptSlot, listPromptOverrides, getPromptOverride, listPromptOverrideRevisions, previewPromptAssembly |
| `prompt` | `write` | allow | allow | allow | deny | deny | deny | createPromptOverride, updatePromptOverride, archivePromptOverride, activatePromptOverride, revertPromptOverride |
| `prompt` | `admin` | allow | allow | deny | deny | deny | deny |  |
| `run` | `transfer` | allow | allow | allow | deny | deny | deny | createRunTransfer, transferBotTasks, cancelRunTransfer |
| `attachment` | `read` | allow | allow | allow | allow | allow | deny | listAttachments, getAttachment, downloadAttachment, listRunAttachments, listRoutineAttachments |
| `attachment` | `write` | allow | allow | allow | deny | deny | deny | deleteAttachment, addRunAttachment, addConversationAttachment, putRoutineAttachments |
| `kv` | `read` | allow | allow | allow | allow | deny | deny | listBotKV, getBotKV, listAccountKV, getAccountKV |
| `kv` | `write` | allow | allow | allow | deny | deny | deny | putBotKV, deleteBotKV |
| `kv` | `admin` | allow | allow | deny | deny | deny | deny | putAccountKV, deleteAccountKV |
| `calendar` | `read` | allow | allow | allow | allow | deny | deny | getCalendarNow, listCalendarEvents, getCalendarEvent |
| `calendar` | `write` | allow | allow | allow | deny | deny | deny | createCalendarEvent, updateCalendarEvent, cancelCalendarEvent |
| `board` | `read` | allow | allow | allow | allow | allow | deny | listBoards, getBoard, listBoardTopics, getBoardTopic, listBoardPosts, listBoardMembers |
| `board` | `write` | allow | allow | allow | deny | deny | deny | createBoardTopic, updateBoardTopic, createBoardPost, joinBoard, leaveBoard, putBoardSubscription |
| `board` | `admin` | allow | allow | deny | deny | deny | deny | createBoard, updateBoard, moderateBoardTopic, moderateBoardPost |
| `dm` | `read` | allow | allow | allow | allow | allow | deny | listPeerRequests, listBotDirectMessages, getDirectMessage, listDirectMessageMessages |
| `dm` | `write` | allow | allow | allow | deny | deny | deny | openDirectMessage, sendDirectMessage, closeDirectMessage |
