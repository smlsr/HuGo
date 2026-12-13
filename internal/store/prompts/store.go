package prompts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

type txContextKey struct{}

// Store manages prompt_overrides and prompt_override_revisions on Postgres or SQLite.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	clock   ports.Clock
	logger  *slog.Logger
}

// NewFromGORM creates a prompt registry Store bound to an existing *gorm.DB.
func NewFromGORM(db *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, errors.New("store/prompts: gorm db must not be nil")
	}
	if dialect == "" {
		dialect = DialectPostgres
	}
	cfg := storeConfig{
		clock:  ports.RealClock{},
		logger: slog.New(slog.DiscardHandler),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return &Store{
		db:      db,
		dialect: dialect,
		clock:   cfg.clock,
		logger:  cfg.logger,
	}, nil
}

// AutoMigrate ensures prompt_overrides and prompt_override_revisions exist in
// lightweight SQLite unit tests (production databases apply goose migrations).
func (s *Store) AutoMigrate(ctx context.Context) error {
	if s.dialect == DialectSQLite {
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS prompt_overrides (
				id TEXT NOT NULL PRIMARY KEY,
				account_id TEXT,
				scope_kind TEXT NOT NULL CHECK (scope_kind IN ('platform','account','bot','channel','board','routine','task')),
				scope_id TEXT NOT NULL DEFAULT '',
				slot_id TEXT NOT NULL,
				mode TEXT NOT NULL CHECK (mode IN ('replace','append','prepend','disable')),
				template TEXT NOT NULL,
				vars_default TEXT NOT NULL DEFAULT '{}',
				status TEXT NOT NULL CHECK (status IN ('draft','active','archived')),
				version INTEGER NOT NULL,
				checksum TEXT NOT NULL,
				note TEXT,
				created_by TEXT NOT NULL,
				created_at DATETIME NOT NULL,
				updated_at DATETIME NOT NULL,
				CHECK ((scope_kind = 'platform') = (account_id IS NULL))
			)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS uq_prompt_overrides_active ON prompt_overrides (COALESCE(account_id, ''), scope_kind, scope_id, slot_id) WHERE status = 'active'`,
			`CREATE TABLE IF NOT EXISTS prompt_override_revisions (
				id TEXT NOT NULL PRIMARY KEY,
				account_id TEXT,
				override_id TEXT NOT NULL,
				version INTEGER NOT NULL,
				mode TEXT NOT NULL,
				status TEXT NOT NULL,
				template TEXT NOT NULL,
				checksum TEXT NOT NULL,
				actor TEXT NOT NULL,
				created_at DATETIME NOT NULL,
				UNIQUE (override_id, version)
			)`,
		}
		for _, stmt := range stmts {
			if err := s.db.WithContext(ctx).Exec(stmt).Error; err != nil {
				return fmt.Errorf("store/prompts: sqlite automigrate: %w", err)
			}
		}
		return nil
	}
	return s.db.WithContext(ctx).AutoMigrate(&PromptOverride{}, &PromptOverrideRevision{})
}

// DB exposes the underlying *gorm.DB.
func (s *Store) DB() *gorm.DB { return s.db }

// InTx executes fn inside a SQL transaction, propagating the tx on ctx.
func (s *Store) InTx(ctx context.Context, fn func(context.Context) error) error {
	if existing, ok := ctx.Value(txContextKey{}).(*gorm.DB); ok && existing != nil {
		return fn(ctx)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txContextKey{}, tx))
	})
}

func (s *Store) conn(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(txContextKey{}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

func (s *Store) hasRevisionsTable(ctx context.Context) bool {
	if s.dialect == DialectSQLite {
		var count int64
		if err := s.conn(ctx).Raw("SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = 'prompt_override_revisions'").Scan(&count).Error; err != nil {
			return false
		}
		return count > 0
	}
	return s.conn(ctx).Migrator().HasTable(&PromptOverrideRevision{})
}

func computeChecksum(template string) string {
	sum := sha256.Sum256([]byte(template))
	return hex.EncodeToString(sum[:])
}

// CreateDraftInput carries validated inputs for creating a draft tenant override.
type CreateDraftInput struct {
	ScopeKind   string
	ScopeID     string
	SlotID      string
	Mode        string
	Template    string
	VarsDefault map[string]any
	Note        string
	Actor       string
}

// CreateDraft persists a new tenant-scoped draft override at version 1 and
// writes its immutable revision 1 row.
func (s *Store) CreateDraft(ctx context.Context, in CreateDraftInput) (PromptOverride, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return PromptOverride{}, err
	}
	if strings.EqualFold(strings.TrimSpace(in.ScopeKind), "platform") {
		return PromptOverride{}, fmt.Errorf("%w: platform overrides must use PutPlatformOverride", ports.ErrInvalidInput)
	}
	varsJSON, err := normalizeVarsJSON(in.VarsDefault)
	if err != nil {
		return PromptOverride{}, err
	}

	now := s.clock.Now().UTC()
	acct := accountID
	var notePtr *string
	if trimmed := strings.TrimSpace(in.Note); trimmed != "" {
		notePtr = &trimmed
	}
	ov := PromptOverride{
		ID:          NewULID(s.clock),
		AccountID:   &acct,
		ScopeKind:   strings.TrimSpace(in.ScopeKind),
		ScopeID:     strings.TrimSpace(in.ScopeID),
		SlotID:      strings.TrimSpace(in.SlotID),
		Mode:        strings.TrimSpace(in.Mode),
		Template:    in.Template,
		VarsDefault: varsJSON,
		Status:      StatusDraft,
		Version:     1,
		Checksum:    computeChecksum(in.Template),
		Note:        notePtr,
		CreatedBy:   strings.TrimSpace(in.Actor),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	err = s.InTx(ctx, func(txCtx context.Context) error {
		tx := s.conn(txCtx)
		if err := tx.Create(&ov).Error; err != nil {
			if isUniqueViolation(err) {
				return ports.ErrConflict
			}
			return err
		}
		if s.hasRevisionsTable(txCtx) {
			rev := PromptOverrideRevision{
				ID:         NewULID(s.clock),
				AccountID:  &acct,
				OverrideID: ov.ID,
				Version:    ov.Version,
				Mode:       ov.Mode,
				Status:     ov.Status,
				Template:   ov.Template,
				Checksum:   ov.Checksum,
				Actor:      ov.CreatedBy,
				CreatedAt:  now,
			}
			if err := tx.Create(&rev).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return PromptOverride{}, err
	}
	return ov, nil
}

// Get returns a single tenant-scoped override. Missing or cross-tenant rows
// return ports.ErrNotFound.
func (s *Store) Get(ctx context.Context, id string) (PromptOverride, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return PromptOverride{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return PromptOverride{}, ports.ErrNotFound
	}
	var ov PromptOverride
	err = s.conn(ctx).Where("id = ? AND account_id = ?", id, accountID).First(&ov).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PromptOverride{}, ports.ErrNotFound
	}
	if err != nil {
		return PromptOverride{}, err
	}
	return ov, nil
}

// List returns paginated tenant-scoped overrides matching f.
func (s *Store) List(ctx context.Context, f ListFilter) (Page[PromptOverride], error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Page[PromptOverride]{}, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	q := s.conn(ctx).Where("account_id = ?", accountID)
	if v := strings.TrimSpace(f.ScopeKind); v != "" {
		q = q.Where("scope_kind = ?", v)
	}
	if v := strings.TrimSpace(f.ScopeID); v != "" {
		q = q.Where("scope_id = ?", v)
	}
	if v := strings.TrimSpace(f.SlotID); v != "" {
		q = q.Where("slot_id = ?", v)
	}
	if v := strings.TrimSpace(f.Status); v != "" {
		q = q.Where("status = ?", v)
	}
	if cur := strings.TrimSpace(f.Cursor); cur != "" {
		q = q.Where("id > ?", cur)
	}

	var rows []PromptOverride
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return Page[PromptOverride]{}, err
	}

	page := Page[PromptOverride]{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		page.NextCursor = page.Items[limit-1].ID
	}
	return page, nil
}

// UpdateDraftInput describes fields editable on a draft override.
type UpdateDraftInput struct {
	Mode            string
	Template        string
	VarsDefault     map[string]any
	HasVarsDefault  bool
	Note            *string
	ExpectedVersion *int64
	Actor           string
}

// UpdateDraft modifies a tenant-scoped draft override with optimistic
// concurrency and records a new immutable revision.
func (s *Store) UpdateDraft(ctx context.Context, id string, in UpdateDraftInput) (PromptOverride, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return PromptOverride{}, err
	}
	var updated PromptOverride
	err = s.InTx(ctx, func(txCtx context.Context) error {
		tx := s.conn(txCtx)
		var cur PromptOverride
		if err := tx.Where("id = ? AND account_id = ?", strings.TrimSpace(id), accountID).First(&cur).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if cur.Status != StatusDraft {
			return ErrNotDraft
		}
		if in.ExpectedVersion != nil && cur.Version != *in.ExpectedVersion {
			return ErrVersionMismatch
		}

		nextMode := cur.Mode
		if strings.TrimSpace(in.Mode) != "" {
			nextMode = strings.TrimSpace(in.Mode)
		}
		nextVars := cur.VarsDefault
		if in.HasVarsDefault {
			encoded, encErr := normalizeVarsJSON(in.VarsDefault)
			if encErr != nil {
				return encErr
			}
			nextVars = encoded
		}
		nextNote := cur.Note
		if in.Note != nil {
			trimmed := strings.TrimSpace(*in.Note)
			if trimmed == "" {
				nextNote = nil
			} else {
				nextNote = &trimmed
			}
		}

		now := s.clock.Now().UTC()
		nextVersion := cur.Version + 1
		checksum := computeChecksum(in.Template)

		res := tx.Model(&PromptOverride{}).
			Where("id = ? AND account_id = ? AND version = ?", cur.ID, accountID, cur.Version).
			Updates(map[string]any{
				"mode":         nextMode,
				"template":     in.Template,
				"vars_default": nextVars,
				"note":         nextNote,
				"version":      nextVersion,
				"checksum":     checksum,
				"updated_at":   now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionMismatch
		}

		cur.Mode = nextMode
		cur.Template = in.Template
		cur.VarsDefault = nextVars
		cur.Note = nextNote
		cur.Version = nextVersion
		cur.Checksum = checksum
		cur.UpdatedAt = now
		updated = cur

		if s.hasRevisionsTable(txCtx) {
			acct := accountID
			rev := PromptOverrideRevision{
				ID:         NewULID(s.clock),
				AccountID:  &acct,
				OverrideID: cur.ID,
				Version:    nextVersion,
				Mode:       cur.Mode,
				Status:     cur.Status,
				Template:   cur.Template,
				Checksum:   cur.Checksum,
				Actor:      strings.TrimSpace(in.Actor),
				CreatedAt:  now,
			}
			if err := tx.Create(&rev).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return PromptOverride{}, err
	}
	return updated, nil
}

// Activate archives any currently active override for the same
func (s *Store) archiveActiveSiblings(
	txCtx context.Context,
	tx *gorm.DB,
	accountID string,
	cur PromptOverride,
	now time.Time,
	actor string,
) error {
	var prevActive []PromptOverride
	if err := tx.Where(
		"account_id = ? AND scope_kind = ? AND scope_id = ? AND slot_id = ? AND status = ? AND id <> ?",
		accountID, cur.ScopeKind, cur.ScopeID, cur.SlotID, StatusActive, cur.ID,
	).Find(&prevActive).Error; err != nil {
		return err
	}
	for _, prev := range prevActive {
		nextPrevVer := prev.Version + 1
		if err := tx.Model(&PromptOverride{}).
			Where("id = ? AND account_id = ?", prev.ID, accountID).
			Updates(map[string]any{
				"status":     StatusArchived,
				"version":    nextPrevVer,
				"updated_at": now,
			}).Error; err != nil {
			return err
		}
		if s.hasRevisionsTable(txCtx) {
			acct := accountID
			if err := tx.Create(&PromptOverrideRevision{
				ID:         NewULID(s.clock),
				AccountID:  &acct,
				OverrideID: prev.ID,
				Version:    nextPrevVer,
				Mode:       prev.Mode,
				Status:     StatusArchived,
				Template:   prev.Template,
				Checksum:   prev.Checksum,
				Actor:      strings.TrimSpace(actor),
				CreatedAt:  now,
			}).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// Activate transitions a draft (or archived) tenant override to active,
// atomically archiving any prior active sibling on the same
// (account_id, scope_kind, scope_id, slot_id), activates override id, bumps
// its version, and writes an immutable revision row.
func (s *Store) Activate(ctx context.Context, id string, expectedVersion *int64, actor string) (PromptOverride, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return PromptOverride{}, err
	}
	var activated PromptOverride
	err = s.InTx(ctx, func(txCtx context.Context) error {
		tx := s.conn(txCtx)
		var cur PromptOverride
		if err := tx.Where("id = ? AND account_id = ?", strings.TrimSpace(id), accountID).First(&cur).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if expectedVersion != nil && cur.Version != *expectedVersion {
			return ErrVersionMismatch
		}

		now := s.clock.Now().UTC()

		// Archive any sibling active override targeting the same (account, scope, slot).
		if err := s.archiveActiveSiblings(txCtx, tx, accountID, cur, now, actor); err != nil {
			return err
		}

		nextVer := cur.Version + 1
		res := tx.Model(&PromptOverride{}).
			Where("id = ? AND account_id = ? AND version = ?", cur.ID, accountID, cur.Version).
			Updates(map[string]any{
				"status":     StatusActive,
				"version":    nextVer,
				"updated_at": now,
			})
		if res.Error != nil {
			if isUniqueViolation(res.Error) {
				return ports.ErrConflict
			}
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionMismatch
		}

		cur.Status = StatusActive
		cur.Version = nextVer
		cur.UpdatedAt = now
		activated = cur

		if s.hasRevisionsTable(txCtx) {
			acct := accountID
			if err := tx.Create(&PromptOverrideRevision{
				ID:         NewULID(s.clock),
				AccountID:  &acct,
				OverrideID: cur.ID,
				Version:    nextVer,
				Mode:       cur.Mode,
				Status:     StatusActive,
				Template:   cur.Template,
				Checksum:   cur.Checksum,
				Actor:      strings.TrimSpace(actor),
				CreatedAt:  now,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return PromptOverride{}, err
	}
	return activated, nil
}

// Archive transitions a tenant override to archived, bumps its version, and
// records an immutable revision.
func (s *Store) Archive(ctx context.Context, id string, expectedVersion *int64, actor string) (PromptOverride, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return PromptOverride{}, err
	}
	var archived PromptOverride
	err = s.InTx(ctx, func(txCtx context.Context) error {
		tx := s.conn(txCtx)
		var cur PromptOverride
		if err := tx.Where("id = ? AND account_id = ?", strings.TrimSpace(id), accountID).First(&cur).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if expectedVersion != nil && cur.Version != *expectedVersion {
			return ErrVersionMismatch
		}

		now := s.clock.Now().UTC()
		nextVer := cur.Version + 1
		res := tx.Model(&PromptOverride{}).
			Where("id = ? AND account_id = ? AND version = ?", cur.ID, accountID, cur.Version).
			Updates(map[string]any{
				"status":     StatusArchived,
				"version":    nextVer,
				"updated_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionMismatch
		}

		cur.Status = StatusArchived
		cur.Version = nextVer
		cur.UpdatedAt = now
		archived = cur

		if s.hasRevisionsTable(txCtx) {
			acct := accountID
			if err := tx.Create(&PromptOverrideRevision{
				ID:         NewULID(s.clock),
				AccountID:  &acct,
				OverrideID: cur.ID,
				Version:    nextVer,
				Mode:       cur.Mode,
				Status:     StatusArchived,
				Template:   cur.Template,
				Checksum:   cur.Checksum,
				Actor:      strings.TrimSpace(actor),
				CreatedAt:  now,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return PromptOverride{}, err
	}
	return archived, nil
}

// ListRevisions returns immutable revisions for overrideID newest-first.
func (s *Store) ListRevisions(ctx context.Context, overrideID string, cursor string, limit int) (Page[PromptOverrideRevision], error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Page[PromptOverrideRevision]{}, err
	}
	// Verify tenant ownership of the override first (cross-tenant -> 404).
	if _, err := s.Get(ctx, overrideID); err != nil {
		return Page[PromptOverrideRevision]{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	q := s.conn(ctx).Where("override_id = ? AND account_id = ?", strings.TrimSpace(overrideID), accountID)
	if cur := strings.TrimSpace(cursor); cur != "" {
		var curVer int64
		if _, scanErr := fmt.Sscanf(cur, "%d", &curVer); scanErr == nil && curVer > 0 {
			q = q.Where("version < ?", curVer)
		}
	}

	var rows []PromptOverrideRevision
	if err := q.Order("version DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return Page[PromptOverrideRevision]{}, err
	}
	page := Page[PromptOverrideRevision]{Items: rows}
	if len(rows) > limit {
		page.Items = rows[:limit]
		page.NextCursor = fmt.Sprintf("%d", page.Items[limit-1].Version)
	}
	return page, nil
}

// Revert activates a copy of targetVersion as a new monotonically bumped
// version, keeping every previous revision intact in prompt_override_revisions.
func (s *Store) Revert(ctx context.Context, overrideID string, targetVersion int64, note string, actor string) (PromptOverride, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return PromptOverride{}, err
	}
	if targetVersion <= 0 {
		return PromptOverride{}, fmt.Errorf("%w: version must be >= 1", ports.ErrInvalidInput)
	}

	var reverted PromptOverride
	err = s.InTx(ctx, func(txCtx context.Context) error {
		tx := s.conn(txCtx)
		var cur PromptOverride
		if err := tx.Where("id = ? AND account_id = ?", strings.TrimSpace(overrideID), accountID).First(&cur).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}

		var targetRev PromptOverrideRevision
		if err := tx.Where("override_id = ? AND account_id = ? AND version = ?", cur.ID, accountID, targetVersion).First(&targetRev).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}

		now := s.clock.Now().UTC()

		// Archive any other active override on the same (account, scope, slot),
		// bumping sibling version and recording immutable revision rows (#16).
		if err := s.archiveActiveSiblings(txCtx, tx, accountID, cur, now, actor); err != nil {
			return err
		}

		nextVer := cur.Version + 1
		nextNote := cur.Note
		if trimmed := strings.TrimSpace(note); trimmed != "" {
			nextNote = &trimmed
		}
		res := tx.Model(&PromptOverride{}).
			Where("id = ? AND account_id = ? AND version = ?", cur.ID, accountID, cur.Version).
			Updates(map[string]any{
				"mode":       targetRev.Mode,
				"template":   targetRev.Template,
				"checksum":   targetRev.Checksum,
				"status":     StatusActive,
				"note":       nextNote,
				"version":    nextVer,
				"updated_at": now,
			})
		if res.Error != nil {
			if isUniqueViolation(res.Error) {
				return ports.ErrConflict
			}
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrVersionMismatch
		}

		cur.Mode = targetRev.Mode
		cur.Template = targetRev.Template
		cur.Checksum = targetRev.Checksum
		cur.Status = StatusActive
		cur.Note = nextNote
		cur.Version = nextVer
		cur.UpdatedAt = now
		reverted = cur

		acct := accountID
		newRev := PromptOverrideRevision{
			ID:         NewULID(s.clock),
			AccountID:  &acct,
			OverrideID: cur.ID,
			Version:    nextVer,
			Mode:       cur.Mode,
			Status:     StatusActive,
			Template:   cur.Template,
			Checksum:   cur.Checksum,
			Actor:      strings.TrimSpace(actor),
			CreatedAt:  now,
		}
		return tx.Create(&newRev).Error
	})
	if err != nil {
		return PromptOverride{}, err
	}
	return reverted, nil
}

// ListPlatform returns platform-scope overrides (account_id IS NULL).
func (s *Store) ListPlatform(ctx context.Context, slotID, status string) ([]PromptOverride, error) {
	q := s.conn(ctx).Where("scope_kind = ? AND account_id IS NULL", "platform")
	if v := strings.TrimSpace(slotID); v != "" {
		q = q.Where("slot_id = ?", v)
	}
	if v := strings.TrimSpace(status); v != "" {
		q = q.Where("status = ?", v)
	}
	var rows []PromptOverride
	if err := q.Order("slot_id ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// PutPlatformInput carries validated fields for creating/updating an active platform override.
type PutPlatformInput struct {
	SlotID          string
	Mode            string
	Template        string
	VarsDefault     map[string]any
	Note            string
	ExpectedVersion *int64
	Actor           string
}

// PutPlatform creates or updates the active platform-scope override for SlotID
// and writes an immutable revision row.
func (s *Store) PutPlatform(ctx context.Context, in PutPlatformInput) (PromptOverride, error) {
	varsJSON, err := normalizeVarsJSON(in.VarsDefault)
	if err != nil {
		return PromptOverride{}, err
	}
	mode := strings.TrimSpace(in.Mode)
	if mode == "" {
		mode = "replace"
	}
	slotID := strings.TrimSpace(in.SlotID)
	now := s.clock.Now().UTC()
	checksum := computeChecksum(in.Template)
	var notePtr *string
	if trimmed := strings.TrimSpace(in.Note); trimmed != "" {
		notePtr = &trimmed
	}

	var result PromptOverride
	err = s.InTx(ctx, func(txCtx context.Context) error {
		tx := s.conn(txCtx)
		var existing PromptOverride
		findErr := tx.Where("scope_kind = ? AND account_id IS NULL AND slot_id = ? AND status = ?", "platform", slotID, StatusActive).First(&existing).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if in.ExpectedVersion != nil && *in.ExpectedVersion != 0 {
				return ErrVersionMismatch
			}
			ov := PromptOverride{
				ID:          NewULID(s.clock),
				AccountID:   nil,
				ScopeKind:   "platform",
				ScopeID:     "",
				SlotID:      slotID,
				Mode:        mode,
				Template:    in.Template,
				VarsDefault: varsJSON,
				Status:      StatusActive,
				Version:     1,
				Checksum:    checksum,
				Note:        notePtr,
				CreatedBy:   strings.TrimSpace(in.Actor),
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			if err := tx.Create(&ov).Error; err != nil {
				if isUniqueViolation(err) {
					return ports.ErrConflict
				}
				return err
			}
			result = ov
		} else if findErr != nil {
			return findErr
		} else {
			if in.ExpectedVersion != nil && existing.Version != *in.ExpectedVersion {
				return ErrVersionMismatch
			}
			nextVer := existing.Version + 1
			res := tx.Model(&PromptOverride{}).
				Where("id = ? AND version = ?", existing.ID, existing.Version).
				Updates(map[string]any{
					"mode":         mode,
					"template":     in.Template,
					"vars_default": varsJSON,
					"note":         notePtr,
					"version":      nextVer,
					"checksum":     checksum,
					"updated_at":   now,
				})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrVersionMismatch
			}
			existing.Mode = mode
			existing.Template = in.Template
			existing.VarsDefault = varsJSON
			existing.Note = notePtr
			existing.Version = nextVer
			existing.Checksum = checksum
			existing.UpdatedAt = now
			result = existing
		}

		if s.hasRevisionsTable(txCtx) {
			return tx.Create(&PromptOverrideRevision{
				ID:         NewULID(s.clock),
				AccountID:  nil,
				OverrideID: result.ID,
				Version:    result.Version,
				Mode:       result.Mode,
				Status:     StatusActive,
				Template:   result.Template,
				Checksum:   result.Checksum,
				Actor:      strings.TrimSpace(in.Actor),
				CreatedAt:  now,
			}).Error
		}
		return nil
	})
	if err != nil {
		return PromptOverride{}, err
	}
	return result, nil
}

// ListActiveForResolution returns all active overrides (platform + tenant)
// relevant to slotID (or all slots when slotID == "") for the given account
// and scope identifiers.
func (s *Store) ListActiveForResolution(ctx context.Context, accountID string, scope collab.PromptScope, slotID string) ([]PromptOverride, error) {
	q := s.conn(ctx).Where("status = ?", StatusActive)
	if trimmed := strings.TrimSpace(slotID); trimmed != "" {
		q = q.Where("slot_id = ?", trimmed)
	}
	if strings.TrimSpace(accountID) != "" {
		q = q.Where("(scope_kind = 'platform' AND account_id IS NULL) OR account_id = ?", strings.TrimSpace(accountID))
	} else {
		q = q.Where("scope_kind = 'platform' AND account_id IS NULL")
	}

	var rows []PromptOverride
	if err := q.Order("slot_id ASC, version ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}

	// Filter in Go by scope_id matching the requested PromptScope.
	out := make([]PromptOverride, 0, len(rows))
	for _, r := range rows {
		if matchesScope(r, scope) {
			out = append(out, r)
		}
	}
	return out, nil
}

// GetByIDs fetches tenant-scoped overrides by ID list (used for preview draft overlays).
// Any ID missing or belonging to another tenant causes ports.ErrNotFound.
func (s *Store) GetByIDs(ctx context.Context, ids []string) ([]PromptOverride, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return nil, nil
	}
	clean := make([]string, 0, len(ids))
	seen := make(map[string]struct{}, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		clean = append(clean, id)
	}
	if len(clean) == 0 {
		return nil, nil
	}
	var rows []PromptOverride
	if err := s.conn(ctx).Where("account_id = ? AND id IN ?", accountID, clean).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) != len(clean) {
		return nil, ports.ErrNotFound
	}
	return rows, nil
}

// UpsertSynced upserts a synced prompt_overrides row into hugod's local SQLite
// mirror, ignoring stale replays and resolving active sibling conflicts
// deterministically by max (UpdatedAt, ID) without mutating updated_at (#9).
func (s *Store) UpsertSynced(ctx context.Context, ov PromptOverride) error {
	if strings.TrimSpace(ov.VarsDefault) == "" {
		ov.VarsDefault = "{}"
	}
	return s.InTx(ctx, func(txCtx context.Context) error {
		tx := s.conn(txCtx)
		var existing PromptOverride
		findErr := tx.Where("id = ?", ov.ID).First(&existing).Error
		if findErr == nil {
			if existing.Version > ov.Version {
				return nil
			}
		} else if !errors.Is(findErr, gorm.ErrRecordNotFound) {
			return findErr
		}

		if ov.Status == StatusActive {
			q := tx.Where(
				"scope_kind = ? AND scope_id = ? AND slot_id = ? AND status = ? AND id <> ?",
				ov.ScopeKind, ov.ScopeID, ov.SlotID, StatusActive, ov.ID,
			)
			if ov.AccountID == nil {
				q = q.Where("account_id IS NULL")
			} else {
				q = q.Where("account_id = ?", *ov.AccountID)
			}
			var siblings []PromptOverride
			if err := q.Find(&siblings).Error; err != nil {
				return err
			}
			if len(siblings) > 0 {
				winner := ov
				for _, sib := range siblings {
					if sib.UpdatedAt.After(winner.UpdatedAt) || (sib.UpdatedAt.Equal(winner.UpdatedAt) && sib.ID > winner.ID) {
						winner = sib
					}
				}
				for _, sib := range siblings {
					if sib.ID == winner.ID {
						continue
					}
					if err := tx.Model(&PromptOverride{}).
						Where("id = ?", sib.ID).
						UpdateColumn("status", StatusArchived).Error; err != nil {
						return err
					}
				}
				if winner.ID != ov.ID {
					ov.Status = StatusArchived
				}
			}
		}

		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			UpdateAll: true,
		}).Create(&ov).Error
	})
}

// CountActiveByScopeKind returns active override counts grouped by scope_kind
// for OTel hugo.prompt.overrides.active reporting.
func (s *Store) CountActiveByScopeKind(ctx context.Context) (map[string]int64, error) {
	type row struct {
		ScopeKind string `gorm:"column:scope_kind"`
		Cnt       int64  `gorm:"column:cnt"`
	}
	var rows []row
	if err := s.conn(ctx).
		Model(&PromptOverride{}).
		Select("scope_kind, COUNT(*) AS cnt").
		Where("status = ?", StatusActive).
		Group("scope_kind").
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.ScopeKind] = r.Cnt
	}
	return out, nil
}

func matchesScope(ov PromptOverride, scope collab.PromptScope) bool {
	switch ov.ScopeKind {
	case "platform", "account":
		return true
	case "bot":
		return scope.BotID != "" && ov.ScopeID == scope.BotID
	case "channel":
		return scope.ChannelID != "" && ov.ScopeID == scope.ChannelID
	case "board":
		return scope.BoardID != "" && ov.ScopeID == scope.BoardID
	case "routine":
		return scope.RoutineID != "" && ov.ScopeID == scope.RoutineID
	case "task":
		if scope.TaskSlug == "" {
			return false
		}
		if ov.ScopeID == scope.TaskSlug {
			return true
		}
		return scope.BotID != "" && ov.ScopeID == scope.BotID+"/"+scope.TaskSlug
	default:
		return false
	}
}
