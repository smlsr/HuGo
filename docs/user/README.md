# HUGO User Guide

Welcome to the HUGO user documentation. HUGO runs across the React web console and portal (`https://hugo.localtest.me` locally; `https://app.<zone>` in cloud), the Flutter desktop and mobile apps (macOS, Windows, Linux, iOS, Android), the Manifest V3 Chrome/Edge browser extension, and the `hugo` CLI.

## Topic Guides

- [Getting Started (First Login, Pairing & Approvals)](getting-started.md)
- [Model Selection, Natural-Language Profiles & Governance (`CR-010`)](model-selection-profiles.md)
- [Browser Backends, BYOK Stealth & Corporate VPN Routing (`CR-007`)](browser-backends.md)
- [Usage Tracking, Cost Receipts & Cloud vs. BYOK/Local Billing (`CR-012`)](usage-billing.md)

## Screen Guide & Current-Build Screenshots (`S01`–`S45`)

Every screen implements five UI states (`loading`, `empty`, `error`, `ready`, `offline`), hides or disables actions the caller lacks in `getMyPermissions`, shows status with a text label (never colour alone), and renders the persistent stamped version footer (`ui-version`).

Playwright UI verification (`make verify AREA=web`, defined in `tests/playwright/` and merged by `tests/harness/report/report.go`) writes full-page screenshots into the flat directory `verification/screenshots/<slug>-<8hex>.<ext>` (where `<slug>` is `caseID` lowercased with non-slug characters mapped to `-` up to 64 chars, `<8hex>` is the first 4 bytes of `sha256(caseID)`, and `<ext>` is `.png`, `.jpg`, or `.webp`; `make verify` wipes and regenerates `verification/screenshots/` on every run) and stamps the current 5-part build version (`Major.Minor.Rel.Build.Hash` from `make version` / `scripts/buildinfo.sh --version`) into `verification/report.json` and `verification/report.html` alongside every screenshot link. Baseline visual design references for `S01`–`S30` live in the read-only build pack (`HUGO/ui/screens/`).

To refresh and inspect screenshots for your current build:

```bash
make up && make seed
make verify AREA=web
echo "Current build version: $(make version)"
```

---

### S01 Sign in

- **Route:** `/login`, `/auth/app-complete` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s01-login-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S01-login.png`)
- **What you can do:** Sign in with your username or email and password (`login-identifier-input`, `login-password-input`, `login-password-submit`, `CR-022`), check **SSO Login** (`s01-sso-checkbox`, `CR-026`) to hide the password field and sign in with your work email via OIDC SSO, click **Reset password** (`s01-forgot-password-link`, `CR-026`) to open the password reset confirmation modal (`s01-reset-modal`, `s01-reset-email-input`, `s01-reset-submit-btn`, `s01-reset-cancel-btn`), continue with a configured enterprise OIDC SSO provider (`login-sso`) or Google/Gmail via `ssokit` OIDC (`login-google`, supporting verified-email JIT personal workspace creation per `CR-017` when enabled), choose an account when you belong to multiple workspaces (`login-account-pick`), retry on error (`login-error-retry`), or complete web-login handoff for desktop/CLI/mobile apps on `/auth/app-complete` via `127.0.0.1` loopback POST (`app-complete-retry-loopback`) or copyable one-time code (`app-complete-manual-copy`).

### S02 Roster

- **Route:** `/` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s02-roster-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S02-roster.png`)
- **What you can do:** View every bot (`atlas`, `scout`, `ledger`, `relay` in seeded `acme`) and multi-bot channel (`ops`) with live online/offline status text labels, unread counts, and device placement badges. Open a chat (`roster-row`), filter by status (`roster-filter`), open the command palette (`cmdk-open`), or create a new bot (`roster-new-bot`).

### S03 Chat

- **Route:** `/bots/:botId/c/:conversationId` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s03-chat-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S03-chat.png`)
- **What you can do:** Browse and switch between a bot's named tasks (`@handle/task-slug`, backed by `GET /api/v1/bots/{botId}/tasks`) and direct conversation transcripts (`chat-history-panel`, `chat-named-tasks`, `chat-transcript-list`, `CR-029` — opening any seeded bot automatically lands on a populated transcript instead of an empty placeholder), stream replies, inspect expandable tool-activity rows (`activity-row`), upload attachments (`attach-file`), start a new conversation (`conv-new`), toggle Research Mode (`chat-mode-research-toggle`), cancel an active run (`run-cancel`), send messages (`composer-send`), inspect per-run itemized cost & token receipts (`run-usage-receipt` — showing Cloud-billed `billed_cost_micros` vs. `$0` BYOK/Local charges per `CR-012`), and pick the model inline via `model-selector-pill` (`CLOUD` via `model-mode-cloud`, `PROFILE` via `model-mode-profile` / `model-profile-pick` / `model-profile-custom-input` / `model-profile-save-inline`, or `MANUAL` `cloud:*` / `local:*` via `model-mode-manual` / `model-manual-pick` + `model-effort-pick`, or jump to `S38` via `model-manage-profiles`). Under `cloud_auto_only` Auto Lockdown, the selector renders read-only `CLOUD (Managed)`. See [Model Selection & Profiles](model-selection-profiles.md).

### S04 Approval and question cards

- **Route:** `/bots/:botId/c/:conversationId#card` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s04-approval-cards-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S04-approval-cards.png`)
- **What you can do:** Review plain-language side-effect proposals (`send`, `pay`, `change`, `publish`, `share`, `delete`, `exec`) before dispatch. Choose `approval-allow-once`, `approval-allow-conversation`, `approval-allow-always`, or `approval-deny`. Untrusted external text from web pages, e-mails, files, or MCP responses can never answer an approval card.

