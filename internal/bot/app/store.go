package app

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	sqlite "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type txContextKey struct{}

var memoryDBSeq atomic.Uint64

// sqliteConnector wraps modernc.org/sqlite so every newly opened connection
// (including replacements after context cancellation or pool eviction) applies
// per-connection PRAGMAs before executing any query.
type sqliteConnector struct {
	drv     driver.Driver
	dsn     string
	pragmas []string
}

func (c *sqliteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		_ = conn.Close()
		return nil, errors.New("hugod: sqlite driver connection does not implement ExecerContext")
	}
	for _, stmt := range c.pragmas {
		if _, err := execer.ExecContext(ctx, stmt, nil); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("hugod: sqlite %s: %w", stmt, err)
		}
	}
	return conn, nil
}

func (c *sqliteConnector) Driver() driver.Driver { return c.drv }

// SQLiteStore owns hugod's local SQLite connection, migration runner, and
// ports.Tx implementation over the embedded db/migrations/bot/*.sql schema.
type SQLiteStore struct {
	db        *sql.DB
	keepalive driver.Conn
	runner    *migrate.Runner
	dsn       string
}

var _ ports.Tx = (*SQLiteStore)(nil)

// OpenSQLiteStore opens a pure-Go SQLite database at dsn, configures per-connection
// foreign_keys + busy_timeout (+ WAL for file databases) via a custom driver.Connector,
// and applies embedded bot migrations via internal/store/migrate. Refuses to open if
// the database schema version is newer than this build (migrate.ErrSchemaNewer).
func OpenSQLiteStore(ctx context.Context, dsn string, logger *slog.Logger) (*SQLiteStore, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return nil, errors.New("hugod: sqlite dsn must not be empty")
	}
	mem := isMemorySQLite(trimmed)
	effectiveDSN := trimmed
	if strings.EqualFold(trimmed, ":memory:") {
		// Pin a unique shared-cache memory URI so pool connection replacement
		// after context cancellation never discards the schema or data while
		// keeping concurrent in-memory stores isolated from one another.
		seq := memoryDBSeq.Add(1)
		effectiveDSN = fmt.Sprintf("file:hugod_mem_%d_%d?mode=memory&cache=shared", os.Getpid(), seq)
	} else if !mem && !strings.HasPrefix(trimmed, "file:") {
		if dir := filepath.Dir(trimmed); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, fmt.Errorf("hugod: create sqlite directory %q: %w", dir, err)
			}
		}
	}

	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	}
	if !mem {
		pragmas = append(pragmas, "PRAGMA journal_mode = WAL")
	}

	connector := &sqliteConnector{
		drv:     &sqlite.Driver{},
		dsn:     effectiveDSN,
		pragmas: pragmas,
	}
	var keepalive driver.Conn
	if strings.EqualFold(trimmed, ":memory:") {
		// Hold one idle handle on the shared-cache memory DB so pool connection
		// replacement never drops the refcount to zero and discards the schema.
		var err error
		keepalive, err = connector.Connect(ctx)
		if err != nil {
			return nil, fmt.Errorf("hugod: open memory sqlite keepalive: %w", err)
		}
	}

	sqlDB := sql.OpenDB(connector)
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxIdleTime(0)
	sqlDB.SetConnMaxLifetime(0)

	closeAll := func() {
		_ = sqlDB.Close()
		if keepalive != nil {
			_ = keepalive.Close()
		}
	}

	if err := sqlDB.PingContext(ctx); err != nil {
		closeAll()
		return nil, fmt.Errorf("hugod: ping sqlite store: %w", err)
	}

	var opts []migrate.Option
	opts = append(opts, migrate.WithServiceName(ServiceName))
	if logger != nil {
		opts = append(opts, migrate.WithLogger(logger))
	}

	runner, err := migrate.NewBot(sqlDB, opts...)
	if err != nil {
		closeAll()
		return nil, fmt.Errorf("hugod: init bot migrator: %w", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		closeAll()
		return nil, err
	}

	return &SQLiteStore{
		db:        sqlDB,
		keepalive: keepalive,
		runner:    runner,
		dsn:       trimmed,
	}, nil
}

// DB returns the underlying *sql.DB handle.
func (s *SQLiteStore) DB() *sql.DB { return s.db }

// Ping verifies database connectivity.
func (s *SQLiteStore) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return errors.New("hugod: sqlite store is closed")
	}
	return s.db.PingContext(ctx)
}

// SchemaVersion returns the highest applied bot schema migration version.
func (s *SQLiteStore) SchemaVersion(ctx context.Context) (int64, error) {
	if s == nil || s.runner == nil {
		return 0, errors.New("hugod: sqlite store is closed")
	}
	return s.runner.CurrentVersion(ctx)
}

// Close closes the underlying SQLite connection.
func (s *SQLiteStore) Close() error {
	if s == nil {
		return nil
	}
	var err error
	if s.db != nil {
		err = s.db.Close()
	}
	if s.keepalive != nil {
		if kerr := s.keepalive.Close(); err == nil {
			err = kerr
		}
		s.keepalive = nil
	}
	return err
}

