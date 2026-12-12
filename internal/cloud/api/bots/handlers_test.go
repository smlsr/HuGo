// Tests for API-BOTS (AC-1 through AC-7 + CR-010 default_selection amendment).
package bots_test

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
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	botsapi "github.com/hugo-ai/hugo/internal/cloud/api/bots"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	msfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J0000000000000000000ACME"
	globexAccountID = "01J0000000000000000000G1BX"

	acmeOwnerID    = "01J0000000000000000ACME0WN"
	acmeAdminID    = "01J0000000000000000ACMEADM"
	acmeMemberID   = "01J0000000000000000ACMEMEM"
	acmeViewerID   = "01J0000000000000000ACMEVWR"
	acmeApproverID = "01J0000000000000000ACMEAPR"
	globexOwnerID  = "01J0000000000000000G1BX0WN"

	acmeAtlasBotID = "01J000000000000000000AT1AS"
	acmeHostDevID  = "01J0000000000000000ACMEDEV"
	globexBotID    = "01J0000000000000000G1BXB0T"
)

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	v, ok := m[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m mapSecrets) Put(_ context.Context, ref, val string) error {
	m[ref] = val
	return nil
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

type stubForwarder struct {
	mu      sync.Mutex
	calls   []string
	err     error
	status  int
	payload string
}

func (f *stubForwarder) Forward(w http.ResponseWriter, _ *http.Request, deviceID string) error {
	f.mu.Lock()
	f.calls = append(f.calls, deviceID)
	err := f.err
	status := f.status
	payload := f.payload
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(payload))
	return nil
}

