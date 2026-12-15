# REQUIREMENTS LEDGER

Every requirement with its source and disposition. R-001… are the owner's statements in conversation and in the build-pack request; the rest are capabilities from DESIGN.md, one per delivering ticket.

| id | statement | source | kind | status | delivered by |
| --- | --- | --- | --- | --- | --- |
| R-001 | Open-source GrokBot-class product combining GrokBot, OpenMausBot and OpenBot capabilities | chat: 'combining GrokBot, OpenMausBot, OpenBot features' | feature | kept | all lanes; DESIGN.md §2 |
| R-002 | Desktop apps for Apple, Windows, Linux and mobile apps | chat: 'we want desktop/mobile apps' | feature | kept | FL-*, PKG-MACOS, PKG-WINDOWS, PKG-LINUX, MOB-PUSH, MOB-NATIVE |
| R-003 | Cloud is the gateway: control bots, see history, interact via cloud | chat: 'our bot will connect to cloud, and thats our gateway' | feature | kept | TUN-CLIENT, TUN-HUB, TUN-FORWARD, SYNC-*, API-* |
| R-004 | Bot runs by itself locally; history and config managed via cloud | chat: 'bot can run by itself locally' | rule | kept | RUN-LOCALAPI, SYNC-OUTBOX, SYNC-COMMANDS, RTN-SCHED-LOCAL |
| R-005 | API service in the cloud | chat: 'will have an API service in the cloud' | feature | kept | INF-CLOUD-SKELETON, API-* |
| R-006 | Companion bot VM: E2B, Fly, more later | chat: 'choose a companion bot vm - which will be E2B, Fly' | feature | kept | PROV-E2B, PROV-FLY, PROV-DOCKER, CON-PORTS-COMPUTER |
| R-007 | Open a browser and train the bot | chat: 'open a browser and train them' | feature | kept | TCH-RECORDER, TCH-COMPILE, TCH-REPLAY, TCH-SESSION, FL-TEACH, WEB-TEACH |
| R-008 | Skills for sites such as LinkedIn and Facebook | chat: 'skills for it like accessing linked in, facebook' | feature | kept | PLG-FIRSTPARTY, SKL-* |
| R-009 | MCP data sources (a big one) | chat: 'connect to MCP data sources (this is a big one)' | feature | kept | MCP-* |
| R-010 | Shareable plugins | chat: 'ability to create PLUGINS that can be shared' | feature | kept | PLG-* |
| R-011 | Written in Go, cross platform | chat: 'want this written in GoLang, want it cross platform' | constraint | kept | 00-FREEZE spine |
| R-012 | Name HUGO for bot, API service and apps | chat: 'Name is HUGO' | constraint | kept | 00-FREEZE |
| R-013 | Choice of models | chat: 'Choice of models' | feature | kept | ENG-* |
| R-014 | Sell inference through the API service with Bifrost behind it | chat: 'we can sell inference - using our API Service, behind that we run Bitrost' | feature | kept | INFER-*, INF-COMPOSE-BIFROST |
| R-015 | Amazing UI; a real front end, not a web shell | chat: 'make choices that gives us a real front end' | constraint | kept | UIF-FL-*, FL-*, VER-A11Y-VISUAL |
| R-016 | Browser extension to send data, work inside pages, help with OAuth | chat: 'should we have a browser extension' | feature | kept | EXT-* |
| R-017 | Companion reachable through the cloud and alive 24/7 when the host is down | chat: 'in case my host is down, my companion stays alive 24/7' | feature | kept | HA-*, BOX-IMAGE |
| R-018 | Full control of a companion: shell exec, Chrome, screen stream | chat: 'we want full control ... Shell exec, chrome, screen stream' | feature | kept | BOX-*, API-COMPUTER-CTRL, FL-LIVE-COMPUTER, FL-TERMINAL-FILES |
| R-019 | Scheduler in cloud and local; time and outside events | chat: 'scheduler should be cloud and local' | feature | kept | RTN-SCHED-CLOUD, RTN-SCHED-LOCAL, RTN-WEBHOOK, RTN-WATCH |
| R-020 | MCP local or cloud | chat: 'MCP and be local or cloud?' | feature | kept | MCP-STDIO, MCP-HTTP, MCP-GATEWAY |
| R-021 | Go 1.26.12 | chat: 'go 1.26.12 will be used' | constraint | kept | INF-REPO |
| R-022 | Web UI mirroring the Flutter app plus a web portal for config, settings and app access | chat: 'we should have a web UI available ... also need web portal' | feature | kept | UIF-WEB-*, WEB-* |
| R-023 | Bots and companions are named; multiple companions; count is an account setting | chat: 'we name our bots, and companions ... setting on user accounts how many' | feature | kept | API-ENTITLEMENTS, API-COMPUTERS, FL-COMPANIONS, WEB-PLAN-LIMITS |
| R-024 | No Datadog; OTel for collection | args: 'No DATADOG, we use OTEL for collection' | constraint | kept | INF-COMPOSE-OTEL, INF-TF-OTEL, INF-TELEMETRY-GO, OBS-DASH |
| R-025 | 100% automated install; one gcloud command creates the installer service account, then Terraform creates everything | args: 'pass me the gcloud command to create the service account' | constraint | kept | INF-GCP-BOOTSTRAP, INF-TF-*, INF-DEPLOY |
| R-026 | CI fast: local CI first, segmented sharded cloud CI, fast path | args: 'CI must be kept fast, everything runs local CI first' | constraint | kept | INF-CI-LOCAL, INF-CI-CLOUD, INF-CI-SLOW |
| R-027 | Versioning on make build | args: 'Versioning on make build' | rule | kept | INF-VERSION, INF-MAKE-BUILD |
| R-028 | Deploy by hash or build id | args: 'deploy by hash or build id' | rule | kept | INF-IMAGES, INF-DEPLOY |
| R-029 | Deploys never slow merges; deploy on demand, not every merge | args: 'we deploy when want and need too not every merge' | rule | kept | INF-DEPLOY, INF-CI-SLOW |
| R-030 | A group of tickets makes a release | args: 'Group of tickets makes a release' | rule | kept | INF-RELEASE |
| R-031 | Run in Cursor, built as fast as possible, as many agents as blockers allow | args: 'respect the blockers but open as many agents when you can' | constraint | kept | plan/ORCHESTRATE.md, tools/next.py, rule 12-blockers |
| R-032 | Full test plan with all facets including Playwright, in a folder, re-runnable and extensible | args: 'full test plan using all facets of testing including Playwright' | feature | kept | CON-TESTPLAN, CON-VERIFY-HARNESS, VER-*; HUGO/testplan/ |
| R-033 | GCP install enables all Vertex models for Bifrost | args: 'enabling all VERTEX models initially for BiFrost' | feature | kept | INF-TF-VERTEX |
| R-034 | OpenAPI is the source of truth for every API | standing rule | rule | kept | CON-CODEGEN, CON-OPENAPI-SYNC |
| R-035 | 5-part versioning, /healthz, fleet health, System Health page | standing rule | rule | kept | INF-VERSION, INF-BUILDINFO-GO, INF-FLEET, FL-HEALTH, WEB-HEALTH |
| R-036 | All RBAC is Casbin | standing rule | rule | kept | AUTH-CASBIN-MODEL, AUTH-ENFORCER, AUTH-MATRIX-TEST, AUTH-XAUTHZ-LINT |
| R-037 | SSO uses ssokit | standing rule | rule | kept | AUTH-SSOKIT-DEP … AUTH-SCIM-GROUPS |
| R-038 | No ticket over 16 person-hours; complete blocking lists | standing rule | rule | kept | tools/common.py, tools/build.py checks |
| R-039 | Infra first, then services/APIs, then screens, tested on a seeded default project | standing rule | rule | kept | G0-GATE, G-SEED, G-API, G-VERIFY |
| R-040 | Jira import ids unique; label warp:<externalId> | standing rule | rule | kept | tools/gen_jira.py |
| R-041 | Monorepo skeleton: Go module, workspaces, Makefile spine | args + skill rules 12-13, 17 | feature | new | INF-REPO |
| R-042 | VERSION file and the buildinfo script pair | args + skill rules 12-13, 17 | feature | new | INF-VERSION |
| R-043 | Go buildinfo package and the /healthz handler | args + skill rules 12-13, 17 | feature | new | INF-BUILDINFO-GO |
| R-044 | make build stamps every binary and writes dist/build.json | args + skill rules 12-13, 17 | feature | new | INF-MAKE-BUILD |
| R-045 | Local CI: make ci-local runs the affected segments first | args + skill rules 12-13, 17 | feature | new | INF-CI-LOCAL |
| R-046 | Cloud CI fast path: segmented, sharded required checks | args + skill rules 12-13, 17 | feature | new | INF-CI-CLOUD |
| R-047 | Slow path: scheduled and on-demand full suites, never on merge | args + skill rules 12-13, 17 | feature | new | INF-CI-SLOW |
| R-048 | Images on demand: build once, push by digest, release.json | args + skill rules 12-13, 17 | feature | new | INF-IMAGES |
| R-049 | hugo-healthshim sidecar for third-party images | args + skill rules 12-13, 17 | feature | new | INF-HEALTHSHIM |
| R-050 | Local stack core: Postgres, Redis, object store, mail, ingress | args + skill rules 12-13, 17 | feature | new | INF-COMPOSE-CORE |
| R-051 | Local OTel collector with the file exporter verify reads | args + skill rules 12-13, 17 | feature | new | INF-COMPOSE-OTEL |
| R-052 | hugo-fakes: deterministic OpenAI-compatible LLM double | args + skill rules 12-13, 17 | feature | new | INF-FAKES-LLM |
| R-053 | hugo-fakes: fake OIDC IdP with recorded tokens | args + skill rules 12-13, 17 | feature | new | INF-FAKES-IDP |
| R-054 | hugo-fakes: MCP fixture server and webhook sink | args + skill rules 12-13, 17 | feature | new | INF-FAKES-MCP |
| R-055 | hugo-fakes: Fly and E2B API doubles backed by local Docker | args + skill rules 12-13, 17 | feature | new | INF-FAKES-PROVIDERS |
| R-056 | Local Bifrost wired to the fake LLM, wrapped by the shim | args + skill rules 12-13, 17 | feature | new | INF-COMPOSE-BIFROST |
| R-057 | Secrets bootstrap by script, local and cloud | args + skill rules 12-13, 17 | feature | new | INF-SECRETS |
| R-058 | Migration runner for Postgres and the bot SQLite store | args + skill rules 12-13, 17 | feature | new | INF-MIGRATE |
| R-059 | Test token minting for local and CI | args + skill rules 12-13, 17 | feature | new | INF-TOKENS |
| R-060 | Readiness contract: scripts/ready.sh writes ready.json | args + skill rules 12-13, 17 | feature | new | INF-READY |
| R-061 | One gcloud bootstrap: installer service account and state bucket | args + skill rules 12-13, 17 | feature | new | INF-GCP-BOOTSTRAP |
| R-062 | Terraform foundation: APIs, network, registry, KMS | args + skill rules 12-13, 17 | feature | new | INF-TF-FOUNDATION |
| R-063 | Terraform data plane: Cloud SQL, Redis, buckets, secrets | args + skill rules 12-13, 17 | feature | new | INF-TF-DATA |
| R-064 | Terraform GKE Autopilot cluster and workload identities | args + skill rules 12-13, 17 | feature | new | INF-TF-GKE |
| R-065 | Terraform edge: Gateway, load balancer, DNS, TLS | args + skill rules 12-13, 17 | feature | new | INF-TF-EDGE |
| R-066 | Enable Vertex AI and every available model for Bifrost | args + skill rules 12-13, 17 | feature | new | INF-TF-VERTEX |
| R-067 | Cloud OTel collector exporting to Google Cloud | args + skill rules 12-13, 17 | feature | new | INF-TF-OTEL |
| R-068 | Helm chart for every HUGO deployment | args + skill rules 12-13, 17 | feature | new | INF-HELM |
| R-069 | Deploy on demand by build id, hash or version | args + skill rules 12-13, 17 | feature | new | INF-DEPLOY |
| R-070 | Releases are groups of tickets: manifests, cut and notes | args + skill rules 12-13, 17 | feature | new | INF-RELEASE |
| R-071 | Go telemetry package: meter, tracer, logger over OTLP | args + skill rules 12-13, 17 | feature | new | INF-TELEMETRY-GO |
| R-072 | Web workspace with the Vite version define block | args + skill rules 12-13, 17 | feature | new | INF-WEB-WORKSPACE |
| R-073 | Flutter app skeleton stamped with the 5-part version | args + skill rules 12-13, 17 | feature | new | INF-FLUTTER-WORKSPACE |
| R-074 | Core ports with in-memory fakes: store, secrets, blob, bus, clock | skill rules 8, 11, 18 | feature | new | CON-PORTS-CORE |
| R-075 | Engine driver port, fake engine and conformance suite | skill rules 8, 11, 18 | feature | new | CON-PORTS-ENGINE |
| R-076 | Computer provider port, box RPC types and fake computer | skill rules 8, 11, 18 | feature | new | CON-PORTS-COMPUTER |
| R-077 | MCP session port and fake MCP session | skill rules 8, 11, 18 | feature | new | CON-PORTS-MCP |
| R-078 | Ports for push, mail, billing, IdP directory and inference upstream | skill rules 8, 11, 18 | feature | new | CON-PORTS-MISC |
| R-079 | Code generation from OpenAPI: Go server, TypeScript and Dart clients | skill rules 8, 11, 18 | feature | new | CON-CODEGEN |
| R-080 | HTTP conventions: problem+json, request id, idempotency, pagination | skill rules 8, 11, 18 | feature | new | CON-HTTPX |
| R-081 | openapi-sync gate: lint, route diff, codegen, breaking changes | skill rules 8, 11, 18 | feature | new | CON-OPENAPI-SYNC |
| R-082 | spec-sync gate: code changes must change the living spec | skill rules 8, 11, 18 | feature | new | CON-SPEC-SYNC |
| R-083 | Event types generated from the AsyncAPI document | skill rules 8, 11, 18 | feature | new | CON-EVENTS |
| R-084 | Seed framework: manifests to idempotent make seed | skill rules 8, 11, 18 | feature | new | CON-SEED-FW |
| R-085 | Verification harness: Playwright, API contract runner, report | skill rules 8, 11, 18 | feature | new | CON-VERIFY-HARNESS |
| R-086 | Test plan folder wired to one command per test facet | skill rules 8, 11, 18 | feature | new | CON-TESTPLAN |
| R-087 | Gate G0 Infra: local and cloud up, every route reachable | args + skill rules 12-13, 17 | feature | new | G0-GATE |
| R-088 | hugo-cloud skeleton: four roles, planned router, compose service | args + skill rules 12-13, 17 | feature | new | INF-CLOUD-SKELETON |
| R-089 | hugod skeleton: local API on socket and loopback, bot store | args + skill rules 12-13, 17 | feature | new | INF-HUGOD-SKELETON |
| R-090 | Fleet prober and GET /api/v1/healthz?all=true | args + skill rules 12-13, 17 | feature | new | INF-FLEET |
| R-091 | Store: accounts, users, grants, sessions, API keys, SSO tables | DESIGN §7 | feature | kept | DB-CORE |
| R-092 | Store: devices, links, event log, commands, leases, blobs | DESIGN §7 | feature | kept | DB-DEVICES |
| R-093 | Store: bots, channels, conversations, messages, runs, memory | DESIGN §7 | feature | kept | DB-BOTS |
| R-094 | Store: approvals, policy rules, audit hash chain | DESIGN §7 | feature | kept | DB-APPROVALS |
| R-095 | Store: routines, triggers, runs with unique fire ids | DESIGN §7 | feature | kept | DB-ROUTINES |
| R-096 | Store: MCP servers, skills, teach recordings, plugins, registry | DESIGN §7 | feature | kept | DB-MCP-SKILLS |
| R-097 | Store: computers, sign-in requests, plans, entitlement overrides | DESIGN §7 | feature | kept | DB-COMPUTERS |
| R-098 | Store: price list, virtual keys, balances, usage ledger, invoices | DESIGN §7 | feature | kept | DB-BILLING |
| R-099 | Casbin model, policy.csv, migration and casbin_rule seed | DESIGN §8 + skill §15 | feature | kept | AUTH-CASBIN-MODEL |
| R-100 | Casbin enforcer, middleware, watcher and /me/permissions | DESIGN §8 + skill §15 | feature | kept | AUTH-ENFORCER |
| R-101 | Generated policy matrix test for every role and cell | DESIGN §8 + skill §15 | feature | kept | AUTH-MATRIX-TEST |
| R-102 | x-authz lint and generated operation-to-policy table | DESIGN §8 + skill §15 | feature | kept | AUTH-XAUTHZ-LINT |
| R-103 | Add ssokit, directory skeleton and login telemetry spans | DESIGN §8 + skill §15 | feature | kept | AUTH-SSOKIT-DEP |
| R-104 | link.Directory over HUGO tables with ScopePolicy | DESIGN §8 + skill §15 | feature | kept | AUTH-DIRECTORY |
| R-105 | provider.Store and the shared SSO StateStore | DESIGN §8 + skill §15 | feature | kept | AUTH-PROVIDER-STORE |
| R-106 | SSO start and callback handlers, session issuer, refresh | DESIGN §8 + skill §15 | feature | kept | AUTH-START-CB |
| R-107 | Token login, account chooser and logout with revocation | DESIGN §8 + skill §15 | feature | kept | AUTH-LOGIN-CHOOSER |
| R-108 | OIDC provider admin API with issuer probe | DESIGN §8 + skill §15 | feature | kept | AUTH-PROVIDER-API |
| R-109 | Grants to Casbin g rows in the same transaction | DESIGN §8 + skill §15 | feature | kept | AUTH-GRANT-SYNC |
| R-110 | Account API keys with scopes | DESIGN §8 + skill §15 | feature | kept | AUTH-APIKEYS |
| R-111 | Device link flow and Ed25519 device credentials | DESIGN §8 + skill §15 | feature | kept | AUTH-DEVICE-CRED |
| R-112 | SCIM 2.0 Users provisioning | DESIGN §8 + skill §15 | feature | kept | AUTH-SCIM-USERS |
| R-113 | SCIM 2.0 Groups mapped to grants | DESIGN §8 + skill §15 | feature | kept | AUTH-SCIM-GROUPS |
| R-114 | Engine driver: Anthropic API | DESIGN §5 | feature | kept | ENG-ANTHROPIC |
| R-115 | Engine driver: OpenAI API | DESIGN §5 | feature | kept | ENG-OPENAI |
| R-116 | Engine driver: Google Gemini API | DESIGN §5 | feature | kept | ENG-GOOGLE |
| R-117 | Engine driver: OpenAI-compatible endpoints (Ollama, vLLM, OpenRouter) | DESIGN §5 | feature | kept | ENG-COMPAT |
| R-118 | Engine driver: HUGO Inference via hugo-cloud | DESIGN §5 | feature | kept | ENG-HUGOINF |
| R-119 | Engine driver: Agent CLIs over ACP, behind a per-provider flag | DESIGN §5 | feature | kept | ENG-ACP |
| R-120 | Engine registry, model roles and capability checks | DESIGN §5 | feature | kept | ENG-CATALOG |
| R-121 | Bot event log: append, sequence and local fan-out | DESIGN §5 | feature | kept | RUN-EVENTS |
| R-122 | Context assembly and compaction | DESIGN §5 | feature | kept | RUN-CONTEXT |
| R-123 | The run loop with tool dispatch through the policy gate | DESIGN §5 | feature | kept | RUN-LOOP |
| R-124 | Park and resume runs on approvals and questions | DESIGN §5 | feature | kept | RUN-PARK |
| R-125 | Built-in tools: shell and files on the bot's computer | DESIGN §5 | feature | kept | RUN-TOOLS-FS |
| R-126 | Question cards, request_secret and request_sign_in tools | DESIGN §5 | feature | kept | RUN-ASK |
| R-127 | Computer-use model handoff | DESIGN §5 | feature | kept | RUN-COMPUTER-MODE |
| R-128 | hugod local API: bots, conversations, messages, runs | DESIGN §5 | feature | kept | RUN-LOCALAPI |
| R-129 | hugo CLI: login, link, bots, chat, runs | DESIGN §5 | feature | kept | RUN-CLI |
| R-130 | Install hugod as a login service on macOS, Linux, Windows | DESIGN §5 | feature | kept | RUN-SERVICE |
| R-131 | Parity suite: hugod local API equals the cloud API | DESIGN §5 | feature | kept | RUN-PARITY |
| R-132 | Action kinds and classification | DESIGN §15 | feature | kept | POL-KINDS |
| R-133 | CEL rule compile and evaluation, fail closed | DESIGN §15 | feature | kept | POL-CEL |
| R-134 | Policy engine: the five-step decision order | DESIGN §15 | feature | kept | POL-ENGINE |
| R-135 | Auto mode: approval model review | DESIGN §15 | feature | kept | POL-AUTOREVIEW |
| R-136 | Approval cards: await, answer, grants and expiry | DESIGN §15 | feature | kept | POL-CARDS |
| R-137 | Audit recorder on every decision and action | DESIGN §15 | feature | kept | POL-AUDIT |
| R-138 | Untrusted-content taint tracking | DESIGN §15 | feature | kept | POL-TAINT |
| R-139 | Tunnel client in hugod with reconnect | DESIGN §6 | feature | kept | TUN-CLIENT |
| R-140 | Tunnel hub in hugo-cloud: sessions and handshake | DESIGN §6 | feature | kept | TUN-HUB |
| R-141 | Multi-replica tunnel routing over Redis | DESIGN §6 | feature | kept | TUN-ROUTING |
| R-142 | Forwarding middleware from cloud routes to the bot | DESIGN §6 | feature | kept | TUN-FORWARD |
| R-143 | Bot outbox: batched, idempotent event upload | DESIGN §6 | feature | kept | SYNC-OUTBOX |
| R-144 | Cloud ingest: device events to tables with fencing | DESIGN §6 | feature | kept | SYNC-INGEST |
| R-145 | Command log: cloud queue and bot inbox | DESIGN §6 | feature | kept | SYNC-COMMANDS |
| R-146 | Config versions and conflict cards | DESIGN §6 | feature | kept | SYNC-CONFLICT |
| R-147 | Blob uploads with signed URLs and dedupe | DESIGN §6 | feature | kept | SYNC-BLOBS |
| R-148 | Event stream WebSocket with replay | DESIGN §8 | feature | kept | API-EVENTS |
| R-149 | Offline behaviour: queued messages and late delivery notices | DESIGN §8 | feature | kept | API-OFFLINE |
| R-150 | Instrument catalog check and cloud dashboards | DESIGN §19 | feature | kept | OBS-DASH |
| R-151 | Computer image: Debian, Xvfb, Chromium, hugo-boxd, headless hugod | DESIGN §9 | feature | kept | BOX-IMAGE |
| R-152 | hugo-boxd transport: WebSocket, yamux, token and key pinning | DESIGN §9 | feature | kept | BOX-TRANSPORT |
| R-153 | hugo-boxd service: Exec | DESIGN §9 | feature | kept | BOX-EXEC |
| R-154 | hugo-boxd service: Files | DESIGN §9 | feature | kept | BOX-FILES |
| R-155 | hugo-boxd service: Chrome per bot profile over CDP | DESIGN §9 | feature | kept | BOX-CHROME |
| R-156 | hugo-boxd service: Screen stream and input | DESIGN §9 | feature | kept | BOX-SCREEN |
| R-157 | hugo-boxd service: Interactive terminal | DESIGN §9 | feature | kept | BOX-PTY |
| R-158 | Computer provider: local Docker | DESIGN §9 | feature | kept | PROV-DOCKER |
| R-159 | Computer provider: Fly Machines | DESIGN §9 | feature | kept | PROV-FLY |
| R-160 | Computer provider: E2B sandboxes | DESIGN §9 | feature | kept | PROV-E2B |
| R-161 | Computer lifecycle: lazy start, idle sleep, leases, cleanup sweep | DESIGN §9 | feature | kept | PROV-LIFECYCLE |
| R-162 | Browser sessions over chromedp, one profile per bot | DESIGN §10.1 | feature | kept | BRW-SESSION |
| R-163 | browser_snapshot: accessibility tree with stable refs | DESIGN §10.1 | feature | kept | BRW-SNAPSHOT |
| R-164 | Browser actions: navigate, click, type, select, press, wait | DESIGN §10.1 | feature | kept | BRW-ACTIONS |
| R-165 | Structured extract, screenshot, tabs, upload and download | DESIGN §10.1 | feature | kept | BRW-EXTRACT |
| R-166 | Live view: screencast relay and takeover | DESIGN §10.1 | feature | kept | BRW-LIVE |
| R-167 | Sign-in handoff and secret typing | DESIGN §10.1 | feature | kept | BRW-SIGNIN |
| R-168 | Per-site allow, ask and block lists | DESIGN §10.1 | feature | kept | BRW-SITEPOLICY |
| R-169 | MCP server registry and session manager | DESIGN §12 | feature | kept | MCP-REGISTRY |
| R-170 | MCP stdio transport on host and inside a computer | DESIGN §12 | feature | kept | MCP-STDIO |
| R-171 | MCP streamable HTTP and SSE transports | DESIGN §12 | feature | kept | MCP-HTTP |
| R-172 | MCP OAuth 2.1 with dynamic client registration | DESIGN §12 | feature | kept | MCP-OAUTH |
| R-173 | Paste-anything parser for adding a server | DESIGN §12 | feature | kept | MCP-PASTE |
| R-174 | Per-tool policy, annotations, limits and health | DESIGN §12 | feature | kept | MCP-POLICY |
| R-175 | MCP resources, prompts, elicitation and tool budgeting | DESIGN §12 | feature | kept | MCP-EXTRAS |
| R-176 | hugo mcp serve: HUGO as an MCP server | DESIGN §12 | feature | kept | MCP-SERVE |
| R-177 | Cloud MCP gateway: account connections and token vault | DESIGN §12 | feature | kept | MCP-GATEWAY |
| R-178 | Skill loader: SKILL.md, manifest.json, replay.yaml | DESIGN §11 | feature | kept | SKL-LOADER |
| R-179 | Skill revisions, save-by-bot with approval, rollback | DESIGN §11 | feature | kept | SKL-STORE |
| R-180 | Import skills from GitHub and propose skills automatically | DESIGN §11 | feature | kept | SKL-IMPORT |
| R-181 | Teach recorder: DOM-semantic capture over CDP | DESIGN §10.2 | feature | kept | TCH-RECORDER |
| R-182 | Teach compile: deterministic pass and model pass to a draft skill | DESIGN §10.2 | feature | kept | TCH-COMPILE |
| R-183 | Replay runner: fast replay with guided fallback | DESIGN §10.2 | feature | kept | TCH-REPLAY |
| R-184 | Teach sessions: start, stop, draft card, save, test | DESIGN §10.2 | feature | kept | TCH-SESSION |
| R-185 | Routine model, fire ids and the claim | DESIGN §14 | feature | kept | RTN-FIRE |
| R-186 | Cloud scheduler with dispatch to the lease holder | DESIGN §14 | feature | kept | RTN-SCHED-CLOUD |
| R-187 | Local scheduler and offline clock triggers | DESIGN §14 | feature | kept | RTN-SCHED-LOCAL |
| R-188 | Watch triggers: URL, command, files and MCP tool output | DESIGN §14 | feature | kept | RTN-WATCH |
| R-189 | Webhook and inbound email ingress | DESIGN §14 | feature | kept | RTN-WEBHOOK |
| R-190 | Routine runs: checks, remembered items, backoff, coalescing | DESIGN §14 | feature | kept | RTN-RUN |
| R-191 | Routine tools in chat: routine_create, routine_update, check_back | DESIGN §14 | feature | kept | RTN-TOOLS |
| R-192 | Memory files, journal, undo and the memory tools | DESIGN §16 | feature | kept | MEM-STORE |
| R-193 | Memory upkeep and conversation search | DESIGN §16 | feature | kept | MEM-UPKEEP |
| R-194 | Create a bot: describe, templates, import and export | DESIGN §17 | feature | kept | ROS-CREATE |
| R-195 | Channels with lead and auto routing and turn limits | DESIGN §17 | feature | kept | ROS-CHANNELS |
| R-196 | Delegation: assignments, subagents and the board | DESIGN §17 | feature | kept | ROS-DELEGATE |
| R-197 | Bot leases with fencing in the cloud | DESIGN §9 (always-on) | feature | kept | HA-LEASE |
| R-198 | Companion as a device: headless hugod link and bot activation | DESIGN §9 (always-on) | feature | kept | HA-COMPANION |
| R-199 | Placements, key escrow and interrupted runs | DESIGN §9 (always-on) | feature | kept | HA-PLACEMENT |
| R-200 | Plugin bundle: read, validate, digest | DESIGN §13 | feature | kept | PLG-BUNDLE |
| R-201 | Plugin sign, verify, install with consent, update, revoke | DESIGN §13 | feature | kept | PLG-INSTALL |
| R-202 | hugo plugin init, validate, pack, publish, install | DESIGN §13 | feature | kept | PLG-CLI |
| R-203 | Plugin registry: search, publish, publishers, revoke | DESIGN §13 | feature | kept | PLG-REGISTRY-API |
| R-204 | First-party plugins: github, slack, filesystem, postgres, social-web | DESIGN §13 | feature | kept | PLG-FIRSTPARTY |
| R-205 | Bifrost upstream adapter and per-account virtual keys | DESIGN §5 (HUGO Inference) | feature | kept | INFER-BIFROST |
| R-206 | Inference proxy: catalog, reserve, stream, settle | DESIGN §5 (HUGO Inference) | feature | kept | INFER-PROXY |
| R-207 | Credits, checkout, invoices and nightly reconciliation | DESIGN §5 (HUGO Inference) | feature | kept | INFER-CREDITS |
| R-208 | Cloud API: accounts (6 operations) | DESIGN §8 | feature | kept | API-ACCOUNTS |
| R-209 | Cloud API: bots (11 operations) | DESIGN §8 | feature | kept | API-BOTS |
| R-210 | Cloud API: conversations (5 operations) | DESIGN §8 | feature | kept | API-CONVERSATIONS |
| R-211 | Cloud API: runs (3 operations) | DESIGN §8 | feature | kept | API-RUNS |
| R-212 | Cloud API: approvals (3 operations) | DESIGN §8 | feature | kept | API-APPROVALS |
| R-213 | Cloud API: channels (6 operations) | DESIGN §8 | feature | kept | API-CHANNELS |
| R-214 | Cloud API: routines (7 operations) | DESIGN §8 | feature | kept | API-ROUTINES |
| R-215 | Cloud API: skills (9 operations) | DESIGN §8 | feature | kept | API-SKILLS |
| R-216 | Cloud API: teach (4 operations) | DESIGN §8 | feature | kept | API-TEACH |
| R-217 | Cloud API: computers (7 operations) | DESIGN §8 | feature | kept | API-COMPUTERS |
| R-218 | Cloud API: signin (4 operations) | DESIGN §8 | feature | kept | API-SIGNIN |
| R-219 | Cloud API: mcp (11 operations) | DESIGN §8 | feature | kept | API-MCP |
| R-220 | Cloud API: plugins (5 operations) | DESIGN §8 | feature | kept | API-PLUGINS |
| R-221 | Cloud API: memory (6 operations) | DESIGN §8 | feature | kept | API-MEMORY |
| R-222 | Cloud API: audit (2 operations) | DESIGN §8 | feature | kept | API-AUDIT |
| R-223 | Cloud API: policies (3 operations) | DESIGN §8 | feature | kept | API-POLICIES |
| R-224 | Cloud API: push (2 operations) | DESIGN §8 | feature | kept | API-PUSH |
| R-225 | Cloud API: platform (3 operations) | DESIGN §8 | feature | kept | API-PLATFORM |
| R-226 | Entitlements: plans, overrides and limit checks | DESIGN §8 | feature | kept | API-ENTITLEMENTS |
| R-227 | Computer control API: screen, terminal, files, processes | DESIGN §8 | feature | kept | API-COMPUTER-CTRL |
| R-228 | Seed: orgs, plans, personas, roles, SSO provider | skill rule 15 | feature | new | SEED-CORE |
| R-229 | Seed: bots, channel, conversations, skills, routines, MCP, memory | skill rule 15 | feature | new | SEED-BOTS |
| R-230 | Seed: companions, devices, approvals, audit, ledger, registry | skill rule 15 | feature | new | SEED-OPS |
| R-231 | Gate G-SEED: demo loads and every persona signs in | skill rule 15 | feature | new | G-SEED |
| R-232 | Gate G-API: every operation implemented and contract-tested | DESIGN §8 | feature | kept | G-API |
| R-233 | Design tokens: one JSON source to Dart and CSS | DESIGN §18 | feature | kept | UIF-TOKENS |
| R-234 | Flutter design system: core components and motion | DESIGN §18 | feature | kept | UIF-FL-UI |
| R-235 | Flutter chat kit: message list, cards, composer, live screen widget | DESIGN §18 | feature | kept | UIF-FL-CHAT |
| R-236 | Flutter data layer: generated client, repositories, offline cache, realtime | DESIGN §18 | feature | kept | UIF-FL-DATA |
| R-237 | Flutter app shell: router, adaptive layout, auth, version footer | DESIGN §18 | feature | kept | UIF-FL-SHELL |
| R-238 | Web components from the shared platform and tokens | DESIGN §18 | feature | kept | UIF-WEB-UI |
| R-239 | Web app shell: router, auth context, API client, footer, PWA | DESIGN §18 | feature | kept | UIF-WEB-SHELL |
| R-240 | Desktop sidecar supervisor for hugod | DESIGN §18 | feature | kept | UIF-SIDECAR |
| R-241 | Flutter screen S01: Sign in | DESIGN §18 | screen | kept | FL-LOGIN |
| R-242 | Web screen S01: Sign in | DESIGN §18 | screen | kept | WEB-LOGIN |
| R-243 | Flutter screen S02: Roster | DESIGN §18 | screen | kept | FL-ROSTER |
| R-244 | Web screen S02: Roster | DESIGN §18 | screen | kept | WEB-ROSTER |
| R-245 | Flutter screen S03: Chat | DESIGN §18 | screen | kept | FL-CHAT |
| R-246 | Web screen S03: Chat | DESIGN §18 | screen | kept | WEB-CHAT |
| R-247 | Flutter screen S04: Approval and question cards | DESIGN §18 | screen | kept | FL-APPROVAL-CARDS |
| R-248 | Web screen S04: Approval and question cards | DESIGN §18 | screen | kept | WEB-APPROVAL-CARDS |
| R-249 | Flutter screen S05: Bot panel | DESIGN §18 | screen | kept | FL-BOT-PANEL |
| R-250 | Web screen S05: Bot panel | DESIGN §18 | screen | kept | WEB-BOT-PANEL |
| R-251 | Flutter screen S06: Create a bot | DESIGN §18 | screen | kept | FL-CREATE-BOT |
| R-252 | Web screen S06: Create a bot | DESIGN §18 | screen | kept | WEB-CREATE-BOT |
| R-253 | Flutter screen S07: Live computer | DESIGN §18 | screen | kept | FL-LIVE-COMPUTER |
| R-254 | Web screen S07: Live computer | DESIGN §18 | screen | kept | WEB-LIVE-COMPUTER |
| R-255 | Flutter screen S08: Terminal and files | DESIGN §18 | screen | kept | FL-TERMINAL-FILES |
| R-256 | Web screen S08: Terminal and files | DESIGN §18 | screen | kept | WEB-TERMINAL-FILES |
| R-257 | Flutter screen S09: Teach a task | DESIGN §18 | screen | kept | FL-TEACH |
| R-258 | Web screen S09: Teach a task | DESIGN §18 | screen | kept | WEB-TEACH |
| R-259 | Flutter screen S10: Approvals inbox | DESIGN §18 | screen | kept | FL-APPROVALS-INBOX |
| R-260 | Web screen S10: Approvals inbox | DESIGN §18 | screen | kept | WEB-APPROVALS-INBOX |
| R-261 | Flutter screen S11: Routines | DESIGN §18 | screen | kept | FL-ROUTINES |
| R-262 | Web screen S11: Routines | DESIGN §18 | screen | kept | WEB-ROUTINES |
| R-263 | Flutter screen S12: Skills | DESIGN §18 | screen | kept | FL-SKILLS |
| R-264 | Web screen S12: Skills | DESIGN §18 | screen | kept | WEB-SKILLS |
| R-265 | Flutter screen S13: Plugins and registry | DESIGN §18 | screen | kept | FL-PLUGINS |
| R-266 | Web screen S13: Plugins and registry | DESIGN §18 | screen | kept | WEB-PLUGINS |
| R-267 | Flutter screen S14: MCP servers | DESIGN §18 | screen | kept | FL-MCP-SERVERS |
| R-268 | Web screen S14: MCP servers | DESIGN §18 | screen | kept | WEB-MCP-SERVERS |
| R-269 | Flutter screen S15: Companions | DESIGN §18 | screen | kept | FL-COMPANIONS |
| R-270 | Web screen S15: Companions | DESIGN §18 | screen | kept | WEB-COMPANIONS |
| R-271 | Flutter screen S16: Devices | DESIGN §18 | screen | kept | FL-DEVICES |
| R-272 | Web screen S16: Devices | DESIGN §18 | screen | kept | WEB-DEVICES |
| R-273 | Flutter screen S17: Models and inference | DESIGN §18 | screen | kept | FL-MODELS |
| R-274 | Web screen S17: Models and inference | DESIGN §18 | screen | kept | WEB-MODELS |
| R-275 | Flutter screen S18: Memory | DESIGN §18 | screen | kept | FL-MEMORY |
| R-276 | Web screen S18: Memory | DESIGN §18 | screen | kept | WEB-MEMORY |
| R-277 | Flutter screen S19: Channel | DESIGN §18 | screen | kept | FL-CHANNELS |
| R-278 | Web screen S19: Channel | DESIGN §18 | screen | kept | WEB-CHANNELS |
| R-279 | Flutter screen S20: Activity and audit | DESIGN §18 | screen | kept | FL-AUDIT |
| R-280 | Web screen S20: Activity and audit | DESIGN §18 | screen | kept | WEB-AUDIT |
| R-281 | Flutter screen S21: System Health & Build Versions | DESIGN §18 | screen | kept | FL-HEALTH |
| R-282 | Web screen S21: System Health & Build Versions | DESIGN §18 | screen | kept | WEB-HEALTH |
| R-283 | Flutter screen S22: Account and settings | DESIGN §18 | screen | kept | FL-ACCOUNT-SETTINGS |
| R-284 | Web screen S22: Account and settings | DESIGN §18 | screen | kept | WEB-ACCOUNT-SETTINGS |
| R-285 | Web screen S23: Billing and usage | DESIGN §18 | screen | kept | WEB-BILLING |
| R-286 | Web screen S24: Plan and limits | DESIGN §18 | screen | kept | WEB-PLAN-LIMITS |
| R-287 | Web screen S25: Members and roles | DESIGN §18 | screen | kept | WEB-ORG-MEMBERS |
| R-288 | Web screen S26: SSO providers | DESIGN §18 | screen | kept | WEB-SSO-PROVIDERS |
| R-289 | Web screen S27: Approval policies | DESIGN §18 | screen | kept | WEB-POLICIES |
| R-290 | Web screen S28: Publisher console | DESIGN §18 | screen | kept | WEB-PUBLISHER |
| R-291 | Web screen S29: Operator console | DESIGN §18 | screen | kept | WEB-OPERATOR |
| R-292 | Flutter screen S30: Link a device | DESIGN §18 | screen | kept | FL-DEVICE-LINK |
| R-293 | Web screen S30: Link a device | DESIGN §18 | screen | kept | WEB-DEVICE-LINK |
| R-294 | Desktop packaging and signing: macOS | DESIGN §18 | feature | kept | PKG-MACOS |
| R-295 | Desktop packaging and signing: Windows | DESIGN §18 | feature | kept | PKG-WINDOWS |
| R-296 | Desktop packaging and signing: Linux | DESIGN §18 | feature | kept | PKG-LINUX |
| R-297 | Staged auto-update with app and daemon in step | DESIGN §18 | feature | kept | PKG-UPDATE |
| R-298 | Desktop native integrations: tray, hotkey, notifications, deep links | DESIGN §18 | feature | kept | PKG-NATIVE |
| R-299 | Mobile push for approvals, questions and finished runs | DESIGN §18 | feature | kept | MOB-PUSH |
| R-300 | Mobile extras: share sheet, widgets, Live Activities, store builds | DESIGN §18 | feature | kept | MOB-NATIVE |
| R-301 | Extension shell: WXT, pairing, native messaging and cloud fallback | DESIGN §10.3 | feature | kept | EXT-SHELL |
| R-302 | Send to HUGO and the side panel chat | DESIGN §10.3 | feature | kept | EXT-SEND |
| R-303 | Work in my tab: consented control of the person's own tab | DESIGN §10.3 | feature | kept | EXT-TAB |
| R-304 | Extension teach, OAuth sign-in helper and page rules | DESIGN §10.3 | feature | kept | EXT-EXTRAS |
| R-305 | Playwright: every persona, every web screen, every clickable | DESIGN §19-20 + skill rule 14 | feature | new | VER-PW-JOURNEYS |
| R-306 | Flutter integration suite on desktop and a mobile emulator | DESIGN §19-20 + skill rule 14 | feature | new | VER-FL-INTEG |
| R-307 | Tenant isolation and IDOR suite over every operation | DESIGN §19-20 + skill rule 14 | feature | new | VER-ISOLATION |
| R-308 | Prompt-injection suite across pages, MCP results and email | DESIGN §19-20 + skill rule 14 | feature | new | VER-INJECTION |
| R-309 | End-to-end: first slice, routines, teach, plugins, inference | DESIGN §19-20 + skill rule 14 | feature | new | VER-E2E-CORE |
| R-310 | Failover drill: kill the host, companion takes over once | DESIGN §19-20 + skill rule 14 | feature | new | VER-E2E-FAILOVER |
| R-311 | Load and limits: tunnel sessions, event stream, inference proxy | DESIGN §19-20 + skill rule 14 | feature | new | VER-LOAD |
| R-312 | Deploy drills: install from scratch, version drift, rollback | DESIGN §19-20 + skill rule 14 | feature | new | VER-DEPLOY-DRILLS |
| R-313 | Accessibility and visual baselines for every screen | DESIGN §19-20 + skill rule 14 | feature | new | VER-A11Y-VISUAL |
| R-314 | Technical docs, user docs, runbooks and ADRs | DESIGN §19-20 + skill rule 14 | feature | new | VER-DOCS |
| R-315 | Gate G-VERIFY: functional delivery green on local and cloud | DESIGN §19-20 + skill rule 14 | feature | new | G-VERIFY |
| R-316 | End-to-end encrypted mode (Noise inside the tunnel) | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-317 | Paid plugins (price column exists) | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-318 | Realtime voice calls | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-319 | SAML sign-in | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-320 | Slack, Teams, Telegram bridges | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-321 | Providers beyond Docker, Fly, E2B | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-322 | Semantic memory provider | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-323 | Windows and macOS companion images | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |
| R-335 | First-class xAI Grok model provider (`provider: xai`, `api.x.ai/v1`, Bifrost `xai` route, `XAI_API_KEY` BYOK, curated Grok 4/3/2-vision catalog with capability/pricing metadata, reasoning/usage mapping, deterministic `/fake/xai` CI doubles, seed pricing, and Web/Flutter S17/S05 badges/selectors) | CR-008 (`D-050`) | feature | new | CAP-ENG-GROK, INFER-BIFROST (amended), INFER-PROXY (amended), WEB-MODELS (amended), FL-MODELS (amended), WEB-BOT-PANEL (amended), FL-BOT-PANEL (amended) |
| R-324 | Every agent can run Python (`python3`) and Bash (`bash`) scripts, including skill-bundled scripts under sandboxed, digest-pinned, policy-gated execution | CR-003 (`D-041`) | feature | new | BOX-IMAGE (amended), SKL-IMPORT (amended), PLG-BUNDLE (amended), PLG-INSTALL (amended), CAP-SKILL-EXEC |
| R-325 | Multi-file custom skill bundles (`SKILL.md` + `scripts/` + `references/` + `assets/`) attachable to any agent with cloud blob sync and UI management | CR-003 (`D-041`) | feature | new | CAP-DB-SCHEMA, SKL-LOADER (amended), SKL-STORE (amended), API-SKILLS (amended), CAP-SKILL-FILES, FL-SKILLS (amended), WEB-SKILLS (amended) |
| R-326 | Authorized agent-to-agent (A2A) communication, structured data/artifact passing, and work delegation respecting Casbin, `policy.Decide` audit-first, and untrusted-text taint safety | CR-003 (`D-042`) | feature | new | CAP-DB-SCHEMA, AUTH-CASBIN-MODEL (amended), POL-KINDS (amended), POL-TAINT (amended), ROS-DELEGATE (amended), CAP-A2A-API, CAP-A2A-WEB, CAP-A2A-FL, VER-INJECTION (amended) |
| R-327 | Multi-layer agent self-learning (`agent_knowledge`, `task_knowledge`, `global_knowledge`) with agent updates, report-back, and user/admin API & UI maintenance | CR-003 (`D-043`) | feature | new | CAP-DB-SCHEMA, AUTH-CASBIN-MODEL (amended), RUN-CONTEXT (amended), MEM-STORE (amended), MEM-UPKEEP (amended), API-MEMORY (amended), CAP-KNOWLEDGE-CORE, CAP-KNOWLEDGE-API, FL-MEMORY (amended), WEB-MEMORY (amended), CAP-KNOWLEDGE-WEB, CAP-KNOWLEDGE-FL |
| R-328 | Encrypted password & login credential vault usable for authenticated agent actions (browser & scripts) without exposing plaintext to the model, transcript, or event log | CR-003 (`D-044`) | feature | new | CAP-DB-SCHEMA, AUTH-CASBIN-MODEL (amended), POL-KINDS (amended), RUN-ASK (amended), BRW-SIGNIN (amended), HA-PLACEMENT (amended), CAP-VAULT-CORE, CAP-VAULT-API, CAP-VAULT-WEB, CAP-VAULT-FL |
| R-330 | Multi-backend Browser MCP port abstraction (`BrowserBackend`, `BrowserRouter`) & deterministic `hugo-fakes` doubles (`R-324..R-328` reserved by `CR-003`; `R-329` reserved for `CR-006`) | CR-007, D-045, D-048 | contract | new | CAP-BRW-PORTS, CAP-BRW-FAKES, CAP-BRW-SCHEMA |
| R-331 | Playwright MCP stateless (a11y-tree-first, on-demand screenshots) & isolated persistent local profile backends | CR-007, D-045 | feature | new | CAP-BRW-PLAYWRIGHT |
| R-332 | Opt-in local Chrome DevTools MCP backend with loopback-only CDP, per-tab/origin allowlist, sensitive-site blocklist, and untrusted-DOM taint guard | CR-007, D-045, D-047 | security | new | CAP-BRW-DEVTOOLS, POL-TAINT, BRW-SITEPOLICY, VER-INJECTION |
| R-333 | Managed cloud stealth Browser MCPs (`browserbase-mcp`, `kernel-mcp`, `custom-mcp-browser`) with sticky residential proxy, persistent contexts, BYOK/org secrets, and `S07` Live View takeover | CR-007, D-045, D-047 | feature | new | CAP-BRW-CLOUD-MCP, BRW-LIVE, BRW-SIGNIN, API-SIGNIN, MCP-GATEWAY |
| R-334 | Hierarchical org/bot/domain-pattern `browser_routing` engine & offline-laptop non-downgrade safety invariant for `local_only`/VPN domains | CR-007, D-046 | feature | new | CAP-BRW-ROUTER, CAP-BRW-API, HA-PLACEMENT, SEED-BOTS, VER-E2E-FAILOVER |
| R-336 | Flutter & Web screen S34: Browser Backends & Routing (plus shared Live View takeover frame/pane for S07; `R-335` taken by `CR-008`) | CR-007, D-047, D-048 | screen | new | CAP-BRW-WEB, CAP-BRW-FL |
| R-340 | Auto app updates and server-enforced force-update gate (`426 Upgrade Required` / `HUGO_FORCE_UPDATE_REQUIRED`, non-dismissible lock screen, operator-configurable `minSupportedVersion`; `R-330..R-334` and `R-336` reserved by `CR-007`, `R-335` taken by `CR-008`) | CR-009 (`D-051`) | feature | new | CAP-UPDATE-GATE, API-PLATFORM, PKG-UPDATE, UIF-WEB-SHELL, UIF-FL-SHELL, WEB-OPERATOR, MOB-NATIVE, VER-DEPLOY-DRILLS |
| R-341 | Dynamic attention-state HuGo icon and glowing rim (`urgent`, `attention_needed`, `working`, `idle`, `offline`) across tray, dock, browser favicon, mobile badges/Live Activities, and bot avatars | CR-009 (`D-052`) | feature | new | CAP-ATTENTION-VISUAL, UIF-WEB-SHELL, UIF-FL-SHELL, PKG-NATIVE, MOB-PUSH, MOB-NATIVE, FL-ROSTER, WEB-ROSTER |
| R-342 | Twenty baked-in default integrations ("HuGo Top 20") with pre-seeded connector manifests, 1-click setup cards, and offline `hugo-fakes` test doubles | CR-009 (`D-053`) | feature | new | CAP-TOP20-CATALOG, API-MCP, MCP-REGISTRY, SEED-BOTS, CAP-INTEGRATIONS-WEB, CAP-INTEGRATIONS-FL |
| R-343 | Special Research Mode and off-context "Gatherer" multi-source document compiler with contradiction cross-checking and cited Markdown/HTML/PDF deliverables | CR-009 (`D-054`) | feature | new | CAP-RESEARCH-GATHERER, CAP-RESEARCH-API, RUN-LOOP, POL-TAINT, SEED-BOTS, WEB-CHAT, CAP-RESEARCH-WEB, CAP-RESEARCH-FL |
| R-344 | Multi-step Routine Orchestrator DAG (12+ step Morning Routine, parallel fan-out, conditional branches, retries, partial-failure resilience, batched approval cards, single consolidated briefing) | CR-009 (`D-055`) | feature | new | CAP-PROD-DB-SCHEMA, CAP-RTN-ORCHESTRATOR, API-ROUTINES, RTN-TOOLS, SEED-BOTS, FL-ROUTINES, WEB-ROUTINES, FL-APPROVAL-CARDS, WEB-APPROVAL-CARDS |
| R-345 | Four-layer MFA/2FA/passkey broker (trusted-device residential profile affinity, Vault TOTP injector, opt-in scoped deterministic Mail/SMS OTP matcher, 1-tap MFA Quick-Entry + Live Takeover) | CR-009 (`D-056`) | feature | new | CAP-PROD-DB-SCHEMA, CAP-MFA-BROKER, API-SIGNIN, BRW-SIGNIN, POL-TAINT, MOB-PUSH, SEED-OPS, FL-APPROVAL-CARDS, WEB-APPROVAL-CARDS, VER-INJECTION |
| R-346 | Cloud and Host Storage Tiering with bounded Local Cache Manager (`hugo cache` CLI, quota daemon, LRU eviction protecting `browser_auth_profiles`, and S36 UI) | CR-009 (`D-057`) | feature | new | CAP-PROD-DB-SCHEMA, CAP-STORAGE-CORE, SYNC-BLOBS, HA-COMPANION, SEED-OPS, FL-ACCOUNT-SETTINGS, WEB-ACCOUNT-SETTINGS, CAP-CACHE-WEB, CAP-CACHE-FL |
| R-347 | Multi-Protocol Digital Integration & MCP Discovery Engine (cloud-hosted signed Known Directory, DNS `TXT`/`SRV` Poppy/MCP/agent records with origin-binding, `.well-known`/`Link` HTTP probes) with Digital-First routing and Explicit Deny / Force-Browser (`CR-007`) override | CR-009 (`D-058`) | feature | new | CAP-PROD-DB-SCHEMA, CAP-MCP-DISCOVERY, API-MCP, API-PLATFORM, MCP-REGISTRY, BRW-SITEPOLICY, POL-TAINT, SEED-BOTS, FL-APPROVAL-CARDS, WEB-APPROVAL-CARDS, FL-MCP-SERVERS, WEB-MCP-SERVERS, WEB-OPERATOR, CAP-INTEGRATIONS-WEB, CAP-INTEGRATIONS-FL, VER-INJECTION |
| R-370 | Per-agent default, per-conversation, and in-chat per-prompt model selection across `CLOUD`, `PROFILE`, and `MANUAL` (`cloud:<model>` / `local:<model>`) modes (`R-348..R-369` reserved for future CRs) | CR-010, D-065 | feature | new | CAP-MDL-PORTS, CAP-MDL-RUNTIME, CAP-MDL-WEB, CAP-MDL-FL, WEB-CHAT |
| R-371 | Natural-language `model_profiles` (`user`, `bot`, `account` scopes) with stored `profile_id` wire references, ad-hoc inline `profile_text` + save-as-profile, optimistic versioning, and dry-run testing | CR-010, D-065, D-068 | feature | new | CAP-MDL-SCHEMA, CAP-MDL-API, CAP-MDL-WEB, CAP-MDL-FL |
| R-372 | Fast short-reasoning Gemini Flash classifier (`gemini-3-flash-preview` on Vertex AI `global` / `router_fast` tier via Cloud Bifrost, `CR-046`) with deterministic heuristic fallback and `hugo-fakes` offline test doubles | CR-010, CR-044, CR-046, D-066, D-107, D-108 | feature | new | CAP-MDL-FAKES, CAP-MDL-SELECTOR |
| R-373 | Prompt-injection hardening and untrusted-content taint defense preventing prompt-driven policy bypass, disallowed model/effort escalation, or profile/policy mutation | CR-010, D-066, D-068 | security | new | CAP-MDL-SELECTOR, POL-TAINT, VER-INJECTION |
| R-374 | Two-step zero-reupload staged execution cache (`F22`) with `conversation_id` minting, KMS-encrypted (`AAD: account_id, conversation_id, actor_id, selection_id`) short-TTL (`120s`) Redis staging with atomic Lua verify-and-consume, and `410 stage_expired` transparent retry | CR-010, D-067 | feature | new | CAP-MDL-STAGE, CAP-MDL-API, API-CONVERSATIONS, API-RUNS |
| R-375 | Hybrid cloud/local BYOK execution running `local:<model>` directly on paired `hugod` without caching local prompt bodies in cloud Redis or leaking BYOK keys | CR-010, D-067 | feature | new | CAP-MDL-RUNTIME, RUN-LOOP, RUN-LOCALAPI |
| R-376 | Unified selectable model catalog (`GET /api/v1/models/catalog`) merging permitted `cloud:*` and paired `local:*` models with capability, scope, and cost-tier metadata | CR-010, D-065 | api | new | CAP-MDL-API, CAP-MDL-RUNTIME, INFER-PROXY |
| R-377 | Account & org model governance (`account_model_policies`) including Auto Lockdown (`cloud_auto_only` -> `403 model_policy_violation`), `profile_locked`, `curated` allowlists, Casbin RBAC, and audit logging | CR-010, D-068 | security | new | CAP-MDL-SCHEMA, CAP-MDL-API, AUTH-CASBIN-MODEL, AUTH-MATRIX-TEST |
| R-378 | Multi-client UX and CLI parity: `S03 Chat` inline model selector pill, `S05 Bot panel` default selection, `S17 Models` catalog view, `S38 Model Profiles & Governance` (Web + Flutter), and `hugo models` CLI | CR-010, D-068, D-069 | screen | new | CAP-MDL-WEB, CAP-MDL-FL, CAP-MDL-CLI, WEB-CHAT, WEB-MODELS, FL-MODELS, WEB-BOT-PANEL |
| R-379 | Idempotent seed manifest (`185-model-profiles.yaml`), OTel routing/staging metrics, and end-to-end verification across isolation, injection, stage expiry, local BYOK, and Auto Lockdown | CR-010, D-069 | verification | new | CAP-MDL-SEED, VER-INJECTION, VER-ISOLATION, VER-E2E-CORE, VER-DOCS |
| R-380 | Shared in-process usage metering/tagging helper (`internal/billing/meter`, no new service/VM/daemon) and expand-only migrations (`0017_usage_metering_tags.sql`, `bot/0007_local_usage_tags.sql`) capturing `input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, `total_tokens`, `provider`, `model`, `model_ref`, `call_kind` (`turn\|router\|autoreview\|computer_mode\|upkeep\|compaction\|subagent`), `root_run_id`, `latency_ms`, `outcome`, and `(account_id, idempotency_key)` deduplication | CR-012, D-070, D-071, D-072 | feature | new | CAP-BIL-METER |
| R-381 | Strict `hosted_by` / `billing_mode` separation: `hugo_cloud` auto-costed per bucket via versioned `price_list` SKUs into `credit_balances`/`credit_ledger` (`provider_cost_micros`, `markup_micros`, `billed_cost_micros`) vs `byok`/`local` tracked at `$0` HuGo Cloud charge (`billed_cost_micros = 0`) with separate `estimated_provider_cost_micros` telemetry | CR-012, D-071 | feature | new | CAP-BIL-METER, INFER-PROXY, CAP-MDL-RUNTIME, SYNC-INGEST |
| R-382 | Granular per-bucket token & multimodal costing on every model call (`turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, `subagent`) covering uncached input, cached input hits (`cache_read_tokens`), cache writes (`cache_write_tokens`), output, reasoning (`reasoning_tokens`), total tokens, embeddings, audio/image units, and `CR-010` `hugo/router-fast` calls | CR-012, D-072 | feature | new | CAP-BIL-METER, INFER-PROXY, CAP-MDL-SELECTOR, CAP-MDL-RUNTIME |
| R-383 | Non-LLM cloud runtime metering through existing service hooks: Fly/E2B compute seconds (`computer.state` in `SYNC-INGEST`), Browserbase/Kernel sessions (`CAP-BRW-CLOUD-MCP`, platform-secret billed vs BYOK `$0`), cloud routine DAG steps (`CAP-RTN-ORCHESTRATOR`), and GCS blob storage/egress (`SYNC-BLOBS`) | CR-012, D-070, D-072 | feature | new | CAP-BIL-METER, SYNC-INGEST, CAP-BRW-CLOUD-MCP, CAP-RTN-ORCHESTRATOR, SYNC-BLOBS |
| R-384 | Structured `slog` `usage.recorded` logging (including full token breakdown, `model`/`model_ref`, `call_kind`, `hosted_by`, `root_run_id`, `latency_ms`, `outcome`, costs — zero prompts/secrets) and bounded-cardinality OTel usage/cost counters (`OBSERVABILITY.md`, zero entity IDs in metric attributes) emitted in-process by `hugo-cloud` and `hugod` | CR-012, D-070 | observability | new | CAP-BIL-METER, INFER-CREDITS |
| R-385 | Tenant/bot monthly `usage_budgets` (soft `usage.budget.threshold` alert + optional `402 budget_exceeded` hard stop on `hugo_cloud` only), multi-kind nightly reconciliation (`recon.go`), and versioned SKU price-card updates (`platform:admin`) | CR-012, D-073, D-074 | feature | new | CAP-BIL-METER, INFER-CREDITS, API-PLATFORM |
| R-386 | Billing & per-run usage OpenAPI routes (`getUsageSummary`, `exportUsage`, `getBillingBudget`, `putBillingBudget`, `listPriceList`, filtered `listUsage`, `getRunUsage`, `putPriceListEntry`) reusing existing Casbin `(obj, act)` pairs with cross-tenant `404` / RBAC `403` isolation | CR-012, D-073, D-074 | api | new | INFER-CREDITS, API-RUNS, API-PLATFORM, VER-ISOLATION |
| R-387 | Enhanced `S23 Billing and usage` (Cloud-billed vs BYOK/Local toggle, uncached/cached/output/reasoning token breakdown, grouping by model/SKU/call_kind/capability/bot/run, budget editor, CSV/JSON export), `S03` run cost receipt, `S29` SKU rate-card editor, expanded `250-billing.yaml` seed data, and docs | CR-012, D-074 | screen | new | WEB-BILLING, WEB-OPERATOR, SEED-OPS, VER-DOCS |
