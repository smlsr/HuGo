package platformadmin

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// --- PlatformAdminRepo ---

// PlatformAdminListFilter filters rows returned by PlatformAdminRepo.List.
type PlatformAdminListFilter struct {
	IncludeRevoked bool
	Limit          int
	Cursor         string
}

// PlatformAdminRepo manages `platform_admins` records.
type PlatformAdminRepo struct {
	store *Store
}

// Get fetches one PlatformAdmin by ID.
func (r *PlatformAdminRepo) Get(ctx context.Context, id string) (PlatformAdmin, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return PlatformAdmin{}, fmt.Errorf("%w: admin id is required", ports.ErrInvalidInput)
	}
	var row PlatformAdmin
	if err := r.store.TxDB(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return PlatformAdmin{}, mapDBError(err)
	}
	return row, nil
}

// GetByEmail fetches one PlatformAdmin by case-insensitive email address.
func (r *PlatformAdminRepo) GetByEmail(ctx context.Context, email string) (PlatformAdmin, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return PlatformAdmin{}, fmt.Errorf("%w: email is required", ports.ErrInvalidInput)
	}
	var row PlatformAdmin
	if err := r.store.TxDB(ctx).Where("LOWER(email) = ?", email).First(&row).Error; err != nil {
		return PlatformAdmin{}, mapDBError(err)
	}
	return row, nil
}

// GetActiveByUserID fetches an active PlatformAdmin bound to userID.
func (r *PlatformAdminRepo) GetActiveByUserID(ctx context.Context, userID string) (PlatformAdmin, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return PlatformAdmin{}, fmt.Errorf("%w: user_id is required", ports.ErrInvalidInput)
	}
	var row PlatformAdmin
	if err := r.store.TxDB(ctx).
		Where("TRIM(user_id) = ? AND status = ?", userID, AdminStatusActive).
		Order("id ASC").
		First(&row).Error; err != nil {
		return PlatformAdmin{}, mapDBError(err)
	}
	return row, nil
}

// CountActive returns the count of distinct active Platform Admin principals
// (by non-empty user_id) so duplicate/alias rows sharing one underlying user_id
// cannot bypass last-active-admin protection.
func (r *PlatformAdminRepo) CountActive(ctx context.Context) (int64, error) {
	var count int64
	if err := r.store.TxDB(ctx).
		Raw(`SELECT COUNT(DISTINCT TRIM(user_id)) FROM platform_admins WHERE status = ? AND TRIM(user_id) <> ''`, AdminStatusActive).
		Scan(&count).Error; err != nil {
		return 0, mapDBError(err)
	}
	return count, nil
}

// CountActiveByUserID returns the count of active PlatformAdmin rows bound to
// userID, optionally excluding excludeAdminID.
func (r *PlatformAdminRepo) CountActiveByUserID(ctx context.Context, userID, excludeAdminID string) (int64, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return 0, nil
	}
	excludeAdminID = strings.TrimSpace(excludeAdminID)
	var count int64
	q := r.store.TxDB(ctx).
		Model(&PlatformAdmin{}).
		Where("status = ? AND TRIM(user_id) = ?", AdminStatusActive, userID)
	if excludeAdminID != "" {
		q = q.Where("id <> ?", excludeAdminID)
	}
	if err := q.Count(&count).Error; err != nil {
		return 0, mapDBError(err)
	}
	return count, nil
}

// CountActiveOtherUsers returns the count of distinct active Platform Admin
// principals whose user_id differs from excludeUserID.
func (r *PlatformAdminRepo) CountActiveOtherUsers(ctx context.Context, excludeUserID string) (int64, error) {
	excludeUserID = strings.TrimSpace(excludeUserID)
	if excludeUserID == "" {
		return r.CountActive(ctx)
	}
	var count int64
	if err := r.store.TxDB(ctx).
		Raw(`SELECT COUNT(DISTINCT TRIM(user_id)) FROM platform_admins WHERE status = ? AND TRIM(user_id) <> '' AND TRIM(user_id) <> ?`, AdminStatusActive, excludeUserID).
		Scan(&count).Error; err != nil {
		return 0, mapDBError(err)
	}
	return count, nil
}

