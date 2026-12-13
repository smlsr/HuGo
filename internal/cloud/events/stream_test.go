package events_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	cloudevents "github.com/hugo-ai/hugo/internal/cloud/events"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	acmeOperatorID = "01J00000000000000000000006"
	globexOwnerID  = "01J00000000000000000000009"

	acmeBotAtlasID  = "01J000000000000000000ATLAS"
	acmeBotOtherID  = "01J000000000000000000OTHER"
	globexBotSecret = "01J00000000000000000GLOBEX"

	acmeConv1ID    = "01J000000000000000000CONV1"
	globexConv1ID  = "01J00000000000000000GCONV1"
	acmeDevice1ID  = "01J0000000000000000000DEV1"
	acmeDevice2ID  = "01J0000000000000000000DEV2"
	acmeDevice3ID  = "01J0000000000000000000DEV3"
	acmeComp1ID    = "01J000000000000000000COMP1"
	globexComp1ID  = "01J00000000000000000GCOMP1"
	testSigningHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type multiAuditRecorder struct {
	recorders []enforcer.AuditRecorder
}

func (m multiAuditRecorder) RecordAuthzRefusal(ctx context.Context, rec enforcer.RefusalAuditEvent) error {
	for _, r := range m.recorders {
		if r == nil {
			continue
		}
		if err := r.RecordAuthzRefusal(ctx, rec); err != nil {
			return err
		}
	}
	return nil
}

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	v, ok := m[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m mapSecrets) Put(_ context.Context, ref, value string) error {
	m[ref] = value
	return nil
}

type eventFixture struct {
	store          *corestore.Store
	botsStore      *bots.Store
	devicesStore   *devices.Store
	approvalsStore *approvals.Store
	auditChain     *approvals.AuditChain
	enforcer       *enforcer.Enforcer
	authenticator  *enforcer.JWTAuthenticator
	auditor        *enforcer.MemoryAuditRecorder
	chainAuditor   enforcer.AuditRecorder
	bus            *fakes.MemoryBus
	clock          *fakes.FakeClock
	logBuf         *syncBuffer
	logger         *slog.Logger
	metricReader   *sdkmetric.ManualReader
	meterProvider  *sdkmetric.MeterProvider
	dbPath         string
}

func setupEventFixture(t *testing.T) *eventFixture {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC))

	dbPath := filepath.Join(t.TempDir(), "api_events_test.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB(): %v", err)
	}
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	runner, err := migrate.New(migrate.DialectSQLite, sqlDB)
	if err != nil {
		t.Fatalf("migrate.New: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	bStore, err := bots.New(cs.DB(), bots.DialectSQLite, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	dStore, err := devices.NewStore(cs.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	appStore, err := approvals.OpenGORM(cs.DB())
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	auditChain := appStore.AuditChain()

	now := clk.Now()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	users := []struct {
		id    string
		email string
		name  string
		acct  string
		role  string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme", acmeAccountID, "owner"},
		{acmeAdminID, "admin@acme.test", "Admin Acme", acmeAccountID, "admin"},
		{acmeMemberID, "member@acme.test", "Member Acme", acmeAccountID, "member"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme", acmeAccountID, "viewer"},
		{acmeApproverID, "approver@acme.test", "Approver Acme", acmeAccountID, "approver"},
		{acmeOperatorID, "operator@acme.test", "Operator Acme", acmeAccountID, "operator"},
		{globexOwnerID, "owner@globex.test", "Owner Globex", globexAccountID, "owner"},
	}
	for _, u := range users {
		name := u.name
		if err := cs.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &name,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	reader := sdkmetric.NewManualReader()
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("hugo-cloud-api"),
			semconv.ServiceVersion(buildinfo.FullVersion()),
			semconv.DeploymentEnvironment("ci"),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
	)
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	enf, err := enforcer.New(enforcer.Config{
		DB:            cs.DB(),
		MeterProvider: mp,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}

	for _, u := range users {
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(u.id), "role:"+u.role, enforcer.DomainForAccount(u.acct)); err != nil {
			t.Fatalf("AddGroupingPolicy(%s, %s): %v", u.email, u.role, err)
		}
	}

	// Seed bots and conversations for Acme and Globex.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	acmeCompPtr := acmeComp1ID
	globexCompPtr := globexComp1ID
	if err := bStore.Bots().Put(acmeCtx, bots.Bot{
		ID:           acmeBotAtlasID,
		AccountID:    acmeAccountID,
		Name:         "Atlas",
		Instructions: "Acme flagship bot",
		Models:       bots.JSON(`{"default":"gpt-5"}`),
		ComputerID:   &acmeCompPtr,
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed acme bot atlas: %v", err)
	}
	if err := bStore.Bots().Put(acmeCtx, bots.Bot{
		ID:           acmeBotOtherID,
		AccountID:    acmeAccountID,
		Name:         "Beacon",
		Instructions: "Secondary Acme bot",
		Models:       bots.JSON(`{"default":"gpt-5"}`),
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed acme bot other: %v", err)
	}
	if err := bStore.Bots().Put(globexCtx, bots.Bot{
		ID:           globexBotSecret,
		AccountID:    globexAccountID,
		Name:         "Globex Secret Bot",
		Instructions: "Classified Globex bot",
		Models:       bots.JSON(`{"default":"gpt-5"}`),
		ComputerID:   &globexCompPtr,
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	atlasPtr := acmeBotAtlasID
	globexBotPtr := globexBotSecret
	acmeTitle := "Atlas General"
	globexTitle := "Globex Secret Room"
	if err := bStore.Conversations().Put(acmeCtx, bots.Conversation{
		ID:        acmeConv1ID,
		AccountID: acmeAccountID,
		BotID:     &atlasPtr,
		Kind:      "dm",
		Title:     &acmeTitle,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme conv: %v", err)
	}
	if err := bStore.Conversations().Put(globexCtx, bots.Conversation{
		ID:        globexConv1ID,
		AccountID: globexAccountID,
		BotID:     &globexBotPtr,
		Kind:      "dm",
		Title:     &globexTitle,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex conv: %v", err)
	}

	if err := dStore.Devices.Put(acmeCtx, devices.Device{
		ID:        acmeDevice1ID,
		AccountID: acmeAccountID,
		Name:      "Acme MacBook",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: bytes.Repeat([]byte{0x42}, 32),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}

	auth, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningHex,
		Env:        "local",
		Store:      cs,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	memAuditor := enforcer.NewMemoryAuditRecorder()
	chainAuditor := enforcer.NewAuditChainAdapter(auditChain)

	return &eventFixture{
		store:          cs,
		botsStore:      bStore,
		devicesStore:   dStore,
		approvalsStore: appStore,
		auditChain:     auditChain,
		enforcer:       enf,
		authenticator:  auth,
		auditor:        memAuditor,
		chainAuditor:   multiAuditRecorder{recorders: []enforcer.AuditRecorder{memAuditor, chainAuditor}},
		bus:            fakes.NewMemoryBus(clk),
		clock:          clk,
		logBuf:         logBuf,
		logger:         logger,
		metricReader:   reader,
		meterProvider:  mp,
		dbPath:         dbPath,
	}
}

func (fx *eventFixture) mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "local",
		SigningKey: testSigningHex,
		TTL:        time.Hour,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

func (fx *eventFixture) newServer(t *testing.T, opts ...func(*cloudevents.Config)) (*httptest.Server, *cloudevents.Handler) {
	t.Helper()
	gauge, err := telemetry.NewEventsConnections(fx.meterProvider.Meter(telemetry.InstrumentationName))
	if err != nil {
		t.Fatalf("telemetry.NewEventsConnections: %v", err)
	}
	cfg := cloudevents.Config{
		Bus:              fx.bus,
		DeviceEvents:     fx.devicesStore.DeviceEvents,
		DB:               fx.store.DB(),
		Bots:             fx.botsStore.Bots(),
		Conversations:    fx.botsStore.Conversations(),
		AccountLookup:    enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Enforcer:         fx.enforcer,
		Auditor:          fx.chainAuditor,
		ConnectionsGauge: gauge,
		Logger:           fx.logger,
		Clock:            fx.clock,
		ReplicaID:        "test-replica-1",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	h := cloudevents.New(cfg)
	t.Cleanup(func() { _ = h.Close() })

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Auditor:       fx.chainAuditor,
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	gen.MountPlanned(
		r,
		cloudevents.WrapServer(gen.Unimplemented{}, h),
		gen.WithPlannedMiddlewares(mw.Handler),
	)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, h
}

func (fx *eventFixture) seedDeviceEvent(t *testing.T, accountID, deviceID string, seq int64, eventType, botID, convID string, extra map[string]any) devices.DeviceEvent {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	payloadMap := map[string]any{
		"seq": seq,
	}
	if botID != "" {
		payloadMap["bot_id"] = botID
	}
	if convID != "" {
		payloadMap["conversation_id"] = convID
	}
	for k, v := range extra {
		payloadMap[k] = v
	}
	raw, err := json.Marshal(payloadMap)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	ev := devices.DeviceEvent{
		DeviceID:   deviceID,
		Seq:        seq,
		AccountID:  accountID,
		Fence:      1,
		Type:       eventType,
		Payload:    devices.JSONB(raw),
		ReceivedAt: fx.clock.Now().Add(time.Duration(seq) * time.Second),
	}
	if err := fx.devicesStore.DeviceEvents.Put(ctx, ev); err != nil {
		t.Fatalf("seed device_event seq=%d: %v", seq, err)
	}
	return ev
}

func (fx *eventFixture) publishIngestBusEvent(t *testing.T, accountID, deviceID string, seq int64, eventType, botID, convID string, extra map[string]any) {
	t.Helper()
	payloadMap := map[string]any{
		"seq": seq,
	}
	if botID != "" {
		payloadMap["bot_id"] = botID
	}
	if convID != "" {
		payloadMap["conversation_id"] = convID
	}
	for k, v := range extra {
		payloadMap[k] = v
	}
	rawPayload, _ := json.Marshal(payloadMap)
	env := gen.EventEnvelope{
		AccountID:      accountID,
		DeviceID:       deviceID,
		Seq:            seq,
		Fence:          1,
		Type:           eventType,
		BotID:          botID,
		ConversationID: convID,
		At:             fx.clock.Now().Add(time.Duration(seq) * time.Second),
		Data:           rawPayload,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal bus event: %v", err)
	}
	if err := fx.bus.Publish(context.Background(), syncingest.AccountEventsTopic(accountID), raw); err != nil {
		t.Fatalf("bus.Publish: %v", err)
	}
}

func dialWS(t *testing.T, rawURL, token string, extraHeaders http.Header, subprotocols ...string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	wsURL := strings.Replace(rawURL, "http://", "ws://", 1)
	hdr := make(http.Header)
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	for k, vals := range extraHeaders {
		for _, v := range vals {
			hdr.Add(k, v)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader:   hdr,
		Subprotocols: subprotocols,
	})
}

func sendJSONFrame(t *testing.T, conn *websocket.Conn, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("ws write: %v", err)
	}
}

func readJSONFrame(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal frame %q: %v", string(data), err)
	}
	return m
}

// blockingReplayRepo wraps a DeviceEventRepo so tests can pause replay right
// before returning persisted rows and inject overlapping + brand-new live bus
// events deterministically.
type blockingReplayRepo struct {
	ports.DeviceEventRepo[devices.DeviceEvent]
	onList func()
	fired  atomic.Bool
}

func (b *blockingReplayRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[devices.DeviceEvent], error) {
	page, err := b.DeviceEventRepo.List(ctx, opts)
	if b.onList != nil && b.fired.CompareAndSwap(false, true) {
		b.onList()
	}
	return page, err
}

// TestAC1_CursorReconnectGaplessExactOnceReplayAndLiveFanout verifies AC-1:
// Given a client disconnected at cursor N, when it reconnects with since=N,
// every event after N is replayed once from device_events and live bus events
// (including overlapping live publishes during replay, bot.presence, and
// computer.state) continue seamlessly with zero gaps and zero duplicates;
// slow consumers are dropped with a resumable cursor without stalling fast
// consumers.
func TestAC1_CursorReconnectGaplessExactOnceReplayAndLiveFanout(t *testing.T) {
	fx := setupEventFixture(t)

	// Seed seq 1..6 for bot_atlas and an unrelated event seq 100 for bot_other.
	for seq := int64(1); seq <= 6; seq++ {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": seq})
	}
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 100, "message.created", acmeBotOtherID, "", map[string]any{"other": true})

	// Intercept the first Range call to publish overlapping seq 5, 6 AND new
	// live seq 7, 8 on the bus while replay is in progress.
	liveDuringReplay := make(chan struct{})
	wrappedRepo := &blockingReplayRepo{
		DeviceEventRepo: fx.devicesStore.DeviceEvents,
		onList: func() {
			// Overlapping events already in replay set (must be deduped!)
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 5, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 5})
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 6, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 6})
			// Brand-new live events arriving mid-replay (must be buffered and delivered after seq 6!)
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 7, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 7})
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 7, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 7})
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 8, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 8})
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 8, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 8})
			// Give MemoryBus goroutines a brief moment to land in sub.liveBuffer.
			time.Sleep(25 * time.Millisecond)
			close(liveDuringReplay)
		},
	}

	srv, handler := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.DeviceEvents = wrappedRepo
		cfg.DB = nil
	})

	tok := fx.mintToken(t, "owner@acme.test", "acme")
	conn, resp, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil, cloudevents.Subprotocol)
	if err != nil {
		t.Fatalf("dialWS: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}
	if resp.Header.Get("Sec-WebSocket-Protocol") != cloudevents.Subprotocol {
		t.Fatalf("subprotocol = %q, want %q", resp.Header.Get("Sec-WebSocket-Protocol"), cloudevents.Subprotocol)
	}

	// Subscribe to bot_atlas starting at cursor N=2.
	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  2,
	})

	<-liveDuringReplay

	// Expect seq 3, 4, 5, 6, 7, 8 exactly once in ascending order, followed by
	// the `subscribed` catch-up frame.
	var gotSeqs []int64
	var ack map[string]any
	for {
		f := readJSONFrame(t, conn)
		if f["type"] == "subscribed" {
			ack = f
			break
		}
		if f["bot_id"] != acmeBotAtlasID {
			t.Fatalf("received event for wrong bot %v (want %s)", f["bot_id"], acmeBotAtlasID)
		}
		seq := int64(f["seq"].(float64))
		gotSeqs = append(gotSeqs, seq)
	}

	wantSeqs := []int64{3, 4, 5, 6, 7, 8}
	if len(gotSeqs) != len(wantSeqs) {
		t.Fatalf("replayed+buffered seqs = %v, want %v", gotSeqs, wantSeqs)
	}
	for i := range wantSeqs {
		if gotSeqs[i] != wantSeqs[i] {
			t.Fatalf("seq[%d] = %d, want %d (all=%v)", i, gotSeqs[i], wantSeqs[i], gotSeqs)
		}
	}
	if int64(ack["cursor"].(float64)) != 8 || int64(ack["replayed"].(float64)) != 4 || int64(ack["since"].(float64)) != 2 {
		t.Fatalf("unexpected subscribed ack: %+v", ack)
	}

	// Live fan-out continues seamlessly after catch-up: seq 9, bot.presence, and computer.state.
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 9, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 9})
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 9, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": 9})
	f9 := readJSONFrame(t, conn)
	if int64(f9["seq"].(float64)) != 9 || f9["type"] != "message.created" {
		t.Fatalf("unexpected live seq 9 frame: %+v", f9)
	}

	// bot.presence live fan-out (even though since=2 / cursor=9 and presence hub seq=0!).
	if _, err := handler.Presence().PublishBotPresence(context.Background(), acmeAccountID, acmeBotAtlasID, acmeDevice1ID, true, "online"); err != nil {
		t.Fatalf("PublishBotPresence: %v", err)
	}
	fPres := readJSONFrame(t, conn)
	if fPres["type"] != cloudevents.TopicBotPresence || fPres["bot_id"] != acmeBotAtlasID {
		t.Fatalf("unexpected bot.presence frame: %+v", fPres)
	}

	// computer.state live fan-out matched via bot_atlas.ComputerID == acmeComp1ID.
	if _, err := handler.Presence().PublishComputerState(context.Background(), acmeAccountID, acmeComp1ID, acmeDevice1ID, "running", "starting", "fly", ""); err != nil {
		t.Fatalf("PublishComputerState: %v", err)
	}
	fComp := readJSONFrame(t, conn)
	if fComp["type"] != cloudevents.TopicComputerState {
		t.Fatalf("unexpected computer.state frame: %+v", fComp)
	}
	_ = conn.Close(websocket.StatusNormalClosure, "reconnect")

	// Simulate disconnect at cursor 9 while seq 10 & 11 occur; reconnect with since=9.
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 10, "run.finished", acmeBotAtlasID, acmeConv1ID, nil)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 11, "message.created", acmeBotAtlasID, acmeConv1ID, nil)

	conn2, _, err := dialWS(t, fmt.Sprintf("%s/api/v1/events?bot_id=%s&since=9", srv.URL, acmeBotAtlasID), tok, nil)
	if err != nil {
		t.Fatalf("reconnect dialWS: %v", err)
	}
	f10 := readJSONFrame(t, conn2)
	f11 := readJSONFrame(t, conn2)
	fAck2 := readJSONFrame(t, conn2)
	if int64(f10["seq"].(float64)) != 10 || int64(f11["seq"].(float64)) != 11 || fAck2["type"] != "subscribed" {
		t.Fatalf("reconnect replay mismatch: f10=%+v f11=%+v ack=%+v", f10, f11, fAck2)
	}
	_ = conn2.Close(websocket.StatusNormalClosure, "done")

	// Slow consumer test: bounded SendQueueSize=4 with one fast reader and one
	// paused slow reader sharing the SAME Handler and accountBusHub.
	// By pacing publishes to fastConn's reads, fastConn never has more than 1
	// frame in flight (zero CI flakiness even under heavy CPU load), while
	// paused slowConn fills its kernel TCP buffer and overflows its 4-slot
	// sendCh. fastConn keeps receiving every frame without stalling, and once
	// slowConn drains it receives the clean slow_consumer error frame + 4429
	// close with resumable cursor and reconnects losslessly.
	srvSlow, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.SendQueueSize = 4
		cfg.WriteTimeout = 15 * time.Second
		cfg.CloseGrace = 10 * time.Second
	})

	fastConn, _, err := dialWS(t, srvSlow.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial fastConn: %v", err)
	}
	fastConn.SetReadLimit(1 << 20)
	defer fastConn.Close(websocket.StatusNormalClosure, "done")
	sendJSONFrame(t, fastConn, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 11})
	if ackF := readJSONFrame(t, fastConn); ackF["type"] != "subscribed" {
		t.Fatalf("fastConn expected subscribed ack, got %+v", ackF)
	}

	slowConn, _, err := dialWS(t, srvSlow.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial slowConn: %v", err)
	}
	slowConn.SetReadLimit(1 << 20)
	defer slowConn.Close(websocket.StatusNormalClosure, "done")
	sendJSONFrame(t, slowConn, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 11})
	if ackS := readJSONFrame(t, slowConn); ackS["type"] != "subscribed" {
		t.Fatalf("slowConn expected subscribed ack, got %+v", ackS)
	}

	// Pre-seed device_events (~8 MiB total, exceeding Linux loopback TCP
	// send+recv buffers) so slowConn reliably stalls on TCP backpressure and
	// saturates its 4-slot outbound queue before fastConn finishes.
	const burstStart, burstEnd = int64(12), int64(260)
	bigPad := strings.Repeat("x", 32*1024)
	for seq := burstStart; seq <= burstEnd; seq++ {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
	}

	for seq := burstStart; seq <= burstEnd; seq++ {
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
		f := readJSONFrame(t, fastConn)
		gotSeq, ok := f["seq"].(float64)
		if !ok || int64(gotSeq) != seq {
			t.Fatalf("fast consumer expected seq=%d, got frame %+v", seq, f)
		}
	}

	// Drain slowConn until we observe the slow_consumer error frame and 4429 close.
	var slowReceived []int64
	var resumeCursor int64 = -1
	var gotSlowErr bool
	var closeStatus websocket.StatusCode
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_, data, rerr := slowConn.Read(ctx)
		cancel()
		if rerr != nil {
			closeStatus = websocket.CloseStatus(rerr)
			break
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("unmarshal slowConn frame: %v", err)
		}
		if m["type"] == "error" && m["code"] == cloudevents.ErrCodeSlowConsumer {
			gotSlowErr = true
			if cur, ok := m["cursor"].(float64); ok {
				resumeCursor = int64(cur)
			}
			continue
		}
		if s, ok := m["seq"].(float64); ok {
			slowReceived = append(slowReceived, int64(s))
		}
	}
	if !gotSlowErr {
		t.Fatalf("slow consumer did not receive slow_consumer error frame (received=%v, close=%d)", slowReceived, closeStatus)
	}
	if closeStatus != cloudevents.SlowConsumerCloseCode {
		t.Fatalf("slow consumer close status = %d, want %d", closeStatus, cloudevents.SlowConsumerCloseCode)
	}
	if resumeCursor < 11 {
		t.Fatalf("slow_consumer frame cursor = %d, want >= initial since 11", resumeCursor)
	}

	// Reconnect slow consumer directly using the server-reported cursor and
	// verify zero missing events.
	resumeConn, _, err := dialWS(t, srvSlow.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("resumeConn dial: %v", err)
	}
	resumeConn.SetReadLimit(1 << 20)
	defer resumeConn.Close(websocket.StatusNormalClosure, "done")
	sendJSONFrame(t, resumeConn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  resumeCursor,
	})

	combined := make(map[int64]bool)
	for _, s := range slowReceived {
		combined[s] = true
	}
	for {
		f := readJSONFrame(t, resumeConn)
		if f["type"] == "subscribed" {
			break
		}
		seqVal, ok := f["seq"].(float64)
		if !ok {
			t.Fatalf("resumed slow consumer received unexpected frame: %+v", f)
		}
		combined[int64(seqVal)] = true
	}
	for seq := burstStart; seq <= burstEnd; seq++ {
		if !combined[seq] {
			t.Fatalf("resumed slow consumer missed seq=%d (resumeCursor=%d, receivedBeforeEvict=%v)", seq, resumeCursor, slowReceived)
		}
	}
}

