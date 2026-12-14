// Ticket: CAP-TASK-TRANSFER-ATTACH-02
package park_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type sliceEventSink struct {
	events []eventlog.AppendRequest
}

func (s *sliceEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.events = append(s.events, req)
	return gen.EventEnvelope{Seq: int64(len(s.events))}, nil
}

func openParkSQLite(t *testing.T) *park.SQLiteStore {
	t.Helper()
	dsn := "file:" + filepath.Join(t.TempDir(), "park.db")
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := park.NewSQLiteStore(context.Background(), db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return st
}

func TestTransferBundleExportImportResumeAndClose(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	srcStore := openParkSQLite(t)
	dstStore := openParkSQLite(t)
	srcEvents := &sliceEventSink{}
	dstEvents := &sliceEventSink{}

	drv := newScriptedDriver("fake", ports.KindAPI, []string{"fake-smart"}, &ports.Message{
		Role:  ports.RoleAssistant,
		Model: "fake-smart",
		Blocks: []ports.ContentBlock{
			{Kind: ports.BlockKindText, Text: "Resumed on companion!"},
		},
	})
	resolver := func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
		return drv, registry.ResolvedRole{Ref: roles.Main}, nil
	}

	srcMgr, err := park.NewManager(park.ManagerConfig{
		Store:          srcStore,
		Events:         srcEvents,
		DriverResolver: resolver,
	})
	if err != nil {
		t.Fatalf("NewManager src: %v", err)
	}
	dstMgr, err := park.NewManager(park.ManagerConfig{
		Store:          dstStore,
		Events:         dstEvents,
		DriverResolver: resolver,
	})
	if err != nil {
		t.Fatalf("NewManager dst: %v", err)
	}

	fence1 := int64(41)
	cp := park.Checkpoint{
		RunID:          "run_xfer_1",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Fence:          &fence1,
		Status:         park.StatusTransferring,
		State:          park.StateParked,
		WaitID:         "xfer_wait_1",
		WaitKind:       park.WaitKindTransfer,
		PromptPackSHA:  strings.Repeat("a", 64),
		PinnedModels: registry.ModelRoles{
			Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"},
		},
		AuthType: string(ports.KindAPI),
		Context: contextasm.Snapshot{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     "run_xfer_1",
			Model:     "fake-smart",
			System:    []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "System prompt with secret_val_999"}},
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Continue report"}}},
			},
		},
		Step:          1,
		StepsExecuted: 1,
		MaxSteps:      8,
		StartedAt:     time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC),
	}
	if err := srcMgr.Park(ctx, cp); err != nil {
		t.Fatalf("Park: %v", err)
	}

	// Open approval refusal check.
	openApprCP := cp
	openApprCP.RunID = "run_open_appr"
	openApprCP.Status = loop.StatusWaitingApproval
	openApprCP.WaitID = "appr_open_1"
	openApprCP.WaitKind = park.WaitKindApproval
	openApprCP.PendingCall = ports.ToolCall{ID: "call_1", Name: "email_send"}
	if err := srcMgr.Park(ctx, openApprCP); err != nil {
		t.Fatalf("Park openAppr: %v", err)
	}
	if _, _, err := srcMgr.ExportForTransfer(ctx, park.ExportTransferRequest{RunID: "run_open_appr"}); !errors.Is(err, park.ErrOpenApprovalForTransfer) {
		t.Fatalf("open approval export err = %v, want ErrOpenApprovalForTransfer", err)
	}

	// Export valid checkpoint with runtime secret scrubbing.
	bundle, raw, err := srcMgr.ExportForTransfer(ctx, park.ExportTransferRequest{
		TransferID:        "tx_01",
		RunID:             "run_xfer_1",
		SourceDeviceID:    "dev_host",
		TargetDeviceID:    "dev_comp",
		Mode:              "checkpoint",
		FromFence:         41,
		KVSnapshotVersion: 7,
		Secrets:           []contextasm.NamedSecret{{Name: "crm_key", Value: "secret_val_999"}},
	})
	if err != nil {
		t.Fatalf("ExportForTransfer: %v", err)
	}
	if strings.Contains(string(raw), "secret_val_999") {
		t.Fatalf("exported transfer bundle leaked secret: %s", string(raw))
	}
	if !slices.Contains(bundle.NotMoved, "browser_profiles") || !slices.Contains(bundle.NotMoved, "computer_sessions") {
		t.Errorf("NotMoved = %v, want browser_profiles & computer_sessions", bundle.NotMoved)
	}

	// Round-trip JSON decode.
	var decoded park.TransferBundle
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal bundle: %v", err)
	}

	// Mismatched prompt_pack_sha rejected.
	if _, err := dstMgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:                decoded,
		ToFence:               42,
		ExpectedPromptPackSHA: strings.Repeat("b", 64),
		AutoRun:               true,
	}); !errors.Is(err, park.ErrPromptPackMismatch) {
		t.Fatalf("mismatched prompt_pack_sha err = %v, want ErrPromptPackMismatch", err)
	}

	// Missing pinned model on target fails closed without fallback.
	badDstMgr, _ := park.NewManager(park.ManagerConfig{
		Store:  openParkSQLite(t),
		Events: &sliceEventSink{},
		DriverResolver: func(_ context.Context, _ registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return nil, registry.ResolvedRole{}, errors.New("model missing")
		},
	})
	if _, err := badDstMgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:  decoded,
		ToFence: 42,
		AutoRun: true,
	}); !errors.Is(err, park.ErrPinnedModelUnavailable) {
		t.Fatalf("missing pinned model err = %v, want ErrPinnedModelUnavailable", err)
	}

	// Valid import + auto-run injects envelope.transfer and executes on target with fence=42.
	envText := "[Transfer from acme-host-01 to acme-companion-01; not moved: browser_sessions, browser_profiles, computer_sessions]"
	res, err := dstMgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:                decoded,
		ToFence:               42,
		ExpectedPromptPackSHA: strings.Repeat("a", 64),
		TransferEnvelope:      envText,
		AutoRun:               true,
	})
	if err != nil {
		t.Fatalf("ImportAndResumeFromTransfer: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Errorf("res.Status = %q, want done", res.Status)
	}
	var sawEnvelope bool
	for _, ev := range dstEvents.events {
		if ev.Fence == nil || *ev.Fence != 42 {
			t.Errorf("event fence = %v, want 42", ev.Fence)
		}
		if mc, ok := ev.Event.(gen.MessageCreatedEvent); ok && len(mc.Blocks) > 0 && strings.Contains(mc.Blocks[0].Text, "acme-host-01") {
			sawEnvelope = true
		}
	}
	if !sawEnvelope {
		t.Errorf("expected transfer envelope message in target event log")
	}

	// CloseTransferredSource marks source copy interrupted so it cannot resume again.
	if err := srcMgr.CloseTransferredSource(ctx, "run_xfer_1", "dev_comp", 42); err != nil {
		t.Fatalf("CloseTransferredSource: %v", err)
	}
	closedCP, err := srcMgr.Get(ctx, "run_xfer_1")
	if err != nil {
		t.Fatalf("Get closed source: %v", err)
	}
	if closedCP.State != park.StateInterrupted {
		t.Errorf("source checkpoint state = %q, want interrupted", closedCP.State)
	}
}

