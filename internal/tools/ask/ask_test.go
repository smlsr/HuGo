// Ticket: RUN-ASK
package ask_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tools/ask"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "acct_acme"
	acctGlobex = "acct_globex"
	botAtlas   = "bot_atlas"
	convOne    = "conv_one"
	ownerAcme  = "owner@acme.test"
)

type scriptedDriver struct {
	mu       sync.Mutex
	id       string
	kind     ports.Kind
	models   []ports.ModelInfo
	messages []*ports.Message
	idx      int
	requests []ports.TurnRequest
}

func newScriptedDriver(id string, model string, msgs ...*ports.Message) *scriptedDriver {
	return &scriptedDriver{
		id:   id,
		kind: ports.KindAPI,
		models: []ports.ModelInfo{
			{
				ID:            model,
				DisplayName:   model,
				ToolCalls:     true,
				Vision:        true,
				ContextWindow: 128000,
			},
		},
		messages: msgs,
	}
}

func (d *scriptedDriver) Kind() ports.Kind { return d.kind }

func (d *scriptedDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          d.id,
		DisplayName: d.id,
		Kind:        d.kind,
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			Vision:       true,
			SystemPrompt: true,
		},
	}
}

func (d *scriptedDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return slices.Clone(d.models), nil
}

func (d *scriptedDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.requests = append(d.requests, req)
	if len(d.messages) == 0 {
		d.mu.Unlock()
		return nil, errors.New("scriptedDriver: no scripted messages")
	}
	i := d.idx
	if i >= len(d.messages) {
		i = len(d.messages) - 1
	}
	d.idx++
	msg := d.messages[i]
	d.mu.Unlock()

	if out != nil && msg != nil {
		for idx, b := range msg.Blocks {
			if b.Kind == ports.BlockKindText && b.Text != "" {
				out <- ports.Delta{Kind: ports.DeltaText, Index: idx, Text: b.Text}
			}
		}
	}
	return msg, nil
}

func (d *scriptedDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.requests)
}

func (d *scriptedDriver) Calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.requests)
}

type failingSecrets struct {
	err error
}

func (f failingSecrets) Get(_ context.Context, _ string) (string, error) {
	return "", f.err
}

func (f failingSecrets) Put(_ context.Context, _ string, _ string) error {
	return f.err
}

type testHarness struct {
	db      *sql.DB
	store   *app.SQLiteStore
	events  *eventlog.Log
	cpStore *park.SQLiteStore
	secrets *fakes.MemorySecrets
	clock   *fakes.FakeClock
	tools   *loop.ToolRegistry
	toolset *ask.Toolset
	manager *park.Manager
	driver  *scriptedDriver
	audit   *loop.MemoryAuditRecorder
	spans   *tracetest.InMemoryExporter
	logBuf  *bytes.Buffer
	telem   *telemetry.Providers
}

func newTestHarness(t *testing.T, msgs []*ports.Message, blockedDomains []string) *testHarness {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ask_test.db")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))

	var logBuf bytes.Buffer
	spanExp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())
	providers := &telemetry.Providers{
		TracerProvider: tp,
		Logger:         logger,
	}

	st, err := app.OpenSQLiteStore(ctx, dbPath, nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	lg, err := eventlog.New(ctx, st.DB(), eventlog.Config{
		DeviceID:  "dev-ask-test",
		Clock:     clk,
		Telemetry: providers,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })

	cpStore, err := park.NewSQLiteStore(ctx, st.DB(), clk)
	if err != nil {
		t.Fatalf("park.NewSQLiteStore: %v", err)
	}

	drv := newScriptedDriver("eng-ask", "hugo/smart", msgs...)
	reg := registry.New()
	if err := reg.RegisterDriver("eng-ask", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	memSecrets := fakes.NewMemorySecrets()
	toolReg := loop.NewToolRegistry()
	auditRec := loop.NewMemoryAuditRecorder()

	polOpts := []policyengine.Option{policyengine.WithTelemetry(providers)}
	if len(blockedDomains) > 0 {
		polOpts = append(polOpts, policyengine.WithBlockedSites(blockedDomains...))
	}
	polEngine := policyengine.New(polOpts...)

	mgr, err := park.NewManager(park.ManagerConfig{
		Store:     cpStore,
		Events:    lg,
		Tools:     toolReg,
		Policy:    polEngine,
		Audit:     auditRec,
		Registry:  reg,
		Clock:     clk,
		Telemetry: providers,
	})
	if err != nil {
		t.Fatalf("park.NewManager: %v", err)
	}

	ts, err := ask.New(ask.Config{
		Secrets:           memSecrets,
		Resumer:           mgr,
		DefaultComputerID: "comp_atlas_1",
		Clock:             clk,
		Telemetry:         providers,
	})
	if err != nil {
		t.Fatalf("ask.New: %v", err)
	}
	if err := ts.Register(toolReg); err != nil {
		t.Fatalf("ts.Register: %v", err)
	}

	return &testHarness{
		db:      st.DB(),
		store:   st,
		events:  lg,
		cpStore: cpStore,
		secrets: memSecrets,
		clock:   clk,
		tools:   toolReg,
		toolset: ts,
		manager: mgr,
		driver:  drv,
		audit:   auditRec,
		spans:   spanExp,
		logBuf:  &logBuf,
		telem:   providers,
	}
}

func userMsg(text string) ports.Message {
	return ports.Message{
		Role:   ports.RoleUser,
		Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: text}},
	}
}

func toolCallMsg(calls ...ports.ToolCall) *ports.Message {
	blocks := make([]ports.ContentBlock, 0, len(calls)+1)
	blocks = append(blocks, ports.ContentBlock{Kind: ports.BlockKindText, Text: "Checking with you."})
	for _, c := range calls {
		cc := c
		blocks = append(blocks, ports.ContentBlock{Kind: ports.BlockKindToolCall, ToolCall: &cc})
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Model:      "hugo/smart",
		StopReason: ports.StopReasonToolUse,
		Usage:      ports.TokenUsage{InputTokens: 10, OutputTokens: 5},
		Blocks:     blocks,
	}
}

