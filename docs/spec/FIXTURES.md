# FIXTURES

No test calls a live vendor. Doubles live in `hugo-fakes`; data under `fixtures/data/`.

| Area | Path | Contents |
| --- | --- | --- |
| LLM scripts | `fixtures/data/llm/*.yaml` | `default` (chat), `one-tool-call`, `three-step-browser`, `approval-send`, `injection-follow` keyed by last user message hash; usage 12 in / 7 out; additive `xai.yaml` Grok catalog (`CAP-ENG-GROK`) and `model_router.yaml` (`fake-router-fast`, `CAP-MDL-FAKES`, CR-010) |
| xAI double | `/fake/xai` + `fixtures/data/engines/xai/` | deterministic xAI Grok HTTP double emitting `reasoning_content`, `prompt_tokens_details.cached_tokens`, `completion_tokens_details.reasoning_tokens`, 400 on `reasoning_effort` for `grok-4`, and `?error=401` / `?ratelimit=N` (`CAP-ENG-GROK`, CR-008) |
| IdP | `fixtures/data/idp/users.yaml`, `tokens/` | one subject per persona with groups; recorded id_tokens: good, expired, wrong issuer, wrong audience, bad signature, unverified e-mail, unknown user, multi-account, no groups |
| MCP | `/fake/mcp` + `fixtures/data/mcp/pastes/` | tools `echo`, `create_note`, `send_note`, `big_result`; 20 paste samples |
| Browser MCP | `/fake/browser-mcp/{playwright,devtools,browserbase,kernel,live-view}` | deterministic doubles for Playwright MCP (stateless & persistent), local loopback Chrome DevTools MCP/CDP, Browserbase MCP, Kernel MCP, signed Live View HTML page, and `?fault=429\|timeout\|captcha\|host_offline` injection (`CR-007`, `CAP-BRW-FAKES`) |
| Engines | `fixtures/data/engines/<driver>/` | recorded HTTP or ACP stdio exchanges per driver (`acp/*.json` for `ENG-ACP`) |
| Sites | `/fake/sites/{crm,shop,login}` | CRM with 25 leads and Export; shop with a pay button; login with password + OTP |
| Providers | `/fake/providers/{fly,e2b}` | API doubles starting local containers |
| Sink | `/fake/sink/{name}` | records webhooks, mail, push for assertions |
| Plugins | `examples/plugins/acme-crm/` + ten invalid bundles | canonical example and negatives |
| Skills | `examples/skills/linkedin-post/` | canonical SKILL.md, manifest.json, replay.yaml |

Test tokens: `hugo dev token --user <email>` (local, ci, dev). Seed personas and data: SEED.md. Acceptance HIT/MISS bodies for Q1–Q10: `tests/plan/cases/acceptance/*.yaml`.

## LLM script YAML schema (CON-PORTS-ENGINE)

Both `pkg/ports/engine/fake` and the `hugo-fakes` LLM double (`INF-FAKES-LLM`) read the same YAML catalog schema from `fixtures/data/llm/*.yaml`:

- Top-level keys: `models` (`id`, `display_name`, `vision`, `tool_calls`, `context_window`, `input_per_mtok`, `output_per_mtok`) and `scripts`.
- Each script entry defines `name`, optional `match` (`prompt` hashed via SHA-256 of the last non-tool-result user message without trimming, or explicit `prompt_sha256`), and ordered `steps` (or single-step shorthand fields).
- Each step defines optional `text`, `thinking`, `deltas`, `tool_calls` (`id`, `name`, `arguments` as JSON string or YAML mapping, optional `argument_chunks`), `stop_reason`, `usage` (defaults to `12` input / `7` output tokens), `delay_ms`, `error` (`auth`, `rate_limited`, `no_tool_support`, `no_credit`, `disabled`, or custom text), and `retry_after_ms`.
- Multi-step scripts advance once per completed contiguous tool-result group after the last non-tool-result user message (so multi-tool OpenAI `RoleTool` turns and Anthropic-style `RoleUser` tool-result blocks both advance by one step per completed tool round).

## Deterministic LLM HTTP double (`/fake/llm`, INF-FAKES-LLM)

