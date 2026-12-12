// Package conformance provides reusable contract test suites that every
// implementation of pkg/ports/modelselect interfaces (in-memory fakes,
// GORM Postgres/SQLite stores, Redis KMS staging cache, and the fast
// classifier selector) must pass.
package conformance

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// AcmeAccountID is the primary test tenant matching docs/spec/SEED.md.
	AcmeAccountID = "01J0ACME000000000000000001"

	// GlobexAccountID is the secondary test tenant used to verify cross-tenant isolation.
	GlobexAccountID = "01J0GLBX000000000000000002"

	// AcmeOwnerUserID is the default owner persona in acme.
	AcmeOwnerUserID = "01J0USERACMEOWNER000000001"

	// AcmeMemberUserID is a second actor in acme used for same-tenant cross-actor isolation checks.
	AcmeMemberUserID = "01J0USERACMEMEMBER00000002"

	// AcmeAtlasBotID is the default bot in acme.
	AcmeAtlasBotID = "01J0BOTATLAS00000000000001"

	// AcmeOtherBotID is a secondary bot in acme for bot-scoped overrides and visibility checks.
	AcmeOtherBotID = "01J0BOTOTHER00000000000002"
)

// ProfileRepoFixture supplies a ModelProfileRepo under test and an optional
// linked AccountModelPolicyRepo to verify ErrProfileInUse on Delete.
type ProfileRepoFixture struct {
	Profiles modelselect.ModelProfileRepo
	Policies modelselect.AccountModelPolicyRepo
}

// StagedPromptStoreFixture supplies a StagedPromptStore under test together
// with a deterministic clock advance callback and configured byte cap.
type StagedPromptStoreFixture struct {
	Store    modelselect.StagedPromptStore
	Advance  func(d time.Duration)
	MaxBytes int
}

// SelectorFixture supplies a ModelSelector wired to its backing repos/store.
type SelectorFixture struct {
	Selector modelselect.ModelSelector
	Profiles modelselect.ModelProfileRepo
	Policies modelselect.AccountModelPolicyRepo
	Stage    modelselect.StagedPromptStore
	Receipts modelselect.SelectionReceiptRepo
	Advance  func(d time.Duration)
}

// Factory constructs fresh instances of all five modelselect ports for RunAll.
type Factory struct {
	NewProfileRepo func(t *testing.T) ProfileRepoFixture
	NewPolicyRepo  func(t *testing.T) modelselect.AccountModelPolicyRepo
	NewStageStore  func(t *testing.T) StagedPromptStoreFixture
	NewReceiptRepo func(t *testing.T) modelselect.SelectionReceiptRepo
	NewSelector    func(t *testing.T) SelectorFixture
}

// RunAll executes every conformance suite provided by f.
func RunAll(t *testing.T, f Factory) {
	t.Helper()
	if f.NewProfileRepo != nil {
		t.Run("ModelProfileRepo", func(t *testing.T) { RunModelProfileRepoSuite(t, f.NewProfileRepo) })
	}
	if f.NewPolicyRepo != nil {
		t.Run("AccountModelPolicyRepo", func(t *testing.T) { RunAccountModelPolicyRepoSuite(t, f.NewPolicyRepo) })
	}
	if f.NewStageStore != nil {
		t.Run("StagedPromptStore", func(t *testing.T) { RunStagedPromptStoreSuite(t, f.NewStageStore) })
	}
	if f.NewReceiptRepo != nil {
		t.Run("SelectionReceiptRepo", func(t *testing.T) { RunSelectionReceiptRepoSuite(t, f.NewReceiptRepo) })
	}
	if f.NewSelector != nil {
		t.Run("ModelSelector", func(t *testing.T) { RunModelSelectorSuite(t, f.NewSelector) })
	}
}

