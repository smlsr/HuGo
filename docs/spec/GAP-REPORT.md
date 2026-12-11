# GAP REPORT

Found while reconciling the design with the build rules. The living copy (`docs/spec/GAP-REPORT.md`) is where build-time gaps and bugs are appended.

| id | severity | what is missing or broken | evidence | resolution | lands in |
| --- | --- | --- | --- | --- | --- |
| G-001 | blocker | ssokit module not attached and not reachable from the workspace; AUTH-TENANCY method names are from the skill's description, not from the kit's source | no attachment; repo search returned nothing | decide: owner supplies the kit before AUTH-SSOKIT-DEP | AUTH-SSOKIT-DEP, AUTH-DIRECTORY, AUTH-PROVIDER-STORE |
| G-002 | major | Repo owner/name and Go module path unknown | not stated anywhere | resolved (D-001): GitHub repo `smlsr/HuGo`, Go module `github.com/hugo-ai/hugo` | INF-REPO |
| G-003 | major | DESIGN.md used `/v1` paths while the versioning standard uses `/api/v1` | DESIGN §8 vs skill §14 V3 | decide: `/api/v1` everywhere (C-1) | CON-CODEGEN, all API tickets |
| G-004 | major | DESIGN.md left the telemetry backend open; the owner rules out Datadog | DESIGN §19; build-pack request | decide: OTel collector → Google Cloud exporters only | INF-TF-OTEL, OBS-DASH |
| G-005 | major | No install automation existed in the design | DESIGN §20 lists Terraform only as an epic | add | INF-GCP-BOOTSTRAP, INF-TF-*, INF-HELM, INF-DEPLOY, INF-SECRETS |
| G-006 | major | No CI design; deploys implied per merge | DESIGN §19 'Release' | add: CICD.md | INF-CI-LOCAL, INF-CI-CLOUD, INF-CI-SLOW, INF-IMAGES, INF-DEPLOY, INF-RELEASE |
| G-007 | major | No demo seed defined | DESIGN §19 mentions a seeded project in one line | add: SEED.md | CON-SEED-FW, SEED-CORE, SEED-BOTS, SEED-OPS, G-SEED |
| G-008 | major | No verification on the running stack; tests listed by layer only | DESIGN §19 testing table | add: VERIFICATION.md, test plan folder | CON-VERIFY-HARNESS, CON-TESTPLAN, VER-* |
| G-009 | major | Authorization described as Casbin roles in one paragraph; no matrix | DESIGN §8 Authorization | add: generated matrix and policy.csv | AUTH-CASBIN-MODEL, AUTH-MATRIX-TEST |
| G-010 | major | Fleet prober, healthshim and /health page not in the design's plan | DESIGN §19 lists endpoints only | add per VERSIONING.md | INF-HEALTHSHIM, INF-FLEET, FL-HEALTH, WEB-HEALTH, VER-DEPLOY-DRILLS |
| G-011 | major | Vertex model enablement can need a terms acceptance the API may refuse for partner models | GCP Model Garden behaviour | decide: record `needs_terms`, never block the install | INF-TF-VERTEX |
| G-012 | major | Bifrost virtual-key header and governance endpoints unverified | DESIGN §5 note | decide: config keys; verify at ticket start | INFER-BIFROST |
| G-013 | major | E2B endpoint paths and port-host format unverified | DESIGN §9 note | resolved for doubles (D-019, FIXTURES.md): `/fake/providers/e2b/sandboxes` defines the canonical tested REST shape (`POST/GET /sandboxes`, `GET/DELETE /sandboxes/{id}`, `POST /sandboxes/{id}/{pause,resume,connect,timeout}`, `domain` + `portHostFormat: "{port}-{sandboxID}.e2b.localtest.me"`, `?ratelimit=N` -> HTTP 429 + `Retry-After`); `PROV-E2B` verifies against live E2B reference if needed | PROV-E2B, INF-FAKES-PROVIDERS |
| G-014 | major | Subscription-backed agent CLIs depend on provider terms | DESIGN §5 | decide: per-provider flag, off by default | ENG-ACP |
| G-015 | major | Reselling inference needs upstream terms, tax handling and abuse controls | DESIGN §20 risks | defer the legal part; build the metering | INFER-PROXY, INFER-CREDITS |
| G-016 | minor | Billing provider not chosen | DESIGN leaves it open | decide: `ports.Billing` with a fake (A-06) | INFER-CREDITS |
| G-017 | minor | End-to-end encrypted mode, paid plugins, voice calls, SAML, chat bridges, extra providers | DESIGN §6, §13, §17, §18 | defer (00-FREEZE Deferred) | none |
| G-018 | minor | Heartbeat agents in fleet rollups undefined | skill §14 V10 item 6 | decide: excluded (D-V6) | INF-FLEET |
| G-019 | minor | Design's 674-ticket estimate vs. this pack's 275 | DESIGN §20 | decide: 275 tickets at the cap cover the scope; split by CR when a ticket would exceed 16 h | all |
| G-020 | minor | Local CI and Playwright could not be executed in the pack workspace (no product code yet); OpenAPI linted by the pack's own checks, not redocly | pack build environment | decide: CON-OPENAPI-SYNC installs redocly/oasdiff in the repo | CON-OPENAPI-SYNC |
| G-021 | minor | Root `.gitignore` does not yet ignore generated `config/local.env` or `.local/` (used by `make up` and `INF-COMPOSE-OTEL`), and root `.gitignore` is outside `INF-COMPOSE-CORE`'s lock folder | `.gitignore` only ignores `.env` and `/RESULT.json` | resolved: added `/config/local.env` and `/.local/` to root `.gitignore` | INF-SECRETS |
| G-022 | minor | Root `.gitignore` does not yet ignore root `node_modules/` created by pnpm workspaces (while `apps/web/.gitignore` ignores `apps/web/node_modules/` and `apps/web/dist/`), and root `.gitignore` is outside `INF-WEB-WORKSPACE`'s lock folder | `pnpm install` creates `/node_modules/.pnpm` at workspace root | follow-up: add `/node_modules/` to root `.gitignore` alongside `G-021` in a repo hygiene CR or `INF-SECRETS` | INF-SECRETS |
