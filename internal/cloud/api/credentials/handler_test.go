package credentials_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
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
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/api/credentials"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeMember2ID  = "01J00000000000000000000007"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	acmeOperatorID = "01J00000000000000000000006"
	globexOwnerID  = "01J00000000000000000000009"

	acmeAtlasBotID = "01J000000000000000000000B1"
	acmeScoutBotID = "01J000000000000000000000B2"
	globexBotID    = "01J000000000000000000000B9"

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

type allowAllPolicy struct{}

func (allowAllPolicy) Decide(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, RuleID: "test-allow"}, nil
}

type recordedEvent struct {
	Envelope gen.EventEnvelope
	Event    gen.HugoEvent
	Raw      []byte
}

type vaultTestHarness struct {
	t              *testing.T
	dbPath         string
	coreStore      *corestore.Store
	capStore       *capabilities.Store
	approvalsStore *approvals.Store
	enforcer       *enforcer.Enforcer
	vaultSvc       *vault.Service
	keyRing        *vault.LocalKeyRing
	auditSink      *vault.MemoryAuditSink
	refusalAuditor *enforcer.MemoryAuditRecorder
	bus            *corefakes.MemoryBus
	clock          *corefakes.FakeClock
	idemRepo       *corefakes.MemoryRepo[httpx.IdempotencyRecord]
	router         chi.Router
	specRouter     routers.Router
	logBuf         *syncBuffer
	logger         *slog.Logger

	mu     sync.Mutex
	events []recordedEvent
}

