// Package platform implements the CR-014 Platform Admin control-plane domain
// service (CAP-PLAT-ADMIN-STORE-API, D-075, D-076):
//
//   - Platform maintenance, drain, and cache state transitions with optimistic
//     CAS and `platform_config_revisions` tracking.
//   - Platform Admin grant lifecycle over the canonical `operator` Casbin role
//     in wildcard domain `*`, with serialized last-active-admin protection
//     (409 Conflict + committed immutable audit refusal row).
//   - Platform-managed secret metadata, version history, rotation, revocation,
//     and KMS envelope encryption strictly isolated from tenant/user BYOK
//     `credentials` (`plane == "platform_managed"`, dedicated platform AAD).
//   - Immutable hash-chained audit recording BEFORE every admin side effect and
//     on every refusal.
//
// This package contains zero role-name branch checks (`if role == ...`); all
// HTTP authorization is enforced by `internal/authz/enforcer`.
package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-PLAT-ADMIN-STORE-API.
	LogEvent = "cap.cap_plat_admin_service"

	serviceName = "platform-admin-service"

	// PlatformVaultAADScope binds KMS DEK-wrap and AES-256-GCM payload AAD
	// strictly to the platform-managed secret plane so ciphertext can never be
	// transplanted between tenant `credentials` (ULID account_id) and
	// `platform_secrets`.
	PlatformVaultAADScope = "platform_managed"

	maxReasonLen    = 500
	maxNoteLen      = 500
	maxRoleLabelLen = 128
	maxNameLen      = 128
	maxProviderLen  = 128
	maxServiceLen   = 128
	maxSecretRefLen = 512
	maxDisplayLen   = 256
	maxSecretValLen = 64 * 1024

	advisoryLockAdmins = "hugo:platform_admin:admins"
	advisoryLockMaint  = "hugo:platform_admin:maintenance"
	advisoryLockSecret = "hugo:platform_admin:secrets"
)

var (
	secretNameRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./:-]{0,127}$`)
	providerTokenRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,127}$`)
	secretRefRe     = regexp.MustCompile(`^(gsm|env|vault|k8s|adc):/{0,2}[A-Za-z0-9][A-Za-z0-9_./:@-]{0,500}$`)
)

// Domain sentinel errors mapped cleanly to RFC 9457 Problem responses by HTTP handlers.
var (
	ErrLastActiveAdmin     = errors.New("platform: cannot remove or revoke the last active platform admin")
	ErrAlreadyActive       = errors.New("platform: platform admin is already active")
	ErrAlreadyRevoked      = errors.New("platform: resource is already revoked")
	ErrVersionConflict     = errors.New("platform: maintenance version conflict")
	ErrKMSUnavailable      = errors.New("platform: kms envelope cipher unavailable")
	ErrCrossPlaneRefused   = errors.New("platform: tenant/byok credentials are forbidden on platform secret plane")
	ErrUserIDEmailMismatch = errors.New("platform: user_id does not match user email")

	// errTxRollbackConflict is an unexported rollback sentinel returned from
	// InSerializedTx closures when a 409 conflict is detected so any provisional
	// in-tx writes (e.g. users provisioning) roll back cleanly before recording
	// the refusal audit row.
	errTxRollbackConflict = errors.New("platform: rollback tx on conflict")
)

// ValidationField captures one RFC 6901 JSON pointer validation failure.
type ValidationField struct {
	Pointer string
	Message string
}

// ValidationError carries structured 422 validation failures.
type ValidationError struct {
	Fields []ValidationField
}

func (e *ValidationError) Error() string {
	if e == nil || len(e.Fields) == 0 {
		return "validation failed"
	}
	return fmt.Sprintf("validation failed at %s: %s", e.Fields[0].Pointer, e.Fields[0].Message)
}

// GrantSyncer synchronizes canonical `operator` Casbin bindings (`g, user:<id>, role:operator, *`)
// and user records when Platform Admins are created/promoted or removed.
type GrantSyncer interface {
	EnsurePlatformAdminUser(ctx context.Context, email, displayName, requestedUserID string) (userID string, err error)
	GrantPlatformOperator(ctx context.Context, userID string) error
	RevokePlatformOperator(ctx context.Context, userID string) error
	NotifyPolicyChanged(ctx context.Context)
}

// MirrorAuditFunc optionally mirrors platform admin audit records into the
// shared `audit_events` chain alongside `platform_admin_audit`.
type MirrorAuditFunc func(ctx context.Context, ev platformadmin.PlatformAdminAudit) error

// Config configures the Platform Admin domain Service.
type Config struct {
	Store           *platformadmin.Store
	Cipher          *vault.EnvelopeCipher
	Secrets         ports.Secrets
	SecretIDs       map[string]string
	GrantSyncer     GrantSyncer
	MirrorAudit     MirrorAuditFunc
	OnSecretMutated func(ctx context.Context, secret platformadmin.PlatformSecret)
	Clock           ports.Clock
	Logger          *slog.Logger
}

// Service implements Platform Admin maintenance, admin lifecycle, KMS-backed
// platform secrets, config revision tracking, and immutable pre-mutation audit.
type Service struct {
	store       *platformadmin.Store
	cipher      *vault.EnvelopeCipher
	secrets     ports.Secrets
	secretIDs   map[string]string
	grantSyncer GrantSyncer
	mirrorAudit MirrorAuditFunc
	clock       ports.Clock
	logger      *slog.Logger

	hookMu          sync.RWMutex
	onSecretMutated func(ctx context.Context, secret platformadmin.PlatformSecret)
}

// NewService constructs a Platform Admin Service.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: platformadmin store is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	secretIDs := make(map[string]string, len(cfg.SecretIDs))
	for k, v := range cfg.SecretIDs {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" && v != "" {
			secretIDs[k] = v
		}
	}
	return &Service{
		store:           cfg.Store,
		cipher:          cfg.Cipher,
		secrets:         cfg.Secrets,
		secretIDs:       secretIDs,
		grantSyncer:     cfg.GrantSyncer,
		mirrorAudit:     cfg.MirrorAudit,
		onSecretMutated: cfg.OnSecretMutated,
		clock:           clk,
		logger:          logger,
	}, nil
}

// SetOnSecretMutated registers an optional post-commit callback invoked with
// non-secret metadata whenever a platform secret is created, rotated, or revoked.
func (s *Service) SetOnSecretMutated(fn func(ctx context.Context, secret platformadmin.PlatformSecret)) {
	if s == nil {
		return
	}
	s.hookMu.Lock()
	s.onSecretMutated = fn
	s.hookMu.Unlock()
}

func (s *Service) notifySecretMutated(ctx context.Context, secret platformadmin.PlatformSecret) {
	if s == nil {
		return
	}
	s.hookMu.RLock()
	fn := s.onSecretMutated
	s.hookMu.RUnlock()
	if fn != nil {
		fn(ctx, stripSecretMaterial(secret))
	}
}

// Store returns the backing platformadmin Store.
func (s *Service) Store() *platformadmin.Store { return s.store }

// --- Maintenance ---

// MaintenanceResult bundles persisted maintenance state with its audit ID.
type MaintenanceResult struct {
	State   platformadmin.PlatformMaintenance
	AuditID string
}

// UpdateMaintenanceInput describes a requested maintenance state transition.
type UpdateMaintenanceInput struct {
	Actor           string
	MaintenanceMode *bool
	DrainAction     string
	DrainState      string
	CacheAction     string
	CacheState      string
	FleetHealth     string
	Reason          string
	ExpectedVersion *int64
}

// GetMaintenance returns the current platform maintenance state, synthesizing
// the safe default view (`maintenance_mode: false`, `drain_state: idle`,
// `cache_state: warm`) if no row has been seeded yet.
func (s *Service) GetMaintenance(ctx context.Context) (platformadmin.PlatformMaintenance, error) {
	row, err := s.store.Maintenance().GetDefault(ctx)
	if errors.Is(err, ports.ErrNotFound) {
		return platformadmin.PlatformMaintenance{
			ID:              platformadmin.DefaultMaintenanceID,
			MaintenanceMode: false,
			DrainState:      platformadmin.DrainStateIdle,
			CacheState:      platformadmin.CacheStateWarm,
			FleetVersion:    buildinfo.FullVersion(),
			FleetHealth:     platformadmin.FleetHealthOK,
			UpdatedBy:       "system",
			UpdatedAt:       s.nowUTC(),
			Version:         1,
		}, nil
	}
	if err != nil {
		return platformadmin.PlatformMaintenance{}, err
	}
	if strings.TrimSpace(row.FleetVersion) == "" || row.FleetVersion == "0.1.0.0.dev" {
		if liveVer := buildinfo.FullVersion(); liveVer != "" {
			row.FleetVersion = liveVer
		}
	}
	return row, nil
}

