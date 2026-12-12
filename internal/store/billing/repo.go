package billing

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time assertions that Store and every billing repository satisfy their
// corresponding pkg/ports contracts.
var (
	_ ports.Tx                                = (*Store)(nil)
	_ ports.PriceListRepo[PriceList]          = (*PriceListRepository)(nil)
	_ ports.VirtualKeyRepo[VirtualKey]        = (*VirtualKeyRepository)(nil)
	_ ports.CreditBalanceRepo[CreditBalance]  = (*CreditBalanceRepository)(nil)
	_ ports.UsageLedgerRepo[UsageLedgerEntry] = (*UsageLedgerRepository)(nil)
	_ ports.InvoiceRepo[Invoice]              = (*InvoiceRepository)(nil)
	_ ports.BalanceLedger                     = (*BalanceLedger)(nil)
)

type txContextKey struct {
	store *Store
}

// InTx executes fn inside a single database transaction (or a nested savepoint
// when ctx already carries an active transaction for this Store). Returning an
// error or panicking rolls back all writes performed inside fn.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if fn == nil {
		return ports.ErrInvalidInput
	}

	parent := s.dbFor(ctx)
	return parent.Transaction(func(tx *gorm.DB) error {
		txCtx := context.WithValue(ctx, txContextKey{store: s}, tx)
		return fn(txCtx)
	})
}

func (s *Store) dbFor(ctx context.Context) *gorm.DB {
	if ctx != nil {
		if tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB); ok && tx != nil {
			return tx.WithContext(ctx)
		}
	}
	return s.db.WithContext(ctx)
}

func (s *Store) inActiveTx(ctx context.Context) (*gorm.DB, bool) {
	if ctx == nil {
		return nil, false
	}
	tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB)
	return tx, ok && tx != nil
}

// PriceLists returns the global PriceListRepo implementation.
func (s *Store) PriceLists() *PriceListRepository { return &PriceListRepository{store: s} }

// VirtualKeys returns the tenant-scoped VirtualKeyRepo implementation.
func (s *Store) VirtualKeys() *VirtualKeyRepository { return &VirtualKeyRepository{store: s} }

// CreditBalances returns the tenant-scoped CreditBalanceRepo implementation.
func (s *Store) CreditBalances() *CreditBalanceRepository { return &CreditBalanceRepository{store: s} }

// UsageLedger returns the tenant-scoped UsageLedgerRepo implementation.
func (s *Store) UsageLedger() *UsageLedgerRepository { return &UsageLedgerRepository{store: s} }

// Invoices returns the tenant-scoped InvoiceRepo implementation.
func (s *Store) Invoices() *InvoiceRepository { return &InvoiceRepository{store: s} }

// BalanceLedger returns the transactional ports.BalanceLedger implementation.
func (s *Store) BalanceLedger() *BalanceLedger { return &BalanceLedger{store: s} }

func normalizeContext(ctx context.Context) (context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ctx, err
	}
	return ctx, nil
}

func requireTenantContext(ctx context.Context) (context.Context, string, error) {
	ctx, err := normalizeContext(ctx)
	if err != nil {
		return ctx, "", err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ctx, "", err
	}
	if len(acct) > maxULIDLen {
		return ctx, "", ports.ErrInvalidInput
	}
	return ctx, acct, nil
}

func encodeCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(cursor string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(raw) == 0 {
		return "", ports.ErrInvalidInput
	}
	return string(raw), nil
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ports.ErrConflict
		case "23503", "23502", "22001", "22P02":
			return ports.ErrInvalidInput
		}
	}
	msg := err.Error()
	if strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "PRIMARY KEY constraint failed") {
		return ports.ErrConflict
	}
	if strings.Contains(msg, "FOREIGN KEY constraint failed") || strings.Contains(msg, "NOT NULL constraint failed") {
		return ports.ErrInvalidInput
	}
	return err
}

// --- PriceListRepository (global scope) ---

