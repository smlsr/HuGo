package seed_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	"github.com/hugo-ai/hugo/internal/seed"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
)

func TestCR022_PasswordCredentialsManifestVerifiesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	store, sqliteStore, _, logger := openSeedOpsSQLite(t)

	manifestsDir := filepath.Join("..", "..", "seed", "manifests")
	runner, err := seed.NewRunner(sqliteStore, seed.WithFS(os.DirFS(manifestsDir)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(ctx, seed.RunOptions{Env: "local"})
	if err != nil {
		t.Fatalf("Run #1 (local): %v", err)
	}
	if r1.RowsChanged == 0 {
		t.Fatalf("expected Run #1 to change rows")
	}

	// Verify all 4 local dev personas have valid Argon2id hashes for HugoLocalDev!2026.
	rows, err := store.SQLDB().QueryContext(ctx, `SELECT user_id, username, password_hash, must_change_password FROM user_password_credentials ORDER BY username ASC`)
	if err != nil {
		t.Fatalf("query user_password_credentials: %v", err)
	}
	defer func() { _ = rows.Close() }()

	gotUsers := make(map[string]string)
	for rows.Next() {
		var uid, username, hash string
		var mustChange bool
		if err := rows.Scan(&uid, &username, &hash, &mustChange); err != nil {
			t.Fatalf("scan credential: %v", err)
		}
		if mustChange {
			t.Fatalf("expected must_change_password=false for %s", username)
		}
		ok, err := passwordauth.VerifyPassword("HugoLocalDev!2026", hash)
		if err != nil || !ok {
			t.Fatalf("seeded Argon2id hash for %s did not verify: ok=%v err=%v", username, ok, err)
		}
		gotUsers[username] = strings.TrimSpace(uid)
	}
	for _, want := range []string{"acme-admin", "member", "owner", "platform-admin"} {
		if _, ok := gotUsers[want]; !ok {
			t.Fatalf("missing seeded password credential for username %q (got=%v)", want, gotUsers)
		}
	}

	// Run #2 must be completely idempotent (0 rows changed).
	r2, err := runner.Run(ctx, seed.RunOptions{Env: "local"})
	if err != nil {
		t.Fatalf("Run #2 (local): %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 changed %d rows, want 0", r2.RowsChanged)
	}
}

func TestCR022_CloudEnvSkipsFakeOIDCAndReconcilesGoogleAndBootstrapAdmin(t *testing.T) {
	ctx := context.Background()
	store, sqliteStore, _, logger := openSeedOpsSQLite(t)

	manifestsDir := filepath.Join("..", "..", "seed", "manifests")
	runner, err := seed.NewRunner(sqliteStore, seed.WithFS(os.DirFS(manifestsDir)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	const (
		realGoogleClientID = "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com"
		cloudBaseURL       = "https://hugoai.smldev.net"
		gcpProject         = "hugo-517401"
		bootstrapPW        = "CloudBootstrapSecret!2026"
	)

	envMap := map[string]string{
		"HUGO_GOOGLE_OIDC_CLIENT_ID":    realGoogleClientID,
		"HUGO_BOOTSTRAP_ADMIN_PASSWORD": bootstrapPW,
	}
	lookup := func(k string) (string, bool) {
		v, ok := envMap[k]
		return v, ok
	}

	opts := seed.RunOptions{
		Env:        "dev",
		BaseURL:    cloudBaseURL,
		GCPProject: gcpProject,
		LookupEnv:  lookup,
	}

	r1, err := runner.Run(ctx, opts)
	if err != nil {
		t.Fatalf("Run #1 (dev): %v", err)
	}

	// Verify 050-oidc and 284-password-credentials were skipped in dev.
	for _, m := range r1.Manifests {
		if m.Manifest == "050-oidc" || m.Manifest == "284-password-credentials" {
			t.Fatalf("manifest %q should have been skipped in dev", m.Manifest)
		}
	}

	// Verify zero `fake` OIDC providers exist and `google` carries the real cloud client_id,
	// canonical issuer, GSM secret_ref, and cloud redirect_uris.
	var fakeCount int
	if err := store.SQLDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM oidc_providers WHERE LOWER(idp) = 'fake'`).Scan(&fakeCount); err != nil {
		t.Fatalf("count fake oidc: %v", err)
	}
	if fakeCount != 0 {
		t.Fatalf("fakeCount=%d want 0 in dev", fakeCount)
	}

	var issuer, clientID, secretRef, redirectsRaw string
	var enabled bool
	if err := store.SQLDB().QueryRowContext(ctx,
		`SELECT issuer, client_id, secret_ref, redirect_uris, enabled FROM oidc_providers WHERE idp = 'google'`,
	).Scan(&issuer, &clientID, &secretRef, &redirectsRaw, &enabled); err != nil {
		t.Fatalf("query google oidc_provider: %v", err)
	}
	if issuer != googlejitstore.GoogleAccountsIssuer {
		t.Fatalf("issuer=%q want %q", issuer, googlejitstore.GoogleAccountsIssuer)
	}
	if clientID != realGoogleClientID {
		t.Fatalf("client_id=%q want %q", clientID, realGoogleClientID)
	}
	wantRef := "gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-secret/versions/latest"
	if secretRef != wantRef {
		t.Fatalf("secret_ref=%q want %q", secretRef, wantRef)
	}
	if !enabled {
		t.Fatalf("expected google provider enabled=true when real client_id is configured")
	}
	var redirects []string
	if err := json.Unmarshal([]byte(redirectsRaw), &redirects); err != nil {
		t.Fatalf("unmarshal redirect_uris %q: %v", redirectsRaw, err)
	}
	wantRedirects := []string{
		cloudBaseURL + "/api/v1/auth/sso/callback",
		cloudBaseURL + "/",
	}
	if !slices.Equal(redirects, wantRedirects) {
		t.Fatalf("redirect_uris=%v want %v", redirects, wantRedirects)
	}

	// Re-run in dev must report 0 rows changed (cloud transform is fully idempotent).
	r2, err := runner.Run(ctx, opts)
	if err != nil {
		t.Fatalf("Run #2 (dev): %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 (dev) changed %d rows, want 0", r2.RowsChanged)
	}

	// Test PurgeFakeOIDCProvidersTx removes pre-existing fake rows without touching google.
	tx, err := store.SQLDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO oidc_providers
		(id, account_id, idp, issuer, client_id, redirect_uris, enabled)
		VALUES ('01J000000000000000000FAKE1', '01J0000000000000000000ACME', 'fake', 'https://hugo-fakes:8080/fake/idp', 'hugo-web', '[]', 1)`); err != nil {
		t.Fatalf("insert lingering fake row: %v", err)
	}
	purged, err := seed.PurgeFakeOIDCProvidersTx(ctx, tx)
	if err != nil {
		t.Fatalf("PurgeFakeOIDCProvidersTx: %v", err)
	}
	if purged != 1 {
		t.Fatalf("purged=%d want 1", purged)
	}

	// Test UpsertBootstrapAdminTx creates admin + owner + platform-admin credentials and platform_admins row.
	changed1, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, opts)
	if err != nil {
		t.Fatalf("UpsertBootstrapAdminTx #1: %v", err)
	}
	if !changed1 {
		t.Fatalf("expected UpsertBootstrapAdminTx #1 changed=true")
	}

	// Second call with the same password must be a 0-change idempotent no-op.
	changed2, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, opts)
	if err != nil {
		t.Fatalf("UpsertBootstrapAdminTx #2: %v", err)
	}
	if changed2 {
		t.Fatalf("expected UpsertBootstrapAdminTx #2 changed=false")
	}

	var bootstrapHash string
	if err := tx.QueryRowContext(ctx,
		`SELECT password_hash FROM user_password_credentials WHERE username = 'admin'`,
	).Scan(&bootstrapHash); err != nil {
		t.Fatalf("query bootstrap admin credential: %v", err)
	}
	if ok, err := passwordauth.VerifyPassword(bootstrapPW, bootstrapHash); err != nil || !ok {
		t.Fatalf("bootstrap admin hash verify failed: ok=%v err=%v", ok, err)
	}

	var paCount int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM platform_admins WHERE user_id = ? AND status = 'active'`,
		seed.BootstrapAdminUserID,
	).Scan(&paCount); err != nil {
		t.Fatalf("query platform_admins: %v", err)
	}
	if paCount != 1 {
		t.Fatalf("bootstrap admin platform_admins count=%d want 1", paCount)
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}
}

func TestCR022_CloudEnvDisablesGoogleWhenClientIDMissingOrPlaceholder(t *testing.T) {
	ctx := context.Background()
	store, sqliteStore, _, logger := openSeedOpsSQLite(t)

	manifestsDir := filepath.Join("..", "..", "seed", "manifests")
	runner, err := seed.NewRunner(sqliteStore, seed.WithFS(os.DirFS(manifestsDir)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	_, err = runner.Run(ctx, seed.RunOptions{
		Env:     "prod",
		BaseURL: "https://app.hugo.example",
		LookupEnv: func(k string) (string, bool) {
			if k == "HUGO_GOOGLE_OIDC_CLIENT_ID" {
				return "hugo-web-google-placeholder.apps.googleusercontent.com", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatalf("Run (prod): %v", err)
	}

	var enabled bool
	if err := store.SQLDB().QueryRowContext(ctx,
		`SELECT enabled FROM oidc_providers WHERE idp = 'google'`,
	).Scan(&enabled); err != nil {
		t.Fatalf("query google enabled: %v", err)
	}
	if enabled {
		t.Fatalf("expected google provider enabled=false when client_id is a placeholder")
	}
}
