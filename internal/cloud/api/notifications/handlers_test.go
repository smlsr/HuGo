package notifications_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	notifapi "github.com/hugo-ai/hugo/internal/cloud/api/notifications"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/notify"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	notifstore "github.com/hugo-ai/hugo/internal/store/notifications"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J0000000000000000000GLOB"
	userOwner  = "01J00000000000000000ACME01"
	userMember = "01J00000000000000000ACME03"
	userViewer = "01J00000000000000000ACME04"
	userGlobex = "01J00000000000000000GLOB01"
	devMacOS   = "01J00000000000000000000101"
	devIOS     = "01J00000000000000000000102"
	devWindows = "01J00000000000000000000103"
	devAndroid = "01J00000000000000000000104"
	devComp    = "01J0SEED000000000000DEV002"
	devWeb     = "01J00000000000000000000106"
	devGlobex  = "01J00000000000000000000199"
)

type recordingAuditor struct {
	events []enforcer.RefusalAuditEvent
}

func (a *recordingAuditor) RecordAuthzRefusal(_ context.Context, evt enforcer.RefusalAuditEvent) error {
	a.events = append(a.events, evt)
	return nil
}

type testHarness struct {
	router   chi.Router
	svc      *notify.Service
	store    *notifstore.SQLStore
	pushFake *miscfakes.Push
	auditor  *recordingAuditor
	clk      *corefakes.FakeClock
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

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

	nowStr := clk.Now().UTC().Format(time.RFC3339)
	seedSQL := []string{
		`INSERT INTO accounts (id, slug, name, plan_id, created_at) VALUES
			('` + acctAcme + `', 'acme', 'Acme', 'pro', '` + nowStr + `'),
			('` + acctGlobex + `', 'globex', 'Globex', 'pro', '` + nowStr + `')`,
		`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES
			('` + userOwner + `', 'owner@acme.test', 'Acme Owner', 'sso', 'active', '` + nowStr + `'),
			('` + userMember + `', 'member@acme.test', 'Acme Member', 'sso', 'active', '` + nowStr + `'),
			('` + userViewer + `', 'viewer@acme.test', 'Acme Viewer', 'sso', 'active', '` + nowStr + `'),
			('` + userGlobex + `', 'owner@globex.test', 'Globex Owner', 'sso', 'active', '` + nowStr + `')`,
		`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES
			('01J00000000000000000MEM001', '` + acctAcme + `', '` + userOwner + `', '` + nowStr + `'),
			('01J00000000000000000MEM002', '` + acctAcme + `', '` + userMember + `', '` + nowStr + `'),
			('01J00000000000000000MEM003', '` + acctAcme + `', '` + userViewer + `', '` + nowStr + `'),
			('01J00000000000000000MEM004', '` + acctGlobex + `', '` + userGlobex + `', '` + nowStr + `')`,
		`INSERT INTO devices (id, account_id, name, kind, endpoint_kind, notifications_enabled, public_key, version, last_seen_at, created_at) VALUES
			('` + devMacOS + `', '` + acctAcme + `', 'MacBook Pro', 'desktop', 'macos', 1, X'01', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devIOS + `', '` + acctAcme + `', 'iPhone', 'desktop', 'ios', 1, X'02', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devWindows + `', '` + acctAcme + `', 'Windows PC', 'desktop', 'windows', 1, X'03', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devAndroid + `', '` + acctAcme + `', 'Pixel', 'desktop', 'android', 1, X'04', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devWeb + `', '` + acctAcme + `', 'Chrome Web', 'desktop', 'web', 1, X'06', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devComp + `', '` + acctAcme + `', 'acme-companion-01', 'companion', NULL, 0, X'05', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devGlobex + `', '` + acctGlobex + `', 'Globex iPhone', 'desktop', 'ios', 1, X'99', '0.1.0', '` + nowStr + `', '` + nowStr + `')`,
		`INSERT INTO push_tokens (id, account_id, user_id, device_id, platform, endpoint_kind, token, notifications_enabled, device_label, created_at) VALUES
			('01J00000000000000000000201', '` + acctAcme + `', '` + userOwner + `', '` + devMacOS + `', 'apns', 'macos', 'apns-macos-1', 1, 'MacBook Pro', '` + nowStr + `'),
			('01J00000000000000000000202', '` + acctAcme + `', '` + userOwner + `', '` + devIOS + `', 'apns', 'ios', 'apns-ios-2', 1, 'iPhone', '` + nowStr + `'),
			('01J00000000000000000000203', '` + acctAcme + `', '` + userOwner + `', '` + devWindows + `', 'web', 'windows', 'web-windows-3', 1, 'Windows PC', '` + nowStr + `'),
			('01J00000000000000000000204', '` + acctAcme + `', '` + userOwner + `', '` + devAndroid + `', 'fcm', 'android', 'fcm-android-4', 1, 'Pixel', '` + nowStr + `'),
			('01J00000000000000000000206', '` + acctAcme + `', '` + userOwner + `', '` + devWeb + `', 'web', 'web', 'web-chrome-6', 1, 'Chrome Web', '` + nowStr + `'),
			('01J00000000000000000000299', '` + acctGlobex + `', '` + userGlobex + `', '` + devGlobex + `', 'apns', 'ios', 'apns-globex-99', 1, 'Globex iPhone', '` + nowStr + `')`,
	}
	for _, stmt := range seedSQL {
		if _, err := cs.SQLDB().ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed sql failed: %v", err)
		}
	}

	store, err := notifstore.OpenGORM(cs.DB(), notifstore.WithClock(clk))
	if err != nil {
		t.Fatalf("OpenGORM: %v", err)
	}
	pushFake := miscfakes.NewPush()
	svc, err := notify.NewService(notify.Config{
		Store: store,
		Push:  pushFake,
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	auditor := &recordingAuditor{}
	enf, err := enforcer.New(enforcer.Config{
		DB:    cs.DB(),
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	idempRepo := corefakes.NewMemoryRepo(httpx.IdempotencyRecordID, corefakes.WithClone(httpx.CloneIdempotencyRecord))

	h := notifapi.NewHandler(notifapi.Config{
		Service:           svc,
		Enforcer:          enf,
		Auditor:           auditor,
		CrossTenantLookup: store,
		IdempotencyRepo:   idempRepo,
		Clock:             clk,
	})

	r := chi.NewRouter()
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: notifapi.WrapServer(gen.Unimplemented{}, h),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	}
	r.Post("/api/v1/notifications/send", wrapper.SendNotification)
	r.Get("/api/v1/notifications", wrapper.ListNotifications)
	r.Get("/api/v1/notifications/endpoints", wrapper.ListNotificationEndpoints)
	r.Get("/api/v1/notifications/{notificationId}", wrapper.GetNotification)
	r.Post("/api/v1/notifications/{notificationId}/read", wrapper.MarkNotificationRead)

	return &testHarness{
		router:   r,
		svc:      svc,
		store:    store,
		pushFake: pushFake,
		auditor:  auditor,
		clk:      clk,
	}
}

func (h *testHarness) doReq(t *testing.T, method, path string, body any, principal *enforcer.Principal, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if principal != nil {
		ctx := enforcer.WithPrincipal(req.Context(), *principal)
		req = req.WithContext(ctx)
	}
	rr := httptest.NewRecorder()
	h.router.ServeHTTP(rr, req)
	return rr
}

func TestAC1_AccountWideRichFanoutHumanEndpointsOnly(t *testing.T) {
	h := newTestHarness(t)
	owner := &enforcer.Principal{
		Subject:   "role:owner",
		UserID:    userOwner,
		AccountID: acctAcme,
	}

	rr := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":      "account",
		"user_id":    userOwner,
		"title":      "Companion re-authorization required",
		"body":       "Atlas Companion Box token expired.",
		"icon_url":   "https://hugo.localtest.me/assets/icons/reauth.png",
		"image_url":  "https://hugo.localtest.me/assets/cards/atlas.png",
		"action_url": "hugo://settings/profile?reauth=1",
		"priority":   "urgent",
		"category":   "reauth",
		"metadata":   map[string]any{"reauth_request_id": "req-1", "token": "secret-token-value"},
	}, owner, map[string]string{"Idempotency-Key": "ac1-send-001"})

	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/notifications/send status = %d, want 201; body = %s", rr.Code, rr.Body.String())
	}

	var resp gen.NotificationMessage
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.DeliveredCount != 5 {
		t.Errorf("delivered_count = %d, want 5 (macos, ios, windows, android, web)", resp.DeliveredCount)
	}
	if resp.SkippedCompanionCount != 1 {
		t.Errorf("skipped_companion_count = %d, want 1", resp.SkippedCompanionCount)
	}
	if resp.Metadata == nil || (*resp.Metadata)["token"] != "[REDACTED]" {
		t.Errorf("expected secret metadata to be scrubbed, got %+v", resp.Metadata)
	}
	if resp.Deliveries == nil || len(*resp.Deliveries) != 6 {
		t.Fatalf("deliveries len = %v, want 6", resp.Deliveries)
	}

	// Verify 5 human pushes and 0 companion pushes.
	if len(h.pushFake.Sent()) != 5 {
		t.Fatalf("pushFake.Sent() len = %d, want 5", len(h.pushFake.Sent()))
	}
	for _, m := range h.pushFake.Sent() {
		if m.DeviceID == devComp {
			t.Fatalf("companion device received push message: %+v", m)
		}
	}

	// Verify account-wide fanout with target_user_id == nil (no user_id in body)
	// fans out to all human endpoints and writes a skipped_companion audit receipt
	// with NULL user_id/platform/push_token_id and zero SQL NOT NULL violation.
	h.pushFake.Reset()
	rrOrgWide := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":    "account",
		"title":    "Org-wide security notice",
		"body":     "All account human endpoints receive this; headless companion is skipped.",
		"priority": "high",
		"category": "system",
	}, owner, map[string]string{"Idempotency-Key": "ac1-org-wide-nil-user"})
	if rrOrgWide.Code != http.StatusCreated {
		t.Fatalf("POST org-wide (target_user_id == nil) status = %d, want 201; body = %s", rrOrgWide.Code, rrOrgWide.Body.String())
	}
	var orgResp gen.NotificationMessage
	if err := json.Unmarshal(rrOrgWide.Body.Bytes(), &orgResp); err != nil {
		t.Fatalf("decode org-wide response: %v", err)
	}
	if orgResp.UserId != nil {
		t.Errorf("org-wide user_id = %v, want nil", *orgResp.UserId)
	}
	if orgResp.DeliveredCount != 5 || orgResp.SkippedCompanionCount != 1 {
		t.Errorf("org-wide counts = (delivered=%d, skipped_companion=%d), want (5, 1)", orgResp.DeliveredCount, orgResp.SkippedCompanionCount)
	}
	if len(h.pushFake.Sent()) != 5 {
		t.Fatalf("org-wide pushes = %d, want 5", len(h.pushFake.Sent()))
	}
	for _, m := range h.pushFake.Sent() {
		if m.DeviceID == devComp {
			t.Fatalf("org-wide fanout pushed to companion device: %+v", m)
		}
	}
	if orgResp.Deliveries == nil || len(*orgResp.Deliveries) != 6 {
		t.Fatalf("org-wide deliveries = %v, want 6", orgResp.Deliveries)
	}
	var foundCompanionReceipt bool
	for _, d := range *orgResp.Deliveries {
		if d.DeviceId != nil && *d.DeviceId == devComp {
			foundCompanionReceipt = true
			if d.EndpointKind != gen.NotificationEndpointKindCompanion || d.Status != gen.NotificationDeliveryStatusSkippedCompanion || d.PushTokenId != nil {
				t.Errorf("unexpected companion audit receipt: %+v", d)
			}
		}
	}
	if !foundCompanionReceipt {
		t.Error("expected skipped_companion audit receipt in org-wide notification deliveries")
	}

	// Idempotent replay with same Idempotency-Key must not send duplicate pushes.
	h.pushFake.Reset()
	rr2 := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":      "account",
		"user_id":    userOwner,
		"title":      "Companion re-authorization required",
		"body":       "Atlas Companion Box token expired.",
		"icon_url":   "https://hugo.localtest.me/assets/icons/reauth.png",
		"image_url":  "https://hugo.localtest.me/assets/cards/atlas.png",
		"action_url": "hugo://settings/profile?reauth=1",
		"priority":   "urgent",
		"category":   "reauth",
		"metadata":   map[string]any{"reauth_request_id": "req-1", "token": "secret-token-value"},
	}, owner, map[string]string{"Idempotency-Key": "ac1-send-001"})
	if rr2.Code != http.StatusCreated {
		t.Fatalf("idempotent replay status = %d, want 201", rr2.Code)
	}
	if len(h.pushFake.Sent()) != 0 {
		t.Fatalf("idempotent replay sent duplicate pushes: len=%d, want 0", len(h.pushFake.Sent()))
	}

	// GET /api/v1/notifications/{id} returns full delivery receipts.
	rrGet := h.doReq(t, http.MethodGet, "/api/v1/notifications/"+resp.Id, nil, owner, nil)
	if rrGet.Code != http.StatusOK {
		t.Fatalf("GET notification status = %d, want 200; body = %s", rrGet.Code, rrGet.Body.String())
	}

	// POST /api/v1/notifications/{id}/read marks read idempotently.
	rrRead := h.doReq(t, http.MethodPost, "/api/v1/notifications/"+resp.Id+"/read", nil, owner, map[string]string{"Idempotency-Key": "ac1-read-001"})
	if rrRead.Code != http.StatusOK {
		t.Fatalf("POST read status = %d, want 200; body = %s", rrRead.Code, rrRead.Body.String())
	}
	var readResp gen.NotificationMessage
	if err := json.Unmarshal(rrRead.Body.Bytes(), &readResp); err != nil {
		t.Fatalf("decode read resp: %v", err)
	}
	if readResp.ReadAt == nil {
		t.Error("expected read_at to be populated after markNotificationRead")
	}

	// GET /api/v1/notifications?unread_only=true excludes the read notification while retaining unread orgResp.
	rrUnread := h.doReq(t, http.MethodGet, "/api/v1/notifications?unread_only=true", nil, owner, nil)
	if rrUnread.Code != http.StatusOK {
		t.Fatalf("GET unread notifications status = %d, want 200", rrUnread.Code)
	}
	var listResp gen.NotificationMessageList
	if err := json.Unmarshal(rrUnread.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list resp: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Id != orgResp.Id {
		t.Errorf("unread_only list = %+v, want only unread %s", listResp.Items, orgResp.Id)
	}
}