// PriceListRepository implements ports.PriceListRepo[PriceList].
type PriceListRepository struct {
	store *Store
}

// Get retrieves a price list entry by model ID.
func (r *PriceListRepository) Get(ctx context.Context, model string) (PriceList, error) {
	ctx, err := normalizeContext(ctx)
	if err != nil {
		return PriceList{}, err
	}
	if model == "" {
		return PriceList{}, ports.ErrNotFound
	}
	var row PriceList
	err = r.store.dbFor(ctx).Where("model = ?", model).Take(&row).Error
	if err != nil {
		return PriceList{}, mapDBError(err)
	}
	return row, nil
}

// List returns a cursor-paginated page of price list rows ordered by model ASC.
func (r *PriceListRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[PriceList], error) {
	ctx, err := normalizeContext(ctx)
	if err != nil {
		return ports.Page[PriceList]{}, err
	}
	q := r.store.dbFor(ctx).Model(&PriceList{})
	if opts.Cursor != "" {
		after, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[PriceList]{}, decErr
		}
		q = q.Where("model > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "model":
			q = q.Where("model = ?", v)
		case "upstream_model":
			q = q.Where("upstream_model = ?", v)
		case "enabled":
			b, parseErr := strconv.ParseBool(v)
			if parseErr != nil {
				return ports.Page[PriceList]{}, ports.ErrInvalidInput
			}
			q = q.Where("enabled = ?", b)
		default:
			return ports.Page[PriceList]{}, ports.ErrInvalidInput
		}
	}

	limit := opts.NormalizeLimit()
	var rows []PriceList
	if err := q.Order("model ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[PriceList]{}, mapDBError(err)
	}

	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[len(rows)-1].Model)
	}
	return ports.Page[PriceList]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a price list row by model ID.
func (r *PriceListRepository) Put(ctx context.Context, item PriceList) error {
	ctx, err := normalizeContext(ctx)
	if err != nil {
		return err
	}
	if item.Model == "" || item.UpstreamModel == "" || item.InputPerMTokMicros < 0 || item.OutputPerMTokMicros < 0 {
		return ports.ErrInvalidInput
	}
	err = r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "model"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"input_per_mtok_micros",
			"output_per_mtok_micros",
			"upstream_model",
			"enabled",
		}),
	}).Create(&item).Error
	return mapDBError(err)
}

// Delete removes a price list row by model ID.
func (r *PriceListRepository) Delete(ctx context.Context, model string) error {
	ctx, err := normalizeContext(ctx)
	if err != nil {
		return err
	}
	if model == "" {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("model = ?", model).Delete(&PriceList{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- VirtualKeyRepository (tenant scope, 1 row per account) ---

// VirtualKeyRepository implements ports.VirtualKeyRepo[VirtualKey].
type VirtualKeyRepository struct {
	store *Store
}

// Get retrieves the virtual key row for accountID scoped to the context account.
func (r *VirtualKeyRepository) Get(ctx context.Context, id string) (VirtualKey, error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return VirtualKey{}, err
	}
	if id == "" || len(id) > maxULIDLen || id != acct {
		return VirtualKey{}, ports.ErrNotFound
	}
	var row VirtualKey
	if err := r.store.dbFor(ctx).Where("account_id = ?", acct).Take(&row).Error; err != nil {
		return VirtualKey{}, mapDBError(err)
	}
	return normalizeVirtualKey(row), nil
}

// List returns the context account's virtual key (0 or 1 rows).
func (r *VirtualKeyRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[VirtualKey], error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return ports.Page[VirtualKey]{}, err
	}
	q := r.store.dbFor(ctx).Model(&VirtualKey{}).Where("account_id = ?", acct)
	if opts.Cursor != "" {
		after, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[VirtualKey]{}, decErr
		}
		q = q.Where("account_id > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "bifrost_key_id":
			q = q.Where("bifrost_key_id = ?", v)
		default:
			return ports.Page[VirtualKey]{}, ports.ErrInvalidInput
		}
	}

	limit := opts.NormalizeLimit()
	var rows []VirtualKey
	if err := q.Order("account_id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[VirtualKey]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(trimChar26(rows[len(rows)-1].AccountID))
	}
	for i := range rows {
		rows[i] = normalizeVirtualKey(rows[i])
	}
	return ports.Page[VirtualKey]{Items: rows, NextCursor: nextCursor}, nil
}

// Put upserts the context account's encrypted Bifrost virtual key.
func (r *VirtualKeyRepository) Put(ctx context.Context, item VirtualKey) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if item.AccountID != "" && item.AccountID != acct {
		return ports.ErrConflict
	}
	if len(item.Ciphertext) == 0 || item.BifrostKeyID == "" {
		return ports.ErrInvalidInput
	}
	row := VirtualKey{
		AccountID:    acct,
		Ciphertext:   slices.Clone(item.Ciphertext),
		BifrostKeyID: item.BifrostKeyID,
		CreatedAt:    normalizeUTC(item.CreatedAt),
	}
	if row.CreatedAt.IsZero() {
		row.CreatedAt = r.store.nowUTC()
	}

	err = r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"ciphertext", "bifrost_key_id", "created_at"}),
	}).Create(&row).Error
	return mapDBError(err)
}

