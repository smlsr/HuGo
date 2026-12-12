package browserbackends

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const logEventName = "db.db_browser_backends"

type txContextKey struct {
	store *Store
}

// StoreOption configures a *Store created via NewStore, Open, or OpenSQLDB.
type StoreOption func(*Store)

// WithLogger sets the structured logger used to emit db.db_browser_backends
// events. When nil or omitted, logging is discarded.
func WithLogger(l *slog.Logger) StoreOption {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithClock overrides the clock used for timestamps.
func WithClock(c ports.Clock) StoreOption {
	return func(s *Store) {
		if c != nil {
			s.clock = c
		}
	}
}

// WithCipher configures the KMS EnvelopeCipher used for encrypting and
// decrypting browser_backends.secret_enc and sign_in_requests.live_view_url_enc.
func WithCipher(c EnvelopeCipher) StoreOption {
	return func(s *Store) {
		if c != nil {
			s.cipher = c
		}
	}
}

// Store owns the GORM database handle for the 0010_browser_backends schema
// group, coordinates atomic transactions (ports.Tx), and vends the tenant-scoped
// repositories.
type Store struct {
	db      *gorm.DB
	sqlDB   *sql.DB
	dialect Dialect
	ownsDB  bool
	clock   ports.Clock
	logger  *slog.Logger
	cipher  EnvelopeCipher
	spSeq   atomic.Uint64
}

// Compile-time port assertions.
var (
	_ ports.Tx                       = (*Store)(nil)
	_ ports.BrowserBackendConfigRepo = (*BackendConfigRepo)(nil)
	_ ports.BrowserRoutingRepo       = (*RoutingRepo)(nil)
)

// NewStore builds a *Store around an initialized *gorm.DB.
func NewStore(db *gorm.DB, dialect Dialect, opts ...StoreOption) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("browserbackends: gorm.DB must not be nil: %w", ports.ErrInvalidInput)
	}
	if !dialect.Valid() {
		return nil, fmt.Errorf("browserbackends: unsupported dialect %q: %w", dialect, ports.ErrInvalidInput)
	}
	s := &Store{
		db:      db,
		dialect: dialect,
		clock:   ports.RealClock{},
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// Dialect returns the active SQL dialect.
func (s *Store) Dialect() Dialect { return s.dialect }

// DB returns the underlying *gorm.DB handle.
func (s *Store) DB() *gorm.DB { return s.db }

// Close releases the underlying *sql.DB when the Store owns it (created via Open).
func (s *Store) Close() error {
	if s == nil || !s.ownsDB || s.db == nil {
		return nil
	}
	if s.sqlDB != nil {
		return s.sqlDB.Close()
	}
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

func (s *Store) now() time.Time {
	if s != nil && s.clock != nil {
		return normalizeTime(s.clock.Now())
	}
	return normalizeTime(time.Now().UTC())
}

// InTx executes fn inside an atomic database transaction bound to the derived
// context. Nested InTx calls execute inside a SQL savepoint. On PostgreSQL,
// when an account ID is present in ctx, transaction-local app.account_id is set
// to cooperate with row-level security. Returning an error or panicking rolls
// back all writes within fn.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if fn == nil {
		return fmt.Errorf("browserbackends: tx callback must not be nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if existing, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && existing != nil {
		sp := fmt.Sprintf("sp_brw_%d", s.spSeq.Add(1))
		if err := existing.WithContext(ctx).SavePoint(sp).Error; err != nil {
			return mapError(err)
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
			return mapError(err)
		}
		committed = true
		return nil
	}

	tx := s.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return mapError(tx.Error)
	}
	committed := false
	defer func() {
		if p := recover(); p != nil {
			_ = tx.Rollback()
			panic(p)
		}
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if s.dialect == DialectPostgres {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return mapError(err)
			}
		}
	}

	txCtx := context.WithValue(ctx, txContextKey{store: s}, tx)
	if err := fn(txCtx); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return mapError(err)
	}
	committed = true
	return nil
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && tx != nil {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

func (s *Store) logOp(ctx context.Context, table, op, accountID, botID, runID string, err error) {
	if s == nil || s.logger == nil {
		return
	}
	outcome := "ok"
	if err != nil {
		switch {
		case errors.Is(err, ports.ErrNotFound):
			outcome = "not_found"
		case errors.Is(err, ports.ErrConflict):
			outcome = "conflict"
		case errors.Is(err, ports.ErrMissingAccount):
			outcome = "missing_account"
		case errors.Is(err, ports.ErrInvalidInput), errors.Is(err, ports.ErrNonLoopbackDevToolsRefused):
			outcome = "invalid_input"
		default:
			outcome = "error"
		}
	}
	s.logger.InfoContext(ctx, logEventName,
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("dialect", string(s.dialect)),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("table", table),
		slog.String("op", op),
		slog.String("outcome", outcome),
	)
}

// Backends returns the BackendConfigRepo bound to s.
func (s *Store) Backends() *BackendConfigRepo { return &BackendConfigRepo{store: s} }

// Routing returns the RoutingRepo bound to s.
func (s *Store) Routing() *RoutingRepo { return &RoutingRepo{store: s} }

// Sessions returns the BrowserSessionRepo bound to s.
func (s *Store) Sessions() *BrowserSessionRepo { return &BrowserSessionRepo{store: s} }

// SignInLiveViews returns the SignInLiveViewRepo bound to s.
func (s *Store) SignInLiveViews() *SignInLiveViewRepo { return &SignInLiveViewRepo{store: s} }

func encodeCursor(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

func decodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", fmt.Errorf("browserbackends: invalid cursor: %w", ports.ErrInvalidInput)
	}
	return string(b), nil
}

func validateChar26(field, value string, required bool) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if required {
			return fmt.Errorf("browserbackends: %s is required: %w", field, ports.ErrInvalidInput)
		}
		return nil
	}
	if len(trimmed) > ulidLength {
		return fmt.Errorf("browserbackends: %s exceeds %d chars: %w", field, ulidLength, ports.ErrInvalidInput)
	}
	return nil
}

func validateAccountMatch(ctxAcct, itemAcct string) error {
	if trimmed := strings.TrimSpace(itemAcct); trimmed != "" && trimmed != ctxAcct {
		return fmt.Errorf("browserbackends: item account_id does not match context account: %w", ports.ErrInvalidInput)
	}
	return nil
}

