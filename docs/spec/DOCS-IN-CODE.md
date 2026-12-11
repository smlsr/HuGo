# DOCS IN CODE and spec-sync

## §0 Spec-sync (merge-blocking)

- **SPEC-SYNC-001** `docs/spec/**` is the product's source of truth from Day 0. `HUGO/spec/**` is the frozen baseline and is never edited.
- **SPEC-SYNC-002** Every PR that generates or changes code updates, in the same PR, every affected spec page (behaviour, flows, API, schema, events, config, screens, NFRs, ports, ACs), technical doc (developer/admin docs, runbooks, ADRs), user doc and seed manifest, or carries the trailer `Spec-Impact: none — <reason of 10 or more words>`. A PR that changes an API can never use that trailer.
- **SPEC-SYNC-003** A question answered during the build is a decision: record `D-nnn | question | answer | who | date | pages changed` in `docs/spec/DECISIONS.md` and change the affected pages in the PR that acts on it. An ad hoc request (not a ticket) is a change request: append `CR-nnn` (request verbatim, scope, spec pages, docs, seed, tests) to `docs/spec/CHANGES.md` before any code. Gaps, contradictions and bugs found during build or test are written back to the spec in the same PR when in scope, else appended to `docs/spec/GAP-REPORT.md` with a follow-up in RESULT.json.
- **SPEC-SYNC-004** The CI gate `spec-sync` (ticket CON-SPEC-SYNC; `scripts/specsync/map.yaml` + `scripts/specsync/check.sh`, invoked by `scripts/ci/spec-segment.sh` and tested by `tests/infra/specsync_test.sh`, D-031) maps code paths to doc/spec/seed paths and fails a PR that changes mapped code without a matching doc change or valid `Spec-Impact: none — <10+ words>` trailer, fails any API contract/generated client path (`api/openapi/**`, `api/asyncapi/**`, `api/oapi-codegen.yaml`, `api/gen/**`, `packages/api-client-ts/**`, `packages/hugo_api/**`) that carries `Spec-Impact: none`, and always fails any edit under `HUGO/**` (`pack is read-only`). `.github/pull_request_template.md` provides the PR checklist sections (`Ticket`, `Spec & docs updated`, `Seed updated`, `Verify evidence`).

## §1 Other merge-blocking documentation rules

- Every exported Go symbol in `pkg/ports` and every package has a doc comment stating its contract.
- Every OpenAPI operation has a summary, an example and `x-authz` or `x-public-reason`.
- Every make target appears in `docs/technical/README.md`; every screen has a section in `docs/user/README.md` with a screenshot from the Playwright run (`scripts/docs/check.sh`).
- Every new process adds its rows to `docs/spec/INFRA.md`, `PROCESSES` in MONOREPO.md and the fleet registry in VERSIONING.md.
- Every new instrument is added to `docs/spec/OBSERVABILITY.md` before code uses it.
- ADRs live in `docs/adr/NNN-title.md`; runbooks in `docs/runbooks/`.

## §2 RESULT.json (every ticket PR)

`{ "ticket", "version", "tests": {"command","passed"}, "verify": {"steps","evidence"}, "spec_updates": [], "docs_updates": [], "api_updates": [], "seed_updates": [], "follow_ups": [] }`

Root `/RESULT.json` is gitignored (D-004) so parallel ticket PRs never conflict on `main` or escape their lock folders: write `RESULT.json` locally in the worker checkout and include its contents in the PR description.
