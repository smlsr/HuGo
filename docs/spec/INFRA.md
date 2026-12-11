# INFRA — topology, reachability and the ready contract

## Processes and ports

| Process | Port | Local host:path | Cloud host:path | Health |
| --- | --- | --- | --- | --- |
| `hugo-web` | 8080 | `hugo.localtest.me/` and `/health` | `app.<zone>/` | `/healthz` |
| `hugo-cloud-api` | 8080 | `hugo.localtest.me/api/`, `/scim/` | `api.<zone>/api/`, `/scim/` | `/healthz`, `/readyz` |
| `hugo-cloud-hub` | 8080 | `hugo.localtest.me/api/v1/tunnel` | `api.<zone>/api/v1/tunnel` (24 h timeout, affinity) | `/healthz` |
| `hugo-cloud-scheduler` | 8080 | internal | internal | `/healthz` |
| `hugo-cloud-worker` | 8080 | internal | internal | `/healthz` |
| `hugo-bifrost` (+shim) | 8080 | `/_shim/bifrost/healthz` only | internal | shim `/healthz` |
| `hugo-otel-collector` (+shim) | 4317, 4318, 8080 (shim) | `/otlp/` and `/_shim/otel/healthz` (host loopback `127.0.0.1:4317`, `127.0.0.1:4318`) | `otlp.<zone>/` | shim `/healthz` (`--healthcheck` -> `127.0.0.1:13133`) |
| `hugo-healthshim` | 8080 | `/_shim/healthshim/healthz` (and interim `/_shim/bifrost/healthz` alias until `INF-COMPOSE-BIFROST`) | sidecar (internal) | `/healthz` (`--healthcheck`) |
| `hugo-fakes` (non-prod) | 8080 | `/fake/`, `/_shim/fakes/healthz` | dev and ci only | `/healthz` |
| `hugod` | 127.0.0.1:7717 + socket | container in the stack | on devices and companions | `/healthz` |
| `hugo-boxd` | 7718 | per companion | per companion | `/healthz` |
| Postgres / Redis / object store / mail | 5432 / 6379 / 4443 / 8025 | internal | Cloud SQL / Memorystore / GCS / provider | probes |

GCP services enabled by Terraform: `compute`, `container`, `sqladmin`, `redis`, `servicenetworking`, `secretmanager`, `cloudkms`, `artifactregistry`, `dns`, `certificatemanager`, `aiplatform`, `monitoring`, `logging`, `cloudtrace`, `iam`, `iamcredentials`, `sts`, `storage`.

Workload identities (least privilege): api (Cloud SQL client, Secret accessor, Storage object admin on `blobs`/`plugins`, KMS encrypt/decrypt), hub (Secret accessor, Redis), scheduler and worker (as api), bifrost (`aiplatform.user`, Secret accessor), otel (`monitoring.metricWriter`, `cloudtrace.agent`, `logging.logWriter`).

## Reachability matrix (each row is one check in `ready.json`)

