package ports_test

import (
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestBillingMeterEnumsAndValidation(t *testing.T) {
	for _, k := range []ports.UsageKind{
		ports.UsageKindLLM, ports.UsageKindRouter, ports.UsageKindEmbedding,
		ports.UsageKindMultimodal, ports.UsageKindComputer, ports.UsageKindBrowser,
		ports.UsageKindMCP, ports.UsageKindRoutine, ports.UsageKindStorage,
	} {
		if !k.Valid() {
			t.Errorf("UsageKind(%q).Valid() = false, want true", k)
		}
	}
	if ports.UsageKind("unknown").Valid() {
		t.Errorf("unknown UsageKind reported valid")
	}

	for _, c := range []ports.CallKind{
		ports.CallKindTurn, ports.CallKindRouter, ports.CallKindAutoReview,
		ports.CallKindComputerMode, ports.CallKindUpkeep, ports.CallKindCompaction,
		ports.CallKindSubagent, ports.CallKindResource,
	} {
		if !c.Valid() {
			t.Errorf("CallKind(%q).Valid() = false, want true", c)
		}
	}
	if ports.CallKind("bogus").Valid() {
		t.Errorf("bogus CallKind reported valid")
	}

	if !ports.HostedByHugoCloud.IsCloudBilled() {
		t.Errorf("HostedByHugoCloud.IsCloudBilled() = false, want true")
	}
	for _, h := range []ports.HostedBy{ports.HostedByBYOK, ports.HostedByLocal, ports.HostedByPlatformIncluded} {
		if !h.Valid() {
			t.Errorf("HostedBy(%q).Valid() = false, want true", h)
		}
		if h.IsCloudBilled() {
			t.Errorf("HostedBy(%q).IsCloudBilled() = true, want false", h)
		}
	}

	rec := ports.UsageRecord{
		Kind:     ports.UsageKindLLM,
		CallKind: ports.CallKindTurn,
		HostedBy: ports.HostedByHugoCloud,
		Outcome:  ports.UsageOutcomeOK,
		UnitKind: ports.UsageUnitToken,
	}
	if err := rec.Validate(); err != nil {
		t.Fatalf("valid UsageRecord rejected: %v", err)
	}

	badRec := rec
	badRec.Tokens.CacheReadTokens = -5
	if err := badRec.Validate(); !errors.Is(err, ports.ErrInvalidInput) {
		t.Errorf("negative token count err = %v, want ErrInvalidInput", err)
	}

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	end := now.Add(time.Hour)
	pe := ports.PriceEntry{
		Model:              "gpt-5",
		SKUKind:            ports.UsageKindLLM,
		UnitKind:           ports.UsageUnitToken,
		InputPerMTokMicros: 2_500_000,
		EffectiveFrom:      now.Add(-time.Hour),
		EffectiveTo:        &end,
		Enabled:            true,
	}
	if err := pe.Validate(); err != nil {
		t.Fatalf("valid PriceEntry rejected: %v", err)
	}
	if !pe.ActiveAt(now) {
		t.Errorf("PriceEntry.ActiveAt(now) = false, want true")
	}
	if pe.ActiveAt(end) {
		t.Errorf("PriceEntry.ActiveAt(effective_to) = true, want false (half-open window)")
	}

	if err := (ports.UsageBudget{MonthlyLimitMicros: 1000, AlertThresholdPct: 80}).Validate(); err != nil {
		t.Fatalf("valid UsageBudget rejected: %v", err)
	}
	if err := (ports.UsageBudget{MonthlyLimitMicros: 1000, AlertThresholdPct: 0}).Validate(); !errors.Is(err, ports.ErrInvalidInput) {
		t.Errorf("threshold 0 err = %v, want ErrInvalidInput", err)
	}
}
