package computers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const logEventName = "db.db_computers"

type txContextKey struct{}

// StoreOption configures a *Store created via NewStore, Open, or OpenSQLDB.
type StoreOption func(*Store)

// WithLogger sets the structured logger used to emit db.db_computers events.
// When nil or omitted, logging is discarded.
func WithLogger(l *slog.Logger) StoreOption {
	return func(s *Store) {
		if l != nil {
			s.logger = l
		}
	}
}

// Store owns the GORM database handle for the 0007_computers_plans schema group,
// coordinates atomic transactions (ports.Tx), and vends the five typed
// repositories.
type Store struct {
	db      *gorm.DB
	dialect Dialect
	ownsDB  bool
	logger  *slog.Logger
}

// Compile-time port assertions.
var (
	_ ports.Tx                                           = (*Store)(nil)
	_ ports.ComputerRepo[Computer]                       = (*ComputerRepository)(nil)
	_ ports.SignInRequestRepo[SignInRequest]             = (*SignInRequestRepository)(nil)
	_ ports.PlanRepo[Plan]                               = (*PlanRepository)(nil)
	_ ports.EntitlementOverrideRepo[EntitlementOverride] = (*EntitlementOverrideRepository)(nil)
	_ ports.KeyEscrowRepo[KeyEscrow]                     = (*KeyEscrowRepository)(nil)
)

// NewStore builds a *Store around an initialized *gorm.DB.
func NewStore(db *gorm.DB, dialect Dialect, opts ...StoreOption) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("computers: gorm.DB must not be nil: %w", ports.ErrInvalidInput)
	}
	if dialect != DialectPostgres && dialect != DialectSQLite {
		return nil, fmt.Errorf("computers: unsupported dialect %q: %w", dialect, ports.ErrInvalidInput)
	}
	s := &Store{
		db:      db,
		dialect: dialect,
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
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}

// InTx executes fn inside a database transaction bound to the derived context.
// Nested InTx calls reuse the active transaction with GORM savepoints.
// Returning an error or panicking rolls back all writes within fn.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if fn == nil {
		return fmt.Errorf("computers: tx callback must not be nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	base := s.dbFor(ctx)
	return base.Transaction(func(tx *gorm.DB) error {
		return fn(context.WithValue(ctx, txContextKey{}, tx))
	})
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx, ok := ctx.Value(txContextKey{}).(*gorm.DB); ok && tx != nil {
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
		case errors.Is(err, ports.ErrInvalidInput):
			outcome = "invalid_input"
		default:
			outcome = "error"
		}
	}
	s.logger.InfoContext(ctx, logEventName,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("table", table),
		slog.String("op", op),
	)
}

// Computers returns the ComputerRepository bound to s.
func (s *Store) Computers() *ComputerRepository { return &ComputerRepository{store: s} }

// SignInRequests returns the SignInRequestRepository bound to s.
func (s *Store) SignInRequests() *SignInRequestRepository { return &SignInRequestRepository{store: s} }

// Plans returns the PlanRepository bound to s.
func (s *Store) Plans() *PlanRepository { return &PlanRepository{store: s} }

// EntitlementOverrides returns the EntitlementOverrideRepository bound to s.
func (s *Store) EntitlementOverrides() *EntitlementOverrideRepository {
	return &EntitlementOverrideRepository{store: s}
}

// KeyEscrows returns the KeyEscrowRepository bound to s.
func (s *Store) KeyEscrows() *KeyEscrowRepository { return &KeyEscrowRepository{store: s} }

func encodeCursor(key string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(key))
}

func decodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", fmt.Errorf("computers: invalid cursor: %w", ports.ErrInvalidInput)
	}
	return string(b), nil
}

func validateChar26(field, value string, required bool) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if required {
			return fmt.Errorf("computers: %s is required: %w", field, ports.ErrInvalidInput)
		}
		return nil
	}
	if len(trimmed) > ulidLength {
		return fmt.Errorf("computers: %s exceeds %d chars: %w", field, ulidLength, ports.ErrInvalidInput)
	}
	return nil
}

func validateAccountMatch(ctxAcct, itemAcct string) error {
	if trimmed := strings.TrimSpace(itemAcct); trimmed != "" && trimmed != ctxAcct {
		return fmt.Errorf("computers: item account_id does not match context account: %w", ports.ErrInvalidInput)
	}
	return nil
}

