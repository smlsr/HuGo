package assemble_test

import (
	"context"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/assemble"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// TestAC1_TurnClockTimezoneChain verifies AC1: turn.clock resolves the timezone
// chain task -> bot -> user -> account -> UTC, computes gap_human, and renders
// strictly in user_prefix (never in system_stable or system_volatile).
func TestAC1_TurnClockTimezoneChain(t *testing.T) {
	now := time.Date(2026, 12, 12, 19, 30, 0, 0, time.UTC) // 14:30 EST (-05:00)
	prev := now.Add(-2*time.Hour - 15*time.Minute)

	cases := []struct {
		name       string
		in         assemble.ClockInput
		wantTZ     string
		wantSource string
		wantTime   string
	}{
		{
			name: "task_wins_over_all",
			in: assemble.ClockInput{
				Now:               now,
				TaskTimezone:      "Asia/Tokyo",
				BotTimezone:       "America/New_York",
				UserTimezone:      "Europe/London",
				AccountTimezone:   "America/Los_Angeles",
				PreviousMessageAt: &prev,
			},
			wantTZ:     "Asia/Tokyo",
			wantSource: "task",
			wantTime:   "04:30",
		},
		{
			name: "bot_wins_when_task_empty",
			in: assemble.ClockInput{
				Now:             now,
				BotTimezone:     "America/New_York",
				UserTimezone:    "Europe/London",
				AccountTimezone: "America/Los_Angeles",
			},
			wantTZ:     "America/New_York",
			wantSource: "bot",
			wantTime:   "14:30",
		},
		{
			name: "user_wins_when_task_and_bot_empty",
			in: assemble.ClockInput{
				Now:             now,
				UserTimezone:    "Europe/London",
				AccountTimezone: "America/Los_Angeles",
			},
			wantTZ:     "Europe/London",
			wantSource: "user",
			wantTime:   "19:30",
		},
		{
			name: "account_wins_when_higher_empty",
			in: assemble.ClockInput{
				Now:             now,
				AccountTimezone: "America/Los_Angeles",
			},
			wantTZ:     "America/Los_Angeles",
			wantSource: "account",
			wantTime:   "11:30",
		},
		{
			name:       "utc_fallback",
			in:         assemble.ClockInput{Now: now},
			wantTZ:     "UTC",
			wantSource: "utc",
			wantTime:   "19:30",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clk, _ := assemble.ResolveClock(tc.in)
			if clk.TZ != tc.wantTZ || clk.Source != tc.wantSource || clk.Time != tc.wantTime {
				t.Fatalf("got TZ=%q Source=%q Time=%q; want %q/%q/%q",
					clk.TZ, clk.Source, clk.Time, tc.wantTZ, tc.wantSource, tc.wantTime)
			}
			if tc.in.PreviousMessageAt != nil && clk.GapHuman != "2h 15m" {
				t.Fatalf("GapHuman = %q, want 2h 15m", clk.GapHuman)
			}
		})
	}

	// Verify turn.clock renders in user_prefix (not system).
	asm := assemble.New(assemble.Config{})
	pack, err := asm.Assemble(context.Background(), assemble.Request{
		Scenario: assemble.ScenarioChat,
		Clock: assemble.ClockInput{
			Now:               now,
			BotTimezone:       "America/New_York",
			PreviousMessageAt: &prev,
		},
		Vars: map[string]any{
			"Bot": map[string]any{"Name": "Atlas", "Handle": "atlas"},
		},
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	foundClock := false
	for _, b := range pack.Blocks {
		if b.SlotID == "turn.clock" {
			foundClock = true
			if b.Placement != collab.PlacementUserPrefix {
				t.Fatalf("turn.clock placement = %q, want user_prefix", b.Placement)
			}
			if !strings.Contains(b.Text, "America/New_York") || !strings.Contains(b.Text, "2h 15m") {
				t.Fatalf("turn.clock text missing TZ/gap: %q", b.Text)
			}
		}
	}
	if !foundClock {
		t.Fatalf("turn.clock block missing from chat assembly")
	}
}

// TestAC2_DeterministicPromptPackSHA verifies AC2 (G15): identical inputs
// assemble to the exact same prompt_pack_sha byte-for-byte, and changing a
// secret value is redacted to [secret:<name>] before checksum computation.
func TestAC2_DeterministicPromptPackSHA(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	asm := assemble.New(assemble.Config{
		Telemetry: &telemetry.Providers{MeterProvider: mp},
	})
	req := assemble.Request{
		Scenario: assemble.ScenarioChat,
		Clock:    assemble.ClockInput{Now: now, BotTimezone: "UTC"},
		Vars: map[string]any{
			"Bot": map[string]any{
				"Name":         "Atlas",
				"Handle":       "atlas",
				"Instructions": "Help Acme using token TOPSECRET_XYZ_999.",
			},
			"Account": map[string]any{"Name": "Acme"},
		},
		Secrets: []assemble.NamedSecret{
			{Name: "crm_token", Value: "TOPSECRET_XYZ_999"},
		},
	}

	pack1, err := asm.Assemble(context.Background(), req)
	if err != nil {
		t.Fatalf("Assemble #1: %v", err)
	}
	pack2, err := asm.Assemble(context.Background(), req)
	if err != nil {
		t.Fatalf("Assemble #2: %v", err)
	}
	if pack1.PackSHA == "" || pack1.PackSHA != pack2.PackSHA {
		t.Fatalf("PackSHA not deterministic: %q vs %q", pack1.PackSHA, pack2.PackSHA)
	}

	// Secret must be scrubbed to [secret:crm_token] everywhere.
	sawRedacted := false
	for _, b := range pack1.Blocks {
		if strings.Contains(b.Text, "TOPSECRET_XYZ_999") {
			t.Fatalf("secret leaked in block %s: %q", b.SlotID, b.Text)
		}
		if strings.Contains(b.Text, "[secret:crm_token]") && b.Redactions > 0 {
			sawRedacted = true
		}
	}
	if !sawRedacted {
		t.Fatalf("expected [secret:crm_token] redaction in core.soul block")
	}

	// Verify OTel hugo.prompt.pack.bytes recorded with ONLY placement attribute.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	foundPackBytes := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricPromptPackBytes {
				continue
			}
			foundPackBytes = true
			hist := m.Data.(metricdata.Histogram[float64])
			for _, dp := range hist.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					if string(kv.Key) != "placement" {
						t.Errorf("forbidden attribute %q on %s", kv.Key, m.Name)
					}
				}
			}
		}
	}
	if !foundPackBytes {
		t.Fatalf("expected OTel metric %s to be recorded", telemetry.MetricPromptPackBytes)
	}
}