func encodeConfigMap(cfg map[string]any) (JSON, error) {
	if len(cfg) == 0 {
		return JSON([]byte("{}")), nil
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("browserbackends: encode config json: %w", ports.ErrInvalidInput)
	}
	return JSON(raw), nil
}

func encodeBackendOrder(order []ports.BrowserBackendKind) (JSON, error) {
	if len(order) == 0 {
		return JSON([]byte("[]")), nil
	}
	raw, err := json.Marshal(order)
	if err != nil {
		return nil, fmt.Errorf("browserbackends: encode backend_order json: %w", ports.ErrInvalidInput)
	}
	return JSON(raw), nil
}

func (s *Store) botOwnedByAccount(db *gorm.DB, botID, accountID string) (bool, error) {
	var found int
	err := db.Table("bots").
		Select("1").
		Where("id = ? AND account_id = ?", botID, accountID).
		Limit(1).
		Scan(&found).Error
	return found == 1, mapError(err)
}

func (s *Store) backendOwnedByAccount(db *gorm.DB, backendID, accountID string) (bool, error) {
	var found int
	err := db.Table("browser_backends").
		Select("1").
		Where("id = ? AND account_id = ?", backendID, accountID).
		Limit(1).
		Scan(&found).Error
	return found == 1, mapError(err)
}

func (s *Store) policyOwnedByAccount(db *gorm.DB, policyID, accountID string) (bool, error) {
	var found int
	err := db.Table("browser_routing_policies").
		Select("1").
		Where("id = ? AND account_id = ?", policyID, accountID).
		Limit(1).
		Scan(&found).Error
	return found == 1, mapError(err)
}

// -----------------------------------------------------------------------------
// BackendConfigRepo (browser_backends, tenant + bot scope)
// -----------------------------------------------------------------------------

const backendMetaSelectColumns = "id, account_id, name, kind, runs_on, enabled, endpoint_url, config, credential_source, secret_ref, CASE WHEN secret_enc IS NOT NULL AND length(secret_enc) > 0 THEN TRUE ELSE FALSE END AS has_secret, health, last_probed_at, version, created_at, updated_at"

// BackendConfigRepo implements ports.BrowserBackendConfigRepo.
type BackendConfigRepo struct {
	store *Store
}

// Get retrieves a browser backend config by id within the context account.
// It never selects or returns encrypted or plaintext secret material.
func (r *BackendConfigRepo) Get(ctx context.Context, id string) (ports.BrowserBackendConfig, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserBackendConfig{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "get", "", "", "", err)
		return ports.BrowserBackendConfig{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_backends", "get", acct, "", "", err)
		return ports.BrowserBackendConfig{}, err
	}

	var rec BrowserBackendRecord
	err = mapError(r.store.dbFor(ctx).
		Select(backendMetaSelectColumns).
		Where("account_id = ? AND id = ?", acct, id).
		Take(&rec).Error)
	r.store.logOp(ctx, "browser_backends", "get", acct, "", "", err)
	if err != nil {
		return ports.BrowserBackendConfig{}, err
	}
	return rec.toPort()
}

// List returns a cursor-paginated page of browser backend configs for the context account.
func (r *BackendConfigRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.BrowserBackendConfig], error) {
	if err := ctx.Err(); err != nil {
		return ports.Page[ports.BrowserBackendConfig]{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "list", "", "", "", err)
		return ports.Page[ports.BrowserBackendConfig]{}, err
	}
	after, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "list", acct, "", "", err)
		return ports.Page[ports.BrowserBackendConfig]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).
		Model(&BrowserBackendRecord{}).
		Select(backendMetaSelectColumns).
		Where("account_id = ?", acct)
	if after != "" {
		q = q.Where("id > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "kind":
			q = q.Where("kind = ?", v)
		case "runs_on":
			q = q.Where("runs_on = ?", v)
		case "health":
			q = q.Where("health = ?", v)
		case "name":
			q = q.Where("name = ?", v)
		case "enabled":
			b, parseErr := strconv.ParseBool(v)
			if parseErr != nil {
				err = fmt.Errorf("browserbackends: invalid enabled filter: %w", ports.ErrInvalidInput)
				r.store.logOp(ctx, "browser_backends", "list", acct, "", "", err)
				return ports.Page[ports.BrowserBackendConfig]{}, err
			}
			q = q.Where("enabled = ?", b)
		default:
			err = fmt.Errorf("browserbackends: unsupported browser_backends filter key %q: %w", k, ports.ErrInvalidInput)
			r.store.logOp(ctx, "browser_backends", "list", acct, "", "", err)
			return ports.Page[ports.BrowserBackendConfig]{}, err
		}
	}

	var rows []BrowserBackendRecord
	err = mapError(q.Order("id ASC").Limit(limit + 1).Find(&rows).Error)
	r.store.logOp(ctx, "browser_backends", "list", acct, "", "", err)
	if err != nil {
		return ports.Page[ports.BrowserBackendConfig]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].ID)
	}

	items := make([]ports.BrowserBackendConfig, 0, len(rows))
	for _, row := range rows {
		dto, convErr := row.toPort()
		if convErr != nil {
			return ports.Page[ports.BrowserBackendConfig]{}, convErr
		}
		items = append(items, dto)
	}
	return ports.Page[ports.BrowserBackendConfig]{Items: items, NextCursor: nextCursor}, nil
}

func (r *BackendConfigRepo) prepareRecord(acct string, item ports.BrowserBackendConfig, version int64) (BrowserBackendRecord, error) {
	if err := validateChar26("id", item.ID, true); err != nil {
		return BrowserBackendRecord{}, err
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		return BrowserBackendRecord{}, err
	}
	if err := ports.ValidateBrowserBackendConfig(item); err != nil {
		return BrowserBackendRecord{}, err
	}
	cfgJSON, err := encodeConfigMap(item.Config)
	if err != nil {
		return BrowserBackendRecord{}, err
	}

	credSource := item.CredentialSource
	if credSource == "" {
		credSource = ports.BrowserCredentialNone
	}
	health := item.Health
	if health == "" {
		health = ports.BrowserHealthUnknown
	}
	now := r.store.now()
	createdAt := item.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = normalizeTime(createdAt)
	}
	updatedAt := item.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	} else {
		updatedAt = normalizeTime(updatedAt)
	}

	return BrowserBackendRecord{
		ID:               strings.TrimSpace(item.ID),
		AccountID:        acct,
		Name:             item.Name,
		Kind:             string(item.Kind),
		RunsOn:           string(item.RunsOn),
		Enabled:          item.Enabled,
		EndpointURL:      optionalStringPtr(item.EndpointURL),
		Config:           cfgJSON,
		CredentialSource: string(credSource),
		SecretRef:        optionalStringPtr(item.SecretRef),
		Health:           string(health),
		LastProbedAt:     normalizeTimePtr(item.LastProbedAt),
		Version:          version,
		CreatedAt:        createdAt,
		UpdatedAt:        updatedAt,
	}, nil
}

