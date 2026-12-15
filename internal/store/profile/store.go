package profile

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/hugo-ai/hugo/db"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultTokenLimit = 50
	maxTokenLimit     = 200
)

// Config configures Open for a standalone profile Store.
type Config struct {
	Dialect corestore.Dialect
	DSN     string
	Logger  *slog.Logger
	Clock   ports.Clock
}

// Option customizes NewFromGORM.
type Option func(*Store)

// WithLogger attaches a structured logger to the Store.
func WithLogger(l *slog.Logger) Option {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithClock overrides the Store clock (defaults to real UTC clock).
func WithClock(c ports.Clock) Option {
	return func(s *Store) {
		if c != nil {
			s.clock = c
		}
	}
}

// Store implements dual-dialect persistence for CAP-USER-PROFILE.
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	dialect corestore.Dialect
	ownsDB  bool
	logger  *slog.Logger
	clock   ports.Clock
}

// Open opens a PostgreSQL or pure-Go SQLite connection for cfg and verifies it
// with a ping.
func Open(ctx context.Context, cfg Config) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(cfg.DSN) == "" {
		return nil, fmt.Errorf("%w: empty database DSN", ports.ErrInvalidInput)
	}

	gcfg := &gorm.Config{
		Logger:                 gormlogger.Default.LogMode(gormlogger.Silent),
		SkipDefaultTransaction: true,
		PrepareStmt:            false,
		NamingStrategy:         schema.NamingStrategy{SingularTable: false},
	}

	var (
		sqlDB  *sql.DB
		gormDB *gorm.DB
		err    error
	)

	switch cfg.Dialect {
	case corestore.DialectPostgres:
		pgCfg, parseErr := pgx.ParseConfig(cfg.DSN)
		if parseErr != nil {
			return nil, fmt.Errorf("profile store: parse postgres dsn: %w", parseErr)
		}
		sqlDB = stdlib.OpenDB(*pgCfg)
		gormDB, err = gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), gcfg)
	case corestore.DialectSQLite:
		sqlDB, err = sql.Open("sqlite", cfg.DSN)
		if err != nil {
			return nil, fmt.Errorf("profile store: open sqlite: %w", err)
		}
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
		sqlDB.SetConnMaxIdleTime(0)
		sqlDB.SetConnMaxLifetime(0)
		if _, pragmaErr := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); pragmaErr != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("profile store: enable sqlite foreign_keys: %w", pragmaErr)
		}
		gormDB, err = gorm.Open(corestore.NewSQLiteDialectorWithConn(sqlDB), gcfg)
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, cfg.Dialect)
	}
	if err != nil {
		if sqlDB != nil {
			_ = sqlDB.Close()
		}
		return nil, fmt.Errorf("profile store: open gorm: %w", err)
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("profile store: ping database: %w", err)
	}

	s := &Store{
		db:      gormDB,
		sqlDB:   sqlDB,
		dialect: cfg.Dialect,
		ownsDB:  true,
		logger:  cfg.Logger,
		clock:   cfg.Clock,
	}
	return s, nil
}

