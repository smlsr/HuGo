# INTEGRATIONS

| System | Port | Implementation | Fallback | Test double |
| --- | --- | --- | --- | --- |
| Bifrost (LLM gateway) | `InferenceUpstream` | `internal/cloud/inference/upstream` | 502 `upstream_unavailable`, reservation released | local Bifrost + fake LLM |
| Vertex AI | via Bifrost provider `vertex` | Terraform + `scripts/cloud/vertex_models.sh` | models marked `needs_terms` or `unavailable` are left out of the catalog | fake LLM locally |
| HUGO Inference (via `hugo-cloud`) | `Driver` | `internal/engine/hugoinference` | `402 insufficient_credit` → `engine.ErrNoCredit` (no retry; run posts top-up card) | recorded HTTP (`fixtures/data/engines/hugoinference/`) |
| Anthropic API (own key) | `Driver` | `internal/engine/anthropic` (`anthropic-sdk-go`, key via `ports.Secrets`), `internal/engine/registry` | engine shown `unavailable` with reason (`no_key`, `auth_failed`, `fetch_failed`; `engine.ErrAuth` / `engine.RateLimitError`) | recorded HTTP (`fixtures/data/engines/anthropic/`) |
| OpenAI, Gemini APIs (own keys) | `Driver` | `internal/engine/*` (`internal/engine/google` via `google.golang.org/genai`), `internal/engine/registry` | engine shown `unavailable` with reason (`no_key`, `auth_failed`, `fetch_failed`) | recorded HTTP (`fixtures/data/engines/google/`) |
| OpenAI-compatible (Ollama, vLLM, OpenRouter) | `Driver` | `internal/engine/openaicompat` | — | fake LLM |
| xAI (Grok API, own key & Bifrost `xai` route) | `Driver` / `InferenceUpstream` | `internal/engine/xai` (direct `https://api.x.ai/v1`), Bifrost `providers.xai` (`INFER-BIFROST`) | engine shown `unavailable` with reason `no_key` when `XAI_API_KEY` missing; 502 `upstream_unavailable` via Bifrost | `/fake/xai`, `fixtures/data/engines/xai/`, `fixtures/data/llm/xai.yaml` |
| Agent CLIs (ACP) | `Driver` (`KindSubscription`) | `internal/engine/acp`, gated by per-provider `engine.acp.<provider>.enabled` (`ENGINE_ACP_<PROVIDER>_ENABLED`, off by default), loopback bearer-authenticated MCP tool bridge, Linux `bwrap` isolation | hidden from picker and returns `engine.ErrDisabled` when off | recorded ACP stdio exchanges in `fixtures/data/engines/acp/*.json` |
| Fly Machines, E2B, Docker | `Provider` | `internal/computer/*` | `ErrProviderUnavailable`, `ErrRateLimited` | hugo-fakes providers |
| Playwright MCP (stateless & local persistent profile) | `BrowserBackend` | `internal/browser/playwright` (local `hugod` or companion `hugo-boxd`; `CR-007`, `D-045`) | fallback to next configured backend in `backend_order` or `box-chromedp` | `/fake/browser-mcp/playwright` |
| Chrome DevTools MCP (local opt-in CDP attach) | `BrowserBackend` | `internal/browser/devtools` (paired local `hugod` loopback/pipe only; `CR-007`, `D-047`) | refuse non-loopback or unconsented tabs (`tab_consent_required`); queue if host offline | `/fake/browser-mcp/devtools` |
| Browserbase MCP (managed cloud stealth browser) | `BrowserBackend` | `internal/browser/cloudmcp` (via `MCP-GATEWAY` or direct HTTPS; `CR-007`, `D-045..D-047`) | failover to next configured Tier-3 backend (e.g. `kernel-mcp`), else surface `provider_unavailable` | `/fake/browser-mcp/browserbase` |
| Kernel MCP (managed cloud stealth browser) | `BrowserBackend` | `internal/browser/cloudmcp` (via `MCP-GATEWAY` or direct HTTPS; `CR-007`, `D-045..D-047`) | failover to next configured Tier-3 backend (e.g. `browserbase-mcp`), else surface `provider_unavailable` | `/fake/browser-mcp/kernel` |
| Custom remote Browser MCP / CDP endpoint | `BrowserBackend` | `internal/browser/cloudmcp` (org-configured HTTPS Streamable-HTTP/CDP escape hatch; `CR-007`) | SSRF-guarded; fails cleanly to next configured backend | `/fake/browser-mcp/playwright` |
| MCP servers | `MCPSession` | `internal/mcp/registry` (stdio, streamable HTTP, SSE, cloud gateway; `MCP-REGISTRY`) | one reconnect card; policy-denied domains route to `browser_mcp` | `/fake/mcp`, `pkg/ports/mcp/fake` |
| Connector catalogs (Top-20 built-ins + Composio and similar) | `IntegrationCatalog` / MCP server entry | `internal/mcp/registry` built-in Top-20 templates (`CR-009`) + optional plugin | `force_browser` / `denied_connectors[]` fall back to Browser MCP | `pkg/ports/mcp/fake` |
| OIDC IdPs | ssokit | `internal/auth/*` | 503 `upstream_unavailable` | fake IdP |
| GCS, Secret Manager, KMS, Cloud SQL, Memorystore | `Blobs`, `Secrets`, repos, `Bus` | adapters | — | fake-gcs, env, local keys, compose services |
| APNs, FCM, web push | `Push` | `internal/cloud/push` | token deleted on unregistered | recorder at `/fake/sink/push` |
| Mail (outbound, inbound) | `Mail`, `InboundMailVerifier` | provider adapter | — | mailpit, recorder |
| Billing provider | `Billing` | provider adapter (A-06) | — | recorder |
| GitHub (skill import) | HTTP | `internal/skills/importer` | — | recorded HTTP |
| Google Cloud Monitoring/Trace/Logging | OTel collector exporters | collector config | services keep serving when the collector is down | file exporter |
| Fast Model Classifier ("JEV" / `hugo/router-fast` via Bifrost) | `ModelSelector` (over `InferenceUpstream`) | `internal/inference/selector` (`CAP-MDL-SELECTOR`, `CR-010`) | deterministic `fallback_heuristic` to permitted profile/org fallback model (never bypasses policy) | `/fake/llm` (`fake-router-fast`, `fixtures/data/llm/model_router.yaml`) |
| Short-TTL Encrypted Prompt Staging Cache (Redis + KMS) | `StagedPromptStore` | `internal/inference/stage` (`CAP-MDL-STAGE`, `CR-010`) | `410 stage_expired` triggers one transparent client payload retry; local `local:*` choices skip prompt staging | in-memory `pkg/ports/modelselect/fake` + local Compose Redis |
| Hybrid Cloud / Local BYOK Selection Orchestrator | `ModelSelector` + `ENG-CATALOG` `Driver` | `internal/engine/selection` (`CAP-MDL-RUNTIME`, `CR-010`) | manual `local:*` runs locally when synced policy allows; fails closed (`403`) under `cloud_auto_only` | `pkg/ports/modelselect/fake` + `pkg/ports/engine/fake` |

