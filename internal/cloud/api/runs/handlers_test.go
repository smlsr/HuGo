package runs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	meterfake "github.com/hugo-ai/hugo/internal/billing/meter/fake"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	runsapi "github.com/hugo-ai/hugo/internal/cloud/api/runs"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	modelselectfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000009"

	acmeBotID         = "01J00000000000000000000021"
	acmeDeviceID      = "01J00000000000000000000031"
	acmeConvID        = "01J00000000000000000000041"
	acmeRunDoneID     = "01J00000000000000000000051"
	acmeRunActiveID   = "01J00000000000000000000052"
	acmeRunCanceledID = "01J00000000000000000000053"
	acmeRunChildID    = "01J00000000000000000000054"
	acmeSelectionID   = "01J00000000000000000000061"
	acmeProfileID     = "01J00000000000000000000062"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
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

type fakeForwarder struct {
	mu       sync.Mutex
	fn       func(w http.ResponseWriter, r *http.Request, deviceID string) error
	calls    []string
	lastBody []byte
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	f.calls = append(f.calls, deviceID)
	fn := f.fn
	if r != nil && r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		f.lastBody = raw
		r.Body = io.NopCloser(bytes.NewReader(raw))
	}
	f.mu.Unlock()
	if fn != nil {
		return fn(w, r, deviceID)
	}
	return ports.ErrBotOffline
}

type fakeCommands struct {
	mu       sync.Mutex
	enqueued []ports.Command
	nextSeq  int64
	err      error
}

func (c *fakeCommands) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return ports.Command{}, c.err
	}
	c.nextSeq++
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      c.nextSeq,
		AccountID: acctID,
		Type:      cmdType,
		Payload:   append(json.RawMessage(nil), payload...),
		Status:    ports.CommandStatusPending,
		CreatedAt: time.Now().UTC(),
	}
	c.enqueued = append(c.enqueued, cmd)
	return cmd, nil
}

type fakeAppliers struct {
	mu       sync.Mutex
	handlers map[string]ports.CommandApplier
}

func (a *fakeAppliers) Register(cmdType string, applier ports.CommandApplier) error {
	if strings.TrimSpace(cmdType) == "" || applier == nil {
		return ports.ErrInvalidInput
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.handlers == nil {
		a.handlers = make(map[string]ports.CommandApplier)
	}
	if _, exists := a.handlers[cmdType]; exists {
		return ports.ErrConflict
	}
	a.handlers[cmdType] = applier
	return nil
}

type fakeCanceller struct {
	mu      sync.Mutex
	calls   []string
	reasons []string
	err     error
}

func (c *fakeCanceller) CancelRun(_ context.Context, runID string, reason string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, runID)
	c.reasons = append(c.reasons, reason)
	return c.err
}

type fakeBus struct {
	mu     sync.Mutex
	topics []string
	bodies [][]byte
}

func (b *fakeBus) Publish(_ context.Context, topic string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.topics = append(b.topics, topic)
	b.bodies = append(b.bodies, append([]byte(nil), payload...))
	return nil
}

func (b *fakeBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return nil, errors.New("not implemented")
}

type testStack struct {
	coreStore     *corestore.Store
	botsStore     *bots.Store
	devicesStore  *devices.Store
	enforcer      *enforcer.Enforcer
	authMW        *enforcer.Middleware
	forwarder     *fakeForwarder
	commands      *fakeCommands
	usageMeter    *meterfake.MemoryMeter
	receipts      *modelselectfake.SelectionReceiptRepo
	idemRepo      *corefakes.MemoryRepo[httpx.IdempotencyRecord]
	router        chi.Router
	openapiRouter routers.Router
	openapiSpec   *openapi3.T
	logBuf        *syncBuffer
	logger        *slog.Logger
	clock         *corefakes.FakeClock
}

