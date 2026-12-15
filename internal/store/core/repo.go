package core

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	moderncsqlite "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time checks verifying every 0001_core repository satisfies its
// corresponding pkg/ports interface.
var (
	_ ports.AccountRepo[Account]                 = (*AccountRepo)(nil)
	_ ports.UserRepo[User]                       = (*UserRepo)(nil)
	_ ports.MembershipRepo[Membership]           = (*MembershipRepo)(nil)
	_ ports.GrantRepo[Grant]                     = (*GrantRepo)(nil)
	_ ports.SessionRepo[Session]                 = (*SessionRepo)(nil)
	_ ports.APIKeyRepo[APIKey]                   = (*APIKeyRepo)(nil)
	_ ports.OIDCProviderRepo[OIDCProvider]       = (*OIDCProviderRepo)(nil)
	_ ports.SSOGroupMappingRepo[SSOGroupMapping] = (*SSOGroupMappingRepo)(nil)
	_ ports.PushTokenRepo[PushToken]             = (*PushTokenRepo)(nil)
)

type txContextKey struct {
	store *Store
}

// InTx executes fn inside a single database transaction (or a nested savepoint
// when ctx already carries an active transaction for this Store). Returning a
// non-nil error or panicking rolls back all writes performed inside fn.
func (s *Store) InTx(ctx context.Context, fn func(ctx context.Context) error) (retErr error) {
	if fn == nil {
		return ports.ErrInvalidInput
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if existing, ok := s.txFromCtx(ctx); ok {
		sp := fmt.Sprintf("sp_core_%d", s.spSeq.Add(1))
		if err := existing.WithContext(ctx).SavePoint(sp).Error; err != nil {
			return mapDBError(err)
		}
		defer func() {
			if p := recover(); p != nil {
				_ = existing.RollbackTo(sp).Error
				panic(p)
			}
			if retErr != nil {
				_ = existing.RollbackTo(sp).Error
			}
		}()
		if err := fn(ctx); err != nil {
			return err
		}
		if err := existing.WithContext(ctx).Exec("RELEASE SAVEPOINT " + sp).Error; err != nil {
			return mapDBError(err)
		}
		return nil
	}

	tx := s.db.WithContext(ctx).Begin()
	if tx.Error != nil {
		return mapDBError(tx.Error)
	}

	committed := false
	defer func() {
		if p := recover(); p != nil {
			if !committed {
				_ = tx.Rollback().Error
			}
			panic(p)
		}
		if retErr != nil && !committed {
			_ = tx.Rollback().Error
		}
	}()

	if s.dialect == DialectPostgres {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			if err := tx.Exec("SELECT set_config('app.account_id', ?, true)", acct).Error; err != nil {
				return mapDBError(err)
			}
		}
	}

	txCtx := context.WithValue(ctx, txContextKey{store: s}, tx)
	if err := fn(txCtx); err != nil {
		return err
	}
	if err := tx.Commit().Error; err != nil {
		return mapDBError(err)
	}
	committed = true
	return nil
}

// TxDB returns the active transaction *gorm.DB bound to ctx when executing
// inside Store.InTx, or the base *gorm.DB scoped to ctx otherwise.
func (s *Store) TxDB(ctx context.Context) *gorm.DB {
	return s.dbFromCtx(ctx)
}

func (s *Store) txFromCtx(ctx context.Context) (*gorm.DB, bool) {
	if ctx == nil {
		return nil, false
	}
	tx, ok := ctx.Value(txContextKey{store: s}).(*gorm.DB)
	return tx, ok && tx != nil
}

func (s *Store) dbFromCtx(ctx context.Context) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx, ok := s.txFromCtx(ctx); ok {
		return tx.WithContext(ctx)
	}
	return s.db.WithContext(ctx)
}

func (s *Store) logEvent(ctx context.Context, level slog.Level, outcome string, attrs ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	acct, _ := ports.AccountFromContext(ctx)
	base := make([]slog.Attr, 0, 5+len(attrs))
	base = append(base,
		slog.String("account_id", acct),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("dialect", string(s.dialect)),
	)
	base = append(base, attrs...)
	s.logger.LogAttrs(ctx, level, "db.db_core", base...)
}

// Repository accessors on Store.
func (s *Store) Accounts() *AccountRepo                 { return NewAccountRepo(s) }
func (s *Store) Users() *UserRepo                       { return NewUserRepo(s) }
func (s *Store) Memberships() *MembershipRepo           { return NewMembershipRepo(s) }
func (s *Store) Grants() *GrantRepo                     { return NewGrantRepo(s) }
func (s *Store) Sessions() *SessionRepo                 { return NewSessionRepo(s) }
func (s *Store) APIKeys() *APIKeyRepo                   { return NewAPIKeyRepo(s) }
func (s *Store) OIDCProviders() *OIDCProviderRepo       { return NewOIDCProviderRepo(s) }
func (s *Store) SSOGroupMappings() *SSOGroupMappingRepo { return NewSSOGroupMappingRepo(s) }
func (s *Store) SSOStates() *SSOStateRepo               { return NewSSOStateRepo(s) }
func (s *Store) CasbinRules() *CasbinRuleRepo           { return NewCasbinRuleRepo(s) }
func (s *Store) PushTokens() *PushTokenRepo             { return NewPushTokenRepo(s) }

