package profile_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	profilestore "github.com/hugo-ai/hugo/internal/store/profile"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time                         { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func openTestStore(t *testing.T, now time.Time) *profilestore.Store {
	t.Helper()
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "profile.sqlite")
	st, err := profilestore.Open(ctx, profilestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dsn,
		Clock:   fixedClock{t: now},
	})
	if err != nil {
		t.Fatalf("open profile store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// Applying EnsureSchema twice verifies idempotent expand-only migration.
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema #1: %v", err)
	}
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema #2: %v", err)
	}
	return st
}

func seedFixture(t *testing.T, st *profilestore.Store, now time.Time) {
	t.Helper()
	db := st.DB()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000A01", "Acme", "acme", "team", now}},
		{`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000A02", "Globex", "globex", "team", now}},
		{`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, locale, timezone, bio, job_title, notification_preferences, profile_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000001", "owner@acme.test", "Acme Owner", "sso", "google", "google-sub-secret-1", "active", "en-US", "America/New_York", "Platform owner", "Founder", `{"reauth_alerts":true,"approval_alerts":true,"system_alerts":true}`, 1, now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000002", "admin@acme.test", "Acme Admin", "sso", "fake", "fake-sub-2", "active", now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000006", "owner@globex.test", "Globex Owner", "sso", "fake", "fake-sub-6", "active", now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			[]any{"01J0000000000000000000M001", "01J00000000000000000000A01", "01J00000000000000000000001", now}},
		{`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			[]any{"01J0000000000000000000M002", "01J00000000000000000000A01", "01J00000000000000000000002", now}},
		{`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			[]any{"01J0000000000000000000M006", "01J00000000000000000000A02", "01J00000000000000000000006", now}},
		{`INSERT INTO oidc_providers (id, account_id, idp, issuer, client_id, secret_ref, redirect_uris, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000P001", "01J00000000000000000000A01", "google", "https://accounts.google.com", "client-google", "vault://oidc/google-super-secret", `["https://hugo.localtest.me/auth/callback"]`, 1}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S001", "01J00000000000000000000001", "01J00000000000000000000A01", "sha256:refresh-secret-hash-1", now.Add(24 * time.Hour), nil}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S002", "01J00000000000000000000001", "01J00000000000000000000A01", "sha256:refresh-secret-hash-2", now.Add(48 * time.Hour), nil}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S003", "01J00000000000000000000001", "01J00000000000000000000A01", "sha256:expired-secret-hash", now.Add(-time.Minute), nil}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S004", "01J00000000000000000000002", "01J00000000000000000000A01", "sha256:other-user-hash", now.Add(24 * time.Hour), nil}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S006", "01J00000000000000000000006", "01J00000000000000000000A02", "sha256:other-tenant-hash", now.Add(24 * time.Hour), nil}},
	}
	for _, s := range stmts {
		if err := db.Exec(s.sql, s.args...).Error; err != nil {
			t.Fatalf("seed statement %q failed: %v", s.sql, err)
		}
	}
}

func TestProfileGetUpdateAndTenantIsolation(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	st := openTestStore(t, now)
	seedFixture(t, st, now)
	ctx := context.Background()

	prof, err := st.GetProfile(ctx, "01J00000000000000000000A01", "01J00000000000000000000001")
	if err != nil {
		t.Fatalf("GetProfile: %v", err)
	}
	if prof.Email != "owner@acme.test" {
		t.Fatalf("email = %q, want owner@acme.test", prof.Email)
	}
	if prof.ProfileVersion != 1 {
		t.Fatalf("profile_version = %d, want 1", prof.ProfileVersion)
	}

	// Cross-tenant read must return ErrNotFound.
	if _, err := st.GetProfile(ctx, "01J00000000000000000000A02", "01J00000000000000000000001"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetProfile err = %v, want ErrNotFound", err)
	}

	newName := "Ada Lovelace"
	newTZ := "Europe/London"
	quietStart := "22:00"
	quietEnd := "07:00"
	sysAlerts := false
	updated, err := st.UpdateProfile(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", profilestore.ProfilePatch{
		DisplayName:          profilestore.PatchField[string]{Set: true, Value: &newName},
		Timezone:             profilestore.PatchField[string]{Set: true, Value: &newTZ},
		HasNotificationPrefs: true,
		NotificationPreferences: &profilestore.NotificationPreferencesRecord{
			SystemAlerts:    &sysAlerts,
			QuietHoursStart: &quietStart,
			QuietHoursEnd:   &quietEnd,
		},
	})
	if err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	if updated.Email != "owner@acme.test" {
		t.Fatalf("email unexpectedly changed to %q", updated.Email)
	}
	if updated.DisplayName == nil || *updated.DisplayName != "Ada Lovelace" {
		t.Fatalf("display_name = %v, want Ada Lovelace", updated.DisplayName)
	}
	if updated.Timezone == nil || *updated.Timezone != "Europe/London" {
		t.Fatalf("timezone = %v, want Europe/London", updated.Timezone)
	}
	if updated.ProfileVersion != 2 {
		t.Fatalf("profile_version = %d, want 2", updated.ProfileVersion)
	}
	if updated.NotificationPreferences == nil || updated.NotificationPreferences.ReauthAlerts == nil || !*updated.NotificationPreferences.ReauthAlerts {
		t.Fatalf("expected existing reauth_alerts=true to be preserved during partial merge")
	}
	if updated.NotificationPreferences.SystemAlerts == nil || *updated.NotificationPreferences.SystemAlerts {
		t.Fatalf("expected system_alerts=false after patch")
	}
}

func TestAuthMethodsAndTokenPaginationAndRevocation(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	st := openTestStore(t, now)
	seedFixture(t, st, now)
	ctx := context.Background()

	methods, err := st.ListAuthMethods(ctx, "01J00000000000000000000A01", "01J00000000000000000000001")
	if err != nil {
		t.Fatalf("ListAuthMethods: %v", err)
	}
	if len(methods) != 1 {
		t.Fatalf("len(methods) = %d, want 1", len(methods))
	}
	if methods[0].ProviderPreset != "google" || methods[0].Email != "owner@acme.test" || !methods[0].Verified {
		t.Fatalf("unexpected auth method: %+v", methods[0])
	}

	page1, err := st.ListTokens(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", profilestore.TokenListOpts{Limit: 1})
	if err != nil {
		t.Fatalf("ListTokens page 1: %v", err)
	}
	if len(page1.Items) != 1 || page1.Items[0].ID != "01J0000000000000000000S001" {
		t.Fatalf("page1 = %+v", page1)
	}
	if page1.NextAfterID != "01J0000000000000000000S001" {
		t.Fatalf("NextAfterID = %q, want 01J0000000000000000000S001", page1.NextAfterID)
	}

	page2, err := st.ListTokens(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", profilestore.TokenListOpts{AfterID: page1.NextAfterID, Limit: 10})
	if err != nil {
		t.Fatalf("ListTokens page 2: %v", err)
	}
	if len(page2.Items) != 1 || page2.Items[0].ID != "01J0000000000000000000S002" || page2.NextAfterID != "" {
		t.Fatalf("page2 = %+v", page2)
	}

	// Cross-user and cross-tenant revocations must return ErrNotFound.
	if err := st.RevokeToken(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", "01J0000000000000000000S004"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-user revoke err = %v, want ErrNotFound", err)
	}
	if err := st.RevokeToken(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", "01J0000000000000000000S006"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant revoke err = %v, want ErrNotFound", err)
	}

	// Own token revocation succeeds and is idempotent.
	if err := st.RevokeToken(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", "01J0000000000000000000S002"); err != nil {
		t.Fatalf("RevokeToken #1: %v", err)
	}
	if err := st.RevokeToken(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", "01J0000000000000000000S002"); err != nil {
		t.Fatalf("RevokeToken #2 (idempotent): %v", err)
	}

	afterRevoke, err := st.ListTokens(ctx, "01J00000000000000000000A01", "01J00000000000000000000001", profilestore.TokenListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("ListTokens after revoke: %v", err)
	}
	if len(afterRevoke.Items) != 1 || afterRevoke.Items[0].ID != "01J0000000000000000000S001" {
		t.Fatalf("afterRevoke = %+v", afterRevoke)
	}
}

func TestNewFromSQLDBAndEnsureLocalPrincipal(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC)

	rawDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	rawDB.SetMaxOpenConns(1)
	rawDB.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = rawDB.Close() })

	st, err := profilestore.NewFromSQLDB(rawDB, corestore.DialectSQLite, profilestore.WithClock(fixedClock{t: now}))
	if err != nil {
		t.Fatalf("NewFromSQLDB: %v", err)
	}
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	if err := st.EnsureLocalPrincipal(ctx, profilestore.LocalPrincipal{
		AccountID: "acme",
		UserID:    "local-owner",
	}); err != nil {
		t.Fatalf("EnsureLocalPrincipal #1: %v", err)
	}

	prof, err := st.GetProfile(ctx, "acme", "local-owner")
	if err != nil {
		t.Fatalf("GetProfile after EnsureLocalPrincipal: %v", err)
	}
	if prof.Email != "local-owner@local.hugo.test" || prof.DisplayName == nil || *prof.DisplayName != "Local Owner" {
		t.Fatalf("unexpected local profile: %+v", prof)
	}

	// Mutate display_name and confirm second EnsureLocalPrincipal preserves it.
	newName := "Edited Local Name"
	if _, err := st.UpdateProfile(ctx, "acme", "local-owner", profilestore.ProfilePatch{
		DisplayName: profilestore.PatchField[string]{Set: true, Value: &newName},
	}); err != nil {
		t.Fatalf("UpdateProfile: %v", err)
	}
	if err := st.EnsureLocalPrincipal(ctx, profilestore.LocalPrincipal{
		AccountID: "acme",
		UserID:    "local-owner",
	}); err != nil {
		t.Fatalf("EnsureLocalPrincipal #2: %v", err)
	}
	prof2, err := st.GetProfile(ctx, "acme", "local-owner")
	if err != nil {
		t.Fatalf("GetProfile #2: %v", err)
	}
	if prof2.DisplayName == nil || *prof2.DisplayName != newName {
		t.Fatalf("EnsureLocalPrincipal overwrote user update: got %v, want %q", prof2.DisplayName, newName)
	}
}
