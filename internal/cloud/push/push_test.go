package push_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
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
	if _, err := cloudpush.NewWebPushTransport(cloudpush.WebPushConfig{
		AllowInsecureLoopback: true,
	}).Send(ctx, ports.PushMessage{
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

// Bugbot R1 regression tests (#14, #15, #17, #18, #19 + APNs topic).
func TestBugbotR1_WebPushSSRFAndVAPIDSigningAndTopicSanitization(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC))

	// 1. SSRF protection blocks http://, cloud metadata, loopback, RFC1918, and IPv6 loopback by default.
	ssrfTransport := cloudpush.NewWebPushTransport(cloudpush.WebPushConfig{Clock: clk})
	for _, bad := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"https://169.254.169.254/latest/meta-data/",
		"https://127.0.0.1/push",
		"https://10.0.0.5/push",
		"https://192.168.1.10/push",
		"https://[::1]/push",
		"https://localhost/push",
		"http://push.example.com/sub",
	} {
		if _, err := ssrfTransport.Send(ctx, ports.PushMessage{
			Platform: ports.PushPlatformWeb, Token: bad, Title: "t", Body: "b",
		}); err == nil {
			t.Fatalf("expected SSRF/scheme rejection for %q, got nil error", bad)
		}
	}

	// 2. HTTP redirects are refused (CheckRedirect -> ErrUseLastResponse -> non-2xx error).
	redirected := false
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirected = true
		w.WriteHeader(http.StatusCreated)
	}))
	defer targetSrv.Close()
	redirSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL, http.StatusFound)
	}))
	defer redirSrv.Close()

	loopTransport := cloudpush.NewWebPushTransport(cloudpush.WebPushConfig{
		AllowInsecureLoopback: true,
		Clock:                 clk,
	})
	if _, err := loopTransport.Send(ctx, ports.PushMessage{
		Platform: ports.PushPlatformWeb, Token: redirSrv.URL + "/sub", Title: "t", Body: "b",
	}); err == nil {
		t.Fatalf("expected redirect refusal error, got nil")
	}
	if redirected {
		t.Fatalf("WebPush followed HTTP redirect to secondary target")
	}

	// 3. RFC 8292 VAPID ES256 signing & WebPush Topic header sanitization.
	vapidKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	var rawScalar [32]byte
	vapidKey.D.FillBytes(rawScalar[:])
	privB64 := base64.RawURLEncoding.EncodeToString(rawScalar[:])

	var gotAuth, gotTopic string
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTopic = r.Header.Get("Topic")
		w.WriteHeader(http.StatusCreated)
	}))
	defer webSrv.Close()

	signedWeb := cloudpush.NewWebPushTransport(cloudpush.WebPushConfig{
		VAPIDPrivateKey:       privB64,
		Subscriber:            "mailto:security@hugo.ai",
		AllowInsecureLoopback: true,
		Clock:                 clk,
	})
	if _, err := signedWeb.Send(ctx, ports.PushMessage{
		Platform:    ports.PushPlatformWeb,
		Token:       webSrv.URL + "/push/sub1",
		Title:       "Alert",
		Body:        "Body",
		CollapseKey: "approval:01JAPP.bad/chars!@#1234567890",
	}); err != nil {
		t.Fatalf("signed WebPush Send failed: %v", err)
	}
	if strings.Contains(gotAuth, privB64) {
		t.Fatalf("Authorization header leaked raw VAPID private key")
	}
	if !strings.HasPrefix(gotAuth, "vapid t=") || !strings.Contains(gotAuth, ", k=") {
		t.Fatalf("Authorization header = %q, want RFC 8292 vapid t=..., k=...", gotAuth)
	}
	// Verify ES256 JWT signature against derived P-256 public key.
	trimmed := strings.TrimPrefix(gotAuth, "vapid t=")
	jwtAndKey := strings.SplitN(trimmed, ", k=", 2)
	jwtParts := strings.Split(jwtAndKey[0], ".")
	if len(jwtParts) != 3 {
		t.Fatalf("VAPID JWT parts = %d, want 3", len(jwtParts))
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(jwtParts[2])
	if err != nil || len(sigBytes) != 64 {
		t.Fatalf("invalid ES256 sig len=%d err=%v", len(sigBytes), err)
	}
	sum := sha256.Sum256([]byte(jwtParts[0] + "." + jwtParts[1]))
	rInt := new(big.Int).SetBytes(sigBytes[:32])
	sInt := new(big.Int).SetBytes(sigBytes[32:])
	if !ecdsa.Verify(&vapidKey.PublicKey, sum[:], rInt, sInt) {
		t.Fatalf("VAPID ES256 signature verification failed")
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`).MatchString(gotTopic) {
		t.Fatalf("WebPush Topic header = %q, must match ^[A-Za-z0-9_-]{1,32}$", gotTopic)
	}
}

func TestBugbotR1_APNsUUIDv5AndJWTAndTopicAndFCMOAuth2(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 19, 5, 0, 0, time.UTC))

	// Generate ephemeral P-256 .p8 key for APNs ES256 provider JWT.
	apnsKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate APNs P-256 key: %v", err)
	}
	apnsDER, err := x509.MarshalPKCS8PrivateKey(apnsKey)
	if err != nil {
		t.Fatalf("marshal APNs PKCS8: %v", err)
	}
	apnsPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: apnsDER}))

	var gotTopic, gotApnsID, gotAuth string
	apnsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTopic = r.Header.Get("apns-topic")
		gotApnsID = r.Header.Get("apns-id")
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("apns-id", gotApnsID)
		w.WriteHeader(http.StatusOK)
	}))
	defer apnsSrv.Close()

	apns := cloudpush.NewAPNsTransport(cloudpush.APNsConfig{
		Endpoint:      apnsSrv.URL,
		PrivateKeyPEM: apnsPEM,
		KeyID:         "KEY1234567",
		TeamID:        "TEAM123456",
		Client:        apnsSrv.Client(),
		Clock:         clk,
	})
	if _, err := apns.Send(ctx, ports.PushMessage{
		Platform:       ports.PushPlatformAPNs,
		Token:          "ios-dev-tok",
		Title:          "Hello",
		Body:           "World",
		IdempotencyKey: "approval.requested:01JAPP1:tok1",
	}); err != nil {
		t.Fatalf("APNs Send failed: %v", err)
	}
	if gotTopic != "ai.hugo.hugoApp" {
		t.Fatalf("default apns-topic = %q, want ai.hugo.hugoApp", gotTopic)
	}
	uuidv5Re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-5[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !uuidv5Re.MatchString(gotApnsID) {
		t.Fatalf("apns-id = %q, want RFC 4122 UUIDv5", gotApnsID)
	}
	if !strings.HasPrefix(gotAuth, "bearer ") || strings.Contains(gotAuth, "BEGIN PRIVATE KEY") {
		t.Fatalf("APNs Authorization leaked raw PEM or missing bearer JWT: %q", gotAuth)
	}

	// APNs DeviceTokenNotForTopic must NOT prune valid tokens.
	topicMismatchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"reason":"DeviceTokenNotForTopic"}`))
	}))
	defer topicMismatchSrv.Close()
	if _, err := cloudpush.NewAPNsTransport(cloudpush.APNsConfig{
		Endpoint: topicMismatchSrv.URL,
		Client:   topicMismatchSrv.Client(),
	}).Send(ctx, ports.PushMessage{Platform: ports.PushPlatformAPNs, Token: "ios-tok", Title: "t", Body: "b"}); errors.Is(err, ports.ErrPushTokenUnregistered) {
		t.Fatalf("DeviceTokenNotForTopic must NOT return ErrPushTokenUnregistered")
	}

	// Raw PEM passed without KeyID/TeamID must fail closed.
	if _, err := cloudpush.NewAPNsTransport(cloudpush.APNsConfig{
		Endpoint:  apnsSrv.URL,
		AuthToken: apnsPEM,
		Client:    apnsSrv.Client(),
	}).Send(ctx, ports.PushMessage{Platform: ports.PushPlatformAPNs, Token: "ios-tok", Title: "t", Body: "b"}); err == nil {
		t.Fatalf("expected APNs PEM without KeyID/TeamID to fail closed")
	}

	// FCM: real RS256 OAuth2 Service Account JWT exchange; never sends raw SA JSON as Bearer.
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	rsaDER, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatalf("marshal RSA PKCS8: %v", err)
	}
	rsaPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaDER}))

	var tokenExchangeCalled bool
	var fcmAuthHeader string
	fcmMux := http.NewServeMux()
	fcmMux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		tokenExchangeCalled = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"ya29.minted-fcm-oauth-token","expires_in":3600}`))
	})
	fcmMux.HandleFunc("/send", func(w http.ResponseWriter, r *http.Request) {
		fcmAuthHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"projects/hugo/messages/123"}`))
	})
	fcmSrv := httptest.NewServer(fcmMux)
	defer fcmSrv.Close()

	saJSON, _ := json.Marshal(map[string]string{
		"client_email": "push-bot@hugo-test.iam.gserviceaccount.com",
		"private_key":  rsaPEM,
		"token_uri":    fcmSrv.URL + "/token",
		"project_id":   "hugo-test",
	})
	fcm := cloudpush.NewFCMTransport(cloudpush.FCMConfig{
		Endpoint:           fcmSrv.URL + "/send",
		ServiceAccountJSON: string(saJSON),
		Client:             fcmSrv.Client(),
		Clock:              clk,
	})
	if _, err := fcm.Send(ctx, ports.PushMessage{
		Platform: ports.PushPlatformFCM, Token: "fcm-tok", Title: "t", Body: "b",
	}); err != nil {
		t.Fatalf("FCM Send with SA OAuth2 exchange failed: %v", err)
	}
	if !tokenExchangeCalled || fcmAuthHeader != "Bearer ya29.minted-fcm-oauth-token" {
		t.Fatalf("FCM OAuth2 exchange=%v header=%q", tokenExchangeCalled, fcmAuthHeader)
	}

	// Malformed JSON passed as AccessToken must fail closed.
	if _, err := cloudpush.NewFCMTransport(cloudpush.FCMConfig{
		Endpoint:    fcmSrv.URL + "/send",
		AccessToken: `{"not":"valid-sa"}`,
		Client:      fcmSrv.Client(),
	}).Send(ctx, ports.PushMessage{Platform: ports.PushPlatformFCM, Token: "fcm-tok", Title: "t", Body: "b"}); err == nil {
		t.Fatalf("expected raw JSON AccessToken to fail closed")
	}
}

