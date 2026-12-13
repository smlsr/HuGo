package loopback

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Sentinel errors returned by Store operations.
var (
	// ErrHandoffExpired indicates the handoff TTL elapsed before completion or exchange.
	ErrHandoffExpired = errors.New("store/loopback: handoff expired")

	// ErrHandoffConflict indicates the handoff is no longer in pending state.
	ErrHandoffConflict = errors.New("store/loopback: handoff already completed or consumed")

	// ErrInvalidCredentials indicates an exchange refusal (unknown, expired,
	// already consumed, or verification callback returned false).
	ErrInvalidCredentials = errors.New("store/loopback: invalid credentials")
)

// CompleteParams captures the fields written atomically when the signed-in
// browser completes a pending app auth handoff.
type CompleteParams struct {
	ID               string
	AccountID        string
	UserID           string
	ExchangeCodeHash string
	ManualCodeHash   string
	CompletedAt      time.Time
	CodeExpiresAt    time.Time
}

// Option configures Store.
type Option func(*Store)

// WithClock overrides the Store clock.
func WithClock(clk ports.Clock) Option {
	return func(s *Store) {
		if clk != nil {
			s.clock = clk
		}
	}
}

// WithLogger configures structured logging for the Store.
func WithLogger(l *slog.Logger) Option {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// Store persists `app_auth_handoffs` over PostgreSQL 17 or pure-Go SQLite.
type Store struct {
	db      *gorm.DB
	dialect corestore.Dialect
	clock   ports.Clock
	logger  *slog.Logger
	writeMu sync.Mutex
}

// NewStore wraps an existing GORM DB handle (shared with `core.Store`).
func NewStore(db *gorm.DB, dialect corestore.Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: gorm db is required", ports.ErrInvalidInput)
	}
	if dialect == "" {
		if db.Dialector != nil && strings.EqualFold(db.Dialector.Name(), string(corestore.DialectSQLite)) {
			dialect = corestore.DialectSQLite
		} else {
			dialect = corestore.DialectPostgres
		}
	}
	s := &Store{
		db:      db,
		dialect: dialect,
		clock:   ports.RealClock{},
		logger:  slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// DB returns the underlying GORM DB handle.
func (s *Store) DB() *gorm.DB {
	return s.db
}

// Dialect returns the active SQL dialect.
func (s *Store) Dialect() corestore.Dialect {
	return s.dialect
}

// ApplySQLiteSchema idempotently creates `app_auth_handoffs` and its indexes
// on a SQLite database (mirroring `db/migrations/0018_auth_web_loopback.sql`).
func ApplySQLiteSchema(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("%w: gorm db is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS app_auth_handoffs (
  id text PRIMARY KEY,
  client_kind text NOT NULL CHECK (client_kind IN ('desktop', 'mobile_ios', 'mobile_android', 'cli', 'extension')),
  callback_mode text NOT NULL CHECK (callback_mode IN ('loopback_post', 'deep_link', 'manual_code')),
  callback_url text,
  loopback_port integer CHECK (loopback_port IS NULL OR (loopback_port >= 1 AND loopback_port <= 65535)),
  code_challenge text NOT NULL,
  code_challenge_method text NOT NULL DEFAULT 'S256' CHECK (code_challenge_method = 'S256'),
  state_key text NOT NULL,
  state_hash text NOT NULL,
  token_class text NOT NULL DEFAULT 'interactive_app',
  device_name text,
  endpoint_kind text,
  app_version text,
  exchange_code_hash text UNIQUE,
  manual_code_hash text UNIQUE,
  account_id text,
  user_id text,
  status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'completed', 'consumed', 'expired')),
  expires_at datetime NOT NULL,
  completed_at datetime,
  consumed_at datetime,
  created_at datetime NOT NULL
)`,
		`CREATE INDEX IF NOT EXISTS idx_app_auth_handoffs_expires_at ON app_auth_handoffs (expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_app_auth_handoffs_status ON app_auth_handoffs (status)`,
		`CREATE INDEX IF NOT EXISTS idx_app_auth_handoffs_account_user ON app_auth_handoffs (account_id, user_id)`,
	}
	for _, stmt := range stmts {
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("store/loopback: migrate sqlite: %w", err)
		}
	}
	return nil
}

// MigrateSQLite creates the `app_auth_handoffs` schema on a SQLite store.
func (s *Store) MigrateSQLite(ctx context.Context) error {
	return ApplySQLiteSchema(ctx, s.db)
}

// Create inserts a new pending AppAuthHandoff row.
func (s *Store) Create(ctx context.Context, h AppAuthHandoff) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	h.ID = strings.TrimSpace(h.ID)
	if h.ID == "" {
		return fmt.Errorf("%w: handoff id is required", ports.ErrInvalidInput)
	}
	if h.Status == "" {
		h.Status = StatusPending
	}
	if h.CodeChallengeMethod == "" {
		h.CodeChallengeMethod = "S256"
	}
	if h.TokenClass == "" {
		h.TokenClass = "interactive_app"
	}
	if h.CreatedAt.IsZero() {
		h.CreatedAt = s.clock.Now().UTC()
	}
	h.CreatedAt = h.CreatedAt.UTC().Truncate(time.Microsecond)
	h.ExpiresAt = h.ExpiresAt.UTC().Truncate(time.Microsecond)

	if s.dialect == corestore.DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}

	if err := s.db.WithContext(ctx).Create(&h).Error; err != nil {
		s.logOutcome(ctx, slog.LevelError, "", "create_failed")
		return fmt.Errorf("store/loopback: create handoff: %w", err)
	}
	s.logOutcome(ctx, slog.LevelInfo, "", "create_ok")
	return nil
}

// Get retrieves a handoff row by ULID.
func (s *Store) Get(ctx context.Context, id string) (AppAuthHandoff, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AppAuthHandoff{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return AppAuthHandoff{}, ports.ErrNotFound
	}

	var row AppAuthHandoff
	err := s.db.WithContext(ctx).Where("id = ?", id).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AppAuthHandoff{}, ports.ErrNotFound
		}
		return AppAuthHandoff{}, fmt.Errorf("store/loopback: get handoff: %w", err)
	}
	return row, nil
}

// Complete atomically transitions a pending, unexpired handoff to `completed`,
// binding `(account_id, user_id)` and storing SHA-256 hashes of the single-use
// `exchange_code` and `manual_code`.
func (s *Store) Complete(ctx context.Context, params CompleteParams) (AppAuthHandoff, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AppAuthHandoff{}, err
	}
	params.ID = strings.TrimSpace(params.ID)
	params.AccountID = strings.TrimSpace(params.AccountID)
	params.UserID = strings.TrimSpace(params.UserID)
	if params.ID == "" || params.AccountID == "" || params.UserID == "" || params.ExchangeCodeHash == "" || params.ManualCodeHash == "" {
		return AppAuthHandoff{}, fmt.Errorf("%w: incomplete handoff completion params", ports.ErrInvalidInput)
	}
	now := params.CompletedAt
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}
	now = now.UTC().Truncate(time.Microsecond)
	codeExp := params.CodeExpiresAt.UTC().Truncate(time.Microsecond)

	if s.dialect == corestore.DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}

	var (
		updated AppAuthHandoff
		domErr  error
	)

	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Table("app_auth_handoffs").Where("id = ?", params.ID)
		if s.dialect == corestore.DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var existing AppAuthHandoff
		if err := q.First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				domErr = ports.ErrNotFound
				return nil
			}
			return err
		}

		if existing.Status != StatusPending {
			domErr = ErrHandoffConflict
			return nil
		}
		if !existing.ExpiresAt.After(now) {
			domErr = ErrHandoffExpired
			return nil
		}

		res := tx.Table("app_auth_handoffs").
			Where("id = ? AND status = ? AND expires_at > ?", params.ID, StatusPending, now).
			Updates(map[string]any{
				"status":             StatusCompleted,
				"account_id":         params.AccountID,
				"user_id":            params.UserID,
				"exchange_code_hash": params.ExchangeCodeHash,
				"manual_code_hash":   params.ManualCodeHash,
				"completed_at":       now,
				"expires_at":         codeExp,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			domErr = ErrHandoffConflict
			return nil
		}

		existing.Status = StatusCompleted
		acct := params.AccountID
		uid := params.UserID
		exHash := params.ExchangeCodeHash
		manHash := params.ManualCodeHash
		compAt := now
		existing.AccountID = &acct
		existing.UserID = &uid
		existing.ExchangeCodeHash = &exHash
		existing.ManualCodeHash = &manHash
		existing.CompletedAt = &compAt
		existing.ExpiresAt = codeExp
		updated = existing
		return nil
	})
	if txErr != nil {
		s.logOutcome(ctx, slog.LevelError, params.AccountID, "complete_failed")
		return AppAuthHandoff{}, fmt.Errorf("store/loopback: complete handoff: %w", txErr)
	}
	if domErr != nil {
		s.logOutcome(ctx, slog.LevelWarn, params.AccountID, "complete_rejected")
		return AppAuthHandoff{}, domErr
	}
	s.logOutcome(ctx, slog.LevelInfo, params.AccountID, "complete_ok")
	return updated, nil
}

// ConsumeAtomic locks the handoff row inside a transaction, runs caller-supplied
// constant-time verification (`verify`), and if valid atomically transitions
// the row from `completed` to `consumed` so it can never be replayed.
//
// Any missing, non-completed, expired, already-consumed, or unverified handoff
// returns ErrInvalidCredentials.
func (s *Store) ConsumeAtomic(
	ctx context.Context,
	id string,
	now time.Time,
	verify func(AppAuthHandoff) bool,
) (AppAuthHandoff, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AppAuthHandoff{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" || verify == nil {
		return AppAuthHandoff{}, ErrInvalidCredentials
	}
	if now.IsZero() {
		now = s.clock.Now().UTC()
	}
	now = now.UTC().Truncate(time.Microsecond)

	if s.dialect == corestore.DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}

	var (
		consumed AppAuthHandoff
		domErr   error
	)

	txErr := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Table("app_auth_handoffs").Where("id = ?", id)
		if s.dialect == corestore.DialectPostgres {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var existing AppAuthHandoff
		if err := q.First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				domErr = ErrInvalidCredentials
				return nil
			}
			return err
		}

		if existing.Status != StatusCompleted || existing.ConsumedAt != nil || !existing.ExpiresAt.After(now) {
			domErr = ErrInvalidCredentials
			return nil
		}

		if !verify(existing) {
			domErr = ErrInvalidCredentials
			return nil
		}

		res := tx.Table("app_auth_handoffs").
			Where("id = ? AND status = ? AND consumed_at IS NULL AND expires_at > ?", id, StatusCompleted, now).
			Updates(map[string]any{
				"status":      StatusConsumed,
				"consumed_at": now,
				"state_key":   "",
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			domErr = ErrInvalidCredentials
			return nil
		}

		existing.Status = StatusConsumed
		cAt := now
		existing.ConsumedAt = &cAt
		consumed = existing
		return nil
	})
	if txErr != nil {
		s.logOutcome(ctx, slog.LevelError, "", "consume_failed")
		return AppAuthHandoff{}, fmt.Errorf("store/loopback: consume handoff: %w", txErr)
	}
	if domErr != nil {
		s.logOutcome(ctx, slog.LevelWarn, "", "consume_rejected")
		return AppAuthHandoff{}, domErr
	}
	acct := ""
	if consumed.AccountID != nil {
		acct = *consumed.AccountID
	}
	s.logOutcome(ctx, slog.LevelInfo, acct, "consume_ok")
	return consumed, nil
}

// PruneExpired deletes expired handoff rows strictly older than before.
func (s *Store) PruneExpired(ctx context.Context, before time.Time) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if before.IsZero() {
		before = s.clock.Now().UTC()
	}
	before = before.UTC().Truncate(time.Microsecond)

	if s.dialect == corestore.DialectSQLite {
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
	}

	res := s.db.WithContext(ctx).Where("expires_at <= ?", before).Delete(&AppAuthHandoff{})
	if res.Error != nil {
		return 0, fmt.Errorf("store/loopback: prune expired: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (s *Store) logOutcome(ctx context.Context, level slog.Level, accountID, outcome string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, level, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}
