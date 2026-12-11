# ssokit storage contract

The kit never opens a database. A host supplies up to three implementations:

| Interface | Required | Holds |
|---|---|---|
| `link.Directory` | yes, to link accounts | accounts, SSO binding, grants, IdP groups, group→role mappings, audit |
| `provider.Store` | when providers are stored (else use a static `oidc.Issuers` map and a custom `PartySource`) | OIDC provider records |
| `oidc.StateStore` | only for more than one replica without sticky sessions | pending browser logins (10 min) |

`memstore` implements the first two in memory; `sql/schema.postgres.sql` is a reference schema
for all three. Map the interfaces onto existing tables where you have them — HumanifyOS does
(`INTEGRATION.md` §4); the kit only cares about the method contracts below.

## 1. `link.Directory`

A read of a missing account returns `link.ErrNotFound` (wrap it or return it; the kit uses
`errors.Is`). Any other error aborts the login and is returned wrapped.

| Method | Contract | Reference SQL |
|---|---|---|
| `AccountBySubject(ctx, idp, subject) (Account, error)` | The **SSO** account bound to `(idp, subject)`. At most one per org; across orgs the first is fine (HumanifyOS: `LIMIT 1`). | `SELECT … FROM sso_account WHERE idp=$1 AND idp_subject=$2 LIMIT 1` |
| `AccountsByLogin(ctx, idp, login) ([]Account, error)` | Every SSO account whose login name **or** e-mail equals `login` case-insensitively and whose idp is `idp` or not set. Active and inactive (the kit filters). Bound ones included (the kit filters). Order is the order of the result. | `… WHERE auth_type='sso' AND (lower(email)=lower($2) OR lower(sso_login)=lower($2)) AND (idp IS NULL OR idp='' OR idp=$1)` |
| `Account(ctx, id) (Account, error)` | One account with its **current** grants (after a sync). | |
| `BindSubject(ctx, id, idp, subject, ev) (bool, error)` | **Compare-and-set**: set `idp, idp_subject` only where the account is SSO and its subject is still empty; append `ev` in the **same transaction**. Return `false` and write nothing when zero rows changed. | `UPDATE … SET idp=$2, idp_subject=$3 WHERE user_id=$1 AND auth_type='sso' AND (idp_subject IS NULL OR idp_subject='')` → rows affected = 1 ? insert audit, true : false |
| `GroupRoles(ctx, org, idp, groups) ([]GroupRole, error)` | The mappings of `org` for `idp` whose group is in `groups`. Returning extra rows is harmless (the kit filters), missing ones lose grants. | `SELECT … FROM sso_group_role WHERE org_id=$1 AND idp=$2 AND group_name = ANY($3)` |
| `ApplySync(ctx, plan) error` | **One transaction**: replace the user's stored groups at `plan.IDP` with `plan.Groups`; insert each `plan.Add` (ID, role, scope, `granted_by`, `granted_at` are set by the kit); delete each `plan.Remove` by grant ID; insert each `plan.Events`. Called on every login, also when `Add`/`Remove` are empty (groups are refreshed). An insert that collides with an existing identical grant may be ignored (`ON CONFLICT DO NOTHING`). | see `sso_user_group`, `account_grant`, `audit_event` |
| `TouchLogin(ctx, id, at) error` | Stamp last login. | `UPDATE … SET last_login_at=$2` |
| `AppendEvent(ctx, ev) error` | Insert one audit row (used for `sso_unknown_user`, whose `UserID` is `"unknown"` and `Org` may be `"*"` — no foreign key on those two columns, or a sentinel row). | |

`Account` fields the Directory must fill:

| Field | Source | Used for |
|---|---|---|
| `ID` | primary key | everything |
| `Org` | the account's top-level owner | mapping lookup, audit, `Config.Org` filter |
| `Tenant` | optional sub-owner | copied onto audit rows |
| `Active` | status | inactive accounts are refused |
| `SSO` | auth type is SSO | only SSO accounts match by e-mail |
| `IDP`, `Subject` | the binding; `""` when unbound | matching, bind decision |
| `Grants` | all grants of the account, any `granted_by` | sync diff |
| `Host` | anything | returned untouched to the host (HumanifyOS puts its full account here) |

Concurrency: two first logins of the same person race on `BindSubject`; the compare-and-set makes
the loser get `ErrBindRace` (401) and retry. Two concurrent `ApplySync` of the same user are each
atomic; the last one wins on the group list, and the grant unique key `(user, role, scope_type,
scope_id)` prevents duplicates.

## 2. `provider.Store`

| Method | Contract |
|---|---|
| `List(ctx)` | Every record (the host's API filters by caller). |
| `Get(ctx, id)` | One record; missing is `provider.ErrNotFound`. |
| `Put(ctx, p)` | Create or replace by `p.ID`. **At most one enabled record per idp** — return an error (HumanifyOS: 409) on a second. `Normalize` and `Validate` before calling. |
| `EnabledByIDP(ctx, idp)` | The enabled record of `idp`; none is `provider.ErrNotFound`. Called on every login and start; keep it indexed. |

Never store the client secret in the record: `secret_ref` names it in the secret store, and a
`secret_set` boolean (derived) is enough for a UI.

## 3. `oidc.StateStore`

| Method | Contract |
|---|---|
| `Put(ctx, state, Pending)` | Store until `Pending.Expires` (now + 10 min). Refuse with an error when full. |
| `Take(ctx, state, now)` | Atomically read **and delete**; `ok=false` when missing or `now >= Expires`. A second `Take` of the same state is `ok=false`. |

`Pending` contains the PKCE verifier and possibly the client secret: encrypt the row (or the
secret) at rest, never log it, purge expired rows. Redis: `SET state <json> PX 600000 NX` and
`GETDEL state`. SQL: `DELETE … WHERE state=$1 RETURNING …` plus a periodic purge.

## 4. Reference schema

`sql/schema.postgres.sql` holds the generic tables:

| Table | Interface | HumanifyOS equivalent (migration) |
|---|---|---|
| `sso_account` (host's account table, the SSO columns only) | Directory | `core_user` + `core_user_auth` (0013) |
| `account_grant` | Directory | `core_user_role` (0013) |
| `sso_user_group` | Directory | `core_user_sso_group` (0013) |
| `sso_group_role` | Directory | `core_sso_group_role` (0013) |
| `audit_event` | Directory | `core_change_log` |
| `oidc_provider` | provider.Store | `core_oidc_provider` (0040) |
| `sso_login_state` | StateStore | none (HumanifyOS keeps state in memory) |

A host with its own users table adds only the SSO columns (`auth_type`, `idp`, `idp_subject`,
`sso_login`, `last_login_at`) and the four SSO tables.