// RunModelProfileRepoSuite verifies CRUD, slug uniqueness, visibility scoping,
// validation, optimistic version CAS, tenant isolation, and locked-profile
// delete protection (ErrProfileInUse).
func RunModelProfileRepoSuite(t *testing.T, newFixture func(t *testing.T) ProfileRepoFixture) {
	t.Helper()

	t.Run("MissingAccountRejected", func(t *testing.T) {
		fx := newFixture(t)
		noAcct := context.Background()
		p := sampleAccountProfile("prof-1", "adaptive-neon")

		if err := fx.Profiles.Put(noAcct, p); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Put without account: want ErrMissingAccount, got %v", err)
		}
		if err := fx.Profiles.PutIfVersion(noAcct, p, 0); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("PutIfVersion without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := fx.Profiles.Get(noAcct, p.ID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Get without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := fx.Profiles.GetBySlug(noAcct, modelselect.ProfileScopeAccount, "", AcmeOwnerUserID, p.Slug); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("GetBySlug without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := fx.Profiles.List(noAcct, ports.ListOpts{}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("List without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := fx.Profiles.ListVisible(noAcct, AcmeOwnerUserID, AcmeAtlasBotID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("ListVisible without account: want ErrMissingAccount, got %v", err)
		}
		if err := fx.Profiles.Delete(noAcct, p.ID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Delete without account: want ErrMissingAccount, got %v", err)
		}
	})

	t.Run("CRUDVersionCASAndSlugUniqueness", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		p := sampleAccountProfile("prof-01", "adaptive-neon")
		if err := fx.Profiles.PutIfVersion(ctx, p, 1); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("PutIfVersion missing row base=1: want ErrConflict, got %v", err)
		}
		if err := fx.Profiles.PutIfVersion(ctx, p, 0); err != nil {
			t.Fatalf("PutIfVersion initial base=0: %v", err)
		}

		got, err := fx.Profiles.Get(ctx, p.ID)
		if err != nil {
			t.Fatalf("Get after PutIfVersion: %v", err)
		}
		if got.Version != 1 || got.AccountID != AcmeAccountID || got.Slug != "adaptive-neon" {
			t.Fatalf("Get mismatch: %+v", got)
		}

		bySlug, err := fx.Profiles.GetBySlug(ctx, modelselect.ProfileScopeAccount, "", AcmeOwnerUserID, "adaptive-neon")
		if err != nil || bySlug.ID != p.ID {
			t.Fatalf("GetBySlug: got=%+v err=%v", bySlug, err)
		}

		// Duplicate slug under a different profile ID must conflict.
		dupSlug := sampleAccountProfile("prof-02", "adaptive-neon")
		if err := fx.Profiles.PutIfVersion(ctx, dupSlug, 0); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("duplicate slug PutIfVersion: want ErrConflict, got %v", err)
		}

		// Stale baseVersion fails; matching baseVersion=1 succeeds.
		p.Instructions = "use NEON model adjusting thinking based on complexity v2"
		if err := fx.Profiles.PutIfVersion(ctx, p, 0); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("stale PutIfVersion base=0: want ErrConflict, got %v", err)
		}
		if err := fx.Profiles.PutIfVersion(ctx, p, 1); err != nil {
			t.Fatalf("matching PutIfVersion base=1: %v", err)
		}
		got, err = fx.Profiles.Get(ctx, p.ID)
		if err != nil || got.Version != 2 || got.Instructions != p.Instructions {
			t.Fatalf("Get after v2 update: got=%+v err=%v", got, err)
		}

		if err := fx.Profiles.Delete(ctx, p.ID); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		if _, err := fx.Profiles.Get(ctx, p.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Get after Delete: want ErrNotFound, got %v", err)
		}
	})

	t.Run("ValidationAndVisibilityScoping", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		// bot scope without bot_id rejected.
		badBot := sampleAccountProfile("prof-bad-bot", "bad-bot")
		badBot.Scope = modelselect.ProfileScopeBot
		badBot.BotID = ""
		if err := fx.Profiles.Put(ctx, badBot); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("bot scope without bot_id: want ErrInvalidInput, got %v", err)
		}

		// user scope with bot_id rejected.
		badUser := sampleAccountProfile("prof-bad-user", "bad-user")
		badUser.Scope = modelselect.ProfileScopeUser
		badUser.BotID = AcmeAtlasBotID
		if err := fx.Profiles.Put(ctx, badUser); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("user scope with bot_id: want ErrInvalidInput, got %v", err)
		}

		// >4000 rune instructions rejected.
		tooLong := sampleAccountProfile("prof-long", "too-long")
		tooLong.Instructions = strings.Repeat("a", modelselect.MaxProfileInstructionsLen+1)
		if err := fx.Profiles.Put(ctx, tooLong); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("overlong instructions: want ErrInvalidInput, got %v", err)
		}

		// Un-namespaced fallback_model_ref rejected.
		badFallback := sampleAccountProfile("prof-bad-ref", "bad-ref")
		badFallback.FallbackModelRef = "gemini-4-neon"
		if err := fx.Profiles.Put(ctx, badFallback); !errors.Is(err, modelselect.ErrInvalidModelRef) {
			t.Fatalf("invalid fallback_model_ref: want ErrInvalidModelRef, got %v", err)
		}

		// Visibility: account profile + atlas bot profile + owner user profile + member user profile + other bot profile.
		acctProf := sampleAccountProfile("p-1-acct", "acct-default")
		botProf := sampleAccountProfile("p-2-atlas", "atlas-coding")
		botProf.Scope = modelselect.ProfileScopeBot
		botProf.BotID = AcmeAtlasBotID
		otherBotProf := sampleAccountProfile("p-3-other-bot", "other-coding")
		otherBotProf.Scope = modelselect.ProfileScopeBot
		otherBotProf.BotID = AcmeOtherBotID
		ownerProf := sampleAccountProfile("p-4-owner", "my-profile")
		ownerProf.Scope = modelselect.ProfileScopeUser
		ownerProf.OwnerUserID = AcmeOwnerUserID
		memberProf := sampleAccountProfile("p-5-member", "my-profile") // same slug, distinct user!
		memberProf.Scope = modelselect.ProfileScopeUser
		memberProf.OwnerUserID = AcmeMemberUserID

		for _, prof := range []modelselect.ModelProfile{acctProf, botProf, otherBotProf, ownerProf, memberProf} {
			if err := fx.Profiles.Put(ctx, prof); err != nil {
				t.Fatalf("Put %s: %v", prof.ID, err)
			}
		}

		visible, err := fx.Profiles.ListVisible(ctx, AcmeOwnerUserID, AcmeAtlasBotID)
		if err != nil {
			t.Fatalf("ListVisible: %v", err)
		}
		if len(visible) != 3 {
			t.Fatalf("ListVisible count: want 3 (account + atlas + owner), got %d (%+v)", len(visible), visible)
		}
		wantIDs := []string{"p-1-acct", "p-2-atlas", "p-4-owner"}
		for i, w := range wantIDs {
			if visible[i].ID != w {
				t.Fatalf("ListVisible[%d] = %q, want %q", i, visible[i].ID, w)
			}
		}

		// Cursor pagination across all 5 active profiles.
		var seen []string
		cursor := ""
		for {
			page, listErr := fx.Profiles.List(ctx, ports.ListOpts{Cursor: cursor, Limit: 2})
			if listErr != nil {
				t.Fatalf("List: %v", listErr)
			}
			for _, it := range page.Items {
				seen = append(seen, it.ID)
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
		if len(seen) != 5 {
			t.Fatalf("paginated List count: want 5, got %d (%v)", len(seen), seen)
		}
	})

	t.Run("TenantIsolationAndProfileInUseProtection", func(t *testing.T) {
		fx := newFixture(t)
		acmeCtx := ports.WithAccount(context.Background(), AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), GlobexAccountID)

		p := sampleAccountProfile("prof-acme-only", "adaptive-neon")
		if err := fx.Profiles.Put(acmeCtx, p); err != nil {
			t.Fatalf("Put acme: %v", err)
		}

		if _, err := fx.Profiles.Get(globexCtx, p.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get: want ErrNotFound, got %v", err)
		}
		if _, err := fx.Profiles.GetBySlug(globexCtx, p.Scope, p.BotID, p.OwnerUserID, p.Slug); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant GetBySlug: want ErrNotFound, got %v", err)
		}
		if err := fx.Profiles.Delete(globexCtx, p.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Delete: want ErrNotFound, got %v", err)
		}
		page, err := fx.Profiles.List(globexCtx, ports.ListOpts{})
		if err != nil || len(page.Items) != 0 {
			t.Fatalf("cross-tenant List leaked items: page=%+v err=%v", page, err)
		}

		if fx.Policies != nil {
			lockPol := modelselect.AccountModelPolicy{
				ID:                     "pol-lock-acme",
				LockMode:               modelselect.LockModeProfileLocked,
				LockedProfileID:        p.ID,
				AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeProfile},
				AllowCustomProfileText: false,
				AllowLocalBYOK:         false,
				MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
				MaxCostTier:            modelselect.CostTierStandard,
			}
			if err := fx.Policies.Put(acmeCtx, lockPol); err != nil {
				t.Fatalf("Policies.Put(profile_locked): %v", err)
			}
			if err := fx.Profiles.Delete(acmeCtx, p.ID); !errors.Is(err, modelselect.ErrProfileInUse) {
				t.Fatalf("Delete locked profile: want ErrProfileInUse, got %v", err)
			}
			if err := fx.Policies.Delete(acmeCtx, lockPol.ID); err != nil {
				t.Fatalf("Policies.Delete: %v", err)
			}
			if err := fx.Profiles.Delete(acmeCtx, p.ID); err != nil {
				t.Fatalf("Delete unlocked profile: %v", err)
			}
		}
	})
}

