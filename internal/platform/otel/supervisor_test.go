package otel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudaudit "github.com/hugo-ai/hugo/internal/cloud/api/audit"
	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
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
		ReloadMode:          platformotel.ReloadModeSighupThenRestart,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  500 * time.Millisecond,
		HealthProbeInterval: 10 * time.Millisecond,
		HealthProbeAttempts: 3,
		HealthCheckFunc: func(_ context.Context) error {
			b, err := os.ReadFile(cfgPath)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "# causes unhealthy collector") {
				return errors.New("collector unhealthy for broken runtime config")
			}
			if healthStatus.Load() != http.StatusOK {
				return errors.New("collector healthz returned 503")
			}
			return nil
		},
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
	_ = healthSrv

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
	// HealthCheckFunc fails iff cfgPath contains "# causes unhealthy collector", so restoring
	// fallbackYAML recovers collector health deterministically and marks RolledBack=true.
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

	_, err = svc.Reload(ctx, "operator@hugo.test", "reload unhealthy")
	var unhealthyErr *platformotel.CollectorUnhealthyError
	if !errors.As(err, &unhealthyErr) {
		t.Fatalf("expected CollectorUnhealthyError on unhealthy /healthz, got %v", err)
	}
	if !unhealthyErr.RolledBack {
		t.Fatalf("expected RolledBack=true after unhealthy /healthz recovery, got %+v", unhealthyErr)
	}
	// Disk must be rolled back to prior known-good fallbackYAML!
	rolledBackDisk, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read rolled back config: %v", err)
	}
	if string(rolledBackDisk) != fallbackYAML {
		t.Fatalf("expected disk config rolled back to prior known-good config")
	}
	// Status must preserve active_revision at priorActiveBeforeFailure, record rolled_back, and report recovered health.
	postFailStatus, err := svc.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus after failure: %v", err)
	}
	if postFailStatus.ActiveRevision != priorActiveBeforeFailure {
		t.Fatalf("expected active_revision preserved at %q, got %q", priorActiveBeforeFailure, postFailStatus.ActiveRevision)
	}
	if !postFailStatus.RolledBack || postFailStatus.LastActionOutcome != "rolled_back" || postFailStatus.Health != "ok" {
		t.Fatalf("expected recovered health=ok + rolled_back status, got %+v", postFailStatus)
	}

	// 4) Explicit Restart succeeds when /healthz is healthy.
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

func TestAC4_ReloadRollbackFailsClosedWhenRecoveryStaysUnhealthy(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	baselineYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if err := os.WriteFile(cfgPath, []byte(baselineYAML), 0o640); err != nil {
		t.Fatalf("write baseline: %v", err)
	}

	// Health check stays unhealthy even after rollback restores baselineYAML.
	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupThenRestart,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc:       func(_ context.Context, _ string) error { return nil },
		RestartFunc:         func(_ context.Context, _ string) error { return nil },
		HealthCheckFunc:     func(_ context.Context) error { return errors.New("collector dead") },
	})

	brokenYAML := baselineYAML + "# broken\n"
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   brokenYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	}); err != nil {
		t.Fatalf("PutConfig: %v", err)
	}

	_, err := svc.Reload(ctx, "operator@hugo.test", "reload while dead")
	var unhealthy *platformotel.CollectorUnhealthyError
	if !errors.As(err, &unhealthy) {
		t.Fatalf("expected CollectorUnhealthyError, got %v", err)
	}
	if unhealthy.RolledBack {
		t.Fatalf("expected RolledBack=false when recovery stays unhealthy, got %+v", unhealthy)
	}
	diskNow, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read disk: %v", err)
	}
	if string(diskNow) != baselineYAML {
		t.Fatalf("expected disk restored to baselineYAML even when recovery failed")
	}

	revs, err := store.ConfigRevisions().ListByComponent(ctx, platformadmin.ConfigComponentOtel, 10)
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	if len(revs) == 0 || revs[0].Status != "failed" {
		t.Fatalf("expected latest revision status=failed, got %+v", revs)
	}
	st, err := svc.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.RolledBack || st.LastActionOutcome != "failed" || st.Health == "ok" {
		t.Fatalf("expected unhealthy failed status with RolledBack=false, got %+v", st)
	}
}

