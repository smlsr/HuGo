package tokenpolicy

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Store wraps GORM repositories for platform_token_policies, token_policies,
// reauth_requests, and additive session/device metadata.
type Store struct {
	db       *gorm.DB
	isPG     bool
	clock    func() time.Time
	Platform *PlatformPolicyRepo
	Tenant   *TenantPolicyRepo
	Reauth   *ReauthRequestRepo
}

// OpenGORM constructs a Store over an existing GORM handle (PostgreSQL 17 or
// SQLite). For SQLite handles, MigrateSQLite is applied idempotently.
func OpenGORM(ctx context.Context, db *gorm.DB, clock func() time.Time) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("store/tokenpolicy: nil gorm.DB")
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	dialectName := strings.ToLower(db.Dialector.Name())
	isPG := strings.Contains(dialectName, "postgres")
	if !isPG {
		if err := MigrateSQLite(ctx, db); err != nil {
			return nil, err
		}
	}
	s := &Store{
		db:    db,
		isPG:  isPG,
		clock: clock,
	}
	s.Platform = &PlatformPolicyRepo{store: s}
	s.Tenant = &TenantPolicyRepo{store: s}
	s.Reauth = &ReauthRequestRepo{store: s}
	return s, nil
}

// DB exposes the underlying *gorm.DB for transaction composition.
func (s *Store) DB() *gorm.DB { return s.db }

// WithTx returns a shallow clone bound to tx whose repositories share dialect
// metadata and clock, so nested Transaction calls use SAVEPOINTs on both
// PostgreSQL and SQLite.
func (s *Store) WithTx(tx *gorm.DB) *Store {
	if tx == nil {
		return s
	}
	clone := &Store{
		db:    tx,
		isPG:  s.isPG,
		clock: s.clock,
	}
	clone.Platform = &PlatformPolicyRepo{store: clone}
	clone.Tenant = &TenantPolicyRepo{store: clone}
	clone.Reauth = &ReauthRequestRepo{store: clone}
	return clone
}

// UpdateSessionMetadata persists additive token class and expiry columns onto an
// existing `sessions` row.
func (s *Store) UpdateSessionMetadata(ctx context.Context, sessionID string, meta SessionExpiryMetadata) error {
	if strings.TrimSpace(sessionID) == "" {
		return fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}
	if meta.TokenClass == "" {
		meta.TokenClass = ClassWebSession
	}
	updates := map[string]any{
		"token_class":     meta.TokenClass,
		"max_expires_at":  meta.MaxExpiresAt,
		"idle_expires_at": meta.IdleExpiresAt,
		"last_used_at":    meta.LastUsedAt,
		"device_id":       trimPtr(meta.DeviceID),
		"client_label":    trimPtr(meta.ClientLabel),
		"reauth_required": meta.ReauthRequired,
		"reauth_reason":   trimPtr(meta.ReauthReason),
	}
	res := s.db.WithContext(ctx).Table("sessions").Where("id = ?", sessionID).Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("store/tokenpolicy: update session metadata: %w", res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// GetSessionMetadata loads additive token class and expiry columns for a session.
func (s *Store) GetSessionMetadata(ctx context.Context, sessionID string) (SessionExpiryMetadata, error) {
	var row struct {
		TokenClass     string     `gorm:"column:token_class"`
		MaxExpiresAt   *time.Time `gorm:"column:max_expires_at"`
		IdleExpiresAt  *time.Time `gorm:"column:idle_expires_at"`
		LastUsedAt     *time.Time `gorm:"column:last_used_at"`
		DeviceID       *string    `gorm:"column:device_id"`
		ClientLabel    *string    `gorm:"column:client_label"`
		ReauthRequired bool       `gorm:"column:reauth_required"`
		ReauthReason   *string    `gorm:"column:reauth_reason"`
	}
	err := s.db.WithContext(ctx).
		Table("sessions").
		Select("token_class, max_expires_at, idle_expires_at, last_used_at, device_id, client_label, reauth_required, reauth_reason").
		Where("id = ?", sessionID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return SessionExpiryMetadata{}, ports.ErrNotFound
	}
	if err != nil {
		return SessionExpiryMetadata{}, fmt.Errorf("store/tokenpolicy: get session metadata: %w", err)
	}
	if row.TokenClass == "" {
		row.TokenClass = ClassWebSession
	}
	return SessionExpiryMetadata{
		TokenClass:     strings.TrimSpace(row.TokenClass),
		MaxExpiresAt:   row.MaxExpiresAt,
		IdleExpiresAt:  row.IdleExpiresAt,
		LastUsedAt:     row.LastUsedAt,
		DeviceID:       trimPtr(row.DeviceID),
		ClientLabel:    trimPtr(row.ClientLabel),
		ReauthRequired: row.ReauthRequired,
		ReauthReason:   trimPtr(row.ReauthReason),
	}, nil
}

// UpdateDeviceMetadata persists additive class and expiry columns onto an
// existing `devices` row scoped by `(accountID, deviceID)`. No-ops cleanly if
// no row matches (e.g., unbound worker).
func (s *Store) UpdateDeviceMetadata(ctx context.Context, accountID, deviceID string, meta DeviceExpiryMetadata) error {
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" || deviceID == "" {
		return nil
	}
	if meta.TokenClass == "" {
		meta.TokenClass = ClassCompanionDaemon
	}
	updates := map[string]any{
		"token_class":           meta.TokenClass,
		"token_expires_at":      meta.TokenExpiresAt,
		"token_max_expires_at":  meta.TokenMaxExpiresAt,
		"token_idle_expires_at": meta.TokenIdleExpiresAt,
		"reauth_required":       meta.ReauthRequired,
		"reauth_reason":         trimPtr(meta.ReauthReason),
	}
	res := s.db.WithContext(ctx).Table("devices").
		Where("id = ? AND account_id = ?", deviceID, accountID).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("store/tokenpolicy: update device metadata: %w", res.Error)
	}
	return nil
}

