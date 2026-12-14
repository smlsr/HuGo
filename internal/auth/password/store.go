package password

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

const (
	credentialsTable   = "user_password_credentials"
	auditKindPassword  = "auth.password"
	auditActionUpdated = "password_updated"
)

// Credential models a row in `user_password_credentials` (`0029_user_password_credentials.sql`).
type Credential struct {
	UserID             string    `gorm:"column:user_id;primaryKey"`
	Username           *string   `gorm:"column:username"`
	PasswordHash       string    `gorm:"column:password_hash"`
	MustChangePassword bool      `gorm:"column:must_change_password"`
	CreatedAt          time.Time `gorm:"column:created_at"`
	UpdatedAt          time.Time `gorm:"column:updated_at"`
}

// TableName returns the canonical SQL table name.
func (Credential) TableName() string { return credentialsTable }

// AccountMembership represents one active tenant account a user can sign into.
type AccountMembership struct {
	MembershipID string
	AccountID    string
	AccountSlug  string
}

// ResolvedUser pairs a user record, its optional password credential, and its
// active account memberships.
type ResolvedUser struct {
	UserID             string
	Email              string
	DisplayName        string
	Status             string
	Username           string
	PasswordHash       string
	MustChangePassword bool
	HasCredential      bool
	Accounts           []AccountMembership
}

// Store persists and queries `user_password_credentials` and hash-chained
// password change audit rows.
type Store struct {
	db         *gorm.DB
	isPostgres bool
	sqliteMu   sync.Mutex
}

// NewStore builds a Store over db.
func NewStore(db *gorm.DB) (*Store, error) {
	if db == nil {
		return nil, errors.New("password: db is required")
	}
	return &Store{
		db:         db,
		isPostgres: isPostgresDB(db),
	}, nil
}

// EnsureSchema applies an idempotent DDL mirror of 0029_user_password_credentials.sql
// so SQLite unit tests can initialize the table without running Postgres Goose migrations.
func EnsureSchema(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return errors.New("password: db is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS user_password_credentials (
			user_id TEXT NOT NULL PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			username TEXT,
			password_hash TEXT NOT NULL,
			must_change_password INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS uq_user_password_credentials_username
			ON user_password_credentials (LOWER(username))
			WHERE username IS NOT NULL`,
	}
	if isPostgresDB(db) {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS user_password_credentials (
				user_id char(26) PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
				username varchar(64),
				password_hash text NOT NULL,
				must_change_password boolean NOT NULL DEFAULT false,
				created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP
			)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS uq_user_password_credentials_username
				ON user_password_credentials ((LOWER(username)))
				WHERE username IS NOT NULL`,
		}
	}
	for _, stmt := range stmts {
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("password: ensure schema: %w", err)
		}
	}
	return nil
}

// LookupByIdentifier resolves a user and password credential by case-insensitive
// username (`user_password_credentials.username`) or email (`users.email`).
func (s *Store) LookupByIdentifier(ctx context.Context, identifier string) (*ResolvedUser, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, errors.New("password: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ident := strings.ToLower(strings.TrimSpace(identifier))
	if ident == "" {
		return nil, false, nil
	}

	type joinedRow struct {
		UserID             string  `gorm:"column:user_id"`
		Email              string  `gorm:"column:email"`
		DisplayName        *string `gorm:"column:display_name"`
		Status             string  `gorm:"column:status"`
		Username           *string `gorm:"column:username"`
		PasswordHash       *string `gorm:"column:password_hash"`
		MustChangePassword *bool   `gorm:"column:must_change_password"`
	}

	var row joinedRow
	err := s.db.WithContext(ctx).
		Table("users").
		Select(`users.id AS user_id,
			users.email AS email,
			users.display_name AS display_name,
			users.status AS status,
			upc.username AS username,
			upc.password_hash AS password_hash,
			upc.must_change_password AS must_change_password`).
		Joins("LEFT JOIN user_password_credentials AS upc ON upc.user_id = users.id").
		Where("LOWER(upc.username) = ? OR LOWER(users.email) = ?", ident, ident).
		Order(clause.Expr{SQL: "CASE WHEN LOWER(upc.username) = ? THEN 0 ELSE 1 END ASC", Vars: []any{ident}}).
		Limit(1).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("password: lookup user by identifier: %w", err)
	}

	userID := strings.TrimSpace(row.UserID)
	resolved := &ResolvedUser{
		UserID: userID,
		Email:  strings.TrimSpace(row.Email),
		Status: strings.ToLower(strings.TrimSpace(row.Status)),
	}
	if row.DisplayName != nil {
		resolved.DisplayName = strings.TrimSpace(*row.DisplayName)
	}
	if row.Username != nil {
		resolved.Username = strings.TrimSpace(*row.Username)
	}
	if row.PasswordHash != nil && strings.TrimSpace(*row.PasswordHash) != "" {
		resolved.PasswordHash = strings.TrimSpace(*row.PasswordHash)
		resolved.HasCredential = true
	}
	if row.MustChangePassword != nil {
		resolved.MustChangePassword = *row.MustChangePassword
	}

	accounts, err := s.loadActiveAccounts(ctx, userID)
	if err != nil {
		return nil, false, err
	}
	resolved.Accounts = accounts
	return resolved, true, nil
}

