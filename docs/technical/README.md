# HUGO Technical Reference

This document describes HUGO's system architecture, core subsystems, data and safety invariants, and the complete reference for every `make` target in the repository.

## Deep-Dive Technical Documents

- [Model Router & Two-Step Staged Execution (`CR-010`)](model-router-staging.md)
- [MCP Paste Parser](mcp-paste.md)
- [Policy Cards & Evaluation](policy-cards.md)
- [Routines & Watch Triggers](routines-watch.md)
- [Dashboards — Datadog & Grafana OTLP Boards (`CR-038`)](../../dashboards/README.md)
- [Architecture Decision Records (ADRs)](../adr/README.md)

---

## 1. System Architecture

```mermaid
flowchart TB
  subgraph Clients["Clients (Web · Flutter · Extension · CLI)"]
    Web["hugo-web (React/Vite SPA + Portal)"]
    Fl["Flutter App (macOS/Win/Linux/iOS/Android)"]
    Ext["Chrome/Edge MV3 Extension"]
    CLI["hugo CLI"]
  end

  subgraph Edge["Edge / Ingress"]
    Ingress["Caddy (local: hugo.localtest.me) / GKE Gateway (cloud: app/api/otlp.<zone>)"]
  end

  subgraph Cloud["HUGO Cloud (GKE Autopilot / Compose)"]
    API["hugo-cloud-api (Chi + OpenAPI + Casbin + VersionGate + Fleet + Meter)"]
    Hub["hugo-cloud-hub (/api/v1/tunnel WS + yamux + WS 4426)"]
    Sched["hugo-cloud-scheduler (Postgres fire_id + DAG Orchestrator)"]
    Worker["hugo-cloud-worker (Async jobs + Reconciliation)"]
    Bifrost["hugo-bifrost (+ hugo-healthshim) — Platform LLM Gateway"]
    OTel["hugo-otel-collector (+ hugo-healthshim) — OTLP"]
    PG[("Cloud SQL Postgres 17")]
    Redis[("Memorystore Redis 7.2")]
    GCS[("GCS: blobs / releases / plugins")]
  end

  subgraph LocalHost["User Host Device"]
    Hugod["hugod (Loopback :7717 + IPC Socket + SQLite WAL + Local Scheduler + Cache Mgr)"]
    LocalBrw["Tier 1/2 Browser MCP (playwright-mcp, playwright-persistent-mcp, opt-in chrome-devtools-mcp)"]
    LocalEng["Local BYOK / Ollama / vLLM / MLX"]
  end

  subgraph Companion["Companion Computer (Docker / Fly / E2B)"]
    Boxd["hugo-boxd (:7718 WS+yamux + Ed25519 Pin + Per-Bot Chromium CDP)"]
    BoxHugod["Headless hugod"]
  end

  Web --> Ingress
  Fl --> Ingress
  Fl <--> Hugod
  Ext <--> Hugod
  Ext --> Ingress
  CLI <--> Hugod
  CLI --> Ingress

  Ingress --> Web
  Ingress --> API
  Ingress --> Hub
  Ingress --> OTel

  API --> PG
  API --> Redis
  API --> GCS
  API --> Bifrost
  API --> OTel
  Hub --> Redis
  Sched --> PG
  Worker --> PG
  Worker --> GCS

  Hugod <==>|"Ed25519 WS Tunnel (hugo.tunnel.v1)"| Hub
  Hugod --> LocalBrw
  Hugod --> LocalEng
  Boxd <==>|"hugo.box.v1 / Relay"| Hub
  BoxHugod --> Boxd
```

### Policy, Taint & Secret Isolation Flow (`F2`)

```mermaid
sequenceDiagram
  autonumber
  participant Agent as Agent Loop / Routine Step
  participant Taint as Taint Tracker
  participant Policy as policy.Decide (CEL + Casbin)
  participant Audit as audit_events (SHA-256 Hash Chain)
  participant Tool as Side-Effect Tool / Browser / MCP

  Agent->>Taint: Ingest external page/email/file/MCP text
  Taint-->>Agent: tainted = true (cannot answer approvals, alter policies, or change model profiles)
  Agent->>Policy: Evaluate proposed side effect + action metadata
  Policy->>Audit: Write pre-dispatch hash-chained audit row FIRST
  alt Allowed by policy
    Policy-->>Agent: allow
    Agent->>Tool: Dispatch side effect (secrets scrubbed from model/transcript/logs)
  else Requires human approval
    Policy-->>Agent: ask (open S04 / S10 card)
    Note over Agent: Run parks until authenticated human approves
  else Denied
    Policy-->>Agent: deny
  end
```