// Put inserts or updates a browser backend config within the context account,
// preserving any stored secret_enc ciphertext on update. Attempting to overwrite
// an ID owned by another account returns ports.ErrConflict.
func (r *BackendConfigRepo) Put(ctx context.Context, item ports.BrowserBackendConfig) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "put", "", "", "", err)
		return err
	}
	ver := item.Version
	if ver <= 0 {
		ver = 1
	}
	rec, err := r.prepareRecord(acct, item, ver)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "put", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).
		Omit("secret_enc").
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"name", "kind", "runs_on", "enabled", "endpoint_url",
				"config", "credential_source", "secret_ref", "health",
				"last_probed_at", "version", "updated_at",
			}),
			Where: clause.Where{Exprs: []clause.Expression{
				clause.Expr{SQL: "browser_backends.account_id = ?", Vars: []any{acct}},
			}},
		}).Create(&rec)

	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logOp(ctx, "browser_backends", "put", acct, "", "", err)
	return err
}

// PutIfVersion performs optimistic compare-and-swap creation (baseVersion == 0)
// or update (baseVersion > 0) for a browser backend config within the context account.
func (r *BackendConfigRepo) PutIfVersion(ctx context.Context, item ports.BrowserBackendConfig, baseVersion int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "put_if_version", "", "", "", err)
		return err
	}
	if baseVersion < 0 {
		err = fmt.Errorf("browserbackends: baseVersion must be non-negative: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_backends", "put_if_version", acct, "", "", err)
		return err
	}
	rec, err := r.prepareRecord(acct, item, baseVersion+1)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "put_if_version", acct, "", "", err)
		return err
	}

	if baseVersion == 0 {
		res := r.store.dbFor(ctx).
			Omit("secret_enc").
			Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoNothing: true,
			}).Create(&rec)
		err = mapError(res.Error)
		if err == nil && res.RowsAffected == 0 {
			err = ports.ErrConflict
		}
		r.store.logOp(ctx, "browser_backends", "put_if_version", acct, "", "", err)
		return err
	}

	updates := map[string]any{
		"name":              rec.Name,
		"kind":              rec.Kind,
		"runs_on":           rec.RunsOn,
		"enabled":           rec.Enabled,
		"endpoint_url":      rec.EndpointURL,
		"config":            rec.Config,
		"credential_source": rec.CredentialSource,
		"secret_ref":        rec.SecretRef,
		"health":            rec.Health,
		"last_probed_at":    rec.LastProbedAt,
		"version":           baseVersion + 1,
		"updated_at":        rec.UpdatedAt,
	}
	res := r.store.dbFor(ctx).
		Model(&BrowserBackendRecord{}).
		Where("account_id = ? AND id = ? AND version = ?", acct, rec.ID, baseVersion).
		Updates(updates)
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logOp(ctx, "browser_backends", "put_if_version", acct, "", "", err)
	return err
}

// Delete removes a browser backend config owned by the context account.
func (r *BackendConfigRepo) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "delete", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_backends", "delete", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).
		Where("account_id = ? AND id = ?", acct, id).
		Delete(&BrowserBackendRecord{})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "browser_backends", "delete", acct, "", "", err)
	return err
}

// ListByKind returns all browser backend configs of the given kind for the context account.
func (r *BackendConfigRepo) ListByKind(ctx context.Context, kind ports.BrowserBackendKind) ([]ports.BrowserBackendConfig, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "list_by_kind", "", "", "", err)
		return nil, err
	}
	if !kind.Valid() {
		err = fmt.Errorf("browserbackends: invalid browser backend kind %q: %w", kind, ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_backends", "list_by_kind", acct, "", "", err)
		return nil, err
	}

	var rows []BrowserBackendRecord
	err = mapError(r.store.dbFor(ctx).
		Select(backendMetaSelectColumns).
		Where("account_id = ? AND kind = ?", acct, string(kind)).
		Order("id ASC").
		Find(&rows).Error)
	r.store.logOp(ctx, "browser_backends", "list_by_kind", acct, "", "", err)
	if err != nil {
		return nil, err
	}
	items := make([]ports.BrowserBackendConfig, 0, len(rows))
	for _, row := range rows {
		dto, convErr := row.toPort()
		if convErr != nil {
			return nil, convErr
		}
		items = append(items, dto)
	}
	return items, nil
}

// SetEncryptedSecret stores KMS-encrypted BYOK ciphertext for a backend owned
// by the context account. Passing an empty slice clears secret_enc.
func (r *BackendConfigRepo) SetEncryptedSecret(ctx context.Context, id string, ciphertext []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "set_encrypted_secret", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_backends", "set_encrypted_secret", acct, "", "", err)
		return err
	}

	var stored any
	if len(ciphertext) > 0 {
		stored = append([]byte(nil), ciphertext...)
	} else {
		stored = nil
	}

	res := r.store.dbFor(ctx).
		Model(&BrowserBackendRecord{}).
		Where("account_id = ? AND id = ?", acct, id).
		Updates(map[string]any{
			"secret_enc": stored,
			"updated_at": r.store.now(),
		})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "browser_backends", "set_encrypted_secret", acct, "", "", err)
	return err
}