func TestBugbotR1_FailClosedEnforcerWorkerWiringAndFlatMFAAndOTPScrub(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 19, 10, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	fakePush := miscfakes.NewPush()

	tok := corestore.PushToken{
		ID: "01JPT000000000000000000050", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformAPNs), Token: "apns-owner-1", CreatedAt: clk.Now(),
	}
	if err := repo.Put(ctx, tok); err != nil {
		t.Fatalf("put token: %v", err)
	}

	// #15: nil Enforcer MUST fail closed (0 delivered, 1 skipped unentitled).
	failClosedSvc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push:   fakePush,
		Tokens: repo,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	sum, err := failClosedSvc.HandleApprovalRequested(ctx, cloudpush.ApprovalRequestedPayload{
		AccountID: testAcmeAccountID, ApprovalID: "01JAPP_FC", Summary: "Test",
	})
	if err != nil {
		t.Fatalf("HandleApprovalRequested: %v", err)
	}
	if sum.Delivered != 0 || sum.SkippedUnentitle != 1 {
		t.Fatalf("nil enforcer must fail closed: got %+v, want Delivered=0 SkippedUnentitle=1", sum)
	}
	if _, err := failClosedSvc.SendDirectToDevice(ctx, cloudpush.DirectDevicePushRequest{
		AccountID: testAcmeAccountID, Token: tok, Title: "t", Body: "b",
	}); !errors.Is(err, cloudpush.ErrForbidden) {
		t.Fatalf("SendDirectToDevice with nil enforcer err = %v, want ErrForbidden", err)
	}

	// #15 + #17: RoleWorker constructs local Casbin enforcer from core.store AND
	// wires bus runner strictly on RoleWorker (not RoleAPI).
	dbPath := filepath.Join(t.TempDir(), "worker_push_test.db")
	store, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}
	// Seed owner role grouping into DB so worker's local enforcer loads it.
	seedEnf, err := enforcer.New(enforcer.Config{DB: store.DB()})
	if err != nil {
		t.Fatalf("seed enforcer.New: %v", err)
	}
	_, _ = seedEnf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(testOwnerID), "role:owner", enforcer.DomainForAccount(testAcmeAccountID))
	_ = seedEnf.Close(ctx)

	workerBus := corefakes.NewMemoryBus(clk)
	workerApp, err := app.New(
		ctx,
		app.Config{Role: app.RoleWorker, Env: "local", ListenAddr: "127.0.0.1:0"},
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) {
				a.Bus = workerBus
				a.Repos.Register("core.store", store)
				a.Repos.Register("core.push_tokens", ports.PushTokenRepo[corestore.PushToken](repo))
			},
			cloudpush.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New(RoleWorker): %v", err)
	}
	t.Cleanup(func() { _ = workerApp.Close(context.Background()) })

	rawSvc, ok := workerApp.Repos.Lookup(cloudpush.RepoKeyService)
	if !ok {
		t.Fatalf("RoleWorker WireApp did not register push.service")
	}
	workerSvc := rawSvc.(*cloudpush.Service)
	// Verify worker's locally-constructed Casbin enforcer authorizes testOwnerID
	// (fails closed for viewer) instead of silencing valid worker pushes.
	workerSum, err := workerSvc.HandleApprovalRequested(ctx, cloudpush.ApprovalRequestedPayload{
		AccountID: testAcmeAccountID, ApprovalID: "01JAPP_WKR", Summary: "Worker check",
	})
	if err != nil {
		t.Fatalf("workerSvc.HandleApprovalRequested: %v", err)
	}
	if workerSum.Attempted != 1 || workerSum.SkippedUnentitle != 0 {
		t.Fatalf("worker local enforcer should authorize owner: got %+v", workerSum)
	}

	// #17: SubscribeAccountMFA receives flat internal/mfa.MFAEvent on mfa.<accountID>
	// and deduplicates repeated challenge_id.
	mfaFakePush := miscfakes.NewPush()
	mfaSvc, _ := cloudpush.NewService(cloudpush.ServiceConfig{
		Push:     mfaFakePush,
		Tokens:   repo,
		Enforcer: newTestEnforcer(t),
		Bus:      workerBus,
		Clock:    clk,
	})
	_ = mfaSvc.Start(ctx)
	defer func() { _ = mfaSvc.Stop() }()
	if err := mfaSvc.SubscribeAccountMFA(ctx, testAcmeAccountID); err != nil {
		t.Fatalf("SubscribeAccountMFA: %v", err)
	}
	flatMFA, _ := json.Marshal(map[string]any{
		"type":               cloudpush.TopicMFAHITLRequested,
		"account_id":         testAcmeAccountID,
		"bot_id":             testBotAtlasID,
		"run_id":             "01JRUN_FLAT",
		"domain":             "corp.okta.com",
		"sign_in_request_id": "01JSI_999",
		"challenge_id":       "01JCHG_FLAT_1",
	})
	_ = workerBus.Publish(ctx, "mfa."+testAcmeAccountID, flatMFA)
	_ = workerBus.Publish(ctx, "mfa."+testAcmeAccountID, flatMFA) // duplicate must dedupe
	// Account-less client.update.required (per-426) must NOT fan out globally.
	noAcctUpdate, _ := json.Marshal(map[string]any{
		"type": cloudpush.TopicClientUpdateRequired,
		"data": map[string]any{"platform": "ios", "min_supported_version": "0.2.0"},
	})
	_ = workerBus.Publish(ctx, cloudpush.TopicClientUpdateRequired, noAcctUpdate)

	deadline := time.Now().Add(2 * time.Second)
	for len(mfaFakePush.Sent()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if len(mfaFakePush.Sent()) != 1 {
		t.Fatalf("expected exactly 1 deduplicated flat MFA push (and 0 global 426 storm pushes), got %d", len(mfaFakePush.Sent()))
	}
	if !strings.Contains(mfaFakePush.Sent()[0].Title, "corp.okta.com") {
		t.Fatalf("flat MFA domain not decoded: title=%q", mfaFakePush.Sent()[0].Title)
	}

	// #19: ScrubMetadata redacts space/hyphen-grouped 4-10 digit OTPs in free-text
	// values while preserving structured dates & 5-part versions.
	scrubbed := cloudpush.ScrubMetadata(map[string]string{
		"note":        "Enter 123 456 or 987-654 or 1234-567890",
		"app_version": "0.1.0.4567.abcdef123",
		"created_at":  "2026-12-12T19:10:00Z",
		"otp_secret":  "999999",
	})
	if strings.Contains(scrubbed["note"], "123") || strings.Contains(scrubbed["note"], "987") || strings.Contains(scrubbed["note"], "567890") {
		t.Fatalf("ScrubMetadata failed to redact grouped OTP digits: %q", scrubbed["note"])
	}
	if scrubbed["app_version"] != "0.1.0.4567.abcdef123" {
		t.Fatalf("ScrubMetadata mangled structured app_version: %q", scrubbed["app_version"])
	}
	if scrubbed["created_at"] != "2026-12-12T19:10:00Z" {
		t.Fatalf("ScrubMetadata mangled structured created_at: %q", scrubbed["created_at"])
	}
	if _, leaked := scrubbed["otp_secret"]; leaked {
		t.Fatalf("ScrubMetadata kept sensitive key otp_secret")
	}
}

