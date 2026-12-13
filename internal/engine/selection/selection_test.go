package selection_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/selection"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	msfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

const (
	testAccountAcme = "acct_acme"
	testBotAtlas    = "bot_atlas"
	testUserOwner   = "usr_owner_acme"
)

type customCatalogDriver struct {
	*enginefake.Driver
	desc ports.EngineDescriptor
}

func (d *customCatalogDriver) Kind() ports.Kind {
	return d.desc.Kind
}

func (d *customCatalogDriver) Describe() ports.EngineDescriptor {
	return d.desc
}

func newCustomDriver(
	t *testing.T,
	desc ports.EngineDescriptor,
	models []ports.ModelInfo,
	scripts ...enginefake.Script,
) *customCatalogDriver {
	t.Helper()
	cat := &enginefake.Catalog{
		Models:  models,
		Scripts: scripts,
	}
	inner := enginefake.New(enginefake.WithCatalog(cat), enginefake.WithKind(desc.Kind))
	return &customCatalogDriver{Driver: inner, desc: desc}
}

func openTestBotSQLite(t *testing.T) *app.SQLiteStore {
	t.Helper()
	st, err := app.OpenSQLiteStore(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("app.OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func openTestEventLog(t *testing.T, st *app.SQLiteStore, clk ports.Clock) *eventlog.Log {
	t.Helper()
	lg, err := eventlog.New(context.Background(), st.DB(), eventlog.Config{
		DeviceID: "dev-sel-test",
		Clock:    clk,
		Logger:   slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

func newCaptureLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

func textUserMessage(text string) ports.Message {
	return ports.Message{
		Role: ports.RoleUser,
		Blocks: []ports.ContentBlock{
			{Kind: ports.BlockKindText, Text: text},
		},
	}
}

type stubCloudRunner struct {
	mu       sync.Mutex
	requests []selection.CloudRunRequest
	fn       func(ctx context.Context, attempt int, req selection.CloudRunRequest) (*selection.CloudRunResult, error)
}

func (s *stubCloudRunner) ExecuteCloudRun(ctx context.Context, req selection.CloudRunRequest) (*selection.CloudRunResult, error) {
	s.mu.Lock()
	attempt := len(s.requests) + 1
	cp := req
	cp.PromptPayload = bytes.Clone(req.PromptPayload)
	s.requests = append(s.requests, cp)
	fn := s.fn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, attempt, cp)
	}
	return &selection.CloudRunResult{
		RunID:          fmt.Sprintf("run_cloud_%d", attempt),
		ConversationID: req.ConversationID,
		SelectionID:    req.SelectionID,
		ResolvedModel:  req.Decision.Target,
		Status:         "finished",
	}, nil
}

func (s *stubCloudRunner) Requests() []selection.CloudRunRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

type stubSelector struct {
	mu       sync.Mutex
	requests []modelselect.SelectRequest
	fn       func(ctx context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error)
}

func (s *stubSelector) SelectAndStage(ctx context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	fn := s.fn
	s.mu.Unlock()
	return fn(ctx, req)
}

func (s *stubSelector) TestProfile(context.Context, modelselect.TestProfileRequest) (modelselect.SelectDecision, error) {
	return modelselect.SelectDecision{}, selection.ErrUnavailable
}

type allowAllPolicy struct{}

func (allowAllPolicy) Decide(context.Context, ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Reason: "test-allow"}, nil
}

func boolPtr(v bool) *bool { return &v }

// TestAC1_ListLocalCandidatesExcludesUnavailableAndNeverLeaksSecrets verifies AC1:
// ListLocalCandidates converts ENG-CATALOG available local engines into canonical
// local:<engine>/<model> entries while excluding unavailable/no_key/disabled/cloud
// engines and never serializing BYOK secret values.
func TestAC1_ListLocalCandidatesExcludesUnavailableAndNeverLeaksSecrets(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	const anthropicSecret = "sk-ant-super-secret-byok-key-999"

	secrets := corefakes.NewMemorySecrets()
	if err := secrets.Put(ctx, "keychain:engines/anthropic/api_key", anthropicSecret); err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}

	reg := registry.New(registry.WithSecrets(secrets))

	anthropicDrv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "anthropic",
			DisplayName: "Anthropic BYOK",
			Kind:        ports.KindAPI,
			AuthFields: []ports.EngineAuthField{
				{Name: "api_key", Label: "API Key", Secret: true, Required: true},
			},
			Capabilities: ports.EngineCapabilities{
				Streaming:    true,
				ToolCalls:    true,
				Vision:       true,
				Effort:       true,
				SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{
			{ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", ToolCalls: true, Vision: true, ContextWindow: 200000},
			{ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6", ToolCalls: true, Vision: true, ContextWindow: 200000},
		},
	)
	ollamaDrv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "ollama",
			DisplayName: "Ollama Local",
			Kind:        ports.KindCompat,
			Capabilities: ports.EngineCapabilities{
				Streaming:    true,
				ToolCalls:    true,
				Vision:       false,
				Effort:       false,
				SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{
			{ID: "qwen3-coder:32b", DisplayName: "Qwen3 Coder 32B", ToolCalls: true, Vision: true, ContextWindow: 65536},
		},
	)
	hugoCloudDrv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "hugo",
			DisplayName: "HUGO Inference",
			Kind:        ports.KindHugo,
			Capabilities: ports.EngineCapabilities{
				Streaming: true, ToolCalls: true, Vision: true, Effort: true, SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{
			{ID: "google/gemini-4-neon", DisplayName: "Gemini 4 Neon", ToolCalls: true, Vision: true, ContextWindow: 1000000},
		},
	)

	if err := reg.RegisterFactory("anthropic", func(_ context.Context, _ registry.EngineConfig, resolved map[string]string) (ports.Driver, error) {
		if resolved["api_key"] != anthropicSecret {
			return nil, fmt.Errorf("unexpected secret value")
		}
		return anthropicDrv, nil
	}); err != nil {
		t.Fatalf("RegisterFactory anthropic: %v", err)
	}
	if err := reg.RegisterFactory("openai", func(_ context.Context, _ registry.EngineConfig, _ map[string]string) (ports.Driver, error) {
		t.Fatal("openai factory should not be called when required secret is missing")
		return nil, nil
	}); err != nil {
		t.Fatalf("RegisterFactory openai: %v", err)
	}
	if err := reg.RegisterFactory("vllm", func(_ context.Context, _ registry.EngineConfig, _ map[string]string) (ports.Driver, error) {
		t.Fatal("vllm factory should not be called when engine is disabled")
		return nil, nil
	}); err != nil {
		t.Fatalf("RegisterFactory vllm: %v", err)
	}

	if err := reg.LoadConfigs(ctx, []registry.EngineConfig{
		{
			ID:         "anthropic",
			DriverName: "anthropic",
			Kind:       ports.KindAPI,
			Enabled:    boolPtr(true),
			AuthFields: []ports.EngineAuthField{
				{Name: "api_key", Secret: true, Required: true},
			},
			SecretRefs: map[string]string{"api_key": "keychain:engines/anthropic/api_key"},
		},
		{
			ID:         "openai",
			DriverName: "openai",
			Kind:       ports.KindAPI,
			Enabled:    boolPtr(true),
			AuthFields: []ports.EngineAuthField{
				{Name: "api_key", Secret: true, Required: true},
			},
			SecretRefs: map[string]string{"api_key": "keychain:engines/openai/missing_key"},
		},
		{
			ID:         "vllm",
			DriverName: "vllm",
			Kind:       ports.KindCompat,
			Enabled:    boolPtr(false),
		},
	}); err != nil {
		t.Fatalf("LoadConfigs: %v", err)
	}

	if err := reg.RegisterDriver("ollama", ollamaDrv); err != nil {
		t.Fatalf("RegisterDriver ollama: %v", err)
	}
	if err := reg.RegisterDriver("hugo", hugoCloudDrv); err != nil {
		t.Fatalf("RegisterDriver hugo: %v", err)
	}

	candidates, err := selection.ListLocalCandidates(ctx, reg)
	if err != nil {
		t.Fatalf("ListLocalCandidates: %v", err)
	}

	wantRefs := []string{
		"local:anthropic/claude-opus-4-6",
		"local:anthropic/claude-sonnet-4-6",
		"local:ollama/qwen3-coder:32b",
	}
	if len(candidates) != len(wantRefs) {
		t.Fatalf("got %d candidates (%+v), want %d (%v)", len(candidates), candidates, len(wantRefs), wantRefs)
	}
	for i, want := range wantRefs {
		if candidates[i].Ref != want {
			t.Fatalf("candidates[%d].Ref = %q, want %q", i, candidates[i].Ref, want)
		}
		if candidates[i].Scope != modelselect.ProviderScopeLocal {
			t.Fatalf("candidates[%d].Scope = %q, want local", i, candidates[i].Scope)
		}
		if !candidates[i].RouterEligible {
			t.Fatalf("candidates[%d].RouterEligible = false, want true", i)
		}
	}

	// Verify capabilities reflect engine AND model intersection (ollama Vision=false despite model flag).
	ollamaCand := candidates[2]
	if !ollamaCand.SupportsTools || ollamaCand.SupportsVision || ollamaCand.SupportsReasoningEffort || ollamaCand.ContextWindow != 65536 {
		t.Fatalf("unexpected ollama candidate metadata: %+v", ollamaCand)
	}
	opusCand := candidates[0]
	if !opusCand.SupportsTools || !opusCand.SupportsVision || !opusCand.SupportsReasoningEffort || opusCand.ContextWindow != 200000 {
		t.Fatalf("unexpected opus candidate metadata: %+v", opusCand)
	}

	// Serialize candidates and prove zero BYOK secret material ever appears.
	rawJSON, err := json.Marshal(candidates)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(rawJSON), anthropicSecret) || strings.Contains(string(rawJSON), "api_key") || strings.Contains(string(rawJSON), "keychain:") {
		t.Fatalf("serialized candidates leaked secret metadata: %s", string(rawJSON))
	}

	// Verify policy filtering drops forbidden providers and clears everything under cloud_auto_only.
	filtered := selection.FilterLocalCandidatesByPolicy(candidates, modelselect.EffectiveModelPolicy{
		LockMode:                 modelselect.LockModeCurated,
		AllowLocalBYOK:           true,
		LocalProvidersRestricted: true,
		AllowedLocalProviders:    []string{"ollama"},
	})
	if len(filtered) != 1 || filtered[0].Ref != "local:ollama/qwen3-coder:32b" {
		t.Fatalf("FilterLocalCandidatesByPolicy(ollama) = %+v, want only ollama", filtered)
	}
	lockedOut := selection.FilterLocalCandidatesByPolicy(candidates, modelselect.EffectiveModelPolicy{
		LockMode:       modelselect.LockModeCloudAutoOnly,
		AllowLocalBYOK: false,
	})
	if len(lockedOut) != 0 {
		t.Fatalf("FilterLocalCandidatesByPolicy(cloud_auto_only) = %+v, want empty", lockedOut)
	}
}

// TestAC2_CloudStep1AndStep2ZeroReuploadAnd410SingleRetry verifies AC2:
// When cloud Step 1 returns cloud:google/gemini-4-neon + selection_id + newly
// minted conversation_id, Step 2 invokes cloud execution with {selection_id}
// only (asserting zero prompt re-upload); on 410 stage_expired, it transparently
// retries ONCE with the payload (and never retries a second time).
func TestAC2_CloudStep1AndStep2ZeroReuploadAnd410SingleRetry(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	promptBody := []byte(`{"text":"Summarize Q4 revenue trends without leaking this prompt"}`)

	t.Run("zero_reupload_on_staged_cloud_execution", func(t *testing.T) {
		t.Parallel()

		policies := msfake.NewAccountModelPolicyRepo(clk)
		stageStore := msfake.NewStagedPromptStore(clk)
		receipts := msfake.NewSelectionReceiptRepo(clk)
		selector := msfake.NewModelSelector(
			nil, policies, stageStore, receipts, clk,
			msfake.WithClassifierFunc(func(_ context.Context, _, _ string, _ []modelselect.SelectionCandidate) (msfake.ClassifierResult, error) {
				return msfake.ClassifierResult{
					Target:          "cloud:google/gemini-4-neon",
					ReasoningEffort: modelselect.ReasoningEffortHigh,
					Complexity:      modelselect.ComplexityMedium,
					RationaleShort:  "cloud auto",
				}, nil
			}),
		)

		cloudRunner := &stubCloudRunner{
			fn: func(ctx context.Context, _ int, req selection.CloudRunRequest) (*selection.CloudRunResult, error) {
				if len(req.PromptPayload) != 0 {
					t.Fatalf("Step 2A re-uploaded %d prompt bytes on staged path; want 0", len(req.PromptPayload))
				}
				if req.RetryFallback {
					t.Fatalf("unexpected RetryFallback=true on first attempt")
				}
				// Simulate hugo-cloud consuming the staged prompt by tuple.
				staged, err := stageStore.Consume(ctx, modelselect.StageConsumeRequest{
					SelectionID:    req.SelectionID,
					ConversationID: req.ConversationID,
					ActorUserID:    req.ActorUserID,
				})
				if err != nil {
					return nil, err
				}
				if !bytes.Equal(staged.PromptPayload, promptBody) {
					t.Fatalf("staged payload mismatch: got %q", string(staged.PromptPayload))
				}
				return &selection.CloudRunResult{
					RunID:          "run_cloud_ok_1",
					ConversationID: req.ConversationID,
					SelectionID:    req.SelectionID,
					ResolvedModel:  req.Decision.Target,
					Status:         "finished",
				}, nil
			},
		}

		logger, logBuf := newCaptureLogger()
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Policies:      policies,
			CloudSelector: selector,
			CloudRunner:   cloudRunner,
			StageStore:    stageStore,
			Receipts:      receipts,
			Clock:         clk,
			Logger:        logger,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		res, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:          testBotAtlas,
			ActorUserID:    testUserOwner,
			Selection:      modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
			PromptPayload:  promptBody,
			ContentType:    "application/json",
			IdempotencyKey: "idem-ac2-01",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Decision.Target != "cloud:google/gemini-4-neon" {
			t.Fatalf("Target = %q, want cloud:google/gemini-4-neon", res.Decision.Target)
		}
		if res.Decision.SelectionID == "" || res.Decision.ConversationID == "" {
			t.Fatalf("expected minted selection_id and conversation_id, got %+v", res.Decision)
		}
		if !res.Decision.Staged {
			t.Fatalf("expected Decision.Staged = true")
		}
		if res.StageExpiredRetried {
			t.Fatalf("expected StageExpiredRetried = false")
		}
		if res.CloudResult == nil || res.CloudResult.RunID != "run_cloud_ok_1" {
			t.Fatalf("unexpected CloudResult: %+v", res.CloudResult)
		}
		if len(cloudRunner.Requests()) != 1 {
			t.Fatalf("expected 1 Step 2A call, got %d", len(cloudRunner.Requests()))
		}

		// Structured log contract: eng.cap_mdl_runtime with provider_scope, resolved_model, outcome and ZERO prompt text.
		logText := logBuf.String()
		if !strings.Contains(logText, `"msg":"eng.cap_mdl_runtime"`) ||
			!strings.Contains(logText, `"provider_scope":"cloud"`) ||
			!strings.Contains(logText, `"resolved_model":"cloud:google/gemini-4-neon"`) ||
			!strings.Contains(logText, `"outcome":"cloud_dispatched"`) {
			t.Fatalf("missing expected structured log attributes in %s", logText)
		}
		if strings.Contains(logText, "Summarize Q4 revenue") {
			t.Fatalf("prompt text leaked into structured logs: %s", logText)
		}
	})

	t.Run("410_stage_expired_transparent_single_retry", func(t *testing.T) {
		t.Parallel()

		policies := msfake.NewAccountModelPolicyRepo(clk)
		stageStore := msfake.NewStagedPromptStore(clk)
		selector := msfake.NewModelSelector(
			nil, policies, stageStore, nil, clk,
			msfake.WithClassifierFunc(func(_ context.Context, _, _ string, _ []modelselect.SelectionCandidate) (msfake.ClassifierResult, error) {
				return msfake.ClassifierResult{
					Target:          "cloud:google/gemini-4-neon",
					ReasoningEffort: modelselect.ReasoningEffortMedium,
					Complexity:      modelselect.ComplexityMedium,
				}, nil
			}),
		)

		cloudRunner := &stubCloudRunner{
			fn: func(_ context.Context, attempt int, req selection.CloudRunRequest) (*selection.CloudRunResult, error) {
				if attempt == 1 {
					if len(req.PromptPayload) != 0 || req.RetryFallback {
						t.Fatalf("attempt 1 must send selection_id only; got payload=%d retry=%v", len(req.PromptPayload), req.RetryFallback)
					}
					return nil, fmt.Errorf("410 stage_expired: %w", modelselect.ErrStageExpired)
				}
				if !req.RetryFallback || !bytes.Equal(req.PromptPayload, promptBody) {
					t.Fatalf("attempt 2 must retry with full payload; got retry=%v payload=%q", req.RetryFallback, string(req.PromptPayload))
				}
				return &selection.CloudRunResult{
					RunID:          "run_cloud_retry_ok",
					ConversationID: req.ConversationID,
					SelectionID:    req.SelectionID,
					ResolvedModel:  req.Decision.Target,
					Status:         "finished",
				}, nil
			},
		}

		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Policies:      policies,
			CloudSelector: selector,
			CloudRunner:   cloudRunner,
			StageStore:    stageStore,
			Clock:         clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		res, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:         testBotAtlas,
			ActorUserID:   testUserOwner,
			Selection:     modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
			PromptPayload: promptBody,
			ContentType:   "application/json",
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if !res.StageExpiredRetried {
			t.Fatalf("expected StageExpiredRetried = true")
		}
		if res.CloudResult == nil || res.CloudResult.RunID != "run_cloud_retry_ok" {
			t.Fatalf("unexpected CloudResult: %+v", res.CloudResult)
		}
		if len(cloudRunner.Requests()) != 2 {
			t.Fatalf("expected exactly 2 Step 2A attempts (initial + 1 retry), got %d", len(cloudRunner.Requests()))
		}
	})

	t.Run("410_stage_expired_never_retries_more_than_once", func(t *testing.T) {
		t.Parallel()

		policies := msfake.NewAccountModelPolicyRepo(clk)
		stageStore := msfake.NewStagedPromptStore(clk)
		selector := msfake.NewModelSelector(
			nil, policies, stageStore, nil, clk,
			msfake.WithClassifierFunc(func(_ context.Context, _, _ string, _ []modelselect.SelectionCandidate) (msfake.ClassifierResult, error) {
				return msfake.ClassifierResult{
					Target:          "cloud:google/gemini-4-neon",
					ReasoningEffort: modelselect.ReasoningEffortLow,
					Complexity:      modelselect.ComplexityEasy,
				}, nil
			}),
		)

		cloudRunner := &stubCloudRunner{
			fn: func(_ context.Context, _ int, _ selection.CloudRunRequest) (*selection.CloudRunResult, error) {
				return nil, modelselect.ErrStageExpired
			},
		}

		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Policies:      policies,
			CloudSelector: selector,
			CloudRunner:   cloudRunner,
			StageStore:    stageStore,
			Clock:         clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		_, err = orch.Execute(ctx, selection.ExecuteRequest{
			BotID:         testBotAtlas,
			ActorUserID:   testUserOwner,
			Selection:     modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
			PromptPayload: promptBody,
		})
		if !errors.Is(err, modelselect.ErrStageExpired) {
			t.Fatalf("err = %v, want ErrStageExpired", err)
		}
		if len(cloudRunner.Requests()) != 2 {
			t.Fatalf("expected strictly 2 attempts (1 initial + 1 retry), got %d", len(cloudRunner.Requests()))
		}
	})
}

// TestAC3_LocalExecutionWithSecretsTaggingEvictionAndParkedResume verifies AC3:
// When cloud Step 1 returns local:anthropic/claude-opus-4-6, hugod executes
// directly via local ENG-CATALOG driver using local ports.Secrets, tags
// (conversation_id, selection_id, selection_mode, profile_id, resolved_model,
// reasoning_effort) + TurnRequest.Effort across parked-run resumes, and invokes
// evictStagedSelection when a staged entry existed.
func TestAC3_LocalExecutionWithSecretsTaggingEvictionAndParkedResume(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 5, 0, 0, time.UTC))
	const localBYOKSecret = "sk-ant-device-only-byok-key-777"

	secrets := corefakes.NewMemorySecrets()
	if err := secrets.Put(ctx, "keychain:engines/anthropic/api_key", localBYOKSecret); err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}

	var factoryKeySeen atomic.Value
	localDrv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "anthropic",
			DisplayName: "Anthropic Local BYOK",
			Kind:        ports.KindAPI,
			AuthFields:  []ports.EngineAuthField{{Name: "api_key", Secret: true, Required: true}},
			Capabilities: ports.EngineCapabilities{
				Streaming: true, ToolCalls: true, Vision: true, Effort: true, SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{
			{ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", ToolCalls: true, Vision: true, ContextWindow: 200000},
		},
		enginefake.Script{
			Name:  "default-local-opus",
			Match: enginefake.ScriptMatch{Prompt: "Design the distributed cache"},
			Steps: []enginefake.ScriptStep{
				{Text: "Here is the local BYOK Opus plan."},
			},
		},
	)

	reg := registry.New(registry.WithSecrets(secrets), registry.WithClock(clk))
	if err := reg.RegisterFactory("anthropic", func(_ context.Context, _ registry.EngineConfig, resolved map[string]string) (ports.Driver, error) {
		factoryKeySeen.Store(resolved["api_key"])
		return localDrv, nil
	}); err != nil {
		t.Fatalf("RegisterFactory: %v", err)
	}
	if err := reg.LoadConfigs(ctx, []registry.EngineConfig{
		{
			ID:         "anthropic",
			DriverName: "anthropic",
			Kind:       ports.KindAPI,
			Enabled:    boolPtr(true),
			AuthFields: []ports.EngineAuthField{{Name: "api_key", Secret: true, Required: true}},
			SecretRefs: map[string]string{"api_key": "keychain:engines/anthropic/api_key"},
		},
	}); err != nil {
		t.Fatalf("LoadConfigs: %v", err)
	}

	st := openTestBotSQLite(t)
	evLog := openTestEventLog(t, st, clk)
	loopRunner, err := loop.NewRunner(loop.RunnerConfig{
		Events:   evLog,
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}

	policies := msfake.NewAccountModelPolicyRepo(clk)
	stageStore := msfake.NewStagedPromptStore(clk)
	receipts := msfake.NewSelectionReceiptRepo(clk)

	// Pre-populate a prior staged selection to verify evictStagedSelection is invoked.
	const stagedSelID = "sel_01JLOCALEVICT"
	const priorSelID = "sel_01JPRIORSTAGED"
	for _, sid := range []string{stagedSelID, priorSelID} {
		if _, err := stageStore.Put(ctx, modelselect.StagedPrompt{
			SelectionID:     sid,
			AccountID:       testAccountAcme,
			BotID:           testBotAtlas,
			ConversationID:  "conv_01JMINTED",
			ActorUserID:     testUserOwner,
			ModeRequested:   modelselect.SelectionModeProfile,
			ProfileID:       "prof_tiered_haiku_opus",
			ResolvedTarget:  "local:anthropic/claude-opus-4-6",
			ReasoningEffort: modelselect.ReasoningEffortHigh,
			PromptPayload:   []byte("transient staged prompt"),
		}, 2*time.Minute); err != nil {
			t.Fatalf("stageStore.Put(%s): %v", sid, err)
		}
	}

	cloudSelector := &stubSelector{
		fn: func(_ context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error) {
			// Verify hugod advertised local:anthropic/claude-opus-4-6 with ZERO secrets.
			if len(req.LocalCandidates) != 1 || req.LocalCandidates[0].Ref != "local:anthropic/claude-opus-4-6" {
				t.Fatalf("unexpected LocalCandidates sent to cloud Step 1: %+v", req.LocalCandidates)
			}
			raw, _ := json.Marshal(req.LocalCandidates)
			if strings.Contains(string(raw), localBYOKSecret) {
				t.Fatalf("BYOK secret leaked to cloud Step 1")
			}
			return modelselect.SelectDecision{
				SelectionID:     stagedSelID,
				ConversationID:  "conv_01JMINTED",
				ModeRequested:   modelselect.SelectionModeProfile,
				ProfileID:       "prof_tiered_haiku_opus",
				Target:          "local:anthropic/claude-opus-4-6",
				ProviderScope:   modelselect.ProviderScopeLocal,
				Provider:        "anthropic",
				ModelID:         "claude-opus-4-6",
				ReasoningEffort: modelselect.ReasoningEffortHigh,
				Complexity:      modelselect.ComplexityExpert,
				DecisionSource:  modelselect.DecisionSourceRouterFast,
				Staged:          true,
			}, nil
		},
	}

	cloudRunner := &stubCloudRunner{
		fn: func(_ context.Context, _ int, _ selection.CloudRunRequest) (*selection.CloudRunResult, error) {
			t.Fatal("cloud Step 2A must NOT be invoked when Step 1 resolves local:*")
			return nil, nil
		},
	}

	logger, logBuf := newCaptureLogger()
	orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
		Registry:      reg,
		Policies:      policies,
		CloudSelector: cloudSelector,
		CloudRunner:   cloudRunner,
		StageStore:    stageStore,
		LocalRunner:   loopRunner,
		Receipts:      receipts,
		Clock:         clk,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewOrchestrator: %v", err)
	}

	res, err := orch.Execute(ctx, selection.ExecuteRequest{
		BotID:                  testBotAtlas,
		ActorUserID:            testUserOwner,
		Selection:              modelselect.ModelSelection{Mode: modelselect.SelectionModeProfile, ProfileID: "prof_tiered_haiku_opus"},
		PromptPayload:          []byte("Design the distributed cache"),
		PriorStagedSelectionID: priorSelID,
		LocalRun: loop.Run{
			ID:      "run_local_opus_1",
			History: []ports.Message{textUserMessage("Design the distributed cache")},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	if gotKey, _ := factoryKeySeen.Load().(string); gotKey != localBYOKSecret {
		t.Fatalf("local driver did not receive key from ports.Secrets; got %q", gotKey)
	}
	if res.LocalResult == nil || res.LocalResult.Status != loop.StatusDone {
		t.Fatalf("unexpected LocalResult: %+v", res.LocalResult)
	}
	if res.CloudResult != nil {
		t.Fatalf("expected nil CloudResult on local execution, got %+v", res.CloudResult)
	}

	// Verify local driver TurnRequest carried pinned metadata and Effort.
	reqs := localDrv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("local driver received %d requests, want 1", len(reqs))
	}
	gotReq := reqs[0]
	if gotReq.Model != "claude-opus-4-6" || gotReq.Effort != "high" {
		t.Fatalf("local TurnRequest (model, effort) = (%q, %q), want (claude-opus-4-6, high)", gotReq.Model, gotReq.Effort)
	}
	wantMeta := map[string]string{
		loop.MetaConversationID:  "conv_01JMINTED",
		loop.MetaSelectionID:     stagedSelID,
		loop.MetaSelectionMode:   "profile",
		loop.MetaProfileID:       "prof_tiered_haiku_opus",
		loop.MetaResolvedModel:   "local:anthropic/claude-opus-4-6",
		loop.MetaReasoningEffort: "high",
	}
	for k, want := range wantMeta {
		if got := gotReq.Metadata[k]; got != want {
			t.Fatalf("TurnRequest.Metadata[%q] = %q, want %q", k, got, want)
		}
	}

	// Verify BOTH the current staged selection and prior staged selection were evicted.
	if !slices.Contains(res.EvictedSelectionIDs, stagedSelID) || !slices.Contains(res.EvictedSelectionIDs, priorSelID) {
		t.Fatalf("EvictedSelectionIDs = %v, want both %q and %q", res.EvictedSelectionIDs, stagedSelID, priorSelID)
	}
	for _, sid := range []string{stagedSelID, priorSelID} {
		_, consumeErr := stageStore.Consume(ctx, modelselect.StageConsumeRequest{
			SelectionID:    sid,
			ConversationID: "conv_01JMINTED",
			ActorUserID:    testUserOwner,
		})
		if !errors.Is(consumeErr, modelselect.ErrStageExpired) {
			t.Fatalf("expected staged entry %q to be evicted, Consume returned %v", sid, consumeErr)
		}
	}

	// Verify receipt persisted with local target and zero prompt content.
	rec, err := receipts.Get(ctx, stagedSelID)
	if err != nil {
		t.Fatalf("receipts.Get: %v", err)
	}
	if rec.ResolvedTarget != "local:anthropic/claude-opus-4-6" || rec.ProviderScope != modelselect.ProviderScopeLocal {
		t.Fatalf("unexpected local receipt: %+v", rec)
	}

	// Verify structured log has eng.cap_mdl_runtime and zero secrets/prompt text.
	logText := logBuf.String()
	if !strings.Contains(logText, `"msg":"eng.cap_mdl_runtime"`) ||
		!strings.Contains(logText, `"provider_scope":"local"`) ||
		!strings.Contains(logText, `"resolved_model":"local:anthropic/claude-opus-4-6"`) {
		t.Fatalf("missing structured log fields: %s", logText)
	}
	if strings.Contains(logText, localBYOKSecret) || strings.Contains(logText, "Design the distributed cache") {
		t.Fatalf("secret or prompt text leaked into logs: %s", logText)
	}

	// Subtest: Verify pinned selection & TurnRequest.Effort survive parked-run resume via park.Manager.
	t.Run("parked_run_resume_preserves_pinned_selection_and_effort", func(t *testing.T) {
		parkDrv := newCustomDriver(t,
			ports.EngineDescriptor{
				ID:          "anthropic",
				DisplayName: "Anthropic Local BYOK",
				Kind:        ports.KindAPI,
				Capabilities: ports.EngineCapabilities{
					Streaming: true, ToolCalls: true, Vision: true, Effort: true, SystemPrompt: true,
				},
			},
			[]ports.ModelInfo{
				{ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", ToolCalls: true, Vision: true, ContextWindow: 200000},
			},
			enginefake.Script{
				Name:  "park-and-resume",
				Match: enginefake.ScriptMatch{Prompt: "Deploy carefully"},
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{
							{ID: "tc_ask_1", Name: "ask_user", Arguments: json.RawMessage(`{"prompt":"Proceed?"}`)},
						},
					},
					{
						Text: "Deployed with pinned local Opus.",
					},
				},
			},
		)

		parkReg := registry.New(registry.WithClock(clk))
		if err := parkReg.RegisterDriver("anthropic", parkDrv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		parkStore := openTestBotSQLite(t)
		parkEvents := openTestEventLog(t, parkStore, clk)
		cpStore, err := park.NewSQLiteStore(ctx, parkStore.DB(), clk)
		if err != nil {
			t.Fatalf("park.NewSQLiteStore: %v", err)
		}
		tools := loop.NewToolRegistry()
		if err := tools.Register(
			"ask_user",
			func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
				return loop.ToolResult{}, park.NewWaitUserError(park.WaitUserRequest{
					WaitID: "wait_sel_01",
					Kind:   park.WaitKindAskUser,
					Prompt: "Proceed?",
				})
			},
			nil,
			loop.WithDescription("Ask user"),
		); err != nil {
			t.Fatalf("tools.Register: %v", err)
		}

		parkMgr, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore,
			Events:   parkEvents,
			Tools:    tools,
			Policy:   allowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: parkReg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("park.NewManager: %v", err)
		}

		var parkedWaitID string
		parkExec := selection.LocalRunExecutorFunc(func(ctx context.Context, run *loop.Run) (*loop.RunResult, error) {
			pr, err := parkMgr.Execute(ctx, run)
			if err != nil {
				return nil, err
			}
			parkedWaitID = pr.WaitID
			return &loop.RunResult{
				RunID:           pr.RunID,
				Status:          pr.Status,
				Steps:           pr.Steps,
				Usage:           pr.Usage,
				FinalMessage:    pr.FinalMessage,
				ErrorCode:       pr.ErrorCode,
				Duration:        pr.Duration,
				PinnedSelection: run.PinnedSelection.Clone(),
			}, nil
		})

		parkOrch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    parkReg,
			Policies:    policies,
			LocalRunner: parkExec,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		firstRes, err := parkOrch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:            modelselect.SelectionModeManual,
				ModelRef:        "local:anthropic/claude-opus-4-6",
				ReasoningEffort: modelselect.ReasoningEffortHigh,
			},
			LocalRun: loop.Run{
				ID:      "run_parked_sel_1",
				History: []ports.Message{textUserMessage("Deploy carefully")},
			},
		})
		if err != nil {
			t.Fatalf("parkOrch.Execute: %v", err)
		}
		if firstRes.LocalResult.Status != loop.StatusWaitingUser || parkedWaitID != "wait_sel_01" {
			t.Fatalf("expected waiting_user park, got status=%q waitID=%q", firstRes.LocalResult.Status, parkedWaitID)
		}

		resumed, err := parkMgr.Resume(ctx, park.ResumeRequest{
			RunID:     "run_parked_sel_1",
			WaitID:    parkedWaitID,
			AccountID: testAccountAcme,
			User: &park.UserAnswer{
				AnswerID:   "ans_01",
				Text:       "yes",
				AnsweredBy: testUserOwner,
				AnsweredAt: clk.Now().UTC(),
			},
		})
		if err != nil {
			t.Fatalf("parkMgr.Resume: %v", err)
		}
		if resumed.Status != loop.StatusDone {
			t.Fatalf("resumed status = %q, want finished", resumed.Status)
		}

		allReqs := parkDrv.Requests()
		if len(allReqs) != 2 {
			t.Fatalf("expected 2 TurnRequests (before & after park), got %d", len(allReqs))
		}
		beforeReq, afterReq := allReqs[0], allReqs[1]
		if afterReq.Model != "claude-opus-4-6" || afterReq.Effort != "high" {
			t.Fatalf("resumed TurnRequest (model, effort) = (%q, %q), want (claude-opus-4-6, high)", afterReq.Model, afterReq.Effort)
		}
		for _, key := range []string{
			loop.MetaConversationID,
			loop.MetaSelectionID,
			loop.MetaSelectionMode,
			loop.MetaResolvedModel,
			loop.MetaReasoningEffort,
		} {
			if beforeReq.Metadata[key] == "" || afterReq.Metadata[key] != beforeReq.Metadata[key] {
				t.Fatalf("pinned metadata[%q] drifted across park/resume: before=%q after=%q", key, beforeReq.Metadata[key], afterReq.Metadata[key])
			}
		}
	})
}

