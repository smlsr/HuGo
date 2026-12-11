# CURSOR PLAN — dependency levels

Agent rules: one ticket = one agent = one branch = one PR. Start with `Implement <ID>`. Never start a ticket whose blockers are not merged to main (`python3 HUGO/tools/next.py --merged … --running …`). Everything inside a level can run in parallel. Merge continuously through the merge queue.

Day 0: create the repo, unzip `HUGO.zip` at the root, run `bash HUGO/bootstrap.sh`, commit, import `HUGO/JIRA_IMPORT.json`, open the Cursor project and confirm a cloud agent's context shows the rules, then tell the orchestrator: *read `HUGO/plan/ORCHESTRATE.md` and run it*.

## Level 1 (1 tickets in parallel)

- **INF-REPO** (M) Monorepo skeleton: Go module, workspaces, Makefile spine — blockers: none

## Level 2 (10 tickets in parallel)

- **CON-CODEGEN** (L) Code generation from OpenAPI: Go server, TypeScript and Dart clients — blockers: INF-REPO
- **CON-PORTS-COMPUTER** (L) Computer provider port, box RPC types and fake computer — blockers: INF-REPO
- **CON-PORTS-CORE** (L) Core ports with in-memory fakes: store, secrets, blob, bus, clock — blockers: INF-REPO
- **CON-PORTS-ENGINE** (M) Engine driver port, fake engine and conformance suite — blockers: INF-REPO
- **CON-PORTS-MCP** (M) MCP session port and fake MCP session — blockers: INF-REPO
- **CON-PORTS-MISC** (M) Ports for push, mail, billing, IdP directory and inference upstream — blockers: INF-REPO
- **INF-CI-LOCAL** (L) Local CI: make ci-local runs the affected segments first — blockers: INF-REPO
- **INF-COMPOSE-CORE** (L) Local stack core: Postgres, Redis, object store, mail, ingress — blockers: INF-REPO
- **INF-GCP-BOOTSTRAP** (M) One gcloud bootstrap: installer service account and state bucket — blockers: INF-REPO
- **INF-VERSION** (M) VERSION file and the buildinfo script pair — blockers: INF-REPO

## Level 3 (8 tickets in parallel)

- **CON-EVENTS** (M) Event types generated from the AsyncAPI document — blockers: CON-CODEGEN
- **CON-SPEC-SYNC** (M) spec-sync gate: code changes must change the living spec — blockers: INF-CI-LOCAL
- **INF-BUILDINFO-GO** (M) Go buildinfo package and the /healthz handler — blockers: INF-VERSION
- **INF-CI-CLOUD** (L) Cloud CI fast path: segmented, sharded required checks — blockers: INF-CI-LOCAL, INF-VERSION
- **INF-FLUTTER-WORKSPACE** (M) Flutter app skeleton stamped with the 5-part version — blockers: INF-VERSION
- **INF-SECRETS** (M) Secrets bootstrap by script, local and cloud — blockers: INF-REPO, CON-PORTS-CORE
- **INF-TF-FOUNDATION** (L) Terraform foundation: APIs, network, registry, KMS — blockers: INF-GCP-BOOTSTRAP
- **INF-WEB-WORKSPACE** (M) Web workspace with the Vite version define block — blockers: INF-VERSION

## Level 4 (10 tickets in parallel)

- **CON-HTTPX** (M) HTTP conventions: problem+json, request id, idempotency, pagination — blockers: CON-PORTS-CORE, INF-BUILDINFO-GO
- **INF-CI-SLOW** (M) Slow path: scheduled and on-demand full suites, never on merge — blockers: INF-CI-CLOUD
- **INF-FAKES-LLM** (M) hugo-fakes: deterministic OpenAI-compatible LLM double — blockers: INF-BUILDINFO-GO, INF-COMPOSE-CORE
- **INF-HEALTHSHIM** (M) hugo-healthshim sidecar for third-party images — blockers: INF-BUILDINFO-GO
- **INF-MAKE-BUILD** (M) make build stamps every binary and writes dist/build.json — blockers: INF-BUILDINFO-GO
- **INF-MIGRATE** (M) Migration runner for Postgres and the bot SQLite store — blockers: INF-COMPOSE-CORE, INF-BUILDINFO-GO
- **INF-TELEMETRY-GO** (M) Go telemetry package: meter, tracer, logger over OTLP — blockers: INF-BUILDINFO-GO
- **INF-TF-DATA** (L) Terraform data plane: Cloud SQL, Redis, buckets, secrets — blockers: INF-TF-FOUNDATION, INF-SECRETS
- **INF-TF-GKE** (M) Terraform GKE Autopilot cluster and workload identities — blockers: INF-TF-FOUNDATION
- **INF-TOKENS** (M) Test token minting for local and CI — blockers: INF-BUILDINFO-GO

## Level 5 (12 tickets in parallel)

