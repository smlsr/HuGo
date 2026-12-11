# PACK VALIDATION

Generated 2026-12-10 by `python3 HUGO/tools/make_all.py`.

**ALL CHECKS PASS** — 275 tickets, 980 edges, 2607 person-hours, makespan 206 h at 18 agents, critical path 178 h.

| Check | Result | Detail |
| --- | --- | --- |
| generate build.py | PASS | tickets=275 edges=980 levels=19 personHours=2607 maxHours=16 |
| generate gen_spec.py | PASS | openapi ops=164 internal paths=13 matrix cells=57 tables=57 screens=30 |
| generate gen_plan.py | PASS | schedule: cap=18 makespan=206h critical=178h peak=18 steps=85 grid=6:466h, 12:266h, 18:206h, 24:196h, 36:185h |
| generate gen_jira.py | PASS | jira: issues=275 links=980 maxdesc=7095 |
| generate gen_rules.py | PASS | rules: 19 mdc, always-on 5833 bytes |
| generate gen_misc.py | PASS | misc: ledger rows=323 gaps=20 |
| generate gen_screens.py | PASS | screens: 30 html+png |
| generate gen_swimlane.py | PASS | swimlane: pdf + png |
| generate gen_buildmap.py | PASS | buildmap ok |
| every JSON/YAML/Python file parses | PASS |  |
| SQL migrations parse (sqlglot, postgres) | PASS | 221 statements |
| bash -n bootstrap.sh | PASS |  |
| bash -n install/gcp/bootstrap.sh | PASS |  |
| ticket count >= 150 | PASS | 275 |
| no ticket over 16 person-hours | PASS | max 16 |
| every blocker exists | PASS |  |
| every edge has a provides reason | PASS | 980 edges |
| ticket edges == graph edges | PASS |  |
| every ticket link exists | PASS |  |
| every UI ticket's screen HTML and PNG exist | PASS |  |
| no lock path inside the pack | PASS |  |
| every ticket has Test AC and a negative/edge AC | PASS |  |
| nothing starts before its blockers end | PASS |  |
| agent cap held | PASS | peak 18 / cap 18 |
| phase order: services after G0, screens after G-API | PASS | G0 h+68, G-API h+157 |
| no two concurrent agents share a lock | PASS | [] |
| OpenAPI own-lint: operationId, x-audience, security, tags, error response, x-authz, x-ticket | PASS | 164 operations |
| operationIds unique | PASS |  |
| path files reference components through the root document | PASS |  |
| every $ref resolves | PASS | 49 refs |
| every operation is delivered by a ticket | PASS |  |
| every x-authz object has policy rows | PASS | 183 policy rows |
| VERSIONING.md placeholders filled | PASS | 45756 chars; VER ids 17 |
| no vendor telemetry except as a prohibition | PASS |  |
| install pages contain no hand steps | PASS |  |
| always-on rules <= 8 KB, each rule < 500 lines, frontmatter present | PASS | 5837 bytes, 19 rules |
| Jira: one issue per ticket, namespaced unique ids, warp label, links resolve, descriptions under limit | PASS | 275 issues, 980 links |
| every screen has HTML + PNG and a ticket | PASS | 30 screens |
| test plan: an API case per operation, a case per clickable | PASS | 164 API cases, 105 clickables |
| plan artifacts exist | PASS |  |
| bootstrap on a scratch repo: installs, never overwrites, --check reports drift | PASS | differs  /tmp/tmpl00ms1ir/AGENTS.md
drift: 1 file(s) |
| gcp bootstrap --dry-run prints the service account, role and bucket commands | PASS | 24 bindings |
| next.py runs | PASS |  |

## Not checked here (open items)

- ssokit not attached: copy it to HUGO/reference/ssokit/ and confirm AUTH-TENANCY method names (GAP G-001)
- redocly, spectral and oasdiff not run here: CON-OPENAPI-SYNC installs them in the repo
- no product code exists yet, so `make ci-local`, `make verify` and Playwright have not run
- Vertex partner models may need a terms acceptance that the API refuses (GAP G-011)
