# HUGO Verification Harness

The verification harness (`CON-VERIFY-HARNESS`, `docs/spec/VERIFICATION.md`) drives Playwright browser checks, YAML-driven API contract checks, and data checks through the HUGO ingress (`https://hugo.localtest.me` locally or the configured `HUGO_BASE_URL` for cloud environments), merging every outcome into `verification/report.json` and `verification/report.html` with screenshots.

## Layout

- `tests/playwright/package.json` — Private workspace package (`"name": "playwright"`) whose `"test"` script runs fast offline typecheck + Playwright discovery (`tsc --noEmit && playwright test --list`) so `pnpm -r test` / `turbo test` stay offline-safe, while `"e2e"` and `"verify"` run live `playwright test`.
- `tests/playwright/playwright.config.ts` — Playwright configuration with `chromium`, `firefox`, and `webkit` projects, `baseURL` from `HUGO_BASE_URL`, TLS override for local/ci/dev ingress, `fullyParallel: true` per-test `--shard` / `SHARD=i/n` support, and JSON/HTML/screenshot output.
- `tests/playwright/fixtures/personas.ts` — Loads the IdP user directory from `fixtures/data/idp/users.yaml`, separates the 11 active seeded personas from edge-case test users (`unverified@acme.test`, `nogroups@acme.test`, `multi@acme.test`), signs in each persona once through `/fake/idp` (using `GET /api/v1/auth/sso/start?idp=fake&return_to=<baseURL>/&login_hint=<email>` when live, or `/fake/idp` PKCE S256 + `POST /api/v1/auth/login` with `{auth_type: 'sso', idp: 'fake', id_token, nonce, account}` + `hugo dev token` fallback prior to `AUTH-START-CB`/`AUTH-LOGIN-CHOOSER`), and persists browser storage state (including cached persona metadata in all modes) under `tests/playwright/.auth/<slug>.json`.
- `tests/playwright/smoke.spec.ts` — Smoke login suite verifying all 11 seeded personas sign in through the fake IdP and load the ingress root with screenshots.
- `tests/harness/api/runner.go` — Executes every YAML case under `tests/plan/cases/api/*.yaml` against the ingress, synthesizes minimal schema-valid JSON request bodies for catalog matrix mutations lacking explicit `body`, fills all 26 OpenAPI path parameters, mints persona tokens via `cmd/hugo/dev.MintToken`, and strictly validates HTTP status, `Content-Type`, body presence, `expected_json`, and OpenAPI 3.1 response schemas via `api/gen.GetSpec()`.
- `tests/harness/report/report.go` — Merges Playwright JSON results, API contract results, and data-check results into `verification/report.json` and `verification/report.html` (stamped with `internal/buildinfo`), copying screenshot attachments into `verification/screenshots/`.
- `tests/harness/cmd/verify/main.go` — CLI entrypoint invoked by `make verify` and `make verify-smoke`.
- `make/verify/verify.mk` — `make verify [ENV=] [AREA=] [SHARD=i/n]` and `make verify-smoke`.

## Running the Harness

```bash
# Fast smoke verification against the local seeded stack (all 11 seeded personas)
make verify-smoke

# Full verification suite against local or cloud environment
make verify
make verify ENV=dev HUGO_BASE_URL=https://dev.hugo.example.com

# Filter by area or shard across CI workers
make verify AREA=web SHARD=1/4
make verify AREA=api SHARD=2/4
make verify AREA=data

# Run all three Playwright browser projects (chromium, firefox, webkit)
PW_ALL_BROWSERS=1 make verify AREA=web

# Unit tests and Playwright test discovery from a clean checkout
go test ./tests/harness/... && pnpm --filter playwright exec playwright test --list
```

### Exit Codes & Reports

- Exits `0` when all executed cases pass.
- Exits `1` whenever any Playwright, API, or data-check case fails.
- Always writes `verification/report.json` and `verification/report.html` (even on failure). Every failed case records its case `id`, `name`, `persona`, `url`, `error`, and `screenshot_path` (with screenshots copied into `verification/screenshots/`).

## How to Add a Case

### 1. API contract case (`tests/plan/cases/api/<tag>.yaml`)