type countingBus struct {
	inner *corefakes.MemoryBus
	mu    sync.Mutex
	open  map[string]int
}

func newCountingBus(clk ports.Clock) *countingBus {
	return &countingBus{
		inner: corefakes.NewMemoryBus(clk),
		open:  make(map[string]int),
	}
}

func (b *countingBus) Publish(ctx context.Context, topic string, payload []byte) error {
	return b.inner.Publish(ctx, topic, payload)
}

func (b *countingBus) Subscribe(ctx context.Context, topic string) (ports.Subscription, error) {
	sub, err := b.inner.Subscribe(ctx, topic)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.open[topic]++
	b.mu.Unlock()
	cs := &countingSub{parent: b, topic: topic, inner: sub}
	if ctx.Done() != nil {
		go func() {
			<-ctx.Done()
			cs.markClosed()
		}()
	}
	return cs, nil
}

func (b *countingBus) topicCount(topic string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.open[topic]
}

func (b *countingBus) totalOpen() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	total := 0
	for _, n := range b.open {
		total += n
	}
	return total
}

type countingSub struct {
	parent *countingBus
	topic  string
	inner  ports.Subscription
	once   sync.Once
}

func (s *countingSub) Messages() <-chan ports.BusMessage { return s.inner.Messages() }

func (s *countingSub) Unsubscribe() error {
	err := s.inner.Unsubscribe()
	s.markClosed()
	return err
}

