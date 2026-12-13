package failover_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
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
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/yamux"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.37.0"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/companion"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/cloud/placement"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	routinescloud "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	computersstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	syncingest "github.com/hugo-ai/hugo/internal/sync/ingest"
	syncoutbox "github.com/hugo-ai/hugo/internal/sync/outbox"
	"github.com/hugo-ai/hugo/internal/telemetry"
	tunnelclient "github.com/hugo-ai/hugo/internal/tunnel/client"
	tunnelforward "github.com/hugo-ai/hugo/internal/tunnel/forward"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// Seeded canonical identifiers aligned with seed/manifests/*.yaml.
const (
	acmeAccountID         = "01J0000000000000000000ACME"
	globexAccountID       = "01J0000000000000000000GLOB"
	ownerUserID           = "01J00000000000000000ACME01"
	ownerEmail            = "owner@acme.test"
	atlasBotID            = "01J0SEED0000000000000B0T01"
	scoutBotID            = "01J0SEED0000000000000B0T02"
	hostDeviceID          = "01J0SEED000000000000DEV001"
	companionDeviceID     = "01J0SEED000000000000DEV002"
	companionComputerID   = "01J0SEED000000000000CMP001"
	morningBriefRoutineID = "01J0SEED000000000000RTN001"
	morningBriefTriggerID = "01J0SEED000000000000TRG001"
	failoverConvID        = "01J0FAIL000000000000C0NV01"
	hostInFlightRunID     = "01J0FAIL000000000000RVN001"

	failoverLogEvent = "ver.ver_e2e_failover"
	failoverSLA      = 60 * time.Second

	memoryCodenameToken = "HELIOS-42"
	memoryCodenameFact  = "Acme Q4 launch codename: HELIOS-42"
)

// drillClock is a race-safe deterministic clock driving leases, tunnel
// resolution, sync ingest, and cron routine evaluation without wall sleeps.
type drillClock struct {
	mu  sync.RWMutex
	now time.Time
}

func newDrillClock(start time.Time) *drillClock {
	return &drillClock{now: start.UTC()}
}

