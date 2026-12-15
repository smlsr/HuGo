// Package telemetry provides OpenTelemetry-only tracing, metrics, and
// structured logging over OTLP gRPC for HUGO Go services, per
// docs/spec/OBSERVABILITY.md and docs/spec/VERSIONING.md.
package telemetry

import (
	"context"
	"fmt"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// InstrumentationName is the OpenTelemetry instrumentation scope name used by
// HUGO's shared telemetry package.
const InstrumentationName = "github.com/hugo-ai/hugo/internal/telemetry"

// InstrumentKind identifies the OpenTelemetry metric instrument kind in
// docs/spec/OBSERVABILITY.md.
type InstrumentKind string

const (
	// KindCounter identifies a monotonic counter instrument.
	KindCounter InstrumentKind = "counter"
	// KindUpDownCounter identifies a non-monotonic up-down counter instrument.
	KindUpDownCounter InstrumentKind = "updowncounter"
	// KindHistogram identifies a distribution histogram instrument.
	KindHistogram InstrumentKind = "histogram"
	// KindGauge identifies a gauge instrument.
	KindGauge InstrumentKind = "gauge"
)

// Metric names frozen in docs/spec/OBSERVABILITY.md.
const (
	MetricHTTPServerDuration        = "hugo.http.server.duration"
	MetricFleetVersionMatch         = "hugo.fleet.version_match"
	MetricAuthzDecisions            = "hugo.authz.decisions"
	MetricAuthLogins                = "hugo.auth.logins"
	MetricRuns                      = "hugo.runs"
	MetricRunDuration               = "hugo.run.duration"
	MetricToolCalls                 = "hugo.tool.calls"
	MetricPolicyDecisions           = "hugo.policy.decisions"
	MetricApprovals                 = "hugo.approvals"
	MetricApprovalWait              = "hugo.approval.wait"
	MetricTunnelSessions            = "hugo.tunnel.sessions"
	MetricTunnelReconnects          = "hugo.tunnel.reconnects"
	MetricTunnelForwardLatency      = "hugo.tunnel.forward.latency"
	MetricSyncEvents                = "hugo.sync.events"
	MetricSyncLagSeconds            = "hugo.sync.lag_seconds"
	MetricEventsConnections         = "hugo.events.connections"
	MetricComputerState             = "hugo.computer.state"
	MetricComputerWakeDuration      = "hugo.computer.wake.duration"
	MetricBrowserFrames             = "hugo.browser.frames"
	MetricBrowserRouteDecisions     = "hugo.browser.route_decisions"
	MetricMCPServerHealth           = "hugo.mcp.server.health"
	MetricRoutineFires              = "hugo.routine.fires"
	MetricRoutineFireLateness       = "hugo.routine.fire.lateness"
	MetricLeaseTakeovers            = "hugo.lease.takeovers"
	MetricInferenceTokens           = "hugo.inference.tokens"
	MetricInferenceCostMicros       = "hugo.inference.cost_micros"
	MetricUsageEvents               = "hugo.usage.events"
	MetricUsageBilledCostMicros     = "hugo.usage.billed_cost_micros"
	MetricUsageEstimatedCostMicros  = "hugo.usage.estimated_cost_micros"
	MetricUsageTokens               = "hugo.usage.tokens"
	MetricUsageLatency              = "hugo.usage.latency"
	MetricUsageRuntimeSeconds       = "hugo.usage.runtime_seconds"
	MetricUsageStorageBytes         = "hugo.usage.storage_bytes"
	MetricBillingBudgetEvents       = "hugo.billing.budget.events"
	MetricBillingReconDriftBPS      = "hugo.billing.recon.drift_bps"
	MetricInferenceStageOps         = "hugo.inference.stage.ops"
	MetricInferenceSelections       = "hugo.inference.selections"
	MetricInferenceSelectorDuration = "hugo.inference.selector.duration"
	MetricPipelineStageDuration     = "hugo.pipeline.stage.duration"
	MetricPipelineSideCalls         = "hugo.pipeline.side_calls"
	MetricPromptPackBytes           = "hugo.prompt.pack.bytes"
	MetricPromptOverridesActive     = "hugo.prompt.overrides.active"
	MetricRunSentinels              = "hugo.run.sentinels"
	MetricAttachmentsBytes          = "hugo.attachments.bytes"
	MetricTransferEvents            = "hugo.transfer.events"
	MetricTransferDuration          = "hugo.transfer.duration"
	MetricKVOps                     = "hugo.kv.ops"
	MetricCalendarWakes             = "hugo.calendar.wakes"
	MetricPeerDeliveries            = "hugo.peer.deliveries"
	MetricPeerRequestsDecided       = "hugo.peer.requests.decided"
	MetricPeerGuardTripped          = "hugo.peer.guard.tripped"
	MetricBoardPosts                = "hugo.board.posts"
	MetricHTTPServerRequests        = "hugo.http.server.requests"
	MetricHTTPServerInFlight        = "hugo.http.server.in_flight"
	MetricHTTPServerSLABreaches     = "hugo.http.server.sla.breaches"
	MetricModelSelections           = "hugo.model.selections"
	MetricModelRoutingDuration      = "hugo.model.routing.duration"
	MetricModelFallbacks            = "hugo.model.fallbacks"
	MetricLLMTokens                 = "hugo.llm.tokens"
	MetricLLMInferenceDuration      = "hugo.llm.inference.duration"
	MetricLLMTTFT                   = "hugo.llm.ttft"
	MetricRuntimeRunDuration        = "hugo.runtime.run.duration"
	MetricRuntimeComputeSeconds     = "hugo.runtime.compute.seconds"
	MetricToolDuration              = "hugo.tool.duration"
	MetricSessionsActive            = "hugo.sessions.active"
	MetricSessionsDuration          = "hugo.sessions.duration"
	MetricQuotaChecks               = "hugo.quota.checks"
	MetricAuthDecisions             = "hugo.auth.decisions"
	MetricWorkerJobs                = "hugo.worker.jobs"
	MetricWorkerJobDuration         = "hugo.worker.job.duration"
	MetricRuntimeErrors             = "hugo.runtime.errors"
	MetricPipelineStageHits         = "hugo.pipeline.stage.hits"
	MetricPipelineSteps             = "hugo.pipeline.steps"
	MetricPipelinePercentComplete   = "hugo.pipeline.percent_complete"
	MetricPipelineConfidencePct     = "hugo.pipeline.confidence_pct"
)

// Explicit histogram bucket boundaries aligned to HUGO SLA SLOs and latency profiles.
var (
	HTTPServerSLABucketsMs    = []float64{50, 100, 250, 500, 1000, 2500, 5000, 10000}
	ModelRoutingBucketsMs     = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500}
	LLMInferenceBucketsMs     = []float64{100, 250, 500, 1000, 2500, 5000, 10000, 30000, 60000, 120000}
	LLMTTFTBucketsMs          = []float64{50, 100, 250, 500, 1000, 2000, 3500, 5000, 10000, 30000}
	RuntimeRunDurationBuckets = []float64{0.5, 1, 2.5, 5, 10, 30, 60, 120, 300, 600, 1800}
	PipelineStageBucketsMs    = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 15000, 60000}
	PipelineStepsBuckets      = []float64{1, 2, 3, 4, 6, 8, 12, 20, 50}
	PipelinePercentBuckets    = []float64{0, 10, 25, 50, 75, 85, 90, 95, 100}
	ToolDurationBucketsMs     = []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 15000, 60000}
	SessionDurationBucketsS   = []float64{5, 30, 60, 300, 900, 1800, 3600, 14400, 43200, 86400}
	WorkerJobDurationBuckets  = []float64{10, 50, 100, 250, 500, 1000, 2500, 5000, 15000, 60000}
)

