# CICD — build, CI, deploy and release model

The goal: push a lot of work without being slowed by CI or deploys. Four rules.

## 1. Local CI first

- `make ci-local` (`make/ci/ci.mk` → `scripts/ci/run.sh`) runs `lint`, `unit` and `contract` checks for the **segments a branch touched** (`scripts/ci/affected.sh` over `scripts/ci/segments.yaml`), in parallel, inside a 10-minute budget (`CI_BUDGET=600`). `make ci-fast` runs `lint` + `unit` only. `make ci-local ALL=1` runs every segment; `make ci-local SEGMENTS=<csv>` reruns specific segment(s); `make ci-affected` prints the affected segments. On failure, `make ci-local` exits non-zero and prints the failing segment, failing phase, log output, and exact rerun commands. `make/ci/ci.mk` supersedes the guarded `make/core/core.mk` bootstrap fallback (D-003).
- `scripts/ci/affected.sh` resolves changed files from `git diff --name-only origin/main...` plus local working-tree changes (`--committed-only` for committed diffs only, `--all`, `--json`, `--files`/`--stdin`/`--from-file` for fixtures) and fails closed if the base ref or merge-base cannot be resolved. Changes to `scripts/ci/segments.yaml`, `go.mod`, `go.sum`, `Makefile` or `make/**` trigger all segments; `spec` runs on every non-empty change (`always: true`) to enforce the read-only `HUGO/` guard and spec-sync checks.
- `lefthook.yml` defines the `pre-push` hook running `make ci-local`, skippable only with `HUGO_SKIP_CI=1` (reported by the cloud CI fast path). Agents run `make ci-local` before opening a PR (rule `08-verify`).
- Segments: `go-core`, `go-cloud`, `go-bot`, `go-box`, `web`, `extension`, `flutter`, `openapi`, `infra`, `spec`.

## 2. Cloud CI fast path (required checks)

- One workflow, `.github/workflows/fast.yml` (documented in `docs/ci/FAST-PATH.md`): `version` job (computed once via `make buildinfo-env`, VERSIONING V8.10), `plan` job (`scripts/ci/affected.sh --committed-only --json`), `skip-ci-notice` job (emits workflow notice, step summary, and idempotent PR comment when pushed with `HUGO_SKIP_CI=1`, D-032), and a matrix calling reusable `.github/workflows/_segment.yml` per affected segment, sharded via `scripts/ci/shard.sh` (Go tests in 8 shards by SHA-256 package hash, web Vitest files in 4 shards, Playwright by `--shard`), restoring toolchain caches and uploading JUnit XML artifacts (`test-results/<segment>-shard-<n>.xml`). One job, `fast-required`, is the only required check.
- Budget: green in under 10 minutes (`timeout-minutes: 9` per segment shard). Client apps (Flutter desktop/mobile) are **not** built on PRs or merges unless the PR has label `build:clients`.
- A merge queue (`.github/merge-queue.yml`, batch 10: `max_entries_to_build: 10`, `max_entries_to_merge: 10`, `ALLGREEN`, `SQUASH` with `PR_TITLE_AND_BODY`, required check `fast-required`) merges green PRs continuously; no merge windows.
- Gates in the fast path: `spec-sync` (`scripts/specsync/map.yaml` + `scripts/specsync/check.sh`, invoked by `scripts/ci/spec-segment.sh` and paired with `.github/pull_request_template.md`, with bootstrap fallback in `_segment.yml`; D-031, D-032), `openapi-sync` (`make/gen/openapi.mk`: `openapi-lint` via `api/openapi/.redocly.yaml` + `scripts/openapi/redocly-plugin.mjs`, `gen-check`, `openapi-routes-diff` via `scripts/openapi/routes_diff.go`, and `openapi-breaking` via `scripts/openapi/breaking.sh` / `oasdiff`; D-023), policy matrix test, telemetry and auth-library lints.

## 3. Slow path (never on the merge path)

- `slow-full.yml` every 3 hours on main and on demand: `make up && make seed && make verify`, every segment, client builds.
- `slow-install.yml` nightly: install from scratch locally and `make cloud-up ENV=ci && make verify ENV=ci && make cloud-down ENV=ci`.
- `slow-clients.yml`, `slow-pkg-*.yml`: on label, on demand, or inside the full run.
- A red slow run opens or updates one issue `slow-path red`; it never blocks merges by itself.

## 4. Build, version, deploy, release

