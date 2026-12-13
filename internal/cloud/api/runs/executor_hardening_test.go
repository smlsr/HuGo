package runs_test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	"github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/cloud/api/runs"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/cloud/offline"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	storeapprovals "github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

// --- Shared test doubles ---

type testBus struct {
	mu   sync.RWMutex
	subs map[string]map[*testSub]struct{}
}

func newTestBus() *testBus {
	return &testBus{subs: make(map[string]map[*testSub]struct{})}
}

type testSub struct {
	bus   *testBus
	topic string
	ch    chan ports.BusMessage
	once  sync.Once
}

func (s *testSub) Messages() <-chan ports.BusMessage { return s.ch }

func (s *testSub) Unsubscribe() error {
	s.once.Do(func() {
		s.bus.mu.Lock()
		if m, ok := s.bus.subs[s.topic]; ok {
			delete(m, s)
			if len(m) == 0 {
				delete(s.bus.subs, s.topic)
			}
		}
		close(s.ch)
		s.bus.mu.Unlock()
	})
	return nil
}

func (b *testBus) Publish(_ context.Context, topic string, payload []byte) error {
	cp := append([]byte(nil), payload...)
	b.mu.RLock()
	defer b.mu.RUnlock()
	for s := range b.subs[topic] {
		select {
		case s.ch <- ports.BusMessage{Topic: topic, Payload: cp}:
		default:
		}
	}
	return nil
}

func (b *testBus) Subscribe(ctx context.Context, topic string) (ports.Subscription, error) {
	s := &testSub{bus: b, topic: topic, ch: make(chan ports.BusMessage, 64)}
	b.mu.Lock()
	if b.subs[topic] == nil {
		b.subs[topic] = make(map[*testSub]struct{})
	}
	b.subs[topic][s] = struct{}{}
	b.mu.Unlock()
	go func() {
		<-ctx.Done()
		_ = s.Unsubscribe()
	}()
	return s, nil
}

// burstDriver emits N text deltas in a tight loop to exercise lossless SSE fan-out.
type burstDriver struct {
	*fake.Driver
	count int
	gate  <-chan struct{}
}

func (d *burstDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if d.gate != nil {
		select {
		case <-d.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var sb strings.Builder
	for i := 0; i < d.count; i++ {
		chunk := fmt.Sprintf("c%03d ", i)
		sb.WriteString(chunk)
		if out != nil {
			out <- ports.Delta{Kind: ports.DeltaText, Text: chunk}
		}
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: sb.String()}},
		Usage:      ports.TokenUsage{InputTokens: 50, OutputTokens: d.count, TotalTokens: 50 + d.count},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

// slowFlushingRecorder simulates a slow SSE HTTP consumer while remaining race-free.
type slowFlushingRecorder struct {
	mu      sync.Mutex
	headers http.Header
	code    int
	buf     bytes.Buffer
	writes  int
}

func newSlowFlushingRecorder() *slowFlushingRecorder {
	return &slowFlushingRecorder{headers: make(http.Header)}
}

func (r *slowFlushingRecorder) Header() http.Header { return r.headers }
func (r *slowFlushingRecorder) WriteHeader(code int) {
	r.mu.Lock()
	r.code = code
	r.mu.Unlock()
}
func (r *slowFlushingRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.writes++
	n := r.writes
	_, _ = r.buf.Write(p)
	r.mu.Unlock()
	if n%40 == 0 {
		time.Sleep(2 * time.Millisecond)
	}
	return len(p), nil
}
func (r *slowFlushingRecorder) Flush() {}
func (r *slowFlushingRecorder) BodyString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.buf.String()
}

// 1. Findings #10 + Opus M1/M2/M3: Multi-replica device_events persistence, peer SSE, and peer CancelRun.
func TestCR024_MultiReplicaDeviceEventsSSEAndCancel(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	if err := devices.MigrateSQLiteCloudTables(context.Background(), cs.SQLDB()); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	dStore, err := devices.NewStore(cs.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	bus := newTestBus()
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J000000000000000000BOTM1",
		AccountID:    cr024Acct,
		Name:         "Peer Cloud Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	if err := bStore.Bots().Put(acctCtx, botRec); err != nil {
		t.Fatalf("Bots.Put: %v", err)
	}
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONVM01",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	if err := bStore.Conversations().Put(acctCtx, conv); err != nil {
		t.Fatalf("Conversations.Put: %v", err)
	}

	// Sub-test A: Replica A executes run; Replica B streams live SSE over Bus + device_events.
	gate := make(chan struct{})
	regA := engregistry.New()
	_ = regA.RegisterDriver("fake", &burstDriver{Driver: fake.New(), count: 12, gate: gate})

	execA, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Devices:        dStore.Devices,
		DeviceEvents:   dStore.DeviceEvents,
		Bus:            bus,
		DriverResolver: regA.DriverForRole,
		PollInterval:   20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor A: %v", err)
	}
	t.Cleanup(func() { _ = execA.Close(context.Background()) })

	// Replica B shares DB + DeviceEvents + Bus, with ZERO local streams!
	execB, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:           "test",
		DB:            cs.DB(),
		Dialect:       corestore.DialectSQLite,
		Bots:          bStore.Bots(),
		Conversations: bStore.Conversations(),
		Messages:      bStore.Messages(),
		Runs:          bStore.Runs(),
		Devices:       dStore.Devices,
		DeviceEvents:  dStore.DeviceEvents,
		Bus:           bus,
		PollInterval:  20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor B: %v", err)
	}
	t.Cleanup(func() { _ = execB.Close(context.Background()) })

	runsHandlerB, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		DeviceEvents:  dStore.DeviceEvents,
		Enforcer:      enf,
		CloudExecutor: execB,
	})
	if err != nil {
		t.Fatalf("runs.New B: %v", err)
	}

	run1 := bots.Run{
		ID:             "01J00000000000000000RUNM01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, run1)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "hello multi-replica"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGM01",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &run1.ID,
		CreatedAt:      time.Now().UTC(),
	})

	if err := execA.EnqueueRun(acctCtx, botRec, conv, run1, ""); err != nil {
		t.Fatalf("EnqueueRun run1: %v", err)
	}

	sseDone := make(chan string, 1)
	go func() {
		req := withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+run1.ID+"/events", nil))
		req.Header.Set("Accept", "text/event-stream")
		rec := httptest.NewRecorder()
		runsHandlerB.StreamRunEvents(rec, req, run1.ID, gen.StreamRunEventsParams{})
		sseDone <- rec.Body.String()
	}()

	time.Sleep(40 * time.Millisecond)
	close(gate)

	var sseBody string
	select {
	case sseBody = <-sseDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for peer-replica SSE stream to complete")
	}
	if !strings.Contains(sseBody, "event: run.finished") {
		t.Fatalf("peer-replica SSE missing run.finished: %s", sseBody)
	}
	if !strings.Contains(sseBody, "c011") {
		t.Fatalf("peer-replica SSE missing streamed delta c011: %s", sseBody)
	}

	// Verify virtual cloud device row & persisted device_events rows exist with valid FK & monotonic seq.
	virtDevID := runs.CloudVirtualDeviceID(cr024Acct)
	if _, err := dStore.Devices.Get(acctCtx, virtDevID); err != nil {
		t.Fatalf("virtual cloud device %s missing in devices table: %v", virtDevID, err)
	}
	evPage, err := dStore.DeviceEvents.List(acctCtx, ports.ListOpts{
		Limit:  100,
		Filter: map[string]string{"device_id": virtDevID},
	})
	if err != nil || len(evPage.Items) == 0 {
		t.Fatalf("expected persisted device_events under %s, got count=%d err=%v", virtDevID, len(evPage.Items), err)
	}

	// Sub-test B: Replica A runs blocking driver; Replica B cancels via HTTP POST /cancel!
	blockDrv := &blockingDriver{Driver: fake.New(), started: make(chan struct{})}
	regBlock := engregistry.New()
	_ = regBlock.RegisterDriver("fake", blockDrv)
	execABlock, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Devices:        dStore.Devices,
		DeviceEvents:   dStore.DeviceEvents,
		Bus:            bus,
		DriverResolver: regBlock.DriverForRole,
		PollInterval:   20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor A block: %v", err)
	}
	t.Cleanup(func() { _ = execABlock.Close(context.Background()) })

	run2 := bots.Run{
		ID:             "01J00000000000000000RUNM02",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, run2)
	if err := execABlock.EnqueueRun(acctCtx, botRec, conv, run2, ""); err != nil {
		t.Fatalf("EnqueueRun run2: %v", err)
	}
	select {
	case <-blockDrv.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for run2 to start")
	}

	// Cancel on Replica B (which does NOT hold run2 in its local streams map).
	cancelReq := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+run2.ID+"/cancel", bytes.NewBufferString(`{"reason":"peer_cancel"}`)))
	cancelReq.Header.Set("Content-Type", "application/json")
	cancelW := httptest.NewRecorder()
	runsHandlerB.CancelRun(cancelW, cancelReq, run2.ID, gen.CancelRunParams{})
	if cancelW.Code != http.StatusOK {
		t.Fatalf("peer CancelRun status = %d, want 200; body=%s", cancelW.Code, cancelW.Body.String())
	}
	got2, err := bStore.Runs().Get(acctCtx, run2.ID)
	if err != nil || got2.Status != "cancelled" {
		t.Fatalf("expected run2 status=cancelled, got %+v err=%v", got2, err)
	}
}

// 2. Finding #12 / Opus M9: Lossless SSE fan-out under a 350-event burst to a slow consumer.
func TestCR024_LosslessSSEFanoutUnderHeavyBurst(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTB01",
		AccountID:    cr024Acct,
		Name:         "Burst Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONVB01",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNB01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "burst"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGB01",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runRec.ID,
		CreatedAt:      time.Now().UTC(),
	})

	const totalChunks = 350
	gate := make(chan struct{})
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", &burstDriver{Driver: fake.New(), count: totalChunks, gate: gate})

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		DriverResolver: reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	h, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		Enforcer:      enf,
		CloudExecutor: exec,
	})
	if err != nil {
		t.Fatalf("runs.New: %v", err)
	}

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	rec := newSlowFlushingRecorder()
	done := make(chan struct{})
	go func() {
		req := withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runRec.ID+"/events", nil))
		req.Header.Set("Accept", "text/event-stream")
		h.StreamRunEvents(rec, req, runRec.ID, gen.StreamRunEventsParams{})
		close(done)
	}()

	time.Sleep(30 * time.Millisecond)
	close(gate)

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for slow SSE consumer")
	}

	body := rec.BodyString()
	deltaCount := 0
	hasFinished := false
	scanner := bufio.NewScanner(strings.NewReader(body))
	for scanner.Scan() {
		line := scanner.Text()
		if line == "event: run.delta" {
			deltaCount++
		}
		if line == "event: run.finished" {
			hasFinished = true
		}
	}
	if deltaCount != totalChunks {
		t.Fatalf("delivered run.delta count = %d, want %d (dropped events!)", deltaCount, totalChunks)
	}
	if !hasFinished {
		t.Fatalf("missing terminal event: run.finished in slow SSE burst stream")
	}
}

// 3. Finding #13 / Opus M6: UsageMeter metering + cache/thinking tokens + budget hard stop.
type richTokenDriver struct {
	*fake.Driver
	called atomic.Int32
}

