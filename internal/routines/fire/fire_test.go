package fire

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcctAcme    = "01J0ACCT00000000000000ACME"
	testAcctGlobex  = "01J0ACCT0000000000000GLOBX"
	testBotAtlas    = "01J0BOT00000000000000ATLAS"
	testRoutineID   = "01J0ROUT000000000000000001"
	testRoutineID2  = "01J0ROUT000000000000000002"
	testTriggerID   = "01J0TRIG000000000000000001"
	testTriggerID2  = "01J0TRIG000000000000000002"
	testWebhookTrig = "01J0TRIG0000000000000000WH"
)

func newTestClaimer() *fakes.MemoryFireClaimer[RoutineRun] {
	return fakes.NewMemoryFireClaimer[RoutineRun](
		func(r RoutineRun) string { return r.FireID },
		fakes.WithFireClone(RoutineRun.Clone),
	)
}

// TestAC1_TwoSchedulersSameMinuteExactlyOneDispatches verifies RTN-FIRE AC-1:
// Given two schedulers fire the same routine for the same minute, when both
// claim, then exactly one dispatches (sequentially and under concurrency).
func TestAC1_TwoSchedulersSameMinuteExactlyOneDispatches(t *testing.T) {
	t.Run("SequentialCloudAndLocalSameMinute", func(t *testing.T) {
		claimer := newTestClaimer()
		clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 8, 0, 5, 0, time.UTC))
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		var mu sync.Mutex
		var dispatched []Claim
		recordDispatch := func(source string) Dispatcher {
			return DispatchFunc(func(_ context.Context, claim Claim) error {
				mu.Lock()
				defer mu.Unlock()
				dispatched = append(dispatched, claim)
				return nil
			})
		}

		cloudFirer, err := New(claimer, recordDispatch("cloud"), WithClock(clock), WithInitialStatus(StatusDispatched))
		if err != nil {
			t.Fatalf("New cloud firer: %v", err)
		}
		localFirer, err := New(claimer, recordDispatch("local"), WithClock(clock), WithInitialStatus(StatusFired))
		if err != nil {
			t.Fatalf("New local firer: %v", err)
		}

		routine := Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Name:      "morning-brief",
			Enabled:   true,
			Version:   1,
		}
		trigger := Trigger{
			ID:        testTriggerID,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      TriggerSchedule,
			Spec:      json.RawMessage(`{"cron":"0 8 * * 1-5","tz":"America/New_York"}`),
		}

		// Cloud sees 13:00:02 UTC; local sees 08:00:47-05:00 (same UTC minute).
		ny := time.FixedZone("EST", -5*3600)
		cloudAt := time.Date(2026, 12, 12, 13, 0, 2, 123000000, time.UTC)
		localAt := time.Date(2026, 12, 12, 8, 0, 47, 999000000, ny)

		res1, err := cloudFirer.Fire(ctx, Request{
			Routine:     routine,
			Trigger:     trigger,
			ScheduledAt: cloudAt,
		})
		if err != nil {
			t.Fatalf("cloud Fire: %v", err)
		}
		if !res1.Claimed || !res1.Dispatched {
			t.Fatalf("cloud Fire: want Claimed=true Dispatched=true, got %+v", res1)
		}

		res2, err := localFirer.Fire(ctx, Request{
			Routine:     routine,
			Trigger:     trigger,
			ScheduledAt: localAt,
		})
		if err != nil {
			t.Fatalf("local Fire: %v", err)
		}
		if res2.Claimed || res2.Dispatched {
			t.Fatalf("local Fire: want Claimed=false Dispatched=false, got %+v", res2)
		}
		if res1.FireID != res2.FireID {
			t.Fatalf("fire IDs differ for same minute: cloud=%q local=%q", res1.FireID, res2.FireID)
		}
		if len(dispatched) != 1 {
			t.Fatalf("dispatch count: want 1, got %d", len(dispatched))
		}
		if dispatched[0].FireID != res1.FireID {
			t.Fatalf("dispatched FireID: want %q, got %q", res1.FireID, dispatched[0].FireID)
		}
		if claimer.Count(testAcctAcme) != 1 {
			t.Fatalf("claimed rows: want 1, got %d", claimer.Count(testAcctAcme))
		}
	})

	t.Run("ConcurrentSchedulersSameMinuteRace", func(t *testing.T) {
		claimer := newTestClaimer()
		clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC))
		ctx := ports.WithAccount(context.Background(), testAcctAcme)

		var dispatchCount atomic.Int32
		var claimWins atomic.Int32
		var errCount atomic.Int32

		dispatcher := DispatchFunc(func(_ context.Context, _ Claim) error {
			dispatchCount.Add(1)
			return nil
		})

		cloudFirer, err := New(claimer, dispatcher, WithClock(clock), WithInitialStatus(StatusDispatched))
		if err != nil {
			t.Fatalf("New cloud firer: %v", err)
		}
		localFirer, err := New(claimer, dispatcher, WithClock(clock), WithInitialStatus(StatusFired))
		if err != nil {
			t.Fatalf("New local firer: %v", err)
		}

		routine := Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			BotID:     testBotAtlas,
			Name:      "morning-brief",
			Enabled:   true,
		}
		trigger := Trigger{
			ID:        testTriggerID,
			AccountID: testAcctAcme,
			RoutineID: testRoutineID,
			Kind:      TriggerSchedule,
		}

		const racers = 32
		expectedID := FireID(testRoutineID, testTriggerID, time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC), "")
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(racers)

		for i := 0; i < racers; i++ {
			firer := cloudFirer
			if i%2 == 1 {
				firer = localFirer
			}
			// Spread sub-minute jitter across seconds 0..59 within the same minute.
			at := time.Date(2026, 12, 12, 13, 0, i%60, i*1000, time.UTC)
			go func() {
				defer wg.Done()
				<-start
				res, fireErr := firer.Fire(ctx, Request{
					Routine:     routine,
					Trigger:     trigger,
					ScheduledAt: at,
				})
				if fireErr != nil {
					errCount.Add(1)
					return
				}
				if res.FireID != expectedID {
					errCount.Add(1)
					return
				}
				if res.Claimed {
					claimWins.Add(1)
				}
			}()
		}

		close(start)
		wg.Wait()

		if errCount.Load() != 0 {
			t.Fatalf("concurrent Fire errors/mismatches: want 0, got %d", errCount.Load())
		}
		if claimWins.Load() != 1 {
			t.Fatalf("concurrent claim winners: want 1, got %d", claimWins.Load())
		}
		if dispatchCount.Load() != 1 {
			t.Fatalf("concurrent dispatches: want 1, got %d", dispatchCount.Load())
		}
	})
}

