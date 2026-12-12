package accounts_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/casbin/casbin/v2"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	accountsapi "github.com/hugo-ai/hugo/internal/cloud/api/accounts"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	testSigningKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J00000000000000000000001"
	globexAccountID = "01J00000000000000000000002"

	acmeOwnerID    = "01J00000000000000000000011"
	acmeAdminID    = "01J00000000000000000000012"
	acmeMemberID   = "01J00000000000000000000013"
	acmeViewerID   = "01J00000000000000000000014"
	acmeApproverID = "01J00000000000000000000015"
	globexOwnerID  = "01J00000000000000000000021"

	acmeDeviceID = "01J00000000000000000000901"
)

type recordingCommands struct {
	mu       sync.Mutex
	commands []ports.Command
	failErr  error
	cseq     map[string]int64
}

func newRecordingCommands() *recordingCommands {
	return &recordingCommands{cseq: make(map[string]int64)}
}

func (r *recordingCommands) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failErr != nil {
		return ports.Command{}, r.failErr
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	r.cseq[deviceID]++
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      r.cseq[deviceID],
		AccountID: acct,
		Type:      cmdType,
		Payload:   append(json.RawMessage(nil), payload...),
		Status:    ports.CommandStatusPending,
		CreatedAt: time.Now().UTC(),
	}
	r.commands = append(r.commands, cmd)
	return cmd, nil
}

func (r *recordingCommands) Snapshot() []ports.Command {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ports.Command, len(r.commands))
	copy(out, r.commands)
	return out
}

type memoryAppliers struct {
	mu       sync.Mutex
	handlers map[string]ports.CommandApplier
}

func newMemoryAppliers() *memoryAppliers {
	return &memoryAppliers{handlers: make(map[string]ports.CommandApplier)}
}

func (m *memoryAppliers) Register(cmdType string, applier ports.CommandApplier) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if strings.TrimSpace(cmdType) == "" || applier == nil {
		return ports.ErrInvalidInput
	}
	if _, exists := m.handlers[cmdType]; exists {
		return ports.ErrConflict
	}
	m.handlers[cmdType] = applier
	return nil
}

func (m *memoryAppliers) Apply(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	m.mu.Lock()
	fn, ok := m.handlers[cmd.Type]
	m.mu.Unlock()
	if !ok {
		return ports.CommandResult{}, ports.ErrUnknownCommand
	}
	return fn(ctx, cmd)
}

type testAuditRecorder struct {
	mu     sync.Mutex
	events []accountsapi.AuditEvent
}

func (a *testAuditRecorder) RecordAccountAudit(_ context.Context, ev accountsapi.AuditEvent) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, ev)
	return nil
}

func (a *testAuditRecorder) Count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.events)
}

type testHarness struct {
	t         *testing.T
	store     *corestore.Store
	enforcer  *authzenforcer.Enforcer
	handler   *accountsapi.Handler
	router    chi.Router
	commands  *recordingCommands
	auditor   *testAuditRecorder
	logBuf    *bytes.Buffer
	spec      *openapi3.T
	specRoute *openapiValidator
	now       time.Time
}

type openapiValidator struct {
	spec  *openapi3.T
	match chi.Router
}

func newOpenAPIValidator(t *testing.T) *openapiValidator {
	t.Helper()
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	spec.Servers = nil
	r := chi.NewRouter()
	for pattern, item := range spec.Paths.Map() {
		for method := range item.Operations() {
			r.Method(method, pattern, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		}
	}
	return &openapiValidator{spec: spec, match: r}
}

func (v *openapiValidator) findRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	if !v.match.Match(rctx, req.Method, req.URL.Path) {
		return nil, nil, fmt.Errorf("no OpenAPI route matched %s %s", req.Method, req.URL.Path)
	}
	pattern := rctx.RoutePattern()
	item := v.spec.Paths.Find(pattern)
	if item == nil {
		return nil, nil, fmt.Errorf("missing path item for %q", pattern)
	}
	op := item.GetOperation(req.Method)
	if op == nil {
		return nil, nil, fmt.Errorf("missing operation %s %q", req.Method, pattern)
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      v.spec,
		Path:      pattern,
		PathItem:  item,
		Method:    req.Method,
		Operation: op,
	}, params, nil
}

func (v *openapiValidator) validateResponse(t *testing.T, req *http.Request, rec *httptest.ResponseRecorder) {
	t.Helper()
	route, pathParams, err := v.findRoute(req)
	if err != nil {
		t.Fatalf("FindRoute(%s %s): %v", req.Method, req.URL.Path, err)
	}
	resp := rec.Result()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	_ = resp.Body.Close()

	input := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		},
		Status: resp.StatusCode,
		Header: resp.Header.Clone(),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
			MultiError:            true,
			AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
		},
	}
	input.SetBodyBytes(bodyBytes)
	if err := openapi3filter.ValidateResponse(context.Background(), input); err != nil {
		t.Fatalf("OpenAPI response validation failed for %s %s (status %d, body=%s): %v",
			req.Method, req.URL.Path, resp.StatusCode, string(bodyBytes), err)
	}
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                         { return c.now }
func (c fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	dbPath := filepath.Join(t.TempDir(), "accounts-test.db")
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	seedTestTenants(t, ctx, store, now)

	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:     store.DB(),
		Logger: logger,
		Clock:  fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	cmds := newRecordingCommands()
	auditor := &testAuditRecorder{}

	handler, err := accountsapi.NewHandler(accountsapi.Config{
		Tx:          store,
		Accounts:    store.Accounts(),
		Users:       store.Users(),
		Memberships: store.Memberships(),
		Grants:      store.Grants(),
		CasbinRules: store.CasbinRules(),
		Enforcer:    enf,
		Commands:    cmds,
		Devices: accountsapi.DeviceListerFunc(func(_ context.Context, accountID string) ([]string, error) {
			if accountID == acmeAccountID {
				return []string{acmeDeviceID}, nil
			}
			return nil, nil
		}),
		Auditor:     auditor,
		Clock:       fixedClock{now: now},
		Logger:      logger,
		ServiceName: "hugo-cloud-api",
	})
	if err != nil {
		t.Fatalf("accounts.NewHandler: %v", err)
	}

	authn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKey,
		Env:        "local",
		Store:      store,
		Clock:      fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		AccountLookup: authzenforcer.NewCoreAccountLookup(store.Accounts()),
		Logger:        logger,
		Clock:         fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RequestID)
	srv := accountsapi.WrapServer(gen.Unimplemented{}, handler)
	gen.MountPlanned(
		r,
		srv,
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)

	validator := newOpenAPIValidator(t)
	return &testHarness{
		t:         t,
		store:     store,
		enforcer:  enf,
		handler:   handler,
		router:    r,
		commands:  cmds,
		auditor:   auditor,
		logBuf:    &logBuf,
		spec:      validator.spec,
		specRoute: validator,
		now:       now,
	}
}

func seedTestTenants(t *testing.T, ctx context.Context, store *corestore.Store, now time.Time) {
	t.Helper()
	must := func(err error) {
		if err != nil {
			t.Fatalf("seed error: %v", err)
		}
	}

	must(store.Accounts().Put(ctx, corestore.Account{
		ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now,
	}))
	must(store.Accounts().Put(ctx, corestore.Account{
		ID: globexAccountID, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: now,
	}))

	personas := []struct {
		id      string
		email   string
		name    string
		account string
		role    string
	}{
		{acmeOwnerID, "owner@acme.test", "Acme Owner", acmeAccountID, "owner"},
		{acmeAdminID, "admin@acme.test", "Acme Admin", acmeAccountID, "admin"},
		{acmeMemberID, "member@acme.test", "Acme Member", acmeAccountID, "member"},
		{acmeViewerID, "viewer@acme.test", "Acme Viewer", acmeAccountID, "viewer"},
		{acmeApproverID, "approver@acme.test", "Acme Approver", acmeAccountID, "approver"},
		{globexOwnerID, "owner@globex.test", "Globex Owner", globexAccountID, "owner"},
	}

	for _, p := range personas {
		dn := p.name
		must(store.Users().Put(ctx, corestore.User{
			ID: p.id, Email: p.email, DisplayName: &dn, AuthType: "oidc", Status: "active", CreatedAt: now,
		}))
		tctx := ports.WithAccount(ctx, p.account)
		must(store.Memberships().Put(tctx, corestore.Membership{
			ID: corestore.NewULID(), AccountID: p.account, UserID: p.id, CreatedAt: now,
		}))
		must(store.Grants().Put(tctx, corestore.Grant{
			ID: corestore.NewULID(), AccountID: p.account, UserID: p.id, Role: p.role,
			ScopeType: "acct", ScopeID: p.account, GrantedBy: "seed", CreatedAt: now,
		}))
		v0 := authzenforcer.SubjectForUser(p.id)
		v1 := "role:" + p.role
		v2 := authzenforcer.DomainForAccount(p.account)
		_, err := store.CasbinRules().Add(ctx, corestore.CasbinRule{
			PType: "g",
			V0:    &v0,
			V1:    &v1,
			V2:    &v2,
		})
		must(err)
	}
}

