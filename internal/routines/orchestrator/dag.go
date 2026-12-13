// Package orchestrator implements HUGO's multi-step Routine Orchestrator DAG
// engine (CR-009 CAP-RTN-ORCHESTRATOR, D-055, DOMAIN-FLOWS.md#F25) with
// bounded CR-012 routine step usage attribution (DOMAIN-FLOWS.md#F29, D-072).
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	celgo "github.com/google/cel-go/cel"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// MaxDAGSteps bounds the number of steps permitted in a single routine DAG.
	MaxDAGSteps = 128

	// DefaultMaxParallel is the default concurrency cap per topological wave.
	DefaultMaxParallel = 6

	// MaxAllowedParallel caps caller-requested wave parallelism.
	MaxAllowedParallel = 32

	// DefaultStepTimeout is applied when DAGStepSpec.TimeoutSec is 0.
	DefaultStepTimeout = 60 * time.Second

	// DefaultConditionEvalBudget caps wall-clock evaluation time for a single
	// step's condition_cel expression (aligned with POL-CEL).
	DefaultConditionEvalBudget = 50 * time.Millisecond

	// DefaultConditionCostLimit caps CEL runtime cost units per condition_cel.
	DefaultConditionCostLimit uint64 = 10_000

	// DefaultConditionInterruptFreq controls how often CEL comprehensions poll ctx.Done().
	DefaultConditionInterruptFreq uint = 100

	// DefaultRetryInitialBackoff is applied between retries when max_attempts > 1
	// and retry_policy does not explicitly set backoff_ms/initial_backoff_ms.
	DefaultRetryInitialBackoff = 50 * time.Millisecond

	// DefaultRetryMaxBackoff caps exponential retry backoff when max_backoff_ms is unset.
	DefaultRetryMaxBackoff = 5 * time.Second

	// DefaultRetryMultiplier scales exponential backoff between retry attempts.
	DefaultRetryMultiplier = 2.0

	// MaxRetryAttempts caps per-step retry attempts to prevent runaway loops.
	MaxRetryAttempts = 10

	celParserRecursionLimit  = 64
	celParserExprSizeLimit   = 4096
	celExpressionNodeLimit   = 10000
	celRegexProgramSizeLimit = 1024
)

var (
	// ErrInvalidCondition indicates a step's condition_cel failed syntax or type checking.
	ErrInvalidCondition = errors.New("orchestrator: invalid condition_cel")

	// ErrConditionEvalFailed indicates a step's condition_cel failed at runtime.
	ErrConditionEvalFailed = errors.New("orchestrator: condition_cel evaluation failed")

	// ErrStepTimeout indicates a step attempt exceeded its configured timeout_sec.
	ErrStepTimeout = errors.New("orchestrator: step timed out")

	// ErrStepAborted indicates DAG execution aborted due to an upstream on_failure=abort step.
	ErrStepAborted = errors.New("orchestrator: routine DAG aborted")

	// ErrPolicyUnavailable indicates a side-effecting step cannot run because no ports.Policy is configured.
	ErrPolicyUnavailable = errors.New("orchestrator: policy engine required for side effects")

	// ErrPolicyDenied indicates policy.Decide denied a step's side effect.
	ErrPolicyDenied = errors.New("orchestrator: policy denied side effect")

	// ErrApprovalUnavailable indicates an approval-gated step cannot run because no approver is configured.
	ErrApprovalUnavailable = errors.New("orchestrator: approvals service required")

	// ErrApprovalDenied indicates the human denied (or let expire) a batched approval item.
	ErrApprovalDenied = errors.New("orchestrator: approval denied")
)

// RetryConfig is the normalized retry specification parsed from DAGStepSpec.RetryPolicy.
type RetryConfig struct {
	MaxAttempts     int
	InitialBackoff  time.Duration
	MaxBackoff      time.Duration
	Multiplier      float64
	RetryableErrors map[string]struct{}
}

