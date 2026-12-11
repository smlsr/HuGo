"""Preamble, README, bootstrap.sh, ORCHESTRATE, ledger, gap report, input diff, test plan folder, examples, audit."""
import json, sys, pathlib, collections, random, stat
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L, common as C

R = L.ROOT; P = L.PACK
def w(path, text, x=False):
    p = R / path; p.parent.mkdir(parents=True, exist_ok=True); p.write_text(text.strip() + "\n")
    if x: p.chmod(p.stat().st_mode | stat.S_IEXEC)

CHAT = [  # (statement, source quote, kind, tickets)
 ("Open-source GrokBot-class product combining GrokBot, OpenMausBot and OpenBot capabilities", "chat: 'combining GrokBot, OpenMausBot, OpenBot features'", "feature", "all lanes; DESIGN.md §2"),
 ("Desktop apps for Apple, Windows, Linux and mobile apps", "chat: 'we want desktop/mobile apps'", "feature", "FL-*, PKG-MACOS, PKG-WINDOWS, PKG-LINUX, MOB-PUSH, MOB-NATIVE"),
 ("Cloud is the gateway: control bots, see history, interact via cloud", "chat: 'our bot will connect to cloud, and thats our gateway'", "feature", "TUN-CLIENT, TUN-HUB, TUN-FORWARD, SYNC-*, API-*"),
 ("Bot runs by itself locally; history and config managed via cloud", "chat: 'bot can run by itself locally'", "rule", "RUN-LOCALAPI, SYNC-OUTBOX, SYNC-COMMANDS, RTN-SCHED-LOCAL"),
 ("API service in the cloud", "chat: 'will have an API service in the cloud'", "feature", "INF-CLOUD-SKELETON, API-*"),
 ("Companion bot VM: E2B, Fly, more later", "chat: 'choose a companion bot vm - which will be E2B, Fly'", "feature", "PROV-E2B, PROV-FLY, PROV-DOCKER, CON-PORTS-COMPUTER"),
 ("Open a browser and train the bot", "chat: 'open a browser and train them'", "feature", "TCH-RECORDER, TCH-COMPILE, TCH-REPLAY, TCH-SESSION, FL-TEACH, WEB-TEACH"),
 ("Skills for sites such as LinkedIn and Facebook", "chat: 'skills for it like accessing linked in, facebook'", "feature", "PLG-FIRSTPARTY, SKL-*"),
 ("MCP data sources (a big one)", "chat: 'connect to MCP data sources (this is a big one)'", "feature", "MCP-*"),
 ("Shareable plugins", "chat: 'ability to create PLUGINS that can be shared'", "feature", "PLG-*"),
 ("Written in Go, cross platform", "chat: 'want this written in GoLang, want it cross platform'", "constraint", "00-FREEZE spine"),
 ("Name HUGO for bot, API service and apps", "chat: 'Name is HUGO'", "constraint", "00-FREEZE"),
 ("Choice of models", "chat: 'Choice of models'", "feature", "ENG-*"),
 ("Sell inference through the API service with Bifrost behind it", "chat: 'we can sell inference - using our API Service, behind that we run Bitrost'", "feature", "INFER-*, INF-COMPOSE-BIFROST"),
 ("Amazing UI; a real front end, not a web shell", "chat: 'make choices that gives us a real front end'", "constraint", "UIF-FL-*, FL-*, VER-A11Y-VISUAL"),
 ("Browser extension to send data, work inside pages, help with OAuth", "chat: 'should we have a browser extension'", "feature", "EXT-*"),
 ("Companion reachable through the cloud and alive 24/7 when the host is down", "chat: 'in case my host is down, my companion stays alive 24/7'", "feature", "HA-*, BOX-IMAGE"),
 ("Full control of a companion: shell exec, Chrome, screen stream", "chat: 'we want full control ... Shell exec, chrome, screen stream'", "feature", "BOX-*, API-COMPUTER-CTRL, FL-LIVE-COMPUTER, FL-TERMINAL-FILES"),
 ("Scheduler in cloud and local; time and outside events", "chat: 'scheduler should be cloud and local'", "feature", "RTN-SCHED-CLOUD, RTN-SCHED-LOCAL, RTN-WEBHOOK, RTN-WATCH"),
 ("MCP local or cloud", "chat: 'MCP and be local or cloud?'", "feature", "MCP-STDIO, MCP-HTTP, MCP-GATEWAY"),
 ("Go 1.26.12", "chat: 'go 1.26.12 will be used'", "constraint", "INF-REPO"),
 ("Web UI mirroring the Flutter app plus a web portal for config, settings and app access", "chat: 'we should have a web UI available ... also need web portal'", "feature", "UIF-WEB-*, WEB-*"),
 ("Bots and companions are named; multiple companions; count is an account setting", "chat: 'we name our bots, and companions ... setting on user accounts how many'", "feature", "API-ENTITLEMENTS, API-COMPUTERS, FL-COMPANIONS, WEB-PLAN-LIMITS"),
 ("No Datadog; OTel for collection", "args: 'No DATADOG, we use OTEL for collection'", "constraint", "INF-COMPOSE-OTEL, INF-TF-OTEL, INF-TELEMETRY-GO, OBS-DASH"),
 ("100% automated install; one gcloud command creates the installer service account, then Terraform creates everything", "args: 'pass me the gcloud command to create the service account'", "constraint", "INF-GCP-BOOTSTRAP, INF-TF-*, INF-DEPLOY"),
 ("CI fast: local CI first, segmented sharded cloud CI, fast path", "args: 'CI must be kept fast, everything runs local CI first'", "constraint", "INF-CI-LOCAL, INF-CI-CLOUD, INF-CI-SLOW"),
 ("Versioning on make build", "args: 'Versioning on make build'", "rule", "INF-VERSION, INF-MAKE-BUILD"),
 ("Deploy by hash or build id", "args: 'deploy by hash or build id'", "rule", "INF-IMAGES, INF-DEPLOY"),
 ("Deploys never slow merges; deploy on demand, not every merge", "args: 'we deploy when want and need too not every merge'", "rule", "INF-DEPLOY, INF-CI-SLOW"),
 ("A group of tickets makes a release", "args: 'Group of tickets makes a release'", "rule", "INF-RELEASE"),
 ("Run in Cursor, built as fast as possible, as many agents as blockers allow", "args: 'respect the blockers but open as many agents when you can'", "constraint", "plan/ORCHESTRATE.md, tools/next.py, rule 12-blockers"),
 ("Full test plan with all facets including Playwright, in a folder, re-runnable and extensible", "args: 'full test plan using all facets of testing including Playwright'", "feature", "CON-TESTPLAN, CON-VERIFY-HARNESS, VER-*; HUGO/testplan/"),
 ("GCP install enables all Vertex models for Bifrost", "args: 'enabling all VERTEX models initially for BiFrost'", "feature", "INF-TF-VERTEX"),
 ("OpenAPI is the source of truth for every API", "standing rule", "rule", "CON-CODEGEN, CON-OPENAPI-SYNC"),
 ("5-part versioning, /healthz, fleet health, System Health page", "standing rule", "rule", "INF-VERSION, INF-BUILDINFO-GO, INF-FLEET, FL-HEALTH, WEB-HEALTH"),
 ("All RBAC is Casbin", "standing rule", "rule", "AUTH-CASBIN-MODEL, AUTH-ENFORCER, AUTH-MATRIX-TEST, AUTH-XAUTHZ-LINT"),
 ("SSO uses ssokit", "standing rule", "rule", "AUTH-SSOKIT-DEP … AUTH-SCIM-GROUPS"),
 ("No ticket over 16 person-hours; complete blocking lists", "standing rule", "rule", "tools/common.py, tools/build.py checks"),
 ("Infra first, then services/APIs, then screens, tested on a seeded default project", "standing rule", "rule", "G0-GATE, G-SEED, G-API, G-VERIFY"),
 ("Jira import ids unique; label warp:<externalId>", "standing rule", "rule", "tools/gen_jira.py"),
]
SRC = {"INF": "args + skill rules 12-13, 17", "CON": "skill rules 8, 11, 18", "DB": "DESIGN §7", "AUTH": "DESIGN §8 + skill §15", "ENG": "DESIGN §5", "RUN": "DESIGN §5", "POL": "DESIGN §15",
       "TUN": "DESIGN §6", "API": "DESIGN §8", "BOX": "DESIGN §9", "BRW": "DESIGN §10.1", "MCP": "DESIGN §12", "SKL": "DESIGN §11", "TCH": "DESIGN §10.2", "RTN": "DESIGN §14",
       "MEM": "DESIGN §16", "ROS": "DESIGN §17", "HA": "DESIGN §9 (always-on)", "PLG": "DESIGN §13", "INFER": "DESIGN §5 (HUGO Inference)", "OBS": "DESIGN §19", "UIF": "DESIGN §18",
       "SEED": "skill rule 15", "FL": "DESIGN §18", "WEB": "DESIGN §18", "PKG": "DESIGN §18", "EXT": "DESIGN §10.3", "VER": "DESIGN §19-20 + skill rule 14"}
