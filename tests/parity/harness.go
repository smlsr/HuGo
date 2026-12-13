package parity

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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
	"go.yaml.in/yaml/v3"

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	approvalsapi "github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	memoryapi "github.com/hugo-ai/hugo/internal/cloud/api/memory"
	routinesapi "github.com/hugo-ai/hugo/internal/cloud/api/routines"
	skillsapi "github.com/hugo-ai/hugo/internal/cloud/api/skills"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	capabilitiesstore "github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tunnel/forward"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	parityAccountID       = "01J0000000000000000000ACME"
	parityActorID         = "01J00000000000000000ACME01"
	parityActorEmail      = "owner@acme.test"
	parityActorRole       = "owner"
	parityDeviceID        = "01J0SEED000000000000DEV001"
	parityApprovalID      = "01J0SEED000000000000APR001"
	parityCloudApprovalID = "01J0SEED000000000000APR002"
)

// ParityCase represents one entry in tests/parity/cases.yaml.
type ParityCase struct {
	ID             string            `yaml:"id"`
	Domain         string            `yaml:"domain"`
	OperationID    string            `yaml:"operationId"`
	Method         string            `yaml:"method"`
	Path           string            `yaml:"path"`
	Headers        map[string]string `yaml:"headers,omitempty"`
	Body           any               `yaml:"body,omitempty"`
	ExpectedStatus int               `yaml:"expected_status"`
	Capture        map[string]string `yaml:"capture,omitempty"`
}

// ParityCatalog matches the top-level schema of tests/parity/cases.yaml.
type ParityCatalog struct {
	Cases []ParityCase `yaml:"cases"`
}

// LoadCases reads and validates tests/parity/cases.yaml.
func LoadCases(path string) ([]ParityCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read parity cases %s: %w", path, err)
	}
	var cat ParityCatalog
	if err := yaml.Unmarshal(raw, &cat); err != nil {
		return nil, fmt.Errorf("parse parity cases %s: %w", path, err)
	}
	if len(cat.Cases) == 0 {
		return nil, fmt.Errorf("parity catalog %s has no cases", path)
	}
	return cat.Cases, nil
}

// StackConfig configures live-stack parity mode when HUGO_STACK_URL is set.
type StackConfig struct {
	CloudBaseURL    string
	HugodBaseURL    string
	CloudToken      string
	HugodToken      string
	BearerToken     string
	ReadApprovalID  string
	LocalApprovalID string
	CloudApprovalID string
}

// StackConfigFromEnv resolves live stack URLs when HUGO_STACK_URL is set.
func StackConfigFromEnv() (StackConfig, bool) {
	cloudURL := strings.TrimRight(strings.TrimSpace(os.Getenv("HUGO_STACK_URL")), "/")
	if cloudURL == "" {
		return StackConfig{}, false
	}
	hugodURL := strings.TrimRight(strings.TrimSpace(os.Getenv("HUGO_HUGOD_URL")), "/")
	if hugodURL == "" {
		hugodURL = "http://" + botapp.DefaultListenAddr
	}
	cloudTok := strings.TrimSpace(os.Getenv("HUGO_STACK_TOKEN"))
	hugodTok := strings.TrimSpace(os.Getenv("HUGO_HUGOD_TOKEN"))
	if hugodTok == "" {
		hugodTok = cloudTok
	}
	readApr := strings.TrimSpace(os.Getenv("HUGO_APPROVAL_ID"))
	if readApr == "" {
		readApr = parityApprovalID
	}
	localApr := strings.TrimSpace(os.Getenv("HUGO_LOCAL_APPROVAL_ID"))
	if localApr == "" {
		localApr = parityApprovalID
	}
	cloudApr := strings.TrimSpace(os.Getenv("HUGO_CLOUD_APPROVAL_ID"))
	if cloudApr == "" {
		cloudApr = parityCloudApprovalID
	}
	return StackConfig{
		CloudBaseURL:    cloudURL,
		HugodBaseURL:    hugodURL,
		CloudToken:      cloudTok,
		HugodToken:      hugodTok,
		BearerToken:     cloudTok,
		ReadApprovalID:  readApr,
		LocalApprovalID: localApr,
		CloudApprovalID: cloudApr,
	}, true
}

