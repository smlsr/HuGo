package capabilities

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL 17 stdlib driver.
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the structured log event name for CAP-DB-SCHEMA operations.
	LogEvent = "cap.cap_db_schema"

	serviceName = "capabilities-store"

	// Repo registry names registered by WireCloud on app.App.Repos.
	RepoNameSkillFiles           = "skill_files"
	RepoNameSkillScriptApprovals = "skill_script_approvals"
	RepoNameAssignmentPayloads   = "assignment_payloads"
	RepoNameKnowledgeEntries     = "knowledge_entries"
	RepoNameCredentials          = "credentials"
	RepoNameCredentialGrants     = "credential_grants"

	defaultPageLimit    = 50
	maxPageLimit        = 200
	ulidCharLen         = 26
	maxSkillBundleFiles = 50
	maxSkillBundleBytes = 10 * 1024 * 1024
)

// Option configures Store construction.
type Option func(*storeConfig)

type storeConfig struct {
	logger *slog.Logger
	clock  ports.Clock
	blobs  ports.Blobs
}

// WithLogger attaches a structured logger to the store.
func WithLogger(l *slog.Logger) Option {
	return func(c *storeConfig) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithClock overrides the store's UTC wall clock.
func WithClock(clk ports.Clock) Option {
	return func(c *storeConfig) {
		if clk != nil {
			c.clock = clk
		}
	}
}

// WithBlobs attaches a content-addressed blob store used by SkillFileRepo.Materialize.
func WithBlobs(b ports.Blobs) Option {
	return func(c *storeConfig) {
		c.blobs = b
	}
}

// Store coordinates transactions and exposes repositories for all CAP-DB-SCHEMA
// tables (0009_capabilities.sql and bot/0002_capabilities.sql).
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	ownConn bool
	dialect Dialect
	logger  *slog.Logger
	clock   ports.Clock
	blobs   ports.Blobs

	skillFiles           *SkillFileRepo
	skillScriptApprovals *SkillScriptApprovalRepo
	assignmentPayloads   *AssignmentPayloadRepo
	knowledge            *KnowledgeRepo
	credentials          *CredentialRepo
}

var _ ports.Tx = (*Store)(nil)

type txCtxKey struct {
	store *Store
}

// Open opens a PostgreSQL 17 or pure-Go SQLite database and builds a Store.
func Open(ctx context.Context, dialect Dialect, dsn string, opts ...Option) (*Store, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, fmt.Errorf("%w: database dsn is required", ports.ErrInvalidInput)
	}
	var driverName string
	switch dialect {
	case DialectPostgres:
		driverName = "pgx"
	case DialectSQLite:
		driverName = sqliteDriverName
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	sqlDB, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("capabilities: open %s: %s", dialect, classifyOpenError(err))
	}
	if dialect == DialectSQLite {
		sqlDB.SetMaxOpenConns(1)
		if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON;"); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("capabilities: enable sqlite foreign_keys: %s", classifyOpenError(err))
		}
		if _, err := sqlDB.ExecContext(ctx, "PRAGMA busy_timeout = 5000;"); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("capabilities: set sqlite busy_timeout: %s", classifyOpenError(err))
		}
	}
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("capabilities: ping %s: %s", dialect, classifyOpenError(err))
	}

	store, err := New(sqlDB, dialect, opts...)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	store.ownConn = true
	return store, nil
}

// New wraps an existing *sql.DB with GORM and constructs a Store.
func New(sqlDB *sql.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if sqlDB == nil {
		return nil, fmt.Errorf("%w: nil *sql.DB", ports.ErrInvalidInput)
	}
	var dialector gorm.Dialector
	switch dialect {
	case DialectPostgres:
		dialector = postgres.New(postgres.Config{
			Conn:                 sqlDB,
			PreferSimpleProtocol: false,
		})
	case DialectSQLite:
		dialector = sqliteDialector{Conn: sqlDB}
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	db, err := gorm.Open(dialector, &gorm.Config{
		Logger:         gormlogger.Discard,
		TranslateError: true,
		NowFunc:        func() time.Time { return time.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("capabilities: open gorm (%s): %s", dialect, classifyOpenError(err))
	}
	return NewFromGORM(db, dialect, opts...)
}

// NewFromGORM constructs a Store from an existing *gorm.DB.
func NewFromGORM(db *gorm.DB, dialect Dialect, opts ...Option) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: nil *gorm.DB", ports.ErrInvalidInput)
	}
	switch dialect {
	case DialectPostgres, DialectSQLite:
	default:
		return nil, fmt.Errorf("%w: unsupported dialect %q", ports.ErrInvalidInput, dialect)
	}

	cfg := storeConfig{
		clock: ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	sqlDB, _ := db.DB()
	s := &Store{
		db:      db,
		sqlDB:   sqlDB,
		dialect: dialect,
		logger:  cfg.logger,
		clock:   cfg.clock,
		blobs:   cfg.blobs,
	}
	s.skillFiles = &SkillFileRepo{store: s}
	s.skillScriptApprovals = &SkillScriptApprovalRepo{store: s}
	s.assignmentPayloads = &AssignmentPayloadRepo{store: s}
	s.knowledge = &KnowledgeRepo{store: s}
	s.credentials = &CredentialRepo{store: s}
	return s, nil
}

// Close closes the underlying database pool if owned by Store.
func (s *Store) Close() error {
	if s == nil || !s.ownConn || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

// Dialect returns the active SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// SkillFiles returns the tenant-scoped skill bundle files repository.
func (s *Store) SkillFiles() *SkillFileRepo { return s.skillFiles }

// SkillScriptApprovals returns the tenant-scoped skill script approval repository.
func (s *Store) SkillScriptApprovals() *SkillScriptApprovalRepo { return s.skillScriptApprovals }

// AssignmentPayloads returns the tenant-scoped repository for expanded A2A assignment columns.
func (s *Store) AssignmentPayloads() *AssignmentPayloadRepo { return s.assignmentPayloads }

// Knowledge returns the tenant-scoped layered knowledge repository.
func (s *Store) Knowledge() *KnowledgeRepo { return s.knowledge }

// Credentials returns the tenant-scoped credential and grant repository.
func (s *Store) Credentials() *CredentialRepo { return s.credentials }

// InTx executes fn inside a SQL transaction (or nested savepoint when already
// inside an active transaction for this Store). Errors and panics roll back.
func (s *Store) InTx(ctx context.Context, fn func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return fmt.Errorf("%w: nil transaction callback", ports.ErrInvalidInput)
	}
	parent := s.dbFor(ctx)
	return parent.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, txCtxKey{store: s}, tx)
		return fn(txCtx)
	})
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if ctx != nil {
		if tx, ok := ctx.Value(txCtxKey{store: s}).(*gorm.DB); ok && tx != nil {
			return tx.WithContext(ctx)
		}
		return s.db.WithContext(ctx)
	}
	return s.db
}

func (s *Store) now() time.Time {
	return normalizeTime(s.clock.Now())
}

func (s *Store) logEvent(ctx context.Context, accountID, botID, runID, outcome, table, op string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("service", serviceName),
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

// WireCloud registers the Postgres-backed 0009_capabilities repositories onto
// hugo-cloud's App container when Postgres is configured for the active role.
func WireCloud(a *app.App) {
	if a == nil || !a.Config.Role.UsesPostgres() || strings.TrimSpace(a.Config.DatabaseURL) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store, err := Open(ctx, DialectPostgres, a.Config.DatabaseURL, WithLogger(a.Logger), WithClock(a.Clock), WithBlobs(a.Blobs))
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error(
				LogEvent,
				slog.String("service", serviceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "open_failed"),
				slog.String("dialect", string(DialectPostgres)),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		a.AddReadinessCheck("store_capabilities", func(context.Context) error {
			return err
		})
		return
	}

	a.AddCloser(func(context.Context) error { return store.Close() })
	if a.Tx == nil {
		a.Tx = store
	}
	if a.Repos != nil {
		a.Repos.Register(RepoNameSkillFiles, store.SkillFiles())
		a.Repos.Register(RepoNameSkillScriptApprovals, store.SkillScriptApprovals())
		a.Repos.Register(RepoNameAssignmentPayloads, store.AssignmentPayloads())
		a.Repos.Register(RepoNameKnowledgeEntries, store.Knowledge())
		a.Repos.Register(RepoNameCredentials, store.Credentials())
		a.Repos.Register(RepoNameCredentialGrants, store.Credentials())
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
	return validateChar26(field, *value, true)
}

func requireAccountID(ctx context.Context) (string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if err := validateChar26("account_id", acct, true); err != nil {
		return "", err
	}
	return acct, nil
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return defaultPageLimit
	}
	if limit > maxPageLimit {
		return maxPageLimit
	}
	return limit
}

func encodeCursor(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

func decodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return string(b), nil
}

func escapeLike(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(strings.ToLower(q))
}

func isDuplicateErr(err error) bool {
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
		switch coded.Code() {
		case sqliteErrPrimaryKey, sqliteErrUnique:
			return true
		}
	}
	return false
}

