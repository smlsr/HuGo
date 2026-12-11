## Ticket

- Ticket ID: `<TEMP_ID>`
- Summary: <!-- one-line summary of the deliverable -->
- Trailer (keep in commit / PR body):

```text
Ticket: <TEMP_ID>
```

## Spec & docs updated

- [ ] Updated affected living spec pages under `docs/spec/**`
- [ ] Updated affected technical / user / runbook docs under `docs/**` (if applicable)
- [ ] Recorded any answered design decision (`D-nnn`) in `docs/spec/DECISIONS.md` or ad hoc change request (`CR-nnn`) in `docs/spec/CHANGES.md` (if applicable)
- [ ] Confirmed `HUGO/**` was not edited

<!--
For non-API changes with zero behavioral/contract spec impact only, add a trailer on its own line:
Spec-Impact: none — <reason of 10 or more words explaining why no living spec page changed>
Note: API changes under api/openapi/**, api/asyncapi/**, api/oapi-codegen.yaml, api/gen/**, packages/api-client-ts/**, or packages/hugo_api/** can NEVER use Spec-Impact: none.
-->

## Seed updated

- [ ] Updated `seed/manifests/*.yaml` and `docs/spec/SEED.md` (if adding/altering any entity, table, field, enum, role, screen, report, or flow)
- [ ] Verified `make seed` stays idempotent (or N/A — no seed-relevant model/flow changes)

## Verify evidence

- Test command: <!-- e.g. bash tests/infra/specsync_test.sh -->
- `make ci-local`: <!-- PASS / affected segments -->
- `Verify:` acceptance step (on seeded stack via `https://hugo.localtest.me` as `owner@acme.test`, where applicable):
  - <!-- attach command output / evidence -->
- `RESULT.json` summary:
  - <!-- paste RESULT.json contents (root /RESULT.json is gitignored per D-004) -->