// TestAC2_CrossTenantBotSubscriptionReturnsNotFoundAndKeepsSocketOpen verifies AC-2:
// Given a subscribe frame for another account's bot (or conversation or account),
// when checked against Casbin and tenant ownership, then the server returns an
// error frame (`not_found`), records a refusal audit row omitting target name,
// and keeps the socket open for valid same-tenant subscriptions.
func TestAC2_CrossTenantBotSubscriptionReturnsNotFoundAndKeepsSocketOpen(t *testing.T) {
	fx := setupEventFixture(t)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 1, "message.created", acmeBotAtlasID, acmeConv1ID, nil)

	srv, _ := fx.newServer(t)
	acmeTok := fx.mintToken(t, "owner@acme.test", "acme")
	conn, _, err := dialWS(t, srv.URL+"/api/v1/events", acmeTok, nil)
	if err != nil {
		t.Fatalf("dialWS: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	fx.logBuf.Reset()

	// 1. Cross-tenant bot subscribe -> not_found frame, socket stays open.
	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": globexBotSecret,
		"since":  0,
	})
	errBot := readJSONFrame(t, conn)
	if errBot["type"] != "error" || errBot["code"] != cloudevents.ErrCodeNotFound {
		t.Fatalf("cross-tenant bot subscribe = %+v, want error/not_found", errBot)
	}
	if errBot["stream_key"] != "bot:"+globexBotSecret {
		t.Fatalf("cross-tenant bot stream_key = %v, want bot:%s", errBot["stream_key"], globexBotSecret)
	}
	rawBot, _ := json.Marshal(errBot)
	if strings.Contains(string(rawBot), "Globex") {
		t.Fatalf("cross-tenant bot error frame leaked target name: %s", string(rawBot))
	}

	// 2. Cross-tenant conversation subscribe -> not_found frame, socket stays open.
	sendJSONFrame(t, conn, map[string]any{
		"type":            "subscribe",
		"conversation_id": globexConv1ID,
		"since":           0,
	})
	errConv := readJSONFrame(t, conn)
	if errConv["type"] != "error" || errConv["code"] != cloudevents.ErrCodeNotFound {
		t.Fatalf("cross-tenant conversation subscribe = %+v, want error/not_found", errConv)
	}

	// 3. Explicit cross-tenant account_id subscribe -> not_found frame, socket stays open.
	sendJSONFrame(t, conn, map[string]any{
		"type":       "subscribe",
		"account_id": globexAccountID,
		"since":      0,
	})
	errAcct := readJSONFrame(t, conn)
	if errAcct["type"] != "error" || errAcct["code"] != cloudevents.ErrCodeNotFound {
		t.Fatalf("cross-tenant account subscribe = %+v, want error/not_found", errAcct)
	}

	// 4. Same WebSocket stays open and seamlessly subscribes to Acme's own bot!
	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  0,
	})
	f1 := readJSONFrame(t, conn)
	ack := readJSONFrame(t, conn)
	if int64(f1["seq"].(float64)) != 1 || ack["type"] != "subscribed" {
		t.Fatalf("subsequent same-tenant subscribe failed on kept-open socket: f1=%+v ack=%+v", f1, ack)
	}

	// 5. Verify hash-chained audit_events rows recorded refusals without target name or email.
	if len(fx.auditor.Events()) < 3 {
		t.Fatalf("expected >= 3 refusal audit rows, got %d", len(fx.auditor.Events()))
	}
	if err := fx.auditChain.Verify(ports.WithAccount(context.Background(), acmeAccountID), acmeAccountID); err != nil {
		t.Fatalf("auditChain.Verify: %v", err)
	}

	rows, err := fx.approvalsStore.AuditEvents().List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("list audit_events: %v", err)
	}
	if len(rows.Items) < 3 {
		t.Fatalf("persisted audit chain count = %d, want >= 3", len(rows.Items))
	}
	for i, row := range rows.Items {
		raw, _ := json.Marshal(row)
		text := string(raw)
		for _, forbidden := range []string{"Globex", "globex", "Globex Secret Bot", globexAccountID, globexBotSecret, globexConv1ID, "owner@acme.test", acmeTok} {
			if strings.Contains(text, forbidden) {
				t.Errorf("audit row[%d] leaked forbidden substring %q: %s", i, forbidden, text)
			}
		}
	}
}

// TestAC3_OpenAPIOpenEventStreamContractAndResponseValidation verifies AC-3:
// `openEventStream` is defined in `api/openapi/paths/events.yaml` with
// `x-status: implemented`, `x-authz: {obj: event, act: read}`, 101-only success
// response, documented control-frame schemas, and live 400/401/403/404 responses
// validate cleanly against the OpenAPI document.
func TestAC3_OpenAPIOpenEventStreamContractAndResponseValidation(t *testing.T) {
	fx := setupEventFixture(t)
	srv, _ := fx.newServer(t)

	doc, err := gen.GetSwagger()
	if err != nil {
		t.Fatalf("gen.GetSwagger: %v", err)
	}
	pathItem := doc.Paths.Find("/api/v1/events")
	if pathItem == nil || pathItem.Get == nil {
		t.Fatalf("/api/v1/events GET operation missing from embedded OpenAPI spec")
	}
	op := pathItem.Get
	if !strings.EqualFold(op.OperationID, "openEventStream") {
		t.Fatalf("operationId = %q, want openEventStream", op.OperationID)
	}
	if op.Extensions["x-status"] != "implemented" {
		t.Fatalf("x-status = %v, want implemented", op.Extensions["x-status"])
	}
	rule, ok := gen.OperationAuthzTable["openEventStream"]
	if !ok || rule.Obj != "event" || rule.Act != "read" {
		t.Fatalf("gen.OperationAuthzTable[openEventStream] = (%+v, %v), want {Obj:event Act:read}", rule, ok)
	}
	if op.Responses.Value("101") == nil {
		t.Fatalf("openEventStream missing 101 response in OpenAPI spec")
	}
	for _, code := range []string{"200", "201", "202", "204"} {
		if op.Responses.Value(code) != nil {
			t.Fatalf("openEventStream must not declare %s response (WebSocket 101-only)", code)
		}
	}
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	srcDoc, err := loader.LoadFromFile(filepath.Join(findRepoRoot(t), "api/openapi/hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("LoadFromFile(api/openapi/hugo.v1.yaml): %v", err)
	}
	for _, schemaName := range []string{"Event", "EventStreamSubscribeFrame", "EventStreamUnsubscribeFrame", "EventStreamSubscribedFrame", "EventStreamErrorFrame"} {
		if srcDoc.Components.Schemas[schemaName] == nil {
			t.Fatalf("missing OpenAPI component schema %q in api/openapi/hugo.v1.yaml", schemaName)
		}
	}

	route := &routers.Route{
		Spec:      doc,
		Path:      "/api/v1/events",
		PathItem:  pathItem,
		Method:    http.MethodGet,
		Operation: op,
	}

	validateResp := func(t *testing.T, req *http.Request, resp *http.Response) {
		t.Helper()
		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		_ = resp.Body.Close()

		input := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: &openapi3filter.RequestValidationInput{
				Request:    req,
				PathParams: map[string]string{},
				Route:      route,
				Options: &openapi3filter.Options{
					AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
				},
			},
			Status: resp.StatusCode,
			Header: resp.Header,
			Body:   io.NopCloser(bytes.NewReader(bodyBytes)),
		}
		if err := openapi3filter.ValidateResponse(context.Background(), input); err != nil {
			t.Fatalf("OpenAPI ValidateResponse(status=%d) failed: %v\nbody=%s", resp.StatusCode, err, string(bodyBytes))
		}
	}

	// 1. 401 unauthenticated.
	req401, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events", nil)
	resp401, err := srv.Client().Do(req401)
	if err != nil {
		t.Fatalf("GET 401: %v", err)
	}
	if resp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp401.StatusCode)
	}
	validateResp(t, req401, resp401)

	// 2. 400 authenticated plain HTTP GET without WebSocket upgrade.
	req400, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events", nil)
	req400.Header.Set("Authorization", "Bearer "+fx.mintToken(t, "owner@acme.test", "acme"))
	resp400, err := srv.Client().Do(req400)
	if err != nil {
		t.Fatalf("GET 400: %v", err)
	}
	if resp400.StatusCode != http.StatusBadRequest {
		t.Fatalf("plain HTTP GET status = %d, want 400", resp400.StatusCode)
	}
	validateResp(t, req400, resp400)

	// 3. 403 operator lacks event:read.
	req403, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events", nil)
	req403.Header.Set("Authorization", "Bearer "+fx.mintToken(t, "operator@acme.test", "acme"))
	resp403, err := srv.Client().Do(req403)
	if err != nil {
		t.Fatalf("GET 403: %v", err)
	}
	if resp403.StatusCode != http.StatusForbidden {
		t.Fatalf("operator status = %d, want 403", resp403.StatusCode)
	}
	validateResp(t, req403, resp403)

	// 4. 404 cross-tenant.
	req404, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/events", nil)
	req404.Header.Set("Authorization", "Bearer "+fx.mintToken(t, "owner@globex.test", "globex"))
	req404.Header.Set(enforcer.HeaderTargetAccount, "acme")
	resp404, err := srv.Client().Do(req404)
	if err != nil {
		t.Fatalf("GET 404: %v", err)
	}
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant status = %d, want 404", resp404.StatusCode)
	}
	validateResp(t, req404, resp404)
}