// InTx executes fn inside an atomic SQLite transaction, propagating the active
// *sql.Tx on ctx so all SQLite repositories participate atomically. Panics and
// returned errors roll back the transaction.
func (s *SQLiteStore) InTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	// Reuse enclosing transaction if already inside InTx.
	if existing, ok := ctx.Value(txContextKey{}).(*sql.Tx); ok && existing != nil {
		return fn(ctx)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("hugod: begin sqlite tx: %w", err)
	}
	defer func() {
		if rec := recover(); rec != nil {
			_ = tx.Rollback()
			panic(rec)
		}
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	txCtx := context.WithValue(ctx, txContextKey{}, tx)
	if err = fn(txCtx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("hugod: commit sqlite tx: %w", err)
	}
	return nil
}

// Repos returns the full bundle of SQLite-backed bot repositories implementing
// pkg/ports interfaces over s.
func (s *SQLiteStore) Repos() Repos {
	return Repos{
		Bots:          &SQLiteBotRepo{db: s.db},
		Conversations: &SQLiteConversationRepo{db: s.db},
		Messages:      &SQLiteMessageRepo{db: s.db},
		Runs:          &SQLiteRunRepo{db: s.db},
		Devices:       &SQLiteDeviceRepo{db: s.db},
		AuditEvents:   &SQLiteAuditEventRepo{db: s.db},
	}
}

type sqlQuerier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func querierFromContext(ctx context.Context, db *sql.DB) sqlQuerier {
	if ctx != nil {
		if tx, ok := ctx.Value(txContextKey{}).(*sql.Tx); ok && tx != nil {
			return tx
		}
	}
	return db
}

func isMemorySQLite(dsn string) bool {
	low := strings.ToLower(strings.TrimSpace(dsn))
	return low == ":memory:" || strings.Contains(low, "mode=memory")
}

func encodeCursor(id string) string {
	if id == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("%w: malformed cursor", ports.ErrInvalidInput)
	}
	return string(b), nil
}

func formatDBTime(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func parseDBTime(raw any) time.Time {
	switch v := raw.(type) {
	case time.Time:
		return v.UTC()
	case string:
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05.999999999-07:00",
			"2006-01-02 15:04:05",
		} {
			if t, err := time.Parse(layout, v); err == nil {
				return t.UTC()
			}
		}
	case []byte:
		return parseDBTime(string(v))
	}
	return time.Time{}
}

func nullableString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func nullableTime(t *time.Time) sql.NullString {
	if t == nil || t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: t.UTC().Format(time.RFC3339Nano), Valid: true}
}

func parseNullableTime(ns sql.NullString) *time.Time {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return nil
	}
	t := parseDBTime(ns.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

// Repos aggregates hugod's tenant-scoped repository ports.
type Repos struct {
	Bots          ports.BotRepo[BotRecord]
	Conversations ports.ConversationRepo[ConversationRecord]
	Messages      ports.MessageRepo[MessageRecord]
	Runs          ports.RunRepo[RunRecord]
	Devices       ports.DeviceRepo[DeviceRecord]
	AuditEvents   ports.AuditEventRepo[AuditEventRecord]
}

// BotRecord mirrors a row of the SQLite `bots` table (0001_bot.sql).
type BotRecord struct {
	ID           string
	AccountID    string
	Name         string
	Avatar       string
	Instructions string
	ModelsJSON   string
	ComputerID   string
	Placement    string
	ApprovalMode string
	MemoryOn     bool
	Version      int64
	DeletedAt    *time.Time
	CreatedAt    time.Time
}

// ConversationRecord mirrors a row of the SQLite `conversations` table.
type ConversationRecord struct {
	ID        string
	AccountID string
	BotID     string
	ChannelID string
	Kind      string
	Title     string
	ParentID  string
	CreatedAt time.Time
}

// MessageRecord mirrors a row of the SQLite `messages` table.
type MessageRecord struct {
	ID             string
	AccountID      string
	ConversationID string
	Role           string
	BlocksJSON     string
	RunID          string
	CreatedAt      time.Time
}

// RunRecord mirrors a row of the SQLite `runs` table.
type RunRecord struct {
	ID             string
	AccountID      string
	BotID          string
	ConversationID string
	Origin         string
	ParentRun      string
	Status         string
	Fence          int64
	UsageJSON      string
	StartedAt      time.Time
	EndedAt        *time.Time
}

// DeviceRecord mirrors a row of the SQLite `devices` table.
type DeviceRecord struct {
	ID         string
	AccountID  string
	Name       string
	Kind       string
	PublicKey  []byte
	Version    string
	LastSeenAt *time.Time
	RevokedAt  *time.Time
	CreatedAt  time.Time
}

// AuditEventRecord mirrors a row of the SQLite `audit_events` table.
type AuditEventRecord struct {
	ID        string
	AccountID string
	At        time.Time
	Actor     string
	BotID     string
	RunID     string
	Action    string
	Kind      string
	Target    string
	RuleID    string
	Outcome   string
	HashPrev  string
	Hash      string
}

// SQLiteBotRepo implements ports.BotRepo[BotRecord] over SQLite `bots`.
type SQLiteBotRepo struct{ db *sql.DB }

var _ ports.BotRepo[BotRecord] = (*SQLiteBotRepo)(nil)

func (r *SQLiteBotRepo) Get(ctx context.Context, id string) (BotRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return BotRecord{}, err
	}
	q := querierFromContext(ctx, r.db)
	var (
		rec       BotRecord
		avatar    sql.NullString
		compID    sql.NullString
		deletedAt sql.NullString
		createdAt any
	)
	err = q.QueryRowContext(ctx, `
		SELECT id, account_id, name, avatar, instructions, models, computer_id,
		       placement, approval_mode, memory_on, version, deleted_at, created_at
		FROM bots
		WHERE id = ?1 AND account_id = ?2 AND deleted_at IS NULL
	`, id, acct).Scan(
		&rec.ID, &rec.AccountID, &rec.Name, &avatar, &rec.Instructions, &rec.ModelsJSON,
		&compID, &rec.Placement, &rec.ApprovalMode, &rec.MemoryOn, &rec.Version, &deletedAt, &createdAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return BotRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return BotRecord{}, fmt.Errorf("sqlite bots get: %w", err)
	}
	rec.Avatar = avatar.String
	rec.ComputerID = compID.String
	rec.DeletedAt = parseNullableTime(deletedAt)
	rec.CreatedAt = parseDBTime(createdAt)
	return rec, nil
}