// DelayForAttempt computes the backoff delay before retrying after a failed attempt
// (attempt is 1-indexed: attempt=1 is the delay between attempt 1 and attempt 2).
func (r RetryConfig) DelayForAttempt(attempt int) time.Duration {
	if attempt < 1 || r.InitialBackoff <= 0 {
		return 0
	}
	mult := r.Multiplier
	if mult <= 0 {
		mult = 1.0
	}
	factor := math.Pow(mult, float64(attempt-1))
	if math.IsNaN(factor) || math.IsInf(factor, 0) {
		return r.MaxBackoff
	}
	delayFloat := float64(r.InitialBackoff) * factor
	if math.IsNaN(delayFloat) || math.IsInf(delayFloat, 0) || delayFloat >= float64(math.MaxInt64) {
		if r.MaxBackoff > 0 {
			return r.MaxBackoff
		}
		return DefaultRetryMaxBackoff
	}
	delay := time.Duration(delayFloat)
	if r.MaxBackoff > 0 && delay > r.MaxBackoff {
		return r.MaxBackoff
	}
	return delay
}

// AllowsErrorCode reports whether code is eligible for retry under r.
func (r RetryConfig) AllowsErrorCode(code string) bool {
	if len(r.RetryableErrors) == 0 {
		return true
	}
	_, ok := r.RetryableErrors[strings.ToLower(strings.TrimSpace(code))]
	return ok
}

// CompiledStep holds a validated DAGStepSpec alongside its precompiled CEL
// condition program, normalized dependencies, retry configuration, and parsed
// side effects.
type CompiledStep struct {
	Spec        prodcap.DAGStepSpec
	Index       int
	DependsOn   []string
	Timeout     time.Duration
	Retry       RetryConfig
	OnFailure   prodcap.StepFailureAction
	Condition   celgo.Program
	SideEffects []PlannedSideEffect
	IsCompiler  bool
}

// CompiledDAG is an immutable, validated routine DAG ready for bounded parallel
// wave execution.
type CompiledDAG struct {
	Validation prodcap.DAGValidationResult
	Waves      [][]string
	Steps      map[string]*CompiledStep
	Order      []string
}

// ConditionEvalInput provides the read-only evaluation context for a step's
// condition_cel expression.
type ConditionEvalInput struct {
	AccountID   string
	BotID       string
	RoutineID   string
	FireID      string
	Inputs      map[string]any
	Steps       map[string]StepOutcome
	HasFailures bool
	FailedCount int
	DoneCount   int
}

var (
	condEnvOnce sync.Once
	condEnv     *celgo.Env
	condEnvErr  error
)

func getConditionCELEnv() (*celgo.Env, error) {
	condEnvOnce.Do(func() {
		condEnv, condEnvErr = celgo.NewEnv(
			celgo.Variable("inputs", celgo.MapType(celgo.StringType, celgo.DynType)),
			celgo.Variable("steps", celgo.MapType(celgo.StringType, celgo.MapType(celgo.StringType, celgo.DynType))),
			celgo.Variable("routine", celgo.MapType(celgo.StringType, celgo.DynType)),
			celgo.Variable("has_failures", celgo.BoolType),
			celgo.Variable("failed_count", celgo.IntType),
			celgo.Variable("done_count", celgo.IntType),
			celgo.CrossTypeNumericComparisons(true),
			celgo.DefaultUTCTimeZone(true),
			celgo.ParserRecursionLimit(celParserRecursionLimit),
			celgo.ParserExpressionSizeLimit(celParserExprSizeLimit),
			celgo.ExpressionNodeLimit(celExpressionNodeLimit),
			celgo.RegexProgramSizeLimit(celRegexProgramSizeLimit),
		)
	})
	return condEnv, condEnvErr
}

