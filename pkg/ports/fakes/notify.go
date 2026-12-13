// Package fakes provides thread-safe in-memory recording fakes for universal
// cross-cutting ports such as ports.Notifier (CAP-NOTIFY-UNIVERSAL).
package fakes

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var _ ports.Notifier = (*Notifier)(nil)

// Notifier is a thread-safe recording fake implementing ports.Notifier with
// built-in companion-exclusion enforcement and inspection helpers for
// downstream callers (`reauth`, `approvals`, `routines`, `system`).
type Notifier struct {
	mu         sync.Mutex
	seq        int
	delivSeq   int
	clock      ports.Clock
	endpoints  map[string][]ports.NotificationEndpoint // keyed by accountID
	sent       []ports.NotificationRequest
	receipts   []ports.NotificationReceipt
	deliveries []ports.NotificationDelivery
	sendErr    error
}

// NewNotifier returns a new recording Notifier fake. If clock is nil,
// ports.RealClock{} is used.
func NewNotifier(clock ports.Clock) *Notifier {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &Notifier{
		clock:     clock,
		endpoints: make(map[string][]ports.NotificationEndpoint),
	}
}

// RegisterEndpoint registers a human or companion endpoint for accountID so
// account-wide and device-specific sends can be tested deterministically.
func (f *Notifier) RegisterEndpoint(accountID string, ep ports.NotificationEndpoint) {
	f.mu.Lock()
	defer f.mu.Unlock()

	ep.AccountID = accountID
	if ep.EndpointKind == ports.NotificationEndpointKindCompanion {
		ep.EligibleForNotifications = false
		ep.NotificationsEnabled = false
	} else if ep.EndpointKind.IsHumanAttended() && ep.NotificationsEnabled {
		ep.EligibleForNotifications = true
	}
	f.endpoints[accountID] = append(f.endpoints[accountID], ep)
}

// SetSendError injects an error returned by subsequent Send calls. Pass nil to clear.
func (f *Notifier) SetSendError(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sendErr = err
}

// Send dispatches req according to req.Scope (`account` or `device`).
func (f *Notifier) Send(ctx context.Context, req ports.NotificationRequest) (ports.NotificationReceipt, error) {
	if err := ctx.Err(); err != nil {
		return ports.NotificationReceipt{}, err
	}
	switch req.Scope {
	case ports.NotificationScopeDevice:
		return f.SendToDevice(ctx, req.DeviceID, req)
	case ports.NotificationScopeAccount, "":
		req.Scope = ports.NotificationScopeAccount
		return f.SendToAccount(ctx, req)
	default:
		return ports.NotificationReceipt{}, fmt.Errorf("%w: unsupported scope %q", ports.ErrInvalidInput, req.Scope)
	}
}

