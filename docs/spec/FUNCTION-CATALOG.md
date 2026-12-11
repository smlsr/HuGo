# FUNCTION CATALOG

Every function of HUGO grouped by area, with the ticket that delivers it. Generated from the ticket set.

## INF — Infrastructure and delivery

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| INF-REPO | Monorepo skeleton: Go module, workspaces, Makefile spine | 6 | R0 |
| INF-VERSION | VERSION file and the buildinfo script pair | 6 | R0 |
| INF-BUILDINFO-GO | Go buildinfo package and the /healthz handler | 5 | R0 |
| INF-MAKE-BUILD | make build stamps every binary and writes dist/build.json | 6 | R0 |
| INF-CI-LOCAL | Local CI: make ci-local runs the affected segments first | 10 | R0 |
| INF-CI-CLOUD | Cloud CI fast path: segmented, sharded required checks | 12 | R0 |
| INF-CI-SLOW | Slow path: scheduled and on-demand full suites, never on merge | 8 | R0 |
| INF-IMAGES | Images on demand: build once, push by digest, release.json | 12 | R0 |
| INF-HEALTHSHIM | hugo-healthshim sidecar for third-party images | 6 | R0 |
| INF-COMPOSE-CORE | Local stack core: Postgres, Redis, object store, mail, ingress | 10 | R0 |
| INF-COMPOSE-OTEL | Local OTel collector with the file exporter verify reads | 6 | R0 |
| INF-FAKES-LLM | hugo-fakes: deterministic OpenAI-compatible LLM double | 8 | R0 |
| INF-FAKES-IDP | hugo-fakes: fake OIDC IdP with recorded tokens | 8 | R0 |
| INF-FAKES-MCP | hugo-fakes: MCP fixture server and webhook sink | 6 | R0 |
| INF-FAKES-PROVIDERS | hugo-fakes: Fly and E2B API doubles backed by local Docker | 10 | R0 |
| INF-COMPOSE-BIFROST | Local Bifrost wired to the fake LLM, wrapped by the shim | 6 | R0 |
| INF-SECRETS | Secrets bootstrap by script, local and cloud | 8 | R0 |
| INF-MIGRATE | Migration runner for Postgres and the bot SQLite store | 6 | R0 |
| INF-TOKENS | Test token minting for local and CI | 5 | R0 |
| INF-READY | Readiness contract: scripts/ready.sh writes ready.json | 8 | R0 |
| INF-GCP-BOOTSTRAP | One gcloud bootstrap: installer service account and state bucket | 8 | R0 |
| INF-TF-FOUNDATION | Terraform foundation: APIs, network, registry, KMS | 10 | R0 |
| INF-TF-DATA | Terraform data plane: Cloud SQL, Redis, buckets, secrets | 10 | R0 |
| INF-TF-GKE | Terraform GKE Autopilot cluster and workload identities | 8 | R0 |
| INF-TF-EDGE | Terraform edge: Gateway, load balancer, DNS, TLS | 10 | R0 |
| INF-TF-VERTEX | Enable Vertex AI and every available model for Bifrost | 10 | R0 |
| INF-TF-OTEL | Cloud OTel collector exporting to Google Cloud | 6 | R0 |
| INF-HELM | Helm chart for every HUGO deployment | 10 | R0 |
| INF-DEPLOY | Deploy on demand by build id, hash or version | 10 | R0 |
| INF-RELEASE | Releases are groups of tickets: manifests, cut and notes | 8 | R0 |
| INF-TELEMETRY-GO | Go telemetry package: meter, tracer, logger over OTLP | 8 | R0 |
| INF-WEB-WORKSPACE | Web workspace with the Vite version define block | 8 | R0 |
| INF-FLUTTER-WORKSPACE | Flutter app skeleton stamped with the 5-part version | 8 | R0 |
| G0-GATE | Gate G0 Infra: local and cloud up, every route reachable | 6 | R0 |
| INF-CLOUD-SKELETON | hugo-cloud skeleton: four roles, planned router, compose service | 10 | R0 |
| INF-HUGOD-SKELETON | hugod skeleton: local API on socket and loopback, bot store | 10 | R0 |
| INF-FLEET | Fleet prober and GET /api/v1/healthz?all=true | 10 | R0 |

