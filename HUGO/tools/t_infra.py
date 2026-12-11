from common import T, BASE

# ---------------------------------------------------------------- INF: repo, version, build, CI
T("INF-REPO", "Monorepo skeleton: Go module, workspaces, Makefile spine", "INF", 6,
  "Every other ticket needs a place to put code and one command surface; without the skeleton each agent invents its own layout and the first merges conflict.",
  "make/core/", [
   "make/core/core.mk :: targets `help`, `fmt`, `lint`, `test`, `gen`; the root `Makefile` only does `include make/*/*.mk` so later tickets add their own `make/<area>/*.mk` without editing a shared file",
   "go.mod :: module path from MONOREPO.md, `go 1.26.12` and a matching `toolchain` directive; `go.work` is not used",
   "pnpm-workspace.yaml :: workspaces `apps/web`, `apps/extension`, `packages/*`, with `turbo.json` pipelines build, test, lint",
   "cmd/README.md :: one line per binary (hugod, hugo-cloud, hugo-boxd, hugo, hugo-fakes, hugo-healthshim) and the rule that each `cmd/<bin>/wire.go` is append-only",
   ".github/CODEOWNERS :: owners per top-level folder and `HUGO/**` marked read-only"],
  ["Given a clean clone, when `make help` runs, then it lists the core targets and exits 0.",
   "!Given Go older than 1.26.12 on PATH, when `make lint` runs, then it fails in under 5 s with the message `need go 1.26.12` and the install command."],
  [], test="make lint && go build ./...", basis="scaffold only, no logic")

T("INF-VERSION", "VERSION file and the buildinfo script pair", "INF", 6,
  "The 5-part version is computed in exactly one place; if the bash and Node scripts disagree by one byte, images and the web bundle report different builds and fleet parity is false forever.",
  "scripts/buildinfo/", [
   "scripts/buildinfo.sh :: copied from VERSIONING.md V8.1 with module path filled; modes --version --ldflags --env --json --python",
   "tooling/buildinfo.mjs :: Node twin from V8.2, byte-identical output",
   "VERSION :: one line `0.1.0`",
   "make/version/version.mk :: `make version` and `make buildinfo-env`",
   "tests/infra/buildinfo_test.sh :: byte-identity in every mode and the full precedence chain (BUILD_NUMBER, GITHUB_RUN_NUMBER, git count, RELEASE_SHA, COMMIT_HASH, GITHUB_SHA, no git, upper-case SHA, unknown commit gives `dev`)"],
  ["Given BUILD_NUMBER=184 and COMMIT_HASH=9d6463c87ba2689428e5228e939e458c44136826, when both scripts run with --version, then both print `0.1.0.184.9d6463c87`.",
   "~Given no git directory and no env, when `scripts/buildinfo.sh --version` runs, then it prints `0.1.0.0.dev`."],
  ["INF-REPO"], test="bash tests/infra/buildinfo_test.sh", basis="reference code exists in VERSIONING.md")

T("INF-BUILDINFO-GO", "Go buildinfo package and the /healthz handler", "INF", 5,
  "Every process must report its stamped version on an unauthenticated /healthz; without a shared package each service writes its own and the fleet prober cannot decode them.",
  "internal/buildinfo/", [
   "internal/buildinfo/buildinfo.go :: linker vars and functions from VERSIONING.md V8.3 with headers `X-Hugo-Version` and `X-Hugo-Commit`",
   "internal/buildinfo/healthz.go :: `Handler(service string) http.Handler` serving GET and HEAD with `Cache-Control: no-store`, 405 problem+json for other methods, headers always set",
   "internal/buildinfo/buildinfo_test.go :: 5-part passthrough, 3-part and dev composition, unstamped gives `0.0.0.0.dev`, handler status and headers"],
  ["Given a binary built with `scripts/buildinfo.sh --ldflags`, when GET /healthz is called, then the body has every HealthMap key and `version` equals `make version`.",
   "!Given POST /healthz, when called, then the status is 405 with `code: METHOD_NOT_ALLOWED` and both version headers present."],
  ["INF-VERSION"], basis="reference code exists")

T("INF-MAKE-BUILD", "make build stamps every binary and writes dist/build.json", "INF", 6,
  "Versioning happens on make build: if a developer can produce an unstamped binary, test evidence and deploys cannot be tied to a commit.",
  "make/build/", [
   "make/build/build.mk :: `make build` compiles all six binaries into `dist/<os>_<arch>/` with `-trimpath -ldflags \"-s -w $(BUILDINFO)\"`; `make build BIN=hugod` builds one",
   "scripts/build/manifest.sh :: writes `dist/build.json` {version, build, commit, buildDate, binaries:[{name, os, arch, sha256}]}",
   "tests/infra/build_test.sh :: builds, runs each binary with `--version`, compares with `make version`"],
  ["Given a clean tree, when `make build` runs, then every binary's `--version` output equals `make version` and `dist/build.json` lists six binaries with sha256.",
   "!Given the VERSION file is missing, when `make build` runs, then it stops before compiling with `VERSION file not found`."],
  ["INF-BUILDINFO-GO"], test="bash tests/infra/build_test.sh", basis="Makefile wiring")

T("INF-CI-LOCAL", "Local CI: make ci-local runs the affected segments first", "INF", 10,
  "CI stays fast only if most failures are caught before a push; without a local gate that mirrors the cloud checks, agents burn cloud minutes and queue time on lint errors.",
  "scripts/ci/", [
   "scripts/ci/segments.yaml :: segments go-core, go-cloud, go-bot, go-box, web, extension, flutter, openapi, infra, spec, each with path globs and its lint, unit and contract commands",
   "scripts/ci/affected.sh :: prints the segments touched by `git diff --name-only origin/main...` (all segments when `segments.yaml`, `go.mod` or `make/` change)",
   "make/ci/ci.mk :: `make ci-local` runs affected segments in parallel with a 10-minute budget, `make ci-local ALL=1` runs everything, `make ci-fast` is lint plus unit only",
   "lefthook.yml :: pre-push hook calling `make ci-local`; skip only with `HUGO_SKIP_CI=1` which the cloud fast path then reports",
   "tests/infra/affected_test.sh :: fixtures of changed-file lists and the expected segment sets"],
  ["Given a change only under `apps/web/`, when `scripts/ci/affected.sh` runs, then it prints `web` and `spec` and nothing else.",
   "~Given a change to `go.mod`, when it runs, then every Go segment is printed.",
   "!Given a failing unit test in one segment, when `make ci-local` runs, then it exits non-zero and names the segment and the command to rerun."],
  ["INF-REPO"], test="bash tests/infra/affected_test.sh", basis="path filter plus runner")

T("INF-CI-CLOUD", "Cloud CI fast path: segmented, sharded required checks", "INF", 12,
  "Many agents merge at once; a monolithic pipeline would queue them for an hour. Required checks must be the affected segments only, sharded, and finish in under ten minutes.",
  ".github/workflows/fast.yml", [
   ".github/workflows/fast.yml :: `version` job first (VERSIONING V8.10); a `plan` job runs `scripts/ci/affected.sh`; a matrix job per affected segment; Go tests split in 8 shards by package hash, web tests in 4; one final `fast-required` job is the only required check",
   ".github/workflows/_segment.yml :: reusable workflow: cache restore, run the segment's lint, unit and contract commands from `segments.yaml`, upload junit",
   "scripts/ci/shard.sh :: deterministic `go list ./... | shard N/M` and the same for vitest files",
   ".github/merge-queue.yml :: merge queue with batch size 10 so green PRs merge without rebasing one by one",
   "docs/ci/FAST-PATH.md :: what runs when, the 10-minute budget, how to add a segment"],
  ["Given a PR touching only `internal/mcp/`, when fast.yml runs, then only the go-bot and spec segment jobs run and `fast-required` is green in under 10 minutes on the reference runner.",
   "!Given a PR that changes code but not `docs/spec/**` and has no Spec-Impact trailer, when fast.yml runs, then the spec segment fails with the path-to-doc map hint.",
   "~Given a PR pushed with `HUGO_SKIP_CI=1`, when fast.yml runs, then it posts a notice that local CI was skipped."],
  ["INF-CI-LOCAL", "INF-VERSION"], test="act -W .github/workflows/fast.yml -n && bash tests/infra/shard_test.sh", basis="workflow matrix and sharding", vendors=["GitHub Actions"])

