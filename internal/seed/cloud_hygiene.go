package seed

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// EnvSeedPassword optionally overrides the local/test dev seed password for `284-password-credentials.yaml` (`CR-026`).
	EnvSeedPassword = "HUGO_SEED_PASSWORD"
	// DefaultLocalSeedPassword is the documented default local/test seed password (`CR-022`, `CR-026`).
	DefaultLocalSeedPassword = "HugoLocalDev!2026"

	// BootstrapAdminUserID is the deterministic Crockford Base32 ULID for the cloud bootstrap admin user.
	BootstrapAdminUserID = "01J0000000000000000B00TADM"
	// BootstrapAdminMembershipID is the deterministic Crockford Base32 ULID for the bootstrap admin's acme membership.
	BootstrapAdminMembershipID = "01J0000000000000000B00TMEM"
	// BootstrapAdminGrantID is the deterministic Crockford Base32 ULID for the bootstrap admin's acme owner grant.
	BootstrapAdminGrantID = "01J0000000000000000B00TGNT"
	// BootstrapPlatformAdminID is the deterministic Crockford Base32 ULID in platform_admins for the bootstrap admin.
	BootstrapPlatformAdminID = "01J0000000000000000B00TPAD"

	// DefaultBootstrapAdminEmail is used when HUGO_BOOTSTRAP_ADMIN_EMAIL is unset.
	DefaultBootstrapAdminEmail = "admin@hugoai.smldev.net"
	// DefaultBootstrapAdminUsername is used when HUGO_BOOTSTRAP_ADMIN_USERNAME is unset.
	DefaultBootstrapAdminUsername = "admin"

	seedAcmeAccountID     = "01J0000000000000000000ACME"
	seedPlatformAccountID = "01J0000000000000000000PLAT"
	seedOwnerAcmeID       = "01J00000000000000000ACME01"
	seedPlatformAdminID   = "6KRQXBQ7PR79HJ0E2MT76VY48Q"
)

type runOptionsContextKey struct{}

func withRunOptions(ctx context.Context, opts RunOptions) context.Context {
	return context.WithValue(ctx, runOptionsContextKey{}, opts)
}

func runOptionsFromContext(ctx context.Context) RunOptions {
	if ctx == nil {
		return RunOptions{}
	}
	if opts, ok := ctx.Value(runOptionsContextKey{}).(RunOptions); ok {
		return opts
	}
	return RunOptions{}
}

// ShouldSkipManifestForEnv reports whether a manifest must be skipped in env.
// Outside local/test environments:
//   - `050-oidc` (fake IdP pointing at hugo-fakes / .localtest.me) is skipped.
//   - `284-password-credentials` (public local dev password) is skipped; cloud
//     environments provision credentials via `HUGO_BOOTSTRAP_ADMIN_PASSWORD`.
func ShouldSkipManifestForEnv(env, manifestName string) bool {
	if googlejitstore.IsLocalOrTestEnv(env) {
		return false
	}
	switch strings.TrimSpace(manifestName) {
	case "050-oidc", "284-password-credentials":
		return true
	default:
		return false
	}
}

