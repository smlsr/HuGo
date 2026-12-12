# Cloud CI Fast Path (`fast.yml`)

The fast path is the merge-blocking GitHub Actions pipeline defined in `.github/workflows/fast.yml` and `.github/workflows/_segment.yml`. Its goal is to keep every PR green and mergeable in **under 10 minutes** while many agents and engineers merge continuously through the merge queue.

## 1. What runs when

| Trigger | Base diff ref | Affected segments | Merge-blocking check |
| --- | --- | --- | --- |
| `pull_request` (`main`) | `origin/<base_ref>` | Output of `scripts/ci/affected.sh --base origin/<base_ref> --committed-only --json` | `fast-required` |
| `merge_group` (`checks_requested`) | `github.event.merge_group.base_sha` | Output of `scripts/ci/affected.sh --base <base_sha> --committed-only --json` | `fast-required` |
| `push` (`main`) | `github.event.before` (fallback `HEAD~1`) | Output of `scripts/ci/affected.sh --base <base> --committed-only --json` | `fast-required` |
| `workflow_dispatch` | `origin/main` | Affected segments, or all 10 when `all=true` | `fast-required` |

### Job graph

1. **`version`** (VERSIONING.md V8.10): Runs `make --no-print-directory buildinfo-env` (`scripts/buildinfo.sh --env`) **once per run**, validates the 5-part version (`Major.Minor.Rel.Build.Hash`), and exports `version`, `base_version`, `build_number`, `commit_hash`, and `build_date` as job outputs. No downstream job recomputes the version.
2. **`plan`**: Runs `scripts/ci/affected.sh` against `scripts/ci/segments.yaml` to compute the affected segment list and expands each affected segment into its shard matrix:
   - Go segments (`go-core`, `go-cloud`, `go-bot`, `go-box`): **8 shards** by deterministic SHA-256 package hash (`scripts/ci/shard.sh go N/8 <dirs...>`).
   - Web segment (`web`): **4 shards** by deterministic Vitest test-file hash (`scripts/ci/shard.sh vitest N/4 --relative apps/web`).
   - Infra segment (`infra`): **4 shards** by deterministic non-Docker shell test-file hash (`scripts/ci/shard.sh infra N/4 tests/infra`, honored by `scripts/ci/infra-segment.sh unit` via `SHARD_INDEX`/`SHARD_TOTAL`; shard 1 also runs `lint`, `tests/harness`, compile checks, and `contract`; CR-001).
   - All other segments (`extension`, `flutter`, `openapi`, `spec`): **1 shard** (`1/1`).
   - Also detects `HUGO_SKIP_CI=1` skip signals (workflow env/input, commit message trailer `HUGO_SKIP_CI=1` / `Local-CI: skipped` / `[skip-local-ci]`, PR body line, or `skip-local-ci` / `hugo-skip-ci` PR label).
3. **`skip-ci-notice`** (conditional): Runs when `plan` detected `HUGO_SKIP_CI=1`. Emits a workflow `::notice` annotation, writes the notice to the run summary, and idempotently posts/updates one `<!-- hugo-skip-ci-notice -->` comment on non-fork pull requests.
4. **`segment`** (reusable workflow `.github/workflows/_segment.yml`): Matrix job running each planned `{segment, kind, shard, total_shards}`:
   - Restores language/tool caches (Go module & build cache, pnpm store on `node`, `contract`, and `go-core` shard 1 only—matching `Set up pnpm` 1-for-1 while leaving `setup-node` cache empty on `infra`—Flutter/Dart pub cache and OpenAPI CLI cache on `contract` and `go-core` shard 1 only, Terraform/TFLint on `infra`; shards `2..8` of `go-core` only set up Go 1.26.12 to run sharded `go test`, CR-004).
   - Shard `1` executes `lint`, sharded `unit`, and `contract` from `scripts/ci/segments.yaml`; shards `2..M` execute only sharded `unit`.
   - For the `spec` segment, enforces the read-only `HUGO/**` pack rule and `spec-sync` (`scripts/specsync/check.sh` once `CON-SPEC-SYNC` lands, with a built-in bootstrap gate enforcing `docs/spec/**` or a 10+ word `Spec-Impact: none — <reason>` trailer and rejecting `Spec-Impact: none` on API paths, printing the path-to-doc map hint on failure). Put `Spec-Impact: none — <10+ word reason>` in commit trailers (or PR body when squash-merging with `squash_commit_message: PR_TITLE_AND_BODY`) so `pull_request`, `merge_group`, and `push` runs always agree; on `merge_group`/`push`, `_segment.yml` also queries associated PR bodies via `gh api` when `GH_TOKEN` is available and degrades gracefully offline.
   - Uploads a JUnit XML artifact (`junit-<segment>-shard-<N>`) from `test-results/<segment>-shard-<N>.xml` on every run (`if: always()`), merging `lint`, shared-package (`packages/tokens`, `packages/api-client-ts`), and `contract` phase results alongside sharded `unit` results on shard 1 so no phase failure is ever dropped.
