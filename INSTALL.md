# Install HuGo

Every step below is a script or a `make` target; nothing is clicked in a console except at your DNS provider and the Google OAuth client screen, which HuGo does not control. The reference for each target is [`docs/spec/INSTALL.md`](docs/spec/INSTALL.md) and [`docs/spec/INFRA.md`](docs/spec/INFRA.md); domain and credential decisions are `CR-019` / `D-078` in [`docs/spec/`](docs/spec/).

- [1. Local stack](#1-local-stack)
- [2. Google Cloud: one-time bootstrap](#2-google-cloud-one-time-bootstrap)
- [3. Get the public IP and publish the DNS record](#3-get-the-public-ip-and-publish-the-dns-record)
- [4. Sign-in credentials](#4-sign-in-credentials)
- [5. Stand up the environment](#5-stand-up-the-environment)
- [6. Deploy releases](#6-deploy-releases)
- [7. Change the site domain](#7-change-the-site-domain)
- [8. Operators and admins](#8-operators-and-admins)
- [9. Tear down](#9-tear-down)
- [10. Troubleshooting](#10-troubleshooting)

## 1. Local stack

```bash
make up && make seed && make verify
```

Open `https://hugo.localtest.me` and sign in as `owner@acme.test` through the fake IdP (personas: [`docs/spec/SEED.md`](docs/spec/SEED.md)). `make ready` re-runs the reachability checks and `make doctor` explains any failure. The local hostname is fixed; `SITE_DOMAIN` only applies to cloud environments.

## 2. Google Cloud: one-time bootstrap

Tools: `gcloud`, `terraform` (latest 1.x), `helm`, `kubectl` with `gke-gcloud-auth-plugin`, `python3`. Sign in with `gcloud auth login` and `gcloud auth application-default login` as a project owner, then:

```bash
make cloud-init PROJECT=hugo-517401 REGION=us-central1
```

This creates the `hugo-installer` service account, the Terraform state bucket `hugo-517401-hugo-tfstate`, GitHub Workload Identity Federation and `deploy/terraform/envs/dev/backend.hcl`. It is idempotent; a second run changes nothing. No service-account keys are created.

## 3. Get the public IP and publish the DNS record

The public site hostname is one variable, `SITE_DOMAIN`, defaulting to `hugoai.smldev.net`. DNS stays with your provider: HuGo needs exactly one `A` record and no Cloud DNS zone.

Reserve the static IPv4 address `hugo-dev-edge-ip` and print the record, from your machine:

```bash
make cloud-ip ENV=dev PROJECT=hugo-517401 SITE_DOMAIN=hugoai.smldev.net OPERATOR_EMAIL=you@example.com
```

or from GitHub Actions with the `GCP_SA` repository secret (Actions → **edge-ip** → Run workflow, or):

```bash
gh workflow run edge-ip.yml -f env=dev -f site_domain=hugoai.smldev.net -f operator_email=you@example.com
```

Both print, and the workflow writes to its job summary:

```text
EDGE_IP=<ip>
DNS_RECORD=A hugoai.smldev.net <ip> 300
```

Create that record at your DNS provider: name `hugoai.smldev.net`, type `A`, value `<ip>`, TTL `300`. For `dev` in `hugo-517401`, the permanent reserved address is **`34.160.60.200`**, pinned in `deploy/terraform/envs/dev/dev.tfvars` (`edge_manage_static_ip = false`, `edge_expected_static_ip = "34.160.60.200"`). Because Terraform consumes `hugo-dev-edge-ip` as a read-only data source (backed by remote GCS state `gs://<project>-hugo-tfstate`), the IP **never reprovisions or changes** across `make deploy`, `make set-domain`, `make cloud-down`, `terraform destroy`, or full cluster re-creates (`make cloud-up`). Re-running `make cloud-ip` or the `edge-ip` workflow is safe, preserves any custom `site_domain` already saved in `hugo-dev-bootstrap-operator` when `SITE_DOMAIN` is omitted, and prints the same IP.

The TLS certificate is Google-managed and is authorized by the load balancer, so it becomes `ACTIVE` only after the name resolves to this IP (usually 15–60 minutes after DNS propagates).

## 4. Sign-in credentials

HuGo has no passwords. People sign in with Google (or an enterprise IdP) through OIDC, so the only credential to set up is a Google OAuth client:

1. In the Google Cloud console for `hugo-517401`, create an OAuth client of type **Web application** with:
   - Authorized JavaScript origin: `https://hugoai.smldev.net`
   - Authorized redirect URI: `https://hugoai.smldev.net/api/v1/auth/sso/callback`
2. Populate the IAM-bound Secret Manager secret **`hugo-google-oidc-client-secret`** (`scripts/secrets/manifest.yaml` key `HUGO_GOOGLE_OIDC_CLIENT_SECRET`, which Terraform `modules/data` creates in step 5 with `roles/secretmanager.secretAccessor` granted specifically to `hugo-cloud-api` — `gke_grant_project_secret_accessor` defaults to `false`). Either export `HUGO_GOOGLE_OIDC_CLIENT_SECRET` before running step 5 (`scripts/secrets/bootstrap.sh` writes the initial version right after Terraform creates the secret shell), or add it after step 5 creates the shell (value read from stdin and never echoed):

   ```bash
   gcloud secrets versions add hugo-google-oidc-client-secret --data-file=- --project=hugo-517401
   ```

3. Read back the non-secret operator/CI bootstrap record at any time via `gcloud` (`hugo-dev-bootstrap-operator` is an operator/CI record only and is not read by `hugo-cloud-api`):

   ```bash
   gcloud secrets versions access latest --secret=hugo-dev-bootstrap-operator --project=hugo-517401
   ```

   It holds the site domain, edge IP, redirect URI, JavaScript origin, the IAM-bound OIDC secret name (`hugo-google-oidc-client-secret`), and the bootstrap operator e-mail from `OPERATOR_EMAIL`.

## 5. Stand up the environment

```bash
make cloud-up ENV=dev PROJECT=hugo-517401 SITE_DOMAIN=hugoai.smldev.net
```

This runs Terraform (network, GKE, Cloud SQL, Redis, buckets, Vertex AI, manifest-driven Secret Manager shells + `hugo-cloud-api` IAM grants including `hugo-google-oidc-client-secret`, and the edge load balancer with the certificate, the certificate map and the Cloud Armor policy `hugo-dev-edge-armor`), adopts the IP from step 3, loads secrets, deploys the latest release with Helm, and runs the readiness checks. Because a non-local `SITE_DOMAIN` is configured, `make cloud-up ENV=dev` defaults to `CLOUD_SEED=0` (skipping automatic `make cloud-seed ENV=dev`) so `seed/manifests/281-google-oidc-preset.yaml` (`https://hugo.localtest.me/fake/idp/google`) is not inserted or re-applied over cloud Google OIDC settings; pass `CLOUD_SEED=1` or run `make cloud-seed ENV=dev` explicitly only when you want local-fixture dev seed data. The domain is stored in Terraform state, so later `make cloud-up`, `make tf-plan` and `make tf-apply` runs keep it without `SITE_DOMAIN` (and keep skipping automatic `cloud-seed`). If DNS has not propagated or the Google-managed TLS certificate is still `PROVISIONING`, pass `SKIP_PUBLIC_SMOKE=1 SKIP_READY=1` so `deploy.sh` verifies in-cluster `tier-parity` via `kubectl` proxy without rolling back, then run `make ready ENV=dev` once DNS and TLS are active.

Check it:

```bash
make ready ENV=dev
curl -sI https://hugoai.smldev.net/healthz
```

Terraform outputs for scripts and dashboards: `edge_public_ip`, `site_domain`, `public_base_url`, `required_dns_records` (`terraform -chdir=deploy/terraform/envs/dev output required_dns_records`).

## 6. Deploy releases

```bash
make deploy ENV=dev REL=<build number | short hash | 5-part version | latest>
```

Every deploy renders the public URL (`HUGO_BASE_URL`), the API URL, the portal URL, CORS origins, the app loopback origin and the OIDC callback from the site domain in one `helm upgrade`. Passing `SITE_DOMAIN=` is optional; a value that differs from the domain Terraform issued the certificate for stops the deploy (exit 2) and tells you to use `make set-domain`. Roll back with `make rollback ENV=dev`.

## 7. Change the site domain

The IP stays the same; only the name changes. For a new name `new.example.com`:

1. Publish `new.example.com  A  <ip>` at your DNS provider (`make cloud-ip ENV=dev PROJECT=hugo-517401 SITE_DOMAIN=new.example.com` prints it). Keep the old record until the new name serves traffic.
2. Add the new origin `https://new.example.com` and redirect URI `https://new.example.com/api/v1/auth/sso/callback` to the Google OAuth client.
3. Run one command:

   ```bash
   make set-domain ENV=dev PROJECT=hugo-517401 SITE_DOMAIN=new.example.com DNS_WAIT_SEC=1800
   ```

   It prints the static IP and DNS `A` record first, refreshes the bootstrap settings (preserving any existing `bootstrap_operator_email` when `OPERATOR_EMAIL` is unset), re-issues the certificate and load balancer hosts with Terraform, redeploys the release with the new URLs, CORS origins and OIDC callback using `SKIP_PUBLIC_SMOKE=1` (verifying in-cluster `tier-parity` via `kubectl` proxy so `deploy.sh` does not roll back while external DNS propagates and the Google-managed TLS certificate finishes `PROVISIONING`), then waits for DNS (when `DNS_WAIT_SEC` > 0) and runs `make ready`. The old name stops serving when the apply finishes and the new name serves once its certificate is `ACTIVE`, which needs the record from step 1; publishing it first keeps that gap to the certificate issuance time. Without `DNS_WAIT_SEC` it prints the `make ready ENV=dev` command to run later. `REL=<release>` pins the release it redeploys (default `latest`); `DRY_RUN=1` prints every step without running it.
4. Remove the old DNS record and the old OAuth redirect URI.

To split app, API or OTLP onto their own hostnames instead of one, add for example `edge_host_overrides = { api = "api.example.com" }` to `deploy/terraform/envs/dev/terraform.tfvars` and run `make cloud-up ENV=dev`; each extra host needs its own `A` record to the same IP (`required_dns_records` lists them) and its own OAuth origin if browsers use it.

## 8. Operators and admins

- **Platform Admin** is the `operator` role in the platform domain `*` (see [`docs/spec/AUTH-TENANCY.md`](docs/spec/AUTH-TENANCY.md) §2 and §10).
- **Local vs. cloud sign-in:** `hugo-fakes` (`/fake/idp` and `/fake/idp/google`, where seeded personas such as `operator@hugo.test` sign in) is **local-only** (`make up` on `https://hugo.localtest.me` and local/CI harnesses) and is not deployed on GKE. On cloud `ENV=dev` (`make cloud-up`), operators sign in via **Google OIDC** backed by the IAM-bound Secret Manager secret **`hugo-google-oidc-client-secret`** (`scripts/secrets/manifest.yaml` key `HUGO_GOOGLE_OIDC_CLIENT_SECRET`, referenced on `oidc_providers` as `gsm:hugo-google-oidc-client-secret` via GKE Workload Identity or `env:HUGO_GOOGLE_OIDC_CLIENT_SECRET` when env-injected) rather than `/fake/idp` (`operator@hugo.test`).
- **Configure the cloud Google `oidc_providers` row** (`oidc_providers` allows at most one globally enabled provider per `idp` slug and returns `409 conflict` on duplicates; `redirect_uris` must list **both** `https://<site_domain>/api/v1/auth/sso/callback` and the web landing URL `https://<site_domain>/` because the Web UI starts sign-in with `return_to=https://<site_domain>/` and `GET /api/v1/auth/sso/start` returns `422` if `return_to` is not listed verbatim — native/CLI `http://127.0.0.1` loopback handoff uses a separate loopback flow and does not belong in `redirect_uris`):
  - **Seeded dev/staging cluster (`make cloud-seed ENV=dev` or `CLOUD_SEED=1`):** update the seeded `google` row (`01J00000000000000000000281` from `seed/manifests/281-google-oidc-preset.yaml`, which already sets `provider_preset='google'` and `jit_provision=true`) in place via `PATCH /api/v1/oidc-providers/01J00000000000000000000281` (authenticated as the seeded tenant admin; `PATCH` replaces the full `redirect_uris` array while preserving `provider_preset` and `jit_provision`) with:
    - `issuer: "https://accounts.google.com"`
    - `client_id: "<your-google-oauth-client-id>"`
    - `redirect_uris: ["https://<site_domain>/api/v1/auth/sso/callback", "https://<site_domain>/"]`
    - `secret_ref: "gsm:hugo-google-oidc-client-secret"` (or `"env:HUGO_GOOGLE_OIDC_CLIENT_SECRET"` when env-injected)

    Subsequent `make cloud-up ENV=dev` runs with a non-local `SITE_DOMAIN` skip automatic `cloud-seed`, so they will not overwrite the row back to `hugo.localtest.me`.
  - **Fresh unseeded production/custom-domain cluster (`CLOUD_SEED=0`, the default when `SITE_DOMAIN` is non-local):** `POST /api/v1/oidc-providers` cannot bootstrap first sign-in because it requires an existing tenant admin (`oidc_provider:admin`) and `CreateOidcProvider` does not accept or persist `provider_preset`, `jit_provision`, `jit_default_plan_id`, or `allowed_email_domains` (leaving SQL defaults `provider_preset='custom'` and `jit_provision=false` from `db/migrations/0020_google_jit_oidc.sql`, which hides the Google login button and rejects new Google users with `401`). Until `G-055` automates first-run bootstrap, upsert the `free` plan, a parent `accounts` row (`oidc_providers.account_id` references `accounts(id)`), and the Google preset row in Postgres via `psql "$DATABASE_URL"` before first sign-in (replace `<your-google-oauth-client-id>` and `<site_domain>`, or use `'env:HUGO_GOOGLE_OIDC_CLIENT_SECRET'` if env-injected):

    ```sql
    INSERT INTO plans (id, name, entitlements)
    VALUES (
      'free',
      'Free',
      '{"max_bots":1,"max_companions":1,"max_always_on":0,"allowed_sizes":["small"],"allowed_providers":["docker","e2b"],"computer_hours_per_mo":10,"max_routines_per_bot":50,"inference_credit_usd":5}'::jsonb
    )
    ON CONFLICT (id) DO NOTHING;

    WITH acct AS (
      INSERT INTO accounts (id, name, slug, plan_id, created_at)
      VALUES ('01J00000000000000000000001', 'Platform', 'platform', 'free', now())
      ON CONFLICT (slug) DO UPDATE SET slug = EXCLUDED.slug
      RETURNING id
    )
    INSERT INTO oidc_providers (
      id, account_id, idp, issuer, client_id, secret_ref, redirect_uris,
      enabled, provider_preset, jit_provision, jit_default_plan_id, allowed_email_domains
    )
    SELECT
      '01J00000000000000000000002',
      acct.id,
      'google',
      'https://accounts.google.com',
      '<your-google-oauth-client-id>',
      'gsm:hugo-google-oidc-client-secret',
      '["https://<site_domain>/api/v1/auth/sso/callback","https://<site_domain>/"]'::jsonb,
      true,
      'google',
      true,
      'free',
      '[]'::jsonb
    FROM acct
    ON CONFLICT (id) DO UPDATE SET
      issuer = EXCLUDED.issuer,
      client_id = EXCLUDED.client_id,
      secret_ref = EXCLUDED.secret_ref,
      redirect_uris = EXCLUDED.redirect_uris,
      enabled = EXCLUDED.enabled,
      provider_preset = EXCLUDED.provider_preset,
      jit_provision = EXCLUDED.jit_provision,
      jit_default_plan_id = EXCLUDED.jit_default_plan_id,
      allowed_email_domains = EXCLUDED.allowed_email_domains;
    ```
- **First real admin:** `make cloud-ip OPERATOR_EMAIL=...` (or the workflow's `operator_email` input) records the bootstrap operator e-mail in the operator/CI Secret Manager record `hugo-<env>-bootstrap-operator` (read via `gcloud`, not by `hugo-cloud-api`; later runs without `OPERATOR_EMAIL`, including `make set-domain`, preserve the stored e-mail). Granting `operator` to that e-mail automatically on its first verified Google sign-in is not built yet; it is tracked as gap `G-055` in [`docs/spec/GAP-REPORT.md`](docs/spec/GAP-REPORT.md).
- **Add or remove admins:** a Platform Admin grants or revokes `operator` for another signed-in user through the Platform Admin console and API (`CAP-PLAT-ADMIN-STORE-API`); every change is authorized by Casbin and audited.
- **Rotate the Google client secret:** create a new secret on the OAuth client, then `gcloud secrets versions add hugo-google-oidc-client-secret --data-file=- --project=hugo-517401`, and disable the old version with `gcloud secrets versions disable <n> --secret=hugo-google-oidc-client-secret --project=hugo-517401`.

## 9. Tear down

```bash
make cloud-down ENV=dev PROJECT=hugo-517401
```

The Helm release and all Terraform resources are destroyed **except** the permanent static IP (`hugo-dev-edge-ip`, read via a Terraform data source and detached if present in legacy state), which is kept so your DNS record stays valid across teardowns and re-creates (`make cloud-up`). Add `DESTROY_EDGE_IP=true` (or `RELEASE_EDGE_IP=1`) only if you intentionally want to release the static IP as well. `ENV=prod` also needs `CONFIRM_DESTROY_PROD=YES`.

## 10. Troubleshooting

| Symptom | Cause and fix |
| --- | --- |
| `make ready` reports `edge-tls` `PROVISIONING` | The certificate waits for the `A` record. Check `dig +short hugoai.smldev.net` returns the IP from step 3, then wait and re-run `make ready ENV=dev`. |
| `make deploy` exits 2 with `differs from Terraform site_domain` | The deploy named another domain than the certificate. Use `make set-domain ENV=dev SITE_DOMAIN=<host>`. |
| Google sign-in shows `redirect_uri_mismatch` | Add `https://<site_domain>/api/v1/auth/sso/callback` to the OAuth client (step 4). |
| `/api/v1/auth/sso/start` returns `HTTP 422` (`return_to` rejected) | Include **both** `https://<site_domain>/api/v1/auth/sso/callback` and `https://<site_domain>/` in `oidc_providers.redirect_uris` (section 8). |
| `HTTP 429` from the site | The Cloud Armor throttle (1200 requests per minute per client IP) fired. Raise `TF_VAR_edge_armor_rate_limit_per_minute` and re-run `make cloud-up`. |
| `make cloud-ip` or the `edge-ip` workflow fails with `PERMISSION_DENIED` | The caller (your account, or the `GCP_SA` service account for the workflow) needs `roles/serviceusage.serviceUsageAdmin`, `roles/compute.networkAdmin` and `roles/secretmanager.admin` (or project owner) on `hugo-517401`. |