func (s *countingSub) markClosed() {
	s.once.Do(func() {
		s.parent.mu.Lock()
		if s.parent.open[s.topic] > 0 {
			s.parent.open[s.topic]--
		}
		s.parent.mu.Unlock()
	})
}

func TestAC1_WorkerFallbackEnforcerRunsPolicyWatcher(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 13, 6, 0, 0, 0, time.UTC))

	dbPath := filepath.Join(t.TempDir(), "worker_watcher.db")
	store, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	workerApp, err := app.New(
		ctx,
		app.Config{Role: app.RoleWorker, Env: "local", ListenAddr: "127.0.0.1:0"},
		app.WithClock(clk),
		app.WithRegistrations(func(a *app.App) {
			a.Repos.Register("core.store", store)
		}),
	)
	if err != nil {
		t.Fatalf("app.New(RoleWorker): %v", err)
	}
	t.Cleanup(func() { _ = workerApp.Close(context.Background()) })

	enf, runner := cloudpush.ResolveEnforcerForTest(workerApp)
	if enf == nil {
		t.Fatalf("expected worker fallback enforcer, got nil")
	}
	if runner == nil {
		t.Fatalf("expected non-nil policy watcher RoleRunner for worker fallback enforcer")
	}

	runCtx, cancel := context.WithCancel(ctx)
	cancel()
	done := make(chan error, 1)
	go func() { done <- runner(runCtx) }()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("policy watcher returned unexpected error on cancel: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("policy watcher runner did not return cleanly after context cancellation")
	}
}

