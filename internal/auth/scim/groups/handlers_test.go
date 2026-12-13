package groups

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"github.com/ttec-digital-humanify/ssokit/scim"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

type scimGroupTestEnv struct {
	t          *testing.T
	store      *corestore.Store
	enforcer   *enforcer.Enforcer
	auditChain *approvals.AuditChain
	handler    *Handler
	router     chi.Router
	clock      *testClock
	logBuf     *bytes.Buffer

	acmeID       string
	globexID     string
	ownerAcmeID  string
	adminAcmeID  string
	memberAcmeID string
	ownerGlbxID  string
	memberGlbxID string
	mappingID    string
}

func newSCIMGroupTestEnv(t *testing.T) *scimGroupTestEnv {
	t.Helper()
	ctx := context.Background()

	dsn := filepath.Join(t.TempDir(), "scim_groups_test.db")
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dsn,
	})
	if err != nil {
		t.Fatalf("open core store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("migrate core store: %v", err)
	}

	// Create audit_events table (matching 0004_approvals_audit.sql) for hash-chained audit verification.
	if err := store.DB().Exec(`CREATE TABLE IF NOT EXISTS audit_events (
		id char(26) PRIMARY KEY,
		account_id char(26) NOT NULL,
		at timestamp NOT NULL,
		actor text NOT NULL,
		bot_id char(26),
		run_id char(26),
		action text NOT NULL,
		kind text,
		target text,
		rule_id text,
		outcome text NOT NULL,
		hash_prev text NOT NULL,
		hash text NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create audit_events: %v", err)
	}

	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("load casbin policy: %v", err)
	}

	clk := &testClock{now: time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)}
	logBuf := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(logger), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("open approvals store: %v", err)
	}
	auditChain := appStore.AuditChain()
	auditor := enforcer.NewAuditChainAdapter(auditChain)

	enf, err := enforcer.NewFromCoreStore(store, "")
	if err != nil {
		t.Fatalf("new enforcer: %v", err)
	}

	syncer, err := grants.New(grants.Config{
		DB:       store.DB(),
		Enforcer: enf,
		Logger:   logger,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("new grant syncer: %v", err)
	}

	h, err := NewHandler(Config{
		Store:              store,
		Enforcer:           enf,
		Syncer:             syncer,
		SkipHandlerEnforce: false,
		Auditor:            auditor,
		Clock:              clk,
		Logger:             logger,
	})
	if err != nil {
		t.Fatalf("new scim groups handler: %v", err)
	}

	env := &scimGroupTestEnv{
		t:            t,
		store:        store,
		enforcer:     enf,
		auditChain:   auditChain,
		handler:      h,
		clock:        clk,
		logBuf:       logBuf,
		acmeID:       "01J00000000000000000000001",
		globexID:     "01J00000000000000000000002",
		ownerAcmeID:  "01J00000000000000000000011",
		adminAcmeID:  "01J00000000000000000000012",
		memberAcmeID: "01J00000000000000000000013",
		ownerGlbxID:  "01J00000000000000000000021",
		memberGlbxID: "01J00000000000000000000022",
		mappingID:    "01J00000000000000000000031",
	}

	env.seedFixtures(ctx, syncer)

	r := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), r)
	env.router = r

	return env
}

func (e *scimGroupTestEnv) seedFixtures(ctx context.Context, syncer *grants.Syncer) {
	e.t.Helper()
	now := e.clock.Now()

	accounts := []corestore.Account{
		{ID: e.acmeID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: e.globexID, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: now},
	}
	for _, a := range accounts {
		if err := e.store.DB().Create(&a).Error; err != nil {
			e.t.Fatalf("seed account %s: %v", a.Slug, err)
		}
	}

	strPtr := func(s string) *string { return &s }
	users := []corestore.User{
		{ID: e.ownerAcmeID, Email: "owner@acme.test", DisplayName: strPtr("Acme Owner"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: e.adminAcmeID, Email: "admin@acme.test", DisplayName: strPtr("Acme Admin"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: e.memberAcmeID, Email: "member@acme.test", DisplayName: strPtr("Acme Member"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: e.ownerGlbxID, Email: "owner@globex.test", DisplayName: strPtr("Globex Owner"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: e.memberGlbxID, Email: "member@globex.test", DisplayName: strPtr("Globex Member"), AuthType: "sso", Status: "active", CreatedAt: now},
	}
	for _, u := range users {
		if err := e.store.DB().Create(&u).Error; err != nil {
			e.t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	memberships := []corestore.Membership{
		{ID: corestore.NewULID(), AccountID: e.acmeID, UserID: e.ownerAcmeID, CreatedAt: now},
		{ID: corestore.NewULID(), AccountID: e.acmeID, UserID: e.adminAcmeID, CreatedAt: now},
		{ID: corestore.NewULID(), AccountID: e.acmeID, UserID: e.memberAcmeID, CreatedAt: now},
		{ID: corestore.NewULID(), AccountID: e.globexID, UserID: e.ownerGlbxID, CreatedAt: now},
		{ID: corestore.NewULID(), AccountID: e.globexID, UserID: e.memberGlbxID, CreatedAt: now},
	}
	for _, m := range memberships {
		if err := e.store.DB().Create(&m).Error; err != nil {
			e.t.Fatalf("seed membership: %v", err)
		}
	}

	seedGrants := []corestore.Grant{
		{AccountID: e.acmeID, UserID: e.ownerAcmeID, Role: "owner", ScopeType: "acct", ScopeID: e.acmeID, GrantedBy: grants.GrantedByManual, CreatedAt: now},
		{AccountID: e.acmeID, UserID: e.adminAcmeID, Role: "admin", ScopeType: "acct", ScopeID: e.acmeID, GrantedBy: grants.GrantedByManual, CreatedAt: now},
		{AccountID: e.acmeID, UserID: e.memberAcmeID, Role: "member", ScopeType: "acct", ScopeID: e.acmeID, GrantedBy: grants.GrantedByManual, CreatedAt: now},
		{AccountID: e.globexID, UserID: e.ownerGlbxID, Role: "owner", ScopeType: "acct", ScopeID: e.globexID, GrantedBy: grants.GrantedByManual, CreatedAt: now},
		{AccountID: e.globexID, UserID: e.memberGlbxID, Role: "member", ScopeType: "acct", ScopeID: e.globexID, GrantedBy: grants.GrantedByManual, CreatedAt: now},
	}
	for _, g := range seedGrants {
		if _, err := syncer.Grant(ctx, g); err != nil {
			e.t.Fatalf("seed grant %s/%s: %v", g.UserID, g.Role, err)
		}
	}

	// Seed default sso_group_mappings: hugo-admins -> admin in acme (idp: okta).
	mapping := corestore.SSOGroupMapping{
		ID:        e.mappingID,
		AccountID: e.acmeID,
		IDP:       "okta",
		IDPGroup:  "hugo-admins",
		Role:      "admin",
		ScopeType: "acct",
		ScopeID:   e.acmeID,
	}
	if err := e.store.DB().Create(&mapping).Error; err != nil {
		e.t.Fatalf("seed sso_group_mapping: %v", err)
	}
}

func (e *scimGroupTestEnv) principalFor(userID, accountID, slug string) enforcer.Principal {
	return enforcer.Principal{
		Subject:     enforcer.SubjectForUser(userID),
		UserID:      userID,
		AccountID:   accountID,
		AccountSlug: slug,
	}
}

func (e *scimGroupTestEnv) do(method, path string, p *enforcer.Principal, body any, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rdr = strings.NewReader(b)
		case []byte:
			rdr = bytes.NewReader(b)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				e.t.Fatalf("marshal request body: %v", err)
			}
			rdr = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/scim+json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if p != nil {
		ctx := enforcer.WithPrincipal(req.Context(), *p)
		ctx = ports.WithAccount(ctx, p.AccountID)
		req = req.WithContext(ctx)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *scimGroupTestEnv) countGrants(accountID, userID, role, grantedBy string) int64 {
	e.t.Helper()
	q := e.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", accountID, userID)
	if role != "" {
		q = q.Where("role = ?", role)
	}
	if grantedBy != "" {
		q = q.Where("granted_by = ?", grantedBy)
	}
	var cnt int64
	if err := q.Count(&cnt).Error; err != nil {
		e.t.Fatalf("count grants: %v", err)
	}
	return cnt
}

// TestAC1_PatchAddMemberGrantsMappedAdminRoleAndAllowsMemberAdmin verifies AC-1:
// Given a PATCH adding a user to `hugo-admins`, when it completes, then the
// user holds role admin in acme and the enforcer allows `member admin`.
// Also verifies removing the member revokes only SSO-owned grants while
// preserving manual and sibling-group grants.
func TestAC1_PatchAddMemberGrantsMappedAdminRoleAndAllowsMemberAdmin(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	ctx := context.Background()
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")
	domain := enforcer.DomainForAccount(env.acmeID)

	// Confirm member@acme.test cannot perform member:admin before PATCH.
	allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.memberAcmeID), domain, "member", "admin")
	if err != nil {
		t.Fatalf("enforce before patch: %v", err)
	}
	if allowed {
		t.Fatalf("expected member@acme.test to be denied member:admin before group add")
	}

	// PATCH the mapping-backed hugo-admins group to add member@acme.test.
	patchAdd := map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{
				"op":   "add",
				"path": "members",
				"value": []map[string]any{
					{"value": env.memberAcmeID},
				},
			},
		},
	}
	rec := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, patchAdd, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH add member status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	var grp gen.ScimGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &grp); err != nil {
		t.Fatalf("unmarshal group response: %v", err)
	}
	if grp.DisplayName != "hugo-admins" {
		t.Fatalf("displayName = %q, want hugo-admins", grp.DisplayName)
	}
	if grp.Members == nil || len(*grp.Members) != 1 || (*grp.Members)[0].Value != env.memberAcmeID {
		t.Fatalf("members = %+v, want [%s]", grp.Members, env.memberAcmeID)
	}

	// Assert grant row exists with granted_by = sso:okta and role = admin.
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("sso:okta admin grant count = %d, want 1", got)
	}

	// Assert Casbin enforcer now allows `member admin` in acme.
	allowed, err = env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.memberAcmeID), domain, "member", "admin")
	if err != nil {
		t.Fatalf("enforce after patch add: %v", err)
	}
	if !allowed {
		t.Fatalf("expected member@acme.test to be allowed member:admin after adding to hugo-admins")
	}

	// Remove member via RFC 7644 value-filter path: members[value eq "<id>"].
	patchRemove := map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{
				"op":   "remove",
				"path": `members[value eq "` + env.memberAcmeID + `"]`,
			},
		},
	}
	rec = env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, patchRemove, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH remove member status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 0 {
		t.Fatalf("sso:okta admin grant count after remove = %d, want 0", got)
	}
	// Manual member grant must remain untouched.
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "member", grants.GrantedByManual); got != 1 {
		t.Fatalf("manual member grant count after remove = %d, want 1", got)
	}
	allowed, err = env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.memberAcmeID), domain, "member", "admin")
	if err != nil {
		t.Fatalf("enforce after remove: %v", err)
	}
	if allowed {
		t.Fatalf("expected member@acme.test to be denied member:admin after removal from hugo-admins")
	}

	// Deliverable 2: verify removing a user who ALSO holds a manual admin grant
	// revokes ONLY the sso:okta grant and preserves the manual grant + Casbin allow.
	rec = env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": env.adminAcmeID}}},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH add adminAcme status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("adminAcme sso:okta grant count = %d, want 1", got)
	}
	if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", grants.GrantedByManual); got != 1 {
		t.Fatalf("adminAcme manual grant count = %d, want 1", got)
	}

	// Remove adminAcme using value-list remove op.
	rec = env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "remove", "path": "members", "value": []map[string]any{{"value": env.adminAcmeID}}},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH remove adminAcme status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", "sso:okta"); got != 0 {
		t.Fatalf("adminAcme sso:okta grant count after remove = %d, want 0", got)
	}
	if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", grants.GrantedByManual); got != 1 {
		t.Fatalf("adminAcme manual grant count after remove = %d, want 1 (must be preserved)", got)
	}
	allowed, err = env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.adminAcmeID), domain, "member", "admin")
	if err != nil {
		t.Fatalf("enforce adminAcme after sso remove: %v", err)
	}
	if !allowed {
		t.Fatalf("expected admin@acme.test to keep member:admin via manual grant after SSO removal")
	}
}

// TestAC2_UnmappedGroupAddMemberCreatesNoGrantAndReturns200 verifies AC-2:
// Given a group with no mapping, when members are added, then no grant is
// created and the response is still 200. Also verifies invalid ScopePolicy
// mappings (e.g. platform/operator) are ignored.
func TestAC2_UnmappedGroupAddMemberCreatesNoGrantAndReturns200(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	ctx := context.Background()
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")
	domain := enforcer.DomainForAccount(env.acmeID)

	// Create an unmapped group.
	createRec := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "unmapped-team",
	}, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST create unmapped group status = %d, want 201; body=%s", createRec.Code, createRec.Body.String())
	}
	var created gen.ScimGroup
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created group: %v", err)
	}

	grantsBefore := env.countGrants(env.acmeID, env.memberAcmeID, "", "")

	patchRec := env.do(http.MethodPatch, "/scim/v2/Groups/"+created.Id, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{
				"op":   "add",
				"path": "members",
				"value": []map[string]any{
					{"value": env.memberAcmeID},
				},
			},
		},
	}, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH unmapped group status = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
	}

	var patched gen.ScimGroup
	if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
		t.Fatalf("unmarshal patched group: %v", err)
	}
	if patched.Members == nil || len(*patched.Members) != 1 || (*patched.Members)[0].Value != env.memberAcmeID {
		t.Fatalf("members = %+v, want [%s]", patched.Members, env.memberAcmeID)
	}

	if grantsAfter := env.countGrants(env.acmeID, env.memberAcmeID, "", ""); grantsAfter != grantsBefore {
		t.Fatalf("grant count changed from %d to %d for unmapped group", grantsBefore, grantsAfter)
	}
	allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.memberAcmeID), domain, "member", "admin")
	if err != nil {
		t.Fatalf("enforce after unmapped add: %v", err)
	}
	if allowed {
		t.Fatalf("unmapped group add must not grant member:admin")
	}

	// Seed a disallowed platform/operator mapping and verify ScopePolicy rejects it silently.
	badMapping := corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: env.acmeID,
		IDP:       "okta",
		IDPGroup:  "bad-platform-group",
		Role:      "operator",
		ScopeType: "platform",
		ScopeID:   "*",
	}
	if err := env.store.DB().Create(&badMapping).Error; err != nil {
		t.Fatalf("insert bad mapping: %v", err)
	}

	badPatch := env.do(http.MethodPatch, "/scim/v2/Groups/"+badMapping.ID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": env.memberAcmeID}}},
		},
	}, nil)
	if badPatch.Code != http.StatusOK {
		t.Fatalf("PATCH bad-scope group status = %d, want 200; body=%s", badPatch.Code, badPatch.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "operator", ""); got != 0 {
		t.Fatalf("operator grant count = %d, want 0 (ScopePolicy must reject)", got)
	}
}

// TestAC3_OpenAPISyncAndContractValidation verifies AC-3:
// `scimListGroups`, `scimCreateGroup`, `scimPatchGroup`, `scimDeleteGroup` are
// `x-status: implemented` with `x-authz: {obj: scim, act: admin}`, and real
// responses validate against api/openapi/hugo.v1.yaml.
func TestAC3_OpenAPISyncAndContractValidation(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to locate test file")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")

	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load openapi spec: %v", err)
	}

	wantOps := map[string]struct {
		method string
		path   string
	}{
		"scimListGroups":  {http.MethodGet, "/scim/v2/Groups"},
		"scimCreateGroup": {http.MethodPost, "/scim/v2/Groups"},
		"scimPatchGroup":  {http.MethodPatch, "/scim/v2/Groups/{id}"},
		"scimDeleteGroup": {http.MethodDelete, "/scim/v2/Groups/{id}"},
	}
	for opID, info := range wantOps {
		pi := doc.Paths.Find(info.path)
		if pi == nil {
			t.Fatalf("path %s missing from OpenAPI spec", info.path)
		}
		op := pi.GetOperation(info.method)
		if op == nil {
			t.Fatalf("operation %s %s missing from OpenAPI spec", info.method, info.path)
		}
		if op.OperationID != opID {
			t.Fatalf("operationId = %q, want %q", op.OperationID, opID)
		}
		if status, _ := op.Extensions["x-status"].(string); status != "implemented" {
			t.Fatalf("%s x-status = %v, want implemented", opID, op.Extensions["x-status"])
		}
		authz, _ := op.Extensions["x-authz"].(map[string]any)
		if authz == nil || authz["obj"] != "scim" || authz["act"] != "admin" {
			t.Fatalf("%s x-authz = %v, want {obj: scim, act: admin}", opID, op.Extensions["x-authz"])
		}
	}

	// Validate real HTTP responses against OpenAPI schemas.
	openapi3filter.RegisterBodyDecoder(kit.ContentTypeSCIMJSON, openapi3filter.JSONBodyDecoder)

	validateResp := func(pathTemplate string, pathParams map[string]string, req *http.Request, rec *httptest.ResponseRecorder) {
		t.Helper()
		pi := doc.Paths.Find(pathTemplate)
		if pi == nil {
			t.Fatalf("path %s missing", pathTemplate)
		}
		op := pi.GetOperation(req.Method)
		if op == nil {
			t.Fatalf("operation %s %s missing", req.Method, pathTemplate)
		}
		route := &routers.Route{
			Spec:      doc,
			Path:      pathTemplate,
			PathItem:  pi,
			Method:    req.Method,
			Operation: op,
		}
		reqInput := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
			Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 rec.Code,
			Header:                 rec.Header(),
			Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			Options:                &openapi3filter.Options{IncludeResponseStatus: true},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			t.Fatalf("OpenAPI response validation failed for %s %s (%d): %v\nbody=%s",
				req.Method, req.URL.Path, rec.Code, err, rec.Body.String())
		}
	}

	env := newSCIMGroupTestEnv(t)
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

	// 1. GET /scim/v2/Groups
	reqList := httptest.NewRequest(http.MethodGet, "http://example.com/scim/v2/Groups", nil)
	recList := env.do(http.MethodGet, "/scim/v2/Groups", &owner, nil, nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200", recList.Code)
	}
	validateResp("/scim/v2/Groups", nil, reqList, recList)

	// 2. POST /scim/v2/Groups
	createBody := `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"contract-group"}`
	reqCreate := httptest.NewRequest(http.MethodPost, "http://example.com/scim/v2/Groups", strings.NewReader(createBody))
	reqCreate.Header.Set("Content-Type", "application/scim+json")
	recCreate := env.do(http.MethodPost, "/scim/v2/Groups", &owner, createBody, nil)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201; body=%s", recCreate.Code, recCreate.Body.String())
	}
	validateResp("/scim/v2/Groups", nil, reqCreate, recCreate)
	var created gen.ScimGroup
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	// 3. PATCH /scim/v2/Groups/{id}
	patchBody := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[{"op":"add","path":"members","value":[{"value":"` + env.memberAcmeID + `"}]}]}`
	reqPatch := httptest.NewRequest(http.MethodPatch, "http://example.com/scim/v2/Groups/"+created.Id, strings.NewReader(patchBody))
	reqPatch.Header.Set("Content-Type", "application/scim+json")
	recPatch := env.do(http.MethodPatch, "/scim/v2/Groups/"+created.Id, &owner, patchBody, nil)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("patch status = %d, want 200; body=%s", recPatch.Code, recPatch.Body.String())
	}
	validateResp("/scim/v2/Groups/{id}", map[string]string{"id": created.Id}, reqPatch, recPatch)

	// 4. DELETE /scim/v2/Groups/{id}
	reqDel := httptest.NewRequest(http.MethodDelete, "http://example.com/scim/v2/Groups/"+created.Id, nil)
	recDel := env.do(http.MethodDelete, "/scim/v2/Groups/"+created.Id, &owner, nil, nil)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204; body=%s", recDel.Code, recDel.Body.String())
	}
	validateResp("/scim/v2/Groups/{id}", map[string]string{"id": created.Id}, reqDel, recDel)
}

