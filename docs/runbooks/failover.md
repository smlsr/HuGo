# Runbook: Failover

- **Audience:** Operators and platform engineers
- **Scope:** Host-to-companion bot failover (`F5`), cloud compute provider failover (Fly/E2B), Browser MCP failover (`F15`), and control-plane recovery
- **Related specs:** [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F5, F15), [`docs/spec/INFRA.md`](../spec/INFRA.md)

## 1. Host-to-Companion Bot Failover (`F5`)

When a bot uses placement `host_with_failover` and the user's primary `hugod` host goes offline:

1. `hugo-cloud-hub` marks the host heartbeat stale (> 60 s) and updates presence (`bot.presence`).
2. `hugo-cloud-scheduler` / `hugo-cloud-api` fails over eligible non-`local_only` runs to the paired cloud companion (`Atlas box` / `Research box`).
3. **Corporate VPN / `local_only` safety invariant (`CR-007`):** Domains classified as `mode: local_only` or RFC 1918 / `.local` / `.internal` **never** fail over to a cloud browser or cloud companion. They park under `queue_and_notify` or return `ErrHostOfflineLocalOnly` until the host reconnects.
4. Confirm companion health via CLI or `S15 Companions`:

```bash
hugo computers health local --json
```

## 2. Companion Computer Provider Failover (Fly ↔ E2B)

1. Check provider health on `S29 Operator console` (`/operator`) and `GET /api/v1/healthz?all=true`.
2. Verify whether the issue is provider-wide or single-machine (`computer.state` events on `S20 Activity and audit`).
3. For a wedged companion browser inside a healthy companion container, trigger `browser-restart` on `S07 Live computer` (`POST /api/v1/computers/{computerId}/restart-browser`) before recreating the machine.
4. If an upstream compute provider experiences a regional outage, reprovision new companions on the alternate enabled provider (`fly` or `e2b`) via `S15 Companions` or `POST /api/v1/computers`.

## 3. Cloud Control-Plane Recovery & Drift Detection

1. Check public and fleet health endpoints:

```bash
curl -fsS "${API_URL}/api/v1/public/platform-status"
curl -fsS "${API_URL}/api/v1/healthz?all=true"
```

2. If `allVersionMatch` is `false` (single workload drifted during a partial rollout or failover), inspect the `DRIFT` row (`health-row-<service>`) on `S21` (`/health`), check Cloud Monitoring alert `HUGO (<env>) Fleet Version Drift`, and re-converge the fleet by redeploying the target release digest:

```bash
make deploy ENV="$ENV" REL="$REL"
```

3. Run the readiness gate and clean-log check once stabilized:

```bash
make ready ENV="$ENV"
make verify-clean-logs ENV="$ENV"
```

## Automated Drill

```bash
make test FACET=failover
bash tests/drills/drift.sh --dry-run
```