func TestAC4_ReloadWithoutPriorConfigRemovesWrittenFile(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	// Start with NO file at cfgPath. Health check fails iff cfgPath exists.
	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupThenRestart,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc:       func(_ context.Context, _ string) error { return nil },
		RestartFunc:         func(_ context.Context, _ string) error { return nil },
		HealthCheckFunc: func(_ context.Context) error {
			if _, err := os.Stat(cfgPath); err == nil {
				return errors.New("newly written config unhealthy")
			}
			return nil
		},
	})

	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   platformotel.DefaultCloudConfigYAML("hugo-517401") + "# first write\n",
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	}); err != nil {
		t.Fatalf("PutConfig: %v", err)
	}

	_, err := svc.Reload(ctx, "operator@hugo.test", "reload without prior file")
	var unhealthy *platformotel.CollectorUnhealthyError
	if !errors.As(err, &unhealthy) {
		t.Fatalf("expected CollectorUnhealthyError, got %v", err)
	}
	if !unhealthy.RolledBack {
		t.Fatalf("expected RolledBack=true after removing newly created file & recovering, got %+v", unhealthy)
	}
	if _, statErr := os.Stat(cfgPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected newly written cfgPath to be removed on rollback, statErr=%v", statErr)
	}
}

func TestAC4_ReloadFinishesRollbackAfterCallerCancel(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	baselineYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if err := os.WriteFile(cfgPath, []byte(baselineYAML), 0o640); err != nil {
		t.Fatalf("write baseline: %v", err)
	}

	callCtx, cancel := context.WithCancel(ctx)
	var canceledOnce atomic.Bool

	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		MutationTimeout:     3 * time.Second,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc: func(_ context.Context, _ string) error {
			if canceledOnce.CompareAndSwap(false, true) {
				cancel()
			}
			return nil
		},
		RestartFunc: func(_ context.Context, _ string) error { return nil },
		HealthCheckFunc: func(_ context.Context) error {
			b, err := os.ReadFile(cfgPath)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "# trigger rollback after cancel") {
				return errors.New("unhealthy candidate")
			}
			return nil
		},
	})

	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   baselineYAML + "# trigger rollback after cancel\n",
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	}); err != nil {
		t.Fatalf("PutConfig: %v", err)
	}

	_, err := svc.Reload(callCtx, "operator@hugo.test", "caller cancels mid-reload")
	var unhealthy *platformotel.CollectorUnhealthyError
	if !errors.As(err, &unhealthy) {
		t.Fatalf("expected CollectorUnhealthyError, got %v", err)
	}
	if !unhealthy.RolledBack {
		t.Fatalf("expected rollback to finish despite caller cancel, got %+v", unhealthy)
	}
	diskNow, _ := os.ReadFile(cfgPath)
	if string(diskNow) != baselineYAML {
		t.Fatalf("disk was not restored to baselineYAML after caller cancel")
	}

	revs, err := store.ConfigRevisions().ListByComponent(ctx, platformadmin.ConfigComponentOtel, 10)
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	if len(revs) == 0 || revs[0].Status != "rolled_back" {
		t.Fatalf("expected persisted rolled_back revision despite caller cancel, got %+v", revs)
	}
	audits, err := store.Audit().List(ctx, 20)
	if err != nil {
		t.Fatalf("list audits: %v", err)
	}
	foundRB := false
	for _, a := range audits {
		if a.Action == "platform.otel.reload.rolled_back" {
			foundRB = true
			break
		}
	}
	if !foundRB {
		t.Fatalf("expected persisted platform.otel.reload.rolled_back audit despite caller cancel")
	}
}

func TestAC4_PutConfigDuringReloadIsAppliedNext(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	baseYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	rev1YAML := baseYAML + "# rev1\n"
	rev2YAML := baseYAML + "# rev2-concurrent-put\n"

	reloadEntered := make(chan struct{})
	releaseReload := make(chan struct{})
	var firstReload atomic.Bool

	svc1 := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc: func(_ context.Context, _ string) error {
			if firstReload.CompareAndSwap(false, true) {
				close(reloadEntered)
				<-releaseReload
			}
			return nil
		},
		HealthCheckFunc: func(_ context.Context) error { return nil },
	})
	// Second Service instance on the same store simulates a second replica (cross-process).
	svc2 := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HotReloadFunc:       func(_ context.Context, _ string) error { return nil },
		HealthCheckFunc:     func(_ context.Context) error { return nil },
	})

	if _, err := svc1.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   rev1YAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	}); err != nil {
		t.Fatalf("PutConfig rev1: %v", err)
	}

	// Start Reload of rev1 on svc1; while it is in flight, put rev2 via svc2 (cross-process)
	// and also verify in-process PutConfig serializes cleanly behind opMu.
	reloadErrCh := make(chan error, 1)
	go func() {
		_, err := svc1.Reload(ctx, "operator@hugo.test", "apply rev1")
		reloadErrCh <- err
	}()

	<-reloadEntered
	put2, err := svc2.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   rev2YAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	})
	if err != nil {
		t.Fatalf("cross-process PutConfig rev2 during reload: %v", err)
	}
	close(releaseReload)

	if err := <-reloadErrCh; err != nil {
		t.Fatalf("Reload rev1 failed: %v", err)
	}

	// rev2 (validated while rev1 was applying) MUST still be pending because rev1's active row
	// recorded processed_through=rev1 (< rev2)!
	cfgSnap, err := svc1.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig after concurrent put: %v", err)
	}
	if cfgSnap.Digest != put2.Digest {
		t.Fatalf("expected GetConfig to return pending rev2 (digest %s), got %s (%s)", put2.Digest, cfgSnap.Digest, cfgSnap.Revision)
	}

	st2, err := svc1.Reload(ctx, "operator@hugo.test", "apply rev2")
	if err != nil {
		t.Fatalf("Reload rev2 failed: %v", err)
	}
	if st2.ConfigDigest != put2.Digest {
		t.Fatalf("expected second Reload to apply rev2 digest %s, got %s", put2.Digest, st2.ConfigDigest)
	}
	diskNow, _ := os.ReadFile(cfgPath)
	if string(diskNow) != rev2YAML {
		t.Fatalf("expected disk to hold rev2YAML after second reload")
	}
}

