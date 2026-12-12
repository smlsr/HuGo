package mcpskills

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	moderncsqlite "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for DB-MCP-SKILLS.
	LogEvent = "db.db_mcp_skills"

	sqliteErrPrimaryKey = 1555
	sqliteErrUnique     = 2067
	sqliteErrForeignKey = 787
	sqliteErrNotNull    = 1299
	sqliteErrCheck      = 275
)

// Repository registration names for app.App.Repos.
const (
	RepoNameMCPServers            = "mcp_servers"
	RepoNameMCPGatewayConnections = "mcp_gateway_connections"
	RepoNameSkills                = "skills"
	RepoNameSkillRevisions        = "skill_revisions"
	RepoNameTeachRecordings       = "teach_recordings"
	RepoNamePluginsInstalled      = "plugins_installed"
	RepoNamePublishers            = "publishers"
	RepoNamePublisherKeys         = "publisher_keys"
	RepoNameRegistryPlugins       = "registry_plugins"
	RepoNameRegistryVersions      = "registry_versions"
)

type txCtxKey struct{ store *Store }

// Option configures a Store created via Open, New, or NewFromGORM.
type Option func(*storeOptions)

type storeOptions struct {
	logger *slog.Logger
	clock  ports.Clock
}

// WithLogger injects the structured logger for db.db_mcp_skills events.
func WithLogger(l *slog.Logger) Option {
	return func(o *storeOptions) {
		o.logger = l
	}
}

// WithClock injects a controllable ports.Clock for default timestamps.
func WithClock(c ports.Clock) Option {
	return func(o *storeOptions) {
		o.clock = c
	}
}

// Store owns the GORM handle, ports.Tx coordinator, and all ten repositories
// for migration 0006_mcp_skills_plugins.
type Store struct {
	dialect   Dialect
	db        *gorm.DB
	sqlDB     *sql.DB
	keepalive driver.Conn
	ownsDB    bool
	logger    *slog.Logger
	clock     ports.Clock

	mcpServers            *MCPServerRepo
	mcpGatewayConnections *MCPGatewayConnectionRepo
	skills                *SkillRepo
	skillRevisions        *SkillRevisionRepo
	teachRecordings       *TeachRecordingRepo
	pluginsInstalled      *PluginInstallRepo
	publishers            *PublisherRepo
	publisherKeys         *PublisherKeyRepo
	registryPlugins       *RegistryPluginRepo
	registryVersions      *RegistryVersionRepo
}

var (
	_ ports.Tx                                 = (*Store)(nil)
	_ ports.MCPServerRepo[MCPServer]           = (*MCPServerRepo)(nil)
	_ ports.VersionedRepo[MCPServer]           = (*MCPServerRepo)(nil)
	_ ports.SkillRepo[Skill]                   = (*SkillRepo)(nil)
	_ ports.VersionedRepo[Skill]               = (*SkillRepo)(nil)
	_ ports.TeachRecordingRepo[TeachRecording] = (*TeachRecordingRepo)(nil)
	_ ports.PluginInstallRepo[PluginInstalled] = (*PluginInstallRepo)(nil)
	_ ports.RegistryPluginRepo[RegistryPlugin] = (*RegistryPluginRepo)(nil)
	_ ports.Repo[MCPGatewayConnection]         = (*MCPGatewayConnectionRepo)(nil)
	_ ports.Repo[SkillRevision]                = (*SkillRevisionRepo)(nil)
	_ ports.Repo[Publisher]                    = (*PublisherRepo)(nil)
	_ ports.Repo[PublisherKey]                 = (*PublisherKeyRepo)(nil)
	_ ports.Repo[RegistryVersion]              = (*RegistryVersionRepo)(nil)
)

// Open opens a new database connection for dialect and dsn, configures GORM,
// and returns an owned Store. Callers must call Close when done.
func Open(ctx context.Context, dialect Dialect, dsn string, opts ...Option) (*Store, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var cfg storeOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.clock == nil {
		cfg.clock = ports.RealClock{}
	}

	var (
		sqlDB     *sql.DB
		keepalive driver.Conn
		err       error
	)
	switch dialect {
	case DialectPostgres:
		sqlDB, err = openPostgresSQLDB(ctx, dsn)
	case DialectSQLite:
		sqlDB, keepalive, err = openSQLiteSQLDB(ctx, dsn)
	default:
		return nil, ErrUnsupportedDialect
	}
	if err != nil {
		return nil, err
	}

	gdb, err := openGORM(dialect, sqlDB, cfg.clock)
	if err != nil {
		_ = sqlDB.Close()
		if keepalive != nil {
			_ = keepalive.Close()
		}
		return nil, fmt.Errorf("mcpskills: open gorm (%s): %w", dialect, sanitizeConnError(err))
	}

	s := newStore(dialect, gdb, sqlDB, keepalive, true, cfg.logger, cfg.clock)
	s.logEvent(ctx, "", "", "", "opened", "store", "open")
	return s, nil
}

// New wraps a caller-owned *sql.DB with GORM for dialect. Store.Close does not
// close the caller's *sql.DB.
func New(dialect Dialect, sqlDB *sql.DB, opts ...Option) (*Store, error) {
	var cfg storeOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.clock == nil {
		cfg.clock = ports.RealClock{}
	}
	gdb, err := openGORM(dialect, sqlDB, cfg.clock)
	if err != nil {
		return nil, err
	}
	return newStore(dialect, gdb, sqlDB, nil, false, cfg.logger, cfg.clock), nil
}

// NewFromGORM wraps an existing *gorm.DB handle without taking ownership.
func NewFromGORM(dialect Dialect, gdb *gorm.DB, opts ...Option) (*Store, error) {
	if dialect != DialectPostgres && dialect != DialectSQLite {
		return nil, ErrUnsupportedDialect
	}
	if gdb == nil {
		return nil, fmt.Errorf("%w: gorm.DB must not be nil", ports.ErrInvalidInput)
	}
	var cfg storeOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.clock == nil {
		cfg.clock = ports.RealClock{}
	}
	sqlDB, _ := gdb.DB()
	return newStore(dialect, gdb, sqlDB, nil, false, cfg.logger, cfg.clock), nil
}

func newStore(dialect Dialect, gdb *gorm.DB, sqlDB *sql.DB, keepalive driver.Conn, ownsDB bool, logger *slog.Logger, clock ports.Clock) *Store {
	s := &Store{
		dialect:   dialect,
		db:        gdb,
		sqlDB:     sqlDB,
		keepalive: keepalive,
		ownsDB:    ownsDB,
		logger:    logger,
		clock:     clock,
	}
	s.mcpServers = &MCPServerRepo{store: s}
	s.mcpGatewayConnections = &MCPGatewayConnectionRepo{store: s}
	s.skills = &SkillRepo{store: s}
	s.skillRevisions = &SkillRevisionRepo{store: s}
	s.teachRecordings = &TeachRecordingRepo{store: s}
	s.pluginsInstalled = &PluginInstallRepo{store: s}
	s.publishers = &PublisherRepo{store: s}
	s.publisherKeys = &PublisherKeyRepo{store: s}
	s.registryPlugins = &RegistryPluginRepo{store: s}
	s.registryVersions = &RegistryVersionRepo{store: s}
	return s
}

// Dialect returns the configured database dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// Close releases connections opened by Open. Borrowed connections from New or
// NewFromGORM are left open.
func (s *Store) Close() error {
	if s == nil || !s.ownsDB {
		return nil
	}
	var errs []error
	if s.sqlDB != nil {
		if err := s.sqlDB.Close(); err != nil {
			errs = append(errs, err)
		}
		s.sqlDB = nil
	}
	if s.keepalive != nil {
		if err := s.keepalive.Close(); err != nil {
			errs = append(errs, err)
		}
		s.keepalive = nil
	}
	return errors.Join(errs...)
}

