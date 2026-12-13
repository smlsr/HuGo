package platform_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	meterfake "github.com/hugo-ai/hugo/internal/billing/meter/fake"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
	harnessapi "github.com/hugo-ai/hugo/tests/harness/api"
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
	if err := base.store.SetAccountKind(ctx, acmeAccountID, corestore.AccountKindOrg); err != nil {
		t.Fatalf("seed acme account kind: %v", err)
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

	bfSvc, err := platformbifrost.NewService(platformbifrost.ServiceConfig{
		PlatformService:        paSvc,
		MirrorAudit:            platformapi.NewAuditMirrorFunc(paStore, base.auditChain, base.clock),
		DefaultBackendMode:     platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: platformbifrost.DefaultVertexProjectID,
		DefaultVertexRegion:    platformbifrost.DefaultVertexRegion,
		DefaultReloadMode:      platformbifrost.ReloadModeReloadOrRestart,
		Clock:                  base.clock,
		Logger:                 base.logger,
	})
	if err != nil {
		t.Fatalf("platformbifrost.NewService: %v", err)
	}
	otelSvc := platformotel.NewService(platformotel.Config{
		Store:            paStore,
		DefaultProjectID: platformotel.DefaultProjectID,
		ReloadMode:       platformotel.ReloadModeSighupThenRestart,
		HealthCheckFunc:  func(context.Context) error { return nil },
		HotReloadFunc:    func(context.Context, string) error { return nil },
		RestartFunc:      func(context.Context, string) error { return nil },
		Clock:            base.clock,
		Logger:           base.logger,
	})

	handler := platformapi.NewHandler(platformapi.Config{
		Enforcer:           base.enforcer,
		CoreStore:          base.store,
		PlatformAdminStore: paStore,
		Prober:             base.prober,
		Plans:              base.plans,
		VersionPolicies:    base.versionPolicies,
		Directory:          base.directory,
		Prices:             base.meter,
		Auditor:            base.auditChain,
		Commands:           base.commands,
		Forwarder:          base.forwarder,
		PlatformAdmin:      paSvc,
		PlatformBifrost:    bfSvc,
		PlatformOtel:       otelSvc,
		Logger:             base.logger,
		Clock:              base.clock,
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
	wantOpULID := "01J00000000000000000PLAT01"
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

func TestBugbot1_JWTAuthenticatorCasbinGrantAndRevokeE2E(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)
	now := env.clock.Now().UTC()

	// Seed a brand-new non-operator user in corestore who has ZERO Casbin roles.
	const newOpsEmail = "promoted-ops@hugo.test"
	const newOpsUserID = "01J000000000000000NEWOPS01"
	if err := env.store.Users().Put(ctx, corestore.User{
		ID:        newOpsUserID,
		Email:     newOpsEmail,
		AuthType:  "oidc",
		Status:    "active",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("create user %s: %v", newOpsEmail, err)
	}

	// Mint real JWTs for BOTH acme and globex accounts using JWTAuthenticator's signing key.
	tokAcme := mintTestToken(t, newOpsEmail, "acme", now)
	tokGlobex := mintTestToken(t, newOpsEmail, "globex", now)

	doWithToken := func(method, path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Before grant: real JWTAuthenticator + Casbin Middleware MUST deny with 403.
	if rec := doWithToken(http.MethodGet, "/api/v1/platform/maintenance", tokAcme); rec.Code != http.StatusForbidden {
		t.Fatalf("before grant (acme) status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := doWithToken(http.MethodGet, "/api/v1/platform/maintenance", tokGlobex); rec.Code != http.StatusForbidden {
		t.Fatalf("before grant (globex) status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}

	// Seed operator@hugo.test into platform_admins first so revoking newOpsEmail
	// doesn't trip last-active-admin protection.
	_, recSeedOp := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil, map[string]any{
		"email":      "operator@hugo.test",
		"role_label": "Platform Admin",
		"note":       "primary bootstrap admin",
	})
	if recSeedOp.Code != http.StatusCreated && recSeedOp.Code != http.StatusOK {
		t.Fatalf("seed operator admin status = %d, want 201/200 (body=%s)", recSeedOp.Code, recSeedOp.Body.String())
	}

	// 2. Grant Platform Admin via live HTTP POST /api/v1/platform/admins (uses StoreGrantSyncer
	// writing ONLY `g, user:<id>, role:operator, *` and calling ReloadPolicy).
	_, recCreate := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil, map[string]any{
		"email":      newOpsEmail,
		"role_label": "Platform Admin",
		"note":       "bugbot-1 e2e grant",
	})
	if recCreate.Code != http.StatusCreated && recCreate.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/platform/admins status = %d, want 201/200 (body=%s)", recCreate.Code, recCreate.Body.String())
	}
	var created gen.PlatformAdminRecord
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created admin: %v", err)
	}
	if created.Id == nil || *created.Id == "" {
		t.Fatalf("created admin missing id: %+v", created)
	}

	// 3. Immediately after grant: real JWTAuthenticator resolves `acct:<id>` domain and
	// Casbin wildcard domain matching MUST allow 200 OK across BOTH acme and globex!
	if rec := doWithToken(http.MethodGet, "/api/v1/platform/maintenance", tokAcme); rec.Code != http.StatusOK {
		t.Fatalf("after grant (acme) status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := doWithToken(http.MethodGet, "/api/v1/platform/maintenance", tokGlobex); rec.Code != http.StatusOK {
		t.Fatalf("after grant (globex) status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// Tenant isolation sanity: acme owner MUST NOT bleed into globex or platform routes.
	if allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(acmeOwnerID), enforcer.DomainForAccount(globexAccountID), "bot", "read"); err != nil || allowed {
		t.Fatalf("tenant bleed detected: acme owner in globex = (%v, %v), want (false, nil)", allowed, err)
	}
	if allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(acmeOwnerID), enforcer.PlatformDomain, "platform_maintenance", "read"); err != nil || allowed {
		t.Fatalf("tenant bleed detected: acme owner in * = (%v, %v), want (false, nil)", allowed, err)
	}

	// Also inject a legacy domain-scoped `acct:acme` operator binding to confirm revoke wipes ALL domains.
	if _, err := env.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(newOpsUserID), "role:operator", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("add legacy acct:acme operator binding: %v", err)
	}

	// 4. Revoke Platform Admin via live HTTP DELETE /api/v1/platform/admins/{id}.
	_, recDel := env.do(http.MethodDelete, "/api/v1/platform/admins/"+*created.Id, "operator@hugo.test", nil, nil)
	if recDel.Code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/platform/admins/%s status = %d, want 200 (body=%s)", *created.Id, recDel.Code, recDel.Body.String())
	}

	// 5. Immediately after revoke: real JWTAuthenticator requests MUST return 403 across ALL domains!
	if rec := doWithToken(http.MethodGet, "/api/v1/platform/maintenance", tokAcme); rec.Code != http.StatusForbidden {
		t.Fatalf("after revoke (acme) status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
	if rec := doWithToken(http.MethodGet, "/api/v1/platform/maintenance", tokGlobex); rec.Code != http.StatusForbidden {
		t.Fatalf("after revoke (globex) status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
	}
	if allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(newOpsUserID), enforcer.PlatformDomain, "platform_maintenance", "read"); err != nil || allowed {
		t.Fatalf("after revoke (*) Enforce = (%v, %v), want (false, nil)", allowed, err)
	}
}

func TestBugbot4_RevokePlatformSecretStrictBodyValidationAndCrossPlane(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)

	// Create a valid platform_managed secret.
	_, recCreate := env.do(http.MethodPost, "/api/v1/platform/secrets", "operator@hugo.test", nil, map[string]any{
		"name":         "bifrost/openai/revoke_test",
		"plane":        "platform_managed",
		"provider":     "openai",
		"service":      "bifrost",
		"secret_value": "sk-platform-revoke-test-value",
	})
	if recCreate.Code != http.StatusOK {
		t.Fatalf("create secret status = %d (body=%s)", recCreate.Code, recCreate.Body.String())
	}
	var created gen.PlatformSecretMetadata
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal secret: %v", err)
	}
	secretID := *created.Id

	doRaw := func(path string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+env.tokens["operator@hugo.test"])
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Malformed JSON -> 400 Bad Request.
	if rec := doRaw("/api/v1/platform/secrets/"+secretID+"/revoke", []byte(`{"reason":`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON revoke status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	// 2. Non-object JSON -> 400 Bad Request.
	if rec := doRaw("/api/v1/platform/secrets/"+secretID+"/revoke", []byte(`["not-an-object"]`)); rec.Code != http.StatusBadRequest {
		t.Fatalf("non-object JSON revoke status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
	}
	// 3. Oversized body (> httpx.DefaultMaxBodyBytes) -> 413 Payload Too Large.
	bigBody := append([]byte(`{"reason":"`), bytes.Repeat([]byte("a"), int(httpx.DefaultMaxBodyBytes)+1024)...)
	bigBody = append(bigBody, []byte(`"}`)...)
	if rec := doRaw("/api/v1/platform/secrets/"+secretID+"/revoke", bigBody); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body revoke status = %d, want 413 (body=%s)", rec.Code, rec.Body.String())
	}
	// 4. Forbidden cross-plane field (`account_id`) -> 422 + refusal audit row.
	if rec := doRaw("/api/v1/platform/secrets/"+secretID+"/revoke", []byte(`{"account_id":"acme"}`)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cross-plane field revoke status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	// 5. Non-platform plane (`tenant_byok`) -> 422 + cross_plane_refused audit row.
	if rec := doRaw("/api/v1/platform/secrets/"+secretID+"/revoke", []byte(`{"plane":"tenant_byok"}`)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("tenant_byok plane revoke status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	// 6. BYOK target ID -> 422 + cross_plane_refused audit row.
	if rec := doRaw("/api/v1/platform/secrets/cred_tenant_99/revoke", nil); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("BYOK target revoke status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}
	// 7. Unknown extra field -> 422.
	if rec := doRaw("/api/v1/platform/secrets/"+secretID+"/revoke", []byte(`{"unknown_field":"nope"}`)); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown field revoke status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
	}

	// Secret MUST still be active after all rejected revoke attempts.
	stillActive, err := env.paStore.Secrets().Get(ctx, secretID)
	if err != nil || stillActive.Status != platformadmin.SecretStatusActive {
		t.Fatalf("secret status after rejected revokes = (%q, %v), want active", stillActive.Status, err)
	}

	// 8. Valid revoke with JSON body AND query params both pass strict OpenAPI request+response validation.
	assertOpenAPIReqResp := func(req *http.Request, body []byte, rec *httptest.ResponseRecorder) {
		t.Helper()
		valReq := req.Clone(context.Background())
		if len(body) > 0 {
			valReq.Body = io.NopCloser(bytes.NewReader(body))
		}
		route, pathParams, err := env.specRouter.FindRoute(valReq)
		if err != nil {
			t.Fatalf("OpenAPI FindRoute %s %s: %v", valReq.Method, valReq.URL.String(), err)
		}
		reqInput := &openapi3filter.RequestValidationInput{
			Request:     valReq,
			PathParams:  pathParams,
			QueryParams: valReq.URL.Query(),
			Route:       route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
			t.Fatalf("OpenAPI request validation failed for %s %s: %v", valReq.Method, valReq.URL.String(), err)
		}
		env.assertOpenAPIResponse(valReq, rec)
	}

	// 8a. 422 cross-plane query param request + response validate cleanly against OpenAPI.
	reqQuery422 := httptest.NewRequest(http.MethodPost, "/api/v1/platform/secrets/"+secretID+"/revoke?plane=tenant_byok&reason=query-check", nil)
	reqQuery422.Header.Set("Authorization", "Bearer "+env.tokens["operator@hugo.test"])
	recQuery422 := httptest.NewRecorder()
	env.router.ServeHTTP(recQuery422, reqQuery422)
	if recQuery422.Code != http.StatusUnprocessableEntity {
		t.Fatalf("query cross-plane revoke status = %d, want 422 (body=%s)", recQuery422.Code, recQuery422.Body.String())
	}
	assertOpenAPIReqResp(reqQuery422, nil, recQuery422)

	// 8b. Valid revoke with JSON body succeeds 200 OK, scrubs ciphertext/DEK, and passes OpenAPI request+response validation.
	okBody := []byte(`{"reason":"decommissioned","plane":"platform_managed"}`)
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/platform/secrets/"+secretID+"/revoke", bytes.NewReader(okBody))
	reqOK.Header.Set("Authorization", "Bearer "+env.tokens["operator@hugo.test"])
	reqOK.Header.Set("Content-Type", "application/json")
	recOK := httptest.NewRecorder()
	env.router.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("valid revoke status = %d, want 200 (body=%s)", recOK.Code, recOK.Body.String())
	}
	assertOpenAPIReqResp(reqOK, okBody, recOK)

	// Confirm refusal audits were recorded and chain verifies cleanly.
	audits, err := env.paStore.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	seenFieldReject := false
	seenCrossPlane := 0
	for _, ev := range audits {
		if ev.Outcome == "deny" && ev.Reason == "cross_plane_field_rejected" {
			seenFieldReject = true
		}
		if ev.Outcome == "deny" && ev.Reason == "cross_plane_refused" {
			seenCrossPlane++
		}
	}
	if !seenFieldReject || seenCrossPlane < 2 {
		t.Fatalf("missing refusal audits: fieldReject=%v crossPlaneCount=%d", seenFieldReject, seenCrossPlane)
	}
	if _, err := env.paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

type failingAuditAppender struct {
	err error
}

func (f failingAuditAppender) Append(_ context.Context, _ approvals.AuditEvent) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, f.err
}

func TestBugbotR2_AppliersSQLiteMaxOpenConns1NoDeadlockAndRollback(t *testing.T) {
	setupCtx := context.Background()

	env := setupPlatformTestEnv(t)
	sqlDB, err := env.store.DB().DB()
	if err != nil {
		t.Fatalf("unwrap sql.DB: %v", err)
	}
	// Pin SQLite pool to 1 connection (exact hugod configuration) to prove
	// RegisterAppliers NEVER deadlocks even when cfg.Tx (*corestore.Store) is
	// supplied alongside separate store instances sharing the same SQLite DB.
	sqlDB.SetMaxOpenConns(1)

	if err := env.store.DB().WithContext(setupCtx).Exec(`
		CREATE TABLE IF NOT EXISTS plans (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			entitlements TEXT NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create plans table: %v", err)
	}
	if err := prodcapstore.ApplySQLiteCloudTables(setupCtx, sqlDB); err != nil {
		t.Fatalf("prodcapstore.ApplySQLiteCloudTables: %v", err)
	}
	if err := meter.ApplySQLiteSchema(setupCtx, env.store.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}

	// Start the deadlock-detection deadline after DDL setup so slow -race
	// migrations on busy CI workers never trip before applier execution starts.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	compStore, err := computers.NewStore(env.store.DB(), computers.DialectSQLite)
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}
	pcStore, err := prodcapstore.NewFromGORM(env.store.DB(), prodcapstore.DialectSQLite, prodcapstore.WithClock(env.clock))
	if err != nil {
		t.Fatalf("prodcapstore.NewFromGORM: %v", err)
	}
	billStore, err := storebilling.New(storebilling.DialectSQLite, env.store.DB(), storebilling.WithClock(env.clock))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	billMeter, err := meter.New(billStore, meter.WithClock(env.clock))
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	reg := fakes.NewMemoryAppliers()
	if err := platformapi.RegisterAppliers(reg, platformapi.ApplierConfig{
		Plans:           compStore.Plans(),
		VersionPolicies: pcStore.ClientVersionPolicies(),
		Directory:       pcStore.KnownConnectorDirectory(),
		Prices:          billMeter,
		Auditor:         env.auditChain,
		Tx:              env.store,
		Clock:           env.clock,
	}); err != nil {
		t.Fatalf("RegisterAppliers(sqlite1): %v", err)
	}

	mustMarshal := func(v any) json.RawMessage {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		return raw
	}

	// 1. All 4 appliers MUST complete without deadlock on SetMaxOpenConns(1) SQLite.
	planPayload := mustMarshal(map[string]any{
		"plan_id": "starter",
		"request": map[string]any{
			"name":         "Starter",
			"entitlements": map[string]any{"max_bots": 3},
		},
	})
	if res, err := reg.Apply(ctx, ports.Command{Type: platformapi.CommandPutPlan, AccountID: acmeAccountID, Payload: planPayload}); err != nil || res.Rejected {
		t.Fatalf("Apply(putPlan) = (%+v, %v)", res, err)
	}

	vpPayload := mustMarshal(map[string]any{
		"platform":   "web",
		"updated_by": "operator@hugo.test",
		"request": map[string]any{
			"min_supported_version": "0.1.0",
			"recommended_version":   "0.1.0",
			"update_url":            "https://hugo.localtest.me/update/web",
		},
	})
	if res, err := reg.Apply(ctx, ports.Command{Type: platformapi.CommandPutVersionPolicy, AccountID: acmeAccountID, Payload: vpPayload}); err != nil || res.Rejected {
		t.Fatalf("Apply(putVersionPolicy) = (%+v, %v)", res, err)
	}

	dirPayload := mustMarshal(map[string]any{
		"entry_id": "dir-sqlite1-test",
		"request": map[string]any{
			"domain_pattern": "example.com",
			"vendor_name":    "Example",
			"connector_kind": "mcp",
			"endpoint_url":   "https://example.com/mcp",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"read"},
			"signature":      "ed25519:sig-test",
		},
	})
	if res, err := reg.Apply(ctx, ports.Command{Type: platformapi.CommandPutDirectoryEntry, AccountID: acmeAccountID, Payload: dirPayload}); err != nil || res.Rejected {
		t.Fatalf("Apply(putDirectoryEntry) = (%+v, %v)", res, err)
	}

	pricePayload := mustMarshal(map[string]any{
		"request": map[string]any{
			"model":                  "openai/gpt-5",
			"sku_kind":               "llm",
			"provider":               "openai",
			"upstream_model":         "gpt-5",
			"unit_kind":              "token",
			"input_per_mtok_micros":  1000000,
			"output_per_mtok_micros": 2000000,
		},
	})
	if res, err := reg.Apply(ctx, ports.Command{Type: platformapi.CommandPutPriceListEntry, AccountID: acmeAccountID, Payload: pricePayload}); err != nil || res.Rejected {
		t.Fatalf("Apply(putPriceListEntry) = (%+v, %v)", res, err)
	}

	// Verify all 4 mutations and 4 audit rows were committed cleanly.
	if gotPlan, err := compStore.Plans().Get(ctx, "starter"); err != nil || gotPlan.Name != "Starter" {
		t.Fatalf("persisted plan = (%+v, %v)", gotPlan, err)
	}
	if gotVP, err := pcStore.ClientVersionPolicies().GetPolicy(ctx, "web"); err != nil || gotVP.RecommendedVersion != "0.1.0" {
		t.Fatalf("persisted version policy = (%+v, %v)", gotVP, err)
	}
	if gotDir, err := pcStore.KnownConnectorDirectory().Get(ctx, "dir-sqlite1-test"); err != nil || gotDir.VendorName != "Example" {
		t.Fatalf("persisted directory entry = (%+v, %v)", gotDir, err)
	}
	if _, err := billMeter.LookupPrice(ctx, "openai/gpt-5", env.clock.Now().UTC()); err != nil {
		t.Fatalf("persisted price entry err=%v", err)
	}
	audits, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 20})
	if err != nil {
		t.Fatalf("list applier audits: %v", err)
	}
	if len(audits.Items) != 4 {
		t.Fatalf("expected 4 audit rows from 4 appliers, got %d", len(audits.Items))
	}

	// 2. When audit fails, every applier MUST return an error, compensate/roll back its store
	// write cleanly, and release any per-model price lock via defer unlock().
	plansFail := fakes.NewMemoryRepo(func(p computers.Plan) string { return p.ID }, fakes.WithGlobalScope[computers.Plan]())
	vpFail := prodcapfake.NewVersionPolicyStore(env.clock)
	dirFail := fakes.NewMemoryRepo(func(e prodcapstore.KnownConnectorEntry) string { return e.ID }, fakes.WithGlobalScope[prodcapstore.KnownConnectorEntry]())
	pricesFail := meterfake.NewMemoryMeter()
	regFail := fakes.NewMemoryAppliers()
	if err := platformapi.RegisterAppliers(regFail, platformapi.ApplierConfig{
		Plans:           plansFail,
		VersionPolicies: vpFail,
		Directory:       dirFail,
		Prices:          pricesFail,
		Auditor:         failingAuditAppender{err: errors.New("audit disk full")},
		Tx:              env.store,
		Clock:           env.clock,
	}); err != nil {
		t.Fatalf("RegisterAppliers(fail): %v", err)
	}
	if _, err := regFail.Apply(ctx, ports.Command{Type: platformapi.CommandPutPlan, AccountID: acmeAccountID, Payload: planPayload}); err == nil {
		t.Fatal("expected error when PutPlan audit fails")
	}
	if _, err := plansFail.Get(ctx, "starter"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected rolled-back plan not persisted, got err=%v", err)
	}
	if _, err := regFail.Apply(ctx, ports.Command{Type: platformapi.CommandPutDirectoryEntry, AccountID: acmeAccountID, Payload: dirPayload}); err == nil {
		t.Fatal("expected error when PutDirectoryEntry audit fails")
	}
	if _, err := dirFail.Get(ctx, "dir-sqlite1-test"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected rolled-back directory entry not persisted, got err=%v", err)
	}
	// Run PutPriceListEntry twice on the same model under failing audit to prove defer unlock()
	// never leaks the per-model lock!
	for i := range 2 {
		if _, err := regFail.Apply(ctx, ports.Command{Type: platformapi.CommandPutPriceListEntry, AccountID: acmeAccountID, Payload: pricePayload}); err == nil {
			t.Fatalf("iteration %d: expected error when PutPriceListEntry audit fails", i)
		}
	}
}

func TestBugbotR2_PlatformContractShardsAllFourPass(t *testing.T) {
	ctx := context.Background()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	casesDir := filepath.Join(root, "tests", "plan", "cases", "api")
	usersFile := filepath.Join(root, "fixtures", "data", "idp", "users.yaml")

	// Load specs once and verify EVERY shard (1/4, 2/4, 3/4, 4/4) under AREA=platform
	// executes all `/api/v1/platform/*` cases (from both operations.yaml and platform.yaml)
	// cleanly with 0 failures — specifically confirming both `removePlatformAdmin:allow:operator`
	// and `platform-remove-admin:allow:operator` pass when they share a shard (SHARD=4/4).
	specs, err := harnessapi.LoadCases(casesDir)
	if err != nil {
		t.Fatalf("LoadCases: %v", err)
	}
	seenRemoveCatalog := false
	seenRemovePlatform := false
	totalPlatformCases := 0

	for _, shard := range []string{"1/4", "2/4", "3/4", "4/4"} {
		t.Run("shard_"+strings.ReplaceAll(shard, "/", "_of_"), func(t *testing.T) {
			env := setupPlatformAdminTestEnv(t)
			now := env.clock.Now().UTC()

			// Seed the exact fixtures from 270-platform-admin.yaml & 271-platform-secrets.yaml
			// needed by platform contract cases.
			extraAdmins := []struct {
				id     string
				userID string
				email  string
				alias  string
			}{
				{"plat-admin-1", operatorUserID, "operator@hugo.test", ""},
				{"plat-admin-2", platformAliasID, "platform-admin@hugo.test", "operator@hugo.test"},
				{"plat-admin-3", "2856EJR08JS322846NB0DV64BN", "ops-removable-1@hugo.test", ""},
				{"plat-admin-4", "7WXY1QJK5DWF18QXG1QRBQ6QC4", "ops-removable-2@hugo.test", ""},
			}
			for _, a := range extraAdmins {
				name := a.email
				_ = env.store.Users().Put(ctx, corestore.User{
					ID:          a.userID,
					Email:       a.email,
					DisplayName: &name,
					AuthType:    "oidc",
					Status:      "active",
					CreatedAt:   now,
				})
				if _, err := env.paStore.Admins().Upsert(ctx, platformadmin.PlatformAdmin{
					ID:            a.id,
					UserID:        a.userID,
					Email:         a.email,
					CanonicalRole: platformadmin.CanonicalPlatformRole,
					RoleLabel:     "Platform Admin",
					AliasOf:       a.alias,
					Status:        platformadmin.AdminStatusActive,
					CreatedBy:     "seed",
					UpdatedBy:     "seed",
					CreatedAt:     now,
					UpdatedAt:     now,
				}); err != nil {
					t.Fatalf("seed admin %s: %v", a.id, err)
				}
			}
			for _, sec := range []struct {
				id            string
				name          string
				provider      string
				service       string
				secretRef     string
				kmsKeyVersion string
				health        string
			}{
				{"plat-sec-bifrost-openai", "bifrost/openai/api_key", "openai", "bifrost", "gsm://hugo-517401/plat-sec-bifrost-openai", "local-dev-v1", platformadmin.SecretHealthOK},
				{"plat-sec-bifrost-anthropic", "bifrost/anthropic/api_key", "anthropic", "bifrost", "gsm://hugo-517401/plat-sec-bifrost-anthropic", "local-dev-v1", platformadmin.SecretHealthOK},
				{"plat-sec-bifrost-xai", "bifrost/xai/api_key", "xai", "bifrost", "gsm://hugo-517401/plat-sec-bifrost-xai", "local-dev-v1", platformadmin.SecretHealthOK},
				{"plat-sec-bifrost-gemini-aistudio", "bifrost/google_ai_studio/api_key", "google_ai_studio", "bifrost", "gsm://hugo-517401/platform-bifrost-gemini-api-key", "local-dev-v1", platformadmin.SecretHealthPendingRef},
				{"plat-sec-bifrost-gemini-vertex", "bifrost/google_vertex/adc_mode", "google_vertex", "bifrost", "adc://hugo-517401/us-central1/vertex-ai", "adc", platformadmin.SecretHealthOK},
				{"plat-sec-contract-revoke-1", "contract/platform-revoke/fixture", "contract_fixture", "contract", "gsm://hugo-517401/contract-platform-revoke-fixture", "external-ref", platformadmin.SecretHealthPendingRef},
			} {
				if _, err := env.paStore.Secrets().Upsert(ctx, platformadmin.PlatformSecret{
					ID:            sec.id,
					Name:          sec.name,
					Plane:         platformadmin.PlanePlatformManaged,
					Provider:      sec.provider,
					Service:       sec.service,
					SecretRef:     sec.secretRef,
					Fingerprint:   "sha256:seed-" + sec.id,
					ActiveVersion: 1,
					Status:        platformadmin.SecretStatusActive,
					Health:        sec.health,
					KMSKeyVersion: sec.kmsKeyVersion,
					CreatedBy:     "seed",
					UpdatedBy:     "seed",
					CreatedAt:     now,
					UpdatedAt:     now,
				}); err != nil {
					t.Fatalf("seed secret %s: %v", sec.id, err)
				}
			}

			// Compute the exact shard assignment via ExpandCasesWithSpec(AREA=platform, SHARD=shard),
			// then execute all `/api/v1/platform/*` cases assigned to this shard against the seeded server.
			expanded, _, err := harnessapi.ExpandCasesWithSpec(specs, env.spec, usersFile, "platform", shard)
			if err != nil {
				t.Fatalf("ExpandCasesWithSpec(shard=%s): %v", shard, err)
			}
			var platCases []harnessapi.ExpandedCase
			for _, c := range expanded {
				if strings.HasPrefix(c.PathTemplate, "/api/v1/platform/") {
					platCases = append(platCases, c)
				}
			}
			if len(platCases) == 0 {
				t.Fatalf("shard %s had 0 /api/v1/platform/ cases", shard)
			}

			srv := httptest.NewServer(env.router)
			defer srv.Close()

			res, err := harnessapi.RunExpanded(ctx, platCases, harnessapi.RunnerOptions{
				BaseURL:      srv.URL,
				Env:          "local",
				CasesDir:     casesDir,
				UsersFile:    usersFile,
				Area:         "platform",
				Shard:        shard,
				AllowPlanned: true,
				OpenAPISpec:  env.spec,
				HTTPClient:   srv.Client(),
				TokenMintFunc: func(email, _ string) (string, error) {
					tok, ok := env.tokens[strings.ToLower(strings.TrimSpace(email))]
					if !ok {
						return "", errors.New("unknown test persona " + email)
					}
					return tok, nil
				},
			})
			if err != nil {
				t.Fatalf("harnessapi.RunExpanded(shard=%s) error: %v", shard, err)
			}
			totalPlatformCases += len(res.Cases)
			for _, c := range res.Cases {
				if c.ID == "removePlatformAdmin:allow:operator" {
					seenRemoveCatalog = true
				}
				if c.ID == "platform-remove-admin:allow:operator" {
					seenRemovePlatform = true
				}
			}
			if res.FailCnt != 0 {
				var failures []string
				for _, c := range res.Cases {
					if c.Status == "fail" {
						failures = append(failures, c.ID+": "+c.Error+" "+strings.Join(c.SchemaErrors, "; "))
					}
				}
				t.Fatalf("shard %s had %d failures (total=%d):\n%s", shard, res.FailCnt, len(res.Cases), strings.Join(failures, "\n"))
			}
		})
	}
	if !seenRemoveCatalog || !seenRemovePlatform {
		t.Fatalf("expected both removePlatformAdmin cases executed across 4 shards (catalog=%v platform=%v total=%d)", seenRemoveCatalog, seenRemovePlatform, totalPlatformCases)
	}
}

func TestBugbotR3_PlatformAdminHTTPUserIDEmailMismatchReturns409AndZeroGrants(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)
	now := env.clock.Now().UTC()

	// Seed a revoked mismatched platform admin row for PATCH verification.
	revokedAt := now.Add(-time.Hour)
	revokedBy := "seed"
	if err := env.paStore.DB().Create(&platformadmin.PlatformAdmin{
		ID:            "plat-admin-r3-mismatch-rev",
		UserID:        acmeMemberUserID,
		Email:         "spoofed-reactivate@hugo.test",
		CanonicalRole: platformadmin.CanonicalPlatformRole,
		RoleLabel:     "revoked",
		Status:        platformadmin.AdminStatusRevoked,
		CreatedBy:     "seed",
		UpdatedBy:     "seed",
		CreatedAt:     now.Add(-2 * time.Hour),
		UpdatedAt:     revokedAt,
		RevokedAt:     &revokedAt,
		RevokedBy:     &revokedBy,
	}).Error; err != nil {
		t.Fatalf("seed mismatched revoked row: %v", err)
	}

	// 1. POST with existing email (member@acme.test) + wrong user_id (acmeViewerUserID) -> 409 Conflict.
	req1, rec1 := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil, map[string]any{
		"email":   "member@acme.test",
		"user_id": acmeViewerUserID,
	})
	if rec1.Code != http.StatusConflict {
		t.Fatalf("POST mismatch (existing email + other user_id) status = %d, want 409 (body=%s)", rec1.Code, rec1.Body.String())
	}
	env.assertOpenAPIResponse(req1, rec1)

	// 2. POST with existing email (member@acme.test) + fresh UUID -> 409 Conflict.
	req2, rec2 := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil, map[string]any{
		"email":   "member@acme.test",
		"user_id": "550e8400-e29b-41d4-a716-446655440000",
	})
	if rec2.Code != http.StatusConflict {
		t.Fatalf("POST mismatch (existing email + fresh UUID) status = %d, want 409 (body=%s)", rec2.Code, rec2.Body.String())
	}
	env.assertOpenAPIResponse(req2, rec2)

	// 3. POST with brand-new email + existing non-admin user_id (acmeMemberUserID) -> 409 Conflict.
	req3, rec3 := env.do(http.MethodPost, "/api/v1/platform/admins", "operator@hugo.test", nil, map[string]any{
		"email":   "brandnew-spoof@hugo.test",
		"user_id": acmeMemberUserID,
	})
	if rec3.Code != http.StatusConflict {
		t.Fatalf("POST mismatch (new email + existing user_id) status = %d, want 409 (body=%s)", rec3.Code, rec3.Body.String())
	}
	env.assertOpenAPIResponse(req3, rec3)

	// 4. PATCH reactivating revoked mismatched admin -> 409 Conflict.
	req4, rec4 := env.do(http.MethodPatch, "/api/v1/platform/admins/plat-admin-r3-mismatch-rev", "operator@hugo.test", nil, map[string]any{
		"status": "active",
	})
	if rec4.Code != http.StatusConflict {
		t.Fatalf("PATCH reactivate mismatch status = %d, want 409 (body=%s)", rec4.Code, rec4.Body.String())
	}
	env.assertOpenAPIResponse(req4, rec4)

	// 5. Neither member@acme.test nor viewer@acme.test received role:operator; both still get 403!
	for _, persona := range []string{"member@acme.test", "viewer@acme.test"} {
		_, rec := env.do(http.MethodGet, "/api/v1/platform/maintenance", persona, nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s unexpectedly accessed /api/v1/platform/maintenance: status=%d (body=%s)", persona, rec.Code, rec.Body.String())
		}
	}

	// 6. Confirm all 4 user_id_email_mismatch refusal audits were persisted on a valid SHA-256 chain.
	audits, err := env.paStore.Audit().List(ctx, 50)
	if err != nil {
		t.Fatalf("Audit().List: %v", err)
	}
	mismatchAudits := 0
	for _, ev := range audits {
		if ev.Outcome == "deny" && ev.Reason == "user_id_email_mismatch" {
			mismatchAudits++
		}
	}
	if mismatchAudits != 4 {
		t.Fatalf("user_id_email_mismatch refusal audit count = %d, want 4", mismatchAudits)
	}
	if _, err := env.paStore.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestR1_13_RevokeFixturesSingleOwner(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	casesDir := filepath.Join(root, "tests", "plan", "cases", "api")

	specs, err := harnessapi.LoadCases(casesDir)
	if err != nil {
		t.Fatalf("LoadCases: %v", err)
	}

	providerToSecret := map[string]string{
		"openai":           "plat-sec-bifrost-openai",
		"anthropic":        "plat-sec-bifrost-anthropic",
		"xai":              "plat-sec-bifrost-xai",
		"google_ai_studio": "plat-sec-bifrost-gemini-aistudio",
		"google_vertex":    "plat-sec-bifrost-gemini-vertex",
		"google":           "plat-sec-bifrost-gemini-vertex",
	}

	resolveTarget := func(c harnessapi.CaseSpec) string {
		switch c.OperationID {
		case "revokePlatformSecret", "rotatePlatformSecret":
			return strings.TrimSpace(c.PathParams["secretId"])
		case "revokePlatformBifrostProviderSecret", "putPlatformBifrostProviderSecret":
			pid := strings.ToLower(strings.TrimSpace(c.PathParams["providerId"]))
			if sid, ok := providerToSecret[pid]; ok {
				return sid
			}
			return "provider:" + pid
		default:
			return ""
		}
	}

	revokers := make(map[string]string) // canonical secretID -> case label
	mutators := make(map[string][]string)

	for _, c := range specs {
		// Ignore negative validation cases (e.g. expected_status >= 400).
		if c.ExpectedStatus >= 400 {
			continue
		}
		label := c.SourceFile + ":" + c.ID
		if c.ID == "" {
			label = c.SourceFile + ":" + c.OperationID
		}

		// Also assert R1 #14: no /api/v1/platform/bifrost/* matrix case uses cross_tenant: "404".
		if strings.HasPrefix(c.Path, "/api/v1/platform/bifrost/") && c.CrossTenant == "404" {
			t.Errorf("case %s uses cross_tenant: 404 on platform-scoped route %s (must be n/a)", label, c.Path)
		}

		target := resolveTarget(c)
		if target == "" {
			continue
		}
		switch c.OperationID {
		case "revokePlatformSecret", "revokePlatformBifrostProviderSecret":
			if prev, exists := revokers[target]; exists {
				t.Errorf("secret fixture %q is revoked by BOTH %s and %s (violates single-owner invariant)", target, prev, label)
			}
			revokers[target] = label
		case "rotatePlatformSecret", "putPlatformBifrostProviderSecret":
			mutators[target] = append(mutators[target], label)
		}
	}

	if len(revokers) < 4 {
		t.Fatalf("expected at least 4 distinct revoke contract fixtures, got %d (%v)", len(revokers), revokers)
	}
	for secretID, revoker := range revokers {
		if others := mutators[secretID]; len(others) > 0 {
			t.Errorf("secret fixture %q is revoked by %s AND mutated by %v", secretID, revoker, others)
		}
	}
}

func TestBugbotR2_PlatformSeedManifestColumnsMatchSQLSchema(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)

	sqlDB, err := env.store.DB().DB()
	if err != nil {
		t.Fatalf("store.DB().DB(): %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
	manifestsDir := filepath.Join(root, "seed", "manifests")
	raw270, err := os.ReadFile(filepath.Join(manifestsDir, "270-platform-admin.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(270-platform-admin.yaml): %v", err)
	}
	raw271, err := os.ReadFile(filepath.Join(manifestsDir, "271-platform-secrets.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(271-platform-secrets.yaml): %v", err)
	}
	platformFS := fstest.MapFS{
		"000-index.yaml":            {Data: []byte("version: 1\nmanifests:\n  - 270-platform-admin.yaml\n  - 271-platform-secrets.yaml\n")},
		"270-platform-admin.yaml":   {Data: raw270},
		"271-platform-secrets.yaml": {Data: raw271},
	}
	manifests, err := seed.LoadManifests(platformFS)
	if err != nil {
		t.Fatalf("LoadManifests: %v", err)
	}

	tableCols := func(table string) map[string]bool {
		t.Helper()
		rows, err := sqlDB.QueryContext(ctx, "PRAGMA table_info("+table+")")
		if err != nil {
			t.Fatalf("PRAGMA table_info(%s): %v", table, err)
		}
		defer rows.Close()
		cols := make(map[string]bool)
		for rows.Next() {
			var (
				cid       int
				name      string
				colType   string
				notNull   int
				dfltValue any
				pk        int
			)
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
				t.Fatalf("scan table_info(%s): %v", table, err)
			}
			cols[name] = true
		}
		if len(cols) == 0 {
			t.Fatalf("table %s missing from platformadmin SQL schema", table)
		}
		return cols
	}

	// Verify 0023_platform_admin.sql Postgres DDL also uses version_num (not version).
	pgDDL, err := os.ReadFile(filepath.Join(root, "db", "migrations", "0023_platform_admin.sql"))
	if err != nil {
		t.Fatalf("ReadFile(0023_platform_admin.sql): %v", err)
	}
	if !strings.Contains(string(pgDDL), "UNIQUE (secret_id, version_num)") {
		t.Fatalf("expected 0023_platform_admin.sql to declare UNIQUE (secret_id, version_num)")
	}

	checkedSections := 0
	foundContractVersion := false
	for _, m := range manifests {
		for _, sec := range m.NormalizedSections() {
			if !strings.HasPrefix(sec.Entity, "platform_") {
				continue
			}
			checkedSections++
			cols := tableCols(sec.Entity)
			for _, nk := range sec.NaturalKey {
				if !cols[nk] {
					t.Errorf("%s section %s natural_key column %q does not exist in table schema (cols=%v)", m.Name, sec.Entity, nk, cols)
				}
			}
			for i, rec := range sec.Records {
				for k := range rec {
					if !cols[k] {
						t.Errorf("%s section %s record[%d] column %q does not exist in table schema", m.Name, sec.Entity, i, k)
					}
				}
				// Execute live SQL INSERT for platform_secrets & platform_secret_versions to verify
				// NOT NULL, CHECK, FK, and UNIQUE constraints match the real table DDL.
				if sec.Entity == "platform_secrets" || sec.Entity == "platform_secret_versions" {
					colNames := make([]string, 0, len(rec))
					placeholders := make([]string, 0, len(rec))
					args := make([]any, 0, len(rec))
					for k, v := range rec {
						colNames = append(colNames, k)
						placeholders = append(placeholders, "?")
						args = append(args, v)
					}
					query := "INSERT INTO " + sec.Entity + " (" + strings.Join(colNames, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
					if _, err := sqlDB.ExecContext(ctx, query, args...); err != nil {
						t.Errorf("%s SQL INSERT into %s record[%d] failed: %v", m.Name, sec.Entity, i, err)
					}
					if sec.Entity == "platform_secret_versions" && rec["id"] == "01JPLATSECVER0000000000101" {
						if vNum, ok := rec["version_num"]; !ok || vNum == nil {
							t.Errorf("contract revoke fixture 01JPLATSECVER0000000000101 missing version_num")
						} else {
							foundContractVersion = true
						}
					}
				}
			}
		}
	}
	if checkedSections == 0 {
		t.Fatal("expected platform_* seed sections to be validated")
	}
	if !foundContractVersion {
		t.Fatal("expected 01JPLATSECVER0000000000101 in 270-platform-admin.yaml platform_secret_versions")
	}
}

func TestCR023_ListPlatformSecretsReturnsMetadataOnlyExternalStatuses(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)

	const gsmSecretPlain = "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eak"
	const envSecretPlain = "AIzaSy-http-env-secret-must-never-leak"

	memSecrets := fakes.NewMemorySecrets()
	if err := memSecrets.Put(ctx, "gsm:hugo-google-oidc-client-secret", gsmSecretPlain); err != nil {
		t.Fatalf("Put gsm secret: %v", err)
	}
	if err := memSecrets.Put(ctx, "env:GEMINI_API_KEY", envSecretPlain); err != nil {
		t.Fatalf("Put env secret: %v", err)
	}

	syncer := platformsvc.NewStoreGrantSyncer(env.paStore, env.enforcer, env.clock)
	paSvc, err := platformsvc.NewService(platformsvc.Config{
		Store:       env.paStore,
		Cipher:      env.cipher,
		Secrets:     memSecrets,
		Clock:       env.clock,
		GrantSyncer: syncer,
		MirrorAudit: platformapi.NewAuditMirrorFunc(env.paStore, env.auditChain, env.clock),
	})
	if err != nil {
		t.Fatalf("platformsvc.NewService: %v", err)
	}

	handler := platformapi.NewHandler(platformapi.Config{
		Enforcer:        env.enforcer,
		Prober:          env.prober,
		Plans:           env.plans,
		VersionPolicies: env.versionPolicies,
		Directory:       env.directory,
		Prices:          env.meter,
		Auditor:         env.auditChain,
		Commands:        env.commands,
		Forwarder:       env.forwarder,
		PlatformAdmin:   paSvc,
		Clock:           env.clock,
		Logger:          env.logger,
	})
	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey:     testSigningKeyHex,
		Env:            "local",
		ExpectedIssuer: "https://hugo.localtest.me",
		Store:          env.store,
		Clock:          env.clock,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      env.enforcer,
		Authenticator: authn,
		Spec:          env.spec,
		AccountLookup: testAccountLookup{store: env.store},
		Auditor:       env.refusalAuditor,
		Logger:        env.logger,
		Clock:         env.clock,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}
	r := chi.NewRouter()
	gen.MountPlanned(
		r,
		platformapi.WrapServer(gen.Unimplemented{}, handler),
		gen.WithPlannedSpec(env.spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)
	env.router = r

	req, rec := env.do(http.MethodGet, "/api/v1/platform/secrets", "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/platform/secrets status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	rawBody := rec.Body.String()
	for _, forbidden := range []string{gsmSecretPlain, envSecretPlain} {
		if strings.Contains(rawBody, forbidden) {
			t.Fatalf("GET /api/v1/platform/secrets response leaked plaintext secret %q", forbidden)
		}
	}

	var parsed gen.PlatformSecretListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal PlatformSecretListResponse: %v", err)
	}
	if parsed.ExternalStatuses == nil || len(*parsed.ExternalStatuses) != len(platformsvc.KnownPlatformSecretSpecs) {
		t.Fatalf("external_statuses count = %v, want %d", parsed.ExternalStatuses, len(platformsvc.KnownPlatformSecretSpecs))
	}

	byKey := make(map[string]gen.PlatformSecretExternalStatus, len(*parsed.ExternalStatuses))
	for _, st := range *parsed.ExternalStatuses {
		byKey[st.Key] = st
	}

	googleSt := byKey["HUGO_GOOGLE_OIDC_CLIENT_SECRET"]
	if !googleSt.Configured || googleSt.Source != "gsm" || googleSt.SecretRef == nil || *googleSt.SecretRef != "gsm:hugo-google-oidc-client-secret" {
		t.Fatalf("HUGO_GOOGLE_OIDC_CLIENT_SECRET status = %+v, want configured gsm ref", googleSt)
	}
	geminiSt := byKey["GEMINI_API_KEY"]
	if !geminiSt.Configured || geminiSt.Source != "env" || geminiSt.SecretRef == nil || *geminiSt.SecretRef != "env:GEMINI_API_KEY" {
		t.Fatalf("GEMINI_API_KEY status = %+v, want configured env ref", geminiSt)
	}
	kernelSt := byKey["KERNEL_API_KEY"]
	if kernelSt.Configured || kernelSt.Source != "none" || kernelSt.SecretRef != nil {
		t.Fatalf("KERNEL_API_KEY status = %+v, want unconfigured none", kernelSt)
	}
}
