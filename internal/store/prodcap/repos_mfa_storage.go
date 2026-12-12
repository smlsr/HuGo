package prodcap

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// --- 9. MFASitePolicyRepo (tenant + bot, RLS: mfa_site_policies) ---

// MFASitePolicyRepo manages tenant-scoped per-site MFA strategy policies.
type MFASitePolicyRepo struct {
	store *Store
}

var _ ports.Repo[MFASitePolicy] = (*MFASitePolicyRepo)(nil)

func (r *MFASitePolicyRepo) Get(ctx context.Context, id string) (MFASitePolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return MFASitePolicy{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return MFASitePolicy{}, ports.ErrNotFound
	}
	var row MFASitePolicy
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return MFASitePolicy{}, mapDBError(err)
	}
	return row, nil
}

// LookupByDomain resolves the most specific MFA policy for (account, botID, domain),
// preferring a bot-scoped policy over an account-wide (bot_id IS NULL) policy.
func (r *MFASitePolicyRepo) LookupByDomain(ctx context.Context, botID, domain string) (MFASitePolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return MFASitePolicy{}, err
	}
	norm := normalizeDomain(domain)
	if norm == "" {
		return MFASitePolicy{}, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	if botID != "" {
		var botRow MFASitePolicy
		err := r.store.dbFor(ctx).
			Where("account_id = ? AND bot_id = ? AND domain = ?", acct, botID, norm).
			First(&botRow).Error
		if err == nil {
			return botRow, nil
		}
		if mapped := mapDBError(err); !errors.Is(mapped, ports.ErrNotFound) {
			return MFASitePolicy{}, mapped
		}
	}
	var acctRow MFASitePolicy
	if err := r.store.dbFor(ctx).
		Where("account_id = ? AND bot_id IS NULL AND domain = ?", acct, norm).
		First(&acctRow).Error; err != nil {
		return MFASitePolicy{}, mapDBError(err)
	}
	return acctRow, nil
}

func (r *MFASitePolicyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[MFASitePolicy], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[MFASitePolicy]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[MFASitePolicy]{}, err
	}
	q := r.store.dbFor(ctx).Model(&MFASitePolicy{}).Where("account_id = ?", acct)
	if v := opts.Filter["domain"]; v != "" {
		q = q.Where("domain = ?", normalizeDomain(v))
	}
	if v := opts.Filter["bot_id"]; v != "" {
		q = q.Where("bot_id = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []MFASitePolicy
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[MFASitePolicy]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[MFASitePolicy]{Items: rows, NextCursor: next}, nil
}

func (r *MFASitePolicyRepo) Put(ctx context.Context, v MFASitePolicy) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26Ptr("bot_id", v.BotID); err != nil {
		return err
	}
	if err := validateChar26Ptr("vault_totp_secret_id", v.VaultTOTPSecretID); err != nil {
		return err
	}
	v.Domain = normalizeDomain(v.Domain)
	if v.Domain == "" {
		return fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	if v.OTPSenderAllowlist, err = normalizeJSON(v.OTPSenderAllowlist, "[]"); err != nil {
		return fmt.Errorf("%w: otp_sender_allowlist: %v", ports.ErrInvalidInput, err)
	}
	if v.OTPWindowSec < 0 {
		return fmt.Errorf("%w: otp_window_sec must be > 0", ports.ErrInvalidInput)
	}
	if v.OTPWindowSec == 0 {
		v.OTPWindowSec = 120
	}
	if v.MaxAttempts < 0 {
		return fmt.Errorf("%w: max_attempts must be > 0", ports.ErrInvalidInput)
	}
	if v.MaxAttempts == 0 {
		v.MaxAttempts = 3
	}
	v.AccountID = acct
	if v.UpdatedAt.IsZero() {
		v.UpdatedAt = r.store.now()
	} else {
		v.UpdatedAt = normalizeTime(v.UpdatedAt)
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"bot_id":                    v.BotID,
			"domain":                    v.Domain,
			"prefer_local_host_profile": v.PreferLocalHostProfile,
			"vault_totp_secret_id":      v.VaultTOTPSecretID,
			"allow_mail_otp_match":      v.AllowMailOTPMatch,
			"allow_sms_otp_match":       v.AllowSMSOTPMatch,
			"otp_sender_allowlist":      v.OTPSenderAllowlist,
			"otp_window_sec":            v.OTPWindowSec,
			"max_attempts":              v.MaxAttempts,
			"updated_at":                v.UpdatedAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "mfa_site_policies.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: mfa_site_policy owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, derefStr(v.BotID), "", "ok", "mfa_site_policies", "put")
	return nil
}

func (r *MFASitePolicyRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&MFASitePolicy{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "mfa_site_policies", "delete")
	return nil
}

// --- 10. StoragePolicyRepo (tenant + bot, RLS: storage_policies) ---

// StoragePolicyRepo manages tenant-scoped per-device Cloud-first storage policies.
type StoragePolicyRepo struct {
	store *Store
}

var _ ports.Repo[StoragePolicy] = (*StoragePolicyRepo)(nil)

func (r *StoragePolicyRepo) Get(ctx context.Context, id string) (StoragePolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return StoragePolicy{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return StoragePolicy{}, ports.ErrNotFound
	}
	var row StoragePolicy
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return StoragePolicy{}, mapDBError(err)
	}
	return row, nil
}

// GetByDevice retrieves the storage policy for deviceID within the caller's tenant.
func (r *StoragePolicyRepo) GetByDevice(ctx context.Context, deviceID string) (StoragePolicy, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return StoragePolicy{}, err
	}
	if err := validateChar26("device_id", deviceID, true); err != nil {
		return StoragePolicy{}, ports.ErrNotFound
	}
	var row StoragePolicy
	if err := r.store.dbFor(ctx).Where("account_id = ? AND device_id = ?", acct, deviceID).First(&row).Error; err != nil {
		return StoragePolicy{}, mapDBError(err)
	}
	return row, nil
}

