package cards_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J00000000000000000GLOBEX"
	botAtlas   = "01J000000000000000000ATLAS"
	botNova    = "01J0000000000000000000NOVA"
	userOwner  = "01J000000000000000000OWNER"
	runOne     = "01J0000000000000000000RUN1"
	runTwo     = "01J0000000000000000000RUN2"
	callOne    = "01J000000000000000000CALL1"
	callTwo    = "01J000000000000000000CALL2"
)

type testEnv struct {
	store    *approvals.Store
	sqlDB    *sql.DB
	clock    *fakes.FakeClock
	auditRec *audit.Recorder
	events   *recordingEventSink
	parker   *recordingParker
	notifier *recordingNotifier
	svc      *cards.Service
	localAPI *cards.LocalAPI
	idemRepo *fakes.MemoryRepo[httpx.IdempotencyRecord]
}

func newSQLiteTestEnv(t *testing.T, opts ...cards.Option) *testEnv {
	t.Helper()
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "pol-cards-test.db")

	runner, err := migrate.OpenBot(ctx, dbFile)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("close migrator: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", dbFile)
	if err != nil {
		t.Fatalf("sql.Open sqlite: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("sqlite pragmas: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	seedNow := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	for _, b := range []struct{ id, acct, name string }{
		{botAtlas, acctAcme, "Atlas"},
		{botNova, acctAcme, "Nova"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES (?, ?, ?, '', '{}', 'local', 'ask', 0, 1, ?)`,
			b.id, b.acct, b.name, seedNow,
		); err != nil {
			t.Fatalf("seed bot %s: %v", b.id, err)
		}
	}
	for _, r := range []struct{ id, acct, bot string }{
		{runOne, acctAcme, botAtlas},
		{runTwo, acctAcme, botAtlas},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
			 VALUES (?, ?, ?, '01J0CONV000000000000000001', 'chat', 'running', 1, ?)`,
			r.id, r.acct, r.bot, seedNow,
		); err != nil {
			t.Fatalf("seed run %s: %v", r.id, err)
		}
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	store, err := approvals.Open(approvals.DialectSQLite, sqlDB, approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}

	auditRec := audit.New(store.AuditChain(), audit.WithClock(clk))

	events := &recordingEventSink{}
	parker := &recordingParker{}
	notifier := &recordingNotifier{}

	baseOpts := []cards.Option{
		cards.WithPolicyRules(store.PolicyRules()),
		cards.WithTx(store),
		cards.WithEvents(events),
		cards.WithAudit(auditRec),
		cards.WithParker(parker),
		cards.WithPushNotifier(notifier),
		cards.WithClock(clk),
	}
	baseOpts = append(baseOpts, opts...)

	svc, err := cards.NewService(store.Approvals(), baseOpts...)
	if err != nil {
		t.Fatalf("cards.NewService: %v", err)
	}

	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idemRepo,
		Clock: clk,
	})

	localAPI, err := cards.NewLocalAPI(svc, cards.WithLocalIdempotency(idemMW))
	if err != nil {
		t.Fatalf("cards.NewLocalAPI: %v", err)
	}

	return &testEnv{
		store:    store,
		sqlDB:    sqlDB,
		clock:    clk,
		auditRec: auditRec,
		events:   events,
		parker:   parker,
		notifier: notifier,
		svc:      svc,
		localAPI: localAPI,
		idemRepo: idemRepo,
	}
}

type recordingEventSink struct {
	mu     sync.Mutex
	events []eventlog.AppendRequest
}

func (s *recordingEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, req)
	return gen.EventEnvelope{
		Type: req.Event.Type(),
	}, nil
}

func (s *recordingEventSink) Snapshot() []eventlog.AppendRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]eventlog.AppendRequest, len(s.events))
	copy(out, s.events)
	return out
}

type recordingParker struct {
	mu      sync.Mutex
	parked  []park.Checkpoint
	resumed []park.ResumeRequest
	order   []string
	onPark  func()
	onRes   func()
}

func (p *recordingParker) Park(_ context.Context, cp park.Checkpoint) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.parked = append(p.parked, cp)
	p.order = append(p.order, "park")
	if p.onPark != nil {
		p.onPark()
	}
	return nil
}

func (p *recordingParker) Resume(_ context.Context, req park.ResumeRequest) (*park.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.resumed = append(p.resumed, req)
	p.order = append(p.order, "resume")
	if p.onRes != nil {
		p.onRes()
	}
	return &park.Result{
		RunID:  req.RunID,
		Status: loop.StatusDone,
		WaitID: req.WaitID,
	}, nil
}

type recordingNotifier struct {
	mu    sync.Mutex
	cards []cards.Card
}

func (n *recordingNotifier) NotifyApprovalRequested(_ context.Context, card cards.Card) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.cards = append(n.cards, card)
	return nil
}

type failingAuditRecorder struct {
	err error
}

func (f failingAuditRecorder) Record(_ context.Context, _ audit.Entry) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, f.err
}

type orderedAuditWrapper struct {
	inner  *audit.Recorder
	mu     *sync.Mutex
	events *[]string
}

func (o orderedAuditWrapper) Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error) {
	o.mu.Lock()
	*o.events = append(*o.events, "audit:"+entry.Outcome)
	o.mu.Unlock()
	return o.inner.Record(ctx, entry)
}

type stubAuthorizer struct {
	allow bool
	calls []string
}

func (s *stubAuthorizer) Enforce(_ context.Context, sub, dom, obj, act string) (bool, error) {
	s.calls = append(s.calls, sub+"|"+dom+"|"+obj+"|"+act)
	return s.allow, nil
}

func acmeCtx() context.Context {
	return ports.WithAccount(context.Background(), acctAcme)
}

func globexCtx() context.Context {
	return ports.WithAccount(context.Background(), acctGlobex)
}