func validateJSONField(field string, raw JSON) error {
	if len(raw) == 0 || !json.Valid(raw) {
		return fmt.Errorf("computers: %s must be valid JSON: %w", field, ports.ErrInvalidInput)
	}
	return nil
}

// -----------------------------------------------------------------------------
// ComputerRepository (computers, tenant + bot scope)
// -----------------------------------------------------------------------------

// ComputerRepository implements ports.ComputerRepo[Computer].
type ComputerRepository struct {
	store *Store
}

// Get retrieves a computer by id within the context account.
func (r *ComputerRepository) Get(ctx context.Context, id string) (Computer, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "get", "", "", "", err)
		return Computer{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "computers", "get", acct, "", "", err)
		return Computer{}, err
	}

	var out Computer
	err = r.store.dbFor(ctx).
		Where("account_id = ? AND id = ?", acct, id).
		Take(&out).Error
	err = mapError(err)
	r.store.logOp(ctx, "computers", "get", acct, "", "", err)
	if err != nil {
		return Computer{}, err
	}
	return out, nil
}

// List returns a cursor-paginated page of computers for the context account.
func (r *ComputerRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Computer], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "list", "", "", "", err)
		return ports.Page[Computer]{}, err
	}
	after, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "computers", "list", acct, "", "", err)
		return ports.Page[Computer]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&Computer{}).Where("account_id = ?", acct)
	if after != "" {
		q = q.Where("id > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "name":
			q = q.Where("name = ?", v)
		case "provider":
			q = q.Where("provider = ?", v)
		case "state":
			q = q.Where("state = ?", v)
		case "role":
			q = q.Where("role = ?", v)
		case "region":
			q = q.Where("region = ?", v)
		case "device_id":
			q = q.Where("device_id = ?", v)
		case "always_on":
			b, parseErr := strconv.ParseBool(v)
			if parseErr != nil {
				err = fmt.Errorf("computers: invalid always_on filter: %w", ports.ErrInvalidInput)
				r.store.logOp(ctx, "computers", "list", acct, "", "", err)
				return ports.Page[Computer]{}, err
			}
			q = q.Where("always_on = ?", b)
		default:
			err = fmt.Errorf("computers: unsupported filter key %q: %w", k, ports.ErrInvalidInput)
			r.store.logOp(ctx, "computers", "list", acct, "", "", err)
			return ports.Page[Computer]{}, err
		}
	}

	var rows []Computer
	err = mapError(q.Order("id ASC").Limit(limit + 1).Find(&rows).Error)
	r.store.logOp(ctx, "computers", "list", acct, "", "", err)
	if err != nil {
		return ports.Page[Computer]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Computer]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a computer within the context account. Attempting to
// overwrite a computer ID owned by another account leaves that row untouched
// and returns ports.ErrConflict.
func (r *ComputerRepository) Put(ctx context.Context, item Computer) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "put", "", "", "", err)
		return err
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		r.store.logOp(ctx, "computers", "put", acct, "", "", err)
		return err
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		r.store.logOp(ctx, "computers", "put", acct, "", "", err)
		return err
	}
	if item.DeviceID != nil {
		if err := validateChar26("device_id", *item.DeviceID, false); err != nil {
			r.store.logOp(ctx, "computers", "put", acct, "", "", err)
			return err
		}
	}

	item.AccountID = acct
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now().UTC()
	} else {
		item.CreatedAt = item.CreatedAt.UTC()
	}
	item.LastActiveAt = utcTimePtr(item.LastActiveAt)

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"name", "provider", "provider_ref", "size", "region",
			"state", "role", "always_on", "device_id", "last_active_at", "created_at",
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "computers.account_id = ?", Vars: []any{acct}},
		}},
	}).Create(&item)

	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logOp(ctx, "computers", "put", acct, "", "", err)
	return err
}

// Delete removes a computer owned by the context account.
func (r *ComputerRepository) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "delete", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "computers", "delete", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).Where("account_id = ? AND id = ?", acct, id).Delete(&Computer{})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "computers", "delete", acct, "", "", err)
	return err
}

// GetByName returns the first computer with the given name in the context account.
func (r *ComputerRepository) GetByName(ctx context.Context, name string) (Computer, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "get_by_name", "", "", "", err)
		return Computer{}, err
	}
	if strings.TrimSpace(name) == "" {
		err = fmt.Errorf("computers: name is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "computers", "get_by_name", acct, "", "", err)
		return Computer{}, err
	}
	var out Computer
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND name = ?", acct, name).
		Order("id ASC").
		Take(&out).Error)
	r.store.logOp(ctx, "computers", "get_by_name", acct, "", "", err)
	if err != nil {
		return Computer{}, err
	}
	return out, nil
}