// --- Shared generic repository plumbing ---

type filterColumn struct {
	column string
	isBool bool
}

type baseRepoConfig[T any] struct {
	store          *Store
	table          string
	tenantScoped   bool
	mutableCols    []string
	allowedFilters map[string]filterColumn
	idOf           func(*T) string
	accountOf      func(*T) string
	setAccount     func(*T, string)
	prepareWrite   func(*T, time.Time) error
}

type baseRepo[T any] struct {
	cfg baseRepoConfig[T]
}

func (r *baseRepo[T]) resolveAccount(ctx context.Context) (string, context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return "", ctx, err
	}
	if !r.cfg.tenantScoped {
		return "", ctx, nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", ctx, err
	}
	return acct, ctx, nil
}

func (r *baseRepo[T]) Get(ctx context.Context, id string) (T, error) {
	var zero T
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return zero, err
	}
	id = trimBPChar(strings.TrimSpace(id))
	if id == "" {
		return zero, ports.ErrNotFound
	}

	var item T
	q := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).Where("id = ?", id)
	if r.cfg.tenantScoped {
		q = q.Where("account_id = ?", acct)
	}
	if err := q.First(&item).Error; err != nil {
		return zero, mapDBError(err)
	}
	return item, nil
}

func (r *baseRepo[T]) List(ctx context.Context, opts ports.ListOpts) (ports.Page[T], error) {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return ports.Page[T]{}, err
	}

	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[T]{}, err
	}

	q := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table)
	if r.cfg.tenantScoped {
		q = q.Where("account_id = ?", acct)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}

	if len(opts.Filter) > 0 {
		keys := make([]string, 0, len(opts.Filter))
		for k := range opts.Filter {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			spec, ok := r.cfg.allowedFilters[k]
			if !ok {
				return ports.Page[T]{}, fmt.Errorf("%w: unsupported filter key %q", ports.ErrInvalidInput, k)
			}
			val := opts.Filter[k]
			if spec.isBool {
				b, parseErr := strconv.ParseBool(val)
				if parseErr != nil {
					return ports.Page[T]{}, fmt.Errorf("%w: invalid boolean filter %q", ports.ErrInvalidInput, k)
				}
				q = q.Where(spec.column+" = ?", b)
			} else {
				q = q.Where(spec.column+" = ?", val)
			}
		}
	}

	limit := opts.NormalizeLimit()
	var rows []T
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[T]{}, mapDBError(err)
	}

	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	if rows == nil {
		rows = []T{}
	}

	var nextCursor string
	if hasMore && len(rows) > 0 {
		nextCursor = encodeCursor(r.cfg.idOf(&rows[len(rows)-1]))
	}
	return ports.Page[T]{
		Items:      rows,
		NextCursor: nextCursor,
	}, nil
}

func (r *baseRepo[T]) Put(ctx context.Context, item T) error {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return err
	}

	if r.cfg.tenantScoped {
		existingAcct := trimBPChar(strings.TrimSpace(r.cfg.accountOf(&item)))
		if existingAcct != "" && existingAcct != acct {
			return ports.ErrConflict
		}
		r.cfg.setAccount(&item, acct)
	}

	now := normTime(r.cfg.store.clock.Now())
	if r.cfg.prepareWrite != nil {
		if err := r.cfg.prepareWrite(&item, now); err != nil {
			return err
		}
	}

	if strings.TrimSpace(r.cfg.idOf(&item)) == "" {
		return ports.ErrInvalidInput
	}

	onConflict := clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns(r.cfg.mutableCols),
	}
	if r.cfg.tenantScoped {
		// Prevent a different tenant from overwriting an existing row that shares
		// the same ULID primary key; RowsAffected == 0 signals a cross-tenant clash.
		onConflict.Where = clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: r.cfg.table + ".account_id = excluded.account_id"},
			},
		}
	}

	res := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).Clauses(onConflict).Create(&item)
	if res.Error != nil {
		mapped := mapDBError(res.Error)
		r.cfg.store.logEvent(ctx, slog.LevelWarn, "put_error",
			slog.String("table", r.cfg.table),
			slog.String("op", "put"),
		)
		return mapped
	}
	if r.cfg.tenantScoped && res.RowsAffected == 0 {
		r.cfg.store.logEvent(ctx, slog.LevelWarn, "cross_tenant_conflict",
			slog.String("table", r.cfg.table),
			slog.String("op", "put"),
		)
		return ports.ErrConflict
	}
	return nil
}

