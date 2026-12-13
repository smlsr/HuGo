package platformadmin

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// PlanePlatformManaged is the ONLY permitted secret plane for platform_secrets.
	// Tenant/user BYOK credentials live exclusively in tenant-scoped `credentials`.
	PlanePlatformManaged = "platform_managed"

	// CanonicalPlatformRole is the canonical Casbin role backing Platform Admin grants (D-075).
	CanonicalPlatformRole = "operator"

	// DefaultMaintenanceID is the singleton row ID in platform_maintenance.
	DefaultMaintenanceID = "default"

	// AuditGenesisHash is the 64-zero-hex previous hash for the first platform_admin_audit row.
	AuditGenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

	// AdminStatusActive / AdminStatusRevoked represent lifecycle states of platform_admins.
	AdminStatusActive  = "active"
	AdminStatusRevoked = "revoked"

	// SecretStatusActive / SecretStatusRevoked represent lifecycle states of platform_secrets.
	SecretStatusActive  = "active"
	SecretStatusRevoked = "revoked"

	// SecretHealthOK / SecretHealthPendingRef / SecretHealthRevoked represent health labels.
	SecretHealthOK         = "ok"
	SecretHealthPendingRef = "pending_ref"
	SecretHealthRevoked    = "revoked"

	// SecretVersionActive / SecretVersionSuperseded / SecretVersionRevoked represent version rows.
	SecretVersionActive     = "active"
	SecretVersionSuperseded = "superseded"
	SecretVersionRevoked    = "revoked"

	// DrainStateIdle / DrainStateDraining / DrainStateDrained represent drain workflow states.
	DrainStateIdle     = "idle"
	DrainStateDraining = "draining"
	DrainStateDrained  = "drained"

	// CacheStateWarm / CacheStateReconciling / CacheStateCold represent fleet cache states.
	CacheStateWarm        = "warm"
	CacheStateReconciling = "reconciling"
	CacheStateCold        = "cold"

	// FleetHealthOK / FleetHealthDegraded / FleetHealthMaintenance represent maintenance health states.
	FleetHealthOK          = "ok"
	FleetHealthDegraded    = "degraded"
	FleetHealthMaintenance = "maintenance"

	// ConfigComponentMaintenance / ConfigComponentOtel / ConfigComponentBifrost identify config revision streams.
	ConfigComponentMaintenance = "maintenance"
	ConfigComponentOtel        = "otel"
	ConfigComponentBifrost     = "bifrost"
)

// ErrAuditChainBroken is returned by VerifyChain when any immutable
// platform_admin_audit row has been modified, deleted, inserted, or reordered.
var ErrAuditChainBroken = errors.New("platformadmin: audit hash chain verification failed")

// ErrImmutableAudit is returned if an update to platform_admin_audit is attempted.
var ErrImmutableAudit = errors.New("platformadmin: platform_admin_audit rows are immutable")

// JSONMap persists a string-keyed JSON object across PostgreSQL jsonb and SQLite text.
type JSONMap map[string]any

// Value implements driver.Valuer.
func (m JSONMap) Value() (driver.Value, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("platformadmin: marshal json map: %w", err)
	}
	return string(b), nil
}

// Scan implements sql.Scanner.
func (m *JSONMap) Scan(src any) error {
	if src == nil {
		*m = JSONMap{}
		return nil
	}
	var raw []byte
	switch v := src.(type) {
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("platformadmin: unsupported json scan type %T", src)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		*m = JSONMap{}
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return fmt.Errorf("platformadmin: unmarshal json map: %w", err)
	}
	if out == nil {
		out = map[string]any{}
	}
	*m = JSONMap(out)
	return nil
}

// PlatformAdmin maps to `platform_admins` in 0023_platform_admin.sql.
type PlatformAdmin struct {
	ID            string     `gorm:"column:id;primaryKey" json:"id"`
	UserID        string     `gorm:"column:user_id;not null;default:''" json:"user_id"`
	Email         string     `gorm:"column:email;not null;uniqueIndex" json:"email"`
	CanonicalRole string     `gorm:"column:canonical_role;not null;default:'operator'" json:"canonical_role"`
	RoleLabel     string     `gorm:"column:role_label;not null;default:'Platform Admin'" json:"role_label"`
	AliasOf       string     `gorm:"column:alias_of;not null;default:''" json:"alias_of"`
	Status        string     `gorm:"column:status;not null;default:'active'" json:"status"`
	Note          string     `gorm:"column:note;not null;default:''" json:"note"`
	LastActiveAt  *time.Time `gorm:"column:last_active_at" json:"last_active_at,omitempty"`
	CreatedBy     string     `gorm:"column:created_by;not null;default:'seed'" json:"created_by"`
	CreatedAt     time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedBy     string     `gorm:"column:updated_by;not null;default:'seed'" json:"updated_by"`
	UpdatedAt     time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
	RevokedAt     *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	RevokedBy     *string    `gorm:"column:revoked_by" json:"revoked_by,omitempty"`
}

