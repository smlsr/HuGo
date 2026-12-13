# Cloud CI Fast Path (`fast.yml`)

The fast path is the merge-blocking GitHub Actions pipeline defined in `.github/workflows/fast.yml`, `scripts/ci/cloudbuild-ci.yaml`, `scripts/ci/cloudbuild-run.sh`, `scripts/ci/cloudbuild-worker.sh`, and fallback `.github/workflows/_segment.yml`. Its goal is to keep every PR green and mergeable in **under 10 minutes** (typically **2–4 minutes** on warm Cloud Build runs) while eliminating GitHub Actions `ubuntu-latest` runner burn. CR-013 added local pre-push gating, draft-PR zero-run behavior, restore-only PR Go caches, and `main` cache warming; CR-015 offloads heavy segment execution onto Google Cloud Build (`E2_HIGHCPU_32`) in GCP project `hugo-517401` using existing `secrets.GCP_SA`; CR-025 unlocks full 32-vCPU parallelism (up to 16 unpacked/sharded concurrent lanes, dynamic CFS core sharing, Go `unit`/`contract` test deduplication, `--no-clobber` PR `GOCACHE` seeding, parallel infra/Flutter/image execution, and fast staging tar compression).

## 1. What runs when

| Trigger | Base diff ref | Affected segments | Merge-blocking check |
| --- | --- | --- | --- |
| `pull_request` (`main`, ready-for-review; types `opened`, `synchronize`, `reopened`, `ready_for_review`) | `origin/<base_ref>` | Output of `scripts/ci/affected.sh --base origin/<base_ref> --committed-only --json` (executed on Google Cloud Build when `GCP_SA` is available and `vars.HUGO_CI_BACKEND != 'github'`, else `_segment.yml` fallback) | `fast-required` |
| `pull_request` (`main`, draft) | — | `plan`, `cloud-build`, and `segment` are skipped (0 Cloud Build jobs, 0 segment VMs); `fast-required` runs on `ubuntu-slim` (~2 s) and exits 1 (`failure`, not `skipped`) in an isolated `-draft` concurrency group until `ready_for_review` | `fast-required` (fails closed until ready) |
| `merge_group` (`checks_requested`) | `github.event.merge_group.base_sha` | Output of `scripts/ci/affected.sh --base <base_sha> --committed-only --json` | `fast-required` |
| `push` (`main`) | `github.event.before` (fallback `HEAD~1`) | Gated behind `vars.HUGO_MAIN_CI_ENABLED == 'true'` (0 runners by default) | `fast-required` (when enabled) |
| `workflow_dispatch` | `origin/main` | Affected segments, or all 10 when `all=true` (optional `ci_backend`: `auto` / `cloudbuild` / `github`) | `fast-required` |

### Job graph

