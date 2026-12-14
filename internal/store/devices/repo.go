package devices

import (
	"bytes"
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
	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time assertions that every repository satisfies its pkg/ports contract.
var (
	_ ports.Tx                           = (*Tx)(nil)
	_ ports.DeviceRepo[Device]           = (*DeviceRepo)(nil)
	_ ports.Repo[DeviceLink]             = (*DeviceLinkRepo)(nil)
	_ ports.DeviceEventRepo[DeviceEvent] = (*DeviceEventRepo)(nil)
	_ ports.CommandRepo[Command]         = (*CommandRepo)(nil)
	_ ports.BotLeaseRepo[BotLease]       = (*BotLeaseRepo)(nil)
	_ ports.BlobMetaRepo[Blob]           = (*BlobMetaRepo)(nil)
)

// StoreOption configures a Store instance.
type StoreOption func(*storeConfig)

type storeConfig struct {
	logger *slog.Logger
	clock  ports.Clock
}

// WithLogger attaches a structured slog.Logger (typically from internal/telemetry)
// for db.db_devices operational events. Secrets, keys, codes, and payloads are
// never logged.
func WithLogger(logger *slog.Logger) StoreOption {
	return func(c *storeConfig) {
		c.logger = logger
	}
}

// WithClock overrides the clock used for default CreatedAt / ReceivedAt stamps.
func WithClock(clock ports.Clock) StoreOption {
	return func(c *storeConfig) {
		c.clock = clock
	}
}

// Store bundles the transaction manager and all six 0002_devices_sync repositories.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	logger  *slog.Logger
	clock   ports.Clock
	spSeq   atomic.Uint64

	Tx           *Tx
	Devices      *DeviceRepo
	DeviceLinks  *DeviceLinkRepo
	DeviceEvents *DeviceEventRepo
	Commands     *CommandRepo
	BotLeases    *BotLeaseRepo
	Blobs        *BlobMetaRepo
}

// NewStore builds a Store over an initialized *gorm.DB and target Dialect.
func NewStore(db *gorm.DB, dialect Dialect, opts ...StoreOption) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("%w: gorm db must not be nil", ports.ErrInvalidInput)
	}
	if err := dialect.Validate(); err != nil {
		return nil, err
	}
	cfg := storeConfig{
		logger: slog.New(slog.DiscardHandler),
		clock:  ports.RealClock{},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.logger == nil {
		cfg.logger = slog.New(slog.DiscardHandler)
	}
	if cfg.clock == nil {
		cfg.clock = ports.RealClock{}
	}

	s := &Store{
		db:      db,
		dialect: dialect,
		logger:  cfg.logger,
		clock:   cfg.clock,
	}
	s.Tx = &Tx{store: s}
	s.Devices = &DeviceRepo{store: s}
	s.DeviceLinks = &DeviceLinkRepo{store: s}
	s.DeviceEvents = &DeviceEventRepo{store: s}
	s.Commands = &CommandRepo{store: s}
	s.BotLeases = &BotLeaseRepo{store: s}
	s.Blobs = &BlobMetaRepo{store: s}
	return s, nil
}

// Dialect returns the SQL dialect configured for this store.
func (s *Store) Dialect() Dialect { return s.dialect }

func (s *Store) now() time.Time {
	return normalizeTime(s.clock.Now())
}

// txContextKey scopes active transaction lookup to the underlying *sql.DB
// handle (falling back to *Store) so multiple *Store wrappers over the same
// database share savepoints instead of opening a second connection and
// deadlocking single-connection SQLite pools.
type txContextKey struct {
	sqlDB *sql.DB
	store *Store
}

func (s *Store) txKey() txContextKey {
	if s != nil && s.db != nil {
		if sqlDB, err := s.db.DB(); err == nil && sqlDB != nil {
			return txContextKey{sqlDB: sqlDB}
		}
	}
	return txContextKey{store: s}
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx, ok := ctx.Value(s.txKey()).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

func (s *Store) withUpdateLock(db *gorm.DB) *gorm.DB {
	if s.dialect == DialectPostgres {
		return db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return db
}

func (s *Store) logOp(ctx context.Context, accountID, botID, runID, table, op string, err error) {
	if s.logger == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.logger.InfoContext(ctx, "db.db_devices",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("table", table),
		slog.String("op", op),
		slog.String("outcome", outcomeOf(err)),
	)
}

func outcomeOf(err error) string {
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
	case errors.Is(err, ErrLinkExpired):
		return "expired"
	default:
		return "error"
	}
}

func mapDBErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ErrLinkExpired) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, sql.ErrNoRows) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	if errors.Is(err, gorm.ErrForeignKeyViolated) {
		return ports.ErrInvalidInput
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ports.ErrConflict
		case "23503", "23502", "23514", "22P02", "22001":
			return ports.ErrInvalidInput
		}
	}

	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return ports.ErrConflict
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY, sqlite3.SQLITE_CONSTRAINT_NOTNULL, sqlite3.SQLITE_CONSTRAINT_CHECK:
			return ports.ErrInvalidInput
		}
	}

	return fmt.Errorf("devices: database error: %w", err)
}

func encodeCursor(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("v1:" + key))
}

func decodeCursor(token string) (string, error) {
	if token == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	s := string(raw)
	if !strings.HasPrefix(s, "v1:") || len(s) <= 3 {
		return "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return s[3:], nil
}

func decodeSeqCursor(token string) (string, int64, bool, error) {
	if token == "" {
		return "", 0, false, nil
	}
	key, err := decodeCursor(token)
	if err != nil {
		return "", 0, false, err
	}
	devID, seq, ok := ParseSeqID(key)
	if !ok {
		return "", 0, false, fmt.Errorf("%w: invalid sequence cursor", ports.ErrInvalidInput)
	}
	return devID, seq, true, nil
}

func sortedFilterKeys(filter map[string]string) []string {
	keys := make([]string, 0, len(filter))
	for k := range filter {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func ensureValidJSON(j JSONB) (JSONB, error) {
	trimmed := bytes.TrimSpace(j)
	if len(trimmed) == 0 {
		return JSONB("{}"), nil
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: invalid json payload", ports.ErrInvalidInput)
	}
	return cloneJSONB(trimmed), nil
}

func ensureValidOptionalJSON(j *JSONB) (*JSONB, error) {
	if j == nil {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(*j)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty json result", ports.ErrInvalidInput)
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: invalid json result", ports.ErrInvalidInput)
	}
	cp := cloneJSONB(trimmed)
	return &cp, nil
}

// Tx implements ports.Tx over GORM with savepoint nesting and rollback on error
// or panic.
type Tx struct {
	store *Store
}

// InTx executes fn inside a database transaction bound to the returned context.
// Nested calls use SQL savepoints so inner errors or panics roll back cleanly.
func (t *Tx) InTx(ctx context.Context, fn func(ctx context.Context) error) (retErr error) {
	if fn == nil {
		return fmt.Errorf("%w: transaction callback must not be nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	key := t.store.txKey()
	if existing, ok := ctx.Value(key).(*gorm.DB); ok && existing != nil {
		spName := fmt.Sprintf("sp_devices_%d", t.store.spSeq.Add(1))
		txDB := existing.WithContext(ctx)
		if err := txDB.SavePoint(spName).Error; err != nil {
			return mapDBErr(err)
		}
		rolledBack := false
		defer func() {
			if p := recover(); p != nil {
				if !rolledBack {
					_ = txDB.RollbackTo(spName).Error
				}
				panic(p)
			}
		}()
		if err := fn(ctx); err != nil {
			rolledBack = true
			_ = txDB.RollbackTo(spName).Error
			return err
		}
		if err := txDB.Exec("RELEASE SAVEPOINT " + spName).Error; err != nil {
			return mapDBErr(err)
		}
		return nil
	}

	tx := t.store.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return mapDBErr(tx.Error)
	}

	txCtx := context.WithValue(ctx, key, tx)
	committed := false
	defer func() {
		if p := recover(); p != nil {
			if !committed {
				_ = tx.Rollback().Error
			}
			panic(p)
		}
		if !committed {
			_ = tx.Rollback().Error
		}
	}()

	if err := fn(txCtx); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return mapDBErr(err)
	}
	committed = true
	return nil
}

// assertDeviceOwned verifies that deviceID belongs to accountID so tenant-scoped
// child tables (device_events, commands, bot_leases) can never attach rows to
// another account's device.
func (s *Store) assertDeviceOwned(tx *gorm.DB, accountID, deviceID string) error {
	var found string
	err := tx.Table("devices").
		Select("id").
		Where("id = ? AND account_id = ?", deviceID, accountID).
		Take(&found).Error
	if err != nil {
		return mapDBErr(err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// DeviceRepo (devices — tenant + bot scope)
// ---------------------------------------------------------------------------

// DeviceRepo implements ports.DeviceRepo[Device] over the devices table.
type DeviceRepo struct {
	store *Store
}

// Get fetches a device by id scoped to the caller's account.
func (r *DeviceRepo) Get(ctx context.Context, id string) (Device, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "devices", "get", err)
		return Device{}, err
	}
	if strings.TrimSpace(id) == "" {
		r.store.logOp(ctx, acct, "", "", "devices", "get", ports.ErrNotFound)
		return Device{}, ports.ErrNotFound
	}
	var out Device
	err = r.store.dbFor(ctx).
		Where("id = ? AND account_id = ?", id, acct).
		Take(&out).Error
	err = mapDBErr(err)
	r.store.logOp(ctx, acct, "", "", "devices", "get", err)
	if err != nil {
		return Device{}, err
	}
	return out, nil
}

// List returns one cursor-paginated page of devices owned by the caller's
// account, ordered ascending by id.
func (r *DeviceRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Device], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "devices", "list", err)
		return ports.Page[Device]{}, err
	}
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "devices", "list", err)
		return ports.Page[Device]{}, err
	}

	limit := opts.NormalizeLimit()
	q := r.store.dbFor(ctx).Model(&Device{}).
		Where("account_id = ?", acct).
		Where("id NOT LIKE ?", VirtualCloudDeviceIDPrefix+"%")
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	for _, k := range sortedFilterKeys(opts.Filter) {
		v := opts.Filter[k]
		switch k {
		case "name":
			q = q.Where("name = ?", v)
		case "kind":
			q = q.Where("kind = ?", v)
		case "version":
			q = q.Where("version = ?", v)
		case "revoked":
			switch v {
			case "true":
				q = q.Where("revoked_at IS NOT NULL")
			case "false":
				q = q.Where("revoked_at IS NULL")
			default:
				err = fmt.Errorf("%w: invalid revoked filter %q", ports.ErrInvalidInput, v)
				r.store.logOp(ctx, acct, "", "", "devices", "list", err)
				return ports.Page[Device]{}, err
			}
		default:
			err = fmt.Errorf("%w: unsupported filter %q", ports.ErrInvalidInput, k)
			r.store.logOp(ctx, acct, "", "", "devices", "list", err)
			return ports.Page[Device]{}, err
		}
	}

	var rows []Device
	if err := mapDBErr(q.Order("id ASC").Limit(limit + 1).Find(&rows).Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "devices", "list", err)
		return ports.Page[Device]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].ID)
	}
	r.store.logOp(ctx, acct, "", "", "devices", "list", nil)
	return ports.Page[Device]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a device for the caller's account. If id already