type recordingStatusUpdater struct {
	mu       sync.Mutex
	statuses []loop.RunStatus
}

func (r *recordingStatusUpdater) UpdateRunStatus(_ context.Context, _ string, status loop.RunStatus, _ ports.TokenUsage, _ *time.Time) error {
	r.mu.Lock()
	r.statuses = append(r.statuses, status)
	r.mu.Unlock()
	return nil
}

func (r *recordingStatusUpdater) snapshot() []loop.RunStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.statuses)
}

func (r *recordingStatusUpdater) reset() {
	r.mu.Lock()
	r.statuses = nil
	r.mu.Unlock()
}

type capturingDriver struct {
	ports.Driver
	requests []ports.TurnRequest
}

func (c *capturingDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	c.requests = append(c.requests, req)
	return c.Driver.Stream(ctx, req, out)
}

func TestTransferExhaustiveScrubAndReflectionGuard(t *testing.T) {
	// Reflection guard: fail if any new field is added to Checkpoint, ContentBlock,
	// ToolCall, or ToolOutput without being accounted for in scrubCheckpointForTransfer (#16).
	checkStructFields := func(typ reflect.Type, known map[string]bool) {
		t.Helper()
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			if !f.IsExported() {
				continue
			}
			if !known[f.Name] {
				t.Errorf("unclassified field %s.%s (%s): update scrubCheckpointForTransfer and reflection allowlist", typ.Name(), f.Name, f.Type)
			}
		}
	}

	checkStructFields(reflect.TypeOf(park.Checkpoint{}), map[string]bool{
		"RunID": true, "AccountID": true, "BotID": true, "ConversationID": true,
		"ParentRunID": true, "Origin": true, "PolicyMode": true, "Fence": true,
		"Status": true, "State": true, "WaitID": true, "WaitKind": true,
		"WaitMetadata": true, "Context": true, "PendingCall": true, "PendingCallIndex": true,
		"PendingDecision": true, "PendingSummary": true, "RemainingCalls": true,
		"PinnedModels": true, "AuthType": true, "RoleAuthTypes": true, "PromptPackSHA": true,
		"TransferEnvelope": true, "Step": true, "StepsExecuted": true, "MaxSteps": true,
		"Usage": true, "StartedAt": true, "ParkedAt": true, "UpdatedAt": true,
	})
	checkStructFields(reflect.TypeOf(ports.ContentBlock{}), map[string]bool{
		"Kind": true, "Text": true, "MediaType": true, "Data": true,
		"URL": true, "Untrusted": true, "Source": true, "CacheControl": true,
		"ToolCall": true, "ToolOutput": true,
	})
	checkStructFields(reflect.TypeOf(ports.ToolCall{}), map[string]bool{
		"ID": true, "Name": true, "Arguments": true, "ThoughtSignature": true,
	})
	checkStructFields(reflect.TypeOf(ports.ToolOutput{}), map[string]bool{
		"ToolCallID": true, "ToolName": true, "Content": true, "IsError": true,
	})

	ctx := ports.WithAccount(context.Background(), acctAcme)
	srcMgr, err := park.NewManager(park.ManagerConfig{
		Store:  openParkSQLite(t),
		Events: &sliceEventSink{},
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return nil, registry.ResolvedRole{Ref: roles.Main}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	secrets := []contextasm.NamedSecret{
		{Name: "s1", Value: "SEC_PENDING_SUMMARY_11"},
		{Name: "s2", Value: "SEC_WAIT_META_22"},
		{Name: "s3", Value: "SEC_DECISION_REASON_33"},
		{Name: "s4", Value: "SEC_PENDING_ARG_44"},
		{Name: "s5", Value: "SEC_REMAINING_ARG_55"},
		{Name: "s6", Value: "SEC_CTX_META_66"},
		{Name: "s7", Value: "SEC_SYS_TEXT_77"},
		{Name: "s8", Value: "SEC_MSG_TEXT_88"},
		{Name: "s9", Value: "SEC_BLOCK_URL_99"},
		{Name: "s10", Value: "SEC_TOOLCALL_ARG_10"},
		{Name: "s11", Value: "SEC_TOOLOUT_CONT_11"},
		{Name: "s12", Value: "SEC_TEXT_DATA_12"},
		{Name: "s13", Value: "SEC_TRANSFER_ENV_13"},
	}

	fence := int64(10)
	cp := park.Checkpoint{
		RunID:            "run_scrub_1",
		AccountID:        acctAcme,
		BotID:            botAtlas,
		ConversationID:   convOne,
		Origin:           "user",
		PolicyMode:       ports.PolicyModeAsk,
		Fence:            &fence,
		Status:           park.StatusTransferring,
		State:            park.StateParked,
		WaitID:           "w_scrub",
		WaitKind:         park.WaitKindTransfer,
		WaitMetadata:     map[string]string{"note": "has SEC_WAIT_META_22 inside"},
		PendingSummary:   "summary with SEC_PENDING_SUMMARY_11",
		TransferEnvelope: "env with SEC_TRANSFER_ENV_13",
		PendingDecision:  &ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Reason: "reason SEC_DECISION_REASON_33"},
		PendingCall:      ports.ToolCall{ID: "tc_p", Name: "http_get", Arguments: json.RawMessage(`{"nested":{"tok":"SEC_PENDING_ARG_44"}}`)},
		RemainingCalls:   []ports.ToolCall{{ID: "tc_r", Name: "post", Arguments: json.RawMessage(`["SEC_REMAINING_ARG_55"]`)}},
		PinnedModels:     registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
		Context: contextasm.Snapshot{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     "run_scrub_1",
			Model:     "fake-smart",
			Metadata:  map[string]string{"hdr": "val SEC_CTX_META_66"},
			System: []ports.ContentBlock{
				{Kind: ports.BlockKindText, Text: "sys SEC_SYS_TEXT_77"},
			},
			Messages: []ports.Message{
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindText, Text: "msg SEC_MSG_TEXT_88"},
						{Kind: ports.BlockKindImage, URL: "https://example.test/?t=SEC_BLOCK_URL_99"},
						{Kind: ports.BlockKindText, MediaType: "text/plain", Data: []byte("inline SEC_TEXT_DATA_12")},
					},
				},
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "tc_1", Name: "search", Arguments: json.RawMessage(`{"q":"SEC_TOOLCALL_ARG_10"}`)}},
					},
				},
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindToolResult, ToolOutput: &ports.ToolOutput{ToolCallID: "tc_1", Content: "out SEC_TOOLOUT_CONT_11"}},
					},
				},
			},
		},
	}

	_, raw, err := srcMgr.ExportForTransfer(ctx, park.ExportTransferRequest{
		TransferID: "tx_scrub",
		RunID:      "run_scrub_1",
		Checkpoint: &cp,
		Secrets:    secrets,
	})
	if err != nil {
		t.Fatalf("ExportForTransfer: %v", err)
	}
	for _, s := range secrets {
		if strings.Contains(string(raw), s.Value) {
			t.Errorf("exported bundle leaked secret %s (%s)", s.Name, s.Value)
		}
	}
}

