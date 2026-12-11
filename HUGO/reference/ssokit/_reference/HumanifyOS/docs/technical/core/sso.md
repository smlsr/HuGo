# CORE SSO login — `internal/core/auth/sso`

Single sign-on for CORE accounts (`auth_type = sso`). A person signs in at Okta or Entra, the browser
hands the `id_token` to core-api, and `Service.LoginSSO` turns it into the same result a password
login gives: a token, or the choose step for a person with several accounts. core-api mounts
`LoginSSO` on the existing login route (C-22). Roles, grants, and sessions stay on the local user:
sign-in never creates a user.

An enabled `core_oidc_provider` row (migration `0040_core_oidc_provider.sql`) is one identity provider
for an enterprise, optionally narrowed to a CORE client. The columns are enterprise, optional client,
idp slug, issuer, audience (the OIDC client id, checked as the token audience), scopes, groups claim,
redirect URI allowlist, `secret_ref`, `secret_set`, and enabled. There is no client-secret column.
`secret_ref` is a Secret Manager reference; `secret_set` is true only when that reference is stored.

`GET`, `POST`, and `PATCH /v1/core/oidc-providers` and `POST /v1/core/oidc-providers/{id}:test` are
internal. A token without `svc:core` is `403 internal_only`. `:test` runs OIDC discovery and a JWKS
fetch. A secret write stores the Secret Manager reference only. No response body contains the secret
or `secret_ref`.

`OIDCValidator` asks the enabled row first and then `CORE_OIDC_ISSUERS`, so an idp that exists only
in the environment variable still validates. Both paths use `coreos/go-oidc`.

```mermaid
sequenceDiagram
    participant API as core-api
    participant V as TokenValidator (go-oidc)
    participant R as Repo
    participant A as auth.Service
    API->>V: Validate(idp, id_token, nonce)
    V-->>API: Identity{sub, email, groups}
    API->>R: AccountBySubject(idp, sub), then AccountsByLogin(idp, email)
    alt no account
        API->>R: AppendChange(sso_unknown_user)
        API-->>API: 401 invalid_credentials
    else matched
        API->>R: BindSubject (first login, sso_bound)
        API->>R: ApplySync(groups, grants add/remove, audit) in one transaction
        API->>A: Issue(user, tid, pid, sid) at the primary team's LOB
        A-->>API: token + core_session row
    end
```

## Validation (`validate.go`)

`OIDCValidator` is the only code that imports `github.com/coreos/go-oidc/v3`; the library checks the
signature, issuer, audience and expiry, and `Validate` adds the nonce when the caller sent one.
`CORE_OIDC_ISSUERS` is a JSON map `idp → {issuer, audience, groups_claim, jwks_uri?}`
(`ParseIssuers`; `groups_claim` defaults to `groups`, Okta; Entra app roles are `roles`). An enabled
`core_oidc_provider` row for the same idp supplies issuer, audience, and groups claim and is used
ahead of that map; a row has no `jwks_uri` and is discovered. An idp present only in the map still
validates. Provider
discovery and the JWKS are cached per idp for the process; `jwks_uri` skips discovery. Discovery runs
under a per-idp gate, never a validator-wide lock, bounded by the request context and a 10 s timeout
(`DiscoveryTimeout`, also the timeout of the default HTTP client), so a hung issuer cannot block a login
through another one. Any refusal,
including an idp that is not configured, is `ErrInvalidToken` and `LoginSSO` answers
`401 invalid_credentials` without a session or an audit row. The id_token is IdP-issued; it never
touches HumanifyOS's own Bearer format.

## Matching (`match.go`)

1. The account whose `core_user_auth` holds `(idp, idp_subject)`.
2. Else the `sso` accounts whose `sso_login` or e-mail equals the token's e-mail, whose `idp` is this
   idp or unset, and whose subject is still empty: the subject is bound (`sso_bound`). An account
   bound to another subject is never matched by e-mail, and an e-mail the IdP marks
   `email_verified: false` matches nothing.
3. No account at all: `401 invalid_credentials` and a `sso_unknown_user` row in `core_change_log`
   (`actor anonymous`, the idp and subject, never the e-mail). Nothing is provisioned in R1.
4. An inactive account is `401 invalid_credentials`.

`Deps.Enterprise`, when set, restricts matching to that enterprise and files the unknown-user row
under it (`*` otherwise).

## Group sync (`groups.go`)

For each matched account, in one transaction (`Repo.ApplySync`): the user's `core_user_sso_group`
rows for the idp are replaced by the token's groups; each `core_sso_group_role` mapping of those groups
that the user lacks is added with `granted_by = 'sso:<idp>'`; each grant previously made by the sync
(`granted_by = 'sso:<idp>'`) that no mapping gives any more is removed. Every grant added or removed
writes a `role_granted` / `role_revoked` audit row. A grant with another `granted_by` is never touched,
and a grant that already exists manually is not duplicated. The same groups twice change nothing.

