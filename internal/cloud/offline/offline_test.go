package offline_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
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

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/offline"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/routines"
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
	runsRepo := corefakes.NewMemoryRepo(func(r bots.Run) string { return r.ID })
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
	if err := runsRepo.Put(acmeCtx, bots.Run{
		ID:             runAcme,
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convAcme,
		Status:         "running",
	}); err != nil {
		t.Fatalf("seed run: %v", err)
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
		Bots:            botsRepo,
		Conversations:   convsRepo,
		Runs:            runsRepo,
		Computers:       computersRepo,
		Devices:         devicesRepo,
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
	router.With(fx.queue.Middleware()).Post("/api/v1/bots/{botId}/teach/sessions", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("teach handler should not run when bot is offline")
	})
	// Direct Handler() / explicit MarkOperation routes still fail closed with 503
	// even for CloudHandled live ops or unregistered operations.
	router.Get("/api/v1/runs/{runId}/events", fx.queue.Handler().ServeHTTP)
	router.With(offline.MarkOperation("unknownLiveOp"), fx.queue.Middleware()).Post("/api/v1/bots/{botId}/unknown-live-op", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("explicitly marked unknown live op should fail closed 503")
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

// startTunnelBot connects a real WebSocket + yamux bot session to h and returns
// a disconnect function that cleanly tears down the session.
func startTunnelBot(
	t *testing.T,
	h *tunnelhub.Hub,
	priv ed25519.PrivateKey,
	deviceID string,
	botIDs []string,
	handler http.Handler,
) func() {
	t.Helper()

	hubMux := http.NewServeMux()
	hubMux.Handle("/api/v1/tunnel", h)
	hubSrv := httptest.NewServer(hubMux)

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"
	ws, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		hubSrv.Close()
		t.Fatalf("websocket.Dial: %v", err)
	}
	_, rawChallenge, err := ws.Read(dialCtx)
	if err != nil {
		_ = ws.Close(websocket.StatusNormalClosure, "err")
		hubSrv.Close()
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
	sig, err := authdevices.SignChallenge(priv, nonce, deviceID, ch.ServerName)
	if err != nil {
		t.Fatalf("SignChallenge: %v", err)
	}
	authBytes, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  deviceID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   "0.1.0.0.dev",
		Platform:  string(prodcap.PlatformHugod),
		BotIDs:    botIDs,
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
	botSrv := &http.Server{Handler: handler}
	go func() { _ = botSrv.Serve(botMux) }()

	var once sync.Once
	disconnect := func() {
		once.Do(func() {
			_ = botSrv.Close()
			_ = botMux.Close()
			_ = ws.Close(websocket.StatusNormalClosure, "disconnect")
			connCancel()
			hubSrv.Close()
		})
	}
	t.Cleanup(disconnect)
	return disconnect
}

// TestBugbot_EndToEndCloudWireAppRouterAndCommandAckDrain verifies Bug 1 & Bug 2:
//   - WireApp attaches Queue.Middleware to a.APIMiddlewares on RoleAPI.
//   - Unclassified cloud-native routes (/api/v1/bots, /api/v1/me,
//     /api/v1/platform/status) and CloudHandled routes (answerApproval) pass
//     straight through to cloud handlers without 503 hijacking.
//   - Online bot routes forward live over yamux (200 OK).
//   - Offline queueable routes enqueue 202 and offline live-only routes return
//     503 bot_offline.
//   - Draining via commands.Queue.HandleAck triggers Notifier via WireApp's
//     AddOnAck hook AND cross-replica BusTopicCommandResult + CommandLookup,
//     emitting message.delivered and scoped late-delivery push notifications.
func TestBugbot_EndToEndCloudWireAppRouterAndCommandAckDrain(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 12, 19, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	bus := corefakes.NewMemoryBus(clk)
	pushFake := miscfakes.NewPush()

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ver := "0.1.0.0.dev"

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
		PublicKey: pub,
		Version:   &ver,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	if err := botsRepo.Put(acmeCtx, bots.Bot{
		ID:        botAtlas,
		AccountID: acctAcme,
		Name:      "atlas",
		Placement: forward.PlacementHost,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := leasesRepo.Put(acmeCtx, devices.BotLease{
		BotID:     botAtlas,
		AccountID: acctAcme,
		DeviceID:  devAcmeHost,
		Fence:     1,
		ExpiresAt: now.Add(2 * time.Minute),
	}); err != nil {
		t.Fatalf("seed lease: %v", err)
	}
	botIDCopy := botAtlas
	if err := convsRepo.Put(acmeCtx, bots.Conversation{
		ID:        convAcme,
		AccountID: acctAcme,
		BotID:     &botIDCopy,
		Kind:      "dm",
	}); err != nil {
		t.Fatalf("seed conv: %v", err)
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
	// Seed tokens for acme owner, acme member, and globex user.
	for _, pt := range []corestore.PushToken{
		{ID: "01J000000000000000PT0OWNR1", AccountID: acctAcme, UserID: userOwnerAcme, Platform: string(ports.PushPlatformAPNs), Token: "owner-tok-1", CreatedAt: now},
		{ID: "01J000000000000000PT0MEMB1", AccountID: acctAcme, UserID: userMember, Platform: string(ports.PushPlatformWeb), Token: "member-tok-1", CreatedAt: now},
		{ID: "01J000000000000000PT0GLOB9", AccountID: acctGlobex, UserID: userGlobex, Platform: string(ports.PushPlatformFCM), Token: "globex-tok-1", CreatedAt: now},
	} {
		ctx := acmeCtx
		if pt.AccountID == acctGlobex {
			ctx = globexCtx
		}
		if err := pushTokens.Put(ctx, pt); err != nil {
			t.Fatalf("seed push token %s: %v", pt.ID, err)
		}
	}

	lookup := &testDeviceLookup{
		devs: map[string]devices.Device{
			devAcmeHost: {
				ID:        devAcmeHost,
				AccountID: acctAcme,
				Name:      "acme-laptop",
				Kind:      devices.DeviceKindDesktop,
				PublicKey: pub,
				Version:   &ver,
				CreatedAt: now,
			},
		},
	}
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   authdevices.NewVerifier(lookup, nil),
		ServerName: "hugo.localtest.me",
		ReplicaID:  "replica-wire-test",
	})
	t.Cleanup(func() { _ = hub.Close() })

	providers, err := telemetry.Setup(
		context.Background(),
		app.RoleAPI.ServiceName(),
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
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = providers.Shutdown(ctx)
	})

	cloudApp, err := app.New(context.Background(), app.Config{
		Role:       app.RoleAPI,
		ListenAddr: "127.0.0.1:0",
	},
		app.WithTelemetry(providers),
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) {
				a.Bus = bus
				a.Repos.Idempotency = idemRepo
				a.Repos.Register("bots.bots", botsRepo)
				a.Repos.Register("bots.conversations", convsRepo)
				a.Repos.Register("devices.bot_leases", leasesRepo)
				a.Repos.Register("devices.devices", devicesRepo)
				a.Repos.Register("computers.computers", computersRepo)
				a.Repos.Register("core.push_tokens", pushTokens)
				a.Repos.Register(offline.RepoNamePushSender, pushFake)
				a.Repos.Register(tunnelhub.RepoNameHub, hub)
				a.Repos.Register(tunnelhub.RepoNameSessions, hub.Sessions())
			},
			commands.WireCloud,
			forward.WireApp,
			commands.WireHub,
			offline.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New(RoleAPI): %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	if len(cloudApp.APIMiddlewares) == 0 {
		t.Fatalf("expected offline.WireApp to append Queue.Middleware to cloudApp.APIMiddlewares")
	}

	// Build a realistic hugo-cloud API router using cloudApp.APIMiddlewares.
	apiRouter := chi.NewRouter()
	for _, mw := range cloudApp.APIMiddlewares {
		apiRouter.Use(mw)
	}
	apiRouter.Get("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": []string{botAtlas}})
	})
	apiRouter.Get("/api/v1/me", func(w http.ResponseWriter, _ *http.Request) {
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"user_id": userOwnerAcme})
	})
	apiRouter.Get("/api/v1/platform/status", func(w http.ResponseWriter, _ *http.Request) {
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	apiRouter.Post("/api/v1/approvals/{approvalId}/answer", func(w http.ResponseWriter, _ *http.Request) {
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"handled_by": "cloud_approvals_handler"})
	})
	apiRouter.Post("/api/v1/conversations/{conversationId}/messages", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("fallback conversation handler should not run; Queue.Middleware should forward or enqueue")
	})
	// GET /api/v1/computers/{computerId}/terminal is implemented (live-only),
	// so Queue.Middleware returns 503 bot_offline when the bot is offline;
	// GET /api/v1/platform/otel/status is x-status: planned (CR-014), so
	// Queue.Middleware passes it straight through to PlannedMiddleware (501 + X-Ticket).
	apiRouter.Get("/api/v1/computers/{computerId}/terminal", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("offline live-only terminal route should return 503 bot_offline")
	})
	apiRouter.Get("/api/v1/platform/otel/status", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Ticket", "CR-014")
		w.WriteHeader(http.StatusNotImplemented)
	})
	qWired := offline.QueueFromApp(cloudApp)
	markedRouter := chi.NewRouter()
	markedRouter.With(offline.MarkOperation("openComputerTerminal"), qWired.Middleware()).Get("/api/v1/computers/{computerId}/terminal", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("explicitly marked live route should return 503 bot_offline")
	})

	// 1. Cloud-native unclassified routes and CloudHandled routes MUST pass straight through (200 OK).
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/bots"},
		{http.MethodGet, "/api/v1/me"},
		{http.MethodGet, "/api/v1/platform/status"},
		{http.MethodPost, "/api/v1/approvals/" + approvalAcme + "/answer"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)).WithContext(acmeOwnerCtx())
		rec := httptest.NewRecorder()
		apiRouter.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("cloud-native %s %s status = %d, want 200 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 2. Connect real yamux bot -> sendMessage forwards live (200 OK) with zero queued commands.
	var botHits atomic.Int32
	disconnectBot := startTunnelBot(t, hub, priv, devAcmeHost, []string{botAtlas}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		botHits.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"live": true, "path": r.URL.Path})
	}))

	onlineReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"hello online"}`)).WithContext(acmeOwnerCtx())
	onlineRec := httptest.NewRecorder()
	apiRouter.ServeHTTP(onlineRec, onlineReq)
	if onlineRec.Code != http.StatusOK || botHits.Load() != 1 {
		t.Fatalf("online sendMessage = (status=%d, botHits=%d), want (200, 1) body=%s", onlineRec.Code, botHits.Load(), onlineRec.Body.String())
	}

	// 3. Disconnect bot -> live-only route returns 503 bot_offline, queueable route returns 202.
	disconnectBot()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := hub.Sessions().GetForAccount(acctAcme, devAcmeHost); err != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Expire lease so TargetResolver reports ErrBotOffline while keeping devAcmeHost.
	if err := leasesRepo.Put(acmeCtx, devices.BotLease{
		BotID:     botAtlas,
		AccountID: acctAcme,
		DeviceID:  devAcmeHost,
		Fence:     1,
		ExpiresAt: now.Add(-1 * time.Minute),
	}); err != nil {
		t.Fatalf("expire lease: %v", err)
	}

	// Planned route must pass through Queue.Middleware to PlannedMiddleware (501 + X-Ticket).
	plannedOtelReq := httptest.NewRequest(http.MethodGet, "/api/v1/platform/otel/status", nil).WithContext(acmeOwnerCtx())
	plannedOtelRec := httptest.NewRecorder()
	apiRouter.ServeHTTP(plannedOtelRec, plannedOtelReq)
	if plannedOtelRec.Code != http.StatusNotImplemented || plannedOtelRec.Header().Get("X-Ticket") == "" {
		t.Fatalf("planned otel status = %d X-Ticket=%q, want 501 with X-Ticket", plannedOtelRec.Code, plannedOtelRec.Header().Get("X-Ticket"))
	}

	// Implemented live-only route returns 503 bot_offline directly on apiRouter when target is disconnected.
	liveTermReq := httptest.NewRequest(http.MethodGet, "/api/v1/computers/"+compAcme+"/terminal", nil).WithContext(acmeOwnerCtx())
	liveTermRec := httptest.NewRecorder()
	apiRouter.ServeHTTP(liveTermRec, liveTermReq)
	if liveTermRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline implemented terminal status = %d, want 503 (body=%s)", liveTermRec.Code, liveTermRec.Body.String())
	}

	// Explicitly marked live route returns 503 bot_offline when target is disconnected.
	termReq := httptest.NewRequest(http.MethodGet, "/api/v1/computers/"+compAcme+"/terminal", nil).WithContext(acmeOwnerCtx())
	termRec := httptest.NewRecorder()
	markedRouter.ServeHTTP(termRec, termReq)
	if termRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline marked terminal status = %d, want 503 (body=%s)", termRec.Code, termRec.Body.String())
	}

	deliveredSub, err := bus.Subscribe(context.Background(), offline.EventTypeMessageDelivered)
	if err != nil {
		t.Fatalf("Subscribe(%s): %v", offline.EventTypeMessageDelivered, err)
	}
	t.Cleanup(func() { _ = deliveredSub.Unsubscribe() })

	resultSub, err := bus.Subscribe(context.Background(), commands.BusTopicCommandResult)
	if err != nil {
		t.Fatalf("Subscribe(%s): %v", commands.BusTopicCommandResult, err)
	}
	t.Cleanup(func() { _ = resultSub.Unsubscribe() })

	qReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"hello offline wired"}`)).WithContext(acmeOwnerCtx())
	qReq.Header.Set(httpx.HeaderIdempotencyKey, "wired-e2e-1")
	qRec := httptest.NewRecorder()
	apiRouter.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusAccepted {
		t.Fatalf("offline sendMessage status = %d, want 202 (body=%s)", qRec.Code, qRec.Body.String())
	}

	// 4. Drain via commands.QueueFromApp(cloudApp).HandleAck WITHOUT any manual OnAck wiring!
	cmdQ := commands.QueueFromApp(cloudApp)
	if cmdQ == nil {
		t.Fatalf("commands.QueueFromApp(cloudApp) returned nil")
	}
	if _, err := cmdQ.HandleAck(context.Background(), acctAcme, devAcmeHost, commands.CommandAck{
		AccountID: acctAcme,
		DeviceID:  devAcmeHost,
		CSeq:      1,
		Status:    ports.CommandStatusApplied,
		Data:      json.RawMessage(`{"run_id":"` + runAcme + `","message_id":"` + msgAcme + `"}`),
	}); err != nil {
		t.Fatalf("cmdQ.HandleAck: %v", err)
	}

	// Both BusTopicCommandResult AND EventTypeMessageDelivered MUST have been published!
	select {
	case rawRes := <-resultSub.Messages():
		var resEv commands.CommandResultEvent
		if err := json.Unmarshal(rawRes.Payload, &resEv); err != nil {
			t.Fatalf("unmarshal CommandResultEvent: %v", err)
		}
		if resEv.CSeq != 1 || resEv.Status != ports.CommandStatusApplied {
			t.Fatalf("unexpected CommandResultEvent: %+v", resEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s from WireCloud HandleAck", commands.BusTopicCommandResult)
	}

	select {
	case rawDel := <-deliveredSub.Messages():
		var delEv offline.MessageDeliveredEvent
		if err := json.Unmarshal(rawDel.Payload, &delEv); err != nil {
			t.Fatalf("unmarshal MessageDeliveredEvent: %v", err)
		}
		if delEv.UserID != userOwnerAcme || delEv.ConversationID != convAcme || delEv.RunID != runAcme {
			t.Fatalf("unexpected MessageDeliveredEvent: %+v", delEv)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s from WireApp AddOnAck", offline.EventTypeMessageDelivered)
	}

	// Only userOwnerAcme's token should receive the push — NOT userMember or userGlobex!
	sent := pushFake.Sent()
	if len(sent) != 1 || sent[0].Token != "owner-tok-1" {
		t.Fatalf("expected strictly 1 push to owner-tok-1, got %+v", sent)
	}

	// 5. Cross-replica drain: a separate replica Notifier.Run (with zero in-memory TrackQueued)
	//    receives BusTopicCommandResult from another replica's HandleAck and recovers UserID via CommandLookup.
	t.Run("cross_replica_bus_result_recovers_user_via_command_lookup", func(t *testing.T) {
		crossBus := corefakes.NewMemoryBus(clk)
		crossPush := miscfakes.NewPush()
		sharedStore := commands.NewMemoryStore(clk)

		// Replica B (Hub) runs Notifier.Run with ZERO in-memory TrackQueued state.
		replicaBNotifier, err := offline.NewNotifier(offline.NotifierConfig{
			Bus:        crossBus,
			Push:       crossPush,
			PushTokens: pushTokens,
			CommandLookup: func(ctx context.Context, dev string, cseq int64) (ports.Command, error) {
				return sharedStore.GetByCSeq(ctx, dev, cseq)
			},
			BusReconnectBackoff: 5 * time.Millisecond,
			Clock:               clk,
		})
		if err != nil {
			t.Fatalf("NewNotifier(replicaB): %v", err)
		}
		delSub, err := crossBus.Subscribe(context.Background(), offline.EventTypeMessageDelivered)
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		t.Cleanup(func() { _ = delSub.Unsubscribe() })

		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- replicaBNotifier.Run(runCtx) }()
		t.Cleanup(func() {
			cancel()
			<-done
		})
		time.Sleep(25 * time.Millisecond)

		// Replica A (API/Hub) has PublishResults=true and NO local OnAck callback.
		replicaAQueue, err := commands.NewQueue(commands.QueueConfig{
			Store:          sharedStore,
			Bus:            crossBus,
			Clock:          clk,
			PublishResults: true,
		})
		if err != nil {
			t.Fatalf("NewQueue(replicaA): %v", err)
		}
		payloadBytes, _ := json.Marshal(offline.QueuedCommandPayload{
			OperationID:    "sendMessage",
			Kind:           offline.KindSendMessage,
			BotID:          botAtlas,
			ConversationID: convAcme,
			UserID:         userOwnerAcme,
			QueuedAt:       now,
		})
		cmd, err := replicaAQueue.Enqueue(acmeCtx, devAcmeHost, offline.CommandSendMessage, payloadBytes)
		if err != nil {
			t.Fatalf("replicaA Enqueue: %v", err)
		}
		if _, err := replicaAQueue.HandleAck(context.Background(), acctAcme, devAcmeHost, commands.CommandAck{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      cmd.CSeq,
			Status:    ports.CommandStatusApplied,
			Data:      json.RawMessage(`{"run_id":"` + runAcme + `"}`),
		}); err != nil {
			t.Fatalf("replicaA HandleAck: %v", err)
		}

		select {
		case raw := <-delSub.Messages():
			var ev offline.MessageDeliveredEvent
			if err := json.Unmarshal(raw.Payload, &ev); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if ev.UserID != userOwnerAcme || ev.ConversationID != convAcme {
				t.Fatalf("unexpected cross-replica delivered event: %+v", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for cross-replica message.delivered")
		}
		pushDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(pushDeadline) {
			if len(crossPush.Sent()) > 0 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if got := crossPush.Sent(); len(got) != 1 || got[0].Token != "owner-tok-1" {
			t.Fatalf("expected 1 cross-replica push to owner-tok-1, got %+v", got)
		}
	})
}

// TestBugbot_ResolveTargetChannelsApprovalsRunsRoutinesBodyAndAccountFallback
// verifies Bug 3: resolveTarget resolves channelId (LeadBotID + ChannelMembers),
// channel conversations (conv.BotID == nil), approvalId (Detail + RunID),
// runId (BotID + ConversationID), routineId, JSON body hints (restoring r.Body),
// and sole active tenant host device fallback — both online (200 live) and
// offline (202 queued), while rejecting cross-tenant IDs with 404.
func TestBugbot_ResolveTargetChannelsApprovalsRunsRoutinesBodyAndAccountFallback(t *testing.T) {
	t.Parallel()

	const (
		chanLeadAcme    = "01J000000000000000CHN1ACME"
		chanMembersAcme = "01J000000000000000CHN2ACME"
		chanGlobex      = "01J000000000000000CHN0GLOB"
		convChanAcme    = "01J000000000000000CNV2ACME"
		approvalDetail  = "01J000000000000000APR1ACME"
		approvalViaRun  = "01J000000000000000APR2ACME"
		approvalGlobex  = "01J000000000000000APR0GLOB"
		runViaConv      = "01J000000000000000RUN2ACME"
		runGlobex       = "01J000000000000000RUN0GLOB"
		routineAcme     = "01J000000000000000RTN1ACME"
		routineGlobex   = "01J000000000000000RTN0GLOB"
	)

	now := time.Date(2026, 12, 12, 19, 15, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	bus := corefakes.NewMemoryBus(clk)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ver := "0.1.0.0.dev"

	botsRepo := corefakes.NewMemoryRepo(func(b bots.Bot) string { return b.ID })
	convsRepo := corefakes.NewMemoryRepo(func(c bots.Conversation) string { return c.ID })
	channelsRepo := corefakes.NewMemoryRepo(func(c bots.Channel) string { return c.ID })
	membersRepo := corefakes.NewMemoryRepo(func(m bots.ChannelMember) string { return m.ChannelID + ":" + m.MemberID })
	approvalsRepo := corefakes.NewMemoryRepo(func(a approvalsstore.Approval) string { return a.ID })
	runsRepo := corefakes.NewMemoryRepo(func(r bots.Run) string { return r.ID })
	routinesRepo := corefakes.NewMemoryRepo(func(r routines.Routine) string { return r.ID })
	leasesRepo := corefakes.NewMemoryRepo(func(l devices.BotLease) string { return l.BotID })
	devicesRepo := corefakes.NewMemoryRepo(func(d devices.Device) string { return d.ID })
	computersRepo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })

	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	globexCtx := ports.WithAccount(context.Background(), acctGlobex)

	_ = devicesRepo.Put(acmeCtx, devices.Device{ID: devAcmeHost, AccountID: acctAcme, Name: "acme-host", Kind: devices.DeviceKindDesktop, PublicKey: pub, Version: &ver})
	_ = devicesRepo.Put(globexCtx, devices.Device{ID: devGlobexHost, AccountID: acctGlobex, Name: "globex-host", Kind: devices.DeviceKindDesktop})
	_ = botsRepo.Put(acmeCtx, bots.Bot{ID: botAtlas, AccountID: acctAcme, Name: "atlas", Placement: forward.PlacementHost})
	_ = leasesRepo.Put(acmeCtx, devices.BotLease{BotID: botAtlas, AccountID: acctAcme, DeviceID: devAcmeHost, Fence: 1, ExpiresAt: now.Add(5 * time.Minute)})

	leadBot := botAtlas
	_ = channelsRepo.Put(acmeCtx, bots.Channel{ID: chanLeadAcme, AccountID: acctAcme, Name: "general", LeadBotID: &leadBot})
	_ = channelsRepo.Put(acmeCtx, bots.Channel{ID: chanMembersAcme, AccountID: acctAcme, Name: "no-lead"})
	_ = membersRepo.Put(acmeCtx, bots.ChannelMember{ChannelID: chanMembersAcme, AccountID: acctAcme, MemberKind: "bot", MemberID: botAtlas})
	_ = channelsRepo.Put(globexCtx, bots.Channel{ID: chanGlobex, AccountID: acctGlobex, Name: "secret"})

	chRef := chanLeadAcme
	_ = convsRepo.Put(acmeCtx, bots.Conversation{ID: convChanAcme, AccountID: acctAcme, ChannelID: &chRef, Kind: "channel"})
	_ = runsRepo.Put(acmeCtx, bots.Run{ID: runAcme, AccountID: acctAcme, BotID: botAtlas, ConversationID: convChanAcme})
	_ = runsRepo.Put(acmeCtx, bots.Run{ID: runViaConv, AccountID: acctAcme, BotID: "", ConversationID: convChanAcme})
	_ = runsRepo.Put(globexCtx, bots.Run{ID: runGlobex, AccountID: acctGlobex, BotID: "01J000000000000000BOT0GLOB"})
	_ = approvalsRepo.Put(acmeCtx, approvalsstore.Approval{ID: approvalDetail, AccountID: acctAcme, RunID: "", Detail: approvalsstore.JSONBytes(`{"device_id":"` + devAcmeHost + `"}`)})
	_ = approvalsRepo.Put(acmeCtx, approvalsstore.Approval{ID: approvalViaRun, AccountID: acctAcme, RunID: runAcme, Detail: approvalsstore.JSONBytes(`{}`)})
	_ = approvalsRepo.Put(globexCtx, approvalsstore.Approval{ID: approvalGlobex, AccountID: acctGlobex, RunID: runGlobex, Detail: approvalsstore.JSONBytes(`{}`)})
	_ = routinesRepo.Put(acmeCtx, routines.Routine{ID: routineAcme, AccountID: acctAcme, BotID: botAtlas, Name: "daily"})
	_ = routinesRepo.Put(globexCtx, routines.Routine{ID: routineGlobex, AccountID: acctGlobex, BotID: "01J000000000000000BOT0GLOB", Name: "globex-daily"})

	hub := tunnelhub.New(tunnelhub.Config{
		Verifier: authdevices.NewVerifier(&testDeviceLookup{
			devs: map[string]devices.Device{
				devAcmeHost: {ID: devAcmeHost, AccountID: acctAcme, Name: "acme-host", Kind: devices.DeviceKindDesktop, PublicKey: pub, Version: &ver, CreatedAt: now},
			},
		}, nil),
		ServerName: "hugo.localtest.me",
		ReplicaID:  "replica-target-test",
	})
	t.Cleanup(func() { _ = hub.Close() })

	resolver, err := forward.NewTargetResolver(forward.TargetResolverConfig{
		Bots:      botsRepo,
		Leases:    leasesRepo,
		Computers: computersRepo,
		Devices:   devicesRepo,
		Online: forward.OnlineCheckerFunc(func(_ context.Context, accountID, deviceID string) bool {
			sess, gErr := hub.Sessions().GetForAccount(accountID, deviceID)
			return gErr == nil && sess != nil && !sess.IsClosed()
		}),
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewTargetResolver: %v", err)
	}
	fwd, err := forward.New(forward.Config{
		Sessions:       hub.Sessions(),
		TargetResolver: resolver,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("forward.New: %v", err)
	}
	cmdStore := commands.NewMemoryStore(clk)
	cmdQueue, err := commands.NewQueue(commands.QueueConfig{Store: cmdStore, Bus: bus, Clock: clk})
	if err != nil {
		t.Fatalf("commands.NewQueue: %v", err)
	}
	q, err := offline.NewQueue(offline.QueueConfig{
		Forwarder:      fwd,
		Commands:       cmdQueue,
		TargetResolver: resolver,
		Conversations:  convsRepo,
		Channels:       channelsRepo,
		ChannelMembers: membersRepo,
		Approvals:      approvalsRepo,
		Runs:           runsRepo,
		Routines:       routinesRepo,
		Computers:      computersRepo,
		Devices:        devicesRepo,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("offline.NewQueue: %v", err)
	}

	var (
		botMu         sync.Mutex
		forwardedBody string
	)
	disconnectBot := startTunnelBot(t, hub, priv, devAcmeHost, []string{botAtlas}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		botMu.Lock()
		forwardedBody = string(raw)
		botMu.Unlock()
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "path": r.URL.Path})
	}))

	router := chi.NewRouter()
	router.With(q.Middleware()).Post("/api/v1/channels/{channelId}/messages", nil)
	router.With(q.Middleware()).Post("/api/v1/conversations/{conversationId}/messages", nil)
	router.With(q.Middleware()).Patch("/api/v1/routines/{routineId}", nil)
	router.With(q.Middleware()).Post("/api/v1/bots", nil)
	router.With(q.Middleware()).Put("/api/v1/memory/shared", nil)
	// Direct Handler() exercises answerApproval and cancelRun resolution too.
	router.Post("/api/v1/approvals/{approvalId}/answer", q.Handler().ServeHTTP)
	router.Post("/api/v1/runs/{runId}/cancel", q.Handler().ServeHTTP)

	routes := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"channel_lead_bot", http.MethodPost, "/api/v1/channels/" + chanLeadAcme + "/messages", `{"text":"lead"}`},
		{"channel_members_fallback", http.MethodPost, "/api/v1/channels/" + chanMembersAcme + "/messages", `{"text":"member"}`},
		{"channel_conversation_nil_bot_id", http.MethodPost, "/api/v1/conversations/" + convChanAcme + "/messages", `{"text":"chan-conv"}`},
		{"approval_via_detail_device", http.MethodPost, "/api/v1/approvals/" + approvalDetail + "/answer", `{"answer":"allow"}`},
		{"approval_via_run_bot", http.MethodPost, "/api/v1/approvals/" + approvalViaRun + "/answer", `{"answer":"allow"}`},
		{"run_via_bot", http.MethodPost, "/api/v1/runs/" + runAcme + "/cancel", `{"reason":"stop"}`},
		{"run_via_channel_conv", http.MethodPost, "/api/v1/runs/" + runViaConv + "/cancel", `{"reason":"stop"}`},
		{"routine_via_bot", http.MethodPatch, "/api/v1/routines/" + routineAcme, `{"enabled":false}`},
		{"body_scoped_device_id", http.MethodPost, "/api/v1/bots", `{"name":"nova","device_id":"` + devAcmeHost + `"}`},
		{"account_sole_host_fallback", http.MethodPut, "/api/v1/memory/shared", `{"content":"shared note"}`},
	}

	// Online: every single route MUST forward live to the connected bot (200 OK), never 503!
	for _, tc := range routes {
		t.Run("online/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("online %s status = %d, want 200 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
			botMu.Lock()
			gotBody := forwardedBody
			botMu.Unlock()
			if gotBody != tc.body {
				t.Fatalf("online %s forwarded body = %q, want %q (body must stay intact after peek)", tc.name, gotBody, tc.body)
			}
		})
	}

	// Cross-tenant targets MUST return 404 even while acme's bot is online!
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"cross_tenant_channel", http.MethodPost, "/api/v1/channels/" + chanGlobex + "/messages", `{"text":"x"}`},
		{"cross_tenant_approval", http.MethodPost, "/api/v1/approvals/" + approvalGlobex + "/answer", `{"answer":"allow"}`},
		{"cross_tenant_run", http.MethodPost, "/api/v1/runs/" + runGlobex + "/cancel", `{}`},
		{"cross_tenant_routine", http.MethodPatch, "/api/v1/routines/" + routineGlobex, `{}`},
		{"cross_tenant_body_device", http.MethodPost, "/api/v1/bots", `{"name":"hijack","device_id":"` + devGlobexHost + `"}`},
	} {
		t.Run("cross_tenant/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Disconnect bot & expire lease -> every single queueable route MUST enqueue 202 to devAcmeHost!
	disconnectBot()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := hub.Sessions().GetForAccount(acctAcme, devAcmeHost); err != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = leasesRepo.Put(acmeCtx, devices.BotLease{BotID: botAtlas, AccountID: acctAcme, DeviceID: devAcmeHost, Fence: 1, ExpiresAt: now.Add(-1 * time.Minute)})

	for i, tc := range routes {
		t.Run("offline/"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("offline %s status = %d, want 202 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode 202: %v", err)
			}
			if body["device_id"] != devAcmeHost || int(body["command_cseq"].(float64)) != i+1 {
				t.Fatalf("offline %s body = %+v, want device_id=%s cseq=%d", tc.name, body, devAcmeHost, i+1)
			}
		})
	}
}