// TestAC4_FailClosedOfflineLocalPolicyAndManualLocalFastPath verifies AC4:
// Against synced local SQLite account_model_policies (bot/0006_local_model_profiles.sql),
// lock_mode == cloud_auto_only or allow_local_byok == false refuses any
// local/manual/profile attempt fail-closed with ErrModelPolicyViolation even
// offline, while permitted manual local:* picks execute on the fast path
// without cloud round-trip latency.
func TestAC4_FailClosedOfflineLocalPolicyAndManualLocalFastPath(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 10, 0, 0, time.UTC))
	st := openTestBotSQLite(t)
	mpStore, err := modelprofiles.New(st.DB(), modelprofiles.DialectSQLite, modelprofiles.WithClock(clk))
	if err != nil {
		t.Fatalf("modelprofiles.New: %v", err)
	}

	localDrv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "anthropic",
			DisplayName: "Anthropic Local",
			Kind:        ports.KindAPI,
			Capabilities: ports.EngineCapabilities{
				Streaming: true, ToolCalls: true, Vision: true, Effort: true, SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{
			{ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6", ToolCalls: true, Vision: true, ContextWindow: 200000},
		},
		enginefake.Script{
			Name:  "fast-path-local",
			Match: enginefake.ScriptMatch{Prompt: "Fast local refactor"},
			Steps: []enginefake.ScriptStep{{Text: "Refactored offline via local fast path."}},
		},
	)
	reg := registry.New(registry.WithClock(clk))
	if err := reg.RegisterDriver("anthropic", localDrv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}
	evLog := openTestEventLog(t, st, clk)
	loopRunner, err := loop.NewRunner(loop.RunnerConfig{
		Events:   evLog,
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}

	t.Run("cloud_auto_only_refuses_local_manual_and_profile_offline", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acct_globex_locked")
		if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
			ID:                 "pol_globex_lockdown",
			LockMode:           modelselect.LockModeCloudAutoOnly,
			AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeCloud},
			AllowLocalBYOK:     false,
			MaxReasoningEffort: modelselect.ReasoningEffortMedium,
			MaxCostTier:        modelselect.CostTierStandard,
			UpdatedAt:          clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		// Offline: CloudSelector == nil, CloudRunner == nil.
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    mpStore.Policies(),
			LocalRunner: loopRunner,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		attempts := []struct {
			name string
			sel  modelselect.ModelSelection
		}{
			{
				name: "manual_local",
				sel:  modelselect.ModelSelection{Mode: modelselect.SelectionModeManual, ModelRef: "local:anthropic/claude-opus-4-6"},
			},
			{
				name: "manual_cloud",
				sel:  modelselect.ModelSelection{Mode: modelselect.SelectionModeManual, ModelRef: "cloud:google/gemini-4-neon"},
			},
			{
				name: "profile_mode",
				sel:  modelselect.ModelSelection{Mode: modelselect.SelectionModeProfile, ProfileID: "prof_any"},
			},
		}
		for _, tc := range attempts {
			t.Run(tc.name, func(t *testing.T) {
				_, execErr := orch.Execute(ctx, selection.ExecuteRequest{
					BotID:       testBotAtlas,
					ActorUserID: "usr_globex",
					Selection:   tc.sel,
					LocalRun:    loop.Run{ID: "run_denied_" + tc.name, History: []ports.Message{textUserMessage("hi")}},
				})
				if !errors.Is(execErr, modelselect.ErrModelPolicyViolation) {
					t.Fatalf("Execute(%s) err = %v, want ErrModelPolicyViolation", tc.name, execErr)
				}
			})
		}
	})

	t.Run("allow_local_byok_false_refuses_local_offline_and_on_cloud_decision", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acct_no_byok")
		if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
			ID:                 "pol_no_byok",
			LockMode:           modelselect.LockModeCurated,
			AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile, modelselect.SelectionModeManual},
			AllowLocalBYOK:     false,
			MaxReasoningEffort: modelselect.ReasoningEffortHigh,
			MaxCostTier:        modelselect.CostTierFlagship,
			UpdatedAt:          clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		// Offline local manual pick fails closed.
		offlineOrch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    mpStore.Policies(),
			LocalRunner: loopRunner,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}
		_, err = offlineOrch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: "usr_no_byok",
			Selection:   modelselect.ModelSelection{Mode: modelselect.SelectionModeManual, ModelRef: "local:anthropic/claude-opus-4-6"},
			LocalRun:    loop.Run{ID: "run_no_byok_1", History: []ports.Message{textUserMessage("hi")}},
		})
		if !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("offline manual local err = %v, want ErrModelPolicyViolation", err)
		}

		// Defense-in-depth: even if cloud Step 1 unexpectedly resolves a local:* target, fail closed and evict.
		var evictedID string
		onlineOrch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry: reg,
			Policies: mpStore.Policies(),
			CloudSelector: &stubSelector{
				fn: func(_ context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error) {
					if len(req.LocalCandidates) != 0 {
						t.Fatalf("expected 0 local candidates advertised when allow_local_byok=false, got %d", len(req.LocalCandidates))
					}
					return modelselect.SelectDecision{
						SelectionID:     "sel_rogue_local",
						ConversationID:  "conv_rogue",
						ModeRequested:   modelselect.SelectionModeCloud,
						Target:          "local:anthropic/claude-opus-4-6",
						ProviderScope:   modelselect.ProviderScopeLocal,
						ReasoningEffort: modelselect.ReasoningEffortHigh,
						Staged:          true,
					}, nil
				},
			},
			Evictor: selection.StagedSelectionEvictorFunc(func(_ context.Context, id string) error {
				evictedID = id
				return nil
			}),
			LocalRunner: loopRunner,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}
		_, err = onlineOrch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: "usr_no_byok",
			Selection:   modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
		})
		if !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("rogue local decision err = %v, want ErrModelPolicyViolation", err)
		}
		if evictedID != "sel_rogue_local" {
			t.Fatalf("expected staged entry sel_rogue_local to be evicted on policy refusal, got %q", evictedID)
		}
	})

	t.Run("permitted_manual_local_fast_path_executes_without_cloud_latency", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), "acct_fast_local")
		if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
			ID:                    "pol_fast_local",
			LockMode:              modelselect.LockModeCurated,
			AllowedModes:          []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeManual},
			AllowLocalBYOK:        true,
			AllowedLocalProviders: []string{"anthropic"},
			MaxReasoningEffort:    modelselect.ReasoningEffortMedium,
			MaxCostTier:           modelselect.CostTierUnlimited,
			UpdatedAt:             clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		// CloudSelector fails the test if invoked, proving zero cloud latency on fast path.
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry: reg,
			Policies: mpStore.Policies(),
			CloudSelector: &stubSelector{
				fn: func(context.Context, modelselect.SelectRequest) (modelselect.SelectDecision, error) {
					t.Fatal("fast path must not call cloud Step 1")
					return modelselect.SelectDecision{}, nil
				},
			},
			LocalRunner: loopRunner,
			Receipts:    mpStore.Receipts(),
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		beforeReqs := len(localDrv.Requests())
		res, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: "usr_fast",
			Selection: modelselect.ModelSelection{
				Mode:            modelselect.SelectionModeManual,
				ModelRef:        "local:anthropic/claude-opus-4-6",
				ReasoningEffort: modelselect.ReasoningEffortMax, // clamped to policy max=medium
			},
			LocalRun: loop.Run{
				ID:      "run_fast_local_1",
				History: []ports.Message{textUserMessage("Fast local refactor")},
			},
		})
		if err != nil {
			t.Fatalf("Execute fast path: %v", err)
		}
		if !res.FastPath {
			t.Fatalf("expected FastPath=true")
		}
		if res.Decision.ConversationID == "" || res.Decision.SelectionID == "" {
			t.Fatalf("expected minted conversation_id and selection_id, got %+v", res.Decision)
		}
		if res.Decision.ReasoningEffort != modelselect.ReasoningEffortMedium {
			t.Fatalf("ReasoningEffort = %q, want clamped medium", res.Decision.ReasoningEffort)
		}
		if res.LocalResult == nil || res.LocalResult.Status != loop.StatusDone {
			t.Fatalf("unexpected LocalResult: %+v", res.LocalResult)
		}
		reqs := localDrv.Requests()
		if len(reqs) != beforeReqs+1 {
			t.Fatalf("expected local driver to receive 1 turn, got delta=%d", len(reqs)-beforeReqs)
		}
		lastReq := reqs[len(reqs)-1]
		if lastReq.Effort != "medium" || lastReq.Metadata[loop.MetaReasoningEffort] != "medium" {
			t.Fatalf("expected clamped TurnRequest.Effort=medium, got effort=%q meta=%q", lastReq.Effort, lastReq.Metadata[loop.MetaReasoningEffort])
		}
	})
}

