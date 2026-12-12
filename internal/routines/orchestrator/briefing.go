package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// Canonical routine DAG lifecycle event types (docs/spec/EVENTS.md, CAP-RTN-ORCHESTRATOR).
const (
	EventRoutineDAGStarted          = "routine.dag.started"
	EventRoutineStepUpdated         = "routine.step.updated"
	EventRoutineDAGBriefingCompiled = "routine.dag.briefing_compiled"
)

// DAGEvent is a secret-free lifecycle event emitted across DAG wave execution
// and briefing compilation.
type DAGEvent struct {
	Type            string                `json:"type"`
	AccountID       string                `json:"account_id"`
	BotID           string                `json:"bot_id,omitempty"`
	RoutineID       string                `json:"routine_id"`
	FireID          string                `json:"fire_id"`
	StepID          string                `json:"step_id,omitempty"`
	StepKey         string                `json:"step_key,omitempty"`
	Status          prodcap.StepRunStatus `json:"status,omitempty"`
	Attempt         int                   `json:"attempt,omitempty"`
	WaveIndex       int                   `json:"wave_index,omitempty"`
	BatchID         string                `json:"batch_id,omitempty"`
	ErrorCode       string                `json:"error_code,omitempty"`
	BriefingBlobSHA string                `json:"briefing_blob_sha,omitempty"`
	StepsTotal      int                   `json:"steps_total,omitempty"`
	StepsDone       int                   `json:"steps_done,omitempty"`
	StepsFailed     int                   `json:"steps_failed,omitempty"`
	StepsSkipped    int                   `json:"steps_skipped,omitempty"`
	OccurredAt      time.Time             `json:"occurred_at"`
}

// EventPublisher emits DAGEvent notifications (such as routine.step.updated).
type EventPublisher interface {
	PublishEvent(ctx context.Context, ev DAGEvent) error
}

// EventPublisherFunc adapts a function to EventPublisher.
type EventPublisherFunc func(ctx context.Context, ev DAGEvent) error

// PublishEvent invokes f(ctx, ev).
func (f EventPublisherFunc) PublishEvent(ctx context.Context, ev DAGEvent) error {
	if f == nil {
		return nil
	}
	return f(ctx, ev)
}

// BusEventPublisher publishes JSON-encoded DAGEvent messages onto a ports.Bus.
type BusEventPublisher struct {
	bus         ports.Bus
	topicPrefix string
}

var _ EventPublisher = (*BusEventPublisher)(nil)

// NewBusEventPublisher adapts bus into an EventPublisher. When topicPrefix is
// empty, events publish to ev.Type (e.g. "routine.step.updated").
func NewBusEventPublisher(bus ports.Bus, topicPrefix string) (*BusEventPublisher, error) {
	if bus == nil {
		return nil, fmt.Errorf("%w: bus is required", ports.ErrInvalidInput)
	}
	return &BusEventPublisher{
		bus:         bus,
		topicPrefix: strings.TrimSpace(topicPrefix),
	}, nil
}

// PublishEvent marshals ev as JSON and publishes it onto the underlying ports.Bus.
func (p *BusEventPublisher) PublishEvent(ctx context.Context, ev DAGEvent) error {
	if p == nil || p.bus == nil {
		return nil
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("orchestrator: marshal event %s: %w", ev.Type, err)
	}
	topic := ev.Type
	if p.topicPrefix != "" {
		topic = p.topicPrefix + "." + ev.Type
	}
	return p.bus.Publish(ctx, topic, payload)
}

// MemoryEventPublisher records emitted DAGEvent items in memory for deterministic tests.
type MemoryEventPublisher struct {
	mu     sync.RWMutex
	events []DAGEvent
}

var _ EventPublisher = (*MemoryEventPublisher)(nil)

// NewMemoryEventPublisher constructs an empty MemoryEventPublisher.
func NewMemoryEventPublisher() *MemoryEventPublisher {
	return &MemoryEventPublisher{}
}

// PublishEvent appends ev to the in-memory slice.
func (m *MemoryEventPublisher) PublishEvent(_ context.Context, ev DAGEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, ev)
	return nil
}

// Events returns a snapshot of all recorded DAGEvents.
func (m *MemoryEventPublisher) Events() []DAGEvent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return slices.Clone(m.events)
}

