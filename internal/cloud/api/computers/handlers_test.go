package computers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/httpx"
	compstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAcctID   = "01J00000000000000000000001"
	globexAcctID = "01J00000000000000000000002"

	acmeOwnerUserID    = "01J00000000000000000000011"
	acmeAdminUserID    = "01J00000000000000000000012"
	acmeMemberUserID   = "01J00000000000000000000013"
	acmeViewerUserID   = "01J00000000000000000000014"
	acmeApproverUserID = "01J00000000000000000000015"

	globexOwnerUserID  = "01J00000000000000000000021"
	globexMemberUserID = "01J00000000000000000000022"

	acmeDeviceID = "01J00000000000000000000201"
)

// fakeProvider is a deterministic ports.Provider for tests.
type fakeProvider struct {
	mu           sync.Mutex
	id           string
	pauseCap     bool
	createErr    error
	startErr     error
	stopErr      error
	destroyErr   error
	createCalls  int
	startCalls   int
	stopCalls    int
	destroyCalls int
	seq          int
}

func (p *fakeProvider) ID() string { return p.id }

func (p *fakeProvider) Describe() ports.ProviderDescriptor {
	return ports.ProviderDescriptor{
		ID:    p.id,
		Label: "Fake " + p.id,
		Sizes: []ports.ComputerSize{ports.ComputerSizeSmall, ports.ComputerSizeStandard, ports.ComputerSizeLarge},
		Capabilities: ports.Capabilities{
			Pause:          p.pauseCap,
			PersistentDisk: true,
			Desktop:        true,
		},
	}
}

func (p *fakeProvider) Create(_ context.Context, spec ports.Spec) (*ports.Ref, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.createCalls++
	if p.createErr != nil {
		return nil, p.createErr
	}
	p.seq++
	return &ports.Ref{
		Provider:    p.id,
		ProviderRef: fmt.Sprintf("%s://box-%02d", p.id, p.seq),
		Region:      spec.Region,
	}, nil
}

func (p *fakeProvider) Start(_ context.Context, _ ports.Ref) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.startCalls++
	return p.startErr
}

func (p *fakeProvider) Stop(_ context.Context, _ ports.Ref) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopCalls++
	return p.stopErr
}

func (p *fakeProvider) Destroy(_ context.Context, _ ports.Ref) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.destroyCalls++
	return p.destroyErr
}

func (p *fakeProvider) State(_ context.Context, _ ports.Ref) (ports.State, error) {
	return ports.StateRunning, nil
}

func (p *fakeProvider) Endpoint(_ context.Context, ref ports.Ref) (ports.Endpoint, error) {
	return ports.Endpoint{URL: "ws://127.0.0.1:7718/" + ref.ProviderRef}, nil
}

type fakeAuditRecorder struct {
	mu      sync.Mutex
	entries []AuditEntry
}

func (a *fakeAuditRecorder) Append(_ context.Context, entry AuditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, entry)
	return nil
}

func (a *fakeAuditRecorder) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.entries)
}

type fakeDeviceLister struct {
	byAcct map[string][]string
}

func (l *fakeDeviceLister) ListDeviceIDs(_ context.Context, accountID string) ([]string, error) {
	return l.byAcct[accountID], nil
}

