// Ticket: CAP-TASK-TRANSFER-ATTACH-02
package park_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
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
