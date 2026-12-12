package notify_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/notify"
	notifstore "github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

const (
	testAcmeAccount   = "01J00000000000000000000010"
	testGlobexAccount = "01J00000000000000000000020"
	testOwnerUserID   = "01J00000000000000000000001"
)

func seedAcmeAndGlobexEndpoints(store *notifstore.MemoryStore) {
	humanEndpoints := []ports.NotificationEndpoint{
		{
			DeviceID:             "01J00000000000000000000101",
			PushTokenID:          "01J00000000000000000000201",
			UserID:               testOwnerUserID,
			DeviceName:           "MacBook Pro",
			EndpointKind:         ports.NotificationEndpointKindMacOS,
			PushRegistered:       true,
			PushPlatform:         ports.PushPlatformAPNs,
			PushToken:            "apns-macos-token-1",
			NotificationsEnabled: true,
		},
		{
			DeviceID:             "01J00000000000000000000102",
			PushTokenID:          "01J00000000000000000000202",
			UserID:               testOwnerUserID,
			DeviceName:           "iPhone",
			EndpointKind:         ports.NotificationEndpointKindIOS,
			PushRegistered:       true,
			PushPlatform:         ports.PushPlatformAPNs,
			PushToken:            "apns-ios-token-2",
			NotificationsEnabled: true,
		},
		{
			DeviceID:             "01J00000000000000000000103",
			PushTokenID:          "01J00000000000000000000203",
			UserID:               testOwnerUserID,
			DeviceName:           "Windows Workstation",
			EndpointKind:         ports.NotificationEndpointKindWindows,
			PushRegistered:       true,
			PushPlatform:         ports.PushPlatformWeb,
			PushToken:            "web-windows-token-3",
			NotificationsEnabled: true,
		},
		{
			DeviceID:             "01J00000000000000000000104",
			PushTokenID:          "01J00000000000000000000204",
			UserID:               testOwnerUserID,
			DeviceName:           "Pixel Android",
			EndpointKind:         ports.NotificationEndpointKindAndroid,
			PushRegistered:       true,
			PushPlatform:         ports.PushPlatformFCM,
			PushToken:            "fcm-android-token-4",
			NotificationsEnabled: true,
		},
		{
			DeviceID:             "01J00000000000000000000106",
			PushTokenID:          "01J00000000000000000000206",
			UserID:               testOwnerUserID,
			DeviceName:           "Chrome Web",
			EndpointKind:         ports.NotificationEndpointKindWeb,
			PushRegistered:       true,
			PushPlatform:         ports.PushPlatformWeb,
			PushToken:            "web-chrome-token-6",
			NotificationsEnabled: true,
		},
		{
			DeviceID:             "01J00000000000000000000105",
			UserID:               testOwnerUserID,
			DeviceName:           "Atlas box",
			EndpointKind:         ports.NotificationEndpointKindCompanion,
			NotificationsEnabled: false,
		},
	}
	for _, ep := range humanEndpoints {
		store.RegisterEndpoint(testAcmeAccount, ep)
	}
	store.RegisterEndpoint(testGlobexAccount, ports.NotificationEndpoint{
		DeviceID:             "01J00000000000000000000199",
		PushTokenID:          "01J00000000000000000000299",
		UserID:               "01J00000000000000000000002",
		DeviceName:           "Globex iPhone",
		EndpointKind:         ports.NotificationEndpointKindIOS,
		PushRegistered:       true,
		PushPlatform:         ports.PushPlatformAPNs,
		PushToken:            "apns-globex-token-99",
		NotificationsEnabled: true,
	})
}