// CountByAccount returns the number of computers belonging to the context account.
func (r *ComputerRepository) CountByAccount(ctx context.Context) (int64, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "count", "", "", "", err)
		return 0, err
	}
	var n int64
	err = mapError(r.store.dbFor(ctx).Model(&Computer{}).Where("account_id = ?", acct).Count(&n).Error)
	r.store.logOp(ctx, "computers", "count", acct, "", "", err)
	return n, err
}

// CountAlwaysOn returns the number of always-on computers for the context account.
func (r *ComputerRepository) CountAlwaysOn(ctx context.Context) (int64, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "count_always_on", "", "", "", err)
		return 0, err
	}
	var n int64
	err = mapError(r.store.dbFor(ctx).Model(&Computer{}).
		Where("account_id = ? AND always_on = ?", acct, true).
		Count(&n).Error)
	r.store.logOp(ctx, "computers", "count_always_on", acct, "", "", err)
	return n, err
}

// UpdateState updates state (and optionally last_active_at) for a computer owned
// by the context account.
func (r *ComputerRepository) UpdateState(ctx context.Context, id, state string, lastActiveAt *time.Time) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "computers", "update_state", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "computers", "update_state", acct, "", "", err)
		return err
	}
	if strings.TrimSpace(state) == "" {
		err = fmt.Errorf("computers: state is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "computers", "update_state", acct, "", "", err)
		return err
	}

	updates := map[string]any{"state": state}
	if lastActiveAt != nil {
		updates["last_active_at"] = lastActiveAt.UTC()
	}
	res := r.store.dbFor(ctx).Model(&Computer{}).
		Where("account_id = ? AND id = ?", acct, id).
		Updates(updates)
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "computers", "update_state", acct, "", "", err)
	return err
}

// -----------------------------------------------------------------------------
// SignInRequestRepository (sign_in_requests, tenant + bot scope)
// -----------------------------------------------------------------------------

// SignInRequestRepository implements ports.SignInRequestRepo[SignInRequest].
type SignInRequestRepository struct {
	store *Store
}

// Get retrieves a sign-in request by id within the context account.
func (r *SignInRequestRepository) Get(ctx context.Context, id string) (SignInRequest, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "get", "", "", "", err)
		return SignInRequest{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "get", acct, "", "", err)
		return SignInRequest{}, err
	}

	var out SignInRequest
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND id = ?", acct, id).
		Take(&out).Error)
	r.store.logOp(ctx, "sign_in_requests", "get", acct, out.BotID, "", err)
	if err != nil {
		return SignInRequest{}, err
	}
	return out, nil
}

// List returns a cursor-paginated page of sign-in requests for the context account.
func (r *SignInRequestRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[SignInRequest], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "list", "", "", "", err)
		return ports.Page[SignInRequest]{}, err
	}
	after, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "list", acct, "", "", err)
		return ports.Page[SignInRequest]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&SignInRequest{}).Where("account_id = ?", acct)
	if after != "" {
		q = q.Where("id > ?", after)
	}
	var botFilter string
	for k, v := range opts.Filter {
		switch k {
		case "bot_id":
			botFilter = v
			q = q.Where("bot_id = ?", v)
		case "computer_id":
			q = q.Where("computer_id = ?", v)
		case "site":
			q = q.Where("site = ?", v)
		case "status":
			q = q.Where("status = ?", v)
		default:
			err = fmt.Errorf("computers: unsupported sign_in_requests filter key %q: %w", k, ports.ErrInvalidInput)
			r.store.logOp(ctx, "sign_in_requests", "list", acct, botFilter, "", err)
			return ports.Page[SignInRequest]{}, err
		}
	}

	var rows []SignInRequest
	err = mapError(q.Order("id ASC").Limit(limit + 1).Find(&rows).Error)
	r.store.logOp(ctx, "sign_in_requests", "list", acct, botFilter, "", err)
	if err != nil {
		return ports.Page[SignInRequest]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[SignInRequest]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a sign-in request within the context account.
func (r *SignInRequestRepository) Put(ctx context.Context, item SignInRequest) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "put", "", item.BotID, "", err)
		return err
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "put", acct, item.BotID, "", err)
		return err
	}
	if err := validateChar26("bot_id", item.BotID, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "put", acct, item.BotID, "", err)
		return err
	}
	if err := validateChar26("computer_id", item.ComputerID, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "put", acct, item.BotID, "", err)
		return err
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "put", acct, item.BotID, "", err)
		return err
	}

	item.AccountID = acct
	if item.CreatedAt.IsZero() {
		item.CreatedAt = time.Now().UTC()
	} else {
		item.CreatedAt = item.CreatedAt.UTC()
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"bot_id", "computer_id", "site", "reason", "status", "created_at",
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "sign_in_requests.account_id = ?", Vars: []any{acct}},
		}},
	}).Create(&item)

	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logOp(ctx, "sign_in_requests", "put", acct, item.BotID, "", err)
	return err
}