// GetEncryptedSecret returns the stored KMS-encrypted ciphertext for a backend
// owned by the context account. Returns ports.ErrNotFound across tenants or when
// no secret is stored.
func (r *BackendConfigRepo) GetEncryptedSecret(ctx context.Context, id string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "get_encrypted_secret", "", "", "", err)
		return nil, err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_backends", "get_encrypted_secret", acct, "", "", err)
		return nil, err
	}

	var rec struct {
		SecretEnc []byte `gorm:"column:secret_enc"`
	}
	err = mapError(r.store.dbFor(ctx).
		Table("browser_backends").
		Select("secret_enc").
		Where("account_id = ? AND id = ?", acct, id).
		Take(&rec).Error)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "get_encrypted_secret", acct, "", "", err)
		return nil, err
	}
	if len(rec.SecretEnc) == 0 {
		r.store.logOp(ctx, "browser_backends", "get_encrypted_secret", acct, "", "", ports.ErrNotFound)
		return nil, ports.ErrNotFound
	}
	r.store.logOp(ctx, "browser_backends", "get_encrypted_secret", acct, "", "", nil)
	return append([]byte(nil), rec.SecretEnc...), nil
}

// SetSecretPlaintext envelope-encrypts plaintext using the store's configured
// KMS EnvelopeCipher (bound to account_id and backend id) and persists it in
// browser_backends.secret_enc. Passing an empty slice clears secret_enc.
func (r *BackendConfigRepo) SetSecretPlaintext(ctx context.Context, id string, plaintext []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "set_secret_plaintext", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_backends", "set_secret_plaintext", acct, "", "", err)
		return err
	}
	if len(plaintext) == 0 {
		return r.SetEncryptedSecret(ctx, id, nil)
	}
	if r.store.cipher == nil {
		err = fmt.Errorf("browserbackends: kms envelope cipher not configured: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_backends", "set_secret_plaintext", acct, "", "", err)
		return err
	}
	ct, err := r.store.cipher.Seal(ctx, acct, backendSecretPurpose(id), plaintext)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "set_secret_plaintext", acct, "", "", err)
		return err
	}
	return r.SetEncryptedSecret(ctx, id, ct)
}

// GetSecretPlaintext fetches browser_backends.secret_enc for the context account
// and decrypts it using the store's configured KMS EnvelopeCipher.
func (r *BackendConfigRepo) GetSecretPlaintext(ctx context.Context, id string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "get_secret_plaintext", "", "", "", err)
		return nil, err
	}
	if r.store.cipher == nil {
		err = fmt.Errorf("browserbackends: kms envelope cipher not configured: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_backends", "get_secret_plaintext", acct, "", "", err)
		return nil, err
	}
	ct, err := r.GetEncryptedSecret(ctx, id)
	if err != nil {
		return nil, err
	}
	pt, err := r.store.cipher.Open(ctx, acct, backendSecretPurpose(id), ct)
	if err != nil {
		r.store.logOp(ctx, "browser_backends", "get_secret_plaintext", acct, "", "", err)
		return nil, err
	}
	return pt, nil
}

func backendSecretPurpose(id string) string {
	return "browser_backends.secret_enc:" + strings.TrimSpace(id)
}

// -----------------------------------------------------------------------------
// RoutingRepo (browser_routing_policies + browser_routing_rules, tenant + bot)
// -----------------------------------------------------------------------------

// RoutingRepo implements ports.BrowserRoutingRepo.
type RoutingRepo struct {
	store *Store
}

// GetOrgPolicy returns the org-default routing policy (bot_id IS NULL) for the context account.
func (r *RoutingRepo) GetOrgPolicy(ctx context.Context) (ports.BrowserRoutingPolicy, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "get_org_policy", "", "", "", err)
		return ports.BrowserRoutingPolicy{}, err
	}

	var rec BrowserRoutingPolicyRecord
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND bot_id IS NULL", acct).
		Take(&rec).Error)
	r.store.logOp(ctx, "browser_routing_policies", "get_org_policy", acct, "", "", err)
	if err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	return rec.toPort()
}

// PutOrgPolicy upserts the org-default routing policy with optimistic version checking.
func (r *RoutingRepo) PutOrgPolicy(ctx context.Context, policy ports.BrowserRoutingPolicy, baseVersion int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_org_policy", "", "", "", err)
		return err
	}
	if err := validateAccountMatch(acct, policy.AccountID); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_org_policy", acct, "", "", err)
		return err
	}
	if err := validateChar26("id", policy.ID, false); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_org_policy", acct, "", "", err)
		return err
	}
	if baseVersion < 0 {
		err = fmt.Errorf("browserbackends: baseVersion must be non-negative: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_routing_policies", "put_org_policy", acct, "", "", err)
		return err
	}
	if err := ports.ValidateBrowserRoutingPolicy(policy); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_org_policy", acct, "", "", err)
		return err
	}
	orderJSON, err := encodeBackendOrder(policy.BackendOrder)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_org_policy", acct, "", "", err)
		return err
	}
	screenshotMode := policy.ScreenshotMode
	if screenshotMode == "" {
		screenshotMode = ports.BrowserScreenshotOnDemand
	}
	updatedAt := policy.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = r.store.now()
	} else {
		updatedAt = normalizeTime(updatedAt)
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		db := r.store.dbFor(txCtx)
		var existing BrowserRoutingPolicyRecord
		findErr := mapError(db.Where("account_id = ? AND bot_id IS NULL", acct).Take(&existing).Error)
		if errors.Is(findErr, ports.ErrNotFound) {
			if baseVersion != 0 {
				return ports.ErrConflict
			}
			id := strings.TrimSpace(policy.ID)
			if id == "" {
				id = NewULID()
			}
			rec := BrowserRoutingPolicyRecord{
				ID:              id,
				AccountID:       acct,
				BotID:           nil,
				Mode:            string(policy.Mode),
				BackendOrder:    orderJSON,
				OfflineFallback: string(policy.OfflineFallback),
				SnapshotFirst:   policy.SnapshotFirst,
				ScreenshotMode:  string(screenshotMode),
				Version:         1,
				UpdatedAt:       updatedAt,
			}
			res := db.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoNothing: true,
			}).Create(&rec)
			if res.Error != nil {
				return mapError(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
			return nil
		}
		if findErr != nil {
			return findErr
		}
		if existing.Version != baseVersion {
			return ports.ErrConflict
		}
		if trimmedID := strings.TrimSpace(policy.ID); trimmedID != "" && trimmedID != existing.ID {
			return ports.ErrConflict
		}
		res := db.Model(&BrowserRoutingPolicyRecord{}).
			Where("account_id = ? AND id = ? AND bot_id IS NULL AND version = ?", acct, existing.ID, baseVersion).
			Updates(map[string]any{
				"mode":             string(policy.Mode),
				"backend_order":    orderJSON,
				"offline_fallback": string(policy.OfflineFallback),
				"snapshot_first":   policy.SnapshotFirst,
				"screenshot_mode":  string(screenshotMode),
				"version":          baseVersion + 1,
				"updated_at":       updatedAt,
			})
		if res.Error != nil {
			return mapError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	r.store.logOp(ctx, "browser_routing_policies", "put_org_policy", acct, "", "", err)
	return err
}

// GetBotPolicy returns the per-bot override routing policy for botID in the context account.
func (r *RoutingRepo) GetBotPolicy(ctx context.Context, botID string) (ports.BrowserRoutingPolicy, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "get_bot_policy", "", botID, "", err)
		return ports.BrowserRoutingPolicy{}, err
	}
	if err := validateChar26("bot_id", botID, true); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "get_bot_policy", acct, botID, "", err)
		return ports.BrowserRoutingPolicy{}, err
	}

	var rec BrowserRoutingPolicyRecord
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND bot_id = ?", acct, botID).
		Take(&rec).Error)
	r.store.logOp(ctx, "browser_routing_policies", "get_bot_policy", acct, botID, "", err)
	if err != nil {
		return ports.BrowserRoutingPolicy{}, err
	}
	return rec.toPort()
}