| id | From | To | Expect |
| --- | --- | --- | --- |
| `ingress` | outside | `/_ready/ingress` | 200 |
| `healthshim` (local) | outside | `/_shim/bifrost/healthz` and `/_shim/healthshim/healthz` | 200, `X-Hugo-Version` (`scripts/ready.d/15-healthshim.sh`; skipped when `ENV!=local`) |
| `web` | outside | `/` | 200 HTML with `ui-version` |
| `web-health-page` | outside | `/health` | 200 |
| `web-healthz` | outside | `/healthz` | 200 JSON (`service: "hugo-web"`, `status: "ok"`), `X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store` |
| `api-healthz` | outside | `/api/v1/healthz` | 200, `X-Hugo-Version` |
| `api-fleet` | outside | `/api/v1/healthz?all=true` | 200, `allUp`, `allVersionMatch` |
| `api-planned` | outside | `/api/v1/bots` (no session) | 401 |
| `tunnel` | outside | WebSocket upgrade on `/api/v1/tunnel` | 101 then close 4401 without a device signature |
| `scim` | outside | `/scim/v2/Users` (no token) | 401 |
| `otlp` | outside | `POST /otlp/v1/traces` empty batch | 200 (`scripts/ready.d/25-otel.sh`) |
| `otel-healthz` (local) | outside | `/_shim/otel/healthz` | 200, `service: "hugo-otel-collector"`, `X-Hugo-Version` (`scripts/ready.d/25-otel.sh`; skipped when `ENV!=local`) |
| `fakes` (non-prod) | outside | `/fake/idp/.well-known/openid-configuration` | 200 |
| `fakes-healthz` (non-prod) | outside | `/_shim/fakes/healthz` | 200, `service: "hugo-fakes"`, `X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store` |
| `fakes-llm` (non-prod) | outside | `/fake/llm/v1/models` | 200 listing `fake-fast` and `fake-smart` |
| `fakes-providers` (non-prod) | outside | `/fake/providers/fly/v1/apps/ready-probe/machines` and `/fake/providers/e2b/sandboxes` | 200 JSON arrays (`scripts/ready.d/21-fakes-providers.sh`; skipped outside `local`/`ci`/`dev`) |
| `postgres`, `redis`, `bucket-blobs`, `bucket-releases`, `bucket-plugins` | api pod | dependency | connect / list OK |
| `migrations` | api pod | `hugo-cloud migrate status` | 0 pending |
| `secrets` | api pod | every key in `scripts/secrets/manifest.yaml` | resolves |
| `token-mint` (non-prod) | runner | `hugo dev token` then `GET /api/v1/me` | 200 |
| `bifrost` | api pod | chat completion with the dev virtual key | 200 |
| `vertex` (cloud) | bifrost | one request per enabled model family | 200 |
| `collector-file` (local) | runner | `.local/otel/*.jsonl` has a span | yes |
| `hugod` (local) | runner | socket `/healthz` | 200 |
| `companion` (local) | hugod | box Health RPC | UP |

`ready.json`: `{ "env", "version", "ok", "checkedAt", "checks": [{ "id", "ok", "status", "detail", "fix" }] }` (schema `scripts/ready/schema.json`). `scripts/ready.sh` runs every `scripts/ready.d/*.sh`. Every ticket that adds a process or route adds its row here and a check file in the same PR (rule 12).

## Local stack core (`deploy/compose/core/`)

- **Compose spine (`deploy/compose/core/compose.yaml`, project `hugo`, network `hugo_default`):**
  - `postgres` (`postgres:17-alpine`, `127.0.0.1:5432`, volume `postgres_data`, healthcheck `pg_isready`)
  - `redis` (`redis:7-alpine`, `127.0.0.1:6379`, volume `redis_data`, healthcheck `redis-cli ping`)
  - `fake-gcs-server` (`fsouza/fake-gcs-server:1.52.3`, `127.0.0.1:4443`, volume `gcs_data`, pre-creates buckets `blobs`, `releases`, `plugins`, healthcheck `GET /storage/v1/b`)
  - `mailpit` (`axllent/mailpit:v1.24`, `127.0.0.1:1025` SMTP / `127.0.0.1:8025` UI, healthcheck `/mailpit readyz`)
  - `caddy` (`caddy:2.10-alpine`, host port `443`, `https://hugo.localtest.me` with `tls internal` local CA persisted in `caddy_data`, healthcheck `GET /_ready/ingress`)
