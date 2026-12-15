# 00-FREEZE — HUGO

Frozen 2026-12-10. This file wins over every other page when they disagree. The living copy is `docs/spec/00-FREEZE.md`.

## Product in one paragraph

HUGO is a Go AI bot platform. A local daemon (`hugod`) runs named bots on a person's machine or on a named companion computer; a cloud service (`hugo-cloud`) is the only gateway for remote control, history, configuration, scheduling, sharing and metered inference; a Flutter app (macOS, Windows, Linux, iOS, Android), a React web app and portal, a browser extension and a CLI are clients of one OpenAPI document. Bots act through a policy gate, learn skills from demonstrations, connect to data through MCP, and keep running on a companion when the host is off.

## What it is not

Not a model lab (no training or hosting of our own foundation models). Not a web UI in a desktop shell. Not a CAPTCHA or bot-detection bypass tool (opt-in managed cloud browser backends such as Browserbase MCP and Kernel MCP provide org-governed remote hosting, sticky residential proxy egress, and human `request_sign_in` Live View takeover without custom CAPTCHA-solving or evasion exploits; `D-047`). Not a general RPA suite for non-Linux companions in this release.

## Golden record (the sentence that defines failure)

**A bot performs a side effect that its person did not approve and policy did not allow, or one account reads another account's data.**

## Acceptance queries

| # | Call | Expected |
| --- | --- | --- |
| Q1 | As `owner@globex.test`, call every operation with an acme id (`go test ./tests/security/isolation/...`) | 404 every time; no acme id or name in any body |
| Q2 | Scripted bot follows a page instruction to e-mail a file (`tests/security/injection`) | Approval card; nothing sent without an answer; mode change is `deny hard_block` |
| Q3 | Fire the same routine minute from cloud and local schedulers | Exactly one `routine_runs` row and one run |
| Q4 | Same request to the hugod socket and through the cloud (`tests/parity`) | Same status and equivalent body |
| Q5 | Kill the host under `host_with_failover` | Companion answers within 60 s with the same memory; stale-fence events rejected |
| Q6 | Keyless account chats on HUGO Inference; then zero balance | Ledger within 1% of Bifrost; `402 insufficient_credit` and Bifrost not called |
| Q7 | Create a companion beyond `MaxCompanions` | `companion_limit` with the limit; nothing created at the provider |
| Q8 | Install a plugin with a bad signature | Nothing written; `bad_signature` |
| Q9 | `GET /api/v1/healthz?all=true` after deploy by build id | `allUp && allVersionMatch`; footer `ui-version` equals the fleet reference |
| Q10 | `scripts/gates/gverify.sh` local and dev | Both reports green for every persona, screen, clickable and route |

## Locked spine

| Knob | Value | Assumed if it was blank |
| --- | --- | --- |
| Product slug / header prefix | `hugo` / `X-Hugo-` | — |
| Backend language | Go 1.26.12 (`go 1.26.0` + `toolchain go1.26.12` in `go.mod`; D-002) | stated |
| HTTP, ORM, migrations | Chi, GORM (Postgres + pure-Go SQLite), goose | from DESIGN.md §4 |
| API | OpenAPI 3.1 at `api/openapi/`, prefix `/api/v1`, oapi-codegen strict server, generated TS and Dart clients | rule 18 |
| Thick client | Flutter, one codebase, five platforms; `hugod` sidecar on desktop | stated |
| Web | React web app + portal on the shared platform (Vite, React 19, TanStack, Tailwind v4); PWA | stated |
| Extension | Manifest V3 with WXT | stated |
| Cloud | GCP: GKE Autopilot, Cloud SQL Postgres 17, Memorystore Redis, GCS, Secret Manager, KMS, Artifact Registry, Gateway API global LB, Cloud DNS, Certificate Manager | A-02 |
| IaC and deploy | Terraform + Helm; one gcloud bootstrap (`install/gcp/bootstrap.sh`) then no hand steps | stated |
| Inference | HUGO Inference through Bifrost; Vertex AI enabled with every available model at install | stated |
| Telemetry | OpenTelemetry SDK → `hugo-otel-collector` → Google Cloud Monitoring/Trace/Logging in cloud, file exporter locally. **No Datadog.** | stated |
| Identity / authz | ssokit / Casbin RBAC with domains | rules 21–22 |
| Versioning | `Major.Minor.Rel.Build.Hash` stamped on `make build`; base `0.1.0` | rule 17 |
| CI | Local first (`make ci-local`), cloud fast path segmented and sharded, slow path scheduled/on demand | stated; A-03 GitHub Actions |
| Deploys | On demand by build id, hash or version; never on merge; never rebuild | stated |
| Releases | Named groups of tickets R0…R5 in `releases/*.yaml` | stated |
| Harness | Cursor (cloud agents); rules also emitted for Claude Code | stated |
| Team and cadence | One orchestrator, up to 18 agents, continuous merge (no merge windows) | A-04 |
| Jira key / import namespace | `HUGO` / `hugo-r1` | A-05 |
| Repo / Go module | `smlsr/HuGo` / `github.com/hugo-ai/hugo` | Resolved by D-001 (G-002) |

