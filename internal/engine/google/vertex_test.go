// Package google tests for CAP-PLAT-BIFROST-VERTEX Gemini backend selection.
package google

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

func TestAC1_GoogleVertexModeUsesADCWithoutStaticAPIKey(t *testing.T) {
	textSSE := readFixture(t, "text_stream.sse")

	var (
		gotPath   string
		gotAPIKey string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAPIKey = r.Header.Get("x-goog-api-key")
		_, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(textSSE)
	}))
	defer srv.Close()

	var verifiedProject, verifiedRegion string
	drv, err := New(context.Background(), Config{
		BackendMode:     BackendModeVertex,
		VertexProjectID: DefaultVertexProjectID,
		VertexRegion:    DefaultVertexRegion,
		BaseURL:         srv.URL + "/",
		VertexVerifier: func(_ context.Context, projectID, region string) error {
			verifiedProject = projectID
			verifiedRegion = region
			return nil
		},
		// Explicitly empty APIKey: google_vertex uses ADC and requires zero static API key!
		APIKey: "",
	})
	if err != nil {
		t.Fatalf("New(google_vertex) without static API key failed: %v", err)
	}
	if drv.BackendMode() != BackendModeVertex {
		t.Fatalf("BackendMode = %q, want %q", drv.BackendMode(), BackendModeVertex)
	}
	if drv.VertexProjectID() != DefaultVertexProjectID || drv.VertexRegion() != DefaultVertexRegion {
		t.Fatalf("Vertex target = %s/%s, want %s/%s", drv.VertexProjectID(), drv.VertexRegion(), DefaultVertexProjectID, DefaultVertexRegion)
	}
	if verifiedProject != DefaultVertexProjectID || verifiedRegion != DefaultVertexRegion {
		t.Fatalf("VertexVerifier called with %s/%s, want %s/%s", verifiedProject, verifiedRegion, DefaultVertexProjectID, DefaultVertexRegion)
	}

	out := make(chan ports.Delta, 32)
	msg, err := drv.Stream(context.Background(), ports.TurnRequest{
		Model:    "gemini-2.5-pro",
		Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
	}, out)
	if err != nil {
		t.Fatalf("Stream(google_vertex) failed: %v", err)
	}
	if msg == nil || len(msg.Blocks) == 0 {
		t.Fatalf("expected non-empty assistant message from vertex stream")
	}
	if gotAPIKey != "" {
		t.Fatalf("google_vertex sent static x-goog-api-key header %q; want empty (ADC mode)", gotAPIKey)
	}
	if !strings.Contains(gotPath, "/projects/"+DefaultVertexProjectID+"/locations/"+DefaultVertexRegion+"/") {
		t.Fatalf("Vertex request path %q does not target projects/%s/locations/%s", gotPath, DefaultVertexProjectID, DefaultVertexRegion)
	}

	// Startup fails closed if Vertex AI enablement/IAM check fails.
	_, err = New(context.Background(), Config{
		BackendMode:     BackendModeVertex,
		VertexProjectID: DefaultVertexProjectID,
		VertexRegion:    DefaultVertexRegion,
		BaseURL:         srv.URL + "/",
		VertexVerifier: func(_ context.Context, _, _ string) error {
			return errors.New("aiplatform.googleapis.com disabled")
		},
	})
	if !errors.Is(err, engine.ErrAuth) {
		t.Fatalf("New(google_vertex with failing verifier) err = %v, want engine.ErrAuth", err)
	}
}