// PutBotPolicy upserts the per-bot override routing policy with optimistic version checking.
func (r *RoutingRepo) PutBotPolicy(ctx context.Context, policy ports.BrowserRoutingPolicy, baseVersion int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", "", policy.BotID, "", err)
		return err
	}
	botID := strings.TrimSpace(policy.BotID)
	if err := validateChar26("bot_id", botID, true); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", acct, botID, "", err)
		return err
	}
	if err := validateChar26("id", policy.ID, false); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", acct, botID, "", err)
		return err
	}
	if err := validateAccountMatch(acct, policy.AccountID); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", acct, botID, "", err)
		return err
	}
	if baseVersion < 0 {
		err = fmt.Errorf("browserbackends: baseVersion must be non-negative: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", acct, botID, "", err)
		return err
	}
	if err := ports.ValidateBrowserRoutingPolicy(policy); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", acct, botID, "", err)
		return err
	}
	orderJSON, err := encodeBackendOrder(policy.BackendOrder)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", acct, botID, "", err)
		return err
	}
	screenshotMode := policy.ScreenshotMode
	if screenshotMode == "" {
		screenshotMode = ports.BrowserScreenshotOnDemand
	}
	updatedAt := policy.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = r.store.now()
	} else {
		updatedAt = normalizeTime(updatedAt)
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		db := r.store.dbFor(txCtx)
		owned, ownErr := r.store.botOwnedByAccount(db, botID, acct)
		if ownErr != nil {
			return ownErr
		}
		if !owned {
			return ports.ErrNotFound
		}

		var existing BrowserRoutingPolicyRecord
		findErr := mapError(db.Where("account_id = ? AND bot_id = ?", acct, botID).Take(&existing).Error)
		if errors.Is(findErr, ports.ErrNotFound) {
			if baseVersion != 0 {
				return ports.ErrConflict
			}
			id := strings.TrimSpace(policy.ID)
			if id == "" {
				id = NewULID()
			}
			botIDPtr := botID
			rec := BrowserRoutingPolicyRecord{
				ID:              id,
				AccountID:       acct,
				BotID:           &botIDPtr,
				Mode:            string(policy.Mode),
				BackendOrder:    orderJSON,
				OfflineFallback: string(policy.OfflineFallback),
				SnapshotFirst:   policy.SnapshotFirst,
				ScreenshotMode:  string(screenshotMode),
				Version:         1,
				UpdatedAt:       updatedAt,
			}
			res := db.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoNothing: true,
			}).Create(&rec)
			if res.Error != nil {
				return mapError(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
			return nil
		}
		if findErr != nil {
			return findErr
		}
		if existing.Version != baseVersion {
			return ports.ErrConflict
		}
		if trimmedID := strings.TrimSpace(policy.ID); trimmedID != "" && trimmedID != existing.ID {
			return ports.ErrConflict
		}
		res := db.Model(&BrowserRoutingPolicyRecord{}).
			Where("account_id = ? AND id = ? AND bot_id = ? AND version = ?", acct, existing.ID, botID, baseVersion).
			Updates(map[string]any{
				"mode":             string(policy.Mode),
				"backend_order":    orderJSON,
				"offline_fallback": string(policy.OfflineFallback),
				"snapshot_first":   policy.SnapshotFirst,
				"screenshot_mode":  string(screenshotMode),
				"version":          baseVersion + 1,
				"updated_at":       updatedAt,
			})
		if res.Error != nil {
			return mapError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	r.store.logOp(ctx, "browser_routing_policies", "put_bot_policy", acct, botID, "", err)
	return err
}

// DeleteBotPolicy removes the per-bot override routing policy and its rules
// for botID in the context account.
func (r *RoutingRepo) DeleteBotPolicy(ctx context.Context, botID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "delete_bot_policy", "", botID, "", err)
		return err
	}
	if err := validateChar26("bot_id", botID, true); err != nil {
		r.store.logOp(ctx, "browser_routing_policies", "delete_bot_policy", acct, botID, "", err)
		return err
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		db := r.store.dbFor(txCtx)
		var existing BrowserRoutingPolicyRecord
		if findErr := mapError(db.Where("account_id = ? AND bot_id = ?", acct, botID).Take(&existing).Error); findErr != nil {
			return findErr
		}
		if delRulesErr := mapError(db.Where("account_id = ? AND policy_id = ?", acct, existing.ID).Delete(&BrowserRoutingRuleRecord{}).Error); delRulesErr != nil {
			return delRulesErr
		}
		res := db.Where("account_id = ? AND id = ?", acct, existing.ID).Delete(&BrowserRoutingPolicyRecord{})
		if res.Error != nil {
			return mapError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrNotFound
		}
		return nil
	})
	r.store.logOp(ctx, "browser_routing_policies", "delete_bot_policy", acct, botID, "", err)
	return err
}