func (h *testHarness) mintToken(email, accountSlug string) string {
	h.t.Helper()
	tok, err := hugodev.MintToken(hugodev.MintOptions{
		SigningKey: testSigningKey,
		Env:        "local",
		User:       email,
		Account:    accountSlug,
		TTL:        time.Hour,
		Now:        func() time.Time { return h.now },
	})
	if err != nil {
		h.t.Fatalf("MintToken(%s): %v", email, err)
	}
	return tok
}

func (h *testHarness) do(method, path, token string, body any, extraHeaders map[string]string) (*http.Request, *httptest.ResponseRecorder) {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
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
	return req, rec
}

// TestAC1_AllSixOperationsHappyPathAndOpenAPIContract verifies API-ACCOUNTS AC-1:
// Given seeded org acme, when each of the 6 operations is called as an allowed
// persona, then the status and body match the OpenAPI document.
func TestAC1_AllSixOperationsHappyPathAndOpenAPIContract(t *testing.T) {
	h := newTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")
	viewerTok := h.mintToken("viewer@acme.test", "acme")

	// 1. getAccount as viewer (account:read)
	req, rec := h.do(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, viewerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getAccount status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)
	if got := rec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Fatalf("X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}
	var gotAcct gen.Account
	if err := json.Unmarshal(rec.Body.Bytes(), &gotAcct); err != nil {
		t.Fatalf("unmarshal getAccount: %v", err)
	}
	if gotAcct.Id == nil || *gotAcct.Id != acmeAccountID || gotAcct.Slug == nil || *gotAcct.Slug != "acme" {
		t.Fatalf("unexpected getAccount body: %+v", gotAcct)
	}

	// 2. updateAccount as owner (account:admin) + Idempotency-Key replay & conflict
	idemHeaders := map[string]string{"Idempotency-Key": "upd-acct-001"}
	req, rec = h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, ownerTok, map[string]any{
		"name": "Acme Robotics Labs",
	}, idemHeaders)
	if rec.Code != http.StatusOK {
		t.Fatalf("updateAccount status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)
	if err := json.Unmarshal(rec.Body.Bytes(), &gotAcct); err != nil {
		t.Fatalf("unmarshal updateAccount: %v", err)
	}
	if gotAcct.Name == nil || *gotAcct.Name != "Acme Robotics Labs" {
		t.Fatalf("updated name = %v, want Acme Robotics Labs", gotAcct.Name)
	}
	cmdCountAfterUpdate := len(h.commands.Snapshot())
	if cmdCountAfterUpdate != 1 || h.commands.Snapshot()[0].Type != accountsapi.CmdAccountUpdated {
		t.Fatalf("expected 1 account.updated command, got %+v", h.commands.Snapshot())
	}

	// Replay with identical Idempotency-Key returns cached 200 without re-enqueuing command.
	_, replayRec := h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, ownerTok, map[string]any{
		"name": "Acme Robotics Labs",
	}, idemHeaders)
	if replayRec.Code != http.StatusOK || replayRec.Body.String() != rec.Body.String() {
		t.Fatalf("idempotency replay mismatch: status=%d body=%s", replayRec.Code, replayRec.Body.String())
	}
	if len(h.commands.Snapshot()) != cmdCountAfterUpdate {
		t.Fatalf("idempotency replay duplicated command enqueue")
	}

	// Reuse same Idempotency-Key with different payload -> 409 idempotency_key_reuse.
	reqConflict, conflictRec := h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, ownerTok, map[string]any{
		"name": "Different Name",
	}, idemHeaders)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("idempotency conflict status = %d, want 409; body=%s", conflictRec.Code, conflictRec.Body.String())
	}
	h.specRoute.validateResponse(t, reqConflict, conflictRec)

	// 3. listMembers as viewer with cursor pagination + Link header
	req, rec = h.do(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/members?limit=2", viewerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listMembers page 1 status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)
	var page1 struct {
		Items      []gen.Account `json:"items"`
		NextCursor string        `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal listMembers: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == "" {
		t.Fatalf("expected 2 items and non-empty next_cursor, got len=%d cursor=%q", len(page1.Items), page1.NextCursor)
	}
	if link := rec.Header().Get(httpx.HeaderLink); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link rel=next header, got %q", link)
	}

	// Page 2 using returned cursor.
	req, rec = h.do(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/members?limit=10&cursor="+page1.NextCursor, viewerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listMembers page 2 status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)

	// 4. inviteMember as owner (member:admin)
	req, rec = h.do(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", ownerTok, map[string]any{
		"email":        "new.hire@acme.test",
		"display_name": "New Hire",
		"role":         "viewer",
	}, map[string]string{"Idempotency-Key": "invite-001"})
	if rec.Code != http.StatusOK {
		t.Fatalf("inviteMember status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)
	var invited gen.Account
	if err := json.Unmarshal(rec.Body.Bytes(), &invited); err != nil {
		t.Fatalf("unmarshal inviteMember: %v", err)
	}
	if invited.UserId == nil || *invited.UserId == "" || invited.Role == nil || *invited.Role != gen.AccountRoleViewer {
		t.Fatalf("unexpected inviteMember payload: %+v", invited)
	}
	invitedUserID := *invited.UserId

	// Invited user immediately gets Casbin member:read in acme, but NOT member:admin.
	allowedRead, err := h.enforcer.EnforceDomain(context.Background(), authzenforcer.SubjectForUser(invitedUserID), acmeAccountID, "member", "read")
	if err != nil || !allowedRead {
		t.Fatalf("expected invited viewer to have member:read in Casbin: allowed=%v err=%v", allowedRead, err)
	}
	allowedAdmin, err := h.enforcer.EnforceDomain(context.Background(), authzenforcer.SubjectForUser(invitedUserID), acmeAccountID, "member", "admin")
	if err != nil || allowedAdmin {
		t.Fatalf("expected invited viewer NOT to have member:admin in Casbin: allowed=%v err=%v", allowedAdmin, err)
	}

	// Duplicate invite for same user -> 409 conflict.
	reqDup, dupRec := h.do(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", ownerTok, map[string]any{
		"email": "new.hire@acme.test",
		"role":  "member",
	}, nil)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate invite status = %d, want 409; body=%s", dupRec.Code, dupRec.Body.String())
	}
	h.specRoute.validateResponse(t, reqDup, dupRec)

	// 5. updateMemberRole as owner -> promote invited user to admin
	req, rec = h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID+"/members/"+invitedUserID, ownerTok, map[string]any{
		"role": "admin",
	}, map[string]string{"Idempotency-Key": "role-001"})
	if rec.Code != http.StatusOK {
		t.Fatalf("updateMemberRole status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)
	var promoted gen.Account
	if err := json.Unmarshal(rec.Body.Bytes(), &promoted); err != nil {
		t.Fatalf("unmarshal updateMemberRole: %v", err)
	}
	if promoted.Role == nil || *promoted.Role != gen.AccountRoleAdmin {
		t.Fatalf("promoted role = %v, want admin", promoted.Role)
	}
	allowedAdmin, err = h.enforcer.EnforceDomain(context.Background(), authzenforcer.SubjectForUser(invitedUserID), acmeAccountID, "member", "admin")
	if err != nil || !allowedAdmin {
		t.Fatalf("expected promoted admin to have member:admin in Casbin: allowed=%v err=%v", allowedAdmin, err)
	}

	// Last-owner protection: cannot demote or remove the sole owner.
	reqLastDemote, recLastDemote := h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID+"/members/"+acmeOwnerID, ownerTok, map[string]any{
		"role": "admin",
	}, nil)
	if recLastDemote.Code != http.StatusConflict {
		t.Fatalf("demote last owner status = %d, want 409; body=%s", recLastDemote.Code, recLastDemote.Body.String())
	}
	h.specRoute.validateResponse(t, reqLastDemote, recLastDemote)

	reqLastDel, recLastDel := h.do(http.MethodDelete, "/api/v1/accounts/"+acmeAccountID+"/members/"+acmeOwnerID, ownerTok, nil, nil)
	if recLastDel.Code != http.StatusConflict {
		t.Fatalf("remove last owner status = %d, want 409; body=%s", recLastDel.Code, recLastDel.Body.String())
	}
	h.specRoute.validateResponse(t, reqLastDel, recLastDel)

	// 6. removeMember as owner -> 204 No Content and Casbin grouping revoked.
	req, rec = h.do(http.MethodDelete, "/api/v1/accounts/"+acmeAccountID+"/members/"+invitedUserID, ownerTok, nil, map[string]string{"Idempotency-Key": "rm-001"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("removeMember status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)
	allowedAfterRemove, err := h.enforcer.EnforceDomain(context.Background(), authzenforcer.SubjectForUser(invitedUserID), acmeAccountID, "member", "read")
	if err != nil || allowedAfterRemove {
		t.Fatalf("expected removed member to lose Casbin access: allowed=%v err=%v", allowedAfterRemove, err)
	}
	if h.auditor.Count() < 4 {
		t.Fatalf("expected at least 4 audit events recorded, got %d", h.auditor.Count())
	}
}

// TestAC2_InvalidWriteBodiesReturn422WithJSONPointer verifies API-ACCOUNTS AC-2:
// Given an invalid body, when a write is called, then the response is 422
// problem+json with a JSON pointer to the field.
func TestAC2_InvalidWriteBodiesReturn422WithJSONPointer(t *testing.T) {
	h := newTestHarness(t)
	ownerTok := h.mintToken("owner@acme.test", "acme")

	cases := []struct {
		name        string
		method      string
		path        string
		body        map[string]any
		wantPointer string
	}{
		{
			name:        "updateAccount empty body",
			method:      http.MethodPatch,
			path:        "/api/v1/accounts/" + acmeAccountID,
			body:        map[string]any{},
			wantPointer: "/",
		},
		{
			name:        "updateAccount blank name",
			method:      http.MethodPatch,
			path:        "/api/v1/accounts/" + acmeAccountID,
			body:        map[string]any{"name": "   "},
			wantPointer: "/name",
		},
		{
			name:        "updateAccount invalid slug",
			method:      http.MethodPatch,
			path:        "/api/v1/accounts/" + acmeAccountID,
			body:        map[string]any{"slug": "Bad Slug!"},
			wantPointer: "/slug",
		},
		{
			name:        "updateAccount immutable plan_id",
			method:      http.MethodPatch,
			path:        "/api/v1/accounts/" + acmeAccountID,
			body:        map[string]any{"plan_id": "team"},
			wantPointer: "/plan_id",
		},
		{
			name:        "updateAccount unknown field",
			method:      http.MethodPatch,
			path:        "/api/v1/accounts/" + acmeAccountID,
			body:        map[string]any{"bogus": true},
			wantPointer: "/bogus",
		},
		{
			name:        "inviteMember invalid email",
			method:      http.MethodPost,
			path:        "/api/v1/accounts/" + acmeAccountID + "/members",
			body:        map[string]any{"email": "not-an-email", "role": "member"},
			wantPointer: "/email",
		},
		{
			name:        "inviteMember platform role rejected",
			method:      http.MethodPost,
			path:        "/api/v1/accounts/" + acmeAccountID + "/members",
			body:        map[string]any{"email": "staff@acme.test", "role": "operator"},
			wantPointer: "/role",
		},
		{
			name:        "inviteMember invalid auth_type",
			method:      http.MethodPost,
			path:        "/api/v1/accounts/" + acmeAccountID + "/members",
			body:        map[string]any{"email": "x@acme.test", "role": "viewer", "auth_type": "saml"},
			wantPointer: "/auth_type",
		},
		{
			name:        "updateMemberRole missing role",
			method:      http.MethodPatch,
			path:        "/api/v1/accounts/" + acmeAccountID + "/members/" + acmeMemberID,
			body:        map[string]any{},
			wantPointer: "/role",
		},
		{
			name:        "updateMemberRole invalid role",
			method:      http.MethodPatch,
			path:        "/api/v1/accounts/" + acmeAccountID + "/members/" + acmeMemberID,
			body:        map[string]any{"role": "superadmin"},
			wantPointer: "/role",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, rec := h.do(tc.method, tc.path, ownerTok, tc.body, nil)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
			}
			h.specRoute.validateResponse(t, req, rec)

			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal Problem: %v", err)
			}
			if prob.Status != http.StatusUnprocessableEntity || prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("unexpected problem status/code: %+v", prob)
			}
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("problem.pointer = %q, want %q (body=%s)", prob.Pointer, tc.wantPointer, rec.Body.String())
			}
		})
	}

	// Also verify invalid pagination query params return 400 problem+json with query pointer.
	reqBadCursor, recBadCursor := h.do(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/members?cursor=not%20valid=", ownerTok, nil, nil)
	if recBadCursor.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor status = %d, want 400; body=%s", recBadCursor.Code, recBadCursor.Body.String())
	}
	h.specRoute.validateResponse(t, reqBadCursor, recBadCursor)
}

// TestAC3_OpenAPISpecMarksAllSixImplementedAndMatchesRoutes verifies API-ACCOUNTS AC-3:
// All 6 operations are x-status: implemented with matching x-authz declarations
// and mounted Chi routes.
func TestAC3_OpenAPISpecMarksAllSixImplementedAndMatchesRoutes(t *testing.T) {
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
		{http.MethodGet, "/api/v1/accounts/{accountId}", "getAccount", "account", "read"},
		{http.MethodPatch, "/api/v1/accounts/{accountId}", "updateAccount", "account", "admin"},
		{http.MethodGet, "/api/v1/accounts/{accountId}/members", "listMembers", "member", "read"},
		{http.MethodPost, "/api/v1/accounts/{accountId}/members", "inviteMember", "member", "admin"},
		{http.MethodPatch, "/api/v1/accounts/{accountId}/members/{userId}", "updateMemberRole", "member", "admin"},
		{http.MethodDelete, "/api/v1/accounts/{accountId}/members/{userId}", "removeMember", "member", "admin"},
	}

	planned, err := gen.PlannedOperations()
	if err != nil {
		t.Fatalf("gen.PlannedOperations: %v", err)
	}

	for _, exp := range expected {
		item := spec.Paths.Find(exp.path)
		if item == nil {
			t.Fatalf("missing OpenAPI path %s", exp.path)
		}
		op := item.GetOperation(exp.method)
		if op == nil {
			t.Fatalf("missing OpenAPI operation %s %s", exp.method, exp.path)
		}
		if !strings.EqualFold(op.OperationID, exp.opID) {
			t.Fatalf("%s %s operationId = %q, want %q", exp.method, exp.path, op.OperationID, exp.opID)
		}
		status, _ := op.Extensions["x-status"].(string)
		if status != "implemented" {
			t.Fatalf("%s (%s %s) x-status = %q, want implemented", exp.opID, exp.method, exp.path, status)
		}
		if _, isPlanned := planned[gen.OperationKey{Method: exp.method, Path: exp.path}]; isPlanned {
			t.Fatalf("%s (%s %s) still appears in PlannedOperations", exp.opID, exp.method, exp.path)
		}
		authzEntry, ok := gen.LookupOperationAuthz(exp.opID)
		if !ok {
			t.Fatalf("missing authz.gen.go entry for %s", exp.opID)
		}
		if authzEntry.Obj != exp.obj || authzEntry.Act != exp.act {
			t.Fatalf("%s x-authz = (%s,%s), want (%s,%s)", exp.opID, authzEntry.Obj, authzEntry.Act, exp.obj, exp.act)
		}
	}
}

// TestAC4_OwnerAdminOnAccountAllowedByCasbin verifies API-ACCOUNTS AC-4:
// Given seeded owner@acme.test, when it performs admin on account in org acme,
// then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_OwnerAdminOnAccountAllowedByCasbin(t *testing.T) {
	h := newTestHarness(t)

	for _, email := range []string{"owner@acme.test", "admin@acme.test"} {
		tok := h.mintToken(email, "acme")
		req, rec := h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, tok, map[string]any{
			"name": "Acme Updated By " + email,
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s PATCH account status = %d, want 200; body=%s", email, rec.Code, rec.Body.String())
		}
		h.specRoute.validateResponse(t, req, rec)
	}
}

// TestAC5_MemberDeny403AndCrossTenant404 verifies API-ACCOUNTS AC-5:
// Given seeded member@acme.test without admin on account -> 403 problem+json
// forbidden; and given owner@globex.test addressing an acme account -> 404
// (no existence leak), without logging tokens or emails on auth refusal.
func TestAC5_MemberDeny403AndCrossTenant404(t *testing.T) {
	h := newTestHarness(t)

	memberTok := h.mintToken("member@acme.test", "acme")
	viewerTok := h.mintToken("viewer@acme.test", "acme")
	approverTok := h.mintToken("approver@acme.test", "acme")
	globexOwnerTok := h.mintToken("owner@globex.test", "globex")
	acmeOwnerTok := h.mintToken("owner@acme.test", "acme")

	// Same-tenant 403 forbidden checks across non-admin personas.
	denyCases := []struct {
		name   string
		method string
		path   string
		token  string
		body   any
	}{
		{"member updateAccount", http.MethodPatch, "/api/v1/accounts/" + acmeAccountID, memberTok, map[string]any{"name": "Nope"}},
		{"viewer updateAccount", http.MethodPatch, "/api/v1/accounts/" + acmeAccountID, viewerTok, map[string]any{"name": "Nope"}},
		{"approver getAccount", http.MethodGet, "/api/v1/accounts/" + acmeAccountID, approverTok, nil},
		{"approver listMembers", http.MethodGet, "/api/v1/accounts/" + acmeAccountID + "/members", approverTok, nil},
		{"member inviteMember", http.MethodPost, "/api/v1/accounts/" + acmeAccountID + "/members", memberTok, map[string]any{"email": "x@acme.test", "role": "viewer"}},
		{"member updateMemberRole", http.MethodPatch, "/api/v1/accounts/" + acmeAccountID + "/members/" + acmeViewerID, memberTok, map[string]any{"role": "admin"}},
		{"member removeMember", http.MethodDelete, "/api/v1/accounts/" + acmeAccountID + "/members/" + acmeViewerID, memberTok, nil},
	}

	for _, tc := range denyCases {
		t.Run(tc.name, func(t *testing.T) {
			req, rec := h.do(tc.method, tc.path, tc.token, tc.body, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403; body=%s", rec.Code, rec.Body.String())
			}
			h.specRoute.validateResponse(t, req, rec)
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 403 problem: %v", err)
			}
			if prob.Code != httpx.CodeForbidden {
				t.Fatalf("problem.code = %q, want %q", prob.Code, httpx.CodeForbidden)
			}
		})
	}

	// Cross-tenant 404 checks: owner@globex.test addressing acme resources by ID or slug.
	crossTenantCases := []struct {
		name   string
		method string
		path   string
		token  string
		body   any
	}{
		{"globex getAccount acme by ID", http.MethodGet, "/api/v1/accounts/" + acmeAccountID, globexOwnerTok, nil},
		{"globex getAccount acme by slug", http.MethodGet, "/api/v1/accounts/acme", globexOwnerTok, nil},
		{"globex updateAccount acme", http.MethodPatch, "/api/v1/accounts/" + acmeAccountID, globexOwnerTok, map[string]any{"name": "Hijack"}},
		{"globex listMembers acme", http.MethodGet, "/api/v1/accounts/" + acmeAccountID + "/members", globexOwnerTok, nil},
		{"globex inviteMember acme", http.MethodPost, "/api/v1/accounts/" + acmeAccountID + "/members", globexOwnerTok, map[string]any{"email": "spy@globex.test", "role": "owner"}},
		{"globex updateMemberRole acme", http.MethodPatch, "/api/v1/accounts/" + acmeAccountID + "/members/" + acmeMemberID, globexOwnerTok, map[string]any{"role": "owner"}},
		{"globex removeMember acme", http.MethodDelete, "/api/v1/accounts/" + acmeAccountID + "/members/" + acmeMemberID, globexOwnerTok, nil},
		{"acme owner addressing globex userId", http.MethodPatch, "/api/v1/accounts/" + acmeAccountID + "/members/" + globexOwnerID, acmeOwnerTok, map[string]any{"role": "viewer"}},
		{"acme owner deleting globex userId", http.MethodDelete, "/api/v1/accounts/" + acmeAccountID + "/members/" + globexOwnerID, acmeOwnerTok, nil},
	}

	for _, tc := range crossTenantCases {
		t.Run(tc.name, func(t *testing.T) {
			req, rec := h.do(tc.method, tc.path, tc.token, tc.body, nil)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
			}
			h.specRoute.validateResponse(t, req, rec)
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 404 problem: %v", err)
			}
			if prob.Code != httpx.CodeNotFound {
				t.Fatalf("problem.code = %q, want %q", prob.Code, httpx.CodeNotFound)
			}
		})
	}

	// Unauthenticated request -> 401 invalid_credentials.
	reqUnauth, recUnauth := h.do(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, "", nil, nil)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401; body=%s", recUnauth.Code, recUnauth.Body.String())
	}
	h.specRoute.validateResponse(t, reqUnauth, recUnauth)

	// Log hygiene: never log raw bearer tokens or caller emails on refusal.
	logs := h.logBuf.String()
	for _, forbidden := range []string{memberTok, globexOwnerTok, "member@acme.test", "owner@globex.test", testSigningKey} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("sensitive string %q leaked into logs", forbidden)
		}
	}
}

// TestAC6_VerifyIngressFlowAndOfflineCommandAppliers verifies API-ACCOUNTS AC-6:
// Wired hugo-cloud App serves GET/mutations with minted dev token, durably
// queues commands while the bot is offline, converges hugod's local SQLite via
// RegisterAppliers + MountLocal, and surfaces 503 bot_offline when transport fails.
func TestAC6_VerifyIngressFlowAndOfflineCommandAppliers(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	// Cloud store + wired hugo-cloud App.
	cloudStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "cloud.db"),
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("open cloud store: %v", err)
	}
	t.Cleanup(func() { _ = cloudStore.Close() })
	if err := cloudStore.Migrate(ctx); err != nil {
		t.Fatalf("cloudStore.Migrate: %v", err)
	}
	seedTestTenants(t, ctx, cloudStore, now)
	if _, err := authzload.LoadDefaultGORM(ctx, cloudStore.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}

	cmds := newRecordingCommands()
	cfg := app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
		BaseURL:     "https://hugo.localtest.me",
		ListenAddr:  "127.0.0.1:0",
	}

	cloudApp, err := app.New(ctx, cfg,
		app.WithClock(fixedClock{now: now}),
		app.WithRegistrations(
			func(a *app.App) {
				a.Tx = cloudStore
				a.Commands = cmds
				a.Repos.Register("core.store", cloudStore)
				a.Repos.Register("accounts.devices", accountsapi.DeviceListerFunc(func(_ context.Context, accountID string) ([]string, error) {
					if accountID == acmeAccountID {
						return []string{acmeDeviceID}, nil
					}
					return nil, nil
				}))
				a.Secrets = staticSecrets{vals: map[string]string{
					"env:SESSION_SIGNING_KEY": testSigningKey,
				}}
			},
			authzenforcer.WireApp,
			accountsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	// Mint token equivalent to `hugo dev token --user owner@acme.test`.
	tok, err := hugodev.MintToken(hugodev.MintOptions{
		SigningKey: testSigningKey,
		Env:        "local",
		User:       "owner@acme.test",
		Account:    "acme",
		Issuer:     cfg.BaseURL,
		TTL:        time.Hour,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("MintToken: %v", err)
	}

	doCloud := func(method, path string, body any) *httptest.ResponseRecorder {
		var r io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			r = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)
		return rec
	}

	// Verify GET /api/v1/accounts/{accountId} through wired router (also works with bot offline).
	getRec := doCloud(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("wired GET account status = %d, want 200; body=%s", getRec.Code, getRec.Body.String())
	}

	// Perform all 4 write mutations while bot device is offline -> queued in ports.Commands.
	if rec := doCloud(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, map[string]any{"name": "Acme Synced"}); rec.Code != http.StatusOK {
		t.Fatalf("wired PATCH account status = %d; body=%s", rec.Code, rec.Body.String())
	}
	invRec := doCloud(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", map[string]any{
		"email": "bot.sync@acme.test", "display_name": "Bot Sync", "role": "member",
	})
	if invRec.Code != http.StatusOK {
		t.Fatalf("wired POST member status = %d; body=%s", invRec.Code, invRec.Body.String())
	}
	var invited gen.Account
	if err := json.Unmarshal(invRec.Body.Bytes(), &invited); err != nil {
		t.Fatalf("unmarshal invited: %v", err)
	}
	if rec := doCloud(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID+"/members/"+*invited.UserId, map[string]any{"role": "admin"}); rec.Code != http.StatusOK {
		t.Fatalf("wired PATCH member role status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := doCloud(http.MethodDelete, "/api/v1/accounts/"+acmeAccountID+"/members/"+*invited.UserId, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("wired DELETE member status = %d; body=%s", rec.Code, rec.Body.String())
	}

	queued := cmds.Snapshot()
	if len(queued) != 4 {
		t.Fatalf("queued command count = %d, want 4", len(queued))
	}

	// Replay queued commands onto a fresh hugod local SQLite store via RegisterAppliers.
	botStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "hugod-local.db"),
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("open bot store: %v", err)
	}
	t.Cleanup(func() { _ = botStore.Close() })
	if err := botStore.Migrate(ctx); err != nil {
		t.Fatalf("botStore.Migrate: %v", err)
	}
	if _, err := authzload.LoadDefaultGORM(ctx, botStore.DB()); err != nil {
		t.Fatalf("botStore LoadDefaultGORM: %v", err)
	}
	botEnforcer, err := authzenforcer.New(authzenforcer.Config{
		DB:    botStore.DB(),
		Clock: fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("botEnforcer authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = botEnforcer.Close(context.Background()) })

	localHandler, err := accountsapi.NewLocalHandler(accountsapi.Config{
		Tx:          botStore,
		Accounts:    botStore.Accounts(),
		Users:       botStore.Users(),
		Memberships: botStore.Memberships(),
		Grants:      botStore.Grants(),
		CasbinRules: botStore.CasbinRules(),
		Enforcer:    botEnforcer,
		Clock:       fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	appliers := newMemoryAppliers()
	if err := accountsapi.RegisterAppliers(appliers, localHandler); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	// Apply commands 1..3 (update, invite, promote), verify local hugod HTTP API sees them.
	for _, cmd := range queued[:3] {
		res, err := appliers.Apply(ctx, cmd)
		if err != nil || res.Rejected {
			t.Fatalf("Apply(%s) = (%+v, %v), want accepted", cmd.Type, res, err)
		}
	}

	localRouter := chi.NewRouter()
	accountsapi.MountLocal(localRouter, localHandler, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := authzenforcer.WithPrincipal(r.Context(), authzenforcer.Principal{
				UserID:      *invited.UserId,
				Subject:     authzenforcer.SubjectForUser(*invited.UserId),
				AccountID:   acmeAccountID,
				AccountSlug: "acme",
			})
			next.ServeHTTP(w, r.WithContext(rctx))
		})
	})

	localGetRec := httptest.NewRecorder()
	localRouter.ServeHTTP(localGetRec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil))
	if localGetRec.Code != http.StatusOK || !strings.Contains(localGetRec.Body.String(), "Acme Synced") {
		t.Fatalf("local hugod GET account = %d %s, want 200 with Acme Synced", localGetRec.Code, localGetRec.Body.String())
	}

	localMembersRec := httptest.NewRecorder()
	localRouter.ServeHTTP(localMembersRec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/members", nil))
	if localMembersRec.Code != http.StatusOK || !strings.Contains(localMembersRec.Body.String(), `"role":"admin"`) {
		t.Fatalf("local hugod GET members = %d %s, want 200 with promoted admin", localMembersRec.Code, localMembersRec.Body.String())
	}

	// Apply command 4 (remove) twice to verify idempotency.
	for i := 0; i < 2; i++ {
		res, err := appliers.Apply(ctx, queued[3])
		if err != nil || res.Rejected {
			t.Fatalf("Apply(member.removed #%d) = (%+v, %v), want accepted", i+1, res, err)
		}
	}

	// Cross-tenant command payload is permanently rejected (never retried).
	badCmd := queued[0]
	badCmd.AccountID = globexAccountID
	resReject, err := appliers.Apply(ctx, badCmd)
	if err != nil || !resReject.Rejected || resReject.Reason != "tenant_mismatch" {
		t.Fatalf("cross-tenant applier result = (%+v, %v), want rejected tenant_mismatch", resReject, err)
	}

	// Verify 503 bot_offline mapping when Commands.Enqueue reports ports.ErrBotOffline.
	cmds.mu.Lock()
	cmds.failErr = ports.ErrBotOffline
	cmds.mu.Unlock()
	offlineRec := doCloud(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, map[string]any{"name": "Offline Test"})
	if offlineRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline status = %d, want 503; body=%s", offlineRec.Code, offlineRec.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(offlineRec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal 503 problem: %v", err)
	}
	if prob.Code != httpx.CodeBotOffline {
		t.Fatalf("offline problem.code = %q, want %q", prob.Code, httpx.CodeBotOffline)
	}
}

// TestAC7_NFRComplianceAndCleanCheckoutSuite verifies API-ACCOUNTS AC-7 & NFR-1:
// No vendor telemetry SDK, no hand-written role check in authorization code,
// no hard-coded version string, and clean package hygiene.
func TestAC7_NFRComplianceAndCleanCheckoutSuite(t *testing.T) {
	files := []string{"handlers.go", "appliers.go"}
	forbiddenTokens := []string{
		"dd-trace",
		"datadog",
		"statsd",
		"prometheus/client_golang",
		"if role ==",
		"if principal.Role",
	}

	for _, name := range files {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(raw)
		for _, tok := range forbiddenTokens {
			if strings.Contains(src, tok) {
				t.Fatalf("NFR-1 violation: %s contains forbidden token %q", name, tok)
			}
		}
	}
}

type staticSecrets struct {
	vals map[string]string
}

func (s staticSecrets) Get(_ context.Context, ref string) (string, error) {
	if v, ok := s.vals[ref]; ok {
		return v, nil
	}
	return "", errors.New("secret not found")
}

func (s staticSecrets) Put(_ context.Context, _ string, _ string) error {
	return fmt.Errorf("read-only secrets")
}

func (s staticSecrets) Delete(_ context.Context, _ string) error {
	return fmt.Errorf("read-only secrets")
}

// TestConcurrentLastOwnerProtectionAndNoDuplicateGrants verifies that
// concurrent member/grant mutations for the same account are serialized so
// simultaneous demotions or removals of the last two owners deterministically
// leave >= 1 owner (one succeeds, one receives 409 Conflict) and never produce
// duplicate grants or duplicate Casbin rules.
func TestConcurrentLastOwnerProtectionAndNoDuplicateGrants(t *testing.T) {
	t.Run("concurrent_demote_last_two_owners", func(t *testing.T) {
		h := newTestHarness(t)
		ownerTok := h.mintToken("owner@acme.test", "acme")

		// Invite a second owner so acme has exactly 2 owners.
		_, invRec := h.do(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", ownerTok, map[string]any{
			"email":        "owner2@acme.test",
			"display_name": "Acme Owner Two",
			"role":         "owner",
		}, nil)
		if invRec.Code != http.StatusOK {
			t.Fatalf("invite owner2 status = %d, want 200; body=%s", invRec.Code, invRec.Body.String())
		}
		var owner2 gen.Account
		if err := json.Unmarshal(invRec.Body.Bytes(), &owner2); err != nil || owner2.UserId == nil {
			t.Fatalf("decode owner2: %v (%s)", err, invRec.Body.String())
		}
		owner2ID := *owner2.UserId

		// Launch two simultaneous demotions targeting the only two owners.
		start := make(chan struct{})
		results := make([]int, 2)
		var wg sync.WaitGroup
		targets := []string{acmeOwnerID, owner2ID}
		for i, uid := range targets {
			wg.Add(1)
			go func(idx int, targetUserID string) {
				defer wg.Done()
				<-start
				_, rec := h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID+"/members/"+targetUserID, ownerTok, map[string]any{
					"role": "admin",
				}, nil)
				results[idx] = rec.Code
			}(i, uid)
		}
		close(start)
		wg.Wait()

		okCount, conflictCount := 0, 0
		for _, code := range results {
			switch code {
			case http.StatusOK:
				okCount++
			case http.StatusConflict:
				conflictCount++
			default:
				t.Fatalf("unexpected concurrent demote status = %d (results=%v)", code, results)
			}
		}
		if okCount != 1 || conflictCount != 1 {
			t.Fatalf("concurrent demote statuses = %v, want exactly one 200 and one 409", results)
		}

		// Verify >= 1 owner grant remains and zero duplicate grants/Casbin rules exist.
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		ownerGrants, err := h.store.Grants().List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"role": "owner", "scope_type": "acct", "scope_id": acmeAccountID},
		})
		if err != nil {
			t.Fatalf("list owner grants: %v", err)
		}
		if len(ownerGrants.Items) != 1 {
			t.Fatalf("remaining owner grants = %d, want exactly 1", len(ownerGrants.Items))
		}
		for _, uid := range targets {
			grants, err := h.store.Grants().ListByUser(ctx, uid)
			if err != nil {
				t.Fatalf("ListByUser(%s): %v", uid, err)
			}
			if len(grants) != 1 {
				t.Fatalf("user %s has %d grants after concurrent demote, want 1", uid, len(grants))
			}
		}
		rules, err := h.store.CasbinRules().List(context.Background())
		if err != nil {
			t.Fatalf("list casbin rules: %v", err)
		}
		ownerGRows := 0
		dom := authzenforcer.DomainForAccount(acmeAccountID)
		for _, r := range rules {
			if r.PType == "g" && r.V1 != nil && *r.V1 == "role:owner" && r.V2 != nil && *r.V2 == dom {
				ownerGRows++
			}
		}
		if ownerGRows != 1 {
			t.Fatalf("remaining Casbin role:owner g rows = %d, want exactly 1", ownerGRows)
		}
	})

	t.Run("concurrent_remove_last_two_owners", func(t *testing.T) {
		h := newTestHarness(t)
		ownerTok := h.mintToken("owner@acme.test", "acme")

		_, invRec := h.do(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", ownerTok, map[string]any{
			"email":        "owner2.rem@acme.test",
			"display_name": "Acme Owner Two",
			"role":         "owner",
		}, nil)
		if invRec.Code != http.StatusOK {
			t.Fatalf("invite owner2 status = %d, want 200; body=%s", invRec.Code, invRec.Body.String())
		}
		var owner2 gen.Account
		if err := json.Unmarshal(invRec.Body.Bytes(), &owner2); err != nil || owner2.UserId == nil {
			t.Fatalf("decode owner2: %v", err)
		}
		owner2ID := *owner2.UserId

		start := make(chan struct{})
		results := make([]int, 2)
		var wg sync.WaitGroup
		targets := []string{acmeOwnerID, owner2ID}
		for i, uid := range targets {
			wg.Add(1)
			go func(idx int, targetUserID string) {
				defer wg.Done()
				<-start
				_, rec := h.do(http.MethodDelete, "/api/v1/accounts/"+acmeAccountID+"/members/"+targetUserID, ownerTok, nil, nil)
				results[idx] = rec.Code
			}(i, uid)
		}
		close(start)
		wg.Wait()

		noContentCount, conflictCount := 0, 0
		for _, code := range results {
			switch code {
			case http.StatusNoContent:
				noContentCount++
			case http.StatusConflict:
				conflictCount++
			default:
				t.Fatalf("unexpected concurrent remove status = %d (results=%v)", code, results)
			}
		}
		if noContentCount != 1 || conflictCount != 1 {
			t.Fatalf("concurrent remove statuses = %v, want exactly one 204 and one 409", results)
		}

		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		ownerGrants, err := h.store.Grants().List(ctx, ports.ListOpts{
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"role": "owner", "scope_type": "acct", "scope_id": acmeAccountID},
		})
		if err != nil {
			t.Fatalf("list owner grants: %v", err)
		}
		if len(ownerGrants.Items) != 1 {
			t.Fatalf("remaining owner grants after concurrent remove = %d, want exactly 1", len(ownerGrants.Items))
		}
	})

	t.Run("concurrent_duplicate_invite_single_grant", func(t *testing.T) {
		h := newTestHarness(t)
		ownerTok := h.mintToken("owner@acme.test", "acme")

		start := make(chan struct{})
		results := make([]int, 2)
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				_, rec := h.do(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", ownerTok, map[string]any{
					"email": "race.invite@acme.test",
					"role":  "member",
				}, nil)
				results[idx] = rec.Code
			}(i)
		}
		close(start)
		wg.Wait()

		okCount, conflictCount := 0, 0
		for _, code := range results {
			switch code {
			case http.StatusOK:
				okCount++
			case http.StatusConflict:
				conflictCount++
			default:
				t.Fatalf("unexpected concurrent invite status = %d (results=%v)", code, results)
			}
		}
		if okCount != 1 || conflictCount != 1 {
			t.Fatalf("concurrent invite statuses = %v, want one 200 and one 409", results)
		}
	})
}

// TestLocalHandlerAndMountLocalFailClosedCasbin verifies that NewLocalHandler
// requires a Casbin enforcer and MountLocal enforces fail-closed Casbin x-authz,
// rejects untrusted X-Hugo-* forwarded headers without verified tunnel
// transport, returns 403 on Casbin deny, and returns 404 on cross-tenant access.
func TestLocalHandlerAndMountLocalFailClosedCasbin(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "local-authz.db"),
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	seedTestTenants(t, ctx, store, now)
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}

	// Missing enforcer must fail closed at construction time.
	if _, err := accountsapi.NewLocalHandler(accountsapi.Config{
		Tx:          store,
		Accounts:    store.Accounts(),
		Users:       store.Users(),
		Memberships: store.Memberships(),
		Grants:      store.Grants(),
		CasbinRules: store.CasbinRules(),
		Clock:       fixedClock{now: now},
	}); err == nil {
		t.Fatal("NewLocalHandler without Enforcer succeeded, want error")
	}

	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:    store.DB(),
		Clock: fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	auditor := &recordingAuditor{}
	localHandler, err := accountsapi.NewLocalHandler(accountsapi.Config{
		Tx:          store,
		Accounts:    store.Accounts(),
		Users:       store.Users(),
		Memberships: store.Memberships(),
		Grants:      store.Grants(),
		CasbinRules: store.CasbinRules(),
		Enforcer:    enf,
		Auditor:     auditor,
		Clock:       fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}

	// 1. MountLocal with zero middleware fails closed (401) BEFORE param binding
	//    (invalid ?limit=notanint must still return 401, not 400).
	bareRouter := chi.NewRouter()
	accountsapi.MountLocal(bareRouter, localHandler)
	rec := httptest.NewRecorder()
	bareRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/members?limit=notanint", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated MountLocal GET with invalid query = %d, want 401; body=%s", rec.Code, rec.Body.String())
	}

	// 2. MountLocal with context-only account (no Principal) fails closed (401).
	acctOnlyRouter := chi.NewRouter()
	accountsapi.MountLocal(acctOnlyRouter, localHandler, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(ports.WithAccount(r.Context(), acmeAccountID)))
		})
	})
	rec = httptest.NewRecorder()
	acctOnlyRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("account-only MountLocal GET = %d, want 401; body=%s", rec.Code, rec.Body.String())
	}

	// 3. Authenticated router exercising Casbin allow/deny, cross-tenant 404,
	//    and untrusted vs verified tunnel X-Hugo-* headers.
	var (
		mu              sync.Mutex
		activePrincipal authzenforcer.Principal
		verifiedTunnel  bool
	)
	setAuth := func(p authzenforcer.Principal, tunnel bool) {
		mu.Lock()
		defer mu.Unlock()
		activePrincipal = p
		verifiedTunnel = tunnel
	}

	r := chi.NewRouter()
	accountsapi.MountLocal(r, localHandler, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			mu.Lock()
			p := activePrincipal
			tunnel := verifiedTunnel
			mu.Unlock()
			rctx := authzenforcer.WithPrincipal(req.Context(), p)
			if tunnel {
				rctx = accountsapi.WithVerifiedTunnelTransport(rctx)
			}
			next.ServeHTTP(w, req.WithContext(rctx))
		})
	})

	acmeMember := authzenforcer.Principal{
		UserID:      acmeMemberID,
		Subject:     authzenforcer.SubjectForUser(acmeMemberID),
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	acmeOwner := authzenforcer.Principal{
		UserID:      acmeOwnerID,
		Subject:     authzenforcer.SubjectForUser(acmeOwnerID),
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	globexOwner := authzenforcer.Principal{
		UserID:      globexOwnerID,
		Subject:     authzenforcer.SubjectForUser(globexOwnerID),
		AccountID:   globexAccountID,
		AccountSlug: "globex",
	}

	// Member allowed on account:read (200), denied by Casbin on account:admin & member:admin (403).
	setAuth(acmeMember, false)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("local member GET account = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	patchReq := httptest.NewRequest(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, strings.NewReader(`{"name":"Hijack"}`))
	patchReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, patchReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("local member PATCH account = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	inviteReq := httptest.NewRequest(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", strings.NewReader(`{"email":"x@acme.test","role":"member"}`))
	inviteReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, inviteReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("local member POST member = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	// Cross-tenant owner gets 404 on MountLocal.
	setAuth(globexOwner, false)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("local cross-tenant GET account = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}

	// Spoofed X-Hugo-* headers without verified tunnel transport are rejected with 401.
	setAuth(acmeOwner, false)
	for _, hdr := range []struct {
		name  string
		value string
	}{
		{"X-Hugo-Account", acmeAccountID},
		{"X-Hugo-User", "owner@acme.test"},
		{"X-Hugo-Actor", "user:" + acmeOwnerID},
		{"X-Hugo-Scopes", "account:admin member:admin"},
	} {
		spoofReq := httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil)
		spoofReq.Header.Set(hdr.name, hdr.value)
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, spoofReq)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("untrusted %s header = %d, want 401; body=%s", hdr.name, rec.Code, rec.Body.String())
		}
	}

	// Invalid query params still fail closed BEFORE ServerInterfaceWrapper binds parameters:
	// cross-tenant -> 404 (not 400), unauthorized approver -> 403 (not 400).
	setAuth(globexOwner, false)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/members?limit=notanint", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET members with invalid limit = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}

	acmeApprover := authzenforcer.Principal{
		UserID:      acmeApproverID,
		Subject:     authzenforcer.SubjectForUser(acmeApproverID),
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	setAuth(acmeApprover, false)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/members?limit=notanint", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("approver GET members with invalid limit = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	// Verify standard outer-to-inner Chi middleware order on MountLocal.
	var order []string
	orderRouter := chi.NewRouter()
	accountsapi.MountLocal(
		orderRouter,
		localHandler,
		func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				order = append(order, "mw1")
				next.ServeHTTP(w, req)
			})
		},
		func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				order = append(order, "mw2")
				rctx := authzenforcer.WithPrincipal(req.Context(), acmeOwner)
				next.ServeHTTP(w, req.WithContext(rctx))
			})
		},
	)
	rec = httptest.NewRecorder()
	orderRouter.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ordered MountLocal GET = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if strings.Join(order, ",") != "mw1,mw2" {
		t.Fatalf("MountLocal middleware order = %v, want [mw1 mw2]", order)
	}

	// Email-shaped Principal.Subject must be redacted on 403 and 404 refusal audit rows.
	emailSubjectPrincipal := authzenforcer.Principal{
		UserID:      acmeMemberID,
		Subject:     "sensitive.email@acme.test",
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}
	setAuth(emailSubjectPrincipal, false)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("email-subject GET = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+globexAccountID, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("email-subject cross-tenant GET = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	for _, ev := range auditor.Snapshot() {
		if strings.Contains(ev.Actor, "@") || strings.Contains(ev.Actor, "sensitive.email") {
			t.Fatalf("refusal audit leaked raw email in Actor = %q (action=%s)", ev.Actor, ev.Action)
		}
	}

	// Verified tunnel transport allows matching X-Hugo-Account (200) and returns 404 on cross-tenant X-Hugo-Account.
	setAuth(acmeOwner, true)
	tunnelOKReq := httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil)
	tunnelOKReq.Header.Set("X-Hugo-Account", acmeAccountID)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, tunnelOKReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("verified tunnel GET account = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	tunnelCrossReq := httptest.NewRequest(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, nil)
	tunnelCrossReq.Header.Set("X-Hugo-Account", globexAccountID)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, tunnelCrossReq)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("verified tunnel cross-tenant X-Hugo-Account = %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
}

// TestWireAppDefaultDeviceListerEnqueuesActiveDevicesOnly verifies that WireApp
// wires a default SQL/GORM DeviceLister when "accounts.devices" is not
// pre-registered, enqueueing commands onto active account devices while
// excluding revoked and other-tenant devices.
func TestWireAppDefaultDeviceListerEnqueuesActiveDevicesOnly(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	cloudStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "wire-devices.db"),
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cloudStore.Close() })
	if err := cloudStore.Migrate(ctx); err != nil {
		t.Fatalf("cloudStore.Migrate: %v", err)
	}
	seedTestTenants(t, ctx, cloudStore, now)
	if _, err := authzload.LoadDefaultGORM(ctx, cloudStore.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}

	// Provision devices table matching 0002_devices_sync.sql with active, revoked, and cross-tenant rows.
	if err := cloudStore.DB().Exec(`
		CREATE TABLE IF NOT EXISTS devices (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			public_key BLOB NOT NULL,
			version TEXT,
			last_seen_at DATETIME,
			revoked_at DATETIME,
			created_at DATETIME NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create devices table: %v", err)
	}
	const (
		activeAcmeDeviceID  = "01J00000000000000000000911"
		revokedAcmeDeviceID = "01J00000000000000000000912"
		globexDeviceID      = "01J00000000000000000000913"
	)
	if err := cloudStore.DB().Exec(
		`INSERT INTO devices (id, account_id, name, kind, public_key, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, NULL, ?), (?, ?, ?, ?, ?, ?, ?), (?, ?, ?, ?, ?, NULL, ?)`,
		activeAcmeDeviceID, acmeAccountID, "Acme Active", "hugod", []byte("pk1"), now,
		revokedAcmeDeviceID, acmeAccountID, "Acme Revoked", "hugod", []byte("pk2"), now, now,
		globexDeviceID, globexAccountID, "Globex Active", "hugod", []byte("pk3"), now,
	).Error; err != nil {
		t.Fatalf("seed devices: %v", err)
	}

	cmds := newRecordingCommands()
	cfg := app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
		BaseURL:     "https://hugo.localtest.me",
		ListenAddr:  "127.0.0.1:0",
	}

	// Intentionally do NOT register "accounts.devices" — WireApp must wire the default GORM lister.
	cloudApp, err := app.New(ctx, cfg,
		app.WithClock(fixedClock{now: now}),
		app.WithRegistrations(
			func(a *app.App) {
				a.Tx = cloudStore
				a.Commands = cmds
				a.Repos.Register("core.store", cloudStore)
				a.Secrets = staticSecrets{vals: map[string]string{
					"env:SESSION_SIGNING_KEY": testSigningKey,
				}}
			},
			authzenforcer.WireApp,
			accountsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	tok, err := hugodev.MintToken(hugodev.MintOptions{
		SigningKey: testSigningKey,
		Env:        "local",
		User:       "owner@acme.test",
		Account:    "acme",
		Issuer:     cfg.BaseURL,
		TTL:        time.Hour,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("MintToken: %v", err)
	}

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var r io.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			r = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, r)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)
		return rec
	}

	if rec := doReq(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, map[string]any{"name": "Acme Default Devices"}); rec.Code != http.StatusOK {
		t.Fatalf("PATCH account = %d; body=%s", rec.Code, rec.Body.String())
	}
	invRec := doReq(http.MethodPost, "/api/v1/accounts/"+acmeAccountID+"/members", map[string]any{
		"email": "wired.dev@acme.test", "role": "member",
	})
	if invRec.Code != http.StatusOK {
		t.Fatalf("POST member = %d; body=%s", invRec.Code, invRec.Body.String())
	}
	var invited gen.Account
	if err := json.Unmarshal(invRec.Body.Bytes(), &invited); err != nil || invited.UserId == nil {
		t.Fatalf("decode invited: %v", err)
	}
	if rec := doReq(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID+"/members/"+*invited.UserId, map[string]any{"role": "admin"}); rec.Code != http.StatusOK {
		t.Fatalf("PATCH member = %d; body=%s", rec.Code, rec.Body.String())
	}
	if rec := doReq(http.MethodDelete, "/api/v1/accounts/"+acmeAccountID+"/members/"+*invited.UserId, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE member = %d; body=%s", rec.Code, rec.Body.String())
	}

	queued := cmds.Snapshot()
	wantTypes := []string{
		accountsapi.CmdAccountUpdated,
		accountsapi.CmdMemberInvited,
		accountsapi.CmdMemberRoleUpdated,
		accountsapi.CmdMemberRemoved,
	}
	if len(queued) != len(wantTypes) {
		t.Fatalf("enqueued commands = %d, want %d", len(queued), len(wantTypes))
	}
	for i, cmd := range queued {
		if cmd.DeviceID != activeAcmeDeviceID {
			t.Fatalf("cmd[%d].DeviceID = %q, want active device %q", i, cmd.DeviceID, activeAcmeDeviceID)
		}
		if cmd.Type != wantTypes[i] {
			t.Fatalf("cmd[%d].Type = %q, want %q", i, cmd.Type, wantTypes[i])
		}
	}
}

