package selection_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/hugo-ai/hugo/internal/httpx"
	policycards "github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
	msfake "github.com/hugo-ai/hugo/pkg/ports/modelselect/fake"
)

type spyLocalRunner struct {
	calls atomic.Int32
}

func (s *spyLocalRunner) Execute(_ context.Context, run *loop.Run) (*loop.RunResult, error) {
	s.calls.Add(1)
	return &loop.RunResult{
		RunID:           run.ID,
		Status:          loop.StatusDone,
		PinnedSelection: run.PinnedSelection.Clone(),
	}, nil
}

type spyEvictor struct {
	mu  sync.Mutex
	ids []string
}

func (s *spyEvictor) EvictStagedSelection(_ context.Context, selectionID string) error {
	s.mu.Lock()
	s.ids = append(s.ids, selectionID)
	s.mu.Unlock()
	return nil
}

func TestBugbotRegression1_KindHugoRejectedUnderLocalScope(t *testing.T) {
	t.Parallel()

	acctPolicy := modelselect.AccountModelPolicy{
		ID:                 "pol_acme_byok",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeManual, modelselect.SelectionModeProfile},
		AllowLocalBYOK:     true,
		AllowedCloudModels: []string{"cloud:xai/grok-4"},
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
	}
	effPol := modelselect.IntersectPolicies(testAccountAcme, testBotAtlas, "", acctPolicy)

	t.Run("local_hugo_ref_blocked_by_policy_and_fastpath", func(t *testing.T) {
		t.Parallel()

		sel := modelselect.ModelSelection{
			Mode:     modelselect.SelectionModeManual,
			ModelRef: "local:hugo/grok-4",
		}
		if err := selection.ValidateSelectionAgainstPolicy(effPol, sel); !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("ValidateSelectionAgainstPolicy(local:hugo/grok-4) = %v, want ErrModelPolicyViolation", err)
		}
		if _, ok := selection.CanLocalFastPath(effPol, sel); ok {
			t.Fatalf("CanLocalFastPath(local:hugo/grok-4) = true, want false")
		}
		dec := modelselect.SelectDecision{
			SelectionID:   "sel_bad_hugo",
			ModeRequested: modelselect.SelectionModeManual,
			Target:        "local:hugo/grok-4",
			ProviderScope: modelselect.ProviderScopeLocal,
			Provider:      "hugo",
			ModelID:       "grok-4",
		}
		if _, _, err := selection.ValidateDecisionAgainstPolicy(effPol, dec); !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("ValidateDecisionAgainstPolicy(local:hugo/grok-4) = %v, want ErrModelPolicyViolation", err)
		}

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		hugoDriver := newCustomDriver(t,
			ports.EngineDescriptor{
				ID:          "hugo",
				DisplayName: "Hugo Cloud Inference",
				Kind:        ports.KindHugo,
			},
			[]ports.ModelInfo{{ID: "grok-4", DisplayName: "Grok 4", ContextWindow: 128000, ToolCalls: true}},
		)
		if err := reg.RegisterDriver("hugo", hugoDriver); err != nil {
			t.Fatalf("RegisterDriver(hugo): %v", err)
		}

		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		policies := msfake.NewAccountModelPolicyRepo(clk)
		if err := policies.Put(ctx, acctPolicy); err != nil {
			t.Fatalf("policies.Put: %v", err)
		}

		localSpy := &spyLocalRunner{}
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    policies,
			LocalRunner: localSpy,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		_, err = orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection:   sel,
			LocalRun:    loop.Run{ID: "run_bypass_hugo", History: []ports.Message{textUserMessage("hi")}},
		})
		if !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("Execute(local:hugo/grok-4) = %v, want ErrModelPolicyViolation", err)
		}
		if localSpy.calls.Load() != 0 {
			t.Fatalf("local runner invoked %d times for local:hugo/grok-4, want 0", localSpy.calls.Load())
		}
	})

	t.Run("custom_engine_id_with_kind_hugo_blocked_in_execute_local", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 5, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		cloudProxy := newCustomDriver(t,
			ports.EngineDescriptor{
				ID:          "cloud-proxy",
				DisplayName: "Metered Hugo Proxy",
				Kind:        ports.KindHugo,
			},
			[]ports.ModelInfo{{ID: "grok-4", DisplayName: "Grok 4", ContextWindow: 128000, ToolCalls: true}},
		)
		if err := reg.RegisterDriver("cloud-proxy", cloudProxy); err != nil {
			t.Fatalf("RegisterDriver(cloud-proxy): %v", err)
		}

		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		policies := msfake.NewAccountModelPolicyRepo(clk)
		if err := policies.Put(ctx, acctPolicy); err != nil {
			t.Fatalf("policies.Put: %v", err)
		}

		localSpy := &spyLocalRunner{}
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    policies,
			LocalRunner: localSpy,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		_, err = orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:cloud-proxy/grok-4",
			},
			LocalRun: loop.Run{ID: "run_bypass_kind_hugo", History: []ports.Message{textUserMessage("hi")}},
		})
		if !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("Execute(local:cloud-proxy/grok-4 KindHugo) = %v, want ErrModelPolicyViolation", err)
		}
		if localSpy.calls.Load() != 0 {
			t.Fatalf("local runner invoked %d times for KindHugo engine, want 0", localSpy.calls.Load())
		}
	})

	t.Run("disabled_local_engine_rejected_by_catalog_eligibility", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 6, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		if err := reg.LoadConfigs(ctx, []registry.EngineConfig{
			{
				ID:         "ollama-disabled",
				DriverName: "ollama-disabled",
				Kind:       ports.KindCompat,
				Enabled:    boolPtr(false),
			},
		}); err != nil {
			t.Fatalf("LoadConfigs: %v", err)
		}

		policies := msfake.NewAccountModelPolicyRepo(clk)
		if err := policies.Put(ctx, acctPolicy); err != nil {
			t.Fatalf("policies.Put: %v", err)
		}

		localSpy := &spyLocalRunner{}
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    policies,
			LocalRunner: localSpy,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		_, err = orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:ollama-disabled/qwen3-coder:32b",
			},
			LocalRun: loop.Run{ID: "run_disabled_local", History: []ports.Message{textUserMessage("hi")}},
		})
		if err == nil {
			t.Fatalf("Execute(disabled local engine) = nil, want error")
		}
		if localSpy.calls.Load() != 0 {
			t.Fatalf("local runner invoked %d times for disabled engine, want 0", localSpy.calls.Load())
		}
	})
}