- **CON-OPENAPI-SYNC** (L) openapi-sync gate: lint, route diff, codegen, breaking changes — blockers: CON-CODEGEN, CON-HTTPX
- **CON-SEED-FW** (L) Seed framework: manifests to idempotent make seed — blockers: CON-PORTS-CORE, INF-MIGRATE
- **INF-CLOUD-SKELETON** (L) hugo-cloud skeleton: four roles, planned router, compose service — blockers: CON-CODEGEN, CON-HTTPX, INF-TELEMETRY-GO, INF-MIGRATE, INF-SECRETS
- **INF-COMPOSE-BIFROST** (M) Local Bifrost wired to the fake LLM, wrapped by the shim — blockers: INF-COMPOSE-CORE, INF-HEALTHSHIM, INF-FAKES-LLM
- **INF-COMPOSE-OTEL** (M) Local OTel collector with the file exporter verify reads — blockers: INF-COMPOSE-CORE, INF-HEALTHSHIM
- **INF-FAKES-IDP** (M) hugo-fakes: fake OIDC IdP with recorded tokens — blockers: INF-FAKES-LLM
- **INF-FAKES-MCP** (M) hugo-fakes: MCP fixture server and webhook sink — blockers: INF-FAKES-LLM
- **INF-FAKES-PROVIDERS** (L) hugo-fakes: Fly and E2B API doubles backed by local Docker — blockers: INF-FAKES-LLM
- **INF-HUGOD-SKELETON** (L) hugod skeleton: local API on socket and loopback, bot store — blockers: CON-CODEGEN, CON-HTTPX, INF-TELEMETRY-GO, INF-MIGRATE
- **INF-IMAGES** (L) Images on demand: build once, push by digest, release.json — blockers: INF-MAKE-BUILD, INF-TF-FOUNDATION
- **INF-READY** (M) Readiness contract: scripts/ready.sh writes ready.json — blockers: INF-COMPOSE-CORE, INF-MIGRATE, INF-SECRETS, INF-TOKENS
- **INF-TF-EDGE** (L) Terraform edge: Gateway, load balancer, DNS, TLS — blockers: INF-TF-GKE

## Level 6 (6 tickets in parallel)

- **CON-VERIFY-HARNESS** (L) Verification harness: Playwright, API contract runner, report — blockers: INF-COMPOSE-CORE, INF-FAKES-IDP
- **INF-FLEET** (L) Fleet prober and GET /api/v1/healthz?all=true — blockers: INF-CLOUD-SKELETON, INF-COMPOSE-BIFROST, INF-COMPOSE-OTEL, INF-WEB-WORKSPACE
- **INF-HELM** (L) Helm chart for every HUGO deployment — blockers: INF-IMAGES
- **INF-RELEASE** (M) Releases are groups of tickets: manifests, cut and notes — blockers: INF-IMAGES
- **INF-TF-OTEL** (M) Cloud OTel collector exporting to Google Cloud — blockers: INF-TF-GKE, INF-COMPOSE-OTEL
- **INF-TF-VERTEX** (L) Enable Vertex AI and every available model for Bifrost — blockers: INF-TF-GKE, INF-COMPOSE-BIFROST

## Level 7 (2 tickets in parallel)

- **CON-TESTPLAN** (M) Test plan folder wired to one command per test facet — blockers: CON-VERIFY-HARNESS
- **INF-DEPLOY** (L) Deploy on demand by build id, hash or version — blockers: INF-HELM, INF-TF-EDGE, INF-TF-DATA, INF-TF-VERTEX, INF-TF-OTEL

## Level 8 (1 tickets in parallel)

- **G0-GATE** (M) Gate G0 Infra: local and cloud up, every route reachable — blockers: INF-READY, INF-DEPLOY, INF-RELEASE, INF-CI-CLOUD, INF-CI-SLOW, INF-TELEMETRY-GO, INF-WEB-WORKSPACE, INF-FLUTTER-WORKSPACE …

## Level 9 (24 tickets in parallel)

