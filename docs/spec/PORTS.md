# PORTS

Every external dependency sits behind an interface in `pkg/ports` with an in-memory or recording fake and a conformance suite. Tickets depend on the port ticket, not on the implementation, and test with the fake.

| Port (file) | Methods | Port ticket | Implementations (ticket) | Fake behaviour |
| --- | --- | --- | --- | --- |
| `Repo[T]`, `Tx` (`store.go`) | Get, List, Put, Delete, InTx | CON-PORTS-CORE | GORM Postgres/SQLite (DB-*) | in-memory maps, account filter enforced |
| `Secrets` (`secrets.go`) | Get, Put | CON-PORTS-CORE | Secret Manager, env, OS keychain (INF-SECRETS) | map |
| `Blobs` (`blob.go`) | Put, Get, SignedUploadURL, Exists | CON-PORTS-CORE | GCS (SYNC-BLOBS) | map by sha256 |
| `Bus`, `Clock` (`bus.go`) | Publish, Subscribe; Now, After | CON-PORTS-CORE | Redis pub/sub + Postgres NOTIFY; real clock | in-process; controllable clock |
| `Commands`, `Appliers`, `Forwarder` (`remote.go`) | Enqueue; Register; Forward | CON-PORTS-CORE | cloud command queue, bot inbox, yamux forwarder (SYNC-COMMANDS, TUN-FORWARD) | in-memory log, registry, handler proxy |
| `Driver` (`engine.go`) | Kind, Describe, Models, Stream | CON-PORTS-ENGINE | ENG-ANTHROPIC, ENG-OPENAI, ENG-GOOGLE, ENG-COMPAT, ENG-HUGOINF, ENG-ACP, CAP-ENG-GROK | scripted from `fixtures/data/llm` |
| `Provider` (`computer.go`) | ID, Describe, Create, Start, Stop, Destroy, State, Endpoint | CON-PORTS-COMPUTER | PROV-DOCKER, PROV-FLY, PROV-E2B | virtual machines with a fake clock |
| `Box` (`box.go`) | Exec, Files, Browser, Screen, Input, Health | CON-PORTS-COMPUTER | `internal/boxproto` client (BOX-TRANSPORT) | virtual filesystem, scripted exec |
| `MCPSession` (`mcp.go`) | Tools, Call, Resources, ReadResource, Prompts, Close | CON-PORTS-MCP | stdio, HTTP (MCP-STDIO, MCP-HTTP), gateway | four fixture tools |
| `Push` (`push.go`) | Send | CON-PORTS-MISC | APNs, FCM, web push (MOB-PUSH) | recorder |
| `Mail`, `InboundMailVerifier` (`mail.go`) | Send; Verify | CON-PORTS-MISC | provider adapter (RTN-WEBHOOK) | recorder |
| `Billing` (`billing.go`) | CreateCheckout, VerifyWebhook | CON-PORTS-MISC | provider adapter (INFER-CREDITS) | recorder |
| `InferenceUpstream` (`inference.go`) | Do, CreateVirtualKey, SetBudget | CON-PORTS-MISC | Bifrost (INFER-BIFROST) | fake LLM |

Composition roots: `cmd/hugo-cloud/wire.go`, `cmd/hugod/wire.go` (append-only, one `register` line per ticket). Shared errors: `ports.ErrNotFound`, `ErrConflict`, `ErrPathEscape`, `ErrUnknownTool`, `ErrBadSignature`.

## Core ports (`CON-PORTS-CORE`)

