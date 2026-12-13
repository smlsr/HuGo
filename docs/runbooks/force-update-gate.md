# Runbook: Force-Update Version Gate (`CR-009`, `F23`)

- **Audience:** Platform operators (`platform:admin`)
- **Scope:** Raising or rolling back `min_supported_version` at runtime without rebuilding or redeploying binaries
- **Related specs:** [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F23), [`docs/spec/VERSIONING.md`](../spec/VERSIONING.md), [`docs/spec/INFRA.md`](../spec/INFRA.md)

## How the Gate Works

- Middleware `internal/cloud/versiongate` runs ahead of auth/Casbin on `hugo-cloud-api` and hooks into `hugo-cloud-hub` (`/api/v1/tunnel`).
- Clients send `X-Hugo-Client-Version` and `X-Hugo-Platform` (`macos`, `windows`, `linux`, `ios`, `android`, `web`, `hugod`).
- Requests **without** `X-Hugo-Client-Version` (SSO/OAuth callbacks, inbound webhooks, S2S) pass through unmodified.
- **Always-exempt paths** (preventing operator lockout): `/healthz`, `/api/v1/healthz`, `/api/v1/client/version-policy`, `/api/v1/auth/logout`, and `/api/v1/admin/client-version-policies/*`.
- Outdated clients receive:
  - HTTP **`426 Upgrade Required`** (`application/problem+json`, `code: "HUGO_FORCE_UPDATE_REQUIRED"`) on REST routes.
  - WebSocket close code **`4426`** on `/api/v1/tunnel` (with cross-replica `ports.Bus` live eviction on `hugo.version_policy.changed`).

## Procedure: Enforce a Minimum Client Version

1. Inspect the current policy for the target platform (no authentication required):

```bash
curl -fsS "${API_URL}/api/v1/client/version-policy?platform=web"
```

2. Raise `min_supported_version` and enable `force_update: true` via `PUT /api/v1/admin/client-version-policies/{platform}` (requires `platform:admin` bearer token; cache invalidates immediately and fans out across replicas):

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
   - `/healthz` and `/api/v1/client/version-policy?platform=web` still return HTTP `200` for the same outdated client headers.
   - Updated client header (`X-Hugo-Client-Version: 0.2.0`, `X-Hugo-Platform: web`) passes the version gate cleanly.

## Emergency Policy Rollback

If a threshold was set too high, lower `min_supported_version` or set `force_update: false` immediately using the exempt `/api/v1/admin/client-version-policies/{platform}` endpoint (even if your own browser is below the threshold).

## Automated Force-Update Drill (`AC-CR009-1`)

```bash
bash scripts/drills/force_update.sh --dry-run
```