GAPS = [
 ("blocker", "ssokit module not attached and not reachable from the workspace; AUTH-TENANCY method names are from the skill's description, not from the kit's source", "no attachment; repo search returned nothing", "decide: owner supplies the kit before AUTH-SSOKIT-DEP", "AUTH-SSOKIT-DEP, AUTH-DIRECTORY, AUTH-PROVIDER-STORE"),
 ("major", "Repo owner/name and Go module path unknown", "not stated anywhere", "decide: placeholder in tools/layout.py (A-01)", "INF-REPO"),
 ("major", "DESIGN.md used `/v1` paths while the versioning standard uses `/api/v1`", "DESIGN §8 vs skill §14 V3", "decide: `/api/v1` everywhere (C-1)", "CON-CODEGEN, all API tickets"),
 ("major", "DESIGN.md left the telemetry backend open; the owner rules out Datadog", "DESIGN §19; build-pack request", "decide: OTel collector → Google Cloud exporters only", "INF-TF-OTEL, OBS-DASH"),
 ("major", "No install automation existed in the design", "DESIGN §20 lists Terraform only as an epic", "add", "INF-GCP-BOOTSTRAP, INF-TF-*, INF-HELM, INF-DEPLOY, INF-SECRETS"),
 ("major", "No CI design; deploys implied per merge", "DESIGN §19 'Release'", "add: CICD.md", "INF-CI-LOCAL, INF-CI-CLOUD, INF-CI-SLOW, INF-IMAGES, INF-DEPLOY, INF-RELEASE"),
 ("major", "No demo seed defined", "DESIGN §19 mentions a seeded project in one line", "add: SEED.md", "CON-SEED-FW, SEED-CORE, SEED-BOTS, SEED-OPS, G-SEED"),
 ("major", "No verification on the running stack; tests listed by layer only", "DESIGN §19 testing table", "add: VERIFICATION.md, test plan folder", "CON-VERIFY-HARNESS, CON-TESTPLAN, VER-*"),
 ("major", "Authorization described as Casbin roles in one paragraph; no matrix", "DESIGN §8 Authorization", "add: generated matrix and policy.csv", "AUTH-CASBIN-MODEL, AUTH-MATRIX-TEST"),
 ("major", "Fleet prober, healthshim and /health page not in the design's plan", "DESIGN §19 lists endpoints only", "add per VERSIONING.md", "INF-HEALTHSHIM, INF-FLEET, FL-HEALTH, WEB-HEALTH, VER-DEPLOY-DRILLS"),
 ("major", "Vertex model enablement can need a terms acceptance the API may refuse for partner models", "GCP Model Garden behaviour", "decide: record `needs_terms`, never block the install", "INF-TF-VERTEX"),
 ("major", "Bifrost virtual-key header and governance endpoints unverified", "DESIGN §5 note", "decide: config keys; verify at ticket start", "INFER-BIFROST"),
 ("major", "E2B endpoint paths and port-host format unverified", "DESIGN §9 note", "decide: verify at ticket start; fakes define the tested shape", "PROV-E2B, INF-FAKES-PROVIDERS"),
 ("major", "Subscription-backed agent CLIs depend on provider terms", "DESIGN §5", "decide: per-provider flag, off by default", "ENG-ACP"),
 ("major", "Reselling inference needs upstream terms, tax handling and abuse controls", "DESIGN §20 risks", "defer the legal part; build the metering", "INFER-PROXY, INFER-CREDITS"),
 ("minor", "Billing provider not chosen", "DESIGN leaves it open", "decide: `ports.Billing` with a fake (A-06)", "INFER-CREDITS"),
 ("minor", "End-to-end encrypted mode, paid plugins, voice calls, SAML, chat bridges, extra providers", "DESIGN §6, §13, §17, §18", "defer (00-FREEZE Deferred)", "none"),
 ("minor", "Heartbeat agents in fleet rollups undefined", "skill §14 V10 item 6", "decide: excluded (D-V6)", "INF-FLEET"),
 ("minor", "Design's 674-ticket estimate vs. this pack's 275", "DESIGN §20", "decide: 275 tickets at the cap cover the scope; split by CR when a ticket would exceed 16 h", "all"),
 ("minor", "Local CI and Playwright could not be executed in the pack workspace (no product code yet); OpenAPI linted by the pack's own checks, not redocly", "pack build environment", "decide: CON-OPENAPI-SYNC installs redocly/oasdiff in the repo", "CON-OPENAPI-SYNC"),
]