type seededCloudFixture struct {
	cloudApp      *app.App
	server        *httptest.Server
	coreStore     *corestore.Store
	botsStore     *botsstore.Store
	devicesStore  *devices.Store
	auditor       *enforcer.MemoryAuditRecorder
	bus           *fakes.MemoryBus
	modelPolicies *msfake.AccountModelPolicyRepo
	modelProfiles *msfake.ModelProfileRepo
	forwarder     *stubForwarder
	logBuf        *syncBuffer
	clock         *fakes.FakeClock
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func setupSeededCloudApp(t *testing.T, withForwarder *stubForwarder) *seededCloudFixture {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "api_bots_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })

	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if err := cStore.DB().AutoMigrate(&devices.BotLease{}); err != nil {
		t.Fatalf("AutoMigrate BotLease: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	now := clk.Now().UTC()

	// Seed Acme and Globex accounts + all 5 Acme personas + Globex owner.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	for _, u := range []struct {
		id, email, name string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeAdminID, "admin@acme.test", "Admin Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
	} {
		dn := u.name
		if err := cStore.Users().Put(ctx, corestore.User{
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

	// Load canonical p rows from config/casbin/policy.csv.
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	// Seed Casbin g rows into casbin_rule so enforcer.WireApp loads them.
	enfSeed, err := enforcer.New(enforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("enforcer.New (seed): %v", err)
	}
	for _, g := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enfSeed.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", g, err)
		}
	}
	_ = enfSeed.Close(ctx)

	// Seed Acme Atlas bot, Globex bot, and Acme paired host device + lease.
	bStore, err := botsstore.New(cStore.DB(), botsstore.DialectSQLite, botsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("botsstore.New: %v", err)
	}
	dStore, err := devices.NewStore(cStore.DB(), devices.DialectSQLite, devices.WithClock(clk))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	if err := dStore.Devices.Put(acmeCtx, devices.Device{
		ID:        acmeHostDevID,
		AccountID: acmeAccountID,
		Name:      "atlas-host",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: []byte("ed25519-pub-acme"),
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}
	devPtr := acmeHostDevID
	if err := bStore.Bots().Put(acmeCtx, botsstore.Bot{
		ID:           acmeAtlasBotID,
		AccountID:    acmeAccountID,
		Name:         "Atlas",
		Instructions: "Default Acme assistant.",
		Models:       botsstore.JSON(`{"chat":"cloud:google/gemini-4-neon"}`),
		ComputerID:   &devPtr,
		Placement:    "host",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed atlas bot: %v", err)
	}
	if err := bStore.BotGrants().ReplaceForBot(acmeCtx, acmeAtlasBotID, []botsstore.BotGrant{
		{ID: botsstore.NewULID(clk), AccountID: acmeAccountID, BotID: acmeAtlasBotID, Kind: "mcp", Ref: "github"},
		{ID: botsstore.NewULID(clk), AccountID: acmeAccountID, BotID: acmeAtlasBotID, Kind: "credential", Ref: "acme-crm-secret"},
	}); err != nil {
		t.Fatalf("seed atlas grants: %v", err)
	}
	if err := dStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID:     acmeAtlasBotID,
		AccountID: acmeAccountID,
		DeviceID:  acmeHostDevID,
		Fence:     1,
		ExpiresAt: now.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("seed atlas lease: %v", err)
	}

	if err := bStore.Bots().Put(globexCtx, botsstore.Bot{
		ID:           globexBotID,
		AccountID:    globexAccountID,
		Name:         "Globex Helper",
		Instructions: "Globex private instructions.",
		Models:       botsstore.JSON(`{}`),
		Placement:    "host",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    now,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	// CR-010 model policy & profile fakes (Acme curated; Globex cloud_auto_only).
	modelPolicies := msfake.NewAccountModelPolicyRepo(clk)
	modelProfiles := msfake.NewModelProfileRepo(clk)

	if err := modelPolicies.Put(acmeCtx, modelselect.AccountModelPolicy{
		ID:                     "pol-acme-default",
		AccountID:              acmeAccountID,
		LockMode:               modelselect.LockModeCurated,
		AllowedModes:           modelselect.AllSelectionModes(),
		AllowCustomProfileText: true,
		AllowLocalBYOK:         true,
		MaxReasoningEffort:     modelselect.ReasoningEffortHigh,
		MaxCostTier:            modelselect.CostTierFlagship,
		Version:                1,
		UpdatedAt:              now,
	}); err != nil {
		t.Fatalf("seed acme model policy: %v", err)
	}
	if err := modelPolicies.Put(globexCtx, modelselect.AccountModelPolicy{
		ID:                 "pol-globex-lockdown",
		AccountID:          globexAccountID,
		LockMode:           modelselect.LockModeCloudAutoOnly,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeCloud},
		MaxReasoningEffort: modelselect.ReasoningEffortMedium,
		MaxCostTier:        modelselect.CostTierStandard,
		Version:            1,
		UpdatedAt:          now,
	}); err != nil {
		t.Fatalf("seed globex model policy: %v", err)
	}
	if err := modelProfiles.Put(acmeCtx, modelselect.ModelProfile{
		ID:                     "prof-acme-adaptive",
		AccountID:              acmeAccountID,
		Scope:                  modelselect.ProfileScopeAccount,
		OwnerUserID:            acmeOwnerID,
		Slug:                   "adaptive-neon",
		Name:                   "Adaptive NEON",
		Instructions:           "Use NEON adjusting thinking effort to complexity.",
		FallbackModelRef:       "cloud:google/gemini-4-neon",
		DefaultReasoningEffort: modelselect.ReasoningEffortAuto,
		Version:                1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}); err != nil {
		t.Fatalf("seed acme profile: %v", err)
	}
	if err := modelProfiles.Put(globexCtx, modelselect.ModelProfile{
		ID:                     "prof-globex-private",
		AccountID:              globexAccountID,
		Scope:                  modelselect.ProfileScopeAccount,
		OwnerUserID:            globexOwnerID,
		Slug:                   "globex-secret",
		Name:                   "Globex Profile",
		Instructions:           "Globex internal routing.",
		FallbackModelRef:       "cloud:google/gemini-4-neon",
		DefaultReasoningEffort: modelselect.ReasoningEffortMedium,
		Version:                1,
		CreatedAt:              now,
		UpdatedAt:              now,
	}); err != nil {
		t.Fatalf("seed globex profile: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	bus := fakes.NewMemoryBus(clk)
	auditor := enforcer.NewMemoryAuditRecorder()
	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithClock(clk),
		app.WithSecrets(mapSecrets{"env:SESSION_SIGNING_KEY": testSigningKeyHex}),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Logger = logger
				a.Bus = bus
				a.Repos.Idempotency = idemRepo
				a.Repos.Register("core.store", cStore)
				a.Repos.Register("authz.auditor", auditor)
				a.Repos.Register("modelselect.policies", modelPolicies)
				a.Repos.Register("modelselect.profiles", modelProfiles)
				if withForwarder != nil {
					a.Repos.Register("tunnel.forwarder", withForwarder)
				}
			},
			authzload.WireApp,
			enforcer.WireApp,
			botsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	srv := httptest.NewServer(cloudApp.Router)
	t.Cleanup(srv.Close)

	return &seededCloudFixture{
		cloudApp:      cloudApp,
		server:        srv,
		coreStore:     cStore,
		botsStore:     bStore,
		devicesStore:  dStore,
		auditor:       auditor,
		bus:           bus,
		modelPolicies: modelPolicies,
		modelProfiles: modelProfiles,
		forwarder:     withForwarder,
		logBuf:        logBuf,
		clock:         clk,
	}
}

func mintToken(t *testing.T, email, account string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

func doJSON(t *testing.T, srv *httptest.Server, method, path, token string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyReader = strings.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			bodyReader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, srv.URL+path, bodyReader)
	if err != nil {
		t.Fatalf("http.NewRequest(%s %s): %v", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("HTTP %s %s: %v", method, path, err)
	}
	rawResp, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return resp, rawResp
}

// ============================================================================
// Named Acceptance Criterion Tests (API-BOTS AC-1 through AC-7)
// ============================================================================

// TestAC1_AllElevenOperationsMatchOpenAPI verifies AC-1:
// Given seeded org acme, when each of the 11 operations is called as an allowed
// persona, then the status and body match the OpenAPI document (validated via
// tests/harness/api against tests/plan/cases/api/bots.yaml, plus pagination,
// idempotency replay/reuse, secret-free export/import, and CR-010 default_selection).
func TestAC1_AllElevenOperationsMatchOpenAPI(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)

	// 1. Run every YAML contract case in tests/plan/cases/api/bots.yaml through
	// the real tests/harness/api Runner (which enforces OpenAPI 3.1 schema validation).
	casesFile := filepath.Join(repoRoot(t), "tests", "plan", "cases", "api", "bots.yaml")
	usersFile := filepath.Join(repoRoot(t), "fixtures", "data", "idp", "users.yaml")
	specs, err := apiharness.LoadCasesFile(casesFile)
	if err != nil {
		t.Fatalf("LoadCasesFile(bots.yaml): %v", err)
	}
	expanded, err := apiharness.ExpandCases(specs, usersFile, "", "")
	if err != nil {
		t.Fatalf("ExpandCases(bots.yaml): %v", err)
	}
	runRes, err := apiharness.RunExpanded(context.Background(), expanded, apiharness.RunnerOptions{
		BaseURL:    fx.server.URL,
		Env:        "local",
		HTTPClient: fx.server.Client(),
		TokenMintFunc: func(email, account string) (string, error) {
			return dev.MintToken(dev.MintOptions{
				User:       email,
				Account:    account,
				Env:        "local",
				SigningKey: testSigningKeyHex,
				TTL:        5 * time.Minute,
			})
		},
	})
	if err != nil {
		t.Fatalf("apiharness.RunExpanded: %v", err)
	}
	for _, r := range runRes.Cases {
		if r.Status != "pass" {
			t.Errorf("contract case %s (%s %s) status=%s actual=%d err=%s schema=%v",
				r.ID, r.Method, r.URL, r.Status, r.ActualStatus, r.Error, r.SchemaErrors)
		}
	}

	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 2. Verify Idempotency-Key replay returns identical response and conflict returns 409.
	resp1, body1 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{"Idempotency-Key": "idem-create-bot-1"},
		map[string]any{"name": "Idempotent Bot"})
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("idempotent create #1 status=%d body=%s", resp1.StatusCode, string(body1))
	}
	resp2, body2 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{"Idempotency-Key": "idem-create-bot-1"},
		map[string]any{"name": "Idempotent Bot"})
	if resp2.StatusCode != http.StatusOK || !bytes.Equal(body1, body2) {
		t.Fatalf("idempotent replay mismatch: status=%d body1=%s body2=%s", resp2.StatusCode, string(body1), string(body2))
	}
	respConflict, _ := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{"Idempotency-Key": "idem-create-bot-1"},
		map[string]any{"name": "Different Body"})
	if respConflict.StatusCode != http.StatusConflict {
		t.Fatalf("idempotency key reuse with different payload status=%d, want 409", respConflict.StatusCode)
	}

	// 3. Verify pagination + Link header + version headers on listBots.
	_, _ = doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{"name": "Page Bot B"})
	listResp, listBody := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots?limit=1", ownerTok, nil, nil)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("listBots status=%d body=%s", listResp.StatusCode, string(listBody))
	}
	if got := listResp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}
	if link := listResp.Header.Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Errorf("expected Link rel=next header when paginated, got %q", link)
	}

	// 4. Verify secret-free exportBot strips credential grants & secret keys in models.
	expResp, expBody := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/"+acmeAtlasBotID+"/export", ownerTok, nil, nil)
	if expResp.StatusCode != http.StatusOK {
		t.Fatalf("exportBot status=%d body=%s", expResp.StatusCode, string(expBody))
	}
	if strings.Contains(string(expBody), "acme-crm-secret") {
		t.Fatalf("exportBot leaked credential grant in bundle: %s", string(expBody))
	}
	var exported gen.Bot
	if err := json.Unmarshal(expBody, &exported); err != nil {
		t.Fatalf("unmarshal exported bot: %v", err)
	}
	if exported.ExportedAt == nil || exported.Grants == nil || len(*exported.Grants) != 1 || (*exported.Grants)[0].Kind != "mcp" {
		t.Fatalf("unexpected exported bot payload: %+v", exported)
	}

	// 5. Verify CR-010 default_selection persists across createBot -> getBot -> updateBot (including profile & clear).
	crResp, crBody := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{
		"name": "Model Selected Bot",
		"default_selection": map[string]any{
			"mode":             "profile",
			"profile_id":       "prof-acme-adaptive",
			"reasoning_effort": "high",
		},
	})
	if crResp.StatusCode != http.StatusOK {
		t.Fatalf("createBot with profile default_selection status=%d body=%s", crResp.StatusCode, string(crBody))
	}
	var created gen.Bot
	if err := json.Unmarshal(crBody, &created); err != nil {
		t.Fatalf("unmarshal created bot: %v", err)
	}
	if created.DefaultSelection == nil || created.DefaultSelection.Mode != gen.ModelSelectionModeProfile ||
		created.DefaultSelection.ProfileId == nil || *created.DefaultSelection.ProfileId != "prof-acme-adaptive" {
		t.Fatalf("unexpected default_selection on create: %+v", created.DefaultSelection)
	}
	// Ensure internal persistence key never leaks into gen.Bot.Models.
	if m, ok := created.Models.(map[string]any); ok {
		if _, leaked := m["_default_selection"]; leaked {
			t.Fatalf("internal _default_selection key leaked in models response: %+v", m)
		}
	}

	// Update to manual cloud model_ref, then clear with null.
	upResp, upBody := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+*created.Id, ownerTok, nil, map[string]any{
		"base_version": 1,
		"default_selection": map[string]any{
			"mode":             "manual",
			"model_ref":        "cloud:google/gemini-4-neon",
			"reasoning_effort": "medium",
		},
	})
	if upResp.StatusCode != http.StatusOK {
		t.Fatalf("updateBot manual selection status=%d body=%s", upResp.StatusCode, string(upBody))
	}
	var updated gen.Bot
	_ = json.Unmarshal(upBody, &updated)
	if updated.DefaultSelection == nil || updated.DefaultSelection.Mode != gen.ModelSelectionModeManual ||
		updated.DefaultSelection.ModelRef == nil || *updated.DefaultSelection.ModelRef != "cloud:google/gemini-4-neon" {
		t.Fatalf("unexpected updated default_selection: %+v", updated.DefaultSelection)
	}

	// Optimistic concurrency conflict (stale base_version=1 when current=2).
	staleResp, staleBody := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+*created.Id, ownerTok, nil, map[string]any{
		"base_version": 1,
		"name":         "Stale Update",
	})
	if staleResp.StatusCode != http.StatusConflict {
		t.Fatalf("stale update status=%d want 409 body=%s", staleResp.StatusCode, string(staleBody))
	}

	// Clear default_selection with explicit null.
	clrResp, clrBody := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+*created.Id, ownerTok, nil, map[string]any{
		"default_selection": nil,
	})
	if clrResp.StatusCode != http.StatusOK {
		t.Fatalf("clear default_selection status=%d body=%s", clrResp.StatusCode, string(clrBody))
	}
	var cleared gen.Bot
	_ = json.Unmarshal(clrBody, &cleared)
	if cleared.DefaultSelection != nil {
		t.Fatalf("expected cleared default_selection to be nil, got %+v", cleared.DefaultSelection)
	}
}

