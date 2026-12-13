# Showcase bot task templates (`internal/roster/showcase`, `CAP-SHOWCASE-TASKS`)

First-class templates for every use case on hugo.smldev.net (`smlsr/HuGo-Web` `src/data/scenarios.ts`, snapshot in `fixtures/data/showcase/hugo-web-scenarios.json`). Each template creates the bots, team channel, routines and policy rules that the website describes, using only existing public API calls.

## Catalog

| Realm | Template | Website headline | Integrations | Bots | Routines | Open gaps |
| --- | --- | --- | --- | --- | --- | --- |
| AT HOME | `home-morning` | Your Family & Life Chief of Staff | mail, calendar, web | 1 | 1 | G-049, G-056, G-060 |
| AT HOME | `home-travel` | Show It Once: Travel, Errands & Price Drops | web, vault-mfa | 1 | 1 | G-049, G-056, G-058 |
| AT HOME | `home-finances` | Private Household Taxes & Document Organizer | none (local bot) | 1 | 1 | G-049, G-054, G-055, G-060 |
| AT WORK | `work-sales-dossier` | Automatic Pre-Meeting Client Dossiers | calendar, crm, zendesk, meetings, research-news, web, slack, mail | 1 | 1 | G-048, G-049 |
| AT WORK | `work-research-pdf` | Board-Ready Competitive Reports in Minutes | research-news, web | 1 | 1 | G-049, G-051, G-060 |
| AT WORK | `work-expenses` | Hands-Free Expense & Portal Paperwork | mail, vault-mfa | 1 | 1 | G-049, G-056, G-060 |
| FOR BUILDERS | `builder-pr-squad` | An Autonomous PR & Incident Squad | github | 3 | 1 | G-049, G-050, G-052, G-057, G-061 |
| FOR FOUNDERS | `founder-ops` | Revenue Guardian & Content Engine | stripe, research-news, web, slack | 1 | 2 | G-049, G-053 |

Gap ids are rows in `docs/spec/GAP-REPORT.md`.

## Manifest

`manifests/<id>.yaml` (`schema_version: 1`, unknown fields rejected) declares:

- `website`: the verbatim copy and its source revision.
- `variables`: typed inputs (`string`, `int`, `number`, `bool`) referenced as `{{vars.<key>}}`.
- `tools`: connector tools (`<integration>__<tool>`, kind taken from `catalog/integrations`) and built-ins. A template can only make a kind stricter.
- `skills`, `prerequisites`: what the owner connects or teaches once. Credentials are always prerequisites and are never created.
- `bots`, optional `channel`: `importBot` and `createChannel` bodies.
- `routines`: triggers (`schedule`, `webhook`) with pre-AI `checks`, and CR-009 DAG `steps`.
- `policy_rules`: org CEL rules whose `then` is `ask` or `deny` only. Each renders to `showcase.<template>.<rule>.<botId>`.
- `outputs` and `gaps`.

`catalog.go` loads and validates every manifest at startup with the integration catalog, the cloud schedule parser, the DAG validator, the CEL compiler and the check-config validators. An invalid manifest makes `showcase.Default()` return an error, and `hugo-cloud` then leaves the showcase routes unwired.

## Plans and creation

`Render` resolves variables (typed, delimiter-free, CEL-safe when used in an expression), re-validates rendered schedules, pre-AI checks, DAG steps and compiled CEL rules against the caller's overrides, and returns a `Plan`: the ordered calls `importBot` → `putPolicyRules` → `createChannel` → `createRoutine`, each with its Casbin `obj:act` (`D-077`). Policy rules always precede channels and routines so no enabled routine exists before org `ask`/`deny` guardrails are live. Bodies reference earlier results as `{{bots.<key>.id}}` and `{{channel.id}}`.

