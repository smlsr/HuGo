// Package notify implements the universal notification service (F33,
// CAP-NOTIFY-UNIVERSAL) delivering rich payloads (`title`, `body`, `icon_url`,
// `image_url`, `action_url`, `metadata`, `priority`, `category`) strictly to
// human-attended endpoints (`ios`, `macos`, `windows`, `android`, `web`) across
// account-wide and device-specific scopes while unconditionally excluding
// headless `companion` devices.
package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	notifstore "github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-NOTIFY-UNIVERSAL.
	LogEvent = "cap.notify_universal"

	// TopicNotificationCreated is the ports.Bus topic published after persisting
	// a universal notification so live SSE/Web/Desktop clients can present it.
	TopicNotificationCreated = "notification.created"
)

var _ ports.Notifier = (*Service)(nil)

// Config configures the universal notification Service.
type Config struct {
	// Store persists notifications, deliveries, and resolves human/companion endpoints.
	Store notifstore.Store

	// Push delivers outbound push notifications (APNs, FCM, Web Push).
	// Optional when delivering purely to SSE/inbox endpoints.
	Push ports.Push

	// Bus publishes sanitized `notification.created` realtime events for Web/Desktop SSE.
	Bus ports.Bus

	// Clock supplies UTC timestamps; defaults to ports.RealClock{}.
	Clock ports.Clock

	// NewID generates 26-char ULIDs; defaults to corestore.NewULID.
	NewID func() string

	// Logger receives structured `cap.notify_universal` events (never secrets or tokens).
	Logger *slog.Logger
}

// Service implements ports.Notifier and read/inbox queries for universal
// notifications.
type Service struct {
	store  notifstore.Store
	push   ports.Push
	bus    ports.Bus
	clock  ports.Clock
	newID  func() string
	logger *slog.Logger
}

