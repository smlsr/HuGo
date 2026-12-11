# ssokit specification

Status: extracted from HumanifyOS CORE (tickets C-21 OIDC login, AD-67 provider records, AD-68
browser login, admin directory sync SCIM). Behaviour here is what HumanifyOS runs; HumanifyOS's
own tests (`internal/core/auth/sso`, `internal/core/api`, `internal/admin/dirsync`) pass on it
unchanged.

## 1. Scope

In scope:

- OIDC relying party for the browser: authorization code flow with PKCE S256, state and nonce.
- id_token validation for any number of named identity providers (`idp`), from stored provider
  records and/or a static JSON map, with per-idp discovery and JWKS caching.
- Linking a validated identity to **pre-existing** host accounts, binding the IdP subject on first
  login, and synchronising IdP groups to role grants through host-defined mappings.
- The OIDC provider record: fields, defaults, validation rules, a storage interface.
- The SCIM 2.0 protocol layer a SCIM server needs: schema URNs, the error body, `eq` filters,
  PATCH evaluation and attribute flattening.

Out of scope (the host owns these):

| Not in the kit | Why / where it lives |
|---|---|
| SAML 2.0 | Not implemented in HumanifyOS either. A SAML adapter would produce `sso.Identity` and reuse `link` unchanged (see §9). |
| Session / access tokens | The host issues its own token for the accounts `Link` returns. HumanifyOS: `auth.Service.Issue`. |
| Choosing among several accounts | `Link` returns all matches; the host decides (HumanifyOS returns a signed choose-account ticket). |
| User provisioning (JIT) | Never: an identity with no account is refused and audited. SCIM provisioning is the host's SCIM server. |
| SCIM resource storage, routes, auth | The host's SCIM server; the kit evaluates the protocol. |
| HTTP routes and error bodies | The host's handlers; §7 gives the mapping. |
| Secret storage | `BrowserDeps.Secrets` resolves a `secret_ref`; the kit never stores a secret. |
| Provider-admin authorization | The host's API decides who may list/create/patch providers. |

## 2. Architecture

```mermaid
flowchart LR
    subgraph host[Host application]
      H[HTTP handlers] --> S[Session issuer]
      D[(Accounts, grants,<br/>mappings, audit)]
      P[(Provider records)]
      SEC[Secret store]
    end
    subgraph kit[ssokit]
      B[oidc.Browser]
      V[oidc.Validator]
      L[link.Linker]
      PR[provider adapters]
      ST[oidc.StateStore]
      SC[scim]
    end
    H --> B --> PR --> P
    B --> ST
    B -. Secrets .-> SEC
    H --> V --> PR
    H --> L --> D
    L -->|accounts| H
```

`provider.Store` and `link.Directory` are the only storage seams. `oidc.StateStore` is a third,
optional one (default in-process).

## 3. Flows

### 3.1 Browser sign-in

```mermaid
sequenceDiagram
    participant U as Browser
    participant H as Host
    participant K as ssokit
    participant I as IdP
    U->>H: GET /sso/start?idp=okta&return_to=R
    H->>K: Browser.Start(idp, R)
    K->>K: Party(idp) from provider.Store; R must be in redirect_uris
    K->>I: discovery (.well-known/openid-configuration)
    K->>K: StateStore.Put(state, {nonce, PKCE verifier, client, issuer, ttl 10m})
    K-->>H: authorize URL (state, nonce, code_challenge S256)
    H-->>U: 302
    U->>I: authenticate
    I-->>U: 302 to R?code&state
    U->>H: GET R?code&state (or the SPA posts them)
    H->>K: Browser.Complete(code, state)
    K->>K: StateStore.Take(state) (single use)
    K->>I: token endpoint (code + code_verifier [+ client secret])
    I-->>K: id_token
    K-->>H: Callback{IDP, IDToken, Nonce, ReturnTo}
    H->>K: Validator.Validate(IDP, IDToken, Nonce)
    K-->>H: sso.Identity
    H->>K: Linker.Link(Identity)
    K-->>H: []Account (bound, grants synced)
    H->>H: issue host session (or ask which account)
    H-->>U: session
```

A host may skip `Browser` and accept an id_token directly (native app, IdP-initiated SPA flow):
`Validate` then `Link`. HumanifyOS does both (`POST /v1/core/auth/login` with `auth_type: sso`).

### 3.2 Link (match, bind, sync)