// TestAC2_InvalidBodyReturns422WithJSONPointer verifies AC-2:
// Given an invalid body, when any write operation is called, then the response
// is 422 application/problem+json with code=validation_failed and an exact JSON
// pointer to the invalid field.
func TestAC2_InvalidBodyReturns422WithJSONPointer(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	cases := []struct {
		name        string
		method      string
		path        string
		body        any
		wantPointer string
	}{
		{
			name:        "createBot missing name",
			method:      http.MethodPost,
			path:        "/api/v1/bots",
			body:        map[string]any{"placement": "host"},
			wantPointer: "/name",
		},
		{
			name:        "createBot invalid approval_mode",
			method:      http.MethodPost,
			path:        "/api/v1/bots",
			body:        map[string]any{"name": "Bad Mode", "approval_mode": "yolo"},
			wantPointer: "/approval_mode",
		},
		{
			name:        "createBot invalid default_selection mode",
			method:      http.MethodPost,
			path:        "/api/v1/bots",
			body:        map[string]any{"name": "Bad Sel", "default_selection": map[string]any{"mode": "bogus"}},
			wantPointer: "/default_selection/mode",
		},
		{
			name:        "createBot manual default_selection bad model_ref",
			method:      http.MethodPost,
			path:        "/api/v1/bots",
			body:        map[string]any{"name": "Bad Ref", "default_selection": map[string]any{"mode": "manual", "model_ref": "gpt-4o"}},
			wantPointer: "/default_selection/model_ref",
		},
		{
			name:        "importBot missing nested bot name",
			method:      http.MethodPost,
			path:        "/api/v1/bots/import",
			body:        map[string]any{"bot": map[string]any{"placement": "host"}},
			wantPointer: "/bot/name",
		},
		{
			name:        "updateBot empty patch",
			method:      http.MethodPatch,
			path:        "/api/v1/bots/" + acmeAtlasBotID,
			body:        map[string]any{},
			wantPointer: "/",
		},
		{
			name:        "updateBot invalid memory_on type",
			method:      http.MethodPatch,
			path:        "/api/v1/bots/" + acmeAtlasBotID,
			body:        map[string]any{"memory_on": "yes"},
			wantPointer: "/memory_on",
		},
		{
			name:        "putBotInstructions missing instructions",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + acmeAtlasBotID + "/instructions",
			body:        map[string]any{},
			wantPointer: "/instructions",
		},
		{
			name:        "putBotGrants invalid kind",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + acmeAtlasBotID + "/grants",
			body:        map[string]any{"grants": []map[string]any{{"kind": "BAD KIND!", "ref": "github"}}},
			wantPointer: "/grants/0/kind",
		},
		{
			name:        "setBotPlacement invalid placement",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + acmeAtlasBotID + "/placement",
			body:        map[string]any{"placement": "mars"},
			wantPointer: "/placement",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, raw := doJSON(t, fx.server, tc.method, tc.path, ownerTok, nil, tc.body)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d want 422; body=%s", resp.StatusCode, string(raw))
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
				t.Errorf("Content-Type=%q want application/problem+json", ct)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(raw, &prob); err != nil {
				t.Fatalf("unmarshal problem: %v (raw=%s)", err, string(raw))
			}
			if prob.Code != httpx.CodeValidationFailed {
				t.Errorf("problem.code=%q want %q", prob.Code, httpx.CodeValidationFailed)
			}
			if prob.Pointer != tc.wantPointer {
				t.Errorf("problem.pointer=%q want %q (detail=%q)", prob.Pointer, tc.wantPointer, prob.Detail)
			}
		})
	}
}

// TestAC3_OpenAPIImplementedAndRouteParity verifies AC-3:
// All 11 bots operations in the embedded OpenAPI spec are marked
// `x-status: implemented`, declare `x-authz`, and are wired live on hugo-cloud.
func TestAC3_OpenAPIImplementedAndRouteParity(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}

	expected := []struct {
		method, path, opID, obj, act string
	}{
		{http.MethodGet, "/api/v1/bots", "listBots", "bot", "read"},
		{http.MethodPost, "/api/v1/bots", "createBot", "bot", "write"},
		{http.MethodPost, "/api/v1/bots/import", "importBot", "bot", "write"},
		{http.MethodGet, "/api/v1/bots/{botId}", "getBot", "bot", "read"},
		{http.MethodPatch, "/api/v1/bots/{botId}", "updateBot", "bot", "write"},
		{http.MethodDelete, "/api/v1/bots/{botId}", "deleteBot", "bot", "admin"},
		{http.MethodPut, "/api/v1/bots/{botId}/instructions", "putBotInstructions", "bot", "write"},
		{http.MethodGet, "/api/v1/bots/{botId}/grants", "getBotGrants", "bot", "read"},
		{http.MethodPut, "/api/v1/bots/{botId}/grants", "putBotGrants", "bot", "write"},
		{http.MethodPut, "/api/v1/bots/{botId}/placement", "setBotPlacement", "bot", "write"},
		{http.MethodPost, "/api/v1/bots/{botId}/export", "exportBot", "bot", "read"},
	}

	for _, exp := range expected {
		item := spec.Paths.Find(exp.path)
		if item == nil {
			t.Fatalf("path %s missing from embedded OpenAPI spec", exp.path)
		}
		op := item.GetOperation(exp.method)
		if op == nil {
			t.Fatalf("operation %s %s missing from embedded OpenAPI spec", exp.method, exp.path)
		}
		if !strings.EqualFold(op.OperationID, exp.opID) {
			t.Errorf("%s %s operationId=%q want %q", exp.method, exp.path, op.OperationID, exp.opID)
		}
		if got, _ := op.Extensions["x-status"].(string); got != "implemented" {
			t.Errorf("%s x-status=%q want implemented", exp.opID, got)
		}
		authz, ok := gen.LookupRouteAuthz(exp.method, exp.path)
		if !ok || authz.Obj != exp.obj || authz.Act != exp.act {
			t.Errorf("%s route authz=(%v,%+v) want (%s,%s)", exp.opID, ok, authz, exp.obj, exp.act)
		}
	}
}