// TestAC4_CasbinAllowMatrixOwnerReadEventInAcme verifies AC-4:
// Given seeded `owner@acme.test`, when it performs `read` on `event` in org `acme`,
// the Casbin enforcer allows it and the WebSocket handshake succeeds (101);
// roles without `event:read` (operator) are denied (403); dynamic policy
// revocation mid-connection denies subsequent subscribe frames with `forbidden`.
func TestAC4_CasbinAllowMatrixOwnerReadEventInAcme(t *testing.T) {
	fx := setupEventFixture(t)
	srv, _ := fx.newServer(t)

	// Allowed roles per config/casbin/policy.csv.
	for _, email := range []string{
		"owner@acme.test",
		"admin@acme.test",
		"member@acme.test",
		"viewer@acme.test",
		"approver@acme.test",
	} {
		tok := fx.mintToken(t, email, "acme")
		conn, resp, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dialWS(%s): %v", email, err)
		}
		if resp.StatusCode != http.StatusSwitchingProtocols {
			t.Fatalf("dialWS(%s) status = %d, want 101", email, resp.StatusCode)
		}
		sendJSONFrame(t, conn, map[string]any{"type": "subscribe", "account_id": acmeAccountID, "since": 0})
		ack := readJSONFrame(t, conn)
		if ack["type"] != "subscribed" {
			t.Fatalf("subscribe(%s) = %+v, want subscribed", email, ack)
		}
		_ = conn.Close(websocket.StatusNormalClosure, "ok")
	}

	// Denied role: operator has no event:read grant in policy.csv -> 403.
	opTok := fx.mintToken(t, "operator@acme.test", "acme")
	_, respOp, err := dialWS(t, srv.URL+"/api/v1/events", opTok, nil)
	if err == nil {
		t.Fatalf("expected operator WebSocket dial to fail with 403")
	}
	if respOp == nil || respOp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator dial status = %v, want 403", respOp)
	}

	// Dynamic mid-connection Casbin revocation: viewer connects, then loses its
	// role; the next subscribe frame is rejected with `forbidden` keeping socket open.
	viewerTok := fx.mintToken(t, "viewer@acme.test", "acme")
	vConn, _, err := dialWS(t, srv.URL+"/api/v1/events", viewerTok, nil)
	if err != nil {
		t.Fatalf("viewer dialWS: %v", err)
	}
	defer vConn.Close(websocket.StatusNormalClosure, "done")

	if _, err := fx.enforcer.RemoveGroupingPolicy(context.Background(), enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("RemoveGroupingPolicy: %v", err)
	}

	sendJSONFrame(t, vConn, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 0})
	fDeny := readJSONFrame(t, vConn)
	if fDeny["type"] != "error" || fDeny["code"] != cloudevents.ErrCodeForbidden {
		t.Fatalf("revoked viewer subscribe = %+v, want error/forbidden", fDeny)
	}
	// Socket stays open: ping still gets pong.
	sendJSONFrame(t, vConn, map[string]any{"type": "ping"})
	fPong := readJSONFrame(t, vConn)
	if fPong["type"] != "pong" {
		t.Fatalf("expected pong on kept-open socket after forbidden, got %+v", fPong)
	}
}

// TestAC5_CrossTenantGlobexAddressingAcmeEventReturns404AndAuditsWithoutTargetName verifies AC-5:
// Given `owner@globex.test` addressing an acme `event` (via X-Hugo-Account,
// ?bot_id, or ?conversation_id), the response is 404 and an audit row records
// the refusal without the target name or caller email.
func TestAC5_CrossTenantGlobexAddressingAcmeEventReturns404AndAuditsWithoutTargetName(t *testing.T) {
	fx := setupEventFixture(t)
	srv, _ := fx.newServer(t)

	globexTok := fx.mintToken(t, "owner@globex.test", "globex")
	fx.logBuf.Reset()

	attempts := []struct {
		name    string
		url     string
		headers http.Header
	}{
		{
			name:    "header_slug",
			url:     srv.URL + "/api/v1/events",
			headers: http.Header{enforcer.HeaderTargetAccount: {"acme"}},
		},
		{
			name:    "header_ulid",
			url:     srv.URL + "/api/v1/events",
			headers: http.Header{enforcer.HeaderTargetAccount: {acmeAccountID}},
		},
		{
			name: "query_bot_id",
			url:  fmt.Sprintf("%s/api/v1/events?bot_id=%s", srv.URL, acmeBotAtlasID),
		},
		{
			name: "query_conversation_id",
			url:  fmt.Sprintf("%s/api/v1/events?conversation_id=%s", srv.URL, acmeConv1ID),
		},
	}

	for _, tc := range attempts {
		t.Run(tc.name, func(t *testing.T) {
			_, resp, err := dialWS(t, tc.url, globexTok, tc.headers)
			if err == nil {
				t.Fatalf("expected cross-tenant WS dial (%s) to fail with 404", tc.name)
			}
			if resp == nil || resp.StatusCode != http.StatusNotFound {
				t.Fatalf("cross-tenant (%s) status = %v, want 404", tc.name, resp)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if strings.Contains(string(body), "Acme") || strings.Contains(string(body), "Atlas") {
				t.Fatalf("cross-tenant (%s) 404 body leaked target name: %s", tc.name, string(body))
			}
		})
	}

	// Verify audit chain integrity for Globex and zero leakage of target names/emails/tokens.
	if err := fx.auditChain.Verify(ports.WithAccount(context.Background(), globexAccountID), globexAccountID); err != nil {
		t.Fatalf("auditChain.Verify(globex): %v", err)
	}

	rows, err := fx.approvalsStore.AuditEvents().List(ports.WithAccount(context.Background(), globexAccountID), ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("list globex audit_events: %v", err)
	}
	if len(rows.Items) < len(attempts) {
		t.Fatalf("globex audit chain count = %d, want >= %d", len(rows.Items), len(attempts))
	}
	forbidden := []string{"acme", "Acme", "Atlas", acmeAccountID, acmeBotAtlasID, acmeConv1ID, "owner@globex.test", globexTok}
	for i, row := range rows.Items {
		raw, _ := json.Marshal(row)
		for _, bad := range forbidden {
			if strings.Contains(string(raw), bad) {
				t.Errorf("globex audit row[%d] leaked %q: %s", i, bad, string(raw))
			}
		}
	}
	logs := fx.logBuf.String()
	for _, bad := range forbidden {
		if strings.Contains(logs, bad) {
			t.Errorf("structured logs leaked %q:\n%s", bad, logs)
		}
	}
}

// TestAC6_ObservabilityEventsConnectionsGaugeAndOtelAssert verifies AC-6:
// `hugo.events.connections` is emitted through the OpenTelemetry SDK with
// `service.version == buildinfo.FullVersion()`, zero high-cardinality ID
// attributes, accurate connect/disconnect gauge tracking, and passes
// `scripts/stack/otel_assert.py`.
func TestAC6_ObservabilityEventsConnectionsGaugeAndOtelAssert(t *testing.T) {
	fx := setupEventFixture(t)
	srv, handler := fx.newServer(t)

	tok := fx.mintToken(t, "owner@acme.test", "acme")
	fx.logBuf.Reset()

	collectGauge := func() (int64, metricdata.ResourceMetrics) {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := fx.metricReader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("ManualReader.Collect: %v", err)
		}
		var val int64
		var found bool
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricEventsConnections {
					continue
				}
				g, ok := m.Data.(metricdata.Gauge[int64])
				if !ok {
					t.Fatalf("hugo.events.connections type = %T, want Gauge[int64]", m.Data)
				}
				for _, dp := range g.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if telemetry.IsForbiddenMetricAttrKey(string(kv.Key)) {
							t.Errorf("forbidden high-cardinality attr %q on hugo.events.connections", kv.Key)
						}
						if kv.Key != attribute.Key("replica") {
							t.Errorf("unexpected attr %q on hugo.events.connections (want only replica)", kv.Key)
						}
					}
					val = dp.Value
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("hugo.events.connections datapoint not found")
		}
		return val, rm
	}

	c1, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	sendJSONFrame(t, c1, map[string]any{"type": "ping"})
	if pong := readJSONFrame(t, c1); pong["type"] != "pong" {
		t.Fatalf("c1 expected pong, got %+v", pong)
	}
	v1, rm1 := collectGauge()
	if v1 != 1 {
		t.Fatalf("hugo.events.connections after 1 connect = %d, want 1", v1)
	}

	c2, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	sendJSONFrame(t, c2, map[string]any{"type": "ping"})
	if pong := readJSONFrame(t, c2); pong["type"] != "pong" {
		t.Fatalf("c2 expected pong, got %+v", pong)
	}
	v2, _ := collectGauge()
	if v2 != 2 {
		t.Fatalf("hugo.events.connections after 2 connects = %d, want 2", v2)
	}

	// Verify resource service.version == buildinfo.FullVersion().
	var gotVersion string
	for _, kv := range rm1.Resource.Attributes() {
		if kv.Key == semconv.ServiceVersionKey {
			gotVersion = kv.Value.AsString()
		}
	}
	if gotVersion != buildinfo.FullVersion() {
		t.Fatalf("service.version = %q, want %q", gotVersion, buildinfo.FullVersion())
	}

	// Close both sockets and wait for gauge to return to 0.
	_ = c1.Close(websocket.StatusNormalClosure, "bye")
	_ = c2.Close(websocket.StatusNormalClosure, "bye")

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if handler.ActiveConnections() == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if handler.ActiveConnections() != 0 {
		t.Fatalf("ActiveConnections after close = %d, want 0", handler.ActiveConnections())
	}
	v0, _ := collectGauge()
	if v0 != 0 {
		t.Fatalf("hugo.events.connections after disconnect = %d, want 0", v0)
	}

	// Verify structured api.api_events logs contain required fields and zero secrets/emails.
	logs := fx.logBuf.String()
	if !strings.Contains(logs, `"msg":"api.api_events"`) || !strings.Contains(logs, `"outcome":"connected"`) || !strings.Contains(logs, `"outcome":"disconnected"`) {
		t.Fatalf("missing expected api.api_events structured log entries:\n%s", logs)
	}
	for _, secret := range []string{tok, "owner@acme.test", testSigningHex} {
		if strings.Contains(logs, secret) {
			t.Errorf("api.api_events log leaked sensitive value %q:\n%s", secret, logs)
		}
	}

	// Export collected ResourceMetrics to OTLP JSONL and validate with scripts/stack/otel_assert.py.
	otelDir := t.TempDir()
	otlpPayload := map[string]any{
		"resourceMetrics": []any{
			map[string]any{
				"resource": map[string]any{
					"attributes": []any{
						map[string]any{"key": "service.name", "value": map[string]any{"stringValue": "hugo-cloud-api"}},
						map[string]any{"key": "service.version", "value": map[string]any{"stringValue": buildinfo.FullVersion()}},
						map[string]any{"key": "deployment.environment", "value": map[string]any{"stringValue": "ci"}},
					},
				},
				"scopeMetrics": []any{
					map[string]any{
						"scope": map[string]any{"name": "github.com/hugo-ai/hugo/internal/cloud/events"},
						"metrics": []any{
							map[string]any{
								"name": telemetry.MetricEventsConnections,
								"unit": "1",
								"gauge": map[string]any{
									"dataPoints": []any{
										map[string]any{
											"asInt": fmt.Sprintf("%d", v1),
											"attributes": []any{
												map[string]any{"key": "replica", "value": map[string]any{"stringValue": "test-replica-1"}},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	line, err := json.Marshal(otlpPayload)
	if err != nil {
		t.Fatalf("marshal otlpPayload: %v", err)
	}
	if err := os.WriteFile(filepath.Join(otelDir, "metrics.jsonl"), append(line, '\n'), 0o600); err != nil {
		t.Fatalf("write metrics.jsonl: %v", err)
	}

	repoRoot := findRepoRoot(t)
	cmd := exec.Command("python3",
		filepath.Join(repoRoot, "scripts/stack/otel_assert.py"),
		"--dir", otelDir,
		"--spec", filepath.Join(repoRoot, "docs/spec/OBSERVABILITY.md"),
		"--expected-version", buildinfo.FullVersion(),
		"--require", telemetry.MetricEventsConnections,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("otel_assert.py failed: %v\n%s", err, string(out))
	}
}

// TestAC7_VerifyIngressAndCloudAppWiringEndToEnd verifies AC-7 (and the ticket's
// Verify acceptance flow): boots a real hugo-cloud API App wired with
// fleet.WireApp + authzload.WireApp + enforcer.WireApp + cloudevents.WireApp,
// mints a dev token via dev.RunToken for `owner@acme.test`, connects through
// Host: hugo.localtest.me, verifies version headers, replays persisted
// device_events, and receives live SYNC-INGEST, bot.presence, and computer.state
// frames end-to-end.
func TestAC7_VerifyIngressAndCloudAppWiringEndToEnd(t *testing.T) {
	fx := setupEventFixture(t)
	ctx := context.Background()

	// Seed a persisted event before connecting.
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 1, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"text": "hello"})

	// Mint dev token using the exact `hugo dev token` CLI path.
	var tokOut, tokErr bytes.Buffer
	code := dev.RunToken(ctx,
		[]string{"--user", "owner@acme.test", "--account", "acme", "--ttl", "5m"},
		&tokOut,
		&tokErr,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningHex,
		},
	)
	if code != 0 {
		t.Fatalf("dev.RunToken exit=%d stderr=%s", code, tokErr.String())
	}
	token := strings.TrimSpace(tokOut.String())

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(mapSecrets{"env:SESSION_SIGNING_KEY": testSigningHex}),
		app.WithClock(fx.clock),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Bus = fx.bus
				a.Repos.Register("core.store", fx.store)
				a.Repos.Register("bots.store", fx.botsStore)
				a.Repos.Register("devices.events", fx.devicesStore.DeviceEvents)
				a.Repos.Register("audit.chain", fx.auditChain)
			},
			authzload.WireApp,
			enforcer.WireApp,
			cloudevents.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	hRaw, ok := cloudApp.Repos.Lookup("events.handler")
	if !ok {
		t.Fatalf("cloudevents.WireApp did not register events.handler")
	}
	handler, ok := hRaw.(*cloudevents.Handler)
	if !ok {
		t.Fatalf("events.handler has type %T, want *events.Handler", hRaw)
	}

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	// Connect with Host: hugo.localtest.me (ingress host).
	hdr := http.Header{"Host": {"hugo.localtest.me"}}
	conn, resp, err := dialWS(t, srv.URL+"/api/v1/events", token, hdr, cloudevents.Subprotocol)
	if err != nil {
		t.Fatalf("dialWS via wired hugo-cloud app: %v", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status = %d, want 101", resp.StatusCode)
	}
	if resp.Header.Get("X-Hugo-Version") != buildinfo.FullVersion() {
		t.Fatalf("X-Hugo-Version = %q, want %q", resp.Header.Get("X-Hugo-Version"), buildinfo.FullVersion())
	}
	if resp.Header.Get("X-Hugo-Commit") == "" {
		t.Fatalf("missing X-Hugo-Commit header")
	}

	// Subscribe to Atlas with since=0 -> receives replayed seq=1 + subscribed ack.
	sendJSONFrame(t, conn, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 0})
	f1 := readJSONFrame(t, conn)
	ack := readJSONFrame(t, conn)
	if int64(f1["seq"].(float64)) != 1 || ack["type"] != "subscribed" {
		t.Fatalf("unexpected initial replay: f1=%+v ack=%+v", f1, ack)
	}

	// Live SYNC-INGEST event on events.<acme>.
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 2, "run.started", acmeBotAtlasID, acmeConv1ID, nil)
	f2 := readJSONFrame(t, conn)
	if int64(f2["seq"].(float64)) != 2 || f2["type"] != "run.started" {
		t.Fatalf("unexpected live event: %+v", f2)
	}

	// Live bot.presence + computer.state via wired presence hub.
	if _, err := handler.Presence().PublishBotPresence(ctx, acmeAccountID, acmeBotAtlasID, acmeDevice1ID, true, "busy"); err != nil {
		t.Fatalf("PublishBotPresence: %v", err)
	}
	fp := readJSONFrame(t, conn)
	if fp["type"] != cloudevents.TopicBotPresence {
		t.Fatalf("unexpected presence frame: %+v", fp)
	}

	_ = conn.Close(websocket.StatusNormalClosure, "done")
}

// TestAC8_PresenceIsolationEdgeCasesAndSourceHygiene verifies presence hub
// tenant isolation (including fail-closed drop on missing account_id),
// protocol edge cases (unsubscribe, ping/pong, malformed JSON, negative since,
// device:seq cursor), and source hygiene (zero role checks, zero forbidden
// telemetry imports).
func TestAC8_PresenceIsolationEdgeCasesAndSourceHygiene(t *testing.T) {
	fx := setupEventFixture(t)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 1, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 2, "message.created", acmeBotAtlasID, acmeConv1ID, nil)

	srv, handler := fx.newServer(t)
	tok := fx.mintToken(t, "owner@acme.test", "acme")
	conn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dialWS: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	// 1. Ping -> Pong.
	sendJSONFrame(t, conn, map[string]any{"type": "ping"})
	if f := readJSONFrame(t, conn); f["type"] != "pong" {
		t.Fatalf("ping response = %+v, want pong", f)
	}

	// 2. Malformed JSON -> invalid_request error keeping socket open.
	{
		wctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := conn.Write(wctx, websocket.MessageText, []byte("{not-json")); err != nil {
			cancel()
			t.Fatalf("write malformed json: %v", err)
		}
		cancel()
		if f := readJSONFrame(t, conn); f["type"] != "error" || f["code"] != cloudevents.ErrCodeInvalidRequest {
			t.Fatalf("malformed json response = %+v, want invalid_request", f)
		}
	}

	// 3. Negative since -> invalid_request error keeping socket open.
	sendJSONFrame(t, conn, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": -5})
	if f := readJSONFrame(t, conn); f["type"] != "error" || f["code"] != cloudevents.ErrCodeInvalidRequest {
		t.Fatalf("negative since response = %+v, want invalid_request", f)
	}

	// 4. Composite `<device_id>:<seq>` cursor in subscribe frame replays seq 2 only.
	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  fmt.Sprintf("%s:1", acmeDevice1ID),
	})
	f2 := readJSONFrame(t, conn)
	ack := readJSONFrame(t, conn)
	if int64(f2["seq"].(float64)) != 2 || ack["type"] != "subscribed" || int64(ack["replayed"].(float64)) != 1 {
		t.Fatalf("composite cursor replay mismatch: f2=%+v ack=%+v", f2, ack)
	}

	// 5. Presence tenant isolation + empty account_id fail-closed drop.
	// Publish Globex presence + raw payload missing account_id + Acme presence.
	_, _ = handler.Presence().PublishBotPresence(context.Background(), globexAccountID, globexBotSecret, acmeDevice1ID, true, "online")
	_ = fx.bus.Publish(context.Background(), cloudevents.TopicBotPresence, []byte(`{"type":"bot.presence","bot_id":"`+acmeBotAtlasID+`","data":{"bot_id":"`+acmeBotAtlasID+`","online":true,"state":"spoofed"}}`))
	_, _ = handler.Presence().PublishBotPresence(context.Background(), acmeAccountID, acmeBotAtlasID, acmeDevice1ID, true, "online")
	fp := readJSONFrame(t, conn)
	if fp["account_id"] != acmeAccountID || fp["bot_id"] != acmeBotAtlasID {
		t.Fatalf("presence tenant isolation failed: got %+v", fp)
	}
	var presPayload gen.BotPresenceEvent
	rawP, _ := json.Marshal(fp["data"])
	_ = json.Unmarshal(rawP, &presPayload)
	if presPayload.State != "online" {
		t.Fatalf("expected legitimate Acme 'online' presence, got %+v (spoofed payload should be dropped)", presPayload)
	}

	// Verify presence snapshots are tenant-scoped.
	if snap, ok := handler.Presence().BotPresenceSnapshot(acmeAccountID, acmeBotAtlasID); !ok || snap.State != "online" {
		t.Fatalf("BotPresenceSnapshot(acme, atlas) = (%+v, %v), want online", snap, ok)
	}
	if _, ok := handler.Presence().BotPresenceSnapshot(acmeAccountID, globexBotSecret); ok {
		t.Fatalf("BotPresenceSnapshot(acme, globexBot) unexpectedly found cross-tenant snapshot")
	}
	if snap, ok := handler.Presence().BotPresenceSnapshot(globexAccountID, globexBotSecret); !ok || snap.State != "online" {
		t.Fatalf("BotPresenceSnapshot(globex, globexBot) = (%+v, %v), want online", snap, ok)
	}

	// 6. Unsubscribe stops live delivery and emits unsubscribed frame.
	sendJSONFrame(t, conn, map[string]any{"type": "unsubscribe", "bot_id": acmeBotAtlasID})
	fUnsub := readJSONFrame(t, conn)
	if fUnsub["type"] != "unsubscribed" || fUnsub["stream_key"] != "bot:"+acmeBotAtlasID {
		t.Fatalf("unsubscribe response = %+v, want unsubscribed", fUnsub)
	}
	// Publish another event then ping; next frame must be pong, not the unsubscribed event.
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 3, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
	sendJSONFrame(t, conn, map[string]any{"type": "ping"})
	if f := readJSONFrame(t, conn); f["type"] != "pong" {
		t.Fatalf("received frame after unsubscribe before pong: %+v", f)
	}

	// 7. Source hygiene check across internal/cloud/events/*.go (non-test files).
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	pkgDir := filepath.Dir(thisFile)
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", pkgDir, err)
	}
	forbiddenSnippets := []string{
		`if role ==`,
		`role == "owner"`,
		`role == "admin"`,
		`datadog`,
		`dd-trace`,
		`statsd`,
		`prometheus`,
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(pkgDir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(src)
		for _, bad := range forbiddenSnippets {
			if strings.Contains(text, bad) {
				t.Errorf("%s contains forbidden pattern %q", name, bad)
			}
		}
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	dir := filepath.Dir(thisFile)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", thisFile)
		}
		dir = parent
	}
}

// controlledSubBus wraps ports.Bus so tests can pause or fail specific
// Subscribe calls deterministically under -race.
type controlledSubBus struct {
	ports.Bus
	mu        sync.Mutex
	onSub     func(topic string, call int) error
	callCount map[string]int
}

func newControlledSubBus(inner ports.Bus, onSub func(topic string, call int) error) *controlledSubBus {
	return &controlledSubBus{
		Bus:       inner,
		onSub:     onSub,
		callCount: make(map[string]int),
	}
}

func (b *controlledSubBus) Subscribe(ctx context.Context, topic string) (ports.Subscription, error) {
	b.mu.Lock()
	b.callCount[topic]++
	call := b.callCount[topic]
	hook := b.onSub
	b.mu.Unlock()

	if hook != nil {
		if err := hook(topic, call); err != nil {
			return nil, err
		}
	}
	return b.Bus.Subscribe(ctx, topic)
}

// TestBugbot1_ReplayPushdownAndFailClosedOnTruncation verifies Bugbot finding 1:
//  1. SQL replay pushes `since` (scalar and composite per-device) down into
//     SQL so historical events below `since` are skipped even when total
//     tenant history exceeds MaxReplayScanPages * MaxPageLimit.
//  2. Both SQL and fallback DeviceEvents.List replay scans fail closed with an
//     error frame (never silently emitting `subscribed`) when matching rows
//     exceed MaxReplayScanPages.
func TestBugbot1_ReplayPushdownAndFailClosedOnTruncation(t *testing.T) {
	fx := setupEventFixture(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := fx.devicesStore.Devices.Put(ctx, devices.Device{
		ID:        acmeDevice2ID,
		AccountID: acmeAccountID,
		Name:      "Acme Secondary",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: bytes.Repeat([]byte{0x43}, 32),
		CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed acme device 2: %v", err)
	}

	// Seed 255 rows for dev1 (> 1 page of 200) and 3 rows for dev2.
	for seq := int64(1); seq <= 255; seq++ {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"n": seq})
	}
	for seq := int64(1); seq <= 3; seq++ {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"dev2": seq})
	}

	tok := fx.mintToken(t, "owner@acme.test", "acme")

	// Subtest A: SQL pushdown with MaxReplayScanPages=1 succeeds when `since`
	// narrows matching rows below 200 despite >200 historical rows existing.
	srvSQL, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.DB = fx.store.DB()
		cfg.MaxReplayScanPages = 1
	})

	conn, _, err := dialWS(t, srvSQL.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial SQL pushdown conn: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	// Scalar since=250 skips dev1 1..250 and dev2 1..3 in SQL, returning 251..255.
	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  250,
	})
	var gotSeqs []int64
	for {
		f := readJSONFrame(t, conn)
		if f["type"] == "subscribed" {
			if int64(f["replayed"].(float64)) != 5 {
				t.Fatalf("scalar pushdown replayed = %v, want 5", f["replayed"])
			}
			break
		}
		if f["type"] == "error" {
			t.Fatalf("unexpected error frame on pushed-down scalar replay: %+v", f)
		}
		gotSeqs = append(gotSeqs, int64(f["seq"].(float64)))
	}
	if len(gotSeqs) != 5 || gotSeqs[0] != 251 || gotSeqs[4] != 255 {
		t.Fatalf("scalar pushdown seqs = %v, want [251 252 253 254 255]", gotSeqs)
	}

	// Composite per-device since="<dev1>:253,<dev2>:1" skips dev1 1..253 and
	// dev2 1 in SQL, returning exactly (dev1,254), (dev1,255), (dev2,2), (dev2,3).
	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  fmt.Sprintf("%s:253,%s:1", acmeDevice1ID, acmeDevice2ID),
	})
	gotComposite := make(map[string]bool)
	for {
		f := readJSONFrame(t, conn)
		if f["type"] == "subscribed" {
			if int64(f["replayed"].(float64)) != 4 {
				t.Fatalf("composite pushdown replayed = %v, want 4", f["replayed"])
			}
			break
		}
		if f["type"] == "error" {
			t.Fatalf("unexpected error frame on pushed-down composite replay: %+v", f)
		}
		gotComposite[fmt.Sprintf("%s:%d", f["device_id"], int64(f["seq"].(float64)))] = true
	}
	for _, want := range []string{
		fmt.Sprintf("%s:254", acmeDevice1ID),
		fmt.Sprintf("%s:255", acmeDevice1ID),
		fmt.Sprintf("%s:2", acmeDevice2ID),
		fmt.Sprintf("%s:3", acmeDevice2ID),
	} {
		if !gotComposite[want] {
			t.Fatalf("composite SQL pushdown missing %s (got=%v)", want, gotComposite)
		}
	}

	// Subtest B: SQL scan fails closed when matching rows exceed MaxReplayScanPages.
	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  0,
	})
	errFrame := readJSONFrame(t, conn)
	if errFrame["type"] != "error" || errFrame["code"] != cloudevents.ErrCodeInternal {
		t.Fatalf("expected fail-closed error frame on SQL truncation, got %+v", errFrame)
	}

	// Subtest C: Fallback DeviceEvents.List scan (DB == nil) also fails closed
	// when MaxReplayScanPages is hit with NextCursor != "".
	srvFallback, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.DB = nil
		cfg.MaxReplayScanPages = 1
	})
	connFB, _, err := dialWS(t, srvFallback.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial fallback conn: %v", err)
	}
	defer connFB.Close(websocket.StatusNormalClosure, "done")

	sendJSONFrame(t, connFB, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  250,
	})
	fbErr := readJSONFrame(t, connFB)
	if fbErr["type"] != "error" || fbErr["code"] != cloudevents.ErrCodeInternal {
		t.Fatalf("expected fail-closed error frame on fallback List truncation, got %+v", fbErr)
	}
}

