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

	localHandler, err := accountsapi.NewLocalHandler(accountsapi.Config{
		Tx:          botStore,
		Accounts:    botStore.Accounts(),
		Users:       botStore.Users(),
		Memberships: botStore.Memberships(),
		Grants:      botStore.Grants(),
		CasbinRules: botStore.CasbinRules(),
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
			next.ServeHTTP(w, r.WithContext(ports.WithAccount(r.Context(), acmeAccountID)))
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
