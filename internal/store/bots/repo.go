package bots

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time port assertions covering all 0003_bots interfaces in pkg/ports.
var (
	_ ports.Tx                               = (*Store)(nil)
	_ ports.BotRepo[Bot]                     = (*BotRepo)(nil)
	_ ports.VersionedRepo[Bot]               = (*BotRepo)(nil)
	_ ports.Repo[BotGrant]                   = (*BotGrantRepo)(nil)
	_ ports.ChannelRepo[Channel]             = (*ChannelRepo)(nil)
	_ ports.VersionedRepo[Channel]           = (*ChannelRepo)(nil)
	_ ports.Repo[ChannelMember]              = (*ChannelMemberRepo)(nil)
	_ ports.ConversationRepo[Conversation]   = (*ConversationRepo)(nil)
	_ ports.MessageRepo[Message]             = (*MessageRepo)(nil)
	_ ports.RunRepo[Run]                     = (*RunRepo)(nil)
	_ ports.ToolCallRepo[ToolCall]           = (*ToolCallRepo)(nil)
	_ ports.AssignmentRepo[Assignment]       = (*AssignmentRepo)(nil)
	_ ports.MemoryFileRepo[MemoryFile]       = (*MemoryFileRepo)(nil)
	_ ports.VersionedRepo[MemoryFile]        = (*MemoryFileRepo)(nil)
	_ ports.VersionedRepo[MemoryFile]        = (*BotMemoryFileRepo)(nil)
	_ ports.MemoryJournalRepo[MemoryJournal] = (*MemoryJournalRepo)(nil)
)

type txContextKey struct {
	store *Store
}

// Store coordinates transactions (ports.Tx) and constructs tenant-scoped
// repositories for all 11 tables in db/migrations/0003_bots.sql.
type Store struct {
	gormDB  *gorm.DB
	sqlDB   *sql.DB
	ownsDB  bool
	dialect Dialect
	clock   ports.Clock
	logger  *slog.Logger
	spSeq   atomic.Uint64
}

// Dialect returns the active backend dialect (DialectPostgres or DialectSQLite).
func (s *Store) Dialect() Dialect {
	return s.dialect
}

// DB exposes the underlying *gorm.DB for diagnostics or composition.
func (s *Store) DB() *gorm.DB {
	return s.gormDB
}

// Close releases the underlying *sql.DB if it was opened by Open.
func (s *Store) Close() error {
	if s == nil || !s.ownsDB || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// InTx executes fn inside an atomic database transaction bound to the derived
// context. Nested InTx calls execute inside a savepoint. Returning a non-nil
// error or panicking rolls back all writes made within fn.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if fn == nil {
		return fmt.Errorf("%w: nil transaction callback", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if existing, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && existing != nil {
		sp := fmt.Sprintf("sp_bots_%d", s.spSeq.Add(1))
		if err := existing.WithContext(ctx).SavePoint(sp).Error; err != nil {
			return err
		}
		committed := false
		defer func() {
			if p := recover(); p != nil {
				_ = existing.WithContext(context.Background()).RollbackTo(sp)
				_ = existing.WithContext(context.Background()).Exec(`RELEASE SAVEPOINT "` + sp + `"`)
				panic(p)
			}
			if !committed {
				_ = existing.WithContext(context.Background()).RollbackTo(sp)
				_ = existing.WithContext(context.Background()).Exec(`RELEASE SAVEPOINT "` + sp + `"`)
			}
		}()
		if err := fn(ctx); err != nil {
			return err
		}
		if err := existing.WithContext(ctx).Exec(`RELEASE SAVEPOINT "` + sp + `"`).Error; err != nil {
			return err
		}
		committed = true
		return nil
	}

	tx := s.gormDB.WithContext(ctx).Begin()
	if tx.Error != nil {
		return tx.Error
	}

	committed := false
	defer func() {
		if p := recover(); p != nil {
			_ = tx.WithContext(context.Background()).Rollback()
			panic(p)
		}
		if !committed {
			_ = tx.WithContext(context.Background()).Rollback()
		}
	}()

	txCtx := context.WithValue(ctx, txContextKey{store: s}, tx)
	if err := fn(txCtx); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return err
	}
	committed = true
	return nil
}

func (s *Store) db(ctx context.Context) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.gormDB.WithContext(ctx)
}

func (s *Store) now() time.Time {
	return s.clock.Now().UTC().Truncate(time.Microsecond)
}

func (s *Store) newULID() string {
	return NewULID(s.clock)
}

func (s *Store) logOp(ctx context.Context, accountID, botID, runID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, "db.db_bots",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// Repository accessors.
func (s *Store) Bots() *BotRepo                     { return &BotRepo{store: s} }
func (s *Store) BotGrants() *BotGrantRepo           { return &BotGrantRepo{store: s} }
func (s *Store) Channels() *ChannelRepo             { return &ChannelRepo{store: s} }
func (s *Store) ChannelMembers() *ChannelMemberRepo { return &ChannelMemberRepo{store: s} }
func (s *Store) Conversations() *ConversationRepo   { return &ConversationRepo{store: s} }
func (s *Store) Messages() *MessageRepo             { return &MessageRepo{store: s} }
func (s *Store) Runs() *RunRepo                     { return &RunRepo{store: s} }
func (s *Store) ToolCalls() *ToolCallRepo           { return &ToolCallRepo{store: s} }
func (s *Store) Assignments() *AssignmentRepo       { return &AssignmentRepo{store: s} }
func (s *Store) MemoryFiles() *MemoryFileRepo       { return &MemoryFileRepo{store: s} }
func (s *Store) MemoryJournal() *MemoryJournalRepo  { return &MemoryJournalRepo{store: s} }

// --- Shared Helpers ---

func requireAccountID(ctx context.Context) (string, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if len(accountID) > maxULIDLen {
		return "", fmt.Errorf("%w: account_id exceeds %d characters", ports.ErrInvalidInput, maxULIDLen)
	}
	return accountID, nil
}

func resolveAccountField(existing, ctxAccountID string) (string, error) {
	trimmed := trimChar(existing)
	if trimmed != "" && trimmed != ctxAccountID {
		return "", ports.ErrConflict
	}
	return ctxAccountID, nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return true
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		return coded.Code() == sqliteErrPrimaryKey || coded.Code() == sqliteErrUnique
	}
	return false
}

func isForeignKeyViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrForeignKeyViolated) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return true
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		return coded.Code() == sqliteErrForeignKey
	}
	return false
}

func translateWriteErr(err error) error {
	if err == nil {
		return nil
	}
	if isUniqueViolation(err) {
		return ports.ErrConflict
	}
	if isForeignKeyViolation(err) {
		return fmt.Errorf("%w: foreign key reference missing", ports.ErrInvalidInput)
	}
	return err
}

func encodeCursor(v string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(v))
}

func decodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	return string(raw), nil
}

type memoryFileCursor struct {
	BotID string `json:"b"`
	Path  string `json:"p"`
}