func (r *baseRepo[T]) Delete(ctx context.Context, id string) error {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return err
	}
	id = trimBPChar(strings.TrimSpace(id))
	if id == "" {
		return ports.ErrNotFound
	}

	q := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).Where("id = ?", id)
	if r.cfg.tenantScoped {
		q = q.Where("account_id = ?", acct)
	}
	var zero T
	res := q.Delete(&zero)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

func encodeCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(cursor string) (string, error) {
	if cursor == "" {
		return "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	return string(raw), nil
}

func mapDBError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrMissingAccount) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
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
		case "23505": // unique_violation
			return ports.ErrConflict
		case "23503", "23502", "23514", "22P02", "22001": // FK, NOT NULL, CHECK, invalid text, string too long
			return ports.ErrInvalidInput
		}
	}

	var se *moderncsqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqliteErrConstraintPrimaryKey, sqliteErrConstraintUnique:
			return ports.ErrConflict
		case sqliteErrConstraintForeignKey, sqliteErrConstraintNotNull, sqliteErrConstraintCheck:
			return ports.ErrInvalidInput
		}
	}

	return err
}

// --- 1. AccountRepo (global) ---

// AccountRepo implements ports.AccountRepo[Account].
type AccountRepo struct {
	baseRepo[Account]
}