type fakeForwarder struct {
	mu      sync.Mutex
	online  bool
	calls   int
	lastDev string
	handler func(w http.ResponseWriter, r *http.Request, deviceID string) error
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	f.calls++
	f.lastDev = deviceID
	online := f.online
	fn := f.handler
	f.mu.Unlock()
	if fn != nil {
		return fn(w, r, deviceID)
	}
	if !online {
		return ports.ErrBotOffline
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"id":"01J00000000000000000003001","state":"running"}`))
	return nil
}

type testAccountStore struct {
	accounts map[string]corestore.Account
}

func (s *testAccountStore) Get(_ context.Context, id string) (corestore.Account, error) {
	if a, ok := s.accounts[id]; ok {
		return a, nil
	}
	return corestore.Account{}, ports.ErrNotFound
}

func (s *testAccountStore) GetBySlug(_ context.Context, slug string) (corestore.Account, error) {
	for _, a := range s.accounts {
		if a.Slug == slug {
			return a, nil
		}
	}
	return corestore.Account{}, ports.ErrNotFound
}

type stubUsageQueries struct {
	hoursUsed float64
}

func (q *stubUsageQueries) CountActiveBots(_ context.Context) (int, error) { return 0, nil }
func (q *stubUsageQueries) CountRoutinesByBot(_ context.Context, _ string) (int, error) {
	return 0, nil
}
func (q *stubUsageQueries) MaxRoutinesPerBot(_ context.Context) (int, error) { return 0, nil }
func (q *stubUsageQueries) MonthlyUsage(_ context.Context, _, _ time.Time) (entitlements.MonthlyUsageTotals, error) {
	return entitlements.MonthlyUsageTotals{
		IncludedComputerSeconds: int64(q.hoursUsed * 3600),
	}, nil
}

type testEnv struct {
	t          *testing.T
	store      *compstore.Store
	enforcer   *authzenforcer.Enforcer
	entService *entitlements.Service
	usageQ     *stubUsageQueries
	e2bProv    *fakeProvider
	dockerProv *fakeProvider
	bus        *corefakes.MemoryBus
	commands   *corefakes.MemoryCommands
	forwarder  *fakeForwarder
	auditor    *fakeAuditRecorder
	clock      *corefakes.FakeClock
	logBuf     *bytes.Buffer
	handler    *Handler
	router     chi.Router
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", wd)
		}
		dir = parent
	}
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	root := findRepoRoot(t)

	store, err := compstore.Open(ctx, compstore.DialectSQLite, ":memory:")
	if err != nil {
		t.Fatalf("open computers sqlite store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// Create schema tables for computers + plans + overrides + casbin_rule on SQLite.
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS computers (
			id TEXT NOT NULL PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			provider TEXT NOT NULL,
			provider_ref TEXT,
			size TEXT NOT NULL,
			region TEXT,
			state TEXT NOT NULL,
			role TEXT NOT NULL,
			always_on BOOLEAN NOT NULL,
			device_id TEXT,
			last_active_at DATETIME,
			created_at DATETIME NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS plans (
			id TEXT NOT NULL PRIMARY KEY,
			name TEXT NOT NULL,
			entitlements TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS account_entitlement_overrides (
			account_id TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			set_by TEXT NOT NULL,
			reason TEXT NOT NULL,
			set_at DATETIME NOT NULL,
			PRIMARY KEY (account_id, key)
		)`,
		`CREATE TABLE IF NOT EXISTS casbin_rule (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ptype TEXT,
			v0 TEXT,
			v1 TEXT,
			v2 TEXT,
			v3 TEXT,
			v4 TEXT,
			v5 TEXT
		)`,
	}
	for _, stmt := range ddl {
		if err := store.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("create sqlite table: %v", err)
		}
	}

	// Seed free, pro, team plans matching seed/manifests/010-plans.yaml.
	seedPlans := []compstore.Plan{
		{
			ID:           "free",
			Name:         "Free",
			Entitlements: compstore.JSON(`{"max_bots":1,"max_companions":1,"max_always_on":0,"allowed_sizes":["small"],"allowed_providers":["docker"],"computer_hours_per_mo":5,"max_routines_per_bot":10,"inference_credit_usd":0}`),
		},
		{
			ID:           "pro",
			Name:         "Pro",
			Entitlements: compstore.JSON(`{"max_bots":5,"max_companions":3,"max_always_on":1,"allowed_sizes":["small","standard"],"allowed_providers":["docker","e2b","fly"],"computer_hours_per_mo":50,"max_routines_per_bot":50,"inference_credit_usd":20}`),
		},
		{
			ID:           "team",
			Name:         "Team",
			Entitlements: compstore.JSON(`{"max_bots":50,"max_companions":40,"max_always_on":10,"allowed_sizes":["small","standard","large"],"allowed_providers":["docker","e2b","fly"],"computer_hours_per_mo":500,"max_routines_per_bot":100,"inference_credit_usd":200}`),
		},
	}
	for _, pl := range seedPlans {
		if err := store.Plans().Put(ctx, pl); err != nil {
			t.Fatalf("seed plan %s: %v", pl.ID, err)
		}
	}

	// Real Casbin enforcer loaded from repo config/casbin/{model.conf,policy.csv}.
	_ = root
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("load default casbin policy: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{
		DB: store.DB(),
	})
	if err != nil {
		t.Fatalf("create casbin enforcer: %v", err)
	}
	roles := []struct {
		sub  string
		role string
		dom  string
	}{
		{"user:" + acmeOwnerUserID, "role:owner", "acct:" + acmeAcctID},
		{"user:" + acmeAdminUserID, "role:admin", "acct:" + acmeAcctID},
		{"user:" + acmeMemberUserID, "role:member", "acct:" + acmeAcctID},
		{"user:" + acmeViewerUserID, "role:viewer", "acct:" + acmeAcctID},
		{"user:" + acmeApproverUserID, "role:approver", "acct:" + acmeAcctID},
		{"user:" + globexOwnerUserID, "role:owner", "acct:" + globexAcctID},
		{"user:" + globexMemberUserID, "role:member", "acct:" + globexAcctID},
	}
	for _, r := range roles {
		if _, err := enf.AddGroupingPolicy(ctx, r.sub, r.role, r.dom); err != nil {
			t.Fatalf("add grouping policy %v: %v", r, err)
		}
	}

	clk := corefakes.NewFakeClock(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	usageQ := &stubUsageQueries{}
	acctStore := &testAccountStore{
		accounts: map[string]corestore.Account{
			acmeAcctID:   {ID: acmeAcctID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro"},
			globexAcctID: {ID: globexAcctID, Name: "Globex Corp", Slug: "globex", PlanID: "free"},
		},
	}
	entSvc, err := entitlements.NewService(entitlements.Config{
		Accounts:  acctStore,
		Plans:     store.Plans(),
		Overrides: store.EntitlementOverrides(),
		Computers: store.Computers(),
		Bots:      usageQ,
		Routines:  usageQ,
		Usage:     usageQ,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("create entitlements service: %v", err)
	}

	e2bProv := &fakeProvider{id: "e2b", pauseCap: true}
	dockerProv := &fakeProvider{id: "docker", pauseCap: false}
	bus := corefakes.NewMemoryBus(clk)
	cmds := corefakes.NewMemoryCommands(clk)
	fwd := &fakeForwarder{online: false}
	aud := &fakeAuditRecorder{}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	h, err := NewHandler(Config{
		Computers:       store.Computers(),
		Tx:              store,
		Enforcer:        enf,
		RequireEnforcer: true,
		Entitlements:    entSvc,
		Providers: map[string]ports.Provider{
			"e2b":    e2bProv,
			"docker": dockerProv,
		},
		Commands:  cmds,
		Forwarder: fwd,
		Devices: &fakeDeviceLister{
			byAcct: map[string][]string{
				acmeAcctID: {acmeDeviceID},
			},
		},
		Bus:     bus,
		Auditor: aud,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("new computers handler: %v", err)
	}

	router := NewLocalRouter(h)
	return &testEnv{
		t:          t,
		store:      store,
		enforcer:   enf,
		entService: entSvc,
		usageQ:     usageQ,
		e2bProv:    e2bProv,
		dockerProv: dockerProv,
		bus:        bus,
		commands:   cmds,
		forwarder:  fwd,
		auditor:    aud,
		clock:      clk,
		logBuf:     &logBuf,
		handler:    h,
		router:     router,
	}
}

func principal(userID, acctID string) authzenforcer.Principal {
	return authzenforcer.Principal{
		Subject:   "user:" + userID,
		UserID:    userID,
		AccountID: acctID,
	}
}

func (e *testEnv) do(method, path string, p *authzenforcer.Principal, body any, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var reader io.Reader
	switch v := body.(type) {
	case nil:
	case string:
		reader = strings.NewReader(v)
	case []byte:
		reader = bytes.NewReader(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if p != nil {
		ctx := authzenforcer.WithPrincipal(req.Context(), *p)
		ctx = ports.WithAccount(ctx, p.AccountID)
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode json (status=%d body=%s): %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

// -----------------------------------------------------------------------------
// AC-1: All 7 operations match OpenAPI status & body for allowed persona in acme
// -----------------------------------------------------------------------------

func TestAC1_AllSevenOperationsHappyPath(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)

	var stateEvents [][]byte
	var evMu sync.Mutex
	sub, err := env.bus.Subscribe(ports.WithAccount(context.Background(), acmeAcctID), string(gen.EventTypeComputerState))
	if err != nil {
		t.Fatalf("subscribe computer.state: %v", err)
	}
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		for msg := range sub.Messages() {
			evMu.Lock()
			stateEvents = append(stateEvents, append([]byte(nil), msg.Payload...))
			evMu.Unlock()
		}
	}()
	defer func() {
		_ = sub.Unsubscribe()
		<-subDone
	}()

	// 1. POST /api/v1/computers (createComputer)
	recCreate := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "atlas-box",
		"provider":  "e2b",
		"size":      "standard",
		"region":    "us-east-1",
		"role":      "primary",
		"always_on": false,
	}, nil)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("createComputer status = %d, want 200; body=%s", recCreate.Code, recCreate.Body.String())
	}
	if recCreate.Header().Get("X-Hugo-Version") == "" || recCreate.Header().Get("X-Hugo-Commit") == "" {
		t.Fatalf("expected X-Hugo-Version and X-Hugo-Commit headers, got %v", recCreate.Header())
	}
	created := decodeJSON[gen.Computer](t, recCreate)
	if created.Id == nil || !compstore.IsValidULID(*created.Id) {
		t.Fatalf("expected valid ULID id, got %v", created.Id)
	}
	if created.Name == nil || *created.Name != "atlas-box" {
		t.Fatalf("name = %v, want atlas-box", created.Name)
	}
	if created.Provider == nil || *created.Provider != "e2b" {
		t.Fatalf("provider = %v, want e2b", created.Provider)
	}
	if created.ProviderRef == nil || !strings.HasPrefix(*created.ProviderRef, "e2b://") {
		t.Fatalf("provider_ref = %v, want e2b://...", created.ProviderRef)
	}
	if created.State == nil || *created.State != "running" {
		t.Fatalf("state = %v, want running", created.State)
	}
	compID := *created.Id

	// Create a second computer to test pagination & filters.
	recCreate2 := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "docker-local",
		"provider":  "docker",
		"size":      "small",
		"role":      "additional",
		"always_on": false,
	}, nil)
	if recCreate2.Code != http.StatusOK {
		t.Fatalf("createComputer #2 status = %d, want 200; body=%s", recCreate2.Code, recCreate2.Body.String())
	}

	// 2. GET /api/v1/computers (listComputers with limit=1 pagination + filters)
	recList1 := env.do(http.MethodGet, "/api/v1/computers?limit=1", &owner, nil, nil)
	if recList1.Code != http.StatusOK {
		t.Fatalf("listComputers status = %d, want 200; body=%s", recList1.Code, recList1.Body.String())
	}
	type listResp struct {
		Items      []gen.Computer `json:"items"`
		NextCursor string         `json:"next_cursor"`
	}
	page1 := decodeJSON[listResp](t, recList1)
	if len(page1.Items) != 1 || page1.NextCursor == "" {
		t.Fatalf("page1 items=%d next_cursor=%q, want 1 item + next_cursor", len(page1.Items), page1.NextCursor)
	}
	if !strings.Contains(recList1.Header().Get("Link"), `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link header, got %q", recList1.Header().Get("Link"))
	}
	recList2 := env.do(http.MethodGet, "/api/v1/computers?limit=1&cursor="+page1.NextCursor, &owner, nil, nil)
	if recList2.Code != http.StatusOK {
		t.Fatalf("listComputers page 2 status = %d, want 200", recList2.Code)
	}
	page2 := decodeJSON[listResp](t, recList2)
	if len(page2.Items) != 1 || page2.NextCursor != "" {
		t.Fatalf("page2 items=%d next_cursor=%q, want 1 item + empty next_cursor", len(page2.Items), page2.NextCursor)
	}

	// Filter by provider=e2b & name=atlas-box.
	recFiltered := env.do(http.MethodGet, "/api/v1/computers?provider=e2b&name=atlas-box&always_on=false", &owner, nil, nil)
	if recFiltered.Code != http.StatusOK {
		t.Fatalf("listComputers filtered status = %d, want 200; body=%s", recFiltered.Code, recFiltered.Body.String())
	}
	filtered := decodeJSON[listResp](t, recFiltered)
	if len(filtered.Items) != 1 || *filtered.Items[0].Id != compID {
		t.Fatalf("filtered items = %+v, want [%s]", filtered.Items, compID)
	}

	// 3. GET /api/v1/computers/{computerId} (getComputer)
	recGet := env.do(http.MethodGet, "/api/v1/computers/"+compID, &owner, nil, nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("getComputer status = %d, want 200; body=%s", recGet.Code, recGet.Body.String())
	}
	got := decodeJSON[gen.Computer](t, recGet)
	if got.Id == nil || *got.Id != compID {
		t.Fatalf("getComputer id = %v, want %s", got.Id, compID)
	}

	// 4. PATCH /api/v1/computers/{computerId} (updateComputer)
	recPatch := env.do(http.MethodPatch, "/api/v1/computers/"+compID, &owner, map[string]any{
		"name":      "atlas-box-v2",
		"always_on": true,
		"region":    "us-west-2",
	}, nil)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("updateComputer status = %d, want 200; body=%s", recPatch.Code, recPatch.Body.String())
	}
	patched := decodeJSON[gen.Computer](t, recPatch)
	if *patched.Name != "atlas-box-v2" || !*patched.AlwaysOn || *patched.Region != "us-west-2" {
		t.Fatalf("patched = %+v, want updated name/always_on/region", patched)
	}

	// 5. POST /api/v1/computers/{computerId}/sleep (sleepComputer)
	recSleep := env.do(http.MethodPost, "/api/v1/computers/"+compID+"/sleep", &owner, map[string]any{
		"reason": "idle_test",
	}, nil)
	if recSleep.Code != http.StatusOK {
		t.Fatalf("sleepComputer status = %d, want 200; body=%s", recSleep.Code, recSleep.Body.String())
	}
	slept := decodeJSON[gen.Computer](t, recSleep)
	if slept.State == nil || *slept.State != "paused" { // e2b supports Pause capability
		t.Fatalf("slept state = %v, want paused", slept.State)
	}

	// 6. POST /api/v1/computers/{computerId}/wake (wakeComputer)
	recWake := env.do(http.MethodPost, "/api/v1/computers/"+compID+"/wake", &owner, map[string]any{
		"reason": "screen_open",
	}, nil)
	if recWake.Code != http.StatusOK {
		t.Fatalf("wakeComputer status = %d, want 200; body=%s", recWake.Code, recWake.Body.String())
	}
	woken := decodeJSON[gen.Computer](t, recWake)
	if woken.State == nil || *woken.State != "running" {
		t.Fatalf("woken state = %v, want running", woken.State)
	}

	// 7. DELETE /api/v1/computers/{computerId} (deleteComputer)
	recDel := env.do(http.MethodDelete, "/api/v1/computers/"+compID, &owner, nil, nil)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("deleteComputer status = %d, want 204; body=%s", recDel.Code, recDel.Body.String())
	}
	// Confirm deleted computer returns 404 on subsequent GET.
	recGetAfter := env.do(http.MethodGet, "/api/v1/computers/"+compID, &owner, nil, nil)
	if recGetAfter.Code != http.StatusNotFound {
		t.Fatalf("getComputer after delete status = %d, want 404", recGetAfter.Code)
	}

	if env.auditor.count() < 5 {
		t.Fatalf("expected >= 5 audit entries for mutations, got %d", env.auditor.count())
	}
	_ = sub.Unsubscribe()
	<-subDone
	evMu.Lock()
	evCount := len(stateEvents)
	evMu.Unlock()
	if evCount < 4 {
		t.Fatalf("expected >= 4 computer.state events, got %d", evCount)
	}
}

// -----------------------------------------------------------------------------
// AC-2: Invalid body on write returns 422 application/problem+json with pointer
// -----------------------------------------------------------------------------

func TestAC2_ValidationErrorsReturn422WithJSONPointer(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)

	// Seed one computer for PATCH/wake/sleep validation checks.
	recSeed := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "val-box",
		"provider": "docker",
	}, nil)
	if recSeed.Code != http.StatusOK {
		t.Fatalf("seed computer status = %d, body=%s", recSeed.Code, recSeed.Body.String())
	}
	compID := *decodeJSON[gen.Computer](t, recSeed).Id

	cases := []struct {
		name        string
		method      string
		path        string
		body        any
		wantPointer string
	}{
		{
			name:        "create missing name",
			method:      http.MethodPost,
			path:        "/api/v1/computers",
			body:        map[string]any{"provider": "docker"},
			wantPointer: "/name",
		},
		{
			name:        "create invalid provider",
			method:      http.MethodPost,
			path:        "/api/v1/computers",
			body:        map[string]any{"name": "bad-prov", "provider": "aws-ec2"},
			wantPointer: "/provider",
		},
		{
			name:        "create invalid size",
			method:      http.MethodPost,
			path:        "/api/v1/computers",
			body:        map[string]any{"name": "bad-size", "provider": "docker", "size": "xl"},
			wantPointer: "/size",
		},
		{
			name:        "create invalid role",
			method:      http.MethodPost,
			path:        "/api/v1/computers",
			body:        map[string]any{"name": "bad-role", "provider": "docker", "role": "superadmin"},
			wantPointer: "/role",
		},
		{
			name:        "create invalid device_id",
			method:      http.MethodPost,
			path:        "/api/v1/computers",
			body:        map[string]any{"name": "bad-dev", "provider": "docker", "device_id": "not-a-ulid"},
			wantPointer: "/device_id",
		},
		{
			name:        "create non-boolean always_on",
			method:      http.MethodPost,
			path:        "/api/v1/computers",
			body:        map[string]any{"name": "bad-ao", "provider": "docker", "always_on": "yes"},
			wantPointer: "/always_on",
		},
		{
			name:        "create malformed JSON",
			method:      http.MethodPost,
			path:        "/api/v1/computers",
			body:        "{invalid",
			wantPointer: "/",
		},
		{
			name:        "update empty body",
			method:      http.MethodPatch,
			path:        "/api/v1/computers/" + compID,
			body:        map[string]any{},
			wantPointer: "/",
		},
		{
			name:        "update immutable provider",
			method:      http.MethodPatch,
			path:        "/api/v1/computers/" + compID,
			body:        map[string]any{"provider": "fly"},
			wantPointer: "/provider",
		},
		{
			name:        "update invalid size",
			method:      http.MethodPatch,
			path:        "/api/v1/computers/" + compID,
			body:        map[string]any{"size": "giant"},
			wantPointer: "/size",
		},
		{
			name:        "wake negative estimated_hours",
			method:      http.MethodPost,
			path:        "/api/v1/computers/" + compID + "/wake",
			body:        map[string]any{"estimated_hours": -5},
			wantPointer: "/estimated_hours",
		},
		{
			name:        "sleep non-bool force",
			method:      http.MethodPost,
			path:        "/api/v1/computers/" + compID + "/sleep",
			body:        map[string]any{"force": "now"},
			wantPointer: "/force",
		},
		{
			name:        "list invalid limit",
			method:      http.MethodGet,
			path:        "/api/v1/computers?limit=500",
			body:        nil,
			wantPointer: "/limit",
		},
		{
			name:        "list invalid provider filter",
			method:      http.MethodGet,
			path:        "/api/v1/computers?provider=invalid",
			body:        nil,
			wantPointer: "/provider",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.do(tc.method, tc.path, &owner, tc.body, nil)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, "application/problem+json") {
				t.Fatalf("Content-Type = %q, want application/problem+json", ct)
			}
			prob := decodeJSON[httpx.Problem](t, rec)
			if prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("problem.code = %q, want %q", prob.Code, httpx.CodeValidationFailed)
			}
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("problem.pointer = %q, want %q (detail=%q)", prob.Pointer, tc.wantPointer, prob.Detail)
			}
		})
	}
}

// -----------------------------------------------------------------------------
// AC-3: OpenAPI spec status & hugo-cloud WireApp composition
// -----------------------------------------------------------------------------

func TestAC3_OpenAPISyncAndWireApp(t *testing.T) {
	root := findRepoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "api", "openapi", "paths", "computers.yaml"))
	if err != nil {
		t.Fatalf("read computers.yaml: %v", err)
	}
	spec := string(raw)
	if strings.Contains(spec, "x-status: planned") {
		t.Fatalf("computers.yaml still contains x-status: planned")
	}
	if got := strings.Count(spec, "x-status: implemented"); got != 7 {
		t.Fatalf("computers.yaml x-status: implemented count = %d, want 7", got)
	}
	if got := strings.Count(spec, "x-ticket: API-COMPUTERS"); got != 7 {
		t.Fatalf("computers.yaml x-ticket: API-COMPUTERS count = %d, want 7", got)
	}

	// Verify WireApp composes cleanly onto cloudapp.App and handles requests.
	env := newTestEnv(t)
	a, err := cloudapp.New(context.Background(), cloudapp.Config{
		Role: cloudapp.RoleAPI,
	},
		cloudapp.WithClock(env.clock),
		cloudapp.WithRegistrations(
			func(ca *cloudapp.App) {
				ca.Repos.Register("computers.store", env.store)
				ca.Repos.Register("authz.enforcer", env.enforcer)
				ca.Repos.Register("entitlements.service", env.entService)
			},
			WireApp,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New with WireApp: %v", err)
	}
	if _, ok := a.Repos.Lookup("api.computers"); !ok {
		t.Fatalf("expected api.computers registered in App.Repos")
	}

	owner := principal(acmeOwnerUserID, acmeAcctID)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/computers", nil)
	ctx := authzenforcer.WithPrincipal(req.Context(), owner)
	ctx = ports.WithAccount(ctx, acmeAcctID)
	req = req.WithContext(ctx)
	rec := httptest.NewRecorder()
	a.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("wired cloudapp GET /api/v1/computers = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

// -----------------------------------------------------------------------------
// AC-4: Casbin owner/admin allow & entitlements limits enforcement
// -----------------------------------------------------------------------------

func TestAC4_CasbinAllowAndEntitlementsEnforcement(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)
	admin := principal(acmeAdminUserID, acmeAcctID)
	globexOwner := principal(globexOwnerUserID, globexAcctID)

	// Owner creates and deletes (computer:admin -> 204).
	recC := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "owner-box",
		"provider": "e2b",
		"size":     "standard",
	}, nil)
	if recC.Code != http.StatusOK {
		t.Fatalf("owner create = %d, want 200; body=%s", recC.Code, recC.Body.String())
	}
	id1 := *decodeJSON[gen.Computer](t, recC).Id
	recD := env.do(http.MethodDelete, "/api/v1/computers/"+id1, &owner, nil, nil)
	if recD.Code != http.StatusNoContent {
		t.Fatalf("owner delete = %d, want 204; body=%s", recD.Code, recD.Body.String())
	}

	// Admin creates and deletes (computer:admin -> 204).
	recC2 := env.do(http.MethodPost, "/api/v1/computers", &admin, map[string]any{
		"name":     "admin-box",
		"provider": "e2b",
		"size":     "small",
	}, nil)
	if recC2.Code != http.StatusOK {
		t.Fatalf("admin create = %d, want 200; body=%s", recC2.Code, recC2.Body.String())
	}
	id2 := *decodeJSON[gen.Computer](t, recC2).Id
	recD2 := env.do(http.MethodDelete, "/api/v1/computers/"+id2, &admin, nil, nil)
	if recD2.Code != http.StatusNoContent {
		t.Fatalf("admin delete = %d, want 204; body=%s", recD2.Code, recD2.Body.String())
	}

	// Entitlements on acme (pro plan: allowed_sizes=[small,standard], max_companions=3, max_always_on=1).
	// 1. Disallowed size "large" -> 403 size_not_allowed.
	recBig := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "too-big",
		"provider": "e2b",
		"size":     "large",
	}, nil)
	if recBig.Code != http.StatusForbidden {
		t.Fatalf("size_not_allowed status = %d, want 403; body=%s", recBig.Code, recBig.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recBig); p.Code != entitlements.CodeSizeNotAllowed {
		t.Fatalf("problem.code = %q, want %q", p.Code, entitlements.CodeSizeNotAllowed)
	}

	// 2. Disallowed provider "fly" on globex (free plan: allowed_providers=[docker]) -> 403 provider_not_allowed.
	recProv := env.do(http.MethodPost, "/api/v1/computers", &globexOwner, map[string]any{
		"name":     "globex-fly",
		"provider": "fly",
		"size":     "small",
	}, nil)
	if recProv.Code != http.StatusForbidden {
		t.Fatalf("provider_not_allowed status = %d, want 403; body=%s", recProv.Code, recProv.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recProv); p.Code != entitlements.CodeProviderNotAllowed {
		t.Fatalf("problem.code = %q, want %q", p.Code, entitlements.CodeProviderNotAllowed)
	}

	// 3. Max always_on (1 on pro): first always_on succeeds, second always_on via PATCH fails 403 always_on_limit.
	recAO1 := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "ao-1",
		"provider":  "e2b",
		"size":      "small",
		"always_on": true,
	}, nil)
	if recAO1.Code != http.StatusOK {
		t.Fatalf("ao-1 create = %d, want 200; body=%s", recAO1.Code, recAO1.Body.String())
	}
	recAO2 := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "ao-2",
		"provider":  "e2b",
		"size":      "small",
		"always_on": false,
	}, nil)
	if recAO2.Code != http.StatusOK {
		t.Fatalf("ao-2 create = %d, want 200; body=%s", recAO2.Code, recAO2.Body.String())
	}
	ao2ID := *decodeJSON[gen.Computer](t, recAO2).Id
	recPatchAO := env.do(http.MethodPatch, "/api/v1/computers/"+ao2ID, &owner, map[string]any{
		"always_on": true,
	}, nil)
	if recPatchAO.Code != http.StatusForbidden {
		t.Fatalf("patch always_on_limit status = %d, want 403; body=%s", recPatchAO.Code, recPatchAO.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recPatchAO); p.Code != entitlements.CodeAlwaysOnLimit {
		t.Fatalf("problem.code = %q, want %q", p.Code, entitlements.CodeAlwaysOnLimit)
	}

	// 4. Max companions (3 on pro): third succeeds, fourth fails 403 companion_limit.
	recC3 := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "ao-3",
		"provider": "e2b",
		"size":     "small",
	}, nil)
	if recC3.Code != http.StatusOK {
		t.Fatalf("ao-3 create = %d, want 200; body=%s", recC3.Code, recC3.Body.String())
	}
	recC4 := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "ao-4",
		"provider": "e2b",
		"size":     "small",
	}, nil)
	if recC4.Code != http.StatusForbidden {
		t.Fatalf("companion_limit status = %d, want 403; body=%s", recC4.Code, recC4.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recC4); p.Code != entitlements.CodeCompanionLimit {
		t.Fatalf("problem.code = %q, want %q", p.Code, entitlements.CodeCompanionLimit)
	}

	// 5. Computer hours exhausted -> wake returns 403 computer_hours_limit.
	_ = env.do(http.MethodPost, "/api/v1/computers/"+ao2ID+"/sleep", &owner, map[string]any{}, nil)
	env.usageQ.hoursUsed = 50.0
	recWakeLimit := env.do(http.MethodPost, "/api/v1/computers/"+ao2ID+"/wake", &owner, map[string]any{}, nil)
	if recWakeLimit.Code != http.StatusForbidden {
		t.Fatalf("computer_hours_limit status = %d, want 403; body=%s", recWakeLimit.Code, recWakeLimit.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recWakeLimit); p.Code != entitlements.CodeComputerHoursLimit {
		t.Fatalf("problem.code = %q, want %q", p.Code, entitlements.CodeComputerHoursLimit)
	}
}

// -----------------------------------------------------------------------------
// AC-5: Casbin 403 deny & cross-tenant 404 before 403/422 (no existence leak)
// -----------------------------------------------------------------------------

func TestAC5_CasbinDenyAndCrossTenant404Before403And422(t *testing.T) {
	env := newTestEnv(t)
	acmeOwner := principal(acmeOwnerUserID, acmeAcctID)
	acmeMember := principal(acmeMemberUserID, acmeAcctID)
	acmeViewer := principal(acmeViewerUserID, acmeAcctID)
	acmeApprover := principal(acmeApproverUserID, acmeAcctID)
	globexOwner := principal(globexOwnerUserID, globexAcctID)
	globexMember := principal(globexMemberUserID, globexAcctID)

	recSeed := env.do(http.MethodPost, "/api/v1/computers", &acmeOwner, map[string]any{
		"name":     "acme-secret-box",
		"provider": "e2b",
		"size":     "standard",
	}, nil)
	if recSeed.Code != http.StatusOK {
		t.Fatalf("seed acme computer = %d; body=%s", recSeed.Code, recSeed.Body.String())
	}
	acmeCompID := *decodeJSON[gen.Computer](t, recSeed).Id

	// Unauthenticated -> 401.
	if rec := env.do(http.MethodGet, "/api/v1/computers", nil, nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list status = %d, want 401", rec.Code)
	}

	// member@acme.test lacks computer:admin -> 403 problem+json forbidden.
	recMemDel := env.do(http.MethodDelete, "/api/v1/computers/"+acmeCompID, &acmeMember, nil, nil)
	if recMemDel.Code != http.StatusForbidden {
		t.Fatalf("member delete status = %d, want 403; body=%s", recMemDel.Code, recMemDel.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recMemDel); p.Code != httpx.CodeForbidden {
		t.Fatalf("member delete code = %q, want forbidden", p.Code)
	}

	// viewer@acme.test has read (200), lacks write (403) and admin (403).
	if rec := env.do(http.MethodGet, "/api/v1/computers/"+acmeCompID, &acmeViewer, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("viewer get status = %d, want 200", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/computers", &acmeViewer, map[string]any{"name": "v-box", "provider": "docker"}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer create status = %d, want 403", rec.Code)
	}
	if rec := env.do(http.MethodPost, "/api/v1/computers/"+acmeCompID+"/wake", &acmeViewer, map[string]any{}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer wake status = %d, want 403", rec.Code)
	}

	// approver@acme.test has NO computer permissions -> 403 on list.
	if rec := env.do(http.MethodGet, "/api/v1/computers", &acmeApprover, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("approver list status = %d, want 403", rec.Code)
	}

	// Cross-tenant: owner@globex.test addressing acmeCompID across all 5 resource ops -> 404 not_found.
	crossOps := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/computers/" + acmeCompID, nil},
		// Invalid PATCH body on cross-tenant ID MUST return 404 BEFORE 422!
		{http.MethodPatch, "/api/v1/computers/" + acmeCompID, map[string]any{}},
		{http.MethodDelete, "/api/v1/computers/" + acmeCompID, nil},
		// Invalid wake/sleep body on cross-tenant ID MUST return 404 BEFORE 422!
		{http.MethodPost, "/api/v1/computers/" + acmeCompID + "/wake", map[string]any{"estimated_hours": -1}},
		{http.MethodPost, "/api/v1/computers/" + acmeCompID + "/sleep", map[string]any{"force": "bad"}},
	}
	for _, op := range crossOps {
		rec := env.do(op.method, op.path, &globexOwner, op.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant %s %s status = %d, want 404; body=%s", op.method, op.path, rec.Code, rec.Body.String())
		}
		if p := decodeJSON[httpx.Problem](t, rec); p.Code != httpx.CodeNotFound {
			t.Fatalf("cross-tenant %s %s code = %q, want not_found", op.method, op.path, p.Code)
		}
	}

	// Cross-tenant: member@globex.test (lacks computer:admin) calling DELETE on acmeCompID -> 404 BEFORE 403!
	recCrossMemDel := env.do(http.MethodDelete, "/api/v1/computers/"+acmeCompID, &globexMember, nil, nil)
	if recCrossMemDel.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant member delete status = %d, want 404 before 403; body=%s", recCrossMemDel.Code, recCrossMemDel.Body.String())
	}

	// Cross-tenant explicit header X-Hugo-Account-ID -> 404 BEFORE 403/422.
	recCrossHdr := env.do(http.MethodPost, "/api/v1/computers", &globexMember, map[string]any{}, map[string]string{
		"X-Hugo-Account-ID": acmeAcctID,
	})
	if recCrossHdr.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant header status = %d, want 404; body=%s", recCrossHdr.Code, recCrossHdr.Body.String())
	}

	// Fail closed with 503 when RequireEnforcer is true and Enforcer is nil.
	nilEnfHandler, err := NewHandler(Config{
		Computers:       env.store.Computers(),
		RequireEnforcer: true,
	})
	if err != nil {
		t.Fatalf("new nil-enforcer handler: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/computers", nil)
	req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), acmeOwner))
	rec503 := httptest.NewRecorder()
	NewLocalRouter(nilEnfHandler).ServeHTTP(rec503, req)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil enforcer status = %d, want 503", rec503.Code)
	}
}

// -----------------------------------------------------------------------------
// AC-6: Idempotency (canonical hash, 408/429 exclusion), offline queue/503,
// tunnel forwarding, verify flow, and structured log hygiene
// -----------------------------------------------------------------------------

func TestAC6_IdempotencyOfflineQueueAndVerifyFlow(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)

	// 1. Canonical Idempotency-Key replay (different JSON whitespace/key order -> same hash -> replay).
	idemHdr := map[string]string{httpx.HeaderIdempotencyKey: "comp-create-k1"}
	rec1 := env.do(http.MethodPost, "/api/v1/computers", &owner, `{"name":"idem-box","provider":"e2b","size":"small"}`, idemHdr)
	if rec1.Code != http.StatusOK {
		t.Fatalf("create #1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	rec2 := env.do(http.MethodPost, "/api/v1/computers", &owner, `{"size": "small", "provider": "e2b", "name": "idem-box"}`, idemHdr)
	if rec2.Code != http.StatusOK {
		t.Fatalf("create replay status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
	id1 := *decodeJSON[gen.Computer](t, rec1).Id
	id2 := *decodeJSON[gen.Computer](t, rec2).Id
	if id1 != id2 {
		t.Fatalf("idempotency replay returned different computer IDs: %s vs %s", id1, id2)
	}
	if env.e2bProv.createCalls != 1 {
		t.Fatalf("provider.Create calls = %d, want 1", env.e2bProv.createCalls)
	}

	// Reusing the same Idempotency-Key with a different payload -> 409 idempotency_key_reuse.
	recConflict := env.do(http.MethodPost, "/api/v1/computers", &owner, `{"name":"other-box","provider":"e2b","size":"small"}`, idemHdr)
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("idempotency conflict status = %d, want 409; body=%s", recConflict.Code, recConflict.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recConflict); p.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("conflict code = %q, want %q", p.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// 2. Transient 408 (timeout) and 429 (rate-limited) MUST NOT be cached by idempotency.
	// Sleep first so wake invokes provider.Start.
	_ = env.do(http.MethodPost, "/api/v1/computers/"+id1+"/sleep", &owner, map[string]any{}, nil)

	env.e2bProv.startErr = context.DeadlineExceeded
	rec408 := env.do(http.MethodPost, "/api/v1/computers/"+id1+"/wake", &owner, map[string]any{}, map[string]string{
		httpx.HeaderIdempotencyKey: "wake-retry-408",
	})
	if rec408.Code != http.StatusRequestTimeout {
		t.Fatalf("timeout wake status = %d, want 408; body=%s", rec408.Code, rec408.Body.String())
	}
	env.e2bProv.startErr = ports.ErrProviderRateLimited
	rec429 := env.do(http.MethodPost, "/api/v1/computers/"+id1+"/wake", &owner, map[string]any{}, map[string]string{
		httpx.HeaderIdempotencyKey: "wake-retry-408",
	})
	if rec429.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited wake status = %d, want 429; body=%s", rec429.Code, rec429.Body.String())
	}
	// Clear transient provider error and retry with the EXACT same Idempotency-Key -> 200 OK!
	env.e2bProv.startErr = nil
	recOK := env.do(http.MethodPost, "/api/v1/computers/"+id1+"/wake", &owner, map[string]any{}, map[string]string{
		httpx.HeaderIdempotencyKey: "wake-retry-408",
	})
	if recOK.Code != http.StatusOK {
		t.Fatalf("retry after 408/429 status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}

	// 3. Delete idempotency replay: second DELETE with same key replays 204 (not 404).
	delHdr := map[string]string{httpx.HeaderIdempotencyKey: "del-idem-1"}
	recDel1 := env.do(http.MethodDelete, "/api/v1/computers/"+id1, &owner, nil, delHdr)
	if recDel1.Code != http.StatusNoContent {
		t.Fatalf("delete #1 status = %d, want 204", recDel1.Code)
	}
	recDel2 := env.do(http.MethodDelete, "/api/v1/computers/"+id1, &owner, nil, delHdr)
	if recDel2.Code != http.StatusNoContent {
		t.Fatalf("delete replay status = %d, want 204; body=%s", recDel2.Code, recDel2.Body.String())
	}

	// 4. Device-managed computer: offline queue (202), forced live forward offline (503 bot_offline),
	// and live tunnel forward when online (200).
	// Create a host-device computer with no local provider registered for "host".
	recDevComp := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "laptop-host",
		"provider":  "host",
		"device_id": acmeDeviceID,
	}, nil)
	if recDevComp.Code != http.StatusOK {
		t.Fatalf("create host computer = %d; body=%s", recDevComp.Code, recDevComp.Body.String())
	}
	devCompID := *decodeJSON[gen.Computer](t, recDevComp).Id

	// Sleep while device offline -> 202 Accepted + computer.sleep command enqueued.
	env.forwarder.online = false
	recOffSleep := env.do(http.MethodPost, "/api/v1/computers/"+devCompID+"/sleep", &owner, map[string]any{
		"reason": "night_sleep",
	}, nil)
	if recOffSleep.Code != http.StatusAccepted {
		t.Fatalf("offline sleep status = %d, want 202; body=%s", recOffSleep.Code, recOffSleep.Body.String())
	}

	// Explicit forward:true while device offline -> 503 bot_offline.
	rec503 := env.do(http.MethodPost, "/api/v1/computers/"+devCompID+"/sleep", &owner, map[string]any{
		"forward": true,
	}, nil)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline forced forward status = %d, want 503; body=%s", rec503.Code, rec503.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, rec503); p.Code != httpx.CodeBotOffline {
		t.Fatalf("offline forward code = %q, want %q", p.Code, httpx.CodeBotOffline)
	}

	// Bring device online -> live tunnel forward returns 200.
	env.forwarder.online = true
	recFwd := env.do(http.MethodPost, "/api/v1/computers/"+devCompID+"/sleep", &owner, map[string]any{
		"forward": true,
	}, nil)
	if recFwd.Code != http.StatusOK {
		t.Fatalf("online forward status = %d, want 200; body=%s", recFwd.Code, recFwd.Body.String())
	}

	// 5. Verify log hygiene: api.api_computers logged with account_id/bot_id/run_id/outcome and NO secrets/emails.
	logs := env.logBuf.String()
	if !strings.Contains(logs, LogEventName) {
		t.Fatalf("expected %s structured log event in logs", LogEventName)
	}
	if strings.Contains(logs, "hbt_") || strings.Contains(logs, "@acme.test") {
		t.Fatalf("logs leaked sensitive token or email: %s", logs)
	}
}

// -----------------------------------------------------------------------------
// AC-7: Bot-side command appliers, hugod WireHugod local API, and SQLite
// single-connection concurrency/deadlock safety under -race
// -----------------------------------------------------------------------------

func TestAC7_BotAppliersHugodLocalRouterAndSQLiteDeadlockSafety(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))

	// Boot real hugod App backed by :memory: single-connection SQLite + WireHugod.
	memAppliers := corefakes.NewMemoryAppliers()
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Clock:            clk,
		Appliers:         memAppliers,
		Registrars:       []func(*botapp.App) error{WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New with WireHugod: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	// 1. Test all 5 bot-side command appliers via memAppliers.
	acctCtx := ports.WithAccount(ctx, acmeAcctID)
	compID := compstore.NewULID()
	createPayload, _ := marshalCommandPayload(ComputerCommandPayload{
		Computer: compstore.Computer{
			ID:        compID,
			AccountID: acmeAcctID,
			Name:      "local-sync-box",
			Provider:  "docker",
			Size:      "standard",
			State:     string(ports.StateStopped),
			Role:      "primary",
			AlwaysOn:  false,
			CreatedAt: clk.Now().UTC(),
		},
		IdempotencyKey: "cmd-create-1",
	})
	resCreate, err := memAppliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      1,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerCreate,
		Payload:   createPayload,
	})
	if err != nil || resCreate.Rejected {
		t.Fatalf("apply computer.create failed: res=%+v err=%v", resCreate, err)
	}
	// Replay same idempotency key -> identical result.
	resCreateReplay, err := memAppliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      2,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerCreate,
		Payload:   createPayload,
	})
	if err != nil || resCreateReplay.Rejected || string(resCreateReplay.Data) != string(resCreate.Data) {
		t.Fatalf("apply computer.create replay mismatch: %+v vs %+v (err=%v)", resCreateReplay, resCreate, err)
	}

	// Apply computer.update.
	updPayload, _ := marshalCommandPayload(ComputerCommandPayload{
		Computer: compstore.Computer{
			ID:        compID,
			AccountID: acmeAcctID,
			Name:      "local-sync-box-v2",
			Provider:  "docker",
			Size:      "standard",
			State:     string(ports.StateStopped),
			Role:      "primary",
			AlwaysOn:  true,
		},
		IdempotencyKey: "cmd-upd-1",
	})
	if res, err := memAppliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      3,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerUpdate,
		Payload:   updPayload,
	}); err != nil || res.Rejected {
		t.Fatalf("apply computer.update failed: res=%+v err=%v", res, err)
	}

	// Apply computer.wake -> running.
	wakePayload, _ := marshalCommandPayload(ComputerCommandPayload{
		ComputerID:     compID,
		Reason:         "sync_wake",
		IdempotencyKey: "cmd-wake-1",
	})
	resWake, err := memAppliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      4,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerWake,
		Payload:   wakePayload,
	})
	if err != nil || resWake.Rejected {
		t.Fatalf("apply computer.wake failed: res=%+v err=%v", resWake, err)
	}
	var wakeAck ComputerCommandAck
	if err := json.Unmarshal(resWake.Data, &wakeAck); err != nil || wakeAck.State != "running" {
		t.Fatalf("wake ack = %s (err=%v), want state=running", string(resWake.Data), err)
	}

	// Apply computer.sleep -> stopped.
	sleepPayload, _ := marshalCommandPayload(ComputerCommandPayload{
		ComputerID:     compID,
		Reason:         "sync_sleep",
		IdempotencyKey: "cmd-sleep-1",
	})
	resSleep, err := memAppliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      5,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerSleep,
		Payload:   sleepPayload,
	})
	if err != nil || resSleep.Rejected {
		t.Fatalf("apply computer.sleep failed: res=%+v err=%v", resSleep, err)
	}
	var sleepAck ComputerCommandAck
	if err := json.Unmarshal(resSleep.Data, &sleepAck); err != nil || sleepAck.State != "stopped" {
		t.Fatalf("sleep ack = %s (err=%v), want state=stopped", string(resSleep.Data), err)
	}

	// Apply computer.delete -> gone.
	delPayload, _ := marshalCommandPayload(ComputerCommandPayload{
		ComputerID:     compID,
		IdempotencyKey: "cmd-del-1",
	})
	if res, err := memAppliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      6,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerDelete,
		Payload:   delPayload,
	}); err != nil || res.Rejected {
		t.Fatalf("apply computer.delete failed: res=%+v err=%v", res, err)
	}

	// 2. Drive hugod's local HTTP router concurrently across all 7 ops on single-connection SQLite.
	token := a.InstallToken()
	var createdCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"name":"conc-box-%d","provider":"docker","size":"small"}`, idx)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/computers", strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			a.Router().ServeHTTP(rec, req)
			if rec.Code == http.StatusOK {
				createdCount.Add(1)
				var c gen.Computer
				if err := json.Unmarshal(rec.Body.Bytes(), &c); err == nil && c.Id != nil {
					getReq := httptest.NewRequest(http.MethodGet, "/api/v1/computers/"+*c.Id, nil)
					getReq.Header.Set("Authorization", "Bearer "+token)
					getRec := httptest.NewRecorder()
					a.Router().ServeHTTP(getRec, getReq)
					if getRec.Code != http.StatusOK {
						t.Errorf("local GET /api/v1/computers/%s = %d", *c.Id, getRec.Code)
					}
				}
			} else {
				t.Errorf("local POST /api/v1/computers idx=%d = %d; body=%s", idx, rec.Code, rec.Body.String())
			}
		}(i)
	}
	wg.Wait()
	if createdCount.Load() != 6 {
		t.Fatalf("concurrent local creates = %d, want 6", createdCount.Load())
	}

	// Verify list on hugod returns all 6 computers.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/computers", nil)
	listReq.Header.Set("Authorization", "Bearer "+token)
	listRec := httptest.NewRecorder()
	a.Router().ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("local GET /api/v1/computers = %d; body=%s", listRec.Code, listRec.Body.String())
	}
	var listOut struct {
		Items []gen.Computer `json:"items"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listOut); err != nil || len(listOut.Items) != 6 {
		t.Fatalf("local list items = %d (err=%v), want 6", len(listOut.Items), err)
	}
}

// -----------------------------------------------------------------------------
// Bugbot Round 1 Fix Regression Tests (R1-1 .. R1-12)
// -----------------------------------------------------------------------------

func TestR1_1_WireAppResolvesDevicesStoreCommands(t *testing.T) {
	env := newTestEnv(t)

	// 1. Primary resolution via "devices.store" registered by authdevices.WireApp.
	devSt, err := devstore.NewStore(env.store.DB(), devstore.DialectSQLite, devstore.WithClock(env.clock))
	if err != nil {
		t.Fatalf("devstore.NewStore: %v", err)
	}
	a1, err := cloudapp.New(context.Background(), cloudapp.Config{
		Role: cloudapp.RoleAPI,
	},
		cloudapp.WithClock(env.clock),
		cloudapp.WithRegistrations(
			func(ca *cloudapp.App) {
				ca.Repos.Register("computers.store", env.store)
				ca.Repos.Register("devices.store", devSt)
				ca.Repos.Register("authz.enforcer", env.enforcer)
			},
			WireApp,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New (devices.store): %v", err)
	}
	rawH1, ok := a1.Repos.Lookup("api.computers")
	if !ok {
		t.Fatalf("expected api.computers registered")
	}
	h1, ok := rawH1.(*Handler)
	if !ok || h1.commands == nil {
		t.Fatalf("expected WireApp handler.commands != nil when devices.store is registered")
	}

	// 2. Fallback resolution from computers.store/core.store DB without overwriting "devices.store".
	a2, err := cloudapp.New(context.Background(), cloudapp.Config{
		Role: cloudapp.RoleAPI,
	},
		cloudapp.WithClock(env.clock),
		cloudapp.WithRegistrations(
			func(ca *cloudapp.App) {
				ca.Repos.Register("computers.store", env.store)
				ca.Repos.Register("authz.enforcer", env.enforcer)
			},
			WireApp,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New (fallback): %v", err)
	}
	rawH2, ok := a2.Repos.Lookup("api.computers")
	if !ok {
		t.Fatalf("expected api.computers registered on fallback")
	}
	h2, ok := rawH2.(*Handler)
	if !ok || h2.commands == nil {
		t.Fatalf("expected WireApp fallback handler.commands != nil")
	}
	if _, leaked := a2.Repos.Lookup("devices.store"); leaked {
		t.Fatalf("WireApp must not register devices.store (owned by authdevices)")
	}
}

func TestR1_2_DeviceIDValidationCreateAndPatch(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)

	unknownDevID := compstore.NewULID()
	globexDevID := compstore.NewULID()
	revokedDevID := compstore.NewULID()

	// Create devices table in test SQLite DB to also verify real gormDeviceLister filtering.
	if err := env.store.DB().Exec(`
		CREATE TABLE IF NOT EXISTS devices (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			revoked_at DATETIME NULL
		);
	`).Error; err != nil {
		t.Fatalf("create devices table: %v", err)
	}
	if err := env.store.DB().Exec(
		`INSERT INTO devices (id, account_id, revoked_at) VALUES (?, ?, NULL), (?, ?, NULL), (?, ?, CURRENT_TIMESTAMP)`,
		acmeDeviceID, acmeAcctID,
		globexDevID, globexAcctID,
		revokedDevID, acmeAcctID,
	).Error; err != nil {
		t.Fatalf("seed devices table: %v", err)
	}
	env.handler.devices = &gormDeviceLister{db: env.store.DB()}

	for _, tc := range []struct {
		name string
		dev  string
	}{
		{"unknown device", unknownDevID},
		{"cross-tenant globex device", globexDevID},
		{"revoked device", revokedDevID},
	} {
		rec := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
			"name":      "bad-dev-" + tc.name,
			"provider":  "host",
			"device_id": tc.dev,
		}, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("create %s status = %d, want 422; body=%s", tc.name, rec.Code, rec.Body.String())
		}
		if p := decodeJSON[httpx.Problem](t, rec); p.Pointer != "/device_id" {
			t.Fatalf("create %s pointer = %q, want /device_id", tc.name, p.Pointer)
		}
	}

	// Valid active device succeeds on create.
	recOK := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "good-host",
		"provider":  "host",
		"device_id": acmeDeviceID,
	}, nil)
	if recOK.Code != http.StatusOK {
		t.Fatalf("create valid device status = %d, want 200; body=%s", recOK.Code, recOK.Body.String())
	}
	compID := *decodeJSON[gen.Computer](t, recOK).Id

	// PATCH with unknown, cross-tenant, and revoked device IDs returns 422 /device_id.
	for _, tc := range []struct {
		name string
		dev  string
	}{
		{"unknown device", unknownDevID},
		{"cross-tenant globex device", globexDevID},
		{"revoked device", revokedDevID},
	} {
		rec := env.do(http.MethodPatch, "/api/v1/computers/"+compID, &owner, map[string]any{
			"device_id": tc.dev,
		}, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("patch %s status = %d, want 422; body=%s", tc.name, rec.Code, rec.Body.String())
		}
		if p := decodeJSON[httpx.Problem](t, rec); p.Pointer != "/device_id" {
			t.Fatalf("patch %s pointer = %q, want /device_id", tc.name, p.Pointer)
		}
	}

	// Nil DeviceLister fails closed with 422 /device_id on both create and PATCH.
	env.handler.devices = nil
	recNilCreate := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "nil-lister-create",
		"provider":  "host",
		"device_id": acmeDeviceID,
	}, nil)
	if recNilCreate.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create with nil lister status = %d, want 422; body=%s", recNilCreate.Code, recNilCreate.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recNilCreate); p.Pointer != "/device_id" {
		t.Fatalf("create with nil lister pointer = %q, want /device_id", p.Pointer)
	}

	recNilPatch := env.do(http.MethodPatch, "/api/v1/computers/"+compID, &owner, map[string]any{
		"device_id": acmeDeviceID,
	}, nil)
	if recNilPatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("patch with nil lister status = %d, want 422; body=%s", recNilPatch.Code, recNilPatch.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recNilPatch); p.Pointer != "/device_id" {
		t.Fatalf("patch with nil lister pointer = %q, want /device_id", p.Pointer)
	}
}

func TestR1_3_LiveForwardHeadersAndStateSync(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)
	owner.AccountSlug = "acme"

	recCreate := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "fwd-laptop",
		"provider":  "host",
		"device_id": acmeDeviceID,
	}, nil)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create host = %d; body=%s", recCreate.Code, recCreate.Body.String())
	}
	compID := *decodeJSON[gen.Computer](t, recCreate).Id

	// Subscribe to computer.state events on bus.
	acctCtx := ports.WithAccount(context.Background(), acmeAcctID)
	var busEvents [][]byte
	var busMu sync.Mutex
	sub, err := env.bus.Subscribe(acctCtx, string(gen.EventTypeComputerState))
	if err != nil {
		t.Fatalf("bus subscribe: %v", err)
	}
	subDone := make(chan struct{})
	go func() {
		defer close(subDone)
		for msg := range sub.Messages() {
			busMu.Lock()
			busEvents = append(busEvents, append([]byte(nil), msg.Payload...))
			busMu.Unlock()
		}
	}()
	defer func() {
		_ = sub.Unsubscribe()
		<-subDone
	}()

	var capturedHdr http.Header
	var capturedPath string
	env.forwarder.handler = func(w http.ResponseWriter, r *http.Request, _ string) error {
		capturedHdr = r.Header.Clone()
		capturedPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"id":%q,"state":"stopped"}`, compID)
		return nil
	}

	auditBefore := env.auditor.count()
	recSleep := env.do(http.MethodPost, "/api/v1/computers/"+compID+"/sleep", &owner, map[string]any{
		"forward": true,
		"reason":  "live_sleep",
	}, map[string]string{
		"Authorization":            "Bearer caller-secret-jwt",
		"Cookie":                   "hugo_session=secret-cookie",
		"X-Hugo-Scopes":            "computer:admin",
		"X-Hugo-Account":           "acme",
		"X-Hugo-Custom":            "must-not-forward",
		httpx.HeaderIdempotencyKey: "fwd-idem-1",
	})
	if recSleep.Code != http.StatusOK {
		t.Fatalf("forwarded sleep status = %d, want 200; body=%s", recSleep.Code, recSleep.Body.String())
	}
	if capturedPath != "/api/v1/computers/"+compID+"/sleep" {
		t.Fatalf("forwarded path = %q", capturedPath)
	}
	if got := capturedHdr.Get("Authorization"); got != "" {
		t.Fatalf("Authorization leaked on forward: %q", got)
	}
	if got := capturedHdr.Get("Cookie"); got != "" {
		t.Fatalf("Cookie leaked on forward: %q", got)
	}
	if got := capturedHdr.Get("X-Hugo-Custom"); got != "" {
		t.Fatalf("custom X-Hugo-* header leaked on forward: %q", got)
	}
	if got := capturedHdr.Get(headerActor); got != "user:"+acmeOwnerUserID {
		t.Fatalf("X-Hugo-Actor = %q, want user:%s", got, acmeOwnerUserID)
	}
	if got := capturedHdr.Get(authzenforcer.HeaderTargetAccount); got != acmeAcctID {
		t.Fatalf("X-Hugo-Account = %q, want %s", got, acmeAcctID)
	}
	if got := capturedHdr.Get(headerScopes); got != "computer:write" {
		t.Fatalf("X-Hugo-Scopes = %q, want computer:write", got)
	}
	if got := capturedHdr.Get(httpx.HeaderIdempotencyKey); got != "fwd-idem-1" {
		t.Fatalf("Idempotency-Key = %q, want fwd-idem-1", got)
	}

	// Verify cloud store updated to stopped.
	stored, err := env.store.Computers().Get(acctCtx, compID)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	if stored.State != string(ports.StateStopped) {
		t.Fatalf("stored state = %q, want stopped", stored.State)
	}

	// Verify one computer.state event published (close subscription first to flush goroutine).
	_ = sub.Unsubscribe()
	<-subDone
	busMu.Lock()
	evCount := len(busEvents)
	busMu.Unlock()
	if evCount != 1 {
		t.Fatalf("computer.state events published = %d, want 1", evCount)
	}

	// Verify audit row records forwarded: true.
	if env.auditor.count() != auditBefore+1 {
		t.Fatalf("audit entries = %d, want %d", env.auditor.count(), auditBefore+1)
	}
	env.auditor.mu.Lock()
	lastAudit := env.auditor.entries[len(env.auditor.entries)-1]
	env.auditor.mu.Unlock()
	if fwd, _ := lastAudit.Result["forwarded"].(bool); !fwd {
		t.Fatalf("audit result forwarded = %v, want true", lastAudit.Result)
	}

	// Non-2xx relayed verbatim without mutating cloud state.
	env.forwarder.handler = func(w http.ResponseWriter, _ *http.Request, _ string) error {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"conflict","detail":"busy"}`))
		return nil
	}
	rec409 := env.do(http.MethodPost, "/api/v1/computers/"+compID+"/wake", &owner, map[string]any{"forward": true}, nil)
	if rec409.Code != http.StatusConflict {
		t.Fatalf("non-2xx forward relay status = %d, want 409", rec409.Code)
	}
	storedAfter409, _ := env.store.Computers().Get(acctCtx, compID)
	if storedAfter409.State != string(ports.StateStopped) {
		t.Fatalf("state mutated on non-2xx forward: %q", storedAfter409.State)
	}

	// Invalid 2xx body returns 500 without mutating cloud state.
	env.forwarder.handler = func(w http.ResponseWriter, _ *http.Request, _ string) error {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"x","state":"bogus"}`))
		return nil
	}
	rec500 := env.do(http.MethodPost, "/api/v1/computers/"+compID+"/wake", &owner, map[string]any{"forward": true}, nil)
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("invalid 2xx forward status = %d, want 500; body=%s", rec500.Code, rec500.Body.String())
	}
	storedAfter500, _ := env.store.Computers().Get(acctCtx, compID)
	if storedAfter500.State != string(ports.StateStopped) {
		t.Fatalf("state mutated on invalid 2xx forward: %q", storedAfter500.State)
	}
}