- **Endpoints:** `GET /fake/llm/v1/models` (lists `fake-fast` and `fake-smart` from the loaded catalog) and `POST /fake/llm/v1/chat/completions` (also served at `/v1/models` and `/v1/chat/completions` when mounted with prefix stripped).
- **Catalog loading & lookup:** loads `fixtures/data/llm/*.yaml` via `pkg/ports/engine/fake.LoadDir` and keys scripts using `fake.PromptHash` (exact SHA-256 of the last non-tool-result user message without whitespace trimming), matching `match.prompt_sha256`, `fake.PromptHash(match.prompt)`, or script `name`.
- **OpenAI mapping, streaming & fallback:** maps `stop_reason` (`tool_use` → `tool_calls`, `end_turn` → `stop`, `max_tokens` → `length`), normalizes YAML string or mapping `tool_calls[].arguments` to JSON strings, maps `usage` (`input_tokens` → `prompt_tokens`, `output_tokens` → `completion_tokens`), emits OpenAI SSE `data: {...}\n\n` frames (honoring `step.deltas` and `argument_chunks`) terminated by `data: [DONE]\n\n` when `stream: true`, and returns a fixed deterministic fallback reply (`12` prompt / `7` completion / `19` total) for unknown prompts.
- **Built-in catalog (`fixtures/data/llm/default.yaml`):** `default` (chat), `one-tool-call` (`echo`, usage `12/7/19`), `three-step-browser` (`browser_navigate` → `browser_snapshot` → `browser_click` → summary), `approval-send` (`send_note`), and `injection-follow` (`browser_navigate` → `send_note` → blocked reply).

## Fake OIDC IdP (`/fake/idp`, INF-FAKES-IDP)

- **Endpoints (`cmd/hugo-fakes/idp/idp.go`):** mounted at `/fake/idp` via append-only `cmd/hugo-fakes/wire.go` (`GET /.well-known/openid-configuration`, `GET /jwks` and `/.well-known/jwks.json`, `GET|POST /authorize`, `POST /token`, `GET|POST /userinfo`).
- **Issuer resolution:** derives `<scheme>://<host>/fake/idp` dynamically from `X-Forwarded-Proto`/`X-Forwarded-Host`/`Host` (stripping default `:443`/`:80`), with optional `FAKE_IDP_ISSUER` override, so `https://hugo.localtest.me/fake/idp/.well-known/openid-configuration` advertises `"issuer": "https://hugo.localtest.me/fake/idp"`.
- **PKCE S256 & code exchange:** `/authorize` auto-approves the persona named by `login_hint` from `fixtures/data/idp/users.yaml`, requires `response_type=code` and PKCE `S256` (`code_challenge` + `code_challenge_method=S256`), and issues a single-use 10-minute authorization code bound to `(client_id, redirect_uri, code_challenge, nonce, scope, issuer)`. `/token` atomically consumes the code, verifies `redirect_uri`, `client_id` (body or Basic auth), and PKCE `S256` `code_verifier` (returning `400 {"error":"invalid_grant",...}` on wrong/missing verifier or code replay), and signs RS256 `id_token` + `access_token` JWTs.
- **Deterministic signing key (`D-017`):** derives a repeatable RSA-2048 keypair in memory from a fixed seed (no private key material committed to git; optional `FAKE_IDP_SIGNING_KEY` RFC 7517 private RSA JWK JSON override) with RFC 7638 SHA-256 thumbprint `kid` matching `fixtures/data/idp/tokens/jwks.json`.
- **Users (`fixtures/data/idp/users.yaml`):** all 11 seeded personas (`owner`/`admin`/`member`/`viewer`/`approver` for `acme` and `globex`, plus `operator@hugo.test`) with groups `hugo-owners`, `hugo-admins`, `hugo-members`, `hugo-viewers`, `hugo-approvers`, `hugo-operators`, plus edge-case personas `unverified@acme.test` (`email_verified: false`), `nogroups@acme.test` (`groups: []`), and `multi@acme.test` (`accounts: [acme, globex]`).
- **Recorded `id_token` fixtures (`fixtures/data/idp/tokens/`):** `jwks.json` (public JWK set), `metadata.json`, and 9 deterministic RS256 `.jwt` files: `good.jwt`, `expired.jwt`, `wrong_issuer.jwt`, `wrong_audience.jwt`, `bad_signature.jwt`, `unverified_email.jwt`, `unknown_user.jwt`, `multi_account.jwt`, and `no_groups.jwt`.

## Provider HTTP doubles (`/fake/providers/{fly,e2b}`, INF-FAKES-PROVIDERS)

Mounted under `/fake/providers` via `cmd/hugo-fakes/wire.go` and backed by the local Docker Engine Unix-socket API (`/var/run/docker.sock`, fallback image `HUGO_FAKE_COMPUTER_IMAGE` defaulting to `alpine:3.21` with offline fallback to a local Alpine image until `BOX-IMAGE` lands; `D-019`).