// ValidateDAG validates steps for structural integrity, valid CEL conditions,
// and acyclicity, returning deterministic topological execution waves.
func ValidateDAG(ctx context.Context, steps []prodcap.DAGStepSpec) (prodcap.DAGValidationResult, error) {
	compiled, err := CompileDAG(ctx, steps)
	if err != nil {
		return compiled.Validation, err
	}
	return compiled.Validation, nil
}

// CompileDAG validates and compiles steps into a CompiledDAG with deterministic
// topological waves, extracted cycle members on failure, compiled condition_cel
// programs, and validated retry/timeout settings.
func CompileDAG(ctx context.Context, steps []prodcap.DAGStepSpec) (*CompiledDAG, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return &CompiledDAG{
				Validation: prodcap.DAGValidationResult{
					Valid:  false,
					Errors: []string{err.Error()},
				},
			}, err
		}
	}
	if len(steps) == 0 {
		val := prodcap.DAGValidationResult{
			Valid:  false,
			Errors: []string{"at least one step is required"},
		}
		return &CompiledDAG{Validation: val}, fmt.Errorf("%w: empty DAG", ports.ErrInvalidInput)
	}
	if len(steps) > MaxDAGSteps {
		msg := fmt.Sprintf("step count %d exceeds maximum %d", len(steps), MaxDAGSteps)
		val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
		return &CompiledDAG{Validation: val}, fmt.Errorf("%w: %s", ports.ErrInvalidInput, msg)
	}

	env, err := getConditionCELEnv()
	if err != nil {
		val := prodcap.DAGValidationResult{Valid: false, Errors: []string{"condition evaluator initialization failed"}}
		return &CompiledDAG{Validation: val}, fmt.Errorf("orchestrator: init CEL env: %w", err)
	}

	compiledSteps := make(map[string]*CompiledStep, len(steps))
	inDegree := make(map[string]int, len(steps))
	adj := make(map[string][]string, len(steps))

	for i, raw := range steps {
		key := raw.StepKey
		if err := validateStepKey(key); err != nil {
			val := prodcap.DAGValidationResult{Valid: false, Errors: []string{err.Error()}}
			return &CompiledDAG{Validation: val}, err
		}
		if _, dup := compiledSteps[key]; dup {
			msg := "duplicate step_key: " + key
			val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
			return &CompiledDAG{Validation: val}, fmt.Errorf("%w: duplicate step_key %q", ports.ErrInvalidInput, key)
		}

		onFailure := raw.OnFailure
		if onFailure == "" {
			onFailure = prodcap.StepFailureAbort
		}
		if !onFailure.Valid() {
			msg := "invalid on_failure: " + string(onFailure)
			val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
			return &CompiledDAG{Validation: val}, fmt.Errorf("%w: invalid on_failure %q on step %q", ports.ErrInvalidInput, onFailure, key)
		}

		if raw.TimeoutSec < 0 {
			msg := fmt.Sprintf("step %q has negative timeout_sec %d", key, raw.TimeoutSec)
			val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
			return &CompiledDAG{Validation: val}, fmt.Errorf("%w: %s", ports.ErrInvalidInput, msg)
		}
		timeout := DefaultStepTimeout
		if raw.TimeoutSec > 0 {
			timeout = time.Duration(raw.TimeoutSec) * time.Second
		}

		retryCfg, err := parseRetryPolicy(raw.RetryPolicy)
		if err != nil {
			msg := fmt.Sprintf("step %q retry_policy: %v", key, err)
			val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
			return &CompiledDAG{Validation: val}, fmt.Errorf("%w: %s", ports.ErrInvalidInput, msg)
		}

		var condProg celgo.Program
		if trimmedCond := strings.TrimSpace(raw.ConditionCEL); trimmedCond != "" {
			condProg, err = compileConditionProgram(env, trimmedCond)
			if err != nil {
				msg := fmt.Sprintf("step %q condition_cel: %v", key, err)
				val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
				return &CompiledDAG{Validation: val}, fmt.Errorf("%w: %w: %s", ports.ErrInvalidInput, ErrInvalidCondition, msg)
			}
		}

		specCopy := cloneStepSpec(raw)
		specCopy.OnFailure = onFailure

		compiledSteps[key] = &CompiledStep{
			Spec:        specCopy,
			Index:       i,
			Timeout:     timeout,
			Retry:       retryCfg,
			OnFailure:   onFailure,
			Condition:   condProg,
			SideEffects: ParseSideEffects(specCopy),
			IsCompiler:  isCompilerStep(specCopy),
		}
		inDegree[key] = 0
	}

	// Validate dependency edges and build adjacency / in-degree maps.
	for _, raw := range steps {
		cs := compiledSteps[raw.StepKey]
		seenDeps := make(map[string]struct{}, len(raw.DependsOn))
		deps := make([]string, 0, len(raw.DependsOn))
		for _, dep := range raw.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" {
				msg := fmt.Sprintf("step %q contains empty dependency", raw.StepKey)
				val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
				return &CompiledDAG{Validation: val}, fmt.Errorf("%w: %s", ports.ErrInvalidInput, msg)
			}
			if dep == raw.StepKey {
				cycle := []string{raw.StepKey}
				val := prodcap.DAGValidationResult{
					Valid:  false,
					Cycle:  cycle,
					Errors: []string{"self-dependency cycle on step: " + raw.StepKey},
				}
				return &CompiledDAG{Validation: val}, fmt.Errorf("%w: step %q depends on itself", prodcap.ErrCycleDetected, raw.StepKey)
			}
			if _, exists := compiledSteps[dep]; !exists {
				msg := fmt.Sprintf("step %q depends on unknown step %q", raw.StepKey, dep)
				val := prodcap.DAGValidationResult{Valid: false, Errors: []string{msg}}
				return &CompiledDAG{Validation: val}, fmt.Errorf("%w: %s", ports.ErrInvalidInput, msg)
			}
			if _, dup := seenDeps[dep]; dup {
				continue
			}
			seenDeps[dep] = struct{}{}
			deps = append(deps, dep)
			adj[dep] = append(adj[dep], raw.StepKey)
			inDegree[raw.StepKey]++
		}
		sort.Strings(deps)
		cs.DependsOn = deps
		cs.Spec.DependsOn = slices.Clone(deps)
	}
	for k := range adj {
		sort.Strings(adj[k])
	}

	// Deterministic Kahn's topological wave sort.
	remaining := maps.Clone(inDegree)
	waves := make([][]string, 0)
	order := make([]string, 0, len(steps))
	visited := 0

	for visited < len(steps) {
		wave := make([]string, 0)
		for key, deg := range remaining {
			if deg == 0 {
				wave = append(wave, key)
			}
		}
		if len(wave) == 0 {
			cycle := extractCycleMembers(remaining, compiledSteps)
			val := prodcap.DAGValidationResult{
				Valid:  false,
				Cycle:  cycle,
				Errors: []string{"cycle detected across steps: " + strings.Join(cycle, ", ")},
			}
			return &CompiledDAG{Validation: val}, fmt.Errorf("%w: %s", prodcap.ErrCycleDetected, strings.Join(cycle, " -> "))
		}
		sortWaveKeys(wave, compiledSteps)
		waves = append(waves, wave)
		for _, key := range wave {
			delete(remaining, key)
			visited++
			order = append(order, key)
			for _, next := range adj[key] {
				if _, ok := remaining[next]; ok {
					remaining[next]--
				}
			}
		}
	}

	val := prodcap.DAGValidationResult{
		Valid: true,
		Waves: cloneWaves(waves),
	}
	return &CompiledDAG{
		Validation: val,
		Waves:      waves,
		Steps:      compiledSteps,
		Order:      order,
	}, nil
}