// EventsByType returns recorded DAGEvents matching eventType.
func (m *MemoryEventPublisher) EventsByType(eventType string) []DAGEvent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]DAGEvent, 0)
	for _, ev := range m.events {
		if ev.Type == eventType {
			out = append(out, ev)
		}
	}
	return out
}

// StepOutcome captures the completed, failed, or skipped state of one DAG step
// for downstream CEL evaluation and consolidated briefing synthesis.
type StepOutcome struct {
	StepID        string                `json:"step_id"`
	StepKey       string                `json:"step_key"`
	Title         string                `json:"title"`
	StepOrder     int                   `json:"step_order"`
	Status        prodcap.StepRunStatus `json:"status"`
	Attempt       int                   `json:"attempt"`
	Summary       string                `json:"summary,omitempty"`
	BlobSHA       string                `json:"blob_sha,omitempty"`
	ErrorCode     string                `json:"error_code,omitempty"`
	FailureNotice string                `json:"failure_notice,omitempty"`
	UsedFallback  bool                  `json:"used_fallback,omitempty"`
	Untrusted     bool                  `json:"untrusted,omitempty"`
	Source        string                `json:"source,omitempty"`
	Data          map[string]any        `json:"data,omitempty"`
	StartedAt     *time.Time            `json:"started_at,omitempty"`
	FinishedAt    *time.Time            `json:"finished_at,omitempty"`
}

func (o StepOutcome) clone() StepOutcome {
	cp := o
	cp.Data = cloneAnyMap(o.Data)
	if o.StartedAt != nil {
		t := *o.StartedAt
		cp.StartedAt = &t
	}
	if o.FinishedAt != nil {
		t := *o.FinishedAt
		cp.FinishedAt = &t
	}
	return cp
}

// BriefingSynthesizer optionally overrides deterministic briefing compilation
// (for example, delegating narrative synthesis to a model turn). Untrusted step
// summaries are pre-wrapped with contextasm.WrapUntrusted before invocation.
type BriefingSynthesizer interface {
	SynthesizeBriefing(ctx context.Context, req BriefingSynthesisRequest) (string, error)
}

// BriefingSynthesizerFunc adapts a function to BriefingSynthesizer.
type BriefingSynthesizerFunc func(ctx context.Context, req BriefingSynthesisRequest) (string, error)

