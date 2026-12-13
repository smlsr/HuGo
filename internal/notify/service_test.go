package notify_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/notify"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	notifstore "github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

const (
	testAcmeAccount   = "01J0000000000000000000ACME"
	testGlobexAccount = "01J0000000000000000000GLOB"
	testOwnerUserID   = "01J00000000000000000ACME01"
	testMemberUserID  = "01J00000000000000000ACME03"
	testGlobexUserID  = "01J00000000000000000GLOB01"
	testCompanionID   = "01J0SEED000000000000DEV002"
	testPushlessDevID = "01J0SEED000000000000DEV001"
)

func seedAcmeAndGlobexEndpoints(store *notifstore.MemoryStore) {
	store.AddMember(testAcmeAccount, testOwnerUserID)
	store.AddMember(testAcmeAccount, testMemberUserID)
	store.AddMember(testGlobexAccount, testGlobexUserID)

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
			// Pushless human host device with no owner (UserID == "").
			// Must NOT be falsely attributed during user-scoped account fanout.
			DeviceID:             testPushlessDevID,
			DeviceName:           "acme-host-01",
			EndpointKind:         ports.NotificationEndpointKindWeb,
			PushRegistered:       false,
			NotificationsEnabled: true,
		},
		{
			DeviceID:             testCompanionID,
			DeviceName:           "acme-companion-01",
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
		UserID:               testGlobexUserID,
		DeviceName:           "Globex iPhone",
		EndpointKind:         ports.NotificationEndpointKindIOS,
		PushRegistered:       true,
		PushPlatform:         ports.PushPlatformAPNs,
		PushToken:            "apns-globex-token-99",
		NotificationsEnabled: true,
	})
}