func (r *StoragePolicyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[StoragePolicy], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[StoragePolicy]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[StoragePolicy]{}, err
	}
	q := r.store.dbFor(ctx).Model(&StoragePolicy{}).Where("account_id = ?", acct)
	if v := opts.Filter["device_id"]; v != "" {
		q = q.Where("device_id = ?", v)
	}
	if v := opts.Filter["default_tier"]; v != "" {
		q = q.Where("default_tier = ?", v)
	}
	if v := opts.Filter["eviction_policy"]; v != "" {
		q = q.Where("eviction_policy = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []StoragePolicy
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[StoragePolicy]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[StoragePolicy]{Items: rows, NextCursor: next}, nil
}

func (r *StoragePolicyRepo) Put(ctx context.Context, v StoragePolicy) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26("device_id", v.DeviceID, true); err != nil {
		return err
	}
	if !portprodcap.StorageTier(v.DefaultTier).ValidDefault() {
		return fmt.Errorf("%w: invalid default_tier %q", ports.ErrInvalidInput, v.DefaultTier)
	}
	if v.CacheCapBytes <= 0 {
		return fmt.Errorf("%w: cache_cap_bytes must be > 0", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(v.EvictionPolicy) == "" {
		v.EvictionPolicy = "lru_unpinned"
	}
	v.AccountID = acct
	if v.UpdatedAt.IsZero() {
		v.UpdatedAt = r.store.now()
	} else {
		v.UpdatedAt = normalizeTime(v.UpdatedAt)
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"device_id":             v.DeviceID,
			"default_tier":          v.DefaultTier,
			"cache_cap_bytes":       v.CacheCapBytes,
			"eviction_policy":       v.EvictionPolicy,
			"protect_auth_profiles": v.ProtectAuthProfiles,
			"updated_at":            v.UpdatedAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "storage_policies.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: storage_policy owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "storage_policies", "put")
	return nil
}

func (r *StoragePolicyRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&StoragePolicy{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "storage_policies", "delete")
	return nil
}

// --- 11. StorageObjectTierRepo (tenant + bot, RLS: storage_object_tiers) ---

// StorageObjectTierRepo manages tenant-scoped per-device tiered cache metadata.
type StorageObjectTierRepo struct {
	store *Store
}

var _ ports.Repo[StorageObjectTier] = (*StorageObjectTierRepo)(nil)

func (r *StorageObjectTierRepo) Get(ctx context.Context, id string) (StorageObjectTier, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return StorageObjectTier{}, err
	}
	if err := validateChar26("id", id, true); err != nil {
		return StorageObjectTier{}, ports.ErrNotFound
	}
	var row StorageObjectTier
	if err := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).First(&row).Error; err != nil {
		return StorageObjectTier{}, mapDBError(err)
	}
	return row, nil
}

func (r *StorageObjectTierRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[StorageObjectTier], error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return ports.Page[StorageObjectTier]{}, err
	}
	limit := clampLimit(opts.Limit)
	afterID, err := decodeCursor(opts.Cursor)
	if err != nil {
		return ports.Page[StorageObjectTier]{}, err
	}
	q := r.store.dbFor(ctx).Model(&StorageObjectTier{}).Where("account_id = ?", acct)
	if v := opts.Filter["device_id"]; v != "" {
		q = q.Where("device_id = ?", v)
	}
	if v := opts.Filter["category"]; v != "" {
		q = q.Where("category = ?", v)
	}
	if v := opts.Filter["tier"]; v != "" {
		q = q.Where("tier = ?", v)
	}
	if v := opts.Filter["blob_sha"]; v != "" {
		q = q.Where("blob_sha = ?", v)
	}
	if afterID != "" {
		q = q.Where("id > ?", afterID)
	}
	var rows []StorageObjectTier
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[StorageObjectTier]{}, mapDBError(err)
	}
	var next string
	if len(rows) > limit {
		next = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[StorageObjectTier]{Items: rows, NextCursor: next}, nil
}