- **Ingress routes (`deploy/compose/core/Caddyfile`):** serves `200 {"status":"ok","service":"ingress"}` at `/_ready/ingress`; routes `/_shim/bifrost/healthz` -> `hugo-bifrost:8080/healthz`, `/_shim/otel/healthz` -> `hugo-otel-collector:8080/healthz`, `/otlp/*` -> `hugo-otel-collector:4318`, `/fake/*` -> `hugo-fakes:8080`, `/api/v1/tunnel` -> `hugo-cloud-hub:8080` (24 h read/write timeout, unbuffered), `/api/*` and `/scim/*` -> `hugo-cloud-api:8080`, `/health` and `/` -> `hugo-web:8080`; imports `/etc/caddy/routes.d/*.caddy` (mounted from `deploy/compose/routes.d` once present, else `deploy/compose/core/routes.empty.d`; D-005). Unrouted `/_shim/*` paths return `404` so Bifrost admin stays internal-only.
- **Modular service includes (`D-005`):** `compose.yaml` includes `${HUGO_SERVICES_INDEX:-./empty.yaml}`. `deploy/compose/core/preflight.sh render-includes` generates a deterministic temp include manifest from sorted `deploy/compose/services.d/*.yaml` files (or `empty.yaml` when empty). Services added under `deploy/compose/services.d/` join `hugo_default` automatically and resolve relative paths from `deploy/compose/services.d/`.
- **Healthshim sidecar (`INF-HEALTHSHIM`, `D-012`):** `deploy/docker/healthshim.Dockerfile` builds `cmd/hugo-healthshim` stamped via `scripts/buildinfo.sh` build args and OCI labels onto `gcr.io/distroless/static-debian12:nonroot`. `deploy/compose/services.d/healthshim.yaml` runs `hugo-healthshim` on port `8080` (with `--healthcheck` probe and `${HEALTHSHIM_BIFROST_ALIAS:-hugo-bifrost}` network alias), `deploy/compose/routes.d/healthshim.caddy` exposes `/_shim/healthshim/healthz`, `make/stack/healthshim.mk` exports consistent `HUGO_BUILD_*` values and automatically switches `HEALTHSHIM_BIFROST_ALIAS` to `hugo-healthshim-standalone` once `deploy/compose/services.d/bifrost.yaml` lands, and `scripts/ready.d/15-healthshim.sh` verifies both `/_shim/bifrost/healthz` and `/_shim/healthshim/healthz` when `ENV=local` (skipping cleanly when `ENV!=local`).
- **Commands (`make/stack/stack.mk`):**
  - `make up` — checks Docker, generates `config/local.env` from `config/local.env.example` with fresh random secrets when absent, fails fast if port `443` is held by a non-HUGO process (naming the port and holder), brings up Compose idempotently, and waits for all container healthchecks via `scripts/stack/wait.sh` (120 s budget, prints the first failing service).
  - `make down` / `make down VOLUMES=1` — stops and removes stack containers (and named volumes when `VOLUMES=1`).
  - `make logs [S=<svc>]` — streams logs for the stack or a single service (`LOGS_FLAGS` defaults to `-f --tail=100`).

## Local `hugo-web` service (`INF-WEB-WORKSPACE`)

- **Compose fragment (`deploy/compose/services.d/web.yaml`):** builds `deploy/docker/web.Dockerfile` (multi-stage Node 22 / pnpm Vite build with `test "$(scripts/buildinfo.sh --version)" = "$VERSION"` assert + `nginx:1.27-alpine` runtime serving on port `8080` via `deploy/docker/web-entrypoint.sh`), joins `hugo_default`, and healthchecks `GET http://127.0.0.1:8080/healthz`.
- **Ingress route fragment (`deploy/compose/routes.d/web.caddy`):** explicitly routes `handle /healthz` to `hugo-web:8080`, complementing `deploy/compose/core/Caddyfile`'s `/health` and `/` default SPA routes without affecting `/_ready/ingress` or `/api/*`.
- **Reachability check (`scripts/ready.d/10-web.sh`):** probes `web` (`GET /`), `web-health-page` (`GET /health`), and `web-healthz` (`GET /healthz`) through the ingress, asserting `ui-version`, `service: "hugo-web"`, `X-Hugo-Version`, `X-Hugo-Commit`, and `Cache-Control: no-store`, emitting `ready.json`-compatible JSON lines.

