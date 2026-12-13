// Package settle implements Stage 7 (`settle`) unattended framing, late-start
// notice rendering (`HUGO_ROUTINE_LATE_MINUTES`, default 15m), reply sentinel
// parsing (`[SILENT]`, `NEEDS INPUT:`, `[RUN_FAILURE]`), and OTel
// `hugo.run.sentinels` counting (CAP-AGENT-PIPELINE-05, G5/G6/G7).
package settle

import (
	"context"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/internal/agent/prompts"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// EnvRoutineLateMinutes overrides the late-start threshold in minutes (default 15).
	EnvRoutineLateMinutes = "HUGO_ROUTINE_LATE_MINUTES"

	// DefaultLateThreshold is the canonical 15-minute threshold for `routine.late` (G5).
	DefaultLateThreshold = 15 * time.Minute

	// Canonical reply contract sentinel tokens (G6).
	TokenSilent     = "[SILENT]"
	TokenNeedsInput = "NEEDS INPUT:"
	TokenRunFailure = "[RUN_FAILURE]"
)

// Sentinel classifies the output sentinel returned by an unattended run.
type Sentinel string

const (
	SentinelNone       Sentinel = "none"
	SentinelSilent     Sentinel = "silent"
	SentinelNeedsInput Sentinel = "needs_input"
	SentinelRunFailure Sentinel = "run_failure"
)

// ParsedOutput is the structured result of parsing a run's final reply text.
type ParsedOutput struct {
	Sentinel         Sentinel
	SuppressDelivery bool
	NeedsFollowup    bool
	Failed           bool
	Summary          string
	Raw              string
}

// ParseOutput inspects raw assistant text for the canonical CR-018 reply
// contract sentinels (`[SILENT]`, `NEEDS INPUT:`, `[RUN_FAILURE]`).
func ParseOutput(raw string) ParsedOutput {
	trimmed := strings.TrimSpace(raw)
	switch {
	case trimmed == TokenSilent:
		return ParsedOutput{
			Sentinel:         SentinelSilent,
			SuppressDelivery: true,
			Summary:          "",
			Raw:              raw,
		}
	case strings.HasPrefix(trimmed, TokenNeedsInput):
		body := strings.TrimSpace(strings.TrimPrefix(trimmed, TokenNeedsInput))
		return ParsedOutput{
			Sentinel:         SentinelNeedsInput,
			SuppressDelivery: false,
			NeedsFollowup:    true,
			Summary:          body,
			Raw:              raw,
		}
	case strings.HasPrefix(trimmed, TokenRunFailure):
		body := strings.TrimSpace(strings.TrimPrefix(trimmed, TokenRunFailure))
		return ParsedOutput{
			Sentinel:         SentinelRunFailure,
			SuppressDelivery: false,
			Failed:           true,
			Summary:          body,
			Raw:              raw,
		}
	default:
		return ParsedOutput{
			Sentinel:         SentinelNone,
			SuppressDelivery: false,
			Summary:          trimmed,
			Raw:              raw,
		}
	}
}

// LateThresholdFromEnv returns the configured routine late-start threshold,
// defaulting to 15 minutes when HUGO_ROUTINE_LATE_MINUTES is unset or invalid.
func LateThresholdFromEnv() time.Duration {
	raw := strings.TrimSpace(os.Getenv(EnvRoutineLateMinutes))
	if raw == "" {
		return DefaultLateThreshold
	}
	mins, err := strconv.Atoi(raw)
	if err != nil || mins <= 0 {
		return DefaultLateThreshold
	}
	return time.Duration(mins) * time.Minute
}

// UnattendedInput describes the inputs for rendering unattended routine framing.
type UnattendedInput struct {
	Mode            string // e.g. "routine", "check_back", "webhook"
	RoutineName     string
	TriggerKind     string
	ScheduledAt     time.Time
	StartedAt       time.Time
	DeliverTo       string
	LateThreshold   time.Duration // <=0 uses LateThresholdFromEnv()
	IsCheckBack     bool
	CheckBackSetAt  time.Time
	CheckBackTZ     string
	CheckBackConv   string
	CheckBackNote   string
	SilentToken     string
	NeedsInputToken string
	FailureToken    string
}

// UnattendedFraming holds the rendered slots for an unattended run.
type UnattendedFraming struct {
	Slots       []collab.RenderedSlot
	LateEmitted bool
	MinutesLate int
}

// Settler renders unattended framing slots, parses output sentinels, and
// records OTel `hugo.run.sentinels` (attributes: `sentinel`, `origin`; zero IDs).
type Settler struct {
	resolver  collab.PromptResolver
	sentinels telemetry.Int64Counter
}

// Config configures a Settler.
type Config struct {
	Resolver  collab.PromptResolver
	Telemetry *telemetry.Providers
}

