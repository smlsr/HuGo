# PORTS

Every external dependency sits behind an interface in `pkg/ports` with an in-memory or recording fake and a conformance suite. Tickets depend on the port ticket, not on the implementation, and test with the fake.

| Port (file) | Methods | Port ticket | Implementations (ticket) | Fake behaviour |
| --- | --- | --- | --- | --- |
| `Repo[T]`, `Tx` (`store.go`) | Get, List, Put, Delete, InTx | CON-PORTS-CORE | GORM Postgres/SQLite (DB-*) | in-memory maps, account filter enforced |
| `Secrets` (`secrets.go`) | Get, Put | CON-PORTS-CORE | Secret Manager, env, OS keychain (INF-SECRETS) | map |
| `Blobs` (`blob.go`) | Put, Get, SignedUploadURL, Exists | CON-PORTS-CORE | GCS (SYNC-BLOBS) | map by sha256 |
| `Bus`, `Clock` (`bus.go`) | Publish, Subscribe; Now, After | CON-PORTS-CORE | Redis pub/sub + Postgres NOTIFY; real clock | in-process; controllable clock |
| `Driver` (`engine.go`) | Kind, Describe, Models, Stream | CON-PORTS-ENGINE | ENG-ANTHROPIC, ENG-OPENAI, ENG-GOOGLE, ENG-COMPAT, ENG-HUGOINF, ENG-ACP | scripted from `fixtures/data/llm` |
| `Provider` (`computer.go`) | ID, Describe, Create, Start, Stop, Destroy, State, Endpoint | CON-PORTS-COMPUTER | PROV-DOCKER, PROV-FLY, PROV-E2B | virtual machines with a fake clock |
| `Box` (`box.go`) | Exec, Files, Browser, Screen, Input, Health | CON-PORTS-COMPUTER | `internal/boxproto` client (BOX-TRANSPORT) | virtual filesystem, scripted exec |
| `MCPSession` (`mcp.go`) | Tools, Call, Resources, ReadResource, Prompts, Close | CON-PORTS-MCP | stdio, HTTP (MCP-STDIO, MCP-HTTP), gateway | four fixture tools |
| `Push` (`push.go`) | Send | CON-PORTS-MISC | APNs, FCM, web push (MOB-PUSH) | recorder |
| `Mail`, `InboundMailVerifier` (`mail.go`) | Send; Verify | CON-PORTS-MISC | provider adapter (RTN-WEBHOOK) | recorder |
| `Billing` (`billing.go`) | CreateCheckout, VerifyWebhook | CON-PORTS-MISC | provider adapter (INFER-CREDITS) | recorder |
| `InferenceUpstream` (`inference.go`) | Do, CreateVirtualKey, SetBudget | CON-PORTS-MISC | Bifrost (INFER-BIFROST) | fake LLM |

Composition roots: `cmd/hugo-cloud/wire.go`, `cmd/hugod/wire.go` (append-only, one `register` line per ticket). Shared errors: `ports.ErrNotFound`, `ErrConflict`, `ErrPathEscape`, `ErrUnknownTool`, `ErrBadSignature`.