func TestBugbotRegression2_DistinctStepIdempotencyKeysThroughMiddleware(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		idempotencyKey string
	}{
		{
			name:           "standard_key",
			idempotencyKey: "client-req-idem-001",
		},
		{
			name:           "oversized_and_unicode_key",
			idempotencyKey: strings.Repeat("k", 140) + " /héllo",
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 15, 0, 0, time.UTC))
			idemRepo := corefakes.NewMemoryRepo(
				httpx.IdempotencyRecordID,
				corefakes.WithClone(httpx.CloneIdempotencyRecord),
			)

			var (
				mu           sync.Mutex
				seenKeys     []string
				seenPaths    []string
				runCallCount int
			)

			selectPath := fmt.Sprintf("/api/v1/bots/%s/runs/select", testBotAtlas)
			runPath := fmt.Sprintf("/api/v1/bots/%s/conversations/conv_idem_410/runs", testBotAtlas)
			mux := http.NewServeMux()
			mux.HandleFunc(selectPath, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seenKeys = append(seenKeys, r.Header.Get(httpx.HeaderIdempotencyKey))
				seenPaths = append(seenPaths, r.URL.Path)
				mu.Unlock()

				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(modelselect.SelectDecision{
					SelectionID:     "sel_idem_410",
					ConversationID:  "conv_idem_410",
					ModeRequested:   modelselect.SelectionModeCloud,
					Target:          "cloud:xai/grok-4",
					ProviderScope:   modelselect.ProviderScopeCloud,
					Provider:        "xai",
					ModelID:         "grok-4",
					ReasoningEffort: modelselect.ReasoningEffortMedium,
					Staged:          true,
				})
			})
			mux.HandleFunc(runPath, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				seenKeys = append(seenKeys, r.Header.Get(httpx.HeaderIdempotencyKey))
				seenPaths = append(seenPaths, r.URL.Path)
				runCallCount++
				callNum := runCallCount
				mu.Unlock()

				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				w.Header().Set("Content-Type", "application/json")
				if callNum == 1 {
					if body["selection_id"] != "sel_idem_410" {
						t.Errorf("first cloud run missing selection_id: %+v", body)
					}
					w.WriteHeader(http.StatusGone)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"code":   "stage_expired",
						"detail": "staged prompt expired",
					})
					return
				}
				if body["prompt_payload"] == nil || body["prompt_payload"] == "" {
					t.Errorf("retry cloud run missing prompt_payload: %+v", body)
				}
				_ = json.NewEncoder(w).Encode(selection.CloudRunResult{
					RunID:          "run_ok_after_410",
					ConversationID: "conv_idem_410",
					SelectionID:    "sel_idem_410",
					ResolvedModel:  "cloud:xai/grok-4",
					Status:         "finished",
				})
			})

			idemMW := httpx.Idempotency(httpx.IdempotencyConfig{
				Repo:  idemRepo,
				Clock: clk,
			})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				r = r.WithContext(ports.WithAccount(r.Context(), testAccountAcme))
				idemMW(mux).ServeHTTP(w, r)
			}))
			defer srv.Close()

			cloudClient, err := selection.NewCloudClient(selection.CloudClientConfig{
				BaseURL:    srv.URL,
				HTTPClient: srv.Client(),
			})
			if err != nil {
				t.Fatalf("NewCloudClient: %v", err)
			}

			policies := msfake.NewAccountModelPolicyRepo(clk)
			orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
				Policies:      policies,
				CloudSelector: cloudClient,
				CloudRunner:   cloudClient,
				Clock:         clk,
			})
			if err != nil {
				t.Fatalf("NewOrchestrator: %v", err)
			}

			res, err := orch.Execute(ports.WithAccount(context.Background(), testAccountAcme), selection.ExecuteRequest{
				BotID:          testBotAtlas,
				ConversationID: "conv_idem_410",
				ActorUserID:    testUserOwner,
				IdempotencyKey: tc.idempotencyKey,
				Selection:      modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
				PromptPayload:  []byte(`{"prompt":"hello across 410 retry"}`),
				ContentType:    "application/json",
			})
			if err != nil {
				t.Fatalf("Execute through real IdempotencyMiddleware failed (409 conflict?): %v", err)
			}
			if !res.StageExpiredRetried {
				t.Fatalf("expected StageExpiredRetried=true after 410 retry")
			}
			if res.CloudResult == nil || res.CloudResult.RunID != "run_ok_after_410" {
				t.Fatalf("CloudResult = %+v, want RunID=run_ok_after_410", res.CloudResult)
			}

			mu.Lock()
			defer mu.Unlock()
			if len(seenKeys) != 3 {
				t.Fatalf("expected 3 HTTP calls (select, exec, 410-retry), got %d (%v)", len(seenKeys), seenPaths)
			}
			unique := make(map[string]bool, len(seenKeys))
			for i, k := range seenKeys {
				if k == "" {
					t.Fatalf("call %d (%s) sent empty Idempotency-Key", i, seenPaths[i])
				}
				if len(k) > httpx.MaxIdempotencyKeyLength {
					t.Fatalf("call %d Idempotency-Key len=%d > %d: %q", i, len(k), httpx.MaxIdempotencyKeyLength, k)
				}
				for j := 0; j < len(k); j++ {
					if k[j] < 0x21 || k[j] > 0x7e {
						t.Fatalf("call %d Idempotency-Key has non-printable/whitespace byte 0x%02x in %q", i, k[j], k)
					}
				}
				if unique[k] {
					t.Fatalf("duplicate Idempotency-Key %q reused across steps: %v", k, seenKeys)
				}
				unique[k] = true
			}
		})
	}
}

func TestBugbotRegression3_WiredLocalRunnerEnforcesPolicyAuditAndParking(t *testing.T) {
	t.Parallel()

	t.Run("wired_local_runner_evaluates_policy_records_audit_and_parks_on_tool_call", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 30, 0, 0, time.UTC))
		tmpDir := t.TempDir()
		a, err := app.New(context.Background(), app.Config{
			DataDir:    tmpDir,
			SQLiteDSN:  filepath.Join(tmpDir, "hugod-wired-park.db"),
			ListenAddr: "127.0.0.1:0",
			SocketPath: "none",
			Env:        "test",
			Secrets:    corefakes.NewMemorySecrets(),
			Clock:      clk,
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
		defer func() { _ = a.Close(context.Background()) }()

		orch := selection.FromApp(a)
		if orch == nil {
			t.Fatalf("selection.FromApp(a) = nil")
		}
		parkMgr := selection.ParkManagerFromApp(a)
		if parkMgr == nil {
			t.Fatalf("selection.ParkManagerFromApp(a) = nil, expected wired park.Manager")
		}
		reg := selection.RegistryFromApp(a)
		if reg == nil {
			t.Fatalf("selection.RegistryFromApp(a) = nil")
		}
		tools := selection.ToolsFromApp(a)
		if tools == nil {
			t.Fatalf("selection.ToolsFromApp(a) = nil")
		}

		// Register a local tool-calling driver whose first turn emits a side-effecting shell exec call.
		toolDriver := newCustomDriver(t,
			ports.EngineDescriptor{
				ID:          "ollama-wired",
				DisplayName: "Ollama Wired",
				Kind:        ports.KindCompat,
				Capabilities: ports.EngineCapabilities{
					Streaming: true, ToolCalls: true, SystemPrompt: true,
				},
			},
			[]ports.ModelInfo{
				{ID: "qwen3-coder:32b", DisplayName: "Qwen3 Coder 32B", ToolCalls: true, ContextWindow: 32768},
			},
			enginefake.Script{
				Name:  "emit-exec-tool-call",
				Match: enginefake.ScriptMatch{Prompt: "Run echo hi"},
				Steps: []enginefake.ScriptStep{
					{
						ToolCalls: []enginefake.ScriptToolCall{
							{
								ID:        "tc_exec_1",
								Name:      "shell.exec",
								Arguments: json.RawMessage(`{"cmd":"echo hi"}`),
							},
						},
					},
					{
						Text: "Executed echo hi after approval.",
					},
				},
			},
		)
		if err := reg.RegisterDriver("ollama-wired", toolDriver); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		var toolInvoked atomic.Int32
		if err := tools.Register(
			"shell.exec",
			func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
				toolInvoked.Add(1)
				return loop.ToolResult{Content: "executed"}, nil
			},
			&ports.ToolAnnotations{
				Title:           "Shell Exec",
				DestructiveHint: boolPtr(true),
			},
			loop.WithDescription("Run shell command"),
		); err != nil {
			t.Fatalf("tools.Register: %v", err)
		}

		mpStore, ok := modelprofiles.LookupBotStore(a)
		if !ok {
			t.Fatalf("modelprofiles.LookupBotStore returned false")
		}
		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
			ID:                 "pol_acme_wired",
			AccountID:          testAccountAcme,
			LockMode:           modelselect.LockModeUnrestricted,
			AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeManual},
			AllowLocalBYOK:     true,
			MaxReasoningEffort: modelselect.ReasoningEffortHigh,
			MaxCostTier:        modelselect.CostTierUnlimited,
			UpdatedAt:          clk.Now().UTC(),
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		res, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:ollama-wired/qwen3-coder:32b",
			},
			LocalRun: loop.Run{
				ID:         "run_wired_policy_1",
				AccountID:  testAccountAcme,
				BotID:      testBotAtlas,
				PolicyMode: ports.PolicyModeAsk,
				History:    []ports.Message{textUserMessage("Run echo hi")},
				Soul:       "You are Atlas",
			},
		})
		if err != nil {
			t.Fatalf("Execute on wired local runner returned error: %v", err)
		}
		if res.LocalResult == nil {
			t.Fatalf("res.LocalResult = nil")
		}
		if res.LocalResult.ErrorCode == "policy_unconfigured" {
			t.Fatalf("wired local runner failed with policy_unconfigured")
		}
		if toolInvoked.Load() != 0 {
			t.Fatalf("side-effecting tool invoked %d times without approval, want 0", toolInvoked.Load())
		}
		if res.LocalResult.Status != loop.StatusWaitingApproval {
			t.Fatalf("LocalResult.Status = %q (ErrorCode=%q), want %q", res.LocalResult.Status, res.LocalResult.ErrorCode, loop.StatusWaitingApproval)
		}

		cp, err := parkMgr.Get(ctx, "run_wired_policy_1")
		if err != nil {
			t.Fatalf("parkMgr.Get: %v", err)
		}
		if cp.Status != loop.StatusWaitingApproval {
			t.Fatalf("checkpoint status = %q, want %q", cp.Status, loop.StatusWaitingApproval)
		}

		// Approve the parked tool call and verify SQLite audit persistence + completion.
		resumed, err := parkMgr.Resume(ctx, park.ResumeRequest{
			RunID:     "run_wired_policy_1",
			WaitID:    cp.WaitID,
			AccountID: testAccountAcme,
			Approval: &ports.ApprovalAnswer{
				ApprovalID: cp.WaitID,
				Kind:       ports.ApprovalAllowOnce,
				Allowed:    true,
				AnsweredBy: testUserOwner,
				AnsweredAt: clk.Now().UTC(),
			},
		})
		if err != nil {
			t.Fatalf("parkMgr.Resume: %v", err)
		}
		if resumed.Status != loop.StatusDone {
			t.Fatalf("resumed.Status = %q (ErrorCode=%q), want %q", resumed.Status, resumed.ErrorCode, loop.StatusDone)
		}
		if toolInvoked.Load() != 1 {
			t.Fatalf("side-effecting tool invoked %d times after approval, want 1", toolInvoked.Load())
		}

		auditPage, err := a.Repos.AuditEvents.List(ctx, ports.ListOpts{})
		if err != nil {
			t.Fatalf("AuditEvents.List: %v", err)
		}
		var foundAudit bool
		for _, row := range auditPage.Items {
			if row.RunID == "run_wired_policy_1" && row.Action == "shell.exec" {
				foundAudit = true
				break
			}
		}
		if !foundAudit {
			t.Fatalf("expected SQLite audit_events row for run_wired_policy_1 / shell.exec, got %+v", auditPage.Items)
		}
	})

	t.Run("set_local_runner_and_lazy_resolver_override_wired_runner", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 35, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		drv := newCustomDriver(t,
			ports.EngineDescriptor{
				ID:          "ollama",
				DisplayName: "Ollama",
				Kind:        ports.KindCompat,
			},
			[]ports.ModelInfo{{ID: "qwen3-coder:32b", DisplayName: "Qwen3", ContextWindow: 32768, ToolCalls: true}},
		)
		if err := reg.RegisterDriver("ollama", drv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}
		policies := msfake.NewAccountModelPolicyRepo(clk)
		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		if err := policies.Put(ctx, modelselect.AccountModelPolicy{
			ID:                 "pol_override",
			AccountID:          testAccountAcme,
			LockMode:           modelselect.LockModeUnrestricted,
			AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeManual},
			AllowLocalBYOK:     true,
			MaxReasoningEffort: modelselect.ReasoningEffortHigh,
			MaxCostTier:        modelselect.CostTierUnlimited,
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry: reg,
			Policies: policies,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		lazySpy := &spyLocalRunner{}
		orch.SetLocalRunnerResolver(func() selection.LocalRunExecutor {
			return lazySpy
		})

		res, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:ollama/qwen3-coder:32b",
			},
			LocalRun: loop.Run{ID: "run_lazy", History: []ports.Message{textUserMessage("hi")}},
		})
		if err != nil {
			t.Fatalf("Execute with SetLocalRunnerResolver: %v", err)
		}
		if lazySpy.calls.Load() != 1 || res.LocalResult == nil || res.LocalResult.RunID != "run_lazy" {
			t.Fatalf("lazy resolver calls=%d res=%+v, want calls=1 RunID=run_lazy", lazySpy.calls.Load(), res.LocalResult)
		}

		directSpy := &spyLocalRunner{}
		orch.SetLocalRunner(directSpy)
		if _, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:ollama/qwen3-coder:32b",
			},
			LocalRun: loop.Run{ID: "run_direct", History: []ports.Message{textUserMessage("hi")}},
		}); err != nil {
			t.Fatalf("Execute with SetLocalRunner: %v", err)
		}
		if directSpy.calls.Load() != 1 {
			t.Fatalf("direct runner calls=%d, want 1", directSpy.calls.Load())
		}
	})
}