## CON — Contracts first

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| CON-PORTS-CORE | Core ports with in-memory fakes: store, secrets, blob, bus, clock | 10 | R0 |
| CON-PORTS-ENGINE | Engine driver port, fake engine and conformance suite | 8 | R0 |
| CON-PORTS-COMPUTER | Computer provider port, box RPC types and fake computer | 10 | R0 |
| CON-PORTS-MCP | MCP session port and fake MCP session | 6 | R0 |
| CON-PORTS-MISC | Ports for push, mail, billing, IdP directory and inference upstream | 8 | R0 |
| CON-CODEGEN | Code generation from OpenAPI: Go server, TypeScript and Dart clients | 10 | R0 |
| CON-HTTPX | HTTP conventions: problem+json, request id, idempotency, pagination | 8 | R0 |
| CON-OPENAPI-SYNC | openapi-sync gate: lint, route diff, codegen, breaking changes | 12 | R0 |
| CON-SPEC-SYNC | spec-sync gate: code changes must change the living spec | 8 | R0 |
| CON-EVENTS | Event types generated from the AsyncAPI document | 8 | R0 |
| CON-SEED-FW | Seed framework: manifests to idempotent make seed | 10 | R0 |
| CON-VERIFY-HARNESS | Verification harness: Playwright, API contract runner, report | 12 | R0 |
| CON-TESTPLAN | Test plan folder wired to one command per test facet | 8 | R0 |

## DB — Schema and stores

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| DB-CORE | Store: accounts, users, grants, sessions, API keys, SSO tables | 12 | R1 |
| DB-DEVICES | Store: devices, links, event log, commands, leases, blobs | 10 | R1 |
| DB-BOTS | Store: bots, channels, conversations, messages, runs, memory | 14 | R1 |
| DB-APPROVALS | Store: approvals, policy rules, audit hash chain | 8 | R1 |
| DB-ROUTINES | Store: routines, triggers, runs with unique fire ids | 8 | R1 |
| DB-MCP-SKILLS | Store: MCP servers, skills, teach recordings, plugins, registry | 12 | R1 |
| DB-COMPUTERS | Store: computers, sign-in requests, plans, entitlement overrides | 8 | R1 |
| DB-BILLING | Store: price list, virtual keys, balances, usage ledger, invoices | 8 | R1 |

## AUTH — Identity and authorization

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| AUTH-CASBIN-MODEL | Casbin model, policy.csv, migration and casbin_rule seed | 6 | R1 |
| AUTH-ENFORCER | Casbin enforcer, middleware, watcher and /me/permissions | 12 | R1 |
| AUTH-MATRIX-TEST | Generated policy matrix test for every role and cell | 6 | R1 |
| AUTH-XAUTHZ-LINT | x-authz lint and generated operation-to-policy table | 5 | R1 |
| AUTH-SSOKIT-DEP | Add ssokit, directory skeleton and login telemetry spans | 6 | R1 |
| AUTH-DIRECTORY | link.Directory over HUGO tables with ScopePolicy | 12 | R1 |
| AUTH-PROVIDER-STORE | provider.Store and the shared SSO StateStore | 8 | R1 |
| AUTH-START-CB | SSO start and callback handlers, session issuer, refresh | 12 | R1 |
| AUTH-LOGIN-CHOOSER | Token login, account chooser and logout with revocation | 8 | R1 |
| AUTH-PROVIDER-API | OIDC provider admin API with issuer probe | 8 | R1 |
| AUTH-GRANT-SYNC | Grants to Casbin g rows in the same transaction | 8 | R1 |
| AUTH-APIKEYS | Account API keys with scopes | 8 | R1 |
| AUTH-DEVICE-CRED | Device link flow and Ed25519 device credentials | 12 | R1 |
| AUTH-SCIM-USERS | SCIM 2.0 Users provisioning | 10 | R1 |
| AUTH-SCIM-GROUPS | SCIM 2.0 Groups mapped to grants | 8 | R1 |