```mermaid
flowchart TD
    A[Identity] --> B{AccountBySubject idp,sub}
    B -->|found| M[matched, no bind]
    B -->|none| C
    M --> C{email set and EmailTrusted?}
    C -->|no| E
    C -->|yes| D[AccountsByLogin idp,email]
    D --> F[keep SSO accounts with IDP = idp or unset<br/>and Subject empty -> bind, or Subject = sub]
    F --> E{any matched in Org?}
    E -->|none| U[AppendEvent sso_unknown_user<br/>ErrUnknownUser]
    E -->|all inactive| N[ErrNoActiveAccount]
    E -->|active ones| G[for each: BindSubject if needed -> ErrBindRace on false<br/>GroupRoles -> ScopePolicy -> planSync -> ApplySync<br/>TouchLogin, re-read Account]
    G --> R[return accounts in match order]
```

## 4. Package API

### 4.1 `sso`

```go
type Identity struct {
    IDP, Subject, Email string
    EmailTrusted bool     // false only when the token says email_verified: false
    Groups []string       // sorted, unique, no blanks
}
```

### 4.2 `oidc` — validation

| Symbol | Contract |
|---|---|
| `IssuerConfig{Issuer, Audience, GroupsClaim, JWKSURL}` | One provider as the validator needs it. JSON tags `issuer, audience, groups_claim, jwks_uri`. `JWKSURL` set skips discovery. |
| `Issuers map[string]IssuerConfig` / `ParseIssuers(raw)` | Static config, JSON object `idp -> IssuerConfig`. Blank is empty; each entry needs issuer and audience; `groups_claim` defaults to `groups`. Errors start `oidc: issuers:`. |
| `IssuerLookup func(ctx, idp) (IssuerConfig, ok, err)` | Stored providers, consulted **before** the static map. `ok=false` falls through to the map; `err` aborts. |
| `NewValidator(issuers, opts...)` | Options `WithIssuerLookup`, `WithHTTPClient` (default: timeout `DiscoveryTimeout` = 10 s), `WithClock`. Safe for concurrent use. |
| `Validate(ctx, idp, raw, nonce) (sso.Identity, error)` | go-oidc checks signature, issuer, audience, expiry; then nonce (when non-empty) and a non-empty `sub`. E-mail is `email`, else `preferred_username` when it contains `@`. Groups from the configured claim: array of strings or one string. Every refusal, including an unknown idp, wraps `ErrInvalidToken`. |
| `ProbeIssuer(ctx, issuer, client)` | Discovery plus a JWKS fetch; for an admin "test connection" button. |

Caching: one entry per idp holding the verifier and the config key (issuer, audience, JWKS URL) it
was built from; a changed record is rediscovered on next use. Each entry has a one-slot semaphore,
so a hung issuer only blocks logins through that idp, and each waiter gives up with its own context.

### 4.3 `oidc` — browser flow

| Symbol | Contract |
|---|---|
| `Party{IDP, Issuer, ClientID, Scopes, RedirectURIs, ClientSecret, SecretRef}` | One startable provider. `ClientSecret` wins over `SecretRef`. |
| `PartySource.Party(ctx, idp)` | Unknown/disabled is `ErrProviderUnavailable`. `provider.Parties(store)` implements it. |
| `BrowserDeps{Parties, States, Client, Secrets, Now, Nonce}` | `Parties` required. `States` nil = `NewMemoryStates()`. `Secrets(ctx, ref)` resolves `SecretRef`; nil = public PKCE client; an error or empty value = `ErrProviderUnavailable`. |
| `Start(ctx, idp, returnTo) (url, error)` | `returnTo` must equal one of the party's `RedirectURIs` (it is the OIDC `redirect_uri`), else `ErrReturnTo`. Scopes default to `openid email profile`; `openid` is always added. State and nonce: 32 random bytes, base64url. |
| `Complete(ctx, code, state) (Callback, error)` | Empty/unknown/expired/reused state is `ErrBrowserState`. Exchange failure or no `id_token` is `ErrProviderUnavailable`. **Does not validate the token** — call `Validate` with `Callback.Nonce`. |
| `StateStore{Put, Take}` / `Pending` | `Take` is single-use and refuses `now >= Expires`. Errors become `ErrProviderUnavailable`. `Pending` holds the PKCE verifier and, for a confidential client, the client secret. |
| `MemoryStates` | In-process, `StateCap` = 10 000 entries (a full store refuses with `ErrProviderUnavailable`), `StateTTL` = 10 min, expired entries dropped on each call. `Peek`/`Len` for tests. |

### 4.4 `link`