func newVaultTestHarness(t *testing.T) *vaultTestHarness {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "credentials_api_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })

	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if err := capabilities.MigrateSQLite(ctx, cStore.SQLDB()); err != nil {
		t.Fatalf("capabilities.MigrateSQLite: %v", err)
	}

	capStore, err := capabilities.NewFromGORM(cStore.DB(), capabilities.DialectSQLite,
		capabilities.WithClock(clk),
		capabilities.WithLogger(logger),
	)
	if err != nil {
		t.Fatalf("capabilities.NewFromGORM: %v", err)
	}

	appStore, err := approvals.OpenGORM(cStore.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	seedAccountsUsersAndBots(t, ctx, cStore)

	if _, err := authzload.NewLoader(cStore, logger).LoadDefault(ctx); err != nil {
		t.Fatalf("authzload.LoadDefault: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     cStore.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Bind Casbin role grants for every Acme & Globex test persona.
	roleGrants := []struct {
		userID string
		role   string
		acctID string
	}{
		{acmeOwnerID, "owner", acmeAccountID},
		{acmeAdminID, "admin", acmeAccountID},
		{acmeMemberID, "member", acmeAccountID},
		{acmeMember2ID, "member", acmeAccountID},
		{acmeViewerID, "viewer", acmeAccountID},
		{acmeApproverID, "approver", acmeAccountID},
		{acmeOperatorID, "operator", acmeAccountID},
		{globexOwnerID, "owner", globexAccountID},
	}
	for _, g := range roleGrants {
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(g.userID), "role:"+g.role, enforcer.DomainForAccount(g.acctID)); err != nil {
			t.Fatalf("AddGroupingPolicy(%s, %s): %v", g.userID, g.role, err)
		}
	}

	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("kek-v1", map[string][]byte{"kek-v1": keyBytes})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	t.Cleanup(func() { ring.Close() })

	cipher, err := vault.NewEnvelopeCipher(ring)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	auditSink := vault.NewMemoryAuditSink()
	scrubber := vault.NewScrubber()
	vaultSvc, err := vault.NewService(
		capStore.Credentials(),
		cipher,
		vault.WithTx(capStore),
		vault.WithAuditSink(auditSink),
		vault.WithPolicy(allowAllPolicy{}),
		vault.WithScrubber(scrubber),
		vault.WithClock(clk),
		vault.WithLogger(logger),
	)
	if err != nil {
		t.Fatalf("vault.NewService: %v", err)
	}

	bus := corefakes.NewMemoryBus(clk)
	idemRepo := corefakes.NewMemoryRepo(
		httpx.IdempotencyRecordID,
		corefakes.WithClone(httpx.CloneIdempotencyRecord),
	)
	refusalAuditor := &enforcer.MemoryAuditRecorder{}

	jwtAuthn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      cStore,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	spec := loadBundledOpenAPISpec(t)
	specRouter, err := legacy.NewRouter(spec)
	if err != nil {
		t.Fatalf("legacy.NewRouter: %v", err)
	}

	authzMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: jwtAuthn,
		Spec:          spec,
		AccountLookup: &accountLookupAdapter{accounts: cStore.Accounts()},
		Auditor:       refusalAuditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	credHandler := credentials.NewHandler(credentials.Config{
		Vault:             vaultSvc,
		MetadataUpdater:   credentials.NewRepoMetadataUpdater(capStore.Credentials(), capStore.DB()),
		CredentialDeleter: capStore.Credentials(),
		Enforcer:          enf,
		AuditSink:         auditSink,
		RefusalAuditor:    refusalAuditor,
		Events:            credentials.NewBusEventPublisher(bus, clk),
		IdempotencyRepo:   idemRepo,
		Tx:                capStore,
		Clock:             clk,
		Logger:            logger,
	})

	meSrv := enforcer.WrapServer(gen.Unimplemented{}, enforcer.NewMeHandler(enf, logger))
	srv := credentials.WrapServer(meSrv, credHandler)

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RequestID)
	gen.MountPlanned(r, srv,
		gen.WithPlannedSpec(spec),
		gen.WithPlannedMiddlewares(authzMW.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)

	h := &vaultTestHarness{
		t:              t,
		dbPath:         dbPath,
		coreStore:      cStore,
		capStore:       capStore,
		approvalsStore: appStore,
		enforcer:       enf,
		vaultSvc:       vaultSvc,
		keyRing:        ring,
		auditSink:      auditSink,
		refusalAuditor: refusalAuditor,
		bus:            bus,
		clock:          clk,
		idemRepo:       idemRepo,
		router:         r,
		specRouter:     specRouter,
		logBuf:         logBuf,
		logger:         logger,
	}

	// Subscribe to Acme & Globex event topics to assert emitted credential events.
	subCtx, cancelSub := context.WithCancel(ctx)
	t.Cleanup(cancelSub)
	var subWG sync.WaitGroup
	t.Cleanup(subWG.Wait)
	for _, acctID := range []string{acmeAccountID, globexAccountID} {
		sub, subErr := bus.Subscribe(subCtx, "events."+acctID)
		if subErr != nil {
			t.Fatalf("bus.Subscribe(%s): %v", acctID, subErr)
		}
		t.Cleanup(func() { _ = sub.Unsubscribe() })
		subWG.Add(1)
		go func(s ports.Subscription) {
			defer subWG.Done()
			for msg := range s.Messages() {
				env, ev, decErr := gen.DecodeEventEnvelope(msg.Payload)
				if decErr != nil {
					continue
				}
				h.mu.Lock()
				h.events = append(h.events, recordedEvent{
					Envelope: env,
					Event:    ev,
					Raw:      append([]byte(nil), msg.Payload...),
				})
				h.mu.Unlock()
			}
		}(sub)
	}

	return h
}

type accountLookupAdapter struct {
	accounts *corestore.AccountRepo
}

func (a *accountLookupAdapter) ResolveAccountID(ctx context.Context, raw string) (string, string, bool) {
	acct, err := a.accounts.Get(ctx, raw)
	if err == nil {
		return acct.ID, acct.Slug, true
	}
	if errors.Is(err, ports.ErrNotFound) {
		acct, err = a.accounts.GetBySlug(ctx, raw)
		if err == nil {
			return acct.ID, acct.Slug, true
		}
	}
	return "", "", false
}

func strPtr(s string) *string { return &s }

func seedAccountsUsersAndBots(t *testing.T, ctx context.Context, store *corestore.Store) {
	t.Helper()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if err := store.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now}); err != nil {
		t.Fatalf("seed acme account: %v", err)
	}
	if err := store.Accounts().Put(ctx, corestore.Account{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now}); err != nil {
		t.Fatalf("seed globex account: %v", err)
	}

	users := []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: strPtr("Owner Acme"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeAdminID, Email: "admin@acme.test", DisplayName: strPtr("Admin Acme"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeMemberID, Email: "member@acme.test", DisplayName: strPtr("Member Acme"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeMember2ID, Email: "member2@acme.test", DisplayName: strPtr("Member Two Acme"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeViewerID, Email: "viewer@acme.test", DisplayName: strPtr("Viewer Acme"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeApproverID, Email: "approver@acme.test", DisplayName: strPtr("Approver Acme"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeOperatorID, Email: "operator@acme.test", DisplayName: strPtr("Operator Acme"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: strPtr("Owner Globex"), AuthType: "sso", Status: "active", CreatedAt: now},
	}
	for _, u := range users {
		if err := store.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	nowStr := now.Format(time.RFC3339)
	for _, b := range []struct{ id, acct, name string }{
		{acmeAtlasBotID, acmeAccountID, "atlas"},
		{acmeScoutBotID, acmeAccountID, "scout"},
		{globexBotID, globexAccountID, "globex-bot"},
	} {
		if _, err := store.SQLDB().ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'ops', '{}', 'cloud', 'ask', 1, 1, ?)`,
			b.id, b.acct, b.name, nowStr,
		); err != nil {
			t.Fatalf("seed bot %s: %v", b.name, err)
		}
	}
}

func (h *vaultTestHarness) mintToken(email, accountID string) string {
	h.t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountID,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		Now:        h.clock.Now,
		TTL:        time.Hour,
	})
	if err != nil {
		h.t.Fatalf("dev.MintToken(%s): %v", email, err)
	}
	return tok
}

func (h *vaultTestHarness) doRequest(method, target, token string, body any, extraHeaders map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	var bodyReader io.Reader
	var rawBody []byte
	if body != nil {
		switch v := body.(type) {
		case string:
			rawBody = []byte(v)
		case []byte:
			rawBody = v
		default:
			var err error
			rawBody, err = json.Marshal(body)
			if err != nil {
				h.t.Fatalf("marshal request body: %v", err)
			}
		}
		bodyReader = bytes.NewReader(rawBody)
	}

	req := httptest.NewRequest(method, target, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *vaultTestHarness) validateOpenAPIResponse(method, target string, bodyBytes []byte, rec *httptest.ResponseRecorder) {
	h.t.Helper()
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+target, bytes.NewReader(bodyBytes))
	if len(bodyBytes) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	route, pathParams, err := h.specRouter.FindRoute(req)
	if err != nil {
		h.t.Fatalf("FindRoute(%s %s): %v", method, target, err)
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
		},
		Status: rec.Code,
		Header: rec.Header().Clone(),
	}
	respInput.SetBodyBytes(rec.Body.Bytes())
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		h.t.Fatalf("OpenAPI response validation failed for %s %s (%d): %v\nbody: %s",
			method, target, rec.Code, err, rec.Body.String())
	}
}

func (h *vaultTestHarness) recordedEvents() []recordedEvent {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]recordedEvent, len(h.events))
	copy(out, h.events)
	return out
}

func (h *vaultTestHarness) waitForEvent(eventType, credID string) []recordedEvent {
	h.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		evs := h.recordedEvents()
		for _, ev := range evs {
			if ev.Envelope.Type == eventType && strings.Contains(string(ev.Raw), credID) {
				return evs
			}
		}
		if time.Now().After(deadline) {
			return evs
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func loadBundledOpenAPISpec(t *testing.T) *openapi3.T {
	t.Helper()
	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	return doc
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found walking up from %s", dir)
		}
		dir = parent
	}
}

func assertNoSecretLeakage(t *testing.T, label string, payload string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if strings.Contains(payload, s) {
			t.Fatalf("SECRET LEAK in %s: found plaintext secret %q", label, s)
		}
	}
}

// AC-1: `owner@acme.test` creates and rotates a `login` credential with
// `site_patterns` and grants it to `atlas`; `GET /api/v1/credentials` and
// `GET /api/v1/credentials/{credentialId}` return metadata (`id`, `name`,
// `kind`, `site_patterns`, `username_hint`, `rotated_at`, etc.) with zero
// plaintext password bytes anywhere in responses or logs.
func TestAC1_MetadataOnlyCRUDRotateGrantsAndZeroSecretLeakage(t *testing.T) {
	h := newVaultTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")

	const (
		initialSecret = "SuperSecret-Initial-Pass-98765!"
		rotatedSecret = "SuperSecret-Rotated-Pass-54321!"
		totpSecret    = "JBSWY3DPEHPK3PXP-SECRET-SEED"
		smuggledLeak  = "SmuggledPatchSecret-DO-NOT-ECHO!"
	)

	// 1. Create account-scoped login credential.
	createBody := map[string]any{
		"name":          "acme-portal-login",
		"scope":         "account",
		"kind":          "login",
		"site_patterns": []string{"https://portal.acme.test"},
		"username_hint": "demo@acme.test",
		"allowed_tools": []string{"browser.type_secret"},
		"payload": map[string]string{
			"username":  "demo@acme.test",
			"password":  initialSecret,
			"totp_seed": totpSecret,
		},
	}
	createRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, createBody, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/credentials status = %d, want 201; body=%s", createRec.Code, createRec.Body.String())
	}
	if got := createRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if createRec.Header().Get("X-Hugo-Version") == "" || createRec.Header().Get("X-Hugo-Commit") == "" {
		t.Fatalf("expected X-Hugo-Version and X-Hugo-Commit headers on create response")
	}
	rawCreateReq, _ := json.Marshal(createBody)
	h.validateOpenAPIResponse(http.MethodPost, "/api/v1/credentials", rawCreateReq, createRec)

	var created gen.Credential
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created credential: %v", err)
	}
	if created.Name != "acme-portal-login" || created.Kind != gen.CredentialKind("login") || created.Scope != gen.CredentialScope("account") {
		t.Fatalf("unexpected created metadata: %+v", created)
	}
	if created.Version != 1 || created.KeyVersion != "kek-v1" || created.RotatedAt != nil {
		t.Fatalf("unexpected initial version/key/rotated_at: %+v", created)
	}
	if created.UsernameHint == nil || *created.UsernameHint != "demo@acme.test" {
		t.Fatalf("username_hint = %v, want demo@acme.test", created.UsernameHint)
	}

	// Capture encrypted DB row bytes to verify ciphertext/DEK are also never returned.
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	dbRow, err := h.capStore.Credentials().Get(acctCtx, created.Id)
	if err != nil {
		t.Fatalf("load raw db row: %v", err)
	}
	ctB64 := base64.StdEncoding.EncodeToString(dbRow.Ciphertext)
	dekB64 := base64.StdEncoding.EncodeToString(dbRow.DEKWrapped)

	// 2. Grant credential to atlas.
	grantBody := map[string]any{"allowed_bot_ids": []string{acmeAtlasBotID}}
	grantPath := "/api/v1/credentials/" + created.Id + "/grants"
	grantRec := h.doRequest(http.MethodPut, grantPath, ownerTok, grantBody, nil)
	if grantRec.Code != http.StatusOK {
		t.Fatalf("PUT grants status = %d, want 200; body=%s", grantRec.Code, grantRec.Body.String())
	}
	rawGrantReq, _ := json.Marshal(grantBody)
	h.validateOpenAPIResponse(http.MethodPut, grantPath, rawGrantReq, grantRec)

	var granted gen.Credential
	if err := json.Unmarshal(grantRec.Body.Bytes(), &granted); err != nil {
		t.Fatalf("unmarshal granted credential: %v", err)
	}
	if len(granted.AllowedBotIds) != 1 || granted.AllowedBotIds[0] != acmeAtlasBotID {
		t.Fatalf("allowed_bot_ids = %v, want [%s]", granted.AllowedBotIds, acmeAtlasBotID)
	}

	// 3. PATCH metadata-only update (without touching rotated_at or secret payload).
	patchBody := map[string]any{
		"expected_version": 1,
		"site_patterns":    []string{"https://portal.acme.test", "https://*.acme.test"},
		"username_hint":    "ops@acme.test",
	}
	itemPath := "/api/v1/credentials/" + created.Id
	patchRec := h.doRequest(http.MethodPatch, itemPath, ownerTok, patchBody, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH status = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
	}
	rawPatchReq, _ := json.Marshal(patchBody)
	h.validateOpenAPIResponse(http.MethodPatch, itemPath, rawPatchReq, patchRec)

	var patched gen.Credential
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("unmarshal patched credential: %v", err)
	}
	if patched.Version != 2 || patched.RotatedAt != nil {
		t.Fatalf("PATCH must bump version to 2 without setting rotated_at; got v=%d rotated_at=%v", patched.Version, patched.RotatedAt)
	}
	if len(patched.SitePatterns) != 2 || patched.UsernameHint == nil || *patched.UsernameHint != "ops@acme.test" {
		t.Fatalf("unexpected patched metadata: %+v", patched)
	}

	// Attempt to smuggle a secret payload via PATCH must be rejected without echoing the secret.
	smuggleRec := h.doRequest(http.MethodPatch, itemPath, ownerTok, map[string]any{
		"expected_version": 2,
		"payload":          map[string]string{"password": smuggledLeak},
	}, nil)
	if smuggleRec.Code != http.StatusBadRequest {
		t.Fatalf("PATCH with unknown payload field status = %d, want 400; body=%s", smuggleRec.Code, smuggleRec.Body.String())
	}
	assertNoSecretLeakage(t, "smuggle error response", smuggleRec.Body.String(), smuggledLeak)

	// 4. Rotate secret payload with optimistic version 2 -> version 3.
	h.clock.Advance(5 * time.Minute)
	rotateBody := map[string]any{
		"expected_version": 2,
		"payload": map[string]string{
			"username": "ops@acme.test",
			"password": rotatedSecret,
		},
	}
	rotatePath := itemPath + "/rotate"
	rotateRec := h.doRequest(http.MethodPost, rotatePath, ownerTok, rotateBody, nil)
	if rotateRec.Code != http.StatusOK {
		t.Fatalf("POST rotate status = %d, want 200; body=%s", rotateRec.Code, rotateRec.Body.String())
	}
	rawRotateReq, _ := json.Marshal(rotateBody)
	h.validateOpenAPIResponse(http.MethodPost, rotatePath, rawRotateReq, rotateRec)

	var rotated gen.Credential
	if err := json.Unmarshal(rotateRec.Body.Bytes(), &rotated); err != nil {
		t.Fatalf("unmarshal rotated credential: %v", err)
	}
	if rotated.Version != 3 || rotated.RotatedAt == nil {
		t.Fatalf("rotated version=%d rotated_at=%v, want version=3 and non-nil rotated_at", rotated.Version, rotated.RotatedAt)
	}

	// 5. Zero-downtime KEK rewrap without resending secret payload (version 3 -> 4, key_version kek-v2).
	key2 := make([]byte, 32)
	if _, err := rand.Read(key2); err != nil {
		t.Fatalf("rand.Read key2: %v", err)
	}
	if err := h.keyRing.AddKey("kek-v2", key2, true); err != nil {
		t.Fatalf("AddKey kek-v2: %v", err)
	}
	rewrapBody := map[string]any{"expected_version": 3}
	rewrapRec := h.doRequest(http.MethodPost, rotatePath, ownerTok, rewrapBody, nil)
	if rewrapRec.Code != http.StatusOK {
		t.Fatalf("POST rotate (rewrap) status = %d, want 200; body=%s", rewrapRec.Code, rewrapRec.Body.String())
	}
	var rewrapped gen.Credential
	if err := json.Unmarshal(rewrapRec.Body.Bytes(), &rewrapped); err != nil {
		t.Fatalf("unmarshal rewrapped: %v", err)
	}
	if rewrapped.Version != 4 || rewrapped.KeyVersion != "kek-v2" {
		t.Fatalf("rewrapped version=%d key_version=%q, want version=4 key_version=kek-v2", rewrapped.Version, rewrapped.KeyVersion)
	}

	// 6. GET list and GET detail return strictly metadata-only projections.
	listRec := h.doRequest(http.MethodGet, "/api/v1/credentials?scope=account&kind=login&name=acme-portal-login", ownerTok, nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET list status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
	}
	h.validateOpenAPIResponse(http.MethodGet, "/api/v1/credentials?scope=account&kind=login&name=acme-portal-login", nil, listRec)

	var listResp gen.CredentialList
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Id != created.Id || listResp.Items[0].RotatedAt == nil {
		t.Fatalf("unexpected list response: %+v", listResp)
	}

	getRec := h.doRequest(http.MethodGet, itemPath, ownerTok, nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET detail status = %d, want 200; body=%s", getRec.Code, getRec.Body.String())
	}
	h.validateOpenAPIResponse(http.MethodGet, itemPath, nil, getRec)

	// Confirm zero secret keys appear in raw JSON object keys.
	var rawObj map[string]any
	if err := json.Unmarshal(getRec.Body.Bytes(), &rawObj); err != nil {
		t.Fatalf("unmarshal raw detail: %v", err)
	}
	for _, forbiddenKey := range []string{"payload", "password", "secret", "ciphertext", "dek_wrapped", "totp_seed", "api_token", "header_bundle"} {
		if _, exists := rawObj[forbiddenKey]; exists {
			t.Fatalf("forbidden secret key %q present in GET response", forbiddenKey)
		}
	}

	// Confirm zero secret bytes anywhere in responses, logs, audit records, or events.
	allSecrets := []string{initialSecret, rotatedSecret, totpSecret, smuggledLeak, ctB64, dekB64}
	for name, body := range map[string]string{
		"create": createRec.Body.String(),
		"grants": grantRec.Body.String(),
		"patch":  patchRec.Body.String(),
		"rotate": rotateRec.Body.String(),
		"rewrap": rewrapRec.Body.String(),
		"list":   listRec.Body.String(),
		"get":    getRec.Body.String(),
		"logs":   h.logBuf.String(),
	} {
		assertNoSecretLeakage(t, name, body, allSecrets...)
	}
	for _, ev := range h.recordedEvents() {
		assertNoSecretLeakage(t, "event:"+ev.Envelope.Type, string(ev.Raw), allSecrets...)
	}

	// Confirm daemon-side ResolveForAction genuinely decrypts the rotated secret under kek-v2 for atlas.
	resolved, err := h.vaultSvc.ResolveForAction(acctCtx, ports.ResolveCredentialRequest{
		CredentialID: created.Id,
		BotID:        acmeAtlasBotID,
		Tool:         "browser.type_secret",
		Origin:       "https://portal.acme.test",
	})
	if err != nil {
		t.Fatalf("ResolveForAction after rotate+rewrap failed: %v", err)
	}
	if resolved.Payload["password"] != rotatedSecret {
		t.Fatalf("resolved password mismatch after rotation")
	}
}

// AC-2: Casbin RBAC allows `owner`/`admin`/`member` per policy matrix, denies
// `viewer`/`approver`/`operator` with 403, restricts account-scoped mutations
// to `credential:admin`, and returns 404 on cross-tenant credential IDs.
func TestAC2_CasbinRBACAccountScopeAdminAndCrossTenant404(t *testing.T) {
	h := newVaultTestHarness(t)

	ownerTok := h.mintToken("owner@acme.test", "acme")
	adminTok := h.mintToken("admin@acme.test", "acme")
	memberTok := h.mintToken("member@acme.test", "acme")
	member2Tok := h.mintToken("member2@acme.test", "acme")
	viewerTok := h.mintToken("viewer@acme.test", "acme")
	approverTok := h.mintToken("approver@acme.test", "acme")
	operatorTok := h.mintToken("operator@acme.test", "acme")
	globexTok := h.mintToken("owner@globex.test", "globex")

	// 1. Unauthenticated caller gets 401.
	unauthRec := h.doRequest(http.MethodGet, "/api/v1/credentials", "", nil, nil)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", unauthRec.Code)
	}

	// 2. Owner creates an account-scoped credential; Admin can read and rotate it.
	acctCredRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
		"name":          "acme-shared-billing-key",
		"scope":         "account",
		"kind":          "api_token",
		"site_patterns": []string{"https://api.stripe.test"},
		"payload":       map[string]string{"token": "tok-account-v1"},
	}, nil)
	if acctCredRec.Code != http.StatusCreated {
		t.Fatalf("owner create account cred status = %d, want 201; body=%s", acctCredRec.Code, acctCredRec.Body.String())
	}
	var acctCred gen.Credential
	_ = json.Unmarshal(acctCredRec.Body.Bytes(), &acctCred)

	if rec := h.doRequest(http.MethodGet, "/api/v1/credentials/"+acctCred.Id, adminTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("admin GET account cred status = %d, want 200", rec.Code)
	}
	if rec := h.doRequest(http.MethodPatch, "/api/v1/credentials/"+acctCred.Id, adminTok, map[string]any{
		"expected_version": 1,
		"username_hint":    "billing-admin",
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("admin PATCH account cred status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// 3. Member is DENIED (403) on creating or mutating account-scoped credentials (`credential:admin`).
	if rec := h.doRequest(http.MethodPost, "/api/v1/credentials", memberTok, map[string]any{
		"name":    "member-tries-account-scope",
		"scope":   "account",
		"kind":    "api_token",
		"payload": map[string]string{"token": "tok-denied"},
	}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("member POST account-scoped cred status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"member_patch_account", http.MethodPatch, "/api/v1/credentials/" + acctCred.Id, map[string]any{"expected_version": 2, "username_hint": "nope"}},
		{"member_rotate_account", http.MethodPost, "/api/v1/credentials/" + acctCred.Id + "/rotate", map[string]any{"expected_version": 2, "payload": map[string]string{"token": "nope"}}},
		{"member_grants_account", http.MethodPut, "/api/v1/credentials/" + acctCred.Id + "/grants", map[string]any{"allowed_bot_ids": []string{acmeAtlasBotID}}},
		{"member_delete_account", http.MethodDelete, "/api/v1/credentials/" + acctCred.Id, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.doRequest(tc.method, tc.path, memberTok, tc.body, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s status = %d, want 403; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// 4. Member IS ALLOWED on their own user-scoped credential (create, get, patch, rotate, grants, delete).
	memberOwnRec := h.doRequest(http.MethodPost, "/api/v1/credentials", memberTok, map[string]any{
		"name":          "member-personal-login",
		"scope":         "user",
		"kind":          "login",
		"site_patterns": []string{"https://app.acme.test"},
		"payload":       map[string]string{"username": "member", "password": "member-own-password-1"},
	}, nil)
	if memberOwnRec.Code != http.StatusCreated {
		t.Fatalf("member create user-scoped cred status = %d, want 201; body=%s", memberOwnRec.Code, memberOwnRec.Body.String())
	}
	var memberCred gen.Credential
	_ = json.Unmarshal(memberOwnRec.Body.Bytes(), &memberCred)
	if memberCred.OwnerUserId == nil || *memberCred.OwnerUserId != acmeMemberID {
		t.Fatalf("member user-scoped cred owner_user_id = %v, want %s", memberCred.OwnerUserId, acmeMemberID)
	}

	// Another member (member2) cannot read, list, or mutate member1's user-scoped credential (403 / hidden from list).
	if rec := h.doRequest(http.MethodGet, "/api/v1/credentials/"+memberCred.Id, member2Tok, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("member2 GET member1 user cred status = %d, want 403", rec.Code)
	}
	if rec := h.doRequest(http.MethodDelete, "/api/v1/credentials/"+memberCred.Id, member2Tok, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("member2 DELETE member1 user cred status = %d, want 403", rec.Code)
	}
	listMember2Rec := h.doRequest(http.MethodGet, "/api/v1/credentials", member2Tok, nil, nil)
	if listMember2Rec.Code != http.StatusOK {
		t.Fatalf("member2 list status = %d, want 200", listMember2Rec.Code)
	}
	var member2List gen.CredentialList
	_ = json.Unmarshal(listMember2Rec.Body.Bytes(), &member2List)
	for _, item := range member2List.Items {
		if item.Id == memberCred.Id {
			t.Fatalf("member2 list leaked member1's private user-scoped credential %s", memberCred.Id)
		}
	}

	// Owner (credential:admin) CAN read member1's user-scoped credential.
	if rec := h.doRequest(http.MethodGet, "/api/v1/credentials/"+memberCred.Id, ownerTok, nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("owner GET member user cred status = %d, want 200", rec.Code)
	}

	// Member rotates, grants, and deletes their own user-scoped credential cleanly.
	if rec := h.doRequest(http.MethodPost, "/api/v1/credentials/"+memberCred.Id+"/rotate", memberTok, map[string]any{
		"expected_version": 1,
		"payload":          map[string]string{"username": "member", "password": "member-own-password-2"},
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("member rotate own cred status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec := h.doRequest(http.MethodPut, "/api/v1/credentials/"+memberCred.Id+"/grants", memberTok, map[string]any{
		"allowed_bot_ids": []string{acmeAtlasBotID},
	}, nil); rec.Code != http.StatusOK {
		t.Fatalf("member put grants own cred status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec := h.doRequest(http.MethodDelete, "/api/v1/credentials/"+memberCred.Id, memberTok, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("member delete own cred status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}

	// 5. viewer, approver, and operator are DENIED (403) across ALL 7 operations.
	for _, persona := range []struct {
		name  string
		email string
		token string
	}{
		{"viewer", "viewer@acme.test", viewerTok},
		{"approver", "approver@acme.test", approverTok},
		{"operator", "operator@acme.test", operatorTok},
	} {
		ops := []struct {
			op     string
			method string
			path   string
			body   any
		}{
			{"list", http.MethodGet, "/api/v1/credentials", nil},
			{"create", http.MethodPost, "/api/v1/credentials", map[string]any{"name": "denied-" + persona.name, "kind": "password", "payload": map[string]string{"password": "p"}}},
			{"get", http.MethodGet, "/api/v1/credentials/" + acctCred.Id, nil},
			{"patch", http.MethodPatch, "/api/v1/credentials/" + acctCred.Id, map[string]any{"expected_version": 2, "username_hint": "x"}},
			{"rotate", http.MethodPost, "/api/v1/credentials/" + acctCred.Id + "/rotate", map[string]any{"expected_version": 2, "payload": map[string]string{"token": "x"}}},
			{"grants", http.MethodPut, "/api/v1/credentials/" + acctCred.Id + "/grants", map[string]any{"allowed_bot_ids": []string{acmeAtlasBotID}}},
			{"delete", http.MethodDelete, "/api/v1/credentials/" + acctCred.Id, nil},
		}
		for _, op := range ops {
			t.Run(persona.name+"_"+op.op, func(t *testing.T) {
				rec := h.doRequest(op.method, op.path, persona.token, op.body, nil)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("%s %s status = %d, want 403; body=%s", persona.name, op.op, rec.Code, rec.Body.String())
				}
			})
		}
		// Auth refusal logs must never contain caller email.
		if strings.Contains(h.logBuf.String(), persona.email) {
			t.Fatalf("auth refusal log leaked caller email %q", persona.email)
		}
	}

	// 6. Cross-tenant isolation: Globex owner addressing Acme's credential ID gets 404 (not 403) and zero leakage.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"cross_tenant_get", http.MethodGet, "/api/v1/credentials/" + acctCred.Id, nil},
		{"cross_tenant_patch", http.MethodPatch, "/api/v1/credentials/" + acctCred.Id, map[string]any{"expected_version": 2, "username_hint": "x"}},
		{"cross_tenant_rotate", http.MethodPost, "/api/v1/credentials/" + acctCred.Id + "/rotate", map[string]any{"expected_version": 2, "payload": map[string]string{"token": "x"}}},
		{"cross_tenant_grants", http.MethodPut, "/api/v1/credentials/" + acctCred.Id + "/grants", map[string]any{"allowed_bot_ids": []string{globexBotID}}},
		{"cross_tenant_delete", http.MethodDelete, "/api/v1/credentials/" + acctCred.Id, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.doRequest(tc.method, tc.path, globexTok, tc.body, nil)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "acme-shared-billing-key") || strings.Contains(rec.Body.String(), "Acme") {
				t.Fatalf("%s leaked target tenant/credential name in 404 body: %s", tc.name, rec.Body.String())
			}
		})
	}

	// Cross-tenant X-Hugo-Account header targeting Acme also returns 404.
	headerCrossRec := h.doRequest(http.MethodGet, "/api/v1/credentials", globexTok, nil, map[string]string{
		enforcer.HeaderTargetAccount: acmeAccountID,
	})
	if headerCrossRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant X-Hugo-Account status = %d, want 404; body=%s", headerCrossRec.Code, headerCrossRec.Body.String())
	}
}

// AC-3: Stale optimistic version returns 409; invalid `site_patterns` or
// missing payload returns 422; `Idempotency-Key` replays identical retries and
// returns 409 on payload mismatch; audit-first fails closed with 503 without
// mutating vault state; rotation emits a metadata-only `credential.rotated` event.
func TestAC3_OptimisticVersionCASConflictValidationIdempotencyAuditFirstAndEvents(t *testing.T) {
	h := newVaultTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")

	// 1. Validation failures return 422 without echoing secrets.
	const badSecret = "NeverEchoValidationSecret-999!"
	invalidCreateCases := []struct {
		name string
		body map[string]any
	}{
		{"empty_name", map[string]any{"name": "   ", "kind": "login", "payload": map[string]string{"password": badSecret}}},
		{"invalid_kind", map[string]any{"name": "bad-kind", "kind": "ssh_key", "payload": map[string]string{"password": badSecret}}},
		{"invalid_scope", map[string]any{"name": "bad-scope", "scope": "global", "kind": "login", "payload": map[string]string{"password": badSecret}}},
		{"missing_payload", map[string]any{"name": "no-payload", "kind": "login"}},
		{"empty_payload", map[string]any{"name": "empty-payload", "kind": "login", "payload": map[string]string{}}},
		{"invalid_scheme_pattern", map[string]any{"name": "ftp-site", "kind": "login", "site_patterns": []string{"ftp://portal.acme.test"}, "payload": map[string]string{"password": badSecret}}},
		{"userinfo_pattern", map[string]any{"name": "userinfo-site", "kind": "login", "site_patterns": []string{"https://user:pass@portal.acme.test"}, "payload": map[string]string{"password": badSecret}}},
		{"query_pattern", map[string]any{"name": "query-site", "kind": "login", "site_patterns": []string{"https://portal.acme.test/login?q=1"}, "payload": map[string]string{"password": badSecret}}},
		{"bare_wildcard_pattern", map[string]any{"name": "wild-site", "kind": "login", "site_patterns": []string{"https://*"}, "payload": map[string]string{"password": badSecret}}},
		{"invalid_bot_ulid", map[string]any{"name": "bad-bot", "kind": "login", "allowed_bot_ids": []string{"not-a-ulid"}, "payload": map[string]string{"password": badSecret}}},
	}
	for _, tc := range invalidCreateCases {
		t.Run("create_422_"+tc.name, func(t *testing.T) {
			rec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, tc.body, nil)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s status = %d, want 422; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			assertNoSecretLeakage(t, "422 "+tc.name, rec.Body.String(), badSecret)
		})
	}

	// 2. Idempotency-Key: create once, replay identical retry (201, same ID), conflict on different body (409).
	createPayload := map[string]any{
		"name":            "acme-erp-login",
		"scope":           "account",
		"kind":            "login",
		"site_patterns":   []string{"https://erp.acme.test"},
		"allowed_bot_ids": []string{acmeAtlasBotID},
		"payload":         map[string]string{"username": "erp", "password": "erp-secret-v1"},
	}
	idemHeaders := map[string]string{httpx.HeaderIdempotencyKey: "cred-create-key-001"}
	firstRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, createPayload, idemHeaders)
	if firstRec.Code != http.StatusCreated {
		t.Fatalf("first idempotent POST status = %d, want 201; body=%s", firstRec.Code, firstRec.Body.String())
	}
	var firstCred gen.Credential
	_ = json.Unmarshal(firstRec.Body.Bytes(), &firstCred)

	replayRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, createPayload, idemHeaders)
	if replayRec.Code != http.StatusCreated {
		t.Fatalf("replayed idempotent POST status = %d, want 201; body=%s", replayRec.Code, replayRec.Body.String())
	}
	var replayedCred gen.Credential
	_ = json.Unmarshal(replayRec.Body.Bytes(), &replayedCred)
	if replayedCred.Id != firstCred.Id {
		t.Fatalf("idempotent replay returned different id %q != %q", replayedCred.Id, firstCred.Id)
	}

	conflictIdemRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
		"name":    "acme-erp-different",
		"scope":   "account",
		"kind":    "login",
		"payload": map[string]string{"password": "other"},
	}, idemHeaders)
	if conflictIdemRec.Code != http.StatusConflict {
		t.Fatalf("idempotency key reuse mismatch status = %d, want 409; body=%s", conflictIdemRec.Code, conflictIdemRec.Body.String())
	}

	// 3. Duplicate active credential name returns 409 conflict.
	dupRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
		"name":    "acme-erp-login",
		"scope":   "account",
		"kind":    "login",
		"payload": map[string]string{"password": "dup"},
	}, nil)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate name status = %d, want 409; body=%s", dupRec.Code, dupRec.Body.String())
	}

	// 4. Stale expected_version returns 409 on both PATCH and POST /rotate.
	itemPath := "/api/v1/credentials/" + firstCred.Id
	if rec := h.doRequest(http.MethodPatch, itemPath, ownerTok, map[string]any{
		"expected_version": 99,
		"username_hint":    "stale",
	}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("stale PATCH status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	if rec := h.doRequest(http.MethodPost, itemPath+"/rotate", ownerTok, map[string]any{
		"expected_version": 99,
		"payload":          map[string]string{"password": "stale-rotate"},
	}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("stale POST /rotate status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}

	// Invalid site_patterns on PATCH and POST /rotate returns 422.
	if rec := h.doRequest(http.MethodPatch, itemPath, ownerTok, map[string]any{
		"expected_version": 1,
		"site_patterns":    []string{"ftp://bad.example.com"},
	}, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid site_patterns PATCH status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
	if rec := h.doRequest(http.MethodPut, itemPath+"/grants", ownerTok, map[string]any{}, nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing allowed_bot_ids PUT /grants status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}

	// 5. Valid rotate bumps version and emits metadata-only `credential.rotated` event.
	rotRec := h.doRequest(http.MethodPost, itemPath+"/rotate", ownerTok, map[string]any{
		"expected_version": 1,
		"payload":          map[string]string{"username": "erp", "password": "erp-secret-v2-DO-NOT-LEAK"},
	}, nil)
	if rotRec.Code != http.StatusOK {
		t.Fatalf("rotate status = %d, want 200; body=%s", rotRec.Code, rotRec.Body.String())
	}

	var foundRotated *gen.CredentialRotatedEvent
	for _, ev := range h.waitForEvent(string(gen.EventTypeCredentialRotated), firstCred.Id) {
		assertNoSecretLeakage(t, "event "+ev.Envelope.Type, string(ev.Raw), "erp-secret-v2-DO-NOT-LEAK")
		if rotEv, ok := ev.Event.(*gen.CredentialRotatedEvent); ok && rotEv.CredentialID == firstCred.Id {
			foundRotated = rotEv
		}
	}
	if foundRotated == nil {
		t.Fatalf("expected credential.rotated event to be emitted for %s", firstCred.Id)
	}
	if foundRotated.Version != 2 || foundRotated.KeyVersion != "kek-v1" || foundRotated.Action != "rotate" || foundRotated.Name != "acme-erp-login" {
		t.Fatalf("unexpected credential.rotated payload: %+v", foundRotated)
	}

	// 6. Audit-first fail-closed: when audit sink fails, mutations return 503 and do NOT alter vault state.
	h.auditSink.SetError(errors.New("audit store unavailable"))
	defer h.auditSink.SetError(nil)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"audit_fail_create", http.MethodPost, "/api/v1/credentials", map[string]any{"name": "should-not-create", "scope": "account", "kind": "password", "payload": map[string]string{"password": "p"}}},
		{"audit_fail_patch", http.MethodPatch, itemPath, map[string]any{"expected_version": 2, "username_hint": "should-not-update"}},
		{"audit_fail_rotate", http.MethodPost, itemPath + "/rotate", map[string]any{"expected_version": 2, "payload": map[string]string{"password": "should-not-rotate"}}},
		{"audit_fail_grants", http.MethodPut, itemPath + "/grants", map[string]any{"allowed_bot_ids": []string{acmeScoutBotID}}},
		{"audit_fail_delete", http.MethodDelete, itemPath, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.doRequest(tc.method, tc.path, ownerTok, tc.body, nil)
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s status = %d, want 503; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Verify state is completely untouched after all 5 audit-failed mutations.
	h.auditSink.SetError(nil)
	checkRec := h.doRequest(http.MethodGet, itemPath, ownerTok, nil, nil)
	if checkRec.Code != http.StatusOK {
		t.Fatalf("GET after failed-audit mutations status = %d, want 200", checkRec.Code)
	}
	var after gen.Credential
	_ = json.Unmarshal(checkRec.Body.Bytes(), &after)
	if after.Version != 2 || after.RevokedAt != nil || len(after.AllowedBotIds) != 1 || after.AllowedBotIds[0] != acmeAtlasBotID {
		t.Fatalf("vault state mutated despite pre-mutation audit failure: %+v", after)
	}
	listRec := h.doRequest(http.MethodGet, "/api/v1/credentials?name=should-not-create", ownerTok, nil, nil)
	var listResp gen.CredentialList
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Items) != 0 {
		t.Fatalf("credential created despite pre-mutation audit failure")
	}
}

// AC-4: `DELETE /api/v1/credentials/{credentialId}` revokes the credential,
// emits `credential.revoked` (metadata only), bars further mutations, and
// causes subsequent `ResolveForAction` calls to fail closed with
// `ports.ErrCredentialRevoked`.
func TestAC4_DeleteRevokesEmitsEventAndResolveForActionFailsClosed(t *testing.T) {
	h := newVaultTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")

	const secretPassword = "DeleteFlowSecret-777!"
	createRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
		"name":            "acme-crm-revoke-test",
		"scope":           "account",
		"kind":            "login",
		"site_patterns":   []string{"https://crm.acme.test"},
		"username_hint":   "crm@acme.test",
		"allowed_tools":   []string{"browser.type_secret"},
		"allowed_bot_ids": []string{acmeAtlasBotID},
		"payload": map[string]string{
			"username": "crm@acme.test",
			"password": secretPassword,
		},
	}, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body=%s", createRec.Code, createRec.Body.String())
	}
	var cred gen.Credential
	_ = json.Unmarshal(createRec.Body.Bytes(), &cred)

	// Confirm ResolveForAction succeeds BEFORE deletion.
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	resolvedBefore, err := h.vaultSvc.ResolveForAction(acctCtx, ports.ResolveCredentialRequest{
		CredentialID: cred.Id,
		BotID:        acmeAtlasBotID,
		Tool:         "browser.type_secret",
		Origin:       "https://crm.acme.test",
	})
	if err != nil {
		t.Fatalf("ResolveForAction before DELETE failed: %v", err)
	}
	if resolvedBefore.Payload["password"] != secretPassword {
		t.Fatalf("unexpected password before DELETE")
	}

	// DELETE revokes the credential with 204 No Content.
	itemPath := "/api/v1/credentials/" + cred.Id
	delRec := h.doRequest(http.MethodDelete, itemPath, ownerTok, nil, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204; body=%s", delRec.Code, delRec.Body.String())
	}
	if delRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("DELETE Cache-Control = %q, want no-store", delRec.Header().Get("Cache-Control"))
	}
	h.validateOpenAPIResponse(http.MethodDelete, itemPath, nil, delRec)

	// Verify audit-first recorded `credential.revoke` for this credential.
	foundAudit := false
	for _, rec := range h.auditSink.Records() {
		if rec.Action == "credential.revoke" && rec.CredentialID == cred.Id && rec.Outcome == "allow" {
			foundAudit = true
			break
		}
	}
	if !foundAudit {
		t.Fatalf("expected pre-mutation credential.revoke audit row for %s", cred.Id)
	}

	// Verify `credential.revoked` event emitted with metadata only and zero secrets.
	var revokedEv *gen.CredentialRevokedEvent
	revokedCount := 0
	for _, ev := range h.waitForEvent(string(gen.EventTypeCredentialRevoked), cred.Id) {
		assertNoSecretLeakage(t, "revoked event", string(ev.Raw), secretPassword)
		if r, ok := ev.Event.(*gen.CredentialRevokedEvent); ok && r.CredentialID == cred.Id {
			revokedEv = r
			revokedCount++
		}
	}
	if revokedEv == nil || revokedCount != 1 {
		t.Fatalf("expected exactly 1 credential.revoked event for %s, got %d", cred.Id, revokedCount)
	}
	if revokedEv.Name != "acme-crm-revoke-test" || revokedEv.Kind != "login" || revokedEv.Action != "revoke" || revokedEv.RevokedAt == "" {
		t.Fatalf("unexpected credential.revoked event payload: %+v", revokedEv)
	}

	// Subsequent ResolveForAction MUST fail closed with ports.ErrCredentialRevoked.
	if _, err := h.vaultSvc.ResolveForAction(acctCtx, ports.ResolveCredentialRequest{
		CredentialID: cred.Id,
		BotID:        acmeAtlasBotID,
		Tool:         "browser.type_secret",
		Origin:       "https://crm.acme.test",
	}); !errors.Is(err, ports.ErrCredentialRevoked) {
		t.Fatalf("ResolveForAction after DELETE err = %v, want ports.ErrCredentialRevoked", err)
	}

	// Default list hides revoked credential; include_revoked=true includes it with revoked_at set.
	activeListRec := h.doRequest(http.MethodGet, "/api/v1/credentials?name=acme-crm-revoke-test", ownerTok, nil, nil)
	var activeList gen.CredentialList
	_ = json.Unmarshal(activeListRec.Body.Bytes(), &activeList)
	if len(activeList.Items) != 0 {
		t.Fatalf("revoked credential still appeared in default GET /api/v1/credentials")
	}

	allListRec := h.doRequest(http.MethodGet, "/api/v1/credentials?name=acme-crm-revoke-test&include_revoked=true", ownerTok, nil, nil)
	var allList gen.CredentialList
	_ = json.Unmarshal(allListRec.Body.Bytes(), &allList)
	if len(allList.Items) != 1 || allList.Items[0].RevokedAt == nil {
		t.Fatalf("expected revoked credential with include_revoked=true, got %+v", allList.Items)
	}

	// Mutations on a revoked credential return 409 conflict.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"patch_revoked", http.MethodPatch, itemPath, map[string]any{"expected_version": 1, "username_hint": "x"}},
		{"rotate_revoked", http.MethodPost, itemPath + "/rotate", map[string]any{"expected_version": 1, "payload": map[string]string{"password": "new"}}},
		{"grants_revoked", http.MethodPut, itemPath + "/grants", map[string]any{"allowed_bot_ids": []string{acmeAtlasBotID}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.doRequest(tc.method, tc.path, ownerTok, tc.body, nil)
			if rec.Code != http.StatusConflict {
				t.Fatalf("%s status = %d, want 409; body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Second DELETE is idempotent (204, no duplicate credential.revoked event).
	delAgainRec := h.doRequest(http.MethodDelete, itemPath, ownerTok, nil, nil)
	if delAgainRec.Code != http.StatusNoContent {
		t.Fatalf("second DELETE status = %d, want 204", delAgainRec.Code)
	}
	revokedCountAfter := 0
	for _, ev := range h.recordedEvents() {
		if r, ok := ev.Event.(*gen.CredentialRevokedEvent); ok && r.CredentialID == cred.Id {
			revokedCountAfter++
		}
	}
	if revokedCountAfter != 1 {
		t.Fatalf("idempotent second DELETE emitted duplicate event: count=%d", revokedCountAfter)
	}
}

// Verifies credentials.WireApp composes cleanly onto app.App alongside fleet
// and authzenforcer without breaking /api/v1/me or /api/v1/healthz.
func TestAC1_WireAppComposesWithCloudApp(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_app_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })

	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if err := capabilities.MigrateSQLite(ctx, cStore.SQLDB()); err != nil {
		t.Fatalf("capabilities.MigrateSQLite: %v", err)
	}
	capStore, err := capabilities.NewFromGORM(cStore.DB(), capabilities.DialectSQLite, capabilities.WithClock(clk))
	if err != nil {
		t.Fatalf("capabilities.NewFromGORM: %v", err)
	}
	seedAccountsUsersAndBots(t, ctx, cStore)
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("authzload.LoadDefault: %v", err)
	}

	kmsKey := make([]byte, 32)
	if _, err := rand.Read(kmsKey); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	sec := corefakes.NewMemorySecrets()
	_ = sec.Put(ctx, "env:SESSION_SIGNING_KEY", testSigningKeyHex)
	_ = sec.Put(ctx, vault.DefaultKMSKeySecretRef, hex.EncodeToString(kmsKey))

	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		ServiceName: "hugo-cloud-api",
	},
		app.WithClock(clk),
		app.WithSecrets(sec),
		app.WithPlannedSpec(loadBundledOpenAPISpec(t)),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Repos.Register("core.store", cStore)
				a.Repos.Register(capabilities.RepoNameCredentials, capStore.Credentials())
				a.Tx = capStore
				a.Bus = corefakes.NewMemoryBus(clk)
			},
			enforcer.WireApp,
			credentials.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	// Grant owner role to owner@acme.test via the wired enforcer.
	rawEnf, ok := cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("authz.enforcer not registered")
	}
	enf := rawEnf.(*enforcer.Enforcer)
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	tok, err := dev.MintToken(dev.MintOptions{
		User:       "owner@acme.test",
		Account:    "acme",
		Env:        "local",
		SigningKey: testSigningKeyHex,
		Now:        clk.Now,
		TTL:        time.Hour,
	})
	if err != nil {
		t.Fatalf("MintToken: %v", err)
	}

	// Verify /api/v1/me still works via wrapped meServer.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tok)
	meRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me status = %d, want 200; body=%s", meRec.Code, meRec.Body.String())
	}

	// Verify POST + GET /api/v1/credentials work end-to-end through WireApp.
	createBody, _ := json.Marshal(map[string]any{
		"name":    "wired-cred",
		"scope":   "account",
		"kind":    "api_token",
		"payload": map[string]string{"token": "wired-secret-value"},
	})
	postReq := httptest.NewRequest(http.MethodPost, "/api/v1/credentials", bytes.NewReader(createBody))
	postReq.Header.Set("Content-Type", "application/json")
	postReq.Header.Set("Authorization", "Bearer "+tok)
	postRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(postRec, postReq)
	if postRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/credentials via WireApp status = %d, want 201; body=%s", postRec.Code, postRec.Body.String())
	}
	assertNoSecretLeakage(t, "WireApp POST response", postRec.Body.String(), "wired-secret-value")

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/credentials", nil)
	listReq.Header.Set("Authorization", "Bearer "+tok)
	listRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/credentials via WireApp status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
	}
	var listResp gen.CredentialList
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Name != "wired-cred" {
		t.Fatalf("unexpected wired list response: %+v", listResp)
	}
}

// --- Bugbot Round 1 Regression & Race Tests ---

// Fix 1: Atomic conditional SQL UPDATE in repoMetadataUpdater never clobbers
// concurrent rotations or un-revokes deleted credentials under -race.
func TestAC1_BugbotFix1_ConcurrentPatchVsRotateAndRevokeNeverClobbers(t *testing.T) {
	ctx := context.Background()
	h := newVaultTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	// Part A: Concurrent PATCH vs POST /rotate across repeated rounds.
	for round := 0; round < 6; round++ {
		initialSecret := "initial-secret-round-" + string(rune('a'+round))
		rotatedSecret := "rotated-secret-round-" + string(rune('a'+round))
		rec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
			"name":            "race-rot-" + string(rune('a'+round)),
			"scope":           "account",
			"kind":            "login",
			"site_patterns":   []string{"https://race.acme.test/*"},
			"allowed_tools":   []string{"browser_use_credential"},
			"allowed_bot_ids": []string{acmeAtlasBotID},
			"payload":         map[string]string{"password": initialSecret},
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("round %d create status = %d, want 201; body=%s", round, rec.Code, rec.Body.String())
		}
		var created gen.Credential
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal created: %v", err)
		}

		// Snapshot original encrypted row before race.
		beforeRow, err := h.capStore.Credentials().Get(acmeCtx, created.Id)
		if err != nil {
			t.Fatalf("Get before race: %v", err)
		}

		patchBody, _ := json.Marshal(map[string]any{
			"expected_version": created.Version,
			"username_hint":    "patched-hint",
		})
		rotBody, _ := json.Marshal(map[string]any{
			"expected_version": created.Version,
			"payload":          map[string]string{"password": rotatedSecret},
		})

		start := make(chan struct{})
		var wg sync.WaitGroup
		var patchCode, rotCode int
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPatch, "/api/v1/credentials/"+created.Id, bytes.NewReader(patchBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+ownerTok)
			rw := httptest.NewRecorder()
			h.router.ServeHTTP(rw, req)
			patchCode = rw.Code
		}()
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPost, "/api/v1/credentials/"+created.Id+"/rotate", bytes.NewReader(rotBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+ownerTok)
			rw := httptest.NewRecorder()
			h.router.ServeHTTP(rw, req)
			rotCode = rw.Code
		}()
		close(start)
		wg.Wait()

		// Exactly one CAS winner (200) and one loser (409).
		if !((patchCode == http.StatusOK && rotCode == http.StatusConflict) ||
			(rotCode == http.StatusOK && patchCode == http.StatusConflict)) {
			t.Fatalf("round %d expected exactly one 200 and one 409, got patch=%d rotate=%d", round, patchCode, rotCode)
		}

		afterRow, err := h.capStore.Credentials().Get(acmeCtx, created.Id)
		if err != nil {
			t.Fatalf("Get after race: %v", err)
		}
		if afterRow.Version != 2 {
			t.Fatalf("round %d version = %d, want 2", round, afterRow.Version)
		}

		resolved, err := h.vaultSvc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: created.Id,
			BotID:        acmeAtlasBotID,
			Tool:         "browser_use_credential",
			Origin:       "https://race.acme.test/login",
		})
		if err != nil {
			t.Fatalf("round %d ResolveForAction: %v", round, err)
		}

		if rotCode == http.StatusOK {
			if resolved.Payload["password"] != rotatedSecret {
				t.Fatalf("round %d PATCH clobbered rotated secret: got %q, want %q", round, resolved.Payload["password"], rotatedSecret)
			}
			if bytes.Equal(afterRow.Ciphertext, beforeRow.Ciphertext) {
				t.Fatalf("round %d rotated ciphertext unexpectedly reverted to pre-rotation bytes", round)
			}
		} else {
			if resolved.Payload["password"] != initialSecret {
				t.Fatalf("round %d PATCH corrupted secret payload", round)
			}
			if !bytes.Equal(afterRow.Ciphertext, beforeRow.Ciphertext) || !bytes.Equal(afterRow.DEKWrapped, beforeRow.DEKWrapped) {
				t.Fatalf("round %d metadata-only PATCH modified ciphertext or DEKWrapped", round)
			}
			if afterRow.RotatedAt != nil {
				t.Fatalf("round %d metadata-only PATCH bumped rotated_at: %v", round, afterRow.RotatedAt)
			}
		}
	}

	// Part B: Concurrent PATCH vs DELETE must never un-revoke a deleted credential.
	for round := 0; round < 6; round++ {
		rec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
			"name":            "race-del-" + string(rune('a'+round)),
			"scope":           "account",
			"kind":            "api_token",
			"site_patterns":   []string{"https://del.acme.test/*"},
			"allowed_tools":   []string{"skill_run_script"},
			"allowed_bot_ids": []string{acmeAtlasBotID},
			"payload":         map[string]string{"token": "del-race-token"},
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("del round %d create status = %d", round, rec.Code)
		}
		var created gen.Credential
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}

		patchBody, _ := json.Marshal(map[string]any{
			"expected_version": created.Version,
			"username_hint":    "late-patch",
		})

		start := make(chan struct{})
		var wg sync.WaitGroup
		var patchCode, delCode int
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodPatch, "/api/v1/credentials/"+created.Id, bytes.NewReader(patchBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+ownerTok)
			rw := httptest.NewRecorder()
			h.router.ServeHTTP(rw, req)
			patchCode = rw.Code
		}()
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(http.MethodDelete, "/api/v1/credentials/"+created.Id, nil)
			req.Header.Set("Authorization", "Bearer "+ownerTok)
			rw := httptest.NewRecorder()
			h.router.ServeHTTP(rw, req)
			delCode = rw.Code
		}()
		close(start)
		wg.Wait()

		if delCode != http.StatusNoContent {
			t.Fatalf("del round %d DELETE status = %d, want 204", round, delCode)
		}
		if patchCode != http.StatusOK && patchCode != http.StatusConflict {
			t.Fatalf("del round %d PATCH status = %d, want 200 or 409", round, patchCode)
		}

		// Credential MUST remain revoked (never reset revoked_at back to NULL).
		afterMeta, err := h.capStore.Credentials().GetMeta(acmeCtx, created.Id)
		if err != nil {
			t.Fatalf("GetMeta after del race: %v", err)
		}
		if afterMeta.RevokedAt == nil {
			t.Fatalf("del round %d PATCH un-revoked deleted credential (revoked_at is nil)", round)
		}

		// Subsequent PATCH against revoked credential via UpdateMetadata MUST return 409.
		latePatch := h.doRequest(http.MethodPatch, "/api/v1/credentials/"+created.Id, ownerTok, map[string]any{
			"expected_version": afterMeta.Version,
			"username_hint":    "after-revoke",
		}, nil)
		if latePatch.Code != http.StatusConflict {
			t.Fatalf("del round %d post-revoke PATCH status = %d, want 409", round, latePatch.Code)
		}

		// Runtime resolution MUST fail closed with ErrCredentialRevoked.
		if _, err := h.vaultSvc.ResolveForAction(acmeCtx, ports.ResolveCredentialRequest{
			CredentialID: created.Id,
			BotID:        acmeAtlasBotID,
			Tool:         "skill_run_script",
			Origin:       "https://del.acme.test/api",
		}); !errors.Is(err, ports.ErrCredentialRevoked) {
			t.Fatalf("del round %d ResolveForAction err = %v, want ErrCredentialRevoked", round, err)
		}
	}
}

// Fix 2: Casbin credential:admin runs BEFORE idempotency lookup/recording, and
// idempotency keys are isolated per principal + method + path so non-admins can
// neither replay admin responses nor poison idempotency keys with cached 403s.
func TestAC2_BugbotFix2_IdempotencyRunsAfterAdminAuthzAndScopingByPrincipal(t *testing.T) {
	h := newVaultTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")
	memberTok := h.mintToken("member@acme.test", "acme")

	// 1. Owner creates an account-scoped credential with Idempotency-Key.
	acctBody := map[string]any{
		"name":          "admin-idem-acct",
		"scope":         "account",
		"kind":          "api_token",
		"username_hint": "owner-only-hint",
		"payload":       map[string]string{"token": "owner-acct-secret"},
	}
	ownerCreateHdrs := map[string]string{httpx.HeaderIdempotencyKey: "shared-key-create-acct"}
	r1 := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, acctBody, ownerCreateHdrs)
	if r1.Code != http.StatusCreated {
		t.Fatalf("owner create account cred status = %d, want 201; body=%s", r1.Code, r1.Body.String())
	}
	var acctCred gen.Credential
	if err := json.Unmarshal(r1.Body.Bytes(), &acctCred); err != nil {
		t.Fatalf("unmarshal acctCred: %v", err)
	}

	// Member replaying the EXACT SAME request + owner's Idempotency-Key MUST get 403 (never 201 cached metadata).
	memberReplayCreate := h.doRequest(http.MethodPost, "/api/v1/credentials", memberTok, acctBody, ownerCreateHdrs)
	if memberReplayCreate.Code != http.StatusForbidden {
		t.Fatalf("member replaying owner account create Idempotency-Key status = %d, want 403; body=%s", memberReplayCreate.Code, memberReplayCreate.Body.String())
	}
	if strings.Contains(memberReplayCreate.Body.String(), acctCred.Id) || strings.Contains(memberReplayCreate.Body.String(), "owner-only-hint") {
		t.Fatalf("member 403 response leaked owner metadata: %s", memberReplayCreate.Body.String())
	}

	// Owner's own replay still returns cached 201 with identical ID.
	ownerReplayCreate := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, acctBody, ownerCreateHdrs)
	if ownerReplayCreate.Code != http.StatusCreated {
		t.Fatalf("owner replay status = %d, want 201; body=%s", ownerReplayCreate.Code, ownerReplayCreate.Body.String())
	}
	var replayed gen.Credential
	if err := json.Unmarshal(ownerReplayCreate.Body.Bytes(), &replayed); err != nil {
		t.Fatalf("unmarshal replayed: %v", err)
	}
	if replayed.Id != acctCred.Id {
		t.Fatalf("owner replay returned new id %q, want %q", replayed.Id, acctCred.Id)
	}

	// 2. Owner PATCHes account credential with Idempotency-Key; member replaying SAME PATCH + key MUST get 403.
	patchBody := map[string]any{
		"expected_version": acctCred.Version,
		"username_hint":    "updated-admin-hint",
	}
	patchHdrs := map[string]string{httpx.HeaderIdempotencyKey: "shared-key-patch-acct"}
	rPatch := h.doRequest(http.MethodPatch, "/api/v1/credentials/"+acctCred.Id, ownerTok, patchBody, patchHdrs)
	if rPatch.Code != http.StatusOK {
		t.Fatalf("owner PATCH status = %d, want 200; body=%s", rPatch.Code, rPatch.Body.String())
	}
	memberReplayPatch := h.doRequest(http.MethodPatch, "/api/v1/credentials/"+acctCred.Id, memberTok, patchBody, patchHdrs)
	if memberReplayPatch.Code != http.StatusForbidden {
		t.Fatalf("member replaying owner PATCH Idempotency-Key status = %d, want 403; body=%s", memberReplayPatch.Code, memberReplayPatch.Body.String())
	}
	if strings.Contains(memberReplayPatch.Body.String(), "updated-admin-hint") {
		t.Fatalf("member PATCH replay leaked cached metadata: %s", memberReplayPatch.Body.String())
	}

	// 3. Cache poisoning: member attempts unauthorized PATCH FIRST with key `poison-key` (403);
	// owner then uses the SAME key `poison-key` and MUST succeed with 200 (not member's 403).
	poisonHdrs := map[string]string{httpx.HeaderIdempotencyKey: "poison-key-001"}
	poisonBody := map[string]any{
		"expected_version": 2,
		"username_hint":    "post-poison-ok",
	}
	memberPoison := h.doRequest(http.MethodPatch, "/api/v1/credentials/"+acctCred.Id, memberTok, poisonBody, poisonHdrs)
	if memberPoison.Code != http.StatusForbidden {
		t.Fatalf("member poison attempt status = %d, want 403", memberPoison.Code)
	}
	ownerAfterPoison := h.doRequest(http.MethodPatch, "/api/v1/credentials/"+acctCred.Id, ownerTok, poisonBody, poisonHdrs)
	if ownerAfterPoison.Code != http.StatusOK {
		t.Fatalf("owner request after member poison attempt status = %d, want 200; body=%s", ownerAfterPoison.Code, ownerAfterPoison.Body.String())
	}

	// 4. Cross-principal isolation on user-scoped credentials: owner and member both pass
	// the SAME Idempotency-Key string; each creates their own isolated credential.
	sharedUserHdrs := map[string]string{httpx.HeaderIdempotencyKey: "same-user-key-999"}
	ownerUserRec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
		"name":    "owner-user-idem",
		"scope":   "user",
		"kind":    "password",
		"payload": map[string]string{"password": "owner-pw"},
	}, sharedUserHdrs)
	if ownerUserRec.Code != http.StatusCreated {
		t.Fatalf("owner user create status = %d, want 201", ownerUserRec.Code)
	}
	var ownerUserCred gen.Credential
	_ = json.Unmarshal(ownerUserRec.Body.Bytes(), &ownerUserCred)

	memberUserRec := h.doRequest(http.MethodPost, "/api/v1/credentials", memberTok, map[string]any{
		"name":    "member-user-idem",
		"scope":   "user",
		"kind":    "password",
		"payload": map[string]string{"password": "member-pw"},
	}, sharedUserHdrs)
	if memberUserRec.Code != http.StatusCreated {
		t.Fatalf("member user create with same Idempotency-Key status = %d, want 201; body=%s", memberUserRec.Code, memberUserRec.Body.String())
	}
	var memberUserCred gen.Credential
	_ = json.Unmarshal(memberUserRec.Body.Bytes(), &memberUserCred)
	if memberUserCred.Id == ownerUserCred.Id {
		t.Fatalf("member received owner's cached credential ID %q", ownerUserCred.Id)
	}

	// Verify refusal audit recorded member's denied attempts.
	foundDeny := false
	for _, ev := range h.refusalAuditor.Events() {
		if ev.Outcome == "deny" && ev.Actor == enforcer.SubjectForUser(acmeMemberID) && ev.Act == "admin" {
			foundDeny = true
			break
		}
	}
	if !foundDeny {
		t.Fatalf("expected refusal audit row for member's denied credential:admin Idempotency-Key replay")
	}
}

type foreignStoreTx struct {
	calls int
}

func (f *foreignStoreTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	f.calls++
	// Mirrors mcpskills.Store.InTx: opens a tx under a foreign context key that
	// capabilities.Store does NOT observe, so capabilities writes auto-commit.
	return fn(ctx)
}

// Fix 3: When a.Tx belongs to a foreign store (e.g. mcpskills.Store claiming a.Tx
// before capabilities.WireCloud), WireApp does NOT pass that foreign Tx as
// capabilities' transaction, and a failed SetBotGrants cleans up the uncommitted
// credential so retries on the same name immediately succeed.
func TestAC3_BugbotFix3_WireAppFailedSetBotGrantsLeavesNoOrphanAndAllowsRetry(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_orphan_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })

	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if err := capabilities.MigrateSQLite(ctx, cStore.SQLDB()); err != nil {
		t.Fatalf("capabilities.MigrateSQLite: %v", err)
	}
	capStore, err := capabilities.NewFromGORM(cStore.DB(), capabilities.DialectSQLite, capabilities.WithClock(clk))
	if err != nil {
		t.Fatalf("capabilities.NewFromGORM: %v", err)
	}
	seedAccountsUsersAndBots(t, ctx, cStore)
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("authzload.LoadDefault: %v", err)
	}

	kmsKey := make([]byte, 32)
	if _, err := rand.Read(kmsKey); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	sec := corefakes.NewMemorySecrets()
	_ = sec.Put(ctx, "env:SESSION_SIGNING_KEY", testSigningKeyHex)
	_ = sec.Put(ctx, vault.DefaultKMSKeySecretRef, hex.EncodeToString(kmsKey))

	foreignTx := &foreignStoreTx{}
	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		ServiceName: "hugo-cloud-api",
	},
		app.WithClock(clk),
		app.WithSecrets(sec),
		app.WithPlannedSpec(loadBundledOpenAPISpec(t)),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				// Simulate mcpskills.WireCloud claiming a.Tx before capabilities.WireCloud.
				a.Tx = foreignTx
				a.Repos.Register("core.store", cStore)
				a.Repos.Register(capabilities.RepoNameCredentials, capStore.Credentials())
				a.Bus = corefakes.NewMemoryBus(clk)
			},
			enforcer.WireApp,
			credentials.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	rawEnf, _ := cloudApp.Repos.Lookup("authz.enforcer")
	enf := rawEnf.(*enforcer.Enforcer)
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}
	tok, err := dev.MintToken(dev.MintOptions{
		User:       "owner@acme.test",
		Account:    "acme",
		Env:        "local",
		SigningKey: testSigningKeyHex,
		Now:        clk.Now,
		TTL:        time.Hour,
	})
	if err != nil {
		t.Fatalf("MintToken: %v", err)
	}

	// Attempt create with a non-existent bot ULID so SetBotGrants fails with FK error.
	unknownBotID := "01J000000000000000000000FF"
	badBody, _ := json.Marshal(map[string]any{
		"name":            "retryable-cred",
		"scope":           "account",
		"kind":            "api_token",
		"allowed_bot_ids": []string{unknownBotID},
		"payload":         map[string]string{"token": "retry-secret-1"},
	})
	badReq := httptest.NewRequest(http.MethodPost, "/api/v1/credentials", bytes.NewReader(badBody))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("Authorization", "Bearer "+tok)
	badRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(badRec, badReq)
	if badRec.Code >= 200 && badRec.Code < 300 {
		t.Fatalf("expected non-2xx when SetBotGrants fails with unknown bot, got %d; body=%s", badRec.Code, badRec.Body.String())
	}

	// Foreign Tx must NOT have been called by credentials handler.
	if foreignTx.calls != 0 {
		t.Fatalf("credentials handler unexpectedly called foreign a.Tx (%d times)", foreignTx.calls)
	}

	// No orphaned active or tombstoned credential may exist.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/credentials?include_revoked=true", nil)
	listReq.Header.Set("Authorization", "Bearer "+tok)
	listRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list after failed create status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
	}
	var listResp gen.CredentialList
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list: %v", err)
	}
	if len(listResp.Items) != 0 {
		t.Fatalf("expected 0 credentials after failed SetBotGrants cleanup, got %d: %+v", len(listResp.Items), listResp.Items)
	}

	// Immediate retry with the EXACT SAME name and valid atlas bot MUST succeed (201).
	goodBody, _ := json.Marshal(map[string]any{
		"name":            "retryable-cred",
		"scope":           "account",
		"kind":            "api_token",
		"allowed_bot_ids": []string{acmeAtlasBotID},
		"payload":         map[string]string{"token": "retry-secret-2"},
	})
	goodReq := httptest.NewRequest(http.MethodPost, "/api/v1/credentials", bytes.NewReader(goodBody))
	goodReq.Header.Set("Content-Type", "application/json")
	goodReq.Header.Set("Authorization", "Bearer "+tok)
	goodRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusCreated {
		t.Fatalf("retry create with same name status = %d, want 201; body=%s", goodRec.Code, goodRec.Body.String())
	}
	var created gen.Credential
	if err := json.Unmarshal(goodRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal retry created: %v", err)
	}
	if created.Name != "retryable-cred" || len(created.AllowedBotIds) != 1 || created.AllowedBotIds[0] != acmeAtlasBotID {
		t.Fatalf("unexpected retried credential: %+v", created)
	}
}

// Fix 4: Non-admin ListCredentials pushes visibility filtering before LIMIT and
// cursor generation so preceding/trailing hidden user credentials never cause
// empty/under-filled pages or leak hidden ULIDs in next_cursor.
func TestAC2_BugbotFix4_NonAdminListPaginationSkipsHiddenCredentialsCleanly(t *testing.T) {
	h := newVaultTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")
	memberTok := h.mintToken("member@acme.test", "acme")

	hiddenIDs := make(map[string]bool)
	// Create 5 owner-private user-scoped credentials FIRST (lowest ULIDs).
	for i := 0; i < 5; i++ {
		rec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
			"name":    "owner-hidden-pre-" + string(rune('a'+i)),
			"scope":   "user",
			"kind":    "password",
			"payload": map[string]string{"password": "pw"},
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create hidden pre %d status = %d", i, rec.Code)
		}
		var c gen.Credential
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		hiddenIDs[c.Id] = true
	}

	// Create 3 visible credentials for member (own user, bot, account).
	wantVisible := make([]string, 0, 3)
	for _, spec := range []struct {
		tok   string
		name  string
		scope string
	}{
		{memberTok, "vis-1-member-user", "user"},
		{ownerTok, "vis-2-bot", "bot"},
		{ownerTok, "vis-3-account", "account"},
	} {
		rec := h.doRequest(http.MethodPost, "/api/v1/credentials", spec.tok, map[string]any{
			"name":    spec.name,
			"scope":   spec.scope,
			"kind":    "api_token",
			"payload": map[string]string{"token": "tok"},
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create visible %s status = %d; body=%s", spec.name, rec.Code, rec.Body.String())
		}
		var c gen.Credential
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		wantVisible = append(wantVisible, c.Id)
	}

	// Create 2 more owner-private user-scoped credentials AFTER (highest ULIDs).
	for i := 0; i < 2; i++ {
		rec := h.doRequest(http.MethodPost, "/api/v1/credentials", ownerTok, map[string]any{
			"name":    "owner-hidden-post-" + string(rune('a'+i)),
			"scope":   "user",
			"kind":    "password",
			"payload": map[string]string{"password": "pw"},
		}, nil)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create hidden post %d status = %d", i, rec.Code)
		}
		var c gen.Credential
		_ = json.Unmarshal(rec.Body.Bytes(), &c)
		hiddenIDs[c.Id] = true
	}

	// Verify pagination both via SQL-pushdown handler (h.router) and via fallback
	// vault-lister path (VisibleLister == nil).
	fallbackHandler := credentials.NewHandler(credentials.Config{
		Vault:          h.vaultSvc,
		Enforcer:       h.enforcer,
		AuditSink:      h.auditSink,
		RefusalAuditor: h.refusalAuditor,
		Clock:          h.clock,
	})
	verifyPagination := func(label string, fetch func(path string) *httptest.ResponseRecorder) {
		t.Helper()

		// Page 1 (limit=2): MUST return 2 full visible items and cursor pointing to visible[1].
		r1 := fetch("/api/v1/credentials?limit=2")
		if r1.Code != http.StatusOK {
			t.Fatalf("[%s] page 1 status = %d, want 200; body=%s", label, r1.Code, r1.Body.String())
		}
		var p1 gen.CredentialList
		if err := json.Unmarshal(r1.Body.Bytes(), &p1); err != nil {
			t.Fatalf("[%s] unmarshal page 1: %v", label, err)
		}
		if len(p1.Items) != 2 {
			t.Fatalf("[%s] page 1 len = %d, want 2 (items=%+v)", label, len(p1.Items), p1.Items)
		}
		if p1.Items[0].Id != wantVisible[0] || p1.Items[1].Id != wantVisible[1] {
			t.Fatalf("[%s] page 1 ids = [%s, %s], want [%s, %s]", label, p1.Items[0].Id, p1.Items[1].Id, wantVisible[0], wantVisible[1])
		}
		if p1.NextCursor == nil || *p1.NextCursor == "" {
			t.Fatalf("[%s] page 1 expected non-empty next_cursor", label)
		}
		decodedCursor, err := base64.RawURLEncoding.DecodeString(*p1.NextCursor)
		if err != nil {
			t.Fatalf("[%s] decode next_cursor: %v", label, err)
		}
		if hiddenIDs[string(decodedCursor)] {
			t.Fatalf("[%s] page 1 next_cursor leaked hidden credential ULID %q", label, string(decodedCursor))
		}
		if string(decodedCursor) != wantVisible[1] {
			t.Fatalf("[%s] page 1 decoded next_cursor = %q, want %q", label, string(decodedCursor), wantVisible[1])
		}

		// Page 2 (limit=2, cursor=p1.NextCursor): MUST return 1 visible item and next_cursor == nil
		// (even though 2 hidden owner credentials exist after it).
		r2 := fetch("/api/v1/credentials?limit=2&cursor=" + *p1.NextCursor)
		if r2.Code != http.StatusOK {
			t.Fatalf("[%s] page 2 status = %d, want 200; body=%s", label, r2.Code, r2.Body.String())
		}
		var p2 gen.CredentialList
		if err := json.Unmarshal(r2.Body.Bytes(), &p2); err != nil {
			t.Fatalf("[%s] unmarshal page 2: %v", label, err)
		}
		if len(p2.Items) != 1 || p2.Items[0].Id != wantVisible[2] {
			t.Fatalf("[%s] page 2 items = %+v, want [%s]", label, p2.Items, wantVisible[2])
		}
		if p2.NextCursor != nil {
			t.Fatalf("[%s] page 2 expected nil next_cursor when only hidden rows remain, got %q", label, *p2.NextCursor)
		}
	}

	verifyPagination("sql-pushdown", func(path string) *httptest.ResponseRecorder {
		return h.doRequest(http.MethodGet, path, memberTok, nil, nil)
	})

	verifyPagination("vault-fallback", func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			UserID:    acmeMemberID,
			AccountID: acmeAccountID,
			Subject:   enforcer.SubjectForUser(acmeMemberID),
		}))
		q := req.URL.Query()
		var params gen.ListCredentialsParams
		if lim := q.Get("limit"); lim == "2" {
			v := 2
			params.Limit = &v
		}
		if cur := q.Get("cursor"); cur != "" {
			params.Cursor = &cur
		}
		rec := httptest.NewRecorder()
		fallbackHandler.ListCredentials(rec, req, params)
		return rec
	})
}

// Fix 5: credentials.WireApp always wraps a.Server on RoleAPI so missing
// enforcer or vault dependencies fail closed with 503 application/problem+json
// and Cache-Control: no-store rather than exposing bare 501 gen.Unimplemented{}.
func TestAC1_BugbotFix5_WireAppWithoutEnforcerOrVaultFailsClosedWith503(t *testing.T) {
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))

	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		ServiceName: "hugo-cloud-api",
	},
		app.WithClock(clk),
		app.WithPlannedSpec(loadBundledOpenAPISpec(t)),
		app.WithRegistrations(
			fleet.WireApp,
			credentials.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	sampleID := "01J00000000000000000000031"
	routes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/v1/credentials", ""},
		{http.MethodPost, "/api/v1/credentials", `{}`},
		{http.MethodGet, "/api/v1/credentials/" + sampleID, ""},
		{http.MethodPatch, "/api/v1/credentials/" + sampleID, `{}`},
		{http.MethodDelete, "/api/v1/credentials/" + sampleID, ""},
		{http.MethodPost, "/api/v1/credentials/" + sampleID + "/rotate", `{}`},
		{http.MethodPut, "/api/v1/credentials/" + sampleID + "/grants", `{}`},
	}

	for _, tc := range routes {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		if tc.body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s status = %d, want 503 (never bare 501); body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Errorf("%s %s Content-Type = %q, want application/problem+json", tc.method, tc.path, ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s %s Cache-Control = %q, want no-store", tc.method, tc.path, cc)
		}
		var prob map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Errorf("%s %s invalid problem+json body: %v (raw=%s)", tc.method, tc.path, err, rec.Body.String())
		} else if prob["code"] != httpx.CodeUnavailable {
			t.Errorf("%s %s problem.code = %v, want %q", tc.method, tc.path, prob["code"], httpx.CodeUnavailable)
		}
	}

	// Verify planned routes still return 501 problem+json untouched.
	plannedReq := httptest.NewRequest(http.MethodGet, "/api/v1/registry/plugins?limit=10", nil)
	plannedRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(plannedRec, plannedReq)
	if plannedRec.Code != http.StatusNotImplemented {
		t.Fatalf("planned GET /api/v1/registry/plugins status = %d, want 501; body=%s", plannedRec.Code, plannedRec.Body.String())
	}
}