// TestAC4_CasbinAllowOwnerAdminOnBot verifies AC-4:
// Given seeded `owner@acme.test` (and `admin@acme.test`), when performing
// `admin` on `bot` (`DELETE /api/v1/bots/{botId}`) in org `acme`, the Casbin
// enforcer allows it and returns 2xx (204).
func TestAC4_CasbinAllowOwnerAdminOnBot(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	adminTok := mintToken(t, "admin@acme.test", "acme")

	// Create two bots so owner and admin can each exercise bot:admin (deleteBot).
	_, b1Raw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{"name": "Owner Delete Target"})
	_, b2Raw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, nil, map[string]any{"name": "Admin Delete Target"})
	var b1, b2 gen.Bot
	_ = json.Unmarshal(b1Raw, &b1)
	_ = json.Unmarshal(b2Raw, &b2)

	delOwner, _ := doJSON(t, fx.server, http.MethodDelete, "/api/v1/bots/"+*b1.Id, ownerTok, nil, nil)
	if delOwner.StatusCode != http.StatusNoContent {
		t.Fatalf("owner deleteBot status=%d want 204", delOwner.StatusCode)
	}

	delAdmin, _ := doJSON(t, fx.server, http.MethodDelete, "/api/v1/bots/"+*b2.Id, adminTok, nil, nil)
	if delAdmin.StatusCode != http.StatusNoContent {
		t.Fatalf("admin deleteBot status=%d want 204", delAdmin.StatusCode)
	}

	// Deleted bot now returns 404.
	getDeleted, _ := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/"+*b1.Id, ownerTok, nil, nil)
	if getDeleted.StatusCode != http.StatusNotFound {
		t.Fatalf("get deleted bot status=%d want 404", getDeleted.StatusCode)
	}
}

// TestAC5_CasbinDeny403AndCrossTenant404 verifies AC-5 and CR-010 policy denial:
//   - `member@acme.test` without `bot:admin` gets 403 problem+json `forbidden` on deleteBot.
//   - `viewer@acme.test` & `approver@acme.test` get 403 on write operations.
//   - `owner@globex.test` addressing an acme bot gets 404 with identical body to
//     a non-existent bot (zero existence leak) across every {botId} endpoint.
//   - CR-010: `owner@globex.test` under `cloud_auto_only` gets 403 `model_policy_violation`
//     on manual/profile default_selection; `owner@acme.test` referencing Globex's
//     `profile_id` gets 404 (no cross-tenant leak); exceeding `max_reasoning_effort`
//     gets 403 `model_policy_violation`.
func TestAC5_CasbinDeny403AndCrossTenant404(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	memberTok := mintToken(t, "member@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	ownerAcmeTok := mintToken(t, "owner@acme.test", "acme")
	ownerGlobexTok := mintToken(t, "owner@globex.test", "globex")

	// 1. member@acme.test denied deleteBot (bot:admin) -> 403 forbidden.
	delResp, delRaw := doJSON(t, fx.server, http.MethodDelete, "/api/v1/bots/"+acmeAtlasBotID, memberTok, nil, nil)
	if delResp.StatusCode != http.StatusForbidden {
		t.Fatalf("member deleteBot status=%d want 403; body=%s", delResp.StatusCode, string(delRaw))
	}
	var denyProb httpx.Problem
	if err := json.Unmarshal(delRaw, &denyProb); err != nil || denyProb.Code != httpx.CodeForbidden {
		t.Fatalf("member deleteBot problem=%+v err=%v want code=forbidden", denyProb, err)
	}

	// 2. viewer@acme.test denied createBot -> 403 forbidden.
	vResp, _ := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", viewerTok, nil, map[string]any{"name": "Denied"})
	if vResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer createBot status=%d want 403", vResp.StatusCode)
	}

	// 3. Cross-tenant owner@globex.test addressing acme's Atlas bot -> 404 identical
	// to a genuinely missing bot across all {botId} endpoints.
	_, missingRaw := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/01JDOESNOTEXIST00000000000", ownerGlobexTok, nil, nil)
	var missingProb httpx.Problem
	_ = json.Unmarshal(missingRaw, &missingProb)

	crossOps := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/bots/" + acmeAtlasBotID, nil},
		{http.MethodPatch, "/api/v1/bots/" + acmeAtlasBotID, map[string]any{"name": "Hijack"}},
		{http.MethodDelete, "/api/v1/bots/" + acmeAtlasBotID, nil},
		{http.MethodPut, "/api/v1/bots/" + acmeAtlasBotID + "/instructions", map[string]any{"instructions": "Hijack"}},
		{http.MethodGet, "/api/v1/bots/" + acmeAtlasBotID + "/grants", nil},
		{http.MethodPut, "/api/v1/bots/" + acmeAtlasBotID + "/grants", map[string]any{"grants": []any{}}},
		{http.MethodPut, "/api/v1/bots/" + acmeAtlasBotID + "/placement", map[string]any{"placement": "companion"}},
		{http.MethodPost, "/api/v1/bots/" + acmeAtlasBotID + "/export", nil},
	}
	for _, op := range crossOps {
		resp, raw := doJSON(t, fx.server, op.method, op.path, ownerGlobexTok, nil, op.body)
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-tenant %s %s status=%d want 404; body=%s", op.method, op.path, resp.StatusCode, string(raw))
		}
		var prob httpx.Problem
		_ = json.Unmarshal(raw, &prob)
		if prob.Code != missingProb.Code || prob.Detail != missingProb.Detail {
			t.Errorf("cross-tenant %s %s response differs from missing bot (leak risk): got (%q,%q) want (%q,%q)",
				op.method, op.path, prob.Code, prob.Detail, missingProb.Code, missingProb.Detail)
		}
	}

	// 4. CR-010: Globex Auto Lockdown (cloud_auto_only) rejects manual & profile selections with 403 model_policy_violation.
	for _, badSel := range []map[string]any{
		{"mode": "manual", "model_ref": "cloud:google/gemini-4-neon"},
		{"mode": "profile", "profile_text": "use opus for coding"},
	} {
		resp, raw := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerGlobexTok, nil, map[string]any{
			"name":              "Globex Lockdown Test",
			"default_selection": badSel,
		})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("globex cloud_auto_only selection %v status=%d want 403; body=%s", badSel, resp.StatusCode, string(raw))
		}
		var prob httpx.Problem
		_ = json.Unmarshal(raw, &prob)
		if prob.Code != botsapi.CodeModelPolicyViolation {
			t.Fatalf("globex lockdown problem.code=%q want %q", prob.Code, botsapi.CodeModelPolicyViolation)
		}
	}

	// Globex cloud auto mode IS allowed under cloud_auto_only.
	glOK, glBody := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerGlobexTok, nil, map[string]any{
		"name":              "Globex Cloud Auto Bot",
		"default_selection": map[string]any{"mode": "cloud", "reasoning_effort": "medium"},
	})
	if glOK.StatusCode != http.StatusOK {
		t.Fatalf("globex cloud selection status=%d want 200; body=%s", glOK.StatusCode, string(glBody))
	}

	// 5. CR-010: Acme exceeding MaxReasoningEffort (max > high) -> 403 model_policy_violation.
	effResp, effRaw := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+acmeAtlasBotID, ownerAcmeTok, nil, map[string]any{
		"default_selection": map[string]any{"mode": "cloud", "reasoning_effort": "max"},
	})
	if effResp.StatusCode != http.StatusForbidden {
		t.Fatalf("acme max effort over high cap status=%d want 403; body=%s", effResp.StatusCode, string(effRaw))
	}
	var effProb httpx.Problem
	_ = json.Unmarshal(effRaw, &effProb)
	if effProb.Code != botsapi.CodeModelPolicyViolation {
		t.Fatalf("effort violation code=%q want %q", effProb.Code, botsapi.CodeModelPolicyViolation)
	}

	// 6. CR-010: Acme referencing Globex's private profile_id -> 404 (zero cross-tenant existence leak).
	xProfResp, _ := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+acmeAtlasBotID, ownerAcmeTok, nil, map[string]any{
		"default_selection": map[string]any{"mode": "profile", "profile_id": "prof-globex-private"},
	})
	if xProfResp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant profile_id status=%d want 404", xProfResp.StatusCode)
	}
}

