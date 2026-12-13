// Package tokenpolicy provides GORM models and tenant-scoped repositories for
// platform_token_policies, token_policies, reauth_requests, and additive
// class/expiry metadata on sessions and devices (db/migrations/0019_token_policies_and_reauth.sql,
// ticket CAP-AUTH-TOKEN-TTL).
package tokenpolicy

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Canonical token classes managed by CAP-AUTH-TOKEN-TTL (AUTH-TENANCY.md §9.2).
const (
	ClassWebSession      = "web_session"
	ClassInteractiveApp  = "interactive_app"
	ClassCompanionDaemon = "companion_daemon"
	ClassSubagentWorker  = "subagent_worker"
	ClassAPIKey          = "api_key"
)

// Canonical re-authorization lifecycle statuses (SCHEMA.md §0019).
const (
	ReauthStatusPending  = "pending"
	ReauthStatusApproved = "approved"
	ReauthStatusDenied   = "denied"
	ReauthStatusConsumed = "consumed"
	ReauthStatusExpired  = "expired"
)

// AllTokenClasses lists all 5 manageable token classes in deterministic display order.
var AllTokenClasses = []string{
	ClassWebSession,
	ClassInteractiveApp,
	ClassCompanionDaemon,
	ClassSubagentWorker,
	ClassAPIKey,
}

// IsValidTokenClass reports whether class is one of the 5 canonical token classes.
func IsValidTokenClass(class string) bool {
	switch class {
	case ClassWebSession, ClassInteractiveApp, ClassCompanionDaemon, ClassSubagentWorker, ClassAPIKey:
		return true
	default:
		return false
	}
}

// IsHeadlessReauthClass reports whether class is permitted to initiate
// deterministic companion/subagent re-authorization requests (F31).
func IsHeadlessReauthClass(class string) bool {
	return class == ClassCompanionDaemon || class == ClassSubagentWorker
}

// Sentinel errors returned by the tokenpolicy store layer.
var (
	ErrInvalidCredentials = errors.New("store/tokenpolicy: invalid credentials")
	ErrExpired            = errors.New("store/tokenpolicy: reauth request expired")
	ErrConflict           = errors.New("store/tokenpolicy: reauth request already decided")
	ErrCrossTenant        = errors.New("store/tokenpolicy: cross-tenant access refused")
	ErrDuplicateIdemKey   = errors.New("store/tokenpolicy: duplicate pending idempotency key")
)

// PlatformTokenPolicy maps to table `platform_token_policies` (global scope).
type PlatformTokenPolicy struct {
	TokenClass            string    `gorm:"column:token_class;type:text;primaryKey"`
	MinAccessTTLSec       int64     `gorm:"column:min_access_ttl_sec;not null"`
	MaxAccessTTLSec       int64     `gorm:"column:max_access_ttl_sec;not null"`
	DefaultAccessTTLSec   int64     `gorm:"column:default_access_ttl_sec;not null"`
	MinMaxLifetimeSec     int64     `gorm:"column:min_max_lifetime_sec;not null"`
	MaxMaxLifetimeSec     int64     `gorm:"column:max_max_lifetime_sec;not null"`
	DefaultMaxLifetimeSec int64     `gorm:"column:default_max_lifetime_sec;not null"`
	MinIdleExpirySec      int64     `gorm:"column:min_idle_expiry_sec;not null"`
	MaxIdleExpirySec      int64     `gorm:"column:max_idle_expiry_sec;not null"`
	DefaultIdleExpirySec  int64     `gorm:"column:default_idle_expiry_sec;not null"`
	ReauthGraceSec        int64     `gorm:"column:reauth_grace_sec;not null"`
	UpdatedBy             string    `gorm:"column:updated_by;type:text;not null"`
	UpdatedAt             time.Time `gorm:"column:updated_at;not null"`
}

func (PlatformTokenPolicy) TableName() string { return "platform_token_policies" }

// TokenPolicy maps to tenant-scoped table `token_policies`.
type TokenPolicy struct {
	ID             string    `gorm:"column:id;type:char(26);primaryKey"`
	AccountID      string    `gorm:"column:account_id;type:char(26);not null;index:token_policies_acct_idx"`
	TokenClass     string    `gorm:"column:token_class;type:text;not null"`
	AccessTTLSec   int64     `gorm:"column:access_ttl_sec;not null"`
	MaxLifetimeSec int64     `gorm:"column:max_lifetime_sec;not null"`
	IdleExpirySec  int64     `gorm:"column:idle_expiry_sec;not null"`
	ReauthGraceSec int64     `gorm:"column:reauth_grace_sec;not null"`
	Version        int64     `gorm:"column:version;not null"`
	UpdatedBy      *string   `gorm:"column:updated_by;type:text"`
	UpdatedAt      time.Time `gorm:"column:updated_at;not null"`
}

func (TokenPolicy) TableName() string { return "token_policies" }

// AfterFind trims any PostgreSQL char(26) right-padding on loaded identifiers.
func (p *TokenPolicy) AfterFind(_ *gorm.DB) error {
	p.ID = strings.TrimSpace(p.ID)
	p.AccountID = strings.TrimSpace(p.AccountID)
	p.UpdatedBy = trimPtr(p.UpdatedBy)
	return nil
}