func isForeignKeyErr(err error) bool {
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
	if errors.As(err, &coded) && coded.Code() == sqliteErrForeignKey {
		return true
	}
	return false
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if isDuplicateErr(err) {
		return fmt.Errorf("%w: %v", ports.ErrConflict, err)
	}
	if isForeignKeyErr(err) {
		return fmt.Errorf("%w: foreign key violation", ports.ErrNotFound)
	}
	return err
}

func verifySkillOwned(db *gorm.DB, accountID, skillID string) error {
	var count int64
	if err := db.Table("skills").Where("id = ? AND account_id = ?", skillID, accountID).Count(&count).Error; err != nil {
		return mapDBError(err)
	}
	if count == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func verifyBotOwned(db *gorm.DB, accountID, botID string) error {
	var count int64
	if err := db.Table("bots").Where("id = ? AND account_id = ?", botID, accountID).Count(&count).Error; err != nil {
		return mapDBError(err)
	}
	if count == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 1. SkillFileRepo (`skill_files`) ---

// SkillFileRepo implements ports.SkillFileRepo and ports.Repo[SkillFile].
type SkillFileRepo struct {
	store *Store
}

var (
	_ ports.SkillFileRepo   = (*SkillFileRepo)(nil)
	_ ports.Repo[SkillFile] = (*SkillFileRepo)(nil)
)

// SkillFileKey formats the composite primary key used by ports.Repo[SkillFile].
func SkillFileKey(skillID string, revision int, relPath string) string {
	return fmt.Sprintf("%s:%d:%s", skillID, revision, relPath)
}

// ParseSkillFileKey parses a composite key produced by SkillFileKey.
func ParseSkillFileKey(id string) (skillID string, revision int, relPath string, err error) {
	parts := strings.SplitN(id, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", 0, "", fmt.Errorf("%w: invalid skill_file key", ports.ErrInvalidInput)
	}
	rev, convErr := strconv.Atoi(parts[1])
	if convErr != nil || rev < 1 {
		return "", 0, "", fmt.Errorf("%w: invalid skill_file revision in key", ports.ErrInvalidInput)
	}
	if err := ports.ValidateSkillFilePath(parts[2]); err != nil {
		return "", 0, "", err
	}
	return parts[0], rev, parts[2], nil
}

func (r *SkillFileRepo) ListFiles(ctx context.Context, skillID string, rev int) ([]ports.SkillFile, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateChar26("skill_id", skillID, true); err != nil {
		return nil, err
	}
	if rev < 1 {
		return nil, fmt.Errorf("%w: revision must be >= 1", ports.ErrInvalidInput)
	}

	var rows []SkillFile
	err = r.store.dbFor(ctx).
		Where("account_id = ? AND skill_id = ? AND revision = ?", acct, skillID, rev).
		Order("path ASC").
		Find(&rows).Error
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]ports.SkillFile, len(rows))
	for i := range rows {
		out[i] = rows[i].toPort()
	}
	return out, nil
}

func (r *SkillFileRepo) GetFile(ctx context.Context, skillID string, rev int, relPath string) (ports.SkillFile, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.SkillFile{}, err
	}
	if err := validateChar26("skill_id", skillID, true); err != nil {
		return ports.SkillFile{}, err
	}
	if rev < 1 {
		return ports.SkillFile{}, fmt.Errorf("%w: revision must be >= 1", ports.ErrInvalidInput)
	}
	if err := ports.ValidateSkillFilePath(relPath); err != nil {
		return ports.SkillFile{}, err
	}

	var row SkillFile
	err = r.store.dbFor(ctx).
		Where("account_id = ? AND skill_id = ? AND revision = ? AND path = ?", acct, skillID, rev, relPath).
		Take(&row).Error
	if err != nil {
		return ports.SkillFile{}, mapDBError(err)
	}
	return row.toPort(), nil
}

func (r *SkillFileRepo) PutFile(ctx context.Context, file ports.SkillFile) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("skill_id", file.SkillID, true); err != nil {
		return err
	}
	if file.Revision < 1 {
		return fmt.Errorf("%w: revision must be >= 1", ports.ErrInvalidInput)
	}
	if err := ports.ValidateSkillFilePath(file.Path); err != nil {
		return err
	}
	if strings.TrimSpace(file.BlobSHA) == "" || strings.TrimSpace(file.SHA256) == "" {
		return fmt.Errorf("%w: blob_sha and sha256 are required", ports.ErrInvalidInput)
	}
	if file.Size < 0 || file.Size > maxSkillBundleBytes {
		return fmt.Errorf("%w: file size %d out of bounds", ports.ErrInvalidInput, file.Size)
	}
	if strings.TrimSpace(file.ContentType) == "" {
		file.ContentType = "application/octet-stream"
	}

	row := skillFileFromPort(file)
	row.AccountID = acct
	if row.CreatedAt.IsZero() {
		row.CreatedAt = r.store.now()
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := verifySkillOwned(tx, acct, row.SkillID); err != nil {
			return err
		}

		// Enforce bundle limits (<= 50 files, <= 10 MiB total) atomically.
		var existing []SkillFile
		if err := tx.Select("path", "size").
			Where("account_id = ? AND skill_id = ? AND revision = ?", acct, row.SkillID, row.Revision).
			Find(&existing).Error; err != nil {
			return mapDBError(err)
		}
		var totalBytes int64
		fileCount := 0
		for _, ex := range existing {
			if ex.Path == row.Path {
				continue
			}
			fileCount++
			totalBytes += ex.Size
		}
		if fileCount+1 > maxSkillBundleFiles {
			return fmt.Errorf("%w: skill bundle exceeds %d files", ports.ErrInvalidInput, maxSkillBundleFiles)
		}
		if totalBytes+row.Size > maxSkillBundleBytes {
			return fmt.Errorf("%w: skill bundle exceeds %d bytes", ports.ErrInvalidInput, maxSkillBundleBytes)
		}

		// Upsert conditionally on tenant ownership so cross-tenant PK collisions return ErrConflict.
		res := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "skill_id"}, {Name: "revision"}, {Name: "path"}},
			DoUpdates: clause.Assignments(map[string]any{
				"blob_sha":     row.BlobSHA,
				"size":         row.Size,
				"content_type": row.ContentType,
				"executable":   row.Executable,
				"sha256":       row.SHA256,
			}),
			TargetWhere: clause.Where{},
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Expr{SQL: "skill_files.account_id = ?", Vars: []any{acct}},
				},
			},
		}).Create(&row)
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: skill_file owned by another tenant", ports.ErrConflict)
		}
		return nil
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "", "", "error", "skill_files", "put")
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "skill_files", "put")
	return nil
}

