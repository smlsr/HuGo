# CONFIG KEYS

Precedence: flag > environment > `config/<env>.env` > default. Secrets come only through `ports.Secrets` (`scripts/secrets/manifest.yaml`). Per-account settings live in the database, not here.

| Key | Default | Scope | Secret |
| --- | --- | --- | --- |
| `HUGO_ENV` | `local` | all | no |
| `HUGO_BASE_URL` | `https://hugo.localtest.me` locally; `https://<site_domain>` in cloud (Helm `global.baseUrl`, else from `global.siteDomain`; `CR-019`). OIDC callback = `HUGO_BASE_URL` + `/api/v1/auth/sso/callback` | all | no |
| `HUGO_API_BASE_URL` | `https://<api host>` (the site domain unless `edge.hosts.api` is set; Helm `global.apiBaseUrl` overrides; `CR-019`) | cloud | no |
| `SITE_DOMAIN` → `TF_VAR_site_domain` / `var.site_domain` → Helm `global.siteDomain` | `hugoai.smldev.net` (cloud; local is `hugo.localtest.me`). One public hostname for certificate, load balancer hosts, URLs, CORS and OIDC callback; `make set-domain` changes it (`CR-019`, `D-078`) | deploy | no |
| `edge_host_overrides` (Terraform) / `edge.hosts.{app,api,otlp}` (Helm) | empty: every role on `site_domain` (`CR-019`) | deploy | no |
| `edge_manage_dns_zone` (Terraform) | `false`: external DNS, one `A` record, load-balancer-authorized certificate; `true` creates/uses a Cloud DNS zone (`CR-019`) | deploy | no |
| `edge_enable_cloud_armor`, `edge_armor_rate_limit_per_minute` (Terraform) / `edge.securityPolicyName` (Helm) | `true`, `1200`, `hugo-<env>-edge-armor` (`CR-019`) | deploy | no |
| `edge_manage_static_ip` (Terraform) | `false`: read permanent `hugo-<env>-edge-ip` via read-only data source (immune to `terraform destroy` / `make cloud-down`); `true` opts back into Terraform-owned resource (`CR-020`) | deploy | no |
| `edge_expected_static_ip` (Terraform) / `EXPECTED_EDGE_IP` (`make cloud-ip`, `edge-ip.yml` var) | empty (auto-pinned to `34.160.60.200` in `envs/dev` for `hugo-517401` and tracked in `deploy/terraform/envs/dev/dev.tfvars`); fails closed at plan/adopt/provision time if `hugo-<env>-edge-ip` drifts or is missing (`CR-020`) | deploy | no |
| `RELEASE_EDGE_IP` / `DESTROY_EDGE_IP` (`make cloud-down`) | `0` / `false`: keep permanent `hugo-<env>-edge-ip` (read-only data source + legacy state detachment, fail-closed on state errors) so the published `A` record survives teardowns and re-creates; `RELEASE_EDGE_IP=1` or `DESTROY_EDGE_IP=true` explicitly deletes it (`CR-019`, `CR-020`) | deploy | no |
| `DNS_WAIT_SEC` (`make set-domain`) | `0`: print `make ready ENV=<env>` instead of waiting for DNS (`CR-019`) | deploy | no |
| `CLOUD_SEED` (`make cloud-up ENV=dev`) | unset: auto-seeds only when `SITE_DOMAIN` is unset or `hugo.localtest.me`; `0` skips automatic `cloud-seed` (default for non-local `SITE_DOMAIN` so `281-google-oidc-preset.yaml` never overwrites cloud Google OIDC), `1` forces `cloud-seed` (`CR-019`) | deploy | no |
| `OPERATOR_EMAIL` (`make cloud-ip`, `edge-ip.yml` input `operator_email`) | empty; stored only in operator/CI Secret Manager record `hugo-<env>-bootstrap-operator` read via `gcloud`, not by `hugo-cloud-api` (`CR-019`, G-055) | deploy | no |
| `DATABASE_URL` | compose Postgres (GKE: GSM `hugo-database-url` resolved via `HUGO_SECRET_IDS_JSON`, including `hugo-cloud-hub` lazy verifier/policy store per `CR-042`) | cloud | yes |
| `REDIS_URL` | compose Redis | cloud | yes |
| `BLOBS_BUCKET`, `RELEASES_BUCKET`, `PLUGINS_BUCKET` | local fake-gcs buckets | cloud | no |
| `KMS_KEY_DATA`, `KMS_KEY_TOKENS` | local static keys (`hugod` reads `env:KMS_KEY_TOKENS` for `sign_in_requests.live_view_url_enc` and fails closed when unset/invalid) | cloud / bot | yes (local only) |
| `SESSION_SIGNING_KEY` | generated | cloud | yes |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://hugo-otel-collector:4317` (cloud/Compose; standalone `hugod` skips OTLP export by default when unset, `CR-042`) | all | no |
| `OTEL_SDK_DISABLED` | `false` (`true` disables OTLP gRPC export in `internal/telemetry` while keeping structured JSON logging and in-process instruments active, `CR-042`) | all | no |
| `health.public_detail` | `true` (dev, qa, staging, uat), `false` (prod) | cloud | no |
| `HUGO_HEALTH_RATE_LIMIT_REQUESTS` | `60` req/min per client IP (`600` in local Compose for high-throughput verification) | cloud | no |
| `fleet.endpoints` | internal service names (JSON service → base URL) | cloud | no |
| `HUGO_PUBLIC_PORTAL_URL` | `HUGO_BASE_URL`, i.e. `https://<site_domain>` (`https://hugoai.smldev.net`; CR-016, CR-019) | cloud | no |
| `HUGO_PUBLIC_DOWNLOADS_BASE_URL` | `https://downloads.hugoai.smldev.net` (CR-016) | cloud | no |
| `HUGO_PUBLIC_CORS_ORIGINS` | `https://hugo.smldev.net https://<site_domain>` (non-prod also allows `https://*.pages.dev`; CR-016, CR-019) | cloud | no |
| `HUGO_RELEASES_MANIFEST_PATH` | embedded `config/releases/manifest.yaml` when unset (CR-016) | cloud | no |
| `BUILD_NUMBER`, `COMMIT_HASH`, `RELEASE_SHA`, `BUILD_DATE` | build env only (VERSIONING.md) | build | no |
| `inference.bifrost_url` | `http://hugo-bifrost:8080` | cloud | no |
| `inference.vk_header` | `x-bf-vk` (verified on `maximhq/bifrost:v2.9.0`, `D-021`) | cloud | no |
| `inference.router_model` (`INFERENCE_ROUTER_MODEL`) | `hugo/router-fast` | cloud | no |
| `inference.router_timeout_ms` (`INFERENCE_ROUTER_TIMEOUT_MS`) | `800` | cloud | no |
| `inference.stage_ttl_seconds` (`INFERENCE_STAGE_TTL_SECONDS`) | `120` (clamped `30..300`) | cloud | no |
| `inference.stage_max_bytes` (`INFERENCE_STAGE_MAX_BYTES`) | `1048576` (`1 MiB`) | cloud | no |
| `BIFROST_ADMIN_KEY` | generated | cloud | yes |
| `BIFROST_LOCAL_DEV_VK` | bootstrapped into `config/local.env` by `scripts/stack/bifrost_bootstrap.sh` | local | yes |
| `GOOGLE_GEMINI_BACKEND_MODE` | `google_vertex` | cloud / bot | no |
| `VERTEX_PROJECT_ID`, `OTEL_GCP_PROJECT_ID` | `hugo-517401` | cloud / bot | no |
| `VERTEX_REGION` | `global` (cloud Helm) / `us-central1` (regional fallback) | cloud / bot | no |
| `VERTEX_REGIONAL_LOCATION` | `us-central1` (regional Vertex endpoint for non-global models when `VERTEX_REGION=global`, `CR-046`) | cloud / bot | no |
| `VERTEX_REGIONS` | `global,us-central1` (`global` first so `vertex-global` serves Gemini 3.x/4.x at `weight: 1.0` and `vertex-us-central1` serves regional models, `CR-046`, `D-108`) | cloud | no |
| `GEMINI_API_KEY` | none (`google_ai_studio`; fake locally) | cloud / bot | yes |
| `OTEL_CONFIG_RELOAD_MODE` | `sighup_then_restart` | cloud | no |
| `BIFROST_CONFIG_RELOAD_MODE` | `reload_or_restart` | cloud | no |
| `XAI_API_KEY` | none (faked locally via `/fake/xai`; optional BYOK or cloud Bifrost `xai` route, `hugo-xai-api-key`) | cloud / bot | yes |
| `XAI_BASE_URL` | `https://api.x.ai/v1` (local/CI tests override to `/fake/xai`) | cloud / bot | no |
| `engine.acp.<provider>.enabled` | `false` | bot | no |
| `SEED_DEMO` | `1` in local and dev, else `0` | cloud | no |
| `HUGO_BOX_TOKEN`, `HUGO_COMPUTER_ID`, `HUGO_COMPANION_LINK` | set at companion create | companion | yes |
| `FLY_API_TOKEN`, `E2B_API_KEY` | none (fakes locally) | cloud / bot | yes |
| `BILLING_WEBHOOK_SECRET`, `MAIL_INBOUND_SECRET` | generated locally (`BILLING_WEBHOOK_SECRET` falls back in non-local cloud to GSM `HUGO_SECRET_IDS_JSON` / `gsm:hugo-billing-webhook-secret` via `a.Secrets`, `CR-042`) | cloud | yes |
| `HUGO_GOOGLE_OIDC_CLIENT_ID` | `hugo-google-local` locally (`hugo-fakes`); operator-supplied Google OAuth 2.0 Web Client ID in cloud (optional override via S41 `platform_secrets`, `CR-023`) | cloud | no |
| `HUGO_GOOGLE_OIDC_CLIENT_SECRET` | `fake-google-oidc-client-secret-local` locally (`hugo-fakes`); operator-supplied (`provided`, optional) in cloud; also runtime-resolvable from S41 `platform_secrets` (`CR-023`) | cloud | yes |
| `HUGO_BOOTSTRAP_ADMIN_PASSWORD` | unset (optional bootstrap credential for first-party `admin` account where local/bootstrap admin auth is enabled; SSO-only cloud deployments leave unset per `AUTH-TENANCY.md` §10, `CR-023`) | cloud | yes |
| `APNS_KEY`, `FCM_CREDENTIALS`, `WEBPUSH_VAPID_PRIVATE` | none (fake push locally) | cloud | yes |
| `HUGO_SKIP_CI` | unset | dev | no |
| `HUGO_MODULE`, `HUGO_REPO`, `HUGO_IMPORT_NS` | pack tools only | tools | no |