// belongs to another account, Put returns ports.ErrConflict without modifying
// the existing row.
func (r *DeviceRepo) Put(ctx context.Context, item Device) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "devices", "put", err)
		return err
	}
	if item.AccountID != "" && item.AccountID != acct {
		err = fmt.Errorf("%w: device account_id mismatch", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "devices", "put", err)
		return err
	}
	if err := validateChar26(item.ID, "id"); err != nil {
		r.store.logOp(ctx, acct, "", "", "devices", "put", err)
		return err
	}
	if strings.TrimSpace(item.Name) == "" {
		err = fmt.Errorf("%w: device name must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "devices", "put", err)
		return err
	}
	if !IsValidDeviceKind(item.Kind) {
		err = fmt.Errorf("%w: invalid device kind %q", ports.ErrInvalidInput, item.Kind)
		r.store.logOp(ctx, acct, "", "", "devices", "put", err)
		return err
	}
	if len(item.PublicKey) == 0 {
		err = fmt.Errorf("%w: device public_key must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "devices", "put", err)
		return err
	}

	item.AccountID = acct
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.now()
	}
	item.normalize()

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"name":               clause.Expr{SQL: "EXCLUDED.name"},
			"kind":               clause.Expr{SQL: "EXCLUDED.kind"},
			"public_key":         clause.Expr{SQL: "EXCLUDED.public_key"},
			"version":            clause.Expr{SQL: "EXCLUDED.version"},
			"last_seen_at":       clause.Expr{SQL: "EXCLUDED.last_seen_at"},
			"revoked_at":         clause.Expr{SQL: "EXCLUDED.revoked_at"},
			"created_by_user_id": clause.Expr{SQL: "COALESCE(EXCLUDED.created_by_user_id, devices.created_by_user_id)"},
			"run_by_user_id":     clause.Expr{SQL: "COALESCE(EXCLUDED.run_by_user_id, devices.run_by_user_id)"},
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "devices.account_id = EXCLUDED.account_id"},
			},
		},
	}).Create(&item)
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "devices", "put", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, acct, "", "", "devices", "put", ports.ErrConflict)
		return ports.ErrConflict
	}
	r.store.logOp(ctx, acct, "", "", "devices", "put", nil)
	return nil
}

// Delete removes a device owned by the caller's account, returning
// ports.ErrNotFound when absent or owned by another account.
func (r *DeviceRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "devices", "delete", err)
		return err
	}
	if strings.TrimSpace(id) == "" {
		r.store.logOp(ctx, acct, "", "", "devices", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&Device{})
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "devices", "delete", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, acct, "", "", "devices", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, acct, "", "", "devices", "delete", nil)
	return nil
}

// Revoke idempotently stamps revoked_at on a device owned by the caller's
// account, preserving an existing revocation timestamp.
func (r *DeviceRepo) Revoke(ctx context.Context, id string, at time.Time) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "devices", "revoke", err)
		return err
	}
	if strings.TrimSpace(id) == "" {
		r.store.logOp(ctx, acct, "", "", "devices", "revoke", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	if at.IsZero() {
		at = r.store.now()
	} else {
		at = normalizeTime(at)
	}
	res := r.store.dbFor(ctx).
		Model(&Device{}).
		Where("id = ? AND account_id = ?", id, acct).
		UpdateColumn("revoked_at", gorm.Expr("COALESCE(revoked_at, ?)", at))
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "devices", "revoke", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, acct, "", "", "devices", "revoke", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, acct, "", "", "devices", "revoke", nil)
	return nil
}

// TouchLastSeen updates last_seen_at (and version when non-nil) for an owned device.
func (r *DeviceRepo) TouchLastSeen(ctx context.Context, id string, at time.Time, version *string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "devices", "touch_last_seen", err)
		return err
	}
	if strings.TrimSpace(id) == "" {
		r.store.logOp(ctx, acct, "", "", "devices", "touch_last_seen", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	if at.IsZero() {
		at = r.store.now()
	} else {
		at = normalizeTime(at)
	}
	updates := map[string]any{"last_seen_at": at}
	if version != nil {
		updates["version"] = *version
	}
	var rowsAffected int64
	runUpdate := func(db *gorm.DB) error {
		res := db.Model(&Device{}).
			Where("id = ? AND account_id = ?", id, acct).
			Updates(updates)
		if err := mapDBErr(res.Error); err != nil {
			return err
		}
		rowsAffected = res.RowsAffected
		return nil
	}
	var updateErr error
	if r.store.dialect == DialectPostgres {
		if existingTx, ok := ctx.Value(r.store.txKey()).(*gorm.DB); ok && existingTx != nil {
			tx := existingTx.WithContext(ctx)
			if err := mapDBErr(tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error); err != nil {
				updateErr = err
			} else {
				updateErr = runUpdate(tx)
			}
		} else {
			updateErr = r.store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := mapDBErr(tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error); err != nil {
					return err
				}
				return runUpdate(tx)
			})
		}
	} else {
		updateErr = runUpdate(r.store.dbFor(ctx))
	}
	if updateErr != nil {
		r.store.logOp(ctx, acct, "", "", "devices", "touch_last_seen", updateErr)
		return updateErr
	}
	if rowsAffected == 0 {
		r.store.logOp(ctx, acct, "", "", "devices", "touch_last_seen", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, acct, "", "", "devices", "touch_last_seen", nil)
	return nil
}