// InTx executes fn inside an atomic database transaction, propagating the
// transaction on ctx. Nested InTx calls reuse the active transaction. Errors
// and panics roll back the transaction; panics are re-panicked after rollback.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if existing, ok := ctx.Value(txCtxKey{store: s}).(*gorm.DB); ok && existing != nil {
		return fn(ctx)
	}

	tx := s.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return classifyDBError(tx.Error)
	}

	committed := false
	defer func() {
		if rec := recover(); rec != nil {
			_ = tx.Rollback()
			panic(rec)
		}
		if !committed {
			_ = tx.Rollback()
		}
	}()

	txCtx := context.WithValue(ctx, txCtxKey{store: s}, tx)
	if err = fn(txCtx); err != nil {
		return err
	}
	if err = tx.Commit().Error; err != nil {
		return classifyDBError(err)
	}
	committed = true
	return nil
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx, ok := ctx.Value(txCtxKey{store: s}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

func (s *Store) nowUTC() time.Time {
	if s != nil && s.clock != nil {
		return s.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Store) logEvent(ctx context.Context, accountID, botID, runID, outcome, table, op string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("table", table),
		slog.String("op", op),
		slog.String("dialect", string(s.dialect)),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// MCPServers returns the tenant-scoped MCP server repository.
func (s *Store) MCPServers() *MCPServerRepo { return s.mcpServers }

// MCPGatewayConnections returns the tenant-scoped MCP gateway connection repository.
func (s *Store) MCPGatewayConnections() *MCPGatewayConnectionRepo { return s.mcpGatewayConnections }

// Skills returns the tenant-scoped skills repository.
func (s *Store) Skills() *SkillRepo { return s.skills }

// SkillRevisions returns the tenant-scoped skill revisions repository.
func (s *Store) SkillRevisions() *SkillRevisionRepo { return s.skillRevisions }

// TeachRecordings returns the tenant-scoped teach recordings repository.
func (s *Store) TeachRecordings() *TeachRecordingRepo { return s.teachRecordings }

// PluginsInstalled returns the tenant-scoped installed plugins repository.
func (s *Store) PluginsInstalled() *PluginInstallRepo { return s.pluginsInstalled }

// Publishers returns the global publishers repository.
func (s *Store) Publishers() *PublisherRepo { return s.publishers }

// PublisherKeys returns the global publisher keys repository.
func (s *Store) PublisherKeys() *PublisherKeyRepo { return s.publisherKeys }

// RegistryPlugins returns the global registry plugins repository.
func (s *Store) RegistryPlugins() *RegistryPluginRepo { return s.registryPlugins }

// RegistryVersions returns the global registry versions repository.
func (s *Store) RegistryVersions() *RegistryVersionRepo { return s.registryVersions }

// WireCloud registers the Postgres-backed 0006_mcp_skills_plugins repositories
// onto hugo-cloud's App container when Postgres is configured for the active role.
func WireCloud(a *app.App) {
	if a == nil || !a.Config.Role.UsesPostgres() || strings.TrimSpace(a.Config.DatabaseURL) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store, err := Open(ctx, DialectPostgres, a.Config.DatabaseURL, WithLogger(a.Logger), WithClock(a.Clock))
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(
				LogEvent,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "open_failed"),
				slog.String("dialect", string(DialectPostgres)),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		a.AddReadinessCheck("store_mcp_skills", func(context.Context) error {
			return err
		})
		return
	}

	a.AddCloser(func(context.Context) error { return store.Close() })
	if a.Tx == nil {
		a.Tx = store
	}
	if a.Repos != nil {
		a.Repos.Register(RepoNameMCPServers, store.MCPServers())
		a.Repos.Register(RepoNameMCPGatewayConnections, store.MCPGatewayConnections())
		a.Repos.Register(RepoNameSkills, store.Skills())
		a.Repos.Register(RepoNameSkillRevisions, store.SkillRevisions())
		a.Repos.Register(RepoNameTeachRecordings, store.TeachRecordings())
		a.Repos.Register(RepoNamePluginsInstalled, store.PluginsInstalled())
		a.Repos.Register(RepoNamePublishers, store.Publishers())
		a.Repos.Register(RepoNamePublisherKeys, store.PublisherKeys())
		a.Repos.Register(RepoNameRegistryPlugins, store.RegistryPlugins())
		a.Repos.Register(RepoNameRegistryVersions, store.RegistryVersions())
	}
}

// --- Shared Validation, Cursor, and Error Classification Helpers ---

func validateChar26(field, value string, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%w: %s is required", ports.ErrInvalidInput, field)
		}
		return nil
	}
	if strings.TrimSpace(value) == "" || value != strings.TrimSpace(value) {
		return fmt.Errorf("%w: %s must not contain leading or trailing whitespace", ports.ErrInvalidInput, field)
	}
	if len(value) > ulidCharLen {
		return fmt.Errorf("%w: %s exceeds %d bytes", ports.ErrInvalidInput, field, ulidCharLen)
	}
	return nil
}

func validateOptionalChar26(field string, value *string) error {
	if value == nil {
		return nil
	}
	if *value == "" {
		return fmt.Errorf("%w: %s must be nil or non-empty", ports.ErrInvalidInput, field)
	}
	return validateChar26(field, *value, false)
}

func validateRequiredText(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%w: %s is required", ports.ErrInvalidInput, field)
	}
	return nil
}

func validateJSONNotNull(field string, raw JSONRaw) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil
	}
	if !json.Valid([]byte(trimmed)) {
		return fmt.Errorf("%w: %s must be valid JSON", ports.ErrInvalidInput, field)
	}
	return nil
}

func validateJSONNullable(field string, raw NullableJSONRaw) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if !json.Valid([]byte(trimmed)) {
		return fmt.Errorf("%w: %s must be valid JSON", ports.ErrInvalidInput, field)
	}
	return nil
}

func encodeCursor(key string) string {
	if key == "" {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

func decodeCursor(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: malformed cursor", ports.ErrInvalidInput)
	}
	return string(b), nil
}

func parseBoolFilter(raw string) (bool, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return false, false, nil
	}
	v, err := strconv.ParseBool(trimmed)
	if err != nil {
		return false, false, fmt.Errorf("%w: invalid boolean filter value", ports.ErrInvalidInput)
	}
	return v, true, nil
}

func requireAccount(ctx context.Context) (string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if err := validateChar26("account_id", acct, true); err != nil {
		return "", err
	}
	return acct, nil
}

func classifyDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrMissingAccount) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, sql.ErrNoRows) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	if errors.Is(err, gorm.ErrForeignKeyViolated) {
		return fmt.Errorf("%w: foreign key constraint violated", ports.ErrInvalidInput)
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr != nil {
		switch pgErr.Code {
		case "23505":
			return ports.ErrConflict
		case "23503", "23502", "23514", "22P02", "22001":
			return fmt.Errorf("%w: database constraint error (SQLSTATE %s)", ports.ErrInvalidInput, pgErr.Code)
		default:
			return fmt.Errorf("mcpskills: postgres error (SQLSTATE %s)", pgErr.Code)
		}
	}

	var sqliteErr *moderncsqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr != nil {
		switch sqliteErr.Code() {
		case sqliteErrPrimaryKey, sqliteErrUnique:
			return ports.ErrConflict
		case sqliteErrForeignKey, sqliteErrNotNull, sqliteErrCheck:
			return fmt.Errorf("%w: sqlite constraint error (code %d)", ports.ErrInvalidInput, sqliteErr.Code())
		default:
			return fmt.Errorf("mcpskills: sqlite error (code %d)", sqliteErr.Code())
		}
	}

	return errors.New("mcpskills: database operation failed")
}

func outcomeForErr(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, ports.ErrNotFound):
		return "not_found"
	case errors.Is(err, ports.ErrConflict):
		return "conflict"
	case errors.Is(err, ports.ErrInvalidInput):
		return "invalid_input"
	case errors.Is(err, ports.ErrMissingAccount):
		return "missing_account"
	default:
		return "error"
	}
}