// List returns deterministically ordered Platform Admins with cursor pagination.
func (r *PlatformAdminRepo) List(ctx context.Context, filter PlatformAdminListFilter) (ports.Page[PlatformAdmin], error) {
	limit := clampLimit(filter.Limit)
	q := r.store.TxDB(ctx).Model(&PlatformAdmin{})
	if !filter.IncludeRevoked {
		q = q.Where("status = ?", AdminStatusActive)
	}
	if strings.TrimSpace(filter.Cursor) != "" {
		afterID, err := decodeCursor(filter.Cursor)
		if err != nil {
			return ports.Page[PlatformAdmin]{}, err
		}
		q = q.Where("id > ?", afterID)
	}
	var rows []PlatformAdmin
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[PlatformAdmin]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[PlatformAdmin]{
		Items:      rows,
		NextCursor: nextCursor,
	}, nil
}

// Upsert creates or updates a PlatformAdmin record by ID.
func (r *PlatformAdminRepo) Upsert(ctx context.Context, row PlatformAdmin) (PlatformAdmin, error) {
	row.ID = strings.TrimSpace(row.ID)
	row.UserID = strings.TrimSpace(row.UserID)
	row.Email = strings.ToLower(strings.TrimSpace(row.Email))
	if row.ID == "" {
		row.ID = NewULID(r.store.clock)
	}
	if row.Email == "" {
		return PlatformAdmin{}, fmt.Errorf("%w: email is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(row.CanonicalRole) == "" {
		row.CanonicalRole = CanonicalPlatformRole
	}
	if row.CanonicalRole != CanonicalPlatformRole {
		return PlatformAdmin{}, fmt.Errorf("%w: canonical_role must be %q", ports.ErrInvalidInput, CanonicalPlatformRole)
	}
	if strings.TrimSpace(row.RoleLabel) == "" {
		if row.Status == AdminStatusRevoked {
			row.RoleLabel = AdminStatusRevoked
		} else {
			row.RoleLabel = "Platform Admin"
		}
	}
	if strings.TrimSpace(row.Status) == "" {
		row.Status = AdminStatusActive
	}
	if row.Status == AdminStatusActive && row.UserID == "" {
		return PlatformAdmin{}, fmt.Errorf("%w: active platform admin requires a non-empty user_id", ports.ErrInvalidInput)
	}
	now := r.store.nowUTC()
	if row.CreatedAt.IsZero() {
		row.CreatedAt = now
	} else {
		row.CreatedAt = normalizeUTC(row.CreatedAt)
	}
	if row.UpdatedAt.IsZero() {
		row.UpdatedAt = now
	} else {
		row.UpdatedAt = normalizeUTC(row.UpdatedAt)
	}
	row.LastActiveAt = normalizeUTCPtr(row.LastActiveAt)
	row.RevokedAt = normalizeUTCPtr(row.RevokedAt)

	err := r.store.TxDB(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"user_id",
			"email",
			"canonical_role",
			"role_label",
			"alias_of",
			"status",
			"note",
			"last_active_at",
			"updated_by",
			"updated_at",
			"revoked_at",
			"revoked_by",
		}),
	}).Create(&row).Error
	if err != nil {
		return PlatformAdmin{}, mapDBError(err)
	}
	return row, nil
}

// --- PlatformMaintenanceRepo ---

// PlatformMaintenanceRepo manages the singleton `platform_maintenance` state row.
type PlatformMaintenanceRepo struct {
	store *Store
}

// GetDefault fetches the `default` maintenance row, returning ports.ErrNotFound if absent.
func (r *PlatformMaintenanceRepo) GetDefault(ctx context.Context) (PlatformMaintenance, error) {
	var row PlatformMaintenance
	if err := r.store.TxDB(ctx).Where("id = ?", DefaultMaintenanceID).First(&row).Error; err != nil {
		return PlatformMaintenance{}, mapDBError(err)
	}
	return row, nil
}