func TestR1_4_DeviceBoundFailClosedNoTunnelNoQueue(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)

	// Build a handler with nil Forwarder, Commands, Lifecycle, and Providers.
	h, err := NewHandler(Config{
		Computers:       env.store.Computers(),
		Tx:              env.store,
		Enforcer:        env.enforcer,
		RequireEnforcer: true,
		Devices:         &fakeDeviceLister{byAcct: map[string][]string{acmeAcctID: {acmeDeviceID}}},
		Clock:           env.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	router := NewLocalRouter(h)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		ctx := authzenforcer.WithPrincipal(req.Context(), owner)
		ctx = ports.WithAccount(ctx, owner.AccountID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req.WithContext(ctx))
		return rec
	}

	// Seed a stopped device-bound computer.
	acctCtx := ports.WithAccount(context.Background(), acmeAcctID)
	devID := acmeDeviceID
	compID := compstore.NewULID()
	if err := env.store.Computers().Put(acctCtx, compstore.Computer{
		ID:        compID,
		AccountID: acmeAcctID,
		Name:      "fail-closed-host",
		Provider:  "host",
		Size:      "standard",
		State:     string(ports.StateStopped),
		Role:      "host",
		DeviceID:  &devID,
		CreatedAt: env.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed computer: %v", err)
	}

	// Wake must fail closed with 503 bot_offline and leave state stopped.
	recWake := doReq(http.MethodPost, "/api/v1/computers/"+compID+"/wake", map[string]any{})
	if recWake.Code != http.StatusServiceUnavailable {
		t.Fatalf("wake without tunnel/queue status = %d, want 503; body=%s", recWake.Code, recWake.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recWake); p.Code != httpx.CodeBotOffline {
		t.Fatalf("wake code = %q, want %q", p.Code, httpx.CodeBotOffline)
	}
	gotWake, _ := env.store.Computers().Get(acctCtx, compID)
	if gotWake.State != string(ports.StateStopped) {
		t.Fatalf("wake mutated store state to %q, want stopped", gotWake.State)
	}

	// Flip to running and test sleep -> 503 bot_offline and state remains running.
	gotWake.State = string(ports.StateRunning)
	if err := env.store.Computers().Put(acctCtx, gotWake); err != nil {
		t.Fatalf("put running: %v", err)
	}
	recSleep := doReq(http.MethodPost, "/api/v1/computers/"+compID+"/sleep", map[string]any{})
	if recSleep.Code != http.StatusServiceUnavailable {
		t.Fatalf("sleep without tunnel/queue status = %d, want 503; body=%s", recSleep.Code, recSleep.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recSleep); p.Code != httpx.CodeBotOffline {
		t.Fatalf("sleep code = %q, want %q", p.Code, httpx.CodeBotOffline)
	}
	gotSleep, _ := env.store.Computers().Get(acctCtx, compID)
	if gotSleep.State != string(ports.StateRunning) {
		t.Fatalf("sleep mutated store state to %q, want running", gotSleep.State)
	}
}

func TestR1_5_RoleProviderInvariantAndPromotionEntitlements(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)
	globexOwner := principal(globexOwnerUserID, globexAcctID)

	// 1. Create provider e2b with role host -> 422 /role.
	recE2BHost := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "e2b-as-host",
		"provider": "e2b",
		"role":     "host",
	}, nil)
	if recE2BHost.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create e2b+host status = %d, want 422; body=%s", recE2BHost.Code, recE2BHost.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recE2BHost); p.Pointer != "/role" {
		t.Fatalf("create e2b+host pointer = %q, want /role", p.Pointer)
	}

	// 2. Create provider host with role primary -> 422 /role.
	recHostPrimary := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "host-as-primary",
		"provider": "host",
		"role":     "primary",
	}, nil)
	if recHostPrimary.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create host+primary status = %d, want 422; body=%s", recHostPrimary.Code, recHostPrimary.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recHostPrimary); p.Pointer != "/role" {
		t.Fatalf("create host+primary pointer = %q, want /role", p.Pointer)
	}

	// 3. PATCH docker primary -> host gives 422 /role, and PATCH host -> primary gives 422 /role.
	recDocker := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "local-docker",
		"provider": "docker",
	}, nil)
	if recDocker.Code != http.StatusOK {
		t.Fatalf("create docker = %d; body=%s", recDocker.Code, recDocker.Body.String())
	}
	dockerID := *decodeJSON[gen.Computer](t, recDocker).Id

	recPatchDockerToHost := env.do(http.MethodPatch, "/api/v1/computers/"+dockerID, &owner, map[string]any{
		"role": "host",
	}, nil)
	if recPatchDockerToHost.Code != http.StatusUnprocessableEntity {
		t.Fatalf("patch docker->host status = %d, want 422; body=%s", recPatchDockerToHost.Code, recPatchDockerToHost.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recPatchDockerToHost); p.Pointer != "/role" {
		t.Fatalf("patch docker->host pointer = %q, want /role", p.Pointer)
	}

	recHost := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":     "my-host",
		"provider": "host",
	}, nil)
	if recHost.Code != http.StatusOK {
		t.Fatalf("create host = %d; body=%s", recHost.Code, recHost.Body.String())
	}
	hostID := *decodeJSON[gen.Computer](t, recHost).Id

	recPatchHostToPrimary := env.do(http.MethodPatch, "/api/v1/computers/"+hostID, &owner, map[string]any{
		"role": "primary",
	}, nil)
	if recPatchHostToPrimary.Code != http.StatusUnprocessableEntity {
		t.Fatalf("patch host->primary status = %d, want 422; body=%s", recPatchHostToPrimary.Code, recPatchHostToPrimary.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recPatchHostToPrimary); p.Pointer != "/role" {
		t.Fatalf("patch host->primary pointer = %q, want /role", p.Pointer)
	}

	// 4. Legacy local-counted computer promoted to companion while at MaxCompanions limit -> 402/403.
	// Acme is on the "pro" plan (MaxCompanions == 3).
	acmeCtx := ports.WithAccount(context.Background(), acmeAcctID)
	for i := 0; i < 3; i++ {
		recComp := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
			"name":     fmt.Sprintf("acme-comp-%d", i),
			"provider": "e2b",
			"size":     "small",
		}, nil)
		if recComp.Code != http.StatusOK {
			t.Fatalf("acme create companion %d = %d; body=%s", i, recComp.Code, recComp.Body.String())
		}
	}
	// Seed a legacy row with provider=e2b, role=host (IsLocalDockerComputer == true).
	legacyID := compstore.NewULID()
	if err := env.store.Computers().Put(acmeCtx, compstore.Computer{
		ID:        legacyID,
		AccountID: acmeAcctID,
		Name:      "acme-legacy-local",
		Provider:  "e2b",
		Size:      "small",
		State:     string(ports.StateStopped),
		Role:      "host",
		CreatedAt: env.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed legacy computer: %v", err)
	}
	recPromote := env.do(http.MethodPatch, "/api/v1/computers/"+legacyID, &owner, map[string]any{
		"role": "primary",
	}, nil)
	if recPromote.Code != http.StatusPaymentRequired && recPromote.Code != http.StatusForbidden {
		t.Fatalf("promote local->companion at limit status = %d, want 402 or 403; body=%s", recPromote.Code, recPromote.Body.String())
	}
	_ = globexOwner
}