// InstrumentSpec describes a single cataloged metric instrument from
// docs/spec/OBSERVABILITY.md.
type InstrumentSpec struct {
	Name        string
	Kind        InstrumentKind
	Unit        string
	Description string
	Attributes  []string
	Buckets     []float64
}

var instrumentCatalog = []InstrumentSpec{
	{
		Name:        MetricHTTPServerDuration,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "HTTP server request duration in milliseconds.",
		Attributes:  []string{"api_category", "route_pattern", "route", "method", "status_class", "http.request.method", "http.response.status_code"},
		Buckets:     HTTPServerSLABucketsMs,
	},
	{
		Name:        MetricFleetVersionMatch,
		Kind:        KindGauge,
		Unit:        "1",
		Description: "Whether a probed fleet service matches the reference version (1=match, 0=drift).",
		Attributes:  []string{"service", "upgrade_window"},
	},
	{
		Name:        MetricAuthzDecisions,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Authorization decisions evaluated by Casbin.",
		Attributes:  []string{"outcome", "obj", "act"},
	},
	{
		Name:        MetricAuthLogins,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Authentication login attempts by outcome and identity provider.",
		Attributes:  []string{"outcome", "idp"},
	},
	{
		Name:        MetricRuns,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Bot runs completed or terminated by status and origin.",
		Attributes:  []string{"status", "origin"},
	},
	{
		Name:        MetricRunDuration,
		Kind:        KindHistogram,
		Unit:        "s",
		Description: "Bot run duration in seconds.",
		Attributes:  []string{"origin"},
	},
	{
		Name:        MetricToolCalls,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Tool invocations by tool class and outcome.",
		Attributes:  []string{"tool_class", "outcome"},
	},
	{
		Name:        MetricPolicyDecisions,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Policy gate decisions by outcome, kind, and step.",
		Attributes:  []string{"outcome", "kind", "step"},
	},
	{
		Name:        MetricApprovals,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Approval prompts answered by kind and answer.",
		Attributes:  []string{"kind", "answer"},
	},
	{
		Name:        MetricApprovalWait,
		Kind:        KindHistogram,
		Unit:        "s",
		Description: "Time spent waiting for human approval in seconds.",
		Attributes:  []string{"kind"},
	},
	{
		Name:        MetricTunnelSessions,
		Kind:        KindGauge,
		Unit:        "1",
		Description: "Active tunnel sessions per hub replica.",
		Attributes:  []string{"replica"},
	},
	{
		Name:        MetricTunnelReconnects,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Tunnel client reconnect events by reason.",
		Attributes:  []string{"reason"},
	},
	{
		Name:        MetricTunnelForwardLatency,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "Latency forwarding operations across the tunnel in milliseconds.",
		Attributes:  []string{"op_class"},
	},
	{
		Name:        MetricSyncEvents,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Synchronization events processed by type class.",
		Attributes:  []string{"type_class"},
	},
	{
		Name:        MetricSyncLagSeconds,
		Kind:        KindGauge,
		Unit:        "s",
		Description: "Replication and event-log synchronization lag in seconds.",
	},
	{
		Name:        MetricEventsConnections,
		Kind:        KindGauge,
		Unit:        "1",
		Description: "Active server-sent event stream connections per replica.",
		Attributes:  []string{"replica"},
	},
	{
		Name:        MetricComputerState,
		Kind:        KindGauge,
		Unit:        "1",
		Description: "Count of companion computers by provider and state.",
		Attributes:  []string{"provider", "state"},
	},
	{
		Name:        MetricComputerWakeDuration,
		Kind:        KindHistogram,
		Unit:        "s",
		Description: "Time to wake a companion computer in seconds.",
		Attributes:  []string{"provider"},
	},
	{
		Name:        MetricBrowserFrames,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Browser viewport frames streamed.",
	},
	{
		Name:        MetricBrowserRouteDecisions,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Browser routing decisions evaluated by BrowserRouter by tier, backend kind, and outcome.",
		Attributes:  []string{"tier", "backend_kind", "outcome"},
	},
	{
		Name:        MetricMCPServerHealth,
		Kind:        KindGauge,
		Unit:        "1",
		Description: "MCP server health count by placement and state.",
		Attributes:  []string{"placement", "state"},
	},
	{
		Name:        MetricRoutineFires,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Scheduled routine fires by result and trigger kind.",
		Attributes:  []string{"result", "trigger_kind"},
	},
	{
		Name:        MetricRoutineFireLateness,
		Kind:        KindHistogram,
		Unit:        "s",
		Description: "Delay between scheduled routine fire time and actual execution in seconds.",
		Attributes:  []string{"trigger_kind"},
	},
	{
		Name:        MetricLeaseTakeovers,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Bot writer lease takeovers by reason.",
		Attributes:  []string{"reason"},
	},
	{
		Name:        MetricInferenceTokens,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Metered inference tokens by model and direction (in/out).",
		Attributes:  []string{"model", "direction"},
	},
	{
		Name:        MetricInferenceCostMicros,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Metered inference cost in micro-dollars by model.",
		Attributes:  []string{"model"},
	},
	{
		Name:        MetricUsageEvents,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Metered usage events by kind, call kind, hosting mode, credential source, provider, and outcome.",
		Attributes:  []string{"kind", "call_kind", "hosted_by", "credential_source", "provider", "outcome"},
	},
	{
		Name:        MetricUsageBilledCostMicros,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "HuGo Cloud billed usage cost in micro-dollars by kind, call kind, provider, and hosting mode.",
		Attributes:  []string{"kind", "call_kind", "provider", "hosted_by"},
	},
	{
		Name:        MetricUsageEstimatedCostMicros,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Estimated provider reference cost for BYOK usage in micro-dollars by kind, call kind, provider, and hosting mode.",
		Attributes:  []string{"kind", "call_kind", "provider", "hosted_by"},
	},
	{
		Name:        MetricUsageTokens,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Metered usage tokens by model, provider, call kind, hosting mode, credential source, and token bucket.",
		Attributes:  []string{"model", "provider", "call_kind", "hosted_by", "credential_source", "token_kind"},
	},
	{
		Name:        MetricUsageLatency,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "Usage call latency in milliseconds by kind, call kind, provider, hosting mode, credential source, and outcome.",
		Attributes:  []string{"kind", "call_kind", "provider", "hosted_by", "credential_source", "outcome"},
	},
	{
		Name:        MetricUsageRuntimeSeconds,
		Kind:        KindCounter,
		Unit:        "s",
		Description: "Metered runtime duration in seconds for compute, browser, and routine resources.",
		Attributes:  []string{"kind", "provider", "hosted_by"},
	},
	{
		Name:        MetricUsageStorageBytes,
		Kind:        KindCounter,
		Unit:        "By",
		Description: "Metered storage upload and egress bytes by operation, provider, and hosting mode.",
		Attributes:  []string{"op", "provider", "hosted_by"},
	},
	{
		Name:        MetricBillingBudgetEvents,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Monthly spend budget threshold and hard-stop exceeded events.",
		Attributes:  []string{"event", "hard_stop"},
	},
	{
		Name:        MetricBillingReconDriftBPS,
		Kind:        KindGauge,
		Unit:        "1",
		Description: "Nightly billing reconciliation drift in basis points by resource kind.",
		Attributes:  []string{"kind"},
	},
	{
		Name:        MetricInferenceStageOps,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Short-TTL staged prompt cache operations by op (put, consume, evict, expired, miss).",
		Attributes:  []string{"op"},
	},
	{
		Name:        MetricInferenceSelections,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Model selector decisions by mode, provider_scope, decision_source, and outcome.",
		Attributes:  []string{"mode", "provider_scope", "decision_source", "outcome"},
	},
	{
		Name:        MetricInferenceSelectorDuration,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "Model selector end-to-end decision latency in milliseconds by mode and decision_source.",
		Attributes:  []string{"mode", "decision_source"},
	},
	{
		Name:        MetricPipelineStageDuration,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "Agent prompt pipeline stage duration in milliseconds by stage and outcome.",
		Attributes:  []string{"stage", "outcome"},
		Buckets:     PipelineStageBucketsMs,
	},
	{
		Name:        MetricPipelineSideCalls,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Agent prompt pipeline side-model calls by caller and outcome.",
		Attributes:  []string{"caller", "outcome"},
	},
	{
		Name:        MetricPromptPackBytes,
		Kind:        KindHistogram,
		Unit:        "By",
		Description: "Assembled prompt pack payload size in bytes by placement.",
		Attributes:  []string{"placement"},
	},
	{
		Name:        MetricPromptOverridesActive,
		Kind:        KindGauge,
		Unit:        "1",
		Description: "Count of active prompt slot overrides by scope kind.",
		Attributes:  []string{"scope_kind"},
	},
	{
		Name:        MetricRunSentinels,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Unattended run reply sentinels settled by sentinel kind and origin.",
		Attributes:  []string{"sentinel", "origin"},
	},
	{
		Name:        MetricAttachmentsBytes,
		Kind:        KindCounter,
		Unit:        "By",
		Description: "Task attachment and artifact bytes recorded by direction and source.",
		Attributes:  []string{"direction", "source"},
	},
	{
		Name:        MetricTransferEvents,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Bidirectional host/companion task transfer state transitions by mode and status.",
		Attributes:  []string{"mode", "status"},
	},
	{
		Name:        MetricTransferDuration,
		Kind:        KindHistogram,
		Unit:        "s",
		Description: "End-to-end bidirectional task transfer duration in seconds by mode.",
		Attributes:  []string{"mode"},
	},
	{
		Name:        MetricKVOps,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Typed KV store operations by op (get, set, delete, list, expire) and outcome (ok, conflict, too_large, denied).",
		Attributes:  []string{"op", "outcome"},
	},
	{
		Name:        MetricCalendarWakes,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Calendar reminder and wake dispatches by kind and lateness.",
		Attributes:  []string{"kind", "late"},
	},
	{
		Name:        MetricPeerDeliveries,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Peer delivery gate outcomes by channel and outcome.",
		Attributes:  []string{"channel", "outcome"},
	},
	{
		Name:        MetricPeerRequestsDecided,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Peer inbound approval requests decided or expired by decision.",
		Attributes:  []string{"decision"},
	},
	{
		Name:        MetricPeerGuardTripped,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Peer loop and volume guard refusals by guard name.",
		Attributes:  []string{"guard"},
	},
	{
		Name:        MetricBoardPosts,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Message board post deliveries by board tier, topic kind, and delivery outcome.",
		Attributes:  []string{"tier", "kind", "delivery"},
	},
	{
		Name:        MetricHTTPServerRequests,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "HTTP server requests by API category, method, route pattern, status code, and status class.",
		Attributes:  []string{"api_category", "http_method", "route_pattern", "status_code", "status_class"},
	},
	{
		Name:        MetricHTTPServerInFlight,
		Kind:        KindUpDownCounter,
		Unit:        "1",
		Description: "In-flight HTTP server requests by API category and HTTP method.",
		Attributes:  []string{"api_category", "http_method"},
	},
	{
		Name:        MetricHTTPServerSLABreaches,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "HTTP server SLA latency and availability breaches by API category, route pattern, and SLA bucket.",
		Attributes:  []string{"api_category", "http_method", "route_pattern", "sla_bucket", "status_class"},
	},
	{
		Name:        MetricModelSelections,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Model selection decisions by selection mode, inference tier, provider, model, and outcome.",
		Attributes:  []string{"selection_mode", "inference_tier", "provider", "model", "outcome"},
	},
	{
		Name:        MetricModelRoutingDuration,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "Model selection and routing decision latency in milliseconds.",
		Attributes:  []string{"selection_mode", "inference_tier", "outcome"},
		Buckets:     ModelRoutingBucketsMs,
	},
	{
		Name:        MetricModelFallbacks,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Model routing fallbacks, retries, and upstream rejections by provider, model, tier, and reason.",
		Attributes:  []string{"provider", "model", "inference_tier", "reason"},
	},
	{
		Name:        MetricLLMTokens,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "LLM tokens consumed by token kind (input, output, cached, reasoning), provider, model, and inference tier.",
		Attributes:  []string{"token_kind", "provider", "model", "inference_tier"},
	},
	{
		Name:        MetricLLMInferenceDuration,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "End-to-end LLM inference latency in milliseconds by provider, model, tier, streaming flag, and outcome.",
		Attributes:  []string{"provider", "model", "inference_tier", "streaming", "outcome"},
		Buckets:     LLMInferenceBucketsMs,
	},
	{
		Name:        MetricLLMTTFT,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "LLM time-to-first-token latency in milliseconds by provider, model, tier, and streaming flag.",
		Attributes:  []string{"provider", "model", "inference_tier", "streaming"},
		Buckets:     LLMTTFTBucketsMs,
	},
	{
		Name:        MetricRuntimeRunDuration,
		Kind:        KindHistogram,
		Unit:        "s",
		Description: "Bot run execution duration in seconds by runtime target, trigger kind, and outcome.",
		Attributes:  []string{"runtime_target", "trigger_kind", "outcome"},
		Buckets:     RuntimeRunDurationBuckets,
	},
	{
		Name:        MetricRuntimeComputeSeconds,
		Kind:        KindCounter,
		Unit:        "s",
		Description: "Total active bot compute usage time in seconds by runtime target, trigger kind, and outcome.",
		Attributes:  []string{"runtime_target", "trigger_kind", "outcome"},
	},
	{
		Name:        MetricToolDuration,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "Tool and MCP invocation duration in milliseconds by tool kind and outcome.",
		Attributes:  []string{"tool_kind", "outcome"},
		Buckets:     ToolDurationBucketsMs,
	},
	{
		Name:        MetricSessionsActive,
		Kind:        KindUpDownCounter,
		Unit:        "1",
		Description: "Active connected runtime and event sessions by endpoint kind.",
		Attributes:  []string{"endpoint_kind"},
	},
	{
		Name:        MetricSessionsDuration,
		Kind:        KindHistogram,
		Unit:        "s",
		Description: "Connected runtime and event session lifetime in seconds by endpoint kind and outcome.",
		Attributes:  []string{"endpoint_kind", "outcome"},
		Buckets:     SessionDurationBucketsS,
	},
	{
		Name:        MetricQuotaChecks,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Plan quota, spend budget, and rate limit checks by limit kind and action.",
		Attributes:  []string{"limit_kind", "action"},
	},
	{
		Name:        MetricAuthDecisions,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Authentication and Casbin authorization decisions by flow and outcome.",
		Attributes:  []string{"flow", "outcome"},
	},
	{
		Name:        MetricWorkerJobs,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Background worker and scheduler job executions by worker kind and outcome.",
		Attributes:  []string{"worker_kind", "outcome"},
	},
	{
		Name:        MetricWorkerJobDuration,
		Kind:        KindHistogram,
		Unit:        "ms",
		Description: "Background worker and scheduler job execution duration in milliseconds.",
		Attributes:  []string{"worker_kind", "outcome"},
		Buckets:     WorkerJobDurationBuckets,
	},
	{
		Name:        MetricRuntimeErrors,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Operational runtime errors across database, cache, hub, upstream, scheduler, auth, and proxy components.",
		Attributes:  []string{"component", "error_kind"},
	},
	{
		Name:        MetricPipelineStageHits,
		Kind:        KindCounter,
		Unit:        "1",
		Description: "Agent execution pipeline stage hits by stage, outcome, and follow-up flag.",
		Attributes:  []string{"stage", "outcome", "is_followup"},
	},
	{
		Name:        MetricPipelineSteps,
		Kind:        KindHistogram,
		Unit:        "1",
		Description: "Iterative pipeline steps executed per concluded agent task by mode and conclusion reason.",
		Attributes:  []string{"mode", "concluded_by"},
		Buckets:     PipelineStepsBuckets,
	},
	{
		Name:        MetricPipelinePercentComplete,
		Kind:        KindHistogram,
		Unit:        "1",
		Description: "Agent task self-assessed percent complete (0-100) by evaluation phase (step or final).",
		Attributes:  []string{"phase"},
		Buckets:     PipelinePercentBuckets,
	},
	{
		Name:        MetricPipelineConfidencePct,
		Kind:        KindHistogram,
		Unit:        "1",
		Description: "Agent task self-assessed confidence percentage (0-100) by evaluation phase (step or final).",
		Attributes:  []string{"phase"},
		Buckets:     PipelinePercentBuckets,
	},
}