// GetCredentialByUserID returns the password credential for userID if one exists.
func (s *Store) GetCredentialByUserID(ctx context.Context, userID string) (*Credential, bool, error) {
	if s == nil || s.db == nil {
		return nil, false, errors.New("password: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, false, nil
	}
	var cred Credential
	err := s.db.WithContext(ctx).
		Table(credentialsTable).
		Where("user_id = ?", uid).
		Take(&cred).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("password: load credential: %w", err)
	}
	cred.UserID = strings.TrimSpace(cred.UserID)
	return &cred, true, nil
}

// UpsertPasswordWithAudit atomically sets or rotates a user's Argon2id password
// credential (clearing must_change_password) and appends a hash-chained row to
// `audit_events` in the same database transaction.
func (s *Store) UpsertPasswordWithAudit(
	ctx context.Context,
	userID, accountID, actorSub, passwordHash string,
	now time.Time,
) (Credential, error) {
	if s == nil || s.db == nil {
		return Credential{}, errors.New("password: store is not initialized")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if !s.isPostgres {
		s.sqliteMu.Lock()
		defer s.sqliteMu.Unlock()
	}

	uid := strings.TrimSpace(userID)
	acct := strings.TrimSpace(accountID)
	actor := strings.TrimSpace(actorSub)
	if actor == "" {
		actor = "user:" + uid
	}
	ts := now.UTC().Truncate(time.Microsecond)

	var saved Credential
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing Credential
		findErr := tx.Table(credentialsTable).Where("user_id = ?", uid).Take(&existing).Error
		switch {
		case errors.Is(findErr, gorm.ErrRecordNotFound):
			saved = Credential{
				UserID:             uid,
				PasswordHash:       passwordHash,
				MustChangePassword: false,
				CreatedAt:          ts,
				UpdatedAt:          ts,
			}
			if err := tx.Table(credentialsTable).
				Clauses(clause.OnConflict{
					Columns: []clause.Column{{Name: "user_id"}},
					DoUpdates: clause.Assignments(map[string]any{
						"password_hash":        passwordHash,
						"must_change_password": false,
						"updated_at":           ts,
					}),
				}).
				Create(&saved).Error; err != nil {
				return fmt.Errorf("password: insert credential: %w", err)
			}
		case findErr != nil:
			return fmt.Errorf("password: read credential in tx: %w", findErr)
		default:
			if err := tx.Table(credentialsTable).
				Where("user_id = ?", uid).
				Updates(map[string]any{
					"password_hash":        passwordHash,
					"must_change_password": false,
					"updated_at":           ts,
				}).Error; err != nil {
				return fmt.Errorf("password: update credential: %w", err)
			}
			saved = existing
			saved.UserID = uid
			saved.PasswordHash = passwordHash
			saved.MustChangePassword = false
			saved.UpdatedAt = ts
		}

		if acct != "" {
			hasAudit, tableErr := hasTable(tx, s.isPostgres, "audit_events")
			if tableErr != nil {
				return tableErr
			}
			if hasAudit {
				if err := s.appendAuditTx(tx, acct, actor, uid, ts); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return Credential{}, err
	}
	return saved, nil
}

func (s *Store) loadActiveAccounts(ctx context.Context, userID string) ([]AccountMembership, error) {
	type acctRow struct {
		MembershipID string `gorm:"column:membership_id"`
		AccountID    string `gorm:"column:account_id"`
		AccountSlug  string `gorm:"column:account_slug"`
	}
	var rows []acctRow
	if err := s.db.WithContext(ctx).
		Table("memberships").
		Select("memberships.id AS membership_id, accounts.id AS account_id, accounts.slug AS account_slug").
		Joins("JOIN accounts ON accounts.id = memberships.account_id").
		Where("memberships.user_id = ?", userID).
		Order("memberships.created_at ASC, accounts.slug ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("password: load user memberships: %w", err)
	}

	out := make([]AccountMembership, 0, len(rows))
	for _, r := range rows {
		acctID := strings.TrimSpace(r.AccountID)
		if acctID == "" {
			continue
		}
		out = append(out, AccountMembership{
			MembershipID: strings.TrimSpace(r.MembershipID),
			AccountID:    acctID,
			AccountSlug:  strings.TrimSpace(r.AccountSlug),
		})
	}
	if len(out) > 0 {
		return out, nil
	}

	// Fallback for pure platform operators (e.g. platform-admin@hugo.test or a
	// cloud bootstrap admin without tenant rows) who hold an active
	// platform_admins row or Casbin role:operator grant in the platform domain
	// without a tenant membership row: bind them to the canonical `platform`
	// account row so sessions.account_id always satisfies REFERENCES accounts(id).
	isOp, err := s.isActivePlatformAdmin(ctx, userID)
	if err != nil {
		return nil, err
	}
	if isOp {
		plat, err := s.ensurePlatformAccount(ctx)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(plat.ID) != "" {
			out = append(out, AccountMembership{
				MembershipID: "plat-" + userID,
				AccountID:    strings.TrimSpace(plat.ID),
				AccountSlug:  strings.TrimSpace(plat.Slug),
			})
		}
	}
	return out, nil
}

const (
	canonicalPlatformAccountID = "01J0000000000000000000PLAT"
	canonicalPlatformDomain    = "acct:" + canonicalPlatformAccountID
)

func (s *Store) ensurePlatformAccount(ctx context.Context) (corestore.Account, error) {
	var plat corestore.Account
	err := s.db.WithContext(ctx).
		Table("accounts").
		Where("LOWER(slug) = ?", "platform").
		Take(&plat).Error
	if err == nil && strings.TrimSpace(plat.ID) != "" {
		return plat, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return corestore.Account{}, fmt.Errorf("password: load platform account: %w", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if execErr := s.db.WithContext(ctx).Exec(
		`INSERT INTO accounts (id, name, slug, plan_id, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (slug) DO NOTHING`,
		canonicalPlatformAccountID, "HuGo Platform", "platform", "team", now,
	).Error; execErr != nil {
		return corestore.Account{}, fmt.Errorf("password: ensure platform account: %w", execErr)
	}
	if err := s.db.WithContext(ctx).
		Table("accounts").
		Where("LOWER(slug) = ?", "platform").
		Take(&plat).Error; err != nil {
		return corestore.Account{}, fmt.Errorf("password: reload platform account: %w", err)
	}
	return plat, nil
}

func (s *Store) isActivePlatformAdmin(ctx context.Context, userID string) (bool, error) {
	hasPA, err := hasTable(s.db.WithContext(ctx), s.isPostgres, "platform_admins")
	if err != nil {
		return false, err
	}
	if hasPA {
		var cnt int64
		if err := s.db.WithContext(ctx).
			Table("platform_admins").
			Where("user_id = ? AND LOWER(status) = ?", userID, "active").
			Count(&cnt).Error; err != nil {
			return false, fmt.Errorf("password: query platform_admins: %w", err)
		}
		if cnt > 0 {
			return true, nil
		}
	}
	hasCasbin, err := hasTable(s.db.WithContext(ctx), s.isPostgres, "casbin_rule")
	if err != nil {
		return false, err
	}
	if hasCasbin {
		var cnt int64
		if err := s.db.WithContext(ctx).
			Table("casbin_rule").
			Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 IN ?",
				"g", "user:"+userID, "role:operator",
				[]string{"*", canonicalPlatformDomain},
			).
			Count(&cnt).Error; err != nil {
			return false, fmt.Errorf("password: query casbin_rule platform operator: %w", err)
		}
		if cnt > 0 {
			return true, nil
		}
	}
	return false, nil
}

func hasTable(db *gorm.DB, isPostgres bool, name string) (bool, error) {
	if db == nil || name == "" {
		return false, nil
	}
	if isPostgres {
		var exists bool
		if err := db.Raw("SELECT to_regclass(?) IS NOT NULL", name).Scan(&exists).Error; err != nil {
			return false, fmt.Errorf("password: check table %s: %w", name, err)
		}
		return exists, nil
	}
	var cnt int64
	if err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&cnt).Error; err != nil {
		return false, fmt.Errorf("password: check table %s: %w", name, err)
	}
	return cnt > 0, nil
}

func (s *Store) appendAuditTx(tx *gorm.DB, accountID, actor, userID string, at time.Time) error {
	return s.appendAuditActionTx(tx, accountID, actor, userID, auditActionUpdated, at)
}

func (s *Store) appendAuditActionTx(tx *gorm.DB, accountID, actor, userID, action string, at time.Time) error {
	if s.isPostgres {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+accountID).Error; err != nil {
			return fmt.Errorf("password: lock audit chain: %w", err)
		}
	}

	var tip struct {
		ID   string `gorm:"column:id"`
		Hash string `gorm:"column:hash"`
	}
	prevID := ""
	hashPrev := approvals.GenesisHash
	tipErr := tx.Table("audit_events").
		Select("id, hash").
		Where("account_id = ?", accountID).
		Order("id DESC").
		Limit(1).
		Take(&tip).Error
	switch {
	case errors.Is(tipErr, gorm.ErrRecordNotFound):
	case tipErr != nil:
		return fmt.Errorf("password: read audit tip: %w", tipErr)
	default:
		prevID = strings.TrimSpace(tip.ID)
		hashPrev = tip.Hash
	}

	id, err := approvals.NextMonotonicULID(at, prevID)
	if err != nil {
		return fmt.Errorf("password: next audit ulid: %w", err)
	}
	kind := auditKindPassword
	target := "user:" + userID
	row := approvals.AuditEvent{
		ID:        id,
		AccountID: accountID,
		At:        at,
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    &target,
		Outcome:   "allow",
		HashPrev:  hashPrev,
	}
	row.Hash = approvals.ComputeAuditHash(hashPrev, row)
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("password: insert audit event: %w", err)
	}
	return nil
}

