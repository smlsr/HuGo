# SCREENS

Every screen of the Flutter app (F) and the React web app and portal (W). Design of record: `HUGO/ui/screens/<id>-<slug>.html` and `.png`.

UX rules: five states on every screen (loading, empty, error, ready, offline); every clickable below has the `data-testid` (web) or widget `Key` (Flutter) shown and a user-event test asserting the stated result; actions the caller lacks in `getMyPermissions` are hidden or disabled; status is never shown by colour alone; the version footer `ui-version` is on every screen.

Toggle switch visual state (`CR-051`, `apps/web/src/components/ui/Switch.tsx`, `role="switch"`): enabled switches (`aria-checked="true"`, `data-checked`, `data-state="checked"`) MUST render a high-contrast brand-blue pill track (`--hugo-switch-track-on`, `#2563EB`) with blue border/glow (`--hugo-switch-border-on` `#3B82F6` dark / `#1D4ED8` light / `#7AA7FF` high-contrast, `--hugo-switch-glow-on`), crisp `#FFFFFF` thumb shifted right (`translate-x-5`), smooth `--hugo-motion-fast` transition (respecting `prefers-reduced-motion`), and `hugo-focus-ring` keyboard focus outline; unchecked switches (`aria-checked="false"`, `data-unchecked`, `data-state="unchecked"`) retain the neutral slate control track (`--hugo-switch-track-off` / `--hugo-fill-control`), and `disabled` switches (`data-disabled` / `aria-disabled="true"`) apply muted opacity (`0.5`) and `not-allowed` cursor. Applies across all web toggle switches including `S22` **Storage & MFA site-policy defaults** (`settings-mfa-prefer-local`, `settings-mfa-mail-otp`, `settings-mfa-sms-otp`, paired with primary `settings-mfa-policy-save`).

Shell navigation (`CR-028` three-mode shell, refined `CR-034`, `CR-035`, `CR-036` Settings Mode & Team Permissions): users choose between their Casbin-eligible workspace modes via the bottom-left identity bar and upward mode switcher (`mode-switcher-trigger` / `mode-switcher-menu`, shown when eligible for 2+ modes), which displays the user's name, `Individual` vs `<Org Name> · Member` account status, active mode badge, and (in User Mode only) the lower-left User Settings gear button (`user-settings-gear`). Each mode changes the sidebar exclusively to that mode's items and applies distinct visual framing (`data-workspace-mode`): **Platform Admin Mode** (`platform-admin`: System Health, **Operator Console** at `/operator`, **Manage Organizations** at `/admin/platform/orgs`, **Manage Users** at `/admin/platform/users` (`S57`), Platform Plans at `/admin/platform/plans` (`S56`), Platform Admins, Secrets Vault, **Models & Keys** at `/admin/platform/models` (`S58`), **Bifrost Manager** at `/admin/platform/bifrost` (`S43`), **Pipeline & Prompts** at `/admin/platform/pipeline-prompts` (`S60`), **Auto & Routing (Gemini Flash)** at `/admin/platform/model-routing` (`S62`), OTel Collector, Maintenance, Platform Audit Logs at `/admin/platform/audit`); **Team / Org Admin Mode** (`org-admin`, member org admins only — never `individual` accounts: Team / Org Manager, **Permissions** at `/portal/permissions` (`S61`), Audit Logs, Policies & Rules, Fleet & Bot Servers, Org Billing & Budgets, Plan & Limits, **Storage** at `/portal/storage`, SSO, Token Policies, **Team Inference & BYOK** at `/portal/team-inference`, **Team Routing (Gemini Flash)** at `/portal/model-routing` (`S63`), **Team BYOK & Enabled Models** at `/model-profiles`, Model/Knowledge/Browser/Connectors Governance); and **User Mode** (`user`), which splits cleanly into two sidebar views (`CR-036`):
- **Normal User Workspace Mode** (default when NOT in Settings Mode): shows ONLY primary workspace items above `Skills` (`Bots & Roster`, `Approvals Inbox`, `Message Boards`, `Routines`, `Calendar & KV`, `Assignments`, `Knowledge`, `Research`, `Companions`, `Devices`) plus the `Settings` menu entry (`nav-settings`) and the lower-left Gear button (`user-settings-gear`). Everything from `Skills` downward is hidden from the sidebar menu list.
- **User Settings Mode** (entered via `user-settings-gear`, `nav-settings`, or navigating directly to any Settings route from `Skills` downward): shows ONLY a **`← Back`** button (`user-settings-back`) at the top of the menu list (returning to Normal User Workspace Mode) followed by items from `Skills` downward (`Skills`, `Plugins`, `MCP Servers`, `Integrations`, `Browser Backends`, `Credentials`, `Models & BYOK`, **Personal BYOK & Models** at `/settings/models`, `Model Profiles`, `Prompts` — visible ONLY for `individual` users or Platform/Org admins, hidden for regular Org members, `Storage` — visible ONLY for `individual` users, hidden for Org members because Org Storage is managed on `/portal/storage`, and `Settings` at `/settings` plus quick preferences access `user-settings-quick-open`). Each capability item dynamically reflects the Team's enabled/disabled permissions from `GET /api/v1/me/workspace-capabilities`.
The upper-right header renders the live **Bot Server & Companion Status** control (`runtime-status-trigger` / `runtime-status-popover`, showing explicit counts such as `No Bot Server · 0 Companions` or `1 Local Bot Server · 2 Companions`, connected vs offline `hugod` Bot Servers with named bots, connected Companions, pairing shortcuts, and secondary `Platform Event Stream: Live / Polling` status).

## Brand assets (`CR-006`, updated `CR-011`)

Canonical HuGo brand artwork lives under `assets/brand/` (index and full color table in `assets/brand/README.md`). Every web, Flutter, extension, and packaging ticket (`UIF-TOKENS`, `UIF-WEB-SHELL`, `UIF-FL-SHELL`, `PKG-MACOS`, `PKG-WINDOWS`, `PKG-LINUX`) consumes these assets rather than recreating marks:

| Surface | Canonical Path | Theme / Notes |
| --- | --- | --- |
| Dark UI header lockup (default) | `assets/brand/hugo-lockup-dark.svg` (`hugo-lockup-dark.png`) | Transparent; `#FFFFFF` `hugo` wordmark; `viewBox="0 0 1025 364"` |
| Light UI header lockup | `assets/brand/hugo-lockup-light.svg` (`hugo-lockup-light.png`) | Transparent; `#1A1E3E` `hugo` wordmark; identical geometry to dark lockup (zero layout shift on `settings-theme`) |
| Standalone figure mark | `assets/brand/hugo-mark.svg` (`hugo-mark-transparent.png`) | Transparent; compact nav rail, SVG favicon, badges (`viewBox="0 0 512 512"`) |
| App icon (dark gradient) | `assets/brand/hugo-icon.svg` (`hugo-icon-dark-gradient.jpg`) | `#11143F` → `#0E2942` → `#083A2E` diagonal gradient + `#00E8CE` radial head glow |
| Multi-platform icon bundle | `assets/brand/icons/` | `favicon.ico` (16/32/48), `favicon-16x16.png`, `favicon-32x32.png`, `apple-touch-icon.png` (180), `icon-192.png`, `icon-512.png`, `icon-maskable-512.png` (80% safe zone), `icon-1024.png` |
| Web served copies & PWA manifest | `apps/web/public/` | `favicon.ico`, `favicon-*.png`, `apple-touch-icon.png`, `icon-*.png`, `hugo-*.svg`, `manifest.webmanifest` (`theme_color`/`background_color`: `#0A1628`) |

Ribbon gradient stops for `packages/tokens/tokens.json` (`UIF-TOKENS`): head `#00DFC4` → `#09B8C8` → `#2366EE`; left arm/leg `#00DFCE` → `#04C4BA` → `#178BC0` → `#245BB6`; sweeping right-arm ribbon `#00C85E` → `#04BA70` → `#0A9A9C` → `#166DA3`; under-fold right leg `#145E9B` → `#1F62D6` → `#2357F6`; dark icon gradient `#11143F` → `#0E2942` → `#083A2E`.

## S01 Sign in

- Route: `/login` · Clients: FW · Tickets: FL-LOGIN, WEB-LOGIN, CAP-AUTH-GMAIL-JIT, CAP-AUTH-WEB-LOOPBACK, CR-022, CR-026
- Job: Sign in with username/email + password (`passwordLogin`), toggle **SSO Login** mode (`s01-sso-checkbox`) that hides the password field and requires an email to launch OIDC SSO with `login_hint`, open the password reset confirmation modal (`s01-forgot-password-link` → `s01-reset-modal`), pick an optional identity provider (enterprise SSO or Google/Gmail via `ssokit` OIDC) when configured, or complete web-login handoff for desktop/CLI/mobile apps on `/auth/app-complete`; test-token login in non-prod. Password sign-in keeps `S01` ready even when `0` OIDC providers are active (`CR-022`).
- Binds to: `passwordLogin`, `signUp`, `listPublicAuthProviders`, `ssoStart`, `ssoCallback`, `login`, `chooseAccount`, `getMe`, `completeAppAuthHandoff`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `login-identifier-input` | accepts username or email for first-party password sign-in (`CR-022`), or requires a valid email when `s01-sso-checkbox` is checked (`CR-026`) |
| `login-password-input` | accepts password for first-party password sign-in (`CR-022`); removed from DOM when `s01-sso-checkbox` is checked (`CR-026`) |
| `login-password-submit` | submits `POST /api/v1/auth/password/login` when unchecked (`CR-022`), or validates email and redirects to the active OIDC SSO provider with `login_hint` when `s01-sso-checkbox` is checked (`CR-026`) |
| `s01-sso-checkbox` | toggles SSO Login mode: checking hides `login-password-input` and requires a valid email in `login-identifier-input`; unchecking restores password sign-in (`CR-026`) |
| `s01-forgot-password-link` | opens the accessible password reset confirmation modal (`s01-reset-modal`, `role="dialog"`, `aria-modal="true"`) pre-filled with the typed email when present (`CR-026`) |
| `s01-reset-email-input` | accepts or edits the email address inside the password reset confirmation modal (`CR-026`) |
| `s01-reset-submit-btn` | validates the modal email and shows an in-modal confirmation message without backend mutation (`CR-026`) |
| `s01-reset-cancel-btn` | closes the password reset confirmation modal cleanly with no side effects (`CR-026`) |
| `login-sso` | redirects to the configured enterprise OIDC IdP |
| `login-google` | redirects through `ssokit` Google/Gmail OIDC (`start_url` from `GET /api/v1/auth/providers` with `return_to`), signing into an existing verified-email account or JIT-creating a personal account (`apps/web/src/components/google-login-button/`, `CR-017`) |
| `login-google-retry` | retries `GET /api/v1/auth/providers` when the Google login button is in the `error` state (`CAP-AUTH-GMAIL-JIT`) |
| `login-account-pick` | selects an account and opens the roster |
| `login-error-retry` | returns to the provider list |
| `app-auth-status` | live status region on `/auth/app-complete` showing `"Signed in — you can return to HuGo"`, `"Opening HuGo app…"`, manual fallback guidance, or explicit refusal/error (`CR-017`, `CAP-AUTH-WEB-LOOPBACK`) |
| `app-auth-retry-post` | retries the `POST http://127.0.0.1:<port>/auth/callback` handoff from `/auth/app-complete` (`CR-017`, `CAP-AUTH-WEB-LOOPBACK`) |
| `app-auth-open-app` | triggers `hugo://auth/callback?code=...&state=...` for `deep_link` handoffs on `/auth/app-complete` (`CR-017`, `CAP-AUTH-WEB-LOOPBACK`) |
| `app-auth-manual-code` | displays the one-time `HUGO-XXXX-XXXX` fallback code on `/auth/app-complete` when loopback POST is unreachable or as a deep-link backup (`CR-017`, `CAP-AUTH-WEB-LOOPBACK`) |
| `app-auth-copy-code` | copies the one-time manual fallback code on `/auth/app-complete` and displays `"Copied"` confirmation (`CR-017`, `CAP-AUTH-WEB-LOOPBACK`) |
| `app-auth-return-web` | returns from `/auth/app-complete` to the HuGo web workspace (`/`) (`CR-017`, `CAP-AUTH-WEB-LOOPBACK`) |
| `auth_loopback_copy_login_url` | copies the browser sign-in URL (`auth_loopback_login_url`) on Flutter `AuthLoopbackScreen` when launching the system browser fails (also supports explicit `cancelled` phase state alongside loading, empty, error, ready, offline) (`CR-017`, `CAP-AUTH-WEB-LOOPBACK`) |

## S02 Roster

- Route: `/` · Clients: FW · Tickets: FL-ROSTER, WEB-ROSTER, CR-028
- Job: See every named bot and channel with live status, unread count, device badge, live Bot Server & Companion connectivity indicator, and Bot-Server-gated `New bot` creation.
- Binds to: `listBots`, `listChannels`, `listApprovals`, `listConversations`, `createConversation`, `getRun`, `openEventStream`, `createBot`, `listDevices`, `listComputers`, `getFleetHealth`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `roster-row` | opens the bot chat |
| `roster-channel` | opens the channel conversation |
| `roster-new-bot` | opens the create-bot flow when at least one Bot Server is connected; disabled with `"Connect a Bot Server first to create a new bot"` when `connectedBotServers === 0` (`CR-028`) |
| `roster-filter` | filters by status |
| `roster-search` | filters bots and channels by search query |
| `cmdk-open` | opens the command palette |
| `runtime-status-trigger` | opens the upper-right Bot Server & Companion Status popover listing connected local `hugod` Bot Servers (with named bots), connected Companions, pairing shortcuts, and secondary Platform Event Stream state (`CR-028`) |
| `mode-switcher-trigger` | opens the upward-positioned bottom-left workspace mode selector (`Platform Admin`, `Team / Org Admin`, `User`) when the user is eligible for 2+ modes (`CR-028`) |
| `user-settings-gear` | enters User Settings Mode from the lower-left User box (hiding workspace items above `Skills`, showing `← Back` + `Skills` downward governed by Team Permissions; hidden in Org Admin and Platform Admin modes) (`CR-028`, `CR-036`) |
| `user-settings-back` | exits User Settings Mode from the top of the Settings sidebar menu and returns to Normal User Workspace Mode (`CR-036`) |

## S03 Chat

