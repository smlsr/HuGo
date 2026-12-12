# DOMAIN FLOWS

Normative summaries; DESIGN.md has the long form and code. Paths in DESIGN.md are read with prefix `/api/v1` (00-FREEZE C-1).

## F1 Run (DESIGN §5)
States: `queued → running → (waiting_approval | waiting_user) → running → done | failed | cancelled | interrupted`. One run per conversation at a time. Each step: assemble context → stream turn → for each tool call: **policy.Decide → (ask: card, park) → audit append → dispatch → result**. Step limit 50. Parked runs pin model and credentials. Tool results over 64 KB go to a workspace file. Screenshots beyond the last three become placeholders.

## F2 Policy decision (DESIGN §15)
Order: 1 hard blocks → 2 action kinds (`pay, send, publish, delete, share, credential_change, account_setting` always ask unless allowed on that kind's own card) → 3 rules (org, user, conversation; strictest wins; rule error asks) → 4 taint escalation → 5 mode (`ask | auto | full`). Answers: `allow_once | allow_conversation | allow_always | deny`. Audit row is written before dispatch; if audit fails the call is not dispatched.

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
Snapshot (accessibility tree with refs, sensitive values masked) → actions by ref → policy with `PageInfo`. Sign-in handoff: request → take over → finish | cancel. Teach session: `recording → compiling → drafted → saved | expired`; 10-minute cap; events with Target descriptors; deterministic pass → `replay.yaml`; model pass → SKILL.md with seven sections; replay fast with guided fallback.

## F7 MCP (DESIGN §12)
Placement per server: `host | computer | cloud | gateway`. Add by paste → test → enable. Per-tool policy from annotations. OAuth 2.1 with dynamic registration; tokens on the device, or in the cloud vault for gateway servers. Results are untrusted (taint).

## F8 Routines (DESIGN §14)
Triggers: `schedule, once, webhook, email, app_event, watch, page, manual`. `fire_id = sha256(routine, trigger, minute-truncated time, event id)`; a run starts only by claiming `fire_id`. Cloud scheduler owns clock and outside events and dispatches to the lease holder (waking a companion); local scheduler owns local watches and fires clock triggers only while the cloud is unreachable. Lateness: 1 h schedules, 24 h once. Three failures pause.

## F9 Plugins (DESIGN §13)
Validate → verify signature → install card (consent) → transactional install (servers disabled until tested, routines paused) → update with permission diff → revoke by digest.

## F10 Inference (DESIGN §5)
Authn → price lookup → reserve → forward to Bifrost with the account virtual key → stream through → capture usage → settle → nightly reconcile. `402` before any upstream call when credit is short.

## F11 Memory, roster, delegation (DESIGN §16–17)
Memory files with base-revision writes, journal, undo, 4 KB index, upkeep off-turn. Channels: 2–6 bots, 3 rounds, 10 bot messages. Assignments: depth ≤ 3, origin sticky, authority never grows.
