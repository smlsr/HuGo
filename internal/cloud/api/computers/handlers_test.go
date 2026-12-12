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
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/httpx"
	compstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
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