func (PlatformAdmin) TableName() string { return "platform_admins" }

func (a *PlatformAdmin) AfterFind(_ *gorm.DB) error {
	a.ID = strings.TrimSpace(a.ID)
	a.UserID = strings.TrimSpace(a.UserID)
	a.Email = strings.ToLower(strings.TrimSpace(a.Email))
	a.CreatedAt = normalizeUTC(a.CreatedAt)
	a.UpdatedAt = normalizeUTC(a.UpdatedAt)
	a.LastActiveAt = normalizeUTCPtr(a.LastActiveAt)
	a.RevokedAt = normalizeUTCPtr(a.RevokedAt)
	return nil
}

// PlatformMaintenance maps to `platform_maintenance` in 0023_platform_admin.sql.
type PlatformMaintenance struct {
	ID              string    `gorm:"column:id;primaryKey" json:"id"`
	MaintenanceMode bool      `gorm:"column:maintenance_mode;not null;default:false" json:"maintenance_mode"`
	DrainState      string    `gorm:"column:drain_state;not null;default:'idle'" json:"drain_state"`
	CacheState      string    `gorm:"column:cache_state;not null;default:'warm'" json:"cache_state"`
	FleetVersion    string    `gorm:"column:fleet_version;not null;default:'0.1.0.0.dev'" json:"fleet_version"`
	FleetHealth     string    `gorm:"column:fleet_health;not null;default:'ok'" json:"fleet_health"`
	Reason          string    `gorm:"column:reason;not null;default:''" json:"reason"`
	UpdatedBy       string    `gorm:"column:updated_by;not null;default:'seed'" json:"updated_by"`
	UpdatedAt       time.Time `gorm:"column:updated_at;not null" json:"updated_at"`
	Version         int64     `gorm:"column:version;not null;default:1" json:"version"`
}

func (PlatformMaintenance) TableName() string { return "platform_maintenance" }

func (m *PlatformMaintenance) AfterFind(_ *gorm.DB) error {
	m.ID = strings.TrimSpace(m.ID)
	m.UpdatedAt = normalizeUTC(m.UpdatedAt)
	return nil
}

// PlatformSecret maps to `platform_secrets` in 0023_platform_admin.sql.
// Ciphertext and DEKWrapped are never serialized to JSON and are redacted in slog.
type PlatformSecret struct {
	ID            string     `gorm:"column:id;primaryKey" json:"id"`
	Name          string     `gorm:"column:name;not null;uniqueIndex" json:"name"`
	Plane         string     `gorm:"column:plane;not null;default:'platform_managed'" json:"plane"`
	Provider      string     `gorm:"column:provider;not null" json:"provider"`
	Service       string     `gorm:"column:service;not null;default:'bifrost'" json:"service"`
	SecretRef     string     `gorm:"column:secret_ref;not null;default:''" json:"secret_ref"`
	Fingerprint   string     `gorm:"column:fingerprint;not null" json:"fingerprint"`
	ActiveVersion int64      `gorm:"column:active_version;not null;default:1" json:"active_version"`
	Status        string     `gorm:"column:status;not null;default:'active'" json:"status"`
	Health        string     `gorm:"column:health;not null;default:'ok'" json:"health"`
	Ciphertext    []byte     `gorm:"column:ciphertext" json:"-"`
	DEKWrapped    []byte     `gorm:"column:dek_wrapped" json:"-"`
	KMSKeyVersion string     `gorm:"column:kms_key_version;not null;default:''" json:"kms_key_version"`
	RotatedAt     *time.Time `gorm:"column:rotated_at" json:"rotated_at,omitempty"`
	RevokedAt     *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	CreatedBy     string     `gorm:"column:created_by;not null;default:'seed'" json:"created_by"`
	UpdatedBy     string     `gorm:"column:updated_by;not null;default:'seed'" json:"updated_by"`
	CreatedAt     time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	UpdatedAt     time.Time  `gorm:"column:updated_at;not null" json:"updated_at"`
}