// TestBugbot_EmptyUserIDFailsClosedAndCommandLookupErrorPropagates verifies Bug 4:
//   - When UserID == "" (e.g. API-key principal), Notifier publishes
//     message.delivered but fails closed with ZERO push notifications (never
//     broadcasts across the tenant).
//   - When CommandLookup returns an error on HandleResultEvent, the error is
//     propagated and zero pushes / delivered events are emitted.
//   - When UserID is present, push targets are strictly scoped to that user
//     within the tenant (even if a custom TargetResolver returns other users).
func TestBugbot_EmptyUserIDFailsClosedAndCommandLookupErrorPropagates(t *testing.T) {
	t.Parallel()

	t.Run("api_key_empty_user_id_never_broadcasts_tenant_pushes", func(t *testing.T) {
		fx := newOfflineFixture(t)
		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		// Add a second user's push token in the same tenant to prove zero broadcast.
		if err := fx.pushTokens.Put(acmeCtx, corestore.PushToken{
			ID:        "01J000000000000000PT0ACME3",
			AccountID: acctAcme,
			UserID:    userMember,
			Platform:  string(ports.PushPlatformFCM),
			Token:     "fcm-secret-token-acme-member",
			CreatedAt: fx.clk.Now(),
		}); err != nil {
			t.Fatalf("seed member push token: %v", err)
		}

		deliveredSub, err := fx.bus.Subscribe(context.Background(), offline.EventTypeMessageDelivered)
		if err != nil {
			t.Fatalf("Subscribe: %v", err)
		}
		t.Cleanup(func() { _ = deliveredSub.Unsubscribe() })

		// API-key principal with empty UserID queues an offline message.
		apiKeyCtx := enforcer.WithPrincipal(acmeCtx, enforcer.Principal{
			Subject:   "apikey:01J000000000000000KEY0ACME",
			UserID:    "",
			AccountID: acctAcme,
		})
		op, _ := offline.LookupOperation("sendMessage")
		req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"from api key"}`)).WithContext(apiKeyCtx)
		rec := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec, req, devAcmeHost, fx.queue.RouteOptions(op))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("enqueue status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
		}

		if _, err := fx.cmdQueue.HandleAck(context.Background(), acctAcme, devAcmeHost, commands.CommandAck{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      1,
			Status:    ports.CommandStatusApplied,
			Data:      json.RawMessage(`{"run_id":"` + runAcme + `"}`),
		}); err != nil {
			t.Fatalf("HandleAck: %v", err)
		}

		select {
		case raw := <-deliveredSub.Messages():
			var ev offline.MessageDeliveredEvent
			if err := json.Unmarshal(raw.Payload, &ev); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if ev.UserID != "" {
				t.Fatalf("expected empty UserID in event, got %q", ev.UserID)
			}
		case <-time.After(time.Second):
			t.Fatalf("timed out waiting for message.delivered")
		}

		if got := fx.push.Sent(); len(got) != 0 {
			t.Fatalf("empty UserID MUST fail closed with 0 pushes across tenant, got %+v", got)
		}
	})

	t.Run("command_lookup_error_propagates_and_sends_zero_pushes", func(t *testing.T) {
		fx := newOfflineFixture(t)
		lookupErr := errors.New("db temporarily unavailable")
		notifier, err := offline.NewNotifier(offline.NotifierConfig{
			Bus:        fx.bus,
			Push:       fx.push,
			PushTokens: fx.pushTokens,
			CommandLookup: func(context.Context, string, int64) (ports.Command, error) {
				return ports.Command{}, lookupErr
			},
			Clock:  fx.clk,
			Logger: fx.logger,
		})
		if err != nil {
			t.Fatalf("NewNotifier: %v", err)
		}

		err = notifier.HandleResultEvent(context.Background(), commands.CommandResultEvent{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      1,
			Type:      offline.CommandSendMessage,
			Status:    ports.CommandStatusApplied,
		})
		if !errors.Is(err, lookupErr) {
			t.Fatalf("HandleResultEvent err = %v, want wrapped %v", err, lookupErr)
		}
		if got := fx.push.Sent(); len(got) != 0 {
			t.Fatalf("expected 0 pushes on commandLookup error, got %+v", got)
		}
	})

	t.Run("custom_target_resolver_cannot_leak_across_users_or_empty_user", func(t *testing.T) {
		fx := newOfflineFixture(t)
		notifier, err := offline.NewNotifier(offline.NotifierConfig{
			Bus:  fx.bus,
			Push: fx.push,
			TargetResolver: func(_ context.Context, _ offline.MessageDeliveredEvent) ([]offline.PushTarget, error) {
				return []offline.PushTarget{
					{TokenID: "t1", UserID: userOwnerAcme, Platform: ports.PushPlatformAPNs, Token: "owner-ok"},
					{TokenID: "t2", UserID: userMember, Platform: ports.PushPlatformWeb, Token: "other-user-leak"},
					{TokenID: "t3", UserID: userGlobex, Platform: ports.PushPlatformFCM, Token: "other-acct-leak"},
				}, nil
			},
			Clock:  fx.clk,
			Logger: fx.logger,
		})
		if err != nil {
			t.Fatalf("NewNotifier: %v", err)
		}

		payloadWithUser, _ := json.Marshal(offline.QueuedCommandPayload{
			OperationID:    "sendMessage",
			Kind:           offline.KindSendMessage,
			BotID:          botAtlas,
			ConversationID: convAcme,
			UserID:         userOwnerAcme,
		})
		if err := notifier.HandleCommandAck(context.Background(), ports.Command{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      1,
			Type:      offline.CommandSendMessage,
			Payload:   payloadWithUser,
			Status:    ports.CommandStatusApplied,
		}, commands.CommandAck{AccountID: acctAcme, DeviceID: devAcmeHost, CSeq: 1, Status: ports.CommandStatusApplied}); err != nil {
			t.Fatalf("HandleCommandAck(with user): %v", err)
		}
		if got := fx.push.Sent(); len(got) != 1 || got[0].Token != "owner-ok" {
			t.Fatalf("expected strictly 1 push to owner-ok, got %+v", got)
		}

		// Empty UserID must still produce zero pushes even when TargetResolver returns targets.
		payloadNoUser, _ := json.Marshal(offline.QueuedCommandPayload{
			OperationID:    "sendMessage",
			Kind:           offline.KindSendMessage,
			BotID:          botAtlas,
			ConversationID: convAcme,
			UserID:         "",
		})
		if err := notifier.HandleCommandAck(context.Background(), ports.Command{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      2,
			Type:      offline.CommandSendMessage,
			Payload:   payloadNoUser,
			Status:    ports.CommandStatusApplied,
		}, commands.CommandAck{AccountID: acctAcme, DeviceID: devAcmeHost, CSeq: 2, Status: ports.CommandStatusApplied}); err != nil {
			t.Fatalf("HandleCommandAck(empty user): %v", err)
		}
		if got := fx.push.Sent(); len(got) != 1 {
			t.Fatalf("empty UserID must not send additional pushes, got %d", len(got))
		}
	})
}

type cancelAfterEnqueueCommands struct {
	inner    ports.Commands
	onCommit func()
}

func (c *cancelAfterEnqueueCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	cmd, err := c.inner.Enqueue(ctx, deviceID, cmdType, payload)
	if err == nil && c.onCommit != nil {
		c.onCommit()
	}
	return cmd, err
}

type failingIdemRepo struct {
	ports.Repo[httpx.IdempotencyRecord]
	failPut atomic.Bool
	putCtxs []error
	mu      sync.Mutex
}

func (r *failingIdemRepo) Put(ctx context.Context, rec httpx.IdempotencyRecord) error {
	r.mu.Lock()
	r.putCtxs = append(r.putCtxs, ctx.Err())
	r.mu.Unlock()
	if r.failPut.Load() {
		return errors.New("simulated idempotency store failure")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return r.Repo.Put(ctx, rec)
}

// TestBugbot_IdempotencySurvivesCanceledContextAndCrashDedup verifies Bug 5:
//   - If the client disconnects (request context cancels) immediately after
//     commands.Enqueue commits, storeIdempotency still persists the record
//     using context.WithoutCancel so retries never duplicate the command.
//   - Even if idempotencyRepo.Put fails or a process crashes right after
//     Enqueue, retrying on a fresh Queue deduplicates via commands.Queue.Enqueue
//     (same CSeq on identical retry, 409 idempotency_key_reuse on mismatch).
func TestBugbot_IdempotencySurvivesCanceledContextAndCrashDedup(t *testing.T) {
	t.Parallel()

	t.Run("disconnect_right_after_enqueue_still_persists_idempotency", func(t *testing.T) {
		fx := newOfflineFixture(t)
		reqCtx, cancelReq := context.WithCancel(acmeOwnerCtx())

		idemWrap := &failingIdemRepo{Repo: fx.idemRepo}
		cmdWrap := &cancelAfterEnqueueCommands{
			inner:    fx.cmdQueue,
			onCommit: cancelReq,
		}
		q, err := offline.NewQueue(offline.QueueConfig{
			Forwarder:       fx.fwd,
			Commands:        cmdWrap,
			TargetResolver:  fx.resolver,
			Conversations:   fx.convsRepo,
			IdempotencyRepo: idemWrap,
			Clock:           fx.clk,
			Logger:          fx.logger,
		})
		if err != nil {
			t.Fatalf("NewQueue: %v", err)
		}

		op, _ := offline.LookupOperation("sendMessage")
		body := `{"text":"disconnect right after enqueue"}`
		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(body)).WithContext(reqCtx)
		req1.Header.Set(httpx.HeaderIdempotencyKey, "disconnect-key-1")
		rec1 := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec1, req1, devAcmeHost, q.RouteOptions(op))

		if reqCtx.Err() == nil {
			t.Fatalf("expected request context to have been canceled right after Enqueue")
		}
		idemWrap.mu.Lock()
		putErrs := append([]error(nil), idemWrap.putCtxs...)
		idemWrap.mu.Unlock()
		if len(putErrs) != 1 || putErrs[0] != nil {
			t.Fatalf("expected idempotencyRepo.Put to receive non-canceled detached context, got ctx errs=%v", putErrs)
		}

		// Retry with a fresh request context MUST replay cseq 1 without enqueuing a second command.
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(body)).WithContext(acmeOwnerCtx())
		req2.Header.Set(httpx.HeaderIdempotencyKey, "disconnect-key-1")
		rec2 := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec2, req2, devAcmeHost, q.RouteOptions(op))
		if rec2.Code != http.StatusAccepted || rec2.Header().Get(offline.HeaderCommandCSeq) != "1" {
			t.Fatalf("retry after disconnect = (status=%d, cseq=%q), want (202, 1)", rec2.Code, rec2.Header().Get(offline.HeaderCommandCSeq))
		}
		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		unacked, err := fx.cmdQueue.ListUnacked(acmeCtx, devAcmeHost, 10)
		if err != nil || len(unacked) != 1 {
			t.Fatalf("expected strictly 1 command after disconnect+retry, got %d (err=%v)", len(unacked), err)
		}
	})

	t.Run("crash_or_idempotency_put_failure_deduplicates_in_commands_enqueue", func(t *testing.T) {
		fx := newOfflineFixture(t)
		idemWrap := &failingIdemRepo{Repo: fx.idemRepo}
		idemWrap.failPut.Store(true)

		q1, err := offline.NewQueue(offline.QueueConfig{
			Forwarder:       fx.fwd,
			Commands:        fx.cmdQueue,
			TargetResolver:  fx.resolver,
			Conversations:   fx.convsRepo,
			IdempotencyRepo: idemWrap,
			Clock:           fx.clk,
			Logger:          fx.logger,
		})
		if err != nil {
			t.Fatalf("NewQueue(q1): %v", err)
		}
		op, _ := offline.LookupOperation("sendMessage")
		body := `{"text":"crash after enqueue"}`

		req1 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(body)).WithContext(acmeOwnerCtx())
		req1.Header.Set(httpx.HeaderIdempotencyKey, "crash-dedup-key-1")
		rec1 := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec1, req1, devAcmeHost, q1.RouteOptions(op))
		if rec1.Code != http.StatusAccepted || rec1.Header().Get(offline.HeaderCommandCSeq) != "1" {
			t.Fatalf("initial enqueue = (status=%d, cseq=%q), want (202, 1)", rec1.Code, rec1.Header().Get(offline.HeaderCommandCSeq))
		}

		// Simulate another replica / post-crash Queue with an empty idempotency repo:
		// commands.Queue.Enqueue must deduplicate via durable idempotency_record_id.
		emptyIdem := corefakes.NewMemoryRepo(httpx.IdempotencyRecordID, corefakes.WithClone(httpx.CloneIdempotencyRecord))
		q2, err := offline.NewQueue(offline.QueueConfig{
			Forwarder:       fx.fwd,
			Commands:        fx.cmdQueue,
			TargetResolver:  fx.resolver,
			Conversations:   fx.convsRepo,
			IdempotencyRepo: emptyIdem,
			Clock:           fx.clk,
			Logger:          fx.logger,
		})
		if err != nil {
			t.Fatalf("NewQueue(q2): %v", err)
		}

		// Identical retry must return the SAME CSeq=1 without creating a duplicate command.
		req2 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(body)).WithContext(acmeOwnerCtx())
		req2.Header.Set(httpx.HeaderIdempotencyKey, "crash-dedup-key-1")
		rec2 := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec2, req2, devAcmeHost, q2.RouteOptions(op))
		if rec2.Code != http.StatusAccepted || rec2.Header().Get(offline.HeaderCommandCSeq) != "1" {
			t.Fatalf("post-crash identical retry = (status=%d, cseq=%q), want (202, 1) body=%s", rec2.Code, rec2.Header().Get(offline.HeaderCommandCSeq), rec2.Body.String())
		}

		// Conflicting retry with a different body on a fresh Queue must return 409 idempotency_key_reuse!
		emptyIdem2 := corefakes.NewMemoryRepo(httpx.IdempotencyRecordID, corefakes.WithClone(httpx.CloneIdempotencyRecord))
		q3, err := offline.NewQueue(offline.QueueConfig{
			Forwarder:       fx.fwd,
			Commands:        fx.cmdQueue,
			TargetResolver:  fx.resolver,
			Conversations:   fx.convsRepo,
			IdempotencyRepo: emptyIdem2,
			Clock:           fx.clk,
			Logger:          fx.logger,
		})
		if err != nil {
			t.Fatalf("NewQueue(q3): %v", err)
		}
		req3 := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"different body"}`)).WithContext(acmeOwnerCtx())
		req3.Header.Set(httpx.HeaderIdempotencyKey, "crash-dedup-key-1")
		rec3 := httptest.NewRecorder()
		fx.fwd.ForwardHTTP(rec3, req3, devAcmeHost, q3.RouteOptions(op))
		if rec3.Code != http.StatusConflict {
			t.Fatalf("post-crash conflicting retry status = %d, want 409 (body=%s)", rec3.Code, rec3.Body.String())
		}

		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		unacked, err := fx.cmdQueue.ListUnacked(acmeCtx, devAcmeHost, 10)
		if err != nil || len(unacked) != 1 {
			t.Fatalf("expected strictly 1 durable command after crash retries, got %d (err=%v)", len(unacked), err)
		}
	})
}