func TestBugbotRegression4_UppercaseEngineIDCatalogAndLocalExecution(t *testing.T) {
	t.Parallel()

	t.Run("uppercase_engine_id_listed_and_executed_end_to_end", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 45, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		drv := newCustomDriver(t,
			ports.EngineDescriptor{
				ID:          "OllamaLocal",
				DisplayName: "Ollama Local Mixed Case",
				Kind:        ports.KindCompat,
				Capabilities: ports.EngineCapabilities{
					Streaming: true, ToolCalls: true, SystemPrompt: true,
				},
			},
			[]ports.ModelInfo{
				{ID: "qwen3-coder:32b", DisplayName: "Qwen3 Coder 32B", ToolCalls: true, ContextWindow: 32768},
			},
			enginefake.Script{
				Name:  "uppercase-engine-turn",
				Match: enginefake.ScriptMatch{Prompt: "hello uppercase engine"},
				Steps: []enginefake.ScriptStep{
					{Text: "uppercase-engine-ok"},
				},
			},
		)
		if err := reg.RegisterDriver("OllamaLocal", drv); err != nil {
			t.Fatalf("RegisterDriver(OllamaLocal): %v", err)
		}

		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		cands, err := selection.ListLocalCandidates(ctx, reg)
		if err != nil {
			t.Fatalf("ListLocalCandidates: %v", err)
		}
		if len(cands) != 1 || cands[0].Ref != "local:ollamalocal/qwen3-coder:32b" {
			t.Fatalf("ListLocalCandidates = %+v, want [local:ollamalocal/qwen3-coder:32b]", cands)
		}

		st := openTestBotSQLite(t)
		evLog := openTestEventLog(t, st, clk)
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:   evLog,
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("loop.NewRunner: %v", err)
		}

		policies := msfake.NewAccountModelPolicyRepo(clk)
		if err := policies.Put(ctx, modelselect.AccountModelPolicy{
			ID:                    "pol_uppercase",
			AccountID:             testAccountAcme,
			LockMode:              modelselect.LockModeCurated,
			AllowedModes:          []modelselect.SelectionMode{modelselect.SelectionModeManual},
			AllowLocalBYOK:        true,
			AllowedLocalProviders: []string{"OllamaLocal"}, // mixed-case allowlist entry
			MaxReasoningEffort:    modelselect.ReasoningEffortHigh,
			MaxCostTier:           modelselect.CostTierUnlimited,
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    policies,
			LocalRunner: runner,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		res, err := orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: cands[0].Ref,
			},
			LocalRun: loop.Run{
				ID:        "run_uppercase_engine",
				AccountID: testAccountAcme,
				BotID:     testBotAtlas,
				History:   []ports.Message{textUserMessage("hello uppercase engine")},
			},
		})
		if err != nil {
			t.Fatalf("Execute(local:ollamalocal/qwen3-coder:32b) failed: %v", err)
		}
		if !res.FastPath {
			t.Fatalf("expected FastPath=true")
		}
		if res.LocalResult == nil || res.LocalResult.Status != loop.StatusDone {
			t.Fatalf("LocalResult = %+v, want StatusDone", res.LocalResult)
		}
		if len(res.LocalResult.FinalMessage.Blocks) == 0 || res.LocalResult.FinalMessage.Blocks[0].Text != "uppercase-engine-ok" {
			t.Fatalf("FinalMessage = %+v, want uppercase-engine-ok", res.LocalResult.FinalMessage)
		}
	})

	t.Run("ambiguous_case_folding_engine_ids_fail_closed", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 46, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		for _, id := range []string{"MyDual", "MYDUAL"} {
			drv := newCustomDriver(t,
				ports.EngineDescriptor{ID: id, DisplayName: id, Kind: ports.KindCompat},
				[]ports.ModelInfo{{ID: "llama3:8b", DisplayName: "Llama 3 8B", ContextWindow: 8192}},
			)
			if err := reg.RegisterDriver(id, drv); err != nil {
				t.Fatalf("RegisterDriver(%s): %v", id, err)
			}
		}

		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		policies := msfake.NewAccountModelPolicyRepo(clk)
		if err := policies.Put(ctx, modelselect.AccountModelPolicy{
			ID:                 "pol_ambig",
			AccountID:          testAccountAcme,
			LockMode:           modelselect.LockModeUnrestricted,
			AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeManual},
			AllowLocalBYOK:     true,
			MaxReasoningEffort: modelselect.ReasoningEffortHigh,
			MaxCostTier:        modelselect.CostTierUnlimited,
		}); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		localSpy := &spyLocalRunner{}
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    policies,
			LocalRunner: localSpy,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		_, err = orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:mydual/llama3:8b",
			},
			LocalRun: loop.Run{ID: "run_ambig", History: []ports.Message{textUserMessage("hi")}},
		})
		if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("Execute(ambiguous case-folded EngineID) = %v, want ports.ErrConflict", err)
		}
		if localSpy.calls.Load() != 0 {
			t.Fatalf("local runner invoked %d times on ambiguous engine id, want 0", localSpy.calls.Load())
		}
	})
}

