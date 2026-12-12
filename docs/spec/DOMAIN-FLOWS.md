# DOMAIN FLOWS

Normative summaries; DESIGN.md has the long form and code. Paths in DESIGN.md are read with prefix `/api/v1` (00-FREEZE C-1).

## F1 Run (DESIGN §5)
States: `queued → running → (waiting_approval | waiting_user) → running → done | failed | cancelled | interrupted`. One run per conversation at a time (`internal/agent/loop/queue.go` serializes per `(account_id, conversation_id)`, parallelizes distinct conversations, and cancels queued or active runs by `run_id`). Each step (`internal/agent/loop/runner.go` + `dispatch.go`): assemble context (`internal/agent/contextasm`, byte-deterministic across repeated assemblies with untrusted text wrapped in escaped `<untrusted_content>` blocks) → stream turn (`run.delta` forwarded and drained before finalized `message.created`) → for each tool call: **policy.Decide → (ask: approval.requested, approvals.Await, approval.answered) → audit append before dispatch → tool.started → dispatch → tool.finished → result** (policy/approval denials never run the handler and feed denial text back to the model; audit failure aborts fail-closed without dispatch). Step limit 50 (`step_limit`, never retried). Parked runs pin model and credentials. Tool results over 64 KB are redacted and offloaded to a workspace file (`tool-results/<call-id>-<sha256[:12]>.txt`), leaving a UTF-8-safe head, tail, and path pointer in context. Screenshots beyond the last three become placeholders before the next model call, and compaction summaries preserve sticky taint and tool-call/tool-result pairing.

