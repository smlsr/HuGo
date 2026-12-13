package sidecall_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/sidecall"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// TestAC4_SideCallRepairOnceThenFailClosedAsk verifies AC4 (D-078):
//  1. When autoreview returns invalid JSON once and valid JSON on the repair
//     attempt, Execute calls `repair.json` once and returns OutcomeRepaired.
//  2. When autoreview returns invalid JSON twice, Execute does NOT retry a
//     third time and returns the fail-closed fallback (`decision: "ask"`).
//  3. OTel `hugo.pipeline.side_calls` records ONLY `caller` and `outcome`.
func TestAC4_SideCallRepairOnceThenFailClosedAsk(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	validateAutoreview := func(v sidecall.AutoreviewVerdict) error {
		switch v.Decision {
		case "allow", "ask", "deny":
			return nil
		default:
			return errors.New("decision must be allow, ask, or deny")
		}
	}

	// Case A: invalid JSON first, valid JSON on repair retry -> OutcomeRepaired.
	t.Run("repair_once_succeeds", func(t *testing.T) {
		calls := 0
		sawRepairPrompt := false
		exec := sidecall.New(sidecall.Config{
			Telemetry: &telemetry.Providers{MeterProvider: mp},
			Caller: sidecall.ModelCallerFunc(func(_ context.Context, req sidecall.ModelRequest) (string, error) {
				calls++
				if calls == 1 {
					return "not json at all!", nil
				}
				if strings.Contains(req.User, "Your previous response failed JSON validation") {
					sawRepairPrompt = true
				}
				return `{"decision":"allow","confidence":0.95,"reason":"read-only"}`, nil
			}),
		})
		res := sidecall.Execute(context.Background(), exec, sidecall.Request{
			RunID:      "run_repair_ok",
			Caller:     sidecall.CallerAutoreview,
			Scope:      collab.PromptScope{},
			SystemSlot: "approval.autoreview.system",
			UserText:   "review action",
		}, validateAutoreview, sidecall.FailClosedAutoreview())

		if calls != 2 || !sawRepairPrompt {
			t.Fatalf("expected exactly 2 calls with repair.json prompt, got calls=%d sawRepair=%v", calls, sawRepairPrompt)
		}
		if res.Outcome != sidecall.OutcomeRepaired || !res.Repaired || res.FailClosed {
			t.Fatalf("unexpected result: %+v", res)
		}
		if res.Value.Decision != "allow" {
			t.Fatalf("decision = %q, want allow", res.Value.Decision)
		}
	})

	// Case B: invalid JSON twice -> fail-closed `ask` with NO 3rd call.
	t.Run("double_invalid_fails_closed_ask", func(t *testing.T) {
		calls := 0
		exec := sidecall.New(sidecall.Config{
			Telemetry: &telemetry.Providers{MeterProvider: mp},
			Caller: sidecall.ModelCallerFunc(func(_ context.Context, _ sidecall.ModelRequest) (string, error) {
				calls++
				return "{broken json", nil
			}),
		})
		res := sidecall.Execute(context.Background(), exec, sidecall.Request{
			RunID:      "run_fail_closed",
			Caller:     sidecall.CallerAutoreview,
			Scope:      collab.PromptScope{},
			SystemSlot: "approval.autoreview.system",
			UserText:   "review action",
		}, validateAutoreview, sidecall.FailClosedAutoreview())

		if calls != 2 {
			t.Fatalf("expected exactly 2 calls (1 initial + 1 repair), got %d", calls)
		}
		if !res.FailClosed || res.Outcome != sidecall.OutcomeFailClosed {
			t.Fatalf("expected fail_closed, got %+v", res)
		}
		if res.Value.Decision != "ask" {
			t.Fatalf("fail-closed decision = %q, want ask", res.Value.Decision)
		}
	})

	// Verify OTel hugo.pipeline.side_calls carries ONLY caller and outcome (zero IDs).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricPipelineSideCalls {
				continue
			}
			found = true
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if k != "caller" && k != "outcome" {
						t.Errorf("forbidden attribute %q on %s", k, m.Name)
					}
				}
			}
		}
	}
	if !found {
		t.Fatalf("metric %s not recorded", telemetry.MetricPipelineSideCalls)
	}
}
