package otel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
)

type fixedClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fixedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(time.Second)
	return c.now
}

func (c *fixedClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

func openTestPlatformStore(t *testing.T) *platformadmin.Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "platform_otel_test.db")
	store, err := platformadmin.Open(ctx, platformadmin.DialectSQLite, "file:"+dbPath+"?_pragma=foreign_keys(1)",
		platformadmin.WithClock(&fixedClock{now: time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)}),
	)
	if err != nil {
		t.Fatalf("open platformadmin sqlite store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	sqlDB, err := store.DB().DB()
	if err != nil {
		t.Fatalf("store.DB().DB(): %v", err)
	}
	if err := platformadmin.ApplySQLiteSchema(ctx, sqlDB); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}
	return store
}

func newHealthzServer(t *testing.T, statusCode *atomic.Int32, body *atomic.Value) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := int(statusCode.Load())
		if code == 0 {
			code = http.StatusOK
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		if raw, ok := body.Load().(string); ok {
			_, _ = w.Write([]byte(raw))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestAC1_ValidConfigUpdateReloadHotAndRestartFallback(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "collector.yaml")

	initialYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if err := platformotel.WriteConfigAtomic(cfgPath, []byte(initialYAML), 0o640); err != nil {
		t.Fatalf("seed initial collector.yaml: %v", err)
	}
	// Seed active revision 1.
	if _, err := store.ConfigRevisions().AppendNext(ctx, platformadmin.PlatformConfigRevision{
		Component:  platformadmin.ConfigComponentOtel,
		Digest:     platformotel.ConfigDigest(initialYAML),
		StorageRef: cfgPath,
		Summary:    "seed baseline",
		Status:     "active",
		Metadata: platformadmin.JSONMap{
			"config_text":   initialYAML,
			"exporter_mode": platformotel.ExporterModeGoogleCloud,
			"project_id":    platformotel.DefaultProjectID,
			"reload_mode":   platformotel.ReloadModeSighupThenRestart,
		},
		CreatedBy: "seed",
	}); err != nil {
		t.Fatalf("seed initial revision: %v", err)
	}

	var healthStatus atomic.Int32
	healthStatus.Store(http.StatusOK)
	var healthBody atomic.Value
	healthBody.Store(`{"service":"hugo-otel-collector","status":"ok","version":"0.1.0.0.dev"}`)
	healthSrv := newHealthzServer(t, &healthStatus, &healthBody)

	var (
		hotReloadCalls atomic.Int32
		restartCalls   atomic.Int32
		hotReloadFail  atomic.Bool
	)

	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		HealthzURL:          healthSrv.URL + "/healthz",
		ReloadMode:          platformotel.ReloadModeSighupThenRestart,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  500 * time.Millisecond,
		HealthProbeInterval: 10 * time.Millisecond,
		HealthProbeAttempts: 3,
		HotReloadFunc: func(_ context.Context, path string) error {
			hotReloadCalls.Add(1)
			if _, err := os.Stat(path); err != nil {
				return err
			}
			if hotReloadFail.Load() {
				return platformotel.ErrReloadUnsupported
			}
			return nil
		},
		RestartFunc: func(_ context.Context, _ string) error {
			restartCalls.Add(1)
			return nil
		},
	})

	// 1) Valid config PUT + SIGHUP hot reload succeeds and reports health: ok.
	updatedYAML := platformotel.DefaultCloudConfigYAML("hugo-517401") + "# tuned batch window\n"
	putSnap, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   updatedYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		Reason:       "AC1 hot reload update",
	})
	if err != nil {
		t.Fatalf("PutConfig valid failed: %v", err)
	}
	if putSnap.Status != "validated" || putSnap.Revision != "otel-r2" {
		t.Fatalf("unexpected PutConfig snapshot: status=%q revision=%q", putSnap.Status, putSnap.Revision)
	}
	if putSnap.AuditID == "" {
		t.Fatalf("expected immutable audit_id on PutConfig")
	}

	status, err := svc.Reload(ctx, "operator@hugo.test", "apply AC1 hot reload")
	if err != nil {
		t.Fatalf("Reload hot path failed: %v", err)
	}
	if status.Health != "ok" {
		t.Fatalf("expected health=ok, got %q", status.Health)
	}
	if status.LastAction != "reload" || status.LastActionMode != "sighup" || status.LastActionOutcome != "ok" {
		t.Fatalf("unexpected reload action telemetry: %+v", status)
	}
	if hotReloadCalls.Load() != 1 || restartCalls.Load() != 0 {
		t.Fatalf("expected 1 hot reload & 0 restarts, got hot=%d restart=%d", hotReloadCalls.Load(), restartCalls.Load())
	}
	// Verify atomic file write landed and left no .tmp debris.
	onDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read written config: %v", err)
	}
	if string(onDisk) != updatedYAML {
		t.Fatalf("on-disk config mismatch after atomic write")
	}
	entries, _ := os.ReadDir(cfgDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file after atomic write: %s", e.Name())
		}
	}

	// 2) Hot reload unsupported -> supervised restart fallback -> health: ok & restart_count == 1.
	hotReloadFail.Store(true)
	fallbackYAML := platformotel.DefaultCloudConfigYAML("hugo-517401") + "# fallback restart config\n"
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   fallbackYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		Reason:       "AC1 restart fallback",
	}); err != nil {
		t.Fatalf("PutConfig fallback failed: %v", err)
	}
	status, err = svc.Reload(ctx, "operator@hugo.test", "apply with fallback")
	if err != nil {
		t.Fatalf("Reload restart fallback failed: %v", err)
	}
	if status.Health != "ok" || status.LastActionMode != "supervised_restart" || status.RestartCount != 1 {
		t.Fatalf("expected supervised_restart ok with restart_count=1, got %+v", status)
	}
	if restartCalls.Load() != 1 {
		t.Fatalf("expected 1 restart call, got %d", restartCalls.Load())
	}

	// 3) Unhealthy /healthz after reload -> rollback to prior known-good config + fail closed!
	priorActiveBeforeFailure := status.ActiveRevision
	brokenAtRuntimeYAML := platformotel.DefaultCloudConfigYAML("hugo-517401") + "# causes unhealthy collector\n"
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   brokenAtRuntimeYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		Reason:       "simulate runtime healthz failure",
	}); err != nil {
		t.Fatalf("PutConfig broken runtime yaml failed: %v", err)
	}
	healthStatus.Store(http.StatusServiceUnavailable)
	healthBody.Store(`{"service":"hugo-otel-collector","status":"down"}`)

	_, err = svc.Reload(ctx, "operator@hugo.test", "reload unhealthy")
	var unhealthyErr *platformotel.CollectorUnhealthyError
	if !errors.As(err, &unhealthyErr) {
		t.Fatalf("expected CollectorUnhealthyError on unhealthy /healthz, got %v", err)
	}
	if !unhealthyErr.RolledBack {
		t.Fatalf("expected RolledBack=true after unhealthy /healthz, got %+v", unhealthyErr)
	}
	// Disk must be rolled back to prior known-good fallbackYAML!
	rolledBackDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read rolled back config: %v", err)
	}
	if string(rolledBackDisk) != fallbackYAML {
		t.Fatalf("expected disk config rolled back to prior known-good config")
	}
	// Status must still point active_revision at priorActiveBeforeFailure and report health=unhealthy.
	postFailStatus, err := svc.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus after failure: %v", err)
	}
	if postFailStatus.ActiveRevision != priorActiveBeforeFailure {
		t.Fatalf("expected active_revision preserved at %q, got %q", priorActiveBeforeFailure, postFailStatus.ActiveRevision)
	}
	if postFailStatus.Health == "ok" || !postFailStatus.RolledBack {
		t.Fatalf("expected unhealthy + rolled_back status, got %+v", postFailStatus)
	}

	// 4) Explicit Restart recovers when /healthz returns 200 ok.
	healthStatus.Store(http.StatusOK)
	healthBody.Store(`{"service":"hugo-otel-collector","status":"ok"}`)
	restarted, err := svc.Restart(ctx, "operator@hugo.test", "operator restart")
	if err != nil {
		t.Fatalf("Restart failed: %v", err)
	}
	if restarted.Health != "ok" || restarted.LastAction != "restart" || restarted.LastActionMode != "supervised_restart" {
		t.Fatalf("unexpected Restart status: %+v", restarted)
	}
	// Verify immutable platform_admin_audit chain integrity.
	if _, err := store.Audit().VerifyChain(ctx); err != nil {
		t.Fatalf("platform_admin_audit hash chain broken: %v", err)
	}
}