func (r *SkillFileRepo) DeleteFile(ctx context.Context, skillID string, rev int, relPath string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("skill_id", skillID, true); err != nil {
		return err
	}
	if rev < 1 {
		return fmt.Errorf("%w: revision must be >= 1", ports.ErrInvalidInput)
	}
	if err := ports.ValidateSkillFilePath(relPath); err != nil {
		return err
	}

	res := r.store.dbFor(ctx).
		Where("account_id = ? AND skill_id = ? AND revision = ? AND path = ?", acct, skillID, rev, relPath).
		Delete(&SkillFile{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "skill_files", "delete")
	return nil
}

func (r *SkillFileRepo) Materialize(ctx context.Context, skillID string, rev int, destDir string) (string, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(destDir) == "" {
		return "", fmt.Errorf("%w: destDir is required", ports.ErrInvalidInput)
	}
	if err := verifySkillOwned(r.store.dbFor(ctx), acct, skillID); err != nil {
		return "", err
	}
	files, err := r.ListFiles(ctx, skillID, rev)
	if err != nil {
		return "", err
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", fmt.Errorf("capabilities: resolve destDir: %w", err)
	}
	if err := os.MkdirAll(absDest, 0o750); err != nil {
		return "", fmt.Errorf("capabilities: create destDir: %w", err)
	}

	for _, f := range files {
		if err := ports.ValidateSkillFilePath(f.Path); err != nil {
			return "", err
		}
		target := filepath.Join(absDest, filepath.FromSlash(f.Path))
		rel, err := filepath.Rel(absDest, target)
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return "", fmt.Errorf("%w: path escapes destDir", ports.ErrInvalidInput)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
			return "", fmt.Errorf("capabilities: mkdir parent: %w", err)
		}

		var data []byte
		if r.store.blobs != nil {
			rc, _, err := r.store.blobs.Get(ctx, f.BlobSHA)
			if err != nil {
				return "", fmt.Errorf("capabilities: read blob for %s: %w", f.Path, err)
			}
			b, readErr := io.ReadAll(rc)
			_ = rc.Close()
			if readErr != nil {
				return "", fmt.Errorf("capabilities: stream blob for %s: %w", f.Path, readErr)
			}
			sum := sha256.Sum256(b)
			if hex.EncodeToString(sum[:]) != strings.ToLower(f.SHA256) {
				return "", fmt.Errorf("%w: sha256 mismatch for %s", ports.ErrConflict, f.Path)
			}
			data = b
		} else if f.Size > 0 {
			return "", fmt.Errorf("%w: blob store not configured for materialize", ports.ErrInvalidInput)
		}

		mode := os.FileMode(0o600)
		if f.Executable {
			mode = 0o700
		}
		if err := os.WriteFile(target, data, mode); err != nil {
			return "", fmt.Errorf("capabilities: write materialized file %s: %w", f.Path, err)
		}
	}

	digest := ports.ComputeSkillBundleDigest(files)
	r.store.logEvent(ctx, acct, "", "", "ok", "skill_files", "materialize")
	return digest, nil
}

// Get satisfies ports.Repo[SkillFile] using composite key `<skillID>:<revision>:<path>`.
func (r *SkillFileRepo) Get(ctx context.Context, id string) (SkillFile, error) {
	if _, err := requireAccountID(ctx); err != nil {
		return SkillFile{}, err
	}
	skillID, rev, relPath, err := ParseSkillFileKey(id)
	if err != nil {
		return SkillFile{}, ports.ErrNotFound
	}
	f, err := r.GetFile(ctx, skillID, rev, relPath)
	if err != nil {
		return SkillFile{}, err
	}
	return skillFileFromPort(f), nil
}

// List satisfies ports.Repo[SkillFile] with deterministic ordering and optional filters (`skill_id`, `revision`, `path`).
func (r *SkillFileRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[SkillFile], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[SkillFile]{}, err
	}
	afterKey, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[SkillFile]{}, err
	}
	limit := clampLimit(opts.Limit)

	q := r.store.dbFor(ctx).Model(&SkillFile{}).Where("account_id = ?", acct)
	if v := opts.Filter["skill_id"]; v != "" {
		q = q.Where("skill_id = ?", v)
	}
	if v := opts.Filter["revision"]; v != "" {
		rev, convErr := strconv.Atoi(v)
		if convErr != nil {
			return ports.Page[SkillFile]{}, fmt.Errorf("%w: invalid revision filter", ports.ErrInvalidInput)
		}
		q = q.Where("revision = ?", rev)
	}
	if v := opts.Filter["path"]; v != "" {
		q = q.Where("path = ?", v)
	}
	if v := opts.Filter["content_type"]; v != "" {
		q = q.Where("content_type = ?", v)
	}
	if afterKey != "" {
		skillID, rev, relPath, parseErr := ParseSkillFileKey(afterKey)
		if parseErr != nil {
			return ports.Page[SkillFile]{}, fmt.Errorf("%w: invalid skill_file cursor", ports.ErrInvalidInput)
		}
		q = q.Where(
			"(skill_id > ?) OR (skill_id = ? AND revision > ?) OR (skill_id = ? AND revision = ? AND path > ?)",
			skillID, skillID, rev, skillID, rev, relPath,
		)
	}

	var rows []SkillFile
	if err := q.Order("skill_id ASC, revision ASC, path ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[SkillFile]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		last := rows[limit-1]
		nextCursor = encodeCursor(SkillFileKey(last.SkillID, last.Revision, last.Path))
		rows = rows[:limit]
	}
	return ports.Page[SkillFile]{Items: rows, NextCursor: nextCursor}, nil
}

// Put satisfies ports.Repo[SkillFile].
func (r *SkillFileRepo) Put(ctx context.Context, v SkillFile) error {
	return r.PutFile(ctx, v.toPort())
}

// Delete satisfies ports.Repo[SkillFile] using composite key `<skillID>:<revision>:<path>`.
func (r *SkillFileRepo) Delete(ctx context.Context, id string) error {
	if _, err := requireAccountID(ctx); err != nil {
		return err
	}
	skillID, rev, relPath, err := ParseSkillFileKey(id)
	if err != nil {
		return ports.ErrNotFound
	}
	return r.DeleteFile(ctx, skillID, rev, relPath)
}

// --- 2. SkillScriptApprovalRepo (`skill_script_approvals`) ---

// SkillScriptApprovalRepo implements ports.SkillScriptApprovalRepo and
// ports.Repo[SkillScriptApproval].
type SkillScriptApprovalRepo struct {
	store *Store
}

var (
	_ ports.SkillScriptApprovalRepo   = (*SkillScriptApprovalRepo)(nil)
	_ ports.Repo[SkillScriptApproval] = (*SkillScriptApprovalRepo)(nil)
)

func (r *SkillScriptApprovalRepo) Lookup(ctx context.Context, skillID, scriptPath, scriptSHA256 string) (ports.SkillScriptApproval, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.SkillScriptApproval{}, err
	}
	if err := validateChar26("skill_id", skillID, true); err != nil {
		return ports.SkillScriptApproval{}, err
	}
	if err := ports.ValidateSkillFilePath(scriptPath); err != nil {
		return ports.SkillScriptApproval{}, err
	}
	if strings.TrimSpace(scriptSHA256) == "" {
		return ports.SkillScriptApproval{}, fmt.Errorf("%w: script_sha256 is required", ports.ErrInvalidInput)
	}

	var row SkillScriptApproval
	err = r.store.dbFor(ctx).
		Where("account_id = ? AND skill_id = ? AND script_path = ? AND script_sha256 = ? AND revoked_at IS NULL", acct, skillID, scriptPath, scriptSHA256).
		Order("approved_at DESC, id DESC").
		Take(&row).Error
	if err != nil {
		return ports.SkillScriptApproval{}, mapDBError(err)
	}
	return row.toPort(), nil
}

func (r *SkillScriptApprovalRepo) Record(ctx context.Context, approval ports.SkillScriptApproval) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", approval.ID, false); err != nil {
		return err
	}
	if err := validateChar26("skill_id", approval.SkillID, true); err != nil {
		return err
	}
	if err := ports.ValidateSkillFilePath(approval.ScriptPath); err != nil {
		return err
	}
	if !strings.HasPrefix(approval.ScriptPath, "scripts/") {
		return fmt.Errorf("%w: script_path must be under scripts/", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(approval.ScriptSHA256) == "" {
		return fmt.Errorf("%w: script_sha256 is required", ports.ErrInvalidInput)
	}
	if !approval.Runtime.Valid() {
		return fmt.Errorf("%w: invalid runtime %q", ports.ErrInvalidInput, approval.Runtime)
	}
	if err := validateChar26("approved_by", approval.ApprovedBy, true); err != nil {
		return err
	}

	row := skillApprovalFromPort(approval)
	row.AccountID = acct
	if row.ID == "" {
		row.ID = NewULID()
	}
	if row.ApprovedAt.IsZero() {
		row.ApprovedAt = r.store.now()
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := verifySkillOwned(tx, acct, row.SkillID); err != nil {
			return err
		}
		res := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"skill_id":      row.SkillID,
				"script_path":   row.ScriptPath,
				"script_sha256": row.ScriptSHA256,
				"runtime":       row.Runtime,
				"approved_by":   row.ApprovedBy,
				"approved_at":   row.ApprovedAt,
				"revoked_at":    row.RevokedAt,
			}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Expr{SQL: "skill_script_approvals.account_id = ?", Vars: []any{acct}},
				},
			},
		}).Create(&row)
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("%w: approval owned by another tenant", ports.ErrConflict)
		}
		return nil
	})
	if err != nil {
		r.store.logEvent(ctx, acct, "", "", "error", "skill_script_approvals", "record")
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "skill_script_approvals", "record")
	return nil
}

