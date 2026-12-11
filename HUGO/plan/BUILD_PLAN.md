# BUILD PLAN — the runbook

## The numbers

- 275 tickets · 2607 person-hours · 2636 agent-hours
- 18 concurrent agents, continuous merge: **206 agent-clock hours** (8.6 days if agents run around the clock, 22.9 supervised 9-hour days)
- Critical path 178 h · peak agents 18 · 85 steps

## How to run it

1. **Trigger = a merge.** There are no merge windows. When any PR merges, run `python3 HUGO/tools/next.py --merged <ids> --running <ids>` (or read the Tracker in `plan/BUILD_MAP.html`) and start every ticket it lists, up to the agent cap.
2. **One ticket = one agent = one branch = one PR.** Start prompt: `Implement <TEMP_ID>`. The agent finds the ticket in `HUGO/tickets/HUGO_TICKETS.json`, checks its blockers are merged, and stops without code if one is not.
3. **Before a PR opens:** `make ci-local` green, the ticket's Verify step run on `make up && make seed`, spec/docs/seed updated (or the Spec-Impact trailer), RESULT.json written.
4. **Merging:** the cloud fast path (`fast-required`) is the only required check; green PRs go through the merge queue. Append-only shared files conflict by addition: keep both sides.
5. **Deploys are separate.** Nothing here deploys. Deploy when you want: `make deploy ENV=dev REL=<build|hash|version|latest>`.
6. **Releases are groups of tickets.** `make release-status` shows R0…R5; `make release-cut R=<n>` when a group is complete.
7. **A gate ticket is a ticket.** Its agent runs the gate script and attaches the evidence file. If red, follow the if-red action; do not start tickets behind it.

## Gates

| Gate | Ticket | Check | If red |
| --- | --- | --- | --- |
| G0 Infra | G0-GATE (step at D3 13:00) | `scripts/gates/g0.sh` | fix the red row named in gates/G0.json; its owner ticket is listed in docs/gates/G0.md; nothing in services starts until green |
| G-SEED | G-SEED (step at D7 03:00) | `scripts/gates/gseed.sh` | add the missing manifest named by seed_coverage.py; rerun |
| G-API | G-API (step at D7 09:00) | `scripts/gates/gapi.sh` | implement or fix the operationId named; screens do not start until green |
| G-VERIFY | G-VERIFY (step at D9 07:00) | `scripts/gates/gverify.sh` | open the case in verification/report.html; fix under a CR; rerun the area with make verify AREA= |

## Day 0

1. Create the repo; set `HUGO_REPO`/`HUGO_MODULE` in `HUGO/tools/layout.py` if they differ and rerun `python3 HUGO/tools/make_all.py`.
2. `bash HUGO/bootstrap.sh` (installs Cursor rules, AGENTS.md, CLAUDE.md, seeds `docs/spec/`, `api/openapi/`, `db/migrations/`, `config/casbin/`, `tests/plan/`, `install/`, `examples/`, `VERSION`). Commit.
3. Copy `ssokit` unchanged into `HUGO/reference/ssokit/` (it was not attached to the pack) and run `go test ./...` there.
4. Import `HUGO/JIRA_IMPORT.json` (namespace `hugo-r1`).
5. GCP: run `install/gcp/bootstrap.sh --project <id> --region <region> --repo <owner/name>` once.
6. Tell the Cursor project: *Read `HUGO/plan/ORCHESTRATE.md` and run the build.*

## Every step

Times are agent-clock hours from the start (D1 00:00), 24-hour clock. `green ≈` is the planned merge time.

### Step 1 — D1 00:00
- Start **INF-REPO** on agent 1 (M, green ≈ D1 07:00, critical) — unblocked by start; locks `make/core/`
- Running after this step: 1 · free agents: 17

### Step 2 — D1 07:00
- Merge: INF-REPO
- Start **CON-PORTS-CORE** on agent 1 (L, green ≈ D1 18:00) — unblocked by INF-REPO; locks `pkg/ports/core/`
- Start **INF-VERSION** on agent 2 (M, green ≈ D1 14:00, critical) — unblocked by INF-REPO; locks `scripts/buildinfo/`
- Start **INF-COMPOSE-CORE** on agent 3 (L, green ≈ D1 18:00) — unblocked by INF-REPO; locks `deploy/compose/core/`
- Start **INF-GCP-BOOTSTRAP** on agent 4 (M, green ≈ D1 14:00) — unblocked by INF-REPO; locks `install/gcp/`
- Start **CON-CODEGEN** on agent 5 (L, green ≈ D1 18:00) — unblocked by INF-REPO; locks `api/gen/`
- Start **INF-CI-LOCAL** on agent 6 (L, green ≈ D1 18:00) — unblocked by INF-REPO; locks `scripts/ci/`
- Start **CON-PORTS-COMPUTER** on agent 7 (L, green ≈ D1 18:00) — unblocked by INF-REPO; locks `pkg/ports/computer/`
- Start **CON-PORTS-ENGINE** on agent 8 (M, green ≈ D1 14:00) — unblocked by INF-REPO; locks `pkg/ports/engine/`
- Start **CON-PORTS-MISC** on agent 9 (M, green ≈ D1 14:00) — unblocked by INF-REPO; locks `pkg/ports/misc/`
- Start **CON-PORTS-MCP** on agent 10 (M, green ≈ D1 14:00) — unblocked by INF-REPO; locks `pkg/ports/mcp/`
- Running after this step: 10 · free agents: 8

### Step 3 — D1 14:00
- Merge: CON-PORTS-ENGINE, CON-PORTS-MCP, CON-PORTS-MISC, INF-GCP-BOOTSTRAP, INF-VERSION
- Start **INF-BUILDINFO-GO** on agent 2 (M, green ≈ D1 21:00, critical) — unblocked by INF-VERSION; locks `internal/buildinfo/`
- Start **INF-TF-FOUNDATION** on agent 4 (L, green ≈ D2 01:00) — unblocked by INF-GCP-BOOTSTRAP; locks `deploy/terraform/modules/foundation/`
- Start **INF-WEB-WORKSPACE** on agent 8 (M, green ≈ D1 21:00) — unblocked by INF-VERSION; locks `apps/web/build/`
- Start **INF-FLUTTER-WORKSPACE** on agent 9 (M, green ≈ D1 21:00) — unblocked by INF-VERSION; locks `apps/hugo_app/build/`
- Running after this step: 9 · free agents: 9

### Step 4 — D1 18:00
- Merge: CON-CODEGEN, CON-PORTS-COMPUTER, CON-PORTS-CORE, INF-CI-LOCAL, INF-COMPOSE-CORE
- Start **INF-SECRETS** on agent 1 (M, green ≈ D2 01:00) — unblocked by CON-PORTS-CORE; locks `scripts/secrets/`
- Start **INF-CI-CLOUD** on agent 3 (L, green ≈ D2 05:00) — unblocked by INF-CI-LOCAL; locks `.github/workflows/fast.yml`
- Start **CON-EVENTS** on agent 5 (M, green ≈ D2 01:00) — unblocked by CON-CODEGEN; locks `api/asyncapi/`
- Start **CON-SPEC-SYNC** on agent 6 (M, green ≈ D2 01:00) — unblocked by INF-CI-LOCAL; locks `scripts/specsync/`
- Running after this step: 8 · free agents: 10

### Step 5 — D1 21:00
- Merge: INF-BUILDINFO-GO, INF-FLUTTER-WORKSPACE, INF-WEB-WORKSPACE
- Start **INF-MAKE-BUILD** on agent 2 (M, green ≈ D2 04:00, critical) — unblocked by INF-BUILDINFO-GO; locks `make/build/`
- Start **INF-MIGRATE** on agent 7 (M, green ≈ D2 04:00) — unblocked by INF-BUILDINFO-GO; locks `internal/store/migrate/`
- Start **INF-FAKES-LLM** on agent 8 (M, green ≈ D2 04:00) — unblocked by INF-BUILDINFO-GO; locks `cmd/hugo-fakes/llm/`
- Start **INF-HEALTHSHIM** on agent 9 (M, green ≈ D2 04:00) — unblocked by INF-BUILDINFO-GO; locks `cmd/hugo-healthshim/`
- Start **INF-TELEMETRY-GO** on agent 10 (M, green ≈ D2 04:00) — unblocked by INF-BUILDINFO-GO; locks `internal/telemetry/`
- Start **CON-HTTPX** on agent 11 (M, green ≈ D2 04:00) — unblocked by INF-BUILDINFO-GO; locks `internal/httpx/`
- Start **INF-TOKENS** on agent 12 (M, green ≈ D2 04:00) — unblocked by INF-BUILDINFO-GO; locks `cmd/hugo/dev/`
- Running after this step: 12 · free agents: 6

### Step 6 — D2 01:00
- Merge: CON-EVENTS, CON-SPEC-SYNC, INF-SECRETS, INF-TF-FOUNDATION
- Start **INF-TF-GKE** on agent 1 (M, green ≈ D2 08:00) — unblocked by INF-TF-FOUNDATION; locks `deploy/terraform/modules/gke/`
- Start **INF-TF-DATA** on agent 4 (L, green ≈ D2 12:00) — unblocked by INF-TF-FOUNDATION, INF-SECRETS; locks `deploy/terraform/modules/data/`
- Running after this step: 10 · free agents: 8

### Step 7 — D2 04:00
- Merge: CON-HTTPX, INF-FAKES-LLM, INF-HEALTHSHIM, INF-MAKE-BUILD, INF-MIGRATE, INF-TELEMETRY-GO, INF-TOKENS
- Start **INF-IMAGES** on agent 2 (L, green ≈ D2 15:00, critical) — unblocked by INF-MAKE-BUILD; locks `scripts/release/`
- Start **INF-COMPOSE-BIFROST** on agent 5 (M, green ≈ D2 11:00) — unblocked by INF-HEALTHSHIM, INF-FAKES-LLM; locks `deploy/compose/bifrost/`
- Start **INF-COMPOSE-OTEL** on agent 6 (M, green ≈ D2 11:00) — unblocked by INF-HEALTHSHIM; locks `deploy/compose/otel/`
- Start **INF-FAKES-IDP** on agent 7 (M, green ≈ D2 11:00) — unblocked by INF-FAKES-LLM; locks `cmd/hugo-fakes/idp/`
- Start **INF-CLOUD-SKELETON** on agent 8 (L, green ≈ D2 15:00) — unblocked by CON-HTTPX, INF-TELEMETRY-GO, INF-MIGRATE; locks `cmd/hugo-cloud/`
- Start **INF-FAKES-PROVIDERS** on agent 9 (L, green ≈ D2 15:00) — unblocked by INF-FAKES-LLM; locks `cmd/hugo-fakes/providers/`
- Start **INF-HUGOD-SKELETON** on agent 10 (L, green ≈ D2 15:00) — unblocked by CON-HTTPX, INF-TELEMETRY-GO, INF-MIGRATE; locks `cmd/hugod/`
- Start **CON-OPENAPI-SYNC** on agent 11 (L, green ≈ D2 15:00) — unblocked by CON-HTTPX; locks `scripts/openapi/`
- Start **CON-SEED-FW** on agent 12 (L, green ≈ D2 15:00) — unblocked by INF-MIGRATE; locks `internal/seed/`
- Start **INF-FAKES-MCP** on agent 13 (M, green ≈ D2 11:00) — unblocked by INF-FAKES-LLM; locks `cmd/hugo-fakes/mcp/`
- Start **INF-READY** on agent 14 (M, green ≈ D2 11:00) — unblocked by INF-MIGRATE, INF-TOKENS; locks `scripts/ready/`
- Running after this step: 14 · free agents: 4

### Step 8 — D2 05:00
- Merge: INF-CI-CLOUD
- Start **INF-CI-SLOW** on agent 3 (M, green ≈ D2 12:00) — unblocked by INF-CI-CLOUD; locks `.github/workflows/slow-full.yml`
- Running after this step: 14 · free agents: 4

### Step 9 — D2 08:00
- Merge: INF-TF-GKE
- Start **INF-TF-EDGE** on agent 1 (L, green ≈ D2 19:00) — unblocked by INF-TF-GKE; locks `deploy/terraform/modules/edge/`
- Running after this step: 14 · free agents: 4

### Step 10 — D2 11:00
- Merge: INF-COMPOSE-BIFROST, INF-COMPOSE-OTEL, INF-FAKES-IDP, INF-FAKES-MCP, INF-READY
- Start **CON-VERIFY-HARNESS** on agent 5 (L, green ≈ D2 22:00) — unblocked by INF-FAKES-IDP; locks `tests/harness/`
- Start **INF-TF-VERTEX** on agent 6 (L, green ≈ D2 22:00) — unblocked by INF-COMPOSE-BIFROST; locks `deploy/terraform/modules/vertex/`
- Start **INF-TF-OTEL** on agent 7 (M, green ≈ D2 18:00) — unblocked by INF-COMPOSE-OTEL; locks `deploy/helm/hugo/otel/`
- Running after this step: 12 · free agents: 6

### Step 11 — D2 12:00
- Merge: INF-CI-SLOW, INF-TF-DATA
- Running after this step: 10 · free agents: 8

### Step 12 — D2 15:00
- Merge: CON-OPENAPI-SYNC, CON-SEED-FW, INF-CLOUD-SKELETON, INF-FAKES-PROVIDERS, INF-HUGOD-SKELETON, INF-IMAGES
- Start **INF-HELM** on agent 2 (L, green ≈ D3 02:00, critical) — unblocked by INF-IMAGES; locks `deploy/helm/hugo/core/`
- Start **INF-FLEET** on agent 3 (L, green ≈ D3 02:00) — unblocked by INF-CLOUD-SKELETON; locks `internal/cloud/fleet/`
- Start **INF-RELEASE** on agent 4 (M, green ≈ D2 22:00) — unblocked by INF-IMAGES; locks `releases/`
- Running after this step: 7 · free agents: 11

### Step 13 — D2 18:00
- Merge: INF-TF-OTEL
- Running after this step: 6 · free agents: 12

### Step 14 — D2 19:00
- Merge: INF-TF-EDGE
- Running after this step: 5 · free agents: 13

### Step 15 — D2 22:00
- Merge: CON-VERIFY-HARNESS, INF-RELEASE, INF-TF-VERTEX
- Start **CON-TESTPLAN** on agent 1 (M, green ≈ D3 05:00) — unblocked by CON-VERIFY-HARNESS; locks `tests/plan/runner/`
- Running after this step: 3 · free agents: 15

### Step 16 — D3 02:00
- Merge: INF-FLEET, INF-HELM
- Start **INF-DEPLOY** on agent 2 (L, green ≈ D3 13:00, critical) — unblocked by INF-HELM; locks `scripts/deploy/`
- Running after this step: 2 · free agents: 16

### Step 17 — D3 05:00
- Merge: CON-TESTPLAN
- Running after this step: 1 · free agents: 17

### Step 18 — D3 13:00
- Merge: INF-DEPLOY
- Start **G0-GATE** on agent 1 (M, green ≈ D3 20:00, critical) — unblocked by INF-DEPLOY; locks `scripts/gates/g0/`
- Running after this step: 1 · free agents: 17

