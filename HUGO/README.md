# HUGO — build pack for HUGO

Everything a coding harness needs to build HUGO 0→1: spec, 275 tickets with complete blocking lists, plan, runbook, Jira import, Cursor and Claude rules, test plan. Generated 2026-12-10.

## Two zones

`HUGO/` is **read-only** for implementation. Code, live contracts and the living spec live at the repo root. `bash HUGO/bootstrap.sh` installs rules and seeds `docs/spec/`, `api/openapi/`, `db/migrations/`, `config/casbin/`, `tests/plan/`, `install/`, `examples/` and `VERSION` once, never overwriting an existing file. After Day 0, `docs/spec/` is the source of truth and every PR keeps it current (spec-sync).

## Day 0

1. Create the repo; set `REPO`/`MODULE` in `HUGO/tools/layout.py` if needed and run `python3 HUGO/tools/make_all.py`.
2. `bash HUGO/bootstrap.sh && git add -A && git commit -m "bootstrap HUGO pack"`.
3. Copy `ssokit` into `HUGO/reference/ssokit/` (not attached to this pack).
4. Import `HUGO/JIRA_IMPORT.json`.
5. `install/gcp/bootstrap.sh --project <id> --region <region> --repo <owner/name>`.
6. In Cursor: **"Read `HUGO/plan/ORCHESTRATE.md` and run the build."**

## Turnkey commands (delivered by the INF tickets)

`make up` · `make seed` · `make ready` · `make verify` · `make ci-local` · `make build` · `make images` · `make cloud-up ENV=` · `make deploy ENV= REL=` · `make test-all` · `make release-cut R=`.

## Read order

`spec/00-FREEZE.md` → `spec/CICD.md` → `spec/INSTALL.md` → `plan/BUILD_PLAN.md` → `plan/ORCHESTRATE.md` → `tickets/TICKETS.md`. Long-form design: `spec/DESIGN.md`.

## How fast

See `plan/ESTIMATE.md`: 2607 person-hours; at 18 concurrent agents the simulated makespan is 206 agent-clock hours; critical path 178 h.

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

`python3 HUGO/tools/make_all.py` → must print `ALL CHECKS PASS`.