// GetActive returns a device owned by the caller's account only if it has not
// been revoked.
func (r *DeviceRepo) GetActive(ctx context.Context, id string) (Device, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "devices", "get_active", err)
		return Device{}, err
	}
	if strings.TrimSpace(id) == "" {
		r.store.logOp(ctx, acct, "", "", "devices", "get_active", ports.ErrNotFound)
		return Device{}, ports.ErrNotFound
	}
	var out Device
	err = mapDBErr(r.store.dbFor(ctx).
		Where("id = ? AND account_id = ? AND revoked_at IS NULL", id, acct).
		Take(&out).Error)
	r.store.logOp(ctx, acct, "", "", "devices", "get_active", err)
	if err != nil {
		return Device{}, err
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// DeviceLinkRepo (device_links — global pre-auth linking scope)
// ---------------------------------------------------------------------------

// DeviceLinkRepo implements ports.Repo[DeviceLink] over the global device_links
// table plus atomic approval and expiry cleanup helpers for AUTH-DEVICE-CRED.
type DeviceLinkRepo struct {
	store *Store
}

// Get fetches a device link by its primary key device_code.
func (r *DeviceLinkRepo) Get(ctx context.Context, deviceCode string) (DeviceLink, error) {
	if strings.TrimSpace(deviceCode) == "" {
		r.store.logOp(ctx, "", "", "", "device_links", "get", ports.ErrNotFound)
		return DeviceLink{}, ports.ErrNotFound
	}
	var out DeviceLink
	err := mapDBErr(r.store.dbFor(ctx).Where("device_code = ?", deviceCode).Take(&out).Error)
	r.store.logOp(ctx, "", "", "", "device_links", "get", err)
	if err != nil {
		return DeviceLink{}, err
	}
	return out, nil
}

// GetByUserCode fetches a device link by its unique user_code.
func (r *DeviceLinkRepo) GetByUserCode(ctx context.Context, userCode string) (DeviceLink, error) {
	if strings.TrimSpace(userCode) == "" {
		r.store.logOp(ctx, "", "", "", "device_links", "get_by_user_code", ports.ErrNotFound)
		return DeviceLink{}, ports.ErrNotFound
	}
	var out DeviceLink
	err := mapDBErr(r.store.dbFor(ctx).Where("user_code = ?", userCode).Take(&out).Error)
	r.store.logOp(ctx, "", "", "", "device_links", "get_by_user_code", err)
	if err != nil {
		return DeviceLink{}, err
	}
	return out, nil
}

// List returns one cursor-paginated page of device links ordered ascending by
// device_code.
func (r *DeviceLinkRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[DeviceLink], error) {
	afterCode, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_links", "list", err)
		return ports.Page[DeviceLink]{}, err
	}
	limit := opts.NormalizeLimit()
	q := r.store.dbFor(ctx).Model(&DeviceLink{})
	if afterCode != "" {
		q = q.Where("device_code > ?", afterCode)
	}
	for _, k := range sortedFilterKeys(opts.Filter) {
		v := opts.Filter[k]
		switch k {
		case "user_code":
			q = q.Where("user_code = ?", v)
		case "account_id":
			q = q.Where("account_id = ?", v)
		default:
			err = fmt.Errorf("%w: unsupported filter %q", ports.ErrInvalidInput, k)
			r.store.logOp(ctx, "", "", "", "device_links", "list", err)
			return ports.Page[DeviceLink]{}, err
		}
	}

	var rows []DeviceLink
	if err := mapDBErr(q.Order("device_code ASC").Limit(limit + 1).Find(&rows).Error); err != nil {
		r.store.logOp(ctx, "", "", "", "device_links", "list", err)
		return ports.Page[DeviceLink]{}, err
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].DeviceCode)
	}
	r.store.logOp(ctx, "", "", "", "device_links", "list", nil)
	return ports.Page[DeviceLink]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a device link keyed by device_code. Duplicate user_code
// across distinct device_code rows returns ports.ErrConflict.
func (r *DeviceLinkRepo) Put(ctx context.Context, item DeviceLink) error {
	if strings.TrimSpace(item.DeviceCode) == "" {
		err := fmt.Errorf("%w: device_code must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, "", "", "", "device_links", "put", err)
		return err
	}
	if strings.TrimSpace(item.UserCode) == "" {
		err := fmt.Errorf("%w: user_code must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, "", "", "", "device_links", "put", err)
		return err
	}
	if len(item.PublicKey) == 0 {
		err := fmt.Errorf("%w: public_key must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, "", "", "", "device_links", "put", err)
		return err
	}
	if item.ExpiresAt.IsZero() {
		err := fmt.Errorf("%w: expires_at must not be zero", ports.ErrInvalidInput)
		r.store.logOp(ctx, "", "", "", "device_links", "put", err)
		return err
	}
	if item.AccountID != nil {
		if err := validateChar26(*item.AccountID, "account_id"); err != nil {
			r.store.logOp(ctx, "", "", "", "device_links", "put", err)
			return err
		}
	}
	if item.ApprovedBy != nil {
		if err := validateChar26(*item.ApprovedBy, "approved_by"); err != nil {
			r.store.logOp(ctx, "", "", "", "device_links", "put", err)
			return err
		}
	}
	item.normalize()

	err := mapDBErr(r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "device_code"}},
		DoUpdates: clause.AssignmentColumns([]string{"user_code", "public_key", "account_id", "approved_by", "expires_at"}),
	}).Create(&item).Error)
	r.store.logOp(ctx, "", "", "", "device_links", "put", err)
	return err
}

// Delete removes a device link by device_code.
func (r *DeviceLinkRepo) Delete(ctx context.Context, deviceCode string) error {
	if strings.TrimSpace(deviceCode) == "" {
		r.store.logOp(ctx, "", "", "", "device_links", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("device_code = ?", deviceCode).Delete(&DeviceLink{})
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, "", "", "", "device_links", "delete", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, "", "", "", "device_links", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, "", "", "", "device_links", "delete", nil)
	return nil
}

// Approve atomically binds a pending, unexpired device_links row (matched by
// user_code) to the caller's account and approving user. Returns
// ports.ErrNotFound when unknown, ErrLinkExpired when expired, and
// ports.ErrConflict when already approved.
func (r *DeviceLinkRepo) Approve(ctx context.Context, userCode, approvedBy string, now time.Time) (DeviceLink, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_links", "approve", err)
		return DeviceLink{}, err
	}
	if strings.TrimSpace(userCode) == "" {
		err = fmt.Errorf("%w: user_code must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "device_links", "approve", err)
		return DeviceLink{}, err
	}
	if err := validateChar26(approvedBy, "approved_by"); err != nil {
		r.store.logOp(ctx, acct, "", "", "device_links", "approve", err)
		return DeviceLink{}, err
	}
	if now.IsZero() {
		now = r.store.now()
	} else {
		now = normalizeTime(now)
	}

	var out DeviceLink
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existing DeviceLink
		if err := mapDBErr(r.store.withUpdateLock(tx).Where("user_code = ?", userCode).Take(&existing).Error); err != nil {
			return err
		}
		if existing.AccountID != nil {
			return ports.ErrConflict
		}
		if !existing.ExpiresAt.After(now) {
			return ErrLinkExpired
		}
		res := tx.Model(&DeviceLink{}).
			Where("device_code = ? AND account_id IS NULL", existing.DeviceCode).
			Updates(map[string]any{
				"account_id":  acct,
				"approved_by": approvedBy,
			})
		if err := mapDBErr(res.Error); err != nil {
			return err
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		acctCopy := acct
		approvedCopy := approvedBy
		existing.AccountID = &acctCopy
		existing.ApprovedBy = &approvedCopy
		existing.normalize()
		out = existing
		return nil
	})
	r.store.logOp(ctx, acct, "", "", "device_links", "approve", err)
	if err != nil {
		return DeviceLink{}, err
	}
	return out, nil
}

// DeleteExpired removes all device_links rows whose expires_at is at or before
// before.
func (r *DeviceLinkRepo) DeleteExpired(ctx context.Context, before time.Time) (int64, error) {
	if before.IsZero() {
		before = r.store.now()
	} else {
		before = normalizeTime(before)
	}
	res := r.store.dbFor(ctx).Where("expires_at <= ?", before).Delete(&DeviceLink{})
	err := mapDBErr(res.Error)
	r.store.logOp(ctx, "", "", "", "device_links", "delete_expired", err)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected, nil
}