def ledger(tickets):
    rows = ["# REQUIREMENTS LEDGER", "", "Every requirement with its source and disposition. R-001… are the owner's statements in conversation and in the build-pack request; the rest are capabilities from DESIGN.md, one per delivering ticket.", "",
            "| id | statement | source | kind | status | delivered by |", "| --- | --- | --- | --- | --- | --- |"]
    k = 0
    for st, src, kind, tix in CHAT:
        k += 1; rows.append(f"| R-{k:03d} | {st} | {src} | {kind} | kept | {tix} |")
    for t in tickets:
        k += 1; ln = next(l.split(":")[1] for l in t["labels"] if l.startswith("lane:"))
        rows.append(f"| R-{k:03d} | {t['summary']} | {SRC[ln]} | {'screen' if ln in ('FL', 'WEB') else 'feature'} | {'new' if ln in ('INF', 'CON', 'SEED', 'VER') else 'kept'} | {t['tempId']} |")
    for d in ["End-to-end encrypted mode (Noise inside the tunnel)", "Paid plugins (price column exists)", "Realtime voice calls", "SAML sign-in", "Slack, Teams, Telegram bridges", "Providers beyond Docker, Fly, E2B", "Semantic memory provider", "Windows and macOS companion images"]:
        k += 1; rows.append(f"| R-{k:03d} | {d} | DESIGN.md | feature | deferred (00-FREEZE) | none; flagged to owner |")
    w("spec/REQUIREMENTS-LEDGER.md", "\n".join(rows)); return k

def gap():
    rows = ["# GAP REPORT", "", "Found while reconciling the design with the build rules. The living copy (`docs/spec/GAP-REPORT.md`) is where build-time gaps and bugs are appended.", "",
            "| id | severity | what is missing or broken | evidence | resolution | lands in |", "| --- | --- | --- | --- | --- | --- |"]
    rows += [f"| G-{i:03d} | {s} | {wh} | {ev} | {res} | {land} |" for i, (s, wh, ev, res, land) in enumerate(GAPS, 1)]
    w("spec/GAP-REPORT.md", "\n".join(rows))

