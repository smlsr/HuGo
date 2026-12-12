# INTEGRATIONS

| System | Port | Implementation | Fallback | Test double |
| --- | --- | --- | --- | --- |
| Bifrost (LLM gateway) | `InferenceUpstream` | `internal/cloud/inference/upstream` | 502 `upstream_unavailable`, reservation released | local Bifrost + fake LLM |
| Vertex AI | via Bifrost provider `vertex` | Terraform + `scripts/cloud/vertex_models.sh` | models marked `needs_terms` or `unavailable` are left out of the catalog | fake LLM locally |
| HUGO Inference (via `hugo-cloud`) | `Driver` | `internal/engine/hugoinference` | `402 insufficient_credit` → `engine.ErrNoCredit` (no retry; run posts top-up card) | recorded HTTP (`fixtures/data/engines/hugoinference/`) |
| Anthropic, OpenAI, Gemini APIs (own keys) | `Driver` | `internal/engine/*`, `internal/engine/registry` | engine shown `unavailable` with reason (`no_key`, `auth_failed`, `fetch_failed`) | recorded HTTP |
| OpenAI-compatible (Ollama, vLLM, OpenRouter) | `Driver` | `internal/engine/openaicompat` | — | fake LLM |
| xAI (Grok API, own key & Bifrost `xai` route) | `Driver` / `InferenceUpstream` | `internal/engine/xai` (direct `https://api.x.ai/v1`), Bifrost `providers.xai` (`INFER-BIFROST`) | engine shown `unavailable` with reason `no_key` when `XAI_API_KEY` missing; 502 `upstream_unavailable` via Bifrost | `/fake/xai`, `fixtures/data/engines/xai/`, `fixtures/data/llm/xai.yaml` |
| Agent CLIs (ACP) | `Driver` | `internal/engine/acp`, per-provider flag off by default | hidden when off | fixture ACP agent |
| Fly Machines, E2B, Docker | `Provider` | `internal/computer/*` | `ErrProviderUnavailable`, `ErrRateLimited` | hugo-fakes providers |
| MCP servers | `MCPSession` | stdio, streamable HTTP, SSE, cloud gateway | one reconnect card | `/fake/mcp` |
| Connector catalogs (Composio and similar) | MCP server entry | optional plugin | not on the critical path | not used in tests |
| OIDC IdPs | ssokit | `internal/auth/*` | 503 `upstream_unavailable` | fake IdP |
| GCS, Secret Manager, KMS, Cloud SQL, Memorystore | `Blobs`, `Secrets`, repos, `Bus` | adapters | — | fake-gcs, env, local keys, compose services |
| APNs, FCM, web push | `Push` | `internal/cloud/push` | token deleted on unregistered | recorder at `/fake/sink/push` |
| Mail (outbound, inbound) | `Mail`, `InboundMailVerifier` | provider adapter | — | mailpit, recorder |
| Billing provider | `Billing` | provider adapter (A-06) | — | recorder |
| GitHub (skill import) | HTTP | `internal/skills/importer` | — | recorded HTTP |
| Google Cloud Monitoring/Trace/Logging | OTel collector exporters | collector config | services keep serving when the collector is down | file exporter |
