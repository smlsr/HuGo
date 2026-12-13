// Package sidecall implements the unified JSON-schema side-call framework for
// HUGO's non-primary model calls (autoreview, router, engagement, precheck,
// compaction, learning, upkeep, autolearn, teach, selector) per
// CAP-AGENT-PIPELINE-05 and D-078.
//
// Contract:
//  1. Renders side_system + optional side_user through collab.PromptResolver.
//  2. Enforces per-run side-call budget (`HUGO_PIPELINE_SIDE_CALL_BUDGET`, default 8)
//     and a per-caller consecutive-failure circuit breaker.
//  3. Parses & validates the JSON response; on malformed JSON or validation
//     error, retries AT MOST ONCE using the locked `repair.json` slot.
//  4. On second failure, budget exhaustion, or open circuit breaker, returns
//     the caller's fail-closed fallback (autoreview -> ask, router -> lead,
//     engagement -> silence, precheck -> zero-model, compaction -> keep history,
//     learning -> drop).
//  5. Records OTel `hugo.pipeline.side_calls` (`caller`, `outcome`; zero IDs).
package sidecall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/internal/agent/prompts"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// EnvSideCallBudget sets the default per-run side-call cap (default 8).
	EnvSideCallBudget = "HUGO_PIPELINE_SIDE_CALL_BUDGET"

	// DefaultRunBudget is the default maximum number of side calls per run.
	DefaultRunBudget = 8

	// DefaultCircuitThreshold opens the circuit breaker after N consecutive failures.
	DefaultCircuitThreshold = 5

	// DefaultCircuitCooldown is the half-open recovery cooldown once the circuit opens.
	DefaultCircuitCooldown = 30 * time.Second
)

// Caller identifies a side-call subsystem (metric attribute `caller`).
type Caller string

const (
	CallerAutoreview Caller = "autoreview"
	CallerRouter     Caller = "router"
	CallerEngagement Caller = "engagement"
	CallerPrecheck   Caller = "precheck"
	CallerCompaction Caller = "compaction"
	CallerLearning   Caller = "learning"
	CallerUpkeep     Caller = "upkeep"
	CallerAutolearn  Caller = "autolearn"
	CallerTeach      Caller = "teach"
	CallerSelector   Caller = "selector"
)

// Outcome classifies the side-call execution result (metric attribute `outcome`).
type Outcome string

const (
	OutcomeOK         Outcome = "ok"
	OutcomeRepaired   Outcome = "repaired"
	OutcomeFailClosed Outcome = "fallback"
	OutcomeBudgetCap  Outcome = "budget_exhausted"
	OutcomeCircuit    Outcome = "circuit_open"
)

// ModelRequest is the minimal prompt payload handed to a side-call ModelCaller.
type ModelRequest struct {
	Caller Caller
	System string
	User   string
}

// ModelCaller invokes the configured side/cheap model role and returns raw text.
type ModelCaller interface {
	Complete(ctx context.Context, req ModelRequest) (string, error)
}

// ModelCallerFunc adapts a function to ModelCaller.
type ModelCallerFunc func(ctx context.Context, req ModelRequest) (string, error)

// Complete invokes f.
func (f ModelCallerFunc) Complete(ctx context.Context, req ModelRequest) (string, error) {
	return f(ctx, req)
}

// Config configures a side-call Executor.
type Config struct {
	Resolver         collab.PromptResolver
	Caller           ModelCaller
	RunBudget        int
	CircuitThreshold int
	CircuitCooldown  time.Duration
	Clock            ports.Clock
	Telemetry        *telemetry.Providers
}

// Executor runs schema-validated JSON side calls with 1 repair.json retry,
// per-run budgeting, half-open circuit breaking, and OTel metrics.
type Executor struct {
	resolver         collab.PromptResolver
	model            ModelCaller
	runBudget        int
	circuitThreshold int
	circuitCooldown  time.Duration
	clock            ports.Clock
	metric           telemetry.Int64Counter

	mu             sync.Mutex
	runCounts      map[string]int
	consecFailures map[Caller]int
	openedAt       map[Caller]time.Time
	probing        map[Caller]bool
}

