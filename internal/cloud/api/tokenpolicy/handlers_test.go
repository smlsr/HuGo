package tokenpolicy

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	authtp "github.com/hugo-ai/hugo/internal/auth/tokenpolicy"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

type apiHarness struct {
	router     chi.Router
	svc        *authtp.Service
	enf        *authzenforcer.Enforcer
	idemRepo   *corefakes.MemoryRepo[httpx.IdempotencyRecord]
	notifier   *authtp.MemoryReauthNotifier
	auditChain *approvals.AuditChain
	db         *gorm.DB
	now        time.Time

	acctA      string
	acctB      string
	ownerA     string
	ownerA2    string
	viewerA    string
	operatorID string
	ownerB     string
	deviceID   string
	devicePriv ed25519.PrivateKey
}

func newAPIHarness(t *testing.T) *apiHarness {
	t.Helper()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	db, err := gorm.Open(corestore.NewSQLiteDialector("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{
		Logger: logger.Discard,
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	ctx := context.Background()
	if err := corestore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("core migrate: %v", err)
	}
	botRunner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := botRunner.Up(ctx); err != nil {
		t.Fatalf("botRunner.Up: %v", err)
	}
	if err := storedevices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices cloud migrate: %v", err)
	}
	appStore, err := approvals.OpenGORM(db)
	if err != nil {
		t.Fatalf("approvals OpenGORM: %v", err)
	}

	idemRepo := corefakes.NewMemoryRepo(
		httpx.IdempotencyRecordID,
		corefakes.WithClone(httpx.CloneIdempotencyRecord),
	)

	h := &apiHarness{
		now:        now,
		db:         db,
		idemRepo:   idemRepo,
		acctA:      "01J00000000000000000000010",
		acctB:      "01J00000000000000000000020",
		ownerA:     "01J00000000000000000000001",
		ownerA2:    "01J00000000000000000000004",
		viewerA:    "01J00000000000000000000002",
		operatorID: "01J00000000000000000000009",
		ownerB:     "01J00000000000000000000003",
		deviceID:   "01J00000000000000000000105",
		notifier:   authtp.NewMemoryReauthNotifier(),
		auditChain: appStore.AuditChain(),
	}

	tpStore, err := storetp.OpenGORM(ctx, db, func() time.Time { return h.now })
	if err != nil {
		t.Fatalf("tokenpolicy OpenGORM: %v", err)
	}

	// Seed two tenants and personas.
	if err := db.Create(&corestore.Account{ID: h.acctA, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed acctA: %v", err)
	}
	if err := db.Create(&corestore.Account{ID: h.acctB, Name: "Beta Labs", Slug: "beta", PlanID: "pro", CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed acctB: %v", err)
	}
	seedUser := func(id, email, name string) {
		n := name
		if err := db.Create(&corestore.User{ID: id, Email: email, DisplayName: &n, AuthType: "sso", Status: "active", CreatedAt: now}).Error; err != nil {
			t.Fatalf("seed user %s: %v", email, err)
		}
	}
	seedUser(h.ownerA, "owner@acme.test", "Owner Acme")
	seedUser(h.ownerA2, "admin@acme.test", "Admin Acme")
	seedUser(h.viewerA, "viewer@acme.test", "Viewer Acme")
	seedUser(h.operatorID, "operator@hugo.test", "Platform Operator")
	seedUser(h.ownerB, "owner@beta.test", "Owner Beta")

	seedMember := func(id, acct, user, role string) {
		if err := db.Create(&corestore.Membership{ID: id, AccountID: acct, UserID: user, CreatedAt: now}).Error; err != nil {
			t.Fatalf("seed membership: %v", err)
		}
		if err := db.Create(&corestore.Grant{ID: "G" + id[1:], AccountID: acct, UserID: user, Role: role, ScopeType: "account", ScopeID: acct, GrantedBy: user, CreatedAt: now}).Error; err != nil {
			t.Fatalf("seed grant: %v", err)
		}
	}
	seedMember("01J00000000000000000000011", h.acctA, h.ownerA, "owner")
	seedMember("01J00000000000000000000014", h.acctA, h.ownerA2, "admin")
	seedMember("01J00000000000000000000012", h.acctA, h.viewerA, "viewer")
	seedMember("01J00000000000000000000013", h.acctA, h.operatorID, "viewer")
	seedMember("01J00000000000000000000021", h.acctB, h.ownerB, "owner")

	devPub, devPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate device key: %v", err)
	}
	h.devicePriv = devPriv
	if err := db.Table("devices").Create(map[string]any{
		"id":         h.deviceID,
		"account_id": h.acctA,
		"name":       "Atlas Companion Box",
		"kind":       "companion",
		"public_key": []byte(devPub),
		"created_at": now,
	}).Error; err != nil {
		t.Fatalf("seed device: %v", err)
	}

	if _, err := authzload.LoadDefaultGORM(ctx, db); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: db})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	h.enf = enf
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(h.ownerA), "role:owner", authzenforcer.DomainForAccount(h.acctA)); err != nil {
		t.Fatalf("grant ownerA: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(h.ownerA2), "role:admin", authzenforcer.DomainForAccount(h.acctA)); err != nil {
		t.Fatalf("grant ownerA2: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(h.viewerA), "role:viewer", authzenforcer.DomainForAccount(h.acctA)); err != nil {
		t.Fatalf("grant viewerA: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(h.operatorID), "role:operator", authzenforcer.PlatformDomain); err != nil {
		t.Fatalf("grant operator: %v", err)
	}
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(h.ownerB), "role:owner", authzenforcer.DomainForAccount(h.acctB)); err != nil {
		t.Fatalf("grant ownerB: %v", err)
	}

	svc, err := authtp.NewService(authtp.Config{
		Store:    tpStore,
		CoreDB:   db,
		Notifier: h.notifier,
		Auditor:  h.auditChain,
		Clock:    func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatalf("authtp.NewService: %v", err)
	}
	h.svc = svc

	handler, err := NewHandler(Config{
		Service:         svc,
		Authorizer:      enf,
		RefusalAuditor:  authzenforcer.NewAuditChainAdapter(h.auditChain),
		IdempotencyRepo: idemRepo,
		Clock:           func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, handler), r)
	h.router = r
	return h
}

func (h *apiHarness) do(t *testing.T, method, path string, body any, userID, accountID string) *httptest.ResponseRecorder {
	return h.doWithHeaders(t, method, path, body, userID, accountID, nil)
}

func (h *apiHarness) doWithHeaders(t *testing.T, method, path string, body any, userID, accountID string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if userID != "" {
		ctx := authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
			Subject:   authzenforcer.SubjectForUser(userID),
			AccountID: accountID,
		})
		if accountID != "" {
			ctx = ports.WithAccount(ctx, accountID)
		}
		req = req.WithContext(ctx)
	}
	rr := httptest.NewRecorder()
	h.router.ServeHTTP(rr, req)
	return rr
}