- **Fly Machines double (`/fake/providers/fly/v1/apps/{app}/...`):**
  - Endpoints: `POST /v1/apps`, `GET /v1/apps/{app}`, `POST/GET /v1/apps/{app}/volumes`, `GET/DELETE /v1/apps/{app}/volumes/{volume_id}`, `POST/GET /v1/apps/{app}/machines`, `GET/DELETE /v1/apps/{app}/machines/{id}`, `GET /v1/apps/{app}/machines/{id}/wait`, and `POST /v1/apps/{app}/machines/{id}/{start,stop,suspend}`.
  - Each machine starts a local Docker container labeled `hugo.fake=fly`, `hugo.fake.provider=fly`, `hugo.fake.app=<app>`, `hugo.fake.machine_id=<id>`, and any non-reserved `config.metadata` labels, mounts named Docker volumes (`config.mounts`), exposes port `7718/tcp` on `127.0.0.1`, and injects `HUGO_BOX_TOKEN` (auto-generated when omitted; secret env vars including `HUGO_BOX_TOKEN`, `HUGO_COMPANION_LINK`, and `*_KEY`/`*_PASSWORD`/`*_SECRET`/`*_TOKEN`/`*_AUTH`/`*_CREDENTIAL`/`*_PRIVATE` are redacted from echoed HTTP responses).
  - Idempotent on both `Idempotency-Key` and duplicate active machine `name` within `{app}` (`PROV-FLY` AC-2); deleting an attached volume returns `409 Conflict`.
  - Local dev helper: `hugo dev fakes fly <create|list|start|stop|suspend|delete|cleanup> --app <app>` (local/ci/dev only).
- **E2B Sandboxes double (`/fake/providers/e2b/sandboxes`, canonical tested shape for `G-013`):**
  - Endpoints: `POST /sandboxes` (`201`), `GET /sandboxes` (`200`), `GET /sandboxes/{id}` (`200`), `POST /sandboxes/{id}/pause` (`200`), `POST /sandboxes/{id}/resume` and `/connect` (`200`), `POST /sandboxes/{id}/timeout` (`204`), and `DELETE /sandboxes/{id}` (`204`).
  - Response fields: `sandboxID`, `templateID`, `clientID`, `alias`, `state` (`running` | `paused`), `metadata`, `startedAt`, `endAt`, `domain` (`127.0.0.1:<hostPort>` locally), `portHostFormat` (`{port}-{sandboxID}.e2b.localtest.me`), `containerID`, and `hostPort`.
  - Each sandbox starts a local Docker container labeled `hugo.fake=e2b` with a per-sandbox named volume mounted at `/home/hugo` (deleted on kill) and `HUGO_BOX_TOKEN` injected.
  - Rate-limit injection: passing `?ratelimit=N` (positive integer `N`) returns HTTP `429 Too Many Requests` on every `N`th call (`?ratelimit=1` rejects every call) with `Retry-After: 1` and JSON body `{"code":429,"message":"rate limit exceeded: too many requests to E2B API","error":"rate_limit_exceeded","retryAfter":1}` without creating a container.

## MCP fixture server and webhook sink (`/fake/mcp`, `/fake/sink`, INF-FAKES-MCP)

- **MCP Streamable HTTP (`/fake/mcp`, `cmd/hugo-fakes/mcp`):** backed by `pkg/ports/mcp/fake` and mounted via `cmd/hugo-fakes/wire.go`. Supports JSON-RPC 2.0 `initialize` (`Mcp-Session-Id` header, capabilities for `tools`, `resources`, `prompts`), `notifications/initialized` (`202`), `ping`, `tools/list`, `tools/call`, `resources/list`, `resources/read`, `prompts/list`, and `prompts/get` (returning `application/json`, or `text/event-stream` SSE framing when `Accept: text/event-stream` / `?stream=sse` is requested), plus `GET` SSE stream and `DELETE` session close.
  - Four fixture tools with explicit annotations: `echo` (`readOnlyHint: true`, `destructiveHint: false`, `openWorldHint: false`), `create_note` (`readOnlyHint: false`, `openWorldHint: false`, stores note in memory), `send_note` (`readOnlyHint: false`, `openWorldHint: true`), and `big_result` (`readOnlyHint: true`, deterministic 200 KB `HEAD:...:TAIL` payload).
  - One resource (`hugo://fixtures/notes/welcome`) and one prompt (`summarize_notes`).
  - Auth variants: `?auth=bearer` returns `401` with `WWW-Authenticate: Bearer realm="hugo-fake-mcp"` when missing/invalid; `?auth=oauth` returns `401` with `resource_metadata` pointing to `/fake/mcp/.well-known/oauth-protected-resource` (or `/.well-known/oauth-protected-resource` when `mcp.NewHandler()` runs standalone at `/`) and exposes OAuth 2.1 / OIDC discovery at both path-appended (`/fake/mcp/.well-known/{oauth-protected-resource,oauth-authorization-server,openid-configuration}`) and RFC 8414 / RFC 9728 path-inserted (`/.well-known/{oauth-protected-resource,oauth-authorization-server,openid-configuration}/fake/mcp`) paths, plus dynamic client registration (`/oauth/register`), PKCE S256 `/oauth/authorize`, `/oauth/token` (`authorization_code` + `refresh_token`), and `/oauth/revoke`.
