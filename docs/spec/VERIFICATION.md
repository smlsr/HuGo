# VERIFICATION — functional delivery, not green unit tests

## Per-ticket Verify AC

Every ticket that delivers something runnable has one AC starting `Verify:` executed on the running, seeded stack through the ingress: sign in or mint a token as a named seed persona, open the page or call the route, do what the ticket added, check status and body, confirm the side effect (row, event, command, object). Evidence goes in the PR ("Verify evidence") and RESULT.json.

## The suite: `make verify [ENV=] [AREA=] [SHARD=i/n]`

Implemented by `make/verify/verify.mk`, `tests/playwright/`, and `tests/harness/` (`CON-VERIFY-HARNESS`, D-024). See `tests/harness/README.md` for how to add cases, personas, and areas.

- **`make verify-smoke [ENV=] [SHARD=i/n]`** runs the fast smoke suite: Playwright `smoke.spec.ts` via `pnpm --filter playwright run e2e` (logging in every active seeded persona through `/fake/idp` and loading `/` with full-page screenshots), live ingress & fake IdP readiness checks (`/_ready/ingress`, `/fake/idp/.well-known/openid-configuration`), and the seeded persona catalog data check.
- **`make verify [ENV=] [AREA=] [SHARD=i/n]`** runs Playwright (`tests/playwright/` with `chromium`, `firefox`, `webkit` projects; `PW_PROJECT=chromium` by default, `PW_ALL_BROWSERS=1` for all three; `HUGO_BASE_URL` defaulting to `https://hugo.localtest.me`; `"test"` runs offline typecheck + `--list` for `pnpm -r test` while `"e2e"`/`"verify"` run live Playwright), the Go API contract runner (`tests/harness/api/runner.go` executing `tests/plan/cases/api/*.yaml` with OpenAPI operation tag enrichment for `AREA=<tag>`, OpenAPI request-body synthesis, RFC 6455 WebSocket `101 Switching Protocols` handshake support, and strict HTTP status / media-type / body / OpenAPI 3.1 response schema validation via `api/gen.GetSpec()`), data checks (`AREA=` empty/`all`/`data`, plus optional `VERIFY_DATA_JSON`), and the clean-log gate (`python3 scripts/stack/clean_logs_check.py`) after startup + seed + smoke flows, merging everything via `tests/harness/report/report.go` (`tests/harness/cmd/verify/main.go`).
- **Failure & area/shard contract:** any failing Playwright, API, or data check — or an `AREA` filter matching 0 unsharded cases — causes `make verify` / `make verify-smoke` to write `verification/report.json` and `verification/report.html` (copying PNG screenshots into `verification/screenshots/` and naming each failing case ID/name, persona, URL, error, and screenshot path) before exiting non-zero (`cmd/verify` exits `1`). Valid individual shards (`SHARD=k/n`) of a non-empty selection that receive 0 cases exit `0`.

1. **Personas.** All eleven active seeded personas (`owner`/`admin`/`member`/`viewer`/`approver` for `acme` and `globex`, plus `operator@hugo.test`; negative/special entries `unverified@acme.test`, `nogroups@acme.test`, `multi@acme.test` categorized separately) sign in once through `/fake/idp` (`tests/playwright/fixtures/personas.ts`) with storage states cached under gitignored `tests/playwright/.auth/`.
2. **Screens.** Every W screen loads to its ready state (`tests/plan/cases/ui/screens.yaml`, generated from SCREENS.md); Flutter integration tests cover F screens.
3. **Clickables.** Every clickable in SCREENS.md is activated and its stated result asserted (`cases/ui/clickables.yaml`).
4. **Routes.** Every OpenAPI operation is called per persona with the expected allow or deny (`cases/api/<tag>.yaml`, expanded from matrix or explicit rows with persona tokens minted via `cmd/hugo/dev.MintToken`) and validated against the embedded OpenAPI 3.1 document.
5. **Acceptance queries Q1–Q10** (00-FREEZE.md) as scripts under `tests/e2e`, `tests/security`, `tests/parity`.
6. **Data checks.** Audit chain verifies; ledger reconciles; seeded persona catalog validates; no planned operation remains; and `scripts/stack/clean_logs_check.py` reports zero unexpected `WARN` / `ERROR` records across `hugo-cloud`, `hugod`, `hugo-bifrost`, and `hugo-otel-collector` (plus Cloud Logging in GCP envs).
7. **Version self-test.** Fleet `allUp && allVersionMatch`; footer `ui-version` equals the fleet reference; drift drill.

