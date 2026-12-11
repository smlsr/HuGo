# HUGO TEST PLAN

Seeded to `tests/plan/` by bootstrap. This folder is the re-runnable test plan: run it again and again, and add to it by adding rows to the catalogs. Delivered by tickets CON-VERIFY-HARNESS, CON-TESTPLAN and VER-*.

## Run

```bash
make test-plan            # list facets, commands, catalog counts
make test FACET=<name>    # one facet
make verify [AREA=web|flutter|api] [ENV=dev] [SHARD=i/n]
make test-all             # everything, writes tests/plan/results/<version>/summary.json
```

Every run records the 5-part version from `make version`. Results live in `tests/plan/results/<version>/`; `verification/report.html` has screenshots.

## Facets

| Facet | Command | Where it runs | Catalog |
| --- | --- | --- | --- |
| unit | `go test ./... ; pnpm -r test ; flutter test` | local CI + fast path | per package |
| contract | `make openapi-sync ; go test ./tests/contract/...` | local CI + fast path | cases/api/*.yaml |
| conformance | `go test ./pkg/ports/...` | fast path | port suites |
| integration | `go test -tags db ./internal/store/... ./internal/auth/...` | fast path (go-cloud segment) | per repository |
| box | `make test FACET=box` | slow path | inside the computer image |
| browser | `go test ./internal/browser/... ./internal/teach/...` | fast path (go-bot segment) | fixture sites |
| ui-web | `make verify AREA=web  (Playwright: personas, screens, clickables)` | slow path + on demand | cases/ui/*.yaml |
| ui-flutter | `make verify AREA=flutter` | slow path | tests/flutter/cases.yaml |
| e2e | `make test FACET=e2e` | slow path | tests/e2e/core |
| parity | `make test FACET=parity` | slow path | tests/parity/cases.yaml |
| security | `make test FACET=security  (isolation, injection, lints)` | slow path; lints on fast path | tests/security |
| failover | `make test FACET=failover` | nightly | tests/e2e/failover |
| load | `make test FACET=load ENV=dev` | on demand / weekly | tests/load |
| install | `make test FACET=install ENV=ci` | nightly | tests/drills |
| visual | `make test FACET=visual` | slow path | tests/visual |
| accessibility | `make test FACET=visual (axe)` | slow path | tests/visual/a11y.spec.ts |
| otel | `make verify-otel` | fast path | OBSERVABILITY catalog |
| acceptance | `scripts/gates/gverify.sh` | gate | Q1–Q10 in 00-FREEZE |

## Environments

Local seeded stack (`make up && make seed`) for everything except load and install; GCP `dev` for cloud verification and load; ephemeral `ci` for the install drill. Default project: org `acme`, bot `atlas`, persona `owner@acme.test`; cross-tenant persona `owner@globex.test`.

## Catalogs in this folder

- `cases/acceptance/queries.yaml` — Q1–Q10 with the command and the expected result
- `cases/api/operations.yaml` — every OpenAPI operation with the personas that must be allowed and denied (generated from the API model)
- `cases/ui/screens.yaml`, `cases/ui/clickables.yaml` — every screen and clickable with its expected result (generated from SCREENS.md)
- `cases/tickets/acceptance-criteria.yaml` — every ticket AC id, so `scripts/testplan/coverage.py` can fail when one has no test
- `cases/e2e/scenarios.yaml` — end-to-end journeys
- `runner/matrix.yaml` — the facet matrix above in machine form

## Adding to the plan

New route → a row in `cases/api/`. New screen or clickable → update `docs/spec/SCREENS.md` and run `scripts/testplan/gen_ui_cases.py`. New journey → a scenario in `cases/e2e/`. New facet → an entry in `runner/matrix.yaml`. A PR that adds a route, screen or clickable without its case fails the coverage check.

## Exit criteria (gate G-VERIFY)

All facets green on local and GCP dev for one build version; fleet `allUp && allVersionMatch`; footer version equals the fleet reference; drift drill passed; zero `x-status: planned` operations; audit chain verifies; ledger reconciles within 1%.