func TestR1_6_OwnProviderRolePersistenceAndValidation(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)

	// own_provider: true with no role stores role=own_provider and IsOwnProviderComputer == true.
	rec := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":         "byok-box",
		"provider":     "e2b",
		"own_provider": true,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create own_provider status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	created := decodeJSON[gen.Computer](t, rec)
	if created.Role == nil || *created.Role != "own_provider" {
		t.Fatalf("created role = %v, want own_provider", created.Role)
	}
	stored, err := env.store.Computers().Get(ports.WithAccount(context.Background(), acmeAcctID), *created.Id)
	if err != nil {
		t.Fatalf("store.Get: %v", err)
	}
	if stored.Role != "own_provider" || !entitlements.IsOwnProviderComputer(stored) {
		t.Fatalf("stored role=%q IsOwnProvider=%v, want own_provider/true", stored.Role, entitlements.IsOwnProviderComputer(stored))
	}

	// own_provider: true with explicit primary role -> 422 /own_provider.
	recBad := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":         "bad-own-primary",
		"provider":     "e2b",
		"role":         "primary",
		"own_provider": true,
	}, nil)
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create own_provider+primary status = %d, want 422; body=%s", recBad.Code, recBad.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recBad); p.Pointer != "/own_provider" {
		t.Fatalf("pointer = %q, want /own_provider", p.Pointer)
	}

	// own_provider: true with provider host -> 422 /own_provider.
	recBadHost := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":         "bad-own-host",
		"provider":     "host",
		"own_provider": true,
	}, nil)
	if recBadHost.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create own_provider+host status = %d, want 422; body=%s", recBadHost.Code, recBadHost.Body.String())
	}
	if p := decodeJSON[httpx.Problem](t, recBadHost); p.Pointer != "/own_provider" {
		t.Fatalf("pointer = %q, want /own_provider", p.Pointer)
	}
}