| Symbol | Contract |
|---|---|
| `Account{ID, Org, Tenant, Active, SSO, IDP, Subject, Grants, Host}` | `Org` scopes mappings and audit; `Tenant` is copied to audit rows; `SSO` false = never matched by e-mail; `Host` is opaque, for the Directory's own record. |
| `Grant{ID, Role, ScopeType, ScopeID, GrantedBy, GrantedAt}` | Role and scope vocabulary are the host's. Identity of a grant for the sync is `(Role, ScopeType, ScopeID)`. |
| `GroupRole{Org, IDP, Group, Role, ScopeType, ScopeID}` | One mapping row. |
| `Event{ID, Org, Tenant, UserID, Action, Actor, At, Before, After}` | One audit row; `Before`/`After` are string maps (store as JSON). |
| `SyncPlan{UserID, IDP, Groups, Add, Remove, Events}` | Applied atomically by `Directory.ApplySync`. |
| `Directory` | See [DATABASE.md](DATABASE.md). |
| `ScopePolicy func(ctx, org, GroupRole) (bool, error)` / `AllowAll` | Admits each mapping for a user of `org`. HumanifyOS refuses platform scope, another enterprise, and a tenant of another enterprise. An error aborts the login. |
| `Config{Directory, Policy, Org, Now, NewID}` / `New` | Directory and Policy required. `Org` restricts matching. `NewID` mints grant and event ids (default 16 random bytes hex; HumanifyOS passes ULID). |
| `Link(ctx, Identity) ([]Account, error)` | §3.2. Returns accounts re-read after the sync. Errors: `ErrUnknownUser`, `ErrNoActiveAccount`, `ErrBindRace`, or a wrapped Directory/Policy error. |
| Constants | `ActionBound "sso_bound"`, `ActionUnknownUser "sso_unknown_user"`, `ActionGranted "role_granted"`, `ActionRevoked "role_revoked"`, `GrantedByPrefix "sso:"`, `GrantedBy(idp)`. |

Audit rows written:

| Action | Org / Tenant | UserID | Actor | Before | After |
|---|---|---|---|---|---|
| `sso_unknown_user` | `Config.Org` or `*` / "" | `unknown` | `anonymous` | — | `idp`, `idp_subject` (never the e-mail) |
| `sso_bound` | account's | account | account | — | `idp`, `idp_subject` |
| `role_granted` | account's | account | account | — | `role`, `scope_type`, `scope_id`, `granted_by` |
| `role_revoked` | account's | account | account | `role`, `scope_type`, `scope_id`, `granted_by` | — |

### 4.5 `provider`

`Provider{ID, Org, Scope, IDP, Issuer, ClientID, Scopes, GroupsClaim, RedirectURIs, SecretRef, Enabled}`.
`ClientID` is both the authorize `client_id` and the id_token audience. There is no secret field.

`Normalize` trims, defaults `Scopes` to `openid email profile` and `GroupsClaim` to `groups`.
`Validate` returns a `*FieldError{Field, Message}` naming the JSON field:

| Field | Rule |
|---|---|
| `org` | required |
| `idp` | `IDPPattern` `^[a-z][a-z0-9-]{0,31}$` |
| `issuer` | absolute http(s) URL |
| `client_id` | required, no whitespace |
| `scopes` | must contain `openid` |
| `groups_claim` | `ClaimPattern` `^[A-Za-z][A-Za-z0-9_.:-]{0,63}$` |
| `secret_ref` | empty or `SecretRefPattern` `^\S{1,512}$` |
| `redirect_uris` | each an absolute http(s) URL |

`Store{List, Get, Put, EnabledByIDP}`: at most one enabled record per idp. `Lookup(store)` and
`Parties(store)` adapt it to the validator and the browser flow.

### 4.6 `scim`

Constants `SchemaUser`, `SchemaGroup`, `SchemaEnterprise`, `SchemaSPConfig`, `SchemaList`,
`SchemaPatchOp`, `SchemaError`; scimTypes `InvalidFilter`, `InvalidSyntax`, `InvalidValue`,
`Uniqueness`, `NoTarget`. `Error{Status, Type, Detail}` is the RFC 7644 §3.12 error (`Err`, `Bad`).

