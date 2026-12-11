# VERIFICATION — functional delivery, not green unit tests

## Per-ticket Verify AC

Every ticket that delivers something runnable has one AC starting `Verify:` executed on the running, seeded stack through the ingress: sign in or mint a token as a named seed persona, open the page or call the route, do what the ticket added, check status and body, confirm the side effect (row, event, command, object). Evidence goes in the PR ("Verify evidence") and RESULT.json.

## The suite: `make verify [ENV=] [AREA=] [SHARD=i/n]`

1. **Personas.** All eleven sign in through the fake IdP (`tests/playwright/fixtures/personas.ts`).
2. **Screens.** Every W screen loads to its ready state (`tests/plan/cases/ui/screens.yaml`, generated from SCREENS.md); Flutter integration tests cover F screens.
3. **Clickables.** Every clickable in SCREENS.md is activated and its stated result asserted (`cases/ui/clickables.yaml`).
4. **Routes.** Every OpenAPI operation is called per persona with the expected allow or deny (`cases/api/<tag>.yaml`) and validated against the document.
5. **Acceptance queries Q1–Q10** (00-FREEZE.md) as scripts under `tests/e2e`, `tests/security`, `tests/parity`.
6. **Data checks.** Audit chain verifies; ledger reconciles; no planned operation remains.
7. **Version self-test.** Fleet `allUp && allVersionMatch`; footer `ui-version` equals the fleet reference; drift drill.

Output: `verification/report.json` and `report.html` with screenshots. Gate `G-VERIFY` requires green on local **and** GCP dev.

## Test plan folder

The re-runnable test plan lives in `tests/plan/` (seeded from `HUGO/testplan/`): `TEST-PLAN.md`, `runner/matrix.yaml` (facets and commands), `cases/**` catalogs, `results/<version>/`. `make test-plan` lists facets; `make test FACET=<name>`; `make test-all`. Add a case by adding a YAML row; add a facet by adding a matrix entry.

## OpenAPI contract gate and test harness

- `make openapi-sync` (`make/gen/openapi.mk`; D-023) runs four sequential contract checks:
  1. `make openapi-lint` (`api/openapi/.redocly.yaml` + `scripts/openapi/redocly-plugin.mjs`) enforcing `operationId`, `x-audience`, explicit `security` + `x-authz: {obj, act}` (or `security: []` with `x-public-reason`), error responses, at least one example per operation, and `x-ticket` on `x-status: planned` operations.
  2. `make gen-check` verifying Go, TypeScript, and Dart generated artifacts match `api/openapi/hugo.v1.yaml`.
  3. `make openapi-routes-diff` (`scripts/openapi/routes_diff.go`) booting HUGO Chi routers with `pkg/ports/core/fakes`, walking `chi.Walk`, and diffing routes bidirectionally against `api/openapi/hugo.v1.yaml` and `api/openapi/internal.yaml`.
  4. `make openapi-breaking` (`scripts/openapi/breaking.sh` via `oasdiff breaking --fail-on ERR`) blocking breaking API changes unless accompanied by both an `API-Breaking: <reason>` trailer and a new `CR-nnn` or `D-nnn` entry in `docs/spec/CHANGES.md` or `docs/spec/DECISIONS.md`.
- `tests/contract/runner_test.go` provides `ContractHarness` (`kin-openapi/openapi3filter` with a Chi-backed route matcher supporting colon-action routes such as `/api/v1/oidc-providers/{providerId}:test`) to validate real HTTP responses (`status`, `Content-Type`, headers, JSON and RFC 9457 `application/problem+json` schemas, and 501 planned responses) against `api/openapi/hugo.v1.yaml`.