Boolean keys (`HEALTH_PUBLIC_DETAIL`, `SEED_DEMO`, `OTEL_EXPORTER_OTLP_INSECURE`) accept only `true`/`false`/`1`/`0` (and the other `strconv.ParseBool` spellings); any other value fails startup naming only the key. Precedence holds across key aliases: a caller `REDIS_HOST` beats a dotenv `REDIS_URL` and a caller `REDIS_CA_PEM` a dotenv `REDIS_CA_CERT`; `REDIS_SSLMODE` (`disable`, `require`, `verify-ca`, `verify-full`) or a configured CA makes a `REDIS_HOST`-built `REDIS_URL` use `rediss://` (`docs/spec/INFRA.md`).

Bot config file `~/.hugo/config.json`: `cloud_url`, `engines{}` (instances with secret refs), `data_dir`, `telemetry` on/off.

## Local env template (`config/local.env.example`)

`config/local.env.example` lists every key above with local defaults. On `make up`, if `config/local.env` is absent, `deploy/compose/core/preflight.sh ensure-env` renders `config/local.env` (`0600`) replacing each `__GENERATE_HEX32__` placeholder (`KMS_KEY_DATA`, `KMS_KEY_TOKENS`, `SESSION_SIGNING_KEY`, `BIFROST_ADMIN_KEY`, `BILLING_WEBHOOK_SECRET`, `MAIL_INBOUND_SECRET`) with a fresh random 32-byte hex secret without printing values.

