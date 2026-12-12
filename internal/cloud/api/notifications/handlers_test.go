package notifications_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	notifapi "github.com/hugo-ai/hugo/internal/cloud/api/notifications"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/notify"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	notifstore "github.com/hugo-ai/hugo/internal/store/notifications"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

const (
	acctAcme   = "01J00000000000000000000010"
	acctGlobex = "01J00000000000000000000020"
	userOwner  = "01J00000000000000000000001"
	userGlobex = "01J00000000000000000000002"
	userViewer = "01J00000000000000000000004"
	devMacOS   = "01J00000000000000000000101"
	devIOS     = "01J00000000000000000000102"
	devWindows = "01J00000000000000000000103"
	devAndroid = "01J00000000000000000000104"
	devComp    = "01J00000000000000000000105"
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
			('` + acctAcme + `', 'acme', 'Acme', 'team', '` + nowStr + `'),
			('` + acctGlobex + `', 'globex', 'Globex', 'team', '` + nowStr + `')`,
		`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES
			('` + userOwner + `', 'owner@acme.test', 'Acme Owner', 'password', 'active', '` + nowStr + `'),
			('` + userGlobex + `', 'owner@globex.test', 'Globex Owner', 'password', 'active', '` + nowStr + `')`,
		`INSERT INTO devices (id, account_id, name, kind, endpoint_kind, notifications_enabled, public_key, version, last_seen_at, created_at) VALUES
			('` + devMacOS + `', '` + acctAcme + `', 'MacBook Pro', 'desktop', 'macos', 1, X'01', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devIOS + `', '` + acctAcme + `', 'iPhone', 'mobile', 'ios', 1, X'02', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devWindows + `', '` + acctAcme + `', 'Windows PC', 'desktop', 'windows', 1, X'03', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devAndroid + `', '` + acctAcme + `', 'Pixel', 'mobile', 'android', 1, X'04', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devWeb + `', '` + acctAcme + `', 'Chrome Web', 'desktop', 'web', 1, X'06', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devComp + `', '` + acctAcme + `', 'Atlas box', 'companion', 'companion', 0, X'05', '0.1.0', '` + nowStr + `', '` + nowStr + `'),
			('` + devGlobex + `', '` + acctGlobex + `', 'Globex iPhone', 'mobile', 'ios', 1, X'99', '0.1.0', '` + nowStr + `', '` + nowStr + `')`,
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

	// 1) Device-specific send to iPhone succeeds with 1 delivery.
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
	viewer := &enforcer.Principal{
		Subject:   "role:viewer",
		UserID:    userViewer,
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

	// 4) Create notification in Acme, then attempt GET from Globex -> 404 + refusal audit row.
	rrCreate := h.doReq(t, http.MethodPost, "/api/v1/notifications/send", map[string]any{
		"scope": "account",
		"title": "Acme private alert",
		"body":  "Tenant isolated.",
	}, owner, nil)
	if rrCreate.Code != http.StatusCreated {
		t.Fatalf("create acme notification status = %d, want 201", rrCreate.Code)
	}
	var created gen.NotificationMessage
	_ = json.Unmarshal(rrCreate.Body.Bytes(), &created)

	beforeGetAudits := len(h.auditor.events)
	rrXTenantGet := h.doReq(t, http.MethodGet, "/api/v1/notifications/"+created.Id, nil, globexOwner, nil)
	if rrXTenantGet.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET notification status = %d, want 404", rrXTenantGet.Code)
	}
	if len(h.auditor.events) <= beforeGetAudits {
		t.Error("expected cross-tenant refusal audit event on cross-tenant GET notification 404")
	}
}