// Catalog returns a defensive copy of all metric instrument specifications
// defined in docs/spec/OBSERVABILITY.md.
func Catalog() []InstrumentSpec {
	out := make([]InstrumentSpec, len(instrumentCatalog))
	for i, spec := range instrumentCatalog {
		cp := spec
		if len(spec.Attributes) > 0 {
			cp.Attributes = append([]string(nil), spec.Attributes...)
		}
		if len(spec.Buckets) > 0 {
			cp.Buckets = append([]float64(nil), spec.Buckets...)
		}
		out[i] = cp
	}
	return out
}

// LookupInstrument returns the catalog specification for name if defined.
func LookupInstrument(name string) (InstrumentSpec, bool) {
	for _, spec := range instrumentCatalog {
		if spec.Name == name {
			cp := spec
			if len(spec.Attributes) > 0 {
				cp.Attributes = append([]string(nil), spec.Attributes...)
			}
			if len(spec.Buckets) > 0 {
				cp.Buckets = append([]float64(nil), spec.Buckets...)
			}
			return cp, true
		}
	}
	return InstrumentSpec{}, false
}

var forbiddenMetricAttrKeys = map[string]struct{}{
	"id":              {},
	"account_id":      {},
	"accountid":       {},
	"user_id":         {},
	"userid":          {},
	"enduser_id":      {},
	"bot_id":          {},
	"botid":           {},
	"run_id":          {},
	"runid":           {},
	"task_id":         {},
	"taskid":          {},
	"conversation_id": {},
	"conversationid":  {},
	"device_id":       {},
	"deviceid":        {},
	"key_id":          {},
	"keyid":           {},
	"session_id":      {},
	"sessionid":       {},
	"request_id":      {},
	"requestid":       {},
	"trace_id":        {},
	"traceid":         {},
	"span_id":         {},
	"spanid":          {},
	"computer_id":     {},
	"computerid":      {},
	"org_id":          {},
	"orgid":           {},
	"tenant_id":       {},
	"tenantid":        {},
	"actor_id":        {},
	"actorid":         {},
	"member_id":       {},
	"memberid":        {},
	"approval_id":     {},
	"approvalid":      {},
	"routine_id":      {},
	"routineid":       {},
	"plugin_id":       {},
	"pluginid":        {},
	"skill_id":        {},
	"skillid":         {},
	"job_id":          {},
	"jobid":           {},
	"fire_id":         {},
	"fireid":          {},
	"message_id":      {},
	"messageid":       {},
	"event_id":        {},
	"eventid":         {},
	"email":           {},
	"e_mail":          {},
	"user_email":      {},
	"useremail":       {},
	"login_email":     {},
	"loginemail":      {},
	"contact_email":   {},
	"raw_path":        {},
	"url_path":        {},
	"request_uri":     {},
	"url_full":        {},
}