T("INF-CI-SLOW", "Slow path: scheduled and on-demand full suites, never on merge", "INF", 8,
  "End-to-end, install-from-scratch and client builds are too slow for every PR; if they ride the merge path, deploys and merges stall, and if they never run, regressions hide.",
  ".github/workflows/slow-full.yml", [
   ".github/workflows/slow-full.yml :: every 3 hours on main and on `workflow_dispatch`: `make up && make seed && make verify`, all segments, client builds",
   ".github/workflows/slow-install.yml :: nightly: install from scratch locally in the runner and `make cloud-up ENV=ci && make verify ENV=ci && make cloud-down ENV=ci`",
   ".github/workflows/slow-clients.yml :: Flutter desktop and mobile builds only on label `build:clients`, on dispatch, or in full.yml",
   "scripts/ci/report.sh :: opens or updates one issue `slow-path red` with the failing job and the first failing test"],
  ["Given a merge to main, when workflows trigger, then no slow workflow starts and no deploy starts.",
   "!Given full.yml fails, when it finishes, then exactly one open issue `slow-path red` exists with the failing version from `make version`."],
  ["INF-CI-CLOUD"], test="act -W .github/workflows/slow-full.yml -n", basis="three workflows reusing segments", vendors=["GitHub Actions"])

T("INF-IMAGES", "Images on demand: build once, push by digest, release.json", "INF", 12,
  "Deploys are by build id or hash and never rebuild; that only works if every image of one commit is built once, pushed by digest and indexed where the deploy command can find it.",
  "scripts/release/", [
   "deploy/docker/go.Dockerfile :: the VERSIONING V8.9 pattern parameterised by `BIN`, with the version assert and OCI labels",
   "scripts/release/images.sh :: builds multi-arch images for hugo-cloud, hugod, hugo-boxd, hugo-fakes, hugo-healthshim, web; pushes by digest to Artifact Registry; cosign signs; writes `release.json` {version, build, commit, images:{name: digest}}",
   "scripts/release/index.sh :: uploads `release.json` to `gs://<bucket>/releases/<version>/` and writes pointer objects `by-build/<build>` and `by-hash/<shortHash>`",
   "make/release/images.mk :: `make images` (local daemon) and `make images PUSH=1`",
   ".github/workflows/images.yml :: runs after merge to main asynchronously and on dispatch; it is not a required check and never deploys",
   "tests/infra/release_json_test.sh :: schema and the regex `^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9a-f]{9}$`"],
  ["Given commit C on main, when images.yml finishes, then `gs://…/releases/by-hash/<short C>` resolves to a release.json whose every image digest exists and is signed.",
   "!Given build args whose VERSION differs from the script output, when an image builds, then the build fails at the assert line.",
   "~Given the same commit built twice, when index.sh runs again, then it refuses to overwrite and prints the existing version."],
  ["INF-MAKE-BUILD", "INF-TF-FOUNDATION"], test="bash tests/infra/release_json_test.sh", basis="five images, signing, index", vendors=["Artifact Registry", "cosign"])

T("INF-HEALTHSHIM", "hugo-healthshim sidecar for third-party images", "INF", 6,
  "Bifrost and the OTel collector are not our code; without the shim their fleet rows have no version and allVersionMatch can never be true.",
  "cmd/hugo-healthshim/", [
   "cmd/hugo-healthshim/main.go :: serves `/healthz` from buildinfo, probes `UPSTREAM_HEALTH_URL` with a 2 s timeout (any 2xx is up), returns 200 ok or 503 down with build info either way, reverse-proxies everything else to `UPSTREAM_URL`",
   "cmd/hugo-healthshim/main_test.go :: upstream up, down, slow, and proxy passthrough"],
  ["Given the upstream answers 200, when GET /healthz is called on the shim, then the status is 200 with `status: ok` and the shim's 5-part version.",
   "!Given the upstream times out after 2 s, when GET /healthz is called, then the status is 503 with `status: down` and the version headers still set."],
  ["INF-BUILDINFO-GO"], process="hugo-healthshim", verify=f"`curl -si {BASE}/_shim/bifrost/healthz` on the local stack returns 200 and an `X-Hugo-Version` header equal to `make version`.", basis="small reverse proxy")

# ---------------------------------------------------------------- INF: local stack
T("INF-COMPOSE-CORE", "Local stack core: Postgres, Redis, object store, mail, ingress", "INF", 10,
  "Most agent-build failures are missing infrastructure; the local stack must come up from one command with the same routes the cloud has, or Verify steps cannot run.",
  "deploy/compose/core/", [
   "deploy/compose/core/compose.yaml :: postgres 17, redis 7, fake-gcs-server, mailpit, caddy ingress on `hugo.localtest.me` (443 with a local CA) including `deploy/compose/services.d/*.yaml` via `include`",
   "deploy/compose/core/Caddyfile :: routes `/` to web, `/api/` and `/scim/` to hugo-cloud-api, `/api/v1/tunnel` to hugo-cloud-hub, `/health` to web, `/_shim/*` to shims; imports `deploy/compose/routes.d/*.caddy`",
   "make/stack/stack.mk :: `make up` (idempotent, waits for health), `make down`, `make down VOLUMES=1`, `make logs S=<svc>`",
   "scripts/stack/wait.sh :: waits for each container healthcheck with a 120 s budget and prints the first failing service",
   "config/local.env.example :: every key from CONFIG-KEYS.md with local defaults; `make up` generates `config/local.env` with random secrets when absent"],
  ["Given Docker running, when `make up` runs twice, then the second run changes nothing and exits 0 in under 15 s.",
   "!Given port 443 is taken, when `make up` runs, then it fails fast naming the port and the process holding it."],
  ["INF-REPO"], test="bash tests/infra/stack_core_test.sh", verify=f"`curl -sk {BASE}/_ready/ingress` returns 200 through Caddy.", basis="compose plus ingress routes")

T("INF-COMPOSE-OTEL", "Local OTel collector with the file exporter verify reads", "INF", 6,
  "Telemetry is OpenTelemetry only; if the collector is not in the local stack from the start, instruments are never checked and drift into vendor SDKs.",
  "deploy/compose/otel/", [
   "deploy/compose/services.d/otel.yaml :: `hugo-otel-collector` built from the upstream image plus hugo-healthshim; OTLP gRPC 4317 and HTTP 4318 (HTTP also behind the ingress at `/otlp/`)",
   "deploy/compose/otel/collector.yaml :: receivers otlp; processors batch, resource; exporters `file` to `.local/otel/{metrics,traces,logs}.jsonl` and `debug`",
   "make/stack/otel.mk :: `make verify-otel` asserts required instruments from OBSERVABILITY.md appear in the file exporter with `service.version`",
   "scripts/stack/otel_assert.py :: reads the jsonl files and checks instrument names, kinds and resource attributes"],
  ["Given the stack is up and a service emits `hugo.runs`, when `make verify-otel` runs, then it finds the instrument with kind counter and `service.version` equal to `make version`.",
   "!Given an instrument name not defined in OBSERVABILITY.md appears, when `make verify-otel` runs, then it fails naming the instrument."],
  ["INF-COMPOSE-CORE", "INF-HEALTHSHIM"], test="python3 scripts/stack/otel_assert.py --selftest", process="hugo-otel-collector", verify=f"`curl -sk {BASE}/_shim/otel/healthz` returns 200 with the fleet version.", basis="collector config plus assertion script")

