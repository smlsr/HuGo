package googlejit_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/authz/grants"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openTestStore(t *testing.T) (*corestore.Store, *googlejitstore.Store) {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "googlejit_store.db")

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		_ = botMig.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if err := googlejitstore.EnsureSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("googlejit.EnsureSchema: %v", err)
	}
	// Prove EnsureSchema is idempotent on second call.
	if err := googlejitstore.EnsureSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("googlejit.EnsureSchema second call: %v", err)
	}

	syncer, err := grants.New(grants.Config{DB: cs.DB(), Clock: clk})
	if err != nil {
		t.Fatalf("grants.New: %v", err)
	}
	gs, err := googlejitstore.New(cs.DB(), googlejitstore.WithGrantSyncer(syncer), googlejitstore.WithClock(clk))
	if err != nil {
		t.Fatalf("googlejitstore.New: %v", err)
	}
	return cs, gs
}

func TestStore_AtomicJITAndIdempotentRelogin(t *testing.T) {
	ctx := context.Background()
	cs, gs := openTestStore(t)

	in := googlejitstore.GoogleLoginInput{
		IDP:            "google",
		Issuer:         "https://hugo.localtest.me/fake/idp/google",
		Subject:        "google-sub-newgoogle-001",
		Email:          "NewGoogle@Gmail.Test ",
		DisplayName:    "New Google User",
		AvatarURL:      "https://hugo.localtest.me/fake/idp/google/avatars/newgoogle.png",
		Locale:         "en-US",
		DefaultPlanID:  "free",
		ProviderPreset: "google",
	}

	// First login: provisions user + personal free account + owner grant + casbin_rule + identity + audit.
	res1, err := gs.ResolveOrProvisionGoogleUser(ctx, in, true)
	if err != nil {
		t.Fatalf("first ResolveOrProvisionGoogleUser: %v", err)
	}
	if !res1.Provisioned {
		t.Fatalf("expected Provisioned=true on first login")
	}
	if len(res1.Accounts) != 1 {
		t.Fatalf("accounts len = %d, want 1", len(res1.Accounts))
	}

	// Verify Casbin g row was written atomically inside the same transaction.
	var casbinCount int64
	if err := cs.DB().Table("casbin_rule").
		Where("ptype = 'g' AND v0 = ? AND v1 = 'role:owner' AND v2 = ?", "user:"+res1.UserID, "acct:"+res1.Accounts[0].AccountID).
		Count(&casbinCount).Error; err != nil {
		t.Fatalf("count casbin_rule: %v", err)
	}
	if casbinCount != 1 {
		t.Fatalf("casbin_rule g row count = %d, want 1", casbinCount)
	}

	// Verify identity persisted.
	idents, err := gs.ListUserIdentities(ctx, res1.UserID)
	if err != nil || len(idents) != 1 {
		t.Fatalf("ListUserIdentities = (%+v, %v), want 1 identity", idents, err)
	}
	if idents[0].Subject != in.Subject || idents[0].Email != "newgoogle@gmail.test" {
		t.Errorf("unexpected identity: %+v", idents[0])
	}

	// Second login: returns same user/account with Provisioned=false and no duplicates.
	res2, err := gs.ResolveOrProvisionGoogleUser(ctx, in, true)
	if err != nil {
		t.Fatalf("second ResolveOrProvisionGoogleUser: %v", err)
	}
	if res2.Provisioned {
		t.Errorf("expected Provisioned=false on repeat login")
	}
	if res2.UserID != res1.UserID || res2.Accounts[0].AccountID != res1.Accounts[0].AccountID {
		t.Errorf("repeat login changed identity/account: got (%s,%s), want (%s,%s)",
			res2.UserID, res2.Accounts[0].AccountID, res1.UserID, res1.Accounts[0].AccountID)
	}
}