### S05 Bot panel

- **Route:** `/bots/:botId/panel` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s05-bot-panel-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S05-bot-panel.png`)
- **What you can do:** Switch sections (`panel-tab`) to manage one bot's computer placement (`bot-placement-pick`), approval mode (`bot-mode-pick`), model roles (`bot-model-pick` with `xAI` / Grok badges and vision filtering for `computer` role), default model selection (`bot-selection-default`), per-bot browser routing override (`bot-browser-routing` → `S34`), attached multi-file skills, A2A delegation grants, credential grants, and bot export (`bot-export`).

### S06 Create a bot

- **Route:** `/bots/new` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s06-create-bot-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S06-create-bot.png`)
- **What you can do:** Describe a job in natural language (`newbot-describe-send`), answer guided question cards, accept the proposed bot (`newbot-accept`), start from a template (`newbot-template`), or import a bot bundle (`newbot-import`).

### S07 Live computer

- **Route:** `/computers/:computerId/live` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s07-live-computer-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S07-live-computer.png`)
- **What you can do:** Watch a companion screencast (`box_screencast`) or sandboxed managed cloud Live View frame (`provider_live_view` from Browserbase/Kernel, `CR-007`), take over keyboard/mouse input (`screen-takeover`), complete human login or MFA challenges (`signin-finish`, `mfa-quick-entry-input`, `mfa-quick-entry-submit`, `mfa-takeover-browser-btn`), hand control back to the bot (`screen-handback`), or restart Chromium on the same persistent profile (`browser-restart`).

### S08 Terminal and files

- **Route:** `/computers/:computerId/tools` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s08-terminal-files-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S08-terminal-files.png`)
- **What you can do:** Run streaming commands in the companion terminal (`term-input`), inspect files (`file-open`), upload workspace files (`file-upload`), and terminate runaway processes (`proc-kill`).

### S09 Teach a task

- **Route:** `/bots/:botId/teach` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s09-teach-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S09-teach.png`)
- **What you can do:** Record a live browser demonstration (`teach-start`), mark password/MFA fields as protected so keystrokes are never recorded (`teach-protected-input`), stop recording (`teach-stop`), review and save the generated skill draft (`draft-save`), and run a dry test (`draft-test`).

### S10 Approvals inbox

- **Route:** `/approvals` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s10-approvals-inbox-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S10-approvals-inbox.png`)
- **What you can do:** Review and resolve all pending approval cards across every bot from one inbox (`inbox-row`), filter by bot (`inbox-filter-bot`), or bulk-allow identical pending actions (`inbox-bulk-allow`).

### S11 Routines

- **Route:** `/routines` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s11-routines-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S11-routines.png`)
- **What you can do:** Create single-step or multi-step DAG routines (`routine-new`, `routine-dag-mode-toggle`, `routine-dag-add-step-btn`, `routine-dag-step-node-<key>`), configure schedule/webhook/inbound-email/watch triggers (`trigger-add`), save and preview the next three fire times (`routine-save`), pause or resume (`routine-pause`), run immediately (`routine-run-now`), inspect DAG step timelines (`routine-dag-run-timeline`), and rotate webhook secrets (`webhook-rotate`, displayed once).

### S12 Skills

- **Route:** `/skills` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s12-skills-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S12-skills.png`)
- **What you can do:** Author, edit, and import multi-file skill bundles (`SKILL.md`, `scripts/*.py|*.sh`, `references/*`, `assets/*`) using `skill-new`, `skill-save`, `skill-import`, `skill-file-add`, `skill-file-delete`, roll back revisions (`skill-rollback`), grant SHA-256 digest-pinned consent for executable scripts (`skill-script-approve`), and attach or detach skills per bot (`skill-bot-attach`).

### S13 Plugins and registry

- **Route:** `/plugins` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s13-plugins-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S13-plugins.png`)
- **What you can do:** Search the signed plugin registry (`registry-search`), review permission cards before installing (`plugin-install`, `install-consent`), inspect permission diffs on updates (`plugin-update`), and uninstall plugins (`plugin-remove`). Revoked plugin versions are blocked automatically.

### S14 MCP servers

- **Route:** `/mcp` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s14-mcp-servers-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S14-mcp-servers.png`)
- **What you can do:** Add MCP servers by pasting any snippet, JSON block, or URL (`mcp-paste-add`), probe connectivity (`mcp-test`), complete OAuth 2.1 sign-in through the Cloud MCP Gateway (`mcp-signin`), configure per-tool approval policies (`mcp-tool-policy`), and toggle servers on or off (`mcp-toggle`).