- **BOX-IMAGE** (L) Computer image: Debian, Xvfb, Chromium, hugo-boxd, headless hugod — blockers: INF-IMAGES, CON-PORTS-COMPUTER, G0-GATE
- **DB-APPROVALS** (M) Store: approvals, policy rules, audit hash chain — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **DB-BILLING** (M) Store: price list, virtual keys, balances, usage ledger, invoices — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **DB-BOTS** (XL) Store: bots, channels, conversations, messages, runs, memory — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **DB-COMPUTERS** (M) Store: computers, sign-in requests, plans, entitlement overrides — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **DB-CORE** (L) Store: accounts, users, grants, sessions, API keys, SSO tables — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **DB-DEVICES** (L) Store: devices, links, event log, commands, leases, blobs — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **DB-MCP-SKILLS** (L) Store: MCP servers, skills, teach recordings, plugins, registry — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **DB-ROUTINES** (M) Store: routines, triggers, runs with unique fire ids — blockers: CON-PORTS-CORE, INF-MIGRATE, G0-GATE
- **ENG-ACP** (L) Engine driver: Agent CLIs over ACP, behind a per-provider flag — blockers: CON-PORTS-ENGINE, G0-GATE
- **ENG-ANTHROPIC** (M) Engine driver: Anthropic API — blockers: CON-PORTS-ENGINE, G0-GATE
- **ENG-CATALOG** (M) Engine registry, model roles and capability checks — blockers: CON-PORTS-ENGINE, G0-GATE
- **ENG-COMPAT** (M) Engine driver: OpenAI-compatible endpoints (Ollama, vLLM, OpenRouter) — blockers: CON-PORTS-ENGINE, G0-GATE
- **ENG-GOOGLE** (M) Engine driver: Google Gemini API — blockers: CON-PORTS-ENGINE, G0-GATE
- **ENG-HUGOINF** (M) Engine driver: HUGO Inference via hugo-cloud — blockers: CON-PORTS-ENGINE, G0-GATE
- **ENG-OPENAI** (M) Engine driver: OpenAI API — blockers: CON-PORTS-ENGINE, G0-GATE
- **OBS-DASH** (M) Instrument catalog check and cloud dashboards — blockers: INF-TELEMETRY-GO, INF-TF-OTEL, G0-GATE
- **POL-CEL** (M) CEL rule compile and evaluation, fail closed — blockers: CON-PORTS-CORE, G0-GATE
- **POL-KINDS** (M) Action kinds and classification — blockers: CON-PORTS-MCP, G0-GATE
- **RUN-CLI** (L) hugo CLI: login, link, bots, chat, runs — blockers: CON-CODEGEN, INF-TOKENS, G0-GATE
- **RUN-CONTEXT** (L) Context assembly and compaction — blockers: CON-PORTS-ENGINE, CON-PORTS-CORE, G0-GATE
- **RUN-EVENTS** (M) Bot event log: append, sequence and local fan-out — blockers: CON-EVENTS, CON-PORTS-CORE, G0-GATE
- **UIF-FL-DATA** (XL) Flutter data layer: generated client, repositories, offline cache, realtime — blockers: CON-CODEGEN, INF-FLUTTER-WORKSPACE, CON-EVENTS, G0-GATE
- **UIF-TOKENS** (M) Design tokens: one JSON source to Dart and CSS — blockers: INF-WEB-WORKSPACE, INF-FLUTTER-WORKSPACE, G0-GATE

## Level 10 (14 tickets in parallel)

- **AUTH-CASBIN-MODEL** (M) Casbin model, policy.csv, migration and casbin_rule seed — blockers: DB-CORE, G0-GATE
- **AUTH-SSOKIT-DEP** (M) Add ssokit, directory skeleton and login telemetry spans — blockers: DB-CORE, INF-FAKES-IDP, G0-GATE
- **BOX-TRANSPORT** (M) hugo-boxd transport: WebSocket, yamux, token and key pinning — blockers: BOX-IMAGE, G0-GATE
- **HA-LEASE** (L) Bot leases with fencing in the cloud — blockers: DB-DEVICES, CON-PORTS-CORE, G0-GATE
- **INFER-BIFROST** (L) Bifrost upstream adapter and per-account virtual keys — blockers: CON-PORTS-MISC, DB-BILLING, INF-COMPOSE-BIFROST, G0-GATE
- **MCP-SERVE** (M) hugo mcp serve: HUGO as an MCP server — blockers: RUN-CLI, G0-GATE
- **POL-ENGINE** (L) Policy engine: the five-step decision order — blockers: POL-KINDS, POL-CEL, CON-PORTS-ENGINE, G0-GATE
- **PROV-LIFECYCLE** (L) Computer lifecycle: lazy start, idle sleep, leases, cleanup sweep — blockers: CON-PORTS-COMPUTER, DB-COMPUTERS, G0-GATE
- **RTN-FIRE** (M) Routine model, fire ids and the claim — blockers: DB-ROUTINES, G0-GATE
- **RUN-LOOP** (XL) The run loop with tool dispatch through the policy gate — blockers: RUN-EVENTS, RUN-CONTEXT, ENG-CATALOG, CON-PORTS-ENGINE, G0-GATE
- **RUN-SERVICE** (M) Install hugod as a login service on macOS, Linux, Windows — blockers: RUN-CLI, G0-GATE
- **UIF-FL-UI** (XL) Flutter design system: core components and motion — blockers: UIF-TOKENS, G0-GATE
- **UIF-SIDECAR** (L) Desktop sidecar supervisor for hugod — blockers: UIF-FL-DATA, INF-HUGOD-SKELETON, G0-GATE
- **UIF-WEB-UI** (L) Web components from the shared platform and tokens — blockers: UIF-TOKENS, CON-CODEGEN, G0-GATE

## Level 11 (26 tickets in parallel)