func escapeLike(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(strings.ToLower(q))
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// ============================================================================
// 1. MCPServerRepo (`mcp_servers`, tenant + bot, VersionedRepo)
// ============================================================================

// MCPServerRepo implements ports.MCPServerRepo[MCPServer] and
// ports.VersionedRepo[MCPServer] over `mcp_servers`.
type MCPServerRepo struct{ store *Store }

// Get fetches one MCPServer by id within the caller's account.
func (r *MCPServerRepo) Get(ctx context.Context, id string) (MCPServer, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return MCPServer{}, err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return MCPServer{}, ports.ErrNotFound
	}
	var row MCPServer
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row)
	if res.Error != nil {
		return MCPServer{}, classifyDBError(res.Error)
	}
	return row, nil
}

// List returns a cursor-paginated page of MCPServer rows within the caller's account.
func (r *MCPServerRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[MCPServer], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[MCPServer]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[MCPServer]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&MCPServer{}).Where("account_id = ?", acct)
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}
	if opts.Filter != nil {
		if v := opts.Filter["name"]; v != "" {
			q = q.Where("name = ?", v)
		}
		if v := opts.Filter["transport"]; v != "" {
			q = q.Where("transport = ?", v)
		}
		if v := opts.Filter["runs_on"]; v != "" {
			q = q.Where("runs_on = ?", v)
		}
		if v := opts.Filter["scope"]; v != "" {
			q = q.Where("scope = ?", v)
		}
		if v := opts.Filter["source"]; v != "" {
			q = q.Where("source = ?", v)
		}
		if v := opts.Filter["health"]; v != "" {
			q = q.Where("health = ?", v)
		}
		if raw, ok := opts.Filter["enabled"]; ok && strings.TrimSpace(raw) != "" {
			b, _, err := parseBoolFilter(raw)
			if err != nil {
				return ports.Page[MCPServer]{}, err
			}
			q = q.Where("enabled = ?", b)
		}
	}

	var rows []MCPServer
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[MCPServer]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[MCPServer]{Items: rows, NextCursor: next}, nil
}

func validateMCPServer(item *MCPServer, acct string) error {
	if err := validateChar26("id", item.ID, true); err != nil {
		return err
	}
	if err := validateRequiredText("name", item.Name); err != nil {
		return err
	}
	if err := validateRequiredText("transport", item.Transport); err != nil {
		return err
	}
	if err := validateRequiredText("runs_on", item.RunsOn); err != nil {
		return err
	}
	if err := validateRequiredText("scope", item.Scope); err != nil {
		return err
	}
	if err := validateRequiredText("source", item.Source); err != nil {
		return err
	}
	if err := validateJSONNullable("args", item.Args); err != nil {
		return err
	}
	if err := validateJSONNullable("tools", item.Tools); err != nil {
		return err
	}
	if item.Version < 0 {
		return fmt.Errorf("%w: version must be non-negative", ports.ErrInvalidInput)
	}
	item.AccountID = acct
	if item.Version == 0 {
		item.Version = 1
	}
	return nil
}

// Put idempotently upserts item within the caller's account. Attempting to
// overwrite an ID owned by another account returns ports.ErrConflict.
func (r *MCPServerRepo) Put(ctx context.Context, item MCPServer) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateMCPServer(&item, acct); err != nil {
		return err
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"name", "transport", "command", "args", "url",
			"runs_on", "scope", "source", "enabled", "sampling",
			"tools", "health", "version",
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "mcp_servers.account_id = excluded.account_id"},
		}},
	}).Create(&item)

	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "mcp_servers", "put")
	return err
}

// PutIfVersion performs compare-and-swap optimistic concurrency on version
// (baseVersion == 0 for initial insert; baseVersion > 0 updates only when the
// stored row matches account_id and baseVersion).
func (r *MCPServerRepo) PutIfVersion(ctx context.Context, item MCPServer, baseVersion int64) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 {
		return fmt.Errorf("%w: baseVersion must be non-negative", ports.ErrInvalidInput)
	}
	if err := validateMCPServer(&item, acct); err != nil {
		return err
	}

	db := r.store.dbFor(ctx)
	if baseVersion == 0 {
		err = classifyDBError(db.Create(&item).Error)
		r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "mcp_servers", "put_if_version")
		return err
	}

	res := db.Model(&MCPServer{}).
		Where("id = ? AND account_id = ? AND version = ?", item.ID, acct, baseVersion).
		Updates(map[string]any{
			"name":      item.Name,
			"transport": item.Transport,
			"command":   item.Command,
			"args":      item.Args,
			"url":       item.URL,
			"runs_on":   item.RunsOn,
			"scope":     item.Scope,
			"source":    item.Source,
			"enabled":   item.Enabled,
			"sampling":  item.Sampling,
			"tools":     item.Tools,
			"health":    item.Health,
			"version":   item.Version,
		})
	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "mcp_servers", "put_if_version")
	return err
}

// Delete removes one MCPServer by id within the caller's account.
func (r *MCPServerRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&MCPServer{})
	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "mcp_servers", "delete")
	return err
}

// ============================================================================
// 2. MCPGatewayConnectionRepo (`mcp_gateway_connections`, tenant, cloud-only)
// ============================================================================

// MCPGatewayConnectionRepo implements ports.Repo[MCPGatewayConnection] over
// `mcp_gateway_connections`.
type MCPGatewayConnectionRepo struct{ store *Store }

// Get fetches one MCPGatewayConnection by id within the caller's account.
func (r *MCPGatewayConnectionRepo) Get(ctx context.Context, id string) (MCPGatewayConnection, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return MCPGatewayConnection{}, err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return MCPGatewayConnection{}, ports.ErrNotFound
	}
	var row MCPGatewayConnection
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return MCPGatewayConnection{}, classifyDBError(err)
	}
	return row, nil
}

// GetByServerID fetches the active gateway connection for serverID within the
// caller's account.
func (r *MCPGatewayConnectionRepo) GetByServerID(ctx context.Context, serverID string) (MCPGatewayConnection, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return MCPGatewayConnection{}, err
	}
	if strings.TrimSpace(serverID) == "" || len(serverID) > ulidCharLen {
		return MCPGatewayConnection{}, ports.ErrNotFound
	}
	var row MCPGatewayConnection
	if err := r.store.dbFor(ctx).Where("server_id = ? AND account_id = ?", serverID, acct).Order("id ASC").First(&row).Error; err != nil {
		return MCPGatewayConnection{}, classifyDBError(err)
	}
	return row, nil
}

