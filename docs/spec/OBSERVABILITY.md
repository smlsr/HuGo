# OBSERVABILITY — OpenTelemetry only

Every metric, trace and log is produced with the OpenTelemetry SDK and exported over OTLP to `hugo-otel-collector`. Application code never imports a vendor telemetry SDK and exposes no `/metrics` endpoint. **There is no Datadog.**

Resource attributes on every signal: `service.name`, `service.version` (5-part), `service.instance.id`, `deployment.environment`.

## Collector

| Environment | Receivers | Processors | Exporters |
| --- | --- | --- | --- |
| local, ci | otlp (grpc 4317, http 4318 behind `/otlp/`) | batch, resource | `file` (`.local/otel/{metrics,traces,logs}.jsonl`, read by `make verify-otel`), `debug` |
| dev … prod (GCP) | otlp | memory_limiter, batch, resourcedetection | `googlecloud` (metrics, traces, logs), `googlemanagedprometheus` |

Local/CI collector implementation (`INF-COMPOSE-OTEL`): `deploy/compose/otel/collector.yaml`, `deploy/docker/otel.Dockerfile` (upstream `otel/opentelemetry-collector-contrib` + stamped `hugo-healthshim`), `deploy/compose/services.d/otel.yaml`, `make/stack/otel.mk` (`make verify-otel`), and `scripts/stack/otel_assert.py` (dynamically parses the Instrument catalog below and rejects undefined instruments, kind mismatches, version mismatches, and forbidden ID attributes).

Devices export through the tunnel to the cloud collector; a user switch turns device telemetry off. Content (messages, page text, tool arguments) is never in telemetry.

## Instrument catalog

| Name | Kind | Unit | Attributes (allowed values) | Feeds |
| --- | --- | --- | --- | --- |
| `hugo.http.server.duration` | histogram | ms | route, method, status_class, http.request.method, http.response.status_code | overview, latency alert |
| `hugo.fleet.version_match` | gauge | 1 | service, upgrade_window (true/false) | drift alert (15 min), /health |
| `hugo.authz.decisions` | counter | 1 | outcome (allow/deny), obj, act | security dashboard |
| `hugo.auth.logins` | counter | 1 | outcome, idp | security dashboard |
| `hugo.runs` | counter | 1 | status, origin | overview |
| `hugo.run.duration` | histogram | s | origin | overview |
| `hugo.tool.calls` | counter | 1 | tool_class, outcome | overview |
| `hugo.policy.decisions` | counter | 1 | outcome, kind, step | policy dashboard |
| `hugo.approvals` | counter | 1 | kind, answer | policy dashboard |
| `hugo.approval.wait` | histogram | s | kind | policy dashboard |
| `hugo.tunnel.sessions` | gauge | 1 | replica | tunnel dashboard |
| `hugo.tunnel.reconnects` | counter | 1 | reason | tunnel dashboard |
| `hugo.tunnel.forward.latency` | histogram | ms | op_class | tunnel alert |
| `hugo.sync.events` | counter | 1 | type_class | sync dashboard |
| `hugo.sync.lag_seconds` | gauge | s | — | sync alert |
| `hugo.events.connections` | gauge | 1 | replica | overview |
| `hugo.computer.state` | gauge | 1 | provider, state | computers dashboard |
| `hugo.computer.wake.duration` | histogram | s | provider | computers dashboard |
| `hugo.browser.frames` | counter | 1 | — | computers dashboard |
| `hugo.mcp.server.health` | gauge | 1 | placement, state | mcp dashboard |
| `hugo.routine.fires` | counter | 1 | result, trigger_kind | routines dashboard |
| `hugo.routine.fire.lateness` | histogram | s | trigger_kind | routines alert |
| `hugo.lease.takeovers` | counter | 1 | reason | failover dashboard |
| `hugo.inference.tokens` | counter | 1 | model, direction (in/out) | inference dashboard |
| `hugo.inference.cost_micros` | counter | 1 | model | inference dashboard |

Cardinality budget: no attribute may carry an id (account, bot, run, user). Ids go in spans and logs only.

## Spans

One trace per run: spans per model call, tool call, policy decision, MCP call, provider API call, tunnel forward. Trace context crosses the tunnel, the box RPC and Bifrost.

## Logs

`slog` JSON bridged to OTel logs. Required fields: `ts, level, msg, service, version, commit, trace_id, span_id`. Never log: tokens, secrets, passwords, message content, e-mail on auth refusal.

## Alerts and dashboards (Terraform, `deploy/terraform/modules/observability`)

Fleet drift (`hugo.fleet.version_match < 1` for 15 min outside an upgrade window) · tunnel forward p95 · sync lag · routine lateness · 5xx rate · inference upstream errors. Dashboards: `hugo-overview`, `hugo-tunnel`, `hugo-inference`.