// ---------------------------------------------------------------------------
// DeviceEventRepo (device_events — tenant scope, composite PK (device_id, seq))
// ---------------------------------------------------------------------------

// DeviceEventRepo implements ports.DeviceEventRepo[DeviceEvent] over
// device_events using "<device_id>:<20-digit-seq>" composite identifiers.
type DeviceEventRepo struct {
	store *Store
}

// Get fetches one event by composite "<device_id>:<seq>" id for the caller's
// account. Unparseable ids return ports.ErrNotFound.
func (r *DeviceEventRepo) Get(ctx context.Context, id string) (DeviceEvent, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "get", err)
		return DeviceEvent{}, err
	}
	deviceID, seq, ok := ParseSeqID(id)
	if !ok {
		r.store.logOp(ctx, acct, "", "", "device_events", "get", ports.ErrNotFound)
		return DeviceEvent{}, ports.ErrNotFound
	}
	return r.getBySeqWithAccount(ctx, acct, deviceID, seq)
}

// GetBySeq fetches one event by (deviceID, seq) scoped to the caller's account.
func (r *DeviceEventRepo) GetBySeq(ctx context.Context, deviceID string, seq int64) (DeviceEvent, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "get", err)
		return DeviceEvent{}, err
	}
	if seq < 0 || strings.TrimSpace(deviceID) == "" {
		r.store.logOp(ctx, acct, "", "", "device_events", "get", ports.ErrNotFound)
		return DeviceEvent{}, ports.ErrNotFound
	}
	return r.getBySeqWithAccount(ctx, acct, deviceID, seq)
}

func (r *DeviceEventRepo) getBySeqWithAccount(ctx context.Context, acct, deviceID string, seq int64) (DeviceEvent, error) {
	var out DeviceEvent
	err := mapDBErr(r.store.dbFor(ctx).
		Where("device_id = ? AND seq = ? AND account_id = ?", deviceID, seq, acct).
		Take(&out).Error)
	r.store.logOp(ctx, acct, "", "", "device_events", "get", err)
	if err != nil {
		return DeviceEvent{}, err
	}
	return out, nil
}

// List returns one cursor-paginated page of device events for the caller's
// account ordered ascending by (device_id, seq).
func (r *DeviceEventRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[DeviceEvent], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "list", err)
		return ports.Page[DeviceEvent]{}, err
	}
	afterDev, afterSeq, hasCursor, err := decodeSeqCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "device_events", "list", err)
		return ports.Page[DeviceEvent]{}, err
	}

	limit := opts.NormalizeLimit()
	q := r.store.dbFor(ctx).Model(&DeviceEvent{}).Where("account_id = ?", acct)
	if hasCursor {
		q = q.Where("(device_id > ?) OR (device_id = ? AND seq > ?)", afterDev, afterDev, afterSeq)
	}
	for _, k := range sortedFilterKeys(opts.Filter) {
		v := opts.Filter[k]
		switch k {
		case "device_id":
			q = q.Where("device_id = ?", v)
		case "type":
			q = q.Where("type = ?", v)
		case "fence":
			fence, parseErr := strconv.ParseInt(v, 10, 64)
			if parseErr != nil {
				err = fmt.Errorf("%w: invalid fence filter %q", ports.ErrInvalidInput, v)
				r.store.logOp(ctx, acct, "", "", "device_events", "list", err)
				return ports.Page[DeviceEvent]{}, err
			}
			q = q.Where("fence = ?", fence)
		default:
			err = fmt.Errorf("%w: unsupported filter %q", ports.ErrInvalidInput, k)
			r.store.logOp(ctx, acct, "", "", "device_events", "list", err)
			return ports.Page[DeviceEvent]{}, err
		}
	}

	var rows []DeviceEvent
	if err := mapDBErr(q.Order("device_id ASC, seq ASC").Limit(limit + 1).Find(&rows).Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "device_events", "list", err)
		return ports.Page[DeviceEvent]{}, err
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		nextCursor = encodeCursor(last.CompositeID())
	}
	r.store.logOp(ctx, acct, "", "", "device_events", "list", nil)
	return ports.Page[DeviceEvent]{Items: rows, NextCursor: nextCursor}, nil
}

func (r *DeviceEventRepo) prepareEvent(acct string, item DeviceEvent) (DeviceEvent, error) {
	if item.AccountID != "" && item.AccountID != acct {
		return DeviceEvent{}, fmt.Errorf("%w: device_event account_id mismatch", ports.ErrInvalidInput)
	}
	if err := validateSeqDeviceID(item.DeviceID); err != nil {
		return DeviceEvent{}, err
	}
	if item.Seq < 0 {
		return DeviceEvent{}, fmt.Errorf("%w: seq must be non-negative", ports.ErrInvalidInput)
	}
	if item.Fence < 0 {
		return DeviceEvent{}, fmt.Errorf("%w: fence must be non-negative", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(item.Type) == "" {
		return DeviceEvent{}, fmt.Errorf("%w: device_event type must not be empty", ports.ErrInvalidInput)
	}
	payload, err := ensureValidJSON(item.Payload)
	if err != nil {
		return DeviceEvent{}, err
	}
	item.Payload = payload
	item.AccountID = acct
	if item.ReceivedAt.IsZero() {
		item.ReceivedAt = r.store.now()
	}
	item.normalize()
	return item, nil
}

// Put inserts or updates a device event owned by the caller's account. It
// returns ports.ErrConflict when (device_id, seq) belongs to another account
// and ports.ErrNotFound when device_id is not owned by the caller's account.
func (r *DeviceEventRepo) Put(ctx context.Context, item DeviceEvent) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "put", err)
		return err
	}
	item, err = r.prepareEvent(acct, item)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "device_events", "put", err)
		return err
	}

	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existingAcct string
		lookupErr := tx.Table("device_events").
			Select("account_id").
			Where("device_id = ? AND seq = ?", item.DeviceID, item.Seq).
			Take(&existingAcct).Error
		if lookupErr == nil {
			if trimChar26(existingAcct) != acct {
				return ports.ErrConflict
			}
		} else if !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return mapDBErr(lookupErr)
		}

		if err := r.store.assertDeviceOwned(tx, acct, item.DeviceID); err != nil {
			return err
		}

		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "device_id"}, {Name: "seq"}},
			DoUpdates: clause.AssignmentColumns([]string{"fence", "type", "payload", "received_at"}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Expr{SQL: "device_events.account_id = EXCLUDED.account_id"},
				},
			},
		}).Create(&item)
		if err := mapDBErr(res.Error); err != nil {
			return err
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	r.store.logOp(ctx, acct, "", "", "device_events", "put", err)
	return err
}

// AppendBatch idempotently inserts a batch of device events for devices owned
// by the caller's account using ON CONFLICT (device_id, seq) DO NOTHING.
func (r *DeviceEventRepo) AppendBatch(ctx context.Context, events []DeviceEvent) (int, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "append_batch", err)
		return 0, err
	}
	if len(events) == 0 {
		r.store.logOp(ctx, acct, "", "", "device_events", "append_batch", nil)
		return 0, nil
	}

	prepared := make([]DeviceEvent, len(events))
	deviceSet := make(map[string]struct{}, len(events))
	for i, ev := range events {
		p, prepErr := r.prepareEvent(acct, ev)
		if prepErr != nil {
			r.store.logOp(ctx, acct, "", "", "device_events", "append_batch", prepErr)
			return 0, prepErr
		}
		prepared[i] = p
		deviceSet[p.DeviceID] = struct{}{}
	}

	inserted := 0
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		deviceIDs := make([]string, 0, len(deviceSet))
		for id := range deviceSet {
			deviceIDs = append(deviceIDs, id)
		}
		sort.Strings(deviceIDs)
		for _, devID := range deviceIDs {
			if err := r.store.assertDeviceOwned(tx, acct, devID); err != nil {
				return err
			}
		}
		for i := range prepared {
			res := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "device_id"}, {Name: "seq"}},
				DoNothing: true,
			}).Create(&prepared[i])
			if err := mapDBErr(res.Error); err != nil {
				return err
			}
			inserted += int(res.RowsAffected)
		}
		return nil
	})
	r.store.logOp(ctx, acct, "", "", "device_events", "append_batch", err)
	if err != nil {
		return 0, err
	}
	return inserted, nil
}