// TestAC2_WebhookDifferentEventIDsDispatchTwoDistinctRuns verifies RTN-FIRE AC-2:
// Given different event ids for a webhook trigger, when fired, then two distinct
// runs are dispatched (and a duplicate delivery of the same event id is suppressed).
func TestAC2_WebhookDifferentEventIDsDispatchTwoDistinctRuns(t *testing.T) {
	claimer := newTestClaimer()
	clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 15, 10, 0, time.UTC))
	ctx := ports.WithAccount(context.Background(), testAcctAcme)

	var dispatched []Claim
	dispatcher := DispatchFunc(func(_ context.Context, claim Claim) error {
		dispatched = append(dispatched, claim)
		return nil
	})

	routine := Routine{
		ID:        testRoutineID,
		AccountID: testAcctAcme,
		BotID:     testBotAtlas,
		Name:      "github-webhook-triage",
		Enabled:   true,
	}
	trigger := Trigger{
		ID:        testWebhookTrig,
		AccountID: testAcctAcme,
		RoutineID: testRoutineID,
		Kind:      TriggerWebhook,
		Spec:      json.RawMessage(`{"endpoint_id":"01J0HOOK000000000000000001"}`),
	}

	at := time.Date(2026, 12, 12, 14, 15, 12, 0, time.UTC)

	res1, err := Fire(ctx, claimer, dispatcher, Request{
		Routine:     routine,
		Trigger:     trigger,
		ScheduledAt: at,
		EventID:     "delivery-001",
	}, WithClock(clock))
	if err != nil {
		t.Fatalf("first webhook Fire: %v", err)
	}
	if !res1.Claimed || !res1.Dispatched {
		t.Fatalf("first webhook Fire: want Claimed=true Dispatched=true, got %+v", res1)
	}

	res2, err := Fire(ctx, claimer, dispatcher, Request{
		Routine:     routine,
		Trigger:     trigger,
		ScheduledAt: at,
		EventID:     "delivery-002",
	}, WithClock(clock))
	if err != nil {
		t.Fatalf("second webhook Fire: %v", err)
	}
	if !res2.Claimed || !res2.Dispatched {
		t.Fatalf("second webhook Fire: want Claimed=true Dispatched=true, got %+v", res2)
	}

	if res1.FireID == res2.FireID {
		t.Fatalf("distinct webhook event IDs collided on FireID %q", res1.FireID)
	}
	if len(dispatched) != 2 {
		t.Fatalf("dispatched runs: want 2, got %d", len(dispatched))
	}
	if dispatched[0].EventID != "delivery-001" || dispatched[0].FireID != res1.FireID {
		t.Fatalf("first dispatched claim mismatch: %+v", dispatched[0])
	}
	if dispatched[1].EventID != "delivery-002" || dispatched[1].FireID != res2.FireID {
		t.Fatalf("second dispatched claim mismatch: %+v", dispatched[1])
	}

	// Re-delivering delivery-001 within the same minute must NOT dispatch a third run.
	resDup, err := Fire(ctx, claimer, dispatcher, Request{
		Routine:     routine,
		Trigger:     trigger,
		ScheduledAt: at.Add(20 * time.Second),
		EventID:     "delivery-001",
	}, WithClock(clock))
	if err != nil {
		t.Fatalf("duplicate webhook Fire: %v", err)
	}
	if resDup.Claimed || resDup.Dispatched {
		t.Fatalf("duplicate webhook Fire: want Claimed=false Dispatched=false, got %+v", resDup)
	}
	if resDup.FireID != res1.FireID {
		t.Fatalf("duplicate webhook FireID: want %q, got %q", res1.FireID, resDup.FireID)
	}
	if len(dispatched) != 2 {
		t.Fatalf("dispatched runs after duplicate: want 2, got %d", len(dispatched))
	}
}