func (r *SkillScriptApprovalRepo) Revoke(ctx context.Context, approvalID string, revokedAt time.Time) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", approvalID, true); err != nil {
		return err
	}
	if revokedAt.IsZero() {
		revokedAt = r.store.now()
	} else {
		revokedAt = normalizeTime(revokedAt)
	}

	res := r.store.dbFor(ctx).Model(&SkillScriptApproval{}).
		Where("id = ? AND account_id = ?", approvalID, acct).
		Update("revoked_at", revokedAt)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "skill_script_approvals", "revoke")
	return nil
}

func (r *SkillScriptApprovalRepo) ListBySkill(ctx context.Context, skillID string) ([]ports.SkillScriptApproval, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateChar26("skill_id", skillID, true); err != nil {
		return nil, err
	}

	var rows []SkillScriptApproval
	err = r.store.dbFor(ctx).
		Where("account_id = ? AND skill_id = ?", acct, skillID).
		Order("approved_at DESC, id DESC").
		Find(&rows).Error
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]ports.SkillScriptApproval, len(rows))
	for i := range rows {
		out[i] = rows[i].toPort()
	}
	return out, nil
}

// Get satisfies ports.Repo[SkillScriptApproval].
func (r *SkillScriptApprovalRepo) Get(ctx context.Context, id string) (SkillScriptApproval, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return SkillScriptApproval{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return SkillScriptApproval{}, ports.ErrNotFound
	}
	var row SkillScriptApproval
	err = r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Take(&row).Error
	if err != nil {
		return SkillScriptApproval{}, mapDBError(err)
	}
	return row, nil
}

// List satisfies ports.Repo[SkillScriptApproval].
func (r *SkillScriptApprovalRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[SkillScriptApproval], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[SkillScriptApproval]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[SkillScriptApproval]{}, err
	}
	limit := clampLimit(opts.Limit)

	q := r.store.dbFor(ctx).Model(&SkillScriptApproval{}).Where("account_id = ?", acct)
	if v := opts.Filter["skill_id"]; v != "" {
		q = q.Where("skill_id = ?", v)
	}
	if v := opts.Filter["runtime"]; v != "" {
		q = q.Where("runtime = ?", v)
	}
	if v := opts.Filter["script_path"]; v != "" {
		q = q.Where("script_path = ?", v)
	}
	if v := opts.Filter["script_sha256"]; v != "" {
		q = q.Where("script_sha256 = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	var rows []SkillScriptApproval
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[SkillScriptApproval]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[SkillScriptApproval]{Items: rows, NextCursor: nextCursor}, nil
}

// Put satisfies ports.Repo[SkillScriptApproval].
func (r *SkillScriptApprovalRepo) Put(ctx context.Context, v SkillScriptApproval) error {
	return r.Record(ctx, v.toPort())
}

// Delete satisfies ports.Repo[SkillScriptApproval].
func (r *SkillScriptApprovalRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&SkillScriptApproval{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 3. AssignmentPayloadRepo (`assignments` expanded columns, D-042) ---

// AssignmentPayloadRepo manages the 5 expand-only structured A2A columns on
// `assignments` (`payload`, `artifact_refs`, `result_data`, `result_artifacts`,
// `delegated_by_user_id`).
type AssignmentPayloadRepo struct {
	store *Store
}

// Get loads the expanded A2A payload columns for an assignment in the caller's tenant.
func (r *AssignmentPayloadRepo) Get(ctx context.Context, assignmentID string) (AssignmentPayload, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return AssignmentPayload{}, err
	}
	if err := validateChar26("id", assignmentID, true); err != nil {
		return AssignmentPayload{}, ports.ErrNotFound
	}

	var row AssignmentPayload
	err = r.store.dbFor(ctx).
		Select("id", "account_id", "payload", "artifact_refs", "result_data", "result_artifacts", "delegated_by_user_id").
		Where("id = ? AND account_id = ?", assignmentID, acct).
		Take(&row).Error
	if err != nil {
		return AssignmentPayload{}, mapDBError(err)
	}
	return row, nil
}

// Update persists the expanded A2A payload columns on an existing assignment in
// the caller's tenant.
func (r *AssignmentPayloadRepo) Update(ctx context.Context, p AssignmentPayload) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", p.ID, true); err != nil {
		return err
	}
	if err := validateOptionalChar26("delegated_by_user_id", p.DelegatedByUserID); err != nil {
		return err
	}
	for name, raw := range map[string]NullableJSONRaw{
		"payload":          p.Payload,
		"artifact_refs":    p.ArtifactRefs,
		"result_data":      p.ResultData,
		"result_artifacts": p.ResultArtifacts,
	} {
		if len(raw) > 0 && !json.Valid(raw) {
			return fmt.Errorf("%w: %s is not valid json", ports.ErrInvalidInput, name)
		}
	}

	res := r.store.dbFor(ctx).Table("assignments").
		Where("id = ? AND account_id = ?", p.ID, acct).
		Updates(map[string]any{
			"payload":              p.Payload,
			"artifact_refs":        p.ArtifactRefs,
			"result_data":          p.ResultData,
			"result_artifacts":     p.ResultArtifacts,
			"delegated_by_user_id": p.DelegatedByUserID,
		})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "assignments", "update_payload")
	return nil
}

// --- 4. KnowledgeRepo (`knowledge_entries` + `knowledge_revisions`) ---

// KnowledgeRepo implements ports.KnowledgeRepo, ports.Repo[ports.KnowledgeEntry],
// and ports.VersionedRepo[ports.KnowledgeEntry].
type KnowledgeRepo struct {
	store *Store
}

var (
	_ ports.KnowledgeRepo                       = (*KnowledgeRepo)(nil)
	_ ports.Repo[ports.KnowledgeEntry]          = (*KnowledgeRepo)(nil)
	_ ports.VersionedRepo[ports.KnowledgeEntry] = (*KnowledgeRepo)(nil)
)

func (r *KnowledgeRepo) ListByLayer(ctx context.Context, layer ports.KnowledgeLayer, scopeID string, opts ports.ListOpts) (ports.Page[ports.KnowledgeEntry], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, err
	}
	if layer != "" && !layer.Valid() {
		return ports.Page[ports.KnowledgeEntry]{}, fmt.Errorf("%w: invalid layer %q", ports.ErrInvalidInput, layer)
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, err
	}
	limit := clampLimit(opts.Limit)

	q := r.store.dbFor(ctx).Model(&KnowledgeEntry{}).Where("account_id = ?", acct)
	if layer != "" {
		q = q.Where("layer = ?", string(layer))
	}
	if scopeID != "" {
		q = q.Where("scope_id = ?", scopeID)
	}
	if v := opts.Filter["status"]; v != "" {
		q = q.Where("status = ?", v)
	}
	if v := opts.Filter["key"]; v != "" {
		q = q.Where(`"key" = ?`, v)
	}
	if v := opts.Filter["title"]; v != "" {
		q = q.Where("title = ?", v)
	}
	if v := opts.Filter["q"]; v != "" {
		pattern := "%" + escapeLike(v) + "%"
		q = q.Where(
			`(LOWER(title) LIKE ? ESCAPE '\' OR LOWER("key") LIKE ? ESCAPE '\' OR LOWER(content) LIKE ? ESCAPE '\')`,
			pattern, pattern, pattern,
		)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	var rows []KnowledgeEntry
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ports.KnowledgeEntry]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	items := make([]ports.KnowledgeEntry, len(rows))
	for i := range rows {
		items[i] = rows[i].toPort()
	}
	return ports.Page[ports.KnowledgeEntry]{Items: items, NextCursor: nextCursor}, nil
}

func (r *KnowledgeRepo) Get(ctx context.Context, id string) (ports.KnowledgeEntry, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	var row KnowledgeEntry
	err = r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Take(&row).Error
	if err != nil {
		return ports.KnowledgeEntry{}, mapDBError(err)
	}
	return row.toPort(), nil
}