// ListAfterSeq returns up to limit events for deviceID with seq > afterSeq
// ordered ascending by seq, scoped to the caller's account.
func (r *DeviceEventRepo) ListAfterSeq(ctx context.Context, deviceID string, afterSeq int64, limit int) ([]DeviceEvent, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "list_after_seq", err)
		return nil, err
	}
	if strings.TrimSpace(deviceID) == "" {
		r.store.logOp(ctx, acct, "", "", "device_events", "list_after_seq", nil)
		return nil, nil
	}
	normLimit := (ports.ListOpts{Limit: limit}).NormalizeLimit()
	var rows []DeviceEvent
	err = mapDBErr(r.store.dbFor(ctx).
		Where("account_id = ? AND device_id = ? AND seq > ?", acct, deviceID, afterSeq).
		Order("seq ASC").
		Limit(normLimit).
		Find(&rows).Error)
	r.store.logOp(ctx, acct, "", "", "device_events", "list_after_seq", err)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// HighestSeq returns the maximum stored seq for deviceID within the caller's
// account, or 0 when no events exist.
func (r *DeviceEventRepo) HighestSeq(ctx context.Context, deviceID string) (int64, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "highest_seq", err)
		return 0, err
	}
	var maxSeq int64
	err = mapDBErr(r.store.dbFor(ctx).
		Table("device_events").
		Select("COALESCE(MAX(seq), 0)").
		Where("account_id = ? AND device_id = ?", acct, deviceID).
		Scan(&maxSeq).Error)
	r.store.logOp(ctx, acct, "", "", "device_events", "highest_seq", err)
	if err != nil {
		return 0, err
	}
	return maxSeq, nil
}

// Delete removes one device event by composite "<device_id>:<seq>" id for the
// caller's account.
func (r *DeviceEventRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "device_events", "delete", err)
		return err
	}
	deviceID, seq, ok := ParseSeqID(id)
	if !ok {
		r.store.logOp(ctx, acct, "", "", "device_events", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).
		Where("device_id = ? AND seq = ? AND account_id = ?", deviceID, seq, acct).
		Delete(&DeviceEvent{})
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "device_events", "delete", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, acct, "", "", "device_events", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, acct, "", "", "device_events", "delete", nil)
	return nil
}

// ---------------------------------------------------------------------------
// CommandRepo (commands — tenant + bot scope, composite PK (device_id, cseq))
// ---------------------------------------------------------------------------

// CommandRepo implements ports.CommandRepo[Command] over the commands table
// using "<device_id>:<20-digit-cseq>" composite identifiers, plus atomic
// Enqueue and terminal-safe UpdateStatus helpers for SYNC-COMMANDS.
type CommandRepo struct {
	store *Store
}

// Get fetches one command by composite "<device_id>:<cseq>" id for the caller's
// account. Unparseable ids return ports.ErrNotFound.
func (r *CommandRepo) Get(ctx context.Context, id string) (Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", "get", err)
		return Command{}, err
	}
	deviceID, cseq, ok := ParseSeqID(id)
	if !ok {
		r.store.logOp(ctx, acct, "", "", "commands", "get", ports.ErrNotFound)
		return Command{}, ports.ErrNotFound
	}
	return r.getByCSeqWithAccount(ctx, acct, deviceID, cseq)
}

// GetByCSeq fetches one command by (deviceID, cseq) scoped to the caller's account.
func (r *CommandRepo) GetByCSeq(ctx context.Context, deviceID string, cseq int64) (Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", "get", err)
		return Command{}, err
	}
	if cseq < 0 || strings.TrimSpace(deviceID) == "" {
		r.store.logOp(ctx, acct, "", "", "commands", "get", ports.ErrNotFound)
		return Command{}, ports.ErrNotFound
	}
	return r.getByCSeqWithAccount(ctx, acct, deviceID, cseq)
}

func (r *CommandRepo) getByCSeqWithAccount(ctx context.Context, acct, deviceID string, cseq int64) (Command, error) {
	var out Command
	err := mapDBErr(r.store.dbFor(ctx).
		Where("device_id = ? AND cseq = ? AND account_id = ?", deviceID, cseq, acct).
		Take(&out).Error)
	r.store.logOp(ctx, acct, "", "", "commands", "get", err)
	if err != nil {
		return Command{}, err
	}
	return out, nil
}

// List returns one cursor-paginated page of commands owned by the caller's
// account ordered ascending by (device_id, cseq).
func (r *CommandRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Command], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", "list", err)
		return ports.Page[Command]{}, err
	}
	afterDev, afterCSeq, hasCursor, err := decodeSeqCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "list", err)
		return ports.Page[Command]{}, err
	}

	limit := opts.NormalizeLimit()
	q := r.store.dbFor(ctx).Model(&Command{}).Where("account_id = ?", acct)
	if hasCursor {
		q = q.Where("(device_id > ?) OR (device_id = ? AND cseq > ?)", afterDev, afterDev, afterCSeq)
	}
	for _, k := range sortedFilterKeys(opts.Filter) {
		v := opts.Filter[k]
		switch k {
		case "device_id":
			q = q.Where("device_id = ?", v)
		case "type":
			q = q.Where("type = ?", v)
		case "status":
			q = q.Where("status = ?", v)
		default:
			err = fmt.Errorf("%w: unsupported filter %q", ports.ErrInvalidInput, k)
			r.store.logOp(ctx, acct, "", "", "commands", "list", err)
			return ports.Page[Command]{}, err
		}
	}

	var rows []Command
	if err := mapDBErr(q.Order("device_id ASC, cseq ASC").Limit(limit + 1).Find(&rows).Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "list", err)
		return ports.Page[Command]{}, err
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		nextCursor = encodeCursor(last.CompositeID())
	}
	r.store.logOp(ctx, acct, "", "", "commands", "list", nil)
	return ports.Page[Command]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a command owned by the caller's account. It returns
// ports.ErrConflict when (device_id, cseq) belongs to another account and
// ports.ErrNotFound when device_id is not owned by the caller's account.
func (r *CommandRepo) Put(ctx context.Context, item Command) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", "put", err)
		return err
	}
	if item.AccountID != "" && item.AccountID != acct {
		err = fmt.Errorf("%w: command account_id mismatch", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "commands", "put", err)
		return err
	}
	if err := validateSeqDeviceID(item.DeviceID); err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "put", err)
		return err
	}
	if item.CSeq < 0 {
		err = fmt.Errorf("%w: cseq must be non-negative", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "commands", "put", err)
		return err
	}
	if strings.TrimSpace(item.Type) == "" {
		err = fmt.Errorf("%w: command type must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "commands", "put", err)
		return err
	}
	if !IsValidCommandStatus(item.Status) {
		err = fmt.Errorf("%w: invalid command status %q", ports.ErrInvalidInput, item.Status)
		r.store.logOp(ctx, acct, "", "", "commands", "put", err)
		return err
	}
	payload, err := ensureValidJSON(item.Payload)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "put", err)
		return err
	}
	result, err := ensureValidOptionalJSON(item.Result)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "put", err)
		return err
	}
	item.Payload = payload
	item.Result = result
	item.AccountID = acct
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.now()
	}
	item.normalize()

	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existingAcct string
		lookupErr := tx.Table("commands").
			Select("account_id").
			Where("device_id = ? AND cseq = ?", item.DeviceID, item.CSeq).
			Take(&existingAcct).Error
		if lookupErr == nil {
			if trimChar26(existingAcct) != acct {
				return ports.ErrConflict
			}
		} else if !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return mapDBErr(lookupErr)
		}

		if err := r.store.assertDeviceOwned(tx, acct, item.DeviceID); err != nil {
			return err
		}

		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "device_id"}, {Name: "cseq"}},
			DoUpdates: clause.AssignmentColumns([]string{"type", "payload", "status", "result"}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Expr{SQL: "commands.account_id = EXCLUDED.account_id"},
				},
			},
		}).Create(&item)
		if err := mapDBErr(res.Error); err != nil {
			return err
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	r.store.logOp(ctx, acct, "", "", "commands", "put", err)
	return err
}