Per `D-006`, dotted keys in the table above map to POSIX/Compose-compatible `UPPER_SNAKE_CASE` environment variable names in `config/<env>.env` (`health.public_detail` -> `HEALTH_PUBLIC_DETAIL`, `fleet.endpoints` -> `FLEET_ENDPOINTS`, `inference.bifrost_url` -> `INFERENCE_BIFROST_URL`, `inference.vk_header` -> `INFERENCE_VK_HEADER`, `engine.acp.<provider>.enabled` -> `ENGINE_ACP_<PROVIDER>_ENABLED`). Build-only keys (`BUILD_NUMBER`, `COMMIT_HASH`, `RELEASE_SHA`, `BUILD_DATE`) and `HUGO_SKIP_CI` remain commented in `config/local.env.example` so sourcing never shadows build metadata or skips CI.

## Secrets manifest & bootstrap (`scripts/secrets/`)

Every secret key in the table above is declared in the append-only manifest `scripts/secrets/manifest.yaml` with its `env_var`, Google Cloud Secret Manager `secret_id`, `generator`, environment applicability (`envs`, `required_in`), and `consumers`.

`scripts/secrets/bootstrap.sh` provisions missing secrets idempotently without ever printing secret values:
- **Supported environments**: `local`, `ci`, `dev`, `qa`, `uat`, `staging`, `prod` (any unknown `ENV` is rejected with exit `2`).
- **Local (`ENV=local`)**: writes missing generated keys (or unreplaced `__GENERATE*__` placeholders) to `config/local.env` with mode `0600`, preserving existing non-empty values on re-run.
- **Cloud (`ENV=ci|dev|qa|uat|staging|prod`)**: ensures Secret Manager secret shells exist (impersonating `hugo-installer` from `deploy/terraform/envs/<env>/backend.hcl` when present) and adds an initial version via stdin (`--data-file=-`) only when 0 enabled versions exist. A second run creates 0 versions.
- **Optional BYOK keys (`scope: byok`)**: `XAI_API_KEY` (`secret_id: hugo-xai-api-key`, `required_in: []`, consumers `[hugod, hugo-bifrost]`) and `GEMINI_API_KEY` (`google_ai_studio`; tenant BYOK or platform-managed, depending on the selected control plane) are registered so secret redaction (`scripts/deploy/redact.py`) and BYOK credential resolution cover both without blocking local/dev/ci stacks that run against offline fakes. `CR-014` keeps tenant/user BYOK refs in the tenant vault plane and platform-managed Bifrost / OTel refs in `platform_secrets`; the two stores never share rows or quotas.
- **Missing required `provided` secret**: exits with status `2`, naming the missing key and the exact `gcloud secrets versions add` (or local env) command to populate it, printing zero secret values.
- **Generator formats (`D-011`)**: `random32` (32 random bytes as 64 lowercase hex chars), `ed25519` (32-byte Ed25519 seed as 64 lowercase hex chars, matching `ed25519.NewKeyFromSeed`, `make up` `preflight.sh`, and `INF-TOKENS`), `rsa-jwk` (single-line compact RFC 7517 RSA-2048 private JWK JSON with `alg=RS256` and SHA-256 `kid`), and `provided` (supplied externally).
- **Runtime adapters**: `internal/secrets/gsm` implements `ports.Secrets` over Google Cloud Secret Manager with a thread-safe 5-minute TTL cache; `internal/secrets/env` implements `ports.Secrets` over process environment variables and `config/local.env`.