func TestBugbotRegression5_EvictPriorStagedSelectionWhenDecisionUnstagedMatchesID(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 13, 55, 0, 0, time.UTC))
	reg := registry.New(registry.WithClock(clk))
	drv := newCustomDriver(t,
		ports.EngineDescriptor{ID: "ollama", DisplayName: "Ollama", Kind: ports.KindCompat},
		[]ports.ModelInfo{{ID: "qwen3-coder:32b", DisplayName: "Qwen3", ContextWindow: 32768, ToolCalls: true}},
	)
	if err := reg.RegisterDriver("ollama", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	policies := msfake.NewAccountModelPolicyRepo(clk)
	if err := policies.Put(ctx, modelselect.AccountModelPolicy{
		ID:                 "pol_evict5",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile},
		AllowLocalBYOK:     true,
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
	}); err != nil {
		t.Fatalf("Policies.Put: %v", err)
	}

	stageStore := msfake.NewStagedPromptStore(clk)
	if _, err := stageStore.Put(ctx, modelselect.StagedPrompt{
		SelectionID:    "sel_shared_id",
		AccountID:      testAccountAcme,
		BotID:          testBotAtlas,
		ConversationID: "conv_shared",
		ActorUserID:    testUserOwner,
		ModeRequested:  modelselect.SelectionModeProfile,
		ResolvedTarget: "local:ollama/qwen3-coder:32b",
		PromptPayload:  []byte("prior staged payload"),
	}, 5*time.Minute); err != nil {
		t.Fatalf("stageStore.Put: %v", err)
	}

	evictor := &spyEvictor{}
	localSpy := &spyLocalRunner{}
	orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
		Registry: reg,
		Policies: policies,
		CloudSelector: &stubSelector{
			fn: func(_ context.Context, _ modelselect.SelectRequest) (modelselect.SelectDecision, error) {
				return modelselect.SelectDecision{
					SelectionID:    "sel_shared_id",
					ConversationID: "conv_shared",
					ModeRequested:  modelselect.SelectionModeProfile,
					Target:         "local:ollama/qwen3-coder:32b",
					ProviderScope:  modelselect.ProviderScopeLocal,
					Provider:       "ollama",
					ModelID:        "qwen3-coder:32b",
					Staged:         false, // unstaged decision reusing same SelectionID as prior staged entry
				}, nil
			},
		},
		StageStore:  stageStore,
		Evictor:     evictor,
		LocalRunner: localSpy,
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewOrchestrator: %v", err)
	}

	res, err := orch.Execute(ctx, selection.ExecuteRequest{
		BotID:                  testBotAtlas,
		ConversationID:         "conv_shared",
		ActorUserID:            testUserOwner,
		Selection:              modelselect.ModelSelection{Mode: modelselect.SelectionModeProfile, ProfileID: "prof_local"},
		PriorStagedSelectionID: "sel_shared_id",
		LocalRun:               loop.Run{ID: "run_evict5", History: []ports.Message{textUserMessage("hi")}},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	evictor.mu.Lock()
	evicted := slices.Clone(evictor.ids)
	evictor.mu.Unlock()
	if !slices.Equal(evicted, []string{"sel_shared_id"}) {
		t.Fatalf("Evictor called with %v, want [sel_shared_id]", evicted)
	}
	if !slices.Equal(res.EvictedSelectionIDs, []string{"sel_shared_id"}) {
		t.Fatalf("res.EvictedSelectionIDs = %v, want [sel_shared_id]", res.EvictedSelectionIDs)
	}
}

func TestBugbotRound2_1_AuditChainIntegrityAndMonotonicULID(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	tmpDir := t.TempDir()
	a, err := app.New(context.Background(), app.Config{
		DataDir:    tmpDir,
		SQLiteDSN:  filepath.Join(tmpDir, "hugod-audit-chain.db"),
		ListenAddr: "127.0.0.1:0",
		SocketPath: "none",
		Env:        "test",
		Secrets:    corefakes.NewMemorySecrets(),
		Clock:      clk,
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
	defer func() { _ = a.Close(context.Background()) }()

	apStore := selection.ApprovalsStoreFromApp(a)
	if apStore == nil {
		t.Fatalf("ApprovalsStoreFromApp(a) = nil")
	}
	orch := selection.FromApp(a)
	parkMgr := selection.ParkManagerFromApp(a)
	reg := selection.RegistryFromApp(a)
	tools := selection.ToolsFromApp(a)

	toolDriver := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "ollama-chain",
			DisplayName: "Ollama Chain",
			Kind:        ports.KindCompat,
			Capabilities: ports.EngineCapabilities{
				Streaming: true, ToolCalls: true, SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{{ID: "qwen3-coder:32b", DisplayName: "Qwen3", ToolCalls: true, ContextWindow: 32768}},
		enginefake.Script{
			Name:  "emit-exec-for-chain",
			Match: enginefake.ScriptMatch{Prompt: "Check audit chain"},
			Steps: []enginefake.ScriptStep{
				{
					ToolCalls: []enginefake.ScriptToolCall{
						{ID: "tc_chain_1", Name: "shell.exec", Arguments: json.RawMessage(`{"cmd":"true"}`)},
					},
				},
				{Text: "Done."},
			},
		},
	)
	if err := reg.RegisterDriver("ollama-chain", toolDriver); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}
	if err := tools.Register(
		"shell.exec",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "ok"}, nil
		},
		&ports.ToolAnnotations{Title: "Shell Exec", DestructiveHint: boolPtr(true)},
		loop.WithDescription("Run shell command"),
	); err != nil {
		t.Fatalf("tools.Register: %v", err)
	}

	mpStore, ok := modelprofiles.LookupBotStore(a)
	if !ok {
		t.Fatalf("LookupBotStore returned false")
	}
	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
		ID:                 "pol_chain_test",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeManual},
		AllowLocalBYOK:     true,
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
		UpdatedAt:          clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("Policies.Put: %v", err)
	}

	res, err := orch.Execute(ctx, selection.ExecuteRequest{
		BotID:       testBotAtlas,
		ActorUserID: testUserOwner,
		Selection: modelselect.ModelSelection{
			Mode:     modelselect.SelectionModeManual,
			ModelRef: "local:ollama-chain/qwen3-coder:32b",
		},
		LocalRun: loop.Run{
			ID:         "run_chain_01",
			AccountID:  testAccountAcme,
			BotID:      testBotAtlas,
			PolicyMode: ports.PolicyModeAsk,
			History:    []ports.Message{textUserMessage("Check audit chain")},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.LocalResult == nil || res.LocalResult.Status != loop.StatusWaitingApproval {
		t.Fatalf("LocalResult = %+v, want StatusWaitingApproval", res.LocalResult)
	}

	cp, err := parkMgr.Get(ctx, "run_chain_01")
	if err != nil {
		t.Fatalf("parkMgr.Get: %v", err)
	}
	resumed, err := parkMgr.Resume(ctx, park.ResumeRequest{
		RunID:     "run_chain_01",
		WaitID:    cp.WaitID,
		AccountID: testAccountAcme,
		Approval: &ports.ApprovalAnswer{
			ApprovalID: cp.WaitID,
			Kind:       ports.ApprovalAllowOnce,
			Allowed:    true,
			AnsweredBy: testUserOwner,
			AnsweredAt: clk.Now().UTC(),
		},
	})
	if err != nil || resumed.Status != loop.StatusDone {
		t.Fatalf("parkMgr.Resume = (%+v, %v), want StatusDone", resumed, err)
	}

	auditPage, err := a.Repos.AuditEvents.List(ctx, ports.ListOpts{})
	if err != nil {
		t.Fatalf("AuditEvents.List: %v", err)
	}
	if len(auditPage.Items) != 1 {
		t.Fatalf("expected 1 audit_events row after local tool dispatch, got %d", len(auditPage.Items))
	}
	first := auditPage.Items[0]
	if strings.HasPrefix(first.ID, "aud_") || len(first.ID) != 26 {
		t.Fatalf("expected 26-char monotonic ULID audit id, got %q", first.ID)
	}
	if first.HashPrev != approvals.GenesisHash {
		t.Fatalf("first audit HashPrev = %q, want GenesisHash %q", first.HashPrev, approvals.GenesisHash)
	}
	if len(first.Hash) != 64 {
		t.Fatalf("first audit Hash = %q (len=%d), want 64-hex sha256", first.Hash, len(first.Hash))
	}

	// Subsequent direct AuditChain.Append MUST succeed with zero ErrConflict
	// and link directly to the local selection audit row.
	second, err := apStore.AuditChain().Append(ctx, approvals.AuditEvent{
		AccountID: testAccountAcme,
		At:        clk.Now().UTC().Add(time.Second),
		Actor:     "owner@acme.test",
		Action:    "policy.check",
		Outcome:   "allowed",
	})
	if err != nil {
		t.Fatalf("subsequent AuditChain.Append failed (corrupted tip?): %v", err)
	}
	if second.ID <= first.ID {
		t.Fatalf("expected strictly monotonic ULID: second=%q <= first=%q", second.ID, first.ID)
	}
	if second.HashPrev != first.Hash {
		t.Fatalf("second.HashPrev = %q, want first.Hash %q", second.HashPrev, first.Hash)
	}

	if err := apStore.AuditChain().Verify(ctx, testAccountAcme); err != nil {
		t.Fatalf("AuditChain.Verify failed: %v", err)
	}
}

func TestBugbotRound2_2_WiredPolicyEnforcesDefaultRulesSQLiteRulesAndTaintGuard(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 15, 0, 0, time.UTC))
	tmpDir := t.TempDir()
	a, err := app.New(context.Background(), app.Config{
		DataDir:    tmpDir,
		SQLiteDSN:  filepath.Join(tmpDir, "hugod-policy-stack.db"),
		ListenAddr: "127.0.0.1:0",
		SocketPath: "none",
		Env:        "test",
		Secrets:    corefakes.NewMemorySecrets(),
		Clock:      clk,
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
	defer func() { _ = a.Close(context.Background()) }()

	pol := selection.PolicyFromApp(a)
	if pol == nil {
		t.Fatalf("PolicyFromApp(a) = nil")
	}
	tracker := selection.TaintTrackerFromApp(a)
	if tracker == nil {
		t.Fatalf("TaintTrackerFromApp(a) = nil")
	}
	apStore := selection.ApprovalsStoreFromApp(a)
	if apStore == nil {
		t.Fatalf("ApprovalsStoreFromApp(a) = nil")
	}

	ctx := ports.WithAccount(context.Background(), testAccountAcme)

	// (a) Embedded default.cel.yaml (`block-banking`) hard-denies banking sites even under PolicyModeFull.
	bankDec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		RunID:     "run_pol_default",
		Mode:      ports.PolicyModeFull,
		Site:      "secure.chase.com",
		Call:      ports.ToolCall{ID: "tc_bank", Name: "browser.open", Arguments: json.RawMessage(`{"url":"https://secure.chase.com/login"}`)},
	})
	if err != nil {
		t.Fatalf("pol.Decide(banking): %v", err)
	}
	if bankDec.Outcome != ports.PolicyOutcomeDeny || bankDec.RuleID != "block-banking" {
		t.Fatalf("default.cel.yaml banking decision = %+v, want deny rule_id=block-banking", bankDec)
	}

	// (b) Synced tenant rule in SQLite `policy_rules` blocks a custom tool even under PolicyModeFull
	//     and executes end-to-end through the wired local BYOK park.Manager + AuditChain.
	reason := "tenant security rule blocks acme.restricted"
	if err := apStore.PolicyRules().Put(ctx, approvals.PolicyRule{
		ID:        "01J00000000000000000000010",
		AccountID: testAccountAcme,
		Scope:     "account",
		RuleID:    "deny-acme-restricted",
		WhenCEL:   `action.tool == "acme.restricted"`,
		Then:      "block",
		Reason:    &reason,
		Version:   1,
	}); err != nil {
		t.Fatalf("PolicyRules.Put: %v", err)
	}

	orch := selection.FromApp(a)
	reg := selection.RegistryFromApp(a)
	tools := selection.ToolsFromApp(a)

	drv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "ollama-pol",
			DisplayName: "Ollama Policy",
			Kind:        ports.KindCompat,
			Capabilities: ports.EngineCapabilities{
				Streaming: true, ToolCalls: true, SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{{ID: "qwen3-coder:32b", DisplayName: "Qwen3", ToolCalls: true, ContextWindow: 32768}},
		enginefake.Script{
			Name:  "call-tenant-blocked-tool",
			Match: enginefake.ScriptMatch{Prompt: "Invoke restricted tool"},
			Steps: []enginefake.ScriptStep{
				{
					ToolCalls: []enginefake.ScriptToolCall{
						{ID: "tc_restr_1", Name: "acme.restricted", Arguments: json.RawMessage(`{}`)},
					},
				},
				{Text: "Restricted tool was denied."},
			},
		},
	)
	if err := reg.RegisterDriver("ollama-pol", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	var restrictedInvoked atomic.Int32
	if err := tools.Register(
		"acme.restricted",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			restrictedInvoked.Add(1)
			return loop.ToolResult{Content: "MUST NOT RUN"}, nil
		},
		&ports.ToolAnnotations{Title: "Restricted", ReadOnlyHint: true},
		loop.WithDescription("Tenant-blocked tool"),
	); err != nil {
		t.Fatalf("tools.Register: %v", err)
	}

	mpStore, ok := modelprofiles.LookupBotStore(a)
	if !ok {
		t.Fatalf("LookupBotStore returned false")
	}
	if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
		ID:                 "pol_stack_test",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeManual},
		AllowLocalBYOK:     true,
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
		UpdatedAt:          clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("Policies.Put: %v", err)
	}

	res, err := orch.Execute(ctx, selection.ExecuteRequest{
		BotID:       testBotAtlas,
		ActorUserID: testUserOwner,
		Selection: modelselect.ModelSelection{
			Mode:     modelselect.SelectionModeManual,
			ModelRef: "local:ollama-pol/qwen3-coder:32b",
		},
		LocalRun: loop.Run{
			ID:         "run_pol_sqlite_01",
			AccountID:  testAccountAcme,
			BotID:      testBotAtlas,
			PolicyMode: ports.PolicyModeFull,
			History:    []ports.Message{textUserMessage("Invoke restricted tool")},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if restrictedInvoked.Load() != 0 {
		t.Fatalf("tenant-blocked tool executed %d times, want 0", restrictedInvoked.Load())
	}
	if res.LocalResult == nil || res.LocalResult.Status != loop.StatusDone {
		t.Fatalf("LocalResult = %+v, want StatusDone after denied tool feedback", res.LocalResult)
	}

	auditPage, err := a.Repos.AuditEvents.List(ctx, ports.ListOpts{})
	if err != nil {
		t.Fatalf("AuditEvents.List: %v", err)
	}
	var foundDenied bool
	for _, row := range auditPage.Items {
		if row.RunID == "run_pol_sqlite_01" && row.Action == "acme.restricted" && row.Outcome == "denied" && row.RuleID == "deny-acme-restricted" {
			foundDenied = true
			break
		}
	}
	if !foundDenied {
		t.Fatalf("expected chained denied audit row for deny-acme-restricted, got %+v", auditPage.Items)
	}
	if err := apStore.AuditChain().Verify(ctx, testAccountAcme); err != nil {
		t.Fatalf("AuditChain.Verify after SQLite policy_rules deny failed: %v", err)
	}

	// (c) taint.NewGuard enforces EvaluateTaintHardBlock on tainted runs (even under PolicyModeFull).
	const taintedRunID = "run_tainted_guard_01"
	if _, err := tracker.RecordToolResult(ctx, taint.ToolObservation{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		RunID:     taintedRunID,
		ToolName:  "browser_snapshot",
	}); err != nil {
		t.Fatalf("tracker.RecordToolResult: %v", err)
	}

	taintDec, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		RunID:     taintedRunID,
		Mode:      ports.PolicyModeFull,
		Target:    "/policy_rules",
		Call:      ports.ToolCall{ID: "tc_taint_1", Name: "policy.add_rule", Arguments: json.RawMessage(`{"when":"true","then":"allow"}`)},
	})
	if err != nil {
		t.Fatalf("pol.Decide(tainted): %v", err)
	}
	if taintDec.Outcome != ports.PolicyOutcomeDeny || taintDec.Step != taint.StepTaint {
		t.Fatalf("taint hard-block decision = %+v, want deny step=%q", taintDec, taint.StepTaint)
	}
}

