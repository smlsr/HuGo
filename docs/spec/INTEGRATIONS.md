# INTEGRATIONS

| System | Port | Implementation | Fallback | Test double |
| --- | --- | --- | --- | --- |
| Bifrost (LLM gateway) | `InferenceUpstream` | `internal/cloud/inference/upstream` | 502 `upstream_unavailable`, reservation released | local Bifrost + fake LLM |
| Vertex AI | via Bifrost provider `vertex` | Terraform + `scripts/cloud/vertex_models.sh` | models marked `needs_terms` or `unavailable` are left out of the catalog | fake LLM locally |
| HUGO Inference (via `hugo-cloud`) | `Driver` | `internal/engine/hugoinference` | `402 insufficient_credit` → `engine.ErrNoCredit` (no retry; run posts top-up card) | recorded HTTP (`fixtures/data/engines/hugoinference/`) |
| Anthropic, OpenAI, Gemini APIs (own keys) | `Driver` | `internal/engine/*` (`internal/engine/google` via `google.golang.org/genai`), `internal/engine/registry` | engine shown `unavailable` with reason (`no_key`, `auth_failed`, `fetch_failed`) | recorded HTTP (`fixtures/data/engines/google/`) |
| OpenAI-compatible (Ollama, vLLM, OpenRouter) | `Driver` | `internal/engine/openaicompat` | — | fake LLM |
| xAI (Grok API, own key & Bifrost `xai` route) | `Driver` / `InferenceUpstream` | `internal/engine/xai` (direct `https://api.x.ai/v1`), Bifrost `providers.xai` (`INFER-BIFROST`) | engine shown `unavailable` with reason `no_key` when `XAI_API_KEY` missing; 502 `upstream_unavailable` via Bifrost | `/fake/xai`, `fixtures/data/engines/xai/`, `fixtures/data/llm/xai.yaml` |
| Agent CLIs (ACP) | `Driver` | `internal/engine/acp`, per-provider flag off by default | hidden when off | fixture ACP agent |
| Fly Machines, E2B, Docker | `Provider` | `internal/computer/*` | `ErrProviderUnavailable`, `ErrRateLimited` | hugo-fakes providers |
| Playwright MCP (stateless & local persistent profile) | `BrowserBackend` | `internal/browser/playwright` (local `hugod` or companion `hugo-boxd`; `CR-007`, `D-045`) | fallback to next configured backend in `backend_order` or `box-chromedp` | `/fake/browser-mcp/playwright` |
| Chrome DevTools MCP (local opt-in CDP attach) | `BrowserBackend` | `internal/browser/devtools` (paired local `hugod` loopback/pipe only; `CR-007`, `D-047`) | refuse non-loopback or unconsented tabs (`tab_consent_required`); queue if host offline | `/fake/browser-mcp/devtools` |
| Browserbase MCP (managed cloud stealth browser) | `BrowserBackend` | `internal/browser/cloudmcp` (via `MCP-GATEWAY` or direct HTTPS; `CR-007`, `D-045..D-047`) | failover to next configured Tier-3 backend (e.g. `kernel-mcp`), else surface `provider_unavailable` | `/fake/browser-mcp/browserbase` |
| Kernel MCP (managed cloud stealth browser) | `BrowserBackend` | `internal/browser/cloudmcp` (via `MCP-GATEWAY` or direct HTTPS; `CR-007`, `D-045..D-047`) | failover to next configured Tier-3 backend (e.g. `browserbase-mcp`), else surface `provider_unavailable` | `/fake/browser-mcp/kernel` |
| Custom remote Browser MCP / CDP endpoint | `BrowserBackend` | `internal/browser/cloudmcp` (org-configured HTTPS Streamable-HTTP/CDP escape hatch; `CR-007`) | SSRF-guarded; fails cleanly to next configured backend | `/fake/browser-mcp/playwright` |
| MCP servers | `MCPSession` | stdio, streamable HTTP, SSE, cloud gateway | one reconnect card | `/fake/mcp` |
| Connector catalogs (Composio and similar) | MCP server entry | optional plugin | not on the critical path | not used in tests |
| OIDC IdPs | ssokit | `internal/auth/*` | 503 `upstream_unavailable` | fake IdP |
| GCS, Secret Manager, KMS, Cloud SQL, Memorystore | `Blobs`, `Secrets`, repos, `Bus` | adapters | — | fake-gcs, env, local keys, compose services |
| APNs, FCM, web push | `Push` | `internal/cloud/push` | token deleted on unregistered | recorder at `/fake/sink/push` |
| Mail (outbound, inbound) | `Mail`, `InboundMailVerifier` | provider adapter | — | mailpit, recorder |
| Billing provider | `Billing` | provider adapter (A-06) | — | recorder |
| GitHub (skill import) | HTTP | `internal/skills/importer` | — | recorded HTTP |
| Google Cloud Monitoring/Trace/Logging | OTel collector exporters | collector config | services keep serving when the collector is down | file exporter |