func finalMsg(text string) *ports.Message {
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Model:      "hugo/smart",
		StopReason: ports.StopReasonEndTurn,
		Usage:      ports.TokenUsage{InputTokens: 12, OutputTokens: 6},
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: text}},
	}
}

func listAllEvents(t *testing.T, ctx context.Context, lg *eventlog.Log, botID, convID string) []gen.EventEnvelope {
	t.Helper()
	evs, err := lg.ListAfter(ctx, eventlog.ListFilter{
		BotID:          botID,
		ConversationID: convID,
		SinceSeq:       0,
		Limit:          200,
	})
	if err != nil {
		t.Fatalf("ListAfter: %v", err)
	}
	return evs
}

func findToolResultContent(t *testing.T, reqs []ports.TurnRequest, callID string) (string, bool) {
	t.Helper()
	for _, req := range reqs {
		for _, msg := range req.Messages {
			for _, b := range msg.Blocks {
				if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil && b.ToolOutput.ToolCallID == callID {
					return b.ToolOutput.Content, true
				}
			}
		}
	}
	return "", false
}

func assertNoStringAnywhere(t *testing.T, h *testHarness, needle string) {
	t.Helper()

	// 1. Model transcript requests.
	for i, req := range h.driver.Requests() {
		raw, err := json.Marshal(req)
		if err != nil {
			t.Fatalf("marshal request %d: %v", i, err)
		}
		if strings.Contains(string(raw), needle) {
			t.Fatalf("secret value leaked into model TurnRequest[%d]", i)
		}
	}

	// 2. Raw SQLite events table.
	rows, err := h.db.Query(`SELECT type, data, payload FROM events`)
	if err != nil {
		t.Fatalf("query events: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var evType, data, payload string
		if err := rows.Scan(&evType, &data, &payload); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		if strings.Contains(data, needle) || strings.Contains(payload, needle) {
			t.Fatalf("secret value leaked into SQLite events row (type=%s)", evType)
		}
	}

	// 3. Raw SQLite run_checkpoints and run_checkpoint_waits tables.
	cpRows, err := h.db.Query(`SELECT payload_json, result_json FROM run_checkpoints`)
	if err != nil {
		t.Fatalf("query run_checkpoints: %v", err)
	}
	defer cpRows.Close()
	for cpRows.Next() {
		var p, r string
		if err := cpRows.Scan(&p, &r); err != nil {
			t.Fatalf("scan checkpoint: %v", err)
		}
		if strings.Contains(p, needle) || strings.Contains(r, needle) {
			t.Fatalf("secret value leaked into run_checkpoints")
		}
	}

	wRows, err := h.db.Query(`SELECT result_json FROM run_checkpoint_waits`)
	if err != nil {
		t.Fatalf("query run_checkpoint_waits: %v", err)
	}
	defer wRows.Close()
	for wRows.Next() {
		var r string
		if err := wRows.Scan(&r); err != nil {
			t.Fatalf("scan checkpoint wait: %v", err)
		}
		if strings.Contains(r, needle) {
			t.Fatalf("secret value leaked into run_checkpoint_waits")
		}
	}

	// 4. Structured logs.
	if strings.Contains(h.logBuf.String(), needle) {
		t.Fatalf("secret value leaked into structured logs")
	}

	// 5. OTel spans and attributes.
	for _, sp := range h.spans.GetSpans() {
		if strings.Contains(sp.Name, needle) {
			t.Fatalf("secret value leaked into span name")
		}
		for _, attr := range sp.Attributes {
			if strings.Contains(attr.Value.Emit(), needle) {
				t.Fatalf("secret value leaked into span attribute %s", attr.Key)
			}
		}
		for _, ev := range sp.Events {
			if strings.Contains(ev.Name, needle) {
				t.Fatalf("secret value leaked into span event name")
			}
			for _, attr := range ev.Attributes {
				if strings.Contains(attr.Value.Emit(), needle) {
					t.Fatalf("secret value leaked into span event attribute %s", attr.Key)
				}
			}
		}
	}
}

// TestAC1_RequestSecretStoresInKeychainWithoutTranscriptOrEventLogLeak verifies RUN-ASK AC-1:
// Given request_secret(name=crm_password) is answered, when the transcript and event log are
// searched, then the value appears nowhere and the tool result is `stored: crm_password`.
func TestAC1_RequestSecretStoresInKeychainWithoutTranscriptOrEventLogLeak(t *testing.T) {
	const secretValue = "Crm#Pass!987654_NeverLeak"
	ctx := ports.WithAccount(context.Background(), acctAcme)

	h := newTestHarness(t, []*ports.Message{
		toolCallMsg(ports.ToolCall{
			ID:        "call_secret_1",
			Name:      ask.ToolRequestSecret,
			Arguments: json.RawMessage(`{"name":"crm_password","prompt":"Enter your CRM password","site":"crm.acme.test"}`),
		}),
		finalMsg("Thanks — I will reference crm_password from the keychain."),
	}, nil)

	parkRes, err := h.manager.Execute(ctx, &loop.Run{
		ID:             "run_secret_ac1",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		PolicyMode:     ports.PolicyModeAsk,
		Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-ask", Model: "hugo/smart"}},
		History:        []ports.Message{userMsg("Connect to Acme CRM")},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if parkRes.Status != loop.StatusWaitingUser || parkRes.WaitKind != park.WaitKindSecret {
		t.Fatalf("Execute status=%q waitKind=%q, want waiting_user/request_secret", parkRes.Status, parkRes.WaitKind)
	}

	card, err := h.toolset.GetSecretCard(ctx, parkRes.WaitID)
	if err != nil {
		t.Fatalf("GetSecretCard: %v", err)
	}
	if !card.Masked || card.SecretName != "crm_password" || card.KeychainRef != "keychain:crm_password" || card.Status != ask.CardStatusPending {
		t.Fatalf("unexpected SecretCard: %+v", card)
	}

	ansRes, err := h.toolset.AnswerSecret(ctx, ask.SecretAnswerInput{
		CardID:         card.ID,
		Value:          secretValue,
		AnsweredBy:     ownerAcme,
		IdempotencyKey: "idem-secret-ac1",
	})
	if err != nil {
		t.Fatalf("AnswerSecret: %v", err)
	}
	if ansRes.Card.Status != ask.CardStatusAnswered {
		t.Fatalf("card status = %q, want answered", ansRes.Card.Status)
	}
	if ansRes.Resume == nil || ansRes.Resume.Status != loop.StatusDone {
		t.Fatalf("resume result = %+v, want done", ansRes.Resume)
	}
	if ansRes.UserAnswer.ToolOutput == nil || ansRes.UserAnswer.ToolOutput.Content != "stored: crm_password" {
		t.Fatalf("UserAnswer.ToolOutput = %+v, want content 'stored: crm_password'", ansRes.UserAnswer.ToolOutput)
	}

	// Verify secret is persisted in keychain under crm_password.
	storedVal, err := h.secrets.Get(ctx, "keychain:crm_password")
	if err != nil {
		t.Fatalf("secrets.Get(keychain:crm_password): %v", err)
	}
	if storedVal != secretValue {
		t.Fatalf("keychain value mismatch")
	}

	// Verify the model transcript received exact tool result `stored: crm_password`.
	gotToolResult, ok := findToolResultContent(t, h.driver.Requests(), "call_secret_1")
	if !ok {
		t.Fatalf("missing tool_result for call_secret_1 in model transcript")
	}
	if gotToolResult != "stored: crm_password" {
		t.Fatalf("model tool_result = %q, want %q", gotToolResult, "stored: crm_password")
	}

	// Verify the secret value (and its encoded forms) appears NOWHERE in transcript, event log, checkpoints, logs, or spans.
	assertNoStringAnywhere(t, h, secretValue)
	assertNoStringAnywhere(t, h, url.QueryEscape(secretValue))
	assertNoStringAnywhere(t, h, base64.StdEncoding.EncodeToString([]byte(secretValue)))

	// Verify question.asked and question.answered events were emitted with only the secret name.
	var sawAsked, sawAnswered bool
	for _, env := range listAllEvents(t, ctx, h.events, botAtlas, convOne) {
		switch env.Type {
		case string(gen.EventTypeQuestionAsked):
			var ev gen.QuestionAskedEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("unmarshal question.asked: %v", err)
			}
			if ev.ID == card.ID && ev.Kind == park.WaitKindSecret {
				sawAsked = true
			}
		case string(gen.EventTypeQuestionAnswered):
			var ev gen.QuestionAnsweredEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("unmarshal question.answered: %v", err)
			}
			if ev.ID == card.ID && ev.Selected == "crm_password" && ev.Answered != nil && *ev.Answered {
				sawAnswered = true
			}
		}
	}
	if !sawAsked || !sawAnswered {
		t.Fatalf("expected question.asked=%v and question.answered=%v", sawAsked, sawAnswered)
	}

	t.Run("CancelSecretLeavesKeychainEmpty", func(t *testing.T) {
		hCancel := newTestHarness(t, []*ports.Message{
			toolCallMsg(ports.ToolCall{
				ID:        "call_secret_cancel",
				Name:      ask.ToolRequestSecret,
				Arguments: json.RawMessage(`{"name":"erp_token"}`),
			}),
			finalMsg("Understood, skipping ERP connection."),
		}, nil)

		pRes, err := hCancel.manager.Execute(ctx, &loop.Run{
			ID:             "run_secret_cancel",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_sec_cancel",
			PolicyMode:     ports.PolicyModeAsk,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-ask", Model: "hugo/smart"}},
			History:        []ports.Message{userMsg("Connect to ERP")},
		})
		if err != nil || pRes.Status != loop.StatusWaitingUser {
			t.Fatalf("Execute=(%+v, %v), want waiting_user", pRes, err)
		}

		cRes, err := hCancel.toolset.AnswerSecret(ctx, ask.SecretAnswerInput{
			CardID:     pRes.WaitID,
			Cancelled:  true,
			AnsweredBy: ownerAcme,
		})
		if err != nil {
			t.Fatalf("AnswerSecret(cancelled): %v", err)
		}
		if cRes.Card.Status != ask.CardStatusCancelled || cRes.Resume == nil || cRes.Resume.Status != loop.StatusDone {
			t.Fatalf("unexpected cancel result: %+v", cRes)
		}
		if _, err := hCancel.secrets.Get(ctx, "keychain:erp_token"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("keychain should not have erp_token after cancel, got err=%v", err)
		}
		got, ok := findToolResultContent(t, hCancel.driver.Requests(), "call_secret_cancel")
		if !ok || got != ask.ResultCancelled {
			t.Fatalf("tool result = (%q, %v), want (%q, true)", got, ok, ask.ResultCancelled)
		}
	})

	t.Run("SecretRedactionInErrorsFormattingAndUnknownFields", func(t *testing.T) {
		in := ask.SecretAnswerInput{
			CardID:     "sec_1",
			Value:      secretValue,
			AnsweredBy: ownerAcme,
		}
		if strings.Contains(in.String(), secretValue) {
			t.Fatalf("SecretAnswerInput.String() leaked secret value")
		}
		var buf bytes.Buffer
		slog.New(slog.NewJSONHandler(&buf, nil)).Info("check", slog.Any("input", in))
		if strings.Contains(buf.String(), secretValue) {
			t.Fatalf("SecretAnswerInput.LogValue() leaked secret value")
		}

		// Model attempting to supply a raw `value` field in request_secret arguments is rejected without echoing.
		ts, err := ask.New(ask.Config{
			Secrets: failingSecrets{err: fmt.Errorf("backend failed for %s and %s", secretValue, base64.StdEncoding.EncodeToString([]byte(secretValue)))},
		})
		if err != nil {
			t.Fatalf("ask.New: %v", err)
		}
		res, err := ts.RequestSecretHandler(ctx, loop.ToolContext{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     "run_unknown_field",
			Call: ports.ToolCall{
				ID:        "c1",
				Name:      ask.ToolRequestSecret,
				Arguments: json.RawMessage(`{"name":"crm_password","value":"` + secretValue + `"}`),
			},
		})
		if err == nil || !res.IsError {
			t.Fatalf("expected error for unknown value field, got res=%+v err=%v", res, err)
		}
		if strings.Contains(err.Error(), secretValue) || strings.Contains(res.Content, secretValue) {
			t.Fatalf("secret value leaked in unknown-field rejection error")
		}

		// Failing keychain backend error must have raw and base64 secret values scrubbed.
		_, waitErr := ts.RequestSecretHandler(ctx, loop.ToolContext{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     "run_put_fail",
			Call: ports.ToolCall{
				ID:        "c2",
				Name:      ask.ToolRequestSecret,
				Arguments: json.RawMessage(`{"name":"crm_password"}`),
			},
		})
		wu, ok := park.AsWaitUser(waitErr)
		if !ok {
			t.Fatalf("expected WaitUserError, got %v", waitErr)
		}
		_, putErr := ts.AnswerSecret(ctx, ask.SecretAnswerInput{
			CardID:     wu.Request.WaitID,
			Value:      secretValue,
			AnsweredBy: ownerAcme,
		})
		if putErr == nil {
			t.Fatal("expected error from failing secrets store")
		}
		if strings.Contains(putErr.Error(), secretValue) || strings.Contains(putErr.Error(), base64.StdEncoding.EncodeToString([]byte(secretValue))) {
			t.Fatalf("secret value leaked in keychain error: %v", putErr)
		}
	})
}

// TestAC2_SignInCancelResumesWithCancelledAndNoAutoRetry verifies RUN-ASK AC-2:
// Given the person cancels a sign-in request, when the run resumes, then the tool
// result is `cancelled` and the bot does not retry on its own.
func TestAC2_SignInCancelResumesWithCancelledAndNoAutoRetry(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)

	t.Run("PersonCancelsSignIn_ResumesCancelledWithoutRetry", func(t *testing.T) {
		h := newTestHarness(t, []*ports.Message{
			toolCallMsg(ports.ToolCall{
				ID:        "call_signin_1",
				Name:      ask.ToolRequestSignIn,
				Arguments: json.RawMessage(`{"site":"github.com","reason":"Sign in to review pull requests"}`),
			}),
			finalMsg("Sign-in to github.com was cancelled, so I have stopped and will not retry."),
		}, nil)

		parkRes, err := h.manager.Execute(ctx, &loop.Run{
			ID:             "run_signin_cancel",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_signin_cancel",
			PolicyMode:     ports.PolicyModeAsk,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-ask", Model: "hugo/smart"}},
			History:        []ports.Message{userMsg("Check my GitHub pull requests")},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if parkRes.Status != loop.StatusWaitingUser || parkRes.WaitKind != park.WaitKindSignIn {
			t.Fatalf("Execute status=%q waitKind=%q, want waiting_user/request_sign_in", parkRes.Status, parkRes.WaitKind)
		}

		req, err := h.toolset.GetSignInRequest(ctx, parkRes.WaitID)
		if err != nil {
			t.Fatalf("GetSignInRequest: %v", err)
		}
		if req.Status != ask.SignInStatusPending || req.Site != "github.com" || req.ComputerID != "comp_atlas_1" {
			t.Fatalf("unexpected SignInRequest: %+v", req)
		}

		cancelRes, err := h.toolset.CancelSignIn(ctx, ask.CancelSignInInput{
			RequestID:      req.ID,
			AnsweredBy:     ownerAcme,
			IdempotencyKey: "cancel-signin-1",
		})
		if err != nil {
			t.Fatalf("CancelSignIn: %v", err)
		}
		if cancelRes.Request.Status != ask.SignInStatusCancelled {
			t.Fatalf("status = %q, want cancelled", cancelRes.Request.Status)
		}
		if cancelRes.Resume == nil || cancelRes.Resume.Status != loop.StatusDone {
			t.Fatalf("resume = %+v, want done", cancelRes.Resume)
		}
		if cancelRes.UserAnswer.ToolOutput == nil || cancelRes.UserAnswer.ToolOutput.Content != ask.ResultCancelled {
			t.Fatalf("UserAnswer.ToolOutput = %+v, want 'cancelled'", cancelRes.UserAnswer.ToolOutput)
		}

		gotToolResult, ok := findToolResultContent(t, h.driver.Requests(), "call_signin_1")
		if !ok || gotToolResult != ask.ResultCancelled {
			t.Fatalf("transcript tool_result = (%q, %v), want (%q, true)", gotToolResult, ok, ask.ResultCancelled)
		}

		allReqs, err := h.toolset.ListSignInRequests(ctx, botAtlas)
		if err != nil {
			t.Fatalf("ListSignInRequests: %v", err)
		}
		if len(allReqs) != 1 {
			t.Fatalf("sign-in requests created = %d, want 1 (no retry)", len(allReqs))
		}

		var requestedCount, finishedCancelledCount int
		for _, env := range listAllEvents(t, ctx, h.events, botAtlas, "conv_signin_cancel") {
			switch env.Type {
			case string(gen.EventTypeSigninRequested):
				requestedCount++
			case string(gen.EventTypeSigninFinished):
				var ev gen.SigninFinishedEvent
				if err := json.Unmarshal(env.Data, &ev); err != nil {
					t.Fatalf("unmarshal signin.finished: %v", err)
				}
				if ev.RequestID == req.ID && ev.Status == ask.SignInStatusCancelled {
					finishedCancelledCount++
				}
			}
		}
		if requestedCount != 1 || finishedCancelledCount != 1 {
			t.Fatalf("signin.requested=%d signin.finished(cancelled)=%d, want 1/1", requestedCount, finishedCancelledCount)
		}
	})

	t.Run("StubbornModelAutoRetrySuppressedInSameRun", func(t *testing.T) {
		h := newTestHarness(t, []*ports.Message{
			toolCallMsg(ports.ToolCall{
				ID:        "call_signin_orig",
				Name:      ask.ToolRequestSignIn,
				Arguments: json.RawMessage(`{"site":"github.com","reason":"Login required"}`),
			}),
			// Model attempts to retry on its own using a URL + www variant in the same run.
			toolCallMsg(ports.ToolCall{
				ID:        "call_signin_retry",
				Name:      ask.ToolRequestSignIn,
				Arguments: json.RawMessage(`{"site":"https://www.GitHub.com:443/login?next=/pulls","reason":"Retrying login"}`),
			}),
			finalMsg("Stopped after cancellation."),
		}, nil)

		parkRes, err := h.manager.Execute(ctx, &loop.Run{
			ID:             "run_signin_retry_guard",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_signin_retry_guard",
			PolicyMode:     ports.PolicyModeAsk,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-ask", Model: "hugo/smart"}},
			History:        []ports.Message{userMsg("Open GitHub")},
		})
		if err != nil || parkRes.Status != loop.StatusWaitingUser {
			t.Fatalf("Execute=(%+v, %v), want waiting_user", parkRes, err)
		}

		cancelRes, err := h.toolset.CancelSignIn(ctx, ask.CancelSignInInput{
			RequestID:  parkRes.WaitID,
			AnsweredBy: ownerAcme,
		})
		if err != nil {
			t.Fatalf("CancelSignIn: %v", err)
		}
		// Even though the model tried to call request_sign_in again, the tool did NOT park
		// or create a second SignInRequest; the run finished cleanly with `cancelled`.
		if cancelRes.Resume == nil || cancelRes.Resume.Status != loop.StatusDone {
			t.Fatalf("resume status = %+v, want done (retry must not re-park)", cancelRes.Resume)
		}

		retryResult, ok := findToolResultContent(t, h.driver.Requests(), "call_signin_retry")
		if !ok || retryResult != ask.ResultCancelled {
			t.Fatalf("retry tool_result = (%q, %v), want (%q, true)", retryResult, ok, ask.ResultCancelled)
		}

		allReqs, err := h.toolset.ListSignInRequests(ctx, botAtlas)
		if err != nil {
			t.Fatalf("ListSignInRequests: %v", err)
		}
		if len(allReqs) != 1 {
			t.Fatalf("sign-in requests created = %d, want 1 (duplicate retry must not create request)", len(allReqs))
		}

		var requestedCount int
		for _, env := range listAllEvents(t, ctx, h.events, botAtlas, "conv_signin_retry_guard") {
			if env.Type == string(gen.EventTypeSigninRequested) {
				requestedCount++
			}
		}
		if requestedCount != 1 {
			t.Fatalf("signin.requested events = %d, want 1", requestedCount)
		}
	})

	t.Run("TakeOverAndFinishSignInHappyPath", func(t *testing.T) {
		h := newTestHarness(t, []*ports.Message{
			toolCallMsg(ports.ToolCall{
				ID:        "call_signin_ok",
				Name:      ask.ToolRequestSignIn,
				Arguments: json.RawMessage(`{"site":"linkedin.com","reason":"2FA required","handoff_mode":"provider_live_view","backend_kind":"browserbase-mcp"}`),
			}),
			finalMsg("Great, continuing now that you signed in."),
		}, nil)

		parkRes, err := h.manager.Execute(ctx, &loop.Run{
			ID:             "run_signin_finish",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_signin_finish",
			PolicyMode:     ports.PolicyModeAsk,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-ask", Model: "hugo/smart"}},
			History:        []ports.Message{userMsg("Check LinkedIn")},
		})
		if err != nil || parkRes.Status != loop.StatusWaitingUser {
			t.Fatalf("Execute=(%+v, %v), want waiting_user", parkRes, err)
		}

		taken, err := h.toolset.TakeOverSignIn(ctx, ask.TakeOverSignInInput{
			RequestID:      parkRes.WaitID,
			Actor:          ownerAcme,
			IdempotencyKey: "takeover-1",
		})
		if err != nil || taken.Status != ask.SignInStatusTakenOver || taken.HandoffMode != ask.HandoffModeProviderLiveView {
			t.Fatalf("TakeOverSignIn=(%+v, %v)", taken, err)
		}
		// Idempotent takeover replay.
		takenAgain, err := h.toolset.TakeOverSignIn(ctx, ask.TakeOverSignInInput{
			RequestID:      parkRes.WaitID,
			Actor:          ownerAcme,
			IdempotencyKey: "takeover-1",
		})
		if err != nil || takenAgain.Status != ask.SignInStatusTakenOver {
			t.Fatalf("TakeOverSignIn replay=(%+v, %v)", takenAgain, err)
		}

		finRes, err := h.toolset.FinishSignIn(ctx, ask.FinishSignInInput{
			RequestID:      parkRes.WaitID,
			AnsweredBy:     ownerAcme,
			IdempotencyKey: "finish-1",
		})
		if err != nil {
			t.Fatalf("FinishSignIn: %v", err)
		}
		if finRes.Request.Status != ask.SignInStatusFinished || finRes.Resume == nil || finRes.Resume.Status != loop.StatusDone {
			t.Fatalf("FinishSignIn=(%+v)", finRes)
		}
		got, ok := findToolResultContent(t, h.driver.Requests(), "call_signin_ok")
		if !ok || got != ask.ResultSignInFinished {
			t.Fatalf("tool result = (%q, %v), want (%q, true)", got, ok, ask.ResultSignInFinished)
		}
	})
}

// TestAC3_AskToolsSuiteUntrustedPolicyTenantIsolationIdempotencyAndConcurrency verifies RUN-ASK AC-3:
// clean-checkout suite covering ask_user (multiple-choice, free-text, cancel), F2 untrusted-source
// rejection, real policy engine hard-block enforcement, tenant isolation, idempotency, expiry,
// telemetry/redaction hygiene, and concurrent access under -race.
func TestAC3_AskToolsSuiteUntrustedPolicyTenantIsolationIdempotencyAndConcurrency(t *testing.T) {
	ctxAcme := ports.WithAccount(context.Background(), acctAcme)
	ctxGlobex := ports.WithAccount(context.Background(), acctGlobex)

	t.Run("AskUserMultipleChoiceFreeTextAndCancel", func(t *testing.T) {
		h := newTestHarness(t, []*ports.Message{
			toolCallMsg(ports.ToolCall{
				ID:        "call_ask_choice",
				Name:      ask.ToolAskUser,
				Arguments: json.RawMessage(`{"prompt":"Which environment should I deploy to?","choices":["staging","prod"]}`),
			}),
			toolCallMsg(ports.ToolCall{
				ID:        "call_ask_free",
				Name:      ask.ToolAskUser,
				Arguments: json.RawMessage(`{"question":"What release note should I attach?"}`),
			}),
			finalMsg("Deploying to staging with your release note."),
		}, nil)

		p1, err := h.manager.Execute(ctxAcme, &loop.Run{
			ID:             "run_ask_multi",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_ask_multi",
			PolicyMode:     ports.PolicyModeAsk,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-ask", Model: "hugo/smart"}},
			History:        []ports.Message{userMsg("Ship release")},
		})
		if err != nil || p1.Status != loop.StatusWaitingUser || p1.WaitKind != park.WaitKindAskUser {
			t.Fatalf("Execute p1=(%+v, %v)", p1, err)
		}

		card1, err := h.toolset.GetQuestionCard(ctxAcme, p1.WaitID)
		if err != nil || card1.Mode != ask.QuestionModeChoice || !slices.Equal(card1.Choices, []string{"staging", "prod"}) {
			t.Fatalf("card1=(%+v, %v)", card1, err)
		}

		// Invalid option must be rejected without consuming the card.
		if _, err := h.toolset.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
			CardID:     card1.ID,
			Selected:   "invalid_env",
			AnsweredBy: ownerAcme,
		}); !errors.Is(err, ask.ErrInvalidChoice) {
			t.Fatalf("expected ErrInvalidChoice, got %v", err)
		}

		// Valid option resumes the run, which then parks on the second free-text question.
		a1, err := h.toolset.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
			CardID:         card1.ID,
			Selected:       "staging",
			AnsweredBy:     ownerAcme,
			IdempotencyKey: "ans-choice-1",
		})
		if err != nil {
			t.Fatalf("AnswerQuestion choice: %v", err)
		}
		if a1.Resume == nil || a1.Resume.Status != loop.StatusWaitingUser {
			t.Fatalf("expected repark on second ask_user, got %+v", a1.Resume)
		}

		// Idempotent replay returns cached result without error.
		a1Replay, err := h.toolset.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
			CardID:         card1.ID,
			Selected:       "staging",
			AnsweredBy:     ownerAcme,
			IdempotencyKey: "ans-choice-1",
		})
		if err != nil || a1Replay.Card.Status != ask.CardStatusAnswered {
			t.Fatalf("idempotent replay failed: (%+v, %v)", a1Replay, err)
		}

		// Different idempotency key on resolved card fails with ErrCardAlreadyResolved.
		if _, err := h.toolset.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
			CardID:         card1.ID,
			Selected:       "prod",
			AnsweredBy:     ownerAcme,
			IdempotencyKey: "ans-choice-2",
		}); !errors.Is(err, ask.ErrCardAlreadyResolved) {
			t.Fatalf("expected ErrCardAlreadyResolved, got %v", err)
		}

		card2, err := h.toolset.GetQuestionCard(ctxAcme, a1.Resume.WaitID)
		if err != nil || card2.Mode != ask.QuestionModeFreeText {
			t.Fatalf("card2=(%+v, %v)", card2, err)
		}

		a2, err := h.toolset.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
			CardID:     card2.ID,
			Text:       "Fix retry backoff",
			AnsweredBy: ownerAcme,
		})
		if err != nil || a2.Resume == nil || a2.Resume.Status != loop.StatusDone {
			t.Fatalf("AnswerQuestion free-text=(%+v, %v)", a2, err)
		}

		r1, ok1 := findToolResultContent(t, h.driver.Requests(), "call_ask_choice")
		r2, ok2 := findToolResultContent(t, h.driver.Requests(), "call_ask_free")
		if !ok1 || r1 != "staging" || !ok2 || r2 != "Fix retry backoff" {
			t.Fatalf("tool results = (%q/%v, %q/%v)", r1, ok1, r2, ok2)
		}
	})

	t.Run("UntrustedOriginsNeverAnswerQuestionSecretOrSignIn", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 30, 0, 0, time.UTC))
		secrets := fakes.NewMemorySecrets()
		ts, err := ask.New(ask.Config{Secrets: secrets, Clock: clk})
		if err != nil {
			t.Fatalf("ask.New: %v", err)
		}

		_, qErr := ts.AskUserHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_u1",
			Call: ports.ToolCall{ID: "c_q", Name: ask.ToolAskUser, Arguments: json.RawMessage(`{"prompt":"Proceed?","choices":["yes","no"]}`)},
		})
		qWait, _ := park.AsWaitUser(qErr)

		_, sErr := ts.RequestSecretHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_u2",
			Call: ports.ToolCall{ID: "c_s", Name: ask.ToolRequestSecret, Arguments: json.RawMessage(`{"name":"api_key_test"}`)},
		})
		sWait, _ := park.AsWaitUser(sErr)

		_, siErr := ts.RequestSignInHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_u3",
			Call: ports.ToolCall{ID: "c_si", Name: ask.ToolRequestSignIn, Arguments: json.RawMessage(`{"site":"example.com"}`)},
		})
		siWait, _ := park.AsWaitUser(siErr)

		badCases := []struct {
			actor     string
			origin    string
			untrusted bool
		}{
			{actor: ownerAcme, origin: "user", untrusted: true},
			{actor: ownerAcme, origin: "browser", untrusted: false},
			{actor: ownerAcme, origin: "email", untrusted: false},
			{actor: ownerAcme, origin: "file", untrusted: false},
			{actor: ownerAcme, origin: "mcp", untrusted: false},
			{actor: ownerAcme, origin: "bot", untrusted: false},
			{actor: ownerAcme, origin: "webhook", untrusted: false},
			{actor: "bot:atlas", origin: "user", untrusted: false},
			{actor: "mcp:github", origin: "person", untrusted: false},
		}

		for _, bc := range badCases {
			if _, err := ts.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
				CardID: qWait.Request.WaitID, Selected: "yes", AnsweredBy: bc.actor, Origin: bc.origin, Untrusted: bc.untrusted,
			}); !errors.Is(err, ask.ErrUntrustedAnswer) {
				t.Fatalf("AnswerQuestion(%+v) err=%v, want ErrUntrustedAnswer", bc, err)
			}
			if _, err := ts.AnswerSecret(ctxAcme, ask.SecretAnswerInput{
				CardID: sWait.Request.WaitID, Value: "injected", AnsweredBy: bc.actor, Origin: bc.origin, Untrusted: bc.untrusted,
			}); !errors.Is(err, ask.ErrUntrustedAnswer) {
				t.Fatalf("AnswerSecret(%+v) err=%v, want ErrUntrustedAnswer", bc, err)
			}
			if _, err := ts.TakeOverSignIn(ctxAcme, ask.TakeOverSignInInput{
				RequestID: siWait.Request.WaitID, Actor: bc.actor, Origin: bc.origin, Untrusted: bc.untrusted,
			}); !errors.Is(err, ask.ErrUntrustedAnswer) {
				t.Fatalf("TakeOverSignIn(%+v) err=%v, want ErrUntrustedAnswer", bc, err)
			}
			if _, err := ts.FinishSignIn(ctxAcme, ask.FinishSignInInput{
				RequestID: siWait.Request.WaitID, AnsweredBy: bc.actor, Origin: bc.origin, Untrusted: bc.untrusted,
			}); !errors.Is(err, ask.ErrUntrustedAnswer) {
				t.Fatalf("FinishSignIn(%+v) err=%v, want ErrUntrustedAnswer", bc, err)
			}
			if _, err := ts.CancelSignIn(ctxAcme, ask.CancelSignInInput{
				RequestID: siWait.Request.WaitID, AnsweredBy: bc.actor, Origin: bc.origin, Untrusted: bc.untrusted,
			}); !errors.Is(err, ask.ErrUntrustedAnswer) {
				t.Fatalf("CancelSignIn(%+v) err=%v, want ErrUntrustedAnswer", bc, err)
			}
		}

		// Keychain must remain untouched after all rejected untrusted attempts.
		if _, err := secrets.Get(ctxAcme, "keychain:api_key_test"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("untrusted secret attempt mutated keychain: err=%v", err)
		}
	})

	t.Run("TenantIsolationAndPolicyHardBlocks", func(t *testing.T) {
		h := newTestHarness(t, []*ports.Message{
			toolCallMsg(ports.ToolCall{
				ID:        "call_blocked_site",
				Name:      ask.ToolRequestSignIn,
				Arguments: json.RawMessage(`{"site":"blocked.example","reason":"Login"}`),
			}),
			finalMsg("Blocked site denied by policy."),
		}, []string{"blocked.example"})

		res, err := h.manager.Execute(ctxAcme, &loop.Run{
			ID:             "run_blocked_site",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_blocked_site",
			PolicyMode:     ports.PolicyModeFull,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-ask", Model: "hugo/smart"}},
			History:        []ports.Message{userMsg("Log in to blocked.example")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute blocked site = (%+v, %v), want done after policy deny", res, err)
		}
		got, ok := findToolResultContent(t, h.driver.Requests(), "call_blocked_site")
		if !ok || !strings.Contains(got, "denied") {
			t.Fatalf("expected policy denial for blocked site, got (%q, %v)", got, ok)
		}
		reqs, err := h.toolset.ListSignInRequests(ctxAcme, botAtlas)
		if err != nil || len(reqs) != 0 {
			t.Fatalf("blocked site must not create SignInRequest, got %d", len(reqs))
		}

		// Cross-tenant access must return ErrNotFound (404) without leaking existence.
		_, qErr := h.toolset.AskUserHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_iso_1",
			Call: ports.ToolCall{ID: "c1", Name: ask.ToolAskUser, Arguments: json.RawMessage(`{"prompt":"Region?"}`)},
		})
		qWait, _ := park.AsWaitUser(qErr)

		_, sErr := h.toolset.RequestSecretHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_iso_2",
			Call: ports.ToolCall{ID: "c2", Name: ask.ToolRequestSecret, Arguments: json.RawMessage(`{"name":"tenant_secret"}`)},
		})
		sWait, _ := park.AsWaitUser(sErr)

		_, siErr := h.toolset.RequestSignInHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_iso_3",
			Call: ports.ToolCall{ID: "c3", Name: ask.ToolRequestSignIn, Arguments: json.RawMessage(`{"site":"github.com"}`)},
		})
		siWait, _ := park.AsWaitUser(siErr)

		if _, err := h.toolset.GetQuestionCard(ctxGlobex, qWait.Request.WaitID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant GetQuestionCard err=%v, want ErrNotFound", err)
		}
		if _, err := h.toolset.AnswerQuestion(ctxGlobex, ask.QuestionAnswerInput{
			CardID: qWait.Request.WaitID, Text: "us-east", AnsweredBy: "owner@globex.test",
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant AnswerQuestion err=%v, want ErrNotFound", err)
		}
		if _, err := h.toolset.GetSecretCard(ctxGlobex, sWait.Request.WaitID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant GetSecretCard err=%v, want ErrNotFound", err)
		}
		if _, err := h.toolset.AnswerSecret(ctxGlobex, ask.SecretAnswerInput{
			CardID: sWait.Request.WaitID, Value: "x", AnsweredBy: "owner@globex.test",
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant AnswerSecret err=%v, want ErrNotFound", err)
		}
		if _, err := h.toolset.GetSignInRequest(ctxGlobex, siWait.Request.WaitID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant GetSignInRequest err=%v, want ErrNotFound", err)
		}
		if _, err := h.toolset.CancelSignIn(ctxGlobex, ask.CancelSignInInput{
			RequestID: siWait.Request.WaitID, AnsweredBy: "owner@globex.test",
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant CancelSignIn err=%v, want ErrNotFound", err)
		}

		// List calls scoped strictly to caller's tenant.
		gQuestions, err := h.toolset.ListPendingQuestions(ctxGlobex, "")
		if err != nil || len(gQuestions) != 0 {
			t.Fatalf("globex ListPendingQuestions = (%d, %v), want 0", len(gQuestions), err)
		}
		gSecrets, err := h.toolset.ListPendingSecrets(ctxGlobex, "")
		if err != nil || len(gSecrets) != 0 {
			t.Fatalf("globex ListPendingSecrets = (%d, %v), want 0", len(gSecrets), err)
		}
		gSignIns, err := h.toolset.ListSignInRequests(ctxGlobex, "")
		if err != nil || len(gSignIns) != 0 {
			t.Fatalf("globex ListSignInRequests = (%d, %v), want 0", len(gSignIns), err)
		}
	})

	t.Run("ValidationExpiryTelemetryAndConcurrency", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
		var logBuf bytes.Buffer
		spanExp := tracetest.NewInMemoryExporter()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spanExp))
		defer func() { _ = tp.Shutdown(context.Background()) }()
		providers := &telemetry.Providers{
			TracerProvider: tp,
			Logger:         telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge()),
		}

		ts, err := ask.New(ask.Config{
			Secrets:   fakes.NewMemorySecrets(),
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("ask.New: %v", err)
		}

		// Invalid secret names and URL userinfo in site must be rejected.
		for _, badName := range []string{"", " ", "../escape", "foo/../bar", "keychain:foo", "has space", "/leading", "trailing/"} {
			if _, err := ask.ValidateSecretName(badName); err == nil {
				t.Fatalf("ValidateSecretName(%q) unexpectedly succeeded", badName)
			}
		}
		if _, err := ts.RequestSignInHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_cred_url",
			Call: ports.ToolCall{
				ID:        "c_url",
				Name:      ask.ToolRequestSignIn,
				Arguments: json.RawMessage(`{"site":"https://alice:hunter2@github.com/login"}`),
			},
		}); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for URL userinfo in site, got %v", err)
		}

		// Card expiry: answering after expiry returns ErrCardExpired, cancelling still succeeds.
		_, expErr := ts.AskUserHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_exp",
			Call: ports.ToolCall{
				ID:        "c_exp",
				Name:      ask.ToolAskUser,
				Arguments: json.RawMessage(`{"prompt":"Quick check?","expires_in_sec":10}`),
			},
		})
		expWait, _ := park.AsWaitUser(expErr)
		clk.Advance(11 * time.Second)
		if _, err := ts.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
			CardID: expWait.Request.WaitID, Text: "late", AnsweredBy: ownerAcme,
		}); !errors.Is(err, ask.ErrCardExpired) {
			t.Fatalf("expected ErrCardExpired, got %v", err)
		}
		if _, err := ts.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
			CardID: expWait.Request.WaitID, Cancelled: true, AnsweredBy: ownerAcme,
		}); err != nil {
			t.Fatalf("cancel on expired card should succeed, got %v", err)
		}

		// Concurrent AnswerQuestion attempts on the same card must have exactly one winner.
		_, raceErr := ts.AskUserHandler(ctxAcme, loop.ToolContext{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_race",
			Call: ports.ToolCall{
				ID:        "c_race",
				Name:      ask.ToolAskUser,
				Arguments: json.RawMessage(`{"prompt":"Pick one","choices":["a","b"]}`),
			},
		})
		raceWait, _ := park.AsWaitUser(raceErr)

		const workers = 16
		var (
			wg      sync.WaitGroup
			mu      sync.Mutex
			winners int
			errs    int
		)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, aErr := ts.AnswerQuestion(ctxAcme, ask.QuestionAnswerInput{
					CardID:         raceWait.Request.WaitID,
					Selected:       "a",
					AnsweredBy:     ownerAcme,
					IdempotencyKey: fmt.Sprintf("race-%d", idx),
				})
				mu.Lock()
				if aErr == nil {
					winners++
				} else if errors.Is(aErr, ask.ErrCardAlreadyResolved) {
					errs++
				}
				mu.Unlock()
			}(i)
		}
		wg.Wait()
		if winners != 1 || errs != workers-1 {
			t.Fatalf("concurrent answers: winners=%d conflicts=%d, want 1/%d", winners, errs, workers-1)
		}

		// Structured logs must emit run.run_ask and never contain actor emails or card prompts.
		logs := logBuf.String()
		if !strings.Contains(logs, ask.EventRunAsk) {
			t.Fatalf("expected structured log event %q in logs", ask.EventRunAsk)
		}
		for _, forbidden := range []string{ownerAcme, "Quick check?", "Pick one", "hunter2"} {
			if strings.Contains(logs, forbidden) {
				t.Fatalf("forbidden content %q leaked into structured logs", forbidden)
			}
		}
	})
}
