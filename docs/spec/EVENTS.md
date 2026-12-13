# EVENTS

Defined in `api/asyncapi/events.v1.yaml`; one generated Go struct, TS union member and Dart class per event. Envelope: `{type, account_id, device_id, seq, fence, at, bot_id?, conversation_id?, run_id?, data}`. Never in a payload: secrets, tokens, passwords, masked field values, raw page HTML.

| Event | Publisher | When | Min data | Subscribers |
| --- | --- | --- | --- | --- |
| `message.created` | bot | a message is final | id, role, blocks | cloud projection, clients |
| `run.started` / `run.delta` / `run.finished` / `run.failed` / `run.cancelled` / `run.interrupted` | bot (interrupted: cloud) | run lifecycle | run id, status, usage on end | clients, billing |
| `tool.started` / `tool.finished` | bot | around dispatch | call id, tool, kind, summary, decision | clients, audit |
| `approval.requested` / `approval.answered` | bot | card lifecycle | id, kind, summary, answer | clients, push |
| `question.asked` / `question.answered` | bot | ask_user, request_secret, sign-in | id, kind | clients, push |
| `config.changed` | bot or cloud | any config object version changes | object type, id, version, base_version | sync, clients |
| `config.conflict` | cloud | version mismatch | both versions | clients |
| `routine.fired` / `routine.run.finished` / `routine.paused` | cloud or bot | routine lifecycle | fire id, routine id, status | clients |
| `memory.changed` | bot | memory write or undo | path, rev | cloud projection |
| `knowledge.updated` / `knowledge.proposed` / `knowledge.approved` | bot or cloud | layered knowledge write, proposal, approval, rejection, rollback, or delete | entry_id, layer, scope_id, key, rev, status, summary, actor | clients, audit |
| `skill.saved` / `skill.proposed` | bot | skill store | id, revision, digest | clients |
| `skill.script.executed` | bot | skill script finishes | skill_id, script_path, script_sha256, runtime, exit_code, duration_ms, decision | clients, audit |
| `teach.started` / `teach.stopped` / `teach.drafted` | bot | teach session | session id | clients |
| `mcp.server.health` / `mcp.reconnect.needed` | bot or gateway | health change | server id, state | clients |
| `plugin.installed` / `plugin.revoked` | bot / cloud | install lifecycle | name, version, digest | clients |
| `computer.state` / `computer.browser_restarted` | lifecycle | state change | computer id, state | clients, billing |
| `browser.route.selected` / `browser.backend.failover` / `browser.backend.health` | bot or cloud | route decision, ordered failover, or backend health transition | bot id / backend id, backend kind, tier, site origin, health | clients, audit |
| `signin.requested` / `signin.finished` | bot | handoff | request id, site | clients, push |
| `bot.presence` / `device.revoked` / `session.revoked` | cloud | presence and revocation | ids | clients, hub |
| `lease.granted` / `bot.activate` | cloud | failover | bot, device, fence | devices |
| `audit.appended` | bot or cloud | audit row written | id, action, outcome | cloud projection |
| `usage.recorded` | cloud or bot | ledger settle / local BYOK telemetry | account, model, tokens, hosted_by, cost | billing screens |
| `usage.budget.threshold` / `usage.budget.exceeded` | cloud | monthly HUGO Cloud budget alert or cap reached | budget_id, bot_id?, period, spend_micros, limit_micros | billing screens, notifications |
| `usage.reconciled` | cloud | nightly reconciliation finishes | period, kind, ledger_micros, upstream_micros, drift_bps, alert_raised | operators |
| `fleet.drift` | cloud | version mismatch persists | service, versions | operators |
| `credential.used` / `credential.rotated` / `credential.revoked` | bot or cloud | domain-verified credential dispatch or vault lifecycle changes | credential id, name, kind, bot id, target origin, action (zero secrets) | clients, audit |
| `assignment.created` / `assignment.updated` / `assignment.completed` | bot or cloud | A2A delegation lifecycle | assignment_id, root_id, parent_id, depth, requester_bot_id, assignee_bot_id, mode, status, artifact_count | clients, cloud projection |
| `research.bundle.updated` | bot or cloud | research gatherer lifecycle | bundle id, status, sources count, notes count, sub-questions progress, artifact format | clients |
| `model.selection.resolved` / `model.profile.changed` / `model.policy.changed` | cloud or bot (profile/policy: cloud) | CR-010 Step 1 select resolution or model profile/policy change | selection_id / profile_id / policy_id, scope / lock_mode, resolved_target / version (zero prompt or secret text) | clients, sync, telemetry |

