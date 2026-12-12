package platform_test

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	"github.com/hugo-ai/hugo/internal/seed"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAdminUserID    = "01J00000000000000000ADMNAC"
	acmeMemberUserID   = "01J00000000000000000MEMBAC"
	acmeViewerUserID   = "01J00000000000000000VIEWAC"
	acmeApproverUserID = "01J00000000000000000APPRAC"
	platformAliasID    = "6KRQXBQ7PR79HJ0E2MT76VY48Q"
)

type platformAdminTestEnv struct {
	*platformTestEnv
	paStore   *platformadmin.Store
	paService *platformsvc.Service
	cipher    *vault.EnvelopeCipher
}

func setupPlatformAdminTestEnv(t *testing.T) *platformAdminTestEnv {
	t.Helper()
	ctx := context.Background()
	base := setupPlatformTestEnv(t)
	now := base.clock.Now().UTC()

	// Seed the remaining tenant personas + platform-admin@hugo.test alias so AC-3
	// exercises every canonical tenant role and both platform personas.
	extraUsers := []struct {
		id    string
		email string
		name  string
		role  string
		dom   string
	}{
		{acmeAdminUserID, "admin@acme.test", "Acme Admin", "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{acmeMemberUserID, "member@acme.test", "Acme Member", "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{acmeViewerUserID, "viewer@acme.test", "Acme Viewer", "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{acmeApproverUserID, "approver@acme.test", "Acme Approver", "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{platformAliasID, "platform-admin@hugo.test", "Hugo Platform Admin", "role:operator", enforcer.PlatformDomain},
	}
	for _, u := range extraUsers {
		name := u.name
		if err := base.store.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &name,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
		if _, err := base.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(u.id), u.role, u.dom); err != nil {
			t.Fatalf("seed grouping %s: %v", u.email, err)
		}
		base.tokens[u.email] = mintTestToken(t, u.email, "acme", now)
	}
	if _, err := base.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(platformAliasID), "role:operator", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("seed grouping platform-admin acme: %v", err)
	}

	// Apply platform_admin SQLite tables onto the same test DB so StoreGrantSyncer
	// shares the exact SQL transaction with users + casbin_rule.
	sqlDB, err := base.store.DB().DB()
	if err != nil {
		t.Fatalf("store.DB().DB(): %v", err)
	}
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}
	paStore, err := platformadmin.NewFromGORM(base.store.DB(), platformadmin.DialectSQLite)
	if err != nil {
		t.Fatalf("platformadmin.NewFromGORM: %v", err)
	}

	wrapper, err := vault.NewLocalKeyRingFromString("test-kms-v1:" + hex.EncodeToString([]byte(strings.Repeat("Z", 32))))
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}
	cipher, err := vault.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}

	syncer := platformsvc.NewStoreGrantSyncer(paStore, base.enforcer, base.clock)
	paSvc, err := platformsvc.NewService(platformsvc.Config{
		Store:       paStore,
		Cipher:      cipher,
		Clock:       base.clock,
		GrantSyncer: syncer,
		MirrorAudit: platformapi.NewAuditMirrorFunc(paStore, base.auditChain, base.clock),
	})
	if err != nil {
		t.Fatalf("platformsvc.NewService: %v", err)
	}

	handler := platformapi.NewHandler(platformapi.Config{
		Enforcer:        base.enforcer,
		Prober:          base.prober,
		Plans:           base.plans,
		VersionPolicies: base.versionPolicies,
		Directory:       base.directory,
		Prices:          base.meter,
		Auditor:         base.auditChain,
		Commands:        base.commands,
		Forwarder:       base.forwarder,
		PlatformAdmin:   paSvc,
		Logger:          base.logger,
		Clock:           base.clock,
	})

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey:     testSigningKeyHex,
		Env:            "local",
		ExpectedIssuer: "https://hugo.localtest.me",
		Store:          base.store,
		Clock:          base.clock,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      base.enforcer,
		Authenticator: authn,
		Spec:          base.spec,
		AccountLookup: testAccountLookup{store: base.store},
		Auditor:       base.refusalAuditor,
		Logger:        base.logger,
		Clock:         base.clock,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	gen.MountPlanned(
		r,
		platformapi.WrapServer(gen.Unimplemented{}, handler),
		gen.WithPlannedSpec(base.spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)

	base.handler = handler
	base.router = r

	return &platformAdminTestEnv{
		platformTestEnv: base,
		paStore:         paStore,
		paService:       paSvc,
		cipher:          cipher,
	}
}