func TestAC4_ActiveRevisionSurvivesHistoryLimit(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	activeYAML := platformotel.DefaultCloudConfigYAML("hugo-517401") + "# active-rev-2\n"
	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc:       func(_ context.Context, _ string) error { return nil },
		HealthCheckFunc:     func(_ context.Context) error { return nil },
	})

	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   activeYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	}); err != nil {
		t.Fatalf("PutConfig active: %v", err)
	}
	activeSt, err := svc.Reload(ctx, "operator@hugo.test", "activate rev2")
	if err != nil {
		t.Fatalf("Reload active: %v", err)
	}

	// Append 35 validated/rolled_back/failed rows so the active row falls past defaultHistoryLimit (20).
	for i := 0; i < 35; i++ {
		status := "validated"
		if i%3 == 1 {
			status = "rolled_back"
		} else if i%3 == 2 {
			status = "failed"
		}
		if _, err := store.ConfigRevisions().AppendNext(ctx, platformadmin.PlatformConfigRevision{
			Component:  platformadmin.ConfigComponentOtel,
			Digest:     platformotel.ConfigDigest(fmt.Sprintf("dummy-%d", i)),
			StorageRef: cfgPath,
			Summary:    fmt.Sprintf("history churn %d", i),
			Status:     status,
			Metadata: platformadmin.JSONMap{
				"config_text":       activeYAML,
				"exporter_mode":     platformotel.ExporterModeGoogleCloud,
				"project_id":        "hugo-517401",
				"processed_through": "9999",
			},
			CreatedBy: "operator@hugo.test",
		}); err != nil {
			t.Fatalf("append churn row %d: %v", i, err)
		}
	}

	st, err := svc.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.ActiveRevision != activeSt.ActiveRevision || st.RevisionNumber != activeSt.RevisionNumber {
		t.Fatalf("expected GetStatus to preserve active %s (%d) past history limit, got %s (%d)",
			activeSt.ActiveRevision, activeSt.RevisionNumber, st.ActiveRevision, st.RevisionNumber)
	}
	cfg, err := svc.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if cfg.Revision != activeSt.ActiveRevision || cfg.Digest != activeSt.ConfigDigest {
		t.Fatalf("expected GetConfig to return active %s past history limit, got %s", activeSt.ActiveRevision, cfg.Revision)
	}
}

func TestAC4_MirrorFailureBlocksEveryMutation(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	baselineYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if err := os.WriteFile(cfgPath, []byte(baselineYAML), 0o640); err != nil {
		t.Fatalf("write baseline: %v", err)
	}

	var (
		mirrorFail  atomic.Bool
		reloadCalls atomic.Int32
		restartCnt  atomic.Int32
	)
	mirrorFail.Store(true)

	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HotReloadFunc: func(_ context.Context, _ string) error {
			reloadCalls.Add(1)
			return nil
		},
		RestartFunc: func(_ context.Context, _ string) error {
			restartCnt.Add(1)
			return nil
		},
		HealthCheckFunc: func(_ context.Context) error { return nil },
		MirrorAudit: func(_ context.Context, _ platformadmin.PlatformAdminAudit) error {
			if mirrorFail.Load() {
				return errors.New("audit mirror down")
			}
			return nil
		},
	})

	// 1) PutConfig must fail and roll back both audit and config_revisions rows.
	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   baselineYAML + "# blocked by mirror\n",
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	}); err == nil {
		t.Fatalf("expected PutConfig to fail when mirror returns error")
	}
	revs, _ := store.ConfigRevisions().ListByComponent(ctx, platformadmin.ConfigComponentOtel, 10)
	if len(revs) != 0 {
		t.Fatalf("expected zero config revisions after mirror failure rollback, got %d", len(revs))
	}
	auds, _ := store.Audit().List(ctx, 10)
	if len(auds) != 0 {
		t.Fatalf("expected zero platform audit rows after mirror failure rollback, got %d", len(auds))
	}

	// 2) Reload must fail before touching disk or signalling collector.
	if _, err := svc.Reload(ctx, "operator@hugo.test", "blocked reload"); err == nil {
		t.Fatalf("expected Reload to fail when mirror returns error")
	}
	if reloadCalls.Load() != 0 {
		t.Fatalf("collector hot reload must not be called when audit mirror fails")
	}

	// 3) Restart must fail before signalling collector.
	if _, err := svc.Restart(ctx, "operator@hugo.test", "blocked restart"); err == nil {
		t.Fatalf("expected Restart to fail when mirror returns error")
	}
	if restartCnt.Load() != 0 {
		t.Fatalf("collector restart must not be called when audit mirror fails")
	}
}