// UpdateMaintenance validates and persists a platform maintenance transition,
// writing an immutable audit row BEFORE mutating state and recording a new
// `maintenance` entry in `platform_config_revisions`.
func (s *Service) UpdateMaintenance(ctx context.Context, in UpdateMaintenanceInput) (MaintenanceResult, error) {
	actor := sanitizeActor(in.Actor)
	var vfields []ValidationField

	if len(in.Reason) > maxReasonLen {
		vfields = append(vfields, ValidationField{Pointer: "/reason", Message: fmt.Sprintf("must be <= %d characters", maxReasonLen)})
	}

	nextDrain, drainOK := resolveDrainState(in.DrainAction, in.DrainState)
	if !drainOK {
		if strings.TrimSpace(in.DrainAction) != "" {
			vfields = append(vfields, ValidationField{Pointer: "/drain_action", Message: "must be one of start, stop, reset, complete"})
		} else {
			vfields = append(vfields, ValidationField{Pointer: "/drain_state", Message: "must be one of idle, draining, drained"})
		}
	}
	nextCache, cacheOK := resolveCacheState(in.CacheAction, in.CacheState)
	if !cacheOK {
		if strings.TrimSpace(in.CacheAction) != "" {
			vfields = append(vfields, ValidationField{Pointer: "/cache_action", Message: "must be one of reconcile, warm, invalidate"})
		} else {
			vfields = append(vfields, ValidationField{Pointer: "/cache_state", Message: "must be one of warm, reconciling, cold"})
		}
	}
	nextHealth := strings.ToLower(strings.TrimSpace(in.FleetHealth))
	if nextHealth != "" && nextHealth != platformadmin.FleetHealthOK && nextHealth != platformadmin.FleetHealthDegraded && nextHealth != platformadmin.FleetHealthMaintenance {
		vfields = append(vfields, ValidationField{Pointer: "/fleet_health", Message: "must be one of ok, degraded, maintenance"})
	}
	if len(vfields) > 0 {
		return MaintenanceResult{}, &ValidationError{Fields: vfields}
	}

	var result MaintenanceResult
	var versionConflict bool
	var currentVersion int64

	err := s.store.InSerializedTx(ctx, advisoryLockMaint, func(txCtx context.Context) error {
		cur, err := s.store.Maintenance().GetDefault(txCtx)
		if errors.Is(err, ports.ErrNotFound) {
			cur = platformadmin.PlatformMaintenance{
				ID:              platformadmin.DefaultMaintenanceID,
				MaintenanceMode: false,
				DrainState:      platformadmin.DrainStateIdle,
				CacheState:      platformadmin.CacheStateWarm,
				FleetVersion:    buildinfo.FullVersion(),
				FleetHealth:     platformadmin.FleetHealthOK,
				UpdatedBy:       "system",
				UpdatedAt:       s.nowUTC(),
				Version:         1,
			}
		} else if err != nil {
			return err
		}

		currentVersion = cur.Version
		if in.ExpectedVersion != nil && *in.ExpectedVersion != cur.Version {
			versionConflict = true
			return nil
		}

		next := cur
		if in.MaintenanceMode != nil {
			next.MaintenanceMode = *in.MaintenanceMode
		}
		if nextDrain != "" {
			next.DrainState = nextDrain
		}
		if nextCache != "" {
			next.CacheState = nextCache
		}
		if nextHealth != "" {
			next.FleetHealth = nextHealth
		} else if next.MaintenanceMode {
			next.FleetHealth = platformadmin.FleetHealthMaintenance
		} else if next.FleetHealth == platformadmin.FleetHealthMaintenance {
			next.FleetHealth = platformadmin.FleetHealthOK
		}
		if strings.TrimSpace(in.Reason) != "" {
			next.Reason = strings.TrimSpace(in.Reason)
		}
		next.FleetVersion = buildinfo.FullVersion()
		next.UpdatedBy = actor
		next.UpdatedAt = s.nowUTC()
		next.Version = cur.Version + 1

		// Audit BEFORE side effect (fail-closed).
		auditRow, err := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.maintenance.put",
			ResourceType: "platform_maintenance",
			ResourceID:   platformadmin.DefaultMaintenanceID,
			Outcome:      "allow",
			Reason:       next.Reason,
			Metadata: platformadmin.JSONMap{
				"maintenance_mode": next.MaintenanceMode,
				"drain_state":      next.DrainState,
				"cache_state":      next.CacheState,
				"fleet_health":     next.FleetHealth,
				"version":          next.Version,
			},
		})
		if err != nil {
			return err
		}

		persisted, err := s.store.Maintenance().Upsert(txCtx, next)
		if err != nil {
			return err
		}

		digest := sha256HexJSON(map[string]any{
			"maintenance_mode": persisted.MaintenanceMode,
			"drain_state":      persisted.DrainState,
			"cache_state":      persisted.CacheState,
			"fleet_health":     persisted.FleetHealth,
			"version":          persisted.Version,
		})
		appliedAt := persisted.UpdatedAt
		if _, err := s.store.ConfigRevisions().AppendNext(txCtx, platformadmin.PlatformConfigRevision{
			Component: platformadmin.ConfigComponentMaintenance,
			Digest:    "sha256:" + digest[:16],
			Summary:   fmt.Sprintf("maintenance_mode=%v drain=%s cache=%s", persisted.MaintenanceMode, persisted.DrainState, persisted.CacheState),
			Status:    "active",
			Metadata: platformadmin.JSONMap{
				"maintenance_mode": persisted.MaintenanceMode,
				"drain_state":      persisted.DrainState,
				"cache_state":      persisted.CacheState,
				"audit_id":         auditRow.ID,
			},
			CreatedBy: actor,
			CreatedAt: persisted.UpdatedAt,
			AppliedAt: &appliedAt,
		}); err != nil {
			return err
		}

		result = MaintenanceResult{State: persisted, AuditID: auditRow.ID}
		return nil
	})
	if err != nil {
		return MaintenanceResult{}, err
	}
	if versionConflict {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.maintenance.put", "platform_maintenance", platformadmin.DefaultMaintenanceID, "version_conflict", platformadmin.JSONMap{
			"current_version":  currentVersion,
			"expected_version": *in.ExpectedVersion,
		})
		return MaintenanceResult{}, fmt.Errorf("%w: expected version %d, current version %d", ErrVersionConflict, *in.ExpectedVersion, currentVersion)
	}
	s.logOutcome(ctx, slog.LevelInfo, "maintenance_updated",
		slog.Bool("maintenance_mode", result.State.MaintenanceMode),
		slog.String("drain_state", result.State.DrainState),
		slog.String("cache_state", result.State.CacheState),
	)
	return result, nil
}

// --- Platform Admins ---

// AdminView wraps a PlatformAdmin row with computed last-active protection metadata.
type AdminView struct {
	Admin             platformadmin.PlatformAdmin
	IsLastActiveAdmin bool
	AuditID           string
}

// AdminListResult represents a paginated list of Platform Admins.
type AdminListResult struct {
	Items       []AdminView
	ActiveCount int64
	NextCursor  string
}

// ListAdmins returns Platform Admin records with dynamically computed
// `IsLastActiveAdmin` flags (evaluated per distinct active user_id).
func (s *Service) ListAdmins(ctx context.Context, filter platformadmin.PlatformAdminListFilter) (AdminListResult, error) {
	activeCount, err := s.store.Admins().CountActive(ctx)
	if err != nil {
		return AdminListResult{}, err
	}
	page, err := s.store.Admins().List(ctx, filter)
	if err != nil {
		return AdminListResult{}, err
	}
	items := make([]AdminView, 0, len(page.Items))
	for _, row := range page.Items {
		isLast := false
		if row.Status == platformadmin.AdminStatusActive && strings.TrimSpace(row.UserID) != "" && activeCount == 1 {
			otherForUser, cErr := s.store.Admins().CountActiveByUserID(ctx, row.UserID, row.ID)
			if cErr != nil {
				return AdminListResult{}, cErr
			}
			isLast = otherForUser == 0
		}
		items = append(items, AdminView{
			Admin:             row,
			IsLastActiveAdmin: isLast,
		})
	}
	return AdminListResult{
		Items:       items,
		ActiveCount: activeCount,
		NextCursor:  page.NextCursor,
	}, nil
}

// CreateAdminInput describes a create/promote Platform Admin request.
type CreateAdminInput struct {
	Actor       string
	Email       string
	UserID      string
	DisplayName string
	Mode        string
	RoleLabel   string
	Note        string
	Reason      string
}