1. **`plan`** (`Plan, version, and spec`): Single lightweight setup job on `ubuntu-slim` (gated behind `github.event_name != 'push' || vars.HUGO_MAIN_CI_ENABLED == 'true'`, and skipped entirely on draft PRs):
   - Computes the 5-part version **once per run** (`make --no-print-directory buildinfo-env`, VERSIONING.md V8.10) and exports `version`, `base_version`, `build_number`, `commit_hash`, and `build_date`.
   - Resolves `ci_backend` first: defaults to `cloudbuild` on non-fork runs unless `vars.HUGO_CI_BACKEND == 'github'` (or `workflow_dispatch` `inputs.ci_backend == 'github'`); falls back to `github` (`_segment.yml`) on fork PRs or when explicitly toggled. `jobs.plan` contains zero `secrets.*` references so multi-line JSON `secrets.GCP_SA` never populates `plan`'s secret masker (`{`/`}`) and cannot drop `outputs.matrix`; `jobs.cloud-build` fails fast with setup instructions if `secrets.GCP_SA` is missing.
   - Runs `scripts/ci/affected.sh` against `scripts/ci/segments.yaml` and plans runner lanes via `scripts/ci/plan.py`:
     - **Cloud Build mode (`ci_backend == 'cloudbuild'`, `CR-025`):** invokes `scripts/ci/plan.py --max-lanes 16 --allow-infra-shards --exclude-spec` to unpack every affected non-`spec` segment into its own concurrent lane (zero multi-segment sequential packing) and shard heavy segments (`go-cloud`, `go-bot`, `web`, `infra`, `go-core`) 2-way or 4-way up to 16 concurrent lanes on `E2_HIGHCPU_32`:
       - **0 lanes**: docs/spec-only PRs (`spec` runs inline in `plan`; `fast-required` passes in 2 `ubuntu-slim` jobs total, 0 Cloud Build jobs).
       - **1 lane**: single non-shardable lightweight segment (`extension`, `flutter`, `openapi`, `go-box`).
       - **4 parallel shards**: single shardable heavy segment (`go-cloud`, `go-bot`, `go-core`, `web`, or `infra`).
       - **Up to 16 concurrent lanes**: multi-segment / all-10-segments PRs (every segment unpacked concurrently with heavy segments sharded 2–4 ways across all 32 vCPUs).
     - **GitHub Actions fallback mode (`ci_backend == 'github'`):** invokes `scripts/ci/plan.py --max-lanes 4 --exclude-spec` (preserving adaptive `0 / 1–2 / 4` scaling across at most 4 toolchain-coherent runner VMs: `go`, `clients`, `openapi`, `infra`; `slow-full.yml` may opt into 2-way infra sharding via `--allow-infra-shards`; CR-001).
   - Detects `HUGO_SKIP_CI=1` skip signals (workflow env/input, commit message trailer `HUGO_SKIP_CI=1` / `Local-CI: skipped` / `[skip-local-ci]`, PR body line, or `skip-local-ci` / `hugo-skip-ci` PR label) and emits the `::notice`, step summary, and idempotent `<!-- hugo-skip-ci-notice -->` PR comment inline without spawning an extra VM.
   - Computes changed Go package directories once via `scripts/ci/go-race-split.py --print-changed-dirs`, treating package-local non-`.go` assets and `testdata/` files as enclosing-package changes and failing safe to full Go execution (`["*"]` / full shard fallback) when `Makefile`, `make/**`, `scripts/ci/**`, `go.mod`, `go.sum`, `pkg/ports/**`, `api/gen/**`, `examples/**`, `plugins/**`, deleted `.go` files, or any unresolved/`go list` failure occurs.
   - Runs the lightweight `spec` segment inline (`scripts/ci/spec-segment.sh lint/unit/contract`) so docs-only PRs spawn 0 Cloud Build jobs and 0 downstream lanes, and code PRs fail fast on spec-sync issues without burning compute.
