// Package addressing implements dual-dialect (PostgreSQL + SQLite) storage for
// CAP-BOT-ROOMS-01 bot handles, owners, peer cards, named tasks, and address
// resolution across accounts sharing a public community board.
package addressing

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the target SQL backend.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

var (
	// ErrHandleTaken indicates another active bot in the same account already owns the handle.
	ErrHandleTaken = fmt.Errorf("%w: handle already taken in account", ports.ErrConflict)

	// ErrTaskSlugTaken indicates another open task on the same bot already uses the task_slug.
	ErrTaskSlugTaken = fmt.Errorf("%w: task_slug already in use by an open task on this bot", ports.ErrConflict)

	// ErrVersionConflict indicates an optimistic concurrency expected_version mismatch.
	ErrVersionConflict = fmt.Errorf("%w: version mismatch", ports.ErrConflict)

	// ErrOwnerNotMember indicates owner_user_id is not a member of the bot's account.
	ErrOwnerNotMember = fmt.Errorf("%w: owner_user_id is not a member of the account", ports.ErrInvalidInput)
)

// AccountRow holds minimal account metadata needed for addressing.
type AccountRow struct {
	ID   string
	Slug string
	Name string
	Kind string
}

// BotIdentityRow holds addressing and peer-policy projection fields from `bots`.
type BotIdentityRow struct {
	ID                string
	AccountID         string
	Name              string
	Handle            string
	PeerCard          string
	Timezone          string
	OwnerUserID       string
	PeerInboundMode   string
	PeerMaxPerHour    int
	PeerPolicyVersion int64
	Version           int64
}

// EffectiveHandle returns the explicit handle when set, otherwise the normalized bot name.
func (b BotIdentityRow) EffectiveHandle() string {
	if h := strings.TrimSpace(strings.ToLower(b.Handle)); h != "" {
		return h
	}
	return normalizeFallbackHandle(b.Name)
}

func normalizeFallbackHandle(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	var out strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
			out.WriteRune(r)
		case r >= '0' && r <= '9':
			if out.Len() > 0 {
				out.WriteRune(r)
			}
		case r == '-' || r == '_' || r == ' ':
			if out.Len() > 0 && out.String()[out.Len()-1] != '-' {
				out.WriteByte('-')
			}
		}
		if out.Len() >= 32 {
			break
		}
	}
	return strings.Trim(out.String(), "-")
}

// BotTaskRow represents one named task owned by a bot across runs, routines, or assignments.
type BotTaskRow struct {
	BotID        string
	Kind         string // "run" | "routine" | "assignment"
	TaskSlug     string
	TaskName     string
	Status       string
	LatestRunID  string
	RoutineID    string
	AssignmentID string
	UpdatedAt    time.Time
}

// BoardTargetRow represents a resolved `#board` or `#board/topic` target.
type BoardTargetRow struct {
	BoardID    string
	BoardSlug  string
	AccountID  string
	Visibility string
	TopicID    string
	TopicTitle string
}

// Store provides dual-dialect queries and transactional mutations for CAP-BOT-ROOMS-01.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	clock   ports.Clock
	logger  *slog.Logger
}

// Option customizes Store construction.
type Option func(*Store)

// WithClock overrides the clock used for timestamps.
func WithClock(c ports.Clock) Option {
	return func(s *Store) {
		if c != nil {
			s.clock = c
		}
	}
}