// TestAC4_OwnerAcmeAllowedScimAdmin verifies AC-4:
// Given seeded `owner@acme.test`, when it performs `admin` on `scim` in org
// `acme`, then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_OwnerAcmeAllowedScimAdmin(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

	// List -> 200
	rec := env.do(http.MethodGet, "/scim/v2/Groups", &owner, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner GET /scim/v2/Groups status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// Create -> 201
	rec = env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "owner-created-group",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("owner POST /scim/v2/Groups status = %d, want 201; body=%s", rec.Code, rec.Body.String())
	}
	var created gen.ScimGroup
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if loc := rec.Header().Get("Location"); loc != "/scim/v2/Groups/"+created.Id {
		t.Fatalf("Location = %q, want /scim/v2/Groups/%s", loc, created.Id)
	}

	// Patch -> 200
	rec = env.do(http.MethodPatch, "/scim/v2/Groups/"+created.Id, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "displayName", "value": "owner-renamed-group"},
		},
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner PATCH status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// Delete -> 204
	rec = env.do(http.MethodDelete, "/scim/v2/Groups/"+created.Id, &owner, nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("owner DELETE status = %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
}

// TestAC5_AdminDenied403AndCrossTenantGlobexReturns404 verifies AC-5:
// Given seeded `admin@acme.test` without `admin` on `scim`, when it makes the
// same call, then the response is 403 problem+json `forbidden`; and given
// `owner@globex.test` addressing an acme `scim`, then the response is 404
// (no existence leak).
func TestAC5_AdminDenied403AndCrossTenantGlobexReturns404(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	adminAcme := env.principalFor(env.adminAcmeID, env.acmeID, "acme")
	ownerGlobex := env.principalFor(env.ownerGlbxID, env.globexID, "globex")

	// 1. Unauthenticated -> 401
	recUnauth := env.do(http.MethodGet, "/scim/v2/Groups", nil, nil, nil)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401; body=%s", recUnauth.Code, recUnauth.Body.String())
	}

	// 2. admin@acme.test -> 403 problem+json `forbidden` on all 4 ops
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/scim/v2/Groups", nil},
		{http.MethodPost, "/scim/v2/Groups", map[string]any{"displayName": "denied"}},
		{http.MethodPatch, "/scim/v2/Groups/" + env.mappingID, map[string]any{"Operations": []map[string]any{{"op": "replace", "path": "displayName", "value": "x"}}}},
		{http.MethodDelete, "/scim/v2/Groups/" + env.mappingID, nil},
	} {
		rec := env.do(tc.method, tc.path, &adminAcme, tc.body, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("admin %s %s status = %d, want 403; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
			t.Fatalf("admin %s %s Content-Type = %q, want application/problem+json", tc.method, tc.path, ct)
		}
		var prob map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("unmarshal 403 body: %v", err)
		}
		if prob["code"] != "forbidden" {
			t.Fatalf("403 problem.code = %v, want forbidden", prob["code"])
		}
	}

	// 3. owner@globex.test addressing acme via X-Hugo-Account header -> 404
	recCrossHdr := env.do(http.MethodGet, "/scim/v2/Groups", &ownerGlobex, nil, map[string]string{
		"X-Hugo-Account": "acme",
	})
	if recCrossHdr.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant header status = %d, want 404; body=%s", recCrossHdr.Code, recCrossHdr.Body.String())
	}

	// 4. owner@globex.test addressing acme's group ID on PATCH & DELETE -> 404
	// byte-identical to a nonexistent group ID (no existence leak).
	patchPayload := map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": env.memberGlbxID}}},
		},
	}
	recCrossPatch := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &ownerGlobex, patchPayload, nil)
	recMissingPatch := env.do(http.MethodPatch, "/scim/v2/Groups/01J00000000000000000009999", &ownerGlobex, patchPayload, nil)
	if recCrossPatch.Code != http.StatusNotFound || recMissingPatch.Code != http.StatusNotFound {
		t.Fatalf("cross=%d missing=%d, want both 404", recCrossPatch.Code, recMissingPatch.Code)
	}
	if recCrossPatch.Body.String() != recMissingPatch.Body.String() {
		t.Fatalf("cross-tenant 404 body leaked existence:\ncross:   %s\nmissing: %s", recCrossPatch.Body.String(), recMissingPatch.Body.String())
	}

	recCrossDel := env.do(http.MethodDelete, "/scim/v2/Groups/"+env.mappingID, &ownerGlobex, nil, nil)
	if recCrossDel.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant DELETE status = %d, want 404", recCrossDel.Code)
	}

	// 5. owner@globex.test trying to add an acme user into a globex group -> 404
	recGlobexCreate := env.do(http.MethodPost, "/scim/v2/Groups", &ownerGlobex, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "globex-team",
		"members":     []map[string]any{{"value": env.memberAcmeID}},
	}, nil)
	if recGlobexCreate.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant member on create status = %d, want 404; body=%s", recGlobexCreate.Code, recGlobexCreate.Body.String())
	}
}