func (r *KnowledgeRepo) GetByKey(ctx context.Context, layer ports.KnowledgeLayer, scopeID, key string) (ports.KnowledgeEntry, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if !layer.Valid() || strings.TrimSpace(scopeID) == "" || strings.TrimSpace(key) == "" {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: layer, scope_id, and key are required", ports.ErrInvalidInput)
	}
	var row KnowledgeEntry
	err = r.store.dbFor(ctx).
		Where(`account_id = ? AND layer = ? AND scope_id = ? AND "key" = ?`, acct, string(layer), scopeID, key).
		Take(&row).Error
	if err != nil {
		return ports.KnowledgeEntry{}, mapDBError(err)
	}
	return row.toPort(), nil
}

func (r *KnowledgeRepo) PutIfRev(
	ctx context.Context,
	entry ports.KnowledgeEntry,
	baseRev int64,
	revMeta ports.KnowledgeRevision,
) (ports.KnowledgeEntry, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if baseRev < 0 {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: baseRev must be >= 0", ports.ErrInvalidInput)
	}
	if err := validateChar26("id", entry.ID, false); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if !entry.Layer.Valid() {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: invalid layer %q", ports.ErrInvalidInput, entry.Layer)
	}
	if strings.TrimSpace(entry.ScopeID) == "" || strings.TrimSpace(entry.Key) == "" || strings.TrimSpace(entry.Title) == "" {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: scope_id, key, and title are required", ports.ErrInvalidInput)
	}
	if entry.Status == "" {
		entry.Status = ports.KnowledgeStatusActive
	}
	if !entry.Status.Valid() {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: invalid status %q", ports.ErrInvalidInput, entry.Status)
	}
	if err := validateOptionalChar26("source_run_id", entry.SourceRunID); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if err := validateOptionalChar26("source_bot_id", entry.SourceBotID); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if err := validateOptionalChar26("approved_by", entry.ApprovedBy); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	runID := revMeta.RunID
	if runID == nil {
		runID = entry.SourceRunID
	}
	if err := validateOptionalChar26("run_id", runID); err != nil {
		return ports.KnowledgeEntry{}, err
	}
	actor := revMeta.Actor
	if actor == "" {
		actor = entry.UpdatedBy
	}
	if strings.TrimSpace(actor) == "" {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: actor/updated_by is required", ports.ErrInvalidInput)
	}
	summary := revMeta.Summary

	var result ports.KnowledgeEntry
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		now := r.store.now()

		if baseRev == 0 {
			row := knowledgeEntryFromPort(entry)
			row.AccountID = acct
			if row.ID == "" {
				row.ID = NewULID()
			}
			row.Rev = 1
			row.UpdatedBy = actor
			row.CreatedAt = now
			row.UpdatedAt = now

			if err := tx.Create(&row).Error; err != nil {
				return mapDBError(err)
			}
			revID := revMeta.ID
			if revID == "" {
				revID = NewULID()
			}
			rev := KnowledgeRevision{
				ID:        revID,
				AccountID: acct,
				EntryID:   row.ID,
				Layer:     row.Layer,
				ScopeID:   row.ScopeID,
				Key:       row.Key,
				Rev:       1,
				Before:    nil,
				After:     row.Content,
				Summary:   summary,
				RunID:     runID,
				Actor:     actor,
				CreatedAt: now,
			}
			if err := tx.Create(&rev).Error; err != nil {
				return mapDBError(err)
			}
			result = row.toPort()
			return nil
		}

		if entry.ID == "" {
			return fmt.Errorf("%w: id is required when baseRev > 0", ports.ErrInvalidInput)
		}
		var existing KnowledgeEntry
		if err := tx.Where("id = ? AND account_id = ?", entry.ID, acct).Take(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// Per ports.VersionedRepo & CAP-DB-SCHEMA AC3: non-zero baseRev on missing or
				// stale row must return ErrConflict without mutating anything.
				return ports.ErrConflict
			}
			return mapDBError(err)
		}
		if existing.Rev != baseRev {
			return ports.ErrConflict
		}

		nextRev := baseRev + 1
		res := tx.Model(&KnowledgeEntry{}).
			Where("id = ? AND account_id = ? AND rev = ?", existing.ID, acct, baseRev).
			Updates(map[string]any{
				"layer":         string(entry.Layer),
				"scope_id":      entry.ScopeID,
				"key":           entry.Key,
				"title":         entry.Title,
				"content":       entry.Content,
				"status":        string(entry.Status),
				"rev":           nextRev,
				"source_run_id": entry.SourceRunID,
				"source_bot_id": entry.SourceBotID,
				"updated_by":    actor,
				"approved_by":   entry.ApprovedBy,
				"updated_at":    now,
			})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}

		before := existing.Content
		revID := revMeta.ID
		if revID == "" {
			revID = NewULID()
		}
		rev := KnowledgeRevision{
			ID:        revID,
			AccountID: acct,
			EntryID:   existing.ID,
			Layer:     string(entry.Layer),
			ScopeID:   entry.ScopeID,
			Key:       entry.Key,
			Rev:       nextRev,
			Before:    &before,
			After:     entry.Content,
			Summary:   summary,
			RunID:     runID,
			Actor:     actor,
			CreatedAt: now,
		}
		if err := tx.Create(&rev).Error; err != nil {
			return mapDBError(err)
		}

		existing.Layer = string(entry.Layer)
		existing.ScopeID = entry.ScopeID
		existing.Key = entry.Key
		existing.Title = entry.Title
		existing.Content = entry.Content
		existing.Status = string(entry.Status)
		existing.Rev = nextRev
		existing.SourceRunID = entry.SourceRunID
		existing.SourceBotID = entry.SourceBotID
		existing.UpdatedBy = actor
		existing.ApprovedBy = entry.ApprovedBy
		existing.UpdatedAt = now
		result = existing.toPort()
		return nil
	})
	if err != nil {
		outcome := "error"
		if errors.Is(err, ports.ErrConflict) {
			outcome = "conflict"
		}
		r.store.logEvent(ctx, acct, deref(entry.SourceBotID), deref(runID), outcome, "knowledge_entries", "put_if_rev")
		return ports.KnowledgeEntry{}, err
	}
	r.store.logEvent(ctx, acct, deref(result.SourceBotID), deref(runID), "ok", "knowledge_entries", "put_if_rev")
	return result, nil
}

func (r *KnowledgeRepo) Propose(ctx context.Context, entry ports.KnowledgeEntry, rev ports.KnowledgeRevision) (ports.KnowledgeEntry, error) {
	entry.Status = ports.KnowledgeStatusProposed
	return r.PutIfRev(ctx, entry, 0, rev)
}

func (r *KnowledgeRepo) ApproveProposal(ctx context.Context, id string, approverID string, expectedRev int64) (ports.KnowledgeEntry, error) {
	return r.decideProposal(ctx, id, expectedRev, approverID, ports.KnowledgeStatusActive, "proposal approved")
}

func (r *KnowledgeRepo) RejectProposal(ctx context.Context, id string, approverID string, expectedRev int64, reason string) (ports.KnowledgeEntry, error) {
	summary := "proposal rejected"
	if strings.TrimSpace(reason) != "" {
		summary = "proposal rejected: " + strings.TrimSpace(reason)
	}
	return r.decideProposal(ctx, id, expectedRev, approverID, ports.KnowledgeStatusRejected, summary)
}

func (r *KnowledgeRepo) decideProposal(
	ctx context.Context,
	id string,
	expectedRev int64,
	reviewerUserID string,
	nextStatus ports.KnowledgeStatus,
	summary string,
) (ports.KnowledgeEntry, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	if err := validateChar26("reviewer_user_id", reviewerUserID, true); err != nil {
		return ports.KnowledgeEntry{}, err
	}

	var result ports.KnowledgeEntry
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existing KnowledgeEntry
		if err := tx.Where("id = ? AND account_id = ?", id, acct).Take(&existing).Error; err != nil {
			return mapDBError(err)
		}
		if ports.KnowledgeStatus(existing.Status) != ports.KnowledgeStatusProposed || existing.Rev != expectedRev {
			return ports.ErrConflict
		}

		now := r.store.now()
		nextRev := existing.Rev + 1
		updates := map[string]any{
			"status":     string(nextStatus),
			"rev":        nextRev,
			"updated_by": reviewerUserID,
			"updated_at": now,
		}
		var approvedBy *string
		if nextStatus == ports.KnowledgeStatusActive {
			approver := reviewerUserID
			approvedBy = &approver
			updates["approved_by"] = approvedBy
		}
		res := tx.Model(&KnowledgeEntry{}).
			Where("id = ? AND account_id = ? AND status = ? AND rev = ?", id, acct, string(ports.KnowledgeStatusProposed), expectedRev).
			Updates(updates)
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}

		before := existing.Content
		rev := KnowledgeRevision{
			ID:        NewULID(),
			AccountID: acct,
			EntryID:   existing.ID,
			Layer:     existing.Layer,
			ScopeID:   existing.ScopeID,
			Key:       existing.Key,
			Rev:       nextRev,
			Before:    &before,
			After:     existing.Content,
			Summary:   summary,
			Actor:     reviewerUserID,
			CreatedAt: now,
		}
		if err := tx.Create(&rev).Error; err != nil {
			return mapDBError(err)
		}

		existing.Status = string(nextStatus)
		existing.Rev = nextRev
		existing.UpdatedBy = reviewerUserID
		existing.UpdatedAt = now
		if approvedBy != nil {
			existing.ApprovedBy = approvedBy
		}
		result = existing.toPort()
		return nil
	})
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	r.store.logEvent(ctx, acct, deref(result.SourceBotID), "", "ok", "knowledge_entries", string(nextStatus))
	return result, nil
}