// TestAC3_ProviderCacheBreakpoints verifies AC3 (G12/G13): the assembler sets
// CacheControl="ephemeral" on exactly ONE block — the final system_stable block —
// before any system_volatile block, and turn.clock lands in user_prefix.
func TestAC3_ProviderCacheBreakpoints(t *testing.T) {
	asm := assemble.New(assemble.Config{})
	pack, err := asm.Assemble(context.Background(), assemble.Request{
		Scenario: assemble.ScenarioChat,
		Clock:    assemble.ClockInput{Now: time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)},
		Vars: map[string]any{
			"Bot":       map[string]any{"Name": "Atlas", "Handle": "atlas"},
			"Soul":      "Steady identity.",
			"TaskTitle": "Quarterly review",
		},
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}

	sys, userPrefix, _ := pack.ToTurnBlocks()
	ephemeralCount := 0
	lastStableIdx := -1
	for i, b := range pack.Blocks {
		if b.Placement == collab.PlacementSystemStable {
			lastStableIdx = i
		}
		if b.CacheControl == "ephemeral" {
			ephemeralCount++
			if b.Placement != collab.PlacementSystemStable {
				t.Fatalf("cache breakpoint placed on non-stable slot %s (%s)", b.SlotID, b.Placement)
			}
		}
	}
	if ephemeralCount != 1 {
		t.Fatalf("ephemeral breakpoint count = %d, want 1", ephemeralCount)
	}
	if lastStableIdx < 0 || pack.Blocks[lastStableIdx].CacheControl != "ephemeral" {
		t.Fatalf("last system_stable block did not receive ephemeral cache breakpoint")
	}

	// Verify system blocks carry the breakpoint and userPrefix carries turn.clock.
	foundSysBP := false
	for _, cb := range sys {
		if cb.CacheControl == "ephemeral" {
			foundSysBP = true
		}
	}
	if !foundSysBP {
		t.Fatalf("ToTurnBlocks system slice missing ephemeral cache breakpoint")
	}
	if len(userPrefix) == 0 {
		t.Fatalf("ToTurnBlocks userPrefix missing turn.clock")
	}
}