### Step 19 — D3 20:00
- Merge: G0-GATE → **gate G0 Infra passes; run its check**
- Start **RUN-CONTEXT** on agent 1 (L, green ≈ D4 07:00, critical) — unblocked by G0-GATE; locks `internal/agent/contextasm/`
- Start **BOX-IMAGE** on agent 2 (L, green ≈ D4 07:00) — unblocked by G0-GATE; locks `images/computer/`
- Start **RUN-EVENTS** on agent 3 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/bot/eventlog/`
- Start **ENG-CATALOG** on agent 4 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/engine/registry/`
- Start **DB-CORE** on agent 5 (L, green ≈ D4 07:00) — unblocked by G0-GATE; locks `internal/store/core/`
- Start **DB-COMPUTERS** on agent 6 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/store/computers/`
- Start **UIF-TOKENS** on agent 7 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `packages/tokens/`
- Start **POL-KINDS** on agent 8 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/policy/kinds/`
- Start **POL-CEL** on agent 9 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/policy/cel/`
- Start **DB-MCP-SKILLS** on agent 10 (L, green ≈ D4 07:00) — unblocked by G0-GATE; locks `internal/store/mcp-skills/`
- Start **DB-DEVICES** on agent 11 (L, green ≈ D4 07:00) — unblocked by G0-GATE; locks `internal/store/devices/`
- Start **DB-BOTS** on agent 12 (XL, green ≈ D4 12:00) — unblocked by G0-GATE; locks `internal/store/bots/`
- Start **UIF-FL-DATA** on agent 13 (XL, green ≈ D4 12:00) — unblocked by G0-GATE; locks `apps/hugo_app/lib/data/`
- Start **DB-BILLING** on agent 14 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/store/billing/`
- Start **DB-ROUTINES** on agent 15 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/store/routines/`
- Start **DB-APPROVALS** on agent 16 (M, green ≈ D4 03:00) — unblocked by G0-GATE; locks `internal/store/approvals/`
- Start **RUN-CLI** on agent 17 (L, green ≈ D4 07:00) — unblocked by G0-GATE; locks `cmd/hugo/core/`
- Start **ENG-ACP** on agent 18 (L, green ≈ D4 07:00) — unblocked by G0-GATE; locks `internal/engine/acp/`
- Queued (ready, no free agent): ENG-ANTHROPIC, ENG-OPENAI, ENG-GOOGLE, ENG-COMPAT, ENG-HUGOINF, OBS-DASH
- Running after this step: 18 · free agents: 0

### Step 20 — D4 03:00
- Merge: DB-APPROVALS, DB-BILLING, DB-COMPUTERS, DB-ROUTINES, ENG-CATALOG, POL-CEL, POL-KINDS, RUN-EVENTS, UIF-TOKENS
- Start **POL-ENGINE** on agent 3 (L, green ≈ D4 14:00) — unblocked by POL-KINDS, POL-CEL; locks `internal/policy/engine/`
- Start **UIF-FL-UI** on agent 4 (XL, green ≈ D4 19:00) — unblocked by UIF-TOKENS; locks `packages/hugo_ui/`
- Start **PROV-LIFECYCLE** on agent 6 (L, green ≈ D4 14:00) — unblocked by DB-COMPUTERS; locks `internal/computer/lifecycle/`
- Start **RTN-FIRE** on agent 7 (M, green ≈ D4 10:00) — unblocked by DB-ROUTINES; locks `internal/routines/fire/`
- Start **INFER-BIFROST** on agent 8 (L, green ≈ D4 14:00) — unblocked by DB-BILLING; locks `internal/cloud/inference/upstream/`
- Start **UIF-WEB-UI** on agent 9 (L, green ≈ D4 14:00) — unblocked by UIF-TOKENS; locks `apps/web/src/components/`
- Start **ENG-ANTHROPIC** on agent 14 (M, green ≈ D4 10:00) — unblocked by start; locks `internal/engine/anthropic/`
- Start **ENG-OPENAI** on agent 15 (M, green ≈ D4 10:00) — unblocked by start; locks `internal/engine/openai/`
- Start **ENG-GOOGLE** on agent 16 (M, green ≈ D4 10:00) — unblocked by start; locks `internal/engine/google/`
- Queued (ready, no free agent): ENG-COMPAT, ENG-HUGOINF, OBS-DASH
- Running after this step: 18 · free agents: 0

### Step 21 — D4 07:00
- Merge: BOX-IMAGE, DB-CORE, DB-DEVICES, DB-MCP-SKILLS, ENG-ACP, RUN-CLI, RUN-CONTEXT
- Start **RUN-LOOP** on agent 1 (XL, green ≈ D4 23:00, critical) — unblocked by RUN-CONTEXT; locks `internal/agent/loop/`
- Start **BOX-TRANSPORT** on agent 2 (M, green ≈ D4 14:00) — unblocked by BOX-IMAGE; locks `cmd/hugo-boxd/`
- Start **AUTH-CASBIN-MODEL** on agent 5 (M, green ≈ D4 14:00) — unblocked by DB-CORE; locks `config/casbin/`
- Start **AUTH-SSOKIT-DEP** on agent 10 (M, green ≈ D4 14:00) — unblocked by DB-CORE; locks `internal/auth/kit/`
- Start **HA-LEASE** on agent 11 (L, green ≈ D4 18:00) — unblocked by DB-DEVICES; locks `internal/cloud/lease/`
- Start **ENG-COMPAT** on agent 17 (M, green ≈ D4 14:00) — unblocked by start; locks `internal/engine/openaicompat/`
- Start **ENG-HUGOINF** on agent 18 (M, green ≈ D4 14:00) — unblocked by start; locks `internal/engine/hugoinference/`
- Queued (ready, no free agent): RUN-SERVICE, OBS-DASH, MCP-SERVE
- Running after this step: 18 · free agents: 0

### Step 22 — D4 10:00
- Merge: ENG-ANTHROPIC, ENG-GOOGLE, ENG-OPENAI, RTN-FIRE
- Start **RUN-SERVICE** on agent 7 (M, green ≈ D4 17:00) — unblocked by start; locks `internal/bot/service/`
- Start **OBS-DASH** on agent 14 (M, green ≈ D4 17:00) — unblocked by start; locks `internal/telemetry/catalog/`
- Start **MCP-SERVE** on agent 15 (M, green ≈ D4 17:00) — unblocked by start; locks `internal/mcp/serve/`
- Running after this step: 17 · free agents: 1

### Step 23 — D4 12:00
- Merge: DB-BOTS, UIF-FL-DATA
- Start **UIF-SIDECAR** on agent 12 (L, green ≈ D4 23:00) — unblocked by UIF-FL-DATA; locks `apps/hugo_app/lib/platform/sidecar/`
- Running after this step: 16 · free agents: 2

### Step 24 — D4 14:00
- Merge: AUTH-CASBIN-MODEL, AUTH-SSOKIT-DEP, BOX-TRANSPORT, ENG-COMPAT, ENG-HUGOINF, INFER-BIFROST, POL-ENGINE, PROV-LIFECYCLE, UIF-WEB-UI
- Start **AUTH-ENFORCER** on agent 2 (L, green ≈ D5 01:00) — unblocked by AUTH-CASBIN-MODEL; locks `internal/authz/enforcer/`
- Start **BOX-CHROME** on agent 3 (L, green ≈ D5 01:00) — unblocked by BOX-TRANSPORT; locks `internal/box/chrome/`
- Start **AUTH-DIRECTORY** on agent 5 (L, green ≈ D5 01:00) — unblocked by AUTH-SSOKIT-DEP; locks `internal/auth/directory/`
- Start **AUTH-PROVIDER-STORE** on agent 6 (M, green ≈ D4 21:00) — unblocked by AUTH-SSOKIT-DEP; locks `internal/auth/providers/`
- Start **POL-TAINT** on agent 8 (M, green ≈ D4 21:00) — unblocked by POL-ENGINE; locks `internal/policy/taint/`
- Start **UIF-WEB-SHELL** on agent 9 (L, green ≈ D5 01:00) — unblocked by UIF-WEB-UI; locks `apps/web/src/app/`
- Start **BOX-SCREEN** on agent 10 (L, green ≈ D5 01:00) — unblocked by BOX-TRANSPORT; locks `internal/box/screen/`
- Start **RTN-SCHED-CLOUD** on agent 13 (L, green ≈ D5 01:00) — unblocked by PROV-LIFECYCLE; locks `internal/routines/cloud/`
- Start **PROV-FLY** on agent 16 (L, green ≈ D5 01:00) — unblocked by BOX-TRANSPORT; locks `internal/computer/fly/`
- Start **PROV-E2B** on agent 17 (L, green ≈ D5 01:00) — unblocked by BOX-TRANSPORT; locks `internal/computer/e2b/`
- Start **AUTH-MATRIX-TEST** on agent 18 (M, green ≈ D4 21:00) — unblocked by AUTH-CASBIN-MODEL; locks `internal/authz/matrix/`
- Queued (ready, no free agent): AUTH-XAUTHZ-LINT, POL-AUTOREVIEW, POL-AUDIT, BOX-EXEC, BOX-FILES, BOX-PTY, PROV-DOCKER
- Running after this step: 18 · free agents: 0

### Step 25 — D4 17:00
- Merge: MCP-SERVE, OBS-DASH, RUN-SERVICE
- Start **AUTH-XAUTHZ-LINT** on agent 7 (M, green ≈ D5 00:00) — unblocked by start; locks `scripts/openapi/authz/`
- Start **POL-AUTOREVIEW** on agent 14 (M, green ≈ D5 00:00) — unblocked by start; locks `internal/policy/autoreview/`
- Start **POL-AUDIT** on agent 15 (M, green ≈ D5 00:00) — unblocked by start; locks `internal/policy/audit/`
- Queued (ready, no free agent): BOX-EXEC, BOX-FILES, BOX-PTY, PROV-DOCKER
- Running after this step: 18 · free agents: 0

### Step 26 — D4 18:00
- Merge: HA-LEASE
- Start **BOX-EXEC** on agent 11 (M, green ≈ D5 01:00) — unblocked by start; locks `internal/box/exec/`
- Queued (ready, no free agent): BOX-FILES, BOX-PTY, PROV-DOCKER
- Running after this step: 18 · free agents: 0

### Step 27 — D4 19:00
- Merge: UIF-FL-UI
- Start **UIF-FL-CHAT** on agent 4 (XL, green ≈ D5 11:00) — unblocked by UIF-FL-UI; locks `packages/hugo_chat/`
- Queued (ready, no free agent): BOX-FILES, BOX-PTY, PROV-DOCKER
- Running after this step: 18 · free agents: 0

### Step 28 — D4 21:00
- Merge: AUTH-MATRIX-TEST, AUTH-PROVIDER-STORE, POL-TAINT
- Start **BOX-FILES** on agent 6 (M, green ≈ D5 04:00) — unblocked by start; locks `internal/box/files/`
- Start **BOX-PTY** on agent 8 (M, green ≈ D5 04:00) — unblocked by start; locks `internal/box/pty/`
- Start **PROV-DOCKER** on agent 18 (M, green ≈ D5 04:00) — unblocked by start; locks `internal/computer/docker/`
- Running after this step: 18 · free agents: 0

### Step 29 — D4 23:00
- Merge: RUN-LOOP, UIF-SIDECAR
- Start **RUN-PARK** on agent 1 (M, green ≈ D5 06:00, critical) — unblocked by RUN-LOOP; locks `internal/agent/park/`
- Start **MCP-REGISTRY** on agent 12 (L, green ≈ D5 10:00) — unblocked by RUN-LOOP; locks `internal/mcp/registry/`
- Queued (ready, no free agent): SKL-LOADER, MEM-STORE, RTN-RUN, ROS-CHANNELS, RUN-TOOLS-FS, RUN-COMPUTER-MODE
- Running after this step: 18 · free agents: 0

### Step 30 — D5 00:00
- Merge: AUTH-XAUTHZ-LINT, POL-AUDIT, POL-AUTOREVIEW
- Start **SKL-LOADER** on agent 7 (M, green ≈ D5 07:00) — unblocked by start; locks `internal/skills/loader/`
- Start **MEM-STORE** on agent 14 (L, green ≈ D5 11:00) — unblocked by start; locks `internal/memory/store/`
- Start **RTN-RUN** on agent 15 (L, green ≈ D5 11:00) — unblocked by start; locks `internal/routines/run/`
- Queued (ready, no free agent): ROS-CHANNELS, RUN-TOOLS-FS, RUN-COMPUTER-MODE
- Running after this step: 18 · free agents: 0

### Step 31 — D5 01:00
- Merge: AUTH-DIRECTORY, AUTH-ENFORCER, BOX-CHROME, BOX-EXEC, BOX-SCREEN, PROV-E2B, PROV-FLY, RTN-SCHED-CLOUD, UIF-WEB-SHELL
- Start **BRW-SESSION** on agent 2 (M, green ≈ D5 08:00) — unblocked by BOX-CHROME; locks `internal/browser/session/`
- Start **AUTH-DEVICE-CRED** on agent 3 (L, green ≈ D5 12:00) — unblocked by AUTH-ENFORCER; locks `internal/auth/devices/`
- Start **AUTH-START-CB** on agent 5 (L, green ≈ D5 12:00) — unblocked by AUTH-DIRECTORY; locks `internal/auth/web/`
- Start **AUTH-GRANT-SYNC** on agent 9 (M, green ≈ D5 08:00) — unblocked by AUTH-ENFORCER, AUTH-DIRECTORY; locks `internal/authz/grants/`
- Start **AUTH-APIKEYS** on agent 10 (M, green ≈ D5 08:00) — unblocked by AUTH-ENFORCER; locks `internal/auth/apikeys/`
- Start **API-ENTITLEMENTS** on agent 11 (L, green ≈ D5 12:00) — unblocked by AUTH-ENFORCER; locks `internal/cloud/entitlements/`
- Start **SYNC-BLOBS** on agent 13 (M, green ≈ D5 08:00) — unblocked by AUTH-ENFORCER; locks `internal/cloud/blobs/`
- Start **API-BOTS** on agent 16 (XL, green ≈ D5 17:00) — unblocked by AUTH-ENFORCER; locks `internal/cloud/api/bots/`
- Start **API-MCP** on agent 17 (XL, green ≈ D5 17:00) — unblocked by AUTH-ENFORCER; locks `internal/cloud/api/mcp/`
- Queued (ready, no free agent): ROS-CHANNELS, API-ACCOUNTS, API-CONVERSATIONS, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-PROVIDER-API …
- Running after this step: 18 · free agents: 0

### Step 32 — D5 04:00
- Merge: BOX-FILES, BOX-PTY, PROV-DOCKER
- Start **ROS-CHANNELS** on agent 6 (L, green ≈ D5 15:00) — unblocked by start; locks `internal/roster/channels/`
- Start **API-ACCOUNTS** on agent 8 (L, green ≈ D5 15:00) — unblocked by start; locks `internal/cloud/api/accounts/`
- Start **API-CONVERSATIONS** on agent 18 (L, green ≈ D5 15:00) — unblocked by start; locks `internal/cloud/api/conversations/`
- Queued (ready, no free agent): API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-PROVIDER-API, RUN-TOOLS-FS, RUN-COMPUTER-MODE, API-RUNS …
- Running after this step: 18 · free agents: 0

### Step 33 — D5 06:00
- Merge: RUN-PARK
- Start **POL-CARDS** on agent 1 (L, green ≈ D5 17:00, critical) — unblocked by RUN-PARK; locks `internal/policy/cards/`
- Queued (ready, no free agent): RUN-LOCALAPI, RUN-ASK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-PROVIDER-API …
- Running after this step: 18 · free agents: 0

### Step 34 — D5 07:00
- Merge: SKL-LOADER
- Start **PLG-BUNDLE** on agent 7 (L, green ≈ D5 18:00) — unblocked by SKL-LOADER; locks `internal/plugins/bundle/`
- Queued (ready, no free agent): RUN-LOCALAPI, RUN-ASK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-PROVIDER-API …
- Running after this step: 18 · free agents: 0

### Step 35 — D5 08:00
- Merge: AUTH-APIKEYS, AUTH-GRANT-SYNC, BRW-SESSION, SYNC-BLOBS
- Start **BRW-SNAPSHOT** on agent 2 (L, green ≈ D5 19:00) — unblocked by BRW-SESSION; locks `internal/browser/snapshot/`
- Start **TCH-RECORDER** on agent 9 (L, green ≈ D5 19:00) — unblocked by BRW-SESSION; locks `internal/teach/recorder/`
- Start **INFER-PROXY** on agent 10 (XL, green ≈ D6 00:00) — unblocked by AUTH-APIKEYS; locks `internal/cloud/inference/proxy/`
- Start **RUN-LOCALAPI** on agent 13 (L, green ≈ D5 19:00) — unblocked by start; locks `internal/bot/api/`
- Queued (ready, no free agent): RUN-ASK, AUTH-SCIM-USERS, BRW-LIVE, RTN-WEBHOOK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES …
- Running after this step: 18 · free agents: 0

### Step 36 — D5 10:00
- Merge: MCP-REGISTRY
- Start **MCP-HTTP** on agent 12 (M, green ≈ D5 17:00) — unblocked by MCP-REGISTRY; locks `internal/mcp/http/`
- Queued (ready, no free agent): RUN-ASK, AUTH-SCIM-USERS, BRW-LIVE, MCP-POLICY, RTN-WATCH, RTN-WEBHOOK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS …
- Running after this step: 18 · free agents: 0

### Step 37 — D5 11:00
- Merge: MEM-STORE, RTN-RUN, UIF-FL-CHAT
- Start **UIF-FL-SHELL** on agent 4 (L, green ≈ D5 22:00) — unblocked by UIF-FL-CHAT; locks `apps/hugo_app/lib/app/`
- Start **RUN-ASK** on agent 14 (M, green ≈ D5 18:00) — unblocked by start; locks `internal/tools/ask/`
- Start **AUTH-SCIM-USERS** on agent 15 (L, green ≈ D5 22:00) — unblocked by start; locks `internal/auth/scim/users/`
- Queued (ready, no free agent): BRW-LIVE, MCP-POLICY, RTN-WATCH, RTN-WEBHOOK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES …
- Running after this step: 18 · free agents: 0

### Step 38 — D5 12:00
- Merge: API-ENTITLEMENTS, AUTH-DEVICE-CRED, AUTH-START-CB
- Start **TUN-CLIENT** on agent 3 (L, green ≈ D5 23:00) — unblocked by AUTH-DEVICE-CRED; locks `internal/tunnel/client/`
- Start **TUN-HUB** on agent 5 (L, green ≈ D5 23:00) — unblocked by AUTH-DEVICE-CRED; locks `internal/tunnel/hub/`
- Start **SEED-CORE** on agent 11 (M, green ≈ D5 19:00) — unblocked by AUTH-START-CB; locks `seed/seed-core/`
- Queued (ready, no free agent): BRW-LIVE, API-COMPUTERS, MCP-POLICY, RTN-WATCH, RTN-WEBHOOK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY …
- Running after this step: 18 · free agents: 0

### Step 39 — D5 15:00
- Merge: API-ACCOUNTS, API-CONVERSATIONS, ROS-CHANNELS
- Start **BRW-LIVE** on agent 6 (L, green ≈ D6 02:00) — unblocked by start; locks `internal/browser/live/`
- Start **API-COMPUTERS** on agent 8 (XL, green ≈ D6 07:00) — unblocked by start; locks `internal/cloud/api/computers/`
- Start **MCP-POLICY** on agent 18 (L, green ≈ D6 02:00) — unblocked by start; locks `internal/mcp/toolpolicy/`
- Queued (ready, no free agent): RTN-WATCH, RTN-WEBHOOK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER …
- Running after this step: 18 · free agents: 0

### Step 40 — D5 17:00
- Merge: API-BOTS, API-MCP, MCP-HTTP, POL-CARDS
- Start **SKL-STORE** on agent 1 (L, green ≈ D6 04:00, critical) — unblocked by POL-CARDS; locks `internal/skills/store/`
- Start **MCP-OAUTH** on agent 12 (L, green ≈ D6 04:00) — unblocked by MCP-HTTP; locks `internal/mcp/oauth/`
- Start **RTN-TOOLS** on agent 16 (M, green ≈ D6 00:00) — unblocked by POL-CARDS; locks `internal/routines/tools/`
- Start **RTN-WATCH** on agent 17 (L, green ≈ D6 04:00) — unblocked by start; locks `internal/routines/watch/`
- Queued (ready, no free agent): RTN-WEBHOOK, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API …
- Running after this step: 18 · free agents: 0

### Step 41 — D5 18:00
- Merge: PLG-BUNDLE, RUN-ASK
- Start **MCP-EXTRAS** on agent 7 (L, green ≈ D6 05:00) — unblocked by RUN-ASK; locks `internal/mcp/extras/`
- Start **RTN-WEBHOOK** on agent 14 (L, green ≈ D6 05:00) — unblocked by start; locks `internal/routines/ingress/`
- Queued (ready, no free agent): ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, RUN-TOOLS-FS …
- Running after this step: 18 · free agents: 0

### Step 42 — D5 19:00
- Merge: BRW-SNAPSHOT, RUN-LOCALAPI, SEED-CORE, TCH-RECORDER
- Start **BRW-ACTIONS** on agent 2 (L, green ≈ D6 06:00) — unblocked by BRW-SNAPSHOT; locks `internal/browser/actions/`
- Start **SEED-BOTS** on agent 9 (L, green ≈ D6 06:00) — unblocked by SEED-CORE; locks `seed/seed-bots/`
- Start **TCH-COMPILE** on agent 11 (L, green ≈ D6 06:00) — unblocked by TCH-RECORDER; locks `internal/teach/compile/`
- Start **EXT-SHELL** on agent 13 (L, green ≈ D6 06:00) — unblocked by RUN-LOCALAPI; locks `apps/extension/src/core/`
- Queued (ready, no free agent): ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, RUN-TOOLS-FS …
- Running after this step: 18 · free agents: 0

### Step 43 — D5 22:00
- Merge: AUTH-SCIM-USERS, UIF-FL-SHELL
- Start **PKG-MACOS** on agent 4 (L, green ≈ D6 09:00) — unblocked by UIF-FL-SHELL; locks `apps/hugo_app/packaging/macos/`
- Start **PKG-WINDOWS** on agent 15 (L, green ≈ D6 09:00) — unblocked by UIF-FL-SHELL; locks `apps/hugo_app/packaging/windows/`
- Queued (ready, no free agent): PKG-LINUX, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API …
- Running after this step: 18 · free agents: 0

### Step 44 — D5 23:00
- Merge: TUN-CLIENT, TUN-HUB
- Start **SYNC-INGEST** on agent 3 (L, green ≈ D6 10:00) — unblocked by TUN-HUB; locks `internal/sync/ingest/`
- Start **HA-COMPANION** on agent 5 (L, green ≈ D6 10:00) — unblocked by TUN-CLIENT; locks `internal/bot/companion/`
- Queued (ready, no free agent): PKG-LINUX, TUN-ROUTING, SYNC-COMMANDS, SYNC-OUTBOX, ROS-DELEGATE, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES …
- Running after this step: 18 · free agents: 0

### Step 45 — D6 00:00
- Merge: INFER-PROXY, RTN-TOOLS
- Start **PKG-LINUX** on agent 10 (L, green ≈ D6 11:00) — unblocked by start; locks `apps/hugo_app/packaging/linux/`
- Start **TUN-ROUTING** on agent 16 (M, green ≈ D6 07:00) — unblocked by start; locks `internal/tunnel/routing/`
- Queued (ready, no free agent): SYNC-COMMANDS, SYNC-OUTBOX, ROS-CREATE, ROS-DELEGATE, INFER-CREDITS, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES …
- Running after this step: 18 · free agents: 0

### Step 46 — D6 02:00
- Merge: BRW-LIVE, MCP-POLICY
- Start **SYNC-COMMANDS** on agent 6 (L, green ≈ D6 13:00) — unblocked by start; locks `internal/sync/commands/`
- Start **SYNC-OUTBOX** on agent 18 (M, green ≈ D6 09:00) — unblocked by start; locks `internal/sync/outbox/`
- Queued (ready, no free agent): ROS-CREATE, ROS-DELEGATE, INFER-CREDITS, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER …
- Running after this step: 18 · free agents: 0

### Step 47 — D6 04:00
- Merge: MCP-OAUTH, RTN-WATCH, SKL-STORE
- Start **PLG-INSTALL** on agent 1 (L, green ≈ D6 15:00, critical) — unblocked by SKL-STORE; locks `internal/plugins/install/`
- Start **MCP-GATEWAY** on agent 12 (XL, green ≈ D6 20:00) — unblocked by MCP-OAUTH; locks `internal/cloud/mcpgateway/`
- Start **ROS-CREATE** on agent 17 (L, green ≈ D6 15:00) — unblocked by start; locks `internal/roster/create/`
- Queued (ready, no free agent): ROS-DELEGATE, INFER-CREDITS, API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API …
- Running after this step: 18 · free agents: 0

### Step 48 — D6 05:00
- Merge: MCP-EXTRAS, RTN-WEBHOOK
- Start **ROS-DELEGATE** on agent 7 (L, green ≈ D6 16:00) — unblocked by start; locks `internal/roster/delegate/`
- Start **INFER-CREDITS** on agent 14 (L, green ≈ D6 16:00) — unblocked by start; locks `internal/cloud/inference/billing/`
- Queued (ready, no free agent): API-APPROVALS, API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS …
- Running after this step: 18 · free agents: 0

### Step 49 — D6 06:00
- Merge: BRW-ACTIONS, EXT-SHELL, SEED-BOTS, TCH-COMPILE
- Start **TCH-REPLAY** on agent 2 (L, green ≈ D6 17:00) — unblocked by BRW-ACTIONS; locks `internal/teach/replay/`
- Start **SEED-OPS** on agent 9 (L, green ≈ D6 17:00) — unblocked by SEED-BOTS; locks `seed/seed-ops/`
- Start **BRW-EXTRACT** on agent 11 (L, green ≈ D6 17:00) — unblocked by BRW-ACTIONS; locks `internal/browser/extract/`
- Start **API-APPROVALS** on agent 13 (L, green ≈ D6 17:00) — unblocked by start; locks `internal/cloud/api/approvals/`
- Queued (ready, no free agent): API-CHANNELS, API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS …
- Running after this step: 18 · free agents: 0

### Step 50 — D6 07:00
- Merge: API-COMPUTERS, TUN-ROUTING
- Start **TUN-FORWARD** on agent 8 (M, green ≈ D6 14:00) — unblocked by TUN-ROUTING; locks `internal/tunnel/forward/`
- Start **API-CHANNELS** on agent 16 (L, green ≈ D6 18:00) — unblocked by start; locks `internal/cloud/api/channels/`
- Queued (ready, no free agent): API-ROUTINES, API-SKILLS, API-PLUGINS, API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE …
- Running after this step: 18 · free agents: 0

### Step 51 — D6 09:00
- Merge: PKG-MACOS, PKG-WINDOWS, SYNC-OUTBOX
- Start **API-ROUTINES** on agent 4 (L, green ≈ D6 20:00) — unblocked by start; locks `internal/cloud/api/routines/`
- Start **API-SKILLS** on agent 15 (L, green ≈ D6 20:00) — unblocked by start; locks `internal/cloud/api/skills/`
- Start **API-PLUGINS** on agent 18 (L, green ≈ D6 20:00) — unblocked by start; locks `internal/cloud/api/plugins/`
- Queued (ready, no free agent): API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE …
- Running after this step: 18 · free agents: 0

### Step 52 — D6 10:00
- Merge: HA-COMPANION, SYNC-INGEST
- Start **API-EVENTS** on agent 3 (L, green ≈ D6 21:00) — unblocked by SYNC-INGEST; locks `internal/cloud/events/`
- Start **HA-PLACEMENT** on agent 5 (L, green ≈ D6 21:00) — unblocked by HA-COMPANION, SYNC-INGEST; locks `internal/cloud/placement/`
- Queued (ready, no free agent): API-MEMORY, API-POLICIES, API-COMPUTER-CTRL, BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE …
- Running after this step: 18 · free agents: 0

### Step 53 — D6 11:00
- Merge: PKG-LINUX
- Start **API-MEMORY** on agent 10 (L, green ≈ D6 22:00) — unblocked by start; locks `internal/cloud/api/memory/`
- Queued (ready, no free agent): API-POLICIES, API-COMPUTER-CTRL, PKG-UPDATE, BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE …
- Running after this step: 18 · free agents: 0

### Step 54 — D6 13:00
- Merge: SYNC-COMMANDS
- Start **API-POLICIES** on agent 6 (L, green ≈ D7 00:00) — unblocked by start; locks `internal/cloud/api/policies/`
- Queued (ready, no free agent): API-COMPUTER-CTRL, PKG-UPDATE, BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE, SYNC-CONFLICT, BRW-SIGNIN, MCP-STDIO, MCP-PASTE …
- Running after this step: 18 · free agents: 0

### Step 55 — D6 14:00
- Merge: TUN-FORWARD
- Start **API-COMPUTER-CTRL** on agent 8 (L, green ≈ D7 01:00) — unblocked by start; locks `internal/cloud/api/computerctl/`
- Queued (ready, no free agent): PKG-UPDATE, BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE, SYNC-CONFLICT, API-OFFLINE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE …
- Running after this step: 18 · free agents: 0

### Step 56 — D6 15:00
- Merge: PLG-INSTALL, ROS-CREATE
- Start **PLG-REGISTRY-API** on agent 1 (XL, green ≈ D7 07:00, critical) — unblocked by PLG-INSTALL; locks `internal/cloud/registry/`
- Start **PKG-UPDATE** on agent 17 (L, green ≈ D7 02:00) — unblocked by start; locks `apps/hugo_app/lib/platform/update/`
- Queued (ready, no free agent): BRW-SITEPOLICY, AUTH-LOGIN-CHOOSER, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE, SYNC-CONFLICT, API-OFFLINE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE, SKL-IMPORT …
- Running after this step: 18 · free agents: 0

### Step 57 — D6 16:00
- Merge: INFER-CREDITS, ROS-DELEGATE
- Start **BRW-SITEPOLICY** on agent 7 (M, green ≈ D6 23:00) — unblocked by start; locks `internal/browser/sitepolicy/`
- Start **AUTH-LOGIN-CHOOSER** on agent 14 (M, green ≈ D6 23:00) — unblocked by start; locks `internal/auth/token/`
- Queued (ready, no free agent): AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS, RUN-COMPUTER-MODE, SYNC-CONFLICT, API-OFFLINE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE, SKL-IMPORT, RTN-SCHED-LOCAL, MEM-UPKEEP …
- Running after this step: 18 · free agents: 0

### Step 58 — D6 17:00
- Merge: API-APPROVALS, BRW-EXTRACT, SEED-OPS, TCH-REPLAY
- Start **PLG-FIRSTPARTY** on agent 2 (L, green ≈ D7 04:00) — unblocked by TCH-REPLAY; locks `internal/plugins/firstparty/`
- Start **AUTH-PROVIDER-API** on agent 9 (M, green ≈ D7 00:00) — unblocked by start; locks `internal/auth/provideradmin/`
- Start **AUTH-SCIM-GROUPS** on agent 11 (M, green ≈ D7 00:00) — unblocked by start; locks `internal/auth/scim/groups/`
- Start **RUN-TOOLS-FS** on agent 13 (M, green ≈ D7 00:00) — unblocked by start; locks `internal/tools/fs/`
- Queued (ready, no free agent): RUN-COMPUTER-MODE, SYNC-CONFLICT, API-OFFLINE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE, SKL-IMPORT, TCH-SESSION, RTN-SCHED-LOCAL, MEM-UPKEEP, PLG-CLI, API-RUNS …
- Running after this step: 18 · free agents: 0

### Step 59 — D6 18:00
- Merge: API-CHANNELS
- Start **RUN-COMPUTER-MODE** on agent 16 (M, green ≈ D7 01:00) — unblocked by start; locks `internal/agent/computermode/`
- Queued (ready, no free agent): SYNC-CONFLICT, API-OFFLINE, BRW-SIGNIN, MCP-STDIO, MCP-PASTE, SKL-IMPORT, TCH-SESSION, RTN-SCHED-LOCAL, MEM-UPKEEP, PLG-CLI, API-RUNS, API-TEACH …
- Running after this step: 18 · free agents: 0

### Step 60 — D6 20:00
- Merge: API-PLUGINS, API-ROUTINES, API-SKILLS, MCP-GATEWAY
- Start **SYNC-CONFLICT** on agent 4 (M, green ≈ D7 03:00) — unblocked by start; locks `internal/sync/conflict/`
- Start **API-OFFLINE** on agent 12 (M, green ≈ D7 03:00) — unblocked by start; locks `internal/cloud/offline/`
- Start **BRW-SIGNIN** on agent 15 (M, green ≈ D7 03:00) — unblocked by start; locks `internal/browser/signin/`
- Start **MCP-STDIO** on agent 18 (M, green ≈ D7 03:00) — unblocked by start; locks `internal/mcp/stdio/`
- Queued (ready, no free agent): MCP-PASTE, SKL-IMPORT, TCH-SESSION, RTN-SCHED-LOCAL, MEM-UPKEEP, PLG-CLI, API-RUNS, API-TEACH, API-SIGNIN, API-AUDIT, API-PUSH, API-PLATFORM …
- Running after this step: 18 · free agents: 0

### Step 61 — D6 21:00
- Merge: API-EVENTS, HA-PLACEMENT
- Start **MCP-PASTE** on agent 3 (M, green ≈ D7 04:00) — unblocked by start; locks `internal/mcp/paste/`
- Start **SKL-IMPORT** on agent 5 (M, green ≈ D7 04:00) — unblocked by start; locks `internal/skills/importer/`
- Queued (ready, no free agent): TCH-SESSION, RTN-SCHED-LOCAL, MEM-UPKEEP, PLG-CLI, API-RUNS, API-TEACH, API-SIGNIN, API-AUDIT, API-PUSH, API-PLATFORM, G-SEED
- Running after this step: 18 · free agents: 0

### Step 62 — D6 22:00
- Merge: API-MEMORY
- Start **TCH-SESSION** on agent 10 (M, green ≈ D7 05:00) — unblocked by start; locks `internal/teach/session/`
- Queued (ready, no free agent): RTN-SCHED-LOCAL, MEM-UPKEEP, PLG-CLI, API-RUNS, API-TEACH, API-SIGNIN, API-AUDIT, API-PUSH, API-PLATFORM, G-SEED
- Running after this step: 18 · free agents: 0

### Step 63 — D6 23:00
- Merge: AUTH-LOGIN-CHOOSER, BRW-SITEPOLICY
- Start **RTN-SCHED-LOCAL** on agent 7 (M, green ≈ D7 06:00) — unblocked by start; locks `internal/routines/local/`
- Start **MEM-UPKEEP** on agent 14 (M, green ≈ D7 06:00) — unblocked by start; locks `internal/memory/upkeep/`
- Queued (ready, no free agent): PLG-CLI, API-RUNS, API-TEACH, API-SIGNIN, API-AUDIT, API-PUSH, API-PLATFORM, G-SEED
- Running after this step: 18 · free agents: 0

### Step 64 — D7 00:00
- Merge: API-POLICIES, AUTH-PROVIDER-API, AUTH-SCIM-GROUPS, RUN-TOOLS-FS
- Start **PLG-CLI** on agent 6 (M, green ≈ D7 07:00) — unblocked by start; locks `internal/plugins/cli/`
- Start **API-RUNS** on agent 9 (M, green ≈ D7 07:00) — unblocked by start; locks `internal/cloud/api/runs/`
- Start **API-TEACH** on agent 11 (M, green ≈ D7 07:00) — unblocked by start; locks `internal/cloud/api/teach/`
- Start **API-SIGNIN** on agent 13 (M, green ≈ D7 07:00) — unblocked by start; locks `internal/cloud/api/signin/`
- Queued (ready, no free agent): API-AUDIT, API-PUSH, API-PLATFORM, G-SEED
- Running after this step: 18 · free agents: 0

### Step 65 — D7 01:00
- Merge: API-COMPUTER-CTRL, RUN-COMPUTER-MODE
- Start **API-AUDIT** on agent 8 (M, green ≈ D7 08:00) — unblocked by start; locks `internal/cloud/api/audit/`
- Start **API-PUSH** on agent 16 (M, green ≈ D7 08:00) — unblocked by start; locks `internal/cloud/api/push/`
- Queued (ready, no free agent): API-PLATFORM, G-SEED
- Running after this step: 18 · free agents: 0

### Step 66 — D7 02:00
- Merge: PKG-UPDATE
- Start **API-PLATFORM** on agent 17 (M, green ≈ D7 09:00) — unblocked by start; locks `internal/cloud/api/platform/`
- Queued (ready, no free agent): G-SEED
- Running after this step: 18 · free agents: 0

### Step 67 — D7 03:00
- Merge: API-OFFLINE, BRW-SIGNIN, MCP-STDIO, SYNC-CONFLICT
- Start **G-SEED** on agent 4 (S, green ≈ D7 07:00) — unblocked by start; locks `scripts/gates/gseed/`
- Running after this step: 15 · free agents: 3

### Step 68 — D7 04:00
- Merge: MCP-PASTE, PLG-FIRSTPARTY, SKL-IMPORT
- Running after this step: 12 · free agents: 6

### Step 69 — D7 05:00
- Merge: TCH-SESSION
- Running after this step: 11 · free agents: 7

### Step 70 — D7 06:00
- Merge: MEM-UPKEEP, RTN-SCHED-LOCAL
- Running after this step: 9 · free agents: 9

### Step 71 — D7 07:00
- Merge: API-RUNS, API-SIGNIN, API-TEACH, G-SEED, PLG-CLI, PLG-REGISTRY-API → **gate G-SEED passes; run its check**
- Running after this step: 3 · free agents: 15

### Step 72 — D7 08:00
- Merge: API-AUDIT, API-PUSH
- Running after this step: 1 · free agents: 17

### Step 73 — D7 09:00
- Merge: API-PLATFORM
- Start **G-API** on agent 1 (S, green ≈ D7 13:00, critical) — unblocked by API-PLATFORM; locks `scripts/gates/gapi/`
- Running after this step: 1 · free agents: 17

### Step 74 — D7 13:00
- Merge: G-API → **gate G-API passes; run its check**
- Start **FL-CHAT** on agent 1 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/hugo_app/lib/features/chat/`; screens S03-chat
- Start **WEB-CHAT** on agent 2 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/web/src/routes/chat/`; screens S03-chat
- Start **FL-BOT-PANEL** on agent 3 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/hugo_app/lib/features/bot_panel/`; screens S05-bot-panel
- Start **FL-LIVE-COMPUTER** on agent 4 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/hugo_app/lib/features/live_computer/`; screens S07-live-computer
- Start **WEB-LIVE-COMPUTER** on agent 5 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/web/src/routes/live-computer/`; screens S07-live-computer
- Start **FL-ROUTINES** on agent 6 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/hugo_app/lib/features/routines/`; screens S11-routines
- Start **WEB-ROUTINES** on agent 7 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/web/src/routes/routines/`; screens S11-routines
- Start **FL-MCP-SERVERS** on agent 8 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/hugo_app/lib/features/mcp_servers/`; screens S14-mcp-servers
- Start **WEB-MCP-SERVERS** on agent 9 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/web/src/routes/mcp-servers/`; screens S14-mcp-servers
- Start **MOB-NATIVE** on agent 10 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/hugo_app/ios/Extras/`
- Start **EXT-TAB** on agent 11 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `apps/extension/src/tab/`
- Start **VER-E2E-CORE** on agent 12 (XL, green ≈ D8 05:00, critical) — unblocked by G-API; locks `tests/e2e/core/`
- Start **FL-ROSTER** on agent 13 (L, green ≈ D8 00:00) — unblocked by G-API; locks `apps/hugo_app/lib/features/roster/`; screens S02-roster
- Start **WEB-ROSTER** on agent 14 (L, green ≈ D8 00:00) — unblocked by G-API; locks `apps/web/src/routes/roster/`; screens S02-roster
- Start **WEB-BOT-PANEL** on agent 15 (L, green ≈ D8 00:00) — unblocked by G-API; locks `apps/web/src/routes/bot-panel/`; screens S05-bot-panel
- Start **FL-CREATE-BOT** on agent 16 (L, green ≈ D8 00:00) — unblocked by G-API; locks `apps/hugo_app/lib/features/create_bot/`; screens S06-create-bot
- Start **FL-TERMINAL-FILES** on agent 17 (L, green ≈ D8 00:00) — unblocked by G-API; locks `apps/hugo_app/lib/features/terminal_files/`; screens S08-terminal-files
- Start **WEB-TERMINAL-FILES** on agent 18 (L, green ≈ D8 00:00) — unblocked by G-API; locks `apps/web/src/routes/terminal-files/`; screens S08-terminal-files
- Queued (ready, no free agent): FL-TEACH, WEB-TEACH, FL-SKILLS, WEB-SKILLS, FL-PLUGINS, WEB-PLUGINS, FL-COMPANIONS, WEB-COMPANIONS, FL-MODELS, WEB-MODELS, FL-CHANNELS, WEB-CHANNELS …
- Running after this step: 18 · free agents: 0

### Step 75 — D8 00:00
- Merge: FL-CREATE-BOT, FL-ROSTER, FL-TERMINAL-FILES, WEB-BOT-PANEL, WEB-ROSTER, WEB-TERMINAL-FILES
- Start **FL-TEACH** on agent 13 (L, green ≈ D8 11:00) — unblocked by start; locks `apps/hugo_app/lib/features/teach/`; screens S09-teach
- Start **WEB-TEACH** on agent 14 (L, green ≈ D8 11:00) — unblocked by start; locks `apps/web/src/routes/teach/`; screens S09-teach
- Start **FL-SKILLS** on agent 15 (L, green ≈ D8 11:00) — unblocked by start; locks `apps/hugo_app/lib/features/skills/`; screens S12-skills
- Start **WEB-SKILLS** on agent 16 (L, green ≈ D8 11:00) — unblocked by start; locks `apps/web/src/routes/skills/`; screens S12-skills
- Start **FL-PLUGINS** on agent 17 (L, green ≈ D8 11:00) — unblocked by start; locks `apps/hugo_app/lib/features/plugins/`; screens S13-plugins
- Start **WEB-PLUGINS** on agent 18 (L, green ≈ D8 11:00) — unblocked by start; locks `apps/web/src/routes/plugins/`; screens S13-plugins
- Queued (ready, no free agent): FL-COMPANIONS, WEB-COMPANIONS, FL-MODELS, WEB-MODELS, FL-CHANNELS, WEB-CHANNELS, WEB-BILLING, WEB-SSO-PROVIDERS, WEB-POLICIES, WEB-PUBLISHER, WEB-OPERATOR, PKG-NATIVE …
- Running after this step: 18 · free agents: 0

### Step 76 — D8 05:00
- Merge: EXT-TAB, FL-BOT-PANEL, FL-CHAT, FL-LIVE-COMPUTER, FL-MCP-SERVERS, FL-ROUTINES, MOB-NATIVE, VER-E2E-CORE, WEB-CHAT, WEB-LIVE-COMPUTER, WEB-MCP-SERVERS, WEB-ROUTINES
- Start **FL-COMPANIONS** on agent 1 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/hugo_app/lib/features/companions/`; screens S15-companions
- Start **WEB-COMPANIONS** on agent 2 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/companions/`; screens S15-companions
- Start **FL-MODELS** on agent 3 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/hugo_app/lib/features/models/`; screens S17-models
- Start **WEB-MODELS** on agent 4 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/models/`; screens S17-models
- Start **FL-CHANNELS** on agent 5 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/hugo_app/lib/features/channels/`; screens S19-channels
- Start **WEB-CHANNELS** on agent 6 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/channels/`; screens S19-channels
- Start **WEB-BILLING** on agent 7 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/billing/`; screens S23-billing
- Start **WEB-SSO-PROVIDERS** on agent 8 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/sso-providers/`; screens S26-sso-providers
- Start **WEB-POLICIES** on agent 9 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/policies/`; screens S27-policies
- Start **WEB-PUBLISHER** on agent 10 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/publisher/`; screens S28-publisher
- Start **WEB-OPERATOR** on agent 11 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/web/src/routes/operator/`; screens S29-operator
- Start **PKG-NATIVE** on agent 12 (L, green ≈ D8 16:00) — unblocked by start; locks `apps/hugo_app/lib/platform/native/`
- Queued (ready, no free agent): MOB-PUSH, EXT-SEND, EXT-EXTRAS, VER-PW-JOURNEYS, VER-FL-INTEG, VER-INJECTION, VER-E2E-FAILOVER, VER-LOAD, VER-DEPLOY-DRILLS, VER-DOCS, RUN-PARITY, FL-LOGIN …
- Running after this step: 18 · free agents: 0