// TestAC1_LastActivePlatformAdminRefusal covers CAP-PLAT-ADMIN-STORE-API AC-1:
// Given the last active platform admin, when `removePlatformAdmin` (or PATCH status=revoked)
// is called, then the API refuses with 409 Conflict and records an immutable audit refusal row.
func TestAC1_LastActivePlatformAdminRefusal(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)

	// Seed a single active Platform Admin (operator@hugo.test).
	reqCreate, recCreate := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "ac1-create-op-1"},
		map[string]any{
			"email":      "operator@hugo.test",
			"role_label": "Platform Admin",
			"note":       "sole active admin",
		},
	)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/platform/admins status = %d, want 200 (body=%s)", recCreate.Code, recCreate.Body.String())
	}
	env.assertOpenAPIResponse(reqCreate, recCreate)

	var created gen.PlatformAdminRecord
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal created admin: %v", err)
	}
	if created.Id == nil || *created.Id == "" {
		t.Fatalf("created admin missing id: %s", recCreate.Body.String())
	}
	if created.IsLastActiveAdmin == nil || !*created.IsLastActiveAdmin {
		t.Errorf("expected is_last_active_admin=true for sole active admin, got %+v", created.IsLastActiveAdmin)
	}

	// Attempt DELETE /api/v1/platform/admins/{adminId} on the sole active admin -> 409 Conflict!
	reqDel, recDel := env.do(http.MethodDelete, "/api/v1/platform/admins/"+*created.Id, "operator@hugo.test", nil, nil)
	if recDel.Code != http.StatusConflict {
		t.Fatalf("DELETE last active admin status = %d, want 409 (body=%s)", recDel.Code, recDel.Body.String())
	}
	env.assertOpenAPIResponse(reqDel, recDel)

	var prob map[string]any
	if err := json.Unmarshal(recDel.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal 409 problem: %v", err)
	}
	if prob["code"] != "conflict" {
		t.Errorf("409 problem.code = %v, want conflict", prob["code"])
	}

	// Attempt PATCH status=revoked on the sole active admin -> also 409 Conflict!
	reqPatch, recPatch := env.do(http.MethodPatch, "/api/v1/platform/admins/"+*created.Id, "operator@hugo.test", nil,
		map[string]any{"status": "revoked"},
	)
	if recPatch.Code != http.StatusConflict {
		t.Fatalf("PATCH revoke last active admin status = %d, want 409 (body=%s)", recPatch.Code, recPatch.Body.String())
	}
	env.assertOpenAPIResponse(reqPatch, recPatch)

	// Verify immutable audit refusal rows were recorded and hash chain is intact.
	rows, err := env.paStore.Audit().ListByResource(ctx, "platform_admin", *created.Id, 20)
	if err != nil {
		t.Fatalf("Audit().ListByResource: %v", err)
	}
	denyCount := 0
	for _, row := range rows {
		if row.Outcome == "deny" && row.Reason == "last_active_platform_admin" {
			denyCount++
		}
	}
	if denyCount < 2 {
		t.Fatalf("expected >= 2 immutable deny refusal audit rows (DELETE + PATCH), got %d (rows=%+v)", denyCount, rows)
	}
	if _, err := env.paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}

	// Verify sole admin remains active.
	active, err := env.paStore.Admins().CountActive(ctx)
	if err != nil || active != 1 {
		t.Fatalf("active admin count = (%d, %v), want 1", active, err)
	}

	// Add a second active admin (platform-admin@hugo.test), then removing it SUCCEEDS (200)
	// and syncs Casbin revocation!
	_, recAdd2 := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil,
		map[string]any{
			"email":      "platform-admin@hugo.test",
			"role_label": "Platform Admin",
		},
	)
	if recAdd2.Code != http.StatusOK {
		t.Fatalf("POST 2nd admin status = %d, want 200 (body=%s)", recAdd2.Code, recAdd2.Body.String())
	}
	var admin2 gen.PlatformAdminRecord
	if err := json.Unmarshal(recAdd2.Body.Bytes(), &admin2); err != nil {
		t.Fatalf("unmarshal 2nd admin: %v", err)
	}

	reqDel2, recDel2 := env.do(http.MethodDelete, "/api/v1/platform/admins/"+*admin2.Id, "operator@hugo.test", nil, nil)
	if recDel2.Code != http.StatusOK {
		t.Fatalf("DELETE 2nd admin status = %d, want 200 (body=%s)", recDel2.Code, recDel2.Body.String())
	}
	env.assertOpenAPIResponse(reqDel2, recDel2)

	// Confirm the remaining active count is back to 1 and the revoked admin's platform grant is removed.
	if active, err := env.paStore.Admins().CountActive(ctx); err != nil || active != 1 {
		t.Fatalf("active count after revoking 2nd admin = (%d, %v), want 1", active, err)
	}
	allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(platformAliasID), enforcer.PlatformDomain, "platform_admin", "read")
	if err != nil {
		t.Fatalf("Enforce revoked platform-admin: %v", err)
	}
	if allowed {
		t.Errorf("revoked platform-admin@hugo.test still had platform_admin:read in Casbin domain *")
	}
}