func TestAC2_DeviceSpecificHumanTargetAndCompanionRejection422(t *testing.T) {
	h := newTestHarness(t)
	owner := &enforcer.Principal{
		Subject:   "role:owner",
		UserID:    userOwner,
		AccountID: acctAcme,
	}

	// 1) Device-specific send to iPhone succeeds with 1 delivery and sets user_id to device owner.
	rrIOS := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":     "device",
		"device_id": devIOS,
		"title":     "Approval on iPhone",
		"body":      "Tap to approve.",
		"priority":  "high",
		"category":  "approval",
	}, owner, nil)
	if rrIOS.Code != http.StatusCreated {
		t.Fatalf("POST device(ios) status = %d, want 201; body = %s", rrIOS.Code, rrIOS.Body.String())
	}
	var iosResp gen.NotificationMessage
	if err := json.Unmarshal(rrIOS.Body.Bytes(), &iosResp); err != nil {
		t.Fatalf("decode ios resp: %v", err)
	}
	if iosResp.DeliveredCount != 1 || iosResp.SkippedCompanionCount != 0 {
		t.Errorf("unexpected iOS delivery counts: %+v", iosResp)
	}
	if iosResp.UserId == nil || *iosResp.UserId != userOwner {
		t.Errorf("device notification user_id = %v, want %q", iosResp.UserId, userOwner)
	}
	if len(h.pushFake.Sent()) != 1 || h.pushFake.Sent()[0].DeviceID != devIOS {
		t.Fatalf("expected 1 push to %s, got %+v", devIOS, h.pushFake.Sent())
	}

	h.pushFake.Reset()

	// 2) Device-specific send targeting companion MUST return HTTP 422 companion_target_unsupported with 0 pushes!
	rrComp := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":     "device",
		"device_id": devComp,
		"title":     "Illegal companion push",
		"body":      "Must be rejected.",
	}, owner, nil)
	if rrComp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST device(companion) status = %d, want 422; body = %s", rrComp.Code, rrComp.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rrComp.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if prob.Code != notifapi.CodeCompanionTargetUnsupported {
		t.Errorf("problem.code = %q, want %q", prob.Code, notifapi.CodeCompanionTargetUnsupported)
	}
	if prob.Pointer != "/device_id" {
		t.Errorf("problem.pointer = %q, want /device_id", prob.Pointer)
	}
	if len(h.pushFake.Sent()) != 0 {
		t.Fatalf("companion rejection sent %d pushes, want 0", len(h.pushFake.Sent()))
	}
}

