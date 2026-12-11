# Contributing to the HUGO Test Plan

`tests/plan/` is HUGO's living, re-runnable test plan (`CON-TESTPLAN`, `docs/spec/VERIFICATION.md`). Every test facet is declared once in `tests/plan/runner/matrix.yaml` and wired to a single Make target so the plan executes repeatedly instead of drifting as prose.

## Quick Commands

```bash
# List every facet, its command, execution cadence, and live catalog count
make test-plan

# Run Go unit tests (default when FACET is omitted; used by make ci-local)
make test

# Run one test-plan facet by name
make test FACET=conformance
make test FACET=contract
make test FACET=ui-web ENV=local

# Run every facet in matrix order -> tests/plan/results/<version>/summary.json
make test-all

# Run a targeted subset of facets and write tests/plan/results/<version>/summary.json
make test-all FACETS=conformance,contract

# Verify ticket acceptance-criterion (AC) coverage against tests and case catalogs
make test-coverage TICKET=CON-TESTPLAN
make test-coverage MERGED=1
python3 scripts/testplan/coverage.py --selftest
```

Every `make test-all` run stamps `summary.json` with the 5-part build version from `scripts/buildinfo.sh` (`tests/plan/results/<version>/summary.json`). Treat `tests/plan/results/` as runtime output — do not commit generated result summaries to git.

## Layout

- `tests/plan/TEST-PLAN.md` — High-level overview of facets, environments, catalogs, and `G-VERIFY` exit criteria.
- `tests/plan/runner/matrix.yaml` — Canonical machine-readable facet matrix (`name`, `command`, `runs`, `catalog`, `catalog_spec`, `requires_paths`, `default_env`, optional `include_in_all`, `owner_ticket`).
- `tests/plan/runner/run.py` — Runner backing `make test-plan`, `make test FACET=<name>`, and `make test-all` (scrubs `MAKEFLAGS`/`FACET`, enforces `HUGO_TESTPLAN_STACK` re-entrancy protection, and captures child output under `--json`).
- `tests/plan/runner/playwright.visual.config.mjs` — Playwright runner config pointing `testDir` at repo-root `tests/visual/` for the `visual` and `accessibility` facets.
- `tests/plan/cases/` — Declarative test catalogs:
  - `cases/api/*.yaml` — OpenAPI route allow/deny/cross-tenant matrices and explicit request/response contract cases.
  - `cases/ui/screens.yaml`, `cases/ui/clickables.yaml` — Web UI screen and clickable inventories (matching `docs/spec/SCREENS.md`).
  - `cases/e2e/scenarios.yaml` — End-to-end user journeys.
  - `cases/acceptance/queries.yaml` — Acceptance queries `Q1`–`Q10` (`docs/spec/00-FREEZE.md`).
  - `cases/tickets/acceptance-criteria.yaml` — Inventory of ticket AC ids (not counted as test coverage itself).
- `scripts/testplan/coverage.py` — Verifies that every checked ticket AC id in `HUGO/tickets/HUGO_TICKETS.json` is referenced by a test name or YAML case.

## How to Add a Case File

### 1. API contract case file (`tests/plan/cases/api/<area>.yaml`)

The API contract harness (`tests/harness/api/runner.go`) loads every `*.yaml` / `*.yml` file under `tests/plan/cases/api/` in lexical order. Add a new file per feature area or append rows to an existing file.

**Matrix row shape** (expands automatically across listed personas + cross-tenant `404`):

```yaml
cases:
  - operationId: listBots
    method: GET
    path: /api/v1/bots
    ticket: CLOUD-BOTS
    ac: AC-1
    allow:
      - owner
      - admin
      - member
      - viewer
      - approver
    deny: []
    cross_tenant: "404"
```

**Explicit single-case shape** (for payload, header, idempotency, or response assertions):

```yaml
cases:
  - id: bots-create-owner
    name: Create bot as acme owner
    operationId: createBot
    area: bots
    ticket: CLOUD-BOTS
    ac: AC-2
    method: POST
    path: /api/v1/bots
    persona: owner@acme.test
    account: acme
    headers:
      Idempotency-Key: verify-create-bot-1
    body:
      name: atlas-verify
    expected_statuses: [200, 201]
    expected_json:
      name: atlas-verify
    validate_schema: true
```

Run `make test-plan` to confirm the `contract` catalog count reflects your new rows, then run `make verify AREA=<area>` against the seeded stack.

### 2. UI screen or clickable case (`tests/plan/cases/ui/`)