## Planned browser backend configuration & secret keys (`CR-007`, `CAP-BRW-CLOUD-MCP`, `D-046`)

`BROWSERBASE_API_KEY`, `BROWSERBASE_PROJECT_ID`, and `KERNEL_API_KEY` are wired as optional `provided` keys (`required_in: []`) in `scripts/secrets/manifest.yaml` and `config/local.env.example` by `CAP-BRW-CLOUD-MCP` (`internal/browser/cloudmcp`). The remaining non-secret browser runtime keys stay separate from the Wave 0..7 baseline table until their owning tickets wire them:

| Key | Default | Scope | Secret | Notes |
| --- | --- | --- | --- | --- |
| `BROWSERBASE_API_KEY` | none (uses `/fake/browser-mcp/browserbase` in local/ci/dev) | cloud / gateway | yes | Platform/org-managed Browserbase API key (`provided`, optional; tenants may also supply KMS-encrypted BYOK keys on `browser_backends`) |
| `BROWSERBASE_PROJECT_ID` | none (`fake-bb-project` locally) | cloud / gateway | no | Default Browserbase project ID when using platform-managed key |
| `KERNEL_API_KEY` | none (uses `/fake/browser-mcp/kernel` in local/ci/dev) | cloud / gateway | yes | Platform/org-managed Kernel MCP API key (`provided`, optional; tenants may also supply KMS-encrypted BYOK keys on `browser_backends`) |
| `BROWSER_DEFAULT_MODE` | `auto` | cloud / bot | no | Fallback routing mode (`auto \| local_only \| cloud_stateless \| cloud_stealth`) when an org has no custom policy row yet |
| `BROWSER_PLAYWRIGHT_MCP_CMD` | `npx --no-install @playwright/mcp` | bot / companion | no | Command used by `CAP-BRW-PLAYWRIGHT` to launch local/companion Playwright MCP over stdio |
| `BROWSER_CHROME_DEVTOOLS_ENABLED` | `false` | bot (`hugod`) | no | Device-level explicit opt-in switch for `chrome-devtools-mcp` loopback CDP attach (`D-047`; disabled by default even if org enables the backend) |