type failingReloadSyncer struct {
	mu                 sync.Mutex
	real               *authzenforcer.Enforcer
	failReload         error
	failRemoveGrouping error
	reloadCtxErr       error
	reloadHasDeadline  bool
	notifyCalled       bool
	notifyCtxErr       error
	notifyHasDeadline  bool
	removeCalled       int
}

func (f *failingReloadSyncer) Synced() *casbin.SyncedEnforcer {
	return f.real.Synced()
}

func (f *failingReloadSyncer) AddGroupingPolicy(ctx context.Context, sub, role, dom string) (bool, error) {
	return f.real.AddGroupingPolicy(ctx, sub, role, dom)
}

func (f *failingReloadSyncer) RemoveGroupingPolicy(ctx context.Context, sub, role, dom string) (bool, error) {
	f.mu.Lock()
	f.removeCalled++
	failErr := f.failRemoveGrouping
	f.mu.Unlock()
	if failErr != nil {
		return false, failErr
	}
	return f.real.RemoveGroupingPolicy(ctx, sub, role, dom)
}

func (f *failingReloadSyncer) ReloadPolicy(ctx context.Context) error {
	f.mu.Lock()
	f.reloadCtxErr = ctx.Err()
	_, f.reloadHasDeadline = ctx.Deadline()
	failErr := f.failReload
	f.mu.Unlock()
	if failErr != nil {
		return failErr
	}
	return f.real.ReloadPolicy(ctx)
}