func (r *KnowledgeRepo) Promote(ctx context.Context, sourceID string, targetLayer ports.KnowledgeLayer, targetScopeID, actor string) (ports.KnowledgeEntry, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if err := validateChar26("source_id", sourceID, true); err != nil {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	if !targetLayer.Valid() || strings.TrimSpace(targetScopeID) == "" || strings.TrimSpace(actor) == "" {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: targetLayer, targetScopeID, and actor are required", ports.ErrInvalidInput)
	}

	var result ports.KnowledgeEntry
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		src, err := r.Get(txCtx, sourceID)
		if err != nil {
			return err
		}
		status := ports.KnowledgeStatusActive
		if targetLayer == ports.KnowledgeLayerGlobal {
			status = ports.KnowledgeStatusProposed
		}

		summary := fmt.Sprintf("promoted from %s:%s", src.Layer, src.ID)
		revMeta := ports.KnowledgeRevision{
			Summary: summary,
			RunID:   src.SourceRunID,
			Actor:   actor,
		}
		existing, getErr := r.GetByKey(txCtx, targetLayer, targetScopeID, src.Key)
		if getErr == nil {
			existing.Title = src.Title
			existing.Content = src.Content
			existing.Status = status
			existing.SourceRunID = src.SourceRunID
			existing.SourceBotID = src.SourceBotID
			updated, putErr := r.PutIfRev(txCtx, existing, existing.Rev, revMeta)
			if putErr != nil {
				return putErr
			}
			result = updated
			return nil
		}
		if !errors.Is(getErr, ports.ErrNotFound) {
			return getErr
		}

		promoted := ports.KnowledgeEntry{
			Layer:       targetLayer,
			ScopeID:     targetScopeID,
			Key:         src.Key,
			Title:       src.Title,
			Content:     src.Content,
			Status:      status,
			SourceRunID: src.SourceRunID,
			SourceBotID: src.SourceBotID,
			UpdatedBy:   actor,
		}
		created, putErr := r.PutIfRev(txCtx, promoted, 0, revMeta)
		if putErr != nil {
			return putErr
		}
		result = created
		return nil
	})
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	r.store.logEvent(ctx, acct, deref(result.SourceBotID), "", "ok", "knowledge_entries", "promote")
	return result, nil
}

func (r *KnowledgeRepo) ListRevisions(ctx context.Context, entryID string, opts ports.ListOpts) (ports.Page[ports.KnowledgeRevision], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	if err := validateChar26("entry_id", entryID, true); err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, ports.ErrNotFound
	}
	afterCur, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, err
	}
	limit := clampLimit(opts.Limit)

	q := r.store.dbFor(ctx).Model(&KnowledgeRevision{}).
		Where("account_id = ? AND entry_id = ?", acct, entryID)
	if afterCur != "" {
		revVal, convErr := strconv.ParseInt(afterCur, 10, 64)
		if convErr != nil {
			return ports.Page[ports.KnowledgeRevision]{}, fmt.Errorf("%w: invalid revision cursor", ports.ErrInvalidInput)
		}
		q = q.Where("rev < ?", revVal)
	}

	var rows []KnowledgeRevision
	if err := q.Order("rev DESC, id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ports.KnowledgeRevision]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(strconv.FormatInt(rows[limit-1].Rev, 10))
		rows = rows[:limit]
	}
	items := make([]ports.KnowledgeRevision, len(rows))
	for i := range rows {
		items[i] = rows[i].toPort()
	}
	return ports.Page[ports.KnowledgeRevision]{Items: items, NextCursor: nextCursor}, nil
}

func (r *KnowledgeRepo) Undo(ctx context.Context, entryID string, targetRev int64, actor string) (ports.KnowledgeEntry, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	if err := validateChar26("entry_id", entryID, true); err != nil {
		return ports.KnowledgeEntry{}, ports.ErrNotFound
	}
	if targetRev < 1 || strings.TrimSpace(actor) == "" {
		return ports.KnowledgeEntry{}, fmt.Errorf("%w: targetRev >= 1 and actor are required", ports.ErrInvalidInput)
	}

	var result ports.KnowledgeEntry
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		cur, err := r.Get(txCtx, entryID)
		if err != nil {
			return err
		}
		var revRow KnowledgeRevision
		if err := r.store.dbFor(txCtx).
			Where("account_id = ? AND entry_id = ? AND rev = ?", acct, entryID, targetRev).
			Take(&revRow).Error; err != nil {
			return mapDBError(err)
		}
		cur.Content = revRow.After
		updated, err := r.PutIfRev(txCtx, cur, cur.Rev, ports.KnowledgeRevision{
			Summary: fmt.Sprintf("undo to rev %d", targetRev),
			Actor:   actor,
		})
		if err != nil {
			return err
		}
		result = updated
		return nil
	})
	if err != nil {
		return ports.KnowledgeEntry{}, err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "knowledge_entries", "undo")
	return result, nil
}

func (r *KnowledgeRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := tx.Where("account_id = ? AND entry_id = ?", acct, id).Delete(&KnowledgeRevision{}).Error; err != nil {
			return mapDBError(err)
		}
		res := tx.Where("id = ? AND account_id = ?", id, acct).Delete(&KnowledgeEntry{})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "knowledge_entries", "delete")
	return nil
}

// List satisfies ports.Repo[ports.KnowledgeEntry].
func (r *KnowledgeRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.KnowledgeEntry], error) {
	layer := ports.KnowledgeLayer(opts.Filter["layer"])
	scopeID := opts.Filter["scope_id"]
	return r.ListByLayer(ctx, layer, scopeID, opts)
}

// Put satisfies ports.Repo[ports.KnowledgeEntry] via upsert (creating rev 1 or
// bumping rev if the caller owns the existing entry).
func (r *KnowledgeRepo) Put(ctx context.Context, v ports.KnowledgeEntry) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	return r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if v.ID != "" {
			var existing KnowledgeEntry
			err := tx.Where("id = ? AND account_id = ?", v.ID, acct).Take(&existing).Error
			if err == nil {
				_, putErr := r.PutIfRev(txCtx, v, existing.Rev, ports.KnowledgeRevision{
					Summary: "upsert",
					RunID:   v.SourceRunID,
					Actor:   v.UpdatedBy,
				})
				return putErr
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return mapDBError(err)
			}
		}
		_, putErr := r.PutIfRev(txCtx, v, 0, ports.KnowledgeRevision{
			Summary: "create",
			RunID:   v.SourceRunID,
			Actor:   v.UpdatedBy,
		})
		return putErr
	})
}

// PutIfVersion satisfies ports.VersionedRepo[ports.KnowledgeEntry] by delegating
// to PutIfRev.
func (r *KnowledgeRepo) PutIfVersion(ctx context.Context, v ports.KnowledgeEntry, baseVersion int64) error {
	_, err := r.PutIfRev(ctx, v, baseVersion, ports.KnowledgeRevision{
		Summary: "cas",
		RunID:   v.SourceRunID,
		Actor:   v.UpdatedBy,
	})
	return err
}

// --- 5. CredentialRepo (`credentials` + `credential_grants`) ---

// CredentialRepo manages encrypted credential records and per-bot grants.
// Plaintext envelope encryption/decryption belongs to CAP-VAULT-CORE; this
// repository stores only ciphertext + wrapped DEK bytes and never logs them.
type CredentialRepo struct {
	store *Store
}