func encodeMemoryFileCursor(botID, path string) string {
	b, _ := json.Marshal(memoryFileCursor{BotID: botID, Path: path})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeMemoryFileCursor(cursor string) (memoryFileCursor, error) {
	var out memoryFileCursor
	if cursor == "" {
		return out, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return out, fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.BotID == "" {
		return out, fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	return out, nil
}

type channelMemberCursor struct {
	ChannelID  string `json:"c"`
	MemberKind string `json:"k"`
	MemberID   string `json:"m"`
}

func encodeChannelMemberCursor(channelID, memberKind, memberID string) string {
	b, _ := json.Marshal(channelMemberCursor{ChannelID: channelID, MemberKind: memberKind, MemberID: memberID})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeChannelMemberCursor(cursor string) (channelMemberCursor, error) {
	var out channelMemberCursor
	if cursor == "" {
		return out, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return out, fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ChannelID == "" {
		return out, fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	return out, nil
}

func escapeLikePrefix(prefix string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(prefix) + "%"
}

func tenantConflictClause(table string, pkCols, updateCols []string) clause.OnConflict {
	cols := make([]clause.Column, len(pkCols))
	for i, c := range pkCols {
		cols[i] = clause.Column{Name: c}
	}
	return clause.OnConflict{
		Columns:   cols,
		DoUpdates: clause.AssignmentColumns(updateCols),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: fmt.Sprintf(`"%s"."account_id" = excluded."account_id"`, table)},
		}},
	}
}

func applyAllowedFilters(q *gorm.DB, filter map[string]string, allowed map[string]string) (*gorm.DB, error) {
	if len(filter) == 0 {
		return q, nil
	}
	keys := make([]string, 0, len(filter))
	for k := range filter {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		col, ok := allowed[k]
		if !ok {
			return nil, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
		}
		q = q.Where(fmt.Sprintf(`"%s" = ?`, col), filter[k])
	}
	return q, nil
}

// rowExistsOtherTenant reports whether a row with the given primary key exists
// under a different account_id. Used on child tables so cross-tenant PK
// collisions return ports.ErrConflict rather than ports.ErrNotFound.
func (s *Store) rowExistsOtherTenant(db *gorm.DB, table, pkCol, pkVal, accountID string) (bool, error) {
	var found int
	err := db.Table(table).
		Select("1").
		Where(fmt.Sprintf(`"%s" = ? AND "account_id" <> ?`, pkCol), pkVal, accountID).
		Limit(1).
		Scan(&found).Error
	if err != nil {
		return false, err
	}
	return found == 1, nil
}

func (s *Store) botOwnedByAccount(db *gorm.DB, botID, accountID string) (bool, error) {
	var found int
	err := db.Table("bots").
		Select("1").
		Where(`"id" = ? AND "account_id" = ? AND "deleted_at" IS NULL`, botID, accountID).
		Limit(1).
		Scan(&found).Error
	return found == 1, err
}

func (s *Store) channelOwnedByAccount(db *gorm.DB, channelID, accountID string) (bool, error) {
	var found int
	err := db.Table("channels").
		Select("1").
		Where(`"id" = ? AND "account_id" = ?`, channelID, accountID).
		Limit(1).
		Scan(&found).Error
	return found == 1, err
}

func (s *Store) conversationOwnedByAccount(db *gorm.DB, conversationID, accountID string) (bool, error) {
	var found int
	err := db.Table("conversations").
		Select("1").
		Where(`"id" = ? AND "account_id" = ?`, conversationID, accountID).
		Limit(1).
		Scan(&found).Error
	return found == 1, err
}

func (s *Store) runOwnedByAccount(db *gorm.DB, runID, accountID string) (bool, error) {
	var found int
	err := db.Table("runs").
		Select("1").
		Where(`"id" = ? AND "account_id" = ?`, runID, accountID).
		Limit(1).
		Scan(&found).Error
	return found == 1, err
}

// --- Composite Primary Key Codecs ---

// MemoryFileKey encodes (botID, path) into a canonical Repo ID string.
// ULIDs use Crockford base32 and never contain ':', so splitting on the first
// ':' is unambiguous even when path contains '/' or ':'.
func MemoryFileKey(botID, path string) string {
	return botID + ":" + path
}

// ParseMemoryFileKey decodes a key returned by MemoryFileKey.
func ParseMemoryFileKey(key string) (botID, path string, err error) {
	b, p, ok := strings.Cut(key, ":")
	if !ok || b == "" || p == "" || len(b) > maxULIDLen {
		return "", "", fmt.Errorf("%w: invalid memory_file key", ports.ErrInvalidInput)
	}
	return b, p, nil
}

// ChannelMemberKey encodes (channelID, memberKind, memberID) into a canonical
// Repo ID string.
func ChannelMemberKey(channelID, memberKind, memberID string) string {
	return channelID + ":" + memberKind + ":" + memberID
}

// ParseChannelMemberKey decodes a key returned by ChannelMemberKey.
func ParseChannelMemberKey(key string) (channelID, memberKind, memberID string, err error) {
	parts := strings.Split(key, ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" ||
		len(parts[0]) > maxULIDLen || len(parts[2]) > maxULIDLen {
		return "", "", "", fmt.Errorf("%w: invalid channel_member key", ports.ErrInvalidInput)
	}
	return parts[0], parts[1], parts[2], nil
}

// --- 1. BotRepo (`bots`) ---

// BotRepo implements ports.BotRepo[Bot] and ports.VersionedRepo[Bot].
type BotRepo struct {
	store *Store
}

var botAllowedFilters = map[string]string{
	"name":          "name",
	"placement":     "placement",
	"approval_mode": "approval_mode",
	"computer_id":   "computer_id",
}

func (r *BotRepo) prepareBot(item Bot, accountID string) (Bot, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return Bot{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	if err := validateCharLen("id", item.ID, true); err != nil {
		return Bot{}, err
	}
	item.ComputerID = normalizeOptionalIDPtr(item.ComputerID)
	if err := validateCharPtrLen("computer_id", item.ComputerID); err != nil {
		return Bot{}, err
	}
	models, err := normalizeRequiredJSON(item.Models, `{}`)
	if err != nil {
		return Bot{}, err
	}
	item.Models = models
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.now()
	} else {
		item.CreatedAt = normalizeTime(item.CreatedAt)
	}
	item.DeletedAt = normalizeTimePtr(item.DeletedAt)
	if item.Version <= 0 {
		item.Version = 1
	}
	return item, nil
}

// Get fetches one non-deleted bot owned by the context account.
func (r *BotRepo) Get(ctx context.Context, id string) (Bot, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return Bot{}, err
	}
	if strings.TrimSpace(id) == "" {
		return Bot{}, ports.ErrNotFound
	}
	var row Bot
	err = r.store.db(ctx).
		Where(`"id" = ? AND "account_id" = ? AND "deleted_at" IS NULL`, id, accountID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Bot{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a deterministically ordered page of non-deleted bots owned by
// the context account.
func (r *BotRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Bot], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[Bot]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Bot]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.db(ctx).Model(&Bot{}).Where(`"account_id" = ? AND "deleted_at" IS NULL`, accountID)
	if len(opts.Filter) > 0 {
		keys := make([]string, 0, len(opts.Filter))
		for k := range opts.Filter {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if k == "memory_on" {
				b, parseErr := strconv.ParseBool(opts.Filter[k])
				if parseErr != nil {
					return ports.Page[Bot]{}, fmt.Errorf("%w: invalid boolean filter memory_on", ports.ErrInvalidInput)
				}
				q = q.Where(`"memory_on" = ?`, b)
				continue
			}
			col, ok := botAllowedFilters[k]
			if !ok {
				return ports.Page[Bot]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
			}
			q = q.Where(fmt.Sprintf(`"%s" = ?`, col), opts.Filter[k])
		}
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}

	var rows []Bot
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Bot]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Bot]{Items: rows, NextCursor: next}, nil
}

// Put inserts or updates a bot owned by the context account. Cross-tenant PK
// collisions return ports.ErrConflict without modifying the existing row.
func (r *BotRepo) Put(ctx context.Context, item Bot) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareBot(item, accountID)
	if err != nil {
		return err
	}

	res := r.store.db(ctx).Clauses(tenantConflictClause(
		"bots",
		[]string{"id"},
		[]string{"name", "avatar", "instructions", "models", "computer_id", "placement", "approval_mode", "memory_on", "version", "deleted_at"},
	)).Create(&row)
	if res.Error != nil {
		r.store.logOp(ctx, accountID, row.ID, "", "bot_put_error")
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, accountID, row.ID, "", "bot_put_conflict")
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, row.ID, "", "bot_put_ok")
	return nil
}