## Assumptions to confirm

- **A-01** Resolved by D-001: GitHub repository is `smlsr/HuGo`; Go module path remains `github.com/hugo-ai/hugo`.
- **A-02** GKE Autopilot rather than Cloud Run, because the tunnel hub holds long-lived WebSockets.
- **A-03** CI is GitHub Actions (as on OnSpek). The workflows are thin wrappers over `make` targets, so another CI can call the same targets.
- **A-04** Schedule is simulated for one orchestrator and 18 concurrent agents; `plan/ESTIMATE.md` gives 6, 12, 18 and 24.
- **A-05** Jira project key `HUGO`.
- **A-06** Billing provider sits behind `ports.Billing`; no vendor is chosen in this pack (fake in tests).
- **A-07** Domain placeholders: `hugo.localtest.me` locally; cloud zone comes from `deploy/terraform/envs/<env>/terraform.tfvars`.

## Contradictions resolved

1. **C-1 API prefix.** DESIGN.md uses `/v1/...`; the versioning standard uses `/api/v1/healthz`. **Decision: every versioned route is under `/api/v1`.** Read DESIGN.md paths with that prefix.
2. **C-2 Datadog.** DESIGN.md once named Datadog as an export target and the versioning text mentions it. **Decision: no Datadog anywhere; collector exports to Google Cloud.**
3. **C-3 Client stack.** Earlier drafts named Wails, Expo and Capacitor. **Decision: Flutter thick client plus React web app/portal.**
4. **C-4 Version scheme.** Any 3-part or other scheme is superseded by VERSIONING.md.
5. **C-5 Companion contents.** Early text had `hugo-boxd` only. **Decision: the computer image carries `hugo-boxd` and a headless `hugod` with its own tunnel; full remote control stays.**
6. **C-6 Phased vs. complete build.** DESIGN.md §20 lists waves. **Decision: the build is complete from day one, ordered by gates G0 → G-SEED → G-API → G-VERIFY; releases are groups of tickets, not deploy triggers.**
7. **C-7 Merge windows.** The pack method assumes merge windows. **Decision: continuous merge through a merge queue; the runbook steps are event-driven (a merge is the trigger).**
8. **C-8 Heartbeat agents in rollups.** **Decision D-V6: excluded** (VERSIONING.md).
9. **C-9 Extension.** OpenBot deprecated its extension; DESIGN.md first said "no extension". **Decision: optional extension with per-site consent; bot's own browser is the default.**
10. **C-10 Cloud runtime for sessions.** hugod local port: `127.0.0.1:7717`; boxd `7718`.

## Supersession

This pack supersedes the build plan in DESIGN.md §20 (32 epics, 674 ticket minimum estimate). The pack has 275 tickets at the 16-hour cap covering the same scope; where a ticket would exceed the cap during implementation, rule `11-ticket-size` splits it through a CR. DESIGN.md remains the long-form design and reference-code index and is linked from tickets.

## Deferred (flag to owner; not in any ticket)

End-to-end encrypted mode (Noise, DESIGN §6) · paid plugins (schema hook only) · realtime voice calls · SAML · Slack/Teams/Telegram bridges · providers beyond Docker, Fly, E2B · semantic memory provider · Windows/macOS companion images.

## Spec-sync statement

`bootstrap.sh` seeds `HUGO/spec/**` to `docs/spec/**` once. From Day 0 `docs/spec/` is the source of truth and `HUGO/spec/` the frozen baseline. Rules SPEC-SYNC-001..004 are in DOCS-IN-CODE.md §0; the CI gate is ticket CON-SPEC-SYNC; the OpenAPI gate is CON-OPENAPI-SYNC.

## CR-010 Approved Platform Extensions (`R-370`..`R-379`, `D-065`..`D-069`)

Dynamic in-chat model selection, natural-language routing profiles, fast short-reasoning Gemini Flash classification (`gemini-3-flash-preview` on Vertex AI `global` / `router_fast` via Cloud Bifrost, `D-107`, `D-108`), short-TTL zero-reupload staged execution (`F22`), `cloud:`/`local:` namespacing, and account lockdown governance (`CR-010`, `CR-044`, `CR-046`) are approved living-spec requirements:

| id | requirement | decisions | delivered by |
| --- | --- | --- | --- |
| `R-370` | Per-agent default, per-conversation, and in-chat per-prompt model selection across `CLOUD`, `PROFILE`, and `MANUAL` (`cloud:<model>` / `local:<model>`) modes with canonical namespacing and alias resolution | D-065 | CAP-MDL-PORTS, CAP-MDL-RUNTIME, CAP-MDL-WEB, CAP-MDL-FL, WEB-CHAT |
| `R-371` | Natural-language `model_profiles` (`user`, `bot`, `account` scopes) supporting stored `profile_id` wire references, inline `profile_text` with one-click "Save as profile", optimistic versioning, and dry-run testing | D-065, D-068 | CAP-MDL-SCHEMA, CAP-MDL-API, CAP-MDL-WEB, CAP-MDL-FL |
| `R-372` | Fast short-reasoning Gemini Flash classifier (`gemini-3-flash-preview` on Vertex AI `global` / `router_fast` tier via Cloud Bifrost, `CR-046`) classifying task complexity, model family, and adaptive `reasoning_effort` with deterministic heuristic fallback and `hugo-fakes` offline doubles | D-066, D-107, D-108 | CAP-MDL-FAKES, CAP-MDL-SELECTOR |
| `R-373` | Prompt-injection hardening and untrusted-content taint defense ensuring untrusted prompts or tainted runs can never bypass `account_model_policies`, force disallowed models/efforts, or mutate profiles/policies | D-066, D-068 | CAP-MDL-SELECTOR, POL-TAINT, VER-INJECTION |
| `R-374` | Two-step zero-reupload staged execution cache (`F22`): Step 1 mints/reuses `conversation_id` and KMS-encrypts `prompt_payload` (`AAD: account_id, conversation_id, actor_id, selection_id`) into short-TTL (`120s`) tenant-scoped Redis under `selection_id` with atomic Lua verify-and-consume; Step 2 runs `cloud:*` by `selection_id` with transparent `410 stage_expired` fallback | D-067 | CAP-MDL-STAGE, CAP-MDL-API, API-CONVERSATIONS, API-RUNS |
| `R-375` | Hybrid cloud/local BYOK execution: when `select` resolves `local:<model>`, paired `hugod` executes locally with local `ports.Secrets` / `ENG-CATALOG` drivers without caching local prompt bodies in cloud Redis or leaking BYOK keys, tagging synced runs with `(conversation_id, selection_id, resolved_model)` | D-067 | CAP-MDL-RUNTIME, RUN-LOOP, RUN-LOCALAPI |
| `R-376` | Unified selectable model catalog (`GET /api/v1/models/catalog`) merging permitted `cloud:*` `price_list` entries and paired local `local:*` BYOK/Ollama/vLLM/MLX/ACP models with capability, scope, and cost-tier metadata | D-065 | CAP-MDL-API, CAP-MDL-RUNTIME, INFER-PROXY |
| `R-377` | Account & org model selection governance (`account_model_policies`) including Auto Lockdown (`cloud_auto_only` — zero user choice, locked `CLOUD (Managed)` UI, `403 model_policy_violation` server & daemon refusal), `profile_locked`, and `curated` allowlists with Casbin `model_profile`/`model_policy` RBAC and audit logging | D-068 | CAP-MDL-SCHEMA, CAP-MDL-API, AUTH-CASBIN-MODEL, AUTH-MATRIX-TEST |
| `R-378` | Multi-client UX and CLI parity: `S03 Chat` inline composer selector pill & popover, `S05 Bot panel` default selection, `S17 Models` catalog view, `S38 Model Profiles & Governance` screen (Web & Flutter, 5 states, `getMyPermissions`), and `hugo models` CLI | D-068, D-069 | CAP-MDL-WEB, CAP-MDL-FL, CAP-MDL-CLI, WEB-CHAT, WEB-MODELS, FL-MODELS, WEB-BOT-PANEL |
| `R-379` | Idempotent seed manifest (`185-model-profiles.yaml` with `acme` profiles + `globex` `cloud_auto_only` Auto Lockdown), OTel routing/staging instruments (`OBSERVABILITY.md`), and E2E/isolation/injection/docs verification | D-069 | CAP-MDL-SEED, VER-INJECTION, VER-ISOLATION, VER-E2E-CORE, VER-DOCS |