// CreateOrPromoteAdmin creates or promotes a Platform Admin over the canonical
// `operator` Casbin grant in domain `*`, writing an immutable audit row BEFORE
// applying the grant.
func (s *Service) CreateOrPromoteAdmin(ctx context.Context, in CreateAdminInput) (AdminView, error) {
	actor := sanitizeActor(in.Actor)
	email := strings.ToLower(strings.TrimSpace(in.Email))
	var vfields []ValidationField

	if email == "" {
		vfields = append(vfields, ValidationField{Pointer: "/email", Message: "is required"})
	} else if parsed, err := mail.ParseAddress(email); err != nil || strings.ToLower(parsed.Address) != email || !strings.Contains(email, "@") {
		vfields = append(vfields, ValidationField{Pointer: "/email", Message: "must be a valid email address"})
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "promote"
	}
	if mode != "promote" && mode != "create" {
		vfields = append(vfields, ValidationField{Pointer: "/mode", Message: "must be create or promote"})
	}
	if len(in.RoleLabel) > maxRoleLabelLen {
		vfields = append(vfields, ValidationField{Pointer: "/role_label", Message: fmt.Sprintf("must be <= %d characters", maxRoleLabelLen)})
	}
	if len(in.Note) > maxNoteLen {
		vfields = append(vfields, ValidationField{Pointer: "/note", Message: fmt.Sprintf("must be <= %d characters", maxNoteLen)})
	}
	if len(in.Reason) > maxReasonLen {
		vfields = append(vfields, ValidationField{Pointer: "/reason", Message: fmt.Sprintf("must be <= %d characters", maxReasonLen)})
	}
	if len(in.DisplayName) > maxDisplayLen {
		vfields = append(vfields, ValidationField{Pointer: "/display_name", Message: fmt.Sprintf("must be <= %d characters", maxDisplayLen)})
	}
	if len(vfields) > 0 {
		return AdminView{}, &ValidationError{Fields: vfields}
	}

	roleLabel := strings.TrimSpace(in.RoleLabel)
	if roleLabel == "" {
		roleLabel = "Platform Admin"
	}

	var out AdminView
	var conflictExistingID string
	mismatchTargetID := "platform_admin"

	err := s.store.InSerializedTx(ctx, advisoryLockAdmins, func(txCtx context.Context) error {
		existing, err := s.store.Admins().GetByEmail(txCtx, email)
		existed := err == nil
		if err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
		if existed && existing.Status == platformadmin.AdminStatusActive {
			conflictExistingID = existing.ID
			return errTxRollbackConflict
		}

		now := s.nowUTC()
		adminID := "plat-admin-" + strings.ToLower(platformadmin.NewULID(s.clock))
		createdAt := now
		createdBy := actor
		aliasOf := ""
		if existed {
			adminID = existing.ID
			mismatchTargetID = existing.ID
			createdAt = existing.CreatedAt
			createdBy = existing.CreatedBy
			aliasOf = existing.AliasOf
		}

		userID := strings.TrimSpace(in.UserID)
		if existed {
			existingUID := strings.TrimSpace(existing.UserID)
			if userID == "" {
				userID = existingUID
			} else if existingUID != "" && userID != existingUID {
				return fmt.Errorf("%w: requested user_id does not match existing platform admin record", ErrUserIDEmailMismatch)
			}
		}
		// Check distinct active user_id BEFORE provisioning any user row so a
		// conflicting caller-supplied user_id never hits a users PK duplicate or
		// commits a partial users row.
		if userID != "" {
			if activeOwner, uErr := s.store.Admins().GetActiveByUserID(txCtx, userID); uErr == nil && activeOwner.ID != adminID {
				conflictExistingID = activeOwner.ID
				return errTxRollbackConflict
			} else if uErr != nil && !errors.Is(uErr, ports.ErrNotFound) {
				return uErr
			}
		}

		if s.grantSyncer != nil {
			resolvedUID, err := s.grantSyncer.EnsurePlatformAdminUser(txCtx, email, strings.TrimSpace(in.DisplayName), userID)
			if err != nil {
				return err
			}
			if userID != "" && strings.TrimSpace(resolvedUID) != userID {
				return fmt.Errorf("%w: resolved user_id does not match requested user_id", ErrUserIDEmailMismatch)
			}
			userID = resolvedUID
		}
		if userID == "" {
			userID = platformadmin.NewULID(s.clock)
		}

		// Re-check distinct active user_id after EnsurePlatformAdminUser; on
		// conflict return errTxRollbackConflict so any newly provisioned users
		// row is rolled back cleanly.
		if activeOwner, uErr := s.store.Admins().GetActiveByUserID(txCtx, userID); uErr == nil && activeOwner.ID != adminID {
			conflictExistingID = activeOwner.ID
			return errTxRollbackConflict
		} else if uErr != nil && !errors.Is(uErr, ports.ErrNotFound) {
			return uErr
		}

		// Audit BEFORE side effect (fail-closed).
		auditRow, err := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.admin.create",
			ResourceType: "platform_admin",
			ResourceID:   adminID,
			Outcome:      "allow",
			Reason:       strings.TrimSpace(in.Reason),
			Metadata: platformadmin.JSONMap{
				"mode":           mode,
				"user_id":        userID,
				"canonical_role": platformadmin.CanonicalPlatformRole,
				"reactivated":    existed,
			},
		})
		if err != nil {
			return err
		}

		lastActive := now
		rec := platformadmin.PlatformAdmin{
			ID:            adminID,
			UserID:        userID,
			Email:         email,
			CanonicalRole: platformadmin.CanonicalPlatformRole,
			RoleLabel:     roleLabel,
			AliasOf:       aliasOf,
			Status:        platformadmin.AdminStatusActive,
			Note:          strings.TrimSpace(in.Note),
			LastActiveAt:  &lastActive,
			CreatedBy:     createdBy,
			CreatedAt:     createdAt,
			UpdatedBy:     actor,
			UpdatedAt:     now,
			RevokedAt:     nil,
			RevokedBy:     nil,
		}
		saved, err := s.store.Admins().Upsert(txCtx, rec)
		if err != nil {
			return err
		}
		if s.grantSyncer != nil {
			if err := s.grantSyncer.GrantPlatformOperator(txCtx, saved.UserID); err != nil {
				return err
			}
		}
		activeCount, err := s.store.Admins().CountActive(txCtx)
		if err != nil {
			return err
		}
		out = AdminView{
			Admin:             saved,
			IsLastActiveAdmin: saved.Status == platformadmin.AdminStatusActive && activeCount == 1,
			AuditID:           auditRow.ID,
		}
		return nil
	})
	if errors.Is(err, errTxRollbackConflict) {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.admin.create", "platform_admin", conflictExistingID, "already_active", platformadmin.JSONMap{
			"mode": mode,
		})
		return AdminView{}, fmt.Errorf("%w: admin %s is already active", ErrAlreadyActive, conflictExistingID)
	}
	if errors.Is(err, ErrUserIDEmailMismatch) {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.admin.create", "platform_admin", mismatchTargetID, "user_id_email_mismatch", platformadmin.JSONMap{
			"mode": mode,
		})
		return AdminView{}, err
	}
	var valErr *ValidationError
	if errors.As(err, &valErr) {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.admin.create", "platform_admin", mismatchTargetID, "invalid_user_id", platformadmin.JSONMap{
			"mode": mode,
		})
		return AdminView{}, err
	}
	if err != nil {
		return AdminView{}, err
	}
	if s.grantSyncer != nil {
		s.grantSyncer.NotifyPolicyChanged(ctx)
	}
	s.logOutcome(ctx, slog.LevelInfo, "platform_admin_created", slog.String("admin_id", out.Admin.ID))
	return out, nil
}

// UpdateAdminInput describes a PATCH /api/v1/platform/admins/{adminId} mutation.
type UpdateAdminInput struct {
	Actor     string
	AdminID   string
	Note      *string
	RoleLabel *string
	Status    *string
	Reason    string
}