// SynthesizeBriefing invokes f(ctx, req).
func (f BriefingSynthesizerFunc) SynthesizeBriefing(ctx context.Context, req BriefingSynthesisRequest) (string, error) {
	if f == nil {
		return "", fmt.Errorf("%w: briefing synthesizer function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, req)
}

// BriefingSynthesisRequest carries sanitized step outcomes to an optional
// BriefingSynthesizer.
type BriefingSynthesisRequest struct {
	AccountID          string
	RoutineID          string
	FireID             string
	Template           string
	Completed          []StepOutcome
	Failures           []StepOutcome
	Skipped            []StepOutcome
	DeterministicDraft string
}

// BriefingInput configures one consolidated briefing compilation pass.
type BriefingInput struct {
	AccountID      string
	RoutineID      string
	FireID         string
	Status         prodcap.StepRunStatus
	Template       string
	ExcludeStepKey string
	Outcomes       []StepOutcome
	KnownSecrets   []string
}

// CompiledBriefing is the output of BriefingCompiler.Compile.
type CompiledBriefing struct {
	Summary         string        `json:"summary"`
	BlobSHA         string        `json:"blob_sha,omitempty"`
	StepsIncluded   int           `json:"steps_included"`
	PartialFailures []StepOutcome `json:"partial_failures,omitempty"`
	SkippedSteps    []StepOutcome `json:"skipped_steps,omitempty"`
	CompiledAt      time.Time     `json:"compiled_at"`
}

// BriefingCompiler synthesizes all DAG step outputs and partial-failure notices
// into a single secret-scrubbed consolidated briefing.
type BriefingCompiler struct {
	blobs       ports.Blobs
	synthesizer BriefingSynthesizer
	clock       ports.Clock
}

// NewBriefingCompiler constructs a BriefingCompiler. Both blobs and synthesizer
// are optional; when synthesizer is nil, deterministic Markdown compilation is used.
func NewBriefingCompiler(blobs ports.Blobs, synthesizer BriefingSynthesizer, clk ports.Clock) *BriefingCompiler {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &BriefingCompiler{
		blobs:       blobs,
		synthesizer: synthesizer,
		clock:       clk,
	}
}

// Compile synthesizes all step outcomes in in into one consolidated briefing,
// preserving an explicit Partial Failures section whenever any step failed,
// scrubbing all secrets, and optionally persisting the artifact via ports.Blobs.
func (c *BriefingCompiler) Compile(ctx context.Context, in BriefingInput) (CompiledBriefing, error) {
	if c == nil {
		c = NewBriefingCompiler(nil, nil, ports.RealClock{})
	}
	now := c.clock.Now().UTC()

	ordered := make([]StepOutcome, 0, len(in.Outcomes))
	for _, out := range in.Outcomes {
		if in.ExcludeStepKey != "" && out.StepKey == in.ExcludeStepKey {
			continue
		}
		cp := out.clone()
		cp.Summary = scrubSecretText(strings.TrimSpace(cp.Summary), in.KnownSecrets)
		cp.FailureNotice = scrubSecretText(strings.TrimSpace(cp.FailureNotice), in.KnownSecrets)
		cp.ErrorCode = scrubSecretText(strings.TrimSpace(cp.ErrorCode), in.KnownSecrets)
		ordered = append(ordered, cp)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].StepOrder != ordered[j].StepOrder {
			return ordered[i].StepOrder < ordered[j].StepOrder
		}
		return ordered[i].StepKey < ordered[j].StepKey
	})

	var completed, failed, skipped []StepOutcome
	for _, out := range ordered {
		switch out.Status {
		case prodcap.StepRunDone:
			completed = append(completed, out)
		case prodcap.StepRunFailed:
			failed = append(failed, out)
		case prodcap.StepRunSkipped:
			skipped = append(skipped, out)
		default:
			// Pending or waiting_approval at compilation time counts as incomplete/skipped.
			skipped = append(skipped, out)
		}
	}

	stepsBlock := formatCompletedSection(completed)
	failuresBlock := formatPartialFailuresSection(failed)
	skippedBlock := formatSkippedSection(skipped)

	status := in.Status
	if status == "" {
		status = prodcap.StepRunDone
	}

	draft := buildDeterministicBriefing(in.RoutineID, in.FireID, status, in.Template, len(ordered), len(completed), len(failed), len(skipped), stepsBlock, failuresBlock, skippedBlock)
	finalText := draft

	if c.synthesizer != nil {
		wrappedCompleted := make([]StepOutcome, len(completed))
		for i, item := range completed {
			cp := item.clone()
			if cp.Untrusted && cp.Summary != "" {
				src := cp.Source
				if src == "" {
					src = "routine_step:" + cp.StepKey
				}
				cp.Summary = contextasm.WrapUntrusted(src, cp.Summary)
			}
			wrappedCompleted[i] = cp
		}
		synthText, synthErr := c.synthesizer.SynthesizeBriefing(ctx, BriefingSynthesisRequest{
			AccountID:          in.AccountID,
			RoutineID:          in.RoutineID,
			FireID:             in.FireID,
			Template:           in.Template,
			Completed:          wrappedCompleted,
			Failures:           slices.Clone(failed),
			Skipped:            slices.Clone(skipped),
			DeterministicDraft: draft,
		})
		if synthErr == nil && strings.TrimSpace(synthText) != "" {
			finalText = strings.TrimSpace(synthText)
			// Guarantee partial-failure visibility even when an external synthesizer
			// omits failed steps from its narrative.
			if len(failed) > 0 && !strings.Contains(finalText, "Partial Failures") {
				finalText = finalText + "\n\n" + failuresBlock
			}
		}
	}

	finalText = scrubSecretText(strings.TrimSpace(finalText), in.KnownSecrets)

	var blobSHA string
	if c.blobs != nil && finalText != "" {
		blobCtx := ctx
		if in.AccountID != "" {
			blobCtx = ports.WithAccount(ctx, in.AccountID)
		}
		info, err := c.blobs.Put(blobCtx, bytes.NewReader([]byte(finalText)), "text/markdown; charset=utf-8")
		if err != nil {
			return CompiledBriefing{}, fmt.Errorf("orchestrator: store briefing blob: %w", err)
		}
		blobSHA = info.SHA256
	}

	return CompiledBriefing{
		Summary:         finalText,
		BlobSHA:         blobSHA,
		StepsIncluded:   len(ordered),
		PartialFailures: failed,
		SkippedSteps:    skipped,
		CompiledAt:      now,
	}, nil
}

