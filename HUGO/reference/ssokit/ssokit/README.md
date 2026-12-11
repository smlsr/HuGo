# ssokit — portable single sign-on for Go services

OIDC sign-in (authorization code + PKCE, id_token validation), account linking with IdP group to
grant sync, OIDC provider records and the SCIM 2.0 protocol layer, extracted from HumanifyOS CORE.
HumanifyOS runs on this code in production; its own tables and routes stay in HumanifyOS.

The kit owns **no database and no HTTP routes**. A host application:

1. implements two interfaces over its own tables: `link.Directory` (accounts, grants, group
   mappings, audit) and `provider.Store` (provider records), or uses `memstore` to start;
2. writes the HTTP handlers (start, callback, provider admin), mapping the kit's errors to its
   error format;
3. issues its own session token for the accounts `link.Linker.Link` returns.

| Package | What it does | Depends on |
|---|---|---|
| `sso` | `Identity`, the hand-off between a protocol and linking | stdlib |
| `oidc` | `Validator` (id_token: signature, issuer, audience, expiry, nonce; per-idp discovery/JWKS cache), `Browser` (start/callback with state, nonce, PKCE S256), `StateStore` + `MemoryStates`, `ProbeIssuer` | go-oidc, oauth2 |
| `link` | `Linker.Link`: match (bound subject, then verified e-mail), bind the subject on first login, sync groups to grants it owns (`granted_by = sso:<idp>`), audit | `sso` |
| `provider` | `Provider` record, `Normalize`/`Validate`, `Store`, adapters to `oidc.IssuerLookup` and `oidc.PartySource` | `oidc` |
| `scim` | SCIM 2.0 schema URNs, error body, `eq` filters, PATCH (`add`/`replace`/`remove`, value filters, enterprise extension), attribute flattening | stdlib |
| `memstore` | In-memory `link.Directory` and `provider.Store` | `link`, `provider` |
| `example` | A runnable net/http server over `memstore` | all |

Only the standard library, `github.com/coreos/go-oidc/v3` and `golang.org/x/oauth2` are imported;
`portable_test.go` fails the build otherwise.

## Five-minute use

```go
providers := memstore.NewProviders()                    // or your provider.Store over SQL
providers.Put(ctx, provider.Normalize(provider.Provider{
    ID: "p1", Org: "acme", IDP: "okta", Issuer: "https://acme.okta.com", ClientID: "0oa1",
    RedirectURIs: []string{"https://app.example/sso/callback"}, Enabled: true,
}))

browser   := oidc.NewBrowser(oidc.BrowserDeps{Parties: provider.Parties(providers)})
validator := oidc.NewValidator(nil, oidc.WithIssuerLookup(provider.Lookup(providers)))
linker, _ := link.New(link.Config{Directory: myDirectory, Policy: myScopePolicy})

// GET /sso/start
url, err := browser.Start(ctx, "okta", "https://app.example/sso/callback")   // 302 to url
// GET /sso/callback?code&state
cb, err := browser.Complete(ctx, code, state)
id, err := validator.Validate(ctx, cb.IDP, cb.IDToken, cb.Nonce)
accounts, err := linker.Link(ctx, id)                  // then issue YOUR session for accounts[0]
```

Run the example against a real IdP:

```sh
go run ./example -issuer https://acme.okta.com -client-id 0oa1 \
  -redirect-uri http://localhost:8080/sso/callback -email you@acme.example \
  [-client-secret-file ./secret.txt] [-group Agents]
```

It prints the validated identity, the linked account with its synced grants, and the audit rows.

## Documents

- [`docs/SPEC.md`](docs/SPEC.md) — architecture, flows, every exported API, security invariants,
  error to HTTP mapping, what is out of scope (SAML, session tokens, SCIM storage).
- [`docs/DATABASE.md`](docs/DATABASE.md) — the storage contract: each interface method, its
  transaction and concurrency rules, and the tables behind it.
- [`sql/schema.postgres.sql`](sql/schema.postgres.sql) — reference PostgreSQL DDL a host can adopt
  or map to its existing tables.
- [`docs/INTEGRATION.md`](docs/INTEGRATION.md) — step-by-step host integration, with HumanifyOS as
  the worked reference.

## Tests

```sh
go test ./...          # recorded id_tokens + JWKS in oidc/testdata, a fake IdP over httptest
(cd oidc && go run testdata/gen.go)   # regenerate the tokens (fresh key, thrown away)
```