// IsForbiddenMetricAttrKey reports whether key violates the cardinality budget
// (no entity or request IDs, emails, or raw URL paths on metric attributes;
// IDs belong in spans and logs).
func IsForbiddenMetricAttrKey(key string) bool {
	normalized := normalizeKey(key)
	if normalized == "" {
		return true
	}
	if _, banned := forbiddenMetricAttrKeys[normalized]; banned {
		return true
	}
	return strings.HasSuffix(normalized, "_id") || strings.HasSuffix(normalized, "_email")
}

// SanitizeMetricAttributes strips any attribute whose key carries an entity or
// correlation ID (e.g. account_id, user_id, bot_id, run_id, conversation_id,
// device_id, or any *_id / *.id key) so high-cardinality IDs never enter metrics.
func SanitizeMetricAttributes(attrs ...attribute.KeyValue) []attribute.KeyValue {
	if len(attrs) == 0 {
		return nil
	}
	out := make([]attribute.KeyValue, 0, len(attrs))
	for _, kv := range attrs {
		if IsForbiddenMetricAttrKey(string(kv.Key)) {
			continue
		}
		out = append(out, kv)
	}
	return out
}

// SafeMetricAttrs returns a metric.MeasurementOption with forbidden ID
// attributes stripped.
func SafeMetricAttrs(attrs ...attribute.KeyValue) metric.MeasurementOption {
	clean := SanitizeMetricAttributes(attrs...)
	if len(clean) == 0 {
		return metric.WithAttributes()
	}
	return metric.WithAttributes(clean...)
}