Outbox rule: an event is written in the same transaction as the state change it describes, then published.

## Code generation (`make gen` / `make gen-events`, D-030)

`api/asyncapi/events.v1.yaml` (AsyncAPI 3.0.0) defines the canonical `EventEnvelope`, shared helper schemas (`EventMessageBlock`, `EventRunUsage`), and all 60 event types above with typed schemas and non-secret examples. `scripts/events/gen.go` (wired into `make gen` and `make gen-check` via `make/gen/events.mk`) deterministically generates:

- **Go (`api/gen/events.gen.go`):** `EventEnvelope`, `HugoEvent` interface (`Type() string`), one typed struct per event (`MessageCreatedEvent`, `RunDeltaEvent`, …), sorted `EventTypes()` / `IsKnownEventType`, registry-backed `NewEvent` / `DecodeEventData` / `DecodeEventEnvelope` / `EncodeEventEnvelope`, and sentinel `ErrUnknownEvent` for any unregistered event type.
- **TypeScript (`packages/api-client-ts/src/events.gen.ts`, re-exported from `@hugo/api-client-ts`):** `EVENT_TYPES`, `EventType`, `isEventType`, per-event payload and envelope interfaces, the `HugoEvent` discriminated union, exhaustive `matchHugoEvent` / `assertNeverEvent`, and runtime `parseHugoEvent` throwing `UnknownEventError`.
- **Dart (`packages/hugo_api/lib/events.gen.dart`, imported as `package:hugo_api/events.gen.dart`):** `hugoEventTypes`, `sealed class HugoEvent` with 60 `final class` event subclasses and typed data classes for exhaustive Dart 3 `switch` matching, plus `HugoEvent.fromJson` throwing `UnknownEventException`.

## Bot event log (`RUN-EVENTS`)

`internal/bot/eventlog` implements `hugod`'s local SQLite event log, wired onto `hugod` in `cmd/hugod/wire.go` (`register(eventlog.Wire)`, discoverable via `eventlog.FromApp(a)`):

- **Local SQLite schema:** `EnsureSchema` idempotently creates `event_seq` (single-row monotonic counter allocated via `UPDATE event_seq SET next_seq = next_seq + 1 WHERE id = 1 RETURNING next_seq` so rolled-back transactions leave zero gaps), `events` (`seq`, `account_id`, `device_id`, `fence`, `type`, `at`, `at_ns`, `bot_id`, `conversation_id`, `run_id`, `data`, `payload`, `payload_bytes`, `folded`, `acked` plus account/bot/conversation/run/unacked indexes), and `bot_fences` (`(account_id, bot_id) -> fence`).
- **Transactional outbox participation:** `Log` implements `ports.Tx` (`InTx` with nested `SAVEPOINT` rollback support and serialized post-commit fan-out), provides `WithTx(ctx, *sql.Tx)` returning `(ctx, flush)` for caller-managed transactions, and accepts `Config.TxExtractor` for external transaction managers (`G-035`).
- **Delta folding & safety:** When appending a finalized assistant `message.created` event for a `run_id`, `Append` loads all un-folded `run.delta` rows for that `(account_id, run_id)` inside the same transaction, folds them via `FoldDeltas` when `Blocks` is empty (`text`, `thinking`, and `tool_call` with `ref = tool_call_id` only — raw `arguments_delta` is never copied into `EventMessageBlock.Text`), and marks those delta rows `folded = 1` without deleting them so local cursor replay still works while outbox upload skips redundant raw deltas.
- **Per-bot lease fencing:** `SetFence` / `CurrentFence` enforce strictly monotonic per-bot lease epochs within each account; stale appends or fence regressions return `ErrStaleFence` (wrapping `ports.ErrConflict`).
- **Local fan-out:** `Subscribe(ctx, Filter)` enforces account scoping via `ports.RequireAccount`, registers the subscriber in `Hub` before SQLite replay from `SinceSeq`, drains overlapping live events with `seq <= lastSeq` deduplication for exact-once ascending delivery, filters by `BotID`/`ConversationID`, and isolates `Append` from slow consumers via a bounded per-subscriber queue (`MaxQueueSize`, terminating with `ErrSlowConsumer`).
- **Outbox batching & telemetry:** `EventsAfter(ctx, afterSeq, maxCount, maxBytes)` serves unacked, non-folded batches bounded by count (default `500`) and serialized bytes (default `1 MiB`, never stalling on a single large event); `MarkAcked` and `AckedSeq` advance the cloud sync watermark; `RecordSyncLag` records `hugo.sync.lag_seconds` (`Float64Gauge`, unit `s`, zero datapoint attributes) and `run.run_events` structured logs never emit message content or secrets.
- **Outbox upload pump (`SYNC-OUTBOX`):** `internal/sync/outbox` (`outbox.go`, `blobs.go`) consumes `eventlog.Log` over the bot-opened yamux sync stream (`cmd/hugod/wire.go` `syncoutbox.Wire`), pre-uploads referenced content-addressed blobs to cloud signed URLs (deduping via `SignedURL.Exists` and checking local SHA-256) strictly before sending the citing batch, sends batches of up to `500` events or `1 MiB`, marks `MarkAcked` on validated contiguous cloud `ack` frames (resending idempotently on `(device_id, seq)` after mid-flight drops), and applies jittered exponential backoff (`1s`..`60s`) on errors while logging `tun.sync_outbox` without secrets or message content.
- **Offline routine fire reconciliation (`RTN-SCHED-LOCAL`):** `internal/routines/local` (`scheduler.go`, `reconcile.go`, wired via `cmd/hugod/wire.go` `localroutines.Wire`) appends `routine.fired` and `routine.run.finished` envelopes (carrying the deterministic `fire_id`, `routine_id`, `trigger_id`, `scheduled_at`, and `status`) to `eventlog.Log` and wakes `sync/outbox.Outbox` on reconnect so `hugo-cloud` records the same `fire_id` (`ReconcileCloudEnvelopes` / `ReconcileCloudFires`) and drops any `pending` duplicate copy before dispatch.