### S15 Companions

- **Route:** `/companions` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s15-companions-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S15-companions.png`)
- **What you can do:** Provision cloud or Docker companion computers (`companion-new`, `companion-create`), wake or sleep companions (`companion-wake`, `companion-sleep`), destroy companions (`companion-destroy`), and view plan companion limits (`companion-limit`).

### S16 Devices

- **Route:** `/devices` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s16-devices-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S16-devices.png`)
- **What you can do:** Inspect linked hosts, companions, phones, and browser extensions, approve pending device links (`device-approve`), and revoke compromised or retired devices (`device-revoke`, immediately evicting active tunnels).

### S17 Models and inference

- **Route:** `/models` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s17-models-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S17-models.png`)
- **What you can do:** Connect provider engines and local BYOK keys (`engine-add-key` for Anthropic, OpenAI, Google Gemini, xAI / Grok with `XAI_API_KEY`, and OpenAI-compatible engines), choose local Gemini backend mode (`engine-google-mode-pick`: `google_vertex` vs. `google_ai_studio`), inspect the unified `cloud:`/`local:` catalog with capability pills and pricing, manage API keys (`apikey-create`, `apikey-revoke`), and open Model Profiles (`models-profiles-tab` → `S38`).

### S18 Memory

- **Route:** `/bots/:botId/memory` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s18-memory-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S18-memory.png`)
- **What you can do:** Browse and edit bot memory across `agent_knowledge`, `task_knowledge`, and `global_knowledge` layers (`memory-layer-tab`), save with optimistic conflict detection (`memory-save`), inspect learning provenance in the journal (`memory-journal-open`), undo revisions (`memory-undo`), and toggle memory (`memory-toggle`).

### S19 Channel

- **Route:** `/channels/:channelId` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s19-channels-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S19-channels.png`)
- **What you can do:** Collaborate with multiple bots in one channel (such as seeded `ops`), send messages (`channel-send`), update bot members (`channel-members-save`), and configure message routing rules (`channel-routing-pick`).

### S20 Activity and audit

- **Route:** `/audit` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s20-audit-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S20-audit.png`)
- **What you can do:** Filter the immutable, SHA-256 hash-chained audit trail of every policy decision, side effect, model policy violation, and admin change (`audit-filter`) and export results to CSV (`audit-export`).

### S21 System Health & Build Versions

- **Route:** `/health` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s21-health-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S21-health.png`)
- **What you can do:** Inspect live fleet status and 5-part version parity (`MATCH` vs. `DRIFT`) across all probed services (`hugo-cloud-api`, `hugo-cloud-hub`, `hugo-cloud-scheduler`, `hugo-cloud-worker`, `hugo-web`, `hugo-bifrost`, `hugo-otel-collector`, `hugo-healthshim`, `hugo-fakes`, `hugo-boxd`, `computer-image`, `plugins-bundle`) and separate heartbeat agents (`hugod`), view the "Computer Image, Plugins & Schema" card, refetch fleet health (`system-health-refresh`), or reload a drifted UI (`ui-version-update`).

### S22 Account and settings

- **Route:** `/settings` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s22-account-settings-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S22-account-settings.png`)
- **What you can do:** Open your User Profile (`settings-open-profile` → `S44`), switch light/dark theme (`settings-theme`), enable or disable push notifications for your human-attended endpoint (`settings-push-toggle`), inspect build provenance in the About dialog (`about-dialog-open`), and sign out (`settings-logout`).

### S23 Billing and usage

- **Route:** `/portal/billing` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s23-billing-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S23-billing.png`)
- **What you can do:** View prepaid credit balance and top up (`billing-buy`), inspect invoices (`invoice-open`), filter time ranges (`usage-range`), separate **HuGo Cloud (Billed)** vs. **BYOK / Local ($0 Cloud)** usage (`billing-scope-filter`), group by Model/SKU, Call Kind (`turn`/`router`/`autoreview`/`computer_mode`/`upkeep`/`compaction`/`subagent`), Capability, Bot, Run, or Day (`usage-group-by`), inspect full uncached/cache-read/cache-write/output/reasoning token columns, configure monthly spend budgets and alert thresholds (`budget-save`), and export filtered usage as CSV or JSON (`usage-export`). See [Usage Tracking & Billing](usage-billing.md).

### S24 Plan and limits

- **Route:** `/portal/plan` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s24-plan-limits-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S24-plan-limits.png`)
- **What you can do:** Compare active workspace consumption against plan entitlements (`free`, `pro`, `team`: bots, companions, always-on companions, compute hours, routines/bot, credits) and upgrade (`plan-upgrade`).

### S25 Members and roles

- **Route:** `/portal/members` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s25-org-members-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S25-org-members.png`)
- **What you can do:** Invite workspace members (`member-invite`), assign Casbin-enforced roles (`owner`, `admin`, `member`, `approver`, `viewer`) via `member-role-save`, and remove members after confirmation (`member-remove`).

### S26 SSO providers

- **Route:** `/portal/sso` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s26-sso-providers-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S26-sso-providers.png`)
- **What you can do:** Configure enterprise OIDC providers and SSO group-to-role mappings (`oidc-new`, `oidc-save` — client secrets are never shown after save) and run live discovery probes (`oidc-test`).