// New constructs a side-call Executor from cfg.
func New(cfg Config) *Executor {
	res := cfg.Resolver
	if res == nil {
		res = prompts.NewDefaultResolver()
	}
	budget := cfg.RunBudget
	if budget <= 0 {
		budget = budgetFromEnv()
	}
	cb := cfg.CircuitThreshold
	if cb <= 0 {
		cb = DefaultCircuitThreshold
	}
	cooldown := cfg.CircuitCooldown
	if cooldown <= 0 {
		cooldown = DefaultCircuitCooldown
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	var ctr telemetry.Int64Counter
	if cfg.Telemetry != nil && cfg.Telemetry.MeterProvider != nil {
		if c, err := telemetry.NewPipelineSideCalls(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
			ctr = c
		}
	}
	return &Executor{
		resolver:         res,
		model:            cfg.Caller,
		runBudget:        budget,
		circuitThreshold: cb,
		circuitCooldown:  cooldown,
		clock:            clk,
		metric:           ctr,
		runCounts:        make(map[string]int),
		consecFailures:   make(map[Caller]int),
		openedAt:         make(map[Caller]time.Time),
		probing:          make(map[Caller]bool),
	}
}

// Request describes one side-call invocation.
type Request struct {
	RunID      string
	Caller     Caller
	Scope      collab.PromptScope
	SystemSlot string
	SystemVars map[string]any
	UserSlot   string
	UserVars   map[string]any
	UserText   string // optional literal user prompt when UserSlot is empty
	Secrets    []render.NamedSecret
}

// Result captures the validated JSON output or fail-closed fallback.
type Result[T any] struct {
	Value       T
	Outcome     Outcome
	Repaired    bool
	FailClosed  bool
	Attempts    int
	RawOutput   string
	FallbackErr error
}

func isCancelledErr(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || (ctx != nil && ctx.Err() != nil)
}

// Execute invokes a JSON-schema side call, retrying AT MOST ONCE through the
// locked `repair.json` slot when the model returns invalid JSON or fails
// validate, and returning fallback on transport error, second failure, budget
// exhaustion, or open circuit breaker.
func Execute[T any](
	ctx context.Context,
	exec *Executor,
	req Request,
	validate func(T) error,
	fallback T,
) Result[T] {
	if exec == nil || exec.model == nil {
		return Result[T]{
			Value:       fallback,
			Outcome:     OutcomeFailClosed,
			FailClosed:  true,
			FallbackErr: errors.New("sidecall: model caller unavailable"),
		}
	}

	allowed, probe := exec.acquire(req.Caller)
	if !allowed {
		exec.recordMetric(ctx, req.Caller, OutcomeCircuit)
		return Result[T]{
			Value:       fallback,
			Outcome:     OutcomeCircuit,
			FailClosed:  true,
			FallbackErr: fmt.Errorf("sidecall: circuit breaker open for %s", req.Caller),
		}
	}
	settled := false
	defer func() {
		if probe && !settled {
			exec.releaseProbe(req.Caller)
		}
	}()

	if !exec.consumeBudget(req.RunID) {
		exec.recordMetric(ctx, req.Caller, OutcomeBudgetCap)
		return Result[T]{
			Value:       fallback,
			Outcome:     OutcomeBudgetCap,
			FailClosed:  true,
			FallbackErr: fmt.Errorf("sidecall: per-run budget (%d) exhausted", exec.runBudget),
		}
	}

	sysRendered, err := exec.resolver.Render(ctx, req.Scope, req.SystemSlot, req.SystemVars)
	if err != nil {
		if !isCancelledErr(ctx, err) {
			exec.recordFailure(req.Caller)
			settled = true
		}
		exec.recordMetric(ctx, req.Caller, OutcomeFailClosed)
		return Result[T]{Value: fallback, Outcome: OutcomeFailClosed, FailClosed: true, FallbackErr: err}
	}

	userText := req.UserText
	if req.UserSlot != "" {
		uRendered, uErr := exec.resolver.Render(ctx, req.Scope, req.UserSlot, req.UserVars)
		if uErr != nil {
			if !isCancelledErr(ctx, uErr) {
				exec.recordFailure(req.Caller)
				settled = true
			}
			exec.recordMetric(ctx, req.Caller, OutcomeFailClosed)
			return Result[T]{Value: fallback, Outcome: OutcomeFailClosed, FailClosed: true, FallbackErr: uErr}
		}
		userText = uRendered.Text
	}

	sysText, _ := render.ScrubSecrets(sysRendered.Text, req.Secrets)
	scrubbedUser, _ := render.ScrubSecrets(userText, req.Secrets)

	// Attempt 1.
	raw1, err := exec.model.Complete(ctx, ModelRequest{
		Caller: req.Caller,
		System: sysText,
		User:   scrubbedUser,
	})
	if err != nil {
		// Transport / cancellation errors skip repair.json (#3).
		if !isCancelledErr(ctx, err) {
			exec.recordFailure(req.Caller)
			settled = true
		}
		exec.recordMetric(ctx, req.Caller, OutcomeFailClosed)
		return Result[T]{
			Value:       fallback,
			Outcome:     OutcomeFailClosed,
			FailClosed:  true,
			Attempts:    1,
			RawOutput:   raw1,
			FallbackErr: err,
		}
	}

	parsed1, parseErr1 := decodeAndValidate[T](raw1, validate)
	if parseErr1 == nil {
		exec.resetFailures(req.Caller)
		settled = true
		exec.recordMetric(ctx, req.Caller, OutcomeOK)
		return Result[T]{
			Value:     parsed1,
			Outcome:   OutcomeOK,
			Attempts:  1,
			RawOutput: raw1,
		}
	}

	// Attempt 2: exactly ONE repair retry via locked `repair.json` slot (D-078).
	repairSlot, repairErr := exec.resolver.Render(ctx, req.Scope, "repair.json", map[string]any{
		"ValidationError": parseErr1.Error(),
		"PreviousOutput":  render.Untrusted{Source: "previous_output", Value: raw1},
		"Original":        render.Untrusted{Source: "original_request", Value: scrubbedUser},
	})
	if repairErr != nil {
		if !isCancelledErr(ctx, repairErr) {
			exec.recordFailure(req.Caller)
			settled = true
		}
		exec.recordMetric(ctx, req.Caller, OutcomeFailClosed)
		return Result[T]{
			Value:       fallback,
			Outcome:     OutcomeFailClosed,
			FailClosed:  true,
			Attempts:    1,
			RawOutput:   raw1,
			FallbackErr: repairErr,
		}
	}

	repairText, _ := render.ScrubSecrets(repairSlot.Text, req.Secrets)

	raw2, err2 := exec.model.Complete(ctx, ModelRequest{
		Caller: req.Caller,
		System: sysText,
		User:   repairText,
	})
	if err2 != nil {
		if !isCancelledErr(ctx, err2) {
			exec.recordFailure(req.Caller)
			settled = true
		}
		exec.recordMetric(ctx, req.Caller, OutcomeFailClosed)
		return Result[T]{
			Value:       fallback,
			Outcome:     OutcomeFailClosed,
			FailClosed:  true,
			Attempts:    2,
			RawOutput:   raw2,
			FallbackErr: err2,
		}
	}

	parsed2, parseErr2 := decodeAndValidate[T](raw2, validate)
	if parseErr2 == nil {
		exec.resetFailures(req.Caller)
		settled = true
		exec.recordMetric(ctx, req.Caller, OutcomeRepaired)
		return Result[T]{
			Value:     parsed2,
			Outcome:   OutcomeRepaired,
			Repaired:  true,
			Attempts:  2,
			RawOutput: raw2,
		}
	}

	// Second failure -> fail closed.
	exec.recordFailure(req.Caller)
	settled = true
	exec.recordMetric(ctx, req.Caller, OutcomeFailClosed)
	return Result[T]{
		Value:       fallback,
		Outcome:     OutcomeFailClosed,
		FailClosed:  true,
		Attempts:    2,
		RawOutput:   raw2,
		FallbackErr: parseErr2,
	}
}

// Fail-closed canonical fallback structs for standard callers (D-078).

// AutoreviewVerdict is the JSON payload for `approval.autoreview`.
type AutoreviewVerdict struct {
	Decision   string  `json:"decision"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
}

// FailClosedAutoreview returns the canonical fail-closed autoreview verdict (`ask`).
func FailClosedAutoreview() AutoreviewVerdict {
	return AutoreviewVerdict{Decision: "ask", Confidence: 0, Reason: "fail-closed fallback"}
}

// RouterVerdict is the JSON payload for `router.channel_auto`.
type RouterVerdict struct {
	BotID          string `json:"bot_id,omitempty"`
	FallbackToLead bool   `json:"fallback_to_lead,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

// FailClosedRouter returns the canonical fail-closed router verdict (route to lead).
func FailClosedRouter() RouterVerdict {
	return RouterVerdict{FallbackToLead: true, Reason: "fail-closed fallback to channel lead"}
}

// EngagementVerdict is the JSON payload for `router.engagement`.
type EngagementVerdict struct {
	Respond bool   `json:"respond"`
	Reason  string `json:"reason,omitempty"`
}

// FailClosedEngagement returns the canonical fail-closed engagement verdict (silence).
func FailClosedEngagement() EngagementVerdict {
	return EngagementVerdict{Respond: false, Reason: "fail-closed silence"}
}

// PrecheckVerdict is the JSON payload for `precheck.triage`.
type PrecheckVerdict struct {
	Important []string `json:"important"`
	Prep      []string `json:"prep"`
}

// FailClosedPrecheck returns the canonical zero-model precheck fallback.
func FailClosedPrecheck() PrecheckVerdict {
	return PrecheckVerdict{}
}

// ReleaseRun clears per-run budget tracking once a run ends.
func (e *Executor) ReleaseRun(runID string) {
	if e == nil || runID == "" {
		return
	}
	e.mu.Lock()
	delete(e.runCounts, runID)
	e.mu.Unlock()
}

func (e *Executor) consumeBudget(runID string) bool {
	if runID == "" {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runCounts[runID] >= e.runBudget {
		return false
	}
	e.runCounts[runID]++
	return true
}

func (e *Executor) acquire(caller Caller) (allowed bool, probe bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.consecFailures[caller] < e.circuitThreshold {
		return true, false
	}
	if e.probing[caller] {
		return false, false
	}
	if opened, ok := e.openedAt[caller]; ok && e.clock.Now().Sub(opened) < e.circuitCooldown {
		return false, false
	}
	e.probing[caller] = true
	return true, true
}

func (e *Executor) releaseProbe(caller Caller) {
	e.mu.Lock()
	delete(e.probing, caller)
	e.mu.Unlock()
}

func (e *Executor) recordFailure(caller Caller) {
	e.mu.Lock()
	e.consecFailures[caller]++
	if e.consecFailures[caller] >= e.circuitThreshold {
		e.openedAt[caller] = e.clock.Now()
		e.probing[caller] = false
	}
	e.mu.Unlock()
}

func (e *Executor) resetFailures(caller Caller) {
	e.mu.Lock()
	delete(e.consecFailures, caller)
	delete(e.openedAt, caller)
	delete(e.probing, caller)
	e.mu.Unlock()
}

func (e *Executor) recordMetric(ctx context.Context, caller Caller, outcome Outcome) {
	e.metric.Add(ctx, 1,
		attribute.String("caller", string(caller)),
		attribute.String("outcome", string(outcome)),
	)
}

func decodeAndValidate[T any](raw string, validate func(T) error) (T, error) {
	var zero T
	cleaned := stripCodeFence(raw)
	if strings.TrimSpace(cleaned) == "" {
		return zero, errors.New("empty JSON response")
	}
	var out T
	if err := json.Unmarshal([]byte(cleaned), &out); err != nil {
		return zero, fmt.Errorf("malformed JSON: %w", err)
	}
	if validate != nil {
		if err := validate(out); err != nil {
			return zero, fmt.Errorf("schema validation failed: %w", err)
		}
	}
	return out, nil
}

func stripCodeFence(s string) string {
	trimmed := strings.TrimSpace(s)
	if strings.HasPrefix(trimmed, "```") {
		lines := strings.Split(trimmed, "\n")
		if len(lines) >= 2 {
			lines = lines[1:]
			if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
				lines = lines[:len(lines)-1]
			}
			return strings.TrimSpace(strings.Join(lines, "\n"))
		}
	}
	return trimmed
}

func budgetFromEnv() int {
	raw := strings.TrimSpace(os.Getenv(EnvSideCallBudget))
	if raw == "" {
		return DefaultRunBudget
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return DefaultRunBudget
	}
	return n
}