func TestTransferStateMachineRunningWaitingUserRoundTripAndTerminalGuards(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	hostStore := openParkSQLite(t)
	compStore := openParkSQLite(t)
	hostEvents := &sliceEventSink{}
	compEvents := &sliceEventSink{}
	statusRec := &recordingStatusUpdater{}

	baseDrv := newScriptedDriver("fake", ports.KindAPI, []string{"fake-smart"},
		&ports.Message{Role: ports.RoleAssistant, Model: "fake-smart", Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Finished transferred run!"}}},
		&ports.Message{Role: ports.RoleAssistant, Model: "fake-smart", Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Finished after user answer!"}}},
	)
	capDrv := &capturingDriver{Driver: baseDrv}
	resolver := func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
		return capDrv, registry.ResolvedRole{Ref: roles.Main}, nil
	}

	hostMgr, err := park.NewManager(park.ManagerConfig{
		Store:          hostStore,
		Events:         hostEvents,
		DriverResolver: resolver,
		StatusUpdater:  statusRec,
	})
	if err != nil {
		t.Fatalf("host NewManager: %v", err)
	}
	compMgr, err := park.NewManager(park.ManagerConfig{
		Store:          compStore,
		Events:         compEvents,
		DriverResolver: resolver,
	})
	if err != nil {
		t.Fatalf("comp NewManager: %v", err)
	}

	// #17: Export a StatusRunning checkpoint -> Import(AutoRun=false) -> Resume without answer completes.
	f1 := int64(10)
	runningCP := park.Checkpoint{
		RunID:          "run_live_17",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Fence:          &f1,
		Status:         loop.StatusRunning,
		State:          park.StateParked,
		PinnedModels:   registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
		AuthType:       string(ports.KindAPI),
		Context: contextasm.Snapshot{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_live_17", Model: "fake-smart",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Run task"}}}},
		},
		Step: 1, StepsExecuted: 1, MaxSteps: 8,
	}
	bundle17, _, err := hostMgr.ExportForTransfer(ctx, park.ExportTransferRequest{
		TransferID: "tx_17", RunID: "run_live_17", Checkpoint: &runningCP, FromFence: 10,
	})
	if err != nil {
		t.Fatalf("ExportForTransfer running: %v", err)
	}
	imp17, err := compMgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:           bundle17,
		ToFence:          11,
		TransferEnvelope: "[envelope.transfer] moved running run",
		AutoRun:          false,
	})
	if err != nil {
		t.Fatalf("Import(AutoRun=false): %v", err)
	}
	if imp17.Status != park.StatusTransferring || imp17.WaitKind != park.WaitKindTransfer {
		t.Fatalf("imported running status=%q waitKind=%q, want transferring/transfer", imp17.Status, imp17.WaitKind)
	}
	res17, err := compMgr.Resume(ctx, park.ResumeRequest{RunID: "run_live_17", IdempotencyKey: "wake-17"})
	if err != nil || res17.Status != loop.StatusDone {
		t.Fatalf("Resume(StatusTransferring) = %+v err=%v, want done", res17, err)
	}

	// #18 + B4: waiting_user preserves original WaitID across AutoRun=true AND round-trip host->companion->host,
	// and places TransferEnvelope strictly AFTER tool_result!
	f2 := int64(20)
	waitCP := park.Checkpoint{
		RunID:          "run_wait_18",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Fence:          &f2,
		Status:         loop.StatusWaitingUser,
		State:          park.StateParked,
		WaitID:         "ask_user_orig_18",
		WaitKind:       park.WaitKindAskUser,
		PendingCall:    ports.ToolCall{ID: "tc_ask_18", Name: "ask_user", Arguments: json.RawMessage(`{"question":"Proceed?"}`)},
		PinnedModels:   registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
		AuthType:       string(ports.KindAPI),
		Context: contextasm.Snapshot{
			AccountID: acctAcme, BotID: botAtlas, RunID: "run_wait_18", Model: "fake-smart",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Start"}}},
				{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{
					{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "tc_ask_18", Name: "ask_user", Arguments: json.RawMessage(`{"question":"Proceed?"}`)}},
				}},
			},
		},
		Step: 1, StepsExecuted: 1, MaxSteps: 8,
	}
	if err := hostMgr.Park(ctx, waitCP); err != nil {
		t.Fatalf("hostMgr.Park waiting_user: %v", err)
	}
	// Host -> Companion with AutoRun=true MUST keep StatusWaitingUser + original WaitID.
	bundle18a, _, err := hostMgr.ExportForTransfer(ctx, park.ExportTransferRequest{TransferID: "tx_18a", RunID: "run_wait_18", FromFence: 20})
	if err != nil {
		t.Fatalf("Export host->comp: %v", err)
	}
	imp18a, err := compMgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:           bundle18a,
		ToFence:          21,
		TransferEnvelope: "[envelope.transfer] host->companion",
		AutoRun:          true,
	})
	if err != nil {
		t.Fatalf("Import host->comp: %v", err)
	}
	if imp18a.Status != loop.StatusWaitingUser || imp18a.WaitID != "ask_user_orig_18" {
		t.Fatalf("waiting_user import = status:%q waitID:%q, want waiting_user / ask_user_orig_18", imp18a.Status, imp18a.WaitID)
	}
	if err := hostMgr.CloseTransferredSource(ctx, "run_wait_18", "dev_comp", 21); err != nil {
		t.Fatalf("CloseTransferredSource on host: %v", err)
	}

	// #21: ExportForTransfer on closed (StateInterrupted) host checkpoint MUST return ErrConflict!
	if _, _, err := hostMgr.ExportForTransfer(ctx, park.ExportTransferRequest{RunID: "run_wait_18"}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("ExportForTransfer on StateInterrupted err = %v, want ErrConflict", err)
	}

	// B4: Round-trip Companion -> Host while still waiting_user MUST succeed without wait_id already answered!
	bundle18b, _, err := compMgr.ExportForTransfer(ctx, park.ExportTransferRequest{TransferID: "tx_18b", RunID: "run_wait_18", FromFence: 21})
	if err != nil {
		t.Fatalf("Export comp->host: %v", err)
	}
	imp18b, err := hostMgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:           bundle18b,
		ToFence:          22,
		TransferEnvelope: "[envelope.transfer] companion->host",
		AutoRun:          true,
	})
	if err != nil {
		t.Fatalf("round-trip Import comp->host failed (B4): %v", err)
	}
	if imp18b.Status != loop.StatusWaitingUser || imp18b.WaitID != "ask_user_orig_18" {
		t.Fatalf("round-trip status=%q waitID=%q", imp18b.Status, imp18b.WaitID)
	}

	// Answer via original WaitID on Host and verify tool_use -> tool_result -> TransferEnvelope order!
	reqCountBefore := len(capDrv.requests)
	res18, err := hostMgr.Resume(ctx, park.ResumeRequest{
		WaitID:         "ask_user_orig_18",
		IdempotencyKey: "ans-18",
		User:           &park.UserAnswer{Text: "Yes, proceed!"},
	})
	if err != nil || res18.Status != loop.StatusDone {
		t.Fatalf("Resume waiting_user by original WaitID = %+v err=%v", res18, err)
	}
	if len(capDrv.requests) <= reqCountBefore {
		t.Fatalf("expected driver call on Resume")
	}
	msgs := capDrv.requests[len(capDrv.requests)-1].Messages
	var toolUseIdx, toolResIdx, envIdx = -1, -1, -1
	for i, m := range msgs {
		for _, blk := range m.Blocks {
			if blk.Kind == ports.BlockKindToolCall && blk.ToolCall != nil && blk.ToolCall.ID == "tc_ask_18" {
				toolUseIdx = i
			}
			if blk.Kind == ports.BlockKindToolResult && blk.ToolOutput != nil && blk.ToolOutput.ToolCallID == "tc_ask_18" {
				toolResIdx = i
			}
			if blk.Kind == ports.BlockKindText && strings.Contains(blk.Text, "companion->host") {
				envIdx = i
			}
		}
	}
	if !(toolUseIdx >= 0 && toolResIdx == toolUseIdx+1 && envIdx > toolResIdx) {
		t.Fatalf("message ordering violated: toolUse=%d toolResult=%d envelope=%d (msgs=%+v)", toolUseIdx, toolResIdx, envIdx, msgs)
	}

	// #21: ResumeAfterTransferCancel rejects StateFailed AND restores original status (waiting_user) on parked cp.
	failCP := waitCP
	failCP.RunID = "run_failed_21"
	failCP.WaitID = "wait_failed_21"
	if err := hostMgr.Park(ctx, failCP); err != nil {
		t.Fatalf("Park failCP: %v", err)
	}
	if err := hostStore.Complete(ctx, "run_failed_21", "", "fail-21", loop.StatusFailed, &park.Result{RunID: "run_failed_21", Status: loop.StatusFailed}); err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if _, err := hostMgr.ResumeAfterTransferCancel(ctx, "run_failed_21"); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("ResumeAfterTransferCancel on StateFailed err = %v, want ErrConflict", err)
	}

	cancelCP := waitCP
	cancelCP.RunID = "run_cancel_21"
	cancelCP.WaitID = "wait_cancel_21"
	if err := hostMgr.Park(ctx, cancelCP); err != nil {
		t.Fatalf("Park cancelCP: %v", err)
	}
	statusRec.statuses = nil
	if _, err := hostMgr.ResumeAfterTransferCancel(ctx, "run_cancel_21"); err != nil {
		t.Fatalf("ResumeAfterTransferCancel: %v", err)
	}
	if len(statusRec.statuses) != 1 || statusRec.statuses[0] != loop.StatusWaitingUser {
		t.Fatalf("ResumeAfterTransferCancel notified %v, want [waiting_user]", statusRec.statuses)
	}
}