func TestAC3_AuthzRoleEnforcementCrossTenant404AndEndpointsEligibility(t *testing.T) {
	h := newTestHarness(t)
	owner := &enforcer.Principal{
		Subject:   "role:owner",
		UserID:    userOwner,
		AccountID: acctAcme,
	}
	member := &enforcer.Principal{
		Subject:   "role:member",
		UserID:    userMember,
		AccountID: acctAcme,
	}
	viewer := &enforcer.Principal{
		Subject:   "role:viewer",
		UserID:    userViewer,
		AccountID: acctAcme,
	}
	apiKeyPrincipal := &enforcer.Principal{
		Subject:   "role:owner",
		UserID:    "",
		AccountID: acctAcme,
	}
	globexOwner := &enforcer.Principal{
		Subject:   "role:owner",
		UserID:    userGlobex,
		AccountID: acctGlobex,
	}

	// 1) Viewer denied on sendNotification (403 forbidden).
	rrViewerSend := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope": "account",
		"title": "Viewer attempt",
		"body":  "Should be forbidden.",
	}, viewer, nil)
	if rrViewerSend.Code != http.StatusForbidden {
		t.Fatalf("viewer POST send status = %d, want 403; body = %s", rrViewerSend.Code, rrViewerSend.Body.String())
	}

	// 2) Viewer allowed on listNotificationEndpoints (200) and sees companion eligible_for_notifications: false.
	rrEndpoints := h.doReq(t, http.MethodGet, "/api/v1/notifications/endpoints", nil, viewer, nil)
	if rrEndpoints.Code != http.StatusOK {
		t.Fatalf("viewer GET endpoints status = %d, want 200; body = %s", rrEndpoints.Code, rrEndpoints.Body.String())
	}
	var epList gen.NotificationEndpointList
	if err := json.Unmarshal(rrEndpoints.Body.Bytes(), &epList); err != nil {
		t.Fatalf("decode endpoints: %v", err)
	}
	var sawCompanion bool
	var humanEligible int
	for _, ep := range epList.Items {
		if ep.EndpointKind == gen.NotificationEndpointKindCompanion {
			sawCompanion = true
			if ep.EligibleForNotifications {
				t.Error("companion endpoint reported eligible_for_notifications=true")
			}
		} else if ep.EligibleForNotifications {
			humanEligible++
		}
	}
	if !sawCompanion {
		t.Error("expected companion endpoint in listNotificationEndpoints response")
	}
	if humanEligible != 5 {
		t.Errorf("human eligible endpoints = %d, want 5", humanEligible)
	}

	// 3) Cross-tenant device target returns 404 + refusal audit row without existence leak.
	beforeAudits := len(h.auditor.events)
	rrXTenantDev := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":     "device",
		"device_id": devGlobex,
		"title":     "Cross-tenant probe",
		"body":      "Should 404.",
	}, owner, nil)
	if rrXTenantDev.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant device send status = %d, want 404; body = %s", rrXTenantDev.Code, rrXTenantDev.Body.String())
	}
	if len(h.auditor.events) <= beforeAudits {
		t.Error("expected cross-tenant refusal audit event on cross-tenant device 404")
	}

	// 3b) Cross-tenant user_id on account scope returns 404 (not 422), and malformed user_id returns 422 /user_id.
	beforeUserProbeAudits := len(h.auditor.events)
	rrXTenantUser := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":     "account",
		"user_id":   userGlobex,
		"device_id": devGlobex, // ignored on account scope -> must not trigger device cross-tenant audit
		"title":     "Cross-tenant user probe",
		"body":      "Should 404.",
	}, owner, nil)
	if rrXTenantUser.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant user send status = %d, want 404; body = %s", rrXTenantUser.Code, rrXTenantUser.Body.String())
	}
	if len(h.auditor.events) != beforeUserProbeAudits {
		t.Errorf("account-scope send with ignored device_id must not audit device lookup; before=%d after=%d", beforeUserProbeAudits, len(h.auditor.events))
	}

	rrBadUser := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":   "account",
		"user_id": "not-a-ulid",
		"title":   "Malformed user",
		"body":    "Should 422.",
	}, owner, nil)
	if rrBadUser.Code != http.StatusUnprocessableEntity {
		t.Fatalf("malformed user_id status = %d, want 422; body = %s", rrBadUser.Code, rrBadUser.Body.String())
	}

	// 4) Create both an account-wide notification and a private owner notification in Acme.
	rrAcctWide := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope": "account",
		"title": "Acme org-wide alert",
		"body":  "Visible to all Acme callers.",
	}, owner, nil)
	if rrAcctWide.Code != http.StatusCreated {
		t.Fatalf("create acme org-wide notification status = %d, want 201", rrAcctWide.Code)
	}
	var createdAcctWide gen.NotificationMessage
	_ = json.Unmarshal(rrAcctWide.Body.Bytes(), &createdAcctWide)

	rrPrivate := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope":   "account",
		"user_id": userOwner,
		"title":   "Acme owner private alert",
		"body":    "Visible only to owner@acme.test.",
	}, owner, nil)
	if rrPrivate.Code != http.StatusCreated {
		t.Fatalf("create acme private notification status = %d, want 201", rrPrivate.Code)
	}
	var createdPrivate gen.NotificationMessage
	_ = json.Unmarshal(rrPrivate.Body.Bytes(), &createdPrivate)

	// 4a) Cross-tenant GET from Globex -> 404 + refusal audit row.
	beforeGetAudits := len(h.auditor.events)
	rrXTenantGet := h.doReq(t, http.MethodGet, "/api/v1/notifications/"+createdAcctWide.Id, nil, globexOwner, nil)
	if rrXTenantGet.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET notification status = %d, want 404", rrXTenantGet.Code)
	}
	if len(h.auditor.events) <= beforeGetAudits {
		t.Error("expected cross-tenant refusal audit event on cross-tenant GET notification 404")
	}

	// 4b) Private-notification viewer scoping (allow owner, deny another member & API-key caller with 404).
	if rr := h.doReq(t, http.MethodGet, "/api/v1/notifications/"+createdPrivate.Id, nil, owner, nil); rr.Code != http.StatusOK {
		t.Fatalf("owner GET own private status = %d, want 200", rr.Code)
	}
	beforePrivAudits := len(h.auditor.events)
	if rr := h.doReq(t, http.MethodGet, "/api/v1/notifications/"+createdPrivate.Id, nil, member, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("member GET owner private status = %d, want 404", rr.Code)
	}
	if rr := h.doReq(t, http.MethodPost, "/api/v1/notifications/"+createdPrivate.Id+"/read", nil, member, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("member POST read owner private status = %d, want 404", rr.Code)
	}
	if rr := h.doReq(t, http.MethodGet, "/api/v1/notifications/"+createdPrivate.Id, nil, apiKeyPrincipal, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("apiKey GET owner private status = %d, want 404", rr.Code)
	}
	if rr := h.doReq(t, http.MethodPost, "/api/v1/notifications/"+createdPrivate.Id+"/read", nil, apiKeyPrincipal, nil); rr.Code != http.StatusNotFound {
		t.Fatalf("apiKey POST read owner private status = %d, want 404", rr.Code)
	}
	if len(h.auditor.events) != beforePrivAudits {
		t.Errorf("same-account out-of-scope private 404 must not write cross-tenant audit refusal; before=%d after=%d", beforePrivAudits, len(h.auditor.events))
	}

	// 4c) ListNotifications returns only account-wide notification for member and API-key callers; owner sees both.
	for _, tc := range []struct {
		name      string
		principal *enforcer.Principal
		wantCount int
	}{
		{"owner", owner, 2},
		{"member", member, 1},
		{"apiKey", apiKeyPrincipal, 1},
	} {
		rrList := h.doReq(t, http.MethodGet, "/api/v1/notifications", nil, tc.principal, nil)
		if rrList.Code != http.StatusOK {
			t.Fatalf("%s GET list status = %d, want 200", tc.name, rrList.Code)
		}
		var page gen.NotificationMessageList
		if err := json.Unmarshal(rrList.Body.Bytes(), &page); err != nil {
			t.Fatalf("%s decode list: %v", tc.name, err)
		}
		if len(page.Items) != tc.wantCount {
			t.Errorf("%s GET list count = %d, want %d", tc.name, len(page.Items), tc.wantCount)
		}
		if tc.name != "owner" && len(page.Items) > 0 && page.Items[0].Id == createdPrivate.Id {
			t.Errorf("%s GET list leaked private notification %s", tc.name, createdPrivate.Id)
		}
	}
}

