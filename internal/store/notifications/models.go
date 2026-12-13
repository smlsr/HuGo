// Package notifications provides GORM models and dual-dialect (PostgreSQL 17
// and pure-Go SQLite) tenant-scoped persistence for universal notifications
// (`notifications`, `notification_deliveries`, and enriched `devices` /
// `push_tokens` endpoint eligibility; migration 0022_universal_notifications.sql).
package notifications

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialect identifies the SQL backend targeted by SQLStore.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// JSONMap stores a JSON object backed by jsonb on PostgreSQL and TEXT on SQLite.
type JSONMap map[string]any

// Value implements driver.Valuer. Nil or empty maps serialize as "{}".
func (m JSONMap) Value() (driver.Value, error) {
	if len(m) == 0 {
		return "{}", nil
	}
	raw, err := json.Marshal(map[string]any(m))
	if err != nil {
		return nil, fmt.Errorf("notifications: marshal JSONMap: %w", err)
	}
	return string(raw), nil
}

// Scan implements sql.Scanner for both []byte (Postgres jsonb) and string (SQLite TEXT).
func (m *JSONMap) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*m = JSONMap{}
		return nil
	case []byte:
		if len(v) == 0 {
			*m = JSONMap{}
			return nil
		}
		var out map[string]any
		if err := json.Unmarshal(v, &out); err != nil {
			return fmt.Errorf("notifications: unmarshal JSONMap: %w", err)
		}
		if out == nil {
			out = map[string]any{}
		}
		*m = JSONMap(out)
		return nil
	case string:
		if strings.TrimSpace(v) == "" {
			*m = JSONMap{}
			return nil
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(v), &out); err != nil {
			return fmt.Errorf("notifications: unmarshal JSONMap: %w", err)
		}
		if out == nil {
			out = map[string]any{}
		}
		*m = JSONMap(out)
		return nil
	default:
		return fmt.Errorf("notifications: unsupported JSONMap scan type %T", src)
	}
}

// GormDBDataType selects jsonb on PostgreSQL and text on SQLite.
func (JSONMap) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db != nil && db.Dialector != nil && db.Dialector.Name() == string(DialectPostgres) {
		return "jsonb"
	}
	return "text"
}

