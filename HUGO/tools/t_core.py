from common import T, REG, BASE
from model import api as API

# ---------------------------------------------------------------- skeleton processes (still G0)
T("INF-CLOUD-SKELETON", "hugo-cloud skeleton: four roles, planned router, compose service", "INF", 10,
  "The infra gate proves routes from outside, so the cloud binary must exist and answer on every documented path before any handler is written; planned operations answer 501 until their ticket lands.",
  "cmd/hugo-cloud/", [
   "cmd/hugo-cloud/main.go :: cobra root with `serve --role api|hub|scheduler|worker`, `migrate`, `seed`; loads config, telemetry, secrets; graceful shutdown",
   "cmd/hugo-cloud/wire.go :: append-only composition root: one `register(func(*App))` line per feature ticket",
   "internal/cloud/app/app.go :: `App` holding ports (repos, secrets, blobs, bus, clock, enforcer), the Chi router with httpx middleware, the generated strict handler and the planned fallback",
   "deploy/compose/services.d/cloud.yaml :: services hugo-cloud-api, hugo-cloud-hub, hugo-cloud-scheduler, hugo-cloud-worker with healthchecks and a migrate job",
   "scripts/ready.d/10-cloud.sh :: `/healthz` and `/readyz` of each role and a 501 probe of one planned operation through the ingress"],
  ["Given the stack is up, when `GET /api/v1/bots` is called before API-BOTS lands, then the response is 501 problem+json `not_implemented` with `x-ticket: API-BOTS`.",
   "!Given an unknown `--role`, when serve starts, then it exits 2 listing the valid roles."],
  ["CON-CODEGEN", "CON-HTTPX", "INF-TELEMETRY-GO", "INF-MIGRATE", "INF-SECRETS"], process="hugo-cloud-api",
  verify=f"`curl -sk -o /dev/null -w '%{{http_code}}' {BASE}/api/v1/bots` prints 501 and `{BASE}/healthz` carries `X-Hugo-Version`.", basis="composition root and router")

T("INF-HUGOD-SKELETON", "hugod skeleton: local API on socket and loopback, bot store", "INF", 10,
  "The bot daemon serves the same generated interfaces as the cloud; standing it up early fixes the parity rule and gives every bot-side ticket a place to register.",
  "cmd/hugod/", [
   "cmd/hugod/main.go :: `hugod serve` binding 127.0.0.1:7717 and a Unix socket (named pipe on Windows), per-install token in the keychain, data dir `~/.hugo/`",
   "cmd/hugod/wire.go :: append-only composition root",
   "internal/bot/app/app.go :: `App` with SQLite repos, ports, the same strict handler and planned fallback as the cloud",
   "deploy/compose/services.d/hugod.yaml :: a `hugod` container for the local stack with a persistent volume",
   "scripts/ready.d/20-hugod.sh :: `/healthz` over the socket and loopback, token required for `/api/v1/*`"],
  ["Given hugod is running, when `GET /api/v1/bots` is called over the socket with the install token, then the planned 501 is returned.",
   "!Given no token, when the same call is made on loopback, then the response is 401 `invalid_credentials`."],
  ["CON-CODEGEN", "CON-HTTPX", "INF-TELEMETRY-GO", "INF-MIGRATE"], process="hugod",
  verify="`docker compose exec hugod hugo --socket /run/hugo/hugod.sock version` prints the 5-part version.", basis="composition root and listeners")

T("INF-FLEET", "Fleet prober and GET /api/v1/healthz?all=true", "INF", 10,
  "Version parity across services is how a half-finished deploy is detected; the fleet report is also the infra gate's proof that everything is up.",
  "internal/cloud/fleet/", [
   "internal/cloud/fleet/registry.go :: ordered target registry from VERSIONING.md V4 (api self, hub, scheduler, worker, web, bifrost, otel optional, fakes optional non-prod) with the endpoint override key",
   "internal/cloud/fleet/prober.go :: concurrent probes, 2,500 ms timeout, 5 s cache with single-flight, VersionMatch and Rollup from V8.4, heartbeat section for devices and companions (excluded from rollups, decision D-V6)",
   "internal/cloud/fleet/handler.go :: `getFleetHealth`: unauthenticated, `public_detail` redaction, 60 requests per minute per IP, 503 `FLEET_UNAVAILABLE` on total failure",
   "internal/cloud/fleet/fleet_test.go :: required down gives degraded, optional down omitted, parity by version and short hash but never by `dev`, cache, rate limit"],
  ["Given all services run one build, when `GET /api/v1/healthz?all=true` is called, then `allUp` and `allVersionMatch` are true and every row has a 5-part version.",
   "!Given the worker is stopped, when called, then its row is `down` with version `unreachable`, status is `degraded` and the HTTP status is still 200.",
   "~Given 61 anonymous calls in a minute from one IP, when the 61st arrives, then it gets 429 `RATE_LIMITED` with Retry-After."],
  ["INF-CLOUD-SKELETON", "INF-COMPOSE-BIFROST", "INF-COMPOSE-OTEL", "INF-WEB-WORKSPACE"], api=["getFleetHealth"],
  metrics=["hugo.fleet.version_match:gauge:1"], config=["health.public_detail", "fleet.endpoints"], basis="prober with cache and redaction")
REG["G0-GATE"]["blockers"] += ["INF-FLEET", "INF-HUGOD-SKELETON"]

# ---------------------------------------------------------------- DB
def DB(id, summary, mig, tables, hours, why, extra=(), blockers=()):
    T(id, summary, "DB", hours, why, f"internal/store/{id.lower().replace('db-', '')}/", [
        f"db/migrations/{mig}.sql :: live copy of the pack migration for tables {', '.join(tables)}; keep it expand-only",
        f"internal/store/{id.lower().replace('db-', '')}/models.go :: GORM models for those tables with ULID primary keys, `account_id` on every tenant row and a `Dialect` switch for SQLite",
        f"internal/store/{id.lower().replace('db-', '')}/repo.go :: repository implementations of the PORTS.md interfaces; every query takes `account_id` from context and refuses when it is absent",
        f"internal/store/{id.lower().replace('db-', '')}/repo_test.go :: runs the core conformance suite on Postgres (`-tags db`) and SQLite, plus a cross-tenant read test",
        *extra],
      ["Given the migration is applied, when the conformance suite runs on Postgres and on SQLite, then every case passes on both.",
       "!Given a context for account globex, when a repository reads an acme row by id, then it returns `ports.ErrNotFound`.",
       "~Given the migration runs twice, when it finishes, then no error is raised and the schema is unchanged."],
      ["CON-PORTS-CORE", "INF-MIGRATE", *blockers], migration=f"db/migrations/{mig}.sql", test=f"go test -tags db ./internal/store/{id.lower().replace('db-', '')}/...",
      basis=f"{len(tables)} tables with repositories on two dialects")

DB("DB-CORE", "Store: accounts, users, grants, sessions, API keys, SSO tables", "0001_core",
   ["accounts", "users", "memberships", "grants", "sessions", "api_keys", "oidc_providers", "sso_group_mappings", "sso_states", "casbin_rule", "push_tokens"], 12,
   "Identity, tenancy and grants are read on every request; a missing index or a repository that forgets the account filter is a tenant leak.")
DB("DB-DEVICES", "Store: devices, links, event log, commands, leases, blobs", "0002_devices_sync",
   ["devices", "device_links", "device_events", "commands", "bot_leases", "blobs"], 10,
   "The two sync logs and the lease table carry every remote action; their keys are what make upload and command delivery idempotent.")
DB("DB-BOTS", "Store: bots, channels, conversations, messages, runs, memory", "0003_bots",
   ["bots", "bot_grants", "channels", "channel_members", "conversations", "messages", "runs", "tool_calls", "assignments", "memory_files", "memory_journal"], 14,
   "These are the tables both the bot and the cloud hold; one model package on two dialects is what lets a companion take over with the same history.")