// extractCycleMembers locates the deterministic set of nodes belonging to at
// least one directed cycle among the unresolved Kahn remainder, excluding pure
// downstream nodes that only depend on a cycle without participating in one.
func extractCycleMembers(remaining map[string]int, steps map[string]*CompiledStep) []string {
	// Iteratively prune nodes with out-degree 0 in the remaining subgraph (nodes
	// that no remaining node depends on cannot lie on a cycle).
	inCycle := make(map[string]struct{}, len(remaining))
	for k := range remaining {
		inCycle[k] = struct{}{}
	}
	for {
		dependedOn := make(map[string]struct{}, len(inCycle))
		for k := range inCycle {
			for _, dep := range steps[k].DependsOn {
				if _, ok := inCycle[dep]; ok {
					dependedOn[dep] = struct{}{}
				}
			}
		}
		removed := 0
		for k := range inCycle {
			if _, ok := dependedOn[k]; !ok {
				delete(inCycle, k)
				removed++
			}
		}
		if removed == 0 {
			break
		}
	}
	if len(inCycle) == 0 {
		for k := range remaining {
			inCycle[k] = struct{}{}
		}
	}
	out := make([]string, 0, len(inCycle))
	for k := range inCycle {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortWaveKeys(wave []string, steps map[string]*CompiledStep) {
	sort.Slice(wave, func(i, j int) bool {
		a, b := steps[wave[i]], steps[wave[j]]
		if a.Spec.StepOrder != b.Spec.StepOrder {
			return a.Spec.StepOrder < b.Spec.StepOrder
		}
		return a.Spec.StepKey < b.Spec.StepKey
	})
}

func validateStepKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("%w: step_key is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(key) != key {
		return fmt.Errorf("%w: step_key %q must not have leading or trailing whitespace", ports.ErrInvalidInput, key)
	}
	for _, r := range key {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return fmt.Errorf("%w: step_key %q must not contain whitespace or control characters", ports.ErrInvalidInput, key)
		}
	}
	return nil
}