func TestAC4_FailedReloadIsMirroredWithErrorOutcome(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	baselineYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")
	if err := os.WriteFile(cfgPath, []byte(baselineYAML), 0o640); err != nil {
		t.Fatalf("write baseline: %v", err)
	}

	var (
		mu       sync.Mutex
		mirrored []platformadmin.PlatformAdminAudit
	)
	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc:       func(_ context.Context, _ string) error { return nil },
		RestartFunc:         func(_ context.Context, _ string) error { return nil },
		HealthCheckFunc: func(_ context.Context) error {
			b, err := os.ReadFile(cfgPath)
			if err != nil {
				return err
			}
			if strings.Contains(string(b), "# force fail") {
				return errors.New("bad config")
			}
			return nil
		},
		MirrorAudit: func(_ context.Context, ev platformadmin.PlatformAdminAudit) error {
			mu.Lock()
			mirrored = append(mirrored, ev)
			mu.Unlock()
			return nil
		},
	})

	if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   baselineYAML + "# force fail\n",
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
	}); err != nil {
		t.Fatalf("PutConfig: %v", err)
	}
	_, err := svc.Reload(ctx, "operator@hugo.test", "trigger failure mirror")
	if err == nil {
		t.Fatalf("expected Reload to fail")
	}

	mu.Lock()
	defer mu.Unlock()
	foundFail := false
	for _, ev := range mirrored {
		if ev.Action == "platform.otel.reload.rolled_back" {
			foundFail = true
			if ev.Outcome != "error" {
				t.Fatalf("expected mirrored failure event outcome=error, got %q", ev.Outcome)
			}
		}
	}
	if !foundFail {
		t.Fatalf("expected mirrored platform.otel.reload.rolled_back audit event, got %+v", mirrored)
	}
}

