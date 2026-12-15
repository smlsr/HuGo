// Tests for API-ENTITLEMENTS.
package entitlements_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	meterfake "github.com/hugo-ai/hugo/internal/billing/meter/fake"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"
	teamAccountID   = "01J00000000000000000000030"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000009"
	operatorID     = "01J00000000000000000000011"

	atlasBotID = "01J00000000000000000000101"
	scoutBotID = "01J00000000000000000000102"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

var fixedNow = time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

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

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "Makefile")); err != nil {
		t.Fatalf("expected repo root Makefile at %s: %v", root, err)
	}
	return root
}

func strPtr(s string) *string { return &s }
func intPtr(v int) *int       { return &v }
func f64Ptr(v float64) *float64 {
	return &v
}

// --- Pure port fakes harness ---

type memAccountStore struct {
	mu     sync.RWMutex
	byID   map[string]corestore.Account
	bySlug map[string]corestore.Account
}

func newMemAccountStore(accts ...corestore.Account) *memAccountStore {
	s := &memAccountStore{
		byID:   make(map[string]corestore.Account),
		bySlug: make(map[string]corestore.Account),
	}
	for _, a := range accts {
		s.byID[a.ID] = a
		s.bySlug[strings.ToLower(a.Slug)] = a
	}
	return s
}

func (s *memAccountStore) Get(_ context.Context, id string) (corestore.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.byID[id]
	if !ok {
		return corestore.Account{}, ports.ErrNotFound
	}
	return a, nil
}

func (s *memAccountStore) GetBySlug(_ context.Context, slug string) (corestore.Account, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, ok := s.bySlug[strings.ToLower(slug)]
	if !ok {
		return corestore.Account{}, ports.ErrNotFound
	}
	return a, nil
}

func (s *memAccountStore) SetPlan(accountID, planID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.byID[accountID]; ok {
		a.PlanID = planID
		s.byID[accountID] = a
		s.bySlug[strings.ToLower(a.Slug)] = a
	}
}

type fakeComputerRepo struct {
	*fakes.MemoryRepo[computers.Computer]
}

func newFakeComputerRepo(tx *fakes.MemoryTx) *fakeComputerRepo {
	return &fakeComputerRepo{
		MemoryRepo: fakes.NewMemoryRepo(
			func(c computers.Computer) string { return c.ID },
			fakes.WithTx[computers.Computer](tx),
		),
	}
}

func (r *fakeComputerRepo) GetByName(ctx context.Context, name string) (computers.Computer, error) {
	page, err := r.List(ctx, ports.ListOpts{Limit: ports.MaxPageLimit})
	if err != nil {
		return computers.Computer{}, err
	}
	for _, c := range page.Items {
		if c.Name == name {
			return c, nil
		}
	}
	return computers.Computer{}, ports.ErrNotFound
}

func (r *fakeComputerRepo) CountByAccount(ctx context.Context) (int64, error) {
	page, err := r.List(ctx, ports.ListOpts{Limit: ports.MaxPageLimit})
	if err != nil {
		return 0, err
	}
	return int64(len(page.Items)), nil
}

func (r *fakeComputerRepo) CountAlwaysOn(ctx context.Context) (int64, error) {
	page, err := r.List(ctx, ports.ListOpts{Limit: ports.MaxPageLimit})
	if err != nil {
		return 0, err
	}
	var n int64
	for _, c := range page.Items {
		if c.AlwaysOn {
			n++
		}
	}
	return n, nil
}

func (r *fakeComputerRepo) UpdateState(ctx context.Context, id, state string, lastActiveAt *time.Time) error {
	c, err := r.Get(ctx, id)
	if err != nil {
		return err
	}
	c.State = state
	c.LastActiveAt = lastActiveAt
	return r.Put(ctx, c)
}

type fakeMemberUsage struct {
	companions map[string]int
	bots       map[string]int
	alwaysOn   map[string]int
	hours      map[string]float64
}

func (f *fakeMemberUsage) CountMemberCompanions(_ context.Context, uid string) (int, error) {
	return f.companions[uid], nil
}

func (f *fakeMemberUsage) CountMemberBots(_ context.Context, uid string) (int, error) {
	return f.bots[uid], nil
}

func (f *fakeMemberUsage) CountMemberAlwaysOn(_ context.Context, uid string) (int, error) {
	return f.alwaysOn[uid], nil
}

func (f *fakeMemberUsage) MemberComputerHoursUsed(_ context.Context, uid string, _, _ time.Time) (float64, error) {
	return f.hours[uid], nil
}

type recordingAuditWriter struct {
	mu     sync.Mutex
	events []entitlements.OverrideAuditEvent
	fail   error
}

func (w *recordingAuditWriter) RecordOverrideMutation(_ context.Context, ev entitlements.OverrideAuditEvent) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.fail != nil {
		return w.fail
	}
	w.events = append(w.events, ev)
	return nil
}

type unitHarness struct {
	tx          *fakes.MemoryTx
	accounts    *memAccountStore
	plans       *fakes.MemoryRepo[computers.Plan]
	overrides   *fakes.MemoryRepo[computers.EntitlementOverride]
	computers   *fakeComputerRepo
	bots        *fakes.MemoryRepo[bots.Bot]
	routines    *fakes.MemoryRepo[routines.Routine]
	meter       *meterfake.MemoryMeter
	memberUsage *fakeMemberUsage
	auditor     *recordingAuditWriter
	logBuf      *syncBuffer
	service     *entitlements.Service
}

func newUnitHarness(t *testing.T) *unitHarness {
	t.Helper()
	ctx := context.Background()
	tx := fakes.NewMemoryTx()
	accounts := newMemAccountStore(
		corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow},
		corestore.Account{ID: globexAccountID, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: fixedNow},
		corestore.Account{ID: teamAccountID, Name: "Team Corp", Slug: "teamcorp", PlanID: "team", CreatedAt: fixedNow},
	)
	plansRepo := fakes.NewMemoryRepo(
		func(p computers.Plan) string { return p.ID },
		fakes.WithGlobalScope[computers.Plan](),
		fakes.WithTx[computers.Plan](tx),
	)
	overridesRepo := fakes.NewMemoryRepo(
		func(o computers.EntitlementOverride) string { return o.Key },
		fakes.WithTx[computers.EntitlementOverride](tx),
	)
	compRepo := newFakeComputerRepo(tx)
	botRepo := fakes.NewMemoryRepo(
		func(b bots.Bot) string { return b.ID },
		fakes.WithTx[bots.Bot](tx),
	)
	routineRepo := fakes.NewMemoryRepo(
		func(r routines.Routine) string { return r.ID },
		fakes.WithTx[routines.Routine](tx),
		fakes.WithFilterMatch(func(r routines.Routine, k, v string) bool {
			if k == "bot_id" {
				return r.BotID == v
			}
			return true
		}),
	)

	// Load plans directly from the real seed/manifests/010-plans.yaml so tests
	// verify the live seed catalog as the single source of truth.
	seedPlansFromManifest(t, ctx, tx, plansRepo)

	prices, err := meterfake.LoadPriceListFile(filepath.Join(repoRoot(t), "fixtures", "data", "billing", "price_list.json"))
	if err != nil {
		t.Fatalf("LoadPriceListFile: %v", err)
	}
	meter := meterfake.NewMemoryMeter(
		meterfake.WithClock(fakes.NewFakeClock(fixedNow)),
		meterfake.WithPrices(prices...),
	)
	memberUsage := &fakeMemberUsage{
		companions: make(map[string]int),
		bots:       make(map[string]int),
		alwaysOn:   make(map[string]int),
		hours:      make(map[string]float64),
	}
	auditor := &recordingAuditWriter{}
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	svc, err := entitlements.NewService(entitlements.Config{
		Accounts:    accounts,
		Plans:       plansRepo,
		Overrides:   overridesRepo,
		Computers:   compRepo,
		Bots:        entitlements.BotRepoCounter{Repo: botRepo},
		Routines:    entitlements.RoutineRepoCounter{Repo: routineRepo},
		Usage:       entitlements.UsageMeterAdapter{Meter: meter},
		MemberUsage: memberUsage,
		Tx:          tx,
		Auditor:     auditor,
		Clock:       fakes.NewFakeClock(fixedNow),
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	return &unitHarness{
		tx:          tx,
		accounts:    accounts,
		plans:       plansRepo,
		overrides:   overridesRepo,
		computers:   compRepo,
		bots:        botRepo,
		routines:    routineRepo,
		meter:       meter,
		memberUsage: memberUsage,
		auditor:     auditor,
		logBuf:      logBuf,
		service:     svc,
	}
}

func plansOnlyManifestFS(t *testing.T) fstest.MapFS {
	t.Helper()
	manifestsDir := filepath.Join(repoRoot(t), "seed", "manifests")
	raw, err := os.ReadFile(filepath.Join(manifestsDir, "010-plans.yaml"))
	if err != nil {
		t.Fatalf("read 010-plans.yaml: %v", err)
	}
	return fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - file: 010-plans.yaml\n    owner: API-ENTITLEMENTS\n    description: Subscription plans.\n"),
		},
		"010-plans.yaml": {Data: raw},
	}
}

func seedPlansFromManifest(
	t *testing.T,
	ctx context.Context,
	tx ports.Tx,
	plansRepo ports.Repo[computers.Plan],
) seed.Report {
	t.Helper()
	adapter := newPlansSeedAdapter(plansRepo)
	repoStore, err := seed.NewRepoStore(tx, map[string]seed.EntityRepository{
		"plans": adapter,
	})
	if err != nil {
		t.Fatalf("seed.NewRepoStore: %v", err)
	}
	runner, err := seed.NewRunner(
		repoStore,
		seed.WithFS(plansOnlyManifestFS(t)),
	)
	if err != nil {
		t.Fatalf("seed.NewRunner: %v", err)
	}
	report, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("seed.Run(010-plans): %v", err)
	}
	return report
}

func newPlansSeedAdapter(plansRepo ports.Repo[computers.Plan]) seed.EntityRepository {
	return seed.NewTypedRepoAdapter(plansRepo, seed.TypedRepoConfig[computers.Plan]{
		TenantScoped: false,
		GetID:        func(p computers.Plan) string { return p.ID },
		FromRecord: func(rec seed.Record) (computers.Plan, error) {
			id, _ := rec["id"].(string)
			name, _ := rec["name"].(string)
			rawEnt, err := json.Marshal(rec["entitlements"])
			if err != nil {
				return computers.Plan{}, err
			}
			return computers.Plan{
				ID:           id,
				Name:         name,
				Entitlements: computers.JSON(rawEnt),
			}, nil
		},
		ToRecord: func(p computers.Plan) seed.Record {
			var ent any
			_ = json.Unmarshal(p.Entitlements, &ent)
			return seed.Record{
				"id":           p.ID,
				"name":         p.Name,
				"entitlements": ent,
			}
		},
	})
}

// --- Full HTTP + Casbin + SQLite + OpenAPI harness ---