func setupTestStack(t *testing.T) *testStack {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "api_runs_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	coreSt, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })
	if err := coreSt.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := coreSt.DB().DB()
	if err != nil {
		t.Fatalf("coreSt.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := coreSt.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	for _, u := range []struct {
		id    string
		email string
		name  string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeAdminID, "admin@acme.test", "Admin Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
	} {
		dn := u.name
		if err := coreSt.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &dn,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	if _, err := authzload.NewLoader(coreSt, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default casbin policy: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     coreSt.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, grant := range []struct {
		userID string
		role   string
		acctID string
	}{
		{acmeOwnerID, "owner", acmeAccountID},
		{acmeAdminID, "admin", acmeAccountID},
		{acmeMemberID, "member", acmeAccountID},
		{acmeViewerID, "viewer", acmeAccountID},
		{acmeApproverID, "approver", acmeAccountID},
		{globexOwnerID, "owner", globexAccountID},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(grant.userID), "role:"+grant.role, enforcer.DomainForAccount(grant.acctID)); err != nil {
			t.Fatalf("grant %s %s: %v", grant.userID, grant.role, err)
		}
	}

	botsSt, err := bots.New(coreSt.DB(), bots.DialectSQLite, bots.WithClock(clk), bots.WithLogger(logger))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	devicesSt, err := devices.NewStore(coreSt.DB(), devices.DialectSQLite, devices.WithClock(clk), devices.WithLogger(logger))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	// Seed Acme bot, conversation, device, lease, runs, and synced device events.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := botsSt.Bots().Put(acmeCtx, bots.Bot{
		ID:           acmeBotID,
		AccountID:    acmeAccountID,
		Name:         "Atlas",
		Instructions: "Helpful ops bot",
		Models:       bots.JSON(`{}`),
		Placement:    "host",
		ApprovalMode: "auto",
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	convBotID := acmeBotID
	convTitle := "Run Test Thread"
	if err := botsSt.Conversations().Put(acmeCtx, bots.Conversation{
		ID:        acmeConvID,
		AccountID: acmeAccountID,
		BotID:     &convBotID,
		Kind:      "dm",
		Title:     &convTitle,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed conversation: %v", err)
	}
	if err := devicesSt.Devices.Put(acmeCtx, devices.Device{
		ID:        acmeDeviceID,
		AccountID: acmeAccountID,
		Name:      "atlas-host",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: []byte("ed25519-test-public-key-32-bytes"),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	if err := devicesSt.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID:     acmeBotID,
		AccountID: acmeAccountID,
		DeviceID:  acmeDeviceID,
		Fence:     1,
		ExpiresAt: now.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("seed bot lease: %v", err)
	}

	doneEnd := now.Add(4 * time.Second)
	usageJSON := bots.JSON(`{"selection_id":"` + acmeSelectionID + `"}`)
	for _, r := range []bots.Run{
		{
			ID:             acmeRunDoneID,
			AccountID:      acmeAccountID,
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			Origin:         "user",
			Status:         "done",
			Fence:          1,
			Usage:          &usageJSON,
			StartedAt:      now,
			EndedAt:        &doneEnd,
		},
		{
			ID:             acmeRunActiveID,
			AccountID:      acmeAccountID,
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			Origin:         "user",
			Status:         "running",
			Fence:          1,
			StartedAt:      now.Add(10 * time.Second),
		},
		{
			ID:             acmeRunCanceledID,
			AccountID:      acmeAccountID,
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			Origin:         "user",
			Status:         "cancelled",
			Fence:          1,
			StartedAt:      now.Add(20 * time.Second),
			EndedAt:        &doneEnd,
		},
	} {
		if err := botsSt.Runs().Put(acmeCtx, r); err != nil {
			t.Fatalf("seed run %s: %v", r.ID, err)
		}
	}

	for _, ev := range []devices.DeviceEvent{
		{
			DeviceID:   acmeDeviceID,
			Seq:        1,
			AccountID:  acmeAccountID,
			Fence:      1,
			Type:       string(gen.EventTypeRunStarted),
			Payload:    devices.JSONB(`{"run_id":"` + acmeRunDoneID + `","status":"running"}`),
			ReceivedAt: now,
		},
		{
			DeviceID:   acmeDeviceID,
			Seq:        2,
			AccountID:  acmeAccountID,
			Fence:      1,
			Type:       string(gen.EventTypeRunDelta),
			Payload:    devices.JSONB(`{"run_id":"` + acmeRunDoneID + `","status":"running","kind":"text","text":"hello"}`),
			ReceivedAt: now.Add(time.Second),
		},
		{
			DeviceID:   acmeDeviceID,
			Seq:        3,
			AccountID:  acmeAccountID,
			Fence:      1,
			Type:       string(gen.EventTypeRunFinished),
			Payload:    devices.JSONB(`{"run_id":"` + acmeRunDoneID + `","status":"done"}`),
			ReceivedAt: doneEnd,
		},
	} {
		if err := devicesSt.DeviceEvents.Put(acmeCtx, ev); err != nil {
			t.Fatalf("seed device_event seq=%d: %v", ev.Seq, err)
		}
	}

	receiptsRepo := modelselectfake.NewSelectionReceiptRepo(clk)
	if err := receiptsRepo.Put(acmeCtx, modelselect.SelectionReceipt{
		SelectionID:     acmeSelectionID,
		AccountID:       acmeAccountID,
		BotID:           acmeBotID,
		ConversationID:  acmeConvID,
		RunID:           acmeRunDoneID,
		ActorUserID:     acmeOwnerID,
		ModeRequested:   modelselect.SelectionModeProfile,
		ProfileID:       acmeProfileID,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ProviderScope:   modelselect.ProviderScopeCloud,
		ReasoningEffort: modelselect.ReasoningEffortMedium,
		Complexity:      modelselect.ComplexityMedium,
		DecisionSource:  modelselect.DecisionSourceRouterFast,
		RouterLatencyMS: 38,
		CreatedAt:       now,
	}); err != nil {
		t.Fatalf("seed selection receipt: %v", err)
	}

	usageMeter := meterfake.NewMemoryMeter(
		meterfake.WithClock(clk),
		meterfake.WithDefaultMarkupBPS(2000),
		meterfake.WithPrices(
			ports.PriceEntry{
				Model:                  "google/gemini-4-neon",
				SKUKind:                ports.UsageKindLLM,
				Provider:               "google",
				UpstreamModel:          "gemini-4-neon",
				UnitKind:               ports.UsageUnitToken,
				InputPerMTokMicros:     2_000_000,
				CacheReadPerMTokMicros: 500_000,
				OutputPerMTokMicros:    6_000_000,
				ReasoningPerMTokMicros: 6_000_000,
				MarkupBPS:              2000,
				RateCardVersion:        "2026-04-01",
				EffectiveFrom:          now.Add(-24 * time.Hour),
				Enabled:                true,
			},
			ports.PriceEntry{
				Model:               "anthropic/claude-sonnet-4-6",
				SKUKind:             ports.UsageKindLLM,
				Provider:            "anthropic",
				UpstreamModel:       "claude-sonnet-4-6",
				UnitKind:            ports.UsageUnitToken,
				InputPerMTokMicros:  3_000_000,
				OutputPerMTokMicros: 15_000_000,
				MarkupBPS:           2000,
				RateCardVersion:     "2026-04-01",
				EffectiveFrom:       now.Add(-24 * time.Hour),
				Enabled:             true,
			},
		),
	)
	usageMeter.SetBalance(acmeAccountID, 10_000_000, 0)

	// Record mixed usage across main run + child sub-run (root_run_id):
	// 1. HUGO Cloud main turn
	// 2. HUGO Cloud child sub-agent run linked via root_run_id
	// 3. BYOK turn ($0 billed, non-zero estimated provider cost)
	// 4. Local ollama turn ($0 billed, $0 estimated)
	// 5. Platform-included router call ($0 billed)
	step1, step2 := 1, 2
	for _, rec := range []ports.UsageRecord{
		{
			IdempotencyKey: "run-done-turn-1",
			At:             now.Add(time.Second),
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindTurn,
			HostedBy:       ports.HostedByHugoCloud,
			Provider:       "google",
			Model:          "gemini-4-neon",
			ModelRef:       "cloud:google/gemini-4-neon",
			SKU:            "google/gemini-4-neon",
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			RunID:          acmeRunDoneID,
			RootRunID:      acmeRunDoneID,
			StepIndex:      &step1,
			SelectionID:    acmeSelectionID,
			Tokens: ports.TokenCounts{
				InputTokens:         1200,
				UncachedInputTokens: 1000,
				CacheReadTokens:     200,
				OutputTokens:        300,
				ReasoningTokens:     100,
				TotalTokens:         1600,
			},
			LatencyMS: 750,
			Outcome:   ports.UsageOutcomeOK,
		},
		{
			IdempotencyKey: "run-done-subagent-1",
			At:             now.Add(2 * time.Second),
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindSubagent,
			HostedBy:       ports.HostedByHugoCloud,
			Provider:       "google",
			Model:          "gemini-4-neon",
			ModelRef:       "cloud:google/gemini-4-neon",
			SKU:            "google/gemini-4-neon",
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			RunID:          acmeRunChildID,
			RootRunID:      acmeRunDoneID,
			StepIndex:      &step2,
			Tokens: ports.TokenCounts{
				InputTokens:         500,
				UncachedInputTokens: 500,
				OutputTokens:        200,
				TotalTokens:         700,
			},
			LatencyMS: 420,
			Outcome:   ports.UsageOutcomeOK,
		},
		{
			IdempotencyKey: "run-done-byok-1",
			At:             now.Add(2500 * time.Millisecond),
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindTurn,
			HostedBy:       ports.HostedByBYOK,
			Provider:       "anthropic",
			Model:          "claude-sonnet-4-6",
			ModelRef:       "local:anthropic/claude-sonnet-4-6",
			SKU:            "anthropic/claude-sonnet-4-6",
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			RunID:          acmeRunDoneID,
			RootRunID:      acmeRunDoneID,
			Tokens: ports.TokenCounts{
				InputTokens:         400,
				UncachedInputTokens: 400,
				OutputTokens:        100,
				TotalTokens:         500,
			},
			LatencyMS: 610,
			Outcome:   ports.UsageOutcomeOK,
		},
		{
			IdempotencyKey: "run-done-local-1",
			At:             now.Add(3 * time.Second),
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindUpkeep,
			HostedBy:       ports.HostedByLocal,
			Provider:       "ollama",
			Model:          "llama3.3",
			ModelRef:       "local:ollama/llama3.3",
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			RunID:          acmeRunDoneID,
			RootRunID:      acmeRunDoneID,
			Tokens: ports.TokenCounts{
				InputTokens:         300,
				UncachedInputTokens: 300,
				OutputTokens:        50,
				TotalTokens:         350,
			},
			LatencyMS: 210,
			Outcome:   ports.UsageOutcomeOK,
		},
		{
			IdempotencyKey: "run-done-router-1",
			At:             now.Add(500 * time.Millisecond),
			Kind:           ports.UsageKindRouter,
			CallKind:       ports.CallKindRouter,
			HostedBy:       ports.HostedByPlatformIncluded,
			Provider:       "google",
			Model:          "gemini-2.5-flash",
			ModelRef:       "cloud:google/gemini-2.5-flash",
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			RunID:          acmeRunDoneID,
			RootRunID:      acmeRunDoneID,
			SelectionID:    acmeSelectionID,
			Tokens: ports.TokenCounts{
				InputTokens:         100,
				UncachedInputTokens: 100,
				OutputTokens:        20,
				TotalTokens:         120,
			},
			LatencyMS: 38,
			Outcome:   ports.UsageOutcomeOK,
		},
	} {
		if _, err := usageMeter.Record(acmeCtx, rec); err != nil {
			t.Fatalf("record usage %s: %v", rec.IdempotencyKey, err)
		}
	}

	fwd := &fakeForwarder{}
	cmds := &fakeCommands{}
	idemRepo := corefakes.NewMemoryRepo(httpx.IdempotencyRecordID, corefakes.WithClone(httpx.CloneIdempotencyRecord))

	h, err := runsapi.New(runsapi.Config{
		Runs:              botsSt.Runs(),
		BotLeases:         devicesSt.BotLeases,
		DeviceEvents:      devicesSt.DeviceEvents,
		Commands:          cmds,
		Forwarder:         fwd,
		UsageMeter:        usageMeter,
		SelectionReceipts: receiptsRepo,
		Idempotency:       idemRepo,
		Enforcer:          enf,
		Clock:             clk,
		Logger:            logger,
	})
	if err != nil {
		t.Fatalf("runs.New: %v", err)
	}

	jwtAuth, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      coreSt,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	authMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: jwtAuth,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	gen.MountPlanned(r, runsapi.WrapServer(nil, h), gen.WithPlannedMiddlewares(authMW.Handler))

	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	oaRouter := newTestSpecRouter(spec)

	return &testStack{
		coreStore:     coreSt,
		botsStore:     botsSt,
		devicesStore:  devicesSt,
		enforcer:      enf,
		authMW:        authMW,
		forwarder:     fwd,
		commands:      cmds,
		usageMeter:    usageMeter,
		receipts:      receiptsRepo,
		idemRepo:      idemRepo,
		router:        r,
		openapiRouter: oaRouter,
		openapiSpec:   spec,
		logBuf:        logBuf,
		logger:        logger,
		clock:         clk,
	}
}

func (s *testStack) mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        time.Hour,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

func (s *testStack) doRequest(
	t *testing.T,
	method string,
	path string,
	token string,
	body string,
	headers map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "http://example.test"+path, bodyReader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func (s *testStack) validateAgainstOpenAPI(t *testing.T, method, path, reqBody string, reqHeaders map[string]string, rec *httptest.ResponseRecorder) {
	t.Helper()
	var bodyReader io.Reader
	if reqBody != "" {
		bodyReader = strings.NewReader(reqBody)
	}
	req := httptest.NewRequest(method, "http://example.test"+path, bodyReader)
	if reqBody != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range reqHeaders {
		req.Header.Set(k, v)
	}
	route, pathParams, err := s.openapiRouter.FindRoute(req)
	if err != nil {
		t.Fatalf("FindRoute(%s %s): %v", method, path, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 rec.Code,
		Header:                 rec.Header().Clone(),
		Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		t.Fatalf("OpenAPI response validation failed for %s %s (status %d): %v\nbody: %s",
			method, path, rec.Code, err, rec.Body.String())
	}
}

type testSpecRouteEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type testSpecRouter struct {
	doc       *openapi3.T
	mux       chi.Router
	byPattern map[string]testSpecRouteEntry
}

func newTestSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]testSpecRouteEntry)
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for pathTemplate, pathItem := range doc.Paths.Map() {
		if pathItem == nil {
			continue
		}
		for method, op := range pathItem.Operations() {
			if op == nil {
				continue
			}
			m := strings.ToUpper(method)
			mux.Method(m, pathTemplate, noop)
			byPattern[m+" "+pathTemplate] = testSpecRouteEntry{
				pathTemplate: pathTemplate,
				pathItem:     pathItem,
				method:       m,
				operation:    op,
			}
		}
	}
	return &testSpecRouter{doc: doc, mux: mux, byPattern: byPattern}
}

func (r *testSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	method := strings.ToUpper(req.Method)
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	entry, ok := r.byPattern[method+" "+rctx.RoutePattern()]
	if !ok {
		return nil, nil, routers.ErrPathNotFound
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		if i < len(rctx.URLParams.Values) {
			params[k] = rctx.URLParams.Values[i]
		}
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.operation,
	}, params, nil
}

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) httpx.Problem {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("expected Content-Type %s, got %q (body=%s)", httpx.ContentTypeProblemJSON, ct, rec.Body.String())
	}
	var p httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("decode Problem: %v (body=%s)", err, rec.Body.String())
	}
	return p
}