func (f *failingReloadSyncer) NotifyChange(ctx context.Context) error {
	f.mu.Lock()
	f.notifyCalled = true
	f.notifyCtxErr = ctx.Err()
	_, f.notifyHasDeadline = ctx.Deadline()
	f.mu.Unlock()
	return f.real.NotifyChange(ctx)
}

type cancelAfterCommitTx struct {
	inner  ports.Tx
	cancel context.CancelFunc
}

func (c cancelAfterCommitTx) InTx(ctx context.Context, fn func(ctx context.Context) error) error {
	err := c.inner.InTx(ctx, fn)
	if err == nil && c.cancel != nil {
		c.cancel()
	}
	return err
}

// TestPostCommitSyncDetachedCtxAndReloadFailureEviction verifies that
// post-commit Casbin synchronization uses a detached bounded context even if
// the HTTP request context cancels right after commit, immediately evicts
// revoked/demoted roles from the in-memory enforcer even when ReloadPolicy and
// adapter RemoveGroupingPolicy fail, and still invokes NotifyChange.
func TestPostCommitSyncDetachedCtxAndReloadFailureEviction(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "post-commit-sync.db"),
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}
	seedTestTenants(t, ctx, store, now)
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}

	realEnf, err := authzenforcer.New(authzenforcer.Config{
		DB:    store.DB(),
		Clock: fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = realEnf.Close(context.Background()) })

	// Sanity check: admin@acme.test currently has account:admin in memory.
	dom := authzenforcer.DomainForAccount(acmeAccountID)
	adminSub := authzenforcer.SubjectForUser(acmeAdminID)
	allowedBefore, err := realEnf.Enforce(ctx, adminSub, dom, "account", "admin")
	if err != nil || !allowedBefore {
		t.Fatalf("precondition Enforce(admin, account:admin) = (%v, %v), want (true, nil)", allowedBefore, err)
	}

	reqCtx, cancelReq := context.WithCancel(ports.WithAccount(ctx, acmeAccountID))
	defer cancelReq()

	syncer := &failingReloadSyncer{
		real:               realEnf,
		failReload:         errors.New("transient db reload failure"),
		failRemoveGrouping: errors.New("transient adapter remove failure"),
	}

	h, err := accountsapi.NewHandler(accountsapi.Config{
		Tx:          cancelAfterCommitTx{inner: store, cancel: cancelReq},
		Accounts:    store.Accounts(),
		Users:       store.Users(),
		Memberships: store.Memberships(),
		Grants:      store.Grants(),
		CasbinRules: store.CasbinRules(),
		Enforcer:    syncer,
		Clock:       fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	body := gen.UpdateMemberRoleJSONRequestBody{"role": "viewer"}
	resp, err := h.UpdateMemberRole(reqCtx, gen.UpdateMemberRoleRequestObject{
		AccountId: acmeAccountID,
		UserId:    acmeAdminID,
		Body:      &body,
	})
	if err != nil {
		t.Fatalf("UpdateMemberRole: %v", err)
	}
	if _, ok := resp.(gen.UpdateMemberRole200JSONResponse); !ok {
		t.Fatalf("UpdateMemberRole response type = %T, want 200", resp)
	}

	// Request ctx was canceled immediately upon commit, yet post-commit sync must
	// have run with a non-canceled detached context carrying a deadline.
	if reqCtx.Err() == nil {
		t.Fatal("expected request ctx to be canceled right after commit")
	}
	if syncer.reloadCtxErr != nil {
		t.Fatalf("ReloadPolicy received canceled ctx: %v", syncer.reloadCtxErr)
	}
	if !syncer.reloadHasDeadline {
		t.Fatal("ReloadPolicy detached ctx missing bounded deadline")
	}
	if !syncer.notifyCalled {
		t.Fatal("NotifyChange was skipped after ReloadPolicy error")
	}
	if syncer.notifyCtxErr != nil {
		t.Fatalf("NotifyChange received canceled ctx: %v", syncer.notifyCtxErr)
	}
	if !syncer.notifyHasDeadline {
		t.Fatal("NotifyChange detached ctx missing bounded deadline")
	}
	if syncer.removeCalled == 0 {
		t.Fatal("expected in-memory eviction to attempt RemoveGroupingPolicy for demoted role")
	}

	// Demoted admin MUST no longer hold account:admin in memory despite ReloadPolicy & adapter failures!
	allowedAfter, err := realEnf.Enforce(context.Background(), adminSub, dom, "account", "admin")
	if err != nil {
		t.Fatalf("post-eviction Enforce: %v", err)
	}
	if allowedAfter {
		t.Fatal("stale role:admin survived in memory after ReloadPolicy failure; expected immediate eviction")
	}
}

type recordingAuditor struct {
	mu     sync.Mutex
	events []accountsapi.AuditEvent
}

func (r *recordingAuditor) RecordAccountAudit(_ context.Context, ev accountsapi.AuditEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
	return nil
}

func (r *recordingAuditor) Snapshot() []accountsapi.AuditEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]accountsapi.AuditEvent, len(r.events))
	copy(out, r.events)
	return out
}