The API runner loads every `*.yaml` / `*.yml` file under `tests/plan/cases/api/` in lexical order and supports two row shapes:

**Catalog matrix shape** (matches `tests/plan/cases/api/operations.yaml`, including YAML anchors/aliases):

```yaml
cases:
  - operationId: listBots
    method: GET
    path: /api/v1/bots
    allow:
      - owner
      - admin
      - member
      - viewer
      - approver
    deny: []
    cross_tenant: "404"
```

**Explicit single-case shape** (for per-ticket route assertions with custom payloads, headers, query params, and JSON body assertions):

```yaml
cases:
  - id: bots-create-owner
    name: Create bot as acme owner
    operationId: createBot
    area: bots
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

Notes:
- `persona` accepts either a role (`owner`, `admin`, `member`, `viewer`, `approver`, `operator`), a full seeded email (`owner@globex.test`), or `anonymous` / omitted for public operations.
- Response JSON is validated against the embedded OpenAPI 3.1 schema (`api/gen.GetSpec()`) automatically unless `validate_schema: false`.
- Tokens are minted via `cmd/hugo/dev.MintToken` (allowed only in `local`, `ci`, and `dev`) and are never logged or written to reports.

### 2. Playwright UI case (`tests/playwright/*.spec.ts` or `tests/playwright/suite/*.spec.ts`)

Import `test`, `expect`, and `annotateCase` from `fixtures/personas.ts`:

```ts
import { annotateCase, expect, test } from '../fixtures/personas.js';

test.use({ personaEmail: 'owner@acme.test' });

test('S21 system health page renders', async ({ personaPage, persona }, testInfo) => {
  await personaPage.goto('/health');
  annotateCase(testInfo, {
    caseId: 'screen-s21-health',
    persona: persona.email,
    url: personaPage.url(),
    area: 'web',
  });
  await expect(personaPage.getByTestId('ui-version')).toBeVisible();
});
```

`personaPage` automatically reuses the cached storage state under `tests/playwright/.auth/<slug>.json`, annotates the case with `persona` and `url`, and captures a full-page screenshot attachment on both pass and failure.

### 3. Data-check case

Write a JSON array (or `{ "cases": [...] }`) conforming to `report.CaseResult` and pass `VERIFY_DATA_JSON=path/to/data-checks.json` to `make verify`, or add a check directly in `tests/harness/cmd/verify/main.go`.

## How to Add a Persona

1. Add the user entry (`sub`, `email`, `email_verified`, `name`, `account`, `groups`) to `fixtures/data/idp/users.yaml` (single source of truth for both `hugo-fakes` `/fake/idp` and Playwright).
2. Add the matching user/grant rows to `seed/manifests/` and update `docs/spec/SEED.md` (rule `06-seed-sync`).
3. Both `tests/playwright/fixtures/personas.ts` and `tests/harness/api/runner.go` discover personas dynamically from `fixtures/data/idp/users.yaml`:
   - Entries with `email_verified: true`, at least one group, and a single account are automatically included in `loadSeededPersonas()` and `smoke.spec.ts`.
   - Negative/special entries (`email_verified: false`, empty `groups: []`, or multi-account `accounts: [...]`) are automatically grouped under `loadEdgeCaseUsers()` so they are available to targeted auth tests without breaking standard persona login smoke runs.

## How to Add an Area

1. **API area:** Set `area: <area-name>` (or `tags: [<area-name>]`) on rows in `tests/plan/cases/api/<area-name>.yaml`. Running `make verify AREA=<area-name>` executes every case whose `area`, `tags`, or filename stem matches `<area-name>`.
2. **Playwright UI area:** Pass `area: '<area-name>'` to `annotateCase(...)` and include `<area-name>` in the spec title or tag (for example `@roster`), then run `make verify AREA=<area-name>` (or `make verify AREA=web` for the full browser suite).
3. **Custom top-level area (e.g. `flutter` or `data`):** Register the runner branch in `make/verify/verify.mk` and `tests/harness/cmd/verify/main.go`, and list the corresponding facet in `tests/plan/runner/matrix.yaml`.