func (d *richTokenDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.called.Add(1)
	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaText, Text: "metered answer"}
		close(out)
	}
	return &ports.Message{
		Role:   ports.RoleAssistant,
		Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "metered answer"}},
		Usage: ports.TokenUsage{
			InputTokens:     100,
			CacheReadTokens: 30,
			OutputTokens:    40,
			TotalTokens:     170, // 30 thinking/reasoning tokens
		},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

type budgetDenyMeter struct {
	ports.UsageMeter
}

func (b budgetDenyMeter) CheckBudget(_ context.Context, _ string, _ int64, _ ports.HostedBy) (ports.BudgetCheckResult, error) {
	return ports.BudgetCheckResult{Allowed: false, HasBudget: true, Exceeded: true, HardStop: true}, ports.ErrBudgetExceeded
}

func TestCR024_UsageMeterAndBudgetHardStop(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	billStore, err := storebilling.New(storebilling.DialectSQLite, cs.DB())
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := billStore.MigrateSQLite(context.Background()); err != nil {
		t.Fatalf("billStore.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(context.Background(), cs.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	um, err := meter.New(billStore)
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTU01",
		AccountID:    cr024Acct,
		Name:         "Metered Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONVU01",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNU01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "bill me"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGU01",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runRec.ID,
		CreatedAt:      time.Now().UTC(),
	})

	drv := &richTokenDriver{Driver: fake.New()}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", drv)
	_ = reg.RegisterDriver("google", drv)

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		UsageMeter:     um,
		DriverResolver: reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	runsH, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		UsageMeter:    um,
		Enforcer:      enf,
		CloudExecutor: exec,
	})
	if err != nil {
		t.Fatalf("runs.New: %v", err)
	}

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := bStore.Runs().Get(acctCtx, runRec.ID)
		if err == nil && got.Status == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Verify run.Usage preserves cache_read_tokens and reasoning_tokens/thinking_tokens!
	gotRun, err := bStore.Runs().Get(acctCtx, runRec.ID)
	if err != nil || gotRun.Status != "done" || gotRun.Usage == nil {
		t.Fatalf("expected done run with Usage, got %+v err=%v", gotRun, err)
	}
	var usageMap map[string]any
	if err := json.Unmarshal(*gotRun.Usage, &usageMap); err != nil {
		t.Fatalf("unmarshal run.Usage: %v", err)
	}
	if usageMap["cache_read_tokens"] != float64(30) || usageMap["reasoning_tokens"] != float64(30) || usageMap["total_tokens"] != float64(170) {
		t.Fatalf("run.Usage lost cache/reasoning tokens: %+v", usageMap)
	}

	// Verify GET /api/v1/runs/{runId}/usage returns the metered ledger row!
	usageReq := withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runRec.ID+"/usage", nil))
	usageW := httptest.NewRecorder()
	runsH.GetRunUsage(usageW, usageReq, runRec.ID)
	if usageW.Code != http.StatusOK {
		t.Fatalf("GetRunUsage status = %d, want 200; body=%s", usageW.Code, usageW.Body.String())
	}
	var receipt gen.RunUsageReceipt
	if err := json.Unmarshal(usageW.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("unmarshal receipt: %v", err)
	}
	if receipt.TotalEvents < 1 || receipt.TotalTokens.CacheReadTokens != 30 || receipt.TotalTokens.ReasoningTokens != 30 {
		t.Fatalf("unexpected usage receipt: %+v", receipt)
	}

	// Budget hard-stop on hugo_cloud (Vertex) refuses inference before calling driver.
	drvDeny := &richTokenDriver{Driver: fake.New()}
	regDeny := engregistry.New()
	_ = regDeny.RegisterDriver("google", drvDeny)
	execDeny, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "test",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		UsageMeter:      budgetDenyMeter{UsageMeter: um},
		VertexProjectID: "hugo-test-proj",
		DriverResolver:  regDeny.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor deny: %v", err)
	}
	t.Cleanup(func() { _ = execDeny.Close(context.Background()) })

	botVertex := botRec
	botVertex.ID = "01J00000000000000000BOTU02"
	botVertex.Models = bots.JSON(`{"main":{"engine":"google","model":"gemini-3-flash-preview"}}`)
	_ = bStore.Bots().Put(acctCtx, botVertex)

	runBudget := bots.Run{
		ID:             "01J00000000000000000RUNU02",
		AccountID:      cr024Acct,
		BotID:          botVertex.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runBudget)
	if err := execDeny.EnqueueRun(acctCtx, botVertex, conv, runBudget, ""); err != nil {
		t.Fatalf("EnqueueRun budget deny: %v", err)
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := bStore.Runs().Get(acctCtx, runBudget.ID)
		if err == nil && got.Status == "failed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	gotBudget, _ := bStore.Runs().Get(acctCtx, runBudget.ID)
	if gotBudget.Status != "failed" {
		t.Fatalf("expected budget-exceeded run status=failed, got %q", gotBudget.Status)
	}
	if drvDeny.called.Load() != 0 {
		t.Fatalf("expected driver not to be invoked after CheckBudget hard stop, called=%d", drvDeny.called.Load())
	}
}

// 4. Finding #14: CancelRun CAS returns 409 Conflict without overwriting done status or wiping Usage.
func TestCR024_CancelRunCASConflictPreservesDoneAndUsage(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTC01",
		AccountID:    cr024Acct,
		Name:         "CAS Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONVC01",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)

	ended := time.Now().UTC()
	origUsage := bots.JSON(`{"input_tokens":42,"output_tokens":18,"total_tokens":60}`)
	doneRun := bots.Run{
		ID:             "01J00000000000000000RUNC01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "done",
		Usage:          &origUsage,
		StartedAt:      ended.Add(-time.Second),
		EndedAt:        &ended,
	}
	_ = bStore.Runs().Put(acctCtx, doneRun)

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:      "test",
		DB:       cs.DB(),
		Dialect:  corestore.DialectSQLite,
		Bots:     bStore.Bots(),
		Messages: bStore.Messages(),
		Runs:     bStore.Runs(),
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	h, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		Enforcer:      enf,
		CloudExecutor: exec,
	})
	if err != nil {
		t.Fatalf("runs.New: %v", err)
	}

	// Direct CancelAndPersist on a done run MUST return ErrConflict and preserve done + Usage.
	got, err := exec.CancelAndPersist(acctCtx, cr024Acct, doneRun.ID, "too_late")
	if !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("CancelAndPersist on done run: err = %v, want ErrConflict", err)
	}
	if got.Status != "done" || got.Usage == nil || !strings.Contains(string(*got.Usage), `"total_tokens":60`) {
		t.Fatalf("CancelAndPersist mutated terminal run: %+v", got)
	}

	// HTTP CancelRun on a done run returns 409 Conflict.
	req := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+doneRun.ID+"/cancel", bytes.NewBufferString(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.CancelRun(w, req, doneRun.ID, gen.CancelRunParams{})
	if w.Code != http.StatusConflict {
		t.Fatalf("CancelRun on done run status = %d, want 409; body=%s", w.Code, w.Body.String())
	}
}

// 5. Findings #11 & #15: Offline CreateConversation for a bound device queues 202; failed EnqueueRun marks run failed.
type offlineForwarder struct{}

func (offlineForwarder) Forward(_ http.ResponseWriter, _ *http.Request, _ string) error {
	return ports.ErrBotOffline
}

type staticDeviceResolver struct{ devID string }

func (r staticDeviceResolver) ResolveBotDevice(_ context.Context, _ string) (string, bool, error) {
	return r.devID, r.devID != "", nil
}

type hardeningCommands struct {
	mu   sync.Mutex
	cmds []string
}

func (f *hardeningCommands) Enqueue(_ context.Context, _ string, cmdType string, _ json.RawMessage) (ports.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmds = append(f.cmds, cmdType)
	return ports.Command{CSeq: int64(len(f.cmds)), Type: cmdType}, nil
}

func TestCR024_OfflineBoundCreateConversationQueues202AndEnqueueFailMarksFailed(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTQ01",
		AccountID:    cr024Acct,
		Name:         "Host Bound Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "local",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)

	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", &scriptedDriver{Driver: fake.New(), text: "ok"})

	// Staging env where CloudExecutor handles offline sendMessage fallback.
	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "staging",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		DriverResolver: reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}

	cmds := &hardeningCommands{}
	convH, err := conversations.NewHandler(conversations.Config{
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Tx:             bStore,
		Enforcer:       enf,
		Forwarder:      offlineForwarder{},
		Commands:       cmds,
		DeviceResolver: staticDeviceResolver{devID: "01J000000000000000000DEV01"},
		CloudExecutor:  exec,
	})
	if err != nil {
		t.Fatalf("conversations.NewHandler: %v", err)
	}

	// Finding #11: Offline CreateConversation for bound host device MUST still queue 202!
	createReq := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+botRec.ID+"/conversations", bytes.NewBufferString(`{"title":"Offline Sync Conv"}`)))
	createReq.Header.Set("Content-Type", "application/json")
	createW := httptest.NewRecorder()
	convH.CreateConversation(createW, createReq, botRec.ID, gen.CreateConversationParams{})
	if createW.Code != http.StatusAccepted {
		t.Fatalf("offline bound CreateConversation status = %d, want 202; body=%s", createW.Code, createW.Body.String())
	}
	cmds.mu.Lock()
	gotCmdCount := len(cmds.cmds)
	cmds.mu.Unlock()
	if gotCmdCount != 1 {
		t.Fatalf("expected 1 enqueued createConversation command, got %d", gotCmdCount)
	}
	var createdConv gen.Conversation
	_ = json.Unmarshal(createW.Body.Bytes(), &createdConv)

	// Finding #15: Close executor so EnqueueRun returns an error -> run MUST transition to status="failed"!
	_ = exec.Close(context.Background())

	sendReq := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+*createdConv.Id+"/messages", bytes.NewBufferString(`{"text":"hello after close"}`)))
	sendReq.Header.Set("Content-Type", "application/json")
	sendW := httptest.NewRecorder()
	convH.SendMessage(sendW, sendReq, *createdConv.Id, gen.SendMessageParams{})
	if sendW.Code == http.StatusCreated || sendW.Code == http.StatusOK {
		t.Fatalf("expected SendMessage with closed CloudExecutor to fail, got %d", sendW.Code)
	}

	runPage, err := bStore.Runs().List(acctCtx, ports.ListOpts{
		Limit:  10,
		Filter: map[string]string{"conversation_id": *createdConv.Id},
	})
	if err != nil || len(runPage.Items) != 1 {
		t.Fatalf("expected 1 run row, got %+v err=%v", runPage.Items, err)
	}
	if runPage.Items[0].Status != "failed" {
		t.Fatalf("expected run status=failed after EnqueueRun failure, got %q", runPage.Items[0].Status)
	}
}

// 6. Opus H2: Cloud-hosted approval card answered via approvals.Handler wakes waiting CloudExecutor run!
type approvalToolDriver struct {
	*fake.Driver
	turn atomic.Int32
}