- **Shared core errors (`pkg/ports/store.go`)**: `ErrNotFound`, `ErrConflict`, `ErrInvalidInput`, `ErrMissingAccount`, `ErrInsufficientBalance` (`ErrPathEscape`, `ErrUnknownTool`, and `ErrBadSignature` belong to `CON-PORTS-COMPUTER`, `CON-PORTS-MCP`, and `CON-PORTS-MISC` respectively).
- **Store (`pkg/ports/store.go`)**: `Tx` (`InTx`), `Repo[T]` (`Get`, `List`, `Put`, `Delete`), `VersionedRepo[T]` (`PutIfVersion`), `FireClaimer[T]` (`ClaimFire`), `BalanceLedger` (`Reserve`, `Settle`, `Release`, returning `ErrInsufficientBalance` when available balance is short), account-context helpers (`WithAccount`, `AccountFromContext`, `RequireAccount`), cursor pagination (`ListOpts`, `Page[T]`, `DefaultPageLimit = 50`, `MaxPageLimit = 200`), and per-aggregate typed repository interfaces covering every migration group in `docs/spec/SCHEMA.md` (`AccountRepo`, `UserRepo`, `MembershipRepo`, `GrantRepo`, `SessionRepo`, `APIKeyRepo`, `OIDCProviderRepo`, `SSOGroupMappingRepo`, `PushTokenRepo`, `DeviceRepo`, `DeviceEventRepo`, `CommandRepo`, `BotLeaseRepo`, `BlobMetaRepo`, `BotRepo`, `ChannelRepo`, `ConversationRepo`, `MessageRepo`, `RunRepo`, `ToolCallRepo`, `AssignmentRepo`, `MemoryFileRepo`, `MemoryJournalRepo`, `ApprovalRepo`, `PolicyRuleRepo`, `AuditEventRepo`, `RoutineRepo`, `RoutineRunRepo`, `WebhookEndpointRepo`, `InboundEmailRepo`, `MCPServerRepo`, `SkillRepo`, `TeachRecordingRepo`, `PluginInstallRepo`, `RegistryPluginRepo`, `ComputerRepo`, `SignInRequestRepo`, `PlanRepo`, `EntitlementOverrideRepo`, `KeyEscrowRepo`, `PriceListRepo`, `VirtualKeyRepo`, `CreditBalanceRepo`, `UsageLedgerRepo`, `InvoiceRepo`). Every tenant-scoped repository enforces `account_id` isolation (scoping keys by `(account_id, id)` in the in-memory fake so distinct tenants never collide on natural within-account keys) and returns `ErrNotFound` across tenants.
- **Secrets (`pkg/ports/secrets.go`)**: `Secrets` (`Get`, `Put`), `SecretScheme` (`keychain:`, `gsm:`, `env:`), `SecretRef`, `ParseSecretRef`, and `ErrInvalidSecretRef`. Implementations never include secret values in error messages or logs. Concrete adapters: `internal/secrets/gsm` (Google Cloud Secret Manager v1 REST with a thread-safe 5-minute TTL cache and injectable `Backend` / `ports.Clock`) and `internal/secrets/env` (process environment variables + `config/local.env` dotenv loader with `CONFIG-KEYS.md` precedence).
- **Blobs (`pkg/ports/blob.go`)**: `Blobs` (`Put`, `Get`, `SignedUploadURL`, `Exists`), `BlobInfo`, `SignedUploadRequest`, `SignedURL`, `ErrDigestMismatch`, `IsValidSHA256`, and `BlobObjectKey`. Content-addressed by lowercase 64-hex SHA-256 and tenant-isolated; `Get` for an unknown SHA-256 always returns `ErrNotFound` and never `(nil, _, nil)`.
- **Bus & Clock (`pkg/ports/bus.go`)**: `Bus` (`Publish`, `Subscribe`), `Subscription` (`Messages`, `Unsubscribe`), `BusMessage`, `Clock` (`Now`, `After`), and `RealClock`.
- **Remote & Sync (`pkg/ports/remote.go`)**: `Commands` (`Enqueue`), `Appliers` (`Register`), `Forwarder` (`Forward`), `Command`, `CommandStatus`, `CommandResult`, `CommandApplier`, `ErrBotOffline`, and `ErrUnknownCommand`.
- **Fakes & Conformance (`pkg/ports/core/`)**: Thread-safe in-memory fakes with a controllable clock live in `pkg/ports/core/fakes` (`FakeClock`, `MemoryTx`, `MemoryRepo[T]`, `MemoryFireClaimer[T]`, `MemoryBalanceLedger`, `MemorySecrets`, `MemoryBlobs`, `MemoryBus`, `MemoryCommands`, `MemoryAppliers`, `FakeForwarder`); reusable conformance suites live in `pkg/ports/core/conformance` (covering `Repo`, `Tx` commit/rollback/panic-rollback, `VersionedRepo`, `FireClaimer`, `BalanceLedger`, `Secrets`, `Blobs`, `Bus`, `Clock`, `Commands`, `Appliers`, and `Forwarder`) and run against all in-memory fakes in `go test ./pkg/ports/core/...`.
- **Concrete store implementations**:
  - `internal/store/billing` (`DB-BILLING`): GORM Postgres 17 + pure-Go SQLite (`modernc.org/sqlite`) implementations of `Tx`, `PriceListRepo`, `VirtualKeyRepo`, `CreditBalanceRepo`, `UsageLedgerRepo`, `InvoiceRepo`, and `BalanceLedger` verified against `pkg/ports/core/conformance` (`RunRepoSuite`, `RunBalanceLedgerSuite`) on both dialects.