// TestAC1_TenantPolicyCRUDPlatformBoundsAndIssuedSessionExpiry verifies:
//   - Tenant admin lists all 5 token classes with platform min/max bounds.
//   - Tenant admin attempting to exceed platform max ceiling gets 422 validation_failed.
//   - Tenant admin updating within bounds persists and newly issued tokens reflect exact TTLs.
//   - Viewer (token_policy:read only) can read (200) but is denied admin write (403).
func TestAC1_TenantPolicyCRUDPlatformBoundsAndIssuedSessionExpiry(t *testing.T) {
	h := newAPIHarness(t)

	// Viewer can read all 5 token policies.
	rec := h.do(t, http.MethodGet, "/api/v1/token-policies", nil, h.viewerA, h.acctA)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer GET /api/v1/token-policies: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var list gen.TokenPolicyList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(list.Items) != 5 {
		t.Fatalf("expected 5 token classes, got %d", len(list.Items))
	}

	// Viewer attempting PUT is denied with 403 via Casbin token_policy:admin.
	rec = h.do(t, http.MethodPut, "/api/v1/token-policies/companion_daemon", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1800,
		MaxLifetimeSeconds: 86400,
		IdleExpirySeconds:  7200,
	}, h.viewerA, h.acctA)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer PUT /api/v1/token-policies/companion_daemon: want 403, got %d", rec.Code)
	}

	// Owner attempting to exceed platform ceiling gets 422 validation_failed.
	rec = h.do(t, http.MethodPut, "/api/v1/token-policies/companion_daemon", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   3600,
		MaxLifetimeSeconds: 99999999, // exceeds 7776000 ceiling
		IdleExpirySeconds:  604800,
	}, h.ownerA, h.acctA)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("exceed platform ceiling: want 422, got %d (%s)", rec.Code, rec.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 422 problem: %v", err)
	}
	if prob.Code != httpx.CodeValidationFailed {
		t.Fatalf("expected code %q, got %q", httpx.CodeValidationFailed, prob.Code)
	}

	// Owner updates within bounds -> 200 and persisted.
	notifyBefore := int64(600)
	rec = h.do(t, http.MethodPut, "/api/v1/token-policies/companion_daemon", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:          1800,
		MaxLifetimeSeconds:        1209600,
		IdleExpirySeconds:         259200,
		ReauthNotifyBeforeSeconds: &notifyBefore,
	}, h.ownerA, h.acctA)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner valid PUT: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var saved gen.TokenPolicy
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved policy: %v", err)
	}
	if saved.AccessTtlSeconds != 1800 || saved.MaxLifetimeSeconds != 1209600 || saved.IdleExpirySeconds != 259200 {
		t.Fatalf("unexpected saved policy: %+v", saved)
	}

	// Newly issued companion_daemon session reflects configured TTLs and JWT exp.
	sess, err := h.svc.IssueClassSession(context.Background(), authtp.SessionIssueInput{
		AccountID:   h.acctA,
		AccountSlug: "acme",
		UserID:      h.ownerA,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceID:    h.deviceID,
	})
	if err != nil {
		t.Fatalf("IssueClassSession: %v", err)
	}
	if !sess.ExpiresAt.Equal(h.now.Add(1800 * time.Second)) {
		t.Fatalf("want expires_at=%s, got %s", h.now.Add(1800*time.Second), sess.ExpiresAt)
	}
	if !sess.MaxExpiresAt.Equal(h.now.Add(1209600 * time.Second)) {
		t.Fatalf("want max_expires_at=%s, got %s", h.now.Add(1209600*time.Second), sess.MaxExpiresAt)
	}
	if !sess.IdleExpiresAt.Equal(h.now.Add(259200 * time.Second)) {
		t.Fatalf("want idle_expires_at=%s, got %s", h.now.Add(259200*time.Second), sess.IdleExpiresAt)
	}
	if _, claims, err := dev.VerifyToken(*sess.AccessToken, h.svc.PublicKey(), h.now); err != nil || claims.Expires != h.now.Add(1800*time.Second).Unix() {
		t.Fatalf("access JWT verification failed: err=%v claims=%+v", err, claims)
	}
}