---

## 2. Subsystems

### 2.1 Control Plane (`cmd/hugo-cloud/`, `internal/cloud/`)
Four roles compiled into one stamped binary (`serve --role api|hub|scheduler|worker`), composed via the single append-only composition root `cmd/hugo-cloud/wire.go`:
- **`hugo-cloud-api`:** Chi HTTP router matching `api/openapi/hugo.v1.yaml` strictly (verified by `make openapi-routes-diff`), `internal/cloud/versiongate` (`426 HUGO_FORCE_UPDATE_REQUIRED` ahead of auth), `ssokit` OIDC/Google JIT auth (`F30`–`F32`), Casbin RBAC/ABAC (`internal/authz/enforcer`), fleet prober (`internal/cloud/fleet`, `GET /api/v1/healthz?all=true`), public platform status (`GET /api/v1/public/platform-status`), inference proxy (`INFER-PROXY`), Cloud MCP Gateway (`/api/v1/mcp/gateway`), and in-process usage metering (`internal/billing/meter`).
- **`hugo-cloud-hub`:** Terminates `/api/v1/tunnel` (`hugo.tunnel.v1` WebSocket + Ed25519 challenge-response + yamux multiplexing), manages presence (`bot.presence`), evicts revoked devices and outdated clients (`WS 4426` on `hugo.version_policy.changed`), keeps `RoleHub.UsesPostgres() == false`, and lazily resolves `DATABASE_URL` via Secret Manager (`HUGO_SECRET_IDS_JSON`) in cloud deployments solely to verify enrolled device Ed25519 keys and client version policies (`CR-042`).
- **`hugo-cloud-scheduler` & `hugo-cloud-worker`:** Claim deterministic `fire_id` triggers from Postgres (`F8`, `F25`), orchestrate multi-step routine DAGs (`internal/routines/orchestrator`), and run background reconciliation (`INFER-CREDITS`).

### 2.2 Local Daemon & CLI (`cmd/hugod/`, `cmd/hugo/`, `internal/bot/`)
- **`hugod`:** Runs on user laptops/workstations and headless companions. Listens exclusively on loopback (`127.0.0.1:7717`) and OS IPC (`/run/hugo/hugod.sock` or `\\.\pipe\hugod`), persists state in pure-Go SQLite WAL (`modernc.org/sqlite`, `db/migrations/bot/*.sql`), guards single-instance execution via `<dataDir>/hugod.pid`, syncs upstream through `SYNC-OUTBOX`, manages LRU tiered storage (`internal/cache/manager`, `F27`, protecting `browser_auth_profiles`), and coordinates lockstep signed upgrades (`internal/bot/selfupdate`, `F23`).
- **`hugo` CLI:** Global flags `--version`, `--socket`, `--cloud`, `--json`, `--token`, `--data-dir`, `--insecure`. Subcommands: `version`, `login`, `link`, `logout`, `bots` (`list`, `create`, `show`), `chat`, `runs` (`show`, `cancel`), `dev` (`token`, `fakes`), `service` (`install`, `uninstall`, `status`), `computers` (`health`), `cache` (`status`, `clear`, `pin`, `unpin`, `set-cap`), `mcp` (`serve`), `plugin` (`init`, `validate`, `pack`, `publish`, `install`, `key add`).

### 2.3 Companion Computer Runtime (`cmd/hugo-boxd/`, `images/computer/`, `internal/box/`)
- Debian Bookworm container (`images/computer/Dockerfile`) stamped with `/etc/hugo/bundle.json` and `tini` PID 1.
- `hugo-boxd` enforces `HUGO_BOX_TOKEN` fail-closed, runs Ed25519 key pinning (`box_key_changed` → WS `4409`), multiplexes JSON-RPC 2.0 over yamux, and supervises per-bot Chromium instances (`internal/box/chrome`) using `--remote-debugging-pipe` with isolated `0700` profiles.

