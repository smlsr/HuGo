# OBSERVABILITY — OpenTelemetry only

Every metric, trace and log is produced with the OpenTelemetry SDK and exported over OTLP to `hugo-otel-collector`. Application code never imports a vendor telemetry SDK and exposes no `/metrics` endpoint. **There is no Datadog.**

Resource attributes on every signal: `service.name`, `service.version` (5-part), `service.instance.id`, `deployment.environment`.

## Collector

| Environment | Receivers | Processors | Exporters |
| --- | --- | --- | --- |
| local, ci | otlp (grpc 4317, http 4318 behind `/otlp/`) | batch, resource | `file` (`.local/otel/{metrics,traces,logs}.jsonl`, read by `make verify-otel`), `debug` |
| dev … prod (GCP) | otlp | memory_limiter, batch, resourcedetection | `googlecloud` (metrics, traces, logs), `googlemanagedprometheus` |

Local/CI collector implementation (`INF-COMPOSE-OTEL`): `deploy/compose/otel/collector.yaml`, `deploy/docker/otel.Dockerfile` (upstream `otel/opentelemetry-collector-contrib` + stamped `hugo-healthshim`), `deploy/compose/services.d/otel.yaml`, `make/stack/otel.mk` (`make verify-otel`), and `scripts/stack/otel_assert.py` (dynamically parses the Instrument catalog below and rejects undefined instruments, kind mismatches, version mismatches, and forbidden ID attributes).

Cloud collector implementation (`INF-TF-OTEL`, `D-025`, `CAP-PLAT-OTEL-SUPERVISOR`): `deploy/helm/hugo/otel/collector.cloud.yaml` (receivers `otlp` gRPC `:4317` / HTTP `:4318`, `health_check` extension `127.0.0.1:13133`, processors `memory_limiter`, `resourcedetection` with `detectors: [env, gcp]` and `override: false` so `service.version` and `service.name` stamped by HUGO services are preserved, `transform/gmp_gauges` normalizing unit-`1` OTel gauges to `""` before GMP export so `googlemanagedprometheus` emits `hugo_fleet_version_match` and `hugo_events_connections` without a `_ratio` suffix while keeping `_total`/`_seconds`/`_milliseconds` on counters/histograms, and `batch`; exporters `googlecloud` for traces/metrics/logs and `googlemanagedprometheus` for metrics defaulting to `${env:GOOGLE_CLOUD_PROJECT:-hugo-517401}`) mounted by `deploy/helm/hugo/templates/otel.yaml` (`hugo-otel-collector` Deployment and ClusterIP Service in namespace `hugo-system`, KSA `hugo-otel-collector` matching `INF-TF-GKE` Workload Identity, running the `otel.Dockerfile` image as non-root UID `10001` with `hugo-healthshim` serving `/healthz` on `:8080`, `OTEL_GCP_PROJECT_ID=hugo-517401`, and `OTEL_CONFIG_RELOAD_MODE=sighup_then_restart`).