- **AUTH-DIRECTORY** (L) link.Directory over HUGO tables with ScopePolicy — blockers: AUTH-SSOKIT-DEP, G0-GATE
- **AUTH-ENFORCER** (L) Casbin enforcer, middleware, watcher and /me/permissions — blockers: AUTH-CASBIN-MODEL, INF-CLOUD-SKELETON, G0-GATE
- **AUTH-MATRIX-TEST** (M) Generated policy matrix test for every role and cell — blockers: AUTH-CASBIN-MODEL, G0-GATE
- **AUTH-PROVIDER-STORE** (M) provider.Store and the shared SSO StateStore — blockers: AUTH-SSOKIT-DEP, G0-GATE
- **AUTH-XAUTHZ-LINT** (M) x-authz lint and generated operation-to-policy table — blockers: CON-OPENAPI-SYNC, AUTH-CASBIN-MODEL, G0-GATE
- **BOX-CHROME** (L) hugo-boxd service: Chrome per bot profile over CDP — blockers: BOX-TRANSPORT, G0-GATE
- **BOX-EXEC** (M) hugo-boxd service: Exec — blockers: BOX-TRANSPORT, G0-GATE
- **BOX-FILES** (M) hugo-boxd service: Files — blockers: BOX-TRANSPORT, G0-GATE
- **BOX-PTY** (M) hugo-boxd service: Interactive terminal — blockers: BOX-TRANSPORT, G0-GATE
- **BOX-SCREEN** (L) hugo-boxd service: Screen stream and input — blockers: BOX-TRANSPORT, G0-GATE
- **MCP-REGISTRY** (L) MCP server registry and session manager — blockers: CON-PORTS-MCP, DB-MCP-SKILLS, RUN-LOOP, G0-GATE
- **POL-AUDIT** (M) Audit recorder on every decision and action — blockers: POL-ENGINE, DB-APPROVALS, G0-GATE
- **POL-AUTOREVIEW** (M) Auto mode: approval model review — blockers: POL-ENGINE, CON-PORTS-ENGINE, G0-GATE
- **POL-TAINT** (M) Untrusted-content taint tracking — blockers: POL-ENGINE, G0-GATE
- **PROV-DOCKER** (M) Computer provider: local Docker — blockers: CON-PORTS-COMPUTER, BOX-TRANSPORT, INF-FAKES-PROVIDERS, G0-GATE
- **PROV-E2B** (L) Computer provider: E2B sandboxes — blockers: CON-PORTS-COMPUTER, BOX-TRANSPORT, INF-FAKES-PROVIDERS, G0-GATE
- **PROV-FLY** (L) Computer provider: Fly Machines — blockers: CON-PORTS-COMPUTER, BOX-TRANSPORT, INF-FAKES-PROVIDERS, G0-GATE
- **ROS-CHANNELS** (L) Channels with lead and auto routing and turn limits — blockers: RUN-LOOP, G0-GATE
- **RTN-RUN** (L) Routine runs: checks, remembered items, backoff, coalescing — blockers: RTN-FIRE, RUN-LOOP, G0-GATE
- **RTN-SCHED-CLOUD** (L) Cloud scheduler with dispatch to the lease holder — blockers: RTN-FIRE, CON-PORTS-CORE, PROV-LIFECYCLE, G0-GATE
- **RUN-COMPUTER-MODE** (M) Computer-use model handoff — blockers: RUN-LOOP, G0-GATE
- **RUN-PARK** (M) Park and resume runs on approvals and questions — blockers: RUN-LOOP, G0-GATE
- **RUN-TOOLS-FS** (M) Built-in tools: shell and files on the bot's computer — blockers: RUN-LOOP, CON-PORTS-COMPUTER, G0-GATE
- **SKL-LOADER** (M) Skill loader: SKILL.md, manifest.json, replay.yaml — blockers: DB-MCP-SKILLS, RUN-LOOP, G0-GATE
- **UIF-FL-CHAT** (XL) Flutter chat kit: message list, cards, composer, live screen widget — blockers: UIF-FL-UI, G0-GATE
- **UIF-WEB-SHELL** (L) Web app shell: router, auth context, API client, footer, PWA — blockers: UIF-WEB-UI, G0-GATE

## Level 12 (38 tickets in parallel)