func TestAC2_GoogleAIStudioModeRequiresSecretRefAndHugodWireSelectsExplicitBackend(t *testing.T) {
	t.Setenv(BackendModeEnvVar, BackendModeVertex)
	t.Setenv(GeminiAPIKeyEnvVar, "")

	// 1. hugod Wire in google_vertex mode succeeds with zero GEMINI_API_KEY.
	hugodApp, err := app.New(context.Background(), app.Config{
		SkipSQLite:       true,
		DisableTelemetry: true,
		Env:              "local",
		InstallToken:     "test-install-token",
		Registrars:       []func(*app.App) error{Wire},
	})
	if err != nil {
		t.Fatalf("hugod app.New with google.Wire (google_vertex) failed: %v", err)
	}
	defer func() { _ = hugodApp.Close(context.Background()) }()

	reg := RegistryFromApp(hugodApp)
	if reg == nil {
		t.Fatalf("RegistryFromApp returned nil")
	}
	gotDrv, err := reg.For(registry.ModelRef{Engine: DriverID})
	if err != nil {
		t.Fatalf("google driver should be available in google_vertex mode without GEMINI_API_KEY: %v", err)
	}
	gDrv, ok := gotDrv.(*Driver)
	if !ok || gDrv.BackendMode() != BackendModeVertex {
		t.Fatalf("expected *google.Driver in google_vertex mode, got %T (%v)", gotDrv, gDrv)
	}

	// 2. Explicit google_ai_studio mode without GEMINI_API_KEY fails auth / marks engine unavailable (ReasonNoKey).
	t.Setenv(BackendModeEnvVar, BackendModeAIStudio)
	aiStudioCfg := DefaultEngineConfig(map[string]string{"google_backend_mode": BackendModeAIStudio})
	if aiStudioCfg.SecretRefs["api_key"] != DefaultAPIKeyRef {
		t.Fatalf("google_ai_studio SecretRefs[api_key] = %q, want %q", aiStudioCfg.SecretRefs["api_key"], DefaultAPIKeyRef)
	}

	reg2 := registry.New()
	if err := Register(reg2); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := reg2.LoadConfigs(context.Background(), []registry.EngineConfig{aiStudioCfg}); err != nil {
		t.Fatalf("LoadConfigs(google_ai_studio): %v", err)
	}
	if _, err := reg2.For(registry.ModelRef{Engine: DriverID}); err == nil {
		t.Fatalf("expected google_ai_studio without GEMINI_API_KEY to be unavailable")
	}
}