var _ ports.Repo[Credential] = (*CredentialRepo)(nil)

func validateCredentialInput(c *Credential) error {
	if err := validateChar26("id", c.ID, false); err != nil {
		return err
	}
	if !ports.CredentialScope(c.Scope).Valid() {
		return fmt.Errorf("%w: invalid scope %q", ports.ErrInvalidInput, c.Scope)
	}
	if ports.CredentialScope(c.Scope) == ports.CredentialScopeUser {
		if c.OwnerUserID == nil || *c.OwnerUserID == "" {
			return fmt.Errorf("%w: owner_user_id is required for user scope", ports.ErrInvalidInput)
		}
		if err := validateChar26("owner_user_id", *c.OwnerUserID, true); err != nil {
			return err
		}
	} else if c.OwnerUserID != nil {
		if err := validateChar26("owner_user_id", *c.OwnerUserID, true); err != nil {
			return err
		}
	}
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("%w: name is required", ports.ErrInvalidInput)
	}
	if !ports.CredentialKind(c.Kind).Valid() {
		return fmt.Errorf("%w: invalid kind %q", ports.ErrInvalidInput, c.Kind)
	}
	if len(c.Ciphertext) == 0 || len(c.DEKWrapped) == 0 {
		return fmt.Errorf("%w: ciphertext and dek_wrapped are required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(c.KeyVersion) == "" {
		return fmt.Errorf("%w: key_version is required", ports.ErrInvalidInput)
	}
	if err := validateChar26("created_by", c.CreatedBy, true); err != nil {
		return err
	}
	if len(c.SitePatterns) == 0 {
		c.SitePatterns = JSONRaw("[]")
	} else if !json.Valid(c.SitePatterns) {
		return fmt.Errorf("%w: site_patterns must be valid json", ports.ErrInvalidInput)
	}
	if len(c.AllowedTools) == 0 {
		c.AllowedTools = JSONRaw("[]")
	} else if !json.Valid(c.AllowedTools) {
		return fmt.Errorf("%w: allowed_tools must be valid json", ports.ErrInvalidInput)
	}
	return nil
}

// Create inserts a new encrypted credential row (version = 1). Enforces unique
// active `(account_id, name) WHERE revoked_at IS NULL` -> ports.ErrConflict.
func (r *CredentialRepo) Create(ctx context.Context, c Credential) (Credential, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return Credential{}, err
	}
	if err := validateCredentialInput(&c); err != nil {
		return Credential{}, err
	}
	now := r.store.now()
	c.AccountID = acct
	if c.ID == "" {
		c.ID = NewULID()
	}
	if c.Version <= 0 {
		c.Version = 1
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	db := r.store.dbFor(ctx)
	if c.RevokedAt == nil {
		var existingID string
		err := db.Model(&Credential{}).
			Select("id").
			Where("account_id = ? AND name = ? AND revoked_at IS NULL", acct, c.Name).
			Take(&existingID).Error
		if err == nil {
			return Credential{}, ports.ErrConflict
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return Credential{}, mapDBError(err)
		}
	}
	insertDB := db
	if r.store.dialect == DialectPostgres {
		insertDB = insertDB.Clauses(clause.OnConflict{DoNothing: true})
	}
	res := insertDB.Create(&c)
	if res.Error != nil {
		return Credential{}, mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return Credential{}, ports.ErrConflict
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "credentials", "create")
	return c, nil
}

// Rotate atomically swaps ciphertext/wrapped DEK/key_version using optimistic
// concurrency on `version` (CAS). Returns ErrNotFound across tenants,
// ErrCredentialRevoked if already revoked, and ErrConflict on stale version.
func (r *CredentialRepo) Rotate(
	ctx context.Context,
	id string,
	expectedVersion int64,
	ciphertext, dekWrapped []byte,
	keyVersion string,
) (Credential, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return Credential{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return Credential{}, ports.ErrNotFound
	}
	if len(ciphertext) == 0 || len(dekWrapped) == 0 || strings.TrimSpace(keyVersion) == "" {
		return Credential{}, fmt.Errorf("%w: ciphertext, dek_wrapped, and key_version are required", ports.ErrInvalidInput)
	}

	var updated Credential
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existing Credential
		if err := tx.Where("id = ? AND account_id = ?", id, acct).Take(&existing).Error; err != nil {
			return mapDBError(err)
		}
		if existing.RevokedAt != nil {
			return ports.ErrCredentialRevoked
		}
		if existing.Version != expectedVersion {
			return ports.ErrConflict
		}

		now := r.store.now()
		nextVer := existing.Version + 1
		res := tx.Model(&Credential{}).
			Where("id = ? AND account_id = ? AND version = ? AND revoked_at IS NULL", id, acct, expectedVersion).
			Updates(map[string]any{
				"ciphertext":  ciphertext,
				"dek_wrapped": dekWrapped,
				"key_version": keyVersion,
				"rotated_at":  now,
				"version":     nextVer,
			})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		existing.Ciphertext = append([]byte(nil), ciphertext...)
		existing.DEKWrapped = append([]byte(nil), dekWrapped...)
		existing.KeyVersion = keyVersion
		existing.RotatedAt = &now
		existing.Version = nextVer
		updated = existing
		return nil
	})
	if err != nil {
		return Credential{}, err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "credentials", "rotate")
	return updated, nil
}

// Revoke marks a credential revoked (`revoked_at = now`). Re-creating a new
// credential with the same name is permitted afterward via the partial unique index.
func (r *CredentialRepo) Revoke(ctx context.Context, id string, revokedAt time.Time) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	if revokedAt.IsZero() {
		revokedAt = r.store.now()
	} else {
		revokedAt = normalizeTime(revokedAt)
	}
	res := r.store.dbFor(ctx).Model(&Credential{}).
		Where("id = ? AND account_id = ?", id, acct).
		Update("revoked_at", revokedAt)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "credentials", "revoke")
	return nil
}

// TouchLastUsed updates `last_used_at` for an active credential in the caller's tenant.
func (r *CredentialRepo) TouchLastUsed(ctx context.Context, id string, usedAt time.Time) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	if usedAt.IsZero() {
		usedAt = r.store.now()
	} else {
		usedAt = normalizeTime(usedAt)
	}
	res := r.store.dbFor(ctx).Model(&Credential{}).
		Where("id = ? AND account_id = ? AND revoked_at IS NULL", id, acct).
		Update("last_used_at", usedAt)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// SetBotGrants atomically replaces all bot grants for a credential after