func compileConditionProgram(env *celgo.Env, expr string) (celgo.Program, error) {
	ast, issues := env.Compile(expr)
	if issues != nil && issues.Err() != nil {
		return nil, issues.Err()
	}
	if !ast.OutputType().IsExactType(celgo.BoolType) {
		return nil, fmt.Errorf("expression must return bool, got %s", ast.OutputType().String())
	}
	// Deliberately omit cel.OptOptimize so runtime errors (e.g., division by zero,
	// missing map keys) evaluate fail-closed rather than folding away silently.
	return env.Program(
		ast,
		celgo.CostLimit(DefaultConditionCostLimit),
		celgo.InterruptCheckFrequency(DefaultConditionInterruptFreq),
	)
}

// EvaluateCondition evaluates cs.Condition against in with bounded wall-clock
// budget and cost limit. When cs.Condition is nil, it returns (true, nil).
func (cs *CompiledStep) EvaluateCondition(ctx context.Context, in ConditionEvalInput, budget time.Duration) (bool, error) {
	if cs == nil || cs.Condition == nil {
		return true, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if budget <= 0 {
		budget = DefaultConditionEvalBudget
	}
	evalCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	stepsVar := make(map[string]map[string]any, len(in.Steps))
	for k, outcome := range in.Steps {
		dataMap := sanitizeCELMap(outcome.Data)
		stepsVar[k] = map[string]any{
			"status":     string(outcome.Status),
			"ok":         outcome.Status == prodcap.StepRunDone,
			"failed":     outcome.Status == prodcap.StepRunFailed,
			"skipped":    outcome.Status == prodcap.StepRunSkipped,
			"summary":    outcome.Summary,
			"error_code": outcome.ErrorCode,
			"attempt":    int64(outcome.Attempt),
			"fallback":   outcome.UsedFallback,
			"data":       dataMap,
		}
	}
	inputsVar := sanitizeCELMap(in.Inputs)
	routineVar := map[string]any{
		"id":         in.RoutineID,
		"fire_id":    in.FireID,
		"account_id": in.AccountID,
		"bot_id":     in.BotID,
	}

	out, _, err := cs.Condition.ContextEval(evalCtx, map[string]any{
		"inputs":       inputsVar,
		"steps":        stepsVar,
		"routine":      routineVar,
		"has_failures": in.HasFailures,
		"failed_count": int64(in.FailedCount),
		"done_count":   int64(in.DoneCount),
	})
	if err != nil {
		return false, fmt.Errorf("%w: step %q: %v", ErrConditionEvalFailed, cs.Spec.StepKey, err)
	}
	b, ok := out.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%w: step %q returned non-bool %T", ErrConditionEvalFailed, cs.Spec.StepKey, out.Value())
	}
	return b, nil
}