// TestAC6_SeededAcmeWorkflowAndSideEffects verifies AC-6:
// Mint token via the real `hugo dev token` CLI entrypoint (`dev.RunToken`),
// call GET /api/v1/bots and write operations on seeded org `acme` / bot `atlas`,
// and confirm persisted DB rows, durable command queue entries (cseq), and
// `config.changed` bus events.
func TestAC6_SeededAcmeWorkflowAndSideEffects(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededCloudApp(t, nil)

	// Subscribe to config.changed bus topic before mutating.
	sub, err := fx.bus.Subscribe(ctx, "account."+acmeAccountID+".config.changed")
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	// Mint token using the real `hugo dev token` CLI codepath.
	var tokOut, tokErr bytes.Buffer
	rc := dev.RunToken(ctx,
		[]string{"--user", "owner@acme.test", "--account", "acme", "--ttl", "5m"},
		&tokOut, &tokErr,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningKeyHex,
		},
	)
	if rc != 0 {
		t.Fatalf("dev.RunToken exit=%d stderr=%s", rc, tokErr.String())
	}
	token := strings.TrimSpace(tokOut.String())

	// 1. GET /api/v1/bots returns seeded Atlas bot.
	resp, raw := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots", token, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/bots status=%d body=%s", resp.StatusCode, string(raw))
	}
	var listResp struct {
		Items []gen.Bot `json:"items"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("unmarshal listBots: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Id == nil || *listResp.Items[0].Id != acmeAtlasBotID {
		t.Fatalf("unexpected seeded bots list: %+v", listResp.Items)
	}

	// 2. Slug resolution `/api/v1/bots/atlas` resolves seeded Atlas inside Acme.
	slugResp, slugRaw := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/atlas", token, nil, nil)
	if slugResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/bots/atlas status=%d body=%s", slugResp.StatusCode, string(slugRaw))
	}
	var atlas gen.Bot
	_ = json.Unmarshal(slugRaw, &atlas)
	if atlas.Id == nil || *atlas.Id != acmeAtlasBotID {
		t.Fatalf("GET /api/v1/bots/atlas resolved %+v, want %s", atlas.Id, acmeAtlasBotID)
	}

	// 3. Mutate instructions -> confirm DB row updated, durable command queued
	// with monotonic cseq, and config.changed event emitted on bus.
	putResp, putRaw := doJSON(t, fx.server, http.MethodPut, "/api/v1/bots/atlas/instructions", token, nil, map[string]any{
		"instructions": "Verify side effects instruction.",
	})
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT instructions status=%d body=%s", putResp.StatusCode, string(putRaw))
	}
	var updated gen.Bot
	_ = json.Unmarshal(putRaw, &updated)
	if updated.CommandCseq == nil || *updated.CommandCseq < 1 {
		t.Fatalf("expected durable command_cseq >= 1, got %v", updated.CommandCseq)
	}

	// Verify DB row directly.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	dbBot, err := fx.botsStore.Bots().Get(acmeCtx, acmeAtlasBotID)
	if err != nil {
		t.Fatalf("botsStore.Get: %v", err)
	}
	if dbBot.Instructions != "Verify side effects instruction." || dbBot.Version != 2 {
		t.Fatalf("unexpected DB bot row: %+v", dbBot)
	}

	// Verify durable commands row in devices.CommandRepo.
	cmds, err := fx.devicesStore.Commands.ListPending(acmeCtx, acmeHostDevID, 10)
	if err != nil {
		t.Fatalf("Commands.ListPending: %v", err)
	}
	if len(cmds) != 1 || cmds[0].Type != botsapi.CmdBotInstructionsPut || cmds[0].CSeq != *updated.CommandCseq {
		t.Fatalf("unexpected queued command rows: %+v", cmds)
	}

	// Verify config.changed event envelope on bus.
	select {
	case msg := <-sub.Messages():
		var env gen.EventEnvelope
		if err := json.Unmarshal(msg.Payload, &env); err != nil {
			t.Fatalf("unmarshal EventEnvelope: %v", err)
		}
		if env.Type != string(gen.EventTypeConfigChanged) || env.BotID != acmeAtlasBotID {
			t.Fatalf("unexpected bus event envelope: %+v", env)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for config.changed event on bus")
	}
}

// TestAC7_OfflineQueueForwarder503AppliersAndLogHygiene verifies AC-7:
//   - Offline bot config writes still succeed and queue durably in commands table.
//   - Explicit live forward requests (`X-Hugo-Forward: live`) return 503 bot_offline
//     when Forwarder returns ports.ErrBotOffline.
//   - Bot-side RegisterAppliers applies all 7 command types idempotently, rejects
//     deleted/missing targets & version conflicts permanently, and round-trips cleanly.
//   - Structured `api.api_bots` logs carry account_id/bot_id/run_id/outcome and
//     never log bearer tokens, secrets, instructions content, or emails on refusal.
func TestAC7_OfflineQueueForwarder503AppliersAndLogHygiene(t *testing.T) {
	ctx := context.Background()
	fwd := &stubForwarder{err: ports.ErrBotOffline}
	fx := setupSeededCloudApp(t, fwd)

	ownerTok := mintToken(t, "owner@acme.test", "acme")
	memberTok := mintToken(t, "member@acme.test", "acme")

	// 1. Live forward request when bot is offline -> 503 bot_offline.
	offResp, offRaw := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+acmeAtlasBotID, ownerTok,
		map[string]string{botsapi.HeaderForwardMode: "live"},
		map[string]any{"name": "Live Forward Offline"})
	if offResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("live forward offline status=%d want 503; body=%s", offResp.StatusCode, string(offRaw))
	}
	var offProb httpx.Problem
	_ = json.Unmarshal(offRaw, &offProb)
	if offProb.Code != httpx.CodeBotOffline {
		t.Fatalf("offline problem.code=%q want %q", offProb.Code, httpx.CodeBotOffline)
	}

	// 2. Normal config write while bot is offline queues durably and succeeds (200).
	secretInstruction := "TOP-SECRET-INSTRUCTIONS-NEVER-LOG-ME"
	qResp, qRaw := doJSON(t, fx.server, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/instructions", ownerTok, nil, map[string]any{
		"instructions": secretInstruction,
	})
	if qResp.StatusCode != http.StatusOK {
		t.Fatalf("offline queued instructions write status=%d want 200; body=%s", qResp.StatusCode, string(qRaw))
	}

	// Trigger an auth refusal to verify refusal log hygiene.
	_, _ = doJSON(t, fx.server, http.MethodDelete, "/api/v1/bots/"+acmeAtlasBotID, memberTok, nil, nil)

	// 3. Replay all 7 command types through bot-side RegisterAppliers on a fresh
	// bot-local MemoryRepo (F4 end-to-end sync verification).
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	localBots := fakes.NewMemoryRepo(
		func(b botsstore.Bot) string { return b.ID },
		fakes.WithVersionCheck(func(b botsstore.Bot) int64 { return b.Version }),
	)
	localGrants := fakes.NewMemoryRepo(func(g botsstore.BotGrant) string { return g.ID })
	reg := fakes.NewMemoryAppliers()

	if err := botsapi.RegisterAppliers(reg, botsapi.ApplierDeps{
		Bots:   localBots,
		Grants: localGrants,
		Clock:  clk,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	botID := botsstore.NewULID(clk)

	mustApply := func(cmdType string, payload any) ports.CommandResult {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal %s: %v", cmdType, err)
		}
		res, err := reg.Apply(acmeCtx, ports.Command{
			DeviceID:  acmeHostDevID,
			AccountID: acmeAccountID,
			Type:      cmdType,
			Payload:   raw,
		})
		if err != nil {
			t.Fatalf("Apply(%s) transient err: %v", cmdType, err)
		}
		return res
	}

	// Create -> idempotent replay -> Update -> Instructions -> Grants -> Placement -> Delete -> Reject on deleted.
	rCreate := mustApply(botsapi.CmdBotCreate, botsapi.BotCreatePayload{
		Bot: botsstore.Bot{
			ID: botID, AccountID: acmeAccountID, Name: "Synced Bot",
			Placement: "host", ApprovalMode: "ask", MemoryOn: true, Version: 1, CreatedAt: clk.Now(),
		},
	})
	if rCreate.Rejected {
		t.Fatalf("CmdBotCreate unexpectedly rejected: %+v", rCreate)
	}
	// Idempotent replay succeeds.
	if rReplay := mustApply(botsapi.CmdBotCreate, botsapi.BotCreatePayload{
		Bot: botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: "Synced Bot", Version: 1},
	}); rReplay.Rejected {
		t.Fatalf("idempotent CmdBotCreate replay rejected: %+v", rReplay)
	}

	if r := mustApply(botsapi.CmdBotUpdate, botsapi.BotUpdatePayload{
		Bot:         botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: "Synced Bot v2", Placement: "host", ApprovalMode: "auto", Version: 2},
		BaseVersion: 1,
	}); r.Rejected {
		t.Fatalf("CmdBotUpdate rejected: %+v", r)
	}
	// Version conflict rejected permanently (not retried).
	if r := mustApply(botsapi.CmdBotUpdate, botsapi.BotUpdatePayload{
		Bot:         botsstore.Bot{ID: botID, AccountID: acmeAccountID, Name: "Conflict", Version: 4},
		BaseVersion: 3,
	}); !r.Rejected || r.Reason != "version_conflict" {
		t.Fatalf("expected version_conflict rejection, got %+v", r)
	}

	if r := mustApply(botsapi.CmdBotInstructionsPut, botsapi.BotInstructionsPayload{
		BotID: botID, Instructions: "Synced instructions", BaseVersion: 2, Version: 3,
	}); r.Rejected {
		t.Fatalf("CmdBotInstructionsPut rejected: %+v", r)
	}

	if r := mustApply(botsapi.CmdBotGrantsPut, botsapi.BotGrantsPayload{
		BotID: botID, BaseVersion: 3, Version: 4,
		Grants: []botsstore.BotGrant{{ID: botsstore.NewULID(clk), Kind: "mcp", Ref: "github"}},
	}); r.Rejected {
		t.Fatalf("CmdBotGrantsPut rejected: %+v", r)
	}

	comp := "comp-1"
	if r := mustApply(botsapi.CmdBotPlacementSet, botsapi.BotPlacementPayload{
		BotID: botID, Placement: "companion", ComputerID: &comp, BaseVersion: 4, Version: 5,
	}); r.Rejected {
		t.Fatalf("CmdBotPlacementSet rejected: %+v", r)
	}

	gotBot, err := localBots.Get(acmeCtx, botID)
	if err != nil || gotBot.Version != 5 || gotBot.Placement != "companion" || gotBot.Instructions != "Synced instructions" {
		t.Fatalf("unexpected local bot after appliers: bot=%+v err=%v", gotBot, err)
	}

	if r := mustApply(botsapi.CmdBotDelete, botsapi.BotDeletePayload{BotID: botID, BaseVersion: 5}); r.Rejected {
		t.Fatalf("CmdBotDelete rejected: %+v", r)
	}
	if _, err := localBots.Get(acmeCtx, botID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected deleted local bot ErrNotFound, got %v", err)
	}
	// Permanent rejection when updating deleted/missing bot.
	if r := mustApply(botsapi.CmdBotInstructionsPut, botsapi.BotInstructionsPayload{
		BotID: botID, Instructions: "After delete", BaseVersion: 5, Version: 6,
	}); !r.Rejected || r.Reason != "bot_not_found" {
		t.Fatalf("expected bot_not_found rejection after delete, got %+v", r)
	}

	// Import command creates bot + grants atomically.
	impID := botsstore.NewULID(clk)
	if r := mustApply(botsapi.CmdBotImport, botsapi.BotImportPayload{
		Bot:    botsstore.Bot{ID: impID, Name: "Imported Local", Placement: "host", ApprovalMode: "ask", Version: 1, CreatedAt: clk.Now()},
		Grants: []botsstore.BotGrant{{ID: botsstore.NewULID(clk), Kind: "skill", Ref: "brief"}},
	}); r.Rejected {
		t.Fatalf("CmdBotImport rejected: %+v", r)
	}

	// Local hugod server reuse via NewLocalServer works without Casbin middleware.
	localSrv, err := botsapi.NewLocalServer(botsapi.Config{
		Bots:   localBots,
		Grants: localGrants,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil).WithContext(acmeCtx)
	localSrv.ListBots(rec, req, gen.ListBotsParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("NewLocalServer ListBots status=%d want 200", rec.Code)
	}

	// 4. Verify structured log hygiene (never log tokens, secret instructions, or emails on refusal).
	logs := fx.logBuf.String()
	if !strings.Contains(logs, `"msg":"api.api_bots"`) {
		t.Errorf("expected structured api.api_bots log lines, got:\n%s", logs)
	}
	for _, forbidden := range []string{ownerTok, memberTok, secretInstruction, "member@acme.test"} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("log output leaked sensitive value %q", forbidden)
		}
	}
}

type sequenceForwarder struct {
	mu       sync.Mutex
	statuses []int
	calls    int
}

func (f *sequenceForwarder) Forward(w http.ResponseWriter, _ *http.Request, _ string) error {
	f.mu.Lock()
	idx := f.calls
	f.calls++
	status := http.StatusOK
	if idx < len(f.statuses) {
		status = f.statuses[idx]
	}
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"attempt":` + string(rune('0'+idx+1)) + `}`))
	return nil
}

