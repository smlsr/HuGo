// Ticket: CAP-TASK-TRANSFER-ATTACH-02
package transfer_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/transfer"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	botAtlas   = "01J0SEED0000000000000B0T01"
	runOne     = "01J0SEED000000000000RVN001"
	runTwo     = "01J0SEED000000000000RVN002"
	devHost    = "01J0SEED000000000000DEV001"
	devComp    = "01J0SEED000000000000DEV002"
	userOwner  = "01J00000000000000000000001"
	packSHAOne = "9f2c5b1e7a3d4c6b8e0f1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f"
)

type stubClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *stubClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stubClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type memLeaseGranter struct {
	mu          sync.Mutex
	leases      map[string]lease.Lease
	pinCalls    int
	pinErr      error
	staleFence  bool
	wrongHolder string
}

func newMemLeaseGranter(initial lease.Lease) *memLeaseGranter {
	return &memLeaseGranter{
		leases: map[string]lease.Lease{initial.BotID: initial},
	}
}

func (m *memLeaseGranter) Current(_ context.Context, botID string) (lease.Lease, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[botID]
	return l, ok, nil
}

func (m *memLeaseGranter) Pin(_ context.Context, botID, deviceID string, _ ...lease.GrantOptions) (lease.GrantResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pinCalls++
	if m.pinErr != nil {
		return lease.GrantResult{}, m.pinErr
	}
	cur := m.leases[botID]
	holder := deviceID
	if m.wrongHolder != "" {
		holder = m.wrongHolder
	}
	nextFence := cur.Fence + 1
	if m.staleFence {
		nextFence = cur.Fence
	}
	next := lease.Lease{
		BotID:     botID,
		AccountID: cur.AccountID,
		DeviceID:  holder,
		Fence:     nextFence,
		ExpiresAt: time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC),
	}
	m.leases[botID] = next
	return lease.GrantResult{Lease: next}, nil
}

type fakeAuditRecorder struct {
	mu     sync.Mutex
	events []transfer.TransferAuditEvent
	err    error
}

func (a *fakeAuditRecorder) RecordTransferAudit(_ context.Context, ev transfer.TransferAuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.err != nil {
		return a.err
	}
	a.events = append(a.events, ev)
	return nil
}

type fakeDeviceTransport struct {
	mu               sync.Mutex
	promptPackSHA    string
	extraBytes       int64
	resumedOn        map[string]string // targetDeviceID -> envelopeText
	resumedBundles   map[string]park.TransferBundle
	closedSources    map[string]int64 // sourceDeviceID:runID -> toFence
	cancelledSources map[string]int   // sourceDeviceID:runID -> count
	resumeErr        error
	onPark           func(tx xferstore.RunTransfer)
}

func newFakeDeviceTransport(packSHA string) *fakeDeviceTransport {
	return &fakeDeviceTransport{
		promptPackSHA:    packSHA,
		resumedOn:        make(map[string]string),
		resumedBundles:   make(map[string]park.TransferBundle),
		closedSources:    make(map[string]int64),
		cancelledSources: make(map[string]int),
	}
}