// List returns a cursor-paginated page of MCPGatewayConnection rows within the
// caller's account.
func (r *MCPGatewayConnectionRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[MCPGatewayConnection], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[MCPGatewayConnection]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[MCPGatewayConnection]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&MCPGatewayConnection{}).Where("account_id = ?", acct)
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}
	if opts.Filter != nil {
		if v := opts.Filter["server_id"]; v != "" {
			q = q.Where("server_id = ?", v)
		}
		if v := opts.Filter["status"]; v != "" {
			q = q.Where("status = ?", v)
		}
	}

	var rows []MCPGatewayConnection
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[MCPGatewayConnection]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[MCPGatewayConnection]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts item within the caller's account, refusing both
// cross-tenant PK collisions (ErrConflict) and cross-tenant server_id links
// (ErrNotFound).
func (r *MCPGatewayConnectionRepo) Put(ctx context.Context, item MCPGatewayConnection) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		return err
	}
	if err := validateChar26("server_id", item.ServerID, true); err != nil {
		return err
	}
	if err := validateRequiredText("status", item.Status); err != nil {
		return err
	}
	item.AccountID = acct
	item.ExpiresAt = utcTimePtr(item.ExpiresAt)

	db := r.store.dbFor(ctx)

	// Check for cross-tenant PK collision first so cross-tenant Put with an
	// existing ID consistently yields ports.ErrConflict.
	var existingAcct string
	checkRes := db.Model(&MCPGatewayConnection{}).Select("account_id").Where("id = ?", item.ID).Limit(1).Scan(&existingAcct)
	if checkRes.Error != nil {
		return classifyDBError(checkRes.Error)
	}
	if checkRes.RowsAffected > 0 && trimChar26(existingAcct) != acct {
		r.store.logEvent(ctx, acct, "", "", "conflict", "mcp_gateway_connections", "put")
		return ports.ErrConflict
	}

	// Ensure referenced mcp_servers row belongs to this tenant.
	var serverCount int64
	if err := db.Model(&MCPServer{}).Where("id = ? AND account_id = ?", item.ServerID, acct).Count(&serverCount).Error; err != nil {
		return classifyDBError(err)
	}
	if serverCount == 0 {
		r.store.logEvent(ctx, acct, "", "", "not_found", "mcp_gateway_connections", "put")
		return ports.ErrNotFound
	}

	res := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"server_id", "token_ciphertext", "expires_at", "status"}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "mcp_gateway_connections.account_id = excluded.account_id"},
		}},
	}).Create(&item)

	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "mcp_gateway_connections", "put")
	return err
}

// Delete removes one MCPGatewayConnection by id within the caller's account.
func (r *MCPGatewayConnectionRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&MCPGatewayConnection{})
	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "mcp_gateway_connections", "delete")
	return err
}

// ============================================================================
// 3. SkillRepo (`skills`, tenant + bot, VersionedRepo on revision)
// ============================================================================

// SkillRepo implements ports.SkillRepo[Skill] and ports.VersionedRepo[Skill]
// over `skills`.
type SkillRepo struct{ store *Store }

// Get fetches one Skill by id within the caller's account.
func (r *SkillRepo) Get(ctx context.Context, id string) (Skill, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return Skill{}, err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return Skill{}, ports.ErrNotFound
	}
	var row Skill
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return Skill{}, classifyDBError(err)
	}
	return row, nil
}

// List returns a cursor-paginated page of Skill rows within the caller's account.
func (r *SkillRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Skill], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[Skill]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Skill]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&Skill{}).Where("account_id = ?", acct)
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}
	if opts.Filter != nil {
		if v := opts.Filter["name"]; v != "" {
			q = q.Where("name = ?", v)
		}
		if v := opts.Filter["bot_id"]; v != "" {
			q = q.Where("bot_id = ?", v)
		}
		if v := opts.Filter["source"]; v != "" {
			q = q.Where("source = ?", v)
		}
		if v := opts.Filter["digest"]; v != "" {
			q = q.Where("digest = ?", v)
		}
		if raw, ok := opts.Filter["enabled"]; ok && strings.TrimSpace(raw) != "" {
			b, _, err := parseBoolFilter(raw)
			if err != nil {
				return ports.Page[Skill]{}, err
			}
			q = q.Where("enabled = ?", b)
		}
	}

	var rows []Skill
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Skill]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[Skill]{Items: rows, NextCursor: next}, nil
}

func validateSkill(item *Skill, acct string) error {
	if err := validateChar26("id", item.ID, true); err != nil {
		return err
	}
	if err := validateOptionalChar26("bot_id", item.BotID); err != nil {
		return err
	}
	if err := validateRequiredText("name", item.Name); err != nil {
		return err
	}
	if err := validateRequiredText("source", item.Source); err != nil {
		return err
	}
	if err := validateRequiredText("digest", item.Digest); err != nil {
		return err
	}
	if err := validateRequiredText("content_ref", item.ContentRef); err != nil {
		return err
	}
	if item.Revision < 0 || item.Revision > math.MaxInt32 {
		return fmt.Errorf("%w: revision out of range", ports.ErrInvalidInput)
	}
	if item.Revision == 0 {
		item.Revision = 1
	}
	item.AccountID = acct
	return nil
}

// Put idempotently upserts item within the caller's account. Cross-tenant ID
// collisions return ports.ErrConflict.
func (r *SkillRepo) Put(ctx context.Context, item Skill) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateSkill(&item, acct); err != nil {
		return err
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"bot_id", "name", "description", "source",
			"revision", "digest", "content_ref", "enabled",
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "skills.account_id = excluded.account_id"},
		}},
	}).Create(&item)

	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, derefString(item.BotID), "", outcomeForErr(err), "skills", "put")
	return err
}

// PutIfVersion performs optimistic compare-and-swap on skills.revision.
func (r *SkillRepo) PutIfVersion(ctx context.Context, item Skill, baseVersion int64) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if baseVersion < 0 || baseVersion > math.MaxInt32 {
		return fmt.Errorf("%w: baseVersion out of range", ports.ErrInvalidInput)
	}
	if err := validateSkill(&item, acct); err != nil {
		return err
	}

	db := r.store.dbFor(ctx)
	if baseVersion == 0 {
		err = classifyDBError(db.Create(&item).Error)
		r.store.logEvent(ctx, acct, derefString(item.BotID), "", outcomeForErr(err), "skills", "put_if_version")
		return err
	}

	res := db.Model(&Skill{}).
		Where("id = ? AND account_id = ? AND revision = ?", item.ID, acct, int(baseVersion)).
		Updates(map[string]any{
			"bot_id":      item.BotID,
			"name":        item.Name,
			"description": item.Description,
			"source":      item.Source,
			"revision":    item.Revision,
			"digest":      item.Digest,
			"content_ref": item.ContentRef,
			"enabled":     item.Enabled,
		})
	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, derefString(item.BotID), "", outcomeForErr(err), "skills", "put_if_version")
	return err
}

// Delete removes one Skill by id within the caller's account.
func (r *SkillRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&Skill{})
	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "skills", "delete")
	return err
}

// ============================================================================
// 4. SkillRevisionRepo (`skill_revisions`, tenant + bot, composite PK)
// ============================================================================

// EncodeSkillRevisionID encodes a (skillID, revision) pair as a single Repo ID.
func EncodeSkillRevisionID(skillID string, revision int) string {
	return skillID + ":" + strconv.Itoa(revision)
}

// ParseSkillRevisionID decodes an ID produced by EncodeSkillRevisionID.
func ParseSkillRevisionID(id string) (string, int, bool) {
	idx := strings.LastIndexByte(id, ':')
	if idx <= 0 || idx == len(id)-1 {
		return "", 0, false
	}
	skillID := id[:idx]
	rev, err := strconv.Atoi(id[idx+1:])
	if err != nil || rev <= 0 || len(skillID) > ulidCharLen {
		return "", 0, false
	}
	return skillID, rev, true
}

func encodeSkillRevisionCursor(skillID string, revision int) string {
	return encodeCursor(skillID + "\x00" + strconv.Itoa(revision))
}

func decodeSkillRevisionCursor(raw string) (string, int, bool, error) {
	if strings.TrimSpace(raw) == "" {
		return "", 0, false, nil
	}
	decoded, err := decodeCursor(raw)
	if err != nil {
		return "", 0, false, err
	}
	parts := strings.Split(decoded, "\x00")
	if len(parts) != 2 {
		return "", 0, false, fmt.Errorf("%w: malformed skill revision cursor", ports.ErrInvalidInput)
	}
	rev, err := strconv.Atoi(parts[1])
	if err != nil || rev <= 0 {
		return "", 0, false, fmt.Errorf("%w: malformed skill revision cursor", ports.ErrInvalidInput)
	}
	return parts[0], rev, true, nil
}

// SkillRevisionRepo implements ports.Repo[SkillRevision] and typed composite
// revision helpers over `skill_revisions`.
type SkillRevisionRepo struct{ store *Store }