T("INF-FAKES-LLM", "hugo-fakes: deterministic OpenAI-compatible LLM double", "INF", 8,
  "No test may call a live model; without a deterministic double every engine, run-loop and inference test is flaky and costs money.",
  "cmd/hugo-fakes/llm/", [
   "cmd/hugo-fakes/main.go :: one binary mounting each fake under `/fake/<name>` from `cmd/hugo-fakes/<name>/`; refuses to start when `HUGO_ENV=prod`",
   "cmd/hugo-fakes/llm/llm.go :: `/fake/llm/v1/chat/completions` and `/v1/models`: replies scripted by `fixtures/data/llm/*.yaml` keyed by the last user message hash; supports streaming, tool calls and a usage block",
   "fixtures/data/llm/default.yaml :: scripts for chat, one tool call, a three-step browser task and an approval-triggering send",
   "cmd/hugo-fakes/llm/llm_test.go :: scripted reply, stream framing, unknown prompt gives a fixed fallback"],
  ["Given the fixture `one-tool-call`, when a chat completion is requested, then the reply contains exactly the scripted tool call and usage 12 in, 7 out.",
   "!Given HUGO_ENV=prod, when hugo-fakes starts, then it exits 1 with `fakes are disabled in prod`."],
  ["INF-BUILDINFO-GO", "INF-COMPOSE-CORE"], process="hugo-fakes", verify=f"`curl -sk {BASE}/fake/llm/v1/models` lists `fake-fast` and `fake-smart`.", basis="fixture-driven HTTP double")

T("INF-FAKES-IDP", "hugo-fakes: fake OIDC IdP with recorded tokens", "INF", 8,
  "Every persona signs in through SSO in verification; without a local IdP that issues known tokens, login cannot be tested without a real vendor.",
  "cmd/hugo-fakes/idp/", [
   "cmd/hugo-fakes/idp/idp.go :: discovery, authorize (auto-approves the user named by `login_hint`), token (PKCE S256 checked), JWKS; users and groups from `fixtures/data/idp/users.yaml`",
   "fixtures/data/idp/users.yaml :: one subject per seeded persona with groups `hugo-owners`, `hugo-admins`, `hugo-members`, `hugo-viewers`, `hugo-approvers`",
   "fixtures/data/idp/tokens/ :: recorded id_tokens: good, expired, wrong issuer, wrong audience, bad signature, unverified email, unknown user, multi-account, no groups",
   "cmd/hugo-fakes/idp/idp_test.go :: full code flow and each bad token"],
  ["Given login_hint owner@acme.test, when the code flow completes, then the id_token has `email_verified: true` and group `hugo-owners`.",
   "!Given a token request with a wrong PKCE verifier, when called, then the response is 400 `invalid_grant`."],
  ["INF-FAKES-LLM"], verify=f"`curl -sk {BASE}/fake/idp/.well-known/openid-configuration` returns an issuer of `{BASE}/fake/idp`.", basis="small OIDC provider")

T("INF-FAKES-MCP", "hugo-fakes: MCP fixture server and webhook sink", "INF", 6,
  "MCP host, gateway and routine-trigger tickets need a server to talk to and a place to observe outbound calls, or they test against mocks of themselves.",
  "cmd/hugo-fakes/mcp/", [
   "cmd/hugo-fakes/mcp/mcp.go :: streamable-HTTP MCP server at `/fake/mcp` with tools `echo` (read-only), `create_note` (change), `send_note` (send), `big_result` (200 KB), one resource and one prompt; `?auth=bearer` and `?auth=oauth` variants",
   "cmd/hugo-fakes/sink/sink.go :: `/fake/sink/{name}` records requests; `GET /fake/sink/{name}` returns them for assertions",
   "cmd/hugo-fakes/mcp/mcp_test.go :: handshake, tool list with annotations, each tool"],
  ["Given the fake MCP server, when a client lists tools, then four tools are returned and `echo` carries `readOnlyHint: true`.",
   "!Given `?auth=bearer` without a token, when initialize is sent, then the status is 401 with a `WWW-Authenticate` header."],
  ["INF-FAKES-LLM"], verify=f"`curl -sk -X POST {BASE}/fake/sink/t1 -d x && curl -sk {BASE}/fake/sink/t1` shows one recorded request.", basis="SDK server plus recorder")

T("INF-FAKES-PROVIDERS", "hugo-fakes: Fly and E2B API doubles backed by local Docker", "INF", 10,
  "Provider code must be proven without paying for machines; the doubles speak each provider's API shape and start a local container so the full lifecycle is exercised.",
  "cmd/hugo-fakes/providers/", [
   "cmd/hugo-fakes/providers/fly.go :: create, get, start, stop, suspend, delete machine and volume create under `/fake/providers/fly/v1/apps/{app}/…`; each machine is a local container of the computer image",
   "cmd/hugo-fakes/providers/e2b.go :: create, get, pause, resume, kill sandbox under `/fake/providers/e2b/sandboxes`; returns 429 every Nth call when `?ratelimit=N`",
   "cmd/hugo-fakes/providers/providers_test.go :: lifecycle for both and the rate-limit path"],
  ["Given a create-machine call, when it returns, then a local container exists with label `hugo.fake=fly` and env HUGO_BOX_TOKEN set.",
   "!Given `?ratelimit=1`, when a sandbox is created, then the response is 429 with the provider's rate-limit error body."],
  ["INF-FAKES-LLM"], verify="on the local stack `hugo dev fakes fly create --app t` returns a machine id and `docker ps --filter label=hugo.fake=fly` lists it.", basis="two API doubles over the Docker client")

T("INF-COMPOSE-BIFROST", "Local Bifrost wired to the fake LLM, wrapped by the shim", "INF", 6,
  "HUGO Inference goes through Bifrost in every environment; if local runs bypass it, virtual keys, budgets and usage capture are first exercised in production.",
  "deploy/compose/bifrost/", [
   "deploy/compose/services.d/bifrost.yaml :: `hugo-bifrost` = upstream Bifrost image plus hugo-healthshim, admin API on the internal network only",
   "deploy/compose/bifrost/config.json :: one OpenAI-compatible provider pointing at `http://hugo-fakes:8080/fake/llm/v1`, governance on, virtual keys required",
   "scripts/stack/bifrost_bootstrap.sh :: idempotently creates the bootstrap admin key and a `local-dev` virtual key and writes them to `config/local.env`"],
  ["Given the stack is up, when a chat completion is sent to Bifrost with the `local-dev` virtual key, then the fake LLM's scripted reply is returned.",
   "!Given no virtual key header, when the same request is sent, then Bifrost rejects it with 401."],
  ["INF-COMPOSE-CORE", "INF-HEALTHSHIM", "INF-FAKES-LLM"], test="bash tests/infra/bifrost_local_test.sh", process="hugo-bifrost", verify=f"`curl -sk {BASE}/_shim/bifrost/healthz` returns 200.", basis="config and bootstrap script", vendors=["Bifrost"])

T("INF-SECRETS", "Secrets bootstrap by script, local and cloud", "INF", 8,
  "A secret created by a console click is a hand step that breaks turnkey installs; every secret must be generated, stored and resolved by script.",
  "scripts/secrets/", [
   "scripts/secrets/manifest.yaml :: every secret key from CONFIG-KEYS.md with generator (random32, ed25519, rsa-jwk, provided) and consumers",
   "scripts/secrets/bootstrap.sh :: local: writes missing keys to `config/local.env`; cloud: creates missing Secret Manager versions; never prints values; idempotent",
   "internal/secrets/gsm/gsm.go :: implementation of the `ports.Secrets` interface over Secret Manager with a 5-minute cache",
   "internal/secrets/env/env.go :: implementation over environment variables for local"],
  ["Given an empty project, when `scripts/secrets/bootstrap.sh ENV=dev` runs twice, then the second run creates 0 versions.",
   "!Given a `provided` secret is missing, when it runs, then it exits 2 naming the key and the command to set it, and prints no secret value."],
  ["INF-REPO", "CON-PORTS-CORE>pkg/ports/secrets.go"], test="go test ./internal/secrets/... && bash tests/infra/secrets_test.sh", basis="manifest, script, two adapters", vendors=["Secret Manager"])