func openSQLiteServiceHarness(t *testing.T, clk ports.Clock) (*notify.Service, *notifstore.SQLStore, *corestore.Store, *miscfakes.Push, *corefakes.MemoryBus) {
	t.Helper()
	ctx := context.Background()
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     ":memory:",
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("open core sqlite: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("migrate core sqlite: %v", err)
	}
	if _, err := cs.SQLDB().ExecContext(ctx, `CREATE TABLE IF NOT EXISTS devices (
		id TEXT NOT NULL PRIMARY KEY,
		account_id TEXT NOT NULL,
		name TEXT NOT NULL,
		kind TEXT NOT NULL,
		public_key BLOB NOT NULL,
		version TEXT,
		last_seen_at DATETIME,
		revoked_at DATETIME,
		created_at DATETIME NOT NULL
	);`); err != nil {
		t.Fatalf("create devices table: %v", err)
	}
	if err := notifstore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	now := clk.Now().UTC()
	for _, a := range []corestore.Account{
		{ID: testAcmeAccount, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: testGlobexAccount, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, a); err != nil {
			t.Fatalf("put account %s: %v", a.Slug, err)
		}
	}
	for _, u := range []corestore.User{
		{ID: testOwnerUserID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: testMemberUserID, Email: "member@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: testGlobexUserID, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := cs.Users().Put(ctx, u); err != nil {
			t.Fatalf("put user %s: %v", u.Email, err)
		}
	}
	for _, m := range []struct{ id, acct, user string }{
		{"01J00000000000000000MEM001", testAcmeAccount, testOwnerUserID},
		{"01J00000000000000000MEM002", testAcmeAccount, testMemberUserID},
		{"01J00000000000000000MEM003", testGlobexAccount, testGlobexUserID},
	} {
		if _, err := cs.SQLDB().ExecContext(ctx,
			`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			m.id, m.acct, m.user, now,
		); err != nil {
			t.Fatalf("insert membership: %v", err)
		}
	}

	ns, err := notifstore.OpenGORM(cs.DB(), notifstore.WithClock(clk))
	if err != nil {
		t.Fatalf("OpenGORM: %v", err)
	}
	pushFake := miscfakes.NewPush()
	busFake := corefakes.NewMemoryBus(clk)
	svc, err := notify.NewService(notify.Config{
		Store: ns,
		Push:  pushFake,
		Bus:   busFake,
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc, ns, cs, pushFake, busFake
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
	// Supply a foreign device_id alongside scope: account to verify account scope
	// forces DeviceID="" (never persisting TargetDeviceID or leaking FK existence).
	receipt, err := svc.Send(ctx, ports.NotificationRequest{
		Scope:     ports.NotificationScopeAccount,
		UserID:    testOwnerUserID,
		DeviceID:  "01J00000000000000000000199",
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

	if receipt.DeviceID != "" {
		t.Errorf("account-scope receipt.DeviceID = %q, want empty (TargetDeviceID must be nil)", receipt.DeviceID)
	}
	if receipt.DeliveredCount != 5 {
		t.Errorf("DeliveredCount = %d, want 5 (unowned pushless host device must not be attributed)", receipt.DeliveredCount)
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

	// Verify exactly 5 pushes were sent (all 5 human kinds, zero companion, zero pushless unowned).
	sentPushes := pushFake.Sent()
	if len(sentPushes) != 5 {
		t.Fatalf("pushFake.Sent() len = %d, want 5", len(sentPushes))
	}
	for _, msg := range sentPushes {
		if msg.DeviceID == testCompanionID {
			t.Fatalf("companion device received push message: %+v", msg)
		}
		if msg.DeviceID == testPushlessDevID {
			t.Fatalf("unowned pushless device received push message: %+v", msg)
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

	// Verify companion delivery row has status skipped_companion and unowned pushless device was skipped.
	foundSkipped := false
	for _, d := range receipt.Deliveries {
		if d.DeviceID == testPushlessDevID {
			t.Errorf("unowned pushless device %s falsely received a delivery row: %+v", testPushlessDevID, d)
		}
		if d.DeviceID == testCompanionID {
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
		t.Error("expected a skipped_companion delivery row for acme-companion-01")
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

	// Device-specific send ignores any client-supplied user_id and sets target to the device owner.
	receipt, err := svc.SendToDevice(ctx, "01J00000000000000000000102", ports.NotificationRequest{
		UserID:   testMemberUserID, // client spoofed user_id must be ignored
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
	if receipt.UserID != testOwnerUserID {
		t.Fatalf("device-scope receipt.UserID = %q, want device owner %q", receipt.UserID, testOwnerUserID)
	}
	if len(pushFake.Sent()) != 1 || pushFake.Sent()[0].DeviceID != "01J00000000000000000000102" {
		t.Fatalf("expected exactly 1 push to iOS device, got %+v", pushFake.Sent())
	}

	pushFake.Reset()

	// Device-specific send targeting companion MUST fail with ErrCompanionTargetUnsupported and send 0 pushes.
	if _, err := svc.SendToDevice(ctx, testCompanionID, ports.NotificationRequest{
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

	// Cross-tenant user (canonical ID with L/O outside Crockford base32) returns ErrNotFound (404, NOT 422).
	if _, err := svc.Send(acmeCtx, ports.NotificationRequest{
		Scope:  ports.NotificationScopeAccount,
		UserID: testGlobexUserID,
		Title:  "Cross-tenant user probe",
		Body:   "Must return 404 not_found.",
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant user Send(account) err = %v, want ErrNotFound", err)
	}

	// Malformed user_id returns 422 FieldError pointing to /user_id.
	_, badUserErr := svc.Send(acmeCtx, ports.NotificationRequest{
		Scope:  ports.NotificationScopeAccount,
		UserID: "not-a-ulid",
		Title:  "Malformed user id",
		Body:   "Should fail validation.",
	})
	var fe *httpx.FieldError
	if !errors.Is(badUserErr, ports.ErrInvalidInput) || !errors.As(badUserErr, &fe) || fe.Pointer() != "/user_id" {
		t.Fatalf("malformed user_id err = %v, want FieldError on /user_id", badUserErr)
	}

	// Malformed device_id returns 422 FieldError pointing to /device_id.
	_, badDevErr := svc.Send(acmeCtx, ports.NotificationRequest{
		Scope:    ports.NotificationScopeDevice,
		DeviceID: "bad-device-id",
		Title:    "Malformed device id",
		Body:     "Should fail validation.",
	})
	fe = nil
	if !errors.Is(badDevErr, ports.ErrInvalidInput) || !errors.As(badDevErr, &fe) || fe.Pointer() != "/device_id" {
		t.Fatalf("malformed device_id err = %v, want FieldError on /device_id", badDevErr)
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
		if ep.DeviceID == testCompanionID && ep.EligibleForNotifications {
			t.Error("companion endpoint reported EligibleForNotifications=true")
		}
	}
}

func TestAC4_DisabledUnboundDevicesAndTokenPrioritySQLite(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	svc, _, cs, pushFake, busFake := openSQLiteServiceHarness(t, clk)

	ctx := context.Background()
	now := clk.Now().UTC()
	acmeCtx := ports.WithAccount(ctx, testAcmeAccount)

	sub, err := busFake.Subscribe(ctx, notify.TopicNotificationCreated)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer sub.Unsubscribe()

	// Seed:
	// 1) Pushless / unbound human device (DEV001) — no push_tokens row.
	// 2) Disabled human device (DEV003) — notifications_enabled = 0, with an enabled token.
	// 3) Enabled human device (DEV004) with ONLY a disabled token.
	// 4) Enabled human device (DEV005) with an OLDER enabled token + a NEWER disabled token.
	const (
		devUnbound  = testPushlessDevID
		devDisabled = "01J00000000000000000000103"
		devTokOff   = "01J00000000000000000000104"
		devPriority = "01J00000000000000000000106"
	)
	for _, d := range []struct {
		id, name, epKind string
		enabled          int
	}{
		{devUnbound, "acme-host-01", "macos", 1},
		{devDisabled, "Muted Laptop", "macos", 0},
		{devTokOff, "Muted iPhone", "ios", 1},
		{devPriority, "Primary iPhone", "ios", 1},
	} {
		if _, err := cs.SQLDB().ExecContext(ctx,
			`INSERT INTO devices (id, account_id, name, kind, public_key, endpoint_kind, notifications_enabled, created_at) VALUES (?, ?, ?, 'desktop', ?, ?, ?, ?)`,
			d.id, testAcmeAccount, d.name, []byte("pk"), d.epKind, d.enabled, now,
		); err != nil {
			t.Fatalf("insert device %s: %v", d.id, err)
		}
	}
	for _, pt := range []struct {
		id, devID, plat, tok string
		enabled              int
		createdAt            time.Time
	}{
		{"01J00000000000000000000213", devDisabled, "apns", "tok-dev-disabled", 1, now},
		{"01J00000000000000000000214", devTokOff, "apns", "tok-disabled-only", 0, now},
		{"01J00000000000000000000215", devPriority, "apns", "tok-older-enabled", 1, now},
		{"01J00000000000000000000216", devPriority, "apns", "tok-newer-disabled", 0, now.Add(time.Minute)},
	} {
		if _, err := cs.SQLDB().ExecContext(ctx,
			`INSERT INTO push_tokens (id, account_id, user_id, device_id, platform, notifications_enabled, token, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			pt.id, testAcmeAccount, testOwnerUserID, pt.devID, pt.plat, pt.enabled, pt.tok, pt.createdAt,
		); err != nil {
			t.Fatalf("insert push token %s: %v", pt.id, err)
		}
	}

	// 1) Pushless / unbound device: persists 0/0/0 with zero deliveries (no CHECK violation!), publishes bus event.
	unboundReceipt, err := svc.SendToDevice(acmeCtx, devUnbound, ports.NotificationRequest{
		Title: "Realtime host ping",
		Body:  "Delivered via SSE without push token.",
	})
	if err != nil {
		t.Fatalf("SendToDevice(unbound pushless) failed: %v", err)
	}
	if unboundReceipt.DeliveredCount != 0 || unboundReceipt.FailedCount != 0 || len(unboundReceipt.Deliveries) != 0 || unboundReceipt.UserID != "" {
		t.Fatalf("unbound receipt = %+v, want 0/0/0, 0 deliveries, empty UserID", unboundReceipt)
	}
	if len(pushFake.Sent()) != 0 {
		t.Fatalf("unbound device sent %d pushes, want 0", len(pushFake.Sent()))
	}
	select {
	case <-sub.Messages():
	case <-time.After(time.Second):
		t.Fatal("expected bus event for unbound pushless device")
	}

	// 2) Disabled device & device with only disabled token: 0 deliveries, 0 pushes, 0 bus events.
	for _, devID := range []string{devDisabled, devTokOff} {
		r, err := svc.SendToDevice(acmeCtx, devID, ports.NotificationRequest{
			Title: "Muted device test",
			Body:  "Should persist 0/0/0 with zero pushes and zero bus events.",
		})
		if err != nil {
			t.Fatalf("SendToDevice(%s) failed: %v", devID, err)
		}
		if r.DeliveredCount != 0 || r.FailedCount != 0 || len(r.Deliveries) != 0 {
			t.Fatalf("disabled device %s receipt = %+v, want 0/0/0 and 0 deliveries", devID, r)
		}
		if r.UserID != testOwnerUserID {
			t.Fatalf("disabled device %s UserID = %q, want owner %q", devID, r.UserID, testOwnerUserID)
		}
	}
	if len(pushFake.Sent()) != 0 {
		t.Fatalf("disabled devices triggered %d push calls, want 0", len(pushFake.Sent()))
	}
	select {
	case msg := <-sub.Messages():
		t.Fatalf("disabled devices must NOT publish bus events, got %+v", msg)
	case <-time.After(50 * time.Millisecond):
	}

	// 3) Older enabled token beats newer disabled token on SQLite store.
	prioReceipt, err := svc.SendToDevice(acmeCtx, devPriority, ports.NotificationRequest{
		Title: "Priority token test",
		Body:  "Older enabled token must win over newer disabled token.",
	})
	if err != nil {
		t.Fatalf("SendToDevice(devPriority) failed: %v", err)
	}
	if prioReceipt.DeliveredCount != 1 || len(pushFake.Sent()) != 1 || pushFake.Sent()[0].Token != "tok-older-enabled" {
		t.Fatalf("devPriority sent = %+v (receipt=%+v), want 1 push to tok-older-enabled", pushFake.Sent(), prioReceipt)
	}
	select {
	case <-sub.Messages():
	case <-time.After(time.Second):
		t.Fatal("expected bus event for enabled device")
	}

	// 4) Account-wide send to testOwnerUserID on SQLite does NOT attribute unowned pushless devUnbound
	//    and skips disabled devices/tokens (only tok-older-enabled gets pushed).
	pushFake.Reset()
	acctReceipt, err := svc.Send(acmeCtx, ports.NotificationRequest{
		Scope:  ports.NotificationScopeAccount,
		UserID: testOwnerUserID,
		Title:  "Account fanout check",
		Body:   "Only enabled owned human endpoints should deliver.",
	})
	if err != nil {
		t.Fatalf("Send(account) on SQLite failed: %v", err)
	}
	if acctReceipt.DeliveredCount != 1 || len(pushFake.Sent()) != 1 || pushFake.Sent()[0].Token != "tok-older-enabled" {
		t.Fatalf("SQLite account fanout = (delivered=%d, pushes=%+v), want 1 push to tok-older-enabled only", acctReceipt.DeliveredCount, pushFake.Sent())
	}
}