## ENG — Engines and models

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| ENG-ANTHROPIC | Engine driver: Anthropic API | 8 | R1 |
| ENG-OPENAI | Engine driver: OpenAI API | 8 | R1 |
| ENG-GOOGLE | Engine driver: Google Gemini API | 8 | R1 |
| ENG-COMPAT | Engine driver: OpenAI-compatible endpoints (Ollama, vLLM, OpenRouter) | 8 | R1 |
| ENG-HUGOINF | Engine driver: HUGO Inference via hugo-cloud | 6 | R1 |
| ENG-ACP | Engine driver: Agent CLIs over ACP, behind a per-provider flag | 12 | R1 |
| ENG-CATALOG | Engine registry, model roles and capability checks | 8 | R1 |

## RUN — Agent runtime

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| RUN-EVENTS | Bot event log: append, sequence and local fan-out | 8 | R1 |
| RUN-CONTEXT | Context assembly and compaction | 10 | R1 |
| RUN-LOOP | The run loop with tool dispatch through the policy gate | 14 | R1 |
| RUN-PARK | Park and resume runs on approvals and questions | 8 | R1 |
| RUN-TOOLS-FS | Built-in tools: shell and files on the bot's computer | 8 | R1 |
| RUN-ASK | Question cards, request_secret and request_sign_in tools | 8 | R1 |
| RUN-COMPUTER-MODE | Computer-use model handoff | 6 | R1 |
| RUN-LOCALAPI | hugod local API: bots, conversations, messages, runs | 12 | R1 |
| RUN-CLI | hugo CLI: login, link, bots, chat, runs | 10 | R1 |
| RUN-SERVICE | Install hugod as a login service on macOS, Linux, Windows | 8 | R1 |
| RUN-PARITY | Parity suite: hugod local API equals the cloud API | 8 | R1 |

## POL — Policy and approvals

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| POL-KINDS | Action kinds and classification | 8 | R1 |
| POL-CEL | CEL rule compile and evaluation, fail closed | 8 | R1 |
| POL-ENGINE | Policy engine: the five-step decision order | 12 | R1 |
| POL-AUTOREVIEW | Auto mode: approval model review | 8 | R1 |
| POL-CARDS | Approval cards: await, answer, grants and expiry | 10 | R1 |
| POL-AUDIT | Audit recorder on every decision and action | 6 | R1 |
| POL-TAINT | Untrusted-content taint tracking | 6 | R1 |

## TUN — Tunnel and sync

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| TUN-CLIENT | Tunnel client in hugod with reconnect | 10 | R1 |
| TUN-HUB | Tunnel hub in hugo-cloud: sessions and handshake | 10 | R1 |
| TUN-ROUTING | Multi-replica tunnel routing over Redis | 8 | R1 |
| TUN-FORWARD | Forwarding middleware from cloud routes to the bot | 8 | R1 |
| SYNC-OUTBOX | Bot outbox: batched, idempotent event upload | 8 | R1 |
| SYNC-INGEST | Cloud ingest: device events to tables with fencing | 12 | R1 |
| SYNC-COMMANDS | Command log: cloud queue and bot inbox | 12 | R1 |
| SYNC-CONFLICT | Config versions and conflict cards | 8 | R1 |
| SYNC-BLOBS | Blob uploads with signed URLs and dedupe | 6 | R1 |