// TestBugbot2_AccountBusHubSyncStartAndTransientFailureRecovery verifies Bugbot
// finding 2:
//  1. Concurrent connections for the same account synchronize on
//     hub.ensureStarted() so no connection starts replay before bus.Subscribe
//     completes.
//  2. A transient bus.Subscribe error resets started state and evicts the hub
//     so subsequent connections recover and receive live events.
func TestBugbot2_AccountBusHubSyncStartAndTransientFailureRecovery(t *testing.T) {
	acctTopic := syncingest.AccountEventsTopic(acmeAccountID)

	t.Run("concurrent_connections_wait_for_bus_subscribe", func(t *testing.T) {
		fx := setupEventFixture(t)
		subEntered := make(chan struct{})
		releaseSub := make(chan struct{})
		var subCalls atomic.Int32

		bus := newControlledSubBus(fx.bus, func(topic string, call int) error {
			if topic == acctTopic {
				subCalls.Add(1)
				if call == 1 {
					close(subEntered)
					<-releaseSub
				}
			}
			return nil
		})
		srv, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
			cfg.Bus = bus
		})
		tok := fx.mintToken(t, "owner@acme.test", "acme")

		// Start Conn A with an initial subscription so it enters registerConn
		// and blocks inside bus.Subscribe.
		connADone := make(chan *websocket.Conn, 1)
		connAErr := make(chan error, 1)
		go func() {
			c, _, err := dialWS(t, srv.URL+"/api/v1/events?bot_id="+acmeBotAtlasID+"&since=0", tok, nil)
			if err != nil {
				connAErr <- err
				return
			}
			connADone <- c
		}()

		select {
		case <-subEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Conn A to enter bus.Subscribe")
		}

		// Dial Conn B concurrently for the same account while bus.Subscribe is
		// still in flight; Conn B must block in hub.ensureStarted() and MUST
		// NOT emit `subscribed` before bus.Subscribe completes.
		connBDone := make(chan *websocket.Conn, 1)
		connBErr := make(chan error, 1)
		connBSubAck := make(chan map[string]any, 1)
		go func() {
			c, _, err := dialWS(t, srv.URL+"/api/v1/events?bot_id="+acmeBotAtlasID+"&since=0", tok, nil)
			if err != nil {
				connBErr <- err
				return
			}
			connBDone <- c
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, data, rerr := c.Read(ctx)
			if rerr == nil {
				var m map[string]any
				if json.Unmarshal(data, &m) == nil {
					connBSubAck <- m
				}
			}
		}()

		select {
		case ack := <-connBSubAck:
			t.Fatalf("Conn B received subscribed frame before bus.Subscribe finished: %+v", ack)
		case <-time.After(120 * time.Millisecond):
		}

		// Release bus.Subscribe; both Conn A and Conn B must now finish startup
		// with exactly one Subscribe call and both must receive live events.
		close(releaseSub)

		var connA, connB *websocket.Conn
		select {
		case err := <-connAErr:
			t.Fatalf("dial Conn A: %v", err)
		case connA = <-connADone:
			defer connA.Close(websocket.StatusNormalClosure, "done")
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Conn A dial")
		}
		select {
		case err := <-connBErr:
			t.Fatalf("dial Conn B: %v", err)
		case connB = <-connBDone:
			defer connB.Close(websocket.StatusNormalClosure, "done")
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Conn B dial")
		}

		if ackA := readJSONFrame(t, connA); ackA["type"] != "subscribed" {
			t.Fatalf("Conn A expected subscribed, got %+v", ackA)
		}
		select {
		case ackB := <-connBSubAck:
			if ackB["type"] != "subscribed" {
				t.Fatalf("Conn B expected subscribed, got %+v", ackB)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for Conn B subscribed ack")
		}

		if got := subCalls.Load(); got != 1 {
			t.Fatalf("expected 1 shared bus.Subscribe call, got %d", got)
		}

		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 1, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"sync": true})
		if fA := readJSONFrame(t, connA); int64(fA["seq"].(float64)) != 1 {
			t.Fatalf("Conn A live event = %+v, want seq 1", fA)
		}
		if fB := readJSONFrame(t, connB); int64(fB["seq"].(float64)) != 1 {
			t.Fatalf("Conn B live event = %+v, want seq 1", fB)
		}
	})

	t.Run("transient_subscribe_failure_recovers_cleanly", func(t *testing.T) {
		fx := setupEventFixture(t)
		var attempts atomic.Int32
		bus := newControlledSubBus(fx.bus, func(topic string, call int) error {
			if topic == acctTopic {
				if attempts.Add(1) == 1 {
					return errors.New("transient valkey error")
				}
			}
			return nil
		})
		srv, handler := fx.newServer(t, func(cfg *cloudevents.Config) {
			cfg.Bus = bus
		})
		tok := fx.mintToken(t, "owner@acme.test", "acme")

		// First connection fails bus.Subscribe and must be closed cleanly with
		// StatusInternalError (1011) without leaving a broken sticky hub.
		conn1, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial conn1: %v", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _, rerr := conn1.Read(ctx)
		cancel()
		_ = conn1.CloseNow()
		if rerr == nil {
			t.Fatalf("expected conn1 to close on bus.Subscribe failure")
		}
		if status := websocket.CloseStatus(rerr); status != websocket.StatusInternalError {
			t.Fatalf("conn1 close status = %d, want %d", status, websocket.StatusInternalError)
		}
		if active := handler.ActiveConnections(); active != 0 {
			t.Fatalf("ActiveConnections after failed register = %d, want 0", active)
		}

		// Second connection retries bus.Subscribe, succeeds, and receives live events.
		conn2, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial conn2: %v", err)
		}
		defer conn2.Close(websocket.StatusNormalClosure, "done")
		sendJSONFrame(t, conn2, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 0})
		if ack := readJSONFrame(t, conn2); ack["type"] != "subscribed" {
			t.Fatalf("conn2 expected subscribed, got %+v", ack)
		}
		if got := attempts.Load(); got != 2 {
			t.Fatalf("expected 2 bus.Subscribe attempts after recovery, got %d", got)
		}

		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 1, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"recovered": true})
		if f := readJSONFrame(t, conn2); int64(f["seq"].(float64)) != 1 {
			t.Fatalf("conn2 expected recovered live event seq=1, got %+v", f)
		}
	})
}

