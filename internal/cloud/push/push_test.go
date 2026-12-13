package push_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/sink"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	cloudpush "github.com/hugo-ai/hugo/internal/cloud/push"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
)

const (
	testAcmeAccountID   = "01J00000000000000000000010"
	testGlobexAccountID = "01J00000000000000000000020"

	testOwnerID    = "01J00000000000000000000001"
	testApproverID = "01J00000000000000000000005"
	testViewerID   = "01J00000000000000000000004"
	testGlobexUser = "01J00000000000000000000006"

	testBotAtlasID = "01J00000000000000000000100"
	testConvID     = "01J00000000000000000000200"
)

type mapDeviceLookup struct {
	mu      sync.RWMutex
	byTokID map[string]cloudpush.DeviceMeta
}

func newMapDeviceLookup(entries map[string]cloudpush.DeviceMeta) *mapDeviceLookup {
	cp := make(map[string]cloudpush.DeviceMeta, len(entries))
	for k, v := range entries {
		cp[k] = v
	}
	return &mapDeviceLookup{byTokID: cp}
}

func (m *mapDeviceLookup) LookupTokenDevice(_ context.Context, tok corestore.PushToken) (cloudpush.DeviceMeta, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	meta, ok := m.byTokID[tok.ID]
	return meta, ok, nil
}

type failingUnregisteredPush struct {
	inner             ports.Push
	unregisteredToken string
}

func (f *failingUnregisteredPush) Send(ctx context.Context, msg ports.PushMessage) (ports.PushReceipt, error) {
	if msg.Token == f.unregisteredToken {
		return ports.PushReceipt{}, ports.ErrPushTokenUnregistered
	}
	return f.inner.Send(ctx, msg)
}

func newTestEnforcer(t *testing.T) *enforcer.Enforcer {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "push_authz_test.db")
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}
	enf, err := enforcer.New(enforcer.Config{DB: store.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	acmeDom := enforcer.DomainForAccount(testAcmeAccountID)
	globexDom := enforcer.DomainForAccount(testGlobexAccountID)
	for _, g := range [][3]string{
		{enforcer.SubjectForUser(testOwnerID), "role:owner", acmeDom},
		{enforcer.SubjectForUser(testApproverID), "role:approver", acmeDom},
		{enforcer.SubjectForUser(testViewerID), "role:viewer", acmeDom},
		{enforcer.SubjectForUser(testGlobexUser), "role:owner", globexDom},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("add grouping policy %v: %v", g, err)
		}
	}
	return enf
}

func newMemoryTokenRepo() *corefakes.MemoryRepo[corestore.PushToken] {
	return corefakes.NewMemoryRepo[corestore.PushToken](
		func(t corestore.PushToken) string { return t.ID },
	)
}