// Delete removes the context account's virtual key row.
func (r *VirtualKeyRepository) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if id == "" || len(id) > maxULIDLen || id != acct {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("account_id = ?", acct).Delete(&VirtualKey{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func normalizeVirtualKey(row VirtualKey) VirtualKey {
	row.AccountID = trimChar26(row.AccountID)
	row.Ciphertext = slices.Clone(row.Ciphertext)
	row.CreatedAt = normalizeUTC(row.CreatedAt)
	return row
}

// --- CreditBalanceRepository (tenant scope, 1 row per account) ---

// CreditBalanceRepository implements ports.CreditBalanceRepo[CreditBalance].
type CreditBalanceRepository struct {
	store *Store
}

// Get retrieves the credit balance row for id scoped to the context account.
func (r *CreditBalanceRepository) Get(ctx context.Context, id string) (CreditBalance, error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return CreditBalance{}, err
	}
	if id == "" || len(id) > maxULIDLen || id != acct {
		return CreditBalance{}, ports.ErrNotFound
	}
	var row CreditBalance
	if err := r.store.dbFor(ctx).Where("account_id = ?", acct).Take(&row).Error; err != nil {
		return CreditBalance{}, mapDBError(err)
	}
	return normalizeCreditBalance(row), nil
}

// List returns the context account's credit balance row (0 or 1 rows).
func (r *CreditBalanceRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[CreditBalance], error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return ports.Page[CreditBalance]{}, err
	}
	q := r.store.dbFor(ctx).Model(&CreditBalance{}).Where("account_id = ?", acct)
	if opts.Cursor != "" {
		after, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[CreditBalance]{}, decErr
		}
		q = q.Where("account_id > ?", after)
	}
	if len(opts.Filter) > 0 {
		return ports.Page[CreditBalance]{}, ports.ErrInvalidInput
	}

	limit := opts.NormalizeLimit()
	var rows []CreditBalance
	if err := q.Order("account_id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[CreditBalance]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(trimChar26(rows[len(rows)-1].AccountID))
	}
	for i := range rows {
		rows[i] = normalizeCreditBalance(rows[i])
	}
	return ports.Page[CreditBalance]{Items: rows, NextCursor: nextCursor}, nil
}