Platform OTel Config & Reload Supervisor (`CAP-PLAT-OTEL-SUPERVISOR`, `CR-014`): `internal/platform/otel/` and `internal/cloud/api/platform/otel_handlers.go` (wired in `cmd/hugo-cloud/wire.go` and `cmd/hugod/wire.go`) serve `getPlatformOtelStatus`, `getPlatformOtelConfig`, `putPlatformOtelConfig`, `validatePlatformOtelConfig`, `reloadPlatformOtelConfig`, and `restartPlatformOtel` (Casbin `platform_otel:read|write|admin`; under tenant-scoped requests carrying `X-Hugo-Account: acme`, `operator` receives `200`, `acme` owners receive `403`, and cross-tenant `globex` owners receive `404`). Config validation is deterministic and secret-safe without mutating active revisions (rejecting plaintext credentials, `${VAR:-default}` secret fallbacks, non-string secret scalars, invalid GCP exporter project IDs, and credentials in `summary`/`reason`). Mutations record pre-mutation immutable audits with fail-closed mirroring before touching disk or signalling the collector; reloads atomically write collector YAML (`tmp` + `fsync` + `rename`), coordinate with `deploy/compose/otel/entrypoint.sh` over `.active-collector.yaml` symlink + nonce-correlated `.req`/`.ack` files (`SIGHUP` confirmed via `upSince` change first, then supervised restart fallback), gate `/healthz` verification on a matching `outcome=ok` + digest ack, track pending vs applied revisions with a `processed_through` watermark, and execute bounded detached rollback + recovery verification (reporting `rolled_back` only when disk restore, ack, and post-rollback `/healthz` succeed, returning `503` fail-closed otherwise). Baseline revision seeded idempotently via `seed/manifests/272-platform-observability.yaml`.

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
| `hugo.browser.route_decisions` | counter | 1 | tier, backend_kind, outcome | computers dashboard |
| `hugo.mcp.server.health` | gauge | 1 | placement, state | mcp dashboard |
| `hugo.routine.fires` | counter | 1 | result, trigger_kind | routines dashboard |
| `hugo.routine.fire.lateness` | histogram | s | trigger_kind | routines alert |
| `hugo.lease.takeovers` | counter | 1 | reason | failover dashboard |
| `hugo.inference.tokens` | counter | 1 | model, direction (in/out) | inference dashboard |
| `hugo.inference.cost_micros` | counter | 1 | model | inference dashboard |
| `hugo.usage.events` | counter | 1 | kind (llm/router/embedding/multimodal/computer/browser/mcp/routine/storage), call_kind (turn/router/autoreview/computer_mode/upkeep/compaction/subagent/resource), hosted_by (hugo_cloud/byok/local/platform_included), credential_source (platform_managed/tenant_byok/platform_none), provider, outcome (ok/error/cancelled/rate_limited/budget_exceeded/insufficient_credit/duplicate) | inference dashboard |
| `hugo.usage.billed_cost_micros` | counter | 1 | kind, call_kind, provider, hosted_by (hugo_cloud) | inference dashboard |
| `hugo.usage.estimated_cost_micros` | counter | 1 | kind, call_kind, provider, hosted_by (byok) | inference dashboard |
| `hugo.usage.tokens` | counter | 1 | model, provider, call_kind, hosted_by (hugo_cloud/byok/local), credential_source (platform_managed/tenant_byok/platform_none), token_kind (uncached_input/cache_read/cache_write/output/reasoning/embedding) | inference dashboard |
| `hugo.usage.latency` | histogram | ms | kind, call_kind, provider, hosted_by (hugo_cloud/byok/local), credential_source (platform_managed/tenant_byok/platform_none), outcome | inference dashboard |
| `hugo.usage.runtime_seconds` | counter | s | kind (computer/browser/routine), provider, hosted_by (hugo_cloud/byok/local) | computers dashboard |
| `hugo.usage.storage_bytes` | counter | By | op (upload/egress), provider, hosted_by (hugo_cloud/local) | overview |
| `hugo.billing.budget.events` | counter | 1 | event (threshold/exceeded), hard_stop (true/false) | inference dashboard |
| `hugo.billing.recon.drift_bps` | gauge | 1 | kind (llm/computer/browser) | inference dashboard |
| `hugo.inference.stage.ops` | counter | 1 | op (put/consume/evict/expired/miss) | inference dashboard |

Cardinality budget: no attribute may carry an id (account, bot, run, user). Ids go in spans and logs only.

Catalog and lint enforcement (`OBS-DASH`): `internal/telemetry/catalog/catalog_test.go` parses the table above and verifies 1:1 parity (name, kind, unit, attributes, and `Metric*` constants) with `internal/telemetry/instruments.go` as well as GMP PromQL metric parity across the three Cloud Monitoring dashboards; `scripts/lint/telemetry.sh` rejects any vendor telemetry import (`statsd`, `dd-trace`, `datadog`, Prometheus client, `promhttp`, OTel Prometheus pull exporter) in Go files or `go.mod` and any `/metrics` HTTP handler registration.

## Planned CR-010 instruments (`CAP-MDL-SELECTOR`)

Promoted into `## Instrument catalog`, `internal/telemetry/instruments.go`, and `deploy/terraform/modules/observability/dashboards.tf` (`hugo-inference`) when `CAP-MDL-SELECTOR` lands (kept separate from the active table above so `internal/telemetry/catalog` parity stays 1:1 with shipped code until wired):

| Name | Kind | Unit | Attributes (allowed values) | Feeds |
| --- | --- | --- | --- | --- |
| `hugo.inference.selections` | counter | 1 | mode (cloud/profile/manual), provider_scope (cloud/local), decision_source (direct/router_fast/fallback_heuristic), outcome (ok/policy_denied/error) | inference dashboard |
| `hugo.inference.selector.duration` | histogram | ms | mode, decision_source | inference dashboard |

## CR-012 usage & billing telemetry (`CAP-BIL-METER`, `INFER-CREDITS`)

