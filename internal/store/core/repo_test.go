package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcmeUserID   = "01J0USERACME00000000000001"
	testGlobexUserID = "01J0USERGLBX00000000000002"
)

func openTestSQLiteStore(t *testing.T, logger *slog.Logger) *Store {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "core.db")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 123456000, time.UTC))
	store, err := Open(context.Background(), Config{
		Dialect: DialectSQLite,
		DSN:     dsn,
		Logger:  logger,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("Open sqlite store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("close sqlite store: %v", closeErr)
		}
	})
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate sqlite store: %v", err)
	}
	return store
}

func seedAccountsAndUsers(t *testing.T, store *Store) {
	t.Helper()
	ctx := context.Background()
	baseTime := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

	for _, acct := range []Account{
		{ID: conformance.AcmeAccountID, Name: "Acme Corp", Slug: "acme", PlanID: "pro", CreatedAt: baseTime},
		{ID: conformance.GlobexAccountID, Name: "Globex Inc", Slug: "globex", PlanID: "pro", CreatedAt: baseTime},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	acmeName := "Acme Owner"
	globexName := "Globex Owner"
	for _, u := range []User{
		{ID: testAcmeUserID, Email: "owner@acme.test", DisplayName: &acmeName, AuthType: "sso", Status: "active", CreatedAt: baseTime},
		{ID: testGlobexUserID, Email: "owner@globex.test", DisplayName: &globexName, AuthType: "sso", Status: "active", CreatedAt: baseTime},
	} {
		if err := store.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.ID, err)
		}
	}
}