func TestAC2_SecretReferencesRejectPlaintextFallbacks(t *testing.T) {
	ctx := context.Background()
	svc := platformotel.NewService(platformotel.Config{
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
	})
	base := platformotel.DefaultCloudConfigYAML("hugo-517401")

	snippets := []struct {
		name string
		yaml string
	}{
		{
			name: "env_prefix_default_fallback",
			yaml: strings.Replace(base, "exporters:\n",
				"exporters:\n  otlphttp/test:\n    endpoint: https://example.com\n    headers:\n      api_key: ${env:API_TOKEN:-supersecretfallback}\n", 1),
		},
		{
			name: "plain_env_default_fallback",
			yaml: strings.Replace(base, "exporters:\n",
				"exporters:\n  otlphttp/test:\n    endpoint: https://example.com\n    headers:\n      api_key: ${API_KEY:-fallbacksecret}\n", 1),
		},
		{
			name: "bearer_with_trailing_literal",
			yaml: strings.Replace(base, "exporters:\n",
				"exporters:\n  otlphttp/test:\n    endpoint: https://example.com\n    headers:\n      authorization: Bearer ${TOKEN} extraliteral\n", 1),
		},
		{
			name: "non_string_integer_password",
			yaml: strings.Replace(base, "exporters:\n",
				"exporters:\n  otlphttp/test:\n    endpoint: https://example.com\n    password: 12345678\n", 1),
		},
		{
			name: "non_string_bool_api_key",
			yaml: strings.Replace(base, "exporters:\n",
				"exporters:\n  otlphttp/test:\n    endpoint: https://example.com\n    api_key: true\n", 1),
		},
	}

	for _, tc := range snippets {
		t.Run(tc.name, func(t *testing.T) {
			if tc.yaml == base {
				t.Fatalf("test fixture did not mutate baseline YAML")
			}
			res := svc.Validate(ctx, platformotel.ConfigInput{ConfigText: tc.yaml})
			if res.OK {
				t.Fatalf("expected %s to fail secret validation, got OK", tc.name)
			}
			found := false
			for _, e := range res.Errors {
				if e.Code == "embedded_secret_forbidden" {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("expected embedded_secret_forbidden error for %s, got %+v", tc.name, res.Errors)
			}
		})
	}
}

func TestAC2_PutConfigRejectsSecretsInSummaryAndReason(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	var logBuf bytes.Buffer
	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		Logger:              slog.New(slog.NewJSONHandler(&logBuf, nil)),
	})

	secretTok := "ghp_1234567890abcdefghijklmnopqrstuvwx99"
	validYAML := platformotel.DefaultCloudConfigYAML("hugo-517401")

	for _, tc := range []struct {
		name    string
		summary string
		reason  string
		path    string
		pointer string
	}{
		{name: "secret_in_summary", summary: "deploy with " + secretTok, path: "summary", pointer: "/summary"},
		{name: "secret_in_reason", reason: "rotated " + secretTok, path: "reason", pointer: "/reason"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := svc.Validate(ctx, platformotel.ConfigInput{
				ConfigText: validYAML,
				Summary:    tc.summary,
				Reason:     tc.reason,
			})
			if res.OK {
				t.Fatalf("expected Validate to reject %s", tc.name)
			}
			if len(res.Errors) == 0 || res.Errors[0].Code != "embedded_secret_forbidden" || res.Errors[0].Path != tc.path {
				t.Fatalf("expected embedded_secret_forbidden on %q, got %+v", tc.path, res.Errors)
			}
			_, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
				ConfigText: validYAML,
				Summary:    tc.summary,
				Reason:     tc.reason,
			})
			var valErr *platformotel.ValidationFailedError
			if !errors.As(err, &valErr) {
				t.Fatalf("expected ValidationFailedError, got %v", err)
			}
			if valErr.PrimaryPointer() != tc.pointer {
				t.Fatalf("PrimaryPointer = %q, want %q", valErr.PrimaryPointer(), tc.pointer)
			}
			if strings.Contains(err.Error(), secretTok) || strings.Contains(logBuf.String(), secretTok) {
				t.Fatalf("secret leaked in error or logs")
			}
		})
	}
}

func TestAC2_ValidateAndPutResolveProjectIdentically(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	svc := platformotel.NewService(platformotel.Config{
		Store:               store,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
	})

	// 1) Invalid literal project in YAML must fail BOTH Validate and PutConfig even when explicit ProjectID is valid!
	invalidProjYAML := strings.Replace(platformotel.DefaultCloudConfigYAML("hugo-517401"),
		"project: hugo-517401", "project: INVALID_UPPER_PROJECT", 1)
	for _, explicit := range []string{"", "hugo-517401"} {
		res := svc.Validate(ctx, platformotel.ConfigInput{ConfigText: invalidProjYAML, ProjectID: explicit})
		if res.OK {
			t.Fatalf("Validate accepted invalid exporter project (explicit=%q)", explicit)
		}
		if _, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{ConfigText: invalidProjYAML, ProjectID: explicit}); err == nil {
			t.Fatalf("PutConfig accepted invalid exporter project (explicit=%q)", explicit)
		}
	}

	// 2) Invalid fallback in ${env:OTEL_GCP_PROJECT_ID:-Bad!Proj} must also fail.
	badFallbackYAML := strings.Replace(platformotel.DefaultCloudConfigYAML("hugo-517401"),
		"project: hugo-517401", "project: ${env:OTEL_GCP_PROJECT_ID:-Bad!Proj}", 1)
	if res := svc.Validate(ctx, platformotel.ConfigInput{ConfigText: badFallbackYAML}); res.OK {
		t.Fatalf("Validate accepted invalid env fallback project")
	}

	// 3) Valid YAML with no explicit ProjectID resolves identically in Validate and PutConfig.
	customYAML := platformotel.DefaultCloudConfigYAML("hugo-custom-99")
	vRes := svc.Validate(ctx, platformotel.ConfigInput{ConfigText: customYAML})
	if !vRes.OK || vRes.ProjectID != "hugo-custom-99" {
		t.Fatalf("Validate got OK=%v ProjectID=%q, want hugo-custom-99", vRes.OK, vRes.ProjectID)
	}
	pRes, err := svc.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{ConfigText: customYAML})
	if err != nil {
		t.Fatalf("PutConfig failed: %v", err)
	}
	if pRes.ProjectID != vRes.ProjectID {
		t.Fatalf("PutConfig ProjectID=%q != Validate ProjectID=%q", pRes.ProjectID, vRes.ProjectID)
	}
}

