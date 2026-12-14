package meter_test

import (
	"testing"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func TestCR037_CalculateCost_JevDecisionDip(t *testing.T) {
	price := &ports.PriceEntry{
		Model:               "jev-decision-dip",
		SKUKind:             ports.UsageKindRouter,
		UnitKind:            ports.UsageUnitExecution,
		UnitPriceMicros:     500,     // $0.50 / 1,000 dips
		InputPerMTokMicros:  100_000, // $0.10 / 1M classifier input tokens
		OutputPerMTokMicros: 400_000, // $0.40 / 1M classifier output tokens
		MarkupBPS:           0,
	}

	t.Run("per_dip_fee_plus_classifier_tokens", func(t *testing.T) {
		rec := ports.UsageRecord{
			Kind:     ports.UsageKindRouter,
			SKU:      "jev-decision-dip",
			HostedBy: ports.HostedByHugoCloud,
			Quantity: 1,
			UnitKind: ports.UsageUnitExecution,
			Tokens: ports.TokenCounts{
				InputTokens:  200, // 200 * 100_000 / 1_000_000 = 20 micros
				OutputTokens: 50,  // 50 * 400_000 / 1_000_000 = 20 micros
			},
		}
		got, err := meter.CalculateCost(rec, price, 0)
		if err != nil {
			t.Fatalf("CalculateCost: %v", err)
		}
		// 500 flat dip fee + 20 input + 20 output = 540 micros.
		if got.ProviderCostMicros != 540 {
			t.Fatalf("ProviderCostMicros = %d, want 540", got.ProviderCostMicros)
		}
		if got.BilledCostMicros != 540 {
			t.Fatalf("BilledCostMicros = %d, want 540", got.BilledCostMicros)
		}
	})

	t.Run("per_dip_fee_only_when_classifier_tokens_disabled", func(t *testing.T) {
		rec := ports.UsageRecord{
			Kind:     ports.UsageKindRouter,
			SKU:      "jev-decision-dip",
			HostedBy: ports.HostedByHugoCloud,
			Quantity: 1,
			UnitKind: ports.UsageUnitExecution,
		}
		got, err := meter.CalculateCost(rec, price, 0)
		if err != nil {
			t.Fatalf("CalculateCost: %v", err)
		}
		if got.ProviderCostMicros != 500 || got.BilledCostMicros != 500 {
			t.Fatalf("cost = %+v, want provider=500 billed=500", got)
		}
	})

	t.Run("byok_completion_never_zeroes_hugo_cloud_dip", func(t *testing.T) {
		rec := ports.UsageRecord{
			Kind:     ports.UsageKindRouter,
			SKU:      "jev-decision-dip",
			HostedBy: ports.HostedByHugoCloud,
			Quantity: 1,
			UnitKind: ports.UsageUnitExecution,
			Tokens: ports.TokenCounts{
				InputTokens:  100,
				OutputTokens: 25,
			},
			Tags: map[string]string{
				"usage_kind":                "jev_dip",
				"resolved_key_tier":         "team_byok",
				"completion_billing_source": "tenant_byok",
			},
		}
		got, err := meter.CalculateCost(rec, price, 0)
		if err != nil {
			t.Fatalf("CalculateCost: %v", err)
		}
		// 500 + 10 + 10 = 520 micros billed to HuGo Cloud despite BYOK completion.
		if got.BilledCostMicros != 520 {
			t.Fatalf("BilledCostMicros = %d, want 520", got.BilledCostMicros)
		}
	})
}