// Upsert persists the singleton maintenance state row.
func (r *PlatformMaintenanceRepo) Upsert(ctx context.Context, row PlatformMaintenance) (PlatformMaintenance, error) {
	if strings.TrimSpace(row.ID) == "" {
		row.ID = DefaultMaintenanceID
	}
	if strings.TrimSpace(row.DrainState) == "" {
		row.DrainState = DrainStateIdle
	}
	if strings.TrimSpace(row.CacheState) == "" {
		row.CacheState = CacheStateWarm
	}
	if strings.TrimSpace(row.FleetHealth) == "" {
		row.FleetHealth = FleetHealthOK
	}
	if row.Version < 1 {
		row.Version = 1
	}
	if row.UpdatedAt.IsZero() {
		row.UpdatedAt = r.store.nowUTC()
	} else {
		row.UpdatedAt = normalizeUTC(row.UpdatedAt)
	}
	err := r.store.TxDB(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"maintenance_mode",
			"drain_state",
			"cache_state",
			"fleet_version",
			"fleet_health",
			"reason",
			"updated_by",
			"updated_at",
			"version",
		}),
	}).Create(&row).Error
	if err != nil {
		return PlatformMaintenance{}, mapDBError(err)
	}
	return row, nil
}

// --- PlatformSecretRepo ---

// PlatformSecretListFilter filters rows returned by PlatformSecretRepo.List.
type PlatformSecretListFilter struct {
	Provider       string
	Service        string
	IncludeRevoked bool
	Limit          int
	Cursor         string
}

// PlatformSecretRepo manages `platform_secrets` and `platform_secret_versions`.
// It enforces `plane = 'platform_managed'` on every write and never touches
// tenant-scoped `credentials`.
type PlatformSecretRepo struct {
	store *Store
}

// Get fetches one PlatformSecret by ID.
func (r *PlatformSecretRepo) Get(ctx context.Context, id string) (PlatformSecret, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return PlatformSecret{}, fmt.Errorf("%w: secret id is required", ports.ErrInvalidInput)
	}
	var row PlatformSecret
	if err := r.store.TxDB(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		return PlatformSecret{}, mapDBError(err)
	}
	return row, nil
}

// GetByName fetches one PlatformSecret by unique name.
func (r *PlatformSecretRepo) GetByName(ctx context.Context, name string) (PlatformSecret, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return PlatformSecret{}, fmt.Errorf("%w: secret name is required", ports.ErrInvalidInput)
	}
	var row PlatformSecret
	if err := r.store.TxDB(ctx).Where("name = ?", name).First(&row).Error; err != nil {
		return PlatformSecret{}, mapDBError(err)
	}
	return row, nil
}

// List returns deterministically ordered PlatformSecret rows with cursor pagination.
func (r *PlatformSecretRepo) List(ctx context.Context, filter PlatformSecretListFilter) (ports.Page[PlatformSecret], error) {
	limit := clampLimit(filter.Limit)
	q := r.store.TxDB(ctx).Model(&PlatformSecret{}).Where("plane = ?", PlanePlatformManaged)
	if !filter.IncludeRevoked {
		q = q.Where("status = ?", SecretStatusActive)
	}
	if p := strings.TrimSpace(filter.Provider); p != "" {
		q = q.Where("provider = ?", p)
	}
	if svc := strings.TrimSpace(filter.Service); svc != "" {
		q = q.Where("service = ?", svc)
	}
	if strings.TrimSpace(filter.Cursor) != "" {
		afterID, err := decodeCursor(filter.Cursor)
		if err != nil {
			return ports.Page[PlatformSecret]{}, err
		}
		q = q.Where("id > ?", afterID)
	}
	var rows []PlatformSecret
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[PlatformSecret]{}, mapDBError(err)
	}
	var nextCursor string
	if len(rows) > limit {
		nextCursor = encodeCursor(rows[limit-1].ID)
		rows = rows[:limit]
	}
	return ports.Page[PlatformSecret]{
		Items:      rows,
		NextCursor: nextCursor,
	}, nil
}