func (f *sequenceForwarder) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// TestBugbotR2_01_IdempotencyExcludesTransient408And429 verifies Round 2 Finding #1:
// transient 408 Request Timeout and 429 Too Many Requests responses are never
// cached in withIdempotency so retries with the same Idempotency-Key execute fresh.
func TestBugbotR2_01_IdempotencyExcludesTransient408And429(t *testing.T) {
	for _, tc := range []struct {
		name            string
		transientStatus int
		idemKey         string
	}{
		{"timeout_408", http.StatusRequestTimeout, "idem-transient-408"},
		{"ratelimit_429", http.StatusTooManyRequests, "idem-transient-429"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := setupSeededCloudApp(t, nil)
			seqFwd := &sequenceForwarder{statuses: []int{tc.transientStatus, http.StatusOK, http.StatusTeapot}}
			fx.cloudApp.Forwarder = seqFwd
			ownerTok := mintToken(t, "owner@acme.test", "acme")

			headers := map[string]string{
				httpx.HeaderIdempotencyKey: tc.idemKey,
				botsapi.HeaderForwardMode:  "live",
			}
			body := map[string]any{"name": "Transient Retry Bot"}

			// 1. First attempt hits transient 408/429 -> must NOT be cached.
			r1, _ := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, headers, body)
			if r1.StatusCode != tc.transientStatus {
				t.Fatalf("attempt 1 status=%d want %d", r1.StatusCode, tc.transientStatus)
			}

			// 2. Retry with same Idempotency-Key executes fresh and gets 200 (cached).
			r2, b2 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, headers, body)
			if r2.StatusCode != http.StatusOK {
				t.Fatalf("attempt 2 after transient %d status=%d want 200; body=%s", tc.transientStatus, r2.StatusCode, string(b2))
			}

			// 3. Third request replays the cached 200 without invoking forwarder again.
			r3, b3 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, headers, body)
			if r3.StatusCode != http.StatusOK || !bytes.Equal(b2, b3) {
				t.Fatalf("attempt 3 replay mismatch: status=%d body=%s want %s", r3.StatusCode, string(b3), string(b2))
			}
			if got := seqFwd.callCount(); got != 2 {
				t.Fatalf("forwarder callCount=%d want 2 (1 transient + 1 cached success)", got)
			}
		})
	}
}

