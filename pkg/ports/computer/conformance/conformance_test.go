package conformance_test

import (
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/computer/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/computer/fake"
)

// TestAC1_FakeProviderConformanceSuite verifies AC-1:
// Given the fake provider, when the conformance suite runs, then every lifecycle step passes.
func TestAC1_FakeProviderConformanceSuite(t *testing.T) {
	t.Run("stop_and_start_provider", func(t *testing.T) {
		clk := fake.NewClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
		prov := fake.NewProvider(
			fake.WithClock(clk),
			fake.WithIdleTimeout(15*time.Minute),
		)
		conformance.Run(t, conformance.Suite{
			Provider: prov,
			Dial:     prov.Dial,
		})
	})

	t.Run("pause_capable_provider", func(t *testing.T) {
		clk := fake.NewClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
		prov := fake.NewProvider(
			fake.WithClock(clk),
			fake.WithCapabilities(ports.Capabilities{
				Pause:             true,
				PersistentDisk:    true,
				BillsWhileRunning: true,
				Desktop:           true,
			}),
		)
		conformance.Run(t, conformance.Suite{
			Provider: prov,
			Dial:     prov.Dial,
		})
	})
}