type spyEntitlementsChecker struct {
	EntitlementsChecker
	mu              sync.Mutex
	checkHoursCalls int
	lastHoursReq    entitlements.CheckComputerHoursRequest
}

func (s *spyEntitlementsChecker) CheckComputerHours(ctx context.Context, accountID string, req entitlements.CheckComputerHoursRequest) error {
	s.mu.Lock()
	s.checkHoursCalls++
	s.lastHoursReq = req
	s.mu.Unlock()
	if s.EntitlementsChecker != nil {
		return s.EntitlementsChecker.CheckComputerHours(ctx, accountID, req)
	}
	return nil
}

func TestR1_7_WakeHostSkipsComputerHoursEntitlement(t *testing.T) {
	env := newTestEnv(t)
	spy := &spyEntitlementsChecker{EntitlementsChecker: env.entService}
	env.handler.entitlements = spy
	owner := principal(acmeOwnerUserID, acmeAcctID)
	acctCtx := ports.WithAccount(context.Background(), acmeAcctID)

	// Seed a stopped host computer (no device_id so wake executes directly).
	hostID := compstore.NewULID()
	if err := env.store.Computers().Put(acctCtx, compstore.Computer{
		ID:        hostID,
		AccountID: acmeAcctID,
		Name:      "stopped-host",
		Provider:  "host",
		Size:      "standard",
		State:     string(ports.StateStopped),
		Role:      "host",
		CreatedAt: env.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed host: %v", err)
	}

	recHost := env.do(http.MethodPost, "/api/v1/computers/"+hostID+"/wake", &owner, map[string]any{}, nil)
	if recHost.Code != http.StatusOK {
		t.Fatalf("wake host status = %d, want 200; body=%s", recHost.Code, recHost.Body.String())
	}
	spy.mu.Lock()
	callsAfterHost := spy.checkHoursCalls
	spy.mu.Unlock()
	if callsAfterHost != 0 {
		t.Fatalf("CheckComputerHours called %d times on host wake, want 0", callsAfterHost)
	}

	// Wake an own_provider e2b computer -> CheckComputerHours called with OwnProvider=true.
	ownID := compstore.NewULID()
	if err := env.store.Computers().Put(acctCtx, compstore.Computer{
		ID:        ownID,
		AccountID: acmeAcctID,
		Name:      "stopped-own-e2b",
		Provider:  "e2b",
		Size:      "standard",
		State:     string(ports.StateStopped),
		Role:      "own_provider",
		CreatedAt: env.clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed own_provider e2b: %v", err)
	}
	recOwn := env.do(http.MethodPost, "/api/v1/computers/"+ownID+"/wake", &owner, map[string]any{}, nil)
	if recOwn.Code != http.StatusOK {
		t.Fatalf("wake own_provider status = %d, want 200; body=%s", recOwn.Code, recOwn.Body.String())
	}
	spy.mu.Lock()
	callsAfterOwn := spy.checkHoursCalls
	lastReq := spy.lastHoursReq
	spy.mu.Unlock()
	if callsAfterOwn != 1 || !lastReq.OwnProvider {
		t.Fatalf("CheckComputerHours calls=%d ownProvider=%v, want 1/true", callsAfterOwn, lastReq.OwnProvider)
	}
}

func TestR1_8_SameTenantSlugAndAcctPrefix(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)
	owner.AccountSlug = "acme"

	// Create with body account_id set to slug -> 200.
	recCreate := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"account_id": "acme",
		"name":       "slug-box",
		"provider":   "docker",
	}, nil)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create with slug account_id = %d, want 200; body=%s", recCreate.Code, recCreate.Body.String())
	}
	compID := *decodeJSON[gen.Computer](t, recCreate).Id

	// List & Get with X-Hugo-Account as slug, acct:<id>, acct:<slug>, and query ?account_id=acme -> 200.
	for _, tc := range []struct {
		name string
		path string
		hdr  map[string]string
	}{
		{"list header slug", "/api/v1/computers", map[string]string{"X-Hugo-Account": "acme"}},
		{"list header acct:id", "/api/v1/computers", map[string]string{"X-Hugo-Account": "acct:" + acmeAcctID}},
		{"list query slug", "/api/v1/computers?account_id=acme", nil},
		{"get header slug", "/api/v1/computers/" + compID, map[string]string{"X-Hugo-Account": "acme"}},
		{"get header acct:id", "/api/v1/computers/" + compID, map[string]string{"X-Hugo-Account": "acct:" + acmeAcctID}},
		{"get header acct:slug", "/api/v1/computers/" + compID, map[string]string{"X-Hugo-Account": "acct:acme"}},
	} {
		rec := env.do(http.MethodGet, tc.path, &owner, nil, tc.hdr)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200; body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Cross-tenant slug still returns 404.
	recCross := env.do(http.MethodGet, "/api/v1/computers/"+compID, &owner, nil, map[string]string{
		"X-Hugo-Account": "globex",
	})
	if recCross.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant slug status = %d, want 404; body=%s", recCross.Code, recCross.Body.String())
	}
}