// customBotsServer wraps a base gen.ServerInterface (like hugo-cloud's domain
// server wrappers) and concretely implements CreateBot while leaving all other
// operations delegated to base.
type customBotsServer struct {
	gen.ServerInterface
	hits atomic.Int32
}

func (s *customBotsServer) CreateBot(w http.ResponseWriter, _ *http.Request, _ gen.CreateBotParams) {
	s.hits.Add(1)
	_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"handled_by": "cloud_create_bot_server"})
}

// customStrictMessagesServer embeds gen.StrictServerInterface (nil for other
// methods) and concretely implements SendMessage.
type customStrictMessagesServer struct {
	gen.StrictServerInterface
	hits atomic.Int32
}

func (s *customStrictMessagesServer) SendMessage(_ context.Context, _ gen.SendMessageRequestObject) (gen.SendMessageResponseObject, error) {
	s.hits.Add(1)
	id := convAcme
	kind := "dm"
	return gen.SendMessage200JSONResponse{
		Body: gen.Conversation{
			Id:   &id,
			Kind: &kind,
		},
	}, nil
}

// fakeRedisClaimBackend implements stage.RedisBackend with atomic SET NX PX
// semantics for offline.ClaimWorkLuaScript across multiple simulated replicas.
type fakeRedisClaimBackend struct {
	mu      sync.Mutex
	entries map[string]time.Time
	clock   ports.Clock
}

