package seed

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	authzgrants "github.com/hugo-ai/hugo/internal/authz/grants"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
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
// environments `281-google-oidc-preset`'s `google` provider record is rewritten
// in memory before upsert so it targets real Google (`https://accounts.google.com`),
// carries cloud `redirect_uris`, prefers canonical `gsm:hugo-google-oidc-client-secret`,
// and is enabled only when a non-placeholder `HUGO_GOOGLE_OIDC_CLIENT_ID` is configured.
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
// `hugo-admin-password` / `hugo-bootstrap-admin-password`), or empty string when unset.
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
			"gsm:hugo-admin-password",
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
			for _, secretID := range []string{"hugo-admin-password", "hugo-bootstrap-admin-password"} {
				fullRef := fmt.Sprintf("gsm:projects/%s/secrets/%s/versions/latest", proj, secretID)
				if val, err := opts.Secrets.Get(ctx, fullRef); err == nil {
					if trimmed := strings.TrimSpace(val); trimmed != "" {
						return trimmed
					}
				}
			}
		}
	}
	return ""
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
		var exists int
		if err := tx.QueryRowContext(ctx,
			rebindSQL("SELECT COUNT(*) FROM platform_admin_audit WHERE id = ?", isPostgres),
			BootstrapPlatformAuditID,
		).Scan(&exists); err != nil {
			return false, fmt.Errorf("check bootstrap platform_admin_audit row: %w", err)
		}
		if exists == 0 {
			hashPrev := platformadmin.AuditGenesisHash
			var lastHash string
			errLast := tx.QueryRowContext(ctx, "SELECT hash FROM platform_admin_audit ORDER BY id DESC LIMIT 1").Scan(&lastHash)
			if errLast == nil && strings.TrimSpace(lastHash) != "" {
				hashPrev = strings.TrimSpace(lastHash)
			} else if errLast != nil && !errors.Is(errLast, sql.ErrNoRows) {
				return false, fmt.Errorf("lookup last platform_admin_audit hash: %w", errLast)
			}
			meta := platformadmin.JSONMap{"source": "cloud_bootstrap", "ticket": "CR-030"}
			ev := platformadmin.PlatformAdminAudit{
				ID:           BootstrapPlatformAuditID,
				At:           now.UTC(),
				Actor:        actor,
				Action:       "platform.bootstrap.initialized",
				ResourceType: "platform",
				ResourceID:   "bootstrap",
				Outcome:      "ok",
				Reason:       "cloud bootstrap admin verified",
				Metadata:     meta,
				HashPrev:     hashPrev,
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

func sqlColumnExistsTx(ctx context.Context, tx *sql.Tx, isPostgres bool, table, column string) (bool, error) {
	if isPostgres {
		var cnt int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM information_schema.columns WHERE table_name = $1 AND column_name = $2",
			table, column,
		).Scan(&cnt); err != nil {
			return false, fmt.Errorf("check column %s.%s: %w", table, column, err)
		}
		return cnt > 0, nil
	}
	rows, err := tx.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return false, fmt.Errorf("pragma table_info(%s): %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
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