## Non-prod test doubles (`hugo-fakes`)

- **Binary (`cmd/hugo-fakes/`):** refuses to start when `HUGO_ENV=prod` or `production` (exits `1` with `fakes are disabled in prod`); `--version` / `version` prints `buildinfo.FullVersion()` and exits `0` regardless of `HUGO_ENV`; `--healthcheck` probes local `/healthz` for distroless container health checks.
- **Health & routes:** serves `buildinfo.Handler("hugo-fakes")` at `/healthz` and `/fake/healthz` (`X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store`) and mounts modular doubles via append-only `cmd/hugo-fakes/wire.go` under `/fake/<name>/` (`/fake/llm` for `/v1/models` and `/v1/chat/completions`; `/fake/idp` for OIDC discovery, `/authorize`, `/token`, `/jwks`, `/userinfo`; `/fake/providers` for Fly Machines `/fly/v1/apps/{app}/...` and E2B Sandboxes `/e2b/sandboxes`; `/fake/mcp` for streamable-HTTP MCP with `?auth=bearer` / `?auth=oauth`; and `/fake/sink/{name}` for webhook/mail/push recording).
- **Container & ingress registration:** built from `deploy/docker/fakes.Dockerfile` (distroless nonroot, strict 5-part `VERSION` build-arg assert, non-empty OCI labels), tagged `hugo-fakes:${HUGO_BUILD_VERSION:-0.1.0.0.dev}` via `deploy/compose/services.d/fakes.yaml` (port `8080`, `hugo_default` network, `/var/run/docker.sock` bind mount with supplementary `group_add: ["${HUGO_DOCKER_GID:-0}"]`; `make/stack/fakes.mk` lazily exports `HUGO_BUILD_*` and `HUGO_DOCKER_GID` during `make up`), routed at `/fake/*` (core Caddyfile) and `/_shim/fakes/healthz` plus RFC 8414/9728 `/.well-known/{oauth-authorization-server,openid-configuration,oauth-protected-resource}/fake/*` (`deploy/compose/routes.d/fakes.caddy`, local-only), and verified by `scripts/ready.d/20-fakes.sh` (`fakes-healthz` in `local`, `fakes-llm` in `local`/`ci`/`dev`), `scripts/ready.d/21-fakes-idp.sh` (`fakes` checking `/fake/idp/.well-known/openid-configuration` issuer parity in `local`/`ci`/`dev`), and `scripts/ready.d/21-fakes-providers.sh` (`fakes-providers` in `local`/`ci`/`dev`; skipped cleanly with `ok: true, status: "skipped"` in `qa`/`uat`/`staging`/`prod`). Local developer CLI helper: `hugo dev fakes fly <create|list|start|stop|suspend|delete|cleanup> --app <app>`.

## Local `hugo-otel-collector` service (`INF-COMPOSE-OTEL`)

- **Image & Compose fragment (`deploy/docker/otel.Dockerfile`, `deploy/compose/services.d/otel.yaml`):** packages upstream `otel/opentelemetry-collector-contrib:0.123.0` with stamped `hugo-healthshim` (with `test "$(./scripts/buildinfo.sh --version)" = "$VERSION"` assert and OCI labels). `deploy/compose/otel/entrypoint.sh` ensures `/var/lib/hugo/otel` (bind-mounted from `.local/otel`) is writable and supervises both processes as non-root UID `10001`. Exposes OTLP gRPC `4317` and HTTP `4318` (loopback on host + Compose network) and shim port `8080` (healthchecked via `hugo-healthshim --healthcheck` against collector `health_check` at `127.0.0.1:13133`).
- **Collector config (`deploy/compose/otel/collector.yaml`):** `otlp` receivers (`0.0.0.0:4317`, `0.0.0.0:4318`), `resource` + `batch` processors, `file` exporters to `.local/otel/{metrics,traces,logs}.jsonl` plus `debug` exporter, and `health_check` extension on `127.0.0.1:13133`.
- **Ingress route & readiness (`deploy/compose/routes.d/otel.caddy`, `scripts/ready.d/25-otel.sh`):** routes `/_shim/otel/healthz` -> `hugo-otel-collector:8080/healthz` and `/otlp/*` -> `hugo-otel-collector:4318`; `25-otel.sh` verifies `/_shim/otel/healthz` when `ENV=local` (skipping cleanly when `ENV!=local`) and `POST /otlp/v1/traces` (`200`).
- **Verification (`make/stack/otel.mk`, `scripts/stack/otel_assert.py`):** `make up` pre-creates writable `.local/otel`; `make verify-otel` parses `docs/spec/OBSERVABILITY.md` dynamically and asserts emitted instruments, kinds, `service.version`, and absence of undefined instruments or forbidden ID attributes.

