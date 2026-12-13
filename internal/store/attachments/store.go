package attachments

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// RepoNameStore is the registry key used on app.App.Repos.
const RepoNameStore = "attachments.store"

type txContextKey struct {
	store *Store
}

// Option customizes Store construction.
type Option func(*Store)

// WithClock overrides the clock used for timestamps.
func WithClock(clk ports.Clock) Option {
	return func(s *Store) {
		if clk != nil {
			s.clock = clk
		}
	}
}

// WithLogger attaches a structured logger.
func WithLogger(l *slog.Logger) Option {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// Store provides tenant-scoped persistence for `task_attachments` and settled
// `routine_runs` output columns over Postgres or SQLite.
type Store struct {
	gormDB  *gorm.DB
	dialect Dialect
	clock   ports.Clock
	logger  *slog.Logger
	spSeq   atomic.Uint64
}

var _ ports.Tx = (*Store)(nil)

// New constructs a Store sharing an existing *gorm.DB.
func New(db *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: gorm db is required", ports.ErrInvalidInput)
	}
	if dialect == "" {
		dialect = DialectPostgres
	}
	s := &Store{
		gormDB:  db,
		dialect: dialect,
		clock:   ports.RealClock{},
		logger:  slog.Default(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// NewFromSQL constructs a Store wrapping an existing *sql.DB (such as hugod's SQLite pool).
func NewFromSQL(sqlDB *sql.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: sql db is required", ports.ErrInvalidInput)
	}
	var dial gorm.Dialector
	switch dialect {
	case DialectSQLite:
		dial = sqliteDialector{Conn: sqlDB}
	case DialectPostgres, "":
		dialect = DialectPostgres
		dial = postgres.New(postgres.Config{Conn: sqlDB})
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}
	gdb, err := gorm.Open(dial, &gorm.Config{
		Logger:                 logger.Discard,
		SkipDefaultTransaction: true,
		TranslateError:         true,
	})
	if err != nil {
		return nil, fmt.Errorf("store/attachments: open gorm: %w", err)
	}
	return New(gdb, dialect, opts...)
}

// Dialect returns the configured database dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB.
func (s *Store) DB() *gorm.DB { return s.gormDB }

func (s *Store) now() time.Time {
	if s.clock != nil {
		return s.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.gormDB.WithContext(ctx)
}

// InTx executes fn inside an atomic database transaction (using savepoints on nested calls).
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if fn == nil {
		return fmt.Errorf("%w: nil transaction callback", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && existing != nil {
		sp := fmt.Sprintf("sp_att_%d", s.spSeq.Add(1))
		if err := existing.SavePoint(sp).Error; err != nil {
			return fmt.Errorf("store/attachments: savepoint: %w", err)
		}
		if err := fn(ctx); err != nil {
			_ = existing.RollbackTo(sp).Error
			return err
		}
		return nil
	}
	return s.gormDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, txContextKey{store: s}, tx)
		return fn(txCtx)
	})
}

// Create persists one task attachment scoped to the caller's tenant account.
func (s *Store) Create(ctx context.Context, att TaskAttachment) (TaskAttachment, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return TaskAttachment{}, err
	}
	att.AccountID = acct
	if strings.TrimSpace(att.ID) == "" {
		att.ID = NewULID()
	}
	if att.CreatedAt.IsZero() {
		att.CreatedAt = s.now()
	} else {
		att.CreatedAt = att.CreatedAt.UTC()
	}
	if err := ValidateAttachment(&att); err != nil {
		return TaskAttachment{}, err
	}
	row := toAttachmentRow(att)
	if err := s.dbFor(ctx).Create(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			return TaskAttachment{}, fmt.Errorf("%w: attachment id already exists", ports.ErrConflict)
		}
		return TaskAttachment{}, fmt.Errorf("store/attachments: create: %w", err)
	}
	return row.toDomain(), nil
}