// Int64Counter wraps an OpenTelemetry Int64Counter and enforces the metric
// cardinality budget by stripping ID attributes on every Add call.
type Int64Counter struct {
	name string
	unit string
	inst metric.Int64Counter
}

// Name returns the catalog metric name.
func (c Int64Counter) Name() string { return c.name }

// Unit returns the catalog metric unit.
func (c Int64Counter) Unit() string { return c.unit }

// Add increments the counter by delta after stripping forbidden ID attributes.
func (c Int64Counter) Add(ctx context.Context, delta int64, attrs ...attribute.KeyValue) {
	if c.inst == nil {
		return
	}
	c.inst.Add(ctx, delta, SafeMetricAttrs(attrs...))
}

// Float64Counter wraps an OpenTelemetry Float64Counter and enforces the metric
// cardinality budget by stripping forbidden attributes on every Add call.
type Float64Counter struct {
	name string
	unit string
	inst metric.Float64Counter
}

// Name returns the catalog metric name.
func (c Float64Counter) Name() string { return c.name }

// Unit returns the catalog metric unit.
func (c Float64Counter) Unit() string { return c.unit }

// Add increments the counter by delta after stripping forbidden attributes.
func (c Float64Counter) Add(ctx context.Context, delta float64, attrs ...attribute.KeyValue) {
	if c.inst == nil {
		return
	}
	c.inst.Add(ctx, delta, SafeMetricAttrs(attrs...))
}

// Int64UpDownCounter wraps an OpenTelemetry Int64UpDownCounter and enforces the
// metric cardinality budget by stripping forbidden attributes on every Add call.
type Int64UpDownCounter struct {
	name string
	unit string
	inst metric.Int64UpDownCounter
}

// Name returns the catalog metric name.
func (c Int64UpDownCounter) Name() string { return c.name }

// Unit returns the catalog metric unit.
func (c Int64UpDownCounter) Unit() string { return c.unit }

// Add adjusts the up-down counter by delta after stripping forbidden attributes.
func (c Int64UpDownCounter) Add(ctx context.Context, delta int64, attrs ...attribute.KeyValue) {
	if c.inst == nil {
		return
	}
	c.inst.Add(ctx, delta, SafeMetricAttrs(attrs...))
}

// Float64Histogram wraps an OpenTelemetry Float64Histogram and enforces the
// metric cardinality budget by stripping ID attributes on every Record call.
type Float64Histogram struct {
	name string
	unit string
	inst metric.Float64Histogram
}

// Name returns the catalog metric name.
func (h Float64Histogram) Name() string { return h.name }

// Unit returns the catalog metric unit.
func (h Float64Histogram) Unit() string { return h.unit }

// Record observes value after stripping forbidden ID attributes.
func (h Float64Histogram) Record(ctx context.Context, value float64, attrs ...attribute.KeyValue) {
	if h.inst == nil {
		return
	}
	h.inst.Record(ctx, value, SafeMetricAttrs(attrs...))
}

// Int64Gauge wraps an OpenTelemetry Int64Gauge and enforces the metric
// cardinality budget by stripping ID attributes on every Record call.
type Int64Gauge struct {
	name string
	unit string
	inst metric.Int64Gauge
}

// Name returns the catalog metric name.
func (g Int64Gauge) Name() string { return g.name }

// Unit returns the catalog metric unit.
func (g Int64Gauge) Unit() string { return g.unit }

// Record sets the gauge to value after stripping forbidden ID attributes.
func (g Int64Gauge) Record(ctx context.Context, value int64, attrs ...attribute.KeyValue) {
	if g.inst == nil {
		return
	}
	g.inst.Record(ctx, value, SafeMetricAttrs(attrs...))
}

// Float64Gauge wraps an OpenTelemetry Float64Gauge and enforces the metric
// cardinality budget by stripping ID attributes on every Record call.
type Float64Gauge struct {
	name string
	unit string
	inst metric.Float64Gauge
}

// Name returns the catalog metric name.
func (g Float64Gauge) Name() string { return g.name }

// Unit returns the catalog metric unit.
func (g Float64Gauge) Unit() string { return g.unit }

// Record sets the gauge to value after stripping forbidden ID attributes.
func (g Float64Gauge) Record(ctx context.Context, value float64, attrs ...attribute.KeyValue) {
	if g.inst == nil {
		return
	}
	g.inst.Record(ctx, value, SafeMetricAttrs(attrs...))
}

func newCatalogInt64Counter(meter metric.Meter, name string) (Int64Counter, error) {
	spec, ok := LookupInstrument(name)
	if !ok || spec.Kind != KindCounter {
		return Int64Counter{}, fmt.Errorf("telemetry: unknown counter instrument %q", name)
	}
	inst, err := meter.Int64Counter(spec.Name, metric.WithUnit(spec.Unit), metric.WithDescription(spec.Description))
	if err != nil {
		return Int64Counter{}, fmt.Errorf("telemetry: create counter %q: %w", spec.Name, err)
	}
	return Int64Counter{name: spec.Name, unit: spec.Unit, inst: inst}, nil
}

func newCatalogFloat64Counter(meter metric.Meter, name string) (Float64Counter, error) {
	spec, ok := LookupInstrument(name)
	if !ok || spec.Kind != KindCounter {
		return Float64Counter{}, fmt.Errorf("telemetry: unknown counter instrument %q", name)
	}
	inst, err := meter.Float64Counter(spec.Name, metric.WithUnit(spec.Unit), metric.WithDescription(spec.Description))
	if err != nil {
		return Float64Counter{}, fmt.Errorf("telemetry: create counter %q: %w", spec.Name, err)
	}
	return Float64Counter{name: spec.Name, unit: spec.Unit, inst: inst}, nil
}

func newCatalogInt64UpDownCounter(meter metric.Meter, name string) (Int64UpDownCounter, error) {
	spec, ok := LookupInstrument(name)
	if !ok || spec.Kind != KindUpDownCounter {
		return Int64UpDownCounter{}, fmt.Errorf("telemetry: unknown updowncounter instrument %q", name)
	}
	inst, err := meter.Int64UpDownCounter(spec.Name, metric.WithUnit(spec.Unit), metric.WithDescription(spec.Description))
	if err != nil {
		return Int64UpDownCounter{}, fmt.Errorf("telemetry: create updowncounter %q: %w", spec.Name, err)
	}
	return Int64UpDownCounter{name: spec.Name, unit: spec.Unit, inst: inst}, nil
}

