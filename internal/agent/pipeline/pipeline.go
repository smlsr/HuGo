// Package pipeline defines the unified 10-stage agent run pipeline contract
// (D-077, docs/spec/PROMPTS.md, CAP-AGENT-PIPELINE-03) shared across chat,
// channel, board, DM, delegation, and routine runs.
//
// Canonical stages:
//
//	0 admit -> 1 route -> 2 precheck -> 3 hydrate -> 4 assemble ->
//	5 act   -> 6 compact -> 7 settle -> 8 deliver -> 9 learn
package pipeline

import (
	"context"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Stage identifies one of the 10 canonical HUGO run pipeline stages (D-077).
type Stage string

const (
	StageAdmit    Stage = "admit"
	StageRoute    Stage = "route"
	StagePrecheck Stage = "precheck"
	StageHydrate  Stage = "hydrate"
	StageAssemble Stage = "assemble"
	StageAct      Stage = "act"
	StageCompact  Stage = "compact"
	StageSettle   Stage = "settle"
	StageDeliver  Stage = "deliver"
	StageLearn    Stage = "learn"
)

// AllStages lists the 10 canonical pipeline stages in execution order.
var AllStages = []Stage{
	StageAdmit,
	StageRoute,
	StagePrecheck,
	StageHydrate,
	StageAssemble,
	StageAct,
	StageCompact,
	StageSettle,
	StageDeliver,
	StageLearn,
}

// Outcome classifies the result of a pipeline stage or side call.
type Outcome string

const (
	OutcomeOK              Outcome = "ok"
	OutcomeSkipped         Outcome = "skipped"
	OutcomeFallback        Outcome = "fallback"
	OutcomeRepaired        Outcome = "repaired"
	OutcomeFailed          Outcome = "failed"
	OutcomeCircuitOpen     Outcome = "circuit_open"
	OutcomeBudgetExhausted Outcome = "budget_exhausted"
)

// Event types emitted around each pipeline stage.
const (
	EventStageStarted  = "pipeline.stage.started"
	EventStageFinished = "pipeline.stage.finished"
	LogEventStage      = "pipeline.stage"
)

// StageTrace is the compact per-stage execution trace stored in
// runs.pipeline_trace and exposed via GET /api/v1/runs/{runId}/prompt-pack.
type StageTrace struct {
	Stage      Stage   `json:"stage"`
	Outcome    Outcome `json:"outcome"`
	DurationMs int64   `json:"duration_ms"`
	SlotCount  int     `json:"slot_count,omitempty"`
	ErrorCode  string  `json:"error_code,omitempty"`
}

// StageEvent is emitted to EventSink on stage start and finish.
// It carries strictly metadata — never prompt bodies, untrusted payloads, or secrets.
type StageEvent struct {
	Type       string    `json:"type"`
	RunID      string    `json:"run_id"`
	AccountID  string    `json:"account_id,omitempty"`
	BotID      string    `json:"bot_id,omitempty"`
	Stage      Stage     `json:"stage"`
	Outcome    Outcome   `json:"outcome,omitempty"`
	DurationMs int64     `json:"duration_ms,omitempty"`
	SlotCount  int       `json:"slot_count,omitempty"`
	ErrorCode  string    `json:"error_code,omitempty"`
	Timestamp  time.Time `json:"timestamp"`
}

// EventSink receives pipeline.stage.started and pipeline.stage.finished events.
type EventSink interface {
	EmitStageEvent(ctx context.Context, ev StageEvent)
}

// EventSinkFunc adapts a function to EventSink.
type EventSinkFunc func(ctx context.Context, ev StageEvent)

// EmitStageEvent invokes f.
func (f EventSinkFunc) EmitStageEvent(ctx context.Context, ev StageEvent) {
	if f != nil {
		f(ctx, ev)
	}
}

// StageResult describes the outcome of a single stage handler invocation.
type StageResult struct {
	Outcome   Outcome
	SlotCount int
	ErrorCode string
	// Stop short-circuits remaining stages cleanly (for example, precheck no-op).
	Stop bool
}

// State is the mutable per-run state threaded through pipeline stages 0..9.
type State struct {
	RunID          string
	AccountID      string
	BotID          string
	ConversationID string
	Scenario       string
	Origin         string
	Run            *loop.Run
	Traces         []StageTrace
	Artifacts      map[string]any
}

// SetArtifact stores a stage output in s.Artifacts.
func (s *State) SetArtifact(key string, val any) {
	if s.Artifacts == nil {
		s.Artifacts = make(map[string]any)
	}
	s.Artifacts[key] = val
}

// Artifact retrieves a named stage output from s.Artifacts.
func (s *State) Artifact(key string) (any, bool) {
	if s.Artifacts == nil {
		return nil, false
	}
	v, ok := s.Artifacts[key]
	return v, ok
}

// StageFunc executes one stage of the run pipeline.
type StageFunc func(ctx context.Context, state *State) (StageResult, error)

// Config configures a pipeline Runner.
type Config struct {
	Clock     ports.Clock
	Logger    *slog.Logger
	Telemetry *telemetry.Providers
	Sink      EventSink
}

// Runner executes the 10-stage pipeline with unified stage tracing, events,
// structured logging, and OTel duration histograms (zero IDs on metric attrs).
type Runner struct {
	clock         ports.Clock
	logger        *slog.Logger
	sink          EventSink
	tracer        trace.Tracer
	stageDuration telemetry.Float64Histogram
	handlers      map[Stage]StageFunc
}

// NewRunner creates a pipeline Runner with optional OTel instrumentation.
func NewRunner(cfg Config) *Runner {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	var tr trace.Tracer = tracenoop.NewTracerProvider().Tracer("agent/pipeline")
	var dur telemetry.Float64Histogram
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tr = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if cfg.Telemetry.MeterProvider != nil {
			if h, err := telemetry.NewPipelineStageDuration(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
				dur = h
			}
		}
	}
	return &Runner{
		clock:         clk,
		logger:        logger,
		sink:          cfg.Sink,
		tracer:        tr,
		stageDuration: dur,
		handlers:      make(map[Stage]StageFunc),
	}
}

