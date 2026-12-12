# SEED-CORE — Core Tenancy, Plans, Personas, Grants, and Fake OIDC Seed

This folder documents the five core seed manifests owned by `SEED-CORE` (see `docs/spec/SEED.md` and `docs/spec/AUTH-TENANCY.md`). All manifests live under `seed/manifests/`, are listed in `seed/manifests/000-index.yaml`, and are applied idempotently inside a single transaction by `make seed` (`make seed -- --reset` clears seeded entities in reverse dependency order before reloading).

## Manifests

| Manifest | Entity tables | Natural key(s) | What it creates | Cited by ACs |
| --- | --- | --- | --- | --- |
| `seed/manifests/010-plans.yaml` | `plans` | `[id]` | Plans `free` (1 bot, 1 companion, 0 always-on, `small`, `docker`/`e2b`, 10 h/mo, 50 routines/bot, $5 credit), `pro` (10 bots, 3 companions, 1 always-on, `small`/`standard`, `docker`/`e2b`/`fly`, 100 h/mo, 50 routines/bot, $50 credit), and `team` (100 bots, 40 companions, 10 always-on, `small`/`standard`/`large`, `docker`/`e2b`/`fly`, 1000 h/mo, 50 routines/bot, $500 credit). | `SEED-CORE` AC-2, AC-3; `API-ENTITLEMENTS` |
| `seed/manifests/020-accounts.yaml` | `accounts` | `[slug]` | Tenant accounts `acme` (`01J0000000000000000000ACME`, Acme Robotics, plan `pro`) and `globex` (`01J0000000000000000000GLOB`, Globex, plan `free`), plus platform anchor account `platform` (`01J0000000000000000000PLAT`, HuGo Platform, plan `team`) for `operator@hugo.test`. | `SEED-CORE` AC-1, AC-2, AC-3; default Verify project (`acme` / `owner@acme.test`, cross-tenant `owner@globex.test`) |
| `seed/manifests/030-users.yaml` | `users`, `memberships` | `[email]`, `[account_id, user_id]` | Eleven active SSO personas matching `fixtures/data/idp/users.yaml` (`owner`, `admin`, `member`, `viewer`, `approver` `@acme.test` and `@globex.test`, plus `operator@hugo.test`) and their eleven account memberships. | `SEED-CORE` AC-1, AC-2, AC-3; `AUTH-START-CB`; `G-VERIFY` |
| `seed/manifests/040-grants.yaml` | `grants`, `sso_group_mappings` | `[account_id, user_id, role, scope_type, scope_id, granted_by]`, `[account_id, idp, idp_group, role, scope_type, scope_id]` | Twelve role grants (ten tenant `sso:fake` grants in `acct:<id>` plus two `operator@hugo.test` `seed` grants covering platform wildcard domain `*` and platform session domain `acct:01J0000000000000000000PLAT`) and ten `fake` IdP group mappings (`hugo-owners`, `hugo-admins`, `hugo-members`, `hugo-viewers`, `hugo-approvers` for `acme` and `globex`). Casbin `p` and `g` rows are synced atomically inside the seed transaction via `PostgresStore.AfterSeed` (including clearing orphaned `g` rows when `--reset` cascades `grants`) without touching `p` rows on `--reset`. | `SEED-CORE` AC-1, AC-2, AC-3; `AUTH-GRANT-SYNC`; `AUTH-MATRIX-TEST` |
| `seed/manifests/050-oidc.yaml` | `oidc_providers` | `[account_id, idp]` | Public PKCE (`secret_ref: null`) OIDC provider `fake` pointing at `https://hugo.localtest.me/fake/idp` (`client_id: hugo-web`, allowlisted `redirect_uris` for `/api/v1/auth/sso/callback` and `/`) for `acme` (`enabled: true`) and `globex` (`enabled: false` so pre-auth `EnabledByIDP(ctx, "fake")` resolves unambiguously per `AUTH-PROVIDER-STORE`). | `SEED-CORE` AC-1, AC-2, AC-3; `AUTH-PROVIDER-STORE`; `AUTH-START-CB` |

## Verification

- Unit & end-to-end tests: `go test -race -count=1 ./internal/seed/... -run SEEDCORE`
- Full seed suite: `go test -race -count=1 ./internal/seed/...`
- Idempotency check on the running stack: `make seed` twice (second run reports `0 row(s) changed`) and `make seed -- --reset`.
