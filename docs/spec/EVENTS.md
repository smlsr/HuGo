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
| `skill.saved` / `skill.proposed` | bot | skill store | id, revision, digest | clients |
| `teach.started` / `teach.stopped` / `teach.drafted` | bot | teach session | session id | clients |
| `mcp.server.health` / `mcp.reconnect.needed` | bot or gateway | health change | server id, state | clients |
| `plugin.installed` / `plugin.revoked` | bot / cloud | install lifecycle | name, version, digest | clients |
| `computer.state` / `computer.browser_restarted` | lifecycle | state change | computer id, state | clients, billing |
| `signin.requested` / `signin.finished` | bot | handoff | request id, site | clients, push |
| `bot.presence` / `device.revoked` / `session.revoked` | cloud | presence and revocation | ids | clients, hub |
| `lease.granted` / `bot.activate` | cloud | failover | bot, device, fence | devices |
| `audit.appended` | bot or cloud | audit row written | id, action, outcome | cloud projection |
| `usage.recorded` | cloud | ledger settle | account, model, tokens, cost | billing screens |
| `fleet.drift` | cloud | version mismatch persists | service, versions | operators |

Outbox rule: an event is written in the same transaction as the state change it describes, then published.

## Code generation (`make gen` / `make gen-events`, D-030)

`api/asyncapi/events.v1.yaml` (AsyncAPI 3.0.0) defines the canonical `EventEnvelope`, shared helper schemas (`EventMessageBlock`, `EventRunUsage`), and all 40 event types above with typed schemas and non-secret examples. `scripts/events/gen.go` (wired into `make gen` and `make gen-check` via `make/gen/events.mk`) deterministically generates:

- **Go (`api/gen/events.gen.go`):** `EventEnvelope`, `HugoEvent` interface (`Type() string`), one typed struct per event (`MessageCreatedEvent`, `RunDeltaEvent`, …), sorted `EventTypes()` / `IsKnownEventType`, registry-backed `NewEvent` / `DecodeEventData` / `DecodeEventEnvelope` / `EncodeEventEnvelope`, and sentinel `ErrUnknownEvent` for any unregistered event type.
- **TypeScript (`packages/api-client-ts/src/events.gen.ts`, re-exported from `@hugo/api-client-ts`):** `EVENT_TYPES`, `EventType`, `isEventType`, per-event payload and envelope interfaces, the `HugoEvent` discriminated union, exhaustive `matchHugoEvent` / `assertNeverEvent`, and runtime `parseHugoEvent` throwing `UnknownEventError`.
- **Dart (`packages/hugo_api/lib/events.gen.dart`, imported as `package:hugo_api/events.gen.dart`):** `hugoEventTypes`, `sealed class HugoEvent` with 40 `final class` event subclasses and typed data classes for exhaustive Dart 3 `switch` matching, plus `HugoEvent.fromJson` throwing `UnknownEventException`.