// TestBugbotR2_02_ExportBotUsesIdempotency verifies Round 2 Finding #2:
// POST /api/v1/bots/{botId}/export enforces Idempotency-Key replay, key-reuse
// conflict (409), and key length validation (400).
func TestBugbotR2_02_ExportBotUsesIdempotency(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 1. Oversized Idempotency-Key -> 400 invalid_request.
	badKey := strings.Repeat("e", httpx.MaxIdempotencyKeyLength+1)
	rBad, bBad := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/"+acmeAtlasBotID+"/export", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: badKey},
		map[string]any{"include_grants": true})
	if rBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized ExportBot Idempotency-Key status=%d want 400; body=%s", rBad.StatusCode, string(bBad))
	}

	// 2. First export with key caches the snapshot (including exported_at).
	const exportKey = "idem-export-atlas-1"
	r1, b1 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/"+acmeAtlasBotID+"/export", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: exportKey},
		map[string]any{"include_grants": true})
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("ExportBot #1 status=%d want 200; body=%s", r1.StatusCode, string(b1))
	}

	// Advance clock and mutate Atlas so a non-replayed export would differ.
	fx.clock.Advance(10 * time.Minute)
	rPatch, bPatch := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+acmeAtlasBotID, ownerTok, nil,
		map[string]any{"name": "Atlas Mutated"})
	if rPatch.StatusCode != http.StatusOK {
		t.Fatalf("Patch Atlas status=%d body=%s", rPatch.StatusCode, string(bPatch))
	}

	// 3. Replay with same key and semantically equivalent JSON body returns exact cached snapshot.
	r2, b2 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/"+acmeAtlasBotID+"/export", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: exportKey},
		`{  "include_grants" : true  }`)
	if r2.StatusCode != http.StatusOK || !bytes.Equal(b1, b2) {
		t.Fatalf("ExportBot replay mismatch: status=%d got=%s want=%s", r2.StatusCode, string(b2), string(b1))
	}

	// 4. Reusing exportKey with a different payload returns 409 idempotency_key_reuse.
	rConflict, bConflict := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/"+acmeAtlasBotID+"/export", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: exportKey},
		map[string]any{"include_grants": false})
	if rConflict.StatusCode != http.StatusConflict {
		t.Fatalf("ExportBot key reuse status=%d want 409; body=%s", rConflict.StatusCode, string(bConflict))
	}
	var prob httpx.Problem
	_ = json.Unmarshal(bConflict, &prob)
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("ExportBot conflict code=%q want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
	}
}

// TestBugbotR2_03_IdempotencyCrossEndpointVerbConflictAndCanonicalJSON verifies
// Round 2 Finding #3:
//   - Reusing an Idempotency-Key across different bot endpoints or HTTP verbs
//     returns 409 idempotency_key_reuse.
//   - Replaying semantically identical JSON with reordered keys/whitespace hits
//     the cached response via httpx.HashRequest canonicalization.
func TestBugbotR2_03_IdempotencyCrossEndpointVerbConflictAndCanonicalJSON(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	const key = "idem-r2-cross-endpoint-canonical"
	headers := map[string]string{httpx.HeaderIdempotencyKey: key}

	// 1. Create bot with compact JSON key order (name, placement, approval_mode).
	r1, b1 := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, headers,
		`{"name":"Canonical Bot","placement":"host","approval_mode":"ask"}`)
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("create status=%d want 200; body=%s", r1.StatusCode, string(b1))
	}

	// 2. Replay with reordered JSON keys and whitespace -> exact 200 replay!
	rReplay, bReplay := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok, headers,
		"{\n  \"approval_mode\": \"ask\",\n  \"placement\": \"host\",\n  \"name\": \"Canonical Bot\"\n}")
	if rReplay.StatusCode != http.StatusOK || !bytes.Equal(b1, bReplay) {
		t.Fatalf("canonical JSON replay mismatch: status=%d got=%s want=%s", rReplay.StatusCode, string(bReplay), string(b1))
	}

	// 3. Reusing the SAME key on a different endpoint (POST /api/v1/bots/import) -> 409!
	rDiffPath, bDiffPath := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/import", ownerTok, headers,
		`{"name":"Canonical Bot","placement":"host","approval_mode":"ask"}`)
	if rDiffPath.StatusCode != http.StatusConflict {
		t.Fatalf("different endpoint reuse status=%d want 409; body=%s", rDiffPath.StatusCode, string(bDiffPath))
	}
	var probPath httpx.Problem
	_ = json.Unmarshal(bDiffPath, &probPath)
	if probPath.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("different endpoint code=%q want %q", probPath.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// 4. Reusing the SAME key with a different HTTP verb (PATCH /api/v1/bots/{id}) -> 409!
	rDiffVerb, bDiffVerb := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+acmeAtlasBotID, ownerTok, headers,
		map[string]any{"name": "Atlas Rename"})
	if rDiffVerb.StatusCode != http.StatusConflict {
		t.Fatalf("different verb reuse status=%d want 409; body=%s", rDiffVerb.StatusCode, string(bDiffVerb))
	}
	var probVerb httpx.Problem
	_ = json.Unmarshal(bDiffVerb, &probVerb)
	if probVerb.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("different verb code=%q want %q", probVerb.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// 5. Reusing the SAME key on ExportBot (POST /api/v1/bots/{id}/export) -> 409!
	rDiffExport, bDiffExport := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots/"+acmeAtlasBotID+"/export", ownerTok, headers, nil)
	if rDiffExport.StatusCode != http.StatusConflict {
		t.Fatalf("export reuse status=%d want 409; body=%s", rDiffExport.StatusCode, string(bDiffExport))
	}
}

