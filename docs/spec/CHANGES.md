# CHANGES

Ad hoc change requests (SPEC-SYNC-003). Append before writing code.

| id | request (verbatim) | scope | spec pages | docs | seed | tests | issue |
| --- | --- | --- | --- | --- | --- | --- | --- |
| CR-001 | Raise infra CI segment timeout and shard infra tests so cumulative Wave 0-6 infra suites pass within fast-required budget | Cloud CI fast/slow `infra` segment sharding (4 shards via `scripts/ci/shard.sh infra` and `scripts/ci/infra-segment.sh`) and `infra` job timeout headroom (`timeout-minutes: 15`, non-`infra` unchanged at `9`) | CICD.md, CHANGES.md | docs/ci/FAST-PATH.md | none | tests/infra/shard_test.sh, tests/infra/slow_ci_test.sh | G-033 |
