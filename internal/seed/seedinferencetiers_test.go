package seed_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugo-ai/hugo/internal/seed"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
)

func TestCR031_InferenceTiersSeedManifest_ValidAndIdempotent(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedOpsSQLite(t)

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	rep1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if rep1.TotalRecords != seedOpsFullTotal {
		t.Fatalf("Run #1 TotalRecords=%d want %d", rep1.TotalRecords, seedOpsFullTotal)
	}

	// Second run must be strictly idempotent (zero rows changed).
	rep2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if rep2.RowsChanged != 0 {
		t.Fatalf("Run #2 RowsChanged=%d want 0 (idempotent)", rep2.RowsChanged)
	}

	// Verify seeded rows through the inferencetiers store.
	ts, err := tiersstore.New(tiersstore.DialectSQLite, store.DB())
	if err != nil {
		t.Fatalf("tiersstore.New: %v", err)
	}
	pol, found, err := ts.GetTeamPolicy(ctx, seedCoreAcmeID)
	if err != nil || !found {
		t.Fatalf("GetTeamPolicy(acme): found=%v err=%v", found, err)
	}
	if !pol.TeamTokenEnabled || !pol.TeamByokEnabled || pol.MonthlyBudgetMicros != 250_000_000 {
		t.Fatalf("unexpected acme team policy: %+v", pol)
	}
	if !tiersstore.ModelMatchesAllowlist("hugo/fast", nil, pol.EnabledModels) {
		t.Fatalf("expected hugo/fast enabled in acme seed policy: %+v", pol.EnabledModels)
	}
	if tiersstore.ModelMatchesAllowlist("gpt-5", nil, pol.EnabledModels) {
		t.Fatalf("expected gpt-5 disabled in acme seed policy for allowlist tests: %+v", pol.EnabledModels)
	}

	tKeys, err := ts.ListTeamByokKeys(ctx, seedCoreAcmeID)
	if err != nil || len(tKeys) != 1 {
		t.Fatalf("ListTeamByokKeys(acme): len=%d err=%v", len(tKeys), err)
	}
	if tKeys[0].Provider != "openai" || tKeys[0].Status != tiersstore.StatusActive {
		t.Fatalf("unexpected acme team byok key: %+v", tKeys[0])
	}

	ownerModels, err := ts.ListUserByokModels(ctx, seedCoreAcmeID, seedOpsOwnerAcmeID)
	if err != nil || len(ownerModels) != 1 {
		t.Fatalf("ListUserByokModels(owner@acme): len=%d err=%v", len(ownerModels), err)
	}
	if ownerModels[0].ModelRef != "personal_byok:anthropic/claude-sonnet-4-6" {
		t.Fatalf("unexpected owner personal model_ref: %+v", ownerModels[0])
	}
}