- Route: `/bots/:botId/c/:conversationId` · Clients: FW · Tickets: FL-CHAT, WEB-CHAT, UIF-FL-CHAT (Flutter composer model selector slot)
- Job: Talk to a bot with streaming text, tool-activity rows, inline model selection (`CLOUD` / `PROFILE` / `MANUAL` `cloud:*` & `local:*`) and inline cards.
- Binds to: `listMessages`, `sendMessage`, `streamRunEvents`, `cancelRun`, `createBlobUpload`, `createCredential`, `getSkillFile`, `createSkill`, `testSkill`, `installPlugin`, `listConversations`, `createConversation`, `listSelectableModels`, `listModelProfiles`, `createModelProfile`, `getEffectiveModelPolicy`, `selectRunModel`, `createConversationRun`, `evictStagedSelection`, `getRunUsage`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `composer-send` | posts the message (via 1-RTT or F22 two-step `selectRunModel` → `selection_id` / local BYOK) and shows a streaming reply with resolved model label |
| `run-cancel` | stops the run |
| `run-usage-receipt` | expands per-run cost & token/runtime receipt showing Cloud-billed (`billed_cost_micros`) vs BYOK/Local (`$0` cloud charge) breakdown (`CR-012`) |
| `activity-row` | expands tool detail |
| `conv-new` | starts a new conversation |
| `attach-file` | uploads and attaches |
| `model-selector-pill` | opens the inline model selection popover (or shows read-only `CLOUD (Managed)` lock tooltip when `lock_mode = cloud_auto_only`) |
| `model-mode-cloud` | sets active selection to `CLOUD` auto routing |
| `model-mode-profile` | opens saved profiles and inline custom profile text editor (hidden/disabled when policy disallows `profile`) |
| `model-mode-manual` | opens searchable `cloud:<model>` and `local:<model>` picker filtered by `account_model_policies` |
| `model-profile-pick` | selects a saved `model_profiles` entry (`profile_id` sent on the wire) |
| `model-profile-custom-input` | enters ad-hoc natural-language routing text (`profile_text`, hidden when `allow_custom_profile_text = false`) |
| `model-profile-save-inline` | saves the current ad-hoc profile text as a reusable profile via `createModelProfile` |
| `model-manual-pick` | selects a permitted `cloud:<provider>/<model>` or `local:<engine>/<model>` entry |
| `model-effort-pick` | sets optional `reasoning_effort` within policy `max_reasoning_effort` |
| `model-manage-profiles` | navigates to `S38` (`/models/profiles`) |
| `composer-mode-research` | toggles Special Research Mode and shows Gatherer progress card |
| `bot-panel-open` | opens the bot panel |

## S04 Approval and question cards

- Route: `/bots/:botId/c/:conversationId#card` · Clients: FW · Tickets: FL-APPROVAL-CARDS, WEB-APPROVAL-CARDS
- Job: Answer what a bot is about to do in plain words, including masked 6-digit MFA quick-entry cards, batched routine approval bundles, and discovered digital/MCP connector consent cards (`CR-009`).
- Binds to: `listApprovals`, `getApproval`, `answerApproval`, `createCredential`, `listSignInRequests`, `submitSignInMFACode`, `takeOverSignIn`, `decideDiscoveredIntegration`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `approval-allow-once` | run continues |
| `approval-allow-conversation` | run continues and banner shows the grant |
| `approval-allow-always` | rule saved |
| `approval-deny` | bot is told no |
| `mfa-code-input` | masked (`type="password"`) 6-digit MFA code input cleared immediately after submit (`CR-009`) |
| `mfa-code-submit` | submits code via `submitSignInMFACode` with `Idempotency-Key` and clears input (`CR-009`) |
| `mfa-takeover-fallback` | invokes `takeOverSignIn` fallback when automated MFA entry is not preferred (`CR-009`) |
| `routine-batch-approve` | approves all open routine-originated approvals in the bundle with distinct `Idempotency-Key`s (`CR-009`) |
| `discovery-use-mcp` | approves discovered digital/MCP connector (`decision: approve`) (`CR-009`) |
| `discovery-deny-browser` | denies connector and sets domain routing policy to `force_browser` (`decision: deny_and_force_browser`) (`CR-009`) |
| `discovery-browser-once` | denies connector for this turn only (`decision: deny`) (`CR-009`) |

## S05 Bot panel

- Route: `/bots/:botId/panel` · Clients: FW · Tickets: FL-BOT-PANEL, WEB-BOT-PANEL
- Job: Configure one bot: computer, routines, attached multi-file skills, memory/knowledge switch, A2A delegation allowlist, credential grants, tools, model and approval mode.
- Binds to: `getBot`, `updateBot`, `putBotInstructions`, `getBotGrants`, `putBotGrants`, `setBotPlacement`, `exportBot`, `listInferenceModels`, `listModelProfiles`, `listComputers`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `panel-tab` | switches section |
| `bot-model-pick` | saves the model role (shows provider badges including `xAI` / Grok; filters `computer` role to vision-capable models such as `grok-4`, `grok-4-fast-*`, `grok-2-vision-1212`) |
| `bot-selection-default` | saves the bot's default model selection (`CLOUD` / `PROFILE` / `MANUAL`, disabled under Auto Lockdown) |
| `bot-mode-pick` | saves the approval mode |
| `bot-placement-pick` | saves placement |
| `bot-browser-routing` | opens bot browser backend & routing override (`S34`) |
| `bot-instructions-save` | saves standing bot instructions |
| `perm-toggle` | updates non-secret capability grants |
| `bot-export` | downloads the export file |

## S06 Create a bot

- Route: `/bots/new` · Clients: FW · Tickets: FL-CREATE-BOT, WEB-CREATE-BOT
- Job: Describe a job and accept a proposed bot, or pick a template or import one.
- Binds to: `createBot`, `importBot`, `searchRegistry`, `listShowcaseTemplates`, `getShowcaseTemplate`, `planShowcaseTemplate` (`newbot-template` lists the hugo.smldev.net showcase templates and applies the rendered plan; G-059)
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `newbot-describe-send` | shows question cards |
| `newbot-accept` | creates the bot and opens chat |
| `newbot-template` | prefills from a template |
| `newbot-import` | imports a bot file |

## S07 Live computer

- Route: `/computers/:computerId/live` · Clients: FW · Tickets: FL-LIVE-COMPUTER, WEB-LIVE-COMPUTER (plus shared `ProviderLiveViewFrame` / `ProviderLiveViewPane` from `CAP-BRW-WEB`, `CAP-BRW-FL` for `handoff_mode: provider_live_view`, `D-047`)
- Job: Watch a bot's browser or desktop (`box_screencast`, managed cloud `provider_live_view` from Browserbase/Kernel, or local host notice), take over, and hand back.
- Binds to: `openComputerScreen`, `restartComputerBrowser`, `listSignInRequests`, `takeOverSignIn`, `finishSignIn`, `cancelSignIn`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `screen-takeover` | input goes to the computer or sandboxed provider Live View frame (`provider-live-view`, `provider-live-view-iframe`) |
| `screen-handback` | bot resumes |
| `signin-finish` | sign-in card closes and bot resumes with persistent session/context |
| `signin-cancel` | cancels active sign-in handoff and clears any mounted provider Live View URL |
| `browser-restart` | Chrome restarts on the same profile |

## S08 Terminal and files

- Route: `/computers/:computerId/tools` · Clients: FW · Tickets: FL-TERMINAL-FILES, WEB-TERMINAL-FILES
- Job: Run commands and browse, upload or download files on a companion.
- Binds to: `openComputerTerminal`, `listComputerFiles`, `readComputerFile`, `writeComputerFile`, `listComputerProcesses`, `killComputerProcess`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `term-input` | command output streams |
| `file-open` | shows content |
| `file-upload` | file appears in the list |
| `proc-kill` | process leaves the list |

## S09 Teach a task

- Route: `/bots/:botId/teach` · Clients: FW · Tickets: FL-TEACH, WEB-TEACH
- Job: Record a demonstration and turn it into a skill.
- Binds to: `startTeachSession`, `stopTeachSession`, `getTeachDraft`, `saveTeachDraft`, `testSkill`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `teach-start` | recording chrome and timer appear |
| `teach-protected-input` | keys are not recorded |
| `teach-stop` | draft skill card appears |
| `draft-save` | skill saved |
| `draft-test` | test run starts |

## S10 Approvals inbox

- Route: `/approvals` · Clients: FW · Tickets: FL-APPROVALS-INBOX, WEB-APPROVALS-INBOX
- Job: Answer every open card across bots in one place.
- Binds to: `listApprovals`, `answerApproval`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `inbox-row` | opens the card |
| `inbox-bulk-allow` | answers identical actions |
| `inbox-filter-bot` | filters by bot |

## S11 Routines

- Route: `/routines` · Clients: FW · Tickets: FL-ROUTINES, WEB-ROUTINES
- Job: List, create, pause and inspect single-prompt and multi-step DAG routines (`CR-009`, `D-055`) and their runs.
- Binds to: `listRoutines`, `createRoutine`, `getRoutine`, `updateRoutine`, `deleteRoutine`, `runRoutineNow`, `listRoutineRuns`, `listRoutineRunSteps`, `getRoutineWebhook`, `rotateRoutineWebhook`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `routine-new` | opens the editor |
| `routine-save` | routine listed with next three fire times |
| `routine-pause` | status paused |
| `routine-run-now` | a run appears in history |
| `trigger-add` | adds a trigger row |
| `webhook-rotate` | new secret shown once |
| `routine-workflow-mode-dag` | switches editor to multi-step DAG workflow mode |
| `routine-step-add` | adds a DAG step row |
| `routine-step-depends` | toggles upstream step dependency edges |
| `routine-dag-preview` | previews topological parallel execution waves and detects cycles |
| `routine-briefing-open` | opens consolidated Morning Briefing drawer |

## S12 Skills

- Route: `/skills` · Clients: FW · Tickets: FL-SKILLS, WEB-SKILLS
- Job: Browse, write, upload multi-file bundles (`SKILL.md`, `scripts/*.py|*.sh`, `references/*`, `assets/*`), approve script digests, attach skills to any bot, import and roll back skills (`CR-003`, `D-041`).
- Binds to: `listSkills`, `createSkill`, `getSkill`, `putSkill`, `deleteSkill`, `listSkillRevisions`, `rollbackSkill`, `importSkill`, `listSkillFiles`, `getSkillFile`, `putSkillFile`, `deleteSkillFile`, `approveSkillScript`, `attachBotSkill`, `detachBotSkill`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `skill-new` | opens the editor |
| `skill-save` | new revision listed |
| `skill-rollback` | previous revision active |
| `skill-import` | preview then added |
| `skill-file-add` | adds or uploads a file under `scripts/`, `references/`, or `assets/` and bumps revision |
| `skill-file-delete` | removes the file and bumps revision |
| `skill-script-approve` | records digest-pinned consent for the script SHA-256 |
| `skill-bot-attach` | attaches or detaches the skill on the selected bot |

## S13 Plugins and registry