### Step 77 — D8 11:00
- Merge: FL-PLUGINS, FL-SKILLS, FL-TEACH, WEB-PLUGINS, WEB-SKILLS, WEB-TEACH
- Start **MOB-PUSH** on agent 13 (L, green ≈ D8 22:00) — unblocked by start; locks `apps/hugo_app/lib/platform/push/`
- Start **EXT-SEND** on agent 14 (L, green ≈ D8 22:00) — unblocked by start; locks `apps/extension/src/send/`
- Start **EXT-EXTRAS** on agent 15 (L, green ≈ D8 22:00) — unblocked by start; locks `apps/extension/src/extras/`
- Start **VER-PW-JOURNEYS** on agent 16 (L, green ≈ D8 22:00) — unblocked by start; locks `tests/playwright/suite/`
- Start **VER-FL-INTEG** on agent 17 (L, green ≈ D8 22:00) — unblocked by start; locks `tests/flutter/`
- Start **VER-INJECTION** on agent 18 (L, green ≈ D8 22:00) — unblocked by start; locks `tests/security/injection/`
- Queued (ready, no free agent): VER-E2E-FAILOVER, VER-LOAD, VER-DEPLOY-DRILLS, VER-DOCS, RUN-PARITY, FL-LOGIN, WEB-LOGIN, FL-APPROVAL-CARDS, WEB-APPROVAL-CARDS, WEB-CREATE-BOT, FL-APPROVALS-INBOX, WEB-APPROVALS-INBOX …
- Running after this step: 18 · free agents: 0

