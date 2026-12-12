# CHANGES

Ad hoc change requests (SPEC-SYNC-003). Append before writing code.

| id | request (verbatim) | scope | spec pages | docs | seed | tests | issue |
| --- | --- | --- | --- | --- | --- | --- | --- |
| CR-001 | Raise infra CI segment timeout and shard infra tests so cumulative Wave 0-6 infra suites pass within fast-required budget | Cloud CI fast/slow `infra` segment sharding (4 shards via `scripts/ci/shard.sh infra` and `scripts/ci/infra-segment.sh`) and `infra` job timeout headroom (`timeout-minutes: 15`, non-`infra` unchanged at `9`) | CICD.md, CHANGES.md | docs/ci/FAST-PATH.md | none | tests/infra/shard_test.sh, tests/infra/slow_ci_test.sh | G-033 |
| CR-004 | Implement the user-approved GitHub Actions budget optimization (cr_cron_and_main_only: keep 8x/4x PR shards intact, gate 3h/nightly crons, gate QEMU image builds on main pushes, and cancel superseded main runs) | Cancel superseded `main` runs in `fast.yml` (keeping `merge_group` non-cancellable and 8x/4x shards intact); restrict `go-core` extra pnpm/Node/Flutter/OpenAPI setup in `_segment.yml` to shard 1; gate scheduled runs in `slow-full.yml` and `slow-install.yml` behind `vars.HUGO_ENABLE_SLOW_CRON == 'true'` with zero-job skip and no false `slow-path red` issues; gate `push` to `main` builds in `images.yml` behind `vars.HUGO_BUILD_IMAGES_ON_MAIN == 'true'` with push-scoped concurrency cancellation | CICD.md, CHANGES.md | docs/ci/FAST-PATH.md | none | tests/infra/shard_test.sh, tests/infra/slow_ci_test.sh, tests/infra/release_json_test.sh | — |
