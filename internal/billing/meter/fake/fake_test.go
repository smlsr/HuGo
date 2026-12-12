package fake_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/billing/meter/conformance"
	"github.com/hugo-ai/hugo/internal/billing/meter/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestMemoryMeterConformance(t *testing.T) {
	fixed := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	conformance.RunMeterSuite(t, func(t *testing.T) conformance.Harness {
		m := fake.NewMemoryMeter(fake.WithClock(fakes.NewFakeClock(fixed)))
		return conformance.Harness{
			Meter:   m,
			Catalog: m,
			Budgets: m.Budgets(),
			SeedBalance: func(t *testing.T, accountID string, balanceMicros, reservedMicros int64) {
				m.SetBalance(accountID, balanceMicros, reservedMicros)
			},
			ReadBalance: func(t *testing.T, accountID string) (int64, int64) {
				bal, res, _ := m.Balance(accountID)
				return bal, res
			},
			Now: func() time.Time { return fixed },
		}
	})
}

func TestLoadPriceListFixture(t *testing.T) {
	fixturePath := filepath.Join("..", "..", "..", "..", "fixtures", "data", "billing", "price_list.json")
	prices, err := fake.LoadPriceListFile(fixturePath)
	if err != nil {
		t.Fatalf("LoadPriceListFile: %v", err)
	}
	if len(prices) < 10 {
		t.Fatalf("expected >= 10 fixture price entries, got %d", len(prices))
	}
	for _, p := range prices {
		if err := p.Validate(); err != nil {
			t.Fatalf("invalid fixture price %q: %v", p.Model, err)
		}
	}
}
