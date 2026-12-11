# CORE auth routes — `internal/core/api/auth.go` (C-22)

The `auth` tag of core-api: the HTTP face of the C-20 issuer (`internal/core/auth`, see
[auth.md](auth.md)) and the C-21 SSO login (`internal/core/auth/sso`, see [sso.md](sso.md)). Every
route is under `/v1/core`; the shapes are openapi-core's `login`, `selectAccount`, `issueToken`,
`logout`, `whoAmI` and `getSession`.

| Route | Auth | Answer |
|---|---|---|
| `POST /auth/login` | public, 10/min per client address | 200 token, 202 `{login_ticket, choose[]}`, 401 `invalid_credentials`, 403 (locked / disabled), 429 `rate_limited` |
| `POST /auth/select` | public (the login ticket) | 200 token at the chosen, narrowed level; 422 `sid_not_allowed` / `invalid_claims` |
| `POST /auth/token` | public; `refresh` and `act` read the Bearer | 200 token; grants `client_credentials`, `refresh`, `act` |
| `POST /auth/logout` | `core:read` | 200; the token is revoked (`token_revoked` afterwards) |
| `GET /auth/me` | `core:read` | the caller's claims in the token shape, without `access_token` |
| `GET /auth/sessions/{jti}` | `core:read` | the `core_session` row: own user, or a platform / enterprise / client admin; else 404 |

```mermaid
sequenceDiagram
    participant C as client
    participant API as core-api auth tag
    participant S as auth.Service (C-20)
    participant MW as base middleware (any gateway)
    participant R as hos-revocations
    C->>API: POST /auth/login {identifier, password}
    API->>S: Login
    S-->>API: several accounts
    API-->>C: 202 {login_ticket, choose[2]}
    C->>API: POST /auth/select {login_ticket, user_id, pid?, sid?}
    API->>S: SelectAccount (narrow only)
    S-->>API: Issued{token, claims} + core_session row
    API-->>C: 200 {access_token, tid, pid, sid, scopes, roles, jti}
    C->>MW: GET /v1/_auth/probe (Bearer)
    MW->>R: revoked(jti)?
    MW-->>C: 200 {tid, pid, sid, user, scopes}
    C->>API: POST /auth/logout (Bearer)
    API->>S: Logout(jti) → revoker, revoked_at, core.auth.session.revoked.v1
    C->>MW: GET /v1/_auth/probe (same Bearer)
    MW->>R: revoked(jti)? yes
    MW-->>C: 401 token_revoked
```

## Login

- **Password**: `identifier` + `password`, with `domain` from the body or `?domain=` (an identifier
  that exists under several domains needs it). One account answers 200 with the token at its
  primary team's level; several answer 202 with the sealed `login_ticket` and `choose[]`
  (`user_id`, `enterprise`, `client`, `domain`; the last two `null` when empty).
- **SSO**: `idp` + `id_token` go to `sso.Service.LoginSSO`. Without `CORE_OIDC_ISSUERS` (or with
  one of the two missing) the answer is the same 401 `invalid_credentials`.
- **Same refusal**: an unknown identifier, a wrong password, an empty field and an account without a
  standard credential all answer the byte-identical 401 `invalid_credentials` body.
- **Constant time**: the handler measures one argon2id verify of a dummy credential at mount
  (`verifyCost`, the fastest of three). A refused login that returned in less than ¾ of that, which
  means no credential was checked, verifies the password against the dummy before answering.
- **Per-address limit**: `httpx.RateLimit(10/60, burst 10)` bucketed by the client address
  (`remoteHost`, the same key as the anonymous limiter) through `perAddress`; the 11th attempt in a
  minute is 429 `rate_limited`.
- **Per-identifier soft delay**: after 3 failures of one identifier (keyed by its SHA-256, so no
  e-mail is held) each further attempt waits 250 ms more, at most 2 s; the count resets on a
  success and is forgotten 15 min after the last failure. The map is capped at 10 000 identifiers.
  The hard lock after `CORE_AUTH_MAX_FAILED` stays C-20's (403 `locked`).

## Select