func ensureLabelUser(t *testing.T, store *Store, label string) string {
	t.Helper()
	// Deterministic 26-char ULID-length user ID keyed by label so Membership and
	// Session conformance tests satisfy FK users(id) while keeping LabelOf exact.
	id := labelToUserID(label)
	err := store.Users().Put(context.Background(), User{
		ID:        id,
		Email:     id + "@users.test",
		AuthType:  "sso",
		Status:    "active",
		CreatedAt: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("ensure label user %q: %v", label, err)
	}
	return id
}

func labelToUserID(label string) string {
	var b strings.Builder
	b.WriteString("01J0LBL")
	for _, r := range strings.ToUpper(label) {
		if (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) > 26 {
		s = s[:26]
	}
	for len(s) < 26 {
		s += "0"
	}
	return s
}

func runAllCoreConformance(t *testing.T, newStore func(t *testing.T) *Store) {
	t.Helper()
	fixedTime := time.Date(2026, 12, 12, 11, 30, 0, 654321000, time.UTC)

	t.Run("AccountRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Account] {
			s := newStore(t)
			return conformance.RepoFixture[Account]{
				Repo: s.Accounts(),
				Tx:   s,
				NewItem: func(id, label string) Account {
					return Account{
						ID:        id,
						Name:      label,
						Slug:      "slug-" + strings.ToLower(id),
						PlanID:    "pro",
						CreatedAt: fixedTime,
					}
				},
				IDOf:         func(a Account) string { return a.ID },
				LabelOf:      func(a Account) string { return a.Name },
				FilterKey:    "name",
				TenantScoped: false,
			}
		})
	})

	t.Run("UserRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[User] {
			s := newStore(t)
			return conformance.RepoFixture[User]{
				Repo: s.Users(),
				Tx:   s,
				NewItem: func(id, label string) User {
					return User{
						ID:        id,
						Email:     strings.ToLower(id) + "@acme.test",
						AuthType:  "sso",
						Status:    label,
						CreatedAt: fixedTime,
					}
				},
				IDOf:         func(u User) string { return u.ID },
				LabelOf:      func(u User) string { return u.Status },
				FilterKey:    "status",
				TenantScoped: false,
			}
		})
	})

	t.Run("MembershipRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Membership] {
			s := newStore(t)
			seedAccountsAndUsers(t, s)
			labelByUser := map[string]string{}
			return conformance.RepoFixture[Membership]{
				Repo: s.Memberships(),
				Tx:   s,
				NewItem: func(id, label string) Membership {
					uid := ensureLabelUser(t, s, label)
					labelByUser[uid] = label
					return Membership{
						ID:        id,
						UserID:    uid,
						CreatedAt: fixedTime,
					}
				},
				IDOf: func(m Membership) string { return m.ID },
				LabelOf: func(m Membership) string {
					if lbl, ok := labelByUser[m.UserID]; ok {
						return lbl
					}
					return m.UserID
				},
				TenantScoped: true,
			}
		})
	})

	t.Run("GrantRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Grant] {
			s := newStore(t)
			seedAccountsAndUsers(t, s)
			return conformance.RepoFixture[Grant]{
				Repo: s.Grants(),
				Tx:   s,
				NewItem: func(id, label string) Grant {
					return Grant{
						ID:        id,
						UserID:    testAcmeUserID,
						Role:      label,
						ScopeType: "account",
						ScopeID:   "acme",
						GrantedBy: "system",
						CreatedAt: fixedTime,
					}
				},
				IDOf:         func(g Grant) string { return g.ID },
				LabelOf:      func(g Grant) string { return g.Role },
				FilterKey:    "role",
				TenantScoped: true,
			}
		})
	})

	t.Run("SessionRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[Session] {
			s := newStore(t)
			seedAccountsAndUsers(t, s)
			labelByUser := map[string]string{}
			return conformance.RepoFixture[Session]{
				Repo: s.Sessions(),
				Tx:   s,
				NewItem: func(id, label string) Session {
					uid := ensureLabelUser(t, s, label)
					labelByUser[uid] = label
					return Session{
						ID:          id,
						UserID:      uid,
						AccountID:   conformance.AcmeAccountID,
						RefreshHash: "rh-" + id + "-" + label,
						ExpiresAt:   fixedTime.Add(24 * time.Hour),
					}
				},
				IDOf: func(sess Session) string { return sess.ID },
				LabelOf: func(sess Session) string {
					if lbl, ok := labelByUser[sess.UserID]; ok {
						return lbl
					}
					return sess.UserID
				},
				TenantScoped: false,
			}
		})
	})

	t.Run("APIKeyRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[APIKey] {
			s := newStore(t)
			seedAccountsAndUsers(t, s)
			return conformance.RepoFixture[APIKey]{
				Repo: s.APIKeys(),
				Tx:   s,
				NewItem: func(id, label string) APIKey {
					return APIKey{
						ID:        id,
						Name:      label,
						KeyHash:   "kh-" + id + "-" + label,
						Scopes:    StringSliceJSON{"bots:read", "runs:write"},
						CreatedAt: fixedTime,
					}
				},
				IDOf:         func(k APIKey) string { return k.ID },
				LabelOf:      func(k APIKey) string { return k.Name },
				FilterKey:    "name",
				TenantScoped: true,
			}
		})
	})

	t.Run("OIDCProviderRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[OIDCProvider] {
			s := newStore(t)
			seedAccountsAndUsers(t, s)
			sec := "gsm:OIDC_SECRET_"
			return conformance.RepoFixture[OIDCProvider]{
				Repo: s.OIDCProviders(),
				Tx:   s,
				NewItem: func(id, label string) OIDCProvider {
					ref := sec + id
					return OIDCProvider{
						ID:           id,
						IDP:          label,
						Issuer:       "https://idp.example/" + label,
						ClientID:     "client-" + id,
						SecretRef:    &ref,
						RedirectURIs: StringSliceJSON{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
						Enabled:      false,
					}
				},
				IDOf:         func(p OIDCProvider) string { return p.ID },
				LabelOf:      func(p OIDCProvider) string { return p.IDP },
				FilterKey:    "idp",
				TenantScoped: true,
			}
		})
	})

	t.Run("SSOGroupMappingRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[SSOGroupMapping] {
			s := newStore(t)
			seedAccountsAndUsers(t, s)
			return conformance.RepoFixture[SSOGroupMapping]{
				Repo: s.SSOGroupMappings(),
				Tx:   s,
				NewItem: func(id, label string) SSOGroupMapping {
					return SSOGroupMapping{
						ID:        id,
						IDP:       "fake",
						IDPGroup:  label,
						Role:      "member",
						ScopeType: "account",
						ScopeID:   "acme",
					}
				},
				IDOf:         func(m SSOGroupMapping) string { return m.ID },
				LabelOf:      func(m SSOGroupMapping) string { return m.IDPGroup },
				FilterKey:    "idp_group",
				TenantScoped: true,
			}
		})
	})

	t.Run("PushTokenRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[PushToken] {
			s := newStore(t)
			seedAccountsAndUsers(t, s)
			return conformance.RepoFixture[PushToken]{
				Repo: s.PushTokens(),
				Tx:   s,
				NewItem: func(id, label string) PushToken {
					return PushToken{
						ID:        id,
						UserID:    testAcmeUserID,
						Platform:  label,
						Token:     "tok-" + id + "-" + label,
						CreatedAt: fixedTime,
					}
				},
				IDOf:         func(p PushToken) string { return p.ID },
				LabelOf:      func(p PushToken) string { return p.Platform },
				FilterKey:    "platform",
				TenantScoped: true,
			}
		})
	})

	t.Run("SSOStateAndCasbinAndDomainHelpers", func(t *testing.T) {
		runDomainHelpersAndErrors(t, newStore(t))
	})
}