func TestR1_10_VertexDescribeHasNoRequiredAPIKey(t *testing.T) {
	t.Setenv(BackendModeEnvVar, BackendModeVertex)
	t.Setenv(GeminiAPIKeyEnvVar, "")

	reg := registry.New()
	if err := Register(reg, WithFactoryModels([]ports.ModelInfo{{ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro"}})); err != nil {
		t.Fatalf("Register: %v", err)
	}
	cfg := DefaultEngineConfig(map[string]string{
		"google_backend_mode": BackendModeVertex,
		"base_url":            "http://127.0.0.1:19999/fake/vertex/",
	})
	if err := reg.LoadConfigs(context.Background(), []registry.EngineConfig{cfg}); err != nil {
		t.Fatalf("LoadConfigs(google_vertex): %v", err)
	}

	drv, err := reg.For(registry.ModelRef{Engine: DriverID})
	if err != nil {
		t.Fatalf("For(google): %v", err)
	}
	desc := drv.Describe()
	for _, f := range desc.AuthFields {
		if f.Name == "api_key" || f.Required {
			t.Fatalf("google_vertex Describe() exposed forbidden/required auth field: %+v", f)
		}
	}

	cat, err := reg.Models(context.Background(), DriverID)
	if err != nil {
		t.Fatalf("Models(google): %v", err)
	}
	if cat.Status != registry.StatusAvailable {
		t.Fatalf("Models(google) status = %q (reason=%q), want available", cat.Status, cat.Reason)
	}
	_, model, err := reg.LookupModel(context.Background(), registry.ModelRef{Engine: DriverID, Model: "gemini-2.5-pro"})
	if err != nil {
		t.Fatalf("LookupModel(google/gemini-2.5-pro): %v", err)
	}
	if model.ID != "gemini-2.5-pro" {
		t.Fatalf("LookupModel got %q, want gemini-2.5-pro", model.ID)
	}
}

func TestR1_11_MissingADCMarksUnavailableNotFatal(t *testing.T) {
	t.Setenv("HUGO_ENV", "ci")
	t.Setenv(BackendModeEnvVar, BackendModeVertex)
	t.Setenv("VERTEX_BASE_URL", "")
	t.Setenv("HUGO_FAKES_URL", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", t.TempDir()+"/missing-adc.json")
	t.Setenv("HOME", t.TempDir())

	hugodApp, err := app.New(context.Background(), app.Config{
		SkipSQLite:       true,
		DisableTelemetry: true,
		Env:              "ci",
		InstallToken:     "test-install-token",
		Registrars:       []func(*app.App) error{Wire},
	})
	if err != nil {
		t.Fatalf("hugod app.New with google.Wire (missing ADC in ci) must not abort startup: %v", err)
	}
	defer func() { _ = hugodApp.Close(context.Background()) }()

	reg := RegistryFromApp(hugodApp)
	if reg == nil {
		t.Fatalf("RegistryFromApp returned nil")
	}
	cat, err := reg.Models(context.Background(), DriverID)
	if err != nil {
		t.Fatalf("Models(google): %v", err)
	}
	if cat.Status != registry.StatusUnavailable || cat.Reason != registry.ReasonAuthFailed {
		t.Fatalf("missing ADC status/reason = (%q, %q), want (%q, %q)", cat.Status, cat.Reason, registry.StatusUnavailable, registry.ReasonAuthFailed)
	}
}

func TestR1_12_InvalidBackendModeFailsClosedAuthFailed(t *testing.T) {
	t.Setenv(BackendModeEnvVar, "google_ai_studo")
	t.Setenv(GeminiAPIKeyEnvVar, "")

	cfg := DefaultEngineConfig(nil)
	if got := cfg.Settings["google_backend_mode"]; got != "google_ai_studo" {
		t.Fatalf("DefaultEngineConfig silently coerced invalid mode to %q", got)
	}

	reg := registry.New()
	if err := Register(reg); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := reg.LoadConfigs(context.Background(), []registry.EngineConfig{cfg}); err != nil {
		t.Fatalf("LoadConfigs(invalid mode): %v", err)
	}
	cat, err := reg.Models(context.Background(), DriverID)
	if err != nil {
		t.Fatalf("Models(google): %v", err)
	}
	if cat.Status != registry.StatusUnavailable || cat.Reason != registry.ReasonAuthFailed {
		t.Fatalf("invalid backend mode status/reason = (%q, %q), want (%q, %q)", cat.Status, cat.Reason, registry.StatusUnavailable, registry.ReasonAuthFailed)
	}
}

func TestR2_02_VertexNewPreservesContextCancellationAndErrorChain(t *testing.T) {
	t.Setenv("HUGO_ENV", "ci")
	t.Setenv("VERTEX_BASE_URL", "")
	t.Setenv("HUGO_FAKES_URL", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", t.TempDir()+"/missing-adc.json")
	t.Setenv("HOME", t.TempDir())

	cfg := Config{
		BackendMode:     BackendModeVertex,
		VertexProjectID: DefaultVertexProjectID,
		VertexRegion:    DefaultVertexRegion,
	}

	t.Run("ContextCanceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := New(ctx, cfg)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("New(canceled ctx) err = %v, want errors.Is(context.Canceled)", err)
		}
		if errors.Is(err, engine.ErrAuth) {
			t.Fatalf("New(canceled ctx) must NOT classify cancellation as engine.ErrAuth: %v", err)
		}
	})

	t.Run("DeadlineExceeded", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		_, err := New(ctx, cfg)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("New(expired ctx) err = %v, want errors.Is(context.DeadlineExceeded)", err)
		}
		if errors.Is(err, engine.ErrAuth) {
			t.Fatalf("New(expired ctx) must NOT classify deadline exceeded as engine.ErrAuth: %v", err)
		}
	})

	t.Run("ADCUnavailableWrapsErrAuthAndCause", func(t *testing.T) {
		_, err := New(context.Background(), cfg)
		if !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("New(missing ADC) err = %v, want errors.Is(engine.ErrAuth)", err)
		}
		var se *sanitizedErr
		if !errors.As(err, &se) || se.Unwrap() == nil {
			t.Fatalf("New(missing ADC) lost underlying error chain: %v", err)
		}
	})

	t.Run("NewClientWrappedContextErrorsNotConvertedToErrAuth", func(t *testing.T) {
		for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
			got := classifyNewClientError(
				context.Background(),
				BackendModeVertex,
				DefaultVertexProjectID,
				DefaultVertexRegion,
				"",
				errors.Join(errors.New("adc token fetch aborted"), want),
			)
			if !errors.Is(got, want) {
				t.Fatalf("classifyNewClientError(%v) = %v, want errors.Is(%v)", want, got, want)
			}
			if errors.Is(got, engine.ErrAuth) {
				t.Fatalf("classifyNewClientError(%v) must NOT wrap engine.ErrAuth: %v", want, got)
			}
		}
	})
}
