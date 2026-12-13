package sidecall_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/pipeline/sidecall"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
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

func TestSideCallCircuitHalfOpenProbeRecovers(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	mode := "fail"
	probeEntered := make(chan struct{})
	releaseProbe := make(chan struct{})
	var callsMu sync.Mutex
	calls := 0

	exec := sidecall.New(sidecall.Config{
		CircuitThreshold: 2,
		CircuitCooldown:  30 * time.Second,
		Clock:            clk,
		Caller: sidecall.ModelCallerFunc(func(_ context.Context, _ sidecall.ModelRequest) (string, error) {
			callsMu.Lock()
			calls++
			m := mode
			callsMu.Unlock()
			switch m {
			case "fail":
				return "", errors.New("upstream 503")
			case "block_then_fail":
				close(probeEntered)
				<-releaseProbe
				return "", errors.New("still down")
			default:
				return `{"decision":"allow","confidence":0.9,"reason":"ok"}`, nil
			}
		}),
	})
	validate := func(v sidecall.AutoreviewVerdict) error {
		if v.Decision == "" {
			return errors.New("missing decision")
		}
		return nil
	}
	req := func(runID string) sidecall.Request {
		return sidecall.Request{
			RunID:      runID,
			Caller:     sidecall.CallerAutoreview,
			SystemSlot: "approval.autoreview.system",
			UserText:   "check",
		}
	}

	// Trip the breaker with 2 consecutive failures.
	for i := 0; i < 2; i++ {
		res := sidecall.Execute(context.Background(), exec, req("run_trip"), validate, sidecall.FailClosedAutoreview())
		if res.Outcome != sidecall.OutcomeFailClosed || !res.FailClosed {
			t.Fatalf("trip call %d: outcome=%q failClosed=%v, want fallback/true", i, res.Outcome, res.FailClosed)
		}
	}

	// Before cooldown elapses, breaker rejects without hitting the model.
	clk.Advance(10 * time.Second)
	resOpen := sidecall.Execute(context.Background(), exec, req("run_open"), validate, sidecall.FailClosedAutoreview())
	if resOpen.Outcome != sidecall.OutcomeCircuit || !resOpen.FailClosed || resOpen.Attempts != 0 {
		t.Fatalf("expected circuit_open before cooldown, got %+v", resOpen)
	}

	// After cooldown, exactly one half-open probe is admitted while concurrent callers get circuit_open.
	clk.Advance(25 * time.Second)
	callsMu.Lock()
	mode = "block_then_fail"
	callsMu.Unlock()

	probeDone := make(chan sidecall.Result[sidecall.AutoreviewVerdict], 1)
	go func() {
		probeDone <- sidecall.Execute(context.Background(), exec, req("run_probe_1"), validate, sidecall.FailClosedAutoreview())
	}()
	<-probeEntered

	concurrent := sidecall.Execute(context.Background(), exec, req("run_concurrent"), validate, sidecall.FailClosedAutoreview())
	if concurrent.Outcome != sidecall.OutcomeCircuit || !concurrent.FailClosed {
		t.Fatalf("expected concurrent caller blocked while probe in-flight, got %+v", concurrent)
	}

	close(releaseProbe)
	failedProbe := <-probeDone
	if failedProbe.Outcome != sidecall.OutcomeFailClosed || !failedProbe.FailClosed {
		t.Fatalf("failed probe should fail closed, got %+v", failedProbe)
	}

	// Failed probe resets cooldown window.
	clk.Advance(10 * time.Second)
	stillOpen := sidecall.Execute(context.Background(), exec, req("run_still_open"), validate, sidecall.FailClosedAutoreview())
	if stillOpen.Outcome != sidecall.OutcomeCircuit || !stillOpen.FailClosed {
		t.Fatalf("expected circuit re-opened after failed probe, got %+v", stillOpen)
	}

	// After second cooldown, probe succeeds and closes the circuit completely.
	clk.Advance(30 * time.Second)
	callsMu.Lock()
	mode = "ok"
	callsMu.Unlock()

	recovered := sidecall.Execute(context.Background(), exec, req("run_probe_2"), validate, sidecall.FailClosedAutoreview())
	if recovered.Outcome != sidecall.OutcomeOK || recovered.Value.Decision != "allow" {
		t.Fatalf("expected half-open probe recovery, got %+v", recovered)
	}

	// Subsequent call runs normally without waiting for cooldown.
	after := sidecall.Execute(context.Background(), exec, req("run_after"), validate, sidecall.FailClosedAutoreview())
	if after.Outcome != sidecall.OutcomeOK || after.Value.Decision != "allow" {
		t.Fatalf("expected closed circuit after recovery, got %+v", after)
	}
}