func TestTransferEnvelopePreservedAcrossReParkDuringRemainingCalls(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	store := openParkSQLite(t)
	events := &sliceEventSink{}

	baseDrv := newScriptedDriver("fake", ports.KindAPI, []string{"fake-smart"},
		&ports.Message{
			Role:   ports.RoleAssistant,
			Model:  "fake-smart",
			Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "All remaining calls complete"}},
		},
	)
	capDrv := &capturingDriver{Driver: baseDrv}
	resolver := func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
		return capDrv, registry.ResolvedRole{Ref: roles.Main}, nil
	}

	reg := loop.NewToolRegistry()
	_ = reg.Register("ask_user", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
		return loop.ToolResult{Content: "asked"}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true})
	_ = reg.Register("risky_action", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
		return loop.ToolResult{Content: "risky_done"}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: false}, loop.WithActionKind(ports.ActionKindChange))

	askRiskyPolicy := policyFunc(func(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
		if req.Call.Name == "risky_action" {
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange, Reason: "needs approval"}, nil
		}
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: req.Kind}, nil
	})

	mgr, err := park.NewManager(park.ManagerConfig{
		Store:          store,
		Events:         events,
		Tools:          reg,
		Policy:         askRiskyPolicy,
		Audit:          loop.NewMemoryAuditRecorder(),
		DriverResolver: resolver,
		MaxSteps:       8,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	fence := int64(30)
	cp := park.Checkpoint{
		RunID:          "run_repark_env",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Fence:          &fence,
		Status:         loop.StatusWaitingUser,
		State:          park.StateParked,
		WaitID:         "wait_user_repark",
		WaitKind:       park.WaitKindAskUser,
		Context: contextasm.Snapshot{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     "run_repark_env",
			Model:     "fake-smart",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Do both tools"}}},
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "tc_ask", Name: "ask_user", Arguments: json.RawMessage(`{"question":"ready?"}`)}},
						{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "tc_risky", Name: "risky_action", Arguments: json.RawMessage(`{"target":"prod"}`)}},
					},
				},
			},
		},
		PendingCall:      ports.ToolCall{ID: "tc_ask", Name: "ask_user", Arguments: json.RawMessage(`{"question":"ready?"}`)},
		PendingCallIndex: 0,
		RemainingCalls: []ports.ToolCall{
			{ID: "tc_risky", Name: "risky_action", Arguments: json.RawMessage(`{"target":"prod"}`)},
		},
		TransferEnvelope: "[envelope.transfer] preserved-across-repark",
		PinnedModels:     registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
		AuthType:         string(ports.KindAPI),
		Step:             1,
		StepsExecuted:    1,
		MaxSteps:         8,
		StartedAt:        time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC),
	}
	if err := store.Save(ctx, cp); err != nil {
		t.Fatalf("store.Save: %v", err)
	}

	// First Resume answers ask_user; RemainingCalls[0] (risky_action) re-parks for approval.
	res1, err := mgr.Resume(ctx, park.ResumeRequest{
		WaitID:         "wait_user_repark",
		IdempotencyKey: "ans-repark-1",
		User:           &park.UserAnswer{Text: "yes"},
	})
	if err != nil {
		t.Fatalf("first Resume: %v", err)
	}
	if res1.Status != loop.StatusWaitingApproval || res1.WaitID == "" {
		t.Fatalf("first Resume status=%q waitID=%q, want waiting_approval", res1.Status, res1.WaitID)
	}
	saved, err := store.Get(ctx, "run_repark_env")
	if err != nil {
		t.Fatalf("store.Get after re-park: %v", err)
	}
	if saved.TransferEnvelope != "[envelope.transfer] preserved-across-repark" {
		t.Fatalf("re-parked checkpoint dropped TransferEnvelope: got %q", saved.TransferEnvelope)
	}

	// Second Resume approves risky_action; TransferEnvelope must be appended once after both tool_results.
	res2, err := mgr.Resume(ctx, park.ResumeRequest{
		WaitID:         res1.WaitID,
		IdempotencyKey: "ans-repark-2",
		Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
	})
	if err != nil || res2.Status != loop.StatusDone {
		t.Fatalf("second Resume = %+v err=%v, want done", res2, err)
	}
	if len(capDrv.requests) == 0 {
		t.Fatalf("expected driver call after second Resume")
	}
	msgs := capDrv.requests[len(capDrv.requests)-1].Messages
	var tcAskResIdx, tcRiskyResIdx, envIdx, envCount = -1, -1, -1, 0
	for i, m := range msgs {
		for _, blk := range m.Blocks {
			if blk.Kind == ports.BlockKindToolResult && blk.ToolOutput != nil {
				if blk.ToolOutput.ToolCallID == "tc_ask" {
					tcAskResIdx = i
				}
				if blk.ToolOutput.ToolCallID == "tc_risky" {
					tcRiskyResIdx = i
				}
			}
			if blk.Kind == ports.BlockKindText && strings.Contains(blk.Text, "preserved-across-repark") {
				envIdx = i
				envCount++
			}
		}
	}
	if envCount != 1 || tcAskResIdx < 0 || tcRiskyResIdx < 0 || envIdx <= tcRiskyResIdx {
		t.Fatalf("expected TransferEnvelope once after both tool_results; ask=%d risky=%d env=%d count=%d", tcAskResIdx, tcRiskyResIdx, envIdx, envCount)
	}
}