T("INF-MIGRATE", "Migration runner for Postgres and the bot SQLite store", "INF", 6,
  "Schema changes ship with every release; without one runner that both stores use, the bot and the cloud drift and sync breaks on the first new column.",
  "internal/store/migrate/", [
   "internal/store/migrate/migrate.go :: goose provider over embedded `db/migrations/*.sql` (cloud) and `db/migrations/bot/*.sql` (bot); refuses to start on a schema newer than the binary knows",
   "cmd/hugo-cloud/migrate.go :: `hugo-cloud migrate up|status`; compose and Helm run it as a pre-start job",
   "internal/store/migrate/migrate_test.go :: up from empty, idempotent rerun, newer-schema refusal"],
  ["Given an empty Postgres, when `hugo-cloud migrate up` runs twice, then all migrations apply once and the second run reports 0 pending.",
   "!Given a database at a version higher than the embedded set, when a service starts, then it exits 1 with `schema is newer than this build`."],
  ["INF-COMPOSE-CORE", "INF-BUILDINFO-GO"], verify="`docker compose exec hugo-cloud-api hugo-cloud migrate status` shows every migration applied.", basis="goose wrapper")

T("INF-TOKENS", "Test token minting for local and CI", "INF", 5,
  "Every Verify step calls the API as a named seeded user; without a minting command agents hard-code tokens or skip the call.",
  "cmd/hugo/dev/", [
   "cmd/hugo/dev/token.go :: `hugo dev token --user <email> [--account acme] [--ttl 15m]` signs a session JWT with the local signing key; refuses when `HUGO_ENV` is not local, ci or dev",
   "cmd/hugo/dev/token_test.go :: claims, ttl, refusal in prod"],
  ["Given the seeded stack, when `hugo dev token --user owner@acme.test` runs, then the token is accepted by `GET /api/v1/me` with account acme.",
   "!Given HUGO_ENV=prod, when the command runs, then it exits 1 and prints no token."],
  ["INF-BUILDINFO-GO"], basis="one command")

T("INF-READY", "Readiness contract: scripts/ready.sh writes ready.json", "INF", 8,
  "The infra gate needs machine-readable proof that every route answers from outside; without one contract each later program re-discovers what is up.",
  "scripts/ready/", [
   "scripts/ready.sh :: runs every `scripts/ready.d/*.sh` check for `ENV=local|<cloud env>` and writes `ready.json` with one field per row of INFRA.md's reachability matrix",
   "scripts/ready.d/00-core.sh :: ingress, postgres, redis, object store bucket, mail, migrations applied, secrets resolve, token mint",
   "scripts/ready/schema.json :: JSON schema of ready.json",
   "make/stack/ready.mk :: `make ready`, `make doctor` (ready plus tool versions plus actionable fixes)"],
  ["Given the local stack is up, when `make ready` runs, then `ready.json` has `ok: true` and one passing entry per matrix row.",
   "!Given Redis is stopped, when `make ready` runs, then it exits 1, `ready.json` marks `redis` failed with the probe error, and `make doctor` prints the restart command."],
  ["INF-COMPOSE-CORE", "INF-MIGRATE", "INF-SECRETS", "INF-TOKENS"], test="bash tests/infra/ready_test.sh", basis="check runner plus schema")

# ---------------------------------------------------------------- INF: GCP
T("INF-GCP-BOOTSTRAP", "One gcloud bootstrap: installer service account and state bucket", "INF", 8,
  "The cloud install must start from one command a person runs once; everything after it is Terraform under the installer identity, with no console steps.",
  "install/gcp/", [
   "install/gcp/bootstrap.sh :: creates service account `hugo-installer`, grants the role list in INSTALL.md, creates the versioned state bucket `<project>-hugo-tfstate`, enables the bootstrap APIs, sets up Workload Identity Federation for the GitHub repo, prints the exact next command",
   "install/gcp/roles.txt :: the role list, one per line, used by the script and by `make doctor`",
   "make/cloud/init.mk :: `make cloud-init PROJECT=<id> REGION=<region>` runs the script and writes `deploy/terraform/envs/<env>/backend.hcl`",
   "tests/infra/bootstrap_dryrun_test.sh :: `--dry-run` prints the gcloud commands without calling them"],
  ["Given a project where the caller is Owner, when `install/gcp/bootstrap.sh --project P --region us-central1` runs twice, then the second run reports every resource as existing and exits 0.",
   "!Given the caller lacks `resourcemanager.projects.setIamPolicy`, when it runs, then it stops at the first grant with the missing permission named."],
  ["INF-REPO"], test="bash tests/infra/bootstrap_dryrun_test.sh", basis="one idempotent script", vendors=["gcloud"])

T("INF-TF-FOUNDATION", "Terraform foundation: APIs, network, registry, KMS", "INF", 10,
  "Every other cloud resource hangs off the project services, the VPC and the key ring; creating them by hand once makes the install unrepeatable.",
  "deploy/terraform/modules/foundation/", [
   "deploy/terraform/modules/foundation/main.tf :: enables the service list in INFRA.md (including `aiplatform.googleapis.com`), VPC with private service access, Cloud NAT, Artifact Registry repo `hugo`, KMS key ring with keys `data` and `tokens`",
   "deploy/terraform/envs/dev/main.tf :: root module composing foundation; remote state in the bootstrap bucket; providers pinned",
   "make/cloud/tf.mk :: `make tf-plan ENV=`, `make tf-apply ENV=`, impersonating `hugo-installer`"],
  ["Given the bootstrap ran, when `make tf-apply ENV=dev` runs twice, then the second plan shows no changes.",
   "!Given a required API cannot be enabled, when apply runs, then it fails naming the API and no partial network is left unmanaged."],
  ["INF-GCP-BOOTSTRAP"], test="terraform -chdir=deploy/terraform/envs/dev validate && tflint --recursive", basis="one module", vendors=["Terraform", "GCP"])

T("INF-TF-DATA", "Terraform data plane: Cloud SQL, Redis, buckets, secrets", "INF", 10,
  "The cloud services cannot start without a database, cache and buckets; they must exist before the first deploy and be reachable only on the private network.",
  "deploy/terraform/modules/data/", [
   "deploy/terraform/modules/data/main.tf :: Cloud SQL Postgres 17 (private IP, PITR, CMEK), Memorystore Redis, buckets `blobs`, `releases`, `plugins` with versioning and lifecycle",
   "deploy/terraform/modules/data/secrets.tf :: Secret Manager secret shells for every key in `scripts/secrets/manifest.yaml` and IAM so only the runtime service accounts read them",
   "deploy/terraform/modules/data/outputs.tf :: connection names and bucket names consumed by the Helm values generator"],
  ["Given foundation is applied, when data is applied, then `ready.json` for ENV=dev reports postgres, redis and all three buckets reachable from inside the cluster.",
   "!Given a public IP is requested on the SQL instance, when `terraform validate` runs the policy check, then it fails."],
  ["INF-TF-FOUNDATION", "INF-SECRETS"], test="terraform -chdir=deploy/terraform/envs/dev validate", basis="one module", vendors=["Terraform", "GCP"])

