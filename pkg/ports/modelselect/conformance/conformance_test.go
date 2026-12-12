package conformance_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

// TestAC2_ConformanceSuitesPassOnInMemoryFakes verifies AC2:
// pkg/ports/modelselect/conformance runs cleanly against pkg/ports/modelselect/fake
// for ModelProfileRepo, AccountModelPolicyRepo, StagedPromptStore,
// SelectionReceiptRepo, and ModelSelector.
func TestAC2_ConformanceSuitesPassOnInMemoryFakes(t *testing.T) {
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	conformance.RunAll(t, conformance.Factory{
		NewProfileRepo: func(t *testing.T) conformance.ProfileRepoFixture {
			clk := fakes.NewFakeClock(start)
			policies := fake.NewAccountModelPolicyRepo(clk)
			profiles := fake.NewModelProfileRepo(clk, fake.WithProfileLockChecker(policies))
			return conformance.ProfileRepoFixture{
				Profiles: profiles,
				Policies: policies,
			}
		},
		NewPolicyRepo: func(t *testing.T) modelselect.AccountModelPolicyRepo {
			return fake.NewAccountModelPolicyRepo(fakes.NewFakeClock(start))
		},
		NewStageStore: func(t *testing.T) conformance.StagedPromptStoreFixture {
			clk := fakes.NewFakeClock(start)
			return conformance.StagedPromptStoreFixture{
				Store:    fake.NewStagedPromptStore(clk),
				Advance:  func(d time.Duration) { clk.Advance(d) },
				MaxBytes: modelselect.DefaultStageMaxBytes,
			}
		},
		NewReceiptRepo: func(t *testing.T) modelselect.SelectionReceiptRepo {
			return fake.NewSelectionReceiptRepo(fakes.NewFakeClock(start))
		},
		NewSelector: func(t *testing.T) conformance.SelectorFixture {
			clk := fakes.NewFakeClock(start)
			policies := fake.NewAccountModelPolicyRepo(clk)
			profiles := fake.NewModelProfileRepo(clk, fake.WithProfileLockChecker(policies))
			stage := fake.NewStagedPromptStore(clk)
			receipts := fake.NewSelectionReceiptRepo(clk)
			selector := fake.NewModelSelector(profiles, policies, stage, receipts, clk)
			return conformance.SelectorFixture{
				Selector: selector,
				Profiles: profiles,
				Policies: policies,
				Stage:    stage,
				Receipts: receipts,
				Advance:  func(d time.Duration) { clk.Advance(d) },
			}
		},
	})
}

// TestAC3_StagedPromptStoreAtomicConsumeTTLExpiryIsolationAndEvict verifies AC3:
// StagedPromptStore conformance verifies atomic single-use Consume, deterministic
// TTL expiration via ports.Clock, cross-tenant/cross-actor rejection, and explicit Evict.
func TestAC3_StagedPromptStoreAtomicConsumeTTLExpiryIsolationAndEvict(t *testing.T) {
	start := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	conformance.RunStagedPromptStoreSuite(t, func(t *testing.T) conformance.StagedPromptStoreFixture {
		clk := fakes.NewFakeClock(start)
		return conformance.StagedPromptStoreFixture{
			Store:    fake.NewStagedPromptStore(clk, fake.WithStageMaxBytes(4096)),
			Advance:  func(d time.Duration) { clk.Advance(d) },
			MaxBytes: 4096,
		}
	})
}

