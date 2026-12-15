// Package google tests for CAP-PLAT-BIFROST-VERTEX Gemini backend selection.
package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"google.golang.org/genai"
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

func TestAC4_Gemini3GlobalRoutingAndThoughtSignatureRoundTrip(t *testing.T) {
	wantSigBytes := []byte("opaque-gemini3-thought-sig-v1")
	wantSigB64 := base64.StdEncoding.EncodeToString(wantSigBytes)

	var (
		mu          sync.Mutex
		paths       []string
		secondBody  []byte
		callCounter int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		callCounter++
		n := callCounter
		paths = append(paths, r.URL.Path)
		if n == 2 {
			secondBody = append([]byte(nil), body...)
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if n == 1 {
			chunk := map[string]any{
				"candidates": []map[string]any{
					{
						"content": map[string]any{
							"role": "model",
							"parts": []map[string]any{
								{
									"functionCall": map[string]any{
										"id":   "call_g3_1",
										"name": "kv_get",
										"args": map[string]any{"key": "status"},
									},
									"thoughtSignature": wantSigB64,
								},
							},
						},
						"finishReason": "STOP",
					},
				},
			}
			raw, _ := json.Marshal(chunk)
			_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
			return
		}
		chunk := map[string]any{
			"candidates": []map[string]any{
				{
					"content": map[string]any{
						"role":  "model",
						"parts": []map[string]any{{"text": "All done with Gemini 3!"}},
					},
					"finishReason": "STOP",
				},
			},
		}
		raw, _ := json.Marshal(chunk)
		_, _ = w.Write([]byte("data: " + string(raw) + "\n\n"))
	}))
	defer srv.Close()

	// Initialize with regional VertexRegion ("us-central1") to prove gemini-3*
	// preview models automatically route to /v1/projects/<proj>/locations/global/...
	drv, err := New(context.Background(), Config{
		BackendMode:     BackendModeVertex,
		VertexProjectID: "hugo-517401",
		VertexRegion:    "us-central1",
		BaseURL:         srv.URL + "/",
	})
	if err != nil {
		t.Fatalf("New(google_vertex) failed: %v", err)
	}

	// Verify Gemini 3 models and pricing are present in DefaultCatalog.
	catalog := DefaultCatalog()
	found := map[string]ports.ModelInfo{}
	for _, m := range catalog {
		found[m.ID] = m
	}
	if m, ok := found["gemini-3-flash-preview"]; !ok || m.InputPerMTok != 0.50 || m.OutputPerMTok != 3.00 {
		t.Fatalf("DefaultCatalog missing or mispriced gemini-3-flash-preview: %+v", m)
	}
	if m, ok := found["gemini-3.1-pro-preview"]; !ok || m.InputPerMTok != 2.00 || m.OutputPerMTok != 12.00 {
		t.Fatalf("DefaultCatalog missing or mispriced gemini-3.1-pro-preview: %+v", m)
	}

	// Turn 1: model requests tool call with thoughtSignature.
	turn1, err := drv.Stream(context.Background(), ports.TurnRequest{
		Model: "gemini-3-flash-preview",
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("check status")}},
		},
		Tools: []ports.ToolSpec{
			{
				Name:        "kv_get",
				Description: "Read a key",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}}}`),
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("Turn 1 Stream failed: %v", err)
	}
	if turn1.StopReason != ports.StopReasonToolUse {
		t.Fatalf("Turn 1 StopReason = %q, want tool_use", turn1.StopReason)
	}
	var gotCall *ports.ToolCall
	for _, b := range turn1.Blocks {
		if b.Kind == ports.BlockKindToolCall && b.ToolCall != nil {
			gotCall = b.ToolCall
		}
	}
	if gotCall == nil {
		t.Fatalf("Turn 1 missing tool_call block: %+v", turn1.Blocks)
	}
	if gotCall.ThoughtSignature != wantSigB64 {
		t.Fatalf("Turn 1 ThoughtSignature = %q, want %q", gotCall.ThoughtSignature, wantSigB64)
	}

	// Turn 2: replay Turn 1 assistant message + tool result and assert thoughtSignature is sent back.
	turn2, err := drv.Stream(context.Background(), ports.TurnRequest{
		Model: "gemini-3-flash-preview",
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("check status")}},
			*turn1,
			{
				Role: ports.RoleTool,
				Blocks: []ports.ContentBlock{
					{
						Kind: ports.BlockKindToolResult,
						ToolOutput: &ports.ToolOutput{
							ToolCallID: gotCall.ID,
							ToolName:   gotCall.Name,
							Content:    `{"ok":true}`,
						},
					},
				},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("Turn 2 Stream failed: %v", err)
	}
	if len(turn2.Blocks) == 0 || !strings.Contains(turn2.Blocks[0].Text, "Gemini 3") {
		t.Fatalf("unexpected Turn 2 response: %+v", turn2.Blocks)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 {
		t.Fatalf("expected 2 requests, got %d (%v)", len(paths), paths)
	}
	for i, p := range paths {
		if !strings.Contains(p, "/v1/projects/hugo-517401/locations/global/publishers/google/models/gemini-3-flash-preview:") {
			t.Fatalf("request %d path = %q, want Vertex global v1 path", i+1, p)
		}
	}
	if !strings.Contains(string(secondBody), wantSigB64) {
		t.Fatalf("Turn 2 request body did not replay thoughtSignature %q: %s", wantSigB64, string(secondBody))
	}
}

func TestCR024_VertexModelsPropagatesErrorsOnCustomBaseURLAndAuthFailures(t *testing.T) {
	// 1. Custom BaseURL returning HTTP 401 MUST return an auth error, never DefaultCatalog().
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":401,"message":"invalid credentials"}}`))
	}))
	defer authSrv.Close()

	drvAuth, err := New(context.Background(), Config{
		BackendMode:     BackendModeVertex,
		VertexProjectID: DefaultVertexProjectID,
		VertexRegion:    GlobalVertexLocation,
		BaseURL:         authSrv.URL + "/",
		VertexVerifier:  func(context.Context, string, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := drvAuth.Models(context.Background()); err == nil {
		t.Fatal("expected Models() against 401 BaseURL to return error, got nil")
	}

	// 2. Custom BaseURL returning HTTP 404 MUST return an error (BaseURL is explicitly set).
	notFoundSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
	}))
	defer notFoundSrv.Close()

	drv404, err := New(context.Background(), Config{
		BackendMode:     BackendModeVertex,
		VertexProjectID: DefaultVertexProjectID,
		VertexRegion:    GlobalVertexLocation,
		BaseURL:         notFoundSrv.URL + "/",
		VertexVerifier:  func(context.Context, string, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := drv404.Models(context.Background()); err == nil {
		t.Fatal("expected Models() against explicit 404 BaseURL to return error, got nil")
	}

	// 3. Cancelled context MUST propagate context.Canceled rather than returning DefaultCatalog().
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := drvAuth.Models(cancelledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Models(cancelledCtx) err = %v, want context.Canceled", err)
	}
}

func TestCR024_Gemini3ThoughtSignatureFromPrecedingThoughtAndTrailingChunkBackfillsToolCall(t *testing.T) {
	wantSigBytes := []byte("vertex-trailing-thought-sig-xyz")
	wantSigB64 := base64.StdEncoding.EncodeToString(wantSigBytes)

	var (
		mu         sync.Mutex
		turn       int
		secondBody []byte
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		turn++
		curTurn := turn
		if curTurn == 2 {
			secondBody = append([]byte(nil), body...)
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if curTurn == 1 {
			// Chunk 1: functionCall without signature; Chunk 2: trailing signature-only empty text part.
			c1 := map[string]any{
				"candidates": []any{
					map[string]any{
						"content": map[string]any{
							"role": "model",
							"parts": []any{
								map[string]any{
									"functionCall": map[string]any{
										"id":   "fc-trailing-1",
										"name": "kv_get",
										"args": map[string]any{"key": "status"},
									},
								},
							},
						},
					},
				},
			}
			c2 := map[string]any{
				"candidates": []any{
					map[string]any{
						"content": map[string]any{
							"role": "model",
							"parts": []any{
								map[string]any{
									"text":             "",
									"thoughtSignature": wantSigB64,
								},
							},
						},
						"finishReason": "STOP",
					},
				},
			}
			b1, _ := json.Marshal(c1)
			b2, _ := json.Marshal(c2)
			_, _ = w.Write([]byte("data: " + string(b1) + "\n\ndata: " + string(b2) + "\n\n"))
			return
		}
		cFinal := map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role":  "model",
						"parts": []any{map[string]any{"text": "Recovered trailing signature!"}},
					},
					"finishReason": "STOP",
				},
			},
		}
		bf, _ := json.Marshal(cFinal)
		_, _ = w.Write([]byte("data: " + string(bf) + "\n\n"))
	}))
	defer srv.Close()

	drv, err := New(context.Background(), Config{
		BackendMode:     BackendModeVertex,
		VertexProjectID: DefaultVertexProjectID,
		VertexRegion:    GlobalVertexLocation,
		BaseURL:         srv.URL + "/",
		VertexVerifier:  func(context.Context, string, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	turn1, err := drv.Stream(context.Background(), ports.TurnRequest{
		Model:    "gemini-3-flash-preview",
		Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("check")}}},
	}, nil)
	if err != nil {
		t.Fatalf("Turn 1 Stream: %v", err)
	}
	calls := turn1.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("expected 1 tool call, got %d", len(calls))
	}
	if calls[0].ThoughtSignature != wantSigB64 {
		t.Fatalf("backfilled ThoughtSignature = %q, want %q", calls[0].ThoughtSignature, wantSigB64)
	}

	_, err = drv.Stream(context.Background(), ports.TurnRequest{
		Model: "gemini-3-flash-preview",
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("check")}},
			*turn1,
			{
				Role: ports.RoleTool,
				Blocks: []ports.ContentBlock{{
					Kind: ports.BlockKindToolResult,
					ToolOutput: &ports.ToolOutput{
						ToolCallID: calls[0].ID,
						ToolName:   calls[0].Name,
						Content:    `{"ok":true}`,
					},
				}},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("Turn 2 Stream: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(string(secondBody), wantSigB64) {
		t.Fatalf("Turn 2 request did not replay backfilled thoughtSignature %q: %s", wantSigB64, string(secondBody))
	}
}