## Cloud Terraform foundation (`deploy/terraform/`)

- **Foundation module (`deploy/terraform/modules/foundation/`):**
  - Enables all 18 required GCP APIs listed above (including `aiplatform.googleapis.com`) via `google_project_service.required` (`disable_on_destroy = false`, `disable_dependent_services = false`). Every downstream network, registry, and KMS resource depends on the complete `google_project_service.required` map so an API enablement failure stops naming the API and leaves no partial unmanaged network.
  - Provisions custom-mode VPC (`hugo-<env>-vpc`), primary regional subnet (`hugo-<env>-primary`, `10.10.0.0/20`, Private Google Access enabled) with GKE Autopilot secondary ranges (`hugo-<env>-pods` `10.20.0.0/16`, `hugo-<env>-services` `10.30.0.0/20`), Private Service Access peering (`hugo-<env>-psa` `10.40.0.0/16` -> `servicenetworking.googleapis.com`), Cloud Router (`hugo-<env>-router`), and Cloud NAT (`hugo-<env>-nat`).
  - Provisions Artifact Registry Docker repository `hugo` (`artifact_registry_immutable_tags` defaults to `false` with `docker_config` omitted so Cosign `.sig`/`.att` tag updates succeed and second apply has zero drift; `D-010`) and Cloud KMS key ring (`hugo-<env>-keyring`) with symmetric `ENCRYPT_DECRYPT` crypto keys `data` and `tokens` (`rotation_period = 7776000s`, `destroy_scheduled_duration = 2592000s`).
  - Exports stable outputs for downstream `INF-IMAGES`, `INF-TF-DATA`, and `INF-TF-GKE` (`enabled_services`, `vpc_*`, `subnet_*`, `pods_secondary_range_name`, `services_secondary_range_name`, `private_service_access_*`, `router_name`, `nat_name`, `artifact_registry_repository_*`, `kms_key_ring_*`, `kms_key_data_id`, `kms_key_tokens_id`, `kms_key_ids`).