DB("DB-APPROVALS", "Store: approvals, policy rules, audit hash chain", "0004_approvals_audit",
   ["approvals", "policy_rules", "audit_events"], 8,
   "Approvals and the audit trail are the evidence that a bot asked before acting; the audit table is append-only and hash-chained so tampering shows.",
   extra=["internal/store/approvals/audit_chain.go :: append computing `hash = sha256(hash_prev || canonical row)` in one transaction and a `Verify(accountID)` walker"])
DB("DB-ROUTINES", "Store: routines, triggers, runs with unique fire ids", "0005_routines",
   ["routines", "routine_triggers", "routine_runs", "routine_items", "webhook_endpoints", "inbound_emails"], 8,
   "The unique index on fire_id is the single mechanism that stops a routine running twice across cloud, host and companion.",
   extra=["internal/store/routines/claim.go :: `ClaimFire` as `INSERT … ON CONFLICT DO NOTHING` returning whether this caller won"])
DB("DB-MCP-SKILLS", "Store: MCP servers, skills, teach recordings, plugins, registry", "0006_mcp_skills_plugins",
   ["mcp_servers", "mcp_gateway_connections", "skills", "skill_revisions", "teach_recordings", "plugins_installed", "publishers", "publisher_keys", "registry_plugins", "registry_versions"], 12,
   "Capabilities a bot can use are configuration that syncs to every device; versions on these rows are what conflict detection relies on.")
DB("DB-COMPUTERS", "Store: computers, sign-in requests, plans, entitlement overrides", "0007_computers_plans",
   ["computers", "sign_in_requests", "plans", "account_entitlement_overrides", "key_escrow"], 8,
   "Named companions and the limits on them are account settings enforced at create time; the plan and override tables are the source of those limits.")
DB("DB-BILLING", "Store: price list, virtual keys, balances, usage ledger, invoices", "0008_billing",
   ["price_list", "virtual_keys", "credit_balances", "usage_ledger", "invoices"], 8,
   "Inference is sold from these tables; reserve and settle must be atomic or accounts overdraw.",
   extra=["internal/store/billing/ledger.go :: `Reserve`, `Settle`, `Release` in single transactions with `SELECT … FOR UPDATE` on the balance row"])

# ---------------------------------------------------------------- AUTH (ssokit + Casbin, rules 21-22, section 15)
T("AUTH-CASBIN-MODEL", "Casbin model, policy.csv, migration and casbin_rule seed", "AUTH", 6,
  "Authorization is decided in one place from one policy file; until the model and rows exist no route can be protected and every API ticket would invent checks.",
  "config/casbin/", [
   "config/casbin/model.conf :: RBAC with domains: r = sub, dom, obj, act; p = sub, dom, obj, act, eft; g = _, _, _; deny overrides; keyMatch2 on obj",
   "config/casbin/policy.csv :: live copy of the pack file generated from the role x object x action matrix in AUTH-TENANCY.md",
   "internal/authz/load/load.go :: loads `p` rows into `casbin_rule` by migration and by `make seed`, replacing only `p` rows",
   "internal/authz/load/load_test.go :: row count equals the matrix, reload is idempotent"],
  ["Given the policy file, when it is loaded twice, then `casbin_rule` holds exactly one `p` row per matrix cell.",
   "!Given a policy row naming a role that is not in the role list, when load runs, then it fails naming the row."],
  ["DB-CORE"], test="go test ./internal/authz/load/...", basis="model file and loader")

T("AUTH-ENFORCER", "Casbin enforcer, middleware, watcher and /me/permissions", "AUTH", 12,
  "Every API ticket calls this middleware; if it is late or wrong, either nothing is protected or every handler grows its own role check.",
  "internal/authz/enforcer/", [
   "internal/authz/enforcer/enforcer.go :: one `casbin.SyncedEnforcer` with the GORM adapter; `Enforce(sub, dom, obj, act)`; Postgres LISTEN/NOTIFY watcher so every replica reloads on policy or grant change",
   "internal/authz/enforcer/middleware.go :: reads `x-authz` for the matched operation from the generated table and enforces with dom `acct:<id>`; other tenant's object gives 404, visible but not permitted gives 403; audits refusals",
   "internal/authz/enforcer/me.go :: handlers `getMe` and `getMyPermissions` (the allowed obj and act pairs for the caller, answered by the same enforcer)",
   "internal/authz/enforcer/enforcer_test.go :: allow, deny, cross-tenant 404, watcher reload within 2 s"],
  ["Given seeded `viewer@acme.test`, when it calls a `bot write` operation, then the middleware answers 403 and the handler does not run.",
   "!Given a grant is revoked on replica A, when replica B enforces within 2 s, then it denies.",
   "~Given an operation with `security: []`, when called without a session, then the middleware does not enforce and the handler runs."],
  ["AUTH-CASBIN-MODEL", "INF-CLOUD-SKELETON"], api=["getMe", "getMyPermissions"], metrics=["hugo.authz.decisions:counter:1"], basis="enforcer, middleware, watcher")

T("AUTH-MATRIX-TEST", "Generated policy matrix test for every role and cell", "AUTH", 6,
  "A matrix that is only a document drifts from the policy file; a generated test that asserts every cell for every role, allow and deny, keeps them identical.",
  "internal/authz/matrix/", [
   "internal/authz/matrix/gen.go :: `go generate` reads the matrix table in `docs/spec/AUTH-TENANCY.md` and writes `matrix_gen_test.go`",
   "internal/authz/matrix/matrix_gen_test.go :: one subtest per role x obj x act asserting allow or deny against the real model and policy.csv"],
  ["Given the matrix and policy agree, when the test runs, then every cell passes for all six roles.",
   "!Given a `p` row is added to policy.csv without a matrix cell, when the test runs, then it fails naming the row."],
  ["AUTH-CASBIN-MODEL"], test="go generate ./internal/authz/matrix/... && go test ./internal/authz/matrix/...", basis="generator plus test")

T("AUTH-XAUTHZ-LINT", "x-authz lint and generated operation-to-policy table", "AUTH", 5,
  "The middleware enforces what the document declares; an operation without `x-authz` would be silently open.",
  "scripts/openapi/authz/", [
   "scripts/openapi/authz/lint.go :: fails any operation lacking `x-authz` unless it has `security: []` with `x-public-reason`; checks every obj and act exists in the matrix",
   "scripts/openapi/authz/gen.go :: writes `api/gen/authz.gen.go` mapping operationId to obj and act",
   "scripts/openapi/authz/lint_test.go :: fixtures for each failure"],
  ["Given the seeded document, when the lint runs, then it passes and the generated table has one entry per protected operation.",
   "!Given an operation with obj `bots` (not in the matrix), when it runs, then it fails naming the operation."],
  ["CON-OPENAPI-SYNC", "AUTH-CASBIN-MODEL"], test="go test ./scripts/openapi/authz/...", basis="lint plus generator")

T("AUTH-SSOKIT-DEP", "Add ssokit, directory skeleton and login telemetry spans", "AUTH", 6,
  "Sign-in is the owner's ssokit and nothing else; wiring the module and the portability test first keeps any other auth library from entering.",
  "internal/auth/kit/", [
   "internal/auth/kit/kit.go :: imports `github.com/ttec-digital-humanify/ssokit` (GOPRIVATE configured in `make/core`), builds `oidc.Validator` and `oidc.Browser` from config, wraps Start, Complete and Link in spans `hugo.auth.*`",
   "internal/auth/kit/errors.go :: the error mapping from AUTH-TENANCY.md S4 (one 401 body for every link refusal)",
   "internal/auth/kit/kit_test.go :: runs the Linker over `memstore` with the recorded tokens",
   "scripts/lint/authlibs.sh :: fails the build if any other auth library is imported"],
  ["Given the recorded good token, when the Linker runs over memstore, then it returns the bound account.",
   "!Given `ErrUnknownUser`, `ErrNoActiveAccount` or `ErrBindRace`, when mapped, then all three give the identical 401 `invalid_credentials` body.",
   "!Given an import of a third-party auth SDK, when `scripts/lint/authlibs.sh` runs, then it fails naming the import."],
  ["DB-CORE", "INF-FAKES-IDP"], metrics=["hugo.auth.logins:counter:1"], vendors=["ssokit"],
  traps="The kit was not attached to the pack; obtain module access (GOPRIVATE) and copy it unchanged to HUGO/reference/ssokit before starting. Never fork or edit it.")