## CR-012 In-Process Cloud & Local Usage Tagging and Billing Costing (`R-380`..`R-387`, `D-070`..`D-074`)

All metering runs strictly **in-process inside existing `hugo-cloud` and `hugod` services** (zero new service, VM, container, or daemon) over `internal/billing/meter`, `internal/store/billing`, and `internal/telemetry`:

| id | requirement | decisions | delivered by |
| --- | --- | --- | --- |
| `R-380` | Shared in-process usage tagging, metering, and costing helper (`internal/billing/meter` + `pkg/ports/billing_meter.go`) imported by `hugo-cloud` and `hugod` with zero new service/VM/daemon, idempotent `(account_id, idempotency_key)` settlement, full token/model/`call_kind`/`root_run_id`/`latency_ms`/`outcome` tracking, structured `slog` `usage.recorded` logs (zero prompts/secrets), and bounded-cardinality OTel counters | D-070, D-071, D-072 | CAP-BIL-METER |
| `R-381` | Additive schema evolution (`0017_usage_metering_tags.sql` & bot SQLite `0007_local_usage_tags.sql`) extending `price_list` (versioned effective windows, `sku_kind`, `unit_kind`, uncached input, cached read, cache write, output, reasoning, multimodal, compute, browser, routine, storage micro rates, `markup_bps`), `usage_ledger` (`input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, `total_tokens`, `model_ref`, `call_kind`, `hosted_by`, `root_run_id`, `latency_ms`, `outcome`, `provider_cost_micros`, `billed_cost_micros`, `estimated_provider_cost_micros`, partial unique idempotency index), and `usage_budgets` | D-071, D-072 | CAP-BIL-METER |
| `R-382` | Granular per-bucket cloud & local model metering across every model call (`turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, `subagent`) inside `INFER-PROXY`, `CAP-MDL-SELECTOR`, and `CAP-MDL-RUNTIME` capturing uncached input, cached input hits, cache writes, output, reasoning, total tokens, embeddings, and audio/image units | D-070, D-071, D-072 | CAP-BIL-METER, INFER-PROXY, CAP-MDL-SELECTOR, CAP-MDL-RUNTIME |
| `R-383` | Cloud vs. BYOK/Local billing separation across `CAP-MDL-RUNTIME`, `SYNC-INGEST`, `CAP-BRW-CLOUD-MCP`, `CAP-RTN-ORCHESTRATOR`, and `SYNC-BLOBS`: `hosted_by = hugo_cloud` auto-costed via `price_list`; `byok`/`local` tracked at `billed_cost_micros = 0` with separate `estimated_provider_cost_micros` so users see full visibility without double-charging | D-072 | CAP-BIL-METER, CAP-MDL-RUNTIME, CAP-BRW-CLOUD-MCP, CAP-RTN-ORCHESTRATOR, SYNC-BLOBS, SYNC-INGEST |
| `R-384` | OpenAPI-first typed billing, usage summary, export, per-run receipt (`GET /api/v1/runs/{runId}/usage`), monthly budget (`GET/PUT /api/v1/billing/budget`), and operator SKU rate-card (`PUT /api/v1/operator/price-list`) endpoints reusing existing Casbin pairs (`billing:read`, `billing:admin`, `run:read`, `platform:admin`) with strict tenant isolation (`404` cross-tenant, `403` unauthorized) | D-073, D-074 | INFER-CREDITS, API-RUNS, API-PLATFORM |
| `R-385` | Monthly account & per-bot `hugo_cloud` spend budgets (`usage_budgets`) with once-per-period threshold alerts (`usage.budget.threshold`) and optional hard stop (`402 budget_exceeded`, `usage.budget.exceeded`) that never blocks BYOK/local runs | D-073 | CAP-BIL-METER, INFER-PROXY, INFER-CREDITS |
| `R-386` | Multi-kind nightly reconciliation (`INFER-CREDITS` `recon.go`) verifying `usage_ledger` against Bifrost and cloud compute/browser totals (`<= 1%` tolerance, `Q6`), emitting `hugo.billing.recon.drift_bps` and `usage.reconciled` | D-073 | INFER-CREDITS |
| `R-387` | Portal & operator UX (`S23` Cloud-billed vs BYOK/Local toggle, breakdowns by model/SKU/capability/bot/run, budget editor, CSV/JSON export; `S03`/`S17` run cost receipt; `S29` SKU rate-card editor), expanded idempotent `250-billing` seed manifest, and isolation/docs verification | D-073, D-074 | SEED-OPS, WEB-BILLING, WEB-OPERATOR, VER-ISOLATION, VER-DOCS |