// Enqueue atomically assigns the next monotonic per-device cseq (starting at 1)
// and inserts a pending command for a device owned by the caller's account.
func (r *CommandRepo) Enqueue(ctx context.Context, deviceID, cmdType string, payload JSONB) (Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", "enqueue", err)
		return Command{}, err
	}
	if err := validateSeqDeviceID(deviceID); err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "enqueue", err)
		return Command{}, err
	}
	if strings.TrimSpace(cmdType) == "" {
		err = fmt.Errorf("%w: command type must not be empty", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, "", "", "commands", "enqueue", err)
		return Command{}, err
	}
	validPayload, err := ensureValidJSON(payload)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "enqueue", err)
		return Command{}, err
	}

	var out Command
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		// Lock the parent device row on Postgres so concurrent Enqueue calls
		// for the same device serialize cseq allocation without colliding.
		var lockedID string
		if err := mapDBErr(r.store.withUpdateLock(tx).
			Table("devices").
			Select("id").
			Where("id = ? AND account_id = ?", deviceID, acct).
			Take(&lockedID).Error); err != nil {
			return err
		}

		var maxCSeq int64
		if err := mapDBErr(tx.Table("commands").
			Select("COALESCE(MAX(cseq), 0)").
			Where("device_id = ? AND account_id = ?", deviceID, acct).
			Scan(&maxCSeq).Error); err != nil {
			return err
		}

		cmd := Command{
			DeviceID:  deviceID,
			CSeq:      maxCSeq + 1,
			AccountID: acct,
			Type:      cmdType,
			Payload:   validPayload,
			Status:    CommandStatusPending,
			CreatedAt: r.store.now(),
		}
		cmd.normalize()
		if err := mapDBErr(tx.Create(&cmd).Error); err != nil {
			return err
		}
		out = cmd
		return nil
	})
	r.store.logOp(ctx, acct, "", "", "commands", "enqueue", err)
	if err != nil {
		return Command{}, err
	}
	return out, nil
}

// UpdateStatus advances a command's status and optional result payload.
// Terminal commands (applied or rejected) and backward transitions from
// delivered to pending return ports.ErrConflict.
func (r *CommandRepo) UpdateStatus(ctx context.Context, deviceID string, cseq int64, status string, result *JSONB) (Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", "update_status", err)
		return Command{}, err
	}
	if !IsValidCommandStatus(status) {
		err = fmt.Errorf("%w: invalid command status %q", ports.ErrInvalidInput, status)
		r.store.logOp(ctx, acct, "", "", "commands", "update_status", err)
		return Command{}, err
	}
	validResult, err := ensureValidOptionalJSON(result)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "update_status", err)
		return Command{}, err
	}

	var out Command
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existing Command
		if err := mapDBErr(r.store.withUpdateLock(tx).
			Where("device_id = ? AND cseq = ? AND account_id = ?", deviceID, cseq, acct).
			Take(&existing).Error); err != nil {
			return err
		}
		if IsTerminalCommandStatus(existing.Status) {
			return ports.ErrConflict
		}
		if existing.Status == CommandStatusDelivered && status == CommandStatusPending {
			return ports.ErrConflict
		}
		updates := map[string]any{"status": status}
		if validResult != nil {
			updates["result"] = *validResult
		}
		res := tx.Model(&Command{}).
			Where("device_id = ? AND cseq = ? AND account_id = ?", deviceID, cseq, acct).
			Updates(updates)
		if err := mapDBErr(res.Error); err != nil {
			return err
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		existing.Status = status
		if validResult != nil {
			existing.Result = validResult
		}
		existing.normalize()
		out = existing
		return nil
	})
	r.store.logOp(ctx, acct, "", "", "commands", "update_status", err)
	if err != nil {
		return Command{}, err
	}
	return out, nil
}

// ListPending returns pending commands for deviceID in ascending cseq order.
func (r *CommandRepo) ListPending(ctx context.Context, deviceID string, limit int) ([]Command, error) {
	return r.listByStatuses(ctx, deviceID, []string{CommandStatusPending}, limit, "list_pending")
}

// ListUnacked returns pending or delivered (unacknowledged) commands for
// deviceID in ascending cseq order for reconnect replay.
func (r *CommandRepo) ListUnacked(ctx context.Context, deviceID string, limit int) ([]Command, error) {
	return r.listByStatuses(ctx, deviceID, []string{CommandStatusPending, CommandStatusDelivered}, limit, "list_unacked")
}

func (r *CommandRepo) listByStatuses(ctx context.Context, deviceID string, statuses []string, limit int, op string) ([]Command, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", op, err)
		return nil, err
	}
	if strings.TrimSpace(deviceID) == "" {
		r.store.logOp(ctx, acct, "", "", "commands", op, nil)
		return nil, nil
	}
	normLimit := (ports.ListOpts{Limit: limit}).NormalizeLimit()
	var rows []Command
	err = mapDBErr(r.store.dbFor(ctx).
		Where("account_id = ? AND device_id = ? AND status IN ?", acct, deviceID, statuses).
		Order("cseq ASC").
		Limit(normLimit).
		Find(&rows).Error)
	r.store.logOp(ctx, acct, "", "", "commands", op, err)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// Delete removes a command by composite "<device_id>:<cseq>" id for the
// caller's account.
func (r *CommandRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "commands", "delete", err)
		return err
	}
	deviceID, cseq, ok := ParseSeqID(id)
	if !ok {
		r.store.logOp(ctx, acct, "", "", "commands", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).
		Where("device_id = ? AND cseq = ? AND account_id = ?", deviceID, cseq, acct).
		Delete(&Command{})
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "commands", "delete", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, acct, "", "", "commands", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, acct, "", "", "commands", "delete", nil)
	return nil
}

// ---------------------------------------------------------------------------
// BotLeaseRepo (bot_leases — tenant scope, PK bot_id)
// ---------------------------------------------------------------------------

// BotLeaseRepo implements ports.BotLeaseRepo[BotLease] over bot_leases plus
// atomic fenced grant, renewal, expiry takeover, forced pin takeover, and
// release helpers for HA-LEASE.
type BotLeaseRepo struct {
	store *Store
}

// Get fetches a bot lease by botID scoped to the caller's account.
func (r *BotLeaseRepo) Get(ctx context.Context, botID string) (BotLease, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", botID, "", "bot_leases", "get", err)
		return BotLease{}, err
	}
	if strings.TrimSpace(botID) == "" {
		r.store.logOp(ctx, acct, "", "", "bot_leases", "get", ports.ErrNotFound)
		return BotLease{}, ports.ErrNotFound
	}
	var out BotLease
	err = mapDBErr(r.store.dbFor(ctx).
		Where("bot_id = ? AND account_id = ?", botID, acct).
		Take(&out).Error)
	r.store.logOp(ctx, acct, botID, "", "bot_leases", "get", err)
	if err != nil {
		return BotLease{}, err
	}
	return out, nil
}

// List returns one cursor-paginated page of bot leases for the caller's account
// ordered ascending by bot_id.
func (r *BotLeaseRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[BotLease], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "bot_leases", "list", err)
		return ports.Page[BotLease]{}, err
	}
	afterBot, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "bot_leases", "list", err)
		return ports.Page[BotLease]{}, err
	}

	limit := opts.NormalizeLimit()
	q := r.store.dbFor(ctx).Model(&BotLease{}).Where("account_id = ?", acct)
	if afterBot != "" {
		q = q.Where("bot_id > ?", afterBot)
	}
	for _, k := range sortedFilterKeys(opts.Filter) {
		v := opts.Filter[k]
		switch k {
		case "device_id":
			q = q.Where("device_id = ?", v)
		default:
			err = fmt.Errorf("%w: unsupported filter %q", ports.ErrInvalidInput, k)
			r.store.logOp(ctx, acct, "", "", "bot_leases", "list", err)
			return ports.Page[BotLease]{}, err
		}
	}

	var rows []BotLease
	if err := mapDBErr(q.Order("bot_id ASC").Limit(limit + 1).Find(&rows).Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "bot_leases", "list", err)
		return ports.Page[BotLease]{}, err
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].BotID)
	}
	r.store.logOp(ctx, acct, "", "", "bot_leases", "list", nil)
	return ports.Page[BotLease]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a bot lease for the caller's account. It returns
