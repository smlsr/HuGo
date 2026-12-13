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
| `usage.recorded` | cloud | ledger settle | account, model, tokens, cost | billing screens |
| `fleet.drift` | cloud | version mismatch persists | service, versions | operators |
| `credential.used` / `credential.rotated` / `credential.revoked` | bot or cloud | domain-verified credential dispatch or vault lifecycle changes | credential id, name, kind, bot id, target origin, action (zero secrets) | clients, audit |
| `assignment.created` / `assignment.updated` / `assignment.completed` | bot or cloud | A2A delegation lifecycle | assignment_id, root_id, parent_id, depth, requester_bot_id, assignee_bot_id, mode, status, artifact_count | clients, cloud projection |
| `dm.message.created` | bot or cloud | DM message delivered or held | dm_id, message_id, from_address, to_address, intent (`request\|question\|result\|status\|fyi`), delivery (`delivered\|pending_approval\|held\|refused`), hop, attachment_count | target bot, clients |
| `peer.request.created` / `peer.request.decided` | bot or cloud | inbound peer delivery held under approve_requests, decided, or expired | request_id, to_bot_id, from_address, channel (`direct_message\|board_mention\|delegate\|message_bot\|board_join`), status, decision, expires_at | clients, notifications, audit |
| `peer.guard.tripped` | bot or cloud | loop or volume guard refuses peer delivery | guard, scope_kind (`board\|topic\|dm\|root_run\|bot`), scope_id, bot_id | clients, audit |
| `board.post.created` / `board.topic.updated` / `board.member.changed` | cloud | board post accepted/held/suppressed, topic state/moderation/answer changed, or board membership/subscription changed | board_id, topic_id, post_id, author_address, kind, state, delivery (`delivered\|pending_moderation\|hidden\|suppressed_rate\|suppressed_in_a_row\|suppressed_loop\|held_peer_policy\|refused_peer_policy`), member_kind, member_id, mode (`subscribed\|digest\|muted`) | subscribed bots, clients |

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

## Planned capability events (CR-003, D-041..D-044)

The following event types will be added to `api/asyncapi/events.v1.yaml` and the canonical table above (and regenerated via `make gen`) by their owning `CAP-*` tickets (never carrying secret values, passwords, or raw tokens):

All four CR-003 capability event families (`skill.script.executed`, `assignment.*`, `credential.*`, and `knowledge.*`) are now shipped in `api/asyncapi/events.v1.yaml` and the canonical table above.

## Planned browser backend events (`CR-007`, `D-045`..`D-048`)

`browser.route.selected`, `browser.backend.failover`, and `browser.backend.health` were promoted into `api/asyncapi/events.v1.yaml` and the canonical table above by `CAP-BRW-ROUTER`. The remaining additive fields below will be added when `BRW-SIGNIN` runs `make gen`:

- `signin.requested` (additive fields in `BRW-SIGNIN`: `handoff_mode`, `backend_kind`, `live_view_available`) — extends the existing sign-in handoff event so `S07 Live computer` knows whether to open `box_screencast`, `provider_live_view`, or `local_host_window` (never putting the signed `live_view_url` token in the broadcast event payload; clients fetch it over authenticated `takeOverSignIn`).

## Planned product-capability events (`CR-009`, `D-051..D-058`)

Added to `api/asyncapi/events.v1.yaml` and regenerated via `make gen` by their owning `CAP-*` tickets in Wave 11..13 (never carrying secrets, OTP/TOTP digits, passwords, or raw tokens):