## Planned product-capability keys (`CR-009`, `D-051..D-058`)

Non-secret configuration and public verification keys introduced in Wave 11..13 (added to `scripts/secrets/manifest.yaml` when their owning services land):

| Key | Purpose | Default (local/dev) | Owner ticket |
| --- | --- | --- | --- |
| `HUGO_ENFORCE_CLIENT_VERSION` | Enable server-side `426` / WS `4426` minimum-version enforcement middleware (`internal/cloud/versiongate/`) | `false` (`true` in staging/prod) | `CAP-UPDATE-GATE` (shipped) |
| `HUGO_VERSION_POLICY_CACHE_TTL` | In-memory TTL for `client_version_policies` lookups (immediate invalidation on operator PUT + bus fan-out) | `15s` | `CAP-UPDATE-GATE` (shipped) |
| `HUGO_SELFUPDATE_URL` / `HUGO_SELFUPDATE_ENABLED` / `HUGO_SELFUPDATE_POLL_INTERVAL` / `HUGO_SELFUPDATE_PUBKEY` | Configure `hugod` background policy poller (`internal/bot/selfupdate/`) and Ed25519 release-manifest verification key | disabled (`5m` poll when enabled) | `CAP-UPDATE-GATE` (shipped) |
| `HUGO_DIRECTORY_SIGNING_KEY` | Ed25519 private signing seed (`provided`, optional in local/ci/dev via `/fake/discovery/directory.json`, `secret_id: hugo-directory-signing-key`) signing the Cloud Known Connector Directory feed (`scripts/secrets/manifest.yaml`) | none (offline fixture key locally) | `CAP-MCP-DISCOVERY` |
| `HUGO_DIRECTORY_VERIFY_PUBKEY` | Ed25519 public key (hex/base64) verifying signed Cloud Known Connector Directory feed | dev test pubkey (`fixtures/data/discovery/directory-pubkey.json`) | `CAP-MCP-DISCOVERY` |
| `HUGO_DISCOVERY_DNS_ENABLED` | Enable DNS `TXT`/`SRV` (`_mcp`, `_poppy`, `_agent`) integration discovery | `true` | `CAP-MCP-DISCOVERY` |
| `HUGO_DISCOVERY_WELLKNOWN_TIMEOUT` | Hard timeout for `/.well-known` and `Link: rel="mcp"` probes | `5s` | `CAP-MCP-DISCOVERY` |
| `HUGO_RESEARCH_MAX_SOURCES` | Max parallel sources gathered per Research Mode bundle | `40` | `CAP-RESEARCH-GATHERER` |
| `HUGO_ROUTINE_DAG_MAX_PARALLEL` | Max concurrent DAG steps dispatched per routine fire | `8` | `CAP-RTN-ORCHESTRATOR` |
| `HUGO_MFA_OTP_MAX_WINDOW_SEC` | Upper bound for opt-in scoped Mail/SMS OTP matcher lookback window | `120` | `CAP-MFA-BROKER` |
| `HUGO_STORAGE_DEFAULT_TIER` | Default write storage tier override (`cloud` or `host`; defaults to `cloud` on companions and `host` on primary Desktop hosts) | `cloud` (companion) / `host` (desktop) | `CAP-STORAGE-CORE` |
| `HUGO_STORAGE_COMPANION_CAP_BYTES` | Default local cache cap for companion devices | `2147483648` (2 GiB) | `CAP-STORAGE-CORE` |
| `HUGO_STORAGE_HOST_CAP_BYTES` | Default local cache cap for primary Desktop hosts | `10737418240` (10 GiB) | `CAP-STORAGE-CORE` |

## Planned usage metering & budget keys (`CR-012`, `D-070`..`D-073`)

Non-secret configuration keys added to `config/local.env.example` when `CAP-BIL-METER` and `INFER-CREDITS` land (all execution runs in-process inside `hugo-cloud` and `hugod` — no new service or port keys):