// NewFromGORM wraps an existing GORM DB handle (for example from *corestore.Store)
// without taking ownership of the underlying connection pool.
func NewFromGORM(gormDB *gorm.DB, dialect corestore.Dialect, opts ...Option) (*Store, error) {
	if gormDB == nil {
		return nil, fmt.Errorf("%w: nil gorm db", ports.ErrInvalidInput)
	}
	sqlDB, err := gormDB.DB()
	if err != nil {
		return nil, fmt.Errorf("profile store: unwrap sql.DB: %w", err)
	}
	s := &Store{
		db:      gormDB,
		sqlDB:   sqlDB,
		dialect: dialect,
		ownsDB:  false,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// NewFromSQLDB wraps an existing *sql.DB handle (for example hugod's shared
// SQLite database) without taking ownership of the underlying connection pool.
func NewFromSQLDB(sqlDB *sql.DB, dialect corestore.Dialect, opts ...Option) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: nil sql.DB", ports.ErrInvalidInput)
	}
	gcfg := &gorm.Config{
		Logger:                 gormlogger.Default.LogMode(gormlogger.Silent),
		SkipDefaultTransaction: true,
		PrepareStmt:            false,
		NamingStrategy:         schema.NamingStrategy{SingularTable: false},
	}
	var dialector gorm.Dialector
	switch dialect {
	case corestore.DialectPostgres:
		dialector = postgres.New(postgres.Config{Conn: sqlDB})
	case corestore.DialectSQLite:
		dialector = corestore.NewSQLiteDialectorWithConn(sqlDB)
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
	gormDB, err := gorm.Open(dialector, gcfg)
	if err != nil {
		return nil, fmt.Errorf("profile store: open gorm from sql.DB: %w", err)
	}
	s := &Store{
		db:      gormDB,
		sqlDB:   sqlDB,
		dialect: dialect,
		ownsDB:  false,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// LocalPrincipal identifies an authenticated local hugod caller whose
// account, user, and membership rows should be ensured idempotently in
// hugod's local SQLite store when cloud state has not been synced yet.
type LocalPrincipal struct {
	AccountID   string
	UserID      string
	Email       string
	DisplayName string
}

// EnsureLocalPrincipal idempotently ensures account, user, and membership rows
// exist for an already-authorized local hugod caller without overwriting any
// existing profile data.
func (s *Store) EnsureLocalPrincipal(ctx context.Context, p LocalPrincipal) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("%w: nil store", ports.ErrInvalidInput)
	}
	acct := strings.TrimSpace(p.AccountID)
	uid := strings.TrimSpace(p.UserID)
	if acct == "" || uid == "" {
		return fmt.Errorf("%w: account_id and user_id are required", ports.ErrInvalidInput)
	}

	now := s.now()
	return s.withTenantTx(ctx, acct, func(tx *gorm.DB) error {
		var acctCount int64
		if err := tx.Table("accounts").Where("id = ?", acct).Count(&acctCount).Error; err != nil {
			return fmt.Errorf("profile store: check local account: %w", err)
		}
		if acctCount == 0 {
			slug := sanitizeLocalIdentifier(acct)
			if slug == "" {
				slug = "acct-" + shortHash(acct)
			}
			var slugCount int64
			if err := tx.Table("accounts").Where("slug = ?", slug).Count(&slugCount).Error; err != nil {
				return fmt.Errorf("profile store: check local account slug: %w", err)
			}
			if slugCount > 0 {
				slug = slug + "-" + shortHash(acct)
			}
			if err := tx.Exec(
				`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				acct, acct, slug, "free", now,
			).Error; err != nil {
				return fmt.Errorf("profile store: insert local account: %w", err)
			}
		}

		var userCount int64
		if err := tx.Table("users").Where("id = ?", uid).Count(&userCount).Error; err != nil {
			return fmt.Errorf("profile store: check local user: %w", err)
		}
		if userCount == 0 {
			email := deriveLocalEmail(uid, p.Email)
			var emailCount int64
			if err := tx.Table("users").Where("email = ?", email).Count(&emailCount).Error; err != nil {
				return fmt.Errorf("profile store: check local email: %w", err)
			}
			if emailCount > 0 {
				email = fmt.Sprintf("user-%s@local.hugo.test", shortHash(acct+"|"+uid))
			}

			displayName := strings.TrimSpace(p.DisplayName)
			if displayName == "" {
				if uid == "local-owner" {
					displayName = "Local Owner"
				} else {
					displayName = uid
				}
			}

			cols, err := s.tableColumns(ctx, tx, "users")
			if err != nil {
				return fmt.Errorf("profile store: inspect local users columns: %w", err)
			}
			if hasCol(cols, "updated_at") && hasCol(cols, "profile_version") && hasCol(cols, "notification_preferences") {
				if err := tx.Exec(
					`INSERT INTO users (id, email, display_name, auth_type, status, notification_preferences, profile_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
					uid, email, displayName, "local", "active", "{}", 1, now, now,
				).Error; err != nil {
					return fmt.Errorf("profile store: insert local user: %w", err)
				}
			} else {
				if err := tx.Exec(
					`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
					uid, email, displayName, "local", "active", now,
				).Error; err != nil {
					return fmt.Errorf("profile store: insert local user: %w", err)
				}
			}
		}

		member, err := checkMembership(tx, acct, uid)
		if err != nil {
			return fmt.Errorf("profile store: check local membership: %w", err)
		}
		if !member {
			memID := "locmem_" + shortHash(acct+"|"+uid)
			if err := tx.Exec(
				`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
				memID, acct, uid, now,
			).Error; err != nil {
				return fmt.Errorf("profile store: insert local membership: %w", err)
			}
		}
		return nil
	})
}

func deriveLocalEmail(userID, rawEmail string) string {
	if trimmed := strings.ToLower(strings.TrimSpace(rawEmail)); strings.Contains(trimmed, "@") {
		return trimmed
	}
	if trimmed := strings.ToLower(strings.TrimSpace(userID)); strings.Contains(trimmed, "@") {
		return trimmed
	}
	local := sanitizeLocalIdentifier(userID)
	if local == "" {
		local = "local-user"
	}
	return local + "@local.hugo.test"
}

func sanitizeLocalIdentifier(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-.")
}

func shortHash(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:8])
}