// Get fetches a SkillRevision by encoded "<skill_id>:<revision>" ID within the
// caller's account.
func (r *SkillRevisionRepo) Get(ctx context.Context, id string) (SkillRevision, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return SkillRevision{}, err
	}
	skillID, rev, ok := ParseSkillRevisionID(id)
	if !ok {
		return SkillRevision{}, ports.ErrNotFound
	}
	return r.getWithAccount(ctx, acct, skillID, rev)
}

// GetRevision fetches a SkillRevision by (skillID, revision) within the
// caller's account.
func (r *SkillRevisionRepo) GetRevision(ctx context.Context, skillID string, revision int) (SkillRevision, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return SkillRevision{}, err
	}
	if strings.TrimSpace(skillID) == "" || len(skillID) > ulidCharLen || revision <= 0 {
		return SkillRevision{}, ports.ErrNotFound
	}
	return r.getWithAccount(ctx, acct, skillID, revision)
}

func (r *SkillRevisionRepo) getWithAccount(ctx context.Context, acct, skillID string, revision int) (SkillRevision, error) {
	var row SkillRevision
	if err := r.store.dbFor(ctx).
		Where("skill_id = ? AND revision = ? AND account_id = ?", skillID, revision, acct).
		First(&row).Error; err != nil {
		return SkillRevision{}, classifyDBError(err)
	}
	return row, nil
}

// LatestRevision fetches the highest-numbered SkillRevision for skillID within
// the caller's account.
func (r *SkillRevisionRepo) LatestRevision(ctx context.Context, skillID string) (SkillRevision, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return SkillRevision{}, err
	}
	if strings.TrimSpace(skillID) == "" || len(skillID) > ulidCharLen {
		return SkillRevision{}, ports.ErrNotFound
	}
	var row SkillRevision
	if err := r.store.dbFor(ctx).
		Where("skill_id = ? AND account_id = ?", skillID, acct).
		Order("revision DESC").
		First(&row).Error; err != nil {
		return SkillRevision{}, classifyDBError(err)
	}
	return row, nil
}

// ListBySkill lists revisions for skillID in ascending revision order within
// the caller's account.
func (r *SkillRevisionRepo) ListBySkill(ctx context.Context, skillID string, opts ports.ListOpts) (ports.Page[SkillRevision], error) {
	if _, err := requireAccount(ctx); err != nil {
		return ports.Page[SkillRevision]{}, err
	}
	if strings.TrimSpace(skillID) == "" || len(skillID) > ulidCharLen {
		return ports.Page[SkillRevision]{}, nil
	}
	filter := make(map[string]string, len(opts.Filter)+1)
	for k, v := range opts.Filter {
		filter[k] = v
	}
	filter["skill_id"] = skillID
	opts.Filter = filter
	return r.List(ctx, opts)
}

// List returns a cursor-paginated page of SkillRevision rows ordered by
// (skill_id ASC, revision ASC) within the caller's account.
func (r *SkillRevisionRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[SkillRevision], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[SkillRevision]{}, err
	}
	curSkill, curRev, hasCursor, err := decodeSkillRevisionCursor(opts.Cursor)
	if err != nil {
		return ports.Page[SkillRevision]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&SkillRevision{}).Where("account_id = ?", acct)
	if hasCursor {
		q = q.Where("(skill_id > ?) OR (skill_id = ? AND revision > ?)", curSkill, curSkill, curRev)
	}
	if opts.Filter != nil {
		if v := opts.Filter["skill_id"]; v != "" {
			q = q.Where("skill_id = ?", v)
		}
		if v := opts.Filter["author"]; v != "" {
			q = q.Where("author = ?", v)
		}
		if v := opts.Filter["digest"]; v != "" {
			q = q.Where("digest = ?", v)
		}
	}

	var rows []SkillRevision
	if err := q.Order("skill_id ASC, revision ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[SkillRevision]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next = encodeSkillRevisionCursor(last.SkillID, last.Revision)
	}
	return ports.Page[SkillRevision]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts a SkillRevision within the caller's account,
// refusing cross-tenant collisions (ErrConflict) and cross-tenant parent skills
// (ErrNotFound).
func (r *SkillRevisionRepo) Put(ctx context.Context, item SkillRevision) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("skill_id", item.SkillID, true); err != nil {
		return err
	}
	if item.Revision <= 0 || item.Revision > math.MaxInt32 {
		return fmt.Errorf("%w: revision must be positive", ports.ErrInvalidInput)
	}
	if err := validateRequiredText("digest", item.Digest); err != nil {
		return err
	}
	if err := validateRequiredText("content_ref", item.ContentRef); err != nil {
		return err
	}
	if err := validateRequiredText("author", item.Author); err != nil {
		return err
	}
	item.AccountID = acct
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.nowUTC()
	} else {
		item.CreatedAt = item.CreatedAt.UTC()
	}

	db := r.store.dbFor(ctx)

	var existingAcct string
	checkRes := db.Model(&SkillRevision{}).
		Select("account_id").
		Where("skill_id = ? AND revision = ?", item.SkillID, item.Revision).
		Limit(1).
		Scan(&existingAcct)
	if checkRes.Error != nil {
		return classifyDBError(checkRes.Error)
	}
	if checkRes.RowsAffected > 0 && trimChar26(existingAcct) != acct {
		r.store.logEvent(ctx, acct, "", "", "conflict", "skill_revisions", "put")
		return ports.ErrConflict
	}

	var skillCount int64
	if err := db.Model(&Skill{}).Where("id = ? AND account_id = ?", item.SkillID, acct).Count(&skillCount).Error; err != nil {
		return classifyDBError(err)
	}
	if skillCount == 0 {
		r.store.logEvent(ctx, acct, "", "", "not_found", "skill_revisions", "put")
		return ports.ErrNotFound
	}

	res := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "skill_id"}, {Name: "revision"}},
		DoUpdates: clause.AssignmentColumns([]string{"digest", "content_ref", "author", "created_at"}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "skill_revisions.account_id = excluded.account_id"},
		}},
	}).Create(&item)

	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "skill_revisions", "put")
	return err
}

// Delete removes one SkillRevision by encoded "<skill_id>:<revision>" ID within
// the caller's account.
func (r *SkillRevisionRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	skillID, rev, ok := ParseSkillRevisionID(id)
	if !ok {
		return ports.ErrNotFound
	}
	return r.deleteWithAccount(ctx, acct, skillID, rev)
}

// DeleteRevision removes one SkillRevision by (skillID, revision) within the
// caller's account.
func (r *SkillRevisionRepo) DeleteRevision(ctx context.Context, skillID string, revision int) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(skillID) == "" || len(skillID) > ulidCharLen || revision <= 0 {
		return ports.ErrNotFound
	}
	return r.deleteWithAccount(ctx, acct, skillID, revision)
}

func (r *SkillRevisionRepo) deleteWithAccount(ctx context.Context, acct, skillID string, revision int) error {
	res := r.store.dbFor(ctx).
		Where("skill_id = ? AND revision = ? AND account_id = ?", skillID, revision, acct).
		Delete(&SkillRevision{})
	err := classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "skill_revisions", "delete")
	return err
}

// ============================================================================
// 5. TeachRecordingRepo (`teach_recordings`, tenant + bot)
// ============================================================================

// TeachRecordingRepo implements ports.TeachRecordingRepo[TeachRecording] over
// `teach_recordings`.
type TeachRecordingRepo struct{ store *Store }

// Get fetches one TeachRecording by id within the caller's account.
func (r *TeachRecordingRepo) Get(ctx context.Context, id string) (TeachRecording, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return TeachRecording{}, err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return TeachRecording{}, ports.ErrNotFound
	}
	var row TeachRecording
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return TeachRecording{}, classifyDBError(err)
	}
	return row, nil
}