// Get returns one non-deleted attachment scoped to the caller's tenant account.
// Objects belonging to another tenant return ports.ErrNotFound.
func (s *Store) Get(ctx context.Context, id string) (TaskAttachment, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return TaskAttachment{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return TaskAttachment{}, ports.ErrNotFound
	}
	var row taskAttachmentRow
	err = s.dbFor(ctx).
		Where("id = ? AND account_id = ? AND deleted_at IS NULL", id, acct).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return TaskAttachment{}, ports.ErrNotFound
		}
		return TaskAttachment{}, fmt.Errorf("store/attachments: get: %w", err)
	}
	return row.toDomain(), nil
}

// SoftDelete marks an attachment deleted_at = now within the caller's tenant account.
// Missing, already-deleted, or cross-tenant rows return ports.ErrNotFound.
func (s *Store) SoftDelete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ports.ErrNotFound
	}
	now := utcTimestamp(s.now())
	res := s.dbFor(ctx).Model(&taskAttachmentRow{}).
		Where("id = ? AND account_id = ? AND deleted_at IS NULL", id, acct).
		Update("deleted_at", now)
	if res.Error != nil {
		return fmt.Errorf("store/attachments: soft delete: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

type listCursor struct {
	CreatedAt int64  `json:"t"`
	ID        string `json:"i"`
}

func encodeCursor(t time.Time, id string) string {
	b, _ := json.Marshal(listCursor{CreatedAt: t.UTC().UnixNano(), ID: id})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(raw string) (time.Time, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	var c listCursor
	if err := json.Unmarshal(b, &c); err != nil || c.ID == "" {
		return time.Time{}, "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return time.Unix(0, c.CreatedAt).UTC(), c.ID, nil
}

// List returns tenant-scoped attachments ordered newest first (created_at DESC, id DESC).
func (s *Store) List(ctx context.Context, f ListFilter) (ListPage, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ListPage{}, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}

	q := s.dbFor(ctx).Model(&taskAttachmentRow{}).Where("account_id = ?", acct)
	if !f.IncludeDeleted {
		q = q.Where("deleted_at IS NULL")
	}
	if v := strings.TrimSpace(f.BotID); v != "" {
		q = q.Where("bot_id = ?", v)
	}
	if v := strings.TrimSpace(f.RunID); v != "" {
		q = q.Where("run_id = ?", v)
	}
	if v := strings.TrimSpace(f.ConversationID); v != "" {
		q = q.Where("conversation_id = ?", v)
	}
	if v := strings.TrimSpace(f.RoutineID); v != "" {
		q = q.Where("routine_id = ?", v)
	}
	if v := strings.TrimSpace(f.RoutineFireID); v != "" {
		q = q.Where("routine_fire_id = ?", v)
	}
	if v := strings.TrimSpace(f.AssignmentID); v != "" {
		q = q.Where("assignment_id = ?", v)
	}
	if v := strings.TrimSpace(f.BoardPostID); v != "" {
		q = q.Where("board_post_id = ?", v)
	}
	if v := strings.TrimSpace(f.DMMessageID); v != "" {
		q = q.Where("dm_message_id = ?", v)
	}
	if v := strings.TrimSpace(f.TransferID); v != "" {
		q = q.Where("transfer_id = ?", v)
	}
	if v := strings.TrimSpace(f.Direction); v != "" {
		if _, ok := validDirections[v]; !ok {
			return ListPage{}, fmt.Errorf("%w: invalid direction %q", ports.ErrInvalidInput, v)
		}
		q = q.Where("direction = ?", v)
	}
	if v := strings.TrimSpace(f.Role); v != "" {
		if _, ok := validRoles[v]; !ok {
			return ListPage{}, fmt.Errorf("%w: invalid role %q", ports.ErrInvalidInput, v)
		}
		q = q.Where("role = ?", v)
	}
	if v := strings.TrimSpace(f.Source); v != "" {
		if _, ok := validSources[v]; !ok {
			return ListPage{}, fmt.Errorf("%w: invalid source %q", ports.ErrInvalidInput, v)
		}
		q = q.Where("source = ?", v)
	}
	if f.Standing != nil {
		q = q.Where("standing = ?", *f.Standing)
	}
	if f.Since != nil {
		q = q.Where("created_at >= ?", formatTime(f.Since.UTC()))
	}
	if strings.TrimSpace(f.Cursor) != "" {
		curTime, curID, err := decodeCursor(f.Cursor)
		if err != nil {
			return ListPage{}, err
		}
		ts := formatTime(curTime)
		q = q.Where("(created_at < ? OR (created_at = ? AND id < ?))", ts, ts, curID)
	}

	var rows []taskAttachmentRow
	if err := q.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ListPage{}, fmt.Errorf("store/attachments: list: %w", err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1].toDomain()
		nextCursor = encodeCursor(last.CreatedAt, last.ID)
	}
	items := make([]TaskAttachment, 0, len(rows))
	for _, r := range rows {
		items = append(items, r.toDomain())
	}
	return ListPage{Items: items, NextCursor: nextCursor}, nil
}

// ReplaceRoutineStanding atomically soft-deletes previous standing input
// attachments for routineID and inserts the replacement set (max 20).
func (s *Store) ReplaceRoutineStanding(ctx context.Context, routineID, botID string, items []TaskAttachment) ([]TaskAttachment, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	routineID = strings.TrimSpace(routineID)
	if routineID == "" {
		return nil, fmt.Errorf("%w: routine_id is required", ports.ErrInvalidInput)
	}
	if len(items) > MaxStandingRoutineAttachments {
		return nil, fmt.Errorf("%w: routine standing attachments exceed max %d", ports.ErrInvalidInput, MaxStandingRoutineAttachments)
	}

	var inserted []TaskAttachment
	err = s.InTx(ctx, func(txCtx context.Context) error {
		now := s.now()
		if err := s.dbFor(txCtx).Model(&taskAttachmentRow{}).
			Where("account_id = ? AND routine_id = ? AND standing = ? AND deleted_at IS NULL", acct, routineID, true).
			Update("deleted_at", utcTimestamp(now)).Error; err != nil {
			return fmt.Errorf("store/attachments: clear standing: %w", err)
		}

		inserted = make([]TaskAttachment, 0, len(items))
		rid := routineID
		var bid *string
		if strings.TrimSpace(botID) != "" {
			v := strings.TrimSpace(botID)
			bid = &v
		}
		for _, item := range items {
			item.AccountID = acct
			if strings.TrimSpace(item.ID) == "" {
				item.ID = NewULID()
			}
			item.RoutineID = &rid
			if item.BotID == nil && bid != nil {
				item.BotID = bid
			}
			item.Direction = "input"
			if item.Role == "" {
				item.Role = "input"
			}
			item.Source = "routine_context"
			item.Standing = true
			if item.CreatedAt.IsZero() {
				item.CreatedAt = now
			} else {
				item.CreatedAt = item.CreatedAt.UTC()
			}
			if err := ValidateAttachment(&item); err != nil {
				return err
			}
			row := toAttachmentRow(item)
			if err := s.dbFor(txCtx).Create(&row).Error; err != nil {
				return fmt.Errorf("store/attachments: insert standing: %w", err)
			}
			inserted = append(inserted, row.toDomain())
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return inserted, nil
}

// ListRoutineStanding returns all active standing input attachments for routineID.
func (s *Store) ListRoutineStanding(ctx context.Context, routineID string) ([]TaskAttachment, error) {
	standing := true
	page, err := s.List(ctx, ListFilter{
		RoutineID: routineID,
		Direction: "input",
		Standing:  &standing,
		Limit:     MaxStandingRoutineAttachments,
	})
	if err != nil {
		return nil, err
	}
	return page.Items, nil
}

type routineRunRow struct {
	RoutineID       string        `gorm:"column:routine_id"`
	FireID          string        `gorm:"column:fire_id"`
	AccountID       string        `gorm:"column:account_id"`
	RunID           *string       `gorm:"column:run_id"`
	ReplySentinel   string        `gorm:"column:reply_sentinel"`
	OutputMessageID *string       `gorm:"column:output_message_id"`
	OutputSummary   *string       `gorm:"column:output_summary"`
	DeliveredTo     string        `gorm:"column:delivered_to"`
	CompletedAt     *utcTimestamp `gorm:"column:completed_at"`
}

// GetRoutineRunOutput loads the settled output of one scheduled routine fire
// (sentinel, summary, output message, delivery targets, and output artifacts).
// Returns ports.ErrNotFound for missing or cross-tenant routines/fires.
func (s *Store) GetRoutineRunOutput(ctx context.Context, routineID, fireID string) (RoutineRunOutput, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return RoutineRunOutput{}, err
	}
	routineID = strings.TrimSpace(routineID)
	fireID = strings.TrimSpace(fireID)
	if routineID == "" || fireID == "" {
		return RoutineRunOutput{}, ports.ErrNotFound
	}

	var row routineRunRow
	err = s.dbFor(ctx).Table("routine_runs").
		Select("routine_id, fire_id, account_id, run_id, reply_sentinel, output_message_id, output_summary, delivered_to, completed_at").
		Where("account_id = ? AND routine_id = ? AND fire_id = ?", acct, routineID, fireID).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RoutineRunOutput{}, ports.ErrNotFound
		}
		return RoutineRunOutput{}, fmt.Errorf("store/attachments: get routine run output: %w", err)
	}

	sentinel := strings.TrimSpace(row.ReplySentinel)
	if !IsValidSentinel(sentinel) {
		sentinel = "none"
	}
	var targets []DeliveryTarget
	if raw := strings.TrimSpace(row.DeliveredTo); raw != "" {
		_ = json.Unmarshal([]byte(raw), &targets)
	}
	if targets == nil {
		targets = []DeliveryTarget{}
	}

	// Collect output artifacts linked directly to this routine fire, plus any linked to its run_id.
	var attRows []taskAttachmentRow
	attQuery := s.dbFor(ctx).Model(&taskAttachmentRow{}).
		Where("account_id = ? AND deleted_at IS NULL AND direction = ?", acct, "output")
	if row.RunID != nil && strings.TrimSpace(*row.RunID) != "" {
		attQuery = attQuery.Where("((routine_id = ? AND routine_fire_id = ?) OR run_id = ?)", routineID, fireID, strings.TrimSpace(*row.RunID))
	} else {
		attQuery = attQuery.Where("routine_id = ? AND routine_fire_id = ?", routineID, fireID)
	}
	if err := attQuery.Order("created_at DESC, id DESC").Find(&attRows).Error; err != nil {
		return RoutineRunOutput{}, fmt.Errorf("store/attachments: list routine output attachments: %w", err)
	}
	atts := make([]TaskAttachment, 0, len(attRows))
	for _, r := range attRows {
		atts = append(atts, r.toDomain())
	}

	var completedAt *time.Time
	if row.CompletedAt != nil {
		t := time.Time(*row.CompletedAt).UTC()
		if !t.IsZero() {
			completedAt = &t
		}
	}
	return RoutineRunOutput{
		AccountID:       row.AccountID,
		RoutineID:       row.RoutineID,
		FireID:          row.FireID,
		RunID:           row.RunID,
		Sentinel:        sentinel,
		OutputMessageID: row.OutputMessageID,
		Summary:         row.OutputSummary,
		DeliveredTo:     targets,
		Attachments:     atts,
		CompletedAt:     completedAt,
	}, nil
}

// SaveRoutineRunOutput persists the settled output columns on `routine_runs`.
// Returns ports.ErrNotFound when the fire does not exist in the caller's tenant.
func (s *Store) SaveRoutineRunOutput(ctx context.Context, out RoutineRunOutput) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(out.RoutineID) == "" || strings.TrimSpace(out.FireID) == "" {
		return fmt.Errorf("%w: routine_id and fire_id are required", ports.ErrInvalidInput)
	}
	sentinel := strings.TrimSpace(out.Sentinel)
	if sentinel == "" {
		sentinel = "none"
	}
	if !IsValidSentinel(sentinel) {
		return fmt.Errorf("%w: invalid reply_sentinel %q", ports.ErrInvalidInput, sentinel)
	}
	targets := out.DeliveredTo
	if targets == nil {
		targets = []DeliveryTarget{}
	}
	deliveredJSON, err := json.Marshal(targets)
	if err != nil {
		return fmt.Errorf("store/attachments: marshal delivered_to: %w", err)
	}
	completedAt := out.CompletedAt
	if completedAt == nil {
		now := s.now()
		completedAt = &now
	} else {
		t := completedAt.UTC()
		completedAt = &t
	}

	updates := map[string]any{
		"reply_sentinel":    sentinel,
		"output_message_id": out.OutputMessageID,
		"output_summary":    out.Summary,
		"delivered_to":      string(deliveredJSON),
		"completed_at":      utcTimestamp(completedAt.UTC()),
	}
	if out.RunID != nil && strings.TrimSpace(*out.RunID) != "" {
		updates["run_id"] = strings.TrimSpace(*out.RunID)
	}

	res := s.dbFor(ctx).Table("routine_runs").
		Where("account_id = ? AND routine_id = ? AND fire_id = ?", acct, strings.TrimSpace(out.RoutineID), strings.TrimSpace(out.FireID)).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("store/attachments: save routine run output: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// ResolveRun verifies runID exists in the caller's tenant account and returns its metadata.
// Missing or cross-tenant runs return ports.ErrNotFound.
func (s *Store) ResolveRun(ctx context.Context, runID string) (RunRef, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return RunRef{}, err
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return RunRef{}, ports.ErrNotFound
	}
	var row struct {
		ID             string  `gorm:"column:id"`
		AccountID      string  `gorm:"column:account_id"`
		BotID          string  `gorm:"column:bot_id"`
		ConversationID *string `gorm:"column:conversation_id"`
		Status         string  `gorm:"column:status"`
	}
	err = s.dbFor(ctx).Table("runs").
		Select("id, account_id, bot_id, conversation_id, status").
		Where("id = ? AND account_id = ?", runID, acct).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RunRef{}, ports.ErrNotFound
		}
		return RunRef{}, fmt.Errorf("store/attachments: resolve run: %w", err)
	}
	convID := ""
	if row.ConversationID != nil {
		convID = *row.ConversationID
	}
	return RunRef{
		ID:             row.ID,
		AccountID:      row.AccountID,
		BotID:          row.BotID,
		ConversationID: convID,
		Status:         row.Status,
	}, nil
}