### 2.4 Auth, Tenancy, Vault & MFA (`internal/auth/`, `internal/authz/`, `internal/vault/`, `internal/mfa/`)
- **SSO & Web-Login Loopback (`F30`–`F32`):** Uses `github.com/ttec-digital-humanify/ssokit` exclusively (enterprise OIDC + Google/Gmail OIDC with verified-email JIT workspace creation). Desktop/CLI/extension auth uses PKCE `S256` + `127.0.0.1` loopback POST (`X-Hugo-Handoff-Key`) with manual fallback code.
- **Casbin Authorization:** Every OpenAPI operation carries `x-authz: {obj, act}` or `security: []` + `x-public-reason` (`make openapi-authz-lint`). Tenant isolation enforces cross-tenant `404` and unauthorized-visible `403`.
- **Encrypted Vault (`internal/vault`):** Per-record AES-256-GCM DEK envelope encryption bound to `(account_id, credential_id)` AAD wrapped via Cloud KMS (`GCPKMSWrapper`) or `LocalKeyRing` with zero-downtime `EnvelopeCipher.RewrapDEK` key rotation and live `SecretScrubber`.
- **Four-Layer MFA Broker (`F26`, `internal/mfa`):** Trusted residential local profile → encrypted Vault TOTP (RFC 6238, buffer zeroization) → policy-gated deterministic RE2 Mail/SMS OTP matcher → ephemeral HITL 6-digit Quick-Entry (`POST /api/v1/sign-in-requests/{requestId}/mfa-code`) / Live Takeover with hard 3-attempt anti-lockout cap.

### 2.5 Multi-Backend Browser MCP Routing (`CR-007`, `F15`, `internal/browser/router/`)
All four Browser MCP backend families share one hierarchical router (`org locked` → `bot domain` → `org unlocked` → `bot override` → `org default` → `BROWSER_DEFAULT_MODE=auto`):
1. **Tier 1 (`cloud_stateless`):** `playwright-mcp` (and `box-chromedp`) for public research, accessibility-tree first.
2. **Tier 2 (`local_only`, default persistent):** `playwright-persistent-mcp` in an isolated `0700` profile on paired `hugod`.
3. **Tier 2 (`local_only`, explicit opt-in):** `chrome-devtools-mcp` over loopback/pipe with tab/origin allowlists, sensitive-site blocklist, and instant `devtools-revoke-tabs`.
4. **Tier 3 (`cloud_stealth`):** `browserbase-mcp`, `kernel-mcp`, and `custom-mcp-browser` via Cloud MCP Gateway (`runs_on: gateway`) or direct HTTPS, with ordered failover across `backend_order[]` and KMS-encrypted `provider_live_view` sign-in takeover (`S07`).
- **Offline-laptop VPN invariant:** `local_only` and RFC 1918 / `.local` / `.internal` domains never downgrade to cloud when `hugod` is offline (`queue_and_notify` or `ErrHostOfflineLocalOnly`).

### 2.6 Dynamic Model Selection & Staged Execution (`CR-010`, `F22`, `internal/inference/stage/`)
Every bot, conversation, and `S03` prompt resolves `CLOUD`, `PROFILE` (NL `model_profiles` or custom text), or `MANUAL` (`cloud:<provider>/<model>` vs. `local:<engine>/<model>`) under the account's `account_model_policies` ceiling (including `cloud_auto_only` Auto Lockdown). Fast classifier `router_fast` (800 ms timeout + `fallback_heuristic`) stages `cloud:*` prompts into KMS-encrypted single-use Redis keys (120 s TTL, atomic Lua compare-and-delete) for zero-reupload execution while routing `local:*` turns directly to `hugod` without staging prompt content in cloud Redis. See [Model Router & Staged Execution](model-router-staging.md).