func newFakeRedisClaimBackend(clk ports.Clock) *fakeRedisClaimBackend {
	return &fakeRedisClaimBackend{
		entries: make(map[string]time.Time),
		clock:   clk,
	}
}

func (f *fakeRedisClaimBackend) Eval(_ context.Context, _ string, keys []string, args ...string) (any, error) {
	if len(keys) == 0 {
		return int64(0), nil
	}
	ttl := 24 * time.Hour
	if len(args) >= 2 {
		if ms, err := time.ParseDuration(args[1] + "ms"); err == nil && ms > 0 {
			ttl = ms
		}
	}
	now := f.clock.Now().UTC()
	f.mu.Lock()
	defer f.mu.Unlock()
	if exp, ok := f.entries[keys[0]]; ok && exp.After(now) {
		return int64(0), nil
	}
	f.entries[keys[0]] = now.Add(ttl)
	return int64(1), nil
}

func (f *fakeRedisClaimBackend) Del(_ context.Context, keys ...string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n int64
	for _, k := range keys {
		if _, ok := f.entries[k]; ok {
			delete(f.entries, k)
			n++
		}
	}
	return n, nil
}

func (f *fakeRedisClaimBackend) Ping(_ context.Context) error { return nil }
func (f *fakeRedisClaimBackend) Close() error                 { return nil }