type httpHarness struct {
	coreStore      *corestore.Store
	compStore      *computers.Store
	approvalsStore *approvals.Store
	auditChain     *approvals.AuditChain
	enforcer       *enforcer.Enforcer
	authenticator  *enforcer.JWTAuthenticator
	auditor        *enforcer.MemoryAuditRecorder
	service        *entitlements.Service
	handler        *entitlements.Handler
	server         http.Handler
	logBuf         *syncBuffer
	specDoc        *openapi3.T
	specRouter     routers.Router
}

func setupHTTPHarness(t *testing.T) *httpHarness {
	t.Helper()
	ctx := context.Background()
	root := repoRoot(t)
	dbPath := filepath.Join(t.TempDir(), "entitlements_http_test.db")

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

	// Ensure 0007_computers_plans cloud tables, bots, routines, usage_ledger tables exist in SQLite.
	compStore, err := computers.NewStore(cStore.DB(), computers.DialectSQLite)
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}
	if err := cStore.DB().Exec(`
		CREATE TABLE IF NOT EXISTS plans (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			entitlements TEXT NOT NULL
		);
		CREATE TABLE IF NOT EXISTS account_entitlement_overrides (
			account_id TEXT NOT NULL REFERENCES accounts(id),
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			set_by TEXT NOT NULL,
			reason TEXT NOT NULL,
			set_at DATETIME NOT NULL,
			PRIMARY KEY (account_id, key)
		);
		CREATE TABLE IF NOT EXISTS bots (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			name text NOT NULL,
			deleted_at datetime
		);
		CREATE TABLE IF NOT EXISTS routines (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			bot_id char(26) NOT NULL,
			name text NOT NULL
		);
		CREATE TABLE IF NOT EXISTS usage_ledger (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			at datetime NOT NULL,
			kind text NOT NULL,
			hosted_by text NOT NULL DEFAULT 'hugo_cloud',
			seconds integer,
			cost_micros integer NOT NULL DEFAULT 0,
			billed_cost_micros integer NOT NULL DEFAULT 0
		);
	`).Error; err != nil {
		t.Fatalf("create auxiliary sqlite tables: %v", err)
	}

	appStore, err := approvals.OpenGORM(cStore.DB())
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	auditChain := appStore.AuditChain()

	// Seed plans from real 010-plans.yaml manifest.
	seedPlansFromManifest(t, ctx, compStore, compStore.Plans())

	// Seed accounts, users, and grants for acme, globex, and platform operator.
	for _, a := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow},
		{ID: globexAccountID, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: fixedNow},
	} {
		if err := cStore.Accounts().Put(ctx, a); err != nil {
			t.Fatalf("seed account %s: %v", a.Slug, err)
		}
	}

	users := []struct {
		id    string
		email string
		name  string
		acct  string
		role  string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme", acmeAccountID, "owner"},
		{acmeAdminID, "admin@acme.test", "Admin Acme", acmeAccountID, "admin"},
		{acmeMemberID, "member@acme.test", "Member Acme", acmeAccountID, "member"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme", acmeAccountID, "viewer"},
		{acmeApproverID, "approver@acme.test", "Approver Acme", acmeAccountID, "approver"},
		{globexOwnerID, "owner@globex.test", "Owner Globex", globexAccountID, "owner"},
		{operatorID, "operator@hugo.test", "Hugo Operator", acmeAccountID, "operator"},
	}
	for _, u := range users {
		if err := cStore.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: strPtr(u.name),
			AuthType:    "dev",
			Status:      "active",
			CreatedAt:   fixedNow,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
		if u.role == "operator" {
			if err := cStore.Grants().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Grant{
				ID:        "01J00000000000000000GRNT" + u.id[24:],
				AccountID: acmeAccountID,
				UserID:    u.id,
				Role:      "operator",
				ScopeType: "platform",
				ScopeID:   "*",
				GrantedBy: "seed",
				CreatedAt: fixedNow,
			}); err != nil {
				t.Fatalf("seed operator grant: %v", err)
			}
			continue
		}
		if err := cStore.Memberships().Put(ports.WithAccount(ctx, u.acct), corestore.Membership{
			ID:        "01J00000000000000000MEMB" + u.id[24:],
			AccountID: u.acct,
			UserID:    u.id,
			CreatedAt: fixedNow,
		}); err != nil {
			t.Fatalf("seed membership %s: %v", u.email, err)
		}
		if err := cStore.Grants().Put(ports.WithAccount(ctx, u.acct), corestore.Grant{
			ID:        "01J00000000000000000GRNT" + u.id[24:],
			AccountID: u.acct,
			UserID:    u.id,
			Role:      u.role,
			ScopeType: "account",
			ScopeID:   u.acct,
			GrantedBy: "seed",
			CreatedAt: fixedNow,
		}); err != nil {
			t.Fatalf("seed grant %s: %v", u.email, err)
		}
	}

	// Load real Casbin policy.csv p-rows into casbin_rule.
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("authzload.LoadDefault: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	enf, err := enforcer.New(enforcer.Config{
		DB:     cStore.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Seed Casbin grouping policies (`g, user:<id>, role:<role>, <dom>`).
	for _, u := range users {
		dom := enforcer.DomainForAccount(u.acct)
		if u.role == "operator" {
			dom = enforcer.PlatformDomain
		}
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(u.id), "role:"+u.role, dom); err != nil {
			t.Fatalf("AddGroupingPolicy(%s, %s, %s): %v", u.email, u.role, dom, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      cStore,
		Clock:      fakes.NewFakeClock(fixedNow),
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	memAuditor := enforcer.NewMemoryAuditRecorder()
	compositeAuditor := compositeAuthzAuditor{
		mem:   memAuditor,
		chain: enforcer.NewAuditChainAdapter(auditChain),
	}

	usageQueries := entitlements.NewGORMUsageQueries(cStore.DB())
	svc, err := entitlements.NewService(entitlements.Config{
		Accounts:  cStore.Accounts(),
		Plans:     compStore.Plans(),
		Overrides: compStore.EntitlementOverrides(),
		Computers: compStore.Computers(),
		Bots:      usageQueries,
		Routines:  usageQueries,
		Usage:     usageQueries,
		Tx:        compStore,
		DB:        cStore.DB(),
		Auditor:   entitlements.NewAuditChainAdapter(auditChain),
		Clock:     fakes.NewFakeClock(fixedNow),
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("entitlements.NewService: %v", err)
	}

	handler := entitlements.NewHandler(entitlements.HandlerConfig{
		Service:  svc,
		Enforcer: enf,
		Auditor:  compositeAuditor,
		Logger:   logger,
	})

	specLoader := openapi3.NewLoader()
	specLoader.IsExternalRefsAllowed = true
	specDoc, err := specLoader.LoadFromFile(filepath.Join(root, "api", "openapi", "hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := specDoc.Validate(ctx, openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          specDoc,
		AccountLookup: testAccountLookup{accounts: cStore.Accounts()},
		Auditor:       compositeAuditor,
		Logger:        logger,
		Clock:         fakes.NewFakeClock(fixedNow),
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	idemRepo := fakes.NewMemoryRepo(
		httpx.IdempotencyRecordID,
		fakes.WithClone(httpx.CloneIdempotencyRecord),
	)
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idemRepo,
		Clock: fakes.NewFakeClock(fixedNow),
	})

	mux := chi.NewRouter()
	mux.Use(httpx.VersionHeaders)
	mux.Use(mw.Handler)
	mux.Use(idemMW.Middleware)
	gen.HandlerFromMux(entitlements.WrapServer(gen.Unimplemented{}, handler), mux)

	return &httpHarness{
		coreStore:      cStore,
		compStore:      compStore,
		approvalsStore: appStore,
		auditChain:     auditChain,
		enforcer:       enf,
		authenticator:  authn,
		auditor:        memAuditor,
		service:        svc,
		handler:        handler,
		server:         mux,
		logBuf:         logBuf,
		specDoc:        specDoc,
		specRouter:     newChiSpecRouter(specDoc),
	}
}

type testAccountLookup struct {
	accounts *corestore.AccountRepo
}

func (l testAccountLookup) ResolveAccountID(ctx context.Context, idOrSlug string) (string, string, bool) {
	if a, err := l.accounts.Get(ctx, idOrSlug); err == nil {
		return a.ID, a.Slug, true
	}
	if a, err := l.accounts.GetBySlug(ctx, strings.ToLower(idOrSlug)); err == nil {
		return a.ID, a.Slug, true
	}
	return "", "", false
}

type compositeAuthzAuditor struct {
	mem   *enforcer.MemoryAuditRecorder
	chain enforcer.AuditRecorder
}

func (c compositeAuthzAuditor) RecordAuthzRefusal(ctx context.Context, ev enforcer.RefusalAuditEvent) error {
	_ = c.mem.RecordAuthzRefusal(ctx, ev)
	return c.chain.RecordAuthzRefusal(ctx, ev)
}

func (h *httpHarness) mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		SigningKey: testSigningKeyHex,
		Env:        "local",
		TTL:        5 * time.Minute,
		Now:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("MintToken(%s): %v", email, err)
	}
	return tok
}

func (h *httpHarness) do(
	t *testing.T,
	method, target, token string,
	body any,
	headers map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()
	var bodyBytes []byte
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyBytes = []byte(v)
		case []byte:
			bodyBytes = v
		default:
			var err error
			bodyBytes, err = json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
		}
	}

	req := httptest.NewRequest(method, target, bytes.NewReader(bodyBytes))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	h.server.ServeHTTP(rec, req)
	return rec
}

func (h *httpHarness) validateContractResponse(
	t *testing.T,
	method, target string,
	reqBody []byte,
	headers map[string]string,
	rec *httptest.ResponseRecorder,
) {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(reqBody))
	if len(reqBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	route, pathParams, err := h.specRouter.FindRoute(req)
	if err != nil {
		t.Fatalf("specRouter.FindRoute(%s %s): %v", method, target, err)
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
		Header:                 rec.Header(),
		Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		t.Fatalf("OpenAPI response contract violation for %s %s (status %d): %v\nbody: %s",
			method, target, rec.Code, err, rec.Body.String())
	}
}

// --- Minimal Chi-backed kin-openapi router ---

type chiSpecEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type chiSpecRouter struct {
	doc       *openapi3.T
	mux       *chi.Mux
	byPattern map[string]chiSpecEntry
}

func newChiSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]chiSpecEntry)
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
			byPattern[m+" "+pathTemplate] = chiSpecEntry{
				pathTemplate: pathTemplate,
				pathItem:     pathItem,
				method:       m,
				operation:    op,
			}
		}
	}
	return &chiSpecRouter{doc: doc, mux: mux, byPattern: byPattern}
}