// UpdateAdmin updates Platform Admin metadata, recording an immutable audit row
// BEFORE mutation and enforcing last-active-admin protection if status is set to
// `revoked`.
func (s *Service) UpdateAdmin(ctx context.Context, in UpdateAdminInput) (AdminView, error) {
	actor := sanitizeActor(in.Actor)
	adminID := strings.TrimSpace(in.AdminID)
	var vfields []ValidationField

	if adminID == "" {
		vfields = append(vfields, ValidationField{Pointer: "/adminId", Message: "is required"})
	}
	if in.Note != nil && len(*in.Note) > maxNoteLen {
		vfields = append(vfields, ValidationField{Pointer: "/note", Message: fmt.Sprintf("must be <= %d characters", maxNoteLen)})
	}
	if in.RoleLabel != nil && len(*in.RoleLabel) > maxRoleLabelLen {
		vfields = append(vfields, ValidationField{Pointer: "/role_label", Message: fmt.Sprintf("must be <= %d characters", maxRoleLabelLen)})
	}
	if in.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*in.Status))
		if st != platformadmin.AdminStatusActive && st != platformadmin.AdminStatusRevoked {
			vfields = append(vfields, ValidationField{Pointer: "/status", Message: "must be active or revoked"})
		}
	}
	if len(in.Reason) > maxReasonLen {
		vfields = append(vfields, ValidationField{Pointer: "/reason", Message: fmt.Sprintf("must be <= %d characters", maxReasonLen)})
	}
	if in.Note == nil && in.RoleLabel == nil && in.Status == nil {
		vfields = append(vfields, ValidationField{Pointer: "/", Message: "at least one updatable field (note, role_label, status) is required"})
	}
	if len(vfields) > 0 {
		return AdminView{}, &ValidationError{Fields: vfields}
	}

	var out AdminView
	var blockedLastAdmin bool
	var conflictExistingID string
	var grantChanged bool
	var desiredStatusForAudit string
	if in.Status != nil {
		desiredStatusForAudit = strings.ToLower(strings.TrimSpace(*in.Status))
	}

	err := s.store.InSerializedTx(ctx, advisoryLockAdmins, func(txCtx context.Context) error {
		cur, err := s.store.Admins().Get(txCtx, adminID)
		if err != nil {
			return err
		}

		next := cur
		now := s.nowUTC()
		var revokeOperatorGrant bool
		var grantOperatorGrant bool

		if in.Note != nil {
			next.Note = strings.TrimSpace(*in.Note)
		}
		if in.RoleLabel != nil && strings.TrimSpace(*in.RoleLabel) != "" {
			next.RoleLabel = strings.TrimSpace(*in.RoleLabel)
		}
		if in.Status != nil {
			desired := strings.ToLower(strings.TrimSpace(*in.Status))
			if desired == platformadmin.AdminStatusRevoked && cur.Status == platformadmin.AdminStatusActive {
				otherForSameUser, err := s.store.Admins().CountActiveByUserID(txCtx, cur.UserID, cur.ID)
				if err != nil {
					return err
				}
				otherActiveUsers, err := s.store.Admins().CountActiveOtherUsers(txCtx, cur.UserID)
				if err != nil {
					return err
				}
				if otherForSameUser == 0 && otherActiveUsers == 0 {
					// Record immutable refusal audit INSIDE committed tx (no state mutation).
					if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
						Actor:        sanitizeRefusalActor(actor),
						Action:       "platform.admin.update",
						ResourceType: "platform_admin",
						ResourceID:   cur.ID,
						Outcome:      "deny",
						Reason:       "last_active_platform_admin",
						Metadata: platformadmin.JSONMap{
							"active_count":   otherActiveUsers + 1,
							"desired_status": desired,
						},
					}); auditErr != nil {
						return auditErr
					}
					blockedLastAdmin = true
					return nil
				}
				next.Status = platformadmin.AdminStatusRevoked
				next.RoleLabel = platformadmin.AdminStatusRevoked
				next.RevokedAt = &now
				revBy := actor
				next.RevokedBy = &revBy
				if strings.TrimSpace(cur.UserID) != "" && otherForSameUser == 0 {
					revokeOperatorGrant = true
					grantChanged = true
				}
			} else if desired == platformadmin.AdminStatusActive && cur.Status == platformadmin.AdminStatusRevoked {
				userID := strings.TrimSpace(next.UserID)
				if userID != "" {
					if activeOwner, uErr := s.store.Admins().GetActiveByUserID(txCtx, userID); uErr == nil && activeOwner.ID != cur.ID {
						conflictExistingID = activeOwner.ID
						return errTxRollbackConflict
					} else if uErr != nil && !errors.Is(uErr, ports.ErrNotFound) {
						return uErr
					}
				}
				if s.grantSyncer != nil {
					resolvedUID, uErr := s.grantSyncer.EnsurePlatformAdminUser(txCtx, next.Email, "", userID)
					if uErr != nil {
						return uErr
					}
					if userID != "" && strings.TrimSpace(resolvedUID) != userID {
						return fmt.Errorf("%w: resolved user_id does not match platform admin user_id", ErrUserIDEmailMismatch)
					}
					userID = resolvedUID
				}
				if userID == "" {
					userID = platformadmin.NewULID(s.clock)
				}
				if activeOwner, uErr := s.store.Admins().GetActiveByUserID(txCtx, userID); uErr == nil && activeOwner.ID != cur.ID {
					conflictExistingID = activeOwner.ID
					return errTxRollbackConflict
				} else if uErr != nil && !errors.Is(uErr, ports.ErrNotFound) {
					return uErr
				}
				next.UserID = userID
				next.Status = platformadmin.AdminStatusActive
				if next.RoleLabel == platformadmin.AdminStatusRevoked || strings.TrimSpace(next.RoleLabel) == "" {
					next.RoleLabel = "Platform Admin"
				}
				next.RevokedAt = nil
				next.RevokedBy = nil
				grantOperatorGrant = true
				grantChanged = true
			}
		}
		if next.Status == platformadmin.AdminStatusActive {
			if strings.TrimSpace(next.UserID) == "" {
				userID := ""
				if s.grantSyncer != nil {
					resolvedUID, uErr := s.grantSyncer.EnsurePlatformAdminUser(txCtx, next.Email, "", "")
					if uErr != nil {
						return uErr
					}
					userID = resolvedUID
				}
				if userID == "" {
					userID = platformadmin.NewULID(s.clock)
				}
				if activeOwner, uErr := s.store.Admins().GetActiveByUserID(txCtx, userID); uErr == nil && activeOwner.ID != cur.ID {
					conflictExistingID = activeOwner.ID
					return errTxRollbackConflict
				} else if uErr != nil && !errors.Is(uErr, ports.ErrNotFound) {
					return uErr
				}
				next.UserID = userID
				grantOperatorGrant = true
				grantChanged = true
			} else if !grantOperatorGrant && s.grantSyncer != nil {
				// Verify stored user_id still matches the email in `users` and
				// never silently mints/substitutes a different user_id than
				// platform_admins.user_id.
				resolvedUID, uErr := s.grantSyncer.EnsurePlatformAdminUser(txCtx, next.Email, "", next.UserID)
				if uErr != nil {
					return uErr
				}
				if strings.TrimSpace(resolvedUID) != strings.TrimSpace(next.UserID) {
					return fmt.Errorf("%w: resolved user_id does not match platform admin user_id", ErrUserIDEmailMismatch)
				}
			}
		}
		next.UpdatedBy = actor
		next.UpdatedAt = now

		// Audit BEFORE side effect (fail-closed).
		auditRow, err := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.admin.update",
			ResourceType: "platform_admin",
			ResourceID:   cur.ID,
			Outcome:      "allow",
			Reason:       strings.TrimSpace(in.Reason),
			Metadata: platformadmin.JSONMap{
				"status":     next.Status,
				"role_label": next.RoleLabel,
				"user_id":    next.UserID,
			},
		})
		if err != nil {
			return err
		}

		saved, err := s.store.Admins().Upsert(txCtx, next)
		if err != nil {
			return err
		}
		if s.grantSyncer != nil && strings.TrimSpace(saved.UserID) != "" {
			if revokeOperatorGrant {
				if err := s.grantSyncer.RevokePlatformOperator(txCtx, saved.UserID); err != nil {
					return err
				}
			} else if grantOperatorGrant {
				if err := s.grantSyncer.GrantPlatformOperator(txCtx, saved.UserID); err != nil {
					return err
				}
			}
		}
		activeCount, err := s.store.Admins().CountActive(txCtx)
		if err != nil {
			return err
		}
		isLast := false
		if saved.Status == platformadmin.AdminStatusActive && strings.TrimSpace(saved.UserID) != "" && activeCount == 1 {
			otherForUser, cErr := s.store.Admins().CountActiveByUserID(txCtx, saved.UserID, saved.ID)
			if cErr != nil {
				return cErr
			}
			isLast = otherForUser == 0
		}
		out = AdminView{
			Admin:             saved,
			IsLastActiveAdmin: isLast,
			AuditID:           auditRow.ID,
		}
		return nil
	})
	if errors.Is(err, errTxRollbackConflict) {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.admin.update", "platform_admin", adminID, "already_active", platformadmin.JSONMap{
			"conflicting_admin_id": conflictExistingID,
		})
		return AdminView{}, fmt.Errorf("%w: user is already an active platform admin (%s)", ErrAlreadyActive, conflictExistingID)
	}
	if errors.Is(err, ErrUserIDEmailMismatch) {
		meta := platformadmin.JSONMap{}
		if desiredStatusForAudit != "" {
			meta["desired_status"] = desiredStatusForAudit
		}
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.admin.update", "platform_admin", adminID, "user_id_email_mismatch", meta)
		return AdminView{}, err
	}
	var valErr *ValidationError
	if errors.As(err, &valErr) {
		meta := platformadmin.JSONMap{}
		if desiredStatusForAudit != "" {
			meta["desired_status"] = desiredStatusForAudit
		}
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.admin.update", "platform_admin", adminID, "invalid_user_id", meta)
		return AdminView{}, err
	}
	if err != nil {
		return AdminView{}, err
	}
	if blockedLastAdmin {
		s.logOutcome(ctx, slog.LevelWarn, "last_active_admin_refused", slog.String("admin_id", adminID))
		return AdminView{}, ErrLastActiveAdmin
	}
	if grantChanged && s.grantSyncer != nil {
		s.grantSyncer.NotifyPolicyChanged(ctx)
	}
	s.logOutcome(ctx, slog.LevelInfo, "platform_admin_updated", slog.String("admin_id", out.Admin.ID))
	return out, nil
}