// TestAC1_AllowedPersonasMatchOpenAPIContract verifies AC-1:
// Given seeded org acme, each runs operation called as an allowed persona
// returns status, headers, and body matching api/openapi/hugo.v1.yaml across
// online forward, offline queue (202), offline terminal replay, and usage receipt.
func TestAC1_AllowedPersonasMatchOpenAPIContract(t *testing.T) {
	s := setupTestStack(t)
	ownerTok := s.mintToken(t, "owner@acme.test", "acme")
	memberTok := s.mintToken(t, "member@acme.test", "acme")
	viewerTok := s.mintToken(t, "viewer@acme.test", "acme")

	// 1. getRun (served from Cloud copy even while bot is offline)
	rec := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID, viewerTok, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getRun status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if gotVer := rec.Header().Get("X-Hugo-Version"); gotVer != buildinfo.FullVersion() {
		t.Fatalf("X-Hugo-Version = %q, want %q", gotVer, buildinfo.FullVersion())
	}
	s.validateAgainstOpenAPI(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID, "", nil, rec)

	var runDTO gen.Run
	if err := json.Unmarshal(rec.Body.Bytes(), &runDTO); err != nil {
		t.Fatalf("decode Run: %v", err)
	}
	if runDTO.Id == nil || *runDTO.Id != acmeRunDoneID || runDTO.Status == nil || *runDTO.Status != "done" {
		t.Fatalf("unexpected getRun payload: %+v", runDTO)
	}

	// 2. cancelRun: offline bot enqueues durable run.cancel command and returns 202 Accepted
	cancelBody := `{"reason":"cancelled_by_user"}`
	idemHeaders := map[string]string{"Idempotency-Key": "cancel-offline-key-1"}
	rec = s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunActiveID+"/cancel", memberTok, cancelBody, idemHeaders)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("offline cancelRun status = %d, want 202; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(runsapi.HeaderQueued) != "true" {
		t.Fatalf("expected %s=true, got %q", runsapi.HeaderQueued, rec.Header().Get(runsapi.HeaderQueued))
	}
	if rec.Header().Get(runsapi.HeaderCommandID) != acmeDeviceID+":1" {
		t.Fatalf("expected %s=%s:1, got %q", runsapi.HeaderCommandID, acmeDeviceID, rec.Header().Get(runsapi.HeaderCommandID))
	}
	s.validateAgainstOpenAPI(t, http.MethodPost, "/api/v1/runs/"+acmeRunActiveID+"/cancel", cancelBody, idemHeaders, rec)

	// Replaying same Idempotency-Key returns cached 202 without enqueueing a second command.
	recReplay := s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunActiveID+"/cancel", memberTok, cancelBody, idemHeaders)
	if recReplay.Code != http.StatusAccepted {
		t.Fatalf("replayed cancelRun status = %d, want 202", recReplay.Code)
	}
	if len(s.commands.enqueued) != 1 {
		t.Fatalf("expected exactly 1 enqueued command after idempotent replay, got %d", len(s.commands.enqueued))
	}

	// Same Idempotency-Key with a different body returns 409 idempotency_key_reuse.
	recConflictKey := s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunActiveID+"/cancel", memberTok, `{"reason":"different"}`, idemHeaders)
	if recConflictKey.Code != http.StatusConflict {
		t.Fatalf("idempotency conflict status = %d, want 409; body=%s", recConflictKey.Code, recConflictKey.Body.String())
	}
	if p := decodeProblem(t, recConflictKey); p.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("expected code %s, got %q", httpx.CodeIdempotencyKeyReuse, p.Code)
	}

	// 3. cancelRun: online bot forwards live through Forwarder and returns 200 OK
	s.forwarder.fn = func(w http.ResponseWriter, r *http.Request, deviceID string) error {
		if deviceID != acmeDeviceID {
			t.Errorf("forwarded deviceID = %q, want %q", deviceID, acmeDeviceID)
		}
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "online_stop") {
			t.Errorf("expected forwarded body to preserve reason, got %q", string(raw))
		}
		ver := buildinfo.FullVersion()
		st := "cancelled"
		id := acmeRunActiveID
		botID := acmeBotID
		convID := acmeConvID
		return (gen.CancelRun200JSONResponse{
			Body: gen.Run{Id: &id, BotId: &botID, ConversationId: &convID, Status: &st},
			Headers: gen.CancelRun200ResponseHeaders{
				XHugoVersion: &ver,
			},
		}).VisitCancelRunResponse(w)
	}
	recOnline := s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunActiveID+"/cancel", ownerTok, `{"reason":"online_stop"}`, nil)
	if recOnline.Code != http.StatusOK {
		t.Fatalf("online cancelRun status = %d, want 200; body=%s", recOnline.Code, recOnline.Body.String())
	}
	s.validateAgainstOpenAPI(t, http.MethodPost, "/api/v1/runs/"+acmeRunActiveID+"/cancel", `{"reason":"online_stop"}`, nil, recOnline)
	s.forwarder.fn = nil

	// 4. cancelRun: already-cancelled is idempotent 200; done is 409 conflict
	recAlready := s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunCanceledID+"/cancel", ownerTok, `{}`, nil)
	if recAlready.Code != http.StatusOK {
		t.Fatalf("already-cancelled status = %d, want 200; body=%s", recAlready.Code, recAlready.Body.String())
	}
	s.validateAgainstOpenAPI(t, http.MethodPost, "/api/v1/runs/"+acmeRunCanceledID+"/cancel", `{}`, nil, recAlready)

	recTerminal := s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunDoneID+"/cancel", ownerTok, `{}`, nil)
	if recTerminal.Code != http.StatusConflict {
		t.Fatalf("done cancelRun status = %d, want 409; body=%s", recTerminal.Code, recTerminal.Body.String())
	}
	s.validateAgainstOpenAPI(t, http.MethodPost, "/api/v1/runs/"+acmeRunDoneID+"/cancel", `{}`, nil, recTerminal)

	// 5. streamRunEvents: terminal run replays SSE from Cloud copy while bot is offline
	recSSE := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/events", ownerTok, "", map[string]string{
		"Accept": "text/event-stream",
	})
	if recSSE.Code != http.StatusOK {
		t.Fatalf("streamRunEvents SSE status = %d, want 200; body=%s", recSSE.Code, recSSE.Body.String())
	}
	if ct := recSSE.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}
	bodySSE := recSSE.Body.String()
	for _, want := range []string{"event: run.metadata", "id: 1\nevent: run.started", "id: 2\nevent: run.delta", "id: 3\nevent: run.finished"} {
		if !strings.Contains(bodySSE, want) {
			t.Fatalf("SSE output missing %q:\n%s", want, bodySSE)
		}
	}

	// Resume via Last-Event-ID skips seq <= 1 and omits initial metadata frame.
	recResume := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/events", ownerTok, "", map[string]string{
		"Accept":        "text/event-stream",
		"Last-Event-ID": "1",
	})
	if recResume.Code != http.StatusOK {
		t.Fatalf("streamRunEvents resume status = %d, want 200", recResume.Code)
	}
	if strings.Contains(recResume.Body.String(), "id: 1\n") || !strings.Contains(recResume.Body.String(), "id: 2\n") {
		t.Fatalf("unexpected resumed SSE body:\n%s", recResume.Body.String())
	}

	// JSON Accept returns OpenAPI-valid Run snapshot.
	recJSON := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/events", ownerTok, "", map[string]string{
		"Accept": "application/json",
	})
	if recJSON.Code != http.StatusOK {
		t.Fatalf("streamRunEvents JSON status = %d, want 200", recJSON.Code)
	}
	s.validateAgainstOpenAPI(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/events", "", map[string]string{"Accept": "application/json"}, recJSON)

	// Active run when bot is offline returns 503 bot_offline.
	recOfflineStream := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunActiveID+"/events", ownerTok, "", nil)
	if recOfflineStream.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline active streamRunEvents status = %d, want 503; body=%s", recOfflineStream.Code, recOfflineStream.Body.String())
	}
	if p := decodeProblem(t, recOfflineStream); p.Code != httpx.CodeBotOffline {
		t.Fatalf("expected code %s, got %q", httpx.CodeBotOffline, p.Code)
	}
	s.validateAgainstOpenAPI(t, http.MethodGet, "/api/v1/runs/"+acmeRunActiveID+"/events", "", nil, recOfflineStream)

	// Active run when bot is online forwards live SSE stream through Forwarder.
	s.forwarder.fn = func(w http.ResponseWriter, _ *http.Request, deviceID string) error {
		if deviceID != acmeDeviceID {
			t.Errorf("forwarded stream deviceID = %q, want %q", deviceID, acmeDeviceID)
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("X-Hugo-Version", buildinfo.FullVersion())
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "id: 10\nevent: run.delta\ndata: {\"run_id\":\""+acmeRunActiveID+"\",\"kind\":\"text\",\"text\":\"live\"}\n\n")
		return nil
	}
	recOnlineStream := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunActiveID+"/events", ownerTok, "", map[string]string{
		"Accept": "text/event-stream",
	})
	if recOnlineStream.Code != http.StatusOK || !strings.Contains(recOnlineStream.Body.String(), `"text":"live"`) {
		t.Fatalf("online active streamRunEvents status=%d body=%s", recOnlineStream.Code, recOnlineStream.Body.String())
	}
	s.forwarder.fn = nil

	// 6. getRunUsage (CR-012) matches OpenAPI RunUsageReceipt schema
	recUsage := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/usage", viewerTok, "", nil)
	if recUsage.Code != http.StatusOK {
		t.Fatalf("getRunUsage status = %d, want 200; body=%s", recUsage.Code, recUsage.Body.String())
	}
	s.validateAgainstOpenAPI(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/usage", "", nil, recUsage)
}