func (PlatformSecret) TableName() string { return "platform_secrets" }

func (s *PlatformSecret) AfterFind(_ *gorm.DB) error {
	s.ID = strings.TrimSpace(s.ID)
	s.Name = strings.TrimSpace(s.Name)
	s.CreatedAt = normalizeUTC(s.CreatedAt)
	s.UpdatedAt = normalizeUTC(s.UpdatedAt)
	s.RotatedAt = normalizeUTCPtr(s.RotatedAt)
	s.RevokedAt = normalizeUTCPtr(s.RevokedAt)
	return nil
}

// LogValue implements slog.LogValuer so ciphertext and DEKs never reach structured logs.
func (s PlatformSecret) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", s.ID),
		slog.String("name", s.Name),
		slog.String("plane", s.Plane),
		slog.String("provider", s.Provider),
		slog.String("service", s.Service),
		slog.String("fingerprint", s.Fingerprint),
		slog.Int64("active_version", s.ActiveVersion),
		slog.String("status", s.Status),
		slog.String("health", s.Health),
		slog.String("kms_key_version", s.KMSKeyVersion),
		slog.String("ciphertext", "[REDACTED]"),
		slog.String("dek_wrapped", "[REDACTED]"),
	)
}

// PlatformSecretVersion maps to `platform_secret_versions` in 0023_platform_admin.sql.
type PlatformSecretVersion struct {
	ID            string     `gorm:"column:id;primaryKey" json:"id"`
	SecretID      string     `gorm:"column:secret_id;not null;index" json:"secret_id"`
	VersionNum    int64      `gorm:"column:version_num;not null" json:"version_num"`
	SecretRef     string     `gorm:"column:secret_ref;not null;default:''" json:"secret_ref"`
	Fingerprint   string     `gorm:"column:fingerprint;not null" json:"fingerprint"`
	Ciphertext    []byte     `gorm:"column:ciphertext" json:"-"`
	DEKWrapped    []byte     `gorm:"column:dek_wrapped" json:"-"`
	KMSKeyVersion string     `gorm:"column:kms_key_version;not null;default:''" json:"kms_key_version"`
	Status        string     `gorm:"column:status;not null;default:'active'" json:"status"`
	CreatedBy     string     `gorm:"column:created_by;not null;default:'seed'" json:"created_by"`
	CreatedAt     time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	RevokedAt     *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	RevokedBy     *string    `gorm:"column:revoked_by" json:"revoked_by,omitempty"`
}

func (PlatformSecretVersion) TableName() string { return "platform_secret_versions" }

func (v *PlatformSecretVersion) AfterFind(_ *gorm.DB) error {
	v.ID = strings.TrimSpace(v.ID)
	v.SecretID = strings.TrimSpace(v.SecretID)
	v.CreatedAt = normalizeUTC(v.CreatedAt)
	v.RevokedAt = normalizeUTCPtr(v.RevokedAt)
	return nil
}

// LogValue implements slog.LogValuer so ciphertext and DEKs never reach structured logs.
func (v PlatformSecretVersion) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", v.ID),
		slog.String("secret_id", v.SecretID),
		slog.Int64("version_num", v.VersionNum),
		slog.String("fingerprint", v.Fingerprint),
		slog.String("status", v.Status),
		slog.String("kms_key_version", v.KMSKeyVersion),
		slog.String("ciphertext", "[REDACTED]"),
		slog.String("dek_wrapped", "[REDACTED]"),
	)
}

// PlatformConfigRevision maps to `platform_config_revisions` in 0023_platform_admin.sql.
type PlatformConfigRevision struct {
	ID         string     `gorm:"column:id;primaryKey" json:"id"`
	Component  string     `gorm:"column:component;not null" json:"component"`
	Revision   int64      `gorm:"column:revision;not null" json:"revision"`
	Digest     string     `gorm:"column:digest;not null" json:"digest"`
	StorageRef string     `gorm:"column:storage_ref;not null;default:''" json:"storage_ref"`
	Summary    string     `gorm:"column:summary;not null;default:''" json:"summary"`
	Status     string     `gorm:"column:status;not null;default:'active'" json:"status"`
	Metadata   JSONMap    `gorm:"column:metadata;not null;default:'{}'" json:"metadata"`
	CreatedBy  string     `gorm:"column:created_by;not null;default:'seed'" json:"created_by"`
	CreatedAt  time.Time  `gorm:"column:created_at;not null" json:"created_at"`
	AppliedAt  *time.Time `gorm:"column:applied_at" json:"applied_at,omitempty"`
}