5. **`fast-required`**: The **only required status check** (referenced in `.github/merge-queue.yml`). Runs with `if: always()` and passes only when `version`, `plan`, `segment` (or skipped when zero segments were affected), and `skip-ci-notice` (when triggered) all succeeded.

## 2. The 10-minute budget

- `version`: `timeout-minutes: 5` (typically <20 s).
- `plan`: `timeout-minutes: 5` (typically <20 s).
- Each non-`infra` `segment` shard: `timeout-minutes: 9`.
- Each sharded `infra` `segment` job: `timeout-minutes: 15` headroom (CR-001; 4 shards keep typical wall-clock runtime well under 10 minutes).
- **No client binary builds on the fast path:** Flutter desktop/mobile binary builds are never run in `fast.yml`. They live in `slow-clients.yml` (`INF-CI-SLOW`) and run only on label `build:clients`, on `workflow_dispatch`, or in the scheduled `slow-full.yml` run.
- **No full Docker Compose stack on the fast path:** `infra` runs non-Docker unit tests (`HUGO_CI_DOCKER_TESTS=0` default); live compose stack suites run in `slow-full.yml`.
- **Sharding (`scripts/ci/shard.sh`):** Uses stable SHA-256 hashing (`int.from_bytes(sha256(item)[:8], "big") % M + 1`) so adding or removing a package or test file does not reshuffle unrelated shards and preserves per-shard build/test caches. Empty shards emit a valid 0-test JUnit XML report and exit `0` immediately.

### Running `scripts/ci/shard.sh` locally

```bash
# Shard Go packages by package hash (shard 1 of 8)
go list ./... | bash scripts/ci/shard.sh 1/8

# Discover and shard Go packages for specific directories
bash scripts/ci/shard.sh go 3/8 cmd/hugod internal/mcp internal/tools

# Discover and shard Vitest test files under apps/web (shard 2 of 4)
bash scripts/ci/shard.sh vitest 2/4 --relative apps/web

# Discover and shard non-Docker infra test scripts under tests/infra (shard 1 of 4)
bash scripts/ci/shard.sh infra 1/4 tests/infra
```

## 3. Merge queue

`.github/merge-queue.yml` declares the GitHub Merge Queue policy for `main`:

- Batch size: **10** (`max_entries_to_build: 10`, `max_entries_to_merge: 10`, `grouping_strategy: ALLGREEN`).
- Merge method: **SQUASH** (`squash_commit_message: PR_TITLE_AND_BODY`) with linear history so PR trailers (`Ticket:`, `Spec-Impact:`) survive into `main`.
- Required status check: **`fast-required`** only, with a 10-minute check response timeout.
- `fast.yml` subscribes to `merge_group: [checks_requested]` and never cancels in-progress `merge_group` runs (`cancel-in-progress: ${{ github.event_name != 'merge_group' }}`), while allowing superseded PR and `push` to `main` runs to cancel cleanly (CR-004).

## 4. How to add a segment

1. Append the new segment block to `scripts/ci/segments.yaml` (append-only shared file) with:
   - `kind`: one of `go`, `node`, `flutter`, `contract`, `infra`, `spec`.
   - `description`: one-line summary.
   - `paths`: list of repo-relative path globs.
   - `commands`: `lint`, `unit`, and `contract` shell commands.
2. Add fixture cases covering the new segment's path globs in `tests/infra/affected_test.sh`.
3. If the new segment introduces a new `kind` requiring extra toolchains or caches, add a conditional setup block to `.github/workflows/_segment.yml`. Existing kinds (`go` → 8 shards, `web` → 4 shards, `infra` → 4 shards, all others → 1 shard) are picked up automatically by `fast.yml`'s `plan` job with no workflow edits required.
4. Update `docs/spec/CICD.md` and `docs/ci/FAST-PATH.md` in the same PR.
5. Verify locally before pushing:
   ```bash
   act -W .github/workflows/fast.yml -n
   bash tests/infra/shard_test.sh
   bash tests/infra/affected_test.sh
   make ci-local
   ```
