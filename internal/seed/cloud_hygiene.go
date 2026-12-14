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
	"github.com/hugo-ai/hugo/internal/store/approvals"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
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
	// BootstrapPlatformAuditID is the deterministic Crockford Base32 ULID for the cloud bootstrap row in platform_admin_audit.
	BootstrapPlatformAuditID = "01J0000000000000000B00TPAT"
	// BootstrapAccountAuditID is the deterministic Crockford Base32 ULID for the cloud bootstrap row in audit_events (platform account).
	BootstrapAccountAuditID = "01J0000000000000000B00TAUD"

	// DefaultBootstrapAdminEmail is used when HUGO_BOOTSTRAP_ADMIN_EMAIL is unset.
	DefaultBootstrapAdminEmail = "admin@hugoai.smldev.net"
	// DefaultBootstrapAdminUsername is used when HUGO_BOOTSTRAP_ADMIN_USERNAME is unset.
	DefaultBootstrapAdminUsername = "admin"

	seedAcmeAccountID     = "01J0000000000000000000ACME"
	seedPlatformAccountID = "01J0000000000000000000PLAT"
)

func isSeededAcmeDotTestUserID(id string) bool {
	switch strings.TrimSpace(id) {
	case "01J00000000000000000ACME01",
		"01J00000000000000000ACME02",
		"01J00000000000000000ACME03",
		"01J00000000000000000ACME04",
		"01J00000000000000000ACME05":
		return true
	default:
		return false
	}
}

type runOptionsContextKey struct{}
type canonicalCloudOwnerContextKey struct{}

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

// WithCanonicalCloudOwnerID binds the resolved canonical non-.test cloud owner
// user ID into ctx so TransformRecordForEnv rewrites `.test` acme ownership
// columns to the actual existing DB owner ID without row drift.
func WithCanonicalCloudOwnerID(ctx context.Context, ownerID string) context.Context {
	trimmed := strings.TrimSpace(ownerID)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, canonicalCloudOwnerContextKey{}, trimmed)
}

func canonicalCloudOwnerIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(canonicalCloudOwnerContextKey{}).(string); ok {
		return strings.TrimSpace(id)
	}
	return ""
}

func isCloudEnv(env string) bool {
	return !googlejitstore.IsLocalOrTestEnv(env)
}

// ShouldSkipManifestForEnv reports whether a manifest must be skipped in env.
// Outside local/test environments:
//   - `050-oidc` (fake IdP pointing at hugo-fakes / .localtest.me) is skipped.
//   - `284-password-credentials` (public local dev password) is skipped; cloud
//     environments provision credentials via `HUGO_BOOTSTRAP_ADMIN_PASSWORD`.
//   - `240-audit` and `270-platform-admin` are explicitly preserved so cloud
//     deployments retain valid hash-chained org and platform audit histories.
func ShouldSkipManifestForEnv(env, manifestName string) bool {
	if googlejitstore.IsLocalOrTestEnv(env) {
		return false
	}
	switch strings.TrimSpace(manifestName) {
	case "050-oidc", "284-password-credentials":
		return true
	case "240-audit", "270-platform-admin":
		return false
	default:
		return false
	}
}

