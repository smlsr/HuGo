# ADR-002: GKE Autopilot for the HUGO Cloud Runtime

- **Status:** Accepted
- **Date:** 2026-04-01
- **Spec references:** [`docs/spec/INFRA.md`](../spec/INFRA.md), [`docs/spec/CICD.md`](../spec/CICD.md), [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md)

## Context

HUGO Cloud runs four Go service roles (`hugo-cloud-api`, `hugo-cloud-hub`, `hugo-cloud-scheduler`, `hugo-cloud-worker`), the React SPA (`hugo-web`), the Bifrost LLM gateway (`hugo-bifrost`), and the OpenTelemetry Collector (`hugo-otel-collector`). Requirements include 24-hour stateful WebSocket tunnels on `/api/v1/tunnel` with sticky routing, private-IP Cloud SQL Postgres 17 and Memorystore Redis access, least-privilege per-workload GCP IAM with zero static service-account keys, and digest-pinned Helm deployments with automatic rollback.

## Decision

Standardize cloud environments (`ci`, `dev`, `qa`, `uat`, `staging`, `prod`) on **regional GKE Autopilot** (`deploy/terraform/modules/gke/`) paired with **GKE Gateway API** (`gke-l7-global-external-managed`), **Private Service Access** Cloud SQL Postgres 17 (`ipv4_enabled = false`) and Memorystore Redis 7.2, **Workload Identity Federation**, and one umbrella Helm chart (`deploy/helm/hugo/`).

Key invariants:

1. **Least-privilege Workload Identity:** Six dedicated Google service accounts (`hugo-<env>-{api,hub,scheduler,worker,bifrost,otel}`) bind via `roles/iam.workloadIdentityUser` to dedicated Kubernetes service accounts in `hugo` and `hugo-system`. Default Compute Engine service accounts and static `google_service_account_key` resources are forbidden by Terraform validation.
2. **Scoped secret access:** Each workload receives `roles/secretmanager.secretAccessor` only on secrets whose `consumers` list in `scripts/secrets/manifest.yaml` names that role (for example, `hugo-bifrost` never receives `DATABASE_URL` or `SESSION_SIGNING_KEY`, and `hugo-otel` receives no application secrets).
3. **Long-lived tunnel support:** `deploy/helm/hugo/templates/routes.yaml` attaches `GCPBackendPolicy` `hugo-cloud-hub-policy` (`timeoutSec: 86400`, `GENERATED_COOKIE` session affinity) to `/api/v1/tunnel` and `HealthCheckPolicy` probes to `/healthz`.
4. **Immutable digest promotion:** `make images PUSH=1` builds once per commit and records `@sha256:` digests in `release.json`. `make deploy ENV=<env> REL=<rel>` renders secret-free Helm values (`scripts/cloud/values.sh`), runs `helm upgrade --install --wait`, verifies `/api/v1/healthz?all=true` tier-parity and cloud smoke, and rolls back automatically on failure.

## Consequences

- **Positive:** Zero node-pool patching overhead, enforced non-root security posture, native Gateway API TLS/Certificate Manager automation, and clean separation between `hugo` workloads and `hugo-system` telemetry.
- **Positive:** Ephemeral `ci` environments can be stood up and torn down turnkey via `make cloud-up ENV=ci` and `make cloud-down ENV=ci` (exercised by `tests/drills/install.sh`).
- **Trade-off:** Autopilot enforces container security and resource constraints (such as `readOnlyRootFilesystem: true` and strict pod requests), requiring explicit `emptyDir` mounts and distroless `--healthcheck` binaries.
