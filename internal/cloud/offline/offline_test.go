package offline_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/yamux"

	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/offline"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tunnel/forward"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	acctAcme      = "01J0000000000000000000ACME"
	acctGlobex    = "01J00000000000000000GLOBEX"
	userOwnerAcme = "01J000000000000000USR0ACME"
	userMember    = "01J000000000000000USR1ACME"
	userGlobex    = "01J000000000000000USR0GLOB"
	botAtlas      = "01J000000000000000BOTATLAS"
	devAcmeHost   = "01J000000000000000DEV0ACME"
	devGlobexHost = "01J000000000000000DEV0GLOB"
	convAcme      = "01J000000000000000CNV0ACME"
	compAcme      = "01J000000000000000CMP0ACME"
	approvalAcme  = "01J000000000000000APR0ACME"
	runAcme       = "01J000000000000000RUN0ACME"
	msgAcme       = "01J000000000000000MSG0ACME"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

type testDeviceLookup struct {
	devs map[string]devices.Device
}

func (l *testDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (devices.Device, error) {
	d, ok := l.devs[deviceID]
	if !ok {
		return devices.Device{}, ports.ErrNotFound
	}
	return d, nil
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type offlineFixture struct {
	clk           *corefakes.FakeClock
	bus           *corefakes.MemoryBus
	push          *miscfakes.Push
	logs          *syncLogBuffer
	logger        *slog.Logger
	sessions      *tunnelhub.Registry
	botsRepo      *corefakes.MemoryRepo[bots.Bot]
	convsRepo     *corefakes.MemoryRepo[bots.Conversation]
	leasesRepo    *corefakes.MemoryRepo[devices.BotLease]
	devicesRepo   *corefakes.MemoryRepo[devices.Device]
	computersRepo *corefakes.MemoryRepo[computers.Computer]
	pushTokens    *corefakes.MemoryRepo[corestore.PushToken]
	idemRepo      *corefakes.MemoryRepo[httpx.IdempotencyRecord]
	resolver      *forward.TargetResolver
	fwd           *forward.Forwarder
	cmdStore      *commands.MemoryStore
	cmdQueue      *commands.Queue
	notifier      *offline.Notifier
	queue         *offline.Queue
}

func newOfflineFixture(t *testing.T) *offlineFixture {
	t.Helper()

	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	bus := corefakes.NewMemoryBus(clk)
	pushFake := miscfakes.NewPush()
	logBuf := &syncLogBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	sessions := tunnelhub.NewRegistry()

	botsRepo := corefakes.NewMemoryRepo(func(b bots.Bot) string { return b.ID })
	convsRepo := corefakes.NewMemoryRepo(func(c bots.Conversation) string { return c.ID })
	leasesRepo := corefakes.NewMemoryRepo(func(l devices.BotLease) string { return l.BotID })
	devicesRepo := corefakes.NewMemoryRepo(func(d devices.Device) string { return d.ID })
	computersRepo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
	pushTokens := corefakes.NewMemoryRepo(func(p corestore.PushToken) string { return p.ID })
	idemRepo := corefakes.NewMemoryRepo(
		httpx.IdempotencyRecordID,
		corefakes.WithClone(httpx.CloneIdempotencyRecord),
	)

	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	globexCtx := ports.WithAccount(context.Background(), acctGlobex)

	if err := devicesRepo.Put(acmeCtx, devices.Device{
		ID:        devAcmeHost,
		AccountID: acctAcme,
		Name:      "acme-laptop",
		Kind:      devices.DeviceKindDesktop,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}
	if err := devicesRepo.Put(globexCtx, devices.Device{
		ID:        devGlobexHost,
		AccountID: acctGlobex,
		Name:      "globex-laptop",
		Kind:      devices.DeviceKindDesktop,
	}); err != nil {
		t.Fatalf("seed globex device: %v", err)
	}

	if err := botsRepo.Put(acmeCtx, bots.Bot{
		ID:        botAtlas,
		AccountID: acctAcme,
		Name:      "atlas",
		Placement: forward.PlacementHost,
	}); err != nil {
		t.Fatalf("seed atlas bot: %v", err)
	}

	// Expired lease on devAcmeHost so TargetResolver reports ErrBotOffline while
	// preserving devAcmeHost for durable command queuing.
	if err := leasesRepo.Put(acmeCtx, devices.BotLease{
		BotID:     botAtlas,
		AccountID: acctAcme,
		DeviceID:  devAcmeHost,
		Fence:     1,
		ExpiresAt: now.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("seed expired lease: %v", err)
	}

	botIDCopy := botAtlas
	if err := convsRepo.Put(acmeCtx, bots.Conversation{
		ID:        convAcme,
		AccountID: acctAcme,
		BotID:     &botIDCopy,
		Kind:      "dm",
	}); err != nil {
		t.Fatalf("seed conversation: %v", err)
	}

	devIDCopy := devAcmeHost
	if err := computersRepo.Put(acmeCtx, computers.Computer{
		ID:        compAcme,
		AccountID: acctAcme,
		Name:      "atlas-box",
		State:     "running",
		DeviceID:  &devIDCopy,
	}); err != nil {
		t.Fatalf("seed computer: %v", err)
	}

	// Seed push tokens for acme owner and globex user (to prove tenant isolation).
	if err := pushTokens.Put(acmeCtx, corestore.PushToken{
		ID:        "01J000000000000000PT0ACME1",
		AccountID: acctAcme,
		UserID:    userOwnerAcme,
		Platform:  string(ports.PushPlatformAPNs),
		Token:     "apns-secret-token-acme-owner-1",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme apns token: %v", err)
	}
	if err := pushTokens.Put(acmeCtx, corestore.PushToken{
		ID:        "01J000000000000000PT0ACME2",
		AccountID: acctAcme,
		UserID:    userOwnerAcme,
		Platform:  string(ports.PushPlatformWeb),
		Token:     "webpush-secret-token-acme-owner-2",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme web token: %v", err)
	}
	if err := pushTokens.Put(globexCtx, corestore.PushToken{
		ID:        "01J000000000000000PT0GLOB1",
		AccountID: acctGlobex,
		UserID:    userGlobex,
		Platform:  string(ports.PushPlatformFCM),
		Token:     "fcm-secret-token-globex-1",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex push token: %v", err)
	}

	resolver, err := forward.NewTargetResolver(forward.TargetResolverConfig{
		Bots:      botsRepo,
		Leases:    leasesRepo,
		Computers: computersRepo,
		Devices:   devicesRepo,
		Online: forward.OnlineCheckerFunc(func(_ context.Context, accountID, deviceID string) bool {
			sess, gErr := sessions.GetForAccount(accountID, deviceID)
			return gErr == nil && sess != nil && !sess.IsClosed()
		}),
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewTargetResolver: %v", err)
	}

	fwd, err := forward.New(forward.Config{
		Sessions:       sessions,
		TargetResolver: resolver,
		Clock:          clk,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("forward.New: %v", err)
	}

	notifier, err := offline.NewNotifier(offline.NotifierConfig{
		Bus:        bus,
		Push:       pushFake,
		PushTokens: pushTokens,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewNotifier: %v", err)
	}

	cmdStore := commands.NewMemoryStore(clk)
	cmdQueue, err := commands.NewQueue(commands.QueueConfig{
		Store:             cmdStore,
		Bus:               bus,
		Clock:             clk,
		Logger:            logger,
		DrainPollInterval: 20 * time.Millisecond,
		OnAck:             notifier.OnAck,
	})
	if err != nil {
		t.Fatalf("commands.NewQueue: %v", err)
	}

	q, err := offline.NewQueue(offline.QueueConfig{
		Forwarder:       fwd,
		Commands:        cmdQueue,
		TargetResolver:  resolver,
		Conversations:   convsRepo,
		Computers:       computersRepo,
		IdempotencyRepo: idemRepo,
		Notifier:        notifier,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("offline.NewQueue: %v", err)
	}

	return &offlineFixture{
		clk:           clk,
		bus:           bus,
		push:          pushFake,
		logs:          logBuf,
		logger:        logger,
		sessions:      sessions,
		botsRepo:      botsRepo,
		convsRepo:     convsRepo,
		leasesRepo:    leasesRepo,
		devicesRepo:   devicesRepo,
		computersRepo: computersRepo,
		pushTokens:    pushTokens,
		idemRepo:      idemRepo,
		resolver:      resolver,
		fwd:           fwd,
		cmdStore:      cmdStore,
		cmdQueue:      cmdQueue,
		notifier:      notifier,
		queue:         q,
	}
}

func acmeOwnerCtx() context.Context {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	return enforcer.WithPrincipal(ctx, enforcer.Principal{
		Subject:   "user:" + userOwnerAcme,
		UserID:    userOwnerAcme,
		AccountID: acctAcme,
	})
}

func globexOwnerCtx() context.Context {
	ctx := ports.WithAccount(context.Background(), acctGlobex)
	return enforcer.WithPrincipal(ctx, enforcer.Principal{
		Subject:   "user:" + userGlobex,
		UserID:    userGlobex,
		AccountID: acctGlobex,
	})
}

// TestAC1_SendMessageWhileOfflineThenReconnectRunsAndPushes verifies AC-1:
// Given the bot is offline, when a message is sent, then the response is 202
// with `queued: true` and after reconnect the run executes, `message.delivered`
// is published, and a push is recorded in the fake.
func TestAC1_SendMessageWhileOfflineThenReconnectRunsAndPushes(t *testing.T) {
	t.Parallel()

	fx := newOfflineFixture(t)

	deliveredSub, err := fx.bus.Subscribe(context.Background(), offline.EventTypeMessageDelivered)
	if err != nil {
		t.Fatalf("bus Subscribe(message.delivered): %v", err)
	}
	t.Cleanup(func() { _ = deliveredSub.Unsubscribe() })

	router := chi.NewRouter()
	router.With(fx.queue.Middleware()).Post("/api/v1/conversations/{conversationId}/messages", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("fallback handler should not execute when offline middleware intercepts")
	})

	const secretBody = "CONFIDENTIAL_MSG_CONTENT_XYZ_987"
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/conversations/"+convAcme+"/messages",
		strings.NewReader(`{"text":"`+secretBody+`"}`),
	).WithContext(acmeOwnerCtx())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(httpx.HeaderIdempotencyKey, "send-offline-ac1")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	// 1. Offline send returns 202 with queued: true and canonical headers.
	if rec.Code != http.StatusAccepted {
		t.Fatalf("offline sendMessage status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get(offline.HeaderQueued); got != "true" {
		t.Errorf("%s = %q, want true", offline.HeaderQueued, got)
	}
	if got := rec.Header().Get(offline.HeaderCommandCSeq); got != "1" {
		t.Errorf("%s = %q, want 1", offline.HeaderCommandCSeq, got)
	}
	if got := rec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("%s = %q, want %q", buildinfo.HeaderVersion, got, buildinfo.FullVersion())
	}
	if strings.Contains(rec.Body.String(), secretBody) {
		t.Fatalf("202 response leaked message content: %s", rec.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal 202 response: %v (body=%s)", err, rec.Body.String())
	}
	if queued, ok := body["queued"].(bool); !ok || !queued {
		t.Fatalf("202 response queued = %#v, want true", body["queued"])
	}
	if body["operation"] != "sendMessage" {
		t.Errorf("202 response operation = %#v, want sendMessage", body["operation"])
	}
	if body["command_type"] != offline.CommandSendMessage {
		t.Errorf("202 response command_type = %#v, want %q", body["command_type"], offline.CommandSendMessage)
	}
	if body["bot_id"] != botAtlas {
		t.Errorf("202 response bot_id = %#v, want %q", body["bot_id"], botAtlas)
	}
	if body["conversation_id"] != convAcme {
		t.Errorf("202 response conversation_id = %#v, want %q", body["conversation_id"], convAcme)
	}

	// Verify command is durably pending and no push was sent before reconnect.
	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	unacked, err := fx.cmdQueue.ListUnacked(acmeCtx, devAcmeHost, 10)
	if err != nil || len(unacked) != 1 {
		t.Fatalf("ListUnacked while offline = %d (err=%v), want 1", len(unacked), err)
	}
	if len(fx.push.Sent()) != 0 {
		t.Fatalf("expected 0 pushes while bot is offline, got %d", len(fx.push.Sent()))
	}

	// 2. Reconnect bot over a real sync stream; bot applier executes the queued run.
	reg := commands.NewRegistry()
	var (
		runExecuted atomic.Bool
		gotPayload  offline.QueuedCommandPayload
		payloadMu   sync.Mutex
	)
	if err := reg.Register(offline.CommandSendMessage, func(_ context.Context, cmd ports.Command) (ports.CommandResult, error) {
		var qp offline.QueuedCommandPayload
		if err := json.Unmarshal(cmd.Payload, &qp); err != nil {
			return ports.CommandResult{Rejected: true, Reason: "invalid payload"}, nil
		}
		payloadMu.Lock()
		gotPayload = qp
		payloadMu.Unlock()
		runExecuted.Store(true)
		return ports.CommandResult{
			Data: json.RawMessage(`{"run_id":"` + runAcme + `","message_id":"` + msgAcme + `","status":"done"}`),
		}, nil
	}); err != nil {
		t.Fatalf("Register(message.send): %v", err)
	}

	inboxStore := commands.NewMemoryInboxStore()
	inbox, err := commands.NewInbox(commands.InboxConfig{
		Registry: reg,
		Store:    inboxStore,
		Recorder: inboxStore,
		Clock:    fx.clk,
	})
	if err != nil {
		t.Fatalf("commands.NewInbox: %v", err)
	}

	cloudConn, botConn := net.Pipe()
	streamCtx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()

	cloudDone := make(chan error, 1)
	go func() {
		cloudDone <- fx.cmdQueue.ServeStream(streamCtx, acctAcme, devAcmeHost, cloudConn)
	}()
	botDone := make(chan error, 1)
	go func() {
		botDone <- inbox.RunStream(streamCtx, acctAcme, devAcmeHost, botConn)
	}()

	// Wait for message.delivered event on ports.Bus.
	var delivered offline.MessageDeliveredEvent
	select {
	case msg := <-deliveredSub.Messages():
		if msg.Topic != offline.EventTypeMessageDelivered {
			t.Fatalf("bus topic = %q, want %q", msg.Topic, offline.EventTypeMessageDelivered)
		}
		if strings.Contains(string(msg.Payload), secretBody) {
			t.Fatalf("message.delivered bus event leaked message content: %s", string(msg.Payload))
		}
		if err := json.Unmarshal(msg.Payload, &delivered); err != nil {
			t.Fatalf("unmarshal message.delivered: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %s event on bus", offline.EventTypeMessageDelivered)
	}

	cancelStream()
	_ = cloudConn.Close()
	_ = botConn.Close()
	<-cloudDone
	<-botDone

	// 3. Assert the run executed on reconnect with the original queued payload.
	if !runExecuted.Load() {
		t.Fatalf("expected bot applier to execute queued run after reconnect")
	}
	payloadMu.Lock()
	if gotPayload.OperationID != "sendMessage" || gotPayload.BotID != botAtlas || gotPayload.ConversationID != convAcme || gotPayload.UserID != userOwnerAcme {
		t.Fatalf("applier received unexpected payload metadata: %+v", gotPayload)
	}
	payloadMu.Unlock()

	// 4. Assert message.delivered event metadata.
	if delivered.Type != offline.EventTypeMessageDelivered ||
		delivered.AccountID != acctAcme ||
		delivered.DeviceID != devAcmeHost ||
		delivered.BotID != botAtlas ||
		delivered.ConversationID != convAcme ||
		delivered.RunID != runAcme ||
		delivered.MessageID != msgAcme ||
		delivered.CSeq != 1 ||
		!delivered.LateDelivery {
		t.Fatalf("unexpected MessageDeliveredEvent: %+v", delivered)
	}

	// 5. Assert push recorded in miscfakes.Push for acme owner only (never globex).
	deadline := time.Now().Add(2 * time.Second)
	for len(fx.push.Sent()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	sentPushes := fx.push.Sent()
	if len(sentPushes) != 2 {
		t.Fatalf("push fake recorded %d pushes, want 2 (acme APNs + Web Push only): %+v", len(sentPushes), sentPushes)
	}
	for _, p := range sentPushes {
		if p.AccountID != acctAcme || p.UserID != userOwnerAcme || p.DeviceID != devAcmeHost {
			t.Errorf("push targeted wrong tenant/user/device: %+v", p)
		}
		if p.Category != offline.EventTypeMessageDelivered {
			t.Errorf("push Category = %q, want %q", p.Category, offline.EventTypeMessageDelivered)
		}
		if p.Data["run_id"] != runAcme || p.Data["conversation_id"] != convAcme || p.Data["late_delivery"] != "true" {
			t.Errorf("push Data missing expected correlation fields: %+v", p.Data)
		}
		if strings.Contains(p.Title, secretBody) || strings.Contains(p.Body, secretBody) {
			t.Errorf("push leaked message content: %+v", p)
		}
	}

	// 6. Assert structured api.api_offline logs carry required fields and zero secrets/content.
	logText := fx.logs.String()
	for _, forbidden := range []string{secretBody, "apns-secret-token", "webpush-secret-token", "fcm-secret-token", "@acme.test"} {
		if strings.Contains(logText, forbidden) {
			t.Fatalf("logs leaked forbidden secret/content %q:\n%s", forbidden, logText)
		}
	}
	outcomes := make(map[string]bool)
	for _, line := range strings.Split(strings.TrimSpace(logText), "\n") {
		if line == "" {
			continue
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry["msg"] == offline.LogEvent {
			if out, ok := entry["outcome"].(string); ok {
				outcomes[out] = true
			}
			for _, reqField := range []string{"account_id", "bot_id", "run_id", "outcome"} {
				if _, present := entry[reqField]; !present {
					t.Errorf("api.api_offline log missing field %q: %s", reqField, line)
				}
			}
		}
	}
	for _, want := range []string{"queued", "delivered", "push_sent"} {
		if !outcomes[want] {
			t.Errorf("expected api.api_offline outcome %q in logs; got outcomes=%v\nlogs:\n%s", want, outcomes, logText)
		}
	}
}

// TestAC2_NonQueueableLiveOperationReturns503BotOffline verifies AC-2:
// Given a non-queueable live operation (open terminal), when the bot is offline,
// then the response is 503 `bot_offline` with zero commands queued.
func TestAC2_NonQueueableLiveOperationReturns503BotOffline(t *testing.T) {
	t.Parallel()

	fx := newOfflineFixture(t)

	router := chi.NewRouter()
	router.With(fx.queue.Middleware()).Get("/api/v1/computers/{computerId}/terminal", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("terminal handler should not run when bot is offline")
	})
	router.With(fx.queue.Middleware()).Get("/api/v1/computers/{computerId}/screen", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("screen handler should not run when bot is offline")
	})
	router.With(fx.queue.Middleware()).Get("/api/v1/runs/{runId}/events", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("run events handler should not run when bot is offline")
	})
	router.With(fx.queue.Middleware()).Post("/api/v1/bots/{botId}/teach/sessions", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("teach handler should not run when bot is offline")
	})
	router.With(fx.queue.Middleware()).Post("/api/v1/bots/{botId}/unknown-live-op", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("unknown live op should fail closed 503")
	})

	cases := []struct {
		name   string
		method string
		path   string
	}{
		{name: "open_terminal", method: http.MethodGet, path: "/api/v1/computers/" + compAcme + "/terminal"},
		{name: "open_screen", method: http.MethodGet, path: "/api/v1/computers/" + compAcme + "/screen"},
		{name: "stream_run_events", method: http.MethodGet, path: "/api/v1/runs/" + runAcme + "/events"},
		{name: "start_teach_session", method: http.MethodPost, path: "/api/v1/bots/" + botAtlas + "/teach/sessions"},
		{name: "unregistered_fails_closed", method: http.MethodPost, path: "/api/v1/bots/" + botAtlas + "/unknown-live-op"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s status = %d, want 503 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Errorf("%s Content-Type = %q, want %q", tc.name, ct, httpx.ContentTypeProblemJSON)
			}
			if ver := rec.Header().Get(buildinfo.HeaderVersion); ver != buildinfo.FullVersion() {
				t.Errorf("%s %s = %q, want %q", tc.name, buildinfo.HeaderVersion, ver, buildinfo.FullVersion())
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("%s unmarshal problem: %v", tc.name, err)
			}
			if prob.Status != http.StatusServiceUnavailable || prob.Code != httpx.CodeBotOffline {
				t.Fatalf("%s problem = %+v, want status=503 code=%q", tc.name, prob, httpx.CodeBotOffline)
			}
		})
	}

	// Cross-tenant access to acme's computer terminal returns 404 without leaking existence.
	t.Run("cross_tenant_computer_returns_404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/computers/"+compAcme+"/terminal", nil).WithContext(globexOwnerCtx())
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant terminal status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
		}
	})

	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	unacked, err := fx.cmdQueue.ListUnacked(acmeCtx, devAcmeHost, 10)
	if err != nil {
		t.Fatalf("ListUnacked: %v", err)
	}
	if len(unacked) != 0 {
		t.Fatalf("expected 0 commands queued for non-queueable operations, got %d", len(unacked))
	}
	if len(fx.push.Sent()) != 0 {
		t.Fatalf("expected 0 pushes for non-queueable operations, got %d", len(fx.push.Sent()))
	}
}

// TestAC3_QueueableOperationsIdempotencyDrainEdgeCasesAndWireApp verifies AC-3:
// queueable operation classification (send message, answer approval, config
// writes), online live forwarding, Idempotency-Key replay/conflict/concurrency,
// rejected drain handling, stale push-token pruning, bus-driven dedup, input
// validation, and hugo-cloud WireApp composition.
func TestAC3_QueueableOperationsIdempotencyDrainEdgeCasesAndWireApp(t *testing.T) {
	t.Parallel()

	t.Run("queueable_operations_mark_and_enqueue", func(t *testing.T) {
		fx := newOfflineFixture(t)

		wantQueueable := []struct {
			opID    string
			method  string
			path    string
			cmdType string
		}{
			{"sendMessage", http.MethodPost, "/api/v1/conversations/" + convAcme + "/messages", offline.CommandSendMessage},
			{"sendChannelMessage", http.MethodPost, "/api/v1/channels/01J000000000000000CHN0ACME/messages", offline.CommandSendChannelMessage},
			{"answerApproval", http.MethodPost, "/api/v1/approvals/" + approvalAcme + "/answer", offline.CommandApprovalAnswer},
			{"updateBot", http.MethodPatch, "/api/v1/bots/" + botAtlas, offline.CommandBotConfigWrite},
			{"putBotInstructions", http.MethodPut, "/api/v1/bots/" + botAtlas + "/instructions", offline.CommandBotConfigWrite},
			{"createRoutine", http.MethodPost, "/api/v1/bots/" + botAtlas + "/routines", offline.CommandRoutineConfigWrite},
			{"putSkill", http.MethodPut, "/api/v1/skills/01J000000000000000SKL0ACME", offline.CommandSkillConfigWrite},
			{"createMcpServer", http.MethodPost, "/api/v1/mcp/servers", offline.CommandMCPConfigWrite},
			{"installPlugin", http.MethodPost, "/api/v1/plugins/install", offline.CommandPluginConfigWrite},
			{"writeMemoryFile", http.MethodPut, "/api/v1/bots/" + botAtlas + "/memory/file", offline.CommandMemoryConfigWrite},
			{"putPolicyRules", http.MethodPut, "/api/v1/policies", offline.CommandPolicyPut},
		}

		for i, tc := range wantQueueable {
			if !offline.IsQueueable(tc.opID) {
				t.Fatalf("IsQueueable(%q) = false, want true", tc.opID)
			}
			op, ok := offline.ClassifyRoute(tc.method, tc.path)
			if !ok || op.ID != tc.opID || !op.Queueable || op.CommandType != tc.cmdType {
				t.Fatalf("ClassifyRoute(%s %s) = (%+v, %v), want id=%q queueable=true cmd=%q", tc.method, tc.path, op, ok, tc.opID, tc.cmdType)
			}

			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"ok":true}`)).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			fx.fwd.ForwardHTTP(rec, req, devAcmeHost, fx.queue.RouteOptions(op))

			if rec.Code != http.StatusAccepted {
				t.Fatalf("%s offline status = %d, want 202 (body=%s)", tc.opID, rec.Code, rec.Body.String())
			}
			var resp map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("%s decode 202: %v", tc.opID, err)
			}
			if resp["queued"] != true {
				t.Fatalf("%s queued = %#v, want true", tc.opID, resp["queued"])
			}
			if int(resp["command_cseq"].(float64)) != i+1 {
				t.Fatalf("%s cseq = %v, want %d", tc.opID, resp["command_cseq"], i+1)
			}
		}

		for _, liveOp := range []string{"openComputerTerminal", "openComputerScreen", "streamRunEvents", "testMcpServer", "startTeachSession", "takeOverSignIn", "unknownOp"} {
			if offline.IsQueueable(liveOp) {
				t.Fatalf("IsQueueable(%q) = true, want false", liveOp)
			}
		}
	})

	t.Run("online_bot_forwards_live_without_queuing", func(t *testing.T) {
		fx := newOfflineFixture(t)

		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("ed25519.GenerateKey: %v", err)
		}
		ver := "0.1.0.0.dev"
		lookup := &testDeviceLookup{
			devs: map[string]devices.Device{
				devAcmeHost: {
					ID:        devAcmeHost,
					AccountID: acctAcme,
					Name:      "acme-desktop",
					Kind:      devices.DeviceKindDesktop,
					PublicKey: pub,
					Version:   &ver,
					CreatedAt: fx.clk.Now(),
				},
			},
		}
		h := tunnelhub.New(tunnelhub.Config{
			Verifier:   authdevices.NewVerifier(lookup, nil),
			ServerName: "hugo.localtest.me",
			ReplicaID:  "replica-online-test",
		})
		hubMux := http.NewServeMux()
		hubMux.Handle("/api/v1/tunnel", h)
		hubSrv := httptest.NewServer(hubMux)
		t.Cleanup(func() {
			hubSrv.Close()
			_ = h.Close()
		})

		dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dialCancel()
		wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"
		ws, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
			Subprotocols: []string{tunnelhub.Subprotocol},
		})
		if err != nil {
			t.Fatalf("websocket.Dial: %v", err)
		}
		_, rawChallenge, err := ws.Read(dialCtx)
		if err != nil {
			t.Fatalf("read challenge: %v", err)
		}
		var ch tunnelhub.ChallengeFrame
		if err := json.Unmarshal(rawChallenge, &ch); err != nil {
			t.Fatalf("unmarshal challenge: %v", err)
		}
		nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
		if err != nil {
			t.Fatalf("decode nonce: %v", err)
		}
		sig, err := authdevices.SignChallenge(priv, nonce, devAcmeHost, ch.ServerName)
		if err != nil {
			t.Fatalf("SignChallenge: %v", err)
		}
		authBytes, err := json.Marshal(tunnelhub.AuthFrame{
			Type:      "auth",
			DeviceID:  devAcmeHost,
			Signature: base64.StdEncoding.EncodeToString(sig),
			Version:   ver,
			Platform:  string(prodcap.PlatformHugod),
			BotIDs:    []string{botAtlas},
		})
		if err != nil {
			t.Fatalf("marshal auth: %v", err)
		}
		if err := ws.Write(dialCtx, websocket.MessageText, authBytes); err != nil {
			t.Fatalf("write auth: %v", err)
		}
		_, rawReady, err := ws.Read(dialCtx)
		if err != nil {
			t.Fatalf("read ready: %v", err)
		}
		var ready tunnelhub.ReadyFrame
		if err := json.Unmarshal(rawReady, &ready); err != nil || ready.Type != "ready" {
			t.Fatalf("unexpected ready frame: %+v (err=%v)", ready, err)
		}

		ws.SetReadLimit(-1)
		connCtx, connCancel := context.WithCancel(context.Background())
		netConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
		ymxCfg := yamux.DefaultConfig()
		ymxCfg.LogOutput = io.Discard
		botMux, err := yamux.Server(netConn, ymxCfg)
		if err != nil {
			connCancel()
			t.Fatalf("yamux.Server: %v", err)
		}

		var botHit atomic.Bool
		botSrv := &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				botHit.Store(true)
				_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{
					"live":  true,
					"actor": r.Header.Get(forward.HeaderActor),
				})
			}),
		}
		go func() { _ = botSrv.Serve(botMux) }()
		t.Cleanup(func() {
			_ = botSrv.Close()
			_ = botMux.Close()
			_ = ws.Close(websocket.StatusNormalClosure, "test_done")
			connCancel()
		})

		// Refresh lease so TargetResolver routes live traffic to devAcmeHost.
		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		if err := fx.leasesRepo.Put(acmeCtx, devices.BotLease{
			BotID:     botAtlas,
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			Fence:     2,
			ExpiresAt: fx.clk.Now().Add(45 * time.Second),
		}); err != nil {
			t.Fatalf("refresh lease: %v", err)
		}

		onlineResolver, err := forward.NewTargetResolver(forward.TargetResolverConfig{
			Bots:      fx.botsRepo,
			Leases:    fx.leasesRepo,
			Computers: fx.computersRepo,
			Devices:   fx.devicesRepo,
			Online: forward.OnlineCheckerFunc(func(_ context.Context, accountID, deviceID string) bool {
				sess, gErr := h.Sessions().GetForAccount(accountID, deviceID)
				return gErr == nil && sess != nil && !sess.IsClosed()
			}),
			Clock: fx.clk,
		})
		if err != nil {
			t.Fatalf("forward.NewTargetResolver(online): %v", err)
		}
		onlineFwd, err := forward.New(forward.Config{
			Sessions:       h.Sessions(),
			TargetResolver: onlineResolver,
			Clock:          fx.clk,
			Logger:         fx.logger,
		})
		if err != nil {
			t.Fatalf("forward.New(online): %v", err)
		}
		onlineQueue, err := offline.NewQueue(offline.QueueConfig{
			Forwarder:       onlineFwd,
			Commands:        fx.cmdQueue,
			TargetResolver:  onlineResolver,
			Conversations:   fx.convsRepo,
			Computers:       fx.computersRepo,
			IdempotencyRepo: fx.idemRepo,
			Notifier:        fx.notifier,
			Clock:           fx.clk,
			Logger:          fx.logger,
		})
		if err != nil {
			t.Fatalf("offline.NewQueue(online): %v", err)
		}

		router := chi.NewRouter()
		router.With(onlineQueue.Middleware()).Post("/api/v1/conversations/{conversationId}/messages", nil)

		req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"live hello"}`)).WithContext(acmeOwnerCtx())
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("online sendMessage status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if !botHit.Load() {
			t.Fatalf("expected request to reach live bot over tunnel")
		}
		unacked, err := fx.cmdQueue.ListUnacked(acmeCtx, devAcmeHost, 10)
		if err != nil || len(unacked) != 0 {
			t.Fatalf("expected 0 queued commands when bot is online, got %d (err=%v)", len(unacked), err)
		}
	})

	t.Run("idempotency_replay_conflict_and_concurrent_race", func(t *testing.T) {
		fx := newOfflineFixture(t)
		op, _ := offline.LookupOperation("sendMessage")

		const (
			workers = 12
			idemKey = "idem-race-key-1"
		)
		var (
			wg      sync.WaitGroup
			codes   = make([]int, workers)
			cseqs   = make([]string, workers)
			bodyRaw = `{"text":"hello idempotent"}`
		)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(bodyRaw)).WithContext(acmeOwnerCtx())
				req.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
				rec := httptest.NewRecorder()
				fx.fwd.ForwardHTTP(rec, req, devAcmeHost, fx.queue.RouteOptions(op))
				codes[idx] = rec.Code
				cseqs[idx] = rec.Header().Get(offline.HeaderCommandCSeq)
			}(i)
		}
		wg.Wait()

		for i := range workers {
			if codes[i] != http.StatusAccepted {
				t.Fatalf("worker %d status = %d, want 202", i, codes[i])
			}
			if cseqs[i] != "1" {
				t.Fatalf("worker %d X-Hugo-Command-CSeq = %q, want 1", i, cseqs[i])
			}
		}

		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		unacked, err := fx.cmdQueue.ListUnacked(acmeCtx, devAcmeHost, 20)
		if err != nil || len(unacked) != 1 {
			t.Fatalf("expected strictly 1 enqueued command across %d concurrent identical retries, got %d (err=%v)", workers, len(unacked), err)
		}

		// Reusing the same Idempotency-Key with a different payload returns 409 idempotency_key_reuse.
		conflictReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"different payload"}`)).WithContext(acmeOwnerCtx())
		conflictReq.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
		conflictRec := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(conflictRec, conflictReq, devAcmeHost, fx.queue.RouteOptions(op))
		if conflictRec.Code != http.StatusConflict {
			t.Fatalf("idempotency conflict status = %d, want 409 (body=%s)", conflictRec.Code, conflictRec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(conflictRec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("unmarshal 409 problem: %v", err)
		}
		if prob.Code != httpx.CodeIdempotencyKeyReuse {
			t.Fatalf("409 code = %q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
		}

		// A different user in the same account using the same Idempotency-Key is isolated and gets cseq 2.
		memberCtx := enforcer.WithPrincipal(ports.WithAccount(context.Background(), acctAcme), enforcer.Principal{
			Subject:   "user:" + userMember,
			UserID:    userMember,
			AccountID: acctAcme,
		})
		memberReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"different user"}`)).WithContext(memberCtx)
		memberReq.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
		memberRec := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(memberRec, memberReq, devAcmeHost, fx.queue.RouteOptions(op))
		if memberRec.Code != http.StatusAccepted || memberRec.Header().Get(offline.HeaderCommandCSeq) != "2" {
			t.Fatalf("second user same Idempotency-Key = (status=%d, cseq=%q), want (202, 2)", memberRec.Code, memberRec.Header().Get(offline.HeaderCommandCSeq))
		}
	})

	t.Run("rejected_command_never_publishes_delivered_or_pushes", func(t *testing.T) {
		fx := newOfflineFixture(t)
		deliveredSub, err := fx.bus.Subscribe(context.Background(), offline.EventTypeMessageDelivered)
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		t.Cleanup(func() { _ = deliveredSub.Unsubscribe() })

		op, _ := offline.LookupOperation("sendMessage")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"will reject"}`)).WithContext(acmeOwnerCtx())
		rec := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec, req, devAcmeHost, fx.queue.RouteOptions(op))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("enqueue status = %d, want 202", rec.Code)
		}

		if _, err := fx.cmdQueue.HandleAck(context.Background(), acctAcme, devAcmeHost, commands.CommandAck{
			DeviceID:  devAcmeHost,
			AccountID: acctAcme,
			CSeq:      1,
			Status:    ports.CommandStatusRejected,
			Reason:    "conversation_deleted",
		}); err != nil {
			t.Fatalf("HandleAck(rejected): %v", err)
		}

		select {
		case msg := <-deliveredSub.Messages():
			t.Fatalf("unexpected message.delivered published for rejected command: %s", string(msg.Payload))
		case <-time.After(50 * time.Millisecond):
		}
		if len(fx.push.Sent()) != 0 {
			t.Fatalf("expected 0 pushes for rejected command, got %d", len(fx.push.Sent()))
		}
	})

	t.Run("unregistered_push_token_pruned_and_valid_token_delivered", func(t *testing.T) {
		fx := newOfflineFixture(t)
		fx.push.RejectToken("apns-secret-token-acme-owner-1")

		op, _ := offline.LookupOperation("sendMessage")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"prune stale token"}`)).WithContext(acmeOwnerCtx())
		rec := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec, req, devAcmeHost, fx.queue.RouteOptions(op))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("enqueue status = %d, want 202", rec.Code)
		}

		if _, err := fx.cmdQueue.HandleAck(context.Background(), acctAcme, devAcmeHost, commands.CommandAck{
			DeviceID:  devAcmeHost,
			AccountID: acctAcme,
			CSeq:      1,
			Status:    ports.CommandStatusApplied,
			Data:      json.RawMessage(`{"run_id":"` + runAcme + `"}`),
		}); err != nil {
			t.Fatalf("HandleAck(applied): %v", err)
		}

		sent := fx.push.Sent()
		if len(sent) != 1 || sent[0].Token != "webpush-secret-token-acme-owner-2" {
			t.Fatalf("expected 1 push to surviving valid web token, got %+v", sent)
		}
		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		if _, err := fx.pushTokens.Get(acmeCtx, "01J000000000000000PT0ACME1"); err == nil {
			t.Fatalf("expected unregistered APNs push token to be pruned from repo")
		}
		if strings.Contains(fx.logs.String(), "apns-secret-token-acme-owner-1") {
			t.Fatalf("logs leaked pruned push token")
		}
	})

	t.Run("bus_result_runner_delivers_and_deduplicates", func(t *testing.T) {
		fx := newOfflineFixture(t)
		notifier, err := offline.NewNotifier(offline.NotifierConfig{
			Bus:                 fx.bus,
			Push:                fx.push,
			PushTokens:          fx.pushTokens,
			CommandLookup:       fx.cmdQueue.Get,
			BusReconnectBackoff: 10 * time.Millisecond,
			Clock:               fx.clk,
			Logger:              fx.logger,
		})
		if err != nil {
			t.Fatalf("NewNotifier: %v", err)
		}

		deliveredSub, err := fx.bus.Subscribe(context.Background(), offline.EventTypeMessageDelivered)
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		t.Cleanup(func() { _ = deliveredSub.Unsubscribe() })

		runCtx, cancel := context.WithCancel(context.Background())
		runDone := make(chan error, 1)
		go func() {
			runDone <- notifier.Run(runCtx)
		}()
		t.Cleanup(func() {
			cancel()
			<-runDone
		})
		// Give Run a moment to subscribe on MemoryBus.
		time.Sleep(25 * time.Millisecond)

		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		payload, _ := json.Marshal(offline.QueuedCommandPayload{
			OperationID:    "sendMessage",
			Kind:           offline.KindSendMessage,
			BotID:          botAtlas,
			ConversationID: convAcme,
			UserID:         userOwnerAcme,
			QueuedAt:       fx.clk.Now(),
		})
		cmd, err := fx.cmdQueue.Enqueue(acmeCtx, devAcmeHost, offline.CommandSendMessage, payload)
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		evBytes, _ := json.Marshal(commands.CommandResultEvent{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      cmd.CSeq,
			Type:      offline.CommandSendMessage,
			Status:    ports.CommandStatusApplied,
			Data:      json.RawMessage(`{"run_id":"` + runAcme + `"}`),
			AppliedAt: fx.clk.Now(),
		})
		// Publish duplicate result events — notifier must deduplicate to 1 delivery.
		if err := fx.bus.Publish(context.Background(), commands.BusTopicCommandResult, evBytes); err != nil {
			t.Fatalf("Publish 1: %v", err)
		}
		if err := fx.bus.Publish(context.Background(), commands.BusTopicCommandResult, evBytes); err != nil {
			t.Fatalf("Publish 2: %v", err)
		}

		select {
		case <-deliveredSub.Messages():
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for message.delivered via Notifier.Run")
		}
		// Ensure duplicate did NOT trigger a second event.
		select {
		case extra := <-deliveredSub.Messages():
			t.Fatalf("expected deduplicated single message.delivered, got extra: %s", string(extra.Payload))
		case <-time.After(60 * time.Millisecond):
		}
		if len(fx.push.Sent()) != 2 {
			t.Fatalf("expected 2 pushes (1 per acme token, zero duplicates), got %d", len(fx.push.Sent()))
		}
	})

	t.Run("validation_body_limit_and_missing_account", func(t *testing.T) {
		fx := newOfflineFixture(t)
		smallQueue, err := offline.NewQueue(offline.QueueConfig{
			Forwarder:      fx.fwd,
			Commands:       fx.cmdQueue,
			TargetResolver: fx.resolver,
			Conversations:  fx.convsRepo,
			MaxBodyBytes:   32,
			Clock:          fx.clk,
			Logger:         fx.logger,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}
		op, _ := offline.LookupOperation("sendMessage")

		// Missing account -> 401.
		reqNoAcct := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{}`))
		recNoAcct := httptest.NewRecorder()
		smallQueue.HandleHTTP(recNoAcct, reqNoAcct)
		if recNoAcct.Code != http.StatusUnauthorized {
			t.Fatalf("missing account status = %d, want 401", recNoAcct.Code)
		}

		// Invalid JSON -> 422.
		reqBadJSON := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{not-json`)).WithContext(acmeOwnerCtx())
		recBadJSON := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(recBadJSON, reqBadJSON, devAcmeHost, smallQueue.RouteOptions(op))
		if recBadJSON.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid JSON status = %d, want 422 (body=%s)", recBadJSON.Code, recBadJSON.Body.String())
		}

		// Oversized body -> 413.
		reqBig := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"`+strings.Repeat("a", 64)+`"}`)).WithContext(acmeOwnerCtx())
		recBig := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(recBig, reqBig, devAcmeHost, smallQueue.RouteOptions(op))
		if recBig.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized body status = %d, want 413 (body=%s)", recBig.Code, recBig.Body.String())
		}

		// Invalid Idempotency-Key -> 422.
		reqBadIdem := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{}`)).WithContext(acmeOwnerCtx())
		reqBadIdem.Header.Set(httpx.HeaderIdempotencyKey, strings.Repeat("x", httpx.MaxIdempotencyKeyLength+1))
		recBadIdem := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(recBadIdem, reqBadIdem, devAcmeHost, smallQueue.RouteOptions(op))
		if recBadIdem.Code != http.StatusUnprocessableEntity {
			t.Fatalf("oversized Idempotency-Key status = %d, want 422 (body=%s)", recBadIdem.Code, recBadIdem.Body.String())
		}
	})

	t.Run("wire_app_api_and_hub_composition", func(t *testing.T) {
		for _, role := range []app.Role{app.RoleAPI, app.RoleHub} {
			providers, err := telemetry.Setup(
				context.Background(),
				role.ServiceName(),
				telemetry.WithEnvironment("test"),
				telemetry.WithEndpoint("http://127.0.0.1:1"),
				telemetry.WithExportTimeout(50*time.Millisecond),
				telemetry.WithMetricInterval(time.Hour),
				telemetry.WithLogWriter(io.Discard),
				telemetry.WithWarningWriter(io.Discard),
				telemetry.WithSetGlobal(false),
				telemetry.WithDisableRetry(),
			)
			if err != nil {
				t.Fatalf("telemetry.Setup(%s): %v", role, err)
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				_ = providers.Shutdown(ctx)
			})

			cloudApp, err := app.New(context.Background(), app.Config{
				Role:       role,
				ListenAddr: "127.0.0.1:0",
			},
				app.WithTelemetry(providers),
				app.WithRegistrations(
					commands.WireCloud,
					tunnelhub.WireApp,
					forward.WireApp,
					commands.WireHub,
					offline.WireApp,
				),
			)
			if err != nil {
				t.Fatalf("app.New(%s): %v", role, err)
			}
			if offline.QueueFromApp(cloudApp) == nil {
				t.Fatalf("Role=%s: offline.QueueFromApp returned nil", role)
			}
			if offline.NotifierFromApp(cloudApp) == nil {
				t.Fatalf("Role=%s: offline.NotifierFromApp returned nil", role)
			}
			if err := cloudApp.Close(context.Background()); err != nil {
				t.Fatalf("cloudApp.Close(%s): %v", role, err)
			}
		}
	})
}