// RunWaveBounded executes fn for each key in waveKeys concurrently with at most
// maxParallel active goroutines and waits for all launched workers to exit.
func RunWaveBounded(ctx context.Context, waveKeys []string, maxParallel int, fn func(context.Context, string)) {
	if len(waveKeys) == 0 {
		return
	}
	if maxParallel <= 0 {
		maxParallel = DefaultMaxParallel
	}
	if maxParallel > MaxAllowedParallel {
		maxParallel = MaxAllowedParallel
	}
	if maxParallel > len(waveKeys) {
		maxParallel = len(waveKeys)
	}

	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for _, key := range waveKeys {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			wg.Wait()
			return
		}
		wg.Add(1)
		stepKey := key
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			fn(ctx, stepKey)
		}()
	}
	wg.Wait()
}

func parseRetryPolicy(raw map[string]any) (RetryConfig, error) {
	cfg := RetryConfig{
		MaxAttempts:    1,
		InitialBackoff: 0,
		MaxBackoff:     DefaultRetryMaxBackoff,
		Multiplier:     DefaultRetryMultiplier,
	}
	if len(raw) == 0 {
		return cfg, nil
	}

	hasExplicitBackoff := false

	if v, ok := raw["max_attempts"]; ok && v != nil {
		n, err := parseStrictInt(v)
		if err != nil || n < 1 || n > MaxRetryAttempts {
			return RetryConfig{}, fmt.Errorf("max_attempts must be integer in [1, %d]", MaxRetryAttempts)
		}
		cfg.MaxAttempts = n
	} else if v, ok := raw["max_retries"]; ok && v != nil {
		n, err := parseStrictInt(v)
		if err != nil || n < 0 || n >= MaxRetryAttempts {
			return RetryConfig{}, fmt.Errorf("max_retries must be integer in [0, %d]", MaxRetryAttempts-1)
		}
		cfg.MaxAttempts = 1 + n
	}

	for _, key := range []string{"initial_backoff_ms", "backoff_ms", "base_delay_ms"} {
		if v, ok := raw[key]; ok && v != nil {
			ms, err := parseNonNegFloat(v)
			if err != nil {
				return RetryConfig{}, fmt.Errorf("%s must be a non-negative number", key)
			}
			cfg.InitialBackoff = time.Duration(ms * float64(time.Millisecond))
			hasExplicitBackoff = true
			break
		}
	}
	if !hasExplicitBackoff && cfg.MaxAttempts > 1 {
		cfg.InitialBackoff = DefaultRetryInitialBackoff
	}

	if v, ok := raw["max_backoff_ms"]; ok && v != nil {
		ms, err := parseNonNegFloat(v)
		if err != nil {
			return RetryConfig{}, fmt.Errorf("max_backoff_ms must be a non-negative number")
		}
		cfg.MaxBackoff = time.Duration(ms * float64(time.Millisecond))
	}

	if v, ok := raw["multiplier"]; ok && v != nil {
		m, err := parseNonNegFloat(v)
		if err != nil || m < 1.0 {
			return RetryConfig{}, fmt.Errorf("multiplier must be >= 1.0")
		}
		cfg.Multiplier = m
	}

	if v, ok := raw["retryable_errors"]; ok && v != nil {
		codes, err := parseStringSlice(v)
		if err != nil {
			return RetryConfig{}, fmt.Errorf("retryable_errors: %w", err)
		}
		if len(codes) > 0 {
			cfg.RetryableErrors = make(map[string]struct{}, len(codes))
			for _, c := range codes {
				if norm := strings.ToLower(strings.TrimSpace(c)); norm != "" {
					cfg.RetryableErrors[norm] = struct{}{}
				}
			}
		}
	}

	return cfg, nil
}