func (d *approvalToolDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if d.turn.Add(1) == 1 {
		return &ports.Message{
			Role: ports.RoleAssistant,
			Blocks: []ports.ContentBlock{{
				Kind: ports.BlockKindToolCall,
				ToolCall: &ports.ToolCall{
					ID:        "01J00000000000000000TCAP01",
					Name:      "cloud_guarded_action",
					Arguments: json.RawMessage(`{"target":"prod"}`),
				},
			}},
			StopReason: ports.StopReasonToolUse,
			Model:      req.Model,
		}, nil
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Approved and completed!"}},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

type askEveryChangePolicy struct{}

func (askEveryChangePolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: req.Kind, Reason: "human confirm required"}, nil
}

func TestCR024_OpusH2_CloudApprovalAnsweredViaAPIUnblocksRun(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	appStore, err := storeapprovals.OpenGORM(cs.DB())
	if err != nil {
		t.Fatalf("storeapprovals.OpenGORM: %v", err)
	}
	bus := newTestBus()
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTA01",
		AccountID:    cr024Acct,
		Name:         "Approval Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "ask",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONVA01",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNA01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "run guarded action"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGA01",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runRec.ID,
		CreatedAt:      time.Now().UTC(),
	})

	var toolExecuted atomic.Bool
	toolReg := loop.NewToolRegistry()
	if err := toolReg.Register(
		"cloud_guarded_action",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			toolExecuted.Store(true)
			return loop.ToolResult{Content: `{"ok":true}`}, nil
		},
		&ports.ToolAnnotations{},
		loop.WithActionKind(ports.ActionKindChange),
		loop.WithDescription("Requires approval"),
		loop.WithInputSchema(json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}}}`)),
	); err != nil {
		t.Fatalf("Register tool: %v", err)
	}

	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", &approvalToolDriver{Driver: fake.New()})

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Bus:            bus,
		Tools:          toolReg,
		Policy:         askEveryChangePolicy{},
		DriverResolver: reg.DriverForRole,
		PollInterval:   25 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	// Separate approvals.Handler simulating a peer API replica sharing DB + Bus.
	appHandler, err := approvals.NewHandler(approvals.Config{
		Repo:        appStore.Approvals(),
		PolicyRules: appStore.PolicyRules(),
		Tx:          appStore,
		Enforcer:    enf,
		Audit:       approvals.NewAuditChainRecorder(appStore.AuditChain()),
		Runs:        bStore.Runs(),
		Bus:         bus,
	})
	if err != nil {
		t.Fatalf("approvals.NewHandler: %v", err)
	}

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	// Wait for the open cloud approval card to appear in the shared approvals table.
	var openCard storeapprovals.Approval
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		page, lErr := appStore.Approvals().List(acctCtx, ports.ListOpts{
			Limit:  10,
			Filter: map[string]string{"status": storeapprovals.ApprovalStatusOpen},
		})
		if lErr == nil && len(page.Items) > 0 {
			openCard = page.Items[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if openCard.ID == "" {
		t.Fatal("timed out waiting for open cloud approval card")
	}

	// Answer via POST /api/v1/approvals/{id}/answer on the approvals handler.
	answerCtx := authzenforcer.WithPrincipal(acctCtx, authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(cr024User),
		UserID:    cr024User,
		AccountID: cr024Acct,
		Email:     "owner@acme.test",
	})
	ansBody := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once"}
	ansResp, err := appHandler.AnswerApproval(answerCtx, gen.AnswerApprovalRequestObject{
		ApprovalId: openCard.ID,
		Body:       &ansBody,
	})
	if err != nil {
		t.Fatalf("AnswerApproval: %v", err)
	}
	if _, ok := ansResp.(gen.AnswerApproval200JSONResponse); !ok {
		t.Fatalf("expected AnswerApproval 200 OK, got %T (%+v)", ansResp, ansResp)
	}

	// Wait for the unblocked cloud run to finish cleanly!
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := bStore.Runs().Get(acctCtx, runRec.ID)
		if err == nil && got.Status == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	gotRun, _ := bStore.Runs().Get(acctCtx, runRec.ID)
	if gotRun.Status != "done" {
		t.Fatalf("expected unblocked cloud run status=done, got %q", gotRun.Status)
	}
	if !toolExecuted.Load() {
		t.Fatal("expected guarded tool to execute after human approval")
	}
}

// 7. Opus H3: loadConversationHistory fetches the NEWEST 200 messages (never dropping turn #210).
type historyCaptureDriver struct {
	*fake.Driver
	mu   sync.Mutex
	seen []ports.Message
}

func (d *historyCaptureDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	d.mu.Lock()
	d.seen = append([]ports.Message(nil), req.Messages...)
	d.mu.Unlock()
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "saw latest"}},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

func TestCR024_OpusH3_ConversationHistoryFetchesNewest200Messages(t *testing.T) {
	cs, bStore, _ := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTH01",
		AccountID:    cr024Acct,
		Name:         "History Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONVH01",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)

	baseTime := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	for i := 1; i <= 210; i++ {
		rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: fmt.Sprintf("turn-%03d", i)}})
		role := "user"
		if i%2 == 0 && i < 210 {
			role = "assistant"
		}
		if err := bStore.Messages().Put(acctCtx, bots.Message{
			ID:             fmt.Sprintf("01J00000000000000000MSH%03d", i),
			AccountID:      cr024Acct,
			ConversationID: conv.ID,
			Role:           role,
			Blocks:         bots.JSON(rawBlocks),
			CreatedAt:      baseTime.Add(time.Duration(i) * time.Second),
		}); err != nil {
			t.Fatalf("Messages.Put %d: %v", i, err)
		}
	}

	runRec := bots.Run{
		ID:             "01J00000000000000000RUNH01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)

	capDrv := &historyCaptureDriver{Driver: fake.New()}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", capDrv)

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		DriverResolver: reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := bStore.Runs().Get(acctCtx, runRec.ID)
		if err == nil && got.Status == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	capDrv.mu.Lock()
	seen := append([]ports.Message(nil), capDrv.seen...)
	capDrv.mu.Unlock()
	if len(seen) != 200 {
		t.Fatalf("history message count = %d, want 200", len(seen))
	}
	firstText := seen[0].Blocks[0].Text
	lastText := seen[len(seen)-1].Blocks[0].Text
	if firstText != "turn-011" {
		t.Fatalf("oldest kept message = %q, want turn-011", firstText)
	}
	if lastText != "turn-210" {
		t.Fatalf("newest message = %q, want turn-210", lastText)
	}
}

// 8. Opus M4: Cloud run exceeding RunTimeout reports status="failed" (error_code="run_timeout"), NOT cancelled.
func TestCR024_OpusM4_RunTimeoutMarksFailedNotCancelled(t *testing.T) {
	cs, bStore, _ := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTT01",
		AccountID:    cr024Acct,
		Name:         "Timeout Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONVT01",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNT01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "hang"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGT01",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runRec.ID,
		CreatedAt:      time.Now().UTC(),
	})

	blockDrv := &blockingDriver{Driver: fake.New(), started: make(chan struct{})}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", blockDrv)

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		DriverResolver: reg.DriverForRole,
		RunTimeout:     200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got, err := bStore.Runs().Get(acctCtx, runRec.ID)
		if err == nil && (got.Status == "failed" || got.Status == "cancelled") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	gotRun, err := bStore.Runs().Get(acctCtx, runRec.ID)
	if err != nil {
		t.Fatalf("Runs.Get: %v", err)
	}
	if gotRun.Status != "failed" {
		t.Fatalf("timed-out run status = %q, want failed (not cancelled)", gotRun.Status)
	}
	if gotRun.Usage == nil || !strings.Contains(string(*gotRun.Usage), `"run_timeout"`) {
		t.Fatalf("expected error_code=run_timeout in run.Usage, got %v", gotRun.Usage)
	}
}

func TestCR024_CI_EarlySetupTimeoutClassifiesRunTimeout(t *testing.T) {
	cs, bStore, _ := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTT02",
		AccountID:    cr024Acct,
		Name:         "Early Timeout Bot",
		ApprovalMode: "normal",
		Placement:    "cloud",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J00000000000000000CNVT02",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNT02",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "setup timeout"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGT02",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runRec.ID,
		CreatedAt:      time.Now().UTC(),
	})

	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", fake.New())

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		DriverResolver: reg.DriverForRole,
		RunTimeout:     1 * time.Nanosecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got, err := bStore.Runs().Get(acctCtx, runRec.ID)
		if err == nil && (got.Status == "failed" || got.Status == "cancelled" || got.Status == "done") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	gotRun, err := bStore.Runs().Get(acctCtx, runRec.ID)
	if err != nil {
		t.Fatalf("Runs.Get: %v", err)
	}
	if gotRun.Status != "failed" {
		t.Fatalf("early-timeout run status = %q, want failed", gotRun.Status)
	}
	if gotRun.Usage == nil || !strings.Contains(string(*gotRun.Usage), `"run_timeout"`) {
		var usageText string
		if gotRun.Usage != nil {
			usageText = string(*gotRun.Usage)
		}
		t.Fatalf("expected error_code=run_timeout on pre-runner deadline exceeded, got %q", usageText)
	}
}

type shutdownTxDoneMessagesRepo struct {
	ports.MessageRepo[bots.Message]
	enteredOnce sync.Once
	entered     chan struct{}
}

func (r *shutdownTxDoneMessagesRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[bots.Message], error) {
	r.enteredOnce.Do(func() { close(r.entered) })
	<-ctx.Done()
	// Simulate database/sql returning sql.ErrTxDone on an open tx during
	// graceful shutdown without wrapping context.Canceled.
	return ports.Page[bots.Message]{}, sql.ErrTxDone
}

func TestCR024_R5_ShutdownCancelDuringEarlySetupMarksCancelled(t *testing.T) {
	_, bStore, _ := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTT03",
		AccountID:    cr024Acct,
		Name:         "Shutdown Cancel Bot",
		ApprovalMode: "normal",
		Placement:    "cloud",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J00000000000000000CNVT03",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNT03",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)

	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", fake.New())

	msgRepo := &shutdownTxDoneMessagesRepo{
		MessageRepo: bStore.Messages(),
		entered:     make(chan struct{}),
	}
	bus := newTestBus()
	sub, err := bus.Subscribe(acctCtx, runs.CloudRunEventTopic(cr024Acct, runRec.ID))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		Dialect:        corestore.DialectSQLite,
		Messages:       msgRepo,
		Runs:           bStore.Runs(),
		Bus:            bus,
		DriverResolver: reg.DriverForRole,
		RunTimeout:     30 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	select {
	case <-msgRepo.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for loadConversationHistory")
	}

	if err := exec.Close(context.Background()); err != nil {
		t.Fatalf("exec.Close: %v", err)
	}

	gotRun, err := bStore.Runs().Get(acctCtx, runRec.ID)
	if err != nil {
		t.Fatalf("Runs.Get: %v", err)
	}
	if gotRun.Status != "cancelled" {
		t.Fatalf("shutdown-canceled run status = %q, want cancelled (not failed)", gotRun.Status)
	}
	if gotRun.Usage != nil && strings.Contains(string(*gotRun.Usage), `"cloud_execution_failed"`) {
		t.Fatalf("unexpected cloud_execution_failed in shutdown-canceled run usage: %s", string(*gotRun.Usage))
	}
	var sawCancelled, sawFailed bool
	for {
		select {
		case msg, ok := <-sub.Messages():
			if !ok {
				goto doneEvents
			}
			if strings.Contains(string(msg.Payload), `"run.cancelled"`) {
				sawCancelled = true
			}
			if strings.Contains(string(msg.Payload), `"run.failed"`) {
				sawFailed = true
			}
		default:
			goto doneEvents
		}
	}
doneEvents:
	if !sawCancelled || sawFailed {
		t.Fatalf("expected run.cancelled event without run.failed on shutdown cancel (sawCancelled=%v sawFailed=%v)", sawCancelled, sawFailed)
	}
}

type r6StaticErrMessagesRepo struct {
	ports.MessageRepo[bots.Message]
	waitCancel bool
	entered    chan struct{}
	enterOnce  sync.Once
	err        error
}

func (r *r6StaticErrMessagesRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[bots.Message], error) {
	if r.entered != nil {
		r.enterOnce.Do(func() { close(r.entered) })
	}
	if r.waitCancel {
		<-ctx.Done()
	}
	return ports.Page[bots.Message]{}, r.err
}

type r6TerminalOrderRunRepo struct {
	ports.RunRepo[bots.Run]
	mu             sync.Mutex
	onTerminalPut  func(status string)
	terminalSawEvt bool
	terminalStatus string
}

func (r *r6TerminalOrderRunRepo) Put(ctx context.Context, item bots.Run) error {
	if item.Status == "failed" || item.Status == "cancelled" || item.Status == "done" {
		if r.onTerminalPut != nil {
			r.onTerminalPut(item.Status)
		}
	}
	return r.RunRepo.Put(ctx, item)
}

type r6HookBus struct {
	*testBus
	onPublish func(topic string, payload []byte)
}

func (b *r6HookBus) Publish(ctx context.Context, topic string, payload []byte) error {
	err := b.testBus.Publish(ctx, topic, payload)
	if b.onPublish != nil {
		b.onPublish(topic, payload)
	}
	return err
}

// TestCR024_R6_DownstreamDeadlineNotMisclassifiedAsRunTimeout verifies Bugbot R6 #2:
// downstream context.DeadlineExceeded errors while runCtx is still active must
// NOT be misclassified as run_timeout (preserving underlying error details), and
// downstream context.DeadlineExceeded during CloudExecutor.Close shutdown must
// classify as cancelled rather than failed/run_timeout.
func TestCR024_R6_DownstreamDeadlineNotMisclassifiedAsRunTimeout(t *testing.T) {
	t.Run("active_run_ctx_preserves_downstream_deadline_failure", func(t *testing.T) {
		_, bStore, _ := setupCloudExecutorTestDB(t)
		acctCtx := ports.WithAccount(context.Background(), cr024Acct)
		botRec := bots.Bot{
			ID:           "01J00000000000000000BOTR61",
			AccountID:    cr024Acct,
			Name:         "R6 Downstream Deadline Bot",
			ApprovalMode: "normal",
			Placement:    "cloud",
			Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
			Version:      1,
			CreatedAt:    time.Now().UTC(),
		}
		_ = bStore.Bots().Put(acctCtx, botRec)
		conv := bots.Conversation{
			ID:        "01J00000000000000000CNVR61",
			AccountID: cr024Acct,
			BotID:     &botRec.ID,
			Kind:      "direct",
			CreatedAt: time.Now().UTC(),
		}
		_ = bStore.Conversations().Put(acctCtx, conv)
		runRec := bots.Run{
			ID:             "01J00000000000000000RUNR61",
			AccountID:      cr024Acct,
			BotID:          botRec.ID,
			ConversationID: conv.ID,
			Origin:         "user",
			Status:         "queued",
			StartedAt:      time.Now().UTC(),
		}
		_ = bStore.Runs().Put(acctCtx, runRec)

		reg := engregistry.New()
		_ = reg.RegisterDriver("fake", fake.New())

		bus := newTestBus()
		sub, err := bus.Subscribe(acctCtx, runs.CloudRunEventTopic(cr024Acct, runRec.ID))
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
			Env:            "test",
			Dialect:        corestore.DialectSQLite,
			Messages:       &r6StaticErrMessagesRepo{MessageRepo: bStore.Messages(), err: fmt.Errorf("upstream db read: %w", context.DeadlineExceeded)},
			Runs:           bStore.Runs(),
			Bus:            bus,
			DriverResolver: reg.DriverForRole,
			RunTimeout:     30 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewCloudExecutor: %v", err)
		}
		t.Cleanup(func() { _ = exec.Close(context.Background()) })

		if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
			t.Fatalf("EnqueueRun: %v", err)
		}

		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			got, err := bStore.Runs().Get(acctCtx, runRec.ID)
			if err == nil && (got.Status == "failed" || got.Status == "cancelled" || got.Status == "done") {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		gotRun, err := bStore.Runs().Get(acctCtx, runRec.ID)
		if err != nil {
			t.Fatalf("Runs.Get: %v", err)
		}
		if gotRun.Status != "failed" {
			t.Fatalf("status = %q, want failed", gotRun.Status)
		}
		if gotRun.Usage != nil && strings.Contains(string(*gotRun.Usage), `"run_timeout"`) {
			t.Fatalf("downstream deadline must not be classified as run_timeout: %s", string(*gotRun.Usage))
		}
		if gotRun.Usage == nil || !strings.Contains(string(*gotRun.Usage), `"cloud_execution_failed"`) {
			t.Fatalf("expected cloud_execution_failed in usage, got %v", gotRun.Usage)
		}
		var sawUnderlying bool
		for {
			select {
			case msg := <-sub.Messages():
				body := string(msg.Payload)
				if strings.Contains(body, `"run.failed"`) {
					if strings.Contains(body, `"run_timeout"`) || strings.Contains(body, "cloud run timed out") {
						t.Fatalf("downstream deadline event misclassified as run_timeout: %s", body)
					}
					if strings.Contains(body, "upstream db read") {
						sawUnderlying = true
					}
				}
			default:
				goto checkedActive
			}
		}
	checkedActive:
		if !sawUnderlying {
			t.Fatalf("expected run.failed event preserving underlying downstream deadline error message")
		}
	})

	t.Run("shutdown_cancel_beats_downstream_deadline", func(t *testing.T) {
		_, bStore, _ := setupCloudExecutorTestDB(t)
		acctCtx := ports.WithAccount(context.Background(), cr024Acct)
		botRec := bots.Bot{
			ID:           "01J00000000000000000BOTR62",
			AccountID:    cr024Acct,
			Name:         "R6 Shutdown Deadline Bot",
			ApprovalMode: "normal",
			Placement:    "cloud",
			Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
			Version:      1,
			CreatedAt:    time.Now().UTC(),
		}
		_ = bStore.Bots().Put(acctCtx, botRec)
		conv := bots.Conversation{
			ID:        "01J00000000000000000CNVR62",
			AccountID: cr024Acct,
			BotID:     &botRec.ID,
			Kind:      "direct",
			CreatedAt: time.Now().UTC(),
		}
		_ = bStore.Conversations().Put(acctCtx, conv)
		runRec := bots.Run{
			ID:             "01J00000000000000000RUNR62",
			AccountID:      cr024Acct,
			BotID:          botRec.ID,
			ConversationID: conv.ID,
			Origin:         "user",
			Status:         "queued",
			StartedAt:      time.Now().UTC(),
		}
		_ = bStore.Runs().Put(acctCtx, runRec)

		reg := engregistry.New()
		_ = reg.RegisterDriver("fake", fake.New())

		msgRepo := &r6StaticErrMessagesRepo{
			MessageRepo: bStore.Messages(),
			waitCancel:  true,
			entered:     make(chan struct{}),
			err:         context.DeadlineExceeded,
		}
		exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
			Env:            "test",
			Dialect:        corestore.DialectSQLite,
			Messages:       msgRepo,
			Runs:           bStore.Runs(),
			DriverResolver: reg.DriverForRole,
			RunTimeout:     30 * time.Second,
		})
		if err != nil {
			t.Fatalf("NewCloudExecutor: %v", err)
		}

		if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
			t.Fatalf("EnqueueRun: %v", err)
		}
		select {
		case <-msgRepo.entered:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for loadConversationHistory")
		}
		if err := exec.Close(context.Background()); err != nil {
			t.Fatalf("exec.Close: %v", err)
		}

		gotRun, err := bStore.Runs().Get(acctCtx, runRec.ID)
		if err != nil {
			t.Fatalf("Runs.Get: %v", err)
		}
		if gotRun.Status != "cancelled" {
			t.Fatalf("shutdown run status = %q, want cancelled (not failed/run_timeout)", gotRun.Status)
		}
	})
}

// TestCR024_R6_FinishEarlyErrorPersistsEventBeforeTerminalStatus verifies Bugbot R6 #3:
// finishEarlyError persists and publishes the terminal event (run.failed or
// run.cancelled) BEFORE committing the terminal status to runs so peer replicas
// serving StreamRemoteSSE never observe a terminal run missing its terminal event.
func TestCR024_R6_FinishEarlyErrorPersistsEventBeforeTerminalStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		shutdown   bool
		wantStatus string
		wantEvent  string
	}{
		{name: "early_failed", shutdown: false, wantStatus: "failed", wantEvent: `"run.failed"`},
		{name: "early_cancelled", shutdown: true, wantStatus: "cancelled", wantEvent: `"run.cancelled"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, bStore, _ := setupCloudExecutorTestDB(t)
			acctCtx := ports.WithAccount(context.Background(), cr024Acct)
			botRec := bots.Bot{
				ID:           "01J00000000000000000BOTR63",
				AccountID:    cr024Acct,
				Name:         "R6 Ordering Bot",
				ApprovalMode: "normal",
				Placement:    "cloud",
				Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
				Version:      1,
				CreatedAt:    time.Now().UTC(),
			}
			_ = bStore.Bots().Put(acctCtx, botRec)
			conv := bots.Conversation{
				ID:        "01J00000000000000000CNVR63",
				AccountID: cr024Acct,
				BotID:     &botRec.ID,
				Kind:      "direct",
				CreatedAt: time.Now().UTC(),
			}
			_ = bStore.Conversations().Put(acctCtx, conv)
			runRec := bots.Run{
				ID:             "01J00000000000000000RUNR63",
				AccountID:      cr024Acct,
				BotID:          botRec.ID,
				ConversationID: conv.ID,
				Origin:         "user",
				Status:         "queued",
				StartedAt:      time.Now().UTC(),
			}
			_ = bStore.Runs().Put(acctCtx, runRec)

			reg := engregistry.New()
			_ = reg.RegisterDriver("fake", fake.New())

			var seenTerminalEvent atomic.Bool
			bus := &r6HookBus{
				testBus: newTestBus(),
				onPublish: func(_ string, payload []byte) {
					if strings.Contains(string(payload), tc.wantEvent) {
						seenTerminalEvent.Store(true)
					}
				},
			}
			spyRuns := &r6TerminalOrderRunRepo{RunRepo: bStore.Runs()}
			spyRuns.onTerminalPut = func(status string) {
				spyRuns.mu.Lock()
				defer spyRuns.mu.Unlock()
				spyRuns.terminalStatus = status
				spyRuns.terminalSawEvt = seenTerminalEvent.Load()
			}

			msgRepo := &r6StaticErrMessagesRepo{
				MessageRepo: bStore.Messages(),
				waitCancel:  tc.shutdown,
				entered:     make(chan struct{}),
				err:         sql.ErrTxDone,
			}
			exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
				Env:            "test",
				Dialect:        corestore.DialectSQLite,
				Messages:       msgRepo,
				Runs:           spyRuns,
				Bus:            bus,
				DriverResolver: reg.DriverForRole,
				RunTimeout:     30 * time.Second,
			})
			if err != nil {
				t.Fatalf("NewCloudExecutor: %v", err)
			}

			if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
				t.Fatalf("EnqueueRun: %v", err)
			}
			if tc.shutdown {
				select {
				case <-msgRepo.entered:
				case <-time.After(10 * time.Second):
					t.Fatal("timed out waiting for loadConversationHistory")
				}
				if err := exec.Close(context.Background()); err != nil {
					t.Fatalf("exec.Close: %v", err)
				}
			} else {
				deadline := time.Now().Add(10 * time.Second)
				for time.Now().Before(deadline) {
					got, err := bStore.Runs().Get(acctCtx, runRec.ID)
					if err == nil && got.Status == tc.wantStatus {
						break
					}
					time.Sleep(10 * time.Millisecond)
				}
				_ = exec.Close(context.Background())
			}

			spyRuns.mu.Lock()
			gotStatus := spyRuns.terminalStatus
			sawEvtBeforePut := spyRuns.terminalSawEvt
			spyRuns.mu.Unlock()
			if gotStatus != tc.wantStatus {
				t.Fatalf("terminal status written = %q, want %q", gotStatus, tc.wantStatus)
			}
			if !sawEvtBeforePut {
				t.Fatalf("terminal run status %q was persisted BEFORE %s event was appended/published", gotStatus, tc.wantEvent)
			}
		})
	}
}

