package ports

import (
	"context"
	"errors"
	"time"
)

// ErrCompanionTargetUnsupported is returned when a device-scoped notification
// directly targets a headless companion endpoint. Companion devices have no
// human user present and must never receive notifications (F33, CR-017).
var ErrCompanionTargetUnsupported = errors.New("ports: companion endpoints cannot receive notifications")

// NotificationScope selects whether a universal notification fans out across
// all eligible human endpoints in an account/user or targets one human device.
type NotificationScope string

const (
	// NotificationScopeAccount delivers to all eligible human-attended endpoints
	// (`ios`, `macos`, `windows`, `android`, `web`) and skips `companion` devices.
	NotificationScopeAccount NotificationScope = "account"

	// NotificationScopeDevice delivers to one specific human-attended device and
	// rejects `companion` targets with ErrCompanionTargetUnsupported.
	NotificationScopeDevice NotificationScope = "device"
)

// Valid reports whether s is a supported NotificationScope.
func (s NotificationScope) Valid() bool {
	return s == NotificationScopeAccount || s == NotificationScopeDevice
}

// NotificationEndpointKind classifies the OS or role of a notification target.
// Human-attended endpoints (`ios`, `macos`, `windows`, `android`, `web`) may
// receive notifications; headless `companion` endpoints never do.
type NotificationEndpointKind string

const (
	NotificationEndpointKindIOS       NotificationEndpointKind = "ios"
	NotificationEndpointKindMacOS     NotificationEndpointKind = "macos"
	NotificationEndpointKindWindows   NotificationEndpointKind = "windows"
	NotificationEndpointKindAndroid   NotificationEndpointKind = "android"
	NotificationEndpointKindWeb       NotificationEndpointKind = "web"
	NotificationEndpointKindCompanion NotificationEndpointKind = "companion"
)

// Valid reports whether k is a known NotificationEndpointKind.
func (k NotificationEndpointKind) Valid() bool {
	switch k {
	case NotificationEndpointKindIOS,
		NotificationEndpointKindMacOS,
		NotificationEndpointKindWindows,
		NotificationEndpointKindAndroid,
		NotificationEndpointKindWeb,
		NotificationEndpointKindCompanion:
		return true
	default:
		return false
	}
}

// IsHumanAttended reports whether k is a human-attended endpoint eligible to
// receive universal notifications. Headless companion endpoints always return false.
func (k NotificationEndpointKind) IsHumanAttended() bool {
	switch k {
	case NotificationEndpointKindIOS,
		NotificationEndpointKindMacOS,
		NotificationEndpointKindWindows,
		NotificationEndpointKindAndroid,
		NotificationEndpointKindWeb:
		return true
	default:
		return false
	}
}

// PushPlatform maps a human-attended NotificationEndpointKind to its outbound
// push transport platform (`apns` for iOS/macOS, `fcm` for Android, `web` for
// Web and Windows desktop). Returns "" for companion or unknown kinds.
func (k NotificationEndpointKind) PushPlatform() PushPlatform {
	switch k {
	case NotificationEndpointKindIOS, NotificationEndpointKindMacOS:
		return PushPlatformAPNs
	case NotificationEndpointKindAndroid:
		return PushPlatformFCM
	case NotificationEndpointKindWeb, NotificationEndpointKindWindows:
		return PushPlatformWeb
	default:
		return ""
	}
}

// NotificationPriority classifies the urgency tier of a universal notification.
type NotificationPriority string

const (
	NotificationPriorityLow    NotificationPriority = "low"
	NotificationPriorityNormal NotificationPriority = "normal"
	NotificationPriorityHigh   NotificationPriority = "high"
	NotificationPriorityUrgent NotificationPriority = "urgent"
)

// Valid reports whether p is a known NotificationPriority.
func (p NotificationPriority) Valid() bool {
	switch p {
	case NotificationPriorityLow,
		NotificationPriorityNormal,
		NotificationPriorityHigh,
		NotificationPriorityUrgent:
		return true
	default:
		return false
	}
}