// ListRules returns all rules attached to policyID in ascending (priority, id) order.
// Returns ports.ErrNotFound if policyID does not exist or belongs to another account.
func (r *RoutingRepo) ListRules(ctx context.Context, policyID string) ([]ports.BrowserRoutingRule, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_rules", "list_rules", "", "", "", err)
		return nil, err
	}
	if err := validateChar26("policy_id", policyID, true); err != nil {
		r.store.logOp(ctx, "browser_routing_rules", "list_rules", acct, "", "", err)
		return nil, err
	}

	db := r.store.dbFor(ctx)
	owned, err := r.store.policyOwnedByAccount(db, policyID, acct)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_rules", "list_rules", acct, "", "", err)
		return nil, err
	}
	if !owned {
		r.store.logOp(ctx, "browser_routing_rules", "list_rules", acct, "", "", ports.ErrNotFound)
		return nil, ports.ErrNotFound
	}

	var rows []BrowserRoutingRuleRecord
	err = mapError(db.Where("account_id = ? AND policy_id = ?", acct, policyID).
		Order("priority ASC, id ASC").
		Find(&rows).Error)
	r.store.logOp(ctx, "browser_routing_rules", "list_rules", acct, "", "", err)
	if err != nil {
		return nil, err
	}

	out := make([]ports.BrowserRoutingRule, 0, len(rows))
	for _, row := range rows {
		dto, convErr := row.toPort()
		if convErr != nil {
			return nil, convErr
		}
		out = append(out, dto)
	}
	return out, nil
}

// ReplaceRules atomically replaces all rules attached to policyID after validating
// every rule. Returns ports.ErrNotFound if policyID does not exist or belongs to
// another account, and ports.ErrConflict if a rule ID collides with another account.
func (r *RoutingRepo) ReplaceRules(ctx context.Context, policyID string, rules []ports.BrowserRoutingRule) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_routing_rules", "replace_rules", "", "", "", err)
		return err
	}
	if err := validateChar26("policy_id", policyID, true); err != nil {
		r.store.logOp(ctx, "browser_routing_rules", "replace_rules", acct, "", "", err)
		return err
	}

	now := r.store.now()
	seenIDs := make(map[string]struct{}, len(rules))
	recs := make([]BrowserRoutingRuleRecord, 0, len(rules))
	for _, rule := range rules {
		if err := validateAccountMatch(acct, rule.AccountID); err != nil {
			r.store.logOp(ctx, "browser_routing_rules", "replace_rules", acct, "", "", err)
			return err
		}
		if err := validateChar26("rule.id", rule.ID, false); err != nil {
			r.store.logOp(ctx, "browser_routing_rules", "replace_rules", acct, "", "", err)
			return err
		}
		if err := ports.ValidateBrowserRoutingRule(rule); err != nil {
			r.store.logOp(ctx, "browser_routing_rules", "replace_rules", acct, "", "", err)
			return err
		}
		id := strings.TrimSpace(rule.ID)
		if id == "" {
			id = NewULID()
		}
		if _, dup := seenIDs[id]; dup {
			err = fmt.Errorf("browserbackends: duplicate rule id %q: %w", id, ports.ErrInvalidInput)
			r.store.logOp(ctx, "browser_routing_rules", "replace_rules", acct, "", "", err)
			return err
		}
		seenIDs[id] = struct{}{}

		orderJSON, encErr := encodeBackendOrder(rule.BackendOrder)
		if encErr != nil {
			r.store.logOp(ctx, "browser_routing_rules", "replace_rules", acct, "", "", encErr)
			return encErr
		}
		createdAt := rule.CreatedAt
		if createdAt.IsZero() {
			createdAt = now
		} else {
			createdAt = normalizeTime(createdAt)
		}
		recs = append(recs, BrowserRoutingRuleRecord{
			ID:                id,
			AccountID:         acct,
			PolicyID:          policyID,
			Priority:          rule.Priority,
			DomainPattern:     strings.TrimSpace(rule.DomainPattern),
			Mode:              string(rule.Mode),
			BackendOrder:      orderJSON,
			OfflineFallback:   string(rule.OfflineFallback),
			StickyProxy:       rule.StickyProxy,
			ProxyCountry:      optionalStringPtr(strings.TrimSpace(rule.ProxyCountry)),
			PersistentContext: rule.PersistentContext,
			Locked:            rule.Locked,
			CreatedAt:         createdAt,
		})
	}

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		db := r.store.dbFor(txCtx)
		owned, ownErr := r.store.policyOwnedByAccount(db, policyID, acct)
		if ownErr != nil {
			return ownErr
		}
		if !owned {
			return ports.ErrNotFound
		}
		if delErr := mapError(db.Where("account_id = ? AND policy_id = ?", acct, policyID).Delete(&BrowserRoutingRuleRecord{}).Error); delErr != nil {
			return delErr
		}
		for i := range recs {
			res := db.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "id"}},
				DoNothing: true,
			}).Create(&recs[i])
			if res.Error != nil {
				return mapError(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
		}
		return nil
	})
	r.store.logOp(ctx, "browser_routing_rules", "replace_rules", acct, "", "", err)
	return err
}

// -----------------------------------------------------------------------------
// BrowserSessionRepo (browser_sessions, tenant + bot scope)
// -----------------------------------------------------------------------------

// BrowserSessionRepo persists tenant-scoped browser_sessions rows.
type BrowserSessionRepo struct {
	store *Store
}