## Cloud event stream (`API-EVENTS`)

`internal/cloud/events` implements `GET /api/v1/events` (`openEventStream`, `x-status: implemented` in `api/openapi/paths/events.yaml`, wired onto `hugo-cloud --role api` via `cloudevents.WireApp` in `cmd/hugo-cloud/wire.go`):

- **Handshake & authz:** Enforces Casbin `(event, read)` in domain `acct:<account_id>` (`owner`/`admin`/`member`/`viewer`/`approver` allow, `operator` 403 deny), rejects cross-tenant `X-Hugo-Account`, `account_id`, `bot_id`, or `conversation_id` selectors with HTTP `404 not_found` plus a hash-chained `audit_events` refusal row omitting target name and email, answers plain HTTP requests without RFC 6455 upgrade headers with `400 invalid_request` Problem JSON, stamps `X-Hugo-Version` / `X-Hugo-Commit`, and optionally negotiates WebSocket subprotocol `hugo.events.v1` (accepting both comma-separated and repeated RFC 6455 `Sec-WebSocket-Protocol` header lines).
- **Control frames & per-subscription Casbin:** Over the upgraded WebSocket, clients send `subscribe` (`{type, bot_id?, conversation_id?, account_id?, since?}`), `unsubscribe`, and `ping` (answered with `pong`). Every `subscribe` frame re-checks live Casbin `(event, read)` plus `(bot, read)` / `(conversation, read)` and tenant ownership: cross-tenant targets receive `{"type":"error","code":"not_found",...}` with a refusal audit row omitting the target name while **keeping the WebSocket open**; same-tenant Casbin denials receive `{"type":"error","code":"forbidden",...}` keeping the socket open.
- **Gapless replay to live handoff:** On connect, all concurrent connections for an account synchronize on `accountBusHub.ensureStarted()` so `ports.Bus` subscriptions are active before replay begins (evicting failed hubs and resetting startup state on transient bus errors so retries recover cleanly). On each accepted subscription, the handler registers a `replaying` subscription before querying tenant-scoped `device_events` with SQL/store pushdown for `since` (integer `seq`, `<device_id>:<seq>`, `<devA>:<seqA>,<devB>:<seqB>`, or `*:<floor>,<devA>:<seqA>,<devB>:<seqB>`), failing closed with an `internal_error` frame (`ErrReplayTruncated`, never emitting `subscribed`) if matching rows exceed `MaxReplayScanPages`, streams persisted rows in ascending `(seq, at, device_id)` order, deduplicates overlapping durable live events from `events.<account_id>` by `(device_id, seq)` and content signature, transitions atomically to live fan-out, and sends a `{"type":"subscribed",...,"cursor":N,"replayed":K}` catch-up frame.
- **Presence & computer state (`presence.go`):** `PresenceHub` fans out `bot.presence` and `computer.state` bus topics strictly isolated by `account_id` (failing closed on payloads missing `account_id`), delivering matching updates to account-wide and bot-scoped (including matched `bot.computer_id`) subscriptions. Ephemeral `PresenceHub` frames (including process-local `eventSeq` counters from `tunnelhub.Hub` and `lifecycle.Manager` that are never persisted in `device_events`) are strictly isolated from durable `device_events` `since`, `seenSeq`, and `writtenPerDevice` cursors, while content-signature deduplication suppresses duplicate deliveries and dual-topic echoes of identical committed envelopes (attaching flush-ordered durable cursor tracking to the prior `PresenceHub` delivery when the `PresenceHub` copy precedes the authoritative `events.<account_id>` copy so no duplicate frame is emitted and no device cursor is lost).
- **Slow-consumer isolation:** Each connection has a bounded outbound queue (`DefaultSendQueueSize = 256`) and tracks durable written cursor progress per active subscription (initialized from each subscription's `since` cursor and advanced only as durable frames for that subscription finish writing). When saturated, the server never blocks the shared bus or other subscribers; it computes the safe minimum resume watermark across all active subscriptions, emits a terminal `{"type":"error","code":"slow_consumer","cursor":...}` frame (scalar integer for single-device scalar subscriptions preserving initial `since` if evicted before new durable writes, or composite `"[*:<floor>,]<devA>:<seqA>,<devB>:<seqB>"` string preserving non-zero `scalarFloor` for quiet devices on multi-device/composite subscriptions), and closes with WebSocket status `4429` (`slow_consumer:cursor=...`) so reconnecting with `since` resumes without gaps or cross-device skips.
- **Observability:** Records cataloged `hugo.events.connections` (`Int64Gauge`, unit `1`, attribute `replica` only — zero entity IDs; resource `service.version` stamped by `internal/telemetry`), emits span `events.open_stream`, and logs structured `api.api_events` entries without tokens, secrets, message content, or emails.

## Planned capability events (CR-003, D-041..D-044)

The following event types will be added to `api/asyncapi/events.v1.yaml` and the canonical table above (and regenerated via `make gen`) by their owning `CAP-*` tickets (never carrying secret values, passwords, or raw tokens):

All four CR-003 capability event families (`skill.script.executed`, `assignment.*`, `credential.*`, and `knowledge.*`) are now shipped in `api/asyncapi/events.v1.yaml` and the canonical table above.

## Planned browser backend events (`CR-007`, `D-045`..`D-048`)

`browser.route.selected`, `browser.backend.failover`, and `browser.backend.health` were promoted into `api/asyncapi/events.v1.yaml` and the canonical table above by `CAP-BRW-ROUTER`. The remaining additive fields below will be added when `BRW-SIGNIN` runs `make gen`:

- `signin.requested` (additive fields in `BRW-SIGNIN`: `handoff_mode`, `backend_kind`, `live_view_available`) — extends the existing sign-in handoff event so `S07 Live computer` knows whether to open `box_screencast`, `provider_live_view`, or `local_host_window` (never putting the signed `live_view_url` token in the broadcast event payload; clients fetch it over authenticated `takeOverSignIn`).

## Planned product-capability events (`CR-009`, `D-051..D-058`)

Added to `api/asyncapi/events.v1.yaml` and regenerated via `make gen` by their owning `CAP-*` tickets in Wave 11..13 (never carrying secrets, OTP/TOTP digits, passwords, or raw tokens):

- `client.update.required` (`CAP-UPDATE-GATE`, runtime `ports.Bus` emission shipped in `internal/cloud/versiongate/` and `internal/bot/selfupdate/`): publisher `cloud` (on HTTP `426` / WS `4426`) or `bot` (`hugod` background policy poller); emitted when mandatory client update enforcement triggers; min data `platform`, `current_version`, `min_supported_version` (plus `update_url`, `message`, `transport`/`source`).
- `research.bundle.updated` (`CAP-RESEARCH-GATHERER`, promoted to canonical table above): publisher `bot` or `cloud`; emitted across the Research Mode Gatherer lifecycle (`decomposing` → `gathering` → `synthesizing` → `done`/`failed`); min data `bundle_id`, `status`, `sources_count`, `notes_count`, `sub_questions_done`, `sub_questions_total`, `artifact_format`.
- `routine.dag.started`, `routine.step.updated` (canonical step transition event emitted by `internal/routines/orchestrator/briefing.go`, superseding draft name `routine.step.state_changed`), `routine.dag.briefing_compiled` (`CAP-RTN-ORCHESTRATOR`): publisher `bot` or `cloud`; emitted across multi-step Routine DAG waves and final briefing synthesis; min data `routine_id`, `fire_id`, `step_key`, `status`, `attempt` (strictly secret-free metadata).
- `mfa.challenge.detected`, `mfa.totp.injected`, `mfa.otp.matched`, `mfa.hitl.requested`, `mfa.hitl.submitted`, `mfa.attempt_cap_reached` (`CAP-MFA-BROKER`): publisher `bot` or `cloud`; emitted across the 4-layer MFA/2FA/Passkey broker lifecycle (strictly metadata; zero OTP/TOTP digits or secret values).
- `storage.cache.evicted`, `storage.cache.cleared`, `storage.policy.updated` (`CAP-STORAGE-CORE`): publisher `bot` or `cloud`; emitted when local cache eviction, safe clear, or storage tier policy updates occur; min data `device_id`, `category`, `freed_bytes`, `remaining_bytes`, `protected_auth_profiles_untouched`.
- `integration.discovered`, `integration.consent.decided`, `integration.policy.updated`, `integration.route.forced_browser` (`CAP-MCP-DISCOVERY`): publisher `bot` or `cloud`; emitted on multi-protocol discovery, admin consent decision, domain policy change, or explicit `force_browser` routing; min data `domain`, `protocol`, `connector_id`, `routing_mode`, `decision`.

## Model selection & profile events (`CR-010`, `D-065`..`D-068`)

`model.selection.resolved`, `model.profile.changed`, and `model.policy.changed` were promoted into `api/asyncapi/events.v1.yaml` and the canonical table above by `CAP-MDL-API` (`make gen-events`), carrying strictly secret-free and prompt-free metadata:

- `model.selection.resolved` (publisher: cloud or bot; when: Step 1 `select` or turn start resolves a `cloud:*` or `local:*` model; min data: `selection_id`, `conversation_id`, `bot_id`, `mode_requested`, `profile_id`, `resolved_target`, `provider_scope`, `reasoning_effort`, `decision_source`; subscribers: clients, telemetry).
- `model.profile.changed` (publisher: cloud; when: a `model_profiles` record is created, updated, or deleted; min data: `profile_id`, `scope`, `bot_id`, `version`, `op`; subscribers: sync, clients).
- `model.policy.changed` (publisher: cloud; when: an `account_model_policies` row or override is created, updated, or deleted; min data: `policy_id`, `lock_mode`, `bot_id`, `role_name`, `version`; subscribers: sync, paired `hugod` daemons, clients).

## Usage tagging & budget events (`CR-012`, `D-070`..`D-073`, `INFER-CREDITS`)

Promoted into `api/asyncapi/events.v1.yaml`, the canonical event table above, and generated Go/TypeScript/Dart bindings in `INFER-CREDITS` (never carrying prompt text, tool arguments, secrets, or BYOK keys):

- `usage.recorded` (additive optional fields on `usage.recorded`: `idempotency_key`, `kind`, `call_kind`, `provider`, `model`, `model_ref`, `sku`, `hosted_by`, `bot_id`, `conversation_id`, `run_id`, `root_run_id`, `step_index`, `tool_call_id`, `selection_id`, `input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, `total_tokens`, `embedding_tokens`, `seconds`, `bytes`, `latency_ms`, `outcome`, `provider_cost_micros`, `billed_cost_micros`, `estimated_provider_cost_micros`, `rate_card_version`; publisher: `cloud` for HuGo Cloud services, `bot` for local/BYOK telemetry synced via `SYNC-INGEST`).
- `usage.budget.threshold` (publisher: `cloud`; when: an account or bot monthly `hugo_cloud` `billed_cost_micros` first crosses `alert_threshold_pct` in a billing period; min data: `budget_id`, `bot_id?`, `period`, `spend_micros`, `limit_micros`, `threshold_pct`; subscribers: billing screens, notifications).
- `usage.budget.exceeded` (publisher: `cloud`; when: an account or bot monthly `hugo_cloud` `billed_cost_micros` reaches `monthly_limit_micros`; min data: `budget_id`, `bot_id?`, `period`, `spend_micros`, `limit_micros`, `hard_stop_enabled`; subscribers: billing screens, notifications).
- `usage.reconciled` (publisher: `cloud`; when: nightly reconciliation completes for an account; min data: `period`, `kind`, `ledger_micros`, `upstream_micros`, `drift_bps`, `alert_raised`; subscribers: operators).