// Register binds fn to stage. Unregistered stages record OutcomeSkipped.
func (r *Runner) Register(stage Stage, fn StageFunc) {
	if fn == nil {
		delete(r.handlers, stage)
		return
	}
	r.handlers[stage] = fn
}

// RunStage executes a single stage outside a full Execute loop (e.g., hydrate
// before enqueue or compact mid-run) while emitting identical stage events,
// structured logs, and OTel duration metrics.
func (r *Runner) RunStage(ctx context.Context, state *State, stage Stage, fn StageFunc) (StageTrace, bool, error) {
	if state == nil {
		state = &State{}
	}
	start := r.clock.Now().UTC()
	ctx, span := r.tracer.Start(ctx, "pipeline."+string(stage))
	defer span.End()

	r.emit(ctx, StageEvent{
		Type:      EventStageStarted,
		RunID:     state.RunID,
		AccountID: state.AccountID,
		BotID:     state.BotID,
		Stage:     stage,
		Timestamp: start,
	})

	var (
		res StageResult
		err error
	)
	if fn == nil {
		res = StageResult{Outcome: OutcomeSkipped}
	} else {
		res, err = fn(ctx, state)
		if res.Outcome == "" {
			if err != nil {
				res.Outcome = OutcomeFailed
			} else {
				res.Outcome = OutcomeOK
			}
		}
		if err != nil && res.ErrorCode == "" {
			res.ErrorCode = "stage_error"
		}
	}

	end := r.clock.Now().UTC()
	elapsedMs := float64(end.Sub(start).Microseconds()) / 1000.0
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	durMsInt := end.Sub(start).Milliseconds()
	if durMsInt < 0 {
		durMsInt = 0
	}

	traceRec := StageTrace{
		Stage:      stage,
		Outcome:    res.Outcome,
		DurationMs: durMsInt,
		SlotCount:  res.SlotCount,
		ErrorCode:  res.ErrorCode,
	}
	state.Traces = append(state.Traces, traceRec)

	// OTel metric attributes strictly contain ONLY stage and outcome (zero IDs).
	r.stageDuration.Record(ctx, elapsedMs,
		attribute.String("stage", string(stage)),
		attribute.String("outcome", string(res.Outcome)),
	)

	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, res.ErrorCode)
	} else {
		span.SetStatus(codes.Ok, string(res.Outcome))
	}

	r.emit(ctx, StageEvent{
		Type:       EventStageFinished,
		RunID:      state.RunID,
		AccountID:  state.AccountID,
		BotID:      state.BotID,
		Stage:      stage,
		Outcome:    res.Outcome,
		DurationMs: durMsInt,
		SlotCount:  res.SlotCount,
		ErrorCode:  res.ErrorCode,
		Timestamp:  end,
	})

	r.logger.LogAttrs(ctx, slog.LevelInfo, LogEventStage,
		slog.String("account_id", state.AccountID),
		slog.String("bot_id", state.BotID),
		slog.String("run_id", state.RunID),
		slog.String("stage", string(stage)),
		slog.String("outcome", string(res.Outcome)),
		slog.Int64("duration_ms", durMsInt),
		slog.Int("slot_count", res.SlotCount),
	)

	return traceRec, res.Stop, err
}

// Execute runs all 10 canonical stages in order until completion, explicit
// StageResult.Stop, or an error returned by a stage handler.
func (r *Runner) Execute(ctx context.Context, state *State) error {
	if state == nil {
		state = &State{}
	}
	for _, stage := range AllStages {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, stop, err := r.RunStage(ctx, state, stage, r.handlers[stage])
		if err != nil {
			return err
		}
		if stop {
			return nil
		}
	}
	return nil
}

func (r *Runner) emit(ctx context.Context, ev StageEvent) {
	if r.sink != nil {
		r.sink.EmitStageEvent(ctx, ev)
	}
}