- **Version on `make build`.** Every build pre-checks `VERSION`, stamps `Major.Minor.Rel.Build.Hash` into all six Go binaries under gitignored `dist/<os>_<arch>/` (`make/build/build.mk`; `make build BIN=<name>` builds one), and writes deterministic `dist/build.json` (`scripts/build/manifest.sh`, VERSIONING.md, D-014).
- **Images on demand, built once.** `make images` (`make/release/images.mk` -> `scripts/release/images.sh`) builds all six images (`hugo-cloud`, `hugod`, `hugo-boxd`, `hugo-fakes`, `hugo-healthshim` via parameterized `deploy/docker/go.Dockerfile` and `web` via `deploy/docker/web.Dockerfile`) into the local Docker daemon (`PUSH=0`) and writes gitignored `dist/release.json`. `make images PUSH=1` (and the non-required `.github/workflows/images.yml` asynchronously on `push` to `main` or `workflow_dispatch`, using GCP Workload Identity Federation and never deploying) builds multi-arch (`linux/amd64,linux/arm64`) via `docker buildx`, pushes by immutable digest to Artifact Registry, signs every pushed digest with `cosign sign --yes` (keyless OIDC or `COSIGN_KEY`), writes `dist/release.json`, and indexes it via `scripts/release/index.sh` into `gs://<releases-bucket>/releases/<version>/release.json`, `releases/by-build/<build>`, `releases/by-hash/<shortHash>` (refusing to overwrite duplicate commits/versions/builds), and `releases/latest` (VERSIONING.md V8.9–V8.10, D-022).
- **Deploy when you choose.** `make deploy ENV=<env> REL=<build number | short hash | 5-part version | latest>` resolves a release.json, renders secret-free `values.<env>.yaml` via `scripts/cloud/values.sh` (`make helm-values`), and moves `@sha256:` digests with `deploy/helm/hugo` (`values.schema.json` rejects image tags and missing CPU/memory resources, and `pre-install,pre-upgrade` hook Job `hugo-cloud-migrate` runs `hugo-cloud migrate up` before pods roll; `D-029`); it never rebuilds and is never triggered by a merge. `deploy.yml` is `workflow_dispatch` only. After rollout, `tier-parity` waits for `/api/v1/healthz?all=true` to report the release on every service, then runs the smoke suite; failure rolls back.
- **A release is a group of tickets.** `releases/R0.yaml … R5.yaml` are generated deterministically from `HUGO/tickets/HUGO_TICKETS.json` (`release:R0`..`release:R5`, 275 tickets total: R0 50, R1 93, R2 46, R3 11, R4 64, R5 11) with release metadata, required gates (`gates/<GATE>.json`), and ticket summaries (`D-028`). `make/release/release.mk` exposes: `make release-status` (`scripts/release/cut.sh --status`) showing merged/remaining counts and gate status against `HEAD` (or `R=<id>` for detailed missing tickets and gate checks); `make release-cut R=<id>` (`scripts/release/cut.sh`) verifying every listed ticket is merged via an exact whole-line `Ticket: <ID>` commit trailer and every declared gate evidence file reports pass (`ok: true` / `status: pass`), computing the 5-part commit-stamped version via `scripts/buildinfo.sh`, creating annotated tag `v<version>` (idempotent at the same commit; refusing to move an existing tag), and atomically writing `releases/<R>.lock.json` (`{release, title, version, tag, commit, cutAt, gates, tickets: [{id, commit, summary}]}`) — exiting `1` without tagging or writing a lockfile if any ticket is unmerged or any gate is missing/red; and `make release-notes R=<id>` (`scripts/release/notes.sh`) building deterministic Markdown grouped into `Highlights` (`announce`) and `Internal & Maintenance` (`silent`) by impact area from `HUGO/tickets/HUGO_TICKETS.json` `releaseNotes` (with `AUDIENCE`, `VISIBILITY`, and `OUT` filters).

| Release | Contents | Gate |
| --- | --- | --- |
| R0 Foundation | Infra, contracts, CI, versioning | G0 Infra |
| R1 Core | Store, auth, engines, runtime, policy, tunnel/sync, cloud API, seed, client foundations | G-SEED, G-API (partial) |
| R2 Capabilities | Computers, browser, MCP, skills, teach, routines, memory, roster | G-API |
| R3 Platform | Failover, plugins/registry, HUGO Inference, MCP gateway | G-API |
| R4 Clients | Flutter and web screens, packaging, mobile, extension | — |
| R5 GA | Verification, hardening, docs | G-VERIFY |

## Commands

`make help` · `make build` · `make version` · `make gen` · `make gen-check` · `make openapi-lint` · `make openapi-routes-diff` · `make openapi-breaking` · `make openapi-sync` · `make ci-local` · `make ci-fast` · `make ci-affected` · `make up` / `down` · `make seed` · `make ready` / `doctor` · `make verify` / `verify-smoke` · `make test FACET=` / `test-all` / `test-plan` · `make images` · `make helm-lint` / `helm-values` / `helm-test` · `make cloud-init` / `cloud-up` / `cloud-down` · `make deploy` / `rollback` · `make release-status` / `release-cut` / `release-notes` · `make verify-otel`.