// NewService constructs a universal notification Service from cfg.
func NewService(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("notify: store is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	newID := cfg.NewID
	if newID == nil {
		newID = corestore.NewULID
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Service{
		store:  cfg.Store,
		push:   cfg.Push,
		bus:    cfg.Bus,
		clock:  clk,
		newID:  newID,
		logger: logger,
	}, nil
}

// Send dispatches req according to req.Scope (`account` or `device`).
func (s *Service) Send(ctx context.Context, req ports.NotificationRequest) (ports.NotificationReceipt, error) {
	if !req.Scope.Valid() {
		return ports.NotificationReceipt{}, &httpx.FieldError{
			Field:   "/scope",
			Message: "scope must be one of: account, device",
		}
	}
	switch req.Scope {
	case ports.NotificationScopeAccount:
		return s.SendToAccount(ctx, req)
	case ports.NotificationScopeDevice:
		return s.SendToDevice(ctx, req.DeviceID, req)
	default:
		return ports.NotificationReceipt{}, &httpx.FieldError{
			Field:   "/scope",
			Message: "scope must be one of: account, device",
		}
	}
}

// SendToAccount fans out a rich notification to all eligible human-attended
// endpoints (`ios`, `macos`, `windows`, `android`, `web`) in the account (or
// for req.UserID when set). Headless `companion` devices are strictly skipped:
// zero push messages are sent to companions, SkippedCompanionCount is
// incremented, and a `skipped_companion` delivery row is recorded.
func (s *Service) SendToAccount(ctx context.Context, req ports.NotificationRequest) (ports.NotificationReceipt, error) {
	acctID, err := resolveAccount(ctx, req.AccountID)
	if err != nil {
		return ports.NotificationReceipt{}, err
	}
	req.AccountID = acctID
	req.Scope = ports.NotificationScopeAccount

	cleanReq, err := validateAndSanitizeRequest(req)
	if err != nil {
		return ports.NotificationReceipt{}, err
	}

	tenantCtx := ports.WithAccount(ctx, acctID)

	if cleanReq.UserID != "" {
		inAcct, err := s.store.UserInAccount(tenantCtx, cleanReq.UserID)
		if err != nil {
			return ports.NotificationReceipt{}, err
		}
		if !inAcct {
			return ports.NotificationReceipt{}, ports.ErrNotFound
		}
	}

	if cleanReq.IdempotencyKey != "" {
		existing, delivs, found, err := s.store.FindByIdempotencyKey(tenantCtx, cleanReq.IdempotencyKey)
		if err != nil {
			return ports.NotificationReceipt{}, err
		}
		if found {
			return existing.ToPortReceipt(delivs), nil
		}
	}

	endpoints, err := s.store.ListEndpoints(tenantCtx, cleanReq.UserID)
	if err != nil {
		return ports.NotificationReceipt{}, err
	}

	now := s.clock.Now().UTC()
	notifID := s.newID()
	pushData := buildPushData(
		notifID,
		cleanReq.Title,
		cleanReq.IconURL,
		cleanReq.ImageURL,
		cleanReq.ActionURL,
		string(cleanReq.Priority),
		cleanReq.Category,
		cleanReq.Metadata,
	)

	var (
		deliveredCount        int64
		failedCount           int64
		skippedCompanionCount int64
		deliveries            = make([]notifstore.NotificationDelivery, 0, len(endpoints))
	)

	for _, ep := range endpoints {
		// INVARIANT: Companion endpoints MUST NEVER receive notifications.
		// Record a skipped_companion audit receipt row with NULL push_token_id,
		// NULL platform, and nullable user_id (account-scoped companion devices
		// have no user_id when scope = 'account', target_user_id IS NULL).
		if !ep.EndpointKind.IsHumanAttended() || ep.EndpointKind == ports.NotificationEndpointKindCompanion {
			skippedCompanionCount++
			deliveries = append(deliveries, notifstore.NotificationDelivery{
				ID:             s.newID(),
				AccountID:      acctID,
				NotificationID: notifID,
				PushTokenID:    nil,
				DeviceID:       strPtrIfNonEmpty(ep.DeviceID),
				UserID:         strPtrIfNonEmpty(ep.UserID),
				EndpointKind:   string(ports.NotificationEndpointKindCompanion),
				Platform:       nil,
				Status:         string(ports.NotificationDeliveryStatusSkippedCompanion),
				AttemptedAt:    now,
			})
			continue
		}

		if !ep.EligibleForNotifications {
			continue
		}
		// Human endpoint deliveries require an owning user_id (enforced by
		// notification_deliveries CHECK constraint). Skip unowned pushless
		// device rows instead of falsely attributing them to cleanReq.UserID.
		if strings.TrimSpace(ep.UserID) == "" {
			continue
		}

		deliv, ok := s.dispatchHumanEndpoint(tenantCtx, notifID, acctID, cleanReq, ep, pushData, now)
		if ok {
			deliveredCount++
		} else {
			failedCount++
		}
		deliveries = append(deliveries, deliv)
	}

	row := buildNotificationRow(notifID, acctID, cleanReq, deliveredCount, failedCount, skippedCompanionCount, now)
	persisted, persistedDelivs, err := s.store.CreateNotificationWithDeliveries(tenantCtx, row, deliveries)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) && cleanReq.IdempotencyKey != "" {
			if existing, existingDelivs, found, lookupErr := s.store.FindByIdempotencyKey(tenantCtx, cleanReq.IdempotencyKey); lookupErr == nil && found {
				return existing.ToPortReceipt(existingDelivs), nil
			}
		}
		return ports.NotificationReceipt{}, err
	}

	receipt := persisted.ToPortReceipt(persistedDelivs)
	s.publishCreatedEvent(tenantCtx, receipt)
	s.logEvent(tenantCtx, acctID, "sent_account", deliveredCount, failedCount, skippedCompanionCount)
	return receipt, nil
}