`Executor.Apply` validates all composed idempotency keys (`<= 128` printable non-whitespace ASCII) upfront, preflights `policy:admin` via read-only `testPolicyRules` before step 1 when the plan contains `putPolicyRules`, imports `auto`/`full` bots initially in `ask` mode and upgrades them via `updateBot` only after `putPolicyRules` succeeds, and binds returned ids into later steps. The idempotency key is `<scope>:<template>:<step>`, so rerunning with the same scope resumes without creating duplicates — even after idempotency-cache expiry, an HTTP `409` on `putPolicyRules` succeeds when the stored org rules match the plan identically. `hugo showcase create` additionally preflights every distinct `step.Authz` (`{obj, act}`) against `getMyPermissions` before step 1 so a `role:member` (lacking `policy:admin`) fails cleanly with zero resources created. `GenClient` adapts the generated OpenAPI client. Because every write goes through the existing operation, it gets that operation's validation, idempotency, plan limits, Casbin check and audit.

Ways to create a template:

| Surface | How |
| --- | --- |
| API | `GET /api/v1/showcase-templates[?realm=]`, `GET /api/v1/showcase-templates/{templateId}`, `POST /api/v1/showcase-templates/{templateId}/plan` (`x-authz: showcase_template:read`; owner, admin, member, viewer), then the plan's calls |
| CLI | `hugo showcase list [--realm]`, `show <id>`, `plan <id> [--var k=v]`, `create <id> [--var k=v] [--idempotency-scope s]` |
| Go | `showcase.Render` + `showcase.NewExecutor(showcase.NewGenClient(client), scope)` |
| Web / Flutter | generated `packages/api-client-ts` and `packages/hugo_api` (`ShowcaseApi`); the S06 gallery (`newbot-template`) is G-059 |
| Seed | `seed/manifests/290-showcase-routines.yaml` pre-installs every routine **disabled** on the acme bots (`docs/spec/SEED.md`) |

## Runtime helpers

- `RegisterChecks(reg, caller, readOnly)` adds two pre-AI check kinds to `run.CheckRegistry`. A tick that finds nothing makes zero model calls.
  - `upcoming_events` keeps calendar events starting inside a window, optionally only those with external attendees (calendar-relative cadence, G-048).
  - `connector_threshold` compares a numeric field in a read-only connector result with a threshold and keys items by value, so a repeat is deduplicated by the item memory.
- `RegisterTools(ctx, reg, bindings, sessions, builtins)` registers connector tools on a `loop.ToolRegistry` with their catalog kind, `ToolClassMCP` and the untrusted `mcp:<integration>` source. It refuses a binding the MCP session does not advertise.
- `MCPToolCaller` and `ReadOnlyTools` back the checks with the same sessions.

Composing these with `run.Executor` and `orchestrator` in `cmd/**` is G-049.

## Tests (all offline: `hugo-fakes` integrations, fake engine drivers, SQLite)

| Test | Proves |
| --- | --- |
| `internal/roster/showcase` `TestAC1_*`, `TestAC2_*` | catalog matches the website verbatim; every template validates and gates its side effects; invalid manifests and variables are rejected; plans render in order; `Apply` binds ids |
| `TestAC5_ShowcaseScenariosFireThroughExecutorPolicyAndApprovals` | each scenario fires through `run.Executor`, the agent loop, the policy engine with the template's CEL rules and scripted approvals, against `/fake/integrations` with a prompt-injection overlay |
| `TestAC5_ShowcaseDAGsRunThroughOrchestratorWithBatchedApprovals` | DAG routines run through `orchestrator.ExecuteDAG` with batched approval cards and a verified SQLite audit chain |
| `TestAC6_*` | quiet and repeat ticks make zero model calls; both check kinds |
| `TestAC7_SeedManifestMatchesCatalog` | the seed manifest is generated from the catalog and stays byte-identical |
| `internal/cloud/api/showcase` `TestAC3_*` | `tests/plan/cases/api/showcase.yaml` through the API harness with schema validation; Casbin allow and deny; 404/422/401 |
| `TestAC4_EveryPlanAppliesThroughRealAPIsAsAcmeOwner` | every plan applied as `owner@acme.test` through the real bots, channels, routines and policies APIs; replay creates nothing; Globex gets 404 |
| `cmd/hugo` `TestAC1_ShowcaseCLIListShowPlanAndCreate` | CLI list/show/plan/create, typed `--var`, bound ids and scoped idempotency keys |

Run: `go test -race ./internal/roster/showcase/... ./internal/cloud/api/showcase/... ./cmd/hugo/...`.
