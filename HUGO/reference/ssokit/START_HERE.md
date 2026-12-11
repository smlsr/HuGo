# START HERE — ssokit hand-off

This archive is a self-contained Go module with HumanifyOS's single sign-on code, packaged so
another team, or another AI doing spec work, can design a new application's SSO on it without
access to HumanifyOS.

## What it is

- **`ssokit/`** is a Go module (`go.mod` at its root) that builds and tests on its own:
  `cd ssokit && go test ./...`. It covers:
  - OIDC sign-in: authorization code flow with PKCE, state, nonce and id_token validation;
  - linking an IdP identity to existing accounts;
  - IdP group to role-grant sync;
  - OIDC provider records;
  - the SCIM 2.0 protocol layer.
- **No database, no HTTP routes, no session tokens.** The host application supplies those.
  The storage contracts and a reference PostgreSQL schema are included.
- **Production provenance.** HumanifyOS CORE runs this exact code (`pkg/lib/sso` in the
  HumanifyOS repository), and HumanifyOS's own SSO test suites pass on it.
- **SAML is not implemented.** SPEC §9 describes how a SAML adapter would plug in.

## Reading order

1. `ssokit/README.md` gives the package map and a five-minute usage example.
2. `ssokit/docs/SPEC.md` is the normative specification. It covers scope, flows (Mermaid), every
   exported API, the security invariants, error-to-HTTP mapping and what is out of scope.
3. `ssokit/docs/DATABASE.md` lists what the host must store, method by method, with transaction
   and concurrency rules.
4. `ssokit/sql/schema.postgres.sql` is the reference DDL.
5. `ssokit/docs/INTEGRATION.md` is the host checklist, with HumanifyOS as the worked example.
6. `ssokit/example/main.go` is a runnable server over in-memory stores.
7. `_reference/` holds HumanifyOS's host-side code, read-only. It is not compiled and not part of
   the module (directories starting with `_` are ignored by Go):
   - `_reference/HumanifyOS/` has the adapters (`internal/core/auth/sso`), handlers
     (`internal/core/api`), the provider store, the SCIM server, migrations, the OpenAPI excerpt
     `openapi-sso.yaml` and the technical docs.
   - `_reference/HumanifyOS-UI/` has the React admin provider screens and the login and callback
     pages.

## Writing a spec for a new application

Answer these for the new application. Each points at the section that constrains the answer.

| Decision | Where |
|---|---|
| Which entity is `Org` (customer, workspace) and is there a `Tenant` level? | DATABASE §1, `link.Account` |
| How are accounts created before first login (admin, CSV, SCIM)? The kit never provisions. | SPEC §1, INTEGRATION §1 |
| Role and scope vocabulary, and which group mappings each org may define (`ScopePolicy`)? | SPEC §4.4, §5 items 6–8 |
| Map `link.Directory` onto existing tables, or adopt `schema.postgres.sql`? | DATABASE §4 |
| Static issuers (env JSON) or stored provider records with an admin UI? | SPEC §4.2, §4.5 |
| Secret store for client secrets, or public PKCE clients? | SPEC §4.3, §5 item 13 |
| One replica or several? Several need a shared `StateStore`. | SPEC §8, DATABASE §3 |
| Session token format and what to do when a person has several accounts | SPEC §1 out-of-scope table |
| Error body format, mapped from the kit's errors | SPEC §7 |
| Is SAML needed? | SPEC §9 |

## Verifying the module

```sh
cd ssokit
go vet ./...
go test ./...      # includes portable_test.go: only stdlib, go-oidc and x/oauth2 may be imported
```

Generated from HumanifyOS commit `1dbb20607` on 2026-11-06, module path `github.com/ttec-digital-humanify/ssokit`.