- **API-ACCOUNTS** (L) Cloud API: accounts (6 operations) — blockers: DB-CORE, AUTH-ENFORCER, G0-GATE
- **API-APPROVALS** (L) Cloud API: approvals (3 operations) — blockers: DB-APPROVALS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-AUDIT** (M) Cloud API: audit (2 operations) — blockers: DB-APPROVALS, AUTH-ENFORCER, G0-GATE
- **API-BOTS** (XL) Cloud API: bots (11 operations) — blockers: DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-CHANNELS** (L) Cloud API: channels (6 operations) — blockers: DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-COMPUTER-CTRL** (L) Computer control API: screen, terminal, files, processes — blockers: CON-PORTS-CORE, CON-PORTS-COMPUTER, AUTH-ENFORCER, DB-COMPUTERS, G0-GATE
- **API-CONVERSATIONS** (L) Cloud API: conversations (5 operations) — blockers: DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-ENTITLEMENTS** (L) Entitlements: plans, overrides and limit checks — blockers: DB-COMPUTERS, AUTH-ENFORCER, G0-GATE
- **API-MCP** (XL) Cloud API: mcp (11 operations) — blockers: DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-MEMORY** (L) Cloud API: memory (6 operations) — blockers: DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-PLATFORM** (M) Cloud API: platform (3 operations) — blockers: DB-COMPUTERS, AUTH-ENFORCER, G0-GATE
- **API-PLUGINS** (L) Cloud API: plugins (5 operations) — blockers: DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-POLICIES** (L) Cloud API: policies (3 operations) — blockers: DB-APPROVALS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-PUSH** (M) Cloud API: push (2 operations) — blockers: DB-CORE, CON-PORTS-MISC, AUTH-ENFORCER, G0-GATE
- **API-ROUTINES** (L) Cloud API: routines (7 operations) — blockers: DB-ROUTINES, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-RUNS** (M) Cloud API: runs (3 operations) — blockers: DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-SIGNIN** (M) Cloud API: signin (4 operations) — blockers: DB-COMPUTERS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-SKILLS** (L) Cloud API: skills (9 operations) — blockers: DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **API-TEACH** (M) Cloud API: teach (4 operations) — blockers: DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE
- **AUTH-APIKEYS** (M) Account API keys with scopes — blockers: AUTH-ENFORCER, G0-GATE
- **AUTH-DEVICE-CRED** (L) Device link flow and Ed25519 device credentials — blockers: AUTH-ENFORCER, DB-DEVICES, G0-GATE
- **AUTH-GRANT-SYNC** (M) Grants to Casbin g rows in the same transaction — blockers: AUTH-ENFORCER, AUTH-DIRECTORY, G0-GATE
- **AUTH-PROVIDER-API** (M) OIDC provider admin API with issuer probe — blockers: AUTH-PROVIDER-STORE, AUTH-ENFORCER, G0-GATE
- **AUTH-START-CB** (L) SSO start and callback handlers, session issuer, refresh — blockers: AUTH-DIRECTORY, AUTH-PROVIDER-STORE, INF-CLOUD-SKELETON, G0-GATE
- **BRW-SESSION** (M) Browser sessions over chromedp, one profile per bot — blockers: BOX-CHROME, PROV-LIFECYCLE, RUN-LOOP, G0-GATE
- **MCP-HTTP** (M) MCP streamable HTTP and SSE transports — blockers: MCP-REGISTRY, G0-GATE
- **MCP-PASTE** (M) Paste-anything parser for adding a server — blockers: MCP-REGISTRY, G0-GATE
- **MCP-POLICY** (L) Per-tool policy, annotations, limits and health — blockers: MCP-REGISTRY, POL-ENGINE, G0-GATE
- **MCP-STDIO** (M) MCP stdio transport on host and inside a computer — blockers: MCP-REGISTRY, G0-GATE
- **MEM-STORE** (L) Memory files, journal, undo and the memory tools — blockers: DB-BOTS, RUN-LOOP, POL-TAINT, G0-GATE
- **PLG-BUNDLE** (L) Plugin bundle: read, validate, digest — blockers: SKL-LOADER, G0-GATE
- **POL-CARDS** (L) Approval cards: await, answer, grants and expiry — blockers: POL-ENGINE, RUN-PARK, G0-GATE
- **ROS-DELEGATE** (L) Delegation: assignments, subagents and the board — blockers: RUN-PARK, POL-ENGINE, G0-GATE
- **RTN-WATCH** (L) Watch triggers: URL, command, files and MCP tool output — blockers: RTN-FIRE, MCP-REGISTRY, G0-GATE
- **RUN-ASK** (M) Question cards, request_secret and request_sign_in tools — blockers: RUN-PARK, INF-SECRETS, G0-GATE
- **RUN-LOCALAPI** (L) hugod local API: bots, conversations, messages, runs — blockers: RUN-LOOP, RUN-PARK, G0-GATE
- **SYNC-BLOBS** (M) Blob uploads with signed URLs and dedupe — blockers: DB-DEVICES, AUTH-ENFORCER, G0-GATE
- **UIF-FL-SHELL** (L) Flutter app shell: router, adaptive layout, auth, version footer — blockers: UIF-FL-DATA, UIF-FL-CHAT, G0-GATE

## Level 13 (20 tickets in parallel)

- **API-COMPUTERS** (XL) Cloud API: computers (7 operations) — blockers: DB-COMPUTERS, CON-PORTS-COMPUTER, API-ENTITLEMENTS, AUTH-ENFORCER, G0-GATE
- **AUTH-LOGIN-CHOOSER** (M) Token login, account chooser and logout with revocation — blockers: AUTH-START-CB, G0-GATE
- **AUTH-SCIM-USERS** (L) SCIM 2.0 Users provisioning — blockers: AUTH-APIKEYS, AUTH-DIRECTORY, G0-GATE
- **BRW-LIVE** (L) Live view: screencast relay and takeover — blockers: BRW-SESSION, BOX-SCREEN, G0-GATE
- **BRW-SNAPSHOT** (L) browser_snapshot: accessibility tree with stable refs — blockers: BRW-SESSION, G0-GATE
- **EXT-SHELL** (L) Extension shell: WXT, pairing, native messaging and cloud fallback — blockers: RUN-LOCALAPI, AUTH-DEVICE-CRED, INF-WEB-WORKSPACE, G0-GATE
- **INFER-PROXY** (XL) Inference proxy: catalog, reserve, stream, settle — blockers: INFER-BIFROST, AUTH-APIKEYS, G0-GATE
- **MCP-EXTRAS** (L) MCP resources, prompts, elicitation and tool budgeting — blockers: MCP-REGISTRY, RUN-ASK, G0-GATE
- **MCP-OAUTH** (L) MCP OAuth 2.1 with dynamic client registration — blockers: MCP-HTTP, G0-GATE
- **MEM-UPKEEP** (M) Memory upkeep and conversation search — blockers: MEM-STORE, G0-GATE
- **PKG-LINUX** (L) Desktop packaging and signing: Linux — blockers: UIF-SIDECAR, UIF-FL-SHELL, G0-GATE
- **PKG-MACOS** (L) Desktop packaging and signing: macOS — blockers: UIF-SIDECAR, UIF-FL-SHELL, G0-GATE
- **PKG-WINDOWS** (L) Desktop packaging and signing: Windows — blockers: UIF-SIDECAR, UIF-FL-SHELL, G0-GATE
- **RTN-TOOLS** (M) Routine tools in chat: routine_create, routine_update, check_back — blockers: RTN-RUN, POL-CARDS, G0-GATE
- **RTN-WEBHOOK** (L) Webhook and inbound email ingress — blockers: RTN-SCHED-CLOUD, SYNC-BLOBS, CON-PORTS-MISC, G0-GATE
- **SEED-CORE** (M) Seed: orgs, plans, personas, roles, SSO provider — blockers: CON-SEED-FW, AUTH-GRANT-SYNC, AUTH-START-CB, DB-COMPUTERS, G0-GATE
- **SKL-STORE** (L) Skill revisions, save-by-bot with approval, rollback — blockers: SKL-LOADER, POL-CARDS, G0-GATE
- **TCH-RECORDER** (L) Teach recorder: DOM-semantic capture over CDP — blockers: BRW-SESSION, PROV-LIFECYCLE, DB-MCP-SKILLS, G0-GATE
- **TUN-CLIENT** (L) Tunnel client in hugod with reconnect — blockers: AUTH-DEVICE-CRED, INF-HUGOD-SKELETON, G0-GATE
- **TUN-HUB** (L) Tunnel hub in hugo-cloud: sessions and handshake — blockers: AUTH-DEVICE-CRED, INF-CLOUD-SKELETON, G0-GATE