func (t *fakeDeviceTransport) ParkAndExport(_ context.Context, sourceDeviceID string, tx xferstore.RunTransfer, _, _ bool) (transfer.ExportedSnapshot, error) {
	t.mu.Lock()
	hook := t.onPark
	t.mu.Unlock()
	if hook != nil {
		hook(tx)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	b := park.TransferBundle{
		Version:           park.TransferBundleVersion,
		TransferID:        tx.ID,
		RunID:             tx.RunID,
		AccountID:         tx.AccountID,
		BotID:             tx.BotID,
		ConversationID:    "01J0SEED000000000000C0NV01",
		SourceDeviceID:    sourceDeviceID,
		TargetDeviceID:    tx.TargetDeviceID,
		Mode:              tx.Mode,
		FromFence:         tx.FromFence,
		PromptPackSHA:     t.promptPackSHA,
		KVSnapshotVersion: 12,
		NotMoved:          park.DefaultNotMoved,
	}
	raw, _ := json.Marshal(b)
	manifest, _ := json.Marshal([]park.WorkspaceFileEntry{{Path: "notes.md", SHA256: strings.Repeat("1", 64), SizeBytes: 64}})
	return transfer.ExportedSnapshot{
		BundleBytes:       raw,
		ManifestBytes:     manifest,
		PromptPackSHA:     t.promptPackSHA,
		KVSnapshotVersion: 12,
		AttachmentCount:   2,
		AttachmentBytes:   t.extraBytes,
	}, nil
}

func (t *fakeDeviceTransport) ResumeOnTarget(_ context.Context, targetDeviceID string, _ xferstore.RunTransfer, bundleBytes, _ []byte, envelopeText string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.resumeErr != nil {
		return t.resumeErr
	}
	var b park.TransferBundle
	if err := json.Unmarshal(bundleBytes, &b); err != nil {
		return err
	}
	t.resumedOn[targetDeviceID] = envelopeText
	t.resumedBundles[targetDeviceID] = b
	return nil
}

func (t *fakeDeviceTransport) CloseSource(_ context.Context, sourceDeviceID, runID, _ string, toFence int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closedSources[sourceDeviceID+":"+runID] = toFence
	return nil
}

func (t *fakeDeviceTransport) ResumeSourceAfterCancel(_ context.Context, sourceDeviceID, runID string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cancelledSources[sourceDeviceID+":"+runID]++
	return nil
}

type stubLiveness struct {
	mu     sync.Mutex
	online map[string]bool
}

func (l *stubLiveness) IsDeviceOnline(_ context.Context, dev xferstore.DeviceInfo) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.online[dev.ID]
}

type harness struct {
	store     *xferstore.Store
	svc       *transfer.Service
	leases    *memLeaseGranter
	transport *fakeDeviceTransport
	auditor   *fakeAuditRecorder
	liveness  *stubLiveness
	bus       *fakes.MemoryBus
	blobs     *fakes.MemoryBlobs
	reader    *sdkmetric.ManualReader
	dbExec    func(string) error
}