- **Dev environment (`deploy/terraform/envs/dev/`):** composes `../../modules/foundation`, `../../modules/data`, `../../modules/gke`, and `../../modules/gke/k8s` (wiring `module.gke.workload_service_account_emails` into `module.data.runtime_service_accounts` for per-secret Secret Manager IAM and `[module.data.blobs_bucket_name, module.data.plugins_bucket_name]` into `module.gke.storage_object_admin_buckets` with `grant_project_secret_accessor = false`) with a partial GCS remote backend (`backend "gcs" {}` configured via `backend.hcl` from `make cloud-init` or `-backend-config` flags; `D-009`), an ephemeral OAuth2 `provider "kubernetes"` backed by `data.google_client_config.default.access_token` (`D-020`, zero static keys), and pinned `hashicorp/google` (`~> 6.50.0`), `hashicorp/google-beta` (`~> 6.50.0`), `hashicorp/kubernetes` (`~> 2.38.0`), and `hashicorp/random` (`~> 3.9.0`) with multi-platform `.terraform.lock.hcl`.
- **Data plane module (`deploy/terraform/modules/data/`):**
  - **Cloud SQL Postgres 17 (`main.tf`):** `hugo-<env>-pg` (`POSTGRES_17`, `ENTERPRISE` edition, `cloudsql.iam_authentication = on`, `ZONAL` in non-prod / `REGIONAL` in `prod`, `deletion_protection` defaults to `true` in `prod` and `false` in non-prod), private IP only (`ipv4_enabled = false`, `ssl_mode = "ENCRYPTED_ONLY"`, `private_network = module.foundation.vpc_id`, waiting on `module.foundation.private_service_access_connection_id`), Point-in-Time Recovery (`point_in_time_recovery_enabled = true`, 7-day transaction log retention, 14 retained automated backups), CMEK (`encryption_key_name = module.foundation.kms_key_data_id` with `google_project_service_identity` for `sqladmin.googleapis.com` granted `roles/cloudkms.cryptoKeyEncrypterDecrypter`), database `hugo`, and built-in user `hugo` (`deletion_policy = "ABANDON"`). Variable validation and resource pre/postconditions reject `sql_ipv4_enabled = true` during `terraform validate` (`AC-2`).
  - **Memorystore Redis (`main.tf`):** `hugo-<env>-redis` (`REDIS_7_2`, `BASIC` in non-prod / `STANDARD_HA` in `prod`, `connect_mode = "PRIVATE_SERVICE_ACCESS"`, `authorized_network = module.foundation.vpc_id`, `auth_enabled = true`, `transit_encryption_mode = "SERVER_AUTHENTICATION"`).
  - **GCS buckets (`main.tf`):** `<project>-<env>-hugo-blobs`, `<project>-<env>-hugo-releases`, and `<project>-<env>-hugo-plugins` with `uniform_bucket_level_access = true`, `public_access_prevention = "enforced"`, object versioning enabled, CMEK (`module.foundation.kms_key_data_id` with Cloud Storage service agent granted `roles/cloudkms.cryptoKeyEncrypterDecrypter`), noncurrent-version deletion and 7-day incomplete multipart abort lifecycle rules, and `force_destroy` defaulting to `false` in `prod` / `true` in non-prod.
  - **Secret Manager (`secrets.tf`):** parses `scripts/secrets/manifest.yaml` via `yamldecode` filtering `contains(entry.envs, var.env)` to provision `google_secret_manager_secret` shells (`replication { auto {} }`) for every cloud secret in the environment (11 keys in `ci`/`dev`/`qa`/`uat`/`staging`/`prod`, excluding local-only and companion-only keys), and binds least-privilege per-secret `roles/secretmanager.secretAccessor` IAM via `runtime_service_accounts` (`D-013`).
  - **Outputs (`outputs.tf`):** exports Cloud SQL (`sql_instance_name`, `sql_connection_name`, `sql_private_ip`, `sql_database_name`, `sql_database_user`, sensitive `sql_user_password`), Redis (`redis_instance_id`, `redis_instance_name`, `redis_host`, `redis_port`, sensitive `redis_auth_string` and `redis_server_ca_certs`), buckets (`blobs_bucket_name`, `releases_bucket_name`, `plugins_bucket_name`, `bucket_names`, `bucket_urls`), and Secret Manager (`secret_ids`, `secret_names`, `secret_consumer_iam_members`) for `INF-DEPLOY` and `ready.json`.