// Close releases the underlying SQL connection if the Store owns it.
func (s *Store) Close() error {
	if s == nil || !s.ownsDB || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// DB exposes the underlying *gorm.DB for tests and migration helpers.
func (s *Store) DB() *gorm.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// Dialect returns the active SQL dialect.
func (s *Store) Dialect() corestore.Dialect {
	if s == nil {
		return ""
	}
	return s.dialect
}

func (s *Store) now() time.Time {
	if s != nil && s.clock != nil {
		return s.clock.Now().UTC()
	}
	return time.Now().UTC()
}

// sqliteProfileColumns mirrors db/migrations/0021_user_profiles.sql and
// db/migrations/0035_cr049_invites_onboarding_profile.sql for SQLite.
var sqliteProfileColumns = []struct {
	name string
	ddl  string
}{
	{name: "first_name", ddl: "ALTER TABLE users ADD COLUMN first_name TEXT"},
	{name: "last_name", ddl: "ALTER TABLE users ADD COLUMN last_name TEXT"},
	{name: "age", ddl: "ALTER TABLE users ADD COLUMN age INTEGER"},
	{name: "phone_number", ddl: "ALTER TABLE users ADD COLUMN phone_number TEXT"},
	{name: "avatar_url", ddl: "ALTER TABLE users ADD COLUMN avatar_url TEXT"},
	{name: "locale", ddl: "ALTER TABLE users ADD COLUMN locale TEXT"},
	{name: "timezone", ddl: "ALTER TABLE users ADD COLUMN timezone TEXT"},
	{name: "bio", ddl: "ALTER TABLE users ADD COLUMN bio TEXT"},
	{name: "job_title", ddl: "ALTER TABLE users ADD COLUMN job_title TEXT"},
	{name: "notification_preferences", ddl: "ALTER TABLE users ADD COLUMN notification_preferences TEXT NOT NULL DEFAULT '{}'"},
	{name: "profile_version", ddl: "ALTER TABLE users ADD COLUMN profile_version INTEGER NOT NULL DEFAULT 1"},
	{name: "updated_at", ddl: "ALTER TABLE users ADD COLUMN updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP"},
}

// EnsureSchema applies the expand-only 0021_user_profiles columns idempotently
// on the active database dialect. On SQLite, base 0001_core tables are also
// ensured first when absent.
func (s *Store) EnsureSchema(ctx context.Context) error {
	if s == nil || s.sqlDB == nil {
		return fmt.Errorf("%w: nil profile store", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if s.dialect == corestore.DialectSQLite {
		return EnsureSQLiteSchema(ctx, s.sqlDB)
	}
	return ApplyPostgresMigrationUp(ctx, s.sqlDB)
}

// EnsureSQLiteSchema idempotently ensures 0001_core tables and 0021_user_profiles
// columns on a SQLite database handle.
func EnsureSQLiteSchema(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return fmt.Errorf("%w: nil sql.DB", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := corestore.MigrateSQLite(ctx, sqlDB); err != nil {
		return fmt.Errorf("profile store: migrate core sqlite schema: %w", err)
	}
	cols, err := tableColumnsSQLite(ctx, sqlDB, "users")
	if err != nil {
		return fmt.Errorf("profile store: inspect users columns: %w", err)
	}
	for _, col := range sqliteProfileColumns {
		if _, exists := cols[col.name]; exists {
			continue
		}
		if _, err := sqlDB.ExecContext(ctx, col.ddl); err != nil {
			return fmt.Errorf("profile store: add users.%s: %w", col.name, err)
		}
	}
	return nil
}

// ApplyPostgresMigrationUp executes the goose Up section of
// db/migrations/0021_user_profiles.sql against PostgreSQL.
func ApplyPostgresMigrationUp(ctx context.Context, sqlDB *sql.DB) error {
	if sqlDB == nil {
		return fmt.Errorf("%w: nil sql.DB", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := fs.ReadFile(db.CloudMigrations(), "0021_user_profiles.sql")
	if err != nil {
		return fmt.Errorf("profile store: read 0021_user_profiles.sql: %w", err)
	}
	upSQL := extractGooseUpSQL(string(raw))
	if strings.TrimSpace(upSQL) == "" {
		return errors.New("profile store: empty goose Up SQL in 0021_user_profiles.sql")
	}
	if _, err := sqlDB.ExecContext(ctx, upSQL); err != nil {
		return fmt.Errorf("profile store: apply 0021_user_profiles.sql: %w", err)
	}
	return nil
}

func extractGooseUpSQL(src string) string {
	lines := strings.Split(src, "\n")
	var out []string
	inUp := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "-- +goose Up") {
			inUp = true
			continue
		}
		if strings.HasPrefix(trimmed, "-- +goose Down") {
			break
		}
		if inUp {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func (s *Store) withTenantTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == corestore.DialectPostgres && strings.TrimSpace(accountID) != "" {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

func checkMembership(tx *gorm.DB, accountID, userID string) (bool, error) {
	var count int64
	if err := tx.Table("memberships").
		Where("account_id = ? AND user_id = ?", accountID, userID).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetProfile returns the user profile for (accountID, userID).
// Cross-tenant or unknown users return ports.ErrNotFound.
func (s *Store) GetProfile(ctx context.Context, accountID, userID string) (ProfileRecord, error) {
	acct := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	if acct == "" || uid == "" {
		return ProfileRecord{}, ports.ErrNotFound
	}

	var rec ProfileRecord
	err := s.withTenantTx(ctx, acct, func(tx *gorm.DB) error {
		member, err := checkMembership(tx, acct, uid)
		if err != nil {
			return err
		}
		if !member {
			return ports.ErrNotFound
		}
		loaded, err := s.readProfileRow(ctx, tx, uid)
		if err != nil {
			return err
		}
		rec = loaded
		return nil
	})
	if err != nil {
		return ProfileRecord{}, err
	}
	return rec, nil
}

// UpdateProfile partially updates mutable profile fields on `users` for
// (accountID, userID), incrementing profile_version and updating updated_at.
// Canonical login email is never modified.
func (s *Store) UpdateProfile(ctx context.Context, accountID, userID string, patch ProfilePatch) (ProfileRecord, error) {
	acct := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	if acct == "" || uid == "" {
		return ProfileRecord{}, ports.ErrNotFound
	}

	var updated ProfileRecord
	err := s.withTenantTx(ctx, acct, func(tx *gorm.DB) error {
		member, err := checkMembership(tx, acct, uid)
		if err != nil {
			return err
		}
		if !member {
			return ports.ErrNotFound
		}

		current, err := s.readProfileRow(ctx, tx, uid)
		if err != nil {
			return err
		}

		cols, err := s.tableColumns(ctx, tx, "users")
		if err != nil {
			return err
		}

		now := s.now()
		updates := map[string]any{}

		if patch.DisplayName.Set {
			updates["display_name"] = nullableStringParam(patch.DisplayName.Value)
		}
		if patch.FirstName.Set && hasCol(cols, "first_name") {
			updates["first_name"] = nullableStringParam(patch.FirstName.Value)
		}
		if patch.LastName.Set && hasCol(cols, "last_name") {
			updates["last_name"] = nullableStringParam(patch.LastName.Value)
		}
		if patch.Age.Set && hasCol(cols, "age") {
			if patch.Age.Value == nil {
				updates["age"] = nil
			} else {
				updates["age"] = *patch.Age.Value
			}
		}
		if patch.PhoneNumber.Set && hasCol(cols, "phone_number") {
			updates["phone_number"] = nullableStringParam(patch.PhoneNumber.Value)
		}
		if patch.AvatarURL.Set && hasCol(cols, "avatar_url") {
			updates["avatar_url"] = nullableStringParam(patch.AvatarURL.Value)
		}
		if patch.Locale.Set && hasCol(cols, "locale") {
			updates["locale"] = nullableStringParam(patch.Locale.Value)
		}
		if patch.Timezone.Set && hasCol(cols, "timezone") {
			updates["timezone"] = nullableStringParam(patch.Timezone.Value)
		}
		if patch.Bio.Set && hasCol(cols, "bio") {
			updates["bio"] = nullableStringParam(patch.Bio.Value)
		}
		if patch.JobTitle.Set && hasCol(cols, "job_title") {
			updates["job_title"] = nullableStringParam(patch.JobTitle.Value)
		}
		if patch.HasNotificationPrefs && hasCol(cols, "notification_preferences") {
			merged := mergeNotificationPrefs(current.NotificationPreferences, patch.NotificationPreferences)
			rawJSON, err := json.Marshal(merged)
			if err != nil {
				return fmt.Errorf("profile store: marshal notification_preferences: %w", err)
			}
			updates["notification_preferences"] = string(rawJSON)
		}
		if hasCol(cols, "profile_version") {
			updates["profile_version"] = current.ProfileVersion + 1
		}
		if hasCol(cols, "updated_at") {
			updates["updated_at"] = now
		}

		if len(updates) > 0 {
			res := tx.Table("users").Where("id = ?", uid).Updates(updates)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ports.ErrNotFound
			}
		}

		reloaded, err := s.readProfileRow(ctx, tx, uid)
		if err != nil {
			return err
		}
		updated = reloaded
		return nil
	})
	if err != nil {
		return ProfileRecord{}, err
	}
	return updated, nil
}

// ListAuthMethods returns the sanitized linked OIDC/SSO authentication methods
// for (accountID, userID). Secret columns (`secret_ref`, `idp_subject`) are
// never selected or returned.
func (s *Store) ListAuthMethods(ctx context.Context, accountID, userID string) ([]AuthMethodRecord, error) {
	acct := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	if acct == "" || uid == "" {
		return nil, ports.ErrNotFound
	}

	var items []AuthMethodRecord
	err := s.withTenantTx(ctx, acct, func(tx *gorm.DB) error {
		member, err := checkMembership(tx, acct, uid)
		if err != nil {
			return err
		}
		if !member {
			return ports.ErrNotFound
		}

		type userAuthRow struct {
			ID        string         `gorm:"column:id"`
			Email     string         `gorm:"column:email"`
			AuthType  string         `gorm:"column:auth_type"`
			IDP       sql.NullString `gorm:"column:idp"`
			CreatedAt time.Time      `gorm:"column:created_at"`
		}
		var u userAuthRow
		// Explicitly project only non-secret columns (never idp_subject).
		err = tx.Table("users").
			Select("id, email, auth_type, idp, created_at").
			Where("id = ?", uid).
			First(&u).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return err
		}

		idp := strings.TrimSpace(u.IDP.String)
		if idp == "" && strings.EqualFold(strings.TrimSpace(u.AuthType), "local") {
			items = []AuthMethodRecord{}
			return nil
		}
		if idp == "" {
			idp = "custom"
		}

		type providerRow struct {
			ID     string `gorm:"column:id"`
			IDP    string `gorm:"column:idp"`
			Issuer string `gorm:"column:issuer"`
		}
		var prov providerRow
		// Explicitly project only non-secret columns (never secret_ref).
		provErr := tx.Table("oidc_providers").
			Select("id, idp, issuer").
			Where("account_id = ? AND idp = ? AND enabled = ?", acct, idp, true).
			Order("id ASC").
			First(&prov).Error
		if provErr != nil && !errors.Is(provErr, gorm.ErrRecordNotFound) {
			// Fall back safely if oidc_providers uses integer boolean or lacks rows.
			provErr = tx.Table("oidc_providers").
				Select("id, idp, issuer").
				Where("account_id = ? AND idp = ?", acct, idp).
				Order("id ASC").
				First(&prov).Error
			if provErr != nil && !errors.Is(provErr, gorm.ErrRecordNotFound) {
				return provErr
			}
		}

		methodID := u.ID
		if strings.TrimSpace(prov.ID) != "" {
			methodID = prov.ID
		}
		preset := normalizeProviderPreset(idp, prov.Issuer)
		lastUsed := s.latestSessionActivity(ctx, tx, acct, uid)

		items = []AuthMethodRecord{
			{
				ID:             methodID,
				IDP:            idp,
				ProviderPreset: preset,
				Email:          u.Email,
				Verified:       true,
				LinkedAt:       u.CreatedAt.UTC(),
				LastUsedAt:     lastUsed,
			},
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []AuthMethodRecord{}
	}
	return items, nil
}

// ListTokens returns one page of active (non-revoked, unexpired) sessions and
// class-scoped tokens for (accountID, userID) ordered by ULID ascending.
// `refresh_hash` is never selected or returned.
func (s *Store) ListTokens(ctx context.Context, accountID, userID string, opts TokenListOpts) (TokenPage, error) {
	acct := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	if acct == "" || uid == "" {
		return TokenPage{}, ports.ErrNotFound
	}

	limit := opts.Limit
	if limit <= 0 {
		limit = defaultTokenLimit
	}
	if limit > maxTokenLimit {
		limit = maxTokenLimit
	}

	var page TokenPage
	err := s.withTenantTx(ctx, acct, func(tx *gorm.DB) error {
		member, err := checkMembership(tx, acct, uid)
		if err != nil {
			return err
		}
		if !member {
			return ports.ErrNotFound
		}

		cols, err := s.tableColumns(ctx, tx, "sessions")
		if err != nil {
			return err
		}

		now := s.now()
		// Explicitly enumerate non-secret columns only; refresh_hash is NEVER queried.
		selectCols := []string{"id", "expires_at"}
		hasTokenClass := hasCol(cols, "token_class")
		hasLabel := hasCol(cols, "label")
		hasClientLabel := hasCol(cols, "client_label")
		hasEndpointKind := hasCol(cols, "endpoint_kind")
		hasDeviceID := hasCol(cols, "device_id")
		hasCreatedAt := hasCol(cols, "created_at")
		hasLastUsedAt := hasCol(cols, "last_used_at")
		hasIdleExpiresAt := hasCol(cols, "idle_expires_at")
		hasMaxExpiresAt := hasCol(cols, "max_expires_at")
		hasReauthRequired := hasCol(cols, "reauth_required")

		if hasTokenClass {
			selectCols = append(selectCols, "token_class")
		}
		if hasLabel {
			selectCols = append(selectCols, "label")
		}
		if hasClientLabel {
			selectCols = append(selectCols, "client_label")
		}
		if hasEndpointKind {
			selectCols = append(selectCols, "endpoint_kind")
		}
		if hasDeviceID {
			selectCols = append(selectCols, "device_id")
		}
		if hasCreatedAt {
			selectCols = append(selectCols, "created_at")
		}
		if hasLastUsedAt {
			selectCols = append(selectCols, "last_used_at")
		}
		if hasIdleExpiresAt {
			selectCols = append(selectCols, "idle_expires_at")
		}
		if hasMaxExpiresAt {
			selectCols = append(selectCols, "max_expires_at")
		}
		if hasReauthRequired {
			selectCols = append(selectCols, "reauth_required")
		}

		q := tx.Table("sessions").
			Select(strings.Join(selectCols, ", ")).
			Where("account_id = ? AND user_id = ? AND revoked_at IS NULL AND expires_at > ?", acct, uid, now)
		if after := strings.TrimSpace(opts.AfterID); after != "" {
			q = q.Where("id > ?", after)
		}
		rows, err := q.Order("id ASC").Limit(limit + 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()

		items := make([]TokenSummaryRecord, 0, limit)
		for rows.Next() {
			rec, scanErr := scanTokenSummaryRow(
				rows,
				selectCols,
				now,
			)
			if scanErr != nil {
				return scanErr
			}
			items = append(items, rec)
		}
		if err := rows.Err(); err != nil {
			return err
		}

		if len(items) > limit {
			items = items[:limit]
			page.NextAfterID = items[len(items)-1].ID
		}
		page.Items = items
		return nil
	})
	if err != nil {
		return TokenPage{}, err
	}
	if page.Items == nil {
		page.Items = []TokenSummaryRecord{}
	}
	return page, nil
}

// RevokeToken idempotently revokes a session/token owned by (accountID, userID).
// Tokens belonging to another user or another tenant return ports.ErrNotFound.
func (s *Store) RevokeToken(ctx context.Context, accountID, userID, tokenID string) error {
	acct := strings.TrimSpace(accountID)
	uid := strings.TrimSpace(userID)
	tid := strings.TrimSpace(tokenID)
	if acct == "" || uid == "" || tid == "" {
		return ports.ErrNotFound
	}

	return s.withTenantTx(ctx, acct, func(tx *gorm.DB) error {
		member, err := checkMembership(tx, acct, uid)
		if err != nil {
			return err
		}
		if !member {
			return ports.ErrNotFound
		}

		type sessionOwnershipRow struct {
			ID        string       `gorm:"column:id"`
			RevokedAt sql.NullTime `gorm:"column:revoked_at"`
		}
		var existing sessionOwnershipRow
		err = tx.Table("sessions").
			Select("id, revoked_at").
			Where("id = ? AND account_id = ? AND user_id = ?", tid, acct, uid).
			First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ErrNotFound
		}
		if err != nil {
			return err
		}
		if existing.RevokedAt.Valid {
			return nil
		}

		now := s.now()
		res := tx.Table("sessions").
			Where("id = ? AND account_id = ? AND user_id = ? AND revoked_at IS NULL", tid, acct, uid).
			Update("revoked_at", now)
		if res.Error != nil {
			return res.Error
		}
		return nil
	})
}

func (s *Store) readProfileRow(ctx context.Context, tx *gorm.DB, userID string) (ProfileRecord, error) {
	cols, err := s.tableColumns(ctx, tx, "users")
	if err != nil {
		return ProfileRecord{}, err
	}

	selectCols := []string{"id", "email", "display_name", "created_at"}
	for _, optCol := range []string{
		"first_name",
		"last_name",
		"age",
		"phone_number",
		"avatar_url",
		"locale",
		"timezone",
		"bio",
		"job_title",
		"notification_preferences",
		"profile_version",
		"updated_at",
	} {
		if hasCol(cols, optCol) {
			selectCols = append(selectCols, optCol)
		}
	}

	rows, err := tx.Table("users").
		Select(strings.Join(selectCols, ", ")).
		Where("id = ?", userID).
		Limit(1).
		Rows()
	if err != nil {
		return ProfileRecord{}, err
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ProfileRecord{}, err
		}
		return ProfileRecord{}, ports.ErrNotFound
	}

	rawVals := make([]any, len(selectCols))
	ptrs := make([]any, len(selectCols))
	for i := range rawVals {
		ptrs[i] = &rawVals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return ProfileRecord{}, err
	}

	rec := ProfileRecord{
		ProfileVersion: 1,
	}
	var updatedAtSet bool
	for i, col := range selectCols {
		v := rawVals[i]
		switch col {
		case "id":
			rec.UserID = asString(v)
		case "email":
			rec.Email = asString(v)
		case "display_name":
			rec.DisplayName = asOptionalString(v)
		case "first_name":
			rec.FirstName = asOptionalString(v)
		case "last_name":
			rec.LastName = asOptionalString(v)
		case "age":
			if n, ok := asInt64(v); ok && n > 0 {
				ageVal := int(n)
				rec.Age = &ageVal
			}
		case "phone_number":
			rec.PhoneNumber = asOptionalString(v)
		case "avatar_url":
			rec.AvatarURL = asOptionalString(v)
		case "locale":
			rec.Locale = asOptionalString(v)
		case "timezone":
			rec.Timezone = asOptionalString(v)
		case "bio":
			rec.Bio = asOptionalString(v)
		case "job_title":
			rec.JobTitle = asOptionalString(v)
		case "notification_preferences":
			if raw := strings.TrimSpace(asString(v)); raw != "" && raw != "{}" {
				var prefs NotificationPreferencesRecord
				if err := json.Unmarshal([]byte(raw), &prefs); err == nil {
					rec.NotificationPreferences = &prefs
				}
			}
		case "profile_version":
			if n, ok := asInt64(v); ok && n > 0 {
				rec.ProfileVersion = n
			}
		case "created_at":
			if ts, ok := asTime(v); ok {
				rec.CreatedAt = ts.UTC()
			}
		case "updated_at":
			if ts, ok := asTime(v); ok {
				rec.UpdatedAt = ts.UTC()
				updatedAtSet = true
			}
		}
	}
	if !updatedAtSet || rec.UpdatedAt.IsZero() {
		if !rec.CreatedAt.IsZero() {
			rec.UpdatedAt = rec.CreatedAt
		} else {
			rec.UpdatedAt = s.now()
		}
	}
	if rec.NotificationPreferences == nil {
		rec.NotificationPreferences = &NotificationPreferencesRecord{}
	}
	// Close the row cursor before issuing secondary queries on SQLite
	// (MaxOpenConns=1 deadlocks if a second query runs while a cursor is open).
	_ = rows.Close()
	if corestore.HasTable(tx, "user_password_credentials") {
		var pwdCount int64
		if countErr := tx.Table("user_password_credentials").
			Where("user_id = ?", userID).
			Count(&pwdCount).Error; countErr == nil && pwdCount > 0 {
			rec.HasPassword = true
		}
	}
	return rec, nil
}

func (s *Store) latestSessionActivity(ctx context.Context, tx *gorm.DB, accountID, userID string) *time.Time {
	cols, err := s.tableColumns(ctx, tx, "sessions")
	if err != nil || !hasCol(cols, "last_used_at") {
		return nil
	}
	var raw any
	row := tx.Table("sessions").
		Select("MAX(last_used_at)").
		Where("account_id = ? AND user_id = ?", accountID, userID).
		Row()
	if row == nil {
		return nil
	}
	if err := row.Scan(&raw); err != nil {
		return nil
	}
	if ts, ok := asTime(raw); ok && !ts.IsZero() {
		utc := ts.UTC()
		return &utc
	}
	return nil
}

func (s *Store) tableColumns(ctx context.Context, tx *gorm.DB, table string) (map[string]struct{}, error) {
	if s.dialect == corestore.DialectSQLite {
		return tableColumnsSQLiteTx(tx, table)
	}
	return tableColumnsPostgresTx(ctx, tx, table)
}

func tableColumnsSQLite(ctx context.Context, sqlDB *sql.DB, table string) (map[string]struct{}, error) {
	rows, err := sqlDB.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s);", table))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols := make(map[string]struct{})
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = struct{}{}
	}
	return cols, rows.Err()
}

func tableColumnsSQLiteTx(tx *gorm.DB, table string) (map[string]struct{}, error) {
	rows, err := tx.Raw(fmt.Sprintf("PRAGMA table_info(%s);", table)).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols := make(map[string]struct{})
	for rows.Next() {
		var (
			cid        int
			name       string
			colType    string
			notNull    int
			defaultVal sql.NullString
			pk         int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &defaultVal, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = struct{}{}
	}
	return cols, rows.Err()
}

func tableColumnsPostgresTx(ctx context.Context, tx *gorm.DB, table string) (map[string]struct{}, error) {
	rows, err := tx.WithContext(ctx).Raw(
		`SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ?`,
		table,
	).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols := make(map[string]struct{})
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = struct{}{}
	}
	return cols, rows.Err()
}

func scanTokenSummaryRow(rows *sql.Rows, selectCols []string, now time.Time) (TokenSummaryRecord, error) {
	rawVals := make([]any, len(selectCols))
	ptrs := make([]any, len(selectCols))
	for i := range rawVals {
		ptrs[i] = &rawVals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return TokenSummaryRecord{}, err
	}

	rec := TokenSummaryRecord{
		TokenClass: "web_session",
		CreatedAt:  now,
	}
	var (
		label       string
		clientLabel string
	)
	for i, col := range selectCols {
		v := rawVals[i]
		switch col {
		case "id":
			rec.ID = asString(v)
		case "token_class":
			if tc := strings.TrimSpace(asString(v)); tc != "" {
				rec.TokenClass = tc
			}
		case "label":
			label = strings.TrimSpace(asString(v))
		case "client_label":
			clientLabel = strings.TrimSpace(asString(v))
		case "endpoint_kind":
			rec.EndpointKind = asOptionalString(v)
		case "device_id":
			rec.DeviceID = asOptionalString(v)
		case "created_at":
			if ts, ok := asTime(v); ok && !ts.IsZero() {
				rec.CreatedAt = ts.UTC()
			}
		case "last_used_at":
			if ts, ok := asTime(v); ok && !ts.IsZero() {
				utc := ts.UTC()
				rec.LastUsedAt = &utc
			}
		case "expires_at":
			if ts, ok := asTime(v); ok && !ts.IsZero() {
				rec.ExpiresAt = ts.UTC()
			}
		case "idle_expires_at":
			if ts, ok := asTime(v); ok && !ts.IsZero() {
				utc := ts.UTC()
				rec.IdleExpiresAt = &utc
			}
		case "max_expires_at":
			if ts, ok := asTime(v); ok && !ts.IsZero() {
				utc := ts.UTC()
				rec.MaxExpiresAt = &utc
			}
		case "reauth_required":
			rec.ReauthRequired = asBool(v)
		}
	}

	switch {
	case label != "":
		rec.Label = label
	case clientLabel != "":
		rec.Label = clientLabel
	default:
		rec.Label = defaultLabelForTokenClass(rec.TokenClass)
	}
	if rec.EndpointKind == nil && rec.TokenClass == "web_session" {
		web := "web"
		rec.EndpointKind = &web
	}
	return rec, nil
}

func defaultLabelForTokenClass(tc string) string {
	switch tc {
	case "interactive_app":
		return "Interactive app"
	case "companion_daemon":
		return "Companion daemon"
	case "subagent_worker":
		return "Subagent worker"
	case "api_key":
		return "API key"
	default:
		return "Web session"
	}
}

func normalizeProviderPreset(idp, issuer string) string {
	lowerIDP := strings.ToLower(strings.TrimSpace(idp))
	lowerIssuer := strings.ToLower(strings.TrimSpace(issuer))
	switch {
	case lowerIDP == "google" || strings.Contains(lowerIDP, "google") || strings.Contains(lowerIssuer, "accounts.google.com"):
		return "google"
	case lowerIDP == "entra" || strings.Contains(lowerIDP, "entra") || strings.Contains(lowerIDP, "azure") || strings.Contains(lowerIssuer, "login.microsoftonline.com"):
		return "entra"
	case lowerIDP == "okta" || strings.Contains(lowerIDP, "okta") || strings.Contains(lowerIssuer, "okta.com"):
		return "okta"
	case lowerIDP == "fake" || strings.Contains(lowerIDP, "fake"):
		return "fake"
	default:
		return "custom"
	}
}

func mergeNotificationPrefs(current, patch *NotificationPreferencesRecord) NotificationPreferencesRecord {
	var out NotificationPreferencesRecord
	if current != nil {
		out = *current
	}
	if patch == nil {
		return out
	}
	if patch.ReauthAlerts != nil {
		v := *patch.ReauthAlerts
		out.ReauthAlerts = &v
	}
	if patch.ApprovalAlerts != nil {
		v := *patch.ApprovalAlerts
		out.ApprovalAlerts = &v
	}
	if patch.SystemAlerts != nil {
		v := *patch.SystemAlerts
		out.SystemAlerts = &v
	}
	if patch.QuietHoursStart != nil {
		v := strings.TrimSpace(*patch.QuietHoursStart)
		if v == "" {
			out.QuietHoursStart = nil
		} else {
			out.QuietHoursStart = &v
		}
	}
	if patch.QuietHoursEnd != nil {
		v := strings.TrimSpace(*patch.QuietHoursEnd)
		if v == "" {
			out.QuietHoursEnd = nil
		} else {
			out.QuietHoursEnd = &v
		}
	}
	return out
}

func hasCol(cols map[string]struct{}, name string) bool {
	_, ok := cols[strings.ToLower(name)]
	return ok
}

func nullableStringParam(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func asString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return fmt.Sprint(x)
	}
}

func asOptionalString(v any) *string {
	if v == nil {
		return nil
	}
	s := asString(v)
	return &s
}

func asInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case uint64:
		return int64(x), true
	default:
		return 0, false
	}
}

func asBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case int64:
		return x != 0
	case int:
		return x != 0
	case string:
		return strings.EqualFold(x, "true") || x == "1"
	case []byte:
		s := string(x)
		return strings.EqualFold(s, "true") || s == "1"
	default:
		return false
	}
}

func asTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case nil:
		return time.Time{}, false
	case time.Time:
		return x, true
	case string:
		return parseTimeString(x)
	case []byte:
		return parseTimeString(string(x))
	default:
		return time.Time{}, false
	}
}

func parseTimeString(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if ts, err := time.Parse(layout, s); err == nil {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
}