func TestAC1_AccountWideRichFanoutHumanEndpointsOnly(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := notifstore.NewMemoryStore(clk)
	seedAcmeAndGlobexEndpoints(store)
	pushFake := miscfakes.NewPush()
	busFake := corefakes.NewMemoryBus(clk)

	sub, err := busFake.Subscribe(context.Background(), notify.TopicNotificationCreated)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Unsubscribe()

	svc, err := notify.NewService(notify.Config{
		Store: store,
		Push:  pushFake,
		Bus:   busFake,
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), testAcmeAccount)
	receipt, err := svc.Send(ctx, ports.NotificationRequest{
		Scope:     ports.NotificationScopeAccount,
		UserID:    testOwnerUserID,
		Title:     "Companion re-authorization required",
		Body:      "Atlas Companion Box token expired.",
		IconURL:   "https://hugo.localtest.me/assets/icons/reauth.png",
		ImageURL:  "https://hugo.localtest.me/assets/cards/atlas.png",
		ActionURL: "hugo://settings/profile?reauth=1",
		Priority:  ports.NotificationPriorityUrgent,
		Category:  "reauth",
		Metadata: map[string]any{
			"reauth_request_id": "01J00000000000000000000701",
			"api_key":           "sk-should-be-redacted-12345",
		},
	})
	if err != nil {
		t.Fatalf("Send(account): %v", err)
	}

	if receipt.DeliveredCount != 5 {
		t.Errorf("DeliveredCount = %d, want 5", receipt.DeliveredCount)
	}
	if receipt.SkippedCompanionCount != 1 {
		t.Errorf("SkippedCompanionCount = %d, want 1", receipt.SkippedCompanionCount)
	}
	if len(receipt.Deliveries) != 6 {
		t.Fatalf("Deliveries len = %d, want 6 (5 delivered + 1 skipped_companion)", len(receipt.Deliveries))
	}

	// Verify secret scrubbing in metadata.
	if got := receipt.Metadata["api_key"]; got != "[REDACTED]" {
		t.Errorf("metadata.api_key = %v, want [REDACTED]", got)
	}
	if got := receipt.Metadata["reauth_request_id"]; got != "01J00000000000000000000701" {
		t.Errorf("metadata.reauth_request_id = %v, want preserved", got)
	}

	// Verify exactly 5 pushes were sent (all 5 human kinds, zero companion).
	sentPushes := pushFake.Sent()
	if len(sentPushes) != 5 {
		t.Fatalf("pushFake.Sent() len = %d, want 5", len(sentPushes))
	}
	for _, msg := range sentPushes {
		if msg.DeviceID == "01J00000000000000000000105" {
			t.Fatalf("companion device received push message: %+v", msg)
		}
		if msg.Data["icon_url"] != "https://hugo.localtest.me/assets/icons/reauth.png" {
			t.Errorf("push missing icon_url: %+v", msg.Data)
		}
		if msg.Data["image_url"] != "https://hugo.localtest.me/assets/cards/atlas.png" {
			t.Errorf("push missing image_url: %+v", msg.Data)
		}
		if msg.Data["action_url"] != "hugo://settings/profile?reauth=1" {
			t.Errorf("push missing action_url: %+v", msg.Data)
		}
		if msg.Data["meta.api_key"] != "[REDACTED]" {
			t.Errorf("push leaked unredacted secret metadata: %+v", msg.Data)
		}
	}

	// Verify companion delivery row has status skipped_companion.
	foundSkipped := false
	for _, d := range receipt.Deliveries {
		if d.DeviceID == "01J00000000000000000000105" {
			foundSkipped = true
			if d.EndpointKind != ports.NotificationEndpointKindCompanion {
				t.Errorf("companion delivery kind = %q, want companion", d.EndpointKind)
			}
			if d.Status != ports.NotificationDeliveryStatusSkippedCompanion {
				t.Errorf("companion delivery status = %q, want skipped_companion", d.Status)
			}
		}
	}
	if !foundSkipped {
		t.Error("expected a skipped_companion delivery row for Atlas box")
	}

	// Verify SSE bus event published.
	select {
	case msg := <-sub.Messages():
		if msg.Topic != notify.TopicNotificationCreated {
			t.Errorf("bus topic = %q, want %q", msg.Topic, notify.TopicNotificationCreated)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for notification.created bus event")
	}
}

func TestAC2_DeviceSpecificHumanDeliveryAndCompanionRejection(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := notifstore.NewMemoryStore(clk)
	seedAcmeAndGlobexEndpoints(store)
	pushFake := miscfakes.NewPush()

	svc, err := notify.NewService(notify.Config{
		Store: store,
		Push:  pushFake,
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), testAcmeAccount)

	// Device-specific send to iOS delivers strictly to that single device.
	receipt, err := svc.SendToDevice(ctx, "01J00000000000000000000102", ports.NotificationRequest{
		Title:    "Approval needed",
		Body:     "Tap to review.",
		Priority: ports.NotificationPriorityHigh,
		Category: "approval",
	})
	if err != nil {
		t.Fatalf("SendToDevice(ios): %v", err)
	}
	if receipt.DeliveredCount != 1 || receipt.SkippedCompanionCount != 0 || receipt.DeviceID != "01J00000000000000000000102" {
		t.Fatalf("unexpected iOS receipt: %+v", receipt)
	}
	if len(pushFake.Sent()) != 1 || pushFake.Sent()[0].DeviceID != "01J00000000000000000000102" {
		t.Fatalf("expected exactly 1 push to iOS device, got %+v", pushFake.Sent())
	}

	pushFake.Reset()

	// Device-specific send targeting companion MUST fail with ErrCompanionTargetUnsupported and send 0 pushes.
	if _, err := svc.SendToDevice(ctx, "01J00000000000000000000105", ports.NotificationRequest{
		Title: "Should fail",
		Body:  "Companions never receive notifications.",
	}); !errors.Is(err, ports.ErrCompanionTargetUnsupported) {
		t.Fatalf("SendToDevice(companion) err = %v, want ErrCompanionTargetUnsupported", err)
	}
	if len(pushFake.Sent()) != 0 {
		t.Fatalf("expected 0 pushes on companion rejection, got %d", len(pushFake.Sent()))
	}
}

func TestAC3_TenantIsolationAndUnsafeURLRejection(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := notifstore.NewMemoryStore(clk)
	seedAcmeAndGlobexEndpoints(store)
	pushFake := miscfakes.NewPush()

	svc, err := notify.NewService(notify.Config{
		Store: store,
		Push:  pushFake,
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	acmeCtx := ports.WithAccount(context.Background(), testAcmeAccount)

	// Cross-tenant device target returns ErrNotFound.
	if _, err := svc.SendToDevice(acmeCtx, "01J00000000000000000000199", ports.NotificationRequest{
		Title: "Cross-tenant probe",
		Body:  "Must not leak.",
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant SendToDevice err = %v, want ErrNotFound", err)
	}

	// Unsafe URLs are rejected.
	for _, tc := range []ports.NotificationRequest{
		{Scope: ports.NotificationScopeAccount, Title: "Bad icon", Body: "x", IconURL: "javascript:alert(1)"},
		{Scope: ports.NotificationScopeAccount, Title: "Bad image", Body: "x", ImageURL: "data:image/png;base64,AAAA"},
		{Scope: ports.NotificationScopeAccount, Title: "Bad action", Body: "x", ActionURL: "javascript:void(0)"},
	} {
		if _, err := svc.Send(acmeCtx, tc); !errors.Is(err, ports.ErrInvalidInput) {
			t.Errorf("Send(%+v) err = %v, want ErrInvalidInput", tc, err)
		}
	}

	// ListEndpoints marks companion ineligible and strips raw push tokens.
	eps, err := svc.ListEndpoints(acmeCtx, testOwnerUserID)
	if err != nil {
		t.Fatalf("ListEndpoints: %v", err)
	}
	for _, ep := range eps {
		if ep.PushToken != "" {
			t.Errorf("ListEndpoints leaked raw push token for device %s", ep.DeviceID)
		}
		if ep.DeviceID == "01J00000000000000000000105" && ep.EligibleForNotifications {
			t.Error("companion endpoint reported EligibleForNotifications=true")
		}
	}
}