// verifying both the credential and every botID belong to the caller's tenant.
func (r *CredentialRepo) SetBotGrants(ctx context.Context, credentialID string, botIDs []string, grantedBy string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("credential_id", credentialID, true); err != nil {
		return ports.ErrNotFound
	}
	if err := validateChar26("granted_by", grantedBy, true); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(botIDs))
	dedup := make([]string, 0, len(botIDs))
	for _, b := range botIDs {
		if err := validateChar26("bot_id", b, true); err != nil {
			return err
		}
		if _, dup := seen[b]; !dup {
			seen[b] = struct{}{}
			dedup = append(dedup, b)
		}
	}
	sort.Strings(dedup)

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var credCount int64
		if err := tx.Model(&Credential{}).Where("id = ? AND account_id = ?", credentialID, acct).Count(&credCount).Error; err != nil {
			return mapDBError(err)
		}
		if credCount == 0 {
			return ports.ErrNotFound
		}

		for _, botID := range dedup {
			if err := verifyBotOwned(tx, acct, botID); err != nil {
				return err
			}
		}

		if err := tx.Where("account_id = ? AND credential_id = ?", acct, credentialID).Delete(&CredentialGrant{}).Error; err != nil {
			return mapDBError(err)
		}

		now := r.store.now()
		for _, botID := range dedup {
			grant := CredentialGrant{
				ID:           NewULID(),
				AccountID:    acct,
				CredentialID: credentialID,
				BotID:        botID,
				GrantedBy:    grantedBy,
				CreatedAt:    now,
			}
			if err := tx.Create(&grant).Error; err != nil {
				return mapDBError(err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "credential_grants", "set_bot_grants")
	return nil
}

// ListGrants lists all per-bot grants for a credential in the caller's tenant.
func (r *CredentialRepo) ListGrants(ctx context.Context, credentialID string) ([]ports.CredentialGrant, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateChar26("credential_id", credentialID, true); err != nil {
		return nil, ports.ErrNotFound
	}
	var rows []CredentialGrant
	err = r.store.dbFor(ctx).
		Where("account_id = ? AND credential_id = ?", acct, credentialID).
		Order("bot_id ASC").
		Find(&rows).Error
	if err != nil {
		return nil, mapDBError(err)
	}
	out := make([]ports.CredentialGrant, len(rows))
	for i := range rows {
		out[i] = rows[i].toPort()
	}
	return out, nil
}

// GetMeta returns safe credential metadata (never ciphertext or DEK) plus
// granted bot IDs for a credential in the caller's tenant.
func (r *CredentialRepo) GetMeta(ctx context.Context, id string) (ports.CredentialMeta, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.CredentialMeta{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.CredentialMeta{}, ports.ErrNotFound
	}
	var row Credential
	err = r.store.dbFor(ctx).
		Select("id", "account_id", "scope", "owner_user_id", "name", "kind", "site_patterns", "username_hint", "key_version", "allowed_tools", "created_by", "rotated_at", "last_used_at", "revoked_at", "version", "created_at").
		Where("id = ? AND account_id = ?", id, acct).
		Take(&row).Error
	if err != nil {
		return ports.CredentialMeta{}, mapDBError(err)
	}
	grants, err := r.ListGrants(ctx, id)
	if err != nil {
		return ports.CredentialMeta{}, err
	}
	botIDs := make([]string, len(grants))
	for i := range grants {
		botIDs[i] = grants[i].BotID
	}
	return row.toMeta(botIDs)
}

// ListMeta returns safe credential metadata pages (never ciphertext or DEK) for
// the caller's tenant.
func (r *CredentialRepo) ListMeta(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.CredentialMeta], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[ports.CredentialMeta]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[ports.CredentialMeta]{}, err
	}
	limit := clampLimit(opts.Limit)

	q := r.store.dbFor(ctx).Model(&Credential{}).
		Select("id", "account_id", "scope", "owner_user_id", "name", "kind", "site_patterns", "username_hint", "key_version", "allowed_tools", "created_by", "rotated_at", "last_used_at", "revoked_at", "version", "created_at").
		Where("account_id = ?", acct)
	if v := opts.Filter["scope"]; v != "" {
		q = q.Where("scope = ?", v)
	}
	if v := opts.Filter["kind"]; v != "" {
		q = q.Where("kind = ?", v)
	}
	if v := opts.Filter["name"]; v != "" {
		q = q.Where("name = ?", v)
	}
	if v := opts.Filter["include_revoked"]; v != "true" {
		q = q.Where("revoked_at IS NULL")
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	var rows []Credential
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ports.CredentialMeta]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}

	credIDs := make([]string, len(rows))
	for i := range rows {
		credIDs[i] = rows[i].ID
	}
	grantsByCred := make(map[string][]string, len(rows))
	if len(credIDs) > 0 {
		var grants []CredentialGrant
		if err := r.store.dbFor(ctx).
			Where("account_id = ? AND credential_id IN ?", acct, credIDs).
			Order("bot_id ASC").
			Find(&grants).Error; err != nil {
			return ports.Page[ports.CredentialMeta]{}, mapDBError(err)
		}
		for _, g := range grants {
			grantsByCred[g.CredentialID] = append(grantsByCred[g.CredentialID], g.BotID)
		}
	}

	items := make([]ports.CredentialMeta, len(rows))
	for i := range rows {
		meta, err := rows[i].toMeta(grantsByCred[rows[i].ID])
		if err != nil {
			return ports.Page[ports.CredentialMeta]{}, err
		}
		items[i] = meta
	}
	return ports.Page[ports.CredentialMeta]{Items: items, NextCursor: nextCursor}, nil
}

// GetRecordForBot returns the encrypted credential record for CAP-VAULT-CORE
// after enforcing tenant ownership, non-revoked status, and an explicit
// credential_grants row for botID.
func (r *CredentialRepo) GetRecordForBot(ctx context.Context, credentialID, botID string) (ports.CredentialRecord, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.CredentialRecord{}, err
	}
	if err := validateChar26("credential_id", credentialID, true); err != nil {
		return ports.CredentialRecord{}, ports.ErrNotFound
	}
	if err := validateChar26("bot_id", botID, true); err != nil {
		return ports.CredentialRecord{}, err
	}

	var row Credential
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", credentialID, acct).Take(&row).Error; err != nil {
		return ports.CredentialRecord{}, mapDBError(err)
	}
	if row.RevokedAt != nil {
		return ports.CredentialRecord{}, ports.ErrCredentialRevoked
	}

	var grantCount int64
	if err := r.store.dbFor(ctx).Model(&CredentialGrant{}).
		Where("account_id = ? AND credential_id = ? AND bot_id = ?", acct, credentialID, botID).
		Count(&grantCount).Error; err != nil {
		return ports.CredentialRecord{}, mapDBError(err)
	}
	if grantCount == 0 {
		r.store.logEvent(ctx, acct, botID, "", "grant_denied", "credentials", "get_for_bot")
		return ports.CredentialRecord{}, ports.ErrCredentialGrantDenied
	}

	grants, err := r.ListGrants(ctx, credentialID)
	if err != nil {
		return ports.CredentialRecord{}, err
	}
	botIDs := make([]string, len(grants))
	for i := range grants {
		botIDs[i] = grants[i].BotID
	}
	meta, err := row.toMeta(botIDs)
	if err != nil {
		return ports.CredentialRecord{}, err
	}
	r.store.logEvent(ctx, acct, botID, "", "ok", "credentials", "get_for_bot")
	return ports.CredentialRecord{
		Meta:       meta,
		Ciphertext: append([]byte(nil), row.Ciphertext...),
		DEKWrapped: append([]byte(nil), row.DEKWrapped...),
	}, nil
}

// Get satisfies ports.Repo[Credential].
func (r *CredentialRepo) Get(ctx context.Context, id string) (Credential, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return Credential{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return Credential{}, ports.ErrNotFound
	}
	var row Credential
	err = r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Take(&row).Error
	if err != nil {
		return Credential{}, mapDBError(err)
	}
	return row, nil
}

// List satisfies ports.Repo[Credential].
func (r *CredentialRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Credential], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[Credential]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[Credential]{}, err
	}
	limit := clampLimit(opts.Limit)

	q := r.store.dbFor(ctx).Model(&Credential{}).Where("account_id = ?", acct)
	if v := opts.Filter["name"]; v != "" {
		q = q.Where("name = ?", v)
	}
	if v := opts.Filter["scope"]; v != "" {
		q = q.Where("scope = ?", v)
	}
	if v := opts.Filter["kind"]; v != "" {
		q = q.Where("kind = ?", v)
	}
	if v := opts.Filter["username_hint"]; v != "" {
		q = q.Where("username_hint = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	var rows []Credential
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Credential]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[Credential]{Items: rows, NextCursor: nextCursor}, nil
}

// Put satisfies ports.Repo[Credential] via tenant-guarded upsert.
func (r *CredentialRepo) Put(ctx context.Context, v Credential) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateCredentialInput(&v); err != nil {
		return err
	}
	v.AccountID = acct
	if v.ID == "" {
		v.ID = NewULID()
	}
	if v.Version <= 0 {
		v.Version = 1
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = r.store.now()
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"scope":         v.Scope,
			"owner_user_id": v.OwnerUserID,
			"name":          v.Name,
			"kind":          v.Kind,
			"site_patterns": v.SitePatterns,
			"username_hint": v.UsernameHint,
			"ciphertext":    v.Ciphertext,
			"dek_wrapped":   v.DEKWrapped,
			"key_version":   v.KeyVersion,
			"allowed_tools": v.AllowedTools,
			"rotated_at":    v.RotatedAt,
			"last_used_at":  v.LastUsedAt,
			"revoked_at":    v.RevokedAt,
			"version":       v.Version,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "credentials.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: credential owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "credentials", "put")
	return nil
}

// Delete satisfies ports.Repo[Credential], removing dependent grants and the
// credential row atomically inside the caller's tenant.
func (r *CredentialRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := tx.Where("account_id = ? AND credential_id = ?", acct, id).Delete(&CredentialGrant{}).Error; err != nil {
			return mapDBError(err)
		}
		res := tx.Where("id = ? AND account_id = ?", id, acct).Delete(&Credential{})
		if res.Error != nil {
			return mapDBError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "credentials", "delete")
	return nil
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