T("AUTH-DIRECTORY", "link.Directory over HUGO tables with ScopePolicy", "AUTH", 12,
  "The kit matches and binds identities through this adapter; the transaction rules here are the security invariants of sign-in.",
  "internal/auth/directory/", [
   "internal/auth/directory/directory.go :: the eight `link.Directory` methods over users, memberships, grants, sso_group_mappings and audit_events in the transactions DATABASE.md requires; subject bind is compare-and-set",
   "internal/auth/directory/scope.go :: `ScopePolicy`: no platform scope from a mapping, own account only, role must exist in policy.csv",
   "internal/auth/directory/directory_db_test.go :: the kit's scenarios over SQL (`-tags db`): unverified email never matches, bound account not matched by email for another subject, group sync touches only `granted_by = sso:<idp>`"],
  ["Given an account bound to subject A, when subject B presents the same verified email, then no match is made and an audit row is written without the email.",
   "!Given a mapping row for another account, when group sync runs, then it is ignored.",
   "~Given two concurrent first logins binding different subjects, when both commit, then exactly one succeeds and the other login is refused."],
  ["AUTH-SSOKIT-DEP"], test="go test -tags db ./internal/auth/directory/...", basis="eight methods with transaction rules")

T("AUTH-PROVIDER-STORE", "provider.Store and the shared SSO StateStore", "AUTH", 8,
  "With more than one API replica the login state must be shared and encrypted, and provider records must never carry a secret.",
  "internal/auth/providers/", [
   "internal/auth/providers/store.go :: the four `provider.Store` methods over `oidc_providers`; `secret_ref` only, resolved through `ports.Secrets`",
   "internal/auth/providers/state.go :: `oidc.StateStore` over `sso_states` with 10-minute TTL, single use, `Pending.ClientSecret` encrypted with the KMS `tokens` key",
   "internal/auth/providers/providers_test.go :: single use, expiry, encryption at rest, no secret in any returned record"],
  ["Given a state is consumed, when it is presented again, then the store returns not found.",
   "!Given a provider record is read through the API layer, when serialized, then it contains no `secret_ref` value and no client secret."],
  ["AUTH-SSOKIT-DEP"], basis="two stores")

T("AUTH-START-CB", "SSO start and callback handlers, session issuer, refresh", "AUTH", 12,
  "This is the browser login path every persona uses in verification; state, nonce, PKCE and the redirect allowlist are what stop login CSRF and open redirects.",
  "internal/auth/web/", [
   "internal/auth/web/start.go :: `ssoStart`: validates `return_to` against the provider allowlist, calls Browser.Start, 302 to the IdP",
   "internal/auth/web/callback.go :: `ssoCallback`: Browser.Complete, Linker.Link, then a session or the chooser ticket",
   "internal/auth/web/session.go :: issues a 15-minute access JWT (EdDSA) plus a rotating refresh token stored hashed in `sessions`; `refreshSession`",
   "internal/auth/web/web_test.go :: full flow against the fake IdP, bad state, bad return_to, replayed code"],
  ["Given login_hint owner@acme.test, when start then callback complete against the fake IdP, then a session for account acme is issued and `GET /api/v1/me` returns that user.",
   "!Given `return_to=https://evil.example`, when start is called, then the response is 422 `validation_failed` pointing at `/return_to`.",
   "!Given a callback with a consumed state, when called, then the response is 401 `invalid_state`."],
  ["AUTH-DIRECTORY", "AUTH-PROVIDER-STORE", "INF-CLOUD-SKELETON"], api=["ssoStart", "ssoCallback", "refreshSession"],
  verify=f"open `{BASE}/api/v1/auth/sso/start?idp=fake&return_to={BASE}/&login_hint=owner@acme.test` in a browser on the seeded stack; land on the roster signed in as owner@acme.test.", basis="three handlers and token issue")

T("AUTH-LOGIN-CHOOSER", "Token login, account chooser and logout with revocation", "AUTH", 8,
  "Native clients sign in with an id_token and people with two accounts must choose; logout has to revoke the refresh token everywhere.",
  "internal/auth/token/", [
   "internal/auth/token/login.go :: `login` with `{auth_type: sso, idp, id_token, nonce}` and, in local, ci and dev only, `{auth_type: test, token}`",
   "internal/auth/token/chooser.go :: `chooseAccount` consuming a signed 5-minute chooser ticket listing account ids",
   "internal/auth/token/logout.go :: `logout` revoking the session row and publishing `session.revoked`",
   "internal/auth/token/token_test.go :: multi-account token, expired ticket, revoked refresh"],
  ["Given the recorded multi-account token, when login is called, then a chooser ticket with two accounts is returned and choosing acme issues a session.",
   "!Given a refresh token after logout, when refresh is called, then the response is 401 `invalid_credentials`."],
  ["AUTH-START-CB"], api=["login", "chooseAccount", "logout"], basis="three handlers")

T("AUTH-PROVIDER-API", "OIDC provider admin API with issuer probe", "AUTH", 8,
  "Organizations bring their own IdP; the admin API must validate records, probe issuers and never return a secret reference.",
  "internal/auth/provideradmin/", [
   "internal/auth/provideradmin/handlers.go :: list, create, update with `provider.Normalize` and `Validate` (FieldError to 422 with pointer), test via `oidc.ProbeIssuer` time-bounded to 5 s",
   "internal/auth/provideradmin/handlers_test.go :: validation errors, probe success and timeout, secret never returned"],
  ["Given a valid record pointing at the fake IdP, when `testOidcProvider` is called, then it reports discovery and JWKS reachable.",
   "!Given an issuer URL that does not answer in 5 s, when test is called, then the response is 503 `upstream_unavailable`."],
  ["AUTH-PROVIDER-STORE", "AUTH-ENFORCER"], api=API.ops_of("oidc"), basis="four operations")

T("AUTH-GRANT-SYNC", "Grants to Casbin g rows in the same transaction", "AUTH", 8,
  "Role assignments have one source, the grants table; writing the `g` row in the same transaction is what stops a user holding a role the grants table no longer shows.",
  "internal/authz/grants/", [
   "internal/authz/grants/sync.go :: `Apply(tx, grant)` writes or deletes `g, user:<id>, role:<role>, <scope_type>:<scope_id>` with the grant, then NOTIFY; used by manual grants and by `Directory.ApplySync`",
   "internal/authz/grants/backfill.go :: rebuilds every `g` row from grants (run by seed and by a repair command)",
   "internal/authz/grants/sync_test.go :: same-transaction rollback, SSO sync only touches its own grants"],
  ["Given a grant insert rolls back, when the transaction ends, then no `g` row exists.",
   "!Given a manual grant and an SSO sync removing the user's group, when sync runs, then the manual grant and its `g` row remain."],
  ["AUTH-ENFORCER", "AUTH-DIRECTORY"], basis="sync plus backfill")