## Bifrost upstream adapter (`INFER-BIFROST`)

`internal/cloud/inference/upstream` implements `ports.InferenceUpstream` (`BifrostClient`) and per-account virtual key lifecycle management (`VirtualKeyManager`) against Bifrost (`maximhq/bifrost:v2.9.0`).

- **Inference forwarding (`BifrostClient.Do`)**: forwards validated `/v1/*` inference paths to `inference.bifrost_url`, attaches the account's virtual key in `inference.vk_header` (`x-bf-vk` by default), strips inbound `Authorization`, `Cookie`, and spoofed virtual-key headers, preserves `Traceparent`/`Tracestate`/`X-Hugo-Run`, and streams SSE responses directly without buffering. Non-streaming JSON responses are peeked for `id` and `usage` token counts without consuming the body returned to callers.
- **Supported providers (including CR-008 xAI Grok)**: routes `<provider>/<model>` targets across `openai`, `anthropic`, `google`, `vertex`, and `xai` (e.g. `xai/grok-4`, `xai/grok-3-mini`), translating `AllowedModels` into per-provider `provider_configs` entries. (Compose/Terraform Bifrost config templates wire the `xai` provider block once `CAP-ENG-GROK` lands `/fake/xai`.)
- **Governance API**: calls `/api/governance/virtual-keys` (`POST`, `GET`, `PUT /{id}`, `DELETE /{id}`) with HTTP Basic Auth (`admin:<BIFROST_ADMIN_KEY>` resolved via `ports.Secrets`, `env:BIFROST_ADMIN_KEY`). Budgets use Bifrost v2.9.0's plural `budgets` array (`[{"max_limit": <USD>, "reset_duration": "1M"}]`); `409 Conflict` on deterministic key creation is resolved idempotently by looking up the existing active key.
- **Per-account virtual keys & encryption at rest (`VirtualKeyManager`)**: provisions keys on account creation (`Provision`), lazily mints on first call (`EnsureKey` with per-account mutex synchronization), syncs budget updates (`SyncBudget`), and rotates keys (`Rotate` writes the new encrypted key before revoking the old key). Plaintext keys are encrypted with `EnvelopeAADCipher` (random per-record 256-bit AES-GCM DEK wrapped by a `KeyWrapper` backed by `env:KMS_KEY_DATA`, with `account_id` bound as AAD) and persisted in `virtual_keys` via `internal/store/billing`. Virtual keys, admin keys, and KMS keys are never logged.
- **Failure handling**: transport errors and upstream `502`/`503`/`504` responses return `ports.ErrUpstreamUnavailable` (mapped by `internal/httpx` to HTTP `502` `application/problem+json` with code `upstream_unavailable`). `VirtualKeyManager.DoWithReservation` reserves via `ports.BalanceLedger` before forwarding and releases the reservation (using `context.WithoutCancel`) whenever key minting or upstream forwarding fails.