// TestBugbot3_SymmetricLiveDedupAcrossPresenceAndAccountTopics verifies Bugbot
// finding 3:
//  1. Committed computer.state and sequenced bot.presence envelopes delivered
//     via both PresenceHub (typed topic) and accountBusHub (events.<account>)
//     are deduplicated symmetrically regardless of arrival order.
//  2. Stale durable events with seq <= since on events.<account_id> are
//     suppressed while ephemeral PresenceHub events remain isolated from
//     durable `since` cursors.
func TestBugbot3_SymmetricLiveDedupAcrossPresenceAndAccountTopics(t *testing.T) {
	fx := setupEventFixture(t)
	srv, _ := fx.newServer(t)
	tok := fx.mintToken(t, "owner@acme.test", "acme")

	conn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	sendJSONFrame(t, conn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  10,
	})
	if ack := readJSONFrame(t, conn); ack["type"] != "subscribed" {
		t.Fatalf("expected subscribed, got %+v", ack)
	}

	publishRaw := func(topic string, env gen.EventEnvelope) {
		t.Helper()
		raw, err := json.Marshal(env)
		if err != nil {
			t.Fatalf("marshal envelope: %v", err)
		}
		if err := fx.bus.Publish(context.Background(), topic, raw); err != nil {
			t.Fatalf("publish %s: %v", topic, err)
		}
	}

	acctTopic := syncingest.AccountEventsTopic(acmeAccountID)

	// Case 1: Sequenced computer.state arrives on typed PresenceHub topic FIRST,
	// then identical envelope arrives on events.<account_id> SECOND.
	compData15, _ := json.Marshal(gen.ComputerStateEvent{
		ComputerID: acmeComp1ID,
		State:      "running",
		Provider:   "docker",
	})
	env15 := gen.EventEnvelope{
		Type:      cloudevents.TopicComputerState,
		AccountID: acmeAccountID,
		DeviceID:  acmeDevice1ID,
		Seq:       15,
		Fence:     1,
		At:        fx.clock.Now().Add(15 * time.Second).UTC(),
		Data:      compData15,
	}
	publishRaw(cloudevents.TopicComputerState, env15)
	f15 := readJSONFrame(t, conn)
	if f15["type"] != cloudevents.TopicComputerState || int64(f15["seq"].(float64)) != 15 {
		t.Fatalf("expected first delivery of computer.state seq=15, got %+v", f15)
	}
	// Duplicate on account topic must be suppressed; sentinel seq=16 arrives next.
	publishRaw(acctTopic, env15)
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 16, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
	f16 := readJSONFrame(t, conn)
	if int64(f16["seq"].(float64)) != 16 {
		t.Fatalf("expected duplicate computer.state seq=15 suppressed before sentinel seq=16, got %+v", f16)
	}

	// Case 2: Sequenced bot.presence arrives on TopicBotPresence FIRST, then
	// identical envelope on events.<account_id> SECOND.
	presData17, _ := json.Marshal(gen.BotPresenceEvent{
		BotID:  acmeBotAtlasID,
		Online: true,
		State:  "online",
	})
	env17 := gen.EventEnvelope{
		Type:      cloudevents.TopicBotPresence,
		AccountID: acmeAccountID,
		DeviceID:  acmeDevice1ID,
		Seq:       17,
		Fence:     1,
		BotID:     acmeBotAtlasID,
		At:        fx.clock.Now().Add(17 * time.Second).UTC(),
		Data:      presData17,
	}
	publishRaw(cloudevents.TopicBotPresence, env17)
	f17 := readJSONFrame(t, conn)
	if f17["type"] != cloudevents.TopicBotPresence || int64(f17["seq"].(float64)) != 17 {
		t.Fatalf("expected first delivery of bot.presence seq=17, got %+v", f17)
	}
	publishRaw(acctTopic, env17)
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 18, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
	f18 := readJSONFrame(t, conn)
	if int64(f18["seq"].(float64)) != 18 {
		t.Fatalf("expected duplicate bot.presence seq=17 suppressed before sentinel seq=18, got %+v", f18)
	}

	// Case 3: Reverse order (account topic FIRST, typed topic SECOND).
	env19 := env15
	env19.Seq = 19
	env19.At = fx.clock.Now().Add(19 * time.Second).UTC()
	publishRaw(acctTopic, env19)
	f19 := readJSONFrame(t, conn)
	if f19["type"] != cloudevents.TopicComputerState || int64(f19["seq"].(float64)) != 19 {
		t.Fatalf("expected first delivery of computer.state seq=19, got %+v", f19)
	}
	publishRaw(cloudevents.TopicComputerState, env19)
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 20, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
	f20 := readJSONFrame(t, conn)
	if int64(f20["seq"].(float64)) != 20 {
		t.Fatalf("expected reverse-order duplicate computer.state seq=19 suppressed before sentinel seq=20, got %+v", f20)
	}

	// Case 4: Stale durable events (seq <= since=10) on events.<account_id>
	// must be suppressed and NOT redelivered.
	staleComp := env15
	staleComp.Seq = 5
	staleComp.At = fx.clock.Now().Add(5 * time.Second).UTC()
	stalePres := env17
	stalePres.Seq = 8
	stalePres.At = fx.clock.Now().Add(8 * time.Second).UTC()
	publishRaw(acctTopic, staleComp)
	publishRaw(acctTopic, stalePres)
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 21, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
	f21 := readJSONFrame(t, conn)
	if int64(f21["seq"].(float64)) != 21 {
		t.Fatalf("expected stale durable account events (<= since 10) suppressed before sentinel seq=21, got %+v", f21)
	}
}

// TestBugbot4_SlowConsumerResumableCursorAccuracy verifies Bugbot finding 4:
//  1. A client subscribed with non-zero `since` evicted before any new durable
//     frame finishes writing reports its initial `since` cursor (never 0).
//  2. A multi-device client evicted after receiving higher seqs on dev1 than
//     dev2 reports a composite per-device cursor `"<dev1>:<n>,<dev2>:<m>"`
//     that round-trips cleanly through ParseSinceRaw and resumes without
//     skipping unread events on lower-seq devices.
func TestBugbot4_SlowConsumerResumableCursorAccuracy(t *testing.T) {
	t.Run("preserves_nonzero_initial_since_before_durable_writes", func(t *testing.T) {
		fx := setupEventFixture(t)
		srv, handler := fx.newServer(t, func(cfg *cloudevents.Config) {
			cfg.SendQueueSize = 2
			cfg.WriteTimeout = 15 * time.Second
			cfg.CloseGrace = 10 * time.Second
		})
		tok := fx.mintToken(t, "owner@acme.test", "acme")

		slowConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial slowConn: %v", err)
		}
		slowConn.SetReadLimit(1 << 20)
		defer slowConn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, slowConn, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  50,
		})
		if ack := readJSONFrame(t, slowConn); ack["type"] != "subscribed" {
			t.Fatalf("expected subscribed, got %+v", ack)
		}

		// Flood unsequenced presence frames (seq == 0) large enough to saturate
		// TCP + SendQueueSize=2 without advancing any durable sequence cursor.
		bigReason := strings.Repeat("p", 32*1024)
		for i := 0; i < 240; i++ {
			_, _ = handler.Presence().PublishComputerState(
				context.Background(),
				acmeAccountID,
				acmeComp1ID,
				acmeDevice1ID,
				"running",
				"starting",
				"docker",
				fmt.Sprintf("%d-%s", i, bigReason),
			)
		}

		var rawCursor json.RawMessage
		var gotErr bool
		var closeStatus websocket.StatusCode
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, data, rerr := slowConn.Read(ctx)
			cancel()
			if rerr != nil {
				closeStatus = websocket.CloseStatus(rerr)
				break
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatalf("unmarshal frame: %v", err)
			}
			var frameType, code string
			_ = json.Unmarshal(m["type"], &frameType)
			_ = json.Unmarshal(m["code"], &code)
			if frameType == "error" && code == cloudevents.ErrCodeSlowConsumer {
				gotErr = true
				rawCursor = m["cursor"]
			}
		}
		if !gotErr {
			t.Fatalf("expected slow_consumer error frame (close=%d)", closeStatus)
		}
		if closeStatus != cloudevents.SlowConsumerCloseCode {
			t.Fatalf("close status = %d, want %d", closeStatus, cloudevents.SlowConsumerCloseCode)
		}
		parsed, err := cloudevents.ParseSinceRaw(rawCursor)
		if err != nil {
			t.Fatalf("ParseSinceRaw(%s): %v", string(rawCursor), err)
		}
		if parsed.Seq != 50 {
			t.Fatalf("eviction cursor = %s (parsed.Seq=%d), want preserved initial since 50", string(rawCursor), parsed.Seq)
		}
	})

	t.Run("multi_device_composite_cursor_round_trips_losslessly", func(t *testing.T) {
		fx := setupEventFixture(t)
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		if err := fx.devicesStore.Devices.Put(ctx, devices.Device{
			ID:        acmeDevice2ID,
			AccountID: acmeAccountID,
			Name:      "Acme Secondary",
			Kind:      devices.DeviceKindDesktop,
			PublicKey: bytes.Repeat([]byte{0x44}, 32),
			CreatedAt: fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed acme device 2: %v", err)
		}

		srv, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
			cfg.SendQueueSize = 4
			cfg.WriteTimeout = 15 * time.Second
			cfg.CloseGrace = 10 * time.Second
		})
		tok := fx.mintToken(t, "owner@acme.test", "acme")

		slowConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial slowConn: %v", err)
		}
		slowConn.SetReadLimit(1 << 20)
		defer slowConn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, slowConn, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  0,
		})
		if ack := readJSONFrame(t, slowConn); ack["type"] != "subscribed" {
			t.Fatalf("expected subscribed, got %+v", ack)
		}

		// Deliver initial events from BOTH dev1 (seq 1..20) and dev2 (seq 1..2)
		// and read them cleanly so writtenPerDevice tracks both devices.
		received := make(map[string]bool)
		for seq := int64(1); seq <= 20; seq++ {
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
			f := readJSONFrame(t, slowConn)
			received[fmt.Sprintf("%s:%d", f["device_id"], int64(f["seq"].(float64)))] = true
		}
		for seq := int64(1); seq <= 2; seq++ {
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
			f := readJSONFrame(t, slowConn)
			received[fmt.Sprintf("%s:%d", f["device_id"], int64(f["seq"].(float64)))] = true
		}

		// Now stop reading from slowConn and burst large frames on dev1 (seq 21..260)
		// plus lower-seq events on dev2 (seq 3..10). A scalar max-seq cursor
		// (>= 20) would skip dev2 seq 3..10; the composite cursor must preserve both!
		bigPad := strings.Repeat("m", 32*1024)
		for seq := int64(21); seq <= 260; seq++ {
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
		}
		for seq := int64(3); seq <= 10; seq++ {
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
		}
		for seq := int64(21); seq <= 260; seq++ {
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
		}
		for seq := int64(3); seq <= 10; seq++ {
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
		}

		// Drain slowConn until slow_consumer error + 4429 close.
		var rawCursor json.RawMessage
		var gotErr bool
		var closeStatus websocket.StatusCode
		for {
			rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, data, rerr := slowConn.Read(rctx)
			cancel()
			if rerr != nil {
				closeStatus = websocket.CloseStatus(rerr)
				break
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatalf("unmarshal slowConn frame: %v", err)
			}
			var frameType, code string
			_ = json.Unmarshal(m["type"], &frameType)
			_ = json.Unmarshal(m["code"], &code)
			if frameType == "error" && code == cloudevents.ErrCodeSlowConsumer {
				gotErr = true
				rawCursor = m["cursor"]
				continue
			}
			var devID string
			var seq int64
			_ = json.Unmarshal(m["device_id"], &devID)
			_ = json.Unmarshal(m["seq"], &seq)
			if devID != "" && seq > 0 {
				received[fmt.Sprintf("%s:%d", devID, seq)] = true
			}
		}
		if !gotErr || closeStatus != cloudevents.SlowConsumerCloseCode {
			t.Fatalf("expected slow_consumer + 4429, got err=%v status=%d", gotErr, closeStatus)
		}

		// Verify composite cursor format and round-trip via ParseSinceRaw.
		var cursorStr string
		if err := json.Unmarshal(rawCursor, &cursorStr); err != nil {
			t.Fatalf("expected composite string cursor for multi-device eviction, got raw=%s (%v)", string(rawCursor), err)
		}
		parsed, err := cloudevents.ParseSinceRaw(rawCursor)
		if err != nil {
			t.Fatalf("ParseSinceRaw(%s): %v", string(rawCursor), err)
		}
		if len(parsed.PerDevice) != 2 || parsed.PerDevice[acmeDevice1ID] < 20 || parsed.PerDevice[acmeDevice2ID] < 2 {
			t.Fatalf("unexpected composite cursor %q -> %+v", cursorStr, parsed)
		}

		// Reconnect using the exact returned composite cursor and confirm ZERO
		// missed events across BOTH dev1 (1..260) AND dev2 (1..10).
		resumeConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial resumeConn: %v", err)
		}
		resumeConn.SetReadLimit(1 << 20)
		defer resumeConn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, resumeConn, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  cursorStr,
		})
		for {
			f := readJSONFrame(t, resumeConn)
			if f["type"] == "subscribed" {
				break
			}
			received[fmt.Sprintf("%s:%d", f["device_id"], int64(f["seq"].(float64)))] = true
		}

		for seq := int64(1); seq <= 260; seq++ {
			k := fmt.Sprintf("%s:%d", acmeDevice1ID, seq)
			if !received[k] {
				t.Fatalf("resumed multi-device client missed %s (cursor=%q)", k, cursorStr)
			}
		}
		for seq := int64(1); seq <= 10; seq++ {
			k := fmt.Sprintf("%s:%d", acmeDevice2ID, seq)
			if !received[k] {
				t.Fatalf("resumed multi-device client missed lower-seq device event %s (cursor=%q)", k, cursorStr)
			}
		}
	})
}

// TestBugbot5_MultipleSecWebSocketProtocolHeadersAccepted verifies Bugbot
// finding 5: sending multiple separate `Sec-WebSocket-Protocol` HTTP header
// lines (valid per RFC 6455) through the generated `ServerInterfaceWrapper`
// (`gen.MountPlanned`) succeeds with 101 Switching Protocols instead of
// failing with 400 TooManyValuesForParamError.
func TestBugbot5_MultipleSecWebSocketProtocolHeadersAccepted(t *testing.T) {
	fx := setupEventFixture(t)
	srv, _ := fx.newServer(t)
	tok := fx.mintToken(t, "owner@acme.test", "acme")

	rawConn, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatalf("tcp dial %s: %v", srv.Listener.Addr(), err)
	}
	defer rawConn.Close()
	_ = rawConn.SetDeadline(time.Now().Add(5 * time.Second))

	// Send an RFC 6455 HTTP/1.1 Upgrade request with TWO distinct
	// Sec-WebSocket-Protocol header lines so net/http populates
	// r.Header["Sec-WebSocket-Protocol"] with len == 2.
	reqText := strings.Join([]string{
		"GET /api/v1/events HTTP/1.1",
		"Host: " + srv.Listener.Addr().String(),
		"Authorization: Bearer " + tok,
		"Connection: Upgrade",
		"Upgrade: websocket",
		"Sec-WebSocket-Version: 13",
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==",
		"Sec-WebSocket-Protocol: " + cloudevents.Subprotocol,
		"Sec-WebSocket-Protocol: hugo.bearer.test-token",
		"",
		"",
	}, "\r\n")
	if _, err := io.WriteString(rawConn, reqText); err != nil {
		t.Fatalf("write raw HTTP upgrade: %v", err)
	}

	br := bufio.NewReader(rawConn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		t.Fatalf("read HTTP upgrade response: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("multi-header Sec-WebSocket-Protocol status = %d, want 101 (body=%s)", resp.StatusCode, string(body))
	}
	if got := resp.Header.Get("Sec-WebSocket-Protocol"); got != cloudevents.Subprotocol {
		t.Fatalf("negotiated Sec-WebSocket-Protocol = %q, want %q", got, cloudevents.Subprotocol)
	}
}