func parseStrictInt(v any) (int, error) {
	switch n := v.(type) {
	case int:
		return n, nil
	case int32:
		return int(n), nil
	case int64:
		return int(n), nil
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n {
			return 0, fmt.Errorf("not an integer")
		}
		return int(n), nil
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			return 0, err
		}
		return int(i), nil
	default:
		return 0, fmt.Errorf("unsupported integer type %T", v)
	}
}

func parseNonNegFloat(v any) (float64, error) {
	var f float64
	switch n := v.(type) {
	case int:
		f = float64(n)
	case int32:
		f = float64(n)
	case int64:
		f = float64(n)
	case float64:
		f = n
	case float32:
		f = float64(n)
	case json.Number:
		var err error
		f, err = n.Float64()
		if err != nil {
			return 0, err
		}
	default:
		return 0, fmt.Errorf("unsupported number type %T", v)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, fmt.Errorf("must be finite and >= 0")
	}
	return f, nil
}

func parseStringSlice(v any) ([]string, error) {
	switch typed := v.(type) {
	case []string:
		return slices.Clone(typed), nil
	case []any:
		out := make([]string, 0, len(typed))
		for _, elem := range typed {
			s, ok := elem.(string)
			if !ok {
				return nil, fmt.Errorf("expected string element, got %T", elem)
			}
			out = append(out, s)
		}
		return out, nil
	default:
		return nil, fmt.Errorf("expected string slice, got %T", v)
	}
}

func sanitizeCELMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = sanitizeCELValue(v)
	}
	return out
}

func sanitizeCELValue(v any) any {
	switch t := v.(type) {
	case nil, bool, string, int64, uint64, float64:
		return t
	case int:
		return int64(t)
	case int32:
		return int64(t)
	case uint:
		return uint64(t)
	case uint32:
		return uint64(t)
	case float32:
		return float64(t)
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case map[string]any:
		return sanitizeCELMap(t)
	case map[string]string:
		m := make(map[string]any, len(t))
		for k, val := range t {
			m[k] = val
		}
		return m
	case []string:
		arr := make([]any, len(t))
		for i, s := range t {
			arr[i] = s
		}
		return arr
	case []any:
		arr := make([]any, len(t))
		for i, elem := range t {
			arr[i] = sanitizeCELValue(elem)
		}
		return arr
	default:
		return fmt.Sprint(t)
	}
}

func cloneStepSpec(in prodcap.DAGStepSpec) prodcap.DAGStepSpec {
	out := in
	out.DependsOn = slices.Clone(in.DependsOn)
	out.ToolOrPrompt = cloneAnyMap(in.ToolOrPrompt)
	out.RetryPolicy = cloneAnyMap(in.RetryPolicy)
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneAnyMap(typed)
	case map[string]string:
		return maps.Clone(typed)
	case []any:
		cp := make([]any, len(typed))
		for i, elem := range typed {
			cp[i] = cloneAnyValue(elem)
		}
		return cp
	case []string:
		return slices.Clone(typed)
	default:
		return v
	}
}

func cloneWaves(in [][]string) [][]string {
	out := make([][]string, len(in))
	for i, w := range in {
		out[i] = slices.Clone(w)
	}
	return out
}