// SendToDevice delivers a rich notification to one specific human-attended
// device. Addressing a device belonging to another tenant returns
// ports.ErrNotFound. Targeting a `companion` device directly rejects
// immediately with ports.ErrCompanionTargetUnsupported and sends zero pushes.
func (s *Service) SendToDevice(ctx context.Context, deviceID string, req ports.NotificationRequest) (ports.NotificationReceipt, error) {
	acctID, err := resolveAccount(ctx, req.AccountID)
	if err != nil {
		return ports.NotificationReceipt{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ports.NotificationReceipt{}, &httpx.FieldError{
			Field:   "/device_id",
			Message: "device_id is required when scope is device",
		}
	}
	req.AccountID = acctID
	req.Scope = ports.NotificationScopeDevice
	req.DeviceID = deviceID

	cleanReq, err := validateAndSanitizeRequest(req)
	if err != nil {
		return ports.NotificationReceipt{}, err
	}

	tenantCtx := ports.WithAccount(ctx, acctID)

	if cleanReq.IdempotencyKey != "" {
		existing, delivs, found, err := s.store.FindByIdempotencyKey(tenantCtx, cleanReq.IdempotencyKey)
		if err != nil {
			return ports.NotificationReceipt{}, err
		}
		if found {
			return existing.ToPortReceipt(delivs), nil
		}
	}

	ep, err := s.store.ResolveDeviceEndpoint(tenantCtx, deviceID)
	if err != nil {
		return ports.NotificationReceipt{}, err
	}

	// INVARIANT: Direct device targeting of a companion MUST fail with
	// ErrCompanionTargetUnsupported and send ZERO push messages.
	if !ep.EndpointKind.IsHumanAttended() || ep.EndpointKind == ports.NotificationEndpointKindCompanion {
		s.logEvent(tenantCtx, acctID, "rejected_companion_target", 0, 0, 1)
		return ports.NotificationReceipt{}, ports.ErrCompanionTargetUnsupported
	}

	now := s.clock.Now().UTC()
	notifID := s.newID()

	// 1. Disabled human device or token: persist 0/0/0 notification with zero
	//    delivery rows, zero push calls, and zero realtime bus events.
	if !ep.EligibleForNotifications || !ep.NotificationsEnabled {
		cleanReq.UserID = strings.TrimSpace(ep.UserID)
		row := buildNotificationRow(notifID, acctID, cleanReq, 0, 0, 0, now)
		persisted, persistedDelivs, err := s.store.CreateNotificationWithDeliveries(tenantCtx, row, nil)
		if err != nil {
			if errors.Is(err, ports.ErrConflict) && cleanReq.IdempotencyKey != "" {
				if existing, existingDelivs, found, lookupErr := s.store.FindByIdempotencyKey(tenantCtx, cleanReq.IdempotencyKey); lookupErr == nil && found {
					return existing.ToPortReceipt(existingDelivs), nil
				}
			}
			return ports.NotificationReceipt{}, err
		}
		receipt := persisted.ToPortReceipt(persistedDelivs)
		s.logEvent(tenantCtx, acctID, "sent_device_disabled", 0, 0, 0)
		return receipt, nil
	}

	// 2. Pushless / unbound human device (no owning user_id): persist 0/0/0
	//    notification with target_user_id=NULL and zero delivery rows (so the
	//    human-row user_id CHECK constraint is never violated), then publish
	//    the realtime bus event for active SSE clients.
	if strings.TrimSpace(ep.UserID) == "" {
		cleanReq.UserID = ""
		row := buildNotificationRow(notifID, acctID, cleanReq, 0, 0, 0, now)
		persisted, persistedDelivs, err := s.store.CreateNotificationWithDeliveries(tenantCtx, row, nil)
		if err != nil {
			if errors.Is(err, ports.ErrConflict) && cleanReq.IdempotencyKey != "" {
				if existing, existingDelivs, found, lookupErr := s.store.FindByIdempotencyKey(tenantCtx, cleanReq.IdempotencyKey); lookupErr == nil && found {
					return existing.ToPortReceipt(existingDelivs), nil
				}
			}
			return ports.NotificationReceipt{}, err
		}
		receipt := persisted.ToPortReceipt(persistedDelivs)
		s.publishCreatedEvent(tenantCtx, receipt)
		s.logEvent(tenantCtx, acctID, "sent_device_unbound", 0, 0, 0)
		return receipt, nil
	}

	// 3. Bound, enabled human device: attribute target_user_id to the device
	//    token owner so private viewer scoping restricts reads to that owner.
	cleanReq.UserID = strings.TrimSpace(ep.UserID)
	pushData := buildPushData(
		notifID,
		cleanReq.Title,
		cleanReq.IconURL,
		cleanReq.ImageURL,
		cleanReq.ActionURL,
		string(cleanReq.Priority),
		cleanReq.Category,
		cleanReq.Metadata,
	)

	deliv, ok := s.dispatchHumanEndpoint(tenantCtx, notifID, acctID, cleanReq, ep, pushData, now)
	var deliveredCount, failedCount int64
	if ok {
		deliveredCount = 1
	} else {
		failedCount = 1
	}

	row := buildNotificationRow(notifID, acctID, cleanReq, deliveredCount, failedCount, 0, now)
	persisted, persistedDelivs, err := s.store.CreateNotificationWithDeliveries(tenantCtx, row, []notifstore.NotificationDelivery{deliv})
	if err != nil {
		if errors.Is(err, ports.ErrConflict) && cleanReq.IdempotencyKey != "" {
			if existing, existingDelivs, found, lookupErr := s.store.FindByIdempotencyKey(tenantCtx, cleanReq.IdempotencyKey); lookupErr == nil && found {
				return existing.ToPortReceipt(existingDelivs), nil
			}
		}
		return ports.NotificationReceipt{}, err
	}

	receipt := persisted.ToPortReceipt(persistedDelivs)
	s.publishCreatedEvent(tenantCtx, receipt)
	s.logEvent(tenantCtx, acctID, "sent_device", deliveredCount, failedCount, 0)
	return receipt, nil
}

// Get retrieves one notification and its per-endpoint delivery receipts inside
// the active tenant account, enforcing viewer visibility for private rows.
func (s *Service) Get(ctx context.Context, id string, viewer notifstore.Viewer) (ports.NotificationReceipt, error) {
	notif, delivs, err := s.store.GetNotification(ctx, id, viewer)
	if err != nil {
		return ports.NotificationReceipt{}, err
	}
	return notif.ToPortReceipt(delivs), nil
}

// List returns paginated notifications visible to opts.Viewer inside the active
// tenant account.
func (s *Service) List(ctx context.Context, opts notifstore.ListNotificationsOpts) (ports.Page[ports.NotificationReceipt], error) {
	page, err := s.store.ListNotifications(ctx, opts)
	if err != nil {
		return ports.Page[ports.NotificationReceipt]{}, err
	}
	items := make([]ports.NotificationReceipt, len(page.Items))
	for i, n := range page.Items {
		items[i] = n.ToPortReceipt(nil)
	}
	return ports.Page[ports.NotificationReceipt]{
		Items:      items,
		NextCursor: page.NextCursor,
	}, nil
}

// MarkRead idempotently marks a viewer-visible notification as read inside the
// active tenant account.
func (s *Service) MarkRead(ctx context.Context, id string, viewer notifstore.Viewer) (ports.NotificationReceipt, error) {
	notif, delivs, err := s.store.MarkRead(ctx, id, viewer, s.clock.Now().UTC())
	if err != nil {
		return ports.NotificationReceipt{}, err
	}
	return notif.ToPortReceipt(delivs), nil
}

// ListEndpoints returns registered human and companion endpoints annotated with
// human-endpoint eligibility (`companion` always reports EligibleForNotifications: false).
func (s *Service) ListEndpoints(ctx context.Context, userID string) ([]ports.NotificationEndpoint, error) {
	endpoints, err := s.store.ListEndpoints(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range endpoints {
		if !endpoints[i].EndpointKind.IsHumanAttended() || endpoints[i].EndpointKind == ports.NotificationEndpointKindCompanion {
			endpoints[i].EndpointKind = ports.NotificationEndpointKindCompanion
			endpoints[i].EligibleForNotifications = false
			endpoints[i].PushRegistered = false
		}
		endpoints[i].PushToken = ""
	}
	return endpoints, nil
}

func (s *Service) dispatchHumanEndpoint(
	ctx context.Context,
	notifID, acctID string,
	req ports.NotificationRequest,
	ep ports.NotificationEndpoint,
	pushData map[string]string,
	now time.Time,
) (notifstore.NotificationDelivery, bool) {
	platform := ep.PushPlatform
	if platform == "" {
		platform = ep.EndpointKind.PushPlatform()
	}
	userID := strings.TrimSpace(ep.UserID)

	deliv := notifstore.NotificationDelivery{
		ID:             s.newID(),
		AccountID:      acctID,
		NotificationID: notifID,
		PushTokenID:    strPtrIfNonEmpty(ep.PushTokenID),
		DeviceID:       strPtrIfNonEmpty(ep.DeviceID),
		UserID:         strPtrIfNonEmpty(userID),
		EndpointKind:   string(ep.EndpointKind),
		Platform:       strPtrIfNonEmpty(string(platform)),
		AttemptedAt:    now,
	}

	// If a concrete push transport and token exist, dispatch via ports.Push.
	if s.push != nil && ep.PushToken != "" {
		msg := ports.PushMessage{
			AccountID:      acctID,
			UserID:         ep.UserID,
			DeviceID:       ep.DeviceID,
			Platform:       platform,
			Token:          ep.PushToken,
			Title:          req.Title,
			Body:           req.Body,
			Category:       req.Category,
			IdempotencyKey: notifID + ":" + ep.DeviceID + ":" + ep.PushTokenID,
			Data:           pushData,
		}
		receipt, err := s.push.Send(ctx, msg)
		if err != nil {
			errCode := "push_delivery_failed"
			if errors.Is(err, ports.ErrPushTokenUnregistered) {
				errCode = httpx.CodePushTokenUnregistered
			}
			deliv.Status = string(ports.NotificationDeliveryStatusFailed)
			deliv.ErrorCode = &errCode
			return deliv, false
		}
		deliveredAt := receipt.AcceptedAt
		if deliveredAt.IsZero() {
			deliveredAt = now
		}
		deliveredAt = deliveredAt.UTC()
		deliv.Status = string(ports.NotificationDeliveryStatusDelivered)
		deliv.ProviderReceiptID = strPtrIfNonEmpty(receipt.ProviderMessageID)
		deliv.DeliveredAt = &deliveredAt
		return deliv, true
	}

	// Human endpoint without external push token (e.g. active Web/Desktop SSE client):
	// deliver via inbox + realtime SSE bus.
	deliveredAt := now
	deliv.Status = string(ports.NotificationDeliveryStatusDelivered)
	deliv.DeliveredAt = &deliveredAt
	return deliv, true
}

func (s *Service) publishCreatedEvent(ctx context.Context, receipt ports.NotificationReceipt) {
	if s.bus == nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"type":                    TopicNotificationCreated,
		"notification_id":         receipt.ID,
		"account_id":              receipt.AccountID,
		"scope":                   receipt.Scope,
		"user_id":                 receipt.UserID,
		"device_id":               receipt.DeviceID,
		"title":                   receipt.Title,
		"body":                    receipt.Body,
		"icon_url":                receipt.IconURL,
		"image_url":               receipt.ImageURL,
		"action_url":              receipt.ActionURL,
		"priority":                receipt.Priority,
		"category":                receipt.Category,
		"metadata":                receipt.Metadata,
		"delivered_count":         receipt.DeliveredCount,
		"skipped_companion_count": receipt.SkippedCompanionCount,
		"created_at":              receipt.CreatedAt.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return
	}
	_ = s.bus.Publish(ctx, TopicNotificationCreated, payload)
}

func (s *Service) logEvent(ctx context.Context, accountID, outcome string, delivered, failed, skippedCompanions int64) {
	if s.logger == nil {
		return
	}
	s.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("outcome", outcome),
		slog.Int64("delivered_count", delivered),
		slog.Int64("failed_count", failed),
		slog.Int64("skipped_companion_count", skippedCompanions),
	)
}

