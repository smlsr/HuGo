# DEPENDENCIES

Per ticket: blocked by (with the artifact each blocker provides), unblocks, level, slack and critical-path flag. Source: `plan/graph.json`.

| Ticket | Level | Slack h | Critical | Blocked by (provides) | Unblocks |
| --- | --- | --- | --- | --- | --- |
| INF-REPO | 1 | 0 | yes | none | INF-VERSION, INF-CI-LOCAL, INF-COMPOSE-CORE, INF-SECRETS, INF-GCP-BOOTSTRAP, CON-PORTS-CORE, CON-PORTS-ENGINE, CON-PORTS-COMPUTER, CON-PORTS-MCP, CON-PORTS-MISC … |
| CON-CODEGEN | 2 | 21 |  | INF-REPO (`make/core/core.mk`, infra) | CON-OPENAPI-SYNC, CON-EVENTS, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON, RUN-CLI, UIF-FL-DATA, UIF-WEB-UI |
| CON-PORTS-COMPUTER | 2 | 43 |  | INF-REPO (`make/core/core.mk`, infra) | G0-GATE, RUN-TOOLS-FS, BOX-IMAGE, PROV-DOCKER, PROV-FLY, PROV-E2B, PROV-LIFECYCLE, API-COMPUTERS, API-COMPUTER-CTRL |
| CON-PORTS-CORE | 2 | 14 |  | INF-REPO (`make/core/core.mk`, infra) | INF-SECRETS, CON-HTTPX, CON-SEED-FW, DB-CORE, DB-DEVICES, DB-BOTS, DB-APPROVALS, DB-ROUTINES, DB-MCP-SKILLS, DB-COMPUTERS … |
| CON-PORTS-ENGINE | 2 | 47 |  | INF-REPO (`make/core/core.mk`, infra) | G0-GATE, ENG-ANTHROPIC, ENG-OPENAI, ENG-GOOGLE, ENG-COMPAT, ENG-HUGOINF, ENG-ACP, ENG-CATALOG, RUN-CONTEXT, RUN-LOOP … |
| CON-PORTS-MCP | 2 | 47 |  | INF-REPO (`make/core/core.mk`, infra) | G0-GATE, POL-KINDS, MCP-REGISTRY |
| CON-PORTS-MISC | 2 | 47 |  | INF-REPO (`make/core/core.mk`, infra) | G0-GATE, API-OFFLINE, RTN-WEBHOOK, INFER-BIFROST, API-PUSH, MOB-PUSH |
| INF-CI-LOCAL | 2 | 25 |  | INF-REPO (`make/core/core.mk`, infra) | INF-CI-CLOUD, CON-SPEC-SYNC |
| INF-COMPOSE-CORE | 2 | 7 |  | INF-REPO (`make/core/core.mk`, infra) | INF-COMPOSE-OTEL, INF-FAKES-LLM, INF-COMPOSE-BIFROST, INF-MIGRATE, INF-READY, CON-VERIFY-HARNESS |
| INF-GCP-BOOTSTRAP | 2 | 3 |  | INF-REPO (`make/core/core.mk`, infra) | INF-TF-FOUNDATION |
| INF-VERSION | 2 | 0 | yes | INF-REPO (`make/core/core.mk`, infra) | INF-BUILDINFO-GO, INF-CI-CLOUD, INF-WEB-WORKSPACE, INF-FLUTTER-WORKSPACE |
| CON-EVENTS | 3 | 36 |  | CON-CODEGEN (`api/oapi-codegen.yaml`, contract) | G0-GATE, RUN-EVENTS, SYNC-INGEST, UIF-FL-DATA |
| CON-SPEC-SYNC | 3 | 36 |  | INF-CI-LOCAL (`scripts/ci/segments.yaml`, infra) | G0-GATE |
| INF-BUILDINFO-GO | 3 | 0 | yes | INF-VERSION (`scripts/buildinfo.sh`, infra) | INF-MAKE-BUILD, INF-HEALTHSHIM, INF-FAKES-LLM, INF-MIGRATE, INF-TOKENS, INF-TELEMETRY-GO, CON-HTTPX |
| INF-CI-CLOUD | 3 | 25 |  | INF-CI-LOCAL (`scripts/ci/segments.yaml`, infra); INF-VERSION (`scripts/buildinfo.sh`, infra) | INF-CI-SLOW, G0-GATE |
| INF-FLUTTER-WORKSPACE | 3 | 40 |  | INF-VERSION (`scripts/buildinfo.sh`, infra) | G0-GATE, UIF-TOKENS, UIF-FL-DATA |
| INF-SECRETS | 3 | 14 |  | INF-REPO (`make/core/core.mk`, infra); CON-PORTS-CORE (`pkg/ports/secrets.go`, contract) | INF-READY, INF-TF-DATA, INF-CLOUD-SKELETON, RUN-ASK |
| INF-TF-FOUNDATION | 3 | 3 |  | INF-GCP-BOOTSTRAP (`install/gcp/bootstrap.sh`, infra) | INF-IMAGES, INF-TF-DATA, INF-TF-GKE |
| INF-WEB-WORKSPACE | 3 | 29 |  | INF-VERSION (`scripts/buildinfo.sh`, infra) | G0-GATE, INF-FLEET, UIF-TOKENS, EXT-SHELL |
| CON-HTTPX | 4 | 11 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-BUILDINFO-GO (`internal/buildinfo/buildinfo.go`, infra) | CON-OPENAPI-SYNC, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON |
| INF-CI-SLOW | 4 | 25 |  | INF-CI-CLOUD (`.github/workflows/fast.yml`, infra) | G0-GATE |
| INF-FAKES-LLM | 4 | 4 |  | INF-BUILDINFO-GO (`internal/buildinfo/buildinfo.go`, infra); INF-COMPOSE-CORE (`deploy/compose/core/compose.yaml`, infra) | INF-FAKES-IDP, INF-FAKES-MCP, INF-FAKES-PROVIDERS, INF-COMPOSE-BIFROST |
| INF-HEALTHSHIM | 4 | 4 |  | INF-BUILDINFO-GO (`internal/buildinfo/buildinfo.go`, infra) | INF-COMPOSE-OTEL, INF-COMPOSE-BIFROST |
| INF-MAKE-BUILD | 4 | 0 | yes | INF-BUILDINFO-GO (`internal/buildinfo/buildinfo.go`, infra) | INF-IMAGES |
| INF-MIGRATE | 4 | 11 |  | INF-COMPOSE-CORE (`deploy/compose/core/compose.yaml`, infra); INF-BUILDINFO-GO (`internal/buildinfo/buildinfo.go`, infra) | INF-READY, CON-SEED-FW, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON, DB-CORE, DB-DEVICES, DB-BOTS, DB-APPROVALS, DB-ROUTINES, DB-MCP-SKILLS … |
| INF-TELEMETRY-GO | 4 | 11 |  | INF-BUILDINFO-GO (`internal/buildinfo/buildinfo.go`, infra) | G0-GATE, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON, OBS-DASH |
| INF-TF-DATA | 4 | 14 |  | INF-TF-FOUNDATION (`deploy/terraform/modules/foundation/main.tf`, infra); INF-SECRETS (`scripts/secrets/manifest.yaml`, infra) | INF-DEPLOY |
| INF-TF-GKE | 4 | 7 |  | INF-TF-FOUNDATION (`deploy/terraform/modules/foundation/main.tf`, infra) | INF-TF-EDGE, INF-TF-VERTEX, INF-TF-OTEL |
| INF-TOKENS | 4 | 26 |  | INF-BUILDINFO-GO (`internal/buildinfo/buildinfo.go`, infra) | INF-READY, RUN-CLI |
| CON-OPENAPI-SYNC | 5 | 22 |  | CON-CODEGEN (`api/oapi-codegen.yaml`, contract); CON-HTTPX (`internal/httpx/problem.go`, contract) | G0-GATE, AUTH-XAUTHZ-LINT |
| CON-SEED-FW | 5 | 22 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra) | G0-GATE, SEED-CORE |
| INF-CLOUD-SKELETON | 5 | 11 |  | CON-CODEGEN (`api/oapi-codegen.yaml`, contract); CON-HTTPX (`internal/httpx/problem.go`, contract); INF-TELEMETRY-GO (`internal/telemetry/setup.go`, infra); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); INF-SECRETS (`scripts/secrets/manifest.yaml`, infra) | INF-FLEET, AUTH-ENFORCER, AUTH-START-CB, TUN-HUB |
| INF-COMPOSE-BIFROST | 5 | 4 |  | INF-COMPOSE-CORE (`deploy/compose/core/compose.yaml`, infra); INF-HEALTHSHIM (`cmd/hugo-healthshim/main.go`, infra); INF-FAKES-LLM (`cmd/hugo-fakes/main.go`, infra) | INF-TF-VERTEX, INF-FLEET, INFER-BIFROST |
| INF-COMPOSE-OTEL | 5 | 8 |  | INF-COMPOSE-CORE (`deploy/compose/core/compose.yaml`, infra); INF-HEALTHSHIM (`cmd/hugo-healthshim/main.go`, infra) | INF-TF-OTEL, INF-FLEET |
| INF-FAKES-IDP | 5 | 8 |  | INF-FAKES-LLM (`cmd/hugo-fakes/main.go`, infra) | CON-VERIFY-HARNESS, AUTH-SSOKIT-DEP |
| INF-FAKES-MCP | 5 | 26 |  | INF-FAKES-LLM (`cmd/hugo-fakes/main.go`, infra) | G0-GATE |
| INF-FAKES-PROVIDERS | 5 | 22 |  | INF-FAKES-LLM (`cmd/hugo-fakes/main.go`, infra) | G0-GATE, PROV-DOCKER, PROV-FLY, PROV-E2B |
| INF-HUGOD-SKELETON | 5 | 22 |  | CON-CODEGEN (`api/oapi-codegen.yaml`, contract); CON-HTTPX (`internal/httpx/problem.go`, contract); INF-TELEMETRY-GO (`internal/telemetry/setup.go`, infra); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra) | G0-GATE, TUN-CLIENT, UIF-SIDECAR |
| INF-IMAGES | 5 | 0 | yes | INF-MAKE-BUILD (`make/build/build.mk`, infra); INF-TF-FOUNDATION (`deploy/terraform/modules/foundation/main.tf`, infra) | INF-HELM, INF-RELEASE, BOX-IMAGE |
| INF-READY | 5 | 26 |  | INF-COMPOSE-CORE (`deploy/compose/core/compose.yaml`, infra); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); INF-SECRETS (`scripts/secrets/manifest.yaml`, infra); INF-TOKENS (`cmd/hugo/dev/token.go`, infra) | G0-GATE |
| INF-TF-EDGE | 5 | 7 |  | INF-TF-GKE (`deploy/terraform/modules/gke/main.tf`, infra) | INF-DEPLOY |
| CON-VERIFY-HARNESS | 6 | 8 |  | INF-COMPOSE-CORE (`deploy/compose/core/compose.yaml`, infra); INF-FAKES-IDP (`cmd/hugo-fakes/idp/idp.go`, infra) | CON-TESTPLAN, WEB-LOGIN, WEB-ROSTER, WEB-CHAT, WEB-APPROVAL-CARDS, WEB-BOT-PANEL, WEB-CREATE-BOT, WEB-LIVE-COMPUTER, WEB-TERMINAL-FILES, WEB-TEACH … |
| INF-FLEET | 6 | 11 |  | INF-CLOUD-SKELETON (`cmd/hugo-cloud/main.go`, infra); INF-COMPOSE-BIFROST (`deploy/compose/services.d/bifrost.yaml`, infra); INF-COMPOSE-OTEL (`deploy/compose/services.d/otel.yaml`, infra); INF-WEB-WORKSPACE (`apps/web/vite.config.ts`, infra) | G0-GATE |
| INF-HELM | 6 | 0 | yes | INF-IMAGES (`deploy/docker/go.Dockerfile`, infra) | INF-DEPLOY |
| INF-RELEASE | 6 | 15 |  | INF-IMAGES (`deploy/docker/go.Dockerfile`, infra) | G0-GATE |
| INF-TF-OTEL | 6 | 8 |  | INF-TF-GKE (`deploy/terraform/modules/gke/main.tf`, infra); INF-COMPOSE-OTEL (`deploy/compose/services.d/otel.yaml`, infra) | INF-DEPLOY, OBS-DASH |
| INF-TF-VERTEX | 6 | 4 |  | INF-TF-GKE (`deploy/terraform/modules/gke/main.tf`, infra); INF-COMPOSE-BIFROST (`deploy/compose/services.d/bifrost.yaml`, infra) | INF-DEPLOY |
| CON-TESTPLAN | 7 | 8 |  | CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract) | G0-GATE, VER-FL-INTEG, VER-ISOLATION, VER-INJECTION, VER-E2E-CORE, VER-E2E-FAILOVER, VER-LOAD, VER-DEPLOY-DRILLS, VER-A11Y-VISUAL, VER-DOCS |
| INF-DEPLOY | 7 | 0 | yes | INF-HELM (`deploy/helm/hugo/Chart.yaml`, infra); INF-TF-EDGE (`deploy/terraform/modules/edge/main.tf`, infra); INF-TF-DATA (`deploy/terraform/modules/data/main.tf`, infra); INF-TF-VERTEX (`deploy/terraform/modules/vertex/main.tf`, infra); INF-TF-OTEL (`deploy/helm/hugo/templates/otel.yaml`, infra) | G0-GATE |
| G0-GATE | 8 | 0 | yes | INF-READY (`scripts/ready.sh`, infra); INF-DEPLOY (`scripts/deploy/resolve.sh`, infra); INF-RELEASE (`releases/R0.yaml`, infra); INF-CI-CLOUD (`.github/workflows/fast.yml`, infra); INF-CI-SLOW (`.github/workflows/slow-full.yml`, infra); INF-TELEMETRY-GO (`internal/telemetry/setup.go`, infra); INF-WEB-WORKSPACE (`apps/web/vite.config.ts`, infra); INF-FLUTTER-WORKSPACE (`apps/hugo_app/pubspec.yaml`, infra); INF-FAKES-MCP (`cmd/hugo-fakes/mcp/mcp.go`, infra); INF-FAKES-PROVIDERS (`cmd/hugo-fakes/providers/fly.go`, infra); CON-OPENAPI-SYNC (`api/openapi/.redocly.yaml`, contract); CON-SPEC-SYNC (`scripts/specsync/map.yaml`, contract); CON-EVENTS (`api/asyncapi/events.v1.yaml`, contract); CON-SEED-FW (`internal/seed/seed.go`, contract); … 7 more (see graph.json) | DB-CORE, DB-DEVICES, DB-BOTS, DB-APPROVALS, DB-ROUTINES, DB-MCP-SKILLS, DB-COMPUTERS, DB-BILLING, AUTH-CASBIN-MODEL, AUTH-ENFORCER … |
| BOX-IMAGE | 9 | 3 |  | INF-IMAGES (`deploy/docker/go.Dockerfile`, infra); CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); G0-GATE (`gate:infra`, infra) | BOX-TRANSPORT, HA-COMPANION, G-API |
| DB-APPROVALS | 9 | 54 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | POL-AUDIT, SYNC-INGEST, API-APPROVALS, API-AUDIT, API-POLICIES, SEED-OPS, G-API |
| DB-BILLING | 9 | 38 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | INFER-BIFROST, SEED-OPS, G-API |
| DB-BOTS | 9 | 34 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | SYNC-INGEST, MEM-STORE, API-BOTS, API-CONVERSATIONS, API-RUNS, API-CHANNELS, API-MEMORY, SEED-BOTS, G-API |
| DB-COMPUTERS | 9 | 14 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | PROV-LIFECYCLE, API-COMPUTERS, API-SIGNIN, API-PLATFORM, API-ENTITLEMENTS, API-COMPUTER-CTRL, SEED-CORE, G-API |
| DB-CORE | 9 | 10 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | AUTH-CASBIN-MODEL, AUTH-SSOKIT-DEP, API-ACCOUNTS, API-PUSH, G-API |
| DB-DEVICES | 9 | 28 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | AUTH-DEVICE-CRED, SYNC-INGEST, SYNC-COMMANDS, SYNC-BLOBS, HA-LEASE, SEED-OPS, G-API |
| DB-MCP-SKILLS | 9 | 27 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | MCP-REGISTRY, MCP-GATEWAY, SKL-LOADER, TCH-RECORDER, PLG-REGISTRY-API, API-SKILLS, API-TEACH, API-MCP, API-PLUGINS, SEED-BOTS … |
| DB-ROUTINES | 9 | 40 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); INF-MIGRATE (`internal/store/migrate/migrate.go`, infra); G0-GATE (`gate:infra`, infra) | RTN-FIRE, API-ROUTINES, SEED-BOTS, G-API |
| ENG-ACP | 9 | 72 |  | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| ENG-ANTHROPIC | 9 | 76 |  | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| ENG-CATALOG | 9 | 4 |  | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | RUN-LOOP, G-API |
| ENG-COMPAT | 9 | 76 |  | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| ENG-GOOGLE | 9 | 76 |  | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| ENG-HUGOINF | 9 | 76 |  | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| ENG-OPENAI | 9 | 76 |  | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| OBS-DASH | 9 | 76 |  | INF-TELEMETRY-GO (`internal/telemetry/setup.go`, infra); INF-TF-OTEL (`deploy/helm/hugo/templates/otel.yaml`, infra); G0-GATE (`gate:infra`, infra) | G-API |
| POL-CEL | 9 | 16 |  | CON-PORTS-CORE (`pkg/ports/store.go`, contract); G0-GATE (`gate:infra`, infra) | POL-ENGINE, G-API |
| POL-KINDS | 9 | 16 |  | CON-PORTS-MCP (`pkg/ports/mcp.go`, contract); G0-GATE (`gate:infra`, infra) | POL-ENGINE, BRW-ACTIONS, G-API |
| RUN-CLI | 9 | 65 |  | CON-CODEGEN (`api/oapi-codegen.yaml`, contract); INF-TOKENS (`cmd/hugo/dev/token.go`, infra); G0-GATE (`gate:infra`, infra) | RUN-SERVICE, MCP-SERVE, PLG-CLI, G-API |
| RUN-CONTEXT | 9 | 0 | yes | CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); CON-PORTS-CORE (`pkg/ports/store.go`, contract); G0-GATE (`gate:infra`, infra) | RUN-LOOP, G-API |
| RUN-EVENTS | 9 | 4 |  | CON-EVENTS (`api/asyncapi/events.v1.yaml`, contract); CON-PORTS-CORE (`pkg/ports/store.go`, contract); G0-GATE (`gate:infra`, infra) | RUN-LOOP, SYNC-OUTBOX, G-API |
| UIF-FL-DATA | 9 | 34 |  | CON-CODEGEN (`api/oapi-codegen.yaml`, contract); INF-FLUTTER-WORKSPACE (`apps/hugo_app/pubspec.yaml`, infra); CON-EVENTS (`api/asyncapi/events.v1.yaml`, contract); G0-GATE (`gate:infra`, infra) | G-API, UIF-FL-SHELL, UIF-SIDECAR |
| UIF-TOKENS | 9 | 11 |  | INF-WEB-WORKSPACE (`apps/web/vite.config.ts`, infra); INF-FLUTTER-WORKSPACE (`apps/hugo_app/pubspec.yaml`, infra); G0-GATE (`gate:infra`, infra) | G-API, UIF-FL-UI, UIF-WEB-UI |
| AUTH-CASBIN-MODEL | 10 | 10 |  | DB-CORE (`db/migrations/0001_core.sql`, data); G0-GATE (`gate:infra`, infra) | AUTH-ENFORCER, AUTH-MATRIX-TEST, AUTH-XAUTHZ-LINT, G-API |
| AUTH-SSOKIT-DEP | 10 | 10 |  | DB-CORE (`db/migrations/0001_core.sql`, data); INF-FAKES-IDP (`cmd/hugo-fakes/idp/idp.go`, infra); G0-GATE (`gate:infra`, infra) | AUTH-DIRECTORY, AUTH-PROVIDER-STORE, G-API |
| BOX-TRANSPORT | 10 | 3 |  | BOX-IMAGE (`images/computer/Dockerfile`, code); G0-GATE (`gate:infra`, infra) | BOX-EXEC, BOX-FILES, BOX-CHROME, BOX-SCREEN, BOX-PTY, PROV-DOCKER, PROV-FLY, PROV-E2B, G-API |
| HA-LEASE | 10 | 39 |  | DB-DEVICES (`db/migrations/0002_devices_sync.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); G0-GATE (`gate:infra`, infra) | HA-COMPANION, G-API |
| INFER-BIFROST | 10 | 38 |  | CON-PORTS-MISC (`pkg/ports/push.go`, contract); DB-BILLING (`db/migrations/0008_billing.sql`, data); INF-COMPOSE-BIFROST (`deploy/compose/services.d/bifrost.yaml`, infra); G0-GATE (`gate:infra`, infra) | INFER-PROXY, G-API |
| MCP-SERVE | 10 | 65 |  | RUN-CLI (`cmd/hugo/main.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| POL-ENGINE | 10 | 16 |  | POL-KINDS (`internal/policy/kinds/kinds.go`, code); POL-CEL (`internal/policy/cel/env.go`, code); CON-PORTS-ENGINE (`pkg/ports/policy.go`, contract); G0-GATE (`gate:infra`, infra) | POL-AUTOREVIEW, POL-CARDS, POL-AUDIT, POL-TAINT, BRW-SITEPOLICY, MCP-POLICY, ROS-DELEGATE, G-API |
| PROV-LIFECYCLE | 10 | 14 |  | CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); G0-GATE (`gate:infra`, infra) | BRW-SESSION, TCH-RECORDER, RTN-SCHED-CLOUD, G-API |
| RTN-FIRE | 10 | 40 |  | DB-ROUTINES (`db/migrations/0005_routines.sql`, data); G0-GATE (`gate:infra`, infra) | RTN-SCHED-CLOUD, RTN-SCHED-LOCAL, RTN-WATCH, RTN-RUN, PLG-INSTALL, G-API |
| RUN-LOOP | 10 | 0 | yes | RUN-EVENTS (`internal/bot/eventlog/log.go`, code); RUN-CONTEXT (`internal/agent/contextasm/assemble.go`, code); ENG-CATALOG (`internal/engine/registry/registry.go`, code); CON-PORTS-ENGINE (`pkg/ports/policy.go`, contract); G0-GATE (`gate:infra`, infra) | RUN-PARK, RUN-TOOLS-FS, RUN-COMPUTER-MODE, RUN-LOCALAPI, BRW-SESSION, MCP-REGISTRY, SKL-LOADER, RTN-RUN, MEM-STORE, ROS-CHANNELS … |
| RUN-SERVICE | 10 | 65 |  | RUN-CLI (`cmd/hugo/main.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| UIF-FL-UI | 10 | 11 |  | UIF-TOKENS (`packages/tokens/tokens.json`, code); G0-GATE (`gate:infra`, infra) | G-API, UIF-FL-CHAT |
| UIF-SIDECAR | 10 | 34 |  | UIF-FL-DATA (`apps/hugo_app/lib/data/api_provider.dart`, code); INF-HUGOD-SKELETON (`cmd/hugod/main.go`, infra); G0-GATE (`gate:infra`, infra) | G-API, PKG-MACOS, PKG-WINDOWS, PKG-LINUX |
| UIF-WEB-UI | 10 | 54 |  | UIF-TOKENS (`packages/tokens/tokens.json`, code); CON-CODEGEN (`api/oapi-codegen.yaml`, contract); G0-GATE (`gate:infra`, infra) | G-API, UIF-WEB-SHELL, EXT-SEND |
| AUTH-DIRECTORY | 11 | 10 |  | AUTH-SSOKIT-DEP (`internal/auth/kit/kit.go`, code); G0-GATE (`gate:infra`, infra) | AUTH-START-CB, AUTH-GRANT-SYNC, AUTH-SCIM-USERS, G-API |
| AUTH-ENFORCER | 11 | 10 |  | AUTH-CASBIN-MODEL (`config/casbin/model.conf`, code); INF-CLOUD-SKELETON (`cmd/hugo-cloud/main.go`, infra); G0-GATE (`gate:infra`, infra) | AUTH-PROVIDER-API, AUTH-GRANT-SYNC, AUTH-APIKEYS, AUTH-DEVICE-CRED, TUN-FORWARD, SYNC-BLOBS, API-EVENTS, MCP-GATEWAY, PLG-REGISTRY-API, API-ACCOUNTS … |
| AUTH-MATRIX-TEST | 11 | 58 |  | AUTH-CASBIN-MODEL (`config/casbin/model.conf`, code); G0-GATE (`gate:infra`, infra) | G-API |
| AUTH-PROVIDER-STORE | 11 | 14 |  | AUTH-SSOKIT-DEP (`internal/auth/kit/kit.go`, code); G0-GATE (`gate:infra`, infra) | AUTH-START-CB, AUTH-PROVIDER-API, G-API |
| AUTH-XAUTHZ-LINT | 11 | 58 |  | CON-OPENAPI-SYNC (`api/openapi/.redocly.yaml`, contract); AUTH-CASBIN-MODEL (`config/casbin/model.conf`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BOX-CHROME | 11 | 3 |  | BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); G0-GATE (`gate:infra`, infra) | BRW-SESSION, G-API |
| BOX-EXEC | 11 | 58 |  | BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BOX-FILES | 11 | 58 |  | BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BOX-PTY | 11 | 58 |  | BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BOX-SCREEN | 11 | 36 |  | BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); G0-GATE (`gate:infra`, infra) | BRW-LIVE, G-API |
| MCP-REGISTRY | 11 | 11 |  | CON-PORTS-MCP (`pkg/ports/mcp.go`, contract); DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); RUN-LOOP (`internal/agent/loop/runner.go`, code); G0-GATE (`gate:infra`, infra) | MCP-STDIO, MCP-HTTP, MCP-PASTE, MCP-POLICY, MCP-EXTRAS, RTN-WATCH, PLG-INSTALL, G-API |
| POL-AUDIT | 11 | 58 |  | POL-ENGINE (`internal/policy/engine/engine.go`, code); DB-APPROVALS (`db/migrations/0004_approvals_audit.sql`, data); G0-GATE (`gate:infra`, infra) | G-API |
| POL-AUTOREVIEW | 11 | 58 |  | POL-ENGINE (`internal/policy/engine/engine.go`, code); CON-PORTS-ENGINE (`pkg/ports/engine.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| POL-TAINT | 11 | 25 |  | POL-ENGINE (`internal/policy/engine/engine.go`, code); G0-GATE (`gate:infra`, infra) | MEM-STORE, G-API |
| PROV-DOCKER | 11 | 58 |  | CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); INF-FAKES-PROVIDERS (`cmd/hugo-fakes/providers/fly.go`, infra); G0-GATE (`gate:infra`, infra) | G-API |
| PROV-E2B | 11 | 54 |  | CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); INF-FAKES-PROVIDERS (`cmd/hugo-fakes/providers/fly.go`, infra); G0-GATE (`gate:infra`, infra) | G-API |
| PROV-FLY | 11 | 54 |  | CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); BOX-TRANSPORT (`cmd/hugo-boxd/main.go`, code); INF-FAKES-PROVIDERS (`cmd/hugo-fakes/providers/fly.go`, infra); G0-GATE (`gate:infra`, infra) | G-API |
| ROS-CHANNELS | 11 | 45 |  | RUN-LOOP (`internal/agent/loop/runner.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| RTN-RUN | 11 | 27 |  | RTN-FIRE (`internal/routines/fire/fire.go`, code); RUN-LOOP (`internal/agent/loop/runner.go`, code); G0-GATE (`gate:infra`, infra) | RTN-TOOLS, G-API |
| RTN-SCHED-CLOUD | 11 | 43 |  | RTN-FIRE (`internal/routines/fire/fire.go`, code); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); PROV-LIFECYCLE (`internal/computer/lifecycle/manager.go`, code); G0-GATE (`gate:infra`, infra) | RTN-WEBHOOK, G-API |
| RUN-COMPUTER-MODE | 11 | 49 |  | RUN-LOOP (`internal/agent/loop/runner.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| RUN-PARK | 11 | 0 | yes | RUN-LOOP (`internal/agent/loop/runner.go`, code); G0-GATE (`gate:infra`, infra) | RUN-ASK, RUN-LOCALAPI, POL-CARDS, ROS-DELEGATE, G-API |
| RUN-TOOLS-FS | 11 | 49 |  | RUN-LOOP (`internal/agent/loop/runner.go`, code); CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| SKL-LOADER | 11 | 11 |  | DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); RUN-LOOP (`internal/agent/loop/runner.go`, code); G0-GATE (`gate:infra`, infra) | SKL-STORE, TCH-COMPILE, TCH-REPLAY, ROS-CREATE, HA-COMPANION, PLG-BUNDLE, G-API |
| UIF-FL-CHAT | 11 | 11 |  | UIF-FL-UI (`packages/hugo_ui/lib/src/components/`, code); G0-GATE (`gate:infra`, infra) | G-API, UIF-FL-SHELL, PKG-NATIVE |
| UIF-WEB-SHELL | 11 | 54 |  | UIF-WEB-UI (`apps/web/src/components/ui/`, code); G0-GATE (`gate:infra`, infra) | G-API, WEB-LOGIN, WEB-ROSTER, WEB-CHAT, WEB-APPROVAL-CARDS, WEB-BOT-PANEL, WEB-CREATE-BOT, WEB-LIVE-COMPUTER, WEB-TERMINAL-FILES, WEB-TEACH … |
| API-ACCOUNTS | 12 | 43 |  | DB-CORE (`db/migrations/0001_core.sql`, data); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-APPROVALS | 12 | 43 |  | DB-APPROVALS (`db/migrations/0004_approvals_audit.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-AUDIT | 12 | 47 |  | DB-APPROVALS (`db/migrations/0004_approvals_audit.sql`, data); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-BOTS | 12 | 38 |  | DB-BOTS (`db/migrations/0003_bots.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-CHANNELS | 12 | 43 |  | DB-BOTS (`db/migrations/0003_bots.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-COMPUTER-CTRL | 12 | 43 |  | CON-PORTS-CORE (`pkg/ports/remote.go`, contract); CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); G0-GATE (`gate:infra`, infra) | G-API |
| API-CONVERSATIONS | 12 | 43 |  | DB-BOTS (`db/migrations/0003_bots.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-ENTITLEMENTS | 12 | 27 |  | DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | API-COMPUTERS, G-API |
| API-MCP | 12 | 38 |  | DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-MEMORY | 12 | 43 |  | DB-BOTS (`db/migrations/0003_bots.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-PLATFORM | 12 | 47 |  | DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-PLUGINS | 12 | 43 |  | DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-POLICIES | 12 | 43 |  | DB-APPROVALS (`db/migrations/0004_approvals_audit.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-PUSH | 12 | 47 |  | DB-CORE (`db/migrations/0001_core.sql`, data); CON-PORTS-MISC (`pkg/ports/push.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-ROUTINES | 12 | 43 |  | DB-ROUTINES (`db/migrations/0005_routines.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-RUNS | 12 | 47 |  | DB-BOTS (`db/migrations/0003_bots.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-SIGNIN | 12 | 47 |  | DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-SKILLS | 12 | 43 |  | DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| API-TEACH | 12 | 47 |  | DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); CON-PORTS-CORE (`pkg/ports/remote.go`, contract); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| AUTH-APIKEYS | 12 | 20 |  | AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | AUTH-SCIM-USERS, INFER-PROXY, G-API |
| AUTH-DEVICE-CRED | 12 | 10 |  | AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); DB-DEVICES (`db/migrations/0002_devices_sync.sql`, data); G0-GATE (`gate:infra`, infra) | TUN-CLIENT, TUN-HUB, G-API, EXT-SHELL |
| AUTH-GRANT-SYNC | 12 | 14 |  | AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); AUTH-DIRECTORY (`internal/auth/directory/directory.go`, code); G0-GATE (`gate:infra`, infra) | AUTH-SCIM-GROUPS, SEED-CORE, G-API |
| AUTH-PROVIDER-API | 12 | 47 |  | AUTH-PROVIDER-STORE (`internal/auth/providers/store.go`, code); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| AUTH-START-CB | 12 | 10 |  | AUTH-DIRECTORY (`internal/auth/directory/directory.go`, code); AUTH-PROVIDER-STORE (`internal/auth/providers/store.go`, code); INF-CLOUD-SKELETON (`cmd/hugo-cloud/main.go`, infra); G0-GATE (`gate:infra`, infra) | AUTH-LOGIN-CHOOSER, SEED-CORE, G-API |
| BRW-SESSION | 12 | 3 |  | BOX-CHROME (`internal/box/chrome/chrome.go`, code); PROV-LIFECYCLE (`internal/computer/lifecycle/manager.go`, code); RUN-LOOP (`internal/agent/loop/runner.go`, code); G0-GATE (`gate:infra`, infra) | BRW-SNAPSHOT, BRW-LIVE, TCH-RECORDER, G-API |
| MCP-HTTP | 12 | 11 |  | MCP-REGISTRY (`internal/mcp/registry/config.go`, code); G0-GATE (`gate:infra`, infra) | MCP-OAUTH, G-API |
| MCP-PASTE | 12 | 38 |  | MCP-REGISTRY (`internal/mcp/registry/config.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| MCP-POLICY | 12 | 34 |  | MCP-REGISTRY (`internal/mcp/registry/config.go`, code); POL-ENGINE (`internal/policy/engine/engine.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| MCP-STDIO | 12 | 38 |  | MCP-REGISTRY (`internal/mcp/registry/config.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| MEM-STORE | 12 | 23 |  | DB-BOTS (`db/migrations/0003_bots.sql`, data); RUN-LOOP (`internal/agent/loop/runner.go`, code); POL-TAINT (`internal/policy/taint/taint.go`, code); G0-GATE (`gate:infra`, infra) | MEM-UPKEEP, HA-COMPANION, G-API |
| PLG-BUNDLE | 12 | 11 |  | SKL-LOADER (`internal/skills/loader/loader.go`, code); G0-GATE (`gate:infra`, infra) | PLG-INSTALL, G-API |
| POL-CARDS | 12 | 0 | yes | POL-ENGINE (`internal/policy/engine/engine.go`, code); RUN-PARK (`internal/agent/park/park.go`, code); G0-GATE (`gate:infra`, infra) | SKL-STORE, TCH-REPLAY, RTN-TOOLS, G-API |
| ROS-DELEGATE | 12 | 38 |  | RUN-PARK (`internal/agent/park/park.go`, code); POL-ENGINE (`internal/policy/engine/engine.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| RTN-WATCH | 12 | 34 |  | RTN-FIRE (`internal/routines/fire/fire.go`, code); MCP-REGISTRY (`internal/mcp/registry/config.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| RUN-ASK | 12 | 31 |  | RUN-PARK (`internal/agent/park/park.go`, code); INF-SECRETS (`scripts/secrets/manifest.yaml`, infra); G0-GATE (`gate:infra`, infra) | BRW-SIGNIN, MCP-EXTRAS, ROS-CREATE, G-API |
| RUN-LOCALAPI | 12 | 27 |  | RUN-LOOP (`internal/agent/loop/runner.go`, code); RUN-PARK (`internal/agent/park/park.go`, code); G0-GATE (`gate:infra`, infra) | RUN-PARITY, G-API, EXT-SHELL |
| SYNC-BLOBS | 12 | 31 |  | DB-DEVICES (`db/migrations/0002_devices_sync.sql`, data); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | RTN-WEBHOOK, PLG-REGISTRY-API, G-API |
| UIF-FL-SHELL | 12 | 11 |  | UIF-FL-DATA (`apps/hugo_app/lib/data/api_provider.dart`, code); UIF-FL-CHAT (`packages/hugo_chat/lib/src/message_list.dart`, code); G0-GATE (`gate:infra`, infra) | G-API, FL-LOGIN, FL-ROSTER, FL-CHAT, FL-APPROVAL-CARDS, FL-BOT-PANEL, FL-CREATE-BOT, FL-LIVE-COMPUTER, FL-TERMINAL-FILES, FL-TEACH … |
| API-COMPUTERS | 13 | 27 |  | DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); CON-PORTS-COMPUTER (`pkg/ports/computer.go`, contract); API-ENTITLEMENTS (`internal/cloud/entitlements/entitlements.go`, code); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| AUTH-LOGIN-CHOOSER | 13 | 36 |  | AUTH-START-CB (`internal/auth/web/start.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| AUTH-SCIM-USERS | 13 | 29 |  | AUTH-APIKEYS (`internal/auth/apikeys/keys.go`, code); AUTH-DIRECTORY (`internal/auth/directory/directory.go`, code); G0-GATE (`gate:infra`, infra) | AUTH-SCIM-GROUPS, G-API |
| BRW-LIVE | 13 | 29 |  | BRW-SESSION (`internal/browser/session/session.go`, code); BOX-SCREEN (`internal/box/screen/screen.go`, code); G0-GATE (`gate:infra`, infra) | BRW-SIGNIN, G-API |
| BRW-SNAPSHOT | 13 | 3 |  | BRW-SESSION (`internal/browser/session/session.go`, code); G0-GATE (`gate:infra`, infra) | BRW-ACTIONS, G-API |
| EXT-SHELL | 13 | 27 |  | RUN-LOCALAPI (`internal/bot/api/bots.go`, code); AUTH-DEVICE-CRED (`internal/auth/devices/link.go`, code); INF-WEB-WORKSPACE (`apps/web/vite.config.ts`, infra); G0-GATE (`gate:infra`, infra) | G-API, EXT-SEND, EXT-TAB, EXT-EXTRAS |
| INFER-PROXY | 13 | 20 |  | INFER-BIFROST (`internal/cloud/inference/upstream/bifrost.go`, code); AUTH-APIKEYS (`internal/auth/apikeys/keys.go`, code); G0-GATE (`gate:infra`, infra) | INFER-CREDITS, G-API |
| MCP-EXTRAS | 13 | 31 |  | MCP-REGISTRY (`internal/mcp/registry/config.go`, code); RUN-ASK (`internal/tools/ask/ask.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| MCP-OAUTH | 13 | 11 |  | MCP-HTTP (`internal/mcp/http/http.go`, code); G0-GATE (`gate:infra`, infra) | MCP-GATEWAY, G-API, EXT-EXTRAS |
| MEM-UPKEEP | 13 | 38 |  | MEM-STORE (`internal/memory/store/store.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| PKG-LINUX | 13 | 11 |  | UIF-SIDECAR (`apps/hugo_app/lib/platform/sidecar/supervisor.dart`, code); UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G0-GATE (`gate:infra`, infra) | G-API, PKG-UPDATE |
| PKG-MACOS | 13 | 11 |  | UIF-SIDECAR (`apps/hugo_app/lib/platform/sidecar/supervisor.dart`, code); UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G0-GATE (`gate:infra`, infra) | G-API, PKG-UPDATE |
| PKG-WINDOWS | 13 | 11 |  | UIF-SIDECAR (`apps/hugo_app/lib/platform/sidecar/supervisor.dart`, code); UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G0-GATE (`gate:infra`, infra) | G-API, PKG-UPDATE |
| RTN-TOOLS | 13 | 20 |  | RTN-RUN (`internal/routines/run/run.go`, code); POL-CARDS (`internal/policy/cards/await.go`, code); G0-GATE (`gate:infra`, infra) | ROS-CREATE, G-API |
| RTN-WEBHOOK | 13 | 36 |  | RTN-SCHED-CLOUD (`internal/routines/cloud/scheduler.go`, code); SYNC-BLOBS (`internal/cloud/blobs/handlers.go`, code); CON-PORTS-MISC (`pkg/ports/push.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| SEED-CORE | 13 | 10 |  | CON-SEED-FW (`internal/seed/seed.go`, contract); AUTH-GRANT-SYNC (`internal/authz/grants/sync.go`, code); AUTH-START-CB (`internal/auth/web/start.go`, code); DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); G0-GATE (`gate:infra`, infra) | SEED-BOTS, G-API |
| SKL-STORE | 13 | 0 | yes | SKL-LOADER (`internal/skills/loader/loader.go`, code); POL-CARDS (`internal/policy/cards/await.go`, code); G0-GATE (`gate:infra`, infra) | SKL-IMPORT, TCH-SESSION, PLG-INSTALL, G-API |
| TCH-RECORDER | 13 | 18 |  | BRW-SESSION (`internal/browser/session/session.go`, code); PROV-LIFECYCLE (`internal/computer/lifecycle/manager.go`, code); DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); G0-GATE (`gate:infra`, infra) | TCH-COMPILE, G-API |
| TUN-CLIENT | 13 | 10 |  | AUTH-DEVICE-CRED (`internal/auth/devices/link.go`, code); INF-HUGOD-SKELETON (`cmd/hugod/main.go`, infra); G0-GATE (`gate:infra`, infra) | SYNC-OUTBOX, SYNC-COMMANDS, RTN-SCHED-LOCAL, HA-COMPANION, G-API |
| TUN-HUB | 13 | 10 |  | AUTH-DEVICE-CRED (`internal/auth/devices/link.go`, code); INF-CLOUD-SKELETON (`cmd/hugo-cloud/main.go`, infra); G0-GATE (`gate:infra`, infra) | TUN-ROUTING, TUN-FORWARD, SYNC-INGEST, SYNC-COMMANDS, G-API |
| AUTH-SCIM-GROUPS | 14 | 29 |  | AUTH-SCIM-USERS (`internal/auth/scim/users/handlers.go`, code); AUTH-GRANT-SYNC (`internal/authz/grants/sync.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BRW-ACTIONS | 14 | 3 |  | BRW-SNAPSHOT (`internal/browser/snapshot/snapshot.go`, code); POL-KINDS (`internal/policy/kinds/kinds.go`, code); G0-GATE (`gate:infra`, infra) | BRW-EXTRACT, BRW-SIGNIN, BRW-SITEPOLICY, TCH-REPLAY, G-API, EXT-TAB |
| HA-COMPANION | 14 | 10 |  | HA-LEASE (`internal/cloud/lease/lease.go`, code); BOX-IMAGE (`images/computer/Dockerfile`, code); TUN-CLIENT (`internal/tunnel/client/client.go`, code); MEM-STORE (`internal/memory/store/store.go`, code); SKL-LOADER (`internal/skills/loader/loader.go`, code); G0-GATE (`gate:infra`, infra) | HA-PLACEMENT, G-API |
| INFER-CREDITS | 14 | 20 |  | INFER-PROXY (`internal/cloud/inference/proxy/catalog.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| MCP-GATEWAY | 14 | 11 |  | MCP-OAUTH (`internal/mcp/oauth/flow.go`, code); DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| PKG-UPDATE | 14 | 11 |  | PKG-MACOS (`apps/hugo_app/packaging/macos/build.sh`, code); PKG-WINDOWS (`apps/hugo_app/packaging/windows/build.sh`, code); PKG-LINUX (`apps/hugo_app/packaging/linux/build.sh`, code); G0-GATE (`gate:infra`, infra) | G-API |
| PLG-INSTALL | 14 | 0 | yes | PLG-BUNDLE (`internal/plugins/bundle/bundle.go`, code); MCP-REGISTRY (`internal/mcp/registry/config.go`, code); SKL-STORE (`internal/skills/store/store.go`, code); RTN-FIRE (`internal/routines/fire/fire.go`, code); G0-GATE (`gate:infra`, infra) | PLG-CLI, PLG-REGISTRY-API, PLG-FIRSTPARTY, G-API |
| ROS-CREATE | 14 | 20 |  | RUN-ASK (`internal/tools/ask/ask.go`, code); RTN-TOOLS (`internal/routines/tools/tools.go`, code); SKL-LOADER (`internal/skills/loader/loader.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| SEED-BOTS | 14 | 10 |  | SEED-CORE (`seed/manifests/010-plans.yaml`, data); DB-BOTS (`db/migrations/0003_bots.sql`, data); DB-ROUTINES (`db/migrations/0005_routines.sql`, data); DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); G0-GATE (`gate:infra`, infra) | SEED-OPS, G-API |
| SKL-IMPORT | 14 | 20 |  | SKL-STORE (`internal/skills/store/store.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| SYNC-COMMANDS | 14 | 14 |  | DB-DEVICES (`db/migrations/0002_devices_sync.sql`, data); TUN-HUB (`internal/tunnel/hub/hub.go`, code); TUN-CLIENT (`internal/tunnel/client/client.go`, code); G0-GATE (`gate:infra`, infra) | SYNC-CONFLICT, API-OFFLINE, G-API |
| SYNC-INGEST | 14 | 10 |  | DB-DEVICES (`db/migrations/0002_devices_sync.sql`, data); DB-BOTS (`db/migrations/0003_bots.sql`, data); DB-APPROVALS (`db/migrations/0004_approvals_audit.sql`, data); TUN-HUB (`internal/tunnel/hub/hub.go`, code); CON-EVENTS (`api/asyncapi/events.v1.yaml`, contract); G0-GATE (`gate:infra`, infra) | SYNC-CONFLICT, API-EVENTS, HA-PLACEMENT, G-API |
| SYNC-OUTBOX | 14 | 18 |  | RUN-EVENTS (`internal/bot/eventlog/log.go`, code); TUN-CLIENT (`internal/tunnel/client/client.go`, code); G0-GATE (`gate:infra`, infra) | RTN-SCHED-LOCAL, G-API |
| TCH-COMPILE | 14 | 18 |  | TCH-RECORDER (`internal/teach/recorder/recorder.go`, code); SKL-LOADER (`internal/skills/loader/loader.go`, code); G0-GATE (`gate:infra`, infra) | TCH-SESSION, G-API, EXT-EXTRAS |
| TUN-ROUTING | 14 | 11 |  | TUN-HUB (`internal/tunnel/hub/hub.go`, code); G0-GATE (`gate:infra`, infra) | TUN-FORWARD, G-API |
| API-EVENTS | 15 | 10 |  | SYNC-INGEST (`internal/sync/ingest/ingest.go`, code); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BRW-EXTRACT | 15 | 14 |  | BRW-ACTIONS (`internal/browser/actions/actions.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BRW-SIGNIN | 15 | 18 |  | BRW-LIVE (`internal/browser/live/screencast.go`, code); RUN-ASK (`internal/tools/ask/ask.go`, code); BRW-ACTIONS (`internal/browser/actions/actions.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| BRW-SITEPOLICY | 15 | 18 |  | BRW-ACTIONS (`internal/browser/actions/actions.go`, code); POL-ENGINE (`internal/policy/engine/engine.go`, code); G0-GATE (`gate:infra`, infra) | G-API, EXT-TAB |
| HA-PLACEMENT | 15 | 10 |  | HA-COMPANION (`internal/bot/companion/link.go`, code); SYNC-INGEST (`internal/sync/ingest/ingest.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| PLG-CLI | 15 | 9 |  | PLG-INSTALL (`internal/plugins/install/sign.go`, code); RUN-CLI (`cmd/hugo/main.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| PLG-REGISTRY-API | 15 | 0 | yes | PLG-INSTALL (`internal/plugins/install/sign.go`, code); DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); SYNC-BLOBS (`internal/cloud/blobs/handlers.go`, code); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| RTN-SCHED-LOCAL | 15 | 18 |  | RTN-FIRE (`internal/routines/fire/fire.go`, code); TUN-CLIENT (`internal/tunnel/client/client.go`, code); SYNC-OUTBOX (`internal/sync/outbox/outbox.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| SEED-OPS | 15 | 10 |  | SEED-BOTS (`seed/manifests/110-bots.yaml`, data); DB-APPROVALS (`db/migrations/0004_approvals_audit.sql`, data); DB-BILLING (`db/migrations/0008_billing.sql`, data); DB-DEVICES (`db/migrations/0002_devices_sync.sql`, data); G0-GATE (`gate:infra`, infra) | G-SEED, G-API |
| SYNC-CONFLICT | 15 | 14 |  | SYNC-INGEST (`internal/sync/ingest/ingest.go`, code); SYNC-COMMANDS (`internal/sync/commands/queue.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| TCH-REPLAY | 15 | 3 |  | SKL-LOADER (`internal/skills/loader/loader.go`, code); BRW-ACTIONS (`internal/browser/actions/actions.go`, code); POL-CARDS (`internal/policy/cards/await.go`, code); G0-GATE (`gate:infra`, infra) | TCH-SESSION, PLG-FIRSTPARTY, G-API |
| TUN-FORWARD | 15 | 11 |  | TUN-HUB (`internal/tunnel/hub/hub.go`, code); TUN-ROUTING (`internal/tunnel/routing/registry.go`, code); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); G0-GATE (`gate:infra`, infra) | RUN-PARITY, API-OFFLINE, G-API |
| API-OFFLINE | 16 | 11 |  | TUN-FORWARD (`internal/tunnel/forward/forward.go`, code); SYNC-COMMANDS (`internal/sync/commands/queue.go`, code); CON-PORTS-MISC (`pkg/ports/push.go`, contract); G0-GATE (`gate:infra`, infra) | G-API |
| G-SEED | 16 | 10 |  | SEED-OPS (`seed/manifests/210-devices.yaml`, data); G0-GATE (`gate:infra`, infra) | G-API |
| PLG-FIRSTPARTY | 16 | 3 |  | PLG-INSTALL (`internal/plugins/install/sign.go`, code); TCH-REPLAY (`internal/teach/replay/runner.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| TCH-SESSION | 16 | 7 |  | TCH-COMPILE (`internal/teach/compile/normalize.go`, code); TCH-REPLAY (`internal/teach/replay/runner.go`, code); SKL-STORE (`internal/skills/store/store.go`, code); G0-GATE (`gate:infra`, infra) | G-API |
| G-API | 17 | 0 | yes | G-SEED (`scripts/gates/gseed.sh`, data); DB-CORE (`db/migrations/0001_core.sql`, data); DB-DEVICES (`db/migrations/0002_devices_sync.sql`, data); DB-BOTS (`db/migrations/0003_bots.sql`, data); DB-APPROVALS (`db/migrations/0004_approvals_audit.sql`, data); DB-ROUTINES (`db/migrations/0005_routines.sql`, data); DB-MCP-SKILLS (`db/migrations/0006_mcp_skills_plugins.sql`, data); DB-COMPUTERS (`db/migrations/0007_computers_plans.sql`, data); DB-BILLING (`db/migrations/0008_billing.sql`, data); AUTH-CASBIN-MODEL (`config/casbin/model.conf`, code); AUTH-ENFORCER (`internal/authz/enforcer/enforcer.go`, code); AUTH-MATRIX-TEST (`internal/authz/matrix/gen.go`, code); AUTH-XAUTHZ-LINT (`scripts/openapi/authz/lint.go`, code); AUTH-SSOKIT-DEP (`internal/auth/kit/kit.go`, code); … 140 more (see graph.json) | RUN-PARITY, FL-LOGIN, WEB-LOGIN, FL-ROSTER, WEB-ROSTER, FL-CHAT, WEB-CHAT, FL-APPROVAL-CARDS, WEB-APPROVAL-CARDS, FL-BOT-PANEL … |
| EXT-EXTRAS | 18 | 5 |  | EXT-SHELL (`apps/extension/wxt.config.ts`, code); TCH-COMPILE (`internal/teach/compile/normalize.go`, code); MCP-OAUTH (`internal/mcp/oauth/flow.go`, code); G-API (`gate:api`, infra) | G-VERIFY |
| EXT-SEND | 18 | 5 |  | EXT-SHELL (`apps/extension/wxt.config.ts`, code); UIF-WEB-UI (`apps/web/src/components/ui/`, code); G-API (`gate:api`, infra) | G-VERIFY |
| EXT-TAB | 18 | 0 | yes | EXT-SHELL (`apps/extension/wxt.config.ts`, code); BRW-ACTIONS (`internal/browser/actions/actions.go`, code); BRW-SITEPOLICY (`internal/browser/sitepolicy/policy.go`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-ACCOUNT-SETTINGS | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-APPROVAL-CARDS | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-APPROVALS-INBOX | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-AUDIT | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-BOT-PANEL | 18 | 0 | yes | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-CHANNELS | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-CHAT | 18 | 0 | yes | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-COMPANIONS | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-CREATE-BOT | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-DEVICE-LINK | 18 | 12 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-DEVICES | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-HEALTH | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-LIVE-COMPUTER | 18 | 0 | yes | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-LOGIN | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-MCP-SERVERS | 18 | 0 | yes | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-MEMORY | 18 | 9 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-MODELS | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-PLUGINS | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-ROSTER | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-ROUTINES | 18 | 0 | yes | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-SKILLS | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-TEACH | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| FL-TERMINAL-FILES | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| MOB-NATIVE | 18 | 0 | yes | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| MOB-PUSH | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); CON-PORTS-MISC (`pkg/ports/push.go`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| PKG-NATIVE | 18 | 5 |  | UIF-FL-SHELL (`apps/hugo_app/lib/app/router.dart`, code); UIF-FL-CHAT (`packages/hugo_chat/lib/src/message_list.dart`, code); G-API (`gate:api`, infra) | G-VERIFY |
| RUN-PARITY | 18 | 9 |  | RUN-LOCALAPI (`internal/bot/api/bots.go`, code); TUN-FORWARD (`internal/tunnel/forward/forward.go`, code); G-API (`scripts/gates/gapi.sh`, code) | G-VERIFY |
| VER-A11Y-VISUAL | 18 | 9 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-DEPLOY-DRILLS | 18 | 5 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-DOCS | 18 | 5 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-E2E-CORE | 18 | 0 | yes | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-E2E-FAILOVER | 18 | 5 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-FL-INTEG | 18 | 5 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-INJECTION | 18 | 5 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-ISOLATION | 18 | 9 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-LOAD | 18 | 5 |  | CON-TESTPLAN (`tests/plan/runner/matrix.yaml`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| VER-PW-JOURNEYS | 18 | 5 |  | CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-ACCOUNT-SETTINGS | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-APPROVAL-CARDS | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-APPROVALS-INBOX | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-AUDIT | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-BILLING | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-BOT-PANEL | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-CHANNELS | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-CHAT | 18 | 0 | yes | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-COMPANIONS | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-CREATE-BOT | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-DEVICE-LINK | 18 | 12 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-DEVICES | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-HEALTH | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-LIVE-COMPUTER | 18 | 0 | yes | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-LOGIN | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-MCP-SERVERS | 18 | 0 | yes | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-MEMORY | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-MODELS | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-OPERATOR | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-ORG-MEMBERS | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-PLAN-LIMITS | 18 | 9 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-PLUGINS | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-POLICIES | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-PUBLISHER | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-ROSTER | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-ROUTINES | 18 | 0 | yes | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-SKILLS | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-SSO-PROVIDERS | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-TEACH | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| WEB-TERMINAL-FILES | 18 | 5 |  | UIF-WEB-SHELL (`apps/web/src/app/router.tsx`, code); CON-VERIFY-HARNESS (`tests/playwright/playwright.config.ts`, contract); G-API (`gate:api`, infra) | G-VERIFY |
| G-VERIFY | 19 | 0 | yes | RUN-PARITY (`tests/parity/parity_test.go`, code); FL-LOGIN (`apps/hugo_app/lib/features/login/screen.dart`, code); WEB-LOGIN (`apps/web/src/routes/login/route.tsx`, code); FL-ROSTER (`apps/hugo_app/lib/features/roster/screen.dart`, code); WEB-ROSTER (`apps/web/src/routes/roster/route.tsx`, code); FL-CHAT (`apps/hugo_app/lib/features/chat/screen.dart`, code); WEB-CHAT (`apps/web/src/routes/chat/route.tsx`, code); FL-APPROVAL-CARDS (`apps/hugo_app/lib/features/approval_cards/screen.dart`, code); WEB-APPROVAL-CARDS (`apps/web/src/routes/approval-cards/route.tsx`, code); FL-BOT-PANEL (`apps/hugo_app/lib/features/bot_panel/screen.dart`, code); WEB-BOT-PANEL (`apps/web/src/routes/bot-panel/route.tsx`, code); FL-CREATE-BOT (`apps/hugo_app/lib/features/create_bot/screen.dart`, code); WEB-CREATE-BOT (`apps/web/src/routes/create-bot/route.tsx`, code); FL-LIVE-COMPUTER (`apps/hugo_app/lib/features/live_computer/screen.dart`, code); … 57 more (see graph.json) |  |