var _ stage.RedisBackend = (*fakeRedisClaimBackend)(nil)

// TestRound2_Issue1_PlannedRoutesAndCloudServerHandlersNeverHijacked verifies
// Bugbot Round 2 Issue 1:
//  1. Planned routes (x-status: planned) pass through Queue.Middleware to
//     gen.PlannedMiddleware and return 501 not_implemented + X-Ticket.
//  2. Concrete cloud handlers on App.Server and App.StrictServer are NEVER
//     shadowed by Queue.Middleware, even for operations with CloudHandled:false.
//  3. Unimplemented bot-served x-status: implemented operations (sendMessage)
//     forward live (200) when online and enqueue (202 queued) when offline.
func TestRound2_Issue1_PlannedRoutesAndCloudServerHandlersNeverHijacked(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	bus := corefakes.NewMemoryBus(clk)

	botsRepo := corefakes.NewMemoryRepo(func(b bots.Bot) string { return b.ID })
	convsRepo := corefakes.NewMemoryRepo(func(c bots.Conversation) string { return c.ID })
	leasesRepo := corefakes.NewMemoryRepo(func(l devices.BotLease) string { return l.BotID })
	devicesRepo := corefakes.NewMemoryRepo(func(d devices.Device) string { return d.ID })
	computersRepo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
	channelsRepo := corefakes.NewMemoryRepo(func(c bots.Channel) string { return c.ID })
	routinesRepo := corefakes.NewMemoryRepo(func(r routines.Routine) string { return r.ID })
	mcpRepo := corefakes.NewMemoryRepo(func(m mcpskills.MCPServer) string { return m.ID })
	teachRepo := corefakes.NewMemoryRepo(func(tr mcpskills.TeachRecording) string { return tr.ID })
	signInRepo := corefakes.NewMemoryRepo(func(sr computers.SignInRequest) string { return sr.ID })

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	_ = devicesRepo.Put(acmeCtx, devices.Device{ID: devAcmeHost, AccountID: acctAcme, Name: "acme-host", Kind: devices.DeviceKindDesktop, PublicKey: pub})
	_ = botsRepo.Put(acmeCtx, bots.Bot{ID: botAtlas, AccountID: acctAcme, Name: "atlas", Placement: forward.PlacementHost})
	_ = leasesRepo.Put(acmeCtx, devices.BotLease{BotID: botAtlas, AccountID: acctAcme, DeviceID: devAcmeHost, Fence: 1, ExpiresAt: now.Add(-1 * time.Minute)})
	botIDCopy := botAtlas
	devIDCopy := devAcmeHost
	_ = convsRepo.Put(acmeCtx, bots.Conversation{ID: convAcme, AccountID: acctAcme, BotID: &botIDCopy, Kind: "dm"})
	_ = computersRepo.Put(acmeCtx, computers.Computer{ID: compAcme, AccountID: acctAcme, Name: "box", State: "running", DeviceID: &devIDCopy})
	_ = channelsRepo.Put(acmeCtx, bots.Channel{ID: "01J000000000000000CHN0ACME", AccountID: acctAcme, Name: "ops", LeadBotID: &botIDCopy})
	_ = routinesRepo.Put(acmeCtx, routines.Routine{ID: "01J000000000000000RTN0ACME", AccountID: acctAcme, BotID: botAtlas, Name: "nightly"})
	_ = mcpRepo.Put(acmeCtx, mcpskills.MCPServer{ID: "01J000000000000000MCP0ACME", AccountID: acctAcme, Name: "gh", Scope: "bot:" + botAtlas})
	_ = teachRepo.Put(acmeCtx, mcpskills.TeachRecording{ID: "01J000000000000000TCH0ACME", AccountID: acctAcme, BotID: botAtlas, Goal: "demo", Status: "recording"})
	_ = signInRepo.Put(acmeCtx, computers.SignInRequest{ID: "01J000000000000000SGN0ACME", AccountID: acctAcme, BotID: botAtlas, ComputerID: compAcme, Site: "https://example.test", Status: "waiting"})

	lookup := &testDeviceLookup{
		devs: map[string]devices.Device{
			devAcmeHost: {
				ID:        devAcmeHost,
				AccountID: acctAcme,
				Name:      "acme-host",
				Kind:      devices.DeviceKindDesktop,
				PublicKey: pub,
				CreatedAt: now,
			},
		},
	}
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   authdevices.NewVerifier(lookup, nil),
		ServerName: "hugo.localtest.me",
		ReplicaID:  "replica-round2-test",
	})
	t.Cleanup(func() { _ = hub.Close() })

	providers, err := telemetry.Setup(
		context.Background(),
		app.RoleAPI.ServiceName(),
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
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = providers.Shutdown(ctx)
	})

	botServer := &customBotsServer{ServerInterface: gen.Unimplemented{}}
	plannedSpec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	for _, op := range []struct{ path, method string }{
		{"/api/v1/platform/otel/status", http.MethodGet},
		{"/api/v1/platform/bifrost/reload", http.MethodPost},
	} {
		if pi := plannedSpec.Paths.Find(op.path); pi != nil {
			if specOp := pi.GetOperation(op.method); specOp != nil {
				if specOp.Extensions == nil {
					specOp.Extensions = map[string]any{}
				}
				specOp.Extensions["x-status"] = gen.StatusPlanned
				specOp.Extensions["x-ticket"] = "CR-014"
			}
		}
	}

	cloudApp, err := app.New(
		context.Background(),
		app.Config{Role: app.RoleAPI, ListenAddr: "127.0.0.1:0"},
		app.WithTelemetry(providers),
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) {
				a.PlannedSpec = plannedSpec
				a.Bus = bus
				a.Server = botServer
				a.Repos.Register(tunnelhub.RepoNameHub, hub)
				a.Repos.Register(tunnelhub.RepoNameSessions, hub.Sessions())
				a.Repos.Register("bots.bots", botsRepo)
				a.Repos.Register("bots.conversations", convsRepo)
				a.Repos.Register("bots.channels", channelsRepo)
				a.Repos.Register("routines.routines", routinesRepo)
				a.Repos.Register("devices.bot_leases", leasesRepo)
				a.Repos.Register("devices.devices", devicesRepo)
				a.Repos.Register("computers.computers", computersRepo)
				a.Repos.Register("computers.sign_in_requests", signInRepo)
				a.Repos.Register(mcpskills.RepoNameMCPServers, mcpRepo)
				a.Repos.Register(mcpskills.RepoNameTeachRecordings, teachRepo)
				a.APIMiddlewares = append(a.APIMiddlewares, func(next http.Handler) http.Handler {
					return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						ctx := enforcer.WithPrincipal(r.Context(), enforcer.Principal{
							AccountID: acctAcme,
							UserID:    userOwnerAcme,
							Subject:   "user:" + userOwnerAcme,
						})
						next.ServeHTTP(w, r.WithContext(ports.WithAccount(ctx, acctAcme)))
					})
				})
			},
			commands.WireCloud,
			forward.WireApp,
			offline.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	router := cloudApp.Router

	// 1. Every x-status: planned route MUST reach gen.PlannedMiddleware and return
	//    501 not_implemented + X-Ticket, while implemented bot-served routes in
	//    operationRegistry queue (202) or return 503 bot_offline when disconnected.
	plannedCases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"getPlatformOtelStatus", http.MethodGet, "/api/v1/platform/otel/status", ""},
		{"reloadPlatformBifrost", http.MethodPost, "/api/v1/platform/bifrost/reload", `{}`},
	}
	for _, tc := range plannedCases {
		t.Run("planned_"+tc.name, func(t *testing.T) {
			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotImplemented {
				t.Fatalf("planned %s %s status = %d, want 501 (body=%s)", tc.method, tc.path, rec.Code, rec.Body.String())
			}
			if ticket := rec.Header().Get("X-Ticket"); ticket == "" {
				t.Fatalf("planned %s %s missing X-Ticket header (body=%s)", tc.method, tc.path, rec.Body.String())
			}
		})
	}
	implementedOfflineCases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
	}{
		{"sendChannelMessage", http.MethodPost, "/api/v1/channels/01J000000000000000CHN0ACME/messages", `{"text":"hi"}`, http.StatusAccepted},
		{"openComputerTerminal", http.MethodGet, "/api/v1/computers/" + compAcme + "/terminal", "", http.StatusServiceUnavailable},
		{"updateRoutine", http.MethodPatch, "/api/v1/routines/01J000000000000000RTN0ACME", `{"enabled":false}`, http.StatusAccepted},
		{"updateMcpServer", http.MethodPatch, "/api/v1/mcp/servers/01J000000000000000MCP0ACME", `{"enabled":false}`, http.StatusAccepted},
		{"testMcpServer", http.MethodPost, "/api/v1/mcp/servers/01J000000000000000MCP0ACME/test", `{}`, http.StatusServiceUnavailable},
		{"stopTeachSession", http.MethodPost, "/api/v1/teach/sessions/01J000000000000000TCH0ACME/stop", `{}`, http.StatusServiceUnavailable},
		{"takeOverSignIn", http.MethodPost, "/api/v1/sign-in-requests/01J000000000000000SGN0ACME/take-over", `{}`, http.StatusServiceUnavailable},
	}
	for _, tc := range implementedOfflineCases {
		t.Run("implemented_offline_"+tc.name, func(t *testing.T) {
			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("implemented offline %s %s status = %d, want %d (body=%s)", tc.method, tc.path, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}

	// 2. Concrete App.Server handler (CreateBot) MUST NOT be shadowed by Queue.Middleware.
	t.Run("app_server_create_bot_not_shadowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"nova"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || botServer.hits.Load() != 1 {
			t.Fatalf("POST /api/v1/bots = (status=%d, hits=%d), want (200, 1) body=%s", rec.Code, botServer.hits.Load(), rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "cloud_create_bot_server") {
			t.Fatalf("POST /api/v1/bots body = %s, want cloud_create_bot_server", rec.Body.String())
		}
	})

	// 3. Unimplemented bot-served x-status: implemented sendMessage queues 202 when
	//    offline and forwards 200 live when the bot reconnects.
	t.Run("bot_served_send_message_offline_202_then_online_200", func(t *testing.T) {
		offReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"offline"}`))
		offReq.Header.Set("Content-Type", "application/json")
		offRec := httptest.NewRecorder()
		router.ServeHTTP(offRec, offReq)
		if offRec.Code != http.StatusAccepted {
			t.Fatalf("offline sendMessage status = %d, want 202 (body=%s)", offRec.Code, offRec.Body.String())
		}

		// Bring bot online with fresh lease -> live 200 via tunnel.
		_ = leasesRepo.Put(acmeCtx, devices.BotLease{BotID: botAtlas, AccountID: acctAcme, DeviceID: devAcmeHost, Fence: 2, ExpiresAt: now.Add(5 * time.Minute)})
		var liveHits atomic.Int32
		stopBot := startTunnelBot(t, hub, priv, devAcmeHost, []string{botAtlas}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			liveHits.Add(1)
			_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"live_bot": true})
		}))
		defer stopBot()

		onReq := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"online"}`))
		onReq.Header.Set("Content-Type", "application/json")
		onRec := httptest.NewRecorder()
		router.ServeHTTP(onRec, onReq)
		if onRec.Code != http.StatusOK || liveHits.Load() != 1 {
			t.Fatalf("online sendMessage = (status=%d, liveHits=%d), want (200, 1) body=%s", onRec.Code, liveHits.Load(), onRec.Body.String())
		}
	})

	// 4. Concrete App.StrictServer handler (SendMessage) MUST NOT be shadowed either.
	t.Run("app_strict_server_send_message_not_shadowed", func(t *testing.T) {
		strictSrv := &customStrictMessagesServer{}
		strictApp, err := app.New(
			context.Background(),
			app.Config{Role: app.RoleAPI, ListenAddr: "127.0.0.1:0"},
			app.WithTelemetry(providers),
			app.WithClock(clk),
			app.WithStrictServer(strictSrv),
			app.WithRegistrations(
				func(a *app.App) {
					a.Bus = bus
					a.Repos.Register("bots.bots", botsRepo)
					a.Repos.Register("bots.conversations", convsRepo)
					a.Repos.Register("devices.devices", devicesRepo)
					a.APIMiddlewares = append(a.APIMiddlewares, func(next http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							ctx := enforcer.WithPrincipal(r.Context(), enforcer.Principal{
								AccountID: acctAcme,
								UserID:    userOwnerAcme,
								Subject:   "user:" + userOwnerAcme,
							})
							next.ServeHTTP(w, r.WithContext(ports.WithAccount(ctx, acctAcme)))
						})
					})
				},
				commands.WireCloud,
				forward.WireApp,
				offline.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New(strict): %v", err)
		}
		t.Cleanup(func() { _ = strictApp.Close(context.Background()) })
		strictRouter := strictApp.Router
		req := httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convAcme+"/messages", strings.NewReader(`{"text":"strict"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		strictRouter.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || strictSrv.hits.Load() != 1 {
			t.Fatalf("strict sendMessage = (status=%d, hits=%d), want (200, 1) body=%s", rec.Code, strictSrv.hits.Load(), rec.Body.String())
		}
	})
}

// TestRound2_Issue2_StrictPathScopedTenantIsolationNoFallback verifies Bugbot
// Round 2 Issue 2: path-scoped routes (serverId, sessionId, requestId, skillId,
// channelId, conversationId, routineId, computerId, botId) MUST verify tenant
// ownership in repositories and NEVER fall through to untrusted body hints or
// resolveAccountFallbackDevice (returning 404 for nonexistent/cross-tenant IDs
// and 422 for a channel with no assigned bot).
func TestRound2_Issue2_StrictPathScopedTenantIsolationNoFallback(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 12, 20, 30, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	bus := corefakes.NewMemoryBus(clk)
	sessions := tunnelhub.NewRegistry()

	botsRepo := corefakes.NewMemoryRepo(func(b bots.Bot) string { return b.ID })
	convsRepo := corefakes.NewMemoryRepo(func(c bots.Conversation) string { return c.ID })
	channelsRepo := corefakes.NewMemoryRepo(func(c bots.Channel) string { return c.ID })
	membersRepo := corefakes.NewMemoryRepo(func(m bots.ChannelMember) string { return m.ChannelID + ":" + m.MemberID })
	routinesRepo := corefakes.NewMemoryRepo(func(r routines.Routine) string { return r.ID })
	computersRepo := corefakes.NewMemoryRepo(func(c computers.Computer) string { return c.ID })
	signInRepo := corefakes.NewMemoryRepo(func(sr computers.SignInRequest) string { return sr.ID })
	mcpRepo := corefakes.NewMemoryRepo(func(m mcpskills.MCPServer) string { return m.ID })
	teachRepo := corefakes.NewMemoryRepo(func(tr mcpskills.TeachRecording) string { return tr.ID })
	skillsRepo := corefakes.NewMemoryRepo(func(sk mcpskills.Skill) string { return sk.ID })
	leasesRepo := corefakes.NewMemoryRepo(func(l devices.BotLease) string { return l.BotID })
	devicesRepo := corefakes.NewMemoryRepo(func(d devices.Device) string { return d.ID })

	acmeCtx := ports.WithAccount(context.Background(), acctAcme)
	globexCtx := ports.WithAccount(context.Background(), acctGlobex)

	// Active sole host device for acme (would have been hijacked by fallback before Fix 2).
	_ = devicesRepo.Put(acmeCtx, devices.Device{ID: devAcmeHost, AccountID: acctAcme, Name: "acme-host", Kind: devices.DeviceKindDesktop})
	_ = devicesRepo.Put(globexCtx, devices.Device{ID: devGlobexHost, AccountID: acctGlobex, Name: "globex-host", Kind: devices.DeviceKindDesktop})
	_ = botsRepo.Put(acmeCtx, bots.Bot{ID: botAtlas, AccountID: acctAcme, Name: "atlas", Placement: forward.PlacementHost})
	botGlobex := "01J000000000000000BOTGLOBX"
	_ = botsRepo.Put(globexCtx, bots.Bot{ID: botGlobex, AccountID: acctGlobex, Name: "globex-bot", Placement: forward.PlacementHost})
	_ = leasesRepo.Put(acmeCtx, devices.BotLease{BotID: botAtlas, AccountID: acctAcme, DeviceID: devAcmeHost, Fence: 1, ExpiresAt: now.Add(-1 * time.Minute)})
	_ = leasesRepo.Put(globexCtx, devices.BotLease{BotID: botGlobex, AccountID: acctGlobex, DeviceID: devGlobexHost, Fence: 1, ExpiresAt: now.Add(-1 * time.Minute)})

	devAcmeCopy := devAcmeHost
	devGlobexCopy := devGlobexHost
	compGlobex := "01J000000000000000CMP0GLOB"
	_ = computersRepo.Put(acmeCtx, computers.Computer{ID: compAcme, AccountID: acctAcme, Name: "acme-box", State: "running", DeviceID: &devAcmeCopy})
	_ = computersRepo.Put(globexCtx, computers.Computer{ID: compGlobex, AccountID: acctGlobex, Name: "globex-box", State: "running", DeviceID: &devGlobexCopy})

	// Owned acme resources:
	mcpAcmeBot := "01J000000000000000MCP0ACMB"
	mcpAcmeAcct := "01J000000000000000MCP0ACMA"
	mcpGlobex := "01J000000000000000MCP0GLOB"
	_ = mcpRepo.Put(acmeCtx, mcpskills.MCPServer{ID: mcpAcmeBot, AccountID: acctAcme, Name: "bot-mcp", Scope: "bot:" + botAtlas, RunsOn: "bot"})
	_ = mcpRepo.Put(acmeCtx, mcpskills.MCPServer{ID: mcpAcmeAcct, AccountID: acctAcme, Name: "acct-mcp", Scope: "account", RunsOn: "host"})
	_ = mcpRepo.Put(globexCtx, mcpskills.MCPServer{ID: mcpGlobex, AccountID: acctGlobex, Name: "globex-mcp", Scope: "bot:" + botGlobex, RunsOn: "bot"})

	teachAcme := "01J000000000000000TCH0ACME"
	teachGlobex := "01J000000000000000TCH0GLOB"
	_ = teachRepo.Put(acmeCtx, mcpskills.TeachRecording{ID: teachAcme, AccountID: acctAcme, BotID: botAtlas, Goal: "acme", Status: "recording"})
	_ = teachRepo.Put(globexCtx, mcpskills.TeachRecording{ID: teachGlobex, AccountID: acctGlobex, BotID: botGlobex, Goal: "globex", Status: "recording"})

	signInAcme := "01J000000000000000SGN0ACME"
	signInGlobex := "01J000000000000000SGN0GLOB"
	_ = signInRepo.Put(acmeCtx, computers.SignInRequest{ID: signInAcme, AccountID: acctAcme, BotID: botAtlas, ComputerID: compAcme, Site: "https://acme.test", Status: "waiting"})
	_ = signInRepo.Put(globexCtx, computers.SignInRequest{ID: signInGlobex, AccountID: acctGlobex, BotID: botGlobex, ComputerID: compGlobex, Site: "https://globex.test", Status: "waiting"})

	skillGlobex := "01J000000000000000SKL0GLOB"
	_ = skillsRepo.Put(globexCtx, mcpskills.Skill{ID: skillGlobex, AccountID: acctGlobex, Name: "globex-skill"})

	chanNoBotAcme := "01J000000000000000CHN0NONE"
	chanGlobex := "01J000000000000000CHN0GLOB"
	_ = channelsRepo.Put(acmeCtx, bots.Channel{ID: chanNoBotAcme, AccountID: acctAcme, Name: "empty-channel", LeadBotID: nil})
	_ = channelsRepo.Put(globexCtx, bots.Channel{ID: chanGlobex, AccountID: acctGlobex, Name: "globex-channel", LeadBotID: &botGlobex})

	convNoBotAcme := "01J000000000000000CNV0NONE"
	_ = convsRepo.Put(acmeCtx, bots.Conversation{ID: convNoBotAcme, AccountID: acctAcme, Kind: "dm"})

	routineGlobex := "01J000000000000000RTN0GLOB"
	_ = routinesRepo.Put(globexCtx, routines.Routine{ID: routineGlobex, AccountID: acctGlobex, BotID: botGlobex, Name: "globex-rtn"})

	resolver, err := forward.NewTargetResolver(forward.TargetResolverConfig{
		Bots:      botsRepo,
		Leases:    leasesRepo,
		Computers: computersRepo,
		Devices:   devicesRepo,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewTargetResolver: %v", err)
	}
	fwd, err := forward.New(forward.Config{Sessions: sessions, TargetResolver: resolver, Clock: clk})
	if err != nil {
		t.Fatalf("forward.New: %v", err)
	}
	cmdStore := commands.NewMemoryStore(clk)
	cmdQueue, err := commands.NewQueue(commands.QueueConfig{Store: cmdStore, Bus: bus, Clock: clk})
	if err != nil {
		t.Fatalf("commands.NewQueue: %v", err)
	}
	q, err := offline.NewQueue(offline.QueueConfig{
		Forwarder:       fwd,
		Commands:        cmdQueue,
		TargetResolver:  resolver,
		Bots:            botsRepo,
		Conversations:   convsRepo,
		Channels:        channelsRepo,
		ChannelMembers:  membersRepo,
		Routines:        routinesRepo,
		Computers:       computersRepo,
		SignInRequests:  signInRepo,
		MCPServers:      mcpRepo,
		TeachRecordings: teachRepo,
		Skills:          skillsRepo,
		Devices:         devicesRepo,
		Clock:           clk,
	})
	if err != nil {
		t.Fatalf("offline.NewQueue: %v", err)
	}

	router := chi.NewRouter()
	router.With(q.Middleware()).Patch("/api/v1/mcp/servers/{serverId}", nil)
	router.With(q.Middleware()).Delete("/api/v1/mcp/servers/{serverId}", nil)
	router.With(q.Middleware()).Put("/api/v1/mcp/servers/{serverId}/tools/{tool}/policy", nil)
	router.With(q.Middleware()).Post("/api/v1/mcp/servers/{serverId}/test", nil)
	router.With(q.Middleware()).Post("/api/v1/teach/sessions/{sessionId}/stop", nil)
	router.With(q.Middleware()).Post("/api/v1/sign-in-requests/{requestId}/take-over", nil)
	router.With(q.Middleware()).Post("/api/v1/channels/{channelId}/messages", nil)
	router.With(q.Middleware()).Post("/api/v1/conversations/{conversationId}/messages", nil)
	router.With(q.Middleware()).Patch("/api/v1/routines/{routineId}", nil)
	router.With(q.Middleware()).Patch("/api/v1/bots/{botId}", nil)
	router.Put("/api/v1/skills/{skillId}", q.Handler().ServeHTTP)

	// Poisoned body tries to lure fallback onto acme's valid device/bot.
	poisonBody := `{"device_id":"` + devAcmeHost + `","bot_id":"` + botAtlas + `","text":"spoof"}`

	notFoundCases := []struct {
		name   string
		method string
		path   string
	}{
		{"missing_mcp_update", http.MethodPatch, "/api/v1/mcp/servers/01J000000000000000MCP0MISS"},
		{"missing_mcp_delete", http.MethodDelete, "/api/v1/mcp/servers/01J000000000000000MCP0MISS"},
		{"missing_mcp_policy", http.MethodPut, "/api/v1/mcp/servers/01J000000000000000MCP0MISS/tools/read/policy"},
		{"missing_mcp_test", http.MethodPost, "/api/v1/mcp/servers/01J000000000000000MCP0MISS/test"},
		{"cross_tenant_mcp_update", http.MethodPatch, "/api/v1/mcp/servers/" + mcpGlobex},
		{"cross_tenant_mcp_delete", http.MethodDelete, "/api/v1/mcp/servers/" + mcpGlobex},
		{"cross_tenant_mcp_policy", http.MethodPut, "/api/v1/mcp/servers/" + mcpGlobex + "/tools/read/policy"},
		{"cross_tenant_mcp_test", http.MethodPost, "/api/v1/mcp/servers/" + mcpGlobex + "/test"},
		{"missing_teach_stop", http.MethodPost, "/api/v1/teach/sessions/01J000000000000000TCH0MISS/stop"},
		{"cross_tenant_teach_stop", http.MethodPost, "/api/v1/teach/sessions/" + teachGlobex + "/stop"},
		{"missing_signin_takeover", http.MethodPost, "/api/v1/sign-in-requests/01J000000000000000SGN0MISS/take-over"},
		{"cross_tenant_signin_takeover", http.MethodPost, "/api/v1/sign-in-requests/" + signInGlobex + "/take-over"},
		{"missing_skill", http.MethodPut, "/api/v1/skills/01J000000000000000SKL0MISS"},
		{"cross_tenant_skill", http.MethodPut, "/api/v1/skills/" + skillGlobex},
		{"cross_tenant_channel", http.MethodPost, "/api/v1/channels/" + chanGlobex + "/messages"},
		{"missing_channel", http.MethodPost, "/api/v1/channels/01J000000000000000CHN0MISS/messages"},
		{"cross_tenant_routine", http.MethodPatch, "/api/v1/routines/" + routineGlobex},
		{"cross_tenant_bot", http.MethodPatch, "/api/v1/bots/" + botGlobex},
		{"missing_bot", http.MethodPatch, "/api/v1/bots/01J000000000000000BOT0MISS"},
	}

	for _, tc := range notFoundCases {
		t.Run("404_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(poisonBody)).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s (%s %s) status = %d, want 404 (body=%s)", tc.name, tc.method, tc.path, rec.Code, rec.Body.String())
			}
		})
	}

	// Channel with NO assigned bot and conversation with NO bot/channel must return 422 without misrouting.
	for _, tc := range []struct {
		name string
		path string
	}{
		{"channel_without_bot", "/api/v1/channels/" + chanNoBotAcme + "/messages"},
		{"conversation_without_bot", "/api/v1/conversations/" + convNoBotAcme + "/messages"},
	} {
		t.Run("422_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(poisonBody)).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s status = %d, want 422 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Verify ZERO commands were enqueued by any of the rejected 404/422 requests.
	if unacked, err := cmdQueue.ListUnacked(acmeCtx, devAcmeHost, 50); err != nil || len(unacked) != 0 {
		t.Fatalf("rejected path-scoped routes leaked %d commands (err=%v)", len(unacked), err)
	}

	// Valid tenant-owned MCPServer (bot-scoped & account-scoped), TeachRecording,
	// and SignInRequest still resolve properly (202 for queueable, 503 for live).
	for _, tc := range []struct {
		name       string
		method     string
		path       string
		wantStatus int
	}{
		{"owned_mcp_bot_update", http.MethodPatch, "/api/v1/mcp/servers/" + mcpAcmeBot, http.StatusAccepted},
		{"owned_mcp_acct_policy", http.MethodPut, "/api/v1/mcp/servers/" + mcpAcmeAcct + "/tools/read/policy", http.StatusAccepted},
		{"owned_mcp_test_live", http.MethodPost, "/api/v1/mcp/servers/" + mcpAcmeBot + "/test", http.StatusServiceUnavailable},
		{"owned_teach_stop_live", http.MethodPost, "/api/v1/teach/sessions/" + teachAcme + "/stop", http.StatusServiceUnavailable},
		{"owned_signin_takeover_live", http.MethodPost, "/api/v1/sign-in-requests/" + signInAcme + "/take-over", http.StatusServiceUnavailable},
	} {
		t.Run("owned_"+tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)).WithContext(acmeOwnerCtx())
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s status = %d, want %d (body=%s)", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

// TestRound2_Issue3_MultiReplicaRoleHubAtMostOnceDrainNotifications verifies
// Bugbot Round 2 Issue 3: multiple RoleHub replicas wired via WireApp (with
// both local AddOnAck and cross-replica BusTopicCommandResult consumers) emit
// strictly ONE message.delivered event and ONE push notification per token when
// backed by Redis SET NX PX or by shared App.Repos.Idempotency.
func TestRound2_Issue3_MultiReplicaRoleHubAtMostOnceDrainNotifications(t *testing.T) {
	t.Parallel()

	runMultiReplicaScenario := func(t *testing.T, useRedis bool) {
		t.Helper()

		now := time.Date(2026, 12, 12, 21, 0, 0, 0, time.UTC)
		clk := corefakes.NewFakeClock(now)
		sharedBus := corefakes.NewMemoryBus(clk)
		sharedPush := miscfakes.NewPush()
		sharedTokens := corefakes.NewMemoryRepo(func(p corestore.PushToken) string { return p.ID })
		sharedCmdStore := commands.NewMemoryStore(clk)
		sharedIdem := corefakes.NewMemoryRepo(
			httpx.IdempotencyRecordID,
			corefakes.WithClone(httpx.CloneIdempotencyRecord),
		)
		var sharedRedis stage.RedisBackend
		if useRedis {
			sharedRedis = newFakeRedisClaimBackend(clk)
		}

		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		if err := sharedTokens.Put(acmeCtx, corestore.PushToken{
			ID:        "01J000000000000000PT0HUB01",
			AccountID: acctAcme,
			UserID:    userOwnerAcme,
			Platform:  string(ports.PushPlatformAPNs),
			Token:     "apns-multi-replica-token",
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed push token: %v", err)
		}

		deliveredSub, err := sharedBus.Subscribe(context.Background(), offline.EventTypeMessageDelivered)
		if err != nil {
			t.Fatalf("Subscribe(%s): %v", offline.EventTypeMessageDelivered, err)
		}
		t.Cleanup(func() { _ = deliveredSub.Unsubscribe() })

		providers, err := telemetry.Setup(
			context.Background(),
			app.RoleHub.ServiceName(),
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
			t.Fatalf("telemetry.Setup: %v", err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = providers.Shutdown(ctx)
		})

		// Wire 3 RoleHub replicas via WireApp (identical to production multi-replica RoleHub).
		const replicaCount = 3
		hubApps := make([]*app.App, replicaCount)
		for i := range replicaCount {
			a, err := app.New(
				context.Background(),
				app.Config{Role: app.RoleHub, ListenAddr: "127.0.0.1:0"},
				app.WithTelemetry(providers),
				app.WithClock(clk),
				app.WithRegistrations(
					func(a *app.App) {
						a.Bus = sharedBus
						a.Repos.Register(offline.RepoNamePushSender, sharedPush)
						a.Repos.Register("core.push_tokens", sharedTokens)
						if sharedRedis != nil {
							a.Repos.Register(offline.RepoNameRedisBackend, sharedRedis)
						} else {
							a.Repos.Idempotency = sharedIdem
						}
					},
					func(a *app.App) {
						// Register a shared commands.Queue per replica over the shared
						// durable command store with PublishResults=true (mirroring WireCloud).
						q, qErr := commands.NewQueue(commands.QueueConfig{
							Store:          sharedCmdStore,
							Bus:            sharedBus,
							Clock:          clk,
							PublishResults: true,
						})
						if qErr != nil {
							t.Fatalf("commands.NewQueue(replica %d): %v", i, qErr)
						}
						a.Commands = q
						a.Repos.Register(commands.RepoNameQueue, q)
					},
					offline.WireApp,
				),
			)
			if err != nil {
				t.Fatalf("app.New(hub replica %d): %v", i, err)
			}
			t.Cleanup(func() { _ = a.Close(context.Background()) })
			hubApps[i] = a
		}

		// Enqueue one offline message command into the shared command store.
		payloadBytes, err := json.Marshal(offline.QueuedCommandPayload{
			OperationID:    "sendMessage",
			Method:         http.MethodPost,
			Path:           "/api/v1/conversations/" + convAcme + "/messages",
			BotID:          botAtlas,
			ConversationID: convAcme,
			UserID:         userOwnerAcme,
			Actor:          "user:" + userOwnerAcme,
			QueuedAt:       now,
		})
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		enqueued, err := commands.QueueFromApp(hubApps[0]).Enqueue(acmeCtx, devAcmeHost, offline.CommandSendMessage, payloadBytes)
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}

		// Start all 3 RoleHub replicas' Notifier.Run loops concurrently so all 3
		// subscribe to BusTopicCommandResult simultaneously.
		runCtx, cancelRun := context.WithCancel(context.Background())
		var runWG sync.WaitGroup
		for i := range replicaCount {
			n := offline.NotifierFromApp(hubApps[i])
			if n == nil {
				t.Fatalf("replica %d missing Notifier", i)
			}
			runWG.Add(1)
			go func(notifier *offline.Notifier) {
				defer runWG.Done()
				_ = notifier.Run(runCtx)
			}(n)
		}
		// Give subscriptions a moment to attach to sharedBus.
		time.Sleep(40 * time.Millisecond)

		// Replica 0 records terminal ack -> invokes local AddOnAck on Replica 0
		// AND broadcasts BusTopicCommandResult to all 3 replicas' Notifier.Run loops.
		if _, err := commands.QueueFromApp(hubApps[0]).HandleAck(context.Background(), acctAcme, devAcmeHost, commands.CommandAck{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      enqueued.CSeq,
			Status:    ports.CommandStatusApplied,
			Data:      json.RawMessage(`{"run_id":"` + runAcme + `"}`),
			AppliedAt: now.Add(5 * time.Second),
		}); err != nil {
			t.Fatalf("HandleAck: %v", err)
		}

		// Also explicitly replay HandleResultEvent across all 3 replicas concurrently
		// to stress-test simultaneous cross-replica races under -race.
		resEv := commands.CommandResultEvent{
			AccountID: acctAcme,
			DeviceID:  devAcmeHost,
			CSeq:      enqueued.CSeq,
			Type:      offline.CommandSendMessage,
			Status:    ports.CommandStatusApplied,
			Data:      json.RawMessage(`{"run_id":"` + runAcme + `"}`),
			AppliedAt: now.Add(5 * time.Second),
		}
		var raceWG sync.WaitGroup
		for i := range replicaCount {
			raceWG.Add(1)
			go func(idx int) {
				defer raceWG.Done()
				_ = offline.NotifierFromApp(hubApps[idx]).HandleResultEvent(context.Background(), resEv)
			}(i)
		}
		raceWG.Wait()

		// Collect delivered events with a generous settle window.
		var deliveredCount int
		collectTimer := time.NewTimer(250 * time.Millisecond)
		defer collectTimer.Stop()
	collectLoop:
		for {
			select {
			case <-deliveredSub.Messages():
				deliveredCount++
			case <-collectTimer.C:
				break collectLoop
			}
		}

		cancelRun()
		runWG.Wait()

		if deliveredCount != 1 {
			t.Fatalf("delivered message.delivered count across %d RoleHub replicas = %d, want strictly 1", replicaCount, deliveredCount)
		}
		if gotPush := len(sharedPush.Sent()); gotPush != 1 {
			t.Fatalf("push notifications sent across %d RoleHub replicas = %d, want strictly 1", replicaCount, gotPush)
		}
	}

	t.Run("redis_set_nx_px_claim", func(t *testing.T) {
		t.Parallel()
		runMultiReplicaScenario(t, true)
	})
	t.Run("idempotency_repo_claim_fallback", func(t *testing.T) {
		t.Parallel()
		runMultiReplicaScenario(t, false)
	})
}
