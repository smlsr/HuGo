# Integrating ssokit into a host application

## 1. Checklist

1. **Accounts exist first.** The kit never creates users. Create them by admin UI, CSV, HR feed
   or SCIM (`scim` package helps), with `auth_type = sso` and the e-mail/UPN the IdP will send.
2. **Storage**: implement `link.Directory` (8 methods) and, for stored providers,
   `provider.Store` (4 methods). Contracts: [DATABASE.md](DATABASE.md). Start with `memstore`.
3. **ScopePolicy**: decide which mapping rows may grant a user of an org. Use `link.AllowAll`
   only if your mapping table cannot reference anything outside the org.
4. **Wire the objects once at startup**:

   ```go
   issuers, err := oidc.ParseIssuers(os.Getenv("MYAPP_OIDC_ISSUERS")) // optional static map
   validator := oidc.NewValidator(issuers, oidc.WithIssuerLookup(provider.Lookup(store)))
   browser := oidc.NewBrowser(oidc.BrowserDeps{
       Parties: provider.Parties(store),
       States:  sharedStates,                    // nil = in-process; see DATABASE.md §3
       Secrets: secretManager.Read,              // nil = public PKCE client
   })
   linker, err := link.New(link.Config{Directory: dir, Policy: policy, NewID: ulidAt})
   ```

5. **Routes** (names are yours; HumanifyOS's in §3):
   - `GET  /auth/sso/start?idp=&return_to=` → `browser.Start` → 302.
   - `GET  /auth/sso/callback?code=&state=` → `browser.Complete` → `validator.Validate(cb.IDP, cb.IDToken, cb.Nonce)` → `linker.Link` → issue session.
   - optional `POST /auth/login {auth_type: sso, idp, id_token, nonce?}` → `Validate` → `Link` → session.
   - provider admin: `GET/POST/PATCH /oidc-providers`, `POST /oidc-providers/{id}:test` →
     `provider.Normalize` + `provider.Validate` + `store.Put`; `oidc.ProbeIssuer` for `:test`.
     Never return `secret_ref` or a secret in a response body.
6. **Errors**: map with `errors.Is` as in [SPEC.md §7](SPEC.md#7-error-mapping-recommended-humanifyoss-answers).
   Answer every link refusal with the same 401 so accounts cannot be enumerated.
7. **Session**: `Link` returns `[]link.Account`. Put your own record in `Account.Host` in the
   Directory and read it back (`a.Host.(MyUser)`) to issue your token without a second read.
   Several accounts: let the person choose (HumanifyOS signs a short-lived ticket).
8. **IdP setup**: register `return_to` as a redirect URI, request `openid email profile` (+ the
   groups scope your IdP needs), emit groups in the claim you set (`groups` Okta, `roles` Entra
   app roles).

## 2. Testing your integration

- Unit: build the `Linker` over `memstore.Directory`, feed it `sso.Identity` values, assert
  accounts, grants (`Directory.Account`) and `Directory.Events()`.
- Validation: the kit's `oidc/testdata/gen.go` shows how to mint signed tokens and a JWKS for an
  `httptest` issuer; `oidc/browser_test.go` is a complete fake IdP (discovery, authorize, token).
- Your Directory: run the same scenarios against your SQL implementation (HumanifyOS:
  `go test -tags db ./internal/core/auth/sso/...`).

## 3. Reference host: HumanifyOS

HumanifyOS CORE runs the kit behind its original API. Nothing in its routes, tables, contracts or
error bodies changed with the extraction.

```mermaid
flowchart LR
    API[internal/core/api<br/>auth.go, oidc.go] --> SVC[internal/core/auth/sso<br/>Service.LoginSSO, Browser]
    SVC --> KO[pkg/lib/sso/oidc]
    SVC --> KL[pkg/lib/sso/link]
    SVC --> DIR[kit.go: directory<br/>link.Directory over Repo]
    DIR --> REPO[storerepo.go: StoreRepo<br/>GORM, PostgreSQL]
    API --> KP[pkg/lib/sso/provider<br/>field rules]
    ADM[internal/admin/dirsync<br/>SCIM server] --> KS[pkg/lib/sso/scim]
    SVC --> ISS[auth.Service.Issue<br/>HumanifyOS session token]
```

| HumanifyOS file | Role |
|---|---|
| `internal/core/auth/sso/login.go` | `Service.LoginSSO`: `Validate` → `linker.Link` → `auth.Service.Issue` or choose-account ticket; metrics `core_auth_login_total{auth_type=sso}` |
| `internal/core/auth/sso/kit.go` | `directory`: `link.Directory` over HumanifyOS's `Repo`, `link.Account.Host = auth.Account` |
| `internal/core/auth/sso/groups.go` | `Service.scopeAllowed`, the `ScopePolicy` (no platform scope; enterprise = own; tenant of own enterprise) |
| `internal/core/auth/sso/browser.go` | Wraps `oidc.Browser`; `Complete` continues into `LoginSSO` |
| `internal/core/auth/sso/validate.go`, `probe.go` | Aliases of the kit (`OIDCValidator = oidc.Validator`), config errors prefixed `CORE_OIDC_ISSUERS` |
| `internal/core/auth/sso/storerepo.go` | SQL: `core_user_auth`, `core_user_role`, `core_user_sso_group`, `core_sso_group_role`, `core_change_log` |
| `internal/core/store/oidc.go` | `core_oidc_provider` store (feeds `IssuerLookup` and `PartySource`) |
| `internal/core/api/auth.go` | `POST /v1/core/auth/login` (sso), `GET /v1/core/auth/sso/start`, `GET /v1/core/auth/sso/callback` |
| `internal/core/api/oidc.go` | `/v1/core/oidc-providers` CRUD and `:test`, rules from `provider` |
| `internal/admin/dirsync/scimpatch.go` | Aliases of `scim` for the admin SCIM server (`scimserver.go`) |
| `migrations/0013_core_users.sql`, `0016_core_shared.sql`, `0040_core_oidc_provider.sql` | The tables |
| HumanifyOS-UI `apps/web/admin/src/modules/sso/*`, `apps/web/admin/src/modules/auth/login/sso-callback.tsx`, `apps/web/quality/src/modules/auth/login/login-screen.tsx` | Admin provider screens, the admin SSO callback page, the end-user login screen |

HumanifyOS specifics a new host does not need: the three-level tenancy (`tid`/`pid`/`sid`) used to
pick the session scope, the GOD-token bridge, and the `idp = "sso"` mapping fallback in
`StoreRepo.GroupRoles`.