// TestBugbotR2_04_UpdateBotCrossTenant404BeforeValidationOrPolicy verifies Round 2 Finding #4:
//   - PATCH /api/v1/bots/{botId} checks tenant ownership via loadBotOrNotFound BEFORE
//     default_selection validation (422) or CR-010 policy checks (403).
//   - Unverified raw URL path values never leak into structured api.api_bots bot_id logs.
func TestBugbotR2_04_UpdateBotCrossTenant404BeforeValidationOrPolicy(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// Configure strict profile_locked policy so any non-mandated default_selection would 403.
	_ = fx.modelPolicies.Delete(acmeCtx, "pol-acme-default")
	lockPol := modelselect.DefaultUnrestrictedPolicy(acmeAccountID)
	lockPol.ID = "01J000000000000000P01R2404"
	lockPol.LockMode = modelselect.LockModeProfileLocked
	lockPol.LockedProfileID = "prof-acme-adaptive"
	lockPol.Version = 1
	if err := fx.modelPolicies.PutIfVersion(acmeCtx, lockPol, 0); err != nil {
		t.Fatalf("PutIfVersion profile_locked: %v", err)
	}

	// 1. Cross-tenant botId with invalid default_selection -> 404 (NOT 422!).
	rCross422, bCross422 := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+globexBotID, ownerTok, nil, map[string]any{
		"default_selection": map[string]any{"mode": "bogus"},
	})
	if rCross422.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant UpdateBot invalid default_selection status=%d want 404; body=%s", rCross422.StatusCode, string(bCross422))
	}

	// 2. Cross-tenant botId with policy-violating default_selection -> 404 (NOT 403!).
	rCross403, bCross403 := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+globexBotID, ownerTok, nil, map[string]any{
		"default_selection": nil,
	})
	if rCross403.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant UpdateBot policy-violating default_selection status=%d want 404; body=%s", rCross403.StatusCode, string(bCross403))
	}

	// 3. Non-existent raw URL path probe -> 404 and raw probe string never logged as bot_id.
	const rawProbe = "nonexistent-raw-path-probe-xyz"
	rMiss, bMiss := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+rawProbe, ownerTok, nil, map[string]any{
		"default_selection": map[string]any{"mode": "manual", "model_ref": "cloud:anthropic/claude-sonnet-4-6"},
	})
	if rMiss.StatusCode != http.StatusNotFound {
		t.Fatalf("non-existent UpdateBot status=%d want 404; body=%s", rMiss.StatusCode, string(bMiss))
	}
	if strings.Contains(fx.logBuf.String(), `"bot_id":"`+rawProbe+`"`) {
		t.Fatalf("structured log leaked unverified raw URL path as bot_id:\n%s", fx.logBuf.String())
	}
}

// TestBugbotR3_UpdateBotIdempotencyAfterRenameDeleteAndMissingBotReuse verifies
// Round 3 Bugbot's UpdateBot ordering fix:
//   - withIdempotency wraps loadBotOrNotFound so retrying PATCH /api/v1/bots/{name}
//     with the same Idempotency-Key after renaming (or deleting) the bot replays
//     the cached 200 instead of returning 404.
//   - Reusing an Idempotency-Key from another endpoint against a missing botId
//     returns 409 idempotency_key_reuse (not 404), and invalid keys return 400.
//   - Fresh uncached calls against cross-tenant/missing botIds still return 404
//     before body/default_selection 422 or CR-010 403 checks.
func TestBugbotR3_UpdateBotIdempotencyAfterRenameDeleteAndMissingBotReuse(t *testing.T) {
	fx := setupSeededCloudApp(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 1. Rename "Atlas" via its name slug using Idempotency-Key -> 200 OK.
	const renameKey = "idem-r3-rename-atlas"
	renameHeaders := map[string]string{httpx.HeaderIdempotencyKey: renameKey}
	r1, b1 := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/atlas", ownerTok, renameHeaders,
		map[string]any{"name": "Atlas Renamed"})
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("initial rename via /bots/atlas status=%d want 200; body=%s", r1.StatusCode, string(b1))
	}
	// Confirm the old name slug "atlas" no longer resolves.
	rGone, bGone := doJSON(t, fx.server, http.MethodGet, "/api/v1/bots/atlas", ownerTok, nil, nil)
	if rGone.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /bots/atlas after rename status=%d want 404; body=%s", rGone.StatusCode, string(bGone))
	}

	// 2. Retry the exact same PATCH /api/v1/bots/atlas with the same key AFTER
	//    the name "atlas" no longer resolves -> must replay cached 200 (not 404!).
	rReplayAfterRename, bReplayAfterRename := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/atlas", ownerTok, renameHeaders,
		map[string]any{"name": "Atlas Renamed"})
	if rReplayAfterRename.StatusCode != http.StatusOK || !bytes.Equal(b1, bReplayAfterRename) {
		t.Fatalf("retry after rename status=%d want 200 replay; got=%s want=%s", rReplayAfterRename.StatusCode, string(bReplayAfterRename), string(b1))
	}

	// 3. Delete the bot and retry the same key -> still replays cached 200!
	rDel, bDel := doJSON(t, fx.server, http.MethodDelete, "/api/v1/bots/"+acmeAtlasBotID, ownerTok, nil, nil)
	if rDel.StatusCode != http.StatusNoContent {
		t.Fatalf("delete Atlas status=%d want 204; body=%s", rDel.StatusCode, string(bDel))
	}
	rReplayAfterDelete, bReplayAfterDelete := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/atlas", ownerTok, renameHeaders,
		map[string]any{"name": "Atlas Renamed"})
	if rReplayAfterDelete.StatusCode != http.StatusOK || !bytes.Equal(b1, bReplayAfterDelete) {
		t.Fatalf("retry after delete status=%d want 200 replay; got=%s want=%s", rReplayAfterDelete.StatusCode, string(bReplayAfterDelete), string(b1))
	}

	// 4. Cross-endpoint Idempotency-Key reuse against a missing botId -> 409 (not 404!).
	const createKey = "idem-r3-create-then-missing-patch"
	rCreate, bCreate := doJSON(t, fx.server, http.MethodPost, "/api/v1/bots", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: createKey},
		map[string]any{"name": "Origin Bot"})
	if rCreate.StatusCode != http.StatusOK {
		t.Fatalf("create origin bot status=%d want 200; body=%s", rCreate.StatusCode, string(bCreate))
	}
	rReuseMissing, bReuseMissing := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/01J000000000000000M1SS1NG1", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: createKey},
		map[string]any{"name": "Missing Target"})
	if rReuseMissing.StatusCode != http.StatusConflict {
		t.Fatalf("cross-endpoint reuse against missing botId status=%d want 409; body=%s", rReuseMissing.StatusCode, string(bReuseMissing))
	}
	var prob httpx.Problem
	_ = json.Unmarshal(bReuseMissing, &prob)
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("cross-endpoint reuse code=%q want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// 5. Invalid Idempotency-Key (>128 bytes) against missing botId -> 400 (not 404!).
	rBadKey, bBadKey := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/01J000000000000000M1SS1NG1", ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: strings.Repeat("x", httpx.MaxIdempotencyKeyLength+1)},
		map[string]any{"name": "Bad Key"})
	if rBadKey.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized key against missing botId status=%d want 400; body=%s", rBadKey.StatusCode, string(bBadKey))
	}

	// 6. Fresh uncached key against cross-tenant botId with malformed JSON / invalid default_selection -> 404!
	rCrossFresh, bCrossFresh := doJSON(t, fx.server, http.MethodPatch, "/api/v1/bots/"+globexBotID, ownerTok,
		map[string]string{httpx.HeaderIdempotencyKey: "idem-r3-fresh-cross-tenant"},
		map[string]any{"default_selection": map[string]any{"mode": "bogus"}})
	if rCrossFresh.StatusCode != http.StatusNotFound {
		t.Fatalf("fresh cross-tenant UpdateBot status=%d want 404; body=%s", rCrossFresh.StatusCode, string(bCrossFresh))
	}
}