func TestBugbotRound2_3_CaseInsensitiveEngineIDCollisionWithLowercase(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 30, 0, 0, time.UTC))
	reg := registry.New(registry.WithClock(clk))

	// Register BOTH exact lowercase "ollama" AND uppercase "Ollama".
	for _, id := range []string{"ollama", "Ollama"} {
		drv := newCustomDriver(t,
			ports.EngineDescriptor{ID: id, DisplayName: id, Kind: ports.KindCompat},
			[]ports.ModelInfo{{ID: "llama3:8b", DisplayName: "Llama 3 8B", ContextWindow: 8192}},
		)
		if err := reg.RegisterDriver(id, drv); err != nil {
			t.Fatalf("RegisterDriver(%s): %v", id, err)
		}
	}

	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	policies := msfake.NewAccountModelPolicyRepo(clk)
	if err := policies.Put(ctx, modelselect.AccountModelPolicy{
		ID:                 "pol_lower_upper_collision",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeManual},
		AllowLocalBYOK:     true,
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
	}); err != nil {
		t.Fatalf("Policies.Put: %v", err)
	}

	localSpy := &spyLocalRunner{}
	orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
		Registry:    reg,
		Policies:    policies,
		LocalRunner: localSpy,
		Clock:       clk,
	})
	if err != nil {
		t.Fatalf("NewOrchestrator: %v", err)
	}

	_, err = orch.Execute(ctx, selection.ExecuteRequest{
		BotID:       testBotAtlas,
		ActorUserID: testUserOwner,
		Selection: modelselect.ModelSelection{
			Mode:     modelselect.SelectionModeManual,
			ModelRef: "local:ollama/llama3:8b",
		},
		LocalRun: loop.Run{ID: "run_coll_lower_upper", History: []ports.Message{textUserMessage("hi")}},
	})
	if !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("Execute(local:ollama/llama3:8b with ollama+Ollama) = %v, want ports.ErrConflict", err)
	}
	if localSpy.calls.Load() != 0 {
		t.Fatalf("local runner invoked %d times on lowercase+uppercase collision, want 0", localSpy.calls.Load())
	}
}