// TestAC3_FireIDDeterminismMinuteTruncationAndContractSafety verifies RTN-FIRE AC-3:
// deterministic FireID vector, minute truncation, model/enum validation, tenant
// scoping, error paths, structured logging without secret leaks, and claimer adapter.
func TestAC3_FireIDDeterminismMinuteTruncationAndContractSafety(t *testing.T) {
	t.Run("FireIDExactFormulaAndMinuteTruncation", func(t *testing.T) {
		base := time.Date(2026, 12, 12, 8, 30, 0, 0, time.UTC)

		// Verify exact DESIGN.md §14 SHA-256[:32] vector.
		raw := sha256.Sum256([]byte(testRoutineID + "|" + testTriggerID + "|2026-12-12T08:30:00Z|evt-42"))
		wantHex := hex.EncodeToString(raw[:])[:32]
		gotHex := FireID(testRoutineID, testTriggerID, base.Add(49*time.Second+999*time.Millisecond), "evt-42")
		if len(gotHex) != 32 {
			t.Fatalf("FireID length: want 32, got %d (%q)", len(gotHex), gotHex)
		}
		if gotHex != wantHex {
			t.Fatalf("FireID vector mismatch:\n  want %s\n  got  %s", wantHex, gotHex)
		}

		// Same inputs always yield the exact same ID.
		if gotAgain := FireID(testRoutineID, testTriggerID, base.Add(49*time.Second+999*time.Millisecond), "evt-42"); gotAgain != gotHex {
			t.Fatalf("FireID not deterministic: %q != %q", gotAgain, gotHex)
		}

		// Minute truncation across boundaries and time zones.
		ist := time.FixedZone("IST", 5*3600+30*60) // 14:00:xx+05:30 == 08:30:xxZ
		sameMinuteTimes := []time.Time{
			base,
			base.Add(1 * time.Nanosecond),
			base.Add(30 * time.Second),
			base.Add(59*time.Second + 999999999*time.Nanosecond),
			time.Date(2026, 12, 12, 14, 0, 42, 0, ist),
		}
		ref := FireID(testRoutineID, testTriggerID, base, "")
		for i, ts := range sameMinuteTimes {
			if id := FireID(testRoutineID, testTriggerID, ts, ""); id != ref {
				t.Errorf("sample %d (%s): want %q, got %q", i, ts.Format(time.RFC3339Nano), ref, id)
			}
		}

		// Next minute, different routine, different trigger, and non-empty eventID all differ.
		if id := FireID(testRoutineID, testTriggerID, base.Add(time.Minute), ""); id == ref {
			t.Fatalf("next minute collided with previous minute: %q", id)
		}
		if id := FireID(testRoutineID2, testTriggerID, base, ""); id == ref {
			t.Fatalf("different routine collided: %q", id)
		}
		if id := FireID(testRoutineID, testTriggerID2, base, ""); id == ref {
			t.Fatalf("different trigger collided: %q", id)
		}
		if id := FireID(testRoutineID, testTriggerID, base, "evt-1"); id == ref {
			t.Fatalf("non-empty eventID collided with empty eventID: %q", id)
		}
	})

	t.Run("TriggerKindsRunStatusesAndValidation", func(t *testing.T) {
		kinds := AllTriggerKinds()
		if len(kinds) != 8 {
			t.Fatalf("AllTriggerKinds count: want 8, got %d", len(kinds))
		}
		for _, k := range kinds {
			if !k.Valid() {
				t.Errorf("TriggerKind %q should be valid", k)
			}
		}
		if TriggerKind("cron").Valid() {
			t.Error("unknown TriggerKind should not be valid")
		}
		if !TriggerSchedule.IsClock() || !TriggerOnce.IsClock() || TriggerWebhook.IsClock() {
			t.Error("IsClock classification mismatch")
		}

		statuses := AllRunStatuses()
		if len(statuses) != 12 {
			t.Fatalf("AllRunStatuses count: want 12, got %d", len(statuses))
		}
		for _, s := range statuses {
			if !s.Valid() {
				t.Errorf("RunStatus %q should be valid", s)
			}
		}
		if RunStatus("mystery").Valid() {
			t.Error("unknown RunStatus should not be valid")
		}
		if StatusPending.IsTerminal() || StatusDispatched.IsTerminal() || StatusRunning.IsTerminal() {
			t.Error("non-terminal statuses reported as terminal")
		}
		for _, term := range []RunStatus{StatusDone, StatusFailed, StatusCancelled, StatusSkipped, StatusSkippedLate, StatusNoChanges, StatusCoalesced} {
			if !term.IsTerminal() {
				t.Errorf("terminal status %q reported non-terminal", term)
			}
		}

		// Routine.Clone and RoutineRun.Clone isolate slices and pointer fields.
		runID := "01J0RUN0000000000000000001"
		origRun := RoutineRun{FireID: "abc", RunID: &runID}
		clonedRun := origRun.Clone()
		*clonedRun.RunID = "mutated"
		if *origRun.RunID != "01J0RUN0000000000000000001" {
			t.Fatalf("RoutineRun.Clone aliased RunID pointer")
		}

		origRoutine := Routine{
			ID:       testRoutineID,
			Model:    json.RawMessage(`{"provider":"hugo"}`),
			Triggers: []Trigger{{ID: testTriggerID, RoutineID: testRoutineID, Kind: TriggerWatch, Spec: json.RawMessage(`{"interval":"5m"}`)}},
		}
		if err := origRoutine.Validate(); err != nil {
			t.Fatalf("valid Routine failed Validate: %v", err)
		}
		clonedRoutine := origRoutine.Clone()
		clonedRoutine.Model[0] = 'X'
		clonedRoutine.Triggers[0].Spec[0] = 'Y'
		if origRoutine.Model[0] == 'X' || origRoutine.Triggers[0].Spec[0] == 'Y' {
			t.Fatalf("Routine.Clone aliased raw JSON slices")
		}
	})

	t.Run("TenantIsolationAndInputValidation", func(t *testing.T) {
		claimer := newTestClaimer()
		var dispatched int
		dispatcher := DispatchFunc(func(_ context.Context, _ Claim) error {
			dispatched++
			return nil
		})
		validReq := Request{
			Routine:     Routine{ID: testRoutineID, BotID: testBotAtlas},
			Trigger:     Trigger{ID: testTriggerID, RoutineID: testRoutineID, Kind: TriggerSchedule},
			ScheduledAt: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC),
		}

		// Missing account fails closed with ErrMissingAccount.
		if _, err := Fire(context.Background(), claimer, dispatcher, validReq); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("missing account: want ErrMissingAccount, got %v", err)
		}

		// Cross-tenant routine/trigger account mismatch returns ErrConflict.
		acmeCtx := ports.WithAccount(context.Background(), testAcctAcme)
		crossRoutine := validReq
		crossRoutine.Routine.AccountID = testAcctGlobex
		if _, err := Fire(acmeCtx, claimer, dispatcher, crossRoutine); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("cross-tenant routine: want ErrConflict, got %v", err)
		}
		crossTrigger := validReq
		crossTrigger.Trigger.AccountID = testAcctGlobex
		if _, err := Fire(acmeCtx, claimer, dispatcher, crossTrigger); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("cross-tenant trigger: want ErrConflict, got %v", err)
		}

		// Invalid inputs never claim or dispatch.
		invalidCases := []struct {
			name string
			req  Request
		}{
			{"empty routine id", Request{Routine: Routine{}, Trigger: Trigger{ID: testTriggerID}}},
			{"pipe in routine id", Request{Routine: Routine{ID: "r|1"}, Trigger: Trigger{ID: testTriggerID}}},
			{"empty trigger id", Request{Routine: Routine{ID: testRoutineID}, Trigger: Trigger{}}},
			{"pipe in trigger id", Request{Routine: Routine{ID: testRoutineID}, Trigger: Trigger{ID: "t|1"}}},
			{"mismatched trigger routine_id", Request{Routine: Routine{ID: testRoutineID}, Trigger: Trigger{ID: testTriggerID, RoutineID: testRoutineID2}}},
			{"invalid trigger kind", Request{Routine: Routine{ID: testRoutineID}, Trigger: Trigger{ID: testTriggerID, Kind: TriggerKind("bogus")}}},
			{"invalid initial status", Request{Routine: Routine{ID: testRoutineID}, Trigger: Trigger{ID: testTriggerID}, InitialStatus: RunStatus("bogus")}},
			{"invalid model json", Request{Routine: Routine{ID: testRoutineID, Model: json.RawMessage(`{bad`)}, Trigger: Trigger{ID: testTriggerID}}},
			{"invalid trigger spec json", Request{Routine: Routine{ID: testRoutineID}, Trigger: Trigger{ID: testTriggerID, Spec: json.RawMessage(`{bad`)}}},
		}
		for _, tc := range invalidCases {
			if _, err := Fire(acmeCtx, claimer, dispatcher, tc.req); !errors.Is(err, ports.ErrInvalidInput) {
				t.Errorf("%s: want ErrInvalidInput, got %v", tc.name, err)
			}
		}

		if _, err := New(nil, dispatcher); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("nil claimer: want ErrInvalidInput, got %v", err)
		}
		if _, err := New(claimer, nil); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("nil dispatcher: want ErrInvalidInput, got %v", err)
		}
		if _, err := New(claimer, DispatchFunc(nil)); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("typed-nil DispatchFunc: want ErrInvalidInput, got %v", err)
		}
		if err := DispatchFunc(nil).Dispatch(acmeCtx, Claim{}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("direct nil DispatchFunc.Dispatch: want ErrInvalidInput, got %v", err)
		}
		if _, err := New(claimer, dispatcher, WithInitialStatus(RunStatus("bad"))); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("bad default status: want ErrInvalidInput, got %v", err)
		}
		crossNestedRoutine := Routine{
			ID:        testRoutineID,
			AccountID: testAcctAcme,
			Triggers:  []Trigger{{ID: testTriggerID, AccountID: testAcctGlobex, RoutineID: testRoutineID, Kind: TriggerSchedule}},
		}
		if err := crossNestedRoutine.Validate(); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("cross-account nested trigger: want ErrConflict, got %v", err)
		}
		var nilFirer *Firer
		if _, err := nilFirer.Fire(acmeCtx, validReq); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("nil firer: want ErrInvalidInput, got %v", err)
		}

		// Cancelled context fails before claim/dispatch.
		canceledCtx, cancel := context.WithCancel(acmeCtx)
		cancel()
		if _, err := Fire(canceledCtx, claimer, dispatcher, validReq); !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled ctx: want context.Canceled, got %v", err)
		}

		if dispatched != 0 {
			t.Fatalf("invalid calls must never dispatch: got %d", dispatched)
		}

		// Distinct accounts are isolated.
		globexCtx := ports.WithAccount(context.Background(), testAcctGlobex)
		if res, err := Fire(acmeCtx, claimer, dispatcher, validReq); err != nil || !res.Dispatched {
			t.Fatalf("acme fire failed: res=%+v err=%v", res, err)
		}
		if res, err := Fire(globexCtx, claimer, dispatcher, validReq); err != nil || !res.Dispatched {
			t.Fatalf("globex fire failed: res=%+v err=%v", res, err)
		}
		if dispatched != 2 {
			t.Fatalf("tenant-isolated dispatches: want 2, got %d", dispatched)
		}
	})

	t.Run("ClaimErrorDispatchErrorAndStructuredLogsWithoutSecrets", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		clock := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))

		secretInstruction := "SUPER_SECRET_INSTRUCTION_BODY_NEVER_LOG"
		secretSpec := `{"webhook_token":"SECRET_TOKEN_VALUE_NEVER_LOG"}`
		secretEventID := "SENSITIVE_EVENT_ID_NEVER_LOG"

		req := Request{
			Routine: Routine{
				ID:          testRoutineID,
				AccountID:   testAcctAcme,
				BotID:       testBotAtlas,
				Instruction: secretInstruction,
			},
			Trigger: Trigger{
				ID:        testWebhookTrig,
				AccountID: testAcctAcme,
				RoutineID: testRoutineID,
				Kind:      TriggerWebhook,
				Spec:      json.RawMessage(secretSpec),
			},
			EventID:  secretEventID,
			RunID:    "01J0RUN0000000000000000099",
			DeviceID: "01J0DEV0000000000000000001",
		}

		// 1. ClaimFire error prevents dispatch.
		claimSentinel := errors.New("db unavailable")
		failingClaimer := claimerFunc(func(_ context.Context, _ RoutineRun) (bool, error) {
			return false, claimSentinel
		})
		dispatchCalled := false
		res, err := Fire(ctx, failingClaimer, DispatchFunc(func(_ context.Context, _ Claim) error {
			dispatchCalled = true
			return nil
		}), req, WithClock(clock), WithLogger(logger))
		if !errors.Is(err, claimSentinel) {
			t.Fatalf("claim error: want sentinel, got %v", err)
		}
		if res.Claimed || res.Dispatched || dispatchCalled {
			t.Fatalf("claim error must not claim or dispatch: res=%+v called=%v", res, dispatchCalled)
		}

		// 2. Dispatch error preserves Claimed=true and Dispatched=false.
		claimer := newTestClaimer()
		dispatchSentinel := errors.New("lease holder unreachable")
		res, err = Fire(ctx, claimer, DispatchFunc(func(_ context.Context, _ Claim) error {
			return dispatchSentinel
		}), req, WithClock(clock), WithLogger(logger))
		if !errors.Is(err, dispatchSentinel) {
			t.Fatalf("dispatch error: want sentinel, got %v", err)
		}
		if !res.Claimed || res.Dispatched {
			t.Fatalf("dispatch error: want Claimed=true Dispatched=false, got %+v", res)
		}
		// Zero ScheduledAt falls back to clock.Now().UTC().
		if !res.Run.ScheduledAt.Equal(clock.Now().UTC()) {
			t.Fatalf("zero ScheduledAt fallback: want %s, got %s", clock.Now().UTC(), res.Run.ScheduledAt)
		}

		// 3. Verify structured log lines contain required fields and zero secrets.
		rawLogs := logBuf.String()
		for _, forbidden := range []string{secretInstruction, "SECRET_TOKEN_VALUE_NEVER_LOG", secretEventID} {
			if strings.Contains(rawLogs, forbidden) {
				t.Fatalf("log leaked forbidden content %q:\n%s", forbidden, rawLogs)
			}
		}
		lines := strings.Split(strings.TrimSpace(rawLogs), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected 2 log records, got %d:\n%s", len(lines), rawLogs)
		}
		expectedOutcomes := []string{"claim_error", "dispatch_error"}
		for i, line := range lines {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("parse log line %d: %v", i, err)
			}
			if rec["msg"] != "rtn.rtn_fire" {
				t.Errorf("line %d msg: want rtn.rtn_fire, got %v", i, rec["msg"])
			}
			if rec["account_id"] != testAcctAcme {
				t.Errorf("line %d account_id: want %s, got %v", i, testAcctAcme, rec["account_id"])
			}
			if rec["bot_id"] != testBotAtlas {
				t.Errorf("line %d bot_id: want %s, got %v", i, testBotAtlas, rec["bot_id"])
			}
			if rec["run_id"] != "01J0RUN0000000000000000099" {
				t.Errorf("line %d run_id: want 01J0RUN0000000000000000099, got %v", i, rec["run_id"])
			}
			if rec["outcome"] != expectedOutcomes[i] {
				t.Errorf("line %d outcome: want %s, got %v", i, expectedOutcomes[i], rec["outcome"])
			}
		}
	})

	t.Run("AdaptClaimerBridgesConcreteStoreTypes", func(t *testing.T) {
		type storeRow struct {
			FireID    string
			AccountID string
			RoutineID string
		}
		inner := fakes.NewMemoryFireClaimer[storeRow](func(r storeRow) string { return r.FireID })
		adapted := AdaptClaimer(inner, func(r RoutineRun) storeRow {
			return storeRow{
				FireID:    r.FireID,
				AccountID: r.AccountID,
				RoutineID: r.RoutineID,
			}
		})

		ctx := ports.WithAccount(context.Background(), testAcctAcme)
		var dispatches int
		dispatcher := DispatchFunc(func(_ context.Context, _ Claim) error {
			dispatches++
			return nil
		})
		req := Request{
			Routine:     Routine{ID: testRoutineID, BotID: testBotAtlas},
			Trigger:     Trigger{ID: testTriggerID, Kind: TriggerOnce},
			ScheduledAt: time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC),
		}

		res1, err := Fire(ctx, adapted, dispatcher, req)
		if err != nil || !res1.Claimed || !res1.Dispatched {
			t.Fatalf("adapted first fire: res=%+v err=%v", res1, err)
		}
		res2, err := Fire(ctx, adapted, dispatcher, req)
		if err != nil || res2.Claimed || res2.Dispatched {
			t.Fatalf("adapted duplicate fire: res=%+v err=%v", res2, err)
		}
		if dispatches != 1 || inner.Count(testAcctAcme) != 1 {
			t.Fatalf("adapted counts: dispatches=%d stored=%d", dispatches, inner.Count(testAcctAcme))
		}

		// Nil adapter fails safely with ErrInvalidInput.
		badAdapter := AdaptClaimer[storeRow](nil, nil)
		if _, err := badAdapter.ClaimFire(ctx, RoutineRun{FireID: "x"}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("nil AdaptClaimer: want ErrInvalidInput, got %v", err)
		}
	})
}

type claimerFunc func(ctx context.Context, run RoutineRun) (bool, error)

func (f claimerFunc) ClaimFire(ctx context.Context, run RoutineRun) (bool, error) {
	return f(ctx, run)
}