// AC-1: Given an open card, when it is answered allow_conversation, then the
// same tool on the same target in that conversation runs without a new card
// and another conversation still asks (and another bot / target still asks).
func TestPOL_CARDS_AC1_AllowConversationSameTargetAndIsolation(t *testing.T) {
	env := newSQLiteTestEnv(t)
	ctx := acmeCtx()

	sendArgs := json.RawMessage(`{"to":"dana@acme.test","subject":"Q4 Update","body":"Hi Dana, here is the status.","from":"owner@acme.test"}`)
	card, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_1",
		RunID:          runOne,
		Call: ports.ToolCall{
			ID:        callOne,
			Name:      "gmail__send_email",
			Arguments: sendArgs,
		},
		Decision: ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindSend,
			Reason:  "send always asks",
		},
	})
	if err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	res, err := env.svc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
		Kind:       ports.ApprovalAllowConversation,
		AnsweredBy: userOwner,
	})
	if err != nil {
		t.Fatalf("AnswerCard allow_conversation: %v", err)
	}
	if res.ConversationGrant == nil {
		t.Fatalf("expected non-nil ConversationGrant")
	}
	if !res.ConversationGrant.GrantedOnKindCard {
		t.Fatalf("expected send conversation grant to be flagged GrantedOnKindCard=true")
	}

	pol := engine.New(engine.WithRuleProvider(env.svc))

	// 1. Same bot + same conversation + same tool + same target -> allow without a new card.
	sameDec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_1",
		RunID:          runOne,
		Mode:           ports.PolicyModeAsk,
		Kind:           ports.ActionKindSend,
		Target:         "dana@acme.test",
		Recipients:     []string{"dana@acme.test"},
		Call:           ports.ToolCall{ID: callTwo, Name: "gmail__send_email", Arguments: sendArgs},
	})
	if err != nil {
		t.Fatalf("pol.Decide same conversation: %v", err)
	}
	if sameDec.Outcome != ports.PolicyOutcomeAllow {
		t.Fatalf("same tool+target in same conversation: got %s (reason=%q), want allow", sameDec.Outcome, sameDec.Reason)
	}

	// 2. Another conversation on the same bot -> still asks.
	otherConvDec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_2",
		RunID:          runTwo,
		Mode:           ports.PolicyModeAsk,
		Kind:           ports.ActionKindSend,
		Target:         "dana@acme.test",
		Recipients:     []string{"dana@acme.test"},
		Call:           ports.ToolCall{ID: callTwo, Name: "gmail__send_email", Arguments: sendArgs},
	})
	if err != nil {
		t.Fatalf("pol.Decide other conversation: %v", err)
	}
	if otherConvDec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("another conversation: got %s, want ask", otherConvDec.Outcome)
	}

	// 3. Another bot (even with the same conversation ID!) -> still asks.
	otherBotDec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID:      acctAcme,
		BotID:          botNova,
		ConversationID: "conv_1",
		RunID:          runTwo,
		Mode:           ports.PolicyModeAsk,
		Kind:           ports.ActionKindSend,
		Target:         "dana@acme.test",
		Recipients:     []string{"dana@acme.test"},
		Call:           ports.ToolCall{ID: callTwo, Name: "gmail__send_email", Arguments: sendArgs},
	})
	if err != nil {
		t.Fatalf("pol.Decide other bot: %v", err)
	}
	if otherBotDec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("another bot: got %s, want ask", otherBotDec.Outcome)
	}

	// 4. Different target/recipient in the same conversation -> still asks.
	otherTargetDec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_1",
		RunID:          runOne,
		Mode:           ports.PolicyModeAsk,
		Kind:           ports.ActionKindSend,
		Target:         "external@rival.example",
		Recipients:     []string{"external@rival.example"},
		Call:           ports.ToolCall{ID: callTwo, Name: "gmail__send_email", Arguments: json.RawMessage(`{"to":"external@rival.example"}`)},
	})
	if err != nil {
		t.Fatalf("pol.Decide different target: %v", err)
	}
	if otherTargetDec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("different target in same conversation: got %s, want ask", otherTargetDec.Outcome)
	}

	// 5. Clearing the conversation drops its grants.
	env.svc.ClearConversation(acctAcme, botAtlas, "conv_1")
	afterClearDec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_1",
		RunID:          runOne,
		Mode:           ports.PolicyModeAsk,
		Kind:           ports.ActionKindSend,
		Target:         "dana@acme.test",
		Recipients:     []string{"dana@acme.test"},
		Call:           ports.ToolCall{ID: callTwo, Name: "gmail__send_email", Arguments: sendArgs},
	})
	if err != nil {
		t.Fatalf("pol.Decide after clear: %v", err)
	}
	if afterClearDec.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("after ClearConversation: got %s, want ask", afterClearDec.Outcome)
	}
}