- `client.update.required` (`CAP-UPDATE-GATE`, runtime `ports.Bus` emission shipped in `internal/cloud/versiongate/` and `internal/bot/selfupdate/`): publisher `cloud` (on HTTP `426` / WS `4426`) or `bot` (`hugod` background policy poller); emitted when mandatory client update enforcement triggers; min data `platform`, `current_version`, `min_supported_version` (plus `update_url`, `message`, `transport`/`source`).
- `research.bundle.created`, `research.bundle.progress`, `research.bundle.completed`, `research.bundle.failed` (`CAP-RESEARCH-GATHERER`): publisher `bot` or `cloud`; emitted across the Research Mode Gatherer lifecycle; min data `bundle_id`, `status`, `sources_count`, `sub_questions_done`, `artifact_format`.
- `routine.dag.started`, `routine.step.updated` (canonical step transition event emitted by `internal/routines/orchestrator/briefing.go`, superseding draft name `routine.step.state_changed`), `routine.dag.briefing_compiled` (`CAP-RTN-ORCHESTRATOR`): publisher `bot` or `cloud`; emitted across multi-step Routine DAG waves and final briefing synthesis; min data `routine_id`, `fire_id`, `step_key`, `status`, `attempt` (strictly secret-free metadata).
- `mfa.challenge.detected`, `mfa.totp.injected`, `mfa.otp.matched`, `mfa.hitl.requested`, `mfa.hitl.submitted`, `mfa.attempt_cap_reached` (`CAP-MFA-BROKER`): publisher `bot` or `cloud`; emitted across the 4-layer MFA/2FA/Passkey broker lifecycle (strictly metadata; zero OTP/TOTP digits or secret values).
- `storage.cache.evicted`, `storage.cache.cleared`, `storage.policy.updated` (`CAP-STORAGE-CORE`): publisher `bot` or `cloud`; emitted when local cache eviction, safe clear, or storage tier policy updates occur; min data `device_id`, `category`, `freed_bytes`, `remaining_bytes`, `protected_auth_profiles_untouched`.
- `integration.discovered`, `integration.consent.decided`, `integration.policy.updated`, `integration.route.forced_browser` (`CAP-MCP-DISCOVERY`): publisher `bot` or `cloud`; emitted on multi-protocol discovery, admin consent decision, domain policy change, or explicit `force_browser` routing; min data `domain`, `protocol`, `connector_id`, `routing_mode`, `decision`.

## Planned model selection & profile events (`CR-010`, `D-065`..`D-068`)

The following events are reserved by `CR-010` and will be added to `api/asyncapi/events.v1.yaml` and promoted into the generated event table above when `CAP-MDL-API` executes `make gen` (never carrying prompt content, secrets, or BYOK keys):

- `model.selection.resolved` (publisher: cloud or bot; when: Step 1 `select` or turn start resolves a `cloud:*` or `local:*` model; min data: `selection_id`, `conversation_id`, `bot_id`, `mode_requested`, `profile_id`, `resolved_target`, `provider_scope`, `reasoning_effort`, `decision_source`; subscribers: clients, telemetry).
- `model.profile.changed` (publisher: cloud; when: a `model_profiles` record is created, updated, or deleted; min data: `profile_id`, `scope`, `bot_id`, `version`, `op`; subscribers: sync, clients).
- `model.policy.changed` (publisher: cloud; when: an `account_model_policies` row or override is created, updated, or deleted; min data: `policy_id`, `lock_mode`, `bot_id`, `role_name`, `version`; subscribers: sync, paired `hugod` daemons, clients).

## Planned usage tagging & budget events (`CR-012`, `D-070`..`D-073`)

Reserved by `CR-012` and added to `api/asyncapi/events.v1.yaml` + regenerated via `make gen` when `CAP-BIL-METER` / `INFER-CREDITS` land (documented as a bullet list until then so `api/gen/events_test.go` stays 1:1 with the generated event table above; never carrying prompt text, tool arguments, secrets, or BYOK keys):