func (r *SQLiteBotRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[BotRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[BotRecord]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[BotRecord]{}, err
	}
	limit := opts.NormalizeLimit()
	q := querierFromContext(ctx, r.db)
	rows, err := q.QueryContext(ctx, `
		SELECT id, account_id, name, avatar, instructions, models, computer_id,
		       placement, approval_mode, memory_on, version, deleted_at, created_at
		FROM bots
		WHERE account_id = ?1 AND deleted_at IS NULL AND (?2 = '' OR id > ?2)
		ORDER BY id ASC
		LIMIT ?3
	`, acct, cursorID, limit+1)
	if err != nil {
		return ports.Page[BotRecord]{}, fmt.Errorf("sqlite bots list: %w", err)
	}
	defer rows.Close()

	var items []BotRecord
	for rows.Next() {
		var (
			rec       BotRecord
			avatar    sql.NullString
			compID    sql.NullString
			deletedAt sql.NullString
			createdAt any
		)
		if err := rows.Scan(
			&rec.ID, &rec.AccountID, &rec.Name, &avatar, &rec.Instructions, &rec.ModelsJSON,
			&compID, &rec.Placement, &rec.ApprovalMode, &rec.MemoryOn, &rec.Version, &deletedAt, &createdAt,
		); err != nil {
			return ports.Page[BotRecord]{}, fmt.Errorf("sqlite bots scan: %w", err)
		}
		rec.Avatar = avatar.String
		rec.ComputerID = compID.String
		rec.DeletedAt = parseNullableTime(deletedAt)
		rec.CreatedAt = parseDBTime(createdAt)
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ports.Page[BotRecord]{}, fmt.Errorf("sqlite bots rows: %w", err)
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[BotRecord]{Items: items, NextCursor: next}, nil
}

func (r *SQLiteBotRepo) Put(ctx context.Context, item BotRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: bot id required", ports.ErrInvalidInput)
	}
	if item.ModelsJSON == "" {
		item.ModelsJSON = "{}"
	}
	if item.Placement == "" {
		item.Placement = "local"
	}
	if item.ApprovalMode == "" {
		item.ApprovalMode = "default"
	}
	if item.Version <= 0 {
		item.Version = 1
	}
	q := querierFromContext(ctx, r.db)
	// Enforce tenant ownership if ID already exists for another account.
	var existingAcct string
	checkErr := q.QueryRowContext(ctx, `SELECT account_id FROM bots WHERE id = ?1`, item.ID).Scan(&existingAcct)
	if checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) {
		return fmt.Errorf("sqlite bots put check: %w", checkErr)
	}
	if checkErr == nil && existingAcct != acct {
		return ports.ErrConflict
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO bots (
			id, account_id, name, avatar, instructions, models, computer_id,
			placement, approval_mode, memory_on, version, deleted_at, created_at
		) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			avatar = excluded.avatar,
			instructions = excluded.instructions,
			models = excluded.models,
			computer_id = excluded.computer_id,
			placement = excluded.placement,
			approval_mode = excluded.approval_mode,
			memory_on = excluded.memory_on,
			version = excluded.version,
			deleted_at = excluded.deleted_at
		WHERE bots.account_id = excluded.account_id
	`, item.ID, acct, item.Name, nullableString(item.Avatar), item.Instructions, item.ModelsJSON,
		nullableString(item.ComputerID), item.Placement, item.ApprovalMode, item.MemoryOn,
		item.Version, nullableTime(item.DeletedAt), formatDBTime(item.CreatedAt))
	if err != nil {
		return fmt.Errorf("sqlite bots put: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	return nil
}

func (r *SQLiteBotRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	q := querierFromContext(ctx, r.db)
	res, err := q.ExecContext(ctx, `
		UPDATE bots
		SET deleted_at = ?1
		WHERE id = ?2 AND account_id = ?3 AND deleted_at IS NULL
	`, formatDBTime(time.Now().UTC()), id, acct)
	if err != nil {
		return fmt.Errorf("sqlite bots delete: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// SQLiteConversationRepo implements ports.ConversationRepo[ConversationRecord].
type SQLiteConversationRepo struct{ db *sql.DB }

var _ ports.ConversationRepo[ConversationRecord] = (*SQLiteConversationRepo)(nil)

func (r *SQLiteConversationRepo) Get(ctx context.Context, id string) (ConversationRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ConversationRecord{}, err
	}
	q := querierFromContext(ctx, r.db)
	var (
		rec       ConversationRecord
		botID     sql.NullString
		chanID    sql.NullString
		title     sql.NullString
		parentID  sql.NullString
		createdAt any
	)
	err = q.QueryRowContext(ctx, `
		SELECT id, account_id, bot_id, channel_id, kind, title, parent_id, created_at
		FROM conversations
		WHERE id = ?1 AND account_id = ?2
	`, id, acct).Scan(&rec.ID, &rec.AccountID, &botID, &chanID, &rec.Kind, &title, &parentID, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ConversationRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return ConversationRecord{}, fmt.Errorf("sqlite conversations get: %w", err)
	}
	rec.BotID = botID.String
	rec.ChannelID = chanID.String
	rec.Title = title.String
	rec.ParentID = parentID.String
	rec.CreatedAt = parseDBTime(createdAt)
	return rec, nil
}

func (r *SQLiteConversationRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ConversationRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[ConversationRecord]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ConversationRecord]{}, err
	}
	limit := opts.NormalizeLimit()
	botFilter := ""
	if opts.Filter != nil {
		botFilter = opts.Filter["bot_id"]
	}
	q := querierFromContext(ctx, r.db)
	rows, err := q.QueryContext(ctx, `
		SELECT id, account_id, bot_id, channel_id, kind, title, parent_id, created_at
		FROM conversations
		WHERE account_id = ?1
		  AND (?2 = '' OR bot_id = ?2)
		  AND (?3 = '' OR id > ?3)
		ORDER BY id ASC
		LIMIT ?4
	`, acct, botFilter, cursorID, limit+1)
	if err != nil {
		return ports.Page[ConversationRecord]{}, fmt.Errorf("sqlite conversations list: %w", err)
	}
	defer rows.Close()

	var items []ConversationRecord
	for rows.Next() {
		var (
			rec       ConversationRecord
			botID     sql.NullString
			chanID    sql.NullString
			title     sql.NullString
			parentID  sql.NullString
			createdAt any
		)
		if err := rows.Scan(&rec.ID, &rec.AccountID, &botID, &chanID, &rec.Kind, &title, &parentID, &createdAt); err != nil {
			return ports.Page[ConversationRecord]{}, fmt.Errorf("sqlite conversations scan: %w", err)
		}
		rec.BotID = botID.String
		rec.ChannelID = chanID.String
		rec.Title = title.String
		rec.ParentID = parentID.String
		rec.CreatedAt = parseDBTime(createdAt)
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ports.Page[ConversationRecord]{}, fmt.Errorf("sqlite conversations rows: %w", err)
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[ConversationRecord]{Items: items, NextCursor: next}, nil
}

func (r *SQLiteConversationRepo) Put(ctx context.Context, item ConversationRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: conversation id required", ports.ErrInvalidInput)
	}
	if item.Kind == "" {
		item.Kind = "direct"
	}
	q := querierFromContext(ctx, r.db)
	var existingAcct string
	checkErr := q.QueryRowContext(ctx, `SELECT account_id FROM conversations WHERE id = ?1`, item.ID).Scan(&existingAcct)
	if checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) {
		return fmt.Errorf("sqlite conversations put check: %w", checkErr)
	}
	if checkErr == nil && existingAcct != acct {
		return ports.ErrConflict
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO conversations (id, account_id, bot_id, channel_id, kind, title, parent_id, created_at)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)
		ON CONFLICT(id) DO UPDATE SET
			bot_id = excluded.bot_id,
			channel_id = excluded.channel_id,
			kind = excluded.kind,
			title = excluded.title,
			parent_id = excluded.parent_id
		WHERE conversations.account_id = excluded.account_id
	`, item.ID, acct, nullableString(item.BotID), nullableString(item.ChannelID),
		item.Kind, nullableString(item.Title), nullableString(item.ParentID), formatDBTime(item.CreatedAt))
	if err != nil {
		return fmt.Errorf("sqlite conversations put: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	return nil
}

func (r *SQLiteConversationRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	q := querierFromContext(ctx, r.db)
	res, err := q.ExecContext(ctx, `DELETE FROM conversations WHERE id = ?1 AND account_id = ?2`, id, acct)
	if err != nil {
		return fmt.Errorf("sqlite conversations delete: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// SQLiteMessageRepo implements ports.MessageRepo[MessageRecord].
type SQLiteMessageRepo struct{ db *sql.DB }

var _ ports.MessageRepo[MessageRecord] = (*SQLiteMessageRepo)(nil)

func (r *SQLiteMessageRepo) Get(ctx context.Context, id string) (MessageRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return MessageRecord{}, err
	}
	q := querierFromContext(ctx, r.db)
	var (
		rec       MessageRecord
		runID     sql.NullString
		createdAt any
	)
	err = q.QueryRowContext(ctx, `
		SELECT id, account_id, conversation_id, role, blocks, run_id, created_at
		FROM messages
		WHERE id = ?1 AND account_id = ?2
	`, id, acct).Scan(&rec.ID, &rec.AccountID, &rec.ConversationID, &rec.Role, &rec.BlocksJSON, &runID, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return MessageRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return MessageRecord{}, fmt.Errorf("sqlite messages get: %w", err)
	}
	rec.RunID = runID.String
	rec.CreatedAt = parseDBTime(createdAt)
	return rec, nil
}

func (r *SQLiteMessageRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[MessageRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[MessageRecord]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[MessageRecord]{}, err
	}
	limit := opts.NormalizeLimit()
	convFilter := ""
	if opts.Filter != nil {
		convFilter = opts.Filter["conversation_id"]
	}
	q := querierFromContext(ctx, r.db)
	rows, err := q.QueryContext(ctx, `
		SELECT id, account_id, conversation_id, role, blocks, run_id, created_at
		FROM messages
		WHERE account_id = ?1
		  AND (?2 = '' OR conversation_id = ?2)
		  AND (?3 = '' OR id > ?3)
		ORDER BY id ASC
		LIMIT ?4
	`, acct, convFilter, cursorID, limit+1)
	if err != nil {
		return ports.Page[MessageRecord]{}, fmt.Errorf("sqlite messages list: %w", err)
	}
	defer rows.Close()

	var items []MessageRecord
	for rows.Next() {
		var (
			rec       MessageRecord
			runID     sql.NullString
			createdAt any
		)
		if err := rows.Scan(&rec.ID, &rec.AccountID, &rec.ConversationID, &rec.Role, &rec.BlocksJSON, &runID, &createdAt); err != nil {
			return ports.Page[MessageRecord]{}, fmt.Errorf("sqlite messages scan: %w", err)
		}
		rec.RunID = runID.String
		rec.CreatedAt = parseDBTime(createdAt)
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ports.Page[MessageRecord]{}, fmt.Errorf("sqlite messages rows: %w", err)
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[MessageRecord]{Items: items, NextCursor: next}, nil
}

func (r *SQLiteMessageRepo) Put(ctx context.Context, item MessageRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: message id required", ports.ErrInvalidInput)
	}
	if item.BlocksJSON == "" {
		item.BlocksJSON = "[]"
	}
	q := querierFromContext(ctx, r.db)
	var existingAcct string
	checkErr := q.QueryRowContext(ctx, `SELECT account_id FROM messages WHERE id = ?1`, item.ID).Scan(&existingAcct)
	if checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) {
		return fmt.Errorf("sqlite messages put check: %w", checkErr)
	}
	if checkErr == nil && existingAcct != acct {
		return ports.ErrConflict
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO messages (id, account_id, conversation_id, role, blocks, run_id, created_at)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)
		ON CONFLICT(id) DO UPDATE SET
			role = excluded.role,
			blocks = excluded.blocks,
			run_id = excluded.run_id
		WHERE messages.account_id = excluded.account_id
	`, item.ID, acct, item.ConversationID, item.Role, item.BlocksJSON, nullableString(item.RunID), formatDBTime(item.CreatedAt))
	if err != nil {
		return fmt.Errorf("sqlite messages put: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	return nil
}

func (r *SQLiteMessageRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	q := querierFromContext(ctx, r.db)
	res, err := q.ExecContext(ctx, `DELETE FROM messages WHERE id = ?1 AND account_id = ?2`, id, acct)
	if err != nil {
		return fmt.Errorf("sqlite messages delete: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// SQLiteRunRepo implements ports.RunRepo[RunRecord].
type SQLiteRunRepo struct{ db *sql.DB }

var _ ports.RunRepo[RunRecord] = (*SQLiteRunRepo)(nil)

func (r *SQLiteRunRepo) Get(ctx context.Context, id string) (RunRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return RunRecord{}, err
	}
	q := querierFromContext(ctx, r.db)
	var (
		rec       RunRecord
		parentRun sql.NullString
		usage     sql.NullString
		startedAt any
		endedAt   sql.NullString
	)
	err = q.QueryRowContext(ctx, `
		SELECT id, account_id, bot_id, conversation_id, origin, parent_run,
		       status, fence, usage, started_at, ended_at
		FROM runs
		WHERE id = ?1 AND account_id = ?2
	`, id, acct).Scan(
		&rec.ID, &rec.AccountID, &rec.BotID, &rec.ConversationID, &rec.Origin,
		&parentRun, &rec.Status, &rec.Fence, &usage, &startedAt, &endedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return RunRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return RunRecord{}, fmt.Errorf("sqlite runs get: %w", err)
	}
	rec.ParentRun = parentRun.String
	rec.UsageJSON = usage.String
	rec.StartedAt = parseDBTime(startedAt)
	rec.EndedAt = parseNullableTime(endedAt)
	return rec, nil
}

func (r *SQLiteRunRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RunRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[RunRecord]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RunRecord]{}, err
	}
	limit := opts.NormalizeLimit()
	statusFilter := ""
	if opts.Filter != nil {
		statusFilter = opts.Filter["status"]
	}
	q := querierFromContext(ctx, r.db)
	rows, err := q.QueryContext(ctx, `
		SELECT id, account_id, bot_id, conversation_id, origin, parent_run,
		       status, fence, usage, started_at, ended_at
		FROM runs
		WHERE account_id = ?1
		  AND (?2 = '' OR status = ?2)
		  AND (?3 = '' OR id > ?3)
		ORDER BY id ASC
		LIMIT ?4
	`, acct, statusFilter, cursorID, limit+1)
	if err != nil {
		return ports.Page[RunRecord]{}, fmt.Errorf("sqlite runs list: %w", err)
	}
	defer rows.Close()

	var items []RunRecord
	for rows.Next() {
		var (
			rec       RunRecord
			parentRun sql.NullString
			usage     sql.NullString
			startedAt any
			endedAt   sql.NullString
		)
		if err := rows.Scan(
			&rec.ID, &rec.AccountID, &rec.BotID, &rec.ConversationID, &rec.Origin,
			&parentRun, &rec.Status, &rec.Fence, &usage, &startedAt, &endedAt,
		); err != nil {
			return ports.Page[RunRecord]{}, fmt.Errorf("sqlite runs scan: %w", err)
		}
		rec.ParentRun = parentRun.String
		rec.UsageJSON = usage.String
		rec.StartedAt = parseDBTime(startedAt)
		rec.EndedAt = parseNullableTime(endedAt)
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ports.Page[RunRecord]{}, fmt.Errorf("sqlite runs rows: %w", err)
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[RunRecord]{Items: items, NextCursor: next}, nil
}

func (r *SQLiteRunRepo) Put(ctx context.Context, item RunRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: run id required", ports.ErrInvalidInput)
	}
	if item.Origin == "" {
		item.Origin = "user"
	}
	if item.Status == "" {
		item.Status = "queued"
	}
	q := querierFromContext(ctx, r.db)
	var existingAcct string
	checkErr := q.QueryRowContext(ctx, `SELECT account_id FROM runs WHERE id = ?1`, item.ID).Scan(&existingAcct)
	if checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) {
		return fmt.Errorf("sqlite runs put check: %w", checkErr)
	}
	if checkErr == nil && existingAcct != acct {
		return ports.ErrConflict
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO runs (
			id, account_id, bot_id, conversation_id, origin, parent_run,
			status, fence, usage, started_at, ended_at
		) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11)
		ON CONFLICT(id) DO UPDATE SET
			status = excluded.status,
			fence = excluded.fence,
			usage = excluded.usage,
			ended_at = excluded.ended_at
		WHERE runs.account_id = excluded.account_id
	`, item.ID, acct, item.BotID, item.ConversationID, item.Origin, nullableString(item.ParentRun),
		item.Status, item.Fence, nullableString(item.UsageJSON), formatDBTime(item.StartedAt), nullableTime(item.EndedAt))
	if err != nil {
		return fmt.Errorf("sqlite runs put: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	return nil
}

func (r *SQLiteRunRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	q := querierFromContext(ctx, r.db)
	res, err := q.ExecContext(ctx, `DELETE FROM runs WHERE id = ?1 AND account_id = ?2`, id, acct)
	if err != nil {
		return fmt.Errorf("sqlite runs delete: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// SQLiteDeviceRepo implements ports.DeviceRepo[DeviceRecord].
type SQLiteDeviceRepo struct{ db *sql.DB }

var _ ports.DeviceRepo[DeviceRecord] = (*SQLiteDeviceRepo)(nil)

func (r *SQLiteDeviceRepo) Get(ctx context.Context, id string) (DeviceRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return DeviceRecord{}, err
	}
	q := querierFromContext(ctx, r.db)
	var (
		rec       DeviceRecord
		ver       sql.NullString
		lastSeen  sql.NullString
		revokedAt sql.NullString
		createdAt any
	)
	err = q.QueryRowContext(ctx, `
		SELECT id, account_id, name, kind, public_key, version, last_seen_at, revoked_at, created_at
		FROM devices
		WHERE id = ?1 AND account_id = ?2
	`, id, acct).Scan(
		&rec.ID, &rec.AccountID, &rec.Name, &rec.Kind, &rec.PublicKey,
		&ver, &lastSeen, &revokedAt, &createdAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return DeviceRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return DeviceRecord{}, fmt.Errorf("sqlite devices get: %w", err)
	}
	rec.Version = ver.String
	rec.LastSeenAt = parseNullableTime(lastSeen)
	rec.RevokedAt = parseNullableTime(revokedAt)
	rec.CreatedAt = parseDBTime(createdAt)
	return rec, nil
}

func (r *SQLiteDeviceRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[DeviceRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[DeviceRecord]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[DeviceRecord]{}, err
	}
	limit := opts.NormalizeLimit()
	q := querierFromContext(ctx, r.db)
	rows, err := q.QueryContext(ctx, `
		SELECT id, account_id, name, kind, public_key, version, last_seen_at, revoked_at, created_at
		FROM devices
		WHERE account_id = ?1 AND (?2 = '' OR id > ?2)
		ORDER BY id ASC
		LIMIT ?3
	`, acct, cursorID, limit+1)
	if err != nil {
		return ports.Page[DeviceRecord]{}, fmt.Errorf("sqlite devices list: %w", err)
	}
	defer rows.Close()

	var items []DeviceRecord
	for rows.Next() {
		var (
			rec       DeviceRecord
			ver       sql.NullString
			lastSeen  sql.NullString
			revokedAt sql.NullString
			createdAt any
		)
		if err := rows.Scan(
			&rec.ID, &rec.AccountID, &rec.Name, &rec.Kind, &rec.PublicKey,
			&ver, &lastSeen, &revokedAt, &createdAt,
		); err != nil {
			return ports.Page[DeviceRecord]{}, fmt.Errorf("sqlite devices scan: %w", err)
		}
		rec.Version = ver.String
		rec.LastSeenAt = parseNullableTime(lastSeen)
		rec.RevokedAt = parseNullableTime(revokedAt)
		rec.CreatedAt = parseDBTime(createdAt)
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ports.Page[DeviceRecord]{}, fmt.Errorf("sqlite devices rows: %w", err)
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[DeviceRecord]{Items: items, NextCursor: next}, nil
}

func (r *SQLiteDeviceRepo) Put(ctx context.Context, item DeviceRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: device id required", ports.ErrInvalidInput)
	}
	if item.Kind == "" {
		item.Kind = "desktop"
	}
	if item.PublicKey == nil {
		item.PublicKey = []byte{}
	}
	q := querierFromContext(ctx, r.db)
	var existingAcct string
	checkErr := q.QueryRowContext(ctx, `SELECT account_id FROM devices WHERE id = ?1`, item.ID).Scan(&existingAcct)
	if checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) {
		return fmt.Errorf("sqlite devices put check: %w", checkErr)
	}
	if checkErr == nil && existingAcct != acct {
		return ports.ErrConflict
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO devices (id, account_id, name, kind, public_key, version, last_seen_at, revoked_at, created_at)
		VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)
		ON CONFLICT(id) DO UPDATE SET
			name = excluded.name,
			kind = excluded.kind,
			public_key = excluded.public_key,
			version = excluded.version,
			last_seen_at = excluded.last_seen_at,
			revoked_at = excluded.revoked_at
		WHERE devices.account_id = excluded.account_id
	`, item.ID, acct, item.Name, item.Kind, item.PublicKey, nullableString(item.Version),
		nullableTime(item.LastSeenAt), nullableTime(item.RevokedAt), formatDBTime(item.CreatedAt))
	if err != nil {
		return fmt.Errorf("sqlite devices put: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	return nil
}

func (r *SQLiteDeviceRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	q := querierFromContext(ctx, r.db)
	res, err := q.ExecContext(ctx, `DELETE FROM devices WHERE id = ?1 AND account_id = ?2`, id, acct)
	if err != nil {
		return fmt.Errorf("sqlite devices delete: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// SQLiteAuditEventRepo implements ports.AuditEventRepo[AuditEventRecord].
type SQLiteAuditEventRepo struct{ db *sql.DB }

var _ ports.AuditEventRepo[AuditEventRecord] = (*SQLiteAuditEventRepo)(nil)

func (r *SQLiteAuditEventRepo) Get(ctx context.Context, id string) (AuditEventRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return AuditEventRecord{}, err
	}
	q := querierFromContext(ctx, r.db)
	var (
		rec    AuditEventRecord
		at     any
		botID  sql.NullString
		runID  sql.NullString
		kind   sql.NullString
		target sql.NullString
		ruleID sql.NullString
	)
	err = q.QueryRowContext(ctx, `
		SELECT id, account_id, at, actor, bot_id, run_id, action, kind, target, rule_id, outcome, hash_prev, hash
		FROM audit_events
		WHERE id = ?1 AND account_id = ?2
	`, id, acct).Scan(
		&rec.ID, &rec.AccountID, &at, &rec.Actor, &botID, &runID, &rec.Action,
		&kind, &target, &ruleID, &rec.Outcome, &rec.HashPrev, &rec.Hash,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return AuditEventRecord{}, ports.ErrNotFound
	}
	if err != nil {
		return AuditEventRecord{}, fmt.Errorf("sqlite audit_events get: %w", err)
	}
	rec.At = parseDBTime(at)
	rec.BotID = botID.String
	rec.RunID = runID.String
	rec.Kind = kind.String
	rec.Target = target.String
	rec.RuleID = ruleID.String
	return rec, nil
}

func (r *SQLiteAuditEventRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[AuditEventRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[AuditEventRecord]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[AuditEventRecord]{}, err
	}
	limit := opts.NormalizeLimit()
	q := querierFromContext(ctx, r.db)
	rows, err := q.QueryContext(ctx, `
		SELECT id, account_id, at, actor, bot_id, run_id, action, kind, target, rule_id, outcome, hash_prev, hash
		FROM audit_events
		WHERE account_id = ?1 AND (?2 = '' OR id > ?2)
		ORDER BY id ASC
		LIMIT ?3
	`, acct, cursorID, limit+1)
	if err != nil {
		return ports.Page[AuditEventRecord]{}, fmt.Errorf("sqlite audit_events list: %w", err)
	}
	defer rows.Close()

	var items []AuditEventRecord
	for rows.Next() {
		var (
			rec    AuditEventRecord
			at     any
			botID  sql.NullString
			runID  sql.NullString
			kind   sql.NullString
			target sql.NullString
			ruleID sql.NullString
		)
		if err := rows.Scan(
			&rec.ID, &rec.AccountID, &at, &rec.Actor, &botID, &runID, &rec.Action,
			&kind, &target, &ruleID, &rec.Outcome, &rec.HashPrev, &rec.Hash,
		); err != nil {
			return ports.Page[AuditEventRecord]{}, fmt.Errorf("sqlite audit_events scan: %w", err)
		}
		rec.At = parseDBTime(at)
		rec.BotID = botID.String
		rec.RunID = runID.String
		rec.Kind = kind.String
		rec.Target = target.String
		rec.RuleID = ruleID.String
		items = append(items, rec)
	}
	if err := rows.Err(); err != nil {
		return ports.Page[AuditEventRecord]{}, fmt.Errorf("sqlite audit_events rows: %w", err)
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		next = encodeCursor(items[limit-1].ID)
	}
	return ports.Page[AuditEventRecord]{Items: items, NextCursor: next}, nil
}

func (r *SQLiteAuditEventRepo) Put(ctx context.Context, item AuditEventRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		return fmt.Errorf("%w: audit event id required", ports.ErrInvalidInput)
	}
	q := querierFromContext(ctx, r.db)
	var existingAcct string
	checkErr := q.QueryRowContext(ctx, `SELECT account_id FROM audit_events WHERE id = ?1`, item.ID).Scan(&existingAcct)
	if checkErr != nil && !errors.Is(checkErr, sql.ErrNoRows) {
		return fmt.Errorf("sqlite audit_events put check: %w", checkErr)
	}
	if checkErr == nil && existingAcct != acct {
		return ports.ErrConflict
	}
	res, err := q.ExecContext(ctx, `
		INSERT INTO audit_events (
			id, account_id, at, actor, bot_id, run_id, action, kind, target, rule_id, outcome, hash_prev, hash
		) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13)
		ON CONFLICT(id) DO UPDATE SET
			outcome = excluded.outcome,
			hash_prev = excluded.hash_prev,
			hash = excluded.hash
		WHERE audit_events.account_id = excluded.account_id
	`, item.ID, acct, formatDBTime(item.At), item.Actor, nullableString(item.BotID),
		nullableString(item.RunID), item.Action, nullableString(item.Kind),
		nullableString(item.Target), nullableString(item.RuleID), item.Outcome,
		item.HashPrev, item.Hash)
	if err != nil {
		return fmt.Errorf("sqlite audit_events put: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ports.ErrConflict
	}
	return nil
}

func (r *SQLiteAuditEventRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	q := querierFromContext(ctx, r.db)
	res, err := q.ExecContext(ctx, `DELETE FROM audit_events WHERE id = ?1 AND account_id = ?2`, id, acct)
	if err != nil {
		return fmt.Errorf("sqlite audit_events delete: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ports.ErrNotFound
	}
	return nil
}