// MarkDeviceReauthRequired flags an existing device row as requiring
// re-authorization without overwriting its existing token_*_expires_at columns.
func (s *Store) MarkDeviceReauthRequired(ctx context.Context, accountID, deviceID, tokenClass, reason string) error {
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" || deviceID == "" {
		return nil
	}
	if tokenClass == "" {
		tokenClass = ClassCompanionDaemon
	}
	updates := map[string]any{
		"token_class":     tokenClass,
		"reauth_required": true,
		"reauth_reason":   trimPtr(&reason),
	}
	res := s.db.WithContext(ctx).Table("devices").
		Where("id = ? AND account_id = ?", deviceID, accountID).
		Updates(updates)
	if res.Error != nil {
		return fmt.Errorf("store/tokenpolicy: mark device reauth required: %w", res.Error)
	}
	return nil
}

// GetDeviceMetadata loads additive token class and expiry columns for a device
// scoped by `(accountID, deviceID)`.
func (s *Store) GetDeviceMetadata(ctx context.Context, accountID, deviceID string) (DeviceExpiryMetadata, error) {
	var row struct {
		TokenClass         string     `gorm:"column:token_class"`
		TokenExpiresAt     *time.Time `gorm:"column:token_expires_at"`
		TokenMaxExpiresAt  *time.Time `gorm:"column:token_max_expires_at"`
		TokenIdleExpiresAt *time.Time `gorm:"column:token_idle_expires_at"`
		ReauthRequired     bool       `gorm:"column:reauth_required"`
		ReauthReason       *string    `gorm:"column:reauth_reason"`
	}
	err := s.db.WithContext(ctx).
		Table("devices").
		Select("token_class, token_expires_at, token_max_expires_at, token_idle_expires_at, reauth_required, reauth_reason").
		Where("id = ? AND account_id = ?", strings.TrimSpace(deviceID), strings.TrimSpace(accountID)).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return DeviceExpiryMetadata{}, ports.ErrNotFound
	}
	if err != nil {
		return DeviceExpiryMetadata{}, fmt.Errorf("store/tokenpolicy: get device metadata: %w", err)
	}
	if row.TokenClass == "" {
		row.TokenClass = ClassCompanionDaemon
	}
	return DeviceExpiryMetadata{
		TokenClass:         strings.TrimSpace(row.TokenClass),
		TokenExpiresAt:     row.TokenExpiresAt,
		TokenMaxExpiresAt:  row.TokenMaxExpiresAt,
		TokenIdleExpiresAt: row.TokenIdleExpiresAt,
		ReauthRequired:     row.ReauthRequired,
		ReauthReason:       trimPtr(row.ReauthReason),
	}, nil
}

// PlatformPolicyRepo accesses global `platform_token_policies`.
type PlatformPolicyRepo struct {
	store *Store
}