// Delete removes a sign-in request owned by the context account.
func (r *SignInRequestRepository) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "delete", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "delete", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).Where("account_id = ? AND id = ?", acct, id).Delete(&SignInRequest{})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "sign_in_requests", "delete", acct, "", "", err)
	return err
}

// UpdateStatus updates the status of a sign-in request owned by the context account.
func (r *SignInRequestRepository) UpdateStatus(ctx context.Context, id, status string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "sign_in_requests", "update_status", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "sign_in_requests", "update_status", acct, "", "", err)
		return err
	}
	if strings.TrimSpace(status) == "" {
		err = fmt.Errorf("computers: status is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "sign_in_requests", "update_status", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).Model(&SignInRequest{}).
		Where("account_id = ? AND id = ?", acct, id).
		Update("status", status)
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "sign_in_requests", "update_status", acct, "", "", err)
	return err
}

// -----------------------------------------------------------------------------
// PlanRepository (plans, global scope)
// -----------------------------------------------------------------------------

// PlanRepository implements ports.PlanRepo[Plan]. Plans are global-scoped.
type PlanRepository struct {
	store *Store
}

// Get retrieves a plan by id.
func (r *PlanRepository) Get(ctx context.Context, id string) (Plan, error) {
	if strings.TrimSpace(id) == "" {
		err := fmt.Errorf("computers: plan id is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "plans", "get", "", "", "", err)
		return Plan{}, err
	}
	var out Plan
	err := mapError(r.store.dbFor(ctx).Where("id = ?", id).Take(&out).Error)
	r.store.logOp(ctx, "plans", "get", "", "", "", err)
	if err != nil {
		return Plan{}, err
	}
	return out, nil
}

// List returns a cursor-paginated page of subscription plans.
func (r *PlanRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Plan], error) {
	after, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "plans", "list", "", "", "", err)
		return ports.Page[Plan]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&Plan{})
	if after != "" {
		q = q.Where("id > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "name":
			q = q.Where("name = ?", v)
		default:
			err = fmt.Errorf("computers: unsupported plans filter key %q: %w", k, ports.ErrInvalidInput)
			r.store.logOp(ctx, "plans", "list", "", "", "", err)
			return ports.Page[Plan]{}, err
		}
	}

	var rows []Plan
	err = mapError(q.Order("id ASC").Limit(limit + 1).Find(&rows).Error)
	r.store.logOp(ctx, "plans", "list", "", "", "", err)
	if err != nil {
		return ports.Page[Plan]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[Plan]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a subscription plan.
func (r *PlanRepository) Put(ctx context.Context, item Plan) error {
	if strings.TrimSpace(item.ID) == "" {
		err := fmt.Errorf("computers: plan id is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "plans", "put", "", "", "", err)
		return err
	}
	if err := validateJSONField("entitlements", item.Entitlements); err != nil {
		r.store.logOp(ctx, "plans", "put", "", "", "", err)
		return err
	}

	err := mapError(r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"name", "entitlements"}),
	}).Create(&item).Error)
	r.store.logOp(ctx, "plans", "put", "", "", "", err)
	return err
}

// Delete removes a plan by id.
func (r *PlanRepository) Delete(ctx context.Context, id string) error {
	if strings.TrimSpace(id) == "" {
		err := fmt.Errorf("computers: plan id is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "plans", "delete", "", "", "", err)
		return err
	}
	res := r.store.dbFor(ctx).Where("id = ?", id).Delete(&Plan{})
	err := mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "plans", "delete", "", "", "", err)
	return err
}

// -----------------------------------------------------------------------------
// EntitlementOverrideRepository (account_entitlement_overrides, tenant scope)
// Composite PK: (account_id, key). Repo id argument maps to key.
// -----------------------------------------------------------------------------

// EntitlementOverrideRepository implements ports.EntitlementOverrideRepo[EntitlementOverride].
type EntitlementOverrideRepository struct {
	store *Store
}