// TestAC6_ListGroupsFilteringPaginationAndAuditChain verifies AC-6:
// GET /scim/v2/Groups returns documented 2xx ListResponse with RFC 7644
// filtering/pagination, mutations append valid hash-chained audit rows, and
// structured `auth.auth_scim_groups` logs never emit emails or secrets.
func TestAC6_ListGroupsFilteringPaginationAndAuditChain(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	ctx := context.Background()
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

	// List pre-seeded mapped group with eq filter.
	rec := env.do(http.MethodGet, `/scim/v2/Groups?filter=displayName+eq+%22hugo-admins%22&startIndex=1&count=10`, &owner, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered list status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var listResp gen.ScimGroupListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal list response: %v", err)
	}
	if listResp.TotalResults != 1 || listResp.ItemsPerPage != 1 || len(listResp.Resources) != 1 {
		t.Fatalf("unexpected list response: %+v", listResp)
	}
	if listResp.Resources[0].DisplayName != "hugo-admins" {
		t.Fatalf("resource displayName = %q, want hugo-admins", listResp.Resources[0].DisplayName)
	}

	// Unsupported filter syntax -> 400 invalidFilter.
	recBadFilter := env.do(http.MethodGet, `/scim/v2/Groups?filter=displayName+sw+%22hugo%22`, &owner, nil, nil)
	if recBadFilter.Code != http.StatusBadRequest {
		t.Fatalf("invalid filter status = %d, want 400; body=%s", recBadFilter.Code, recBadFilter.Body.String())
	}

	// Create + Patch + Delete and verify audit_events hash chain integrity.
	recCreate := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "audit-check-group",
		"members":     []map[string]any{{"value": env.memberAcmeID}},
	}, nil)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201", recCreate.Code)
	}
	var created gen.ScimGroup
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	recDel := env.do(http.MethodDelete, "/scim/v2/Groups/"+created.Id, &owner, nil, nil)
	if recDel.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d, want 204", recDel.Code)
	}

	if err := env.auditChain.Verify(ctx, env.acmeID); err != nil {
		t.Fatalf("audit chain verification failed: %v", err)
	}

	// Verify structured logs use LogEvent and contain no email addresses.
	logs := env.logBuf.String()
	if !strings.Contains(logs, LogEvent) {
		t.Fatalf("expected structured log event %q in logs", LogEvent)
	}
	for _, forbidden := range []string{"owner@acme.test", "member@acme.test", "admin@acme.test"} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("structured logs leaked email %q", forbidden)
		}
	}
}