// Get returns one platform token policy by token_class.
func (r *PlatformPolicyRepo) Get(ctx context.Context, class string) (PlatformTokenPolicy, error) {
	var row PlatformTokenPolicy
	err := r.store.db.WithContext(ctx).Where("token_class = ?", class).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PlatformTokenPolicy{}, ports.ErrNotFound
	}
	if err != nil {
		return PlatformTokenPolicy{}, fmt.Errorf("store/tokenpolicy: get platform policy %q: %w", class, err)
	}
	return row, nil
}

// List returns all persisted platform token policies ordered by token_class.
func (r *PlatformPolicyRepo) List(ctx context.Context) ([]PlatformTokenPolicy, error) {
	var rows []PlatformTokenPolicy
	if err := r.store.db.WithContext(ctx).Order("token_class ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("store/tokenpolicy: list platform policies: %w", err)
	}
	return rows, nil
}

// Upsert creates or updates one platform token policy.
func (r *PlatformPolicyRepo) Upsert(ctx context.Context, p PlatformTokenPolicy) (PlatformTokenPolicy, error) {
	if !IsValidTokenClass(p.TokenClass) {
		return PlatformTokenPolicy{}, fmt.Errorf("%w: unknown token_class %q", ports.ErrInvalidInput, p.TokenClass)
	}
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = r.store.clock().UTC()
	}
	if strings.TrimSpace(p.UpdatedBy) == "" {
		p.UpdatedBy = "system"
	}
	err := r.store.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "token_class"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"min_access_ttl_sec",
			"max_access_ttl_sec",
			"default_access_ttl_sec",
			"min_max_lifetime_sec",
			"max_max_lifetime_sec",
			"default_max_lifetime_sec",
			"min_idle_expiry_sec",
			"max_idle_expiry_sec",
			"default_idle_expiry_sec",
			"reauth_grace_sec",
			"updated_by",
			"updated_at",
		}),
	}).Create(&p).Error
	if err != nil {
		return PlatformTokenPolicy{}, fmt.Errorf("store/tokenpolicy: upsert platform policy %q: %w", p.TokenClass, err)
	}
	return p, nil
}

// TenantPolicyRepo accesses tenant-scoped `token_policies`.
type TenantPolicyRepo struct {
	store *Store
}

// Get returns a tenant's override for token_class, or ports.ErrNotFound when
// inheriting platform defaults.
func (r *TenantPolicyRepo) Get(ctx context.Context, accountID, class string) (TokenPolicy, error) {
	if strings.TrimSpace(accountID) == "" {
		var err error
		accountID, err = ports.RequireAccount(ctx)
		if err != nil {
			return TokenPolicy{}, err
		}
	}
	var row TokenPolicy
	err := r.store.db.WithContext(ctx).
		Where("account_id = ? AND token_class = ?", accountID, class).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return TokenPolicy{}, ports.ErrNotFound
	}
	if err != nil {
		return TokenPolicy{}, fmt.Errorf("store/tokenpolicy: get tenant policy %q: %w", class, err)
	}
	return row, nil
}

// List returns all saved tenant policies for accountID.
func (r *TenantPolicyRepo) List(ctx context.Context, accountID string) ([]TokenPolicy, error) {
	if strings.TrimSpace(accountID) == "" {
		var err error
		accountID, err = ports.RequireAccount(ctx)
		if err != nil {
			return nil, err
		}
	}
	var rows []TokenPolicy
	if err := r.store.db.WithContext(ctx).
		Where("account_id = ?", accountID).
		Order("token_class ASC").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("store/tokenpolicy: list tenant policies: %w", err)
	}
	return rows, nil
}