// PutIfVersion performs compare-and-swap creation (baseVersion == 0) or update
// (baseVersion > 0) guarded by bots.version and account_id.
func (r *BotRepo) PutIfVersion(ctx context.Context, item Bot, baseVersion int64) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: negative baseVersion", ports.ErrInvalidInput)
	}
	row, err := r.prepareBot(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	if baseVersion == 0 {
		res := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			r.store.logOp(ctx, accountID, row.ID, "", "bot_cas_create_error")
			return translateWriteErr(res.Error)
		}
		if res.RowsAffected == 0 {
			r.store.logOp(ctx, accountID, row.ID, "", "bot_cas_conflict")
			return ports.ErrConflict
		}
		r.store.logOp(ctx, accountID, row.ID, "", "bot_cas_create_ok")
		return nil
	}

	nextVersion := row.Version
	if nextVersion <= baseVersion {
		nextVersion = baseVersion + 1
	}
	updates := map[string]any{
		"name":          row.Name,
		"avatar":        row.Avatar,
		"instructions":  row.Instructions,
		"models":        row.Models,
		"computer_id":   row.ComputerID,
		"placement":     row.Placement,
		"approval_mode": row.ApprovalMode,
		"memory_on":     row.MemoryOn,
		"version":       nextVersion,
		"deleted_at":    row.DeletedAt,
	}
	res := db.Model(&Bot{}).
		Where(`"id" = ? AND "account_id" = ? AND "version" = ? AND "deleted_at" IS NULL`, row.ID, accountID, baseVersion).
		Updates(updates)
	if res.Error != nil {
		r.store.logOp(ctx, accountID, row.ID, "", "bot_cas_update_error")
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, accountID, row.ID, "", "bot_cas_conflict")
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, row.ID, "", "bot_cas_update_ok")
	return nil
}

// Delete soft-deletes a bot owned by the context account by setting deleted_at.
func (r *BotRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	now := r.store.now()
	res := r.store.db(ctx).Model(&Bot{}).
		Where(`"id" = ? AND "account_id" = ? AND "deleted_at" IS NULL`, id, accountID).
		Update("deleted_at", now)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, accountID, id, "", "bot_delete_ok")
	return nil
}

// --- 2. BotGrantRepo (`bot_grants`) ---

// BotGrantRepo implements ports.Repo[BotGrant] plus bot-scoped grant helpers.
type BotGrantRepo struct {
	store *Store
}

var botGrantAllowedFilters = map[string]string{
	"bot_id": "bot_id",
	"kind":   "kind",
	"ref":    "ref",
}

