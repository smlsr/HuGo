package ports

import (
	"context"
	"errors"
	"time"
)

// ErrPushTokenUnregistered is returned by Push.Send when the push provider
// reports that the target registration token is no longer valid and should be
// deleted by the caller.
var ErrPushTokenUnregistered = errors.New("ports: push token unregistered")

// PushPlatform identifies a supported push notification transport.
type PushPlatform string

const (
	// PushPlatformAPNs targets Apple Push Notification service for iOS and macOS.
	PushPlatformAPNs PushPlatform = "apns"
	// PushPlatformFCM targets Firebase Cloud Messaging for Android and mobile clients.
	PushPlatformFCM PushPlatform = "fcm"
	// PushPlatformWeb targets standards-based Web Push subscriptions for the PWA.
	PushPlatformWeb PushPlatform = "web"
)

// PushAction describes an interactive button attached to a push notification,
// such as approving or denying a pending approval card from a phone.
type PushAction struct {
	ID          string
	Label       string
	Destructive bool
}

// PushMessage is a single outbound push notification destined for one device token.
type PushMessage struct {
	AccountID      string
	UserID         string
	DeviceID       string
	Platform       PushPlatform
	Token          string
	Title          string
	Body           string
	Category       string
	CollapseKey    string
	IdempotencyKey string
	Data           map[string]string
	Actions        []PushAction
}

// PushReceipt confirms that a push transport accepted a PushMessage for delivery.
type PushReceipt struct {
	ProviderMessageID string
	Platform          PushPlatform
	AcceptedAt        time.Time
}

// Push delivers push notifications to registered APNs, FCM, and Web Push endpoints.
// Implementations return ErrPushTokenUnregistered when a provider rejects a token
// as permanently invalid so callers can prune the stored token record.
type Push interface {
	Send(ctx context.Context, msg PushMessage) (PushReceipt, error)
}