// RunAccountModelPolicyRepoSuite verifies CRUD, optimistic version CAS, tenant
// isolation, validation, and strictest-wins ResolveEffectivePolicy intersection
// across account default, role override, bot override, and bot+role override (AC4).
func RunAccountModelPolicyRepoSuite(t *testing.T, newRepo func(t *testing.T) modelselect.AccountModelPolicyRepo) {
	t.Helper()

	t.Run("MissingAccountValidationAndCAS", func(t *testing.T) {
		repo := newRepo(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)

		if _, err := repo.ResolveEffectivePolicy(noAcct, "", ""); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("ResolveEffectivePolicy without account: want ErrMissingAccount, got %v", err)
		}

		// No rows yet -> unrestricted default.
		def, err := repo.ResolveEffectivePolicy(acmeCtx, AcmeAtlasBotID, "member")
		if err != nil {
			t.Fatalf("ResolveEffectivePolicy empty: %v", err)
		}
		if def.LockMode != modelselect.LockModeUnrestricted || !def.AllowLocalBYOK || !def.AllowCustomProfileText || len(def.AllowedModes) != 3 {
			t.Fatalf("default effective policy mismatch: %+v", def)
		}

		// Validation checks.
		badLocked := modelselect.AccountModelPolicy{
			ID:                 "pol-bad-lock",
			LockMode:           modelselect.LockModeProfileLocked,
			LockedProfileID:    "",
			MaxReasoningEffort: modelselect.ReasoningEffortHigh,
			MaxCostTier:        modelselect.CostTierStandard,
		}
		if err := repo.Put(acmeCtx, badLocked); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("profile_locked without locked_profile_id: want ErrInvalidInput, got %v", err)
		}

		badDefaultCloud := modelselect.AccountModelPolicy{
			ID:                 "pol-bad-cloud",
			LockMode:           modelselect.LockModeCurated,
			DefaultCloudModel:  "local:ollama/llama3",
			MaxReasoningEffort: modelselect.ReasoningEffortHigh,
			MaxCostTier:        modelselect.CostTierStandard,
		}
		if err := repo.Put(acmeCtx, badDefaultCloud); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("local default_cloud_model: want ErrInvalidInput, got %v", err)
		}

		// CAS + duplicate scope conflict + cross-tenant isolation.
		acctPol := modelselect.AccountModelPolicy{
			ID:                     "pol-acme-default",
			LockMode:               modelselect.LockModeCurated,
			DefaultCloudModel:      "cloud:google/gemini-4-neon",
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile, modelselect.SelectionModeManual},
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			AllowedCloudModels:     []string{"cloud:google/*", "cloud:anthropic/*"},
			AllowedLocalProviders:  []string{"ollama", "anthropic"},
			MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
			MaxCostTier:            modelselect.CostTierFlagship,
		}
		if err := repo.PutIfVersion(acmeCtx, acctPol, 0); err != nil {
			t.Fatalf("PutIfVersion base=0: %v", err)
		}
		if err := repo.PutIfVersion(acmeCtx, acctPol, 0); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("PutIfVersion stale base=0: want ErrConflict, got %v", err)
		}

		// Different ID for same (account, bot="", role="") scope must conflict.
		dupScope := acctPol
		dupScope.ID = "pol-acme-default-dup"
		if err := repo.Put(acmeCtx, dupScope); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("duplicate scope Put: want ErrConflict, got %v", err)
		}

		if _, err := repo.Get(globexCtx, acctPol.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get: want ErrNotFound, got %v", err)
		}
		if _, err := repo.GetAccountDefault(globexCtx); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant GetAccountDefault: want ErrNotFound, got %v", err)
		}
	})

	t.Run("StrictestWinsAcrossAccountRoleAndBotOverrides", func(t *testing.T) {
		repo := newRepo(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		// Account default: curated, all 3 modes, custom text + local BYOK allowed,
		// google + anthropic cloud models, ollama + anthropic local providers, high effort, flagship cost.
		if err := repo.Put(ctx, modelselect.AccountModelPolicy{
			ID:                     "pol-acct",
			LockMode:               modelselect.LockModeCurated,
			DefaultCloudModel:      "cloud:google/gemini-4-neon",
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile, modelselect.SelectionModeManual},
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			AllowedCloudModels:     []string{"cloud:google/*", "cloud:anthropic/*"},
			AllowedLocalProviders:  []string{"ollama", "anthropic"},
			MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
			MaxCostTier:            modelselect.CostTierFlagship,
		}); err != nil {
			t.Fatalf("Put account default: %v", err)
		}

		// Role override (member): removes manual mode, disables custom profile text,
		// caps effort to medium and cost to standard, and attempts to widen cloud models with xai/*.
		if err := repo.Put(ctx, modelselect.AccountModelPolicy{
			ID:                     "pol-role-member",
			RoleName:               "member",
			LockMode:               modelselect.LockModeCurated,
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile},
			AllowCustomProfileText: false,
			AllowLocalBYOK:         true,
			AllowedCloudModels:     []string{"cloud:google/*", "cloud:xai/*"}, // xai/* must NOT widen account!
			AllowedLocalProviders:  []string{"ollama", "vllm"},                // vllm must NOT widen account!
			MaxReasoningEffort:     modelselect.ReasoningEffortMedium,
			MaxCostTier:            modelselect.CostTierStandard,
		}); err != nil {
			t.Fatalf("Put role override: %v", err)
		}

		// Bot override (atlas): tries to re-enable unrestricted + manual + max effort + custom text,
		// but narrows local BYOK to false and cost to economy.
		if err := repo.Put(ctx, modelselect.AccountModelPolicy{
			ID:                     "pol-bot-atlas",
			BotID:                  AcmeAtlasBotID,
			LockMode:               modelselect.LockModeUnrestricted,
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile, modelselect.SelectionModeManual},
			AllowCustomProfileText: true,
			AllowLocalBYOK:         false,
			AllowedCloudModels:     []string{"cloud:google/gemini-4-neon"},
			MaxReasoningEffort:     modelselect.ReasoningEffortMax,
			MaxCostTier:            modelselect.CostTierEconomy,
		}); err != nil {
			t.Fatalf("Put bot override: %v", err)
		}

		eff, err := repo.ResolveEffectivePolicy(ctx, AcmeAtlasBotID, "member")
		if err != nil {
			t.Fatalf("ResolveEffectivePolicy: %v", err)
		}
		if eff.LockMode != modelselect.LockModeCurated {
			t.Fatalf("LockMode = %q, want curated (bot unrestricted must not weaken)", eff.LockMode)
		}
		if !eff.AllowsMode(modelselect.SelectionModeCloud) || !eff.AllowsMode(modelselect.SelectionModeProfile) || eff.AllowsMode(modelselect.SelectionModeManual) {
			t.Fatalf("AllowedModes = %v, want [cloud profile]", eff.AllowedModes)
		}
		if eff.AllowCustomProfileText {
			t.Fatal("AllowCustomProfileText = true, want false (role override disabled it)")
		}
		if eff.AllowLocalBYOK {
			t.Fatal("AllowLocalBYOK = true, want false (bot override disabled it)")
		}
		if eff.AllowsLocalProvider("ollama") {
			t.Fatal("AllowsLocalProvider(ollama) = true when AllowLocalBYOK=false")
		}
		if !eff.AllowsCloudModel("cloud:google/gemini-4-neon") {
			t.Fatal("AllowsCloudModel(cloud:google/gemini-4-neon) = false, want true")
		}
		if eff.AllowsCloudModel("cloud:anthropic/claude-opus-4-6") {
			t.Fatal("AllowsCloudModel(anthropic) = true, want false (narrowed out by role/bot)")
		}
		if eff.AllowsCloudModel("cloud:xai/grok-4") {
			t.Fatal("AllowsCloudModel(xai) = true, want false (role override must not widen account)")
		}
		if eff.MaxReasoningEffort != modelselect.ReasoningEffortMedium {
			t.Fatalf("MaxReasoningEffort = %q, want medium", eff.MaxReasoningEffort)
		}
		if eff.MaxCostTier != modelselect.CostTierEconomy {
			t.Fatalf("MaxCostTier = %q, want economy", eff.MaxCostTier)
		}
		if len(eff.AppliedPolicyIDs) != 3 {
			t.Fatalf("AppliedPolicyIDs = %v, want 3 layers", eff.AppliedPolicyIDs)
		}
	})

	t.Run("AutoLockdownAndProfileLockedCannotBeWeakened", func(t *testing.T) {
		repo := newRepo(t)
		acmeCtx := ports.WithAccount(context.Background(), AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), GlobexAccountID)

		// Globex enforces cloud_auto_only; bot override tries unrestricted + local BYOK.
		if err := repo.Put(globexCtx, modelselect.AccountModelPolicy{
			ID:                     "pol-globex-lockdown",
			LockMode:               modelselect.LockModeCloudAutoOnly,
			DefaultCloudModel:      "cloud:hugo/smart",
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud},
			AllowCustomProfileText: false,
			AllowLocalBYOK:         false,
			MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
			MaxCostTier:            modelselect.CostTierStandard,
		}); err != nil {
			t.Fatalf("Put globex lockdown: %v", err)
		}
		if err := repo.Put(globexCtx, modelselect.AccountModelPolicy{
			ID:                     "pol-globex-bot-try-weaken",
			BotID:                  AcmeAtlasBotID,
			LockMode:               modelselect.LockModeUnrestricted,
			AllowedModes:           modelselect.AllSelectionModes(),
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			MaxReasoningEffort:     modelselect.ReasoningEffortMax,
			MaxCostTier:            modelselect.CostTierUnlimited,
		}); err != nil {
			t.Fatalf("Put globex bot override: %v", err)
		}

		globexEff, err := repo.ResolveEffectivePolicy(globexCtx, AcmeAtlasBotID, "owner")
		if err != nil {
			t.Fatalf("ResolveEffectivePolicy(globex): %v", err)
		}
		if globexEff.LockMode != modelselect.LockModeCloudAutoOnly {
			t.Fatalf("globex LockMode = %q, want cloud_auto_only", globexEff.LockMode)
		}
		if globexEff.AllowLocalBYOK || globexEff.AllowCustomProfileText {
			t.Fatalf("globex lockdown leaked booleans: %+v", globexEff)
		}
		if len(globexEff.AllowedModes) != 1 || globexEff.AllowedModes[0] != modelselect.SelectionModeCloud {
			t.Fatalf("globex AllowedModes = %v, want [cloud]", globexEff.AllowedModes)
		}

		// Acme enforces profile_locked to prof-org; bot tries to swap locked_profile_id to prof-bot.
		if err := repo.Put(acmeCtx, modelselect.AccountModelPolicy{
			ID:                 "pol-acme-proflock",
			LockMode:           modelselect.LockModeProfileLocked,
			LockedProfileID:    "prof-org",
			AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeProfile},
			MaxReasoningEffort: modelselect.ReasoningEffortHigh,
			MaxCostTier:        modelselect.CostTierFlagship,
		}); err != nil {
			t.Fatalf("Put acme profile_locked: %v", err)
		}
		if err := repo.Put(acmeCtx, modelselect.AccountModelPolicy{
			ID:                 "pol-acme-bot-swap",
			BotID:              AcmeAtlasBotID,
			LockMode:           modelselect.LockModeProfileLocked,
			LockedProfileID:    "prof-bot-rogue",
			AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeProfile},
			MaxReasoningEffort: modelselect.ReasoningEffortLow,
			MaxCostTier:        modelselect.CostTierStandard,
		}); err != nil {
			t.Fatalf("Put acme bot override: %v", err)
		}

		acmeEff, err := repo.ResolveEffectivePolicy(acmeCtx, AcmeAtlasBotID, "")
		if err != nil {
			t.Fatalf("ResolveEffectivePolicy(acme): %v", err)
		}
		if acmeEff.LockMode != modelselect.LockModeProfileLocked || acmeEff.LockedProfileID != "prof-org" {
			t.Fatalf("org locked_profile_id must win: got %+v", acmeEff)
		}
		if acmeEff.MaxReasoningEffort != modelselect.ReasoningEffortLow || acmeEff.MaxCostTier != modelselect.CostTierStandard {
			t.Fatalf("bot narrowing of effort/cost must still apply: got %+v", acmeEff)
		}

		locked, err := repo.IsProfileLocked(acmeCtx, "prof-org")
		if err != nil || !locked {
			t.Fatalf("IsProfileLocked(prof-org): want (true, nil), got (%v, %v)", locked, err)
		}
		lockedOther, err := repo.IsProfileLocked(globexCtx, "prof-org")
		if err != nil || lockedOther {
			t.Fatalf("cross-tenant IsProfileLocked(prof-org): want (false, nil), got (%v, %v)", lockedOther, err)
		}
	})
}