// Upsert inserts or replaces a `platform_managed` secret row.
func (r *PlatformSecretRepo) Upsert(ctx context.Context, row PlatformSecret) (PlatformSecret, error) {
	row.ID = strings.TrimSpace(row.ID)
	row.Name = strings.TrimSpace(row.Name)
	if row.ID == "" {
		row.ID = "ps_" + strings.ToLower(NewULID(r.store.clock))
	}
	if row.Name == "" {
		return PlatformSecret{}, fmt.Errorf("%w: secret name is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(row.Plane) == "" {
		row.Plane = PlanePlatformManaged
	}
	if row.Plane != PlanePlatformManaged {
		return PlatformSecret{}, fmt.Errorf("%w: plane must be %q (tenant BYOK keys are forbidden in platform_secrets)", ports.ErrInvalidInput, PlanePlatformManaged)
	}
	if strings.TrimSpace(row.Provider) == "" {
		return PlatformSecret{}, fmt.Errorf("%w: provider is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(row.Service) == "" {
		row.Service = "bifrost"
	}
	if strings.TrimSpace(row.Fingerprint) == "" {
		return PlatformSecret{}, fmt.Errorf("%w: fingerprint is required", ports.ErrInvalidInput)
	}
	if row.ActiveVersion < 1 {
		row.ActiveVersion = 1
	}
	if strings.TrimSpace(row.Status) == "" {
		row.Status = SecretStatusActive
	}
	if strings.TrimSpace(row.Health) == "" {
		row.Health = SecretHealthOK
	}
	now := r.store.nowUTC()
	if row.CreatedAt.IsZero() {
		row.CreatedAt = now
	} else {
		row.CreatedAt = normalizeUTC(row.CreatedAt)
	}
	if row.UpdatedAt.IsZero() {
		row.UpdatedAt = now
	} else {
		row.UpdatedAt = normalizeUTC(row.UpdatedAt)
	}
	row.RotatedAt = normalizeUTCPtr(row.RotatedAt)
	row.RevokedAt = normalizeUTCPtr(row.RevokedAt)

	err := r.store.TxDB(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"name",
			"plane",
			"provider",
			"service",
			"secret_ref",
			"fingerprint",
			"active_version",
			"status",
			"health",
			"ciphertext",
			"dek_wrapped",
			"kms_key_version",
			"rotated_at",
			"revoked_at",
			"updated_by",
			"updated_at",
		}),
	}).Create(&row).Error
	if err != nil {
		return PlatformSecret{}, mapDBError(err)
	}
	return row, nil
}