// ports.ErrConflict when bot_id is owned by another account and
// ports.ErrNotFound when device_id is not owned by the caller's account.
func (r *BotLeaseRepo) Put(ctx context.Context, item BotLease) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", item.BotID, "", "bot_leases", "put", err)
		return err
	}
	if item.AccountID != "" && item.AccountID != acct {
		err = fmt.Errorf("%w: bot_lease account_id mismatch", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, item.BotID, "", "bot_leases", "put", err)
		return err
	}
	if err := validateChar26(item.BotID, "bot_id"); err != nil {
		r.store.logOp(ctx, acct, "", "", "bot_leases", "put", err)
		return err
	}
	if err := validateChar26(item.DeviceID, "device_id"); err != nil {
		r.store.logOp(ctx, acct, item.BotID, "", "bot_leases", "put", err)
		return err
	}
	if item.Fence < 1 {
		err = fmt.Errorf("%w: fence must be >= 1", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, item.BotID, "", "bot_leases", "put", err)
		return err
	}
	if item.ExpiresAt.IsZero() {
		err = fmt.Errorf("%w: expires_at must not be zero", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, item.BotID, "", "bot_leases", "put", err)
		return err
	}
	item.AccountID = acct
	item.normalize()

	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existingAcct string
		lookupErr := tx.Table("bot_leases").
			Select("account_id").
			Where("bot_id = ?", item.BotID).
			Take(&existingAcct).Error
		if lookupErr == nil {
			if trimChar26(existingAcct) != acct {
				return ports.ErrConflict
			}
		} else if !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return mapDBErr(lookupErr)
		}

		if err := r.store.assertDeviceOwned(tx, acct, item.DeviceID); err != nil {
			return err
		}

		res := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "bot_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"device_id", "fence", "expires_at"}),
			Where: clause.Where{
				Exprs: []clause.Expression{
					clause.Expr{SQL: "bot_leases.account_id = EXCLUDED.account_id"},
				},
			},
		}).Create(&item)
		if err := mapDBErr(res.Error); err != nil {
			return err
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	r.store.logOp(ctx, acct, item.BotID, "", "bot_leases", "put", err)
	return err
}

// AcquireOrTakeover atomically grants a lease (fence=1) if none exists, extends
// expires_at if already held by deviceID, or takes over with fence+1 if held by
// another device and expired at or before now. Active leases held by another
// device or belonging to another account return ports.ErrConflict.
func (r *BotLeaseRepo) AcquireOrTakeover(ctx context.Context, botID, deviceID string, now, expiresAt time.Time) (BotLease, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", botID, "", "bot_leases", "acquire", err)
		return BotLease{}, err
	}
	if err := validateChar26(botID, "bot_id"); err != nil {
		r.store.logOp(ctx, acct, "", "", "bot_leases", "acquire", err)
		return BotLease{}, err
	}
	if err := validateChar26(deviceID, "device_id"); err != nil {
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "acquire", err)
		return BotLease{}, err
	}
	if now.IsZero() {
		now = r.store.now()
	} else {
		now = normalizeTime(now)
	}
	if expiresAt.IsZero() {
		err = fmt.Errorf("%w: expires_at must not be zero", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "acquire", err)
		return BotLease{}, err
	}
	expiresAt = normalizeTime(expiresAt)
	if !expiresAt.After(now) {
		err = fmt.Errorf("%w: expires_at must be after now", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "acquire", err)
		return BotLease{}, err
	}

	var out BotLease
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := r.store.assertDeviceOwned(tx, acct, deviceID); err != nil {
			return err
		}

		initial := BotLease{
			BotID:     botID,
			AccountID: acct,
			DeviceID:  deviceID,
			Fence:     1,
			ExpiresAt: expiresAt,
		}
		initial.normalize()

		// Retry once if a concurrent holder releases the row between
		// INSERT ... ON CONFLICT DO NOTHING and SELECT ... FOR UPDATE.
		for attempt := 0; attempt < 2; attempt++ {
			ins := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "bot_id"}},
				DoNothing: true,
			}).Create(&initial)
			if err := mapDBErr(ins.Error); err != nil {
				return err
			}
			if ins.RowsAffected == 1 {
				out = initial
				return nil
			}

			var existing BotLease
			findErr := r.store.withUpdateLock(tx).
				Where("bot_id = ?", botID).
				Take(&existing).Error
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				continue
			}
			if err := mapDBErr(findErr); err != nil {
				return err
			}
			if existing.AccountID != acct {
				return ports.ErrConflict
			}

			if existing.DeviceID == deviceID {
				if err := mapDBErr(tx.Model(&BotLease{}).
					Where("bot_id = ? AND account_id = ?", botID, acct).
					Update("expires_at", expiresAt).Error); err != nil {
					return err
				}
				existing.ExpiresAt = expiresAt
				existing.normalize()
				out = existing
				return nil
			}

			if existing.ExpiresAt.After(now) {
				return ports.ErrConflict
			}

			nextFence := existing.Fence + 1
			if err := mapDBErr(tx.Model(&BotLease{}).
				Where("bot_id = ? AND account_id = ?", botID, acct).
				Updates(map[string]any{
					"device_id":  deviceID,
					"fence":      nextFence,
					"expires_at": expiresAt,
				}).Error); err != nil {
				return err
			}
			existing.DeviceID = deviceID
			existing.Fence = nextFence
			existing.ExpiresAt = expiresAt
			existing.normalize()
			out = existing
			return nil
		}
		return ports.ErrConflict
	})
	r.store.logOp(ctx, acct, botID, "", "bot_leases", "acquire", err)
	if err != nil {
		return BotLease{}, err
	}
	return out, nil
}

// Renew extends expires_at only when the lease is currently held by deviceID
// with the exact matching fence. Returns ports.ErrNotFound when no lease exists
// for the caller's account and ports.ErrConflict on a stale fence or holder.
func (r *BotLeaseRepo) Renew(ctx context.Context, botID, deviceID string, fence int64, expiresAt time.Time) (BotLease, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", botID, "", "bot_leases", "renew", err)
		return BotLease{}, err
	}
	if fence < 1 || expiresAt.IsZero() {
		err = fmt.Errorf("%w: fence must be >= 1 and expires_at non-zero", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "renew", err)
		return BotLease{}, err
	}
	expiresAt = normalizeTime(expiresAt)

	var out BotLease
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existing BotLease
		if err := mapDBErr(r.store.withUpdateLock(tx).
			Where("bot_id = ? AND account_id = ?", botID, acct).
			Take(&existing).Error); err != nil {
			return err
		}
		if existing.DeviceID != deviceID || existing.Fence != fence {
			return ports.ErrConflict
		}
		if err := mapDBErr(tx.Model(&BotLease{}).
			Where("bot_id = ? AND account_id = ? AND device_id = ? AND fence = ?", botID, acct, deviceID, fence).
			Update("expires_at", expiresAt).Error); err != nil {
			return err
		}
		existing.ExpiresAt = expiresAt
		existing.normalize()
		out = existing
		return nil
	})
	r.store.logOp(ctx, acct, botID, "", "bot_leases", "renew", err)
	if err != nil {
		return BotLease{}, err
	}
	return out, nil
}

// ForceTakeover pins botID to deviceID (owned by the caller's account),
// granting fence=1 if absent or incrementing fence+1 if an existing lease is
// owned by the same account.
func (r *BotLeaseRepo) ForceTakeover(ctx context.Context, botID, deviceID string, expiresAt time.Time) (BotLease, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", botID, "", "bot_leases", "force_takeover", err)
		return BotLease{}, err
	}
	if err := validateChar26(botID, "bot_id"); err != nil {
		r.store.logOp(ctx, acct, "", "", "bot_leases", "force_takeover", err)
		return BotLease{}, err
	}
	if err := validateChar26(deviceID, "device_id"); err != nil {
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "force_takeover", err)
		return BotLease{}, err
	}
	if expiresAt.IsZero() {
		err = fmt.Errorf("%w: expires_at must not be zero", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "force_takeover", err)
		return BotLease{}, err
	}
	expiresAt = normalizeTime(expiresAt)

	var out BotLease
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		if err := r.store.assertDeviceOwned(tx, acct, deviceID); err != nil {
			return err
		}
		initial := BotLease{
			BotID:     botID,
			AccountID: acct,
			DeviceID:  deviceID,
			Fence:     1,
			ExpiresAt: expiresAt,
		}
		initial.normalize()

		for attempt := 0; attempt < 2; attempt++ {
			ins := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "bot_id"}},
				DoNothing: true,
			}).Create(&initial)
			if err := mapDBErr(ins.Error); err != nil {
				return err
			}
			if ins.RowsAffected == 1 {
				out = initial
				return nil
			}

			var existing BotLease
			findErr := r.store.withUpdateLock(tx).
				Where("bot_id = ?", botID).
				Take(&existing).Error
			if errors.Is(findErr, gorm.ErrRecordNotFound) {
				continue
			}
			if err := mapDBErr(findErr); err != nil {
				return err
			}
			if existing.AccountID != acct {
				return ports.ErrConflict
			}
			nextFence := existing.Fence + 1
			if err := mapDBErr(tx.Model(&BotLease{}).
				Where("bot_id = ? AND account_id = ?", botID, acct).
				Updates(map[string]any{
					"device_id":  deviceID,
					"fence":      nextFence,
					"expires_at": expiresAt,
				}).Error); err != nil {
				return err
			}
			existing.DeviceID = deviceID
			existing.Fence = nextFence
			existing.ExpiresAt = expiresAt
			existing.normalize()
			out = existing
			return nil
		}
		return ports.ErrConflict
	})
	r.store.logOp(ctx, acct, botID, "", "bot_leases", "force_takeover", err)
	if err != nil {
		return BotLease{}, err
	}
	return out, nil
}