// RemoveAdmin revokes a Platform Admin and its canonical Casbin `operator`
// binding in domain `*`.
//
// AC1 invariant: if `adminID` is the last active Platform Admin, RemoveAdmin
// commits an immutable refusal audit row (`outcome: "deny"`,
// `reason: "last_active_platform_admin"`) without modifying `platform_admins`
// or `casbin_rule`, and returns ErrLastActiveAdmin (409 Conflict).
func (s *Service) RemoveAdmin(ctx context.Context, actor, adminID, reason string) (AdminView, error) {
	actor = sanitizeActor(actor)
	adminID = strings.TrimSpace(adminID)
	if adminID == "" {
		return AdminView{}, &ValidationError{Fields: []ValidationField{{Pointer: "/adminId", Message: "is required"}}}
	}

	var out AdminView
	var blockedLastAdmin bool
	var alreadyRevoked bool
	var grantRevoked bool

	err := s.store.InSerializedTx(ctx, advisoryLockAdmins, func(txCtx context.Context) error {
		cur, err := s.store.Admins().Get(txCtx, adminID)
		if err != nil {
			return err
		}
		if cur.Status == platformadmin.AdminStatusRevoked {
			if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
				Actor:        sanitizeRefusalActor(actor),
				Action:       "platform.admin.remove",
				ResourceType: "platform_admin",
				ResourceID:   cur.ID,
				Outcome:      "deny",
				Reason:       "already_revoked",
			}); auditErr != nil {
				return auditErr
			}
			alreadyRevoked = true
			return nil
		}

		otherForSameUser, err := s.store.Admins().CountActiveByUserID(txCtx, cur.UserID, cur.ID)
		if err != nil {
			return err
		}
		otherActiveUsers, err := s.store.Admins().CountActiveOtherUsers(txCtx, cur.UserID)
		if err != nil {
			return err
		}
		activeCount, err := s.store.Admins().CountActive(txCtx)
		if err != nil {
			return err
		}
		if otherForSameUser == 0 && otherActiveUsers == 0 {
			// Commit immutable refusal audit row and refuse mutation (AC1).
			if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
				Actor:        sanitizeRefusalActor(actor),
				Action:       "platform.admin.remove",
				ResourceType: "platform_admin",
				ResourceID:   cur.ID,
				Outcome:      "deny",
				Reason:       "last_active_platform_admin",
				Metadata: platformadmin.JSONMap{
					"active_count": activeCount,
				},
			}); auditErr != nil {
				return auditErr
			}
			blockedLastAdmin = true
			return nil
		}

		// Audit BEFORE side effect (fail-closed).
		auditRow, err := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.admin.remove",
			ResourceType: "platform_admin",
			ResourceID:   cur.ID,
			Outcome:      "allow",
			Reason:       strings.TrimSpace(reason),
			Metadata: platformadmin.JSONMap{
				"active_count_before": activeCount,
				"user_id":             cur.UserID,
			},
		})
		if err != nil {
			return err
		}

		now := s.nowUTC()
		revBy := actor
		cur.Status = platformadmin.AdminStatusRevoked
		cur.RoleLabel = platformadmin.AdminStatusRevoked
		cur.UpdatedBy = actor
		cur.UpdatedAt = now
		cur.RevokedAt = &now
		cur.RevokedBy = &revBy

		saved, err := s.store.Admins().Upsert(txCtx, cur)
		if err != nil {
			return err
		}
		if s.grantSyncer != nil && strings.TrimSpace(saved.UserID) != "" && otherForSameUser == 0 {
			if err := s.grantSyncer.RevokePlatformOperator(txCtx, saved.UserID); err != nil {
				return err
			}
			grantRevoked = true
		}
		out = AdminView{
			Admin:             saved,
			IsLastActiveAdmin: false,
			AuditID:           auditRow.ID,
		}
		return nil
	})
	if err != nil {
		return AdminView{}, err
	}
	if blockedLastAdmin {
		s.logOutcome(ctx, slog.LevelWarn, "last_active_admin_refused", slog.String("admin_id", adminID))
		return AdminView{}, ErrLastActiveAdmin
	}
	if alreadyRevoked {
		return AdminView{}, fmt.Errorf("%w: admin %s is already revoked", ErrAlreadyRevoked, adminID)
	}
	if grantRevoked && s.grantSyncer != nil {
		s.grantSyncer.NotifyPolicyChanged(ctx)
	}
	s.logOutcome(ctx, slog.LevelInfo, "platform_admin_removed", slog.String("admin_id", out.Admin.ID))
	return out, nil
}

// --- Platform Secrets (`platform_managed` ONLY) ---

// SecretMetadataView holds strictly non-secret metadata for a platform secret.
type SecretMetadataView struct {
	Secret  platformadmin.PlatformSecret
	AuditID string
}

// SecretListResult holds a paginated list of platform secret metadata.
type SecretListResult struct {
	Items      []platformadmin.PlatformSecret
	NextCursor string
}

// ListSecrets lists `platform_managed` secret metadata only.
func (s *Service) ListSecrets(ctx context.Context, filter platformadmin.PlatformSecretListFilter) (SecretListResult, error) {
	page, err := s.store.Secrets().List(ctx, filter)
	if err != nil {
		return SecretListResult{}, err
	}
	// Strip ciphertext & wrapped DEKs defensively before leaving domain layer.
	items := make([]platformadmin.PlatformSecret, len(page.Items))
	for i := range page.Items {
		items[i] = stripSecretMaterial(page.Items[i])
	}
	return SecretListResult{Items: items, NextCursor: page.NextCursor}, nil
}

// CreateSecretInput describes a create/replace platform secret request.
type CreateSecretInput struct {
	Actor       string
	Name        string
	Plane       string
	Provider    string
	Service     string
	SecretValue string // write-only plaintext; zeroed after KMS seal
	SecretRef   string // optional external reference (gsm:/env:/vault:/k8s:)
	Reason      string
}