// Upsert inserts or updates a tenant's policy for one token_class and increments
// its monotonic version counter.
func (r *TenantPolicyRepo) Upsert(ctx context.Context, p TokenPolicy) (TokenPolicy, error) {
	if strings.TrimSpace(p.AccountID) == "" {
		var err error
		p.AccountID, err = ports.RequireAccount(ctx)
		if err != nil {
			return TokenPolicy{}, err
		}
	}
	if !IsValidTokenClass(p.TokenClass) {
		return TokenPolicy{}, fmt.Errorf("%w: unknown token_class %q", ports.ErrInvalidInput, p.TokenClass)
	}
	now := r.store.clock().UTC()
	if p.UpdatedAt.IsZero() {
		p.UpdatedAt = now
	}

	var saved TokenPolicy
	err := r.store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing TokenPolicy
		findErr := tx.Where("account_id = ? AND token_class = ?", p.AccountID, p.TokenClass).Take(&existing).Error
		if errors.Is(findErr, gorm.ErrRecordNotFound) {
			if strings.TrimSpace(p.ID) == "" {
				id, idErr := NewULID(now)
				if idErr != nil {
					return idErr
				}
				p.ID = id
			}
			p.Version = 1
			if createErr := tx.Create(&p).Error; createErr != nil {
				return createErr
			}
			saved = p
			return nil
		}
		if findErr != nil {
			return findErr
		}
		existing.AccessTTLSec = p.AccessTTLSec
		existing.MaxLifetimeSec = p.MaxLifetimeSec
		existing.IdleExpirySec = p.IdleExpirySec
		existing.ReauthGraceSec = p.ReauthGraceSec
		existing.Version++
		existing.UpdatedBy = trimPtr(p.UpdatedBy)
		existing.UpdatedAt = p.UpdatedAt
		if saveErr := tx.Save(&existing).Error; saveErr != nil {
			return saveErr
		}
		saved = existing
		return nil
	})
	if err != nil {
		return TokenPolicy{}, fmt.Errorf("store/tokenpolicy: upsert tenant policy %q: %w", p.TokenClass, err)
	}
	return saved, nil
}

// ReauthRequestRepo accesses tenant-scoped `reauth_requests`.
type ReauthRequestRepo struct {
	store *Store
}

// Create persists a new pending reauth request. ChallengeHash must already be
// SHA-256 hashed (never plaintext poll_secret).
func (r *ReauthRequestRepo) Create(ctx context.Context, req ReauthRequest) (ReauthRequest, error) {
	if !IsHeadlessReauthClass(req.TokenClass) {
		return ReauthRequest{}, fmt.Errorf("%w: token_class %q cannot request headless reauth", ports.ErrInvalidInput, req.TokenClass)
	}
	if strings.TrimSpace(req.AccountID) == "" || strings.TrimSpace(req.UserID) == "" {
		return ReauthRequest{}, fmt.Errorf("%w: account_id and user_id are required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(req.ChallengeHash) == "" {
		return ReauthRequest{}, fmt.Errorf("%w: challenge_hash is required", ports.ErrInvalidInput)
	}
	now := r.store.clock().UTC()
	if req.CreatedAt.IsZero() {
		req.CreatedAt = now
	}
	if strings.TrimSpace(req.ID) == "" {
		id, err := NewULID(now)
		if err != nil {
			return ReauthRequest{}, err
		}
		req.ID = id
	}
	if req.Status == "" {
		req.Status = ReauthStatusPending
	}
	req.DeviceID = trimPtr(req.DeviceID)
	req.BotID = trimPtr(req.BotID)
	req.RunID = trimPtr(req.RunID)
	req.IdempotencyHash = trimPtr(req.IdempotencyHash)
	if err := r.store.db.WithContext(ctx).Create(&req).Error; err != nil {
		if req.IdempotencyHash != nil && isUniqueViolation(err) {
			return ReauthRequest{}, fmt.Errorf("%w: %v", ErrDuplicateIdemKey, err)
		}
		return ReauthRequest{}, fmt.Errorf("store/tokenpolicy: create reauth request: %w", err)
	}
	return req, nil
}

// FindPendingByIdempotencyHash looks up an active (pending, unexpired) reauth
// request matching `(accountID, idemHash)`. If a matching pending row exists
// whose expires_at has elapsed, it is transitioned to `expired` so a fresh
// request may reuse the idempotency slot, and ports.ErrNotFound is returned.
func (r *ReauthRequestRepo) FindPendingByIdempotencyHash(
	ctx context.Context,
	accountID, idemHash string,
	now time.Time,
) (ReauthRequest, error) {
	accountID = strings.TrimSpace(accountID)
	idemHash = strings.TrimSpace(idemHash)
	if accountID == "" || idemHash == "" {
		return ReauthRequest{}, ports.ErrNotFound
	}
	if now.IsZero() {
		now = r.store.clock().UTC()
	}
	var row ReauthRequest
	err := r.store.db.WithContext(ctx).
		Where("account_id = ? AND idempotency_hash = ? AND status = ?", accountID, idemHash, ReauthStatusPending).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ReauthRequest{}, ports.ErrNotFound
	}
	if err != nil {
		return ReauthRequest{}, fmt.Errorf("store/tokenpolicy: find pending reauth by idempotency hash: %w", err)
	}
	if !now.Before(row.ExpiresAt) {
		if expErr := r.store.db.WithContext(ctx).Model(&ReauthRequest{}).
			Where("id = ? AND account_id = ? AND status = ?", row.ID, accountID, ReauthStatusPending).
			Update("status", ReauthStatusExpired).Error; expErr != nil {
			return ReauthRequest{}, fmt.Errorf("store/tokenpolicy: expire stale pending reauth: %w", expErr)
		}
		return ReauthRequest{}, ports.ErrNotFound
	}
	return row, nil
}