func TestAC4_HugodAppliersRejectWithoutAuditStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")
	t.Setenv("OTEL_RUNTIME_CONFIG_PATH", cfgPath)
	t.Setenv("OTEL_PID_FILE", "")
	t.Setenv("OTEL_HEALTHZ_URL", "")

	appliers := fakes.NewMemoryAppliers()
	app := &botapp.App{
		Appliers: appliers,
		Clock:    ports.RealClock{},
	}
	if err := platformotel.WireHugod(app); err != nil {
		t.Fatalf("WireHugod: %v", err)
	}

	for _, cmdType := range []string{platformotel.CommandReloadOtel, platformotel.CommandRestartOtel} {
		res, err := appliers.Apply(ctx, ports.Command{
			AccountID: "acct_acme",
			DeviceID:  "dev_01",
			CSeq:      1,
			Type:      cmdType,
			Payload:   []byte(`{"reason":"test no audit"}`),
		})
		if err != nil {
			t.Fatalf("%s returned unexpected error %v", cmdType, err)
		}
		if !res.Rejected || res.Reason != "platform_otel_audit_unavailable" {
			t.Fatalf("%s = %+v, want Rejected=true Reason=platform_otel_audit_unavailable", cmdType, res)
		}
	}
	if _, err := os.Stat(cfgPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("config file must not be written when audit sink is unavailable, statErr=%v", err)
	}
}

type failingBotAuditRepo struct {
	ports.AuditEventRepo[botapp.AuditEventRecord]
	failPut error
}

func (r *failingBotAuditRepo) Put(ctx context.Context, item botapp.AuditEventRecord) error {
	if r.failPut != nil {
		return r.failPut
	}
	return r.AuditEventRepo.Put(ctx, item)
}