## API — Cloud API

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| API-EVENTS | Event stream WebSocket with replay | 10 | R1 |
| API-OFFLINE | Offline behaviour: queued messages and late delivery notices | 6 | R1 |
| API-ACCOUNTS | Cloud API: accounts (6 operations) | 10 | R1 |
| API-BOTS | Cloud API: bots (11 operations) | 14 | R1 |
| API-CONVERSATIONS | Cloud API: conversations (5 operations) | 12 | R1 |
| API-RUNS | Cloud API: runs (3 operations) | 8 | R1 |
| API-APPROVALS | Cloud API: approvals (3 operations) | 10 | R1 |
| API-CHANNELS | Cloud API: channels (6 operations) | 10 | R1 |
| API-ROUTINES | Cloud API: routines (7 operations) | 12 | R1 |
| API-SKILLS | Cloud API: skills (9 operations) | 12 | R1 |
| API-TEACH | Cloud API: teach (4 operations) | 8 | R1 |
| API-COMPUTERS | Cloud API: computers (7 operations) | 14 | R1 |
| API-SIGNIN | Cloud API: signin (4 operations) | 8 | R1 |
| API-MCP | Cloud API: mcp (11 operations) | 14 | R1 |
| API-PLUGINS | Cloud API: plugins (5 operations) | 10 | R1 |
| API-MEMORY | Cloud API: memory (6 operations) | 10 | R1 |
| API-AUDIT | Cloud API: audit (2 operations) | 8 | R1 |
| API-POLICIES | Cloud API: policies (3 operations) | 10 | R1 |
| API-PUSH | Cloud API: push (2 operations) | 6 | R1 |
| API-PLATFORM | Cloud API: platform (3 operations) | 8 | R1 |
| API-ENTITLEMENTS | Entitlements: plans, overrides and limit checks | 10 | R1 |
| API-COMPUTER-CTRL | Computer control API: screen, terminal, files, processes | 12 | R1 |
| G-API | Gate G-API: every operation implemented and contract-tested | 4 | R1 |

## OBS — Observability and fleet

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| OBS-DASH | Instrument catalog check and cloud dashboards | 6 | R1 |

## BOX — Companion computers

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| BOX-IMAGE | Computer image: Debian, Xvfb, Chromium, hugo-boxd, headless hugod | 10 | R2 |
| BOX-TRANSPORT | hugo-boxd transport: WebSocket, yamux, token and key pinning | 8 | R2 |
| BOX-EXEC | hugo-boxd service: Exec | 8 | R2 |
| BOX-FILES | hugo-boxd service: Files | 6 | R2 |
| BOX-CHROME | hugo-boxd service: Chrome per bot profile over CDP | 10 | R2 |
| BOX-SCREEN | hugo-boxd service: Screen stream and input | 10 | R2 |
| BOX-PTY | hugo-boxd service: Interactive terminal | 6 | R2 |
| PROV-DOCKER | Computer provider: local Docker | 8 | R2 |
| PROV-FLY | Computer provider: Fly Machines | 10 | R2 |
| PROV-E2B | Computer provider: E2B sandboxes | 10 | R2 |
| PROV-LIFECYCLE | Computer lifecycle: lazy start, idle sleep, leases, cleanup sweep | 12 | R2 |

## BRW — Browser tools

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| BRW-SESSION | Browser sessions over chromedp, one profile per bot | 8 | R2 |
| BRW-SNAPSHOT | browser_snapshot: accessibility tree with stable refs | 12 | R2 |
| BRW-ACTIONS | Browser actions: navigate, click, type, select, press, wait | 12 | R2 |
| BRW-EXTRACT | Structured extract, screenshot, tabs, upload and download | 10 | R2 |
| BRW-LIVE | Live view: screencast relay and takeover | 10 | R2 |
| BRW-SIGNIN | Sign-in handoff and secret typing | 8 | R2 |
| BRW-SITEPOLICY | Per-site allow, ask and block lists | 6 | R2 |

## MCP — MCP host and gateway

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| MCP-REGISTRY | MCP server registry and session manager | 10 | R2 |
| MCP-STDIO | MCP stdio transport on host and inside a computer | 8 | R2 |
| MCP-HTTP | MCP streamable HTTP and SSE transports | 8 | R2 |
| MCP-OAUTH | MCP OAuth 2.1 with dynamic client registration | 12 | R2 |
| MCP-PASTE | Paste-anything parser for adding a server | 6 | R2 |
| MCP-POLICY | Per-tool policy, annotations, limits and health | 10 | R2 |
| MCP-EXTRAS | MCP resources, prompts, elicitation and tool budgeting | 10 | R2 |
| MCP-SERVE | hugo mcp serve: HUGO as an MCP server | 8 | R2 |
| MCP-GATEWAY | Cloud MCP gateway: account connections and token vault | 14 | R2 |