T("INF-TF-GKE", "Terraform GKE Autopilot cluster and workload identities", "INF", 8,
  "The tunnel hub holds long-lived WebSockets, so services run on GKE; the cluster and its identities must come from code so every environment is identical.",
  "deploy/terraform/modules/gke/", [
   "deploy/terraform/modules/gke/main.tf :: Autopilot cluster on the private network, release channel regular, Gateway API enabled, namespaces `hugo` and `hugo-system`",
   "deploy/terraform/modules/gke/identity.tf :: one Google service account per deployment (api, hub, scheduler, worker, bifrost, otel) bound by Workload Identity, least-privilege roles from INFRA.md"],
  ["Given data is applied, when gke is applied, then `kubectl get ns hugo` succeeds through `make kube ENV=dev` with no static keys.",
   "!Given a workload uses the default compute service account, when the policy test runs, then it fails."],
  ["INF-TF-FOUNDATION"], test="terraform -chdir=deploy/terraform/envs/dev validate", basis="one module", vendors=["Terraform", "GKE"])

T("INF-TF-EDGE", "Terraform edge: Gateway, load balancer, DNS, TLS", "INF", 10,
  "A web app with no load-balancer route is the classic silent failure; every route in INFRA.md must answer through the public edge before features start.",
  "deploy/terraform/modules/edge/", [
   "deploy/terraform/modules/edge/main.tf :: global external Gateway with a static IP, Certificate Manager certificate, Cloud DNS records for `app.`, `api.` and `otlp.` under the env zone",
   "deploy/helm/hugo/templates/routes.yaml :: HTTPRoutes for `/` (web), `/api/` and `/scim/` (api), `/api/v1/tunnel` (hub, timeout 24 h, session affinity), `/health` (web), `/otlp/` (collector)",
   "scripts/ready.d/50-edge.sh :: probes each public host and path from outside and checks the expected status and the `X-Hugo-Version` header"],
  ["Given the edge is applied and services deployed, when `make ready ENV=dev` runs, then every row of the reachability matrix for cloud is green.",
   "!Given the certificate is not yet active, when ready runs, then the row fails with `certificate provisioning` and the retry hint instead of a generic TLS error."],
  ["INF-TF-GKE"], test="terraform -chdir=deploy/terraform/envs/dev validate && helm template deploy/helm/hugo >/dev/null", basis="gateway, DNS, routes", vendors=["Terraform", "GCP"])

T("INF-TF-VERTEX", "Enable Vertex AI and every available model for Bifrost", "INF", 10,
  "Bifrost routes HUGO Inference to Vertex; the install must leave every Vertex model the project can use switched on, or inference fails on first chat.",
  "deploy/terraform/modules/vertex/", [
   "deploy/terraform/modules/vertex/main.tf :: grants `roles/aiplatform.user` to the bifrost service account, sets quota project, enables publisher model access org policy where needed",
   "scripts/cloud/vertex_models.sh :: lists publisher models per region, attempts enablement for each (Google models are on by default; partner models are enabled through the Model Garden API where it allows), writes `vertex-models.json` {model, region, status: enabled|needs_terms|unavailable}",
   "deploy/bifrost/config.tmpl.json :: Bifrost provider `vertex` with every `enabled` model from `vertex-models.json`, weights and fallbacks; rendered by `scripts/cloud/bifrost_render.sh`",
   "scripts/ready.d/60-vertex.sh :: sends one 1-token request per enabled model family through Bifrost and records pass or fail"],
  ["Given the installer identity, when `make cloud-up ENV=dev` reaches the vertex step, then `vertex-models.json` lists every publisher model and all Google first-party models are `enabled` and callable through Bifrost.",
   "~Given a partner model whose terms need a one-time acceptance that the API refuses, when the script runs, then the model is recorded `needs_terms` with the exact console URL and the install continues.",
   "!Given Bifrost's service account lacks aiplatform.user, when ready runs, then the vertex row fails naming the missing role."],
  ["INF-TF-GKE", "INF-COMPOSE-BIFROST"], test="bash tests/infra/vertex_models_test.sh", basis="module, enablement script, config render", vendors=["Vertex AI", "Bifrost"], traps="Partner models (for example Anthropic on Vertex) can require a terms acceptance that is not automatable; record it, never block the install.")

T("INF-TF-OTEL", "Cloud OTel collector exporting to Google Cloud", "INF", 6,
  "There is no Datadog; the collector is the only telemetry path and in GCP it must export to Cloud Monitoring, Trace and Logging with identity from Workload Identity.",
  "deploy/helm/hugo/otel/", [
   "deploy/helm/hugo/templates/otel.yaml :: `hugo-otel-collector` deployment (upstream image plus shim), OTLP gRPC and HTTP services",
   "deploy/helm/hugo/otel/collector.cloud.yaml :: receivers otlp; processors batch, resourcedetection, memory_limiter; exporters `googlecloud` (metrics, traces, logs) and `googlemanagedprometheus`",
   "deploy/terraform/modules/observability/main.tf :: IAM for the collector identity, alert policy on `hugo.fleet.version_match` below 1 for 15 minutes outside an upgrade window, one overview dashboard"],
  ["Given a deployed dev environment, when a service emits a span, then it is visible in Cloud Trace with `service.version` set.",
   "!Given the collector is down, when services run, then they keep serving and log one sampled warning per minute rather than failing requests."],
  ["INF-TF-GKE", "INF-COMPOSE-OTEL"], test="helm template deploy/helm/hugo | kubeconform -strict -", process="hugo-otel-collector", verify="`make ready ENV=dev` reports `otel-collector` reachable and the alert policy present.", basis="chart template and one module", vendors=["OpenTelemetry Collector", "Cloud Monitoring"])

T("INF-HELM", "Helm chart for every HUGO deployment", "INF", 10,
  "Deploys move digests; the chart is where a release.json becomes running pods, and it must be the same chart for every environment.",
  "deploy/helm/hugo/core/", [
   "deploy/helm/hugo/Chart.yaml :: chart `hugo`, appVersion set at deploy from release.json",
   "deploy/helm/hugo/templates/core.yaml :: deployments hugo-cloud-api, hugo-cloud-hub, hugo-cloud-scheduler, hugo-cloud-worker, hugo-web, hugo-bifrost; images by digest only; probes on `/healthz` and `/readyz`; migrate pre-upgrade job",
   "deploy/helm/hugo/values.schema.json :: schema refusing tags (digest required) and missing resources",
   "scripts/cloud/values.sh :: renders `values.<env>.yaml` from Terraform outputs and release.json"],
  ["Given a release.json, when `helm template` runs with rendered values, then every container image is referenced by `@sha256:` digest.",
   "!Given a values file with an image tag instead of a digest, when helm lint runs, then it fails on the schema."],
  ["INF-IMAGES"], test="helm lint deploy/helm/hugo && helm template deploy/helm/hugo | kubeconform -strict -", basis="one chart, six deployments", vendors=["Helm"])

T("INF-DEPLOY", "Deploy on demand by build id, hash or version", "INF", 10,
  "Merges must never wait on deploys: a deploy is a separate command that takes any already-built release, so people push work continuously and deploy when they choose.",
  "scripts/deploy/", [
   "scripts/deploy/resolve.sh :: resolves `REL=<build number|short hash|5-part version|latest>` to a release.json from the releases bucket; fails when the images are not built yet with the command to build them",
   "scripts/deploy/deploy.sh :: `helm upgrade --install` with digests, waits for rollout, then `tier-parity` waits until `/api/v1/healthz?all=true` reports the release version on every service, then runs the smoke suite",
   "make/cloud/deploy.mk :: `make deploy ENV= REL=`, `make cloud-up ENV=` (tf-apply, secrets, vertex, deploy latest, seed if dev, ready), `make cloud-down ENV=`, `make rollback ENV=`",
   ".github/workflows/deploy.yml :: `workflow_dispatch` only, inputs env and rel; never triggered by push",
   "tests/infra/resolve_test.sh :: each REL form and the not-built error"],
  ["Given releases for builds 184 and 190, when `make deploy ENV=dev REL=184` runs, then dev reports version `…184.<hash>` on every fleet row and the smoke suite passes.",
   "!Given REL names a commit with no images, when deploy runs, then it exits 2 with `not built: run make images PUSH=1 at <hash>` and changes nothing.",
   "~Given a deploy fails parity after 10 minutes, when it times out, then it rolls back to the previous release and reports both versions."],
  ["INF-HELM", "INF-TF-EDGE", "INF-TF-DATA", "INF-TF-VERTEX", "INF-TF-OTEL"], test="bash tests/infra/resolve_test.sh", verify="`make deploy ENV=dev REL=latest` then `curl -s https://api.<dev zone>/api/v1/healthz?all=true` shows `allUp` and `allVersionMatch` true.", basis="resolver, deploy script, targets")

