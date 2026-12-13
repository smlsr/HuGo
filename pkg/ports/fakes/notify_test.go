package fakes_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/fakes"
)

func TestNotifierFakeCompanionExclusion(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	n := fakes.NewNotifier(clk)

	const acct = "01J00000000000000000000010"
	const user = "01J00000000000000000000001"

	for _, ep := range []ports.NotificationEndpoint{
		{DeviceID: "dev-ios", UserID: user, EndpointKind: ports.NotificationEndpointKindIOS, NotificationsEnabled: true, PushRegistered: true},
		{DeviceID: "dev-macos", UserID: user, EndpointKind: ports.NotificationEndpointKindMacOS, NotificationsEnabled: true, PushRegistered: true},
		{DeviceID: "dev-win", UserID: user, EndpointKind: ports.NotificationEndpointKindWindows, NotificationsEnabled: true, PushRegistered: true},
		{DeviceID: "dev-and", UserID: user, EndpointKind: ports.NotificationEndpointKindAndroid, NotificationsEnabled: true, PushRegistered: true},
		{DeviceID: "dev-web", UserID: user, EndpointKind: ports.NotificationEndpointKindWeb, NotificationsEnabled: true, PushRegistered: true},
		{DeviceID: "dev-comp", UserID: user, EndpointKind: ports.NotificationEndpointKindCompanion, NotificationsEnabled: true},
	} {
		n.RegisterEndpoint(acct, ep)
	}

	ctx := ports.WithAccount(context.Background(), acct)

	// Account-wide fanout delivers to all 5 human endpoints and skips companion.
	receipt, err := n.SendToAccount(ctx, ports.NotificationRequest{
		UserID:   user,
		Title:    "Re-auth needed",
		Body:     "Approve companion re-auth.",
		Priority: ports.NotificationPriorityUrgent,
		Category: "reauth",
	})
	if err != nil {
		t.Fatalf("SendToAccount: %v", err)
	}
	if receipt.DeliveredCount != 5 {
		t.Errorf("DeliveredCount = %d, want 5", receipt.DeliveredCount)
	}
	if receipt.SkippedCompanionCount != 1 {
		t.Errorf("SkippedCompanionCount = %d, want 1", receipt.SkippedCompanionCount)
	}
	if n.DeliveredToCompanionCount() != 0 {
		t.Errorf("DeliveredToCompanionCount = %d, want 0", n.DeliveredToCompanionCount())
	}

	// Device-specific send to iOS succeeds with 1 delivery.
	devReceipt, err := n.SendToDevice(ctx, "dev-ios", ports.NotificationRequest{
		Title: "Device alert",
		Body:  "Only iPhone should receive this.",
	})
	if err != nil {
		t.Fatalf("SendToDevice(ios): %v", err)
	}
	if devReceipt.DeliveredCount != 1 || devReceipt.DeviceID != "dev-ios" {
		t.Errorf("unexpected device receipt: %+v", devReceipt)
	}

	// Device-specific send targeting companion MUST fail with ErrCompanionTargetUnsupported.
	if _, err := n.SendToDevice(ctx, "dev-comp", ports.NotificationRequest{
		Title: "Blocked",
		Body:  "Should never send",
	}); !errors.Is(err, ports.ErrCompanionTargetUnsupported) {
		t.Fatalf("SendToDevice(companion) err = %v, want ErrCompanionTargetUnsupported", err)
	}
	if n.DeliveredToCompanionCount() != 0 {
		t.Errorf("DeliveredToCompanionCount = %d, want 0", n.DeliveredToCompanionCount())
	}
}