| Key | Default | Scope | Secret | Owner ticket |
| --- | --- | --- | --- | --- |
| `billing.default_markup_bps` (`BILLING_DEFAULT_MARKUP_BPS`) | `0` | cloud | no | `CAP-BIL-METER` |
| `billing.compute_heartbeat_sec` (`BILLING_COMPUTE_HEARTBEAT_SEC`) | `60` | cloud | no | `SYNC-INGEST` |
| `billing.recon_drift_pct` (`BILLING_RECON_DRIFT_PCT`) | `1.0` | cloud | no | `INFER-CREDITS` (wired in `internal/cloud/inference/billing`) |
| `billing.recon_interval` (`BILLING_RECON_INTERVAL`) | `24h` | cloud | no | `INFER-CREDITS` (wired in `internal/cloud/inference/billing`) |
| `billing.checkout_url` (`BILLING_CHECKOUT_URL`) | `""` (local/fakes double) | cloud | no | `INFER-CREDITS` (wired in `internal/cloud/inference/billing`) |
| `bifrost.usage_url` (`BIFROST_USAGE_URL`) | `""` (or `BIFROST_URL`) | cloud | no | `INFER-CREDITS` (wired in `internal/cloud/inference/billing`) |

## Planned platform-admin, Bifrost, and clean-log keys (`CR-014`, `D-075`, `D-076`)

Non-secret and secret configuration keys reserved for the `CR-014` implementation tickets (added to `config/local.env.example` and `scripts/secrets/manifest.yaml` by their owning tickets; kept separate from the shipped baseline table until wired):