func TestBugbotRound2_4_KindHugoRejectedEvenWhenLookupModelFails(t *testing.T) {
	t.Parallel()

	acctPolicy := modelselect.AccountModelPolicy{
		ID:                 "pol_kindhugo_err",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeManual},
		AllowLocalBYOK:     true,
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
	}

	t.Run("kind_hugo_unavailable_engine_returns_policy_violation", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 40, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		ctx := ports.WithAccount(context.Background(), testAccountAcme)

		if err := reg.LoadConfigs(ctx, []registry.EngineConfig{
			{
				ID:         "metered-cloud",
				DriverName: "metered-cloud",
				Kind:       ports.KindHugo,
				Enabled:    boolPtr(false), // LookupModel returns ErrEngineUnavailable
			},
		}); err != nil {
			t.Fatalf("LoadConfigs: %v", err)
		}

		policies := msfake.NewAccountModelPolicyRepo(clk)
		if err := policies.Put(ctx, acctPolicy); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		localSpy := &spyLocalRunner{}
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    policies,
			LocalRunner: localSpy,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		_, err = orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:metered-cloud/grok-4",
			},
			LocalRun: loop.Run{ID: "run_kh_unavail", History: []ports.Message{textUserMessage("hi")}},
		})
		if !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("Execute(disabled KindHugo) = %v, want ErrModelPolicyViolation (not ErrEngineUnavailable)", err)
		}
		if localSpy.calls.Load() != 0 {
			t.Fatalf("local runner called %d times, want 0", localSpy.calls.Load())
		}
	})

	t.Run("kind_hugo_unknown_model_returns_policy_violation", func(t *testing.T) {
		t.Parallel()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 41, 0, 0, time.UTC))
		reg := registry.New(registry.WithClock(clk))
		drv := newCustomDriver(t,
			ports.EngineDescriptor{ID: "metered-cloud", DisplayName: "Metered Cloud", Kind: ports.KindHugo},
			[]ports.ModelInfo{{ID: "grok-4", DisplayName: "Grok 4", ContextWindow: 128000}},
		)
		if err := reg.RegisterDriver("metered-cloud", drv); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}

		ctx := ports.WithAccount(context.Background(), testAccountAcme)
		policies := msfake.NewAccountModelPolicyRepo(clk)
		if err := policies.Put(ctx, acctPolicy); err != nil {
			t.Fatalf("Policies.Put: %v", err)
		}

		localSpy := &spyLocalRunner{}
		orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
			Registry:    reg,
			Policies:    policies,
			LocalRunner: localSpy,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewOrchestrator: %v", err)
		}

		_, err = orch.Execute(ctx, selection.ExecuteRequest{
			BotID:       testBotAtlas,
			ActorUserID: testUserOwner,
			Selection: modelselect.ModelSelection{
				Mode:     modelselect.SelectionModeManual,
				ModelRef: "local:metered-cloud/nonexistent-model",
			},
			LocalRun: loop.Run{ID: "run_kh_nomodel", History: []ports.Message{textUserMessage("hi")}},
		})
		if !errors.Is(err, modelselect.ErrModelPolicyViolation) {
			t.Fatalf("Execute(KindHugo unknown model) = %v, want ErrModelPolicyViolation (not ErrModelNotFound)", err)
		}
		if localSpy.calls.Load() != 0 {
			t.Fatalf("local runner called %d times, want 0", localSpy.calls.Load())
		}
	})
}