// TransformRecordForEnv adapts seeded records for non-local cloud environments
// while leaving local/test manifests untouched. Specifically, in cloud
// environments:
//   - `281-google-oidc-preset`'s `google` provider record is rewritten in memory
//     before upsert so it targets real Google (`https://accounts.google.com`),
//     carries cloud `redirect_uris`, prefers canonical `gsm:hugo-google-oidc-client-secret`,
//     and is enabled only when a non-placeholder `HUGO_GOOGLE_OIDC_CLIENT_ID` is configured.
//   - `acme` bot ownership (`bots.owner_user_id`) and peer decision attribution
//     (`peer_grants.decided_by`, `peer_requests.decided_by`) pointing at `.test`
//     fixture users are rewritten to the resolved canonical cloud owner ID from
//     ctx (when present) so repeated cloud seeds report zero row drift whether
//     the bootstrap admin has `BootstrapAdminUserID` or a pre-existing user ID,
//     and even on passwordless cloud re-seeds.
func TransformRecordForEnv(ctx context.Context, sec Section, rec Record, opts RunOptions) Record {
	if googlejitstore.IsLocalOrTestEnv(opts.Env) {
		return transformLocalPasswordRecord(sec, rec, opts)
	}
	if sec.Entity == "bots" || sec.Entity == "jev_routing_profiles" || sec.Entity == "peer_grants" || sec.Entity == "peer_requests" || sec.Entity == "devices" || sec.Entity == "org_per_user_budgets" {
		acctID, _ := rec["account_id"].(string)
		ownerID := canonicalCloudOwnerIDFromContext(ctx)
		if strings.TrimSpace(acctID) != seedAcmeAccountID || ownerID == "" {
			return rec
		}
		var fields []string
		switch sec.Entity {
		case "bots", "jev_routing_profiles":
			fields = []string{"owner_user_id"}
		case "devices":
			fields = []string{"created_by_user_id", "run_by_user_id"}
		case "org_per_user_budgets":
			fields = []string{"updated_by"}
		default:
			fields = []string{"decided_by"}
		}
		var cloned Record
		for _, field := range fields {
			rawVal, ok := rec[field].(string)
			if !ok || !isSeededAcmeDotTestUserID(rawVal) {
				continue
			}
			if cloned == nil {
				cloned = make(Record, len(rec))
				for k, v := range rec {
					cloned[k] = v
				}
			}
			cloned[field] = ownerID
		}
		if cloned != nil {
			return cloned
		}
		return rec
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

	// Serialize concurrent replica startups, `cloud-seed` runs, and audit appends
	// on PostgreSQL BEFORE acquiring any row locks, using the same canonical order
	// as PostgresStore.InTx (`hugo:bootstrap_admin` -> `hugo:platform_admin:audit`
	// -> `hugo:audit_chain:<platform>`).
	if isPostgres {
		for _, lockKey := range []string{
			bootstrapAdminAdvisoryLockKey,
			platformAdminAuditAdvisoryLockKey,
			"hugo:audit_chain:" + seedPlatformAccountID,
		} {
			if _, err := tx.ExecContext(ctx,
				"SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
				lockKey,
			); err != nil {
				return false, fmt.Errorf("seed: acquire advisory lock %s: %w", lockKey, err)
			}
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

	// 4. Idempotently upsert Argon2id password credentials strictly for the cloud
	// bootstrap admin (never creating password login credentials for `.test` personas).
	hasCreds, err := sqlTableExistsTx(ctx, tx, isPostgres, "user_password_credentials")
	if err != nil {
		return false, err
	}
	if hasCreds && adminUserID != "" {
		credChanged, err := upsertPasswordCredentialIfChangedTx(ctx, tx, isPostgres, adminUserID, username, pw, now)
		if err != nil {
			return false, err
		}
		if credChanged {
			changed = true
		}
	}

	// 5. Ensure canonical org kind on `platform` account when `accounts.kind` exists
	// (do not override `globex` which is intentionally seeded as `personal` in 291-message-boards).
	hasAccountKind, err := sqlColumnExistsTx(ctx, tx, isPostgres, "accounts", "kind")
	if err != nil {
		return false, err
	}
	if hasAccountKind {
		res, err := tx.ExecContext(ctx,
			rebindSQL("UPDATE accounts SET kind = 'org' WHERE LOWER(slug) = 'platform' AND COALESCE(kind, '') <> 'org'", isPostgres),
		)
		if err != nil {
			return false, fmt.Errorf("ensure platform account kind: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}

	// 6. Idempotently record a hash-chained bootstrap event in `platform_admin_audit`
	// and `audit_events` (on `platform`) so cloud deployments always carry verifiable
	// platform & account audit trails even before the first operator mutation.
	auditChanged, err := ensureBootstrapAuditRowsTx(ctx, tx, isPostgres, email, now)
	if err != nil {
		return false, err
	}
	if auditChanged {
		changed = true
	}

	return changed, nil
}

// ApplyCloudSeedHygieneTx enforces non-local cloud seed hygiene idempotently:
//  1. Purges lingering `fake` / `hugo-fakes` / non-Google `.localtest.me` rows from `oidc_providers`.
//  2. Strips any `.test` password login credentials from `user_password_credentials` while
//     preserving the cloud bootstrap admin (`admin@hugoai.smldev.net`) and non-`.test` users.
//  3. Rebinds `.test` user FKs on `acme` showcase bots (`bots.owner_user_id`) and peer
//     governance rows (`peer_grants.decided_by`, `peer_requests.decided_by`) to the canonical
//     cloud org owner / bootstrap admin when present.
//  4. Prunes stale empty auto-created `"Chat with %"` placeholder conversations on `acme` bots
//     that have zero messages and zero runs so clicking a bot never lands on an empty stub.
//  5. Explicitly preserves all four `acme` bots' seeded named tasks (`runs` with `task_name` /
//     `task_slug`), conversations, multi-turn `messages`, and `tool_calls`.
func ApplyCloudSeedHygieneTx(ctx context.Context, tx *sql.Tx, isPostgres bool, opts RunOptions) (bool, error) {
	if tx == nil {
		return false, nil
	}
	changed := false

	// 1. Purge fake OIDC providers when `oidc_providers` exists.
	hasOIDC, err := sqlTableExistsTx(ctx, tx, isPostgres, "oidc_providers")
	if err != nil {
		return false, err
	}
	if hasOIDC {
		purged, err := PurgeFakeOIDCProvidersTx(ctx, tx)
		if err != nil {
			return false, fmt.Errorf("purge fake oidc providers: %w", err)
		}
		if purged > 0 {
			changed = true
		}
	}

	// 2. Strip password login credentials belonging to `.test` personas.
	hasCreds, err := sqlTableExistsTx(ctx, tx, isPostgres, "user_password_credentials")
	if err != nil {
		return false, err
	}
	if hasCreds {
		res, err := tx.ExecContext(ctx, `
			DELETE FROM user_password_credentials
			WHERE user_id IN (
				SELECT id FROM users WHERE LOWER(email) LIKE '%.test'
			)
		`)
		if err != nil {
			return false, fmt.Errorf("strip .test password credentials: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}

	// 3. Rebind `.test` user FKs on `acme` showcase bots and peer decisions to the canonical
	// cloud org owner / bootstrap admin while keeping all bot runs, named tasks, conversations,
	// messages, and tool calls intact.
	canonicalOwnerID, err := ResolveCanonicalCloudOwnerIDTx(ctx, tx, isPostgres, opts)
	if err != nil {
		return false, err
	}
	if canonicalOwnerID != "" {
		for _, tbl := range []string{"bots", "jev_routing_profiles"} {
			hasCol, err := sqlColumnExistsTx(ctx, tx, isPostgres, tbl, "owner_user_id")
			if err != nil {
				return false, err
			}
			if !hasCol {
				continue
			}
			q := fmt.Sprintf(`UPDATE %s
					SET owner_user_id = ?
					WHERE account_id = ?
					  AND owner_user_id IS NOT NULL
					  AND owner_user_id <> ?
					  AND (
						owner_user_id IN (SELECT id FROM users WHERE LOWER(email) LIKE '%%.test')
						OR (owner_user_id = ? AND NOT EXISTS (SELECT 1 FROM users WHERE id = ?))
					  )`, tbl)
			res, err := tx.ExecContext(ctx,
				rebindSQL(q, isPostgres),
				canonicalOwnerID, seedAcmeAccountID, canonicalOwnerID, BootstrapAdminUserID, BootstrapAdminUserID,
			)
			if err != nil {
				return false, fmt.Errorf("rebind acme %s owner_user_id: %w", tbl, err)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed = true
			}
		}

		for _, tbl := range []string{"peer_grants", "peer_requests"} {
			hasCol, err := sqlColumnExistsTx(ctx, tx, isPostgres, tbl, "decided_by")
			if err != nil {
				return false, err
			}
			if !hasCol {
				continue
			}
			q := fmt.Sprintf(`UPDATE %s
				SET decided_by = ?
				WHERE account_id = ?
				  AND decided_by IS NOT NULL
				  AND decided_by <> ?
				  AND (
					decided_by IN (SELECT id FROM users WHERE LOWER(email) LIKE '%%.test')
					OR (decided_by = ? AND NOT EXISTS (SELECT 1 FROM users WHERE id = ?))
				  )`, tbl)
			res, err := tx.ExecContext(ctx, rebindSQL(q, isPostgres), canonicalOwnerID, seedAcmeAccountID, canonicalOwnerID, BootstrapAdminUserID, BootstrapAdminUserID)
			if err != nil {
				return false, fmt.Errorf("rebind %s decided_by: %w", tbl, err)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed = true
			}
		}

		for _, col := range []string{"created_by_user_id", "run_by_user_id"} {
			hasCol, err := sqlColumnExistsTx(ctx, tx, isPostgres, "devices", col)
			if err != nil {
				return false, err
			}
			if !hasCol {
				continue
			}
			q := fmt.Sprintf(`UPDATE devices
				SET %s = ?
				WHERE account_id = ?
				  AND %s IS NOT NULL
				  AND %s <> ?
				  AND (
					%s IN (SELECT id FROM users WHERE LOWER(email) LIKE '%%.test')
					OR (%s = ? AND NOT EXISTS (SELECT 1 FROM users WHERE id = ?))
				  )`, col, col, col, col, col)
			res, err := tx.ExecContext(ctx, rebindSQL(q, isPostgres), canonicalOwnerID, seedAcmeAccountID, canonicalOwnerID, BootstrapAdminUserID, BootstrapAdminUserID)
			if err != nil {
				return false, fmt.Errorf("rebind devices %s: %w", col, err)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed = true
			}
		}

		hasBudgetUpdatedBy, err := sqlColumnExistsTx(ctx, tx, isPostgres, "org_per_user_budgets", "updated_by")
		if err != nil {
			return false, err
		}
		if hasBudgetUpdatedBy {
			res, err := tx.ExecContext(ctx,
				rebindSQL(`UPDATE org_per_user_budgets
					SET updated_by = ?
					WHERE account_id = ?
					  AND updated_by <> ''
					  AND updated_by <> ?
					  AND (
						updated_by IN (SELECT id FROM users WHERE LOWER(email) LIKE '%.test')
						OR (updated_by = ? AND NOT EXISTS (SELECT 1 FROM users WHERE id = ?))
					  )`, isPostgres),
				canonicalOwnerID, seedAcmeAccountID, canonicalOwnerID, BootstrapAdminUserID, BootstrapAdminUserID,
			)
			if err != nil {
				return false, fmt.Errorf("rebind org_per_user_budgets updated_by: %w", err)
			}
			if n, _ := res.RowsAffected(); n > 0 {
				changed = true
			}
		}
	}

	// 4. Prune stale empty auto-created "Chat with <bot>" placeholders on `acme` bots that
	// carry zero messages and zero runs so Roster clicks always resolve populated history.
	hasConvs, err := sqlTableExistsTx(ctx, tx, isPostgres, "conversations")
	if err != nil {
		return false, err
	}
	hasMsgs, err := sqlTableExistsTx(ctx, tx, isPostgres, "messages")
	if err != nil {
		return false, err
	}
	hasRuns, err := sqlTableExistsTx(ctx, tx, isPostgres, "runs")
	if err != nil {
		return false, err
	}
	if hasConvs && hasMsgs && hasRuns {
		res, err := tx.ExecContext(ctx,
			rebindSQL(`DELETE FROM conversations
				WHERE account_id = ?
				  AND kind = 'direct'
				  AND title LIKE 'Chat with %'
				  AND NOT EXISTS (SELECT 1 FROM messages m WHERE m.conversation_id = conversations.id)
				  AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.conversation_id = conversations.id)`, isPostgres),
			seedAcmeAccountID,
		)
		if err != nil {
			return false, fmt.Errorf("prune empty placeholder conversations: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}
	}

	return changed, nil
}

// PlatformAdminAuditRecordFitsChain reports whether inserting a seed record
// into `platform_admin_audit` preserves the ascending-ID SHA-256 hash chain.
// When `hugo-cloud-api` startup bootstrap or runtime operator mutations already
// established a chain before `270-platform-admin` runs, inserting out-of-chain
// fixture rows would permanently break `PlatformAdminAuditRepo.VerifyChain`.
func PlatformAdminAuditRecordFitsChain(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, record Record) (bool, error) {
	recID, _ := record["id"].(string)
	recID = strings.TrimSpace(recID)
	recHashPrev, _ := record["hash_prev"].(string)
	recHashPrev = strings.TrimSpace(recHashPrev)

	var latestID, latestHash string
	err := q.QueryRowContext(ctx,
		"SELECT id, hash FROM platform_admin_audit ORDER BY id DESC LIMIT 1",
	).Scan(&latestID, &latestHash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return recHashPrev == platformadmin.AuditGenesisHash, nil
	case err != nil:
		return false, err
	default:
		return recID != "" && recID > strings.TrimSpace(latestID) && recHashPrev == strings.TrimSpace(latestHash), nil
	}
}

func ensureBootstrapAuditRowsTx(ctx context.Context, tx *sql.Tx, isPostgres bool, actorEmail string, now time.Time) (bool, error) {
	changed := false
	actor := strings.TrimSpace(actorEmail)
	if actor == "" {
		actor = DefaultBootstrapAdminEmail
	}

	hasPAAudit, err := sqlTableExistsTx(ctx, tx, isPostgres, "platform_admin_audit")
	if err != nil {
		return false, err
	}
	if hasPAAudit {
		// Self-heal an out-of-order BootstrapPlatformAuditID row written when
		// pre-existing rows already owned the genesis slot: if BootstrapPlatformAuditID
		// sorts first yet its hash_prev is not AuditGenesisHash (and no row chains off
		// it), VerifyChain is guaranteed broken and removing it restores chain integrity.
		res, err := tx.ExecContext(ctx,
			rebindSQL(`DELETE FROM platform_admin_audit
				WHERE id = ?
				  AND hash_prev <> ?
				  AND NOT EXISTS (SELECT 1 FROM platform_admin_audit earlier WHERE earlier.id < platform_admin_audit.id)
				  AND NOT EXISTS (SELECT 1 FROM platform_admin_audit child WHERE child.hash_prev = platform_admin_audit.hash)`, isPostgres),
			BootstrapPlatformAuditID, platformadmin.AuditGenesisHash,
		)
		if err != nil {
			return false, fmt.Errorf("prune out-of-order bootstrap platform_admin_audit row: %w", err)
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed = true
		}

		// Only seed a genesis bootstrap audit row when `platform_admin_audit` is
		// empty (mirroring `audit_events` below). When `270-platform-admin` or
		// runtime operator mutations already populated the table, inserting fixed
		// `BootstrapPlatformAuditID` (`01J0...`) would sort lexicographically
		// before `01JPLAT...` / runtime ULIDs and break `VerifyChain`.
		var paRows int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM platform_admin_audit").Scan(&paRows); err != nil {
			return false, fmt.Errorf("check platform_admin_audit count: %w", err)
		}
		if paRows == 0 {
			meta := platformadmin.JSONMap{"source": "cloud_bootstrap", "ticket": "CR-030"}
			ev := platformadmin.PlatformAdminAudit{
				ID:           BootstrapPlatformAuditID,
				At:           now.UTC(),
				Actor:        actor,
				Action:       "platform.bootstrap.initialized",
				ResourceType: "platform",
				ResourceID:   "bootstrap",
				Outcome:      "allow",
				Reason:       "cloud bootstrap admin verified",
				Metadata:     meta,
				HashPrev:     platformadmin.AuditGenesisHash,
			}
			evHash, hashErr := platformadmin.ComputeAuditHash(ev)
			if hashErr != nil {
				return false, fmt.Errorf("compute bootstrap platform_admin_audit hash: %w", hashErr)
			}
			ev.Hash = evHash
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO platform_admin_audit
					(id, at, actor, action, resource_type, resource_id, outcome, reason, metadata, hash_prev, hash)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, '{"source":"cloud_bootstrap","ticket":"CR-030"}', ?, ?)`, isPostgres),
				ev.ID, ev.At, ev.Actor, ev.Action, ev.ResourceType, ev.ResourceID, ev.Outcome, ev.Reason, ev.HashPrev, ev.Hash,
			); err != nil {
				return false, fmt.Errorf("insert bootstrap platform_admin_audit row: %w", err)
			}
			changed = true
		}
	}

	hasAuditEvents, err := sqlTableExistsTx(ctx, tx, isPostgres, "audit_events")
	if err != nil {
		return false, err
	}
	if hasAuditEvents {
		var platRows int
		if err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT COUNT(*) FROM audit_events WHERE account_id = ?", isPostgres),
			seedPlatformAccountID,
		).Scan(&platRows); err != nil {
			return false, fmt.Errorf("check platform audit_events count: %w", err)
		}
		if platRows == 0 {
			kind := "auth"
			target := "account:platform"
			ev := approvals.AuditEvent{
				ID:        BootstrapAccountAuditID,
				AccountID: seedPlatformAccountID,
				At:        now.UTC(),
				Actor:     actor,
				Action:    "platform.bootstrap.initialized",
				Kind:      &kind,
				Target:    &target,
				Outcome:   "allow",
				HashPrev:  approvals.GenesisHash,
			}
			ev.Hash = approvals.ComputeAuditHash(approvals.GenesisHash, ev)
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO audit_events
					(id, account_id, at, actor, action, kind, target, outcome, hash_prev, hash)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, isPostgres),
				ev.ID, ev.AccountID, ev.At, ev.Actor, ev.Action, kind, target, ev.Outcome, ev.HashPrev, ev.Hash,
			); err != nil {
				return false, fmt.Errorf("insert bootstrap platform audit_events row: %w", err)
			}
			changed = true
		}
	}

	return changed, nil
}

// ResolveCanonicalCloudOwnerIDTx looks up the active non-.test cloud owner
// user ID inside tx, checking HUGO_BOOTSTRAP_ADMIN_EMAIL / DefaultBootstrapAdminEmail
// first and falling back to BootstrapAdminUserID when present.
func ResolveCanonicalCloudOwnerIDTx(ctx context.Context, tx *sql.Tx, isPostgres bool, opts RunOptions) (string, error) {
	email := DefaultBootstrapAdminEmail
	if opts.LookupEnv != nil {
		if v, ok := opts.LookupEnv("HUGO_BOOTSTRAP_ADMIN_EMAIL"); ok && strings.TrimSpace(v) != "" {
			email = strings.ToLower(strings.TrimSpace(v))
		}
	}
	var ownerID string
	if !strings.HasSuffix(email, ".test") {
		err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT id FROM users WHERE LOWER(email) = LOWER(?)", isPostgres),
			email,
		).Scan(&ownerID)
		switch {
		case err == nil:
			if trimmed := strings.TrimSpace(ownerID); trimmed != "" {
				return trimmed, nil
			}
		case !errors.Is(err, sql.ErrNoRows):
			return "", fmt.Errorf("lookup canonical cloud owner by email: %w", err)
		}
	}

	err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT id FROM users WHERE id = ? AND LOWER(email) NOT LIKE '%.test'", isPostgres),
		BootstrapAdminUserID,
	).Scan(&ownerID)
	switch {
	case err == nil:
		return strings.TrimSpace(ownerID), nil
	case errors.Is(err, sql.ErrNoRows):
		return "", nil
	default:
		return "", fmt.Errorf("lookup canonical cloud owner by id: %w", err)
	}
}

func sqlColumnExistsTx(ctx context.Context, tx *sql.Tx, isPostgres bool, table, column string) (bool, error) {
	exists, err := sqlTableExistsTx(ctx, tx, isPostgres, table)
	if err != nil || !exists {
		return false, err
	}
	if isPostgres {
		var cnt int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM information_schema.columns
			WHERE table_schema = current_schema()
			  AND table_name = $1
			  AND column_name = $2
		`, table, column).Scan(&cnt); err != nil {
			return false, fmt.Errorf("check column %s.%s: %w", table, column, err)
		}
		return cnt > 0, nil
	}
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`PRAGMA table_info("%s")`, table))
	if err != nil {
		return false, fmt.Errorf("check column %s.%s: %w", table, column, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			cid       int
			name      string
			colType   string
			notNull   int
			dfltValue sql.NullString
			pk        int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return false, fmt.Errorf("scan pragma table_info(%s): %w", table, err)
		}
		if strings.EqualFold(strings.TrimSpace(name), column) {
			return true, nil
		}
	}
	return false, rows.Err()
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