// ReauthRequest maps to tenant-scoped table `reauth_requests`.
// Plaintext poll_secret is never stored; ChallengeHash holds SHA-256 hex.
type ReauthRequest struct {
	ID              string     `gorm:"column:id;type:char(26);primaryKey"`
	AccountID       string     `gorm:"column:account_id;type:char(26);not null;index:reauth_requests_acct_idx"`
	UserID          string     `gorm:"column:user_id;type:char(26);not null"`
	TokenClass      string     `gorm:"column:token_class;type:text;not null"`
	DeviceID        *string    `gorm:"column:device_id;type:char(26)"`
	BotID           *string    `gorm:"column:bot_id;type:char(26)"`
	RunID           *string    `gorm:"column:run_id;type:text"`
	ChallengeHash   string     `gorm:"column:challenge_hash;type:text;not null"`
	IdempotencyHash *string    `gorm:"column:idempotency_hash;type:text"`
	Reason          string     `gorm:"column:reason;type:text;not null"`
	Status          string     `gorm:"column:status;type:text;not null"`
	ApprovedBy      *string    `gorm:"column:approved_by;type:text"`
	ApprovedAt      *time.Time `gorm:"column:approved_at"`
	ExpiresAt       time.Time  `gorm:"column:expires_at;not null"`
	ConsumedAt      *time.Time `gorm:"column:consumed_at"`
	CreatedAt       time.Time  `gorm:"column:created_at;not null"`
}

func (ReauthRequest) TableName() string { return "reauth_requests" }

// AfterFind trims any PostgreSQL char(26) right-padding on loaded identifiers.
func (r *ReauthRequest) AfterFind(_ *gorm.DB) error {
	r.ID = strings.TrimSpace(r.ID)
	r.AccountID = strings.TrimSpace(r.AccountID)
	r.UserID = strings.TrimSpace(r.UserID)
	r.DeviceID = trimPtr(r.DeviceID)
	r.BotID = trimPtr(r.BotID)
	r.RunID = trimPtr(r.RunID)
	r.ApprovedBy = trimPtr(r.ApprovedBy)
	r.IdempotencyHash = trimPtr(r.IdempotencyHash)
	return nil
}

// SessionExpiryMetadata holds the additive class/expiry columns on `sessions`.
type SessionExpiryMetadata struct {
	TokenClass     string
	MaxExpiresAt   *time.Time
	IdleExpiresAt  *time.Time
	LastUsedAt     *time.Time
	DeviceID       *string
	ClientLabel    *string
	ReauthRequired bool
	ReauthReason   *string
}

// DeviceExpiryMetadata holds the additive class/expiry columns on `devices`.
type DeviceExpiryMetadata struct {
	TokenClass         string
	TokenExpiresAt     *time.Time
	TokenMaxExpiresAt  *time.Time
	TokenIdleExpiresAt *time.Time
	ReauthRequired     bool
	ReauthReason       *string
}

// HashSecret returns the lowercase SHA-256 hex digest of a secret value.
func HashSecret(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewULID generates a 26-character Crockford Base32 ULID using crypto/rand.
func NewULID(now time.Time) (string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ms := uint64(now.UTC().UnixMilli())
	var entropy [10]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		return "", fmt.Errorf("store/tokenpolicy: generate ulid entropy: %w", err)
	}

	var out [26]byte
	// 48-bit timestamp -> 10 chars.
	out[0] = ulidAlphabet[(ms>>45)&0x1F]
	out[1] = ulidAlphabet[(ms>>40)&0x1F]
	out[2] = ulidAlphabet[(ms>>35)&0x1F]
	out[3] = ulidAlphabet[(ms>>30)&0x1F]
	out[4] = ulidAlphabet[(ms>>25)&0x1F]
	out[5] = ulidAlphabet[(ms>>20)&0x1F]
	out[6] = ulidAlphabet[(ms>>15)&0x1F]
	out[7] = ulidAlphabet[(ms>>10)&0x1F]
	out[8] = ulidAlphabet[(ms>>5)&0x1F]
	out[9] = ulidAlphabet[ms&0x1F]

	// 80-bit randomness -> 16 chars.
	out[10] = ulidAlphabet[(entropy[0]>>3)&0x1F]
	out[11] = ulidAlphabet[((entropy[0]<<2)|(entropy[1]>>6))&0x1F]
	out[12] = ulidAlphabet[(entropy[1]>>1)&0x1F]
	out[13] = ulidAlphabet[((entropy[1]<<4)|(entropy[2]>>4))&0x1F]
	out[14] = ulidAlphabet[((entropy[2]<<1)|(entropy[3]>>7))&0x1F]
	out[15] = ulidAlphabet[(entropy[3]>>2)&0x1F]
	out[16] = ulidAlphabet[((entropy[3]<<3)|(entropy[4]>>5))&0x1F]
	out[17] = ulidAlphabet[entropy[4]&0x1F]
	out[18] = ulidAlphabet[(entropy[5]>>3)&0x1F]
	out[19] = ulidAlphabet[((entropy[5]<<2)|(entropy[6]>>6))&0x1F]
	out[20] = ulidAlphabet[(entropy[6]>>1)&0x1F]
	out[21] = ulidAlphabet[((entropy[6]<<4)|(entropy[7]>>4))&0x1F]
	out[22] = ulidAlphabet[((entropy[7]<<1)|(entropy[8]>>7))&0x1F]
	out[23] = ulidAlphabet[(entropy[8]>>2)&0x1F]
	out[24] = ulidAlphabet[((entropy[8]<<3)|(entropy[9]>>5))&0x1F]
	out[25] = ulidAlphabet[entropy[9]&0x1F]
	return string(out[:]), nil
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	if v == "" {
		return nil
	}
	return &v
}