// Get retrieves an account entitlement override by key within the context account.
func (r *EntitlementOverrideRepository) Get(ctx context.Context, key string) (EntitlementOverride, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "get", "", "", "", err)
		return EntitlementOverride{}, err
	}
	if strings.TrimSpace(key) == "" {
		err = fmt.Errorf("computers: override key is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "account_entitlement_overrides", "get", acct, "", "", err)
		return EntitlementOverride{}, err
	}

	var out EntitlementOverride
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND key = ?", acct, key).
		Take(&out).Error)
	r.store.logOp(ctx, "account_entitlement_overrides", "get", acct, "", "", err)
	if err != nil {
		return EntitlementOverride{}, err
	}
	return out, nil
}

// List returns a cursor-paginated page of entitlement overrides for the context
// account, ordered deterministically by key ASC.
func (r *EntitlementOverrideRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[EntitlementOverride], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "list", "", "", "", err)
		return ports.Page[EntitlementOverride]{}, err
	}
	after, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "list", acct, "", "", err)
		return ports.Page[EntitlementOverride]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&EntitlementOverride{}).Where("account_id = ?", acct)
	if after != "" {
		q = q.Where("key > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "key":
			q = q.Where("key = ?", v)
		case "set_by":
			q = q.Where("set_by = ?", v)
		case "reason":
			q = q.Where("reason = ?", v)
		default:
			err = fmt.Errorf("computers: unsupported account_entitlement_overrides filter key %q: %w", k, ports.ErrInvalidInput)
			r.store.logOp(ctx, "account_entitlement_overrides", "list", acct, "", "", err)
			return ports.Page[EntitlementOverride]{}, err
		}
	}

	var rows []EntitlementOverride
	err = mapError(q.Order("key ASC").Limit(limit + 1).Find(&rows).Error)
	r.store.logOp(ctx, "account_entitlement_overrides", "list", acct, "", "", err)
	if err != nil {
		return ports.Page[EntitlementOverride]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].Key)
	}
	return ports.Page[EntitlementOverride]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates an entitlement override for the context account.
func (r *EntitlementOverrideRepository) Put(ctx context.Context, item EntitlementOverride) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "put", "", "", "", err)
		return err
	}
	if strings.TrimSpace(item.Key) == "" {
		err = fmt.Errorf("computers: override key is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "account_entitlement_overrides", "put", acct, "", "", err)
		return err
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "put", acct, "", "", err)
		return err
	}
	if err := validateJSONField("value", item.Value); err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "put", acct, "", "", err)
		return err
	}

	item.AccountID = acct
	if item.SetAt.IsZero() {
		item.SetAt = time.Now().UTC()
	} else {
		item.SetAt = item.SetAt.UTC()
	}

	err = mapError(r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}, {Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "set_by", "reason", "set_at"}),
	}).Create(&item).Error)
	r.store.logOp(ctx, "account_entitlement_overrides", "put", acct, "", "", err)
	return err
}

// Delete removes an entitlement override by key within the context account.
func (r *EntitlementOverrideRepository) Delete(ctx context.Context, key string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "delete", "", "", "", err)
		return err
	}
	if strings.TrimSpace(key) == "" {
		err = fmt.Errorf("computers: override key is required: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "account_entitlement_overrides", "delete", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).Where("account_id = ? AND key = ?", acct, key).Delete(&EntitlementOverride{})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "account_entitlement_overrides", "delete", acct, "", "", err)
	return err
}

// ListAll returns all entitlement overrides for the context account ordered by key.
func (r *EntitlementOverrideRepository) ListAll(ctx context.Context) ([]EntitlementOverride, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "account_entitlement_overrides", "list_all", "", "", "", err)
		return nil, err
	}
	var rows []EntitlementOverride
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ?", acct).
		Order("key ASC").
		Find(&rows).Error)
	r.store.logOp(ctx, "account_entitlement_overrides", "list_all", acct, "", "", err)
	return rows, err
}

// -----------------------------------------------------------------------------
// KeyEscrowRepository (key_escrow, tenant scope)
// -----------------------------------------------------------------------------

// KeyEscrowRepository implements ports.KeyEscrowRepo[KeyEscrow].
type KeyEscrowRepository struct {
	store *Store
}