func newCatalogFloat64Histogram(meter metric.Meter, name string) (Float64Histogram, error) {
	spec, ok := LookupInstrument(name)
	if !ok || spec.Kind != KindHistogram {
		return Float64Histogram{}, fmt.Errorf("telemetry: unknown histogram instrument %q", name)
	}
	opts := []metric.Float64HistogramOption{
		metric.WithUnit(spec.Unit),
		metric.WithDescription(spec.Description),
	}
	if len(spec.Buckets) > 0 {
		opts = append(opts, metric.WithExplicitBucketBoundaries(spec.Buckets...))
	}
	inst, err := meter.Float64Histogram(spec.Name, opts...)
	if err != nil {
		return Float64Histogram{}, fmt.Errorf("telemetry: create histogram %q: %w", spec.Name, err)
	}
	return Float64Histogram{name: spec.Name, unit: spec.Unit, inst: inst}, nil
}

func newCatalogInt64Gauge(meter metric.Meter, name string) (Int64Gauge, error) {
	spec, ok := LookupInstrument(name)
	if !ok || spec.Kind != KindGauge {
		return Int64Gauge{}, fmt.Errorf("telemetry: unknown gauge instrument %q", name)
	}
	inst, err := meter.Int64Gauge(spec.Name, metric.WithUnit(spec.Unit), metric.WithDescription(spec.Description))
	if err != nil {
		return Int64Gauge{}, fmt.Errorf("telemetry: create gauge %q: %w", spec.Name, err)
	}
	return Int64Gauge{name: spec.Name, unit: spec.Unit, inst: inst}, nil
}

func newCatalogFloat64Gauge(meter metric.Meter, name string) (Float64Gauge, error) {
	spec, ok := LookupInstrument(name)
	if !ok || spec.Kind != KindGauge {
		return Float64Gauge{}, fmt.Errorf("telemetry: unknown gauge instrument %q", name)
	}
	inst, err := meter.Float64Gauge(spec.Name, metric.WithUnit(spec.Unit), metric.WithDescription(spec.Description))
	if err != nil {
		return Float64Gauge{}, fmt.Errorf("telemetry: create gauge %q: %w", spec.Name, err)
	}
	return Float64Gauge{name: spec.Name, unit: spec.Unit, inst: inst}, nil
}

// Typed constructors for every instrument defined in docs/spec/OBSERVABILITY.md.

func NewHTTPServerDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricHTTPServerDuration)
}

func NewFleetVersionMatch(meter metric.Meter) (Int64Gauge, error) {
	return newCatalogInt64Gauge(meter, MetricFleetVersionMatch)
}

func NewAuthzDecisions(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricAuthzDecisions)
}

func NewAuthLogins(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricAuthLogins)
}

func NewRuns(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricRuns)
}

func NewRunDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricRunDuration)
}

func NewToolCalls(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricToolCalls)
}

func NewPolicyDecisions(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricPolicyDecisions)
}

func NewApprovals(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricApprovals)
}

func NewApprovalWait(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricApprovalWait)
}

func NewTunnelSessions(meter metric.Meter) (Int64Gauge, error) {
	return newCatalogInt64Gauge(meter, MetricTunnelSessions)
}

func NewTunnelReconnects(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricTunnelReconnects)
}

func NewTunnelForwardLatency(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricTunnelForwardLatency)
}

func NewSyncEvents(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricSyncEvents)
}

func NewSyncLagSeconds(meter metric.Meter) (Float64Gauge, error) {
	return newCatalogFloat64Gauge(meter, MetricSyncLagSeconds)
}

func NewEventsConnections(meter metric.Meter) (Int64Gauge, error) {
	return newCatalogInt64Gauge(meter, MetricEventsConnections)
}

func NewComputerState(meter metric.Meter) (Int64Gauge, error) {
	return newCatalogInt64Gauge(meter, MetricComputerState)
}

func NewComputerWakeDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricComputerWakeDuration)
}

func NewBrowserFrames(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricBrowserFrames)
}

func NewBrowserRouteDecisions(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricBrowserRouteDecisions)
}

func NewMCPServerHealth(meter metric.Meter) (Int64Gauge, error) {
	return newCatalogInt64Gauge(meter, MetricMCPServerHealth)
}

func NewRoutineFires(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricRoutineFires)
}

func NewRoutineFireLateness(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricRoutineFireLateness)
}

func NewLeaseTakeovers(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricLeaseTakeovers)
}

func NewInferenceTokens(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricInferenceTokens)
}

func NewInferenceCostMicros(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricInferenceCostMicros)
}

func NewUsageEvents(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricUsageEvents)
}

func NewUsageBilledCostMicros(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricUsageBilledCostMicros)
}

func NewUsageEstimatedCostMicros(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricUsageEstimatedCostMicros)
}

func NewUsageTokens(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricUsageTokens)
}

func NewUsageLatency(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricUsageLatency)
}

func NewUsageRuntimeSeconds(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricUsageRuntimeSeconds)
}

func NewUsageStorageBytes(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricUsageStorageBytes)
}

func NewBillingBudgetEvents(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricBillingBudgetEvents)
}

func NewBillingReconDriftBPS(meter metric.Meter) (Int64Gauge, error) {
	return newCatalogInt64Gauge(meter, MetricBillingReconDriftBPS)
}

func NewInferenceStageOps(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricInferenceStageOps)
}

func NewInferenceSelections(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricInferenceSelections)
}

func NewInferenceSelectorDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricInferenceSelectorDuration)
}

func NewPipelineStageDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricPipelineStageDuration)
}

func NewPipelineSideCalls(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricPipelineSideCalls)
}

func NewPromptPackBytes(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricPromptPackBytes)
}

func NewPromptOverridesActive(meter metric.Meter) (Int64Gauge, error) {
	return newCatalogInt64Gauge(meter, MetricPromptOverridesActive)
}

func NewRunSentinels(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricRunSentinels)
}

func NewAttachmentsBytes(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricAttachmentsBytes)
}

func NewTransferEvents(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricTransferEvents)
}

func NewTransferDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricTransferDuration)
}

func NewKVOps(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricKVOps)
}

func NewCalendarWakes(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricCalendarWakes)
}

func NewPeerDeliveries(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricPeerDeliveries)
}

func NewPeerRequestsDecided(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricPeerRequestsDecided)
}

func NewPeerGuardTripped(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricPeerGuardTripped)
}

func NewBoardPosts(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricBoardPosts)
}

func NewHTTPServerRequests(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricHTTPServerRequests)
}

func NewHTTPServerInFlight(meter metric.Meter) (Int64UpDownCounter, error) {
	return newCatalogInt64UpDownCounter(meter, MetricHTTPServerInFlight)
}

func NewHTTPServerSLABreaches(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricHTTPServerSLABreaches)
}

