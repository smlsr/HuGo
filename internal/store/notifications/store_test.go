package notifications_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/notifications"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openSQLiteTestStore(t *testing.T, clk ports.Clock) (*notifications.SQLStore, *corestore.Store) {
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
	// Create devices table mirror for SQLite test DB before running 0022 migration.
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
	if err := notifications.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("migrate notifications sqlite: %v", err)
	}
	// Re-run MigrateSQLite to prove idempotency.
	if err := notifications.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("re-run migrate notifications sqlite: %v", err)
	}

	ns, err := notifications.OpenGORM(cs.DB(), notifications.WithClock(clk))
	if err != nil {
		t.Fatalf("OpenGORM: %v", err)
	}
	return ns, cs
}

func TestSQLStoreNotificationCRUDTenantIsolationAndEndpoints(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	ns, cs := openSQLiteTestStore(t, clk)

	const (
		acmeID     = "01J0000000000000000000ACME"
		globexID   = "01J0000000000000000000GLOB"
		ownerID    = "01J00000000000000000ACME01"
		memberID   = "01J00000000000000000ACME03"
		globUserID = "01J00000000000000000GLOB01"
	)

	ctx := context.Background()
	now := clk.Now().UTC()

	// Seed accounts, users, memberships, human devices, companion device, and push tokens.
	for _, a := range []corestore.Account{
		{ID: acmeID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexID, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, a); err != nil {
			t.Fatalf("put account %s: %v", a.Slug, err)
		}
	}
	for _, u := range []corestore.User{
		{ID: ownerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: memberID, Email: "member@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globUserID, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := cs.Users().Put(ctx, u); err != nil {
			t.Fatalf("put user %s: %v", u.Email, err)
		}
	}
	for _, m := range []struct{ id, acct, user string }{
		{"01J00000000000000000MEM001", acmeID, ownerID},
		{"01J00000000000000000MEM002", acmeID, memberID},
		{"01J00000000000000000MEM003", globexID, globUserID},
	} {
		if _, err := cs.SQLDB().ExecContext(ctx,
			`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			m.id, m.acct, m.user, now,
		); err != nil {
			t.Fatalf("insert membership %s: %v", m.id, err)
		}
	}

	// Insert human devices + companion device in acme, and one iOS device in globex.
	for _, q := range []struct {
		id, acct, name, kind string
		epKind               any
		enabled              int
	}{
		{"01J00000000000000000000101", acmeID, "Acme Mac", "desktop", "macos", 1},
		{"01J00000000000000000000102", acmeID, "Acme iPhone", "desktop", nil, 1},
		{"01J0SEED000000000000DEV002", acmeID, "acme-companion-01", "companion", nil, 0},
		{"01J00000000000000000000199", globexID, "Globex iPhone", "desktop", "ios", 1},
	} {
		if _, err := cs.SQLDB().ExecContext(ctx,
			`INSERT INTO devices (id, account_id, name, kind, public_key, endpoint_kind, notifications_enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			q.id, q.acct, q.name, q.kind, []byte("pubkey"), q.epKind, q.enabled, now,
		); err != nil {
			t.Fatalf("insert device %s: %v", q.id, err)
		}
	}

	// Insert an older enabled APNs token with NULL endpoint_kind (proves nullable
	// column with no default classifies as ios) and a newer disabled APNs token
	// on the same device (proves enabled token wins over newer disabled token).
	if _, err := cs.SQLDB().ExecContext(ctx,
		`INSERT INTO push_tokens (id, account_id, user_id, device_id, platform, notifications_enabled, token, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"01J00000000000000000000202", acmeID, ownerID, "01J00000000000000000000102", "apns", 1, "apns-tok-enabled-older", now,
	); err != nil {
		t.Fatalf("insert enabled push token: %v", err)
	}
	if _, err := cs.SQLDB().ExecContext(ctx,
		`INSERT INTO push_tokens (id, account_id, user_id, device_id, platform, endpoint_kind, notifications_enabled, token, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"01J00000000000000000000209", acmeID, ownerID, "01J00000000000000000000102", "apns", "web", 0, "apns-tok-disabled-newer", now.Add(time.Minute),
	); err != nil {
		t.Fatalf("insert disabled push token: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeID)
	globexCtx := ports.WithAccount(ctx, globexID)

	// UserInAccount distinguishes account members from cross-tenant and unknown users.
	if ok, err := ns.UserInAccount(acmeCtx, ownerID); err != nil || !ok {
		t.Fatalf("UserInAccount(owner) = (%v, %v), want (true, nil)", ok, err)
	}
	if ok, err := ns.UserInAccount(acmeCtx, globUserID); err != nil || ok {
		t.Fatalf("UserInAccount(globex user) = (%v, %v), want (false, nil)", ok, err)
	}
	if ok, err := ns.UserInAccount(acmeCtx, "01J00000000000000000NONE01"); err != nil || ok {
		t.Fatalf("UserInAccount(unknown) = (%v, %v), want (false, nil)", ok, err)
	}

	// ResolveDeviceEndpoint prefers the older enabled token over the newer disabled one
	// and classifies nullable APNs endpoint_kind as ios.
	resolvedIOS, err := ns.ResolveDeviceEndpoint(acmeCtx, "01J00000000000000000000102")
	if err != nil {
		t.Fatalf("ResolveDeviceEndpoint(102): %v", err)
	}
	if resolvedIOS.PushTokenID != "01J00000000000000000000202" || !resolvedIOS.NotificationsEnabled || resolvedIOS.EndpointKind != ports.NotificationEndpointKindIOS {
		t.Fatalf("ResolveDeviceEndpoint(102) = %+v, want older enabled ios token 202", resolvedIOS)
	}

	// ListEndpoints marks companion ineligible and classifies nullable APNs token as ios.
	eps, err := ns.ListEndpoints(acmeCtx, ownerID)
	if err != nil {
		t.Fatalf("ListEndpoints: %v", err)
	}
	if len(eps) != 4 {
		t.Fatalf("ListEndpoints len = %d, want 4; eps=%+v", len(eps), eps)
	}
	for _, ep := range eps {
		if ep.DeviceID == "01J0SEED000000000000DEV002" {
			if ep.EndpointKind != ports.NotificationEndpointKindCompanion || ep.EligibleForNotifications {
				t.Errorf("companion endpoint = %+v, want kind=companion eligible=false", ep)
			}
		} else if ep.PushTokenID == "01J00000000000000000000202" && ep.EndpointKind != ports.NotificationEndpointKindIOS {
			t.Errorf("nullable apns token endpoint = %+v, want kind=ios", ep)
		} else if ep.PushTokenID == "01J00000000000000000000209" && ep.EligibleForNotifications {
			t.Errorf("disabled token endpoint should be ineligible: %+v", ep)
		}
	}

	// Cross-tenant ResolveDeviceEndpoint returns ErrNotFound.
	if _, err := ns.ResolveDeviceEndpoint(acmeCtx, "01J00000000000000000000199"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ResolveDeviceEndpoint err = %v, want ErrNotFound", err)
	}
	ownerAcct, found, err := ns.LookupDeviceAccount(ctx, "01J00000000000000000000199")
	if err != nil || !found || ownerAcct != globexID {
		t.Fatalf("LookupDeviceAccount = (%q, %v, %v), want (%q, true, nil)", ownerAcct, found, err, globexID)
	}

	// Create private (target_user_id = ownerID) and account-wide (target_user_id = nil) notifications.
	idemKey := "idem-notif-1"
	uid := ownerID
	devID := "01J00000000000000000000102"
	compID := "01J0SEED000000000000DEV002"
	apnsPlat := "apns"
	nPrivate, delivs, err := ns.CreateNotificationWithDeliveries(acmeCtx, notifications.Notification{
		ID:                    "01J00000000000000000000501",
		Scope:                 string(ports.NotificationScopeAccount),
		TargetUserID:          &uid,
		SenderActor:           "user:" + ownerID,
		Title:                 "Private Alert",
		Body:                  "Owner-only rich alert body",
		Priority:              string(ports.NotificationPriorityUrgent),
		Metadata:              notifications.JSONMap{"reauth_id": "req-1"},
		IdempotencyKey:        &idemKey,
		DeliveredCount:        1,
		SkippedCompanionCount: 1,
		CreatedAt:             now,
	}, []notifications.NotificationDelivery{
		{
			ID:           "01J00000000000000000000511",
			DeviceID:     &devID,
			UserID:       &uid,
			EndpointKind: string(ports.NotificationEndpointKindIOS),
			Platform:     &apnsPlat,
			Status:       string(ports.NotificationDeliveryStatusDelivered),
			DeliveredAt:  &now,
			AttemptedAt:  now,
		},
		{
			ID:           "01J00000000000000000000512",
			DeviceID:     &compID,
			UserID:       nil,
			PushTokenID:  nil,
			EndpointKind: string(ports.NotificationEndpointKindCompanion),
			Platform:     nil,
			Status:       string(ports.NotificationDeliveryStatusSkippedCompanion),
			AttemptedAt:  now,
		},
	})
	if err != nil {
		t.Fatalf("CreateNotificationWithDeliveries: %v", err)
	}
	if nPrivate.ID != "01J00000000000000000000501" || len(delivs) != 2 {
		t.Fatalf("created = (%+v, len=%d), want id=501, 2 deliveries", nPrivate, len(delivs))
	}

	// Verify account-wide (target_user_id == nil) notification fanout persists
	// skipped_companion audit receipts with NULL user_id/platform/push_token_id
	// and enforces the CHECK constraint for invalid companion/human rows.
	nAcctWide, acctDelivs, err := ns.CreateNotificationWithDeliveries(acmeCtx, notifications.Notification{
		ID:                    "01J00000000000000000000502",
		Scope:                 string(ports.NotificationScopeAccount),
		TargetUserID:          nil,
		SenderActor:           "system:reauth",
		Title:                 "Org-wide maintenance",
		Body:                  "Scheduled upgrade at 02:00 UTC.",
		Priority:              string(ports.NotificationPriorityNormal),
		DeliveredCount:        1,
		SkippedCompanionCount: 1,
		CreatedAt:             now,
	}, []notifications.NotificationDelivery{
		{
			ID:           "01J00000000000000000000521",
			DeviceID:     &devID,
			UserID:       &uid,
			EndpointKind: string(ports.NotificationEndpointKindIOS),
			Platform:     &apnsPlat,
			Status:       string(ports.NotificationDeliveryStatusDelivered),
			DeliveredAt:  &now,
			AttemptedAt:  now,
		},
		{
			ID:           "01J00000000000000000000522",
			DeviceID:     &compID,
			UserID:       nil,
			PushTokenID:  nil,
			EndpointKind: string(ports.NotificationEndpointKindCompanion),
			Platform:     nil,
			Status:       string(ports.NotificationDeliveryStatusSkippedCompanion),
			AttemptedAt:  now,
		},
	})
	if err != nil {
		t.Fatalf("account-wide (target_user_id == nil) CreateNotificationWithDeliveries failed: %v", err)
	}
	if nAcctWide.TargetUserID != nil || len(acctDelivs) != 2 {
		t.Fatalf("account-wide created = (%+v, len=%d), want TargetUserID=nil and 2 deliveries", nAcctWide, len(acctDelivs))
	}
	var nullCount int
	if err := cs.SQLDB().QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM notification_deliveries WHERE id = ? AND endpoint_kind = 'companion' AND status = 'skipped_companion' AND user_id IS NULL AND platform IS NULL AND push_token_id IS NULL`,
		"01J00000000000000000000522",
	).Scan(&nullCount); err != nil || nullCount != 1 {
		t.Fatalf("expected skipped_companion row with SQL NULL user_id/platform/push_token_id, got count=%d err=%v", nullCount, err)
	}

	// Verify table CHECK constraint rejects illegal companion and human delivery rows.
	illegalInserts := []struct {
		name string
		sql  string
	}{
		{
			name: "companion_with_delivered_status",
			sql:  `INSERT INTO notification_deliveries (id, account_id, notification_id, endpoint_kind, status, attempted_at) VALUES ('01J00000000000000000000591', '` + acmeID + `', '01J00000000000000000000502', 'companion', 'delivered', '` + now.Format(time.RFC3339) + `')`,
		},
		{
			name: "companion_with_push_token_id",
			sql:  `INSERT INTO notification_deliveries (id, account_id, notification_id, push_token_id, endpoint_kind, status, attempted_at) VALUES ('01J00000000000000000000592', '` + acmeID + `', '01J00000000000000000000502', '01J00000000000000000000202', 'companion', 'skipped_companion', '` + now.Format(time.RFC3339) + `')`,
		},
		{
			name: "human_with_null_user_id",
			sql:  `INSERT INTO notification_deliveries (id, account_id, notification_id, endpoint_kind, platform, status, attempted_at) VALUES ('01J00000000000000000000593', '` + acmeID + `', '01J00000000000000000000502', 'ios', 'apns', 'delivered', '` + now.Format(time.RFC3339) + `')`,
		},
		{
			name: "human_with_null_platform",
			sql:  `INSERT INTO notification_deliveries (id, account_id, notification_id, user_id, endpoint_kind, status, attempted_at) VALUES ('01J00000000000000000000594', '` + acmeID + `', '01J00000000000000000000502', '` + ownerID + `', 'ios', 'delivered', '` + now.Format(time.RFC3339) + `')`,
		},
	}
	for _, tc := range illegalInserts {
		if _, err := cs.SQLDB().ExecContext(ctx, tc.sql); err == nil {
			t.Errorf("CHECK constraint allowed illegal delivery row (%s)", tc.name)
		}
	}

	ownerViewer := notifications.Viewer{UserID: ownerID}
	memberViewer := notifications.Viewer{UserID: memberID}
	apiKeyViewer := notifications.Viewer{}

	// Viewer scoping: another member and API-key viewer cannot read/mark-read owner's private notification.
	if _, _, err := ns.GetNotification(acmeCtx, nPrivate.ID, memberViewer); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("member GetNotification(private) err = %v, want ErrNotFound", err)
	}
	if _, _, err := ns.MarkRead(acmeCtx, nPrivate.ID, memberViewer, now); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("member MarkRead(private) err = %v, want ErrNotFound", err)
	}
	if _, _, err := ns.GetNotification(acmeCtx, nPrivate.ID, apiKeyViewer); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("apiKey GetNotification(private) err = %v, want ErrNotFound", err)
	}
	if _, _, err := ns.MarkRead(acmeCtx, nPrivate.ID, apiKeyViewer, now); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("apiKey MarkRead(private) err = %v, want ErrNotFound", err)
	}

	// ListNotifications for apiKey and member returns ONLY account-wide nAcctWide; owner sees both.
	for _, tc := range []struct {
		name   string
		viewer notifications.Viewer
		want   int
	}{
		{"owner", ownerViewer, 2},
		{"member", memberViewer, 1},
		{"apiKey", apiKeyViewer, 1},
	} {
		page, err := ns.ListNotifications(acmeCtx, notifications.ListNotificationsOpts{Viewer: tc.viewer})
		if err != nil {
			t.Fatalf("ListNotifications(%s): %v", tc.name, err)
		}
		if len(page.Items) != tc.want {
			t.Errorf("ListNotifications(%s) len = %d, want %d", tc.name, len(page.Items), tc.want)
		}
	}

	// Cross-tenant GetNotification & MarkRead MUST return ErrNotFound.
	if _, _, err := ns.GetNotification(globexCtx, nPrivate.ID, notifications.Viewer{UserID: globUserID}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetNotification err = %v, want ErrNotFound", err)
	}
	if _, _, err := ns.MarkRead(globexCtx, nPrivate.ID, notifications.Viewer{UserID: globUserID}, now); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant MarkRead err = %v, want ErrNotFound", err)
	}

	// MarkRead idempotency as owner.
	t1 := now.Add(time.Minute)
	read1, _, err := ns.MarkRead(acmeCtx, nPrivate.ID, ownerViewer, t1)
	if err != nil || read1.ReadAt == nil || !read1.ReadAt.Equal(t1) {
		t.Fatalf("MarkRead #1 = (%+v, %v), want ReadAt=%v", read1, err, t1)
	}
	read2, _, err := ns.MarkRead(acmeCtx, nPrivate.ID, ownerViewer, t1.Add(time.Minute))
	if err != nil || read2.ReadAt == nil || !read2.ReadAt.Equal(t1) {
		t.Fatalf("MarkRead #2 = (%+v, %v), want preserved ReadAt=%v", read2, err, t1)
	}

	// ListNotifications unread_only excludes the read notification while keeping unread nAcctWide.
	unreadPage, err := ns.ListNotifications(acmeCtx, notifications.ListNotificationsOpts{
		Viewer:     ownerViewer,
		UnreadOnly: true,
	})
	if err != nil {
		t.Fatalf("ListNotifications(unread_only): %v", err)
	}
	if len(unreadPage.Items) != 1 || unreadPage.Items[0].ID != nAcctWide.ID {
		t.Errorf("unreadPage items = %+v, want only unread %s", unreadPage.Items, nAcctWide.ID)
	}
}

func TestSQLStoreUserInAccountWithoutMembershipsTableSQLite(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	rawDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = rawDB.Close() })

	if err := notifications.MigrateSQLite(ctx, rawDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	cs, err := corestore.NewFromSQLDB(rawDB, corestore.DialectSQLite, nil, clk)
	if err != nil {
		t.Fatalf("NewFromSQLDB: %v", err)
	}
	ns, err := notifications.OpenGORM(cs.DB(), notifications.WithClock(clk))
	if err != nil {
		t.Fatalf("OpenGORM: %v", err)
	}

	localCtx := ports.WithAccount(ctx, "01J0000000000000000000ACME")
	ok, err := ns.UserInAccount(localCtx, "01J00000000000000000ACME01")
	if err != nil || !ok {
		t.Fatalf("UserInAccount without memberships table = (%v, %v), want (true, nil)", ok, err)
	}
}