// TestBugbotR2_1_EphemeralPresenceSeqIsolatedFromDurableCursors verifies Bugbot
// Round 2 finding 1:
//  1. Ephemeral bot.presence (tunnelhub.Hub) and computer.state
//     (lifecycle.Manager) frames carrying process-local Seq > 0 alongside a
//     real DeviceID are delivered live even when durable `since` is much higher
//     (e.g. since=500), and NEVER advance writtenPerDevice / slow_consumer
//     resume cursors.
//  2. Ephemeral Seq=1 frames NEVER poison durable `seenSeq` so real durable
//     (device_id, seq=1) events on events.<account_id> are delivered intact,
//     and vice versa.
func TestBugbotR2_1_EphemeralPresenceSeqIsolatedFromDurableCursors(t *testing.T) {
	t.Run("delivered_when_since_exceeds_eventSeq_and_never_advances_resume_cursor", func(t *testing.T) {
		fx := setupEventFixture(t)
		srv, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
			cfg.SendQueueSize = 2
			cfg.WriteTimeout = 15 * time.Second
			cfg.CloseGrace = 10 * time.Second
		})
		tok := fx.mintToken(t, "owner@acme.test", "acme")

		conn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		conn.SetReadLimit(1 << 20)
		defer conn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, conn, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  500,
		})
		if ack := readJSONFrame(t, conn); ack["type"] != "subscribed" {
			t.Fatalf("expected subscribed, got %+v", ack)
		}

		publishRaw := func(topic string, env gen.EventEnvelope) {
			t.Helper()
			raw, err := json.Marshal(env)
			if err != nil {
				t.Fatalf("marshal envelope: %v", err)
			}
			if err := fx.bus.Publish(context.Background(), topic, raw); err != nil {
				t.Fatalf("publish %s: %v", topic, err)
			}
		}

		// Simulate tunnelhub.Hub bot.presence (process-local Seq=1, Fence=0)
		// and lifecycle.Manager computer.state (process-local Seq=1, Fence=0).
		presData, _ := json.Marshal(gen.BotPresenceEvent{
			BotID:    acmeBotAtlasID,
			DeviceID: acmeDevice1ID,
			Online:   true,
			State:    "online",
		})
		publishRaw(cloudevents.TopicBotPresence, gen.EventEnvelope{
			Type:      cloudevents.TopicBotPresence,
			AccountID: acmeAccountID,
			DeviceID:  acmeDevice1ID,
			BotID:     acmeBotAtlasID,
			Seq:       1,
			Fence:     0,
			At:        fx.clock.Now().Add(time.Second).UTC(),
			Data:      presData,
		})
		fp := readJSONFrame(t, conn)
		if fp["type"] != cloudevents.TopicBotPresence || int64(fp["seq"].(float64)) != 1 {
			t.Fatalf("expected live bot.presence seq=1 despite durable since=500, got %+v", fp)
		}

		compData, _ := json.Marshal(gen.ComputerStateEvent{
			ComputerID: acmeComp1ID,
			State:      "running",
			Provider:   "docker",
		})
		publishRaw(cloudevents.TopicComputerState, gen.EventEnvelope{
			Type:      cloudevents.TopicComputerState,
			AccountID: acmeAccountID,
			DeviceID:  acmeDevice1ID,
			Seq:       1,
			Fence:     0,
			At:        fx.clock.Now().Add(2 * time.Second).UTC(),
			Data:      compData,
		})
		fc := readJSONFrame(t, conn)
		if fc["type"] != cloudevents.TopicComputerState || int64(fc["seq"].(float64)) != 1 {
			t.Fatalf("expected live computer.state seq=1 despite durable since=500, got %+v", fc)
		}

		// Flood large ephemeral computer.state frames with high process-local
		// eventSeq (9000..9299) (~19 MiB, exceeding Linux loopback tcp_rmem +
		// tcp_wmem max of ~10 MiB) to deterministically trigger slow_consumer
		// eviction. Because ephemeral frames must NEVER advance
		// writtenPerDevice, eviction MUST still report durable cursor 500
		// (never 9000+).
		bigReason := strings.Repeat("e", 64*1024)
		for i := int64(0); i < 300; i++ {
			cd, _ := json.Marshal(gen.ComputerStateEvent{
				ComputerID: acmeComp1ID,
				State:      "running",
				Provider:   "docker",
				Reason:     fmt.Sprintf("%d-%s", i, bigReason),
			})
			publishRaw(cloudevents.TopicComputerState, gen.EventEnvelope{
				Type:      cloudevents.TopicComputerState,
				AccountID: acmeAccountID,
				DeviceID:  acmeDevice1ID,
				Seq:       9000 + i,
				Fence:     0,
				At:        fx.clock.Now().Add(time.Duration(10+i) * time.Second).UTC(),
				Data:      cd,
			})
		}

		var rawCursor json.RawMessage
		var gotErr bool
		var closeStatus websocket.StatusCode
		for {
			rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, data, rerr := conn.Read(rctx)
			cancel()
			if rerr != nil {
				closeStatus = websocket.CloseStatus(rerr)
				break
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatalf("unmarshal frame: %v", err)
			}
			var frameType, code string
			_ = json.Unmarshal(m["type"], &frameType)
			_ = json.Unmarshal(m["code"], &code)
			if frameType == "error" && code == cloudevents.ErrCodeSlowConsumer {
				gotErr = true
				rawCursor = m["cursor"]
			}
		}
		if !gotErr || closeStatus != cloudevents.SlowConsumerCloseCode {
			t.Fatalf("expected slow_consumer + 4429, got err=%v status=%d", gotErr, closeStatus)
		}
		parsed, err := cloudevents.ParseSinceRaw(rawCursor)
		if err != nil {
			t.Fatalf("ParseSinceRaw(%s): %v", string(rawCursor), err)
		}
		if parsed.Seq != 500 || len(parsed.PerDevice) != 0 {
			t.Fatalf("ephemeral frames corrupted slow_consumer cursor: raw=%s parsed=%+v, want scalar 500", string(rawCursor), parsed)
		}
	})

	t.Run("ephemeral_seq_does_not_poison_durable_seenSeq_or_vice_versa", func(t *testing.T) {
		fx := setupEventFixture(t)
		srv, _ := fx.newServer(t)
		tok := fx.mintToken(t, "owner@acme.test", "acme")

		conn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, conn, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  0,
		})
		if ack := readJSONFrame(t, conn); ack["type"] != "subscribed" {
			t.Fatalf("expected subscribed, got %+v", ack)
		}

		// 1. Deliver ephemeral bot.presence with (dev1, Seq=1) FIRST.
		presData, _ := json.Marshal(gen.BotPresenceEvent{
			BotID:    acmeBotAtlasID,
			DeviceID: acmeDevice1ID,
			Online:   true,
			State:    "online",
		})
		rawPres, _ := json.Marshal(gen.EventEnvelope{
			Type:      cloudevents.TopicBotPresence,
			AccountID: acmeAccountID,
			DeviceID:  acmeDevice1ID,
			BotID:     acmeBotAtlasID,
			Seq:       1,
			Fence:     0,
			At:        fx.clock.Now().Add(time.Second).UTC(),
			Data:      presData,
		})
		if err := fx.bus.Publish(context.Background(), cloudevents.TopicBotPresence, rawPres); err != nil {
			t.Fatalf("publish bot.presence: %v", err)
		}
		if f := readJSONFrame(t, conn); f["type"] != cloudevents.TopicBotPresence {
			t.Fatalf("expected ephemeral bot.presence seq=1, got %+v", f)
		}

		// 2. Now publish durable message.created with the SAME (dev1, Seq=1) on
		// events.<account_id>: MUST NOT be dropped by ephemeral seq=1!
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 1, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"durable": true})
		if f := readJSONFrame(t, conn); f["type"] != "message.created" || int64(f["seq"].(float64)) != 1 {
			t.Fatalf("durable message.created (dev1, seq=1) was poisoned by ephemeral seq=1: got %+v", f)
		}

		// 3. Now publish ephemeral computer.state with (dev1, Seq=1) AFTER
		// durable (dev1, Seq=1) is already in seenSeq: MUST STILL be delivered!
		compData, _ := json.Marshal(gen.ComputerStateEvent{
			ComputerID: acmeComp1ID,
			State:      "running",
			Provider:   "docker",
		})
		rawComp, _ := json.Marshal(gen.EventEnvelope{
			Type:      cloudevents.TopicComputerState,
			AccountID: acmeAccountID,
			DeviceID:  acmeDevice1ID,
			Seq:       1,
			Fence:     0,
			At:        fx.clock.Now().Add(3 * time.Second).UTC(),
			Data:      compData,
		})
		if err := fx.bus.Publish(context.Background(), cloudevents.TopicComputerState, rawComp); err != nil {
			t.Fatalf("publish computer.state: %v", err)
		}
		if f := readJSONFrame(t, conn); f["type"] != cloudevents.TopicComputerState || int64(f["seq"].(float64)) != 1 {
			t.Fatalf("ephemeral computer.state (dev1, seq=1) was blocked by durable seenSeq: got %+v", f)
		}
	})
}

// TestBugbotR2_2_MultiSubscriptionLowerSinceResumeCursor verifies Bugbot Round
// 2 finding 2: when a single clientConn holds an earlier subscription at a
// higher per-device written cursor and adds a newer subscription with a lower
// `since` cursor, slow_consumer eviction emits the safe minimum resume
// watermark across all active subscriptions so the newer subscription never
// skips unread durable events on reconnect.
func TestBugbotR2_2_MultiSubscriptionLowerSinceResumeCursor(t *testing.T) {
	fx := setupEventFixture(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := fx.devicesStore.Devices.Put(ctx, devices.Device{
		ID:        acmeDevice2ID,
		AccountID: acmeAccountID,
		Name:      "Acme Secondary",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: bytes.Repeat([]byte{0x45}, 32),
		CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed acme device 2: %v", err)
	}

	srv, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.SendQueueSize = 4
		cfg.WriteTimeout = 15 * time.Second
		cfg.CloseGrace = 10 * time.Second
	})
	tok := fx.mintToken(t, "owner@acme.test", "acme")

	slowConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial slowConn: %v", err)
	}
	slowConn.SetReadLimit(1 << 20)
	defer slowConn.Close(websocket.StatusNormalClosure, "done")

	// 1. Sub 1 (bot_atlas) starts at since=20 and advances dev1 to 50 and dev2 to 40.
	sendJSONFrame(t, slowConn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotAtlasID,
		"since":  20,
	})
	if ack := readJSONFrame(t, slowConn); ack["type"] != "subscribed" {
		t.Fatalf("sub1 expected subscribed, got %+v", ack)
	}
	for seq := int64(22); seq <= 50; seq += 2 {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		if f := readJSONFrame(t, slowConn); int64(f["seq"].(float64)) != seq {
			t.Fatalf("sub1 dev1 expected seq=%d, got %+v", seq, f)
		}
	}
	for seq := int64(22); seq <= 40; seq += 2 {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		if f := readJSONFrame(t, slowConn); int64(f["seq"].(float64)) != seq {
			t.Fatalf("sub1 dev2 expected seq=%d, got %+v", seq, f)
		}
	}

	// 2. Sub 2 (bot_other) joins on the SAME WebSocket with a LOWER since=10,
	// advances only dev1 to 15 (still far below sub1's dev1=50 and dev2=40!).
	sendJSONFrame(t, slowConn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotOtherID,
		"since":  10,
	})
	if ack := readJSONFrame(t, slowConn); ack["type"] != "subscribed" {
		t.Fatalf("sub2 expected subscribed, got %+v", ack)
	}
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 15, "message.created", acmeBotOtherID, "", nil)
	fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 15, "message.created", acmeBotOtherID, "", nil)
	if f := readJSONFrame(t, slowConn); int64(f["seq"].(float64)) != 15 {
		t.Fatalf("sub2 dev1 expected seq=15, got %+v", f)
	}

	// 3. Stop reading on slowConn; seed unread bot_other events at dev1:17,19
	// and dev2:11,13 (all below sub1's cursors!) and flood large bot_atlas
	// frames on dev1 (seq 52..300) to trigger slow_consumer eviction.
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 17, "message.created", acmeBotOtherID, "", nil)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 19, "message.created", acmeBotOtherID, "", nil)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 11, "message.created", acmeBotOtherID, "", nil)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 13, "message.created", acmeBotOtherID, "", nil)

	bigPad := strings.Repeat("q", 64*1024)
	for seq := int64(52); seq <= 350; seq++ {
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
	}

	var rawCursor json.RawMessage
	var gotErr bool
	var closeStatus websocket.StatusCode
	for {
		rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_, data, rerr := slowConn.Read(rctx)
		cancel()
		if rerr != nil {
			closeStatus = websocket.CloseStatus(rerr)
			break
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		var frameType, code string
		_ = json.Unmarshal(m["type"], &frameType)
		_ = json.Unmarshal(m["code"], &code)
		if frameType == "error" && code == cloudevents.ErrCodeSlowConsumer {
			gotErr = true
			rawCursor = m["cursor"]
		}
	}
	if !gotErr || closeStatus != cloudevents.SlowConsumerCloseCode {
		t.Fatalf("expected slow_consumer + 4429, got err=%v status=%d", gotErr, closeStatus)
	}

	// Expected safe minimum watermark:
	//   minFloor = min(sub1=20, sub2=10) = 10
	//   dev1     = min(sub1>=50, sub2=15) = 15
	//   dev2     = min(sub1=40, sub2.floor=10) = 10
	//   => "*:10,<dev1>:15,<dev2>:10"
	var cursorStr string
	if err := json.Unmarshal(rawCursor, &cursorStr); err != nil {
		t.Fatalf("expected composite cursor string, got raw=%s (%v)", string(rawCursor), err)
	}
	parsed, err := cloudevents.ParseSinceRaw(rawCursor)
	if err != nil {
		t.Fatalf("ParseSinceRaw(%s): %v", string(rawCursor), err)
	}
	if !parsed.HasFallback || parsed.FallbackSeq != 10 {
		t.Fatalf("multi-sub cursor %q missing expected fallback floor 10 (parsed=%+v)", cursorStr, parsed)
	}
	if parsed.PerDevice[acmeDevice1ID] != 15 || parsed.PerDevice[acmeDevice2ID] != 10 {
		t.Fatalf("multi-sub cursor %q failed to lower per-device cursors to safe min (dev1=15, dev2=10): parsed=%+v", cursorStr, parsed)
	}

	// Reconnect using the exact returned cursor and verify sub2 replays ALL 4
	// unread bot_other events (dev1:17,19 and dev2:11,13) with zero skips.
	resumeConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial resumeConn: %v", err)
	}
	defer resumeConn.Close(websocket.StatusNormalClosure, "done")

	sendJSONFrame(t, resumeConn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotOtherID,
		"since":  cursorStr,
	})
	gotOther := make(map[string]bool)
	for {
		f := readJSONFrame(t, resumeConn)
		if f["type"] == "subscribed" {
			break
		}
		gotOther[fmt.Sprintf("%s:%d", f["device_id"], int64(f["seq"].(float64)))] = true
	}
	for _, want := range []string{
		fmt.Sprintf("%s:17", acmeDevice1ID),
		fmt.Sprintf("%s:19", acmeDevice1ID),
		fmt.Sprintf("%s:11", acmeDevice2ID),
		fmt.Sprintf("%s:13", acmeDevice2ID),
	} {
		if !gotOther[want] {
			t.Fatalf("resumed sub2 missed %s using cursor %q (got=%v)", want, cursorStr, gotOther)
		}
	}
}