func TestAC5_SubscribeAccountMFABeforeStartIsDeferred(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 13, 6, 5, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	_ = repo.Put(ctx, corestore.PushToken{
		ID: "01JPT000000000000000000060", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformAPNs), Token: "apns-owner-defer", CreatedAt: clk.Now(),
	})

	bus := newCountingBus(clk)
	fakePush := miscfakes.NewPush()
	svc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push: fakePush, Tokens: repo, Enforcer: newTestEnforcer(t), Bus: bus, Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	mfaTopic := "mfa." + testAcmeAccountID
	if err := svc.SubscribeAccountMFA(ctx, testAcmeAccountID); err != nil {
		t.Fatalf("SubscribeAccountMFA before Start: %v", err)
	}
	if got := bus.topicCount(mfaTopic); got != 0 {
		t.Fatalf("expected 0 bus subscriptions before Start, got %d", got)
	}

	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = svc.Stop() }()

	if got := bus.topicCount(mfaTopic); got != 1 {
		t.Fatalf("expected exactly 1 MFA bus subscription after Start, got %d", got)
	}

	flatMFA, _ := json.Marshal(map[string]any{
		"type": cloudpush.TopicMFAHITLRequested, "account_id": testAcmeAccountID,
		"domain": "sso.acme.test", "sign_in_request_id": "01JSI_DEFER", "challenge_id": "01JCHG_DEFER",
	})
	_ = bus.Publish(ctx, mfaTopic, flatMFA)
	deadline := time.Now().Add(2 * time.Second)
	for len(fakePush.Sent()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(fakePush.Sent()) != 1 {
		t.Fatalf("expected 1 push delivered on deferred MFA subscription, got %d", len(fakePush.Sent()))
	}
}