func (r *BotGrantRepo) prepareGrant(item BotGrant, accountID string) (BotGrant, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return BotGrant{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	item.BotID = trimChar(item.BotID)
	if err := validateCharLen("id", item.ID, true); err != nil {
		return BotGrant{}, err
	}
	if err := validateCharLen("bot_id", item.BotID, true); err != nil {
		return BotGrant{}, err
	}
	return item, nil
}

// Get fetches one bot grant owned by the context account.
func (r *BotGrantRepo) Get(ctx context.Context, id string) (BotGrant, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return BotGrant{}, err
	}
	if strings.TrimSpace(id) == "" {
		return BotGrant{}, ports.ErrNotFound
	}
	var row BotGrant
	err = r.store.db(ctx).
		Where(`"id" = ? AND "account_id" = ?`, id, accountID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return BotGrant{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of bot grants owned by the context account.
func (r *BotGrantRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[BotGrant], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[BotGrant]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[BotGrant]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&BotGrant{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		botGrantAllowedFilters,
	)
	if err != nil {
		return ports.Page[BotGrant]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []BotGrant
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[BotGrant]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[BotGrant]{Items: rows, NextCursor: next}, nil
}

// ListByBot lists all grants belonging to botID under the context account.
func (r *BotGrantRepo) ListByBot(ctx context.Context, botID string) ([]BotGrant, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	var rows []BotGrant
	err = r.store.db(ctx).
		Where(`"account_id" = ? AND "bot_id" = ?`, accountID, botID).
		Order(`"id" ASC`).
		Find(&rows).Error
	return rows, err
}

// Put inserts or updates a bot grant after verifying parent bot ownership.
func (r *BotGrantRepo) Put(ctx context.Context, item BotGrant) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareGrant(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	owned, err := r.store.botOwnedByAccount(db, row.BotID, accountID)
	if err != nil {
		return err
	}
	if !owned {
		if other, chkErr := r.store.rowExistsOtherTenant(db, "bot_grants", "id", row.ID, accountID); chkErr != nil {
			return chkErr
		} else if other {
			return ports.ErrConflict
		}
		return ports.ErrNotFound
	}

	res := db.Clauses(tenantConflictClause("bot_grants", []string{"id"}, []string{"bot_id", "kind", "ref"})).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, row.BotID, "", "bot_grant_put_ok")
	return nil
}

// ReplaceForBot atomically replaces all grants for botID under the context account.
func (r *BotGrantRepo) ReplaceForBot(ctx context.Context, botID string, grants []BotGrant) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateCharLen("bot_id", botID, true); err != nil {
		return err
	}
	return r.store.InTx(ctx, func(txCtx context.Context) error {
		db := r.store.db(txCtx)
		owned, err := r.store.botOwnedByAccount(db, botID, accountID)
		if err != nil {
			return err
		}
		if !owned {
			return ports.ErrNotFound
		}
		if err := db.Where(`"account_id" = ? AND "bot_id" = ?`, accountID, botID).Delete(&BotGrant{}).Error; err != nil {
			return err
		}
		for _, g := range grants {
			g.BotID = botID
			g.AccountID = accountID
			prepared, err := r.prepareGrant(g, accountID)
			if err != nil {
				return err
			}
			res := db.Clauses(tenantConflictClause("bot_grants", []string{"id"}, []string{"bot_id", "kind", "ref"})).Create(&prepared)
			if res.Error != nil {
				return translateWriteErr(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
		}
		r.store.logOp(txCtx, accountID, botID, "", "bot_grants_replace_ok")
		return nil
	})
}

// Delete removes one bot grant owned by the context account.
func (r *BotGrantRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&BotGrant{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 3. ChannelRepo (`channels`) ---

// ChannelRepo implements ports.ChannelRepo[Channel] and ports.VersionedRepo[Channel].
type ChannelRepo struct {
	store *Store
}

var channelAllowedFilters = map[string]string{
	"name":        "name",
	"routing":     "routing",
	"lead_bot_id": "lead_bot_id",
}

func (r *ChannelRepo) prepareChannel(item Channel, accountID string) (Channel, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return Channel{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	if err := validateCharLen("id", item.ID, true); err != nil {
		return Channel{}, err
	}
	item.LeadBotID = normalizeOptionalIDPtr(item.LeadBotID)
	if err := validateCharPtrLen("lead_bot_id", item.LeadBotID); err != nil {
		return Channel{}, err
	}
	if item.Version <= 0 {
		item.Version = 1
	}
	return item, nil
}

// Get fetches one channel owned by the context account.
func (r *ChannelRepo) Get(ctx context.Context, id string) (Channel, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return Channel{}, err
	}
	if strings.TrimSpace(id) == "" {
		return Channel{}, ports.ErrNotFound
	}
	var row Channel
	err = r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Channel{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of channels owned by the context account.
func (r *ChannelRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Channel], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[Channel]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Channel]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&Channel{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		channelAllowedFilters,
	)
	if err != nil {
		return ports.Page[Channel]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []Channel
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Channel]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Channel]{Items: rows, NextCursor: next}, nil
}

// Put inserts or updates a channel owned by the context account.
func (r *ChannelRepo) Put(ctx context.Context, item Channel) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareChannel(item, accountID)
	if err != nil {
		return err
	}

	res := r.store.db(ctx).Clauses(tenantConflictClause(
		"channels",
		[]string{"id"},
		[]string{"name", "instructions", "lead_bot_id", "routing", "version"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, "", "", "channel_put_ok")
	return nil
}

// PutIfVersion performs compare-and-swap creation or update on channels.version.
func (r *ChannelRepo) PutIfVersion(ctx context.Context, item Channel, baseVersion int64) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: negative baseVersion", ports.ErrInvalidInput)
	}
	row, err := r.prepareChannel(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	if baseVersion == 0 {
		res := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "id"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return translateWriteErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		r.store.logOp(ctx, accountID, "", "", "channel_cas_create_ok")
		return nil
	}

	nextVersion := row.Version
	if nextVersion <= baseVersion {
		nextVersion = baseVersion + 1
	}
	res := db.Model(&Channel{}).
		Where(`"id" = ? AND "account_id" = ? AND "version" = ?`, row.ID, accountID, baseVersion).
		Updates(map[string]any{
			"name":         row.Name,
			"instructions": row.Instructions,
			"lead_bot_id":  row.LeadBotID,
			"routing":      row.Routing,
			"version":      nextVersion,
		})
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, "", "", "channel_cas_update_ok")
	return nil
}

// Delete deletes one channel owned by the context account.
func (r *ChannelRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&Channel{})
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, accountID, "", "", "channel_delete_ok")
	return nil
}

// --- 4. ChannelMemberRepo (`channel_members`) ---

// ChannelMemberRepo implements ports.Repo[ChannelMember] keyed by
// ChannelMemberKey(channelID, memberKind, memberID).
type ChannelMemberRepo struct {
	store *Store
}

var channelMemberAllowedFilters = map[string]string{
	"channel_id":  "channel_id",
	"member_kind": "member_kind",
	"member_id":   "member_id",
}

func (r *ChannelMemberRepo) prepareMember(item ChannelMember, accountID string) (ChannelMember, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return ChannelMember{}, err
	}
	item.AccountID = acct
	item.ChannelID = trimChar(item.ChannelID)
	item.MemberID = trimChar(item.MemberID)
	if err := validateCharLen("channel_id", item.ChannelID, true); err != nil {
		return ChannelMember{}, err
	}
	if strings.Contains(item.ChannelID, ":") {
		return ChannelMember{}, fmt.Errorf("%w: channel_id must not contain ':'", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(item.MemberKind) == "" || strings.Contains(item.MemberKind, ":") {
		return ChannelMember{}, fmt.Errorf("%w: invalid member_kind", ports.ErrInvalidInput)
	}
	if err := validateCharLen("member_id", item.MemberID, true); err != nil {
		return ChannelMember{}, err
	}
	if strings.Contains(item.MemberID, ":") {
		return ChannelMember{}, fmt.Errorf("%w: member_id must not contain ':'", ports.ErrInvalidInput)
	}
	return item, nil
}

// Get fetches one channel member by composite key ChannelMemberKey(channelID, memberKind, memberID).
func (r *ChannelMemberRepo) Get(ctx context.Context, id string) (ChannelMember, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ChannelMember{}, err
	}
	chID, kind, memID, err := ParseChannelMemberKey(id)
	if err != nil {
		return ChannelMember{}, err
	}
	var row ChannelMember
	err = r.store.db(ctx).
		Where(`"channel_id" = ? AND "member_kind" = ? AND "member_id" = ? AND "account_id" = ?`, chID, kind, memID, accountID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ChannelMember{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of channel members owned by the context account.
func (r *ChannelMemberRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ChannelMember], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[ChannelMember]{}, err
	}
	after, err := decodeChannelMemberCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ChannelMember]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&ChannelMember{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		channelMemberAllowedFilters,
	)
	if err != nil {
		return ports.Page[ChannelMember]{}, err
	}
	if after.ChannelID != "" {
		q = q.Where(
			`("channel_id" > ?) OR ("channel_id" = ? AND "member_kind" > ?) OR ("channel_id" = ? AND "member_kind" = ? AND "member_id" > ?)`,
			after.ChannelID, after.ChannelID, after.MemberKind, after.ChannelID, after.MemberKind, after.MemberID,
		)
	}
	var rows []ChannelMember
	if err := q.Order(`"channel_id" ASC, "member_kind" ASC, "member_id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ChannelMember]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = encodeChannelMemberCursor(last.ChannelID, last.MemberKind, last.MemberID)
	}
	return ports.Page[ChannelMember]{Items: rows, NextCursor: next}, nil
}

// ListByChannel returns all members of channelID under the context account.
func (r *ChannelMemberRepo) ListByChannel(ctx context.Context, channelID string) ([]ChannelMember, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	var rows []ChannelMember
	err = r.store.db(ctx).
		Where(`"account_id" = ? AND "channel_id" = ?`, accountID, channelID).
		Order(`"member_kind" ASC, "member_id" ASC`).
		Find(&rows).Error
	return rows, err
}

// Put inserts or upserts one channel member after verifying channel ownership.
func (r *ChannelMemberRepo) Put(ctx context.Context, item ChannelMember) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareMember(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	owned, err := r.store.channelOwnedByAccount(db, row.ChannelID, accountID)
	if err != nil {
		return err
	}
	if !owned {
		var found int
		chkErr := db.Table("channel_members").
			Select("1").
			Where(`"channel_id" = ? AND "member_kind" = ? AND "member_id" = ? AND "account_id" <> ?`,
				row.ChannelID, row.MemberKind, row.MemberID, accountID).
			Limit(1).Scan(&found).Error
		if chkErr != nil {
			return chkErr
		}
		if found == 1 {
			return ports.ErrConflict
		}
		return ports.ErrNotFound
	}

	res := db.Clauses(tenantConflictClause(
		"channel_members",
		[]string{"channel_id", "member_kind", "member_id"},
		[]string{"account_id"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// ReplaceForChannel atomically replaces all members of channelID under the context account.
func (r *ChannelMemberRepo) ReplaceForChannel(ctx context.Context, channelID string, members []ChannelMember) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateCharLen("channel_id", channelID, true); err != nil {
		return err
	}
	return r.store.InTx(ctx, func(txCtx context.Context) error {
		db := r.store.db(txCtx)
		owned, err := r.store.channelOwnedByAccount(db, channelID, accountID)
		if err != nil {
			return err
		}
		if !owned {
			return ports.ErrNotFound
		}
		if err := db.Where(`"account_id" = ? AND "channel_id" = ?`, accountID, channelID).Delete(&ChannelMember{}).Error; err != nil {
			return err
		}
		for _, m := range members {
			m.ChannelID = channelID
			m.AccountID = accountID
			prepared, err := r.prepareMember(m, accountID)
			if err != nil {
				return err
			}
			res := db.Clauses(tenantConflictClause(
				"channel_members",
				[]string{"channel_id", "member_kind", "member_id"},
				[]string{"account_id"},
			)).Create(&prepared)
			if res.Error != nil {
				return translateWriteErr(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
		}
		r.store.logOp(txCtx, accountID, "", "", "channel_members_replace_ok")
		return nil
	})
}

// Delete removes one channel member by composite key.
func (r *ChannelMemberRepo) Delete(ctx context.Context, id string) error {
	chID, kind, memID, err := ParseChannelMemberKey(id)
	if err != nil {
		return err
	}
	return r.DeleteMember(ctx, chID, kind, memID)
}

// DeleteMember removes one channel member by explicit composite primary key fields.
func (r *ChannelMemberRepo) DeleteMember(ctx context.Context, channelID, memberKind, memberID string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	res := r.store.db(ctx).
		Where(`"channel_id" = ? AND "member_kind" = ? AND "member_id" = ? AND "account_id" = ?`,
			channelID, memberKind, memberID, accountID).
		Delete(&ChannelMember{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 5. ConversationRepo (`conversations`) ---

// ConversationRepo implements ports.ConversationRepo[Conversation].
type ConversationRepo struct {
	store *Store
}

var conversationAllowedFilters = map[string]string{
	"bot_id":     "bot_id",
	"channel_id": "channel_id",
	"kind":       "kind",
	"parent_id":  "parent_id",
	"title":      "title",
}

func (r *ConversationRepo) prepareConversation(item Conversation, accountID string) (Conversation, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return Conversation{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	if err := validateCharLen("id", item.ID, true); err != nil {
		return Conversation{}, err
	}
	item.BotID = normalizeOptionalIDPtr(item.BotID)
	item.ChannelID = normalizeOptionalIDPtr(item.ChannelID)
	item.ParentID = normalizeOptionalIDPtr(item.ParentID)
	if err := validateCharPtrLen("bot_id", item.BotID); err != nil {
		return Conversation{}, err
	}
	if err := validateCharPtrLen("channel_id", item.ChannelID); err != nil {
		return Conversation{}, err
	}
	if err := validateCharPtrLen("parent_id", item.ParentID); err != nil {
		return Conversation{}, err
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.now()
	} else {
		item.CreatedAt = normalizeTime(item.CreatedAt)
	}
	return item, nil
}

// Get fetches one conversation owned by the context account.
func (r *ConversationRepo) Get(ctx context.Context, id string) (Conversation, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return Conversation{}, err
	}
	if strings.TrimSpace(id) == "" {
		return Conversation{}, ports.ErrNotFound
	}
	var row Conversation
	err = r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Conversation{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of conversations owned by the context account.
func (r *ConversationRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Conversation], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[Conversation]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Conversation]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&Conversation{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		conversationAllowedFilters,
	)
	if err != nil {
		return ports.Page[Conversation]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []Conversation
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Conversation]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Conversation]{Items: rows, NextCursor: next}, nil
}

// ListByBot lists conversations for a single bot under the context account.
func (r *ConversationRepo) ListByBot(ctx context.Context, botID string, opts ports.ListOpts) (ports.Page[Conversation], error) {
	merged := cloneFilterWith(opts, "bot_id", botID)
	return r.List(ctx, merged)
}

// ListByChannel lists conversations for a single channel under the context account.
func (r *ConversationRepo) ListByChannel(ctx context.Context, channelID string, opts ports.ListOpts) (ports.Page[Conversation], error) {
	merged := cloneFilterWith(opts, "channel_id", channelID)
	return r.List(ctx, merged)
}

// Put inserts or updates a conversation after verifying optional bot/channel ownership.
func (r *ConversationRepo) Put(ctx context.Context, item Conversation) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareConversation(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	if row.BotID != nil && *row.BotID != "" {
		owned, err := r.store.botOwnedByAccount(db, *row.BotID, accountID)
		if err != nil {
			return err
		}
		if !owned {
			if other, chkErr := r.store.rowExistsOtherTenant(db, "conversations", "id", row.ID, accountID); chkErr != nil {
				return chkErr
			} else if other {
				return ports.ErrConflict
			}
			return ports.ErrNotFound
		}
	}
	if row.ChannelID != nil && *row.ChannelID != "" {
		owned, err := r.store.channelOwnedByAccount(db, *row.ChannelID, accountID)
		if err != nil {
			return err
		}
		if !owned {
			if other, chkErr := r.store.rowExistsOtherTenant(db, "conversations", "id", row.ID, accountID); chkErr != nil {
				return chkErr
			} else if other {
				return ports.ErrConflict
			}
			return ports.ErrNotFound
		}
	}

	res := db.Clauses(tenantConflictClause(
		"conversations",
		[]string{"id"},
		[]string{"bot_id", "channel_id", "kind", "title", "parent_id"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	botID := ""
	if row.BotID != nil {
		botID = *row.BotID
	}
	r.store.logOp(ctx, accountID, botID, "", "conversation_put_ok")
	return nil
}

// Delete deletes one conversation owned by the context account.
func (r *ConversationRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&Conversation{})
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 6. MessageRepo (`messages`) ---

// MessageRepo implements ports.MessageRepo[Message].
type MessageRepo struct {
	store *Store
}

var messageAllowedFilters = map[string]string{
	"conversation_id": "conversation_id",
	"role":            "role",
	"run_id":          "run_id",
}

func (r *MessageRepo) prepareMessage(item Message, accountID string) (Message, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return Message{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	item.ConversationID = trimChar(item.ConversationID)
	item.RunID = normalizeOptionalIDPtr(item.RunID)
	if err := validateCharLen("id", item.ID, true); err != nil {
		return Message{}, err
	}
	if err := validateCharLen("conversation_id", item.ConversationID, true); err != nil {
		return Message{}, err
	}
	if err := validateCharPtrLen("run_id", item.RunID); err != nil {
		return Message{}, err
	}
	blocks, err := normalizeRequiredJSON(item.Blocks, `[]`)
	if err != nil {
		return Message{}, err
	}
	item.Blocks = blocks
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.now()
	} else {
		item.CreatedAt = normalizeTime(item.CreatedAt)
	}
	return item, nil
}

// Get fetches one message owned by the context account.
func (r *MessageRepo) Get(ctx context.Context, id string) (Message, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return Message{}, err
	}
	if strings.TrimSpace(id) == "" {
		return Message{}, ports.ErrNotFound
	}
	var row Message
	err = r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Message{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of messages owned by the context account.
func (r *MessageRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Message], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[Message]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Message]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&Message{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		messageAllowedFilters,
	)
	if err != nil {
		return ports.Page[Message]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []Message
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Message]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Message]{Items: rows, NextCursor: next}, nil
}

// ListByConversation lists messages within conversationID under the context account.
func (r *MessageRepo) ListByConversation(ctx context.Context, conversationID string, opts ports.ListOpts) (ports.Page[Message], error) {
	return r.List(ctx, cloneFilterWith(opts, "conversation_id", conversationID))
}

// Put inserts or updates a message after verifying parent conversation ownership.
func (r *MessageRepo) Put(ctx context.Context, item Message) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareMessage(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	owned, err := r.store.conversationOwnedByAccount(db, row.ConversationID, accountID)
	if err != nil {
		return err
	}
	if !owned {
		if other, chkErr := r.store.rowExistsOtherTenant(db, "messages", "id", row.ID, accountID); chkErr != nil {
			return chkErr
		} else if other {
			return ports.ErrConflict
		}
		return ports.ErrNotFound
	}

	res := db.Clauses(tenantConflictClause(
		"messages",
		[]string{"id"},
		[]string{"conversation_id", "role", "blocks", "run_id"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	runID := ""
	if row.RunID != nil {
		runID = *row.RunID
	}
	r.store.logOp(ctx, accountID, "", runID, "message_put_ok")
	return nil
}

// Delete removes one message owned by the context account.
func (r *MessageRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&Message{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 7. RunRepo (`runs`) ---

// RunRepo implements ports.RunRepo[Run].
type RunRepo struct {
	store *Store
}

var runAllowedFilters = map[string]string{
	"bot_id":          "bot_id",
	"conversation_id": "conversation_id",
	"origin":          "origin",
	"status":          "status",
	"parent_run":      "parent_run",
}

func (r *RunRepo) prepareRun(item Run, accountID string) (Run, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return Run{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	item.BotID = trimChar(item.BotID)
	item.ConversationID = trimChar(item.ConversationID)
	item.ParentRun = normalizeOptionalIDPtr(item.ParentRun)
	if err := validateCharLen("id", item.ID, true); err != nil {
		return Run{}, err
	}
	if err := validateCharLen("bot_id", item.BotID, true); err != nil {
		return Run{}, err
	}
	if err := validateCharLen("conversation_id", item.ConversationID, true); err != nil {
		return Run{}, err
	}
	if err := validateCharPtrLen("parent_run", item.ParentRun); err != nil {
		return Run{}, err
	}
	usage, err := normalizeOptionalJSON(item.Usage)
	if err != nil {
		return Run{}, err
	}
	item.Usage = usage
	if item.StartedAt.IsZero() {
		item.StartedAt = r.store.now()
	} else {
		item.StartedAt = normalizeTime(item.StartedAt)
	}
	item.EndedAt = normalizeTimePtr(item.EndedAt)
	return item, nil
}

// Get fetches one run owned by the context account.
func (r *RunRepo) Get(ctx context.Context, id string) (Run, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return Run{}, err
	}
	if strings.TrimSpace(id) == "" {
		return Run{}, ports.ErrNotFound
	}
	var row Run
	err = r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Run{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of runs owned by the context account.
func (r *RunRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Run], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[Run]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Run]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&Run{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		runAllowedFilters,
	)
	if err != nil {
		return ports.Page[Run]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []Run
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Run]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Run]{Items: rows, NextCursor: next}, nil
}

// ListByBot lists runs for botID under the context account.
func (r *RunRepo) ListByBot(ctx context.Context, botID string, opts ports.ListOpts) (ports.Page[Run], error) {
	return r.List(ctx, cloneFilterWith(opts, "bot_id", botID))
}

// ListByConversation lists runs for conversationID under the context account.
func (r *RunRepo) ListByConversation(ctx context.Context, conversationID string, opts ports.ListOpts) (ports.Page[Run], error) {
	return r.List(ctx, cloneFilterWith(opts, "conversation_id", conversationID))
}

// Put inserts or updates a run after verifying parent bot ownership.
func (r *RunRepo) Put(ctx context.Context, item Run) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareRun(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	owned, err := r.store.botOwnedByAccount(db, row.BotID, accountID)
	if err != nil {
		return err
	}
	if !owned {
		if other, chkErr := r.store.rowExistsOtherTenant(db, "runs", "id", row.ID, accountID); chkErr != nil {
			return chkErr
		} else if other {
			return ports.ErrConflict
		}
		return ports.ErrNotFound
	}

	res := db.Clauses(tenantConflictClause(
		"runs",
		[]string{"id"},
		[]string{"bot_id", "conversation_id", "origin", "parent_run", "status", "fence", "usage", "started_at", "ended_at"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, row.BotID, row.ID, "run_put_ok")
	return nil
}

// Delete removes one run owned by the context account.
func (r *RunRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&Run{})
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 8. ToolCallRepo (`tool_calls`) ---

// ToolCallRepo implements ports.ToolCallRepo[ToolCall].
type ToolCallRepo struct {
	store *Store
}

var toolCallAllowedFilters = map[string]string{
	"run_id":   "run_id",
	"tool":     "tool",
	"kind":     "kind",
	"decision": "decision",
}

func (r *ToolCallRepo) prepareToolCall(item ToolCall, accountID string) (ToolCall, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return ToolCall{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	item.RunID = trimChar(item.RunID)
	if err := validateCharLen("id", item.ID, true); err != nil {
		return ToolCall{}, err
	}
	if err := validateCharLen("run_id", item.RunID, true); err != nil {
		return ToolCall{}, err
	}
	args, err := normalizeRequiredJSON(item.Args, `{}`)
	if err != nil {
		return ToolCall{}, err
	}
	item.Args = args
	return item, nil
}

// Get fetches one tool call owned by the context account.
func (r *ToolCallRepo) Get(ctx context.Context, id string) (ToolCall, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ToolCall{}, err
	}
	if strings.TrimSpace(id) == "" {
		return ToolCall{}, ports.ErrNotFound
	}
	var row ToolCall
	err = r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ToolCall{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of tool calls owned by the context account.
func (r *ToolCallRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ToolCall], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[ToolCall]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ToolCall]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&ToolCall{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		toolCallAllowedFilters,
	)
	if err != nil {
		return ports.Page[ToolCall]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []ToolCall
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ToolCall]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[ToolCall]{Items: rows, NextCursor: next}, nil
}

// ListByRun lists tool calls for runID under the context account.
func (r *ToolCallRepo) ListByRun(ctx context.Context, runID string, opts ports.ListOpts) (ports.Page[ToolCall], error) {
	return r.List(ctx, cloneFilterWith(opts, "run_id", runID))
}

// Put inserts or updates a tool call after verifying parent run ownership.
func (r *ToolCallRepo) Put(ctx context.Context, item ToolCall) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareToolCall(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	owned, err := r.store.runOwnedByAccount(db, row.RunID, accountID)
	if err != nil {
		return err
	}
	if !owned {
		if other, chkErr := r.store.rowExistsOtherTenant(db, "tool_calls", "id", row.ID, accountID); chkErr != nil {
			return chkErr
		} else if other {
			return ports.ErrConflict
		}
		return ports.ErrNotFound
	}

	res := db.Clauses(tenantConflictClause(
		"tool_calls",
		[]string{"id"},
		[]string{"run_id", "tool", "kind", "args", "result_ref", "decision", "duration_ms"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, "", row.RunID, "tool_call_put_ok")
	return nil
}

// Delete removes one tool call owned by the context account.
func (r *ToolCallRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&ToolCall{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 9. AssignmentRepo (`assignments`) ---

// AssignmentRepo implements ports.AssignmentRepo[Assignment].
type AssignmentRepo struct {
	store *Store
}

var assignmentAllowedFilters = map[string]string{
	"root_id":   "root_id",
	"parent_id": "parent_id",
	"origin":    "origin",
	"mode":      "mode",
	"status":    "status",
}

func (r *AssignmentRepo) prepareAssignment(item Assignment, accountID string) (Assignment, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return Assignment{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	item.RootID = trimChar(item.RootID)
	item.ParentID = normalizeOptionalIDPtr(item.ParentID)
	if err := validateCharLen("id", item.ID, true); err != nil {
		return Assignment{}, err
	}
	if err := validateCharLen("root_id", item.RootID, true); err != nil {
		return Assignment{}, err
	}
	if err := validateCharPtrLen("parent_id", item.ParentID); err != nil {
		return Assignment{}, err
	}
	reqJSON, err := normalizeRequiredJSON(item.Requester, `{}`)
	if err != nil {
		return Assignment{}, err
	}
	asgJSON, err := normalizeRequiredJSON(item.Assignee, `{}`)
	if err != nil {
		return Assignment{}, err
	}
	item.Requester = reqJSON
	item.Assignee = asgJSON
	item.Deadline = normalizeTimePtr(item.Deadline)
	return item, nil
}

// Get fetches one assignment owned by the context account.
func (r *AssignmentRepo) Get(ctx context.Context, id string) (Assignment, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return Assignment{}, err
	}
	if strings.TrimSpace(id) == "" {
		return Assignment{}, ports.ErrNotFound
	}
	var row Assignment
	err = r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Assignment{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of assignments owned by the context account.
func (r *AssignmentRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Assignment], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[Assignment]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Assignment]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&Assignment{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		assignmentAllowedFilters,
	)
	if err != nil {
		return ports.Page[Assignment]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []Assignment
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Assignment]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Assignment]{Items: rows, NextCursor: next}, nil
}

// ListByRoot lists assignments belonging to rootID under the context account.
func (r *AssignmentRepo) ListByRoot(ctx context.Context, rootID string, opts ports.ListOpts) (ports.Page[Assignment], error) {
	return r.List(ctx, cloneFilterWith(opts, "root_id", rootID))
}

// Put inserts or updates an assignment owned by the context account.
func (r *AssignmentRepo) Put(ctx context.Context, item Assignment) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareAssignment(item, accountID)
	if err != nil {
		return err
	}
	res := r.store.db(ctx).Clauses(tenantConflictClause(
		"assignments",
		[]string{"id"},
		[]string{"root_id", "parent_id", "depth", "origin", "requester", "assignee", "brief", "mode", "status", "result", "deadline"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, "", "", "assignment_put_ok")
	return nil
}

// Delete removes one assignment owned by the context account.
func (r *AssignmentRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&Assignment{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 10. MemoryFileRepo (`memory_files`) ---

// MemoryFileRepo implements ports.MemoryFileRepo[MemoryFile] and
// ports.VersionedRepo[MemoryFile] keyed by MemoryFileKey(botID, path).
type MemoryFileRepo struct {
	store *Store
}

func (r *MemoryFileRepo) prepareFile(item MemoryFile, accountID string) (MemoryFile, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return MemoryFile{}, err
	}
	item.AccountID = acct
	item.BotID = trimChar(item.BotID)
	if err := validateCharLen("bot_id", item.BotID, true); err != nil {
		return MemoryFile{}, err
	}
	if strings.Contains(item.BotID, ":") {
		return MemoryFile{}, fmt.Errorf("%w: bot_id must not contain ':'", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(item.Path) == "" {
		return MemoryFile{}, fmt.Errorf("%w: path is required", ports.ErrInvalidInput)
	}
	if item.Rev <= 0 {
		item.Rev = 1
	}
	if item.UpdatedAt.IsZero() {
		item.UpdatedAt = r.store.now()
	} else {
		item.UpdatedAt = normalizeTime(item.UpdatedAt)
	}
	return item, nil
}

// Get fetches one memory file by composite key MemoryFileKey(botID, path).
func (r *MemoryFileRepo) Get(ctx context.Context, id string) (MemoryFile, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return MemoryFile{}, err
	}
	botID, path, err := ParseMemoryFileKey(id)
	if err != nil {
		return MemoryFile{}, err
	}
	return r.getFile(ctx, accountID, botID, path)
}

// GetFile fetches one memory file by explicit (botID, path).
func (r *MemoryFileRepo) GetFile(ctx context.Context, botID, path string) (MemoryFile, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return MemoryFile{}, err
	}
	return r.getFile(ctx, accountID, botID, path)
}

func (r *MemoryFileRepo) getFile(ctx context.Context, accountID, botID, path string) (MemoryFile, error) {
	if strings.TrimSpace(botID) == "" || strings.TrimSpace(path) == "" {
		return MemoryFile{}, ports.ErrNotFound
	}
	var row MemoryFile
	err := r.store.db(ctx).
		Where(`"bot_id" = ? AND "path" = ? AND "account_id" = ?`, botID, path, accountID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return MemoryFile{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of memory files owned by the context account.
// Supported filters: "bot_id", "path", "path_prefix".
func (r *MemoryFileRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[MemoryFile], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[MemoryFile]{}, err
	}
	after, err := decodeMemoryFileCursor(opts.Cursor)
	if err != nil {
		return ports.Page[MemoryFile]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.db(ctx).Model(&MemoryFile{}).Where(`"account_id" = ?`, accountID)
	if len(opts.Filter) > 0 {
		keys := make([]string, 0, len(opts.Filter))
		for k := range opts.Filter {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch k {
			case "bot_id":
				q = q.Where(`"bot_id" = ?`, opts.Filter[k])
			case "path":
				q = q.Where(`"path" = ?`, opts.Filter[k])
			case "path_prefix":
				q = q.Where(`"path" LIKE ? ESCAPE '\'`, escapeLikePrefix(opts.Filter[k]))
			default:
				return ports.Page[MemoryFile]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
			}
		}
	}
	if after.BotID != "" {
		q = q.Where(`("bot_id" > ?) OR ("bot_id" = ? AND "path" > ?)`, after.BotID, after.BotID, after.Path)
	}
	var rows []MemoryFile
	if err := q.Order(`"bot_id" ASC, "path" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[MemoryFile]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = encodeMemoryFileCursor(last.BotID, last.Path)
	}
	return ports.Page[MemoryFile]{Items: rows, NextCursor: next}, nil
}

// ListByBot lists memory files for botID under the context account.
func (r *MemoryFileRepo) ListByBot(ctx context.Context, botID string, opts ports.ListOpts) (ports.Page[MemoryFile], error) {
	return r.List(ctx, cloneFilterWith(opts, "bot_id", botID))
}

// Put inserts or updates a memory file owned by the context account.
func (r *MemoryFileRepo) Put(ctx context.Context, item MemoryFile) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareFile(item, accountID)
	if err != nil {
		return err
	}
	res := r.store.db(ctx).Clauses(tenantConflictClause(
		"memory_files",
		[]string{"bot_id", "path"},
		[]string{"content", "rev", "updated_at"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, row.BotID, "", "memory_file_put_ok")
	return nil
}

// PutIfVersion performs compare-and-swap creation (baseVersion == 0) or update
// (baseVersion > 0) guarded by memory_files.rev and account_id.
func (r *MemoryFileRepo) PutIfVersion(ctx context.Context, item MemoryFile, baseVersion int64) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: negative baseVersion", ports.ErrInvalidInput)
	}
	row, err := r.prepareFile(item, accountID)
	if err != nil {
		return err
	}

	db := r.store.db(ctx)
	if baseVersion == 0 {
		res := db.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "bot_id"}, {Name: "path"}},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return translateWriteErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		r.store.logOp(ctx, accountID, row.BotID, "", "memory_file_cas_create_ok")
		return nil
	}

	nextRev := row.Rev
	if nextRev <= baseVersion {
		nextRev = baseVersion + 1
	}
	res := db.Model(&MemoryFile{}).
		Where(`"bot_id" = ? AND "path" = ? AND "account_id" = ? AND "rev" = ?`, row.BotID, row.Path, accountID, baseVersion).
		Updates(map[string]any{
			"content":    row.Content,
			"rev":        nextRev,
			"updated_at": row.UpdatedAt,
		})
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	r.store.logOp(ctx, accountID, row.BotID, "", "memory_file_cas_update_ok")
	return nil
}

// Delete removes one memory file by composite key MemoryFileKey(botID, path).
func (r *MemoryFileRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	botID, path, err := ParseMemoryFileKey(id)
	if err != nil {
		return err
	}
	return r.deleteFile(ctx, accountID, botID, path)
}

// DeleteFile removes one memory file by explicit (botID, path).
func (r *MemoryFileRepo) DeleteFile(ctx context.Context, botID, path string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	return r.deleteFile(ctx, accountID, botID, path)
}

func (r *MemoryFileRepo) deleteFile(ctx context.Context, accountID, botID, path string) error {
	res := r.store.db(ctx).
		Where(`"bot_id" = ? AND "path" = ? AND "account_id" = ?`, botID, path, accountID).
		Delete(&MemoryFile{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, accountID, botID, "", "memory_file_delete_ok")
	return nil
}

// ForBot returns a single-bot scoped ports.VersionedRepo[MemoryFile] view where
// repository IDs are bare memory file paths (such as "MEMORY.md" or
// "memory/notes.md").
func (r *MemoryFileRepo) ForBot(botID string) *BotMemoryFileRepo {
	return &BotMemoryFileRepo{repo: r, botID: trimChar(botID)}
}

// BotMemoryFileRepo is a single-bot view over MemoryFileRepo implementing
// ports.VersionedRepo[MemoryFile] keyed directly by MemoryFile.Path.
type BotMemoryFileRepo struct {
	repo  *MemoryFileRepo
	botID string
}

func (b *BotMemoryFileRepo) Get(ctx context.Context, path string) (MemoryFile, error) {
	return b.repo.GetFile(ctx, b.botID, path)
}

func (b *BotMemoryFileRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[MemoryFile], error) {
	return b.repo.ListByBot(ctx, b.botID, opts)
}

func (b *BotMemoryFileRepo) Put(ctx context.Context, item MemoryFile) error {
	item.BotID = b.botID
	return b.repo.Put(ctx, item)
}

func (b *BotMemoryFileRepo) PutIfVersion(ctx context.Context, item MemoryFile, baseVersion int64) error {
	item.BotID = b.botID
	return b.repo.PutIfVersion(ctx, item, baseVersion)
}

func (b *BotMemoryFileRepo) Delete(ctx context.Context, path string) error {
	return b.repo.DeleteFile(ctx, b.botID, path)
}

// --- 11. MemoryJournalRepo (`memory_journal`) ---

// MemoryJournalRepo implements ports.MemoryJournalRepo[MemoryJournal].
type MemoryJournalRepo struct {
	store *Store
}

var memoryJournalAllowedFilters = map[string]string{
	"bot_id": "bot_id",
	"path":   "path",
	"run_id": "run_id",
	"actor":  "actor",
}

func (r *MemoryJournalRepo) prepareJournal(item MemoryJournal, accountID string) (MemoryJournal, error) {
	acct, err := resolveAccountField(item.AccountID, accountID)
	if err != nil {
		return MemoryJournal{}, err
	}
	item.AccountID = acct
	item.ID = trimChar(item.ID)
	if item.ID == "" {
		item.ID = r.store.newULID()
	}
	item.BotID = trimChar(item.BotID)
	item.RunID = normalizeOptionalIDPtr(item.RunID)
	if err := validateCharLen("id", item.ID, true); err != nil {
		return MemoryJournal{}, err
	}
	if err := validateCharLen("bot_id", item.BotID, true); err != nil {
		return MemoryJournal{}, err
	}
	if err := validateCharPtrLen("run_id", item.RunID); err != nil {
		return MemoryJournal{}, err
	}
	if strings.TrimSpace(item.Path) == "" {
		return MemoryJournal{}, fmt.Errorf("%w: path is required", ports.ErrInvalidInput)
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.now()
	} else {
		item.CreatedAt = normalizeTime(item.CreatedAt)
	}
	return item, nil
}

// Get fetches one memory journal entry owned by the context account.
func (r *MemoryJournalRepo) Get(ctx context.Context, id string) (MemoryJournal, error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return MemoryJournal{}, err
	}
	if strings.TrimSpace(id) == "" {
		return MemoryJournal{}, ports.ErrNotFound
	}
	var row MemoryJournal
	err = r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return MemoryJournal{}, ports.ErrNotFound
	}
	return row, err
}

// List returns a paginated slice of memory journal entries owned by the context account.
func (r *MemoryJournalRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[MemoryJournal], error) {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[MemoryJournal]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[MemoryJournal]{}, err
	}
	limit := opts.NormalizeLimit()

	q, err := applyAllowedFilters(
		r.store.db(ctx).Model(&MemoryJournal{}).Where(`"account_id" = ?`, accountID),
		opts.Filter,
		memoryJournalAllowedFilters,
	)
	if err != nil {
		return ports.Page[MemoryJournal]{}, err
	}
	if afterID != "" {
		q = q.Where(`"id" > ?`, afterID)
	}
	var rows []MemoryJournal
	if err := q.Order(`"id" ASC`).Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[MemoryJournal]{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[MemoryJournal]{Items: rows, NextCursor: next}, nil
}

// ListByBotPath lists journal entries for (botID, path) under the context account.
func (r *MemoryJournalRepo) ListByBotPath(ctx context.Context, botID, path string, opts ports.ListOpts) (ports.Page[MemoryJournal], error) {
	merged := cloneFilterWith(opts, "bot_id", botID)
	merged.Filter["path"] = path
	return r.List(ctx, merged)
}

// Put inserts or updates a memory journal entry owned by the context account.
func (r *MemoryJournalRepo) Put(ctx context.Context, item MemoryJournal) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	row, err := r.prepareJournal(item, accountID)
	if err != nil {
		return err
	}
	res := r.store.db(ctx).Clauses(tenantConflictClause(
		"memory_journal",
		[]string{"id"},
		[]string{"bot_id", "path", "before", "after", "run_id", "actor"},
	)).Create(&row)
	if res.Error != nil {
		return translateWriteErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	runID := ""
	if row.RunID != nil {
		runID = *row.RunID
	}
	r.store.logOp(ctx, accountID, row.BotID, runID, "memory_journal_put_ok")
	return nil
}

// Delete removes one memory journal entry owned by the context account.
func (r *MemoryJournalRepo) Delete(ctx context.Context, id string) error {
	accountID, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" {
		return ports.ErrNotFound
	}
	res := r.store.db(ctx).Where(`"id" = ? AND "account_id" = ?`, id, accountID).Delete(&MemoryJournal{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func cloneFilterWith(opts ports.ListOpts, key, val string) ports.ListOpts {
	out := opts
	f := make(map[string]string, len(opts.Filter)+1)
	for k, v := range opts.Filter {
		f[k] = v
	}
	f[key] = val
	out.Filter = f
	return out
}