// SendToAccount fans out req to all eligible human endpoints in the caller's
// account, skipping companion endpoints and incrementing SkippedCompanionCount.
func (f *Notifier) SendToAccount(ctx context.Context, req ports.NotificationRequest) (ports.NotificationReceipt, error) {
	if err := ctx.Err(); err != nil {
		return ports.NotificationReceipt{}, err
	}
	acctID := resolveAccountID(ctx, req.AccountID)
	if acctID == "" {
		return ports.NotificationReceipt{}, ports.ErrMissingAccount
	}
	req.AccountID = acctID
	req.Scope = ports.NotificationScopeAccount
	if req.Priority == "" {
		req.Priority = ports.NotificationPriorityNormal
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.sendErr != nil {
		return ports.NotificationReceipt{}, f.sendErr
	}

	now := f.clock.Now().UTC()
	f.seq++
	notifID := fmt.Sprintf("fake-notif-%d", f.seq)

	var (
		delivered int64
		skipped   int64
		delivs    []ports.NotificationDelivery
	)

	for _, ep := range f.endpoints[acctID] {
		if req.UserID != "" && ep.UserID != "" && ep.UserID != req.UserID {
			continue
		}
		if !ep.EndpointKind.IsHumanAttended() {
			skipped++
			f.delivSeq++
			d := ports.NotificationDelivery{
				ID:             fmt.Sprintf("fake-deliv-%d", f.delivSeq),
				NotificationID: notifID,
				AccountID:      acctID,
				DeviceID:       ep.DeviceID,
				UserID:         ep.UserID,
				EndpointKind:   ports.NotificationEndpointKindCompanion,
				Status:         ports.NotificationDeliveryStatusSkippedCompanion,
				AttemptedAt:    now,
			}
			delivs = append(delivs, d)
			f.deliveries = append(f.deliveries, d)
			continue
		}
		if !ep.EligibleForNotifications && !ep.NotificationsEnabled {
			continue
		}
		delivered++
		f.delivSeq++
		deliveredAt := now
		d := ports.NotificationDelivery{
			ID:                fmt.Sprintf("fake-deliv-%d", f.delivSeq),
			NotificationID:    notifID,
			AccountID:         acctID,
			DeviceID:          ep.DeviceID,
			PushTokenID:       ep.PushTokenID,
			UserID:            ep.UserID,
			EndpointKind:      ep.EndpointKind,
			Platform:          string(ep.EndpointKind.PushPlatform()),
			Status:            ports.NotificationDeliveryStatusDelivered,
			ProviderReceiptID: fmt.Sprintf("fake-receipt-%d", f.delivSeq),
			DeliveredAt:       &deliveredAt,
			AttemptedAt:       now,
		}
		delivs = append(delivs, d)
		f.deliveries = append(f.deliveries, d)
	}

	receipt := ports.NotificationReceipt{
		ID:                    notifID,
		AccountID:             acctID,
		Scope:                 ports.NotificationScopeAccount,
		UserID:                req.UserID,
		Title:                 req.Title,
		Body:                  req.Body,
		IconURL:               req.IconURL,
		ImageURL:              req.ImageURL,
		ActionURL:             req.ActionURL,
		Priority:              req.Priority,
		Category:              req.Category,
		Metadata:              cloneAnyMap(req.Metadata),
		DeliveredCount:        delivered,
		SkippedCompanionCount: skipped,
		Deliveries:            slices.Clone(delivs),
		CreatedAt:             now,
	}

	f.sent = append(f.sent, cloneNotificationRequest(req))
	f.receipts = append(f.receipts, cloneNotificationReceipt(receipt))
	return receipt, nil
}

// SendToDevice delivers req to one human-attended device. Targeting a companion
// device returns ports.ErrCompanionTargetUnsupported with zero deliveries.
func (f *Notifier) SendToDevice(ctx context.Context, deviceID string, req ports.NotificationRequest) (ports.NotificationReceipt, error) {
	if err := ctx.Err(); err != nil {
		return ports.NotificationReceipt{}, err
	}
	acctID := resolveAccountID(ctx, req.AccountID)
	if acctID == "" {
		return ports.NotificationReceipt{}, ports.ErrMissingAccount
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ports.NotificationReceipt{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	req.AccountID = acctID
	req.Scope = ports.NotificationScopeDevice
	req.DeviceID = deviceID
	if req.Priority == "" {
		req.Priority = ports.NotificationPriorityNormal
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	if f.sendErr != nil {
		return ports.NotificationReceipt{}, f.sendErr
	}

	var (
		target ports.NotificationEndpoint
		found  bool
	)
	for _, ep := range f.endpoints[acctID] {
		if ep.DeviceID == deviceID {
			target = ep
			found = true
			break
		}
	}
	if !found {
		return ports.NotificationReceipt{}, ports.ErrNotFound
	}
	if !target.EndpointKind.IsHumanAttended() {
		return ports.NotificationReceipt{}, ports.ErrCompanionTargetUnsupported
	}

	now := f.clock.Now().UTC()
	f.seq++
	notifID := fmt.Sprintf("fake-notif-%d", f.seq)
	f.delivSeq++
	deliveredAt := now
	deliv := ports.NotificationDelivery{
		ID:                fmt.Sprintf("fake-deliv-%d", f.delivSeq),
		NotificationID:    notifID,
		AccountID:         acctID,
		DeviceID:          target.DeviceID,
		PushTokenID:       target.PushTokenID,
		UserID:            target.UserID,
		EndpointKind:      target.EndpointKind,
		Platform:          string(target.EndpointKind.PushPlatform()),
		Status:            ports.NotificationDeliveryStatusDelivered,
		ProviderReceiptID: fmt.Sprintf("fake-receipt-%d", f.delivSeq),
		DeliveredAt:       &deliveredAt,
		AttemptedAt:       now,
	}

	receipt := ports.NotificationReceipt{
		ID:                    notifID,
		AccountID:             acctID,
		Scope:                 ports.NotificationScopeDevice,
		UserID:                req.UserID,
		DeviceID:              deviceID,
		Title:                 req.Title,
		Body:                  req.Body,
		IconURL:               req.IconURL,
		ImageURL:              req.ImageURL,
		ActionURL:             req.ActionURL,
		Priority:              req.Priority,
		Category:              req.Category,
		Metadata:              cloneAnyMap(req.Metadata),
		DeliveredCount:        1,
		SkippedCompanionCount: 0,
		Deliveries:            []ports.NotificationDelivery{deliv},
		CreatedAt:             now,
	}

	f.sent = append(f.sent, cloneNotificationRequest(req))
	f.deliveries = append(f.deliveries, deliv)
	f.receipts = append(f.receipts, cloneNotificationReceipt(receipt))
	return receipt, nil
}

// Sent returns a copy of every accepted NotificationRequest in call order.
func (f *Notifier) Sent() []ports.NotificationRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.NotificationRequest, len(f.sent))
	for i, req := range f.sent {
		out[i] = cloneNotificationRequest(req)
	}
	return out
}

// Receipts returns a copy of all emitted NotificationReceipts in call order.
func (f *Notifier) Receipts() []ports.NotificationReceipt {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([]ports.NotificationReceipt, len(f.receipts))
	for i, r := range f.receipts {
		out[i] = cloneNotificationReceipt(r)
	}
	return out
}

// DeliveriesForDevice returns all recorded deliveries for deviceID.
func (f *Notifier) DeliveriesForDevice(deviceID string) []ports.NotificationDelivery {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []ports.NotificationDelivery
	for _, d := range f.deliveries {
		if d.DeviceID == deviceID {
			out = append(out, d)
		}
	}
	return out
}

// DeliveredToCompanionCount returns the number of non-skipped deliveries sent
// to any companion endpoint. Must always be 0 under the companion-exclusion invariant.
func (f *Notifier) DeliveredToCompanionCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	count := 0
	for _, d := range f.deliveries {
		if d.EndpointKind == ports.NotificationEndpointKindCompanion && d.Status != ports.NotificationDeliveryStatusSkippedCompanion {
			count++
		}
	}
	return count
}

// Reset clears recorded sends, receipts, deliveries, endpoints, and injected errors.
func (f *Notifier) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.seq = 0
	f.delivSeq = 0
	clear(f.endpoints)
	f.sent = nil
	f.receipts = nil
	f.deliveries = nil
	f.sendErr = nil
}

func resolveAccountID(ctx context.Context, explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if acct, ok := ports.AccountFromContext(ctx); ok {
		return strings.TrimSpace(acct)
	}
	return ""
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	return maps.Clone(in)
}

func cloneNotificationRequest(req ports.NotificationRequest) ports.NotificationRequest {
	cp := req
	cp.Metadata = cloneAnyMap(req.Metadata)
	return cp
}

func cloneNotificationReceipt(r ports.NotificationReceipt) ports.NotificationReceipt {
	cp := r
	cp.Metadata = cloneAnyMap(r.Metadata)
	cp.Deliveries = slices.Clone(r.Deliveries)
	return cp
}