// TestAC2_PlatformSecretMetadataOnlyNoPlaintextLeak covers CAP-PLAT-ADMIN-STORE-API AC-2:
// Given a platform secret create/rotate request, when the API responds, then it returns
// metadata/fingerprint/version/timestamps only and never plaintext secret material in the
// response body, event log, or structured logs.
func TestAC2_PlatformSecretMetadataOnlyNoPlaintextLeak(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)

	const (
		createPlaintext = "sk-live-platform-openai-CANARY-CREATE-987654321"
		rotatePlaintext = "sk-live-platform-openai-CANARY-ROTATE-123456789"
	)

	// 1. Create platform-managed secret with plaintext secret_value.
	reqCreate, recCreate := env.do(http.MethodPost, "/api/v1/platform/secrets", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "ac2-create-sec-1"},
		map[string]any{
			"name":         "bifrost/openai/api_key",
			"plane":        "platform_managed",
			"provider":     "openai",
			"service":      "bifrost",
			"secret_ref":   "gsm://hugo-517401/platform-openai-v1",
			"secret_value": createPlaintext,
		},
	)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/platform/secrets status = %d, want 200 (body=%s)", recCreate.Code, recCreate.Body.String())
	}
	env.assertOpenAPIResponse(reqCreate, recCreate)
	if cc := recCreate.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}

	var secMeta gen.PlatformSecretMetadata
	if err := json.Unmarshal(recCreate.Body.Bytes(), &secMeta); err != nil {
		t.Fatalf("unmarshal secret metadata: %v", err)
	}
	if secMeta.Id == nil || *secMeta.Id == "" || secMeta.Fingerprint == nil || !strings.HasPrefix(*secMeta.Fingerprint, "sha256:") {
		t.Fatalf("missing metadata fields in create response: %s", recCreate.Body.String())
	}
	if secMeta.Version == nil || *secMeta.Version != "1" {
		t.Errorf("version = %v, want 1", secMeta.Version)
	}
	if secMeta.Plane == nil || *secMeta.Plane != "platform_managed" {
		t.Errorf("plane = %v, want platform_managed", secMeta.Plane)
	}

	// 2. Rotate platform-managed secret with new plaintext secret_value.
	reqRotate, recRotate := env.do(http.MethodPost, "/api/v1/platform/secrets/"+*secMeta.Id+"/rotate", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "ac2-rotate-sec-1"},
		map[string]any{
			"secret_ref":   "gsm://hugo-517401/platform-openai-v2",
			"secret_value": rotatePlaintext,
			"reason":       "quarterly rotation",
		},
	)
	if recRotate.Code != http.StatusOK {
		t.Fatalf("POST rotate status = %d, want 200 (body=%s)", recRotate.Code, recRotate.Body.String())
	}
	env.assertOpenAPIResponse(reqRotate, recRotate)

	var rotMeta gen.PlatformSecretMetadata
	if err := json.Unmarshal(recRotate.Body.Bytes(), &rotMeta); err != nil {
		t.Fatalf("unmarshal rotated metadata: %v", err)
	}
	if rotMeta.Version == nil || *rotMeta.Version != "2" {
		t.Errorf("rotated version = %v, want 2", rotMeta.Version)
	}
	if rotMeta.Fingerprint == nil || *rotMeta.Fingerprint == *secMeta.Fingerprint {
		t.Errorf("expected new fingerprint after rotation, got %v", rotMeta.Fingerprint)
	}
	if rotMeta.RotatedAt == nil {
		t.Errorf("expected rotated_at timestamp on rotation response")
	}

	// 3. List platform secrets returns metadata only.
	reqList, recList := env.do(http.MethodGet, "/api/v1/platform/secrets", "operator@hugo.test", nil, nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/platform/secrets status = %d, want 200 (body=%s)", recList.Code, recList.Body.String())
	}
	env.assertOpenAPIResponse(reqList, recList)

	// 4. Assert NEITHER plaintext canary appears anywhere: HTTP bodies, platform_admin_audit,
	// cloud audit_events, or structured slog output!
	allBodies := recCreate.Body.String() + "\n" + recRotate.Body.String() + "\n" + recList.Body.String()
	logs := env.logBuf.String()
	auditRows, err := env.paStore.Audit().List(ctx, 100)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	auditJSON, _ := json.Marshal(auditRows)
	cloudEvents, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, "00000000000000000000000000"), ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("approvalsStore.AuditEvents().List: %v", err)
	}
	cloudEventsJSON, _ := json.Marshal(cloudEvents.Items)

	for _, canary := range []string{createPlaintext, rotatePlaintext} {
		if strings.Contains(allBodies, canary) {
			t.Fatalf("HTTP response leaked plaintext secret canary %q", canary)
		}
		if strings.Contains(logs, canary) {
			t.Fatalf("structured logs leaked plaintext secret canary %q", canary)
		}
		if strings.Contains(string(auditJSON), canary) {
			t.Fatalf("platform_admin_audit leaked plaintext secret canary %q", canary)
		}
		if strings.Contains(string(cloudEventsJSON), canary) {
			t.Fatalf("cloud audit_events leaked plaintext secret canary %q", canary)
		}
	}

	// 5. Reject tenant_byok plane AND cross-plane tenant fields with 422!
	for _, tc := range []struct {
		name        string
		body        map[string]any
		wantPointer string
	}{
		{
			name: "tenant_byok_plane",
			body: map[string]any{
				"name":     "bifrost/openai/byok",
				"plane":    "tenant_byok",
				"provider": "openai",
				"service":  "bifrost",
			},
			wantPointer: "/plane",
		},
		{
			name: "cross_plane_account_id_field",
			body: map[string]any{
				"name":       "bifrost/openai/cross",
				"plane":      "platform_managed",
				"provider":   "openai",
				"service":    "bifrost",
				"account_id": acmeAccountID,
			},
			wantPointer: "/account_id",
		},
		{
			name: "cross_plane_credential_id_field",
			body: map[string]any{
				"name":          "bifrost/openai/cross2",
				"plane":         "platform_managed",
				"provider":      "openai",
				"service":       "bifrost",
				"credential_id": "cred-acme-1",
			},
			wantPointer: "/credential_id",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reqBad, recBad := env.do(http.MethodPost, "/api/v1/platform/secrets", "operator@hugo.test", nil, tc.body)
			if recBad.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422 (body=%s)", recBad.Code, recBad.Body.String())
			}
			env.assertOpenAPIResponse(reqBad, recBad)
			var prob map[string]any
			if err := json.Unmarshal(recBad.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 422: %v", err)
			}
			if prob["pointer"] != tc.wantPointer {
				t.Errorf("pointer = %v, want %q", prob["pointer"], tc.wantPointer)
			}
		})
	}

	// 6. Revoke platform secret scrubs ciphertext & DEK at rest and returns version="revoked".
	reqRevoke, recRevoke := env.do(http.MethodPost, "/api/v1/platform/secrets/"+*secMeta.Id+"/revoke", "operator@hugo.test", nil, nil)
	if recRevoke.Code != http.StatusOK {
		t.Fatalf("POST revoke status = %d, want 200 (body=%s)", recRevoke.Code, recRevoke.Body.String())
	}
	env.assertOpenAPIResponse(reqRevoke, recRevoke)

	storedAfter, err := env.paStore.Secrets().Get(ctx, *secMeta.Id)
	if err != nil {
		t.Fatalf("Get revoked secret: %v", err)
	}
	if len(storedAfter.Ciphertext) != 0 || len(storedAfter.DEKWrapped) != 0 {
		t.Fatalf("revoked secret retained ciphertext/DEK at rest")
	}
	if _, err := env.paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