func TestStore_ExistingUserBindBackfillsWithoutOverwritingAndEnforcesInvariants(t *testing.T) {
	ctx := context.Background()
	cs, gs := openTestStore(t)

	acctID := "01J00000000000000000000010"
	userID := "01J00000000000000000000001"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	if err := cs.DB().Create(&corestore.Account{ID: acctID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now}).Error; err != nil {
		t.Fatalf("create account: %v", err)
	}
	customName := "User Edited Name"
	if err := cs.DB().Create(&corestore.User{
		ID: userID, Email: "owner@acme.test", DisplayName: &customName, AuthType: "sso", Status: "active", CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	if err := cs.DB().Create(&corestore.Membership{ID: "01J00000000000000000000099", AccountID: acctID, UserID: userID, CreatedAt: now}).Error; err != nil {
		t.Fatalf("create membership: %v", err)
	}

	res, err := gs.ResolveOrProvisionGoogleUser(ctx, googlejitstore.GoogleLoginInput{
		IDP:            "google",
		Issuer:         "https://hugo.localtest.me/fake/idp/google",
		Subject:        "google-sub-owner-acme",
		Email:          "owner@acme.test",
		DisplayName:    "Google Overwrite Attempt",
		AvatarURL:      "https://hugo.localtest.me/fake/idp/google/avatars/owner.png",
		Locale:         "en-US",
		ProviderPreset: "google",
	}, true)
	if err != nil {
		t.Fatalf("bind existing user: %v", err)
	}
	if res.Provisioned {
		t.Fatalf("expected Provisioned=false for existing user")
	}
	if res.UserID != userID || res.Accounts[0].AccountID != acctID {
		t.Fatalf("unexpected resolved user/account: %+v", res)
	}

	var check struct {
		DisplayName string  `gorm:"column:display_name"`
		AvatarURL   *string `gorm:"column:avatar_url"`
		Locale      *string `gorm:"column:locale"`
	}
	if err := cs.DB().Table("users").Select("display_name, avatar_url, locale").Where("id = ?", userID).Take(&check).Error; err != nil {
		t.Fatalf("read backfilled user: %v", err)
	}
	if check.DisplayName != customName {
		t.Errorf("display_name overwritten = %q, want %q", check.DisplayName, customName)
	}
	if check.AvatarURL == nil || *check.AvatarURL == "" {
		t.Errorf("expected missing avatar_url to be backfilled")
	}
	if check.Locale == nil || *check.Locale != "en-US" {
		t.Errorf("expected missing locale to be backfilled, got %v", check.Locale)
	}

	// AUTH-TENANCY §4 #2: different subject for same email must be refused.
	_, err = gs.ResolveOrProvisionGoogleUser(ctx, googlejitstore.GoogleLoginInput{
		IDP:            "google",
		Issuer:         "https://hugo.localtest.me/fake/idp/google",
		Subject:        "google-sub-impostor",
		Email:          "owner@acme.test",
		ProviderPreset: "google",
	}, true)
	if !errors.Is(err, googlejitstore.ErrBindConflict) {
		t.Fatalf("different subject err = %v, want ErrBindConflict", err)
	}
}

func TestStore_ConcurrentJITProvisioningSerialized(t *testing.T) {
	ctx := context.Background()
	cs, gs := openTestStore(t)

	in := googlejitstore.GoogleLoginInput{
		IDP:            "google",
		Issuer:         "https://hugo.localtest.me/fake/idp/google",
		Subject:        "google-sub-race-001",
		Email:          "racer@gmail.test",
		DisplayName:    "Race User",
		DefaultPlanID:  "free",
		ProviderPreset: "google",
	}

	var wg sync.WaitGroup
	results := make([]googlejitstore.GoogleLoginResult, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = gs.ResolveOrProvisionGoogleUser(ctx, in, true)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d err = %v", i, err)
		}
	}
	if results[0].UserID != results[1].UserID {
		t.Fatalf("concurrent JIT created distinct users: %s vs %s", results[0].UserID, results[1].UserID)
	}
	if results[0].Provisioned == results[1].Provisioned {
		t.Fatalf("expected exactly one goroutine to report Provisioned=true, got (%v, %v)", results[0].Provisioned, results[1].Provisioned)
	}

	var userCount int64
	if err := cs.DB().Table("users").Where("email = ?", "racer@gmail.test").Count(&userCount).Error; err != nil {
		t.Fatalf("count users: %v", err)
	}
	if userCount != 1 {
		t.Fatalf("users count = %d, want 1", userCount)
	}
}