### Step 78 — D8 16:00
- Merge: FL-CHANNELS, FL-COMPANIONS, FL-MODELS, PKG-NATIVE, WEB-BILLING, WEB-CHANNELS, WEB-COMPANIONS, WEB-MODELS, WEB-OPERATOR, WEB-POLICIES, WEB-PUBLISHER, WEB-SSO-PROVIDERS
- Start **VER-E2E-FAILOVER** on agent 1 (L, green ≈ D9 03:00) — unblocked by start; locks `tests/e2e/failover/`
- Start **VER-LOAD** on agent 2 (L, green ≈ D9 03:00) — unblocked by start; locks `tests/load/`
- Start **VER-DEPLOY-DRILLS** on agent 3 (L, green ≈ D9 03:00) — unblocked by start; locks `tests/drills/`
- Start **VER-DOCS** on agent 4 (L, green ≈ D9 03:00) — unblocked by start; locks `tests/docs/`
- Start **RUN-PARITY** on agent 5 (M, green ≈ D8 23:00) — unblocked by start; locks `tests/parity/`
- Start **FL-LOGIN** on agent 6 (M, green ≈ D8 23:00) — unblocked by start; locks `apps/hugo_app/lib/features/login/`; screens S01-login
- Start **WEB-LOGIN** on agent 7 (M, green ≈ D8 23:00) — unblocked by start; locks `apps/web/src/routes/login/`; screens S01-login
- Start **FL-APPROVAL-CARDS** on agent 8 (M, green ≈ D8 23:00) — unblocked by start; locks `apps/hugo_app/lib/features/approval_cards/`; screens S04-approval-cards
- Start **WEB-APPROVAL-CARDS** on agent 9 (M, green ≈ D8 23:00) — unblocked by start; locks `apps/web/src/routes/approval-cards/`; screens S04-approval-cards
- Start **WEB-CREATE-BOT** on agent 10 (M, green ≈ D8 23:00) — unblocked by start; locks `apps/web/src/routes/create-bot/`; screens S06-create-bot
- Start **FL-APPROVALS-INBOX** on agent 11 (M, green ≈ D8 23:00) — unblocked by start; locks `apps/hugo_app/lib/features/approvals_inbox/`; screens S10-approvals-inbox
- Start **WEB-APPROVALS-INBOX** on agent 12 (M, green ≈ D8 23:00) — unblocked by start; locks `apps/web/src/routes/approvals-inbox/`; screens S10-approvals-inbox
- Queued (ready, no free agent): FL-DEVICES, WEB-DEVICES, FL-MEMORY, WEB-MEMORY, FL-AUDIT, WEB-AUDIT, FL-HEALTH, WEB-HEALTH, FL-ACCOUNT-SETTINGS, WEB-ACCOUNT-SETTINGS, WEB-PLAN-LIMITS, WEB-ORG-MEMBERS …
- Running after this step: 18 · free agents: 0