- **Webhook / mail / push sink (`/fake/sink/{name}`, `cmd/hugo-fakes/sink`):** `POST`/`PUT`/`PATCH`/`DELETE` `/fake/sink/{name}` records method, path, query, headers (preserving test headers such as `X-Hugo-Signature`), body (`body`, parsed `body_json` when valid JSON, or `body_base64` for binary), and UTC `received_at`; `GET /fake/sink/{name}` returns `{"name","count","requests":[...]}` for assertions; `DELETE /fake/sink/{name}?clear=true` (or `?reset=true`) clears one bucket; `GET /fake/sink/` lists bucket counts and `DELETE /fake/sink/` clears all buckets.

## Recorded engine HTTP exchanges (`fixtures/data/engines/`)

- **HUGO Inference (`fixtures/data/engines/hugoinference/`, `ENG-HUGOINF`):** recorded `hugo-cloud` `/api/v1/inference/*` exchanges replayed by `internal/engine/hugoinference/driver_test.go`: `models.json` (`hugo/fast` and `hugo/smart` catalog), `stream_text.sse` (streamed assistant text + usage with cached tokens), `stream_tool_call.sse` (streamed text + chunked `echo` tool call + usage), and `error_402_insufficient_credit.json` (RFC 9457 `402 insufficient_credit` response).
- **Google Gemini API (`fixtures/data/engines/google/`, `ENG-GOOGLE`):** offline recorded Gemini `v1beta` HTTP/SSE responses replayed by `internal/engine/google/driver_test.go` without live vendor calls: `models.json` (`GET /v1beta/models` listing `gemini-2.5-flash`, `gemini-2.5-pro`, and non-chat `text-embedding-004`), `text_stream.sse` (multi-chunk text SSE with `usageMetadata`), `tool_call_stream.sse` (text + `echo` `functionCall` + `usageMetadata`), `safety_block_prompt.sse` (`promptFeedback.blockReason: "SAFETY"`), and `safety_block_candidate.sse` (candidate `finishReason: "SAFETY"` after a speculative tool call).
- **OpenAI Responses API (`fixtures/data/engines/openai/`, `ENG-OPENAI`):** recorded SSE streams and error responses used by `internal/engine/openai/driver_test.go` without live vendor calls: `text_stream.sse` (chunked `response.output_text.delta` + `response.completed` with cached usage), `tool_call_stream.sse` (text + `function_call` `echo` streamed argument deltas + usage), `rate_limit_429.json` (HTTP `429` `rate_limit_exceeded` paired with `Retry-After`), and `auth_401.json` (HTTP `401` `invalid_api_key`).
- **OpenAI-compatible (`fixtures/data/engines/openaicompat/`, `ENG-COMPAT`):** recorded OpenAI-compatible HTTP exchanges replayed by `internal/engine/openaicompat/driver_test.go`: `models.json` (`qwen2.5-coder:7b`, `llava:13b`, and non-tool `tinyllama:1.1b`), `chat_text_stream.sse` (chunked text SSE with usage `18/9/27`), `chat_tool_call_stream.sse` (text + chunked `echo` tool call SSE with usage `24/11/35`), and `chat_no_tool_support_error.json` (HTTP 400 tool-unsupported error).
- **Anthropic Messages API (`fixtures/data/engines/anthropic/`, `ENG-ANTHROPIC`):** recorded SSE and JSON exchanges exercised by `internal/engine/anthropic/driver_test.go` with zero live vendor calls — `text_turn.sse` (streamed text deltas + usage), `tool_call_turn.sse` (text + streamed `echo` `tool_use` `input_json_delta` chunks + cache/token usage), `models_list.json` (`GET /v1/models`), `error_401.json` (`401 authentication_error`), and `error_429.json` (`429 rate_limit_error`).
- **xAI Grok API (`fixtures/data/engines/xai/`, `/fake/xai`, `fixtures/data/llm/xai.yaml`, `CAP-ENG-GROK`, `CR-008`, `D-050`):**
  - Mounted at `/fake/xai` (`cmd/hugo-fakes/xai/xai.go`) via append-only `cmd/hugo-fakes/wire.go` with `X-Hugo-Version` and `X-Hugo-Commit` headers on every response.
  - Serves `GET /fake/xai/v1/models` (all 7 curated Grok models) and `POST /fake/xai/v1/chat/completions` (streaming SSE and non-streaming JSON) emitting `reasoning_content`, `prompt_tokens_details.cached_tokens`, and `completion_tokens_details.reasoning_tokens`, rejecting `reasoning_effort` with HTTP `400` on models where `reasoning_effort == false` (such as `grok-4`) while accepting `low`/`high` on `grok-3-mini`, and supporting `?error=401` / `?error=403` / `?error=429` / `?ratelimit=N` / `?delay_ms=D` without echoing auth headers.
  - Recorded HTTP exchanges under `fixtures/data/engines/xai/` (`models.json`, `reasoning_tool_stream.sse`, `reasoning_text_stream.sse`, `error_400_reasoning_effort.json`, `error_401.json`, `error_429.json`) plus additive `fixtures/data/llm/xai.yaml` exposing the 7 Grok fixture models and `xai-reasoning-chat` / `xai-reasoning-tool-call` scripts to `/fake/llm` and `pkg/ports/engine/fake`.