func TestImportScrubsTransferEnvelopeAndRejectsInvalidStatuses(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	store := openParkSQLite(t)
	events := &sliceEventSink{}

	baseDrv := newScriptedDriver("fake", ports.KindAPI, []string{"fake-smart"},
		&ports.Message{Role: ports.RoleAssistant, Model: "fake-smart", Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "ok"}}},
	)
	capDrv := &capturingDriver{Driver: baseDrv}
	resolver := func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
		return capDrv, registry.ResolvedRole{Ref: roles.Main}, nil
	}

	mgr, err := park.NewManager(park.ManagerConfig{
		Store:          store,
		Events:         events,
		Tools:          loop.NewToolRegistry(),
		Policy:         ports.AllowAllPolicy{},
		DriverResolver: resolver,
		MaxSteps:       8,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	makeBundle := func(runID string, status loop.RunStatus) park.TransferBundle {
		fence := int64(5)
		return park.TransferBundle{
			Version:        park.TransferBundleVersion,
			TransferID:     "tx_" + runID,
			RunID:          runID,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			FromFence:      fence,
			PromptPackSHA:  strings.Repeat("a", 64),
			PinnedModels:   registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
			AuthType:       string(ports.KindAPI),
			Checkpoint: park.Checkpoint{
				RunID:          runID,
				AccountID:      acctAcme,
				BotID:          botAtlas,
				ConversationID: convOne,
				Fence:          &fence,
				Status:         status,
				WaitID:         "wait_" + runID,
				WaitKind:       park.WaitKindAskUser,
				PendingCall:    ports.ToolCall{ID: "tc_" + runID, Name: "ask_user", Arguments: json.RawMessage(`{"question":"ok?"}`)},
				Context: contextasm.Snapshot{
					AccountID: acctAcme,
					BotID:     botAtlas,
					RunID:     runID,
					Model:     "fake-smart",
					Messages:  []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "hi"}}}},
				},
				PinnedModels: registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
				AuthType:     string(ports.KindAPI),
			},
		}
	}

	// #8: TransferEnvelope must be scrubbed before saving in BOTH waiting_user and !AutoRun paths.
	rawEnv := "moved with Bearer secret_bearer_xyz999 and named_secret_val_42"
	secrets := []contextasm.NamedSecret{{Name: "api_key", Value: "named_secret_val_42"}}

	if _, err := mgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:           makeBundle("run_scrub_wait", loop.StatusWaitingUser),
		ToFence:          6,
		TransferEnvelope: rawEnv,
		Secrets:          secrets,
		AutoRun:          true,
	}); err != nil {
		t.Fatalf("Import waiting_user: %v", err)
	}
	savedWait, err := store.Get(ctx, "run_scrub_wait")
	if err != nil {
		t.Fatalf("Get waiting_user: %v", err)
	}
	if strings.Contains(savedWait.TransferEnvelope, "secret_bearer_xyz999") || strings.Contains(savedWait.TransferEnvelope, "named_secret_val_42") {
		t.Fatalf("waiting_user saved unscrubbed TransferEnvelope: %q", savedWait.TransferEnvelope)
	}

	if _, err := mgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
		Bundle:           makeBundle("run_scrub_norun", loop.StatusRunning),
		ToFence:          6,
		TransferEnvelope: rawEnv,
		Secrets:          secrets,
		AutoRun:          false,
	}); err != nil {
		t.Fatalf("Import !AutoRun: %v", err)
	}
	savedNoRun, err := store.Get(ctx, "run_scrub_norun")
	if err != nil {
		t.Fatalf("Get !AutoRun: %v", err)
	}
	if strings.Contains(savedNoRun.TransferEnvelope, "secret_bearer_xyz999") || strings.Contains(savedNoRun.TransferEnvelope, "named_secret_val_42") {
		t.Fatalf("!AutoRun saved unscrubbed TransferEnvelope: %q", savedNoRun.TransferEnvelope)
	}

	// #9: Reject terminal and unknown checkpoint statuses with ports.ErrInvalidInput.
	for _, badStatus := range []loop.RunStatus{
		loop.StatusDone,
		loop.StatusFailed,
		loop.StatusCancelled,
		loop.StatusInterrupted,
		loop.RunStatus("bogus_status"),
	} {
		_, err := mgr.ImportAndResumeFromTransfer(ctx, park.ImportTransferRequest{
			Bundle:  makeBundle("run_bad_"+string(badStatus), badStatus),
			ToFence: 6,
			AutoRun: false,
		})
		if !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("Import(status=%q) err = %v, want ports.ErrInvalidInput", badStatus, err)
		}
	}
}