// Put upserts the context account's credit balance row.
func (r *CreditBalanceRepository) Put(ctx context.Context, item CreditBalance) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if item.AccountID != "" && item.AccountID != acct {
		return ports.ErrConflict
	}
	if item.ReservedMicros < 0 {
		return ports.ErrInvalidInput
	}
	row := CreditBalance{
		AccountID:      acct,
		BalanceMicros:  item.BalanceMicros,
		ReservedMicros: item.ReservedMicros,
		UpdatedAt:      normalizeUTC(item.UpdatedAt),
	}
	if row.UpdatedAt.IsZero() {
		row.UpdatedAt = r.store.nowUTC()
	}

	err = r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"balance_micros", "reserved_micros", "updated_at"}),
	}).Create(&row).Error
	return mapDBError(err)
}

// Delete removes the context account's credit balance row.
func (r *CreditBalanceRepository) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if id == "" || len(id) > maxULIDLen || id != acct {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("account_id = ?", acct).Delete(&CreditBalance{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func normalizeCreditBalance(row CreditBalance) CreditBalance {
	row.AccountID = trimChar26(row.AccountID)
	row.UpdatedAt = normalizeUTC(row.UpdatedAt)
	return row
}

// --- UsageLedgerRepository (tenant scope, multi-row) ---

// UsageLedgerRepository implements ports.UsageLedgerRepo[UsageLedgerEntry].
type UsageLedgerRepository struct {
	store *Store
}

// Get retrieves a usage ledger entry by ID scoped to the context account.
func (r *UsageLedgerRepository) Get(ctx context.Context, id string) (UsageLedgerEntry, error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return UsageLedgerEntry{}, err
	}
	if id == "" || len(id) > maxULIDLen {
		return UsageLedgerEntry{}, ports.ErrNotFound
	}
	var row UsageLedgerEntry
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Take(&row).Error; err != nil {
		return UsageLedgerEntry{}, mapDBError(err)
	}
	return normalizeUsageLedgerEntry(row), nil
}

// List returns cursor-paginated usage ledger rows for the context account ordered by id ASC.
func (r *UsageLedgerRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[UsageLedgerEntry], error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return ports.Page[UsageLedgerEntry]{}, err
	}
	q := r.store.dbFor(ctx).Model(&UsageLedgerEntry{}).Where("account_id = ?", acct)
	if opts.Cursor != "" {
		after, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[UsageLedgerEntry]{}, decErr
		}
		q = q.Where("id > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "kind":
			q = q.Where("kind = ?", v)
		case "model":
			q = q.Where("model = ?", v)
		case "run_id":
			q = q.Where("run_id = ?", v)
		case "upstream_id":
			q = q.Where("upstream_id = ?", v)
		default:
			return ports.Page[UsageLedgerEntry]{}, ports.ErrInvalidInput
		}
	}

	limit := opts.NormalizeLimit()
	var rows []UsageLedgerEntry
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[UsageLedgerEntry]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(trimChar26(rows[len(rows)-1].ID))
	}
	for i := range rows {
		rows[i] = normalizeUsageLedgerEntry(rows[i])
	}
	return ports.Page[UsageLedgerEntry]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates a usage ledger entry scoped to the context account.
// Attempting to overwrite an existing ID owned by another account returns ports.ErrConflict.
func (r *UsageLedgerRepository) Put(ctx context.Context, item UsageLedgerEntry) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if item.ID == "" || len(item.ID) > maxULIDLen || item.Kind == "" {
		return ports.ErrInvalidInput
	}
	if item.RunID != nil && len(*item.RunID) > maxULIDLen {
		return ports.ErrInvalidInput
	}
	if item.AccountID != "" && item.AccountID != acct {
		return ports.ErrConflict
	}

	row := item
	row.AccountID = acct
	row.At = normalizeUTC(row.At)
	if row.At.IsZero() {
		row.At = r.store.nowUTC()
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"at",
			"kind",
			"model",
			"input_tokens",
			"output_tokens",
			"seconds",
			"cost_micros",
			"run_id",
			"upstream_id",
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "usage_ledger.account_id = excluded.account_id"},
		}},
	}).Create(&row)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes a usage ledger entry by ID scoped to the context account.