// TestAC7_IdempotencyDeleteRevocationRenameAndWireApp verifies AC-7:
// idempotency replay/conflict, duplicate displayName 409, DELETE revoking only
// SSO-owned grants while preserving manual & sibling-group grants, displayName
// rename reconciling grants, WireApp integration, and concurrent safety.
func TestAC7_IdempotencyDeleteRevocationRenameAndWireApp(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	ctx := context.Background()
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")
	domain := enforcer.DomainForAccount(env.acmeID)

	// Add a second group mapping that maps "ops-admins" -> admin (same idp okta).
	opsMapping := corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: env.acmeID,
		IDP:       "okta",
		IDPGroup:  "ops-admins",
		Role:      "admin",
		ScopeType: "acct",
		ScopeID:   env.acmeID,
	}
	if err := env.store.DB().Create(&opsMapping).Error; err != nil {
		t.Fatalf("seed ops-admins mapping: %v", err)
	}

	// 1. Idempotency-Key replay and conflict on POST.
	body := map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "ops-admins",
		"members":     []map[string]any{{"value": env.memberAcmeID}},
	}
	rec1 := env.do(http.MethodPost, "/scim/v2/Groups", &owner, body, map[string]string{"Idempotency-Key": "idem-create-1"})
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first create status = %d, want 201; body=%s", rec1.Code, rec1.Body.String())
	}
	rec2 := env.do(http.MethodPost, "/scim/v2/Groups", &owner, body, map[string]string{"Idempotency-Key": "idem-create-1"})
	if rec2.Code != http.StatusCreated || rec2.Body.String() != rec1.Body.String() {
		t.Fatalf("idempotent replay mismatch: code=%d body=%s", rec2.Code, rec2.Body.String())
	}
	recConflict := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "different-group",
	}, map[string]string{"Idempotency-Key": "idem-create-1"})
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("idempotency payload mismatch status = %d, want 409", recConflict.Code)
	}

	// Duplicate displayName without same idempotency key -> 409 uniqueness.
	recDup := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "OPS-ADMINS",
	}, nil)
	if recDup.Code != http.StatusConflict {
		t.Fatalf("duplicate displayName status = %d, want 409; body=%s", recDup.Code, recDup.Body.String())
	}

	var opsGroup gen.ScimGroup
	if err := json.Unmarshal(rec1.Body.Bytes(), &opsGroup); err != nil {
		t.Fatalf("unmarshal opsGroup: %v", err)
	}

	// Also add memberAcmeID to hugo-admins so BOTH groups grant okta admin.
	recAddHugo := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": env.memberAcmeID}}},
		},
	}, nil)
	if recAddHugo.Code != http.StatusOK {
		t.Fatalf("add member to hugo-admins status = %d, want 200", recAddHugo.Code)
	}

	// Delete ops-admins: memberAcmeID is STILL in hugo-admins, so sso:okta admin grant MUST stay.
	recDelOps := env.do(http.MethodDelete, "/scim/v2/Groups/"+opsGroup.Id, &owner, nil, nil)
	if recDelOps.Code != http.StatusNoContent {
		t.Fatalf("delete ops-admins status = %d, want 204", recDelOps.Code)
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("sso:okta admin grant count while still in hugo-admins = %d, want 1", got)
	}

	// Now delete hugo-admins: sso:okta admin grant MUST be revoked, manual member grant kept.
	recDelHugo := env.do(http.MethodDelete, "/scim/v2/Groups/"+env.mappingID, &owner, nil, nil)
	if recDelHugo.Code != http.StatusNoContent {
		t.Fatalf("delete hugo-admins status = %d, want 204", recDelHugo.Code)
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 0 {
		t.Fatalf("sso:okta admin grant count after deleting both groups = %d, want 0", got)
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "member", grants.GrantedByManual); got != 1 {
		t.Fatalf("manual member grant count = %d, want 1", got)
	}
	allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.memberAcmeID), domain, "member", "admin")
	if err != nil {
		t.Fatalf("enforce after delete: %v", err)
	}
	if allowed {
		t.Fatalf("expected member:admin denied after deleting all admin groups")
	}

	// WireApp smoke test.
	a := &app.App{
		Config:   app.Config{Role: app.RoleAPI},
		Repos:    app.NewRepos(),
		Enforcer: env.enforcer,
		Clock:    env.clock,
	}
	a.Repos.Register("core.store", env.store)
	WireApp(a)
	if _, ok := a.Repos.Lookup("auth.scim.groups.handler"); !ok {
		t.Fatalf("WireApp did not register auth.scim.groups.handler")
	}
	if a.Server == nil {
		t.Fatalf("WireApp did not wrap App.Server")
	}

	// Concurrent list + create safety under -race.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			r := env.do(http.MethodGet, "/scim/v2/Groups", &owner, nil, nil)
			if r.Code != http.StatusOK {
				t.Errorf("concurrent list %d status = %d, want 200", idx, r.Code)
			}
		}(i)
	}
	wg.Wait()
}

func (e *scimGroupTestEnv) newReplica() (*Handler, chi.Router) {
	e.t.Helper()
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	enf, err := enforcer.NewFromCoreStore(e.store, "")
	if err != nil {
		e.t.Fatalf("replica enforcer: %v", err)
	}
	syncer, err := grants.New(grants.Config{
		DB:       e.store.DB(),
		Enforcer: enf,
		Logger:   logger,
		Clock:    e.clock,
	})
	if err != nil {
		e.t.Fatalf("replica syncer: %v", err)
	}
	h, err := NewHandler(Config{
		Store:              e.store,
		Enforcer:           enf,
		Syncer:             syncer,
		SkipHandlerEnforce: false,
		Auditor:            enforcer.NewAuditChainAdapter(e.auditChain),
		Clock:              e.clock,
		Logger:             logger,
	})
	if err != nil {
		e.t.Fatalf("replica handler: %v", err)
	}
	r := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), r)
	return h, r
}

func (e *scimGroupTestEnv) doOn(router chi.Router, ctx context.Context, method, path string, p *enforcer.Principal, body any, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		switch b := body.(type) {
		case string:
			rdr = strings.NewReader(b)
		case []byte:
			rdr = bytes.NewReader(b)
		default:
			raw, err := json.Marshal(body)
			if err != nil {
				e.t.Fatalf("marshal request body: %v", err)
			}
			rdr = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, path, rdr).WithContext(ctx)
	if body != nil {
		req.Header.Set("Content-Type", "application/scim+json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if p != nil {
		reqCtx := enforcer.WithPrincipal(req.Context(), *p)
		reqCtx = ports.WithAccount(reqCtx, p.AccountID)
		req = req.WithContext(reqCtx)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// TestBugbot1_MultiReplicaAndRestartPersistence verifies Bugbot finding #1:
// SCIM group records, memberships, case-insensitive display-name uniqueness,
// and deleted-mapping tombstones persist in the DB across replicas and restarts.
func TestBugbot1_MultiReplicaAndRestartPersistence(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")
	ctx := context.Background()

	_, replicaB := env.newReplica()

	// 1. Replica A creates a group with memberAcmeID.
	recCreate := env.doOn(env.router, ctx, http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "Shared-Replica-Group",
		"externalId":  "ext-shared-1",
		"members":     []map[string]any{{"value": env.memberAcmeID}},
	}, nil)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("replica A create status = %d, want 201; body=%s", recCreate.Code, recCreate.Body.String())
	}
	var created gen.ScimGroup
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	// 2. Replica B lists groups and sees the created group and member.
	recListB := env.doOn(replicaB, ctx, http.MethodGet, `/scim/v2/Groups?filter=displayName+eq+%22shared-replica-group%22`, &owner, nil, nil)
	if recListB.Code != http.StatusOK {
		t.Fatalf("replica B list status = %d, want 200; body=%s", recListB.Code, recListB.Body.String())
	}
	var listResp gen.ScimGroupListResponse
	if err := json.Unmarshal(recListB.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal listResp: %v", err)
	}
	if listResp.TotalResults != 1 || len(listResp.Resources) != 1 || listResp.Resources[0].Id != created.Id {
		t.Fatalf("replica B did not observe replica A group: %+v", listResp)
	}
	if listResp.Resources[0].Members == nil || len(*listResp.Resources[0].Members) != 1 || (*listResp.Resources[0].Members)[0].Value != env.memberAcmeID {
		t.Fatalf("replica B members mismatch: %+v", listResp.Resources[0].Members)
	}

	// 3. Replica B rejects duplicate displayName case-insensitively with 409.
	recDupB := env.doOn(replicaB, ctx, http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "SHARED-REPLICA-GROUP",
	}, nil)
	if recDupB.Code != http.StatusConflict {
		t.Fatalf("replica B duplicate create status = %d, want 409; body=%s", recDupB.Code, recDupB.Body.String())
	}

	// 4. Replica A patches and then deletes the seeded mapping-backed group.
	recPatchMap := env.doOn(env.router, ctx, http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": env.memberAcmeID}}},
		},
	}, nil)
	if recPatchMap.Code != http.StatusOK {
		t.Fatalf("replica A patch mapped group status = %d, want 200; body=%s", recPatchMap.Code, recPatchMap.Body.String())
	}
	recDelMap := env.doOn(env.router, ctx, http.MethodDelete, "/scim/v2/Groups/"+env.mappingID, &owner, nil, nil)
	if recDelMap.Code != http.StatusNoContent {
		t.Fatalf("replica A delete mapped group status = %d, want 204; body=%s", recDelMap.Code, recDelMap.Body.String())
	}

	// 5. Simulate full pod restart (brand new Replica C) and confirm tombstoned
	// mapping group does NOT resurrect while non-deleted group remains intact.
	_, replicaC := env.newReplica()
	recListC := env.doOn(replicaC, ctx, http.MethodGet, "/scim/v2/Groups", &owner, nil, nil)
	if recListC.Code != http.StatusOK {
		t.Fatalf("replica C list status = %d, want 200; body=%s", recListC.Code, recListC.Body.String())
	}
	var listC gen.ScimGroupListResponse
	if err := json.Unmarshal(recListC.Body.Bytes(), &listC); err != nil {
		t.Fatalf("unmarshal listC: %v", err)
	}
	if listC.TotalResults != 1 || listC.Resources[0].Id != created.Id {
		t.Fatalf("replica C saw resurrected tombstoned mapping or lost group: %+v", listC.Resources)
	}

	// 6. Replica C can explicitly re-create "hugo-admins" with a fresh ULID.
	recRecreate := env.doOn(replicaC, ctx, http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "hugo-admins",
	}, nil)
	if recRecreate.Code != http.StatusCreated {
		t.Fatalf("replica C recreate hugo-admins status = %d, want 201; body=%s", recRecreate.Code, recRecreate.Body.String())
	}
}

