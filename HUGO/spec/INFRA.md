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
| `hugo-otel-collector` (+shim) | 4317, 4318 | `/otlp/` and `/_shim/otel/healthz` | `otlp.<zone>/` | shim `/healthz` |
| `hugo-fakes` (non-prod) | 8080 | `/fake/` | dev and ci only | `/healthz` |
| `hugod` | 127.0.0.1:7717 + socket | container in the stack | on devices and companions | `/healthz` |
| `hugo-boxd` | 7718 | per companion | per companion | `/healthz` |
| Postgres / Redis / object store / mail | 5432 / 6379 / 4443 / 8025 | internal | Cloud SQL / Memorystore / GCS / provider | probes |

GCP services enabled by Terraform: `compute`, `container`, `sqladmin`, `redis`, `servicenetworking`, `secretmanager`, `cloudkms`, `artifactregistry`, `dns`, `certificatemanager`, `aiplatform`, `monitoring`, `logging`, `cloudtrace`, `iam`, `iamcredentials`, `sts`, `storage`.

Workload identities (least privilege): api (Cloud SQL client, Secret accessor, Storage object admin on `blobs`/`plugins`, KMS encrypt/decrypt), hub (Secret accessor, Redis), scheduler and worker (as api), bifrost (`aiplatform.user`, Secret accessor), otel (`monitoring.metricWriter`, `cloudtrace.agent`, `logging.logWriter`).

## Reachability matrix (each row is one check in `ready.json`)

| id | From | To | Expect |
| --- | --- | --- | --- |
| `ingress` | outside | `/_ready/ingress` | 200 |
| `web` | outside | `/` | 200 HTML with `ui-version` |
| `web-health-page` | outside | `/health` | 200 |
| `api-healthz` | outside | `/api/v1/healthz` | 200, `X-Hugo-Version` |
| `api-fleet` | outside | `/api/v1/healthz?all=true` | 200, `allUp`, `allVersionMatch` |
| `api-planned` | outside | `/api/v1/bots` (no session) | 401 |
| `tunnel` | outside | WebSocket upgrade on `/api/v1/tunnel` | 101 then close 4401 without a device signature |
| `scim` | outside | `/scim/v2/Users` (no token) | 401 |
| `otlp` | outside | `POST /otlp/v1/traces` empty batch | 200 |
| `fakes` (non-prod) | outside | `/fake/idp/.well-known/openid-configuration` | 200 |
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
