// Deliverable 1 & AC-2 for Ticket: VER-E2E-CORE.
// E2E-01 First slice: create a bot, chat with streaming, browse in a Docker
// computer with an approval, add an MCP server by paste, read and answer from
// a second client through the cloud tunnel, queue while offline, and verify
// hash-chained audit_events integrity (including AC-2 tamper failure).
package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/yamux"

	"github.com/hugo-ai/hugo/api/gen"
	fakemcp "github.com/hugo-ai/hugo/cmd/hugo-fakes/mcp"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/cloud/offline"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	"github.com/hugo-ai/hugo/internal/mcp/paste"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	polengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/sync/commands"
	"github.com/hugo-ai/hugo/internal/tunnel/forward"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	computerfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	miscfakes "github.com/hugo-ai/hugo/pkg/ports/misc/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

type sliceDeviceLookup struct {
	mu      sync.RWMutex
	devices map[string]devicesstore.Device
}

func (l *sliceDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (devicesstore.Device, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	d, ok := l.devices[deviceID]
	if !ok {
		return devicesstore.Device{}, ports.ErrNotFound
	}
	return d, nil
}

type sliceYamuxListener struct{ ymx *yamux.Session }

func (l *sliceYamuxListener) Accept() (net.Conn, error) { return l.ymx.Accept() }
func (l *sliceYamuxListener) Close() error              { return l.ymx.Close() }
func (l *sliceYamuxListener) Addr() net.Addr            { return l.ymx.Addr() }

// sliceBrowserSession simulates the headless Chromium session running inside
// the provisioned Docker companion computer.
type sliceBrowserSession struct {
	mu         sync.Mutex
	currentURL string
	navigated  []string
	clicks     map[string]int
}

func newSliceBrowserSession() *sliceBrowserSession {
	return &sliceBrowserSession{clicks: make(map[string]int)}
}

func (s *sliceBrowserSession) ID() string { return "docker-box-browser-1" }
func (s *sliceBrowserSession) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendBoxChromeDP
}
func (s *sliceBrowserSession) RemoteSessionID() string                              { return "" }
func (s *sliceBrowserSession) RemoteContextID() string                              { return "" }
func (s *sliceBrowserSession) Close() error                                         { return nil }
func (s *sliceBrowserSession) Select(_ context.Context, _ string, _ []string) error { return nil }
func (s *sliceBrowserSession) Type(_ context.Context, _ string, _ string, _ ports.BrowserTypeOpts) error {
	return nil
}
func (s *sliceBrowserSession) Press(_ context.Context, _ string) error               { return nil }
func (s *sliceBrowserSession) Wait(_ context.Context, _ ports.BrowserWaitOpts) error { return nil }
func (s *sliceBrowserSession) Extract(_ context.Context, _ ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	return ports.BrowserExtractResult{Tainted: true}, nil
}
func (s *sliceBrowserSession) Tabs(_ context.Context) ([]ports.BrowserTab, error) {
	return []ports.BrowserTab{{ID: "tab-1", URL: s.currentURL, Active: true}}, nil
}
func (s *sliceBrowserSession) Upload(_ context.Context, _ ports.BrowserUploadRequest) error {
	return nil
}
func (s *sliceBrowserSession) Download(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	return ports.BrowserDownloadResult{}, nil
}
func (s *sliceBrowserSession) LiveView(_ context.Context) (ports.LiveViewHandoff, error) {
	return ports.LiveViewHandoff{}, nil
}
func (s *sliceBrowserSession) Screenshot(_ context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	return ports.BrowserScreenshot{MIMEType: "image/png", Data: []byte("png-stub"), Tainted: true}, nil
}

func (s *sliceBrowserSession) Navigate(_ context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.currentURL = rawURL
	s.navigated = append(s.navigated, rawURL)
	return ports.BrowserPageInfo{URL: rawURL, Title: "Acme CRM Portal"}, nil
}

func (s *sliceBrowserSession) Snapshot(_ context.Context, _ ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.currentURL
	if u == "" {
		u = "https://hugo.localtest.me/fake/sites/crm"
	}
	return ports.BrowserSnapshot{
		Page:        ports.BrowserPageInfo{URL: u, Title: "Acme CRM Portal"},
		BackendKind: ports.BrowserBackendBoxChromeDP,
		Tainted:     true,
		Nodes: []ports.BrowserNode{
			{Ref: "nat_send_quote", Role: "button", Name: "Send Customer Quote"},
			{Ref: "nat_status", Role: "status", Name: "Draft ready"},
		},
	}, nil
}

func (s *sliceBrowserSession) Click(_ context.Context, ref string, _ ports.BrowserClickOpts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clicks[ref]++
	return nil
}

func (s *sliceBrowserSession) clickCount(ref string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clicks[ref]
}

type sliceEventSinkAdapter struct{ log *eventlog.Log }

func (a sliceEventSinkAdapter) Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	return a.log.Append(ctx, req)
}

