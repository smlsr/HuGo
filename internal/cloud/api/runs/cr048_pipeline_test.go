// Ticket: CR-048
package runs_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/cloud/api/conversations"
	"github.com/hugo-ai/hugo/internal/cloud/api/runs"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

type multiStepCloudDriver struct {
	*fake.Driver
	mu        sync.Mutex
	responses []string
	idx       int
}

func (d *multiStepCloudDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.mu.Lock()
	text := "Done."
	if d.idx < len(d.responses) {
		text = d.responses[d.idx]
	}
	d.idx++
	d.mu.Unlock()

	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaText, Text: text}
		close(out)
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: text}},
		Usage:      ports.TokenUsage{InputTokens: 30, OutputTokens: 20},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

func TestCR048_AC5_CloudExecutorPersistsPipelineSummaryInRunUsageAndFollowUp(t *testing.T) {
	ctx := context.Background()
	cs, bStore, enf := setupCloudExecutorTestDB(t)
	acctCtx := ports.WithAccount(ctx, cr024Acct)

	botRec := bots.Bot{
		ID:           cr024Bot,
		AccountID:    cr024Acct,
		Name:         "Muse Companion Validator",
		Instructions: "You are a multi-step engineering assistant.",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-smart"}}`),
		Placement:    "cloud",
		ApprovalMode: "normal",
		MemoryOn:     false,
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	if err := bStore.Bots().Put(acctCtx, botRec); err != nil {
		t.Fatalf("put bot: %v", err)
	}

	convRec := bots.Conversation{
		ID:        "01J0000000000000000CONV048",
		AccountID: cr024Acct,
		BotID:     &botRec.ID,
		Kind:      "direct",
		CreatedAt: time.Now().UTC(),
	}
	if err := bStore.Conversations().Put(acctCtx, convRec); err != nil {
		t.Fatalf("put conversation: %v", err)
	}

	reg := engregistry.New()
	drv := &multiStepCloudDriver{
		Driver: fake.New(),
		responses: []string{
			// Run 1 Step 1 (research)
			"Workspace researched: latency 500ms, success rate 99.75%.\n" +
				`<hugo_assessment>{"stage":"research","percent_complete":40,"confidence_pct":68,"next_action":"decide_winning_plan"}</hugo_assessment>`,
			// Run 1 Step 2 (decide)
			"Decision: Plan Alpha qualifies ($2,160/mo <= $2,500, p95 390ms <= 450ms).\n" +
				`<hugo_assessment>{"stage":"decide","percent_complete":75,"confidence_pct":84,"next_action":"compute_rollout"}</hugo_assessment>`,
			// Run 1 Step 3 (execute)
			"Final Answer: Plan Alpha wins (12 nodes, $2,160/mo, $340 headroom, 7,200 req/min).\n" +
				`<hugo_assessment>{"stage":"execute","percent_complete":100,"confidence_pct":96,"next_action":"conclude"}</hugo_assessment>`,
			// Run 2 Follow-up Step 1
			"Follow-up loaded Plan Alpha baseline.\n" +
				`<hugo_assessment>{"stage":"followup","percent_complete":50,"confidence_pct":78,"next_action":"compute_scaled_rollout"}</hugo_assessment>`,
			// Run 2 Follow-up Step 2
			"Scaled Plan Alpha: 10,800 req/min, 18 nodes (+6), $3,240/mo (+$740 delta).\n" +
				`<hugo_assessment>{"stage":"execute","percent_complete":100,"confidence_pct":95,"next_action":"conclude"}</hugo_assessment>`,
		},
	}
	if err := reg.RegisterDriver("fake", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	exec, err := runs.NewCloudExecutor(runs.CloudExecutorConfig{
		Env:            "test",
		DB:             cs.DB(),
		Dialect:        corestore.DialectSQLite,
		Bots:           bStore.Bots(),
		Conversations:  bStore.Conversations(),
		Messages:       bStore.Messages(),
		Runs:           bStore.Runs(),
		DriverResolver: reg.DriverForRole,
	})
	if err != nil {
		t.Fatalf("NewCloudExecutor: %v", err)
	}
	t.Cleanup(func() { _ = exec.Close(context.Background()) })

	convHandler, err := conversations.NewHandler(conversations.Config{
		Bots:          bStore.Bots(),
		Conversations: bStore.Conversations(),
		Messages:      bStore.Messages(),
		Runs:          bStore.Runs(),
		Tx:            bStore,
		Enforcer:      enf,
		CloudExecutor: exec,
	})
	if err != nil {
		t.Fatalf("conversations.NewHandler: %v", err)
	}
	runsHandler, err := runs.New(runs.Config{
		Runs:          bStore.Runs(),
		Enforcer:      enf,
		CloudExecutor: exec,
	})
	if err != nil {
		t.Fatalf("runs.New: %v", err)
	}

	sendAndAwait := func(prompt string) gen.Run {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{
			"role":   "user",
			"blocks": []map[string]any{{"kind": "text", "text": prompt}},
		})
		sendReq := withOwnerPrincipal(httptest.NewRequest(http.MethodPost, "/api/v1/conversations/"+convRec.ID+"/messages", bytes.NewReader(payload)))
		sendReq.Header.Set("Content-Type", "application/json")
		sendW := httptest.NewRecorder()
		convHandler.SendMessage(sendW, sendReq, convRec.ID, gen.SendMessageParams{})
		if sendW.Code != http.StatusOK {
			t.Fatalf("SendMessage status=%d body=%s", sendW.Code, sendW.Body.String())
		}
		runID := strings.TrimSpace(sendW.Header().Get(conversations.HeaderRunID))
		if runID == "" {
			t.Fatal("missing X-Hugo-Run-Id header")
		}

		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			rec := httptest.NewRecorder()
			runsHandler.GetRun(rec, withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+runID, nil)), runID)
			if rec.Code == http.StatusOK {
				var r gen.Run
				if err := json.Unmarshal(rec.Body.Bytes(), &r); err == nil && r.Status != nil && *r.Status == "done" {
					return r
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("run %s did not reach done", runID)
		return gen.Run{}
	}

	// Turn 1: multi-step research -> decide -> execute.
	done1 := sendAndAwait(
		"Please complete this multi-step task:\n" +
			"1. Research workspace config and metrics.\n" +
			"2. Compare Plan Alpha vs Plan Beta against latency and budget rules and decide the winning plan.\n" +
			"3. Compute exact rollout capacity and headroom.",
	)
	usage1, ok := done1.Usage.(map[string]any)
	if !ok {
		t.Fatalf("expected map run 1 usage, got %T (%v)", done1.Usage, done1.Usage)
	}
	if inTok, ok := usage1["input_tokens"].(float64); !ok || int(inTok) != 90 {
		t.Fatalf("run 1 input_tokens = %v, want 90", usage1["input_tokens"])
	}
	if outTok, ok := usage1["output_tokens"].(float64); !ok || int(outTok) != 60 {
		t.Fatalf("run 1 output_tokens = %v, want 60", usage1["output_tokens"])
	}
	pipe1, ok := usage1["pipeline"].(map[string]any)
	if !ok {
		t.Fatalf("expected usage.pipeline on run 1, got %v", usage1)
	}
	if pipe1["multi_step"] != true || pipe1["is_followup"] != false {
		t.Fatalf("unexpected run 1 pipeline flags: %v", pipe1)
	}
	if int(pipe1["steps_taken"].(float64)) != 3 ||
		int(pipe1["final_percent_complete"].(float64)) != 100 ||
		int(pipe1["final_confidence_pct"].(float64)) != 96 {
		t.Fatalf("unexpected run 1 pipeline metrics: %v", pipe1)
	}

	// Turn 2: follow-up turn in the same conversation.
	done2 := sendAndAwait(
		"Follow-up constraint update for the winning plan we selected: traffic spikes to 9,000 req/min with 20% reserve margin. Recalculate required capacity, total nodes, additional nodes, monthly cost, and budget delta.",
	)
	usage2, ok := done2.Usage.(map[string]any)
	if !ok {
		t.Fatalf("expected map run 2 usage, got %T (%v)", done2.Usage, done2.Usage)
	}
	pipe2, ok := usage2["pipeline"].(map[string]any)
	if !ok {
		t.Fatalf("expected usage.pipeline on run 2, got %v", usage2)
	}
	if pipe2["is_followup"] != true || pipe2["multi_step"] != true {
		t.Fatalf("unexpected run 2 pipeline flags: %v", pipe2)
	}
	hits2, _ := pipe2["stage_hits"].(map[string]any)
	if hits2 == nil || int(hits2["followup"].(float64)) < 1 || int(hits2["evaluate"].(float64)) < 1 || int(hits2["conclude"].(float64)) < 1 {
		t.Fatalf("unexpected run 2 stage_hits: %v", hits2)
	}

	// Verify persisted assistant messages have zero <hugo_assessment> leakage.
	msgRec := httptest.NewRecorder()
	convHandler.ListMessages(msgRec, withOwnerPrincipal(httptest.NewRequest(http.MethodGet, "/api/v1/conversations/"+convRec.ID+"/messages", nil)), convRec.ID, gen.ListMessagesParams{})
	if msgRec.Code != http.StatusOK {
		t.Fatalf("list messages status=%d body=%s", msgRec.Code, msgRec.Body.String())
	}
	if strings.Contains(msgRec.Body.String(), "hugo_assessment") {
		t.Fatalf("assessment block leaked into persisted messages: %s", msgRec.Body.String())
	}
	if !strings.Contains(msgRec.Body.String(), "Plan Alpha") || !strings.Contains(msgRec.Body.String(), "10,800") {
		t.Fatalf("expected persisted replies for both turns, got %s", msgRec.Body.String())
	}
}