func TestExportForTransferScrubsSensitiveJSONKeyValues(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	store := openParkSQLite(t)

	baseDrv := newScriptedDriver("fake", ports.KindAPI, []string{"fake-smart"})
	mgr, err := park.NewManager(park.ManagerConfig{
		Store:  store,
		Events: &sliceEventSink{},
		Tools:  loop.NewToolRegistry(),
		Policy: ports.AllowAllPolicy{},
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return baseDrv, registry.ResolvedRole{Ref: roles.Main}, nil
		},
		MaxSteps: 8,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	argsJSON := json.RawMessage(`{
		"password": "raw-plain-password",
		"api_key": "raw-plain-apikey",
		"apiKey": "raw-camel-apikey",
		"APIToken": "raw-acronym-apitoken",
		"JWTToken": "raw-acronym-jwttoken",
		"KMSKey": "raw-acronym-kmskey",
		"AWSSecretKey": "raw-acronym-awssecret",
		"SSHPrivateKey": "raw-acronym-sshpriv",
		"XAPIKey": "raw-acronym-xapikey",
		"oauth2Token": "raw-digit-oauth2token",
		"s3SecretKey": "raw-digit-s3secretkey",
		"authorization": "custom-auth-scheme-xyz",
		"nested": {
			"client_secret": "raw-client-secret",
			"refresh_token": "raw-refresh-tok"
		},
		"credentials": {
			"user": "alice",
			"pass": "raw-nested-pass",
			"named_key_supersecret999": "raw-val-under-secret-key",
			"Bearer nested_bearer_key_777": {
				"deep_named_supersecret999": "raw-deep-val"
			}
		},
		"max_tokens": 512,
		"maxTokens": 256,
		"promptTokens": 128,
		"safe": "hello-world"
	}`)
	fence := int64(3)
	cp := park.Checkpoint{
		RunID:          "run_json_scrub",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Fence:          &fence,
		Status:         loop.StatusRunning,
		State:          park.StateParked,
		WaitID:         "wait_json_scrub",
		WaitKind:       park.WaitKindTransfer,
		Context: contextasm.Snapshot{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     "run_json_scrub",
			Model:     "fake-smart",
			Messages: []ports.Message{
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "tc_1", Name: "http_post", Arguments: argsJSON}},
					},
				},
			},
		},
		PendingCall:  ports.ToolCall{ID: "tc_2", Name: "http_post", Arguments: argsJSON},
		PinnedModels: registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
		AuthType:     string(ports.KindAPI),
	}
	if err := store.Save(ctx, cp); err != nil {
		t.Fatalf("store.Save: %v", err)
	}

	bundle, _, err := mgr.ExportForTransfer(ctx, park.ExportTransferRequest{
		TransferID: "tx_json_scrub",
		RunID:      "run_json_scrub",
		FromFence:  fence,
		Secrets:    []contextasm.NamedSecret{{Name: "nest_key", Value: "supersecret999"}},
	})
	if err != nil {
		t.Fatalf("ExportForTransfer: %v", err)
	}

	checkArgs := func(label string, raw json.RawMessage) {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("%s invalid JSON after scrub: %v (raw=%s)", label, err, string(raw))
		}
		for _, leaked := range []string{
			"raw-plain-password",
			"raw-plain-apikey",
			"raw-camel-apikey",
			"raw-acronym-apitoken",
			"raw-acronym-jwttoken",
			"raw-acronym-kmskey",
			"raw-acronym-awssecret",
			"raw-acronym-sshpriv",
			"raw-acronym-xapikey",
			"raw-digit-oauth2token",
			"raw-digit-s3secretkey",
			"custom-auth-scheme-xyz",
			"raw-client-secret",
			"raw-refresh-tok",
			"raw-nested-pass",
			"raw-val-under-secret-key",
			"raw-deep-val",
			"supersecret999",
			"nested_bearer_key_777",
		} {
			if strings.Contains(string(raw), leaked) {
				t.Errorf("%s leaked secret %q in %s", label, leaked, string(raw))
			}
		}
		for _, key := range []string{
			"password", "api_key", "apiKey", "APIToken", "JWTToken",
			"KMSKey", "AWSSecretKey", "SSHPrivateKey", "XAPIKey",
			"oauth2Token", "s3SecretKey", "authorization",
		} {
			if m[key] != "[REDACTED]" {
				t.Errorf("%s field %q = %v, want [REDACTED]", label, key, m[key])
			}
		}
		if m["safe"] != "hello-world" {
			t.Errorf("%s safe field altered: %v", label, m["safe"])
		}
		if m["max_tokens"] != float64(512) || m["maxTokens"] != float64(256) || m["promptTokens"] != float64(128) {
			t.Errorf("%s benign token counters altered: max_tokens=%v maxTokens=%v promptTokens=%v", label, m["max_tokens"], m["maxTokens"], m["promptTokens"])
		}
	}

	checkArgs("PendingCall.Arguments", bundle.Checkpoint.PendingCall.Arguments)
	checkArgs("HistoryToolCall.Arguments", bundle.Checkpoint.Context.Messages[0].Blocks[0].ToolCall.Arguments)
}

