# CONFIG KEYS

Precedence: flag > environment > `config/<env>.env` > default. Secrets come only through `ports.Secrets` (`scripts/secrets/manifest.yaml`). Per-account settings live in the database, not here.

| Key | Default | Scope | Secret |
| --- | --- | --- | --- |
| `HUGO_ENV` | `local` | all | no |
| `HUGO_BASE_URL` | `https://hugo.localtest.me` | all | no |
| `DATABASE_URL` | compose Postgres | cloud | yes |
| `REDIS_URL` | compose Redis | cloud | yes |
| `BLOBS_BUCKET`, `RELEASES_BUCKET`, `PLUGINS_BUCKET` | local fake-gcs buckets | cloud | no |
| `KMS_KEY_DATA`, `KMS_KEY_TOKENS` | local static keys | cloud | yes (local only) |
| `SESSION_SIGNING_KEY` | generated | cloud | yes |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://hugo-otel-collector:4317` | all | no |
| `health.public_detail` | `true` (dev, qa, staging, uat), `false` (prod) | cloud | no |
| `fleet.endpoints` | internal service names (JSON service → base URL) | cloud | no |
| `BUILD_NUMBER`, `COMMIT_HASH`, `RELEASE_SHA`, `BUILD_DATE` | build env only (VERSIONING.md) | build | no |
| `inference.bifrost_url` | `http://hugo-bifrost:8080` | cloud | no |
| `inference.vk_header` | `x-bf-vk` (confirm per Bifrost version) | cloud | no |
| `BIFROST_ADMIN_KEY` | generated | cloud | yes |
| `engine.acp.<provider>.enabled` | `false` | bot | no |
| `SEED_DEMO` | `1` in local and dev, else `0` | cloud | no |
| `HUGO_BOX_TOKEN`, `HUGO_COMPUTER_ID`, `HUGO_COMPANION_LINK` | set at companion create | companion | yes |
| `FLY_API_TOKEN`, `E2B_API_KEY` | none (fakes locally) | cloud / bot | yes |
| `BILLING_WEBHOOK_SECRET`, `MAIL_INBOUND_SECRET` | generated locally | cloud | yes |
| `APNS_KEY`, `FCM_CREDENTIALS`, `WEBPUSH_VAPID_PRIVATE` | none (fake push locally) | cloud | yes |
| `HUGO_SKIP_CI` | unset | dev | no |
| `HUGO_MODULE`, `HUGO_REPO`, `HUGO_IMPORT_NS` | pack tools only | tools | no |

Bot config file `~/.hugo/config.json`: `cloud_url`, `engines{}` (instances with secret refs), `data_dir`, `telemetry` on/off.

## Local env template (`config/local.env.example`)

`config/local.env.example` lists every key above with local defaults. On `make up`, if `config/local.env` is absent, `deploy/compose/core/preflight.sh ensure-env` renders `config/local.env` (`0600`) replacing each `__GENERATE_HEX32__` placeholder (`KMS_KEY_DATA`, `KMS_KEY_TOKENS`, `SESSION_SIGNING_KEY`, `BIFROST_ADMIN_KEY`, `BILLING_WEBHOOK_SECRET`, `MAIL_INBOUND_SECRET`) with a fresh random 32-byte hex secret without printing values.

Per `D-006`, dotted keys in the table above map to POSIX/Compose-compatible `UPPER_SNAKE_CASE` environment variable names in `config/<env>.env` (`health.public_detail` -> `HEALTH_PUBLIC_DETAIL`, `fleet.endpoints` -> `FLEET_ENDPOINTS`, `inference.bifrost_url` -> `INFERENCE_BIFROST_URL`, `inference.vk_header` -> `INFERENCE_VK_HEADER`, `engine.acp.<provider>.enabled` -> `ENGINE_ACP_<PROVIDER>_ENABLED`). Build-only keys (`BUILD_NUMBER`, `COMMIT_HASH`, `RELEASE_SHA`, `BUILD_DATE`) and `HUGO_SKIP_CI` remain commented in `config/local.env.example` so sourcing never shadows build metadata or skips CI.