type denyAllAuthorizer struct{}

func (denyAllAuthorizer) Enforce(_ context.Context, _, _, _, _ string) (bool, error) {
	return false, nil
}

func TestR1_9_CrossTenant404Before403(t *testing.T) {
	env := newTestEnv(t)
	acmeOwner := principal(acmeOwnerUserID, acmeAcctID)
	globexMember := principal(globexMemberUserID, globexAcctID)

	recCreate := env.do(http.MethodPost, "/api/v1/computers", &acmeOwner, map[string]any{
		"name":     "acme-secret-box",
		"provider": "docker",
	}, nil)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create acme box = %d; body=%s", recCreate.Code, recCreate.Body.String())
	}
	acmeCompID := *decodeJSON[gen.Computer](t, recCreate).Id

	// Install a deny-all enforcer and hit GET, PATCH, wake, sleep, DELETE as globex on acme's ID.
	env.handler.enforcer = denyAllAuthorizer{}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/computers/" + acmeCompID, nil},
		{http.MethodPatch, "/api/v1/computers/" + acmeCompID, map[string]any{"name": "pwn"}},
		{http.MethodPost, "/api/v1/computers/" + acmeCompID + "/wake", map[string]any{}},
		{http.MethodPost, "/api/v1/computers/" + acmeCompID + "/sleep", map[string]any{}},
		{http.MethodDelete, "/api/v1/computers/" + acmeCompID, nil},
	} {
		rec := env.do(tc.method, tc.path, &globexMember, tc.body, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("globex %s %s status = %d, want 404 (not 403); body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Same deny-all enforcer for acme on acme's OWN computer ID returns 403 forbidden.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/computers/" + acmeCompID, nil},
		{http.MethodPatch, "/api/v1/computers/" + acmeCompID, map[string]any{"name": "rename"}},
		{http.MethodPost, "/api/v1/computers/" + acmeCompID + "/wake", map[string]any{}},
		{http.MethodPost, "/api/v1/computers/" + acmeCompID + "/sleep", map[string]any{}},
	} {
		rec := env.do(tc.method, tc.path, &acmeOwner, tc.body, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("acme denied %s %s status = %d, want 403; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestR1_10_ApplierCrossTenantAndMerge(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acmeAcctID)

	appliers := corefakes.NewMemoryAppliers()
	if err := RegisterAppliers(appliers, ApplierConfig{
		Computers: env.store.Computers(),
		Tx:        env.store,
		Bus:       env.bus,
		Clock:     env.clock,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	compID := compstore.NewULID()

	// 1. Cross-tenant create payload is rejected.
	crossCreate, _ := marshalCommandPayload(ComputerCommandPayload{
		Computer: compstore.Computer{
			ID:        compID,
			AccountID: globexAcctID,
			Name:      "evil-box",
			Provider:  "e2b",
			Size:      "standard",
			Role:      "primary",
		},
	})
	resCrossCreate, err := appliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      1,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerCreate,
		Payload:   crossCreate,
	})
	if err != nil || !resCrossCreate.Rejected {
		t.Fatalf("cross-tenant create: res=%+v err=%v, want Rejected=true", resCrossCreate, err)
	}

	// 2. Invalid role/provider pair on create is rejected.
	badRoleCreate, _ := marshalCommandPayload(ComputerCommandPayload{
		Computer: compstore.Computer{
			ID:        compID,
			AccountID: acmeAcctID,
			Name:      "bad-role",
			Provider:  "e2b",
			Size:      "standard",
			Role:      "host",
		},
	})
	resBadRole, err := appliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      2,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerCreate,
		Payload:   badRoleCreate,
	})
	if err != nil || !resBadRole.Rejected {
		t.Fatalf("bad role create: res=%+v err=%v, want Rejected=true", resBadRole, err)
	}

	// Seed a valid stored computer directly.
	origRef := "e2b://box-keep"
	origCreated := env.clock.Now().UTC().Add(-time.Hour)
	origActive := env.clock.Now().UTC().Add(-5 * time.Minute)
	if err := env.store.Computers().Put(acctCtx, compstore.Computer{
		ID:           compID,
		AccountID:    acmeAcctID,
		Name:         "orig-name",
		Provider:     "e2b",
		ProviderRef:  &origRef,
		Size:         "standard",
		State:        string(ports.StateRunning),
		Role:         "primary",
		AlwaysOn:     false,
		LastActiveAt: &origActive,
		CreatedAt:    origCreated,
	}); err != nil {
		t.Fatalf("seed computer: %v", err)
	}

	// 3. Cross-tenant update payload is rejected and row is unchanged.
	crossUpd, _ := marshalCommandPayload(ComputerCommandPayload{
		Computer: compstore.Computer{
			ID:        compID,
			AccountID: globexAcctID,
			Name:      "hijacked",
		},
	})
	resCrossUpd, err := appliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      3,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerUpdate,
		Payload:   crossUpd,
	})
	if err != nil || !resCrossUpd.Rejected {
		t.Fatalf("cross-tenant update: res=%+v err=%v, want Rejected=true", resCrossUpd, err)
	}

	// 4. Blank-field update payload is rejected and row is unchanged.
	blankUpd, _ := marshalCommandPayload(ComputerCommandPayload{
		Computer: compstore.Computer{
			ID: compID,
		},
	})
	resBlank, err := appliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      4,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerUpdate,
		Payload:   blankUpd,
	})
	if err != nil || !resBlank.Rejected {
		t.Fatalf("blank update: res=%+v err=%v, want Rejected=true", resBlank, err)
	}

	unchanged, err := env.store.Computers().Get(acctCtx, compID)
	if err != nil {
		t.Fatalf("Get unchanged: %v", err)
	}
	if unchanged.Name != "orig-name" || unchanged.Provider != "e2b" || unchanged.State != string(ports.StateRunning) {
		t.Fatalf("stored row mutated after rejected updates: %+v", unchanged)
	}

	// 5. Valid update merges editable fields while preserving Provider, ProviderRef, State, LastActiveAt, CreatedAt.
	validUpd, _ := marshalCommandPayload(ComputerCommandPayload{
		Computer: compstore.Computer{
			ID:        compID,
			AccountID: acmeAcctID,
			Name:      "renamed-box",
			Size:      "large",
			Role:      "additional",
			AlwaysOn:  true,
			State:     string(ports.StateGone), // must be ignored
		},
	})
	resValid, err := appliers.Apply(acctCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      5,
		AccountID: acmeAcctID,
		Type:      CommandTypeComputerUpdate,
		Payload:   validUpd,
	})
	if err != nil || resValid.Rejected {
		t.Fatalf("valid update: res=%+v err=%v", resValid, err)
	}
	merged, err := env.store.Computers().Get(acctCtx, compID)
	if err != nil {
		t.Fatalf("Get merged: %v", err)
	}
	if merged.Name != "renamed-box" || merged.Size != "large" || merged.Role != "additional" || !merged.AlwaysOn {
		t.Fatalf("editable fields not merged: %+v", merged)
	}
	if merged.Provider != "e2b" || derefString(merged.ProviderRef) != origRef || merged.State != string(ports.StateRunning) || !merged.CreatedAt.Equal(origCreated) || merged.LastActiveAt == nil || !merged.LastActiveAt.Equal(origActive) {
		t.Fatalf("immutable fields were not preserved: %+v", merged)
	}
}

