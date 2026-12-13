package seed_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/seed"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var crockfordULIDRe = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

func TestCR022_BootstrapULIDConstantsAreValidCrockfordBase32(t *testing.T) {
	constants := map[string]string{
		"BootstrapAdminUserID":       seed.BootstrapAdminUserID,
		"BootstrapAdminMembershipID": seed.BootstrapAdminMembershipID,
		"BootstrapAdminGrantID":      seed.BootstrapAdminGrantID,
		"BootstrapPlatformAdminID":   seed.BootstrapPlatformAdminID,
	}
	for name, val := range constants {
		if !crockfordULIDRe.MatchString(val) {
			t.Errorf("%s = %q is not a valid 26-char Crockford Base32 ULID (%s)", name, val, crockfordULIDRe.String())
		}
	}
}

func TestCR022_PasswordCredentialsManifestVerifiesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	store, sqliteStore, _, logger := openSeedOpsSQLite(t)

	manifestsDir := filepath.Join("..", "..", "seed", "manifests")
	runner, err := seed.NewRunner(sqliteStore, seed.WithFS(os.DirFS(manifestsDir)), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// Even when HUGO_BOOTSTRAP_ADMIN_PASSWORD is present in the caller env,
	// local/test seeding keeps 284-password-credentials deterministic & idempotent.
	localOpts := seed.RunOptions{
		Env: "local",
		LookupEnv: func(k string) (string, bool) {
			if k == "HUGO_BOOTSTRAP_ADMIN_PASSWORD" {
				return "ShouldNotOverwriteLocal!2026", true
			}
			return "", false
		},
	}

	r1, err := runner.Run(ctx, localOpts)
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
	r2, err := runner.Run(ctx, localOpts)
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
	// canonical issuer, canonical short GSM secret_ref, and cloud redirect_uris.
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
	wantRef := "gsm:" + googlejitstore.GSMGoogleOIDCClientSecretID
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

	// Test UpsertBootstrapAdminTx creates admin + owner + platform-admin credentials,
	// `scope_type='acct'` acme owner grant, and platform_admins row.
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

	// Verify bootstrap admin grant uses scope_type='acct' (not 'account').
	var g corestore.Grant
	if err := tx.QueryRowContext(ctx,
		`SELECT id, account_id, user_id, role, scope_type, scope_id, granted_by
		 FROM grants WHERE id = ?`,
		seed.BootstrapAdminGrantID,
	).Scan(&g.ID, &g.AccountID, &g.UserID, &g.Role, &g.ScopeType, &g.ScopeID, &g.GrantedBy); err != nil {
		t.Fatalf("query bootstrap admin grant: %v", err)
	}
	if g.ScopeType != authzgrants.ScopeTypeAccount {
		t.Fatalf("bootstrap grant scope_type=%q want %q", g.ScopeType, authzgrants.ScopeTypeAccount)
	}
	rule, err := authzgrants.RuleForGrant(g)
	if err != nil {
		t.Fatalf("RuleForGrant(bootstrap grant): %v", err)
	}
	wantDomain := authzenforcer.DomainForAccount("01J0000000000000000000ACME")
	if rule.Domain != wantDomain || rule.Role != "role:owner" || rule.Subject != "user:"+seed.BootstrapAdminUserID {
		t.Fatalf("RuleForGrant = %+v, want subject=user:%s role=role:owner domain=%s", rule, seed.BootstrapAdminUserID, wantDomain)
	}

	// Verify HUGO_BOOTSTRAP_ADMIN_EMAIL rotation updates users + platform_admins in place
	// without colliding on BootstrapAdminUserID / BootstrapPlatformAdminID PKs.
	envMap["HUGO_BOOTSTRAP_ADMIN_EMAIL"] = "ops-rotated@hugoai.smldev.net"
	changedRot, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, opts)
	if err != nil {
		t.Fatalf("UpsertBootstrapAdminTx (email rotation): %v", err)
	}
	if !changedRot {
		t.Fatalf("expected email rotation changed=true")
	}
	changedRotAgain, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, opts)
	if err != nil {
		t.Fatalf("UpsertBootstrapAdminTx (post-rotation repeat): %v", err)
	}
	if changedRotAgain {
		t.Fatalf("expected post-rotation repeat changed=false")
	}
	var rotatedUserEmail, rotatedPAEmail string
	if err := tx.QueryRowContext(ctx, `SELECT email FROM users WHERE id = ?`, seed.BootstrapAdminUserID).Scan(&rotatedUserEmail); err != nil {
		t.Fatalf("query rotated user email: %v", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT email FROM platform_admins WHERE user_id = ?`, seed.BootstrapAdminUserID).Scan(&rotatedPAEmail); err != nil {
		t.Fatalf("query rotated platform_admin email: %v", err)
	}
	if rotatedUserEmail != "ops-rotated@hugoai.smldev.net" || rotatedPAEmail != "ops-rotated@hugoai.smldev.net" {
		t.Fatalf("rotated emails = (users=%q, platform_admins=%q), want ops-rotated@hugoai.smldev.net", rotatedUserEmail, rotatedPAEmail)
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

	// Verify real Casbin enforcer allows the bootstrap admin on acct:01J0000000000000000000ACME
	// using the grant rule synced from `grants`.
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	enf, err := authzenforcer.NewFromCoreStore(store, "")
	if err != nil {
		t.Fatalf("NewFromCoreStore: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, rule.Subject, rule.Role, rule.Domain); err != nil {
		t.Fatalf("AddGroupingPolicy(%+v): %v", rule, err)
	}
	for _, check := range []struct{ obj, act string }{
		{"bot", "write"},
		{"account", "admin"},
		{"self", "read"},
	} {
		allowed, err := enf.Enforce(ctx, rule.Subject, wantDomain, check.obj, check.act)
		if err != nil || !allowed {
			t.Fatalf("Enforce(%s, %s, %s, %s) = (%v, %v), want (true, nil)", rule.Subject, wantDomain, check.obj, check.act, allowed, err)
		}
	}
}

func TestCR022_BootstrapAdminWithoutAcmeEnsuresPlatformAccountForSessionFK(t *testing.T) {
	ctx := context.Background()
	store, _, _, _ := openSeedOpsSQLite(t)

	// Enforce SQLite foreign keys (mirrors PostgreSQL sessions.account_id REFERENCES accounts(id)).
	if _, err := store.SQLDB().ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatalf("PRAGMA foreign_keys = ON: %v", err)
	}

	tx, err := store.SQLDB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	changed, err := seed.UpsertBootstrapAdminTx(ctx, tx, false, seed.RunOptions{
		Env: "prod",
		LookupEnv: func(k string) (string, bool) {
			if k == "HUGO_BOOTSTRAP_ADMIN_PASSWORD" {
				return "FreshCloudAdmin!2026", true
			}
			return "", false
		},
	})
	if err != nil {
		t.Fatalf("UpsertBootstrapAdminTx (no acme): %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true on fresh DB")
	}

	var platAccountID string
	if err := tx.QueryRowContext(ctx, `SELECT id FROM accounts WHERE LOWER(slug) = 'platform'`).Scan(&platAccountID); err != nil {
		t.Fatalf("query canonical platform account: %v", err)
	}
	if strings.TrimSpace(platAccountID) == "" {
		t.Fatalf("expected non-empty platform account id")
	}

	// Inserting a session bound to platAccountID must succeed with foreign keys ON.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at)
		 VALUES ('01J0000000000000000SESS001', ?, ?, 'hash-fk-ok', CURRENT_TIMESTAMP)`,
		seed.BootstrapAdminUserID, platAccountID,
	); err != nil {
		t.Fatalf("insert session under PRAGMA foreign_keys=ON failed: %v", err)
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

type recordingGSMStub struct {
	vals  map[string]string
	calls []string
}

func (s *recordingGSMStub) Get(_ context.Context, ref string) (string, error) {
	s.calls = append(s.calls, ref)
	if v, ok := s.vals[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (s *recordingGSMStub) Put(_ context.Context, ref, value string) error {
	if s.vals == nil {
		s.vals = make(map[string]string)
	}
	s.vals[ref] = value
	return nil
}

func TestCR022_SeedSecretStoreRoutesEnvAndGSM(t *testing.T) {
	ctx := context.Background()
	gsmStub := &recordingGSMStub{
		vals: map[string]string{
			"gsm:hugo-google-oidc-client-secret":                                         "GOCSPX-short-gsm",
			"gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-secret/versions/1": "GOCSPX-full-gsm",
		},
	}
	envVals := map[string]string{
		"HUGO_GOOGLE_OIDC_CLIENT_SECRET": "GOCSPX-local-env",
	}
	ss := seed.NewSeedSecretStore(func(k string) (string, bool) {
		v, ok := envVals[k]
		return v, ok
	}, gsmStub)

	// env: refs resolve strictly from lookupEnv and NEVER touch GSM.
	gotEnv, err := ss.Get(ctx, "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET")
	if err != nil || gotEnv != "GOCSPX-local-env" {
		t.Fatalf("Get(env:...) = (%q, %v), want (GOCSPX-local-env, nil)", gotEnv, err)
	}
	if _, err := ss.Get(ctx, "env:MISSING_SECRET"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get(env:MISSING_SECRET) err = %v, want ports.ErrNotFound", err)
	}
	if len(gsmStub.calls) != 0 {
		t.Fatalf("env: lookups must not hit GSM, got calls=%v", gsmStub.calls)
	}

	// gsm: short and full resource refs delegate strictly to GSM.
	gotShort, err := ss.Get(ctx, "gsm:hugo-google-oidc-client-secret")
	if err != nil || gotShort != "GOCSPX-short-gsm" {
		t.Fatalf("Get(gsm:short) = (%q, %v), want (GOCSPX-short-gsm, nil)", gotShort, err)
	}
	gotFull, err := ss.Get(ctx, "gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-secret/versions/1")
	if err != nil || gotFull != "GOCSPX-full-gsm" {
		t.Fatalf("Get(gsm:full) = (%q, %v), want (GOCSPX-full-gsm, nil)", gotFull, err)
	}
	if len(gsmStub.calls) != 2 {
		t.Fatalf("expected 2 GSM calls, got %v", gsmStub.calls)
	}
}
