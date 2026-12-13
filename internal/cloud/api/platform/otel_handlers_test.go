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
	"testing/fstest"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type otelHandlerTestEnv struct {
	*platformAdminTestEnv
	otelSvc       *platformotel.Service
	cfgPath       string
	healthStatus  *atomic.Int32
	healthBody    *atomic.Value
	hotReloadFail *atomic.Bool
	hotReloadHits *atomic.Int32
	restartHits   *atomic.Int32
}

func setupOtelHandlerTestEnv(t *testing.T) *otelHandlerTestEnv {
	t.Helper()
	ctx := context.Background()
	paEnv := setupPlatformAdminTestEnv(t)

	cfgPath := filepath.Join(t.TempDir(), "collector.yaml")
	initialYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if err := platformotel.WriteConfigAtomic(cfgPath, []byte(initialYAML), 0o640); err != nil {
		t.Fatalf("write initial collector config: %v", err)
	}
	if _, err := paEnv.paStore.ConfigRevisions().AppendNext(ctx, platformadmin.PlatformConfigRevision{
		Component:  platformadmin.ConfigComponentOtel,
		Digest:     platformotel.ConfigDigest(initialYAML),
		StorageRef: cfgPath,
		Summary:    "seed otel baseline",
		Status:     "active",
		Metadata: platformadmin.JSONMap{
			"config_text":   initialYAML,
			"exporter_mode": platformotel.ExporterModeGoogleCloud,
			"project_id":    "hugo-517401",
			"reload_mode":   platformotel.ReloadModeSighupThenRestart,
		},
		CreatedBy: "seed",
	}); err != nil {
		t.Fatalf("seed otel revision: %v", err)
	}

	healthStatus := &atomic.Int32{}
	healthStatus.Store(http.StatusOK)
	healthBody := &atomic.Value{}
	healthBody.Store(`{"service":"hugo-otel-collector","status":"ok","version":"0.1.0.0.dev"}`)
	healthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(int(healthStatus.Load()))
		if raw, ok := healthBody.Load().(string); ok {
			_, _ = w.Write([]byte(raw))
		}
	}))
	t.Cleanup(healthSrv.Close)

	hotReloadFail := &atomic.Bool{}
	hotReloadHits := &atomic.Int32{}
	restartHits := &atomic.Int32{}

	otelSvc := platformotel.NewService(platformotel.Config{
		Store:               paEnv.paStore,
		ConfigPath:          cfgPath,
		HealthzURL:          healthSrv.URL + "/healthz",
		ReloadMode:          platformotel.ReloadModeSighupThenRestart,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  300 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 3,
		HotReloadFunc: func(_ context.Context, _ string) error {
			hotReloadHits.Add(1)
			if hotReloadFail.Load() {
				return platformotel.ErrReloadUnsupported
			}
			return nil
		},
		RestartFunc: func(_ context.Context, _ string) error {
			restartHits.Add(1)
			return nil
		},
		Clock: paEnv.clock,
	})

	h := platformapi.NewHandler(platformapi.Config{
		Enforcer:      paEnv.enforcer,
		PlatformAdmin: paEnv.paService,
		PlatformOtel:  otelSvc,
		Auditor:       paEnv.auditChain,
		Clock:         paEnv.clock,
		Logger:        paEnv.logger,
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

	router := chi.NewRouter()
	gen.MountPlanned(
		router,
		platformapi.WrapServer(gen.Unimplemented{}, h),
		gen.WithPlannedSpec(paEnv.spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)
	paEnv.handler = h
	paEnv.router = router

	return &otelHandlerTestEnv{
		platformAdminTestEnv: paEnv,
		otelSvc:              otelSvc,
		cfgPath:              cfgPath,
		healthStatus:         healthStatus,
		healthBody:           healthBody,
		hotReloadFail:        hotReloadFail,
		hotReloadHits:        hotReloadHits,
		restartHits:          restartHits,
	}
}

func TestAC1_OtelHTTPHandlersValidPutReloadRestart(t *testing.T) {
	env := setupOtelHandlerTestEnv(t)

	// 1. GET status & config as operator@hugo.test and platform-admin@hugo.test
	_, stRec := env.do(http.MethodGet, "/api/v1/platform/otel/status", "operator@hugo.test", nil, nil)
	if stRec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200: %s", stRec.Code, stRec.Body.String())
	}
	if stRec.Header().Get("Cache-Control") != "no-store" || stRec.Header().Get(buildinfo.HeaderVersion) == "" {
		t.Fatalf("missing required health/cache headers: %v", stRec.Header())
	}
	var st gen.PlatformOtelStatus
	if err := json.Unmarshal(stRec.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Service == nil || *st.Service != "hugo-otel-collector" || st.Health == nil || *st.Health != "ok" {
		t.Fatalf("unexpected initial status: %+v", st)
	}
	if st.ProjectId == nil || *st.ProjectId != "hugo-517401" {
		t.Fatalf("expected project_id hugo-517401, got %v", st.ProjectId)
	}

	_, cfgRec := env.do(http.MethodGet, "/api/v1/platform/otel/config", "platform-admin@hugo.test", nil, nil)
	if cfgRec.Code != http.StatusOK {
		t.Fatalf("GET config = %d, want 200: %s", cfgRec.Code, cfgRec.Body.String())
	}

	// 2. PUT valid config with Idempotency-Key (replay returns identical revision)
	updatedYAML := platformotel.DefaultCloudConfigYAML("hugo-517401") + "# http ac1 update\n"
	putBody := map[string]any{
		"config_text":   updatedYAML,
		"exporter_mode": "googlecloud",
		"project_id":    "hugo-517401",
		"reason":        "AC1 http put",
	}
	idemHdr := map[string]string{"Idempotency-Key": "otel-put-ac1-001"}
	_, putRec1 := env.do(http.MethodPut, "/api/v1/platform/otel/config", "operator@hugo.test", idemHdr, putBody)
	if putRec1.Code != http.StatusOK {
		t.Fatalf("PUT config = %d, want 200: %s", putRec1.Code, putRec1.Body.String())
	}
	_, putRec2 := env.do(http.MethodPut, "/api/v1/platform/otel/config", "operator@hugo.test", idemHdr, putBody)
	if putRec2.Code != http.StatusOK || putRec1.Body.String() != putRec2.Body.String() {
		t.Fatalf("idempotent PUT replay mismatch: code=%d body1=%s body2=%s", putRec2.Code, putRec1.Body.String(), putRec2.Body.String())
	}

	// 3. POST reload (hot reload succeeds -> health: ok)
	_, relRec := env.do(http.MethodPost, "/api/v1/platform/otel/reload", "operator@hugo.test", nil, nil)
	if relRec.Code != http.StatusOK {
		t.Fatalf("POST reload = %d, want 200: %s", relRec.Code, relRec.Body.String())
	}
	var relSt gen.PlatformOtelStatus
	if err := json.Unmarshal(relRec.Body.Bytes(), &relSt); err != nil {
		t.Fatalf("decode reload status: %v", err)
	}
	if relSt.Health == nil || *relSt.Health != "ok" || relSt.LastActionMode == nil || *relSt.LastActionMode != "sighup" {
		t.Fatalf("expected sighup ok reload, got %+v", relSt)
	}

	// 4. Hot reload unsupported -> automatic supervised restart fallback -> health: ok
	env.hotReloadFail.Store(true)
	_, relFallback := env.do(http.MethodPost, "/api/v1/platform/otel/reload", "platform-admin@hugo.test", nil, nil)
	if relFallback.Code != http.StatusOK {
		t.Fatalf("POST reload fallback = %d, want 200: %s", relFallback.Code, relFallback.Body.String())
	}
	var fbSt gen.PlatformOtelStatus
	if err := json.Unmarshal(relFallback.Body.Bytes(), &fbSt); err != nil {
		t.Fatalf("decode fallback status: %v", err)
	}
	if fbSt.Health == nil || *fbSt.Health != "ok" || fbSt.LastActionMode == nil || *fbSt.LastActionMode != "supervised_restart" {
		t.Fatalf("expected supervised_restart fallback ok, got %+v", fbSt)
	}

	// 5. Explicit POST restart -> health: ok & restart_count incremented
	_, rstRec := env.do(http.MethodPost, "/api/v1/platform/otel/restart", "operator@hugo.test", nil, map[string]any{"reason": "planned restart"})
	if rstRec.Code != http.StatusOK {
		t.Fatalf("POST restart = %d, want 200: %s", rstRec.Code, rstRec.Body.String())
	}
	var rstSt gen.PlatformOtelStatus
	if err := json.Unmarshal(rstRec.Body.Bytes(), &rstSt); err != nil {
		t.Fatalf("decode restart status: %v", err)
	}
	if rstSt.Health == nil || *rstSt.Health != "ok" || rstSt.RestartCount == nil || *rstSt.RestartCount < 2 {
		t.Fatalf("expected healthy restart with restart_count>=2, got %+v", rstSt)
	}
}

func TestAC2_OtelHTTPHandlersInvalidValidationNoMutationAndNoSecretLeak(t *testing.T) {
	env := setupOtelHandlerTestEnv(t)

	_, beforeRec := env.do(http.MethodGet, "/api/v1/platform/otel/status", "operator@hugo.test", nil, nil)
	var beforeSt gen.PlatformOtelStatus
	_ = json.Unmarshal(beforeRec.Body.Bytes(), &beforeSt)

	secretVal := "AIzaSySecretKeyNeverEchoed999999999999"
	invalidPayload := map[string]any{
		"exporter_mode": "otlp",
		"config_text": `extensions:
  health_check:
    endpoint: 127.0.0.1:13133
receivers:
  otlp:
    protocols:
      grpc:
        endpoint: 0.0.0.0:4317
exporters:
  otlp:
    endpoint: collector.example.test:4317
    headers:
      x-api-key: "` + secretVal + `"
service:
  extensions: [health_check]
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [otlp]
`,
	}

	// Validate returns HTTP 200 with ok=false and deterministic errors, zero secret leak.
	_, v1 := env.do(http.MethodPost, "/api/v1/platform/otel/validate", "operator@hugo.test", nil, invalidPayload)
	_, v2 := env.do(http.MethodPost, "/api/v1/platform/otel/validate", "operator@hugo.test", nil, invalidPayload)
	if v1.Code != http.StatusOK || v2.Code != http.StatusOK {
		t.Fatalf("validate status = %d/%d, want 200", v1.Code, v2.Code)
	}
	if v1.Body.String() != v2.Body.String() {
		t.Fatalf("validate output non-deterministic:\n%s\nvs\n%s", v1.Body.String(), v2.Body.String())
	}
	if strings.Contains(v1.Body.String(), secretVal) {
		t.Fatalf("secret leaked in validate response: %s", v1.Body.String())
	}
	var valRes gen.PlatformConfigValidationResult
	if err := json.Unmarshal(v1.Body.Bytes(), &valRes); err != nil {
		t.Fatalf("decode validation result: %v", err)
	}
	if valRes.Ok == nil || *valRes.Ok {
		t.Fatalf("expected ok=false for secret-bearing config, got %+v", valRes)
	}

	// PUT rejects with 422 problem+json and never echoes secret.
	_, putBad := env.do(http.MethodPut, "/api/v1/platform/otel/config", "operator@hugo.test", nil, invalidPayload)
	if putBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT invalid status = %d, want 422: %s", putBad.Code, putBad.Body.String())
	}
	if strings.Contains(putBad.Body.String(), secretVal) {
		t.Fatalf("secret leaked in 422 response: %s", putBad.Body.String())
	}

	// Active revision must remain untouched.
	_, afterRec := env.do(http.MethodGet, "/api/v1/platform/otel/status", "operator@hugo.test", nil, nil)
	var afterSt gen.PlatformOtelStatus
	_ = json.Unmarshal(afterRec.Body.Bytes(), &afterSt)
	if *beforeSt.ActiveRevision != *afterSt.ActiveRevision || *beforeSt.ConfigDigest != *afterSt.ConfigDigest {
		t.Fatalf("active revision mutated by invalid validate/put: before=%+v after=%+v", beforeSt, afterSt)
	}
}

func TestAC3_OtelHTTPHandlersRBACAndZeroRoleChecks(t *testing.T) {
	env := setupOtelHandlerTestEnv(t)

	validBody := map[string]any{
		"config_text":   platformotel.DefaultCloudConfigYAML("hugo-517401"),
		"exporter_mode": "googlecloud",
		"project_id":    "hugo-517401",
	}

	endpoints := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/platform/otel/status", nil},
		{http.MethodGet, "/api/v1/platform/otel/config", nil},
		{http.MethodPost, "/api/v1/platform/otel/validate", validBody},
		{http.MethodPut, "/api/v1/platform/otel/config", validBody},
		{http.MethodPost, "/api/v1/platform/otel/reload", nil},
		{http.MethodPost, "/api/v1/platform/otel/restart", nil},
	}

	deniedPersonas := []string{
		"owner@acme.test",
		"admin@acme.test",
		"member@acme.test",
		"viewer@acme.test",
		"approver@acme.test",
	}

	for _, ep := range endpoints {
		// Unauthenticated -> 401
		_, unauth := env.do(ep.method, ep.path, "", nil, ep.body)
		if unauth.Code != http.StatusUnauthorized {
			t.Errorf("%s %s unauth = %d, want 401", ep.method, ep.path, unauth.Code)
		}
		// Tenant personas -> 403
		for _, p := range deniedPersonas {
			_, rec := env.do(ep.method, ep.path, p, nil, ep.body)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s as %s = %d, want 403: %s", ep.method, ep.path, p, rec.Code, rec.Body.String())
			}
		}
		// Platform operator -> 200
		_, okRec := env.do(ep.method, ep.path, "operator@hugo.test", nil, ep.body)
		if okRec.Code != http.StatusOK {
			t.Errorf("%s %s as operator@hugo.test = %d, want 200: %s", ep.method, ep.path, okRec.Code, okRec.Body.String())
		}
	}

	// AST guard: zero `if role ==` checks in OTel supervisor or handler code.
	_, thisFile, _, _ := runtime.Caller(0)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", "..", ".."))
	scanFiles := []string{
		filepath.Join(repoRoot, "internal", "cloud", "api", "platform", "otel_handlers.go"),
		filepath.Join(repoRoot, "internal", "platform", "otel", "supervisor.go"),
		filepath.Join(repoRoot, "internal", "platform", "otel", "validate.go"),
	}
	fset := token.NewFileSet()
	for _, fpath := range scanFiles {
		file, err := parser.ParseFile(fset, fpath, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", fpath, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			bin, ok := n.(*ast.BinaryExpr)
			if !ok || (bin.Op != token.EQL && bin.Op != token.NEQ) {
				return true
			}
			if id, ok := bin.X.(*ast.Ident); ok && strings.EqualFold(id.Name, "role") {
				t.Errorf("forbidden direct role comparison in %s", fpath)
			}
			return true
		})
	}
}