func TestHandler_NilEnforcerFailsClosed(t *testing.T) {
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	store := notifstore.NewMemoryStore(clk)
	svc, err := notify.NewService(notify.Config{Store: store, Clock: clk})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Cloud mode (LocalMode=false) with Enforcer=nil MUST fail closed with 503 unavailable.
	h := notifapi.NewHandler(notifapi.Config{
		Service: svc,
		Clock:   clk,
	})
	r := chi.NewRouter()
	wrapper := &gen.ServerInterfaceWrapper{
		Handler: notifapi.WrapServer(gen.Unimplemented{}, h),
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	}
	r.Post("/api/v1/notifications/send", wrapper.SendNotification)
	r.Get("/api/v1/notifications", wrapper.ListNotifications)
	r.Get("/api/v1/notifications/endpoints", wrapper.ListNotificationEndpoints)
	r.Get("/api/v1/notifications/{notificationId}", wrapper.GetNotification)
	r.Post("/api/v1/notifications/{notificationId}/read", wrapper.MarkNotificationRead)

	principal := enforcer.Principal{
		Subject:   "role:owner",
		UserID:    userOwner,
		AccountID: acctAcme,
	}

	checks := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/notifications/send", `{"scope":"account","title":"hi","body":"there"}`},
		{http.MethodGet, "/api/v1/notifications", ""},
		{http.MethodGet, "/api/v1/notifications/endpoints", ""},
		{http.MethodGet, "/api/v1/notifications/01J00000000000000000000501", ""},
		{http.MethodPost, "/api/v1/notifications/01J00000000000000000000501/read", ""},
	}
	for _, tc := range checks {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), principal))
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if rr.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s with nil Enforcer status = %d, want 503; body=%s", tc.method, tc.path, rr.Code, rr.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rr.Body.Bytes(), &prob); err != nil {
			t.Errorf("%s %s decode problem: %v", tc.method, tc.path, err)
		} else if prob.Code != httpx.CodeUnavailable {
			t.Errorf("%s %s problem.code = %q, want %q", tc.method, tc.path, prob.Code, httpx.CodeUnavailable)
		}
	}
}