func runCrossTenantIsolation(t *testing.T, store *Store) {
	t.Helper()
	seedAccountsAndUsers(t, store)

	noAcct := context.Background()
	acmeCtx := ports.WithAccount(noAcct, conformance.AcmeAccountID)
	globexCtx := ports.WithAccount(noAcct, conformance.GlobexAccountID)
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	// 1. Membership
	memID := NewULID()
	if err := store.Memberships().Put(acmeCtx, Membership{ID: memID, UserID: testAcmeUserID, CreatedAt: now}); err != nil {
		t.Fatalf("Put acme membership: %v", err)
	}
	if _, err := store.Memberships().Get(globexCtx, memID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme membership: want ErrNotFound, got %v", err)
	}
	if err := store.Memberships().Delete(globexCtx, memID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Delete acme membership: want ErrNotFound, got %v", err)
	}
	if err := store.Memberships().Put(globexCtx, Membership{ID: memID, UserID: testGlobexUserID, CreatedAt: now}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex Put same-ID membership: want ErrConflict, got %v", err)
	}
	if _, err := store.Memberships().Get(noAcct, memID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("no-account Get membership: want ErrMissingAccount, got %v", err)
	}

	// 2. Grant
	grantID := NewULID()
	if err := store.Grants().Put(acmeCtx, Grant{
		ID: grantID, UserID: testAcmeUserID, Role: "owner", ScopeType: "account", ScopeID: "acme", GrantedBy: "seed", CreatedAt: now,
	}); err != nil {
		t.Fatalf("Put acme grant: %v", err)
	}
	if _, err := store.Grants().Get(globexCtx, grantID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme grant: want ErrNotFound, got %v", err)
	}
	if err := store.Grants().Put(globexCtx, Grant{
		ID: grantID, UserID: testGlobexUserID, Role: "viewer", ScopeType: "account", ScopeID: "globex", GrantedBy: "seed", CreatedAt: now,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex Put same-ID grant: want ErrConflict, got %v", err)
	}
	if rows, err := store.Grants().ListByUser(globexCtx, testAcmeUserID); err != nil || len(rows) != 0 {
		t.Fatalf("globex ListByUser(acmeUser): want 0 rows, got len=%d err=%v", len(rows), err)
	}

	// 3. APIKey
	keyID := NewULID()
	if err := store.APIKeys().Put(acmeCtx, APIKey{
		ID: keyID, Name: "acme-ci", KeyHash: "hash-acme-1", Scopes: StringSliceJSON{"bots:read"}, CreatedAt: now,
	}); err != nil {
		t.Fatalf("Put acme api_key: %v", err)
	}
	if _, err := store.APIKeys().Get(globexCtx, keyID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme api_key: want ErrNotFound, got %v", err)
	}
	if err := store.APIKeys().TouchLastUsed(globexCtx, keyID, now); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex TouchLastUsed acme api_key: want ErrNotFound, got %v", err)
	}
	if err := store.APIKeys().Put(globexCtx, APIKey{
		ID: keyID, Name: "hijack", KeyHash: "hash-globex-1", Scopes: StringSliceJSON{"admin"}, CreatedAt: now,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex Put same-ID api_key: want ErrConflict, got %v", err)
	}

	// 4. OIDCProvider
	provID := NewULID()
	if err := store.OIDCProviders().Put(acmeCtx, OIDCProvider{
		ID: provID, IDP: "okta", Issuer: "https://acme.okta.test", ClientID: "acme-cid", RedirectURIs: StringSliceJSON{"https://hugo.localtest.me/cb"}, Enabled: true,
	}); err != nil {
		t.Fatalf("Put acme oidc_provider: %v", err)
	}
	if _, err := store.OIDCProviders().Get(globexCtx, provID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme oidc_provider: want ErrNotFound, got %v", err)
	}
	if _, err := store.OIDCProviders().GetByIDP(globexCtx, "okta"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex GetByIDP acme provider: want ErrNotFound, got %v", err)
	}
	if err := store.OIDCProviders().Put(globexCtx, OIDCProvider{
		ID: provID, IDP: "okta", Issuer: "https://evil.test", ClientID: "evil", RedirectURIs: StringSliceJSON{}, Enabled: true,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("globex Put same-ID oidc_provider: want ErrConflict, got %v", err)
	}

	// 5. SSOGroupMapping
	mapID := NewULID()
	if err := store.SSOGroupMappings().Put(acmeCtx, SSOGroupMapping{
		ID: mapID, IDP: "okta", IDPGroup: "eng", Role: "admin", ScopeType: "account", ScopeID: "acme",
	}); err != nil {
		t.Fatalf("Put acme sso_group_mapping: %v", err)
	}
	if _, err := store.SSOGroupMappings().Get(globexCtx, mapID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme sso_group_mapping: want ErrNotFound, got %v", err)
	}
	if rows, err := store.SSOGroupMappings().ListByIDP(globexCtx, "okta"); err != nil || len(rows) != 0 {
		t.Fatalf("globex ListByIDP acme mapping: want 0 rows, got len=%d err=%v", len(rows), err)
	}

	// 6. PushToken
	ptID := NewULID()
	if err := store.PushTokens().Put(acmeCtx, PushToken{
		ID: ptID, UserID: testAcmeUserID, Platform: "apns", Token: "apns-acme-token-1", CreatedAt: now,
	}); err != nil {
		t.Fatalf("Put acme push_token: %v", err)
	}
	if _, err := store.PushTokens().Get(globexCtx, ptID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme push_token: want ErrNotFound, got %v", err)
	}
	if err := store.PushTokens().DeleteByToken(globexCtx, "apns-acme-token-1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex DeleteByToken acme token: want ErrNotFound, got %v", err)
	}

	// Verify explicit AccountID mismatch in item payload fails closed with ErrConflict.
	if err := store.Grants().Put(globexCtx, Grant{
		ID: NewULID(), AccountID: conformance.AcmeAccountID, UserID: testGlobexUserID, Role: "member", ScopeType: "account", ScopeID: "globex", GrantedBy: "seed", CreatedAt: now,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("Put with mismatched AccountID: want ErrConflict, got %v", err)
	}

	// Verify all acme rows survived untouched.
	if _, err := store.Memberships().Get(acmeCtx, memID); err != nil {
		t.Fatalf("acme membership damaged: %v", err)
	}
	if gotKey, err := store.APIKeys().Get(acmeCtx, keyID); err != nil || gotKey.Name != "acme-ci" {
		t.Fatalf("acme api_key damaged: got=%+v err=%v", gotKey, err)
	}
	if gotProv, err := store.OIDCProviders().Get(acmeCtx, provID); err != nil || gotProv.Issuer != "https://acme.okta.test" {
		t.Fatalf("acme oidc_provider damaged: got=%+v err=%v", gotProv, err)
	}
	if _, err := store.PushTokens().Get(acmeCtx, ptID); err != nil {
		t.Fatalf("acme push_token damaged: %v", err)
	}
}

func runDomainHelpersAndErrors(t *testing.T, store *Store) {
	t.Helper()
	seedAccountsAndUsers(t, store)

	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, conformance.AcmeAccountID)
	globexCtx := ports.WithAccount(ctx, conformance.GlobexAccountID)
	now := time.Date(2026, 12, 12, 12, 0, 0, 500000000, time.UTC)

	// Account GetBySlug + duplicate slug conflict.
	acct, err := store.Accounts().GetBySlug(ctx, "acme")
	if err != nil || acct.ID != conformance.AcmeAccountID {
		t.Fatalf("GetBySlug(acme): got=%+v err=%v", acct, err)
	}
	if err := store.Accounts().Put(ctx, Account{ID: NewULID(), Name: "Dup", Slug: "acme", PlanID: "free", CreatedAt: now}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("duplicate account slug: want ErrConflict, got %v", err)
	}

	// User GetByEmail + BindIDPSubjectCAS + GetByIDPSubject.
	u, err := store.Users().GetByEmail(ctx, "owner@acme.test")
	if err != nil || u.ID != testAcmeUserID {
		t.Fatalf("GetByEmail: got=%+v err=%v", u, err)
	}
	if err := store.Users().BindIDPSubjectCAS(ctx, testAcmeUserID, "fake", "sub-owner-1"); err != nil {
		t.Fatalf("first BindIDPSubjectCAS: %v", err)
	}
	// Re-binding identical (idp, subject) is idempotent.
	if err := store.Users().BindIDPSubjectCAS(ctx, testAcmeUserID, "fake", "sub-owner-1"); err != nil {
		t.Fatalf("idempotent BindIDPSubjectCAS: %v", err)
	}
	// Binding a different subject must return ErrConflict.
	if err := store.Users().BindIDPSubjectCAS(ctx, testAcmeUserID, "fake", "sub-hijack"); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("conflicting BindIDPSubjectCAS: want ErrConflict, got %v", err)
	}
	// Unknown user must return ErrNotFound.
	if err := store.Users().BindIDPSubjectCAS(ctx, NewULID(), "fake", "sub-unknown"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("missing user BindIDPSubjectCAS: want ErrNotFound, got %v", err)
	}
	gotBySub, err := store.Users().GetByIDPSubject(ctx, "fake", "sub-owner-1")
	if err != nil || gotBySub.ID != testAcmeUserID {
		t.Fatalf("GetByIDPSubject: got=%+v err=%v", gotBySub, err)
	}

	// Membership ListByUser across accounts.
	m1 := NewULID()
	m2 := NewULID()
	if err := store.Memberships().Put(acmeCtx, Membership{ID: m1, UserID: testAcmeUserID, CreatedAt: now}); err != nil {
		t.Fatalf("Put acme membership: %v", err)
	}
	if err := store.Memberships().Put(globexCtx, Membership{ID: m2, UserID: testAcmeUserID, CreatedAt: now}); err != nil {
		t.Fatalf("Put globex membership: %v", err)
	}
	userMems, err := store.Memberships().ListByUser(ctx, testAcmeUserID)
	if err != nil || len(userMems) != 2 {
		t.Fatalf("ListByUser: want 2 memberships, got %d err=%v", len(userMems), err)
	}

	// Session GetByRefreshHash + Revoke + FK violation.
	sessID := NewULID()
	if err := store.Sessions().Put(ctx, Session{
		ID: sessID, UserID: testAcmeUserID, AccountID: conformance.AcmeAccountID, RefreshHash: "sha256:refresh-1", ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("Put session: %v", err)
	}
	gotSess, err := store.Sessions().GetByRefreshHash(ctx, "sha256:refresh-1")
	if err != nil || gotSess.ID != sessID || gotSess.RevokedAt != nil {
		t.Fatalf("GetByRefreshHash: got=%+v err=%v", gotSess, err)
	}
	revTime := now.Add(10 * time.Minute)
	if err := store.Sessions().Revoke(ctx, sessID, revTime); err != nil {
		t.Fatalf("Revoke session: %v", err)
	}
	gotSess, err = store.Sessions().Get(ctx, sessID)
	if err != nil || gotSess.RevokedAt == nil || !gotSess.RevokedAt.Equal(normTime(revTime)) {
		t.Fatalf("RevokedAt mismatch: got=%+v err=%v", gotSess, err)
	}
	if err := store.Sessions().Put(ctx, Session{
		ID: NewULID(), UserID: NewULID(), AccountID: conformance.AcmeAccountID, RefreshHash: "sha256:bad-fk", ExpiresAt: now.Add(time.Hour),
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("session FK violation: want ErrInvalidInput, got %v", err)
	}

	// APIKey JSONB scopes round-trip, GetByKeyHash, TouchLastUsed, unique key_hash conflict.
	keyID := NewULID()
	if err := store.APIKeys().Put(acmeCtx, APIKey{
		ID: keyID, Name: "deploy-key", KeyHash: "sha256:key-1", Scopes: StringSliceJSON{"bots:read", "runs:write"}, CreatedAt: now,
	}); err != nil {
		t.Fatalf("Put api_key: %v", err)
	}
	gotKey, err := store.APIKeys().GetByKeyHash(ctx, "sha256:key-1")
	if err != nil || gotKey.ID != keyID || !reflect.DeepEqual([]string(gotKey.Scopes), []string{"bots:read", "runs:write"}) {
		t.Fatalf("GetByKeyHash: got=%+v err=%v", gotKey, err)
	}
	// Idempotent re-Put with identical values must succeed.
	if err := store.APIKeys().Put(acmeCtx, gotKey); err != nil {
		t.Fatalf("idempotent re-Put api_key: %v", err)
	}
	usedAt := now.Add(5 * time.Minute)
	if err := store.APIKeys().TouchLastUsed(acmeCtx, keyID, usedAt); err != nil {
		t.Fatalf("TouchLastUsed: %v", err)
	}
	gotKey, err = store.APIKeys().Get(acmeCtx, keyID)
	if err != nil || gotKey.LastUsedAt == nil || !gotKey.LastUsedAt.Equal(normTime(usedAt)) {
		t.Fatalf("LastUsedAt mismatch: got=%+v err=%v", gotKey, err)
	}
	if err := store.APIKeys().Put(globexCtx, APIKey{
		ID: NewULID(), Name: "dup-hash", KeyHash: "sha256:key-1", Scopes: StringSliceJSON{}, CreatedAt: now,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("duplicate key_hash: want ErrConflict, got %v", err)
	}

	// OIDCProvider boolean filter & redirect_uris JSON round-trip.
	p1 := NewULID()
	p2 := NewULID()
	if err := store.OIDCProviders().Put(acmeCtx, OIDCProvider{
		ID: p1, IDP: "fake", Issuer: "https://hugo.localtest.me/fake/idp", ClientID: "hugo-web",
		RedirectURIs: StringSliceJSON{"https://hugo.localtest.me/cb1", "https://hugo.localtest.me/cb2"}, Enabled: true,
	}); err != nil {
		t.Fatalf("Put oidc p1: %v", err)
	}
	if err := store.OIDCProviders().Put(acmeCtx, OIDCProvider{
		ID: p2, IDP: "disabled-idp", Issuer: "https://disabled.test", ClientID: "hugo-web",
		RedirectURIs: StringSliceJSON{}, Enabled: false,
	}); err != nil {
		t.Fatalf("Put oidc p2: %v", err)
	}
	enabledPage, err := store.OIDCProviders().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"enabled": "true"}})
	if err != nil || len(enabledPage.Items) != 1 || enabledPage.Items[0].ID != p1 {
		t.Fatalf("OIDCProviders enabled=true filter: got=%+v err=%v", enabledPage, err)
	}
	if _, err := store.OIDCProviders().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"enabled": "notabool"}}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("invalid bool filter: want ErrInvalidInput, got %v", err)
	}
	if _, err := store.OIDCProviders().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"secret_ref": "x"}}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("disallowed filter key secret_ref: want ErrInvalidInput, got %v", err)
	}
	if _, err := store.OIDCProviders().List(acmeCtx, ports.ListOpts{Cursor: "!!!not-base64!!!"}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("malformed cursor: want ErrInvalidInput, got %v", err)
	}

	// SSOState Put, Get, Consume (single-use + microsecond expiry boundary), PruneExpired.
	payload := []byte(`{"nonce":"n1","verifier":"v1"}`)
	if err := store.SSOStates().Put(ctx, SSOState{
		State:     "state-live",
		Pending:   payload,
		ExpiresAt: now.Add(500 * time.Microsecond),
	}); err != nil {
		t.Fatalf("Put sso_state live: %v", err)
	}
	if err := store.SSOStates().Put(ctx, SSOState{
		State:     "state-expired",
		Pending:   payload,
		ExpiresAt: now.Add(-500 * time.Microsecond),
	}); err != nil {
		t.Fatalf("Put sso_state expired: %v", err)
	}
	consumed, err := store.SSOStates().Consume(ctx, "state-live", now)
	if err != nil || consumed.State != "state-live" || !bytes.Equal(consumed.Pending, payload) {
		t.Fatalf("Consume live state: got=%+v err=%v", consumed, err)
	}
	// Replay of consumed state must fail with ErrNotFound.
	if _, err := store.SSOStates().Consume(ctx, "state-live", now); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("replay Consume: want ErrNotFound, got %v", err)
	}
	// Expired state cannot be consumed.
	if _, err := store.SSOStates().Consume(ctx, "state-expired", now); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expired Consume: want ErrNotFound, got %v", err)
	}
	pruned, err := store.SSOStates().PruneExpired(ctx, now)
	if err != nil || pruned != 1 {
		t.Fatalf("PruneExpired: want 1, got %d err=%v", pruned, err)
	}

	// CasbinRule Add, List, Delete, ReplaceAll.
	v0, v1, v2, v3 := "role:owner", "*", "bots", "write"
	r1, err := store.CasbinRules().Add(ctx, CasbinRule{PType: "p", V0: &v0, V1: &v1, V2: &v2, V3: &v3})
	if err != nil || r1.ID <= 0 {
		t.Fatalf("Add casbin_rule: got=%+v err=%v", r1, err)
	}
	rules, err := store.CasbinRules().List(ctx)
	if err != nil || len(rules) != 1 || rules[0].ID != r1.ID {
		t.Fatalf("List casbin_rule: got=%+v err=%v", rules, err)
	}
	if err := store.CasbinRules().ReplaceAll(ctx, []CasbinRule{
		{PType: "p", V0: &v0, V1: &v1, V2: &v2, V3: &v3},
		{PType: "g", V0: &v0, V1: &v0, V2: &v1},
	}); err != nil {
		t.Fatalf("ReplaceAll casbin_rule: %v", err)
	}
	rules, err = store.CasbinRules().List(ctx)
	if err != nil || len(rules) != 2 {
		t.Fatalf("List after ReplaceAll: want 2, got %d err=%v", len(rules), err)
	}
	if err := store.CasbinRules().Delete(ctx, rules[0].ID); err != nil {
		t.Fatalf("Delete casbin_rule: %v", err)
	}
	if err := store.CasbinRules().Delete(ctx, rules[0].ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("second Delete casbin_rule: want ErrNotFound, got %v", err)
	}

	// Nested InTx savepoint rollback keeps outer transaction intact.
	outerID := NewULID()
	innerID := NewULID()
	innerErr := errors.New("rollback inner savepoint")
	if err := store.InTx(acmeCtx, func(outerCtx context.Context) error {
		if err := store.SSOGroupMappings().Put(outerCtx, SSOGroupMapping{
			ID: outerID, IDP: "fake", IDPGroup: "outer", Role: "member", ScopeType: "account", ScopeID: "acme",
		}); err != nil {
			return err
		}
		err := store.InTx(outerCtx, func(innerCtx context.Context) error {
			if err := store.SSOGroupMappings().Put(innerCtx, SSOGroupMapping{
				ID: innerID, IDP: "fake", IDPGroup: "inner", Role: "admin", ScopeType: "account", ScopeID: "acme",
			}); err != nil {
				return err
			}
			return innerErr
		})
		if !errors.Is(err, innerErr) {
			return errors.New("expected inner savepoint error")
		}
		return nil
	}); err != nil {
		t.Fatalf("outer InTx failed after inner savepoint rollback: %v", err)
	}
	if _, err := store.SSOGroupMappings().Get(acmeCtx, outerID); err != nil {
		t.Fatalf("outer tx item missing after inner rollback: %v", err)
	}
	if _, err := store.SSOGroupMappings().Get(acmeCtx, innerID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("inner savepoint item leaked: want ErrNotFound, got %v", err)
	}

	// PushToken DeleteByToken.
	ptID := NewULID()
	if err := store.PushTokens().Put(acmeCtx, PushToken{
		ID: ptID, UserID: testAcmeUserID, Platform: "fcm", Token: "fcm-tok-del", CreatedAt: now,
	}); err != nil {
		t.Fatalf("Put push_token: %v", err)
	}
	if err := store.PushTokens().DeleteByToken(acmeCtx, "fcm-tok-del"); err != nil {
		t.Fatalf("DeleteByToken: %v", err)
	}
	if _, err := store.PushTokens().Get(acmeCtx, ptID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get after DeleteByToken: want ErrNotFound, got %v", err)
	}
}