All nine CR-012 usage and billing instruments (`hugo.usage.events`, `hugo.usage.billed_cost_micros`, `hugo.usage.estimated_cost_micros`, `hugo.usage.tokens`, `hugo.usage.latency`, `hugo.usage.runtime_seconds`, `hugo.usage.storage_bytes`, `hugo.billing.budget.events`, `hugo.billing.recon.drift_bps`) are promoted into `## Instrument catalog` above and wired in `internal/telemetry/instruments.go` and `internal/billing/meter` (**strictly zero entity IDs** in metric attributes — `account_id`, `bot_id`, `run_id`, and `user_id` belong in spans and structured `slog` logs only).

Structured `slog` usage log event (`usage.recorded`, emitted in-process by `hugo-cloud` and `hugod` via `internal/billing/meter`): includes `ts`, `level`, `msg`, `service`, `version`, `commit`, `trace_id`, `span_id`, `account_id`, `bot_id`, `conversation_id`, `run_id`, `root_run_id`, `user_id`, `kind`, `call_kind`, `provider`, `model`, `model_ref`, `sku`, `hosted_by`, `credential_source`, `input_tokens`, `uncached_input_tokens`, `cache_read_tokens`, `cache_write_tokens`, `output_tokens`, `reasoning_tokens`, `total_tokens`, `unit_kind`, `quantity`, `latency_ms`, `outcome`, `provider_cost_micros`, `billed_cost_micros`, `estimated_provider_cost_micros`, and `idempotency_key` — never prompt text, tool arguments, credentials, or email addresses.

## Spans

One trace per run: spans per model call, tool call, policy decision, MCP call, provider API call, tunnel forward. Trace context crosses the tunnel, the box RPC and Bifrost.

## Logs

`slog` JSON bridged to OTel logs. Required fields: `ts, level, msg, service, version, commit, trace_id, span_id`. Never log: tokens, secrets, passwords, message content, e-mail on auth refusal. `CR-014` adds `scripts/stack/clean_logs_check.py` as the turnkey hygiene gate for local container logs, collector file output, and cloud Google Logging exports so stack bring-up fails on unexpected `WARN` / `ERROR` records.

## Alerts and dashboards (Terraform, `deploy/terraform/modules/observability`)

Fleet drift (`hugo.fleet.version_match < 1` for 15 min outside an upgrade window) · tunnel forward p95 · sync lag · routine lateness · 5xx rate · inference upstream errors. Dashboards: `hugo-overview`, `hugo-tunnel`, `hugo-inference`.