A mapping never lifts a user beyond the enterprise: `platform` scope, an `enterprise` scope other than
the user's own, and a `tenant` of another enterprise are skipped.

## Result

One active account that has a home tenant gets a token from `auth.Service.Issue` at the LOB of its
primary team (an `agent` tenant grant covers the whole tenant, but the session is the agent's own LOB:
`{tid acme-retail, pid retail, sid demo}` for TEAM-A); when the grants do not cover that LOB, at the
lowest level they cover. A person with several accounts, or an account without a Client, gets
`LoginResult{Ticket, Choose}`; the ticket has the layout of the password login's and
`auth.Service.SelectAccount` redeems it (the key is `Deps.TicketKey`, the same as `auth.Deps`).
`core_auth_login_total{auth_type=sso, outcome}` counts ok, invalid and select.

## Browser login (AD-68)

`GET /v1/core/auth/sso/start` and `GET /v1/core/auth/sso/callback` are unauthenticated. Start stores
state, a nonce and a PKCE verifier and redirects to the authorization endpoint OIDC discovery
returned. `return_to` is the OIDC `redirect_uri` and must equal one of that provider's
`redirect_uris`; anything else is `422 validation_failed`. An unknown or disabled provider, or a
discovery or code exchange that does not complete, is `503 upstream_unavailable`. Callback checks
state, exchanges the code with `golang.org/x/oauth2` (PKCE S256) and calls `LoginSSO` with the
`id_token` and the nonce. A bad or reused state is `401 invalid_state`. Success is the password
login body: `200` with the local session token, or `202` with the choose-account ticket.

The pending state lives in the process that served start (10 minutes, single use). The code verifier
is not put on the query. A `secret_ref` is resolved only when a secret reader is wired; otherwise
the client is a public PKCE client.

```mermaid
sequenceDiagram
    participant Browser
    participant API as core-api
    participant IdP as identity provider
    Browser->>API: GET /v1/core/auth/sso/start
    API->>API: store state, nonce and PKCE verifier
    API->>IdP: OIDC discovery
    IdP-->>API: authorization endpoint
    API-->>Browser: 302 to the identity provider
    Browser->>IdP: authorize
    IdP-->>Browser: redirect to return_to with code and state
    Browser->>API: GET /v1/core/auth/sso/callback
    API->>IdP: code exchange
    IdP-->>API: id_token
    API->>API: LoginSSO(id_token, nonce)
    API-->>Browser: 200 local session token, or 202 login_ticket
```

## Portable kit (`pkg/lib/sso`)

The protocol and linking code lives in `pkg/lib/sso` so other projects can reuse it; this package
adapts it and keeps every route, table, contract and error above. `pkg/lib/sso` owns no table and
imports only the standard library, `coreos/go-oidc` and `golang.org/x/oauth2`
(`pkg/lib/sso/portable_test.go`).

| Kit package | Used here by |
|---|---|
| `oidc` (validator, browser flow, state store, probe) | `validate.go`, `browser.go`, `probe.go` (aliases and thin wrappers) |
| `link` (match, bind, group sync, audit) | `login.go` (`Service.linker`); `kit.go` implements `link.Directory` over `Repo`; `groups.go` keeps the scope rules as the `ScopePolicy` |
| `provider` (field rules, `Store`) | `internal/core/api/oidc.go` |
| `scim` (schemas, errors, filters, PATCH) | `internal/admin/dirsync/scimpatch.go` |

```mermaid
flowchart LR
    API[core-api auth.go / oidc.go] --> SVC[auth/sso Service]
    SVC --> O[pkg/lib/sso/oidc]
    SVC --> L[pkg/lib/sso/link]
    L --> D[kit.go directory]
    D --> R[StoreRepo: core_user_auth, core_user_role, core_user_sso_group, core_sso_group_role, core_change_log]
    SVC --> I[auth.Service.Issue]
```

`pkg/lib/sso/README.md` and `pkg/lib/sso/docs/` are the kit's specification, storage contract and
integration guide; `tools/ssokit/package.sh` builds the standalone module zip.

## Tests

`go test ./pkg/lib/sso/... -count=1` covers the kit (in-memory directory, a fake IdP over `httptest`).
`go test ./internal/core/auth/sso/... -run 'Test_C21_' -count=1` (in-memory repo over the CORE
fixtures, recorded id_tokens and a JWKS served by `httptest` from `testdata/`; `go run
internal/core/auth/sso/testdata/gen.go` regenerates them and throws the signing key away).
`go test -tags db ./internal/core/auth/sso/...` runs `StoreRepo` against the compose Postgres.