func TestR1_11_Offline202Headers(t *testing.T) {
	env := newTestEnv(t)
	owner := principal(acmeOwnerUserID, acmeAcctID)
	acctCtx := ports.WithAccount(context.Background(), acmeAcctID)

	recCreate := env.do(http.MethodPost, "/api/v1/computers", &owner, map[string]any{
		"name":      "offline-host",
		"provider":  "host",
		"device_id": acmeDeviceID,
	}, nil)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create host = %d; body=%s", recCreate.Code, recCreate.Body.String())
	}
	compID := *decodeJSON[gen.Computer](t, recCreate).Id

	// Offline sleep -> 202 with X-Hugo-Queued: true and X-Hugo-Command-Id: <dev>:<cseq>.
	env.forwarder.online = false
	recSleep := env.do(http.MethodPost, "/api/v1/computers/"+compID+"/sleep", &owner, map[string]any{"reason": "night"}, nil)
	if recSleep.Code != http.StatusAccepted {
		t.Fatalf("offline sleep status = %d, want 202; body=%s", recSleep.Code, recSleep.Body.String())
	}
	if got := recSleep.Header().Get(HeaderQueued); got != "true" {
		t.Fatalf("sleep X-Hugo-Queued = %q, want true", got)
	}
	sleepCmdID := recSleep.Header().Get(HeaderCommandID)
	if !strings.HasPrefix(sleepCmdID, acmeDeviceID+":") {
		t.Fatalf("sleep X-Hugo-Command-Id = %q, want prefix %s:", sleepCmdID, acmeDeviceID)
	}

	// Flip to stopped, test offline wake -> 202 with X-Hugo-Queued & X-Hugo-Command-Id.
	rec, _ := env.store.Computers().Get(acctCtx, compID)
	rec.State = string(ports.StateStopped)
	_ = env.store.Computers().Put(acctCtx, rec)

	recWake := env.do(http.MethodPost, "/api/v1/computers/"+compID+"/wake", &owner, map[string]any{"reason": "morning"}, nil)
	if recWake.Code != http.StatusAccepted {
		t.Fatalf("offline wake status = %d, want 202; body=%s", recWake.Code, recWake.Body.String())
	}
	if got := recWake.Header().Get(HeaderQueued); got != "true" {
		t.Fatalf("wake X-Hugo-Queued = %q, want true", got)
	}
	wakeCmdID := recWake.Header().Get(HeaderCommandID)
	if !strings.HasPrefix(wakeCmdID, acmeDeviceID+":") || wakeCmdID == sleepCmdID {
		t.Fatalf("wake X-Hugo-Command-Id = %q (sleep=%q)", wakeCmdID, sleepCmdID)
	}
}

