# ADR-004: Dual Routine Schedulers (Cloud Postgres + Local `hugod` SQLite)

- **Status:** Accepted
- **Date:** 2026-04-01
- **Spec references:** [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F8, F25), [`docs/spec/SCHEMA.md`](../spec/SCHEMA.md), [`docs/spec/INFRA.md`](../spec/INFRA.md)

## Context

HUGO users schedule both cloud-hosted routines (including 24/7 companion workflows and multi-step DAGs such as the seeded 12-step Morning Routine) and local-only host routines that access desktop files, local VPN sites, or local BYOK models even when the laptop is temporarily disconnected from the cloud. A cloud-only scheduler fails when a laptop is offline, while a local-only scheduler cannot fire unattended cloud routines when the user's laptop is asleep.

## Decision

Operate **two symmetric schedulers** sharing one deterministic `fire_id` idempotency contract (`fire.FireID`):

1. **Cloud Scheduler (`hugo-cloud-scheduler`):** Polls Cloud SQL Postgres 17 for due cloud/companion routines (`schedule`, `webhook`, `inbound-email`, `watch`), claims deterministic `fire_id` rows inside serializable/atomic transactions, and dispatches single-step (`F8`) or topological DAG (`F25`, `CAP-RTN-ORCHESTRATOR`) runs via `hugo-cloud-worker` or the tunnel hub (`hugo-cloud-hub`).
2. **Local Scheduler (in-process inside `hugod`):** Polls the host bot's local SQLite WAL store (`hugod.db`), claims the same deterministic `fire_id` when the host is offline or owns local placement, executes locally against `hugod`, and projects `routine_runs` / `routine_step_runs` upstream through `SYNC-OUTBOX` once connectivity returns.
3. **Exactly-once deduplication:** Because both schedulers compute identical deterministic `fire_id` keys for a `(routine_id, scheduled_slot)` pair and persist them via natural-key upsert / `ON CONFLICT DO NOTHING`, reconnection or host-to-companion failover never double-fires a routine or double-meters `routine:<fire_id>:<step_key>` usage.

## Consequences

- **Positive:** Host routines continue running reliably offline; cloud and companion routines run 24/7 when laptops sleep; failover between host and companion preserves schedule continuity without duplicate side effects.
- **Positive:** Every side effect in both schedulers passes `policy.Decide` and writes its hash-chained pre-dispatch audit row before execution (`F2`).
- **Trade-off:** Routine definitions and DAG step specs (`routine_workflows`, `routine_steps`) must remain schema-compatible across Postgres 17 (`db/migrations/`) and SQLite (`db/migrations/bot/`), enforced by expand-only migrations and sync tests.
