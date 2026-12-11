# MONOREPO and PROCESSES

## Zones

| Zone | Path | Rule |
| --- | --- | --- |
| Pack (read-only) | `HUGO/` | Never edited by implementation PRs; CI fails a PR that touches it |
| Living spec | `docs/spec/` | Source of truth after Day 0; every PR keeps it current (spec-sync) |
| Live contracts | `api/openapi/`, `api/asyncapi/`, `db/migrations/`, `config/casbin/`, `seed/`, `fixtures/data/`, `tests/plan/` | Seeded once by `HUGO/bootstrap.sh`; tickets edit these |
| Product | everything else | One ticket = one branch = one PR; a ticket changes only its lock folder plus the paths it lists |

## Tree

```text
VERSION                      base version (0.1.0)
Makefile                     only `include make/*/*.mk`
make/<area>/*.mk             one file per ticket that adds targets
cmd/{hugod,hugo-cloud,hugo-boxd,hugo,hugo-fakes,hugo-healthshim}/   binaries; wire.go is append-only
internal/                    agent, bot, engine, tools, mcp, skills, teach, browser, computer, box, boxproto, routines, policy,
                             plugins, memory, roster, store, sync, tunnel, cloud, auth, authz, secrets, seed, telemetry, buildinfo, httpx
pkg/ports/                   every port interface, fakes and conformance suites
api/openapi/                 hugo.v1.yaml, paths/<tag>.yaml, internal.yaml   (single source for every API)
api/asyncapi/events.v1.yaml  events; api/gen/ generated Go
db/migrations/               Postgres; db/migrations/bot/ SQLite
config/casbin/               model.conf, policy.csv
seed/manifests/              NNN-<entity>.yaml
fixtures/data/               llm, idp, mcp, engines, sites
apps/hugo_app/               Flutter app   · apps/web/  React web + portal · apps/extension/  WXT
packages/                    tokens, hugo_ui, hugo_chat, hugo_api (Dart), api-client-ts
images/computer/             computer image
deploy/{compose,helm,terraform,docker,bifrost}/
scripts/{buildinfo.sh,ci,ready.sh,ready.d,release,deploy,secrets,cloud,gates,openapi,specsync,testplan,lint}/
tooling/buildinfo.mjs
install/gcp/                 bootstrap.sh, roles.txt
tests/{plan,harness,playwright,contract,parity,e2e,security,load,drills,visual,flutter,infra}/
releases/R*.yaml             release manifests
plugins/                     first-party plugins
docs/{spec,technical,user,runbooks,adr,ci,gates}/
```

Append-only shared files: `cmd/*/wire.go`, `seed/manifests/000-index.yaml`, `config/casbin/policy.csv`, `scripts/specsync/map.yaml`, `scripts/ci/segments.yaml`, `scripts/secrets/manifest.yaml`, `docs/spec/**`. Conflicts in these are resolved by keeping both additions.

## Processes

`hugo-cloud serve --role api|hub|scheduler|worker` (4 deployments), `hugo-web` (static bundle + shim), `hugo-bifrost` and `hugo-otel-collector` (upstream image + `hugo-healthshim`), `hugo-fakes` (non-prod), `hugod` (devices, companions), `hugo-boxd` (companions), `hugo` (CLI). Ports and routes: INFRA.md. Versions: VERSIONING.md (every process serves `/healthz` with `X-Hugo-Version`).

## Branch rules

Branch `t/<TEMP_ID>-<slug>`; PR title `[<TEMP_ID>] <summary>`; trailer `Ticket: <TEMP_ID>`; squash merge through the merge queue; no direct pushes to main.