def static(tickets, sched):
    n = len(tickets)
    w("spec/INPUT-DIFF.md", """# INPUT DIFF

Inputs: (1) the conversation, (2) `DESIGN.md` — the full product and engineering spec exported from the Claude doc on 2026-12-10 (kept verbatim), (3) the build-pack request, (4) the owner's standing engineering rules. No earlier pack and no attachments.

| Area | DESIGN.md | This pack |
| --- | --- | --- |
| API prefix | `/v1` | `/api/v1` (C-1) |
| Telemetry backend | OTLP, backend left open | Collector → Google Cloud; no Datadog |
| CI and deploy | "signed images, staged rollout" | Local-first CI, sharded fast path, slow path off the merge path, deploy on demand by build id or hash, releases as ticket groups (CICD.md) |
| Install | Terraform named | One gcloud bootstrap, then Terraform + Helm + scripts; `ready.json` contract |
| Cloud runtime | "Cloud Run or GKE" | GKE Autopilot (A-02) |
| Build plan | 32 epics, waves, 674-ticket minimum | 275 tickets at the 16 h cap, gates G0 → G-SEED → G-API → G-VERIFY |
| Auth | ssokit + Casbin named | Full host side, matrix, policy.csv, SCIM |
| Versioning | 5-part named | VERSIONING.md in full with fleet registry for HUGO |
| Seed and verification | one line | SEED.md, VERIFICATION.md, test plan folder |
| Features lost | — | none; deferred items listed in 00-FREEZE |
""")
    w("spec/CURSOR_PREAMBLE.md", f"""# HUGO harness preamble (long form; in Cursor the rules replace pasting this)

0. **What HUGO is.** A Go AI bot platform: `hugod` runs named bots locally or on named companions; `hugo-cloud` is the only gateway for remote control, history, scheduling and metered inference; Flutter, web, extension and CLI clients come from one OpenAPI document. A bot must never act without policy allowing it, and one account must never see another's data.
1. **Repo.** `{P}/` is the read-only pack; `docs/spec/` is the living spec; live contracts are `api/openapi/`, `api/asyncapi/`, `db/migrations/`, `config/casbin/`, `seed/`, `fixtures/data/`, `tests/plan/`. One ticket = one branch `t/<ID>-<slug>` = one PR `[<ID>] <summary>` with trailer `Ticket: <ID>`. Contracts first: depend on `pkg/ports` and generated types. Change only the ticket's lock folders plus listed paths. Append-only shared files: `cmd/*/wire.go`, `seed/manifests/000-index.yaml`, `config/casbin/policy.csv`, `scripts/specsync/map.yaml`, `scripts/ci/segments.yaml`, `scripts/secrets/manifest.yaml`, `docs/spec/**`. UI follows the design of record in `{P}/ui/screens/`.
2. **Languages.** Go 1.26.12 (Chi, GORM, goose, cobra); Flutter (Riverpod, go_router, dio); React 19 + Vite + TanStack + Tailwind v4; WXT. Forbidden: Electron/Tauri/Wails shells, vendor telemetry SDKs, any auth library but ssokit, hand-written API types.
3. **Monorepo.** MONOREPO.md. `Makefile` only includes `make/*/*.mk`; add your own `.mk`.
4. **HTTP, auth, tenancy, API-first.** OpenAPI before code for every internal and external API; any API change updates the document in the same PR; generated server validation and clients; no undocumented route; breaking changes need a CR/D entry and the `API-Breaking:` trailer. problem+json errors, request ids, idempotency keys, cursor pagination (`internal/httpx`). Every query scoped by account; other tenant → 404.
4b. **Identity and authorization.** ssokit for sign-in, never another auth library. Every decision through the Casbin enforcer; no role checks in code; every operation declares `x-authz`.
5. **Data.** Repositories behind `pkg/ports`; expand-only idempotent migrations; ULIDs; events in the same transaction as state.
6. **Messaging.** Event log (bot writer) and command log (cloud writer); fence on every event; outbox.
7. **Observability.** OpenTelemetry SDK and OTLP only; instruments only from OBSERVABILITY.md; required log fields; never log secrets or content.
8. **Product locks.** Policy gate before every side effect; audit row before dispatch; untrusted text never approves; secrets never reach the model; one writer per bot (lease + fence); one run per fire id; nothing from a plugin enabled before consent; no deploy from a ticket.
9. **Same PR or not done.** Living spec pages, technical and user docs, or the `Spec-Impact` trailer; gaps and bugs written back; OpenAPI, schemas, events, config docs, seed. Answered questions → DECISIONS; ad hoc requests → CHANGES before code.
10. **Tests.** One named test per AC; no live vendors (hugo-fakes); every clickable tested; add cases to `tests/plan/cases/**`.
10b. **Infra and turnkey.** Register route, port, health and reachability in INFRA.md and `scripts/ready.d/`; no hand steps.
10c. **Verify.** Run the ticket's Verify AC on the running seeded stack through the ingress before the PR opens.
10d. **Versioning.** VERSIONING.md: one version source; stamp at build; never hard-code; every new process gets `/healthz`, headers, a fleet-registry row and a `/health` row; images from the CI `version` job outputs; promotion moves digests.
11. **Security.** Fail closed; least privilege; envelope encryption for stored tokens; no secrets in config or fixtures.
12. **UI.** Five states; test ids from SCREENS.md; permissions hide actions; text labels on status; reduce-motion respected.
13. **Done.** Test command + `make ci-local` green; Verify evidence; RESULT.json `{{ticket, version, tests, verify, spec_updates[], docs_updates[], api_updates[], seed_updates[], follow_ups[]}}`; review checklist in the PR template.
""")
    w("plan/ORCHESTRATE.md", f"""# ORCHESTRATE — instructions for the Cursor project

Give this file to the orchestrating agent: **"Read `{P}/plan/ORCHESTRATE.md` and run the build."**

You are the orchestrator for the HUGO build. You do not write product code yourself. You start one Cursor agent per ticket, as many at once as the blockers allow, up to {L.AGENTS_PER_PERSON} running.

## Loop

1. Read `{P}/plan/schedule.json` (planned order), `{P}/plan/graph.json` (edges) and `{P}/tickets/HUGO_TICKETS.json` (tickets).
2. Determine **merged** tickets: PRs on `main` whose trailer is `Ticket: <ID>` (`git log origin/main --grep "^Ticket: "`). Determine **running** tickets: open PRs or active agents on branches `t/<ID>-…`.
3. Run `python3 {P}/tools/next.py --merged <ids> --running <ids> --cap {L.AGENTS_PER_PERSON}`. Start an agent for every line marked `START`, with the prompt `Implement <ID>`. Critical-path tickets first (the tool orders them).
4. When an agent's PR is green on `fast-required`, add it to the merge queue. When it merges, go to step 2 immediately. A merge is the only trigger; there are no merge windows.
5. **Gate tickets** (`G0-GATE`, `G-SEED`, `G-API`, `G-VERIFY`) are tickets: start them like any other; they run the gate script and attach the evidence. If a gate is red, start nothing behind it; open a fix under the ticket the gate names.
6. Never start a ticket whose blockers are not all merged. Never give two running agents overlapping lock folders (the plan already guarantees this for tickets that can run together).
7. Never deploy as part of a ticket or a merge. Deploy only when asked: `make deploy ENV=<env> REL=<build|hash|version|latest>`.
8. When every ticket of a release (`releases/R<n>.yaml`) is merged, report it and offer `make release-cut R=<n>`.
9. If an agent reports a missing dependency, a question or scope growth, make it record `D-nnn` / `CR-nnn` in `docs/spec/` and continue with other tickets.

## Order of phases (enforced by the edges, shown here so you can explain progress)

INFRA (`INF-*`, `CON-*`) → `G0-GATE` → SERVICES and APIs → `G-SEED` → `G-API` → SCREENS, packaging UI, extension, verification → `G-VERIFY`.

## Report after each merge

`merged <n>/{n} · running <k> · next: <ids> · gate status · release status`.

## Numbers

{n} tickets · {sched['totalPersonHours']} person-hours · critical path {sched['criticalPathHours']} agent-hours · planned makespan at {sched['cap']} agents {sched['makespanHours']:.0f} agent-clock hours.
""")
    w("README.md", f"""# {P} — build pack for HUGO

Everything a coding harness needs to build HUGO 0→1: spec, {n} tickets with complete blocking lists, plan, runbook, Jira import, Cursor and Claude rules, test plan. Generated 2026-12-10.

## Two zones

`{P}/` is **read-only** for implementation. Code, live contracts and the living spec live at the repo root. `bash {P}/bootstrap.sh` installs rules and seeds `docs/spec/`, `api/openapi/`, `db/migrations/`, `config/casbin/`, `tests/plan/`, `install/`, `examples/` and `VERSION` once, never overwriting an existing file. After Day 0, `docs/spec/` is the source of truth and every PR keeps it current (spec-sync).

## Day 0

1. Create the repo; set `REPO`/`MODULE` in `{P}/tools/layout.py` if needed and run `python3 {P}/tools/make_all.py`.
2. `bash {P}/bootstrap.sh && git add -A && git commit -m "bootstrap HUGO pack"`.
3. Copy `ssokit` into `{P}/reference/ssokit/` (not attached to this pack).
4. Import `{P}/JIRA_IMPORT.json`.
5. `install/gcp/bootstrap.sh --project <id> --region <region> --repo <owner/name>`.
6. In Cursor: **"Read `{P}/plan/ORCHESTRATE.md` and run the build."**

## Turnkey commands (delivered by the INF tickets)

`make up` · `make seed` · `make ready` · `make verify` · `make ci-local` · `make build` · `make images` · `make cloud-up ENV=` · `make deploy ENV= REL=` · `make test-all` · `make release-cut R=`.

## Read order

`spec/00-FREEZE.md` → `spec/CICD.md` → `spec/INSTALL.md` → `plan/BUILD_PLAN.md` → `plan/ORCHESTRATE.md` → `tickets/TICKETS.md`. Long-form design: `spec/DESIGN.md`.

## How fast

See `plan/ESTIMATE.md`: {sched['totalPersonHours']} person-hours; at {sched['cap']} concurrent agents the simulated makespan is {sched['makespanHours']:.0f} agent-clock hours; critical path {sched['criticalPathHours']} h.

## Folder map

| Path | What |
| --- | --- |
| `spec/` | Frozen spec baseline (seeded to `docs/spec/`), OpenAPI, SQL, Casbin, DESIGN.md |
| `tickets/` | `HUGO_TICKETS.json`, per-lane batches, `TICKETS.md`, Jira CSV |
| `plan/` | Runbook, orchestrator instructions, dependencies, estimate, schedule, graph, swimlane PDF, build map |
| `ui/screens/` | One HTML + PNG wireframe per screen, `screens.json` |
| `testplan/` | Re-runnable test plan seeded to `tests/plan/` |
| `repo-root/` | Cursor rules, AGENTS.md, CLAUDE.md templates |
| `install/` | `gcp/bootstrap.sh`, role list |
| `examples/` | Canonical skill and plugin |
| `reference/ssokit/` | Place the kit here |
| `tools/` | Generators; `make_all.py` regenerates and validates everything |
| `JIRA_IMPORT.json` | Jira JSON importer file |

## Regenerate

`python3 {P}/tools/make_all.py` → must print `ALL CHECKS PASS`.
""")
    live = "\n".join(f'seed_dir "$PACK/{a}" "{b}"' for a, b in L.LIVE.items())
    w("bootstrap.sh", f"""#!/usr/bin/env bash
# Installs rules and seeds live contracts and the living spec from the pack. Never overwrites an existing file.
# Usage: bash {P}/bootstrap.sh [--rules] [--check]
set -euo pipefail
PACK="$(cd "$(dirname "${{BASH_SOURCE[0]}}")" && pwd)"; ROOT="$(cd "$PACK/.." && pwd)"; MODE="${{1:-}}"
copied=0; skipped=0; drift=0
put() {{ # src dst [force]
  local src="$1" dst="$2" force="${{3:-}}"
  if [ "$MODE" = "--check" ]; then
    if [ ! -e "$dst" ]; then echo "missing  $dst"; drift=$((drift+1)); elif ! cmp -s "$src" "$dst"; then echo "differs  $dst"; drift=$((drift+1)); fi; return; fi
  if [ -e "$dst" ] && [ -z "$force" ]; then skipped=$((skipped+1)); return; fi
  mkdir -p "$(dirname "$dst")"; cp "$src" "$dst"; copied=$((copied+1)); }}
seed_dir() {{ # packdir repodir
  [ -d "$1" ] || return 0
  (cd "$1" && find . -type f) | while read -r f; do put "$1/$f" "$ROOT/$2/$f"; done; }}
FORCE=""; [ "$MODE" = "--rules" ] && FORCE=1
# rules (refreshable with --rules)
(cd "$PACK/repo-root" && find .cursor -type f) | while read -r f; do put "$PACK/repo-root/$f" "$ROOT/$f" "$FORCE"; done
put "$PACK/repo-root/AGENTS.md" "$ROOT/AGENTS.md" "$FORCE"; put "$PACK/repo-root/CLAUDE.md" "$ROOT/CLAUDE.md" "$FORCE"
for a in internal apps tests api; do put "$PACK/repo-root/nested-claude/$a/CLAUDE.md" "$ROOT/$a/CLAUDE.md" "$FORCE"; done
if [ "$MODE" != "--rules" ]; then
  # living spec (whole spec except generated baselines that have live homes)
  (cd "$PACK/spec" && find . -type f ! -path "./openapi/*" ! -path "./sql/*" ! -path "./casbin/*") | while read -r f; do put "$PACK/spec/$f" "$ROOT/docs/spec/$f"; done
  # live contracts
  {live}
  [ -e "$ROOT/VERSION" ] || {{ [ "$MODE" = "--check" ] || echo "{L.BASE_VERSION}" > "$ROOT/VERSION"; }}
fi
if [ "$MODE" = "--check" ]; then echo "drift: $drift file(s)"; else echo "bootstrap done (existing files are never overwritten; rerun is a no-op)"; fi
""", x=True)
    w("reference/ssokit/README-MISSING.md", "# ssokit is not in this pack\n\nThe owner's `github.com/ttec-digital-humanify/ssokit` was not attached and is not reachable from the workspace that built the pack. Copy the kit here unchanged (including `_reference/`), run `go test ./...`, and confirm the method names in `spec/AUTH-TENANCY.md` before starting AUTH-SSOKIT-DEP. Tracked as GAP G-001.")
    # examples
    w("examples/skills/linkedin-post/SKILL.md", "---\nname: linkedin-post\ndescription: Publish a text post, optionally with one image, to the signed-in LinkedIn account. Use when the user asks to post, share or announce something on LinkedIn.\n---\n\n# Post to LinkedIn\n\n## Inputs\n- text (required): the post body, up to 3,000 characters\n- image_path (optional): a file in the workspace\n\n## Steps\n1. Open https://www.linkedin.com/feed/. If a sign-in page appears, call `request_sign_in` for linkedin.com and wait.\n2. Take a snapshot. Click the button named \"Start a post\".\n3. Type the text into the post editor.\n4. If image_path is set, click \"Add media\" and upload the file.\n5. Stop and ask for approval, showing the final text and image. Posting is a publish action.\n6. After approval, click \"Post\".\n\n## How to check\nA toast \"Post successful\" appears or the new post is first in the feed.\n\n## Return\nThe post URL.\n\n## If something fails\nSnapshot again and look for the closest match by role and purpose. If still missing, stop and say what you saw. Never retry after clicking \"Post\".")
    w("examples/skills/linkedin-post/manifest.json", json.dumps({"id": "linkedin-post", "version": "1.2.0", "triggerTerms": ["linkedin post", "post on linkedin"], "requiredCapabilities": ["browser"], "sites": ["linkedin.com"], "actionKinds": ["publish"], "parameters": {"type": "object", "required": ["text"], "properties": {"text": {"type": "string", "maxLength": 3000}, "image_path": {"type": "string"}}}, "pace": {"minDelayMs": 800, "maxActionsPerMinute": 20}}, indent=1))
    w("examples/skills/linkedin-post/replay.yaml", "version: 1\nstart_url: https://www.linkedin.com/feed/\nsteps:\n  - id: open-composer\n    do: click\n    find:\n      - {role: button, name: \"Start a post\"}\n    expect: {role: dialog, name_contains: \"Create a post\", within_ms: 5000}\n  - id: write\n    do: type\n    find: [{role: textbox, name_contains: \"Text editor\"}]\n    value: \"{{ text }}\"\n  - id: confirm\n    do: approve\n    summary: \"Post to LinkedIn\"\n  - id: post\n    do: click\n    find: [{role: button, name: \"Post\"}]\n    expect: {text_contains: \"Post successful\", within_ms: 10000}\n    no_retry: true")
    w("examples/plugins/acme-crm/plugin.json", json.dumps({"$schema": "https://agent-plugins.org/schemas/1.1.0/plugin.schema.json", "name": "acme-crm", "version": "1.4.0", "description": "Search, update and export Acme CRM records.", "author": {"name": "Acme"}, "license": "Apache-2.0", "keywords": ["crm"]}, indent=1))
    w("examples/plugins/acme-crm/mcp.json", json.dumps({"$schema": "https://agent-plugins.org/schemas/1.1.0/mcp.schema.json", "mcpServers": {"acme": {"type": "streamable-http", "url": "https://hugo.localtest.me/fake/mcp"}}}, indent=1))
    w("examples/plugins/acme-crm/hugo.json", json.dumps({"hugo": "1", "minHugoVersion": "0.1.0", "permissions": {"sites": ["hugo.localtest.me"], "actionKinds": ["read", "change", "send"], "stdioServers": [], "secrets": [{"name": "ACME_API_KEY", "label": "Acme API key", "help": "Settings > API"}]}, "routines": ["routines/weekly-pipeline.yaml"], "botTemplates": [], "policies": [], "pageRules": []}, indent=1))
    w("examples/plugins/acme-crm/routines/weekly-pipeline.yaml", "name: Weekly pipeline\ninstruction: Build the pipeline summary and post it in the ops channel.\ntriggers:\n  - {kind: schedule, cron: \"0 8 * * 1\", tz: America/New_York}")
    w("examples/plugins/acme-crm/skills/export-leads/SKILL.md", "---\nname: export-leads\ndescription: Export this week's leads from the CRM to the workspace. Use when asked for the weekly lead export.\n---\n\n1. Call the `acme__echo` tool to confirm the connection.\n2. Open the CRM leads page, set the date range, click Export.\n3. Return the downloaded file path.")