type r7CaptureRunCtxMessagesRepo struct {
	ports.MessageRepo[bots.Message]
	mu     sync.Mutex
	runCtx context.Context
}

func (r *r7CaptureRunCtxMessagesRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[bots.Message], error) {
	r.mu.Lock()
	r.runCtx = ctx
	r.mu.Unlock()
	return r.MessageRepo.List(ctx, opts)
}

func (r *r7CaptureRunCtxMessagesRepo) captured() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runCtx
}

// TestCR024_R6_ShutdownAfterRunnerFailedKeepsRunFailedAndConsistent verifies Bugbot R6 #1:
// when loop.Runner.Execute has already emitted run.failed and CloudExecutor.Close
// cancels ctx before executeRun persists the final run status, runs.status MUST
// stay failed (never overwritten to cancelled while SSE/device_events recorded run.failed).
func TestCR024_R6_ShutdownAfterRunnerFailedKeepsRunFailedAndConsistent(t *testing.T) {
	_, bStore, _ := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTR64",
		AccountID:    cr024Acct,
		Name:         "R6 Shutdown Race Bot",
		ApprovalMode: "normal",
		Placement:    "cloud",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J00000000000000000CNVR64",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNR64",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)

	msgRepo := &r7CaptureRunCtxMessagesRepo{MessageRepo: bStore.Messages()}
	drv := &r2FuncDriver{
		Driver: fake.New(),
		fn: func(_ context.Context, _ ports.TurnRequest, _ chan<- ports.Delta) (*ports.Message, error) {
			return nil, errors.New("upstream provider failure")
		},
	}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", drv)

	var (
		exec               *runs.CloudExecutor
		closeOnce          sync.Once
		closeErrCh         = make(chan error, 1)
		runCtxActiveBefore atomic.Bool
		runCtxCanceledByUs atomic.Bool
	)
	bus := &r6HookBus{
		testBus: newTestBus(),
		onPublish: func(_ string, payload []byte) {
			if !strings.Contains(string(payload), `"run.failed"`) {
				return
			}
			closeOnce.Do(func() {
				rCtx := msgRepo.captured()
				if rCtx != nil && rCtx.Err() == nil {
					runCtxActiveBefore.Store(true)
				}
				go func() {
					closeErrCh <- exec.Close(context.Background())
				}()
				if rCtx != nil {
					<-rCtx.Done()
					if errors.Is(rCtx.Err(), context.Canceled) {
						runCtxCanceledByUs.Store(true)
					}
				}
			})
		},
	}
	sub, err := bus.Subscribe(acctCtx, runs.CloudRunEventTopic(cr024Acct, runRec.ID))
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	exec, err = runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		Dialect:        corestore.DialectSQLite,
		Messages:       msgRepo,
		Runs:           bStore.Runs(),
		Bus:            bus,
		DriverResolver: reg.DriverForRole,
		RunTimeout:     30 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	select {
	case closeErr := <-closeErrCh:
		if closeErr != nil {
			t.Fatalf("exec.Close: %v", closeErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for exec.Close after run.failed")
	}

	if !runCtxActiveBefore.Load() || !runCtxCanceledByUs.Load() {
		t.Fatalf("expected active runCtx canceled by exec.Close before deriveCloudRunStatus (activeBefore=%v canceled=%v)",
			runCtxActiveBefore.Load(), runCtxCanceledByUs.Load())
	}

	gotRun, err := bStore.Runs().Get(acctCtx, runRec.ID)
	if err != nil {
		t.Fatalf("Runs.Get: %v", err)
	}
	if gotRun.Status != "failed" {
		t.Fatalf("run status = %q, want failed to stay consistent with emitted run.failed event", gotRun.Status)
	}
	var sawFailed, sawCancelled bool
	for {
		select {
		case msg := <-sub.Messages():
			if strings.Contains(string(msg.Payload), `"run.failed"`) {
				sawFailed = true
			}
			if strings.Contains(string(msg.Payload), `"run.cancelled"`) {
				sawCancelled = true
			}
		default:
			goto doneR6Consistency
		}
	}
doneR6Consistency:
	if !sawFailed || sawCancelled {
		t.Fatalf("expected run.failed without run.cancelled (sawFailed=%v sawCancelled=%v)", sawFailed, sawCancelled)
	}
}

// r2FuncDriver wraps fake.Driver with a custom Stream function for Bugbot R2 tests.
type r2FuncDriver struct {
	*fake.Driver
	models []ports.ModelInfo
	called atomic.Int32
	fn     func(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error)
}

func (d *r2FuncDriver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if len(d.models) > 0 {
		return d.models, nil
	}
	return d.Driver.Models(ctx)
}

func (d *r2FuncDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.called.Add(1)
	if out != nil {
		defer close(out)
	}
	return d.fn(ctx, req, out)
}

// 9. Bugbot R2 #1: Virtual cloud device row is revoked & hidden from DeviceRepo.List,
// ListDevices/GetDevice/RevokeDevice, and offline single-host fallback routing.
func TestCR024_R2_VirtualCloudDeviceHiddenFromListDevicesAndOfflineRouting(t *testing.T) {
	cs, bStore, _ := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	now := time.Now().UTC()

	dStore, err := devices.NewStore(cs.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	realDevID := "01J00000000000000000REAL01"
	if err := dStore.Devices.Put(acctCtx, devices.Device{
		ID:        realDevID,
		AccountID: cr024Acct,
		Name:      "acme-host-01",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: []byte("real-host-key"),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("put real device: %v", err)
	}

	// Execute a cloud run so CloudExecutor upserts the synthetic 01CLD... device row.
	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTV01",
		AccountID:    cr024Acct,
		Name:         "Cloud Virt Test",
		Placement:    "cloud",
		ApprovalMode: "ask",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Version:      1,
		CreatedAt:    now,
	}
	if err := bStore.Bots().Put(acctCtx, botRec); err != nil {
		t.Fatalf("put bot: %v", err)
	}
	conv := bots.Conversation{
		ID:        "01J00000000000000000CONVV1",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: now,
	}
	if err := bStore.Conversations().Put(acctCtx, conv); err != nil {
		t.Fatalf("put conv: %v", err)
	}
	runRec := bots.Run{
		ID:             "01J00000000000000000RUNV01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      now,
	}
	if err := bStore.Runs().Put(acctCtx, runRec); err != nil {
		t.Fatalf("put run: %v", err)
	}
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGV01",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		RunID:          &runRec.ID,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"text","text":"ping"}]`),
		CreatedAt:      now,
	})

	drv := &r2FuncDriver{
		Driver: fake.New(),
		fn: func(_ context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
			out <- ports.Delta{Kind: ports.DeltaText, Text: "pong"}
			return &ports.Message{
				Role:   ports.RoleAssistant,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "pong"}},
				Model:  "fake-smart",
			}, nil
		},
	}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", drv)

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Devices:        dStore.Devices,
		DeviceEvents:   dStore.DeviceEvents,
		DriverResolver: reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	if err := exec.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, gErr := bStore.Runs().Get(acctCtx, runRec.ID)
		if gErr == nil && got.Status == "done" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 1. Raw virtual device row MUST exist with revoked_at IS NOT NULL (for FK + raw SQL safety).
	virtID := runs.CloudVirtualDeviceID(cr024Acct)
	virtRow, err := dStore.Devices.Get(acctCtx, virtID)
	if err != nil {
		t.Fatalf("virtual cloud device row missing: %v", err)
	}
	if virtRow.RevokedAt == nil {
		t.Fatalf("virtual cloud device %s must have non-nil RevokedAt so raw queries ignore it", virtID)
	}

	// 2. DeviceRepo.List (default AND revoked=true) MUST hide 01CLD... completely.
	pageAll, err := dStore.Devices.List(acctCtx, ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("Devices.List: %v", err)
	}
	if len(pageAll.Items) != 1 || pageAll.Items[0].ID != realDevID {
		t.Fatalf("Devices.List returned %+v, want only [%s]", pageAll.Items, realDevID)
	}
	pageRev, err := dStore.Devices.List(acctCtx, ports.ListOpts{Limit: 100, Filter: map[string]string{"revoked": "true"}})
	if err != nil {
		t.Fatalf("Devices.List(revoked=true): %v", err)
	}
	if len(pageRev.Items) != 0 {
		t.Fatalf("Devices.List(revoked=true) leaked virtual device: %+v", pageRev.Items)
	}

	// 3. auth/devices.Service ListDevices, GetDevice, and RevokeDevice MUST hide 01CLD....
	devSvc, err := authdevices.NewService(authdevices.ServiceConfig{
		Devices: dStore.Devices,
		Links:   dStore.DeviceLinks,
		Tx:      dStore.Tx,
		Env:     "test",
	})
	if err != nil {
		t.Fatalf("authdevices.NewService: %v", err)
	}
	svcPage, err := devSvc.ListDevices(acctCtx, ports.ListOpts{Limit: 100})
	if err != nil || len(svcPage.Items) != 1 || svcPage.Items[0].ID != realDevID {
		t.Fatalf("authdevices.ListDevices = %+v err=%v, want only %s", svcPage.Items, err, realDevID)
	}
	if _, _, gErr := devSvc.GetDevice(acctCtx, virtID); !errors.Is(gErr, ports.ErrNotFound) {
		t.Fatalf("authdevices.GetDevice(virtual) err=%v, want ErrNotFound", gErr)
	}
	if _, _, rErr := devSvc.RevokeDevice(acctCtx, virtID, cr024User, "test"); !errors.Is(rErr, ports.ErrNotFound) {
		t.Fatalf("authdevices.RevokeDevice(virtual) err=%v, want ErrNotFound", rErr)
	}

	// 4. offline.Queue single-host fallback (resolveAccountFallbackDevice) MUST still
	// resolve acme-host-01 (len(hostIDs)==1) and enqueue onto realDevID, NEVER 503 or 01CLD...
	oq, err := offline.NewQueue(offline.QueueConfig{
		Devices:  dStore.Devices,
		Commands: lease.NewCommandAdapter(dStore.Commands),
	})
	if err != nil {
		t.Fatalf("offline.NewQueue: %v", err)
	}
	req := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"Offline Bot"}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	oq.HandleHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("offline.Queue single-host fallback after cloud run: status=%d body=%s, want status=202", rec.Code, rec.Body.String())
	}
	cmdID := rec.Header().Get("X-Hugo-Command-Id")
	if !strings.HasPrefix(cmdID, realDevID+":") {
		t.Fatalf("offline command routed to %q, want prefix %q (must never route to virtual %s)", cmdID, realDevID+":", virtID)
	}
}

