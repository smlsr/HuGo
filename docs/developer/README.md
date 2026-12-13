# HUGO Developer Guide

This guide explains how to build, test, extend, and verify HUGO cleanly while keeping live contracts, specifications, seed data, and documentation synchronized.

## 1. Repository Layout

| Path | Purpose |
| --- | --- |
| `HUGO/` | **Read-only** build pack (`HUGO/tickets/HUGO_TICKETS.json`, reference wireframes). Never edit `HUGO/**`; CI fails any PR that touches it. |
| `docs/spec/` | Living specification (source of truth: `DESIGN.md`, `DOMAIN-FLOWS.md`, `SCREENS.md`, `SCHEMA.md`, `INFRA.md`, `VERSIONING.md`, `SEED.md`, `VERIFICATION.md`, `OBSERVABILITY.md`, `AUTH-TENANCY.md`). |
| `docs/{user,operator,developer,technical,runbooks,adr}/` | User, operator, developer, technical, runbook, and ADR documentation checked by `scripts/docs/check.sh`. |
| `api/openapi/`, `api/asyncapi/` | OpenAPI 3.1 and AsyncAPI 3.0 live contracts (`make gen`, `make openapi-sync`). |
| `api/gen/`, `packages/api-client-ts/`, `packages/hugo_api/` | Generated Go (Chi strict server & client), TypeScript, and Dart SDKs. Never hand-edit generated DTOs. |
| `cmd/` | Six Go binaries: `hugo`, `hugo-cloud`, `hugod`, `hugo-boxd`, `hugo-fakes`, `hugo-healthshim`. |
| `pkg/ports/` | Core Go port interfaces and fakes (`Tx`, `Repo[T]`, `Secrets`, `Blobs`, `Bus`, `Policy`, `UsageMeter`, `BrowserRouter`, `Notifier`, `Push`, etc.). |
| `internal/` | Implementation packages (`cloud/`, `bot/`, `agent/`, `auth/`, `authz/`, `billing/`, `browser/`, `cache/`, `inference/`, `mfa/`, `policy/`, `routines/`, `secrets/`, `seed/`, `skills/`, `store/`, `sync/`, `telemetry/`, `tunnel/`, `vault/`). |
| `apps/web/`, `apps/extension/`, `apps/hugo_app/` | React/Vite web app & portal, Chrome/Edge MV3 extension, and Flutter 5-platform native app. |
| `db/migrations/` | Expand-only SQL migrations for Cloud Postgres (`db/migrations/*.sql`) and local `hugod` SQLite (`db/migrations/bot/*.sql`). |
| `config/casbin/` | Casbin model and `policy.csv` authorization rules. |
| `seed/manifests/` | Idempotent YAML seed manifests ordered by `seed/manifests/000-index.yaml`. |
| `deploy/` | Dockerfiles (`deploy/docker/`), Compose spine & drop-ins (`deploy/compose/`), Helm chart (`deploy/helm/hugo/`), and Terraform modules/envs (`deploy/terraform/`). |
| `scripts/`, `make/` | Turnkey build, CI, codegen, docs checks, operational drills (`scripts/drills/`), readiness (`scripts/ready.d/`), and modular Makefile fragments (`make/*/*.mk`). |
| `tests/` | Contract, E2E, Playwright, infra, docs (`tests/docs/`), drills (`tests/drills/`), and test-plan runner (`tests/plan/`). |

## 2. Prerequisites & Toolchain

- **Go:** `1.26.12` (verified by `make lint` / `make/core/check-go.sh`; no `go.work` file permitted).
- **Node.js / pnpm:** Node `22.x` + `pnpm` workspace for `apps/web`, `apps/extension`, `packages/api-client-ts`, and `tests/playwright`.
- **Flutter / Dart:** Flutter SDK for `apps/hugo_app` and `packages/hugo_{api,ui,chat}`.
- **Python 3:** Used by readiness, OTel assertion, spec-sync, test-plan coverage, and docs verification scripts.
- **Docker / Compose / Helm / Terraform:** Required for full stack (`make up`), Helm lint (`make helm-lint`), and cloud infra commands.

Configure local git hooks once so pre-push gates run before pushing:

```bash
make hooks
```

## 3. Core Engineering Rules

1. **OpenAPI First:** Define every internal and external HTTP route, parameter, schema, status code, and `x-authz: {obj, act}` (or `security: []` + `x-public-reason`) in `api/openapi/` first, then run:

```bash
make gen
make openapi-sync
```

2. **Port Interfaces & Fakes:** Depend on `pkg/ports` interfaces in domain code and test with their fakes (`hugo-fakes`, `fixtures/data/`). Never call live third-party APIs in automated tests.
3. **Casbin Authorization Only:** Never branch on role names (`if role == "admin"`). Route every authorization check through `internal/authz/enforcer`, add `p` rows to `config/casbin/policy.csv`, and write allow + deny tests (cross-tenant → `404`; visible without permission → `403`).
4. **SSO via `ssokit` Only:** Authentication uses `github.com/ttec-digital-humanify/ssokit`. Never add third-party auth SDKs or hand-rolled OIDC clients, and return the single uniform `401` body on link refusals without logging emails or tokens.
5. **Telemetry & Never-Log Discipline:** Use `internal/telemetry` (OpenTelemetry SDK + OTLP only; never import StatsD/Datadog/Prometheus clients or expose `/metrics`). Keep metric attributes low-cardinality (zero entity IDs) and never log tokens, secrets, passwords, message content, or email on auth refusal.
6. **Single 5-Part Version:** Never hard-code versions or read git/CI at runtime. Build binaries with `make build` (`scripts/buildinfo.sh`) and verify with `make version`.
7. **Spec-Sync & Seed-Sync:** Any code change updates affected `docs/spec/**`, user/technical/runbook docs, and `seed/manifests/*.yaml` in the same PR.

## 4. Day-to-Day Developer Workflow

```bash
# 1. Inspect current build stamp & compile stamped Go binaries
make version
make build

# 2. Format, lint, and run affected CI checks fast
make fmt
make lint
make ci-fast

# 3. Run full local CI (lint + unit + contract across affected segments)
make ci-local

# 4. Run docs freshness checks and Go drill tests
bash scripts/docs/check.sh
go test -race ./tests/docs/... ./tests/drills/...

# 5. Verify ticket AC test coverage
make test-coverage TICKET=VER-DOCS
make test-coverage TICKET=VER-DEPLOY-DRILLS

# 6. Stand up seeded stack and verify through ingress (https://hugo.localtest.me)
make up && make seed && make ready
make verify-smoke
```

## 5. Writing Tests & Naming Acceptance Criteria

- Every acceptance criterion maps to at least one executable test containing `AC<n>` in its test name (for example, `TestVERDOCS_AC1_EveryScreenAndMakeTargetDocumented`) verified by `scripts/testplan/coverage.py` (`make test-coverage`).
- Always run Go tests with `-race` (`go test -race ./...`).
- UI clickables must carry their canonical `data-testid` / Flutter `Key` from [`docs/spec/SCREENS.md`](../spec/SCREENS.md) and cover all five screen states (`loading`, `empty`, `error`, `ready`, `offline`).

## 6. Further Technical Reading

- [Technical Reference & Complete `make` Target Catalog](../technical/README.md)
- [Model Router & Two-Step Staged Execution (`CR-010`)](../technical/model-router-staging.md)
- [MCP Paste Parser](../technical/mcp-paste.md)
- [Policy Cards & Evaluation](../technical/policy-cards.md)
- [Routines & Watch Triggers](../technical/routines-watch.md)
- [Architecture Decision Records (ADRs)](../adr/README.md)