func TestSideCallTransportErrorSkipsRepair(t *testing.T) {
	calls := 0
	var seenUser string
	transportErr := errors.New("connection reset by peer")
	exec := sidecall.New(sidecall.Config{
		Caller: sidecall.ModelCallerFunc(func(_ context.Context, req sidecall.ModelRequest) (string, error) {
			calls++
			seenUser = req.User
			return "", transportErr
		}),
	})
	res := sidecall.Execute(context.Background(), exec, sidecall.Request{
		RunID:      "run_transport",
		Caller:     sidecall.CallerAutoreview,
		SystemSlot: "approval.autoreview.system",
		UserText:   "token=SUPERSECRET_TRANSPORT_999",
		Secrets:    []render.NamedSecret{{Name: "api_key", Value: "SUPERSECRET_TRANSPORT_999"}},
	}, func(v sidecall.AutoreviewVerdict) error { return nil }, sidecall.FailClosedAutoreview())

	if calls != 1 {
		t.Fatalf("transport error must skip repair.json; got calls=%d, want 1", calls)
	}
	if res.Attempts != 1 || !res.FailClosed || res.Outcome != sidecall.OutcomeFailClosed {
		t.Fatalf("unexpected result on transport error: %+v", res)
	}
	if !errors.Is(res.FallbackErr, transportErr) {
		t.Fatalf("FallbackErr = %v, want %v", res.FallbackErr, transportErr)
	}
	if strings.Contains(seenUser, "SUPERSECRET_TRANSPORT_999") || !strings.Contains(seenUser, "[secret:api_key]") {
		t.Fatalf("side-call request leaked secret: %q", seenUser)
	}
}

func TestSideCallCancelNotCounted(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	mode := "cancel"
	exec := sidecall.New(sidecall.Config{
		CircuitThreshold: 2,
		CircuitCooldown:  30 * time.Second,
		Clock:            clk,
		Caller: sidecall.ModelCallerFunc(func(ctx context.Context, _ sidecall.ModelRequest) (string, error) {
			switch mode {
			case "cancel":
				return "", context.Canceled
			case "deadline":
				return "", context.DeadlineExceeded
			case "invalid_then_cancel":
				if ctx.Err() != nil {
					return "", ctx.Err()
				}
				return "{broken", nil
			default:
				return `{"decision":"allow","confidence":0.95,"reason":"ok"}`, nil
			}
		}),
	})
	validate := func(v sidecall.AutoreviewVerdict) error {
		if v.Decision == "" {
			return errors.New("empty decision")
		}
		return nil
	}

	// Repeated cancellations & deadline exceeded must never trip the breaker.
	for i := 0; i < 4; i++ {
		if i%2 == 0 {
			mode = "cancel"
		} else {
			mode = "deadline"
		}
		res := sidecall.Execute(context.Background(), exec, sidecall.Request{
			RunID:      "run_cancel_" + string(rune('a'+i)),
			Caller:     sidecall.CallerAutoreview,
			SystemSlot: "approval.autoreview.system",
			UserText:   "review",
		}, validate, sidecall.FailClosedAutoreview())
		if res.Outcome == sidecall.OutcomeCircuit {
			t.Fatalf("cancellation call %d unexpectedly saw circuit open", i)
		}
	}

	// Next healthy call must succeed immediately (circuit still closed).
	mode = "ok"
	okRes := sidecall.Execute(context.Background(), exec, sidecall.Request{
		RunID:      "run_after_cancel",
		Caller:     sidecall.CallerAutoreview,
		SystemSlot: "approval.autoreview.system",
		UserText:   "review",
	}, validate, sidecall.FailClosedAutoreview())
	if okRes.Outcome != sidecall.OutcomeOK || okRes.Value.Decision != "allow" {
		t.Fatalf("expected healthy call after cancellations to succeed, got %+v", okRes)
	}

	// Cancelled half-open probe releases probing lock without resetting cooldown or counting failure.
	mode = "err"
	exec2 := sidecall.New(sidecall.Config{
		CircuitThreshold: 1,
		CircuitCooldown:  10 * time.Second,
		Clock:            clk,
		Caller: sidecall.ModelCallerFunc(func(ctx context.Context, _ sidecall.ModelRequest) (string, error) {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if mode == "err" {
				return "", errors.New("boom")
			}
			return `{"decision":"allow","confidence":0.95,"reason":"ok"}`, nil
		}),
	})
	_ = sidecall.Execute(context.Background(), exec2, sidecall.Request{
		RunID: "r1", Caller: sidecall.CallerAutoreview, SystemSlot: "approval.autoreview.system", UserText: "x",
	}, validate, sidecall.FailClosedAutoreview())
	clk.Advance(15 * time.Second)

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = sidecall.Execute(cctx, exec2, sidecall.Request{
		RunID: "r2", Caller: sidecall.CallerAutoreview, SystemSlot: "approval.autoreview.system", UserText: "x",
	}, validate, sidecall.FailClosedAutoreview())

	// Because probe was released via defer without reopening cooldown, next probe runs immediately.
	mode = "ok"
	rec := sidecall.Execute(context.Background(), exec2, sidecall.Request{
		RunID: "r3", Caller: sidecall.CallerAutoreview, SystemSlot: "approval.autoreview.system", UserText: "x",
	}, validate, sidecall.FailClosedAutoreview())
	if rec.Outcome != sidecall.OutcomeOK {
		t.Fatalf("cancelled half-open probe wedged circuit breaker: %+v", rec)
	}
}