// 10. Bugbot R2 #2: IsCloudRun does NOT guess via ShouldExecute(bot, false) in prod;
// offline bound device runs take durable offline command (202) / 503 bot_offline,
// while cloud-enqueued runs are deterministically recognized by peer replicas immediately.
func TestCR024_R2_IsCloudRunDoesNotMisclassifyOfflineBoundDeviceRuns(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	now := time.Now().UTC()

	dStore, err := devices.NewStore(cs.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	hostDevID := "01J00000000000000000HOST99"
	if err := dStore.Devices.Put(acctCtx, devices.Device{
		ID:        hostDevID,
		AccountID: cr024Acct,
		Name:      "offline-laptop",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: []byte("pk-laptop"),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("put host device: %v", err)
	}

	// Local/host bot bound to hostDevID whose lease exists, running in Env="prod"
	// where ShouldExecute(bot, false) returns true!
	localBot := bots.Bot{
		ID:           "01J00000000000000000BOTL99",
		AccountID:    cr024Acct,
		Name:         "Local Laptop Bot",
		Placement:    "host",
		ApprovalMode: "ask",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Version:      1,
		CreatedAt:    now,
	}
	if err := bStore.Bots().Put(acctCtx, localBot); err != nil {
		t.Fatalf("put localBot: %v", err)
	}
	if err := dStore.BotLeases.Put(acctCtx, devices.BotLease{
		BotID:     localBot.ID,
		AccountID: cr024Acct,
		DeviceID:  hostDevID,
		Fence:     1,
		ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("put lease: %v", err)
	}
	conv := bots.Conversation{
		ID:        "01J00000000000000000CONVL9",
		AccountID: cr024Acct,
		BotID:     &localBot.ID,
		Kind:      "direct",
		CreatedAt: now,
	}
	if err := bStore.Conversations().Put(acctCtx, conv); err != nil {
		t.Fatalf("put conv: %v", err)
	}
	offlineRun := bots.Run{
		ID:             "01J00000000000000000RUNL99",
		AccountID:      cr024Acct,
		BotID:          localBot.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "running",
		StartedAt:      now,
	}
	if err := bStore.Runs().Put(acctCtx, offlineRun); err != nil {
		t.Fatalf("put offlineRun: %v", err)
	}

	blockCh := make(chan struct{})
	defer close(blockCh)
	drv := &r2FuncDriver{
		Driver: fake.New(),
		fn: func(ctx context.Context, _ ports.TurnRequest, _ chan<- ports.Delta) (*ports.Message, error) {
			select {
			case <-blockCh:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return &ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "ok"}}}, nil
		},
	}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", drv)

	execA, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "prod",
		VertexProjectID: "test-vertex-proj",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Bots:            bStore.Bots(),
		Conversations:   bStore.Conversations(),
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		Devices:         dStore.Devices,
		DeviceEvents:    dStore.DeviceEvents,
		DriverResolver:  reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor A: %v", err)
	}
	t.Cleanup(func() { _ = execA.Close(context.Background()) })

	execB, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "prod",
		VertexProjectID: "test-vertex-proj",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Bots:            bStore.Bots(),
		Conversations:   bStore.Conversations(),
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		Devices:         dStore.Devices,
		DeviceEvents:    dStore.DeviceEvents,
		DriverResolver:  reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor B: %v", err)
	}
	t.Cleanup(func() { _ = execB.Close(context.Background()) })

	// Sanity check: ShouldExecute(localBot, false) IS true in prod, yet IsCloudRun MUST be false!
	if !execB.ShouldExecute(localBot, false) {
		t.Fatalf("precondition failed: expected ShouldExecute(localBot, false) == true in prod")
	}
	if execB.IsCloudRun(acctCtx, cr024Acct, offlineRun) {
		t.Fatalf("IsCloudRun misclassified offline host run as cloud run!")
	}

	runsH, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		BotLeases:     dStore.BotLeases,
		DeviceEvents:  dStore.DeviceEvents,
		Commands:      lease.NewCommandAdapter(dStore.Commands),
		Forwarder:     offlineForwarder{},
		CloudExecutor: execB,
		Enforcer:      enf,
	})
	if err != nil {
		t.Fatalf("runs.New: %v", err)
	}

	// CancelRun on offline host run MUST enqueue durable offline command (202 Accepted)!
	cancelReq := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+offlineRun.ID+"/cancel", strings.NewReader(`{"reason":"stop"}`)))
	cancelReq.Header.Set("Content-Type", "application/json")
	cancelW := httptest.NewRecorder()
	runsH.CancelRun(cancelW, cancelReq, offlineRun.ID, gen.CancelRunParams{})
	if cancelW.Code != http.StatusAccepted || cancelW.Header().Get("X-Hugo-Queued") != "true" {
		t.Fatalf("CancelRun on offline host run: status=%d queued=%q body=%s, want 202 queued=true",
			cancelW.Code, cancelW.Header().Get("X-Hugo-Queued"), cancelW.Body.String())
	}

	// StreamRunEvents on offline host run MUST return 503 bot_offline!
	evReq := withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+offlineRun.ID+"/events", nil))
	evW := httptest.NewRecorder()
	runsH.StreamRunEvents(evW, evReq, offlineRun.ID, gen.StreamRunEventsParams{})
	if evW.Code != http.StatusServiceUnavailable {
		t.Fatalf("StreamRunEvents on offline host run: status=%d body=%s, want 503 bot_offline", evW.Code, evW.Body.String())
	}

	// Contrast: a run enqueued via execA.EnqueueRun is synchronously recognized by peer execB!
	cloudRun := bots.Run{
		ID:             "01J00000000000000000RUNC99",
		AccountID:      cr024Acct,
		BotID:          localBot.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      now,
	}
	_ = bStore.Runs().Put(acctCtx, cloudRun)
	if err := execA.EnqueueRun(acctCtx, localBot, conv, cloudRun, ""); err != nil {
		t.Fatalf("execA.EnqueueRun: %v", err)
	}
	if !execB.IsCloudRun(acctCtx, cr024Acct, cloudRun) {
		t.Fatalf("peer execB.IsCloudRun(cloudRun) = false immediately after EnqueueRun, want true")
	}
}