// Get retrieves a browser session by id within the context account.
func (r *BrowserSessionRepo) Get(ctx context.Context, id string) (BrowserSessionRecord, error) {
	if err := ctx.Err(); err != nil {
		return BrowserSessionRecord{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_sessions", "get", "", "", "", err)
		return BrowserSessionRecord{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_sessions", "get", acct, "", "", err)
		return BrowserSessionRecord{}, err
	}

	var out BrowserSessionRecord
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND id = ?", acct, id).
		Take(&out).Error)
	r.store.logOp(ctx, "browser_sessions", "get", acct, out.BotID, derefString(out.RunID), err)
	if err != nil {
		return BrowserSessionRecord{}, err
	}
	return out, nil
}

// List returns a cursor-paginated page of browser sessions for the context account.
func (r *BrowserSessionRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[BrowserSessionRecord], error) {
	if err := ctx.Err(); err != nil {
		return ports.Page[BrowserSessionRecord]{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_sessions", "list", "", "", "", err)
		return ports.Page[BrowserSessionRecord]{}, err
	}
	after, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "browser_sessions", "list", acct, "", "", err)
		return ports.Page[BrowserSessionRecord]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&BrowserSessionRecord{}).Where("account_id = ?", acct)
	if after != "" {
		q = q.Where("id > ?", after)
	}
	var botFilter, runFilter string
	for k, v := range opts.Filter {
		switch k {
		case "bot_id":
			botFilter = v
			q = q.Where("bot_id = ?", v)
		case "run_id":
			runFilter = v
			q = q.Where("run_id = ?", v)
		case "backend_id":
			q = q.Where("backend_id = ?", v)
		case "backend_kind":
			q = q.Where("backend_kind = ?", v)
		case "tier":
			q = q.Where("tier = ?", v)
		case "site_origin":
			q = q.Where("site_origin = ?", v)
		case "state":
			q = q.Where("state = ?", v)
		default:
			err = fmt.Errorf("browserbackends: unsupported browser_sessions filter key %q: %w", k, ports.ErrInvalidInput)
			r.store.logOp(ctx, "browser_sessions", "list", acct, botFilter, runFilter, err)
			return ports.Page[BrowserSessionRecord]{}, err
		}
	}

	var rows []BrowserSessionRecord
	err = mapError(q.Order("id ASC").Limit(limit + 1).Find(&rows).Error)
	r.store.logOp(ctx, "browser_sessions", "list", acct, botFilter, runFilter, err)
	if err != nil {
		return ports.Page[BrowserSessionRecord]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[BrowserSessionRecord]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a browser session within the context account after
// verifying bot and backend ownership.
func (r *BrowserSessionRepo) Put(ctx context.Context, item BrowserSessionRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_sessions", "put", "", item.BotID, derefString(item.RunID), err)
		return err
	}
	if strings.TrimSpace(item.ID) == "" {
		item.ID = NewULID()
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
		return err
	}
	if err := validateChar26("bot_id", item.BotID, true); err != nil {
		r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
		return err
	}
	if err := validateChar26("backend_id", item.BackendID, true); err != nil {
		r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
		return err
	}
	if item.RunID != nil {
		if err := validateChar26("run_id", *item.RunID, false); err != nil {
			r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
			return err
		}
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
		return err
	}
	if !ports.BrowserBackendKind(item.BackendKind).Valid() {
		err = fmt.Errorf("browserbackends: invalid backend_kind %q: %w", item.BackendKind, ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
		return err
	}
	if !ports.BrowserTier(item.Tier).Valid() {
		err = fmt.Errorf("browserbackends: invalid tier %q: %w", item.Tier, ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
		return err
	}
	if !isValidSessionState(ports.BrowserSessionState(item.State)) {
		err = fmt.Errorf("browserbackends: invalid session state %q: %w", item.State, ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
		return err
	}

	item.AccountID = acct
	if item.StartedAt.IsZero() {
		item.StartedAt = r.store.now()
	} else {
		item.StartedAt = normalizeTime(item.StartedAt)
	}
	item.EndedAt = normalizeTimePtr(item.EndedAt)

	err = r.store.InTx(ctx, func(txCtx context.Context) error {
		db := r.store.dbFor(txCtx)
		botOK, err := r.store.botOwnedByAccount(db, item.BotID, acct)
		if err != nil {
			return err
		}
		if !botOK {
			return ports.ErrNotFound
		}
		backendOK, err := r.store.backendOwnedByAccount(db, item.BackendID, acct)
		if err != nil {
			return err
		}
		if !backendOK {
			return ports.ErrNotFound
		}
		res := db.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"bot_id", "run_id", "backend_id", "backend_kind", "tier",
				"remote_session_id", "remote_context_id", "site_origin", "state",
				"started_at", "ended_at",
			}),
			Where: clause.Where{Exprs: []clause.Expression{
				clause.Expr{SQL: "browser_sessions.account_id = ?", Vars: []any{acct}},
			}},
		}).Create(&item)
		if res.Error != nil {
			return mapError(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}
		return nil
	})
	r.store.logOp(ctx, "browser_sessions", "put", acct, item.BotID, derefString(item.RunID), err)
	return err
}

// UpdateState updates state and optionally ended_at on a browser session owned
// by the context account.
func (r *BrowserSessionRepo) UpdateState(ctx context.Context, id string, state ports.BrowserSessionState, endedAt *time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_sessions", "update_state", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_sessions", "update_state", acct, "", "", err)
		return err
	}
	if !isValidSessionState(state) {
		err = fmt.Errorf("browserbackends: invalid session state %q: %w", state, ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_sessions", "update_state", acct, "", "", err)
		return err
	}

	updates := map[string]any{"state": string(state)}
	if endedAt != nil {
		updates["ended_at"] = normalizeTime(*endedAt)
	}
	res := r.store.dbFor(ctx).
		Model(&BrowserSessionRecord{}).
		Where("account_id = ? AND id = ?", acct, id).
		Updates(updates)
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "browser_sessions", "update_state", acct, "", "", err)
	return err
}

// FindLatestContext returns the most recent browser session with a non-empty
// remote_context_id for (account_id, botID, siteOrigin).
func (r *BrowserSessionRepo) FindLatestContext(ctx context.Context, botID, siteOrigin string) (BrowserSessionRecord, error) {
	if err := ctx.Err(); err != nil {
		return BrowserSessionRecord{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_sessions", "find_latest_context", "", botID, "", err)
		return BrowserSessionRecord{}, err
	}
	if err := validateChar26("bot_id", botID, true); err != nil {
		r.store.logOp(ctx, "browser_sessions", "find_latest_context", acct, botID, "", err)
		return BrowserSessionRecord{}, err
	}
	if strings.TrimSpace(siteOrigin) == "" {
		err = fmt.Errorf("browserbackends: site_origin is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "browser_sessions", "find_latest_context", acct, botID, "", err)
		return BrowserSessionRecord{}, err
	}

	var out BrowserSessionRecord
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND bot_id = ? AND site_origin = ? AND remote_context_id IS NOT NULL AND remote_context_id <> ''", acct, botID, siteOrigin).
		Order("started_at DESC, id DESC").
		Take(&out).Error)
	r.store.logOp(ctx, "browser_sessions", "find_latest_context", acct, botID, derefString(out.RunID), err)
	if err != nil {
		return BrowserSessionRecord{}, err
	}
	return out, nil
}

// Delete removes a browser session owned by the context account.
func (r *BrowserSessionRepo) Delete(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "browser_sessions", "delete", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "browser_sessions", "delete", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).
		Where("account_id = ? AND id = ?", acct, id).
		Delete(&BrowserSessionRecord{})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "browser_sessions", "delete", acct, "", "", err)
	return err
}