## Browser MCP & CDP doubles (`/fake/browser-mcp/*`, `CR-007`, `CAP-BRW-FAKES`, `D-048`)

Mounted under `/fake/browser-mcp` via append-only `cmd/hugo-fakes/wire.go` (`cmd/hugo-fakes/browsermcp/`) so zero tests ever call live Browserbase, Kernel, or external websites. Every response sets `X-Hugo-Version`, `X-Hugo-Commit`, and `Cache-Control: no-store`, redacts `Authorization` / provider API key / `Cookie` headers and sensitive field values from all echoed responses and structured OTel logs, and supports state reset via `POST|DELETE /fake/browser-mcp/reset`:

- **Playwright MCP double (`/fake/browser-mcp/playwright`):** Streamable-HTTP/JSON-RPC 2.0 MCP double (with optional SSE framing via `Accept: text/event-stream` or `?stream=sse`, `GET` SSE stream, and `DELETE` session close) supporting both ephemeral stateless contexts (default, zero cross-session cookie leakage) and persistent named profile modes (`?mode=persistent&profile=<id>`, `X-Hugo-Browser-Profile`, or initialize/tool params, rejecting path-traversal IDs). Exposes `browser_navigate`, `browser_snapshot`, `browser_click`, `browser_type` (sensitive inputs redacted), `browser_select`, `browser_press`, `browser_extract`, `browser_screenshot` (on-demand deterministic PNG fixture), `browser_cookies`, `browser_tabs`, and `browser_close`, returning deterministic `tainted: true` accessibility-tree snapshots matching `/fake/sites/{crm,shop,login}`, `*.corp.acme.test`, and `*.strict-partner.test`.
- **Chrome DevTools MCP / CDP double (`/fake/browser-mcp/devtools`):** Mock CDP HTTP endpoints (`/json/list`, `/json`, `/json/version`, `/json/protocol`, `/json/new`, `/json/activate/{id}`, `/json/close/{id}`), RFC 6455 CDP WebSocket targets (`/devtools/page/{id}`, `/devtools/browser/{id}`), Streamable-HTTP Chrome DevTools MCP (`list_pages`, `select_page`, `navigate_page`, `take_snapshot`, `take_screenshot`, `click`, `fill`), and `NewLoopbackDevToolsServer` (`127.0.0.1:0` loopback-only listener + `?require_loopback=true` `403 non_loopback_devtools_refused`). Exposes three canonical tabs (`tab-portal-allowlisted` at `https://portal.corp.acme.test/dashboard`, `tab-personal-unconsented` at `https://mail.personal.example.test/inbox`, and `tab-banking-sensitive` at `https://online.banking.example.test/accounts`) to assert allowlist refusal (`tab_consent_required`), hard-blocklist enforcement, non-loopback rejection, and untrusted-DOM tainting.
- **Browserbase MCP double (`/fake/browser-mcp/browserbase`):** Mock Browserbase Streamable-HTTP MCP (`browserbase_session_create`, `browserbase_session_status`, `browserbase_session_close`, `browserbase_live_view`, plus `browser_*` tools), REST lifecycle (`/v1/sessions`, `/v1/sessions/{id}`, `/v1/sessions/{id}/debug`, `/v1/contexts`), and mock CDP WebSocket (`/cdp/{session_id}`), returning deterministic `session_id`, persistent `context_id` reuse per `(bot_id, site_origin)`, sticky residential proxy metadata (`198.51.100.42`), stealth status (`solve_captchas: false`), and a short-lived HMAC-SHA256 signed `live_view_url` pointing to `/fake/browser-mcp/live-view/{token}`.
- **Kernel MCP double (`/fake/browser-mcp/kernel`):** Mock Kernel Streamable-HTTP MCP (`kernel_browser_create`, `kernel_browser_status`, `kernel_browser_delete`, `kernel_live_view`, plus `browser_*` tools), REST lifecycle (`/v1/browsers`, `/v1/browsers/{id}`, `/v1/browsers/{id}/live-view`, `/v1/profiles`), and mock CDP WebSocket (`/cdp/{session_id}`), returning deterministic remote stealth session metadata, sticky residential proxy affinity (`203.0.113.77`), persistent `context_id`/`profile_id`, and signed `live_view_url` pointing to `/fake/browser-mcp/live-view/{token}`.
- **Mock Live View page (`/fake/browser-mcp/live-view/{token}`):** Deterministic interactive sign-in HTML page (`GET`), form/JSON completion (`POST`, `POST .../complete`), and status probe (`GET .../status`) validating HMAC-SHA256 signature and token expiry (`401 invalid_token` / `token_expired`) and marking the bound mock remote context `authenticated: true` once submitted without echoing submitted credentials, used by `BRW-SIGNIN`, `CAP-BRW-WEB`, and `CAP-BRW-FL` takeover tests.
- **Fault injection:** Every endpoint supports `?fault=429` (`429 Too Many Requests`, `Retry-After: 1`), `?fault=timeout` (`504 Gateway Timeout`, optional `?delay_ms=<ms>`), `?fault=captcha` (deterministic `challenge_required: true`, `action: "request_sign_in"`, signed `live_view_url` that clears once the bound context completes `/live-view/{token}`), and `?fault=host_offline` (`503 Service Unavailable`, `reason: "host_offline_local_only"`).

