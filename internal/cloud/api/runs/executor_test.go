package runs_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/cloud/api/runs"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	cr024Acct = "01J0000000000000000000ACME"
	cr024User = "01J00000000000000000USER01"
	cr024Bot  = "01J000000000000000000BOT01"
)

type scriptedDriver struct {
	*fake.Driver
	text string
}

func (d *scriptedDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaText, Text: d.text}
		close(out)
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: d.text}},
		Usage:      ports.TokenUsage{InputTokens: 12, OutputTokens: 8},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

type blockingDriver struct {
	*fake.Driver
	started chan struct{}
	once    sync.Once
}

func (d *blockingDriver) Stream(ctx context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	d.once.Do(func() { close(d.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func setupCloudExecutorTestDB(t *testing.T) (*corestore.Store, *bots.Store, *authzenforcer.Enforcer) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "cloud_exec.db")

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		t.Fatalf("botMig.Up: %v", err)
	}
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault casbin policy: %v", err)
	}

	bStore, err := bots.New(cs.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB: %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	now := time.Date(2026, 12, 13, 16, 0, 0, 0, time.UTC)
	if err := cs.DB().Exec(`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme', 'acme', 'pro', 'org', ?)`, cr024Acct, now).Error; err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if err := cs.DB().Exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'sso', 'active', ?)`, cr024User, now).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}

	enf, err := authzenforcer.New(authzenforcer.Config{
		DB: cs.DB(),
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(cr024User), "role:owner", authzenforcer.DomainForAccount(cr024Acct)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	return cs, bStore, enf
}

func withOwnerPrincipal(r *http.Request) *http.Request {
	ctx := authzenforcer.WithPrincipal(r.Context(), authzenforcer.Principal{
		Subject:   "user:" + cr024User,
		UserID:    cr024User,
		AccountID: cr024Acct,
	})
	return r.WithContext(ports.WithAccount(ctx, cr024Acct))
}

func TestCR024_CloudExecutorPlacementCloudStreamsLiveSSEAndPersistsReply(t *testing.T) {
	ctx := context.Background()
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(ctx, cr024Acct)

	botRec := bots.Bot{
		ID:           cr024Bot,
		AccountID:    cr024Acct,
		Name:         "Atlas Cloud",
		Instructions: "You are Atlas, a helpful cloud assistant.",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		MemoryOn:     false,
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	if err := bStore.Bots().Put(acctCtx, botRec); err != nil {
		t.Fatalf("put bot: %v", err)
	}

	convRec := bots.Conversation{
		ID:        "01J0000000000000000CONV001",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	if err := bStore.Conversations().Put(acctCtx, convRec); err != nil {
		t.Fatalf("put conversation: %v", err)
	}

	fakeDrv := &scriptedDriver{Driver: fake.New(), text: "Hello from hugo-cloud Vertex runner!"}
	reg := engregistry.New()
	if err := reg.RegisterDriver("fake", fakeDrv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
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
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	convHandler, err := conversations.NewHandler(conversations.Config{
		Bots:          bStore.Bots(),
		Conversations: bStore.Conversations(),
		Messages:      bStore.Messages(),
		Runs:          bStore.Runs(),
		Tx:            bStore,
		Enforcer:      enf,
		CloudExecutor: exec,
	})
	if err != nil {
		t.Fatalf("conversations.NewHandler: %v", err)
	}

	runsHandler, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		Enforcer:      enf,
		CloudExecutor: exec,
	})
	if err != nil {
		t.Fatalf("runs.New: %v", err)
	}

	// 1. Send message -> 200 OK with X-Hugo-Run-Id (NO host/companion connected!).
	sendBody := `{"role":"user","blocks":[{"kind":"text","text":"Say hello from cloud"}]}`
	sendReq := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convRec.ID+"/messages", bytes.NewBufferString(sendBody)))
	sendReq.Header.Set("Content-Type", "application/json")
	sendW := httptest.NewRecorder()
	convHandler.SendMessage(sendW, sendReq, convRec.ID, gen.SendMessageParams{})
	if sendW.Code != http.StatusOK {
		t.Fatalf("SendMessage status = %d, want 200; body=%s", sendW.Code, sendW.Body.String())
	}
	runID := strings.TrimSpace(sendW.Header().Get(conversations.HeaderRunID))
	if runID == "" {
		t.Fatal("expected non-empty X-Hugo-Run-Id header")
	}

	// 2. Stream live SSE events -> 200 OK text/event-stream (NOT 503 bot_offline!).
	sseReq := withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runID+"/events", nil))
	sseReq.Header.Set("Accept", "text/event-stream")
	sseW := httptest.NewRecorder()
	runsHandler.StreamRunEvents(sseW, sseReq, runID, gen.StreamRunEventsParams{})
	if sseW.Code != http.StatusOK {
		t.Fatalf("StreamRunEvents status = %d, want 200; body=%s", sseW.Code, sseW.Body.String())
	}
	if ct := sseW.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	var eventTypes []string
	sc := bufio.NewScanner(bytes.NewReader(sseW.Body.Bytes()))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "event: ") {
			eventTypes = append(eventTypes, strings.TrimPrefix(line, "event: "))
		}
	}
	joined := strings.Join(eventTypes, ",")
	if !strings.Contains(joined, "run.started") || !strings.Contains(joined, "run.finished") {
		t.Fatalf("expected run.started and run.finished in SSE stream, got events=%v raw=%s", eventTypes, sseW.Body.String())
	}

	// 3. Verify run transitioned to done and assistant message was persisted.
	deadline := time.Now().Add(3 * time.Second)
	var finalRun bots.Run
	for time.Now().Before(deadline) {
		r, getErr := bStore.Runs().Get(acctCtx, runID)
		if getErr == nil && r.Status == "done" {
			finalRun = r
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if finalRun.Status != "done" || finalRun.EndedAt == nil {
		t.Fatalf("expected run status=done with EndedAt set, got %+v", finalRun)
	}

	msgPage, err := bStore.Messages().List(acctCtx, ports.ListOpts{
		Limit:  50,
		Filter: map[string]string{"conversation_id": convRec.ID},
	})
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	foundAssistant := false
	for _, m := range msgPage.Items {
		if m.Role == "assistant" && m.RunID != nil && *m.RunID == runID {
			if strings.Contains(string(m.Blocks), "Hello from hugo-cloud Vertex runner!") {
				foundAssistant = true
			}
		}
	}
	if !foundAssistant {
		t.Fatalf("expected persisted assistant message for run %s, got %+v", runID, msgPage.Items)
	}
}

func TestCR024_CloudExecutorShouldExecuteAndVertexRemapping(t *testing.T) {
	cs, bStore, _ := setupCloudExecutorTestDB(t)

	// Local/test env: placement="local" returns false (preserves 503 bot_offline / 202 queued tests),
	// placement="cloud" returns true when offline.
	localExec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "test",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		VertexProjectID: "hugo-517401",
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor(test): %v", err)
	}
	t.Cleanup(func() { _ = localExec.Close(context.Background()) })

	localBot := bots.Bot{Placement: "local", Models: bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`)}
	cloudBot := bots.Bot{Placement: "cloud", Models: bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`)}

	if localExec.ShouldExecute(localBot, false) {
		t.Fatal("expected ShouldExecute=false for placement=local in test mode")
	}
	if !localExec.ShouldExecute(cloudBot, false) {
		t.Fatal("expected ShouldExecute=true for placement=cloud when offline")
	}
	if localExec.ShouldExecute(cloudBot, true) {
		t.Fatal("expected ShouldExecute=false when device tunnel is online")
	}

	// Non-local env (dev) with Vertex project configured: falls back to cloud when offline
	// and remaps fake/* models to google/gemini-3-flash-preview.
	var capturedModel string
	devExec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:             "dev",
		DB:              cs.DB(),
		Dialect:         corestore.DialectSQLite,
		Messages:        bStore.Messages(),
		Runs:            bStore.Runs(),
		VertexProjectID: "hugo-517401",
		DriverResolver: func(_ context.Context, roles engregistry.ModelRoles, _ engregistry.RoleName) (ports.Driver, engregistry.ResolvedRole, error) {
			capturedModel = roles.Main.Engine + "/" + roles.Main.Model
			return &scriptedDriver{Driver: fake.New(), text: "ok"}, engregistry.ResolvedRole{
				Role: engregistry.RoleMain,
				Ref:  roles.Main,
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor(dev): %v", err)
	}
	t.Cleanup(func() { _ = devExec.Close(context.Background()) })

	if !devExec.ShouldExecute(localBot, false) {
		t.Fatal("expected ShouldExecute=true for offline bot in dev env with Vertex AI configured")
	}
	if devExec.ShouldExecute(localBot, true) {
		t.Fatal("expected ShouldExecute=false when device tunnel is online even in dev env")
	}

	acctCtx := ports.WithAccount(context.Background(), cr024Acct)
	localBot.ID = "01J000000000000000000BOT02"
	localBot.AccountID = cr024Acct
	localBot.Name = "Dev Bot"
	localBot.ApprovalMode = "normal"
	localBot.Version = 1
	localBot.CreatedAt = time.Now().UTC()
	_ = bStore.Bots().Put(acctCtx, localBot)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONV002",
		AccountID: cr024Acct,
		BotID:     &localBot.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUN002",
		AccountID:      cr024Acct,
		BotID:          localBot.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "ping"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSG002",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runRec.ID,
		CreatedAt:      time.Now().UTC(),
	})

	if err := devExec.EnqueueRun(acctCtx, localBot, conv, runRec, ""); err != nil {
		t.Fatalf("EnqueueRun: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		r, getErr := bStore.Runs().Get(acctCtx, runRec.ID)
		if getErr == nil && r.Status == "done" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if capturedModel != "google/gemini-3-flash-preview" {
		t.Fatalf("expected fake/* bot in dev env to remap to google/gemini-3-flash-preview, got %q", capturedModel)
	}
}

func TestCR024_CloudExecutorCancelInFlightRun(t *testing.T) {
	ctx := context.Background()
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(ctx, cr024Acct)

	botRec := bots.Bot{
		ID:           "01J000000000000000000BOT03",
		AccountID:    cr024Acct,
		Name:         "Slow Cloud Bot",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	_ = bStore.Bots().Put(acctCtx, botRec)
	conv := bots.Conversation{
		ID:        "01J0000000000000000CONV003",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	_ = bStore.Conversations().Put(acctCtx, conv)
	runRec := bots.Run{
		ID:             "01J00000000000000000RUN003",
		AccountID:      cr024Acct,
		BotID:          botRec.ID,
		ConversationID: conv.ID,
		Origin:         "user",
		Status:         "queued",
		StartedAt:      time.Now().UTC(),
	}
	_ = bStore.Runs().Put(acctCtx, runRec)
	rawBlocks, _ := json.Marshal([]gen.EventMessageBlock{{Kind: "text", Text: "wait forever"}})
	_ = bStore.Messages().Put(acctCtx, bots.Message{
		ID:             "01J00000000000000000MSG003",
		AccountID:      cr024Acct,
		ConversationID: conv.ID,
		Role:           "user",
		Blocks:         bots.JSON(rawBlocks),
		RunID:          &runRec.ID,
		CreatedAt:      time.Now().UTC(),
	})

	drv := &blockingDriver{Driver: fake.New(), started: make(chan struct{})}
	reg := engregistry.New()
	if err := reg.RegisterDriver("fake", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}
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

	runsHandler, err := runs.New(runs.Config{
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
	select {
	case <-drv.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for cloud run to start streaming")
	}

	cancelReq := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/runs/"+runRec.ID+"/cancel", bytes.NewBufferString(`{"reason":"user_stop"}`)))
	cancelReq.Header.Set("Content-Type", "application/json")
	cancelW := httptest.NewRecorder()
	runsHandler.CancelRun(cancelW, cancelReq, runRec.ID, gen.CancelRunParams{})
	if cancelW.Code != http.StatusOK {
		t.Fatalf("CancelRun status = %d, want 200; body=%s", cancelW.Code, cancelW.Body.String())
	}
	got, err := bStore.Runs().Get(acctCtx, runRec.ID)
	if err != nil || got.Status != "cancelled" {
		t.Fatalf("expected run status=cancelled, got %+v err=%v", got, err)
	}
}
