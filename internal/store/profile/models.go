// Package profile implements the dual-dialect (PostgreSQL 17 and pure-Go
// SQLite) GORM persistence store for CAP-USER-PROFILE (CR-017, S44):
//   - user profile reads and partial updates over the expanded `users` table
//     (`db/migrations/0021_user_profiles.sql`);
//   - sanitized linked OIDC authentication method projection (`users` +
//     `oidc_providers`, never selecting `secret_ref` or `idp_subject`);
//   - active session/token listing with opaque ULID cursor pagination and
//     idempotent tenant+user-scoped revocation (never selecting `refresh_hash`).
package profile

import (
	"time"
)

// PatchField represents an optional field in a partial profile update.
// When Set is false, the field is left unchanged. When Set is true and Value
// is nil, the column is cleared to SQL NULL.
type PatchField[T any] struct {
	Set   bool
	Value *T
}

// NotificationPreferencesRecord holds the JSONB notification_preferences
// document persisted on users.notification_preferences.
type NotificationPreferencesRecord struct {
	ReauthAlerts    *bool   `json:"reauth_alerts,omitempty"`
	ApprovalAlerts  *bool   `json:"approval_alerts,omitempty"`
	SystemAlerts    *bool   `json:"system_alerts,omitempty"`
	QuietHoursStart *string `json:"quiet_hours_start,omitempty"`
	QuietHoursEnd   *string `json:"quiet_hours_end,omitempty"`
}

// ProfileRecord is the canonical projection of a user's profile from `users`.
// Canonical login Email is read-only and never mutated by UpdateProfile.
type ProfileRecord struct {
	UserID                  string
	Email                   string
	DisplayName             *string
	FirstName               *string
	LastName                *string
	Age                     *int
	PhoneNumber             *string
	HasPassword             bool
	AvatarURL               *string
	Locale                  *string
	Timezone                *string
	Bio                     *string
	JobTitle                *string
	NotificationPreferences *NotificationPreferencesRecord
	ProfileVersion          int64
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

// ProfilePatch carries validated mutable profile fields for UpdateProfile.
// Email is intentionally absent because canonical login email is read-only.
type ProfilePatch struct {
	DisplayName             PatchField[string]
	FirstName               PatchField[string]
	LastName                PatchField[string]
	Age                     PatchField[int]
	PhoneNumber             PatchField[string]
	AvatarURL               PatchField[string]
	Locale                  PatchField[string]
	Timezone                PatchField[string]
	Bio                     PatchField[string]
	JobTitle                PatchField[string]
	NotificationPreferences *NotificationPreferencesRecord
	HasNotificationPrefs    bool
}

// AuthMethodRecord is a sanitized linked OIDC/SSO identity projection.
// It never includes OIDC client secrets, secret_ref, or raw IdP subject hashes.
type AuthMethodRecord struct {
	ID             string
	IDP            string
	ProviderPreset string
	Email          string
	Verified       bool
	LinkedAt       time.Time
	LastUsedAt     *time.Time
}

// TokenSummaryRecord is a sanitized active session/token projection.
// It never includes refresh_hash or raw bearer secrets.
type TokenSummaryRecord struct {
	ID             string
	TokenClass     string
	Label          string
	EndpointKind   *string
	DeviceID       *string
	CreatedAt      time.Time
	LastUsedAt     *time.Time
	ExpiresAt      time.Time
	IdleExpiresAt  *time.Time
	MaxExpiresAt   *time.Time
	ReauthRequired bool
}

// TokenListOpts controls cursor pagination for ListTokens.
type TokenListOpts struct {
	AfterID string
	Limit   int
}

// TokenPage holds one page of active TokenSummaryRecord rows plus an optional
// NextAfterID ULID cursor token when more rows exist.
type TokenPage struct {
	Items       []TokenSummaryRecord
	NextAfterID string
}