T("INF-RELEASE", "Releases are groups of tickets: manifests, cut and notes", "INF", 8,
  "A release is a named group of tickets, not a merge; without manifests nobody can say whether R1 is complete or what a deploy contains.",
  "releases/", [
   "releases/R0.yaml :: one manifest per release R0 to R5 listing ticket ids (seeded from the pack's `release:` labels) with title and gate",
   "scripts/release/cut.sh :: `make release-cut R=R1` checks every listed ticket is merged (by PR trailer `Ticket: <ID>`), all gates of that release are green, tags `v<version>`, writes `releases/R1.lock.json` {version, commit, tickets}",
   "scripts/release/notes.sh :: builds release notes from each ticket's `releaseNotes` in the pack JSON",
   "make/release/release.mk :: `make release-status`, `make release-cut R=`, `make release-notes R=`"],
  ["Given all R1 tickets are merged, when `make release-cut R=R1` runs, then tag `v<version>` exists and `releases/R1.lock.json` lists every R1 ticket with its merge commit.",
   "!Given one R1 ticket is unmerged, when cut runs, then it exits 1 listing the missing ticket ids and creates no tag."],
  ["INF-IMAGES"], test="bash tests/infra/release_cut_test.sh", basis="manifests plus two scripts")

T("INF-TELEMETRY-GO", "Go telemetry package: meter, tracer, logger over OTLP", "INF", 8,
  "All telemetry is OpenTelemetry; one setup package is what keeps vendor SDKs out and puts the 5-part version on every signal.",
  "internal/telemetry/", [
   "internal/telemetry/setup.go :: `Setup(ctx, service)` builds meter, tracer and logger providers with OTLP gRPC exporters and resource attributes service.name, service.version (buildinfo.FullVersion), service.instance.id, deployment.environment",
   "internal/telemetry/http.go :: otelhttp middleware for Chi and an instrumented http.Client",
   "internal/telemetry/log.go :: slog handler adding version, commit, trace_id, span_id and bridging to OTel logs; a redactor for the never-log list",
   "internal/telemetry/instruments.go :: typed constructors for the instruments in OBSERVABILITY.md so names cannot be mistyped",
   "internal/telemetry/telemetry_test.go :: in-memory exporters assert attributes and log fields"],
  ["Given Setup ran, when a request is served, then one server span and one log line share a trace_id and both carry `service.version` equal to FullVersion.",
   "!Given the collector endpoint is unreachable, when Setup runs, then the service still starts and exports are dropped with a rate-limited warning."],
  ["INF-BUILDINFO-GO"], metrics=["hugo.http.server.duration:histogram:ms"], basis="SDK setup and helpers")

T("INF-WEB-WORKSPACE", "Web workspace with the Vite version define block", "INF", 8,
  "The first web ticket must wire the version into the bundle; leaving it for later ships a bundle that reports 0.0.0.0.dev and a false reload prompt.",
  "apps/web/build/", [
   "apps/web/vite.config.ts :: the VERSIONING V8.6 `define` block using `tooling/buildinfo.mjs`, with `VITE_HUGO_*` keys",
   "apps/web/src/lib/buildinfo.ts :: `UI_BUILD_INFO`, `formatUptime`, `fetchFleetHealth`, `unreachableFleetReport` from V8.7",
   "apps/web/package.json :: Vite, React 19, TanStack Router/Query/Form, Zustand, Zod, Tailwind v4, vitest, Playwright",
   "deploy/docker/web.Dockerfile :: build with the version args and assert; nginx serving the bundle with a shim for `/healthz`",
   "apps/web/src/lib/buildinfo.test.ts :: injected, env and dev-default resolution; 3-part stamp is composed"],
  ["Given BUILD_NUMBER=184 and a commit, when `pnpm --filter web build` runs, then the bundle contains the 5-part version and `UI_BUILD_INFO.version` equals `make version`.",
   "!Given no injection and no env, when resolveUiBuildInfo runs, then the version is `0.0.0.0.dev`."],
  ["INF-VERSION"], test="pnpm --filter web test", process="hugo-web", verify=f"`curl -sk {BASE}/healthz` (web) returns the fleet version header.", basis="config plus reference code")

T("INF-FLUTTER-WORKSPACE", "Flutter app skeleton stamped with the 5-part version", "INF", 8,
  "The thick client must report the same version string as every service from its first build, or support cannot match a client to a release.",
  "apps/hugo_app/build/", [
   "apps/hugo_app/pubspec.yaml :: Flutter app with riverpod, go_router, dio, drift, rive; targets macos, windows, linux, ios, android",
   "apps/hugo_app/tool/buildinfo.dart :: runs `scripts/buildinfo.sh --json` and emits `--dart-define` flags; `make app-build PLATFORM=` uses it",
   "apps/hugo_app/lib/platform/build_info.dart :: `UiBuildInfo.fromEnvironment()` with the same composition rule as the web",
   "make/app/app.mk :: `make app-build`, `make app-test`, `make app-run`",
   "apps/hugo_app/test/build_info_test.dart :: stamped, 3-part and unstamped cases"],
  ["Given a stamped build, when the app starts, then the footer widget with key `ui-version` shows `v` plus `make version`.",
   "!Given no dart-defines, when UiBuildInfo resolves, then it is `0.0.0.0.dev`."],
  ["INF-VERSION"], test="cd apps/hugo_app && flutter test test/build_info_test.dart", basis="skeleton plus stamping")

# ---------------------------------------------------------------- CON: contracts first
T("CON-PORTS-CORE", "Core ports with in-memory fakes: store, secrets, blob, bus, clock", "CON", 10,
  "Every service ticket depends on these interfaces instead of on Postgres, GCS or Redis; without them the build is a chain, with them it is a fan.",
  "pkg/ports/core/", [
   "pkg/ports/store.go :: `Tx`, `Repo[T]` and per-aggregate repository interfaces named in PORTS.md",
   "pkg/ports/secrets.go :: `Secrets{Get, Put}` with secret refs `keychain:`, `gsm:`, `env:`",
   "pkg/ports/blob.go :: `Blobs{Put, Get, SignedUploadURL, Exists}` content-addressed by sha256",
   "pkg/ports/bus.go :: `Bus{Publish, Subscribe}` and `Clock{Now, After}`",
   "pkg/ports/remote.go :: `Commands{Enqueue}` (cloud to bot command log), `Appliers{Register}` (bot-side command appliers) and `Forwarder{Forward}` (live forward to a bot), so API and feature tickets never wait on the tunnel implementation",
   "pkg/ports/core/fakes/fakes.go :: in-memory fakes for all of the above with a controllable clock",
   "pkg/ports/core/conformance/conformance.go :: suites any implementation must pass, run here against the fakes"],
  ["Given the in-memory fakes, when the conformance suites run, then all pass.",
   "!Given `Blobs.Get` for an unknown sha, when called, then it returns `ports.ErrNotFound` and never a nil reader with nil error."],
  ["INF-REPO"], basis="interfaces, fakes, suites")