// CreateOrReplaceSecret creates or replaces a `platform_managed` secret,
// sealing write-only `SecretValue` via KMS envelope encryption under platform
// AAD (`PlatformVaultAADScope`), recording an immutable audit row BEFORE
// persistence, and returning strictly metadata/fingerprint/version/timestamps.
func (s *Service) CreateOrReplaceSecret(ctx context.Context, in CreateSecretInput) (SecretMetadataView, error) {
	actor := sanitizeActor(in.Actor)
	secretValBuf := []byte(in.SecretValue)
	defer clear(secretValBuf)

	name := strings.TrimSpace(in.Name)
	plane := strings.TrimSpace(in.Plane)
	provider := strings.ToLower(strings.TrimSpace(in.Provider))
	svc := strings.ToLower(strings.TrimSpace(in.Service))
	secretRef := strings.TrimSpace(in.SecretRef)

	var vfields []ValidationField
	if plane != "" && plane != platformadmin.PlanePlatformManaged {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.secret.create", "platform_secret", name, "cross_plane_refused", platformadmin.JSONMap{
			"requested_plane": plane,
		})
		return SecretMetadataView{}, &ValidationError{Fields: []ValidationField{{
			Pointer: "/plane",
			Message: fmt.Sprintf("must be %q; tenant/user BYOK keys are strictly separated in tenant credentials", platformadmin.PlanePlatformManaged),
		}}}
	}
	plane = platformadmin.PlanePlatformManaged

	if name == "" {
		vfields = append(vfields, ValidationField{Pointer: "/name", Message: "is required"})
	} else if len(name) > maxNameLen || !secretNameRe.MatchString(name) {
		vfields = append(vfields, ValidationField{Pointer: "/name", Message: "must match ^[A-Za-z0-9][A-Za-z0-9_./:-]{0,127}$"})
	}
	if provider == "" {
		vfields = append(vfields, ValidationField{Pointer: "/provider", Message: "is required"})
	} else if len(provider) > maxProviderLen || !providerTokenRe.MatchString(provider) {
		vfields = append(vfields, ValidationField{Pointer: "/provider", Message: "must be a valid lowercase provider identifier"})
	}
	if svc == "" {
		svc = "bifrost"
	} else if len(svc) > maxServiceLen || !providerTokenRe.MatchString(svc) {
		vfields = append(vfields, ValidationField{Pointer: "/service", Message: "must be a valid lowercase service identifier"})
	}
	if len(in.Reason) > maxReasonLen {
		vfields = append(vfields, ValidationField{Pointer: "/reason", Message: fmt.Sprintf("must be <= %d characters", maxReasonLen)})
	}
	if len(secretValBuf) > maxSecretValLen {
		vfields = append(vfields, ValidationField{Pointer: "/secret_value", Message: fmt.Sprintf("must be <= %d bytes", maxSecretValLen)})
	}
	if len(secretValBuf) == 0 && secretRef == "" {
		vfields = append(vfields, ValidationField{Pointer: "/secret_value", Message: "either secret_value or secret_ref is required"})
	}
	if secretRef != "" {
		if errMsg := validateSecretRef(secretRef); errMsg != "" {
			if strings.Contains(errMsg, "tenant") {
				_, _ = s.recordRefusalAudit(ctx, actor, "platform.secret.create", "platform_secret", name, "cross_plane_refused", platformadmin.JSONMap{
					"provider": provider,
				})
			}
			vfields = append(vfields, ValidationField{Pointer: "/secret_ref", Message: errMsg})
		}
	}
	if len(vfields) > 0 {
		return SecretMetadataView{}, &ValidationError{Fields: vfields}
	}

	if len(secretValBuf) > 0 && s.cipher == nil {
		return SecretMetadataView{}, ErrKMSUnavailable
	}

	var out SecretMetadataView
	var crossPlaneRefused bool
	err := s.store.InSerializedTx(ctx, advisoryLockSecret, func(txCtx context.Context) error {
		existing, err := s.store.Secrets().GetByName(txCtx, name)
		existed := err == nil
		if err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
		if existed && existing.Plane != platformadmin.PlanePlatformManaged {
			if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
				Actor:        sanitizeRefusalActor(actor),
				Action:       "platform.secret.create",
				ResourceType: "platform_secret",
				ResourceID:   existing.ID,
				Outcome:      "deny",
				Reason:       "cross_plane_refused",
				Metadata: platformadmin.JSONMap{
					"existing_plane": existing.Plane,
				},
			}); auditErr != nil {
				return auditErr
			}
			crossPlaneRefused = true
			return nil
		}

		now := s.nowUTC()
		secretID := "ps_" + strings.ToLower(platformadmin.NewULID(s.clock))
		nextVersion := int64(1)
		createdAt := now
		createdBy := actor
		if existed {
			secretID = existing.ID
			nextVersion = existing.ActiveVersion + 1
			createdAt = existing.CreatedAt
			createdBy = existing.CreatedBy
		}

		var (
			ciphertext    []byte
			dekWrapped    []byte
			kmsKeyVersion string
			fingerprint   string
		)
		if len(secretValBuf) > 0 {
			fingerprint = computeSecretFingerprint(secretValBuf)
			sealed, sealErr := s.cipher.Seal(txCtx, PlatformVaultAADScope, secretID, map[string]string{
				"value": string(secretValBuf),
			})
			if sealErr != nil {
				return fmt.Errorf("%w: %v", ErrKMSUnavailable, sealErr)
			}
			ciphertext = sealed.Ciphertext
			dekWrapped = sealed.DEKWrapped
			kmsKeyVersion = sealed.KeyVersion
		} else {
			fingerprint = computeRefFingerprint(secretRef)
			kmsKeyVersion = "external-ref"
		}

		// Audit BEFORE side effect (metadata only; zero plaintext).
		auditRow, err := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.secret.create",
			ResourceType: "platform_secret",
			ResourceID:   secretID,
			Outcome:      "allow",
			Reason:       strings.TrimSpace(in.Reason),
			Metadata: platformadmin.JSONMap{
				"name":            name,
				"plane":           plane,
				"provider":        provider,
				"service":         svc,
				"version":         nextVersion,
				"fingerprint":     fingerprint,
				"kms_key_version": kmsKeyVersion,
				"replaced":        existed,
			},
		})
		if err != nil {
			return err
		}

		if existed {
			if err := s.store.Secrets().SupersedeActiveVersions(txCtx, secretID); err != nil {
				return err
			}
		}

		rotatedAt := now
		saved, err := s.store.Secrets().Upsert(txCtx, platformadmin.PlatformSecret{
			ID:            secretID,
			Name:          name,
			Plane:         plane,
			Provider:      provider,
			Service:       svc,
			SecretRef:     secretRef,
			Fingerprint:   fingerprint,
			ActiveVersion: nextVersion,
			Status:        platformadmin.SecretStatusActive,
			Health:        platformadmin.SecretHealthOK,
			Ciphertext:    ciphertext,
			DEKWrapped:    dekWrapped,
			KMSKeyVersion: kmsKeyVersion,
			RotatedAt:     &rotatedAt,
			RevokedAt:     nil,
			CreatedBy:     createdBy,
			UpdatedBy:     actor,
			CreatedAt:     createdAt,
			UpdatedAt:     now,
		})
		if err != nil {
			return err
		}

		if _, err := s.store.Secrets().AppendVersion(txCtx, platformadmin.PlatformSecretVersion{
			SecretID:      secretID,
			VersionNum:    nextVersion,
			SecretRef:     secretRef,
			Fingerprint:   fingerprint,
			Ciphertext:    ciphertext,
			DEKWrapped:    dekWrapped,
			KMSKeyVersion: kmsKeyVersion,
			Status:        platformadmin.SecretVersionActive,
			CreatedBy:     actor,
			CreatedAt:     now,
		}); err != nil {
			return err
		}

		out = SecretMetadataView{
			Secret:  stripSecretMaterial(saved),
			AuditID: auditRow.ID,
		}
		return nil
	})
	if err != nil {
		return SecretMetadataView{}, err
	}
	if crossPlaneRefused {
		return SecretMetadataView{}, ErrCrossPlaneRefused
	}
	s.logOutcome(ctx, slog.LevelInfo, "platform_secret_created",
		slog.String("secret_id", out.Secret.ID),
		slog.String("plane", out.Secret.Plane),
		slog.String("provider", out.Secret.Provider),
		slog.Int64("version", out.Secret.ActiveVersion),
		slog.String("fingerprint", out.Secret.Fingerprint),
	)
	s.notifySecretMutated(ctx, out.Secret)
	return out, nil
}

// RotateSecretInput describes a rotate platform secret request.
type RotateSecretInput struct {
	Actor       string
	SecretID    string
	Plane       string
	SecretValue string // write-only plaintext; zeroed after KMS seal
	SecretRef   string
	Reason      string
}