// ListByBot lists TeachRecording rows for botID within the caller's account.
func (r *TeachRecordingRepo) ListByBot(ctx context.Context, botID string, opts ports.ListOpts) (ports.Page[TeachRecording], error) {
	if _, err := requireAccount(ctx); err != nil {
		return ports.Page[TeachRecording]{}, err
	}
	if strings.TrimSpace(botID) == "" || len(botID) > ulidCharLen {
		return ports.Page[TeachRecording]{}, nil
	}
	filter := make(map[string]string, len(opts.Filter)+1)
	for k, v := range opts.Filter {
		filter[k] = v
	}
	filter["bot_id"] = botID
	opts.Filter = filter
	return r.List(ctx, opts)
}

// List returns a cursor-paginated page of TeachRecording rows within the
// caller's account.
func (r *TeachRecordingRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[TeachRecording], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[TeachRecording]{}, err
	}
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[TeachRecording]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&TeachRecording{}).Where("account_id = ?", acct)
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}
	if opts.Filter != nil {
		if v := opts.Filter["bot_id"]; v != "" {
			q = q.Where("bot_id = ?", v)
		}
		if v := opts.Filter["status"]; v != "" {
			q = q.Where("status = ?", v)
		}
		if v := opts.Filter["goal"]; v != "" {
			q = q.Where("goal = ?", v)
		}
		if v := opts.Filter["skill_id"]; v != "" {
			q = q.Where("skill_id = ?", v)
		}
	}

	var rows []TeachRecording
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[TeachRecording]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[TeachRecording]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts item within the caller's account. Cross-tenant ID
// collisions return ports.ErrConflict.
func (r *TeachRecordingRepo) Put(ctx context.Context, item TeachRecording) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		return err
	}
	if err := validateChar26("bot_id", item.BotID, true); err != nil {
		return err
	}
	if err := validateOptionalChar26("skill_id", item.SkillID); err != nil {
		return err
	}
	if err := validateRequiredText("goal", item.Goal); err != nil {
		return err
	}
	if err := validateRequiredText("status", item.Status); err != nil {
		return err
	}
	item.AccountID = acct
	if item.StartedAt.IsZero() {
		item.StartedAt = r.store.nowUTC()
	} else {
		item.StartedAt = item.StartedAt.UTC()
	}
	item.StoppedAt = utcTimePtr(item.StoppedAt)

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"bot_id", "goal", "status", "events_ref", "skill_id", "started_at", "stopped_at"}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "teach_recordings.account_id = excluded.account_id"},
		}},
	}).Create(&item)

	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, item.BotID, "", outcomeForErr(err), "teach_recordings", "put")
	return err
}

// Delete removes one TeachRecording by id within the caller's account.
func (r *TeachRecordingRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&TeachRecording{})
	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "teach_recordings", "delete")
	return err
}

// ============================================================================
// 6. PluginInstallRepo (`plugins_installed`, tenant + bot, PK (name, account_id))
// ============================================================================

// PluginInstallRepo implements ports.PluginInstallRepo[PluginInstalled] over
// `plugins_installed`.
type PluginInstallRepo struct{ store *Store }

// Get fetches an installed plugin by name within the caller's account.
func (r *PluginInstallRepo) Get(ctx context.Context, name string) (PluginInstalled, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return PluginInstalled{}, err
	}
	if strings.TrimSpace(name) == "" {
		return PluginInstalled{}, ports.ErrNotFound
	}
	var row PluginInstalled
	if err := r.store.dbFor(ctx).Where("name = ? AND account_id = ?", name, acct).First(&row).Error; err != nil {
		return PluginInstalled{}, classifyDBError(err)
	}
	return row, nil
}

// ListByDigest returns installed plugins matching digest within the caller's
// account (used when disabling revoked digests on sync).
func (r *PluginInstallRepo) ListByDigest(ctx context.Context, digest string) ([]PluginInstalled, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(digest) == "" {
		return nil, nil
	}
	var rows []PluginInstalled
	if err := r.store.dbFor(ctx).Where("account_id = ? AND digest = ?", acct, digest).Order("name ASC").Find(&rows).Error; err != nil {
		return nil, classifyDBError(err)
	}
	return rows, nil
}

// List returns a cursor-paginated page of PluginInstalled rows ordered by name
// within the caller's account.
func (r *PluginInstallRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[PluginInstalled], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[PluginInstalled]{}, err
	}
	cursorName, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[PluginInstalled]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&PluginInstalled{}).Where("account_id = ?", acct)
	if cursorName != "" {
		q = q.Where("name > ?", cursorName)
	}
	if opts.Filter != nil {
		if v := opts.Filter["name"]; v != "" {
			q = q.Where("name = ?", v)
		}
		if v := opts.Filter["version"]; v != "" {
			q = q.Where("version = ?", v)
		}
		if v := opts.Filter["publisher"]; v != "" {
			q = q.Where("publisher = ?", v)
		}
		if v := opts.Filter["digest"]; v != "" {
			q = q.Where("digest = ?", v)
		}
		if raw, ok := opts.Filter["signature_ok"]; ok && strings.TrimSpace(raw) != "" {
			b, _, err := parseBoolFilter(raw)
			if err != nil {
				return ports.Page[PluginInstalled]{}, err
			}
			q = q.Where("signature_ok = ?", b)
		}
	}

	var rows []PluginInstalled
	if err := q.Order("name ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[PluginInstalled]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].Name)
	}
	return ports.Page[PluginInstalled]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts an installed plugin scoped by (name, account_id).
func (r *PluginInstallRepo) Put(ctx context.Context, item PluginInstalled) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateRequiredText("name", item.Name); err != nil {
		return err
	}
	if err := validateRequiredText("version", item.Version); err != nil {
		return err
	}
	if err := validateRequiredText("digest", item.Digest); err != nil {
		return err
	}
	if err := validateJSONNotNull("consent", item.Consent); err != nil {
		return err
	}
	item.AccountID = acct
	if len(strings.TrimSpace(string(item.Consent))) == 0 {
		item.Consent = JSONRaw("{}")
	}
	if item.InstalledAt.IsZero() {
		item.InstalledAt = r.store.nowUTC()
	} else {
		item.InstalledAt = item.InstalledAt.UTC()
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}, {Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"version", "digest", "publisher", "signature_ok", "consent", "installed_at"}),
	}).Create(&item)

	err = classifyDBError(res.Error)
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "plugins_installed", "put")
	return err
}

// Delete removes one installed plugin by name within the caller's account.
func (r *PluginInstallRepo) Delete(ctx context.Context, name string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(name) == "" {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("name = ? AND account_id = ?", name, acct).Delete(&PluginInstalled{})
	err = classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", outcomeForErr(err), "plugins_installed", "delete")
	return err
}

// ============================================================================
// 7. PublisherRepo (`publishers`, global, cloud-only)
// ============================================================================

// PublisherRepo implements ports.Repo[Publisher] and namespace/account lookups
// over global `publishers`.
type PublisherRepo struct{ store *Store }

// Get fetches a Publisher by id.
func (r *PublisherRepo) Get(ctx context.Context, id string) (Publisher, error) {
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return Publisher{}, ports.ErrNotFound
	}
	var row Publisher
	if err := r.store.dbFor(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return Publisher{}, classifyDBError(err)
	}
	return row, nil
}

// GetByNamespace fetches a Publisher by its unique namespace.
func (r *PublisherRepo) GetByNamespace(ctx context.Context, namespace string) (Publisher, error) {
	if strings.TrimSpace(namespace) == "" {
		return Publisher{}, ports.ErrNotFound
	}
	var row Publisher
	if err := r.store.dbFor(ctx).Where("namespace = ?", namespace).First(&row).Error; err != nil {
		return Publisher{}, classifyDBError(err)
	}
	return row, nil
}