## F2 Policy decision (DESIGN §15)
Order: 1 hard blocks → 2 action kinds (`pay, send, publish, delete, share, credential_change, account_setting` always ask unless allowed on that kind's own card) → 3 rules (org, user, conversation; strictest wins; rule error asks) → 4 taint escalation → 5 mode (`ask | auto | full`). Answers: `allow_once | allow_conversation | allow_always | deny`. Audit row is written before dispatch; if audit fails the call is not dispatched.

CEL rules (`internal/policy/cel`, `POL-CEL`, pinned to `github.com/google/cel-go v0.31.0`): expressions compile against a statically typed `action` variable (`kind, tool, site, recipients, amount_usd, bot, origin, tainted`) with boolean output enforcement and parser/AST/regex limits. Rules load from tenant-scoped `policy_rules` (`ports.PolicyRuleRepo`), symlink-checked plugin `.cel.yaml` files (where `granted_on_kind_card` is rejected), and embedded `default.cel.yaml`. Evaluation omits `cel.OptOptimize` so runtime errors evaluate fail-closed, and enforces a per-rule cost limit (`10,000` units) and 50 ms deadline budget; any runtime error, cost overrun, deadline timeout, or broken stored rule fails closed to `ask` with reason `rule error: <id>`, merged via strictest-wins (`deny > ask > allow`) so rule errors never downgrade a matching `block`/`deny` rule.

Extended capability coverage (`CR-003`):
- `skill_run_script`: classified as `ActionKindExec` plus the strictest declared `actionKinds[]` in `manifest.json`; unapproved or changed-digest scripts require explicit digest-pinned approval (`D-041`); tainted runs always escalate to `ask`.
- `delegate`, `message_bot`, `spawn_subagents`: require Casbin (`internal/authz/enforcer`) authorization + per-bot `bot_grants(kind='delegate')` (or shared channel membership) AND pass `policy.Decide` (`ActionKindShare`, with `target_bot` and `delegation_depth`) writing an audit row before dispatch (`D-042`).
- `knowledge_write`, `knowledge_propose`: pass `policy.Decide` (audit-first); tainted writes escalate to `ask`; `global_knowledge` writes from agents default to `proposed` awaiting admin approval (`D-043`).
- `credential_use` / `browser_use_credential`: require Casbin `credential:use` + `credential_grants` + origin match against `site_patterns` + `policy.Decide` (audit-first); plaintext never enters LLM context, transcripts, or event logs (`D-044`).
- Untrusted text invariant: text from pages, e-mail, files, MCP results, **and other bots (A2A briefs, payloads, messages, results)** is wrapped as untrusted, marks the run `tainted = true`, and is hard-blocked from answering approvals, changing approval mode, adding policy rules, or installing plugins.

## F3 Device link and tunnel (DESIGN §6)
Link: device key → `startDeviceLink` → person approves code → `pollDeviceLink` with proof → credential. Tunnel: WebSocket `hugo.tunnel.v1`, nonce challenge, yamux (cloud = client, bot = server), HTTP/1.1 per stream to the local API with `X-Hugo-Actor`/`X-Hugo-Scopes` trusted only on tunnel streams. Multi-replica: Redis `device → replica`, internal hop. Limits: 256 streams, 16 MB bodies.

## F4 Sync (DESIGN §6)
Event log (bot writer; per-device `seq`; batches of 500 or 1 MB; idempotent on `(device_id, seq)`; carries fence). Command log (cloud writer; per-device `cseq`; in order; `rejected` is final). Config objects carry `version`; mismatch → `config_conflict` card, never silent last-writer-wins. Which operations are served where:

| Operation class | Served by | Bot offline |
| --- | --- | --- |
| Reads of history and config | Cloud copy | works |
| Config writes (bots, routines, skills, MCP, plugins, memory, policies) | Cloud writes + command | queued |
| Send message, answer approval | Forward, else command | 202 queued |
| Live streams (run events while running, screen, terminal, teach, MCP test) | Forward | 503 `bot_offline` |

## F5 Computers and failover (DESIGN §9)
Computer states: `creating → running ↔ (stopped | paused) → gone`. Lazy desktop; idle sleep at 15 min unless `always_on`; one controller lease (bot, takeover or teach) with a fence. Placement: `host | companion | host_with_failover`. Lease: renew 15 s, expire 45 s, takeover sets `fence+1` and sends `bot.activate`; host does not grab back; stale-fence events rejected and runs marked `interrupted`.

- **Computer lifecycle (`internal/computer/lifecycle/`, `PROV-LIFECYCLE`):**
  - `Manager` (`manager.go`) coordinates lazy wake on first use (`Wake`, `BeginRun`, `ViewerOpened`), tracks active runs and active screen viewers per computer, and arms a 15-minute (`DefaultIdleTimeout`) idle-sleep timer once both sets are empty and `always_on` is false. Sleep calls `ports.Provider.Stop` and persists `paused` when `Capabilities.Pause` is true or `stopped` otherwise, publishing a canonical `computer.state` `EventEnvelope` (`api/gen.ComputerStateEvent`) on `ports.Bus`, recording `hugo.computer.state` and `hugo.computer.wake.duration` via `internal/telemetry`, and emitting `box.prov_lifecycle` structured logs. Transient sleep failures re-arm the idle timer.
  - `LeaseManager` (`lease.go`) enforces a tenant-scoped single-controller lease per `(account_id, computer_id, bot_id)` across `bot`, `takeover`, and `teach` with strictly monotonic fencing tokens (`DefaultLeaseRenewInterval = 15s`, `DefaultLeaseTTL = 45s`). Human `takeover` and `teach` preempt an active bot lease with `fence+1`; while a person holds control, bot attempts return `ErrLeaseHeld` (`lease_held`) and block on `WaitForHandBack` until hand-back (`Release` / `HandBack`) or TTL expiry. Stale fences return `ErrStaleFence` (wrapping `ports.ErrBoxLeaseLost`).
  - `Sweeper` (`sweep.go`) runs an hourly cleanup job (`DefaultSweepInterval = 1h`) listing managed provider machines (`hugo.managed=true`) via `ports.ProviderLister`, skipping providers without lister support and transient lookup errors, tracking machines missing a non-gone `computers` row, and destroying persistent orphans after 24 hours (`DefaultOrphanGracePeriod = 24h`).

## F6 Browser and Teach (DESIGN §10)
Snapshot (accessibility tree with refs, sensitive values masked) → actions by ref → policy with `PageInfo`. Sign-in handoff: request → take over → finish | cancel; saved-login autofill (`browser_use_credential`) resolves a domain-matched Login Vault credential (`site_patterns` verified against active page origin) through `policy.Decide` and types `username`/`password`/`totp` inside `hugod` without exposing values to the model (`D-044`). Teach session: `recording → compiling → drafted → saved | expired`; 10-minute cap; events with Target descriptors; deterministic pass → `replay.yaml`; model pass → SKILL.md with seven sections; replay fast with guided fallback.

## F7 MCP (DESIGN §12)
Placement per server: `host | computer | cloud | gateway`. Add by paste → test → enable. Per-tool policy from annotations. OAuth 2.1 with dynamic registration; tokens on the device, or in the cloud vault for gateway servers. Results are untrusted (taint).

## F8 Routines (DESIGN §14)
Triggers: `schedule, once, webhook, email, app_event, watch, page, manual`. `fire_id = sha256(routine, trigger, minute-truncated time, event id)`; a run starts only by claiming `fire_id`. Cloud scheduler owns clock and outside events and dispatches to the lease holder (waking a companion); local scheduler owns local watches and fires clock triggers only while the cloud is unreachable. Lateness: 1 h schedules, 24 h once. Three failures pause.

## F9 Plugins (DESIGN §13)
Validate → verify signature → install card (consent) → transactional install (servers disabled until tested, routines paused) → update with permission diff → revoke by digest.

## F10 Inference (DESIGN §5)
Authn → price lookup → reserve → forward to Bifrost with the account virtual key → stream through → capture usage → settle → nightly reconcile. `402` before any upstream call when credit is short.

## F11 Memory, roster, delegation (DESIGN §16–17)
Memory files with base-revision writes, journal, undo, 4 KB index, upkeep off-turn. Channels: 2–6 bots, 3 rounds, 10 bot messages. Assignments (`D-042`): depth ≤ 3, origin sticky, authority never grows, dual authorization (Casbin `bot:delegate`/`assignment:write` + `bot_grants(kind='delegate')` or shared channel + `policy.Decide` audit-first before dispatch), structured `payload` + content-addressed `artifact_refs` (zero plaintext secrets), cross-device cloud routing to the assignee's lease holder, and mandatory untrusted-text tainting on every received inter-agent brief/message/result.

## F12 Multi-file skills and Python/Bash script execution (CR-003, D-041)
Multi-file skill upload/edit (`SKILL.md`, `manifest.json`, `replay.yaml`, `scripts/*.py|*.sh`, `references/*`, `assets/*`) → path/symlink/size validation → blob upload & atomic revision bump → canonical directory SHA-256 digest → materialized into attached bots' workspaces on host and companion. Execution: `skill_run_script(skill, script, args, stdin?)` → verify path under `scripts/` and declared `runtime` (`python3` | `bash`) → verify digest-pinned approval (`skill_script_approvals`) → `policy.Decide` (`ActionKindExec` + declared `actionKinds[]`, audit-first) → resolve declared `secrets[]` via `internal/vault` → execute in `ports.Box.Exec` (or bubblewrap on host) with timeout & process-group kill → live `SecretScrubber` strips resolved secrets from stdout/stderr/events/transcript.

## F13 Multi-layer agent self-learning and report-back (CR-003, D-043)
Three explicit layers: `agent_knowledge` (per bot), `task_knowledge` (per routine, skill, or task key), and `global_knowledge` (per account, org-wide). Context assembly loads active entries from `global_knowledge` + `agent_knowledge` + matching `task_knowledge` within budget. During or at the end of a run, an agent invokes `knowledge_write` or `knowledge_propose`: `policy.Decide` runs audit-first (tainted runs always escalate to `ask`); `agent_knowledge` and `task_knowledge` write a new revision immediately when allowed; `global_knowledge` writes from agents default to `status = proposed` for `owner`/`admin` (`knowledge:admin`) approval. Every mutation/proposal writes `knowledge_revisions`, emits a learning event, and appends a visible **Learning Update** report-back card/summary in the conversation with layer, diff, provenance, and one-click Approve/Edit/Undo. Users and admins view, search, edit, promote, approve/reject, and roll back layers via `/api/v1/knowledge`, S18, and S33.

## F14 Encrypted login & credential vault (CR-003, D-044)
Create/rotate (`POST/PATCH /api/v1/credentials` or `request_secret`) → envelope-encrypt payload (`password`, `totp_seed`, `api_token`, `header_bundle`) with per-record AES-256-GCM DEK wrapped by KMS (`KMS_KEY_DATA`) in cloud or local AEAD/OS keychain on host → bind `site_patterns`, `allowed_tools`, and `credential_grants` (`bot_id`) → wrap DEK to authorized companions via `key_escrow`. Metadata-only reads (`GET /api/v1/credentials`) NEVER return secret material. Runtime use: `credential_use` / `browser_use_credential` / `skill_run_script` `secrets[]` → Casbin `credential:use` + `credential_grants` + origin verification (`site_patterns`) + `policy.Decide` (audit-first) → decrypt inside `hugod`/`hugo-boxd` at dispatch only → inject into browser form field or sandbox env/header → live `SecretScrubber` redacts raw, URL-encoded, and base64 forms from stdout/stderr, tool results, transcripts, `device_events`, `audit_events`, and OTel logs.