// TestBugbot2_UnhydratedMappedGroupsDuringMutations verifies Bugbot finding #2:
// POST, PATCH, and DELETE hydrate sso_group_mappings inside the transaction
// before checking name collisions, tombstones, target existence, or sibling grants.
func TestBugbot2_UnhydratedMappedGroupsDuringMutations(t *testing.T) {
	t.Run("direct PATCH and DELETE without prior GET", func(t *testing.T) {
		env := newSCIMGroupTestEnv(t)
		owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

		// Immediately PATCH env.mappingID without ever calling GET /scim/v2/Groups.
		recPatch := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
			"schemas": []string{scim.SchemaPatchOp},
			"Operations": []map[string]any{
				{"op": "add", "path": "members", "value": []map[string]any{{"value": env.memberAcmeID}}},
			},
		}, nil)
		if recPatch.Code != http.StatusOK {
			t.Fatalf("direct PATCH on unhydrated mapping status = %d, want 200; body=%s", recPatch.Code, recPatch.Body.String())
		}
		if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
			t.Fatalf("sso:okta admin grant count = %d, want 1", got)
		}

		// Directly DELETE without prior GET and confirm tombstoned on subsequent GET.
		recDel := env.do(http.MethodDelete, "/scim/v2/Groups/"+env.mappingID, &owner, nil, nil)
		if recDel.Code != http.StatusNoContent {
			t.Fatalf("direct DELETE on mapping status = %d, want 204; body=%s", recDel.Code, recDel.Body.String())
		}
		recList := env.do(http.MethodGet, "/scim/v2/Groups", &owner, nil, nil)
		var listResp gen.ScimGroupListResponse
		if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
			t.Fatalf("unmarshal list: %v", err)
		}
		if listResp.TotalResults != 0 {
			t.Fatalf("expected 0 groups after deleting mapping, got %d", listResp.TotalResults)
		}
	})

	t.Run("DELETE preserves grant backed by unhydrated sibling mapping", func(t *testing.T) {
		env := newSCIMGroupTestEnv(t)
		ctx := context.Background()
		owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

		// Seed a second mapping "ops-admins" -> admin (okta) and pre-grant
		// memberAcmeID sso:okta admin so both mappings back the grant.
		opsMapping := corestore.SSOGroupMapping{
			ID:        corestore.NewULID(),
			AccountID: env.acmeID,
			IDP:       "okta",
			IDPGroup:  "ops-admins",
			Role:      "admin",
			ScopeType: "acct",
			ScopeID:   env.acmeID,
		}
		if err := env.store.DB().Create(&opsMapping).Error; err != nil {
			t.Fatalf("seed ops-admins mapping: %v", err)
		}
		syncer, err := grants.New(grants.Config{DB: env.store.DB(), Enforcer: env.enforcer, Clock: env.clock})
		if err != nil {
			t.Fatalf("new syncer: %v", err)
		}
		if _, err := syncer.Grant(ctx, corestore.Grant{
			AccountID: env.acmeID,
			UserID:    env.memberAcmeID,
			Role:      "admin",
			ScopeType: "acct",
			ScopeID:   env.acmeID,
			GrantedBy: "sso:okta",
			CreatedAt: env.clock.Now(),
		}); err != nil {
			t.Fatalf("seed sso grant: %v", err)
		}

		// Never call GET! Directly DELETE ops-admins; sibling hugo-admins MUST
		// be hydrated inside the tx and preserve memberAcmeID's sso:okta grant.
		recDel := env.do(http.MethodDelete, "/scim/v2/Groups/"+opsMapping.ID, &owner, nil, nil)
		if recDel.Code != http.StatusNoContent {
			t.Fatalf("direct DELETE ops-admins status = %d, want 204; body=%s", recDel.Code, recDel.Body.String())
		}
		if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
			t.Fatalf("sso:okta admin grant was dropped despite unhydrated sibling hugo-admins: count = %d, want 1", got)
		}
	})
}

// TestBugbot3_PatchRemoveMemberValueCasingAndEmptySlice verifies Bugbot finding #3:
// PATCH remove on members canonicalizes mixed-case "Value" keys and treats
// empty slice [] as a no-op rather than wiping all group members.
func TestBugbot3_PatchRemoveMemberValueCasingAndEmptySlice(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

	// Add two members to hugo-admins.
	recSeed := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{
				"op":   "add",
				"path": "members",
				"value": []map[string]any{
					{"Value": " " + env.memberAcmeID + " "},
					{"Value": env.adminAcmeID},
				},
			},
		},
	}, nil)
	if recSeed.Code != http.StatusOK {
		t.Fatalf("seed members status = %d, want 200; body=%s", recSeed.Code, recSeed.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("memberAcmeID sso:okta admin count = %d, want 1", got)
	}
	if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("adminAcmeID sso:okta admin count = %d, want 1", got)
	}

	// 1. remove with empty slice [] MUST be a no-op and MUST NOT wipe members.
	recEmpty := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "remove", "path": "members", "value": []any{}},
		},
	}, nil)
	if recEmpty.Code != http.StatusOK {
		t.Fatalf("empty remove status = %d, want 200; body=%s", recEmpty.Code, recEmpty.Body.String())
	}
	var afterEmpty gen.ScimGroup
	if err := json.Unmarshal(recEmpty.Body.Bytes(), &afterEmpty); err != nil {
		t.Fatalf("unmarshal afterEmpty: %v", err)
	}
	if afterEmpty.Members == nil || len(*afterEmpty.Members) != 2 {
		t.Fatalf("empty remove wiped members: got %+v, want 2 members", afterEmpty.Members)
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("memberAcmeID grant unexpectedly revoked on empty remove")
	}

	// 2. remove with capitalized "Value" and whitespace removes ONLY memberAcmeID.
	recRemoveOne := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{
				"op":    "remove",
				"path":  "members",
				"value": []map[string]any{{"Value": "  " + env.memberAcmeID + "  "}},
			},
		},
	}, nil)
	if recRemoveOne.Code != http.StatusOK {
		t.Fatalf("mixed-case remove status = %d, want 200; body=%s", recRemoveOne.Code, recRemoveOne.Body.String())
	}
	var afterOne gen.ScimGroup
	if err := json.Unmarshal(recRemoveOne.Body.Bytes(), &afterOne); err != nil {
		t.Fatalf("unmarshal afterOne: %v", err)
	}
	if afterOne.Members == nil || len(*afterOne.Members) != 1 || (*afterOne.Members)[0].Value != env.adminAcmeID {
		t.Fatalf("members after removing memberAcmeID = %+v, want only adminAcmeID", afterOne.Members)
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 0 {
		t.Fatalf("memberAcmeID grant not revoked after mixed-case remove: count=%d", got)
	}
	if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("adminAcmeID grant unexpectedly revoked: count=%d", got)
	}

	// 3. remove with single object {"Value": adminAcmeID} removes adminAcmeID cleanly.
	recRemoveSingle := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{
				"op":    "remove",
				"path":  "members",
				"value": map[string]any{"Value": env.adminAcmeID},
			},
		},
	}, nil)
	if recRemoveSingle.Code != http.StatusOK {
		t.Fatalf("single-object remove status = %d, want 200; body=%s", recRemoveSingle.Code, recRemoveSingle.Body.String())
	}
	var afterSingle gen.ScimGroup
	if err := json.Unmarshal(recRemoveSingle.Body.Bytes(), &afterSingle); err != nil {
		t.Fatalf("unmarshal afterSingle: %v", err)
	}
	if afterSingle.Members != nil && len(*afterSingle.Members) != 0 {
		t.Fatalf("expected 0 members after removing adminAcmeID, got %+v", afterSingle.Members)
	}
	if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", "sso:okta"); got != 0 {
		t.Fatalf("adminAcmeID grant not revoked: count=%d", got)
	}
}