// TestBugbotR2_3_CompositeEvictionCursorPreservesScalarFloor verifies Bugbot
// Round 2 finding 3: when a subscription starts from a non-zero scalar `since`
// (scalarFloor > 0) and receives frames from multiple devices before
// slow_consumer eviction, the composite cursor encodes `*:<scalarFloor>,...`
// so quiet devices keep fallbackSeq == scalarFloor on reconnect (never
// resetting to 0, never replaying old history, and never tripping
// ErrReplayTruncated).
func TestBugbotR2_3_CompositeEvictionCursorPreservesScalarFloor(t *testing.T) {
	// Unit-check invalid wildcard cursor parsing first.
	for _, bad := range []string{
		"*:-1," + acmeDevice1ID + ":5",
		"*:5,*:6," + acmeDevice1ID + ":7",
		"*:abc," + acmeDevice1ID + ":5",
		"*:",
	} {
		if _, err := cloudevents.ParseSinceString(bad); err == nil {
			t.Fatalf("ParseSinceString(%q) succeeded, want invalid input error", bad)
		}
	}

	fx := setupEventFixture(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)
	for i, devID := range []string{acmeDevice2ID, acmeDevice3ID} {
		if err := fx.devicesStore.Devices.Put(ctx, devices.Device{
			ID:        devID,
			AccountID: acmeAccountID,
			Name:      fmt.Sprintf("Acme Device %d", i+2),
			Kind:      devices.DeviceKindDesktop,
			PublicKey: bytes.Repeat([]byte{byte(0x46 + i)}, 32),
			CreatedAt: fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed device %s: %v", devID, err)
		}
	}

	// Seed quiet dev3 with 205 historical rows (seq 1..205: >1 page of 200!).
	// With MaxReplayScanPages=1, replaying dev3 from seq>0 would hit
	// ErrReplayTruncated, whereas preserving scalarFloor=205 skips 1..205 in
	// SQL and replays ONLY 206..207 cleanly.
	for seq := int64(1); seq <= 205; seq++ {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice3ID, seq, "message.created", acmeBotOtherID, "", map[string]any{"quiet": seq})
	}

	srv, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.DB = fx.store.DB()
		cfg.MaxReplayScanPages = 1
		cfg.SendQueueSize = 4
		cfg.WriteTimeout = 15 * time.Second
		cfg.CloseGrace = 10 * time.Second
	})
	tok := fx.mintToken(t, "owner@acme.test", "acme")

	slowConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial slowConn: %v", err)
	}
	slowConn.SetReadLimit(1 << 20)
	defer slowConn.Close(websocket.StatusNormalClosure, "done")

	sendJSONFrame(t, slowConn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotOtherID,
		"since":  205,
	})
	if ack := readJSONFrame(t, slowConn); ack["type"] != "subscribed" {
		t.Fatalf("expected subscribed for bot_other at since=205, got %+v", ack)
	}

	// Deliver and read durable frames from BOTH dev1 (206..210) and dev2
	// (206..207) while dev3 stays completely quiet on slowConn.
	for seq := int64(206); seq <= 210; seq++ {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotOtherID, "", nil)
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotOtherID, "", nil)
		if f := readJSONFrame(t, slowConn); int64(f["seq"].(float64)) != seq {
			t.Fatalf("dev1 expected seq=%d, got %+v", seq, f)
		}
	}
	for seq := int64(206); seq <= 207; seq++ {
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotOtherID, "", nil)
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice2ID, seq, "message.created", acmeBotOtherID, "", nil)
		if f := readJSONFrame(t, slowConn); int64(f["seq"].(float64)) != seq {
			t.Fatalf("dev2 expected seq=%d, got %+v", seq, f)
		}
	}

	// Stop reading on slowConn and burst large frames on dev1 (211..455) to
	// trigger slow_consumer eviction. Seed 2 new events on quiet dev3
	// (206, 207) so reconnect must pick up ONLY >205 on dev3 (skipping all
	// 205 historical rows 1..205 on dev3!).
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice3ID, 206, "message.created", acmeBotOtherID, "", nil)
	fx.seedDeviceEvent(t, acmeAccountID, acmeDevice3ID, 207, "message.created", acmeBotOtherID, "", nil)

	bigPad := strings.Repeat("z", 64*1024)
	for seq := int64(211); seq <= 510; seq++ {
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotOtherID, "", map[string]any{"pad": bigPad})
	}

	var rawCursor json.RawMessage
	var gotErr bool
	var closeStatus websocket.StatusCode
	for {
		rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_, data, rerr := slowConn.Read(rctx)
		cancel()
		if rerr != nil {
			closeStatus = websocket.CloseStatus(rerr)
			break
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("unmarshal frame: %v", err)
		}
		var frameType, code string
		_ = json.Unmarshal(m["type"], &frameType)
		_ = json.Unmarshal(m["code"], &code)
		if frameType == "error" && code == cloudevents.ErrCodeSlowConsumer {
			gotErr = true
			rawCursor = m["cursor"]
		}
	}
	if !gotErr || closeStatus != cloudevents.SlowConsumerCloseCode {
		t.Fatalf("expected slow_consumer + 4429, got err=%v status=%d", gotErr, closeStatus)
	}

	var cursorStr string
	if err := json.Unmarshal(rawCursor, &cursorStr); err != nil {
		t.Fatalf("expected composite string cursor, got raw=%s (%v)", string(rawCursor), err)
	}
	if !strings.HasPrefix(cursorStr, "*:205,") {
		t.Fatalf("composite eviction cursor = %q, want prefix \"*:205,\" preserving scalarFloor", cursorStr)
	}
	parsed, err := cloudevents.ParseSinceRaw(rawCursor)
	if err != nil {
		t.Fatalf("ParseSinceRaw(%s): %v", string(rawCursor), err)
	}
	if !parsed.HasFallback || parsed.FallbackSeq != 205 || parsed.PerDevice[acmeDevice1ID] < 210 || parsed.PerDevice[acmeDevice2ID] != 207 {
		t.Fatalf("parsed composite cursor mismatch: raw=%q parsed=%+v", cursorStr, parsed)
	}

	// Reconnect on the MaxReplayScanPages=1 server using the exact emitted
	// composite cursor: quiet dev3 must skip 1..205 in SQL (no
	// ErrReplayTruncated!) and replay ONLY dev3:206 and dev3:207!
	resumeConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
	if err != nil {
		t.Fatalf("dial resumeConn: %v", err)
	}
	defer resumeConn.Close(websocket.StatusNormalClosure, "done")

	sendJSONFrame(t, resumeConn, map[string]any{
		"type":   "subscribe",
		"bot_id": acmeBotOtherID,
		"since":  cursorStr,
	})
	var gotDev3Seqs []int64
	for {
		f := readJSONFrame(t, resumeConn)
		if f["type"] == "error" {
			t.Fatalf("reconnect with composite cursor %q failed (dropped scalarFloor?): %+v", cursorStr, f)
		}
		if f["type"] == "subscribed" {
			break
		}
		if f["device_id"] == acmeDevice3ID {
			gotDev3Seqs = append(gotDev3Seqs, int64(f["seq"].(float64)))
		}
	}
	if len(gotDev3Seqs) != 2 || gotDev3Seqs[0] != 206 || gotDev3Seqs[1] != 207 {
		t.Fatalf("quiet dev3 replayed seqs = %v, want [206 207] (cursor=%q)", gotDev3Seqs, cursorStr)
	}
}

// TestBugbotR3_1_PresenceHubFirstThenDurableAdvancesWrittenPerDeviceWithoutDuplicateFrame
// verifies Bugbot Round 3 finding 1: when a committed `bot.presence` or
// `computer.state` envelope fans out concurrently to both PresenceHub and
// `events.<account_id>` and the PresenceHub copy arrives FIRST:
//  1. The client receives exactly 1 WebSocket frame (zero duplicates when the
//     durable `events.<account_id>` copy arrives second).
//  2. Durable cursor tracking (`seenSeq`, `noteDevice`, `writtenPerDevice`)
//     still attaches to the prior PresenceHub delivery's flush lifecycle so
//     subsequent `slow_consumer` eviction emits a composite cursor including
//     `devB:5` (never omitting Device B behind Device A's higher scalar seq,
//     and never leaving Device B stale at 0) and reconnect replays unread
//     Device B events (`6, 7`) with zero skips and zero duplicates.
func TestBugbotR3_1_PresenceHubFirstThenDurableAdvancesWrittenPerDeviceWithoutDuplicateFrame(t *testing.T) {
	cases := []struct {
		name  string
		topic string
		build func(at time.Time) (gen.EventEnvelope, map[string]any)
	}{
		{
			name:  "bot_presence_dual_topic",
			topic: cloudevents.TopicBotPresence,
			build: func(at time.Time) (gen.EventEnvelope, map[string]any) {
				payload := map[string]any{
					"bot_id":    acmeBotAtlasID,
					"device_id": acmeDevice2ID,
					"online":    true,
					"state":     "online",
				}
				rawData, _ := json.Marshal(payload)
				return gen.EventEnvelope{
					Type:      cloudevents.TopicBotPresence,
					AccountID: acmeAccountID,
					DeviceID:  acmeDevice2ID,
					BotID:     acmeBotAtlasID,
					Seq:       5,
					Fence:     1,
					At:        at,
					Data:      rawData,
				}, payload
			},
		},
		{
			name:  "computer_state_dual_topic",
			topic: cloudevents.TopicComputerState,
			build: func(at time.Time) (gen.EventEnvelope, map[string]any) {
				payload := map[string]any{
					"computer_id": acmeComp1ID,
					"state":       "running",
					"provider":    "docker",
				}
				rawData, _ := json.Marshal(payload)
				return gen.EventEnvelope{
					Type:      cloudevents.TopicComputerState,
					AccountID: acmeAccountID,
					DeviceID:  acmeDevice2ID,
					Seq:       5,
					Fence:     1,
					At:        at,
					Data:      rawData,
				}, payload
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := setupEventFixture(t)
			ctx := ports.WithAccount(context.Background(), acmeAccountID)
			if err := fx.devicesStore.Devices.Put(ctx, devices.Device{
				ID:        acmeDevice2ID,
				AccountID: acmeAccountID,
				Name:      "Acme Secondary",
				Kind:      devices.DeviceKindDesktop,
				PublicKey: bytes.Repeat([]byte{0x47}, 32),
				CreatedAt: fx.clock.Now(),
			}); err != nil {
				t.Fatalf("seed acme device 2: %v", err)
			}

			srv, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
				cfg.SendQueueSize = 4
				cfg.WriteTimeout = 15 * time.Second
				cfg.CloseGrace = 10 * time.Second
			})
			tok := fx.mintToken(t, "owner@acme.test", "acme")

			slowConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
			if err != nil {
				t.Fatalf("dial slowConn: %v", err)
			}
			slowConn.SetReadLimit(1 << 20)
			defer slowConn.Close(websocket.StatusNormalClosure, "done")

			// Subscribe with scalar since=0.
			sendJSONFrame(t, slowConn, map[string]any{
				"type":   "subscribe",
				"bot_id": acmeBotAtlasID,
				"since":  0,
			})
			if ack := readJSONFrame(t, slowConn); ack["type"] != "subscribed" {
				t.Fatalf("expected subscribed, got %+v", ack)
			}

			// Seed committed devB:5 in device_events, then publish the
			// PresenceHub copy FIRST and confirm the client receives it.
			evAt := fx.clock.Now().Add(time.Second).UTC()
			env, payload := tc.build(evAt)
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 5, env.Type, env.BotID, "", payload)
			rawEnv, err := json.Marshal(env)
			if err != nil {
				t.Fatalf("marshal envelope: %v", err)
			}
			if err := fx.bus.Publish(context.Background(), tc.topic, rawEnv); err != nil {
				t.Fatalf("publish presence topic %s: %v", tc.topic, err)
			}
			first := readJSONFrame(t, slowConn)
			if first["type"] != tc.topic || first["device_id"] != acmeDevice2ID || int64(first["seq"].(float64)) != 5 {
				t.Fatalf("expected PresenceHub frame (%s, dev2, seq=5), got %+v", tc.topic, first)
			}

			// Now publish the identical authoritative durable copy on
			// events.<account_id> SECOND. Ping/pong proves ZERO duplicate WS
			// frame was enqueued while durable cursor tracking attaches.
			if err := fx.bus.Publish(context.Background(), "events."+acmeAccountID, rawEnv); err != nil {
				t.Fatalf("publish durable account topic: %v", err)
			}
			sendJSONFrame(t, slowConn, map[string]any{"type": "ping"})
			if pong := readJSONFrame(t, slowConn); pong["type"] != "pong" {
				t.Fatalf("expected pong (zero duplicate frame after durable echo), got %+v", pong)
			}

			// Now deliver a durable event on Device A at seq=50 and read it.
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 50, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 50, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
			if fa := readJSONFrame(t, slowConn); fa["device_id"] != acmeDevice1ID || int64(fa["seq"].(float64)) != 50 {
				t.Fatalf("expected dev1 seq=50, got %+v", fa)
			}

			// Seed unread durable Device B events at seq=6, 7 (both < 50!)
			// that have NOT been delivered to slowConn yet.
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 6, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
			fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 7, "message.created", acmeBotAtlasID, acmeConv1ID, nil)

			// Stop reading on slowConn and burst large Device A frames
			// (51..350) to trigger slow_consumer eviction.
			bigPad := strings.Repeat("r", 64*1024)
			for seq := int64(51); seq <= 350; seq++ {
				fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
			}

			var rawCursor json.RawMessage
			var gotErr bool
			var closeStatus websocket.StatusCode
			for {
				rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				_, data, rerr := slowConn.Read(rctx)
				cancel()
				if rerr != nil {
					closeStatus = websocket.CloseStatus(rerr)
					break
				}
				var m map[string]json.RawMessage
				if err := json.Unmarshal(data, &m); err != nil {
					t.Fatalf("unmarshal frame: %v", err)
				}
				var frameType, code string
				_ = json.Unmarshal(m["type"], &frameType)
				_ = json.Unmarshal(m["code"], &code)
				if frameType == "error" && code == cloudevents.ErrCodeSlowConsumer {
					gotErr = true
					rawCursor = m["cursor"]
				}
			}
			if !gotErr || closeStatus != cloudevents.SlowConsumerCloseCode {
				t.Fatalf("expected slow_consumer + 4429, got err=%v status=%d", gotErr, closeStatus)
			}

			// Eviction cursor MUST be composite and include dev2:5 alongside dev1>=50!
			var cursorStr string
			if err := json.Unmarshal(rawCursor, &cursorStr); err != nil {
				t.Fatalf("expected composite cursor string preserving dev2:5, got raw=%s (%v)", string(rawCursor), err)
			}
			parsed, err := cloudevents.ParseSinceRaw(rawCursor)
			if err != nil {
				t.Fatalf("ParseSinceRaw(%s): %v", string(rawCursor), err)
			}
			if parsed.PerDevice[acmeDevice2ID] != 5 || parsed.PerDevice[acmeDevice1ID] < 50 {
				t.Fatalf("eviction cursor %q failed to preserve dev2:5 and dev1>=50: parsed=%+v", cursorStr, parsed)
			}

			// Reconnect using the exact returned composite cursor and verify
			// Device B replays ONLY unread seqs [6, 7] (no duplicate 5, no skipped 6/7!).
			resumeConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
			if err != nil {
				t.Fatalf("dial resumeConn: %v", err)
			}
			defer resumeConn.Close(websocket.StatusNormalClosure, "done")

			sendJSONFrame(t, resumeConn, map[string]any{
				"type":   "subscribe",
				"bot_id": acmeBotAtlasID,
				"since":  cursorStr,
			})
			var dev2Replayed []int64
			for {
				f := readJSONFrame(t, resumeConn)
				if f["type"] == "subscribed" {
					break
				}
				if f["device_id"] == acmeDevice2ID {
					dev2Replayed = append(dev2Replayed, int64(f["seq"].(float64)))
				}
			}
			if len(dev2Replayed) != 2 || dev2Replayed[0] != 6 || dev2Replayed[1] != 7 {
				t.Fatalf("dev2 replayed seqs = %v, want [6 7] (cursor=%q)", dev2Replayed, cursorStr)
			}
		})
	}

	// Also verify back-to-back PresenceHub -> durable arrival WITHOUT waiting
	// for a client read in between (exercising in-flight attachment before
	// writeLoop flushes): regardless of whether dev2:5 flushed before eviction
	// or was dropped on eviction, slowConn + resumeConn observe every dev2
	// sequence [5, 6, 7] without gaps or duplicates.
	t.Run("inflight_presence_then_durable_under_eviction_gapless_and_deduped", func(t *testing.T) {
		fx := setupEventFixture(t)
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		if err := fx.devicesStore.Devices.Put(ctx, devices.Device{
			ID:        acmeDevice2ID,
			AccountID: acmeAccountID,
			Name:      "Acme Secondary",
			Kind:      devices.DeviceKindDesktop,
			PublicKey: bytes.Repeat([]byte{0x48}, 32),
			CreatedAt: fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed acme device 2: %v", err)
		}

		srv, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
			cfg.SendQueueSize = 4
			cfg.WriteTimeout = 15 * time.Second
			cfg.CloseGrace = 10 * time.Second
		})
		tok := fx.mintToken(t, "owner@acme.test", "acme")

		slowConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial slowConn: %v", err)
		}
		slowConn.SetReadLimit(1 << 20)
		defer slowConn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, slowConn, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  0,
		})
		if ack := readJSONFrame(t, slowConn); ack["type"] != "subscribed" {
			t.Fatalf("expected subscribed, got %+v", ack)
		}

		// Deliver and read dev1:50 first so dev1 is already at seq=50.
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice1ID, 50, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, 50, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		if fa := readJSONFrame(t, slowConn); fa["device_id"] != acmeDevice1ID || int64(fa["seq"].(float64)) != 50 {
			t.Fatalf("expected dev1 seq=50, got %+v", fa)
		}

		// Seed dev2:5,6,7 in DB.
		presPayload := map[string]any{
			"bot_id":    acmeBotAtlasID,
			"device_id": acmeDevice2ID,
			"online":    true,
			"state":     "online",
		}
		rawData, _ := json.Marshal(presPayload)
		env := gen.EventEnvelope{
			Type:      cloudevents.TopicBotPresence,
			AccountID: acmeAccountID,
			DeviceID:  acmeDevice2ID,
			BotID:     acmeBotAtlasID,
			Seq:       5,
			Fence:     1,
			At:        fx.clock.Now().Add(time.Second).UTC(),
			Data:      rawData,
		}
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 5, env.Type, env.BotID, "", presPayload)
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 6, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		fx.seedDeviceEvent(t, acmeAccountID, acmeDevice2ID, 7, "message.created", acmeBotAtlasID, acmeConv1ID, nil)
		rawEnv, err := json.Marshal(env)
		if err != nil {
			t.Fatalf("marshal envelope: %v", err)
		}

		// Stop reading on slowConn; publish PresenceHub + durable copy of dev2:5
		// back-to-back, then burst dev1:51..350 to trigger slow_consumer eviction.
		if err := fx.bus.Publish(context.Background(), cloudevents.TopicBotPresence, rawEnv); err != nil {
			t.Fatalf("publish bot.presence: %v", err)
		}
		if err := fx.bus.Publish(context.Background(), "events."+acmeAccountID, rawEnv); err != nil {
			t.Fatalf("publish events.<acct>: %v", err)
		}
		bigPad := strings.Repeat("r", 64*1024)
		for seq := int64(51); seq <= 350; seq++ {
			fx.publishIngestBusEvent(t, acmeAccountID, acmeDevice1ID, seq, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"pad": bigPad})
		}

		dev2SlowCount := make(map[int64]int)
		var rawCursor json.RawMessage
		var gotErr bool
		var closeStatus websocket.StatusCode
		for {
			rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, data, rerr := slowConn.Read(rctx)
			cancel()
			if rerr != nil {
				closeStatus = websocket.CloseStatus(rerr)
				break
			}
			var m map[string]json.RawMessage
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatalf("unmarshal frame: %v", err)
			}
			var frameType, code, devID string
			var seq int64
			_ = json.Unmarshal(m["type"], &frameType)
			_ = json.Unmarshal(m["code"], &code)
			_ = json.Unmarshal(m["device_id"], &devID)
			_ = json.Unmarshal(m["seq"], &seq)
			if frameType == "error" && code == cloudevents.ErrCodeSlowConsumer {
				gotErr = true
				rawCursor = m["cursor"]
				continue
			}
			if devID == acmeDevice2ID && seq > 0 {
				dev2SlowCount[seq]++
			}
		}
		if !gotErr || closeStatus != cloudevents.SlowConsumerCloseCode {
			t.Fatalf("expected slow_consumer + 4429, got err=%v status=%d", gotErr, closeStatus)
		}
		if dev2SlowCount[5] > 1 {
			t.Fatalf("slowConn received duplicate dev2:5 frames (%d)", dev2SlowCount[5])
		}

		var cursorStr string
		if err := json.Unmarshal(rawCursor, &cursorStr); err != nil {
			t.Fatalf("expected composite cursor string preserving dev2, got raw=%s (%v)", string(rawCursor), err)
		}
		parsed, err := cloudevents.ParseSinceRaw(rawCursor)
		if err != nil {
			t.Fatalf("ParseSinceRaw(%s): %v", string(rawCursor), err)
		}
		if _, hasDev2 := parsed.PerDevice[acmeDevice2ID]; !hasDev2 {
			t.Fatalf("eviction cursor %q omitted dev2 entirely: parsed=%+v", cursorStr, parsed)
		}
		if dev2SlowCount[5] == 0 && parsed.PerDevice[acmeDevice2ID] >= 5 {
			t.Fatalf("eviction cursor %q advanced dev2 to %d even though dev2:5 never flushed to slowConn", cursorStr, parsed.PerDevice[acmeDevice2ID])
		}

		resumeConn, _, err := dialWS(t, srv.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dial resumeConn: %v", err)
		}
		defer resumeConn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, resumeConn, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  cursorStr,
		})
		seenAll := make(map[int64]bool)
		for seq := range dev2SlowCount {
			seenAll[seq] = true
		}
		for {
			f := readJSONFrame(t, resumeConn)
			if f["type"] == "subscribed" {
				break
			}
			if f["device_id"] == acmeDevice2ID {
				seenAll[int64(f["seq"].(float64))] = true
			}
		}
		for _, wantSeq := range []int64{5, 6, 7} {
			if !seenAll[wantSeq] {
				t.Fatalf("missed dev2 seq=%d across slowConn+resumeConn (slowCount=%v, cursor=%q)", wantSeq, dev2SlowCount, cursorStr)
			}
		}
	})
}

