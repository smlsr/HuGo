# INSTALL — turnkey, no hand steps

## Modes

| Mode | Command | What it builds |
| --- | --- | --- |
| Local | `make up && make seed` | Docker Compose: Postgres, Redis, fake-gcs, mailpit, Caddy ingress on `https://hugo.localtest.me`, hugo-cloud (4 roles), hugod, hugo-web, Bifrost + fake LLM, OTel collector, hugo-fakes, one Docker companion |
| Cloud | `make cloud-up ENV=<env>` | Terraform (foundation, data, gke, edge, vertex, observability) → secrets → Vertex model enablement → Bifrost config → Helm deploy of latest release → seed (dev only) → ready |
| Desktop | Flutter app bundle | App + `hugod` sidecar, signed, self-updating |
| Companion | Created from the app or API | Computer image on Docker, Fly or E2B |

Every target is idempotent, fails fast with an actionable message, and runs from scratch in CI (`slow-install.yml`).

## The one command a person runs for GCP

```bash
install/gcp/bootstrap.sh --project <PROJECT_ID> --region us-central1 --repo <owner>/<repo>
```

It creates service account `hugo-installer`, grants the roles in `install/gcp/roles.txt`, creates the versioned Terraform state bucket `<project>-hugo-tfstate`, lets the caller impersonate the installer (supporting both `user:` and `serviceAccount:` principals), and sets up Workload Identity Federation for the GitHub repo (default `smlsr/HuGo` in `make cloud-init` per D-001; undeletes soft-deleted WIF pools/providers and reconciles `attributeCondition` on `--repo` drift). Every step is idempotent: a second run reports every resource as existing (`exists:`) with zero mutations, `--dry-run` prints every `gcloud` command without calling `gcloud`, and auth/permission refusals redact caller emails and stop at the first IAM grant naming `resourcemanager.projects.setIamPolicy`. The equivalent raw commands:

```bash
P=<PROJECT_ID>; SA=hugo-installer@$P.iam.gserviceaccount.com
gcloud services enable --project $P serviceusage.googleapis.com cloudresourcemanager.googleapis.com iam.googleapis.com iamcredentials.googleapis.com sts.googleapis.com storage.googleapis.com
gcloud iam service-accounts create hugo-installer --project $P --display-name "HUGO installer"
for r in $(cat install/gcp/roles.txt); do gcloud projects add-iam-policy-binding $P --member serviceAccount:$SA --role $r --condition=None --quiet; done
gcloud storage buckets create gs://$P-hugo-tfstate --project $P --location us-central1 --uniform-bucket-level-access
gcloud storage buckets update gs://$P-hugo-tfstate --versioning
gcloud iam service-accounts add-iam-policy-binding $SA --project $P --member user:$(gcloud config get-value account) --role roles/iam.serviceAccountTokenCreator
```

Then: `make cloud-init PROJECT=$P REGION=us-central1` (implemented in `make/cloud/init.mk`; accepts optional `ENV=dev`, `REPO=smlsr/HuGo`, `DRY_RUN=0|1`) runs `install/gcp/bootstrap.sh` and writes `deploy/terraform/envs/<env>/backend.hcl` (`bucket`, `prefix`, `impersonate_service_account`), followed by `make tf-init ENV=dev` / `make tf-plan ENV=dev` / `make tf-apply ENV=dev` (`make/cloud/tf.mk`, impersonating `hugo-installer@$P.iam.gserviceaccount.com` via `GOOGLE_IMPERSONATE_SERVICE_ACCOUNT`, provisioning `modules/foundation`, `modules/data` — private Cloud SQL Postgres 17, Memorystore Redis 7.x, CMEK-encrypted `blobs`/`releases`/`plugins` GCS buckets, and manifest-driven Secret Manager shells — `modules/gke` + `modules/gke/k8s` — private GKE Autopilot cluster, namespaces, and least-privilege Workload Identity GSAs/KSAs — and `modules/edge` — global static IP, Cloud DNS zone/`A` records for `app.`/`api.`/`otlp.`, and Certificate Manager DNS authorizations/certificate/map), `make kube ENV=dev` (configures `kubectl` credentials via `gcloud container clusters get-credentials` impersonating `hugo-installer@$P.iam.gserviceaccount.com` with `USE_GKE_GCLOUD_AUTH_PLUGIN=True` and persisted `user.exec.env` impersonation, zero static keys), `make helm-values ENV=dev RELEASE=dist/release.json` (`scripts/cloud/values.sh`, rendering secret-free, digest-pinned `values.<env>.yaml` from Terraform outputs and `release.json` and validating against `deploy/helm/hugo/values.schema.json` + `kubeconform -strict -ignore-missing-schemas`), and `make cloud-up ENV=dev`. No console steps. No service-account keys (impersonation and Workload Identity only).

Installer roles: see `install/gcp/roles.txt` (service usage, project IAM, service accounts, workload identity pools, compute network/security/load balancer, GKE, Cloud SQL, Redis, Storage, Secret Manager, Artifact Registry, DNS, KMS, Certificate Manager, service networking, Vertex AI, Monitoring, Logging, Trace).

## Vertex AI

`make cloud-up` (and standalone `make vertex ENV=<env>` / `make vertex-models ENV=<env>` / `make bifrost-render ENV=<env>` in `make/cloud/vertex.mk`) enables `aiplatform.googleapis.com` and binds `roles/aiplatform.user` on the Vertex resource project plus `roles/serviceusage.serviceUsageConsumer` on the quota project via `deploy/terraform/modules/vertex/` (wired into `deploy/terraform/envs/dev/` with opt-in `constraints/vertexai.allowedModels` org policy toggle `manage_org_policy = false` by default; `D-027`), runs `scripts/cloud/vertex_models.sh` (lists publisher models per region, marks managed proprietary serverless Google models `enabled` while excluding open-weight/deployment-only entries, checks/accepts partner models via project-level `modelGardenEula:check` / `:accept`, writes `vertex-models.json`), renders `deploy/bifrost/config.tmpl.json` via `scripts/cloud/bifrost_render.sh` into Bifrost `v2.9.0`'s `vertex` provider (Workload Identity ADC, zero static keys, `<publisher>/<model>` prefixes + aliases for OpenAI-compatible MaaS publishers, regional key weights, and valid top-level CEL governance routing rules with fallbacks) for every `enabled` model, and runs modality-aware readiness probes per enabled model family (`scripts/ready.d/60-vertex.sh`: `/v1/chat/completions` with `max_tokens: 1` for chat families, `/v1/embeddings` for embeddings, and `GET /v1/models` catalog checks for non-chat media families `imagen`/`veo`/`chirp`, skipped cleanly when `ENV=local`, failing naming `roles/aiplatform.user` when the Bifrost GSA lacks it). Partner models whose terms need a one-time acceptance that the API refuses are recorded as `needs_terms` with the exact GCP Console Model Garden URL (`console_url`); the install continues and `make doctor` lists them.

## Doctor

`make doctor` checks tool versions (go 1.26.12, node, pnpm, flutter, docker, terraform, helm, gcloud, kubectl), prints `ready.json` failures with the fix command, lists `needs_terms` models and unsigned artifacts.