// GetByAccount fetches the Publisher claimed by accountID.
func (r *PublisherRepo) GetByAccount(ctx context.Context, accountID string) (Publisher, error) {
	if strings.TrimSpace(accountID) == "" || len(accountID) > ulidCharLen {
		return Publisher{}, ports.ErrNotFound
	}
	var row Publisher
	if err := r.store.dbFor(ctx).Where("account_id = ?", accountID).Order("id ASC").First(&row).Error; err != nil {
		return Publisher{}, classifyDBError(err)
	}
	return row, nil
}

// List returns a cursor-paginated page of global Publisher rows.
func (r *PublisherRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Publisher], error) {
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Publisher]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&Publisher{})
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}
	if opts.Filter != nil {
		if v := opts.Filter["account_id"]; v != "" {
			q = q.Where("account_id = ?", v)
		}
		if v := opts.Filter["namespace"]; v != "" {
			q = q.Where("namespace = ?", v)
		}
		if v := opts.Filter["verified_domain"]; v != "" {
			q = q.Where("verified_domain = ?", v)
		}
	}

	var rows []Publisher
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Publisher]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[Publisher]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts a Publisher by id. Unique namespace collisions on a
// different id return ports.ErrConflict.
func (r *PublisherRepo) Put(ctx context.Context, item Publisher) error {
	if err := validateChar26("id", item.ID, true); err != nil {
		return err
	}
	if err := validateChar26("account_id", item.AccountID, true); err != nil {
		return err
	}
	if err := validateRequiredText("namespace", item.Namespace); err != nil {
		return err
	}
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.nowUTC()
	} else {
		item.CreatedAt = item.CreatedAt.UTC()
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"account_id", "namespace", "verified_domain"}),
	}).Create(&item)

	err := classifyDBError(res.Error)
	r.store.logEvent(ctx, item.AccountID, "", "", outcomeForErr(err), "publishers", "put")
	return err
}

// Delete removes a Publisher by id.
func (r *PublisherRepo) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ?", id).Delete(&Publisher{})
	err := classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "publishers", "delete")
	return err
}

// ============================================================================
// 8. PublisherKeyRepo (`publisher_keys`, global, cloud-only)
// ============================================================================

// PublisherKeyRepo implements ports.Repo[PublisherKey] and key revocation
// helpers over global `publisher_keys`.
type PublisherKeyRepo struct{ store *Store }

// Get fetches a PublisherKey by id.
func (r *PublisherKeyRepo) Get(ctx context.Context, id string) (PublisherKey, error) {
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return PublisherKey{}, ports.ErrNotFound
	}
	var row PublisherKey
	if err := r.store.dbFor(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return PublisherKey{}, classifyDBError(err)
	}
	return row, nil
}

// ListActiveByPublisher returns all non-revoked signing keys for publisherID.
func (r *PublisherKeyRepo) ListActiveByPublisher(ctx context.Context, publisherID string) ([]PublisherKey, error) {
	if strings.TrimSpace(publisherID) == "" || len(publisherID) > ulidCharLen {
		return nil, nil
	}
	var rows []PublisherKey
	if err := r.store.dbFor(ctx).
		Where("publisher_id = ? AND revoked_at IS NULL", publisherID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, classifyDBError(err)
	}
	return rows, nil
}

// Revoke marks key id as revoked at revokedAt (defaults to store clock).
func (r *PublisherKeyRepo) Revoke(ctx context.Context, id string, revokedAt time.Time) error {
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return ports.ErrNotFound
	}
	if revokedAt.IsZero() {
		revokedAt = r.store.nowUTC()
	} else {
		revokedAt = revokedAt.UTC()
	}
	res := r.store.dbFor(ctx).Model(&PublisherKey{}).
		Where("id = ?", id).
		Updates(map[string]any{"revoked_at": revokedAt})
	err := classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "publisher_keys", "revoke")
	return err
}

// List returns a cursor-paginated page of global PublisherKey rows.
func (r *PublisherKeyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[PublisherKey], error) {
	cursorID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[PublisherKey]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&PublisherKey{})
	if cursorID != "" {
		q = q.Where("id > ?", cursorID)
	}
	if opts.Filter != nil {
		if v := opts.Filter["publisher_id"]; v != "" {
			q = q.Where("publisher_id = ?", v)
		}
		if raw, ok := opts.Filter["revoked"]; ok && strings.TrimSpace(raw) != "" {
			revoked, _, err := parseBoolFilter(raw)
			if err != nil {
				return ports.Page[PublisherKey]{}, err
			}
			if revoked {
				q = q.Where("revoked_at IS NOT NULL")
			} else {
				q = q.Where("revoked_at IS NULL")
			}
		}
	}

	var rows []PublisherKey
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[PublisherKey]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].ID)
	}
	return ports.Page[PublisherKey]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts a PublisherKey by id.
func (r *PublisherKeyRepo) Put(ctx context.Context, item PublisherKey) error {
	if err := validateChar26("id", item.ID, true); err != nil {
		return err
	}
	if err := validateChar26("publisher_id", item.PublisherID, true); err != nil {
		return err
	}
	if len(item.PublicKey) == 0 {
		return fmt.Errorf("%w: public_key is required", ports.ErrInvalidInput)
	}
	item.RevokedAt = utcTimePtr(item.RevokedAt)

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"publisher_id", "public_key", "revoked_at"}),
	}).Create(&item)

	err := classifyDBError(res.Error)
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "publisher_keys", "put")
	return err
}

// Delete removes a PublisherKey by id.
func (r *PublisherKeyRepo) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" || len(id) > ulidCharLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ?", id).Delete(&PublisherKey{})
	err := classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "publisher_keys", "delete")
	return err
}

// ============================================================================
// 9. RegistryPluginRepo (`registry_plugins`, global, cloud-only)
// ============================================================================

// RegistryPluginRepo implements ports.RegistryPluginRepo[RegistryPlugin] over
// global `registry_plugins`.
type RegistryPluginRepo struct{ store *Store }

// Get fetches one RegistryPlugin by name.
func (r *RegistryPluginRepo) Get(ctx context.Context, name string) (RegistryPlugin, error) {
	if strings.TrimSpace(name) == "" {
		return RegistryPlugin{}, ports.ErrNotFound
	}
	var row RegistryPlugin
	if err := r.store.dbFor(ctx).Where("name = ?", name).First(&row).Error; err != nil {
		return RegistryPlugin{}, classifyDBError(err)
	}
	return row, nil
}

// List returns a cursor-paginated page of global RegistryPlugin rows ordered by
// name. Supports filters: publisher_id, listing, name, and q (case-insensitive
// substring match over name and description).
func (r *RegistryPluginRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RegistryPlugin], error) {
	cursorName, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RegistryPlugin]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&RegistryPlugin{})
	if cursorName != "" {
		q = q.Where("name > ?", cursorName)
	}
	if opts.Filter != nil {
		if v := opts.Filter["publisher_id"]; v != "" {
			q = q.Where("publisher_id = ?", v)
		}
		if v := opts.Filter["listing"]; v != "" {
			q = q.Where("listing = ?", v)
		}
		if v := opts.Filter["name"]; v != "" {
			q = q.Where("name = ?", v)
		}
		if v := strings.TrimSpace(opts.Filter["q"]); v != "" {
			pattern := "%" + escapeLike(v) + "%"
			q = q.Where(`(LOWER(name) LIKE ? ESCAPE '\' OR LOWER(COALESCE(description, '')) LIKE ? ESCAPE '\')`, pattern, pattern)
		}
	}

	var rows []RegistryPlugin
	if err := q.Order("name ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RegistryPlugin]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		next = encodeCursor(rows[limit-1].Name)
	}
	return ports.Page[RegistryPlugin]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts a RegistryPlugin by name.
