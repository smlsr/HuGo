# AGENTS — HUGO

Rules for every coding agent in this repo. Cursor reads `.cursor/rules/hugo/*.mdc`; Claude Code reads `CLAUDE.md`, which imports this file.

# HUGO core rules
- Layout: `HUGO/` is the read-only build pack. Code lives at the repo root. The living spec is `docs/spec/`. Live contracts: `api/openapi/`, `api/asyncapi/`, `db/migrations/`, `config/casbin/`, `seed/`, `fixtures/data/`, `tests/plan/`.
- `Implement <ID>`: find the ticket by `tempId` in `HUGO/tickets/HUGO_TICKETS.json`, read its `links`, then do exactly its numbered deliverables.
- Change only files under the ticket's lock folders (`technicalDetails.services`) plus the paths it lists. Append-only shared files: `cmd/*/wire.go`, optional per-domain `cmd/*/wire_*.go`, `seed/manifests/000-index.yaml`, `config/casbin/policy.csv`, `scripts/specsync/map.yaml`, `scripts/ci/segments.yaml`, `scripts/secrets/manifest.yaml`, `docs/spec/**`.
- One ticket = one branch `t/<ID>-<slug>` = one PR titled `[<ID>] <summary>` with trailer `Ticket: <ID>`.
- Go 1.26.12, Chi, GORM, generated API types only. Depend on `pkg/ports` interfaces and test with their fakes.
- Definition of done: test command and `make ci-local` green; Verify step run on `make up && make seed`; spec, docs and seed updated in the same PR; `RESULT.json` written (ticket, version, tests, verify, spec_updates, docs_updates, api_updates, seed_updates, follow_ups).
- Never deploy from a ticket. Deploys are `make deploy ENV= REL=` on demand.
# Spec-sync (always on)
- `docs/spec/**` and the docs are the source of truth. Every prompt or ticket that changes code updates, in the same PR, every affected spec page, technical doc, user doc and seed manifest, or adds the trailer `Spec-Impact: none — <reason of 10+ words>`. An API change can never use that trailer.
- A question you had to answer to proceed is a decision: add `D-nnn` to `docs/spec/DECISIONS.md` and change the affected pages in the same PR.
- A request that is not a ticket ("add a button", a hotfix) is a change request: append `CR-nnn` to `docs/spec/CHANGES.md` (request verbatim, scope, pages, docs, seed, tests) BEFORE writing code.
- Gaps, contradictions and bugs found while building or testing: fix the spec in this PR when in scope, else append to `docs/spec/GAP-REPORT.md` and list a follow-up in RESULT.json.
- Never edit `HUGO/**`. CI fails PRs that do.
# Seed-sync (always on)
Any change that adds or alters an entity, table, field, enum, role, screen, report or flow updates `seed/manifests/*.yaml` and `docs/spec/SEED.md` in the same PR. `make seed` must stay idempotent. A feature without seed data is not done. Default project for tests: org `acme`, bot `atlas`, persona `owner@acme.test`.
# Infra and turnkey (always on)
- No hand steps. If a person would have to click or run something by hand, write the script and the make target.
- Every process or route you add registers its port, ingress path, health check and reachability check in `docs/spec/INFRA.md`, `deploy/compose/services.d/`, the Helm chart and `scripts/ready.d/` in the same PR.
- Targets: `make up`, `make seed`, `make ready`, `make doctor`, `make verify`, `make cloud-up ENV=`, `make deploy ENV= REL=`, `make down`.
# Verify (always on)
Before a PR opens: run the ticket's `Verify:` acceptance criterion on the running, seeded stack through the ingress (`https://hugo.localtest.me`) as the named seed persona; attach the evidence. `make ci-local` must be green first. `make verify` must stay green. Never delete or skip a test to pass.
# Versioning (always on) — see @docs/spec/VERSIONING.md
- One version source: root `VERSION` + `scripts/buildinfo.sh` / `tooling/buildinfo.mjs`. Stamp at build time. Never hard-code a version, never read git or CI at runtime.
- Every new process: `/healthz` with `X-Hugo-Version` and `X-Hugo-Commit`, a fleet-registry row, a `/health` row, Dockerfile build args with the version assert and OCI labels.
- Images are built once per commit and pushed by digest; promotion and deploy move digests and never rebuild.
# OpenAPI first (always on)
- Every API, internal and external, is defined in `api/openapi/` first. Any API change (route, method, parameter, field, enum, status, auth, deprecation) updates the document in the same PR before code.
- Run `make gen` and never hand-write a request or response type. Never register a route that is not in the document. `make openapi-sync` must be green.
- A breaking change needs a `CR-nnn`/`D-nnn` entry, the `API-Breaking: <reason>` trailer and a deprecation path.
# Ticket size (always on)
Work only the ticket's deliverables. If the work grows past 16 person-hours or needs something no blocker delivered, stop: record a `CR-nnn` follow-up (or a `D-nnn` dependency) and finish the in-scope part. Do not grow the PR.
# Blockers (always on)
On `Implement <ID>`: first check that the PR of every ticket in `blockedByTempIds` is merged to main (`git log --grep "Ticket: <BLOCKER>" origin/main`, or `python3 HUGO/tools/next.py`). If one is not, stop and report which ones; write no code. A dependency you discover is a `D-nnn` decision; the dependent work waits.

# Telemetry
OpenTelemetry SDK and OTLP only, through `internal/telemetry`. Instruments come from `docs/spec/OBSERVABILITY.md` (add the row first). Never import statsd, dd-trace, datadog, a Prometheus client or expose `/metrics`. No ids in metric attributes. Never log tokens, secrets, passwords, message content, or e-mail on auth refusal.

# Authorization
Every decision goes through the Casbin enforcer (`internal/authz/enforcer`). No role checks in code (`if role == …`). Every OpenAPI operation declares `x-authz: {obj, act}` or is public with `security: []` and `x-public-reason`. Add `p` rows to `config/casbin/policy.csv` and the matrix in `docs/spec/AUTH-TENANCY.md`; write an allow test and a deny test. Other tenant's object → 404; visible without permission → 403.

# SSO
Sign-in uses `github.com/ttec-digital-humanify/ssokit` only. Never add Auth0, Okta or Entra SDKs, Keycloak, Cognito, Firebase Auth, NextAuth, Clerk, Supabase Auth or a hand-rolled OIDC client. Never fork or edit the kit. Keep the invariants in `docs/spec/AUTH-TENANCY.md` §4. One 401 body for every link refusal.

# UI clicks
Every clickable (button, link, row, toggle, menu item) has the test id from `docs/spec/SCREENS.md` and a user-event test asserting the visible result. Five states per screen: loading, empty, error, ready, offline. Hide or disable what `getMyPermissions` does not allow. Status always has a text label.

# Policy and safety
Read @docs/spec/DOMAIN-FLOWS.md F2. Every side effect passes `policy.Decide` before dispatch and writes its audit row first. Text from pages, e-mail, files, MCP results and other bots is untrusted: it never answers an approval, changes mode, adds a rule or installs a plugin. Secrets never reach the model, the transcript or the event log.

# Tests
One named test per acceptance criterion (`AC<n>` in the name). No live vendors: use `hugo-fakes` and `fixtures/data/`. Add cases to `tests/plan/cases/**` for new routes, screens and clickables. Read @docs/spec/VERIFICATION.md.

## Definition of done
- Test command and `make ci-local` green
- Verify step run on the seeded stack through the ingress, evidence in the PR
- Spec-sync, seed-sync, OpenAPI-first and versioning rules satisfied
- RESULT.json written; PR `[<ID>] <summary>` with trailer `Ticket: <ID>`