// NewAccountRepo constructs an AccountRepo backed by s.
func NewAccountRepo(s *Store) *AccountRepo {
	return &AccountRepo{
		baseRepo: baseRepo[Account]{
			cfg: baseRepoConfig[Account]{
				store:        s,
				table:        (Account{}).TableName(),
				tenantScoped: false,
				mutableCols:  []string{"name", "slug", "plan_id", "created_at"},
				allowedFilters: map[string]filterColumn{
					"id":      {column: "id"},
					"name":    {column: "name"},
					"slug":    {column: "slug"},
					"plan_id": {column: "plan_id"},
				},
				idOf: func(a *Account) string { return a.ID },
				prepareWrite: func(a *Account, now time.Time) error {
					a.ID = trimBPChar(strings.TrimSpace(a.ID))
					if a.CreatedAt.IsZero() {
						a.CreatedAt = now
					}
					a.normalize()
					if a.Name == "" || a.Slug == "" || a.PlanID == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// GetBySlug returns the account matching slug, or ports.ErrNotFound.
func (r *AccountRepo) GetBySlug(ctx context.Context, slug string) (Account, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Account{}, err
	}
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return Account{}, ports.ErrNotFound
	}
	var out Account
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).Where("slug = ?", slug).First(&out).Error; err != nil {
		return Account{}, mapDBError(err)
	}
	return out, nil
}

// HasBlockedPersonalAccount reports whether userID holds a membership in any
// personal workspace currently assigned to the system-protected `blocked` plan.
func (r *AccountRepo) HasBlockedPersonalAccount(ctx context.Context, userID string) (bool, error) {
	if r == nil || r.cfg.store == nil {
		return false, nil
	}
	return r.cfg.store.HasBlockedPersonalAccount(ctx, userID)
}

// --- 2. UserRepo (global) ---

// UserRepo implements ports.UserRepo[User].
type UserRepo struct {
	baseRepo[User]
}

// NewUserRepo constructs a UserRepo backed by s.
func NewUserRepo(s *Store) *UserRepo {
	return &UserRepo{
		baseRepo: baseRepo[User]{
			cfg: baseRepoConfig[User]{
				store:        s,
				table:        (User{}).TableName(),
				tenantScoped: false,
				mutableCols:  []string{"email", "display_name", "auth_type", "idp", "idp_subject", "status", "created_at"},
				allowedFilters: map[string]filterColumn{
					"id":          {column: "id"},
					"email":       {column: "email"},
					"auth_type":   {column: "auth_type"},
					"idp":         {column: "idp"},
					"idp_subject": {column: "idp_subject"},
					"status":      {column: "status"},
				},
				idOf: func(u *User) string { return u.ID },
				prepareWrite: func(u *User, now time.Time) error {
					u.ID = trimBPChar(strings.TrimSpace(u.ID))
					if u.CreatedAt.IsZero() {
						u.CreatedAt = now
					}
					u.normalize()
					if u.Email == "" || u.AuthType == "" || u.Status == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// GetByEmail returns the user matching email, or ports.ErrNotFound.
func (r *UserRepo) GetByEmail(ctx context.Context, email string) (User, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	email = strings.TrimSpace(email)
	if email == "" {
		return User{}, ports.ErrNotFound
	}
	var out User
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).Where("email = ?", email).First(&out).Error; err != nil {
		return User{}, mapDBError(err)
	}
	return out, nil
}

// GetByIDPSubject returns the user bound to (idp, subject), or ports.ErrNotFound.
func (r *UserRepo) GetByIDPSubject(ctx context.Context, idp, subject string) (User, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return User{}, err
	}
	idp = strings.TrimSpace(idp)
	subject = strings.TrimSpace(subject)
	if idp == "" || subject == "" {
		return User{}, ports.ErrNotFound
	}
	var out User
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("idp = ? AND idp_subject = ?", idp, subject).
		First(&out).Error; err != nil {
		return User{}, mapDBError(err)
	}
	return out, nil
}

// BindIDPSubjectCAS atomically binds (idp, subject) onto userID only when the
// user currently has no idp_subject bound (or is already bound to the exact
// same (idp, subject)). Returns ports.ErrConflict when already bound to a
// different subject, or ports.ErrNotFound when userID does not exist.
func (r *UserRepo) BindIDPSubjectCAS(ctx context.Context, userID, idp, subject string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	userID = trimBPChar(strings.TrimSpace(userID))
	idp = strings.TrimSpace(idp)
	subject = strings.TrimSpace(subject)
	if userID == "" || idp == "" || subject == "" {
		return ports.ErrInvalidInput
	}

	db := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table)
	res := db.Where("id = ? AND (idp_subject IS NULL OR (idp = ? AND idp_subject = ?))", userID, idp, subject).
		Updates(map[string]any{"idp": idp, "idp_subject": subject})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected > 0 {
		return nil
	}

	var count int64
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).Where("id = ?", userID).Count(&count).Error; err != nil {
		return mapDBError(err)
	}
	if count == 0 {
		return ports.ErrNotFound
	}
	return ports.ErrConflict
}

// --- 3. MembershipRepo (tenant) ---

// MembershipRepo implements ports.MembershipRepo[Membership].
type MembershipRepo struct {
	baseRepo[Membership]
}

// NewMembershipRepo constructs a MembershipRepo backed by s.
func NewMembershipRepo(s *Store) *MembershipRepo {
	return &MembershipRepo{
		baseRepo: baseRepo[Membership]{
			cfg: baseRepoConfig[Membership]{
				store:        s,
				table:        (Membership{}).TableName(),
				tenantScoped: true,
				mutableCols:  []string{"user_id", "created_at"},
				allowedFilters: map[string]filterColumn{
					"id":         {column: "id"},
					"account_id": {column: "account_id"},
					"user_id":    {column: "user_id"},
				},
				idOf:       func(m *Membership) string { return m.ID },
				accountOf:  func(m *Membership) string { return m.AccountID },
				setAccount: func(m *Membership, acct string) { m.AccountID = acct },
				prepareWrite: func(m *Membership, now time.Time) error {
					m.ID = trimBPChar(strings.TrimSpace(m.ID))
					m.UserID = trimBPChar(strings.TrimSpace(m.UserID))
					if m.CreatedAt.IsZero() {
						m.CreatedAt = now
					}
					m.normalize()
					if m.UserID == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// ListByUser returns all memberships held by userID across accounts (used by
// login account selection before an account context is bound).
func (r *MembershipRepo) ListByUser(ctx context.Context, userID string) ([]Membership, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	userID = trimBPChar(strings.TrimSpace(userID))
	if userID == "" {
		return []Membership{}, nil
	}
	var rows []Membership
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("user_id = ?", userID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	if rows == nil {
		rows = []Membership{}
	}
	return rows, nil
}

// --- 4. GrantRepo (tenant) ---

// GrantRepo implements ports.GrantRepo[Grant].
type GrantRepo struct {
	baseRepo[Grant]
}

// NewGrantRepo constructs a GrantRepo backed by s.
func NewGrantRepo(s *Store) *GrantRepo {
	return &GrantRepo{
		baseRepo: baseRepo[Grant]{
			cfg: baseRepoConfig[Grant]{
				store:        s,
				table:        (Grant{}).TableName(),
				tenantScoped: true,
				mutableCols:  []string{"user_id", "role", "scope_type", "scope_id", "granted_by", "created_at"},
				allowedFilters: map[string]filterColumn{
					"id":         {column: "id"},
					"account_id": {column: "account_id"},
					"user_id":    {column: "user_id"},
					"role":       {column: "role"},
					"scope_type": {column: "scope_type"},
					"scope_id":   {column: "scope_id"},
					"granted_by": {column: "granted_by"},
				},
				idOf:       func(g *Grant) string { return g.ID },
				accountOf:  func(g *Grant) string { return g.AccountID },
				setAccount: func(g *Grant, acct string) { g.AccountID = acct },
				prepareWrite: func(g *Grant, now time.Time) error {
					g.ID = trimBPChar(strings.TrimSpace(g.ID))
					g.UserID = trimBPChar(strings.TrimSpace(g.UserID))
					if g.CreatedAt.IsZero() {
						g.CreatedAt = now
					}
					g.normalize()
					if g.UserID == "" || g.Role == "" || g.ScopeType == "" || g.ScopeID == "" || g.GrantedBy == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// ListByUser returns all grants for userID within the caller's account context.
func (r *GrantRepo) ListByUser(ctx context.Context, userID string) ([]Grant, error) {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	userID = trimBPChar(strings.TrimSpace(userID))
	if userID == "" {
		return []Grant{}, nil
	}
	var rows []Grant
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("account_id = ? AND user_id = ?", acct, userID).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	if rows == nil {
		rows = []Grant{}
	}
	return rows, nil
}

// --- 5. SessionRepo (global) ---

// SessionRepo implements ports.SessionRepo[Session].
type SessionRepo struct {
	baseRepo[Session]
}

// NewSessionRepo constructs a SessionRepo backed by s.
func NewSessionRepo(s *Store) *SessionRepo {
	return &SessionRepo{
		baseRepo: baseRepo[Session]{
			cfg: baseRepoConfig[Session]{
				store:        s,
				table:        (Session{}).TableName(),
				tenantScoped: false,
				mutableCols:  []string{"user_id", "account_id", "refresh_hash", "expires_at", "revoked_at"},
				allowedFilters: map[string]filterColumn{
					"id":         {column: "id"},
					"user_id":    {column: "user_id"},
					"account_id": {column: "account_id"},
				},
				idOf: func(sess *Session) string { return sess.ID },
				prepareWrite: func(sess *Session, _ time.Time) error {
					sess.ID = trimBPChar(strings.TrimSpace(sess.ID))
					sess.UserID = trimBPChar(strings.TrimSpace(sess.UserID))
					sess.AccountID = trimBPChar(strings.TrimSpace(sess.AccountID))
					sess.normalize()
					if sess.UserID == "" || sess.AccountID == "" || sess.RefreshHash == "" || sess.ExpiresAt.IsZero() {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// GetByRefreshHash returns the session matching refreshHash, or ports.ErrNotFound.
func (r *SessionRepo) GetByRefreshHash(ctx context.Context, refreshHash string) (Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if refreshHash == "" {
		return Session{}, ports.ErrNotFound
	}
	var out Session
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("refresh_hash = ?", refreshHash).
		First(&out).Error; err != nil {
		return Session{}, mapDBError(err)
	}
	return out, nil
}

// Revoke stamps revoked_at on session id. Returns ports.ErrNotFound if id does
// not exist.
func (r *SessionRepo) Revoke(ctx context.Context, id string, at time.Time) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	id = trimBPChar(strings.TrimSpace(id))
	if id == "" {
		return ports.ErrNotFound
	}
	if at.IsZero() {
		at = r.cfg.store.clock.Now()
	}
	ts := normTime(at)
	res := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("id = ?", id).
		Update("revoked_at", ts)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 6. APIKeyRepo (tenant) ---

// APIKeyRepo implements ports.APIKeyRepo[APIKey].
type APIKeyRepo struct {
	baseRepo[APIKey]
}

// NewAPIKeyRepo constructs an APIKeyRepo backed by s.
func NewAPIKeyRepo(s *Store) *APIKeyRepo {
	return &APIKeyRepo{
		baseRepo: baseRepo[APIKey]{
			cfg: baseRepoConfig[APIKey]{
				store:        s,
				table:        (APIKey{}).TableName(),
				tenantScoped: true,
				mutableCols:  []string{"name", "key_hash", "scopes", "last_used_at", "revoked_at", "created_at"},
				allowedFilters: map[string]filterColumn{
					"id":         {column: "id"},
					"account_id": {column: "account_id"},
					"name":       {column: "name"},
				},
				idOf:       func(k *APIKey) string { return k.ID },
				accountOf:  func(k *APIKey) string { return k.AccountID },
				setAccount: func(k *APIKey, acct string) { k.AccountID = acct },
				prepareWrite: func(k *APIKey, now time.Time) error {
					k.ID = trimBPChar(strings.TrimSpace(k.ID))
					if k.CreatedAt.IsZero() {
						k.CreatedAt = now
					}
					k.normalize()
					if k.Name == "" || k.KeyHash == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// GetByKeyHash looks up an API key by its SHA-256 hash during bearer
// authentication (before an account context is established).
func (r *APIKeyRepo) GetByKeyHash(ctx context.Context, keyHash string) (APIKey, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return APIKey{}, err
	}
	if keyHash == "" {
		return APIKey{}, ports.ErrNotFound
	}
	var out APIKey
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("key_hash = ?", keyHash).
		First(&out).Error; err != nil {
		return APIKey{}, mapDBError(err)
	}
	return out, nil
}

// TouchLastUsed updates last_used_at for an API key inside the caller's account.
func (r *APIKeyRepo) TouchLastUsed(ctx context.Context, id string, at time.Time) error {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return err
	}
	id = trimBPChar(strings.TrimSpace(id))
	if id == "" {
		return ports.ErrNotFound
	}
	if at.IsZero() {
		at = r.cfg.store.clock.Now()
	}
	ts := normTime(at)
	res := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("id = ? AND account_id = ?", id, acct).
		Update("last_used_at", ts)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 7. OIDCProviderRepo (tenant) ---

// OIDCProviderRepo implements ports.OIDCProviderRepo[OIDCProvider].
type OIDCProviderRepo struct {
	baseRepo[OIDCProvider]
}

// NewOIDCProviderRepo constructs an OIDCProviderRepo backed by s.
func NewOIDCProviderRepo(s *Store) *OIDCProviderRepo {
	return &OIDCProviderRepo{
		baseRepo: baseRepo[OIDCProvider]{
			cfg: baseRepoConfig[OIDCProvider]{
				store:        s,
				table:        (OIDCProvider{}).TableName(),
				tenantScoped: true,
				mutableCols:  []string{"idp", "issuer", "client_id", "secret_ref", "redirect_uris", "enabled"},
				allowedFilters: map[string]filterColumn{
					"id":         {column: "id"},
					"account_id": {column: "account_id"},
					"idp":        {column: "idp"},
					"issuer":     {column: "issuer"},
					"client_id":  {column: "client_id"},
					"enabled":    {column: "enabled", isBool: true},
				},
				idOf:       func(p *OIDCProvider) string { return p.ID },
				accountOf:  func(p *OIDCProvider) string { return p.AccountID },
				setAccount: func(p *OIDCProvider, acct string) { p.AccountID = acct },
				prepareWrite: func(p *OIDCProvider, _ time.Time) error {
					p.ID = trimBPChar(strings.TrimSpace(p.ID))
					p.normalize()
					if p.IDP == "" || p.Issuer == "" || p.ClientID == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// GetByIDP returns the configured OIDC provider matching idp within the
// caller's account context.
func (r *OIDCProviderRepo) GetByIDP(ctx context.Context, idp string) (OIDCProvider, error) {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return OIDCProvider{}, err
	}
	idp = strings.TrimSpace(idp)
	if idp == "" {
		return OIDCProvider{}, ports.ErrNotFound
	}
	var out OIDCProvider
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("account_id = ? AND idp = ?", acct, idp).
		Order("id ASC").
		First(&out).Error; err != nil {
		return OIDCProvider{}, mapDBError(err)
	}
	return out, nil
}

// --- 8. SSOGroupMappingRepo (tenant) ---

// SSOGroupMappingRepo implements ports.SSOGroupMappingRepo[SSOGroupMapping].
type SSOGroupMappingRepo struct {
	baseRepo[SSOGroupMapping]
}

// NewSSOGroupMappingRepo constructs an SSOGroupMappingRepo backed by s.
func NewSSOGroupMappingRepo(s *Store) *SSOGroupMappingRepo {
	return &SSOGroupMappingRepo{
		baseRepo: baseRepo[SSOGroupMapping]{
			cfg: baseRepoConfig[SSOGroupMapping]{
				store:        s,
				table:        (SSOGroupMapping{}).TableName(),
				tenantScoped: true,
				mutableCols:  []string{"idp", "idp_group", "role", "scope_type", "scope_id"},
				allowedFilters: map[string]filterColumn{
					"id":         {column: "id"},
					"account_id": {column: "account_id"},
					"idp":        {column: "idp"},
					"idp_group":  {column: "idp_group"},
					"role":       {column: "role"},
					"scope_type": {column: "scope_type"},
					"scope_id":   {column: "scope_id"},
				},
				idOf:       func(m *SSOGroupMapping) string { return m.ID },
				accountOf:  func(m *SSOGroupMapping) string { return m.AccountID },
				setAccount: func(m *SSOGroupMapping, acct string) { m.AccountID = acct },
				prepareWrite: func(m *SSOGroupMapping, _ time.Time) error {
					m.ID = trimBPChar(strings.TrimSpace(m.ID))
					m.normalize()
					if m.IDP == "" || m.IDPGroup == "" || m.Role == "" || m.ScopeType == "" || m.ScopeID == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// ListByIDP returns all group mappings for idp within the caller's account.
func (r *SSOGroupMappingRepo) ListByIDP(ctx context.Context, idp string) ([]SSOGroupMapping, error) {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return nil, err
	}
	idp = strings.TrimSpace(idp)
	if idp == "" {
		return []SSOGroupMapping{}, nil
	}
	var rows []SSOGroupMapping
	if err := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("account_id = ? AND idp = ?", acct, idp).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	if rows == nil {
		rows = []SSOGroupMapping{}
	}
	return rows, nil
}

// --- 9. PushTokenRepo (tenant) ---

// PushTokenRepo implements ports.PushTokenRepo[PushToken].
type PushTokenRepo struct {
	baseRepo[PushToken]
}

// NewPushTokenRepo constructs a PushTokenRepo backed by s.
func NewPushTokenRepo(s *Store) *PushTokenRepo {
	return &PushTokenRepo{
		baseRepo: baseRepo[PushToken]{
			cfg: baseRepoConfig[PushToken]{
				store:        s,
				table:        (PushToken{}).TableName(),
				tenantScoped: true,
				mutableCols:  []string{"user_id", "platform", "token", "created_at"},
				allowedFilters: map[string]filterColumn{
					"id":         {column: "id"},
					"account_id": {column: "account_id"},
					"user_id":    {column: "user_id"},
					"platform":   {column: "platform"},
				},
				idOf:       func(p *PushToken) string { return p.ID },
				accountOf:  func(p *PushToken) string { return p.AccountID },
				setAccount: func(p *PushToken, acct string) { p.AccountID = acct },
				prepareWrite: func(p *PushToken, now time.Time) error {
					p.ID = trimBPChar(strings.TrimSpace(p.ID))
					p.UserID = trimBPChar(strings.TrimSpace(p.UserID))
					if p.CreatedAt.IsZero() {
						p.CreatedAt = now
					}
					p.normalize()
					if p.UserID == "" || p.Platform == "" || p.Token == "" {
						return ports.ErrInvalidInput
					}
					return nil
				},
			},
		},
	}
}

// DeleteByToken removes a push token matching token within the caller's account.
func (r *PushTokenRepo) DeleteByToken(ctx context.Context, token string) error {
	acct, ctx, err := r.resolveAccount(ctx)
	if err != nil {
		return err
	}
	if token == "" {
		return ports.ErrNotFound
	}
	var zero PushToken
	res := r.cfg.store.dbFromCtx(ctx).Table(r.cfg.table).
		Where("account_id = ? AND token = ?", acct, token).
		Delete(&zero)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// --- 10. SSOStateRepo (global, PK = state) ---

// SSOStateRepo manages single-use OIDC/PKCE state rows in `sso_states`.
type SSOStateRepo struct {
	store *Store
}

// NewSSOStateRepo constructs an SSOStateRepo backed by s.
func NewSSOStateRepo(s *Store) *SSOStateRepo {
	return &SSOStateRepo{store: s}
}

// Get retrieves an SSOState by state key, or returns ports.ErrNotFound.
func (r *SSOStateRepo) Get(ctx context.Context, state string) (SSOState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return SSOState{}, err
	}
	if state == "" {
		return SSOState{}, ports.ErrNotFound
	}
	var out SSOState
	if err := r.store.dbFromCtx(ctx).Table((SSOState{}).TableName()).
		Where("state = ?", state).
		First(&out).Error; err != nil {
		return SSOState{}, mapDBError(err)
	}
	return out, nil
}

// Put upserts an SSOState row keyed by state.
func (r *SSOStateRepo) Put(ctx context.Context, item SSOState) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	item.normalize()
	if item.State == "" || len(item.Pending) == 0 || item.ExpiresAt.IsZero() {
		return ports.ErrInvalidInput
	}
	onConflict := clause.OnConflict{
		Columns:   []clause.Column{{Name: "state"}},
		DoUpdates: clause.AssignmentColumns([]string{"pending", "expires_at"}),
	}
	if err := r.store.dbFromCtx(ctx).Table((SSOState{}).TableName()).Clauses(onConflict).Create(&item).Error; err != nil {
		return mapDBError(err)
	}
	return nil
}

// Delete removes state, returning ports.ErrNotFound if it did not exist.
func (r *SSOStateRepo) Delete(ctx context.Context, state string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if state == "" {
		return ports.ErrNotFound
	}
	var zero SSOState
	res := r.store.dbFromCtx(ctx).Table((SSOState{}).TableName()).Where("state = ?", state).Delete(&zero)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// Consume atomically deletes and returns an unexpired SSOState row (enforcing
// single-use replay protection). Expired or unknown states return ports.ErrNotFound.
func (r *SSOStateRepo) Consume(ctx context.Context, state string, now time.Time) (SSOState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return SSOState{}, err
	}
	if state == "" {
		return SSOState{}, ports.ErrNotFound
	}
	if now.IsZero() {
		now = r.store.clock.Now()
	}
	cutoff := normTime(now)

	var out SSOState
	var consumed bool
	err := r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFromCtx(txCtx)
		var rows []SSOState
		if err := tx.Raw(
			"DELETE FROM sso_states WHERE state = ? AND expires_at > ? RETURNING state, pending, expires_at",
			state, cutoff,
		).Scan(&rows).Error; err != nil {
			return mapDBError(err)
		}
		if len(rows) == 0 {
			return ports.ErrNotFound
		}
		out = rows[0]
		out.normalize()
		consumed = true
		return nil
	})
	if err != nil {
		return SSOState{}, err
	}
	if !consumed {
		return SSOState{}, ports.ErrNotFound
	}
	return out, nil
}

// PruneExpired deletes all sso_states rows with expires_at <= now and returns
// the count removed.
func (r *SSOStateRepo) PruneExpired(ctx context.Context, now time.Time) (int64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if now.IsZero() {
		now = r.store.clock.Now()
	}
	var zero SSOState
	res := r.store.dbFromCtx(ctx).Table((SSOState{}).TableName()).
		Where("expires_at <= ?", normTime(now)).
		Delete(&zero)
	if res.Error != nil {
		return 0, mapDBError(res.Error)
	}
	return res.RowsAffected, nil
}

// --- 11. CasbinRuleRepo (global, PK = bigserial id) ---

// CasbinRuleRepo provides typed persistence for `casbin_rule` rows.
type CasbinRuleRepo struct {
	store *Store
}

// NewCasbinRuleRepo constructs a CasbinRuleRepo backed by s.
func NewCasbinRuleRepo(s *Store) *CasbinRuleRepo {
	return &CasbinRuleRepo{store: s}
}

// List returns all rows in casbin_rule ordered deterministically by id ASC.
func (r *CasbinRuleRepo) List(ctx context.Context) ([]CasbinRule, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var rows []CasbinRule
	if err := r.store.dbFromCtx(ctx).Table((CasbinRule{}).TableName()).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	if rows == nil {
		rows = []CasbinRule{}
	}
	return rows, nil
}

// Add inserts a single CasbinRule row and returns the persisted row with its
// assigned auto-increment ID.
func (r *CasbinRuleRepo) Add(ctx context.Context, rule CasbinRule) (CasbinRule, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return CasbinRule{}, err
	}
	rule.normalize()
	if strings.TrimSpace(rule.PType) == "" {
		return CasbinRule{}, ports.ErrInvalidInput
	}
	if err := r.store.dbFromCtx(ctx).Table((CasbinRule{}).TableName()).Create(&rule).Error; err != nil {
		return CasbinRule{}, mapDBError(err)
	}
	return rule, nil
}

// Delete removes the casbin_rule row with id, or returns ports.ErrNotFound.
func (r *CasbinRuleRepo) Delete(ctx context.Context, id int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if id <= 0 {
		return ports.ErrNotFound
	}
	var zero CasbinRule
	res := r.store.dbFromCtx(ctx).Table((CasbinRule{}).TableName()).Where("id = ?", id).Delete(&zero)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// ReplaceAll atomically replaces all rows in casbin_rule within a transaction.
func (r *CasbinRuleRepo) ReplaceAll(ctx context.Context, rules []CasbinRule) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.store.InTx(ctx, func(txCtx context.Context) error {
		tx := r.store.dbFromCtx(txCtx)
		if err := tx.Exec("DELETE FROM casbin_rule").Error; err != nil {
			return mapDBError(err)
		}
		for i := range rules {
			row := rules[i]
			row.ID = 0
			row.normalize()
			if strings.TrimSpace(row.PType) == "" {
				return ports.ErrInvalidInput
			}
			if err := tx.Table((CasbinRule{}).TableName()).Create(&row).Error; err != nil {
				return mapDBError(err)
			}
		}
		return nil
	})
}

// --- Composition root wiring (cmd/hugo-cloud/wire.go) ---

// WireApp registers the core PostgreSQL Store (Tx + all 11 repositories) on
// hugo-cloud's App container whenever the role uses Postgres and DatabaseURL
// is configured.
func WireApp(a *app.App) {
	if a == nil || !a.Config.Role.UsesPostgres() {
		return
	}
	dsn := strings.TrimSpace(a.Config.DatabaseURL)
	if dsn == "" {
		return
	}

	store, err := OpenLazy(context.Background(), Config{
		Dialect: DialectPostgres,
		DSN:     dsn,
		Logger:  a.Logger,
		Clock:   a.Clock,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelWarn, "db.db_core",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_skipped"),
				slog.String("dialect", string(DialectPostgres)),
				slog.String("dsn", migrate.RedactDSN(dsn)),
			)
		}
		return
	}

	if a.Tx == nil {
		a.Tx = store
	}
	if a.Repos != nil {
		a.Repos.Register("core.store", store)
		a.Repos.Register("core.accounts", store.Accounts())
		a.Repos.Register("core.users", store.Users())
		a.Repos.Register("core.memberships", store.Memberships())
		a.Repos.Register("core.grants", store.Grants())
		a.Repos.Register("core.sessions", store.Sessions())
		a.Repos.Register("core.api_keys", store.APIKeys())
		a.Repos.Register("core.oidc_providers", store.OIDCProviders())
		a.Repos.Register("core.sso_group_mappings", store.SSOGroupMappings())
		a.Repos.Register("core.sso_states", store.SSOStates())
		a.Repos.Register("core.casbin_rules", store.CasbinRules())
		a.Repos.Register("core.push_tokens", store.PushTokens())
	}
	a.AddCloser(func(context.Context) error { return store.Close() })
}