// ResolveConversation verifies conversationID exists in the caller's tenant account.
// Missing or cross-tenant conversations return ports.ErrNotFound.
func (s *Store) ResolveConversation(ctx context.Context, conversationID string) (ConversationRef, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConversationRef{}, err
	}
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return ConversationRef{}, ports.ErrNotFound
	}
	var row struct {
		ID        string `gorm:"column:id"`
		AccountID string `gorm:"column:account_id"`
		BotID     string `gorm:"column:bot_id"`
	}
	err = s.dbFor(ctx).Table("conversations").
		Select("id, account_id, bot_id").
		Where("id = ? AND account_id = ?", conversationID, acct).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ConversationRef{}, ports.ErrNotFound
		}
		return ConversationRef{}, fmt.Errorf("store/attachments: resolve conversation: %w", err)
	}
	return ConversationRef{
		ID:        row.ID,
		AccountID: row.AccountID,
		BotID:     row.BotID,
	}, nil
}

// ResolveRoutine verifies routineID exists in the caller's tenant account.
// Missing or cross-tenant routines return ports.ErrNotFound.
func (s *Store) ResolveRoutine(ctx context.Context, routineID string) (RoutineRef, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return RoutineRef{}, err
	}
	routineID = strings.TrimSpace(routineID)
	if routineID == "" {
		return RoutineRef{}, ports.ErrNotFound
	}
	var row struct {
		ID        string `gorm:"column:id"`
		AccountID string `gorm:"column:account_id"`
		BotID     string `gorm:"column:bot_id"`
	}
	err = s.dbFor(ctx).Table("routines").
		Select("id, account_id, bot_id").
		Where("id = ? AND account_id = ?", routineID, acct).
		Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RoutineRef{}, ports.ErrNotFound
		}
		return RoutineRef{}, fmt.Errorf("store/attachments: resolve routine: %w", err)
	}
	return RoutineRef{
		ID:        row.ID,
		AccountID: row.AccountID,
		BotID:     row.BotID,
	}, nil
}
