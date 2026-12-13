# Runbook: Force-Update Version Gate (`CR-009`, `F23`)

- **Audience:** Platform operators (`platform:admin`)
- **Scope:** Raising or rolling back `min_supported_version` at runtime without rebuilding or redeploying binaries
- **Related specs:** [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F23), [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md), [`docs/spec/INFRA.md`](../spec/INFRA.md)

## How the Gate Works

- Middleware `internal/cloud/versiongate` runs ahead of auth/Casbin on `hugo-cloud-api` and hooks into `hugo-cloud-hub` (`/api/v1/tunnel`).
- **Environment enforcement defaults (`HUGO_ENFORCE_CLIENT_VERSION`):**
  - Defaults to `true` only in `staging`, `prod`, and `production`, and `false` in `local`, `ci`, `dev`, `qa`, and `uat` (accepted values: `1`/`true`/`yes`/`on` and `0`/`false`/`no`/`off`; invalid values fall back to the environment default).
  - **Helm (`dev`/`ci`/`qa`/`uat`):** enable enforcement on **both** API and Hub via `workloads.api.extraEnv` and `workloads.hub.extraEnv` (Hub runs its own `versiongate.Gate`).
  - **Local Compose (`make up`):** `deploy/compose/services.d/cloud.yaml` currently uses an explicit `environment:` list without forwarding `HUGO_ENFORCE_CLIENT_VERSION` (tracked as `G-055` in [`docs/spec/GAP-REPORT.md`](../spec/GAP-REPORT.md)), so exporting it in the shell or `config/local.env` does not enable enforcement in Compose until `G-055` lands.
  - When `force_update: true` is active, `0.0.0.0.dev` clients lose their local development exemption (`V11`) and receive `426` until the policy is relaxed.
- **Cache & propagation:** Policy cache TTL is `15s` (`HUGO_VERSION_POLICY_CACHE_TTL`). A `PUT` invalidates the handling replica immediately; other replicas and Hub update via `ports.Bus` fan-out (`hugo.version_policy.changed`) or upon TTL expiry.
- Clients send `X-Hugo-Client-Version` and `X-Hugo-Platform` (`macos`, `windows`, `linux`, `ios`, `android`, `web`, `hugod`).
- Requests **without** `X-Hugo-Client-Version` (SSO/OAuth callbacks, inbound webhooks, S2S) pass through unmodified.
- **Always-exempt paths** (preventing operator lockout): `/healthz`, `/api/v1/healthz`, `/api/v1/client/version-policy`, `/api/v1/auth/logout`, and `/api/v1/admin/client-version-policies/{platform}` (single segment). Note `/readyz` is not exempt.
- Outdated clients receive:
  - HTTP **`426 Upgrade Required`** (`application/problem+json`, `code: "HUGO_FORCE_UPDATE_REQUIRED"`) on REST routes and before WebSocket upgrade on `/api/v1/tunnel`.
  - WebSocket close code **`4426`** on `/api/v1/tunnel` after Ed25519 device authentication (and on live policy-change eviction via `ports.Bus`).

## Procedure: Enforce a Minimum Client Version

1. Inspect the current policy for the target platform (no authentication required):

```bash
curl -fsS "${API_URL}/api/v1/client/version-policy?platform=web"
```

2. Raise `min_supported_version` and enable `force_update: true` via `PUT /api/v1/admin/client-version-policies/{platform}` (requires `platform:admin` bearer token; cache invalidates immediately on the handling replica and fans out across replicas):

```bash
curl -fsS -X PUT \
  -H "Authorization: Bearer ${PLATFORM_ADMIN_TOKEN}" \
  -H "Content-Type: application/json" \
  -d '{
    "min_supported_version": "0.2.0",
    "recommended_version": "0.2.0",
    "force_update": true,
    "update_url": "https://hugo.localtest.me/",
    "message": "Security update required — please reload or update HuGo."
  }' \
  "${API_URL}/api/v1/admin/client-version-policies/web"
```

3. Verify enforcement without rebuilding any binary:
   - Outdated client header (`X-Hugo-Client-Version: 0.1.0`, `X-Hugo-Platform: web`) against `/api/v1/bots` receives HTTP `426` with `code: "HUGO_FORCE_UPDATE_REQUIRED"`.
   - `/healthz`, `/api/v1/healthz`, and `/api/v1/client/version-policy?platform=web` still return HTTP `200` for the same outdated client headers.
   - Updated client header (`X-Hugo-Client-Version: 0.2.0`, `X-Hugo-Platform: web`) passes the version gate cleanly (HTTP `200` when authenticated, or `401` when probing unauthenticated — never `426`).

## Emergency Policy Rollback

If a threshold was set too high, lower `min_supported_version` or set `force_update: false` immediately using the exempt `/api/v1/admin/client-version-policies/{platform}` endpoint (even if your own browser is below the threshold).

## Automated Force-Update Drill (`AC-CR009-1`)

```bash
bash scripts/drills/force_update.sh --dry-run
```