func TestCloseTransferredSourceFenceAndTerminalGuards(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	store := openParkSQLite(t)
	updater := &recordingStatusUpdater{}
	mgr, err := park.NewManager(park.ManagerConfig{
		Store:         store,
		Events:        &sliceEventSink{},
		StatusUpdater: updater,
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return nil, registry.ResolvedRole{Ref: roles.Main}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	// 1. Active checkpoint at fence 22 (e.g., host after host->companion->host round-trip).
	fence22 := int64(22)
	activeCP := park.Checkpoint{
		RunID:          "run_close_guard_active",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: "conv_close_guard",
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Fence:          &fence22,
		Status:         loop.StatusWaitingUser,
		State:          park.StateParked,
		WaitID:         "wait_close_guard",
		WaitKind:       park.WaitKindAskUser,
		PendingCall:    ports.ToolCall{ID: "tc_ask_close_guard", Name: "ask_user"},
		PinnedModels:   registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
		Context:        contextasm.Snapshot{AccountID: acctAcme, BotID: botAtlas, RunID: "run_close_guard_active", Model: "fake-smart"},
		StartedAt:      time.Now().UTC(),
	}
	if err := store.Save(ctx, activeCP); err != nil {
		t.Fatalf("store.Save active: %v", err)
	}

	// Non-positive toFence fails closed with ErrInvalidInput.
	for _, badFence := range []int64{0, -5} {
		if err := mgr.CloseTransferredSource(ctx, activeCP.RunID, "dev_comp", badFence); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("CloseTransferredSource(toFence=%d) err = %v, want ErrInvalidInput", badFence, err)
		}
	}

	// Delayed/retried close with toFence <= cp.Fence (21 < 22 and 22 == 22) must NOT clobber active checkpoint.
	for _, staleFence := range []int64{21, 22} {
		if err := mgr.CloseTransferredSource(ctx, activeCP.RunID, "dev_comp", staleFence); err != nil {
			t.Fatalf("CloseTransferredSource(stale toFence=%d) err = %v, want nil", staleFence, err)
		}
		got, err := mgr.Get(ctx, activeCP.RunID)
		if err != nil {
			t.Fatalf("Get after stale toFence=%d: %v", staleFence, err)
		}
		if got.State != park.StateParked || got.Status != loop.StatusWaitingUser {
			t.Fatalf("stale toFence=%d clobbered checkpoint: state=%q status=%q, want parked/waiting_user", staleFence, got.State, got.Status)
		}
		if got.Fence == nil || *got.Fence != 22 {
			t.Fatalf("stale toFence=%d altered fence: %v, want 22", staleFence, got.Fence)
		}
	}
	if len(updater.statuses) != 0 {
		t.Fatalf("stale/invalid closes emitted %d status updates (%v), want 0", len(updater.statuses), updater.statuses)
	}

	// Valid higher fence (23 > 22) closes source copy cleanly once.
	if err := mgr.CloseTransferredSource(ctx, activeCP.RunID, "dev_comp", 23); err != nil {
		t.Fatalf("CloseTransferredSource(toFence=23): %v", err)
	}
	closedCP, err := mgr.Get(ctx, activeCP.RunID)
	if err != nil {
		t.Fatalf("Get after valid close: %v", err)
	}
	if closedCP.State != park.StateInterrupted || closedCP.Status != loop.StatusInterrupted {
		t.Fatalf("after valid close state=%q status=%q, want interrupted/interrupted", closedCP.State, closedCP.Status)
	}
	if len(updater.statuses) != 1 || updater.statuses[0] != loop.StatusInterrupted {
		t.Fatalf("status updates after valid close = %v, want [interrupted]", updater.statuses)
	}

	// Retried close on already-interrupted checkpoint is a no-op with zero duplicate status notifications.
	if err := mgr.CloseTransferredSource(ctx, activeCP.RunID, "dev_comp", 24); err != nil {
		t.Fatalf("CloseTransferredSource retry: %v", err)
	}
	if len(updater.statuses) != 1 {
		t.Fatalf("retry on interrupted checkpoint emitted extra status update: %v", updater.statuses)
	}

	// 2. Terminal checkpoints (done, failed, cancelled) must NEVER be overwritten by a late close.
	terminalCases := []struct {
		runID       string
		finalStatus loop.RunStatus
		wantState   park.CheckpointState
	}{
		{runID: "run_close_guard_done", finalStatus: loop.StatusDone, wantState: park.StateDone},
		{runID: "run_close_guard_failed", finalStatus: loop.StatusFailed, wantState: park.StateFailed},
		{runID: "run_close_guard_cancelled", finalStatus: loop.StatusCancelled, wantState: park.StateCancelled},
	}
	for _, tc := range terminalCases {
		updater.statuses = nil
		fence5 := int64(5)
		cp := activeCP
		cp.RunID = tc.runID
		cp.WaitID = "wait_" + tc.runID
		cp.Fence = &fence5
		cp.Context.RunID = tc.runID
		if err := store.Save(ctx, cp); err != nil {
			t.Fatalf("store.Save(%s): %v", tc.runID, err)
		}
		if err := store.Complete(ctx, tc.runID, "", "local-finish", tc.finalStatus, &park.Result{
			RunID:  tc.runID,
			Status: tc.finalStatus,
		}); err != nil {
			t.Fatalf("store.Complete(%s): %v", tc.runID, err)
		}

		if err := mgr.CloseTransferredSource(ctx, tc.runID, "dev_comp", 99); err != nil {
			t.Fatalf("CloseTransferredSource(%s): %v", tc.runID, err)
		}
		got, err := mgr.Get(ctx, tc.runID)
		if err != nil {
			t.Fatalf("Get(%s): %v", tc.runID, err)
		}
		if got.State != tc.wantState || got.Status != tc.finalStatus {
			t.Fatalf("late close overwrote terminal %s: state=%q status=%q, want %q/%q", tc.runID, got.State, got.Status, tc.wantState, tc.finalStatus)
		}
		if len(updater.statuses) != 0 {
			t.Fatalf("late close on terminal %s emitted status updates: %v", tc.runID, updater.statuses)
		}
	}
}

func TestCloseTransferredSourceConcurrentAndNilFenceAtomic(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	store := openParkSQLite(t)
	updater := &recordingStatusUpdater{}
	mgr, err := park.NewManager(park.ManagerConfig{
		Store:         store,
		Events:        &sliceEventSink{},
		StatusUpdater: updater,
		DriverResolver: func(_ context.Context, roles registry.ModelRoles, _ registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return nil, registry.ResolvedRole{Ref: roles.Main}, nil
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	makeCP := func(runID string, fence *int64) park.Checkpoint {
		return park.Checkpoint{
			RunID:          runID,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_close_concurrent",
			Origin:         "user",
			PolicyMode:     ports.PolicyModeAsk,
			Fence:          fence,
			Status:         loop.StatusWaitingUser,
			State:          park.StateParked,
			WaitID:         "wait_" + runID,
			WaitKind:       park.WaitKindAskUser,
			PendingCall:    ports.ToolCall{ID: "tc_" + runID, Name: "ask_user"},
			PinnedModels:   registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-smart"}},
			Context:        contextasm.Snapshot{AccountID: acctAcme, BotID: botAtlas, RunID: runID, Model: "fake-smart"},
			StartedAt:      time.Now().UTC(),
		}
	}

	// 1. Nil-fence checkpoint transitions once atomically and ignores duplicate closes.
	nilCP := makeCP("run_close_nil_fence", nil)
	if err := store.Save(ctx, nilCP); err != nil {
		t.Fatalf("store.Save nil fence: %v", err)
	}
	if err := mgr.CloseTransferredSource(ctx, nilCP.RunID, "dev_comp", 1); err != nil {
		t.Fatalf("CloseTransferredSource nil fence: %v", err)
	}
	if err := mgr.CloseTransferredSource(ctx, nilCP.RunID, "dev_comp", 2); err != nil {
		t.Fatalf("CloseTransferredSource nil fence retry: %v", err)
	}
	if got := updater.snapshot(); len(got) != 1 || got[0] != loop.StatusInterrupted {
		t.Fatalf("nil-fence status notifications = %v, want [interrupted]", got)
	}

	// 2. 16 concurrent duplicate CloseTransferredSource callers: exactly 1 transitions and notifies.
	updater.reset()
	f22 := int64(22)
	dupCP := makeCP("run_close_concurrent_dup", &f22)
	if err := store.Save(ctx, dupCP); err != nil {
		t.Fatalf("store.Save dup: %v", err)
	}

	const workers = 16
	start := make(chan struct{})
	errCh := make(chan error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			errCh <- mgr.CloseTransferredSource(ctx, dupCP.RunID, "dev_comp", int64(23+idx))
		}(i)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent CloseTransferredSource returned error: %v", err)
		}
	}
	gotCP, err := mgr.Get(ctx, dupCP.RunID)
	if err != nil {
		t.Fatalf("Get after concurrent closes: %v", err)
	}
	if gotCP.State != park.StateInterrupted || gotCP.Status != loop.StatusInterrupted {
		t.Fatalf("after concurrent closes state=%q status=%q, want interrupted/interrupted", gotCP.State, gotCP.Status)
	}
	if got := updater.snapshot(); len(got) != 1 || got[0] != loop.StatusInterrupted {
		t.Fatalf("concurrent duplicate closes emitted %d notifications (%v), want exactly 1 [interrupted]", len(got), got)
	}

	// 3. Concurrent CloseTransferredSource vs higher-fence Save (round-trip import) and local Complete.
	for iter := 0; iter < 10; iter++ {
		updater.reset()
		runID := "run_close_race_save_" + string(rune('a'+iter))
		f10 := int64(10)
		if err := store.Save(ctx, makeCP(runID, &f10)); err != nil {
			t.Fatalf("iter %d Save initial: %v", iter, err)
		}
		f25 := int64(25)
		higherCP := makeCP(runID, &f25)

		gate := make(chan struct{})
		var rwg sync.WaitGroup
		rwg.Add(2)
		var closeErr, saveErr error
		go func() {
			defer rwg.Done()
			<-gate
			closeErr = mgr.CloseTransferredSource(ctx, runID, "dev_comp", 23)
		}()
		go func() {
			defer rwg.Done()
			<-gate
			saveErr = store.Save(ctx, higherCP)
		}()
		close(gate)
		rwg.Wait()
		if closeErr != nil || saveErr != nil {
			t.Fatalf("iter %d race errors: close=%v save=%v", iter, closeErr, saveErr)
		}
		// Regardless of race ordering, fence 25 must NEVER be clobbered by a fence-23 close,
		// and at most 1 StatusInterrupted notification may have been emitted.
		finalCP, err := mgr.Get(ctx, runID)
		if err != nil {
			t.Fatalf("iter %d Get: %v", iter, err)
		}
		if finalCP.Fence == nil || *finalCP.Fence != 25 || finalCP.State != park.StateParked {
			t.Fatalf("iter %d fence-23 close clobbered higher-fence Save: state=%q fence=%v", iter, finalCP.State, finalCP.Fence)
		}
		if got := updater.snapshot(); len(got) > 1 {
			t.Fatalf("iter %d emitted >1 status update: %v", iter, got)
		}
	}

	// 4. Concurrent CloseTransferredSource vs local Complete(StatusDone):
	//    if local Complete runs first, CloseTransferredSource must not overwrite StateDone or notify.
	for iter := 0; iter < 10; iter++ {
		updater.reset()
		runID := "run_close_race_done_" + string(rune('a'+iter))
		f10 := int64(10)
		if err := store.Save(ctx, makeCP(runID, &f10)); err != nil {
			t.Fatalf("iter %d Save initial: %v", iter, err)
		}

		gate := make(chan struct{})
		var rwg sync.WaitGroup
		rwg.Add(2)
		var closeErr, compErr error
		go func() {
			defer rwg.Done()
			<-gate
			closeErr = mgr.CloseTransferredSource(ctx, runID, "dev_comp", 23)
		}()
		go func() {
			defer rwg.Done()
			<-gate
			compErr = store.Complete(ctx, runID, "", "local-done", loop.StatusDone, &park.Result{
				RunID:  runID,
				Status: loop.StatusDone,
			})
		}()
		close(gate)
		rwg.Wait()
		if closeErr != nil || compErr != nil {
			t.Fatalf("iter %d complete race errors: close=%v complete=%v", iter, closeErr, compErr)
		}
		finalCP, err := mgr.Get(ctx, runID)
		if err != nil {
			t.Fatalf("iter %d Get: %v", iter, err)
		}
		if finalCP.State != park.StateDone {
			t.Fatalf("iter %d final state = %q, want done", iter, finalCP.State)
		}
		if got := updater.snapshot(); len(got) > 1 {
			t.Fatalf("iter %d emitted >1 status update: %v", iter, got)
		}
	}
}