## Level 14 (15 tickets in parallel)

- **AUTH-SCIM-GROUPS** (M) SCIM 2.0 Groups mapped to grants — blockers: AUTH-SCIM-USERS, AUTH-GRANT-SYNC, G0-GATE
- **BRW-ACTIONS** (L) Browser actions: navigate, click, type, select, press, wait — blockers: BRW-SNAPSHOT, POL-KINDS, G0-GATE
- **HA-COMPANION** (L) Companion as a device: headless hugod link and bot activation — blockers: HA-LEASE, BOX-IMAGE, TUN-CLIENT, MEM-STORE, SKL-LOADER, G0-GATE
- **INFER-CREDITS** (L) Credits, checkout, invoices and nightly reconciliation — blockers: INFER-PROXY, G0-GATE
- **MCP-GATEWAY** (XL) Cloud MCP gateway: account connections and token vault — blockers: MCP-OAUTH, DB-MCP-SKILLS, AUTH-ENFORCER, G0-GATE
- **PKG-UPDATE** (L) Staged auto-update with app and daemon in step — blockers: PKG-MACOS, PKG-WINDOWS, PKG-LINUX, G0-GATE
- **PLG-INSTALL** (L) Plugin sign, verify, install with consent, update, revoke — blockers: PLG-BUNDLE, MCP-REGISTRY, SKL-STORE, RTN-FIRE, G0-GATE
- **ROS-CREATE** (L) Create a bot: describe, templates, import and export — blockers: RUN-ASK, RTN-TOOLS, SKL-LOADER, G0-GATE
- **SEED-BOTS** (L) Seed: bots, channel, conversations, skills, routines, MCP, memory — blockers: SEED-CORE, DB-BOTS, DB-ROUTINES, DB-MCP-SKILLS, G0-GATE
- **SKL-IMPORT** (M) Import skills from GitHub and propose skills automatically — blockers: SKL-STORE, G0-GATE
- **SYNC-COMMANDS** (L) Command log: cloud queue and bot inbox — blockers: DB-DEVICES, TUN-HUB, TUN-CLIENT, G0-GATE
- **SYNC-INGEST** (L) Cloud ingest: device events to tables with fencing — blockers: DB-DEVICES, DB-BOTS, DB-APPROVALS, TUN-HUB, CON-EVENTS, G0-GATE
- **SYNC-OUTBOX** (M) Bot outbox: batched, idempotent event upload — blockers: RUN-EVENTS, TUN-CLIENT, G0-GATE
- **TCH-COMPILE** (L) Teach compile: deterministic pass and model pass to a draft skill — blockers: TCH-RECORDER, SKL-LOADER, G0-GATE
- **TUN-ROUTING** (M) Multi-replica tunnel routing over Redis — blockers: TUN-HUB, G0-GATE

## Level 15 (12 tickets in parallel)