1. Update `docs/spec/SCREENS.md` with the screen id, test id (`data-testid`), and expected visible result.
2. Add the matching row to `tests/plan/cases/ui/screens.yaml` or `tests/plan/cases/ui/clickables.yaml` (or regenerate with `scripts/testplan/gen_ui_cases.py` once available).
3. Add a matching Playwright spec under `tests/playwright/` importing `{ test, expect, annotateCase }` from `fixtures/personas.ts` (see `tests/harness/README.md`).

### 3. End-to-end or acceptance case (`tests/plan/cases/e2e/`, `tests/plan/cases/acceptance/`)

Add a new YAML scenario under `tests/plan/cases/e2e/<journey>.yaml` (or append to `scenarios.yaml`) with `id`, `name`, `ticket`, `ac`, `persona`, and `steps`. `make test-plan` automatically counts all `*.yaml` files under `tests/plan/cases/e2e/`.

## How to Add a Facet

1. Add a new entry to `tests/plan/runner/matrix.yaml` with every required field:

```yaml
  - name: chaos
    description: Controlled fault-injection checks against local compose services
    command: go test ./tests/chaos/...
    runs: nightly
    catalog: tests/chaos
    catalog_spec:
      type: files
      paths:
        - tests/chaos/**/*_test.go
    requires_paths:
      - tests/chaos
    default_env: local
    owner_ticket: VER-CHAOS
```

Rules for facet entries:
- `name` must be unique and kebab-case.
- `command` must be a direct, non-recursive shell command (never `make test FACET=<same-name>`), chained with `&&` so failures propagate non-zero exit codes.
- `catalog_spec.type` supports:
  - `yaml_items` (`paths: [...]`) — counts items inside YAML lists across matching files.
  - `files` (`paths: [...]`) — counts matching files on disk.
  - `packages` (`globs: [...]`) — counts test files across the repository.
  - `markdown_table` (`path: ...`) — counts `hugo.*` instrument rows in `docs/spec/OBSERVABILITY.md`.
- `requires_paths` lists files or directories that must exist before the facet can execute. When a facet is registered before its owning ticket lands, `make test FACET=<name>` fails cleanly naming the missing paths and `owner_ticket`.
2. Update the facet table in `docs/spec/VERIFICATION.md` and `tests/plan/TEST-PLAN.md` in the same PR (rule `05-spec-sync`).
3. Verify with `make test-plan`, `make test FACET=<name>`, and `python3 scripts/testplan/coverage.py --selftest`.

## How to Add a Persona

Personas have a single source of truth across `/fake/idp`, Playwright (`tests/playwright/fixtures/personas.ts`), and the Go API contract runner (`tests/harness/api/runner.go`):

1. **Register the IdP user** in `fixtures/data/idp/users.yaml` with `sub`, `email`, `email_verified`, `name`, `account` (or `accounts` for multi-account edge cases), and `groups`.
2. **Update seed data and spec** in the same PR (rule `06-seed-sync`): add the matching user and role-grant rows to `seed/manifests/*.yaml` and document the persona in `docs/spec/SEED.md`.
3. **Automatic classification**:
   - Entries with `email_verified: true`, at least one group, and a single `account` are automatically picked up as active seeded personas in `smoke.spec.ts` and `make verify-smoke`.
   - Negative or edge-case entries (`email_verified: false`, empty `groups: []`, or multi-account `accounts: [...]`) are automatically isolated in `loadEdgeCaseUsers()` so auth edge-case tests can target them without breaking standard persona smoke runs.
4. **Verify**: Run `make up && make seed && make verify-smoke` and confirm the new persona logs in through `https://hugo.localtest.me/fake/idp` and appears in `verification/report.html`.

## Ticket AC Coverage (`scripts/testplan/coverage.py`)

Every acceptance criterion in `HUGO/tickets/HUGO_TICKETS.json` must map to at least one test name or YAML case file:

- **Named tests** (preferred): include `AC<n>` or `AC-<n>` in the test name inside the ticket's lock folder or produced test files:
  - Go: `func TestAC1_DescribeBehavior(t *testing.T)`
  - Python: `def test_AC1_describe_behavior(self):`
  - TypeScript / Playwright / Dart: `test('AC-1: describes behavior', ...)`
  - Shell (`*_test.sh`): `test_ac1_describe_behavior() { ... }`
  - Terraform (`*.tftest.hcl`): `run "ac1_describe_behavior" { ... }`
- **YAML cases**: include `ticket: <TICKET_ID>` and `ac: AC-<n>` on the case entry under `tests/plan/cases/**` (entries in `cases/tickets/acceptance-criteria.yaml` list the ACs to satisfy and never count as coverage).

Run `python3 scripts/testplan/coverage.py --ticket <TICKET_ID>` before opening a PR; it exits `0` when every AC for `<TICKET_ID>` is covered and `1` listing each uncovered `<TICKET_ID> <AC_ID>`.