// RotateChallenge atomically replaces `challenge_hash` on an active pending
// unexpired reauth request, invalidating any previously returned poll_secret.
func (r *ReauthRequestRepo) RotateChallenge(
	ctx context.Context,
	id, accountID, newChallengeHash string,
	now time.Time,
) (ReauthRequest, error) {
	id = strings.TrimSpace(id)
	accountID = strings.TrimSpace(accountID)
	newChallengeHash = strings.TrimSpace(newChallengeHash)
	if id == "" || accountID == "" || newChallengeHash == "" {
		return ReauthRequest{}, fmt.Errorf("%w: id, account_id, and challenge_hash are required", ports.ErrInvalidInput)
	}
	if now.IsZero() {
		now = r.store.clock().UTC()
	}

	var (
		rotated ReauthRequest
		expired bool
	)
	err := r.store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Where("id = ? AND account_id = ?", id, accountID)
		if r.store.isPG {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row ReauthRequest
		if err := q.Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if row.Status == ReauthStatusExpired || !now.Before(row.ExpiresAt) {
			if row.Status == ReauthStatusPending {
				if expErr := tx.Model(&ReauthRequest{}).
					Where("id = ? AND account_id = ? AND status = ?", row.ID, accountID, ReauthStatusPending).
					Update("status", ReauthStatusExpired).Error; expErr != nil {
					return expErr
				}
			}
			expired = true
			return nil
		}
		if row.Status != ReauthStatusPending {
			return ErrConflict
		}
		res := tx.Model(&ReauthRequest{}).
			Where("id = ? AND account_id = ? AND status = ? AND expires_at > ?",
				row.ID, accountID, ReauthStatusPending, now).
			Update("challenge_hash", newChallengeHash)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConflict
		}
		row.ChallengeHash = newChallengeHash
		rotated = row
		return nil
	})
	if err != nil {
		return ReauthRequest{}, err
	}
	if expired {
		return ReauthRequest{}, ErrExpired
	}
	return rotated, nil
}

// GetByID fetches a reauth request by ID without tenant filtering so callers
// can explicitly enforce tenant/user ownership and emit cross-tenant 404 audits.
func (r *ReauthRequestRepo) GetByID(ctx context.Context, id string) (ReauthRequest, error) {
	var row ReauthRequest
	err := r.store.db.WithContext(ctx).Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ReauthRequest{}, ports.ErrNotFound
	}
	if err != nil {
		return ReauthRequest{}, fmt.Errorf("store/tokenpolicy: get reauth request: %w", err)
	}
	return row, nil
}

// ListForUser returns cursor-paginated reauth requests for `(accountID, userID)`
// ordered newest-first (`id DESC`).
func (r *ReauthRequestRepo) ListForUser(ctx context.Context, accountID, userID, cursor string, limit int) ([]ReauthRequest, string, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	q := r.store.db.WithContext(ctx).
		Where("account_id = ? AND user_id = ?", accountID, userID).
		Order("id DESC").
		Limit(limit + 1)
	if trimmed := strings.TrimSpace(cursor); trimmed != "" {
		q = q.Where("id < ?", trimmed)
	}
	var rows []ReauthRequest
	if err := q.Find(&rows).Error; err != nil {
		return nil, "", fmt.Errorf("store/tokenpolicy: list reauth requests: %w", err)
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = rows[len(rows)-1].ID
	}
	return rows, nextCursor, nil
}