- **Lint & commands (`make/cloud/tf.mk`, `.tflint.hcl`):**
  - `make tf-init ENV=<env>` / `make tf-plan ENV=<env>` / `make tf-apply ENV=<env>` impersonate `hugo-installer@<project>.iam.gserviceaccount.com` via `GOOGLE_IMPERSONATE_SERVICE_ACCOUNT`, export `TF_VAR_project_id` unconditionally from the validated `PROJECT` (resolved from `deploy/terraform/envs/<env>/backend.hcl` or explicit `PROJECT=`), auto-initialize with `-reconfigure` whenever `.terraform/terraform.tfstate` is absent or does not match the resolved GCS backend, resolve relative `TF_PLAN_OUT`/`TF_PLAN_FILE` paths against the caller's working directory, and keep all Make variables recipe-scoped.
  - `make kube ENV=<env>` runs `gcloud container clusters get-credentials hugo-<env>-gke --project <project> --region <region> --impersonate-service-account=hugo-installer@<project>.iam.gserviceaccount.com` with `USE_GKE_GCLOUD_AUTH_PLUGIN=True` and persists `CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT` directly in the active kubeconfig user's `exec.env` (`0600`, idempotent, zero static keys; optional `CLUSTER=`, `REGION=`, `KUBE_INTERNAL_IP=1`).
  - `.tflint.hcl` enables the bundled `terraform` `recommended` preset so `tflint --recursive` runs cleanly without external plugin downloads (`D-009`).

## Cloud GKE Autopilot and workload identities (`INF-TF-GKE`)

- **Cluster & IAM module (`deploy/terraform/modules/gke/`):**
  - Provisions regional GKE Autopilot cluster `hugo-<env>-gke` (`enable_autopilot = true`) on `foundation`'s private VPC/subnet (`private_cluster_config.enable_private_nodes = true`, `master_ipv4_cidr_block = "172.16.0.0/28"`), `release_channel = "REGULAR"`, `gateway_api_config = "CHANNEL_STANDARD"`, and Workload Identity pool `<project>.svc.id.goog`.
  - Creates a dedicated least-privilege node service account (`hugo-<env>-gke-nodes` with `roles/container.defaultNodeServiceAccount` and Artifact Registry `roles/artifactregistry.reader` on `hugo`) wired to `cluster_autoscaling.auto_provisioning_defaults.service_account`.
  - Creates 6 dedicated deployment Google service accounts (`hugo-<env>-{api,hub,scheduler,worker,bifrost,otel}`), binds `roles/iam.workloadIdentityUser` to each KSA (`hugo/hugo-cloud-{api,hub,scheduler,worker}`, `hugo/hugo-bifrost`, `hugo-system/hugo-otel-collector`), and grants least-privilege roles matching the table above: `api`/`scheduler`/`worker` get `roles/cloudsql.client`, `roles/secretmanager.secretAccessor` (toggleable via `grant_project_secret_accessor` when `INF-TF-DATA` binds per-secret IAM), key-scoped `roles/cloudkms.cryptoKeyEncrypterDecrypter` on `data`/`tokens`, and bucket-scoped `roles/storage.objectAdmin` on `var.storage_object_admin_buckets` (`blobs`/`plugins`); `hub` gets `roles/redis.viewer`, `roles/redis.dbConnectionUser`, `roles/secretmanager.secretAccessor`; `bifrost` gets `roles/aiplatform.user`, `roles/secretmanager.secretAccessor`; `otel` gets `roles/monitoring.metricWriter`, `roles/cloudtrace.agent`, `roles/logging.logWriter`.
  - Enforces policy checks (`AC-2`) via variable validation and lifecycle `precondition` blocks rejecting `"default"` or any `*-compute@developer.gserviceaccount.com` service account for nodes or workloads, and forbids static `google_service_account_key` resources.
- **Kubernetes bootstrap submodule (`deploy/terraform/modules/gke/k8s/`, `D-020`):**
  - Provisions Kubernetes namespaces `hugo` and `hugo-system` (`kubernetes_namespace_v1`) and the 6 Kubernetes `ServiceAccount`s (`kubernetes_service_account_v1`) annotated with `iam.gke.io/gcp-service-account`, anchored to `module.gke.cluster_id` via `terraform_data.cluster` (`depends_on` + `replace_triggered_by`) for safe `terraform destroy` ordering and cluster `ForceNew` replacement, inheriting the root environment's ephemeral OAuth2 `provider "kubernetes"`.