func TestCR046_VertexGlobalAndRegionalRoutingAndSchemaSanitization(t *testing.T) {
	var (
		mu    sync.Mutex
		paths []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		chunk := map[string]any{
			"candidates": []any{
				map[string]any{
					"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": "ok"}}},
					"finishReason": "STOP",
				},
			},
		}
		b, _ := json.Marshal(chunk)
		_, _ = w.Write([]byte("data: " + string(b) + "\n\n"))
	}))
	defer srv.Close()

	// Driver configured with VertexRegion="global" MUST:
	//  - route Gemini 3.x and 4.x models to locations/global
	//  - route regional-only models (e.g. non-3/4 models) to locations/us-central1
	drv, err := New(context.Background(), Config{
		BackendMode:            BackendModeVertex,
		VertexProjectID:        "hugo-517401",
		VertexRegion:           GlobalVertexLocation,
		VertexRegionalLocation: "us-central1",
		BaseURL:                srv.URL + "/",
		HTTPClient:             srv.Client(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, tc := range []struct {
		model        string
		wantLocation string
	}{
		{"gemini-3-flash-preview", "/locations/global/publishers/google/models/gemini-3-flash-preview:"},
		{"cloud:google/gemini-3.5-flash", "/locations/global/publishers/google/models/gemini-3.5-flash:"},
		{"gemini-4-pro-preview", "/locations/global/publishers/google/models/gemini-4-pro-preview:"},
		{"gemini-embedding-001", "/locations/us-central1/publishers/google/models/gemini-embedding-001:"},
	} {
		if _, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    tc.model,
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("ping")}}},
		}, nil); err != nil {
			t.Fatalf("Stream(%q) err = %v", tc.model, err)
		}
		mu.Lock()
		lastPath := paths[len(paths)-1]
		mu.Unlock()
		if !strings.Contains(lastPath, tc.wantLocation) {
			t.Fatalf("Stream(%q) hit path %q, want substring %q", tc.model, lastPath, tc.wantLocation)
		}
	}

	// Verify defensive JSON Schema sanitization fixes bare array / untyped properties.
	_, _, cfg, err := mapTurnRequest(ports.TurnRequest{
		Model:    "gemini-3-flash-preview",
		Effort:   "high",
		Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("test")}}},
		Tools: []ports.ToolSpec{{
			Name:        "kv_set",
			Description: "Store a value",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"},"value":{"description":"any"},"tags":{"type":"array"}},"required":["key","value"]}`),
		}},
	})
	if err != nil {
		t.Fatalf("mapTurnRequest: %v", err)
	}
	if cfg.ThinkingConfig == nil || cfg.ThinkingConfig.ThinkingLevel != genai.ThinkingLevelHigh {
		t.Fatalf("expected ThinkingLevelHigh for gemini-3-flash-preview, got %+v", cfg.ThinkingConfig)
	}
	rawSchema, ok := cfg.Tools[0].FunctionDeclarations[0].ParametersJsonSchema.(map[string]any)
	if !ok {
		t.Fatalf("expected map ParametersJsonSchema, got %T", cfg.Tools[0].FunctionDeclarations[0].ParametersJsonSchema)
	}
	props := rawSchema["properties"].(map[string]any)
	tagsProp := props["tags"].(map[string]any)
	if _, hasItems := tagsProp["items"]; !hasItems {
		t.Fatalf("expected array property 'tags' to receive default items schema, got %+v", tagsProp)
	}
	valProp := props["value"].(map[string]any)
	if _, hasAnyOf := valProp["anyOf"]; !hasAnyOf {
		t.Fatalf("expected untyped property 'value' to receive anyOf schema, got %+v", valProp)
	}
}