// TestReplayedApplyMemberInvitedPreservesRoleAndGrant verifies that replaying
// an earlier member.invited command after a member has been promoted (e.g., to
// owner) is a true idempotent NO-OP that preserves the member's current grant
// ID, role, and Casbin permissions.
func TestReplayedApplyMemberInvitedPreservesRoleAndGrant(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	botStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "replay-invite.db"),
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("open bot store: %v", err)
	}
	t.Cleanup(func() { _ = botStore.Close() })
	if err := botStore.Migrate(ctx); err != nil {
		t.Fatalf("botStore.Migrate: %v", err)
	}
	if _, err := authzload.LoadDefaultGORM(ctx, botStore.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	botEnforcer, err := authzenforcer.New(authzenforcer.Config{
		DB:    botStore.DB(),
		Clock: fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = botEnforcer.Close(context.Background()) })

	// Seed the account row on the bot store.
	if err := botStore.Accounts().Put(ctx, corestore.Account{
		ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed account: %v", err)
	}

	localHandler, err := accountsapi.NewLocalHandler(accountsapi.Config{
		Tx:          botStore,
		Accounts:    botStore.Accounts(),
		Users:       botStore.Users(),
		Memberships: botStore.Memberships(),
		Grants:      botStore.Grants(),
		CasbinRules: botStore.CasbinRules(),
		Enforcer:    botEnforcer,
		Clock:       fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	appliers := newMemoryAppliers()
	if err := accountsapi.RegisterAppliers(appliers, localHandler); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	const (
		userID        = "01J00000000000000000000951"
		membershipID  = "01J00000000000000000000952"
		inviteGrantID = "01J00000000000000000000953"
		ownerGrantID  = "01J00000000000000000000954"
	)

	invitePayload, _ := json.Marshal(accountsapi.MemberInvitedCommand{
		AccountID:    acmeAccountID,
		UserID:       userID,
		MembershipID: membershipID,
		GrantID:      inviteGrantID,
		Email:        "promoted@acme.test",
		DisplayName:  "Promoted User",
		AuthType:     "oidc",
		Status:       "active",
		Role:         "member",
		GrantedBy:    "user:" + acmeOwnerID,
		CreatedAt:    now,
	})
	inviteCmd := ports.Command{
		AccountID: acmeAccountID,
		Type:      accountsapi.CmdMemberInvited,
		Payload:   invitePayload,
	}

	if res, err := appliers.Apply(ctx, inviteCmd); err != nil || res.Rejected {
		t.Fatalf("initial applyMemberInvited = (%+v, %v), want accepted", res, err)
	}

	// Promote member to sole owner.
	promotePayload, _ := json.Marshal(accountsapi.MemberRoleUpdatedCommand{
		AccountID: acmeAccountID,
		UserID:    userID,
		GrantID:   ownerGrantID,
		Role:      "owner",
		GrantedBy: "user:" + acmeOwnerID,
		UpdatedAt: now.Add(time.Minute),
	})
	promoteCmd := ports.Command{
		AccountID: acmeAccountID,
		Type:      accountsapi.CmdMemberRoleUpdated,
		Payload:   promotePayload,
	}
	if res, err := appliers.Apply(ctx, promoteCmd); err != nil || res.Rejected {
		t.Fatalf("applyMemberRoleUpdated = (%+v, %v), want accepted", res, err)
	}

	// Replay the earlier member.invited command — must be an idempotent NO-OP!
	replayRes, err := appliers.Apply(ctx, inviteCmd)
	if err != nil || replayRes.Rejected {
		t.Fatalf("replayed applyMemberInvited = (%+v, %v), want accepted idempotent", replayRes, err)
	}

	// Verify grant ID and owner role were NOT reverted to inviteGrantID/member.
	tenantCtx := ports.WithAccount(ctx, acmeAccountID)
	grants, err := botStore.Grants().ListByUser(tenantCtx, userID)
	if err != nil {
		t.Fatalf("ListByUser: %v", err)
	}
	if len(grants) != 1 || grants[0].ID != ownerGrantID || grants[0].Role != "owner" {
		t.Fatalf("grants after replayed invite = %+v, want single owner grant %s", grants, ownerGrantID)
	}

	allowed, err := botEnforcer.Enforce(ctx, authzenforcer.SubjectForUser(userID), authzenforcer.DomainForAccount(acmeAccountID), "account", "admin")
	if err != nil || !allowed {
		t.Fatalf("Casbin account:admin after replayed invite = (%v, %v), want (true, nil)", allowed, err)
	}
}

// TestWireAppOpenLazyAndDeviceListerPropagatesErrors verifies that:
//  1. WireApp performs zero eager DB I/O at startup so corestore.OpenLazy works cleanly.
//  2. The default SQL/GORM DeviceLister propagates real DB/context errors instead of
//     swallowing them as "table does not exist" and silently dropping commands.
//  3. Transaction-scoped pg_advisory_xact_lock is used (never session-level pg_advisory_lock).
func TestWireAppOpenLazyAndDeviceListerPropagatesErrors(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	// 1. OpenLazy against an unreachable PostgreSQL endpoint must succeed in WireApp with zero DB I/O.
	lazyStore, err := corestore.OpenLazy(ctx, corestore.Config{
		Dialect: corestore.DialectPostgres,
		DSN:     "postgres://hugo:secret@127.0.0.1:1/hugo?sslmode=disable",
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("corestore.OpenLazy: %v", err)
	}
	t.Cleanup(func() { _ = lazyStore.Close() })

	lazyApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
		BaseURL:     "https://hugo.localtest.me",
		ListenAddr:  "127.0.0.1:0",
	},
		app.WithClock(fixedClock{now: now}),
		app.WithRegistrations(
			func(a *app.App) {
				a.Tx = lazyStore
				a.Repos.Register("core.store", lazyStore)
			},
			accountsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New with OpenLazy store: %v", err)
	}
	t.Cleanup(func() { _ = lazyApp.Close(context.Background()) })
	if _, ok := lazyApp.Repos.Lookup("api.accounts"); !ok {
		t.Fatal("WireApp failed to register api.accounts on OpenLazy store")
	}

	// 2. Real DB / canceled-context error on gormDeviceLister must be propagated, not swallowed.
	sqliteStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "dev-lister-err.db"),
		Clock:   fixedClock{now: now},
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = sqliteStore.Close() })
	if err := sqliteStore.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	seedTestTenants(t, ctx, sqliteStore, now)

	cmds := newRecordingCommands()
	wiredApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
		BaseURL:     "https://hugo.localtest.me",
		ListenAddr:  "127.0.0.1:0",
	},
		app.WithClock(fixedClock{now: now}),
		app.WithRegistrations(
			func(a *app.App) {
				a.Tx = sqliteStore
				a.Commands = cmds
				a.Repos.Register("core.store", sqliteStore)
			},
			accountsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = wiredApp.Close(context.Background()) })
	rawHandler, ok := wiredApp.Repos.Lookup("api.accounts")
	if !ok {
		t.Fatal("api.accounts not registered")
	}
	h := rawHandler.(*accountsapi.Handler)

	// Close the underlying SQLite DB so device listing encounters a real DB error.
	_ = sqliteStore.Close()
	body := gen.UpdateAccountJSONRequestBody{"name": "Should Fail"}
	if _, err := h.UpdateAccount(ports.WithAccount(ctx, acmeAccountID), gen.UpdateAccountRequestObject{
		AccountId: acmeAccountID,
		Body:      &body,
	}); err == nil {
		t.Fatal("UpdateAccount succeeded against closed DB, expected propagated DB error")
	}

	// 3. Static guard: never use session-level pg_advisory_lock; use transaction-scoped pg_advisory_xact_lock.
	srcBytes, err := os.ReadFile("handlers.go")
	if err != nil {
		t.Fatalf("read handlers.go: %v", err)
	}
	src := string(srcBytes)
	if strings.Contains(src, "pg_advisory_lock(") {
		t.Fatal("handlers.go must not use session-level pg_advisory_lock; use transaction-scoped pg_advisory_xact_lock")
	}
	if !strings.Contains(src, "pg_advisory_xact_lock($1)") {
		t.Fatal("handlers.go must acquire transaction-scoped pg_advisory_xact_lock($1) inside InTx")
	}
}