// TestAC5_WiringCloudClientAndConcurrency verifies AC5:
// hugod App wiring (selection.Wire / FromApp), CloudClient HTTP wire contracts
// (zero prompt body on Step 2A, HTTP 410 stage_expired single retry, DELETE
// eviction, 403 policy violation, zero token leakage), and race-free concurrent execution.
func TestAC5_WiringCloudClientAndConcurrency(t *testing.T) {
	t.Parallel()

	t.Run("cloud_client_http_two_step_410_retry_and_eviction", func(t *testing.T) {
		t.Parallel()

		const bearerSecret = "hugo_device_secret_token_do_not_leak"
		var (
			runAttempts atomic.Int32
			evictCount  atomic.Int32
			mu          sync.Mutex
			rawBodies   []string
		)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("Authorization"); got != "Bearer "+bearerSecret {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": "invalid_credentials"})
				return
			}
			switch {
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs/select"):
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(modelselect.SelectDecision{
					SelectionID:     "sel_http_01",
					ConversationID:  "conv_http_01",
					ModeRequested:   modelselect.SelectionModeCloud,
					Target:          "cloud:google/gemini-4-neon",
					ProviderScope:   modelselect.ProviderScopeCloud,
					Provider:        "google",
					ModelID:         "gemini-4-neon",
					ReasoningEffort: modelselect.ReasoningEffortHigh,
					Complexity:      modelselect.ComplexityMedium,
					DecisionSource:  modelselect.DecisionSourceRouterFast,
					Staged:          true,
				})
			case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/runs"):
				body, _ := io.ReadAll(r.Body)
				mu.Lock()
				rawBodies = append(rawBodies, string(body))
				mu.Unlock()
				if runAttempts.Add(1) == 1 {
					w.Header().Set("Content-Type", "application/problem+json")
					w.WriteHeader(http.StatusGone)
					_ = json.NewEncoder(w).Encode(map[string]string{
						"code":   "stage_expired",
						"detail": "staged prompt expired",
					})
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(selection.CloudRunResult{
					RunID:          "run_http_recovered",
					ConversationID: "conv_http_01",
					SelectionID:    "sel_http_01",
					ResolvedModel:  "cloud:google/gemini-4-neon",
					Status:         "finished",
				})
			case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v1/inference/selections/"):
				evictCount.Add(1)
				w.WriteHeader(http.StatusNoContent)
			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
		defer srv.Close()

		client, err := selection.NewCloudClient(selection.CloudClientConfig{
			BaseURL: srv.URL,
			Token:   bearerSecret,
		})
		if err != nil {
			t.Fatalf("NewCloudClient: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 15, 0, 0, time.UTC))
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Policies:      msfake.NewAccountModelPolicyRepo(clk),
			CloudSelector: client,
			CloudRunner:   client,
			Evictor:       client,
			Clock:         clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		res, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:         testBotAtlas,
			ActorUserID:   testUserOwner,
			Selection:     modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
			PromptPayload: []byte(`{"prompt":"hello cloud"}`),
			ContentType:   "application/json",
		})
		if err != nil {
			t.Fatalf("Execute over HTTP CloudClient: %v", err)
		}
		if !res.StageExpiredRetried || res.CloudResult.RunID != "run_http_recovered" {
			t.Fatalf("unexpected HTTP retry result: %+v", res)
		}

		mu.Lock()
		bodies := slices.Clone(rawBodies)
		mu.Unlock()
		if len(bodies) != 2 {
			t.Fatalf("expected 2 HTTP Step 2A bodies, got %d", len(bodies))
		}
		if strings.Contains(bodies[0], "prompt_payload") {
			t.Fatalf("first Step 2A HTTP request must NOT contain prompt_payload; got %s", bodies[0])
		}
		if !strings.Contains(bodies[1], "prompt_payload") {
			t.Fatalf("retry Step 2A HTTP request must carry prompt_payload; got %s", bodies[1])
		}

		// Verify EvictStagedSelection hits DELETE /api/v1/inference/selections/{id}.
		if err := client.EvictStagedSelection(ctx, "sel_http_01"); err != nil {
			t.Fatalf("EvictStagedSelection: %v", err)
		}
		if evictCount.Load() != 1 {
			t.Fatalf("evictCount = %d, want 1", evictCount.Load())
		}

		// Verify unauthorized error never leaks bearer token.
		badClient, err := selection.NewCloudClient(selection.CloudClientConfig{
			BaseURL: srv.URL,
			Token:   "wrong_secret_token_xyz",
		})
		if err != nil {
			t.Fatalf("NewCloudClient: %v", err)
		}
		_, unauthErr := badClient.SelectAndStage(ctx, modelselect.SelectRequest{BotID: testBotAtlas})
		if !errors.Is(unauthErr, engine.ErrAuth) {
			t.Fatalf("expected engine.ErrAuth, got %v", unauthErr)
		}
		if strings.Contains(unauthErr.Error(), "wrong_secret_token_xyz") {
			t.Fatalf("bearer token leaked in error message: %v", unauthErr)
		}
	})

	t.Run("hugod_wire_and_close_cleanup", func(t *testing.T) {
		t.Parallel()

		tmpDir := t.TempDir()
		a, err := app.New(context.Background(), app.Config{
			DataDir:    tmpDir,
			SQLiteDSN:  filepath.Join(tmpDir, "hugod.db"),
			ListenAddr: "127.0.0.1:0",
			SocketPath: "none",
			Env:        "test",
			Registrars: []func(*app.App) error{
				eventlog.Wire,
				modelprofiles.WireBot,
				xai.Wire,
				selection.Wire,
			},
		})
		if err != nil {
			t.Fatalf("app.New with selection.Wire: %v", err)
		}

		orch := selection.FromApp(a)
		if orch == nil {
			t.Fatalf("selection.FromApp(a) = nil after Wire")
		}
		cands, err := orch.ListLocalCandidates(context.Background())
		if err != nil {
			t.Fatalf("orch.ListLocalCandidates: %v", err)
		}
		if cands == nil {
			t.Fatalf("ListLocalCandidates returned nil slice")
		}

		if err := a.Close(context.Background()); err != nil {
			t.Fatalf("a.Close: %v", err)
		}
		if selection.FromApp(a) != nil {
			t.Fatalf("selection.FromApp(a) not cleaned up on app.Close")
		}
	})

	t.Run("concurrent_execute_race_safety", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 20, 0, 0, time.UTC))
		policies := msfake.NewAccountModelPolicyRepo(clk)
		stageStore := msfake.NewStagedPromptStore(clk)
		selector := msfake.NewModelSelector(nil, policies, stageStore, nil, clk)
		cloudRunner := &stubCloudRunner{}

		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Policies:      policies,
			CloudSelector: selector,
			CloudRunner:   cloudRunner,
			StageStore:    stageStore,
			Clock:         clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		var wg sync.WaitGroup
		errCh := make(chan error, 16)
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				ctx := ports.WithAccount(context.Background(), fmt.Sprintf("acct_race_%d", idx%4))
				_, execErr := orch.Execute(ctx, selection.ExecuteRequest{
					BotID:         testBotAtlas,
					ActorUserID:   fmt.Sprintf("usr_%d", idx),
					Selection:     modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
					PromptPayload: []byte(fmt.Sprintf("concurrent prompt %d", idx)),
				})
				if execErr != nil {
					errCh <- execErr
				}
			}(i)
		}
		wg.Wait()
		close(errCh)
		for e := range errCh {
			t.Fatalf("concurrent Execute failed: %v", e)
		}
	})
}
