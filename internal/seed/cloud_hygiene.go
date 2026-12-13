package seed

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// BootstrapAdminUserID is the deterministic ULID for the cloud bootstrap admin user.
	BootstrapAdminUserID = "01J0000000000000000BOOTADM"
	// BootstrapAdminMembershipID is the deterministic ULID for the bootstrap admin's acme membership.
	BootstrapAdminMembershipID = "01J0000000000000000BOOTMEM"
	// BootstrapAdminGrantID is the deterministic ULID for the bootstrap admin's acme owner grant.
	BootstrapAdminGrantID = "01J0000000000000000BOOTGNT"
	// BootstrapPlatformAdminID is the deterministic row ID in platform_admins for the bootstrap admin.
	BootstrapPlatformAdminID = "plat-admin-bootstrap"

	// DefaultBootstrapAdminEmail is used when HUGO_BOOTSTRAP_ADMIN_EMAIL is unset.
	DefaultBootstrapAdminEmail = "admin@hugoai.smldev.net"
	// DefaultBootstrapAdminUsername is used when HUGO_BOOTSTRAP_ADMIN_USERNAME is unset.
	DefaultBootstrapAdminUsername = "admin"

	seedAcmeAccountID   = "01J0000000000000000000ACME"
	seedOwnerAcmeID     = "01J00000000000000000ACME01"
	seedPlatformAdminID = "6KRQXBQ7PR79HJ0E2MT76VY48Q"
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
// carries cloud `redirect_uris`, and is enabled only when a non-placeholder
// `HUGO_GOOGLE_OIDC_CLIENT_ID` is configured.
func TransformRecordForEnv(ctx context.Context, sec Section, rec Record, opts RunOptions) Record {
	if googlejitstore.IsLocalOrTestEnv(opts.Env) {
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
		if proj := strings.TrimSpace(opts.GCPProject); proj != "" {
			secretRef = fmt.Sprintf("gsm:projects/%s/secrets/%s/versions/latest", proj, googlejitstore.GSMGoogleOIDCClientSecretID)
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

// ResolveBootstrapAdminPassword returns the configured bootstrap admin password
// from `HUGO_BOOTSTRAP_ADMIN_PASSWORD` (process env or GSM
// `hugo-bootstrap-admin-password`), or empty string when unset.
func ResolveBootstrapAdminPassword(ctx context.Context, opts RunOptions) string {
	if opts.LookupEnv != nil {
		if v, ok := opts.LookupEnv("HUGO_BOOTSTRAP_ADMIN_PASSWORD"); ok {
			if trimmed := strings.TrimSpace(v); trimmed != "" {
				return trimmed
			}
		}
	}
	if opts.Secrets != nil {
		for _, ref := range []string{
			"gsm:hugo-bootstrap-admin-password",
			"gsm:HUGO_BOOTSTRAP_ADMIN_PASSWORD",
		} {
			if val, err := opts.Secrets.Get(ctx, ref); err == nil {
				if trimmed := strings.TrimSpace(val); trimmed != "" {
					return trimmed
				}
			}
		}
		if proj := strings.TrimSpace(opts.GCPProject); proj != "" {
			fullRef := fmt.Sprintf("gsm:projects/%s/secrets/hugo-bootstrap-admin-password/versions/latest", proj)
			if val, err := opts.Secrets.Get(ctx, fullRef); err == nil {
				if trimmed := strings.TrimSpace(val); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

// UpsertBootstrapAdminTx idempotently provisions the cloud bootstrap admin user,
// acme owner grant, active platform_admins record, and Argon2id password
// credentials when `HUGO_BOOTSTRAP_ADMIN_PASSWORD` is configured.
// Repeated calls with the same password make zero DB mutations (`changed == false`).
func UpsertBootstrapAdminTx(ctx context.Context, tx *sql.Tx, isPostgres bool, opts RunOptions) (bool, error) {
	if tx == nil {
		return false, nil
	}
	pw := ResolveBootstrapAdminPassword(ctx, opts)
	if pw == "" {
		return false, nil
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

	// 1. Upsert bootstrap admin user in `users`.
	var adminUserID string
	err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT id FROM users WHERE LOWER(email) = LOWER(?)", isPostgres),
		email,
	).Scan(&adminUserID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		adminUserID = BootstrapAdminUserID
		if _, err := tx.ExecContext(ctx,
			rebindSQL(`INSERT INTO users (id, email, display_name, auth_type, status, created_at)
				VALUES (?, ?, ?, 'password', 'active', ?)`, isPostgres),
			adminUserID, email, "HuGo Admin", now,
		); err != nil {
			return false, fmt.Errorf("seed bootstrap admin user: %w", err)
		}
		changed = true
	case err != nil:
		return false, fmt.Errorf("lookup bootstrap admin user: %w", err)
	default:
		adminUserID = strings.TrimSpace(adminUserID)
	}

	// 2. Ensure acme membership + owner grant when `acme` account exists.
	var acmeCount int
	if err := tx.QueryRowContext(ctx,
		rebindSQL("SELECT COUNT(*) FROM accounts WHERE id = ?", isPostgres),
		seedAcmeAccountID,
	).Scan(&acmeCount); err == nil && acmeCount > 0 {
		var memCount int
		if err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT COUNT(*) FROM memberships WHERE account_id = ? AND user_id = ?", isPostgres),
			seedAcmeAccountID, adminUserID,
		).Scan(&memCount); err == nil && memCount == 0 {
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO memberships (id, account_id, user_id, created_at)
					VALUES (?, ?, ?, ?)`, isPostgres),
				BootstrapAdminMembershipID, seedAcmeAccountID, adminUserID, now,
			); err != nil {
				return false, fmt.Errorf("seed bootstrap admin membership: %w", err)
			}
			changed = true
		}

		var grantCount int
		if err := tx.QueryRowContext(ctx,
			rebindSQL(`SELECT COUNT(*) FROM grants
				WHERE account_id = ? AND user_id = ? AND role = 'owner' AND scope_type = 'account' AND scope_id = ?`, isPostgres),
			seedAcmeAccountID, adminUserID, seedAcmeAccountID,
		).Scan(&grantCount); err == nil && grantCount == 0 {
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO grants (id, account_id, user_id, role, scope_type, scope_id, granted_by, created_at)
					VALUES (?, ?, ?, 'owner', 'account', ?, ?, ?)`, isPostgres),
				BootstrapAdminGrantID, seedAcmeAccountID, adminUserID, seedAcmeAccountID, adminUserID, now,
			); err != nil {
				return false, fmt.Errorf("seed bootstrap admin grant: %w", err)
			}
			changed = true
		}
	}

	// 3. Ensure active platform_admins row when `platform_admins` table exists.
	if sqlTableExistsTx(ctx, tx, isPostgres, "platform_admins") {
		var paCount int
		if err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT COUNT(*) FROM platform_admins WHERE user_id = ? AND LOWER(status) = 'active'", isPostgres),
			adminUserID,
		).Scan(&paCount); err == nil && paCount == 0 {
			if _, err := tx.ExecContext(ctx,
				rebindSQL(`INSERT INTO platform_admins
					(id, user_id, email, canonical_role, role_label, alias_of, status, note, last_active_at, created_by, created_at, updated_at)
					VALUES (?, ?, ?, 'operator', 'Platform Admin', '', 'active', 'Cloud bootstrap admin (CR-022)', ?, 'bootstrap', ?, ?)
					ON CONFLICT (email) DO UPDATE SET
						user_id = EXCLUDED.user_id,
						status = 'active',
						updated_at = EXCLUDED.updated_at`, isPostgres),
				BootstrapPlatformAdminID, adminUserID, email, now, now, now,
			); err != nil {
				return false, fmt.Errorf("seed bootstrap platform_admin: %w", err)
			}
			changed = true
		}
	}

	// 4. Idempotently upsert Argon2id password credentials for bootstrap admin
	// (and existing seeded owner / platform-admin personas if present in `users`).
	if sqlTableExistsTx(ctx, tx, isPostgres, "user_password_credentials") {
		targets := []struct {
			userID   string
			username string
		}{
			{userID: adminUserID, username: username},
			{userID: seedOwnerAcmeID, username: "owner"},
			{userID: seedPlatformAdminID, username: "platform-admin"},
		}
		for _, target := range targets {
			if target.userID == "" {
				continue
			}
			var uCount int
			if err := tx.QueryRowContext(ctx,
				rebindSQL("SELECT COUNT(*) FROM users WHERE id = ?", isPostgres),
				target.userID,
			).Scan(&uCount); err != nil || uCount == 0 {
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

func sqlTableExistsTx(ctx context.Context, tx *sql.Tx, isPostgres bool, table string) bool {
	if isPostgres {
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT to_regclass($1) IS NOT NULL", "public."+table).Scan(&exists); err == nil {
			return exists
		}
		return false
	}
	var cnt int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&cnt); err == nil {
		return cnt > 0
	}
	return false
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
	if !sqlTableExistsTx(ctx, tx, isPostgres, "platform_admins") {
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