T("CON-PORTS-ENGINE", "Engine driver port, fake engine and conformance suite", "CON", 8,
  "The run loop, routines, teach compile and approvals all call a model; they must be testable against a scripted fake long before any real driver exists.",
  "pkg/ports/engine/", [
   "pkg/ports/engine.go :: `Driver`, `TurnRequest`, `Message`, `Delta`, `ToolSpec`, `ModelInfo`, `Kind` exactly as PORTS.md lists them",
   "pkg/ports/policy.go :: `Policy{Decide}` and `Approvals{Await, Answer}` interfaces with an allow-all and a scripted fake, so the run loop never waits on the policy implementation",
   "pkg/ports/engine/fake/fake.go :: scripted driver reading the same YAML as the fake LLM, with injectable errors and delays",
   "pkg/ports/engine/conformance/conformance.go :: streaming order, tool-call shape, cancellation, usage reporting"],
  ["Given script `one-tool-call`, when the fake driver streams, then deltas arrive before the final message and the tool call matches the script.",
   "!Given a cancelled context mid-stream, when Stream returns, then the error is context.Canceled and the channel is closed."],
  ["INF-REPO"], basis="one port")

T("CON-PORTS-COMPUTER", "Computer provider port, box RPC types and fake computer", "CON", 10,
  "Browser, shell, teach and failover tickets all need a computer; the fake lets them run without Docker and fixes the RPC shapes before hugo-boxd is written.",
  "pkg/ports/computer/", [
   "pkg/ports/computer.go :: `Provider`, `Spec`, `Ref`, `Endpoint`, `Capabilities`, `State`",
   "pkg/ports/box.go :: `Box{Exec, Files, Browser, Screen, Input, Health}` client interface and the JSON-RPC request and result structs",
   "pkg/ports/computer/fake/fake.go :: provider and box fakes with a virtual filesystem, scripted exec results and a fake clock for idle timers",
   "pkg/ports/computer/conformance/conformance.go :: create, exec, write, stop, start, file persists, destroy, state gone"],
  ["Given the fake provider, when the conformance suite runs, then every lifecycle step passes.",
   "!Given Exec with a path outside the home directory in Files.Write, when called on the fake, then it returns `ports.ErrPathEscape`."],
  ["INF-REPO"], basis="two interfaces and fakes")

T("CON-PORTS-MCP", "MCP session port and fake MCP session", "CON", 6,
  "Policy, tool budgeting and routines need MCP tools as data; a fake session lets them be built without transports.",
  "pkg/ports/mcp/", [
   "pkg/ports/mcp.go :: `MCPSession{Tools, Call, Resources, ReadResource, Prompts, Close}` and `ToolAnnotations`",
   "pkg/ports/mcp/fake/fake.go :: session with the same four tools as the fixture server"],
  ["Given the fake session, when Tools is called, then four tools with annotations are returned.",
   "!Given Call on an unknown tool, when invoked, then the error is `ports.ErrUnknownTool`."],
  ["INF-REPO"], basis="one small port")

T("CON-PORTS-MISC", "Ports for push, mail, billing, IdP directory and inference upstream", "CON", 8,
  "Outbound vendors must be swappable and silent in tests; each gets a port and a recording fake now so no ticket ever calls a live vendor.",
  "pkg/ports/misc/", [
   "pkg/ports/push.go :: `Push{Send}` for APNs, FCM and web push",
   "pkg/ports/mail.go :: `Mail{Send}` and `InboundMailVerifier{Verify}`",
   "pkg/ports/billing.go :: `Billing{CreateCheckout, VerifyWebhook}`",
   "pkg/ports/inference.go :: `InferenceUpstream{Do, CreateVirtualKey, SetBudget}` (Bifrost is one implementation)",
   "pkg/ports/misc/fakes/fakes.go :: recording fakes for each"],
  ["Given the recording fakes, when Send is called, then the message is retrievable from the fake for assertions.",
   "!Given VerifyWebhook with a bad signature, when called on the fake, then it returns `ports.ErrBadSignature`."],
  ["INF-REPO"], basis="five thin ports")

T("CON-CODEGEN", "Code generation from OpenAPI: Go server, TypeScript and Dart clients", "CON", 10,
  "Nobody hand-writes a request or response type; generated servers and clients are what make the OpenAPI document the single source of truth.",
  "api/gen/", [
   "api/oapi-codegen.yaml :: strict-server and types config for Chi, output `api/gen/server.gen.go`",
   "make/gen/gen.mk :: `make gen` runs oapi-codegen, `openapi-typescript` into `packages/api-client-ts/`, and openapi-generator dart-dio into `packages/hugo_api/`; `make gen-check` fails on a dirty tree",
   "api/gen/planned.go :: a Chi router that mounts the generated interface and answers 501 problem+json `not_implemented` for operations marked `x-status: planned`",
   "packages/api-client-ts/package.json :: typed client package consumed by web and extension",
   "packages/hugo_api/pubspec.yaml :: Dart client package consumed by the Flutter app"],
  ["Given the seeded OpenAPI document, when `make gen` runs, then the Go server interface, the TypeScript client and the Dart client compile.",
   "!Given a hand edit inside a generated file, when `make gen-check` runs, then it fails naming the file."],
  ["INF-REPO"], test="make gen-check && go build ./api/gen/...", basis="three generators")

T("CON-HTTPX", "HTTP conventions: problem+json, request id, idempotency, pagination", "CON", 8,
  "Every handler needs the same error body, ids and paging; if each ticket improvises, clients cannot handle errors uniformly and contract tests cannot assert them.",
  "internal/httpx/", [
   "internal/httpx/problem.go :: `Error(w, status, code, err)` writing the shared problem+json with `code`, `detail`, `trace_id`; maps ports errors to 404, 409, 422",
   "internal/httpx/middleware.go :: request id, recover, version headers on every response, body size limit, rate limit returning 429 with Retry-After",
   "internal/httpx/idempotency.go :: Idempotency-Key store over `ports.Repo` with replay of the first response for 24 h",
   "internal/httpx/page.go :: cursor pagination helpers and `Link` header",
   "internal/httpx/httpx_test.go :: each helper"],
  ["Given the same Idempotency-Key and body twice, when a POST is replayed, then the second response equals the first and the handler ran once.",
   "!Given the same key with a different body, when replayed, then the response is 409 `idempotency_key_reuse`."],
  ["CON-PORTS-CORE", "INF-BUILDINFO-GO"], basis="shared middleware")

T("CON-OPENAPI-SYNC", "openapi-sync gate: lint, route diff, codegen, breaking changes", "CON", 12,
  "The OpenAPI document is law only if a machine enforces it; without the gate, undocumented routes and drifting schemas merge within days.",
  "scripts/openapi/", [
   "api/openapi/.redocly.yaml :: ruleset requiring operationId, x-audience, security or `security: []` with `x-public-reason`, `x-authz`, error responses and one example per operation",
   "scripts/openapi/routes_diff.go :: boots each server with fakes, walks the Chi routers and compares with the document in both directions; `x-status: planned` operations must name `x-ticket`",
   "scripts/openapi/breaking.sh :: `oasdiff breaking` against main; a breaking change needs the `API-Breaking:` trailer and a CR or D entry",
   "make/gen/openapi.mk :: `make openapi-sync` runs lint, gen-check, routes diff, breaking check",
   "tests/contract/runner_test.go :: contract test harness validating real responses against the document with kin-openapi"],
  ["Given the seeded document and the planned router, when `make openapi-sync` runs, then it passes with every operation either implemented or planned with a ticket id.",
   "!Given a handler registers a route missing from the document, when it runs, then it fails naming the method and path.",
   "!Given an operation without `x-authz` and without `security: []`, when lint runs, then it fails on that operation."],
  ["CON-CODEGEN", "CON-HTTPX"], test="make openapi-sync", basis="four checks and a harness")