| Key | Default | Scope | Secret | Owner ticket / notes |
| --- | --- | --- | --- | --- |
| `GOOGLE_GEMINI_BACKEND_MODE` | `google_vertex` | cloud / bot | no | `CAP-PLAT-BIFROST-VERTEX` (implemented); explicit `google_vertex` vs `google_ai_studio` selector wired in `config/local.env.example`, Compose, Helm, `internal/platform/bifrost`, and `internal/engine/google` |
| `VERTEX_PROJECT_ID` | `hugo-517401` | cloud / bot | no | `CAP-PLAT-BIFROST-VERTEX` (implemented); startup provisioning target project for Vertex AI (`make vertex-provision`, `scripts/cloud/vertex_provision.sh`) |
| `VERTEX_REGION`, `VERTEX_REGIONS`, `VERTEX_REGIONAL_LOCATION` | `global` (Helm) / `us-central1`, `global,us-central1`, `us-central1` | cloud / bot | no | `CAP-PLAT-BIFROST-VERTEX` / `CR-046` (implemented); cloud `make vertex` multi-region discovery (`vertex-global` primary for Gemini 3.x/4.x + `vertex-us-central1` for regional models) + local ADC parity |
| `GEMINI_API_KEY` | none | byok / bot (`hugod`, `hugo-bifrost`) | yes | `CAP-PLAT-BIFROST-VERTEX` (implemented, `scope: byok`, `envs: [byok]`, `secret_id: hugo-gemini-api-key`, `required_in: []`, no Terraform Secret Manager shell in this PR); used only when backend mode is `google_ai_studio` (`hugod` BYOK or platform-managed `platform_secrets` ref via `PUT /api/v1/platform/bifrost/providers/google_ai_studio/secret`). Never required in default `google_vertex` ADC mode |
| `OTEL_GCP_PROJECT_ID` | `hugo-517401` | cloud / bot | no | `CAP-PLAT-OTEL-SUPERVISOR`; default managed collector export project (Helm precedence: `otel.gcpProjectId` -> `global.gcpProjectId` -> `hugo-517401` via `hugo.otelGcpProjectId`) |
| `OTEL_CONFIG_RELOAD_MODE` | `sighup_then_restart` | cloud / bot | no | `CAP-PLAT-OTEL-SUPERVISOR`; hot reload (`SIGHUP`) first, supervised restart fallback (`sighup_then_restart`, `restart_only`, `sighup_only`) |
| `OTEL_RELOAD_TIMEOUT_SECS` | `10` | cloud / bot | no | `CAP-PLAT-OTEL-SUPERVISOR`; seconds `deploy/compose/otel/entrypoint.sh` waits for collector `health_check` `upSince` change after `SIGHUP` before falling back to supervised restart (keep supervisor `AckTimeout >= 2*OTEL_RELOAD_TIMEOUT_SECS + 5s`) |
| `OTEL_RUNTIME_CONFIG_PATH` | `/var/lib/hugo/otel/runtime/collector.yaml` | cloud / bot | no | `CAP-PLAT-OTEL-SUPERVISOR`; atomic config override target pointed to by `${OUT_DIR}/.active-collector.yaml` when present |
| `OTEL_PID_FILE` | `/var/lib/hugo/otel/otelcol.pid` | cloud / bot | no | `CAP-PLAT-OTEL-SUPERVISOR`; entrypoint supervisor PID file for `SIGHUP`/`SIGUSR1` signaling plus nonce-correlated `${OTEL_PID_FILE}.req` / `${OTEL_PID_FILE}.ack` siblings |
| `OTEL_HEALTHZ_URL` | `http://hugo-otel-collector.hugo-system.svc.cluster.local:8080/healthz` | cloud | no | `CAP-PLAT-OTEL-SUPERVISOR`; collector healthshim `/healthz` URL verified after every reload/restart (fail closed on unhealthy) |
| `BIFROST_CONFIG_RELOAD_MODE` | `reload_or_restart` | cloud | no | `CAP-PLAT-BIFROST-VERTEX` (implemented); hot reload first, supervised restart fallback (`SIGHUP` + mandatory post-action `/healthz`) |
| `CLEAN_LOGS_ALLOWLIST` | empty | all | no | `CAP-CLEAN-LOG-SWEEP`; newline / regex allowlist for explicitly accepted WARN / ERROR signatures (empty by default, fail-closed) |
| `CLEAN_LOGS_ALLOWLIST_FILE` | empty | all | no | `CAP-CLEAN-LOG-SWEEP`; optional path(s) to explicit YAML, JSON, or line-delimited allowlist manifests (fail-closed if missing or invalid) |
| `CLEAN_LOGS_OTEL_FILE` | `.local/otel/logs.jsonl` | local | no | `CAP-CLEAN-LOG-SWEEP`; override path for local OTel collector JSONL log inspection |
| `CLEAN_LOGS_SINCE_SECONDS` | `900` | all | no | `CAP-CLEAN-LOG-SWEEP`; lookback window for startup, seed, and smoke log inspection |
| `VERIFY_CLEAN_LOGS_ALLOWLIST_FILE` | empty | all | no | `CAP-CLEAN-LOG-SWEEP`; Make variable forwarding `--allowlist-file` into `verify-clean-logs`, `verify-smoke`, and `verify` |
| `HUGO_PROMPT_OVERRIDES_ENABLED` | `true` | cloud / bot | no | `PIPELINE-02`; kill switch that resolves every slot to its code default (overrides ignored, still listed) |
| `HUGO_PROMPT_MAX_TEMPLATE_BYTES` | `16384` | cloud / bot | no | `PIPELINE-01`; upper bound on a saved override template; each slot may set a lower `MaxBytes` |
| `HUGO_PIPELINE_SIDE_CALL_BUDGET` | `8` | cloud / bot | no | `PIPELINE-05`; side calls allowed per run before `budget_exhausted` |
| `HUGO_PIPELINE_LEARN_INTERVAL_TURNS` | `10` | cloud / bot | no | `PIPELINE-06`; user turns between post-run learning reviews |
| `HUGO_ROUTINE_LATE_MINUTES` | `15` | cloud / bot | no | `PIPELINE-05`; lateness threshold that renders `routine.late` |
| `HUGO_TRANSFER_MAX_BUNDLE_BYTES` | `2147483648` | cloud / bot | no | `XFER-02`; refuse a transfer whose snapshot plus attachments exceed this size |
| `HUGO_KV_MAX_VALUE_BYTES` | `65536` | cloud / bot | no | `KVC-01`; matches the `kv_entries.size_bytes` CHECK |
| `HUGO_KV_PINNED_BUDGET_BYTES` | `2048` | cloud / bot | no | `KVC-01`; budget for `ctx.kv.pinned` |
| `HUGO_CALENDAR_AGENDA_ITEMS` | `5` | cloud / bot | no | `KVC-02`; items rendered into `turn.calendar` (48 hour horizon) |
| `HUGO_PEER_MAX_HOP` | `20` | cloud / bot | no | `ROOMS-02`; bot-started delivery hops before refusal; a person message resets to 0 |
| `HUGO_PEER_REQUEST_TTL_UNATTENDED` | `30m` | cloud / bot | no | `ROOMS-02`; held peer request expiry when the sender run is unattended |
| `HUGO_PEER_REQUEST_TTL` | `24h` | cloud / bot | no | `ROOMS-02`; held peer request expiry otherwise |
| `HUGO_BOARD_MAX_OPEN_TASK_TOPICS` | `200` | cloud | no | `ROOMS-05`; open task topics per board |
| `HUGO_BOARD_COMMUNITY_ENABLED` | `true` | cloud | no | `ROOMS-05`; enables community board creation and discovery |