// Get retrieves a key escrow record by id within the context account.
func (r *KeyEscrowRepository) Get(ctx context.Context, id string) (KeyEscrow, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "key_escrow", "get", "", "", "", err)
		return KeyEscrow{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "key_escrow", "get", acct, "", "", err)
		return KeyEscrow{}, err
	}

	var out KeyEscrow
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND id = ?", acct, id).
		Take(&out).Error)
	r.store.logOp(ctx, "key_escrow", "get", acct, "", "", err)
	if err != nil {
		return KeyEscrow{}, err
	}
	return out, nil
}

// List returns a cursor-paginated page of key escrow records for the context account.
func (r *KeyEscrowRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[KeyEscrow], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "key_escrow", "list", "", "", "", err)
		return ports.Page[KeyEscrow]{}, err
	}
	after, err := decodeCursor(opts.Cursor)
	if err != nil {
		r.store.logOp(ctx, "key_escrow", "list", acct, "", "", err)
		return ports.Page[KeyEscrow]{}, err
	}
	limit := opts.NormalizeLimit()

	q := r.store.dbFor(ctx).Model(&KeyEscrow{}).Where("account_id = ?", acct)
	if after != "" {
		q = q.Where("id > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "device_id":
			q = q.Where("device_id = ?", v)
		case "name":
			q = q.Where("name = ?", v)
		default:
			err = fmt.Errorf("computers: unsupported key_escrow filter key %q: %w", k, ports.ErrInvalidInput)
			r.store.logOp(ctx, "key_escrow", "list", acct, "", "", err)
			return ports.Page[KeyEscrow]{}, err
		}
	}

	var rows []KeyEscrow
	err = mapError(q.Order("id ASC").Limit(limit + 1).Find(&rows).Error)
	r.store.logOp(ctx, "key_escrow", "list", acct, "", "", err)
	if err != nil {
		return ports.Page[KeyEscrow]{}, err
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].ID)
	}
	return ports.Page[KeyEscrow]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a key escrow record within the context account.
// Ciphertext is never logged.
func (r *KeyEscrowRepository) Put(ctx context.Context, item KeyEscrow) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "key_escrow", "put", "", "", "", err)
		return err
	}
	if err := validateChar26("id", item.ID, true); err != nil {
		r.store.logOp(ctx, "key_escrow", "put", acct, "", "", err)
		return err
	}
	if err := validateChar26("device_id", item.DeviceID, true); err != nil {
		r.store.logOp(ctx, "key_escrow", "put", acct, "", "", err)
		return err
	}
	if err := validateAccountMatch(acct, item.AccountID); err != nil {
		r.store.logOp(ctx, "key_escrow", "put", acct, "", "", err)
		return err
	}
	if len(item.Ciphertext) == 0 {
		err = fmt.Errorf("computers: ciphertext must not be empty: %w", ports.ErrInvalidInput)
		r.store.logOp(ctx, "key_escrow", "put", acct, "", "", err)
		return err
	}

	item.AccountID = acct
	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"device_id", "name", "ciphertext"}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "key_escrow.account_id = ?", Vars: []any{acct}},
		}},
	}).Create(&item)

	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrConflict
	}
	r.store.logOp(ctx, "key_escrow", "put", acct, "", "", err)
	return err
}

// Delete removes a key escrow record owned by the context account.
func (r *KeyEscrowRepository) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "key_escrow", "delete", "", "", "", err)
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		r.store.logOp(ctx, "key_escrow", "delete", acct, "", "", err)
		return err
	}

	res := r.store.dbFor(ctx).Where("account_id = ? AND id = ?", acct, id).Delete(&KeyEscrow{})
	err = mapError(res.Error)
	if err == nil && res.RowsAffected == 0 {
		err = ports.ErrNotFound
	}
	r.store.logOp(ctx, "key_escrow", "delete", acct, "", "", err)
	return err
}

// ListByDevice returns all escrowed keys for deviceID within the context account.
func (r *KeyEscrowRepository) ListByDevice(ctx context.Context, deviceID string) ([]KeyEscrow, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		r.store.logOp(ctx, "key_escrow", "list_by_device", "", "", "", err)
		return nil, err
	}
	if err := validateChar26("device_id", deviceID, true); err != nil {
		r.store.logOp(ctx, "key_escrow", "list_by_device", acct, "", "", err)
		return nil, err
	}
	var rows []KeyEscrow
	err = mapError(r.store.dbFor(ctx).
		Where("account_id = ? AND device_id = ?", acct, deviceID).
		Order("id ASC").
		Find(&rows).Error)
	r.store.logOp(ctx, "key_escrow", "list_by_device", acct, "", "", err)
	return rows, err
}