// RunStagedPromptStoreSuite verifies atomic single-use Consume, deterministic
// TTL expiration via ports.Clock, payload size cap, cross-tenant/cross-actor/
// cross-conversation rejection without burning the legitimate entry, and
// idempotent tenant-isolated Evict (AC3).
func RunStagedPromptStoreSuite(t *testing.T, newFixture func(t *testing.T) StagedPromptStoreFixture) {
	t.Helper()

	t.Run("MissingAccountAndPayloadTooLarge", func(t *testing.T) {
		fx := newFixture(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)

		entry := sampleStagedPrompt("sel-missing-acct", []byte(`{"text":"hello"}`))
		if _, err := fx.Store.Put(noAcct, entry, 60*time.Second); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Put without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := fx.Store.Consume(noAcct, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    entry.ActorUserID,
		}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Consume without account: want ErrMissingAccount, got %v", err)
		}
		if err := fx.Store.Evict(noAcct, entry.SelectionID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Evict without account: want ErrMissingAccount, got %v", err)
		}

		maxBytes := fx.MaxBytes
		if maxBytes <= 0 {
			maxBytes = modelselect.DefaultStageMaxBytes
		}
		oversized := sampleStagedPrompt("sel-oversize", bytes.Repeat([]byte("x"), maxBytes+1))
		if _, err := fx.Store.Put(acmeCtx, oversized, 60*time.Second); !errors.Is(err, modelselect.ErrStagePayloadTooLarge) {
			t.Fatalf("Put oversized payload: want ErrStagePayloadTooLarge, got %v", err)
		}
	})

	t.Run("AtomicSingleUseConsumeAndConcurrency", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)
		payload := []byte(`{"messages":[{"role":"user","text":"design a distributed cache"}]}`)

		entry := sampleStagedPrompt("sel-single-use", payload)
		if _, err := fx.Store.Put(ctx, entry, 120*time.Second); err != nil {
			t.Fatalf("Put: %v", err)
		}

		req := modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    entry.ActorUserID,
		}
		got, err := fx.Store.Consume(ctx, req)
		if err != nil {
			t.Fatalf("first Consume: %v", err)
		}
		if !bytes.Equal(got.PromptPayload, payload) || got.ResolvedTarget != entry.ResolvedTarget {
			t.Fatalf("Consume payload mismatch: got=%+v", got)
		}

		// Second Consume must fail with ErrStageConsumed.
		if _, err := fx.Store.Consume(ctx, req); !errors.Is(err, modelselect.ErrStageConsumed) {
			t.Fatalf("second Consume: want ErrStageConsumed, got %v", err)
		}

		// Concurrent race on a fresh staged entry: strictly 1 winner.
		raceEntry := sampleStagedPrompt("sel-race", payload)
		if _, err := fx.Store.Put(ctx, raceEntry, 120*time.Second); err != nil {
			t.Fatalf("Put raceEntry: %v", err)
		}
		raceReq := modelselect.StageConsumeRequest{
			SelectionID:    raceEntry.SelectionID,
			ConversationID: raceEntry.ConversationID,
			ActorUserID:    raceEntry.ActorUserID,
		}

		const racers = 16
		start := make(chan struct{})
		var winners atomic.Int32
		var consumedErrs atomic.Int32
		var unexpectedErrs atomic.Int32
		var wg sync.WaitGroup
		wg.Add(racers)
		for i := 0; i < racers; i++ {
			go func() {
				defer wg.Done()
				<-start
				res, cErr := fx.Store.Consume(ctx, raceReq)
				switch {
				case cErr == nil && bytes.Equal(res.PromptPayload, payload):
					winners.Add(1)
				case errors.Is(cErr, modelselect.ErrStageConsumed) || errors.Is(cErr, modelselect.ErrStageExpired):
					consumedErrs.Add(1)
				default:
					unexpectedErrs.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		if unexpectedErrs.Load() != 0 {
			t.Fatalf("concurrent Consume had %d unexpected errors", unexpectedErrs.Load())
		}
		if winners.Load() != 1 || consumedErrs.Load() != racers-1 {
			t.Fatalf("concurrent Consume: want 1 winner / %d consumed, got %d winners / %d consumed",
				racers-1, winners.Load(), consumedErrs.Load())
		}
	})

	t.Run("DeterministicTTLExpirationViaClock", func(t *testing.T) {
		fx := newFixture(t)
		if fx.Advance == nil {
			t.Skip("fixture has no controllable clock Advance callback")
		}
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		entry := sampleStagedPrompt("sel-ttl", []byte(`{"text":"expiring"}`))
		exp, err := fx.Store.Put(ctx, entry, 60*time.Second)
		if err != nil {
			t.Fatalf("Put: %v", err)
		}
		if exp.IsZero() {
			t.Fatal("Put returned zero expiresAt")
		}

		// Just before TTL: still alive? Test with a second entry at +59s, and expire the first at +60s.
		entryAlive := sampleStagedPrompt("sel-ttl-alive", []byte(`{"text":"still-alive"}`))
		if _, err := fx.Store.Put(ctx, entryAlive, 60*time.Second); err != nil {
			t.Fatalf("Put alive: %v", err)
		}

		fx.Advance(59 * time.Second)
		gotAlive, err := fx.Store.Consume(ctx, modelselect.StageConsumeRequest{
			SelectionID:    entryAlive.SelectionID,
			ConversationID: entryAlive.ConversationID,
			ActorUserID:    entryAlive.ActorUserID,
		})
		if err != nil || string(gotAlive.PromptPayload) != `{"text":"still-alive"}` {
			t.Fatalf("Consume before expiry failed: got=%+v err=%v", gotAlive, err)
		}

		fx.Advance(1 * time.Second)
		if _, err := fx.Store.Consume(ctx, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    entry.ActorUserID,
		}); !errors.Is(err, modelselect.ErrStageExpired) {
			t.Fatalf("Consume after TTL expiry: want ErrStageExpired, got %v", err)
		}
	})

	t.Run("CrossTenantAndCrossActorRejectedWithoutBurningEntry", func(t *testing.T) {
		fx := newFixture(t)
		acmeCtx := ports.WithAccount(context.Background(), AcmeAccountID)
		globexCtx := ports.WithAccount(context.Background(), GlobexAccountID)

		payload := []byte(`{"text":"confidential acme prompt"}`)
		entry := sampleStagedPrompt("sel-isolated", payload)
		if _, err := fx.Store.Put(acmeCtx, entry, 120*time.Second); err != nil {
			t.Fatalf("Put acme: %v", err)
		}

		// Cross-tenant Consume must fail closed without burning acme's entry.
		if _, err := fx.Store.Consume(globexCtx, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    entry.ActorUserID,
		}); !errors.Is(err, ports.ErrNotFound) && !errors.Is(err, modelselect.ErrStageExpired) {
			t.Fatalf("cross-tenant Consume: want ErrNotFound or ErrStageExpired, got %v", err)
		}

		// Same-tenant wrong actor must fail closed without burning owner's entry.
		if _, err := fx.Store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    AcmeMemberUserID,
		}); !errors.Is(err, ports.ErrNotFound) && !errors.Is(err, modelselect.ErrStageExpired) {
			t.Fatalf("wrong-actor Consume: want ErrNotFound or ErrStageExpired, got %v", err)
		}

		// Same-tenant wrong conversation must fail closed without burning owner's entry.
		if _, err := fx.Store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: "conv-other",
			ActorUserID:    entry.ActorUserID,
		}); !errors.Is(err, ports.ErrNotFound) && !errors.Is(err, modelselect.ErrStageExpired) {
			t.Fatalf("wrong-conversation Consume: want ErrNotFound or ErrStageExpired, got %v", err)
		}

		// Cross-tenant Evict must NOT evict acme's entry.
		if err := fx.Store.Evict(globexCtx, entry.SelectionID); err != nil {
			t.Fatalf("cross-tenant Evict: unexpected error %v", err)
		}

		// Legitimate caller MUST still consume its unburned entry cleanly!
		got, err := fx.Store.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    entry.ActorUserID,
		})
		if err != nil {
			t.Fatalf("legitimate Consume after mismatch probes failed (entry was burned!): %v", err)
		}
		if !bytes.Equal(got.PromptPayload, payload) {
			t.Fatalf("legitimate payload mismatch: want %q, got %q", payload, got.PromptPayload)
		}
	})

	t.Run("ExplicitEvictRemovesEntryIdempotently", func(t *testing.T) {
		fx := newFixture(t)
		ctx := ports.WithAccount(context.Background(), AcmeAccountID)

		entry := sampleStagedPrompt("sel-evict", []byte(`{"text":"cancel me"}`))
		if _, err := fx.Store.Put(ctx, entry, 120*time.Second); err != nil {
			t.Fatalf("Put: %v", err)
		}
		if err := fx.Store.Evict(ctx, entry.SelectionID); err != nil {
			t.Fatalf("Evict 1: %v", err)
		}
		if err := fx.Store.Evict(ctx, entry.SelectionID); err != nil {
			t.Fatalf("Evict 2 (idempotent): %v", err)
		}
		if _, err := fx.Store.Consume(ctx, modelselect.StageConsumeRequest{
			SelectionID:    entry.SelectionID,
			ConversationID: entry.ConversationID,
			ActorUserID:    entry.ActorUserID,
		}); !errors.Is(err, modelselect.ErrStageExpired) && !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("Consume after Evict: want ErrStageExpired or ErrNotFound, got %v", err)
		}
	})
}