// Release removes a bot lease only when held by deviceID with the matching fence.
func (r *BotLeaseRepo) Release(ctx context.Context, botID, deviceID string, fence int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", botID, "", "bot_leases", "release", err)
		return err
	}
	if fence < 1 {
		err = fmt.Errorf("%w: fence must be >= 1", ports.ErrInvalidInput)
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "release", err)
		return err
	}
	err = r.store.Tx.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFor(txCtx)
		var existing BotLease
		if err := mapDBErr(r.store.withUpdateLock(tx).
			Where("bot_id = ? AND account_id = ?", botID, acct).
			Take(&existing).Error); err != nil {
			return err
		}
		if existing.DeviceID != deviceID || existing.Fence != fence {
			return ports.ErrConflict
		}
		res := tx.Where("bot_id = ? AND account_id = ? AND device_id = ? AND fence = ?", botID, acct, deviceID, fence).
			Delete(&BotLease{})
		if err := mapDBErr(res.Error); err != nil {
			return err
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	r.store.logOp(ctx, acct, botID, "", "bot_leases", "release", err)
	return err
}

// Delete removes a bot lease by botID scoped to the caller's account.
func (r *BotLeaseRepo) Delete(ctx context.Context, botID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", botID, "", "bot_leases", "delete", err)
		return err
	}
	if strings.TrimSpace(botID) == "" {
		r.store.logOp(ctx, acct, "", "", "bot_leases", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("bot_id = ? AND account_id = ?", botID, acct).Delete(&BotLease{})
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "delete", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, acct, botID, "", "bot_leases", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, acct, botID, "", "bot_leases", "delete", nil)
	return nil
}

// ---------------------------------------------------------------------------
// BlobMetaRepo (blobs — tenant scope, composite PK (sha256, account_id))
// ---------------------------------------------------------------------------

// BlobMetaRepo implements ports.BlobMetaRepo[Blob] over the blobs metadata table.
type BlobMetaRepo struct {
	store *Store
}

// Get fetches blob metadata by sha256 scoped to the caller's account.
func (r *BlobMetaRepo) Get(ctx context.Context, sha256 string) (Blob, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "blobs", "get", err)
		return Blob{}, err
	}
	if strings.TrimSpace(sha256) == "" {
		r.store.logOp(ctx, acct, "", "", "blobs", "get", ports.ErrNotFound)
		return Blob{}, ports.ErrNotFound
	}
	var out Blob
	err = mapDBErr(r.store.dbFor(ctx).
		Where("sha256 = ? AND account_id = ?", sha256, acct).
		Take(&out).Error)
	r.store.logOp(ctx, acct, "", "", "blobs", "get", err)
	if err != nil {
		return Blob{}, err
	}
	return out, nil
}

// List returns one cursor-paginated page of blob metadata rows for the caller's
// account ordered ascending by sha256.
func (r *BlobMetaRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Blob], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "blobs", "list", err)
		return ports.Page[Blob]{}, err
	}
	afterSHA, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "blobs", "list", err)
		return ports.Page[Blob]{}, err
	}

	limit := opts.NormalizeLimit()
	q := r.store.dbFor(ctx).Model(&Blob{}).Where("account_id = ?", acct)
	if afterSHA != "" {
		q = q.Where("sha256 > ?", afterSHA)
	}
	for _, k := range sortedFilterKeys(opts.Filter) {
		v := opts.Filter[k]
		switch k {
		case "content_type":
			q = q.Where("content_type = ?", v)
		default:
			err = fmt.Errorf("%w: unsupported filter %q", ports.ErrInvalidInput, k)
			r.store.logOp(ctx, acct, "", "", "blobs", "list", err)
			return ports.Page[Blob]{}, err
		}
	}

	var rows []Blob
	if err := mapDBErr(q.Order("sha256 ASC").Limit(limit + 1).Find(&rows).Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "blobs", "list", err)
		return ports.Page[Blob]{}, err
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].SHA256)
	}
	r.store.logOp(ctx, acct, "", "", "blobs", "list", nil)
	return ports.Page[Blob]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a blob metadata row keyed by (sha256, account_id).
func (r *BlobMetaRepo) Put(ctx context.Context, item Blob) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "blobs", "put", err)
		return err
	}
	item, err = r.prepareBlob(acct, item)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "blobs", "put", err)
		return err
	}
	err = mapDBErr(r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "sha256"}, {Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"size", "content_type"}),
	}).Create(&item).Error)
	r.store.logOp(ctx, acct, "", "", "blobs", "put", err)
	return err
}

// PutIfAbsent inserts a blob metadata row only when (sha256, account_id) does
// not already exist, returning created=true on insert and created=false on
// dedupe hit.
func (r *BlobMetaRepo) PutIfAbsent(ctx context.Context, item Blob) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "blobs", "put_if_absent", err)
		return false, err
	}
	item, err = r.prepareBlob(acct, item)
	if err != nil {
		r.store.logOp(ctx, acct, "", "", "blobs", "put_if_absent", err)
		return false, err
	}
	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "sha256"}, {Name: "account_id"}},
		DoNothing: true,
	}).Create(&item)
	err = mapDBErr(res.Error)
	r.store.logOp(ctx, acct, "", "", "blobs", "put_if_absent", err)
	if err != nil {
		return false, err
	}
	return res.RowsAffected > 0, nil
}

// Exists reports whether sha256 is recorded for the caller's account.
func (r *BlobMetaRepo) Exists(ctx context.Context, sha256 string) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "blobs", "exists", err)
		return false, err
	}
	if strings.TrimSpace(sha256) == "" {
		r.store.logOp(ctx, acct, "", "", "blobs", "exists", nil)
		return false, nil
	}
	var count int64
	err = mapDBErr(r.store.dbFor(ctx).
		Model(&Blob{}).
		Where("sha256 = ? AND account_id = ?", sha256, acct).
		Count(&count).Error)
	r.store.logOp(ctx, acct, "", "", "blobs", "exists", err)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

func (r *BlobMetaRepo) prepareBlob(acct string, item Blob) (Blob, error) {
	if item.AccountID != "" && item.AccountID != acct {
		return Blob{}, fmt.Errorf("%w: blob account_id mismatch", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(item.SHA256) == "" {
		return Blob{}, fmt.Errorf("%w: blob sha256 must not be empty", ports.ErrInvalidInput)
	}
	if item.Size < 0 {
		return Blob{}, fmt.Errorf("%w: blob size must be non-negative", ports.ErrInvalidInput)
	}
	item.AccountID = acct
	if item.CreatedAt.IsZero() {
		item.CreatedAt = r.store.now()
	}
	item.normalize()
	return item, nil
}

// Delete removes blob metadata by sha256 scoped to the caller's account.
func (r *BlobMetaRepo) Delete(ctx context.Context, sha256 string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "", "", "", "blobs", "delete", err)
		return err
	}
	if strings.TrimSpace(sha256) == "" {
		r.store.logOp(ctx, acct, "", "", "blobs", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("sha256 = ? AND account_id = ?", sha256, acct).Delete(&Blob{})
	if err := mapDBErr(res.Error); err != nil {
		r.store.logOp(ctx, acct, "", "", "blobs", "delete", err)
		return err
	}
	if res.RowsAffected == 0 {
		r.store.logOp(ctx, acct, "", "", "blobs", "delete", ports.ErrNotFound)
		return ports.ErrNotFound
	}
	r.store.logOp(ctx, acct, "", "", "blobs", "delete", nil)
	return nil
}
