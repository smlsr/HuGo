# DECISIONS

Answered build questions (SPEC-SYNC-003).

| id | question | answer | who | date | pages changed |
| --- | --- | --- | --- | --- | --- |
| D-V6 | Do heartbeat agents count in fleet rollups? | No; shown in a second table only | pack | 2026-12-10 | VERSIONING.md |
| D-001 | What are the repository owner/name and Go module path (GAP G-002 / A-01)? | GitHub repository is `smlsr/HuGo` (used by `.github/CODEOWNERS` with `@smlsr`, git remote, and cloud WIF). Go module path remains `github.com/hugo-ai/hugo` in `go.mod` for 100% compatibility with read-only `HUGO/tools/layout.py` and `HUGO/spec/VERSIONING.md` ldflags across all downstream tickets without editing `HUGO/**`. | INF-REPO | 2026-12-10 | 00-FREEZE.md, MONOREPO.md, GAP-REPORT.md |
| D-002 | How does `go.mod` pin Go 1.26.12 while passing `go build ./...` and `go mod tidy`? | `go1.26.12` is published upstream and resolves automatically under `GOTOOLCHAIN=auto`. Because Go's `-mod=readonly` rejects `go.mod` when `toolchain` equals `go`, `go.mod` declares `go 1.26.0` with `toolchain go1.26.12` (preserving both directives and auto-switching to `go1.26.12`), while `make lint` (`make/core/check-go.sh`) enforces active Go `>= 1.26.12` in under 5 s. | INF-REPO | 2026-12-10 | 00-FREEZE.md, MONOREPO.md |
| D-003 | How do bootstrap targets `test`, `gen`, and `ci-local` in `make/core/core.mk` coexist with later `make/*/*.mk` tickets without GNU Make override warnings? | `make/core/core.mk` guards `test`, `gen`, and `ci-local` with `ifeq ($(wildcard make/<area>/<file>.mk),)` so they work from INF-REPO and automatically yield when `CON-TESTPLAN` (`make/verify/testplan.mk`), `CON-CODEGEN` (`make/gen/gen.mk`), and `INF-CI-LOCAL` (`make/ci/ci.mk`) land. `make help` deduplicates target descriptions across `make/*/*.mk`. | INF-REPO | 2026-12-10 | MONOREPO.md, CICD.md |