func (PlatformConfigRevision) TableName() string { return "platform_config_revisions" }

func (r *PlatformConfigRevision) AfterFind(_ *gorm.DB) error {
	r.ID = strings.TrimSpace(r.ID)
	r.CreatedAt = normalizeUTC(r.CreatedAt)
	r.AppliedAt = normalizeUTCPtr(r.AppliedAt)
	return nil
}

// PlatformAdminAudit maps to immutable hash-chained `platform_admin_audit` in 0023_platform_admin.sql.
type PlatformAdminAudit struct {
	ID           string    `gorm:"column:id;primaryKey" json:"id"`
	At           time.Time `gorm:"column:at;not null" json:"at"`
	Actor        string    `gorm:"column:actor;not null" json:"actor"`
	Action       string    `gorm:"column:action;not null" json:"action"`
	ResourceType string    `gorm:"column:resource_type;not null" json:"resource_type"`
	ResourceID   string    `gorm:"column:resource_id;not null" json:"resource_id"`
	Outcome      string    `gorm:"column:outcome;not null" json:"outcome"`
	Reason       string    `gorm:"column:reason;not null;default:''" json:"reason"`
	Metadata     JSONMap   `gorm:"column:metadata;not null;default:'{}'" json:"metadata"`
	HashPrev     string    `gorm:"column:hash_prev;not null" json:"hash_prev"`
	Hash         string    `gorm:"column:hash;not null" json:"hash"`
}

func (PlatformAdminAudit) TableName() string { return "platform_admin_audit" }

func (e *PlatformAdminAudit) AfterFind(_ *gorm.DB) error {
	e.ID = strings.TrimSpace(e.ID)
	e.At = normalizeUTC(e.At)
	return nil
}

// ComputeAuditHash computes the deterministic SHA-256 link hash for a
// PlatformAdminAudit row using canonical microsecond-UTC JSON serialization.
func ComputeAuditHash(ev PlatformAdminAudit) (string, error) {
	metaBytes, err := json.Marshal(nonNilJSONMap(ev.Metadata))
	if err != nil {
		return "", fmt.Errorf("platformadmin: marshal audit metadata: %w", err)
	}
	canonical := struct {
		V            int             `json:"v"`
		ID           string          `json:"id"`
		At           string          `json:"at"`
		Actor        string          `json:"actor"`
		Action       string          `json:"action"`
		ResourceType string          `json:"resource_type"`
		ResourceID   string          `json:"resource_id"`
		Outcome      string          `json:"outcome"`
		Reason       string          `json:"reason"`
		Metadata     json.RawMessage `json:"metadata"`
	}{
		V:            1,
		ID:           strings.TrimSpace(ev.ID),
		At:           normalizeUTC(ev.At).Format("2006-01-02T15:04:05.000000Z"),
		Actor:        strings.TrimSpace(ev.Actor),
		Action:       strings.TrimSpace(ev.Action),
		ResourceType: strings.TrimSpace(ev.ResourceType),
		ResourceID:   strings.TrimSpace(ev.ResourceID),
		Outcome:      strings.TrimSpace(ev.Outcome),
		Reason:       strings.TrimSpace(ev.Reason),
		Metadata:     json.RawMessage(metaBytes),
	}
	payload, err := json.Marshal(canonical)
	if err != nil {
		return "", fmt.Errorf("platformadmin: marshal canonical audit row: %w", err)
	}
	sum := sha256.New()
	_, _ = sum.Write([]byte(strings.TrimSpace(ev.HashPrev)))
	_, _ = sum.Write(payload)
	return hex.EncodeToString(sum.Sum(nil)), nil
}

func nonNilJSONMap(m JSONMap) map[string]any {
	if len(m) == 0 {
		return map[string]any{}
	}
	return map[string]any(m)
}

func normalizeUTC(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Truncate(time.Microsecond)
}

func normalizeUTCPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := normalizeUTC(*t)
	return &u
}

// Monotonic Crockford Base32 ULID generator (26 chars, lexicographically sortable).
const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	ulidMu       sync.Mutex
	ulidLastMS   uint64
	ulidLastRand [10]byte
)