T("CON-SPEC-SYNC", "spec-sync gate: code changes must change the living spec", "CON", 8,
  "The spec drifts silently when a PR changes behaviour without changing the page that describes it; the gate turns that into a failed check.",
  "scripts/specsync/", [
   "scripts/specsync/map.yaml :: path globs to the `docs/spec/**` pages, docs and seed manifests they must touch",
   "scripts/specsync/check.sh :: fails a PR that changes mapped code without a matching doc change or a valid `Spec-Impact: none — <10+ words>` trailer; always fails a PR that edits `HUGO/**`; API paths can never use the trailer",
   ".github/pull_request_template.md :: sections Ticket, Spec & docs updated, Seed updated, Verify evidence",
   "tests/infra/specsync_test.sh :: fixtures for each rule"],
  ["Given a PR changing `internal/policy/` and `docs/spec/DOMAIN-FLOWS.md`, when the check runs, then it passes.",
   "!Given a PR changing `api/openapi/paths/bots.yaml` with a Spec-Impact none trailer, when it runs, then it fails with `API changes cannot use Spec-Impact: none`.",
   "!Given a PR editing `HUGO/spec/PRODUCT.md`, when it runs, then it fails with `pack is read-only`."],
  ["INF-CI-LOCAL"], test="bash tests/infra/specsync_test.sh", basis="map plus one script")

T("CON-EVENTS", "Event types generated from the AsyncAPI document", "CON", 8,
  "The sync log, the event stream and three clients share event shapes; one generated type set prevents each side from guessing fields.",
  "api/asyncapi/", [
   "api/asyncapi/events.v1.yaml :: every event in EVENTS.md with payload schema",
   "scripts/events/gen.go :: generates `api/gen/events.gen.go` (Go structs with a `Type()` method and a registry) and TypeScript and Dart unions",
   "api/gen/events_test.go :: round-trip of every event and rejection of unknown types"],
  ["Given the AsyncAPI document, when `make gen` runs, then one Go struct per event exists and round-trips its example.",
   "!Given an event whose type is not in the registry, when decoded, then the decoder returns `ErrUnknownEvent`."],
  ["CON-CODEGEN"], test="go test ./api/gen/...", basis="one generator")

T("CON-SEED-FW", "Seed framework: manifests to idempotent make seed", "CON", 10,
  "Every Verify step and every screen needs data; the framework must exist before features so each ticket only adds a manifest.",
  "internal/seed/", [
   "internal/seed/seed.go :: loads `seed/manifests/*.yaml` in dependency order, upserts by natural key through the repositories, supports `--reset`, reports rows changed per manifest",
   "internal/seed/command.go :: cobra command `hugo-cloud seed [--reset]`; refuses in prod unless `SEED_DEMO=1`",
   "make/stack/seed.mk :: `make seed` and `make seed -- --reset`",
   "seed/manifests/000-index.yaml :: load order and the rule that each later ticket adds its own numbered file",
   "internal/seed/seed_test.go :: idempotency, reset, refusal"],
  ["Given manifests are loaded, when `make seed` runs twice, then the second run reports 0 rows changed.",
   "!Given HUGO_ENV=prod without SEED_DEMO=1, when seed runs, then it exits 1 and writes nothing."],
  ["CON-PORTS-CORE", "INF-MIGRATE"], basis="loader plus command")

T("CON-VERIFY-HARNESS", "Verification harness: Playwright, API contract runner, report", "CON", 12,
  "Delivered means the functional suite is green on the running stack; the harness must exist first so every ticket adds its checks to one runner.",
  "tests/harness/", [
   "tests/playwright/playwright.config.ts :: projects chromium, firefox, webkit; baseURL from `HUGO_BASE_URL`; shards from `--shard`; storage states per persona under `tests/playwright/.auth/`",
   "tests/playwright/fixtures/personas.ts :: signs in each seeded persona through the fake IdP once and saves storage state",
   "tests/harness/api/runner.go :: runs every case in `tests/plan/cases/api/*.yaml` (method, path, persona, expected status and schema) against the ingress",
   "tests/harness/report/report.go :: merges Playwright, API and data-check results into `verification/report.json` and `report.html` with screenshots",
   "make/verify/verify.mk :: `make verify [ENV=] [AREA=] [SHARD=i/n]` and `make verify-smoke`",
   "tests/harness/README.md :: how to add a case, a persona and an area"],
  ["Given the seeded local stack, when `make verify-smoke` runs, then `verification/report.json` exists with a pass for login of every persona.",
   "!Given one case fails, when `make verify` finishes, then it exits 1 and the report names the case, persona, URL and screenshot path."],
  ["INF-COMPOSE-CORE", "INF-FAKES-IDP"], test="go test ./tests/harness/... && pnpm --filter playwright exec playwright test --list", basis="config, two runners, report")

T("CON-TESTPLAN", "Test plan folder wired to one command per test facet", "CON", 8,
  "The test plan must be runnable again and again and grow with the product; if it is only a document it rots, so each facet gets a folder, a catalog and a make target.",
  "tests/plan/runner/", [
   "tests/plan/runner/matrix.yaml :: facets unit, contract, conformance, integration, browser, e2e, security, failover, load, install, visual, accessibility, each with its command, where it runs (local CI, fast path, slow path) and its catalog folder",
   "make/verify/testplan.mk :: `make test-plan` prints the matrix; `make test FACET=<name>`; `make test-all` runs every facet in order and writes `tests/plan/results/<version>/summary.json`",
   "scripts/testplan/coverage.py :: fails when a ticket AC id in the pack JSON has no case or test name referencing it",
   "tests/plan/CONTRIBUTING.md :: how to add a case file, a facet and a persona"],
  ["Given the repo at any commit, when `make test-plan` runs, then it lists every facet with its command and catalog count.",
   "!Given an AC with no referencing test, when `scripts/testplan/coverage.py` runs, then it exits 1 listing the ticket and AC id."],
  ["CON-VERIFY-HARNESS"], test="python3 scripts/testplan/coverage.py --selftest", basis="matrix and coverage script")

T("G0-GATE", "Gate G0 Infra: local and cloud up, every route reachable", "INF", 6,
  "This is the serial joint every feature waits on: the whole runtime must be proven from outside in both modes before agents fan out, or they build on missing infrastructure.",
  "scripts/gates/g0/", [
   "scripts/gates/g0.sh :: runs `make up && make ready && make verify-otel && make openapi-sync && make verify-smoke`, then `make cloud-up ENV=dev && make ready ENV=dev`, checks `make version` is 5-part and `/api/v1/healthz?all=true` reports `allUp && allVersionMatch` in both, writes `gates/G0.json`",
   "docs/gates/G0.md :: the checks, the evidence files and the if-red action for each"],
  ["Given every INF and CON ticket is merged, when `scripts/gates/g0.sh` runs, then `gates/G0.json` has `ok: true` for local and dev with ready.json attached.",
   "!Given the cloud edge row is red, when the gate runs, then it exits 1, leaves local evidence intact and names INF-TF-EDGE as the owner."],
  ["INF-READY", "INF-DEPLOY", "INF-RELEASE", "INF-CI-CLOUD", "INF-CI-SLOW", "INF-TELEMETRY-GO", "INF-WEB-WORKSPACE", "INF-FLUTTER-WORKSPACE", "INF-FAKES-MCP", "INF-FAKES-PROVIDERS",
   "CON-OPENAPI-SYNC", "CON-SPEC-SYNC", "CON-EVENTS", "CON-SEED-FW", "CON-TESTPLAN", "CON-PORTS-ENGINE", "CON-PORTS-COMPUTER", "CON-PORTS-MCP", "CON-PORTS-MISC"],
  produces=["gate:infra"], test="bash scripts/gates/g0.sh --dry-run", verify=f"`scripts/gates/g0.sh` exits 0 and `curl -sk {BASE}/api/v1/healthz?all=true` shows allUp and allVersionMatch true.", basis="gate script only", priority="Highest")