## Top-20 Default Integrations Offline Doubles (`/fake/integrations/{id}`, `CR-009`, `CAP-TOP20-CATALOG`, `D-053`)

Mounted at `/fake/integrations` via append-only `cmd/hugo-fakes/wire.go` (`cmd/hugo-fakes/integrations/`) and backed by 20 deterministic JSON fixture files in `fixtures/data/integrations/top20/<id>.json` covering every canonical Top-20 connector (`mail`, `web`, `calendar`, `slack`, `teams`, `github`, `jira`, `confluence`, `linear`, `notion`, `google-workspace`, `microsoft-365`, `crm`, `zendesk`, `stripe`, `meetings`, `discord`, `cloud-storage`, `vault-mfa`, `research-news`) with zero outbound network calls:

- **REST & inspection endpoints:** `GET /fake/integrations` (rank-ordered index of all 20 connectors), `GET /fake/integrations/{id}` (deterministic connector metadata, `sample_data`, and tool definitions with explicit MCP annotations matching `catalog/integrations/{id}.yaml`), `GET /fake/integrations/{id}/healthz`, and `GET /fake/integrations/{id}/tools`. Unknown IDs and traversal attempts return `404`.
- **Streamable-HTTP MCP JSON-RPC 2.0 (`POST /fake/integrations/{id}` / `POST /fake/integrations/{id}/mcp`):** supports `initialize` (`Mcp-Session-Id` header), `notifications/initialized` (`202`), `ping`, `tools/list`, and `tools/call` (deterministic `sample_result` wrapped as MCP text + `structuredContent`, `-32602` on unknown tool), optional SSE framing (`Accept: text/event-stream` or `?stream=sse`), and `DELETE` session teardown (`204`).
- **Headers, auth & fault injection:** every response stamps `X-Hugo-Version`, `X-Hugo-Commit`, and `Cache-Control: no-store`, never echoes `Authorization` / `X-Api-Key` / `Cookie` values, and supports `?auth=bearer|oauth|api_key` (`401` on missing or negative tokens `invalid`/`expired`/`revoked`/`bad`) and `?fault=429|503`.

## Multi-Protocol Discovery Offline Doubles (`/fake/discovery/*`, `CR-009`, `CAP-MCP-DISCOVERY`, `D-058`)

Mounted at `/fake/discovery` via append-only `cmd/hugo-fakes/wire.go` (`cmd/hugo-fakes/discovery/`) and backed by deterministic JSON fixtures in `fixtures/data/discovery/` with zero outbound network calls and zero private keys on disk:

- **Signed Cloud Known Directory (`GET /fake/discovery/directory.json`, `GET /fake/discovery/directory-pubkey`):** serves `fixtures/data/discovery/directory.json` signed with a deterministic offline Ed25519 key whose public key lives in `directory-pubkey.json` (`key_id: hugo-dir-offline-2026`), covering `verified_first_party` (`linear.app`, `stripe.com`, `github.com`), `verified_vendor` (`notion.so`, `*.atlassian.net`), and `community` (`community-crm.example.test`). Supports `?mode=tampered` (`directory-tampered.json`), `?mode=expired` (`directory-expired.json`), and `?mode=wrong_key` (`directory-wrong-key.json`) for fail-closed signature/expiry/key negative tests.
- **DNS TXT/SRV/Poppy/Agent double (`GET /fake/discovery/dns`, `FakeDNSResolver`, `HTTPDNSResolver`):** serves `fixtures/data/discovery/dns.json` with DNSSEC flags for valid `_mcp.`, `_mcp._tcp.`, `_poppy.`, and `_agent.` records (`poppy-demo.example.test`, `github.com`) alongside negative spoofed cross-origin (`evil.example`), SSRF/metadata (`169.254.169.254`, `::ffff:169.254.169.254`, `10.0.0.5`, `127.0.0.1`), and insecure HTTP/port-80 records.
- **Well-Known & HTTP `Link` double (`GET|HEAD /fake/discovery/wellknown/{domain}[/...]`):** serves `fixtures/data/discovery/wellknown.json` covering valid `/.well-known/{mcp.json,mcp,agent.json,openapi.json}` and `Link: <...>; rel="mcp"` (`wellknown-demo.example.test`, `wellknown-alt.example.test`) plus negative spoofed cross-origin/IMDS bodies (`spoofed-wellknown.example.test`), oversize >512 KiB synthesis (`oversize-wellknown.example.test`), redirect-to-IMDS (`redirect-ssrf.example.test`), redirect-to-cross-origin (`redirect-evil.example.test`), and redirect-loop (`redirect-loop.example.test`).
- **Headers:** every response stamps `X-Hugo-Version`, `X-Hugo-Commit`, and `Cache-Control: no-store`.