func (r *UsageLedgerRepository) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if id == "" || len(id) > maxULIDLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&UsageLedgerEntry{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func normalizeUsageLedgerEntry(row UsageLedgerEntry) UsageLedgerEntry {
	row.ID = trimChar26(row.ID)
	row.AccountID = trimChar26(row.AccountID)
	row.RunID = trimChar26Ptr(row.RunID)
	row.At = normalizeUTC(row.At)
	return row
}

// --- InvoiceRepository (tenant scope, multi-row) ---

// InvoiceRepository implements ports.InvoiceRepo[Invoice].
type InvoiceRepository struct {
	store *Store
}

// Get retrieves an invoice by ID scoped to the context account.
func (r *InvoiceRepository) Get(ctx context.Context, id string) (Invoice, error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return Invoice{}, err
	}
	if id == "" || len(id) > maxULIDLen {
		return Invoice{}, ports.ErrNotFound
	}
	var row Invoice
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Take(&row).Error; err != nil {
		return Invoice{}, mapDBError(err)
	}
	return normalizeInvoice(row), nil
}

// List returns cursor-paginated invoices for the context account ordered by id ASC.
func (r *InvoiceRepository) List(ctx context.Context, opts ports.ListOpts) (ports.Page[Invoice], error) {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return ports.Page[Invoice]{}, err
	}
	q := r.store.dbFor(ctx).Model(&Invoice{}).Where("account_id = ?", acct)
	if opts.Cursor != "" {
		after, decErr := decodeCursor(opts.Cursor)
		if decErr != nil {
			return ports.Page[Invoice]{}, decErr
		}
		q = q.Where("id > ?", after)
	}
	for k, v := range opts.Filter {
		switch k {
		case "status":
			q = q.Where("status = ?", v)
		case "provider_ref":
			q = q.Where("provider_ref = ?", v)
		default:
			return ports.Page[Invoice]{}, ports.ErrInvalidInput
		}
	}

	limit := opts.NormalizeLimit()
	var rows []Invoice
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[Invoice]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(trimChar26(rows[len(rows)-1].ID))
	}
	for i := range rows {
		rows[i] = normalizeInvoice(rows[i])
	}
	return ports.Page[Invoice]{Items: rows, NextCursor: nextCursor}, nil
}

// Put inserts or updates an invoice scoped to the context account.
// Attempting to overwrite an existing ID owned by another account returns ports.ErrConflict.
func (r *InvoiceRepository) Put(ctx context.Context, item Invoice) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if item.ID == "" || len(item.ID) > maxULIDLen || item.Status == "" {
		return ports.ErrInvalidInput
	}
	if item.AccountID != "" && item.AccountID != acct {
		return ports.ErrConflict
	}

	row := item
	row.AccountID = acct
	row.PeriodStart = normalizeUTC(row.PeriodStart)
	row.PeriodEnd = normalizeUTC(row.PeriodEnd)
	if row.PeriodStart.IsZero() {
		row.PeriodStart = r.store.nowUTC()
	}
	if row.PeriodEnd.IsZero() {
		row.PeriodEnd = row.PeriodStart
	}
	if row.PeriodEnd.Before(row.PeriodStart) {
		return ports.ErrInvalidInput
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"period_start",
			"period_end",
			"total_micros",
			"provider_ref",
			"status",
		}),
		Where: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "invoices.account_id = excluded.account_id"},
		}},
	}).Create(&row)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrConflict
	}
	return nil
}

// Delete removes an invoice by ID scoped to the context account.
func (r *InvoiceRepository) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireTenantContext(ctx)
	if err != nil {
		return err
	}
	if id == "" || len(id) > maxULIDLen {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&Invoice{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func normalizeInvoice(row Invoice) Invoice {
	row.ID = trimChar26(row.ID)
	row.AccountID = trimChar26(row.AccountID)
	row.PeriodStart = normalizeUTC(row.PeriodStart)
	row.PeriodEnd = normalizeUTC(row.PeriodEnd)
	return row
}