func isValidSessionState(s ports.BrowserSessionState) bool {
	switch s {
	case ports.BrowserSessionActive,
		ports.BrowserSessionWaitingSignIn,
		ports.BrowserSessionClosed,
		ports.BrowserSessionFailed:
		return true
	default:
		return false
	}
}

// -----------------------------------------------------------------------------
// SignInLiveViewRepo (sign_in_requests additive Live View columns)
// -----------------------------------------------------------------------------

// SignInLiveViewRepo manages the additive Live View columns on sign_in_requests
// with KMS envelope encryption on live_view_url_enc.
type SignInLiveViewRepo struct {
	store *Store
}

// SetLiveViewHandoff updates handoff_mode, backend_kind, live_view_url_enc, and
// live_view_expires_at on a sign_in_requests row owned by the context account.
// When handoff.URL is non-empty, it is KMS-envelope-encrypted using the store's
// EnvelopeCipher bound to (account_id, signInID).
func (r *SignInLiveViewRepo) SetLiveViewHandoff(ctx context.Context, signInID string, handoff ports.LiveViewHandoff) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "set_live_view", "", "", "", err)
		return err
	}
	if err := validateChar26("sign_in_id", signInID, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "set_live_view", acct, "", "", err)
		return err
	}
	if !handoff.Mode.Valid() {
		err = fmt.Errorf("browserbackends: invalid handoff_mode %q: %w", handoff.Mode, ports.ErrInvalidInput)
		r.store.logOp(ctx, "sign_in_requests", "set_live_view", acct, "", "", err)
		return err
	}
	if !handoff.BackendKind.Valid() {
		err = fmt.Errorf("browserbackends: invalid backend_kind %q: %w", handoff.BackendKind, ports.ErrInvalidInput)
		r.store.logOp(ctx, "sign_in_requests", "set_live_view", acct, "", "", err)
		return err
	}

	var encryptedURL any
	if strings.TrimSpace(handoff.URL) != "" {
		if r.store.cipher == nil {
			err = fmt.Errorf("browserbackends: kms envelope cipher not configured: %w", ports.ErrInvalidInput)
			r.store.logOp(ctx, "sign_in_requests", "set_live_view", acct, "", "", err)
			return err
		}
		ct, sealErr := r.store.cipher.Seal(ctx, acct, signInLiveViewPurpose(signInID), []byte(handoff.URL))
		if sealErr != nil {
			r.store.logOp(ctx, "sign_in_requests", "set_live_view", acct, "", "", sealErr)
			return sealErr
		}
		encryptedURL = ct
	}

	var expiresAt *time.Time
	if !handoff.ExpiresAt.IsZero() {
		t := normalizeTime(handoff.ExpiresAt)
		expiresAt = &t
	}

	res := r.store.dbFor(ctx).
		Model(&SignInLiveViewRecord{}).
		Where("account_id = ? AND id = ?", acct, signInID).
		Updates(map[string]any{
			"handoff_mode":         string(handoff.Mode),
			"backend_kind":         string(handoff.BackendKind),
			"live_view_url_enc":    encryptedURL,
			"live_view_expires_at": expiresAt,
		})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "sign_in_requests", "set_live_view", acct, "", "", err)
	return err
}

// GetLiveViewHandoff reads the Live View handoff metadata for signInID within
// the context account. The KMS-encrypted live_view_url_enc column is ONLY
// decrypted and returned in handoff.URL when decryptURL is true (intended solely
// for authenticated takeOverSignIn responses, never list endpoints or broadcasts).
func (r *SignInLiveViewRepo) GetLiveViewHandoff(ctx context.Context, signInID string, decryptURL bool) (ports.LiveViewHandoff, error) {
	if err := ctx.Err(); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "get_live_view", "", "", "", err)
		return ports.LiveViewHandoff{}, err
	}
	if err := validateChar26("sign_in_id", signInID, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "get_live_view", acct, "", "", err)
		return ports.LiveViewHandoff{}, err
	}

	cols := "id, account_id, handoff_mode, backend_kind, live_view_expires_at"
	if decryptURL {
		cols = "id, account_id, handoff_mode, backend_kind, live_view_url_enc, live_view_expires_at"
	}

	var rec SignInLiveViewRecord
	err = mapError(r.store.dbFor(ctx).
		Select(cols).
		Where("account_id = ? AND id = ?", acct, signInID).
		Take(&rec).Error)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "get_live_view", acct, "", "", err)
		return ports.LiveViewHandoff{}, err
	}

	out := ports.LiveViewHandoff{
		Mode:        ports.LiveViewHandoffMode(rec.HandoffMode),
		BackendKind: ports.BrowserBackendKind(rec.BackendKind),
	}
	if rec.LiveViewExpiresAt != nil {
		out.ExpiresAt = normalizeTime(*rec.LiveViewExpiresAt)
	}
	if decryptURL && len(rec.LiveViewURLEnc) > 0 {
		if r.store.cipher == nil {
			err = fmt.Errorf("browserbackends: kms envelope cipher not configured: %w", ports.ErrInvalidInput)
			r.store.logOp(ctx, "sign_in_requests", "get_live_view", acct, "", "", err)
			return ports.LiveViewHandoff{}, err
		}
		pt, openErr := r.store.cipher.Open(ctx, acct, signInLiveViewPurpose(signInID), rec.LiveViewURLEnc)
		if openErr != nil {
			r.store.logOp(ctx, "sign_in_requests", "get_live_view", acct, "", "", openErr)
			return ports.LiveViewHandoff{}, openErr
		}
		out.URL = string(pt)
	}
	r.store.logOp(ctx, "sign_in_requests", "get_live_view", acct, "", "", nil)
	return out, nil
}

func signInLiveViewPurpose(signInID string) string {
	return "sign_in_requests.live_view_url_enc:" + strings.TrimSpace(signInID)
}