// TestAC3_PlatformRoutesTenantDeniedAndNoRoleChecks covers CAP-PLAT-ADMIN-STORE-API AC-3:
// Given a tenant-scoped caller or cross-tenant identifier, when any `/api/v1/platform/*`
// route is accessed, then the enforcer returns 403 or 404 per AUTH-TENANCY and the code
// path contains zero `if role ==` checks.
func TestAC3_PlatformRoutesTenantDeniedAndNoRoleChecks(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)

	_, recSeedAdmin := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil,
		map[string]any{"email": "operator@hugo.test"})
	if recSeedAdmin.Code != http.StatusOK {
		t.Fatalf("seed operator admin status = %d: %s", recSeedAdmin.Code, recSeedAdmin.Body.String())
	}
	_, recSeedAdmin2 := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil,
		map[string]any{"email": "platform-admin@hugo.test"})
	if recSeedAdmin2.Code != http.StatusOK {
		t.Fatalf("seed platform-admin status = %d: %s", recSeedAdmin2.Code, recSeedAdmin2.Body.String())
	}
	var seededAdmin2 gen.PlatformAdminRecord
	_ = json.Unmarshal(recSeedAdmin2.Body.Bytes(), &seededAdmin2)

	_, recSeedSec := env.do(http.MethodPost, "/api/v1/platform/secrets", "operator@hugo.test", nil,
		map[string]any{
			"name":       "bifrost/xai/api_key",
			"plane":      "platform_managed",
			"provider":   "xai",
			"service":    "bifrost",
			"secret_ref": "gsm://hugo-517401/xai",
		})
	if recSeedSec.Code != http.StatusOK {
		t.Fatalf("seed secret status = %d: %s", recSeedSec.Code, recSeedSec.Body.String())
	}
	var seededSec gen.PlatformSecretMetadata
	_ = json.Unmarshal(recSeedSec.Body.Bytes(), &seededSec)

	routes := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"getPlatformMaintenance", http.MethodGet, "/api/v1/platform/maintenance", nil},
		{"putPlatformMaintenance", http.MethodPut, "/api/v1/platform/maintenance", map[string]any{"maintenance_mode": false, "drain_state": "idle", "cache_state": "warm"}},
		{"listPlatformAdmins", http.MethodGet, "/api/v1/platform/admins", nil},
		{"createPlatformAdmin", http.MethodPost, "/api/v1/platform/admins", map[string]any{"email": "new-ops@hugo.test"}},
		{"updatePlatformAdmin", http.MethodPatch, "/api/v1/platform/admins/" + *seededAdmin2.Id, map[string]any{"note": "check"}},
		{"removePlatformAdmin", http.MethodDelete, "/api/v1/platform/admins/" + *seededAdmin2.Id, nil},
		{"listPlatformSecrets", http.MethodGet, "/api/v1/platform/secrets", nil},
		{"createPlatformSecret", http.MethodPost, "/api/v1/platform/secrets", map[string]any{"name": "otel/exporter/key", "plane": "platform_managed", "provider": "gcp", "service": "otel"}},
		{"rotatePlatformSecret", http.MethodPost, "/api/v1/platform/secrets/" + *seededSec.Id + "/rotate", map[string]any{"secret_ref": "gsm://hugo-517401/xai-v2"}},
		{"revokePlatformSecret", http.MethodPost, "/api/v1/platform/secrets/" + *seededSec.Id + "/revoke", nil},
	}

	tenantPersonas := []string{
		"owner@acme.test",
		"admin@acme.test",
		"member@acme.test",
		"viewer@acme.test",
		"approver@acme.test",
	}

	for _, rt := range routes {
		rt := rt
		t.Run(rt.name, func(t *testing.T) {
			// Unauthenticated -> 401.
			_, recUnauth := env.do(rt.method, rt.path, "", nil, rt.body)
			if recUnauth.Code != http.StatusUnauthorized {
				t.Errorf("unauthenticated %s %s status = %d, want 401", rt.method, rt.path, recUnauth.Code)
			}

			// Every tenant role -> 403 Forbidden.
			for _, persona := range tenantPersonas {
				_, recTenant := env.do(rt.method, rt.path, persona, nil, rt.body)
				if recTenant.Code != http.StatusForbidden {
					t.Errorf("%s %s %s status = %d, want 403 (body=%s)", persona, rt.method, rt.path, recTenant.Code, recTenant.Body.String())
				}
			}

			// Cross-tenant selector header (X-Hugo-Account: globex as acme owner) -> 404 Not Found.
			_, recCrossHeader := env.do(rt.method, rt.path, "owner@acme.test",
				map[string]string{"X-Hugo-Account": "globex"}, rt.body)
			if recCrossHeader.Code != http.StatusNotFound {
				t.Errorf("cross-tenant header %s %s status = %d, want 404 (body=%s)", rt.method, rt.path, recCrossHeader.Code, recCrossHeader.Body.String())
			}

			// Cross-tenant query selector (?account_id=globex as acme owner) -> 404 Not Found.
			_, recCrossQuery := env.do(rt.method, rt.path+"?account_id=globex", "owner@acme.test", nil, rt.body)
			if recCrossQuery.Code != http.StatusNotFound {
				t.Errorf("cross-tenant query %s %s status = %d, want 404 (body=%s)", rt.method, rt.path, recCrossQuery.Code, recCrossQuery.Body.String())
			}
		})
	}

	// Non-existent / tenant credential ID on platform secret rotate/revoke -> 404.
	_, recMissingRotate := env.do(http.MethodPost, "/api/v1/platform/secrets/cred-acme-byok-001/rotate", "operator@hugo.test", nil, map[string]any{"secret_ref": "gsm://hugo-517401/y"})
	if recMissingRotate.Code != http.StatusNotFound {
		t.Errorf("rotate foreign/tenant secret ID status = %d, want 404 (body=%s)", recMissingRotate.Code, recMissingRotate.Body.String())
	}
	_, recMissingRevoke := env.do(http.MethodPost, "/api/v1/platform/secrets/cred-acme-byok-001/revoke", "operator@hugo.test", nil, nil)
	if recMissingRevoke.Code != http.StatusNotFound {
		t.Errorf("revoke foreign/tenant secret ID status = %d, want 404 (body=%s)", recMissingRevoke.Code, recMissingRevoke.Body.String())
	}

	// Both operator@hugo.test AND platform-admin@hugo.test alias succeed on read routes.
	for _, persona := range []string{"operator@hugo.test", "platform-admin@hugo.test"} {
		for _, p := range []string{"/api/v1/platform/maintenance", "/api/v1/platform/admins", "/api/v1/platform/secrets"} {
			req, rec := env.do(http.MethodGet, p, persona, nil, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s GET %s status = %d, want 200 (body=%s)", persona, p, rec.Code, rec.Body.String())
			}
			env.assertOpenAPIResponse(req, rec)
		}
	}

	// Static Go AST invariant: zero `if role == ...` checks in internal/platform and internal/cloud/api/platform!
	t.Run("static_ast_zero_role_checks", func(t *testing.T) {
		_, file, _, ok := runtime.Caller(0)
		if !ok {
			t.Fatal("runtime.Caller failed")
		}
		root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
		dirs := []string{
			filepath.Join(root, "internal", "platform"),
			filepath.Join(root, "internal", "cloud", "api", "platform"),
		}
		fset := token.NewFileSet()
		for _, dir := range dirs {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("ReadDir(%s): %v", dir, err)
			}
			for _, de := range entries {
				if de.IsDir() || !strings.HasSuffix(de.Name(), ".go") || strings.HasSuffix(de.Name(), "_test.go") {
					continue
				}
				full := filepath.Join(dir, de.Name())
				parsed, err := parser.ParseFile(fset, full, nil, 0)
				if err != nil {
					t.Fatalf("ParseFile(%s): %v", full, err)
				}
				ast.Inspect(parsed, func(n ast.Node) bool {
					be, ok := n.(*ast.BinaryExpr)
					if !ok || (be.Op != token.EQL && be.Op != token.NEQ) {
						return true
					}
					isProcessRoleCheck := func(x, y ast.Expr) bool {
						sel, ok := y.(*ast.SelectorExpr)
						if !ok {
							return false
						}
						pkg, ok := sel.X.(*ast.Ident)
						if !ok || pkg.Name != "app" {
							return false
						}
						return sel.Sel.Name == "RoleAPI" || sel.Sel.Name == "RoleWorker" || sel.Sel.Name == "RoleBoth"
					}
					if isProcessRoleCheck(be.X, be.Y) || isProcessRoleCheck(be.Y, be.X) {
						return true
					}
					checkRoleIdent := func(expr ast.Expr) bool {
						switch x := expr.(type) {
						case *ast.Ident:
							name := strings.ToLower(x.Name)
							return name == "role" || name == "roles" || name == "canonicalrole"
						case *ast.SelectorExpr:
							sel := strings.ToLower(x.Sel.Name)
							return sel == "role" || sel == "roles" || sel == "canonicalrole"
						}
						return false
					}
					if checkRoleIdent(be.X) || checkRoleIdent(be.Y) {
						pos := fset.Position(be.Pos())
						t.Errorf("forbidden role comparison at %s:%d (all authorization must go through internal/authz/enforcer)", pos.Filename, pos.Line)
					}
					return true
				})
			}
		}
	})
}

