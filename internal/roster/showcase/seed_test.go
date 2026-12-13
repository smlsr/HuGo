package showcase_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/internal/roster/showcase"
)

// TestAC7_SeedManifestMatchesCatalog keeps seed/manifests/290-showcase-routines.yaml
// byte-identical to the catalog: every template routine, trigger and DAG step
// is seeded disabled on an existing acme bot with the offline fake engine and
// no unbound `{{...}}` references.
func TestAC7_SeedManifestMatchesCatalog(t *testing.T) {
	cat, err := showcase.Default()
	if err != nil {
		t.Fatalf("Default: %v", err)
	}
	integrations, err := intcatalog.New()
	if err != nil {
		t.Fatalf("integration catalog: %v", err)
	}
	got, err := showcase.SeedManifest(context.Background(), cat, integrations, showcase.AcmeSeedTarget)
	if err != nil {
		t.Fatalf("SeedManifest: %v", err)
	}
	again, err := showcase.SeedManifest(context.Background(), cat, integrations, showcase.AcmeSeedTarget)
	if err != nil || !bytes.Equal(got, again) {
		t.Fatalf("SeedManifest is not deterministic (err=%v)", err)
	}

	path := filepath.Join(repoRoot(t), "seed", "manifests", showcase.SeedFile)
	if os.Getenv("HUGO_UPDATE_SEED") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(onDisk, got) {
		t.Fatalf("%s is out of date; regenerate with HUGO_UPDATE_SEED=1 go test ./internal/roster/showcase -run TestAC7_SeedManifestMatchesCatalog", showcase.SeedFile)
	}
	if strings.Contains(string(got), "{{") {
		t.Fatalf("seed manifest contains an unbound template reference")
	}

	var doc struct {
		Sections []struct {
			Entity  string           `yaml:"entity"`
			Records []map[string]any `yaml:"records"`
		} `yaml:"sections"`
	}
	if err := yaml.Unmarshal(got, &doc); err != nil {
		t.Fatalf("parse seed manifest: %v", err)
	}
	counts := map[string]int{}
	wantRoutines, wantSteps := 0, 0
	for _, m := range cat.List("") {
		wantRoutines += len(m.Routines)
		for _, r := range m.Routines {
			wantSteps += len(r.Steps)
		}
	}
	allowedBots := map[string]bool{}
	for _, id := range showcase.AcmeSeedTarget.BotByRealm {
		allowedBots[id] = true
	}
	for _, sec := range doc.Sections {
		counts[sec.Entity] = len(sec.Records)
		if sec.Entity != "routines" {
			continue
		}
		for _, rec := range sec.Records {
			if rec["enabled"] != false {
				t.Errorf("seeded routine %v is enabled", rec["name"])
			}
			model, _ := rec["model"].(map[string]any)
			if model["engine"] != "fake" {
				t.Errorf("seeded routine %v uses engine %v, want fake", rec["name"], model["engine"])
			}
			if !allowedBots[rec["bot_id"].(string)] {
				t.Errorf("seeded routine %v attaches to unknown bot %v", rec["name"], rec["bot_id"])
			}
		}
	}
	if counts["routines"] != wantRoutines || counts["routine_steps"] != wantSteps || counts["routine_triggers"] < wantRoutines {
		t.Fatalf("seed counts = %v, want routines=%d steps=%d triggers>=%d", counts, wantRoutines, wantSteps, wantRoutines)
	}
}