- **API-EVENTS** (L) Event stream WebSocket with replay — blockers: SYNC-INGEST, AUTH-ENFORCER, G0-GATE
- **BRW-EXTRACT** (L) Structured extract, screenshot, tabs, upload and download — blockers: BRW-ACTIONS, G0-GATE
- **BRW-SIGNIN** (M) Sign-in handoff and secret typing — blockers: BRW-LIVE, RUN-ASK, BRW-ACTIONS, G0-GATE
- **BRW-SITEPOLICY** (M) Per-site allow, ask and block lists — blockers: BRW-ACTIONS, POL-ENGINE, G0-GATE
- **HA-PLACEMENT** (L) Placements, key escrow and interrupted runs — blockers: HA-COMPANION, SYNC-INGEST, G0-GATE
- **PLG-CLI** (M) hugo plugin init, validate, pack, publish, install — blockers: PLG-INSTALL, RUN-CLI, G0-GATE
- **PLG-REGISTRY-API** (XL) Plugin registry: search, publish, publishers, revoke — blockers: PLG-INSTALL, DB-MCP-SKILLS, SYNC-BLOBS, AUTH-ENFORCER, G0-GATE
- **RTN-SCHED-LOCAL** (M) Local scheduler and offline clock triggers — blockers: RTN-FIRE, TUN-CLIENT, SYNC-OUTBOX, G0-GATE
- **SEED-OPS** (L) Seed: companions, devices, approvals, audit, ledger, registry — blockers: SEED-BOTS, DB-APPROVALS, DB-BILLING, DB-DEVICES, G0-GATE
- **SYNC-CONFLICT** (M) Config versions and conflict cards — blockers: SYNC-INGEST, SYNC-COMMANDS, G0-GATE
- **TCH-REPLAY** (L) Replay runner: fast replay with guided fallback — blockers: SKL-LOADER, BRW-ACTIONS, POL-CARDS, G0-GATE
- **TUN-FORWARD** (M) Forwarding middleware from cloud routes to the bot — blockers: TUN-HUB, TUN-ROUTING, AUTH-ENFORCER, G0-GATE

## Level 16 (4 tickets in parallel)

- **API-OFFLINE** (M) Offline behaviour: queued messages and late delivery notices — blockers: TUN-FORWARD, SYNC-COMMANDS, CON-PORTS-MISC, G0-GATE
- **G-SEED** (S) Gate G-SEED: demo loads and every persona signs in — blockers: SEED-OPS, G0-GATE
- **PLG-FIRSTPARTY** (L) First-party plugins: github, slack, filesystem, postgres, social-web — blockers: PLG-INSTALL, TCH-REPLAY, G0-GATE
- **TCH-SESSION** (M) Teach sessions: start, stop, draft card, save, test — blockers: TCH-COMPILE, TCH-REPLAY, SKL-STORE, G0-GATE

## Level 17 (1 tickets in parallel)

- **G-API** (S) Gate G-API: every operation implemented and contract-tested — blockers: G-SEED, DB-CORE, DB-DEVICES, DB-BOTS, DB-APPROVALS, DB-ROUTINES, DB-MCP-SKILLS, DB-COMPUTERS …

## Level 18 (70 tickets in parallel)