## Bifrost upstream adapter (`INFER-BIFROST`)

`internal/cloud/inference/upstream` implements `ports.InferenceUpstream` (`BifrostClient`) and per-account virtual key lifecycle management (`VirtualKeyManager`) against Bifrost (`maximhq/bifrost:v2.9.0`).

- **Inference forwarding (`BifrostClient.Do`)**: forwards validated `/v1/*` inference paths to `inference.bifrost_url`, attaches the account's virtual key in `inference.vk_header` (`x-bf-vk` by default), strips inbound `Authorization`, `Cookie`, and spoofed virtual-key headers, preserves `Traceparent`/`Tracestate`/`X-Hugo-Run`, and streams SSE responses directly without buffering. Non-streaming JSON responses are peeked for `id` and `usage` token counts without consuming the body returned to callers.
- **Supported providers (including CR-008 xAI Grok)**: routes `<provider>/<model>` targets across `openai`, `anthropic`, `google`, `vertex`, and `xai` (e.g. `xai/grok-4`, `xai/grok-3-mini`), translating `AllowedModels` into per-provider `provider_configs` entries. (Compose/Terraform Bifrost config templates wire the `xai` provider block once `CAP-ENG-GROK` lands `/fake/xai`.)
- **Governance API**: calls `/api/governance/virtual-keys` (`POST`, `GET`, `PUT /{id}`, `DELETE /{id}`) with HTTP Basic Auth (`admin:<BIFROST_ADMIN_KEY>` resolved via `ports.Secrets`, `env:BIFROST_ADMIN_KEY`). Budgets use Bifrost v2.9.0's plural `budgets` array (`[{"max_limit": <USD>, "reset_duration": "1M"}]`); `409 Conflict` on deterministic key creation is resolved idempotently by looking up the existing active key.
- **Per-account virtual keys & encryption at rest (`VirtualKeyManager`)**: provisions keys on account creation (`Provision`), lazily mints on first call (`EnsureKey` with per-account mutex synchronization), syncs budget updates (`SyncBudget`), and rotates keys (`Rotate` writes the new encrypted key before revoking the old key). Plaintext keys are encrypted with `EnvelopeAADCipher` (random per-record 256-bit AES-GCM DEK wrapped by a `KeyWrapper` backed by `env:KMS_KEY_DATA`, with `account_id` bound as AAD) and persisted in `virtual_keys` via `internal/store/billing`. Virtual keys, admin keys, and KMS keys are never logged.
- **Failure handling**: transport errors and upstream `502`/`503`/`504` responses return `ports.ErrUpstreamUnavailable` (mapped by `internal/httpx` to HTTP `502` `application/problem+json` with code `upstream_unavailable`). `VirtualKeyManager.DoWithReservation` reserves via `ports.BalanceLedger` before forwarding and releases the reservation (using `context.WithoutCancel`) whenever key minting or upstream forwarding fails.