- Route: `/plugins` · Clients: FW · Tickets: FL-PLUGINS, WEB-PLUGINS
- Job: Install, update and remove plugins; browse the registry.
- Binds to: `listInstalledPlugins`, `installPlugin`, `getInstalledPlugin`, `updatePlugin`, `uninstallPlugin`, `searchRegistry`, `getRegistryPlugin`, `listRegistryVersions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `registry-search` | results update |
| `plugin-install` | install card with permissions |
| `install-consent` | plugin listed as installed |
| `plugin-update` | permission diff shown |
| `plugin-remove` | plugin removed |

## S14 MCP servers

- Route: `/mcp` · Clients: FW · Tickets: FL-MCP-SERVERS, WEB-MCP-SERVERS
- Job: Add a server by pasting anything, test it, sign in, set per-tool policy, and override domain routing to Browser MCP (`CR-009`, `D-058`).
- Binds to: `listMcpServers`, `parseMcpPaste`, `createMcpServer`, `getMcpServer`, `updateMcpServer`, `deleteMcpServer`, `testMcpServer`, `listMcpTools`, `putMcpToolPolicy`, `startMcpOAuth`, `listDomainPolicies`, `putDomainRoutingPolicy`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `mcp-paste-add` | parsed form with missing values requested |
| `mcp-test` | Connected: N tools or a named failure |
| `mcp-signin` | opens the sign-in page |
| `mcp-tool-policy` | policy saved |
| `mcp-toggle` | server on or off |
| `mcp-deny-force-browser` | denies MCP connector for the domain and saves `force_browser` routing policy |
| `mcp-open-integrations-hub` | opens `/integrations` hub (`S37`) |

## S15 Companions

- Route: `/companions` · Clients: FW · Tickets: FL-COMPANIONS, WEB-COMPANIONS
- Job: Create, name, resize, wake, sleep and destroy companion computers; see limits.
- Binds to: `listComputers`, `createComputer`, `getComputer`, `updateComputer`, `deleteComputer`, `wakeComputer`, `sleepComputer`, `getEntitlements`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `companion-new` | create form with provider, size, region |
| `companion-create` | companion listed as creating then running |
| `companion-wake` | state running |
| `companion-sleep` | state stopped |
| `companion-destroy` | removed after confirm |
| `companion-limit` | limit message with plan link |

## S16 Devices

- Route: `/devices` · Clients: FW · Tickets: FL-DEVICES, WEB-DEVICES
- Job: See hosts, companions, phones and browsers linked to the account; approve links and revoke.
- Binds to: `listDevices`, `getDevice`, `approveDeviceLink`, `revokeDevice`, `listReauthRequests`, `approveReauthRequest`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `device-approve` | device listed as linked |
| `device-revoke` | device marked revoked |

## S17 Models and inference

- Route: `/models` · Clients: FW · Tickets: FL-MODELS, WEB-MODELS
- Job: Set engines and keys (including first-class xAI / Grok with `XAI_API_KEY` BYOK, provider badge `xAI`, capability pills for Vision/Tools/Reasoning/Structured Output, context windows, and pricing), choose Google Gemini backend mode for local `hugod` / bot-managed keys (`google_vertex` via ADC / linked Vertex credentials vs `google_ai_studio` via API key), model roles, view unified `cloud:`/`local:` selectable catalog with active account policy banner, and see the HUGO Inference catalog and balance.
- Binds to: `listInferenceModels`, `listSelectableModels`, `getEffectiveModelPolicy`, `getBalance`, `listPriceList`, `listApiKeys`, `createApiKey`, `revokeApiKey`, `listCredentials`, `createCredential`, `rotateCredential`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `engine-add-key` | engine shows connected (supports Anthropic, OpenAI, Google Gemini, xAI / Grok, and OpenAI-compatible providers) |
| `secret-info-trigger-<KEY>` | toggles an accessible `(i)` info popover (`secret-info-popover-<KEY>`) explaining what the known BYOK provider key is for, consuming services, and where to obtain or rotate it (`CR-023`) |
| `engine-google-mode-pick` | switches local/provider-backed Gemini between `google_vertex` (ADC / linked Vertex credentials) and `google_ai_studio` (API key) with a visible status label |
| `apikey-create` | key shown once |
| `apikey-revoke` | key listed revoked |
| `models-profiles-tab` | opens `S38` (`/models/profiles`) |

## S18 Memory

- Route: `/bots/:botId/memory` · Clients: FW · Tickets: FL-MEMORY, WEB-MEMORY
- Job: Read, edit, inspect the learning changelog, and undo what a bot remembers across `agent_knowledge`, `task_knowledge`, and `global_knowledge` layers (`CR-003`, `D-043`).
- Binds to: `listMemoryFiles`, `readMemoryFile`, `writeMemoryFile`, `undoMemoryChange`, `listMemoryJournal`, `getSharedMemory`, `putSharedMemory`, `listKnowledgeEntries`, `putKnowledgeEntry`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `memory-save` | new revision; conflict notice if the bot wrote meanwhile |
| `memory-undo` | previous content restored |
| `memory-toggle` | memory switch saved |
| `memory-layer-tab` | switches between `agent_knowledge`, `task_knowledge`, and `global_knowledge` |
| `memory-journal-open` | shows learning revision diff with run provenance and undo action |

## S19 Channel

- Route: `/channels/:channelId` · Clients: FW · Tickets: FL-CHANNELS, WEB-CHANNELS
- Job: Work with several bots in one conversation with routing and limits.
- Binds to: `getChannel`, `updateChannel`, `putChannelMembers`, `sendChannelMessage`, `createChannel`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `channel-send` | routed bot replies |
| `channel-members-save` | member list updated |
| `channel-routing-pick` | routing saved |

## S20 Activity and audit

- Route: `/audit` · Clients: FW · Tickets: FL-AUDIT, WEB-AUDIT, CR-030
- Job: Search, filter, inspect details of, and export every Team/Org or Platform audit event (`audit_events` + `platform_admin_audit`).
- Binds to: `listAuditEvents`, `exportAuditEvents`, `listPlatformAuditEvents`, `exportPlatformAuditEvents`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `audit-filter` | rows filtered by search, actor, action, resource kind, outcome, bot, or date range |
| `audit-export` | CSV or JSON downloads with active filters |
| `audit-scope-org` / `audit-scope-platform` | switches between Team/Org and Platform audit logs (Platform tab shown only with `platform_audit:read`) |
| `audit-row-<id>` | opens `audit-detail-drawer` displaying full metadata, actor, request/IP context, timestamp, and chain hashes |

## S21 System Health & Build Versions

- Route: `/health` (and `/admin/system/health`, `/admin/health` aliases) · Clients: FW · Tickets: FL-HEALTH, WEB-HEALTH, CR-034
- Job: Public fleet health and version parity page (VERSIONING V5), including production corpus artifact reporting (`computer-image` digest/version and `plugins-bundle` hash/version wired via `fleet.ManifestCorpusProvider`, closing `G-102`) alongside schema migration version so `Computer Image, Plugins & Schema` displays `HEALTHY` on version-matched deployments and `DEGRADED` on real artifact drift or unreachable services.
- Binds to: `getFleetHealth`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `system-health-refresh` | report refetched |
| `ui-version` | opens /health |
| `ui-version-update` | reloads the app |

## S22 Account and settings

- Route: `/settings` · Clients: FW · Tickets: FL-ACCOUNT-SETTINGS, WEB-ACCOUNT-SETTINGS, CAP-USER-PROFILE, CAP-UI-VERSION-FOOTER
- Job: Entry point to User Profile (`/settings/profile`), human notification endpoint registration (`ios`/`macos`/`windows`/`android`/`web`), theme, About HuGo build version dialog, and sign out.
- Binds to: `getMe`, `getMyPermissions`, `getMyProfile`, `logout`, `registerPushToken`, `deletePushToken`, `listNotificationEndpoints`, `getAccount`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `settings-open-profile` | opens `S44` User Profile & Linked Auth (`/settings/profile`) (`CR-017`) |
| `settings-theme` | theme changes |
| `settings-logout` | returns to sign in |
| `settings-push-toggle` | push registered or removed for this human endpoint |
| `about-dialog-open` | opens the About HuGo dialog showing stamped 5-part `VERSION`, build number, commit hash, build date, and fleet parity (`CR-017`) |
| `about-version-copy` | copies the stamped 5-part build version string from About HuGo dialog (`CR-017`) |
| `about-open-health` | navigates from About HuGo dialog to `/health` (`CR-017`) |
| `settings-about-open` | opens the About HuGo dialog (`about-dialog`) from Settings |

## S23 Billing and usage

- Route: `/portal/billing` · Clients: W · Tickets: WEB-BILLING
- Job: Balance, Cloud-billed vs. BYOK/Local usage split (`hosted_by` / `billing_mode` filter, `$0` cloud charge on BYOK/local with optional estimated provider cost), full token breakdown (uncached input, cached input hits, cache writes, output, reasoning, total tokens), breakdowns by Model/SKU, Call Kind (`turn`/`router`/`autoreview`/`computer_mode`/`upkeep`/`compaction`/`subagent`), Capability (`kind`), Bot, and Run, monthly spend budget & alert thresholds, CSV/JSON export, invoices, and credit top-up (`CR-012`, `D-071`..`D-074`).
- Binds to: `getBalance`, `listUsage`, `getUsageSummary`, `exportUsage`, `getBillingBudget`, `putBillingBudget`, `listPriceList`, `createCheckout`, `listInvoices`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `billing-buy` | opens checkout |
| `usage-range` | usage table and summary cards update for the selected window |
| `billing-scope-filter` | switches view between `All`, `HuGo Cloud (Billed)`, and `BYOK / Local ($0 Cloud)` |
| `usage-group-by` | switches grouped breakdown between `Model / SKU`, `Call Kind`, `Capability`, `Bot`, `Run`, and `Day` |
| `usage-export` | downloads filtered usage ledger as CSV or JSON |
| `budget-save` | saves monthly `hugo_cloud` spend limit, alert threshold %, and optional hard-stop toggle (hidden/disabled without `billing:admin`) |
| `invoice-open` | invoice opens |

## S24 Plan and limits

- Route: `/portal/plan` · Clients: W · Tickets: WEB-PLAN-LIMITS
- Job: See entitlements and usage against them.
- Binds to: `getEntitlements`, `getAccount`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `plan-upgrade` | opens checkout |

## S25 Team / Org Manager & Members (`CR-030`)

- Route: `/portal/members` · Clients: W · Tickets: WEB-ORG-MEMBERS, CR-030
- Job: Manage Team/Org profile details (`name`, `slug`, `kind`), invite/remove members and set Org roles (`owner`, `admin`, `member`, `viewer`, `approver`), distinguish `member` vs `individual` accounts, and inspect shared Org bots/resources & inherited Org policy/approval rules.
- Binds to: `getAccount`, `updateAccount`, `getAccountSummary`, `listMembers`, `inviteMember`, `updateMemberRole`, `removeMember`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `org-details-save` | updates Org name/slug via `updateAccount` |
| `member-invite` | invite listed |
| `member-role-save` | role updated |
| `member-remove` | member removed after confirm |

## S26 SSO providers

- Route: `/portal/sso` · Clients: W · Tickets: WEB-SSO-PROVIDERS
- Job: Configure OIDC providers and group mappings; test a provider.
- Binds to: `listOidcProviders`, `createOidcProvider`, `updateOidcProvider`, `testOidcProvider`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `oidc-new` | provider form |
| `oidc-save` | provider listed; secret never shown |
| `oidc-test` | probe result shown |

## S27 Approval policies

- Route: `/portal/policies` · Clients: W · Tickets: WEB-POLICIES
- Job: Edit CEL rules, test them against sample actions.
- Binds to: `listPolicyRules`, `putPolicyRules`, `testPolicyRules`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `policy-save` | rules saved with version |
| `policy-test` | decision and matching rule shown |

## S28 Publisher console

- Route: `/portal/publisher` · Clients: W · Tickets: WEB-PUBLISHER
- Job: Claim a namespace, add keys, publish and revoke plugin versions.
- Binds to: `getMyPublisher`, `claimPublisher`, `addPublisherKey`, `publishPlugin`, `revokeRegistryVersion`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `publisher-claim` | namespace claimed |
| `publisher-key-add` | key listed |
| `publish-upload` | version listed |
| `version-revoke` | version marked revoked |

## S29 Operator console

- Route: `/operator` (and `/admin/operator` alias; Platform Admin sidebar label **Operator Console**, `CR-034`) · Clients: W · Tickets: WEB-OPERATOR, CR-034
- Job: Fleet detail, plans, per-account entitlement overrides, versioned SKU rate-card (`price_list`) management (`CR-012`, `D-071`, `D-074`), client version & force-update policy controls (`CR-009`, `D-051`), and known connector directory curation (`CR-009`, `D-058`) (platform operators).
- Binds to: `getFleetDetail`, `listPlans`, `putPlan`, `putEntitlementOverrides`, `listInferenceModels`, `putPriceListEntry`, `getClientVersionPolicy`, `putClientVersionPolicy`, `listKnownDirectory`, `putKnownDirectoryEntry`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `plan-save` | plan saved |
| `override-save` | override listed with reason |
| `sku-price-save` | new versioned `price_list` effective window saved without rewriting historical ledger rows |
| `operator-min-version-save` | updates minimum and recommended client version policy for the selected platform (`CR-009`) |
| `operator-force-update-toggle` | toggles mandatory HTTP 426 / WS 4426 force-update lock for the selected platform (`CR-009`) |
| `operator-directory-save` | saves a signed entry in the known connector directory (`CR-009`) |

## S30 Link a device

- Route: `/link` · Clients: FW · Tickets: FL-DEVICE-LINK, WEB-DEVICE-LINK
- Job: Approve a device or extension by entering its code or scanning a QR.
- Binds to: `approveDeviceLink`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `link-code-submit` | device linked message |

## S31 A2A Delegation Board (`CR-003`)

- Route: `/assignments` · Clients: FW · Tickets: CAP-A2A-FL, CAP-A2A-WEB
- Job: View agent-to-agent delegation trees, structured payloads and artifacts, authorization trail, and cancel active assignments (`D-042`).
- Binds to: `listAssignments`, `getAssignment`, `createAssignment`, `cancelAssignment`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `assignment-filter-status` | filters assignments by status (`open`, `working`, `waiting`, `done`, `failed`, `cancelled`) |
| `assignment-row` | opens delegation tree, structured payload/artifact refs, and audit trail |
| `assignment-cancel` | cancels an active assignment with visible confirmation |

## S32 Credentials & Saved Logins Vault (`CR-003`)

- Route: `/credentials` · Clients: FW · Tickets: CAP-VAULT-FL, CAP-VAULT-WEB
- Job: Store, rotate, scope (`site_patterns`, `allowed_bot_ids`), and revoke encrypted passwords and site logins without ever displaying saved plaintext (`D-044`).
- Binds to: `listCredentials`, `createCredential`, `getCredential`, `updateCredential`, `rotateCredential`, `deleteCredential`, `putCredentialGrants`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `credential-new` | opens masked create form (`name`, `kind`, `site_patterns`, `username_hint`, masked secret) |
| `credential-save` | saves encrypted credential; list shows metadata only, never plaintext |
| `credential-rotate` | replaces secret ciphertext and updates `rotated_at` |
| `credential-grants-save` | saves bot access bindings |
| `credential-revoke` | marks credential revoked after confirm |

## S33 Knowledge Hub & Learning Proposals (`CR-003`)

- Route: `/knowledge` (user/org browse) and `/portal/knowledge` (admin governance) · Clients: FW · Tickets: CAP-KNOWLEDGE-FL, CAP-KNOWLEDGE-WEB
- Job: Browse, edit, review agent self-learning proposals, promote validated learnings across `agent_knowledge`, `task_knowledge`, and `global_knowledge`, and roll back revisions (`D-043`).
- Binds to: `listKnowledgeEntries`, `getKnowledgeEntry`, `putKnowledgeEntry`, `deleteKnowledgeEntry`, `listKnowledgeRevisions`, `undoKnowledgeEntry`, `approveKnowledgeProposal`, `rejectKnowledgeProposal`, `promoteKnowledgeEntry`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `knowledge-layer-filter` | filters entries by `agent_knowledge`, `task_knowledge`, or `global_knowledge` |
| `knowledge-save` | saves entry revision with optimistic `baseRev` conflict handling |
| `knowledge-proposal-approve` | activates a proposed `global_knowledge` learning (`knowledge:admin`) |
| `knowledge-proposal-reject` | marks proposal rejected with reason (`knowledge:admin`) |
| `knowledge-promote` | promotes a validated `agent_knowledge` or `task_knowledge` entry to `global_knowledge` |
| `knowledge-undo` | restores the selected prior revision |

## S34 Browser Backends & Routing (`CR-007`; `S31`..`S33` reserved by `CR-003`)

- Route: `/browser-backends` (app) and `/portal/browser-backends` (portal) · Clients: FW · Tickets: `CAP-BRW-FL`, `CAP-BRW-WEB`
- Job: Configure multi-backend Browser MCP adapters (`playwright-mcp`, `playwright-persistent-mcp`, opt-in local `chrome-devtools-mcp`, managed cloud `browserbase-mcp`, `kernel-mcp`, and `custom-mcp-browser`), manage BYOK/org credentials (metadata-only, never displaying secret values), edit hierarchical org/bot routing defaults and ordered domain-pattern rules (with explicit offline-laptop fallback and VPN non-downgrade badges), and test URL routing decisions.
- Binds to: `listBrowserBackends`, `createBrowserBackend`, `updateBrowserBackend`, `deleteBrowserBackend`, `testBrowserBackend`, `getOrgBrowserRouting`, `putOrgBrowserRouting`, `getBotBrowserRouting`, `putBotBrowserRouting`, `deleteBotBrowserRouting`, `previewBrowserRouting`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `browser-backend-add` | opens backend configuration modal (`playwright-mcp`, `playwright-persistent-mcp`, `chrome-devtools-mcp`, `browserbase-mcp`, `kernel-mcp`, `custom-mcp-browser`) |
| `browser-backend-save` | saves backend config and encrypted BYOK secret (secret input cleared; never returned) |
| `browser-backend-toggle` | enables or disables backend (hidden/disabled without `browser_backend:admin`) |
| `browser-backend-test` | probes backend health and displays status badge + latency with text label |
| `devtools-optin-toggle` | toggles local `hugod` Chrome DevTools MCP consent and shows loopback + allowlist warning |
| `devtools-revoke-tabs` | immediately revokes all active Chrome DevTools MCP tab consents on local `hugod` |
| `routing-scope-pick` | switches between Org Default and per-bot override (`?bot=:botId`) |
| `routing-mode-pick` | selects routing mode (`auto`, `local_only`, `cloud_stateless`, `cloud_stealth`) |
| `routing-rule-add` | adds an ordered domain-pattern routing rule (blocks `fallback_cloud_stealth` on `local_only` rules with inline validation) |
| `routing-rule-save` | saves policy and rules with optimistic `version` check |
| `routing-preview-run` | simulates URL + host online/offline state and shows winning tier, backend, and fallback action |

## S35 Research Gatherer (`CR-009`, `D-054`; `S34` reserved by `CR-007`)

- Route: `/research` · Clients: FW · Tickets: CAP-RESEARCH-FL, CAP-RESEARCH-WEB (`apps/web/src/routes/research/`)
- Job: Launch deep multi-source Research Mode runs, inspect sub-questions, source tree, citations, and contradiction cross-checks, and export compiled Markdown/HTML/PDF deliverables.
- Binds to: `listResearchBundles`, `getResearchBundle`, `createResearchBundle`, `cancelResearchBundle`, `exportResearchArtifact`, `research.bundle.updated`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `research-new-btn` | opens new research bundle dialog |
| `research-new-run` | submits and dispatches a new Special Research Mode bundle |
| `research-bundle-row-<id>` | opens research bundle detail (sub-questions, tainted sources, citations, contradictions) |
| `research-source-inspect-<id>` / `research-source-inspect` | opens the read-only tainted source snapshot metadata panel |
| `research-export-md` | downloads compiled Markdown deliverable |
| `research-export-html` | downloads compiled HTML deliverable |
| `research-export-pdf` | downloads compiled PDF deliverable |
| `research-cancel-btn` | cancels an active Gatherer run |

## S36 Storage & Local Cache (`CR-009`, `D-057`)

- Route: `/storage` · Clients: FW · Tickets: CAP-CACHE-FL, CAP-CACHE-WEB (`apps/web/src/routes/storage/`)
- Job: Inspect Cloud vs. Host vs. Local Cache usage per device across all 6 categories, adjust default tier and local cache cap, pin/unpin individual objects, and run safe `Clear Cache` without touching protected `browser_auth_profiles`.
- Binds to: `getStorageSummary`, `listStorageObjects`, `putStoragePolicy`, `pinStorageObject`, `unpinStorageObject`, `clearLocalCache`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `storage-tier-default-select` | selects default storage tier (`cloud` / `host`) for device |
| `storage-cache-cap-input` | configures device local cache cap (GB) |
| `storage-cache-save-btn` | saves storage tier and cache cap policy (`storage:admin`) |
| `storage-category-filter-<cat>` | filters cached objects by category (`all\|artifacts\|recordings\|browser_cache\|skill_venvs\|offline_db\|logs_temp`) |
| `storage-clear-category` | opens safe clear confirmation for the currently filtered cache category (`storage:write`) |
| `storage-object-pin-<sha>` | pins or unpins an individual cached object against LRU eviction (`storage:write`) |
| `storage-clear-cache-btn` | clears evictable unpinned cache after confirmation (never deletes `browser_auth_profiles` or pinned items) |

## S37 Top 20 Integrations & Discovery Policies (`CR-009`, `D-053`, `D-058`)

- Route: `/integrations` · Clients: FW · Tickets: CAP-INTEGRATIONS-FL, CAP-INTEGRATIONS-WEB (`apps/web/src/routes/integrations/`)
- Job: Connect baked-in Top 20 HuGo default integrations with 1-click setup cards, run multi-protocol domain discovery (Cloud Directory, DNS/Poppy, `.well-known`), approve or deny discovered digital/MCP connectors, and configure per-domain routing policies including explicit `force_browser` overrides (`CR-007` Browser MCP).
- Binds to: `listTop20Integrations`, `listKnownDirectory`, `listDomainPolicies`, `discoverDomainIntegrations`, `decideDiscoveredIntegration`, `putDomainRoutingPolicy`, `createMcpServer`, `startMcpOAuth`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `integration-top20-card-<id>` | displays Top 20 default connector card metadata and trust tier |
| `integration-connect-btn-<id>` | opens guided vault-pointer / OAuth PKCE onboarding dialog for the connector |
| `integration-top20-connect` | registers the selected Top 20 connector and initiates OAuth PKCE when applicable (`mcp_server:write`) |
| `integration-discover-input` | accepts a domain to scan via Cloud Directory + DNS/Poppy + `.well-known` |
| `integration-discover-btn` | triggers on-demand multi-protocol discovery scan without auto-installing (`integration_policy:write`) |
| `integration-consent-approve-<id>` | approves discovered digital/MCP connector (`integration_policy:write`, `policy.Decide` + audit) |
| `integration-consent-force-browser-<domain>` | denies digital connector and pins domain to `force_browser` (`CR-007` Browser MCP) |
| `integration-policy-mode-<domain>` | updates per-domain routing mode (`digital_preferred\|ask_on_discover\|force_browser\|digital_only`, `integration_policy:admin`) |
| `integration-policy-digital` / `integration-policy-ask` / `integration-policy-force-browser` | quick-adds a per-domain routing policy in the selected mode (`integration_policy:admin`) |

## S38 Model Profiles & Governance (`CR-010`, `D-068`, `D-069`)

- Route: `/models/profiles` and `/portal/model-governance` · Clients: FW · Tickets: CAP-MDL-FL, CAP-MDL-WEB
- Job: Create, edit, delete, and dry-run test natural-language routing profiles (`user`, `bot`, `account` scopes), and (for `owner`/`admin` holding `model_policy:admin`) configure account/bot/role model selection governance including `cloud_auto_only` Auto Lockdown, `profile_locked`, and `curated` allowlists.
- Binds to: `listModelProfiles`, `createModelProfile`, `getModelProfile`, `updateModelProfile`, `deleteModelProfile`, `testModelProfile`, `listSelectableModels`, `getAccountModelPolicy`, `getEffectiveModelPolicy`, `putAccountModelPolicy`, `deleteAccountModelPolicyOverride`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `profile-new` | opens the natural-language profile editor |
| `profile-scope-pick` | switches scope (`user`, `bot`, or `account` when `model_profile:admin` is granted) |
| `profile-save` | saves profile with optimistic version and updates the profile list |
| `profile-delete` | deletes the profile after confirm (or surfaces `409` if referenced by an active locked policy) |
| `profile-test-run` | runs `testModelProfile` against a sample prompt and shows resolved `cloud:`/`local:` target, effort, complexity, and short rationale |
| `policy-lock-mode-pick` | selects `unrestricted`, `curated`, `profile_locked`, or `cloud_auto_only` (Auto Lockdown; hidden without `model_policy:admin`) |
| `policy-locked-profile-pick` | chooses the mandatory `locked_profile_id` when `lock_mode = profile_locked` |
| `policy-allow-local-toggle` | toggles `allow_local_byok` |
| `policy-allow-custom-toggle` | toggles `allow_custom_profile_text` |
| `policy-save` | saves `account_model_policies` via `putAccountModelPolicy` and updates effective status banner |

## S39 Platform maintenance (`CR-014`, `D-075`, `D-076`)

- Route: `/admin/platform/maintenance` · Clients: W · Tickets: CAP-PLAT-ADMIN-WEB
- Job: Toggle maintenance mode, run drain / reconciliation / cache controls, and inspect fleet version + health from the Platform Admin control plane.
- Binds to: `getPlatformMaintenance`, `putPlatformMaintenance`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `maintenance-mode-toggle` | enables or disables maintenance mode with a visible status label |
| `maintenance-drain-run` | starts a drain / quiesce action and shows the queued operation |
| `maintenance-cache-reconcile` | triggers background reconciliation and cache refresh |
| `maintenance-fleet-refresh` | refetches fleet health / version state |

## S40 Platform Admins (`CR-014`, `D-075`)

- Route: `/admin/platform/admins` · Clients: W · Tickets: CAP-PLAT-ADMIN-WEB
- Job: List, add, promote, and revoke Platform Admins while preventing removal of the last active Platform Admin.
- Binds to: `listPlatformAdmins`, `createPlatformAdmin`, `updatePlatformAdmin`, `removePlatformAdmin`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `platform-admin-add` | opens the add / promote Platform Admin flow |
| `platform-admin-promote` | grants Platform Admin access to the selected user |
| `platform-admin-revoke` | revokes Platform Admin access unless it would remove the last active admin |
| `platform-admin-audit-open` | opens immutable audit detail for the selected admin change |

## S41 Platform secrets (`CR-014`, `D-076`, `CR-023`)

- Route: `/admin/platform/secrets` (alias `/platform/secrets`) · Clients: W · Tickets: CAP-PLAT-ADMIN-WEB, CR-023
- Job: Manage all platform-owned secrets through a grouped Known Platform Secrets Catalog (`Authentication & OIDC`, `AI & Bifrost Routing`, `Cloud Stealth Browsers`, `Companions & Sandboxes`, `Push, Billing & Mail`, and `Core Infrastructure`) plus custom secret entries without ever returning plaintext secret material, displaying metadata-only status (`Configured`, `External / GSM`, `External / Env`, `Not set`), accessible `(i)` info popovers for every known secret, and one-click Set/Rotate pre-fill, while keeping platform secrets strictly distinct from tenant BYOK vault entries.
- Binds to: `listPlatformSecrets`, `createPlatformSecret`, `rotatePlatformSecret`, `revokePlatformSecret`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `platform-secret-create` | opens a write-only create form with known-secret selector and custom name input, storing only KMS-sealed secret material and metadata fingerprint |
| `platform-secret-set-<KEY>` | opens the write-only create/set form pre-filled with the canonical secret name and provider for a known catalog entry |
| `platform-secret-rotate` | rotates the selected platform secret and updates rotation metadata |
| `platform-secret-revoke` | revokes the selected platform secret version |
| `platform-secret-filter` | filters known catalog entries and custom secret metadata by name, category, service, or provider |
| `secret-info-trigger-<KEY>` | toggles an accessible `(i)` info popover (`secret-info-popover-<KEY>`) describing purpose, consuming services, cloud required/optional status, and where to obtain or rotate the secret |

## S42 Platform OTel (`CR-014`)

- Route: `/admin/platform/otel` · Clients: W · Tickets: CAP-PLAT-ADMIN-WEB
- Job: Inspect live OTel Collector health, edit + validate pipeline/exporter config, and reload or supervised-restart the collector with post-action `/healthz` verification and GCP exporter status.
- Binds to: `getPlatformOtelStatus`, `getPlatformOtelConfig`, `putPlatformOtelConfig`, `validatePlatformOtelConfig`, `reloadPlatformOtelConfig`, `restartPlatformOtel`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `otel-config-validate` | validates the edited collector config and shows inline errors or success |
| `otel-config-save` | atomically writes collector config and shows the new revision metadata |
| `otel-reload` | requests hot reload / `SIGHUP` and reports post-reload health |
| `otel-restart` | performs supervised restart when hot reload is unavailable and reports post-restart health |

## S43 Bifrost Manager (`CR-014`, `D-076`, `CR-031`, `CR-034`)

- Route: `/admin/platform/bifrost` (and `/platform/bifrost` alias) · Clients: W · Tickets: CAP-PLAT-ADMIN-WEB, CR-031, CR-034
- Job: Dedicated **Bifrost Manager** for the Cloud Bifrost Router runtime (`hugo-bifrost`): router status & metering overview, interactive **Available Cloud Bifrost Router Models** toggle table (Layer 1 of the 4-layer Cloud Inference governance funnel), routing/fallback/circuit-breaker config editor & validator, and hot-reload / supervised restart controls. Upstream provider API keys and Gemini backend mode now live on `S58` (**Models & Keys** at `/admin/platform/models`). Strictly enforces that ONLY HuGo Inference traverses Cloud Bifrost while Team BYOK and Personal BYOK connect directly to upstream providers.
- Binds to: `getPlatformBifrostOverview`, `getPlatformBifrostStatus`, `listPlatformBifrostModels`, `putPlatformBifrostModels`, `getPlatformBifrostConfig`, `putPlatformBifrostConfig`, `validatePlatformBifrostConfig`, `reloadPlatformBifrostConfig`, `restartPlatformBifrost`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `bifrost-models-search` | filters the Cloud Bifrost Router offered models table by model name, ID, or provider (`CR-034`) |
| `bifrost-model-toggle-<modelId>` | toggles whether a platform catalog model is enabled in Cloud Bifrost Router (`CR-034`) |
| `bifrost-models-select-all` | selects all catalog models for Cloud Bifrost Router enablement (`CR-034`) |
| `bifrost-models-disable-all` | clears Cloud Bifrost Router enabled models (`CR-034`) |
| `bifrost-models-save` | persists the Cloud Bifrost Router enabled-models allowlist via `putPlatformBifrostModels` (`CR-034`) |
| `bifrost-config-validate` | validates Bifrost routing / fallback config before save |
| `bifrost-config-save` | atomically saves Bifrost routing / fallback config and updates revision metadata |
| `bifrost-reload` | requests Bifrost hot reload and shows post-reload health |
| `bifrost-restart` | performs supervised restart when reload is unavailable and shows post-restart health |

## Additive Clickables on Existing Screens (planned — `CR-009`)

- **Global Shell / `ForceUpdateScreen` (`D-051`):** `force-update-screen`, `force-update-action-btn`, `force-update-release-notes-link`.
- **S02 Chat (`D-054`):** `chat-mode-research-toggle` (switches prompt execution to `mode: "research"`).
- **S07 Routines (`D-055`):** `routine-dag-mode-toggle`, `routine-dag-add-step-btn`, `routine-dag-step-node-<key>`, `routine-dag-run-timeline`.
- **S08 Browser / S32 Vault / Attention Drawer (`D-056`):** `mfa-quick-entry-input`, `mfa-quick-entry-submit`, `mfa-takeover-browser-btn`, `mfa-policy-local-profile-toggle`, `mfa-policy-totp-select`, `mfa-policy-otp-optin-toggle`.

## S44 User Profile, Linked Auth & Active Tokens (`CR-017`, updated `CR-049`)

- Route: `/settings/profile` · Clients: FW · Tickets: CAP-USER-PROFILE, CR-049
- Job: View canonical verified login email (read-only), edit required minimum profile details (`first_name`, `last_name`, `age`, `phone_number`) plus optional profile fields (`display_name`, `avatar_url`, `locale`, `timezone`, `bio`, `job_title`, notification preferences), set or rotate an account password anytime while logged in (`changeMyPassword`, supporting SSO/JIT accounts without a prior password), inspect linked OIDC/Google auth methods, review pending companion/subagent re-auth requests, and revoke active sessions, tokens, or devices.
- Binds to: `getMyProfile`, `updateMyProfile`, `changeMyPassword`, `listMyAuthMethods`, `listMyTokens`, `revokeMyToken`, `listReauthRequests`, `approveReauthRequest`, `listNotificationEndpoints`, `revokeDevice`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `profile-email-readonly` | displays canonical verified login e-mail as strictly read-only (`PATCH` mutation returns `422 /email`) |
| `profile-first-name` | edits required first name (`1..80` chars, minimum profile detail, `CR-049`) |
| `profile-last-name` | edits required last name (`1..80` chars, minimum profile detail, `CR-049`) |
| `profile-age` | edits required age (`13..150`, minimum profile detail, `CR-049`) |
| `profile-phone-number` | edits required phone number (E.164 / standard phone format, minimum profile detail, `CR-049`) |
| `profile-display-name` | edits user display name |
| `profile-avatar-url` | edits HTTPS avatar image URL with preview and validation |
| `profile-locale` | selects BCP-47 locale |
| `profile-timezone` | selects IANA timezone |
| `profile-bio` | edits short user bio |
| `profile-job-title` | edits job title / role description |
| `profile-save` | validates required minimum profile fields and persists changes via `updateMyProfile`, displaying visible confirmation with updated timestamp (hidden without `self:write`) |
| `profile-password-current` | enters current password when `has_password` is `true` (omitted for SSO/JIT accounts setting their first password, `CR-049`) |
| `profile-password-new` | enters new password (`>= 12` chars) to set or rotate local e-mail/password sign-in (`CR-049`) |
| `profile-password-confirm` | confirms new password prior to calling `changeMyPassword` (`CR-049`) |
| `profile-password-submit` | sets or rotates the user's password via `changeMyPassword` (`PUT /api/v1/me/password`, hidden without `profile:write`) and updates the password status pill (`CR-049`) |
| `profile-auth-methods` | lists sanitized linked OIDC/SSO auth methods from `listMyAuthMethods` |
| `profile-tokens-list` | lists active sessions and class-scoped tokens from `listMyTokens` |
| `profile-token-revoke-<id>` | revokes the selected active session/app/companion token via `revokeMyToken` and removes it from the active list (hidden without `self:write`) |
| `profile-device-revoke` | revokes the selected linked device via `revokeDevice` after confirmation (hidden without `device:admin`) |
| `profile-reauth-list` | lists pending companion and subagent re-auth prompts |
| `profile-reauth-approve-<id>` | approves a pending headless companion or subagent re-auth request via `approveReauthRequest` and removes it from the pending list (hidden without `self:write`) |
| `profile-reauth-deny-<id>` | denies a pending headless companion or subagent re-auth request via `approveReauthRequest` and removes it from the pending list (hidden without `self:write`) |

## S45 Token Lifetime Policies & Re-Auth Governance (`CR-017`)

- Route: `/portal/token-policies` · Clients: W · Tickets: CAP-AUTH-TOKEN-TTL
- Job: View and manage per-token-class expiry policies (`web_session`, `interactive_app`, `companion_daemon`, `subagent_worker`, `api_key`: access TTL, max lifetime, idle expiry, re-auth grace window) clamped within platform bounds.
- Binds to: `listTokenPolicies`, `putTokenPolicy`, `listPlatformTokenPolicies`, `putPlatformTokenPolicy`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `token-policy-table` | lists effective tenant policies for all 5 canonical `token_class` rows alongside platform min/max bounds |
| `token-policy-edit-<class>` | selects the corresponding token class row (`web_session`, `interactive_app`, `companion_daemon`, `subagent_worker`, `api_key`) for editing or inspection |
| `token-policy-class-select` | selects one of the five canonical `token_class` rows |
| `token-policy-access-ttl` | edits access token TTL within platform bounds (disabled without `token_policy:admin`) |
| `token-policy-max-lifetime` | edits absolute max lifetime before mandatory re-auth (disabled without `token_policy:admin`) |
| `token-policy-idle-expiry` | edits inactivity expiry duration (disabled without `token_policy:admin`) |
| `token-policy-save` | saves the class policy via `putTokenPolicy` (hidden without `token_policy:admin`) and shows confirmation or inline validation error |
| `token-policy-reset` | reverts unsaved edits for the selected token class (hidden without `token_policy:admin`) |

## S46 Prompt Studio & Prompt Pack Inspector (`CR-018`, `D-077`..`D-079`, `CR-050`, `D-110`)

- Route: `/settings/prompts`, `/bots/:botId/prompts`, `/runs/:runId/prompt-pack` · Clients: W · Tickets: COLLAB-UI-01 (contracts `PIPELINE-02`, `PIPELINE-04`, `CR-050`)
- Job: Browse the slot catalog by stage and placement, see the effective chain for a bot, channel, board, routine or task, draft, validate, preview (defaulting to `"Generic (Default)"` so prompt outputs can be inspected even with zero bots in the workspace, or switching to any workspace bot), activate and revert overrides, and inspect the redacted prompt pack a past run actually sent. Locked slots show a lock badge with text and offer only append.
- Binds to: `listPromptSlots`, `getEffectivePromptSlot`, `listPromptOverrides`, `createPromptOverride`, `getPromptOverride`, `updatePromptOverride`, `archivePromptOverride`, `activatePromptOverride`, `listPromptOverrideRevisions`, `revertPromptOverride`, `previewPromptAssembly`, `getRunPromptPack`, `listPlatformPromptOverrides`, `putPlatformPromptOverride`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `prompt-slot-row` | opens the slot detail with default text, variables, placement and the effective layer chain |
| `prompt-scope-select` | switches the effective view between account, bot, channel, board, routine and task |
| `prompt-override-new` | opens a draft editor for the selected slot and scope (hidden without `prompt:write`; account scope and locked slots need `prompt:admin`) |
| `prompt-override-mode` | selects `replace`, `append`, `prepend` or `disable` (locked slots offer `append` only) |
| `prompt-override-save` | saves the draft via `updatePromptOverride` and shows validation errors with line and column |
| `prompt-preview-bot-select` | selects `"Generic (Default)"` (first option, selected by default on load even with 0 workspace bots) or a specific workspace bot for prompt assembly preview |
| `prompt-preview-run` | renders the selected scenario via `previewPromptAssembly` (using `"Generic (Default)"` or the chosen workspace bot) and lists blocks by placement with bytes, tokens and pack sha |
| `prompt-override-activate` | activates the draft via `activatePromptOverride` and shows the new version |
| `prompt-override-revert` | reverts to the selected revision via `revertPromptOverride` |
| `prompt-override-archive` | archives the override via `archivePromptOverride` after confirmation |
| `prompt-pack-open` | from a run, opens the redacted prompt pack via `getRunPromptPack` with `prompt_pack_sha` and per-slot layers |
| `prompt-platform-edit` | edits a platform-scope default via `putPlatformPromptOverride` (visible only with `platform:admin`) |

## S47 Message Boards (`CR-018`, `D-083`, `D-087`)

- Route: `/boards`, `/boards/:boardId` · Clients: FW · Tickets: COLLAB-UI-02 (Web), COLLAB-UI-04 (Flutter) (contracts `ROOMS-04`, `ROOMS-05`)
- Job: See the caller's `account_all` board (one per `personal` account, or one per member in an `org` account) and `org_all` for `org` accounts, discover and join `community` boards, browse topics by kind and state, start topics, and manage which bots are members and how they are subscribed. Tier and taint always show a text label.
- Binds to: `listBoards`, `createBoard`, `getBoard`, `updateBoard`, `listBoardTopics`, `createBoardTopic`, `listBoardMembers`, `joinBoard`, `leaveBoard`, `putBoardSubscription`, `getMe`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `board-row` | opens the board with its topic list |
| `board-discover-toggle` | lists discoverable community boards (`listBoards?discover=true`) |
| `board-create` | creates a community board via `createBoard` (hidden without `board:admin`) |
| `board-create-visibility` | selects board visibility (`account`, `public`, `invite`, defaulting to `account`) |
| `board-settings-posting` | selects board posting policy (`members`, `admins`, `anyone`) before saving |
| `board-settings-bot-access` | selects board bot access (`none`, `read`, `read_post`) before saving |
| `board-settings-moderation` | selects board moderation (`none`, `pre`, `post`) before saving |
| `board-settings-save` | saves posting, bot access, moderation and guards via `updateBoard` with `expected_version` (hidden without `board:admin`) |
| `board-topic-new` | opens the new-topic form with kind (`discussion`, `question`, `task`, `data`, `announcement`) and posts via `createBoardTopic` |
| `board-topic-row` | opens `S48` for that topic |
| `board-topic-filter` | filters topics by kind and state |
| `board-join` | joins the board as a person or adds one of the user's bots via `joinBoard` |
| `board-leave` | removes the person or bot via `leaveBoard` after confirmation |
| `board-member-subscription` | sets a bot's notify mode and filter via `putBoardSubscription` |

## S48 Board Topic (`CR-018`, `D-083`, `D-090`)

- Route: `/boards/:boardId/topics/:topicId` · Clients: FW · Tickets: COLLAB-UI-02 (Web), COLLAB-UI-04 (Flutter) (contracts `ROOMS-04`, `ROOMS-05`)
- Job: Read and reply to a topic's posts with attachments and structured data, accept an answer on a question, follow a task topic through its states, and moderate. Posts by bots, other accounts or community boards carry an "untrusted" label; held, hidden and suppressed posts show their delivery reason as text.
- Binds to: `getBoardTopic`, `listBoardPosts`, `createBoardPost`, `updateBoardTopic`, `moderateBoardTopic`, `moderateBoardPost`, `addConversationAttachment`, `downloadAttachment`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `board-post-compose` | focuses the reply box with `@address` completion |
| `board-post-attach-file` | selects a real local file (`<input type="file">`) hashed with SHA-256 and uploaded via the 3-step blobs flow |
| `board-post-attach` | uploads the selected file via `blobs/uploads` + `addConversationAttachment` and shows it as a chip (disabled when `topic.conversation_id` is absent) |
| `board-post-send` | posts via `createBoardPost` and shows the post with its delivery status |
| `board-post-reply` | replies to a specific post (`reply_to_post_id`) |
| `board-topic-accept` | marks the selected reply as the accepted answer via `updateBoardTopic` (asker or asker bot's owner only) |
| `board-topic-state` | moves a task topic between allowed states via `updateBoardTopic`; refused moves show the error text |
| `board-topic-pin` | pins or locks the topic via `moderateBoardTopic` (hidden without `board:admin`) |
| `board-post-approve` | approves a `pending_moderation` post via `moderateBoardPost(approve)` (hidden without `board:admin`) |
| `board-post-moderate` | hides or restores a post via `moderateBoardPost` (hidden without `board:admin`) |
| `board-attachment-open-<id>` | downloads the specific attachment (`id`) via `downloadAttachment` (legacy alias: `board-attachment-open`) |

## S49 Agent DMs & Peer Requests (`CR-018`, `D-084`..`D-086`)

- Route: `/bots/:botId/dms`, `/bots/:botId/dms/:dmId`, `/bots/:botId/peer` · Clients: FW · Tickets: COLLAB-UI-02 (Web), COLLAB-UI-04 (Flutter) (contracts `ROOMS-01`..`ROOMS-03`)
- Job: See a bot's 1:1 DMs with other bots and tasks ("Messaged @x" / "Message from @x"), read the transcript and payloads, post as the owner, close a DM, set the bot's inbound peer mode, decide held peer requests, and revoke grants. The current mode always shows as text (`Allow all`, `Approve requests`, `Deny all`).
- Binds to: `listBotDirectMessages`, `getDirectMessage`, `listDirectMessageMessages`, `sendDirectMessage`, `openDirectMessage`, `closeDirectMessage`, `getBotPeerPolicy`, `putBotPeerPolicy`, `listPeerRequests`, `decidePeerRequest`, `revokePeerGrant`, `resolveAddress`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `dm-row` | opens the DM transcript with intents, payloads and attachments |
| `dm-new` | opens a DM from this bot to a resolved `@address` via `openDirectMessage`; a held request shows `Waiting for approval` |
| `dm-send` | posts as the owner via `sendDirectMessage` (counts as a person message and resets the hop count) |
| `dm-close` | closes the DM via `closeDirectMessage` after confirmation |
| `peer-mode-select` | sets `allow_all`, `approve_requests` or `deny_all` via `putBotPeerPolicy` (visible only to the bot owner or `bot:admin`) |
| `peer-max-inbound` | sets the per-hour inbound cap via `putBotPeerPolicy` |
| `peer-request-allow-once` | delivers the held message via `decidePeerRequest(allow_once)` |
| `peer-request-always` | delivers and adds a grant via `decidePeerRequest(always_allow)` |
| `peer-request-deny` | denies via `decidePeerRequest(deny)` |
| `peer-request-block` | blocks the sender via `decidePeerRequest(block)` |
| `peer-grant-revoke` | revokes a grant via `revokePeerGrant` after confirmation |

## S50 Bot KV & Calendar (`CR-018`, `D-079`, `D-082`)

- Route: `/bots/:botId/memory/kv`, `/settings/kv`, `/bots/:botId/calendar`, `/calendar` · Clients: FW · Tickets: COLLAB-UI-03 (Web), COLLAB-UI-05 (Flutter) (contracts `KVC-01`, `KVC-02`)
- Job: Browse, edit, pin and delete a bot's KV entries by namespace (and the shared account namespace), confirm tainted entries, see the bot's local time and timezone source, and manage calendar entries alongside projected routine fires, check-backs and deadlines. Tainted entries and projected items carry text labels.
- Binds to: `listBotKV`, `getBotKV`, `putBotKV`, `deleteBotKV`, `listAccountKV`, `getAccountKV`, `putAccountKV`, `deleteAccountKV`, `getCalendarNow`, `listCalendarEvents`, `createCalendarEvent`, `getCalendarEvent`, `updateCalendarEvent`, `cancelCalendarEvent`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `kv-namespace-tab` | switches between `bot`, `task` and `account` namespaces (account-only when opened without `botId`) |
| `kv-new` | clears the KV editor to create a new key without carrying over a selected entry's version |
| `kv-value-type` | selects the KV value type (`string`, `number`, `boolean`, `json`, `list`, `datetime`) and validates input |
| `kv-row` | opens the entry with typed value, version, provenance and TTL |
| `kv-edit-save` | saves via `putBotKV` / `putAccountKV` with `expected_version`; a stale version shows the conflict and current value |
| `kv-pin-toggle` | pins or unpins the entry |
| `kv-confirm-tainted` | confirms a tainted entry so it can render pinned |
| `kv-delete` | deletes via `deleteBotKV` / `deleteAccountKV` after confirmation (account namespace needs `kv:admin`) |
| `calendar-range` | switches day, week and month views via `listCalendarEvents` |
| `calendar-event-new` | creates an entry via `createCalendarEvent` with optional wake and reminders |
| `calendar-event-row` | opens the entry or its linked routine, check-back or task |
| `calendar-event-save` | updates via `updateCalendarEvent` with `expected_version` |
| `calendar-event-cancel` | cancels via `cancelCalendarEvent` after confirmation |

## S51 Run Transfer & Attachments (`CR-018`, `D-080`, `D-081`)

- Route: `/runs/:runId` panel, `/routines/:routineId/runs/:fireId` · Clients: FW · Tickets: COLLAB-UI-03 (Web), COLLAB-UI-05 (Flutter) (contracts `XFER-01`..`XFER-03`)
- Job: Move a running task between the host and a companion (checkpoint or live), follow transfer progress, see and download a run's input and output attachments, read a routine run's output and sentinel, and set a routine's standing context files.
- Binds to: `createRunTransfer`, `listRunTransfers`, `getRunTransfer`, `cancelRunTransfer`, `transferBotTasks`, `listRunAttachments`, `addRunAttachment`, `getAttachment`, `downloadAttachment`, `deleteAttachment`, `listRoutineAttachments`, `putRoutineAttachments`, `getRoutineRunOutput`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `run-transfer-open` | opens the transfer dialog with target device and mode (hidden without `run:transfer`) |
| `run-transfer-confirm` | starts the transfer via `createRunTransfer` and shows status `Requested`, then `Parked`, `Granted`, `Resumed` |
| `run-transfer-cancel` | cancels before grant via `cancelRunTransfer` |
| `bot-transfer-all` | opens `run-transfer-dialog` in bot scope (target placement, companion device, mode). `run-transfer-confirm` then moves all of a bot's open tasks via `transferBotTasks`. Shown with `run:transfer` once `bot_id` resolves; enabled on load |
| `run-attachment-add-file` | selects a real local file (`<input type="file">`) for a run attachment upload |
| `run-attachment-add` | uploads an input via 3-step `blobs/uploads` + `addRunAttachment` |
| `run-attachment-open` | downloads via `downloadAttachment` |
| `run-attachment-delete` | deletes via `deleteAttachment` after confirmation |
| `routine-output-open` | shows the fire's output summary, sentinel and attachments via `getRoutineRunOutput` (gated on `attachment:read`; Routine ID is a ULID, Fire ID is the 32-char lowercase hex `fire_id`) |
| `routine-attachments-file` | selects a real local file (`<input type="file">`) to add to a routine's standing context files |
| `routine-attachments-save` | merges uploaded files with existing standing files (max 20) and saves via `putRoutineAttachments` (gated on `attachment:write`) |

## S52 Manage Organizations (`CR-030`, split `CR-034`)

- Route: `/admin/platform/orgs` (alias `/platform/orgs`) · Clients: W · Tickets: CR-030, CR-034
- Job: Dedicated Organizations manager for Platform Admins. List all Organizations (`org`) and Personal (`personal`) workspaces with search and workspace-kind filters, create and edit Organizations with dynamic subscription plan selection (`listPlatformPlans`), inspect member/bot/rule/seat counts, and configure per-Org inference governance policies (`cloud_inference_enabled` and `allow_personal_byok`). User lifecycle and membership management moved to dedicated `S57` (**Manage Users** at `/admin/platform/users`).
- Binds to: `listPlatformOrgs`, `createPlatformOrg`, `updatePlatformOrg`, `listPlatformPlans`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `platform-org-create-open` | reveals create Organization form (`platform-org-create-submit` creates Org via `createPlatformOrg` with selected plan and inference governance defaults) |
| `platform-orgs-search` | filters organizations by display name, slug, ID, or plan (`CR-034`) |
| `platform-orgs-kind-filter` | filters organizations by workspace kind (`all`, `org`, `personal`) (`CR-034`) |
| `platform-org-edit-<id>` | opens inline edit form with plan selector, `cloud_inference_enabled`, and `allow_personal_byok` governance checkboxes and updates Org via `updatePlatformOrg` |

## S53 Platform Audit Logs (`CR-030`)

- Route: `/admin/platform/audit` · Clients: W · Tickets: CR-030
- Job: Inspect immutable Platform / System and cross-Org audit trails with search, actor/action/resource/outcome filters, event detail drawer, and CSV/JSON export.
- Binds to: `listPlatformAuditEvents`, `exportPlatformAuditEvents`, `listAuditEvents`, `exportAuditEvents`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `audit-filter` | filters Platform/System audit rows by search, actor, action, resource type, or outcome |
| `audit-export` | exports filtered Platform audit rows as CSV or JSON |
| `audit-row-<id>` | opens `audit-detail-drawer` with metadata, actor, request/IP context, and hashes |

## S54 Team / Org Inference & BYOK (`CR-031`, updated `CR-034`)

- Route: `/portal/team-inference` · Clients: W · Tickets: CR-031, CR-034
- Job: Configure Org-level inference governance for Team/Org Admins (`accounts.kind == 'org'`): toggle Org Cloud Inference master switch (`cloud_inference_enabled`, capped by the Org's subscription plan ceiling), toggle Org Personal BYOK policy (`allow_personal_byok` — whether Org members may configure personal provider API keys), toggle Team/Org Token availability and monthly allowance, add/rotate/revoke write-only Team BYOK provider keys (direct-to-provider, bypassing Cloud Bifrost), and explicitly toggle which models from the Plan ∩ Bifrost Cloud Inference funnel (and Team BYOK) are ENABLED for Org members. Displays human-readable display names with click/hover ID reveal.
- Binds to: `getTeamInferenceConfig`, `putTeamInferenceConfig`, `listTeamByokKeys`, `createTeamByokKey`, `rotateTeamByokKey`, `revokeTeamByokKey`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `team-cloud-inference-toggle` | enables or disables HuGo Cloud Inference for this Organization within its plan entitlement (`CR-034`, `team_inference:admin`) |
| `team-personal-tokens-toggle` | allows or blocks Org members from adding/using Personal BYOK provider tokens (`allow_personal_byok`, `CR-034`, `team_inference:admin`) |
| `team-token-toggle` | enables or disables Org member access to the Team/Org HuGo Inference Token (`team_inference:admin`) |
| `team-byok-toggle` | enables or disables Org member access to Team BYOK provider keys (`team_inference:admin`) |
| `team-model-toggle-<model>` | toggles whether a specific HuGo Inference or Team BYOK model is ENABLED for Org members (`team_inference:admin`) |
| `team-inference-save` | saves Org Cloud Inference policy, Personal BYOK policy, Team/Org Token settings, budget allowance, and enabled-models allowlist via `putTeamInferenceConfig` |
| `team-byok-key-add` | adds a write-only Team BYOK provider key via `createTeamByokKey` (never displays plaintext; routes direct-to-provider) |
| `team-byok-key-rotate-<keyId>` | rotates an active Team BYOK provider key via `rotateTeamByokKey` |
| `team-byok-key-revoke-<keyId>` | revokes a Team BYOK provider key via `revokeTeamByokKey` and scrubs ciphertext |

## S55 Personal BYOK & Models (`CR-031`, updated `CR-034`)

- Route: `/settings/models` (also exported as reusable `<PersonalByokModelsPanel />` and linked from `S17` `/models` and `S38` `/models/profiles`) · Clients: W · Tickets: CR-031, CR-034
- Job: Allow any authenticated user (standalone `personal` or Org `member`) to manage their own write-only Personal BYOK provider keys and custom Personal Models for their bots (direct-to-provider, bypassing Cloud Bifrost), and inspect all bot-selectable models grouped cleanly into **HuGo Inference (Cloud Bifrost)**, **Team / Org Models (Org Admin Enabled)**, and **Personal BYOK Models (Direct to Provider)**. Respects Org governance policies (`CR-034`): when the user's Organization disables `allow_personal_byok`, displays an explicit policy notice (`my-byok-policy-disabled-notice`) and disables Personal BYOK key/model mutations (which also fail closed with `403 personal_byok_disabled_by_org`); when Cloud Inference is disabled by Plan or Org policy, renders an informative policy note (`available-hugo-disabled-notice`). Displays human-readable display names with click/hover ID reveal.
- Binds to: `listMyByokKeys`, `createMyByokKey`, `rotateMyByokKey`, `revokeMyByokKey`, `listMyByokModels`, `createMyByokModel`, `updateMyByokModel`, `deleteMyByokModel`, `listMyAvailableModels`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `my-byok-key-add` | adds a write-only Personal BYOK provider key via `createMyByokKey` (disabled when blocked by Org `allow_personal_byok=false`) |
| `my-byok-key-rotate-<keyId>` | rotates a Personal BYOK provider key via `rotateMyByokKey` |
| `my-byok-key-revoke-<keyId>` | revokes a Personal BYOK provider key via `revokeMyByokKey` |
| `my-byok-model-add` | defines a new Personal BYOK model bound to an active personal key via `createMyByokModel` (disabled when blocked by Org `allow_personal_byok=false`) |
| `my-byok-model-toggle-<modelId>` | enables or disables a Personal BYOK model via `updateMyByokModel` |
| `my-byok-model-delete-<modelId>` | deletes a Personal BYOK model via `deleteMyByokModel` |

## S56 Platform Plans (`CR-033`, updated `CR-034`, `CR-049`)

- Route: `/admin/platform/plans` (alias `/platform/plans`) · Clients: W · Tickets: CR-033, CR-034, CR-049
- Job: List, create, edit, and archive/activate subscription plans (protecting immutable system plans such as `blocked` `Blocked / Deactivated`) with human-readable display names (plus hover `ID: <id>` and click-to-pin monospace ID toggle), pricing, spacious 4-column responsive quota/limit grid (bots, seats, companions, always-on, computer hours, routines/bot, monthly token/spend limits, storage, HuGo Inference eligibility), per-plan **Included HuGo Cloud Inference Models** allowlist (`quotas.cloud_inference_models`, Layer 2 of the 4-layer Cloud Inference governance funnel), default/public flags, live assigned account counts, and global **New-User Onboarding Default Plans** (`default_signup_plan_id` and `default_jit_plan_id`, including `blocked`).
- Binds to: `listPlatformPlans`, `createPlatformPlan`, `updatePlatformPlan`, `listPlatformBifrostModels`, `getPlatformOnboardingSettings`, `putPlatformOnboardingSettings`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `platform-plans-create` | opens the Create Plan form modal with slug, display name, description, tier/kind, pricing, quotas, HuGo Inference toggle, per-plan Cloud Inference Models picker, and default/public flags (hidden without `platform_plan:write`) |
| `platform-plans-filter` | filters plans by display name, slug/code, tier, or description |
| `platform-plans-status-filter` | filters plans by lifecycle status (`all`, `active`, `archived`) |
| `platform-onboarding-signup-plan` | selects the default plan assigned to new self-service email/password sign-ups (including `blocked`, `CR-049`) |
| `platform-onboarding-jit-plan` | selects the default plan assigned to new Google/OIDC JIT sign-ins (including `blocked`, `CR-049`) |
| `platform-onboarding-reason` | enters an optional audit reason for onboarding default plan updates (`CR-049`) |
| `platform-onboarding-save` | saves default signup and JIT plans via `putPlatformOnboardingSettings` (hidden without `platform_plan:write`, `CR-049`) |
| `platform-plan-edit-<id>` | opens the Edit Plan form pre-filled with the selected plan's display name, pricing, quotas, `cloud_inference_models` selection, and status/default flags (hidden without `platform_plan:write`) |
| `platform-plan-toggle-status-<id>` | archives or activates the selected plan via `updatePlatformPlan` without deleting plans referenced by accounts and updates its visible status pill (disabled on `system_protected` plans such as `blocked`, hidden without `platform_plan:write`) |
| `platform-plan-id-toggle-<id>` | toggles and pins the monospace `ID: <id>` readout next to the plan's display name (reverts on second click, Escape, or outside click) |
| `platform-plan-models-select-all` | selects all available HuGo Cloud Inference models for inclusion on the plan (`CR-034`) |
| `platform-plan-models-clear-all` | clears all HuGo Cloud Inference models from the plan's allowlist (`CR-034`) |
| `platform-plan-model-toggle-<modelId>` | toggles a specific Cloud Inference model on the plan's `quotas.cloud_inference_models` allowlist (`CR-034`) |
| `platform-plan-form-submit` | validates and saves the Create or Edit Plan form via `createPlatformPlan` or `updatePlatformPlan` and refreshes the plan catalog |
| `platform-plan-form-cancel` | closes the Create or Edit Plan form without saving changes |

## S57 Manage Users (`CR-034`, updated `CR-049`)

- Route: `/admin/platform/users` (alias `/platform/users`) · Clients: W · Tickets: CR-034, CR-049
- Job: Dedicated Platform Users manager split out from `S52`. List all users across the platform with search, tenancy/status pills (`All`, `Individual`, `Org Member`, `Invited`), and Organization filter dropdown; invite new users by e-mail with a per-invite subscription plan (`createPlatformUserInvite`, tracking locked `INVITED` accounts and allowing invite plan updates, resend, and revoke via `updatePlatformUserInvite` / `revokePlatformUserInvite`); create new Individual or Organization users (`createPlatformUser`); edit user display name, account status (`active` / `blocked` / `suspended` / `disabled`), and assigned personal account plan (`updatePlatformUser`, including 1-click Block / Deactivate and Restore); and assign, change role, or revert users between Organization membership and standalone Individual workspace (`assignPlatformUserMembership`).
- Binds to: `listPlatformUsers`, `createPlatformUser`, `updatePlatformUser`, `assignPlatformUserMembership`, `listPlatformUserInvites`, `createPlatformUserInvite`, `updatePlatformUserInvite`, `revokePlatformUserInvite`, `listPlatformPlans`, `listPlatformOrgs`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `platform-users-invite-toggle` | reveals the Invite User form card (`CR-049`, hidden without `platform_org:write`) |
| `platform-invite-email` | enters the invited user's e-mail address (`CR-049`) |
| `platform-invite-display-name` | enters optional display name for the invited user (`CR-049`) |
| `platform-invite-plan` | selects the subscription plan assigned when the invited user signs up or signs in via JIT (`CR-049`) |
| `platform-invite-note` | enters an optional admin note for the invite (`CR-049`) |
| `platform-invite-submit` | creates a locked `INVITED` user and `user_invites` record via `createPlatformUserInvite` (`CR-049`) |
| `platform-user-create-open` | reveals the Create User card (`platform-user-create-submit` provisions a new Individual or Org Member user via `createPlatformUser`) |
| `platform-users-search` | filters users by display name, e-mail, or ID |
| `platform-users-filter-all` | displays all platform users regardless of tenancy type |
| `platform-users-filter-individual` | filters to standalone Individual users (`tenancy_type=individual`) |
| `platform-users-filter-member` | filters to Organization Member users (`tenancy_type=member`) |
| `platform-users-filter-invited` | filters to locked `INVITED` users awaiting sign-up or JIT claim (`CR-049`) |
| `platform-invite-plan-select-<id>` | changes the assigned plan on a pending invited user (`updatePlatformUserInvite`, `CR-049`) |
| `platform-invite-resend-<id>` | resends a pending invite and refreshes its timestamp (`updatePlatformUserInvite`, `CR-049`) |
| `platform-invite-revoke-<id>` | revokes a pending invite and disables the locked `INVITED` user (`revokePlatformUserInvite`, `CR-049`) |
| `platform-users-org-filter` | filters users belonging to a specific Organization (`org_id=<id>`) |
| `platform-user-edit-<id>` | opens inline edit form to update display name, status, or personal plan via `updatePlatformUser` |
| `platform-user-block-<id>` | places an active user (`status == 'active'` and `!personal_plan_blocked`, including active members whose primary org is on `blocked`) onto the `blocked` (`Blocked / Deactivated`) personal plan via `updatePlatformUser` (`{ plan_id: 'blocked' }`, keeping `users.status = 'active'` so `shell-account-blocked-banner`, profile/password self-service, and sign-out stay reachable while workspace mutations return `403 account_blocked`, `CR-049`) |
| `platform-user-restore-<id>` | restores a blocked user via `updatePlatformUser` (always sets `status: 'active'` without unlocking `INVITED` accounts, sends `plan_id: 'free'` only when `personal_plan_blocked` is true so status-blocked org members never auto-provision a personal workspace or overwrite a paid personal plan, and hides per-user Restore when an active user is blocked only by a shared org's `blocked` plan, `CR-049`) |
| `platform-user-assign-save-<id>` | assigns or updates the user's Organization membership and Casbin role via `assignPlatformUserMembership` |
| `platform-user-set-individual-<id>` | reverts an Organization Member to a standalone Individual account via `assignPlatformUserMembership` |

## S58 Platform Models & Keys (`CR-034`)

- Route: `/admin/platform/models` (alias `/platform/models`) · Clients: W · Tickets: CR-034
- Job: Dedicated Platform Models & Upstream Provider Keys catalog split out from `S43`. Manage platform-owned upstream provider API keys and Vertex ADC credentials (`openai`, `anthropic`, `xai`, `google_vertex`, `google_ai_studio`), switch platform Gemini backend mode (`google_vertex` vs `google_ai_studio`), run live upstream provider health probes, and inspect the complete platform HuGo Cloud Inference model catalog with each model's live Cloud Bifrost Router enablement status (linking to `S43` Bifrost Manager for router toggles).
- Binds to: `listPlatformBifrostProviders`, `putPlatformBifrostProviderSecret`, `revokePlatformBifrostProviderSecret`, `testPlatformBifrostProvider`, `listPlatformBifrostModels`, `getPlatformBifrostStatus`, `getPlatformBifrostConfig`, `putPlatformBifrostConfig`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `models-provider-filter` | filters platform upstream provider pool rows by provider, auth mode, or health status |
| `models-google-mode-pick` | switches platform Gemini backend mode between `google_vertex` and `google_ai_studio` with a visible status label |
| `models-provider-secret-rotate` | rotates a write-only platform upstream provider API key without revealing plaintext via `putPlatformBifrostProviderSecret` |
| `models-provider-test` | runs a provider health / test-connection probe via `testPlatformBifrostProvider` and shows the result |
| `models-catalog-search` | filters the platform Cloud Inference model catalog by model display name, ID, or provider |

## S59 Bot Server & Fleet Node Details (`CR-035`)

- Route: `/devices/$deviceId` · Clients: W · Tickets: CR-035
- Job: Inspect a single Org Fleet Bot Server / node / companion opened by clicking any row on `S16` (`/devices`), showing human-readable display name (`<EntityLabel />` hover/click ID toggle), status pill, who created and runs it (display name and account email), when created (`created_at`), current billing period cost (`$X.XX`), active and recent named tasks with status pills, inline SVG daily cost and token/task activity charts, and recent runs/heartbeats/lifecycle history.
- Binds to: `getDeviceDetails`, `revokeDevice`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `device-details-back` | navigates back to `S16` Org Fleet & Bot Servers (`/devices`) |
| `device-details-refresh` | re-fetches `getDeviceDetails` for the current Bot Server / node |
| `device-details-revoke` | revokes the active device via `revokeDevice` and updates its status pill to `Revoked` (hidden without `device:admin`) |

## S60 Platform Pipeline & Prompts (`CR-035`)

- Route: `/admin/platform/pipeline-prompts` (alias `/platform/pipeline-prompts`) · Clients: W · Tickets: CR-035
- Job: View, edit, version, publish, inspect, and restore the Platform-wide multi-stage agent execution pipeline configuration and prompt templates (Pre-AI Safety & Routing, Context Assembly, Core Execution System Prompt, Tool-Use & Action Policy, Compaction, and Reflection) distributed automatically to members, companions, and `hugod` nodes via `getLatestRuntimePipelinePrompts`.
- Binds to: `listPlatformPipelinePrompts`, `publishPlatformPipelinePrompts`, `getPlatformPipelinePromptVersion`, `restorePlatformPipelinePromptVersion`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `pipeline-prompts-stage-tab-<stageKey>` | selects one of the six pipeline stages for editing its prompt template, enabled toggle, and model role |
| `pipeline-prompts-stage-enabled` | enables or disables the selected pipeline stage in the draft configuration |
| `pipeline-prompts-publish` | validates and publishes an immutable monotonically increasing release version (`vN`, SHA-256 digest, release notes, hash-chained audit row) via `publishPlatformPipelinePrompts` (hidden without `platform_pipeline:write`) |
| `pipeline-prompts-inspect-<version>` | loads and displays an immutable historical version via `getPlatformPipelinePromptVersion` |
| `pipeline-prompts-restore-<version>` | restores a historical version into a new monotonically increasing release via `restorePlatformPipelinePromptVersion` (hidden without `platform_pipeline:write`) |
| `pipeline-prompts-refresh` | refreshes the latest release and version history from `listPlatformPipelinePrompts` |

## S61 Team Permissions (`CR-036`)

- Route: `/portal/permissions` · Clients: W · Tickets: CR-036
- Job: Team / Org Admin governance hub (`accounts.kind == 'org'`) for controlling member capabilities across MCP Servers (Personal MCP toggle + MCP Allow List + Team-Enabled MCP Servers with mandatory `per_member_auth: true`), Team-Enabled Integrations + Allow Personal Integrations checkbox, Team Skills + Allow Personal Skills toggle, Team Plugins + Allow Personal Plugins toggle, Allowed Models + Allow Personal Models & BYOK + Enable Cloud Inference (synced with Team Inference & BYOK), and policy summaries for Platform-layer Prompts and Team / Org Portal Storage (`/portal/storage`). Displays human-readable display names (`<EntityLabel />`) with click/hover ID reveal and generous pill/button horizontal padding.
- Binds to: `getTeamPermissions`, `putTeamPermissions`, `listTeamMcpServers`, `createTeamMcpServer`, `updateTeamMcpServer`, `deleteTeamMcpServer`, `upsertTeamSharedIntegration`, `deleteTeamSharedIntegration`, `upsertTeamSharedSkill`, `deleteTeamSharedSkill`, `upsertTeamSharedPlugin`, `deleteTeamSharedPlugin`, `getMyPermissions`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `team-perm-personal-mcp-toggle` | enables or disables member ability to add Personal MCP Servers (`team_permissions:admin`) |
| `team-perm-mcp-allowlist-add` | adds a URL pattern, domain, or identifier entry to the Personal MCP Allow List (`team_permissions:admin`) |
| `team-perm-mcp-allowlist-remove-<index>` | removes an entry from the Personal MCP Allow List (`team_permissions:admin`) |
| `team-perm-mcp-add` | adds a Team-Enabled MCP Server shared with all Org members with `per_member_auth: true` via `createTeamMcpServer` (`team_permissions:admin`) |
| `team-perm-mcp-toggle-<id>` | enables or disables a Team-Enabled MCP Server via `updateTeamMcpServer` (`team_permissions:admin`) |
| `team-perm-mcp-delete-<id>` | removes a Team-Enabled MCP Server via `deleteTeamMcpServer` (`team_permissions:admin`) |
| `team-perm-personal-integrations-toggle` | toggles the checkbox allowing or disallowing Personal Integrations for Org members (`team_permissions:admin`) |
| `team-perm-integration-add` | adds or updates a Team-Enabled Integration shared with Org members via `upsertTeamSharedIntegration` (`team_permissions:admin`) |
| `team-perm-integration-toggle-<id>` | enables or disables a Team-Enabled Integration via `upsertTeamSharedIntegration` (`team_permissions:admin`) |
| `team-perm-integration-delete-<id>` | removes a Team-Enabled Integration via `deleteTeamSharedIntegration` (`team_permissions:admin`) |
| `team-perm-personal-skills-toggle` | toggles member ability to create or import Personal Skills (`team_permissions:admin`) |
| `team-perm-skill-add` | adds a Team Skill shared with Org members via `upsertTeamSharedSkill` (`team_permissions:admin`) |
| `team-perm-skill-toggle-<id>` | enables or disables a Team Skill via `upsertTeamSharedSkill` (`team_permissions:admin`) |
| `team-perm-skill-delete-<id>` | removes a Team Skill via `deleteTeamSharedSkill` (`team_permissions:admin`) |
| `team-perm-personal-plugins-toggle` | toggles member ability to install Personal Plugins (`team_permissions:admin`) |
| `team-perm-plugin-add` | adds a Team Plugin shared with Org members via `upsertTeamSharedPlugin` (`team_permissions:admin`) |
| `team-perm-plugin-toggle-<id>` | enables or disables a Team Plugin via `upsertTeamSharedPlugin` (`team_permissions:admin`) |
| `team-perm-plugin-delete-<id>` | removes a Team Plugin via `deleteTeamSharedPlugin` (`team_permissions:admin`) |
| `team-perm-personal-byok-toggle` | toggles member ability to add Personal Models and Personal BYOK keys (`team_permissions:admin`) |
| `team-perm-cloud-inference-toggle` | toggles Cloud Inference availability for Org members synced with `team_inference_policies` (`team_permissions:admin`) |
| `team-perm-model-toggle-<model>` | toggles whether a model is included in the Team's Allowed Models list (`team_permissions:admin`) |
| `team-perm-save` | persists Team Permissions policy toggles, MCP Allow List, and Allowed Models via `putTeamPermissions` (`team_permissions:admin`) |
| `team-perm-open-portal-storage` | navigates directly to Team / Org Portal Storage (`/portal/storage`) |

## S62 Auto & Routing Profiles (Gemini Flash) (`CR-037`, updated `CR-044`)

- Route: `/admin/platform/model-routing` (aliases `/admin/jev-routing`, `/platform/model-routing`) · Clients: W · Tickets: CR-037, CR-044
- Job: Configure the Platform Gemini Flash Prompt Decisioning Engine (`gemini-3-flash-preview` on Vertex AI `global` via Cloud Bifrost, `D-107`, `D-108`: enabled toggle, classifier model, mandatory per-dip fee synced to legacy `price_list` SKU `jev-decision-dip`, classifier token metering), monitor live routing dip metrics (total dips, BYOK dips billed, Cloud dips billed, total dip revenue), and maintain Platform Default Routing Profiles (`Auto`, `Cost Savings`, `Balanced`, `Deep Reasoning`, `Fast Triage`, and custom Platform profiles) with human-readable `<EntityLabel />` names and symmetric control/pill padding. Legacy wire routes, OpenAPI operation IDs, and `data-testid`s retain `jev` identifiers for backward compatibility (`D-107`).
- Binds to: `getPlatformJevConfig`, `putPlatformJevSettings`, `listPlatformJevProfiles`, `createPlatformJevProfile`, `updatePlatformJevProfile`, `deletePlatformJevProfile`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `platform-jev-enabled-toggle` | toggles Platform Gemini Flash decisioning enabled status in the engine settings draft (disabled without `platform_jev:write`) |
| `platform-jev-classifier-select` | selects the Platform Gemini Flash decisioning classifier model (default `gemini-3-flash-preview`, `CR-046`) |
| `platform-jev-dip-fee-input` | edits the mandatory routing dip fee in micro-dollars per dip (showing equivalent USD per 1,000 dips synced to `price_list`) |
| `platform-jev-settings-save` | saves Platform routing engine settings via `putPlatformJevSettings`, syncs `price_list` `jev-decision-dip`, and displays a confirmation banner (hidden without `platform_jev:write`) |
| `platform-jev-profile-create` | opens the Create Platform Routing Profile form with display name, slug, weights, thresholds, max cost tier, and candidate models (hidden without `platform_jev:write`) |
| `platform-jev-profile-edit-<id>` | opens the Edit Platform Routing Profile form pre-filled with the selected profile's routing weights, thresholds, and candidate models (hidden without `platform_jev:write`) |
| `platform-jev-profile-toggle-<id>` | enables or disables the Platform routing profile via `updatePlatformJevProfile` (hidden without `platform_jev:write`) |
| `platform-jev-profile-delete-<id>` | deletes a non-system Platform routing profile via `deletePlatformJevProfile` (hidden for system `Auto` or without `platform_jev:write`) |
| `platform-jev-profile-submit` | validates and saves the Platform routing profile via `createPlatformJevProfile` or `updatePlatformJevProfile` |
| `platform-jev-profile-cancel` | closes the Platform routing profile form without saving |

## S63 Team Routing Profiles (Gemini Flash) (`CR-037`, updated `CR-044`)

- Route: `/portal/model-routing` · Clients: W · Tickets: CR-037, CR-044
- Job: Available to Organization accounts (`accounts.kind = "org"`). Toggle which Platform Gemini Flash routing profiles (`Auto`, `Cost Savings`, `Balanced`, `Deep Reasoning`, `Fast Triage`) are available to Org members, toggle `allow_personal_routing_profiles` governing whether Org members may create personal custom routing profiles, create/edit/delete Team-Specific Custom Routing Profiles targeting the Team's enabled Cloud Inference and Team BYOK models, and test live Gemini Flash decisioning + dip billing preview (`D-107`).
- Binds to: `getTeamJevConfig`, `putTeamJevPolicy`, `createTeamJevProfile`, `updateTeamJevProfile`, `deleteTeamJevProfile`, `decideJevModel`
- States: loading, empty, error, ready, offline

| Clickable (test id) | Result |
| --- | --- |
| `team-jev-allow-personal-toggle` | toggles `allow_personal_routing_profiles` controlling whether Org members can create and maintain personal custom routing profiles (disabled without `team_jev:admin`) |
| `team-jev-platform-toggle-<id>` | toggles whether a Platform default profile (such as `Auto` or `Cost Savings`) is enabled for Org members (disabled without `team_jev:admin`) |
| `team-jev-policy-save` | saves Team routing policy and Platform profile availability via `putTeamJevPolicy` (hidden without `team_jev:admin`) |
| `team-jev-profile-create` | opens the Create Team Routing Profile form for Org-specific custom profiles (hidden without `team_jev:admin`) |
| `team-jev-profile-edit-<id>` | opens the Edit Team Routing Profile form pre-filled with the selected Team profile (hidden without `team_jev:admin`) |
| `team-jev-profile-delete-<id>` | deletes the selected Team routing profile via `deleteTeamJevProfile` (hidden without `team_jev:admin`) |
| `team-jev-profile-submit` | validates and saves the Team routing profile via `createTeamJevProfile` or `updateTeamJevProfile` |
| `team-jev-profile-cancel` | closes the Team routing profile form without saving |

## Additive Clickables on Existing Screens (`CR-035`)

| Screen | Clickable (test id) | Result |
| --- | --- | --- |
| `S16` Org Fleet & Bot Servers | `device-open-<id>` | navigates to `S59` Bot Server & Fleet Node Details (`/devices/<id>`) showing creator/runner attribution, costs, tasks, graphs, and history |
| `S23` Org Billing & Budgets | `per-user-budget-enabled` | enables or disables the Org-wide global Per-User Budget policy (hidden/disabled without `billing:admin`) |
| `S23` Org Billing & Budgets | `per-user-budget-save` | saves the Org Per-User Soft (email alert) and Hard (stop usage) budget thresholds via `putPerUserBudget` (hidden without `billing:admin`) |
| `S24` Team / Org Plan & Limits | `plan-limits-edit-toggle` | opens inline configuration for Per-Member Limits and Aggregate Team Limits toggles & caps (hidden without `billing:admin`) |
| `S24` Team / Org Plan & Limits | `plan-limits-save` | saves Per-Member Limits and Aggregate Team Limits configuration via `updateOrgLimits` and refreshes usage charts |
| `S24` Team / Org Plan & Limits | `plan-trends-range-<days>` | switches the multi-day usage & cost trend SVG chart window (`7`, `14`, `30` days) via `getEntitlementUsageTrends` |
| `S26` Team / Org SSO | `sso-activate-<id>` | atomically activates the selected IdP and deactivates any previously active IdP for the Organization via `activateOidcProvider` (enforcing at most 1 active IdP per Org) |
| `S56` Platform Plans | `platform-plan-per-member-enabled` | enables or disables configurable Per-Member Limits on the plan in the Create/Edit Plan modal |
| `S56` Platform Plans | `platform-plan-team-limits-enabled` | enables or disables configurable Aggregate Team Limits on the plan in the Create/Edit Plan modal |

## Additive Clickables on Existing Screens (`CR-018`, `CR-037`)

| Screen | Clickable (test id) | Result |
| --- | --- | --- |
| `S05` Bot panel | `bot-handle-edit` | edits the bot handle, peer card and timezone via `putBotIdentity`; the `@address` is shown |
| `S05` Bot panel | `bot-owner-select` | changes the bot owner via `setBotOwner` (hidden without `bot:admin`) |
| `S05` Bot panel | `bot-peer-mode` | shows the inbound peer mode as text and opens `S49` peer settings |
| `S05` Bot panel | `bot-tasks-open` | lists named tasks via `listBotTasks` |
| `S05` Bot panel | `bot-selection-direct-model-pick` | picks a concrete direct model (`cloud:*`, `team_byok:*`, or `personal_byok:*`) bypassing Gemini Flash Auto Routing decisioning with zero routing dip charge |
| `S55` Personal BYOK & Bot Models | `my-jev-profile-create` | opens the Create Personal Routing Profile form when `can_manage_personal_profiles` is true (disabled with Team policy notice when disabled by Team/Org Admin) |
| `S55` Personal BYOK & Bot Models | `my-jev-profile-edit-<id>` | opens the Edit Personal Routing Profile form for a caller-owned personal profile |
| `S55` Personal BYOK & Bot Models | `my-jev-profile-delete-<id>` | deletes a caller-owned personal routing profile via `deleteMyJevProfile` |
| `S55` Personal BYOK & Bot Models | `my-jev-profile-submit` | saves a personal routing profile via `createMyJevProfile` or `updateMyJevProfile` |
| `S55` Personal BYOK & Bot Models | `my-jev-profile-cancel` | closes the personal routing profile form without saving |
| `S10` Approvals inbox | `approval-peer-request` | peer request cards (`@a wants to message @b`) open the decision buttons of `S49` |
| `S11` Routines | `routine-run-output` | opens `S51` routine output for a fire |
| Run view | `run-task-name` | names the run's task via `setRunTaskName` |

## Global Version Footer & About Surface (`CR-017`, `CAP-UI-VERSION-FOOTER`)

Present across every Web screen, Flutter Desktop/Mobile app, Browser Extension popup/options, and CLI:

| Surface | Clickable / element (test id / Key) | Result |
| --- | --- | --- |
| Web persistent small footer (every route) | `app-version-footer`, `ui-version`, `about-dialog-open`, `ui-version-update` | displays stamped `v<Major.Minor.Rel.Build.Hash>`; clicking `about-dialog-open` opens `about-dialog`; clicking `ui-version` opens `/health`; `ui-version-update` reloads when drifted |
| Web & Flutter About dialog (`S22` / shell menu / footer) | `about-dialog`, `about-version-copy`, `about-open-health` | shows 5-part stamped version, build number, commit hash, build date, OS/client platform, and fleet parity (`MATCH`/`DRIFT`); copies version string or navigates to `/health` |
| Browser Extension popup & options (`apps/extension/`) | `ext-version-footer`, `ext-about-version`, `ext-version-copy` | renders build-stamped `tooling/buildinfo.mjs` 5-part version in popup footer and options About panel |
## Extension Popup (`apps/extension`, `EXT-SHELL`)

- Entrypoint: `popup.html` · Client: Browser extension (MV3 Chrome/Edge) · Ticket: `EXT-SHELL`
- Job: Connect to local `hugod` via native messaging (`ai.hugo.native_host`) or fall back to paired HuGo Cloud via `/link` one-time code, and list the account's bots.
- Binds to: `listBots`, `startDeviceLink`, `pollDeviceLink`, `healthz`
- States: loading (`ext-state-loading`), empty (`ext-state-empty`), error (`ext-state-error`), ready (`ext-state-ready`), offline (`ext-state-offline`), unpaired (`ext-pairing-flow`)

| Clickable (test id) | Result |
| --- | --- |
| `roster-row` | selects the bot and shows active transport status (`ext-selected-bot`) |
| `ext-refresh` | re-probes native messaging / cloud fallback and reloads bots |
| `ext-pair-start` | requests origin host permission for `ext-cloud-url`, starts one-time code pairing via `startDeviceLink`, persists session in `chrome.storage.session`, and displays `ext-pair-code` |
| `ext-pair-open-link` | opens `<cloudBaseUrl>/link?code=<user_code>` in a browser tab (session survives popup close) |
| `ext-pair-poll` | signs `hugo-device-link-v1:<device_code>`, polls `pollDeviceLink`, persists device credential, wipes session key material, and lists bots |
| `ext-pair-cancel` | cancels the active pending pairing session and wipes session key material |
| `ext-grant-permission` | requests revoked host permission for the paired cloud origin and reloads bots |
| `ext-unpair` | clears the paired cloud credential (available in `ready`, `empty`, `offline`, and `error` cloud states) and returns to `ext-pairing-flow` with zero bot rows |
| `ui-version` | opens `/health` |

## Extension Side Panel Chat (`apps/extension`, `EXT-SEND`)

- Entrypoint: `sidepanel.html` · Client: Browser extension (MV3 Chrome/Edge) · Ticket: `EXT-SEND`
- Job: Chat with any bot alongside the active page, attach the active page as untrusted context (`tainted: true`), or send pages, selections, links, images, and screenshots via context menus.
- Binds to: `listBots`, `getMyPermissions` (`conversation:write`), `listConversations`, `createConversation`, `listMessages`, `sendMessage`, `cancelRun`, `createBlobUpload`
- States: loading (`ext-sidepanel-loading`), empty (`ext-sidepanel-empty`), error (`ext-sidepanel-error`), ready (`ext-sidepanel-ready`), offline (`ext-sidepanel-offline`)

| Clickable (test id) | Result |
| --- | --- |
| `conv-new` | creates a new conversation for the selected bot (`Idempotency-Key`) and clears the message list |
| `ext-use-this-page` | checks the non-overridable site blocklist (`ext-page-refused` on banking, password manager, health, or restricted scheme), attaches the active tab URL & title as untrusted context (`ext-attached-page`) |
| `ext-detach-page` | clears the attached active page context |
| `composer-send` | sends the typed message (plus optional tainted page context) with `Idempotency-Key`, disabling while pending and rendering the user bubble (`message-bubble`) |
| `run-cancel` | cancels the active bot run with `Idempotency-Key` |
| `ui-version` | renders stamped 5-part extension version from `tooling/buildinfo.mjs` |

## Extension Tab Consent (`apps/extension`, `EXT-TAB`)

- Entrypoint: `consent.html` + unlisted content script `tab-content.js` · Client: Browser extension (MV3 Chrome/Edge) · Ticket: `EXT-TAB`
- Job: Grant, inspect, and immediately revoke per-site, per-session consent for a bot to act inside the person's own tab under a visible top banner (`ext-tab-banner`).
- Binds to: `getMyPermissions` (`computer:control`), `TabConsentManager` (`chrome.storage.session`), `internal/browser/exttab` (`ports.BrowserBackend`)
- States: loading (`ext-consent-loading`), empty (`ext-consent-empty`), error (`ext-consent-error`), ready (`ext-consent-ready`), offline (`ext-consent-offline`)

| Clickable (test id) | Result |
| --- | --- |
| `ext-consent-allow` | checks non-overridable site blocklist (`ext-consent-blocked` on banking, password manager, health, or restricted scheme) and grants per-origin, per-session consent for the requested tab & bot |
| `ext-consent-deny` | declines the pending consent request and leaves zero consent rows stored |
| `ext-consent-revoke` | revokes one active tab consent immediately, removes the page banner, and blocks subsequent tab actions with `consent_required` |
| `ext-consent-revoke-all` | revokes every active tab consent in the session and removes all banners |
| `ext-tab-banner-revoke` | in-page banner button that revokes the active tab consent immediately |
| `ext-consent-retry` | reloads permissions and consent state from `error` or `offline` state |
| `ui-version` | renders stamped 5-part extension version from `tooling/buildinfo.mjs` |

## Extension Teach, OAuth & Page Rules (`apps/extension`, `EXT-EXTRAS`)

- Entrypoint: `extras.html` · Client: Browser extension (MV3 Chrome/Edge) · Ticket: `EXT-EXTRAS`
- Job: Record DOM-semantic Teach demonstrations from the person's tab using the Go `internal/teach/recorder.Event` schema, complete MCP OAuth 2.1 flows via `chrome.identity.launchWebAuthFlow`, match page rules offering skills, and create URL-watch routines via the Watch-this-page shortcut.
- Binds to: `getMyPermissions` (`teach:write`, `mcp_server:write`, `routine:write`, `conversation:write`), `startTeachSession`, `stopTeachSession`, `getTeachDraft`, `saveTeachDraft`, `startMcpOAuth`, `mcpOAuthCallback`, `createRoutine`, `createConversation`, `sendMessage`
- States: loading (`ext-extras-loading`), empty (`ext-extras-empty`), error (`ext-extras-error`), ready (`ext-extras-ready`), offline (`ext-extras-offline`)

| Clickable (test id) | Result |
| --- | --- |
| `ext-teach-start` | checks non-overridable site blocklist and starts a Teach recording session (`target_mode: extension`, `Idempotency-Key`, 10-minute cap) |
| `ext-teach-protected-toggle` | toggles Protected Input mode so sensitive keystrokes pass straight to the page without being recorded |
| `ext-teach-stop` | stops recording, uploads scrubbed events matching Go `internal/teach/recorder.Event`, and displays compiled draft metadata (`ext-teach-draft`) |
| `ext-teach-save` | saves the compiled draft as a reusable skill (`saveTeachDraft`, `Idempotency-Key`) |
| `ext-teach-run-skill` | starts a conversation turn running the saved skill by name |
| `ext-oauth-connect-<serverId>` | runs `startMcpOAuth` -> `chrome.identity.launchWebAuthFlow` -> `mcpOAuthCallback` via `hugod`/cloud without storing tokens in extension storage; closing the window leaves the server `Signed out` |
| `ext-rule-run-<ruleId>` | runs a matching page rule's offered skill explicitly (rules never auto-execute or match blocked sites) |
| `ext-watch-page` | sanitizes the current tab URL, enforces blocklist and 5m..24h bounds, and creates a `watch` routine (`source: url`, `Idempotency-Key`) |
| `ext-extras-retry` | reloads permissions and page rules from `error` or `offline` state |
| `ui-version` | renders stamped 5-part extension version from `tooling/buildinfo.mjs` |

## Shared Entity Display Names & Control Padding (`CR-032`)

Applied across Web screens (`apps/web/src/components/EntityLabel.tsx`, `apps/web/src/components/ui/`, and `apps/web/src/index.css`):

| Primitive / Surface | Clickable / element (`data-testid`) | Behavior & Spacing Contract |
| --- | --- | --- |
| `<EntityLabel />` (`apps/web/src/components/EntityLabel.tsx`) | `entity-label` (or caller-supplied `testId`), `data-entity-id="<id>"`, `data-id-pinned="true\|false"` | Renders the human-readable `displayName` by default while preserving `id` as the record key and `data-entity-id`. Hover reveals `ID: <id>` via native `title` and an accessible `role="tooltip"` badge; clicking pins the monospace ID without triggering parent row navigation; clicking again, clicking outside (`pointerdown`/`mousedown`), or pressing `Escape` reverts cleanly to `displayName`. |
| `<Button />` (`apps/web/src/components/ui/Button.tsx`) & base `<button>` | all action buttons (including `routine-pause`, `routine-run-now`, `routine-delete-*`) | Enforces symmetric horizontal padding via defined `--hugo-control-padding-x-{sm,md,lg}` tokens (`sm`: `6px 14px`, `md`: `8px 16px`, `lg`: `10px 20px`, `white-space: nowrap`) so text never crowds rounded borders. |
| `<Input />` (`apps/web/src/components/ui/Input.tsx`), `<select>`, `<textarea>` | all text inputs, search bars, and dropdowns | Enforces `box-sizing: border-box`, `min-height: 36px` (for single-line inputs/selects), and symmetric `padding-inline: 14px` (`--hugo-input-padding-x`) so characters never touch oval/rounded left borders. |
| `<StatusPill />` (`apps/web/src/components/ui/StatusPill.tsx`) & pill badges | all status pills and metadata chips | Enforces `display: inline-flex; align-items: center; gap: 6px; line-height: 1.35` and symmetric `padding: 4px 12px` (`--hugo-pill-padding-y` / `--hugo-pill-padding-x`). |