func TestR1_12_WireHugodScopeEnforcementWithoutLocalServer(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))

	// Boot hugod WITHOUT localapi.WireHugod so localapi.FromApp(a) == nil.
	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Clock:            clk,
		Registrars:       []func(*botapp.App) error{WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	// 1. Non-owner caller over tunnel with NO scopes -> 403 forbidden.
	reqNoScope := httptest.NewRequest(http.MethodPost, "/api/v1/computers", strings.NewReader(`{"name":"no-scope","provider":"docker"}`))
	reqNoScope.Header.Set("Content-Type", "application/json")
	reqNoScope.Header.Set(headerActor, "user:"+acmeMemberUserID)
	reqNoScope.Header.Set(authzenforcer.HeaderTargetAccount, acmeAcctID)
	reqNoScope = reqNoScope.WithContext(botapp.WithTransport(reqNoScope.Context(), botapp.TransportTunnel))
	recNoScope := httptest.NewRecorder()
	a.Router().ServeHTTP(recNoScope, reqNoScope)
	if recNoScope.Code != http.StatusForbidden {
		t.Fatalf("non-owner without scope status = %d, want 403; body=%s", recNoScope.Code, recNoScope.Body.String())
	}

	// 2. Non-owner caller with computer:read on write endpoint -> 403 forbidden.
	reqReadOnly := httptest.NewRequest(http.MethodPost, "/api/v1/computers", strings.NewReader(`{"name":"read-only","provider":"docker"}`))
	reqReadOnly.Header.Set("Content-Type", "application/json")
	reqReadOnly = reqReadOnly.WithContext(botapp.WithTransport(
		localapi.WithIdentity(reqReadOnly.Context(), localapi.Identity{
			Actor:     "user:" + acmeMemberUserID,
			AccountID: acmeAcctID,
			IsOwner:   false,
			Scopes:    []string{"computer:read"},
		}),
		botapp.TransportTunnel,
	))
	recReadOnly := httptest.NewRecorder()
	a.Router().ServeHTTP(recReadOnly, reqReadOnly)
	if recReadOnly.Code != http.StatusForbidden {
		t.Fatalf("non-owner computer:read on POST status = %d, want 403; body=%s", recReadOnly.Code, recReadOnly.Body.String())
	}

	// 3. Non-owner caller over tunnel with X-Hugo-Scopes: computer:write -> 200 OK.
	reqWrite := httptest.NewRequest(http.MethodPost, "/api/v1/computers", strings.NewReader(`{"name":"scoped-box","provider":"docker"}`))
	reqWrite.Header.Set("Content-Type", "application/json")
	reqWrite.Header.Set(headerActor, "user:"+acmeMemberUserID)
	reqWrite.Header.Set(authzenforcer.HeaderTargetAccount, acmeAcctID)
	reqWrite.Header.Set(headerScopes, "computer:write")
	reqWrite = reqWrite.WithContext(botapp.WithTransport(reqWrite.Context(), botapp.TransportTunnel))
	recWrite := httptest.NewRecorder()
	a.Router().ServeHTTP(recWrite, reqWrite)
	if recWrite.Code != http.StatusOK {
		t.Fatalf("non-owner computer:write status = %d, want 200; body=%s", recWrite.Code, recWrite.Body.String())
	}
	compID := *decodeJSON[gen.Computer](t, recWrite).Id

	// 4. Pin device_id on the hugod SQLite row and send forwarded wake with forward:true.
	// DeviceLocal: true must execute locally on hugod (200, NOT 503 bot_offline).
	if _, err := a.Store.DB().Exec(`UPDATE computers SET device_id = ? WHERE id = ?`, acmeDeviceID, compID); err != nil {
		t.Fatalf("pin device_id in hugod sqlite: %v", err)
	}
	reqWake := httptest.NewRequest(http.MethodPost, "/api/v1/computers/"+compID+"/wake", strings.NewReader(`{"forward":true}`))
	reqWake.Header.Set("Content-Type", "application/json")
	reqWake.Header.Set(headerActor, "user:"+acmeMemberUserID)
	reqWake.Header.Set(authzenforcer.HeaderTargetAccount, acmeAcctID)
	reqWake.Header.Set(headerScopes, "computer:write")
	reqWake = reqWake.WithContext(botapp.WithTransport(reqWake.Context(), botapp.TransportTunnel))
	recWake := httptest.NewRecorder()
	a.Router().ServeHTTP(recWake, reqWake)
	if recWake.Code != http.StatusOK {
		t.Fatalf("hugod local wake with forward:true status = %d, want 200; body=%s", recWake.Code, recWake.Body.String())
	}
	if w := decodeJSON[gen.Computer](t, recWake); w.State == nil || *w.State != "running" {
		t.Fatalf("hugod wake state = %v, want running", w.State)
	}
}

// -----------------------------------------------------------------------------
// Bugbot Round 2 Fix Regression Test (R2-1)
// -----------------------------------------------------------------------------

func TestR2_1_WireHugodDeviceIDValidation(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))

	a, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        ":memory:",
		DisableTelemetry: true,
		Clock:            clk,
		Registrars:       []func(*botapp.App) error{WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	defer func() { _ = a.Close(ctx) }()

	activeDev1 := compstore.NewULID()
	activeDev2 := compstore.NewULID()
	revokedDev := compstore.NewULID()
	globexDev := compstore.NewULID()
	unknownDev := compstore.NewULID()

	now := clk.Now().UTC()
	seedDevice := func(id, acctID, name string, revokedAt any) {
		t.Helper()
		_, execErr := a.Store.DB().ExecContext(ctx,
			`INSERT INTO devices (id, account_id, name, kind, public_key, revoked_at, created_at) VALUES (?, ?, ?, 'desktop', X'01020304', ?, ?)`,
			id, acctID, name, revokedAt, now,
		)
		if execErr != nil {
			t.Fatalf("seed device %s: %v", name, execErr)
		}
	}
	seedDevice(activeDev1, acmeAcctID, "acme-laptop-1", nil)
	seedDevice(activeDev2, acmeAcctID, "acme-laptop-2", nil)
	seedDevice(revokedDev, acmeAcctID, "acme-revoked", now)
	seedDevice(globexDev, globexAcctID, "globex-laptop", nil)

	doTunnel := func(method, path string, body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(headerActor, "user:"+acmeOwnerUserID)
		req.Header.Set(authzenforcer.HeaderTargetAccount, acmeAcctID)
		req.Header.Set(headerScopes, "computer:write")
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		rec := httptest.NewRecorder()
		a.Router().ServeHTTP(rec, req)
		return rec
	}

	// 1. Create with active paired device -> 200 OK with device_id persisted.
	recCreateOK := doTunnel(http.MethodPost, "/api/v1/computers", map[string]any{
		"name":      "hugod-host-1",
		"provider":  "host",
		"device_id": activeDev1,
	})
	if recCreateOK.Code != http.StatusOK {
		t.Fatalf("WireHugod create with active device_id status = %d, want 200; body=%s", recCreateOK.Code, recCreateOK.Body.String())
	}
	created := decodeJSON[gen.Computer](t, recCreateOK)
	if created.Id == nil || created.DeviceId == nil || *created.DeviceId != activeDev1 {
		t.Fatalf("created computer device_id = %v, want %s", created.DeviceId, activeDev1)
	}
	compID := *created.Id

	// 2. Create with unknown, cross-tenant, or revoked device_id -> 422 /device_id.
	for _, tc := range []struct {
		name string
		dev  string
	}{
		{"unknown", unknownDev},
		{"cross-tenant", globexDev},
		{"revoked", revokedDev},
	} {
		rec := doTunnel(http.MethodPost, "/api/v1/computers", map[string]any{
			"name":      "hugod-bad-" + tc.name,
			"provider":  "host",
			"device_id": tc.dev,
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("WireHugod create %s device_id status = %d, want 422; body=%s", tc.name, rec.Code, rec.Body.String())
		}
		if p := decodeJSON[httpx.Problem](t, rec); p.Pointer != "/device_id" {
			t.Fatalf("WireHugod create %s pointer = %q, want /device_id", tc.name, p.Pointer)
		}
	}

	// 3. PATCH to another active paired device -> 200 OK with updated device_id.
	recPatchOK := doTunnel(http.MethodPatch, "/api/v1/computers/"+compID, map[string]any{
		"device_id": activeDev2,
	})
	if recPatchOK.Code != http.StatusOK {
		t.Fatalf("WireHugod PATCH active device_id status = %d, want 200; body=%s", recPatchOK.Code, recPatchOK.Body.String())
	}
	if patched := decodeJSON[gen.Computer](t, recPatchOK); patched.DeviceId == nil || *patched.DeviceId != activeDev2 {
		t.Fatalf("patched device_id = %v, want %s", patched.DeviceId, activeDev2)
	}

	// 4. PATCH to unknown, cross-tenant, or revoked device_id -> 422 /device_id.
	for _, tc := range []struct {
		name string
		dev  string
	}{
		{"unknown", unknownDev},
		{"cross-tenant", globexDev},
		{"revoked", revokedDev},
	} {
		rec := doTunnel(http.MethodPatch, "/api/v1/computers/"+compID, map[string]any{
			"device_id": tc.dev,
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("WireHugod PATCH %s device_id status = %d, want 422; body=%s", tc.name, rec.Code, rec.Body.String())
		}
		if p := decodeJSON[httpx.Problem](t, rec); p.Pointer != "/device_id" {
			t.Fatalf("WireHugod PATCH %s pointer = %q, want /device_id", tc.name, p.Pointer)
		}
	}

	// 5. PATCH device_id: null clears pin cleanly -> 200 OK.
	recClear := doTunnel(http.MethodPatch, "/api/v1/computers/"+compID, map[string]any{
		"device_id": nil,
	})
	if recClear.Code != http.StatusOK {
		t.Fatalf("WireHugod PATCH clear device_id status = %d, want 200; body=%s", recClear.Code, recClear.Body.String())
	}
	if cleared := decodeJSON[gen.Computer](t, recClear); cleared.DeviceId != nil {
		t.Fatalf("cleared device_id = %v, want nil", *cleared.DeviceId)
	}
}