// AC1: Given an approval request, when push sends, then each registered device
// of entitled users gets one message and none goes to unentitled users or the
// answering device (plus CR-017 companion endpoints are skipped on fan-out and
// rejected on direct device targeting).
func TestAC1_ApprovalRequestedSendsToEntitledDevicesOnlyAndSkipsAnsweringAndCompanion(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	enf := newTestEnforcer(t)
	fakePush := miscfakes.NewPush()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	tokens := []corestore.PushToken{
		{ID: "01JPT000000000000000000001", AccountID: testAcmeAccountID, UserID: testOwnerID, Platform: string(ports.PushPlatformAPNs), Token: "apns-owner-phone-secret", CreatedAt: clk.Now()},
		{ID: "01JPT000000000000000000002", AccountID: testAcmeAccountID, UserID: testOwnerID, Platform: string(ports.PushPlatformWeb), Token: "https://webpush.example.test/owner-web", CreatedAt: clk.Now()},
		{ID: "01JPT000000000000000000003", AccountID: testAcmeAccountID, UserID: testApproverID, Platform: string(ports.PushPlatformFCM), Token: "fcm-approver-pixel-secret", CreatedAt: clk.Now()},
		// Unentitled viewer (lacks Casbin approval:answer).
		{ID: "01JPT000000000000000000004", AccountID: testAcmeAccountID, UserID: testViewerID, Platform: string(ports.PushPlatformAPNs), Token: "apns-viewer-should-skip", CreatedAt: clk.Now()},
		// Companion device registered on owner (MUST be skipped by CR-017 human-endpoint filter).
		{ID: "01JPT000000000000000000005", AccountID: testAcmeAccountID, UserID: testOwnerID, Platform: string(ports.PushPlatformFCM), Token: "fcm-companion-headless", CreatedAt: clk.Now()},
	}
	for _, tok := range tokens {
		if err := repo.Put(ctx, tok); err != nil {
			t.Fatalf("seed push token %s: %v", tok.ID, err)
		}
	}

	// Token in another tenant (Globex) must never receive Acme pushes.
	globexCtx := ports.WithAccount(context.Background(), testGlobexAccountID)
	if err := repo.Put(globexCtx, corestore.PushToken{
		ID: "01JPT000000000000000000099", AccountID: testGlobexAccountID, UserID: testGlobexUser,
		Platform: string(ports.PushPlatformAPNs), Token: "apns-globex-isolated", CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("seed globex push token: %v", err)
	}

	devLookup := newMapDeviceLookup(map[string]cloudpush.DeviceMeta{
		"01JPT000000000000000000001": {DeviceID: "01JDEV00000000000000000001", EndpointKind: cloudpush.EndpointKindIOS, NotificationsEnabled: true},
		"01JPT000000000000000000002": {DeviceID: "01JDEV00000000000000000002", EndpointKind: cloudpush.EndpointKindWeb, NotificationsEnabled: true},
		"01JPT000000000000000000003": {DeviceID: "01JDEV00000000000000000003", EndpointKind: cloudpush.EndpointKindAndroid, NotificationsEnabled: true},
		"01JPT000000000000000000004": {DeviceID: "01JDEV00000000000000000004", EndpointKind: cloudpush.EndpointKindIOS, NotificationsEnabled: true},
		"01JPT000000000000000000005": {DeviceID: "01JDEV00000000000000000005", EndpointKind: cloudpush.EndpointKindCompanion, NotificationsEnabled: true},
	})

	svc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push:         fakePush,
		Tokens:       repo,
		Enforcer:     enf,
		DeviceLookup: devLookup,
		Clock:        clk,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// 1. Trigger approval.requested.
	summary, err := svc.HandleApprovalRequested(ctx, cloudpush.ApprovalRequestedPayload{
		AccountID:      testAcmeAccountID,
		ApprovalID:     "01JAPP00000000000000000001",
		BotID:          testBotAtlasID,
		BotName:        "Atlas",
		ConversationID: testConvID,
		RunID:          "01JRUN00000000000000000001",
		Summary:        "Send Q4 launch brief email to board",
		Rich: cloudpush.RichContent{
			NotificationID: "01JNTF00000000000000000001",
			IconURL:        "https://cdn.hugo.ai/icons/atlas.png",
			ImageURL:       "https://cdn.hugo.ai/previews/brief.png",
			ActionURL:      "hugo://approvals/01JAPP00000000000000000001",
			Metadata: map[string]string{
				"bot_slug":     "atlas",
				"access_token": "should-be-scrubbed",
			},
		},
	})
	if err != nil {
		t.Fatalf("HandleApprovalRequested: %v", err)
	}
	if summary.Delivered != 3 {
		t.Fatalf("Delivered = %d, want 3 (owner iOS + owner Web + approver Android); summary=%+v", summary.Delivered, summary)
	}
	if summary.SkippedUnentitle != 1 {
		t.Fatalf("SkippedUnentitle = %d, want 1 (viewer)", summary.SkippedUnentitle)
	}
	if summary.SkippedCompanion != 1 {
		t.Fatalf("SkippedCompanion = %d, want 1 (companion endpoint)", summary.SkippedCompanion)
	}

	sent := fakePush.Sent()
	if len(sent) != 3 {
		t.Fatalf("fakePush.Sent() len = %d, want 3", len(sent))
	}
	for _, msg := range sent {
		if msg.UserID == testViewerID || msg.UserID == testGlobexUser {
			t.Fatalf("unentitled or cross-tenant user received push: %s", msg.UserID)
		}
		if msg.DeviceID == "01JDEV00000000000000000005" {
			t.Fatalf("companion endpoint received push")
		}
		if len(msg.Actions) != 2 || msg.Actions[0].ID != cloudpush.ActionAllowOnce || msg.Actions[1].ID != cloudpush.ActionDeny {
			t.Fatalf("unexpected push actions: %+v", msg.Actions)
		}
		if msg.Data["icon_url"] != "https://cdn.hugo.ai/icons/atlas.png" {
			t.Fatalf("missing rich icon_url: %+v", msg.Data)
		}
		if msg.Data["image_url"] != "https://cdn.hugo.ai/previews/brief.png" {
			t.Fatalf("missing rich image_url: %+v", msg.Data)
		}
		if msg.Data["meta.bot_slug"] != "atlas" {
			t.Fatalf("missing sanitized metadata bot_slug: %+v", msg.Data)
		}
		if _, leaked := msg.Data["meta.access_token"]; leaked {
			t.Fatalf("sensitive metadata key access_token was not scrubbed: %+v", msg.Data)
		}
	}

	// 2. Answer from owner's iOS device (01JDEV...01) -> answering device must NOT receive the push.
	ansSummary, err := svc.HandleApprovalAnswered(ctx, cloudpush.ApprovalAnsweredPayload{
		AccountID:         testAcmeAccountID,
		ApprovalID:        "01JAPP00000000000000000001",
		BotID:             testBotAtlasID,
		ConversationID:    testConvID,
		Answer:            cloudpush.ActionAllowOnce,
		AnsweringDeviceID: "01JDEV00000000000000000001",
	})
	if err != nil {
		t.Fatalf("HandleApprovalAnswered: %v", err)
	}
	if ansSummary.Delivered != 2 || ansSummary.SkippedDevice != 1 {
		t.Fatalf("ansSummary = %+v, want Delivered=2 SkippedDevice=1", ansSummary)
	}
	for _, msg := range fakePush.Sent()[3:] {
		if msg.DeviceID == "01JDEV00000000000000000001" {
			t.Fatalf("answering device received approval.answered push")
		}
	}

	// 3. Direct targeting of a companion device MUST fail with ErrCompanionTargetUnsupported and send 0 pushes.
	beforeDirect := len(fakePush.Sent())
	_, err = svc.SendDirectToDevice(ctx, cloudpush.DirectDevicePushRequest{
		AccountID: testAcmeAccountID,
		Token:     tokens[4],
		DeviceMeta: cloudpush.DeviceMeta{
			DeviceID:             "01JDEV00000000000000000005",
			EndpointKind:         cloudpush.EndpointKindCompanion,
			NotificationsEnabled: true,
		},
		Title: "Direct ping",
		Body:  "Should never reach companion",
	})
	if !errors.Is(err, cloudpush.ErrCompanionTargetUnsupported) {
		t.Fatalf("SendDirectToDevice(companion) err = %v, want ErrCompanionTargetUnsupported", err)
	}
	if len(fakePush.Sent()) != beforeDirect {
		t.Fatalf("direct companion target sent %d unexpected pushes", len(fakePush.Sent())-beforeDirect)
	}

	// 4. Verify structured logs never leak raw tokens.
	logs := logBuf.String()
	if !strings.Contains(logs, cloudpush.LogEvent) {
		t.Fatalf("expected structured log event %q in logs", cloudpush.LogEvent)
	}
	for _, secret := range []string{"apns-owner-phone-secret", "fcm-approver-pixel-secret", "should-be-scrubbed"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("log output leaked secret %q: %s", secret, logs)
		}
	}
}

