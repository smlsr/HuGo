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