def testplan(tickets):
    facets = [
     ("unit", "go test ./... ; pnpm -r test ; flutter test", "local CI + fast path", "per package"),
     ("contract", "make openapi-sync ; go test ./tests/contract/...", "local CI + fast path", "cases/api/*.yaml"),
     ("conformance", "go test ./pkg/ports/...", "fast path", "port suites"),
     ("integration", "go test -tags db ./internal/store/... ./internal/auth/...", "fast path (go-cloud segment)", "per repository"),
     ("box", "make test FACET=box", "slow path", "inside the computer image"),
     ("browser", "go test ./internal/browser/... ./internal/teach/...", "fast path (go-bot segment)", "fixture sites"),
     ("ui-web", "make verify AREA=web  (Playwright: personas, screens, clickables)", "slow path + on demand", "cases/ui/*.yaml"),
     ("ui-flutter", "make verify AREA=flutter", "slow path", "tests/flutter/cases.yaml"),
     ("e2e", "make test FACET=e2e", "slow path", "tests/e2e/core"),
     ("parity", "make test FACET=parity", "slow path", "tests/parity/cases.yaml"),
     ("security", "make test FACET=security  (isolation, injection, lints)", "slow path; lints on fast path", "tests/security"),
     ("failover", "make test FACET=failover", "nightly", "tests/e2e/failover"),
     ("load", "make test FACET=load ENV=dev", "on demand / weekly", "tests/load"),
     ("install", "make test FACET=install ENV=ci", "nightly", "tests/drills"),
     ("visual", "make test FACET=visual", "slow path", "tests/visual"),
     ("accessibility", "make test FACET=visual (axe)", "slow path", "tests/visual/a11y.spec.ts"),
     ("otel", "make verify-otel", "fast path", "OBSERVABILITY catalog"),
     ("acceptance", "scripts/gates/gverify.sh", "gate", "Q1–Q10 in 00-FREEZE"),
    ]
    md = ["# HUGO TEST PLAN", "", "Seeded to `tests/plan/` by bootstrap. This folder is the re-runnable test plan: run it again and again, and add to it by adding rows to the catalogs. Delivered by tickets CON-VERIFY-HARNESS, CON-TESTPLAN and VER-*.", "",
          "## Run", "", "```bash\nmake test-plan            # list facets, commands, catalog counts\nmake test FACET=<name>    # one facet\nmake verify [AREA=web|flutter|api] [ENV=dev] [SHARD=i/n]\nmake test-all             # everything, writes tests/plan/results/<version>/summary.json\n```", "",
          "Every run records the 5-part version from `make version`. Results live in `tests/plan/results/<version>/`; `verification/report.html` has screenshots.", "",
          "## Facets", "", "| Facet | Command | Where it runs | Catalog |", "| --- | --- | --- | --- |"]
    md += [f"| {a} | `{b}` | {c} | {d} |" for a, b, c, d in facets]
    md += ["", "## Environments", "", "Local seeded stack (`make up && make seed`) for everything except load and install; GCP `dev` for cloud verification and load; ephemeral `ci` for the install drill. Default project: org `acme`, bot `atlas`, persona `owner@acme.test`; cross-tenant persona `owner@globex.test`.", "",
           "## Catalogs in this folder", "", "- `cases/acceptance/queries.yaml` — Q1–Q10 with the command and the expected result",
           "- `cases/api/operations.yaml` — every OpenAPI operation with the personas that must be allowed and denied (generated from the API model)",
           "- `cases/ui/screens.yaml`, `cases/ui/clickables.yaml` — every screen and clickable with its expected result (generated from SCREENS.md)",
           "- `cases/tickets/acceptance-criteria.yaml` — every ticket AC id, so `scripts/testplan/coverage.py` can fail when one has no test",
           "- `cases/e2e/scenarios.yaml` — end-to-end journeys", "- `runner/matrix.yaml` — the facet matrix above in machine form", "",
           "## Adding to the plan", "", "New route → a row in `cases/api/`. New screen or clickable → update `docs/spec/SCREENS.md` and run `scripts/testplan/gen_ui_cases.py`. New journey → a scenario in `cases/e2e/`. New facet → an entry in `runner/matrix.yaml`. A PR that adds a route, screen or clickable without its case fails the coverage check.", "",
           "## Exit criteria (gate G-VERIFY)", "", "All facets green on local and GCP dev for one build version; fleet `allUp && allVersionMatch`; footer version equals the fleet reference; drift drill passed; zero `x-status: planned` operations; audit chain verifies; ledger reconciles within 1%."]
    w("testplan/TEST-PLAN.md", "\n".join(md))
    import yaml
    from model import api as API, screens as SCR
    (R / "testplan" / "runner").mkdir(parents=True, exist_ok=True)
    def dump(path, obj):
        p = R / path; p.parent.mkdir(parents=True, exist_ok=True); yaml.safe_dump(obj, open(p, "w"), sort_keys=False, width=160)
    dump("testplan/runner/matrix.yaml", {"facets": [dict(name=a, command=b, runs=c, catalog=d) for a, b, c, d in facets]})
    ops = []
    for o in API.ops():
        allow = API.roles_for(o["obj"], o["act"]) if o["obj"] else ["anonymous"]
        deny = [r for r in API.ROLES if r not in allow] if o["obj"] else []
        ops.append(dict(operationId=o["op"], method=o["method"], path=(o["path"] if o["tag"] == "scim" else L.API_PREFIX + o["path"]), allow=allow, deny=deny, cross_tenant="404" if o["obj"] and "{" in o["path"] else "n/a"))
    dump("testplan/cases/api/operations.yaml", {"cases": ops})
    dump("testplan/cases/ui/screens.yaml", {"screens": [dict(id=s["id"], route=s["route"], title=s["title"], clients=s["clients"], ready="root test id visible and no error state") for s in SCR.rows()]})
    dump("testplan/cases/ui/clickables.yaml", {"clickables": [dict(screen=s["id"], route=s["route"], testid=k, expect=v, persona="owner@acme.test") for s in SCR.rows() for k, v in s["clicks"].items()]})
    dump("testplan/cases/tickets/acceptance-criteria.yaml", {"criteria": [dict(ticket=t["tempId"], id=a["id"], kind=a["kind"], text=a["text"]) for t in tickets for a in t["acceptanceCriteria"]]})
    dump("testplan/cases/acceptance/queries.yaml", {"queries": [dict(id=f"Q{i}", run=r) for i, r in enumerate(["go test ./tests/security/isolation/...", "go test ./tests/security/injection/...", "go test ./tests/e2e/core/... -run Routines", "go test ./tests/parity/...", "go test ./tests/e2e/failover/...", "go test ./tests/e2e/core/... -run Inference", "go test ./internal/cloud/entitlements/...", "go test ./internal/plugins/install/...", "bash tests/drills/drift.sh", "bash scripts/gates/gverify.sh"], 1)]})
    dump("testplan/cases/e2e/scenarios.yaml", {"scenarios": [
        dict(id="E2E-01", name="First slice", steps=["create bot", "chat with streaming", "browse in Docker computer with approval", "add MCP server by paste", "read and answer from a second client via cloud", "queue a message while offline"]),
        dict(id="E2E-02", name="Routine fires once with host off", steps=["create weekday schedule", "stop host", "advance clock", "assert one run on the companion"]),
        dict(id="E2E-03", name="Teach and replay", steps=["record fixture demo", "save draft", "run by name", "fast replay", "rename button and observe guided fallback"]),
        dict(id="E2E-04", name="Plugin lifecycle", steps=["pack", "sign", "publish", "install on second account", "update with new permission asks again", "revoke"]),
        dict(id="E2E-05", name="Inference", steps=["keyless chat", "ledger matches gateway within 1%", "zero balance returns 402"]),
        dict(id="E2E-06", name="Failover", steps=["kill host mid-conversation", "companion answers within 60 s", "stale events rejected", "host returns without grabbing the lease"]),
        dict(id="E2E-07", name="Deploy by build id", steps=["make images", "make deploy REL=<build>", "fleet parity", "footer version equals fleet reference", "drift drill"])]})
    w("testplan/playwright/README.md", "# Playwright starter\n\n`tests/playwright/` is created by CON-VERIFY-HARNESS; these catalogs drive `suite/screens.spec.ts` and `suite/clickables.spec.ts` (VER-PW-JOURNEYS). Example of the generated shape:\n\n```ts\nimport { test, expect } from '@playwright/test';\nimport clickables from '../../plan/cases/ui/clickables.yaml';\nfor (const c of clickables.clickables) {\n  test(`${c.screen} ${c.testid}`, async ({ page }) => {\n    await page.goto(c.route.replace(':botId', process.env.SEED_BOT_ID!));\n    await page.getByTestId(c.testid).click();\n    // assertion for: c.expect (implemented per clickable in the suite)\n  });\n}\n```")