func TestAC2_InvalidConfigDeterministicValidationNoMutationAndNoSecretLeak(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	cfgPath := filepath.Join(t.TempDir(), "collector.yaml")

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	baselineYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if err := platformotel.WriteConfigAtomic(cfgPath, []byte(baselineYAML), 0o640); err != nil {
		t.Fatalf("write baseline: %v", err)
	}
	if _, err := store.ConfigRevisions().AppendNext(ctx, platformadmin.PlatformConfigRevision{
		Component:  platformadmin.ConfigComponentOtel,
		Digest:     platformotel.ConfigDigest(baselineYAML),
		StorageRef: cfgPath,
		Summary:    "seed active",
		Status:     "active",
		Metadata: platformadmin.JSONMap{
			"config_text":   baselineYAML,
			"exporter_mode": platformotel.ExporterModeGoogleCloud,
			"project_id":    "hugo-517401",
		},
		CreatedBy: "seed",
	}); err != nil {
		t.Fatalf("seed active revision: %v", err)
	}

	svc := platformotel.NewService(platformotel.Config{
		Store:      store,
		ConfigPath: cfgPath,
		Logger:     logger,
	})

	secretLiteral := "sk-proj-supersecret-DO-NOT-LEAK-1234567890"
	cases := []struct {
		name      string
		input     platformotel.ConfigInput
		wantCodes []string
	}{
		{
			name:      "empty config",
			input:     platformotel.ConfigInput{ConfigText: "   "},
			wantCodes: []string{"config_empty"},
		},
		{
			name:      "malformed yaml",
			input:     platformotel.ConfigInput{ConfigText: "extensions:\n  health_check: [broken"},
			wantCodes: []string{"yaml_syntax_error"},
		},
		{
			name: "missing health_check and otlp and pipelines",
			input: platformotel.ConfigInput{
				ConfigText: "exporters:\n  debug: {}\n",
			},
			wantCodes: []string{"missing_extensions", "missing_receivers", "missing_service"},
		},
		{
			name: "invalid exporter_mode and invalid project_id",
			input: platformotel.ConfigInput{
				ConfigText:   baselineYAML,
				ExporterMode: "datadog",
				ProjectID:    "INVALID_PROJECT!!",
				ReloadMode:   "kill9",
			},
			wantCodes: []string{"invalid_exporter_mode", "invalid_project_id", "invalid_reload_mode"},
		},
		{
			name: "embedded plaintext secret rejected without leaking value",
			input: platformotel.ConfigInput{
				ExporterMode: platformotel.ExporterModeOTLP,
				ConfigText: `extensions:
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
      authorization: "Bearer ` + secretLiteral + `"
service:
  extensions: [health_check]
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [otlp]
`,
			},
			wantCodes: []string{"embedded_secret_forbidden"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res1 := svc.Validate(ctx, tc.input)
			res2 := svc.Validate(ctx, tc.input)
			if res1.OK {
				t.Fatalf("expected validation failure for %s", tc.name)
			}
			// Deterministic across repeated runs.
			if !reflect.DeepEqual(res1, res2) {
				t.Fatalf("non-deterministic validation output:\nrun1=%+v\nrun2=%+v", res1, res2)
			}
			gotCodes := map[string]bool{}
			for _, e := range res1.Errors {
				gotCodes[e.Code] = true
			}
			for _, want := range tc.wantCodes {
				if !gotCodes[want] {
					t.Fatalf("missing expected error code %q in %+v", want, res1.Errors)
				}
			}
			// Ensure zero secret leak in serialized validation output.
			rawJSON, _ := json.Marshal(res1)
			if strings.Contains(string(rawJSON), secretLiteral) {
				t.Fatalf("secret literal leaked in validation response!")
			}
			// PutConfig must also reject with *ValidationFailedError and NOT mutate state.
			_, err := svc.PutConfig(ctx, "operator@hugo.test", tc.input)
			var valErr *platformotel.ValidationFailedError
			if !errors.As(err, &valErr) {
				t.Fatalf("expected ValidationFailedError from PutConfig, got %v", err)
			}
			if strings.Contains(err.Error(), secretLiteral) {
				t.Fatalf("secret literal leaked in PutConfig error!")
			}
		})
	}

	// Verify active revision and disk file were NEVER mutated.
	revs, err := store.ConfigRevisions().ListByComponent(ctx, platformadmin.ConfigComponentOtel, 10)
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	if len(revs) != 1 || revs[0].Revision != 1 || revs[0].Status != "active" {
		t.Fatalf("expected only original active revision 1, got %+v", revs)
	}
	diskNow, _ := os.ReadFile(cfgPath)
	if string(diskNow) != baselineYAML {
		t.Fatalf("disk config was mutated by invalid validation/put")
	}
	if strings.Contains(logBuf.String(), secretLiteral) {
		t.Fatalf("secret literal leaked into structured logs!")
	}
}