// RecordLoginAudit appends a hash-chained `audit_events` row for password
// authentication outcomes (`allow` or `deny`, never recording email addresses or
// raw credentials; `CR-030`). Best-effort when `audit_events` is absent.
func (s *Store) RecordLoginAudit(ctx context.Context, accountID, actor, target, outcome string, at time.Time) error {
	if s == nil || s.db == nil {
		return nil
	}
	accountID = strings.TrimSpace(accountID)
	actor = strings.TrimSpace(actor)
	outcome = strings.TrimSpace(outcome)
	if accountID == "" || actor == "" || outcome == "" {
		return nil
	}
	if at.IsZero() {
		at = time.Now().UTC()
	}
	at = at.UTC().Truncate(time.Microsecond)

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		hasAudit, err := hasTable(tx, s.isPostgres, "audit_events")
		if err != nil || !hasAudit {
			return nil
		}
		if s.isPostgres {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "hugo:audit_chain:"+accountID).Error; err != nil {
				return fmt.Errorf("password: lock audit chain: %w", err)
			}
		}
		var tip struct {
			ID   string `gorm:"column:id"`
			Hash string `gorm:"column:hash"`
		}
		prevID := ""
		hashPrev := approvals.GenesisHash
		tipErr := tx.Table("audit_events").
			Select("id, hash").
			Where("account_id = ?", accountID).
			Order("id DESC").
			Limit(1).
			Take(&tip).Error
		switch {
		case errors.Is(tipErr, gorm.ErrRecordNotFound):
		case tipErr != nil:
			return fmt.Errorf("password: read audit tip: %w", tipErr)
		default:
			prevID = strings.TrimSpace(tip.ID)
			hashPrev = tip.Hash
		}
		id, err := approvals.NextMonotonicULID(at, prevID)
		if err != nil {
			return fmt.Errorf("password: next audit ulid: %w", err)
		}
		kind := "auth"
		var targetPtr *string
		if t := strings.TrimSpace(target); t != "" {
			targetPtr = &t
		}
		row := approvals.AuditEvent{
			ID:        id,
			AccountID: accountID,
			At:        at,
			Actor:     actor,
			Action:    "auth.password.login",
			Kind:      &kind,
			Target:    targetPtr,
			Outcome:   outcome,
			HashPrev:  hashPrev,
		}
		row.Hash = approvals.ComputeAuditHash(hashPrev, row)
		return tx.Create(&row).Error
	})
}

func isPostgresDB(db *gorm.DB) bool {
	return db != nil && db.Dialector != nil && strings.EqualFold(db.Dialector.Name(), string(corestore.DialectPostgres))
}