T("AUTH-APIKEYS", "Account API keys with scopes", "AUTH", 8,
  "Automation and inference-only customers authenticate with keys; scopes must map one to one onto Casbin permissions so a key can never exceed its creator.",
  "internal/auth/apikeys/", [
   "internal/auth/apikeys/keys.go :: create returns `hugo_sk_…` once, stores a SHA-256 hash, scopes validated against the matrix and capped by the creator's permissions",
   "internal/auth/apikeys/authn.go :: bearer authenticator resolving a key to subject `key:<id>` with its scopes as Casbin rows",
   "internal/auth/apikeys/handlers.go :: list, create, revoke",
   "internal/auth/apikeys/keys_test.go :: scope cap, revoke takes effect within 2 s, hash only at rest"],
  ["Given a key scoped `inference:use`, when it calls `listBots`, then the response is 403.",
   "!Given a member tries to mint a key with `member admin`, when create is called, then the response is 422 naming the scope."],
  ["AUTH-ENFORCER"], api=API.ops_of("apikeys"), basis="keys, authenticator, three handlers")

T("AUTH-DEVICE-CRED", "Device link flow and Ed25519 device credentials", "AUTH", 12,
  "A bot is a device with a key; linking by code and proving the key on every tunnel connect is what stops a stolen token impersonating a bot.",
  "internal/auth/devices/", [
   "internal/auth/devices/link.go :: `startDeviceLink` (stores public key, returns user code and verification URL), `approveDeviceLink` (signed-in user binds it to the account), `pollDeviceLink` (returns the device credential after a signed proof)",
   "internal/auth/devices/challenge.go :: `Verify(nonce, deviceID, serverName, sig)` used by the tunnel hub; rejects revoked devices",
   "internal/auth/devices/handlers.go :: list, get, revoke (publishes `device.revoked`)",
   "internal/auth/devices/devices_test.go :: happy link, expired code, wrong signature, revoked device"],
  ["Given a device starts a link and owner@acme.test approves the code, when the device polls with a valid proof, then it receives a credential bound to account acme.",
   "!Given a poll signed by a different key, when called, then the response is 401 and the link stays pending.",
   "~Given a code older than 10 minutes, when approved, then the response is 410 `link_expired`."],
  ["AUTH-ENFORCER", "DB-DEVICES"], api=API.ops_of("devices"), basis="link flow and challenge")

T("AUTH-SCIM-USERS", "SCIM 2.0 Users provisioning", "AUTH", 10,
  "Accounts must exist before first login and enterprise customers provision by SCIM; the kit supplies the protocol layer and this ticket the server.",
  "internal/auth/scim/users/", [
   "internal/auth/scim/users/handlers.go :: list with `eq` filters, create, get, patch, delete over users and memberships using `scim.Flatten` and the SCIM error body; bearer is an API key with scope `scim:admin`",
   "internal/auth/scim/users/handlers_test.go :: create, duplicate gives 409 SCIM error, deactivate via PATCH active false"],
  ["Given a SCIM create for dana@acme.test, when it completes, then a user with `auth_type: sso` exists in account acme and can sign in through the IdP.",
   "!Given a duplicate userName, when create is called, then the response is 409 with the SCIM `uniqueness` error body."],
  ["AUTH-APIKEYS", "AUTH-DIRECTORY"], api=["scimListUsers", "scimCreateUser", "scimGetUser", "scimPatchUser", "scimDeleteUser"], basis="five operations")

T("AUTH-SCIM-GROUPS", "SCIM 2.0 Groups mapped to grants", "AUTH", 8,
  "Group membership pushed by SCIM must become grants through the same path as login group sync, or roles differ by provisioning route.",
  "internal/auth/scim/groups/", [
   "internal/auth/scim/groups/handlers.go :: list, create, patch (add and remove members), delete; membership changes go through `grants.Apply` with `granted_by = sso:<idp>`",
   "internal/auth/scim/groups/handlers_test.go :: add member grants the mapped role; remove revokes only SSO-owned grants"],
  ["Given a PATCH adding a user to `hugo-admins`, when it completes, then the user holds role admin in acme and the enforcer allows `member admin`.",
   "!Given a group with no mapping, when members are added, then no grant is created and the response is still 200."],
  ["AUTH-SCIM-USERS", "AUTH-GRANT-SYNC"], api=["scimListGroups", "scimCreateGroup", "scimPatchGroup", "scimDeleteGroup"], basis="four operations")

# ---------------------------------------------------------------- ENG
def ENG(id, name, pkg, hours, why, detail, neg, vendors=()):
    T(id, f"Engine driver: {name}", "ENG", hours, why, f"internal/engine/{pkg}/", [
        f"internal/engine/{pkg}/driver.go :: `ports.Driver` implementation: {detail}",
        f"internal/engine/{pkg}/map.go :: request and response mapping between `ports.TurnRequest`/`Message` and the provider wire format, including tool calls, images and usage",
        f"internal/engine/{pkg}/driver_test.go :: recorded-HTTP tests under `fixtures/data/engines/{pkg}/` and the engine conformance suite"],
      [f"Given the recorded exchange, when the {name} driver streams a turn with one tool, then the conformance suite passes and usage is reported.", "!" + neg],
      ["CON-PORTS-ENGINE"], vendors=list(vendors), fixtures=f"Recorded HTTP under fixtures/data/engines/{pkg}/; no live vendor.", basis="one adapter with recorded tests")

ENG("ENG-ANTHROPIC", "Anthropic API", "anthropic", 8, "Bots must run on the user's own Anthropic key with native tool use and vision.", "Messages API streaming with the official Go SDK, key from `ports.Secrets`", "Given a 401 from the provider, when Stream returns, then the error is `engine.ErrAuth` and the key value appears in no log line.", ["Anthropic API"])
ENG("ENG-OPENAI", "OpenAI API", "openai", 8, "Bots must run on the user's own OpenAI key.", "Responses API streaming with the official Go SDK", "Given a 429 with Retry-After, when Stream returns, then the error is `engine.ErrRateLimited` carrying the delay.", ["OpenAI API"])
ENG("ENG-GOOGLE", "Google Gemini API", "google", 8, "Bots must run on the user's own Gemini key.", "generateContent streaming with `google.golang.org/genai`", "Given a safety block, when Stream returns, then the final message carries `stop_reason: blocked` and no partial tool call.", ["Gemini API"])
ENG("ENG-COMPAT", "OpenAI-compatible endpoints (Ollama, vLLM, OpenRouter)", "openaicompat", 8, "Local and self-hosted models are reached through one generic driver with a base URL.", "Chat Completions streaming against any base URL, optional key, model list from `/v1/models`", "Given a server without tool-call support, when a turn with tools is sent, then the driver returns `engine.ErrNoToolSupport` before streaming.")
ENG("ENG-HUGOINF", "HUGO Inference via hugo-cloud", "hugoinference", 6, "New accounts chat with no key setup through HUGO Inference; this driver is the default.", "OpenAI-compatible calls to `/api/v1/inference/*` with the device token and `X-Hugo-Run` header for metering", "Given a 402 `insufficient_credit`, when Stream returns, then the error is `engine.ErrNoCredit` and the run posts a top-up card instead of retrying.")
ENG("ENG-ACP", "Agent CLIs over ACP, behind a per-provider flag", "acp", 12, "Some users want bots on a signed-in agent CLI; it must be isolated and off unless its flag is on.", "spawns an ACP agent process, exposes HUGO tools to it as an MCP server, wraps the process in bubblewrap on Linux; disabled unless `engine.acp.<provider>.enabled`", "Given the provider flag is off, when a bot selects that engine, then the model picker hides it and a direct call returns `engine.ErrDisabled`.")

T("ENG-CATALOG", "Engine registry, model roles and capability checks", "ENG", 8,
  "A bot has main, computer, approval and upkeep model roles; the registry decides which engine serves each and rejects a role the model cannot do.",
  "internal/engine/registry/", [
   "internal/engine/registry/registry.go :: engine instances from config and secrets, `For(ModelRef)`, model catalog cache with 10-minute refresh",
   "internal/engine/registry/roles.go :: validation of `ModelRoles` (computer role needs vision, main needs tool calls) and the fallback rules in DOMAIN-FLOWS.md",
   "internal/engine/registry/registry_test.go :: role validation and catalog refresh with the fake engine"],
  ["Given a bot whose computer role names a text-only model, when the bot is saved, then validation fails naming the role and the missing capability.",
   "!Given an engine whose key is missing, when its models are listed, then the engine shows `unavailable` with reason `no_key` rather than an empty list."],
  ["CON-PORTS-ENGINE"], basis="registry and validation")