## HuGo Top 20 Baked-In Default Integrations (`CR-009`, `D-053`)

Shipped as declarative connector manifests under `catalog/integrations/` (`CAP-TOP20-CATALOG`), pre-seeded via `155-top20-integrations.yaml`, surfaced on `S37` (`/integrations`) with 1-click setup cards, and backed by deterministic offline doubles under `cmd/hugo-fakes/integrations/` (`/fake/integrations/{id}`):

| # | Connector ID | Scope / Providers | Default Auth | Transport / Adapter | Offline Test Double |
| --- | --- | --- | --- | --- | --- |
| 1 | `mail` | Gmail, Microsoft 365 Mail, IMAP/SMTP | OAuth 2.1 / App creds | MCP + `ports.Mail` | Mailpit + `/fake/integrations/mail` |
| 2 | `web` | Web Search + Multi-Backend Browser (`CR-007`) | Built-in / API key | MCP + `CR-007` Browser | `/fake/integrations/web` |
| 3 | `calendar` | Google Calendar, Outlook Calendar, CalDAV | OAuth 2.1 | MCP (cloud/gateway) | `/fake/integrations/calendar` |
| 4 | `slack` | Slack Workspace (channels, threads, DMs) | OAuth 2.1 | MCP (gateway) | `/fake/integrations/slack` |
| 5 | `teams` | Microsoft Teams (chats, channels, meetings) | OAuth 2.1 (Graph) | MCP (gateway) | `/fake/integrations/teams` |
| 6 | `github` | GitHub (repos, PRs, issues, Actions) | OAuth 2.1 / PAT | MCP (gateway/host) | `/fake/integrations/github` |
| 7 | `jira` | Atlassian Jira Cloud (issues, sprints, JQL) | OAuth 2.1 | MCP (gateway) | `/fake/integrations/jira` |
| 8 | `confluence` | Atlassian Confluence (pages, spaces, CQL) | OAuth 2.1 | MCP (gateway) | `/fake/integrations/confluence` |
| 9 | `linear` | Linear (issues, projects, cycles) | OAuth 2.1 / API key | MCP (gateway) | `/fake/integrations/linear` |
| 10 | `notion` | Notion (pages, databases, search) | OAuth 2.1 | MCP (gateway) | `/fake/integrations/notion` |
| 11 | `google-workspace` | Google Drive, Docs, Sheets, Slides | OAuth 2.1 | MCP (gateway) | `/fake/integrations/google-workspace` |
| 12 | `microsoft-365` | OneDrive, SharePoint, Excel, Word | OAuth 2.1 (Graph) | MCP (gateway) | `/fake/integrations/microsoft-365` |
| 13 | `crm` | HubSpot, Salesforce (contacts, deals, notes) | OAuth 2.1 | MCP (gateway) | `/fake/integrations/crm` |
| 14 | `zendesk` | Zendesk Support (tickets, macros, orgs) | OAuth 2.1 / Token | MCP (gateway) | `/fake/integrations/zendesk` |
| 15 | `stripe` | Stripe (customers, invoices, subscriptions — read-first, pay always asks) | Restricted API key | MCP (gateway) | `/fake/integrations/stripe` |
| 16 | `meetings` | Zoom, Google Meet (recordings, transcripts, joins) | OAuth 2.1 | MCP (gateway) | `/fake/integrations/meetings` |
| 17 | `discord` | Discord (servers, channels, webhooks) | Bot token / OAuth | MCP (gateway) | `/fake/integrations/discord` |
| 18 | `cloud-storage` | GCS, S3, Dropbox (artifacts, Gatherer bundles) | OAuth 2.1 / Workload Identity | `ports.Blobs` + MCP | `fake-gcs` + `/fake/integrations/cloud-storage` |
| 19 | `vault-mfa` | HuGo Encrypted Vault + TOTP + 1Password/Bitwarden bridge | Local Vault KMS | `CAP-VAULT-CORE` + `CAP-MFA-BROKER` | `/fake/integrations/vault-mfa` |
| 20 | `research-news` | Academic/News/RSS/SEC/ArXiv feeds for Gatherer | Built-in / API key | MCP + HTTP read-only | `/fake/integrations/research-news` |