func NewModelSelections(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricModelSelections)
}

func NewModelRoutingDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricModelRoutingDuration)
}

func NewModelFallbacks(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricModelFallbacks)
}

func NewLLMTokens(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricLLMTokens)
}

func NewLLMInferenceDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricLLMInferenceDuration)
}

func NewLLMTTFT(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricLLMTTFT)
}

func NewRuntimeRunDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricRuntimeRunDuration)
}

func NewRuntimeComputeSeconds(meter metric.Meter) (Float64Counter, error) {
	return newCatalogFloat64Counter(meter, MetricRuntimeComputeSeconds)
}

func NewToolDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricToolDuration)
}

func NewSessionsActive(meter metric.Meter) (Int64UpDownCounter, error) {
	return newCatalogInt64UpDownCounter(meter, MetricSessionsActive)
}

func NewSessionsDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricSessionsDuration)
}

func NewQuotaChecks(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricQuotaChecks)
}

func NewAuthDecisions(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricAuthDecisions)
}

func NewWorkerJobs(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricWorkerJobs)
}

func NewWorkerJobDuration(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricWorkerJobDuration)
}

func NewRuntimeErrors(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricRuntimeErrors)
}

func NewPipelineStageHits(meter metric.Meter) (Int64Counter, error) {
	return newCatalogInt64Counter(meter, MetricPipelineStageHits)
}

func NewPipelineSteps(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricPipelineSteps)
}

func NewPipelinePercentComplete(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricPipelinePercentComplete)
}

func NewPipelineConfidencePct(meter metric.Meter) (Float64Histogram, error) {
	return newCatalogFloat64Histogram(meter, MetricPipelineConfidencePct)
}

// Instruments bundles all 75 typed instruments defined in
// docs/spec/OBSERVABILITY.md so callers cannot mistype instrument names or units.
type Instruments struct {
	HTTPServerDuration        Float64Histogram
	FleetVersionMatch         Int64Gauge
	AuthzDecisions            Int64Counter
	AuthLogins                Int64Counter
	Runs                      Int64Counter
	RunDuration               Float64Histogram
	ToolCalls                 Int64Counter
	PolicyDecisions           Int64Counter
	Approvals                 Int64Counter
	ApprovalWait              Float64Histogram
	TunnelSessions            Int64Gauge
	TunnelReconnects          Int64Counter
	TunnelForwardLatency      Float64Histogram
	SyncEvents                Int64Counter
	SyncLagSeconds            Float64Gauge
	EventsConnections         Int64Gauge
	ComputerState             Int64Gauge
	ComputerWakeDuration      Float64Histogram
	BrowserFrames             Int64Counter
	BrowserRouteDecisions     Int64Counter
	MCPServerHealth           Int64Gauge
	RoutineFires              Int64Counter
	RoutineFireLateness       Float64Histogram
	LeaseTakeovers            Int64Counter
	InferenceTokens           Int64Counter
	InferenceCostMicros       Int64Counter
	UsageEvents               Int64Counter
	UsageBilledCostMicros     Int64Counter
	UsageEstimatedCostMicros  Int64Counter
	UsageTokens               Int64Counter
	UsageLatency              Float64Histogram
	UsageRuntimeSeconds       Int64Counter
	UsageStorageBytes         Int64Counter
	BillingBudgetEvents       Int64Counter
	BillingReconDriftBPS      Int64Gauge
	InferenceStageOps         Int64Counter
	InferenceSelections       Int64Counter
	InferenceSelectorDuration Float64Histogram
	PipelineStageDuration     Float64Histogram
	PipelineSideCalls         Int64Counter
	PromptPackBytes           Float64Histogram
	PromptOverridesActive     Int64Gauge
	RunSentinels              Int64Counter
	AttachmentsBytes          Int64Counter
	TransferEvents            Int64Counter
	TransferDuration          Float64Histogram
	KVOps                     Int64Counter
	CalendarWakes             Int64Counter
	PeerDeliveries            Int64Counter
	PeerRequestsDecided       Int64Counter
	PeerGuardTripped          Int64Counter
	BoardPosts                Int64Counter
	HTTPServerRequests        Int64Counter
	HTTPServerInFlight        Int64UpDownCounter
	HTTPServerSLABreaches     Int64Counter
	ModelSelections           Int64Counter
	ModelRoutingDuration      Float64Histogram
	ModelFallbacks            Int64Counter
	LLMTokens                 Int64Counter
	LLMInferenceDuration      Float64Histogram
	LLMTTFT                   Float64Histogram
	RuntimeRunDuration        Float64Histogram
	RuntimeComputeSeconds     Float64Counter
	ToolDuration              Float64Histogram
	SessionsActive            Int64UpDownCounter
	SessionsDuration          Float64Histogram
	QuotaChecks               Int64Counter
	AuthDecisions             Int64Counter
	WorkerJobs                Int64Counter
	WorkerJobDuration         Float64Histogram
	RuntimeErrors             Int64Counter
	PipelineStageHits         Int64Counter
	PipelineSteps             Float64Histogram
	PipelinePercentComplete   Float64Histogram
	PipelineConfidencePct     Float64Histogram
}