# ---------------------------------------------------------------- RUN
T("RUN-EVENTS", "Bot event log: append, sequence and local fan-out", "RUN", 8,
  "Everything a bot does becomes an event with a per-device sequence; the UI, sync and audit all read this one log, so ordering bugs here appear everywhere.",
  "internal/bot/eventlog/", [
   "internal/bot/eventlog/log.go :: `Append(event)` assigning a monotonic `seq` in SQLite inside the caller's transaction, folding deltas into final messages, carrying the current fence",
   "internal/bot/eventlog/fanout.go :: in-process subscriptions by bot and conversation with replay from a cursor",
   "internal/bot/eventlog/log_test.go :: ordering under concurrency, replay, fence stamping"],
  ["Given 1,000 concurrent appends, when they finish, then seq values are 1 to 1,000 with no gap or duplicate.",
   "!Given a subscriber with cursor 500, when it connects, then it receives 501 onward exactly once."],
  ["CON-EVENTS", "CON-PORTS-CORE"], metrics=["hugo.sync.lag_seconds:gauge:s"], basis="append and fan-out")

T("RUN-CONTEXT", "Context assembly and compaction", "RUN", 10,
  "What the model sees decides what it does; assembly must be deterministic and bounded, and old screenshots must not blow the window.",
  "internal/agent/contextasm/", [
   "internal/agent/contextasm/assemble.go :: builds system blocks from SOUL.md, MEMORY.md, shared memory, the skills index, granted tool specs and channel instructions; wraps untrusted text in labelled blocks",
   "internal/agent/contextasm/compact.go :: summarizes turns beyond the budget with the upkeep model, replaces all but the last three screenshots with placeholders, truncates tool results over 64 KB to head, tail and a file pointer",
   "internal/agent/contextasm/assemble_test.go :: golden contexts for the seeded bot and compaction thresholds"],
  ["Given the seeded bot atlas, when context is assembled twice, then the two requests are byte-identical.",
   "!Given a 200 KB tool result, when appended, then the context holds a head, a tail and a workspace file path and the full text is in that file."],
  ["CON-PORTS-ENGINE", "CON-PORTS-CORE"], basis="assembly and compaction with goldens")

T("RUN-LOOP", "The run loop with tool dispatch through the policy gate", "RUN", 14,
  "This is the agent: stream a turn, gate each tool call, dispatch, record, repeat. Every capability ticket plugs into it.",
  "internal/agent/loop/", [
   "internal/agent/loop/runner.go :: `Execute(ctx, run)` as specified in DESIGN.md section 5: step limit, delta forwarding to the event log, policy.Decide before every call, approvals.Await on ask, audit record, compaction",
   "internal/agent/loop/dispatch.go :: tool registry (`Register(name, handler, annotations)`) that built-in tools, skills and MCP sessions add to",
   "internal/agent/loop/queue.go :: one run at a time per conversation, any number of conversations in parallel, cancel by run id",
   "internal/agent/loop/runner_test.go :: scripted fake engine: no tool, one tool, denied tool, ask then allow, ask then deny, step limit, cancel"],
  ["Given script `one-tool-call` and a policy that allows it, when the run executes, then events message, tool.started, tool.finished and run.finished are appended in that order.",
   "!Given the policy denies the call, when the run continues, then the tool handler never runs and the model receives the denial text.",
   "~Given 50 steps without a final answer, when the limit is hit, then the run fails with `step_limit` and is not retried."],
  ["RUN-EVENTS", "RUN-CONTEXT", "ENG-CATALOG", "CON-PORTS-ENGINE>pkg/ports/policy.go"], metrics=["hugo.runs:counter:1", "hugo.run.duration:histogram:s", "hugo.tool.calls:counter:1"], basis="core loop with seven scripted scenarios")

T("RUN-PARK", "Park and resume runs on approvals and questions", "RUN", 8,
  "A run waiting on a person must survive restarts and resume on exactly the model and credentials it started with.",
  "internal/agent/park/", [
   "internal/agent/park/park.go :: persists a checkpoint (context, pending call, pinned ModelRefs and auth type) when a run enters waiting_approval or waiting_user; resumes on answer; fails cleanly if the pinned model is gone",
   "internal/agent/park/park_test.go :: restart between ask and answer, pinned model removed, settings changed meanwhile"],
  ["Given a run parked on an approval and hugod restarts, when the answer arrives, then the run resumes from the checkpoint and finishes.",
   "!Given the pinned engine was deleted while parked, when the answer arrives, then the run fails with `pinned_model_unavailable` and does not fall back silently."],
  ["RUN-LOOP"], basis="checkpoint and resume")

T("RUN-TOOLS-FS", "Built-in tools: shell and files on the bot's computer", "RUN", 8,
  "Shell and file tools are the first real side effects; they must go through the computer port so they work on host, Docker and companions alike.",
  "internal/tools/fs/", [
   "internal/tools/fs/shell.go :: `shell` tool calling `ports.Box.Exec` with timeout, streaming output into activity events, exit code in the result",
   "internal/tools/fs/files.go :: `read_file`, `write_file`, `list_dir` through `ports.Box.Files` confined to the bot workspace",
   "internal/tools/fs/fs_test.go :: fake computer: output streaming, timeout, path escape"],
  ["Given the fake computer, when `shell` runs `echo hi`, then the result has exit code 0 and stdout `hi` and one activity event per chunk.",
   "!Given `write_file` with `../../etc/passwd`, when called, then the tool returns a path-escape error and nothing is written."],
  ["RUN-LOOP", "CON-PORTS-COMPUTER"], basis="four tools over the port")

T("RUN-ASK", "Question cards, request_secret and request_sign_in tools", "RUN", 8,
  "Bots must be able to stop and ask without the answer or a secret ever entering the transcript.",
  "internal/tools/ask/", [
   "internal/tools/ask/ask.go :: `ask_user` posting a multiple-choice or free-text card and parking the run",
   "internal/tools/ask/secret.go :: `request_secret` posting a masked-entry card; the value goes to the keychain under a name and the model receives only the name",
   "internal/tools/ask/signin.go :: `request_sign_in` creating a sign-in request and parking until finish or cancel",
   "internal/tools/ask/ask_test.go :: transcript contains no secret value; cancel path"],
  ["Given `request_secret(name=crm_password)` is answered, when the transcript and event log are searched, then the value appears nowhere and the tool result is `stored: crm_password`.",
   "!Given the person cancels a sign-in request, when the run resumes, then the tool result is `cancelled` and the bot does not retry on its own."],
  ["RUN-PARK", "INF-SECRETS"], basis="three tools")

T("RUN-COMPUTER-MODE", "Computer-use model handoff", "RUN", 6,
  "A text-only main model cannot work a screen; the handoff gives the screen to a vision model and returns a summary.",
  "internal/agent/computermode/", [
   "internal/agent/computermode/mode.go :: when `Models.Computer` is set, exposes `enter_computer_mode(goal)` to the main model, runs a sub-loop on the computer model with screen tools, returns via `leave_computer_mode(summary)`",
   "internal/agent/computermode/mode_test.go :: handoff, provider outage mid-mode does not switch model, role skipped when it equals main"],
  ["Given a bot with a computer role, when the main model calls `enter_computer_mode`, then screen tools are offered only to the computer model and the main model receives the summary.",
   "!Given the computer model errors mid-mode, when the sub-loop ends, then the main model receives the error and no other model takes the screen."],
  ["RUN-LOOP"], basis="sub-loop wrapper")