// New constructs a Settler from cfg.
func New(cfg Config) *Settler {
	res := cfg.Resolver
	if res == nil {
		res = prompts.NewDefaultResolver()
	}
	var sc telemetry.Int64Counter
	if cfg.Telemetry != nil && cfg.Telemetry.MeterProvider != nil {
		if c, err := telemetry.NewRunSentinels(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
			sc = c
		}
	}
	return &Settler{
		resolver:  res,
		sentinels: sc,
	}
}

// FrameUnattended renders `run_mode.unattended`, `routine.frame`, optional
// `routine.late` (strictly when delay >= threshold, default 15m), optional
// `routine.check_back`, and `routine.reply_contract`.
func (s *Settler) FrameUnattended(ctx context.Context, scope collab.PromptScope, in UnattendedInput) (UnattendedFraming, error) {
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = "routine"
	}
	threshold := in.LateThreshold
	if threshold <= 0 {
		threshold = LateThresholdFromEnv()
	}

	var out UnattendedFraming

	unattendedSlot, err := s.resolver.Render(ctx, scope, "run_mode.unattended", map[string]any{
		"Mode": mode,
	})
	if err != nil {
		return out, err
	}
	out.Slots = append(out.Slots, unattendedSlot)

	dueISO := ""
	if !in.ScheduledAt.IsZero() {
		dueISO = in.ScheduledAt.UTC().Format(time.RFC3339)
	}
	startedISO := ""
	if !in.StartedAt.IsZero() {
		startedISO = in.StartedAt.UTC().Format(time.RFC3339)
	}

	frameSlot, err := s.resolver.Render(ctx, scope, "routine.frame", map[string]any{
		"Routine":   map[string]any{"Name": in.RoutineName},
		"Trigger":   in.TriggerKind,
		"DueAt":     dueISO,
		"StartedAt": startedISO,
	})
	if err != nil {
		return out, err
	}
	out.Slots = append(out.Slots, frameSlot)

	if !in.ScheduledAt.IsZero() && !in.StartedAt.IsZero() {
		delay := in.StartedAt.Sub(in.ScheduledAt)
		if delay >= threshold {
			minsLate := int(math.Floor(delay.Minutes()))
			lateSlot, err := s.resolver.Render(ctx, scope, "routine.late", map[string]any{
				"MinutesLate": minsLate,
				"DueAt":       dueISO,
				"StartedAt":   startedISO,
			})
			if err != nil {
				return out, err
			}
			out.Slots = append(out.Slots, lateSlot)
			out.LateEmitted = true
			out.MinutesLate = minsLate
		}
	}

	if in.IsCheckBack {
		tz := strings.TrimSpace(in.CheckBackTZ)
		if tz == "" {
			tz = "UTC"
		}
		dueLocal := dueISO
		if loc, loadErr := time.LoadLocation(tz); loadErr == nil && !in.ScheduledAt.IsZero() {
			dueLocal = in.ScheduledAt.In(loc).Format(time.RFC3339)
		}
		setAt := ""
		if !in.CheckBackSetAt.IsZero() {
			setAt = in.CheckBackSetAt.UTC().Format(time.RFC3339)
		}
		cbSlot, err := s.resolver.Render(ctx, scope, "routine.check_back", map[string]any{
			"SetAt":           setAt,
			"DueLocal":        dueLocal,
			"TZ":              tz,
			"ConversationRef": in.CheckBackConv,
			"Note":            in.CheckBackNote,
		})
		if err != nil {
			return out, err
		}
		out.Slots = append(out.Slots, cbSlot)
	}

	silentTok := in.SilentToken
	if silentTok == "" {
		silentTok = TokenSilent
	}
	needsTok := in.NeedsInputToken
	if needsTok == "" {
		needsTok = TokenNeedsInput
	}
	failTok := in.FailureToken
	if failTok == "" {
		failTok = TokenRunFailure
	}
	contractSlot, err := s.resolver.Render(ctx, scope, "routine.reply_contract", map[string]any{
		"DeliverTo":       in.DeliverTo,
		"SilentToken":     silentTok,
		"NeedsInputToken": needsTok,
		"FailureToken":    failTok,
	})
	if err != nil {
		return out, err
	}
	out.Slots = append(out.Slots, contractSlot)

	return out, nil
}

// Settle parses the assistant output and records the OTel `hugo.run.sentinels`
// counter with ONLY `sentinel` and `origin` attributes (zero IDs).
func (s *Settler) Settle(ctx context.Context, origin string, raw string) ParsedOutput {
	parsed := ParseOutput(raw)
	if origin == "" {
		origin = "routine"
	}
	if s != nil {
		s.sentinels.Add(ctx, 1,
			attribute.String("sentinel", string(parsed.Sentinel)),
			attribute.String("origin", origin),
		)
	}
	return parsed
}