// TestBugbot4_LastOwnerProtectionOnPatchAndDelete verifies Bugbot finding #4:
// Removing the last active owner via PATCH (member remove or rename) or DELETE
// returns 409 Conflict and rolls back all DB + Casbin changes, while atomic
// owner replacement in a single PATCH is allowed.
func TestBugbot4_LastOwnerProtectionOnPatchAndDelete(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	ctx := context.Background()
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

	// Add mapping "hugo-owners" -> owner (idp: okta).
	ownerMapping := corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: env.acmeID,
		IDP:       "okta",
		IDPGroup:  "hugo-owners",
		Role:      "owner",
		ScopeType: "acct",
		ScopeID:   env.acmeID,
	}
	if err := env.store.DB().Create(&ownerMapping).Error; err != nil {
		t.Fatalf("seed owner mapping: %v", err)
	}

	// Add ownerAcmeID to hugo-owners so ownerAcmeID holds sso:okta owner grant.
	recAdd := env.do(http.MethodPatch, "/scim/v2/Groups/"+ownerMapping.ID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": env.ownerAcmeID}}},
		},
	}, nil)
	if recAdd.Code != http.StatusOK {
		t.Fatalf("add ownerAcmeID to hugo-owners status = %d, want 200; body=%s", recAdd.Code, recAdd.Body.String())
	}

	// Remove ownerAcmeID's manual owner grant so sso:okta is the sole owner grant in acme.
	if err := env.store.DB().
		Where("account_id = ? AND user_id = ? AND role = ? AND granted_by = ?",
			env.acmeID, env.ownerAcmeID, "owner", grants.GrantedByManual).
		Delete(&corestore.Grant{}).Error; err != nil {
		t.Fatalf("remove manual owner grant: %v", err)
	}

	// 1. PATCH removing sole active owner -> 409 Conflict, state untouched.
	recRemoveLast := env.do(http.MethodPatch, "/scim/v2/Groups/"+ownerMapping.ID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "remove", "path": `members[value eq "` + env.ownerAcmeID + `"]`},
		},
	}, nil)
	if recRemoveLast.Code != http.StatusConflict {
		t.Fatalf("PATCH removing last owner status = %d, want 409; body=%s", recRemoveLast.Code, recRemoveLast.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.ownerAcmeID, "owner", "sso:okta"); got != 1 {
		t.Fatalf("owner grant was lost after 409 PATCH: count=%d", got)
	}

	// 2. PATCH renaming group to unmapped name -> 409 Conflict, state untouched.
	recRenameLast := env.do(http.MethodPatch, "/scim/v2/Groups/"+ownerMapping.ID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "displayName", "value": "no-longer-owners"},
		},
	}, nil)
	if recRenameLast.Code != http.StatusConflict {
		t.Fatalf("PATCH renaming last owner group status = %d, want 409; body=%s", recRenameLast.Code, recRenameLast.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.ownerAcmeID, "owner", "sso:okta"); got != 1 {
		t.Fatalf("owner grant was lost after 409 rename: count=%d", got)
	}

	// 3. DELETE group holding sole active owner -> 409 Conflict, group & grant intact.
	recDelLast := env.do(http.MethodDelete, "/scim/v2/Groups/"+ownerMapping.ID, &owner, nil, nil)
	if recDelLast.Code != http.StatusConflict {
		t.Fatalf("DELETE last owner group status = %d, want 409; body=%s", recDelLast.Code, recDelLast.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.ownerAcmeID, "owner", "sso:okta"); got != 1 {
		t.Fatalf("owner grant was lost after 409 DELETE: count=%d", got)
	}
	allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.ownerAcmeID), enforcer.DomainForAccount(env.acmeID), "scim", "admin")
	if err != nil || !allowed {
		t.Fatalf("ownerAcmeID lost Casbin permission after 409 DELETE: allowed=%v err=%v", allowed, err)
	}

	// 4. Atomic replacement of ownerAcmeID with memberAcmeID in a single PATCH -> 200 OK.
	recSwap := env.do(http.MethodPatch, "/scim/v2/Groups/"+ownerMapping.ID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "members", "value": []map[string]any{{"value": env.memberAcmeID}}},
		},
	}, nil)
	if recSwap.Code != http.StatusOK {
		t.Fatalf("atomic last-owner handoff status = %d, want 200; body=%s", recSwap.Code, recSwap.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "owner", "sso:okta"); got != 1 {
		t.Fatalf("new owner memberAcmeID grant count = %d, want 1", got)
	}
	if got := env.countGrants(env.acmeID, env.ownerAcmeID, "owner", "sso:okta"); got != 0 {
		t.Fatalf("previous owner ownerAcmeID grant count = %d, want 0", got)
	}
}

// TestBugbot5_DisabledAndRemovedUsersNotGrantedRoles verifies Bugbot finding #5:
// Disabled or removed users cannot be added to groups and are pruned before
// issuing grants during group PATCH and group rename.
func TestBugbot5_DisabledAndRemovedUsersNotGrantedRoles(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")
	now := env.clock.Now()

	disabledUserID := corestore.NewULID()
	tempUserID := corestore.NewULID()
	removedUserID := corestore.NewULID()
	strPtr := func(s string) *string { return &s }

	for _, u := range []corestore.User{
		{ID: disabledUserID, Email: "disabled@acme.test", DisplayName: strPtr("Disabled User"), AuthType: "sso", Status: "disabled", CreatedAt: now},
		{ID: tempUserID, Email: "temp@acme.test", DisplayName: strPtr("Temp User"), AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: removedUserID, Email: "removed@acme.test", DisplayName: strPtr("Removed User"), AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := env.store.DB().Create(&u).Error; err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
		if err := env.store.DB().Create(&corestore.Membership{
			ID:        corestore.NewULID(),
			AccountID: env.acmeID,
			UserID:    u.ID,
			CreatedAt: now,
		}).Error; err != nil {
			t.Fatalf("seed membership %s: %v", u.Email, err)
		}
	}

	// 1. POST with disabled user -> 400 invalidValue and zero grants.
	recCreateDisabled := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "disabled-member-group",
		"members":     []map[string]any{{"value": disabledUserID}},
	}, nil)
	if recCreateDisabled.Code != http.StatusBadRequest {
		t.Fatalf("POST with disabled user status = %d, want 400; body=%s", recCreateDisabled.Code, recCreateDisabled.Body.String())
	}

	// 2. PATCH adding disabled user to mapped group -> 400 invalidValue and zero grants.
	recPatchDisabled := env.do(http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": disabledUserID}}},
		},
	}, nil)
	if recPatchDisabled.Code != http.StatusBadRequest {
		t.Fatalf("PATCH adding disabled user status = %d, want 400; body=%s", recPatchDisabled.Code, recPatchDisabled.Body.String())
	}
	if got := env.countGrants(env.acmeID, disabledUserID, "admin", ""); got != 0 {
		t.Fatalf("disabled user received admin grant: count=%d", got)
	}

	// 3. Create unmapped group with tempUserID + removedUserID + memberAcmeID while all active.
	recUnmapped := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "pending-admins",
		"members": []map[string]any{
			{"value": tempUserID},
			{"value": removedUserID},
			{"value": env.memberAcmeID},
		},
	}, nil)
	if recUnmapped.Code != http.StatusCreated {
		t.Fatalf("create unmapped group status = %d, want 201; body=%s", recUnmapped.Code, recUnmapped.Body.String())
	}
	var unmapped gen.ScimGroup
	if err := json.Unmarshal(recUnmapped.Body.Bytes(), &unmapped); err != nil {
		t.Fatalf("unmarshal unmapped: %v", err)
	}

	// Now disable tempUserID and delete removedUserID's tenant membership, then
	// add a mapping for "promoted-admins" -> admin and rename the group to it.
	if err := env.store.DB().Table("users").Where("id = ?", tempUserID).Update("status", "disabled").Error; err != nil {
		t.Fatalf("disable tempUserID: %v", err)
	}
	if err := env.store.DB().Where("account_id = ? AND user_id = ?", env.acmeID, removedUserID).Delete(&corestore.Membership{}).Error; err != nil {
		t.Fatalf("remove membership for removedUserID: %v", err)
	}
	if err := env.store.DB().Create(&corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: env.acmeID,
		IDP:       "okta",
		IDPGroup:  "promoted-admins",
		Role:      "admin",
		ScopeType: "acct",
		ScopeID:   env.acmeID,
	}).Error; err != nil {
		t.Fatalf("seed promoted-admins mapping: %v", err)
	}
	// Delete the hydrated placeholder so rename can take "promoted-admins".
	var promotedID string
	env.store.DB().Table("sso_group_mappings").Select("id").Where("account_id = ? AND idp_group = ?", env.acmeID, "promoted-admins").Scan(&promotedID)
	recDelPromoted := env.do(http.MethodDelete, "/scim/v2/Groups/"+strings.TrimSpace(promotedID), &owner, nil, nil)
	if recDelPromoted.Code != http.StatusNoContent {
		t.Fatalf("delete promoted placeholder status = %d, want 204", recDelPromoted.Code)
	}

	recRename := env.do(http.MethodPatch, "/scim/v2/Groups/"+unmapped.Id, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "displayName", "value": "promoted-admins"},
		},
	}, nil)
	if recRename.Code != http.StatusOK {
		t.Fatalf("rename to promoted-admins status = %d, want 200; body=%s", recRename.Code, recRename.Body.String())
	}
	var promoted gen.ScimGroup
	if err := json.Unmarshal(recRename.Body.Bytes(), &promoted); err != nil {
		t.Fatalf("unmarshal promoted: %v", err)
	}
	if promoted.Members == nil || len(*promoted.Members) != 1 || (*promoted.Members)[0].Value != env.memberAcmeID {
		t.Fatalf("disabled/removed members not pruned on rename: %+v", promoted.Members)
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("active memberAcmeID admin grant count = %d, want 1", got)
	}
	if got := env.countGrants(env.acmeID, tempUserID, "admin", ""); got != 0 {
		t.Fatalf("disabled tempUserID received admin grant on rename: count=%d", got)
	}
	if got := env.countGrants(env.acmeID, removedUserID, "admin", ""); got != 0 {
		t.Fatalf("removed user received admin grant on rename: count=%d", got)
	}
}

