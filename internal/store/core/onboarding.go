package core

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// BlockedPlanID is the canonical slug of the system-protected Blocked /
	// Deactivated subscription plan (`CR-049`, `D-110`).
	BlockedPlanID = "blocked"
	// BlockedPlanName is the canonical display name of BlockedPlanID.
	BlockedPlanName = "Blocked / Deactivated"
	// DefaultOnboardingPlanID is the fallback plan slug when onboarding settings
	// have not been explicitly customized.
	DefaultOnboardingPlanID = "free"
	// OnboardingSettingsSingletonID is the primary key of the singleton row in
	// `platform_onboarding_settings`.
	OnboardingSettingsSingletonID = "default"

	UserStatusActive    = "active"
	UserStatusInvited   = "invited"
	UserStatusBlocked   = "blocked"
	UserStatusSuspended = "suspended"
	UserStatusDisabled  = "disabled"

	InviteStatusPending = "pending"
	InviteStatusClaimed = "claimed"
	InviteStatusRevoked = "revoked"

	MinProfileAge = 13
	MaxProfileAge = 150
)

const blockedPlanEntitlementsJSON = `{"description":"System-protected blocked/deactivated plan with zero compute, bot, companion, and inference access.","tier":"blocked","kind":"personal","price_cents":0,"price_monthly_cents":0,"currency":"USD","billing_interval":"month","status":"active","is_default":false,"is_public":false,"system_protected":true,"max_bots":0,"max_seats":1,"max_companions":0,"max_always_on":0,"allowed_sizes":[],"allowed_providers":[],"computer_hours_per_mo":0,"max_routines_per_bot":0,"monthly_token_limit":0,"monthly_spend_limit_usd":0,"storage_gb":0,"hugo_inference_enabled":false,"inference_credit_usd":0,"cloud_inference_models":[],"per_member_limits":{"enabled":true,"max_bots_per_member":0,"max_companions_per_member":0,"monthly_tokens_limit":0,"monthly_runs_limit":0,"monthly_spend_cents_limit":0},"aggregate_team_limits":{"enabled":true,"max_bots":0,"max_seats":1,"max_companions":0,"monthly_tokens_limit":0,"monthly_spend_cents_limit":0,"max_concurrent_runs":0}}`

// PlatformOnboardingSettings maps singleton table `platform_onboarding_settings`
// (`0035_cr049_invites_onboarding_profile.sql`).
type PlatformOnboardingSettings struct {
	ID                  string    `gorm:"column:id;primaryKey" json:"id"`
	DefaultSignupPlanID string    `gorm:"column:default_signup_plan_id;not null" json:"default_signup_plan_id"`
	DefaultJITPlanID    string    `gorm:"column:default_jit_plan_id;not null" json:"default_jit_plan_id"`
	UpdatedBy           string    `gorm:"column:updated_by;not null" json:"updated_by"`
	UpdatedAt           time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
	Version             int64     `gorm:"column:version;not null" json:"version"`
}

func (PlatformOnboardingSettings) TableName() string { return "platform_onboarding_settings" }