// TestAC4_PlatformSeedManifestsIdempotent covers CAP-PLAT-ADMIN-STORE-API AC-4:
// Given `make seed` run twice, when `270-platform-admin.yaml` and `271-platform-secrets.yaml`
// are loaded, then the second run reports `rowsChanged: 0`, personas and Casbin grants match
// deterministic ULIDs, audit rows form a valid SHA-256 chain, and zero plaintext secrets exist.
func TestAC4_PlatformSeedManifestsIdempotent(t *testing.T) {
	ctx := context.Background()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	manifestsDir := filepath.Join(root, "seed", "manifests")
	fullFS := os.DirFS(manifestsDir)

	if err := seed.ValidateDir(fullFS); err != nil {
		t.Fatalf("seed.ValidateDir(seed/manifests): %v", err)
	}

	idx, err := seed.LoadIndex(fullFS)
	if err != nil {
		t.Fatalf("seed.LoadIndex: %v", err)
	}
	found270, found271 := false, false
	for _, entry := range idx.Manifests {
		if entry.File == "270-platform-admin.yaml" {
			found270 = true
		}
		if entry.File == "271-platform-secrets.yaml" {
			found271 = true
		}
	}
	if !found270 || !found271 {
		t.Fatalf("000-index.yaml missing platform manifests: 270=%v 271=%v", found270, found271)
	}

	raw270, err := os.ReadFile(filepath.Join(manifestsDir, "270-platform-admin.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(270-platform-admin.yaml): %v", err)
	}
	raw271, err := os.ReadFile(filepath.Join(manifestsDir, "271-platform-secrets.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(271-platform-secrets.yaml): %v", err)
	}

	text271 := string(raw271)
	for _, forbidden := range []string{"sk-proj-", "sk-ant-", "AIzaSy", "xai-live-"} {
		if strings.Contains(text271, forbidden) {
			t.Fatalf("271-platform-secrets.yaml contains forbidden secret material %q", forbidden)
		}
	}

	platformFS := fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - 270-platform-admin.yaml\n  - 271-platform-secrets.yaml\n"),
		},
		"270-platform-admin.yaml":   {Data: raw270},
		"271-platform-secrets.yaml": {Data: raw271},
	}

	tx := fakes.NewMemoryTx()
	idOf := func(r seed.Record) string { s, _ := r["id"].(string); return s }
	makeRepo := func() seed.EntityRepository {
		repo := fakes.NewMemoryRepo(idOf, fakes.WithTx[seed.Record](tx), fakes.WithGlobalScope[seed.Record]())
		return seed.NewRecordRepoAdapter(repo, seed.RecordRepoOptions{})
	}

	store, err := seed.NewRepoStore(tx, map[string]seed.EntityRepository{
		"users":                     makeRepo(),
		"casbin_rule":               makeRepo(),
		"platform_admins":           makeRepo(),
		"platform_maintenance":      makeRepo(),
		"platform_config_revisions": makeRepo(),
		"platform_admin_audit":      makeRepo(),
		"platform_secrets":          makeRepo(),
		"platform_secret_versions":  makeRepo(),
	})
	if err != nil {
		t.Fatalf("NewRepoStore: %v", err)
	}

	runner, err := seed.NewRunner(store, seed.WithFS(platformFS))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged == 0 || r1.RowsChanged != r1.TotalRecords {
		t.Fatalf("Run #1 report = %+v, want all records inserted", r1)
	}

	// Second run MUST be 100% idempotent (0 rows changed).
	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("Run #2 RowsChanged = %d, want 0 (idempotent)", r2.RowsChanged)
	}

	// --reset clears and re-seeds cleanly, and subsequent run reports 0 rows changed.
	rReset, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run --reset: %v", err)
	}
	if rReset.RowsReset != r1.TotalRecords || rReset.RowsChanged != r1.TotalRecords {
		t.Fatalf("Run --reset report = %+v, want reset=%d changed=%d", rReset, r1.TotalRecords, r1.TotalRecords)
	}
	r3, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil || r3.RowsChanged != 0 {
		t.Fatalf("Run #3 after reset = (%+v, %v), want RowsChanged=0", r3, err)
	}

	// Verify seeded deterministic ULIDs + SHA-256 audit hash chain integrity directly.
	manifests, err := seed.LoadManifests(platformFS)
	if err != nil {
		t.Fatalf("LoadManifests: %v", err)
	}
	wantOpULID := seed.DeterministicULID("users", []string{"email"}, seed.Record{"email": "operator@hugo.test"})
	wantPAULID := seed.DeterministicULID("users", []string{"email"}, seed.Record{"email": "platform-admin@hugo.test"})

	var seededAudit []platformadmin.PlatformAdminAudit
	for _, sec := range manifests[0].NormalizedSections() {
		switch sec.Entity {
		case "users":
			for _, rec := range sec.Records {
				switch rec["email"] {
				case "operator@hugo.test":
					if rec["id"] != wantOpULID {
						t.Errorf("operator@hugo.test id = %v, want deterministic ULID %s", rec["id"], wantOpULID)
					}
				case "platform-admin@hugo.test":
					if rec["id"] != wantPAULID {
						t.Errorf("platform-admin@hugo.test id = %v, want deterministic ULID %s", rec["id"], wantPAULID)
					}
				}
			}
		case "platform_admin_audit":
			for _, rec := range sec.Records {
				atStr, _ := rec["at"].(string)
				parsedAt, err := time.Parse(time.RFC3339, atStr)
				if err != nil {
					t.Fatalf("parse audit at %q: %v", atStr, err)
				}
				meta, _ := rec["metadata"].(map[string]any)
				ev := platformadmin.PlatformAdminAudit{
					ID:           rec["id"].(string),
					At:           parsedAt,
					Actor:        rec["actor"].(string),
					Action:       rec["action"].(string),
					ResourceType: rec["resource_type"].(string),
					ResourceID:   rec["resource_id"].(string),
					Outcome:      rec["outcome"].(string),
					Reason:       rec["reason"].(string),
					Metadata:     platformadmin.JSONMap(meta),
					HashPrev:     rec["hash_prev"].(string),
					Hash:         rec["hash"].(string),
				}
				wantHash, err := platformadmin.ComputeAuditHash(ev)
				if err != nil {
					t.Fatalf("ComputeAuditHash(%s): %v", ev.ID, err)
				}
				if ev.Hash != wantHash {
					t.Errorf("seeded audit row %s hash = %q, want %q", ev.ID, ev.Hash, wantHash)
				}
				seededAudit = append(seededAudit, ev)
			}
		}
	}
	if len(seededAudit) < 2 {
		t.Fatalf("expected >= 2 seeded platform_admin_audit rows, got %d", len(seededAudit))
	}
	if seededAudit[0].HashPrev != platformadmin.AuditGenesisHash || seededAudit[1].HashPrev != seededAudit[0].Hash {
		t.Fatalf("seeded audit hash chain broken: [0].prev=%s [1].prev=%s [0].hash=%s",
			seededAudit[0].HashPrev, seededAudit[1].HashPrev, seededAudit[0].Hash)
	}
}