func resolveAccount(ctx context.Context, explicit string) (string, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		return s, nil
	}
	return ports.RequireAccount(ctx)
}

func validateAndSanitizeRequest(req ports.NotificationRequest) (ports.NotificationRequest, error) {
	out := req
	out.Title = strings.TrimSpace(req.Title)
	if out.Title == "" || len(out.Title) > MaxTitleLength {
		return ports.NotificationRequest{}, &httpx.FieldError{
			Field:   "/title",
			Message: fmt.Sprintf("title is required and must be 1..%d characters", MaxTitleLength),
		}
	}

	out.Body = strings.TrimSpace(req.Body)
	if out.Body == "" || len(out.Body) > MaxBodyLength {
		return ports.NotificationRequest{}, &httpx.FieldError{
			Field:   "/body",
			Message: fmt.Sprintf("body is required and must be 1..%d characters", MaxBodyLength),
		}
	}

	if out.Priority == "" {
		out.Priority = ports.NotificationPriorityNormal
	} else if !out.Priority.Valid() {
		return ports.NotificationRequest{}, &httpx.FieldError{
			Field:   "/priority",
			Message: "priority must be one of: low, normal, high, urgent",
		}
	}

	out.Category = strings.TrimSpace(req.Category)
	if len(out.Category) > MaxCategoryLength || containsControlChar(out.Category) {
		return ports.NotificationRequest{}, &httpx.FieldError{
			Field:   "/category",
			Message: fmt.Sprintf("category must be at most %d characters without control characters", MaxCategoryLength),
		}
	}

	var err error
	if out.IconURL, err = ValidateMediaURL(req.IconURL, "/icon_url"); err != nil {
		return ports.NotificationRequest{}, err
	}
	if out.ImageURL, err = ValidateMediaURL(req.ImageURL, "/image_url"); err != nil {
		return ports.NotificationRequest{}, err
	}
	if out.ActionURL, err = ValidateActionURL(req.ActionURL, "/action_url"); err != nil {
		return ports.NotificationRequest{}, err
	}

	out.UserID = strings.TrimSpace(req.UserID)
	out.DeviceID = strings.TrimSpace(req.DeviceID)
	switch out.Scope {
	case ports.NotificationScopeAccount:
		// Account scope never persists a device target (avoids device FK existence oracle).
		out.DeviceID = ""
		if out.UserID != "" && !isValidIDShape(out.UserID) {
			return ports.NotificationRequest{}, &httpx.FieldError{
				Field:   "/user_id",
				Message: "user_id must be a 26-character uppercase alphanumeric identifier",
			}
		}
	case ports.NotificationScopeDevice:
		// Device scope derives target_user_id from the resolved device token owner.
		out.UserID = ""
		if out.DeviceID == "" || !isValidIDShape(out.DeviceID) {
			return ports.NotificationRequest{}, &httpx.FieldError{
				Field:   "/device_id",
				Message: "device_id must be a 26-character uppercase alphanumeric identifier",
			}
		}
	}
	out.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	out.Metadata = ScrubMetadata(req.Metadata)
	return out, nil
}