| Function | Contract |
|---|---|
| `ParseEq(filter)` | `attr eq "value"` only; blank is no filter; anything else `InvalidFilter`. |
| `ApplyPatch(res, ops)` | `add` (merges multi-valued attributes without duplicates), `replace`, `remove`; paths `attr`, `a.b`, `attr[sub eq "v"]`, `attr[sub eq "v"].sub`, extension-URN prefixed; no path = object value merged at the root. Empty ops or unknown op: `InvalidSyntax`; `remove` without path: `NoTarget`. |
| `Flatten(res)` | Lower-cased flat map (`username`, `mail`, `givenname`, `department`, …) for attribute mapping. |
| `ActiveOf(res)` | `active` as bool or `"true"/"false"`; present flag; junk is an error. |
| `AnyList`, `KeyOf`, `Lookup`, `Scalar`, `PrimaryValue` | Case-insensitive attribute helpers. |

### 4.7 `memstore`

`Directory` (`NewDirectory`, `PutAccount(a, logins...)`, `PutGroupRole`, `Events`, `Groups`,
`LastLogin`) and `Providers` (`NewProviders`, `ErrDuplicateIDP`). Goroutine-safe, process-local,
for tests, demos and prototypes.

## 5. Security invariants

These hold for every host; tests in the kit enforce them.

1. An e-mail the IdP marks `email_verified: false` never matches an account.
2. An account already bound to a subject is never matched by e-mail for another subject.
3. A non-SSO account, or an SSO account tied to another idp, is never matched by e-mail.
4. Nobody is provisioned; an unknown identity is audited without its e-mail.
5. The subject bind is compare-and-set; a concurrent bind of another subject refuses the login.
6. The group sync only adds or removes grants whose `GrantedBy` is `sso:<idp>`; manual grants are
   never touched or duplicated. Every change is audited in the same transaction.
7. Every mapping passes the host's `ScopePolicy` (no privilege escalation by a mapping row).
8. Mapping rows for another org, idp or group are ignored even if the Directory returns them.
9. State is single use, expires in 10 minutes, and is bound to the idp, client and redirect URI it
   was created for. The PKCE verifier never leaves the server.
10. `return_to` is checked against the provider's redirect allowlist (no open redirect).
11. The nonce is checked when the browser flow is used.
12. Discovery and JWKS fetches are time-bounded; one slow IdP cannot block another.
13. No client secret is stored in a provider record; secrets come from the host's secret store and
    are never logged. A shared `StateStore` must protect `Pending.ClientSecret` (encrypt at rest).

## 6. Configuration

The kit reads no environment variable. HumanifyOS maps its config onto it:

| HumanifyOS key | Kit |
|---|---|
| `CORE_OIDC_ISSUERS` (JSON `idp -> {issuer, audience, groups_claim, jwks_uri?}`) | `oidc.ParseIssuers` → `NewValidator(issuers, …)` |
| `core_oidc_provider` rows | `provider.Store` → `Lookup` / `Parties` |
| Secret Manager | `BrowserDeps.Secrets` |

## 7. Error mapping (recommended; HumanifyOS's answers)

| Kit error | HTTP | HumanifyOS `code` |
|---|---|---|
| `oidc.ErrInvalidToken` | 401 | `invalid_credentials` |
| `link.ErrUnknownUser`, `ErrNoActiveAccount`, `ErrBindRace` | 401 | `invalid_credentials` (one answer, no enumeration) |
| `oidc.ErrBrowserState` | 401 | `invalid_state` |
| `oidc.ErrReturnTo` | 422 | `validation_failed` |
| `oidc.ErrProviderUnavailable` | 503 | `upstream_unavailable` |
| `*provider.FieldError` | 422 | `validation_failed`, pointer `/<Field>` |
| `*scim.Error` | `Status` | SCIM error body (`SchemaError`, `scimType`, `detail`) |
| anything else | 500 | — |

## 8. Operational notes

- **Replicas**: `MemoryStates` is per process. Behind a load balancer without sticky sessions,
  supply a shared `StateStore` (Redis with TTL, or the SQL table in `sql/schema.postgres.sql`).
- **Key rotation** is handled by go-oidc's remote key set (refetch on unknown `kid`).
- **Provider edits** take effect on the next login (config key changes rediscover).
- **Clock skew** is go-oidc's default; inject `WithClock` / `BrowserDeps.Now` in tests.

## 9. Extending

- **SAML**: write `saml.Validate(assertion) (sso.Identity, error)` (e.g. over `crewjam/saml`),
  emitting the NameID as `Subject` and attribute-statement groups; `link` needs no change. Keep it
  in its own sub-package so the base kit's dependency list stays two modules.
- **Another directory**: implement `link.Directory` over any store; `memstore` is a 250-line
  reference, `INTEGRATION.md` shows HumanifyOS's GORM/PostgreSQL one.
- **Provisioning**: wrap `Link`: on `ErrUnknownUser`, create the account and call `Link` again.
  The kit deliberately does not.