// EvictionCandidates returns unpinned, cloud-synced local_cache objects for
// deviceID ordered least-recently-accessed first.
func (r *StorageObjectTierRepo) EvictionCandidates(ctx context.Context, deviceID string) ([]StorageObjectTier, error) {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateChar26("device_id", deviceID, true); err != nil {
		return nil, err
	}
	var rows []StorageObjectTier
	if err := r.store.dbFor(ctx).
		Where("account_id = ? AND device_id = ? AND tier = ? AND pinned = ? AND cloud_synced = ?",
			acct, deviceID, string(portprodcap.StorageTierLocalCache), false, true).
		Order("last_accessed_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// SetPinned updates the pinned flag for matching (deviceID, blobSHA) rows inside caller's tenant.
func (r *StorageObjectTierRepo) SetPinned(ctx context.Context, deviceID, blobSHA string, pinned bool) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("device_id", deviceID, true); err != nil {
		return ports.ErrNotFound
	}
	if strings.TrimSpace(blobSHA) == "" {
		return fmt.Errorf("%w: blob_sha is required", ports.ErrInvalidInput)
	}
	res := r.store.dbFor(ctx).Model(&StorageObjectTier{}).
		Where("account_id = ? AND device_id = ? AND blob_sha = ?", acct, deviceID, blobSHA).
		Update("pinned", pinned)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "storage_object_tiers", "set_pinned")
	return nil
}

func (r *StorageObjectTierRepo) Put(ctx context.Context, v StorageObjectTier) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if v.ID == "" {
		v.ID = NewULID()
	}
	if err := validateChar26("id", v.ID, true); err != nil {
		return err
	}
	if err := validateChar26("device_id", v.DeviceID, true); err != nil {
		return err
	}
	if strings.TrimSpace(v.BlobSHA) == "" {
		return fmt.Errorf("%w: blob_sha is required", ports.ErrInvalidInput)
	}
	if !portprodcap.StorageCategory(v.Category).Valid() {
		return fmt.Errorf("%w: invalid storage category %q", ports.ErrInvalidInput, v.Category)
	}
	if !portprodcap.StorageTier(v.Tier).Valid() {
		return fmt.Errorf("%w: invalid storage tier %q", ports.ErrInvalidInput, v.Tier)
	}
	if v.SizeBytes < 0 {
		return fmt.Errorf("%w: size_bytes must be >= 0", ports.ErrInvalidInput)
	}
	v.AccountID = acct
	if v.LastAccessedAt.IsZero() {
		v.LastAccessedAt = r.store.now()
	} else {
		v.LastAccessedAt = normalizeTime(v.LastAccessedAt)
	}

	res := r.store.dbFor(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"device_id":        v.DeviceID,
			"blob_sha":         v.BlobSHA,
			"category":         v.Category,
			"tier":             v.Tier,
			"size_bytes":       v.SizeBytes,
			"pinned":           v.Pinned,
			"cloud_synced":     v.CloudSynced,
			"last_accessed_at": v.LastAccessedAt,
		}),
		Where: clause.Where{
			Exprs: []clause.Expression{
				clause.Expr{SQL: "storage_object_tiers.account_id = ?", Vars: []any{acct}},
			},
		},
	}).Create(&v)
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("%w: storage_object_tier owned by another tenant", ports.ErrConflict)
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "storage_object_tiers", "put")
	return nil
}

func (r *StorageObjectTierRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccountID(ctx)
	if err != nil {
		return err
	}
	if err := validateChar26("id", id, true); err != nil {
		return ports.ErrNotFound
	}
	res := r.store.dbFor(ctx).Where("id = ? AND account_id = ?", id, acct).Delete(&StorageObjectTier{})
	if res.Error != nil {
		return mapDBError(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	r.store.logEvent(ctx, acct, "", "", "ok", "storage_object_tiers", "delete")
	return nil
}