### Step 79 — D8 22:00
- Merge: EXT-EXTRAS, EXT-SEND, MOB-PUSH, VER-FL-INTEG, VER-INJECTION, VER-PW-JOURNEYS
- Start **FL-DEVICES** on agent 13 (M, green ≈ D9 05:00) — unblocked by start; locks `apps/hugo_app/lib/features/devices/`; screens S16-devices
- Start **WEB-DEVICES** on agent 14 (M, green ≈ D9 05:00) — unblocked by start; locks `apps/web/src/routes/devices/`; screens S16-devices
- Start **FL-MEMORY** on agent 15 (M, green ≈ D9 05:00) — unblocked by start; locks `apps/hugo_app/lib/features/memory/`; screens S18-memory
- Start **WEB-MEMORY** on agent 16 (M, green ≈ D9 05:00) — unblocked by start; locks `apps/web/src/routes/memory/`; screens S18-memory
- Start **FL-AUDIT** on agent 17 (M, green ≈ D9 05:00) — unblocked by start; locks `apps/hugo_app/lib/features/audit/`; screens S20-audit
- Start **WEB-AUDIT** on agent 18 (M, green ≈ D9 05:00) — unblocked by start; locks `apps/web/src/routes/audit/`; screens S20-audit
- Queued (ready, no free agent): FL-HEALTH, WEB-HEALTH, FL-ACCOUNT-SETTINGS, WEB-ACCOUNT-SETTINGS, WEB-PLAN-LIMITS, WEB-ORG-MEMBERS, VER-ISOLATION, VER-A11Y-VISUAL, FL-DEVICE-LINK, WEB-DEVICE-LINK
- Running after this step: 18 · free agents: 0

### Step 80 — D8 23:00
- Merge: FL-APPROVAL-CARDS, FL-APPROVALS-INBOX, FL-LOGIN, RUN-PARITY, WEB-APPROVAL-CARDS, WEB-APPROVALS-INBOX, WEB-CREATE-BOT, WEB-LOGIN
- Start **FL-HEALTH** on agent 5 (M, green ≈ D9 06:00) — unblocked by start; locks `apps/hugo_app/lib/features/health/`; screens S21-health
- Start **WEB-HEALTH** on agent 6 (M, green ≈ D9 06:00) — unblocked by start; locks `apps/web/src/routes/health/`; screens S21-health
- Start **FL-ACCOUNT-SETTINGS** on agent 7 (M, green ≈ D9 06:00) — unblocked by start; locks `apps/hugo_app/lib/features/account_settings/`; screens S22-account-settings
- Start **WEB-ACCOUNT-SETTINGS** on agent 8 (M, green ≈ D9 06:00) — unblocked by start; locks `apps/web/src/routes/account-settings/`; screens S22-account-settings
- Start **WEB-PLAN-LIMITS** on agent 9 (M, green ≈ D9 06:00) — unblocked by start; locks `apps/web/src/routes/plan-limits/`; screens S24-plan-limits
- Start **WEB-ORG-MEMBERS** on agent 10 (M, green ≈ D9 06:00) — unblocked by start; locks `apps/web/src/routes/org-members/`; screens S25-org-members
- Start **VER-ISOLATION** on agent 11 (M, green ≈ D9 06:00) — unblocked by start; locks `tests/security/isolation/`
- Start **VER-A11Y-VISUAL** on agent 12 (M, green ≈ D9 06:00) — unblocked by start; locks `tests/visual/`
- Queued (ready, no free agent): FL-DEVICE-LINK, WEB-DEVICE-LINK
- Running after this step: 18 · free agents: 0

### Step 81 — D9 03:00
- Merge: VER-DEPLOY-DRILLS, VER-DOCS, VER-E2E-FAILOVER, VER-LOAD
- Start **FL-DEVICE-LINK** on agent 1 (S, green ≈ D9 07:00) — unblocked by start; locks `apps/hugo_app/lib/features/device_link/`; screens S30-device-link
- Start **WEB-DEVICE-LINK** on agent 2 (S, green ≈ D9 07:00) — unblocked by start; locks `apps/web/src/routes/device-link/`; screens S30-device-link
- Running after this step: 16 · free agents: 2

### Step 82 — D9 05:00
- Merge: FL-AUDIT, FL-DEVICES, FL-MEMORY, WEB-AUDIT, WEB-DEVICES, WEB-MEMORY
- Running after this step: 10 · free agents: 8

### Step 83 — D9 06:00
- Merge: FL-ACCOUNT-SETTINGS, FL-HEALTH, VER-A11Y-VISUAL, VER-ISOLATION, WEB-ACCOUNT-SETTINGS, WEB-HEALTH, WEB-ORG-MEMBERS, WEB-PLAN-LIMITS
- Running after this step: 2 · free agents: 16

### Step 84 — D9 07:00
- Merge: FL-DEVICE-LINK, WEB-DEVICE-LINK
- Start **G-VERIFY** on agent 1 (M, green ≈ D9 14:00, critical) — unblocked by FL-DEVICE-LINK, WEB-DEVICE-LINK; locks `scripts/gates/gverify/`
- Running after this step: 1 · free agents: 17

### Step 85 — D9 14:00
- Merge: G-VERIFY → **gate G-VERIFY passes; run its check**
- Running after this step: 0 · free agents: 18

## Agent sequences

- Agent 1: INF-REPO (D1 00:00) → CON-PORTS-CORE (D1 07:00) → INF-SECRETS (D1 18:00) → INF-TF-GKE (D2 01:00) → INF-TF-EDGE (D2 08:00) → CON-TESTPLAN (D2 22:00) → G0-GATE (D3 13:00) → RUN-CONTEXT (D3 20:00) → RUN-LOOP (D4 07:00) → RUN-PARK (D4 23:00) → POL-CARDS (D5 06:00) → SKL-STORE (D5 17:00) → PLG-INSTALL (D6 04:00) → PLG-REGISTRY-API (D6 15:00) → G-API (D7 09:00) → FL-CHAT (D7 13:00) → FL-COMPANIONS (D8 05:00) → VER-E2E-FAILOVER (D8 16:00) → FL-DEVICE-LINK (D9 03:00) → G-VERIFY (D9 07:00)
- Agent 2: INF-VERSION (D1 07:00) → INF-BUILDINFO-GO (D1 14:00) → INF-MAKE-BUILD (D1 21:00) → INF-IMAGES (D2 04:00) → INF-HELM (D2 15:00) → INF-DEPLOY (D3 02:00) → BOX-IMAGE (D3 20:00) → BOX-TRANSPORT (D4 07:00) → AUTH-ENFORCER (D4 14:00) → BRW-SESSION (D5 01:00) → BRW-SNAPSHOT (D5 08:00) → BRW-ACTIONS (D5 19:00) → TCH-REPLAY (D6 06:00) → PLG-FIRSTPARTY (D6 17:00) → WEB-CHAT (D7 13:00) → WEB-COMPANIONS (D8 05:00) → VER-LOAD (D8 16:00) → WEB-DEVICE-LINK (D9 03:00)
- Agent 3: INF-COMPOSE-CORE (D1 07:00) → INF-CI-CLOUD (D1 18:00) → INF-CI-SLOW (D2 05:00) → INF-FLEET (D2 15:00) → RUN-EVENTS (D3 20:00) → POL-ENGINE (D4 03:00) → BOX-CHROME (D4 14:00) → AUTH-DEVICE-CRED (D5 01:00) → TUN-CLIENT (D5 12:00) → SYNC-INGEST (D5 23:00) → API-EVENTS (D6 10:00) → MCP-PASTE (D6 21:00) → FL-BOT-PANEL (D7 13:00) → FL-MODELS (D8 05:00) → VER-DEPLOY-DRILLS (D8 16:00)
- Agent 4: INF-GCP-BOOTSTRAP (D1 07:00) → INF-TF-FOUNDATION (D1 14:00) → INF-TF-DATA (D2 01:00) → INF-RELEASE (D2 15:00) → ENG-CATALOG (D3 20:00) → UIF-FL-UI (D4 03:00) → UIF-FL-CHAT (D4 19:00) → UIF-FL-SHELL (D5 11:00) → PKG-MACOS (D5 22:00) → API-ROUTINES (D6 09:00) → SYNC-CONFLICT (D6 20:00) → G-SEED (D7 03:00) → FL-LIVE-COMPUTER (D7 13:00) → WEB-MODELS (D8 05:00) → VER-DOCS (D8 16:00)
- Agent 5: CON-CODEGEN (D1 07:00) → CON-EVENTS (D1 18:00) → INF-COMPOSE-BIFROST (D2 04:00) → CON-VERIFY-HARNESS (D2 11:00) → DB-CORE (D3 20:00) → AUTH-CASBIN-MODEL (D4 07:00) → AUTH-DIRECTORY (D4 14:00) → AUTH-START-CB (D5 01:00) → TUN-HUB (D5 12:00) → HA-COMPANION (D5 23:00) → HA-PLACEMENT (D6 10:00) → SKL-IMPORT (D6 21:00) → WEB-LIVE-COMPUTER (D7 13:00) → FL-CHANNELS (D8 05:00) → RUN-PARITY (D8 16:00) → FL-HEALTH (D8 23:00)
- Agent 6: INF-CI-LOCAL (D1 07:00) → CON-SPEC-SYNC (D1 18:00) → INF-COMPOSE-OTEL (D2 04:00) → INF-TF-VERTEX (D2 11:00) → DB-COMPUTERS (D3 20:00) → PROV-LIFECYCLE (D4 03:00) → AUTH-PROVIDER-STORE (D4 14:00) → BOX-FILES (D4 21:00) → ROS-CHANNELS (D5 04:00) → BRW-LIVE (D5 15:00) → SYNC-COMMANDS (D6 02:00) → API-POLICIES (D6 13:00) → PLG-CLI (D7 00:00) → FL-ROUTINES (D7 13:00) → WEB-CHANNELS (D8 05:00) → FL-LOGIN (D8 16:00) → WEB-HEALTH (D8 23:00)
- Agent 7: CON-PORTS-COMPUTER (D1 07:00) → INF-MIGRATE (D1 21:00) → INF-FAKES-IDP (D2 04:00) → INF-TF-OTEL (D2 11:00) → UIF-TOKENS (D3 20:00) → RTN-FIRE (D4 03:00) → RUN-SERVICE (D4 10:00) → AUTH-XAUTHZ-LINT (D4 17:00) → SKL-LOADER (D5 00:00) → PLG-BUNDLE (D5 07:00) → MCP-EXTRAS (D5 18:00) → ROS-DELEGATE (D6 05:00) → BRW-SITEPOLICY (D6 16:00) → RTN-SCHED-LOCAL (D6 23:00) → WEB-ROUTINES (D7 13:00) → WEB-BILLING (D8 05:00) → WEB-LOGIN (D8 16:00) → FL-ACCOUNT-SETTINGS (D8 23:00)
- Agent 8: CON-PORTS-ENGINE (D1 07:00) → INF-WEB-WORKSPACE (D1 14:00) → INF-FAKES-LLM (D1 21:00) → INF-CLOUD-SKELETON (D2 04:00) → POL-KINDS (D3 20:00) → INFER-BIFROST (D4 03:00) → POL-TAINT (D4 14:00) → BOX-PTY (D4 21:00) → API-ACCOUNTS (D5 04:00) → API-COMPUTERS (D5 15:00) → TUN-FORWARD (D6 07:00) → API-COMPUTER-CTRL (D6 14:00) → API-AUDIT (D7 01:00) → FL-MCP-SERVERS (D7 13:00) → WEB-SSO-PROVIDERS (D8 05:00) → FL-APPROVAL-CARDS (D8 16:00) → WEB-ACCOUNT-SETTINGS (D8 23:00)
- Agent 9: CON-PORTS-MISC (D1 07:00) → INF-FLUTTER-WORKSPACE (D1 14:00) → INF-HEALTHSHIM (D1 21:00) → INF-FAKES-PROVIDERS (D2 04:00) → POL-CEL (D3 20:00) → UIF-WEB-UI (D4 03:00) → UIF-WEB-SHELL (D4 14:00) → AUTH-GRANT-SYNC (D5 01:00) → TCH-RECORDER (D5 08:00) → SEED-BOTS (D5 19:00) → SEED-OPS (D6 06:00) → AUTH-PROVIDER-API (D6 17:00) → API-RUNS (D7 00:00) → WEB-MCP-SERVERS (D7 13:00) → WEB-POLICIES (D8 05:00) → WEB-APPROVAL-CARDS (D8 16:00) → WEB-PLAN-LIMITS (D8 23:00)
- Agent 10: CON-PORTS-MCP (D1 07:00) → INF-TELEMETRY-GO (D1 21:00) → INF-HUGOD-SKELETON (D2 04:00) → DB-MCP-SKILLS (D3 20:00) → AUTH-SSOKIT-DEP (D4 07:00) → BOX-SCREEN (D4 14:00) → AUTH-APIKEYS (D5 01:00) → INFER-PROXY (D5 08:00) → PKG-LINUX (D6 00:00) → API-MEMORY (D6 11:00) → TCH-SESSION (D6 22:00) → MOB-NATIVE (D7 13:00) → WEB-PUBLISHER (D8 05:00) → WEB-CREATE-BOT (D8 16:00) → WEB-ORG-MEMBERS (D8 23:00)
- Agent 11: CON-HTTPX (D1 21:00) → CON-OPENAPI-SYNC (D2 04:00) → DB-DEVICES (D3 20:00) → HA-LEASE (D4 07:00) → BOX-EXEC (D4 18:00) → API-ENTITLEMENTS (D5 01:00) → SEED-CORE (D5 12:00) → TCH-COMPILE (D5 19:00) → BRW-EXTRACT (D6 06:00) → AUTH-SCIM-GROUPS (D6 17:00) → API-TEACH (D7 00:00) → EXT-TAB (D7 13:00) → WEB-OPERATOR (D8 05:00) → FL-APPROVALS-INBOX (D8 16:00) → VER-ISOLATION (D8 23:00)
- Agent 12: INF-TOKENS (D1 21:00) → CON-SEED-FW (D2 04:00) → DB-BOTS (D3 20:00) → UIF-SIDECAR (D4 12:00) → MCP-REGISTRY (D4 23:00) → MCP-HTTP (D5 10:00) → MCP-OAUTH (D5 17:00) → MCP-GATEWAY (D6 04:00) → API-OFFLINE (D6 20:00) → VER-E2E-CORE (D7 13:00) → PKG-NATIVE (D8 05:00) → WEB-APPROVALS-INBOX (D8 16:00) → VER-A11Y-VISUAL (D8 23:00)
- Agent 13: INF-FAKES-MCP (D2 04:00) → UIF-FL-DATA (D3 20:00) → RTN-SCHED-CLOUD (D4 14:00) → SYNC-BLOBS (D5 01:00) → RUN-LOCALAPI (D5 08:00) → EXT-SHELL (D5 19:00) → API-APPROVALS (D6 06:00) → RUN-TOOLS-FS (D6 17:00) → API-SIGNIN (D7 00:00) → FL-ROSTER (D7 13:00) → FL-TEACH (D8 00:00) → MOB-PUSH (D8 11:00) → FL-DEVICES (D8 22:00)
- Agent 14: INF-READY (D2 04:00) → DB-BILLING (D3 20:00) → ENG-ANTHROPIC (D4 03:00) → OBS-DASH (D4 10:00) → POL-AUTOREVIEW (D4 17:00) → MEM-STORE (D5 00:00) → RUN-ASK (D5 11:00) → RTN-WEBHOOK (D5 18:00) → INFER-CREDITS (D6 05:00) → AUTH-LOGIN-CHOOSER (D6 16:00) → MEM-UPKEEP (D6 23:00) → WEB-ROSTER (D7 13:00) → WEB-TEACH (D8 00:00) → EXT-SEND (D8 11:00) → WEB-DEVICES (D8 22:00)
- Agent 15: DB-ROUTINES (D3 20:00) → ENG-OPENAI (D4 03:00) → MCP-SERVE (D4 10:00) → POL-AUDIT (D4 17:00) → RTN-RUN (D5 00:00) → AUTH-SCIM-USERS (D5 11:00) → PKG-WINDOWS (D5 22:00) → API-SKILLS (D6 09:00) → BRW-SIGNIN (D6 20:00) → WEB-BOT-PANEL (D7 13:00) → FL-SKILLS (D8 00:00) → EXT-EXTRAS (D8 11:00) → FL-MEMORY (D8 22:00)
- Agent 16: DB-APPROVALS (D3 20:00) → ENG-GOOGLE (D4 03:00) → PROV-FLY (D4 14:00) → API-BOTS (D5 01:00) → RTN-TOOLS (D5 17:00) → TUN-ROUTING (D6 00:00) → API-CHANNELS (D6 07:00) → RUN-COMPUTER-MODE (D6 18:00) → API-PUSH (D7 01:00) → FL-CREATE-BOT (D7 13:00) → WEB-SKILLS (D8 00:00) → VER-PW-JOURNEYS (D8 11:00) → WEB-MEMORY (D8 22:00)
- Agent 17: RUN-CLI (D3 20:00) → ENG-COMPAT (D4 07:00) → PROV-E2B (D4 14:00) → API-MCP (D5 01:00) → RTN-WATCH (D5 17:00) → ROS-CREATE (D6 04:00) → PKG-UPDATE (D6 15:00) → API-PLATFORM (D7 02:00) → FL-TERMINAL-FILES (D7 13:00) → FL-PLUGINS (D8 00:00) → VER-FL-INTEG (D8 11:00) → FL-AUDIT (D8 22:00)
- Agent 18: ENG-ACP (D3 20:00) → ENG-HUGOINF (D4 07:00) → AUTH-MATRIX-TEST (D4 14:00) → PROV-DOCKER (D4 21:00) → API-CONVERSATIONS (D5 04:00) → MCP-POLICY (D5 15:00) → SYNC-OUTBOX (D6 02:00) → API-PLUGINS (D6 09:00) → MCP-STDIO (D6 20:00) → WEB-TERMINAL-FILES (D7 13:00) → WEB-PLUGINS (D8 00:00) → VER-INJECTION (D8 11:00) → WEB-AUDIT (D8 22:00)