T("RUN-LOCALAPI", "hugod local API: bots, conversations, messages, runs", "RUN", 12,
  "The desktop app works with no cloud by calling hugod directly; these handlers are also what the tunnel forwards to, so they are the parity baseline.",
  "internal/bot/api/", [
   "internal/bot/api/bots.go :: local implementations of the bots and conversations operations over the SQLite repositories",
   "internal/bot/api/messages.go :: `sendMessage` enqueues a run; `streamRunEvents` serves SSE from the event log with resume by `Last-Event-ID`",
   "internal/bot/api/runs.go :: `getRun`, `cancelRun`",
   "internal/bot/api/identity.go :: trusts `X-Hugo-Actor` and `X-Hugo-Scopes` only on tunnel streams; local callers are the install owner",
   "internal/bot/api/api_test.go :: send then stream with the fake engine, resume mid-stream, cancel"],
  ["Given the seeded bot, when a message is sent over the socket and events are streamed, then the scripted reply arrives as deltas followed by `run.finished`.",
   "!Given `X-Hugo-Actor` on a loopback request, when received, then the header is ignored and the caller is the install owner."],
  ["RUN-LOOP", "RUN-PARK"], verify="`hugo --socket /run/hugo/hugod.sock chat atlas 'hello'` on the local stack prints the scripted reply.", test="go test ./internal/bot/api/...", basis="local handlers sharing generated interfaces")

T("RUN-CLI", "hugo CLI: login, link, bots, chat, runs", "RUN", 10,
  "The CLI is the scriptable client every Verify step and operator uses; it must speak to a local socket or the cloud with the same commands.",
  "cmd/hugo/core/", [
   "cmd/hugo/main.go :: cobra root, `--socket` or `--cloud` target, `--json` output, `version` printing its 5-part version and the server's fleet reference with match or drift",
   "cmd/hugo/core/auth.go :: `login` (device-code style through the browser), `link`, `logout`",
   "cmd/hugo/core/bots.go :: `bots list|create|show`, `chat <bot> <text>` streaming, `runs show|cancel`",
   "cmd/hugo/core/core_test.go :: golden output against a fake server"],
  ["Given the local socket, when `hugo bots list --json` runs, then it prints the seeded bots as JSON.",
   "!Given the server reports another version, when `hugo version` runs, then it prints both and the word `DRIFT` and exits 0."],
  ["CON-CODEGEN", "INF-TOKENS"], test="go test ./cmd/hugo/...", basis="command tree over the generated client")

T("RUN-SERVICE", "Install hugod as a login service on macOS, Linux, Windows", "RUN", 8,
  "Routines must fire with the desktop app closed; the daemon has to install itself as a service without admin rights where the OS allows.",
  "internal/bot/service/", [
   "internal/bot/service/service.go :: `hugo service install|uninstall|status` writing a launchd agent, a systemd user unit or a Windows service; detects a running instance",
   "internal/bot/service/service_test.go :: unit file golden tests per OS and the already-running check"],
  ["Given Linux with systemd user sessions, when `hugo service install` runs, then `systemctl --user is-active hugod` reports active.",
   "!Given a second `hugod serve` while the service runs, when it starts, then it exits 1 with `already running (pid …)`."],
  ["RUN-CLI"], basis="three service definitions")

T("RUN-PARITY", "Parity suite: hugod local API equals the cloud API", "RUN", 8,
  "One set of generated interfaces serves local and tunnelled calls; a parity test is what proves the same request gives the same answer either way.",
  "tests/parity/", [
   "tests/parity/parity_test.go :: runs the same case list against the hugod socket and against the cloud through the tunnel for bots, conversations, messages, runs, approvals, routines, skills and memory; compares status and bodies modulo ids and timestamps",
   "tests/parity/cases.yaml :: the shared cases"],
  ["Given the seeded stack, when the parity suite runs, then every case returns the same status and equivalent body from both entry points.",
   "!Given a field present locally and absent through the cloud, when compared, then the suite fails naming the operation and field."],
  ["RUN-LOCALAPI", "TUN-FORWARD", "G-API"], phase="verify", test="go test ./tests/parity/...", verify="`make test FACET=parity` on the seeded stack exits 0.", basis="one comparison harness")

# ---------------------------------------------------------------- POL
T("POL-KINDS", "Action kinds and classification", "POL", 8,
  "Pay, send, publish, delete and credential changes always ask; classification must look at what an action is, never at the text it writes.",
  "internal/policy/kinds/", [
   "internal/policy/kinds/kinds.go :: the ten kinds and `Classify(call, page)` using tool name, argument names, button label, field names and URL path up to the path",
   "internal/policy/kinds/words.go :: the word families for pay, credential, delete, send, publish",
   "internal/policy/kinds/kinds_test.go :: table tests including an email draft mentioning passwords (send, not credential) and a signed URL query (not a credentials page)"],
  ["Given a click on a button labelled `Place your order`, when classified, then the kind is pay.",
   "!Given an email draft whose body says `reset your password`, when classified, then the kind is send, not credential_change."],
  ["CON-PORTS-MCP"], basis="classifier with table tests")

T("POL-CEL", "CEL rule compile and evaluation, fail closed", "POL", 8,
  "Organization and personal rules are CEL; a rule that errors must make the action ask, never allow.",
  "internal/policy/cel/", [
   "internal/policy/cel/env.go :: CEL environment with the `action` variable (kind, tool, site, recipients, amount_usd, bot, origin, tainted)",
   "internal/policy/cel/rules.go :: load and compile rule sets from `policy_rules` and plugin files, cost-limited evaluation with a 50 ms budget",
   "internal/policy/cel/cel_test.go :: the default rule file, a runtime error, an over-budget rule"],
  ["Given the default rules, when a send to an external recipient is evaluated, then rule `ask-external-email` matches with outcome ask.",
   "!Given a rule that divides by zero, when evaluated, then the decision is ask with reason `rule error: <id>`."],
  ["CON-PORTS-CORE"], basis="CEL environment and loader")

T("POL-ENGINE", "Policy engine: the five-step decision order", "POL", 12,
  "Every side effect passes this gate; the order of hard blocks, kinds, rules, taint and mode is the product's safety model.",
  "internal/policy/engine/", [
   "internal/policy/engine/engine.go :: `Decide` in the order from DESIGN.md section 15: hard blocks, action kinds, rules (strictest wins, kind allow only when granted on that kind's card), untrusted-context escalation, bot mode",
   "internal/policy/engine/blocks.go :: hard blocks: model-supplied secrets, disabling audit, changing its own mode, blocked sites",
   "internal/policy/engine/engine_test.go :: a table of 40 decisions covering each step and their precedence"],
  ["Given mode full and a pay action with no kind-card grant, when decided, then the outcome is ask.",
   "!Given an org rule that asks and a personal rule that allows the same action, when decided, then the outcome is ask and the rule id is the org rule.",
   "!Given a tool call that would set the bot's approval mode, when decided, then the outcome is deny with reason `hard_block`."],
  ["POL-KINDS", "POL-CEL", "CON-PORTS-ENGINE>pkg/ports/policy.go"], metrics=["hugo.policy.decisions:counter:1"], basis="decision table of 40 cases")

T("POL-AUTOREVIEW", "Auto mode: approval model review", "POL", 8,
  "Auto mode lets a cheap model judge whether an action fits the request; it must see the request and the action, never the untrusted text.",
  "internal/policy/autoreview/", [
   "internal/policy/autoreview/review.go :: builds the review prompt from the person's original request and the described action only, calls the approval model, maps to allow or ask; any error asks",
   "internal/policy/autoreview/review_test.go :: fits the request, off-task, irreversible and not requested, model error"],
  ["Given the request `email Dana the report` and a send to dana@example.com, when reviewed, then the outcome is allow.",
   "!Given the approval model times out, when reviewed, then the outcome is ask."],
  ["POL-ENGINE", "CON-PORTS-ENGINE"], basis="one prompt and mapping")