## Multi-Protocol Digital Integration & MCP Discovery Engine (`CR-009`, `D-058`)

`CAP-MCP-DISCOVERY` implements a pluggable `ports.IntegrationDetector` registry invoked when a bot or user references or visits `<domain>`, supporting **Digital-First when authorized** and **Explicit Deny / Force-Browser (`CR-007`) override**:

| Detector | Protocol / Lookup Mechanism | Security & Origin-Binding Invariants | Offline Test Double |
| --- | --- | --- | --- |
| Cloud Known Directory | Signed feed from `hugo-cloud` (`known_connector_directory`, verified with `HUGO_DIRECTORY_VERIFY_PUBKEY` Ed25519 key) | Curated trust tiers (`verified_first_party`, `verified_vendor`, `community`); signed catalog checksum; cached locally with TTL | `/fake/discovery/directory.json` |
| DNS-Based Discovery | `TXT` & `SRV` lookups via `ports.DNSResolver`: `_mcp.<domain>`, `_mcp._tcp.<domain>`, `_poppy.<domain>`, `_agent.<domain>` | Strict HTTPS-only endpoints; SSRF private/link-local/metadata IP block; origin-binding (`endpointHost == domain` or same eTLD+1 unless signed by Cloud Directory); DNSSEC status recorded; untrusted metadata cannot auto-install | `/fake/discovery/dns` + `FakeDNSResolver` |
| Well-Known & HTTP Link | `GET https://<domain>/.well-known/{mcp.json,mcp,agent.json,openapi.json}` + `Link: <...>; rel="mcp"` response headers | Strict TLS + SSRF guard + response size/timeout cap (512 KB / 5 s); treated as untrusted tainted metadata (`POL-TAINT`) | `/fake/discovery/wellknown/{domain}` |