// NotificationDeliveryStatus records the per-endpoint delivery outcome for a
// universal notification.
type NotificationDeliveryStatus string

const (
	NotificationDeliveryStatusQueued           NotificationDeliveryStatus = "queued"
	NotificationDeliveryStatusDelivered        NotificationDeliveryStatus = "delivered"
	NotificationDeliveryStatusFailed           NotificationDeliveryStatus = "failed"
	NotificationDeliveryStatusSkippedCompanion NotificationDeliveryStatus = "skipped_companion"
	NotificationDeliveryStatusRead             NotificationDeliveryStatus = "read"
)

// Valid reports whether s is a known NotificationDeliveryStatus.
func (s NotificationDeliveryStatus) Valid() bool {
	switch s {
	case NotificationDeliveryStatusQueued,
		NotificationDeliveryStatusDelivered,
		NotificationDeliveryStatusFailed,
		NotificationDeliveryStatusSkippedCompanion,
		NotificationDeliveryStatusRead:
		return true
	default:
		return false
	}
}

// NotificationRequest describes a rich universal notification submitted to
// ports.Notifier.
type NotificationRequest struct {
	AccountID      string
	Scope          NotificationScope
	UserID         string
	DeviceID       string
	SenderActor    string
	Title          string
	Body           string
	IconURL        string
	ImageURL       string
	ActionURL      string
	Priority       NotificationPriority
	Category       string
	Metadata       map[string]any
	IdempotencyKey string
}

// NotificationDelivery is a per-endpoint delivery receipt recorded for one
// universal notification dispatch.
type NotificationDelivery struct {
	ID                string
	NotificationID    string
	AccountID         string
	DeviceID          string
	PushTokenID       string
	UserID            string
	EndpointKind      NotificationEndpointKind
	Platform          string
	Status            NotificationDeliveryStatus
	ProviderReceiptID string
	ErrorCode         string
	DeliveredAt       *time.Time
	ReadAt            *time.Time
	AttemptedAt       time.Time
}

// NotificationReceipt summarizes a persisted universal notification and its
// per-endpoint delivery outcomes.
type NotificationReceipt struct {
	ID                    string
	AccountID             string
	Scope                 NotificationScope
	UserID                string
	DeviceID              string
	Title                 string
	Body                  string
	IconURL               string
	ImageURL              string
	ActionURL             string
	Priority              NotificationPriority
	Category              string
	Metadata              map[string]any
	DeliveredCount        int64
	FailedCount           int64
	SkippedCompanionCount int64
	Deliveries            []NotificationDelivery
	ReadAt                *time.Time
	CreatedAt             time.Time
}

// NotificationEndpoint describes a registered device or push endpoint with
// human-endpoint notification eligibility. Headless companion endpoints always
// report EligibleForNotifications == false.
type NotificationEndpoint struct {
	AccountID                string
	DeviceID                 string
	PushTokenID              string
	UserID                   string
	DeviceName               string
	EndpointKind             NotificationEndpointKind
	EligibleForNotifications bool
	PushRegistered           bool
	PushPlatform             PushPlatform
	PushToken                string `json:"-"`
	AppVersion               string
	LastSeenAt               *time.Time
	NotificationsEnabled     bool
}

// Notifier is the universal human-endpoint notification port (F33, CR-017).
// Downstream subsystems (reauth, approvals, routines, system) depend on this
// interface rather than concrete transports.
//
// Implementations must enforce the companion-exclusion invariant:
//   - Account-wide sends fan out exclusively to human-attended endpoints
//     (`ios`, `macos`, `windows`, `android`, `web`) and skip `companion`
//     devices (incrementing SkippedCompanionCount and recording status
//     `skipped_companion`).
//   - Device-specific sends targeting a `companion` device reject immediately
//     with ErrCompanionTargetUnsupported and send zero push messages.
type Notifier interface {
	Send(ctx context.Context, req NotificationRequest) (NotificationReceipt, error)
	SendToAccount(ctx context.Context, req NotificationRequest) (NotificationReceipt, error)
	SendToDevice(ctx context.Context, deviceID string, req NotificationRequest) (NotificationReceipt, error)
}
