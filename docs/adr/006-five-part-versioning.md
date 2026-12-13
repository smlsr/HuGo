# ADR-006: Single 5-Part Build Version (`Major.Minor.Rel.Build.Hash`)

- **Status:** Accepted
- **Date:** 2026-04-01
- **Spec references:** [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md), [`docs/spec/INFRA.md`](../spec/INFRA.md), [`docs/spec/CICD.md`](../spec/CICD.md)

## Context

HUGO ships six Go binaries (`hugo`, `hugo-boxd`, `hugo-cloud`, `hugo-fakes`, `hugo-healthshim`, `hugod`), a Vite/React web SPA, a Manifest V3 browser extension, a 5-platform Flutter app, a companion Debian computer image, and third-party containers (Bifrost, OTel Collector). Without a single build-stamped version across every artifact, operators cannot reliably detect mixed-build drift during rollouts, correlate logs/traces to commits, or enforce minimum client versions without rebuilding binaries.

## Decision

Adopt one canonical 5-part version format — **`Major.Minor.Rel.Build.Hash`** (for example, `0.1.0.190.4ec9fcc71`) — computed once at build time from the single root `VERSION` file by twin scripts (`scripts/buildinfo.sh` and `tooling/buildinfo.mjs`) and stamped into every binary, container image, web bundle, browser extension, Flutter app, and content bundle manifest (`bundle.json`).

Key invariants:

1. **Zero runtime git/CI lookup & zero hard-coding:** Go binaries receive `-ldflags "-X github.com/hugo-ai/hugo/internal/buildinfo.*=..."`; web and extension receive Vite `define`; Flutter receives `--dart-define` from `apps/hugo_app/tool/buildinfo.dart`; Dockerfiles assert `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` and stamp OCI labels (`org.opencontainers.image.version`, `.revision`, `.created`). Unstamped dev builds fall back deterministically to `0.0.0.0.dev`.
2. **Third-party image parity via `hugo-healthshim`:** Upstream containers (`hugo-bifrost`, `hugo-otel-collector`) ship alongside the stamped `hugo-healthshim` sidecar so every service row on `S21` (`/health`) answers `/healthz` with `X-Hugo-Version`, `X-Hugo-Commit`, and `Cache-Control: no-store`.
3. **Fleet parity & drift alerting:** `GET /api/v1/healthz?all=true` probes every registered service (excluding heartbeat-only devices from probed rollups per `D-V6`), computes `allVersionMatch`, exports OTel gauge `hugo.fleet.version_match` (`1` match, `0` drift), renders `DRIFT` badges on `S21`, triggers the footer reload prompt (`ui-version-update`), and drives Cloud Monitoring drift alerts (`HUGO (<env>) Fleet Version Drift`).
4. **Build once, promote digests:** `make images PUSH=1` tags images with the 5-part version and writes immutable `@sha256:` digests to `release.json`. Promotion and rollback move digests via `make deploy` / `make rollback` and never rebuild.

## Consequences

- **Positive:** Instant end-to-end provenance from browser footer (`ui-version`), HTTP headers (`X-Hugo-Version`), CLI (`hugo version`), OTel `service.version`, and structured JSON logs back to the exact git commit and CI build number.
- **Positive:** Automated deploy gates (`tier-parity` in `scripts/deploy/deploy.sh`) and drift/rollback drills (`tests/drills/drift.sh`, `tests/drills/rollback.sh`) verify whole-fleet parity deterministically.
- **Trade-off:** Every new process or container added to HUGO must wire `buildinfo` stamping, `/healthz`, a fleet registry entry, and Dockerfile version assertions in the same PR.