func TestPlatformMaintenanceLifecycleIdempotencyAndCAS(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)

	// 1. GET baseline maintenance state.
	reqGet, recGet := env.do(http.MethodGet, "/api/v1/platform/maintenance", "operator@hugo.test", nil, nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/platform/maintenance status = %d, want 200 (body=%s)", recGet.Code, recGet.Body.String())
	}
	env.assertOpenAPIResponse(reqGet, recGet)
	if recGet.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", recGet.Header().Get("Cache-Control"))
	}
	if recGet.Header().Get(buildinfo.HeaderVersion) != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", recGet.Header().Get(buildinfo.HeaderVersion), buildinfo.FullVersion())
	}

	// 2. PUT maintenance with Idempotency-Key + expected_version=1.
	payload := map[string]any{
		"maintenance_mode": true,
		"drain_state":      "draining",
		"cache_state":      "reconciling",
		"reason":           "planned DB maintenance",
		"expected_version": 1,
	}
	reqPut1, recPut1 := env.do(http.MethodPut, "/api/v1/platform/maintenance", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "maint-idem-1"}, payload)
	if recPut1.Code != http.StatusOK {
		t.Fatalf("PUT maintenance status = %d, want 200 (body=%s)", recPut1.Code, recPut1.Body.String())
	}
	env.assertOpenAPIResponse(reqPut1, recPut1)

	// Replay same Idempotency-Key with same payload -> exact replay (200).
	_, recPutReplay := env.do(http.MethodPut, "/api/v1/platform/maintenance", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "maint-idem-1"}, payload)
	if recPutReplay.Code != http.StatusOK || recPutReplay.Body.String() != recPut1.Body.String() {
		t.Fatalf("Idempotency replay mismatch: status=%d body=%s", recPutReplay.Code, recPutReplay.Body.String())
	}

	// Reuse Idempotency-Key with different payload -> 409 Conflict.
	_, recPutConflict := env.do(http.MethodPut, "/api/v1/platform/maintenance", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "maint-idem-1"},
		map[string]any{"maintenance_mode": false, "drain_state": "idle"})
	if recPutConflict.Code != http.StatusConflict {
		t.Fatalf("Idempotency conflict status = %d, want 409 (body=%s)", recPutConflict.Code, recPutConflict.Body.String())
	}

	// Stale expected_version=1 (now at version 2) -> 409 Conflict.
	_, recStale := env.do(http.MethodPut, "/api/v1/platform/maintenance", "operator@hugo.test", nil,
		map[string]any{"maintenance_mode": false, "expected_version": 1})
	if recStale.Code != http.StatusConflict {
		t.Fatalf("stale expected_version status = %d, want 409 (body=%s)", recStale.Code, recStale.Body.String())
	}

	// Invalid drain_state -> 422 with RFC 6901 pointer.
	reqBad, recBad := env.do(http.MethodPut, "/api/v1/platform/maintenance", "operator@hugo.test", nil,
		map[string]any{"drain_state": "bogus"})
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid drain_state status = %d, want 422 (body=%s)", recBad.Code, recBad.Body.String())
	}
	env.assertOpenAPIResponse(reqBad, recBad)
}