func TestAC1_NilAuthorizerFailsClosed503(t *testing.T) {
	h := newAPIHarness(t)
	failClosedHandler, err := NewHandler(Config{
		Service:        h.svc,
		Authorizer:     nil,
		SkipAuthzCheck: false,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	r := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, failClosedHandler), r)

	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "tenant_list", method: http.MethodGet, path: "/api/v1/token-policies"},
		{name: "tenant_put", method: http.MethodPut, path: "/api/v1/token-policies/web_session", body: `{"access_ttl_seconds":900,"max_lifetime_seconds":86400,"idle_expiry_seconds":3600}`},
		{name: "platform_list", method: http.MethodGet, path: "/api/v1/platform/token-policies"},
		{name: "platform_put", method: http.MethodPut, path: "/api/v1/platform/token-policies/web_session", body: `{"default_access_ttl_seconds":900,"default_max_lifetime_seconds":86400,"default_idle_expiry_seconds":3600,"min_access_ttl_seconds":60,"max_access_ttl_seconds":3600,"max_lifetime_ceiling_seconds":604800}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			ctx := authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
				Subject:   authzenforcer.SubjectForUser(h.ownerA),
				AccountID: h.acctA,
			})
			req = req.WithContext(ports.WithAccount(ctx, h.acctA))
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)
			if rr.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s: want 503, got %d (%s)", tc.name, rr.Code, rr.Body.String())
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rr.Body.Bytes(), &prob); err != nil {
				t.Fatalf("decode 503 problem: %v", err)
			}
			if prob.Code != httpx.CodeUnavailable {
				t.Fatalf("%s: want code %q, got %q", tc.name, httpx.CodeUnavailable, prob.Code)
			}
		})
	}
}

func TestAC1_PutTokenPolicyIdempotencyScopedPerPrincipal(t *testing.T) {
	h := newAPIHarness(t)
	headers := map[string]string{httpx.HeaderIdempotencyKey: "shared-idem-key-1"}

	// Owner A writes access_ttl=1200 with shared-idem-key-1 -> 200.
	rec1 := h.doWithHeaders(t, http.MethodPut, "/api/v1/token-policies/web_session", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1200,
		MaxLifetimeSeconds: 1209600,
		IdleExpirySeconds:  259200,
	}, h.ownerA, h.acctA, headers)
	if rec1.Code != http.StatusOK {
		t.Fatalf("ownerA PUT: want 200, got %d (%s)", rec1.Code, rec1.Body.String())
	}

	// Admin A2 (different principal in the SAME tenant) uses the SAME Idempotency-Key
	// with a DIFFERENT body -> must NOT collide (scoped per principal).
	rec2 := h.doWithHeaders(t, http.MethodPut, "/api/v1/token-policies/web_session", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1500,
		MaxLifetimeSeconds: 1209600,
		IdleExpirySeconds:  259200,
	}, h.ownerA2, h.acctA, headers)
	if rec2.Code != http.StatusOK {
		t.Fatalf("ownerA2 PUT with same key: want 200, got %d (%s)", rec2.Code, rec2.Body.String())
	}

	// Owner A reusing the same key with a DIFFERENT body gets 409 idempotency_key_reuse.
	recConflict := h.doWithHeaders(t, http.MethodPut, "/api/v1/token-policies/web_session", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1800,
		MaxLifetimeSeconds: 1209600,
		IdleExpirySeconds:  259200,
	}, h.ownerA, h.acctA, headers)
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("same principal key reuse with different body: want 409, got %d (%s)", recConflict.Code, recConflict.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(recConflict.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 409 problem: %v", err)
	}
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("want code %q, got %q", httpx.CodeIdempotencyKeyReuse, prob.Code)
	}

	// Malformed Idempotency-Key passes through untouched to httpx and returns 400.
	recBad := h.doWithHeaders(t, http.MethodPut, "/api/v1/token-policies/web_session", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1200,
		MaxLifetimeSeconds: 1209600,
		IdleExpirySeconds:  259200,
	}, h.ownerA, h.acctA, map[string]string{httpx.HeaderIdempotencyKey: "bad key with spaces"})
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("malformed Idempotency-Key: want 400, got %d (%s)", recBad.Code, recBad.Body.String())
	}
}

func TestAC1_PutTokenPolicyViewerDeniedBeforeIdempotency(t *testing.T) {
	h := newAPIHarness(t)

	rec := h.doWithHeaders(t, http.MethodPut, "/api/v1/token-policies/companion_daemon", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1800,
		MaxLifetimeSeconds: 86400,
		IdleExpirySeconds:  7200,
	}, h.viewerA, h.acctA, map[string]string{httpx.HeaderIdempotencyKey: "viewer-denied-key"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer PUT with Idempotency-Key: want 403, got %d (%s)", rec.Code, rec.Body.String())
	}

	page, err := h.idemRepo.List(ports.WithAccount(context.Background(), h.acctA), ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list idempotency repo: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected 0 idempotency records written for 403-denied viewer, got %d", len(page.Items))
	}
}

// TestAC2_PlatformOperatorBoundsAuthorizationAndClamping verifies:
//   - Non-operator (tenant owner) is denied platform:read and platform:admin with 403.
//   - Platform operator reads and tightens platform bounds with 200 and audit trail.
//   - Tenant writes exceeding the tightened platform ceiling are rejected with 422.
func TestAC2_PlatformOperatorBoundsAuthorizationAndClamping(t *testing.T) {
	h := newAPIHarness(t)

	// Tenant owner cannot read or write platform token policies.
	rec := h.do(t, http.MethodGet, "/api/v1/platform/token-policies", nil, h.ownerA, h.acctA)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tenant owner GET /api/v1/platform/token-policies: want 403, got %d", rec.Code)
	}
	rec = h.do(t, http.MethodPut, "/api/v1/platform/token-policies/subagent_worker", gen.PlatformTokenPolicyPutRequest{
		DefaultAccessTtlSeconds:   600,
		DefaultMaxLifetimeSeconds: 43200,
		DefaultIdleExpirySeconds:  1800,
		MinAccessTtlSeconds:       120,
		MaxAccessTtlSeconds:       1800,
		MaxLifetimeCeilingSeconds: 86400,
	}, h.ownerA, h.acctA)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tenant owner PUT /api/v1/platform/token-policies: want 403, got %d", rec.Code)
	}

	// Platform operator lists all 5 classes -> 200.
	rec = h.do(t, http.MethodGet, "/api/v1/platform/token-policies", nil, h.operatorID, h.acctA)
	if rec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/v1/platform/token-policies: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Platform operator tightens subagent_worker ceiling to 86400s (24h).
	rec = h.do(t, http.MethodPut, "/api/v1/platform/token-policies/subagent_worker", gen.PlatformTokenPolicyPutRequest{
		DefaultAccessTtlSeconds:   600,
		DefaultMaxLifetimeSeconds: 43200,
		DefaultIdleExpirySeconds:  1800,
		MinAccessTtlSeconds:       120,
		MaxAccessTtlSeconds:       1800,
		MaxLifetimeCeilingSeconds: 86400,
	}, h.operatorID, h.acctA)
	if rec.Code != http.StatusOK {
		t.Fatalf("operator PUT /api/v1/platform/token-policies/subagent_worker: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Tenant owner attempting to set 172800s (above new 86400s ceiling) gets 422.
	rec = h.do(t, http.MethodPut, "/api/v1/token-policies/subagent_worker", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   600,
		MaxLifetimeSeconds: 172800,
		IdleExpirySeconds:  1800,
	}, h.ownerA, h.acctA)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("tenant exceeding tightened platform ceiling: want 422, got %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestAC2_PlatformRoutesPassRealMiddleware(t *testing.T) {
	const (
		platAcctID = "01J0000000000000000000PLAT"
		platUserID = "01J00000000000000000PLAT01"
	)

	mountWithRealMiddleware := func(t *testing.T, grantInAcctDomain bool) chi.Router {
		t.Helper()
		h := newAPIHarness(t)
		ctx := context.Background()

		if _, err := h.enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(platUserID), "role:operator", authzenforcer.PlatformDomain); err != nil {
			t.Fatalf("grant operator in *: %v", err)
		}
		if grantInAcctDomain {
			if _, err := h.enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(platUserID), "role:operator", authzenforcer.DomainForAccount(platAcctID)); err != nil {
				t.Fatalf("grant operator in acct:PLAT: %v", err)
			}
		}

		authn := authzenforcer.AuthenticatorFunc(func(_ context.Context, r *http.Request) (authzenforcer.Principal, error) {
			switch r.Header.Get("X-Test-Caller") {
			case "operator":
				return authzenforcer.Principal{
					Subject:   authzenforcer.SubjectForUser(platUserID),
					UserID:    platUserID,
					AccountID: platAcctID,
				}, nil
			case "owner":
				return authzenforcer.Principal{
					Subject:   authzenforcer.SubjectForUser(h.ownerA),
					UserID:    h.ownerA,
					AccountID: h.acctA,
				}, nil
			default:
				return authzenforcer.Principal{}, authzenforcer.ErrUnauthenticated
			}
		})

		mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
			Enforcer:      h.enf,
			Authenticator: authn,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		handler, err := NewHandler(Config{
			Service:         h.svc,
			Authorizer:      h.enf,
			IdempotencyRepo: h.idemRepo,
			Clock:           func() time.Time { return h.now },
			SkipAuthzCheck:  false,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		r := chi.NewRouter()
		r.Use(mw.Handler)
		gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, handler), r)
		return r
	}

	t.Run("operator_with_star_and_platform_account_grant_succeeds", func(t *testing.T) {
		r := mountWithRealMiddleware(t, true)

		reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/platform/token-policies", nil)
		reqGet.Header.Set("X-Test-Caller", "operator")
		rrGet := httptest.NewRecorder()
		r.ServeHTTP(rrGet, reqGet)
		if rrGet.Code != http.StatusOK {
			t.Fatalf("operator GET /api/v1/platform/token-policies: want 200, got %d (%s)", rrGet.Code, rrGet.Body.String())
		}

		putBody := `{"default_access_ttl_seconds":900,"default_max_lifetime_seconds":86400,"default_idle_expiry_seconds":3600,"min_access_ttl_seconds":60,"max_access_ttl_seconds":3600,"max_lifetime_ceiling_seconds":604800}`
		reqPut := httptest.NewRequest(http.MethodPut, "/api/v1/platform/token-policies/subagent_worker", strings.NewReader(putBody))
		reqPut.Header.Set("Content-Type", "application/json")
		reqPut.Header.Set("X-Test-Caller", "operator")
		rrPut := httptest.NewRecorder()
		r.ServeHTTP(rrPut, reqPut)
		if rrPut.Code != http.StatusOK {
			t.Fatalf("operator PUT /api/v1/platform/token-policies/subagent_worker: want 200, got %d (%s)", rrPut.Code, rrPut.Body.String())
		}

		reqOwner := httptest.NewRequest(http.MethodGet, "/api/v1/platform/token-policies", nil)
		reqOwner.Header.Set("X-Test-Caller", "owner")
		rrOwner := httptest.NewRecorder()
		r.ServeHTTP(rrOwner, reqOwner)
		if rrOwner.Code != http.StatusForbidden {
			t.Fatalf("owner GET /api/v1/platform/token-policies: want 403, got %d (%s)", rrOwner.Code, rrOwner.Body.String())
		}
	})

	t.Run("operator_granted_only_in_star_succeeds_via_platform_wildcard", func(t *testing.T) {
		r := mountWithRealMiddleware(t, false)

		reqGet := httptest.NewRequest(http.MethodGet, "/api/v1/platform/token-policies", nil)
		reqGet.Header.Set("X-Test-Caller", "operator")
		rrGet := httptest.NewRecorder()
		r.ServeHTTP(rrGet, reqGet)
		if rrGet.Code != http.StatusOK {
			t.Fatalf("expected middleware to allow operator granted in * via platformWildcard (G-047 resolved), got %d (%s)", rrGet.Code, rrGet.Body.String())
		}
	})
}

// TestAC3_CompanionAndSubagentReauthAtomicConsumptionAndHumanAlert verifies:
//   - Expired companion_daemon submits createReauthRequest with parked_run_id -> 201 + urgent account-wide human-endpoint notification.
//   - Cross-tenant ownerB attempting to approve acctA's request gets 404 (not 403, no existence leak).
//   - Owner lists pending request (without challenge_hash) and approves -> 200.
//   - Companion polls with poll_secret -> atomically consumed once with fresh class-scoped Session.
//   - Re-polling with the same poll_secret returns uniform 401 invalid_credentials.
//   - Subagent worker with expired JWT proof follows the same deterministic flow.
func TestAC3_CompanionAndSubagentReauthAtomicConsumptionAndHumanAlert(t *testing.T) {
	h := newAPIHarness(t)
	runID := "01J00000000000000000000601"

	// 1. Companion daemon initiates reauth with Ed25519 device proof.
	proof := authtp.SignDeviceReauthProof(h.devicePriv, gen.TokenClassCompanionDaemon, h.deviceID, runID, "token_expired")
	rec := h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests", gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &h.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof,
	}, "", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("createReauthRequest: want 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", rec.Header().Get("Cache-Control"))
	}
	var created gen.ReauthRequestCreateResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.PollSecret == "" || created.Status != gen.ReauthStatusPending {
		t.Fatalf("unexpected create response: %+v", created)
	}

	// Verify urgent account-wide human-endpoint alert was dispatched (companions excluded).
	alerts := h.notifier.Alerts()
	if len(alerts) != 1 {
		t.Fatalf("expected 1 urgent reauth alert, got %d", len(alerts))
	}
	if alerts[0].Scope != authtp.ReauthAlertScope || alerts[0].Priority != authtp.ReauthAlertPriority || !alerts[0].ExcludeCompanions {
		t.Fatalf("alert did not target urgent account-wide human endpoints: %+v", alerts[0])
	}
	if alerts[0].ParkedRunID != runID {
		t.Fatalf("expected parked_run_id=%s in alert, got %q", runID, alerts[0].ParkedRunID)
	}

	// 2. Cross-tenant ownerB attempting to approve acctA's request gets 404 (not 403).
	rec = h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+created.RequestId+"/approve", gen.ReauthRequestApproveRequest{
		Decision: gen.ReauthDecisionApprove,
	}, h.ownerB, h.acctB)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant approve: want 404, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 3. Owner lists pending requests and sees parked_run_id and device_name.
	rec = h.do(t, http.MethodGet, "/api/v1/auth/reauth/requests", nil, h.ownerA, h.acctA)
	if rec.Code != http.StatusOK {
		t.Fatalf("listReauthRequests: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var pendingList gen.ReauthRequestList
	if err := json.Unmarshal(rec.Body.Bytes(), &pendingList); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(pendingList.Items) != 1 || pendingList.Items[0].Id != created.RequestId {
		t.Fatalf("unexpected pending list: %+v", pendingList.Items)
	}
	if pendingList.Items[0].ParkedRunId == nil || *pendingList.Items[0].ParkedRunId != runID {
		t.Fatalf("expected parked_run_id=%s in list, got %v", runID, pendingList.Items[0].ParkedRunId)
	}

	// 4. Poll while still pending returns status=pending without session.
	rec = h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+created.RequestId+"/poll", gen.ReauthRequestPollRequest{
		PollSecret: &created.PollSecret,
	}, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("poll pending: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var pendingPoll gen.ReauthRequestPollResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pendingPoll); err != nil {
		t.Fatalf("decode pending poll: %v", err)
	}
	if pendingPoll.Status != gen.ReauthStatusPending || pendingPoll.Session != nil {
		t.Fatalf("expected pending without session, got %+v", pendingPoll)
	}

	// 5. Wrong poll_secret returns uniform 401 invalid_credentials.
	wrongSecret := "rps_wrong_secret"
	rec = h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+created.RequestId+"/poll", gen.ReauthRequestPollRequest{
		PollSecret: &wrongSecret,
	}, "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong poll_secret: want 401, got %d", rec.Code)
	}

	// 6. Owner approves -> 200.
	rec = h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+created.RequestId+"/approve", gen.ReauthRequestApproveRequest{
		Decision: gen.ReauthDecisionApprove,
	}, h.ownerA, h.acctA)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner approve: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 7. Companion polls -> atomically consumed once, returns fresh companion_daemon Session.
	rec = h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+created.RequestId+"/poll", gen.ReauthRequestPollRequest{
		PollSecret: &created.PollSecret,
	}, "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("poll approved: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var consumedPoll gen.ReauthRequestPollResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &consumedPoll); err != nil {
		t.Fatalf("decode consumed poll: %v", err)
	}
	if consumedPoll.Status != gen.ReauthStatusConsumed || consumedPoll.Session == nil {
		t.Fatalf("expected consumed with fresh session, got %+v", consumedPoll)
	}
	if consumedPoll.Session.TokenClass == nil || *consumedPoll.Session.TokenClass != gen.TokenClassCompanionDaemon {
		t.Fatalf("expected companion_daemon session, got %v", consumedPoll.Session.TokenClass)
	}

	// 8. Re-polling with the same poll_secret returns uniform 401 invalid_credentials.
	rec = h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+created.RequestId+"/poll", gen.ReauthRequestPollRequest{
		PollSecret: &created.PollSecret,
	}, "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("replay poll: want 401, got %d (%s)", rec.Code, rec.Body.String())
	}
	var replayProb httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &replayProb); err != nil {
		t.Fatalf("decode replay problem: %v", err)
	}
	if replayProb.Code != httpx.CodeInvalidCredentials {
		t.Fatalf("replay problem code: want %q, got %q", httpx.CodeInvalidCredentials, replayProb.Code)
	}

	// 9. Subagent worker with expired signed EdDSA JWT proof also succeeds cleanly.
	expiredSess, err := h.svc.IssueClassSession(context.Background(), authtp.SessionIssueInput{
		AccountID:   h.acctA,
		AccountSlug: "acme",
		UserID:      h.ownerA,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassSubagentWorker,
	})
	if err != nil {
		t.Fatalf("issue subagent session: %v", err)
	}
	// Advance past access_ttl so the subagent JWT is expired.
	h.now = h.now.Add(2 * time.Hour)
	subRunID := "01J00000000000000000000602"
	rec = h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests", gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassSubagentWorker,
		SessionId:   expiredSess.SessionId,
		ParkedRunId: &subRunID,
		Reason:      "token_expired",
		Proof:       expiredSess.AccessToken,
	}, "", "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("subagent createReauthRequest with expired JWT: want 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	if h.notifier.Count() != 2 {
		t.Fatalf("expected 2 urgent alerts total, got %d", h.notifier.Count())
	}
}

func TestAC3_CreateReauthIdempotentReplayRotatesSecret(t *testing.T) {
	h := newAPIHarness(t)
	runID := "01J00000000000000000000610"
	proof := authtp.SignDeviceReauthProof(h.devicePriv, gen.TokenClassCompanionDaemon, h.deviceID, runID, "token_expired")
	body := gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &h.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof,
	}
	headers := map[string]string{httpx.HeaderIdempotencyKey: "reauth-idem-rotate-1"}

	// First public POST with Idempotency-Key succeeds (no 401 missing account!).
	rec1 := h.doWithHeaders(t, http.MethodPost, "/api/v1/auth/reauth/requests", body, "", "", headers)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first createReauthRequest with Idempotency-Key: want 201, got %d (%s)", rec1.Code, rec1.Body.String())
	}
	var resp1 gen.ReauthRequestCreateResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatalf("decode resp1: %v", err)
	}
	if h.notifier.Count() != 1 {
		t.Fatalf("expected 1 notification, got %d", h.notifier.Count())
	}

	// Replay with same Idempotency-Key & matching fields rotates poll_secret in place
	// with the same request_id and NO duplicate notification.
	rec2 := h.doWithHeaders(t, http.MethodPost, "/api/v1/auth/reauth/requests", body, "", "", headers)
	if rec2.Code != http.StatusCreated {
		t.Fatalf("replayed createReauthRequest: want 201, got %d (%s)", rec2.Code, rec2.Body.String())
	}
	var resp2 gen.ReauthRequestCreateResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &resp2); err != nil {
		t.Fatalf("decode resp2: %v", err)
	}
	if resp2.RequestId != resp1.RequestId {
		t.Fatalf("replay created new request_id %q, want %q", resp2.RequestId, resp1.RequestId)
	}
	if resp2.PollSecret == "" || resp2.PollSecret == resp1.PollSecret {
		t.Fatalf("expected replay to rotate poll_secret, got old=%q new=%q", resp1.PollSecret, resp2.PollSecret)
	}
	if h.notifier.Count() != 1 {
		t.Fatalf("replay must not send a second notification, got count=%d", h.notifier.Count())
	}

	// Old secret must return 401 immediately; new secret succeeds!
	recOld := h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+resp1.RequestId+"/poll", gen.ReauthRequestPollRequest{
		PollSecret: &resp1.PollSecret,
	}, "", "")
	if recOld.Code != http.StatusUnauthorized {
		t.Fatalf("old rotated poll_secret: want 401, got %d (%s)", recOld.Code, recOld.Body.String())
	}
	recNew := h.do(t, http.MethodPost, "/api/v1/auth/reauth/requests/"+resp2.RequestId+"/poll", gen.ReauthRequestPollRequest{
		PollSecret: &resp2.PollSecret,
	}, "", "")
	if recNew.Code != http.StatusOK {
		t.Fatalf("new rotated poll_secret: want 200, got %d (%s)", recNew.Code, recNew.Body.String())
	}
}

func TestAC3_CreateReauthIdempotencyKeyReuse409(t *testing.T) {
	h := newAPIHarness(t)
	runID := "01J00000000000000000000611"
	proof1 := authtp.SignDeviceReauthProof(h.devicePriv, gen.TokenClassCompanionDaemon, h.deviceID, runID, "token_expired")
	headers := map[string]string{httpx.HeaderIdempotencyKey: "reauth-idem-reuse-1"}

	rec1 := h.doWithHeaders(t, http.MethodPost, "/api/v1/auth/reauth/requests", gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &h.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof1,
	}, "", "", headers)
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first create: want 201, got %d (%s)", rec1.Code, rec1.Body.String())
	}

	// Reusing the same key with a different reason returns 409 idempotency_key_reuse.
	proof2 := authtp.SignDeviceReauthProof(h.devicePriv, gen.TokenClassCompanionDaemon, h.deviceID, runID, "idle_expired")
	rec2 := h.doWithHeaders(t, http.MethodPost, "/api/v1/auth/reauth/requests", gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &h.deviceID,
		ParkedRunId: &runID,
		Reason:      "idle_expired",
		Proof:       &proof2,
	}, "", "", headers)
	if rec2.Code != http.StatusConflict {
		t.Fatalf("different reason with same Idempotency-Key: want 409, got %d (%s)", rec2.Code, rec2.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rec2.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 409 problem: %v", err)
	}
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("want code %q, got %q", httpx.CodeIdempotencyKeyReuse, prob.Code)
	}
}

func TestAC3_WireRefusesDevKeyOutsideLocal(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	newWiredApp := func(t *testing.T, envName, baseURL, secretVal string) (*cloudapp.App, *corestore.Store) {
		t.Helper()
		coreSt, err := corestore.Open(context.Background(), corestore.Config{
			Dialect: corestore.DialectSQLite,
			DSN:     "file:" + t.Name() + "_" + envName + "?mode=memory&cache=shared",
		})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = coreSt.Close() })

		sqlDB, err := coreSt.DB().DB()
		if err != nil {
			t.Fatalf("sql.DB: %v", err)
		}
		if err := corestore.MigrateSQLite(context.Background(), sqlDB); err != nil {
			t.Fatalf("corestore.MigrateSQLite: %v", err)
		}
		if err := storedevices.MigrateSQLiteCloudTables(context.Background(), sqlDB); err != nil {
			t.Fatalf("devices migrate: %v", err)
		}

		secrets := corefakes.NewMemorySecrets()
		if secretVal != "" {
			if err := secrets.Put(context.Background(), "env:SESSION_SIGNING_KEY", secretVal); err != nil {
				t.Fatalf("secrets.Put: %v", err)
			}
		}

		app := &cloudapp.App{
			Config: cloudapp.Config{
				Role:    cloudapp.RoleAPI,
				Env:     envName,
				BaseURL: baseURL,
			},
			Secrets: secrets,
			Clock:   corefakes.NewFakeClock(now),
			Repos:   cloudapp.NewRepos(),
			Server:  gen.Unimplemented{},
		}
		app.Repos.Register("core.store", coreSt)
		WireApp(app)
		return app, coreSt
	}

	// 1. In prod without a signing key, WireApp must fail closed (routes stay Unimplemented -> 501).
	prodNoKey, _ := newWiredApp(t, "prod", "https://api.hugo.prod.example", "")
	if _, ok := prodNoKey.Repos.Lookup(RepoKeyService); ok {
		t.Fatal("expected WireApp in prod with no signing key to leave service unregistered")
	}
	r := chi.NewRouter()
	gen.HandlerFromMux(prodNoKey.Server, r)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/token-policies", nil))
	if rr.Code != http.StatusNotImplemented {
		t.Fatalf("prod missing signing key: want 501 Unimplemented, got %d", rr.Code)
	}

	// 2. In prod with a configured SESSION_SIGNING_KEY, minted JWT verifies under JWTAuthenticator.
	_, prodPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	rawSeedHex := hex.EncodeToString(prodPriv.Seed())
	const prodBaseURL = "https://api.hugo.prod.example"
	prodWithKey, coreSt := newWiredApp(t, "prod", prodBaseURL, rawSeedHex)
	rawSvc, ok := prodWithKey.Repos.Lookup(RepoKeyService)
	if !ok {
		t.Fatal("expected WireApp in prod with valid signing key to register service")
	}
	svc := rawSvc.(*authtp.Service)

	acctID := "01J0000000000000000000ACME"
	userID := "01J00000000000000000ACME01"
	if err := coreSt.DB().Create(&corestore.Account{ID: acctID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed acct: %v", err)
	}
	if err := coreSt.DB().Create(&corestore.User{ID: userID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	sess, err := svc.IssueClassSession(context.Background(), authtp.SessionIssueInput{
		AccountID:   acctID,
		AccountSlug: "acme",
		UserID:      userID,
		Email:       "owner@acme.test",
		TokenClass:  gen.TokenClassWebSession,
	})
	if err != nil {
		t.Fatalf("IssueClassSession(prod): %v", err)
	}

	jwtAuthn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		SigningKey:     rawSeedHex,
		Env:            "prod",
		ExpectedIssuer: prodBaseURL,
		Store:          coreSt,
		Clock:          corefakes.NewFakeClock(now),
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/token-policies", nil)
	req.Header.Set("Authorization", "Bearer "+*sess.AccessToken)
	principal, err := jwtAuthn.Authenticate(context.Background(), req)
	if err != nil {
		t.Fatalf("JWTAuthenticator rejected prod minted session JWT: %v", err)
	}
	if principal.AccountID != acctID || principal.UserID != userID {
		t.Fatalf("unexpected principal: %+v", principal)
	}
}

func TestWireHugodBindsHugodDB(t *testing.T) {
	dataDir := t.TempDir()
	ctx := context.Background()

	var dbPingAfterWireHookErr error
	var stillRegisteredAfterWireHook bool

	// Register a sentinel close hook BEFORE WireHugod so that during App.Close
	// (which runs hooks in LIFO order), WireHugod's close hook runs FIRST, and
	// then our sentinel hook asserts hugodStores deleted the entry AND a.Store.DB()
	// is still open and pingable!
	a, err := botapp.New(ctx, botapp.Config{
		DataDir: dataDir,
		Registrars: []func(*botapp.App) error{
			func(app *botapp.App) error {
				app.AddCloseHook(func(ctx context.Context) error {
					_, stillRegisteredAfterWireHook = FromHugod(app)
					dbPingAfterWireHookErr = app.Store.DB().PingContext(ctx)
					return nil
				})
				return nil
			},
			WireHugod,
		},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}

	st, ok := FromHugod(a)
	if !ok || st == nil {
		t.Fatal("expected FromHugod(a) to return bound store")
	}

	// Verify no separate tokenpolicy.db file was created.
	if _, statErr := os.Stat(filepath.Join(dataDir, "tokenpolicy.db")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no separate tokenpolicy.db file, stat err=%v", statErr)
	}

	// Verify devices table in hugod.db has token_expires_at column.
	rows, err := a.Store.DB().QueryContext(ctx, `PRAGMA table_info(devices)`)
	if err != nil {
		t.Fatalf("PRAGMA table_info(devices): %v", err)
	}
	foundCol := false
	for rows.Next() {
		var cid, notNull, pk int
		var name, colType string
		var dflt any
		if scanErr := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); scanErr != nil {
			t.Fatalf("scan pragma: %v", scanErr)
		}
		if name == "token_expires_at" {
			foundCol = true
		}
	}
	_ = rows.Close()
	if !foundCol {
		t.Fatal("expected devices table in hugod.db to have token_expires_at column")
	}

	if err := a.Close(ctx); err != nil {
		t.Fatalf("a.Close: %v", err)
	}
	if stillRegisteredAfterWireHook {
		t.Fatal("expected WireHugod close hook to remove app from hugodStores")
	}
	if dbPingAfterWireHookErr != nil {
		t.Fatalf("expected WireHugod close hook not to close a.Store.DB(), ping err=%v", dbPingAfterWireHookErr)
	}
}

// TestAC4_AuditTrailAndTenantIsolation verifies that mutations write immutable
// hash-chained audit events and tenant A changes never bleed into tenant B.
func TestAC4_AuditTrailAndTenantIsolation(t *testing.T) {
	h := newAPIHarness(t)

	// Tenant A customizes web_session TTL to 1200s.
	rec := h.do(t, http.MethodPut, "/api/v1/token-policies/web_session", gen.TokenPolicyPutRequest{
		AccessTtlSeconds:   1200,
		MaxLifetimeSeconds: 1209600,
		IdleExpirySeconds:  259200,
	}, h.ownerA, h.acctA)
	if rec.Code != http.StatusOK {
		t.Fatalf("tenant A PUT web_session: want 200, got %d (%s)", rec.Code, rec.Body.String())
	}

	// Tenant B must still inherit platform default (900s) for web_session.
	rec = h.do(t, http.MethodGet, "/api/v1/token-policies", nil, h.ownerB, h.acctB)
	if rec.Code != http.StatusOK {
		t.Fatalf("tenant B GET /api/v1/token-policies: want 200, got %d", rec.Code)
	}
	var listB gen.TokenPolicyList
	if err := json.Unmarshal(rec.Body.Bytes(), &listB); err != nil {
		t.Fatalf("decode tenant B list: %v", err)
	}
	foundWeb := false
	for _, item := range listB.Items {
		if item.TokenClass == gen.TokenClassWebSession {
			foundWeb = true
			if item.AccessTtlSeconds != 900 {
				t.Fatalf("tenant B should inherit platform default 900s, got %d", item.AccessTtlSeconds)
			}
		}
	}
	if !foundWeb {
		t.Fatalf("web_session missing from tenant B policy list")
	}

	// Verify hash-chained audit log recorded tenant A's token_policy.put cleanly.
	if err := h.auditChain.Verify(ports.WithAccount(context.Background(), h.acctA), h.acctA); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
}

// TestContractPlan_TokenPoliciesYAML executes every case in
// tests/plan/cases/api/token-policies.yaml through the real tests/harness/api
// contract runner with OpenAPI schema validation against a fully wired
// authzenforcer.Middleware + JWTAuthenticator + tokenpolicy server.
func TestContractPlan_TokenPoliciesYAML(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "..", ".."))
	casePath := filepath.Join(repoRoot, "tests", "plan", "cases", "api", "token-policies.yaml")

	now := time.Now().UTC()
	ctx := context.Background()

	coreSt, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     "file:" + t.Name() + "?mode=memory&cache=shared",
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })

	sqlDB, err := coreSt.DB().DB()
	if err != nil {
		t.Fatalf("sql.DB: %v", err)
	}
	if err := corestore.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if err := storedevices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices migrate: %v", err)
	}

	const (
		acmeID     = "01J0000000000000000000ACME"
		globexID   = "01J00000000000000000GLOBEX"
		platID     = "01J0000000000000000000PLAT"
		ownerAcme  = "01J00000000000000000ACME01"
		viewerAcme = "01J00000000000000000ACME05"
		ownerGlob  = "01J00000000000000000GLOB01"
		operPlat   = "01J00000000000000000PLAT01"
	)

	db := coreSt.DB()
	for _, a := range []corestore.Account{
		{ID: acmeID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexID, Name: "Globex", Slug: "globex", PlanID: "pro", CreatedAt: now},
		{ID: platID, Name: "Platform", Slug: "platform", PlanID: "pro", CreatedAt: now},
	} {
		if err := db.Create(&a).Error; err != nil {
			t.Fatalf("seed account %s: %v", a.Slug, err)
		}
	}
	for _, u := range []corestore.User{
		{ID: ownerAcme, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: viewerAcme, Email: "viewer@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: ownerGlob, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: operPlat, Email: "operator@hugo.test", AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := db.Create(&u).Error; err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}
	for _, m := range []corestore.Membership{
		{ID: "01J000000000000000000MEM01", AccountID: acmeID, UserID: ownerAcme, CreatedAt: now},
		{ID: "01J000000000000000000MEM02", AccountID: acmeID, UserID: viewerAcme, CreatedAt: now},
		{ID: "01J000000000000000000MEM03", AccountID: globexID, UserID: ownerGlob, CreatedAt: now},
		{ID: "01J000000000000000000MEM04", AccountID: platID, UserID: operPlat, CreatedAt: now},
	} {
		if err := db.Create(&m).Error; err != nil {
			t.Fatalf("seed membership: %v", err)
		}
	}

	if _, err := authzload.LoadDefaultGORM(ctx, db); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: db})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	for _, g := range [][3]string{
		{authzenforcer.SubjectForUser(ownerAcme), "role:owner", authzenforcer.DomainForAccount(acmeID)},
		{authzenforcer.SubjectForUser(viewerAcme), "role:viewer", authzenforcer.DomainForAccount(acmeID)},
		{authzenforcer.SubjectForUser(ownerGlob), "role:owner", authzenforcer.DomainForAccount(globexID)},
		{authzenforcer.SubjectForUser(operPlat), "role:operator", authzenforcer.PlatformDomain},
		{authzenforcer.SubjectForUser(operPlat), "role:operator", authzenforcer.DomainForAccount(platID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", g, err)
		}
	}

	tpStore, err := storetp.OpenGORM(ctx, db, func() time.Time { return now })
	if err != nil {
		t.Fatalf("storetp.OpenGORM: %v", err)
	}

	// Seed the fixture pending reauth request matching 280-auth-token-policies.yaml.
	runID := "01J00000000000000000000601"
	if _, err := tpStore.Reauth.Create(ctx, storetp.ReauthRequest{
		ID:            "01J00000000000000000000701",
		AccountID:     acmeID,
		UserID:        ownerAcme,
		TokenClass:    storetp.ClassCompanionDaemon,
		RunID:         &runID,
		ChallengeHash: storetp.HashSecret("rps_seed_cap_auth_token_ttl_fixture_v1"),
		Reason:        "token_expired",
		Status:        storetp.ReauthStatusPending,
		ExpiresAt:     time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
		CreatedAt:     now,
	}); err != nil {
		t.Fatalf("seed fixture reauth request: %v", err)
	}

	svc, err := authtp.NewService(authtp.Config{
		Store:  tpStore,
		CoreDB: db,
		Clock:  func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("authtp.NewService: %v", err)
	}
	handler, err := NewHandler(Config{
		Service:    svc,
		Authorizer: enf,
		Clock:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	jwtAuthn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		Env:   "local",
		Store: coreSt,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: jwtAuthn,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(mw.Handler)
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, handler), r)

	srv := httptest.NewServer(r)
	defer srv.Close()

	specs, err := apiharness.LoadCasesFile(casePath)
	if err != nil {
		t.Fatalf("LoadCasesFile(%s): %v", casePath, err)
	}
	expanded, err := apiharness.ExpandCases(specs, "", "", "")
	if err != nil {
		t.Fatalf("ExpandCases: %v", err)
	}
	if len(expanded) != 14 {
		t.Fatalf("expected 14 expanded cases from token-policies.yaml, got %d", len(expanded))
	}

	openapiSpec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	insecure := true
	res, err := apiharness.RunExpanded(ctx, expanded, apiharness.RunnerOptions{
		BaseURL:            srv.URL,
		Env:                "local",
		OpenAPISpec:        openapiSpec,
		InsecureSkipVerify: &insecure,
		HTTPClient:         srv.Client(),
	})
	if err != nil {
		t.Fatalf("RunExpanded: %v", err)
	}
	if !res.Passed {
		for _, c := range res.Cases {
			if c.Status != "pass" {
				t.Errorf("contract case %s FAILED: status=%s actual=%d expected=%v err=%s schema=%v",
					c.ID, c.Status, c.ActualStatus, c.ExpectedStatuses, c.Error, c.SchemaErrors)
			}
		}
		t.Fatalf("token-policies.yaml contract run failed (%d/%d passed)", res.PassCnt, res.Total)
	}
}

func TestAC3_CreateReauthErrorMappingNeverLeaks500Or410(t *testing.T) {
	h := newAPIHarness(t)

	handler, err := NewHandler(Config{
		Service:    h.svc,
		Authorizer: h.enf,
		Clock:      func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	// Handler.writeError must map storetp.ErrDuplicateIdemKey to 409 Conflict (never 500).
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/reauth/requests", nil)
	rec := httptest.NewRecorder()
	handler.writeError(rec, req, storetp.ErrDuplicateIdemKey)
	if rec.Code != http.StatusConflict {
		t.Fatalf("writeError(ErrDuplicateIdemKey): want 409, got %d (%s)", rec.Code, rec.Body.String())
	}

	// End-to-end: replaying an Idempotency-Key after the prior pending request expired
	// returns 201 with a fresh request_id (never undeclared 410 or 500).
	runID := "01J00000000000000000000623"
	proof := authtp.SignDeviceReauthProof(h.devicePriv, gen.TokenClassCompanionDaemon, h.deviceID, runID, "token_expired")
	body := gen.ReauthRequestCreateRequest{
		TokenClass:  gen.TokenClassCompanionDaemon,
		DeviceId:    &h.deviceID,
		ParkedRunId: &runID,
		Reason:      "token_expired",
		Proof:       &proof,
	}
	rec1 := h.doWithHeaders(t, http.MethodPost, "/api/v1/auth/reauth/requests", body, "", "", map[string]string{
		httpx.HeaderIdempotencyKey: "http-expired-retry-key",
	})
	if rec1.Code != http.StatusCreated {
		t.Fatalf("first create: want 201, got %d (%s)", rec1.Code, rec1.Body.String())
	}
	var first gen.ReauthRequestCreateResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &first); err != nil {
		t.Fatalf("decode first create: %v", err)
	}

	// Advance clock past expiry while row remains status='pending' in DB.
	h.now = h.now.Add(20 * time.Minute)
	rec2 := h.doWithHeaders(t, http.MethodPost, "/api/v1/auth/reauth/requests", body, "", "", map[string]string{
		httpx.HeaderIdempotencyKey: "http-expired-retry-key",
	})
	if rec2.Code != http.StatusCreated {
		t.Fatalf("retry after expiry: want 201 (never 410/500), got %d (%s)", rec2.Code, rec2.Body.String())
	}
	var second gen.ReauthRequestCreateResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &second); err != nil {
		t.Fatalf("decode second create: %v", err)
	}
	if second.RequestId == first.RequestId {
		t.Fatalf("expected fresh request_id after expiry, got same %s", second.RequestId)
	}
}