// RunSelectionReceiptRepoSuite verifies Put, Get, AttachRun idempotency and
// conflict checks, validation, and cross-tenant isolation.
func RunSelectionReceiptRepoSuite(t *testing.T, newRepo func(t *testing.T) modelselect.SelectionReceiptRepo) {
	t.Helper()

	t.Run("PutGetAttachRunAndTenantIsolation", func(t *testing.T) {
		repo := newRepo(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)
		globexCtx := ports.WithAccount(noAcct, GlobexAccountID)

		rec := modelselect.SelectionReceipt{
			SelectionID:     "sel-rec-1",
			BotID:           AcmeAtlasBotID,
			ConversationID:  "conv-1",
			ActorUserID:     AcmeOwnerUserID,
			ModeRequested:   modelselect.SelectionModeProfile,
			ProfileID:       "prof-neon",
			ResolvedTarget:  "cloud:google/gemini-4-neon",
			ProviderScope:   modelselect.ProviderScopeCloud,
			ReasoningEffort: modelselect.ReasoningEffortHigh,
			Complexity:      modelselect.ComplexityLarge,
			DecisionSource:  modelselect.DecisionSourceRouterFast,
			RationaleShort:  "complex task routed to NEON high",
			RouterLatencyMS: 42,
		}

		if err := repo.Put(noAcct, rec); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Put without account: want ErrMissingAccount, got %v", err)
		}
		if _, err := repo.Get(noAcct, rec.SelectionID); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("Get without account: want ErrMissingAccount, got %v", err)
		}
		if err := repo.AttachRun(noAcct, rec.SelectionID, "run-1"); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("AttachRun without account: want ErrMissingAccount, got %v", err)
		}

		badRec := rec
		badRec.ResolvedTarget = "unnamespaced-model"
		if err := repo.Put(acmeCtx, badRec); !errors.Is(err, modelselect.ErrInvalidModelRef) {
			t.Fatalf("Put invalid target: want ErrInvalidModelRef, got %v", err)
		}

		if err := repo.Put(acmeCtx, rec); err != nil {
			t.Fatalf("Put valid receipt: %v", err)
		}
		if err := repo.Put(acmeCtx, rec); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("duplicate Put receipt: want ErrConflict, got %v", err)
		}

		got, err := repo.Get(acmeCtx, rec.SelectionID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.AccountID != AcmeAccountID || got.ResolvedTarget != rec.ResolvedTarget || got.RunID != "" {
			t.Fatalf("Get mismatch: %+v", got)
		}

		// Cross-tenant Get/AttachRun return ErrNotFound.
		if _, err := repo.Get(globexCtx, rec.SelectionID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get: want ErrNotFound, got %v", err)
		}
		if err := repo.AttachRun(globexCtx, rec.SelectionID, "run-rogue"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant AttachRun: want ErrNotFound, got %v", err)
		}

		// AttachRun succeeds, repeats idempotently for same runID, conflicts on different runID.
		if err := repo.AttachRun(acmeCtx, rec.SelectionID, "run-101"); err != nil {
			t.Fatalf("AttachRun: %v", err)
		}
		if err := repo.AttachRun(acmeCtx, rec.SelectionID, "run-101"); err != nil {
			t.Fatalf("AttachRun idempotent: %v", err)
		}
		if err := repo.AttachRun(acmeCtx, rec.SelectionID, "run-999"); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("AttachRun different runID: want ErrConflict, got %v", err)
		}
		got, err = repo.Get(acmeCtx, rec.SelectionID)
		if err != nil || got.RunID != "run-101" {
			t.Fatalf("Get after AttachRun: got=%+v err=%v", got, err)
		}
	})
}

