// Package loopback provides dual-dialect (PostgreSQL 17 and pure-Go SQLite)
// GORM persistence for web-login-first app authentication handoffs
// (`db/migrations/0018_auth_web_loopback.sql`, ticket CAP-AUTH-WEB-LOOPBACK).
package loopback

import (
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	// StatusPending indicates the app started the handoff and awaits browser sign-in.
	StatusPending = "pending"

	// StatusCompleted indicates the signed-in browser bound an account and minted
	// single-use exchange_code and manual_code hashes.
	StatusCompleted = "completed"

	// StatusConsumed indicates the single-use code was atomically exchanged for a Session.
	StatusConsumed = "consumed"

	// StatusExpired indicates the handoff elapsed before completion or exchange.
	StatusExpired = "expired"

	// LogEvent is the structured slog event emitted by internal/store/loopback.
	LogEvent = "db.auth_loopback"
)

// AppAuthHandoff maps to the global pre-auth `auth_handoffs` table created
// by `db/migrations/0018_auth_web_loopback.sql`.
//
// Plaintext `handoff_key`, `exchange_code`, and `manual_code` values are NEVER
// stored; only lowercase hex SHA-256 digests are persisted.
type AppAuthHandoff struct {
	ID                  string     `gorm:"column:id;type:char(26);primaryKey" json:"id"`
	ClientKind          string     `gorm:"column:client_kind;type:text;not null" json:"client_kind"`
	CallbackMode        string     `gorm:"column:callback_mode;type:text;not null" json:"callback_mode"`
	CallbackURL         *string    `gorm:"column:callback_url;type:text" json:"callback_url,omitempty"`
	LoopbackPort        *int       `gorm:"column:loopback_port;type:integer" json:"loopback_port,omitempty"`
	CodeChallenge       string     `gorm:"column:code_challenge;type:text;not null" json:"-"`
	CodeChallengeMethod string     `gorm:"column:code_challenge_method;type:text;not null;default:S256" json:"code_challenge_method"`
	State               string     `gorm:"column:state;type:text;not null" json:"-"`
	HandoffKeyHash      string     `gorm:"column:handoff_key_hash;type:text;not null" json:"-"`
	TokenClass          string     `gorm:"column:token_class;type:text;not null;default:interactive_app" json:"token_class"`
	DeviceName          *string    `gorm:"column:device_name;type:text" json:"device_name,omitempty"`
	EndpointKind        *string    `gorm:"column:endpoint_kind;type:text" json:"endpoint_kind,omitempty"`
	AppVersion          *string    `gorm:"column:app_version;type:text" json:"app_version,omitempty"`
	ExchangeCodeHash    *string    `gorm:"column:exchange_code_hash;type:text;uniqueIndex" json:"-"`
	ManualCodeHash      *string    `gorm:"column:manual_code_hash;type:text;uniqueIndex" json:"-"`
	AccountID           *string    `gorm:"column:account_id;type:char(26)" json:"account_id,omitempty"`
	UserID              *string    `gorm:"column:user_id;type:char(26)" json:"user_id,omitempty"`
	Status              string     `gorm:"column:status;type:text;not null;default:pending" json:"status"`
	ExpiresAt           time.Time  `gorm:"column:expires_at;not null" json:"expires_at"`
	CompletedAt         *time.Time `gorm:"column:completed_at" json:"completed_at,omitempty"`
	ConsumedAt          *time.Time `gorm:"column:consumed_at" json:"consumed_at,omitempty"`
	CreatedAt           time.Time  `gorm:"column:created_at;not null" json:"created_at"`
}

// TableName returns the canonical SQL table name.
func (AppAuthHandoff) TableName() string {
	return "auth_handoffs"
}

// AfterFind trims PostgreSQL `char(26)` space padding and normalizes timestamps
// to UTC microsecond precision.
func (h *AppAuthHandoff) AfterFind(_ *gorm.DB) error {
	h.ID = strings.TrimSpace(h.ID)
	if h.AccountID != nil {
		trimmed := strings.TrimSpace(*h.AccountID)
		h.AccountID = &trimmed
	}
	if h.UserID != nil {
		trimmed := strings.TrimSpace(*h.UserID)
		h.UserID = &trimmed
	}
	h.ExpiresAt = h.ExpiresAt.UTC().Truncate(time.Microsecond)
	h.CreatedAt = h.CreatedAt.UTC().Truncate(time.Microsecond)
	if h.CompletedAt != nil {
		t := h.CompletedAt.UTC().Truncate(time.Microsecond)
		h.CompletedAt = &t
	}
	if h.ConsumedAt != nil {
		t := h.ConsumedAt.UTC().Truncate(time.Microsecond)
		h.ConsumedAt = &t
	}
	return nil
}

// LogValue redacts all sensitive cryptographic/CSRF fields if a handoff is ever
// passed to structured logging.
func (h AppAuthHandoff) LogValue() slog.Value {
	acct := ""
	if h.AccountID != nil {
		acct = *h.AccountID
	}
	return slog.GroupValue(
		slog.String("id", h.ID),
		slog.String("client_kind", h.ClientKind),
		slog.String("callback_mode", h.CallbackMode),
		slog.String("token_class", h.TokenClass),
		slog.String("account_id", acct),
		slog.String("status", h.Status),
		slog.String("code_challenge", "[REDACTED]"),
		slog.String("state", "[REDACTED]"),
		slog.String("handoff_key_hash", "[REDACTED]"),
		slog.String("exchange_code_hash", "[REDACTED]"),
		slog.String("manual_code_hash", "[REDACTED]"),
	)
}