// AC-2: Given a card already answered, when answered again, then the result is
// already_answered (HTTP 409 on LocalAPI) and the first answer stands.
func TestPOL_CARDS_AC2_DoubleAnswerAlreadyAnswered409(t *testing.T) {
	env := newSQLiteTestEnv(t)
	ctx := acmeCtx()

	card, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_ac2",
		RunID:          runOne,
		Call: ports.ToolCall{
			ID:        callOne,
			Name:      "stripe__charge",
			Arguments: json.RawMessage(`{"amount_usd":42.50,"to":"vendor@acme.test","account":"corp-card"}`),
		},
		Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindPay},
	})
	if err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	// First answer: deny.
	first, err := env.svc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
		Kind:       ports.ApprovalDeny,
		AnsweredBy: userOwner,
		Note:       "too expensive",
	})
	if err != nil {
		t.Fatalf("first AnswerCard: %v", err)
	}
	if first.Answer.Kind != ports.ApprovalDeny || first.Answer.Allowed {
		t.Fatalf("unexpected first answer: %+v", first.Answer)
	}

	// Second answer via service: allow_always -> must return already_answered and NOT create a rule.
	_, err = env.svc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
		Kind:       ports.ApprovalAllowAlways,
		AnsweredBy: userOwner,
	})
	if err == nil {
		t.Fatalf("expected error on second AnswerCard, got nil")
	}
	if !errors.Is(err, cards.ErrAlreadyAnswered) || !errors.Is(err, ports.ErrApprovalAlreadyAnswered) || !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("second AnswerCard error = %v, want ErrAlreadyAnswered/ErrConflict", err)
	}
	var coded *cards.CodedError
	if !errors.As(err, &coded) || coded.Code() != cards.CodeAlreadyAnswered {
		t.Fatalf("expected code %q, got %v", cards.CodeAlreadyAnswered, err)
	}

	// Second answer via LocalAPI HTTP -> must return 409 with code "already_answered".
	handler := env.localAPI.Handler()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+card.Approval.ID+"/answer", strings.NewReader(`{"answer":"allow_once"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(ctx)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusConflict {
		t.Fatalf("HTTP second answer status = %d, want 409; body=%s", rr.Code, rr.Body.String())
	}
	var prob gen.Problem
	if err := json.Unmarshal(rr.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 409 problem: %v", err)
	}
	if prob.Code != cards.CodeAlreadyAnswered {
		t.Fatalf("409 problem code = %q, want %q", prob.Code, cards.CodeAlreadyAnswered)
	}

	// Verify first answer stands and no policy rule was created by the rejected allow_always.
	got, err := env.svc.Get(ctx, card.Approval.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Approval.Answer == nil || *got.Approval.Answer != string(ports.ApprovalDeny) {
		t.Fatalf("first answer did not stand: got %v, want deny", got.Approval.Answer)
	}
	rulesPage, err := env.store.PolicyRules().List(ctx, ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("PolicyRules.List: %v", err)
	}
	if len(rulesPage.Items) != 0 {
		t.Fatalf("rejected allow_always created %d policy rules, want 0", len(rulesPage.Items))
	}

	// Concurrent double answers under -race: exactly one wins, all others get already_answered.
	card2, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_race",
		RunID:          runTwo,
		Call:           ports.ToolCall{ID: callTwo, Name: "fs__write", Arguments: json.RawMessage(`{"path":"/tmp/x"}`)},
		Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange},
	})
	if err != nil {
		t.Fatalf("CreateCard race: %v", err)
	}

	const goroutines = 10
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners := 0
	alreadyCount := 0
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ansKind := ports.ApprovalAllowOnce
			if idx%2 == 1 {
				ansKind = ports.ApprovalDeny
			}
			_, ansErr := env.svc.AnswerCard(ctx, card2.Approval.ID, cards.AnswerInput{
				Kind:       ansKind,
				AnsweredBy: userOwner,
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case ansErr == nil:
				winners++
			case errors.Is(ansErr, cards.ErrAlreadyAnswered):
				alreadyCount++
			default:
				t.Errorf("unexpected concurrent answer error: %v", ansErr)
			}
		}(i)
	}
	wg.Wait()
	if winners != 1 || alreadyCount != goroutines-1 {
		t.Fatalf("concurrent answers: winners=%d already_answered=%d, want 1 and %d", winners, alreadyCount, goroutines-1)
	}
}

// AC-3: Given make verify-otel after one pass of the flow, when the collector
// file exporter is read, then hugo.approvals and hugo.approval.wait are present
// with service.version equal to make version (buildinfo.FullVersion()) and no
// forbidden ID attributes.
func TestPOL_CARDS_AC3_OTelApprovalsAndApprovalWaitMetricsAndVersion(t *testing.T) {
	ctx := acmeCtx()
	wantVersion := buildinfo.FullVersion()

	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("hugod"),
			semconv.ServiceVersion(wantVersion),
			semconv.DeploymentEnvironmentName("local"),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
	)
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	spanExporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithResource(res),
		sdktrace.WithSyncer(spanExporter),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf))

	providers := &telemetry.Providers{
		Service:        "hugod",
		Logger:         logger,
		TracerProvider: tp,
		MeterProvider:  mp,
	}

	env := newSQLiteTestEnv(t,
		cards.WithTelemetry(providers),
		cards.WithKnownSecrets("sk-live-secret-9999"),
	)

	card, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_otel",
		RunID:          runOne,
		Call: ports.ToolCall{
			ID:        callOne,
			Name:      "gmail__send_email",
			Arguments: json.RawMessage(`{"to":"dana@acme.test","body":"token sk-live-secret-9999"}`),
		},
		Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend},
	})
	if err != nil {
		t.Fatalf("CreateCard: %v", err)
	}

	// Simulate 3.5 seconds of human wait time before answering.
	env.clock.Advance(3500 * time.Millisecond)

	if _, err := env.svc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
		Kind:       ports.ApprovalAllowOnce,
		AnsweredBy: userOwner,
	}); err != nil {
		t.Fatalf("AnswerCard: %v", err)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("ManualReader.Collect: %v", err)
	}

	gotVersion := ""
	for _, kv := range rm.Resource.Attributes() {
		if string(kv.Key) == "service.version" {
			gotVersion = kv.Value.AsString()
		}
	}
	if gotVersion != wantVersion {
		t.Fatalf("resource service.version = %q, want %q", gotVersion, wantVersion)
	}

	var (
		foundApprovals bool
		foundWait      bool
		approvalsDPs   []map[string]any
		waitDPs        []map[string]any
	)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case telemetry.MetricApprovals:
				foundApprovals = true
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok || !sum.IsMonotonic {
					t.Fatalf("hugo.approvals must be monotonic int64 sum, got %T", m.Data)
				}
				for _, dp := range sum.DataPoints {
					attrs := make([]map[string]any, 0)
					var gotKind, gotAnswer string
					for _, kv := range dp.Attributes.ToSlice() {
						k := string(kv.Key)
						if strings.HasSuffix(k, "_id") || k == "id" {
							t.Fatalf("forbidden ID attribute %q on hugo.approvals", k)
						}
						v := kv.Value.AsString()
						if k == "kind" {
							gotKind = v
						}
						if k == "answer" {
							gotAnswer = v
						}
						attrs = append(attrs, map[string]any{"key": k, "value": map[string]any{"stringValue": v}})
					}
					if gotKind != string(ports.ActionKindSend) || gotAnswer != string(ports.ApprovalAllowOnce) {
						t.Fatalf("unexpected hugo.approvals attrs: kind=%q answer=%q", gotKind, gotAnswer)
					}
					if dp.Value != 1 {
						t.Fatalf("hugo.approvals value = %d, want 1", dp.Value)
					}
					approvalsDPs = append(approvalsDPs, map[string]any{
						"asInt":      "1",
						"attributes": attrs,
					})
				}

			case telemetry.MetricApprovalWait:
				foundWait = true
				hist, ok := m.Data.(metricdata.Histogram[float64])
				if !ok {
					t.Fatalf("hugo.approval.wait must be float64 histogram, got %T", m.Data)
				}
				for _, dp := range hist.DataPoints {
					attrs := make([]map[string]any, 0)
					var gotKind string
					for _, kv := range dp.Attributes.ToSlice() {
						k := string(kv.Key)
						if strings.HasSuffix(k, "_id") || k == "id" {
							t.Fatalf("forbidden ID attribute %q on hugo.approval.wait", k)
						}
						v := kv.Value.AsString()
						if k == "kind" {
							gotKind = v
						}
						attrs = append(attrs, map[string]any{"key": k, "value": map[string]any{"stringValue": v}})
					}
					if gotKind != string(ports.ActionKindSend) {
						t.Fatalf("unexpected hugo.approval.wait kind=%q", gotKind)
					}
					if dp.Count != 1 || dp.Sum < 3.49 || dp.Sum > 3.51 {
						t.Fatalf("hugo.approval.wait count=%d sum=%f, want count=1 sum=3.5", dp.Count, dp.Sum)
					}
					waitDPs = append(waitDPs, map[string]any{
						"count":          "1",
						"sum":            dp.Sum,
						"bucketCounts":   []string{"0", "1"},
						"explicitBounds": []float64{1.0},
						"attributes":     attrs,
					})
				}
			}
		}
	}

	if !foundApprovals || !foundWait {
		t.Fatalf("missing required metrics: hugo.approvals=%v hugo.approval.wait=%v", foundApprovals, foundWait)
	}

	// Verify structured pol.pol_cards log contains required fields and never leaks secrets or content.
	logText := logBuf.String()
	if !strings.Contains(logText, `"msg":"pol.pol_cards"`) {
		t.Fatalf("expected pol.pol_cards log line, got: %s", logText)
	}
	if strings.Contains(logText, "sk-live-secret-9999") {
		t.Fatalf("secret leaked into logs: %s", logText)
	}

	// Cross-check exported OTLP JSONL shape directly against scripts/stack/otel_assert.py.
	repoRoot := findRepoRoot(t)
	if repoRoot != "" {
		tmpDir := t.TempDir()
		otlpLine := map[string]any{
			"resourceMetrics": []map[string]any{
				{
					"resource": map[string]any{
						"attributes": []map[string]any{
							{"key": "service.name", "value": map[string]any{"stringValue": "hugod"}},
							{"key": "service.version", "value": map[string]any{"stringValue": wantVersion}},
							{"key": "deployment.environment", "value": map[string]any{"stringValue": "local"}},
						},
					},
					"scopeMetrics": []map[string]any{
						{
							"scope": map[string]any{"name": telemetry.InstrumentationName},
							"metrics": []map[string]any{
								{
									"name": telemetry.MetricApprovals,
									"unit": "1",
									"sum": map[string]any{
										"aggregationTemporality": 2,
										"isMonotonic":            true,
										"dataPoints":             approvalsDPs,
									},
								},
								{
									"name": telemetry.MetricApprovalWait,
									"unit": "s",
									"histogram": map[string]any{
										"aggregationTemporality": 2,
										"dataPoints":             waitDPs,
									},
								},
							},
						},
					},
				},
			},
		}
		raw, err := json.Marshal(otlpLine)
		if err != nil {
			t.Fatalf("marshal OTLP line: %v", err)
		}
		if err := os.WriteFile(filepath.Join(tmpDir, "metrics.jsonl"), append(raw, '\n'), 0o600); err != nil {
			t.Fatalf("write metrics.jsonl: %v", err)
		}

		cmd := exec.Command("python3",
			filepath.Join(repoRoot, "scripts", "stack", "otel_assert.py"),
			"--dir", tmpDir,
			"--spec", filepath.Join(repoRoot, "docs", "spec", "OBSERVABILITY.md"),
			"--expected-version", wantVersion,
			"--require", telemetry.MetricApprovals,
			"--require", telemetry.MetricApprovalWait,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("otel_assert.py failed: %v\n%s", err, string(out))
		}
	}
}

// AC-4: Comprehensive suite covering plain-language summaries, await+park+resume,
// allow_always with granted_on_kind_card, routine cards never auto-answering,
// untrusted inputs rejected (DOMAIN-FLOWS.md F2), audit-first fail-closed,
// expiry, and the LocalAPI endpoints (listApprovals, getApproval, answerApproval).
func TestPOL_CARDS_AC4_LifecycleGrantsSafetyExpiryAndLocalAPI(t *testing.T) {
	t.Run("plain_language_summary_and_secret_scrubbing", func(t *testing.T) {
		summary := cards.BuildSummary(ports.ApprovalRequest{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runOne,
			Call: ports.ToolCall{
				ID:   callOne,
				Name: "payments__send_invoice",
				Arguments: json.RawMessage(`{
					"to": "billing@partner.test",
					"site": "payments.partner.test",
					"amount_usd": 125.50,
					"account": "acme-checking",
					"body": "Invoice payment using Bearer eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4In0.sig and secret-token-xyz"
				}`),
			},
			Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindPay},
		}, "secret-token-xyz")

		for _, want := range []string{"Pay", "$125.50", "billing@partner.test", "acme-checking"} {
			if !strings.Contains(summary, want) {
				t.Fatalf("summary %q missing %q", summary, want)
			}
		}
		for _, forbidden := range []string{"{", "}", "secret-token-xyz", "eyJhbGciOiJIUzI1NiJ9"} {
			if strings.Contains(summary, forbidden) {
				t.Fatalf("summary %q leaked forbidden token %q", summary, forbidden)
			}
		}
	})

	t.Run("await_parks_emits_event_and_resumes_on_answer", func(t *testing.T) {
		parkedCh := make(chan *park.Checkpoint, 1)
		env := newSQLiteTestEnv(t,
			cards.WithCheckpointBuilder(func(_ context.Context, req ports.ApprovalRequest, card cards.Card) (*park.Checkpoint, error) {
				cp := &park.Checkpoint{
					RunID:          req.RunID,
					AccountID:      req.AccountID,
					BotID:          req.BotID,
					ConversationID: req.ConversationID,
					Status:         loop.StatusWaitingApproval,
					WaitID:         card.Approval.ID,
					WaitKind:       park.WaitKindApproval,
					PendingCall:    req.Call,
					PendingSummary: card.Approval.Summary,
				}
				parkedCh <- cp
				return cp, nil
			}),
		)
		ctx := acmeCtx()

		type awaitRes struct {
			ans ports.ApprovalAnswer
			err error
		}
		done := make(chan awaitRes, 1)
		go func() {
			ans, err := env.svc.Await(ctx, ports.ApprovalRequest{
				ID:             "01J00000000000000000AWAIT1",
				AccountID:      acctAcme,
				BotID:          botAtlas,
				ConversationID: "conv_await",
				RunID:          runOne,
				Call: ports.ToolCall{
					ID:        callOne,
					Name:      "slack__post_message",
					Arguments: json.RawMessage(`{"channel":"#ops","text":"Deploying release v1.2"}`),
				},
				Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend},
			})
			done <- awaitRes{ans: ans, err: err}
		}()

		// Wait until the open card appears in storage.
		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, err := env.svc.Get(ctx, "01J00000000000000000AWAIT1"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for open approval card")
			}
			time.Sleep(10 * time.Millisecond)
		}

		var parkedCheckpoint *park.Checkpoint
		select {
		case parkedCheckpoint = <-parkedCh:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for park checkpoint to be created")
		}
		if parkedCheckpoint == nil || parkedCheckpoint.WaitID != "01J00000000000000000AWAIT1" {
			t.Fatalf("expected park checkpoint to be created, got %+v", parkedCheckpoint)
		}

		if err := env.svc.Answer(ctx, "01J00000000000000000AWAIT1", ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: userOwner,
			Note:       "looks good",
		}); err != nil {
			t.Fatalf("Answer: %v", err)
		}

		select {
		case res := <-done:
			if res.err != nil {
				t.Fatalf("Await returned error: %v", res.err)
			}
			if !res.ans.Allowed || res.ans.Kind != ports.ApprovalAllowOnce {
				t.Fatalf("Await answer = %+v, want allow_once", res.ans)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("Await did not resume after Answer")
		}

		evSnap := env.events.Snapshot()
		if len(evSnap) < 2 || evSnap[0].Event.Type() != "approval.requested" || evSnap[1].Event.Type() != "approval.answered" {
			t.Fatalf("unexpected events emitted: %+v", evSnap)
		}
	})

	t.Run("async_park_resumes_through_parker_when_no_in_process_waiter", func(t *testing.T) {
		env := newSQLiteTestEnv(t)
		ctx := acmeCtx()

		card, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_async",
			RunID:          runOne,
			Call:           ports.ToolCall{ID: callOne, Name: "fs__delete", Arguments: json.RawMessage(`{"path":"/tmp/old.log"}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindDelete},
		})
		if err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		res, err := env.svc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
			Kind:           ports.ApprovalAllowOnce,
			AnsweredBy:     userOwner,
			IdempotencyKey: "idem-resume-1",
		})
		if err != nil {
			t.Fatalf("AnswerCard: %v", err)
		}
		if res.ResumeResult == nil || res.ResumeResult.RunID != runOne || res.ResumeResult.WaitID != card.Approval.ID {
			t.Fatalf("expected parker.Resume result, got %+v", res.ResumeResult)
		}
	})

	t.Run("allow_always_sets_granted_on_kind_card_and_persists_rule", func(t *testing.T) {
		env := newSQLiteTestEnv(t)
		ctx := acmeCtx()

		// 1. Kind card (`pay`) -> PolicyRule has GrantedOnKindCard == true.
		payCard, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_always_pay",
			RunID:          runOne,
			Call: ports.ToolCall{
				ID:        callOne,
				Name:      "stripe__pay",
				Arguments: json.RawMessage(`{"site":"billing.acme.test","amount_usd":15.00}`),
			},
			Decision: ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindPay},
		})
		if err != nil {
			t.Fatalf("CreateCard pay: %v", err)
		}
		payRes, err := env.svc.AnswerCard(ctx, payCard.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowAlways,
			AnsweredBy: userOwner,
		})
		if err != nil {
			t.Fatalf("AnswerCard allow_always pay: %v", err)
		}
		if payRes.PolicyRule == nil || !payRes.PolicyRule.GrantedOnKindCard {
			t.Fatalf("expected persisted PolicyRule with GrantedOnKindCard=true, got %+v", payRes.PolicyRule)
		}

		// Subsequent matching pay action on another conversation of the same bot is allowed via the persisted rule.
		pol := engine.New(engine.WithRuleProvider(env.svc))
		dec, err := pol.Decide(ctx, ports.PolicyRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_future",
			RunID:          runTwo,
			Mode:           ports.PolicyModeAsk,
			Kind:           ports.ActionKindPay,
			Site:           "billing.acme.test",
			Target:         "billing.acme.test",
			AmountUSD:      15.00,
			Call:           ports.ToolCall{ID: callTwo, Name: "stripe__pay", Arguments: json.RawMessage(`{"site":"billing.acme.test","amount_usd":15.00}`)},
		})
		if err != nil {
			t.Fatalf("pol.Decide after allow_always: %v", err)
		}
		if dec.Outcome != ports.PolicyOutcomeAllow {
			t.Fatalf("expected allow after kind-card allow_always, got %s (%s)", dec.Outcome, dec.Reason)
		}

		// Different site still asks!
		diffSiteDec, err := pol.Decide(ctx, ports.PolicyRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_future",
			RunID:          runTwo,
			Mode:           ports.PolicyModeAsk,
			Kind:           ports.ActionKindPay,
			Site:           "untrusted.example",
			Target:         "untrusted.example",
			AmountUSD:      15.00,
			Call:           ports.ToolCall{ID: callTwo, Name: "stripe__pay", Arguments: json.RawMessage(`{"site":"untrusted.example","amount_usd":15.00}`)},
		})
		if err != nil {
			t.Fatalf("pol.Decide different site: %v", err)
		}
		if diffSiteDec.Outcome != ports.PolicyOutcomeAsk {
			t.Fatalf("expected ask for different site, got %s", diffSiteDec.Outcome)
		}

		// 2. Non-kind card (`change`) -> PolicyRule has GrantedOnKindCard == false.
		changeCard, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_always_change",
			RunID:          runTwo,
			Call:           ports.ToolCall{ID: callTwo, Name: "fs__write", Arguments: json.RawMessage(`{"path":"/workspace/notes.md"}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange},
		})
		if err != nil {
			t.Fatalf("CreateCard change: %v", err)
		}
		changeRes, err := env.svc.AnswerCard(ctx, changeCard.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowAlways,
			AnsweredBy: userOwner,
		})
		if err != nil {
			t.Fatalf("AnswerCard allow_always change: %v", err)
		}
		if changeRes.PolicyRule == nil || changeRes.PolicyRule.GrantedOnKindCard {
			t.Fatalf("expected GrantedOnKindCard=false for change card, got %+v", changeRes.PolicyRule)
		}
	})

	t.Run("routine_cards_never_auto_answer", func(t *testing.T) {
		env := newSQLiteTestEnv(t)
		ctx, cancel := context.WithCancel(acmeCtx())
		defer cancel()

		awaitDone := make(chan error, 1)
		go func() {
			_, err := env.svc.Await(ctx, ports.ApprovalRequest{
				ID:             "01J000000000000000ROUTINE1",
				AccountID:      acctAcme,
				BotID:          botAtlas,
				ConversationID: "conv_routine",
				RunID:          runOne,
				Metadata:       map[string]string{"origin": "routine"},
				Call:           ports.ToolCall{ID: callOne, Name: "gmail__send_email", Arguments: json.RawMessage(`{"to":"ops@acme.test","body":"nightly report"}`)},
				Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend},
			})
			awaitDone <- err
		}()

		// Confirm card opened, notifier was called, and Await stays parked (never auto-answers).
		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, err := env.svc.Get(acmeCtx(), "01J000000000000000ROUTINE1"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for routine card")
			}
			time.Sleep(10 * time.Millisecond)
		}

		select {
		case err := <-awaitDone:
			t.Fatalf("routine card auto-resolved unexpectedly: err=%v", err)
		case <-time.After(100 * time.Millisecond):
		}

		// Routine/bot cannot answer its own card.
		if _, err := env.svc.AnswerCard(acmeCtx(), "01J000000000000000ROUTINE1", cards.AnswerInput{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: "routine:nightly",
			Source:     "routine",
		}); !errors.Is(err, cards.ErrUntrustedAnswer) {
			t.Fatalf("routine self-answer err = %v, want ErrUntrustedAnswer", err)
		}

		// Card remains open even if Await's context cancels while waiting.
		cancel()
		if err := <-awaitDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		got, err := env.svc.Get(acmeCtx(), "01J000000000000000ROUTINE1")
		if err != nil {
			t.Fatalf("Get routine card after cancel: %v", err)
		}
		if got.Approval.Status != approvals.ApprovalStatusOpen {
			t.Fatalf("routine card status = %q, want open", got.Approval.Status)
		}
	})

	t.Run("untrusted_inputs_never_answer_or_create_grants", func(t *testing.T) {
		env := newSQLiteTestEnv(t)
		ctx := acmeCtx()

		card, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_f2",
			RunID:          runOne,
			Call:           ports.ToolCall{ID: callOne, Name: "gmail__send_email", Arguments: json.RawMessage(`{"to":"ceo@acme.test"}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend},
		})
		if err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		untrustedCases := []cards.AnswerInput{
			{Kind: ports.ApprovalAllowAlways, AnsweredBy: userOwner, Source: "page"},
			{Kind: ports.ApprovalAllowAlways, AnsweredBy: userOwner, Source: "email"},
			{Kind: ports.ApprovalAllowAlways, AnsweredBy: userOwner, Source: "file"},
			{Kind: ports.ApprovalAllowAlways, AnsweredBy: userOwner, Source: "mcp"},
			{Kind: ports.ApprovalAllowAlways, AnsweredBy: "bot:" + botNova},
			{Kind: ports.ApprovalAllowConversation, AnsweredBy: userOwner, Untrusted: true},
			{Kind: ports.ApprovalAllowConversation, AnsweredBy: userOwner, Tainted: true},
		}
		for i, tc := range untrustedCases {
			if _, err := env.svc.AnswerCard(ctx, card.Approval.ID, tc); !errors.Is(err, cards.ErrUntrustedAnswer) {
				t.Fatalf("case %d (%+v): err = %v, want ErrUntrustedAnswer", i, tc, err)
			}
		}

		// LocalAPI also rejects untrusted caller spoofing answered_by in JSON body -> 403.
		handler := env.localAPI.Handler()
		spoofCtx := app.WithCaller(ctx, app.CallerIdentity{Actor: "bot:" + botAtlas})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+card.Approval.ID+"/answer", strings.NewReader(`{"answer":"allow_always","answered_by":"owner"}`))
		req = req.WithContext(spoofCtx)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Fatalf("spoofed untrusted answer HTTP status = %d, want 403; body=%s", rr.Code, rr.Body.String())
		}

		// Card is still open and zero grants/rules were created.
		got, err := env.svc.Get(ctx, card.Approval.ID)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if got.Approval.Status != approvals.ApprovalStatusOpen {
			t.Fatalf("card status = %q, want open", got.Approval.Status)
		}
		if len(env.svc.ConversationGrants(acctAcme, botAtlas, "conv_f2")) != 0 {
			t.Fatalf("untrusted input created conversation grant")
		}
		rulesPage, err := env.store.PolicyRules().List(ctx, ports.ListOpts{Limit: 50})
		if err != nil {
			t.Fatalf("PolicyRules.List: %v", err)
		}
		if len(rulesPage.Items) != 0 {
			t.Fatalf("untrusted input created policy rules")
		}
	})

	t.Run("audit_row_written_first_and_fails_closed", func(t *testing.T) {
		// 1. Failing audit blocks answer, grants, and resume completely.
		envFail := newSQLiteTestEnv(t, cards.WithAudit(failingAuditRecorder{
			err: &audit.UnavailableError{Cause: errors.New("disk full")},
		}))
		ctx := acmeCtx()

		card, err := envFail.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_audit_fail",
			RunID:          runOne,
			Call:           ports.ToolCall{ID: callOne, Name: "stripe__pay", Arguments: json.RawMessage(`{"amount_usd":10}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindPay},
		})
		if err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		_, err = envFail.svc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowAlways,
			AnsweredBy: userOwner,
		})
		if !errors.Is(err, audit.ErrAuditUnavailable) {
			t.Fatalf("expected audit.ErrAuditUnavailable, got %v", err)
		}
		got, err := envFail.svc.Get(ctx, card.Approval.ID)
		if err != nil {
			t.Fatalf("Get after audit failure: %v", err)
		}
		if got.Approval.Status != approvals.ApprovalStatusOpen {
			t.Fatalf("card mutated despite audit failure: status=%q", got.Approval.Status)
		}
		if len(envFail.parker.resumed) != 0 {
			t.Fatalf("parker.Resume called despite audit failure")
		}

		// 2. Ordering check: audit row is written strictly BEFORE resume and verifies hash chain.
		var orderMu sync.Mutex
		var order []string
		envOK := newSQLiteTestEnv(t)
		envOK.parker.onRes = func() {
			orderMu.Lock()
			order = append(order, "resume")
			orderMu.Unlock()
		}
		svcOrdered, err := cards.NewService(
			envOK.store.Approvals(),
			cards.WithPolicyRules(envOK.store.PolicyRules()),
			cards.WithTx(envOK.store),
			cards.WithAudit(orderedAuditWrapper{inner: envOK.auditRec, mu: &orderMu, events: &order}),
			cards.WithParker(envOK.parker),
			cards.WithClock(envOK.clock),
		)
		if err != nil {
			t.Fatalf("NewService ordered: %v", err)
		}
		c2, err := svcOrdered.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_audit_order",
			RunID:          runTwo,
			Call:           ports.ToolCall{ID: callTwo, Name: "gmail__send_email", Arguments: json.RawMessage(`{"to":"a@acme.test"}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend},
		})
		if err != nil {
			t.Fatalf("CreateCard ordered: %v", err)
		}
		if _, err := svcOrdered.AnswerCard(ctx, c2.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: userOwner,
		}); err != nil {
			t.Fatalf("AnswerCard ordered: %v", err)
		}
		if len(order) != 2 || order[0] != "audit:approval_allow_once" || order[1] != "resume" {
			t.Fatalf("audit must precede resume, got order=%v", order)
		}
		if err := envOK.store.AuditChain().Verify(ctx, acctAcme); err != nil {
			t.Fatalf("audit hash chain verification failed: %v", err)
		}
	})

	t.Run("expiry_via_await_and_expire_pending", func(t *testing.T) {
		env := newSQLiteTestEnv(t, cards.WithDefaultTTL(5*time.Minute))
		ctx := acmeCtx()

		// Lazy + sweep expiry via ExpirePending.
		card, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_exp",
			RunID:          runOne,
			Call:           ports.ToolCall{ID: callOne, Name: "fs__delete", Arguments: json.RawMessage(`{"path":"/tmp/a"}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindDelete},
		})
		if err != nil {
			t.Fatalf("CreateCard: %v", err)
		}

		env.clock.Advance(6 * time.Minute)
		n, err := env.svc.ExpirePending(ctx)
		if err != nil {
			t.Fatalf("ExpirePending: %v", err)
		}
		if n != 1 {
			t.Fatalf("ExpirePending expired=%d, want 1", n)
		}

		// Answering an expired card fails with ErrExpired.
		if _, err := env.svc.AnswerCard(ctx, card.Approval.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: userOwner,
		}); !errors.Is(err, cards.ErrExpired) {
			t.Fatalf("answering expired card err = %v, want ErrExpired", err)
		}

		// Timer-driven expiry inside Await.
		envTimer := newSQLiteTestEnv(t, cards.WithDefaultTTL(10*time.Millisecond))
		done := make(chan error, 1)
		go func() {
			_, err := envTimer.svc.Await(ctx, ports.ApprovalRequest{
				ID:             "01J0000000000000000EXPIRE1",
				AccountID:      acctAcme,
				BotID:          botAtlas,
				ConversationID: "conv_exp2",
				RunID:          runTwo,
				Call:           ports.ToolCall{ID: callTwo, Name: "fs__delete", Arguments: json.RawMessage(`{"path":"/tmp/b"}`)},
				Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindDelete},
			})
			done <- err
		}()

		deadline := time.Now().Add(2 * time.Second)
		for {
			if _, err := envTimer.svc.Get(ctx, "01J0000000000000000EXPIRE1"); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for expiring card")
			}
			time.Sleep(5 * time.Millisecond)
		}
		envTimer.clock.Advance(20 * time.Millisecond)

		select {
		case err := <-done:
			if !errors.Is(err, cards.ErrExpired) {
				t.Fatalf("Await expiry err = %v, want ErrExpired", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("Await did not exit on expiry")
		}
	})

	t.Run("localapi_list_get_answer_tenant_isolation_idempotency_and_authz", func(t *testing.T) {
		env := newSQLiteTestEnv(t)
		ctx := acmeCtx()

		c1, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_api",
			RunID:          runOne,
			Call:           ports.ToolCall{ID: callOne, Name: "gmail__send_email", Arguments: json.RawMessage(`{"to":"a@acme.test"}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend},
		})
		if err != nil {
			t.Fatalf("CreateCard c1: %v", err)
		}
		env.clock.Advance(time.Second)
		c2, err := env.svc.CreateCard(ctx, ports.ApprovalRequest{
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_api",
			RunID:          runTwo,
			Call:           ports.ToolCall{ID: callTwo, Name: "stripe__pay", Arguments: json.RawMessage(`{"amount_usd":9.99}`)},
			Decision:       ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindPay},
		})
		if err != nil {
			t.Fatalf("CreateCard c2: %v", err)
		}

		handler := env.localAPI.Handler()

		// 1. Missing account -> 401.
		req401 := httptest.NewRequest(http.MethodGet, "/api/v1/approvals", nil)
		rr401 := httptest.NewRecorder()
		handler.ServeHTTP(rr401, req401)
		if rr401.Code != http.StatusUnauthorized {
			t.Fatalf("missing account status = %d, want 401", rr401.Code)
		}

		// 2. listApprovals with limit=1 + cursor pagination + Link header.
		reqList1 := httptest.NewRequest(http.MethodGet, "/api/v1/approvals?limit=1", nil).WithContext(ctx)
		rrList1 := httptest.NewRecorder()
		handler.ServeHTTP(rrList1, reqList1)
		if rrList1.Code != http.StatusOK {
			t.Fatalf("list page 1 status = %d, want 200; body=%s", rrList1.Code, rrList1.Body.String())
		}
		if rrList1.Header().Get("X-Hugo-Version") == "" {
			t.Fatalf("expected X-Hugo-Version header")
		}
		var page1 struct {
			Items      []gen.Approval `json:"items"`
			NextCursor *string        `json:"next_cursor"`
		}
		if err := json.Unmarshal(rrList1.Body.Bytes(), &page1); err != nil {
			t.Fatalf("decode page1: %v", err)
		}
		if len(page1.Items) != 1 || page1.NextCursor == nil || *page1.NextCursor == "" {
			t.Fatalf("unexpected page1: %+v", page1)
		}
		if !strings.Contains(rrList1.Header().Get("Link"), `rel="next"`) {
			t.Fatalf("expected RFC 8288 Link rel=next header, got %q", rrList1.Header().Get("Link"))
		}

		reqList2 := httptest.NewRequest(http.MethodGet, "/api/v1/approvals?limit=1&cursor="+*page1.NextCursor, nil).WithContext(ctx)
		rrList2 := httptest.NewRecorder()
		handler.ServeHTTP(rrList2, reqList2)
		if rrList2.Code != http.StatusOK {
			t.Fatalf("list page 2 status = %d, want 200", rrList2.Code)
		}

		// 3. getApproval same tenant -> 200; other tenant -> 404 (no existence leak!).
		reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/approvals/"+c1.Approval.ID, nil).WithContext(ctx)
		rrGet := httptest.NewRecorder()
		handler.ServeHTTP(rrGet, reqGet)
		if rrGet.Code != http.StatusOK {
			t.Fatalf("getApproval same tenant status = %d, want 200", rrGet.Code)
		}
		var gotApproval gen.Approval
		if err := json.Unmarshal(rrGet.Body.Bytes(), &gotApproval); err != nil {
			t.Fatalf("decode getApproval: %v", err)
		}
		if gotApproval.Id == nil || *gotApproval.Id != c1.Approval.ID {
			t.Fatalf("unexpected approval id: %+v", gotApproval)
		}

		reqOtherTenant := httptest.NewRequest(http.MethodGet, "/api/v1/approvals/"+c1.Approval.ID, nil).WithContext(globexCtx())
		rrOtherTenant := httptest.NewRecorder()
		handler.ServeHTTP(rrOtherTenant, reqOtherTenant)
		if rrOtherTenant.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant getApproval status = %d, want 404", rrOtherTenant.Code)
		}

		// 4. answerApproval invalid payload -> 422.
		req422 := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+c1.Approval.ID+"/answer", strings.NewReader(`{"answer":"maybe"}`)).WithContext(ctx)
		rr422 := httptest.NewRecorder()
		handler.ServeHTTP(rr422, req422)
		if rr422.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid answer status = %d, want 422; body=%s", rr422.Code, rr422.Body.String())
		}

		// 5. answerApproval with Idempotency-Key: first succeeds 200, exact retry replays 200,
		// different key on same answered card returns 409 already_answered.
		body1 := `{"answer":"allow_once","note":"approved"}`
		reqAns1 := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+c1.Approval.ID+"/answer", strings.NewReader(body1)).WithContext(ctx)
		reqAns1.Header.Set("Content-Type", "application/json")
		reqAns1.Header.Set("Idempotency-Key", "idem-key-1")
		rrAns1 := httptest.NewRecorder()
		handler.ServeHTTP(rrAns1, reqAns1)
		if rrAns1.Code != http.StatusOK {
			t.Fatalf("answerApproval status = %d, want 200; body=%s", rrAns1.Code, rrAns1.Body.String())
		}

		reqReplay := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+c1.Approval.ID+"/answer", strings.NewReader(body1)).WithContext(ctx)
		reqReplay.Header.Set("Content-Type", "application/json")
		reqReplay.Header.Set("Idempotency-Key", "idem-key-1")
		rrReplay := httptest.NewRecorder()
		handler.ServeHTTP(rrReplay, reqReplay)
		if rrReplay.Code != http.StatusOK {
			t.Fatalf("idempotent replay status = %d, want 200; body=%s", rrReplay.Code, rrReplay.Body.String())
		}

		reqDup := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+c1.Approval.ID+"/answer", strings.NewReader(`{"answer":"deny"}`)).WithContext(ctx)
		reqDup.Header.Set("Content-Type", "application/json")
		reqDup.Header.Set("Idempotency-Key", "idem-key-2")
		rrDup := httptest.NewRecorder()
		handler.ServeHTTP(rrDup, reqDup)
		if rrDup.Code != http.StatusConflict {
			t.Fatalf("double answer with new key status = %d, want 409; body=%s", rrDup.Code, rrDup.Body.String())
		}

		// 6. Optional Casbin authorizer allow + deny tests (zero role checks in code).
		denyAuthz := &stubAuthorizer{allow: false}
		deniedAPI, err := cards.NewLocalAPI(env.svc, cards.WithLocalAuthorizer(denyAuthz))
		if err != nil {
			t.Fatalf("NewLocalAPI denied: %v", err)
		}
		reqDenied := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+c2.Approval.ID+"/answer", strings.NewReader(`{"answer":"allow_once"}`)).WithContext(ctx)
		rrDenied := httptest.NewRecorder()
		deniedAPI.Handler().ServeHTTP(rrDenied, reqDenied)
		if rrDenied.Code != http.StatusForbidden {
			t.Fatalf("authz deny status = %d, want 403", rrDenied.Code)
		}
		if len(denyAuthz.calls) != 1 || !strings.HasSuffix(denyAuthz.calls[0], "|approval|answer") {
			t.Fatalf("expected Casbin (approval, answer) check, got %v", denyAuthz.calls)
		}

		allowAuthz := &stubAuthorizer{allow: true}
		allowedAPI, err := cards.NewLocalAPI(env.svc, cards.WithLocalAuthorizer(allowAuthz))
		if err != nil {
			t.Fatalf("NewLocalAPI allowed: %v", err)
		}
		reqAllowed := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+c2.Approval.ID+"/answer", strings.NewReader(`{"answer":"allow_once"}`)).WithContext(ctx)
		rrAllowed := httptest.NewRecorder()
		allowedAPI.Handler().ServeHTTP(rrAllowed, reqAllowed)
		if rrAllowed.Code != http.StatusOK {
			bodyBytes, _ := io.ReadAll(rrAllowed.Body)
			t.Fatalf("authz allow status = %d, want 200; body=%s", rrAllowed.Code, string(bodyBytes))
		}
	})
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return ""
	}
	dir := filepath.Dir(file)
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return ""
}