// TestAC2_InvalidWriteBodyReturns422ProblemWithPointer verifies AC-2:
// Given an invalid body on cancelRun (or invalid stream parameters), the
// response is 422 application/problem+json with an exact JSON pointer to the
// offending field.
func TestAC2_InvalidWriteBodyReturns422ProblemWithPointer(t *testing.T) {
	s := setupTestStack(t)
	ownerTok := s.mintToken(t, "owner@acme.test", "acme")

	cases := []struct {
		name        string
		method      string
		path        string
		body        string
		headers     map[string]string
		wantStatus  int
		wantCode    string
		wantPointer string
	}{
		{
			name:        "non-string reason",
			method:      http.MethodPost,
			path:        "/api/v1/runs/" + acmeRunActiveID + "/cancel",
			body:        `{"reason": 12345}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/reason",
		},
		{
			name:        "reason exceeds 500 chars",
			method:      http.MethodPost,
			path:        "/api/v1/runs/" + acmeRunActiveID + "/cancel",
			body:        `{"reason":"` + strings.Repeat("a", 501) + `"}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/reason",
		},
		{
			name:        "non-boolean force",
			method:      http.MethodPost,
			path:        "/api/v1/runs/" + acmeRunActiveID + "/cancel",
			body:        `{"force":"yes"}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/force",
		},
		{
			name:        "array root instead of JSON object",
			method:      http.MethodPost,
			path:        "/api/v1/runs/" + acmeRunActiveID + "/cancel",
			body:        `["bad"]`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/",
		},
		{
			name:       "malformed JSON",
			method:     http.MethodPost,
			path:       "/api/v1/runs/" + acmeRunActiveID + "/cancel",
			body:       `{"reason":`,
			wantStatus: http.StatusBadRequest,
			wantCode:   httpx.CodeInvalidRequest,
		},
		{
			name:        "negative cursor on streamRunEvents",
			method:      http.MethodGet,
			path:        "/api/v1/runs/" + acmeRunDoneID + "/events?cursor=-5",
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/query/cursor",
		},
		{
			name:        "non-numeric Last-Event-ID on streamRunEvents",
			method:      http.MethodGet,
			path:        "/api/v1/runs/" + acmeRunDoneID + "/events",
			headers:     map[string]string{"Last-Event-ID": "not-a-seq"},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/header/Last-Event-ID",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := s.doRequest(t, tc.method, tc.path, ownerTok, tc.body, tc.headers)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			p := decodeProblem(t, rec)
			if p.Code != tc.wantCode {
				t.Fatalf("problem.code = %q, want %q", p.Code, tc.wantCode)
			}
			if tc.wantPointer != "" && p.Pointer != tc.wantPointer {
				t.Fatalf("problem.pointer = %q, want %q", p.Pointer, tc.wantPointer)
			}
			s.validateAgainstOpenAPI(t, tc.method, tc.path, tc.body, tc.headers, rec)
		})
	}
}

// TestAC3_OpenAPISpecMarksRunsImplementedAndValid verifies AC-3:
// getRun, cancelRun, streamRunEvents, and getRunUsage are marked x-status:
// implemented with x-ticket: API-RUNS and exact x-authz declarations in both
// the OpenAPI document and generated authz table.
func TestAC3_OpenAPISpecMarksRunsImplementedAndValid(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}

	expected := []struct {
		method string
		path   string
		opID   string
		obj    string
		act    string
	}{
		{http.MethodGet, "/api/v1/runs/{runId}", "getRun", "run", "read"},
		{http.MethodPost, "/api/v1/runs/{runId}/cancel", "cancelRun", "run", "write"},
		{http.MethodGet, "/api/v1/runs/{runId}/events", "streamRunEvents", "run", "read"},
		{http.MethodGet, "/api/v1/runs/{runId}/usage", "getRunUsage", "run", "read"},
	}

	for _, want := range expected {
		pi := spec.Paths.Find(want.path)
		if pi == nil {
			t.Fatalf("path %s missing from OpenAPI spec", want.path)
		}
		op := pi.GetOperation(want.method)
		if op == nil {
			t.Fatalf("operation %s %s missing from OpenAPI spec", want.method, want.path)
		}
		if !strings.EqualFold(op.OperationID, want.opID) {
			t.Fatalf("%s %s operationId = %q, want %q", want.method, want.path, op.OperationID, want.opID)
		}
		if got, _ := op.Extensions["x-status"].(string); got != "implemented" {
			t.Fatalf("%s x-status = %q, want implemented", want.opID, got)
		}
		if got, _ := op.Extensions["x-ticket"].(string); got != "API-RUNS" {
			t.Fatalf("%s x-ticket = %q, want API-RUNS", want.opID, got)
		}

		entry, ok := gen.OperationAuthzTable[want.opID]
		if !ok {
			t.Fatalf("%s missing from gen.OperationAuthzTable", want.opID)
		}
		if entry.Obj != want.obj || entry.Act != want.act {
			t.Fatalf("%s authz = %+v, want obj=%s act=%s", want.opID, entry, want.obj, want.act)
		}
	}
}

// TestAC4_CasbinAllowsSeededAcmeOwnerReadAndWrite verifies AC-4:
// Seeded owner@acme.test (and allowed roles from policy.csv) pass the Casbin
// enforcer for run:read and run:write and receive 2xx responses.
func TestAC4_CasbinAllowsSeededAcmeOwnerReadAndWrite(t *testing.T) {
	s := setupTestStack(t)

	for _, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "viewer@acme.test"} {
		tok := s.mintToken(t, email, "acme")
		for _, path := range []string{
			"/api/v1/runs/" + acmeRunDoneID,
			"/api/v1/runs/" + acmeRunDoneID + "/events",
			"/api/v1/runs/" + acmeRunDoneID + "/usage",
		} {
			rec := s.doRequest(t, http.MethodGet, path, tok, "", nil)
			if rec.Code < 200 || rec.Code >= 300 {
				t.Fatalf("%s GET %s status = %d, want 2xx; body=%s", email, path, rec.Code, rec.Body.String())
			}
		}
	}

	for _, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test"} {
		tok := s.mintToken(t, email, "acme")
		rec := s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunCanceledID+"/cancel", tok, `{"reason":"owner_test"}`, nil)
		if rec.Code < 200 || rec.Code >= 300 {
			t.Fatalf("%s POST cancel status = %d, want 2xx; body=%s", email, rec.Code, rec.Body.String())
		}
	}
}

// TestAC5_CasbinDeniesApprover403AndCrossTenant404 verifies AC-5:
// approver@acme.test receives 403 forbidden on run:read and run:write;
// viewer@acme.test receives 403 forbidden on run:write;
// owner@globex.test addressing an acme run receives 404 not_found with zero
// existence leak and zero email/token disclosure in structured logs.
func TestAC5_CasbinDeniesApprover403AndCrossTenant404(t *testing.T) {
	s := setupTestStack(t)
	approverTok := s.mintToken(t, "approver@acme.test", "acme")
	viewerTok := s.mintToken(t, "viewer@acme.test", "acme")
	globexTok := s.mintToken(t, "owner@globex.test", "globex")

	// Unauthenticated request returns 401.
	recNoAuth := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID, "", "", nil)
	if recNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated getRun status = %d, want 401", recNoAuth.Code)
	}

	// approver@acme.test denied 403 across all 4 run operations.
	for _, req := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID, ""},
		{http.MethodPost, "/api/v1/runs/" + acmeRunActiveID + "/cancel", `{}`},
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID + "/events", ""},
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID + "/usage", ""},
	} {
		rec := s.doRequest(t, req.method, req.path, approverTok, req.body, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("approver %s %s status = %d, want 403; body=%s", req.method, req.path, rec.Code, rec.Body.String())
		}
		if p := decodeProblem(t, rec); p.Code != httpx.CodeForbidden {
			t.Fatalf("approver %s %s code = %q, want %q", req.method, req.path, p.Code, httpx.CodeForbidden)
		}
	}

	// viewer@acme.test denied 403 on run:write (cancelRun).
	recViewerWrite := s.doRequest(t, http.MethodPost, "/api/v1/runs/"+acmeRunActiveID+"/cancel", viewerTok, `{}`, nil)
	if recViewerWrite.Code != http.StatusForbidden {
		t.Fatalf("viewer cancelRun status = %d, want 403; body=%s", recViewerWrite.Code, recViewerWrite.Body.String())
	}
	if p := decodeProblem(t, recViewerWrite); p.Code != httpx.CodeForbidden {
		t.Fatalf("viewer cancelRun code = %q, want %q", p.Code, httpx.CodeForbidden)
	}

	// Cross-tenant owner@globex.test receives 404 not_found on all 4 run endpoints.
	for _, req := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID, ""},
		{http.MethodPost, "/api/v1/runs/" + acmeRunActiveID + "/cancel", `{"reason":"cross_tenant"}`},
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID + "/events", ""},
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID + "/usage", ""},
	} {
		rec := s.doRequest(t, req.method, req.path, globexTok, req.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("globex %s %s status = %d, want 404; body=%s", req.method, req.path, rec.Code, rec.Body.String())
		}
		p := decodeProblem(t, rec)
		if p.Code != httpx.CodeNotFound {
			t.Fatalf("globex %s %s code = %q, want %q", req.method, req.path, p.Code, httpx.CodeNotFound)
		}
		if strings.Contains(rec.Body.String(), acmeAccountID) || strings.Contains(rec.Body.String(), "acme") {
			t.Fatalf("cross-tenant 404 leaked tenant info: %s", rec.Body.String())
		}
	}

	// Logs must never contain caller e-mail on auth refusals or Bearer tokens.
	logs := s.logBuf.String()
	for _, forbidden := range []string{"approver@acme.test", "viewer@acme.test", "owner@globex.test", approverTok, globexTok} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("structured logs leaked sensitive value %q", forbidden)
		}
	}
}

// TestAC6_IngressRouteAndSideEffectVerification verifies AC-6:
// Wires runs.WireApp onto internal/cloud/app.App, confirms GET /api/v1/runs/{runId},
// confirms offline POST /cancel enqueues a real durable command row in SQLite
// `commands`, confirms bot-side RegisterAppliers executes run.cancel to transition
// the run to cancelled and publish run.cancelled, confirms rejection of terminal
// or malformed commands, and verifies LocalHandler for hugod.
func TestAC6_IngressRouteAndSideEffectVerification(t *testing.T) {
	s := setupTestStack(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	// 1. WireApp end-to-end onto cloud app.App (RoleAPI).
	cloudApp, err := app.New(ctx, app.Config{
		Role:            app.RoleAPI,
		ServiceName:     "hugo-cloud-api",
		ListenAddr:      "127.0.0.1:0",
		ShutdownTimeout: time.Second,
		MaxBodyBytes:    1 << 20,
	}, app.WithClock(s.clock), app.WithRegistrations(func(a *app.App) {
		a.Repos.Register("core.store", s.coreStore)
		a.Repos.Register("billing.meter", s.usageMeter)
		a.Repos.Register("modelselect.receipts", s.receipts)
		a.Repos.Register("authz.enforcer", s.enforcer)
		a.APIMiddlewares = append(a.APIMiddlewares, s.authMW.Handler)
		runsapi.WireApp(a)
	}))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	ownerTok := s.mintToken(t, "owner@acme.test", "acme")
	req := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/runs/"+acmeRunDoneID, nil)
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("wired app GET /api/v1/runs/%s status = %d, want 200; body=%s", acmeRunDoneID, rec.Code, rec.Body.String())
	}

	// Offline cancel via wired app writes a durable command row into SQLite `commands`.
	cancelReq := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/runs/"+acmeRunActiveID+"/cancel", strings.NewReader(`{"reason":"queued_via_wireapp"}`))
	cancelReq.Header.Set("Authorization", "Bearer "+ownerTok)
	cancelReq.Header.Set("Content-Type", "application/json")
	cancelRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(cancelRec, cancelReq)
	if cancelRec.Code != http.StatusAccepted {
		t.Fatalf("wired app offline cancel status = %d, want 202; body=%s", cancelRec.Code, cancelRec.Body.String())
	}

	pendingCmds, err := s.devicesStore.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
	if err != nil {
		t.Fatalf("ListPending: %v", err)
	}
	if len(pendingCmds) != 1 || pendingCmds[0].Type != runsapi.CommandTypeRunCancel {
		t.Fatalf("expected 1 pending run.cancel command in SQLite, got %+v", pendingCmds)
	}

	// 2. Bot-side applier applies the queued command, invokes RunCanceller,
	// transitions the run to cancelled, and emits run.cancelled on ports.Bus.
	appliersReg := &fakeAppliers{}
	canceller := &fakeCanceller{}
	bus := &fakeBus{}
	if err := runsapi.RegisterAppliers(appliersReg, runsapi.ApplierDeps{
		Runs:      s.botsStore.Runs(),
		Canceller: canceller,
		Bus:       bus,
		Clock:     s.clock,
		Logger:    s.logger,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}
	applier := appliersReg.handlers[runsapi.CommandTypeRunCancel]
	res, err := applier(acmeCtx, pendingCmds[0].ToPortCommand())
	if err != nil {
		t.Fatalf("applier error: %v", err)
	}
	if res.Rejected {
		t.Fatalf("applier unexpectedly rejected valid run.cancel: %s", res.Reason)
	}
	if len(canceller.calls) != 1 || canceller.calls[0] != acmeRunActiveID {
		t.Fatalf("expected canceller invoked for %s, got %v", acmeRunActiveID, canceller.calls)
	}
	updatedRun, err := s.botsStore.Runs().Get(acmeCtx, acmeRunActiveID)
	if err != nil {
		t.Fatalf("reload cancelled run: %v", err)
	}
	if updatedRun.Status != "cancelled" || updatedRun.EndedAt == nil {
		t.Fatalf("expected run transitioned to cancelled with ended_at, got %+v", updatedRun)
	}
	if len(bus.topics) != 1 || bus.topics[0] != string(gen.EventTypeRunCancelled) {
		t.Fatalf("expected run.cancelled event published on bus, got %v", bus.topics)
	}

	// Re-applying run.cancel on already-cancelled run is idempotent.
	resIdem, err := applier(acmeCtx, pendingCmds[0].ToPortCommand())
	if err != nil || resIdem.Rejected {
		t.Fatalf("expected idempotent re-apply, got res=%+v err=%v", resIdem, err)
	}

	// Applying run.cancel against a done run or invalid JSON is permanently rejected (nil error).
	donePayload, _ := json.Marshal(runsapi.CancelRunCommandPayload{RunID: acmeRunDoneID})
	resTerm, err := applier(acmeCtx, ports.Command{AccountID: acmeAccountID, Type: runsapi.CommandTypeRunCancel, Payload: donePayload})
	if err != nil || !resTerm.Rejected {
		t.Fatalf("expected permanent rejection for terminal run, got res=%+v err=%v", resTerm, err)
	}
	resBad, err := applier(acmeCtx, ports.Command{AccountID: acmeAccountID, Type: runsapi.CommandTypeRunCancel, Payload: json.RawMessage(`{bad`)})
	if err != nil || !resBad.Rejected {
		t.Fatalf("expected permanent rejection for malformed payload, got res=%+v err=%v", resBad, err)
	}

	// 3. LocalHandler serves all 4 operations directly for hugod.
	localH, err := runsapi.NewLocalHandler(runsapi.LocalConfig{
		Runs:              s.botsStore.Runs(),
		DeviceEvents:      s.devicesStore.DeviceEvents,
		Canceller:         canceller,
		Bus:               bus,
		UsageMeter:        s.usageMeter,
		SelectionReceipts: s.receipts,
		Clock:             s.clock,
		Logger:            s.logger,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	localRouter := chi.NewRouter()
	localRouter.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(ports.WithAccount(r.Context(), acmeAccountID)))
		})
	})
	gen.MountPlanned(localRouter, runsapi.WrapServer(nil, localH))

	for _, call := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID, ""},
		{http.MethodPost, "/api/v1/runs/" + acmeRunActiveID + "/cancel", `{"reason":"local_idem"}`},
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID + "/events", ""},
		{http.MethodGet, "/api/v1/runs/" + acmeRunDoneID + "/usage", ""},
	} {
		var bodyReader io.Reader
		if call.body != "" {
			bodyReader = strings.NewReader(call.body)
		}
		lreq := httptest.NewRequest(call.method, "http://127.0.0.1:7777"+call.path, bodyReader)
		if call.body != "" {
			lreq.Header.Set("Content-Type", "application/json")
		}
		lrec := httptest.NewRecorder()
		localRouter.ServeHTTP(lrec, lreq)
		if lrec.Code != http.StatusOK {
			t.Fatalf("LocalHandler %s %s status = %d, want 200; body=%s", call.method, call.path, lrec.Code, lrec.Body.String())
		}
	}

	// Verify structured slog event api.api_runs was emitted with required fields.
	if !strings.Contains(s.logBuf.String(), `"msg":"`+runsapi.LogEvent+`"`) {
		t.Fatalf("expected structured slog event %q in logs", runsapi.LogEvent)
	}
}

// TestAC7_CR010ModelSelectionAndCR012RunUsageReceipt verifies AC-7 plus both
// overlay amendments:
//   - CR-010: selection_id, selection_mode, profile_id, resolved_model (canonical
//     cloud:* / local:*), and reasoning_effort on getRun and initial SSE metadata.
//   - CR-012: GET /api/v1/runs/{runId}/usage returns exact itemized + rolled-up
//     (run_id + child root_run_id) cloud_billed vs byok vs local vs
//     platform_included buckets, all 7 token buckets, call_kind splits, and
//     additive usage summary on getRun.
func TestAC7_CR010ModelSelectionAndCR012RunUsageReceipt(t *testing.T) {
	s := setupTestStack(t)
	ownerTok := s.mintToken(t, "owner@acme.test", "acme")

	// 1. CR-010 fields + CR-012 additive usage summary on getRun.
	recRun := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID, ownerTok, "", nil)
	if recRun.Code != http.StatusOK {
		t.Fatalf("getRun status = %d, want 200; body=%s", recRun.Code, recRun.Body.String())
	}
	var runDTO gen.Run
	if err := json.Unmarshal(recRun.Body.Bytes(), &runDTO); err != nil {
		t.Fatalf("decode Run: %v", err)
	}
	if runDTO.SelectionId == nil || *runDTO.SelectionId != acmeSelectionID {
		t.Fatalf("selection_id = %v, want %s", runDTO.SelectionId, acmeSelectionID)
	}
	if runDTO.SelectionMode == nil || *runDTO.SelectionMode != string(modelselect.SelectionModeProfile) {
		t.Fatalf("selection_mode = %v, want profile", runDTO.SelectionMode)
	}
	if runDTO.ProfileId == nil || *runDTO.ProfileId != acmeProfileID {
		t.Fatalf("profile_id = %v, want %s", runDTO.ProfileId, acmeProfileID)
	}
	if runDTO.ResolvedModel == nil || *runDTO.ResolvedModel != "cloud:google/gemini-4-neon" {
		t.Fatalf("resolved_model = %v, want cloud:google/gemini-4-neon", runDTO.ResolvedModel)
	}
	if runDTO.ReasoningEffort == nil || *runDTO.ReasoningEffort != string(modelselect.ReasoningEffortMedium) {
		t.Fatalf("reasoning_effort = %v, want medium", runDTO.ReasoningEffort)
	}
	usageMap, ok := runDTO.Usage.(map[string]any)
	if !ok || usageMap["total_events"] != float64(5) {
		t.Fatalf("expected additive CR-012 usage summary with total_events=5 on getRun, got %#v", runDTO.Usage)
	}

	// Verify CR-010 metadata appears on initial SSE metadata frame AND enriched run.started event.
	recSSE := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/events", ownerTok, "", map[string]string{
		"Accept": "text/event-stream",
	})
	if recSSE.Code != http.StatusOK {
		t.Fatalf("streamRunEvents status = %d, want 200", recSSE.Code)
	}
	sseText := recSSE.Body.String()
	for _, want := range []string{
		`"selection_id":"` + acmeSelectionID + `"`,
		`"selection_mode":"profile"`,
		`"profile_id":"` + acmeProfileID + `"`,
		`"resolved_model":"cloud:google/gemini-4-neon"`,
		`"reasoning_effort":"medium"`,
	} {
		if !strings.Contains(sseText, want) {
			t.Fatalf("SSE stream missing CR-010 field %s:\n%s", want, sseText)
		}
	}

	// 2. CR-012 GET /api/v1/runs/{runId}/usage receipt accuracy.
	recUsage := s.doRequest(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/usage", ownerTok, "", nil)
	if recUsage.Code != http.StatusOK {
		t.Fatalf("getRunUsage status = %d, want 200; body=%s", recUsage.Code, recUsage.Body.String())
	}
	s.validateAgainstOpenAPI(t, http.MethodGet, "/api/v1/runs/"+acmeRunDoneID+"/usage", "", nil, recUsage)

	var receipt gen.RunUsageReceipt
	if err := json.Unmarshal(recUsage.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("decode RunUsageReceipt: %v", err)
	}
	if receipt.RunId != acmeRunDoneID {
		t.Fatalf("receipt.run_id = %q, want %q", receipt.RunId, acmeRunDoneID)
	}
	// Total events: 2 hugo_cloud (main + subagent child via root_run_id) + 1 byok + 1 local + 1 platform_included = 5.
	if receipt.TotalEvents != 5 || len(receipt.Items) != 5 {
		t.Fatalf("total_events=%d len(items)=%d, want 5", receipt.TotalEvents, len(receipt.Items))
	}
	if receipt.CloudBilled.EventCount != 2 || receipt.CloudBilled.BilledCostMicros <= 0 {
		t.Fatalf("expected cloud_billed event_count=2 and billed_cost_micros>0, got %+v", receipt.CloudBilled)
	}
	if receipt.Byok.EventCount != 1 || receipt.Byok.BilledCostMicros != 0 || receipt.Byok.EstimatedProviderCostMicros <= 0 {
		t.Fatalf("expected byok event_count=1, billed=0, estimated>0, got %+v", receipt.Byok)
	}
	if receipt.Local.EventCount != 1 || receipt.Local.BilledCostMicros != 0 {
		t.Fatalf("expected local event_count=1, billed=0, got %+v", receipt.Local)
	}
	if receipt.PlatformIncluded.EventCount != 1 || receipt.PlatformIncluded.BilledCostMicros != 0 {
		t.Fatalf("expected platform_included event_count=1, billed=0, got %+v", receipt.PlatformIncluded)
	}
	if receipt.TotalBilledMicros != receipt.CloudBilled.BilledCostMicros {
		t.Fatalf("total_billed_micros=%d != cloud_billed.billed_cost_micros=%d", receipt.TotalBilledMicros, receipt.CloudBilled.BilledCostMicros)
	}
	if receipt.TotalTokens.InputTokens != 2500 ||
		receipt.TotalTokens.UncachedInputTokens != 2300 ||
		receipt.TotalTokens.CacheReadTokens != 200 ||
		receipt.TotalTokens.OutputTokens != 670 ||
		receipt.TotalTokens.ReasoningTokens != 100 ||
		receipt.TotalTokens.TotalTokens != 3270 {
		t.Fatalf("unexpected total_tokens rollup: %+v", receipt.TotalTokens)
	}
	for _, kind := range []string{"turn", "subagent", "upkeep", "router"} {
		if _, ok := receipt.ByCallKind[kind]; !ok {
			t.Fatalf("expected by_call_kind to include %q, got keys %v", kind, receipt.ByCallKind)
		}
	}
	// Ensure no internal account_id column is leaked in JSON payload.
	if strings.Contains(recUsage.Body.String(), "account_id") {
		t.Fatalf("usage receipt must not expose tenant account_id: %s", recUsage.Body.String())
	}

	// 3. Verify local:* CR-010 namespacing on getRun + real internal/billing/meter
	// backed by SQLite storebilling.Store end-to-end.
	t.Run("real_meter_and_local_model_ref", func(t *testing.T) {
		ctx := context.Background()
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		localRunID := "01J00000000000000000000059"
		localUsage := bots.JSON(`{"selection_id":"01J00000000000000000000069","selection_mode":"manual","resolved_model":"local:ollama/llama3.3","reasoning_effort":"high"}`)
		endAt := s.clock.Now().Add(2 * time.Second)
		if err := s.botsStore.Runs().Put(acmeCtx, bots.Run{
			ID:             localRunID,
			AccountID:      acmeAccountID,
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			Origin:         "user",
			Status:         "done",
			Fence:          1,
			Usage:          &localUsage,
			StartedAt:      s.clock.Now(),
			EndedAt:        &endAt,
		}); err != nil {
			t.Fatalf("seed local run: %v", err)
		}

		billPath := filepath.Join(t.TempDir(), "billing_real_meter.db")
		billStore, err := storebilling.Open(ctx, storebilling.DialectSQLite, billPath, storebilling.WithClock(s.clock))
		if err != nil {
			t.Fatalf("storebilling.Open: %v", err)
		}
		t.Cleanup(func() { _ = billStore.Close() })
		if err := billStore.MigrateSQLite(ctx); err != nil {
			t.Fatalf("billStore.MigrateSQLite: %v", err)
		}
		if err := meter.ApplySQLiteSchema(ctx, billStore.DB()); err != nil {
			t.Fatalf("meter.ApplySQLiteSchema: %v", err)
		}
		realMeter, err := meter.New(billStore, meter.WithClock(s.clock), meter.WithDefaultMarkupBPS(2000))
		if err != nil {
			t.Fatalf("meter.New: %v", err)
		}
		if err := realMeter.UpsertPrice(ctx, ports.PriceEntry{
			Model:                  "google/gemini-4-neon",
			SKUKind:                ports.UsageKindLLM,
			Provider:               "google",
			UpstreamModel:          "gemini-4-neon",
			UnitKind:               ports.UsageUnitToken,
			InputPerMTokMicros:     2_000_000,
			CacheReadPerMTokMicros: 500_000,
			OutputPerMTokMicros:    6_000_000,
			MarkupBPS:              2000,
			RateCardVersion:        "2026-04-01",
			EffectiveFrom:          s.clock.Now().Add(-time.Hour),
			Enabled:                true,
		}); err != nil {
			t.Fatalf("UpsertPrice: %v", err)
		}
		if err := billStore.CreditBalances().Put(acmeCtx, storebilling.CreditBalance{
			AccountID:     acmeAccountID,
			BalanceMicros: 5_000_000,
		}); err != nil {
			t.Fatalf("seed credit balance: %v", err)
		}
		if _, err := realMeter.Record(acmeCtx, ports.UsageRecord{
			IdempotencyKey: "real-meter-cloud-1",
			At:             s.clock.Now(),
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindTurn,
			HostedBy:       ports.HostedByHugoCloud,
			Provider:       "google",
			Model:          "gemini-4-neon",
			ModelRef:       "cloud:google/gemini-4-neon",
			SKU:            "google/gemini-4-neon",
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			RunID:          localRunID,
			RootRunID:      localRunID,
			Tokens: ports.TokenCounts{
				InputTokens:         1000,
				UncachedInputTokens: 800,
				CacheReadTokens:     200,
				OutputTokens:        200,
				TotalTokens:         1200,
			},
			LatencyMS: 300,
			Outcome:   ports.UsageOutcomeOK,
		}); err != nil {
			t.Fatalf("realMeter.Record cloud: %v", err)
		}
		if _, err := realMeter.Record(acmeCtx, ports.UsageRecord{
			IdempotencyKey: "real-meter-local-1",
			At:             s.clock.Now().Add(time.Second),
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindUpkeep,
			HostedBy:       ports.HostedByLocal,
			Provider:       "ollama",
			Model:          "llama3.3",
			ModelRef:       "local:ollama/llama3.3",
			BotID:          acmeBotID,
			ConversationID: acmeConvID,
			RunID:          localRunID,
			RootRunID:      localRunID,
			Tokens: ports.TokenCounts{
				InputTokens:         500,
				UncachedInputTokens: 500,
				OutputTokens:        100,
				TotalTokens:         600,
			},
			LatencyMS: 120,
			Outcome:   ports.UsageOutcomeOK,
		}); err != nil {
			t.Fatalf("realMeter.Record local: %v", err)
		}

		realH, err := runsapi.New(runsapi.Config{
			Runs:       s.botsStore.Runs(),
			UsageMeter: realMeter,
			Enforcer:   s.enforcer,
			Clock:      s.clock,
			Logger:     s.logger,
		})
		if err != nil {
			t.Fatalf("runs.New(realMeter): %v", err)
		}
		realRouter := chi.NewRouter()
		gen.MountPlanned(realRouter, runsapi.WrapServer(nil, realH), gen.WithPlannedMiddlewares(s.authMW.Handler))

		// Verify getRun returns local:ollama/llama3.3 + manual + high + additive usage.
		rGet := httptest.NewRequest(http.MethodGet, "http://example.test/api/v1/runs/"+localRunID, nil)
		rGet.Header.Set("Authorization", "Bearer "+ownerTok)
		wGet := httptest.NewRecorder()
		realRouter.ServeHTTP(wGet, rGet)
		if wGet.Code != http.StatusOK {
			t.Fatalf("realMeter getRun status = %d, want 200; body=%s", wGet.Code, wGet.Body.String())
		}
		var localDTO gen.Run
		if err := json.Unmarshal(wGet.Body.Bytes(), &localDTO); err != nil {
			t.Fatalf("decode local Run: %v", err)
		}
		if localDTO.ResolvedModel == nil || *localDTO.ResolvedModel != "local:ollama/llama3.3" {
			t.Fatalf("resolved_model = %v, want local:ollama/llama3.3", localDTO.ResolvedModel)
		}
		if localDTO.SelectionMode == nil || *localDTO.SelectionMode != "manual" {
			t.Fatalf("selection_mode = %v, want manual", localDTO.SelectionMode)
		}
		if localDTO.ReasoningEffort == nil || *localDTO.ReasoningEffort != "high" {
			t.Fatalf("reasoning_effort = %v, want high", localDTO.ReasoningEffort)
		}

		// Verify getRunUsage against real SQLite meter.Meter.
		rUse := httptest.NewRequest(http.MethodGet, "http://example.test/api/v1/runs/"+localRunID+"/usage", nil)
		rUse.Header.Set("Authorization", "Bearer "+ownerTok)
		wUse := httptest.NewRecorder()
		realRouter.ServeHTTP(wUse, rUse)
		if wUse.Code != http.StatusOK {
			t.Fatalf("realMeter getRunUsage status = %d, want 200; body=%s", wUse.Code, wUse.Body.String())
		}
		var realReceipt gen.RunUsageReceipt
		if err := json.Unmarshal(wUse.Body.Bytes(), &realReceipt); err != nil {
			t.Fatalf("decode real RunUsageReceipt: %v", err)
		}
		if realReceipt.TotalEvents != 2 || realReceipt.CloudBilled.EventCount != 1 || realReceipt.Local.EventCount != 1 {
			t.Fatalf("unexpected real meter receipt buckets: %+v", realReceipt)
		}
		if realReceipt.CloudBilled.BilledCostMicros <= 0 || realReceipt.Local.BilledCostMicros != 0 {
			t.Fatalf("unexpected real meter costs: cloud=%d local=%d", realReceipt.CloudBilled.BilledCostMicros, realReceipt.Local.BilledCostMicros)
		}
	})
}
