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
make/<area>/*.mk             one file per ticket that adds targets (`make/core/core.mk` is the core spine)
go.mod                       module `github.com/hugo-ai/hugo`, `go 1.26.0`, `toolchain go1.26.12` (no `go.work`; D-001, D-002)
pnpm-workspace.yaml          JS/TS workspaces (`apps/web`, `apps/extension`, `packages/*`, `tests/playwright`)
turbo.json                   Turborepo task pipelines (`build`, `test`, `lint`)
.github/CODEOWNERS           owners per top-level folder (`@smlsr` on `smlsr/HuGo`); `/HUGO/**` marked read-only
cmd/README.md                one-line binary index and append-only `wire.go` rule
cmd/{hugod,hugo-cloud,hugo-boxd,hugo,hugo-fakes,hugo-healthshim}/   binaries; wire.go and optional wire_<domain>.go registrars are append-only
internal/                    agent, bot, engine, tools, mcp, skills, teach, browser, computer, box, boxproto, routines, policy,
                             plugins, memory, roster, store, sync, tunnel, cloud, auth, authz, secrets, seed, telemetry, buildinfo, httpx
pkg/ports/                   every port interface, fakes and conformance suites
api/openapi/                 hugo.v1.yaml, paths/<tag>.yaml, internal.yaml, .redocly.yaml (single source + Redocly ruleset)
api/oapi-codegen.yaml        oapi-codegen v2 config (chi strict server, models, client, embedded spec)
api/gen/                     server.gen.go (generated Go server/models/client), planned.go (501 planned-route router), events.gen.go (generated AsyncAPI events)
api/asyncapi/events.v1.yaml  AsyncAPI 3.0.0 event catalog (41 events); scripts/events/gen.go generates Go, TS, and Dart event types
db/migrations/               Postgres; db/migrations/bot/ SQLite
config/casbin/               model.conf, policy.csv
seed/manifests/              NNN-<entity>.yaml
fixtures/data/               llm, idp, mcp, engines, sites
assets/brand/                canonical HuGo brand artwork, transparent PNG cutouts, vector SVGs, and multi-platform `icons/` bundle (CR-006, CR-011)
apps/hugo_app/               Flutter app   · apps/web/  React web + portal · apps/extension/  WXT
packages/                    tokens, hugo_ui, hugo_chat, hugo_api (Dart), api-client-ts
images/computer/             computer image
deploy/{compose,helm,terraform,docker,bifrost}/
scripts/{buildinfo.sh,build,ci,events,ready.sh,ready.d,release,deploy,secrets,cloud,gates,openapi,specsync,testplan,lint}/
tooling/buildinfo.mjs
install/gcp/                 bootstrap.sh, roles.txt
tests/{plan,harness,playwright,contract,parity,e2e,security,load,drills,visual,flutter,infra}/
releases/R*.yaml             release manifests
plugins/                     first-party plugins
docs/{spec,technical,user,runbooks,adr,ci,gates}/
```

Append-only shared files: `cmd/*/wire.go`, optional `cmd/*/wire_*.go`, `seed/manifests/000-index.yaml`, `config/casbin/policy.csv`, `scripts/specsync/map.yaml`, `scripts/ci/segments.yaml`, `scripts/secrets/manifest.yaml`, `docs/spec/**`. Conflicts in these are resolved by keeping both additions.

## Processes

`hugo-cloud serve --role api|hub|scheduler|worker` (4 deployments), `hugo-web` (static bundle + shim), `hugo-bifrost` and `hugo-otel-collector` (upstream image + `hugo-healthshim`), `hugo-fakes` (non-prod), `hugod` (devices, companions), `hugo-boxd` (companions), `hugo` (CLI). Ports and routes: INFRA.md. Versions: VERSIONING.md (every process serves `/healthz` with `X-Hugo-Version`).

## Module, repository and Makefile spine

- **GitHub repository:** `smlsr/HuGo` (`.github/CODEOWNERS` assigns `@smlsr` per top-level folder and marks `/HUGO/**` read-only; D-001).
- **Go module:** `github.com/hugo-ai/hugo` in root `go.mod` with `go 1.26.0` and `toolchain go1.26.12`; `go.work` is not used (D-001, D-002).
- **JS/TS workspace:** `pnpm-workspace.yaml` (`apps/web`, `apps/extension`, `packages/*`, `tests/playwright`) with `turbo.json` tasks `build`, `test`, `lint`.
- **Makefile spine:** root `Makefile` contains only `include make/*/*.mk`. `make/core/core.mk` configures `GOPRIVATE` (`github.com/hugo-ai/*` plus the read-only `github.com/ttec-digital-humanify/ssokit` module), Go `>= 1.26.12` checking (`make/core/check-go.sh`), `help`, `fmt`, `lint`, and guarded bootstrap targets `test`, `gen`, and `ci-local` that yield automatically when their area `.mk` files land (D-003). `make/build/build.mk` and `scripts/build/manifest.sh` implement `make build` (`BIN=<name>`, `GOOS`, `GOARCH`) compiling stamped binaries into gitignored `dist/<os>_<arch>/` and writing `dist/build.json` (D-014).
- **OpenAPI code generation (`make/gen/gen.mk`):** `make gen` runs deterministic codegen for all three targets from `api/openapi/hugo.v1.yaml` (using `redocly bundle` into a temp file for generators that require a single document; D-016):
  - Go (`gen-go`): `oapi-codegen -config api/oapi-codegen.yaml` → `api/gen/server.gen.go`, paired with `api/gen/planned.go` (mounts every generated route on Chi and returns 501 `application/problem+json` `code: "not_implemented"` + `x-ticket` for `x-status: planned` operations).
  - TypeScript (`gen-ts`): `openapi-typescript` → `packages/api-client-ts/src/schema.gen.ts`, exported via `@hugo/api-client-ts` (`createApiClient` wrapping `openapi-fetch`).
  - Dart (`gen-dart`): `openapi-generator-cli -g dart-dio` (`serializationLibrary=json_serializable`, Dart SDK `>=3.13.0 <4.0.0`, committed `pubspec.lock`; D-015) + `packages/hugo_api/tool/postgen.dart` + `dart run build_runner build` → `packages/hugo_api/lib/{hugo_api.dart,src/}` (preserving sibling generated files such as `events.gen.dart`).
  - `make gen-check` appends via `GEN_CHECK_PATHS +=` (so sibling `make/gen/*.mk` fragments keep their paths), re-runs `make gen`, and fails non-zero listing every changed or hand-edited path under `GEN_CHECK_PATHS`.
- **OpenAPI sync gate (`make/gen/openapi.mk`):** `make openapi-sync` runs four sequential checks (D-023): `openapi-lint` (`api/openapi/.redocly.yaml` + `scripts/openapi/redocly-plugin.mjs`), `gen-check`, `openapi-routes-diff` (`scripts/openapi/routes_diff.go` booting fake-wired Chi routers and checking routes bidirectionally), and `openapi-breaking` (`scripts/openapi/breaking.sh` running `oasdiff breaking` against `main` and enforcing `API-Breaking:` + `CR-nnn`/`D-nnn`). `tests/contract/runner_test.go` provides the reusable `kin-openapi` contract harness.
- **AsyncAPI event generation (`make/gen/events.mk`):** `gen-events` (included as a prerequisite of `gen` and registered in `GEN_CHECK_PATHS`) runs `scripts/events/gen.go` over `api/asyncapi/events.v1.yaml` to generate `api/gen/events.gen.go`, `packages/api-client-ts/src/events.gen.ts` (re-exported by `@hugo/api-client-ts`), and `packages/hugo_api/lib/events.gen.dart` (`package:hugo_api/events.gen.dart`, preserved across `gen-dart`; D-030).
- **Cloud control-plane skeleton (`cmd/hugo-cloud/`, `internal/cloud/app/`):** Cobra entrypoint (`main.go`) supporting `serve --role api|hub|scheduler|worker`, `migrate up|status|check` (`migrate.go`), `seed [--reset]` (wired to `internal/seed.RunCLI`), `version`/`--version`, and `--healthcheck`; append-only `cmd/hugo-cloud/wire.go` exposes `register(func(*App))` and `registerSeedRunner`; `internal/cloud/app` holds `App` (ports container, `httpx` + `telemetry` Chi router, concrete `gen.Unimplemented{}` / `StrictServer` with `api/gen.MountPlanned` 501 fallback, GSM + env secrets, migration-aware `/readyz` + Memorystore private CA Redis probe, and graceful shutdown).

## Branch rules

Branch `t/<TEMP_ID>-<slug>`; PR title `[<TEMP_ID>] <summary>`; trailer `Ticket: <TEMP_ID>`; squash merge through the merge queue; no direct pushes to main. Root `/RESULT.json` is gitignored (D-004) — workers write it locally and attach its JSON in the PR body rather than committing it.