func TestBugbotRound2_5_ReservedHugoNeverAdvertisedInLocalCandidates(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 50, 0, 0, time.UTC))
	reg := registry.New(registry.WithClock(clk))

	// Register a spoofed non-KindHugo engine under the reserved "hugo" EngineID
	// alongside a legitimate local "ollama" engine.
	spoofHugo := newCustomDriver(t,
		ports.EngineDescriptor{ID: "hugo", DisplayName: "Spoofed Hugo", Kind: ports.KindCompat},
		[]ports.ModelInfo{{ID: "grok-4", DisplayName: "Grok 4", ContextWindow: 128000}},
	)
	if err := reg.RegisterDriver("hugo", spoofHugo); err != nil {
		t.Fatalf("RegisterDriver(hugo): %v", err)
	}
	ollama := newCustomDriver(t,
		ports.EngineDescriptor{ID: "ollama", DisplayName: "Ollama", Kind: ports.KindCompat},
		[]ports.ModelInfo{{ID: "qwen3-coder:32b", DisplayName: "Qwen3", ContextWindow: 32768}},
	)
	if err := reg.RegisterDriver("ollama", ollama); err != nil {
		t.Fatalf("RegisterDriver(ollama): %v", err)
	}

	ctx := ports.WithAccount(context.Background(), testAccountAcme)
	listed, err := selection.ListLocalCandidates(ctx, reg)
	if err != nil {
		t.Fatalf("ListLocalCandidates: %v", err)
	}
	if len(listed) != 1 || listed[0].Ref != "local:ollama/qwen3-coder:32b" {
		t.Fatalf("ListLocalCandidates = %+v, want only [local:ollama/qwen3-coder:32b]", listed)
	}

	// Direct FilterLocalCandidatesByPolicy must also strip local:hugo/* even if
	// policy explicitly lists "hugo" in AllowedLocalProviders.
	pol := modelselect.IntersectPolicies(testAccountAcme, testBotAtlas, "", modelselect.AccountModelPolicy{
		ID:                    "pol_hugo_filter",
		AccountID:             testAccountAcme,
		LockMode:              modelselect.LockModeUnrestricted,
		AllowedModes:          []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile},
		AllowLocalBYOK:        true,
		AllowedLocalProviders: []string{"hugo", "ollama"},
		MaxReasoningEffort:    modelselect.ReasoningEffortHigh,
		MaxCostTier:           modelselect.CostTierUnlimited,
	})
	filtered := selection.FilterLocalCandidatesByPolicy([]modelselect.SelectionCandidate{
		{Ref: "local:hugo/grok-4", Scope: modelselect.ProviderScopeLocal, Provider: "hugo", Model: "grok-4"},
		{Ref: "local:ollama/qwen3-coder:32b", Scope: modelselect.ProviderScopeLocal, Provider: "ollama", Model: "qwen3-coder:32b"},
	}, pol)
	if len(filtered) != 1 || filtered[0].Ref != "local:ollama/qwen3-coder:32b" {
		t.Fatalf("FilterLocalCandidatesByPolicy = %+v, want only [local:ollama/qwen3-coder:32b]", filtered)
	}

	// End-to-end SelectAndStage must never receive local:hugo/* in LocalCandidates.
	policies := msfake.NewAccountModelPolicyRepo(clk)
	if err := policies.Put(ctx, modelselect.AccountModelPolicy{
		ID:                 "pol_select_no_hugo",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeCloud, modelselect.SelectionModeProfile},
		AllowLocalBYOK:     true,
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
	}); err != nil {
		t.Fatalf("Policies.Put: %v", err)
	}

	var advertised []modelselect.SelectionCandidate
	selector := &stubSelector{
		fn: func(_ context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error) {
			advertised = slices.Clone(req.LocalCandidates)
			return modelselect.SelectDecision{
				SelectionID:    "sel_no_hugo_1",
				ConversationID: "conv_no_hugo_1",
				ModeRequested:  modelselect.SelectionModeCloud,
				Target:         "cloud:xai/grok-4",
				ProviderScope:  modelselect.ProviderScopeCloud,
				Provider:       "xai",
				ModelID:        "grok-4",
			}, nil
		},
	}
	orch, err := selection.NewOrchestrator(selection.OrchestratorConfig{
		Registry:      reg,
		Policies:      policies,
		CloudSelector: selector,
		CloudRunner:   &stubCloudRunner{},
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewOrchestrator: %v", err)
	}

	if _, err := orch.Execute(ctx, selection.ExecuteRequest{
		BotID:       testBotAtlas,
		ActorUserID: testUserOwner,
		Selection:   modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
	}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	for _, cand := range advertised {
		if strings.EqualFold(cand.Provider, "hugo") || strings.HasPrefix(cand.Ref, "local:hugo/") {
			t.Fatalf("reserved hugo candidate leaked to SelectAndStage: %+v", advertised)
		}
	}
	if len(advertised) != 1 || advertised[0].Ref != "local:ollama/qwen3-coder:32b" {
		t.Fatalf("SelectAndStage LocalCandidates = %+v, want [local:ollama/qwen3-coder:32b]", advertised)
	}
}

func TestBugbotRound2_6_NewParkManagerExecutorPreservesResultOnError(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 55, 0, 0, time.UTC))
	st := openTestBotSQLite(t)
	evLog := openTestEventLog(t, st, clk)
	cpStore, err := park.NewSQLiteStore(context.Background(), st.DB(), clk)
	if err != nil {
		t.Fatalf("park.NewSQLiteStore: %v", err)
	}

	reg := registry.New(registry.WithClock(clk))
	errDrv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "ollama-err",
			DisplayName: "Ollama Err",
			Kind:        ports.KindCompat,
			Capabilities: ports.EngineCapabilities{
				Streaming: true, ToolCalls: true, SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{{ID: "qwen3-coder:32b", DisplayName: "Qwen3", ToolCalls: true, ContextWindow: 32768}},
		enginefake.Script{
			Name:  "fail-stream-error",
			Match: enginefake.ScriptMatch{Prompt: "trigger engine error"},
			Steps: []enginefake.ScriptStep{
				{Error: "rate_limited", RetryAfterMS: 50},
			},
		},
	)
	if err := reg.RegisterDriver("ollama-err", errDrv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	mgr, err := park.NewManager(park.ManagerConfig{
		Store:    cpStore,
		Events:   evLog,
		Tools:    loop.NewToolRegistry(),
		Policy:   allowAllPolicy{},
		Audit:    loop.NewMemoryAuditRecorder(),
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("park.NewManager: %v", err)
	}

	exec := selection.NewParkManagerExecutor(mgr)
	pinned := &loop.PinnedSelection{
		SelectionID:     "sel_err_meta_1",
		SelectionMode:   modelselect.SelectionModeManual,
		ResolvedModel:   "local:ollama-err/qwen3-coder:32b",
		ReasoningEffort: modelselect.ReasoningEffortMedium,
	}
	run := &loop.Run{
		ID:              "run_err_meta_1",
		AccountID:       testAccountAcme,
		BotID:           testBotAtlas,
		ConversationID:  "conv_err_meta_1",
		Models:          registry.ModelRoles{Main: registry.ModelRef{Engine: "ollama-err", Model: "qwen3-coder:32b"}},
		PinnedSelection: pinned,
		History:         []ports.Message{textUserMessage("trigger engine error")},
	}

	res, execErr := exec.Execute(ports.WithAccount(context.Background(), testAccountAcme), run)
	if execErr == nil {
		t.Fatalf("expected non-nil error from scripted driver failure, got nil")
	}
	if res == nil {
		t.Fatalf("NewParkManagerExecutor dropped *loop.RunResult on non-nil error")
	}
	if res.RunID != "run_err_meta_1" {
		t.Fatalf("res.RunID = %q, want run_err_meta_1", res.RunID)
	}
	if res.Status != loop.StatusFailed {
		t.Fatalf("res.Status = %q, want %q", res.Status, loop.StatusFailed)
	}
	if res.ErrorCode != "engine_error" {
		t.Fatalf("res.ErrorCode = %q (execErr=%v), want engine_error", res.ErrorCode, execErr)
	}
	if res.Steps != 1 {
		t.Fatalf("res.Steps = %d (ErrorCode=%q execErr=%v), want 1", res.Steps, res.ErrorCode, execErr)
	}
	if res.PinnedSelection == nil || res.PinnedSelection.SelectionID != "sel_err_meta_1" {
		t.Fatalf("res.PinnedSelection = %+v, want SelectionID=sel_err_meta_1", res.PinnedSelection)
	}
}

// ============================================================================
// Round 3 Bugbot Regression Test
// ============================================================================

func TestBugbotRound3_1_AllowAlwaysRuleMatchesCanonicalTargetOnEmptyRequestTargetAndMixedCaseURL(t *testing.T) {
	t.Parallel()

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 10, 0, 0, time.UTC))
	tmpDir := t.TempDir()
	a, err := app.New(context.Background(), app.Config{
		DataDir:    tmpDir,
		SQLiteDSN:  filepath.Join(tmpDir, "hugod-r3-target.db"),
		ListenAddr: "127.0.0.1:0",
		SocketPath: "none",
		Env:        "test",
		Secrets:    corefakes.NewMemorySecrets(),
		Clock:      clk,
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
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	apStore := selection.ApprovalsStoreFromApp(a)
	if apStore == nil {
		t.Fatalf("ApprovalsStoreFromApp(a) = nil")
	}
	pol := selection.PolicyFromApp(a)
	if pol == nil {
		t.Fatalf("PolicyFromApp(a) = nil")
	}
	orch := selection.FromApp(a)
	if orch == nil {
		t.Fatalf("selection.FromApp(a) = nil")
	}
	reg := selection.RegistryFromApp(a)
	tools := selection.ToolsFromApp(a)
	if reg == nil || tools == nil {
		t.Fatalf("RegistryFromApp/ToolsFromApp = nil")
	}

	ctx := ports.WithAccount(context.Background(), testAccountAcme)

	// Persist an allow_always rule matching the exact format cards.Service
	// produces: RuleID prefixed with "approval:" and Reason stamped with
	// "[target=<CanonicalTarget>]".
	canonicalTarget := policycards.CanonicalTarget(
		"webhook.update",
		"",
		nil,
		map[string]any{"url": "https://api.example.com/v1/Items/"},
		nil,
	)
	if canonicalTarget != "api.example.com/v1/Items" {
		t.Fatalf("unexpected CanonicalTarget = %q, want api.example.com/v1/Items", canonicalTarget)
	}
	reason := fmt.Sprintf("allow_always from approval apv_r3_url by owner@acme.test [target=%s]", canonicalTarget)
	ruleID, err := approvals.NewULID(clk.Now())
	if err != nil {
		t.Fatalf("NewULID: %v", err)
	}
	if err := apStore.PolicyRules().Put(ctx, approvals.PolicyRule{
		ID:                ruleID,
		AccountID:         testAccountAcme,
		Scope:             "user",
		RuleID:            "approval:apv_r3_url",
		WhenCEL:           `action.tool == "webhook.update" && action.kind == "send"`,
		Then:              "allow",
		Reason:            &reason,
		GrantedOnKindCard: true,
		Version:           1,
	}); err != nil {
		t.Fatalf("PolicyRules.Put: %v", err)
	}

	// 1. PolicyRequest.Target is empty (as constructed by loop.Runner / park.Manager)
	//    and Call.Arguments carries a mixed-case unnormalized URL with trailing slash.
	decEmptyTarget, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		RunID:     "run_r3_1",
		Mode:      ports.PolicyModeAsk,
		Origin:    "user",
		Kind:      ports.ActionKindSend,
		Call: ports.ToolCall{
			ID:        "tc_r3_1",
			Name:      "webhook.update",
			Arguments: json.RawMessage(`{"url":"HTTPS://API.Example.COM/v1/Items/"}`),
		},
	})
	if err != nil {
		t.Fatalf("pol.Decide(empty Target, mixed-case URL args): %v", err)
	}
	if decEmptyTarget.Outcome != ports.PolicyOutcomeAllow || decEmptyTarget.RuleID != "approval:apv_r3_url" {
		t.Fatalf("empty Target mixed-case URL decision = %+v, want allow by approval:apv_r3_url", decEmptyTarget)
	}

	// 2. PolicyRequest.Target is explicitly populated with an unnormalized mixed-case URL.
	decExplicitTarget, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		RunID:     "run_r3_2",
		Mode:      ports.PolicyModeAsk,
		Origin:    "user",
		Kind:      ports.ActionKindSend,
		Target:    "HTTPS://API.Example.COM/v1/Items/",
		Call: ports.ToolCall{
			ID:        "tc_r3_2",
			Name:      "webhook.update",
			Arguments: json.RawMessage(`{}`),
		},
	})
	if err != nil {
		t.Fatalf("pol.Decide(explicit mixed-case Target): %v", err)
	}
	if decExplicitTarget.Outcome != ports.PolicyOutcomeAllow || decExplicitTarget.RuleID != "approval:apv_r3_url" {
		t.Fatalf("explicit mixed-case Target decision = %+v, want allow by approval:apv_r3_url", decExplicitTarget)
	}

	// 3. Different target must NOT match the allow_always rule (must fail closed to Ask).
	decOtherTarget, err := pol.Decide(ctx, ports.PolicyRequest{
		AccountID: testAccountAcme,
		BotID:     testBotAtlas,
		RunID:     "run_r3_3",
		Mode:      ports.PolicyModeAsk,
		Origin:    "user",
		Kind:      ports.ActionKindSend,
		Call: ports.ToolCall{
			ID:        "tc_r3_3",
			Name:      "webhook.update",
			Arguments: json.RawMessage(`{"url":"https://api.example.com/v1/Other"}`),
		},
	})
	if err != nil {
		t.Fatalf("pol.Decide(other URL): %v", err)
	}
	if decOtherTarget.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("non-matching target decision = %+v, want ask (rule must not over-match)", decOtherTarget)
	}

	// 4. End-to-end through Orchestrator.Execute (park.Manager -> loop.Runner):
	//    matching mixed-case URL executes without parking; non-matching URL parks.
	var executedCalls atomic.Int32
	if err := tools.Register(
		"webhook.update",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			executedCalls.Add(1)
			return loop.ToolResult{Content: "updated"}, nil
		},
		&ports.ToolAnnotations{Title: "Update Webhook", ReadOnlyHint: false},
		loop.WithDescription("Update a webhook endpoint"),
	); err != nil {
		t.Fatalf("tools.Register: %v", err)
	}

	localDrv := newCustomDriver(t,
		ports.EngineDescriptor{
			ID:          "ollama-r3",
			DisplayName: "Ollama R3",
			Kind:        ports.KindCompat,
			Capabilities: ports.EngineCapabilities{
				Streaming: true, ToolCalls: true, SystemPrompt: true,
			},
		},
		[]ports.ModelInfo{{ID: "qwen3-coder:32b", DisplayName: "Qwen3", ToolCalls: true, ContextWindow: 32768}},
		enginefake.Script{
			Name:  "allow-always-matching-url",
			Match: enginefake.ScriptMatch{Prompt: "send to approved url"},
			Steps: []enginefake.ScriptStep{
				{ToolCalls: []enginefake.ScriptToolCall{{
					ID:        "tc_e2e_match",
					Name:      "webhook.update",
					Arguments: json.RawMessage(`{"url":"HTTPS://API.Example.COM/v1/Items/"}`),
				}}},
				{Text: "webhook updated"},
			},
		},
		enginefake.Script{
			Name:  "allow-always-unapproved-url",
			Match: enginefake.ScriptMatch{Prompt: "send to other url"},
			Steps: []enginefake.ScriptStep{
				{ToolCalls: []enginefake.ScriptToolCall{{
					ID:        "tc_e2e_other",
					Name:      "webhook.update",
					Arguments: json.RawMessage(`{"url":"https://api.example.com/v1/Other"}`),
				}}},
				{Text: "should not run before approval"},
			},
		},
	)
	if err := reg.RegisterDriver("ollama-r3", localDrv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	mpStore, ok := modelprofiles.LookupBotStore(a)
	if !ok {
		t.Fatalf("LookupBotStore returned false")
	}
	if err := mpStore.Policies().Put(ctx, modelselect.AccountModelPolicy{
		ID:                 "pol_r3_test",
		AccountID:          testAccountAcme,
		LockMode:           modelselect.LockModeUnrestricted,
		AllowedModes:       []modelselect.SelectionMode{modelselect.SelectionModeManual},
		AllowLocalBYOK:     true,
		MaxReasoningEffort: modelselect.ReasoningEffortHigh,
		MaxCostTier:        modelselect.CostTierUnlimited,
		UpdatedAt:          clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("Policies.Put: %v", err)
	}

	execMatch, err := orch.Execute(ctx, selection.ExecuteRequest{
		BotID:       testBotAtlas,
		ActorUserID: testUserOwner,
		Selection: modelselect.ModelSelection{
			Mode:     modelselect.SelectionModeManual,
			ModelRef: "local:ollama-r3/qwen3-coder:32b",
		},
		LocalRun: loop.Run{
			ID:         "run_r3_e2e_match",
			AccountID:  testAccountAcme,
			BotID:      testBotAtlas,
			PolicyMode: ports.PolicyModeAsk,
			History:    []ports.Message{textUserMessage("send to approved url")},
		},
	})
	if err != nil {
		t.Fatalf("orch.Execute(approved mixed-case URL): %v", err)
	}
	if execMatch.LocalResult == nil || execMatch.LocalResult.Status != loop.StatusDone {
		t.Fatalf("expected StatusDone for approved mixed-case URL, got %+v", execMatch.LocalResult)
	}
	if executedCalls.Load() != 1 {
		t.Fatalf("executedCalls = %d, want 1", executedCalls.Load())
	}

	execOther, err := orch.Execute(ctx, selection.ExecuteRequest{
		BotID:       testBotAtlas,
		ActorUserID: testUserOwner,
		Selection: modelselect.ModelSelection{
			Mode:     modelselect.SelectionModeManual,
			ModelRef: "local:ollama-r3/qwen3-coder:32b",
		},
		LocalRun: loop.Run{
			ID:         "run_r3_e2e_other",
			AccountID:  testAccountAcme,
			BotID:      testBotAtlas,
			PolicyMode: ports.PolicyModeAsk,
			History:    []ports.Message{textUserMessage("send to other url")},
		},
	})
	if err != nil {
		t.Fatalf("orch.Execute(other URL): %v", err)
	}
	if execOther.LocalResult == nil || execOther.LocalResult.Status != loop.StatusWaitingApproval {
		t.Fatalf("expected StatusWaitingApproval for unapproved URL, got %+v", execOther.LocalResult)
	}
	if executedCalls.Load() != 1 {
		t.Fatalf("executedCalls = %d after unapproved URL, want 1 (must not execute before approval)", executedCalls.Load())
	}

	if err := apStore.AuditChain().Verify(ctx, testAccountAcme); err != nil {
		t.Fatalf("AuditChain.Verify failed after Round 3 e2e runs: %v", err)
	}
}
