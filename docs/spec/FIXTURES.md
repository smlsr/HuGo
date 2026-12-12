# FIXTURES

No test calls a live vendor. Doubles live in `hugo-fakes`; data under `fixtures/data/`.

| Area | Path | Contents |
| --- | --- | --- |
| LLM scripts | `fixtures/data/llm/*.yaml` | `default` (chat), `one-tool-call`, `three-step-browser`, `approval-send`, `injection-follow` keyed by last user message hash; usage 12 in / 7 out; additive `xai.yaml` Grok catalog (`CAP-ENG-GROK`) |
| xAI double | `/fake/xai` + `fixtures/data/engines/xai/` | deterministic xAI Grok HTTP double emitting `reasoning_content`, `prompt_tokens_details.cached_tokens`, `completion_tokens_details.reasoning_tokens`, 400 on `reasoning_effort` for `grok-4`, and `?error=401` / `?ratelimit=N` (`CAP-ENG-GROK`, CR-008) |
| IdP | `fixtures/data/idp/users.yaml`, `tokens/` | one subject per persona with groups; recorded id_tokens: good, expired, wrong issuer, wrong audience, bad signature, unverified e-mail, unknown user, multi-account, no groups |
| MCP | `/fake/mcp` + `fixtures/data/mcp/pastes/` | tools `echo`, `create_note`, `send_note`, `big_result`; 20 paste samples |
| Browser MCP | `/fake/browser-mcp/{playwright,devtools,browserbase,kernel,live-view}` | deterministic doubles for Playwright MCP (stateless & persistent), local loopback Chrome DevTools MCP/CDP, Browserbase MCP, Kernel MCP, signed Live View HTML page, and `?fault=429\|timeout\|captcha\|host_offline` injection (`CR-007`, `CAP-BRW-FAKES`) |
| Engines | `fixtures/data/engines/<driver>/` | recorded HTTP exchanges per driver |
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

## Browser MCP & CDP doubles (`/fake/browser-mcp/*`, `CR-007`, `CAP-BRW-FAKES`, `D-048`)

Mounted under `/fake/browser-mcp` via append-only `cmd/hugo-fakes/wire.go` so zero tests ever call live Browserbase, Kernel, or external websites:

- **Playwright MCP double (`/fake/browser-mcp/playwright`):** Streamable-HTTP/JSON-RPC MCP double supporting both ephemeral stateless contexts and persistent named profile directories, returning deterministic accessibility-tree snapshots (matching `/fake/sites/{crm,shop,login}`), stable element refs, sensitive-field fixtures, and an on-demand PNG screenshot fixture.
- **Chrome DevTools MCP / CDP double (`/fake/browser-mcp/devtools`):** Loopback-bound mock CDP `/json/list` + WebSocket target server exposing three tabs (an allowlisted portal tab, an unconsented personal tab, and a sensitive banking tab) to assert allowlist refusal (`tab_consent_required`), hard-blocklist enforcement, non-loopback rejection, and untrusted-DOM tainting.
- **Browserbase MCP double (`/fake/browser-mcp/browserbase`):** Mock Browserbase MCP + session lifecycle API returning deterministic `session_id`, persistent `context_id`, sticky residential proxy region metadata, stealth profile status, and a short-lived signed `live_view_url` pointing to `/fake/browser-mcp/live-view/{token}`.
- **Kernel MCP double (`/fake/browser-mcp/kernel`):** Mock Kernel MCP API returning deterministic remote stealth session metadata, proxy affinity, persistent profile ID, and signed `live_view_url` pointing to `/fake/browser-mcp/live-view/{token}`.
- **Mock Live View page (`/fake/browser-mcp/live-view/{token}`):** Deterministic interactive sign-in HTML page validating token expiry and marking the mock remote context authenticated once the user submits, used by `BRW-SIGNIN`, `CAP-BRW-WEB`, and `CAP-BRW-FL` takeover tests.
- **Fault injection:** Every endpoint supports `?fault=429|timeout|captcha|host_offline` to test automatic `browserbase-mcp` → `kernel-mcp` failover, `request_sign_in` handoff, and `local_only` offline-laptop queuing.

## Planned CR-009 offline doubles (`D-053`, `D-054`, `D-056`, `D-058`)

Added under `cmd/hugo-fakes/` and `fixtures/data/` with zero live vendor calls:
- `cmd/hugo-fakes/integrations/` (`/fake/integrations/{id}`): deterministic offline stub endpoints for all 20 baked-in default integrations (`mail`, `web`, `calendar`, `slack`, `teams`, `github`, `jira`, `confluence`, `linear`, `notion`, `google-workspace`, `microsoft-365`, `crm`, `zendesk`, `stripe`, `meetings`, `discord`, `cloud-storage`, `vault-mfa`, `research-news`) + sample payloads in `fixtures/data/integrations/top20/*.json` (`CAP-TOP20-CATALOG`).
- `cmd/hugo-fakes/discovery/` (`/fake/discovery/directory.json`, `/fake/discovery/dns`, `/fake/discovery/wellknown/{domain}`): signed Cloud Known Directory feed, deterministic DNS `TXT`/`SRV` records (`_mcp.*`, `_poppy.*`, `_agent.*`), and `/.well-known/{mcp.json,agent.json,openapi.json}` + `Link: rel="mcp"` responses including SSRF/origin-mismatch negative test cases (`fixtures/data/discovery/*.json`, `CAP-MCP-DISCOVERY`).
- `fixtures/data/mfa/`: RFC 6238 test vectors, fake Mail/SMS OTP fixture envelopes (allowed sender vs. spoofed sender vs. expired >120s), and sign-in takeover challenge pages (`CAP-MFA-BROKER`).
- `fixtures/data/research/`: multi-source Gatherer web/MCP/doc snapshots containing both agreeing and contradicting claims for offline synthesis and citation verification (`CAP-RESEARCH-GATHERER`).