func newHarness(t *testing.T, initialHolder string, afterParked func(context.Context, xferstore.RunTransfer), maxBytes int64) *harness {
	t.Helper()
	db, err := xferstore.OpenSQLite("file:" + filepath.Join(t.TempDir(), "xfer.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	clk := &stubClock{now: time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)}
	st, err := xferstore.New(db, clk)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	if err := st.EnsureSQLiteSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSQLiteSchema: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE bots (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, name TEXT NOT NULL, placement TEXT NOT NULL, deleted_at TEXT)`,
		`CREATE TABLE runs (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, bot_id TEXT NOT NULL, conversation_id TEXT NOT NULL, status TEXT NOT NULL, fence INTEGER NOT NULL, started_at TEXT NOT NULL)`,
		`CREATE TABLE approvals (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, run_id TEXT NOT NULL, status TEXT NOT NULL)`,
		`CREATE TABLE devices (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, last_seen_at TEXT, revoked_at TEXT, created_at TEXT NOT NULL)`,
		`INSERT INTO bots VALUES ('01J0SEED0000000000000B0T01', '01J0000000000000000000ACME', 'atlas', 'local', NULL)`,
		`INSERT INTO runs VALUES ('01J0SEED000000000000RVN001', '01J0000000000000000000ACME', '01J0SEED0000000000000B0T01', '01J0SEED000000000000C0NV01', 'waiting_user', 41, '2026-12-12T13:00:00Z')`,
		`INSERT INTO runs VALUES ('01J0SEED000000000000RVN002', '01J0000000000000000000ACME', '01J0SEED0000000000000B0T01', '01J0SEED000000000000C0NV02', 'running', 41, '2026-12-12T13:05:00Z')`,
		`INSERT INTO devices VALUES ('01J0SEED000000000000DEV001', '01J0000000000000000000ACME', 'acme-host-01', 'desktop', '2026-12-12T13:59:30Z', NULL, '2026-01-01T00:00:00Z')`,
		`INSERT INTO devices VALUES ('01J0SEED000000000000DEV002', '01J0000000000000000000ACME', 'acme-companion-01', 'companion', '2026-12-12T13:59:45Z', NULL, '2026-01-01T00:05:00Z')`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("seed stmt: %v", err)
		}
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(mp.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	leases := newMemLeaseGranter(lease.Lease{
		BotID:     botAtlas,
		AccountID: acctAcme,
		DeviceID:  initialHolder,
		Fence:     41,
		ExpiresAt: clk.now.Add(time.Hour),
	})
	transport := newFakeDeviceTransport(packSHAOne)
	auditor := &fakeAuditRecorder{}
	liveness := &stubLiveness{online: map[string]bool{devHost: true, devComp: true}}
	bus := fakes.NewMemoryBus(clk)
	blobs := fakes.NewMemoryBlobs(clk)

	svc, err := transfer.NewService(transfer.Config{
		Store:           st,
		Blobs:           blobs,
		Bus:             bus,
		Leases:          leases,
		Transport:       transport,
		Auditor:         auditor,
		Liveness:        liveness,
		Clock:           clk,
		Telemetry:       &telemetry.Providers{Instruments: inst, MeterProvider: mp},
		MaxBundleBytes:  maxBytes,
		AfterParkedHook: afterParked,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return &harness{
		store:     st,
		svc:       svc,
		leases:    leases,
		transport: transport,
		auditor:   auditor,
		liveness:  liveness,
		bus:       bus,
		blobs:     blobs,
		reader:    reader,
		dbExec:    func(q string) error { return db.Exec(q).Error },
	}
}

func TestAC1_HostToCompanionTransferPreservesPromptPackAndInjectsEnvelope(t *testing.T) {
	h := newHarness(t, devHost, nil, 0)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	reqSub, err := h.bus.Subscribe(ctx, transfer.TopicTransferRequested)
	if err != nil {
		t.Fatalf("subscribe requested: %v", err)
	}
	defer func() { _ = reqSub.Unsubscribe() }()
	compSub, err := h.bus.Subscribe(ctx, transfer.TopicTransferCompleted)
	if err != nil {
		t.Fatalf("subscribe completed: %v", err)
	}
	defer func() { _ = compSub.Unsubscribe() }()

	tx, err := h.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement:  xferstore.PlacementCompanion,
		Mode:             xferstore.ModeCheckpoint,
		Reason:           "Closing laptop; finish on Atlas box.",
		IncludeWorkspace: true,
		IncludeKV:        true,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err != nil {
		t.Fatalf("CreateRunTransfer: %v", err)
	}
	if tx.Status != xferstore.StatusResumed {
		t.Fatalf("status = %q, want resumed", tx.Status)
	}
	if tx.SourceDeviceID != devHost || tx.TargetDeviceID != devComp {
		t.Fatalf("devices = %s -> %s, want %s -> %s", tx.SourceDeviceID, tx.TargetDeviceID, devHost, devComp)
	}
	if tx.FromFence != 41 || tx.ToFence == nil || *tx.ToFence != 42 {
		t.Fatalf("fences = %d -> %v, want 41 -> 42", tx.FromFence, tx.ToFence)
	}
	if tx.PromptPackSHA == nil || *tx.PromptPackSHA != packSHAOne {
		t.Fatalf("prompt_pack_sha = %v, want %s", tx.PromptPackSHA, packSHAOne)
	}
	if tx.SnapshotSHA256 == nil || len(*tx.SnapshotSHA256) != 64 {
		t.Fatalf("snapshot_sha256 = %v, want 64-hex sha", tx.SnapshotSHA256)
	}
	select {
	case ev := <-reqSub.Messages():
		if !strings.Contains(string(ev.Payload), `"status":"requested"`) {
			t.Errorf("requested event payload = %s", string(ev.Payload))
		}
	case <-time.After(time.Second):
		t.Errorf("timed out waiting for %s event", transfer.TopicTransferRequested)
	}
	select {
	case ev := <-compSub.Messages():
		if !strings.Contains(string(ev.Payload), `"status":"resumed"`) {
			t.Errorf("completed event payload = %s", string(ev.Payload))
		}
	case <-time.After(time.Second):
		t.Errorf("timed out waiting for %s event", transfer.TopicTransferCompleted)
	}

	// Verify target received identical prompt_pack_sha and locked envelope.transfer listing what did not move.
	env := h.transport.resumedOn[devComp]
	if !strings.Contains(env, "[envelope.transfer | locked]") ||
		!strings.Contains(env, "acme-host-01") ||
		!strings.Contains(env, "acme-companion-01") ||
		!strings.Contains(env, "browser_profiles") ||
		!strings.Contains(env, "computer_sessions") {
		t.Errorf("unexpected envelope.transfer: %s", env)
	}
	if b := h.transport.resumedBundles[devComp]; b.PromptPackSHA != packSHAOne {
		t.Errorf("target bundle prompt_pack_sha = %q, want %q", b.PromptPackSHA, packSHAOne)
	}
	if len(h.auditor.events) != 1 || h.auditor.events[0].Action != "transfer.create" {
		t.Errorf("audit events = %+v, want 1 pre-dispatch transfer.create", h.auditor.events)
	}

	// Verify OTel metrics recorded (hugo.transfer.events & hugo.transfer.duration).
	var rm metricdata.ResourceMetrics
	if err := h.reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	seenMetrics := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			seenMetrics[m.Name] = true
		}
	}
	if !seenMetrics[telemetry.MetricTransferEvents] || !seenMetrics[telemetry.MetricTransferDuration] {
		t.Errorf("metrics = %v, want both %s and %s", seenMetrics, telemetry.MetricTransferEvents, telemetry.MetricTransferDuration)
	}
}

func TestAC2_CompanionToHostTransferResumesHostAndClosesCompanionCopy(t *testing.T) {
	h := newHarness(t, devComp, nil, 0)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	tx, err := h.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement:  xferstore.PlacementHost,
		Mode:             xferstore.ModeLive,
		Reason:           "Host is back online.",
		IncludeWorkspace: true,
		IncludeKV:        true,
		PinPlacement:     true,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err != nil {
		t.Fatalf("CreateRunTransfer companion -> host: %v", err)
	}
	if tx.Status != xferstore.StatusResumed {
		t.Fatalf("status = %q, want resumed", tx.Status)
	}
	if tx.SourceDeviceID != devComp || tx.TargetDeviceID != devHost {
		t.Fatalf("devices = %s -> %s, want %s -> %s", tx.SourceDeviceID, tx.TargetDeviceID, devComp, devHost)
	}
	if _, ok := h.transport.resumedOn[devHost]; !ok {
		t.Fatalf("expected run to resume on host device %s", devHost)
	}
	if gotFence := h.transport.closedSources[devComp+":"+runOne]; gotFence != 42 {
		t.Fatalf("companion copy closed fence = %d, want 42", gotFence)
	}
	curLease, _, _ := h.leases.Current(ctx, botAtlas)
	if curLease.DeviceID != devHost || curLease.Fence != 42 {
		t.Fatalf("current lease = %+v, want holder=%s fence=42", curLease, devHost)
	}
}

func TestAC3_OfflineTargetRefusedWith409AndRunUntouched(t *testing.T) {
	h := newHarness(t, devHost, nil, 0)
	h.liveness.online[devComp] = false
	ctx := ports.WithAccount(context.Background(), acctAcme)

	_, err := h.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if !errors.Is(err, transfer.ErrTargetOffline) {
		t.Fatalf("err = %v, want ErrTargetOffline", err)
	}

	// Verify run lease and transfer table were completely untouched.
	curLease, _, _ := h.leases.Current(ctx, botAtlas)
	if curLease.DeviceID != devHost || curLease.Fence != 41 {
		t.Errorf("lease changed on offline target refusal: %+v", curLease)
	}
	page, err := h.svc.ListForRun(ctx, runOne, "", 10)
	if err != nil || len(page.Items) != 0 {
		t.Errorf("expected 0 transfer rows after offline refusal, got %d (err=%v)", len(page.Items), err)
	}
}

func TestAC4_CancelWhileShippingResumesSourceAndMarksCancelled(t *testing.T) {
	var svcRef *transfer.Service
	ctx := ports.WithAccount(context.Background(), acctAcme)

	h := newHarness(t, devHost, func(hookCtx context.Context, tx xferstore.RunTransfer) {
		// Simulate user cancelling while transfer is in parked/shipping state (before lease grant).
		cancelled, err := svcRef.CancelTransfer(hookCtx, tx.ID, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
		if err != nil {
			t.Errorf("CancelTransfer in parked state failed: %v", err)
		}
		if cancelled.Status != xferstore.StatusCancelled {
			t.Errorf("cancelled.Status = %q, want cancelled", cancelled.Status)
		}
	}, 0)
	svcRef = h.svc

	tx, err := h.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err != nil {
		t.Fatalf("CreateRunTransfer: %v", err)
	}
	if tx.Status != xferstore.StatusCancelled {
		t.Fatalf("final status = %q, want cancelled", tx.Status)
	}
	if h.transport.cancelledSources[devHost+":"+runOne] != 1 {
		t.Errorf("expected source device %s to resume run %s in place once, got %d", devHost, runOne, h.transport.cancelledSources[devHost+":"+runOne])
	}
	// Lease must NEVER have advanced to target.
	curLease, _, _ := h.leases.Current(ctx, botAtlas)
	if curLease.DeviceID != devHost || curLease.Fence != 41 {
		t.Errorf("lease mutated despite pre-grant cancel: %+v", curLease)
	}
}

func TestBundleSizeCapOpenApprovalAuditFailClosedAndMoveTaskTool(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)

	// 1. Bundle exceeding HUGO_TRANSFER_MAX_BUNDLE_BYTES is refused and marked failed(bundle_too_large).
	h := newHarness(t, devHost, nil, 1024)
	h.transport.extraBytes = 4096
	failedTx, err := h.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if !errors.Is(err, transfer.ErrBundleTooLarge) {
		t.Fatalf("oversized bundle err = %v, want ErrBundleTooLarge", err)
	}
	if failedTx.Status != xferstore.StatusFailed || failedTx.FailureCode == nil || *failedTx.FailureCode != transfer.FailureCodeBundleTooLarge {
		t.Errorf("failedTx = %+v, want failed/bundle_too_large", failedTx)
	}

	// 2. Open approval card refuses transfer with ErrOpenApproval (409).
	h2 := newHarness(t, devHost, nil, 0)
	if err := h2.dbExec(`INSERT INTO approvals VALUES ('appr_1', '01J0000000000000000000ACME', '01J0SEED000000000000RVN001', 'open')`); err != nil {
		t.Fatalf("insert approval: %v", err)
	}
	if _, err := h2.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner}); !errors.Is(err, transfer.ErrOpenApproval) {
		t.Fatalf("open approval err = %v, want ErrOpenApproval", err)
	}

	// 3. Audit recorder failure fails closed before mutating run_transfers.
	h3 := newHarness(t, devHost, nil, 0)
	h3.auditor.err = errors.New("audit disk full")
	if _, err := h3.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner}); !errors.Is(err, transfer.ErrAuditFailed) {
		t.Fatalf("audit failure err = %v, want ErrAuditFailed", err)
	}

	// 4. TransferBotTasks batch moves all active runs of the bot under one batch_id.
	h4 := newHarness(t, devHost, nil, 0)
	batch, err := h4.svc.TransferBotTasks(ctx, botAtlas, transfer.BatchTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
		PinPlacement:    true,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err != nil {
		t.Fatalf("TransferBotTasks: %v", err)
	}
	if batch.BatchID == "" || len(batch.Items) != 2 {
		t.Fatalf("batch = %+v, want batch_id and 2 items", batch)
	}

	// 5. move_task tool + MoveTaskPolicyGate: tainted runs denied, clean runs default ask, dispatch transfers run.
	taintedDec, err := transfer.MoveTaskPolicyGate(ctx, nil, ports.PolicyRequest{Tainted: true, Mode: ports.PolicyModeAsk})
	if err != nil || taintedDec.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("tainted move_task decision = %+v, err=%v, want deny", taintedDec, err)
	}
	cleanDec, err := transfer.MoveTaskPolicyGate(ctx, nil, ports.PolicyRequest{Tainted: false, Mode: ports.PolicyModeAsk})
	if err != nil || cleanDec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("clean move_task decision = %+v, err=%v, want ask", cleanDec, err)
	}

	h5 := newHarness(t, devHost, nil, 0)
	reg := loop.NewToolRegistry()
	if err := transfer.RegisterTools(reg, h5.svc); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}
	toolRes, err := reg.Dispatch(ctx, loop.ToolContext{
		AccountID: acctAcme,
		BotID:     botAtlas,
		RunID:     runOne,
		Call: ports.ToolCall{
			ID:        "tc_move_1",
			Name:      transfer.ToolMoveTask,
			Arguments: json.RawMessage(`{"target_placement":"companion","mode":"checkpoint","reason":"hand off"}`),
		},
	})
	if err != nil || toolRes.IsError {
		t.Fatalf("move_task dispatch: res=%+v err=%v", toolRes, err)
	}
	if !strings.Contains(toolRes.Content, `"status":"resumed"`) {
		t.Errorf("move_task output = %s, want status resumed", toolRes.Content)
	}
}

func TestGrantCommitPointPinFailureAndBatchTwoPhase(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)

	// 1. Cancel before ClaimGrant must NEVER call leases.Pin.
	var svcRef *transfer.Service
	hCancel := newHarness(t, devHost, func(hookCtx context.Context, tx xferstore.RunTransfer) {
		if _, err := svcRef.CancelTransfer(hookCtx, tx.ID, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner}); err != nil {
			t.Errorf("CancelTransfer: %v", err)
		}
	}, 0)
	svcRef = hCancel.svc
	tx, err := hCancel.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err != nil || tx.Status != xferstore.StatusCancelled {
		t.Fatalf("cancelled tx = %+v err=%v", tx, err)
	}
	if hCancel.leases.pinCalls != 0 {
		t.Fatalf("leases.Pin called %d times on cancelled transfer, want 0", hCancel.leases.pinCalls)
	}

	// 2. Post-park pre-lease failure (Pin error) MUST resume parked source (B3).
	hPinErr := newHarness(t, devHost, nil, 0)
	hPinErr.leases.pinErr = errors.New("lease backend unavailable")
	failedPin, err := hPinErr.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err == nil || failedPin.Status != xferstore.StatusFailed {
		t.Fatalf("pin failure tx = %+v err=%v", failedPin, err)
	}
	if hPinErr.transport.cancelledSources[devHost+":"+runOne] != 1 {
		t.Fatalf("expected source resume on pre-lease Pin failure, got %d", hPinErr.transport.cancelledSources[devHost+":"+runOne])
	}

	// 3. Post-Pin failure (ResumeOnTarget error) MUST NOT resume source (target holds fence).
	hResErr := newHarness(t, devHost, nil, 0)
	hResErr.transport.resumeErr = park.ErrPinnedModelUnavailable
	failedRes, err := hResErr.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err == nil || failedRes.Status != xferstore.StatusFailed || failedRes.FailureCode == nil || *failedRes.FailureCode != transfer.FailureCodePinnedModelUnavailable {
		t.Fatalf("resume failure tx = %+v err=%v", failedRes, err)
	}
	if hResErr.transport.cancelledSources[devHost+":"+runOne] != 0 {
		t.Fatalf("source must NOT be resumed after Pin moved lease, got %d", hResErr.transport.cancelledSources[devHost+":"+runOne])
	}

	// 4. Stale Pin fence (<= fromFence) fails cleanly without fabricating fromFence+1 (#2).
	hStale := newHarness(t, devHost, nil, 0)
	hStale.leases.staleFence = true
	if _, err := hStale.svc.CreateRunTransfer(ctx, runOne, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner}); err == nil {
		t.Fatal("expected error when leases.Pin returns stale fence <= fromFence")
	}

	// 5. Two-phase TransferBotTasks pins bot lease EXACTLY ONCE for multi-run batch (#2).
	hBatch := newHarness(t, devHost, nil, 0)
	batch, err := hBatch.svc.TransferBotTasks(ctx, botAtlas, transfer.BatchTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
		PinPlacement:    true,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err != nil {
		t.Fatalf("TransferBotTasks: %v", err)
	}
	if hBatch.leases.pinCalls != 1 {
		t.Fatalf("TransferBotTasks called leases.Pin %d times for 2 runs, want exactly 1", hBatch.leases.pinCalls)
	}
	if len(batch.Items) != 2 {
		t.Fatalf("batch items = %d, want 2", len(batch.Items))
	}
	for i, item := range batch.Items {
		if item.Status != xferstore.StatusResumed {
			t.Errorf("batch.Items[%d].Status = %q, want resumed", i, item.Status)
		}
		if item.ToFence == nil || *item.ToFence != 42 {
			t.Errorf("batch.Items[%d].ToFence = %v, want 42", i, item.ToFence)
		}
	}
}

func TestMoveTaskPolicyGateAndDecorator(t *testing.T) {
	ctx := context.Background()
	allowAll := ports.AllowAllPolicy{}

	// Tainted runs MUST be denied in EVERY mode including PolicyModeFull (#3).
	for _, mode := range []ports.PolicyMode{ports.PolicyModeAsk, ports.PolicyModeAuto, ports.PolicyModeFull} {
		dec, err := transfer.MoveTaskPolicyGate(ctx, allowAll, ports.PolicyRequest{
			Call:    ports.ToolCall{Name: transfer.ToolMoveTask},
			Mode:    mode,
			Tainted: true,
		})
		if err != nil || dec.Outcome != ports.PolicyOutcomeDeny {
			t.Fatalf("tainted mode=%s decision = %+v err=%v, want deny", mode, dec, err)
		}
	}

	// Untainted Allow from base policy is floored to Ask unless PolicyModeFull.
	for _, mode := range []ports.PolicyMode{ports.PolicyModeAsk, ports.PolicyModeAuto} {
		dec, err := transfer.MoveTaskPolicyGate(ctx, allowAll, ports.PolicyRequest{
			Call:    ports.ToolCall{Name: transfer.ToolMoveTask},
			Mode:    mode,
			Tainted: false,
		})
		if err != nil || dec.Outcome != ports.PolicyOutcomeAsk {
			t.Fatalf("untainted mode=%s decision = %+v err=%v, want ask", mode, dec, err)
		}
	}
	decFull, err := transfer.MoveTaskPolicyGate(ctx, allowAll, ports.PolicyRequest{
		Call:    ports.ToolCall{Name: transfer.ToolMoveTask},
		Mode:    ports.PolicyModeFull,
		Tainted: false,
	})
	if err != nil || decFull.Outcome != ports.PolicyOutcomeAllow {
		t.Fatalf("untainted full mode decision = %+v err=%v, want allow", decFull, err)
	}

	// GatePolicy decorator routes ONLY ToolMoveTask through MoveTaskPolicyGate.
	gated := transfer.GatePolicy(allowAll)
	moveDec, err := gated.Decide(ctx, ports.PolicyRequest{
		Call:    ports.ToolCall{Name: transfer.ToolMoveTask},
		Mode:    ports.PolicyModeFull,
		Tainted: true,
	})
	if err != nil || moveDec.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("GatePolicy(move_task tainted full) = %+v err=%v, want deny", moveDec, err)
	}
	otherDec, err := gated.Decide(ctx, ports.PolicyRequest{
		Call:    ports.ToolCall{Name: "read_file"},
		Mode:    ports.PolicyModeAsk,
		Tainted: true,
	})
	if err != nil || otherDec.Outcome != ports.PolicyOutcomeAllow {
		t.Fatalf("GatePolicy(other tool) = %+v err=%v, want allow from base", otherDec, err)
	}

	// Tracker-backed taint checker (Tainted / IsTainted) denies move_task under
	// PolicyModeFull even when req.Tainted == false, fails closed on lookup error,
	// and is forwarded through GatePolicy.
	trackerPol := &fakeTrackerPolicy{taintedRuns: map[string]bool{"run_tainted": true}}
	decTracker, err := transfer.MoveTaskPolicyGate(ctx, trackerPol, ports.PolicyRequest{
		RunID:   "run_tainted",
		Call:    ports.ToolCall{Name: transfer.ToolMoveTask},
		Mode:    ports.PolicyModeFull,
		Tainted: false,
	})
	if err != nil || decTracker.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("tracker-tainted move_task in full mode = %+v err=%v, want deny", decTracker, err)
	}
	trackerPol.err = errors.New("taint tracker unavailable")
	decTrackerErr, err := transfer.MoveTaskPolicyGate(ctx, trackerPol, ports.PolicyRequest{
		RunID:   "run_clean",
		Call:    ports.ToolCall{Name: transfer.ToolMoveTask},
		Mode:    ports.PolicyModeFull,
		Tainted: false,
	})
	if err != nil || decTrackerErr.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("tracker error move_task = %+v err=%v, want fail-closed deny", decTrackerErr, err)
	}
	trackerPol.err = nil
	gatedTracker := transfer.GatePolicy(trackerPol)
	tc, ok := gatedTracker.(interface {
		Tainted(context.Context, string) (bool, error)
		IsTainted(context.Context, string) (bool, error)
	})
	if !ok {
		t.Fatalf("GatePolicy must forward Tainted and IsTainted")
	}
	if isTainted, err := tc.Tainted(ctx, "run_tainted"); err != nil || !isTainted {
		t.Fatalf("gatedTracker.Tainted(run_tainted) = (%v, %v), want (true, nil)", isTainted, err)
	}
	if isTainted, err := tc.IsTainted(ctx, "run_clean"); err != nil || isTainted {
		t.Fatalf("gatedTracker.IsTainted(run_clean) = (%v, %v), want (false, nil)", isTainted, err)
	}

	isTaintedPol := &fakeIsTaintedPolicy{taintedRuns: map[string]bool{"run_iso": true}}
	decIsTainted, err := transfer.MoveTaskPolicyGate(ctx, isTaintedPol, ports.PolicyRequest{
		RunID:   "run_iso",
		Call:    ports.ToolCall{Name: transfer.ToolMoveTask},
		Mode:    ports.PolicyModeFull,
		Tainted: false,
	})
	if err != nil || decIsTainted.Outcome != ports.PolicyOutcomeDeny {
		t.Fatalf("IsTainted policy move_task = %+v err=%v, want deny", decIsTainted, err)
	}
}

type fakeTrackerPolicy struct {
	taintedRuns map[string]bool
	err         error
}

func (f *fakeTrackerPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: req.Kind}, nil
}

func (f *fakeTrackerPolicy) Tainted(_ context.Context, runID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.taintedRuns[runID], nil
}

type fakeIsTaintedPolicy struct {
	taintedRuns map[string]bool
}

func (f *fakeIsTaintedPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: req.Kind}, nil
}

func (f *fakeIsTaintedPolicy) IsTainted(_ context.Context, runID string) (bool, error) {
	return f.taintedRuns[runID], nil
}

func TestBatchTransferClaimGrantFailureRollsBackRemainingParkedRuns(t *testing.T) {
	h := newHarness(t, devHost, nil, 0)
	ctx := ports.WithAccount(context.Background(), acctAcme)

	// Force Phase 2a ClaimGrant on item 0 to fail with a non-cancellation error
	// AFTER both item 0 and item 1 have been parked.
	var firstTxID string
	var parkCalls int
	h.transport.onPark = func(tx xferstore.RunTransfer) {
		parkCalls++
		if parkCalls == 1 {
			firstTxID = tx.ID
			return
		}
		if parkCalls == 2 && firstTxID != "" {
			// Item 0 is already committed in status='parked'. Move it to 'resumed'
			// so Phase 2a ClaimGrant(item 0) returns ErrInvalidTransition while
			// item 1 is still parked.
			_ = h.dbExec("UPDATE run_transfers SET status = 'resumed' WHERE id = '" + firstTxID + "'")
		}
	}

	batch, err := h.svc.TransferBotTasks(ctx, botAtlas, transfer.BatchTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err == nil {
		t.Fatalf("expected ClaimGrant failure from TransferBotTasks, got nil (batch=%+v)", batch)
	}
	if len(batch.Items) != 2 {
		t.Fatalf("batch.Items len = %d, want 2 (both item 0 and remaining parked item 1)", len(batch.Items))
	}

	// Verify item 1 was rolled back out of 'parked' to 'failed' (never stranded).
	var item1ID string
	for _, it := range batch.Items {
		if it.ID != firstTxID {
			item1ID = it.ID
		}
	}
	if item1ID == "" {
		t.Fatalf("expected second transfer item in batch.Items: %+v", batch.Items)
	}
	gotItem1, err := h.svc.Get(ctx, item1ID)
	if err != nil {
		t.Fatalf("Get(item1): %v", err)
	}
	if gotItem1.Status != xferstore.StatusFailed {
		t.Fatalf("item1 status = %q, want failed (must not be stranded in parked)", gotItem1.Status)
	}

	// Both runs must be resumed on sourceDev via ResumeSourceAfterCancel.
	h.transport.mu.Lock()
	resumedRun1 := h.transport.cancelledSources[devHost+":"+runOne]
	resumedRun2 := h.transport.cancelledSources[devHost+":"+runTwo]
	h.transport.mu.Unlock()
	if resumedRun1 != 1 || resumedRun2 != 1 {
		t.Fatalf("ResumeSourceAfterCancel counts = (runOne:%d, runTwo:%d), want (1, 1)", resumedRun1, resumedRun2)
	}

	// Future transfer on runTwo must NOT be blocked by a stranded in-flight row.
	h.transport.onPark = nil
	followUp, err := h.svc.CreateRunTransfer(ctx, runTwo, transfer.CreateTransferInput{
		TargetPlacement: xferstore.PlacementCompanion,
		Mode:            xferstore.ModeCheckpoint,
	}, transfer.Actor{Kind: xferstore.ActorUser, ID: userOwner})
	if err != nil {
		t.Fatalf("follow-up CreateRunTransfer(runTwo) failed (stranded in-flight?): %v", err)
	}
	if followUp.Status != xferstore.StatusResumed {
		t.Fatalf("follow-up status = %q, want resumed", followUp.Status)
	}
}