// AC2: Given a token rejected as unregistered by the provider, when push fails,
// then the token row is deleted.
func TestAC2_UnregisteredTokenPrunedFromRepo(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 10, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	enf := newTestEnforcer(t)

	staleTok := corestore.PushToken{
		ID: "01JPT000000000000000000010", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformAPNs), Token: "apns-stale-unregistered", CreatedAt: clk.Now(),
	}
	validTok := corestore.PushToken{
		ID: "01JPT000000000000000000011", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformFCM), Token: "fcm-valid-device", CreatedAt: clk.Now(),
	}
	for _, tok := range []corestore.PushToken{staleTok, validTok} {
		if err := repo.Put(ctx, tok); err != nil {
			t.Fatalf("put token: %v", err)
		}
	}

	// Test live APNs 410 Unregistered + live FCM UNREGISTERED + live Web Push 410 via Router!
	apnsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"reason":"Unregistered"}`))
	}))
	defer apnsSrv.Close()

	fcmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"name":"projects/hugo/messages/ok-1"}`))
	}))
	defer fcmSrv.Close()

	router := cloudpush.NewRouter(cloudpush.RouterConfig{
		APNs: cloudpush.NewAPNsTransport(cloudpush.APNsConfig{Endpoint: apnsSrv.URL, Topic: "ai.hugo.app", Clock: clk}),
		FCM:  cloudpush.NewFCMTransport(cloudpush.FCMConfig{Endpoint: fcmSrv.URL, Clock: clk}),
	})

	svc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push:     router,
		Tokens:   repo,
		Enforcer: enf,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	summary, err := svc.HandleQuestionAsked(ctx, cloudpush.QuestionAskedPayload{
		AccountID:      testAcmeAccountID,
		QuestionID:     "01JQN000000000000000000001",
		BotID:          testBotAtlasID,
		BotName:        "Atlas",
		ConversationID: testConvID,
		Prompt:         "Should I publish to staging or prod?",
	})
	if err != nil {
		t.Fatalf("HandleQuestionAsked: %v", err)
	}
	if summary.Delivered != 1 || summary.PrunedTokens != 1 {
		t.Fatalf("summary = %+v, want Delivered=1 PrunedTokens=1", summary)
	}

	// Verify stale token row was deleted and valid token remains.
	if _, err := repo.Get(ctx, staleTok.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("stale token still present in repo (err=%v), want ErrNotFound", err)
	}
	if _, err := repo.Get(ctx, validTok.ID); err != nil {
		t.Fatalf("valid token unexpectedly removed: %v", err)
	}

	// Also verify FCM UNREGISTERED and Web Push 410 map directly to ErrPushTokenUnregistered.
	fcmGoneSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`))
	}))
	defer fcmGoneSrv.Close()
	if _, err := cloudpush.NewFCMTransport(cloudpush.FCMConfig{Endpoint: fcmGoneSrv.URL}).Send(ctx, ports.PushMessage{
		Platform: ports.PushPlatformFCM, Token: "fcm-dead", Title: "t", Body: "b",
	}); !errors.Is(err, ports.ErrPushTokenUnregistered) {
		t.Fatalf("FCM 404 UNREGISTERED err = %v, want ErrPushTokenUnregistered", err)
	}

	webGoneSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusGone)
	}))
	defer webGoneSrv.Close()
	if _, err := cloudpush.NewWebPushTransport(cloudpush.WebPushConfig{}).Send(ctx, ports.PushMessage{
		Platform: ports.PushPlatformWeb, Token: webGoneSrv.URL + "/sub/1", Title: "t", Body: "b",
	}); !errors.Is(err, ports.ErrPushTokenUnregistered) {
		t.Fatalf("WebPush 410 err = %v, want ErrPushTokenUnregistered", err)
	}

	// Verify fake push unregistered pruning path as well.
	tok2 := corestore.PushToken{
		ID: "01JPT000000000000000000012", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformWeb), Token: "https://webpush.example.test/gone", CreatedAt: clk.Now(),
	}
	_ = repo.Put(ctx, tok2)
	svc2, _ := cloudpush.NewService(cloudpush.ServiceConfig{
		Push:     &failingUnregisteredPush{inner: miscfakes.NewPush(), unregisteredToken: tok2.Token},
		Tokens:   repo,
		Enforcer: enf,
		Clock:    clk,
	})
	sum2, err := svc2.HandleRunFinished(ctx, cloudpush.RunFinishedPayload{
		AccountID: testAcmeAccountID, RunID: "01JRUN00000000000000000009", BotID: testBotAtlasID, ConversationID: testConvID, Status: "succeeded",
	})
	if err != nil || sum2.PrunedTokens != 1 {
		t.Fatalf("HandleRunFinished prune = (%+v, %v), want PrunedTokens=1", sum2, err)
	}
	if _, err := repo.Get(ctx, tok2.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("tok2 still present after ErrPushTokenUnregistered")
	}
}

// AC3: Register a push token, trigger an approval, and assert the recording
// sink at /fake/sink/push received one message per registered entitled token.
func TestAC3_RecordingSinkReceivesPushPerRegisteredToken(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 20, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	enf := newTestEnforcer(t)

	// Mount real hugo-fakes recording sink handler at /fake/sink/.
	sinkHandler := sink.NewHandler()
	mux := http.NewServeMux()
	mux.Handle("/fake/sink/", http.StripPrefix("/fake/sink", sinkHandler))
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Seed 2 entitled registered tokens.
	for _, tok := range []corestore.PushToken{
		{ID: "01JPT000000000000000000020", AccountID: testAcmeAccountID, UserID: testOwnerID, Platform: string(ports.PushPlatformAPNs), Token: "apns-live-tok-1", CreatedAt: clk.Now()},
		{ID: "01JPT000000000000000000021", AccountID: testAcmeAccountID, UserID: testApproverID, Platform: string(ports.PushPlatformFCM), Token: "fcm-live-tok-2", CreatedAt: clk.Now()},
	} {
		if err := repo.Put(ctx, tok); err != nil {
			t.Fatalf("put token: %v", err)
		}
	}

	router := cloudpush.NewRouter(cloudpush.RouterConfig{
		Fallback: cloudpush.NewSinkTransport(srv.URL+"/fake/sink/push", srv.Client(), clk),
	})
	svc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push:     router,
		Tokens:   repo,
		Enforcer: enf,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	summary, err := svc.HandleApprovalRequested(ctx, cloudpush.ApprovalRequestedPayload{
		AccountID:      testAcmeAccountID,
		ApprovalID:     "01JAPP00000000000000000099",
		BotID:          testBotAtlasID,
		BotName:        "Atlas",
		ConversationID: testConvID,
		Summary:        "Deploy release 0.1.0 to dev",
		Rich: cloudpush.RichContent{
			IconURL:  "https://cdn.hugo.ai/icons/atlas.png",
			ImageURL: "https://cdn.hugo.ai/cards/deploy.png",
		},
	})
	if err != nil {
		t.Fatalf("HandleApprovalRequested: %v", err)
	}
	if summary.Delivered != 2 {
		t.Fatalf("Delivered = %d, want 2", summary.Delivered)
	}

	// Query GET /fake/sink/push and verify exactly 2 recorded requests without raw token leaks.
	resp, err := srv.Client().Get(srv.URL + "/fake/sink/push")
	if err != nil {
		t.Fatalf("GET /fake/sink/push: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var bucket sink.BucketResponse
	if err := json.NewDecoder(resp.Body).Decode(&bucket); err != nil {
		t.Fatalf("decode sink bucket: %v", err)
	}
	if bucket.Count != 2 || len(bucket.Requests) != 2 {
		t.Fatalf("sink bucket count = %d (len %d), want 2", bucket.Count, len(bucket.Requests))
	}
	for _, r := range bucket.Requests {
		if strings.Contains(r.Body, "apns-live-tok-1") || strings.Contains(r.Body, "fcm-live-tok-2") {
			t.Fatalf("recording sink body leaked raw push token: %s", r.Body)
		}
		var rec cloudpush.SinkRecord
		if err := json.Unmarshal(r.BodyJSON, &rec); err != nil {
			t.Fatalf("decode SinkRecord: %v", err)
		}
		if rec.Category != cloudpush.CategoryApprovalRequested {
			t.Fatalf("rec.Category = %q, want %q", rec.Category, cloudpush.CategoryApprovalRequested)
		}
		if len(rec.Actions) != 2 || rec.Data["icon_url"] != "https://cdn.hugo.ai/icons/atlas.png" {
			t.Fatalf("unexpected sink record payload: %+v", rec)
		}
	}
}

// AC_CR009_1: MFA push carries masked S04 deep link + badge_count (attentionCount)
// with zero OTP digits or secrets, force_update sends high-priority push, and
// WireApp registers "push.provider" (for CAP-NOTIFY-UNIVERSAL) + "push.service".
func TestAC_CR009_1_MFAPushSecretFreeAndForceUpdateAndWireApp(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	enf := newTestEnforcer(t)
	bus := corefakes.NewMemoryBus(clk)
	fakePush := miscfakes.NewPush()

	if err := repo.Put(ctx, corestore.PushToken{
		ID: "01JPT000000000000000000030", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformAPNs), Token: "apns-owner-mfa", CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("put token: %v", err)
	}

	svc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push:     fakePush,
		Tokens:   repo,
		Enforcer: enf,
		Bus:      bus,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// 1. MFA Quick-Entry push scrubs accidental 6-digit OTP & Bearer secrets.
	mfaSum, err := svc.HandleMFARequested(ctx, cloudpush.MFARequestedPayload{
		AccountID:      testAcmeAccountID,
		ChallengeID:    "01JMFA00000000000000000001",
		BotID:          testBotAtlasID,
		BotName:        "Atlas 482913",
		ConversationID: testConvID,
		RunID:          "01JRUN00000000000000000007",
		SiteDomain:     "github.com code 918273 Bearer secretTok12345",
		AttentionCount: 4,
		Rich: cloudpush.RichContent{
			Metadata: map[string]string{
				"otp_code": "482913",
				"provider": "totp_hitl",
			},
		},
	})
	if err != nil || mfaSum.Delivered != 1 {
		t.Fatalf("HandleMFARequested = (%+v, %v), want Delivered=1", mfaSum, err)
	}
	mfaMsg := fakePush.Sent()[0]
	if mfaMsg.Category != cloudpush.CategoryMFAQuickEntry {
		t.Fatalf("MFA category = %q, want %q", mfaMsg.Category, cloudpush.CategoryMFAQuickEntry)
	}
	if mfaMsg.Data["badge_count"] != "4" || mfaMsg.Data["attention_count"] != "4" {
		t.Fatalf("MFA badge_count/attention_count = (%q, %q), want 4", mfaMsg.Data["badge_count"], mfaMsg.Data["attention_count"])
	}
	if !strings.Contains(mfaMsg.Data["deep_link"], "hugo://bots/"+testBotAtlasID+"/c/"+testConvID+"#mfa-01JMFA") {
		t.Fatalf("unexpected MFA S04 deep link: %q", mfaMsg.Data["deep_link"])
	}
	serializedMFA, _ := json.Marshal(mfaMsg)
	for _, forbidden := range []string{"482913", "918273", "secretTok12345", "otp_code"} {
		if strings.Contains(string(serializedMFA), forbidden) {
			t.Fatalf("MFA push leaked sensitive value %q: %s", forbidden, string(serializedMFA))
		}
	}

	// 2. High-priority force_update push on client.update.required.
	updSum, err := svc.HandleForceUpdateRequired(ctx, cloudpush.ForceUpdatePayload{
		AccountID:           testAcmeAccountID,
		TargetPlatform:      "ios",
		MinSupportedVersion: "0.2.0",
		UpdateURL:           "https://apps.apple.com/app/hugo/id1234567890",
		Message:             "Security update required",
	})
	if err != nil || updSum.Delivered != 1 {
		t.Fatalf("HandleForceUpdateRequired = (%+v, %v), want Delivered=1", updSum, err)
	}
	updMsg := fakePush.Sent()[1]
	if updMsg.Category != cloudpush.CategoryForceUpdate || updMsg.Data["priority"] != "urgent" || updMsg.Data["force_update"] != "true" {
		t.Fatalf("unexpected force_update push: %+v", updMsg)
	}

	// 3. Bus subscription end-to-end delivery.
	busCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := svc.Start(busCtx); err != nil {
		t.Fatalf("svc.Start: %v", err)
	}
	defer func() { _ = svc.Stop() }()

	beforeBus := len(fakePush.Sent())
	evtBytes, _ := json.Marshal(map[string]any{
		"type":            cloudpush.TopicApprovalRequested,
		"account_id":      testAcmeAccountID,
		"bot_id":          testBotAtlasID,
		"conversation_id": testConvID,
		"data": map[string]any{
			"id":      "01JAPPBUS00000000000000001",
			"summary": "Approve bus-triggered command",
		},
	})
	if err := bus.Publish(ctx, cloudpush.TopicApprovalRequested, evtBytes); err != nil {
		t.Fatalf("bus.Publish: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for len(fakePush.Sent()) == beforeBus && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(fakePush.Sent()) != beforeBus+1 {
		t.Fatalf("expected bus-triggered push, got %d new pushes", len(fakePush.Sent())-beforeBus)
	}

	// 4. Verify WireApp registers push.provider (ports.Push) and push.service cleanly.
	cloudApp := &app.App{
		Config: app.Config{Role: app.RoleAPI, Env: "local"},
		Repos:  app.NewRepos(),
		Clock:  clk,
	}
	cloudApp.Repos.Register("core.push_tokens", ports.PushTokenRepo[corestore.PushToken](repo))
	cloudApp.Repos.Register("authz.enforcer", enf)
	cloudpush.WireApp(cloudApp)

	rawProv, ok := cloudApp.Repos.Lookup(cloudpush.RepoKeyProvider)
	if !ok {
		t.Fatalf("WireApp did not register %q", cloudpush.RepoKeyProvider)
	}
	if _, ok := rawProv.(ports.Push); !ok {
		t.Fatalf("%q does not implement ports.Push: %T", cloudpush.RepoKeyProvider, rawProv)
	}
	if _, ok := cloudApp.Repos.Lookup(cloudpush.RepoKeyService); !ok {
		t.Fatalf("WireApp did not register %q", cloudpush.RepoKeyService)
	}
}