// Notification maps the tenant-scoped `notifications` table (0022_universal_notifications.sql).
type Notification struct {
	ID                    string     `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID             string     `gorm:"column:account_id;not null;type:char(26);index:idx_notifications_account_created" json:"account_id"`
	Scope                 string     `gorm:"column:scope;not null" json:"scope"`
	TargetUserID          *string    `gorm:"column:target_user_id;type:char(26)" json:"target_user_id,omitempty"`
	TargetDeviceID        *string    `gorm:"column:target_device_id;type:char(26)" json:"target_device_id,omitempty"`
	SenderActor           string     `gorm:"column:sender_actor;not null" json:"sender_actor"`
	Title                 string     `gorm:"column:title;not null" json:"title"`
	Body                  string     `gorm:"column:body;not null" json:"body"`
	IconURL               *string    `gorm:"column:icon_url" json:"icon_url,omitempty"`
	ImageURL              *string    `gorm:"column:image_url" json:"image_url,omitempty"`
	ActionURL             *string    `gorm:"column:action_url" json:"action_url,omitempty"`
	Metadata              JSONMap    `gorm:"column:metadata;not null" json:"metadata"`
	Priority              string     `gorm:"column:priority;not null" json:"priority"`
	Category              *string    `gorm:"column:category" json:"category,omitempty"`
	IdempotencyKey        *string    `gorm:"column:idempotency_key" json:"idempotency_key,omitempty"`
	DeliveredCount        int64      `gorm:"column:delivered_count;not null" json:"delivered_count"`
	FailedCount           int64      `gorm:"column:failed_count;not null" json:"failed_count"`
	SkippedCompanionCount int64      `gorm:"column:skipped_companion_count;not null" json:"skipped_companion_count"`
	ReadAt                *time.Time `gorm:"column:read_at" json:"read_at,omitempty"`
	CreatedAt             time.Time  `gorm:"column:created_at;not null" json:"created_at"`
}

func (Notification) TableName() string { return "notifications" }

func (n *Notification) normalize() {
	n.ID = trimBPChar(n.ID)
	n.AccountID = trimBPChar(n.AccountID)
	n.TargetUserID = trimBPCharPtr(n.TargetUserID)
	n.TargetDeviceID = trimBPCharPtr(n.TargetDeviceID)
	n.IconURL = cloneStringPtr(n.IconURL)
	n.ImageURL = cloneStringPtr(n.ImageURL)
	n.ActionURL = cloneStringPtr(n.ActionURL)
	n.Category = cloneStringPtr(n.Category)
	n.IdempotencyKey = cloneStringPtr(n.IdempotencyKey)
	if n.Metadata == nil {
		n.Metadata = JSONMap{}
	} else {
		n.Metadata = JSONMap(maps.Clone(n.Metadata))
	}
	n.ReadAt = normTimePtr(n.ReadAt)
	n.CreatedAt = normTime(n.CreatedAt)
}

func (n *Notification) AfterFind(_ *gorm.DB) error {
	n.normalize()
	return nil
}

// NotificationDelivery maps the tenant-scoped `notification_deliveries` table.
type NotificationDelivery struct {
	ID                string     `gorm:"column:id;primaryKey;type:char(26)" json:"id"`
	AccountID         string     `gorm:"column:account_id;not null;type:char(26)" json:"account_id"`
	NotificationID    string     `gorm:"column:notification_id;not null;type:char(26)" json:"notification_id"`
	PushTokenID       *string    `gorm:"column:push_token_id;type:char(26)" json:"push_token_id,omitempty"`
	DeviceID          *string    `gorm:"column:device_id;type:char(26)" json:"device_id,omitempty"`
	UserID            *string    `gorm:"column:user_id;type:char(26)" json:"user_id,omitempty"`
	EndpointKind      string     `gorm:"column:endpoint_kind;not null" json:"endpoint_kind"`
	Platform          *string    `gorm:"column:platform" json:"platform,omitempty"`
	Status            string     `gorm:"column:status;not null" json:"status"`
	ProviderReceiptID *string    `gorm:"column:provider_receipt_id" json:"provider_receipt_id,omitempty"`
	ErrorCode         *string    `gorm:"column:error_code" json:"error_code,omitempty"`
	DeliveredAt       *time.Time `gorm:"column:delivered_at" json:"delivered_at,omitempty"`
	ReadAt            *time.Time `gorm:"column:read_at" json:"read_at,omitempty"`
	AttemptedAt       time.Time  `gorm:"column:attempted_at;not null" json:"attempted_at"`
}

func (NotificationDelivery) TableName() string { return "notification_deliveries" }

func (d *NotificationDelivery) normalize() {
	d.ID = trimBPChar(d.ID)
	d.AccountID = trimBPChar(d.AccountID)
	d.NotificationID = trimBPChar(d.NotificationID)
	d.PushTokenID = trimBPCharPtr(d.PushTokenID)
	d.DeviceID = trimBPCharPtr(d.DeviceID)
	d.UserID = trimBPCharPtr(d.UserID)
	d.Platform = cloneStringPtr(d.Platform)
	d.ProviderReceiptID = cloneStringPtr(d.ProviderReceiptID)
	d.ErrorCode = cloneStringPtr(d.ErrorCode)
	d.DeliveredAt = normTimePtr(d.DeliveredAt)
	d.ReadAt = normTimePtr(d.ReadAt)
	d.AttemptedAt = normTime(d.AttemptedAt)
}

func (d *NotificationDelivery) AfterFind(_ *gorm.DB) error {
	d.normalize()
	return nil
}

// ToPortDelivery converts a NotificationDelivery row to pkg/ports.NotificationDelivery.
func (d NotificationDelivery) ToPortDelivery() ports.NotificationDelivery {
	out := ports.NotificationDelivery{
		ID:             d.ID,
		NotificationID: d.NotificationID,
		AccountID:      d.AccountID,
		EndpointKind:   ports.NotificationEndpointKind(d.EndpointKind),
		Status:         ports.NotificationDeliveryStatus(d.Status),
		DeliveredAt:    normTimePtr(d.DeliveredAt),
		ReadAt:         normTimePtr(d.ReadAt),
		AttemptedAt:    normTime(d.AttemptedAt),
	}
	if d.Platform != nil {
		out.Platform = *d.Platform
	}
	if d.DeviceID != nil {
		out.DeviceID = *d.DeviceID
	}
	if d.PushTokenID != nil {
		out.PushTokenID = *d.PushTokenID
	}
	if d.UserID != nil {
		out.UserID = *d.UserID
	}
	if d.ProviderReceiptID != nil {
		out.ProviderReceiptID = *d.ProviderReceiptID
	}
	if d.ErrorCode != nil {
		out.ErrorCode = *d.ErrorCode
	}
	return out
}

// FromPortDelivery converts a pkg/ports.NotificationDelivery to a DB row.
func FromPortDelivery(d ports.NotificationDelivery) NotificationDelivery {
	row := NotificationDelivery{
		ID:             d.ID,
		AccountID:      d.AccountID,
		NotificationID: d.NotificationID,
		EndpointKind:   string(d.EndpointKind),
		Status:         string(d.Status),
		DeliveredAt:    normTimePtr(d.DeliveredAt),
		ReadAt:         normTimePtr(d.ReadAt),
		AttemptedAt:    normTime(d.AttemptedAt),
	}
	if d.Platform != "" {
		v := d.Platform
		row.Platform = &v
	}
	if d.DeviceID != "" {
		v := d.DeviceID
		row.DeviceID = &v
	}
	if d.PushTokenID != "" {
		v := d.PushTokenID
		row.PushTokenID = &v
	}
	if d.UserID != "" {
		v := d.UserID
		row.UserID = &v
	}
	if d.ProviderReceiptID != "" {
		v := d.ProviderReceiptID
		row.ProviderReceiptID = &v
	}
	if d.ErrorCode != "" {
		v := d.ErrorCode
		row.ErrorCode = &v
	}
	return row
}

// ToPortReceipt converts Notification + deliveries to pkg/ports.NotificationReceipt.
func (n Notification) ToPortReceipt(deliveries []NotificationDelivery) ports.NotificationReceipt {
	out := ports.NotificationReceipt{
		ID:                    n.ID,
		AccountID:             n.AccountID,
		Scope:                 ports.NotificationScope(n.Scope),
		Title:                 n.Title,
		Body:                  n.Body,
		Priority:              ports.NotificationPriority(n.Priority),
		DeliveredCount:        n.DeliveredCount,
		FailedCount:           n.FailedCount,
		SkippedCompanionCount: n.SkippedCompanionCount,
		ReadAt:                normTimePtr(n.ReadAt),
		CreatedAt:             normTime(n.CreatedAt),
	}
	if n.TargetUserID != nil {
		out.UserID = *n.TargetUserID
	}
	if n.TargetDeviceID != nil {
		out.DeviceID = *n.TargetDeviceID
	}
	if n.IconURL != nil {
		out.IconURL = *n.IconURL
	}
	if n.ImageURL != nil {
		out.ImageURL = *n.ImageURL
	}
	if n.ActionURL != nil {
		out.ActionURL = *n.ActionURL
	}
	if n.Category != nil {
		out.Category = *n.Category
	}
	if len(n.Metadata) > 0 {
		out.Metadata = maps.Clone(map[string]any(n.Metadata))
	}
	if len(deliveries) > 0 {
		out.Deliveries = make([]ports.NotificationDelivery, len(deliveries))
		for i, d := range deliveries {
			out.Deliveries[i] = d.ToPortDelivery()
		}
	}
	return out
}

// Viewer identifies the caller reading or mutating notifications so private
// user-targeted notifications (`target_user_id IS NOT NULL`) are visible only
// to their owning user. An empty UserID (e.g. API-key or local hugod callers)
// is restricted strictly to account-wide notifications (`target_user_id IS NULL`).
type Viewer struct {
	UserID string
}

// ListNotificationsOpts filters and paginates tenant-scoped notification queries.
type ListNotificationsOpts struct {
	Viewer     Viewer
	UnreadOnly bool
	Cursor     string
	Limit      int
}

func trimBPChar(s string) string {
	return strings.TrimRight(s, " ")
}

func trimBPCharPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := trimBPChar(*s)
	return &v
}

func cloneStringPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := *s
	return &v
}

func normTime(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC().Truncate(time.Microsecond)
}

func normTimePtr(tp *time.Time) *time.Time {
	if tp == nil {
		return nil
	}
	t := normTime(*tp)
	return &t
}

// classifyEndpointKind resolves the canonical NotificationEndpointKind from a
// device's `kind` and optional `endpoint_kind` columns. Any device with
// `kind == "companion"` or `endpoint_kind == "companion"` ALWAYS resolves to
// NotificationEndpointKindCompanion so headless companions can never receive
// notifications.
func classifyEndpointKind(deviceKind string, deviceEndpointKind *string, tokenEndpointKind *string, pushPlatform string) ports.NotificationEndpointKind {
	if strings.EqualFold(strings.TrimSpace(deviceKind), "companion") {
		return ports.NotificationEndpointKindCompanion
	}
	if deviceEndpointKind != nil {
		k := ports.NotificationEndpointKind(strings.ToLower(strings.TrimSpace(*deviceEndpointKind)))
		if k == ports.NotificationEndpointKindCompanion {
			return ports.NotificationEndpointKindCompanion
		}
		if k.Valid() {
			return k
		}
	}
	if tokenEndpointKind != nil {
		k := ports.NotificationEndpointKind(strings.ToLower(strings.TrimSpace(*tokenEndpointKind)))
		normPlatform := strings.ToLower(strings.TrimSpace(pushPlatform))
		if k.IsHumanAttended() && (normPlatform == "" || k.PushPlatform() == ports.PushPlatform(normPlatform)) {
			return k
		}
	}
	switch strings.ToLower(strings.TrimSpace(pushPlatform)) {
	case string(ports.PushPlatformAPNs):
		return ports.NotificationEndpointKindIOS
	case string(ports.PushPlatformFCM):
		return ports.NotificationEndpointKindAndroid
	case string(ports.PushPlatformWeb):
		return ports.NotificationEndpointKindWeb
	}
	if strings.EqualFold(strings.TrimSpace(deviceKind), "server") {
		return ports.NotificationEndpointKindCompanion
	}
	return ports.NotificationEndpointKindWeb
}