func TestWireHugod_ReusesAppSQLiteAndIdempotencyConflict(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	dataDir := t.TempDir()

	a, err := botapp.New(ctx, botapp.Config{
		DataDir:    dataDir,
		SocketPath: filepath.Join(dataDir, "hugod.sock"),
		ListenAddr: "127.0.0.1:0",
		Clock:      clk,
		Registrars: []func(*botapp.App) error{
			localapi.Wire,
			notifapi.WireHugod,
		},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	defer func() {
		if err := a.Close(ctx); err != nil {
			t.Errorf("a.Close: %v", err)
		}
	}()

	newHugodReq := func(method, path, body, idemKey string) *http.Request {
		req := httptest.NewRequest(method, "http://hugod.local"+path, bytes.NewBufferString(body))
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportSocket))
		req.Header.Set("Authorization", "Bearer "+a.InstallToken())
		req.Header.Set("Content-Type", "application/json")
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		return req
	}

	// 1) First POST /api/v1/notifications/send with Idempotency-Key returns 201.
	req1 := newHugodReq(http.MethodPost, "/api/v1/notifications/send", `{"scope":"account","title":"Local alert","body":"First body"}`, "hugod-idem-conflict-1")
	rr1 := httptest.NewRecorder()
	a.Router().ServeHTTP(rr1, req1)
	if rr1.Code != http.StatusCreated {
		t.Fatalf("hugod POST #1 status = %d, want 201; body=%s", rr1.Code, rr1.Body.String())
	}

	// 2) Second POST with same Idempotency-Key and DIFFERENT body returns 409 idempotency_key_reuse.
	req2 := newHugodReq(http.MethodPost, "/api/v1/notifications/send", `{"scope":"account","title":"Local alert","body":"Mutated body"}`, "hugod-idem-conflict-1")
	rr2 := httptest.NewRecorder()
	a.Router().ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusConflict {
		t.Fatalf("hugod POST #2 (same key, different body) status = %d, want 409; body=%s", rr2.Code, rr2.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rr2.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 409 problem: %v", err)
	}
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Errorf("409 problem.code = %q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// 3) GET /api/v1/notifications returns the account-wide notification persisted in hugod's shared SQLite DB.
	reqList := newHugodReq(http.MethodGet, "/api/v1/notifications", "", "")
	rrList := httptest.NewRecorder()
	a.Router().ServeHTTP(rrList, reqList)
	if rrList.Code != http.StatusOK {
		t.Fatalf("hugod GET list status = %d, want 200; body=%s", rrList.Code, rrList.Body.String())
	}
	var list gen.NotificationMessageList
	if err := json.Unmarshal(rrList.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode hugod list: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].Title != "Local alert" {
		t.Fatalf("hugod GET list = %+v, want 1 persisted notification 'Local alert'", list.Items)
	}
}