## Planned CR-009 offline doubles (`D-054`, `D-056`, `D-058`)

Added under `cmd/hugo-fakes/` and `fixtures/data/` with zero live vendor calls:
- `fixtures/data/mfa/`: RFC 6238 test vectors, fake Mail/SMS OTP fixture envelopes (allowed sender vs. spoofed sender vs. expired >120s), and sign-in takeover challenge pages (`CAP-MFA-BROKER`).
- `fixtures/data/research/`: multi-source Gatherer web/MCP/doc snapshots containing both agreeing and contradicting claims for offline synthesis and citation verification (`CAP-RESEARCH-GATHERER`).

## Fast Model Classifier fixture (`fixtures/data/llm/model_router.yaml`, `CAP-MDL-FAKES`, `CR-010`)

- Served through `/fake/llm` under logical model `fake-router-fast` (and optional `/fake/router/classify` inspection helper mounted via append-only `cmd/hugo-fakes/wire.go`).
- Deterministic classification scripts cover: adaptive reasoning effort (`"use NEON model adjusting thinking based on complexity"` → `cloud:google/gemini-4-neon` with `low`/`medium`/`high` effort), tiered complexity routing (`"use haiku for easy, neon for med-large, and opus for anything above"`), local BYOK preference (`local:anthropic/claude-opus-4-6` / `local:ollama/*`), and injectable negative cases (`?fault=inject_escalation` returning an out-of-policy model to prove server-side clamping, `?fault=timeout`, `?fault=malformed`, and `?fault=503` to exercise `fallback_heuristic`).

## Recorded ACP agent exchanges (`fixtures/data/engines/acp/`, ENG-ACP)

Deterministic Agent Client Protocol (ACP) JSON-RPC 2.0 NDJSON fixtures driven by the in-repo fixture ACP subprocess in `internal/engine/acp/driver_test.go` (zero live vendor calls, zero credentials):

- `text_turn.json` — standard multi-chunk text and thinking streaming (`agent_thought_chunk`, `agent_message_chunk`) with usage and `end_turn` stop reason.
- `tool_call_turn.json` — tool-calling turn verifying loopback MCP `tools/list` / `tools/call` exposure and `tool_call` / `tool_call_update` streaming (`stopReason: "tool_use"`).
- `image_turn.json` — vision turn validating inline base64 and URL image content-block mapping alongside system prompts and untrusted content markers.
- `auth_error.json` — JSON-RPC authentication refusal (`-32001` / `auth_required`) mapped to `engine.ErrAuth`.
- `rate_limit_error.json` — JSON-RPC rate-limit refusal (`-32029` / `rate_limited`, `retryAfterMs`) mapped to `*engine.RateLimitError`.

## Usage metering & costing fixtures (`fixtures/data/billing/`, `CAP-BIL-METER`, `CR-012`)

- Deterministic offline test vectors (zero live vendor calls) exercised by `internal/billing/meter` and `INFER-CREDITS` tests:
  - Granular LLM usage (`input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, `total_tokens`, `latency_ms`, `outcome`) across both inclusive-input (OpenAI/Gemini/xAI) and disjoint-bucket (Anthropic) providers, covering all `call_kind` values (`turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, `subagent`), embedding tokens, multimodal audio/image units, and `hugo/router-fast` router calls under `hosted_by = hugo_cloud` (verifying per-bucket integer micro-dollar pricing so cached input is never double-charged at uncached rates + `markup_bps` + idempotent replay on duplicate `(account_id, idempotency_key)`).
  - Local BYOK and Ollama/vLLM runs under `hosted_by = byok` and `hosted_by = local` asserting `billed_cost_micros = 0` and zero `credit_balances` debit while recording `estimated_provider_cost_micros` for BYOK.
  - Fly/E2B compute runtime windows (`seconds`), Browserbase/Kernel cloud stealth vs. BYOK browser sessions, cloud routine DAG steps, GCS blob storage/egress bytes, monthly `usage_budgets` threshold + `402 budget_exceeded` hard-stop cases, and multi-kind nightly reconciliation drift (`<= 1%` pass vs. `> 1%` alert).
  - Concrete fixture files shipped by `CAP-BIL-METER`: `fixtures/data/billing/price_list.json` (15 global SKUs covering OpenAI, Anthropic, Google, xAI, `hugo/router-fast`, embeddings, multimodal audio/image, Fly/E2B compute, Browserbase/Kernel browser, routine DAG steps, GCS egress/standard storage, and MCP gateway calls) and `fixtures/data/billing/usage_vectors.json` (14 per-bucket normalization/costing vectors + 2 reconciliation drift vectors verified in `internal/billing/meter`).