### S27 Approval policies

- **Route:** `/portal/policies` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s27-policies-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S27-policies.png`)
- **What you can do:** Author versioned CEL approval rules (`policy-save`) and dry-run sample tool actions against the policy engine to verify the winning rule and decision (`policy-test`).

### S28 Publisher console

- **Route:** `/portal/publisher` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s28-publisher-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S28-publisher.png`)
- **What you can do:** Claim a publisher namespace (`publisher-claim`), upload Ed25519 signing keys (`publisher-key-add`), publish signed `.hugoplugin` archives (`publish-upload`), and revoke compromised versions (`version-revoke`).

### S29 Operator console

- **Route:** `/operator` · **Clients:** Web Portal (`W`, platform operators)
- **Screenshot (current build):** `verification/screenshots/s29-operator-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S29-operator.png`)
- **What you can do:** Inspect detailed fleet diagnostics, configure plan definitions (`plan-save`), set audited per-account entitlement overrides (`override-save`), and manage versioned SKU rate cards (`price_list`) via `sku-price-save` without rewriting historical ledger rows (`CR-012`).

### S30 Link a device

- **Route:** `/link` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s30-device-link-<hash>.png` (indexed in `verification/report.html`; design reference: `HUGO/ui/screens/S30-device-link.png`)
- **What you can do:** Approve a pending desktop `hugod`, companion, CLI, or browser-extension pairing request by entering its one-time code or scanning its QR code (`link-code-submit`).

### S31 A2A Delegation Board

- **Route:** `/assignments` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s31-assignments-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Track agent-to-agent delegation trees (e.g., `atlas` → `scout`), filter by status (`assignment-filter-status`), inspect structured payloads, artifact refs, and audit trail (`assignment-row`), and cancel active assignments (`assignment-cancel`).

### S32 Credentials & Saved Logins Vault

- **Route:** `/credentials` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s32-credentials-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Store KMS-envelope-encrypted site logins and TOTP seeds (`credential-new`, `credential-save` — metadata only, never displaying plaintext), rotate secrets (`credential-rotate`), manage per-bot access grants (`credential-grants-save`), configure MFA policies (`mfa-policy-local-profile-toggle`, `mfa-policy-totp-select`, `mfa-policy-otp-optin-toggle`), and revoke entries (`credential-revoke`).

### S33 Knowledge Hub & Learning Proposals

- **Route:** `/knowledge`, `/portal/knowledge` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s33-knowledge-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Filter learnings across `agent_knowledge`, `task_knowledge`, and `global_knowledge` (`knowledge-layer-filter`), edit with optimistic locking (`knowledge-save`), approve or reject agent-proposed org learnings (`knowledge-proposal-approve`, `knowledge-proposal-reject`), promote validated entries to `global_knowledge` (`knowledge-promote`), and undo revisions (`knowledge-undo`).

### S34 Browser Backends & Routing

- **Route:** `/browser-backends`, `/portal/browser-backends` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s34-browser-backends-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Configure all 4 Browser MCP backend families (`playwright-mcp`, `playwright-persistent-mcp`, opt-in local `chrome-devtools-mcp`, and managed cloud `browserbase-mcp` / `kernel-mcp` / `custom-mcp-browser`) via `browser-backend-add`, `browser-backend-save`, `browser-backend-toggle`, and `browser-backend-test`; toggle or revoke local DevTools tabs (`devtools-optin-toggle`, `devtools-revoke-tabs`); manage org/bot routing rules (`routing-scope-pick`, `routing-mode-pick`, `routing-rule-add`, `routing-rule-save`); and preview URL routing with online/offline host simulation (`routing-preview-run`). See [Browser Backends & Routing](browser-backends.md).

### S35 Research Gatherer

- **Route:** `/research` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s35-research-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Launch multi-source deep Research Mode runs (`research-new-btn`), inspect decomposed sub-questions, source trees, citations, and contradiction cross-checks (`research-bundle-row-<id>`), cancel running bundles (`research-cancel-btn`), and export deliverables in Markdown (`research-export-md`), HTML (`research-export-html`), or PDF (`research-export-pdf`).

### S36 Storage & Local Cache

- **Route:** `/storage` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s36-storage-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** View Cloud vs. Host vs. Local Cache usage per device across all 6 categories (`storage-category-filter-<cat>`), adjust default write tier (`storage-tier-default-select`) and cache cap (`storage-cache-cap-input`, `storage-cache-save-btn`), pin or unpin individual SHA-256 objects against LRU eviction (`storage-object-pin-<sha>`), and run safe `Clear Cache` (`storage-clear-cache-btn`, which never deletes `browser_auth_profiles` or pinned items).

### S37 Top 20 Integrations & Discovery Policies

- **Route:** `/integrations` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s37-integrations-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Connect baked-in Top 20 HuGo integrations (`integration-top20-card-<id>`, `integration-connect-btn-<id>`), scan any domain via Cloud Directory + DNS/Poppy + `.well-known` (`integration-discover-input`, `integration-discover-btn`), approve discovered digital/MCP connectors (`integration-consent-approve-<id>`), or pin domains to `force_browser` / other routing modes (`integration-consent-force-browser-<domain>`, `integration-policy-mode-<domain>`).

### S38 Model Profiles & Governance

- **Route:** `/models/profiles`, `/portal/model-governance` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s38-model-profiles-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Create, edit, delete, and dry-run test natural-language routing profiles (`profile-new`, `profile-scope-pick`, `profile-save`, `profile-delete`, `profile-test-run`) across `user`, `bot`, and `account` scopes. Admins holding `model_policy:admin` configure governance modes (`unrestricted`, `curated`, `profile_locked`, or `cloud_auto_only` Auto Lockdown via `policy-lock-mode-pick`, `policy-locked-profile-pick`, `policy-allow-local-toggle`, `policy-allow-custom-toggle`, `policy-save`). See [Model Selection & Profiles](model-selection-profiles.md).

### S39 Platform maintenance

- **Route:** `/admin/platform/maintenance` · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s39-platform-maintenance-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Toggle platform maintenance mode (`maintenance-mode-toggle`), trigger drain/quiesce (`maintenance-drain-run`), run background cache reconciliation (`maintenance-cache-reconcile`), and refresh fleet health (`maintenance-fleet-refresh`).

### S40 Platform Admins

- **Route:** `/admin/platform/admins` · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s40-platform-admins-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Add, promote, and revoke Platform Admins (`platform-admin-add`, `platform-admin-promote`, `platform-admin-revoke` — protected against removing the last active Platform Admin) and inspect immutable admin audit rows (`platform-admin-audit-open`).

### S41 Platform secrets

- **Route:** `/admin/platform/secrets` (alias `/platform/secrets`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s41-platform-secrets-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Browse the grouped Known Platform Secrets Catalog with accessible `(i)` info popovers (`secret-info-trigger-<KEY>`) explaining each secret's purpose, consuming services, cloud requirement, and rotation instructions, inspect metadata-only status (`Configured`, `External / GSM`, `Not set`), use one-click Set/Rotate pre-fill (`platform-secret-set-<KEY>`, `platform-secret-rotate`), or create, revoke, and filter custom platform-owned secrets (`platform-secret-create`, `platform-secret-revoke`, `platform-secret-filter`) without ever displaying plaintext secret material and strictly isolated from tenant BYOK vaults.

### S42 Platform OTel

- **Route:** `/admin/platform/otel` · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s42-platform-otel-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Inspect live OpenTelemetry Collector health, validate and save pipeline config (`otel-config-validate`, `otel-config-save`), and apply changes via hot reload (`otel-reload`) or supervised restart (`otel-restart`) with post-action `/healthz` verification.

### S43 Platform Bifrost

- **Route:** `/admin/platform/bifrost` (alias `/platform/bifrost`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s43-platform-bifrost-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Manage the **HuGo Inference Service** and Cloud Bifrost Router, inspect live Bifrost router health, offered models, metering, and provider pools (`bifrost-provider-filter`), switch platform Gemini backend mode (`bifrost-google-mode-pick`: `google_vertex` vs. `google_ai_studio`), rotate platform upstream provider secrets (`bifrost-provider-secret-rotate`), probe upstream providers (`bifrost-provider-test`), validate config (`bifrost-config-validate`), and reload or restart Bifrost (`bifrost-reload`, `bifrost-restart`).

### S44 User Profile, Linked Auth & Active Tokens

- **Route:** `/settings/profile` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s44-user-profile-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** View your verified login email (read-only), update profile details (`profile-display-name`, `profile-avatar-url`, `profile-locale`, `profile-timezone`, `profile-bio`, `profile-job-title`, `profile-save`), review linked auth methods, approve pending headless companion/subagent re-auth requests (`profile-reauth-approve`), and revoke active tokens or devices (`profile-token-revoke`, `profile-device-revoke`).

### S45 Token Lifetime Policies & Re-Auth Governance

- **Route:** `/portal/token-policies` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s45-token-policies-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Configure per-token-class expiry policies (`web_session`, `interactive_app`, `companion_daemon`, `subagent_worker`, `api_key`) clamped within platform bounds using `token-policy-class-select`, `token-policy-access-ttl`, `token-policy-max-lifetime`, `token-policy-idle-expiry`, and `token-policy-save`.

### S46 Prompt Studio & Prompt Pack Inspector

- **Route:** `/settings/prompts`, `/bots/:botId/prompts`, `/runs/:runId/prompt-pack` · **Clients:** Web (`W`)
- **Screenshot (current build):** `verification/screenshots/s46-prompt-studio-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Browse the 45-slot prompt catalog (`prompt-slot-row`), switch effective scopes across account, bot, channel, board, routine, and task (`prompt-scope-select`), draft, validate, preview using `"Generic (Default)"` (no bot required, even in a 0-bot workspace) or any workspace bot (`prompt-preview-bot-select`, `prompt-preview-run`), activate, and revert prompt overrides (`prompt-override-new`, `prompt-override-mode`, `prompt-override-save`, `prompt-override-activate`), and inspect the redacted prompt pack metadata sent by any run.