func snapshotSQLiteSchema(t *testing.T, store *Store) []string {
	t.Helper()
	rows, err := store.SQLDB().QueryContext(
		context.Background(),
		"SELECT type, name, tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name",
	)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var typ, name, tbl, ddl string
		if err := rows.Scan(&typ, &name, &tbl, &ddl); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		out = append(out, typ+"|"+name+"|"+tbl+"|"+ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows sqlite_master: %v", err)
	}
	sort.Strings(out)
	return out
}

// TestAC1_DB_CORE_Conformance_SQLite covers AC-1 on SQLite (Postgres half runs
// in TestAC1_DB_CORE_Conformance_Postgres under -tags db).
func TestAC1_DB_CORE_Conformance_SQLite(t *testing.T) {
	runAllCoreConformance(t, func(t *testing.T) *Store {
		return openTestSQLiteStore(t, nil)
	})
}

// TestAC2_DB_CORE_CrossTenantReadReturnsNotFound_SQLite covers AC-2 on SQLite.
func TestAC2_DB_CORE_CrossTenantReadReturnsNotFound_SQLite(t *testing.T) {
	store := openTestSQLiteStore(t, nil)
	runCrossTenantIsolation(t, store)
}

// TestAC3_DB_CORE_MigrationIdempotent_SQLite covers AC-3 on SQLite.
func TestAC3_DB_CORE_MigrationIdempotent_SQLite(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "idem.db")
	store, err := Open(context.Background(), Config{
		Dialect: DialectSQLite,
		DSN:     dsn,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	snap1 := snapshotSQLiteSchema(t, store)
	if len(snap1) == 0 {
		t.Fatalf("expected non-empty SQLite schema snapshot")
	}

	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	snap2 := snapshotSQLiteSchema(t, store)
	if !reflect.DeepEqual(snap1, snap2) {
		t.Fatalf("SQLite schema changed after second Migrate:\nbefore=%v\nafter=%v", snap1, snap2)
	}
}

// TestAC4_DB_CORE_CleanCheckoutContractsAndTelemetry covers AC-4: embedded
// 0001_core.sql invariants, ULID generation, secret-free error/log redaction,
// and WireApp composition-root registration.
func TestAC4_DB_CORE_CleanCheckoutContractsAndTelemetry(t *testing.T) {
	// 1. Verify embedded 0001_core.sql defines all 11 tables idempotently.
	raw, err := fs.ReadFile(db.CloudMigrations(), "0001_core.sql")
	if err != nil {
		t.Fatalf("read embedded 0001_core.sql: %v", err)
	}
	sqlText := string(raw)
	expectedTables := []string{
		"accounts", "users", "memberships", "grants", "sessions",
		"api_keys", "oidc_providers", "sso_group_mappings",
		"sso_states", "casbin_rule", "push_tokens",
	}
	for _, tbl := range expectedTables {
		wantCreate := "CREATE TABLE IF NOT EXISTS " + tbl + " ("
		if !strings.Contains(sqlText, wantCreate) {
			t.Errorf("0001_core.sql missing idempotent DDL %q", wantCreate)
		}
	}
	createRe := regexp.MustCompile(`(?i)^\s*CREATE\s+(?:UNIQUE\s+)?(?:TABLE|INDEX)\b`)
	for _, line := range strings.Split(sqlText, "\n") {
		if createRe.MatchString(line) && !strings.Contains(strings.ToUpper(line), "IF NOT EXISTS") {
			t.Errorf("0001_core.sql contains non-idempotent CREATE without IF NOT EXISTS: %q", line)
		}
	}

	// 2. Verify ULID generator produces valid, distinct 26-char Crockford ULIDs.
	id1 := NewULID()
	id2 := NewULID()
	if !IsValidULID(id1) || !IsValidULID(id2) || id1 == id2 {
		t.Fatalf("NewULID invalid or duplicate: id1=%q id2=%q", id1, id2)
	}
	if IsValidULID("too-short") {
		t.Fatalf("IsValidULID accepted short string")
	}

	// 3. Verify invalid/unreachable DSN errors never echo credentials.
	const secretPw = "SuperSecretPGPass998877"
	_, err = Open(context.Background(), Config{
		Dialect: DialectPostgres,
		DSN:     "postgres://hugo:" + secretPw + "@127.0.0.1:1/hugo?sslmode=disable&connect_timeout=1",
	})
	if err == nil {
		t.Fatalf("expected error connecting to closed port")
	}
	if strings.Contains(err.Error(), secretPw) {
		t.Fatalf("Open error leaked password: %v", err)
	}

	_, err = Open(context.Background(), Config{
		Dialect: DialectPostgres,
		DSN:     "://bad:" + secretPw + "@[host",
	})
	if err == nil || strings.Contains(err.Error(), secretPw) {
		t.Fatalf("invalid DSN error missing or leaked password: %v", err)
	}

	// 4. Verify structured db.db_core log event fields & zero secret leakage.
	var logBuf bytes.Buffer
	h := telemetry.NewLogHandler("hugo-cloud-api",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithLogMinLevel(slog.LevelInfo),
		telemetry.WithDisableOTelLogBridge(),
	)
	logger := slog.New(h)
	store := openTestSQLiteStore(t, logger)
	seedAccountsAndUsers(t, store)

	acmeCtx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
	globexCtx := ports.WithAccount(context.Background(), conformance.GlobexAccountID)
	const secretHash = "sha256:never-log-key-hash-secret"
	keyID := NewULID()
	if err := store.APIKeys().Put(acmeCtx, APIKey{
		ID: keyID, Name: "k1", KeyHash: secretHash, Scopes: StringSliceJSON{"read"}, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("Put api_key: %v", err)
	}
	// Trigger a cross-tenant conflict log event.
	_ = store.APIKeys().Put(globexCtx, APIKey{
		ID: keyID, Name: "k2", KeyHash: "sha256:other", Scopes: StringSliceJSON{"read"}, CreatedAt: time.Now().UTC(),
	})

	rawLogs := logBuf.String()
	if strings.Contains(rawLogs, secretHash) || strings.Contains(rawLogs, "owner@acme.test") {
		t.Fatalf("db.db_core logs leaked sensitive data: %s", rawLogs)
	}
	foundEvent := false
	for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if rec["msg"] == "db.db_core" {
			foundEvent = true
			for _, reqField := range []string{"ts", "level", "msg", "service", "version", "commit", "account_id", "outcome"} {
				if _, ok := rec[reqField]; !ok {
					t.Errorf("db.db_core log missing required field %q: %v", reqField, rec)
				}
			}
		}
	}
	if !foundEvent {
		t.Fatalf("expected at least one db.db_core log record, got: %s", rawLogs)
	}

	// 5. Verify WireApp registers Tx and all 11 core repos lazily without needing live DB.
	testApp, err := app.New(context.Background(), app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		DatabaseURL: "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable",
	}, app.WithRegistrations(WireApp))
	if err != nil {
		t.Fatalf("app.New with WireApp: %v", err)
	}
	defer func() { _ = testApp.Close(context.Background()) }()

	if testApp.Tx == nil {
		t.Fatalf("WireApp did not set App.Tx")
	}
	for _, name := range []string{
		"core.store", "core.accounts", "core.users", "core.memberships",
		"core.grants", "core.sessions", "core.api_keys", "core.oidc_providers",
		"core.sso_group_mappings", "core.sso_states", "core.casbin_rules", "core.push_tokens",
	} {
		if _, ok := testApp.Repos.Lookup(name); !ok {
			t.Errorf("WireApp missing registered repo %q", name)
		}
	}
}