2. **`cloud-build`** (`Cloud Build segments (hugo-517401)`, primary path when `ci_backend == 'cloudbuild'`): Single trigger/waiter job on `ubuntu-latest` (`timeout-minutes: 65`, **0 `_segment.yml` matrix VMs**; uses `ubuntu-latest` rather than `ubuntu-slim` because GitHub hard-caps `ubuntu-slim` jobs at 15 minutes regardless of `timeout-minutes`, whereas Cloud Build runs up to 60 m / `timeout: 3600s` on all-segment cohorts):
   - Checks out with `persist-credentials: false` and authenticates to GCP project `hugo-517401` (overrideable via `vars.HUGO_CLOUDBUILD_PROJECT`, region `vars.HUGO_CLOUDBUILD_REGION` default `us-central1`) using `secrets.GCP_SA` (`google-github-actions/auth@v2` + `google-github-actions/setup-gcloud@v2`).
   - Invokes `scripts/ci/cloudbuild-run.sh`:
     - **Turnkey bootstrap:** idempotently enables `cloudbuild.googleapis.com`, `storage.googleapis.com`, `cloudresourcemanager.googleapis.com`, `iam.googleapis.com`, and `logging.googleapis.com` if missing, creates uniform-access GCS bucket `gs://<project>-hugo-ci-cache` (with 14-day staging/logs/artifacts and 30-day cache lifecycle rules) if Terraform (`deploy/terraform/modules/cloudbuild/`) has not been applied yet (pre-bootstrapped buckets/SAs are automatically imported by `scripts/cloud/adopt-cloudbuild.sh` during `make tf-plan`/`tf-apply` and `make cloud-up`, honoring `TF_VAR_*` and auto-loaded `.tfvars`/`.tfvars.json` toggles), preflights `projects:testIamPermissions` for `serviceusage.services.use` and `cloudbuild.builds.create` (performing zero project or bucket IAM writes on steady-state parallel runs, and granting `roles/serviceusage.serviceUsageConsumer` + `roles/cloudbuild.builds.editor` with `--condition=None` only when missing), creates dedicated `hugo-ci-cloudbuild@<project>` with `roles/logging.logWriter` + bucket `roles/storage.objectAdmin`/`roles/storage.legacyBucketReader` when absent, and resolves the dedicated worker SA or active non-compute `GCP_SA` only after verifying `iam.serviceAccounts.actAs` (falling back cleanly to the project's default Cloud Build SA otherwise).
     - **Credential-free source & plan upload:** stages a clean copy of the repo excluding `gha-creds-*.json`, `*creds*.json`, `.env`, and heavy untracked caches (`node_modules/`, `.local/`, `dist/`, `.dart_tool/`, `.terraform/`), scrubs all credential headers (`http.*.extraheader`, `credential.*`, URL userinfo) from the staged `.git/config` without mutating the runner's `.git/config`, compresses the tarball with fast `pigz -1` / `gzip -1` (`CR-025`), uploads source + `plan.json` (including `PR_BODY` for OpenAPI breaking checks) to `gs://<bucket>/staging/`, and deletes staged objects on `EXIT`.
     - **Async submit & cancellation:** submits `scripts/ci/cloudbuild-ci.yaml` (`E2_HIGHCPU_32`, `200 GB` SSD, `3600s` / 60 m timeout, `GCS_ONLY` logging) via `gcloud builds submit --async` (if first-run submit hits `PERMISSION_DENIED`, idempotently attempts `projects add-iam-policy-binding --condition=None` for `roles/serviceusage.serviceUsageConsumer`, `roles/cloudbuild.builds.editor`, and `roles/logging.logWriter` and retries after propagation backoff, or prints the exact project-owner `gcloud` command), writes the Cloud Build ID to `$CLOUDBUILD_STATE_FILE`, traps `INT`/`TERM` and adds an `if: cancelled()` step calling `scripts/ci/cloudbuild-run.sh --cancel-from-state` so superseded PR pushes cleanly cancel in-flight Cloud Builds without waste.
     - **Parallel worker execution (`scripts/ci/cloudbuild-worker.sh`, `CR-025`):** atomically restores only the toolchains and warm GCS-backed caches needed by the planned lanes (Go 1.26.12 + `GOMODCACHE`/`GOCACHE`, Node 22 + pnpm 10 store, OpenAPI CLI, Terraform/TFLint/Helm/kubeconform, Flutter stable + `PUB_CACHE`), executes up to `CLOUDBUILD_MAX_PARALLEL=16` concurrent lanes (`CLOUDBUILD_UNPACK_LANES=1` automatically unpacks any packed multi-segment lane into concurrent lanes, while `infra` workspace clones run concurrently alongside worktree creation), defaults to dynamic unpinned CFS sharing across all 32 vCPUs (`CLOUDBUILD_PIN_CORES=0` / `CLOUDBUILD_TASKSET=0` default, keeping `clients` and `1` disjoint `partition_cores` opt-in modes intact) with automatic `nice -n 5` on heavy non-Flutter lanes when Flutter runs concurrently, uses raised unpinned `go test -race` defaults (`GOMAXPROCS=12 -p 8 -parallel 4 -timeout 15m` clamped to available CPUs), deduplicates redundant `go test` runs between `unit` and `contract` phases (`HUGO_GO_UNIT_ALREADY_RAN=1` + `HUGO_GO_UNIT_DIRS`), runs non-Docker `tests/infra/*_test.sh` in parallel (`INFRA_TEST_JOBS`), passes `--concurrency` to `flutter test`/`dart test` (keeping `packages/hugo_chat` benchmark isolated), tunes Vitest `--maxWorkers`, overlaps `tests/contract` with isolated-worktree `make openapi-sync`, restores `go-build` in base-SHA → lock-hash → latest priority order, enforces non-clobber PR cache isolation (green same-repo `pull_request` runs seed absent immutable base-SHA and lock-hash caches via `--no-clobber` and never overwrite existing caches or touch mutable `*-latest`), sanitizes ANSI and illegal XML 1.0 numeric character references in JUnit XML, and always uploads per-segment JUnit XML, lane logs, and `summary.md` to GCS on exit.
     - **Artifacts & verdict:** downloads `summary.md` and `junit/*.xml` back into GitHub Actions (appended to `$GITHUB_STEP_SUMMARY` and uploaded as `junit-cloudbuild-<version>`) and exits `0` strictly on Cloud Build `SUCCESS`.
3. **`segment`** (reusable workflow `.github/workflows/_segment.yml`, automatic fallback ONLY when `ci_backend == 'github'`): Matrix job running `<= 4` planned lanes (`{lane, lane_slug, segments_json, segments_csv, kinds_csv, timeout_minutes}`) when `vars.HUGO_CI_BACKEND == 'github'` or on fork PRs without `GCP_SA`:
   - Uses shallow `fetch-depth: 1` checkouts for Go, client, and infra lanes (full `fetch-depth: 0` only when `contract`/`openapi` or `spec` needs base-ref diffs).
   - Restores strictly the toolchains needed by the lane's assigned segments (Go-only lanes install Go only—never Flutter, Node, pnpm, or OpenAPI CLI; `setup-go` disables PR cache writes and `actions/cache/restore` reuses the `refs/heads/main` Go cache via shared prefix `${{ runner.os }}-${{ runner.arch }}-go-warm-1.26.12-${{ hashFiles('go.sum') }}-`; `setup-node` enables `cache: pnpm` strictly on `node` lanes with a store-directory guard; Flutter installs only for `flutter` or `contract`; OpenAPI CLI only for `contract`; Terraform/TFLint/Helm/kubeconform only for `infra`).
   - Runs each assigned segment sequentially inside its own `::group::[<segment>]` log block and isolated subshell (preventing `CI_BASE`/`BASE_REF` leakage across segments), scoping both `go vet` and `go test` on `pull_request` to changed packages plus transitive reverse-dependents via `scripts/ci/go-race-split.py` (with full execution preserved on `merge_group`, `workflow_dispatch`, and `slow-full`, and fail-safe fallback to full shard execution whenever package resolution is empty or fails), sharing warm `GOCACHE` across segments in the lane, balancing Go `lint` work across shards when 2 Go shards run, and writing a per-segment summary table to `$GITHUB_STEP_SUMMARY`.
   - Uploads JUnit XML artifacts (`test-results/*.xml`) as `junit-<lane_slug>` on every run (`if: always()`), merging `lint`, shared-package (`packages/tokens`, `packages/api-client-ts`), and `contract` phase results alongside `unit` results so no phase failure is ever dropped.
4. **`fast-required`**: The **only required status check** (referenced in `.github/merge-queue.yml`). Runs on `ubuntu-slim` (`needs: [plan, cloud-build, segment]`) with `if: always() && (github.event_name != 'push' || vars.HUGO_MAIN_CI_ENABLED == 'true')`: on Draft PRs it fails closed (`exit 1`, `conclusion: failure`—never `skipped`, which GitHub branch protection evaluates as passing) with a notice that segment VMs are deferred until `ready_for_review` or Integration Train, and on ready PRs it passes only when `plan` and the selected backend (`cloud-build` or `segment`, or both skipped when zero non-`spec` segments were affected) succeeded.

## 2. The 10-minute budget

- `plan` and `fast-required`: `timeout-minutes: 5` on `ubuntu-slim` (typically ~10–15 s including version + spec on ready PRs; draft PRs skip `plan`).
- `cloud-build`: `timeout-minutes: 65` on `ubuntu-latest` (avoids `ubuntu-slim`'s hard 15-minute platform execution cap) driving Cloud Build `E2_HIGHCPU_32` (`timeout: 3600s` / 60 m headroom; warm repeat runs finish in **~2–4 minutes** with 0 `_segment.yml` matrix VMs spawned).
- Fallback `_segment.yml` lanes (only when `ci_backend == 'github'`): `timeout-minutes: 9` for single fast segments, `timeout-minutes: 15` headroom for multi-segment lanes and `openapi`, `timeout-minutes: 20` for unsharded `infra`.
- **Draft PRs spend 0 Cloud Build jobs and 0 segment-runner minutes:** `plan`, `cloud-build`, and `segment` are skipped while `fast-required` runs on `ubuntu-slim` (~2 s) and exits 1 in a separate `-draft` concurrency group (so out-of-order draft `synchronize` events never cancel a `ready_for_review` run); workers rely on local `make ci-local`, Bugbot, and the pre-push gate until marking the PR ready (`ready_for_review`).
- **No client binary builds on the fast path:** Flutter desktop/mobile binary builds are never run in `fast.yml`. They live in `slow-clients.yml` (`INF-CI-SLOW`) and run only on label `build:clients`, on `workflow_dispatch`, or in the scheduled `slow-full.yml` run.
- **No full Docker Compose stack on the fast path:** `infra` runs non-Docker unit tests (`HUGO_CI_DOCKER_TESTS=0` default); live compose stack suites run in `slow-full.yml`.
- **Sharding (`scripts/ci/shard.sh`):** Uses stable SHA-256 hashing (`int.from_bytes(sha256(item)[:8], "big") % M + 1`) so adding or removing a package or test file does not reshuffle unrelated shards and preserves per-shard build/test caches. Empty shards emit a valid 0-test JUnit XML report and exit `0` immediately.
- **Go cache warming:** `.github/workflows/cache-warm.yml` is gated behind `vars.HUGO_CI_BACKEND == 'github' || github.event_name == 'workflow_dispatch'` so it incurs zero GitHub Actions `ubuntu-latest` minutes while CI runs on Google Cloud Build (`gs://hugo-517401-hugo-ci-cache`). When GitHub fallback is active, it writes the shared `main` Go module/build cache on `push` to `main`, weekly schedule, and `workflow_dispatch` by running `go mod download`, `go build ./...`, and `go test -run '^$' ./...`, saving only on `if: success()` with a per-run `${{ github.sha }}-${{ github.run_id }}` key so every warm run writes a fresh entry without colliding on an immutable key; PR fallback lanes restore from that cache prefix and never write duplicate `refs/pull/*/merge` caches.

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
3. If the new segment introduces a new `kind` requiring extra toolchains or caches, add a conditional setup block to `.github/workflows/_segment.yml`. Existing kinds (`go` → adaptive 2-way PR sharding when selected, `web` → adaptive 2-way PR sharding when selected, `infra` → single-shard PR fast path with optional 2-way slow-full sharding, all others → 1 shard) are picked up automatically by `fast.yml`'s `plan` job with no workflow edits required.
4. Update `docs/spec/CICD.md` and `docs/ci/FAST-PATH.md` in the same PR.
5. Verify locally before pushing:
   ```bash
   act -W .github/workflows/fast.yml -n
   bash tests/infra/shard_test.sh
   bash tests/infra/affected_test.sh
   make ci-local
   ```

## 5. Local push gate and rebases

- `make hooks` unconditionally configures `core.hooksPath=.githooks` inside git worktrees (`.githooks/pre-push` cleanly no-ops on GitHub runners when `CI=true` + `GITHUB_ACTIONS=true`, or when `HUGO_SKIP_PREPUSH_GATE=1`).
- `.githooks/pre-push` runs `scripts/ci/prepush-gate.sh`, which fetches live `origin/main`, rejects conflicts immediately using `git merge-tree --write-tree origin/main HEAD`, and requires a fresh `.git/.hugo-ci-local-ok` stamp (written only when `SEGMENTS` is not overridden, `CI_BASE` is `origin/main`, and tracked files are clean, including legitimate 0-segment noop runs) matching `HEAD`, `HEAD^{tree}`, and the merged tree.
- Rebases happen only when the merge-tree check reports a real conflict or GitHub marks the PR `CONFLICTING`; if `origin/main` advanced without overlapping this branch's non-`spec` segments, the hook reuses the prior stamp and avoids an unnecessary local rerun.