func (r *RegistryPluginRepo) Put(ctx context.Context, item RegistryPlugin) error {
	if err := validateRequiredText("name", item.Name); err != nil {
		return err
	}
	if err := validateChar26("publisher_id", item.PublisherID, true); err != nil {
		return err
	}
	if err := validateRequiredText("listing", item.Listing); err != nil {
		return err
	}
	if err := validateJSONNullable("keywords", item.Keywords); err != nil {
		return err
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}},
		DoUpdates: clause.AssignmentColumns([]string{"publisher_id", "description", "keywords", "listing"}),
	}).Create(&item)

	err := classifyDBError(res.Error)
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "registry_plugins", "put")
	return err
}

// Delete removes one RegistryPlugin by name.
func (r *RegistryPluginRepo) Delete(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("name = ?", name).Delete(&RegistryPlugin{})
	err := classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "registry_plugins", "delete")
	return err
}

// ============================================================================
// 10. RegistryVersionRepo (`registry_versions`, global, cloud-only, composite PK)
// ============================================================================

// EncodeRegistryVersionID encodes a (name, version) pair as "<name>@<version>".
func EncodeRegistryVersionID(name, version string) string {
	return name + "@" + version
}

// ParseRegistryVersionID decodes an ID produced by EncodeRegistryVersionID.
func ParseRegistryVersionID(id string) (string, string, bool) {
	idx := strings.LastIndexByte(id, '@')
	if idx <= 0 || idx == len(id)-1 {
		return "", "", false
	}
	return id[:idx], id[idx+1:], true
}

func encodeRegistryVersionCursor(name, version string) string {
	return encodeCursor(name + "\x00" + version)
}

func decodeRegistryVersionCursor(raw string) (string, string, bool, error) {
	if strings.TrimSpace(raw) == "" {
		return "", "", false, nil
	}
	decoded, err := decodeCursor(raw)
	if err != nil {
		return "", "", false, err
	}
	parts := strings.Split(decoded, "\x00")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false, fmt.Errorf("%w: malformed registry version cursor", ports.ErrInvalidInput)
	}
	return parts[0], parts[1], true, nil
}

// RegistryVersionRepo implements ports.Repo[RegistryVersion] and typed version
// publication/revocation helpers over global `registry_versions`.
type RegistryVersionRepo struct{ store *Store }

// Get fetches one RegistryVersion by encoded "<name>@<version>" ID.
func (r *RegistryVersionRepo) Get(ctx context.Context, id string) (RegistryVersion, error) {
	name, version, ok := ParseRegistryVersionID(id)
	if !ok {
		return RegistryVersion{}, ports.ErrNotFound
	}
	return r.GetVersion(ctx, name, version)
}

// GetVersion fetches one RegistryVersion by (name, version).
func (r *RegistryVersionRepo) GetVersion(ctx context.Context, name, version string) (RegistryVersion, error) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(version) == "" {
		return RegistryVersion{}, ports.ErrNotFound
	}
	var row RegistryVersion
	if err := r.store.dbFor(ctx).Where("name = ? AND version = ?", name, version).First(&row).Error; err != nil {
		return RegistryVersion{}, classifyDBError(err)
	}
	return row, nil
}

// ListByPlugin returns a paginated list of versions published under plugin name.
func (r *RegistryVersionRepo) ListByPlugin(ctx context.Context, name string, opts ports.ListOpts) (ports.Page[RegistryVersion], error) {
	if strings.TrimSpace(name) == "" {
		return ports.Page[RegistryVersion]{}, nil
	}
	filter := make(map[string]string, len(opts.Filter)+1)
	for k, v := range opts.Filter {
		filter[k] = v
	}
	filter["name"] = name
	opts.Filter = filter
	return r.List(ctx, opts)
}

// RevokeVersion marks (name, version) revoked at revokedAt (defaults to store clock).
func (r *RegistryVersionRepo) RevokeVersion(ctx context.Context, name, version string, revokedAt time.Time) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(version) == "" {
		return ports.ErrNotFound
	}
	if revokedAt.IsZero() {
		revokedAt = r.store.nowUTC()
	} else {
		revokedAt = revokedAt.UTC()
	}
	res := r.store.dbFor(ctx).Model(&RegistryVersion{}).
		Where("name = ? AND version = ?", name, version).
		Updates(map[string]any{"revoked_at": revokedAt})
	err := classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "registry_versions", "revoke")
	return err
}

// List returns a cursor-paginated page of global RegistryVersion rows ordered
// by (name ASC, version ASC).
func (r *RegistryVersionRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RegistryVersion], error) {
	curName, curVer, hasCursor, err := decodeRegistryVersionCursor(opts.Cursor)
	if err != nil {
		return ports.Page[RegistryVersion]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&RegistryVersion{})
	if hasCursor {
		q = q.Where("(name > ?) OR (name = ? AND version > ?)", curName, curName, curVer)
	}
	if opts.Filter != nil {
		if v := opts.Filter["name"]; v != "" {
			q = q.Where("name = ?", v)
		}
		if v := opts.Filter["version"]; v != "" {
			q = q.Where("version = ?", v)
		}
		if v := opts.Filter["digest"]; v != "" {
			q = q.Where("digest = ?", v)
		}
		if raw, ok := opts.Filter["revoked"]; ok && strings.TrimSpace(raw) != "" {
			revoked, _, err := parseBoolFilter(raw)
			if err != nil {
				return ports.Page[RegistryVersion]{}, err
			}
			if revoked {
				q = q.Where("revoked_at IS NOT NULL")
			} else {
				q = q.Where("revoked_at IS NULL")
			}
		}
	}

	var rows []RegistryVersion
	if err := q.Order("name ASC, version ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[RegistryVersion]{}, classifyDBError(err)
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		next = encodeRegistryVersionCursor(last.Name, last.Version)
	}
	return ports.Page[RegistryVersion]{Items: rows, NextCursor: next}, nil
}

// Put idempotently upserts a RegistryVersion by (name, version).
func (r *RegistryVersionRepo) Put(ctx context.Context, item RegistryVersion) error {
	if err := validateRequiredText("name", item.Name); err != nil {
		return err
	}
	if err := validateRequiredText("version", item.Version); err != nil {
		return err
	}
	if err := validateRequiredText("digest", item.Digest); err != nil {
		return err
	}
	if len(item.Signature) == 0 {
		return fmt.Errorf("%w: signature is required", ports.ErrInvalidInput)
	}
	if err := validateRequiredText("blob_sha", item.BlobSHA); err != nil {
		return err
	}
	if err := validateJSONNotNull("permissions", item.Permissions); err != nil {
		return err
	}
	if item.PriceMicros < 0 {
		return fmt.Errorf("%w: price_micros must be non-negative", ports.ErrInvalidInput)
	}
	if len(strings.TrimSpace(string(item.Permissions))) == 0 {
		item.Permissions = JSONRaw("{}")
	}
	item.RevokedAt = utcTimePtr(item.RevokedAt)
	if item.PublishedAt.IsZero() {
		item.PublishedAt = r.store.nowUTC()
	} else {
		item.PublishedAt = item.PublishedAt.UTC()
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "name"}, {Name: "version"}},
		DoUpdates: clause.AssignmentColumns([]string{"digest", "signature", "blob_sha", "permissions", "price_micros", "revoked_at", "published_at"}),
	}).Create(&item)

	err := classifyDBError(res.Error)
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "registry_versions", "put")
	return err
}

// Delete removes one RegistryVersion by encoded "<name>@<version>" ID.
func (r *RegistryVersionRepo) Delete(ctx context.Context, id string) error {
	name, version, ok := ParseRegistryVersionID(id)
	if !ok {
		return ports.ErrNotFound
	}
	return r.DeleteVersion(ctx, name, version)
}

// DeleteVersion removes one RegistryVersion by (name, version).
func (r *RegistryVersionRepo) DeleteVersion(ctx context.Context, name, version string) error {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(version) == "" {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("name = ? AND version = ?", name, version).Delete(&RegistryVersion{})
	err := classifyDBError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logEvent(ctx, "", "", "", outcomeForErr(err), "registry_versions", "delete")
	return err
}