`SelectAccount` redeems the ticket for one of its `user_id`s. `tid`, `pid` and `sid` may only
narrow: a `sid` the account has no grant for is 422 `sid_not_allowed`, a `sid` without `pid` is
422 `invalid_claims`, and a client admin choosing `pid` alone gets a program session (`sid` "").

## Token grants

```mermaid
flowchart LR
    T[POST /auth/token] --> G{grant_type}
    G -->|client_credentials| CC[ClientCredentials: svc_engine account, tid, 1 h]
    G -->|refresh| RF{Bearer}
    RF -->|act token or service token| F403[403 forbidden]
    RF -->|user token| RC[refreshCache: same jti within 60 s → same answer] --> I[Issue at the same level]
    G -->|act| A{CORE_ACT_TOKEN_ENABLED}
    A -->|0| AD[403 act_disabled]
    A -->|1| IA[IssueAct: caller's Bearer, user_id, ttl_s 60..900]
    G -->|other / missing| V[422 validation_failed /grant_type]
```

- **client_credentials**: `client_id` + `client_secret` + `tid` → a token whose `user_id` is the
  service account, `Claims.Client` the OAuth client id, `pid` / `sid` empty, roles `svc_engine`.
- **refresh**: renews the caller's own token at its level. Within 60 s a second refresh of the
  same `jti` answers the first token again (concurrent ones wait for it); a failed issue is not
  cached. Impersonation tokens and service tokens are refused with 403.
- **act** (Q-395): the caller's Bearer is the actor; `user_id` is the target, `pid` / `sid` narrow,
  `ttl_s` is 60..900 (absent means `CORE_ACT_TOKEN_TTL_MAX`). C-20's `IssueAct` answers
  `act_disabled`, `act_not_allowed`, `act_nested`, `act_target_admin` and 404 for an unknown target.
  The answer carries `act {sub, role, jti}`.

## Logout, me, sessions

`logout` is C-20's `Logout(jti)`: hos-revocations first, then `core_session.revoked_at`, then
`core.auth.session.revoked.v1`. The tag also registers C-20's `RevokedSubscription` on core-api's
event server, so another replica's logout lands in the local revocation cache. `me` reads the
caller's claims and its CORE grants (`roles`). `sessions/{jti}` reads the row at the caller's
scope (RLS), shows `pid` / `sid` `*` as "", and answers 404 for another user's row unless the
caller is an admin.

## Settings

| Key | Default | Read as |
|---|---|---|
| `CORE_TOKEN_TTL` | 8h | Go duration |
| `CORE_SVC_TOKEN_TTL` | 1h | Go duration |
| `CORE_ACT_TOKEN_ENABLED` | dev/ci on, else off | flag (`strconv.ParseBool`) |
| `CORE_ACT_TOKEN_TTL_MAX` | 15m | Go duration, at most 1h |
| `CORE_AUTH_MAX_FAILED` | 5 | positive integer |
| `CORE_AUTH_LOCK_MINUTES` | 15 | positive integer (minutes) |
| `CORE_PASSWORD_MIN_LENGTH`, `CORE_PASSWORD_HISTORY` | 12, 5 | positive integer |
| `CORE_ARGON2_PARAMS` | `m=65536,t=3,p=4` | argon2id parameters |
| `CORE_OIDC_ISSUERS` | empty (no SSO) | JSON map, see sso.md |

A malformed key leaves the tag unmounted (the routes stay 501) with an error line naming the key.
Without a store the tag is not mounted either. The signer (`CORE_TOKEN_SIGNING_KEY`) must be the
HMAC signer, whose derived key also seals the login ticket for SSO.

## Limits

- The soft delay and the refresh cache are per replica; the per-address limiter is too (as the
  anonymous limiter).
- The base middleware's `/v1/_auth/probe` body has no `act`; the impersonation claim is checked
  through `GET /auth/me` and the token itself.

## Tests

`go test ./internal/core/api/ -run 'Test_C22_' -count=1` — one test per acceptance criterion
(`Test_C22_AC1_…` … `Test_C22_AC6_…`) plus the single-account login, refresh idempotency, the session
row, the revoked-event registration and the config parsing. The rig is an in-memory `coreauth.Repo`
over `fixtures/seed_org` and `fixtures/users`, the real HMAC signer and `token.UnpackToken`, and a
memory revocation store shared with the base middleware.