// EntryPoint invokes one HTTP request against either hugod local API or
// hugo-cloud (through the tunnel).
type EntryPoint interface {
	Do(ctx context.Context, method, path string, headers map[string]string, body []byte) (ParityResponse, error)
	Vars() map[string]string
}

// --- Real Hermetic Dual-Instance Harness (Local hugod vs Tunnel-Forwarded Cloud) ---

type parityNode struct {
	handler http.Handler
	vars    map[string]string
}

type staticClock struct{ now time.Time }

func (c staticClock) Now() time.Time                         { return c.now }
func (c staticClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type fixedIDSeq struct {
	mu      sync.Mutex
	counter int
}

func (f *fixedIDSeq) next(prefix string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counter++
	// Valid 26-char Crockford base32 ULID deterministic per instance.
	return fmt.Sprintf("01JPAR%04s%016d", strings.ToUpper(prefix), f.counter)
}

type memDeviceLookup struct {
	mu      sync.RWMutex
	devices map[string]devicesstore.Device
}

func (m *memDeviceLookup) put(d devicesstore.Device) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.devices == nil {
		m.devices = make(map[string]devicesstore.Device)
	}
	m.devices[d.ID] = d
}

func (m *memDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (devicesstore.Device, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d, ok := m.devices[deviceID]
	if !ok {
		return devicesstore.Device{}, ports.ErrNotFound
	}
	return d, nil
}

type yamuxListener struct {
	ymx *yamux.Session
}

func (l *yamuxListener) Accept() (net.Conn, error) { return l.ymx.Accept() }
func (l *yamuxListener) Close() error              { return l.ymx.Close() }
func (l *yamuxListener) Addr() net.Addr            { return l.ymx.Addr() }

type routineBotReader struct {
	bots ports.BotRepo[botsstore.Bot]
}

func (r routineBotReader) Get(ctx context.Context, id string) (botsstore.Bot, error) {
	return r.bots.Get(ctx, id)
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

func newRealCasbinEnforcer(t *testing.T) *enforcer.Enforcer {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "casbin.db")
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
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
	if _, err := enf.AddGroupingPolicy(ctx, "user:"+parityActorID, "role:"+parityActorRole, "acct:"+parityAccountID); err != nil {
		t.Fatalf("add grouping policy: %v", err)
	}
	return enf
}

func buildParityNode(t *testing.T, label string) *parityNode {
	t.Helper()
	ctx := context.Background()
	clk := staticClock{now: time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)}
	logger := telemetry.NewLogger(
		"hugod-parity-"+label,
		telemetry.WithLogOutput(io.Discard),
		telemetry.WithDisableOTelLogBridge(),
	)

	// Dedicated temp SQLite DB with full bot schema migrations so all 8 domains share one real database.
	dbPath := filepath.Join(t.TempDir(), "hugod-parity.db")
	sqliteStore, err := botapp.OpenSQLiteStore(ctx, dbPath, logger)
	if err != nil {
		t.Fatalf("OpenSQLiteStore(%s): %v", label, err)
	}
	t.Cleanup(func() { _ = sqliteStore.Close() })

	evLog, err := eventlog.New(ctx, sqliteStore.DB(), eventlog.Config{
		DeviceID: parityDeviceID,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("eventlog.New(%s): %v", label, err)
	}
	t.Cleanup(func() { _ = evLog.Close() })

	// Deterministic scripted fake engine driver for sendMessage / run execution.
	driver := enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
		Models: []ports.ModelInfo{{ID: "fake-default", DisplayName: "Fake Default"}},
		Scripts: []enginefake.Script{
			{
				Name: "default",
				Steps: []enginefake.ScriptStep{
					{Text: "Parity check complete."},
				},
			},
		},
	}))
	reg := registry.New()
	if err := reg.RegisterDriver("fake", driver); err != nil {
		t.Fatalf("register fake driver: %v", err)
	}

	botSrv, err := botapi.NewServer(ctx, botapi.Config{
		Store:            sqliteStore,
		Events:           evLog,
		Registry:         reg,
		DefaultAccountID: parityAccountID,
		DefaultModelRef:  registry.ModelRef{Engine: "fake", Model: "fake-default"},
		Clock:            clk,
		Logger:           logger,
	})
	if err != nil {
		t.Fatalf("botapi.NewServer(%s): %v", label, err)
	}
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = botSrv.Close(shutdownCtx)
	})

	enf := newRealCasbinEnforcer(t)

	// 1) Approvals store + local handler with one seeded pending approval card (with valid FK chain).
	apprStore, err := approvalsstore.Open(approvalsstore.DialectSQLite, sqliteStore.DB())
	if err != nil {
		t.Fatalf("approvalsstore.Open(%s): %v", label, err)
	}
	acctCtx := ports.WithAccount(ctx, parityAccountID)
	seedAt := clk.Now()
	seedTS := seedAt.UTC().Format(time.RFC3339Nano)
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, 1, 1, ?)`,
			[]any{"01J0SEED0000000000000B0T01", parityAccountID, "atlas", "Seeded Atlas bot", `{"main":{"engine":"fake","model":"fake-default"}}`, "local", "ask", seedTS},
		},
		{
			`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at) VALUES (?, ?, ?, 'direct', 'Seeded Conversation', ?)`,
			[]any{"01J0SEED000000000000C0NV01", parityAccountID, "01J0SEED0000000000000B0T01", seedTS},
		},
		{
			`INSERT INTO runs (id, account_id, conversation_id, bot_id, origin, status, fence, started_at) VALUES (?, ?, ?, ?, 'chat', 'waiting_approval', 1, ?)`,
			[]any{"01J0SEED000000000000RVN001", parityAccountID, "01J0SEED000000000000C0NV01", "01J0SEED0000000000000B0T01", seedTS},
		},
		{
			`INSERT INTO tool_calls (id, account_id, run_id, tool, kind, args, decision) VALUES (?, ?, ?, 'send_email', 'external_send', '{}', 'ask')`,
			[]any{"01J0SEED000000000000TC0001", parityAccountID, "01J0SEED000000000000RVN001"},
		},
	} {
		if _, err := sqliteStore.DB().ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("seed FK chain(%s): %v", label, err)
		}
	}
	if err := apprStore.Approvals().Put(acctCtx, approvalsstore.Approval{
		ID:         parityApprovalID,
		AccountID:  parityAccountID,
		RunID:      "01J0SEED000000000000RVN001",
		ToolCallID: "01J0SEED000000000000TC0001",
		Kind:       "external_send",
		Summary:    "Send parity test notice",
		Detail:     approvalsstore.JSONBytes(`{"to":"ops@acme.test"}`),
		Status:     approvalsstore.ApprovalStatusOpen,
		CreatedAt:  seedAt,
	}); err != nil {
		t.Fatalf("seed approval(%s): %v", label, err)
	}
	approvalsLocal, err := approvalsapi.NewLocalHandler(approvalsapi.LocalConfig{
		Repo:     apprStore.Approvals(),
		Enforcer: enf,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("approvalsapi.NewLocalHandler(%s): %v", label, err)
	}

	// 2) Routines store + local handler.
	routStore, err := routinesstore.New(routinesstore.DialectSQLite, sqliteStore.DB())
	if err != nil {
		t.Fatalf("routinesstore.New(%s): %v", label, err)
	}
	pcStore, err := prodcapstore.New(sqliteStore.DB(), prodcapstore.DialectSQLite)
	if err != nil {
		t.Fatalf("prodcapstore.New(%s): %v", label, err)
	}
	botsStore, err := botsstore.NewFromSQL(sqliteStore.DB(), botsstore.DialectSQLite)
	if err != nil {
		t.Fatalf("botsstore.NewFromSQL(%s): %v", label, err)
	}
	routinesLocal, err := routinesapi.NewLocalHandler(routinesapi.LocalConfig{
		Routines:  routStore.Routines(),
		Triggers:  routStore.Triggers(),
		Runs:      routStore.Runs(),
		Items:     routStore.Items(),
		Webhooks:  routStore.Webhooks(),
		Bots:      routineBotReader{bots: botsStore.Bots()},
		Workflows: pcStore.RoutineWorkflows(),
		Steps:     pcStore.RoutineSteps(),
		StepRuns:  pcStore.RoutineStepRuns(),
		Tx:        routStore,
		Clock:     clk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("routinesapi.NewLocalHandler(%s): %v", label, err)
	}

	// 3) Skills store + local handler.
	skillsStore, err := mcpskills.New(mcpskills.DialectSQLite, sqliteStore.DB())
	if err != nil {
		t.Fatalf("mcpskills.New(%s): %v", label, err)
	}
	capStore, err := capabilitiesstore.New(sqliteStore.DB(), capabilitiesstore.DialectSQLite)
	if err != nil {
		t.Fatalf("capabilitiesstore.New(%s): %v", label, err)
	}
	blobStore := fakes.NewMemoryBlobs(clk)
	idSeq := &fixedIDSeq{}
	skillsLocal, err := skillsapi.NewLocalHandler(skillsapi.Config{
		Skills:          skillsStore.Skills(),
		Revisions:       skillsStore.SkillRevisions(),
		Blobs:           blobStore,
		SkillFiles:      capStore.SkillFiles(),
		ScriptApprovals: capStore.SkillScriptApprovals(),
		Grants:          botsStore.BotGrants(),
		Bots:            botsStore.Bots(),
		Tx:              skillsStore,
		Clock:           clk,
		Logger:          logger,
		NewID:           func() string { return idSeq.next("SKIL") },
	})
	if err != nil {
		t.Fatalf("skillsapi.NewLocalHandler(%s): %v", label, err)
	}

	// 4) Memory store + handler.
	memFileStore, err := memstore.New(memstore.Config{
		MemoryFiles:      botsStore.MemoryFiles(),
		Journal:          botsStore.MemoryJournal(),
		BotRepo:          botsStore.Bots(),
		Tx:               botsStore,
		DefaultAccountID: parityAccountID,
		Clock:            clk,
		DataDir:          filepath.Join(t.TempDir(), "memory"),
	})
	if err != nil {
		t.Fatalf("memstore.New(%s): %v", label, err)
	}
	memoryHandler, err := memoryapi.NewHandler(memoryapi.Config{
		Store:       memFileStore,
		Bots:        botsStore.Bots(),
		MemoryFiles: botsStore.MemoryFiles(),
		Journal:     botsStore.MemoryJournal(),
		Tx:          botsStore,
		Enforcer:    enf,
		Clock:       clk,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("memoryapi.NewHandler(%s): %v", label, err)
	}

	// Compose all 8 OpenAPI domains onto one Chi router with shared identity & principal injection.
	var composite gen.ServerInterface = botSrv
	composite = approvalsapi.WrapLocalServer(composite, approvalsLocal)
	composite = routinesapi.WrapLocalServer(composite, routinesLocal)
	composite = skillsapi.WrapServer(composite, skillsLocal)
	composite = memoryapi.WrapServer(composite, memoryHandler)

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			ctx = ports.WithAccount(ctx, parityAccountID)
			ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
				Subject:   "user:" + parityActorID,
				UserID:    parityActorID,
				AccountID: parityAccountID,
				Email:     parityActorEmail,
			})
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	r.Use(botSrv.IdentityMiddleware())
	gen.HandlerWithOptions(composite, gen.ChiServerOptions{
		BaseRouter: r,
		ErrorHandlerFunc: func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
	})

	return &parityNode{
		handler: r,
		vars: map[string]string{
			"approval_id":        parityApprovalID,
			"answer_approval_id": parityApprovalID,
			"seed_run_id":        "01J0SEED000000000000RVN001",
		},
	}
}

func flattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, vals := range h {
		if len(vals) > 0 {
			out[strings.ToLower(k)] = vals[0]
		}
	}
	return out
}

type directEntryPoint struct {
	server *httptest.Server
	client *http.Client
	vars   map[string]string
	token  string
}

func (d *directEntryPoint) Vars() map[string]string { return d.vars }

func (d *directEntryPoint) Do(ctx context.Context, method, path string, headers map[string]string, body []byte) (ParityResponse, error) {
	req, err := http.NewRequestWithContext(ctx, method, d.server.URL+path, bytes.NewReader(body))
	if err != nil {
		return ParityResponse{}, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if d.token != "" {
		req.Header.Set("Authorization", "Bearer "+d.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return ParityResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return ParityResponse{}, err
	}
	decoded, err := DecodeJSONBody(raw)
	if err != nil {
		return ParityResponse{Status: resp.StatusCode, Raw: raw}, fmt.Errorf("decode JSON (%s %s status=%d): %w; body=%s", method, path, resp.StatusCode, err, string(raw))
	}
	return ParityResponse{Status: resp.StatusCode, Headers: flattenHeaders(resp.Header), Raw: raw, Body: decoded}, nil
}

type tunnelEntryPoint struct {
	fwd      *forward.Forwarder
	deviceID string
	vars     map[string]string
}

func (tp *tunnelEntryPoint) Vars() map[string]string { return tp.vars }

func (tp *tunnelEntryPoint) Do(ctx context.Context, method, path string, headers map[string]string, body []byte) (ParityResponse, error) {
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(body))
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	reqCtx := ports.WithAccount(ctx, parityAccountID)
	reqCtx = enforcer.WithPrincipal(reqCtx, enforcer.Principal{
		Subject:   "user:" + parityActorID,
		UserID:    parityActorID,
		AccountID: parityAccountID,
		Email:     parityActorEmail,
	})
	req = req.WithContext(reqCtx)

	rec := httptest.NewRecorder()
	if err := tp.fwd.Forward(rec, req, tp.deviceID); err != nil {
		return ParityResponse{}, fmt.Errorf("tunnel forward %s %s: %w", method, path, err)
	}
	raw := rec.Body.Bytes()
	decoded, err := DecodeJSONBody(raw)
	if err != nil {
		return ParityResponse{Status: rec.Code, Raw: raw}, fmt.Errorf("decode tunnel JSON (%s %s status=%d): %w; body=%s", method, path, rec.Code, err, string(raw))
	}
	return ParityResponse{Status: rec.Code, Headers: flattenHeaders(rec.Header()), Raw: raw, Body: decoded}, nil
}

type remoteEntryPoint struct {
	baseURL string
	token   string
	client  *http.Client
	vars    map[string]string
}

func (r *remoteEntryPoint) Vars() map[string]string { return r.vars }

func (r *remoteEntryPoint) Do(ctx context.Context, method, path string, headers map[string]string, body []byte) (ParityResponse, error) {
	req, err := http.NewRequestWithContext(ctx, method, r.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return ParityResponse{}, err
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if r.token != "" {
		req.Header.Set("Authorization", "Bearer "+r.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return ParityResponse{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return ParityResponse{}, err
	}
	decoded, err := DecodeJSONBody(raw)
	if err != nil {
		return ParityResponse{Status: resp.StatusCode, Raw: raw}, fmt.Errorf("decode remote JSON (%s %s status=%d): %w", method, path, resp.StatusCode, err)
	}
	return ParityResponse{Status: resp.StatusCode, Headers: flattenHeaders(resp.Header), Raw: raw, Body: decoded}, nil
}

// NewParityPair builds the dual entry points (hugod local vs hugo-cloud over tunnel).
// When HUGO_STACK_URL is set, it targets the live seeded stack; otherwise it boots
// two identical hermetic hugod instances with one connected through a real
// WebSocket + Ed25519 + yamux tunnel hub and cloud Forwarder.
func NewParityPair(t *testing.T) (localEP, cloudEP EntryPoint) {
	t.Helper()
	if cfg, ok := StackConfigFromEnv(); ok {
		client := &http.Client{Timeout: 15 * time.Second}
		return &remoteEntryPoint{
				baseURL: cfg.HugodBaseURL,
				token:   cfg.HugodToken,
				client:  client,
				vars: map[string]string{
					"approval_id":        cfg.ReadApprovalID,
					"answer_approval_id": cfg.LocalApprovalID,
					"seed_run_id":        "01J0SEED000000000000RVN001",
				},
			}, &remoteEntryPoint{
				baseURL: cfg.CloudBaseURL,
				token:   cfg.CloudToken,
				client:  client,
				vars: map[string]string{
					"approval_id":        cfg.ReadApprovalID,
					"answer_approval_id": cfg.CloudApprovalID,
					"seed_run_id":        "01J0SEED000000000000RVN001",
				},
			}
	}

	// Entry point A: direct local hugod HTTP server.
	localNode := buildParityNode(t, "local")
	localSrv := httptest.NewServer(localNode.handler)
	t.Cleanup(localSrv.Close)

	// Entry point B: identical hugod node connected over real WebSocket + Ed25519 + yamux tunnel.
	tunnelNode := buildParityNode(t, "cloud-tunnel")
	lookup := &memDeviceLookup{}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	ver := "0.1.0.0.dev"
	lookup.put(devicesstore.Device{
		ID:        parityDeviceID,
		AccountID: parityAccountID,
		Name:      "acme-host-01",
		Kind:      devicesstore.DeviceKindDesktop,
		PublicKey: pub,
		Version:   &ver,
		CreatedAt: time.Now().UTC(),
	})

	verifier := authdevices.NewVerifier(lookup, nil)
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   verifier,
		ServerName: "hugo.localtest.me",
		ReplicaID:  "parity-hub-1",
	})
	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", hub)
	hubSrv := httptest.NewServer(mux)
	t.Cleanup(func() {
		hubSrv.Close()
		_ = hub.Close()
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"
	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		Subprotocols: []string{tunnelhub.Subprotocol},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}

	_, rawChallenge, err := ws.Read(ctx)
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
	sig, err := authdevices.SignChallenge(priv, nonce, parityDeviceID, ch.ServerName)
	if err != nil {
		t.Fatalf("SignChallenge: %v", err)
	}
	authBytes, err := json.Marshal(tunnelhub.AuthFrame{
		Type:      "auth",
		DeviceID:  parityDeviceID,
		Signature: base64.StdEncoding.EncodeToString(sig),
		Version:   ver,
		Platform:  string(prodcap.PlatformHugod),
	})
	if err != nil {
		t.Fatalf("marshal auth: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, authBytes); err != nil {
		t.Fatalf("write auth: %v", err)
	}
	_, rawReady, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("read ready: %v", err)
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
	botHTTP := &http.Server{Handler: botapi.WithTunnelTransport(tunnelNode.handler)}
	go func() {
		_ = botHTTP.Serve(&yamuxListener{ymx: ymx})
	}()
	t.Cleanup(func() {
		_ = botHTTP.Close()
		_ = ymx.Close()
		_ = ws.Close(websocket.StatusNormalClosure, "parity_done")
		connCancel()
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sess, err := hub.Sessions().GetForAccount(parityAccountID, parityDeviceID); err == nil && sess != nil && !sess.IsClosed() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	enf := newRealCasbinEnforcer(t)
	ownerPerms, err := enf.AllowedPermissions(context.Background(), "user:"+parityActorID, "acct:"+parityAccountID)
	if err != nil {
		t.Fatalf("AllowedPermissions: %v", err)
	}
	cachedScopes := make([]string, 0, len(ownerPerms))
	for _, perm := range ownerPerms {
		cachedScopes = append(cachedScopes, perm.Obj+":"+perm.Act)
	}
	fwd, err := forward.New(forward.Config{
		Sessions: hub.Sessions(),
		ScopeResolver: func(_ context.Context, _ enforcer.Principal) ([]string, error) {
			return cachedScopes, nil
		},
	})
	if err != nil {
		t.Fatalf("forward.New: %v", err)
	}

	return &directEntryPoint{
			server: localSrv,
			client: localSrv.Client(),
			vars:   localNode.vars,
		}, &tunnelEntryPoint{
			fwd:      fwd,
			deviceID: parityDeviceID,
			vars:     tunnelNode.vars,
		}
}

func substituteVars(raw string, vars map[string]string) string {
	out := raw
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}
	return out
}

func marshalCaseBody(body any, vars map[string]string) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return []byte(substituteVars(string(raw), vars)), nil
}