// UserInvite maps table `user_invites` (`0035_cr049_invites_onboarding_profile.sql`).
type UserInvite struct {
	ID          string     `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	UserID      string     `gorm:"column:user_id;not null;type:char(26)" json:"user_id"`
	Email       string     `gorm:"column:email;not null;uniqueIndex" json:"email"`
	DisplayName *string    `gorm:"column:display_name" json:"display_name,omitempty"`
	PlanID      string     `gorm:"column:plan_id;not null" json:"plan_id"`
	Status      string     `gorm:"column:status;not null" json:"status"`
	Note        string     `gorm:"column:note;not null" json:"note"`
	InvitedBy   string     `gorm:"column:invited_by;not null" json:"invited_by"`
	InvitedAt   time.Time  `gorm:"column:invited_at;not null" json:"invited_at"`
	UpdatedAt   time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
	ClaimedAt   *time.Time `gorm:"column:claimed_at" json:"claimed_at,omitempty"`
	RevokedAt   *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
}

func (UserInvite) TableName() string { return "user_invites" }

func (u *UserInvite) AfterFind(_ *gorm.DB) error {
	u.ID = trimBPChar(u.ID)
	u.UserID = trimBPChar(u.UserID)
	u.Email = strings.ToLower(strings.TrimSpace(u.Email))
	u.PlanID = strings.ToLower(strings.TrimSpace(u.PlanID))
	u.Status = strings.ToLower(strings.TrimSpace(u.Status))
	u.DisplayName = cloneStringPtr(u.DisplayName)
	u.InvitedAt = normTime(u.InvitedAt)
	u.UpdatedAt = normTime(u.UpdatedAt)
	if u.ClaimedAt != nil {
		t := normTime(*u.ClaimedAt)
		u.ClaimedAt = &t
	}
	if u.RevokedAt != nil {
		t := normTime(*u.RevokedAt)
		u.RevokedAt = &t
	}
	return nil
}

// IsBlockedPlanID reports whether planID is the canonical system-protected
// Blocked / Deactivated plan slug.
func IsBlockedPlanID(planID string) bool {
	return strings.EqualFold(strings.TrimSpace(planID), BlockedPlanID)
}

// NormalizePhoneNumber trims and validates an E.164 or standard phone number
// (7..15 ASCII digits; allowed formatting chars: optional leading '+', digits,
// spaces, '-', '(', ')', '.'; max 32 chars).
func NormalizePhoneNumber(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("phone_number is required")
	}
	if len(trimmed) > 32 {
		return "", errors.New("phone_number must be at most 32 characters")
	}
	digits := 0
	for i, r := range trimmed {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '+' && i == 0:
			continue
		case r == ' ' || r == '-' || r == '(' || r == ')' || r == '.':
			continue
		default:
			return "", errors.New("phone_number must contain only digits, optional leading +, spaces, hyphens, parentheses, or dots")
		}
	}
	if digits < 7 || digits > 15 {
		return "", errors.New("phone_number must contain between 7 and 15 digits")
	}
	return trimmed, nil
}

// ValidateProfileAge verifies age falls within [MinProfileAge, MaxProfileAge].
func ValidateProfileAge(age int) error {
	if age < MinProfileAge || age > MaxProfileAge {
		return fmt.Errorf("age must be between %d and %d", MinProfileAge, MaxProfileAge)
	}
	return nil
}

func isPostgresGorm(db *gorm.DB) bool {
	return db != nil && db.Dialector != nil && strings.EqualFold(db.Dialector.Name(), "postgres")
}

// HasTable reports whether tableName exists in the backing database (both
// PostgreSQL and SQLite) without emitting noisy SQL errors.
func HasTable(db *gorm.DB, tableName string) bool {
	if db == nil {
		return false
	}
	if isPostgresGorm(db) {
		var reg sql.NullString
		err := db.Raw("SELECT to_regclass(?)", tableName).Scan(&reg).Error
		return err == nil && reg.Valid && strings.TrimSpace(reg.String) != ""
	}
	var count int64
	err := db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", tableName).Scan(&count).Error
	return err == nil && count > 0
}

// HasColumn reports whether columnName exists on tableName.
func HasColumn(db *gorm.DB, tableName, columnName string) bool {
	if db == nil {
		return false
	}
	if isPostgresGorm(db) {
		var count int64
		err := db.Raw(
			"SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?",
			tableName, columnName,
		).Scan(&count).Error
		return err == nil && count > 0
	}
	rows, err := db.Raw(fmt.Sprintf(`PRAGMA table_info("%s")`, tableName)).Rows()
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt sql.NullString
		if scanErr := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); scanErr == nil && strings.EqualFold(name, columnName) {
			return true
		}
	}
	return false
}

// EnsureOnboardingSchema idempotently applies the CR-049 DDL mirror
// (`0035_cr049_invites_onboarding_profile.sql`) for both SQLite and PostgreSQL
// EnsureOnboardingTables creates the CR-049 additive profile columns on `users`
// plus `platform_onboarding_settings` and `user_invites` tables idempotently
// without pre-populating seed rows.
func EnsureOnboardingTables(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return errors.New("core: db is required")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gdb := db.WithContext(ctx)

	if HasTable(gdb, "users") {
		type colDef struct {
			name    string
			pgDef   string
			liteDef string
		}
		cols := []colDef{
			{name: "first_name", pgDef: "text", liteDef: "TEXT"},
			{name: "last_name", pgDef: "text", liteDef: "TEXT"},
			{name: "age", pgDef: "integer", liteDef: "INTEGER"},
			{name: "phone_number", pgDef: "text", liteDef: "TEXT"},
		}
		for _, c := range cols {
			if HasColumn(gdb, "users", c.name) {
				continue
			}
			def := c.liteDef
			if isPostgresGorm(gdb) {
				def = c.pgDef
			}
			if err := gdb.Exec(fmt.Sprintf(`ALTER TABLE users ADD COLUMN "%s" %s`, c.name, def)).Error; err != nil {
				return fmt.Errorf("core: add users.%s: %w", c.name, err)
			}
		}
	}

	var stmts []string
	if isPostgresGorm(gdb) {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS platform_onboarding_settings (
				id text PRIMARY KEY DEFAULT 'default',
				default_signup_plan_id text NOT NULL DEFAULT 'free',
				default_jit_plan_id text NOT NULL DEFAULT 'free',
				updated_by text NOT NULL DEFAULT 'seed',
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				version bigint NOT NULL DEFAULT 1 CHECK (version >= 1)
			)`,
			`CREATE TABLE IF NOT EXISTS user_invites (
				id char(26) PRIMARY KEY,
				user_id char(26) NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				email text NOT NULL UNIQUE,
				display_name text,
				plan_id text NOT NULL,
				status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'claimed', 'revoked')),
				note text NOT NULL DEFAULT '',
				invited_by text NOT NULL DEFAULT 'seed',
				invited_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
				claimed_at timestamptz,
				revoked_at timestamptz
			)`,
			`CREATE INDEX IF NOT EXISTS idx_user_invites_status_invited_at ON user_invites (status, invited_at DESC)`,
			`CREATE INDEX IF NOT EXISTS idx_user_invites_user_id ON user_invites (user_id)`,
		}
	} else {
		stmts = []string{
			`CREATE TABLE IF NOT EXISTS platform_onboarding_settings (
				id TEXT PRIMARY KEY DEFAULT 'default',
				default_signup_plan_id TEXT NOT NULL DEFAULT 'free',
				default_jit_plan_id TEXT NOT NULL DEFAULT 'free',
				updated_by TEXT NOT NULL DEFAULT 'seed',
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1)
			)`,
			`CREATE TABLE IF NOT EXISTS user_invites (
				id TEXT PRIMARY KEY,
				user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				email TEXT NOT NULL UNIQUE,
				display_name TEXT,
				plan_id TEXT NOT NULL,
				status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'claimed', 'revoked')),
				note TEXT NOT NULL DEFAULT '',
				invited_by TEXT NOT NULL DEFAULT 'seed',
				invited_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				claimed_at DATETIME,
				revoked_at DATETIME
			)`,
			`CREATE INDEX IF NOT EXISTS idx_user_invites_status_invited_at ON user_invites (status, invited_at DESC)`,
			`CREATE INDEX IF NOT EXISTS idx_user_invites_user_id ON user_invites (user_id)`,
		}
	}
	for _, stmt := range stmts {
		if err := gdb.Exec(stmt).Error; err != nil {
			return fmt.Errorf("core: ensure onboarding schema: %w", err)
		}
	}
	return nil
}