func TestAC3_CloudGCPDefaultsAndLocalFileParity(t *testing.T) {
	// Validate actual cloud Helm collector config template.
	cloudPath := filepath.Join("..", "..", "..", "deploy", "helm", "hugo", "otel", "collector.cloud.yaml")
	cloudBytes, err := os.ReadFile(cloudPath)
	if err != nil {
		t.Fatalf("read %s: %v", cloudPath, err)
	}
	cloudRes := platformotel.ValidateConfig(platformotel.ConfigInput{
		ConfigText:   string(cloudBytes),
		ExporterMode: platformotel.ExporterModeGoogleCloud,
	})
	if !cloudRes.OK {
		t.Fatalf("collector.cloud.yaml failed validation: %+v", cloudRes.Errors)
	}
	if cloudRes.ExporterMode != platformotel.ExporterModeGoogleCloud {
		t.Fatalf("expected cloud exporter_mode=googlecloud, got %q", cloudRes.ExporterMode)
	}
	if cloudRes.ProjectID != "hugo-517401" {
		t.Fatalf("expected default GCP project hugo-517401, got %q", cloudRes.ProjectID)
	}

	// Validate actual local Compose offline file-exporter collector config.
	localPath := filepath.Join("..", "..", "..", "deploy", "compose", "otel", "collector.yaml")
	localBytes, err := os.ReadFile(localPath)
	if err != nil {
		t.Fatalf("read %s: %v", localPath, err)
	}
	localRes := platformotel.ValidateConfig(platformotel.ConfigInput{
		ConfigText:   string(localBytes),
		ExporterMode: platformotel.ExporterModeFile,
	})
	if !localRes.OK {
		t.Fatalf("compose collector.yaml failed validation: %+v", localRes.Errors)
	}
	if localRes.ExporterMode != platformotel.ExporterModeFile {
		t.Fatalf("expected local exporter_mode=file, got %q", localRes.ExporterMode)
	}
}