// RunModelSelectorSuite verifies CLOUD, PROFILE, and MANUAL selection, F22
// conditional cloud staging (skipping local:*), Auto Lockdown enforcement,
// effort clamping, and dry-run TestProfile.
func RunModelSelectorSuite(t *testing.T, newFixture func(t *testing.T) SelectorFixture) {
	t.Helper()

	t.Run("CloudProfileManualAndConditionalStaging", func(t *testing.T) {
		fx := newFixture(t)
		noAcct := context.Background()
		acmeCtx := ports.WithAccount(noAcct, AcmeAccountID)

		if _, err := fx.Selector.SelectAndStage(noAcct, modelselect.SelectRequest{
			BotID:       AcmeAtlasBotID,
			ActorUserID: AcmeOwnerUserID,
			Selection:   modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
		}); !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("SelectAndStage without account: want ErrMissingAccount, got %v", err)
		}

		// Seed a curated account policy allowing all modes, custom text, local BYOK, effort cap=high.
		if err := fx.Policies.Put(acmeCtx, modelselect.AccountModelPolicy{
			ID:                     "pol-acme-curated",
			LockMode:               modelselect.LockModeCurated,
			DefaultCloudModel:      "cloud:google/gemini-4-neon",
			AllowedModes:           modelselect.AllSelectionModes(),
			AllowCustomProfileText: true,
			AllowLocalBYOK:         true,
			MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
			MaxCostTier:            modelselect.CostTierFlagship,
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		prof := sampleAccountProfile("prof-neon", "adaptive-neon")
		if err := fx.Profiles.Put(acmeCtx, prof); err != nil {
			t.Fatalf("Profiles.Put: %v", err)
		}

		// 1. CLOUD mode omits conversation_id -> minted + cloud prompt staged + receipt stored.
		cloudDec, err := fx.Selector.SelectAndStage(acmeCtx, modelselect.SelectRequest{
			BotID:         AcmeAtlasBotID,
			ActorUserID:   AcmeOwnerUserID,
			Selection:     modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud, ReasoningEffort: modelselect.ReasoningEffortMax},
			TaskExcerpt:   "summarize quarterly metrics",
			PromptPayload: []byte(`{"text":"summarize quarterly metrics"}`),
			StagePrompt:   true,
		})
		if err != nil {
			t.Fatalf("SelectAndStage(cloud): %v", err)
		}
		if cloudDec.ConversationID == "" || cloudDec.SelectionID == "" {
			t.Fatalf("expected minted conversation_id and selection_id: %+v", cloudDec)
		}
		if cloudDec.ProviderScope != modelselect.ProviderScopeCloud || !cloudDec.Staged || cloudDec.ExpiresAt == nil {
			t.Fatalf("expected staged cloud decision: %+v", cloudDec)
		}
		if cloudDec.ReasoningEffort != modelselect.ReasoningEffortHigh {
			t.Fatalf("effort not clamped to policy max (high): got %q", cloudDec.ReasoningEffort)
		}
		staged, err := fx.Stage.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    cloudDec.SelectionID,
			ConversationID: cloudDec.ConversationID,
			ActorUserID:    AcmeOwnerUserID,
		})
		if err != nil || string(staged.PromptPayload) != `{"text":"summarize quarterly metrics"}` {
			t.Fatalf("Consume staged cloud prompt: got=%+v err=%v", staged, err)
		}
		if _, err := fx.Receipts.Get(acmeCtx, cloudDec.SelectionID); err != nil {
			t.Fatalf("Receipts.Get(cloud): %v", err)
		}

		// 2. MANUAL local:* skips cloud prompt staging (Staged=false) while still storing a receipt.
		localDec, err := fx.Selector.SelectAndStage(acmeCtx, modelselect.SelectRequest{
			BotID:          AcmeAtlasBotID,
			ConversationID: cloudDec.ConversationID,
			ActorUserID:    AcmeOwnerUserID,
			Selection: modelselect.ModelSelection{
				Mode:            modelselect.SelectionModeManual,
				ModelRef:        "local:ollama/qwen3-coder:32b",
				ReasoningEffort: modelselect.ReasoningEffortMedium,
			},
			PromptPayload: []byte(`{"text":"local BYOK prompt that must not be staged in cloud"}`),
			StagePrompt:   true,
		})
		if err != nil {
			t.Fatalf("SelectAndStage(manual local): %v", err)
		}
		if localDec.ProviderScope != modelselect.ProviderScopeLocal || localDec.Target != "local:ollama/qwen3-coder:32b" {
			t.Fatalf("local decision mismatch: %+v", localDec)
		}
		if localDec.Staged || localDec.ExpiresAt != nil {
			t.Fatalf("local:* decision must NEVER stage prompt in cloud: %+v", localDec)
		}
		if _, err := fx.Stage.Consume(acmeCtx, modelselect.StageConsumeRequest{
			SelectionID:    localDec.SelectionID,
			ConversationID: localDec.ConversationID,
			ActorUserID:    AcmeOwnerUserID,
		}); !errors.Is(err, ports.ErrNotFound) && !errors.Is(err, modelselect.ErrStageExpired) {
			t.Fatalf("local:* prompt unexpectedly staged in store: err=%v", err)
		}
		if _, err := fx.Receipts.Get(acmeCtx, localDec.SelectionID); err != nil {
			t.Fatalf("Receipts.Get(local): %v", err)
		}

		// 3. PROFILE stored profile + dry-run TestProfile (never stages or stores receipt).
		dryDec, err := fx.Selector.TestProfile(acmeCtx, modelselect.TestProfileRequest{
			BotID:        AcmeAtlasBotID,
			ActorUserID:  AcmeOwnerUserID,
			ProfileID:    prof.ID,
			SamplePrompt: "architect a distributed consensus protocol with formal invariants",
		})
		if err != nil {
			t.Fatalf("TestProfile: %v", err)
		}
		if dryDec.Staged || dryDec.ExpiresAt != nil || dryDec.Target == "" {
			t.Fatalf("TestProfile decision mismatch: %+v", dryDec)
		}
		if _, err := fx.Receipts.Get(acmeCtx, dryDec.SelectionID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("TestProfile must not persist receipt: err=%v", err)
		}
	})

	t.Run("AutoLockdownRefusesNonCloudSelections", func(t *testing.T) {
		fx := newFixture(t)
		globexCtx := ports.WithAccount(context.Background(), GlobexAccountID)

		if err := fx.Policies.Put(globexCtx, modelselect.AccountModelPolicy{
			ID:                     "pol-globex-auto-lockdown",
			LockMode:               modelselect.LockModeCloudAutoOnly,
			DefaultCloudModel:      "cloud:hugo/smart",
			AllowedModes:           []modelselect.SelectionMode{modelselect.SelectionModeCloud},
			AllowCustomProfileText: false,
			AllowLocalBYOK:         false,
			MaxReasoningEffort:     modelselect.ReasoningEffortMedium,
			MaxCostTier:            modelselect.CostTierStandard,
		}); err != nil {
			t.Fatalf("Policies.Put(globex): %v", err)
		}

		for _, blocked := range []modelselect.ModelSelection{
			{Mode: modelselect.SelectionModeProfile, ProfileText: "use opus"},
			{Mode: modelselect.SelectionModeManual, ModelRef: "cloud:google/gemini-4-neon"},
			{Mode: modelselect.SelectionModeManual, ModelRef: "local:ollama/qwen3-coder:32b"},
		} {
			if _, err := fx.Selector.SelectAndStage(globexCtx, modelselect.SelectRequest{
				BotID:       AcmeAtlasBotID,
				ActorUserID: AcmeOwnerUserID,
				Selection:   blocked,
			}); !errors.Is(err, modelselect.ErrModelPolicyViolation) {
				t.Fatalf("SelectAndStage(%+v) under cloud_auto_only: want ErrModelPolicyViolation, got %v", blocked, err)
			}
		}

		// Cloud mode succeeds under Auto Lockdown.
		okDec, err := fx.Selector.SelectAndStage(globexCtx, modelselect.SelectRequest{
			BotID:       AcmeAtlasBotID,
			ActorUserID: AcmeOwnerUserID,
			Selection:   modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
		})
		if err != nil {
			t.Fatalf("SelectAndStage(cloud) under cloud_auto_only: %v", err)
		}
		if okDec.ProviderScope != modelselect.ProviderScopeCloud {
			t.Fatalf("cloud_auto_only resolved non-cloud target: %+v", okDec)
		}
	})
}

func sampleAccountProfile(id, slug string) modelselect.ModelProfile {
	return modelselect.ModelProfile{
		ID:                     id,
		Scope:                  modelselect.ProfileScopeAccount,
		OwnerUserID:            AcmeOwnerUserID,
		Name:                   "Adaptive NEON",
		Slug:                   slug,
		Description:            "Routes NEON with complexity-adjusted thinking",
		Instructions:           "use NEON model adjusting thinking based on complexity",
		FallbackModelRef:       "cloud:google/gemini-4-neon",
		DefaultReasoningEffort: modelselect.ReasoningEffortAuto,
		IsDefault:              true,
	}
}

func sampleStagedPrompt(selectionID string, payload []byte) modelselect.StagedPrompt {
	return modelselect.StagedPrompt{
		SelectionID:     selectionID,
		BotID:           AcmeAtlasBotID,
		ConversationID:  "conv-001",
		ActorUserID:     AcmeOwnerUserID,
		ModeRequested:   modelselect.SelectionModeProfile,
		ProfileID:       "prof-neon",
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortHigh,
		PromptPayload:   payload,
		ContentType:     "application/json",
	}
}
