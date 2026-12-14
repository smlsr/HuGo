// Package platform_test HTTP integration tests for CAP-PLAT-BIFROST-VERTEX.
package platform_test

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
)

type bifrostHandlerTestEnv struct {
	*platformAdminTestEnv
	bifrostSvc   *platformbifrost.Service
	reloadCalls  *atomic.Int32
	restartCalls *atomic.Int32
	healthzCode  *atomic.Int32
	backendSrv   *httptest.Server
}

func setupBifrostHandlerTestEnv(t *testing.T) *bifrostHandlerTestEnv {
	t.Helper()
	paEnv := setupPlatformAdminTestEnv(t)

	var (
		reloadCalls  atomic.Int32
		restartCalls atomic.Int32
		healthzCode  atomic.Int32
	)
	healthzCode.Store(http.StatusOK)

	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/reload":
			reloadCalls.Add(1)
			w.WriteHeader(http.StatusNotImplemented)
		case "/restart":
			restartCalls.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/healthz":
			code := int(healthzCode.Load())
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			if code == http.StatusOK {
				_, _ = w.Write([]byte(`{"status":"ok","service":"hugo-bifrost"}`))
			} else {
				_, _ = w.Write([]byte(`{"status":"degraded","service":"hugo-bifrost"}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(backendSrv.Close)

	sup := platformbifrost.NewHTTPSupervisor(platformbifrost.SupervisorConfig{
		ReloadURL:       backendSrv.URL + "/reload",
		RestartURL:      backendSrv.URL + "/restart",
		HealthzURL:      backendSrv.URL + "/healthz",
		HealthzAttempts: 2,
		HealthzInterval: 5 * time.Millisecond,
		Clock:           paEnv.clock,
	})

	bfSvc, err := platformbifrost.NewService(platformbifrost.ServiceConfig{
		PlatformService:        paEnv.paService,
		Supervisor:             sup,
		DefaultBackendMode:     platformbifrost.GoogleBackendVertex,
		DefaultVertexProjectID: platformbifrost.DefaultVertexProjectID,
		DefaultVertexRegion:    platformbifrost.DefaultVertexRegion,
		DefaultReloadMode:      platformbifrost.ReloadModeReloadOrRestart,
		Clock:                  paEnv.clock,
		Logger:                 paEnv.logger,
	})
	if err != nil {
		t.Fatalf("platformbifrost.NewService: %v", err)
	}

	handler := platformapi.NewHandler(platformapi.Config{
		Enforcer:        paEnv.enforcer,
		Prober:          paEnv.prober,
		Plans:           paEnv.plans,
		VersionPolicies: paEnv.versionPolicies,
		Directory:       paEnv.directory,
		Prices:          paEnv.meter,
		Auditor:         paEnv.auditChain,
		Commands:        paEnv.commands,
		Forwarder:       paEnv.forwarder,
		PlatformAdmin:   paEnv.paService,
		PlatformBifrost: bfSvc,
		Logger:          paEnv.logger,
		Clock:           paEnv.clock,
	})

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey:     testSigningKeyHex,
		Env:            "local",
		ExpectedIssuer: "https://hugo.localtest.me",
		Store:          paEnv.store,
		Clock:          paEnv.clock,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      paEnv.enforcer,
		Authenticator: authn,
		Spec:          paEnv.spec,
		AccountLookup: testAccountLookup{store: paEnv.store},
		Auditor:       paEnv.refusalAuditor,
		Logger:        paEnv.logger,
		Clock:         paEnv.clock,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	gen.MountPlanned(
		r,
		platformapi.WrapServer(gen.Unimplemented{}, handler),
		gen.WithPlannedSpec(paEnv.spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)
	paEnv.handler = handler
	paEnv.router = r

	return &bifrostHandlerTestEnv{
		platformAdminTestEnv: paEnv,
		bifrostSvc:           bfSvc,
		reloadCalls:          &reloadCalls,
		restartCalls:         &restartCalls,
		healthzCode:          &healthzCode,
		backendSrv:           backendSrv,
	}
}

func TestBifrostHandlers_AC1_VertexStatusConfigAndProviderProbe(t *testing.T) {
	env := setupBifrostHandlerTestEnv(t)

	// 1. GET /api/v1/platform/bifrost/status as platform-admin@hugo.test.
	req, rec := env.do(http.MethodGet, "/api/v1/platform/bifrost/status", "platform-admin@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET bifrost/status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get(buildinfo.HeaderVersion) == "" || rec.Header().Get(buildinfo.HeaderCommit) == "" {
		t.Fatalf("missing X-Hugo-Version / X-Hugo-Commit headers")
	}
	var st gen.PlatformBifrostStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode PlatformBifrostStatus: %v", err)
	}
	if st.GoogleBackendMode == nil || *st.GoogleBackendMode != platformbifrost.GoogleBackendVertex {
		t.Fatalf("google_backend_mode = %v, want google_vertex", st.GoogleBackendMode)
	}
	if st.VertexProjectId == nil || *st.VertexProjectId != platformbifrost.DefaultVertexProjectID {
		t.Fatalf("vertex_project_id = %v, want hugo-517401", st.VertexProjectId)
	}
	if st.VertexApiEnabled == nil || !*st.VertexApiEnabled || st.VertexIamReady == nil || !*st.VertexIamReady {
		t.Fatalf("expected vertex_api_enabled and vertex_iam_ready true, got %+v", st)
	}

	// 2. GET /api/v1/platform/bifrost/config and POST /api/v1/platform/bifrost/validate.
	cfgReq, cfgRec := env.do(http.MethodGet, "/api/v1/platform/bifrost/config", "operator@hugo.test", nil, nil)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("GET bifrost/config = %d, want 200; body=%s", cfgRec.Code, cfgRec.Body.String())
	}
	env.assertOpenAPIResponse(cfgReq, cfgRec)

	valReq, valRec := env.do(http.MethodPost, "/api/v1/platform/bifrost/validate", "platform-admin@hugo.test", nil, map[string]any{
		"config_text":               `{"providers":{"vertex":{"project_id":"hugo-517401","region":"us-central1"}}}`,
		"google_backend_mode":       "google_vertex",
		"default_vertex_project_id": "hugo-517401",
		"default_vertex_region":     "us-central1",
	})
	if valRec.Code != http.StatusOK {
		t.Fatalf("POST bifrost/validate = %d, want 200; body=%s", valRec.Code, valRec.Body.String())
	}
	env.assertOpenAPIResponse(valReq, valRec)
	var valResp gen.PlatformConfigValidationResult
	if err := json.Unmarshal(valRec.Body.Bytes(), &valResp); err != nil || valResp.Ok == nil || !*valResp.Ok {
		t.Fatalf("unexpected validate response: %s", valRec.Body.String())
	}

	// 3. POST /api/v1/platform/bifrost/providers/google/test succeeds without any static GEMINI_API_KEY.
	testReq, testRec := env.do(http.MethodPost, "/api/v1/platform/bifrost/providers/google/test", "platform-admin@hugo.test", nil, nil)
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST bifrost/providers/google/test = %d, want 200; body=%s", testRec.Code, testRec.Body.String())
	}
	env.assertOpenAPIResponse(testReq, testRec)
	var probe gen.PlatformConfigValidationResult
	if err := json.Unmarshal(testRec.Body.Bytes(), &probe); err != nil || probe.Ok == nil || !*probe.Ok {
		t.Fatalf("expected healthy google_vertex provider probe, got %s", testRec.Body.String())
	}
}

func TestBifrostHandlers_AC2_AIStudioSecretRotationMetadataOnlyAndRevoke(t *testing.T) {
	env := setupBifrostHandlerTestEnv(t)

	const rawSecret = "AIzaSyHttpHandlerSentinelSecret887766554433"
	putReq, putRec := env.do(http.MethodPut, "/api/v1/platform/bifrost/providers/google/secret", "platform-admin@hugo.test",
		map[string]string{"Idempotency-Key": "idem-bf-secret-1"},
		map[string]any{
			"plane":               "platform_managed",
			"google_backend_mode": "google_ai_studio",
			"secret_value":        rawSecret,
			"reason":              "rotate gemini key",
		},
	)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT bifrost/providers/google/secret = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
	}
	env.assertOpenAPIResponse(putReq, putRec)
	if strings.Contains(putRec.Body.String(), rawSecret) {
		t.Fatalf("plaintext secret leaked in PUT provider secret HTTP response")
	}
	var prov gen.PlatformBifrostProvider
	if err := json.Unmarshal(putRec.Body.Bytes(), &prov); err != nil {
		t.Fatalf("decode PlatformBifrostProvider: %v", err)
	}
	if prov.CredentialSource == nil || *prov.CredentialSource != platformbifrost.CredentialSourcePlatformManaged {
		t.Fatalf("credential_source = %v, want platform_managed", prov.CredentialSource)
	}
	if prov.Version == nil || *prov.Version != "v1" || prov.Fingerprint == nil || *prov.Fingerprint == "" {
		t.Fatalf("expected version=v1 and non-empty fingerprint, got %+v", prov)
	}

	// List providers must return metadata only, never plaintext.
	listReq, listRec := env.do(http.MethodGet, "/api/v1/platform/bifrost/providers", "platform-admin@hugo.test", nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET bifrost/providers = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
	}
	env.assertOpenAPIResponse(listReq, listRec)
	if strings.Contains(listRec.Body.String(), rawSecret) {
		t.Fatalf("plaintext secret leaked in GET bifrost/providers response")
	}

	// Status must reflect google_ai_studio and secret revision v1.
	stReq, stRec := env.do(http.MethodGet, "/api/v1/platform/bifrost/status", "platform-admin@hugo.test", nil, nil)
	if stRec.Code != http.StatusOK {
		t.Fatalf("GET bifrost/status = %d, want 200", stRec.Code)
	}
	env.assertOpenAPIResponse(stReq, stRec)
	if strings.Contains(stRec.Body.String(), rawSecret) {
		t.Fatalf("plaintext secret leaked in GET bifrost/status")
	}
	var st gen.PlatformBifrostStatus
	_ = json.Unmarshal(stRec.Body.Bytes(), &st)
	if st.GoogleBackendMode == nil || *st.GoogleBackendMode != platformbifrost.GoogleBackendAIStudio {
		t.Fatalf("status.google_backend_mode = %v, want google_ai_studio", st.GoogleBackendMode)
	}
	if st.SecretRevisions == nil || (*st.SecretRevisions)["google"] != "v1" {
		t.Fatalf("status.secret_revisions = %v, want google=v1", st.SecretRevisions)
	}

	// Revoke secret and verify health becomes revoked.
	revReq, revRec := env.do(http.MethodPost, "/api/v1/platform/bifrost/providers/google/revoke", "platform-admin@hugo.test",
		map[string]string{"Idempotency-Key": "idem-bf-revoke-1"}, nil)
	if revRec.Code != http.StatusOK {
		t.Fatalf("POST bifrost/providers/google/revoke = %d, want 200; body=%s", revRec.Code, revRec.Body.String())
	}
	env.assertOpenAPIResponse(revReq, revRec)
	var revoked gen.PlatformBifrostProvider
	_ = json.Unmarshal(revRec.Body.Bytes(), &revoked)
	if revoked.Health == nil || *revoked.Health != "revoked" {
		t.Fatalf("revoked provider health = %v, want revoked", revoked.Health)
	}

	// Repeat revoke MUST return 409 Conflict (not 404 Not Found; Bugbot R1 #2).
	rev2Req, rev2Rec := env.do(http.MethodPost, "/api/v1/platform/bifrost/providers/google/revoke", "platform-admin@hugo.test",
		map[string]string{"Idempotency-Key": "idem-bf-revoke-2"}, nil)
	if rev2Rec.Code != http.StatusConflict {
		t.Fatalf("repeat POST bifrost/providers/google/revoke = %d, want 409 Conflict; body=%s", rev2Rec.Code, rev2Rec.Body.String())
	}
	env.assertOpenAPIResponse(rev2Req, rev2Rec)
}

func TestBifrostHandlers_AC3_AuthzEnforcerZeroRoleChecksAndCrossPlaneRejection(t *testing.T) {
	env := setupBifrostHandlerTestEnv(t)

	// 1. All 10 endpoints deny tenant callers via Casbin with 403 and unauthenticated callers with 401.
	routes := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/platform/bifrost/status", nil},
		{http.MethodGet, "/api/v1/platform/bifrost/config", nil},
		{http.MethodPut, "/api/v1/platform/bifrost/config", map[string]any{"config_text": `{"providers":{"vertex":{}}}`}},
		{http.MethodPost, "/api/v1/platform/bifrost/validate", map[string]any{"config_text": `{"providers":{"vertex":{}}}`}},
		{http.MethodPost, "/api/v1/platform/bifrost/reload", nil},
		{http.MethodPost, "/api/v1/platform/bifrost/restart", nil},
		{http.MethodGet, "/api/v1/platform/bifrost/providers", nil},
		{http.MethodPut, "/api/v1/platform/bifrost/providers/openai/secret", map[string]any{"secret_ref": "gsm:openai"}},
		{http.MethodPost, "/api/v1/platform/bifrost/providers/openai/revoke", nil},
		{http.MethodPost, "/api/v1/platform/bifrost/providers/google/test", nil},
	}

	for _, rt := range routes {
		_, unauth := env.do(rt.method, rt.path, "", nil, rt.body)
		if unauth.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauthenticated = %d, want 401", rt.method, rt.path, unauth.Code)
		}
		for _, caller := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "viewer@acme.test"} {
			_, denied := env.do(rt.method, rt.path, caller, nil, rt.body)
			if denied.Code != http.StatusForbidden {
				t.Errorf("%s %s as %s = %d, want 403; body=%s", rt.method, rt.path, caller, denied.Code, denied.Body.String())
			}
		}
	}

	// Verify caller emails are NEVER logged or emitted on auth refusal.
	refusalLogs := env.logBuf.String()
	for _, forbiddenEmail := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "viewer@acme.test"} {
		if strings.Contains(refusalLogs, forbiddenEmail) {
			t.Errorf("auth refusal log leaked caller email %q", forbiddenEmail)
		}
	}
	if len(env.refusalAuditor.Events()) == 0 {
		t.Errorf("expected refusal audit events recorded for denied Bifrost requests")
	}

	// 2. Cross-plane tenant_byok payloads rejected with 422.
	cp1Req, cp1 := env.do(http.MethodPut, "/api/v1/platform/bifrost/providers/openai/secret", "platform-admin@hugo.test", nil, map[string]any{
		"plane":        "tenant_byok",
		"account_id":   "acct_acme",
		"secret_value": "sk-tenant-1234567890",
	})
	if cp1.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT cross-plane provider secret = %d, want 422; body=%s", cp1.Code, cp1.Body.String())
	}
	env.assertOpenAPIResponse(cp1Req, cp1)

	cp2Req, cp2 := env.do(http.MethodPut, "/api/v1/platform/bifrost/config", "platform-admin@hugo.test", nil, map[string]any{
		"credential_source": "tenant_byok",
		"config_text":       `{"providers":{"vertex":{}}}`,
	})
	if cp2.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT cross-plane config = %d, want 422; body=%s", cp2.Code, cp2.Body.String())
	}
	env.assertOpenAPIResponse(cp2Req, cp2)

	// 3. Static AST check: zero `if role ==` checks in bifrost_handlers.go and internal/platform/bifrost/*.go.
	_, thisFile, _, _ := runtime.Caller(0)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "..", ".."))
	filesToScan := []string{
		filepath.Join(repoRoot, "internal/cloud/api/platform/bifrost_handlers.go"),
	}
	entries, err := os.ReadDir(filepath.Join(repoRoot, "internal/platform/bifrost"))
	if err != nil {
		t.Fatalf("ReadDir internal/platform/bifrost: %v", err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			filesToScan = append(filesToScan, filepath.Join(repoRoot, "internal/platform/bifrost", e.Name()))
		}
	}
	fset := token.NewFileSet()
	for _, path := range filesToScan {
		parsed, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			bin, ok := n.(*ast.BinaryExpr)
			if !ok || (bin.Op != token.EQL && bin.Op != token.NEQ) {
				return true
			}
			for _, side := range []ast.Expr{bin.X, bin.Y} {
				if id, ok := side.(*ast.Ident); ok && strings.Contains(strings.ToLower(id.Name), "role") {
					t.Errorf("forbidden role check in %s at %s", path, fset.Position(bin.Pos()))
				}
			}
			return true
		})
	}
}

func TestBifrostHandlers_AC4_ReloadFallbackSupervisedRestartAndFailClosedHealthz(t *testing.T) {
	env := setupBifrostHandlerTestEnv(t)

	// Persist config revision first.
	putReq, putRec := env.do(http.MethodPut, "/api/v1/platform/bifrost/config", "platform-admin@hugo.test",
		map[string]string{"Idempotency-Key": "idem-bf-cfg-1"},
		map[string]any{
			"config_text":               `{"providers":{"vertex":{"project_id":"hugo-517401","region":"us-central1"}}}`,
			"google_backend_mode":       "google_vertex",
			"default_vertex_project_id": "hugo-517401",
			"default_vertex_region":     "us-central1",
			"reload_mode":               "reload_or_restart",
			"reason":                    "test reload",
		},
	)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT bifrost/config = %d, want 200; body=%s", putRec.Code, putRec.Body.String())
	}
	env.assertOpenAPIResponse(putReq, putRec)

	// Reload hits 501 -> falls back to supervised restart -> /healthz 200 -> returns 200 OK.
	relReq, relRec := env.do(http.MethodPost, "/api/v1/platform/bifrost/reload", "platform-admin@hugo.test",
		map[string]string{"Idempotency-Key": "idem-bf-reload-1"}, nil)
	if relRec.Code != http.StatusOK {
		t.Fatalf("POST bifrost/reload = %d, want 200; body=%s", relRec.Code, relRec.Body.String())
	}
	env.assertOpenAPIResponse(relReq, relRec)
	var st gen.PlatformBifrostStatus
	if err := json.Unmarshal(relRec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode reload status: %v", err)
	}
	if st.LastAction == nil || *st.LastAction != "supervised_restart" {
		t.Fatalf("last_action = %v, want supervised_restart", st.LastAction)
	}
	if st.HealthzVerified == nil || !*st.HealthzVerified {
		t.Fatalf("expected healthz_verified=true, got %+v", st)
	}

	// When post-action /healthz fails (HTTP 503), reload & restart MUST fail closed with 503!
	env.healthzCode.Store(http.StatusServiceUnavailable)
	failReloadReq, failReload := env.do(http.MethodPost, "/api/v1/platform/bifrost/reload", "platform-admin@hugo.test", nil, nil)
	if failReload.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST bifrost/reload with failing /healthz = %d, want 503; body=%s", failReload.Code, failReload.Body.String())
	}
	env.assertOpenAPIResponse(failReloadReq, failReload)

	failRestartReq, failRestart := env.do(http.MethodPost, "/api/v1/platform/bifrost/restart", "platform-admin@hugo.test", nil, nil)
	if failRestart.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST bifrost/restart with failing /healthz = %d, want 503; body=%s", failRestart.Code, failRestart.Body.String())
	}
	env.assertOpenAPIResponse(failRestartReq, failRestart)

	// Verify immutable audit chain integrity.
	if _, err := env.paStore.Audit().VerifyChain(context.Background()); err != nil {
		t.Fatalf("VerifyChain: %v", err)
	}
}

func TestBifrostHandlers_AC2_PlatformBifrostOverview(t *testing.T) {
	env := setupBifrostHandlerTestEnv(t)

	// 1. Platform Admin receives consolidated Tier-1 HuGo Inference Service overview
	// with strict Cloud Bifrost routing_plane and boundary policy.
	req, rec := env.do(http.MethodGet, "/api/v1/platform/bifrost/overview", "platform-admin@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET bifrost/overview = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var ov gen.PlatformBifrostOverview
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if ov.RoutingPlane != gen.CloudBifrost {
		t.Fatalf("routing_plane=%q want %q", ov.RoutingPlane, gen.CloudBifrost)
	}
	if !strings.Contains(ov.ServiceName, "HuGo Inference Service") {
		t.Fatalf("unexpected service_name=%q", ov.ServiceName)
	}
	if !strings.Contains(ov.BoundaryPolicy, "Team BYOK") || !strings.Contains(ov.BoundaryPolicy, "Personal BYOK") {
		t.Fatalf("boundary_policy missing explicit BYOK exclusion: %q", ov.BoundaryPolicy)
	}

	// 2. Non-platform tenant owner is denied 403.
	_, denyRec := env.do(http.MethodGet, "/api/v1/platform/bifrost/overview", "owner@acme.test", nil, nil)
	if denyRec.Code != http.StatusForbidden {
		t.Fatalf("tenant owner GET bifrost/overview = %d, want 403; body=%s", denyRec.Code, denyRec.Body.String())
	}
}