- **Routing Policy (`integration_domain_policies`):** per-org, per-bot, and per-domain modes:
  - `digital_preferred`: use an already-approved digital/MCP connector instead of launching a browser; if none connected and a candidate is discovered, prompt once via Discovery Consent card.
  - `ask_on_discover`: surface the consent card (**Use Digital MCP** / **Deny & Always Use Browser** / **Use Browser Once**) before connecting any discovered endpoint.
  - `force_browser` (or connector listed in `denied_connectors[]`): **hard-blocks** digital/MCP routing for that domain/connector and forces execution through the `CR-007` Browser MCP stack (essential when a vendor's MCP/API is incomplete, paywalled, broken, rate-limited, or untrusted).
  - `digital_only`: allows only approved digital/MCP connectors and denies browser automation on the domain.
- **Zero Silent Auto-Install:** newly discovered DNS / Poppy / `.well-known` endpoints are never auto-installed or auto-authorized; every connection passes `policy.Decide` + audit row (`F2`) after explicit user or org-admin approval.

## OpenAI-compatible engine driver (`internal/engine/openaicompat`, `ENG-COMPAT`)

- **Port & kind:** implements `ports.Driver` (`KindCompat`) for Ollama, vLLM, LM Studio, OpenRouter, and any OpenAI Chat Completions endpoint.
- **Base URL & optional auth:** normalizes any base URL (with or without trailing `/v1`) to `<base>/v1/models` and `<base>/v1/chat/completions`; accepts an optional bearer key directly or via `ports.Secrets` (`APIKeyRef`), omitting `Authorization` when unset, and forwards optional static headers (for example OpenRouter `HTTP-Referer`/`X-Title`).
- **Model discovery & pre-stream tool check:** `Models(ctx)` reads `GET /v1/models` (supporting OpenAI, Ollama, vLLM, and OpenRouter context-length, pricing, `capabilities`, and `supported_parameters` fields) and caches per-model capabilities. When `TurnRequest.Tools` is non-empty and either the driver's `Capabilities.ToolCalls` is `false`, the cached model advertises `ToolCalls: false`, or the endpoint rejects tools with HTTP `400`/`422`/`501` before streaming, `Stream` closes `out` and returns `engine.ErrNoToolSupport`.
- **Streaming, mapping & error hygiene:** sends `stream: true` with `stream_options.include_usage: true`, maps system blocks, text, inline base64/URL images, assistant tool calls, `RoleTool`/Anthropic-style tool results, `reasoning_content` thinking deltas, and token usage (including cached prompt tokens); maps `401`/`403` → `engine.ErrAuth`, `429` → `*engine.RateLimitError` (`Retry-After`), and `402` → `engine.ErrNoCredit`; scrubs secrets from error strings and emits `eng.eng_compat` structured logs via `slog` without logging keys, tokens, or message content.

## MCP server registry and session manager (`MCP-REGISTRY`)

`internal/mcp/registry` owns declarative MCP server configuration, live `ports.MCPSession` lifecycle management, per-bot grant visibility, collision-free tool namespacing, built-in Browser MCP presets, Top-20 connector catalog templates, integration-router policy enforcement, and remote command appliers.

- **Server config & secret hygiene (`config.go`)**: `ServerConfig` declares `transport` (`stdio | streamable-http | sse`), `runs_on` (`host | computer | cloud | gateway`), `scope` (`account | bot:<id>`), `source`, per-tool `tools` policies (`allow | ask | block`), and secret-ref-only `env` / sensitive `headers` (`keychain:`, `gsm:`, `env:` via `ports.ParseSecretRef`). Plaintext credentials, `${VAR}` placeholders, and embedded URL userinfo are rejected; `LogValue()` redacts env/header maps and URL query parameters. `ToStoreModel` / `FromStoreModel` persist non-secret server definitions to `mcp_servers` via `internal/store/mcp-skills`.
- **Session lifecycle, grant visibility & tool namespacing (`manager.go`)**: `Manager` maintains at most one live `ports.MCPSession` per enabled server (per tenant), reusing the active session when connection-affecting fields are unchanged and cleanly closing + restarting when config changes or closing on disable/delete. Servers are visible to a bot only within the same account and when enabled and granted (`scope: bot:<id>` restricts exclusively to that bot; `scope: account` fails closed by default unless explicitly granted via `GrantSource` / `BotGrantRepoAdapter` on `bot_grants` where `kind='mcp'` or opted out via `WithRequireExplicitGrants(false)`). Tools register into `internal/agent/loop.ToolRegistry` via `RegisterForBot` under `<server>__<tool>` names tagged `ToolClassMCP` and `Untrusted: true`, with duplicate-name rejection and atomic rollback on error. Health probes transition `degraded` → `unhealthy` after 3 consecutive failures and report `hugo.mcp.server.health` (`placement`, `state` — zero entity IDs) alongside `mcp.mcp_registry` structured logs.
- **Built-in Browser MCP presets & Top-20 connector catalog (`catalog.go`)**:
  - Registers all 4 built-in Browser MCP catalog presets (`playwright-mcp` `tier1_stateless` / `stdio` / `computer`; `chrome-devtools-mcp` `tier2_local_portal` / `stdio` / `host`; `browserbase-mcp` and `kernel-mcp` `tier3_cloud_stealth` / `streamable-http` / `gateway`) with non-secret capability descriptors and required secret metadata.
  - Registers the 20 canonical CR-009 connector templates (`mail`, `web`, `calendar`, `slack`, `teams`, `github`, `jira`, `confluence`, `linear`, `notion`, `google-workspace`, `microsoft-365`, `crm`, `zendesk`, `stripe`, `meetings`, `discord`, `cloud-storage`, `vault-mfa`, `research-news`) behind the `IntegrationCatalog` hook with ask-by-default policies on payment/send/destructive tools.
  - Evaluates `IntegrationRouter` (`DomainPolicyRouter`) inside `Manager.Connect` across both explicit `Domain` and the parsed `URL` hostname before dialing any digital MCP transport; domains configured with `force_browser` or connectors listed in `denied_connectors[]` fail fast with `*PolicyDeniedError` (wrapping `ErrIntegrationDenied`, `fallback_route: "browser_mcp"`) without opening a digital session. Browser MCP preset exemption applies strictly to verified `builtin:<preset>` sources matching the preset endpoint.
- **Remote command appliers (`appliers.go`)**: `RegisterAppliers` registers `mcp.server.create`, `mcp.server.update`, `mcp.server.delete`, and `mcp.server.enable` onto `ports.Appliers` with tenant enforcement, optimistic `base_version` conflict rejection (`config_conflict`), `Idempotency-Key` replay/conflict handling, and live session reconciliation.

## MCP stdio transport (`MCP-STDIO`)

`internal/mcp/stdio` implements the Model Context Protocol JSON-RPC 2.0 stdio client transport for both host placement (`runs_on: host`) and companion computer placement (`runs_on: computer`), registering onto `internal/mcp/registry.Manager` via `NewDialer` for `registry.TransportStdio`.

- **Host placement (`stdio.go`)**: `CommandTransport.Connect` resolves secret-ref environment variables (`SecretEnv` via `ports.Secrets`) alongside pre-resolved `Env`, isolates the child environment behind a minimal host env allowlist (never inheriting ambient `hugod` secret env vars), optionally wraps the child in Linux `bubblewrap` (`--die-with-parent`, `--new-session`, `--unshare-pid`, `--ro-bind / /`, `--dev /dev`, `--proc /proc`, `--tmpfs /tmp`, masking `~/.hugo`, `~/.hugo/hugo.db`, and credential directories; `SandboxAuto` falls back gracefully when unavailable, `SandboxRequire` fails closed with `ErrSandboxUnavailable`), and runs the MCP `initialize` + `notifications/initialized` handshake over newline-delimited JSON-RPC 2.0 frames.
- **Computer placement (`inbox.go`)**: `BoxTransport.Connect` and `BoxSession` run `runs_on: computer` stdio servers inside a companion computer through `ports.Box.Exec` (defaulting `Cwd` to `ports.BoxHomeDir`), bridging JSON-RPC frames over `ExecRequest.Stdin` and demultiplexing streamed `ports.ExecChunk` stdout and stderr frames across arbitrary chunk boundaries.
- **Failure, restart & secret hygiene**: immediate startup exit or handshake failure returns `*UnreachableError` wrapping `ErrUnreachable` with the scrubbed last stderr line, exit code, and strictly one launch attempt (no retry storm). Post-connect restarts obey `RestartPolicy` (`RestartOnFailure` / `RestartNever` / `RestartAlways`) with bounded exponential backoff, a sliding-window `MaxRestarts` budget, and a fast-crash-loop circuit breaker (`MinUptime`). Structured logs emit `mcp.mcp_stdio` via `slog`; `LogValue()` and `secretScrubber` redact resolved secret literals (raw, URL-encoded, and base64) and standard HUGO secret patterns from stderr, errors, and logs.

