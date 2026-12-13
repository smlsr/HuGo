# Runbook: Deploy a Release

- **Audience:** Operators and release engineers
- **Scope:** Digest-based promotion of an already-built HUGO release to `ci`, `dev`, `qa`, `uat`, `staging`, or `prod`
- **Related specs:** [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md), [`docs/spec/CICD.md`](../spec/CICD.md), [`docs/spec/INFRA.md`](../spec/INFRA.md)

## Invariants

1. **Images are built once per commit and promoted by `@sha256:` digest.** `make deploy` never rebuilds images; it resolves `release.json` from the releases GCS bucket via `scripts/deploy/resolve.sh`.
2. **Database migrations run expand-only before traffic shifts.** `deploy/helm/hugo/templates/core.yaml` executes `hugo-cloud migrate up` as a pre-upgrade Hook Job.
3. **Automatic rollback on failure.** If `helm upgrade --wait`, Deployment rollout, `/api/v1/healthz?all=true` `tier-parity`, or post-deploy cloud smoke fails, `scripts/deploy/deploy.sh` automatically rolls back to the previous healthy Helm revision and reports both the failed version and restored previous version.

## Pre-Flight Checks

1. Confirm the release exists and resolves to valid `@sha256:` digests:

```bash
bash scripts/deploy/resolve.sh --env "$ENV" --rel "$REL" --print-version
```

2. Validate kubeconfig impersonation (`hugo-installer`, zero static keys):

```bash
make kube ENV="$ENV"
```

3. Run a non-mutating Helm dry-run:

```bash
bash scripts/deploy/deploy.sh --env "$ENV" --rel "$REL" --dry-run
```

## Procedure

1. Deploy the release by build number, short hash, 5-part version, or `latest`:

```bash
make deploy ENV="$ENV" REL="$REL"
```

2. Verify the readiness contract and clean logs:

```bash
make ready ENV="$ENV"
make verify-clean-logs ENV="$ENV"
```

3. Confirm `S21 System Health & Build Versions` (`/health`) and `GET /api/v1/healthz?all=true` report:
   - `allUp: true`
   - `allVersionMatch: true`
   - `version` matching `REL`
   - `hugo.fleet.version_match` OTel gauge at `1`

4. For `ENV=dev` only, reload idempotent demo seed data if required:

```bash
make cloud-seed ENV=dev
```

## Verification & Automated Drill

Run the automated upgrade & parity drill in dry-run mode or against an environment:

```bash
bash scripts/drills/upgrade.sh --dry-run --env ci
```

If post-deploy checks detect a regression, follow [Runbook: Rollback a Release](rollback.md).