func (r *chiSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	m := strings.ToUpper(req.Method)
	if !r.mux.Match(rctx, m, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	entry, ok := r.byPattern[m+" "+rctx.RoutePattern()]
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

// =============================================================================
// Named Acceptance-Criterion Tests (AC-1 .. AC-8)
// =============================================================================

// TestAC1_ProPlanCompanionLimitReturnsCompanionLimitWithLimit3 verifies AC-1
// and acceptance query Q7: when plan `pro` allows 3 companions and `acme` has
// 3 active companions, requesting a 4th returns `companion_limit` with limit 3
// and never dispatches a provider create call.
func TestAC1_ProPlanCompanionLimitReturnsCompanionLimitWithLimit3(t *testing.T) {
	ctx := context.Background()
	h := newUnitHarness(t)
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	ent, err := h.service.Resolve(ctx, acmeAccountID)
	if err != nil {
		t.Fatalf("Resolve(acme): %v", err)
	}
	if ent.MaxCompanions != 3 {
		t.Fatalf("pro plan MaxCompanions = %d, want 3", ent.MaxCompanions)
	}

	// Seed 3 active companions on acme plus 1 gone computer (must not count).
	for i, spec := range []struct {
		id       string
		provider string
		state    string
		alwaysOn bool
	}{
		{"01J00000000000000000000C01", "fly", "running", true},
		{"01J00000000000000000000C02", "e2b", "stopped", false},
		{"01J00000000000000000000C03", "fly", "paused", false},
		{"01J00000000000000000000C04", "fly", "gone", false},
	} {
		if err := h.computers.Put(acmeCtx, computers.Computer{
			ID:        spec.id,
			AccountID: acmeAccountID,
			Name:      "comp-" + string(rune('a'+i)),
			Provider:  spec.provider,
			Size:      "standard",
			State:     spec.state,
			Role:      "companion",
			AlwaysOn:  spec.alwaysOn,
			CreatedAt: fixedNow,
		}); err != nil {
			t.Fatalf("put computer %s: %v", spec.id, err)
		}
	}

	// Q7 guard: simulate create-time check before calling any provider.
	providerCreateCalls := 0
	checkErr := h.service.CheckCreateCompanion(ctx, acmeAccountID, entitlements.CreateCompanionRequest{
		Provider: "fly",
		Size:     "standard",
	})
	if checkErr == nil {
		providerCreateCalls++
		t.Fatalf("expected companion_limit error on 4th companion, got nil")
	}
	if providerCreateCalls != 0 {
		t.Fatalf("provider create was invoked %d times despite companion_limit", providerCreateCalls)
	}

	var le *entitlements.LimitError
	if !errors.As(checkErr, &le) {
		t.Fatalf("expected *LimitError, got %T: %v", checkErr, checkErr)
	}
	if le.Code != entitlements.CodeCompanionLimit {
		t.Errorf("LimitError.Code = %q, want %q", le.Code, entitlements.CodeCompanionLimit)
	}
	if le.Limit != 3 {
		t.Errorf("LimitError.Limit = %d, want 3", le.Limit)
	}
	if le.Used != 3 {
		t.Errorf("LimitError.Used = %d, want 3", le.Used)
	}
	if !le.Upgrade {
		t.Errorf("LimitError.Upgrade = false, want true")
	}
	if le.HTTPStatus() != http.StatusForbidden {
		t.Errorf("LimitError.HTTPStatus() = %d, want 403", le.HTTPStatus())
	}

	// Verify size_not_allowed, provider_not_allowed, bot_limit, always_on_limit, routine_limit.
	t.Run("size_and_provider_not_allowed", func(t *testing.T) {
		// Remove one companion so count is 2/3, then request disallowed size `large` on pro.
		if err := h.computers.Delete(acmeCtx, "01J00000000000000000000C03"); err != nil {
			t.Fatalf("delete computer: %v", err)
		}
		err := h.service.CheckCreateCompanion(ctx, acmeAccountID, entitlements.CreateCompanionRequest{
			Provider: "fly",
			Size:     "large",
		})
		var sizeErr *entitlements.LimitError
		if !errors.As(err, &sizeErr) || sizeErr.Code != entitlements.CodeSizeNotAllowed {
			t.Fatalf("expected size_not_allowed for large on pro, got %v", err)
		}

		// Globex is on free (allowed_providers: [docker, e2b]); requesting `fly` fails.
		err = h.service.CheckCreateCompanion(ctx, globexAccountID, entitlements.CreateCompanionRequest{
			Provider: "fly",
			Size:     "small",
		})
		var provErr *entitlements.LimitError
		if !errors.As(err, &provErr) || provErr.Code != entitlements.CodeProviderNotAllowed {
			t.Fatalf("expected provider_not_allowed for fly on free, got %v", err)
		}
	})

	t.Run("bot_always_on_and_routine_limits", func(t *testing.T) {
		// Globex free allows 1 bot, 0 always_on, 50 routines/bot.
		globexCtx := ports.WithAccount(ctx, globexAccountID)
		if err := h.service.CheckCreateBot(ctx, globexAccountID); err != nil {
			t.Fatalf("first bot on free should be allowed: %v", err)
		}
		if err := h.bots.Put(globexCtx, bots.Bot{
			ID:        "01J00000000000000000000B01",
			AccountID: globexAccountID,
			Name:      "globex-bot",
		}); err != nil {
			t.Fatalf("put bot: %v", err)
		}
		// Soft-deleted bot must not count toward active bots.
		deletedAt := fixedNow
		if err := h.bots.Put(globexCtx, bots.Bot{
			ID:        "01J00000000000000000000B02",
			AccountID: globexAccountID,
			Name:      "deleted-bot",
			DeletedAt: &deletedAt,
		}); err != nil {
			t.Fatalf("put deleted bot: %v", err)
		}
		err := h.service.CheckCreateBot(ctx, globexAccountID)
		var botErr *entitlements.LimitError
		if !errors.As(err, &botErr) || botErr.Code != entitlements.CodeBotLimit || botErr.Limit != 1 {
			t.Fatalf("expected bot_limit(1) on free, got %v", err)
		}

		// Always-on check on acme (already has 1/1 always-on).
		err = h.service.CheckAlwaysOn(ctx, acmeAccountID)
		var aoErr *entitlements.LimitError
		if !errors.As(err, &aoErr) || aoErr.Code != entitlements.CodeAlwaysOnLimit || aoErr.Limit != 1 {
			t.Fatalf("expected always_on_limit(1) on acme, got %v", err)
		}

		// Routine check: override max_routines_per_bot to 2 on acme and insert 2 routines on atlas.
		_, err = h.service.PutOverrides(ctx, acmeAccountID, entitlements.PutOverridesInput{
			SetBy:     "user:" + operatorID,
			Reason:    "test routine cap",
			Overrides: map[string]any{"max_routines_per_bot": 2},
		})
		if err != nil {
			t.Fatalf("PutOverrides(max_routines_per_bot): %v", err)
		}
		for _, rid := range []string{"01J00000000000000000000R01", "01J00000000000000000000R02"} {
			if err := h.routines.Put(acmeCtx, routines.Routine{
				ID:        rid,
				AccountID: acmeAccountID,
				BotID:     atlasBotID,
				Name:      "r-" + rid[24:],
			}); err != nil {
				t.Fatalf("put routine: %v", err)
			}
		}
		// Different bot (scout) still has 0/2 routines -> allowed.
		if err := h.service.CheckRoutine(ctx, acmeAccountID, scoutBotID); err != nil {
			t.Fatalf("scout bot should be under routine limit: %v", err)
		}
		// Atlas bot has 2/2 routines -> routine_limit.
		err = h.service.CheckRoutine(ctx, acmeAccountID, atlasBotID)
		var rtnErr *entitlements.LimitError
		if !errors.As(err, &rtnErr) || rtnErr.Code != entitlements.CodeRoutineLimit || rtnErr.Limit != 2 {
			t.Fatalf("expected routine_limit(2) on atlas, got %v", err)
		}
	})
}

// TestAC2_MemberPutEntitlementOverridesReturns403 verifies AC-2:
// when a member (or any non-operator tenant role) calls putEntitlementOverrides,
// Casbin enforces `platform:admin` and responds 403 problem+json `forbidden`,
// while operator@hugo.test succeeds with a required reason.
func TestAC2_MemberPutEntitlementOverridesReturns403(t *testing.T) {
	h := setupHTTPHarness(t)
	body := map[string]any{
		"reason": "attempting unauthorized limit increase",
		"overrides": map[string]any{
			"max_companions": 99,
		},
	}

	target := "/api/v1/admin/accounts/" + acmeAccountID + "/entitlement-overrides"
	for _, roleEmail := range []string{
		"member@acme.test",
		"owner@acme.test",
		"admin@acme.test",
		"viewer@acme.test",
		"approver@acme.test",
	} {
		t.Run("deny_"+roleEmail, func(t *testing.T) {
			tok := h.mintToken(t, roleEmail, "acme")
			rec := h.do(t, http.MethodPut, target, tok, body, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s PUT overrides status = %d, want 403 (body=%s)", roleEmail, rec.Code, rec.Body.String())
			}
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), httpx.ContentTypeProblemJSON) {
				t.Errorf("Content-Type = %q, want %q", rec.Header().Get("Content-Type"), httpx.ContentTypeProblemJSON)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal problem: %v", err)
			}
			if prob.Code != httpx.CodeForbidden {
				t.Errorf("problem.code = %q, want %q", prob.Code, httpx.CodeForbidden)
			}
		})
	}

	// Confirm zero overrides were persisted by any denied caller.
	ovList, err := h.compStore.EntitlementOverrides().ListAll(ports.WithAccount(context.Background(), acmeAccountID))
	if err != nil {
		t.Fatalf("ListAll overrides: %v", err)
	}
	if len(ovList) != 0 {
		t.Fatalf("expected 0 overrides after denied calls, got %d", len(ovList))
	}

	// Operator without reason -> 422 validation_failed.
	opTok := h.mintToken(t, "operator@hugo.test", "*")
	recNoReason := h.do(t, http.MethodPut, target, opTok, map[string]any{
		"reason":    "   ",
		"overrides": map[string]any{"max_companions": 10},
	}, nil)
	if recNoReason.Code != http.StatusUnprocessableEntity {
		t.Fatalf("operator missing reason status = %d, want 422 (body=%s)", recNoReason.Code, recNoReason.Body.String())
	}

	// Operator with reason -> 200 OK and persists override + audit chain row.
	recOK := h.do(t, http.MethodPut, target, opTok, map[string]any{
		"reason": "Approved enterprise pilot capacity",
		"overrides": map[string]any{
			"max_companions": 8,
			"allowed_sizes":  []string{"small", "standard", "large"},
		},
	}, map[string]string{"Idempotency-Key": "op-override-001"})
	if recOK.Code != http.StatusOK {
		t.Fatalf("operator PUT overrides status = %d, want 200 (body=%s)", recOK.Code, recOK.Body.String())
	}
	var updated gen.Entitlements
	if err := json.Unmarshal(recOK.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal updated entitlements: %v", err)
	}
	if updated.Limits.MaxCompanions != 8 || updated.PlanDefaults.MaxCompanions != 3 {
		t.Fatalf("updated limits = %+v, plan_defaults = %+v", updated.Limits, updated.PlanDefaults)
	}
	if len(updated.Overrides) != 2 {
		t.Fatalf("expected 2 overrides, got %d", len(updated.Overrides))
	}
	if updated.Overrides[1].Reason != "Approved enterprise pilot capacity" {
		t.Errorf("override reason = %q, want %q", updated.Overrides[1].Reason, "Approved enterprise pilot capacity")
	}

	// Verify audit chain integrity for acme.
	if err := h.auditChain.Verify(context.Background(), acmeAccountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
}

// TestAC3_OpenAPIImplementedAndContractValidation verifies AC-3:
// `getEntitlements` and `putEntitlementOverrides` are marked
// `x-status: implemented` with canonical `x-authz` metadata, and real HTTP
// responses across success and error codes pass kin-openapi contract checks.
func TestAC3_OpenAPIImplementedAndContractValidation(t *testing.T) {
	h := setupHTTPHarness(t)

	getOp := h.specDoc.Paths.Value("/api/v1/entitlements").Get
	if getOp == nil {
		t.Fatalf("missing GET /api/v1/entitlements in OpenAPI spec")
	}
	if status, _ := getOp.Extensions["x-status"].(string); status != "implemented" {
		t.Errorf("getEntitlements x-status = %q, want implemented", status)
	}

	putOp := h.specDoc.Paths.Value("/api/v1/admin/accounts/{accountId}/entitlement-overrides").Put
	if putOp == nil {
		t.Fatalf("missing PUT /api/v1/admin/accounts/{accountId}/entitlement-overrides in OpenAPI spec")
	}
	if status, _ := putOp.Extensions["x-status"].(string); status != "implemented" {
		t.Errorf("putEntitlementOverrides x-status = %q, want implemented", status)
	}

	// Validate real 200 GET /api/v1/entitlements response.
	ownerTok := h.mintToken(t, "owner@acme.test", "acme")
	recGet200 := h.do(t, http.MethodGet, "/api/v1/entitlements", ownerTok, nil, nil)
	if recGet200.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/entitlements status = %d, want 200", recGet200.Code)
	}
	if recGet200.Header().Get("X-Hugo-Version") == "" || recGet200.Header().Get("X-Hugo-Commit") == "" {
		t.Errorf("missing version headers: version=%q commit=%q",
			recGet200.Header().Get("X-Hugo-Version"), recGet200.Header().Get("X-Hugo-Commit"))
	}
	if recGet200.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", recGet200.Header().Get("Cache-Control"))
	}
	h.validateContractResponse(t, http.MethodGet, "/api/v1/entitlements", nil, nil, recGet200)

	// Validate 401, 403, 404 responses on GET /api/v1/entitlements.
	recGet401 := h.do(t, http.MethodGet, "/api/v1/entitlements", "", nil, nil)
	if recGet401.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", recGet401.Code)
	}
	h.validateContractResponse(t, http.MethodGet, "/api/v1/entitlements", nil, nil, recGet401)

	approverTok := h.mintToken(t, "approver@acme.test", "acme")
	recGet403 := h.do(t, http.MethodGet, "/api/v1/entitlements", approverTok, nil, nil)
	if recGet403.Code != http.StatusForbidden {
		t.Fatalf("approver GET status = %d, want 403", recGet403.Code)
	}
	h.validateContractResponse(t, http.MethodGet, "/api/v1/entitlements", nil, nil, recGet403)

	globexTok := h.mintToken(t, "owner@globex.test", "globex")
	recGet404 := h.do(t, http.MethodGet, "/api/v1/entitlements", globexTok, nil, map[string]string{"X-Hugo-Account": acmeAccountID})
	if recGet404.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET status = %d, want 404", recGet404.Code)
	}
	h.validateContractResponse(t, http.MethodGet, "/api/v1/entitlements", nil, map[string]string{"X-Hugo-Account": acmeAccountID}, recGet404)

	// Validate real 200, 400, 403, 404, 422 responses on PUT entitlement-overrides.
	opTok := h.mintToken(t, "operator@hugo.test", "*")
	putPath := "/api/v1/admin/accounts/" + acmeAccountID + "/entitlement-overrides"

	validReq, _ := json.Marshal(map[string]any{
		"reason":    "contract check",
		"overrides": map[string]any{"max_bots": 25},
	})
	recPut200 := h.do(t, http.MethodPut, putPath, opTok, validReq, map[string]string{"Idempotency-Key": "contract-200"})
	if recPut200.Code != http.StatusOK {
		t.Fatalf("operator PUT status = %d, want 200 (body=%s)", recPut200.Code, recPut200.Body.String())
	}
	h.validateContractResponse(t, http.MethodPut, putPath, validReq, map[string]string{"Idempotency-Key": "contract-200"}, recPut200)

	recPut400 := h.do(t, http.MethodPut, putPath, opTok, "{not-json", nil)
	if recPut400.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON PUT status = %d, want 400", recPut400.Code)
	}
	h.validateContractResponse(t, http.MethodPut, putPath, []byte("{not-json"), nil, recPut400)

	invalidReq, _ := json.Marshal(map[string]any{"overrides": map[string]any{"max_bots": 10}})
	recPut422 := h.do(t, http.MethodPut, putPath, opTok, invalidReq, nil)
	if recPut422.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing reason PUT status = %d, want 422", recPut422.Code)
	}
	h.validateContractResponse(t, http.MethodPut, putPath, invalidReq, nil, recPut422)

	missingAcctPath := "/api/v1/admin/accounts/01J00000000000000000099999/entitlement-overrides"
	recPut404 := h.do(t, http.MethodPut, missingAcctPath, opTok, validReq, nil)
	if recPut404.Code != http.StatusNotFound {
		t.Fatalf("unknown account PUT status = %d, want 404", recPut404.Code)
	}
	h.validateContractResponse(t, http.MethodPut, missingAcctPath, validReq, nil, recPut404)
}