// TestAC4_AccountModelPolicyStrictestWinsIntersection verifies AC4:
// AccountModelPolicyRepo conformance verifies strictest-wins ResolveEffectivePolicy
// intersection across account default, role override, and bot override.
func TestAC4_AccountModelPolicyStrictestWinsIntersection(t *testing.T) {
	start := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	conformance.RunAccountModelPolicyRepoSuite(t, func(t *testing.T) modelselect.AccountModelPolicyRepo {
		return fake.NewAccountModelPolicyRepo(fakes.NewFakeClock(start))
	})

	// Additional four-layer check (account + role + bot + bot+role override) with overlapping globs.
	repo := fake.NewAccountModelPolicyRepo(fakes.NewFakeClock(start))
	ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

	layers := []modelselect.AccountModelPolicy{
		{
			ID:                     "pol-acct",
			LockMode:               modelselect.LockModeCurated,
			AllowedModes:           modelselect.AllSelectionModes(),
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			AllowedCloudModels:     []string{"cloud:google/gemini-*", "cloud:anthropic/*"},
			AllowedLocalProviders:  []string{"ollama", "anthropic"},
			MaxReasoningEffort:     modelselect.ReasoningEffortMax,
			MaxCostTier:            modelselect.CostTierUnlimited,
		},
		{
			ID:                     "pol-role",
			RoleName:               "member",
			LockMode:               modelselect.LockModeCurated,
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile, modelselect.SelectionModeManual},
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			AllowedCloudModels:     []string{"cloud:google/*-neon"},
			AllowedLocalProviders:  []string{"ollama"},
			MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
			MaxCostTier:            modelselect.CostTierFlagship,
		},
		{
			ID:                     "pol-bot",
			BotID:                  conformance.AcmeAtlasBotID,
			LockMode:               modelselect.LockModeCurated,
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile},
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			MaxReasoningEffort:     modelselect.ReasoningEffortMedium,
			MaxCostTier:            modelselect.CostTierStandard,
		},
		{
			ID:                     "pol-bot-role",
			BotID:                  conformance.AcmeAtlasBotID,
			RoleName:               "member",
			LockMode:               modelselect.LockModeCurated,
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile},
			AllowCustomProfileText: false,
			AllowLocalBYOK:         true,
			MaxReasoningEffort:     modelselect.ReasoningEffortLow,
			MaxCostTier:            modelselect.CostTierEconomy,
		},
	}
	for _, pol := range layers {
		if err := repo.Put(ctx, pol); err != nil {
			t.Fatalf("Put %s: %v", pol.ID, err)
		}
	}

	eff, err := repo.ResolveEffectivePolicy(ctx, conformance.AcmeAtlasBotID, "member")
	if err != nil {
		t.Fatalf("ResolveEffectivePolicy: %v", err)
	}
	if !eff.AllowsCloudModel("cloud:google/gemini-4-neon") {
		t.Fatal("overlapping globs cloud:google/gemini-* ∩ cloud:google/*-neon should allow cloud:google/gemini-4-neon")
	}
	if eff.AllowsCloudModel("cloud:google/gemini-2.5-flash") {
		t.Fatal("overlapping globs must reject cloud:google/gemini-2.5-flash")
	}
	if eff.AllowsCloudModel("cloud:anthropic/claude-opus-4-6") {
		t.Fatal("overlapping globs must reject cloud:anthropic/claude-opus-4-6")
	}
	if !eff.AllowsLocalProvider("ollama") || eff.AllowsLocalProvider("anthropic") {
		t.Fatalf("local provider intersection failed: ollama=%v anthropic=%v", eff.AllowsLocalProvider("ollama"), eff.AllowsLocalProvider("anthropic"))
	}
	if eff.AllowCustomProfileText || eff.MaxReasoningEffort != modelselect.ReasoningEffortLow || eff.MaxCostTier != modelselect.CostTierEconomy {
		t.Fatalf("four-layer strictest-wins mismatch: %+v", eff)
	}
	if len(eff.AppliedPolicyIDs) != 4 {
		t.Fatalf("expected 4 applied policies, got %v", eff.AppliedPolicyIDs)
	}

	// Verify deleting the bot+role override relaxes back to the bot+role layers cleanly.
	if err := repo.Delete(ctx, "pol-bot-role"); err != nil {
		t.Fatalf("Delete(pol-bot-role): %v", err)
	}
	eff2, err := repo.ResolveEffectivePolicy(ctx, conformance.AcmeAtlasBotID, "member")
	if err != nil {
		t.Fatalf("ResolveEffectivePolicy after delete: %v", err)
	}
	if !eff2.AllowCustomProfileText || eff2.MaxReasoningEffort != modelselect.ReasoningEffortMedium || eff2.MaxCostTier != modelselect.CostTierStandard {
		t.Fatalf("post-delete effective policy mismatch: %+v", eff2)
	}
	if err := repo.Delete(ctx, "pol-nonexistent"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Delete missing policy: want ErrNotFound, got %v", err)
	}
}