### S47 Message Boards

- **Route:** `/boards`, `/boards/:boardId` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s47-message-boards-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Browse your `account_all` and `org_all` boards (`board-row`), discover and join public `community` boards (`board-discover-toggle`, `board-create`, `board-join`, `board-leave`), configure posting, bot access, and moderation policies (`board-create-visibility`, `board-settings-posting`, `board-settings-bot-access`, `board-settings-moderation`), filter topics (`board-topic-filter`, `board-topic-row`), and tune per-bot board subscriptions (`board-member-subscription`).

### S48 Board Topic

- **Route:** `/boards/:boardId/topics/:topicId` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s48-board-topic-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Read and reply to threaded posts with `@address` completion (`board-post-compose`, `board-post-reply`, `board-post-send`), attach files (`board-post-attach-file`, `board-post-attach`), accept answers on questions (`board-topic-accept`), transition task topic states (`board-topic-state`), and moderate held or untrusted posts with explicit text labels.

### S49 Agent DMs & Peer Requests

- **Route:** `/bots/:botId/dms`, `/bots/:botId/dms/:dmId`, `/bots/:botId/peer` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s49-agent-dms-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Inspect 1:1 bot and task direct message threads (`dm-row`, `dm-new`, `dm-send`, `dm-close`), configure per-bot inbound peer policy (`peer-mode-select`: `Allow all`, `Approve requests`, `Deny all`, and `peer-max-inbound`), and decide held inbound peer requests (`peer-request-allow-once`, always allow, deny, or block) or revoke grants.