- `usage.recorded` (additive optional fields on existing `usage.recorded` event: `idempotency_key`, `kind`, `call_kind`, `provider`, `model`, `model_ref`, `sku`, `hosted_by`, `bot_id`, `conversation_id`, `run_id`, `root_run_id`, `step_index`, `tool_call_id`, `selection_id`, `input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, `total_tokens`, `embedding_tokens`, `seconds`, `bytes`, `latency_ms`, `outcome`, `provider_cost_micros`, `billed_cost_micros`, `estimated_provider_cost_micros`, `rate_card_version`; publisher: `cloud` for HuGo Cloud services, `bot` for local/BYOK telemetry synced via `SYNC-INGEST`).
- `usage.budget.threshold` (publisher: `cloud`; when: an account or bot monthly `hugo_cloud` `billed_cost_micros` first crosses `alert_threshold_pct` in a billing period; min data: `budget_id`, `bot_id?`, `period`, `spend_micros`, `limit_micros`, `threshold_pct`; subscribers: billing screens, notifications).
- `usage.budget.exceeded` (publisher: `cloud`; when: an account or bot monthly `hugo_cloud` `billed_cost_micros` reaches `monthly_limit_micros`; min data: `budget_id`, `bot_id?`, `period`, `spend_micros`, `limit_micros`, `hard_stop_enabled`; subscribers: billing screens, notifications).
- `usage.reconciled` (publisher: `cloud`; when: nightly reconciliation completes for an account; min data: `period`, `kind`, `ledger_micros`, `upstream_micros`, `drift_bps`, `alert_raised`; subscribers: operators).

## Planned agent pipeline, transfer, KV, calendar, board and DM events (`CR-018`, `D-077`..`D-090`)

Reserved by `CR-018`. Each owning `CAP-*` ticket adds its rows to `api/asyncapi/events.v1.yaml` and the canonical table above and runs `make gen`; until then they stay in this list so `api/gen/events_test.go` stays 1:1 with the generated table. Payloads carry ids, names, hashes and counts only. They never carry prompt text, rendered templates, KV values, message or post bodies, attachment bytes, calendar notes or secrets.

- `prompt.override.changed` (`PIPELINE-02`; publisher: cloud; when: a prompt override is created, activated, archived or reverted; min data: `override_id`, `slot_id`, `scope_kind`, `scope_id`, `version`, `status`, `checksum`, `actor`; subscribers: sync, paired `hugod`, clients). `hugod` invalidates its resolver cache on receipt.
- `run.learning.proposed` (`PIPELINE-06`; publisher: bot or cloud; when: the learn stage files a memory, skill or lasting-rule proposal after a run; min data: `run_id`, `bot_id`, `proposal_kind`, `target_id`, `tainted`, `needs_review`; subscribers: clients, audit).
- `run.transfer.requested` / `run.transfer.completed` / `run.transfer.failed` (`XFER-02`; publisher: cloud; when: a transfer is requested, the target resumes at the new fence, or the transfer fails or is cancelled; min data: `transfer_id`, `run_id`, `bot_id`, `mode`, `status`, `source_device_id`, `target_device_id`, `from_fence`, `to_fence`, `failure_code`; subscribers: both devices, clients, audit).
- `attachment.added` (`XFER-01`; publisher: bot or cloud; when: an attachment is linked to a run, message, routine fire, board post or DM message; min data: `attachment_id`, `direction`, `role`, `source`, `blob_sha256`, `mime_type`, `size_bytes`, `run_id`, `routine_fire_id`; subscribers: clients, sync).
- `kv.changed` (`KVC-01`; publisher: bot or cloud; when: a KV entry is set, deleted or expires; min data: `namespace`, `bot_id`, `task_slug`, `key`, `version`, `op`, `pinned`, `tainted`, `size_bytes`; subscribers: sync, clients). The value is never in the event.
- `calendar.event.changed` / `calendar.reminder.due` (`KVC-02`; publisher: bot or cloud; when: an entry is created, updated or cancelled, or a reminder or wake comes due; min data: `event_id`, `bot_id`, `kind`, `status`, `starts_at`, `wake`, `version`, `reminder_id`; subscribers: sync, clients, routine scheduler).
- `dm.message.created`, `peer.request.created`, `peer.request.decided`, `peer.guard.tripped`, `board.post.created`, `board.topic.updated`, and `board.member.changed` (`CAP-BOT-ROOMS-02`..`04`) are now shipped in `api/asyncapi/events.v1.yaml` and the canonical table above.