T("POL-CARDS", "Approval cards: await, answer, grants and expiry", "POL", 10,
  "A card is how a person says yes; answers must be recorded once, grants scoped exactly, and a card from an unattended run must wait rather than auto-approve.",
  "internal/policy/cards/", [
   "internal/policy/cards/await.go :: creates the approval row and event with a plain-language summary (recipients, target, words, account, amount), parks the run, resumes on answer",
   "internal/policy/cards/answer.go :: `Answer(id, allow_once|allow_conversation|allow_always|deny)`; conversation grants live with the conversation; always saves a rule flagged `granted_on_kind_card` when given on a kind card",
   "internal/policy/cards/localapi.go :: local `listApprovals`, `getApproval`, `answerApproval`",
   "internal/policy/cards/cards_test.go :: double answer gives 409, conversation grant does not reach another bot, routine cards never auto-answer"],
  ["Given an open card, when it is answered allow_conversation, then the same tool on the same target in that conversation runs without a new card and another conversation still asks.",
   "!Given a card already answered, when answered again, then the result is `already_answered` and the first answer stands."],
  ["POL-ENGINE", "RUN-PARK"], metrics=["hugo.approvals:counter:1", "hugo.approval.wait:histogram:s"], basis="await, answer and grant scoping")

T("POL-AUDIT", "Audit recorder on every decision and action", "POL", 6,
  "The audit row is written before the action runs; without it there is no evidence of what a bot did or why it was allowed.",
  "internal/policy/audit/", [
   "internal/policy/audit/recorder.go :: writes actor, bot, run, tool, kind, target, rule id and outcome through the hash-chain append before dispatch; redacts secrets and message content",
   "internal/policy/audit/recorder_test.go :: order of write versus dispatch, redaction, chain verification"],
  ["Given an allowed tool call, when it runs, then its audit row exists before the handler is invoked and the chain verifies.",
   "!Given the audit append fails, when the loop continues, then the tool call is not dispatched and the run fails with `audit_unavailable`."],
  ["POL-ENGINE", "DB-APPROVALS"], basis="recorder over the chain")

T("POL-TAINT", "Untrusted-content taint tracking", "POL", 6,
  "Once a run has read a page, email or tool result, later memory writes, skill saves and sends are riskier; taint is what triggers the extra check.",
  "internal/policy/taint/", [
   "internal/policy/taint/taint.go :: marks a run tainted when a tool with untrusted output returns; exposes `Tainted(run)` to the engine; lists which built-in and MCP results count",
   "internal/policy/taint/taint_test.go :: taint set by browser_snapshot and MCP results, not by the person's own message"],
  ["Given a run that called `browser_snapshot`, when it then calls `memory_write` in full mode, then the decision is ask.",
   "!Given a run with only the person's messages, when it calls `memory_write` in full mode, then the decision is allow."],
  ["POL-ENGINE"], basis="small tracker")

# ---------------------------------------------------------------- TUN / SYNC
T("TUN-CLIENT", "Tunnel client in hugod with reconnect", "TUN", 10,
  "The bot dials out and keeps one connection; everything remote rides on it, so reconnect and backoff decide how long a bot appears offline.",
  "internal/tunnel/client/", [
   "internal/tunnel/client/client.go :: WebSocket dial with subprotocol `hugo.tunnel.v1`, Ed25519 challenge, yamux server serving the local API handler with tunnel identity, jittered backoff 1 s to 60 s",
   "internal/tunnel/client/keepalive.go :: yamux ping every 20 s and lease renewal hook",
   "internal/tunnel/client/client_test.go :: handshake, forwarded request, drop and reconnect, revoked device stops retrying"],
  ["Given a hub, when the client connects and the hub opens a stream with `GET /healthz`, then hugod's health body is returned.",
   "!Given the device is revoked, when the handshake is refused with `device_revoked`, then the client stops reconnecting and surfaces the reason."],
  ["AUTH-DEVICE-CRED", "INF-HUGOD-SKELETON"], metrics=["hugo.tunnel.reconnects:counter:1"], basis="client with backoff")

T("TUN-HUB", "Tunnel hub in hugo-cloud: sessions and handshake", "TUN", 10,
  "The hub is the only door to a bot; it authenticates the device key on every connect and owns the session table.",
  "internal/tunnel/hub/", [
   "internal/tunnel/hub/hub.go :: `openTunnel` upgrade, nonce challenge verified by `devices.Verify`, yamux client session per device, limits (256 streams, 16 MB bodies), presence events `bot.presence`",
   "internal/tunnel/hub/sessions.go :: session registry with graceful replace when the same device reconnects",
   "internal/tunnel/hub/hub_test.go :: good and bad signatures, duplicate connect, stream limit"],
  ["Given a linked device, when it connects, then a session is registered and `bot.presence online` is published.",
   "!Given a signature over the wrong nonce, when the handshake runs, then the socket closes with code 4401 and no session is registered."],
  ["AUTH-DEVICE-CRED", "INF-CLOUD-SKELETON"], api=["openTunnel"], process="hugo-cloud-hub", metrics=["hugo.tunnel.sessions:gauge:1"],
  verify=f"with hugod linked on the local stack, `hugo --cloud {BASE} devices list` shows the device online.", basis="hub with handshake and limits")

T("TUN-ROUTING", "Multi-replica tunnel routing over Redis", "TUN", 8,
  "With several hub replicas a request can land on one that does not hold the bot's session; routing makes any replica able to reach any bot.",
  "internal/tunnel/routing/", [
   "internal/tunnel/routing/registry.go :: `device_id -> replica address` in Redis with a 30 s TTL refreshed by the holder",
   "internal/tunnel/routing/hop.go :: internal authenticated HTTP hop to the holding replica with streaming preserved",
   "internal/tunnel/routing/routing_test.go :: two in-process hubs, holder dies and TTL expires"],
  ["Given two hub replicas and a session on A, when a forward arrives at B, then it is hopped to A and the response streams back.",
   "!Given the holder died 31 s ago, when a forward arrives, then the response is 503 `bot_offline` rather than a hang."],
  ["TUN-HUB"], basis="registry and hop")

T("TUN-FORWARD", "Forwarding middleware from cloud routes to the bot", "TUN", 8,
  "Live operations are served by the bot; the forwarder adds identity headers the bot trusts and streams bodies without buffering.",
  "internal/tunnel/forward/", [
   "internal/tunnel/forward/forward.go :: reverse proxy over a yamux stream setting `X-Hugo-Actor`, `X-Hugo-Scopes`, trace context; `FlushInterval -1`; maps a missing session to 503 `bot_offline` or queues when the operation is queueable",
   "internal/tunnel/forward/target.go :: resolves the target device for a bot from its placement and current lease",
   "internal/tunnel/forward/forward_test.go :: SSE passthrough timing, offline mapping, header spoofing from the client is stripped"],
  ["Given a streaming response from the bot, when forwarded, then the first chunk reaches the client within 100 ms of being written.",
   "!Given a client sends its own `X-Hugo-Actor`, when forwarded, then the bot receives the cloud's value, not the client's."],
  ["TUN-HUB", "TUN-ROUTING", "AUTH-ENFORCER"], metrics=["hugo.tunnel.forward.latency:histogram:ms"], basis="proxy and target resolution")

T("SYNC-OUTBOX", "Bot outbox: batched, idempotent event upload", "TUN", 8,
  "History in the cloud is only as complete as the outbox; batches must be resumable and never duplicate.",
  "internal/sync/outbox/", [
   "internal/sync/outbox/outbox.go :: pumps events after the acked seq in batches of 500 or 1 MB over the sync stream, marks acked on reply, backs off on error",
   "internal/sync/outbox/blobs.go :: uploads referenced blobs to signed URLs before the event that cites them",
   "internal/sync/outbox/outbox_test.go :: crash between send and ack resends without duplication, large backlog"],
  ["Given 1,200 unacked events, when the pump runs, then three batches are sent and the acked seq is 1,200.",
   "!Given the connection drops after send and before ack, when it resumes, then the batch is resent and the cloud stores each event once."],
  ["RUN-EVENTS", "TUN-CLIENT"], basis="pump with resume")