// AppendVersion inserts an immutable version snapshot into `platform_secret_versions`.
func (r *PlatformSecretRepo) AppendVersion(ctx context.Context, v PlatformSecretVersion) (PlatformSecretVersion, error) {
	v.ID = strings.TrimSpace(v.ID)
	v.SecretID = strings.TrimSpace(v.SecretID)
	if v.ID == "" {
		v.ID = "psv_" + strings.ToLower(NewULID(r.store.clock))
	}
	if v.SecretID == "" || v.VersionNum < 1 {
		return PlatformSecretVersion{}, fmt.Errorf("%w: secret_id and positive version_num are required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(v.Status) == "" {
		v.Status = SecretVersionActive
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = r.store.nowUTC()
	} else {
		v.CreatedAt = normalizeUTC(v.CreatedAt)
	}
	v.RevokedAt = normalizeUTCPtr(v.RevokedAt)
	if err := r.store.TxDB(ctx).Create(&v).Error; err != nil {
		return PlatformSecretVersion{}, mapDBError(err)
	}
	return v, nil
}

// SupersedeActiveVersions transitions any currently active version rows for secretID to `superseded`.
func (r *PlatformSecretRepo) SupersedeActiveVersions(ctx context.Context, secretID string) error {
	secretID = strings.TrimSpace(secretID)
	if secretID == "" {
		return fmt.Errorf("%w: secret_id is required", ports.ErrInvalidInput)
	}
	err := r.store.TxDB(ctx).
		Model(&PlatformSecretVersion{}).
		Where("secret_id = ? AND status = ?", secretID, SecretVersionActive).
		Update("status", SecretVersionSuperseded).Error
	return mapDBError(err)
}

// RevokeAllVersions marks all non-revoked versions of secretID as revoked and
// scrubs their ciphertext and wrapped DEK bytes at rest.
func (r *PlatformSecretRepo) RevokeAllVersions(ctx context.Context, secretID, revokedBy string, at time.Time) error {
	secretID = strings.TrimSpace(secretID)
	if secretID == "" {
		return fmt.Errorf("%w: secret_id is required", ports.ErrInvalidInput)
	}
	at = normalizeUTC(at)
	err := r.store.TxDB(ctx).
		Model(&PlatformSecretVersion{}).
		Where("secret_id = ?", secretID).
		Updates(map[string]any{
			"status":      SecretVersionRevoked,
			"ciphertext":  nil,
			"dek_wrapped": nil,
			"revoked_at":  at,
			"revoked_by":  strings.TrimSpace(revokedBy),
		}).Error
	return mapDBError(err)
}

// ListVersions returns all versions of secretID ordered newest-first.
func (r *PlatformSecretRepo) ListVersions(ctx context.Context, secretID string) ([]PlatformSecretVersion, error) {
	secretID = strings.TrimSpace(secretID)
	if secretID == "" {
		return nil, fmt.Errorf("%w: secret_id is required", ports.ErrInvalidInput)
	}
	var rows []PlatformSecretVersion
	if err := r.store.TxDB(ctx).
		Where("secret_id = ?", secretID).
		Order("version_num DESC").
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// --- PlatformConfigRevisionRepo ---

// PlatformConfigRevisionRepo manages `platform_config_revisions` references
// (used by maintenance state transitions and downstream OTel/Bifrost supervisors).
type PlatformConfigRevisionRepo struct {
	store *Store
}

// GetLatest returns the highest revision row for component (`maintenance|otel|bifrost`).
func (r *PlatformConfigRevisionRepo) GetLatest(ctx context.Context, component string) (PlatformConfigRevision, error) {
	component = strings.TrimSpace(component)
	if component == "" {
		return PlatformConfigRevision{}, fmt.Errorf("%w: component is required", ports.ErrInvalidInput)
	}
	var row PlatformConfigRevision
	if err := r.store.TxDB(ctx).
		Where("component = ?", component).
		Order("revision DESC").
		First(&row).Error; err != nil {
		return PlatformConfigRevision{}, mapDBError(err)
	}
	return row, nil
}

// ListByComponent lists revisions for component ordered newest-first.
func (r *PlatformConfigRevisionRepo) ListByComponent(ctx context.Context, component string, limit int) ([]PlatformConfigRevision, error) {
	component = strings.TrimSpace(component)
	if component == "" {
		return nil, fmt.Errorf("%w: component is required", ports.ErrInvalidInput)
	}
	limit = clampLimit(limit)
	var rows []PlatformConfigRevision
	if err := r.store.TxDB(ctx).
		Where("component = ?", component).
		Order("revision DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// AppendNext atomically allocates revision = latest + 1 for component and inserts the row.
func (r *PlatformConfigRevisionRepo) AppendNext(ctx context.Context, rev PlatformConfigRevision) (PlatformConfigRevision, error) {
	rev.Component = strings.TrimSpace(rev.Component)
	if rev.Component == "" || strings.TrimSpace(rev.Digest) == "" {
		return PlatformConfigRevision{}, fmt.Errorf("%w: component and digest are required", ports.ErrInvalidInput)
	}
	var created PlatformConfigRevision
	err := r.store.InSerializedTx(ctx, advisoryLockConfig+rev.Component, func(txCtx context.Context) error {
		var maxRev int64
		if err := r.store.TxDB(txCtx).
			Model(&PlatformConfigRevision{}).
			Where("component = ?", rev.Component).
			Select("COALESCE(MAX(revision), 0)").
			Scan(&maxRev).Error; err != nil {
			return mapDBError(err)
		}
		now := r.store.nowUTC()
		if strings.TrimSpace(rev.ID) == "" {
			rev.ID = "pcr_" + strings.ToLower(NewULID(r.store.clock))
		}
		rev.Revision = maxRev + 1
		if strings.TrimSpace(rev.Status) == "" {
			rev.Status = "active"
		}
		if rev.Metadata == nil {
			rev.Metadata = JSONMap{}
		}
		if rev.CreatedAt.IsZero() {
			rev.CreatedAt = now
		} else {
			rev.CreatedAt = normalizeUTC(rev.CreatedAt)
		}
		if rev.AppliedAt != nil {
			rev.AppliedAt = normalizeUTCPtr(rev.AppliedAt)
		}
		if err := r.store.TxDB(txCtx).Create(&rev).Error; err != nil {
			return mapDBError(err)
		}
		created = rev
		return nil
	})
	if err != nil {
		return PlatformConfigRevision{}, err
	}
	return created, nil
}

// --- PlatformAdminAuditRepo (append-only, hash-chained) ---

// PlatformAdminAuditRepo provides strictly append-only, hash-chained persistence
// over `platform_admin_audit`. It intentionally exposes NO Update or Delete methods.
type PlatformAdminAuditRepo struct {
	store *Store
}

// Append writes a new immutable hash-chained audit row, linking to the previous
// tip hash inside a serialized transaction.
func (r *PlatformAdminAuditRepo) Append(ctx context.Context, ev PlatformAdminAudit) (PlatformAdminAudit, error) {
	ev.Actor = strings.TrimSpace(ev.Actor)
	ev.Action = strings.TrimSpace(ev.Action)
	ev.ResourceType = strings.TrimSpace(ev.ResourceType)
	ev.ResourceID = strings.TrimSpace(ev.ResourceID)
	ev.Outcome = strings.TrimSpace(ev.Outcome)
	if ev.Actor == "" || ev.Action == "" || ev.ResourceType == "" || ev.ResourceID == "" {
		return PlatformAdminAudit{}, fmt.Errorf("%w: actor, action, resource_type, and resource_id are required", ports.ErrInvalidInput)
	}
	if ev.Outcome == "" {
		ev.Outcome = "allow"
	}

	var stored PlatformAdminAudit
	err := r.store.InSerializedTx(ctx, advisoryLockAudit, func(txCtx context.Context) error {
		tx := r.store.TxDB(txCtx)

		prevHash := AuditGenesisHash
		var prev PlatformAdminAudit
		err := tx.Order("id DESC").Limit(1).First(&prev).Error
		hasPrev := err == nil
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return mapDBError(err)
		}
		if hasPrev && strings.TrimSpace(prev.Hash) != "" {
			prevHash = strings.TrimSpace(prev.Hash)
		}

		explicitID := strings.TrimSpace(ev.ID)
		if explicitID != "" {
			if hasPrev && explicitID <= strings.TrimSpace(prev.ID) {
				return fmt.Errorf("%w: audit id %q must be strictly greater than latest audit id %q", ports.ErrInvalidInput, explicitID, strings.TrimSpace(prev.ID))
			}
			ev.ID = explicitID
		} else {
			candidate := NewULID(r.store.clock)
			if hasPrev && candidate <= strings.TrimSpace(prev.ID) {
				candidate = nextMonotonicAuditID(strings.TrimSpace(prev.ID))
			}
			ev.ID = candidate
		}
		if ev.At.IsZero() {
			ev.At = r.store.nowUTC()
		} else {
			ev.At = normalizeUTC(ev.At)
		}
		if ev.Metadata == nil {
			ev.Metadata = JSONMap{}
		}
		ev.HashPrev = prevHash
		hash, err := ComputeAuditHash(ev)
		if err != nil {
			return err
		}
		ev.Hash = hash

		if err := tx.Create(&ev).Error; err != nil {
			return mapDBError(err)
		}
		stored = ev
		return nil
	})
	if err != nil {
		r.store.logOutcome(ctx, slog.LevelError, "audit_append_failed", slog.String("action", ev.Action))
		return PlatformAdminAudit{}, err
	}
	return stored, nil
}

// List returns audit rows ordered ascending by ID (chronological chain order).
func (r *PlatformAdminAuditRepo) List(ctx context.Context, limit int) ([]PlatformAdminAudit, error) {
	limit = clampLimit(limit)
	var rows []PlatformAdminAudit
	if err := r.store.TxDB(ctx).Order("id ASC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// AuditListFilter configures filtered, cursor-paginated queries over `platform_admin_audit` (`CR-030`).
type AuditListFilter struct {
	Actor        string
	Action       string
	ResourceType string
	Outcome      string
	Query        string
	Since        *time.Time
	Until        *time.Time
	Cursor       string
	Limit        int
}

// ListFiltered returns newest-first filtered audit rows from `platform_admin_audit`
// along with an opaque base64url pagination cursor when more rows exist.
func (r *PlatformAdminAuditRepo) ListFiltered(ctx context.Context, f AuditListFilter) ([]PlatformAdminAudit, string, error) {
	limit := clampLimit(f.Limit)
	q := r.store.TxDB(ctx).Model(&PlatformAdminAudit{})
	if v := strings.TrimSpace(f.Actor); v != "" {
		q = q.Where("actor = ?", v)
	}
	if v := strings.TrimSpace(f.Action); v != "" {
		q = q.Where("action = ?", v)
	}
	if v := strings.TrimSpace(f.ResourceType); v != "" {
		q = q.Where("LOWER(resource_type) = ?", strings.ToLower(v))
	}
	if v := strings.TrimSpace(f.Outcome); v != "" {
		q = q.Where("LOWER(outcome) = ?", strings.ToLower(v))
	}
	if f.Since != nil {
		q = q.Where("at >= ?", f.Since.UTC())
	}
	if f.Until != nil {
		q = q.Where("at <= ?", f.Until.UTC())
	}
	if v := strings.ToLower(strings.TrimSpace(f.Query)); v != "" {
		pat := "%" + v + "%"
		q = q.Where(
			"(LOWER(actor) LIKE ? OR LOWER(action) LIKE ? OR LOWER(resource_type) LIKE ? OR LOWER(resource_id) LIKE ? OR LOWER(COALESCE(reason, '')) LIKE ? OR LOWER(outcome) LIKE ?)",
			pat, pat, pat, pat, pat, pat,
		)
	}
	if strings.TrimSpace(f.Cursor) != "" {
		cid, err := decodeCursor(f.Cursor)
		if err != nil {
			return nil, "", err
		}
		q = q.Where("id < ?", cid)
	}

	var rows []PlatformAdminAudit
	if err := q.Order("id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, "", mapDBError(err)
	}
	nextCursor := ""
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(rows[limit-1].ID)
	}
	return rows, nextCursor, nil
}

// ListByResource returns audit rows for a specific `(resource_type, resource_id)` ordered newest-first.
func (r *PlatformAdminAuditRepo) ListByResource(ctx context.Context, resourceType, resourceID string, limit int) ([]PlatformAdminAudit, error) {
	limit = clampLimit(limit)
	var rows []PlatformAdminAudit
	if err := r.store.TxDB(ctx).
		Where("resource_type = ? AND resource_id = ?", strings.TrimSpace(resourceType), strings.TrimSpace(resourceID)).
		Order("id DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, mapDBError(err)
	}
	return rows, nil
}

// VerifyChain walks every row in `platform_admin_audit` in ascending ID order
// and verifies both `hash_prev` linkage and recomputed SHA-256 `hash`.
func (r *PlatformAdminAuditRepo) VerifyChain(ctx context.Context) (int, error) {
	var rows []PlatformAdminAudit
	if err := r.store.TxDB(ctx).Order("id ASC").Find(&rows).Error; err != nil {
		return 0, mapDBError(err)
	}
	expectedPrev := AuditGenesisHash
	for i, row := range rows {
		if strings.TrimSpace(row.HashPrev) != expectedPrev {
			return i, fmt.Errorf("%w: row %s hash_prev mismatch", ErrAuditChainBroken, row.ID)
		}
		got, err := ComputeAuditHash(row)
		if err != nil {
			return i, err
		}
		if got != strings.TrimSpace(row.Hash) {
			return i, fmt.Errorf("%w: row %s hash mismatch", ErrAuditChainBroken, row.ID)
		}
		expectedPrev = got
	}
	return len(rows), nil
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return ports.DefaultPageLimit
	}
	if limit > ports.MaxPageLimit {
		return ports.MaxPageLimit
	}
	return limit
}

func encodeCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(cursor string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor))
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("%w: invalid pagination cursor", ports.ErrInvalidInput)
	}
	return string(raw), nil
}