func TestAC4_HealthzFailClosedAndConcurrentRaceSafety(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	cfgPath := filepath.Join(t.TempDir(), "collector.yaml")

	var healthStatus atomic.Int32
	healthStatus.Store(http.StatusOK)
	var healthBody atomic.Value
	healthBody.Store(`{"service":"hugo-otel-collector","status":"ok"}`)
	healthSrv := newHealthzServer(t, &healthStatus, &healthBody)

	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		HealthzURL:          healthSrv.URL + "/healthz",
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc:       func(_ context.Context, _ string) error { return nil },
		RestartFunc:         func(_ context.Context, _ string) error { return nil },
	})

	// 1) Wrong service name on /healthz must fail closed.
	healthBody.Store(`{"service":"not-otel","status":"ok"}`)
	if _, err := svc.Restart(ctx, "operator@hugo.test", "check wrong service"); err == nil {
		t.Fatalf("expected Restart to fail closed when /healthz service mismatches")
	}

	// 2) Status "down" even with HTTP 200 must fail closed.
	healthBody.Store(`{"service":"hugo-otel-collector","status":"down"}`)
	st, err := svc.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.Health == "ok" {
		t.Fatalf("expected health != ok when /healthz reports down")
	}

	// 3) Healthy again -> concurrent operations pass cleanly under -race.
	healthBody.Store(`{"service":"hugo-otel-collector","status":"ok"}`)
	validYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = svc.Validate(ctx, platformotel.ConfigInput{ConfigText: validYAML})
			_, _ = svc.GetConfig(ctx)
			_, _ = svc.GetStatus(ctx)
			if idx%2 == 0 {
				_, _ = svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
					ConfigText: validYAML,
					Reason:     "concurrent put",
				})
			} else {
				_, _ = svc.Reload(ctx, "operator@hugo.test", "concurrent reload")
			}
		}(i)
	}
	wg.Wait()
}