## SKL — Skills

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| SKL-LOADER | Skill loader: SKILL.md, manifest.json, replay.yaml | 8 | R2 |
| SKL-STORE | Skill revisions, save-by-bot with approval, rollback | 10 | R2 |
| SKL-IMPORT | Import skills from GitHub and propose skills automatically | 8 | R2 |

## TCH — Teach

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| TCH-RECORDER | Teach recorder: DOM-semantic capture over CDP | 12 | R2 |
| TCH-COMPILE | Teach compile: deterministic pass and model pass to a draft skill | 12 | R2 |
| TCH-REPLAY | Replay runner: fast replay with guided fallback | 12 | R2 |
| TCH-SESSION | Teach sessions: start, stop, draft card, save, test | 8 | R2 |

## RTN — Routines

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| RTN-FIRE | Routine model, fire ids and the claim | 6 | R2 |
| RTN-SCHED-CLOUD | Cloud scheduler with dispatch to the lease holder | 12 | R2 |
| RTN-SCHED-LOCAL | Local scheduler and offline clock triggers | 8 | R2 |
| RTN-WATCH | Watch triggers: URL, command, files and MCP tool output | 10 | R2 |
| RTN-WEBHOOK | Webhook and inbound email ingress | 10 | R2 |
| RTN-RUN | Routine runs: checks, remembered items, backoff, coalescing | 10 | R2 |
| RTN-TOOLS | Routine tools in chat: routine_create, routine_update, check_back | 6 | R2 |

## MEM — Memory

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| MEM-STORE | Memory files, journal, undo and the memory tools | 10 | R2 |
| MEM-UPKEEP | Memory upkeep and conversation search | 8 | R2 |

## ROS — Roster and delegation

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| ROS-CREATE | Create a bot: describe, templates, import and export | 12 | R2 |
| ROS-CHANNELS | Channels with lead and auto routing and turn limits | 10 | R2 |
| ROS-DELEGATE | Delegation: assignments, subagents and the board | 12 | R2 |

## HA — Always-on and failover

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| HA-LEASE | Bot leases with fencing in the cloud | 10 | R3 |
| HA-COMPANION | Companion as a device: headless hugod link and bot activation | 12 | R3 |
| HA-PLACEMENT | Placements, key escrow and interrupted runs | 10 | R3 |

## PLG — Plugins and registry

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| PLG-BUNDLE | Plugin bundle: read, validate, digest | 10 | R3 |
| PLG-INSTALL | Plugin sign, verify, install with consent, update, revoke | 12 | R3 |
| PLG-CLI | hugo plugin init, validate, pack, publish, install | 6 | R3 |
| PLG-REGISTRY-API | Plugin registry: search, publish, publishers, revoke | 14 | R3 |
| PLG-FIRSTPARTY | First-party plugins: github, slack, filesystem, postgres, social-web | 12 | R3 |

## INFER — HUGO Inference

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| INFER-BIFROST | Bifrost upstream adapter and per-account virtual keys | 10 | R3 |
| INFER-PROXY | Inference proxy: catalog, reserve, stream, settle | 14 | R3 |
| INFER-CREDITS | Credits, checkout, invoices and nightly reconciliation | 12 | R3 |

## SEED — Demo seed

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| SEED-CORE | Seed: orgs, plans, personas, roles, SSO provider | 8 | R1 |
| SEED-BOTS | Seed: bots, channel, conversations, skills, routines, MCP, memory | 10 | R1 |
| SEED-OPS | Seed: companions, devices, approvals, audit, ledger, registry | 10 | R1 |
| G-SEED | Gate G-SEED: demo loads and every persona signs in | 4 | R1 |

