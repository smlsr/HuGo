# HUGO Dashboards (Datadog & Grafana)

Ready-to-import operational dashboards for HUGO's OpenTelemetry (`OTLP`) metrics catalog defined in [`docs/spec/OBSERVABILITY.md`](../docs/spec/OBSERVABILITY.md).

HUGO services (`hugo-cloud`, `hugod`) emit metrics **exclusively via the OpenTelemetry SDK over OTLP** to `hugo-otel-collector` — never via vendor Go SDKs (`statsd`, `dd-trace`, `prometheus/client_golang`) and never via a `/metrics` scrape endpoint. `hugo-otel-collector` fans out OTLP streams to Datadog, Grafana Cloud / Mimir / Prometheus OTLP, and Google Cloud Monitoring.

## Board Inventory

| Focus Area | Datadog JSON | Grafana JSON (v39+) |
|---|---|---|
| **1. API & SLA Monitoring** — 99.9% availability SLO, p50/p95/p99 latency vs SLA target, error-budget burn, in-flight requests, traffic & errors by `api_category` and `route_pattern`, `4xx`/`5xx`/`429`/`402`/`403` drilldowns | [`datadog/hugo-api-sla-overview.json`](datadog/hugo-api-sla-overview.json) | [`grafana/hugo-api-sla-overview.json`](grafana/hugo-api-sla-overview.json) |
| **2. Model Selections, Token Usage & Inference Performance** — `direct`/`auto`/`profile` selection share, `cloud_bifrost`/`team_byok`/`personal_byok` tier split, provider & model popularity, `input`/`output`/`cached`/`reasoning` token rates, TTFT & inference duration, fallbacks/retries, budget & quota checks | [`datadog/hugo-ai-models-tokens-usage.json`](datadog/hugo-ai-models-tokens-usage.json) | [`grafana/hugo-ai-models-tokens-usage.json`](grafana/hugo-ai-models-tokens-usage.json) |
| **3. Usage Time, Bot Execution Pipeline & Debugging** — active compute usage seconds & run duration by `runtime_target` and `trigger_kind`, active sessions & duration by `endpoint_kind`, multi-stage pipeline latency, MCP/tool calls & latency, auth & Casbin denials, scheduler/worker health, runtime error triage | [`datadog/hugo-runtime-usage-debugging.json`](datadog/hugo-runtime-usage-debugging.json) | [`grafana/hugo-runtime-usage-debugging.json`](grafana/hugo-runtime-usage-debugging.json) |

## OTel Collector OTLP Metric Name Normalization

Every metric referenced in these dashboards corresponds 1:1 to a cataloged instrument in [`docs/spec/OBSERVABILITY.md`](../docs/spec/OBSERVABILITY.md) (verified automatically by `TestCR038_AC6_DashboardsContractMatchesObservabilitySpec` in `internal/telemetry/dashboards_test.go`).