## Trigger table

| Ticket | Agent | Size | Start | Merge | Start when merged | Unlocks | Release |
| --- | --- | --- | --- | --- | --- | --- | --- |
| INF-REPO | 1 | M | D1 00:00 | D1 07:00 | — | INF-VERSION, INF-CI-LOCAL, INF-COMPOSE-CORE, INF-SECRETS, INF-GCP-BOOTSTRAP … | R0 |
| INF-VERSION | 2 | M | D1 07:00 | D1 14:00 | INF-REPO | INF-BUILDINFO-GO, INF-CI-CLOUD, INF-WEB-WORKSPACE, INF-FLUTTER-WORKSPACE | R0 |
| INF-GCP-BOOTSTRAP | 4 | M | D1 07:00 | D1 14:00 | INF-REPO | INF-TF-FOUNDATION | R0 |
| CON-PORTS-ENGINE | 8 | M | D1 07:00 | D1 14:00 | INF-REPO | G0-GATE, ENG-ANTHROPIC, ENG-OPENAI, ENG-GOOGLE, ENG-COMPAT … | R0 |
| CON-PORTS-MISC | 9 | M | D1 07:00 | D1 14:00 | INF-REPO | G0-GATE, API-OFFLINE, RTN-WEBHOOK, INFER-BIFROST, API-PUSH … | R0 |
| CON-PORTS-MCP | 10 | M | D1 07:00 | D1 14:00 | INF-REPO | G0-GATE, POL-KINDS, MCP-REGISTRY | R0 |
| CON-PORTS-CORE | 1 | L | D1 07:00 | D1 18:00 | INF-REPO | INF-SECRETS, CON-HTTPX, CON-SEED-FW, DB-CORE, DB-DEVICES … | R0 |
| INF-COMPOSE-CORE | 3 | L | D1 07:00 | D1 18:00 | INF-REPO | INF-COMPOSE-OTEL, INF-FAKES-LLM, INF-COMPOSE-BIFROST, INF-MIGRATE, INF-READY … | R0 |
| CON-CODEGEN | 5 | L | D1 07:00 | D1 18:00 | INF-REPO | CON-OPENAPI-SYNC, CON-EVENTS, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON, RUN-CLI … | R0 |
| INF-CI-LOCAL | 6 | L | D1 07:00 | D1 18:00 | INF-REPO | INF-CI-CLOUD, CON-SPEC-SYNC | R0 |
| CON-PORTS-COMPUTER | 7 | L | D1 07:00 | D1 18:00 | INF-REPO | G0-GATE, RUN-TOOLS-FS, BOX-IMAGE, PROV-DOCKER, PROV-FLY … | R0 |
| INF-BUILDINFO-GO | 2 | M | D1 14:00 | D1 21:00 | INF-VERSION | INF-MAKE-BUILD, INF-HEALTHSHIM, INF-FAKES-LLM, INF-MIGRATE, INF-TOKENS … | R0 |
| INF-WEB-WORKSPACE | 8 | M | D1 14:00 | D1 21:00 | INF-VERSION | G0-GATE, INF-FLEET, UIF-TOKENS, EXT-SHELL | R0 |
| INF-FLUTTER-WORKSPACE | 9 | M | D1 14:00 | D1 21:00 | INF-VERSION | G0-GATE, UIF-TOKENS, UIF-FL-DATA | R0 |
| INF-TF-FOUNDATION | 4 | L | D1 14:00 | D2 01:00 | INF-GCP-BOOTSTRAP | INF-IMAGES, INF-TF-DATA, INF-TF-GKE | R0 |
| INF-SECRETS | 1 | M | D1 18:00 | D2 01:00 | INF-REPO, CON-PORTS-CORE | INF-READY, INF-TF-DATA, INF-CLOUD-SKELETON, RUN-ASK | R0 |
| CON-EVENTS | 5 | M | D1 18:00 | D2 01:00 | CON-CODEGEN | G0-GATE, RUN-EVENTS, SYNC-INGEST, UIF-FL-DATA | R0 |
| CON-SPEC-SYNC | 6 | M | D1 18:00 | D2 01:00 | INF-CI-LOCAL | G0-GATE | R0 |
| INF-CI-CLOUD | 3 | L | D1 18:00 | D2 05:00 | INF-CI-LOCAL, INF-VERSION | INF-CI-SLOW, G0-GATE | R0 |
| INF-MAKE-BUILD | 2 | M | D1 21:00 | D2 04:00 | INF-BUILDINFO-GO | INF-IMAGES | R0 |
| INF-MIGRATE | 7 | M | D1 21:00 | D2 04:00 | INF-COMPOSE-CORE, INF-BUILDINFO-GO | INF-READY, CON-SEED-FW, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON, DB-CORE … | R0 |
| INF-FAKES-LLM | 8 | M | D1 21:00 | D2 04:00 | INF-BUILDINFO-GO, INF-COMPOSE-CORE | INF-FAKES-IDP, INF-FAKES-MCP, INF-FAKES-PROVIDERS, INF-COMPOSE-BIFROST | R0 |
| INF-HEALTHSHIM | 9 | M | D1 21:00 | D2 04:00 | INF-BUILDINFO-GO | INF-COMPOSE-OTEL, INF-COMPOSE-BIFROST | R0 |
| INF-TELEMETRY-GO | 10 | M | D1 21:00 | D2 04:00 | INF-BUILDINFO-GO | G0-GATE, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON, OBS-DASH | R0 |
| CON-HTTPX | 11 | M | D1 21:00 | D2 04:00 | CON-PORTS-CORE, INF-BUILDINFO-GO | CON-OPENAPI-SYNC, INF-CLOUD-SKELETON, INF-HUGOD-SKELETON | R0 |
| INF-TOKENS | 12 | M | D1 21:00 | D2 04:00 | INF-BUILDINFO-GO | INF-READY, RUN-CLI | R0 |
| INF-TF-GKE | 1 | M | D2 01:00 | D2 08:00 | INF-TF-FOUNDATION | INF-TF-EDGE, INF-TF-VERTEX, INF-TF-OTEL | R0 |
| INF-TF-DATA | 4 | L | D2 01:00 | D2 12:00 | INF-TF-FOUNDATION, INF-SECRETS | INF-DEPLOY | R0 |
| INF-COMPOSE-BIFROST | 5 | M | D2 04:00 | D2 11:00 | INF-COMPOSE-CORE, INF-HEALTHSHIM, INF-FAKES-LLM | INF-TF-VERTEX, INF-FLEET, INFER-BIFROST | R0 |
| INF-COMPOSE-OTEL | 6 | M | D2 04:00 | D2 11:00 | INF-COMPOSE-CORE, INF-HEALTHSHIM | INF-TF-OTEL, INF-FLEET | R0 |
| INF-FAKES-IDP | 7 | M | D2 04:00 | D2 11:00 | INF-FAKES-LLM | CON-VERIFY-HARNESS, AUTH-SSOKIT-DEP | R0 |
| INF-FAKES-MCP | 13 | M | D2 04:00 | D2 11:00 | INF-FAKES-LLM | G0-GATE | R0 |
| INF-READY | 14 | M | D2 04:00 | D2 11:00 | INF-COMPOSE-CORE, INF-MIGRATE, INF-SECRETS, INF-TOKENS | G0-GATE | R0 |
| INF-IMAGES | 2 | L | D2 04:00 | D2 15:00 | INF-MAKE-BUILD, INF-TF-FOUNDATION | INF-HELM, INF-RELEASE, BOX-IMAGE | R0 |
| INF-CLOUD-SKELETON | 8 | L | D2 04:00 | D2 15:00 | CON-CODEGEN, CON-HTTPX, INF-TELEMETRY-GO, INF-MIGRATE, INF-SECRETS | INF-FLEET, AUTH-ENFORCER, AUTH-START-CB, TUN-HUB | R0 |
| INF-FAKES-PROVIDERS | 9 | L | D2 04:00 | D2 15:00 | INF-FAKES-LLM | G0-GATE, PROV-DOCKER, PROV-FLY, PROV-E2B | R0 |
| INF-HUGOD-SKELETON | 10 | L | D2 04:00 | D2 15:00 | CON-CODEGEN, CON-HTTPX, INF-TELEMETRY-GO, INF-MIGRATE | G0-GATE, TUN-CLIENT, UIF-SIDECAR | R0 |
| CON-OPENAPI-SYNC | 11 | L | D2 04:00 | D2 15:00 | CON-CODEGEN, CON-HTTPX | G0-GATE, AUTH-XAUTHZ-LINT | R0 |
| CON-SEED-FW | 12 | L | D2 04:00 | D2 15:00 | CON-PORTS-CORE, INF-MIGRATE | G0-GATE, SEED-CORE | R0 |
| INF-CI-SLOW | 3 | M | D2 05:00 | D2 12:00 | INF-CI-CLOUD | G0-GATE | R0 |
| INF-TF-EDGE | 1 | L | D2 08:00 | D2 19:00 | INF-TF-GKE | INF-DEPLOY | R0 |
| INF-TF-OTEL | 7 | M | D2 11:00 | D2 18:00 | INF-TF-GKE, INF-COMPOSE-OTEL | INF-DEPLOY, OBS-DASH | R0 |
| CON-VERIFY-HARNESS | 5 | L | D2 11:00 | D2 22:00 | INF-COMPOSE-CORE, INF-FAKES-IDP | CON-TESTPLAN, WEB-LOGIN, WEB-ROSTER, WEB-CHAT, WEB-APPROVAL-CARDS … | R0 |
| INF-TF-VERTEX | 6 | L | D2 11:00 | D2 22:00 | INF-TF-GKE, INF-COMPOSE-BIFROST | INF-DEPLOY | R0 |
| INF-RELEASE | 4 | M | D2 15:00 | D2 22:00 | INF-IMAGES | G0-GATE | R0 |
| INF-HELM | 2 | L | D2 15:00 | D3 02:00 | INF-IMAGES | INF-DEPLOY | R0 |
| INF-FLEET | 3 | L | D2 15:00 | D3 02:00 | INF-CLOUD-SKELETON, INF-COMPOSE-BIFROST, INF-COMPOSE-OTEL, INF-WEB-WORKSPACE | G0-GATE | R0 |
| CON-TESTPLAN | 1 | M | D2 22:00 | D3 05:00 | CON-VERIFY-HARNESS | G0-GATE, VER-FL-INTEG, VER-ISOLATION, VER-INJECTION, VER-E2E-CORE … | R0 |
| INF-DEPLOY | 2 | L | D3 02:00 | D3 13:00 | INF-HELM, INF-TF-EDGE, INF-TF-DATA, INF-TF-VERTEX, INF-TF-OTEL | G0-GATE | R0 |
| G0-GATE | 1 | M | D3 13:00 | D3 20:00 | INF-READY, INF-DEPLOY, INF-RELEASE, INF-CI-CLOUD, INF-CI-SLOW, INF-TELEMETRY-GO … | DB-CORE, DB-DEVICES, DB-BOTS, DB-APPROVALS, DB-ROUTINES … | R0 |
| RUN-EVENTS | 3 | M | D3 20:00 | D4 03:00 | CON-EVENTS, CON-PORTS-CORE, G0-GATE | RUN-LOOP, SYNC-OUTBOX, G-API | R1 |
| ENG-CATALOG | 4 | M | D3 20:00 | D4 03:00 | CON-PORTS-ENGINE, G0-GATE | RUN-LOOP, G-API | R1 |
| DB-COMPUTERS | 6 | M | D3 20:00 | D4 03:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | PROV-LIFECYCLE, API-COMPUTERS, API-SIGNIN, API-PLATFORM, API-ENTITLEMENTS … | R1 |
| UIF-TOKENS | 7 | M | D3 20:00 | D4 03:00 | INF-WEB-WORKSPACE, INF-FLUTTER-WORKSPACE, G0-GATE | G-API, UIF-FL-UI, UIF-WEB-UI | R1 |
| POL-KINDS | 8 | M | D3 20:00 | D4 03:00 | CON-PORTS-MCP, G0-GATE | POL-ENGINE, BRW-ACTIONS, G-API | R1 |
| POL-CEL | 9 | M | D3 20:00 | D4 03:00 | CON-PORTS-CORE, G0-GATE | POL-ENGINE, G-API | R1 |
| DB-BILLING | 14 | M | D3 20:00 | D4 03:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | INFER-BIFROST, SEED-OPS, G-API | R1 |
| DB-ROUTINES | 15 | M | D3 20:00 | D4 03:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | RTN-FIRE, API-ROUTINES, SEED-BOTS, G-API | R1 |
| DB-APPROVALS | 16 | M | D3 20:00 | D4 03:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | POL-AUDIT, SYNC-INGEST, API-APPROVALS, API-AUDIT, API-POLICIES … | R1 |
| RUN-CONTEXT | 1 | L | D3 20:00 | D4 07:00 | CON-PORTS-ENGINE, CON-PORTS-CORE, G0-GATE | RUN-LOOP, G-API | R1 |
| BOX-IMAGE | 2 | L | D3 20:00 | D4 07:00 | INF-IMAGES, CON-PORTS-COMPUTER, G0-GATE | BOX-TRANSPORT, HA-COMPANION, G-API | R2 |
| DB-CORE | 5 | L | D3 20:00 | D4 07:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | AUTH-CASBIN-MODEL, AUTH-SSOKIT-DEP, API-ACCOUNTS, API-PUSH, G-API | R1 |
| DB-MCP-SKILLS | 10 | L | D3 20:00 | D4 07:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | MCP-REGISTRY, MCP-GATEWAY, SKL-LOADER, TCH-RECORDER, PLG-REGISTRY-API … | R1 |
| DB-DEVICES | 11 | L | D3 20:00 | D4 07:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | AUTH-DEVICE-CRED, SYNC-INGEST, SYNC-COMMANDS, SYNC-BLOBS, HA-LEASE … | R1 |
| RUN-CLI | 17 | L | D3 20:00 | D4 07:00 | CON-CODEGEN, INF-TOKENS, G0-GATE | RUN-SERVICE, MCP-SERVE, PLG-CLI, G-API | R1 |
| ENG-ACP | 18 | L | D3 20:00 | D4 07:00 | CON-PORTS-ENGINE, G0-GATE | G-API | R1 |
| DB-BOTS | 12 | XL | D3 20:00 | D4 12:00 | CON-PORTS-CORE, INF-MIGRATE, G0-GATE | SYNC-INGEST, MEM-STORE, API-BOTS, API-CONVERSATIONS, API-RUNS … | R1 |
| UIF-FL-DATA | 13 | XL | D3 20:00 | D4 12:00 | CON-CODEGEN, INF-FLUTTER-WORKSPACE, CON-EVENTS, G0-GATE | G-API, UIF-FL-SHELL, UIF-SIDECAR | R1 |
| RTN-FIRE | 7 | M | D4 03:00 | D4 10:00 | DB-ROUTINES, G0-GATE | RTN-SCHED-CLOUD, RTN-SCHED-LOCAL, RTN-WATCH, RTN-RUN, PLG-INSTALL … | R2 |
| ENG-ANTHROPIC | 14 | M | D4 03:00 | D4 10:00 | CON-PORTS-ENGINE, G0-GATE | G-API | R1 |
| ENG-OPENAI | 15 | M | D4 03:00 | D4 10:00 | CON-PORTS-ENGINE, G0-GATE | G-API | R1 |
| ENG-GOOGLE | 16 | M | D4 03:00 | D4 10:00 | CON-PORTS-ENGINE, G0-GATE | G-API | R1 |
| POL-ENGINE | 3 | L | D4 03:00 | D4 14:00 | POL-KINDS, POL-CEL, CON-PORTS-ENGINE, G0-GATE | POL-AUTOREVIEW, POL-CARDS, POL-AUDIT, POL-TAINT, BRW-SITEPOLICY … | R1 |
| PROV-LIFECYCLE | 6 | L | D4 03:00 | D4 14:00 | CON-PORTS-COMPUTER, DB-COMPUTERS, G0-GATE | BRW-SESSION, TCH-RECORDER, RTN-SCHED-CLOUD, G-API | R2 |
| INFER-BIFROST | 8 | L | D4 03:00 | D4 14:00 | CON-PORTS-MISC, DB-BILLING, INF-COMPOSE-BIFROST, G0-GATE | INFER-PROXY, G-API | R3 |
| UIF-WEB-UI | 9 | L | D4 03:00 | D4 14:00 | UIF-TOKENS, CON-CODEGEN, G0-GATE | G-API, UIF-WEB-SHELL, EXT-SEND | R1 |
| UIF-FL-UI | 4 | XL | D4 03:00 | D4 19:00 | UIF-TOKENS, G0-GATE | G-API, UIF-FL-CHAT | R1 |
| BOX-TRANSPORT | 2 | M | D4 07:00 | D4 14:00 | BOX-IMAGE, G0-GATE | BOX-EXEC, BOX-FILES, BOX-CHROME, BOX-SCREEN, BOX-PTY … | R2 |
| AUTH-CASBIN-MODEL | 5 | M | D4 07:00 | D4 14:00 | DB-CORE, G0-GATE | AUTH-ENFORCER, AUTH-MATRIX-TEST, AUTH-XAUTHZ-LINT, G-API | R1 |
| AUTH-SSOKIT-DEP | 10 | M | D4 07:00 | D4 14:00 | DB-CORE, INF-FAKES-IDP, G0-GATE | AUTH-DIRECTORY, AUTH-PROVIDER-STORE, G-API | R1 |
| ENG-COMPAT | 17 | M | D4 07:00 | D4 14:00 | CON-PORTS-ENGINE, G0-GATE | G-API | R1 |
| ENG-HUGOINF | 18 | M | D4 07:00 | D4 14:00 | CON-PORTS-ENGINE, G0-GATE | G-API | R1 |
| HA-LEASE | 11 | L | D4 07:00 | D4 18:00 | DB-DEVICES, CON-PORTS-CORE, G0-GATE | HA-COMPANION, G-API | R3 |
| RUN-LOOP | 1 | XL | D4 07:00 | D4 23:00 | RUN-EVENTS, RUN-CONTEXT, ENG-CATALOG, CON-PORTS-ENGINE, G0-GATE | RUN-PARK, RUN-TOOLS-FS, RUN-COMPUTER-MODE, RUN-LOCALAPI, BRW-SESSION … | R1 |
| RUN-SERVICE | 7 | M | D4 10:00 | D4 17:00 | RUN-CLI, G0-GATE | G-API | R1 |
| OBS-DASH | 14 | M | D4 10:00 | D4 17:00 | INF-TELEMETRY-GO, INF-TF-OTEL, G0-GATE | G-API | R1 |
| MCP-SERVE | 15 | M | D4 10:00 | D4 17:00 | RUN-CLI, G0-GATE | G-API | R2 |
| UIF-SIDECAR | 12 | L | D4 12:00 | D4 23:00 | UIF-FL-DATA, INF-HUGOD-SKELETON, G0-GATE | G-API, PKG-MACOS, PKG-WINDOWS, PKG-LINUX | R1 |
| AUTH-PROVIDER-STORE | 6 | M | D4 14:00 | D4 21:00 | AUTH-SSOKIT-DEP, G0-GATE | AUTH-START-CB, AUTH-PROVIDER-API, G-API | R1 |
| POL-TAINT | 8 | M | D4 14:00 | D4 21:00 | POL-ENGINE, G0-GATE | MEM-STORE, G-API | R1 |
| AUTH-MATRIX-TEST | 18 | M | D4 14:00 | D4 21:00 | AUTH-CASBIN-MODEL, G0-GATE | G-API | R1 |
| AUTH-ENFORCER | 2 | L | D4 14:00 | D5 01:00 | AUTH-CASBIN-MODEL, INF-CLOUD-SKELETON, G0-GATE | AUTH-PROVIDER-API, AUTH-GRANT-SYNC, AUTH-APIKEYS, AUTH-DEVICE-CRED, TUN-FORWARD … | R1 |
| BOX-CHROME | 3 | L | D4 14:00 | D5 01:00 | BOX-TRANSPORT, G0-GATE | BRW-SESSION, G-API | R2 |
| AUTH-DIRECTORY | 5 | L | D4 14:00 | D5 01:00 | AUTH-SSOKIT-DEP, G0-GATE | AUTH-START-CB, AUTH-GRANT-SYNC, AUTH-SCIM-USERS, G-API | R1 |
| UIF-WEB-SHELL | 9 | L | D4 14:00 | D5 01:00 | UIF-WEB-UI, G0-GATE | G-API, WEB-LOGIN, WEB-ROSTER, WEB-CHAT, WEB-APPROVAL-CARDS … | R1 |
| BOX-SCREEN | 10 | L | D4 14:00 | D5 01:00 | BOX-TRANSPORT, G0-GATE | BRW-LIVE, G-API | R2 |
| RTN-SCHED-CLOUD | 13 | L | D4 14:00 | D5 01:00 | RTN-FIRE, CON-PORTS-CORE, PROV-LIFECYCLE, G0-GATE | RTN-WEBHOOK, G-API | R2 |
| PROV-FLY | 16 | L | D4 14:00 | D5 01:00 | CON-PORTS-COMPUTER, BOX-TRANSPORT, INF-FAKES-PROVIDERS, G0-GATE | G-API | R2 |
| PROV-E2B | 17 | L | D4 14:00 | D5 01:00 | CON-PORTS-COMPUTER, BOX-TRANSPORT, INF-FAKES-PROVIDERS, G0-GATE | G-API | R2 |
| AUTH-XAUTHZ-LINT | 7 | M | D4 17:00 | D5 00:00 | CON-OPENAPI-SYNC, AUTH-CASBIN-MODEL, G0-GATE | G-API | R1 |
| POL-AUTOREVIEW | 14 | M | D4 17:00 | D5 00:00 | POL-ENGINE, CON-PORTS-ENGINE, G0-GATE | G-API | R1 |
| POL-AUDIT | 15 | M | D4 17:00 | D5 00:00 | POL-ENGINE, DB-APPROVALS, G0-GATE | G-API | R1 |
| BOX-EXEC | 11 | M | D4 18:00 | D5 01:00 | BOX-TRANSPORT, G0-GATE | G-API | R2 |
| UIF-FL-CHAT | 4 | XL | D4 19:00 | D5 11:00 | UIF-FL-UI, G0-GATE | G-API, UIF-FL-SHELL, PKG-NATIVE | R1 |
| BOX-FILES | 6 | M | D4 21:00 | D5 04:00 | BOX-TRANSPORT, G0-GATE | G-API | R2 |
| BOX-PTY | 8 | M | D4 21:00 | D5 04:00 | BOX-TRANSPORT, G0-GATE | G-API | R2 |
| PROV-DOCKER | 18 | M | D4 21:00 | D5 04:00 | CON-PORTS-COMPUTER, BOX-TRANSPORT, INF-FAKES-PROVIDERS, G0-GATE | G-API | R2 |
| RUN-PARK | 1 | M | D4 23:00 | D5 06:00 | RUN-LOOP, G0-GATE | RUN-ASK, RUN-LOCALAPI, POL-CARDS, ROS-DELEGATE, G-API | R1 |
| MCP-REGISTRY | 12 | L | D4 23:00 | D5 10:00 | CON-PORTS-MCP, DB-MCP-SKILLS, RUN-LOOP, G0-GATE | MCP-STDIO, MCP-HTTP, MCP-PASTE, MCP-POLICY, MCP-EXTRAS … | R2 |
| SKL-LOADER | 7 | M | D5 00:00 | D5 07:00 | DB-MCP-SKILLS, RUN-LOOP, G0-GATE | SKL-STORE, TCH-COMPILE, TCH-REPLAY, ROS-CREATE, HA-COMPANION … | R2 |
| MEM-STORE | 14 | L | D5 00:00 | D5 11:00 | DB-BOTS, RUN-LOOP, POL-TAINT, G0-GATE | MEM-UPKEEP, HA-COMPANION, G-API | R2 |
| RTN-RUN | 15 | L | D5 00:00 | D5 11:00 | RTN-FIRE, RUN-LOOP, G0-GATE | RTN-TOOLS, G-API | R2 |
| BRW-SESSION | 2 | M | D5 01:00 | D5 08:00 | BOX-CHROME, PROV-LIFECYCLE, RUN-LOOP, G0-GATE | BRW-SNAPSHOT, BRW-LIVE, TCH-RECORDER, G-API | R2 |
| AUTH-GRANT-SYNC | 9 | M | D5 01:00 | D5 08:00 | AUTH-ENFORCER, AUTH-DIRECTORY, G0-GATE | AUTH-SCIM-GROUPS, SEED-CORE, G-API | R1 |
| AUTH-APIKEYS | 10 | M | D5 01:00 | D5 08:00 | AUTH-ENFORCER, G0-GATE | AUTH-SCIM-USERS, INFER-PROXY, G-API | R1 |
| SYNC-BLOBS | 13 | M | D5 01:00 | D5 08:00 | DB-DEVICES, AUTH-ENFORCER, G0-GATE | RTN-WEBHOOK, PLG-REGISTRY-API, G-API | R1 |
| AUTH-DEVICE-CRED | 3 | L | D5 01:00 | D5 12:00 | AUTH-ENFORCER, DB-DEVICES, G0-GATE | TUN-CLIENT, TUN-HUB, G-API, EXT-SHELL | R1 |
| AUTH-START-CB | 5 | L | D5 01:00 | D5 12:00 | AUTH-DIRECTORY, AUTH-PROVIDER-STORE, INF-CLOUD-SKELETON, G0-GATE | AUTH-LOGIN-CHOOSER, SEED-CORE, G-API | R1 |
| API-ENTITLEMENTS | 11 | L | D5 01:00 | D5 12:00 | DB-COMPUTERS, AUTH-ENFORCER, G0-GATE | API-COMPUTERS, G-API | R1 |
| API-BOTS | 16 | XL | D5 01:00 | D5 17:00 | DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-MCP | 17 | XL | D5 01:00 | D5 17:00 | DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| ROS-CHANNELS | 6 | L | D5 04:00 | D5 15:00 | RUN-LOOP, G0-GATE | G-API | R2 |
| API-ACCOUNTS | 8 | L | D5 04:00 | D5 15:00 | DB-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-CONVERSATIONS | 18 | L | D5 04:00 | D5 15:00 | DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| POL-CARDS | 1 | L | D5 06:00 | D5 17:00 | POL-ENGINE, RUN-PARK, G0-GATE | SKL-STORE, TCH-REPLAY, RTN-TOOLS, G-API | R1 |
| PLG-BUNDLE | 7 | L | D5 07:00 | D5 18:00 | SKL-LOADER, G0-GATE | PLG-INSTALL, G-API | R3 |
| BRW-SNAPSHOT | 2 | L | D5 08:00 | D5 19:00 | BRW-SESSION, G0-GATE | BRW-ACTIONS, G-API | R2 |
| TCH-RECORDER | 9 | L | D5 08:00 | D5 19:00 | BRW-SESSION, PROV-LIFECYCLE, DB-MCP-SKILLS, G0-GATE | TCH-COMPILE, G-API | R2 |
| RUN-LOCALAPI | 13 | L | D5 08:00 | D5 19:00 | RUN-LOOP, RUN-PARK, G0-GATE | RUN-PARITY, G-API, EXT-SHELL | R1 |
| INFER-PROXY | 10 | XL | D5 08:00 | D6 00:00 | INFER-BIFROST, AUTH-APIKEYS, G0-GATE | INFER-CREDITS, G-API | R3 |
| MCP-HTTP | 12 | M | D5 10:00 | D5 17:00 | MCP-REGISTRY, G0-GATE | MCP-OAUTH, G-API | R2 |
| RUN-ASK | 14 | M | D5 11:00 | D5 18:00 | RUN-PARK, INF-SECRETS, G0-GATE | BRW-SIGNIN, MCP-EXTRAS, ROS-CREATE, G-API | R1 |
| UIF-FL-SHELL | 4 | L | D5 11:00 | D5 22:00 | UIF-FL-DATA, UIF-FL-CHAT, G0-GATE | G-API, FL-LOGIN, FL-ROSTER, FL-CHAT, FL-APPROVAL-CARDS … | R1 |
| AUTH-SCIM-USERS | 15 | L | D5 11:00 | D5 22:00 | AUTH-APIKEYS, AUTH-DIRECTORY, G0-GATE | AUTH-SCIM-GROUPS, G-API | R1 |
| SEED-CORE | 11 | M | D5 12:00 | D5 19:00 | CON-SEED-FW, AUTH-GRANT-SYNC, AUTH-START-CB, DB-COMPUTERS, G0-GATE | SEED-BOTS, G-API | R1 |
| TUN-CLIENT | 3 | L | D5 12:00 | D5 23:00 | AUTH-DEVICE-CRED, INF-HUGOD-SKELETON, G0-GATE | SYNC-OUTBOX, SYNC-COMMANDS, RTN-SCHED-LOCAL, HA-COMPANION, G-API | R1 |
| TUN-HUB | 5 | L | D5 12:00 | D5 23:00 | AUTH-DEVICE-CRED, INF-CLOUD-SKELETON, G0-GATE | TUN-ROUTING, TUN-FORWARD, SYNC-INGEST, SYNC-COMMANDS, G-API | R1 |
| BRW-LIVE | 6 | L | D5 15:00 | D6 02:00 | BRW-SESSION, BOX-SCREEN, G0-GATE | BRW-SIGNIN, G-API | R2 |
| MCP-POLICY | 18 | L | D5 15:00 | D6 02:00 | MCP-REGISTRY, POL-ENGINE, G0-GATE | G-API | R2 |
| API-COMPUTERS | 8 | XL | D5 15:00 | D6 07:00 | DB-COMPUTERS, CON-PORTS-COMPUTER, API-ENTITLEMENTS, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| RTN-TOOLS | 16 | M | D5 17:00 | D6 00:00 | RTN-RUN, POL-CARDS, G0-GATE | ROS-CREATE, G-API | R2 |
| SKL-STORE | 1 | L | D5 17:00 | D6 04:00 | SKL-LOADER, POL-CARDS, G0-GATE | SKL-IMPORT, TCH-SESSION, PLG-INSTALL, G-API | R2 |
| MCP-OAUTH | 12 | L | D5 17:00 | D6 04:00 | MCP-HTTP, G0-GATE | MCP-GATEWAY, G-API, EXT-EXTRAS | R2 |
| RTN-WATCH | 17 | L | D5 17:00 | D6 04:00 | RTN-FIRE, MCP-REGISTRY, G0-GATE | G-API | R2 |
| MCP-EXTRAS | 7 | L | D5 18:00 | D6 05:00 | MCP-REGISTRY, RUN-ASK, G0-GATE | G-API | R2 |
| RTN-WEBHOOK | 14 | L | D5 18:00 | D6 05:00 | RTN-SCHED-CLOUD, SYNC-BLOBS, CON-PORTS-MISC, G0-GATE | G-API | R2 |
| BRW-ACTIONS | 2 | L | D5 19:00 | D6 06:00 | BRW-SNAPSHOT, POL-KINDS, G0-GATE | BRW-EXTRACT, BRW-SIGNIN, BRW-SITEPOLICY, TCH-REPLAY, G-API … | R2 |
| SEED-BOTS | 9 | L | D5 19:00 | D6 06:00 | SEED-CORE, DB-BOTS, DB-ROUTINES, DB-MCP-SKILLS, G0-GATE | SEED-OPS, G-API | R1 |
| TCH-COMPILE | 11 | L | D5 19:00 | D6 06:00 | TCH-RECORDER, SKL-LOADER, G0-GATE | TCH-SESSION, G-API, EXT-EXTRAS | R2 |
| EXT-SHELL | 13 | L | D5 19:00 | D6 06:00 | RUN-LOCALAPI, AUTH-DEVICE-CRED, INF-WEB-WORKSPACE, G0-GATE | G-API, EXT-SEND, EXT-TAB, EXT-EXTRAS | R4 |
| PKG-MACOS | 4 | L | D5 22:00 | D6 09:00 | UIF-SIDECAR, UIF-FL-SHELL, G0-GATE | G-API, PKG-UPDATE | R4 |
| PKG-WINDOWS | 15 | L | D5 22:00 | D6 09:00 | UIF-SIDECAR, UIF-FL-SHELL, G0-GATE | G-API, PKG-UPDATE | R4 |
| SYNC-INGEST | 3 | L | D5 23:00 | D6 10:00 | DB-DEVICES, DB-BOTS, DB-APPROVALS, TUN-HUB, CON-EVENTS, G0-GATE | SYNC-CONFLICT, API-EVENTS, HA-PLACEMENT, G-API | R1 |
| HA-COMPANION | 5 | L | D5 23:00 | D6 10:00 | HA-LEASE, BOX-IMAGE, TUN-CLIENT, MEM-STORE, SKL-LOADER, G0-GATE | HA-PLACEMENT, G-API | R3 |
| TUN-ROUTING | 16 | M | D6 00:00 | D6 07:00 | TUN-HUB, G0-GATE | TUN-FORWARD, G-API | R1 |
| PKG-LINUX | 10 | L | D6 00:00 | D6 11:00 | UIF-SIDECAR, UIF-FL-SHELL, G0-GATE | G-API, PKG-UPDATE | R4 |
| SYNC-OUTBOX | 18 | M | D6 02:00 | D6 09:00 | RUN-EVENTS, TUN-CLIENT, G0-GATE | RTN-SCHED-LOCAL, G-API | R1 |
| SYNC-COMMANDS | 6 | L | D6 02:00 | D6 13:00 | DB-DEVICES, TUN-HUB, TUN-CLIENT, G0-GATE | SYNC-CONFLICT, API-OFFLINE, G-API | R1 |
| PLG-INSTALL | 1 | L | D6 04:00 | D6 15:00 | PLG-BUNDLE, MCP-REGISTRY, SKL-STORE, RTN-FIRE, G0-GATE | PLG-CLI, PLG-REGISTRY-API, PLG-FIRSTPARTY, G-API | R3 |
| ROS-CREATE | 17 | L | D6 04:00 | D6 15:00 | RUN-ASK, RTN-TOOLS, SKL-LOADER, G0-GATE | G-API | R2 |
| MCP-GATEWAY | 12 | XL | D6 04:00 | D6 20:00 | MCP-OAUTH, DB-MCP-SKILLS, AUTH-ENFORCER, G0-GATE | G-API | R2 |
| ROS-DELEGATE | 7 | L | D6 05:00 | D6 16:00 | RUN-PARK, POL-ENGINE, G0-GATE | G-API | R2 |
| INFER-CREDITS | 14 | L | D6 05:00 | D6 16:00 | INFER-PROXY, G0-GATE | G-API | R3 |
| TCH-REPLAY | 2 | L | D6 06:00 | D6 17:00 | SKL-LOADER, BRW-ACTIONS, POL-CARDS, G0-GATE | TCH-SESSION, PLG-FIRSTPARTY, G-API | R2 |
| SEED-OPS | 9 | L | D6 06:00 | D6 17:00 | SEED-BOTS, DB-APPROVALS, DB-BILLING, DB-DEVICES, G0-GATE | G-SEED, G-API | R1 |
| BRW-EXTRACT | 11 | L | D6 06:00 | D6 17:00 | BRW-ACTIONS, G0-GATE | G-API | R2 |
| API-APPROVALS | 13 | L | D6 06:00 | D6 17:00 | DB-APPROVALS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| TUN-FORWARD | 8 | M | D6 07:00 | D6 14:00 | TUN-HUB, TUN-ROUTING, AUTH-ENFORCER, G0-GATE | RUN-PARITY, API-OFFLINE, G-API | R1 |
| API-CHANNELS | 16 | L | D6 07:00 | D6 18:00 | DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-ROUTINES | 4 | L | D6 09:00 | D6 20:00 | DB-ROUTINES, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-SKILLS | 15 | L | D6 09:00 | D6 20:00 | DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-PLUGINS | 18 | L | D6 09:00 | D6 20:00 | DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-EVENTS | 3 | L | D6 10:00 | D6 21:00 | SYNC-INGEST, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| HA-PLACEMENT | 5 | L | D6 10:00 | D6 21:00 | HA-COMPANION, SYNC-INGEST, G0-GATE | G-API | R3 |
| API-MEMORY | 10 | L | D6 11:00 | D6 22:00 | DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-POLICIES | 6 | L | D6 13:00 | D7 00:00 | DB-APPROVALS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-COMPUTER-CTRL | 8 | L | D6 14:00 | D7 01:00 | CON-PORTS-CORE, CON-PORTS-COMPUTER, AUTH-ENFORCER, DB-COMPUTERS, G0-GATE | G-API | R1 |
| PKG-UPDATE | 17 | L | D6 15:00 | D7 02:00 | PKG-MACOS, PKG-WINDOWS, PKG-LINUX, G0-GATE | G-API | R4 |
| PLG-REGISTRY-API | 1 | XL | D6 15:00 | D7 07:00 | PLG-INSTALL, DB-MCP-SKILLS, SYNC-BLOBS, AUTH-ENFORCER, G0-GATE | G-API | R3 |
| BRW-SITEPOLICY | 7 | M | D6 16:00 | D6 23:00 | BRW-ACTIONS, POL-ENGINE, G0-GATE | G-API, EXT-TAB | R2 |
| AUTH-LOGIN-CHOOSER | 14 | M | D6 16:00 | D6 23:00 | AUTH-START-CB, G0-GATE | G-API | R1 |
| AUTH-PROVIDER-API | 9 | M | D6 17:00 | D7 00:00 | AUTH-PROVIDER-STORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| AUTH-SCIM-GROUPS | 11 | M | D6 17:00 | D7 00:00 | AUTH-SCIM-USERS, AUTH-GRANT-SYNC, G0-GATE | G-API | R1 |
| RUN-TOOLS-FS | 13 | M | D6 17:00 | D7 00:00 | RUN-LOOP, CON-PORTS-COMPUTER, G0-GATE | G-API | R1 |
| PLG-FIRSTPARTY | 2 | L | D6 17:00 | D7 04:00 | PLG-INSTALL, TCH-REPLAY, G0-GATE | G-API | R3 |
| RUN-COMPUTER-MODE | 16 | M | D6 18:00 | D7 01:00 | RUN-LOOP, G0-GATE | G-API | R1 |
| SYNC-CONFLICT | 4 | M | D6 20:00 | D7 03:00 | SYNC-INGEST, SYNC-COMMANDS, G0-GATE | G-API | R1 |
| API-OFFLINE | 12 | M | D6 20:00 | D7 03:00 | TUN-FORWARD, SYNC-COMMANDS, CON-PORTS-MISC, G0-GATE | G-API | R1 |
| BRW-SIGNIN | 15 | M | D6 20:00 | D7 03:00 | BRW-LIVE, RUN-ASK, BRW-ACTIONS, G0-GATE | G-API | R2 |
| MCP-STDIO | 18 | M | D6 20:00 | D7 03:00 | MCP-REGISTRY, G0-GATE | G-API | R2 |
| MCP-PASTE | 3 | M | D6 21:00 | D7 04:00 | MCP-REGISTRY, G0-GATE | G-API | R2 |
| SKL-IMPORT | 5 | M | D6 21:00 | D7 04:00 | SKL-STORE, G0-GATE | G-API | R2 |
| TCH-SESSION | 10 | M | D6 22:00 | D7 05:00 | TCH-COMPILE, TCH-REPLAY, SKL-STORE, G0-GATE | G-API | R2 |
| RTN-SCHED-LOCAL | 7 | M | D6 23:00 | D7 06:00 | RTN-FIRE, TUN-CLIENT, SYNC-OUTBOX, G0-GATE | G-API | R2 |
| MEM-UPKEEP | 14 | M | D6 23:00 | D7 06:00 | MEM-STORE, G0-GATE | G-API | R2 |
| PLG-CLI | 6 | M | D7 00:00 | D7 07:00 | PLG-INSTALL, RUN-CLI, G0-GATE | G-API | R3 |
| API-RUNS | 9 | M | D7 00:00 | D7 07:00 | DB-BOTS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-TEACH | 11 | M | D7 00:00 | D7 07:00 | DB-MCP-SKILLS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-SIGNIN | 13 | M | D7 00:00 | D7 07:00 | DB-COMPUTERS, CON-PORTS-CORE, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-AUDIT | 8 | M | D7 01:00 | D7 08:00 | DB-APPROVALS, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-PUSH | 16 | M | D7 01:00 | D7 08:00 | DB-CORE, CON-PORTS-MISC, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| API-PLATFORM | 17 | M | D7 02:00 | D7 09:00 | DB-COMPUTERS, AUTH-ENFORCER, G0-GATE | G-API | R1 |
| G-SEED | 4 | S | D7 03:00 | D7 07:00 | SEED-OPS, G0-GATE | G-API | R1 |
| G-API | 1 | S | D7 09:00 | D7 13:00 | G-SEED, DB-CORE, DB-DEVICES, DB-BOTS, DB-APPROVALS, DB-ROUTINES … | RUN-PARITY, FL-LOGIN, WEB-LOGIN, FL-ROSTER, WEB-ROSTER … | R1 |
| FL-ROSTER | 13 | L | D7 13:00 | D8 00:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-ROSTER | 14 | L | D7 13:00 | D8 00:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-BOT-PANEL | 15 | L | D7 13:00 | D8 00:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-CREATE-BOT | 16 | L | D7 13:00 | D8 00:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| FL-TERMINAL-FILES | 17 | L | D7 13:00 | D8 00:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-TERMINAL-FILES | 18 | L | D7 13:00 | D8 00:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-CHAT | 1 | XL | D7 13:00 | D8 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-CHAT | 2 | XL | D7 13:00 | D8 05:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-BOT-PANEL | 3 | XL | D7 13:00 | D8 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| FL-LIVE-COMPUTER | 4 | XL | D7 13:00 | D8 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-LIVE-COMPUTER | 5 | XL | D7 13:00 | D8 05:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-ROUTINES | 6 | XL | D7 13:00 | D8 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-ROUTINES | 7 | XL | D7 13:00 | D8 05:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-MCP-SERVERS | 8 | XL | D7 13:00 | D8 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-MCP-SERVERS | 9 | XL | D7 13:00 | D8 05:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| MOB-NATIVE | 10 | XL | D7 13:00 | D8 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| EXT-TAB | 11 | XL | D7 13:00 | D8 05:00 | EXT-SHELL, BRW-ACTIONS, BRW-SITEPOLICY, G-API | G-VERIFY | R4 |
| VER-E2E-CORE | 12 | XL | D7 13:00 | D8 05:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| FL-TEACH | 13 | L | D8 00:00 | D8 11:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-TEACH | 14 | L | D8 00:00 | D8 11:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-SKILLS | 15 | L | D8 00:00 | D8 11:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-SKILLS | 16 | L | D8 00:00 | D8 11:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-PLUGINS | 17 | L | D8 00:00 | D8 11:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-PLUGINS | 18 | L | D8 00:00 | D8 11:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-COMPANIONS | 1 | L | D8 05:00 | D8 16:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-COMPANIONS | 2 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-MODELS | 3 | L | D8 05:00 | D8 16:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-MODELS | 4 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-CHANNELS | 5 | L | D8 05:00 | D8 16:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-CHANNELS | 6 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-BILLING | 7 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-SSO-PROVIDERS | 8 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-POLICIES | 9 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-PUBLISHER | 10 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-OPERATOR | 11 | L | D8 05:00 | D8 16:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| PKG-NATIVE | 12 | L | D8 05:00 | D8 16:00 | UIF-FL-SHELL, UIF-FL-CHAT, G-API | G-VERIFY | R4 |
| MOB-PUSH | 13 | L | D8 11:00 | D8 22:00 | UIF-FL-SHELL, CON-PORTS-MISC, G-API | G-VERIFY | R4 |
| EXT-SEND | 14 | L | D8 11:00 | D8 22:00 | EXT-SHELL, UIF-WEB-UI, G-API | G-VERIFY | R4 |
| EXT-EXTRAS | 15 | L | D8 11:00 | D8 22:00 | EXT-SHELL, TCH-COMPILE, MCP-OAUTH, G-API | G-VERIFY | R4 |
| VER-PW-JOURNEYS | 16 | L | D8 11:00 | D8 22:00 | CON-VERIFY-HARNESS, G-API | G-VERIFY | R5 |
| VER-FL-INTEG | 17 | L | D8 11:00 | D8 22:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| VER-INJECTION | 18 | L | D8 11:00 | D8 22:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| RUN-PARITY | 5 | M | D8 16:00 | D8 23:00 | RUN-LOCALAPI, TUN-FORWARD, G-API | G-VERIFY | R1 |
| FL-LOGIN | 6 | M | D8 16:00 | D8 23:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-LOGIN | 7 | M | D8 16:00 | D8 23:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-APPROVAL-CARDS | 8 | M | D8 16:00 | D8 23:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-APPROVAL-CARDS | 9 | M | D8 16:00 | D8 23:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-CREATE-BOT | 10 | M | D8 16:00 | D8 23:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-APPROVALS-INBOX | 11 | M | D8 16:00 | D8 23:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-APPROVALS-INBOX | 12 | M | D8 16:00 | D8 23:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| VER-E2E-FAILOVER | 1 | L | D8 16:00 | D9 03:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| VER-LOAD | 2 | L | D8 16:00 | D9 03:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| VER-DEPLOY-DRILLS | 3 | L | D8 16:00 | D9 03:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| VER-DOCS | 4 | L | D8 16:00 | D9 03:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| FL-DEVICES | 13 | M | D8 22:00 | D9 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-DEVICES | 14 | M | D8 22:00 | D9 05:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-MEMORY | 15 | M | D8 22:00 | D9 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-MEMORY | 16 | M | D8 22:00 | D9 05:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-AUDIT | 17 | M | D8 22:00 | D9 05:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-AUDIT | 18 | M | D8 22:00 | D9 05:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-HEALTH | 5 | M | D8 23:00 | D9 06:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-HEALTH | 6 | M | D8 23:00 | D9 06:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| FL-ACCOUNT-SETTINGS | 7 | M | D8 23:00 | D9 06:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-ACCOUNT-SETTINGS | 8 | M | D8 23:00 | D9 06:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-PLAN-LIMITS | 9 | M | D8 23:00 | D9 06:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| WEB-ORG-MEMBERS | 10 | M | D8 23:00 | D9 06:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| VER-ISOLATION | 11 | M | D8 23:00 | D9 06:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| VER-A11Y-VISUAL | 12 | M | D8 23:00 | D9 06:00 | CON-TESTPLAN, G-API | G-VERIFY | R5 |
| FL-DEVICE-LINK | 1 | S | D9 03:00 | D9 07:00 | UIF-FL-SHELL, G-API | G-VERIFY | R4 |
| WEB-DEVICE-LINK | 2 | S | D9 03:00 | D9 07:00 | UIF-WEB-SHELL, CON-VERIFY-HARNESS, G-API | G-VERIFY | R4 |
| G-VERIFY | 1 | M | D9 07:00 | D9 14:00 | RUN-PARITY, FL-LOGIN, WEB-LOGIN, FL-ROSTER, WEB-ROSTER, FL-CHAT … |  | R5 |