// TransformRecordForEnv adapts seeded records for non-local cloud environments
// while leaving local/test manifests untouched. Specifically, in cloud
// environments `281-google-oidc-preset`'s `google` provider record is rewritten
// in memory before upsert so it targets real Google (`https://accounts.google.com`),
// carries cloud `redirect_uris`, prefers canonical `gsm:hugo-google-oidc-client-secret`,
// and is enabled only when a non-placeholder `HUGO_GOOGLE_OIDC_CLIENT_ID` is configured.
func TransformRecordForEnv(ctx context.Context, sec Section, rec Record, opts RunOptions) Record {
	if googlejitstore.IsLocalOrTestEnv(opts.Env) {
		return transformLocalPasswordRecord(sec, rec, opts)
	}
	if sec.Entity != "oidc_providers" {
		return rec
	}
	idp, _ := rec["idp"].(string)
	if !strings.EqualFold(strings.TrimSpace(idp), "google") {
		return rec
	}

	cloned := make(Record, len(rec))
	for k, v := range rec {
		cloned[k] = v
	}

	cloned["issuer"] = googlejitstore.GoogleAccountsIssuer
	secretRef := googlejitstore.ResolveGoogleSecretRef(ctx, opts.GCPProject, opts.LookupEnv, opts.Secrets)
	if secretRef == "" {
		if strings.TrimSpace(opts.GCPProject) != "" {
			secretRef = "gsm:" + googlejitstore.GSMGoogleOIDCClientSecretID
		} else {
			secretRef = "env:" + googlejitstore.EnvGoogleOIDCClientSecret
		}
	}
	cloned["secret_ref"] = secretRef

	if redirects := googlejitstore.CloudRedirectURIs(opts.BaseURL); len(redirects) > 0 {
		out := make([]any, 0, len(redirects))
		for _, u := range redirects {
			out = append(out, u)
		}
		cloned["redirect_uris"] = out
	}

	clientID := googlejitstore.ResolveGoogleClientID(ctx, opts.LookupEnv, opts.Secrets)
	if clientID != "" && !googlejitstore.IsPlaceholderClientID(clientID) {
		cloned["client_id"] = clientID
		cloned["enabled"] = true
	} else {
		cloned["enabled"] = false
	}
	return cloned
}

func transformLocalPasswordRecord(sec Section, rec Record, opts RunOptions) Record {
	if sec.Entity != "user_password_credentials" || opts.LookupEnv == nil {
		return rec
	}
	raw, ok := opts.LookupEnv(EnvSeedPassword)
	if !ok {
		return rec
	}
	pw := strings.TrimSpace(raw)
	if pw == "" || pw == DefaultLocalSeedPassword {
		return rec
	}
	uid, _ := rec["user_id"].(string)
	uid = strings.TrimSpace(uid)
	if uid == "" {
		return rec
	}
	sum := sha256.Sum256([]byte("hugo-seed-password-v1:" + uid))
	hash, err := passwordauth.HashPasswordWithSalt(pw, sum[:passwordauth.Argon2idSaltBytes])
	if err != nil {
		return rec
	}
	cloned := make(Record, len(rec))
	for k, v := range rec {
		cloned[k] = v
	}
	cloned["password_hash"] = hash
	return cloned
}