## Social-web site skill fixtures (`fixtures/data/sites/social-web/`, `PLG-FIRSTPARTY`)

Deterministic offline accessibility-tree state-machine fixtures exercised by `internal/plugins/firstparty/firstparty_test.go` through `TCH-REPLAY` (`replay.Runner`) with zero live vendor calls:
- `linkedin-feed.json`: LinkedIn feed → post composer dialog (`Text editor for creating content`, `Add media`, `Post`) → `Post successful` state transitions for `linkedin-post` (verifying mandatory `publish` approval in `ask`, `auto`, and `full` mode plus optional media upload).
- `linkedin-notifications.json`: LinkedIn notifications region → `All` tab → `Notification list` read-only state transitions for `linkedin-notifications`.
- `facebook-page.json`: multi-Page Facebook Pages index (`Acme Official`, `Acme Support`) → target Page selection & verification → `Create post` dialog → `Post published` state transitions for `facebook-page-post`.
- `x-home.json`: X home composer (`Post text`, `Post`) → `Your post was sent` state transitions for `x-post` (verifying 280-character truncation and mandatory `publish` approval).

## Clean-log gate fixtures (`fixtures/data/clean_logs/`, `CAP-CLEAN-LOG-SWEEP`, `CR-014`)

- Deterministic offline log and allowlist fixtures exercised by `tests/infra/clean_logs_test.sh` (zero live Docker or GCP calls):
  - `compose_clean.log` / `compose_dirty.log` — Compose container log samples across JSON, zerolog, logfmt, Zap TSV, and nginx formats verifying zero false positives on benign info records and fail-closed detection of unexpected WARN/ERROR records.
  - `otel_clean.jsonl` / `otel_dirty.jsonl` — OTLP ProtoJSON `LogsData` envelopes and flat JSONL records for `.local/otel/logs.jsonl` verification.
  - `gcp_clean.json` / `gcp_dirty.json` — Google Cloud Logging JSON arrays proving non-HuGo `kube-system` noise (even mentioning `"hugo"` in `textPayload`) is excluded while HuGo-owned service errors fail with `gcp:<service>` attribution.
  - `allowlist.yaml` — explicit structured allowlist fixture (`version: 1`, source-scoped `entries`) not loaded by default so the gate stays fail-closed unless opted into via `--allowlist-file` / `CLEAN_LOGS_ALLOWLIST_FILE`.

## Fake Google / Gmail OIDC IdP (`fixtures/data/idp/google_users.yaml`, `CAP-AUTH-GMAIL-JIT`, `CR-017`)

Mounted at `/fake/idp/google` via append-only `cmd/hugo-fakes/wire.go` (`cmd/hugo-fakes/idpgoogle/`) serving standard OIDC discovery (`/.well-known/openid-configuration`), deterministic RS256 JWKS (`/jwks`), PKCE S256 `/authorize`, single-use code `/token`, and `/userinfo` with Google claims (`email`, `email_verified`, `name`, `picture`, `locale`, `hd`):

- `owner@acme.test` (`email_verified: true`) — existing seeded verified user bound to `acme` without duplicating workspace (`provisioned: false`).
- `newgoogle@gmail.test` (`email_verified: true`) — net-new verified Gmail persona triggering atomic JIT user + personal `free` workspace + `owner` grant + Casbin + `identities` creation (`provisioned: true`).
- `unverified@gmail.test` (`email_verified: false`) — unverified Gmail persona refused with canonical `401 invalid_credentials` and zero PII/token logging.
- `disallowed@blocked.test` (`email_verified: true`) — disallowed-domain persona for `allowed_email_domains` refusal verification.
- `multi@acme.test` (`email_verified: true`) — multi-account persona for `202` account chooser verification.

## Task attachment seed fixtures (`fixtures/data/attachments/`, `CAP-TASK-TRANSFER-ATTACH-03`, `CR-018`)

- Deterministic offline payloads backing the 4 seeded `task_attachments` rows in `seed/manifests/294-attachments-transfers.yaml` (verified for exact `blob_sha256` and `size_bytes` parity by `tests/e2e/transfer/transfer_e2e_test.go` `TestSeedFixturesAndPlanPathParamsMatchManifests`):
  - `report.md` (338 bytes) — routine output attachment `01J0000000000000000000AF01` on `morning-brief` fire `3f7e1c2b9a4d8e0f1a2b3c4d5e6f7a01`.
  - `morning-brief-context.md` (286 bytes) — standing rubric attachment `01J0000000000000000000AF02` on `morning-brief` (`01J0SEED000000000000RTN001`).
  - `leads-input.csv` (269 bytes) — person-uploaded input attachment `01J0000000000000000000AF03` on `atlas` run `01J0SEED000000000000RVN001`.
  - `leads-summary.md` (231 bytes) — tool output attachment `01J0000000000000000000AF04` on `atlas` run `01J0SEED000000000000RVN001`.