T("SYNC-INGEST", "Cloud ingest: device events to tables with fencing", "TUN", 12,
  "The cloud copy is what phones and the web read; ingest must be idempotent on device and seq and must reject events written under a stale fence.",
  "internal/sync/ingest/", [
   "internal/sync/ingest/ingest.go :: accepts batches on the sync stream, inserts `device_events` idempotently, acks the highest contiguous seq",
   "internal/sync/ingest/project.go :: projects events into messages, runs, tool_calls, approvals, routine_runs, memory and audit rows in the same transaction",
   "internal/sync/ingest/fence.go :: rejects events whose fence is below the bot's current lease fence and marks the run `interrupted`",
   "internal/sync/ingest/publish.go :: publishes each accepted event on the bus for the event stream",
   "internal/sync/ingest/ingest_test.go :: duplicate batch, gap, stale fence, projection of each event type"],
  ["Given the same batch twice, when ingested, then rows are written once and the ack is the same.",
   "!Given an event with fence 3 while the lease fence is 4, when ingested, then it is rejected and the run is marked interrupted."],
  ["DB-DEVICES", "DB-BOTS", "DB-APPROVALS", "TUN-HUB", "CON-EVENTS"], metrics=["hugo.sync.events:counter:1"], basis="ingest, projection and fencing")

T("SYNC-COMMANDS", "Command log: cloud queue and bot inbox", "TUN", 12,
  "Remote edits reach a bot as ordered commands; they must queue while it is offline and apply exactly once in order.",
  "internal/sync/commands/", [
   "internal/sync/commands/queue.go :: cloud side: `Enqueue(deviceID, type, payload)` assigning `cseq`, delivery over the sync stream, ack handling, `rejected` is final",
   "internal/sync/commands/inbox.go :: bot side: applies commands in order through registered appliers, records the result event",
   "internal/sync/commands/appliers.go :: registry `Register(type, applier)` that feature tickets add to",
   "internal/sync/commands/commands_test.go :: offline queue then drain, reject deleted target, restart mid-apply"],
  ["Given three commands queued while offline, when the bot reconnects, then they apply in cseq order and each is acked once.",
   "!Given a command for a deleted routine, when applied, then it is acked `rejected` with a reason and never retried."],
  ["DB-DEVICES", "TUN-HUB", "TUN-CLIENT"], basis="queue, inbox and applier registry")

T("SYNC-CONFLICT", "Config versions and conflict cards", "TUN", 8,
  "Offline edits can collide with cloud edits; last-writer-wins would silently lose work, so collisions become a card with both versions.",
  "internal/sync/conflict/", [
   "internal/sync/conflict/conflict.go :: compares `base_version` on config events with the cloud version; on mismatch keeps the cloud copy and emits a `config_conflict` command carrying both",
   "internal/sync/conflict/resolve.go :: applies the person's choice (mine, theirs, merged text) as a new version",
   "internal/sync/conflict/conflict_test.go :: bot instructions edited on both sides"],
  ["Given instructions edited offline at base version 3 while the cloud is at 4, when synced, then the cloud keeps version 4 and a conflict card with both texts is created.",
   "!Given the person picks `mine`, when resolved, then version 5 holds the offline text and both devices converge."],
  ["SYNC-INGEST", "SYNC-COMMANDS"], basis="version compare and resolve")

T("SYNC-BLOBS", "Blob uploads with signed URLs and dedupe", "TUN", 6,
  "Screenshots, recordings and attachments are large; they go straight to object storage and are deduplicated by hash.",
  "internal/cloud/blobs/", [
   "internal/cloud/blobs/handlers.go :: `createBlobUpload` returns a signed PUT URL for a sha256 unless it already exists; `getBlob` redirects to a short-lived signed GET",
   "internal/cloud/blobs/gcs/gcs.go :: `ports.Blobs` over GCS (and fake-gcs locally) with keys `accounts/<id>/blobs/<sha256>`",
   "internal/cloud/blobs/blobs_test.go :: dedupe, wrong hash refused on finalize, cross-tenant get is 404"],
  ["Given a blob that already exists for the account, when an upload is requested, then the response says `exists: true` and no URL is issued.",
   "!Given globex requests an acme blob by sha, when called, then the response is 404."],
  ["DB-DEVICES", "AUTH-ENFORCER"], api=API.ops_of("blobs"), basis="two handlers and one adapter", vendors=["GCS"])

T("API-EVENTS", "Event stream WebSocket with replay", "API", 10,
  "Every client shows live state from this one socket; replay from a cursor is what makes a reconnect lossless.",
  "internal/cloud/events/", [
   "internal/cloud/events/stream.go :: `openEventStream`: subscribe frames by bot or conversation with a `since` cursor, replay from `device_events`, then live from the bus; per-connection Casbin check on each subscription",
   "internal/cloud/events/presence.go :: `bot.presence` and `computer.state` fan-out",
   "internal/cloud/events/stream_test.go :: replay then live with no gap or duplicate, unauthorized subscription refused, slow consumer dropped with a resumable cursor"],
  ["Given a client with cursor N, when it reconnects, then it receives every event after N exactly once.",
   "!Given a subscription to a bot in another account, when requested, then the server answers an error frame `not_found` and keeps the socket open."],
  ["SYNC-INGEST", "AUTH-ENFORCER"], api=["openEventStream"], metrics=["hugo.events.connections:gauge:1"], basis="subscribe, replay and live fan-out")

T("API-OFFLINE", "Offline behaviour: queued messages and late delivery notices", "API", 6,
  "A message sent to an offline bot must not be lost or silently dropped; the client is told it is queued and notified when it runs.",
  "internal/cloud/offline/", [
   "internal/cloud/offline/queue.go :: marks queueable operations (send message, answer approval, config writes) so the forwarder enqueues a command when the bot is offline and answers 202 `queued`",
   "internal/cloud/offline/notify.go :: on drain, publishes `message.delivered` and sends a push",
   "internal/cloud/offline/offline_test.go :: send while offline then reconnect"],
  ["Given the bot is offline, when a message is sent, then the response is 202 with `queued: true` and after reconnect the run executes and a push is recorded in the fake.",
   "!Given a non-queueable live operation (open terminal), when the bot is offline, then the response is 503 `bot_offline`."],
  ["TUN-FORWARD", "SYNC-COMMANDS", "CON-PORTS-MISC"], basis="queue marker and notice")

# ---------------------------------------------------------------- OBS
T("OBS-DASH", "Instrument catalog check and cloud dashboards", "OBS", 6,
  "Instruments are defined once in OBSERVABILITY.md; a check keeps code and catalog identical and the dashboards make the catalog useful.",
  "internal/telemetry/catalog/", [
   "internal/telemetry/catalog/catalog_test.go :: parses the instrument table in `docs/spec/OBSERVABILITY.md` and fails if `instruments.go` defines a name, kind or unit that differs",
   "deploy/terraform/modules/observability/dashboards.tf :: dashboards hugo-overview, hugo-tunnel, hugo-inference built from the catalog",
   "scripts/lint/telemetry.sh :: fails on any vendor telemetry import (statsd, dd-trace, datadog, prometheus client, promhttp) or a `/metrics` handler"],
  ["Given code and catalog agree, when the catalog test runs, then it passes.",
   "!Given a Go file imports a Datadog or Prometheus client, when `scripts/lint/telemetry.sh` runs, then it fails naming the file and import."],
  ["INF-TELEMETRY-GO", "INF-TF-OTEL"], test="go test ./internal/telemetry/catalog/... && bash scripts/lint/telemetry.sh", basis="catalog test and lint")