func TestAC3_OtelCrossTenantHeaderMatrix(t *testing.T) {
	env := setupOtelHandlerTestEnv(t)
	hdr := map[string]string{"X-Hugo-Account": "acme"}

	_, opRec := env.do(http.MethodGet, "/api/v1/platform/otel/status", "operator@hugo.test", hdr, nil)
	if opRec.Code != http.StatusOK {
		t.Fatalf("operator with X-Hugo-Account: acme = %d, want 200: %s", opRec.Code, opRec.Body.String())
	}
	_, acmeRec := env.do(http.MethodGet, "/api/v1/platform/otel/status", "owner@acme.test", hdr, nil)
	if acmeRec.Code != http.StatusForbidden {
		t.Fatalf("owner@acme.test with X-Hugo-Account: acme = %d, want 403: %s", acmeRec.Code, acmeRec.Body.String())
	}
	_, globexRec := env.do(http.MethodGet, "/api/v1/platform/otel/status", "owner@globex.test", hdr, nil)
	if globexRec.Code != http.StatusNotFound {
		t.Fatalf("owner@globex.test with X-Hugo-Account: acme = %d, want 404: %s", globexRec.Code, globexRec.Body.String())
	}
}

func TestAC4_OtelHTTPHandlersHealthzFailClosedAndSeedManifestIdempotency(t *testing.T) {
	ctx := context.Background()
	env := setupOtelHandlerTestEnv(t)

	// 1. Collector /healthz unhealthy -> reload & restart MUST fail closed with HTTP 503.
	env.healthStatus.Store(http.StatusServiceUnavailable)
	env.healthBody.Store(`{"service":"hugo-otel-collector","status":"down"}`)

	_, relFail := env.do(http.MethodPost, "/api/v1/platform/otel/reload", "operator@hugo.test", nil, nil)
	if relFail.Code != http.StatusServiceUnavailable {
		t.Fatalf("reload when /healthz=503 returned %d, want 503: %s", relFail.Code, relFail.Body.String())
	}
	_, rstFail := env.do(http.MethodPost, "/api/v1/platform/otel/restart", "operator@hugo.test", nil, nil)
	if rstFail.Code != http.StatusServiceUnavailable {
		t.Fatalf("restart when /healthz=503 returned %d, want 503: %s", rstFail.Code, rstFail.Body.String())
	}
	_, stUnhealthy := env.do(http.MethodGet, "/api/v1/platform/otel/status", "operator@hugo.test", nil, nil)
	var st gen.PlatformOtelStatus
	_ = json.Unmarshal(stUnhealthy.Body.Bytes(), &st)
	if st.Health == nil || *st.Health == "ok" {
		t.Fatalf("expected status.health != ok when /healthz is down, got %+v", st)
	}

	// 2. Seed manifest 272-platform-observability.yaml validates, runs atomically in Tx,
	// is 100% idempotent (RowsChanged == 0 on 2nd run), and contains zero secrets.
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
	found272 := false
	for _, entry := range idx.Manifests {
		if entry.File == "272-platform-observability.yaml" {
			found272 = true
		}
	}
	if !found272 {
		t.Fatalf("000-index.yaml missing 272-platform-observability.yaml")
	}

	raw272, err := os.ReadFile(filepath.Join(manifestsDir, "272-platform-observability.yaml"))
	if err != nil {
		t.Fatalf("ReadFile(272-platform-observability.yaml): %v", err)
	}
	for _, forbidden := range []string{"sk-proj-", "sk-ant-", "AIzaSy", "xai-", "BEGIN PRIVATE KEY"} {
		if strings.Contains(string(raw272), forbidden) {
			t.Fatalf("272-platform-observability.yaml contains forbidden secret pattern %q", forbidden)
		}
	}

	obsFS := fstest.MapFS{
		"000-index.yaml": {
			Data: []byte("version: 1\nmanifests:\n  - 272-platform-observability.yaml\n"),
		},
		"272-platform-observability.yaml": {Data: raw272},
	}

	tx := fakes.NewMemoryTx()
	idOf := func(r seed.Record) string { s, _ := r["id"].(string); return s }
	revRepo := fakes.NewMemoryRepo(idOf, fakes.WithTx[seed.Record](tx), fakes.WithGlobalScope[seed.Record]())
	store, err := seed.NewRepoStore(tx, map[string]seed.EntityRepository{
		"platform_config_revisions": seed.NewRecordRepoAdapter(revRepo, seed.RecordRepoOptions{}),
	})
	if err != nil {
		t.Fatalf("NewRepoStore: %v", err)
	}
	runner, err := seed.NewRunner(store, seed.WithFS(obsFS))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("seed Run #1: %v", err)
	}
	if r1.RowsChanged == 0 {
		t.Fatalf("expected RowsChanged > 0 on first run, got %+v", r1)
	}
	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("seed Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		t.Fatalf("expected RowsChanged == 0 on second idempotent run, got %+v", r2)
	}

	// Verify seeded config_text passes deterministic OTel config validator targeting hugo-517401!
	seededPage, err := revRepo.List(ctx, ports.ListOpts{})
	if err != nil || len(seededPage.Items) != 1 {
		t.Fatalf("list seeded otel revision: len=%d err=%v", len(seededPage.Items), err)
	}
	meta, _ := seededPage.Items[0]["metadata"].(map[string]any)
	cfgText, _ := meta["config_text"].(string)
	valRes := platformotel.ValidateConfig(platformotel.ConfigInput{
		ConfigText:   cfgText,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
	})
	if !valRes.OK || valRes.ProjectID != "hugo-517401" {
		t.Fatalf("seeded otel config failed validation or wrong project: %+v", valRes)
	}
	if seededPage.Items[0]["digest"] != valRes.Digest {
		t.Fatalf("seeded digest %v != computed digest %s", seededPage.Items[0]["digest"], valRes.Digest)
	}
}
