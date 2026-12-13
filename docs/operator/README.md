# HUGO Operator Handbook

This handbook covers running, verifying, upgrading, troubleshooting, and drilling HUGO across local Docker Compose (`ENV=local`) and GCP GKE Autopilot environments (`ci`, `dev`, `qa`, `uat`, `staging`, `prod`).

For incident playbooks, jump directly to [Operational Runbooks](../runbooks/README.md). For architecture and the complete `make` catalog, see the [Technical Reference](../technical/README.md).

## 1. Environment Topology

| Layer | Local (`ENV=local`) | Cloud (`ci`, `dev`, `qa`, `uat`, `staging`, `prod`) |
| --- | --- | --- |
| Edge / Ingress | Caddy (`https://hugo.localtest.me`, port `443`) | GKE Gateway (`gke-l7-global-external-managed`), Cloud DNS, Certificate Manager (`app.<zone>`, `api.<zone>`, `otlp.<zone>`) |
| Control Plane | `hugo-cloud-{api,hub,scheduler,worker}` on `hugo_default` | GKE Autopilot Deployment set (`hugo` namespace, Workload Identity) |
| Web UI | `hugo-web` (`nginx:1.27-alpine`, `:8080`) | `hugo-web` Deployment (`app.<zone>/`) |
| LLM Gateway | `hugo-bifrost` + `hugo-healthshim` (internal `:8080`, backed by `hugo-fakes`) | `hugo-bifrost` + `hugo-healthshim` (Vertex AI ADC / platform providers) |
| Telemetry | `hugo-otel-collector` + `hugo-healthshim` (`.local/otel/*.jsonl`) | `hugo-system/hugo-otel-collector` → Cloud Monitoring / Trace / Logging |
| Data Plane | Postgres 17, Redis 7, `fake-gcs-server`, Mailpit | Cloud SQL Postgres 17 (private IP, PITR, CMEK), Memorystore Redis 7.2 (TLS+AUTH), GCS (`blobs`, `releases`, `plugins`) |
| Secrets | `config/local.env` (`scripts/secrets/bootstrap.sh`) | GCP Secret Manager (`scripts/secrets/manifest.yaml`, per-consumer IAM) |
| Non-Prod Fakes | `hugo-fakes` (`/fake/*`, `/_shim/fakes/healthz`) | Disabled in `prod` (`fakes are disabled in prod`) |

## 2. Turnkey Lifecycle Commands

### Local Stack

```bash
make up                  # Start Compose stack idempotently + wait for healthy containers
make seed                # Load idempotent demo seed manifests (acme, atlas, owner@acme.test)
make ready               # Run all scripts/ready.d/*.sh checks -> ready.json
make doctor              # Diagnose tool versions, failing ready checks, needs_terms models
make verify-smoke        # Run smoke verification across all 11 seeded personas
make verify-otel         # Assert OTel metrics/traces match docs/spec/OBSERVABILITY.md
make verify-clean-logs   # Assert 0 unexpected WARN/ERROR logs across stack + OTel files
make down                # Stop stack (add VOLUMES=1 to remove data volumes)
```

### Cloud Environments (GCP / GKE Autopilot)

All cloud commands impersonate `hugo-installer@<project>.iam.gserviceaccount.com` (zero static JSON keys; skipped automatically under WIF when already running as the target SA):

```bash
make cloud-init ENV=dev PROJECT=<gcp-project>
make cloud-up ENV=dev PROJECT=<gcp-project>
make ready ENV=dev
make deploy ENV=dev REL=<build|hash|version|latest>
make rollback ENV=dev
make cloud-seed ENV=dev
make cloud-down ENV=ci PROJECT=<gcp-project>
```

Never deploy directly from a feature ticket PR. Build images once (`make images PUSH=1`), then promote digests across environments with `make deploy ENV=<env> REL=<rel>`.

## 3. Fleet Health, Build Versions & Drift Management

Every HUGO process stamps the single 5-part version (`Major.Minor.Rel.Build.Hash`, from root `VERSION` via `scripts/buildinfo.sh`) into:

- `GET /healthz` and `GET /api/v1/healthz` (`X-Hugo-Version`, `X-Hugo-Commit`, `Cache-Control: no-store`)
- `GET /api/v1/healthz?all=true` (fleet parity report: `allUp`, `allVersionMatch`, per-service `versionMatch`; heartbeat-only `hugod` devices excluded from probed rollup per `D-V6`)
- `GET /api/v1/public/platform-status` (unauthenticated status feed)
- OTel `service.version` resource attribute and `hugo.fleet.version_match` gauge (`1` match, `0` drift; Cloud Monitoring alert `HUGO (<env>) Fleet Version Drift` fires after 15 minutes outside an upgrade window)
- `S21 System Health & Build Versions` (`/health`) and every screen's `ui-version` footer (polling every 5 minutes and offering `ui-version-update` reload on drift)