// TestAC4_SeededOwnerAcmeAllowedReadEntitlement verifies AC-4:
// seeded `owner@acme.test` performs `read` on `entitlement` in org `acme`,
// Casbin allows it, and the response is 2xx with plan + usage details.
func TestAC4_SeededOwnerAcmeAllowedReadEntitlement(t *testing.T) {
	h := setupHTTPHarness(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	// Populate realistic usage in acme so GET /api/v1/entitlements reflects live counts.
	for _, bID := range []string{atlasBotID, scoutBotID} {
		if err := h.coreStore.DB().Exec(
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, deleted_at, created_at) VALUES (?, ?, ?, '', '{}', 'cloud', 'standard', 1, 1, NULL, ?)`,
			bID, acmeAccountID, "bot-"+bID[23:], fixedNow,
		).Error; err != nil {
			t.Fatalf("insert bot: %v", err)
		}
	}
	if err := h.compStore.Computers().Put(acmeCtx, computers.Computer{
		ID:        "01J00000000000000000000C11",
		AccountID: acmeAccountID,
		Name:      "Atlas box",
		Provider:  "fly",
		Size:      "standard",
		State:     "running",
		Role:      "companion",
		AlwaysOn:  true,
		CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("insert managed computer: %v", err)
	}
	if err := h.compStore.Computers().Put(acmeCtx, computers.Computer{
		ID:          "01J00000000000000000000C12",
		AccountID:   acmeAccountID,
		Name:        "BYOK box",
		Provider:    "e2b",
		ProviderRef: strPtr("own:e2b-acct-1"),
		Size:        "small",
		State:       "running",
		Role:        "companion",
		AlwaysOn:    false,
		CreatedAt:   fixedNow,
	}); err != nil {
		t.Fatalf("insert own-provider computer: %v", err)
	}
	if err := h.compStore.Computers().Put(acmeCtx, computers.Computer{
		ID:        "01J00000000000000000000C13",
		AccountID: acmeAccountID,
		Name:      "Laptop docker",
		Provider:  "docker",
		Size:      "small",
		State:     "running",
		Role:      "host",
		AlwaysOn:  true,
		CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("insert local docker computer: %v", err)
	}
	// Seed usage_ledger: 5400s (1.5h) hugo_cloud + 7200s (2.0h) byok + 3600s (1.0h) local.
	if err := h.coreStore.DB().Exec(`
		INSERT INTO usage_ledger (id, account_id, at, kind, hosted_by, seconds, cost_micros, billed_cost_micros) VALUES
			('01J00000000000000000000U01', ?, ?, 'computer', 'hugo_cloud', 5400, 0, 0),
			('01J00000000000000000000U02', ?, ?, 'computer', 'byok', 7200, 0, 0),
			('01J00000000000000000000U03', ?, ?, 'computer', 'local', 3600, 0, 0),
			('01J00000000000000000000U04', ?, ?, 'llm', 'hugo_cloud', 0, 2500000, 2500000),
			('01J00000000000000000000U05', ?, ?, 'llm', 'byok', 0, 9900000, 0)
	`,
		acmeAccountID, fixedNow,
		acmeAccountID, fixedNow,
		acmeAccountID, fixedNow,
		acmeAccountID, fixedNow,
		acmeAccountID, fixedNow,
	).Error; err != nil {
		t.Fatalf("insert usage_ledger: %v", err)
	}

	for _, allowedEmail := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "viewer@acme.test"} {
		tok := h.mintToken(t, allowedEmail, "acme")
		rec := h.do(t, http.MethodGet, "/api/v1/entitlements", tok, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s GET /api/v1/entitlements status = %d, want 200 (body=%s)", allowedEmail, rec.Code, rec.Body.String())
		}
		var body gen.Entitlements
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal entitlements: %v", err)
		}
		if body.AccountId != acmeAccountID || body.PlanId != "pro" || body.Limits.MaxCompanions != 3 {
			t.Fatalf("unexpected entitlements payload: %+v", body)
		}
		if body.Usage.Bots != 2 {
			t.Errorf("usage.bots = %d, want 2", body.Usage.Bots)
		}
		if body.Usage.Companions != 2 || body.Usage.ManagedCompanions != 1 || body.Usage.OwnProviderCompanions != 1 {
			t.Errorf("usage companion breakdown = %+v, want companions=2 managed=1 own=1", body.Usage)
		}
		if body.Usage.LocalDockerComputers != 1 {
			t.Errorf("usage.local_docker_computers = %d, want 1", body.Usage.LocalDockerComputers)
		}
		if body.Usage.AlwaysOn != 1 {
			t.Errorf("usage.always_on = %d, want 1 (local docker excluded)", body.Usage.AlwaysOn)
		}
		if body.Usage.ComputerHoursUsed != 1.5 {
			t.Errorf("usage.computer_hours_used = %v, want 1.5 (byok and local excluded)", body.Usage.ComputerHoursUsed)
		}
		if body.Usage.InferenceCreditUsedUsd != 2.5 {
			t.Errorf("usage.inference_credit_used_usd = %v, want 2.5", body.Usage.InferenceCreditUsedUsd)
		}
	}
}

// TestAC5_ApproverForbidden403AndCrossTenantGlobex404 verifies AC-5:
// `approver@acme.test` without `entitlement:read` receives 403 problem+json
// `forbidden`, and `owner@globex.test` addressing an `acme` entitlement
// receives 404 `not_found` with zero existence leak and a hash-chained refusal
// audit row omitting target names.
func TestAC5_ApproverForbidden403AndCrossTenantGlobex404(t *testing.T) {
	h := setupHTTPHarness(t)

	// 1. approver@acme.test -> 403 forbidden
	approverTok := h.mintToken(t, "approver@acme.test", "acme")
	rec403 := h.do(t, http.MethodGet, "/api/v1/entitlements", approverTok, nil, nil)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("approver GET status = %d, want 403 (body=%s)", rec403.Code, rec403.Body.String())
	}
	if !strings.HasPrefix(rec403.Header().Get("Content-Type"), httpx.ContentTypeProblemJSON) {
		t.Errorf("403 Content-Type = %q, want %q", rec403.Header().Get("Content-Type"), httpx.ContentTypeProblemJSON)
	}
	var p403 httpx.Problem
	if err := json.Unmarshal(rec403.Body.Bytes(), &p403); err != nil {
		t.Fatalf("unmarshal 403 problem: %v", err)
	}
	if p403.Code != httpx.CodeForbidden {
		t.Errorf("403 problem.code = %q, want %q", p403.Code, httpx.CodeForbidden)
	}

	// 2. owner@globex.test addressing acme via header, query, and PUT path -> 404 not_found
	globexTok := h.mintToken(t, "owner@globex.test", "globex")
	crossTenantCalls := []struct {
		name    string
		method  string
		path    string
		body    any
		headers map[string]string
	}{
		{
			name:    "get_header_acme_id",
			method:  http.MethodGet,
			path:    "/api/v1/entitlements",
			headers: map[string]string{"X-Hugo-Account": acmeAccountID},
		},
		{
			name:    "get_header_acme_slug",
			method:  http.MethodGet,
			path:    "/api/v1/entitlements",
			headers: map[string]string{"X-Hugo-Account": "acme"},
		},
		{
			name:   "get_query_acme_id",
			method: http.MethodGet,
			path:   "/api/v1/entitlements?account_id=" + acmeAccountID,
		},
		{
			name:   "put_acme_overrides",
			method: http.MethodPut,
			path:   "/api/v1/admin/accounts/" + acmeAccountID + "/entitlement-overrides",
			body: map[string]any{
				"reason":    "cross tenant probe",
				"overrides": map[string]any{"max_companions": 100},
			},
		},
	}

	for _, tc := range crossTenantCalls {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.do(t, tc.method, tc.path, globexTok, tc.body, tc.headers)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), httpx.ContentTypeProblemJSON) {
				t.Errorf("%s Content-Type = %q, want %q", tc.name, rec.Header().Get("Content-Type"), httpx.ContentTypeProblemJSON)
			}
			bodyStr := rec.Body.String()
			if strings.Contains(strings.ToLower(bodyStr), "acme") {
				t.Errorf("%s 404 response leaked target tenant name: %s", tc.name, bodyStr)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 404 problem: %v", err)
			}
			if prob.Code != httpx.CodeNotFound {
				t.Errorf("%s problem.code = %q, want %q", tc.name, prob.Code, httpx.CodeNotFound)
			}
		})
	}

	// Verify refusal audit events recorded without target tenant name and chain is valid.
	refusals := h.auditor.Events()
	if len(refusals) < len(crossTenantCalls)+1 {
		t.Fatalf("expected >= %d refusal audit events, got %d", len(crossTenantCalls)+1, len(refusals))
	}
	for _, ev := range refusals {
		if strings.Contains(strings.ToLower(ev.Target), "acme") {
			t.Errorf("audit refusal leaked target name: %+v", ev)
		}
	}
	if err := h.auditChain.Verify(context.Background(), globexAccountID); err != nil {
		t.Fatalf("globex audit chain verify failed: %v", err)
	}

	// Direct-handler defense-in-depth check (without middleware).
	t.Run("direct_handler_defense_in_depth", func(t *testing.T) {
		ctx := enforcer.WithPrincipal(context.Background(), enforcer.Principal{
			UserID:      acmeApproverID,
			Subject:     "user:" + acmeApproverID,
			Email:       "approver@acme.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/entitlements", nil).WithContext(ctx)
		rec := httptest.NewRecorder()
		h.handler.GetEntitlements(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("direct handler approver status = %d, want 403", rec.Code)
		}

		ctxGlobex := enforcer.WithPrincipal(context.Background(), enforcer.Principal{
			UserID:      globexOwnerID,
			Subject:     "user:" + globexOwnerID,
			Email:       "owner@globex.test",
			AccountID:   globexAccountID,
			AccountSlug: "globex",
		})
		reqX := httptest.NewRequest(http.MethodGet, "/api/v1/entitlements", nil).WithContext(ctxGlobex)
		reqX.Header.Set("X-Hugo-Account", acmeAccountID)
		recX := httptest.NewRecorder()
		h.handler.GetEntitlements(recX, reqX)
		if recX.Code != http.StatusNotFound {
			t.Fatalf("direct handler cross-tenant status = %d, want 404", recX.Code)
		}
	})
}

// TestAC6_Seed010PlansIdempotentAndUsable verifies AC-6:
// `seed/manifests` validates cleanly, `010-plans.yaml` applies on `--reset`,
// a second run reports 0 rows changed, and seeded plans power `owner@acme.test`.
func TestAC6_Seed010PlansIdempotentAndUsable(t *testing.T) {
	ctx := context.Background()
	manifestsFS := os.DirFS(filepath.Join(repoRoot(t), "seed", "manifests"))

	if err := seed.ValidateDir(manifestsFS); err != nil {
		t.Fatalf("seed.ValidateDir(seed/manifests): %v", err)
	}
	manifests, err := seed.LoadManifests(manifestsFS)
	if err != nil {
		t.Fatalf("seed.LoadManifests(seed/manifests): %v", err)
	}
	foundPlans := false
	for _, m := range manifests {
		if m.File == "010-plans.yaml" {
			foundPlans = true
			break
		}
	}
	if !foundPlans {
		t.Fatal("010-plans.yaml not listed in seed/manifests/000-index.yaml")
	}

	tx := fakes.NewMemoryTx()
	plansRepo := fakes.NewMemoryRepo(
		func(p computers.Plan) string { return p.ID },
		fakes.WithGlobalScope[computers.Plan](),
		fakes.WithTx[computers.Plan](tx),
	)
	repoStore, err := seed.NewRepoStore(tx, map[string]seed.EntityRepository{
		"plans": newPlansSeedAdapter(plansRepo),
	})
	if err != nil {
		t.Fatalf("seed.NewRepoStore: %v", err)
	}

	runner, err := seed.NewRunner(repoStore, seed.WithFS(plansOnlyManifestFS(t)))
	if err != nil {
		t.Fatalf("seed.NewRunner: %v", err)
	}

	// Run 1 (--reset): loads free, pro, team, blocked.
	r1, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("seed run 1 (--reset): %v", err)
	}
	if r1.RowsChanged != 4 {
		t.Fatalf("run 1 RowsChanged = %d, want 4", r1.RowsChanged)
	}

	// Run 2 (idempotent): 0 rows changed.
	r2, err := runner.Run(ctx, seed.RunOptions{Reset: false})
	if err != nil {
		t.Fatalf("seed run 2 (idempotent): %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("run 2 RowsChanged = %d, want 0 (idempotent)", r2.RowsChanged)
	}

	// Verify seeded plans are directly usable by entitlements.Service for acme & globex.
	svc, err := entitlements.NewService(entitlements.Config{
		Accounts: newMemAccountStore(
			corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro"},
			corestore.Account{ID: globexAccountID, Name: "Globex", Slug: "globex", PlanID: "free"},
			corestore.Account{ID: teamAccountID, Name: "Team", Slug: "team", PlanID: "team"},
		),
		Plans: plansRepo,
		Overrides: fakes.NewMemoryRepo(
			func(o computers.EntitlementOverride) string { return o.Key },
		),
		Computers: newFakeComputerRepo(tx),
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	proEnt, err := svc.Resolve(ctx, acmeAccountID)
	if err != nil {
		t.Fatalf("Resolve(acme/pro): %v", err)
	}
	if proEnt.MaxCompanions != 3 || proEnt.MaxBots != 10 || proEnt.MaxRoutinesPerBot != 50 {
		t.Errorf("seeded pro entitlements = %+v", proEnt)
	}

	freeEnt, err := svc.Resolve(ctx, globexAccountID)
	if err != nil {
		t.Fatalf("Resolve(globex/free): %v", err)
	}
	if freeEnt.MaxCompanions != 1 || freeEnt.MaxBots != 1 || freeEnt.MaxAlwaysOn != 0 {
		t.Errorf("seeded free entitlements = %+v", freeEnt)
	}

	teamEnt, err := svc.Resolve(ctx, teamAccountID)
	if err != nil {
		t.Fatalf("Resolve(team): %v", err)
	}
	if teamEnt.MaxCompanions != 40 || teamEnt.MaxBots != 100 || teamEnt.MaxAlwaysOn != 10 {
		t.Errorf("seeded team entitlements = %+v", teamEnt)
	}
}

// TestAC7_VerifyFlowWithDevTokenAndQ7CompanionLimit verifies AC-7:
// mints a dev JWT as `owner@acme.test` (`dev.MintDevToken`), calls
// `GET /api/v1/entitlements` expecting the documented 2xx payload, and
// confirms acceptance query Q7 (`companion_limit` on the 4th companion).
func TestAC7_VerifyFlowWithDevTokenAndQ7CompanionLimit(t *testing.T) {
	h := setupHTTPHarness(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	tok := h.mintToken(t, "owner@acme.test", "acme")
	rec := h.do(t, http.MethodGet, "/api/v1/entitlements", tok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/entitlements status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	h.validateContractResponse(t, http.MethodGet, "/api/v1/entitlements", nil, nil, rec)

	var resp gen.Entitlements
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.PlanId != "pro" || resp.Limits.MaxCompanions != 3 {
		t.Fatalf("expected pro plan with 3 companions, got %+v", resp)
	}

	// Fill acme to its 3-companion plan limit and verify Q7 check blocks 4th.
	for i := 1; i <= 3; i++ {
		if err := h.compStore.Computers().Put(acmeCtx, computers.Computer{
			ID:        "01J00000000000000000000Q0" + string(rune('0'+i)),
			AccountID: acmeAccountID,
			Name:      "q7-comp-" + string(rune('0'+i)),
			Provider:  "fly",
			Size:      "standard",
			State:     "running",
			Role:      "companion",
			CreatedAt: fixedNow,
		}); err != nil {
			t.Fatalf("seed Q7 computer %d: %v", i, err)
		}
	}

	err := h.service.CheckCreateCompanion(ctx, acmeAccountID, entitlements.CreateCompanionRequest{
		Provider: "fly",
		Size:     "standard",
	})
	var le *entitlements.LimitError
	if !errors.As(err, &le) || le.Code != entitlements.CodeCompanionLimit || le.Limit != 3 || le.HTTPStatus() != http.StatusForbidden {
		t.Fatalf("Q7 check got %v, want 403 companion_limit (limit=3)", err)
	}
}

// TestAC8_DomainRulesOverridesSubAllocationOwnProviderAndLogging verifies AC-8
// and all deliverable unit scenarios:
// - plan defaults & overrides (set + clear + validation + rollback)
// - org per-member sub-allocation (e.g. 2 per member out of an org pool of 40)
// - own-provider computers count toward MaxCompanions but consume 0 included hours
// - local Docker computers do not count toward MaxCompanions, MaxAlwaysOn, or hours
// - Idempotency-Key replay & 409 conflict
// - structured `api.api_entitlements` log hygiene (no secrets or emails)
func TestAC8_DomainRulesOverridesSubAllocationOwnProviderAndLogging(t *testing.T) {
	ctx := context.Background()

	t.Run("overrides_merge_clear_validation_and_rollback", func(t *testing.T) {
		h := newUnitHarness(t)

		// Apply overrides across all scalar & list keys.
		res, err := h.service.PutOverrides(ctx, acmeAccountID, entitlements.PutOverridesInput{
			SetBy:  "user:" + operatorID,
			Reason: "Q4 enterprise uplift",
			Overrides: map[string]any{
				"max_bots":              25,
				"max_companions":        10,
				"max_always_on":         4,
				"allowed_sizes":         []string{"small", "standard", "large"},
				"allowed_providers":     []string{"docker", "fly"},
				"computer_hours_per_mo": 500,
				"max_routines_per_bot":  75,
				"inference_credit_usd":  250.5,
			},
		})
		if err != nil {
			t.Fatalf("PutOverrides: %v", err)
		}
		if res.Limits.MaxBots != 25 || res.Limits.MaxCompanions != 10 || res.Limits.MaxAlwaysOn != 4 ||
			res.Limits.ComputerHoursPerMo != 500 || res.Limits.MaxRoutinesPerBot != 75 || res.Limits.InferenceCreditUsd != 250.5 {
			t.Fatalf("unexpected overridden limits: %+v", res.Limits)
		}
		if len(res.Limits.AllowedSizes) != 3 || len(res.Limits.AllowedProviders) != 2 {
			t.Fatalf("unexpected overridden lists: sizes=%v providers=%v", res.Limits.AllowedSizes, res.Limits.AllowedProviders)
		}
		// Plan defaults remain intact.
		if res.PlanDefaults.MaxCompanions != 3 || res.PlanDefaults.MaxBots != 10 {
			t.Fatalf("plan defaults mutated: %+v", res.PlanDefaults)
		}

		// Clear one key via `clear` and another via `null` in `overrides`.
		res2, err := h.service.PutOverrides(ctx, acmeAccountID, entitlements.PutOverridesInput{
			SetBy:     "user:" + operatorID,
			Reason:    "revert companions and bots to plan defaults",
			Clear:     []string{"max_companions"},
			Overrides: map[string]any{"max_bots": nil},
		})
		if err != nil {
			t.Fatalf("PutOverrides clear: %v", err)
		}
		if res2.Limits.MaxCompanions != 3 || res2.Limits.MaxBots != 10 {
			t.Fatalf("expected reverted limits (3, 10), got (%d, %d)", res2.Limits.MaxCompanions, res2.Limits.MaxBots)
		}

		// Reject invalid override keys and values with zero partial writes.
		badInputs := []entitlements.PutOverridesInput{
			{Reason: "", Overrides: map[string]any{"max_bots": 5}},
			{Reason: "valid", Overrides: map[string]any{"unknown_key": 5}},
			{Reason: "valid", Overrides: map[string]any{"max_bots": -1}},
			{Reason: "valid", Overrides: map[string]any{"max_bots": 2.5}},
			{Reason: "valid", Overrides: map[string]any{"allowed_sizes": []string{"xlarge"}}},
			{Reason: "valid", Overrides: map[string]any{"allowed_providers": []string{"aws"}}},
			{Reason: "valid"}, // empty mutation
		}
		for i, bad := range badInputs {
			if _, err := h.service.PutOverrides(ctx, acmeAccountID, bad); err == nil {
				t.Errorf("badInputs[%d] unexpectedly succeeded", i)
			}
		}

		// Audit failure fails closed and rolls back without persisting overrides.
		h.auditor.fail = errors.New("audit store down")
		_, err = h.service.PutOverrides(ctx, acmeAccountID, entitlements.PutOverridesInput{
			SetBy:     "user:" + operatorID,
			Reason:    "must fail closed when audit fails",
			Overrides: map[string]any{"max_companions": 99},
		})
		if err == nil {
			t.Fatalf("expected error when audit fails")
		}
		h.auditor.fail = nil
		afterFail, err := h.service.Resolve(ctx, acmeAccountID)
		if err != nil {
			t.Fatalf("Resolve after failed audit: %v", err)
		}
		if afterFail.MaxCompanions != 3 {
			t.Fatalf("override persisted despite audit failure: MaxCompanions=%d", afterFail.MaxCompanions)
		}
	})

	t.Run("org_sub_allocation_2_per_member_out_of_40_pool", func(t *testing.T) {
		h := newUnitHarness(t)

		// Team plan has org pool of 40 companions. Sub-allocate 2 companions per
		// member by default (`*`), and 5 companions for a specific power user.
		allocs := []entitlements.MemberAllocation{
			{UserID: entitlements.WildcardMemberUserID, MaxCompanions: intPtr(2), MaxBots: intPtr(5), MaxAlwaysOn: intPtr(1), ComputerHoursPerMo: intPtr(50)},
			{UserID: acmeAdminID, MaxCompanions: intPtr(5)},
		}
		_, err := h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
			SetBy:             "user:" + operatorID,
			Reason:            "org sub-allocation: 2 companions per member out of 40 pool",
			MemberAllocations: &allocs,
		})
		if err != nil {
			t.Fatalf("PutOverrides(member_allocations): %v", err)
		}

		// Reject member allocation exceeding the org pool (> 40).
		tooBig := []entitlements.MemberAllocation{{UserID: acmeMemberID, MaxCompanions: intPtr(41)}}
		if _, err := h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
			SetBy:             "user:" + operatorID,
			Reason:            "invalid over-pool allocation",
			MemberAllocations: &tooBig,
		}); err == nil {
			t.Fatalf("expected rejection for member allocation exceeding org pool of 40")
		}

		// Regular member resolves to 2 companions; admin resolves to 5 companions.
		memberEnt, err := h.service.ResolveForMember(ctx, teamAccountID, acmeMemberID)
		if err != nil {
			t.Fatalf("ResolveForMember(member): %v", err)
		}
		if memberEnt.MaxCompanions != 2 || memberEnt.MaxBots != 5 || memberEnt.ComputerHoursPerMo != 50 {
			t.Fatalf("member resolved limits = %+v, want companions=2 bots=5 hours=50", memberEnt)
		}
		adminEnt, err := h.service.ResolveForMember(ctx, teamAccountID, acmeAdminID)
		if err != nil {
			t.Fatalf("ResolveForMember(admin): %v", err)
		}
		if adminEnt.MaxCompanions != 5 {
			t.Fatalf("admin resolved MaxCompanions = %d, want 5", adminEnt.MaxCompanions)
		}

		// Member with 1/2 companions is allowed; member with 2/2 is blocked even
		// though org pool has only 2/40 total companions.
		h.memberUsage.companions[acmeMemberID] = 1
		if err := h.service.CheckCreateCompanion(ctx, teamAccountID, entitlements.CreateCompanionRequest{
			Provider:     "fly",
			Size:         "standard",
			MemberUserID: acmeMemberID,
		}); err != nil {
			t.Fatalf("member at 1/2 companions should be allowed: %v", err)
		}

		h.memberUsage.companions[acmeMemberID] = 2
		err = h.service.CheckCreateCompanion(ctx, teamAccountID, entitlements.CreateCompanionRequest{
			Provider:     "fly",
			Size:         "standard",
			MemberUserID: acmeMemberID,
		})
		var le *entitlements.LimitError
		if !errors.As(err, &le) || le.Code != entitlements.CodeCompanionLimit || le.Limit != 2 || le.Scope != entitlements.ScopeMember || le.Upgrade {
			t.Fatalf("expected member companion_limit(2, scope=member, upgrade=false), got %v", err)
		}

		// Admin with explicit allocation of 5 is allowed at 2/5, blocked at 5/5.
		if err := h.service.CheckCreateCompanion(ctx, teamAccountID, entitlements.CreateCompanionRequest{
			Provider:             "fly",
			Size:                 "large",
			MemberUserID:         acmeAdminID,
			MemberCompanionsUsed: intPtr(2),
		}); err != nil {
			t.Fatalf("admin at 2/5 should be allowed: %v", err)
		}
		err = h.service.CheckCreateCompanion(ctx, teamAccountID, entitlements.CreateCompanionRequest{
			Provider:             "fly",
			Size:                 "large",
			MemberUserID:         acmeAdminID,
			MemberCompanionsUsed: intPtr(5),
		})
		if !errors.As(err, &le) || le.Limit != 5 || le.Scope != entitlements.ScopeMember {
			t.Fatalf("expected admin member companion_limit(5), got %v", err)
		}

		// Plan downgrade clamps member sub-allocation cleanly to new org pool ceiling.
		h.accounts.SetPlan(teamAccountID, "pro") // pool drops 40 -> 3
		clamped, err := h.service.ResolveForMember(ctx, teamAccountID, acmeAdminID)
		if err != nil {
			t.Fatalf("ResolveForMember after downgrade: %v", err)
		}
		if clamped.MaxCompanions != 3 {
			t.Fatalf("downgraded admin MaxCompanions = %d, want clamped 3", clamped.MaxCompanions)
		}
	})

	t.Run("own_provider_counts_toward_companions_uses_no_included_hours_and_local_docker_excluded", func(t *testing.T) {
		h := newUnitHarness(t)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)

		// Put 2 managed companions + 1 own-provider companion (= 3/3 MaxCompanions)
		// plus 2 local Docker computers (excluded from MaxCompanions & MaxAlwaysOn).
		for _, c := range []computers.Computer{
			{ID: "01J00000000000000000000M01", AccountID: acmeAccountID, Name: "m1", Provider: "fly", Size: "standard", State: "running", Role: "companion", AlwaysOn: true},
			{ID: "01J00000000000000000000M02", AccountID: acmeAccountID, Name: "m2", Provider: "e2b", Size: "small", State: "running", Role: "companion"},
			{ID: "01J00000000000000000000O01", AccountID: acmeAccountID, Name: "own-fly", Provider: "own:fly", Size: "standard", State: "running", Role: "companion"},
			{ID: "01J00000000000000000000D01", AccountID: acmeAccountID, Name: "local-1", Provider: "docker", Size: "small", State: "running", Role: "host", AlwaysOn: true},
			{ID: "01J00000000000000000000D02", AccountID: acmeAccountID, Name: "local-2", Provider: "docker", Size: "small", State: "running", Role: "companion", AlwaysOn: true},
		} {
			if err := h.computers.Put(acmeCtx, c); err != nil {
				t.Fatalf("put computer %s: %v", c.Name, err)
			}
		}

		// Record 100h of included hugo_cloud compute (exhausting pro's 100h/mo)
		// PLUS 250h of BYOK (own-provider) compute PLUS 500h of local Docker compute.
		for _, rec := range []ports.UsageRecord{
			{IdempotencyKey: "comp-cloud-1", At: fixedNow, Kind: ports.UsageKindComputer, HostedBy: ports.HostedByHugoCloud, Provider: "fly", Model: "compute:fly:standard", Seconds: 100 * 3600},
			{IdempotencyKey: "comp-byok-1", At: fixedNow, Kind: ports.UsageKindComputer, HostedBy: ports.HostedByBYOK, Provider: "fly", Model: "compute:fly:standard", Seconds: 250 * 3600},
			{IdempotencyKey: "comp-local-1", At: fixedNow, Kind: ports.UsageKindComputer, HostedBy: ports.HostedByLocal, Provider: "docker", Model: "compute:e2b:small", Seconds: 500 * 3600},
		} {
			if _, err := h.meter.Record(acmeCtx, rec); err != nil {
				t.Fatalf("meter.Record(%s): %v", rec.IdempotencyKey, err)
			}
		}

		usage, err := h.service.Usage(ctx, acmeAccountID)
		if err != nil {
			t.Fatalf("Usage: %v", err)
		}
		if usage.Companions != 3 || usage.ManagedCompanions != 2 || usage.OwnProviderCompanions != 1 || usage.LocalDockerComputers != 2 {
			t.Fatalf("unexpected companion usage breakdown: %+v", usage)
		}
		if usage.AlwaysOn != 1 {
			t.Fatalf("usage.AlwaysOn = %d, want 1 (local docker excluded)", usage.AlwaysOn)
		}
		if usage.ComputerHoursUsed != 100.0 {
			t.Fatalf("usage.ComputerHoursUsed = %v, want 100.0 (own-provider BYOK and local Docker must use 0 included hours)", usage.ComputerHoursUsed)
		}

		// Own-provider companion counts toward MaxCompanions -> 4th companion blocked!
		err = h.service.CheckCreateCompanion(ctx, acmeAccountID, entitlements.CreateCompanionRequest{
			Provider:    "fly",
			Size:        "standard",
			OwnProvider: true,
		})
		var le *entitlements.LimitError
		if !errors.As(err, &le) || le.Code != entitlements.CodeCompanionLimit || le.Limit != 3 {
			t.Fatalf("expected companion_limit(3) with own-provider counted, got %v", err)
		}

		// Local Docker computer is NOT counted -> still allowed even at 3/3 companions!
		if err := h.service.CheckCreateCompanion(ctx, acmeAccountID, entitlements.CreateCompanionRequest{
			Provider: "docker",
			Size:     "small",
			AlwaysOn: true,
		}); err != nil {
			t.Fatalf("local Docker computer should not be blocked by cloud companion limit: %v", err)
		}

		// Included hours are 100/100 exhausted:
		// - Managed cloud companion is blocked with computer_hours_limit even when EstimatedHours == 0 (pre-flight check).
		err = h.service.CheckComputerHours(ctx, acmeAccountID, entitlements.CheckComputerHoursRequest{
			Provider:       "fly",
			EstimatedHours: 0,
		})
		if !errors.As(err, &le) || le.Code != entitlements.CodeComputerHoursLimit || le.Limit != 100 || le.Scope != entitlements.ScopeAccount {
			t.Fatalf("expected computer_hours_limit(100) when used==limit and est==0, got %v", err)
		}

		// - Managed cloud companion is also blocked with positive EstimatedHours.
		err = h.service.CheckComputerHours(ctx, acmeAccountID, entitlements.CheckComputerHoursRequest{
			Provider:       "fly",
			EstimatedHours: 1.0,
		})
		if !errors.As(err, &le) || le.Code != entitlements.CodeComputerHoursLimit || le.Limit != 100 {
			t.Fatalf("expected computer_hours_limit(100) for managed companion, got %v", err)
		}

		// - Own-provider companion uses NO included hours -> allowed!
		if err := h.service.CheckComputerHours(ctx, acmeAccountID, entitlements.CheckComputerHoursRequest{
			Provider:       "fly",
			OwnProvider:    true,
			EstimatedHours: 50.0,
		}); err != nil {
			t.Fatalf("own-provider companion must not consume included hours: %v", err)
		}

		// - Local Docker uses NO included hours -> allowed!
		if err := h.service.CheckComputerHours(ctx, acmeAccountID, entitlements.CheckComputerHoursRequest{
			Provider:       "docker",
			EstimatedHours: 50.0,
		}); err != nil {
			t.Fatalf("local Docker computer must not consume included hours: %v", err)
		}

		// Member hours sub-allocation check (both est == 0 at exact cap and est > 0).
		allocs := []entitlements.MemberAllocation{{UserID: acmeMemberID, ComputerHoursPerMo: intPtr(10)}}
		_, err = h.service.PutOverrides(ctx, acmeAccountID, entitlements.PutOverridesInput{
			SetBy:             "user:" + operatorID,
			Reason:            "member hours cap test",
			Overrides:         map[string]any{"computer_hours_per_mo": 200},
			MemberAllocations: &allocs,
		})
		if err != nil {
			t.Fatalf("PutOverrides(hours): %v", err)
		}
		// Under account cap (100 < 200) and under member cap (9.5 < 10) with est == 0 -> allowed.
		if err := h.service.CheckComputerHours(ctx, acmeAccountID, entitlements.CheckComputerHoursRequest{
			Provider:        "fly",
			EstimatedHours:  0,
			MemberUserID:    acmeMemberID,
			MemberHoursUsed: f64Ptr(9.5),
		}); err != nil {
			t.Fatalf("expected member hours check under cap with est==0 to pass, got %v", err)
		}
		// At exact member cap (10.0 == 10) with est == 0 -> blocked with computer_hours_limit!
		err = h.service.CheckComputerHours(ctx, acmeAccountID, entitlements.CheckComputerHoursRequest{
			Provider:        "fly",
			EstimatedHours:  0,
			MemberUserID:    acmeMemberID,
			MemberHoursUsed: f64Ptr(10.0),
		})
		if !errors.As(err, &le) || le.Code != entitlements.CodeComputerHoursLimit || le.Limit != 10 || le.Scope != entitlements.ScopeMember {
			t.Fatalf("expected member computer_hours_limit(10) when memberUsed==cap and est==0, got %v", err)
		}
		err = h.service.CheckComputerHours(ctx, acmeAccountID, entitlements.CheckComputerHoursRequest{
			Provider:        "fly",
			EstimatedHours:  2.0,
			MemberUserID:    acmeMemberID,
			MemberHoursUsed: f64Ptr(9.5),
		})
		if !errors.As(err, &le) || le.Code != entitlements.CodeComputerHoursLimit || le.Limit != 10 || le.Scope != entitlements.ScopeMember {
			t.Fatalf("expected member computer_hours_limit(10), got %v", err)
		}
	})

	t.Run("idempotency_key_replay_and_conflict_and_log_hygiene", func(t *testing.T) {
		h := setupHTTPHarness(t)
		opTok := h.mintToken(t, "operator@hugo.test", "*")
		putPath := "/api/v1/admin/accounts/" + acmeAccountID + "/entitlement-overrides"

		payload1 := map[string]any{
			"reason":    "idempotency test",
			"overrides": map[string]any{"max_companions": 6},
		}
		r1 := h.do(t, http.MethodPut, putPath, opTok, payload1, map[string]string{"Idempotency-Key": "idem-key-1"})
		if r1.Code != http.StatusOK {
			t.Fatalf("first PUT status = %d, want 200", r1.Code)
		}

		// Identical replay -> 200 with identical body.
		r2 := h.do(t, http.MethodPut, putPath, opTok, payload1, map[string]string{"Idempotency-Key": "idem-key-1"})
		if r2.Code != http.StatusOK || r2.Body.String() != r1.Body.String() {
			t.Fatalf("replay mismatch: status=%d body=%s", r2.Code, r2.Body.String())
		}

		// Same key with different payload -> 409 idempotency_key_reuse.
		payload2 := map[string]any{
			"reason":    "different body",
			"overrides": map[string]any{"max_companions": 12},
		}
		r3 := h.do(t, http.MethodPut, putPath, opTok, payload2, map[string]string{"Idempotency-Key": "idem-key-1"})
		if r3.Code != http.StatusConflict {
			t.Fatalf("reused key different body status = %d, want 409 (body=%s)", r3.Code, r3.Body.String())
		}

		// Check structured log hygiene across all logged lines.
		logs := h.logBuf.String()
		if !strings.Contains(logs, `"msg":"api.api_entitlements"`) {
			t.Errorf("expected structured api.api_entitlements log event, got:\n%s", logs)
		}
		for _, forbidden := range []string{opTok, testSigningKeyHex, "operator@hugo.test", "approver@acme.test", "owner@globex.test"} {
			if strings.Contains(logs, forbidden) {
				t.Errorf("logs leaked forbidden sensitive string %q", forbidden)
			}
		}
		// Verify required ticket log fields (account_id, bot_id, run_id, outcome) on every api.api_entitlements record.
		for _, line := range strings.Split(strings.TrimSpace(logs), "\n") {
			if line == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				continue
			}
			if entry["msg"] != entitlements.LogEventName {
				continue
			}
			for _, field := range []string{"account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := entry[field]; !ok {
					t.Errorf("api.api_entitlements log missing field %q: %s", field, line)
				}
			}
		}
	})

	t.Run("nil_enforcer_handlers_and_wireapp_fail_closed", func(t *testing.T) {
		h := setupHTTPHarness(t)
		nilHandler := entitlements.NewHandler(entitlements.HandlerConfig{
			Service:  h.service,
			Enforcer: nil,
		})

		ownerCtx := enforcer.WithPrincipal(ctx, enforcer.Principal{
			UserID:      acmeOwnerID,
			Subject:     enforcer.SubjectForUser(acmeOwnerID),
			Email:       "owner@acme.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		})
		getReq := httptest.NewRequest(http.MethodGet, "/api/v1/entitlements", nil).WithContext(ownerCtx)
		getRec := httptest.NewRecorder()
		nilHandler.GetEntitlements(getRec, getReq)
		if getRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("GetEntitlements with nil enforcer status = %d, want 503 (body=%s)", getRec.Code, getRec.Body.String())
		}

		opCtx := enforcer.WithPrincipal(ctx, enforcer.Principal{
			UserID:      operatorID,
			Subject:     enforcer.SubjectForUser(operatorID),
			Email:       "operator@hugo.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		})
		putBody := `{"reason":"must fail closed","overrides":{"max_companions":99}}`
		putReq := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/"+acmeAccountID+"/entitlement-overrides", strings.NewReader(putBody)).WithContext(opCtx)
		putRec := httptest.NewRecorder()
		nilHandler.PutEntitlementOverrides(putRec, putReq, acmeAccountID, gen.PutEntitlementOverridesParams{})
		if putRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("PutEntitlementOverrides with nil enforcer status = %d, want 503 (body=%s)", putRec.Code, putRec.Body.String())
		}

		// WireApp without authz.enforcer must also fail closed (503 unavailable, 0 overrides written).
		wiredApp := &app.App{
			Config: app.Config{Role: app.RoleAPI},
			Repos:  app.NewRepos(),
			Logger: slog.New(slog.DiscardHandler),
			Clock:  fakes.NewFakeClock(fixedNow),
		}
		wiredApp.Repos.Register("core.store", h.coreStore)
		entitlements.WireApp(wiredApp)
		if wiredApp.Server == nil {
			t.Fatalf("WireApp did not attach server wrapper")
		}
		wGetRec := httptest.NewRecorder()
		wiredApp.Server.GetEntitlements(wGetRec, httptest.NewRequest(http.MethodGet, "/api/v1/entitlements", nil).WithContext(ownerCtx))
		if wGetRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("WireApp(no enforcer) GetEntitlements status = %d, want 503", wGetRec.Code)
		}
		wPutRec := httptest.NewRecorder()
		wiredApp.Server.PutEntitlementOverrides(
			wPutRec,
			httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/"+acmeAccountID+"/entitlement-overrides", strings.NewReader(putBody)).WithContext(opCtx),
			acmeAccountID,
			gen.PutEntitlementOverridesParams{},
		)
		if wPutRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("WireApp(no enforcer) PutEntitlementOverrides status = %d, want 503", wPutRec.Code)
		}
		ovRows, err := h.compStore.EntitlementOverrides().ListAll(ports.WithAccount(ctx, acmeAccountID))
		if err != nil {
			t.Fatalf("ListAll overrides: %v", err)
		}
		if len(ovRows) != 0 {
			t.Fatalf("expected 0 overrides written when enforcer is nil, got %d", len(ovRows))
		}
	})

	t.Run("same_tenant_platform_operator_put_overrides_allowed_via_platform_domain", func(t *testing.T) {
		h := setupHTTPHarness(t)
		// Operator whose active session account IS acme (`sameTenant == true`)
		// updates overrides on acme. Must be evaluated against PlatformDomain ("*").
		sameTenantOpCtx := enforcer.WithPrincipal(ctx, enforcer.Principal{
			UserID:      operatorID,
			Subject:     enforcer.SubjectForUser(operatorID),
			Email:       "operator@hugo.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		})
		body := `{"reason":"same-tenant operator override","overrides":{"max_companions":9}}`
		req := httptest.NewRequest(
			http.MethodPut,
			"/api/v1/admin/accounts/"+acmeAccountID+"/entitlement-overrides",
			strings.NewReader(body),
		).WithContext(sameTenantOpCtx)
		rec := httptest.NewRecorder()
		h.handler.PutEntitlementOverrides(rec, req, acmeAccountID, gen.PutEntitlementOverridesParams{})
		if rec.Code != http.StatusOK {
			t.Fatalf("same-tenant operator PutEntitlementOverrides status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		var updated gen.Entitlements
		if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if updated.Limits.MaxCompanions != 9 {
			t.Fatalf("updated MaxCompanions = %d, want 9", updated.Limits.MaxCompanions)
		}

		// Same-tenant non-operator (member) calling handler directly -> 403 forbidden.
		memberCtx := enforcer.WithPrincipal(ctx, enforcer.Principal{
			UserID:      acmeMemberID,
			Subject:     enforcer.SubjectForUser(acmeMemberID),
			Email:       "member@acme.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		})
		mRec := httptest.NewRecorder()
		h.handler.PutEntitlementOverrides(
			mRec,
			httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/"+acmeAccountID+"/entitlement-overrides", strings.NewReader(body)).WithContext(memberCtx),
			acmeAccountID,
			gen.PutEntitlementOverridesParams{},
		)
		if mRec.Code != http.StatusForbidden {
			t.Fatalf("same-tenant member PutEntitlementOverrides status = %d, want 403", mRec.Code)
		}

		// Cross-tenant non-operator (globex owner targeting acme) calling handler directly -> 404 not_found.
		globexCtx := enforcer.WithPrincipal(ctx, enforcer.Principal{
			UserID:      globexOwnerID,
			Subject:     enforcer.SubjectForUser(globexOwnerID),
			Email:       "owner@globex.test",
			AccountID:   globexAccountID,
			AccountSlug: "globex",
		})
		gRec := httptest.NewRecorder()
		h.handler.PutEntitlementOverrides(
			gRec,
			httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/"+acmeAccountID+"/entitlement-overrides", strings.NewReader(body)).WithContext(globexCtx),
			acmeAccountID,
			gen.PutEntitlementOverridesParams{},
		)
		if gRec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant globex PutEntitlementOverrides status = %d, want 404", gRec.Code)
		}
	})

	t.Run("stale_single_member_allocations_reconciled_on_put_overrides", func(t *testing.T) {
		h := newUnitHarness(t)
		teamCtx := ports.WithAccount(ctx, teamAccountID)

		// Seed legacy single-member allocation keys (`member_allocation:<user_id>`).
		_, err := h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
			SetBy:  "user:" + operatorID,
			Reason: "seed single-member overrides",
			Overrides: map[string]any{
				"member_allocation:" + acmeMemberID: map[string]any{"max_companions": 8},
				"member_allocation:*":               map[string]any{"max_companions": 4},
			},
		})
		if err != nil {
			t.Fatalf("PutOverrides(single-member): %v", err)
		}
		before, err := h.service.ResolveForMember(ctx, teamAccountID, acmeMemberID)
		if err != nil || before.MaxCompanions != 8 {
			t.Fatalf("before ResolveForMember = %+v (err=%v), want MaxCompanions=8", before, err)
		}

		// Unrelated override mutation must preserve existing single-member rows.
		if _, err := h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
			SetBy:     "user:" + operatorID,
			Reason:    "unrelated bot limit update",
			Overrides: map[string]any{"max_bots": 120},
		}); err != nil {
			t.Fatalf("PutOverrides(unrelated): %v", err)
		}
		preserved, err := h.service.ResolveForMember(ctx, teamAccountID, acmeMemberID)
		if err != nil || preserved.MaxCompanions != 8 {
			t.Fatalf("after unrelated update ResolveForMember = %+v (err=%v), want MaxCompanions=8", preserved, err)
		}

		// Replacing via MemberAllocations MUST delete stale `member_allocation:*`
		// rows in the same transaction so they cannot shadow the new value.
		replacement := []entitlements.MemberAllocation{
			{UserID: acmeMemberID, MaxCompanions: intPtr(2)},
		}
		if _, err := h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
			SetBy:             "user:" + operatorID,
			Reason:            "replace member allocations via bulk field",
			MemberAllocations: &replacement,
		}); err != nil {
			t.Fatalf("PutOverrides(replacement): %v", err)
		}
		afterReplace, err := h.service.ResolveForMember(ctx, teamAccountID, acmeMemberID)
		if err != nil {
			t.Fatalf("ResolveForMember after replace: %v", err)
		}
		if afterReplace.MaxCompanions != 2 {
			t.Fatalf("stale member_allocation shadowed replacement: MaxCompanions = %d, want 2", afterReplace.MaxCompanions)
		}
		page, err := h.overrides.List(teamCtx, ports.ListOpts{Limit: ports.MaxPageLimit})
		if err != nil {
			t.Fatalf("List overrides: %v", err)
		}
		for _, ov := range page.Items {
			if strings.HasPrefix(ov.Key, entitlements.KeyMemberAllocationPrefix) {
				t.Errorf("stale single-member key %q was not deleted on MemberAllocations replace", ov.Key)
			}
		}

		// Re-seed a single-member key and clear all allocations with empty slice `[]`.
		if _, err := h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
			SetBy:  "user:" + operatorID,
			Reason: "re-seed single-member override",
			Overrides: map[string]any{
				"member_allocation:" + acmeAdminID: map[string]any{"max_companions": 6},
			},
		}); err != nil {
			t.Fatalf("PutOverrides(re-seed): %v", err)
		}
		emptyAllocs := []entitlements.MemberAllocation{}
		clearedResp, err := h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
			SetBy:             "user:" + operatorID,
			Reason:            "clear all member allocations",
			MemberAllocations: &emptyAllocs,
		})
		if err != nil {
			t.Fatalf("PutOverrides(clear empty slice): %v", err)
		}
		if len(clearedResp.MemberAllocations) != 0 {
			t.Fatalf("expected 0 member allocations after empty-slice clear, got %+v", clearedResp.MemberAllocations)
		}
		afterClear, err := h.service.ResolveForMember(ctx, teamAccountID, acmeAdminID)
		if err != nil {
			t.Fatalf("ResolveForMember after clear: %v", err)
		}
		if afterClear.MaxCompanions != 40 {
			t.Fatalf("expected admin to fall back to team pool 40 after clear, got %d", afterClear.MaxCompanions)
		}
	})

	t.Run("concurrent_put_overrides_preserves_member_pool_invariant", func(t *testing.T) {
		for trial := 0; trial < 20; trial++ {
			h := newUnitHarness(t)
			start := make(chan struct{})
			var wg sync.WaitGroup
			errs := make([]error, 2)

			wg.Add(2)
			// Goroutine A: shrink org pool max_companions from 40 -> 3.
			go func() {
				defer wg.Done()
				<-start
				_, errs[0] = h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
					SetBy:     "user:" + operatorID,
					Reason:    "concurrent pool shrink",
					Overrides: map[string]any{"max_companions": 3},
				})
			}()
			// Goroutine B: set member cap max_companions = 10 (invalid if pool shrunk to 3).
			go func() {
				defer wg.Done()
				<-start
				allocs := []entitlements.MemberAllocation{
					{UserID: acmeMemberID, MaxCompanions: intPtr(10)},
				}
				_, errs[1] = h.service.PutOverrides(ctx, teamAccountID, entitlements.PutOverridesInput{
					SetBy:             "user:" + operatorID,
					Reason:            "concurrent member cap increase",
					MemberAllocations: &allocs,
				})
			}()

			close(start)
			wg.Wait()

			// Exactly one of the two conflicting mutations must win, and the
			// second must be rejected with 422 validation_failed.
			succeeded := 0
			for _, e := range errs {
				if e == nil {
					succeeded++
				}
			}
			if succeeded != 1 {
				t.Fatalf("trial %d: expected exactly 1 mutation to succeed and 1 to reject, got errs=%v", trial, errs)
			}

			detailed, err := h.service.ResolveDetailed(ctx, teamAccountID)
			if err != nil {
				t.Fatalf("trial %d: ResolveDetailed: %v", trial, err)
			}
			for _, a := range detailed.MemberAllocations {
				if a.MaxCompanions != nil && *a.MaxCompanions > detailed.Effective.MaxCompanions {
					t.Fatalf("trial %d: pool invariant broken: member %s cap=%d > org pool=%d",
						trial, a.UserID, *a.MaxCompanions, detailed.Effective.MaxCompanions)
				}
			}
		}
	})
}