### 2.7 In-Process Usage Metering, Costing & Billing Separation (`CR-012`, `F29`, `internal/billing/meter/`)
Runs strictly in-process inside `hugo-cloud` and `hugod` (zero extra daemons or containers):
- **Call-site tagging:** Captures `kind` (`llm`, `router`, `embedding`, `multimodal`, `computer`, `browser`, `routine`, `storage`), `call_kind` (`turn`, `router`, `autoreview`, `computer_mode`, `upkeep`, `compaction`, `subagent`), `hosted_by` (`hugo_cloud`, `byok`, `local`), `credential_source`, exact normalized tokens (`input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, `total_tokens`), `latency_ms`, `outcome`, and full attribution (`account_id`, `bot_id`, `user_id`, `conversation_id`, `run_id`, `root_run_id`, `selection_id`).
- **Strict Cloud vs. BYOK/Local billing separation:** Only `hosted_by = hugo_cloud` rows debit `credit_balances` using integer micro-dollars (`provider_cost_micros`, `markup_micros`, `billed_cost_micros`) computed deterministically from versioned `price_list` effective windows (`ON CONFLICT (account_id, idempotency_key) DO NOTHING`). Both `byok` and `local` rows record `billed_cost_micros = 0` (with optional `estimated_provider_cost_micros` for BYOK reference visibility).
- **Per-run receipt, budgets, export & nightly reconciliation:** `GET /api/v1/runs/{runId}/usage` returns itemized cloud vs. BYOK/local run receipts for `S03`; `S23` (`/portal/billing`) supports grouping, `billing-scope-filter`, CSV/JSON exports, and `usage_budgets` (`usage.budget.threshold` / `402 budget_exceeded` on `hugo_cloud` hard stop); `INFER-CREDITS` nightly reconciliation validates `usage_ledger` totals against Bifrost and cloud provider totals within `<= 1%` (`Q6`).

### 2.8 Versioning, Observability & Readiness (`internal/buildinfo/`, `internal/telemetry/`, `scripts/ready.sh`)
- Root `VERSION` + `scripts/buildinfo.sh` / `tooling/buildinfo.mjs` compute the single 5-part string (`Major.Minor.Rel.Build.Hash`).
- OpenTelemetry SDK + OTLP only (`docs/spec/OBSERVABILITY.md`); zero entity IDs in metric labels; `make verify-otel` and `make verify-clean-logs` enforce signal and log hygiene.
- `scripts/ready.sh` runs all `scripts/ready.d/*.sh` drop-ins, redacts all secrets (`scripts/ready/redact.py`), validates against `scripts/ready/schema.json`, and atomically writes `ready.json`.

---

## 3. Complete `make` Target Reference

Every target defined across `Makefile` and `make/*/*.mk` is documented below. Run `make help` at any time to display the live summary.

### Core, Build & Versioning

| Target | Defined In | Usage & Behavior |
| --- | --- | --- |
| `help` | `make/core/core.mk` | Lists all public `make` targets with one-line descriptions parsed from `make/*/*.mk`. |
| `version` | `make/version/version.mk` | Prints the current 5-part build version (`Major.Minor.Rel.Build.Hash`) from `scripts/buildinfo.sh --version`. |
| `buildinfo-env` | `make/version/version.mk` | Prints `VERSION=`, `BASE_VERSION=`, `BUILD_NUMBER=`, `COMMIT_HASH=`, `BUILD_DATE=` for CI and Docker builds. |
| `check-go` | `make/core/core.mk` | Internal helper target executing `make/core/check-go.sh` to enforce Go `1.26.12` and absence of `go.work`. |
| `build-check-version` | `make/build/build.mk` | Internal helper target asserting that root `VERSION` exists before compiling binaries. |
| `build` | `make/build/build.mk` | Compiles all six stamped Go binaries (`hugo`, `hugo-boxd`, `hugo-cloud`, `hugo-fakes`, `hugo-healthshim`, `hugod`) into `dist/<os>_<arch>/` and writes `dist/build.json`. Pass `BIN=<name>` to build a single binary or override `GOOS`/`GOARCH`. |
| `fmt` | `make/core/core.mk` | Runs `gofmt -s -w` on all Go source files outside `HUGO/`. |
| `lint` | `make/core/core.mk` | Verifies Go toolchain (`check-go`), absence of `go.work`, `gofmt` cleanliness, and `go vet ./...`. |
| `hooks` | `make/ci/ci.mk` | Configures repo-local `git config core.hooksPath .githooks` so pre-push gates run automatically (also auto-invoked by `fmt`, `lint`, `gen`, `verify`, `ci-fast`, `ci-local`, `ci-retry`, `ci-resume`, and `.cursor/environment.json`). |

### Code Generation & OpenAPI / AsyncAPI Contracts

| Target | Defined In | Usage & Behavior |
| --- | --- | --- |
| `gen` | `make/core/core.mk`, `make/gen/gen.mk`, `make/gen/authz.mk`, `make/gen/events.mk` | Runs all contract code generators: Go server/client (`gen-go`), authz map (`gen-authz`), TypeScript client (`gen-ts`), Dart client (`gen-dart`), AsyncAPI events (`gen-events`), and bundled OpenAPI dist specs (`gen-openapi-dist`). |
| `gen-go` | `make/gen/gen.mk` | Generates Go Chi strict server, types, and client into `api/gen/server.gen.go`. |
| `gen-authz` | `make/gen/authz.mk` | Generates `api/gen/authz.gen.go` mapping every OpenAPI `operationId` to Casbin `(obj, act)`. |
| `gen-ts` | `make/gen/gen.mk` | Generates TypeScript OpenAPI types into `packages/api-client-ts/`. |
| `gen-dart` | `make/gen/gen.mk` | Generates Dart (`dio`) API client into `packages/hugo_api/`. |
| `gen-events` | `make/gen/events.mk` | Generates Go, TypeScript, and Dart event structs from `api/asyncapi/events.v1.yaml`. |
| `gen-openapi-dist` | `make/gen/gen.mk` | Bundles standalone external and private OpenAPI 3.1 specs into `api/openapi/dist/`. |
| `gen-check` | `make/gen/gen.mk` | Runs code generators and fails if any generated file drifted or became dirty. |
| `openapi-lint` | `make/gen/openapi.mk` | Lints `api/openapi/` against the Redocly ruleset (`api/openapi/.redocly.yaml`). |
| `openapi-authz-lint` | `make/gen/authz.mk` | Verifies every OpenAPI operation declares `x-authz` (matching `config/casbin/policy.csv`) or `security: []` + `x-public-reason`. |
| `openapi-routes-diff` | `make/gen/openapi.mk` | Boots HUGO routers with fakes and diffs registered Chi routes against `api/openapi/hugo.v1.yaml`. |
| `openapi-breaking` | `make/gen/openapi.mk` | Checks `api/openapi/` for breaking changes against `main` via `oasdiff`. |
| `openapi-sync` | `make/gen/openapi.mk`, `make/gen/authz.mk` | Full OpenAPI gate: runs `openapi-lint`, `openapi-authz-lint`, `gen-check`, `openapi-routes-diff`, and `openapi-breaking`. |

### Local Stack, Database, Seed & Readiness

| Target | Defined In | Usage & Behavior |
| --- | --- | --- |
| `up` | `make/stack/stack.mk`, `make/stack/fakes.mk`, `make/stack/otel.mk` | Checks Docker & port `443`, bootstraps `config/local.env` and Bifrost keys, prepares `.local/otel`, starts the local Compose stack idempotently, and waits for all services to become healthy. |
| `_otel-prepare-dir` | `make/stack/otel.mk` | Internal prerequisite of `up` that creates `$(OTEL_DIR)` (`.local/otel`) with writable permissions for the local OTel collector file exporter. |
| `down` | `make/stack/stack.mk` | Stops and removes local Compose stack containers (`VOLUMES=1` also removes named volumes). |
| `logs` | `make/stack/stack.mk` | Streams logs for the local stack or one service (`make logs S=hugo-cloud-api`, customize via `LOGS_FLAGS`). |
| `bifrost-bootstrap` | `make/stack/bifrost.mk` | Idempotently bootstraps `BIFROST_ADMIN_KEY` and `BIFROST_LOCAL_DEV_VK` into `config/local.env` (`0600`, zero secret stdout). |
| `migrate` | `make/stack/migrate.mk` | Applies all pending Cloud Postgres migrations via `hugo-cloud migrate up`. |
| `migrate-status` | `make/stack/migrate.mk` | Displays applied and pending Cloud Postgres migrations (`0 pending` when up to date). |
| `seed` | `make/stack/seed.mk` | Loads idempotent demo seed manifests from `seed/manifests/` into Postgres (`make seed -- --reset` wipes and reloads). |
| `creds` | `make/stack/seed.mk` | Prints the local Compose login URL and seeded persona credentials (`HUGO_SEED_PASSWORD`, default `HugoLocalDev!2026`). |
| `ready` | `make/stack/ready.mk` | Runs all `scripts/ready.d/*.sh` checks for `ENV=local\|<env>`, validates and writes `ready.json`, exiting `0` iff `ok == true`. |
| `doctor` | `make/stack/ready.mk` | Verifies tool versions, prints failing `ready.json` checks with actionable fix commands, and lists `needs_terms` Vertex models and unsigned artifacts. |

### CI, Testing & Verification

| Target | Defined In | Usage & Behavior |
| --- | --- | --- |
| `ci-affected` | `make/ci/ci.mk` | Prints CI segments from `scripts/ci/segments.yaml` affected by changes against `origin/main`. |
| `ci-fast` | `make/ci/ci.mk` | Runs resumable `lint` and `unit` phases in parallel for affected CI segments (`ALL=1` runs every segment; `FORCE=1` bypasses cached passes; auto-installs git hooks). |
| `ci-local` | `make/ci/ci.mk`, `make/core/core.mk` | Runs resumable incremental `lint`, `unit`, and `contract` phases in parallel for affected CI segments (`[cached-pass]` skips unchanged passing steps, `[re-run]` retries failed/changed steps, `[continue]` runs remaining unrun steps; `ALL=1` runs every segment; `SEGMENTS=<csv>` narrows to specific segments; `FORCE=1` bypasses cache; auto-installs git hooks and writes `.git/.hugo-ci-local-ok` when clean and full). |
| `ci-retry` | `make/ci/ci.mk` | Convenience alias for `ci-local`: resumes local CI after local fixes, skipping `[cached-pass]` steps, re-running failed/changed steps (`[re-run]`), and continuing unrun steps (`[continue]`). |
| `ci-resume` | `make/ci/ci.mk` | Convenience alias for `ci-local`: resumes an incomplete or previously failing local CI pipeline from `.hugo-ci-local-state.json` (pass `FORCE=1` for a clean full re-run). |
| `integration-train` | `make/ci/ci.mk` | Creates a temporary worktree from `origin/main`, merges 5 to 8 approved `t/*` ticket branches (`BRANCHES="t/ID-1 ... t/ID-5"`; `scripts/ci/build-integration-train.sh` exits `2` outside 5..8 branches or if any branch does not match `t/*`), runs `make gen && CI_BASE=origin/main make ci-local` per branch (dropping any branch with a merge conflict, failed check, or missing `Ticket:` trailer rather than aborting the train; `--name`/`--worktree` are script-only flags). |
| `test` | `make/core/core.mk`, `make/verify/testplan.mk` | Runs Go unit tests by default (`go test ./...`) or runs one named test-plan facet (`make test FACET=install ENV=ci`). |
| `test-plan` | `make/verify/testplan.mk` | Lists all facets in `tests/plan/runner/matrix.yaml` with commands, cadence, and catalog counts. |
| `test-all` | `make/verify/testplan.mk` | Runs every default test-plan facet in order and writes `tests/plan/results/<version>/summary.json`. |
| `test-coverage` | `make/verify/testplan.mk` | Verifies ticket acceptance-criterion (`AC<n>`) coverage via `scripts/testplan/coverage.py` (`TICKET=<id>`, `MERGED=1`). |
| `test-parity` | `make/verify/suites.mk` | Runs the host-to-companion parity suite (`RUN-PARITY`, `tests/parity/...`) across all 8 domains over direct HTTP and tunneled `hugo-cloud`. |
| `test-isolation` | `make/verify/suites.mk` | Runs the cross-tenant 404 isolation and Casbin RBAC matrix suite (`VER-ISOLATION`, `tests/security/isolation/...`). |
| `test-injection` | `make/verify/suites.mk` | Runs the prompt injection, taint guard, and secret non-echo suite (`VER-INJECTION`, `tests/security/injection/...`). |
| `test-security` | `make/verify/suites.mk` | Runs both `test-isolation` and `test-injection` back-to-back (`FACET=security`). |
| `test-load` | `make/verify/suites.mk` | Runs the Go `-race` load harness (and optional `K6=1` live k6 scripts) under `tests/load/` against `tests/load/thresholds.yaml`. |
| `verify` | `make/verify/verify.mk` | Runs full verification suite (`ENV=`, `AREA=web\|api\|data\|flutter\|<tag>`, `SHARD=i/n`) writing `verification/report.{json,html}`. |
| `verify-smoke` | `make/verify/verify.mk` | Runs smoke verification (all 11 seeded persona logins + ingress/IdP checks) writing `verification/report.{json,html}`. |
| `verify-otel` | `make/stack/otel.mk` | Asserts OTel collector file-exporter instruments match `docs/spec/OBSERVABILITY.md` and `make version`. |
| `verify-clean-logs` | `make/verify/verify.mk` | Runs `scripts/stack/clean_logs_check.py` asserting zero unexpected `WARN`/`ERROR` records in Compose + OTel logs or Cloud Logging. |
| `verify-live-companion` | `make/verify/verify.mk` | Runs the stored `0- LIVE E2E` companion validation suite (`scripts/verify-live-companion-e2e.sh`) provisioning/reusing an `individual` account with HuGo Inference + `AUTO` mode, enrolling a real `hugod` companion on the VM, running Playwright + two Muse/Grok-Bot tasks, and asserting output correctness, prompt identity interpolation, history persistence, billing metering, and clean companion logs (`artifacts/live-companion-e2e/summary.json`). |
| `verify-live-companion-gcp` | `make/verify/verify.mk` | Submits `deploy/cloudbuild/live-companion-e2e.yaml` onto Google Cloud Build (`E2_HIGHCPU_32` in `hugo-517401`, `scripts/cloud/gcp-live-companion-e2e.sh`) via `gcloud` or pure-Python `GCP_SA` REST API, runs `scripts/verify-live-companion-e2e.sh` with `HUGO_VERIFY_GCP_LOGS=1`, and archives `artifacts/live-companion-e2e/` to GCS. |

### Flutter Client App

| Target | Defined In | Usage & Behavior |
| --- | --- | --- |
| `app-build` | `make/app/app.mk` | Builds the Flutter app stamped with the 5-part build version (`PLATFORM=linux\|macos\|windows\|ios\|android\|apk\|appbundle\|bundle`). |
| `app-run` | `make/app/app.mk` | Launches the Flutter app stamped with the 5-part build version via `apps/hugo_app/tool/buildinfo.dart`. |
| `app-test` | `make/app/app.mk` | Runs `flutter analyze` and `flutter test` across unstamped and stamped build configurations. |

### Cloud Infrastructure, Helm, Vertex AI & Deployments

| Target | Defined In | Usage & Behavior |
| --- | --- | --- |
| `cloud-init` | `make/cloud/init.mk` | Bootstraps GCP project prerequisites and writes `deploy/terraform/envs/<env>/backend.hcl`. |
| `tf-init` | `make/cloud/tf.mk` | Initializes Terraform backend for `ENV=<env>` impersonating `hugo-installer` (zero static keys). |
| `tf-plan` | `make/cloud/tf.mk` | Runs `terraform plan` for `ENV=<env>` impersonating `hugo-installer`. |
| `tf-apply` | `make/cloud/tf.mk` | Runs `terraform apply` for `ENV=<env>` impersonating `hugo-installer`. |
| `kube` | `make/cloud/tf.mk` | Configures `kubeconfig` for GKE cluster `hugo-<env>-gke` with `hugo-installer` exec impersonation. |
| `helm-lint` | `make/cloud/helm.mk` | Lints `deploy/helm/hugo` and validates rendered Kubernetes manifests with `kubeconform -strict`. |
| `helm-test` | `make/cloud/helm.mk` | Runs the automated `INF-HELM` chart test suite. |
| `helm-values` | `make/cloud/helm.mk` | Renders secret-free digest-pinned `values.<env>.yaml` from Terraform outputs and `dist/release.json`. |
| `vertex-provision` | `make/cloud/vertex.mk` | Verifies or provisions Vertex AI API enablement (`aiplatform.googleapis.com`) and IAM bindings on `PROJECT`. |
| `vertex-models` | `make/cloud/vertex.mk` | Discovers and enables Vertex AI publisher models for `ENV=<env>` into `vertex-models.json`. |
| `bifrost-render` | `make/cloud/vertex.mk` | Renders `deploy/bifrost/config.tmpl.json` + `vertex-models.json` into Bifrost Vertex JSON config. |
| `vertex` | `make/cloud/vertex.mk` | Composite target running `vertex-models` followed by `bifrost-render` for `ENV=<env>`. |
| `cloud-ip` | `make/cloud/edge.mk` | Reserves or prints the edge static IPv4 for `ENV=<env>` and outputs the DNS `A` record for `SITE_DOMAIN=<host>`. |
| `set-domain` | `make/cloud/edge.mk` | Moves `ENV=<env>` to `SITE_DOMAIN=<host>` (TLS cert, load balancer hosts, Helm URLs/CORS/OIDC) and verifies readiness. |
| `cloud-up` | `make/cloud/deploy.mk` | End-to-end cloud bootstrap: `tf-apply`, `kube`, secrets, `vertex`, `deploy REL=latest`, `cloud-seed` (`dev`), and `ready`. |
| `cloud-seed` | `make/cloud/deploy.mk` | Seeds demo data into `ENV=dev` inside `deploy/hugo-cloud-api` (or from host when `DATABASE_URL`/`POSTGRES_HOST` is exported). Refuses non-`dev` environments. |
| `cloud-creds` | `make/cloud/deploy.mk` | Prints the cloud login URL, bootstrap admin email/username, and retrieves the bootstrap password from GCP Secret Manager (`hugo-bootstrap-admin-password` / `hugo-admin-password`). |
| `deploy` | `make/cloud/deploy.mk` | Deploys release `REL=<build\|hash\|version\|latest>` to `ENV=<env>` via `scripts/deploy/deploy.sh` with `tier-parity`, smoke suite, and automatic rollback on failure. |
| `rollback` | `make/cloud/deploy.mk` | Rolls back the Helm release in `ENV=<env>` to the previous healthy revision (or explicit `REV=<n>`). |
| `cloud-down` | `make/cloud/deploy.mk` | Tears down the Helm release and Terraform infrastructure for `ENV=<env>`. |
| `dev-deploy` | `make/cloud/deploy.mk` | Turnkey resumable GCP `dev` bring-up (`scripts/cloud/dev-deploy.sh`): tfstate bucket, `tf-apply`, 7-image digest build/index, `deploy` (`SKIP_PUBLIC_SMOKE=1`), `cloud-seed`, TLS `ACTIVE` poll, `ready`, and live public Playwright (`HUGO_AUTH_MODE=dev-token`). |
| `dev-deploy-gcp` | `make/cloud/deploy.mk` | Offloads turnkey GCP `dev` deploy + live public Playwright + automatic post-deploy Live Companion E2E (`RUN_LIVE_COMPANION_E2E=1`) onto Google Cloud Build (`E2_HIGHCPU_32` in `hugo-517401`, `deploy/cloudbuild/dev-deploy.yaml`, `scripts/cloud/gcp-dev-deploy.sh`) and archives artifacts to GCS. |

### Release & Image Packaging

| Target | Defined In | Usage & Behavior |
| --- | --- | --- |
| `images` | `make/release/images.mk` | Builds all HUGO container images locally; `PUSH=1` pushes multi-arch images by `@sha256:` digest, signs with Cosign, and writes `dist/release.json`. |
| `release-status` | `make/release/release.mk` | Reports merged and remaining ticket counts across `releases/R0.yaml`..`R5.yaml`. |
| `release-cut` | `make/release/release.mk` | Verifies every ticket in `releases/<R>.yaml` is merged and every gate passes, tags `v<version>`, and writes `releases/<R>.lock.json`. |
| `release-notes` | `make/release/release.mk` | Generates deterministic Markdown release notes for `R=<R0..R5>` from `HUGO/tickets/HUGO_TICKETS.json` stamped with the lockfile or current build version. |
