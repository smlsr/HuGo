package conformance_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

// TestAC3_FakeDriverPassesConformanceSuite verifies that both the built-in fake Driver
// and a YAML-loaded fake Driver satisfy the full engine conformance suite.
func TestAC3_FakeDriverPassesConformanceSuite(t *testing.T) {
	t.Run("BuiltinCatalog", func(t *testing.T) {
		conformance.Run(t, conformance.Config{
			Driver:       fake.New(),
			CancelDriver: fake.New(fake.WithChunkDelay(10 * time.Millisecond)),
		})
	})

	t.Run("YAMLCatalog", func(t *testing.T) {
		yamlDir := filepath.Join("..", "fake", "testdata")
		drv, err := fake.NewFromDir(yamlDir)
		if err != nil {
			t.Fatalf("NewFromDir(%s): %v", yamlDir, err)
		}
		cancelDrv, err := fake.NewFromDir(yamlDir, fake.WithChunkDelay(10*time.Millisecond))
		if err != nil {
			t.Fatalf("NewFromDir cancel driver: %v", err)
		}
		conformance.Run(t, conformance.Config{
			Driver:       drv,
			CancelDriver: cancelDrv,
		})
	})
}