// TestBugbot6_CaseInsensitiveMappingQuery verifies Bugbot finding #6:
// sso_group_mappings.idp_group matches SCIM displayName case-insensitively on
// create, patch, and delete.
func TestBugbot6_CaseInsensitiveMappingQuery(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

	// Seed mixed-case mapping "Hugo-MixedCase" -> admin.
	mixedMapping := corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: env.acmeID,
		IDP:       "okta",
		IDPGroup:  "Hugo-MixedCase",
		Role:      "admin",
		ScopeType: "acct",
		ScopeID:   env.acmeID,
	}
	if err := env.store.DB().Create(&mixedMapping).Error; err != nil {
		t.Fatalf("seed mixed-case mapping: %v", err)
	}

	// Create group using all-lowercase displayName "hugo-mixedcase" with memberAcmeID.
	recCreate := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "hugo-mixedcase",
		"members":     []map[string]any{{"value": env.memberAcmeID}},
	}, nil)
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create lowercase mapped group status = %d, want 201; body=%s", recCreate.Code, recCreate.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
		t.Fatalf("case-insensitive mapping did not grant admin: count=%d, want 1", got)
	}

	var created gen.ScimGroup
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	// Rename to all-uppercase "HUGO-MIXEDCASE" and remove member -> grant revoked.
	recRemove := env.do(http.MethodPatch, "/scim/v2/Groups/"+created.Id, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "displayName", "value": "HUGO-MIXEDCASE"},
			{"op": "remove", "path": "members", "value": []map[string]any{{"value": env.memberAcmeID}}},
		},
	}, nil)
	if recRemove.Code != http.StatusOK {
		t.Fatalf("patch uppercase rename+remove status = %d, want 200; body=%s", recRemove.Code, recRemove.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 0 {
		t.Fatalf("case-insensitive mapping did not revoke admin: count=%d, want 0", got)
	}
}

// TestBugbot7_CanceledIdempotencyWaiterAbortsWithoutMutating verifies Bugbot
// finding #7: when a duplicate Idempotency-Key request cancels while waiting
// for an in-flight leader (or enters with a canceled context), it returns
// immediately without falling through to execute the mutation.
func TestBugbot7_CanceledIdempotencyWaiterAbortsWithoutMutating(t *testing.T) {
	env := newSCIMGroupTestEnv(t)
	owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

	payload := map[string]any{
		"schemas":     []string{scim.SchemaGroup},
		"displayName": "canceled-waiter-group",
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	// Simulate an active in-flight leader holding the same Idempotency-Key.
	const idemKey = "idem-cancel-race"
	reqHash := hashCanonicalRequest(http.MethodPost, "/scim/v2/Groups", rawBody)
	_, replayed, releaseLeader, conflict, idemErr := env.handler.beginIdempotency(
		context.Background(), env.acmeID, http.MethodPost, "/scim/v2/Groups", idemKey, reqHash,
	)
	if replayed || conflict || idemErr != nil || releaseLeader == nil {
		t.Fatalf("leader beginIdempotency unexpected state: replayed=%v conflict=%v err=%v", replayed, conflict, idemErr)
	}

	// Start a concurrent duplicate request whose context we cancel while parked.
	waiterCtx, cancelWaiter := context.WithCancel(context.Background())
	doneCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		doneCh <- env.doOn(env.router, waiterCtx, http.MethodPost, "/scim/v2/Groups", &owner, rawBody, map[string]string{
			"Idempotency-Key": idemKey,
		})
	}()

	// Give the waiter goroutine a brief moment to block on <-call.done, then cancel it.
	time.Sleep(25 * time.Millisecond)
	cancelWaiter()

	select {
	case recWaiter := <-doneCh:
		if recWaiter.Code != http.StatusServiceUnavailable {
			t.Fatalf("canceled waiter status = %d, want 503; body=%s", recWaiter.Code, recWaiter.Body.String())
		}
	case <-time.After(2 * time.Second):
		releaseLeader()
		t.Fatal("canceled idempotency waiter did not abort promptly")
	}

	// Release the leader without committing anything and verify ZERO groups
	// were created by the canceled waiter.
	releaseLeader()
	recCheck := env.do(http.MethodGet, `/scim/v2/Groups?filter=displayName+eq+%22canceled-waiter-group%22`, &owner, nil, nil)
	if recCheck.Code != http.StatusOK {
		t.Fatalf("list after canceled waiter status = %d, want 200; body=%s", recCheck.Code, recCheck.Body.String())
	}
	var listAfterCancel gen.ScimGroupListResponse
	if err := json.Unmarshal(recCheck.Body.Bytes(), &listAfterCancel); err != nil {
		t.Fatalf("unmarshal list after cancel: %v", err)
	}
	if listAfterCancel.TotalResults != 0 {
		t.Fatalf("canceled idempotency waiter fell through and created %d group(s), want 0", listAfterCancel.TotalResults)
	}

	// Pre-canceled context on PATCH and DELETE also aborts without mutating.
	preCanceled, cancelNow := context.WithCancel(context.Background())
	cancelNow()

	recPatchCanceled := env.doOn(env.router, preCanceled, http.MethodPatch, "/scim/v2/Groups/"+env.mappingID, &owner, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "add", "path": "members", "value": []map[string]any{{"value": env.memberAcmeID}}},
		},
	}, map[string]string{"Idempotency-Key": "idem-precanceled-patch"})
	if recPatchCanceled.Code != http.StatusServiceUnavailable {
		t.Fatalf("pre-canceled PATCH status = %d, want 503; body=%s", recPatchCanceled.Code, recPatchCanceled.Body.String())
	}
	if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 0 {
		t.Fatalf("pre-canceled PATCH granted role unexpectedly: count=%d", got)
	}

	recDelCanceled := env.doOn(env.router, preCanceled, http.MethodDelete, "/scim/v2/Groups/"+env.mappingID, &owner, nil, map[string]string{
		"Idempotency-Key": "idem-precanceled-delete",
	})
	if recDelCanceled.Code != http.StatusServiceUnavailable {
		t.Fatalf("pre-canceled DELETE status = %d, want 503; body=%s", recDelCanceled.Code, recDelCanceled.Body.String())
	}
}

// TestBugbotR2_1_SupersedingMappedGroupReconcilesOrphanedGrants verifies Round 2
// Bugbot finding #1: when POST /scim/v2/Groups supersedes a FromMapping
// placeholder, hydrated members omitted from the explicit POST have their
// superseded SSO grants and Casbin groupings revoked (honoring sibling groups
// and last-owner protection) instead of being permanently orphaned.
func TestBugbotR2_1_SupersedingMappedGroupReconcilesOrphanedGrants(t *testing.T) {
	t.Run("omitted hydrated member loses SSO grant and Casbin rule while kept member transitions cleanly", func(t *testing.T) {
		env := newSCIMGroupTestEnv(t)
		ctx := context.Background()
		owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")
		domain := enforcer.DomainForAccount(env.acmeID)

		// Pre-grant memberAcmeID and adminAcmeID sso:okta admin grants (as hydrated
		// from prior SSO login under the seeded hugo-admins -> admin mapping).
		syncer, err := grants.New(grants.Config{DB: env.store.DB(), Enforcer: env.enforcer, Clock: env.clock})
		if err != nil {
			t.Fatalf("new syncer: %v", err)
		}
		for _, uid := range []string{env.memberAcmeID, env.adminAcmeID} {
			if _, err := syncer.Grant(ctx, corestore.Grant{
				AccountID: env.acmeID,
				UserID:    uid,
				Role:      "admin",
				ScopeType: "acct",
				ScopeID:   env.acmeID,
				GrantedBy: "sso:okta",
				CreatedAt: env.clock.Now(),
			}); err != nil {
				t.Fatalf("seed sso grant for %s: %v", uid, err)
			}
		}

		allowedBefore, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.memberAcmeID), domain, "member", "admin")
		if err != nil || !allowedBefore {
			t.Fatalf("expected memberAcmeID allowed member:admin before supersede: allowed=%v err=%v", allowedBefore, err)
		}

		// Directly POST explicit SCIM group "hugo-admins" containing ONLY adminAcmeID
		// (omitting hydrated memberAcmeID).
		recCreate := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
			"schemas":     []string{scim.SchemaGroup},
			"displayName": "hugo-admins",
			"members":     []map[string]any{{"value": env.adminAcmeID}},
		}, nil)
		if recCreate.Code != http.StatusCreated {
			t.Fatalf("POST superseding hugo-admins status = %d, want 201; body=%s", recCreate.Code, recCreate.Body.String())
		}
		var created gen.ScimGroup
		if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal created: %v", err)
		}

		// Omitted hydrated memberAcmeID MUST lose its orphaned sso:okta admin grant
		// and Casbin permission immediately, while keeping its manual member grant.
		if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 0 {
			t.Fatalf("omitted hydrated memberAcmeID retained orphaned sso:okta admin grant: count=%d, want 0", got)
		}
		if got := env.countGrants(env.acmeID, env.memberAcmeID, "member", grants.GrantedByManual); got != 1 {
			t.Fatalf("memberAcmeID manual member grant count = %d, want 1", got)
		}
		allowedAfter, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(env.memberAcmeID), domain, "member", "admin")
		if err != nil {
			t.Fatalf("enforce after supersede: %v", err)
		}
		if allowedAfter {
			t.Fatalf("omitted hydrated memberAcmeID retained orphaned Casbin member:admin permission")
		}

		// Retained adminAcmeID keeps sso:okta admin, and deleting the explicit group
		// cleanly revokes its sso:okta grant (preserving its manual admin grant).
		if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", "sso:okta"); got != 1 {
			t.Fatalf("retained adminAcmeID sso:okta admin grant count = %d, want 1", got)
		}
		recDel := env.do(http.MethodDelete, "/scim/v2/Groups/"+created.Id, &owner, nil, nil)
		if recDel.Code != http.StatusNoContent {
			t.Fatalf("DELETE explicit hugo-admins status = %d, want 204; body=%s", recDel.Code, recDel.Body.String())
		}
		if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", "sso:okta"); got != 0 {
			t.Fatalf("adminAcmeID sso:okta admin grant count after delete = %d, want 0", got)
		}
		if got := env.countGrants(env.acmeID, env.adminAcmeID, "admin", grants.GrantedByManual); got != 1 {
			t.Fatalf("adminAcmeID manual admin grant count = %d, want 1", got)
		}
	})

	t.Run("omitted hydrated member retains grant when still backed by sibling mapped group", func(t *testing.T) {
		env := newSCIMGroupTestEnv(t)
		ctx := context.Background()
		owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

		opsMapping := corestore.SSOGroupMapping{
			ID:        corestore.NewULID(),
			AccountID: env.acmeID,
			IDP:       "okta",
			IDPGroup:  "ops-admins",
			Role:      "admin",
			ScopeType: "acct",
			ScopeID:   env.acmeID,
		}
		if err := env.store.DB().Create(&opsMapping).Error; err != nil {
			t.Fatalf("seed ops-admins mapping: %v", err)
		}
		syncer, err := grants.New(grants.Config{DB: env.store.DB(), Enforcer: env.enforcer, Clock: env.clock})
		if err != nil {
			t.Fatalf("new syncer: %v", err)
		}
		if _, err := syncer.Grant(ctx, corestore.Grant{
			AccountID: env.acmeID,
			UserID:    env.memberAcmeID,
			Role:      "admin",
			ScopeType: "acct",
			ScopeID:   env.acmeID,
			GrantedBy: "sso:okta",
			CreatedAt: env.clock.Now(),
		}); err != nil {
			t.Fatalf("seed sso grant: %v", err)
		}

		// Supersede ops-admins with empty members; sibling hugo-admins still backs
		// memberAcmeID's sso:okta admin grant so it MUST stay.
		recCreate := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
			"schemas":     []string{scim.SchemaGroup},
			"displayName": "ops-admins",
			"members":     []map[string]any{},
		}, nil)
		if recCreate.Code != http.StatusCreated {
			t.Fatalf("POST superseding ops-admins status = %d, want 201; body=%s", recCreate.Code, recCreate.Body.String())
		}
		if got := env.countGrants(env.acmeID, env.memberAcmeID, "admin", "sso:okta"); got != 1 {
			t.Fatalf("sso:okta admin grant backed by sibling hugo-admins count = %d, want 1", got)
		}
	})

	t.Run("superseding owner mapping enforces last-owner protection and allows atomic handoff", func(t *testing.T) {
		env := newSCIMGroupTestEnv(t)
		ctx := context.Background()
		owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

		ownerMapping := corestore.SSOGroupMapping{
			ID:        corestore.NewULID(),
			AccountID: env.acmeID,
			IDP:       "okta",
			IDPGroup:  "hugo-owners",
			Role:      "owner",
			ScopeType: "acct",
			ScopeID:   env.acmeID,
		}
		if err := env.store.DB().Create(&ownerMapping).Error; err != nil {
			t.Fatalf("seed hugo-owners mapping: %v", err)
		}
		syncer, err := grants.New(grants.Config{DB: env.store.DB(), Enforcer: env.enforcer, Clock: env.clock})
		if err != nil {
			t.Fatalf("new syncer: %v", err)
		}
		if _, err := syncer.Grant(ctx, corestore.Grant{
			AccountID: env.acmeID,
			UserID:    env.ownerAcmeID,
			Role:      "owner",
			ScopeType: "acct",
			ScopeID:   env.acmeID,
			GrantedBy: "sso:okta",
			CreatedAt: env.clock.Now(),
		}); err != nil {
			t.Fatalf("seed sso owner grant: %v", err)
		}
		// Remove manual owner grant so sso:okta under hugo-owners is sole owner grant.
		if err := env.store.DB().
			Where("account_id = ? AND user_id = ? AND role = ? AND granted_by = ?",
				env.acmeID, env.ownerAcmeID, "owner", grants.GrantedByManual).
			Delete(&corestore.Grant{}).Error; err != nil {
			t.Fatalf("remove manual owner grant: %v", err)
		}

		// 1. Superseding hugo-owners omitting sole owner -> 409 mutability, rolled back.
		recReject := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
			"schemas":     []string{scim.SchemaGroup},
			"displayName": "hugo-owners",
			"members":     []map[string]any{},
		}, nil)
		if recReject.Code != http.StatusConflict {
			t.Fatalf("POST superseding sole-owner group status = %d, want 409; body=%s", recReject.Code, recReject.Body.String())
		}
		if got := env.countGrants(env.acmeID, env.ownerAcmeID, "owner", "sso:okta"); got != 1 {
			t.Fatalf("sole owner grant lost on rejected supersede: count=%d, want 1", got)
		}

		// 2. Superseding hugo-owners with memberAcmeID (atomic owner handoff) -> 201 Created.
		recHandoff := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
			"schemas":     []string{scim.SchemaGroup},
			"displayName": "hugo-owners",
			"members":     []map[string]any{{"value": env.memberAcmeID}},
		}, nil)
		if recHandoff.Code != http.StatusCreated {
			t.Fatalf("POST atomic owner handoff status = %d, want 201; body=%s", recHandoff.Code, recHandoff.Body.String())
		}
		if got := env.countGrants(env.acmeID, env.memberAcmeID, "owner", "sso:okta"); got != 1 {
			t.Fatalf("new owner memberAcmeID grant count = %d, want 1", got)
		}
		if got := env.countGrants(env.acmeID, env.ownerAcmeID, "owner", "sso:okta"); got != 0 {
			t.Fatalf("superseded ownerAcmeID grant count = %d, want 0", got)
		}
	})
}