// WithLogger overrides the structured logger.
func WithLogger(l *slog.Logger) Option {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// New constructs a Store backed by db and dialect.
func New(db *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: db must not be nil", ports.ErrInvalidInput)
	}
	if dialect != DialectPostgres && dialect != DialectSQLite {
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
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
	if dialect == DialectSQLite {
		if err := ensureSQLiteAddressingSchema(db); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func ensureSQLiteAddressingSchema(db *gorm.DB) error {
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS assignments (
  id TEXT NOT NULL PRIMARY KEY,
  account_id TEXT NOT NULL,
  root_id TEXT NOT NULL,
  parent_id TEXT,
  depth INTEGER NOT NULL DEFAULT 0,
  origin TEXT NOT NULL DEFAULT 'user',
  requester TEXT NOT NULL DEFAULT '{}',
  assignee TEXT NOT NULL DEFAULT '{}',
  brief TEXT NOT NULL DEFAULT '',
  mode TEXT NOT NULL DEFAULT 'work',
  status TEXT NOT NULL DEFAULT 'open',
  result TEXT,
  deadline DATETIME,
  task_slug TEXT,
  task_title TEXT
);`).Error; err != nil {
		return err
	}
	for _, col := range []struct {
		name string
		ddl  string
	}{
		{"task_slug", `ALTER TABLE assignments ADD COLUMN task_slug TEXT`},
		{"task_title", `ALTER TABLE assignments ADD COLUMN task_title TEXT`},
	} {
		var rows []struct {
			Name string `gorm:"column:name"`
		}
		if err := db.Raw(`PRAGMA table_info("assignments")`).Scan(&rows).Error; err != nil {
			return err
		}
		found := false
		for _, r := range rows {
			if strings.EqualFold(r.Name, col.name) {
				found = true
				break
			}
		}
		if !found {
			if err := db.Exec(col.ddl).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// DB returns the underlying *gorm.DB.
func (s *Store) DB() *gorm.DB { return s.db }

// Dialect returns the configured SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

func (s *Store) withTenantTx(ctx context.Context, accountID string, fn func(tx *gorm.DB) error) error {
	if strings.TrimSpace(accountID) == "" {
		return ports.ErrMissingAccount
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.dialect == DialectPostgres {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", accountID).Error; err != nil {
				return fmt.Errorf("addressing: set_config app.account_id: %w", err)
			}
		}
		return fn(tx)
	})
}

// GetAccountByID looks up an account by ULID.
func (s *Store) GetAccountByID(ctx context.Context, accountID string) (AccountRow, error) {
	var row struct {
		ID   string         `gorm:"column:id"`
		Slug string         `gorm:"column:slug"`
		Name string         `gorm:"column:name"`
		Kind sql.NullString `gorm:"column:kind"`
	}
	err := s.db.WithContext(ctx).
		Table("accounts").
		Select("id, slug, name, kind").
		Where("id = ?", strings.TrimSpace(accountID)).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AccountRow{}, ports.ErrNotFound
		}
		// Fallback when SQLite test DB omits accounts.kind or accounts table (hugod local mode).
		if strings.Contains(strings.ToLower(err.Error()), "no such column") {
			var fallback struct {
				ID   string `gorm:"column:id"`
				Slug string `gorm:"column:slug"`
				Name string `gorm:"column:name"`
			}
			if fbErr := s.db.WithContext(ctx).Table("accounts").Select("id, slug, name").Where("id = ?", strings.TrimSpace(accountID)).Take(&fallback).Error; fbErr == nil {
				return AccountRow{ID: strings.TrimSpace(fallback.ID), Slug: strings.TrimSpace(fallback.Slug), Name: fallback.Name, Kind: "personal"}, nil
			}
		}
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return AccountRow{ID: strings.TrimSpace(accountID), Slug: "local", Name: "Local", Kind: "personal"}, nil
		}
		return AccountRow{}, err
	}
	kind := strings.TrimSpace(row.Kind.String)
	if kind == "" {
		kind = "personal"
	}
	return AccountRow{
		ID:   strings.TrimSpace(row.ID),
		Slug: strings.TrimSpace(row.Slug),
		Name: row.Name,
		Kind: kind,
	}, nil
}

// GetAccountBySlug looks up an account by its unique slug (case-insensitive).
func (s *Store) GetAccountBySlug(ctx context.Context, slug string) (AccountRow, error) {
	var row struct {
		ID   string         `gorm:"column:id"`
		Slug string         `gorm:"column:slug"`
		Name string         `gorm:"column:name"`
		Kind sql.NullString `gorm:"column:kind"`
	}
	norm := strings.ToLower(strings.TrimSpace(slug))
	err := s.db.WithContext(ctx).
		Table("accounts").
		Select("id, slug, name, kind").
		Where("lower(slug) = ?", norm).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AccountRow{}, ports.ErrNotFound
		}
		if strings.Contains(strings.ToLower(err.Error()), "no such column") {
			var fallback struct {
				ID   string `gorm:"column:id"`
				Slug string `gorm:"column:slug"`
				Name string `gorm:"column:name"`
			}
			if fbErr := s.db.WithContext(ctx).Table("accounts").Select("id, slug, name").Where("lower(slug) = ?", norm).Take(&fallback).Error; fbErr == nil {
				return AccountRow{ID: strings.TrimSpace(fallback.ID), Slug: strings.TrimSpace(fallback.Slug), Name: fallback.Name, Kind: "personal"}, nil
			}
		}
		return AccountRow{}, err
	}
	kind := strings.TrimSpace(row.Kind.String)
	if kind == "" {
		kind = "personal"
	}
	return AccountRow{
		ID:   strings.TrimSpace(row.ID),
		Slug: strings.TrimSpace(row.Slug),
		Name: row.Name,
		Kind: kind,
	}, nil
}

type botScanRow struct {
	ID                string         `gorm:"column:id"`
	AccountID         string         `gorm:"column:account_id"`
	Name              string         `gorm:"column:name"`
	Handle            sql.NullString `gorm:"column:handle"`
	PeerCard          sql.NullString `gorm:"column:peer_card"`
	Timezone          sql.NullString `gorm:"column:timezone"`
	OwnerUserID       sql.NullString `gorm:"column:owner_user_id"`
	PeerInboundMode   sql.NullString `gorm:"column:peer_inbound_mode"`
	PeerMaxPerHour    sql.NullInt64  `gorm:"column:peer_max_inbound_per_hour"`
	PeerPolicyVersion sql.NullInt64  `gorm:"column:peer_policy_version"`
	Version           int64          `gorm:"column:version"`
}

func (r botScanRow) toRow() BotIdentityRow {
	mode := strings.TrimSpace(r.PeerInboundMode.String)
	if mode == "" {
		mode = "approve_requests"
	}
	maxPerHour := 30
	if r.PeerMaxPerHour.Valid {
		maxPerHour = int(r.PeerMaxPerHour.Int64)
	}
	policyVersion := int64(1)
	if r.PeerPolicyVersion.Valid && r.PeerPolicyVersion.Int64 > 0 {
		policyVersion = r.PeerPolicyVersion.Int64
	}
	return BotIdentityRow{
		ID:                strings.TrimSpace(r.ID),
		AccountID:         strings.TrimSpace(r.AccountID),
		Name:              r.Name,
		Handle:            strings.TrimSpace(r.Handle.String),
		PeerCard:          r.PeerCard.String,
		Timezone:          strings.TrimSpace(r.Timezone.String),
		OwnerUserID:       strings.TrimSpace(r.OwnerUserID.String),
		PeerInboundMode:   mode,
		PeerMaxPerHour:    maxPerHour,
		PeerPolicyVersion: policyVersion,
		Version:           r.Version,
	}
}

const botSelectCols = "id, account_id, name, handle, peer_card, timezone, owner_user_id, peer_inbound_mode, peer_max_inbound_per_hour, peer_policy_version, version"

// GetBot fetches a non-deleted bot in accountID by ID.
func (s *Store) GetBot(ctx context.Context, accountID, botID string) (BotIdentityRow, error) {
	var out BotIdentityRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var row botScanRow
		if err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		out = row.toRow()
		return nil
	})
	return out, err
}

// ResolveBotByHandle resolves an active bot within accountID by handle (case-insensitive)
// falling back to normalized bot name when handle is unset.
func (s *Store) ResolveBotByHandle(ctx context.Context, accountID, handle string) (BotIdentityRow, error) {
	norm := strings.ToLower(strings.TrimSpace(handle))
	var out BotIdentityRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var row botScanRow
		err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND deleted_at IS NULL AND lower(handle) = ?", strings.TrimSpace(accountID), norm).
			Take(&row).Error
		if err == nil {
			out = row.toRow()
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		// Fallback to bots without explicit handle whose normalized name matches.
		var rows []botScanRow
		if err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND deleted_at IS NULL AND (handle IS NULL OR handle = '')", strings.TrimSpace(accountID)).
			Order("id ASC").
			Find(&rows).Error; err != nil {
			return err
		}
		for _, candidate := range rows {
			b := candidate.toRow()
			if b.EffectiveHandle() == norm {
				out = b
				return nil
			}
		}
		return ports.ErrNotFound
	})
	return out, err
}

// PutBotIdentity updates handle, peer_card, and timezone with optimistic concurrency
// and case-insensitive per-account handle uniqueness.
func (s *Store) PutBotIdentity(
	ctx context.Context,
	accountID, botID, handle string,
	peerCard *string,
	timezone *string,
	expectedVersion *int64,
) (BotIdentityRow, error) {
	var updated BotIdentityRow
	normHandle := strings.ToLower(strings.TrimSpace(handle))

	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var current botScanRow
		if err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Take(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if expectedVersion != nil && current.Version != *expectedVersion {
			return ErrVersionConflict
		}

		// Check case-insensitive handle uniqueness within the account.
		var conflictCount int64
		if err := tx.Table("bots").
			Where("account_id = ? AND id <> ? AND deleted_at IS NULL AND lower(handle) = ?",
				strings.TrimSpace(accountID), strings.TrimSpace(botID), normHandle).
			Count(&conflictCount).Error; err != nil {
			return err
		}
		if conflictCount > 0 {
			return ErrHandleTaken
		}

		updates := map[string]any{
			"handle":  normHandle,
			"version": current.Version + 1,
		}
		if peerCard != nil {
			updates["peer_card"] = *peerCard
		}
		if timezone != nil {
			tz := strings.TrimSpace(*timezone)
			if tz == "" {
				updates["timezone"] = nil
			} else {
				updates["timezone"] = tz
			}
		}

		res := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL AND version = ?",
				strings.TrimSpace(accountID), strings.TrimSpace(botID), current.Version).
			Updates(updates)
		if res.Error != nil {
			if isUniqueConstraintErr(res.Error) {
				return ErrHandleTaken
			}
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionConflict
		}

		var fresh botScanRow
		if err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Take(&fresh).Error; err != nil {
			return err
		}
		updated = fresh.toRow()
		return nil
	})
	return updated, err
}

// SetBotOwner assigns or clears (empty string) bots.owner_user_id. When non-empty,
// verifies that ownerUserID holds a membership in accountID.
func (s *Store) SetBotOwner(ctx context.Context, accountID, botID, ownerUserID string) (BotIdentityRow, error) {
	var updated BotIdentityRow
	ownerUserID = strings.TrimSpace(ownerUserID)

	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var current botScanRow
		if err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Take(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}

		var ownerVal any
		if ownerUserID != "" {
			var memberCount int64
			if err := tx.Table("memberships").
				Where("account_id = ? AND user_id = ?", strings.TrimSpace(accountID), ownerUserID).
				Count(&memberCount).Error; err != nil {
				// On local hugod SQLite without memberships table, allow setting owner directly.
				if !strings.Contains(strings.ToLower(err.Error()), "no such table") {
					return err
				}
			} else if memberCount == 0 {
				return ErrOwnerNotMember
			}
			ownerVal = ownerUserID
		} else {
			ownerVal = nil
		}

		if err := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Updates(map[string]any{
				"owner_user_id": ownerVal,
				"version":       current.Version + 1,
			}).Error; err != nil {
			return err
		}

		var fresh botScanRow
		if err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Take(&fresh).Error; err != nil {
			return err
		}
		updated = fresh.toRow()
		return nil
	})
	return updated, err
}

// SetRunTaskName sets task_name and task_slug on a run, locking the owning bot row
// and rejecting duplicate task_slug among active runs on the same bot.
func (s *Store) SetRunTaskName(ctx context.Context, accountID, runID, taskName, taskSlug string) (BotTaskRow, error) {
	var out BotTaskRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var runRow struct {
			ID        string    `gorm:"column:id"`
			BotID     string    `gorm:"column:bot_id"`
			Status    string    `gorm:"column:status"`
			StartedAt time.Time `gorm:"column:started_at"`
		}
		if err := tx.Table("runs").
			Select("id, bot_id, status, started_at").
			Where("account_id = ? AND id = ?", strings.TrimSpace(accountID), strings.TrimSpace(runID)).
			Take(&runRow).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}

		// Lock owning bot row to serialize concurrent task slug claims for the same bot.
		botQ := tx.Table("bots").
			Select("id").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(runRow.BotID))
		if s.dialect == DialectPostgres {
			botQ = botQ.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var lockedBot struct {
			ID string `gorm:"column:id"`
		}
		if err := botQ.Take(&lockedBot).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}

		// Ensure task_slug is unique among open/active runs on the same bot.
		var dupCount int64
		if err := tx.Table("runs").
			Where("account_id = ? AND bot_id = ? AND id <> ? AND lower(task_slug) = ? AND status NOT IN ('done', 'failed', 'cancelled', 'interrupted')",
				strings.TrimSpace(accountID), strings.TrimSpace(runRow.BotID), strings.TrimSpace(runID), strings.ToLower(taskSlug)).
			Count(&dupCount).Error; err != nil {
			return err
		}
		if dupCount > 0 {
			return ErrTaskSlugTaken
		}

		if err := tx.Table("runs").
			Where("account_id = ? AND id = ?", strings.TrimSpace(accountID), strings.TrimSpace(runID)).
			Updates(map[string]any{
				"task_name": taskName,
				"task_slug": taskSlug,
			}).Error; err != nil {
			return err
		}

		out = BotTaskRow{
			BotID:       strings.TrimSpace(runRow.BotID),
			Kind:        "run",
			TaskSlug:    taskSlug,
			TaskName:    taskName,
			Status:      runRow.Status,
			LatestRunID: strings.TrimSpace(runRow.ID),
			UpdatedAt:   runRow.StartedAt.UTC(),
		}
		return nil
	})
	return out, err
}

// ListBotTasks returns named tasks for botID across runs, routines, and assignments.
func (s *Store) ListBotTasks(ctx context.Context, accountID, botID string) ([]BotTaskRow, error) {
	var tasks []BotTaskRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		// Verify bot exists in account.
		var botCount int64
		if err := tx.Table("bots").
			Where("account_id = ? AND id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Count(&botCount).Error; err != nil {
			return err
		}
		if botCount == 0 {
			return ports.ErrNotFound
		}

		bySlug := make(map[string]BotTaskRow)

		// 1. Named runs (latest run per task_slug).
		var runRows []struct {
			ID        string         `gorm:"column:id"`
			Status    string         `gorm:"column:status"`
			TaskName  sql.NullString `gorm:"column:task_name"`
			TaskSlug  sql.NullString `gorm:"column:task_slug"`
			StartedAt time.Time      `gorm:"column:started_at"`
		}
		if err := tx.Table("runs").
			Select("id, status, task_name, task_slug, started_at").
			Where("account_id = ? AND bot_id = ? AND task_slug IS NOT NULL AND task_slug <> ''",
				strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Order("started_at DESC, id DESC").
			Find(&runRows).Error; err != nil {
			return err
		}
		for _, r := range runRows {
			slug := strings.ToLower(strings.TrimSpace(r.TaskSlug.String))
			if slug == "" {
				continue
			}
			if _, exists := bySlug[slug]; exists {
				continue
			}
			bySlug[slug] = BotTaskRow{
				BotID:       strings.TrimSpace(botID),
				Kind:        "run",
				TaskSlug:    slug,
				TaskName:    strings.TrimSpace(r.TaskName.String),
				Status:      r.Status,
				LatestRunID: strings.TrimSpace(r.ID),
				UpdatedAt:   r.StartedAt.UTC(),
			}
		}

		// 2. Named routines (when routines table exists).
		var routineRows []struct {
			ID      string `gorm:"column:id"`
			Name    string `gorm:"column:name"`
			Enabled bool   `gorm:"column:enabled"`
		}
		if err := tx.Table("routines").
			Select("id, name, enabled").
			Where("account_id = ? AND bot_id = ?", strings.TrimSpace(accountID), strings.TrimSpace(botID)).
			Order("name ASC, id ASC").
			Find(&routineRows).Error; err != nil {
			if !strings.Contains(strings.ToLower(err.Error()), "no such table") {
				return err
			}
		} else {
			for _, rt := range routineRows {
				slug := normalizeFallbackHandle(rt.Name)
				if slug == "" {
					continue
				}
				if _, exists := bySlug[slug]; exists {
					continue
				}
				status := "disabled"
				if rt.Enabled {
					status = "enabled"
				}
				bySlug[slug] = BotTaskRow{
					BotID:     strings.TrimSpace(botID),
					Kind:      "routine",
					TaskSlug:  slug,
					TaskName:  rt.Name,
					Status:    status,
					RoutineID: strings.TrimSpace(rt.ID),
				}
			}
		}

		// 3. Named assignments (extract assignee bot id from jsonb `assignee` column; order by monotonic ULID id DESC).
		var assignRows []struct {
			ID        string         `gorm:"column:id"`
			Status    string         `gorm:"column:status"`
			TaskSlug  sql.NullString `gorm:"column:task_slug"`
			TaskTitle sql.NullString `gorm:"column:task_title"`
		}
		cleanAcct := strings.TrimSpace(accountID)
		cleanBot := strings.TrimSpace(botID)
		assignQ := tx.Table("assignments").
			Select("id, status, task_slug, task_title")
		if s.dialect == DialectPostgres {
			assignQ = assignQ.Where(
				"account_id = ? AND (assignee->>'bot_id' = ? OR assignee->>'id' = ?) AND task_slug IS NOT NULL AND task_slug <> ''",
				cleanAcct, cleanBot, cleanBot,
			)
		} else {
			assignQ = assignQ.Where(
				"account_id = ? AND (json_extract(assignee, '$.bot_id') = ? OR json_extract(assignee, '$.id') = ?) AND task_slug IS NOT NULL AND task_slug <> ''",
				cleanAcct, cleanBot, cleanBot,
			)
		}
		if err := assignQ.Order("id DESC").Find(&assignRows).Error; err != nil {
			return err
		}
		for _, a := range assignRows {
			slug := strings.ToLower(strings.TrimSpace(a.TaskSlug.String))
			if slug == "" {
				continue
			}
			if _, exists := bySlug[slug]; exists {
				continue
			}
			bySlug[slug] = BotTaskRow{
				BotID:        cleanBot,
				Kind:         "assignment",
				TaskSlug:     slug,
				TaskName:     strings.TrimSpace(a.TaskTitle.String),
				Status:       a.Status,
				AssignmentID: strings.TrimSpace(a.ID),
			}
		}

		tasks = make([]BotTaskRow, 0, len(bySlug))
		for _, t := range bySlug {
			tasks = append(tasks, t)
		}
		sort.Slice(tasks, func(i, j int) bool {
			return tasks[i].TaskSlug < tasks[j].TaskSlug
		})
		return nil
	})
	return tasks, err
}

// ResolveTask finds a specific named task (by task_slug) for botID in accountID.
func (s *Store) ResolveTask(ctx context.Context, accountID, botID, taskSlug string) (BotTaskRow, error) {
	tasks, err := s.ListBotTasks(ctx, accountID, botID)
	if err != nil {
		return BotTaskRow{}, err
	}
	norm := strings.ToLower(strings.TrimSpace(taskSlug))
	for _, t := range tasks {
		if t.TaskSlug == norm {
			return t, nil
		}
	}
	return BotTaskRow{}, ports.ErrNotFound
}

// ListAccountBots returns all non-deleted bots belonging to accountID sorted by effective handle.
func (s *Store) ListAccountBots(ctx context.Context, accountID string) ([]BotIdentityRow, error) {
	var bots []BotIdentityRow
	err := s.withTenantTx(ctx, accountID, func(tx *gorm.DB) error {
		var rows []botScanRow
		if err := tx.Table("bots").
			Select(botSelectCols).
			Where("account_id = ? AND deleted_at IS NULL", strings.TrimSpace(accountID)).
			Order("id ASC").
			Find(&rows).Error; err != nil {
			return err
		}
		bots = make([]BotIdentityRow, 0, len(rows))
		for _, r := range rows {
			bots = append(bots, r.toRow())
		}
		sort.Slice(bots, func(i, j int) bool {
			hi, hj := bots[i].EffectiveHandle(), bots[j].EffectiveHandle()
			if hi != hj {
				return hi < hj
			}
			return bots[i].ID < bots[j].ID
		})
		return nil
	})
	return bots, err
}

// SharePublicCommunityBoard reports whether callerAccountID and targetBotID (in targetAccountID)
// are both active members of at least one non-archived `public` `community` board.
// Note: intentionally runs across accounts (without single-tenant RLS filtering on channels/channel_members)
// strictly checking visibility = 'public' and tier = 'community' to avoid leaking private tenants.
func (s *Store) SharePublicCommunityBoard(ctx context.Context, callerAccountID, targetAccountID, targetBotID string) (bool, error) {
	callerAccountID = strings.TrimSpace(callerAccountID)
	targetAccountID = strings.TrimSpace(targetAccountID)
	targetBotID = strings.TrimSpace(targetBotID)
	if callerAccountID == "" || targetAccountID == "" || targetBotID == "" {
		return false, nil
	}
	if callerAccountID == targetAccountID {
		return true, nil
	}

	var count int64
	err := s.db.WithContext(ctx).Raw(`
SELECT COUNT(1)
FROM channels c
JOIN channel_members cm_target
  ON cm_target.channel_id = c.id
 AND cm_target.member_kind = 'bot'
 AND cm_target.member_id = ?
 AND cm_target.left_at IS NULL
 AND cm_target.mode <> 'left'
 AND COALESCE(cm_target.member_account_id, cm_target.account_id) = ?
JOIN channel_members cm_caller
  ON cm_caller.channel_id = c.id
 AND cm_caller.left_at IS NULL
 AND cm_caller.mode <> 'left'
 AND COALESCE(cm_caller.member_account_id, cm_caller.account_id) = ?
WHERE c.kind = 'board'
  AND c.tier = 'community'
  AND c.visibility = 'public'
  AND c.archived_at IS NULL
`, targetBotID, targetAccountID, callerAccountID).Scan(&count).Error
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such column") ||
			strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return false, nil
		}
		return false, err
	}
	return count > 0, nil
}

// ResolveBoardTopic resolves `#board` or `#board/topic` visible to callerAccountID.
func (s *Store) ResolveBoardTopic(ctx context.Context, callerAccountID, boardSlug, topicRef string) (BoardTargetRow, error) {
	callerAccountID = strings.TrimSpace(callerAccountID)
	boardSlug = strings.ToLower(strings.TrimSpace(boardSlug))
	topicRef = strings.TrimSpace(topicRef)

	var boardRow struct {
		ID         string `gorm:"column:id"`
		AccountID  string `gorm:"column:account_id"`
		Slug       string `gorm:"column:slug"`
		Visibility string `gorm:"column:visibility"`
	}
	err := s.db.WithContext(ctx).
		Table("channels").
		Select("id, account_id, slug, visibility").
		Where("kind = 'board' AND lower(slug) = ? AND archived_at IS NULL AND (account_id = ? OR (tier = 'community' AND visibility = 'public'))",
			boardSlug, callerAccountID).
		Order(clause.OrderBy{Expression: gorm.Expr("CASE WHEN account_id = ? THEN 0 ELSE 1 END, id ASC", callerAccountID)}).
		Take(&boardRow).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BoardTargetRow{}, ports.ErrNotFound
		}
		return BoardTargetRow{}, err
	}

	out := BoardTargetRow{
		BoardID:    strings.TrimSpace(boardRow.ID),
		BoardSlug:  strings.TrimSpace(boardRow.Slug),
		AccountID:  strings.TrimSpace(boardRow.AccountID),
		Visibility: strings.TrimSpace(boardRow.Visibility),
	}
	if topicRef == "" {
		return out, nil
	}

	var topicRow struct {
		ID    string `gorm:"column:id"`
		Title string `gorm:"column:title"`
	}
	if err := s.db.WithContext(ctx).
		Table("board_topics").
		Select("id, title").
		Where("board_id = ? AND hidden = false AND (id = ? OR lower(title) = ?)", out.BoardID, topicRef, strings.ToLower(topicRef)).
		Take(&topicRow).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BoardTargetRow{}, ports.ErrNotFound
		}
		return BoardTargetRow{}, err
	}
	out.TopicID = strings.TrimSpace(topicRow.ID)
	out.TopicTitle = topicRow.Title
	return out, nil
}

func isUniqueConstraintErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "23505")
}