func buildSliceEnforcer(t *testing.T, ctx context.Context, accountID, userID string) *enforcer.Enforcer {
	t.Helper()
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "slice-casbin.db"),
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("corestore sqlDB: %v", err)
	}
	if err := corestore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := enforcer.New(enforcer.Config{DB: cs.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(userID), "role:owner", enforcer.DomainForAccount(accountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}
	return enf
}

func runSliceScenario(t *testing.T) ScenarioEvidence {
	t.Helper()
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acmeAccountID)
	stamp := resolveBuildStamp(t)
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	logger := newE2ELogger(io.Discard)

	// Boot real SQLite hugod database + event log + approvals/audit chain.
	dbPath := filepath.Join(t.TempDir(), "slice-hugod.db")
	sqliteStore, err := botapp.OpenSQLiteStore(ctx, dbPath, logger)
	if err != nil {
		t.Fatalf("botapp.OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = sqliteStore.Close() })

	evLog, err := eventlog.New(ctx, sqliteStore.DB(), eventlog.Config{
		DeviceID: acmeHostDevID,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = evLog.Close() })

	apprStore, err := approvalsstore.Open(approvalsstore.DialectSQLite, sqliteStore.DB(), approvalsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("approvalsstore.Open: %v", err)
	}
	auditRec := audit.New(apprStore.AuditChain(), audit.WithClock(clk), audit.WithLogger(logger))
	cardSvc, err := cards.NewService(
		apprStore.Approvals(),
		cards.WithPolicyRules(apprStore.PolicyRules()),
		cards.WithTx(apprStore),
		cards.WithEvents(sliceEventSinkAdapter{log: evLog}),
		cards.WithAudit(auditRec),
		cards.WithClock(clk),
		cards.WithLogger(logger),
	)
	if err != nil {
		t.Fatalf("cards.NewService: %v", err)
	}
	cardsAPI, err := cards.NewLocalAPI(cardSvc, cards.WithLocalLogger(logger))
	if err != nil {
		t.Fatalf("cards.NewLocalAPI: %v", err)
	}

	driver := enginefake.New(
		enginefake.WithCatalog(&enginefake.Catalog{
			Models: []ports.ModelInfo{{ID: "fake-default", DisplayName: "Fake Default", ToolCalls: true}},
			Scripts: []enginefake.Script{{
				Name:  "default",
				Steps: []enginefake.ScriptStep{{Text: "First slice bot online and ready."}},
			}},
		}),
		enginefake.WithScript("default"),
	)
	engReg := registry.New()
	if err := engReg.RegisterDriver("fake", driver); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	botSrv, err := botapi.NewServer(ctx, botapi.Config{
		Store:            sqliteStore,
		Events:           evLog,
		Registry:         engReg,
		DefaultAccountID: acmeAccountID,
		DefaultModelRef:  registry.ModelRef{Engine: "fake", Model: "fake-default"},
		Clock:            clk,
		Logger:           logger,
	})
	if err != nil {
		t.Fatalf("botapi.NewServer: %v", err)
	}
	t.Cleanup(func() {
		sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = botSrv.Close(sCtx)
	})

	// Compose hugod handler serving bots, conversations, messages, runs, and approvals.
	botRouter := chi.NewRouter()
	botRouter.Use(botSrv.IdentityMiddleware())
	gen.HandlerWithOptions(botSrv, gen.ChiServerOptions{
		BaseRouter: botRouter,
		ErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	})
	cardsHandler := cardsAPI.Handler()

	hugodRouter := chi.NewRouter()
	hugodRouter.Use(httpx.RequestID)
	hugodRouter.Use(httpx.VersionHeaders)
	hugodRouter.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rCtx := ports.WithAccount(r.Context(), acmeAccountID)
			rCtx = enforcer.WithPrincipal(rCtx, enforcer.Principal{
				Subject:   enforcer.SubjectForUser(acmeOwnerID),
				UserID:    acmeOwnerID,
				AccountID: acmeAccountID,
				Email:     acmeOwnerEmail,
			})
			next.ServeHTTP(w, r.WithContext(rCtx))
		})
	})
	hugodRouter.HandleFunc("/*", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == cards.RouteListApprovals || strings.HasPrefix(r.URL.Path, cards.RouteListApprovals+"/") {
			cardsHandler.ServeHTTP(w, r)
			return
		}
		botRouter.ServeHTTP(w, r)
	})

	localSrv := httptest.NewServer(hugodRouter)
	t.Cleanup(localSrv.Close)

	// Connect hugod to real cloud tunnel hub over WebSocket + Ed25519 + yamux
	// so the second client operates through hugo-cloud's Forwarder.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	devLookup := &sliceDeviceLookup{
		devices: map[string]devicesstore.Device{
			acmeHostDevID: {
				ID:        acmeHostDevID,
				AccountID: acmeAccountID,
				Name:      "acme-host-01",
				Kind:      devicesstore.DeviceKindDesktop,
				PublicKey: pub,
				Version:   &stamp.Version,
				CreatedAt: now,
			},
		},
	}
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   authdevices.NewVerifier(devLookup, nil),
		ServerName: "hugo.localtest.me",
		ReplicaID:  "e2e-slice-hub",
	})
	hubMux := http.NewServeMux()
	hubMux.Handle("/api/v1/tunnel", hub)
	hubSrv := httptest.NewServer(hubMux)
	t.Cleanup(func() {
		hubSrv.Close()
		_ = hub.Close()
	})

	wsCtx, wsCancel := context.WithTimeout(ctx, 5*time.Second)
	defer wsCancel()
	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"
	ws, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}
	_, rawChallenge, err := ws.Read(wsCtx)
	if err != nil {
		t.Fatalf("read tunnel challenge: %v", err)
	}
	var ch tunnelhub.ChallengeFrame
	if err := json.Unmarshal(rawChallenge, &ch); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}
	nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
	if err != nil {
		t.Fatalf("decode nonce: %v", err)
	}
	sig, err := authdevices.SignChallenge(priv, nonce, acmeHostDevID, ch.ServerName)
	if err != nil {
		t.Fatalf("SignChallenge: %v", err)
	}
	authBytes, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  acmeHostDevID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   stamp.Version,
		Platform:  string(prodcap.PlatformHugod),
	})
	if err != nil {
		t.Fatalf("marshal auth frame: %v", err)
	}
	if err := ws.Write(wsCtx, websocket.MessageText, authBytes); err != nil {
		t.Fatalf("write auth frame: %v", err)
	}
	_, rawReady, err := ws.Read(wsCtx)
	if err != nil {
		t.Fatalf("read ready frame: %v", err)
	}
	var ready tunnelhub.ReadyFrame
	if err := json.Unmarshal(rawReady, &ready); err != nil || ready.Type != "ready" {
		t.Fatalf("unexpected ready frame: %s err=%v", string(rawReady), err)
	}

	ws.SetReadLimit(-1)
	connCtx, connCancel := context.WithCancel(context.Background())
	netConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	ymxCfg := yamux.DefaultConfig()
	ymxCfg.LogOutput = io.Discard
	ymx, err := yamux.Server(netConn, ymxCfg)
	if err != nil {
		connCancel()
		t.Fatalf("yamux.Server: %v", err)
	}
	tunHTTP := &http.Server{Handler: botapi.WithTunnelTransport(hugodRouter)}
	go func() { _ = tunHTTP.Serve(&sliceYamuxListener{ymx: ymx}) }()
	closeTunnel := func() {
		_ = tunHTTP.Close()
		_ = ymx.Close()
		_ = ws.Close(websocket.StatusNormalClosure, "slice_offline")
		connCancel()
	}
	t.Cleanup(closeTunnel)

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sess, gErr := hub.Sessions().GetForAccount(acmeAccountID, acmeHostDevID); gErr == nil && sess != nil && !sess.IsClosed() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	enf := buildSliceEnforcer(t, ctx, acmeAccountID, acmeOwnerID)
	ownerPerms, err := enf.AllowedPermissions(ctx, enforcer.SubjectForUser(acmeOwnerID), enforcer.DomainForAccount(acmeAccountID))
	if err != nil {
		t.Fatalf("AllowedPermissions: %v", err)
	}
	scopes := make([]string, 0, len(ownerPerms))
	for _, p := range ownerPerms {
		scopes = append(scopes, p.Obj+":"+p.Act)
	}
	fwd, err := forward.New(forward.Config{
		Sessions: hub.Sessions(),
		ScopeResolver: func(_ context.Context, _ enforcer.Principal) ([]string, error) {
			return scopes, nil
		},
	})
	if err != nil {
		t.Fatalf("forward.New: %v", err)
	}

	steps := make([]ScenarioStep, 0, 7)

	// --- Step 1: Create a bot ---
	createBotReq := gen.CreateBotJSONRequestBody{
		"name":          "slice-atlas",
		"instructions":  "Assist Acme Robotics with E2E first-slice verification.",
		"placement":     "local",
		"approval_mode": "ask",
	}
	botBody, _ := json.Marshal(createBotReq)
	resp, err := localSrv.Client().Post(localSrv.URL+"/api/v1/bots", "application/json", bytes.NewReader(botBody))
	if err != nil {
		t.Fatalf("POST /api/v1/bots: %v", err)
	}
	rawBot, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("createBot status=%d body=%s", resp.StatusCode, string(rawBot))
	}
	var createdBot gen.Bot
	if err := json.Unmarshal(rawBot, &createdBot); err != nil || createdBot.Id == nil || *createdBot.Id == "" {
		t.Fatalf("decode created bot: err=%v body=%s", err, string(rawBot))
	}
	botID := *createdBot.Id
	botName := ""
	if createdBot.Name != nil {
		botName = *createdBot.Name
	}
	steps = append(steps, ScenarioStep{
		Name:   "create_bot",
		Passed: true,
		Detail: map[string]any{"bot_id": botID, "name": botName},
	})

	// --- Step 2: Chat with streaming ---
	convReq := gen.CreateConversationJSONRequestBody{
		"kind":  "direct",
		"title": "First Slice Chat",
	}
	convBody, _ := json.Marshal(convReq)
	convResp, err := localSrv.Client().Post(localSrv.URL+"/api/v1/bots/"+botID+"/conversations", "application/json", bytes.NewReader(convBody))
	if err != nil {
		t.Fatalf("createConversation: %v", err)
	}
	rawConv, _ := io.ReadAll(convResp.Body)
	_ = convResp.Body.Close()
	if convResp.StatusCode != http.StatusOK && convResp.StatusCode != http.StatusCreated {
		t.Fatalf("createConversation status=%d body=%s", convResp.StatusCode, string(rawConv))
	}
	var createdConv gen.Conversation
	if err := json.Unmarshal(rawConv, &createdConv); err != nil || createdConv.Id == nil || *createdConv.Id == "" {
		t.Fatalf("decode conversation: err=%v body=%s", err, string(rawConv))
	}
	convID := *createdConv.Id

	msgReq := gen.SendMessageJSONRequestBody{
		"blocks": []map[string]any{{"kind": "text", "text": "Hello from first slice!"}},
	}
	msgBody, _ := json.Marshal(msgReq)
	msgResp, err := localSrv.Client().Post(localSrv.URL+"/api/v1/conversations/"+convID+"/messages", "application/json", bytes.NewReader(msgBody))
	if err != nil {
		t.Fatalf("sendMessage: %v", err)
	}
	_, _ = io.Copy(io.Discard, msgResp.Body)
	_ = msgResp.Body.Close()
	if msgResp.StatusCode != http.StatusOK {
		t.Fatalf("sendMessage status=%d", msgResp.StatusCode)
	}
	runID := msgResp.Header.Get(botapi.HeaderRunID)
	if runID == "" {
		t.Fatal("sendMessage missing X-Hugo-Run-Id header")
	}

	// Stream run events over SSE and verify frames arrive.
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, localSrv.URL+"/api/v1/runs/"+runID+"/events?cursor=0", nil)
	sseReq.Header.Set("Accept", "text/event-stream")
	sseResp, err := localSrv.Client().Do(sseReq)
	if err != nil {
		t.Fatalf("GET run events SSE: %v", err)
	}
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		_ = sseResp.Body.Close()
		t.Fatalf("SSE stream status=%d ct=%q", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}
	sseEvents := 0
	var sseBuf strings.Builder
	sc := bufio.NewScanner(sseResp.Body)
	for sc.Scan() {
		line := sc.Text()
		sseBuf.WriteString(line)
		sseBuf.WriteByte('\n')
		if strings.HasPrefix(line, "event:") {
			sseEvents++
		}
	}
	_ = sseResp.Body.Close()
	if sseEvents == 0 || !strings.Contains(sseBuf.String(), "First slice bot online and ready.") {
		t.Fatalf("unexpected SSE stream (events=%d): %s", sseEvents, sseBuf.String())
	}
	steps = append(steps, ScenarioStep{
		Name:   "chat_with_streaming",
		Passed: true,
		Detail: map[string]any{"conversation_id": convID, "run_id": runID, "sse_events": sseEvents},
	})

	// --- Step 3 & 4: Browse in a Docker computer with an approval answered by second client via cloud tunnel ---
	dockerProvider := computerfake.NewProvider(
		computerfake.WithClock(computerfake.NewClock(now)),
	)
	compRepo := corefakes.NewMemoryRepo[computers.Computer](func(c computers.Computer) string { return c.ID })
	compBus := corefakes.NewMemoryBus(clk)
	lifeMgr, err := lifecycle.NewManager(lifecycle.Config{
		Providers: []ports.Provider{dockerProvider},
		Repo:      compRepo,
		Bus:       compBus,
		Clock:     clk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("lifecycle.NewManager: %v", err)
	}
	t.Cleanup(func() { _ = lifeMgr.Close() })

	const dockerCompID = "01J0SLICE00000000000C0MP01"
	boxRef, err := dockerProvider.Create(acctCtx, ports.Spec{
		Size:   ports.ComputerSizeStandard,
		Region: "local",
		Labels: map[string]string{
			lifecycle.LabelManaged:    "true",
			lifecycle.LabelAccountID:  acmeAccountID,
			lifecycle.LabelComputerID: dockerCompID,
			"backend":                 "docker",
		},
	})
	if err != nil {
		t.Fatalf("dockerProvider.Create: %v", err)
	}
	if err := dockerProvider.Stop(acctCtx, *boxRef); err != nil {
		t.Fatalf("dockerProvider.Stop: %v", err)
	}
	comp := computers.Computer{
		ID:           dockerCompID,
		AccountID:    acmeAccountID,
		Name:         "Slice Docker Box",
		Provider:     boxRef.Provider,
		ProviderRef:  strPtr(boxRef.ProviderRef),
		Size:         string(ports.ComputerSizeStandard),
		Region:       strPtr(boxRef.Region),
		State:        string(ports.StateStopped),
		Role:         "dedicated",
		LastActiveAt: &now,
		CreatedAt:    now,
	}
	if err := compRepo.Put(acctCtx, comp); err != nil {
		t.Fatalf("compRepo.Put: %v", err)
	}
	if _, err := lifeMgr.Wake(acctCtx, comp.ID); err != nil {
		t.Fatalf("lifeMgr.Wake(docker computer): %v", err)
	}
	comp, err = compRepo.Get(acctCtx, comp.ID)
	if err != nil || comp.State != string(ports.StateRunning) {
		t.Fatalf("docker computer state = %q (err=%v), want running", comp.State, err)
	}

	// Ensure a valid tool_calls FK row exists for the SQLite approvals table when
	// cards.Service persists the open approval card.
	const browserToolCallID = "01J0SLICE00000000000TC0001"
	if _, err := sqliteStore.DB().ExecContext(ctx,
		`INSERT INTO tool_calls (id, account_id, run_id, tool, kind, args, decision) VALUES (?, ?, ?, 'browser_click', 'send', '{}', 'ask')`,
		browserToolCallID, acmeAccountID, runID,
	); err != nil {
		t.Fatalf("insert tool_call row: %v", err)
	}

	browserSess := newSliceBrowserSession()
	taintTracker := taint.New()
	snapSvc := snapshot.NewService(snapshot.Config{Taint: taintTracker})
	pol := polengine.New()
	actSvc := actions.NewService(actions.Config{
		Snapshots:    snapSvc,
		Policy:       pol,
		Approvals:    cardSvc,
		Audit:        actions.NewPolicyAuditAdapter(auditRec),
		TaintTracker: taintTracker,
	})

	browserTarget := actions.Target{
		AccountID:      acmeAccountID,
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
		CallID:         browserToolCallID,
		Origin:         "user",
		Mode:           ports.PolicyModeFull,
		BrowserID:      comp.ID,
		BrowserSession: browserSess,
	}

	if _, err := actSvc.Navigate(acctCtx, browserTarget, actions.NavigateRequest{
		URL: "https://hugo.localtest.me/fake/sites/crm",
	}); err != nil {
		t.Fatalf("browser navigate in docker computer: %v", err)
	}
	snap, err := actSvc.CaptureSnapshot(acctCtx, browserTarget, snapshot.Options{})
	if err != nil || len(snap.Nodes) == 0 {
		t.Fatalf("browser snapshot: err=%v nodes=%d", err, len(snap.Nodes))
	}
	var quoteRef string
	for _, n := range snap.Nodes {
		if n.Name == "Send Customer Quote" {
			quoteRef = n.Ref
			break
		}
	}
	if quoteRef == "" {
		t.Fatalf("Send Customer Quote ref not found in snapshot: %+v", snap.Nodes)
	}

	// Execute the sensitive click in PolicyModeAsk; policy.Decide returns ask and
	// cards.Service parks waiting for a human answer from the second client.
	clickTarget := browserTarget
	clickTarget.Mode = ports.PolicyModeAsk
	clickDone := make(chan error, 1)
	go func() {
		_, cErr := actSvc.Click(acctCtx, clickTarget, actions.ClickRequest{
			Ref:         quoteRef,
			ButtonLabel: "Send Customer Quote",
		})
		clickDone <- cErr
	}()

	// Second client reads conversation & pending approval THROUGH THE CLOUD TUNNEL,
	// then answers allow_once through the tunnel.
	tunnelDo := func(method, path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(body))
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Accept", "application/json")
		rCtx := ports.WithAccount(ctx, acmeAccountID)
		rCtx = enforcer.WithPrincipal(rCtx, enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
			Email:     acmeOwnerEmail,
		})
		rec := httptest.NewRecorder()
		if fErr := fwd.Forward(rec, req.WithContext(rCtx), acmeHostDevID); fErr != nil {
			t.Fatalf("cloud tunnel forward %s %s: %v", method, path, fErr)
		}
		return rec
	}

	// Read messages from the second client via cloud tunnel.
	msgListRec := tunnelDo(http.MethodGet, "/api/v1/conversations/"+convID+"/messages", nil)
	if msgListRec.Code != http.StatusOK {
		t.Fatalf("second client listMessages via tunnel status=%d body=%s", msgListRec.Code, msgListRec.Body.String())
	}
	if !strings.Contains(msgListRec.Body.String(), "First slice bot online and ready.") {
		t.Fatalf("second client did not see streamed assistant reply: %s", msgListRec.Body.String())
	}

	// Poll open approvals via the cloud tunnel until the parked browser click card appears.
	var openApprovalID string
	var lastListCode int
	var lastListBody string
	pollDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(pollDeadline) {
		select {
		case cErr := <-clickDone:
			t.Fatalf("browser click finished before approval was answered: err=%v", cErr)
		default:
		}
		listRec := tunnelDo(http.MethodGet, "/api/v1/approvals?status=open", nil)
		lastListCode = listRec.Code
		lastListBody = listRec.Body.String()
		if listRec.Code == http.StatusOK {
			var page struct {
				Items []gen.Approval `json:"items"`
			}
			if err := json.Unmarshal(listRec.Body.Bytes(), &page); err == nil && len(page.Items) > 0 && page.Items[0].Id != nil {
				openApprovalID = *page.Items[0].Id
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if openApprovalID == "" {
		t.Fatalf("timed out waiting for open approval card via cloud tunnel (last status=%d body=%s)", lastListCode, lastListBody)
	}

	ansBody, _ := json.Marshal(gen.AnswerApprovalJSONRequestBody{
		"answer": "allow_once",
		"note":   "Approved from second client through cloud tunnel",
	})
	ansRec := tunnelDo(http.MethodPost, "/api/v1/approvals/"+openApprovalID+"/answer", ansBody)
	if ansRec.Code != http.StatusOK {
		t.Fatalf("second client answerApproval via tunnel status=%d body=%s", ansRec.Code, ansRec.Body.String())
	}

	select {
	case cErr := <-clickDone:
		if cErr != nil {
			t.Fatalf("parked docker browser click failed after approval: %v", cErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for parked docker browser click to resume after approval")
	}
	if browserSess.clickCount("nat_send_quote") != 1 {
		t.Fatalf("Send Customer Quote click count = %d, want 1", browserSess.clickCount("nat_send_quote"))
	}

	steps = append(steps,
		ScenarioStep{
			Name:   "browse_docker_computer_with_approval",
			Passed: true,
			Detail: map[string]any{"computer_id": comp.ID, "provider": "docker", "approval_id": openApprovalID},
		},
		ScenarioStep{
			Name:   "second_client_read_and_answer_via_cloud",
			Passed: true,
			Detail: map[string]any{"device_id": acmeHostDevID, "approval_id": openApprovalID},
		},
	)

	// --- Step 5: Add an MCP server by paste and call a fixture tool ---
	fixturePastePath := filepath.Join(repoRootDir(t), "fixtures", "data", "mcp", "pastes", "08-url-streamable-http.txt")
	fixturePasteRaw, err := os.ReadFile(fixturePastePath)
	if err != nil {
		t.Fatalf("read fixture paste %s: %v", fixturePastePath, err)
	}
	if fixtureParsed, err := paste.Parse(string(fixturePasteRaw)); err != nil || len(fixtureParsed.Drafts) != 1 {
		t.Fatalf("paste.Parse fixture failed: err=%v res=%+v", err, fixtureParsed)
	}

	fakeMCPSrv := httptest.NewServer(fakemcp.NewHandlerWithConfig(fakemcp.Config{MountPrefix: "/fake/mcp"}))
	t.Cleanup(fakeMCPSrv.Close)

	pastedRes, err := paste.Parse(fakeMCPSrv.URL + "/fake/mcp\n")
	if err != nil || len(pastedRes.Drafts) != 1 {
		t.Fatalf("paste.Parse local fake MCP URL failed: err=%v res=%+v", err, pastedRes)
	}
	mcpRepo := corefakes.NewMemoryRepo[mcpskills.MCPServer](
		func(s mcpskills.MCPServer) string { return s.ID },
		corefakes.WithVersionCheck[mcpskills.MCPServer](func(s mcpskills.MCPServer) int64 { return s.Version }),
	)
	mcpMgr := mcpregistry.NewManager(mcpregistry.WithRepo(mcpRepo), mcpregistry.WithClock(clk))
	draftCfg := pastedRes.Drafts[0].Config
	draftCfg.Name = "pasted-fixture-mcp"
	draftCfg.Enabled = true
	savedMCP, err := mcpMgr.Create(acctCtx, draftCfg)
	if err != nil {
		t.Fatalf("mcpMgr.Create: %v", err)
	}
	mcpSess, err := mcphttp.Connect(ctx, savedMCP, mcphttp.WithHTTPClient(fakeMCPSrv.Client()))
	if err != nil {
		t.Fatalf("mcphttp.Connect: %v", err)
	}
	t.Cleanup(func() { _ = mcpSess.Close() })
	tools, err := mcpSess.Tools(ctx)
	if err != nil || len(tools) == 0 {
		t.Fatalf("mcpSess.Tools: err=%v count=%d", err, len(tools))
	}
	echoRes, err := mcpSess.Call(ctx, "echo", map[string]any{"text": "hello-mcp-paste"})
	if err != nil || len(echoRes.Content) == 0 || !strings.Contains(echoRes.Content[0].Text, "hello-mcp-paste") {
		t.Fatalf("mcpSess.Call(echo): err=%v res=%+v", err, echoRes)
	}
	steps = append(steps, ScenarioStep{
		Name:   "add_mcp_server_by_paste",
		Passed: true,
		Detail: map[string]any{"server_id": savedMCP.ID, "transport": savedMCP.Transport, "tools": len(tools)},
	})

	// --- Step 6: Queue while offline, then reconnect and drain with notification ---
	closeTunnel()

	offlineBus := corefakes.NewMemoryBus(clk)
	pushFake := miscfakes.NewPush()
	botsRepo := corefakes.NewMemoryRepo[botsstore.Bot](func(b botsstore.Bot) string { return b.ID })
	convsRepo := corefakes.NewMemoryRepo[botsstore.Conversation](func(c botsstore.Conversation) string { return c.ID })
	runsRepo := corefakes.NewMemoryRepo[botsstore.Run](func(r botsstore.Run) string { return r.ID })
	leasesRepo := corefakes.NewMemoryRepo[devicesstore.BotLease](func(l devicesstore.BotLease) string { return l.BotID })
	devsRepo := corefakes.NewMemoryRepo[devicesstore.Device](func(d devicesstore.Device) string { return d.ID })
	pushTokensRepo := corefakes.NewMemoryRepo[corestore.PushToken](func(p corestore.PushToken) string { return p.ID })
	idemRepo := corefakes.NewMemoryRepo(httpx.IdempotencyRecordID, corefakes.WithClone(httpx.CloneIdempotencyRecord))

	_ = devsRepo.Put(acctCtx, devicesstore.Device{ID: acmeHostDevID, AccountID: acmeAccountID, Name: "acme-host-01", Kind: devicesstore.DeviceKindDesktop})
	_ = botsRepo.Put(acctCtx, botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: botName, Placement: forward.PlacementHost})
	_ = convsRepo.Put(acctCtx, botsstore.Conversation{ID: convID, AccountID: acmeAccountID, BotID: strPtr(botID), Kind: "direct"})
	_ = leasesRepo.Put(acctCtx, devicesstore.BotLease{BotID: botID, AccountID: acmeAccountID, DeviceID: acmeHostDevID, Fence: 1, ExpiresAt: now.Add(-time.Minute)})
	_ = pushTokensRepo.Put(acctCtx, corestore.PushToken{ID: "01J0SLICEPUSH0000000000001", AccountID: acmeAccountID, UserID: acmeOwnerID, Platform: "web", Token: "fake-push-tok-1"})

	resolver, err := forward.NewTargetResolver(forward.TargetResolverConfig{
		Bots:      botsRepo,
		Leases:    leasesRepo,
		Devices:   devsRepo,
		Computers: compRepo,
		Online:    forward.OnlineCheckerFunc(func(_ context.Context, _, _ string) bool { return false }),
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewTargetResolver: %v", err)
	}
	offlineFwd, err := forward.New(forward.Config{
		Sessions:       tunnelhub.NewRegistry(),
		TargetResolver: resolver,
		Clock:          clk,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("offline forward.New: %v", err)
	}
	notifier, err := offline.NewNotifier(offline.NotifierConfig{
		Bus:        offlineBus,
		Push:       pushFake,
		PushTokens: pushTokensRepo,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("offline.NewNotifier: %v", err)
	}
	cmdStore := commands.NewMemoryStore(clk)
	cmdQueue, err := commands.NewQueue(commands.QueueConfig{
		Store:             cmdStore,
		Bus:               offlineBus,
		Clock:             clk,
		Logger:            logger,
		DrainPollInterval: 10 * time.Millisecond,
		OnAck:             notifier.OnAck,
	})
	if err != nil {
		t.Fatalf("commands.NewQueue: %v", err)
	}
	offlineQueue, err := offline.NewQueue(offline.QueueConfig{
		Forwarder:       offlineFwd,
		Commands:        cmdQueue,
		TargetResolver:  resolver,
		Bots:            botsRepo,
		Conversations:   convsRepo,
		Runs:            runsRepo,
		Computers:       compRepo,
		Devices:         devsRepo,
		IdempotencyRepo: idemRepo,
		Notifier:        notifier,
		Clock:           clk,
		Logger:          logger,
	})
	if err != nil {
		t.Fatalf("offline.NewQueue: %v", err)
	}

	deliveredSub, err := offlineBus.Subscribe(ctx, offline.EventTypeMessageDelivered)
	if err != nil {
		t.Fatalf("Subscribe(message.delivered): %v", err)
	}
	t.Cleanup(func() { _ = deliveredSub.Unsubscribe() })

	offRouter := chi.NewRouter()
	offRouter.With(offlineQueue.Middleware()).Post("/api/v1/conversations/{conversationId}/messages", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("offline middleware should intercept and queue rather than invoke handler")
	})

	offReq := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/conversations/"+convID+"/messages",
		strings.NewReader(`{"text":"Queued while host is offline"}`),
	).WithContext(enforcer.WithPrincipal(acctCtx, enforcer.Principal{
		Subject:   enforcer.SubjectForUser(acmeOwnerID),
		UserID:    acmeOwnerID,
		AccountID: acmeAccountID,
	}))
	offReq.Header.Set("Content-Type", "application/json")
	offReq.Header.Set(httpx.HeaderIdempotencyKey, "e2e-slice-offline-msg-1")
	offRec := httptest.NewRecorder()
	offRouter.ServeHTTP(offRec, offReq)
	if offRec.Code != http.StatusAccepted {
		t.Fatalf("offline sendMessage status = %d, want 202; body=%s", offRec.Code, offRec.Body.String())
	}
	if offRec.Header().Get(offline.HeaderQueued) != "true" || offRec.Header().Get(offline.HeaderCommandCSeq) != "1" {
		t.Fatalf("unexpected offline headers: queued=%q cseq=%q", offRec.Header().Get(offline.HeaderQueued), offRec.Header().Get(offline.HeaderCommandCSeq))
	}

	// Simulate reconnect: claim & ack the queued command and confirm late delivery event + push.
	pending, err := cmdQueue.ListUnacked(acctCtx, acmeHostDevID, 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("ListUnacked: err=%v len=%d", err, len(pending))
	}
	if _, err := cmdQueue.HandleAck(acctCtx, acmeAccountID, acmeHostDevID, commands.CommandAck{
		DeviceID:  acmeHostDevID,
		AccountID: acmeAccountID,
		CSeq:      pending[0].CSeq,
		Status:    ports.CommandStatusApplied,
		AppliedAt: clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("cmdQueue.HandleAck: %v", err)
	}
	select {
	case <-deliveredSub.Messages():
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for message.delivered event after offline drain")
	}
	pushDeadline := time.Now().Add(2 * time.Second)
	for len(pushFake.Sent()) == 0 && time.Now().Before(pushDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(pushFake.Sent()) == 0 {
		t.Fatal("expected >=1 push notification after offline command drain, got 0")
	}
	steps = append(steps, ScenarioStep{
		Name:   "queue_while_offline_and_drain",
		Passed: true,
		Detail: map[string]any{"status": offRec.Code, "cseq": pending[0].CSeq, "pushes": len(pushFake.Sent())},
	})

	// --- Step 7: Verify intact audit_events hash chain ---
	if err := apprStore.AuditChain().Verify(acctCtx, acmeAccountID); err != nil {
		t.Fatalf("AuditChain.Verify failed on intact slice chain: %v", err)
	}
	auditPage, err := apprStore.AuditEvents().List(acctCtx, ports.ListOpts{Limit: 100})
	if err != nil || len(auditPage.Items) == 0 {
		t.Fatalf("expected non-empty audit_events rows: err=%v count=%d", err, len(auditPage.Items))
	}
	steps = append(steps, ScenarioStep{
		Name:   "verify_audit_chain",
		Passed: true,
		Detail: map[string]any{"audit_rows": len(auditPage.Items)},
	})

	return ScenarioEvidence{
		AccountID: acmeAccountID,
		Persona:   acmeOwnerEmail,
		Passed:    true,
		Steps:     steps,
	}
}

// TestVerE2ECore_AC2_TamperedAuditChainFailsVerification verifies VER-E2E-CORE AC-2:
// Given the audit chain is broken by a manual row edit in the test, when the
// slice verifies the chain, then verification fails with ErrAuditChainBroken.
func TestVerE2ECore_AC2_TamperedAuditChainFailsVerification(t *testing.T) {
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acmeAccountID)
	now := time.Date(2026, 12, 13, 11, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	logger := newE2ELogger(io.Discard)

	dbPath := filepath.Join(t.TempDir(), "slice-tamper.db")
	sqliteStore, err := botapp.OpenSQLiteStore(ctx, dbPath, logger)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = sqliteStore.Close() })

	apprStore, err := approvalsstore.Open(approvalsstore.DialectSQLite, sqliteStore.DB(), approvalsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("approvalsstore.Open: %v", err)
	}
	rec := audit.New(apprStore.AuditChain(), audit.WithClock(clk), audit.WithLogger(logger))

	// Append three chained first-slice audit rows.
	var rowIDs []string
	for i, tool := range []string{"browser_navigate", "browser_click", "approval_answer"} {
		clk.Advance(time.Second)
		ev, err := rec.Record(acctCtx, audit.Entry{
			AccountID: acmeAccountID,
			Actor:     acmeOwnerEmail,
			BotID:     acmeAtlasBotID,
			Tool:      tool,
			Kind:      "send",
			Target:    fmt.Sprintf("https://hugo.localtest.me/fake/sites/crm#step-%d", i+1),
			Outcome:   "allow",
		})
		if err != nil {
			t.Fatalf("Record audit row %d: %v", i, err)
		}
		rowIDs = append(rowIDs, ev.ID)
	}

	// Precondition: intact chain verifies cleanly.
	if err := apprStore.AuditChain().Verify(acctCtx, acmeAccountID); err != nil {
		t.Fatalf("pre-tamper AuditChain.Verify failed: %v", err)
	}

	// Manual row edit tampering the middle row's outcome directly in SQLite.
	tamperedID := rowIDs[1]
	res, err := sqliteStore.DB().ExecContext(ctx,
		`UPDATE audit_events SET outcome = 'tampered_by_attacker' WHERE account_id = ? AND id = ?`,
		acmeAccountID, tamperedID,
	)
	if err != nil {
		t.Fatalf("manual row tamper UPDATE: %v", err)
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		t.Fatalf("expected 1 tampered row, got %d", affected)
	}

	// Verification MUST fail naming the tampered row and ErrAuditChainBroken.
	verifyErr := apprStore.AuditChain().Verify(acctCtx, acmeAccountID)
	if verifyErr == nil {
		t.Fatal("expected AuditChain.Verify to fail after manual row edit, got nil")
	}
	if !errors.Is(verifyErr, approvalsstore.ErrAuditChainBroken) {
		t.Fatalf("verify error = %v, want ErrAuditChainBroken", verifyErr)
	}
	var chainErr *approvalsstore.ChainVerifyError
	if !errors.As(verifyErr, &chainErr) {
		t.Fatalf("expected *approvalsstore.ChainVerifyError, got %T: %v", verifyErr, verifyErr)
	}
	if chainErr.EventID != tamperedID || chainErr.Reason != "hash mismatch" {
		t.Fatalf("unexpected ChainVerifyError: event=%q (want %q) reason=%q", chainErr.EventID, tamperedID, chainErr.Reason)
	}
}