// 11. Bugbot R2 #3: Cloud approval answers persist allow_always PolicyRules,
// honor allow_conversation ConversationGrants across steps/replicas, and write
// note atomically with status='answered'.
func TestCR024_R2_CloudApprovalGrantsAllowAlwaysAndAllowConversationAndAtomicNote(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	now := time.Now().UTC()

	dStore, err := devices.NewStore(cs.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	appStore, err := storeapprovals.OpenGORM(cs.DB())
	if err != nil {
		t.Fatalf("storeapprovals.OpenGORM: %v", err)
	}
	bus := newTestBus()

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTG01",
		AccountID:    cr024Acct,
		Name:         "Grant Bot",
		Placement:    "cloud",
		ApprovalMode: "ask",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Version:      1,
		CreatedAt:    now,
	}
	if err := bStore.Bots().Put(acctCtx, botRec); err != nil {
		t.Fatalf("put bot: %v", err)
	}

	var toolCalls atomic.Int32
	customTools := loop.NewToolRegistry()
	if err := customTools.Register(
		"mutate_doc",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			toolCalls.Add(1)
			return loop.ToolResult{Content: `{"ok":true}`}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: false},
		loop.WithActionKind(ports.ActionKindChange),
		loop.WithDescription("Mutate a document"),
	); err != nil {
		t.Fatalf("register mutate_doc: %v", err)
	}

	// Driver invokes mutate_doc twice on each run (step 0 and step 1) then finishes.
	var turnIdx atomic.Int32
	drv := &r2FuncDriver{
		Driver: fake.New(),
		fn: func(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
			hasToolResult := 0
			for _, m := range req.Messages {
				for _, b := range m.Blocks {
					if b.Kind == ports.BlockKindToolResult {
						hasToolResult++
					}
				}
			}
			callNo := turnIdx.Add(1)
			if hasToolResult < 2 {
				return &ports.Message{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{{
						Kind: ports.BlockKindToolCall,
						ToolCall: &ports.ToolCall{
							ID:        fmt.Sprintf("tc_grant_%d", callNo),
							Name:      "mutate_doc",
							Arguments: json.RawMessage(`{"target":"doc-alpha"}`),
						},
					}},
					Model: "fake-smart",
				}, nil
			}
			out <- ports.Delta{Kind: ports.DeltaText, Text: "both mutations applied"}
			return &ports.Message{
				Role:   ports.RoleAssistant,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "both mutations applied"}},
				Model:  "fake-smart",
			}, nil
		},
	}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", drv)

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Devices:        dStore.Devices,
		DeviceEvents:   dStore.DeviceEvents,
		Bus:            bus,
		Tools:          customTools,
		DriverResolver: reg.DriverForRole,
		PollInterval:   15 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	// Peer replica approvals.Handler wired with PolicyRules + Tx + Bus.
	appHandler, err := approvals.NewHandler(approvals.Config{
		Repo:        appStore.Approvals(),
		PolicyRules: appStore.PolicyRules(),
		Tx:          appStore,
		Enforcer:    enf,
		Audit:       approvals.NewAuditChainRecorder(appStore.AuditChain()),
		Bus:         bus,
		Runs:        bStore.Runs(),
	})
	if err != nil {
		t.Fatalf("approvals.NewHandler: %v", err)
	}

	answerCtx := authzenforcer.WithPrincipal(acctCtx, authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(cr024User),
		UserID:    cr024User,
		AccountID: cr024Acct,
		Email:     "owner@acme.test",
	})

	// --- Subtest A: allow_conversation unblocks step 1 AND auto-allows step 2 in same conversation! ---
	convA := bots.Conversation{
		ID:        "01J00000000000000000CONVG1",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: now,
	}
	_ = bStore.Conversations().Put(acctCtx, convA)
	runA := bots.Run{
		ID:             "01J00000000000000000RUNG01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: convA.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      now,
	}
	_ = bStore.Runs().Put(acctCtx, runA)
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGG01",
		AccountID:      cr024Acct,
		ConversationID: convA.ID,
		RunID:          &runA.ID,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"text","text":"mutate twice"}]`),
		CreatedAt:      now,
	})

	if err := exec.EnqueueRun(acctCtx, botRec, convA, runA, ""); err != nil {
		t.Fatalf("EnqueueRun A: %v", err)
	}

	var openCard storeapprovals.Approval
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		page, lErr := appStore.Approvals().List(acctCtx, ports.ListOpts{Limit: 10, Filter: map[string]string{"status": storeapprovals.ApprovalStatusOpen}})
		if lErr == nil && len(page.Items) > 0 {
			openCard = page.Items[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if openCard.ID == "" {
		t.Fatalf("timed out waiting for open approval card on runA")
	}

	// Answer via peer approvals.Handler with allow_conversation + note.
	ansNote := "approved for this thread"
	ansBodyA := gen.AnswerApprovalJSONRequestBody{"answer": "allow_conversation", "note": ansNote}
	ansResp, err := appHandler.AnswerApproval(answerCtx, gen.AnswerApprovalRequestObject{
		ApprovalId: openCard.ID,
		Body:       &ansBodyA,
	})
	if err != nil {
		t.Fatalf("AnswerApproval(allow_conversation): %v", err)
	}
	if _, ok := ansResp.(gen.AnswerApproval200JSONResponse); !ok {
		t.Fatalf("expected 200 OK on allow_conversation, got %T", ansResp)
	}

	// Run A MUST complete BOTH tool calls with ONLY ONE approval card!
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, gErr := bStore.Runs().Get(acctCtx, runA.ID)
		if gErr == nil && (got.Status == "done" || got.Status == "failed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	gotA, _ := bStore.Runs().Get(acctCtx, runA.ID)
	if gotA.Status != "done" || toolCalls.Load() != 2 {
		t.Fatalf("allow_conversation runA status=%q toolCalls=%d, want done and 2 (second step auto-allowed)", gotA.Status, toolCalls.Load())
	}

	// Verify note was persisted atomically in detail AND emitted in approval.answered event!
	reloadedCard, _ := appStore.Approvals().Get(acctCtx, openCard.ID)
	if !strings.Contains(string(reloadedCard.Detail), ansNote) {
		t.Fatalf("expected note %q in persisted approval detail, got %s", ansNote, string(reloadedCard.Detail))
	}
	evsA, _ := dStore.DeviceEvents.List(acctCtx, ports.ListOpts{Limit: 100, Filter: map[string]string{"device_id": runs.CloudVirtualDeviceID(cr024Acct)}})
	sawNoteInEvent := false
	for _, ev := range evsA.Items {
		if ev.Type == string(gen.EventTypeApprovalAnswered) && strings.Contains(string(ev.Payload), ansNote) {
			sawNoteInEvent = true
		}
	}
	if !sawNoteInEvent {
		t.Fatalf("expected approval.answered event to carry note %q atomically without race", ansNote)
	}

	// --- Subtest B: allow_always persists PolicyRule so a BRAND-NEW conversation auto-allows! ---
	convB := bots.Conversation{
		ID:        "01J00000000000000000CONVG2",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: now,
	}
	_ = bStore.Conversations().Put(acctCtx, convB)
	runB := bots.Run{
		ID:             "01J00000000000000000RUNG02",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: convB.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      now,
	}
	_ = bStore.Runs().Put(acctCtx, runB)
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGG02",
		AccountID:      cr024Acct,
		ConversationID: convB.ID,
		RunID:          &runB.ID,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"text","text":"mutate again"}]`),
		CreatedAt:      now,
	})
	if err := exec.EnqueueRun(acctCtx, botRec, convB, runB, ""); err != nil {
		t.Fatalf("EnqueueRun B: %v", err)
	}

	var openCardB storeapprovals.Approval
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		page, lErr := appStore.Approvals().List(acctCtx, ports.ListOpts{Limit: 10, Filter: map[string]string{"status": storeapprovals.ApprovalStatusOpen}})
		if lErr == nil && len(page.Items) > 0 {
			openCardB = page.Items[0]
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if openCardB.ID == "" {
		t.Fatalf("timed out waiting for open approval card on runB")
	}

	ansBodyB := gen.AnswerApprovalJSONRequestBody{"answer": "allow_always"}
	ansRespB, err := appHandler.AnswerApproval(answerCtx, gen.AnswerApprovalRequestObject{
		ApprovalId: openCardB.ID,
		Body:       &ansBodyB,
	})
	if err != nil {
		t.Fatalf("AnswerApproval(allow_always): %v", err)
	}
	if _, ok := ansRespB.(gen.AnswerApproval200JSONResponse); !ok {
		t.Fatalf("expected 200 OK on allow_always, got %T", ansRespB)
	}

	// PolicyRule MUST be durably persisted in policy_rules!
	rulesPage, err := appStore.PolicyRules().List(acctCtx, ports.ListOpts{Limit: 20})
	if err != nil || len(rulesPage.Items) == 0 {
		t.Fatalf("expected allow_always to persist PolicyRule in policy_rules, got items=%d err=%v", len(rulesPage.Items), err)
	}

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, gErr := bStore.Runs().Get(acctCtx, runB.ID)
		if gErr == nil && (got.Status == "done" || got.Status == "failed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if gotB, _ := bStore.Runs().Get(acctCtx, runB.ID); gotB.Status != "done" {
		t.Fatalf("runB status=%q, want done", gotB.Status)
	}

	// Brand-new conversation C MUST auto-allow mutate_doc via persisted PolicyRule with ZERO approval prompts!
	convC := bots.Conversation{
		ID:        "01J00000000000000000CONVG3",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: now,
	}
	_ = bStore.Conversations().Put(acctCtx, convC)
	runC := bots.Run{
		ID:             "01J00000000000000000RUNG03",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: convC.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      now,
	}
	_ = bStore.Runs().Put(acctCtx, runC)
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGG03",
		AccountID:      cr024Acct,
		ConversationID: convC.ID,
		RunID:          &runC.ID,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"text","text":"mutate third time"}]`),
		CreatedAt:      now,
	})
	if err := exec.EnqueueRun(acctCtx, botRec, convC, runC, ""); err != nil {
		t.Fatalf("EnqueueRun C: %v", err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, gErr := bStore.Runs().Get(acctCtx, runC.ID)
		if gErr == nil && (got.Status == "done" || got.Status == "failed") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if gotC, _ := bStore.Runs().Get(acctCtx, runC.ID); gotC.Status != "done" {
		t.Fatalf("runC status=%q, want done (auto-allowed via persisted PolicyRule)", gotC.Status)
	}
	if toolCalls.Load() != 6 {
		t.Fatalf("total mutate_doc calls = %d, want 6 across runs A/B/C", toolCalls.Load())
	}
}

// 12. Bugbot R2 #4 & #5: StreamRemoteSSE paginates past maxStreamLimit (200) and
// 2*maxStreamLimit (400), closes Bus sequence gaps via DB replay, and filters by
// run_id in SQL without leaking noise events from other runs.
func TestCR024_R2_StreamRemoteSSEPaginatesBeyond400AndFiltersByRunIDInSQL(t *testing.T) {
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	now := time.Now().UTC()

	dStore, err := devices.NewStore(cs.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	bus := newTestBus()

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTP01",
		AccountID:    cr024Acct,
		Name:         "Pagination Bot",
		Placement:    "cloud",
		ApprovalMode: "ask",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Version:      1,
		CreatedAt:    now,
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J00000000000000000CONVP1",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: now,
	}
	_ = bStore.Conversations().Put(acctCtx, conv)

	// Seed 250 noise events from another historical run on the same virtual device
	// BEFORE our target run starts so an unfiltered scan would waste an entire page.
	virtDevID := runs.CloudVirtualDeviceID(cr024Acct)
	revEpoch := time.Unix(0, 0).UTC()
	_ = dStore.Devices.Put(acctCtx, devices.Device{
		ID:        virtDevID,
		AccountID: cr024Acct,
		Name:      "hugo-cloud",
		Kind:      devices.DeviceKindServer,
		PublicKey: []byte("hugo-cloud-executor"),
		RevokedAt: &revEpoch,
		CreatedAt: now,
	})
	for i := 1; i <= 250; i++ {
		payload := fmt.Sprintf(`{"account_id":%q,"bot_id":%q,"conversation_id":%q,"run_id":"01J00000000000000000OLDNOI","device_id":%q,"seq":%d,"type":"run.delta","data":{"text":"noise"}}`,
			cr024Acct, botRec.ID, conv.ID, virtDevID, i)
		if err := cs.DB().Exec(
			`INSERT INTO device_events (device_id, seq, account_id, fence, type, payload, received_at) VALUES (?, ?, ?, 1, 'run.delta', ?, ?)`,
			virtDevID, i, cr024Acct, payload, now,
		).Error; err != nil {
			t.Fatalf("insert noise event %d: %v", i, err)
		}
	}

	const totalDeltas = 450
	gateHalfway := make(chan struct{})
	releaseTail := make(chan struct{})
	drv := &r2FuncDriver{
		Driver: fake.New(),
		fn: func(_ context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
			var sb strings.Builder
			for i := 0; i < totalDeltas; i++ {
				if i == 250 {
					close(gateHalfway)
					<-releaseTail
				}
				tok := fmt.Sprintf("d%d ", i)
				sb.WriteString(tok)
				out <- ports.Delta{Kind: ports.DeltaText, Text: tok}
			}
			return &ports.Message{
				Role:   ports.RoleAssistant,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: sb.String()}},
				Model:  "fake-smart",
			}, nil
		},
	}
	reg := engregistry.New()
	_ = reg.RegisterDriver("fake", drv)

	execA, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Devices:        dStore.Devices,
		DeviceEvents:   dStore.DeviceEvents,
		Bus:            bus,
		DriverResolver: reg.DriverForRole,
		PollInterval:   20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor A: %v", err)
	}
	t.Cleanup(func() { _ = execA.Close(context.Background()) })

	execB, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		Devices:        dStore.Devices,
		DeviceEvents:   dStore.DeviceEvents,
		Bus:            bus,
		DriverResolver: reg.DriverForRole,
		PollInterval:   20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor B: %v", err)
	}
	t.Cleanup(func() { _ = execB.Close(context.Background()) })

	runsHB, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		BotLeases:     dStore.BotLeases,
		DeviceEvents:  dStore.DeviceEvents,
		CloudExecutor: execB,
		Enforcer:      enf,
	})
	if err != nil {
		t.Fatalf("runs.New B: %v", err)
	}

	runRec := bots.Run{
		ID:             "01J00000000000000000RUNP01",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      now,
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSGP01",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		RunID:          &runRec.ID,
		Role:           "user",
		Blocks:         bots.JSON(`[{"kind":"text","text":"stream 450 chunks"}]`),
		CreatedAt:      now,
	})

	if err := execA.EnqueueRun(acctCtx, botRec, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}

	// Wait until >250 events (>maxStreamLimit=200) are already in DB before Replica B attaches!
	<-gateHalfway

	sseDone := make(chan string, 1)
	go func() {
		req := withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runRec.ID+"/events", nil))
		w := httptest.NewRecorder()
		runsHB.StreamRunEvents(w, req, runRec.ID, gen.StreamRunEventsParams{})
		sseDone <- w.Body.String()
	}()

	time.Sleep(60 * time.Millisecond)
	close(releaseTail)

	var body string
	select {
	case body = <-sseDone:
	case <-time.After(15 * time.Second):
		t.Fatalf("Replica B StreamRemoteSSE timed out draining 450 events")
	}

	var deltaCount int
	var sawFinished bool
	var sawClaim bool
	var sawNoise bool
	var prevID int64
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "id: ") {
			var curID int64
			_, _ = fmt.Sscanf(strings.TrimPrefix(line, "id: "), "%d", &curID)
			if curID <= prevID {
				t.Fatalf("non-monotonic or duplicate SSE id: prev=%d cur=%d", prevID, curID)
			}
			prevID = curID
		}
		if line == "event: run.delta" {
			deltaCount++
		}
		if line == "event: run.finished" {
			sawFinished = true
		}
		if line == "event: cloud.run.claimed" {
			sawClaim = true
		}
		if strings.Contains(line, `"01J00000000000000000OLDNOI"`) {
			sawNoise = true
		}
	}
	if sawClaim {
		t.Fatalf("internal cloud.run.claimed marker leaked into SSE stream")
	}
	if sawNoise {
		t.Fatalf("noise events from another run leaked into SSE stream")
	}
	if deltaCount != totalDeltas || !sawFinished {
		t.Fatalf("Replica B StreamRemoteSSE delivered %d/%d run.delta events, sawFinished=%v", deltaCount, totalDeltas, sawFinished)
	}
}

type failingBudgetMeter struct {
	ports.UsageMeter
	err error
}

func (f failingBudgetMeter) CheckBudget(_ context.Context, _ string, _ int64, _ ports.HostedBy) (ports.BudgetCheckResult, error) {
	return ports.BudgetCheckResult{}, f.err
}

// 13. Bugbot R2 #6: HostedByHugoCloud fails CLOSED on CheckBudget errors and
// unfunded ($0 / missing credit_balances) accounts, and debits funded credit_balances
// via Reserve + SettleInference without silently downgrading to free Record.
func TestCR024_R2_CloudMeteredDriverEnforcesCreditsAndFailsClosed(t *testing.T) {
	cs, bStore, _ := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	now := time.Now().UTC()

	dStore, err := devices.NewStore(cs.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	billStore, err := storebilling.New(storebilling.DialectSQLite, cs.DB())
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := billStore.MigrateSQLite(acctCtx); err != nil {
		t.Fatalf("billStore.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(acctCtx, cs.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	m, err := meter.New(billStore)
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	// Seed a real price_list entry for google/gemini-3-flash-preview.
	if err := m.UpsertPrice(acctCtx, ports.PriceEntry{
		Provider:               "google",
		Model:                  "gemini-3-flash-preview",
		EffectiveFrom:          now.Add(-time.Hour),
		InputPerMTokMicros:     500_000,   // $0.50 / MTok
		OutputPerMTokMicros:    3_000_000, // $3.00 / MTok
		CacheReadPerMTokMicros: 50_000,
		MarkupBPS:              0,
		Enabled:                true,
	}); err != nil {
		t.Fatalf("UpsertPrice: %v", err)
	}

	botRec := bots.Bot{
		ID:           "01J00000000000000000BOTC01",
		AccountID:    cr024Acct,
		Name:         "Cloud Credits Bot",
		Placement:    "cloud",
		ApprovalMode: "ask",
		Models:       bots.JSON(`{"main":{"engine":"google","model":"gemini-3-flash-preview"}}`),
		Version:      1,
		CreatedAt:    now,
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J00000000000000000CONVC1",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: now,
	}
	_ = bStore.Conversations().Put(acctCtx, conv)

	runAndWait := func(exec *runs.CloudExecutor, runID string) bots.Run {
		r := bots.Run{
			ID:             runID,
			AccountID:      cr024Acct,
			BotID:          botRec.ID,
			ConversationID: conv.ID,
			Origin:         "user",
			Status:         "queued",
			StartedAt:      now,
		}
		_ = bStore.Runs().Put(acctCtx, r)
		_ = bStore.Messages().Put(acctCtx, bots.Message{
			ID:             "01J00000000000000000M" + runID[len(runID)-5:],
			AccountID:      cr024Acct,
			ConversationID: conv.ID,
			RunID:          &r.ID,
			Role:           "user",
			Blocks:         bots.JSON(`[{"kind":"text","text":"hello"}]`),
			CreatedAt:      now,
		})
		if err := exec.EnqueueRun(acctCtx, botRec, conv, r, ""); err != nil {
			t.Fatalf("EnqueueRun(%s): %v", runID, err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			got, gErr := bStore.Runs().Get(acctCtx, runID)
			if gErr == nil && (got.Status == "done" || got.Status == "failed") {
				return got
			}
			time.Sleep(20 * time.Millisecond)
		}
		got, _ := bStore.Runs().Get(acctCtx, runID)
		return got
	}

	geminiCatalog := []ports.ModelInfo{{ID: "gemini-3-flash-preview", DisplayName: "Gemini 3 Flash Preview", ToolCalls: true, ContextWindow: 1_000_000}}

	// Subtest A: CheckBudget returning a non-ErrBudgetExceeded DB error MUST fail CLOSED!
	drvErr := &r2FuncDriver{
		Driver: fake.New(),
		models: geminiCatalog,
		fn: func(_ context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
			out <- ports.Delta{Kind: ports.DeltaText, Text: "should not run"}
			return &ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "should not run"}}}, nil
		},
	}
	regErr := engregistry.New()
	_ = regErr.RegisterDriver("google", drvErr)
	execBudgetErr, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "test",
		VertexProjectID: "test-proj",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Bots:            bStore.Bots(),
		Conversations:   bStore.Conversations(),
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		Devices:         dStore.Devices,
		DeviceEvents:    dStore.DeviceEvents,
		UsageMeter:      failingBudgetMeter{UsageMeter: m, err: errors.New("db unavailable")},
		BalanceLedger:   billStore.BalanceLedger(),
		DriverResolver:  regErr.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor(budgetErr): %v", err)
	}
	t.Cleanup(func() { _ = execBudgetErr.Close(context.Background()) })

	resBudgetErr := runAndWait(execBudgetErr, "01J00000000000000000RUNC01")
	if resBudgetErr.Status != "failed" || drvErr.called.Load() != 0 {
		t.Fatalf("CheckBudget DB error did not fail closed: status=%q driverCalls=%d", resBudgetErr.Status, drvErr.called.Load())
	}
	evsBudgetErr, _ := dStore.DeviceEvents.List(acctCtx, ports.ListOpts{Limit: 100, Filter: map[string]string{"device_id": runs.CloudVirtualDeviceID(cr024Acct)}})
	sawBudgetErrMsg := false
	for _, ev := range evsBudgetErr.Items {
		if ev.Type == "run.failed" && strings.Contains(string(ev.Payload), "budget check failed") && strings.Contains(string(ev.Payload), "db unavailable") {
			sawBudgetErrMsg = true
		}
	}
	if !sawBudgetErrMsg {
		t.Fatalf("expected run.failed event from CheckBudget error ('db unavailable'), got events=%+v", evsBudgetErr.Items)
	}

	// Subtest B: Missing credit_balances row (unfunded account) MUST fail CLOSED with insufficient_credit!
	drvUnfunded := &r2FuncDriver{
		Driver: fake.New(),
		models: geminiCatalog,
		fn: func(_ context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
			out <- ports.Delta{Kind: ports.DeltaText, Text: "free inference leak"}
			return &ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "free inference leak"}}}, nil
		},
	}
	regUnfunded := engregistry.New()
	_ = regUnfunded.RegisterDriver("google", drvUnfunded)
	execUnfunded, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "test",
		VertexProjectID: "test-proj",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Bots:            bStore.Bots(),
		Conversations:   bStore.Conversations(),
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		Devices:         dStore.Devices,
		DeviceEvents:    dStore.DeviceEvents,
		UsageMeter:      m,
		BalanceLedger:   billStore.BalanceLedger(),
		DriverResolver:  regUnfunded.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor(unfunded): %v", err)
	}
	t.Cleanup(func() { _ = execUnfunded.Close(context.Background()) })

	resUnfunded := runAndWait(execUnfunded, "01J00000000000000000RUNC02")
	if resUnfunded.Status != "failed" || drvUnfunded.called.Load() != 0 {
		t.Fatalf("unfunded account did not fail closed: status=%q driverCalls=%d", resUnfunded.Status, drvUnfunded.called.Load())
	}
	if resUnfunded.Usage == nil || !strings.Contains(string(*resUnfunded.Usage), `"insufficient_credit"`) {
		evs, _ := dStore.DeviceEvents.List(acctCtx, ports.ListOpts{Limit: 100, Filter: map[string]string{"device_id": runs.CloudVirtualDeviceID(cr024Acct)}})
		t.Fatalf("expected error_code=insufficient_credit in run.Usage, got %s; events=%+v", string(*resUnfunded.Usage), evs.Items)
	}

	// Subtest C: Funded account succeeds, debits credit_balances, releases reservation, and records usage_ledger!
	const initialBalance int64 = 10_000_000 // $10.00
	if err := billStore.BalanceLedger().Credit(acctCtx, initialBalance); err != nil {
		t.Fatalf("Credit: %v", err)
	}
	drvFunded := &r2FuncDriver{
		Driver: fake.New(),
		models: geminiCatalog,
		fn: func(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
			out <- ports.Delta{Kind: ports.DeltaText, Text: "paid response"}
			return &ports.Message{
				Role:   ports.RoleAssistant,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "paid response"}},
				Usage: ports.TokenUsage{
					InputTokens:  10_000,
					OutputTokens: 2_000,
					TotalTokens:  12_000,
				},
				Model: req.Model,
			}, nil
		},
	}
	regFunded := engregistry.New()
	_ = regFunded.RegisterDriver("google", drvFunded)
	execFunded, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "test",
		VertexProjectID: "test-proj",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Bots:            bStore.Bots(),
		Conversations:   bStore.Conversations(),
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		Devices:         dStore.Devices,
		DeviceEvents:    dStore.DeviceEvents,
		UsageMeter:      m,
		BalanceLedger:   billStore.BalanceLedger(),
		DriverResolver:  regFunded.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor(funded): %v", err)
	}
	t.Cleanup(func() { _ = execFunded.Close(context.Background()) })

	resFunded := runAndWait(execFunded, "01J00000000000000000RUNC03")
	if resFunded.Status != "done" || drvFunded.called.Load() != 1 {
		t.Fatalf("funded cloud run failed: status=%q driverCalls=%d", resFunded.Status, drvFunded.called.Load())
	}
	balAfter, err := billStore.BalanceLedger().GetBalance(acctCtx)
	if err != nil {
		t.Fatalf("GetBalance: %v", err)
	}
	if balAfter.ReservedMicros != 0 {
		t.Fatalf("expected reserved_micros == 0 after settle, got %d", balAfter.ReservedMicros)
	}
	if balAfter.BalanceMicros >= initialBalance {
		t.Fatalf("expected credit_balances to be debited (< %d), got %d", initialBalance, balAfter.BalanceMicros)
	}
	receipt, err := m.RunReceipt(acctCtx, "01J00000000000000000RUNC03")
	if err != nil || receipt.TotalEvents != 1 || receipt.TotalBilledMicros != (initialBalance-balAfter.BalanceMicros) {
		t.Fatalf("unexpected settled RunReceipt: %+v err=%v balanceDelta=%d", receipt, err, initialBalance-balAfter.BalanceMicros)
	}
}