// Decide atomically transitions a pending reauth request to `approved` or
// `denied`. Cross-tenant or cross-user requests return ErrCrossTenant so HTTP
// callers uniformly return 404 not_found without leaking existence.
func (r *ReauthRequestRepo) Decide(
	ctx context.Context,
	accountID, userID, requestID, decisionStatus, approvedBy string,
	now time.Time,
) (ReauthRequest, error) {
	if decisionStatus != ReauthStatusApproved && decisionStatus != ReauthStatusDenied {
		return ReauthRequest{}, fmt.Errorf("%w: invalid decision status %q", ports.ErrInvalidInput, decisionStatus)
	}
	if now.IsZero() {
		now = r.store.clock().UTC()
	}

	var (
		updated ReauthRequest
		expired bool
	)
	err := r.store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Where("id = ?", requestID)
		if r.store.isPG {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row ReauthRequest
		if err := q.Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ports.ErrNotFound
			}
			return err
		}
		if row.AccountID != accountID || row.UserID != userID {
			return ErrCrossTenant
		}
		if row.Status == ReauthStatusExpired || !now.Before(row.ExpiresAt) {
			if row.Status == ReauthStatusPending {
				if expErr := tx.Model(&ReauthRequest{}).
					Where("id = ? AND status = ?", row.ID, ReauthStatusPending).
					Update("status", ReauthStatusExpired).Error; expErr != nil {
					return expErr
				}
			}
			expired = true
			return nil
		}
		if row.Status != ReauthStatusPending {
			return ErrConflict
		}

		res := tx.Model(&ReauthRequest{}).
			Where("id = ? AND account_id = ? AND user_id = ? AND status = ?", row.ID, accountID, userID, ReauthStatusPending).
			Updates(map[string]any{
				"status":      decisionStatus,
				"approved_by": approvedBy,
				"approved_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrConflict
		}
		row.Status = decisionStatus
		row.ApprovedBy = &approvedBy
		row.ApprovedAt = &now
		updated = row
		return nil
	})
	if err != nil {
		return ReauthRequest{}, err
	}
	if expired {
		return ReauthRequest{}, ErrExpired
	}
	return updated, nil
}

// PollOutcome classifies the atomic poll state transition.
type PollOutcome struct {
	Request  ReauthRequest
	Consumed bool
}

// PollAndConsume verifies `challengeHash` in constant time and atomically
// consumes an `approved` reauth request exactly once (`approved -> consumed`).
//
// Invariants:
//   - Unknown requestID, wrong poll_secret hash, or replay of an already
//     consumed request ALL return ErrInvalidCredentials (mapped to uniform
//     401 invalid_credentials).
//   - Expired requests return ErrExpired (mapped to 410 Gone).
//   - Pending or denied requests return Consumed=false without mutating state.
//   - Under concurrent polls for an approved request, exactly one caller wins
//     the CAS update (`RowsAffected == 1`) and receives Consumed=true; all
//     losing callers receive ErrInvalidCredentials.
func (r *ReauthRequestRepo) PollAndConsume(
	ctx context.Context,
	requestID, challengeHash string,
	now time.Time,
) (PollOutcome, error) {
	if strings.TrimSpace(requestID) == "" || strings.TrimSpace(challengeHash) == "" {
		return PollOutcome{}, ErrInvalidCredentials
	}
	if now.IsZero() {
		now = r.store.clock().UTC()
	}

	var outcome PollOutcome
	err := r.store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Where("id = ?", requestID)
		if r.store.isPG {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var row ReauthRequest
		if err := q.Take(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvalidCredentials
			}
			return err
		}

		if subtle.ConstantTimeCompare([]byte(row.ChallengeHash), []byte(challengeHash)) != 1 {
			return ErrInvalidCredentials
		}

		if row.Status == ReauthStatusConsumed {
			return ErrInvalidCredentials
		}

		if row.Status == ReauthStatusExpired || !now.Before(row.ExpiresAt) {
			if row.Status == ReauthStatusPending || row.Status == ReauthStatusApproved {
				if expErr := tx.Model(&ReauthRequest{}).
					Where("id = ? AND status IN ?", row.ID, []string{ReauthStatusPending, ReauthStatusApproved}).
					Update("status", ReauthStatusExpired).Error; expErr != nil {
					return expErr
				}
			}
			return ErrExpired
		}

		if row.Status == ReauthStatusPending || row.Status == ReauthStatusDenied {
			outcome = PollOutcome{Request: row, Consumed: false}
			return nil
		}

		if row.Status != ReauthStatusApproved {
			return ErrInvalidCredentials
		}

		res := tx.Model(&ReauthRequest{}).
			Where("id = ? AND status = ? AND challenge_hash = ? AND consumed_at IS NULL",
				row.ID, ReauthStatusApproved, challengeHash).
			Updates(map[string]any{
				"status":      ReauthStatusConsumed,
				"consumed_at": now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrInvalidCredentials
		}

		row.Status = ReauthStatusConsumed
		row.ConsumedAt = &now
		outcome = PollOutcome{Request: row, Consumed: true}
		return nil
	})
	if err != nil {
		return PollOutcome{}, err
	}
	return outcome, nil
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
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "unique constraint") || strings.Contains(lower, "duplicate key")
}