## 4. Platform Admin Control Plane (`S39`–`S43`, `S29`)

Platform operators and Platform Admins manage live runtime settings without SSH or manual Kubernetes edits:

| Screen | Route | Capabilities |
| --- | --- | --- |
| `S29 Operator console` | `/operator` | Fleet diagnostics, plan definitions, entitlement overrides, versioned `price_list` rate cards |
| `S39 Platform maintenance` | `/admin/platform/maintenance` | Maintenance mode toggle, drain/quiesce, cache reconciliation, fleet refresh |
| `S40 Platform Admins` | `/admin/platform/admins` | Promote/revoke Platform Admins with last-active-admin protection and audit log |
| `S41 Platform secrets` | `/admin/platform/secrets` | Write-only create/rotate/revoke platform secrets (isolated from tenant BYOK vaults) |
| `S42 Platform OTel` | `/admin/platform/otel` | Edit, validate, hot-reload (`SIGHUP`), or supervised-restart the OTel Collector with `/healthz` verification |
| `S43 Platform Bifrost` | `/admin/platform/bifrost` | Inspect pools/circuit breakers, toggle `google_vertex` ↔ `google_ai_studio`, rotate/test upstream keys, reload/restart Bifrost |

## 5. Force-Update Gate (`F23`, `CR-009`)

Operators can enforce minimum client versions across `macos`, `windows`, `linux`, `ios`, `android`, `web`, and `hugod` at runtime via `PUT /api/v1/admin/client-version-policies/{platform}` without rebuilding binaries. Outdated clients receive HTTP `426` (`HUGO_FORCE_UPDATE_REQUIRED`) and WS close `4426` while `/healthz`, `/api/v1/healthz`, `/api/v1/client/version-policy`, `/api/v1/auth/logout`, and `/api/v1/admin/client-version-policies/*` remain exempt. See [Runbook: Force-Update Version Gate](../runbooks/force-update-gate.md).

## 6. Automated Operational & Deploy Drills

Run operational drills regularly in dry-run (CI-safe) or live mode:

| Drill | Command | What It Verifies |
| --- | --- | --- |
| Clean-slate cloud install | `bash tests/drills/install.sh --env ci --dry-run` (or `make test FACET=install ENV=ci`) | `cloud-up` → `ready` → `verify-smoke` → `cloud-down` with zero manual steps |
| Single-service version drift | `bash tests/drills/drift.sh --dry-run` | `DRIFT` row (`health-row-<svc>`), `allVersionMatch: false`, `hugo.fleet.version_match = 0`, UI reload banner, and restore |
| Readiness-failure auto-rollback | `bash tests/drills/rollback.sh --dry-run --env ci` | Failing deploy auto-rolls back and reports both failed and previous 5-part versions |
| Force-Update `426` / WS `4426` | `bash scripts/drills/force_update.sh --dry-run` | Runtime policy raise, HTTP `426`, WS `4426`, exempt `200` routes, upgraded client reconnect, and restore |
| Backup & restore | `bash scripts/drills/backup_restore.sh --mode sqlite` | Snapshot, destructive mutation, restore, schema parity, and SHA-256 audit hash-chain continuity |
| Migration rollback & expand-only | `bash scripts/drills/migration_rollback.sh --mode sqlite` | Expand-only SQL audit across `db/migrations/`, N-1 compatibility, `ErrSchemaNewer` refusal, failed-tx recovery |
| Secret rotation | `bash scripts/drills/secret_rotation.sh --mode local` | Manifest audit, dual-key `v1` → `v2,v1` overlap, DEK rewrap, `v1` retirement, zero plaintext leakage |
| Upgrade parity | `bash scripts/drills/upgrade.sh --dry-run --env ci` | Digest resolution (`resolve.sh`), fleet parity (`/api/v1/healthz?all=true`), automatic rollback on failure |

Execute the Go `-race` drill verification suite locally:

```bash
go test -race ./tests/drills/...
```

## 7. Incident Runbooks

- [Deploy a Release](../runbooks/deploy.md)
- [Rollback a Release](../runbooks/rollback.md)
- [Failover](../runbooks/failover.md)
- [Restore from Backup](../runbooks/restore-from-backup.md)
- [Rotate Keys and Secrets](../runbooks/rotate-keys.md)
- [Revoke a Plugin](../runbooks/revoke-plugin.md)
- [Inference Outage](../runbooks/inference-outage.md)
- [Browser MCP BYOK & Corporate VPN](../runbooks/browser-mcp-byok-vpn.md)
- [Force-Update Version Gate](../runbooks/force-update-gate.md)
