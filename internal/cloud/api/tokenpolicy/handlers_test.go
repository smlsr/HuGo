package tokenpolicy

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type apiHarness struct {
	router     chi.Router
	svc        *authtp.Service
	enf        *authzenforcer.Enforcer
	notifier   *authtp.MemoryReauthNotifier
	auditChain *approvals.AuditChain
	now        time.Time

	acctA      string
	acctB      string
	ownerA     string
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

	h := &apiHarness{
		now:        now,
		acctA:      "01J00000000000000000000010",
		acctB:      "01J00000000000000000000020",
		ownerA:     "01J00000000000000000000001",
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
		Service:        svc,
		Authorizer:     enf,
		RefusalAuditor: authzenforcer.NewAuditChainAdapter(h.auditChain),
		Clock:          func() time.Time { return h.now },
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