| OTel Instrument (`OBSERVABILITY.md`) | Kind | Unit | Datadog Metric (OTLP `datadog` exporter) | Grafana / Prometheus / Mimir Metric (OTLP Prometheus normalization) |
|---|---|---|---|---|
| `hugo.http.server.requests` | counter | `1` | `hugo.http.server.requests` | `hugo_http_server_requests_total` |
| `hugo.http.server.duration` | histogram | `ms` | `hugo.http.server.duration` | `hugo_http_server_duration_milliseconds_{bucket,sum,count}` |
| `hugo.http.server.in_flight` | updowncounter | `1` | `hugo.http.server.in_flight` | `hugo_http_server_in_flight` |
| `hugo.http.server.sla.breaches` | counter | `1` | `hugo.http.server.sla.breaches` | `hugo_http_server_sla_breaches_total` |
| `hugo.model.selections` | counter | `1` | `hugo.model.selections` | `hugo_model_selections_total` |
| `hugo.model.routing.duration` | histogram | `ms` | `hugo.model.routing.duration` | `hugo_model_routing_duration_milliseconds_{bucket,sum,count}` |
| `hugo.model.fallbacks` | counter | `1` | `hugo.model.fallbacks` | `hugo_model_fallbacks_total` |
| `hugo.llm.tokens` | counter | `1` | `hugo.llm.tokens` | `hugo_llm_tokens_total` |
| `hugo.llm.inference.duration` | histogram | `ms` | `hugo.llm.inference.duration` | `hugo_llm_inference_duration_milliseconds_{bucket,sum,count}` |
| `hugo.llm.ttft` | histogram | `ms` | `hugo.llm.ttft` | `hugo_llm_ttft_milliseconds_{bucket,sum,count}` |
| `hugo.runtime.run.duration` | histogram | `s` | `hugo.runtime.run.duration` | `hugo_runtime_run_duration_seconds_{bucket,sum,count}` |
| `hugo.runtime.compute.seconds` | counter | `s` | `hugo.runtime.compute.seconds` | `hugo_runtime_compute_seconds_total` |
| `hugo.pipeline.stage.duration` | histogram | `ms` | `hugo.pipeline.stage.duration` | `hugo_pipeline_stage_duration_milliseconds_{bucket,sum,count}` |
| `hugo.pipeline.stage.hits` | counter | `1` | `hugo.pipeline.stage.hits` | `hugo_pipeline_stage_hits_total` |
| `hugo.pipeline.steps` | histogram | `1` | `hugo.pipeline.steps` | `hugo_pipeline_steps_{bucket,sum,count}` |
| `hugo.pipeline.percent_complete` | histogram | `1` | `hugo.pipeline.percent_complete` | `hugo_pipeline_percent_complete_{bucket,sum,count}` |
| `hugo.pipeline.confidence_pct` | histogram | `1` | `hugo.pipeline.confidence_pct` | `hugo_pipeline_confidence_pct_{bucket,sum,count}` |
| `hugo.tool.calls` | counter | `1` | `hugo.tool.calls` | `hugo_tool_calls_total` |
| `hugo.tool.duration` | histogram | `ms` | `hugo.tool.duration` | `hugo_tool_duration_milliseconds_{bucket,sum,count}` |
| `hugo.sessions.active` | updowncounter | `1` | `hugo.sessions.active` | `hugo_sessions_active` |
| `hugo.sessions.duration` | histogram | `s` | `hugo.sessions.duration` | `hugo_sessions_duration_seconds_{bucket,sum,count}` |
| `hugo.tunnel.sessions` | gauge | `1` | `hugo.tunnel.sessions` | `hugo_tunnel_sessions` |
| `hugo.events.connections` | gauge | `1` | `hugo.events.connections` | `hugo_events_connections` |
| `hugo.quota.checks` | counter | `1` | `hugo.quota.checks` | `hugo_quota_checks_total` |
| `hugo.billing.budget.events` | counter | `1` | `hugo.billing.budget.events` | `hugo_billing_budget_events_total` |
| `hugo.auth.decisions` | counter | `1` | `hugo.auth.decisions` | `hugo_auth_decisions_total` |
| `hugo.authz.decisions` | counter | `1` | `hugo.authz.decisions` | `hugo_authz_decisions_total` |
| `hugo.worker.jobs` | counter | `1` | `hugo.worker.jobs` | `hugo_worker_jobs_total` |
| `hugo.worker.job.duration` | histogram | `ms` | `hugo.worker.job.duration` | `hugo_worker_job_duration_milliseconds_{bucket,sum,count}` |
| `hugo.routine.fires` | counter | `1` | `hugo.routine.fires` | `hugo_routine_fires_total` |
| `hugo.routine.fire.lateness` | histogram | `s` | `hugo.routine.fire.lateness` | `hugo_routine_fire_lateness_seconds_{bucket,sum,count}` |
| `hugo.runtime.errors` | counter | `1` | `hugo.runtime.errors` | `hugo_runtime_errors_total` |

### Collector Attribute Mapping Notes
- **Datadog (`datadog` exporter in `otelcol-contrib`)**: Enable `metrics.histograms.mode: distributions` so `p50:`, `p95:`, `p99:`, and `heatmap` queries evaluate native Datadog distribution percentiles over OTel histograms. Resource attributes `deployment.environment` and `service.name` map automatically to Datadog tags `env` and `service`.
- **Grafana / Prometheus / Mimir (`otlphttp` or `prometheusremotewrite` exporter)**: Keep default OTel-to-Prometheus suffix translation (`add_metric_suffixes: true`) and promote resource attributes `deployment.environment` → `env` and `service.name` → `service` (via `resource_to_telemetry_conversion.enabled: true` or relabeling in the collector).
- **Cardinality guarantee**: None of the metrics or template variables use entity IDs (`account_id`, `user_id`, `org_id`, `bot_id`, `run_id`, `task_id`, `device_id`, `key_id`) or PII (`email`, raw URL paths). Every filter uses bounded, low-cardinality dimensions.

## Importing Dashboards

### Datadog

1. **Web UI**: Go to **Dashboards → New Dashboard → Settings (gear) → Import Dashboard JSON** and paste or upload any file in `dashboards/datadog/`.
2. **CLI / API** (one command per board):

```bash
for f in dashboards/datadog/*.json; do
  curl -fsS -X POST "https://api.${DD_SITE:-datadoghq.com}/api/v1/dashboard" \
    -H "Content-Type: application/json" \
    -H "DD-API-KEY: ${DD_API_KEY}" \
    -H "DD-APPLICATION-KEY: ${DD_APP_KEY}" \
    -d "@${f}" >/dev/null
  echo "Imported ${f}"
done
```

### Grafana

1. **Web UI**: Go to **Dashboards → New → Import → Upload dashboard JSON file**, select any file in `dashboards/grafana/`, and choose your Prometheus / Mimir / Grafana Cloud OTLP datasource for `$datasource`.
2. **HTTP API** (one command per board):

```bash
for f in dashboards/grafana/*.json; do
  jq '{dashboard: ., overwrite: true, folderId: 0}' "${f}" | \
    curl -fsS -X POST "${GRAFANA_URL}/api/dashboards/db" \
      -H "Content-Type: application/json" \
      -H "Authorization: Bearer ${GRAFANA_API_TOKEN}" \
      -d @- >/dev/null
  echo "Imported ${f}"
done
```

3. **File Provisioning**: Mount `dashboards/grafana/` into `/var/lib/grafana/dashboards/hugo` with a standard Grafana `providers.yaml` entry for automatic GitOps provisioning.