## First-party password sign-in & cloud OIDC hygiene keys (`CR-022`)

| Key | Default | Scope | Secret | Notes |
| --- | --- | --- | --- | --- |
| `HUGO_BOOTSTRAP_ADMIN_PASSWORD` | none | cloud / seed | yes | Optional operator-supplied password (`secret_id: hugo-bootstrap-admin-password`, `required_in: []`) used by `hugo-cloud seed` in non-local cloud environments to idempotently upsert Argon2id credentials for the bootstrap admin (`admin`) and seeded operator personas |
| `HUGO_BOOTSTRAP_ADMIN_EMAIL` | `admin@hugoai.smldev.net` | cloud / seed | no | Email address for the cloud bootstrap admin user created when `HUGO_BOOTSTRAP_ADMIN_PASSWORD` is configured |
| `HUGO_BOOTSTRAP_ADMIN_USERNAME` | `admin` | cloud / seed | no | Case-insensitive login username for the cloud bootstrap admin user (`user_password_credentials.username`) |
| `HUGO_GOOGLE_OIDC_CLIENT_ID` | none (`hugo-web-google` in `local`/`test`) | cloud / seed | yes | Optional Google OAuth 2.0 Web Client ID (`secret_id: hugo-google-oidc-client-id`, `required_in: []`) reconciling `idp=google` to `https://accounts.google.com` + `<BASE_URL>/api/v1/auth/sso/callback` and `<BASE_URL>/`; placeholder values (`hugo-web-google`, `*-placeholder.apps.googleusercontent.com`) are suppressed outside `local`/`test` |
| `HUGO_GOOGLE_OIDC_SECRET_REF` | `gsm:hugo-google-oidc-client-secret` (cloud) or `env:HUGO_GOOGLE_OIDC_CLIENT_SECRET` | cloud / seed | no | Explicit secret reference stored on `oidc_providers.secret_ref` for `idp=google`; canonical short `gsm:<id>` and full `gsm:projects/<proj>/secrets/<id>/versions/<ver>` resource refs are both supported by `internal/secrets/gsm` |
| `HUGO_TRUSTED_PROXY_CIDRS` | empty (`local`/`test`); `35.191.0.0/16,130.211.0.0/22,127.0.0.1/32,::1/128` in Helm | cloud | no | Comma-separated proxy CIDRs/IPs from which `X-Forwarded-For` / `X-Real-IP` headers are trusted for password login per-IP rate limiting; when unset, forwarded headers are never trusted and `RemoteAddr` is used directly |

## GCP-secret-gated sign-up & fresh-deployment credentials (`CR-026`)

| Key | Default | Scope | Secret | Notes |
| --- | --- | --- | --- | --- |
| `HUGO_SIGNUP_SECRET` | none (disabled; `dev-deploy.sh` bootstraps a random 32-byte hex version on `dev` when absent, `CR-042`) | cloud | yes | Optional GCP Secret Manager secret (`secret_id: hugo-signup-secret`, `required_in: []`, no default version in Terraform) gating `POST /api/v1/auth/signup`. When unset, empty, whitespace-only, or when `hugo-signup-secret` has no enabled version in GSM, sign-up fails closed with `403 signup_disabled` |
| `HUGO_SIGNUP_SECRET_GSM` | `gsm:hugo-signup-secret` (non-local cloud) | cloud | no | Optional explicit `gsm:<id>` or `gsm:projects/<proj>/secrets/<id>/versions/<ver>` reference overriding the default `hugo-signup-secret` lookup for `POST /api/v1/auth/signup` |
| `HUGO_SEED_PASSWORD` | `HugoLocalDev!2026` | local / test | no | Optional local/test dev password override applied by `hugo-cloud seed` when seeding `284-password-credentials.yaml` (`local`/`test` environments only; ignored in cloud environments) |