- **EXT-EXTRAS** (L) Extension teach, OAuth sign-in helper and page rules — blockers: EXT-SHELL, TCH-COMPILE, MCP-OAUTH, G-API
- **EXT-SEND** (L) Send to HUGO and the side panel chat — blockers: EXT-SHELL, UIF-WEB-UI, G-API
- **EXT-TAB** (XL) Work in my tab: consented control of the person's own tab — blockers: EXT-SHELL, BRW-ACTIONS, BRW-SITEPOLICY, G-API
- **FL-ACCOUNT-SETTINGS** (M) Flutter screen S22: Account and settings — blockers: UIF-FL-SHELL, G-API
- **FL-APPROVAL-CARDS** (M) Flutter screen S04: Approval and question cards — blockers: UIF-FL-SHELL, G-API
- **FL-APPROVALS-INBOX** (M) Flutter screen S10: Approvals inbox — blockers: UIF-FL-SHELL, G-API
- **FL-AUDIT** (M) Flutter screen S20: Activity and audit — blockers: UIF-FL-SHELL, G-API
- **FL-BOT-PANEL** (XL) Flutter screen S05: Bot panel — blockers: UIF-FL-SHELL, G-API
- **FL-CHANNELS** (L) Flutter screen S19: Channel — blockers: UIF-FL-SHELL, G-API
- **FL-CHAT** (XL) Flutter screen S03: Chat — blockers: UIF-FL-SHELL, G-API
- **FL-COMPANIONS** (L) Flutter screen S15: Companions — blockers: UIF-FL-SHELL, G-API
- **FL-CREATE-BOT** (L) Flutter screen S06: Create a bot — blockers: UIF-FL-SHELL, G-API
- **FL-DEVICE-LINK** (S) Flutter screen S30: Link a device — blockers: UIF-FL-SHELL, G-API
- **FL-DEVICES** (M) Flutter screen S16: Devices — blockers: UIF-FL-SHELL, G-API
- **FL-HEALTH** (M) Flutter screen S21: System Health & Build Versions — blockers: UIF-FL-SHELL, G-API
- **FL-LIVE-COMPUTER** (XL) Flutter screen S07: Live computer — blockers: UIF-FL-SHELL, G-API
- **FL-LOGIN** (M) Flutter screen S01: Sign in — blockers: UIF-FL-SHELL, G-API
- **FL-MCP-SERVERS** (XL) Flutter screen S14: MCP servers — blockers: UIF-FL-SHELL, G-API
- **FL-MEMORY** (M) Flutter screen S18: Memory — blockers: UIF-FL-SHELL, G-API
- **FL-MODELS** (L) Flutter screen S17: Models and inference — blockers: UIF-FL-SHELL, G-API
- **FL-PLUGINS** (L) Flutter screen S13: Plugins and registry — blockers: UIF-FL-SHELL, G-API
- **FL-ROSTER** (L) Flutter screen S02: Roster — blockers: UIF-FL-SHELL, G-API
- **FL-ROUTINES** (XL) Flutter screen S11: Routines — blockers: UIF-FL-SHELL, G-API
- **FL-SKILLS** (L) Flutter screen S12: Skills — blockers: UIF-FL-SHELL, G-API
- **FL-TEACH** (L) Flutter screen S09: Teach a task — blockers: UIF-FL-SHELL, G-API
- **FL-TERMINAL-FILES** (L) Flutter screen S08: Terminal and files — blockers: UIF-FL-SHELL, G-API
- **MOB-NATIVE** (XL) Mobile extras: share sheet, widgets, Live Activities, store builds — blockers: UIF-FL-SHELL, G-API
- **MOB-PUSH** (L) Mobile push for approvals, questions and finished runs — blockers: UIF-FL-SHELL, CON-PORTS-MISC, G-API
- **PKG-NATIVE** (L) Desktop native integrations: tray, hotkey, notifications, deep links — blockers: UIF-FL-SHELL, UIF-FL-CHAT, G-API
- **RUN-PARITY** (M) Parity suite: hugod local API equals the cloud API — blockers: RUN-LOCALAPI, TUN-FORWARD, G-API
- **VER-A11Y-VISUAL** (M) Accessibility and visual baselines for every screen — blockers: CON-TESTPLAN, G-API
- **VER-DEPLOY-DRILLS** (L) Deploy drills: install from scratch, version drift, rollback — blockers: CON-TESTPLAN, G-API
- **VER-DOCS** (L) Technical docs, user docs, runbooks and ADRs — blockers: CON-TESTPLAN, G-API
- **VER-E2E-CORE** (XL) End-to-end: first slice, routines, teach, plugins, inference — blockers: CON-TESTPLAN, G-API
- **VER-E2E-FAILOVER** (L) Failover drill: kill the host, companion takes over once — blockers: CON-TESTPLAN, G-API
- **VER-FL-INTEG** (L) Flutter integration suite on desktop and a mobile emulator — blockers: CON-TESTPLAN, G-API
- **VER-INJECTION** (L) Prompt-injection suite across pages, MCP results and email — blockers: CON-TESTPLAN, G-API
- **VER-ISOLATION** (M) Tenant isolation and IDOR suite over every operation — blockers: CON-TESTPLAN, G-API
- **VER-LOAD** (L) Load and limits: tunnel sessions, event stream, inference proxy — blockers: CON-TESTPLAN, G-API
- **VER-PW-JOURNEYS** (L) Playwright: every persona, every web screen, every clickable — blockers: CON-VERIFY-HARNESS, G-API
- **WEB-ACCOUNT-SETTINGS** (M) Web screen S22: Account and settings — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-APPROVAL-CARDS** (M) Web screen S04: Approval and question cards — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-APPROVALS-INBOX** (M) Web screen S10: Approvals inbox — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-AUDIT** (M) Web screen S20: Activity and audit — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-BILLING** (L) Web screen S23: Billing and usage — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-BOT-PANEL** (L) Web screen S05: Bot panel — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-CHANNELS** (L) Web screen S19: Channel — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-CHAT** (XL) Web screen S03: Chat — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-COMPANIONS** (L) Web screen S15: Companions — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-CREATE-BOT** (M) Web screen S06: Create a bot — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-DEVICE-LINK** (S) Web screen S30: Link a device — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-DEVICES** (M) Web screen S16: Devices — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-HEALTH** (M) Web screen S21: System Health & Build Versions — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-LIVE-COMPUTER** (XL) Web screen S07: Live computer — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-LOGIN** (M) Web screen S01: Sign in — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-MCP-SERVERS** (XL) Web screen S14: MCP servers — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-MEMORY** (M) Web screen S18: Memory — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-MODELS** (L) Web screen S17: Models and inference — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-OPERATOR** (L) Web screen S29: Operator console — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-ORG-MEMBERS** (M) Web screen S25: Members and roles — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-PLAN-LIMITS** (M) Web screen S24: Plan and limits — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-PLUGINS** (L) Web screen S13: Plugins and registry — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-POLICIES** (L) Web screen S27: Approval policies — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-PUBLISHER** (L) Web screen S28: Publisher console — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-ROSTER** (L) Web screen S02: Roster — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-ROUTINES** (XL) Web screen S11: Routines — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-SKILLS** (L) Web screen S12: Skills — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-SSO-PROVIDERS** (L) Web screen S26: SSO providers — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-TEACH** (L) Web screen S09: Teach a task — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API
- **WEB-TERMINAL-FILES** (L) Web screen S08: Terminal and files — blockers: UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API

## Level 19 (1 tickets in parallel)

- **G-VERIFY** (M) Gate G-VERIFY: functional delivery green on local and cloud — blockers: RUN-PARITY, FL-LOGIN, WEB-LOGIN, FL-ROSTER, WEB-ROSTER, FL-CHAT, WEB-CHAT, FL-APPROVAL-CARDS …