Output: gitignored `verification/report.json`, `verification/report.html`, and `verification/screenshots/` stamped with `internal/buildinfo`. Gate `G-VERIFY` requires green on local **and** GCP dev.

## Test plan folder

The re-runnable test plan lives in `tests/plan/` (`CON-TESTPLAN`, D-035; seeded from `HUGO/testplan/`):
- `tests/plan/runner/matrix.yaml` — canonical 18-facet matrix (`unit`, `contract`, `conformance`, `integration`, `box`, `browser`, `ui-web`, `ui-flutter`, `e2e`, `parity`, `security`, `failover`, `load`, `install`, `visual`, `accessibility`, `otel`, `acceptance`), each with a direct non-recursive shell `command`, execution cadence (`runs`), `catalog`, `catalog_spec`, `requires_paths`, `default_env`, optional `include_in_all` (`false` for meta-gate `acceptance`, which itself invokes `make test-all`), and validated `owner_ticket`. `tests/plan/runner/playwright.visual.config.mjs` targets repo-root `tests/visual/` for the `visual` and `accessibility` facets.
- `tests/plan/runner/run.py` + `make/verify/testplan.mk` — `make test-plan` prints every facet with its command and live catalog count; `make test` runs `go test ./...` when `FACET` is omitted (superseding `make/core/core.mk`, D-003) and runs a single facet when `FACET=<name>` is passed; `make test-all` runs every non-meta-gate facet in matrix order (with `HUGO_TESTPLAN_STACK` re-entrancy guard and `MAKEFLAGS`/`FACET` scrubbing) and writes `tests/plan/results/<version>/summary.json` stamped with `scripts/buildinfo.sh`; `make test-coverage` invokes `scripts/testplan/coverage.py`.
- `scripts/testplan/coverage.py` — checks ticket acceptance criteria in `HUGO/tickets/HUGO_TICKETS.json` against executable repo test names (never comments or docstrings) and structured YAML cases under `tests/plan/cases/**` (excluding `cases/tickets/acceptance-criteria.yaml` itself), supporting multi-letter and single-letter gate ticket IDs (`G-SEED`, `G-API`, `G-VERIFY`), failing closed on `git log` errors under `--merged-only`, and exiting `1` listing each uncovered `<TICKET_ID> <AC_ID>`. Supports `--ticket <ID>`, `--merged-only`, `--json`, and `--selftest`.
- `tests/plan/CONTRIBUTING.md` — guide for adding a case file, a facet, a persona, and AC coverage.
- `tests/plan/cases/**` — declarative API, UI, E2E, acceptance, and ticket AC catalogs. Add a case by adding a YAML row; add a facet by adding a `matrix.yaml` entry.

## OpenAPI contract gate and test harness

- `make openapi-sync` (`make/gen/openapi.mk`; D-023) runs four sequential contract checks:
  1. `make openapi-lint` (`api/openapi/.redocly.yaml` + `scripts/openapi/redocly-plugin.mjs`) enforcing `operationId`, `x-audience`, explicit `security` + `x-authz: {obj, act}` (or `security: []` with `x-public-reason`), error responses, at least one example per operation, and `x-ticket` on `x-status: planned` operations.
  2. `make gen-check` verifying Go, TypeScript, and Dart generated artifacts match `api/openapi/hugo.v1.yaml`.
  3. `make openapi-routes-diff` (`scripts/openapi/routes_diff.go`) booting HUGO Chi routers with `pkg/ports/core/fakes`, walking `chi.Walk`, and diffing routes bidirectionally against `api/openapi/hugo.v1.yaml` and `api/openapi/internal.yaml`.
  4. `make openapi-breaking` (`scripts/openapi/breaking.sh` via `oasdiff breaking --fail-on ERR`) blocking breaking API changes unless accompanied by both an `API-Breaking: <reason>` trailer and a new `CR-nnn` or `D-nnn` entry in `docs/spec/CHANGES.md` or `docs/spec/DECISIONS.md`.
- `tests/contract/runner_test.go` provides `ContractHarness` (`kin-openapi/openapi3filter` with a Chi-backed route matcher supporting colon-action routes such as `/api/v1/oidc-providers/{providerId}:test`) to validate real HTTP responses (`status`, `Content-Type`, headers, JSON and RFC 9457 `application/problem+json` schemas, and 501 planned responses) against `api/openapi/hugo.v1.yaml`.