// TestBugbotR2_2_LazySchemaInitWithOpenLazyAndRetryOnTransientFailure verifies
// Round 2 Bugbot finding #2: NewHandler and WireApp perform zero eager DB I/O
// so corestore.OpenLazy succeeds even when PostgreSQL is unreachable at boot,
// and lazy schema initialization retries cleanly after transient DB errors.
func TestBugbotR2_2_LazySchemaInitWithOpenLazyAndRetryOnTransientFailure(t *testing.T) {
	t.Run("OpenLazy unreachable postgres succeeds in NewHandler and WireApp", func(t *testing.T) {
		ctx := context.Background()
		lazyStore, err := corestore.OpenLazy(ctx, corestore.Config{
			Dialect: corestore.DialectPostgres,
			DSN:     "postgres://hugo:hugo@127.0.0.1:1/hugo?sslmode=disable&connect_timeout=1",
		})
		if err != nil {
			t.Fatalf("OpenLazy unreachable postgres: %v", err)
		}
		t.Cleanup(func() { _ = lazyStore.Close() })

		h, err := NewHandler(Config{
			Store:              lazyStore,
			SkipHandlerEnforce: true,
		})
		if err != nil {
			t.Fatalf("NewHandler with OpenLazy unreachable postgres failed: %v", err)
		}
		if h.schemaReady.Load() {
			t.Fatal("NewHandler unexpectedly marked schemaReady before any DB access")
		}

		a := &app.App{
			Config: app.Config{Role: app.RoleAPI},
			Repos:  app.NewRepos(),
		}
		a.Repos.Register("core.store", lazyStore)
		WireApp(a)
		if _, ok := a.Repos.Lookup("auth.scim.groups.handler"); !ok {
			t.Fatal("WireApp failed to register auth.scim.groups.handler under OpenLazy unreachable postgres")
		}
		if a.Server == nil {
			t.Fatal("WireApp failed to mount SCIM groups server under OpenLazy unreachable postgres")
		}
	})

	t.Run("lazy DDL retries after transient failure and initializes safely under race", func(t *testing.T) {
		env := newSCIMGroupTestEnv(t)
		ctx := context.Background()
		owner := env.principalFor(env.ownerAcmeID, env.acmeID, "acme")

		// Immediately after NewHandler, scim_groups MUST NOT exist yet (no eager DDL).
		var preCount int64
		if err := env.store.DB().Raw(
			`SELECT COUNT(1) FROM sqlite_master WHERE type = 'table' AND name = 'scim_groups'`,
		).Scan(&preCount).Error; err != nil {
			t.Fatalf("inspect sqlite_master: %v", err)
		}
		if preCount != 0 {
			t.Fatalf("scim_groups table already exists right after NewHandler (eager DDL ran)")
		}
		if env.handler.schemaReady.Load() {
			t.Fatal("handler.schemaReady should be false before first DB request")
		}

		// Simulate transient DB unavailability/read-only failure on first request.
		if err := env.store.DB().Exec("PRAGMA query_only = ON").Error; err != nil {
			t.Fatalf("enable query_only: %v", err)
		}
		recFail := env.do(http.MethodGet, "/scim/v2/Groups", &owner, nil, nil)
		if recFail.Code != http.StatusInternalServerError {
			t.Fatalf("first request during transient DB error status = %d, want 500; body=%s", recFail.Code, recFail.Body.String())
		}
		if env.handler.schemaReady.Load() {
			t.Fatal("schemaReady must remain false after failed lazy schema initialization")
		}

		// Restore DB reachability and hit the handler concurrently under -race.
		if err := env.store.DB().Exec("PRAGMA query_only = OFF").Error; err != nil {
			t.Fatalf("disable query_only: %v", err)
		}
		var wg sync.WaitGroup
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				rec := env.do(http.MethodGet, "/scim/v2/Groups", &owner, nil, nil)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent retry %d status = %d, want 200; body=%s", idx, rec.Code, rec.Body.String())
				}
			}(i)
		}
		wg.Wait()

		if !env.handler.schemaReady.Load() {
			t.Fatal("schemaReady should be true after successful retry")
		}

		// Confirm audit_events was also lazily detected by writing a group and verifying
		// a real hash-chained audit row exists.
		recCreate := env.do(http.MethodPost, "/scim/v2/Groups", &owner, map[string]any{
			"schemas":     []string{scim.SchemaGroup},
			"displayName": "lazy-boot-group",
		}, nil)
		if recCreate.Code != http.StatusCreated {
			t.Fatalf("POST after lazy init recovery status = %d, want 201; body=%s", recCreate.Code, recCreate.Body.String())
		}
		var auditCount int64
		if err := env.store.DB().Table("audit_events").Where("account_id = ? AND action = ?", env.acmeID, auditActionCreated).Count(&auditCount).Error; err != nil {
			t.Fatalf("count audit_events: %v", err)
		}
		if auditCount != 1 {
			t.Fatalf("audit_events created count = %d, want 1 (lazy audit table detection failed)", auditCount)
		}
		if err := env.auditChain.Verify(ctx, env.acmeID); err != nil {
			t.Fatalf("audit chain verify failed after lazy init: %v", err)
		}
	})
}