func TestAC5_CallerContextCancelDoesNotDetachMFA(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 13, 6, 10, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	_ = repo.Put(ctx, corestore.PushToken{
		ID: "01JPT000000000000000000061", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformAPNs), Token: "apns-owner-ctx", CreatedAt: clk.Now(),
	})

	bus := newCountingBus(clk)
	fakePush := miscfakes.NewPush()
	svc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push: fakePush, Tokens: repo, Enforcer: newTestEnforcer(t), Bus: bus, Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = svc.Stop() }()

	callerCtx, callerCancel := context.WithCancel(ctx)
	if err := svc.SubscribeAccountMFA(callerCtx, testAcmeAccountID); err != nil {
		t.Fatalf("SubscribeAccountMFA: %v", err)
	}
	callerCancel()
	time.Sleep(30 * time.Millisecond)

	mfaTopic := "mfa." + testAcmeAccountID
	if got := bus.topicCount(mfaTopic); got != 1 {
		t.Fatalf("caller context cancel detached MFA subscription: count=%d, want 1", got)
	}

	flatMFA, _ := json.Marshal(map[string]any{
		"type": cloudpush.TopicMFAHITLRequested, "account_id": testAcmeAccountID,
		"domain": "auth.acme.test", "sign_in_request_id": "01JSI_CTX", "challenge_id": "01JCHG_CTX",
	})
	_ = bus.Publish(ctx, mfaTopic, flatMFA)
	deadline := time.Now().Add(2 * time.Second)
	for len(fakePush.Sent()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(fakePush.Sent()) != 1 {
		t.Fatalf("expected MFA push after caller context cancel, got %d", len(fakePush.Sent()))
	}
}

func TestAC5_StopReleasesStartAndMFASubscriptions(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), testAcmeAccountID)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 13, 6, 15, 0, 0, time.UTC))
	repo := newMemoryTokenRepo()
	_ = repo.Put(ctx, corestore.PushToken{
		ID: "01JPT000000000000000000062", AccountID: testAcmeAccountID, UserID: testOwnerID,
		Platform: string(ports.PushPlatformAPNs), Token: "apns-owner-stop", CreatedAt: clk.Now(),
	})

	bus := newCountingBus(clk)
	fakePush := miscfakes.NewPush()
	svc, err := cloudpush.NewService(cloudpush.ServiceConfig{
		Push: fakePush, Tokens: repo, Enforcer: newTestEnforcer(t), Bus: bus, Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.SubscribeAccountMFA(ctx, testAcmeAccountID); err != nil {
		t.Fatalf("SubscribeAccountMFA: %v", err)
	}
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}

	mfaTopic := "mfa." + testAcmeAccountID
	if got := bus.topicCount(mfaTopic); got != 1 {
		t.Fatalf("expected 1 MFA sub after Start, got %d", got)
	}
	if bus.totalOpen() < 2 {
		t.Fatalf("expected Start + MFA subscriptions open, got %d", bus.totalOpen())
	}

	if err := svc.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if got := bus.totalOpen(); got != 0 {
		t.Fatalf("expected 0 open subscriptions after Stop, got %d", got)
	}

	// Restart must re-attach the desired MFA topic automatically.
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("restart Start: %v", err)
	}
	defer func() { _ = svc.Stop() }()
	if got := bus.topicCount(mfaTopic); got != 1 {
		t.Fatalf("expected MFA topic re-attached on restart, got %d", got)
	}
}