// test harnesses and runtime bootstrap.
func EnsureOnboardingSchema(ctx context.Context, db *gorm.DB) error {
	if err := EnsureOnboardingTables(ctx, db); err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gdb := db.WithContext(ctx)

	now := time.Now().UTC().Truncate(time.Microsecond)
	row := PlatformOnboardingSettings{
		ID:                  OnboardingSettingsSingletonID,
		DefaultSignupPlanID: DefaultOnboardingPlanID,
		DefaultJITPlanID:    DefaultOnboardingPlanID,
		UpdatedBy:           "seed",
		UpdatedAt:           now,
		Version:             1,
	}
	if err := gdb.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return fmt.Errorf("core: seed default onboarding settings: %w", err)
	}

	if HasTable(gdb, "plans") {
		if err := gdb.Exec(
			`INSERT INTO plans (id, name, entitlements) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			BlockedPlanID, BlockedPlanName, blockedPlanEntitlementsJSON,
		).Error; err != nil {
			return fmt.Errorf("core: seed blocked plan: %w", err)
		}
	}
	return nil
}

// ResolveDefaultSignupPlanIDTx reads `platform_onboarding_settings.default_signup_plan_id`
// inside tx, falling back cleanly to DefaultOnboardingPlanID (`free`) when the
// table or singleton row does not exist yet.
func ResolveDefaultSignupPlanIDTx(tx *gorm.DB) string {
	if tx == nil || !HasTable(tx, "platform_onboarding_settings") {
		return DefaultOnboardingPlanID
	}
	var row PlatformOnboardingSettings
	if err := tx.Table("platform_onboarding_settings").
		Where("id = ?", OnboardingSettingsSingletonID).
		Take(&row).Error; err != nil {
		return DefaultOnboardingPlanID
	}
	planID := strings.ToLower(strings.TrimSpace(row.DefaultSignupPlanID))
	if planID == "" {
		return DefaultOnboardingPlanID
	}
	return planID
}

// ResolveDefaultJITPlanIDTx reads `platform_onboarding_settings.default_jit_plan_id`
// inside tx. When `platform_onboarding_settings` is present and populated, it
// takes precedence (allowing Platform Admins to route all uninvited JIT logins
// to e.g. `pro` or `blocked`); otherwise it falls back to providerFallback and
// finally DefaultOnboardingPlanID (`free`).
func ResolveDefaultJITPlanIDTx(tx *gorm.DB, providerFallback string) string {
	fallback := strings.ToLower(strings.TrimSpace(providerFallback))
	if fallback == "" {
		fallback = DefaultOnboardingPlanID
	}
	if tx == nil || !HasTable(tx, "platform_onboarding_settings") {
		return fallback
	}
	var row PlatformOnboardingSettings
	if err := tx.Table("platform_onboarding_settings").
		Where("id = ?", OnboardingSettingsSingletonID).
		Take(&row).Error; err != nil {
		return fallback
	}
	planID := strings.ToLower(strings.TrimSpace(row.DefaultJITPlanID))
	if planID == "" {
		return fallback
	}
	return planID
}

// LookupPendingInviteByEmailTx returns the active pending `user_invites` row
// for normalizedEmail inside tx, or `(nil, false, nil)` when none exists or the
// `user_invites` table has not been initialized in minimal unit-test schemas.
func LookupPendingInviteByEmailTx(tx *gorm.DB, normalizedEmail string) (*UserInvite, bool, error) {
	if tx == nil {
		return nil, false, nil
	}
	email := strings.ToLower(strings.TrimSpace(normalizedEmail))
	if email == "" || !HasTable(tx, "user_invites") {
		return nil, false, nil
	}
	var inv UserInvite
	err := tx.Table("user_invites").
		Where("LOWER(email) = ? AND status = ?", email, InviteStatusPending).
		Take(&inv).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("core: lookup pending invite: %w", err)
	}
	return &inv, true, nil
}

// MarkInviteClaimedTx transitions a pending invite to `claimed` inside tx.
func MarkInviteClaimedTx(tx *gorm.DB, inviteID, userID string, now time.Time) error {
	if tx == nil || strings.TrimSpace(inviteID) == "" || !HasTable(tx, "user_invites") {
		return nil
	}
	ts := now.UTC().Truncate(time.Microsecond)
	updates := map[string]any{
		"status":     InviteStatusClaimed,
		"claimed_at": ts,
		"updated_at": ts,
	}
	if uid := strings.TrimSpace(userID); uid != "" {
		updates["user_id"] = uid
	}
	if err := tx.Table("user_invites").
		Where("id = ?", strings.TrimSpace(inviteID)).
		Updates(updates).Error; err != nil {
		return fmt.Errorf("core: mark invite claimed: %w", err)
	}
	return nil
}

// IsMissingTableError reports whether err is a SQLite or PostgreSQL error
// caused specifically by a table or column not existing in a minimal test schema
// (as opposed to a transient connection, timeout, or closed-DB error, which
// security-critical checks must fail closed on).
func IsMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "no such column") ||
		(strings.Contains(msg, "relation ") && strings.Contains(msg, " does not exist")) ||
		(strings.Contains(msg, "column ") && strings.Contains(msg, " does not exist"))
}

// HasBlockedPersonalAccount reports whether userID holds a membership in any
// personal workspace (`kind = 'personal'`) currently assigned to the
// system-protected `blocked` plan. Returns a non-nil error on database failure
// so callers can fail closed.
func (s *Store) HasBlockedPersonalAccount(ctx context.Context, userID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, nil
	}
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	db := s.dbFromCtx(ctx)
	var rawBlockedIDs []string
	if err := db.Table("accounts").
		Where("LOWER(plan_id) = ?", BlockedPlanID).
		Pluck("id", &rawBlockedIDs).Error; err != nil {
		if IsMissingTableError(err) {
			return false, nil
		}
		return false, fmt.Errorf("core: query blocked accounts: %w", err)
	}
	if len(rawBlockedIDs) == 0 {
		return false, nil
	}
	cleanBlockedIDs := make([]string, 0, len(rawBlockedIDs))
	for _, rawID := range rawBlockedIDs {
		if aid := trimBPChar(rawID); aid != "" {
			cleanBlockedIDs = append(cleanBlockedIDs, aid)
		}
	}
	if len(cleanBlockedIDs) == 0 {
		return false, nil
	}
	kinds, err := s.ListAccountKinds(ctx, cleanBlockedIDs)
	if err != nil {
		return false, fmt.Errorf("core: list blocked account kinds: %w", err)
	}
	personalBlockedIDs := make([]string, 0, len(cleanBlockedIDs))
	for _, aid := range cleanBlockedIDs {
		if k := kinds[aid]; k == "" || k == AccountKindPersonal {
			personalBlockedIDs = append(personalBlockedIDs, aid)
		}
	}
	if len(personalBlockedIDs) == 0 {
		return false, nil
	}
	if s.Dialect() == DialectPostgres {
		matched := false
		if txErr := s.InTx(ctx, func(txCtx context.Context) error {
			txDB := s.TxDB(txCtx)
			var prevAcct string
			_ = txDB.Raw("SELECT COALESCE(current_setting('app.account_id', true), '')").Scan(&prevAcct).Error
			defer func() {
				_ = txDB.Exec("SELECT set_config('app.account_id', ?, true)", prevAcct).Error
			}()
			for _, aid := range personalBlockedIDs {
				if err := txDB.Exec("SELECT set_config('app.account_id', ?, true)", aid).Error; err != nil {
					return err
				}
				var cnt int64
				if err := txDB.Table("memberships").
					Where("account_id = ? AND user_id = ?", aid, uid).
					Count(&cnt).Error; err != nil {
					return err
				}
				if cnt > 0 {
					matched = true
					return nil
				}
			}
			return nil
		}); txErr != nil {
			if IsMissingTableError(txErr) {
				return false, nil
			}
			return false, fmt.Errorf("core: query personal blocked memberships: %w", txErr)
		}
		return matched, nil
	}
	var cnt int64
	if err := db.Table("memberships").
		Where("account_id IN ? AND user_id = ?", personalBlockedIDs, uid).
		Count(&cnt).Error; err != nil {
		if IsMissingTableError(err) {
			return false, nil
		}
		return false, fmt.Errorf("core: query personal blocked memberships: %w", err)
	}
	return cnt > 0, nil
}