## UIF — Client foundations

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| UIF-TOKENS | Design tokens: one JSON source to Dart and CSS | 6 | R1 |
| UIF-FL-UI | Flutter design system: core components and motion | 14 | R1 |
| UIF-FL-CHAT | Flutter chat kit: message list, cards, composer, live screen widget | 14 | R1 |
| UIF-FL-DATA | Flutter data layer: generated client, repositories, offline cache, realtime | 14 | R1 |
| UIF-FL-SHELL | Flutter app shell: router, adaptive layout, auth, version footer | 12 | R1 |
| UIF-WEB-UI | Web components from the shared platform and tokens | 10 | R1 |
| UIF-WEB-SHELL | Web app shell: router, auth context, API client, footer, PWA | 10 | R1 |
| UIF-SIDECAR | Desktop sidecar supervisor for hugod | 10 | R1 |

## FL — Flutter screens

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| FL-LOGIN | Flutter screen S01: Sign in | 8 | R4 |
| FL-ROSTER | Flutter screen S02: Roster | 12 | R4 |
| FL-CHAT | Flutter screen S03: Chat | 16 | R4 |
| FL-APPROVAL-CARDS | Flutter screen S04: Approval and question cards | 8 | R4 |
| FL-BOT-PANEL | Flutter screen S05: Bot panel | 14 | R4 |
| FL-CREATE-BOT | Flutter screen S06: Create a bot | 10 | R4 |
| FL-LIVE-COMPUTER | Flutter screen S07: Live computer | 16 | R4 |
| FL-TERMINAL-FILES | Flutter screen S08: Terminal and files | 12 | R4 |
| FL-TEACH | Flutter screen S09: Teach a task | 12 | R4 |
| FL-APPROVALS-INBOX | Flutter screen S10: Approvals inbox | 8 | R4 |
| FL-ROUTINES | Flutter screen S11: Routines | 14 | R4 |
| FL-SKILLS | Flutter screen S12: Skills | 12 | R4 |
| FL-PLUGINS | Flutter screen S13: Plugins and registry | 12 | R4 |
| FL-MCP-SERVERS | Flutter screen S14: MCP servers | 14 | R4 |
| FL-COMPANIONS | Flutter screen S15: Companions | 12 | R4 |
| FL-DEVICES | Flutter screen S16: Devices | 6 | R4 |
| FL-MODELS | Flutter screen S17: Models and inference | 10 | R4 |
| FL-MEMORY | Flutter screen S18: Memory | 8 | R4 |
| FL-CHANNELS | Flutter screen S19: Channel | 10 | R4 |
| FL-AUDIT | Flutter screen S20: Activity and audit | 6 | R4 |
| FL-HEALTH | Flutter screen S21: System Health & Build Versions | 8 | R4 |
| FL-ACCOUNT-SETTINGS | Flutter screen S22: Account and settings | 6 | R4 |
| FL-DEVICE-LINK | Flutter screen S30: Link a device | 4 | R4 |

## WEB — Web app and portal

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| WEB-LOGIN | Web screen S01: Sign in | 8 | R4 |
| WEB-ROSTER | Web screen S02: Roster | 10 | R4 |
| WEB-CHAT | Web screen S03: Chat | 14 | R4 |
| WEB-APPROVAL-CARDS | Web screen S04: Approval and question cards | 8 | R4 |
| WEB-BOT-PANEL | Web screen S05: Bot panel | 12 | R4 |
| WEB-CREATE-BOT | Web screen S06: Create a bot | 8 | R4 |
| WEB-LIVE-COMPUTER | Web screen S07: Live computer | 14 | R4 |
| WEB-TERMINAL-FILES | Web screen S08: Terminal and files | 12 | R4 |
| WEB-TEACH | Web screen S09: Teach a task | 12 | R4 |
| WEB-APPROVALS-INBOX | Web screen S10: Approvals inbox | 8 | R4 |
| WEB-ROUTINES | Web screen S11: Routines | 14 | R4 |
| WEB-SKILLS | Web screen S12: Skills | 12 | R4 |
| WEB-PLUGINS | Web screen S13: Plugins and registry | 12 | R4 |
| WEB-MCP-SERVERS | Web screen S14: MCP servers | 14 | R4 |
| WEB-COMPANIONS | Web screen S15: Companions | 12 | R4 |
| WEB-DEVICES | Web screen S16: Devices | 6 | R4 |
| WEB-MODELS | Web screen S17: Models and inference | 10 | R4 |
| WEB-MEMORY | Web screen S18: Memory | 8 | R4 |
| WEB-CHANNELS | Web screen S19: Channel | 10 | R4 |
| WEB-AUDIT | Web screen S20: Activity and audit | 6 | R4 |
| WEB-HEALTH | Web screen S21: System Health & Build Versions | 8 | R4 |
| WEB-ACCOUNT-SETTINGS | Web screen S22: Account and settings | 6 | R4 |
| WEB-BILLING | Web screen S23: Billing and usage | 10 | R4 |
| WEB-PLAN-LIMITS | Web screen S24: Plan and limits | 6 | R4 |
| WEB-ORG-MEMBERS | Web screen S25: Members and roles | 8 | R4 |
| WEB-SSO-PROVIDERS | Web screen S26: SSO providers | 10 | R4 |
| WEB-POLICIES | Web screen S27: Approval policies | 10 | R4 |
| WEB-PUBLISHER | Web screen S28: Publisher console | 10 | R4 |
| WEB-OPERATOR | Web screen S29: Operator console | 10 | R4 |
| WEB-DEVICE-LINK | Web screen S30: Link a device | 4 | R4 |