Implemented in `deploy/terraform/modules/observability/` (`INF-TF-OTEL`, wired into `deploy/terraform/envs/dev/main.tf`):
- `google_monitoring_alert_policy.fleet_version_drift` (`HUGO (<env>) Fleet Version Drift`): PromQL condition `min by (service) (hugo_fleet_version_match{upgrade_window!="true"}) < 1` with `duration = "900s"` (15 min), `evaluation_interval = "60s"`, and `disable_metric_validation = true` (so initial `terraform apply` succeeds before Helm deploys workloads), verified in cloud readiness by `scripts/ready.d/41-otel-cloud.sh`.
- `google_monitoring_dashboard.hugo_overview` (`hugo-overview (<env>)`, in `main.tf`): PromQL mosaic dashboard covering the `overview` instruments (`hugo.fleet.version_match`, `hugo.http.server.duration`, `hugo.runs`, `hugo.run.duration`, `hugo.tool.calls`, `hugo.events.connections`); kept in `main.tf` to preserve `INF-TF-OTEL` and `tests/infra/tf_otel_test.sh` compatibility.
- `google_monitoring_dashboard.hugo_tunnel` (`hugo-tunnel (<env>)`, in `dashboards.tf`, `OBS-DASH`): PromQL mosaic dashboard covering the `tunnel` catalog instruments (`hugo.tunnel.sessions`, `hugo.tunnel.reconnects`, `hugo.tunnel.forward.latency`).
- `google_monitoring_dashboard.hugo_inference` (`hugo-inference (<env>)`, in `dashboards.tf`, `OBS-DASH`): PromQL mosaic dashboard covering the `inference` catalog instruments (`hugo.inference.tokens`, `hugo.inference.cost_micros`).
- `google_project_iam_member.otel_collector_roles`: least-privilege bindings (`roles/monitoring.metricWriter`, `roles/cloudtrace.agent`, `roles/logging.logWriter`) controlled by `manage_collector_iam` (defaults to `true` standalone; set `false` in `envs/dev` where `module.gke` already owns those exact bindings).
- Fleet parity emitter (`internal/cloud/fleet/prober.go`, `INF-FLEET`, `D-036`): records `hugo.fleet.version_match` (`Int64Gauge`, unit `1`, datapoint attributes `service`, `upgrade_window`, zero entity IDs; resource attributes `service.name`, `service.version`, `deployment.environment` stamped by `internal/telemetry`) on each gateway/fleet health evaluation and logs structured `inf.inf_fleet` events.
- Bot event log sync-lag emitter (`internal/bot/eventlog/log.go`, `RUN-EVENTS`): records `hugo.sync.lag_seconds` (`Float64Gauge`, unit `s`, zero datapoint attributes; resource attributes `service.name`, `service.version`, `deployment.environment` stamped by `internal/telemetry`) on `hugod` startup (`eventlog.Wire`), post-commit `Append`, `MarkAcked`, and periodic refresh, and logs structured `run.run_events` records (IDs and outcome only; never message content or secrets).
- Bot run-loop emitter (`internal/agent/loop/runner.go`, `RUN-LOOP`): records `hugo.runs` (`Int64Counter`, unit `1`, attributes `status`, `origin`), `hugo.run.duration` (`Float64Histogram`, unit `s`, attribute `origin`), and `hugo.tool.calls` (`Int64Counter`, unit `1`, attributes `tool_class`, `outcome`) with zero entity-ID metric attributes and resource `service.version` stamped by `internal/telemetry`, emits one trace per run (`run.execute` with child spans `run.model_turn`, `run.policy_decide`, `run.tool_dispatch`), and logs structured `run.run_loop` records (`account_id`, `bot_id`, `run_id`, `outcome`, `steps`, `error_code` — never message content, tool arguments, or secrets).
- Built-in shell and file tools (`internal/tools/fs/{shell,files}.go`, `RUN-TOOLS-FS`): emits child spans (`tools.fs.shell`, `tools.fs.read_file`, `tools.fs.write_file`, `tools.fs.list_dir`) and structured `run.run_tools_fs` logs (`account_id`, `bot_id`, `run_id`, `tool`, `outcome`, and `exit_code` for `shell` — never command arguments, stdout/stderr, file contents, tokens, or secrets).
- Bot run-park emitter (`internal/agent/park/park.go`, `RUN-PARK`): records `hugo.runs`, `hugo.run.duration`, and `hugo.tool.calls` via `internal/telemetry` with zero entity-ID metric attributes and stamped `service.version`, emits spans `run.execute`, `run.resume`, `run.cancel_parked`, `run.model_turn`, `run.policy_decide`, and `run.tool_dispatch`, and logs structured `run.run_park` records (`account_id`, `bot_id`, `run_id`, `outcome`, `status`, `wait_kind`, `steps`, `error_code` — never message content, tool arguments, or secrets).
- Multi-step routine DAG orchestrator (`internal/routines/orchestrator/{dag,runner,batch_approval,briefing,usage}.go`, `CAP-RTN-ORCHESTRATOR`): records cataloged `hugo.routine.fires` (`Int64Counter`, unit `1`, attributes `result`, `trigger_kind` = `dag`; strictly zero entity IDs in metric attributes), emits trace spans (`routine.dag.execute`, `routine.dag.step`, `routine.dag.batch_approval`, `routine.dag.compile_briefing`), logs structured `rtn.cap_rtn_orchestrator` summaries (`account_id`, `bot_id`, `routine_id`, `fire_id`, `run_id`, `status`, step/wave counts — never step outputs, prompts, tool arguments, or secrets), and records CR-012 step usage through `MeterUsageRecorder` over `ports.UsageMeter` (`kind=routine`, `call_kind=resource`, `provider=hugo-cloud`, `sku=routine:dag:step`, `unit_kind=execution`, `hosted_by`, `routine_run_id`, `bot_id`, `idempotency_key=routine:<fire_id>:<step_key>`).
- Memory store and memory tools (`internal/memory/store/{store,tools}.go`, `MEM-STORE`): emits spans (`memory.store.index`, `memory.store.read`, `memory.store.write`, `memory.store.undo`, `memory.store.search`, `tools.memory.read`, `tools.memory.write`) and structured `mem.mem_store` logs (`account_id`, `bot_id`, `run_id`, `outcome`, `path`, `rev` — never file content, tokens, or secrets; no new catalog metrics).
- Memory upkeep and conversation search (`internal/memory/upkeep/{upkeep,search}.go`, `MEM-UPKEEP`): emits spans (`memory.upkeep.run`, `memory.upkeep.model`, `memory.upkeep.rotate_logs`, `memory.search.session`, `tools.memory.session_search`) and structured `mem.mem_upkeep` logs (`account_id`, `bot_id`, `run_id`, `outcome` plus byte/count metadata — never file content, search queries, message snippets, tokens, or secrets; no new catalog metrics).
- Computer-mode handoff emitter (`internal/agent/computermode/mode.go`, `RUN-COMPUTER-MODE`): reuses `hugo.tool.calls` (`Int64Counter`, unit `1`, attributes `tool_class`, `outcome`, zero entity-ID attributes; no new catalog instruments), emits child spans (`run.computer_mode`, `run.computer_mode.model_turn`, `run.policy_decide`, `run.tool_dispatch`) on the parent run trace, and logs structured `run.run_computer_mode` records (`account_id`, `bot_id`, `run_id`, `outcome`, `steps`, `engine`, `model`, `error_code` — never message content, goals, summaries, tool arguments, or secrets).
- Browser live-view screencast & takeover emitter (`internal/browser/live/{screencast,takeover}.go`, `BRW-LIVE`, `CR-007`): records `hugo.browser.frames` (`Int64Counter`, unit `1`, zero datapoint attributes; resource `service.version` stamped by `internal/telemetry`) on every relayed screencast frame, emits spans (`live.screencast.start`, `live.screencast.stop`, `live.takeover.acquire`, `live.takeover.renew`, `live.takeover.handback`, `live.takeover.input`, `live.takeover.handoff`), and logs structured `brw.brw_live` records (`account_id`, `bot_id`, `run_id`, `outcome` plus safe non-secret metadata — never typed text, keystrokes, provider API keys, or signed Live View tokens).
- Browser router emitter (`internal/browser/router/router.go`, `CAP-BRW-ROUTER`): records `hugo.browser.route_decisions` (`Int64Counter`, unit `1`, attributes `tier`, `backend_kind`, `outcome`, zero entity-ID attributes), emits spans (`browser.router.resolve`, `browser.router.preview`, `browser.router.open`, `browser.router.health_probe`), publishes AsyncAPI `browser.route.selected`, `browser.backend.failover`, and `browser.backend.health` events (origin only, never query tokens or secrets), and logs structured `brw.cap_brw_router` records (`account_id`, `bot_id`, `run_id`, `tier`, `backend_kind`, `rule_id`, `host_online`, `outcome` — zero query tokens or secrets).
- SSO login wrapper emitter (`internal/auth/kit/kit.go`, `AUTH-SSOKIT-DEP`): wraps `github.com/ttec-digital-humanify/ssokit` `Start`, `Complete`, `Validate`, and `Link` with spans (`hugo.auth.start`, `hugo.auth.complete`, `hugo.auth.validate`, `hugo.auth.link`), records `hugo.auth.logins` (`Int64Counter`, unit `1`, attributes `outcome`, `idp`, zero entity IDs; resource attributes `service.name`, `service.version`, `deployment.environment` stamped by `internal/telemetry`), and logs structured `auth.auth_ssokit_dep` records (never logging tokens, secrets, or e-mail on auth refusal).
- SSO directory emitter (`internal/auth/directory/directory.go`, `AUTH-DIRECTORY`): logs structured `auth.auth_directory` records (`account_id`, `bot_id`, `run_id`, `outcome`, plus non-PII counts/actions such as `grants_added`, `grants_removed`, `action`; never logging e-mail addresses, tokens, secrets, or raw credentials on lookup or auth refusal; no new catalog metric instruments).
- Short-TTL staged prompt cache (`internal/inference/stage/store.go`, `CAP-MDL-STAGE`, `D-067`): records `hugo.inference.stage.ops` (`Int64Counter`, unit `1`, attribute `op` in `put|consume|evict|expired|miss`, zero entity-ID metric attributes) via `internal/telemetry` and logs structured `infer.cap_mdl_stage` records (`op`, `outcome` only — never prompt payloads, ciphertext, Redis credentials, or KMS keys).
- Cloud accounts API emitter (`internal/cloud/api/accounts/{handlers,appliers}.go`, `API-ACCOUNTS`): emits OTel spans (`accounts.get_account`, `accounts.update_account`, `accounts.list_members`, `accounts.invite_member`, `accounts.update_member_role`, `accounts.remove_member`, `accounts.apply_command`) and structured `api.api_accounts` JSON logs (`account_id`, `bot_id`, `run_id`, `op`, `outcome` — never tokens, secrets, passwords, or email addresses; no new catalog metrics).
- Grant-to-Casbin sync emitter (`internal/authz/grants/{sync,backfill}.go`, `AUTH-GRANT-SYNC`): logs structured `auth.auth_grant_sync` records (`account_id`, `bot_id`, `run_id`, `outcome`, plus non-PII row counts such as `grants_added`, `grants_deleted`, `rules_inserted`, `rules_deleted`, `inserted`, `deleted`, `unchanged`; never logging e-mail addresses, tokens, secrets, or raw credentials; no new catalog metric instruments).