// PurgeFakeOIDCProvidersTx removes any lingering `fake` or `hugo-fakes` OIDC
// provider rows from `oidc_providers` when seeding non-local cloud databases.
func PurgeFakeOIDCProvidersTx(ctx context.Context, tx *sql.Tx) (int64, error) {
	if tx == nil {
		return 0, nil
	}
	res, err := tx.ExecContext(ctx, `
		DELETE FROM oidc_providers
		WHERE LOWER(idp) = 'fake'
		   OR LOWER(issuer) LIKE '%hugo-fakes%'
		   OR (LOWER(idp) <> 'google' AND LOWER(issuer) LIKE '%.localtest.me%')
	`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func hasSecretRefPrefix(lower string) bool {
	return strings.HasPrefix(lower, "gsm:") ||
		strings.HasPrefix(lower, "env:") ||
		strings.HasPrefix(lower, "keychain:")
}

func isUsableBootstrapPassword(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "__generate") || hasSecretRefPrefix(lower) {
		return "", false
	}
	switch lower {
	case "placeholder", "changeme", "replace-me", "todo":
		return "", false
	}
	return trimmed, true
}

// ResolveBootstrapAdminPassword returns the configured bootstrap admin password
// from `HUGO_BOOTSTRAP_ADMIN_PASSWORD` (process env or GSM
// `hugo-bootstrap-admin-password` with legacy `hugo-admin-password` fallback),
// or empty string when unset.
func ResolveBootstrapAdminPassword(ctx context.Context, opts RunOptions) string {
	if opts.LookupEnv != nil {
		if v, ok := opts.LookupEnv("HUGO_BOOTSTRAP_ADMIN_PASSWORD"); ok {
			trimmed := strings.TrimSpace(v)
			if hasSecretRefPrefix(strings.ToLower(trimmed)) {
				if opts.Secrets != nil {
					scheme, key, _ := strings.Cut(trimmed, ":")
					if parsed, err := ports.ParseSecretRef(strings.ToLower(scheme) + ":" + key); err == nil {
						if !(parsed.Scheme == ports.SecretSchemeEnv && parsed.Key == "HUGO_BOOTSTRAP_ADMIN_PASSWORD") {
							if resolved, getErr := opts.Secrets.Get(ctx, parsed.String()); getErr == nil {
								if pw, usable := isUsableBootstrapPassword(resolved); usable {
									return pw
								}
							}
						}
					}
				}
			} else if pw, usable := isUsableBootstrapPassword(trimmed); usable {
				return pw
			}
		}
	}
	if opts.Secrets != nil {
		for _, ref := range []string{
			"gsm:hugo-bootstrap-admin-password",
			"gsm:HUGO_BOOTSTRAP_ADMIN_PASSWORD",
			"gsm:hugo-admin-password",
		} {
			if val, err := opts.Secrets.Get(ctx, ref); err == nil {
				if pw, usable := isUsableBootstrapPassword(val); usable {
					return pw
				}
			}
		}
		if proj := strings.TrimSpace(opts.GCPProject); proj != "" {
			for _, secretID := range []string{"hugo-bootstrap-admin-password", "hugo-admin-password"} {
				fullRef := fmt.Sprintf("gsm:projects/%s/secrets/%s/versions/latest", proj, secretID)
				if val, err := opts.Secrets.Get(ctx, fullRef); err == nil {
					if pw, usable := isUsableBootstrapPassword(val); usable {
						return pw
					}
				}
			}
		}
	}
	return ""
}

// EnsureBootstrapAdminOnStartup idempotently provisions the cloud bootstrap admin
// account, Argon2id password credential, and Casbin operator/owner bindings during
// `hugo-cloud-api` startup so fresh cloud deployments have working login credentials
// out of the box even before `make cloud-seed` runs (`CR-026`).
//
// No-op in `local`/`test` environments, when no bootstrap password is configured,
// or before core tables (`users`, `accounts`, `user_password_credentials`) exist.
func EnsureBootstrapAdminOnStartup(ctx context.Context, db *sql.DB, isPostgres bool, opts RunOptions) (bool, error) {
	if db == nil || googlejitstore.IsLocalOrTestEnv(opts.Env) {
		return false, nil
	}
	if ResolveBootstrapAdminPassword(ctx, opts) == "" {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("seed: begin bootstrap startup tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	for _, table := range []string{"users", "accounts", "user_password_credentials"} {
		exists, tblErr := sqlTableExistsTx(ctx, tx, isPostgres, table)
		if tblErr != nil {
			return false, tblErr
		}
		if !exists {
			return false, nil
		}
	}

	changed, err := UpsertBootstrapAdminTx(ctx, tx, isPostgres, opts)
	if err != nil {
		return false, err
	}

	casbinChanged := false
	hasCasbin, err := sqlTableExistsTx(ctx, tx, isPostgres, "casbin_rule")
	if err != nil {
		return false, err
	}
	if hasCasbin {
		// Serialize Casbin `g` row writes against concurrent `syncCasbinGrantsTx`,
		// `grants.Backfill`, and `grants.Apply` using the same lock order as
		// `PostgresStore.AfterSeed` (`hugo:bootstrap_admin` -> `hugo:casbin_g_backfill`).
		if isPostgres {
			if _, err := tx.ExecContext(ctx,
				"SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
				casbinGrantsBackfillLockKey,
			); err != nil {
				return false, fmt.Errorf("seed: lock casbin g backfill for bootstrap startup: %w", err)
			}
		}
		email := DefaultBootstrapAdminEmail
		if opts.LookupEnv != nil {
			if v, ok := opts.LookupEnv("HUGO_BOOTSTRAP_ADMIN_EMAIL"); ok && strings.TrimSpace(v) != "" {
				email = strings.ToLower(strings.TrimSpace(v))
			}
		}
		var adminUserID string
		if err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT id FROM users WHERE LOWER(email) = LOWER(?)", isPostgres),
			email,
		).Scan(&adminUserID); err == nil {
			adminUserID = strings.TrimSpace(adminUserID)
			if adminUserID != "" {
				sub := "user:" + adminUserID
				opChanged, opErr := ensureCasbinGroupingTx(ctx, tx, isPostgres, sub, "role:operator", authzgrants.PlatformDomain)
				if opErr != nil {
					return false, opErr
				}
				if opChanged {
					changed = true
					casbinChanged = true
				}
				var acmeGrantCount int
				if gErr := tx.QueryRowContext(ctx,
					rebindSQL("SELECT COUNT(*) FROM grants WHERE account_id = ? AND user_id = ? AND role = 'owner' AND scope_type = ?", isPostgres),
					seedAcmeAccountID, adminUserID, authzgrants.ScopeTypeAccount,
				).Scan(&acmeGrantCount); gErr == nil && acmeGrantCount > 0 {
					owChanged, owErr := ensureCasbinGroupingTx(ctx, tx, isPostgres, sub, "role:owner", authzgrants.ScopeTypeAccount+":"+seedAcmeAccountID)
					if owErr != nil {
						return false, owErr
					}
					if owChanged {
						changed = true
						casbinChanged = true
					}
				}
			}
		}
	}

	if casbinChanged && isPostgres {
		if _, err := tx.ExecContext(ctx,
			"SELECT pg_notify($1, $2)",
			authzgrants.DefaultNotifyChannel, "bootstrap_admin",
		); err != nil {
			return false, fmt.Errorf("seed: pg_notify bootstrap casbin policy: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("seed: commit bootstrap startup tx: %w", err)
	}
	committed = true

	// Ensure baseline Casbin policy `p` rows from embedded config/casbin/policy.csv
	// are loaded on fresh cloud deployments where `make cloud-seed` has not run.
	if hasCasbin {
		dialect := authzload.DialectSQLite
		if isPostgres {
			dialect = authzload.DialectPostgres
		}
		res, loadErr := authzload.LoadDefault(ctx, db, dialect)
		if loadErr != nil {
			return changed, fmt.Errorf("seed: load baseline casbin policy: %w", loadErr)
		}
		if res.Changed > 0 {
			changed = true
			if isPostgres {
				_, _ = db.ExecContext(ctx,
					"SELECT pg_notify($1, $2)",
					authzgrants.DefaultNotifyChannel, "bootstrap_policy",
				)
			}
		}
	}

	return changed, nil
}

func ensureCasbinGroupingTx(ctx context.Context, tx *sql.Tx, isPostgres bool, v0, v1, v2 string) (bool, error) {
	var cnt int
	if err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT COUNT(*) FROM casbin_rule WHERE ptype = 'g' AND v0 = ? AND v1 = ? AND v2 = ?", isPostgres),
		v0, v1, v2,
	).Scan(&cnt); err != nil {
		return false, fmt.Errorf("seed: check casbin_rule g row: %w", err)
	}
	if cnt > 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx,
		rebindSQL("INSERT INTO casbin_rule (ptype, v0, v1, v2, v3, v4, v5) VALUES ('g', ?, ?, ?, '', '', '')", isPostgres),
		v0, v1, v2,
	); err != nil {
		return false, fmt.Errorf("seed: insert casbin_rule g row: %w", err)
	}
	return true, nil
}

// UpsertBootstrapAdminTx idempotently provisions the cloud bootstrap admin user,
// acme owner grant (`scope_type = 'acct'`), canonical `platform` account row for
// `sessions.account_id` FK integrity, active `platform_admins` record, and
// Argon2id password credentials when `HUGO_BOOTSTRAP_ADMIN_PASSWORD` is configured.
// Repeated calls with the same configuration make zero DB mutations (`changed == false`).
func UpsertBootstrapAdminTx(ctx context.Context, tx *sql.Tx, isPostgres bool, opts RunOptions) (bool, error) {
	if tx == nil {
		return false, nil
	}
	pw := ResolveBootstrapAdminPassword(ctx, opts)
	if pw == "" {
		return false, nil
	}

	// Serialize concurrent replica startups and `cloud-seed` runs on PostgreSQL
	// so multi-replica rollouts never race on users/accounts/credentials/casbin_rule.
	if isPostgres {
		if _, err := tx.ExecContext(ctx,
			"SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
			"hugo:bootstrap_admin",
		); err != nil {
			return false, fmt.Errorf("seed: bootstrap admin advisory lock: %w", err)
		}
	}

	email := DefaultBootstrapAdminEmail
	username := DefaultBootstrapAdminUsername
	if opts.LookupEnv != nil {
		if v, ok := opts.LookupEnv("HUGO_BOOTSTRAP_ADMIN_EMAIL"); ok && strings.TrimSpace(v) != "" {
			email = strings.ToLower(strings.TrimSpace(v))
		}
		if v, ok := opts.LookupEnv("HUGO_BOOTSTRAP_ADMIN_USERNAME"); ok && strings.TrimSpace(v) != "" {
			username = strings.ToLower(strings.TrimSpace(v))
		}
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	changed := false

	// 1. Upsert bootstrap admin user in `users` (supports HUGO_BOOTSTRAP_ADMIN_EMAIL rotation).
	var adminUserID string
	err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT id FROM users WHERE LOWER(email) = LOWER(?)", isPostgres),
		email,
	).Scan(&adminUserID)
	switch {
	case err == nil:
		adminUserID = strings.TrimSpace(adminUserID)
	case errors.Is(err, sql.ErrNoRows):
		var prevEmail string
		errByID := tx.QueryRowContext(ctx,
			rebindSQL("SELECT email FROM users WHERE id = ?", isPostgres),
			BootstrapAdminUserID,
		).Scan(&prevEmail)
		switch {
		case errByID == nil:
			adminUserID = BootstrapAdminUserID
			if !strings.EqualFold(strings.TrimSpace(prevEmail), email) {
				if _, err := tx.ExecContext(ctx,
					rebindSQL("UPDATE users SET email = ? WHERE id = ?", isPostgres),
					email, adminUserID,
				); err != nil {
					return false, fmt.Errorf("rotate bootstrap admin email: %w", err)
				}
				changed = true
			}
		case errors.Is(errByID, sql.ErrNoRows):
			adminUserID = BootstrapAdminUserID
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO users (id, email, display_name, auth_type, status, created_at)
					VALUES (?, ?, ?, 'password', 'active', ?)`, isPostgres),
				adminUserID, email, "HuGo Admin", now,
			); err != nil {
				return false, fmt.Errorf("seed bootstrap admin user: %w", err)
			}
			changed = true
		default:
			return false, fmt.Errorf("lookup bootstrap admin user by id: %w", errByID)
		}
	default:
		return false, fmt.Errorf("lookup bootstrap admin user: %w", err)
	}

	// 2. Ensure acme membership + owner grant (`scope_type = 'acct'`) when `acme` exists,
	// and always ensure the canonical `platform` account row exists so `sessions.account_id`
	// FK references remain valid for pure platform operators even when `acme` is absent.
	var acmeCount int
	if err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT COUNT(*) FROM accounts WHERE id = ?", isPostgres),
		seedAcmeAccountID,
	).Scan(&acmeCount); err != nil {
		return false, fmt.Errorf("lookup acme account: %w", err)
	}
	if acmeCount > 0 {
		var memCount int
		if err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT COUNT(*) FROM memberships WHERE account_id = ? AND user_id = ?", isPostgres),
			seedAcmeAccountID, adminUserID,
		).Scan(&memCount); err != nil {
			return false, fmt.Errorf("lookup bootstrap admin membership: %w", err)
		}
		if memCount == 0 {
			memID := BootstrapAdminMembershipID
			if adminUserID != BootstrapAdminUserID {
				memID = DeterministicULID("memberships", []string{"account_id", "user_id"}, Record{
					"account_id": seedAcmeAccountID,
					"user_id":    adminUserID,
				})
			}
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO memberships (id, account_id, user_id, created_at)
					VALUES (?, ?, ?, ?)`, isPostgres),
				memID, seedAcmeAccountID, adminUserID, now,
			); err != nil {
				return false, fmt.Errorf("seed bootstrap admin membership: %w", err)
			}
			changed = true
		}

		// Heal any legacy grant row mistakenly stored with scope_type='account' to canonical 'acct'.
		healRes, err := tx.ExecContext(ctx,
			rebindSQL(`UPDATE grants SET scope_type = ?
				WHERE account_id = ? AND user_id = ? AND role = 'owner' AND scope_type = 'account' AND scope_id = ?`, isPostgres),
			authzgrants.ScopeTypeAccount, seedAcmeAccountID, adminUserID, seedAcmeAccountID,
		)
		if err != nil {
			return false, fmt.Errorf("heal bootstrap admin grant scope_type: %w", err)
		}
		if n, _ := healRes.RowsAffected(); n > 0 {
			changed = true
		}

		var grantCount int
		if err := tx.QueryRowContext(ctx,
			rebindSQL(`SELECT COUNT(*) FROM grants
				WHERE account_id = ? AND user_id = ? AND role = 'owner' AND scope_type = ? AND scope_id = ?`, isPostgres),
			seedAcmeAccountID, adminUserID, authzgrants.ScopeTypeAccount, seedAcmeAccountID,
		).Scan(&grantCount); err != nil {
			return false, fmt.Errorf("lookup bootstrap admin grant: %w", err)
		}
		if grantCount == 0 {
			grantID := BootstrapAdminGrantID
			if adminUserID != BootstrapAdminUserID {
				grantID = DeterministicULID("grants", []string{"account_id", "user_id", "role", "scope_type", "scope_id"}, Record{
					"account_id": seedAcmeAccountID,
					"user_id":    adminUserID,
					"role":       "owner",
					"scope_type": authzgrants.ScopeTypeAccount,
					"scope_id":   seedAcmeAccountID,
				})
			}
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO grants (id, account_id, user_id, role, scope_type, scope_id, granted_by, created_at)
					VALUES (?, ?, ?, 'owner', ?, ?, ?, ?)`, isPostgres),
				grantID, seedAcmeAccountID, adminUserID, authzgrants.ScopeTypeAccount, seedAcmeAccountID, adminUserID, now,
			); err != nil {
				return false, fmt.Errorf("seed bootstrap admin grant: %w", err)
			}
			changed = true
		}
	}

	var platAcctCount int
	if err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT COUNT(*) FROM accounts WHERE LOWER(slug) = 'platform'", isPostgres),
	).Scan(&platAcctCount); err != nil {
		return false, fmt.Errorf("lookup platform account: %w", err)
	}
	if platAcctCount == 0 {
		if _, err := tx.ExecContext(ctx,
			rebindSQL(`INSERT INTO accounts (id, name, slug, plan_id, created_at)
				VALUES (?, 'HuGo Platform', 'platform', 'team', ?)`, isPostgres),
			seedPlatformAccountID, now,
		); err != nil {
			return false, fmt.Errorf("seed platform account: %w", err)
		}
		changed = true
	}

	// 3. Ensure active platform_admins row when `platform_admins` table exists
	// (updates email in place when HUGO_BOOTSTRAP_ADMIN_EMAIL rotates).
	hasPA, err := sqlTableExistsTx(ctx, tx, isPostgres, "platform_admins")
	if err != nil {
		return false, err
	}
	if hasPA {
		var paID, paEmail, paStatus string
		err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT id, email, status FROM platform_admins WHERE user_id = ?", isPostgres),
			adminUserID,
		).Scan(&paID, &paEmail, &paStatus)
		switch {
		case err == nil:
			if !strings.EqualFold(strings.TrimSpace(paEmail), email) || !strings.EqualFold(strings.TrimSpace(paStatus), "active") {
				if _, err := tx.ExecContext(ctx,
					rebindSQL(`UPDATE platform_admins
						SET email = ?, status = 'active', updated_at = ?
						WHERE id = ?`, isPostgres),
					email, now, paID,
				); err != nil {
					return false, fmt.Errorf("update bootstrap platform_admin: %w", err)
				}
				changed = true
			}
		case errors.Is(err, sql.ErrNoRows):
			var emailPAUserID string
			errByEmail := tx.QueryRowContext(ctx,
				rebindSQL("SELECT id, user_id, status FROM platform_admins WHERE LOWER(email) = LOWER(?)", isPostgres),
				email,
			).Scan(&paID, &emailPAUserID, &paStatus)
			switch {
			case errByEmail == nil:
				if strings.TrimSpace(emailPAUserID) != adminUserID || !strings.EqualFold(strings.TrimSpace(paStatus), "active") {
					if _, err := tx.ExecContext(ctx,
						rebindSQL(`UPDATE platform_admins
							SET user_id = ?, status = 'active', updated_at = ?
							WHERE id = ?`, isPostgres),
						adminUserID, now, paID,
					); err != nil {
						return false, fmt.Errorf("rebind bootstrap platform_admin: %w", err)
					}
					changed = true
				}
			case errors.Is(errByEmail, sql.ErrNoRows):
				insertPAID := BootstrapPlatformAdminID
				if adminUserID != BootstrapAdminUserID {
					insertPAID = DeterministicULID("platform_admins", []string{"user_id"}, Record{"user_id": adminUserID})
				}
				if _, err := tx.ExecContext(ctx,
					rebindSQL(`INSERT INTO platform_admins
						(id, user_id, email, canonical_role, role_label, alias_of, status, note, last_active_at, created_by, created_at, updated_at)
						VALUES (?, ?, ?, 'operator', 'Platform Admin', '', 'active', 'Cloud bootstrap admin (CR-022)', ?, 'bootstrap', ?, ?)`, isPostgres),
					insertPAID, adminUserID, email, now, now, now,
				); err != nil {
					return false, fmt.Errorf("seed bootstrap platform_admin: %w", err)
				}
				changed = true
			default:
				return false, fmt.Errorf("lookup bootstrap platform_admin by email: %w", errByEmail)
			}
		default:
			return false, fmt.Errorf("lookup bootstrap platform_admin by user_id: %w", err)
		}
	}

	// 4. Idempotently upsert Argon2id password credentials for bootstrap admin
	// (and existing seeded owner / platform-admin personas if present in `users`).
	hasCreds, err := sqlTableExistsTx(ctx, tx, isPostgres, "user_password_credentials")
	if err != nil {
		return false, err
	}
	if hasCreds {
		targets := []struct {
			userID   string
			username string
		}{
			{userID: adminUserID, username: username},
			{userID: seedOwnerAcmeID, username: "owner"},
			{userID: seedPlatformAdminID, username: "platform-admin"},
		}
		seenUsers := make(map[string]struct{}, len(targets))
		for _, target := range targets {
			if target.userID == "" {
				continue
			}
			if _, dup := seenUsers[target.userID]; dup {
				continue
			}
			seenUsers[target.userID] = struct{}{}

			var uCount int
			if err := tx.QueryRowContext(ctx,
				rebindSQL("SELECT COUNT(*) FROM users WHERE id = ?", isPostgres),
				target.userID,
			).Scan(&uCount); err != nil {
				return false, fmt.Errorf("lookup password target user %s: %w", target.userID, err)
			}
			if uCount == 0 {
				continue
			}
			credChanged, err := upsertPasswordCredentialIfChangedTx(ctx, tx, isPostgres, target.userID, target.username, pw, now)
			if err != nil {
				return false, err
			}
			if credChanged {
				changed = true
			}
		}
	}

	return changed, nil
}

func upsertPasswordCredentialIfChangedTx(
	ctx context.Context,
	tx *sql.Tx,
	isPostgres bool,
	userID, username, plaintext string,
	now time.Time,
) (bool, error) {
	var (
		existingUsername sql.NullString
		existingHash     string
		existingMustChg  bool
	)
	err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT username, password_hash, must_change_password FROM user_password_credentials WHERE user_id = ?", isPostgres),
		userID,
	).Scan(&existingUsername, &existingHash, &existingMustChg)

	switch {
	case err == nil:
		sameUser := strings.EqualFold(strings.TrimSpace(existingUsername.String), strings.TrimSpace(username))
		pwMatches, _ := passwordauth.VerifyPassword(plaintext, existingHash)
		if sameUser && pwMatches && !existingMustChg {
			return false, nil
		}
		hash, hashErr := passwordauth.HashPassword(plaintext)
		if hashErr != nil {
			return false, fmt.Errorf("hash bootstrap password: %w", hashErr)
		}
		if _, err := tx.ExecContext(ctx,
			rebindSQL(`UPDATE user_password_credentials
				SET username = ?, password_hash = ?, must_change_password = ?, updated_at = ?
				WHERE user_id = ?`, isPostgres),
			username, hash, false, now, userID,
		); err != nil {
			return false, fmt.Errorf("update bootstrap password credential: %w", err)
		}
		return true, nil

	case errors.Is(err, sql.ErrNoRows):
		hash, hashErr := passwordauth.HashPassword(plaintext)
		if hashErr != nil {
			return false, fmt.Errorf("hash bootstrap password: %w", hashErr)
		}
		if _, err := tx.ExecContext(ctx,
			rebindSQL(`INSERT INTO user_password_credentials
				(user_id, username, password_hash, must_change_password, created_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?)`, isPostgres),
			userID, username, hash, false, now, now,
		); err != nil {
			return false, fmt.Errorf("insert bootstrap password credential: %w", err)
		}
		return true, nil

	default:
		return false, fmt.Errorf("read bootstrap password credential: %w", err)
	}
}

func sqlTableExistsTx(ctx context.Context, tx *sql.Tx, isPostgres bool, table string) (bool, error) {
	if isPostgres {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", table).Scan(&exists); err != nil {
			return false, fmt.Errorf("check table %s: %w", table, err)
		}
		return exists, nil
	}
	var cnt int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&cnt); err != nil {
		return false, fmt.Errorf("check table %s: %w", table, err)
	}
	return cnt > 0, nil
}

func rebindSQL(query string, isPostgres bool) string {
	if !isPostgres {
		return query
	}
	var b strings.Builder
	b.Grow(len(query) + 16)
	idx := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			fmt.Fprintf(&b, "$%d", idx)
			idx++
		} else {
			b.WriteByte(query[i])
		}
	}
	return b.String()
}

// collectPlatformAdminRulesTx reads active `platform_admins` rows (when the table
// exists) and returns their Casbin `g` rules (`user:<id>, role:operator, *`) so
// `syncCasbinGrantsTx` preserves Platform Admin bindings alongside `grants`.
func collectPlatformAdminRulesTx(ctx context.Context, tx *sql.Tx, isPostgres bool) ([]string, error) {
	hasPA, err := sqlTableExistsTx(ctx, tx, isPostgres, "platform_admins")
	if err != nil {
		return nil, err
	}
	if !hasPA {
		return nil, nil
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT user_id
		FROM platform_admins
		WHERE LOWER(status) = 'active'
		ORDER BY user_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var userIDs []string
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		if trimmed := strings.TrimSpace(uid); trimmed != "" {
			userIDs = append(userIDs, trimmed)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return userIDs, nil
}

// Ensure ports.Secrets import is referenced cleanly.
var _ ports.Secrets