func (c *drillClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

func (c *drillClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

func (c *drillClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

func (c *drillClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t.UTC()
}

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

// memoryEchoDriver is a deterministic ports.Driver that inspects the hydrated
// system prompt (including MEMORY.md) and conversation history, echoing which
// node answered and whether the remembered codename is present.
type memoryEchoDriver struct {
	nodeLabel string

	mu           sync.Mutex
	requests     []ports.TurnRequest
	routineCalls int
}

func newMemoryEchoDriver(nodeLabel string) *memoryEchoDriver {
	return &memoryEchoDriver{nodeLabel: nodeLabel}
}

func (d *memoryEchoDriver) Kind() ports.Kind { return ports.KindAPI }

func (d *memoryEchoDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          "fake",
		DisplayName: "Failover Deterministic Driver (" + d.nodeLabel + ")",
		Kind:        ports.KindAPI,
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			SystemPrompt: true,
		},
	}
}

func (d *memoryEchoDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return []ports.ModelInfo{{
		ID:            "fake-smart",
		DisplayName:   "Fake Smart",
		ToolCalls:     true,
		ContextWindow: 128000,
	}}, nil
}

func joinBlocksText(blocks []ports.ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func (d *memoryEchoDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	defer close(out)

	sysText := joinBlocksText(req.System)
	isRoutine := strings.Contains(sysText, "morning-brief") ||
		(len(req.Messages) > 0 && strings.Contains(req.Messages[len(req.Messages)-1].Text(), "morning brief"))

	d.mu.Lock()
	d.requests = append(d.requests, req)
	if isRoutine {
		d.routineCalls++
	}
	d.mu.Unlock()

	hasCodename := strings.Contains(sysText, memoryCodenameToken)
	reply := fmt.Sprintf("[%s] history=%d memory_codename=%v", d.nodeLabel, len(req.Messages), hasCodename)
	if hasCodename {
		reply += " confirmed=" + memoryCodenameToken
	}
	if isRoutine {
		reply = fmt.Sprintf("[%s] morning-brief complete codename=%v", d.nodeLabel, hasCodename)
	}

	msg := &ports.Message{
		Role:   ports.RoleAssistant,
		Model:  req.Model,
		Blocks: []ports.ContentBlock{ports.TextBlock(reply)},
	}
	// Do not emit an intermediate DeltaText here: eventlog folds run.delta rows
	// (folded=1) upon assistant message.created, leaving a sequence gap that
	// blocks sync/ingest contiguous AckSeq when outbox drains mid-turn (G-132).
	return msg, nil
}

func (d *memoryEchoDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	cp := make([]ports.TurnRequest, len(d.requests))
	copy(cp, d.requests)
	return cp
}

func (d *memoryEchoDriver) RoutineCalls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.routineCalls
}

type yamuxListener struct {
	ymx *yamux.Session
}

func (l *yamuxListener) Accept() (net.Conn, error) { return l.ymx.Accept() }
func (l *yamuxListener) Close() error              { return l.ymx.Close() }
func (l *yamuxListener) Addr() net.Addr            { return l.ymx.Addr() }

// tunnelConn wraps one live WebSocket + yamux session from a hugod node to
// hugo-cloud's tunnel hub.
type tunnelConn struct {
	ws           *websocket.Conn
	ymx          *yamux.Session
	httpSrv      *http.Server
	cancel       context.CancelFunc
	wg           sync.WaitGroup
	teardownOnce sync.Once
	closeOnce    sync.Once
}

func (tc *tunnelConn) OpenStream() (net.Conn, error) {
	return tc.ymx.Open()
}

// teardown shuts down the underlying transport and cancels child contexts
// without blocking on tc.wg so callbacks inside tc.wg goroutines cannot
// self-deadlock on Close.
func (tc *tunnelConn) teardown() {
	tc.teardownOnce.Do(func() {
		tc.cancel()
		if tc.httpSrv != nil {
			_ = tc.httpSrv.Close()
		}
		if tc.ymx != nil {
			_ = tc.ymx.Close()
		}
		if tc.ws != nil {
			_ = tc.ws.CloseNow()
		}
	})
}

func (tc *tunnelConn) Close() error {
	tc.closeOnce.Do(func() {
		tc.teardown()
		tc.wg.Wait()
	})
	return nil
}

// tunnelStreamSession adapts tunnelConn to commands.StreamSession with a
// non-blocking Close safe to invoke from inside tc.wg-tracked goroutines.
type tunnelStreamSession struct {
	tc *tunnelConn
}

func (s tunnelStreamSession) OpenStream() (net.Conn, error) {
	return s.tc.OpenStream()
}

func (s tunnelStreamSession) Close() error {
	s.tc.teardown()
	return nil
}

type hostNode struct {
	t        *testing.T
	deviceID string
	privKey  ed25519.PrivateKey
	pubKey   ed25519.PublicKey
	store    *botapp.SQLiteStore
	events   *eventlog.Log
	outbox   *syncoutbox.Outbox
	driver   *memoryEchoDriver
	botSrv   *botapi.Server
	router   http.Handler

	mu     sync.Mutex
	conn   *tunnelConn
	killed atomic.Bool
}

type companionNode struct {
	t        *testing.T
	deviceID string
	privKey  ed25519.PrivateKey
	pubKey   ed25519.PublicKey
	store    *botapp.SQLiteStore
	events   *eventlog.Log
	outbox   *syncoutbox.Outbox
	registry *commands.Registry
	inbox    *commands.Inbox
	act      *companion.Activator
	driver   *memoryEchoDriver
	router   http.Handler

	mu   sync.Mutex
	conn *tunnelConn
}

type failoverCluster struct {
	t   *testing.T
	ctx context.Context

	clock         *drillClock
	logBuf        *syncBuffer
	logger        *slog.Logger
	metricReader  *sdkmetric.ManualReader
	meterProvider *sdkmetric.MeterProvider
	spanExporter  *tracetest.InMemoryExporter
	traceProvider *sdktrace.TracerProvider
	telemetryProv *telemetry.Providers
	tracer        trace.Tracer

	coreStore  *corestore.Store
	db         *gorm.DB
	botsStore  *botsstore.Store
	devStore   *devicesstore.Store
	compStore  *computersstore.Store
	routStore  *routinesstore.Store
	apprStore  *approvalsstore.Store
	auditChain *approvalsstore.AuditChain
	enforcer   *enforcer.Enforcer
	bus        *fakes.MemoryBus

	hub            *tunnelhub.Hub
	hubSrv         *httptest.Server
	ingestor       *syncingest.Ingestor
	cmdQueue       *commands.Queue
	leaseMgr       *lease.Manager
	placementSvc   *placement.Service
	interruptedHdl *placement.InterruptedHandler
	targetResolver *tunnelforward.TargetResolver
	forwarder      *tunnelforward.Forwarder
	dispatcher     *routinescloud.Dispatcher
	scheduler      *routinescloud.Scheduler

	host      *hostNode
	companion *companionNode
}

// newFailoverCluster boots a hermetic, race-safe end-to-end failover cluster
// wired with real HuGo cloud and daemon subsystems over real WebSocket +
// Ed25519 + yamux tunnels.
func newFailoverCluster(t *testing.T) *failoverCluster {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	// Start Monday 2026-12-14 08:59:00 America/New_York (13:59:00 UTC) so
	// advancing 46s fails over before 09:00 and reaching 14:00:00Z makes the
	// seeded weekday 09:00 morning-brief routine due deterministically.
	clk := newDrillClock(time.Date(2026, 12, 14, 13, 59, 0, 0, time.UTC))

	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("hugo-cloud-api"),
			semconv.ServiceVersion(buildinfo.FullVersion()),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithResource(res), sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	spanExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSyncer(spanExp),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := telemetry.NewLogger(
		"hugo-cloud-api",
		telemetry.WithLogOutput(logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	telProv := &telemetry.Providers{
		Service:        "hugo-cloud-api",
		Resource:       res,
		TracerProvider: tp,
		MeterProvider:  mp,
		Logger:         logger,
		Instruments:    inst,
	}

	// Open and migrate real cloud SQLite database with all cloud schemas.
	dbPath := filepath.Join(t.TempDir(), "cloud-failover.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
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
	migRunner, err := migrate.New(migrate.DialectSQLite, sqlDB)
	if err != nil {
		t.Fatalf("migrate.New: %v", err)
	}
	if _, err := migRunner.Up(ctx); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}
	if err := devicesstore.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	// Seed accounts + owner user + Casbin RBAC policy.
	seedTS := clk.Now().UTC().Format(time.RFC3339Nano)
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{
			`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, 'Acme Robotics', 'acme', 'pro', ?)`,
			[]any{acmeAccountID, seedTS},
		},
		{
			`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, 'Globex', 'globex', 'free', ?)`,
			[]any{globexAccountID, seedTS},
		},
		{
			`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, created_at) VALUES (?, ?, 'Acme Owner', 'sso', 'fake', 'fake-sub-owner-acme', 'active', ?)`,
			[]any{ownerUserID, ownerEmail, seedTS},
		},
	} {
		if _, err := sqlDB.ExecContext(ctx, stmt.q, stmt.args...); err != nil {
			t.Fatalf("seed core row: %v", err)
		}
	}

	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := enforcer.New(enforcer.Config{DB: cs.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	if _, err := enf.AddGroupingPolicy(ctx, "user:"+ownerUserID, "role:owner", "acct:"+acmeAccountID); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	botsStore, err := botsstore.New(cs.DB(), botsstore.DialectSQLite, botsstore.WithClock(clk), botsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("botsstore.New: %v", err)
	}
	devStore, err := devicesstore.NewStore(cs.DB(), devicesstore.DialectSQLite, devicesstore.WithClock(clk), devicesstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("devicesstore.NewStore: %v", err)
	}
	compStore, err := computersstore.NewStore(cs.DB(), computersstore.DialectSQLite, computersstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("computersstore.NewStore: %v", err)
	}
	routStore, err := routinesstore.NewFromGORM(routinesstore.DialectSQLite, cs.DB(), routinesstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("routinesstore.NewFromGORM: %v", err)
	}
	apprStore, err := approvalsstore.OpenGORM(cs.DB(), approvalsstore.WithClock(clk), approvalsstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvalsstore.OpenGORM: %v", err)
	}
	auditChain := apprStore.AuditChain()

	bus := fakes.NewMemoryBus(clk)

	// Generate real Ed25519 keys for acme-host-01 and acme-companion-01.
	hostPub, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519 host key: %v", err)
	}
	compPub, compPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519 companion key: %v", err)
	}

	ver := buildinfo.FullVersion()
	if err := devStore.Devices.Put(ctx, devicesstore.Device{
		ID:        hostDeviceID,
		AccountID: acmeAccountID,
		Name:      "acme-host-01",
		Kind:      devicesstore.DeviceKindDesktop,
		PublicKey: hostPub,
		Version:   &ver,
		CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("put host device: %v", err)
	}
	if err := devStore.Devices.Put(ctx, devicesstore.Device{
		ID:        companionDeviceID,
		AccountID: acmeAccountID,
		Name:      "acme-companion-01",
		Kind:      devicesstore.DeviceKindCompanion,
		PublicKey: compPub,
		Version:   &ver,
		CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("put companion device: %v", err)
	}

	compDevID := companionDeviceID
	provRef := "hugo-docker-atlas-box"
	region := "local"
	now := clk.Now()
	if err := compStore.Computers().Put(ctx, computersstore.Computer{
		ID:           companionComputerID,
		AccountID:    acmeAccountID,
		Name:         "Atlas box",
		Provider:     "docker",
		ProviderRef:  &provRef,
		Size:         "standard",
		Region:       &region,
		State:        "running",
		Role:         "companion",
		AlwaysOn:     false,
		DeviceID:     &compDevID,
		LastActiveAt: &now,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("put companion computer: %v", err)
	}

	// Seed Atlas and Scout bots, initial memory files, conversation, and morning-brief routine.
	modelsJSON := botsstore.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`)
	avatar := "atlas"
	if err := botsStore.Bots().Put(ctx, botsstore.Bot{
		ID:           atlasBotID,
		AccountID:    acmeAccountID,
		Name:         "atlas",
		Avatar:       &avatar,
		Instructions: "You are Atlas, Acme Robotics operations assistant.",
		Models:       modelsJSON,
		Placement:    string(placement.PlacementHost),
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("put atlas bot: %v", err)
	}
	scoutAvatar := "scout"
	if err := botsStore.Bots().Put(ctx, botsstore.Bot{
		ID:           scoutBotID,
		AccountID:    acmeAccountID,
		Name:         "scout",
		Avatar:       &scoutAvatar,
		Instructions: "You are Scout, Acme Robotics research specialist.",
		Models:       modelsJSON,
		Placement:    string(placement.PlacementHost),
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("put scout bot: %v", err)
	}

	atlasRef := atlasBotID
	convTitle := "Failover Drill Chat"
	if err := botsStore.Conversations().Put(ctx, botsstore.Conversation{
		ID:        failoverConvID,
		AccountID: acmeAccountID,
		BotID:     &atlasRef,
		Kind:      "direct",
		Title:     &convTitle,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("put conversation: %v", err)
	}

	if err := botsStore.MemoryFiles().Put(ctx, botsstore.MemoryFile{
		BotID:     acmeAccountID,
		Path:      "shared/MEMORY.md",
		AccountID: acmeAccountID,
		Content:   "# Acme Robotics Shared Memory\n\n- Organization: Acme Robotics (acme, plan pro).\n",
		Rev:       1,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("put shared memory: %v", err)
	}

	if err := routStore.Routines().Put(ctx, routinesstore.Routine{
		ID:            morningBriefRoutineID,
		AccountID:     acmeAccountID,
		BotID:         atlasBotID,
		Name:          "morning-brief",
		Instruction:   "Summarize overnight CRM leads and #ops highlights into a concise morning brief.",
		Model:         routinesstore.JSONB(`{"engine":"fake","model":"fake-smart"}`),
		Enabled:       true,
		RememberItems: true,
		Retry:         "safe",
		Version:       1,
	}); err != nil {
		t.Fatalf("put morning-brief routine: %v", err)
	}
	if err := routStore.Triggers().Put(ctx, routinesstore.RoutineTrigger{
		ID:        morningBriefTriggerID,
		AccountID: acmeAccountID,
		RoutineID: morningBriefRoutineID,
		Kind:      string(fire.TriggerSchedule),
		Spec:      routinesstore.JSONB(`{"cron":"0 9 * * 1-5","tz":"America/New_York","lateness_window":"1h"}`),
	}); err != nil {
		t.Fatalf("put morning-brief trigger: %v", err)
	}

	// Real cloud sync ingest + command queue multiplexed onto real tunnel hub.
	ingestor, err := syncingest.New(syncingest.Config{
		DB:             cs.DB(),
		Bus:            bus,
		Clock:          clk,
		Logger:         logger,
		TracerProvider: tp,
		Instruments:    inst,
		ServiceName:    "hugo-cloud-hub",
	})
	if err != nil {
		t.Fatalf("syncingest.New: %v", err)
	}

	cmdQueue, err := commands.NewQueue(commands.QueueConfig{
		Store:             commands.NewDeviceCommandStore(devStore.Commands),
		Bus:               bus,
		Clock:             clk,
		Logger:            logger,
		TracerProvider:    tp,
		DrainPollInterval: 15 * time.Millisecond,
		PublishResults:    true,
	})
	if err != nil {
		t.Fatalf("commands.NewQueue: %v", err)
	}
	cmdQueue.SetFallbackSyncStreamHandler(ingestor.HandleSyncStream)

	verifier := authdevices.NewVerifier(cloudDeviceLookup{store: devStore}, nil)
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   verifier,
		ServerName: "hugo.localtest.me",
		ReplicaID:  "failover-hub-1",
		Clock:      clk,
		Logger:     logger,
	})
	hub.SetSyncStreamHandler(cmdQueue.HandleSyncStream)

	hubMux := http.NewServeMux()
	hubMux.Handle("/api/v1/tunnel", hub)
	hubSrv := httptest.NewServer(hubMux)
	t.Cleanup(func() {
		hubSrv.Close()
		_ = hub.Close()
	})

	// Real cloud lease manager (15s renew, 45s TTL) + OTel hugo.lease.takeovers.
	leaseMgr, err := lease.NewManager(lease.Config{
		Repo:          devStore.BotLeases,
		Tx:            devStore.Tx,
		Commands:      cmdQueue,
		Devices:       devStore.Devices,
		Bus:           bus,
		Clock:         clk,
		RenewInterval: lease.DefaultRenewInterval,
		TTL:           lease.DefaultLeaseTTL,
		Telemetry:     telProv,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("lease.NewManager: %v", err)
	}

	// Real placement service + interrupted-run handler.
	placementSvc, err := placement.NewService(placement.ServiceConfig{
		Bots:         botsStore.Bots(),
		Computers:    compStore.Computers(),
		Devices:      devStore.Devices,
		Leases:       devStore.BotLeases,
		LeaseManager: leaseMgr,
		Commands:     cmdQueue,
		Tx:           botsStore,
		Bus:          bus,
		Audit:        placement.NewAuditChainRecorder(auditChain),
		Clock:        clk,
		Telemetry:    telProv,
		Logger:       logger,
	})
	if err != nil {
		t.Fatalf("placement.NewService: %v", err)
	}

	interruptedHdl, err := placement.NewInterruptedHandler(placement.InterruptedConfig{
		Bots:        botsStore.Bots(),
		Runs:        botsStore.Runs(),
		Routines:    routStore.Routines(),
		RoutineRuns: routStore.Runs(),
		FireClaimer: routStore.Runs(),
		Approvals:   apprStore.Approvals(),
		Leases:      devStore.BotLeases,
		Commands:    cmdQueue,
		Bus:         bus,
		Tx:          botsStore,
		Clock:       clk,
		Telemetry:   telProv,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("placement.NewInterruptedHandler: %v", err)
	}

	// Set Atlas placement to host_with_failover through the real placement service.
	compIDPtr := companionComputerID
	if _, err := placementSvc.SetBotPlacement(ctx, placement.SetPlacementRequest{
		BotID:      atlasBotID,
		Placement:  placement.PlacementHostWithFailover,
		ComputerID: &compIDPtr,
		Actor:      "user:" + ownerUserID,
	}); err != nil {
		t.Fatalf("SetBotPlacement(host_with_failover): %v", err)
	}

	// Real TargetResolver + tunnel Forwarder backed by real Casbin scopes.
	targetResolver, err := tunnelforward.NewTargetResolver(tunnelforward.TargetResolverConfig{
		Bots:      botsStore.Bots(),
		Leases:    devStore.BotLeases,
		Computers: compStore.Computers(),
		Devices:   devStore.Devices,
		Online: tunnelforward.OnlineCheckerFunc(func(_ context.Context, acctID, devID string) bool {
			sess, getErr := hub.Sessions().GetForAccount(acctID, devID)
			return getErr == nil && sess != nil && !sess.IsClosed()
		}),
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("tunnelforward.NewTargetResolver: %v", err)
	}

	ownerPerms, err := enf.AllowedPermissions(ctx, "user:"+ownerUserID, "acct:"+acmeAccountID)
	if err != nil {
		t.Fatalf("AllowedPermissions: %v", err)
	}
	cachedScopes := make([]string, 0, len(ownerPerms))
	for _, p := range ownerPerms {
		cachedScopes = append(cachedScopes, p.Obj+":"+p.Act)
	}
	forwarder, err := tunnelforward.New(tunnelforward.Config{
		Sessions:       hub.Sessions(),
		TargetResolver: targetResolver,
		ScopeResolver: func(_ context.Context, _ enforcer.Principal) ([]string, error) {
			return cachedScopes, nil
		},
		MeterProvider:  mp,
		TracerProvider: tp,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("tunnelforward.New: %v", err)
	}

	// Real cloud routine Dispatcher + Scheduler backed by SQLite routine_runs ClaimFire.
	adaptedRuns, err := routinescloud.AdaptRunStore(
		routStore.Runs(),
		func(r fire.RoutineRun) routinesstore.RoutineRun {
			return routinesstore.RoutineRun{
				FireID:      r.FireID,
				AccountID:   r.AccountID,
				RoutineID:   r.RoutineID,
				TriggerID:   r.TriggerID,
				ScheduledAt: r.ScheduledAt.UTC(),
				Status:      string(r.Status),
				RunID:       r.RunID,
				DeviceID:    r.DeviceID,
				CreatedAt:   r.CreatedAt.UTC(),
			}
		},
		func(row routinesstore.RoutineRun) fire.RoutineRun {
			return fire.RoutineRun{
				FireID:      row.FireID,
				AccountID:   row.AccountID,
				RoutineID:   row.RoutineID,
				TriggerID:   row.TriggerID,
				ScheduledAt: row.ScheduledAt.UTC(),
				Status:      fire.RunStatus(row.Status),
				RunID:       row.RunID,
				DeviceID:    row.DeviceID,
				CreatedAt:   row.CreatedAt.UTC(),
			}
		},
	)
	if err != nil {
		t.Fatalf("AdaptRunStore: %v", err)
	}

	dispatcher, err := routinescloud.NewDispatcher(routinescloud.DispatcherConfig{
		Runs: adaptedRuns,
		Leases: routinescloud.LeaseResolverFunc(func(callCtx context.Context, botID string) (routinescloud.LeaseHolder, error) {
			cur, active, curErr := leaseMgr.Current(callCtx, botID)
			if curErr != nil {
				return routinescloud.LeaseHolder{}, curErr
			}
			if !active {
				return routinescloud.LeaseHolder{}, routinescloud.ErrNoLeaseHolder
			}
			sess, sessErr := hub.Sessions().GetForAccount(cur.AccountID, cur.DeviceID)
			reachable := sessErr == nil && sess != nil && !sess.IsClosed()
			devKind := devicesstore.DeviceKindDesktop
			if d, dErr := devStore.Devices.Get(callCtx, cur.DeviceID); dErr == nil {
				devKind = d.Kind
			}
			return routinescloud.LeaseHolder{
				BotID:      botID,
				AccountID:  cur.AccountID,
				DeviceID:   cur.DeviceID,
				Fence:      cur.Fence,
				ExpiresAt:  cur.ExpiresAt,
				DeviceKind: devKind,
				Reachable:  reachable,
			}, nil
		}),
		Commands: cmdQueue,
		Bus:      bus,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("routinescloud.NewDispatcher: %v", err)
	}

	scheduler, err := routinescloud.NewScheduler(routinescloud.SchedulerConfig{
		Source: routinescloud.RoutineSourceFunc(func(callCtx context.Context) ([]fire.Routine, error) {
			acctCtx := ports.WithAccount(callCtx, acmeAccountID)
			page, listErr := routStore.Routines().List(acctCtx, ports.ListOpts{Limit: 100})
			if listErr != nil {
				return nil, listErr
			}
			trigs, trigErr := routStore.Triggers().List(acctCtx, ports.ListOpts{Limit: 100})
			if trigErr != nil {
				return nil, trigErr
			}
			trigByRoutine := make(map[string][]fire.Trigger)
			for _, tr := range trigs.Items {
				trigByRoutine[tr.RoutineID] = append(trigByRoutine[tr.RoutineID], fire.Trigger{
					ID:        tr.ID,
					AccountID: tr.AccountID,
					RoutineID: tr.RoutineID,
					Kind:      fire.TriggerKind(tr.Kind),
					Spec:      json.RawMessage(tr.Spec),
				})
			}
			out := make([]fire.Routine, 0, len(page.Items))
			for _, r := range page.Items {
				if !r.Enabled {
					continue
				}
				out = append(out, fire.Routine{
					ID:            r.ID,
					AccountID:     r.AccountID,
					BotID:         r.BotID,
					Name:          r.Name,
					Instruction:   r.Instruction,
					Model:         json.RawMessage(r.Model),
					Enabled:       r.Enabled,
					RememberItems: r.RememberItems,
					Retry:         r.Retry,
					Version:       r.Version,
					Triggers:      trigByRoutine[r.ID],
				})
			}
			return out, nil
		}),
		Dispatcher: dispatcher,
		Elector:    routinescloud.AlwaysLeader{},
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("routinescloud.NewScheduler: %v", err)
	}
	if err := scheduler.Reload(ctx); err != nil {
		t.Fatalf("scheduler.Reload: %v", err)
	}

	c := &failoverCluster{
		t:              t,
		ctx:            ctx,
		clock:          clk,
		logBuf:         logBuf,
		logger:         logger,
		metricReader:   reader,
		meterProvider:  mp,
		spanExporter:   spanExp,
		traceProvider:  tp,
		telemetryProv:  telProv,
		tracer:         tp.Tracer("tests.e2e.failover"),
		coreStore:      cs,
		db:             cs.DB(),
		botsStore:      botsStore,
		devStore:       devStore,
		compStore:      compStore,
		routStore:      routStore,
		apprStore:      apprStore,
		auditChain:     auditChain,
		enforcer:       enf,
		bus:            bus,
		hub:            hub,
		hubSrv:         hubSrv,
		ingestor:       ingestor,
		cmdQueue:       cmdQueue,
		leaseMgr:       leaseMgr,
		placementSvc:   placementSvc,
		interruptedHdl: interruptedHdl,
		targetResolver: targetResolver,
		forwarder:      forwarder,
		dispatcher:     dispatcher,
		scheduler:      scheduler,
	}

	c.host = c.newHostNode(hostPub, hostPriv)
	c.companion = c.newCompanionNode(compPub, compPriv)

	c.connectHost()
	c.connectCompanion()

	return c
}

type cloudDeviceLookup struct {
	store *devicesstore.Store
}

func (l cloudDeviceLookup) GetDeviceByID(ctx context.Context, deviceID string) (devicesstore.Device, error) {
	return l.store.Devices.Get(ports.WithAccount(ctx, acmeAccountID), deviceID)
}

func (c *failoverCluster) newHostNode(pub ed25519.PublicKey, priv ed25519.PrivateKey) *hostNode {
	c.t.Helper()
	dbPath := filepath.Join(c.t.TempDir(), "hugod-host.db")
	st, err := botapp.OpenSQLiteStore(c.ctx, dbPath, c.logger)
	if err != nil {
		c.t.Fatalf("host OpenSQLiteStore: %v", err)
	}
	c.t.Cleanup(func() { _ = st.Close() })

	evLog, err := eventlog.New(c.ctx, st.DB(), eventlog.Config{
		DeviceID: hostDeviceID,
		Clock:    c.clock,
		Logger:   c.logger,
	})
	if err != nil {
		c.t.Fatalf("host eventlog.New: %v", err)
	}
	c.t.Cleanup(func() { _ = evLog.Close() })

	ob, err := syncoutbox.New(syncoutbox.Config{
		Store:        evLog,
		AccountID:    acmeAccountID,
		DeviceID:     hostDeviceID,
		PollInterval: 15 * time.Millisecond,
		BackoffMin:   10 * time.Millisecond,
		BackoffMax:   50 * time.Millisecond,
		Clock:        c.clock,
		Logger:       c.logger,
	})
	if err != nil {
		c.t.Fatalf("host outbox.New: %v", err)
	}

	driver := newMemoryEchoDriver("host")
	reg := engregistry.New()
	if err := reg.RegisterDriver("fake", driver); err != nil {
		c.t.Fatalf("host RegisterDriver: %v", err)
	}

	botSrv, err := botapi.NewServer(c.ctx, botapi.Config{
		Store:            st,
		Events:           evLog,
		Registry:         reg,
		DefaultAccountID: acmeAccountID,
		DefaultModelRef:  engregistry.ModelRef{Engine: "fake", Model: "fake-smart"},
		Clock:            c.clock,
		Logger:           c.logger,
	})
	if err != nil {
		c.t.Fatalf("host botapi.NewServer: %v", err)
	}
	c.t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = botSrv.Close(shutCtx)
	})

	// Seed matching local bot + conversation on the host SQLite store.
	now := c.clock.Now()
	if err := st.Repos().Bots.Put(c.ctx, botapp.BotRecord{
		ID:           atlasBotID,
		AccountID:    acmeAccountID,
		Name:         "atlas",
		Instructions: "You are Atlas, Acme Robotics operations assistant.\n" + memoryCodenameFact,
		ModelsJSON:   `{"main":{"engine":"fake","model":"fake-smart"}}`,
		Placement:    string(placement.PlacementHostWithFailover),
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		c.t.Fatalf("host seed bot: %v", err)
	}
	if err := st.Repos().Conversations.Put(c.ctx, botapp.ConversationRecord{
		ID:        failoverConvID,
		AccountID: acmeAccountID,
		BotID:     atlasBotID,
		Kind:      "direct",
		Title:     "Failover Drill Chat",
		CreatedAt: now,
	}); err != nil {
		c.t.Fatalf("host seed conversation: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(botSrv.IdentityMiddleware())
	gen.HandlerWithOptions(botSrv, gen.ChiServerOptions{
		BaseRouter: r,
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	})

	return &hostNode{
		t:        c.t,
		deviceID: hostDeviceID,
		privKey:  priv,
		pubKey:   pub,
		store:    st,
		events:   evLog,
		outbox:   ob,
		driver:   driver,
		botSrv:   botSrv,
		router:   r,
	}
}

func (c *failoverCluster) newCompanionNode(pub ed25519.PublicKey, priv ed25519.PrivateKey) *companionNode {
	c.t.Helper()
	dataDir := filepath.Join(c.t.TempDir(), "companion-data")
	dbPath := filepath.Join(dataDir, "hugod-companion.db")
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		c.t.Fatalf("companion mkdir: %v", err)
	}
	st, err := botapp.OpenSQLiteStore(c.ctx, dbPath, c.logger)
	if err != nil {
		c.t.Fatalf("companion OpenSQLiteStore: %v", err)
	}
	c.t.Cleanup(func() { _ = st.Close() })

	evLog, err := eventlog.New(c.ctx, st.DB(), eventlog.Config{
		DeviceID: companionDeviceID,
		Clock:    c.clock,
		Logger:   c.logger,
	})
	if err != nil {
		c.t.Fatalf("companion eventlog.New: %v", err)
	}
	c.t.Cleanup(func() { _ = evLog.Close() })

	ob, err := syncoutbox.New(syncoutbox.Config{
		Store:        evLog,
		AccountID:    acmeAccountID,
		DeviceID:     companionDeviceID,
		PollInterval: 15 * time.Millisecond,
		BackoffMin:   10 * time.Millisecond,
		BackoffMax:   50 * time.Millisecond,
		Clock:        c.clock,
		Logger:       c.logger,
	})
	if err != nil {
		c.t.Fatalf("companion outbox.New: %v", err)
	}

	driver := newMemoryEchoDriver("companion")
	reg := engregistry.New()
	if err := reg.RegisterDriver("fake", driver); err != nil {
		c.t.Fatalf("companion RegisterDriver: %v", err)
	}

	// Puller queries the real cloud SQLite tables so the companion only gets
	// memory, history, and routines that were durably synced to hugo-cloud.
	puller := companion.CloudStatePullerFunc(func(callCtx context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
		return c.pullBotSnapshotFromCloud(callCtx, req)
	})

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:        companionDeviceID,
		AccountID:       acmeAccountID,
		DataDir:         dataDir,
		Puller:          puller,
		Store:           st,
		Events:          evLog,
		Registry:        reg,
		DefaultModelRef: engregistry.ModelRef{Engine: "fake", Model: "fake-smart"},
		Clock:           c.clock,
		Telemetry:       c.telemetryProv,
		Logger:          c.logger,
	})
	if err != nil {
		c.t.Fatalf("companion.NewActivator: %v", err)
	}
	c.t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = act.Close(shutCtx)
	})

	cmdReg := commands.NewRegistry()
	if err := act.RegisterAppliers(cmdReg); err != nil {
		c.t.Fatalf("companion RegisterAppliers: %v", err)
	}

	inboxStore, err := commands.NewSQLiteInboxStore(c.ctx, st.DB())
	if err != nil {
		c.t.Fatalf("NewSQLiteInboxStore: %v", err)
	}
	inbox, err := commands.NewInbox(commands.InboxConfig{
		Registry:        cmdReg,
		Store:           inboxStore,
		Clock:           c.clock,
		Logger:          c.logger,
		TracerProvider:  c.traceProvider,
		RetryBackoffMin: 10 * time.Millisecond,
		RetryBackoffMax: 50 * time.Millisecond,
	})
	if err != nil {
		c.t.Fatalf("commands.NewInbox: %v", err)
	}

	// Companion HTTP router using generated OpenAPI types only.
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(botapi.IdentityMiddleware(acmeAccountID, c.logger))
	r.Post("/api/v1/conversations/{conversationId}/messages", func(w http.ResponseWriter, req *http.Request) {
		convID := strings.TrimSpace(chi.URLParam(req, "conversationId"))
		var body gen.SendMessageJSONRequestBody
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}
		text := extractTextFromSendMessageBody(body)
		acctCtx := ports.WithAccount(req.Context(), acmeAccountID)
		conv, convErr := st.Repos().Conversations.Get(acctCtx, convID)
		if convErr != nil {
			httpx.FromError(w, req, convErr)
			return
		}
		res, runErr := act.RunMessage(acctCtx, companion.MessageRequest{
			AccountID:      acmeAccountID,
			BotID:          conv.BotID,
			ConversationID: convID,
			Text:           text,
			Origin:         "user",
		})
		if runErr != nil {
			httpx.FromError(w, req, runErr)
			return
		}
		w.Header().Set(botapi.HeaderRunID, res.RunID)
		w.Header().Set("X-Hugo-Responder-Device", companionDeviceID)
		w.Header().Set("X-Hugo-Reply-Text", res.Text)
		convIDCopy := conv.ID
		kind := conv.Kind
		title := conv.Title
		botID := conv.BotID
		createdAt := conv.CreatedAt.UTC()
		resp := gen.Conversation{
			Id:        &convIDCopy,
			BotId:     &botID,
			Kind:      &kind,
			Title:     &title,
			CreatedAt: &createdAt,
		}
		_ = (gen.SendMessage200JSONResponse{Body: resp}).VisitSendMessageResponse(w)
	})

	return &companionNode{
		t:        c.t,
		deviceID: companionDeviceID,
		privKey:  priv,
		pubKey:   pub,
		store:    st,
		events:   evLog,
		outbox:   ob,
		registry: cmdReg,
		inbox:    inbox,
		act:      act,
		driver:   driver,
		router:   r,
	}
}

func extractTextFromSendMessageBody(body gen.SendMessageJSONRequestBody) string {
	if rawText, ok := body["text"].(string); ok && strings.TrimSpace(rawText) != "" {
		return rawText
	}
	if blocks, ok := body["blocks"].([]any); ok {
		var parts []string
		for _, item := range blocks {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok && strings.TrimSpace(t) != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func (c *failoverCluster) pullBotSnapshotFromCloud(ctx context.Context, req companion.PullRequest) (companion.BotSnapshot, error) {
	acctCtx := ports.WithAccount(ctx, req.AccountID)
	bot, err := c.botsStore.Bots().Get(acctCtx, req.BotID)
	if err != nil {
		return companion.BotSnapshot{}, err
	}
	botRec := botapp.BotRecord{
		ID:           bot.ID,
		AccountID:    bot.AccountID,
		Name:         bot.Name,
		Instructions: bot.Instructions,
		ModelsJSON:   string(bot.Models),
		Placement:    bot.Placement,
		ApprovalMode: bot.ApprovalMode,
		MemoryOn:     bot.MemoryOn,
		Version:      bot.Version,
		CreatedAt:    bot.CreatedAt,
	}
	if bot.ComputerID != nil {
		botRec.ComputerID = *bot.ComputerID
	}

	// Pull bot memory files + account shared memory from cloud SQLite.
	var memRows []botsstore.MemoryFile
	if err := c.db.WithContext(acctCtx).
		Where("account_id = ? AND (bot_id = ? OR bot_id = ?)", req.AccountID, req.BotID, req.AccountID).
		Order("path ASC").
		Find(&memRows).Error; err != nil {
		return companion.BotSnapshot{}, err
	}
	memSnaps := make([]companion.MemoryFileSnapshot, 0, len(memRows))
	for _, mf := range memRows {
		memSnaps = append(memSnaps, companion.MemoryFileSnapshot{
			Path:    mf.Path,
			Content: mf.Content,
			Rev:     mf.Rev,
			Shared:  mf.BotID == req.AccountID,
		})
	}

	// Pull conversations and synced messages from cloud SQLite.
	var convRows []botsstore.Conversation
	if err := c.db.WithContext(acctCtx).
		Where("account_id = ? AND bot_id = ?", req.AccountID, req.BotID).
		Order("created_at ASC").
		Find(&convRows).Error; err != nil {
		return companion.BotSnapshot{}, err
	}
	convs := make([]botapp.ConversationRecord, 0, len(convRows))
	var msgs []botapp.MessageRecord
	for _, cr := range convRows {
		title := ""
		if cr.Title != nil {
			title = *cr.Title
		}
		convs = append(convs, botapp.ConversationRecord{
			ID:        cr.ID,
			AccountID: cr.AccountID,
			BotID:     req.BotID,
			Kind:      cr.Kind,
			Title:     title,
			CreatedAt: cr.CreatedAt,
		})
		var msgRows []botsstore.Message
		if err := c.db.WithContext(acctCtx).
			Where("account_id = ? AND conversation_id = ?", req.AccountID, cr.ID).
			Order("created_at ASC, id ASC").
			Find(&msgRows).Error; err != nil {
			return companion.BotSnapshot{}, err
		}
		for _, mr := range msgRows {
			runID := ""
			if mr.RunID != nil {
				runID = *mr.RunID
			}
			msgs = append(msgs, botapp.MessageRecord{
				ID:             mr.ID,
				AccountID:      mr.AccountID,
				ConversationID: mr.ConversationID,
				Role:           mr.Role,
				BlocksJSON:     string(mr.Blocks),
				RunID:          runID,
				CreatedAt:      mr.CreatedAt,
			})
		}
	}

	// Pull enabled routines + triggers from cloud SQLite.
	var rtnRows []routinesstore.Routine
	if err := c.db.WithContext(acctCtx).
		Where("account_id = ? AND bot_id = ? AND enabled = ?", req.AccountID, req.BotID, true).
		Find(&rtnRows).Error; err != nil {
		return companion.BotSnapshot{}, err
	}
	rtnSnaps := make([]companion.RoutineSnapshot, 0, len(rtnRows))
	for _, rr := range rtnRows {
		var trRows []routinesstore.RoutineTrigger
		if err := c.db.WithContext(acctCtx).
			Where("account_id = ? AND routine_id = ?", req.AccountID, rr.ID).
			Find(&trRows).Error; err != nil {
			return companion.BotSnapshot{}, err
		}
		triggers := make([]fire.Trigger, 0, len(trRows))
		for _, tr := range trRows {
			triggers = append(triggers, fire.Trigger{
				ID:        tr.ID,
				AccountID: tr.AccountID,
				RoutineID: tr.RoutineID,
				Kind:      fire.TriggerKind(tr.Kind),
				Spec:      json.RawMessage(tr.Spec),
			})
		}
		rtnSnaps = append(rtnSnaps, companion.RoutineSnapshot{
			Routine: fire.Routine{
				ID:            rr.ID,
				AccountID:     rr.AccountID,
				BotID:         rr.BotID,
				Name:          rr.Name,
				Instruction:   rr.Instruction,
				Model:         json.RawMessage(rr.Model),
				Enabled:       rr.Enabled,
				RememberItems: rr.RememberItems,
				Retry:         rr.Retry,
				Version:       rr.Version,
				Triggers:      triggers,
			},
			Triggers:       triggers,
			CreatingChatID: failoverConvID,
		})
	}

	return companion.BotSnapshot{
		Bot:           botRec,
		Instructions:  bot.Instructions,
		MemoryFiles:   memSnaps,
		Conversations: convs,
		Messages:      msgs,
		Routines:      rtnSnaps,
	}, nil
}

func (c *failoverCluster) dialTunnel(deviceID string, priv ed25519.PrivateKey, handler http.Handler) *tunnelConn {
	c.t.Helper()
	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()

	wsURL := "ws" + strings.TrimPrefix(c.hubSrv.URL, "http") + "/api/v1/tunnel"
	ws, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		c.t.Fatalf("websocket.Dial(%s): %v", deviceID, err)
	}

	_, rawChallenge, err := ws.Read(dialCtx)
	if err != nil {
		c.t.Fatalf("read challenge(%s): %v", deviceID, err)
	}
	var ch tunnelhub.ChallengeFrame
	if err := json.Unmarshal(rawChallenge, &ch); err != nil {
		c.t.Fatalf("unmarshal challenge(%s): %v", deviceID, err)
	}
	nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
	if err != nil {
		c.t.Fatalf("decode nonce(%s): %v", deviceID, err)
	}
	sig, err := authdevices.SignChallenge(priv, nonce, deviceID, ch.ServerName)
	if err != nil {
		c.t.Fatalf("SignChallenge(%s): %v", deviceID, err)
	}
	authBytes, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  deviceID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   buildinfo.FullVersion(),
		Platform:  tunnelclient.DefaultClientPlatform,
	})
	if err != nil {
		c.t.Fatalf("marshal auth(%s): %v", deviceID, err)
	}
	if err := ws.Write(dialCtx, websocket.MessageText, authBytes); err != nil {
		c.t.Fatalf("write auth(%s): %v", deviceID, err)
	}
	_, rawReady, err := ws.Read(dialCtx)
	if err != nil {
		c.t.Fatalf("read ready(%s): %v", deviceID, err)
	}
	var ready tunnelhub.ReadyFrame
	if err := json.Unmarshal(rawReady, &ready); err != nil || ready.Type != "ready" {
		c.t.Fatalf("unexpected ready frame(%s): %s err=%v", deviceID, string(rawReady), err)
	}

	ws.SetReadLimit(-1)
	connCtx, connCancel := context.WithCancel(context.Background())
	netConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	ymxCfg := yamux.DefaultConfig()
	ymxCfg.LogOutput = io.Discard
	ymx, err := yamux.Server(netConn, ymxCfg)
	if err != nil {
		connCancel()
		c.t.Fatalf("yamux.Server(%s): %v", deviceID, err)
	}

	httpSrv := &http.Server{Handler: botapi.WithTunnelTransport(handler)}
	tc := &tunnelConn{
		ws:      ws,
		ymx:     ymx,
		httpSrv: httpSrv,
		cancel:  connCancel,
	}
	tc.wg.Add(1)
	go func() {
		defer tc.wg.Done()
		_ = httpSrv.Serve(&yamuxListener{ymx: ymx})
	}()

	waitForCondition(c.t, 3*time.Second, "hub session ready for "+deviceID, func() bool {
		sess, getErr := c.hub.Sessions().GetForAccount(acmeAccountID, deviceID)
		return getErr == nil && sess != nil && !sess.IsClosed()
	})
	return tc
}

func (c *failoverCluster) connectHost() {
	c.t.Helper()
	tc := c.dialTunnel(hostDeviceID, c.host.privKey, c.host.router)

	// Pump host outbox events over a real yamux sync stream to cloud ingest.
	outboxCtx, outboxCancel := context.WithCancel(ports.WithAccount(context.Background(), acmeAccountID))
	origCancel := tc.cancel
	tc.cancel = func() {
		outboxCancel()
		origCancel()
	}
	tc.wg.Add(1)
	go func() {
		defer tc.wg.Done()
		_ = c.host.outbox.Run(outboxCtx, func(_ context.Context) (io.ReadWriteCloser, error) {
			return tc.OpenStream()
		})
	}()

	c.host.mu.Lock()
	c.host.conn = tc
	c.host.killed.Store(false)
	c.host.mu.Unlock()

	c.t.Cleanup(func() {
		c.host.mu.Lock()
		conn := c.host.conn
		c.host.conn = nil
		c.host.mu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
	})
}

// killHost simulates an abrupt container kill (SIGKILL / docker kill) of the
// host node, dropping its tunnel and sync streams immediately without releasing
// the writer lease.
func (c *failoverCluster) killHost() {
	c.t.Helper()
	c.host.mu.Lock()
	conn := c.host.conn
	c.host.conn = nil
	c.host.killed.Store(true)
	c.host.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
	// Wait until the hub drops the host session.
	waitForCondition(c.t, 3*time.Second, "host session removed from hub after kill", func() bool {
		sess, err := c.hub.Sessions().GetForAccount(acmeAccountID, hostDeviceID)
		return err != nil || sess == nil || sess.IsClosed()
	})
}

func (c *failoverCluster) connectCompanion() {
	c.t.Helper()
	tc := c.dialTunnel(companionDeviceID, c.companion.privKey, c.companion.router)

	loopCtx, loopCancel := context.WithCancel(ports.WithAccount(context.Background(), acmeAccountID))
	origCancel := tc.cancel
	tc.cancel = func() {
		loopCancel()
		origCancel()
	}

	// Stream 1: companion command inbox (bot.activate, routine.fire).
	tc.wg.Add(1)
	go func() {
		defer tc.wg.Done()
		c.companion.inbox.RunSessionLoop(loopCtx, acmeAccountID, companionDeviceID, tunnelStreamSession{tc: tc})
	}()

	// Stream 2: companion event outbox -> cloud sync ingest.
	tc.wg.Add(1)
	go func() {
		defer tc.wg.Done()
		_ = c.companion.outbox.Run(loopCtx, func(_ context.Context) (io.ReadWriteCloser, error) {
			return tc.OpenStream()
		})
	}()

	c.companion.mu.Lock()
	c.companion.conn = tc
	c.companion.mu.Unlock()

	c.t.Cleanup(func() {
		c.companion.mu.Lock()
		conn := c.companion.conn
		c.companion.conn = nil
		c.companion.mu.Unlock()
		if conn != nil {
			_ = conn.Close()
		}
	})

	waitForCondition(c.t, 3*time.Second, "companion command stream registered on cloud queue", func() bool {
		return c.cmdQueue.HasActiveStream(acmeAccountID, companionDeviceID)
	})
}

// grantHostInitialLease grants fence=1 to acme-host-01 and configures host's
// local eventlog fence to match.
func (c *failoverCluster) grantHostInitialLease() lease.GrantResult {
	c.t.Helper()
	res, err := c.leaseMgr.Grant(c.ctx, atlasBotID, hostDeviceID)
	if err != nil {
		c.t.Fatalf("Grant(host): %v", err)
	}
	if err := c.host.events.SetFence(c.ctx, atlasBotID, res.Lease.Fence); err != nil {
		c.t.Fatalf("host SetFence(%d): %v", res.Lease.Fence, err)
	}
	return res
}

// writeAndSyncHostMemory writes MEMORY.md with the drill codename fact on the
// host and syncs it to cloud SQLite + device_events under the host's active fence.
func (c *failoverCluster) writeAndSyncHostMemory(fence int64) {
	c.t.Helper()
	content := fmt.Sprintf("# Atlas Memory Index\n\n- %s\n- Active workspace: Acme Robotics (acme), primary channel #ops.\n", memoryCodenameFact)
	now := c.clock.Now()
	if err := c.botsStore.MemoryFiles().Put(c.ctx, botsstore.MemoryFile{
		BotID:     atlasBotID,
		Path:      memstore.PathMemoryIndex,
		AccountID: acmeAccountID,
		Content:   content,
		Rev:       2,
		UpdatedAt: now,
	}); err != nil {
		c.t.Fatalf("cloud put MEMORY.md: %v", err)
	}
	prevRev := int64(1)
	env, err := c.host.events.Append(c.ctx, eventlog.AppendRequest{
		BotID: atlasBotID,
		Fence: &fence,
		At:    now,
		Event: gen.MemoryChangedEvent{
			Path:        memstore.PathMemoryIndex,
			Rev:         2,
			Actor:       "person:" + ownerEmail,
			Operation:   "update",
			PreviousRev: &prevRev,
		},
	})
	if err != nil {
		c.t.Fatalf("host append memory.changed: %v", err)
	}
	c.host.outbox.Notify()
	waitForCondition(c.t, 3*time.Second, "host memory.changed synced to cloud", func() bool {
		return c.host.outbox.AckedSeq() >= env.Seq
	})
}

type sendMessageOutcome struct {
	Status          int
	Target          tunnelforward.Target
	RunID           string
	ResponderDevice string
	ReplyText       string
	Body            []byte
}

func (c *failoverCluster) sendMessageThroughCloud(botID, convID, text string) sendMessageOutcome {
	c.t.Helper()
	payload, err := json.Marshal(gen.SendMessageJSONRequestBody{
		"blocks": []gen.EventMessageBlock{{Kind: "text", Text: text}},
	})
	if err != nil {
		c.t.Fatalf("marshal SendMessage body: %v", err)
	}

	req := httptest.NewRequest(
		http.MethodPost,
		"https://hugo.localtest.me/api/v1/conversations/"+convID+"/messages",
		bytes.NewReader(payload),
	)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	reqCtx := ports.WithAccount(context.Background(), acmeAccountID)
	reqCtx = enforcer.WithPrincipal(reqCtx, enforcer.Principal{
		Subject:   "user:" + ownerUserID,
		UserID:    ownerUserID,
		AccountID: acmeAccountID,
		Email:     ownerEmail,
	})
	req = req.WithContext(reqCtx)

	target, err := c.targetResolver.Resolve(reqCtx, botID)
	if err != nil {
		c.t.Fatalf("TargetResolver.Resolve(%s): %v", botID, err)
	}

	rec := httptest.NewRecorder()
	c.forwarder.ForwardForBot(rec, req, botID, tunnelforward.RouteOptions{
		OpClass: tunnelforward.OpClassMessage,
	})
	return sendMessageOutcome{
		Status:          rec.Code,
		Target:          target,
		RunID:           rec.Header().Get(botapi.HeaderRunID),
		ResponderDevice: rec.Header().Get("X-Hugo-Responder-Device"),
		ReplyText:       rec.Header().Get("X-Hugo-Reply-Text"),
		Body:            rec.Body.Bytes(),
	}
}

func (c *failoverCluster) cloudMessages(convID string) []botsstore.Message {
	c.t.Helper()
	var rows []botsstore.Message
	if err := c.db.WithContext(c.ctx).
		Where("account_id = ? AND conversation_id = ?", acmeAccountID, convID).
		Order("created_at ASC, id ASC").
		Find(&rows).Error; err != nil {
		c.t.Fatalf("query cloud messages: %v", err)
	}
	return rows
}

func (c *failoverCluster) cloudRun(runID string) botsstore.Run {
	c.t.Helper()
	r, err := c.botsStore.Runs().Get(c.ctx, runID)
	if err != nil {
		c.t.Fatalf("cloudRun(%s): %v", runID, err)
	}
	return r
}

func (c *failoverCluster) cloudRoutineRuns(routineID string) []routinesstore.RoutineRun {
	c.t.Helper()
	var rows []routinesstore.RoutineRun
	if err := c.db.WithContext(c.ctx).
		Where("account_id = ? AND routine_id = ?", acmeAccountID, routineID).
		Order("created_at ASC, fire_id ASC").
		Find(&rows).Error; err != nil {
		c.t.Fatalf("query cloud routine_runs: %v", err)
	}
	return rows
}

// collectLeaseTakeoverCounts reads OTel metrics from the ManualReader, verifies
// service.version and low-cardinality attributes (zero entity IDs), and returns
// counts per takeover reason plus the collected ResourceMetrics for otel_assert.
func (c *failoverCluster) collectLeaseTakeoverCounts() (map[string]int64, *metricdata.ResourceMetrics) {
	c.t.Helper()
	var rm metricdata.ResourceMetrics
	if err := c.metricReader.Collect(context.Background(), &rm); err != nil {
		c.t.Fatalf("metricReader.Collect: %v", err)
	}

	resAttrs := map[string]string{}
	for _, kv := range rm.Resource.Attributes() {
		resAttrs[string(kv.Key)] = kv.Value.String()
	}
	if resAttrs["service.version"] != buildinfo.FullVersion() {
		c.t.Fatalf("OTel resource service.version = %q, want %q", resAttrs["service.version"], buildinfo.FullVersion())
	}

	forbiddenIDs := map[string]bool{
		"account_id": true, "user_id": true, "bot_id": true,
		"run_id": true, "conversation_id": true, "device_id": true,
	}

	counts := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricLeaseTakeovers {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic {
				c.t.Fatalf("metric %s expected monotonic Int64 Sum, got %T", m.Name, m.Data)
			}
			for _, dp := range sum.DataPoints {
				var reason string
				iter := dp.Attributes.Iter()
				for iter.Next() {
					k := string(iter.Attribute().Key)
					if forbiddenIDs[k] {
						c.t.Fatalf("metric %s carries forbidden ID attribute %q", m.Name, k)
					}
					if k == "reason" {
						reason = iter.Attribute().Value.String()
					}
				}
				counts[reason] += dp.Value
			}
		}
	}
	return counts, &rm
}

// verifyMetricsWithOtelAssert validates OTLP JSONL metrics against
// scripts/stack/otel_assert.py (no entity IDs, buildinfo version stamped).
func (c *failoverCluster) verifyMetricsWithOtelAssert(rm *metricdata.ResourceMetrics) {
	c.t.Helper()
	pyPath, err := exec.LookPath("python3")
	if err != nil {
		return
	}
	scriptPath := filepath.Join(repoRootDir(c.t), "scripts", "stack", "otel_assert.py")
	if _, err := os.Stat(scriptPath); err != nil {
		return
	}

	otelDir := c.t.TempDir()
	resAttrs := make([]map[string]any, 0)
	for _, kv := range rm.Resource.Attributes() {
		resAttrs = append(resAttrs, map[string]any{
			"key":   string(kv.Key),
			"value": map[string]any{"stringValue": kv.Value.String()},
		})
	}
	var otlpMetrics []map[string]any
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				dps := make([]map[string]any, 0, len(sum.DataPoints))
				for _, dp := range sum.DataPoints {
					attrs := make([]map[string]any, 0)
					iter := dp.Attributes.Iter()
					for iter.Next() {
						attrs = append(attrs, map[string]any{
							"key":   string(iter.Attribute().Key),
							"value": map[string]any{"stringValue": iter.Attribute().Value.String()},
						})
					}
					dps = append(dps, map[string]any{
						"asInt":      fmt.Sprintf("%d", dp.Value),
						"attributes": attrs,
					})
				}
				otlpMetrics = append(otlpMetrics, map[string]any{
					"name": m.Name,
					"unit": m.Unit,
					"sum": map[string]any{
						"dataPoints":  dps,
						"isMonotonic": sum.IsMonotonic,
					},
				})
			}
		}
	}

	payload := map[string]any{
		"resourceMetrics": []any{
			map[string]any{
				"resource": map[string]any{"attributes": resAttrs},
				"scopeMetrics": []any{
					map[string]any{
						"scope":   map[string]any{"name": telemetry.InstrumentationName},
						"metrics": otlpMetrics,
					},
				},
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		c.t.Fatalf("marshal OTLP metrics: %v", err)
	}
	if err := os.WriteFile(filepath.Join(otelDir, "metrics.jsonl"), append(raw, '\n'), 0o600); err != nil {
		c.t.Fatalf("write metrics.jsonl: %v", err)
	}
	if err := os.WriteFile(filepath.Join(otelDir, "traces.jsonl"), []byte{}, 0o600); err != nil {
		c.t.Fatalf("write traces.jsonl: %v", err)
	}

	specPath := filepath.Join(repoRootDir(c.t), "docs", "spec", "OBSERVABILITY.md")
	cmd := exec.Command(pyPath, scriptPath,
		"--dir", otelDir,
		"--spec", specPath,
		"--expected-version", buildinfo.FullVersion(),
		"--require", telemetry.MetricLeaseTakeovers,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		c.t.Fatalf("otel_assert.py failed: %v\noutput:\n%s", err, string(out))
	}
}

// logDrillOutcome emits a secret-free structured ver.ver_e2e_failover record
// carrying trace correlation and required ticket fields.
func (c *failoverCluster) logDrillOutcome(ctx context.Context, botID, runID, outcome string) {
	spanCtx, span := c.tracer.Start(ctx, "ver.ver_e2e_failover")
	defer span.End()
	c.logger.InfoContext(spanCtx, failoverLogEvent,
		"account_id", acmeAccountID,
		"bot_id", botID,
		"run_id", runID,
		"outcome", outcome,
	)
}

func (c *failoverCluster) assertFailoverLogSchema(wantOutcomes []string, forbiddenSubstrings []string) {
	c.t.Helper()
	raw := c.logBuf.String()
	for _, forbidden := range forbiddenSubstrings {
		if forbidden != "" && strings.Contains(raw, forbidden) {
			c.t.Fatalf("structured logs leaked forbidden content %q", forbidden)
		}
	}

	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			c.t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		if rec["msg"] != failoverLogEvent {
			continue
		}
		for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
			if _, ok := rec[field]; !ok {
				c.t.Fatalf("%s log missing required field %q: %s", failoverLogEvent, field, line)
			}
		}
		if rec["version"] != buildinfo.FullVersion() {
			c.t.Fatalf("%s log version = %v, want %q", failoverLogEvent, rec["version"], buildinfo.FullVersion())
		}
		if tid, _ := rec["trace_id"].(string); len(tid) != 32 {
			c.t.Fatalf("%s log missing 32-hex trace_id: %s", failoverLogEvent, line)
		}
		if sid, _ := rec["span_id"].(string); len(sid) != 16 {
			c.t.Fatalf("%s log missing 16-hex span_id: %s", failoverLogEvent, line)
		}
		if out, ok := rec["outcome"].(string); ok {
			seen[out] = true
		}
	}

	missing := make([]string, 0)
	for _, want := range wantOutcomes {
		if !seen[want] {
			missing = append(missing, want)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		c.t.Fatalf("%s missing expected outcomes %v (saw %v)", failoverLogEvent, missing, seen)
	}
}

func waitForCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, desc)
		}
		<-ticker.C
	}
}

func repoRootDir(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cur := wd
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			t.Fatalf("cannot locate repo root from %s", wd)
		}
		cur = parent
	}
}

func extractMessageTexts(msgs []botsstore.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		var blocks []gen.EventMessageBlock
		if err := json.Unmarshal(m.Blocks, &blocks); err == nil {
			var parts []string
			for _, b := range blocks {
				if b.Text != "" {
					parts = append(parts, b.Text)
				}
			}
			out = append(out, m.Role+":"+strings.Join(parts, " "))
		}
	}
	return out
}

func runFailoverToCompanion(t *testing.T, c *failoverCluster) (placement.FailoverOutcome, time.Duration) {
	t.Helper()
	wallStart := time.Now()
	c.killHost()

	// Advance deterministic clock past 45s lease TTL (still strictly under 60s SLA).
	c.clock.Advance(lease.DefaultLeaseTTL + time.Second)

	outcome, err := placement.CoordinateFailover(
		c.ctx,
		c.placementSvc,
		c.leaseMgr,
		c.interruptedHdl,
		nil,
		atlasBotID,
	)
	if err != nil {
		t.Fatalf("CoordinateFailover: %v", err)
	}

	// Wait for companion to receive, pull cloud state, hydrate memory, and ack bot.activate.
	waitForCondition(t, 5*time.Second, "companion bot.activate applied at fence "+fmt.Sprint(outcome.LeaseTransition.Lease.Fence), func() bool {
		info, ok := c.companion.act.Bot(acmeAccountID, atlasBotID)
		return ok && info != nil && info.Fence == outcome.LeaseTransition.Lease.Fence
	})

	elapsed := time.Since(wallStart)
	if elapsed >= failoverSLA {
		t.Fatalf("failover wall-clock duration %s exceeded SLA %s", elapsed, failoverSLA)
	}
	return outcome, elapsed
}

// startHostConversationAndInFlightRun runs turn 1 on the host, syncs memory +
// messages + an in-flight mid-conversation run to cloud under fence=1.
func startHostConversationAndInFlightRun(t *testing.T, c *failoverCluster) (fence int64, turn1MsgCount int) {
	t.Helper()
	grant := c.grantHostInitialLease()
	fence = grant.Lease.Fence
	if fence != 1 {
		t.Fatalf("initial host lease fence = %d, want 1", fence)
	}

	c.writeAndSyncHostMemory(fence)

	// Send turn 1 through cloud forwarder -> routed over host's real yamux tunnel.
	turn1 := c.sendMessageThroughCloud(atlasBotID, failoverConvID, "Confirm launch codename before maintenance.")
	if turn1.Status != http.StatusOK {
		t.Fatalf("host turn 1 HTTP status = %d, want 200 (body=%s)", turn1.Status, string(turn1.Body))
	}
	if turn1.Target.DeviceID != hostDeviceID {
		t.Fatalf("turn 1 routed to device %q, want host %q", turn1.Target.DeviceID, hostDeviceID)
	}
	if turn1.RunID == "" {
		t.Fatalf("turn 1 response missing %s header", botapi.HeaderRunID)
	}

	// Wait for host's turn 1 user + assistant messages and run.finished event
	// to project into cloud SQLite before appending the in-flight run / killing host.
	waitForCondition(t, 5*time.Second, "host turn 1 messages and finished run synced to cloud", func() bool {
		msgs := c.cloudMessages(failoverConvID)
		hasUser, hasAssistant := false, false
		for _, m := range msgs {
			if m.Role == "user" {
				hasUser = true
			}
			if m.Role == "assistant" {
				hasAssistant = true
			}
		}
		if !hasUser || !hasAssistant {
			return false
		}
		r, getErr := c.botsStore.Runs().Get(c.ctx, turn1.RunID)
		return getErr == nil && r.Status == "done"
	})
	turn1MsgCount = len(c.cloudMessages(failoverConvID))

	// Simulate an active mid-conversation run on the host at fence=1 right before kill.
	now := c.clock.Now()
	env, err := c.host.events.Append(c.ctx, eventlog.AppendRequest{
		BotID:          atlasBotID,
		ConversationID: failoverConvID,
		RunID:          hostInFlightRunID,
		Fence:          &fence,
		At:             now,
		Event: gen.RunStartedEvent{
			RunID:     hostInFlightRunID,
			Origin:    "chat",
			Status:    "running",
			StartedAt: now.Format(time.RFC3339Nano),
		},
	})
	if err != nil {
		t.Fatalf("host append run.started: %v", err)
	}
	c.host.outbox.Notify()
	waitForCondition(t, 5*time.Second, "host in-flight run synced to cloud", func() bool {
		if c.host.outbox.AckedSeq() < env.Seq {
			return false
		}
		r, getErr := c.botsStore.Runs().Get(c.ctx, hostInFlightRunID)
		return getErr == nil && r.Status == "running" && r.Fence == fence
	})

	// Ensure no unexpected error exists when checking active lease on host.
	if _, err := c.leaseMgr.ValidateFence(c.ctx, atlasBotID, hostDeviceID, fence); err != nil {
		t.Fatalf("ValidateFence(host, %d): %v", fence, err)
	}
	return fence, turn1MsgCount
}

// ensureUnusedImportCheck keeps error helpers clean across test files.
var _ = errors.Is