func TestAC4_HugodAppliersWritePreMutationAuditWhenAuditRepoPresent(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")
	t.Setenv("OTEL_RUNTIME_CONFIG_PATH", cfgPath)
	t.Setenv("OTEL_PID_FILE", "")
	t.Setenv("OTEL_HEALTHZ_URL", "")
	t.Setenv("HUGO_ENV", "local")

	memRepo := fakes.NewMemoryRepo[botapp.AuditEventRecord](func(r botapp.AuditEventRecord) string { return r.ID })
	wrapRepo := &failingBotAuditRepo{AuditEventRepo: memRepo}
	appliers := fakes.NewMemoryAppliers()
	app := &botapp.App{
		Appliers: appliers,
		Clock:    ports.RealClock{},
		Repos: botapp.Repos{
			AuditEvents: wrapRepo,
		},
	}
	if err := platformotel.WireHugod(app); err != nil {
		t.Fatalf("WireHugod: %v", err)
	}

	// 1) Reload command writes a hash-chained pre-mutation AuditEventRecord propagating command metadata.
	res, err := appliers.Apply(ctx, ports.Command{
		AccountID: "acct_acme",
		DeviceID:  "dev_01",
		CSeq:      7,
		Type:      platformotel.CommandReloadOtel,
		Payload:   []byte(`{"reason":"rotate collector"}`),
	})
	if err != nil || res.Rejected {
		t.Fatalf("reload command failed: res=%+v err=%v", res, err)
	}
	if _, statErr := os.Stat(cfgPath); statErr != nil {
		t.Fatalf("expected collector config written after pre-mutation audit: %v", statErr)
	}

	// 2) Restart command chains HashPrev to the previous AuditEventRecord.Hash.
	res2, err := appliers.Apply(ctx, ports.Command{
		AccountID: "acct_acme",
		DeviceID:  "dev_01",
		CSeq:      8,
		Type:      platformotel.CommandRestartOtel,
		Payload:   []byte(`{"reason":"scheduled restart"}`),
	})
	if err != nil || res2.Rejected {
		t.Fatalf("restart command failed: res=%+v err=%v", res2, err)
	}

	acctCtx := ports.WithAccount(ctx, "acct_acme")
	page, err := memRepo.List(acctCtx, ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("list hugod audit events: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("expected 2 hash-chained hugod audit events, got %d: %+v", len(page.Items), page.Items)
	}
	first, second := page.Items[0], page.Items[1]
	if first.Actor != "hugod:device:dev_01:cseq:7" || first.Action != "platform.otel.reload" || !strings.Contains(first.Target, "device:dev_01") {
		t.Fatalf("unexpected first audit record: %+v", first)
	}
	if first.HashPrev != approvals.GenesisHash {
		t.Fatalf("first HashPrev = %q, want genesis %q", first.HashPrev, approvals.GenesisHash)
	}
	if second.Actor != "hugod:device:dev_01:cseq:8" || second.Action != "platform.otel.restart" {
		t.Fatalf("unexpected second audit record: %+v", second)
	}
	if second.HashPrev != first.Hash {
		t.Fatalf("second HashPrev = %q, want first.Hash %q", second.HashPrev, first.Hash)
	}

	// 3) If AuditEvents.Put fails, command fails closed and does NOT mutate disk.
	_ = os.Remove(cfgPath)
	wrapRepo.failPut = errors.New("sqlite audit write failed")
	_, err = appliers.Apply(ctx, ports.Command{
		AccountID: "acct_acme",
		DeviceID:  "dev_01",
		CSeq:      9,
		Type:      platformotel.CommandReloadOtel,
		Payload:   []byte(`{"reason":"should fail before disk"}`),
	})
	if err == nil {
		t.Fatalf("expected command error when local AuditEvents.Put fails")
	}
	if _, statErr := os.Stat(cfgPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("config file must not be written when local audit put fails, statErr=%v", statErr)
	}
}

func TestAC4_HugodAuditMirrorMonotonicULIDUnderSameMsAndClockSkew(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")
	t.Setenv("OTEL_RUNTIME_CONFIG_PATH", cfgPath)
	t.Setenv("OTEL_PID_FILE", "")
	t.Setenv("OTEL_HEALTHZ_URL", "")
	t.Setenv("HUGO_ENV", "local")

	baseTime := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	frozenClock := &fixedClock{now: baseTime}
	memRepo := fakes.NewMemoryRepo[botapp.AuditEventRecord](func(r botapp.AuditEventRecord) string { return r.ID })

	// Seed a simulated clock-skew prior audit record whose ULID timestamp is 10 minutes
	// ahead of frozenClock.Now(), forcing every subsequent write to advance monotonically past it.
	acct := "acct_acme"
	acctCtx := ports.WithAccount(ctx, acct)
	skewTime := baseTime.Add(10 * time.Minute)
	skewID, err := approvals.NewULID(skewTime)
	if err != nil {
		t.Fatalf("NewULID skew: %v", err)
	}
	kind := string(ports.ActionKindAccountSetting)
	target := "platform_otel:otel-r0:device:dev_skew"
	skewChainEv := approvals.AuditEvent{
		ID:        skewID,
		AccountID: acct,
		At:        skewTime,
		Actor:     "hugod:device:dev_skew:cseq:0",
		Action:    "platform.otel.reload",
		Kind:      &kind,
		Target:    &target,
		Outcome:   "allow",
		HashPrev:  approvals.GenesisHash,
	}
	skewRec := botapp.AuditEventRecord{
		ID:        skewID,
		AccountID: acct,
		At:        skewTime,
		Actor:     skewChainEv.Actor,
		Action:    skewChainEv.Action,
		Kind:      kind,
		Target:    target,
		Outcome:   skewChainEv.Outcome,
		HashPrev:  approvals.GenesisHash,
		Hash:      approvals.ComputeAuditHash(approvals.GenesisHash, skewChainEv),
	}
	if err := memRepo.Put(acctCtx, skewRec); err != nil {
		t.Fatalf("seed skew record: %v", err)
	}

	appliers := fakes.NewMemoryAppliers()
	app := &botapp.App{
		Appliers: appliers,
		Clock:    frozenClock,
		Repos: botapp.Repos{
			AuditEvents: memRepo,
		},
	}
	if err := platformotel.WireHugod(app); err != nil {
		t.Fatalf("WireHugod: %v", err)
	}

	// Execute 100 rapid back-to-back commands in the EXACT same millisecond under clock skew.
	const totalWrites = 100
	for i := 1; i <= totalWrites; i++ {
		cmdType := platformotel.CommandReloadOtel
		if i%2 == 0 {
			cmdType = platformotel.CommandRestartOtel
		}
		res, applyErr := appliers.Apply(ctx, ports.Command{
			AccountID: acct,
			DeviceID:  "dev_01",
			CSeq:      int64(i),
			Type:      cmdType,
			Payload:   []byte(fmt.Sprintf(`{"reason":"burst-%d"}`, i)),
		})
		if applyErr != nil || res.Rejected {
			t.Fatalf("burst command %d failed: res=%+v err=%v", i, res, applyErr)
		}
	}

	// List all records in lexicographical id ASC order and verify strict monotonicity + full hash chain!
	page, err := memRepo.List(acctCtx, ports.ListOpts{Limit: 200})
	if err != nil {
		t.Fatalf("list audit records: %v", err)
	}
	if len(page.Items) != totalWrites+1 {
		t.Fatalf("got %d audit records, want %d", len(page.Items), totalWrites+1)
	}
	if page.Items[0].ID != skewID {
		t.Fatalf("expected seeded skew record %q first, got %q", skewID, page.Items[0].ID)
	}
	for i := 1; i < len(page.Items); i++ {
		if page.Items[i].ID <= page.Items[i-1].ID {
			t.Fatalf("non-monotonic audit IDs at index %d: %q <= %q", i, page.Items[i].ID, page.Items[i-1].ID)
		}
		if page.Items[i].HashPrev != page.Items[i-1].Hash {
			t.Fatalf("broken hash_prev at index %d: got %q, want %q", i, page.Items[i].HashPrev, page.Items[i-1].Hash)
		}
	}
	if err := cloudaudit.NewSQLiteRepoAdapter(memRepo).Verify(ctx, acct); err != nil {
		t.Fatalf("SQLiteRepoAdapter.Verify failed on monotonic hugod audit chain: %v", err)
	}
}

func TestAC4_BaselineReloadZeroWatermarkPreservesConcurrentPut(t *testing.T) {
	ctx := context.Background()
	store := openTestPlatformStore(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "collector.yaml")

	concurrentYAML := platformotel.DefaultCloudConfigYAML("hugo-517401") + "# concurrent-during-baseline-reload\n"

	reloadEntered := make(chan struct{})
	releaseReload := make(chan struct{})
	var firstReload atomic.Bool

	svc1 := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HealthProbeTimeout:  200 * time.Millisecond,
		HealthProbeInterval: 5 * time.Millisecond,
		HealthProbeAttempts: 2,
		HotReloadFunc: func(_ context.Context, _ string) error {
			if firstReload.CompareAndSwap(false, true) {
				close(reloadEntered)
				<-releaseReload
			}
			return nil
		},
		HealthCheckFunc: func(_ context.Context) error { return nil },
	})
	svc2 := platformotel.NewService(platformotel.Config{
		Store:               store,
		ConfigPath:          cfgPath,
		ReloadMode:          platformotel.ReloadModeSighupOnly,
		DefaultProjectID:    platformotel.DefaultProjectID,
		DefaultExporterMode: platformotel.ExporterModeGoogleCloud,
		HotReloadFunc:       func(_ context.Context, _ string) error { return nil },
		HealthCheckFunc:     func(_ context.Context) error { return nil },
	})

	// Start a baseline reload when ZERO revisions exist in the DB (watermarkOut == 0).
	reloadErrCh := make(chan error, 1)
	go func() {
		_, err := svc1.Reload(ctx, "operator@hugo.test", "baseline reload")
		reloadErrCh <- err
	}()

	<-reloadEntered
	// While baseline reload is in flight, a second replica persists a validated revision (rev 1).
	putSnap, err := svc2.PutConfig(ctx, "operator@hugo.test", platformotel.ConfigInput{
		ConfigText:   concurrentYAML,
		ExporterMode: platformotel.ExporterModeGoogleCloud,
		ProjectID:    "hugo-517401",
		Reason:       "put during baseline reload",
	})
	if err != nil {
		t.Fatalf("concurrent PutConfig during baseline reload: %v", err)
	}
	close(releaseReload)

	// Baseline reload now finishes and writes active revision 2 with processed_through="0".
	if err := <-reloadErrCh; err != nil {
		t.Fatalf("baseline Reload failed: %v", err)
	}

	// Verify rev 2 really carries processed_through="0" and rev 1 is still pending validated.
	revs, err := store.ConfigRevisions().ListByComponent(ctx, platformadmin.ConfigComponentOtel, 10)
	if err != nil {
		t.Fatalf("list revisions: %v", err)
	}
	if len(revs) != 2 || revs[0].Status != "active" || revs[0].Metadata["processed_through"] != "0" {
		t.Fatalf("expected active rev 2 with processed_through=\"0\", got %+v", revs)
	}

	// GetConfig MUST pick up rev 1 (validated) because processed_through="0" < 1!
	cfgSnap, err := svc1.GetConfig(ctx)
	if err != nil {
		t.Fatalf("GetConfig after baseline reload: %v", err)
	}
	if cfgSnap.Digest != putSnap.Digest || cfgSnap.RevisionNumber != putSnap.RevisionNumber {
		t.Fatalf("GetConfig skipped concurrent validated rev %d (digest %s); got rev %d (digest %s)",
			putSnap.RevisionNumber, putSnap.Digest, cfgSnap.RevisionNumber, cfgSnap.Digest)
	}

	// Subsequent Reload MUST apply rev 1 to disk!
	applied, err := svc1.Reload(ctx, "operator@hugo.test", "apply concurrent put")
	if err != nil {
		t.Fatalf("second Reload failed: %v", err)
	}
	if applied.ConfigDigest != putSnap.Digest {
		t.Fatalf("second Reload applied digest %s, want %s", applied.ConfigDigest, putSnap.Digest)
	}
	diskNow, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read disk after second reload: %v", err)
	}
	if string(diskNow) != concurrentYAML {
		t.Fatalf("expected disk to contain concurrentYAML after second reload")
	}
}