### S50 Bot KV & Calendar

- **Route:** `/bots/:botId/memory/kv`, `/settings/kv`, `/bots/:botId/calendar`, `/calendar` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s50-kv-calendar-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Browse, create, edit with compare-and-swap versioning, pin, confirm tainted entries, and delete typed KV entries across `bot`, `task`, and `account` namespaces (`kv-namespace-tab`, `kv-new`, `kv-value-type`, `kv-row`, `kv-edit-save`, `kv-pin-toggle`, `kv-confirm-tainted`), view the bot's live local clock and timezone source, and manage native calendar events and reminders alongside projected routine fires and check-backs.

### S51 Run Transfer & Attachments

- **Route:** `/runs/:runId`, `/routines/:routineId/runs/:fireId` · **Clients:** Flutter & Web (`FW`)
- **Screenshot (current build):** `verification/screenshots/s51-run-transfer-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Move a running task or all open bot tasks between host and companion in checkpoint or live mode (`run-transfer-open`, `run-transfer-confirm`, `run-transfer-cancel`, `bot-transfer-all`), upload and download run and standing routine attachments (`run-attachment-add-file`, `run-attachment-add`, `run-attachment-open`), and inspect scheduled routine run outputs and reply sentinels.

### S52 Manage Organizations (`CR-030`, split `CR-034`)

- **Route:** `/admin/platform/orgs` (alias `/platform/orgs`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s52-platform-orgs-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Create and edit Organizations (`platform-org-create-open`, `platform-org-create-submit`, `platform-org-edit-<id>`) with dynamic subscription plan selection, workspace kind (`org` vs. `personal`), search and kind filters (`platform-orgs-search`, `platform-orgs-kind-filter`), and per-Organization inference governance switches (**HuGo Cloud Inference** and **Allow Personal BYOK**). User management now lives on its own dedicated screen (`S57` **Manage Users** at `/admin/platform/users`).

### S53 Platform Audit Logs (`CR-030`)

- **Route:** `/admin/platform/audit` · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s53-platform-audit-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Inspect cross-tenant platform and organization audit trails (`audit-scope-platform`, `audit-scope-org`, `audit-platform-subscope`), search and filter by actor, action, resource type, outcome, and time window (`audit-filter-search`, `audit-filter-resource-type`, `audit-filter`), open the event detail drawer for metadata JSON, request ID, IP, and hash-chain verification (`audit-detail-drawer`), and export logs as CSV, JSON, or NDJSON (`audit-export-csv`, `audit-export-json`, `audit-export-ndjson`).

### S54 Team / Org Inference & BYOK Governance (`CR-031`, updated `CR-034`)

- **Route:** `/portal/team-inference` · **Clients:** Web Portal (`W`)
- **Screenshot (current build):** `verification/screenshots/s54-team-inference-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Available to Organization accounts (`accounts.kind = "org"`, gated by Casbin `team_inference:read` / `team_inference:admin`). Toggle Org Cloud Inference (`team-cloud-inference-toggle`, constrained by your plan's entitlement ceiling), toggle whether Org members may add Personal BYOK tokens (`team-personal-tokens-toggle`), toggle Team/Org Token availability (`team-token-toggle`) and Team BYOK usage (`team-byok-toggle`), set a monthly Org Token budget (`team-budget-input`), choose which HuGo Inference and Team BYOK models Org members may run (`team-model-toggle-*`, `team-inference-save`), and vault, rotate, or revoke write-only Team BYOK provider keys (`team-byok-key-provider`, `team-byok-key-label`, `team-byok-key-secret`, `team-byok-key-submit`, `team-byok-key-revoke-*`). Team BYOK traffic routes directly to the upstream provider and never enters Cloud Bifrost.

### S55 Personal BYOK, Bot Models & Personal Routing Profiles (`CR-031`, `CR-034`, `CR-037`, `CR-044`)

- **Route:** `/settings/models` · **Clients:** Web (`W`)
- **Screenshot (current build):** `verification/screenshots/s55-personal-byok-models-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Browse all three tiers of models available to your bots (`available-tier-hugo`, `available-tier-team`, `available-tier-personal`), vault write-only personal BYOK provider keys isolated to your `(account_id, user_id)` (`my-byok-key-provider`, `my-byok-key-label`, `my-byok-key-secret`, `my-byok-key-submit`, `my-byok-key-revoke-*`), register/enable/delete custom personal models (`my-byok-model-key`, `my-byok-model-name`, `my-byok-model-display`, `my-byok-model-submit`, `my-byok-model-toggle-*`, `my-byok-model-delete-*`), and create/maintain Personal Custom Routing Profiles (`my-jev-profile-create`, `my-jev-profile-edit-<id>`, `my-jev-profile-delete-<id>`) when allowed by your account (`individual` users always have access; Org members have access when `allow_personal_routing_profiles` is enabled by their Team/Org Admin). When your Organization disables Personal BYOK (`allow_personal_byok = false`), an explicit policy banner explains the restriction and disables new Personal BYOK mutations while preserving revoke/delete cleanup. Personal BYOK traffic routes directly to the upstream provider and never enters Cloud Bifrost; using `Auto` or a custom routing profile runs HuGo's Gemini Flash classifier (`gemini-2.5-flash` via Cloud Bifrost) and incurs the mandatory routing dip fee (`jev-decision-dip`) even when Auto Routing selects a Personal BYOK or Team BYOK model, while choosing a Direct model bypasses Auto Routing with zero dip charge.

### S56 Platform Plans (`CR-033`, `CR-034`, `CR-035`)

- **Route:** `/admin/platform/plans` (alias `/platform/plans`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s56-platform-plans-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Inspect all active and archived subscription plans in a spacious 4-column responsive quota grid with human-readable display names, assigned account counts, explicit Monthly Price (`$$/mo`, `price_monthly_cents`), quotas (bots, seats, companions, always-on, computer hours, routines/bot, monthly token and spend limits, storage, HuGo Inference eligibility), included Cloud Inference Models pills, toggleable Per-Member Limits (`platform-plan-per-member-enabled`) and Aggregate Team Limits (`platform-plan-team-limits-enabled`), and status pills (`Active`, `Default`, `Archived`); create new plans (`platform-plans-create`, `platform-plan-form-submit`), edit existing plan pricing/quotas/limits/default flags and per-plan Cloud Inference model allowlists (`platform-plan-edit-<id>`, `platform-plan-model-toggle-<modelId>`, `platform-plan-models-select-all`, `platform-plan-models-clear-all`), and archive or reactivate plans without deleting referenced plans (`platform-plan-toggle-status-<id>`).

### S57 Manage Users (`CR-034`)

- **Route:** `/admin/platform/users` (alias `/platform/users`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s57-platform-users-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Search and filter every user across the platform by Individual vs. Org Member tenancy (`platform-users-filter-all`, `platform-users-filter-individual`, `platform-users-filter-member`), Organization (`platform-users-org-filter`), or name/email (`platform-users-search`); create new Individual or Org Member users (`platform-user-create-open`, `platform-user-create-submit`); update display names and active/suspended status (`platform-user-edit-<id>`); and assign users to Organizations with a Casbin role or revert them to standalone Individual accounts (`platform-user-assign-save-<id>`, `platform-user-set-individual-<id>`).

### S58 Platform Models & Keys (`CR-034`)

- **Route:** `/admin/platform/models` (alias `/platform/models`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s58-platform-models-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Manage platform-owned upstream provider API keys (`openai`, `anthropic`, `xai`, `google_ai_studio`, `google_vertex` ADC), switch the Gemini backend mode (`models-google-mode-pick`), rotate write-only upstream provider secrets (`models-provider-secret-rotate`), run live provider connectivity probes (`models-provider-test`), and browse the complete HuGo Cloud Inference model catalog (`models-catalog-search`) alongside live Cloud Bifrost Router enablement status (configured on `S43` **Bifrost Manager** at `/admin/platform/bifrost`).

### S59 Bot Server & Fleet Node Details (`CR-035`)

- **Route:** `/devices/:deviceId` · **Clients:** Web (`W`)
- **Screenshot (current build):** `verification/screenshots/s59-device-details-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Click any Bot Server / Fleet node row (`device-open-<id>`) on `S16` Org Fleet & Bot Servers (`/devices`) to inspect who created and runs the server (display name and account email), when it was created, current billing period cost (`$X.XX`), active and recent named tasks with status pills, inline SVG daily cost and token/task activity graphs, and recent runs, heartbeats, and lifecycle history (`device-details-back`, `device-details-refresh`, `device-details-revoke`).

### S60 Platform Pipeline & Prompts (`CR-035`)

- **Route:** `/admin/platform/pipeline-prompts` (alias `/platform/pipeline-prompts`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s60-platform-pipeline-prompts-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** View, edit, version, and publish the Platform-wide 6-stage agent pipeline configuration and prompt templates (Pre-AI Safety & Routing, Context Assembly, Core Execution System Prompt, Tool-Use & Action Policy, Compaction, and Reflection) (`pipeline-prompts-stage-tab-<stageKey>`, `pipeline-prompts-stage-enabled`, `pipeline-prompts-publish`), inspect historical immutable versions (`pipeline-prompts-inspect-<version>`), and restore any prior version into a new monotonically increasing release (`pipeline-prompts-restore-<version>`) that automatically syncs to members, companions, and `hugod` nodes.

### S61 Team Permissions (`CR-036`)

- **Route:** `/portal/permissions` · **Clients:** Web Portal (`W`, Team / Org Admins)
- **Screenshot (current build):** `verification/screenshots/s61-team-permissions-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Govern what Org members can use and add across Personal & Team MCP Servers (including a host-bound MCP Allow List and Team-Enabled MCP Servers where every member authenticates strictly with their own per-user OAuth/bearer/header credentials), Team-Enabled Integrations + Personal Integrations checkbox, Team Skills + Personal Skills toggle, Team Plugins + Personal Plugins toggle, Allowed Models + Personal Models & BYOK + Cloud Inference toggles (synced with Team Inference & BYOK), and centralized Team / Org Portal Storage (`/portal/storage`). In User Workspace mode, click the lower-left Gear button (`user-settings-gear`) or `Settings` (`nav-settings`) to switch into Settings Mode (`← Back` at top + `Skills` downward dynamically reflecting Team Permissions, with `Prompts` restricted to individuals/admins and `Storage` shown for individuals).

### S62 Auto & Routing Profiles (Gemini Flash) (`CR-037`, updated `CR-044`)

- **Route:** `/admin/platform/model-routing` (aliases `/admin/jev-routing`, `/platform/model-routing`) · **Clients:** Web (`W`, Platform Admins)
- **Screenshot (current build):** `verification/screenshots/s62-platform-jev-routing-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Configure the Platform Gemini Flash Prompt Decisioning Engine (`gemini-3-flash-preview` on Vertex AI `global` via Cloud Bifrost; `platform-jev-enabled-toggle`, `platform-jev-classifier-select`, `platform-jev-dip-fee-input`, `platform-jev-settings-save`) whose per-dip fee syncs to legacy `price_list` SKU `jev-decision-dip`, monitor live dip metrics (total dips, BYOK dips billed, Cloud dips billed, total dip revenue), and maintain Platform Default Routing Profiles (`Auto`, `Cost Savings`, `Balanced`, `Deep Reasoning`, `Fast Triage`, plus custom Platform profiles) via `platform-jev-profile-create`, `platform-jev-profile-edit-<id>`, `platform-jev-profile-toggle-<id>`, and `platform-jev-profile-delete-<id>`.

### S63 Team Routing Profiles (Gemini Flash) (`CR-037`, updated `CR-044`)

- **Route:** `/portal/model-routing` · **Clients:** Web Portal (`W`, Team / Org Admins)
- **Screenshot (current build):** `verification/screenshots/s63-team-jev-routing-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Available to Organization accounts (`accounts.kind = "org"`). Choose which Platform default Gemini Flash routing profiles are enabled for Org members (`team-jev-platform-toggle-<id>`), toggle `allow_personal_routing_profiles` (`team-jev-allow-personal-toggle`, `team-jev-policy-save`) controlling whether Org members may create personal custom routing profiles, and create, edit, or delete Team-Specific Custom Routing Profiles (`team-jev-profile-create`, `team-jev-profile-edit-<id>`, `team-jev-profile-delete-<id>`) targeting the Team's enabled Cloud Inference and Team BYOK models.

### Global Version Footer & About Surface

- **Route:** Persistent on every Web, Flutter, and Extension screen
- **Screenshot (current build):** `verification/screenshots/version-footer-about-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** See the build-stamped 5-part version in the footer (`app-version-footer`, `ui-version`, `ext-version-footer`), click `ui-version` to jump to `S21` (`/health`), click `about-dialog-open` to inspect full build metadata (`about-dialog`, `about-version-copy`, `about-open-health`), or click `ui-version-update` when a new fleet build is deployed.

### Extension Popup

- **Entrypoint:** `popup.html` (`apps/extension`, Chrome/Edge Manifest V3)
- **Screenshot (current build):** `verification/screenshots/extension-popup-<hash>.png` (indexed in `verification/report.html`)
- **What you can do:** Connect automatically to local `hugod` via native messaging (`ai.hugo.native_host`) or pair with HuGo Cloud via one-time code (`ext-pair-start`, `ext-pair-open-link`, `ext-pair-poll`, `ext-pair-cancel`), grant host permission (`ext-grant-permission`), refresh bots (`ext-refresh`), select a bot (`roster-row`), open `/health` (`ui-version`), or unpair (`ext-unpair`).