func buildNotificationRow(
	notifID, acctID string,
	req ports.NotificationRequest,
	delivered, failed, skipped int64,
	now time.Time,
) notifstore.Notification {
	meta := notifstore.JSONMap{}
	if len(req.Metadata) > 0 {
		meta = notifstore.JSONMap(req.Metadata)
	}
	return notifstore.Notification{
		ID:                    notifID,
		AccountID:             acctID,
		Scope:                 string(req.Scope),
		TargetUserID:          strPtrIfNonEmpty(req.UserID),
		TargetDeviceID:        strPtrIfNonEmpty(req.DeviceID),
		SenderActor:           req.SenderActor,
		Title:                 req.Title,
		Body:                  req.Body,
		IconURL:               strPtrIfNonEmpty(req.IconURL),
		ImageURL:              strPtrIfNonEmpty(req.ImageURL),
		ActionURL:             strPtrIfNonEmpty(req.ActionURL),
		Metadata:              meta,
		Priority:              string(req.Priority),
		Category:              strPtrIfNonEmpty(req.Category),
		IdempotencyKey:        strPtrIfNonEmpty(req.IdempotencyKey),
		DeliveredCount:        delivered,
		FailedCount:           failed,
		SkippedCompanionCount: skipped,
		CreatedAt:             now,
	}
}

func strPtrIfNonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}