## Engine and policy contracts (CON-PORTS-ENGINE)

- `pkg/ports/engine.go` defines `Driver` (`Kind`, `Describe`, `Models`, `Stream`), `Kind` (`api`, `hugo`, `compat`, `subscription`), `EngineDescriptor`, `ModelInfo`, `TurnRequest`, `Message`, `ContentBlock`, `ToolCall`, `ToolOutput`, `ToolSpec`, `Delta`, `DeltaKind`, `TokenUsage`, and `StopReason`. `Driver.Stream` owns closing `out` before returning (on success, error, or cancellation) whenever `out != nil`.
- `pkg/ports/policy.go` defines `Policy` (`Decide`) and `Approvals` (`Await`, `Answer`), `ActionKind` (with `AlwaysAsks()`), `PolicyMode`, `PolicyOutcome`, `PolicyRequest`, `PolicyDecision`, `ApprovalAnswerKind`, `ApprovalRequest`, `ApprovalAnswer`, sentinel errors `ErrApprovalNotFound`, `ErrApprovalAlreadyAnswered`, and `ErrApprovalDuplicateID`, plus stateless allow-all fakes (`AllowAllPolicy`, `AllowAllApprovals`) and concurrency-safe scripted/interactive fakes (`ScriptedPolicy`, `ScriptedApprovals`) so the run loop never blocks on `POL-ENGINE` or `POL-CARDS`.
- `pkg/ports/engine` (`pkg/ports/engine/errors.go`) defines shared engine driver errors `ErrAuth`, `ErrRateLimited`, `RateLimitError` (with `RetryAfter`), `ErrNoToolSupport`, `ErrNoCredit`, and `ErrDisabled`.
- `pkg/ports/engine/fake` provides a deterministic YAML-scripted `ports.Driver` reading the `fixtures/data/llm/*.yaml` schema with prompt-hash matching, multi-step progression, and injectable errors and delays.
- `pkg/ports/engine/conformance` provides `conformance.Run` validating metadata/models, streaming order, tool-call shape, pre- and mid-stream cancellation, usage reporting, and nil delta channel handling for any `ports.Driver`.

## Engine registry and model roles (`ENG-CATALOG`)

- `internal/engine/registry` (`registry.go`, `roles.go`) instantiates and tracks `ports.Driver` engines from configuration and `ports.Secrets`, serves `For(ModelRef)` lookups, and caches each driver's `Models(ctx)` catalog for `DefaultCatalogTTL` (`10m`) using an injectable `ports.Clock`.
- Engines missing required secret credentials remain registered with `StatusUnavailable` and `ReasonNoKey` (`"no_key"`) and a `nil` model list rather than appearing as an empty available catalog; disabled engines report `StatusUnavailable` with `ReasonDisabled` (`"disabled"`) and return `engine.ErrDisabled` from `For`.
- `ValidateRoles` and `DriverForRole` enforce per-role capability requirements (`main` requires `tool_calls`; `computer` requires `vision`) and return structured `RoleValidationError` failures naming the role and missing capability, while `ResolveRole` applies the fallback rules (`computer` and `upkeep` fall back to `main` when unset; `approval` unset always asks and never falls back to `main`).

## Engine driver adapters

- **HUGO Inference (`internal/engine/hugoinference`, `ENG-HUGOINF`)**: `ports.Driver` (`ports.KindHugo`, ID `hugo`) calling `hugo-cloud`'s OpenAI-compatible `GET /api/v1/inference/models` (supporting both HUGO `items`/`next_cursor` and OpenAI `data` envelopes) and `POST /api/v1/inference/chat/completions` (`stream: true`, `stream_options.include_usage: true`) with the device/API `Authorization: Bearer` token and `X-Hugo-Run` metering header. Maps system blocks, user text/images (inline base64 data URLs and external URLs), assistant tool calls, tool results, reasoning effort, and token usage; maps HTTP `402` (`insufficient_credit`) directly to `engine.ErrNoCredit` without retrying, `401`/`403` to `engine.ErrAuth`, `429` to `*engine.RateLimitError`, and `422 no_tool_support` to `engine.ErrNoToolSupport`.


