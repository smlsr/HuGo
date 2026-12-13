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

## CR-017 identity, token-policy, profile, and notification custody boundaries

- **Loopback handoffs & token secrets (`auth_handoffs`, `sessions`, `reauth_requests`):** Only SHA-256 digests (`handoff_key_hash`, `exchange_code_hash`, `manual_code_hash`, `refresh_hash`, `challenge_hash`) are stored at rest; `auth_handoffs.state` stores only the non-secret CSRF correlation nonce echoed on completion. Plaintext `handoff_key` stays strictly client-side (passed into browser `sessionStorage` via URL fragment `#handoff_key=<key>` that never reaches the server, stripped immediately via `history.replaceState`, sent only in `X-Hugo-Handoff-Key` on `POST 127.0.0.1`, and verified by hash on exchange). Plaintext PKCE verifiers, exchange codes, refresh tokens, and bearer JWTs are never persisted in plaintext, never placed in URL query strings/fragments on loopback callbacks, and never logged.
- **Two-plane token TTL bounds (`platform_token_policies` vs `token_policies`):** Platform operators own hard global bounds in `platform_token_policies` (`platform:read|admin`); tenant owners/admins configure account lifetimes in tenant-scoped RLS table `token_policies` (`token_policy:read|admin`) strictly clamped within platform bounds.
- **Canonical login email, OIDC presets & profile custody (`oidc_providers`, `users`):** Verified email (`email`, `email_verified_at`) is the canonical account login ID and is immutable via `PATCH /api/v1/me/profile`. `oidc_providers` stores `provider_preset` (`custom|google|okta|entra|fake`), `jit_provision`, `jit_default_plan_id`, and `allowed_domains`. User-editable profile metadata (`display_name`, `avatar_url`, `locale`, `timezone`, `bio`, `job_title`, `notification_preferences`) is self-service under `self:read|write`; Google JIT backfill never overwrites user-edited profile fields.
- **Notification privacy & human-endpoint boundary (`push_tokens`, `notifications`, `notification_deliveries`):** Raw push registration tokens (`push_tokens.token`) remain write-only and never appear in API responses, event logs, or delivery receipts. Notification `metadata` and `body` are scrubbed of secrets before persistence/dispatch. Headless `companion` devices are strictly excluded from `push_tokens` registration (`422`), may only appear in `notification_deliveries` as `status = 'skipped_companion'` audit receipts (`push_token_id IS NULL`, with `user_id` and `platform` nullable because companion devices are account-scoped; non-companion delivery rows require `user_id IS NOT NULL AND platform IS NOT NULL`) counted in `skipped_companion_count`, and are rejected on direct device targeting (`422 companion_target_unsupported`).

## CR-018 prompt, transfer, attachment, KV, calendar, board and DM custody (`D-077`..`D-090`)

- **Prompt overrides and renders (`prompt_overrides`, `prompt_override_revisions`, `prompt_renders`, `runs.prompt_pack_sha`):** Override templates are tenant configuration (platform rows have `account_id IS NULL` and are writable only with `platform:admin`). Templates are validated at save time and must not contain secrets; save rejects a template whose sample render matches the secret scrubber. `prompt_renders` stores only placement, layer versions, sha256, byte and token counts, truncation and redaction counts, never rendered text. The prompt-pack and preview APIs return redacted renders; message bodies, KV values and memory notes inside a pack are replaced by `[redacted: <n> bytes]` for callers without `run:read` on the source conversation.
- **Transfer bundles (`run_transfers`, blobs):** Park snapshots, workspace manifests and attachment bundles are content-addressed blobs in the account's blob namespace with the same retention as run history. Vault credentials, browser profiles and computer sessions are never part of a bundle; the target re-resolves credentials through `ports.Secrets` on its own device.
- **Attachments (`task_attachments`):** Bytes live only in blobs; rows carry filename, MIME type, size and sha256. Anything not uploaded by a person is `tainted`. Downloads go through `GET /api/v1/attachments/{attachmentId}/content` with `attachment:read` and a short-lived signed redirect; deleted attachments keep the row with `deleted_at` until blob garbage collection.
- **KV (`kv_entries`):** Values are tenant data synced between `hugod` and cloud. They never appear in events (`kv.changed` carries key, version and size only), logs, metric attributes or audit details. Bots must not store secrets in KV; `kv_set` runs the secret scrubber and refuses a value that matches with `422`.
- **Calendar (`calendar_events`, `calendar_reminders`):** Notes and attendee lists are tenant data, excluded from events and logs. Entries mirrored from an MCP calendar are read-only and untrusted.
- **Boards, posts and DMs (`channels` kind `board`, `board_topics`, `board_posts`, `conversation_participants`, messages):** Post and DM bodies live in `messages` like any conversation. Community boards are the only rows visible across accounts; their posts are readable by members of other accounts and must be treated as published. Peer request previews (`peer_requests.preview`) are redacted and capped at 280 characters.
- **Peer policy and grants (`bots.peer_inbound_mode`, `peer_grants`, `peer_requests`, `peer_guard_ledger`):** Changing the mode, revoking a grant and deciding a request each write the audit row first. Guard ledger rows hold guard names and scope ids, never message content.