// NewULID mints a strictly monotonic 26-character Crockford Base32 ULID.
func NewULID(clk ports.Clock) string {
	now := time.Now().UTC()
	if clk != nil {
		now = clk.Now().UTC()
	}
	ms := uint64(now.UnixMilli())

	ulidMu.Lock()
	defer ulidMu.Unlock()

	var rnd [10]byte
	if ms <= ulidLastMS {
		ms = ulidLastMS
		rnd = ulidLastRand
		// Increment 80-bit random suffix for strict monotonicity within same ms.
		carry := true
		for i := len(rnd) - 1; i >= 0 && carry; i-- {
			rnd[i]++
			carry = rnd[i] == 0
		}
		if carry {
			ms++
			if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
				panic("platformadmin: crypto/rand unavailable: " + err.Error())
			}
		}
	} else {
		if _, err := io.ReadFull(rand.Reader, rnd[:]); err != nil {
			panic("platformadmin: crypto/rand unavailable: " + err.Error())
		}
	}
	ulidLastMS = ms
	ulidLastRand = rnd

	var raw [16]byte
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	copy(raw[6:], rnd[:])

	var out [26]byte
	out[0] = ulidAlphabet[(raw[0]&224)>>5]
	out[1] = ulidAlphabet[raw[0]&31]
	out[2] = ulidAlphabet[(raw[1]&248)>>3]
	out[3] = ulidAlphabet[((raw[1]&7)<<2)|((raw[2]&192)>>6)]
	out[4] = ulidAlphabet[(raw[2]&62)>>1]
	out[5] = ulidAlphabet[((raw[2]&1)<<4)|((raw[3]&240)>>4)]
	out[6] = ulidAlphabet[((raw[3]&15)<<1)|((raw[4]&128)>>7)]
	out[7] = ulidAlphabet[(raw[4]&124)>>2]
	out[8] = ulidAlphabet[((raw[4]&3)<<3)|((raw[5]&224)>>5)]
	out[9] = ulidAlphabet[raw[5]&31]
	out[10] = ulidAlphabet[(raw[6]&248)>>3]
	out[11] = ulidAlphabet[((raw[6]&7)<<2)|((raw[7]&192)>>6)]
	out[12] = ulidAlphabet[(raw[7]&62)>>1]
	out[13] = ulidAlphabet[((raw[7]&1)<<4)|((raw[8]&240)>>4)]
	out[14] = ulidAlphabet[((raw[8]&15)<<1)|((raw[9]&128)>>7)]
	out[15] = ulidAlphabet[(raw[9]&124)>>2]
	out[16] = ulidAlphabet[((raw[9]&3)<<3)|((raw[10]&224)>>5)]
	out[17] = ulidAlphabet[raw[10]&31]
	out[18] = ulidAlphabet[(raw[11]&248)>>3]
	out[19] = ulidAlphabet[((raw[11]&7)<<2)|((raw[12]&192)>>6)]
	out[20] = ulidAlphabet[(raw[12]&62)>>1]
	out[21] = ulidAlphabet[((raw[12]&1)<<4)|((raw[13]&240)>>4)]
	out[22] = ulidAlphabet[((raw[13]&15)<<1)|((raw[14]&128)>>7)]
	out[23] = ulidAlphabet[(raw[14]&124)>>2]
	out[24] = ulidAlphabet[((raw[14]&3)<<3)|((raw[15]&224)>>5)]
	out[25] = ulidAlphabet[raw[15]&31]
	return string(out[:])
}

// nextMonotonicAuditID returns an audit ID strictly lexicographically greater
// than prevID. When prevID is composed of Crockford Base32 characters (such as
// any standard 26-char ULID), it performs an exact +1 increment in Crockford
// Base32; otherwise it increments the rightmost digit/character to the next
// strictly greater Crockford Base32 character so ORDER BY id ASC always matches
// hash-chain append order even under cross-replica clock skew or clock steps.
func nextMonotonicAuditID(prevID string) string {
	buf := []byte(prevID)
	for i := len(buf) - 1; i >= 0; i-- {
		for j := 0; j < len(ulidAlphabet); j++ {
			if ulidAlphabet[j] > buf[i] {
				buf[i] = ulidAlphabet[j]
				for k := i + 1; k < len(buf); k++ {
					buf[k] = ulidAlphabet[0]
				}
				return string(buf)
			}
		}
	}
	return prevID + string(ulidAlphabet[0])
}