// RotateSecret rotates an active `platform_managed` secret with a fresh
// per-version KMS-wrapped DEK, writing an immutable audit row BEFORE mutation
// and returning strictly metadata/fingerprint/version/timestamps.
func (s *Service) RotateSecret(ctx context.Context, in RotateSecretInput) (SecretMetadataView, error) {
	actor := sanitizeActor(in.Actor)
	secretValBuf := []byte(in.SecretValue)
	defer clear(secretValBuf)

	secretID := strings.TrimSpace(in.SecretID)
	plane := strings.TrimSpace(in.Plane)
	secretRef := strings.TrimSpace(in.SecretRef)

	var vfields []ValidationField
	if secretID == "" {
		vfields = append(vfields, ValidationField{Pointer: "/secretId", Message: "is required"})
	}
	if plane != "" && plane != platformadmin.PlanePlatformManaged {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.secret.rotate", "platform_secret", secretID, "cross_plane_refused", platformadmin.JSONMap{
			"requested_plane": plane,
		})
		return SecretMetadataView{}, &ValidationError{Fields: []ValidationField{{
			Pointer: "/plane",
			Message: fmt.Sprintf("must be %q", platformadmin.PlanePlatformManaged),
		}}}
	}
	if len(in.Reason) > maxReasonLen {
		vfields = append(vfields, ValidationField{Pointer: "/reason", Message: fmt.Sprintf("must be <= %d characters", maxReasonLen)})
	}
	if len(secretValBuf) > maxSecretValLen {
		vfields = append(vfields, ValidationField{Pointer: "/secret_value", Message: fmt.Sprintf("must be <= %d bytes", maxSecretValLen)})
	}
	if len(secretValBuf) == 0 && secretRef == "" {
		vfields = append(vfields, ValidationField{Pointer: "/secret_value", Message: "either secret_value or secret_ref is required"})
	}
	if secretRef != "" {
		if errMsg := validateSecretRef(secretRef); errMsg != "" {
			if strings.Contains(errMsg, "tenant") {
				_, _ = s.recordRefusalAudit(ctx, actor, "platform.secret.rotate", "platform_secret", secretID, "cross_plane_refused", nil)
			}
			vfields = append(vfields, ValidationField{Pointer: "/secret_ref", Message: errMsg})
		}
	}
	if len(vfields) > 0 {
		return SecretMetadataView{}, &ValidationError{Fields: vfields}
	}
	if len(secretValBuf) > 0 && s.cipher == nil {
		return SecretMetadataView{}, ErrKMSUnavailable
	}

	var out SecretMetadataView
	var revokedConflict bool
	var crossPlaneRefused bool

	err := s.store.InSerializedTx(ctx, advisoryLockSecret, func(txCtx context.Context) error {
		cur, err := s.store.Secrets().Get(txCtx, secretID)
		if err != nil {
			return err
		}
		if cur.Plane != platformadmin.PlanePlatformManaged {
			if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
				Actor:        sanitizeRefusalActor(actor),
				Action:       "platform.secret.rotate",
				ResourceType: "platform_secret",
				ResourceID:   cur.ID,
				Outcome:      "deny",
				Reason:       "cross_plane_refused",
				Metadata: platformadmin.JSONMap{
					"existing_plane": cur.Plane,
				},
			}); auditErr != nil {
				return auditErr
			}
			crossPlaneRefused = true
			return nil
		}
		if cur.Status == platformadmin.SecretStatusRevoked {
			if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
				Actor:        sanitizeRefusalActor(actor),
				Action:       "platform.secret.rotate",
				ResourceType: "platform_secret",
				ResourceID:   cur.ID,
				Outcome:      "deny",
				Reason:       "secret_revoked",
			}); auditErr != nil {
				return auditErr
			}
			revokedConflict = true
			return nil
		}

		nextVersion := cur.ActiveVersion + 1
		now := s.nowUTC()

		var (
			ciphertext    []byte
			dekWrapped    []byte
			kmsKeyVersion string
			fingerprint   string
			newRef        = cur.SecretRef
		)
		if secretRef != "" {
			newRef = secretRef
		}
		if len(secretValBuf) > 0 {
			fingerprint = computeSecretFingerprint(secretValBuf)
			sealed, sealErr := s.cipher.Seal(txCtx, PlatformVaultAADScope, cur.ID, map[string]string{
				"value": string(secretValBuf),
			})
			if sealErr != nil {
				return fmt.Errorf("%w: %v", ErrKMSUnavailable, sealErr)
			}
			ciphertext = sealed.Ciphertext
			dekWrapped = sealed.DEKWrapped
			kmsKeyVersion = sealed.KeyVersion
		} else {
			fingerprint = computeRefFingerprint(newRef)
			kmsKeyVersion = "external-ref"
		}

		// Audit BEFORE side effect (metadata only; zero plaintext).
		auditRow, err := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.secret.rotate",
			ResourceType: "platform_secret",
			ResourceID:   cur.ID,
			Outcome:      "allow",
			Reason:       strings.TrimSpace(in.Reason),
			Metadata: platformadmin.JSONMap{
				"name":            cur.Name,
				"plane":           cur.Plane,
				"provider":        cur.Provider,
				"prev_version":    cur.ActiveVersion,
				"version":         nextVersion,
				"fingerprint":     fingerprint,
				"kms_key_version": kmsKeyVersion,
			},
		})
		if err != nil {
			return err
		}

		if err := s.store.Secrets().SupersedeActiveVersions(txCtx, cur.ID); err != nil {
			return err
		}

		rotatedAt := now
		cur.ActiveVersion = nextVersion
		cur.SecretRef = newRef
		cur.Fingerprint = fingerprint
		cur.Ciphertext = ciphertext
		cur.DEKWrapped = dekWrapped
		cur.KMSKeyVersion = kmsKeyVersion
		cur.Health = platformadmin.SecretHealthOK
		cur.RotatedAt = &rotatedAt
		cur.UpdatedBy = actor
		cur.UpdatedAt = now

		saved, err := s.store.Secrets().Upsert(txCtx, cur)
		if err != nil {
			return err
		}
		if _, err := s.store.Secrets().AppendVersion(txCtx, platformadmin.PlatformSecretVersion{
			SecretID:      cur.ID,
			VersionNum:    nextVersion,
			SecretRef:     newRef,
			Fingerprint:   fingerprint,
			Ciphertext:    ciphertext,
			DEKWrapped:    dekWrapped,
			KMSKeyVersion: kmsKeyVersion,
			Status:        platformadmin.SecretVersionActive,
			CreatedBy:     actor,
			CreatedAt:     now,
		}); err != nil {
			return err
		}

		out = SecretMetadataView{
			Secret:  stripSecretMaterial(saved),
			AuditID: auditRow.ID,
		}
		return nil
	})
	if err != nil {
		return SecretMetadataView{}, err
	}
	if crossPlaneRefused {
		return SecretMetadataView{}, ErrCrossPlaneRefused
	}
	if revokedConflict {
		return SecretMetadataView{}, fmt.Errorf("%w: secret %s is revoked and cannot be rotated", ErrAlreadyRevoked, secretID)
	}
	s.logOutcome(ctx, slog.LevelInfo, "platform_secret_rotated",
		slog.String("secret_id", out.Secret.ID),
		slog.String("plane", out.Secret.Plane),
		slog.Int64("version", out.Secret.ActiveVersion),
		slog.String("fingerprint", out.Secret.Fingerprint),
	)
	s.notifySecretMutated(ctx, out.Secret)
	return out, nil
}

// RevokeSecretInput describes a revoke platform secret request.
type RevokeSecretInput struct {
	Actor    string
	SecretID string
	Plane    string
	Reason   string
}

// RevokeSecret revokes a `platform_managed` secret, scrubbing ciphertext and
// wrapped DEKs at rest after recording an immutable audit row BEFORE mutation.
func (s *Service) RevokeSecret(ctx context.Context, actor, secretID, reason string) (SecretMetadataView, error) {
	return s.RevokeSecretWithInput(ctx, RevokeSecretInput{
		Actor:    actor,
		SecretID: secretID,
		Reason:   reason,
	})
}

// RevokeSecretWithInput validates plane isolation, rejects BYOK targets with an
// immutable cross_plane_refused audit row, and atomically revokes and scrubs
// ciphertext/DEKs for a `platform_managed` secret.
func (s *Service) RevokeSecretWithInput(ctx context.Context, in RevokeSecretInput) (SecretMetadataView, error) {
	actor := sanitizeActor(in.Actor)
	secretID := strings.TrimSpace(in.SecretID)
	plane := strings.ToLower(strings.TrimSpace(in.Plane))
	reason := strings.TrimSpace(in.Reason)

	var vfields []ValidationField
	if secretID == "" {
		vfields = append(vfields, ValidationField{Pointer: "/secretId", Message: "is required"})
	}
	if len(reason) > maxReasonLen {
		vfields = append(vfields, ValidationField{Pointer: "/reason", Message: fmt.Sprintf("must be <= %d characters", maxReasonLen)})
	}
	if plane != "" && plane != platformadmin.PlanePlatformManaged {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.secret.revoke", "platform_secret", secretID, "cross_plane_refused", platformadmin.JSONMap{
			"requested_plane": plane,
		})
		return SecretMetadataView{}, ErrCrossPlaneRefused
	}
	if isForbiddenBYOKSecretID(secretID) {
		_, _ = s.recordRefusalAudit(ctx, actor, "platform.secret.revoke", "platform_secret", secretID, "cross_plane_refused", nil)
		return SecretMetadataView{}, ErrCrossPlaneRefused
	}
	if len(vfields) > 0 {
		return SecretMetadataView{}, &ValidationError{Fields: vfields}
	}

	var out SecretMetadataView
	var alreadyRevoked bool
	var crossPlaneRefused bool

	err := s.store.InSerializedTx(ctx, advisoryLockSecret, func(txCtx context.Context) error {
		cur, err := s.store.Secrets().Get(txCtx, secretID)
		if err != nil {
			return err
		}
		if cur.Plane != platformadmin.PlanePlatformManaged {
			if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
				Actor:        sanitizeRefusalActor(actor),
				Action:       "platform.secret.revoke",
				ResourceType: "platform_secret",
				ResourceID:   cur.ID,
				Outcome:      "deny",
				Reason:       "cross_plane_refused",
				Metadata: platformadmin.JSONMap{
					"existing_plane": cur.Plane,
				},
			}); auditErr != nil {
				return auditErr
			}
			crossPlaneRefused = true
			return nil
		}
		if cur.Status == platformadmin.SecretStatusRevoked {
			if _, auditErr := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
				Actor:        sanitizeRefusalActor(actor),
				Action:       "platform.secret.revoke",
				ResourceType: "platform_secret",
				ResourceID:   cur.ID,
				Outcome:      "deny",
				Reason:       "already_revoked",
			}); auditErr != nil {
				return auditErr
			}
			alreadyRevoked = true
			return nil
		}

		// Audit BEFORE side effect (fail-closed).
		auditRow, err := s.appendAudit(txCtx, platformadmin.PlatformAdminAudit{
			Actor:        actor,
			Action:       "platform.secret.revoke",
			ResourceType: "platform_secret",
			ResourceID:   cur.ID,
			Outcome:      "allow",
			Reason:       reason,
			Metadata: platformadmin.JSONMap{
				"name":        cur.Name,
				"plane":       cur.Plane,
				"provider":    cur.Provider,
				"version":     cur.ActiveVersion,
				"fingerprint": cur.Fingerprint,
			},
		})
		if err != nil {
			return err
		}

		now := s.nowUTC()
		if err := s.store.Secrets().RevokeAllVersions(txCtx, cur.ID, actor, now); err != nil {
			return err
		}
		cur.Status = platformadmin.SecretStatusRevoked
		cur.Health = platformadmin.SecretHealthRevoked
		cur.Ciphertext = nil
		cur.DEKWrapped = nil
		cur.RevokedAt = &now
		cur.UpdatedBy = actor
		cur.UpdatedAt = now

		saved, err := s.store.Secrets().Upsert(txCtx, cur)
		if err != nil {
			return err
		}
		out = SecretMetadataView{
			Secret:  stripSecretMaterial(saved),
			AuditID: auditRow.ID,
		}
		return nil
	})
	if err != nil {
		return SecretMetadataView{}, err
	}
	if crossPlaneRefused {
		return SecretMetadataView{}, ErrCrossPlaneRefused
	}
	if alreadyRevoked {
		return SecretMetadataView{}, fmt.Errorf("%w: secret %s is already revoked", ErrAlreadyRevoked, secretID)
	}
	s.logOutcome(ctx, slog.LevelInfo, "platform_secret_revoked",
		slog.String("secret_id", out.Secret.ID),
		slog.String("plane", out.Secret.Plane),
		slog.String("fingerprint", out.Secret.Fingerprint),
	)
	s.notifySecretMutated(ctx, out.Secret)
	return out, nil
}