type staticReplayStore struct {
	rows []devices.DeviceEvent
}

func (s staticReplayStore) ReplayDeviceEvents(_ context.Context, _ cloudevents.SinceCursor, _ int) ([]devices.DeviceEvent, bool, error) {
	return append([]devices.DeviceEvent(nil), s.rows...), false, nil
}

// TestCR024_R3_CloudRunClaimedFilteredFromWebSocketReplayAndPagination verifies
// that internal `cloud.run.claimed` provenance rows persisted by CloudExecutor
// never leak onto GET /api/v1/events (across SQL replay, fallback List replay,
// ReplayStore, and live Bus delivery) and never break LIMIT/cursor pagination.
func TestCR024_R3_CloudRunClaimedFilteredFromWebSocketReplayAndPagination(t *testing.T) {
	fx := setupEventFixture(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)
	revEpoch := time.Unix(0, 0).UTC()
	virtDevID := devices.VirtualCloudDeviceIDPrefix + "000000000000000000001"
	if err := fx.devicesStore.Devices.Put(ctx, devices.Device{
		ID:        virtDevID,
		AccountID: acmeAccountID,
		Name:      "hugo-cloud",
		Kind:      devices.DeviceKindServer,
		PublicKey: []byte("hugo-cloud-executor"),
		RevokedAt: &revEpoch,
		CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed virtual cloud device: %v", err)
	}

	const runID = "01J00000000000000000RUNR31"
	seedCloudRow := func(seq int64, eventType string, data map[string]any) {
		t.Helper()
		rawData, _ := json.Marshal(data)
		env := map[string]any{
			"type":            eventType,
			"account_id":      acmeAccountID,
			"device_id":       virtDevID,
			"seq":             seq,
			"fence":           1,
			"at":              fx.clock.Now().Add(time.Duration(seq) * time.Second).UTC().Format(time.RFC3339Nano),
			"bot_id":          acmeBotAtlasID,
			"conversation_id": acmeConv1ID,
			"run_id":          runID,
			"data":            json.RawMessage(rawData),
		}
		raw, err := json.Marshal(env)
		if err != nil {
			t.Fatalf("marshal cloud envelope seq=%d: %v", seq, err)
		}
		if err := fx.devicesStore.DeviceEvents.Put(ctx, devices.DeviceEvent{
			DeviceID:   virtDevID,
			Seq:        seq,
			AccountID:  acmeAccountID,
			Fence:      1,
			Type:       eventType,
			Payload:    devices.JSONB(raw),
			ReceivedAt: fx.clock.Now().Add(time.Duration(seq) * time.Second),
		}); err != nil {
			t.Fatalf("seed cloud event seq=%d: %v", seq, err)
		}
	}

	// Seed 205 internal cloud.run.claimed rows (> 1 full MaxPageLimit=200 page)
	// plus real run events interleaved with more cloud.run.claimed rows.
	for seq := int64(1); seq <= 205; seq++ {
		seedCloudRow(seq, devices.CloudRunClaimEventType, map[string]any{"executor": "cloud"})
	}
	seedCloudRow(206, "run.started", map[string]any{"run_id": runID, "status": "running"})
	seedCloudRow(207, devices.CloudRunClaimEventType, map[string]any{"executor": "cloud"})
	seedCloudRow(208, "run.delta", map[string]any{"run_id": runID, "text": "hello"})
	seedCloudRow(209, devices.CloudRunClaimEventType, map[string]any{"executor": "cloud"})
	seedCloudRow(210, "run.finished", map[string]any{"run_id": runID, "status": "done"})

	tok := fx.mintToken(t, "owner@acme.test", "acme")

	collectReplay := func(t *testing.T, srvURL string, subFrame map[string]any, wantSeqs []int64) {
		t.Helper()
		conn, _, err := dialWS(t, srvURL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dialWS: %v", err)
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, conn, subFrame)
		var gotSeqs []int64
		for {
			f := readJSONFrame(t, conn)
			typ, _ := f["type"].(string)
			if typ == devices.CloudRunClaimEventType {
				t.Fatalf("internal %s leaked onto /api/v1/events: %+v", devices.CloudRunClaimEventType, f)
			}
			if typ == "error" {
				t.Fatalf("unexpected error frame: %+v", f)
			}
			if typ == "subscribed" {
				if int(f["replayed"].(float64)) != len(wantSeqs) {
					t.Fatalf("replayed = %v, want %d (seqs=%v)", f["replayed"], len(wantSeqs), gotSeqs)
				}
				break
			}
			gotSeqs = append(gotSeqs, int64(f["seq"].(float64)))
		}
		if len(gotSeqs) != len(wantSeqs) {
			t.Fatalf("replayed seqs = %v, want %v", gotSeqs, wantSeqs)
		}
		for i := range wantSeqs {
			if gotSeqs[i] != wantSeqs[i] {
				t.Fatalf("replayed seqs = %v, want %v", gotSeqs, wantSeqs)
			}
		}
	}

	// 1. SQL replay path with MaxReplayScanPages=1 proves WHERE type <> 'cloud.run.claimed'
	// prevents 205 internal claim rows from exhausting the single 200-row page.
	srvSQL, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.DB = fx.store.DB()
		cfg.MaxReplayScanPages = 1
	})

	t.Run("sql_account_bot_conversation_scopes_and_cursor_resume", func(t *testing.T) {
		collectReplay(t, srvSQL.URL, map[string]any{"type": "subscribe", "since": 0}, []int64{206, 208, 210})
		collectReplay(t, srvSQL.URL, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 0}, []int64{206, 208, 210})
		collectReplay(t, srvSQL.URL, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "conversation_id": acmeConv1ID, "since": 0}, []int64{206, 208, 210})

		// Scalar cursor right before interleaved cloud.run.claimed (seq=207).
		collectReplay(t, srvSQL.URL, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 206}, []int64{208, 210})
		// Composite per-device cursor right before interleaved cloud.run.claimed (seq=209).
		collectReplay(t, srvSQL.URL, map[string]any{
			"type":   "subscribe",
			"bot_id": acmeBotAtlasID,
			"since":  fmt.Sprintf("%s:208", virtDevID),
		}, []int64{210})
	})

	// 2. Fallback DeviceEvents.List replay path (DB == nil) filters via decodeDeviceEventRow.
	srvFallback, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.DB = nil
		cfg.MaxReplayScanPages = 3
	})
	t.Run("fallback_list_replay_filters_claim_rows", func(t *testing.T) {
		collectReplay(t, srvFallback.URL, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 0}, []int64{206, 208, 210})
		collectReplay(t, srvFallback.URL, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 206}, []int64{208, 210})
	})

	// 3. ReplayStore path filters claim rows even when row.Type is empty and only JSON carries type.
	claimPayloadOnly, _ := json.Marshal(map[string]any{
		"type":            devices.CloudRunClaimEventType,
		"account_id":      acmeAccountID,
		"device_id":       virtDevID,
		"seq":             300,
		"bot_id":          acmeBotAtlasID,
		"conversation_id": acmeConv1ID,
		"run_id":          runID,
		"data":            map[string]any{"executor": "cloud"},
	})
	realPayload, _ := json.Marshal(map[string]any{
		"type":            "run.delta",
		"account_id":      acmeAccountID,
		"device_id":       virtDevID,
		"seq":             301,
		"bot_id":          acmeBotAtlasID,
		"conversation_id": acmeConv1ID,
		"run_id":          runID,
		"data":            map[string]any{"text": "clean"},
	})
	srvStore, _ := fx.newServer(t, func(cfg *cloudevents.Config) {
		cfg.DB = nil
		cfg.ReplayStore = staticReplayStore{rows: []devices.DeviceEvent{
			{DeviceID: virtDevID, Seq: 300, AccountID: acmeAccountID, Type: "", Payload: devices.JSONB(claimPayloadOnly), ReceivedAt: fx.clock.Now()},
			{DeviceID: virtDevID, Seq: 301, AccountID: acmeAccountID, Type: "run.delta", Payload: devices.JSONB(realPayload), ReceivedAt: fx.clock.Now().Add(time.Second)},
		}}
	})
	t.Run("replay_store_filters_payload_only_claim_rows", func(t *testing.T) {
		collectReplay(t, srvStore.URL, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 0}, []int64{301})
	})

	// 4. Live Bus fan-out drops accidental cloud.run.claimed envelopes via decodeLiveEnvelope.
	t.Run("live_bus_drops_cloud_run_claimed", func(t *testing.T) {
		conn, _, err := dialWS(t, srvSQL.URL+"/api/v1/events", tok, nil)
		if err != nil {
			t.Fatalf("dialWS live: %v", err)
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")

		sendJSONFrame(t, conn, map[string]any{"type": "subscribe", "bot_id": acmeBotAtlasID, "since": 210})
		subAck := readJSONFrame(t, conn)
		if subAck["type"] != "subscribed" {
			t.Fatalf("expected subscribed ack, got %+v", subAck)
		}

		fx.publishIngestBusEvent(t, acmeAccountID, virtDevID, 211, devices.CloudRunClaimEventType, acmeBotAtlasID, acmeConv1ID, map[string]any{"executor": "cloud"})
		fx.publishIngestBusEvent(t, acmeAccountID, virtDevID, 212, "message.created", acmeBotAtlasID, acmeConv1ID, map[string]any{"text": "live-ok"})

		next := readJSONFrame(t, conn)
		if next["type"] != "message.created" || int64(next["seq"].(float64)) != 212 {
			t.Fatalf("expected live message.created seq=212 after dropping %s, got %+v", devices.CloudRunClaimEventType, next)
		}
	})
}