func formatCompletedSection(completed []StepOutcome) string {
	if len(completed) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Step Outputs\n")
	for _, item := range completed {
		label := stepDisplayLabel(item)
		tag := ""
		if item.UsedFallback {
			tag = " [fallback]"
		}
		summary := strings.TrimSpace(item.Summary)
		if summary == "" {
			summary = "Completed."
		}
		fmt.Fprintf(&b, "- **%s** (`%s`)%s: %s\n", label, item.StepKey, tag, summary)
	}
	return strings.TrimSpace(b.String())
}

func formatPartialFailuresSection(failed []StepOutcome) string {
	if len(failed) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Partial Failures\n")
	for _, item := range failed {
		label := stepDisplayLabel(item)
		code := strings.TrimSpace(item.ErrorCode)
		if code == "" {
			code = "step_failed"
		}
		notice := strings.TrimSpace(item.FailureNotice)
		if notice == "" {
			notice = strings.TrimSpace(item.Summary)
		}
		if notice == "" {
			notice = "Step failed after exhausting retries."
		}
		attempts := item.Attempt
		if attempts <= 0 {
			attempts = 1
		}
		fmt.Fprintf(&b, "- **%s** (`%s`) — failed after %d attempt(s) [`%s`]: %s\n", label, item.StepKey, attempts, code, notice)
	}
	return strings.TrimSpace(b.String())
}

func formatSkippedSection(skipped []StepOutcome) string {
	if len(skipped) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Skipped Steps\n")
	for _, item := range skipped {
		label := stepDisplayLabel(item)
		reason := strings.TrimSpace(item.Summary)
		if reason == "" {
			if item.ErrorCode != "" {
				reason = item.ErrorCode
			} else {
				reason = "condition not met"
			}
		}
		fmt.Fprintf(&b, "- **%s** (`%s`): %s\n", label, item.StepKey, reason)
	}
	return strings.TrimSpace(b.String())
}

func buildDeterministicBriefing(
	routineID, fireID string,
	status prodcap.StepRunStatus,
	tmpl string,
	total, done, failed, skipped int,
	stepsBlock, failuresBlock, skippedBlock string,
) string {
	headerSummary := fmt.Sprintf("Completed %d/%d steps (%d failed, %d skipped).", done, total, failed, skipped)
	if trimmed := strings.TrimSpace(tmpl); trimmed != "" {
		hasPlaceholder := strings.Contains(trimmed, "{{")
		if hasPlaceholder {
			replacer := strings.NewReplacer(
				"{{routine_id}}", routineID,
				"{{fire_id}}", fireID,
				"{{status}}", string(status),
				"{{summary}}", headerSummary,
				"{{steps}}", stepsBlock,
				"{{failures}}", failuresBlock,
				"{{skipped}}", skippedBlock,
			)
			rendered := strings.TrimSpace(replacer.Replace(trimmed))
			if failed > 0 && failuresBlock != "" && !strings.Contains(rendered, "Partial Failures") {
				rendered += "\n\n" + failuresBlock
			}
			return rendered
		}
		var parts []string
		parts = append(parts, trimmed, headerSummary)
		if stepsBlock != "" {
			parts = append(parts, stepsBlock)
		}
		if failuresBlock != "" {
			parts = append(parts, failuresBlock)
		}
		if skippedBlock != "" {
			parts = append(parts, skippedBlock)
		}
		return strings.Join(parts, "\n\n")
	}

	var parts []string
	parts = append(parts, "# Consolidated Briefing", headerSummary)
	if stepsBlock != "" {
		parts = append(parts, stepsBlock)
	}
	if failuresBlock != "" {
		parts = append(parts, failuresBlock)
	}
	if skippedBlock != "" {
		parts = append(parts, skippedBlock)
	}
	return strings.Join(parts, "\n\n")
}

func stepDisplayLabel(o StepOutcome) string {
	if s := strings.TrimSpace(o.Title); s != "" {
		return s
	}
	return o.StepKey
}

func isCompilerStep(spec prodcap.DAGStepSpec) bool {
	if len(spec.ToolOrPrompt) == 0 {
		return false
	}
	if b, ok := spec.ToolOrPrompt["compile_briefing"].(bool); ok && b {
		return true
	}
	for _, key := range []string{"kind", "type", "role"} {
		if s, ok := spec.ToolOrPrompt[key].(string); ok {
			switch strings.ToLower(strings.TrimSpace(s)) {
			case "compiler", "briefing_compiler", "briefing":
				return true
			}
		}
	}
	return false
}