// ResolveSecret unwraps an active KMS-sealed `platform_managed` secret strictly
// for internal platform runtime consumers (never exposed over HTTP APIs).
func (s *Service) ResolveSecret(ctx context.Context, secretID string) (string, error) {
	if s.cipher == nil {
		return "", ErrKMSUnavailable
	}
	rec, err := s.store.Secrets().Get(ctx, secretID)
	if err != nil {
		return "", err
	}
	if rec.Plane != platformadmin.PlanePlatformManaged {
		return "", ErrCrossPlaneRefused
	}
	if rec.Status != platformadmin.SecretStatusActive {
		return "", ErrAlreadyRevoked
	}
	if len(rec.Ciphertext) == 0 || len(rec.DEKWrapped) == 0 {
		return "", ports.ErrNotFound
	}
	payload, err := s.cipher.Open(ctx, PlatformVaultAADScope, rec.ID, rec.KMSKeyVersion, rec.Ciphertext, rec.DEKWrapped)
	if err != nil {
		return "", err
	}
	val := payload["value"]
	clear(payload)
	return val, nil
}

// RecordAuthzRefusal writes an immutable refusal audit row when an API call to
// `/api/v1/platform/*` is denied (`403`) or rejected for cross-tenant isolation (`404`).
func (s *Service) RecordAuthzRefusal(ctx context.Context, actor, action, resourceType, resourceID, reason string) error {
	_, err := s.recordRefusalAudit(ctx, actor, action, resourceType, resourceID, reason, nil)
	return err
}

func (s *Service) appendAudit(ctx context.Context, ev platformadmin.PlatformAdminAudit) (platformadmin.PlatformAdminAudit, error) {
	stored, err := s.store.Audit().Append(ctx, ev)
	if err != nil {
		return platformadmin.PlatformAdminAudit{}, err
	}
	if s.mirrorAudit != nil {
		if mErr := s.mirrorAudit(ctx, stored); mErr != nil {
			return platformadmin.PlatformAdminAudit{}, mErr
		}
	}
	return stored, nil
}

func (s *Service) recordRefusalAudit(ctx context.Context, actor, action, resourceType, resourceID, reason string, meta platformadmin.JSONMap) (platformadmin.PlatformAdminAudit, error) {
	safeResourceID := sanitizeRefusalResourceID(resourceID, resourceType)
	return s.appendAudit(ctx, platformadmin.PlatformAdminAudit{
		Actor:        sanitizeRefusalActor(actor),
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   safeResourceID,
		Outcome:      "deny",
		Reason:       strings.TrimSpace(reason),
		Metadata:     sanitizeRefusalMetadata(meta),
	})
}

func (s *Service) nowUTC() time.Time {
	if s != nil && s.clock != nil {
		return s.clock.Now().UTC().Truncate(time.Microsecond)
	}
	return time.Now().UTC().Truncate(time.Microsecond)
}

func (s *Service) logOutcome(ctx context.Context, level slog.Level, outcome string, extra ...slog.Attr) {
	if s == nil || s.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 7+len(extra))
	attrs = append(attrs,
		slog.String("service", serviceName),
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
	attrs = append(attrs, extra...)
	s.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

func stripSecretMaterial(in platformadmin.PlatformSecret) platformadmin.PlatformSecret {
	out := in
	out.Ciphertext = nil
	out.DEKWrapped = nil
	return out
}

func computeSecretFingerprint(secretVal []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte("hugo:platform-secret:v1:"))
	_, _ = h.Write(secretVal)
	return "sha256:" + hex.EncodeToString(h.Sum(nil))[:12]
}

func computeRefFingerprint(secretRef string) string {
	h := sha256.New()
	_, _ = h.Write([]byte("hugo:platform-secret-ref:v1:"))
	_, _ = h.Write([]byte(strings.TrimSpace(secretRef)))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))[:12]
}

func sha256HexJSON(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validateSecretRef(ref string) string {
	if len(ref) > maxSecretRefLen {
		return fmt.Sprintf("must be <= %d characters", maxSecretRefLen)
	}
	lower := strings.ToLower(ref)
	for _, forbidden := range []string{"tenant", "byok", "cred_", "credential:", "account:"} {
		if strings.Contains(lower, forbidden) {
			return "cannot reference tenant/user BYOK credentials"
		}
	}
	if !secretRefRe.MatchString(ref) {
		return "must use an external reference prefix (gsm:, env:, vault:, or k8s:)"
	}
	return ""
}

func resolveDrainState(action, explicit string) (string, bool) {
	act := strings.ToLower(strings.TrimSpace(action))
	exp := strings.ToLower(strings.TrimSpace(explicit))
	if act != "" {
		switch act {
		case "start":
			return platformadmin.DrainStateDraining, true
		case "stop", "reset":
			return platformadmin.DrainStateIdle, true
		case "complete":
			return platformadmin.DrainStateDrained, true
		default:
			return "", false
		}
	}
	if exp == "" {
		return "", true
	}
	switch exp {
	case platformadmin.DrainStateIdle, platformadmin.DrainStateDraining, platformadmin.DrainStateDrained:
		return exp, true
	default:
		return "", false
	}
}

func resolveCacheState(action, explicit string) (string, bool) {
	act := strings.ToLower(strings.TrimSpace(action))
	exp := strings.ToLower(strings.TrimSpace(explicit))
	if act != "" {
		switch act {
		case "reconcile":
			return platformadmin.CacheStateReconciling, true
		case "warm":
			return platformadmin.CacheStateWarm, true
		case "invalidate":
			return platformadmin.CacheStateCold, true
		default:
			return "", false
		}
	}
	if exp == "" {
		return "", true
	}
	switch exp {
	case platformadmin.CacheStateWarm, platformadmin.CacheStateReconciling, platformadmin.CacheStateCold:
		return exp, true
	default:
		return "", false
	}
}

func sanitizeActor(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "unknown"
	}
	return s
}

// sanitizeRefusalActor ensures refusal audit rows never persist a raw caller
// email address (rules: never log e-mail on auth refusal), matching
// internal/authz/enforcer.sanitizeAuditActor.
func sanitizeRefusalActor(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.Contains(trimmed, "@") {
		return "user:redacted"
	}
	return trimmed
}

func sanitizeRefusalResourceID(resourceID, resourceType string) string {
	trimmed := strings.TrimSpace(resourceID)
	if trimmed == "" || strings.Contains(trimmed, "@") {
		return strings.TrimSpace(resourceType)
	}
	return trimmed
}

func sanitizeRefusalMetadata(meta platformadmin.JSONMap) platformadmin.JSONMap {
	if len(meta) == 0 {
		return nil
	}
	out := make(platformadmin.JSONMap, len(meta))
	for k, v := range meta {
		if strVal, ok := v.(string); ok && strings.Contains(strVal, "@") {
			out[k] = "[REDACTED]"
			continue
		}
		out[k] = v
	}
	return out
}

func isForbiddenBYOKSecretID(secretID string) bool {
	lower := strings.ToLower(strings.TrimSpace(secretID))
	for _, prefix := range []string{"cred_", "credential:", "tenant:", "tenant_", "byok:", "byok_"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}