## PKG — Packaging and mobile

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| PKG-MACOS | Desktop packaging and signing: macOS | 12 | R4 |
| PKG-WINDOWS | Desktop packaging and signing: Windows | 12 | R4 |
| PKG-LINUX | Desktop packaging and signing: Linux | 12 | R4 |
| PKG-UPDATE | Staged auto-update with app and daemon in step | 10 | R4 |
| PKG-NATIVE | Desktop native integrations: tray, hotkey, notifications, deep links | 12 | R4 |
| MOB-PUSH | Mobile push for approvals, questions and finished runs | 10 | R4 |
| MOB-NATIVE | Mobile extras: share sheet, widgets, Live Activities, store builds | 14 | R4 |

## EXT — Browser extension

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| EXT-SHELL | Extension shell: WXT, pairing, native messaging and cloud fallback | 12 | R4 |
| EXT-SEND | Send to HUGO and the side panel chat | 10 | R4 |
| EXT-TAB | Work in my tab: consented control of the person's own tab | 14 | R4 |
| EXT-EXTRAS | Extension teach, OAuth sign-in helper and page rules | 12 | R4 |

## VER — Verification and hardening

| Ticket | Function | Hours | Release |
| --- | --- | --- | --- |
| VER-PW-JOURNEYS | Playwright: every persona, every web screen, every clickable | 12 | R5 |
| VER-FL-INTEG | Flutter integration suite on desktop and a mobile emulator | 10 | R5 |
| VER-ISOLATION | Tenant isolation and IDOR suite over every operation | 8 | R5 |
| VER-INJECTION | Prompt-injection suite across pages, MCP results and email | 10 | R5 |
| VER-E2E-CORE | End-to-end: first slice, routines, teach, plugins, inference | 14 | R5 |
| VER-E2E-FAILOVER | Failover drill: kill the host, companion takes over once | 10 | R5 |
| VER-LOAD | Load and limits: tunnel sessions, event stream, inference proxy | 10 | R5 |
| VER-DEPLOY-DRILLS | Deploy drills: install from scratch, version drift, rollback | 10 | R5 |
| VER-A11Y-VISUAL | Accessibility and visual baselines for every screen | 8 | R5 |
| VER-DOCS | Technical docs, user docs, runbooks and ADRs | 12 | R5 |
| G-VERIFY | Gate G-VERIFY: functional delivery green on local and cloud | 6 | R5 |

## Acceptance queries

Q1 to Q10 in `00-FREEZE.md` map to: Q1 VER-ISOLATION; Q2 VER-INJECTION, POL-ENGINE; Q3 RTN-FIRE, VER-E2E-CORE; Q4 RUN-PARITY; Q5 VER-E2E-FAILOVER; Q6 INFER-PROXY, VER-E2E-CORE; Q7 API-ENTITLEMENTS; Q8 PLG-INSTALL; Q9 INF-FLEET, VER-DEPLOY-DRILLS; Q10 G-VERIFY.