// NewInstruments constructs all catalog instruments on meter.
func NewInstruments(meter metric.Meter) (*Instruments, error) {
	if meter == nil {
		return nil, fmt.Errorf("telemetry: meter must not be nil")
	}
	var (
		inst Instruments
		err  error
	)
	if inst.HTTPServerDuration, err = NewHTTPServerDuration(meter); err != nil {
		return nil, err
	}
	if inst.FleetVersionMatch, err = NewFleetVersionMatch(meter); err != nil {
		return nil, err
	}
	if inst.AuthzDecisions, err = NewAuthzDecisions(meter); err != nil {
		return nil, err
	}
	if inst.AuthLogins, err = NewAuthLogins(meter); err != nil {
		return nil, err
	}
	if inst.Runs, err = NewRuns(meter); err != nil {
		return nil, err
	}
	if inst.RunDuration, err = NewRunDuration(meter); err != nil {
		return nil, err
	}
	if inst.ToolCalls, err = NewToolCalls(meter); err != nil {
		return nil, err
	}
	if inst.PolicyDecisions, err = NewPolicyDecisions(meter); err != nil {
		return nil, err
	}
	if inst.Approvals, err = NewApprovals(meter); err != nil {
		return nil, err
	}
	if inst.ApprovalWait, err = NewApprovalWait(meter); err != nil {
		return nil, err
	}
	if inst.TunnelSessions, err = NewTunnelSessions(meter); err != nil {
		return nil, err
	}
	if inst.TunnelReconnects, err = NewTunnelReconnects(meter); err != nil {
		return nil, err
	}
	if inst.TunnelForwardLatency, err = NewTunnelForwardLatency(meter); err != nil {
		return nil, err
	}
	if inst.SyncEvents, err = NewSyncEvents(meter); err != nil {
		return nil, err
	}
	if inst.SyncLagSeconds, err = NewSyncLagSeconds(meter); err != nil {
		return nil, err
	}
	if inst.EventsConnections, err = NewEventsConnections(meter); err != nil {
		return nil, err
	}
	if inst.ComputerState, err = NewComputerState(meter); err != nil {
		return nil, err
	}
	if inst.ComputerWakeDuration, err = NewComputerWakeDuration(meter); err != nil {
		return nil, err
	}
	if inst.BrowserFrames, err = NewBrowserFrames(meter); err != nil {
		return nil, err
	}
	if inst.BrowserRouteDecisions, err = NewBrowserRouteDecisions(meter); err != nil {
		return nil, err
	}
	if inst.MCPServerHealth, err = NewMCPServerHealth(meter); err != nil {
		return nil, err
	}
	if inst.RoutineFires, err = NewRoutineFires(meter); err != nil {
		return nil, err
	}
	if inst.RoutineFireLateness, err = NewRoutineFireLateness(meter); err != nil {
		return nil, err
	}
	if inst.LeaseTakeovers, err = NewLeaseTakeovers(meter); err != nil {
		return nil, err
	}
	if inst.InferenceTokens, err = NewInferenceTokens(meter); err != nil {
		return nil, err
	}
	if inst.InferenceCostMicros, err = NewInferenceCostMicros(meter); err != nil {
		return nil, err
	}
	if inst.UsageEvents, err = NewUsageEvents(meter); err != nil {
		return nil, err
	}
	if inst.UsageBilledCostMicros, err = NewUsageBilledCostMicros(meter); err != nil {
		return nil, err
	}
	if inst.UsageEstimatedCostMicros, err = NewUsageEstimatedCostMicros(meter); err != nil {
		return nil, err
	}
	if inst.UsageTokens, err = NewUsageTokens(meter); err != nil {
		return nil, err
	}
	if inst.UsageLatency, err = NewUsageLatency(meter); err != nil {
		return nil, err
	}
	if inst.UsageRuntimeSeconds, err = NewUsageRuntimeSeconds(meter); err != nil {
		return nil, err
	}
	if inst.UsageStorageBytes, err = NewUsageStorageBytes(meter); err != nil {
		return nil, err
	}
	if inst.BillingBudgetEvents, err = NewBillingBudgetEvents(meter); err != nil {
		return nil, err
	}
	if inst.BillingReconDriftBPS, err = NewBillingReconDriftBPS(meter); err != nil {
		return nil, err
	}
	if inst.InferenceStageOps, err = NewInferenceStageOps(meter); err != nil {
		return nil, err
	}
	if inst.InferenceSelections, err = NewInferenceSelections(meter); err != nil {
		return nil, err
	}
	if inst.InferenceSelectorDuration, err = NewInferenceSelectorDuration(meter); err != nil {
		return nil, err
	}
	if inst.PipelineStageDuration, err = NewPipelineStageDuration(meter); err != nil {
		return nil, err
	}
	if inst.PipelineSideCalls, err = NewPipelineSideCalls(meter); err != nil {
		return nil, err
	}
	if inst.PromptPackBytes, err = NewPromptPackBytes(meter); err != nil {
		return nil, err
	}
	if inst.PromptOverridesActive, err = NewPromptOverridesActive(meter); err != nil {
		return nil, err
	}
	if inst.RunSentinels, err = NewRunSentinels(meter); err != nil {
		return nil, err
	}
	if inst.AttachmentsBytes, err = NewAttachmentsBytes(meter); err != nil {
		return nil, err
	}
	if inst.TransferEvents, err = NewTransferEvents(meter); err != nil {
		return nil, err
	}
	if inst.TransferDuration, err = NewTransferDuration(meter); err != nil {
		return nil, err
	}
	if inst.KVOps, err = NewKVOps(meter); err != nil {
		return nil, err
	}
	if inst.CalendarWakes, err = NewCalendarWakes(meter); err != nil {
		return nil, err
	}
	if inst.PeerDeliveries, err = NewPeerDeliveries(meter); err != nil {
		return nil, err
	}
	if inst.PeerRequestsDecided, err = NewPeerRequestsDecided(meter); err != nil {
		return nil, err
	}
	if inst.PeerGuardTripped, err = NewPeerGuardTripped(meter); err != nil {
		return nil, err
	}
	if inst.BoardPosts, err = NewBoardPosts(meter); err != nil {
		return nil, err
	}
	if inst.HTTPServerRequests, err = NewHTTPServerRequests(meter); err != nil {
		return nil, err
	}
	if inst.HTTPServerInFlight, err = NewHTTPServerInFlight(meter); err != nil {
		return nil, err
	}
	if inst.HTTPServerSLABreaches, err = NewHTTPServerSLABreaches(meter); err != nil {
		return nil, err
	}
	if inst.ModelSelections, err = NewModelSelections(meter); err != nil {
		return nil, err
	}
	if inst.ModelRoutingDuration, err = NewModelRoutingDuration(meter); err != nil {
		return nil, err
	}
	if inst.ModelFallbacks, err = NewModelFallbacks(meter); err != nil {
		return nil, err
	}
	if inst.LLMTokens, err = NewLLMTokens(meter); err != nil {
		return nil, err
	}
	if inst.LLMInferenceDuration, err = NewLLMInferenceDuration(meter); err != nil {
		return nil, err
	}
	if inst.LLMTTFT, err = NewLLMTTFT(meter); err != nil {
		return nil, err
	}
	if inst.RuntimeRunDuration, err = NewRuntimeRunDuration(meter); err != nil {
		return nil, err
	}
	if inst.RuntimeComputeSeconds, err = NewRuntimeComputeSeconds(meter); err != nil {
		return nil, err
	}
	if inst.ToolDuration, err = NewToolDuration(meter); err != nil {
		return nil, err
	}
	if inst.SessionsActive, err = NewSessionsActive(meter); err != nil {
		return nil, err
	}
	if inst.SessionsDuration, err = NewSessionsDuration(meter); err != nil {
		return nil, err
	}
	if inst.QuotaChecks, err = NewQuotaChecks(meter); err != nil {
		return nil, err
	}
	if inst.AuthDecisions, err = NewAuthDecisions(meter); err != nil {
		return nil, err
	}
	if inst.WorkerJobs, err = NewWorkerJobs(meter); err != nil {
		return nil, err
	}
	if inst.WorkerJobDuration, err = NewWorkerJobDuration(meter); err != nil {
		return nil, err
	}
	if inst.RuntimeErrors, err = NewRuntimeErrors(meter); err != nil {
		return nil, err
	}
	if inst.PipelineStageHits, err = NewPipelineStageHits(meter); err != nil {
		return nil, err
	}
	if inst.PipelineSteps, err = NewPipelineSteps(meter); err != nil {
		return nil, err
	}
	if inst.PipelinePercentComplete, err = NewPipelinePercentComplete(meter); err != nil {
		return nil, err
	}
	if inst.PipelineConfidencePct, err = NewPipelineConfidencePct(meter); err != nil {
		return nil, err
	}
	return &inst, nil
}