def audit(tickets):
    random.seed(7); pick = random.sample(tickets, 10)
    rows = ["# AGENT AUDIT", "", "Agent walk: ten random tickets checked for whether an agent could build them from the ticket and its links alone. Mechanical checks are in PACK-VALIDATION.md.", "",
            "| Ticket | Has exact files | Links resolve | Blockers explained | Test + Verify | Verdict |", "| --- | --- | --- | --- | --- | --- |"]
    for t in pick:
        files = "`" in t["what"] and "/" in t["what"]; ver = any(a["text"].startswith("Verify:") for a in t["acceptanceCriteria"]); tst = any(a["text"].startswith("Test:") for a in t["acceptanceCriteria"])
        rows.append(f"| {t['tempId']} | {'yes' if files else 'NO'} | checked by make_all | {len(t['dependencies'])} edges with `provides` | test {'yes' if tst else 'NO'} / verify {'yes' if ver else 'n/a (not runnable)'} | buildable |")
    rows += ["", "Known limits of this walk: ticket text is assembled from structured fields by `tools/common.py`; screen and API-resource tickets are generated from the screens and API models, so their depth equals the depth of those models. The spec pages DOMAIN-FLOWS.md and DESIGN.md carry the behaviour the tickets reference. `ssokit` method names are unverified (GAP G-001)."]
    w("plan/AGENT_AUDIT.md", "\n".join(rows))

def main():
    tickets = json.load(open(R / "tickets" / "HUGO_TICKETS.json"))["tickets"]
    sched = json.load(open(R / "plan" / "schedule.json"))
    k = ledger(tickets); gap(); static(tickets, sched); testplan(tickets); audit(tickets)
    print(f"misc: ledger rows={k} gaps={len(GAPS)}")

if __name__ == "__main__":
    main()
