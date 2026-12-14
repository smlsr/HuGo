package companion_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/companion"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestAC1_CompanionExecutionInjectsBotDisplayNameAndInterpolatesSoul(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 14, 16, 15, 0, 0, time.UTC))
	dir := t.TempDir()

	store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "companion.db"), nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const (
		acctID   = "01J0000000000000000000E2E1"
		botID    = "01J0SEED0000000000000B0T77"
		deviceID = "01J0DEV0000000000000000077"
	)

	evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{
		DeviceID: deviceID,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}

	var capturedSys string
	drv := &scriptedDriver{
		steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				var sb strings.Builder
				for _, blk := range req.System {
					sb.WriteString(blk.Text)
					sb.WriteString("\n\n")
				}
				capturedSys = sb.String()
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("I am Muse Companion Validator running on Live VM Companion.")},
				}, nil
			},
		},
	}

	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	soulTemplate := "You are {{bot_name}} operating on {{companion_name}} in {{routing_mode}} mode at {{current_time}}."
	puller := companion.CloudStatePullerFunc(func(_ context.Context, _ companion.PullRequest) (companion.BotSnapshot, error) {
		return companion.BotSnapshot{
			Bot: app.BotRecord{
				ID:           botID,
				AccountID:    acctID,
				Name:         "Muse Companion Validator",
				Instructions: soulTemplate,
				ModelsJSON:   `{"main":{"engine":"scripted","model":"atlas-test"}}`,
				Placement:    "companion",
				ApprovalMode: "auto",
				MemoryOn:     true,
				Version:      1,
			},
			Instructions: soulTemplate,
		}, nil
	})

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:   deviceID,
		DeviceName: "Live VM Companion",
		AccountID:  acctID,
		DataDir:    filepath.Join(dir, "mem"),
		Puller:     puller,
		Store:      store,
		Events:     evLog,
		Registry:   engReg,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	t.Cleanup(func() { _ = act.Close(context.Background()) })

	acctCtx := ports.WithAccount(ctx, acctID)
	payload, err := json.Marshal(map[string]any{
		"bot_id":              botID,
		"companion_device_id": deviceID,
		"fence":               1,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	res, err := act.ApplyActivate(acctCtx, ports.Command{
		AccountID: acctID,
		Type:      companion.CommandTypeBotActivate,
		Payload:   payload,
	})
	if err != nil || res.Rejected {
		t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
	}

	msgRes, err := act.RunMessage(acctCtx, companion.MessageRequest{
		AccountID: acctID,
		BotID:     botID,
		Text:      "Identify yourself.",
		MaxSteps:  3,
	})
	if err != nil {
		t.Fatalf("RunMessage: %v", err)
	}
	if !strings.Contains(msgRes.Text, "Muse Companion Validator") {
		t.Fatalf("unexpected reply text: %q", msgRes.Text)
	}

	for _, want := range []string{
		"## Identity",
		"You are Muse Companion Validator (@muse-companion-validator) on HuGo.",
		"Execution node: Live VM Companion (companion)",
		"Routing mode: direct (model: scripted/atlas-test)",
		"You are Muse Companion Validator operating on Live VM Companion in direct mode at 2026-12-14T16:15:00Z.",
	} {
		if !strings.Contains(capturedSys, want) {
			t.Errorf("companion TurnRequest.System missing %q\nfull system:\n%s", want, capturedSys)
		}
	}
	if strings.Contains(capturedSys, botID) {
		t.Errorf("companion TurnRequest.System surfaced raw BotID ULID:\n%s", capturedSys)
	}
	if leaks := interpolate.FindUnresolvedPlaceholders(capturedSys); len(leaks) > 0 {
		t.Errorf("companion TurnRequest.System contains unresolved placeholders: %v\n%s", leaks, capturedSys)
	}
}

func TestAC5_CompanionRunMessageResolvesDefaultSelectionAutoRouting(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 14, 16, 20, 0, 0, time.UTC))

	store, err := app.OpenSQLiteStore(ctx, filepath.Join(dir, "companion.db"), nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const (
		acctID   = "01J0SEED000000000000000002"
		botID    = "01J0SEED0000000000000B0T77"
		deviceID = "01J0SEED0000000000000DEV77"
	)

	evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{
		DeviceID: deviceID,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}

	var capturedSys string
	drv := &scriptedDriver{
		steps: []func(ctx context.Context, req ports.TurnRequest) (*ports.Message, error){
			func(_ context.Context, req ports.TurnRequest) (*ports.Message, error) {
				var sb strings.Builder
				for _, blk := range req.System {
					sb.WriteString(blk.Text)
					sb.WriteString("\n\n")
				}
				capturedSys = sb.String()
				return &ports.Message{
					Role:   ports.RoleAssistant,
					Model:  req.Model,
					Blocks: []ports.ContentBlock{ports.TextBlock("auto routing confirmed")},
				}, nil
			},
		},
	}
	engReg := engregistry.New(engregistry.WithClock(clk))
	if err := engReg.RegisterDriver("scripted", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}

	puller := companion.CloudStatePullerFunc(func(_ context.Context, _ companion.PullRequest) (companion.BotSnapshot, error) {
		return companion.BotSnapshot{
			Bot: app.BotRecord{
				ID:           botID,
				AccountID:    acctID,
				Name:         "Muse Auto Bot",
				Instructions: "Mode is {{routing_mode}} for {{bot_name}}.",
				ModelsJSON:   `{"main":{"engine":"scripted","model":"atlas-test"},"_default_selection":{"mode":"cloud","reasoning_effort":"auto"}}`,
				Placement:    "companion",
				ApprovalMode: "auto",
				MemoryOn:     true,
				Version:      1,
			},
			Instructions: "Mode is {{routing_mode}} for {{bot_name}}.",
		}, nil
	})

	act, err := companion.NewActivator(companion.ActivatorConfig{
		DeviceID:   deviceID,
		DeviceName: "Auto VM Companion",
		AccountID:  acctID,
		DataDir:    filepath.Join(dir, "mem"),
		Puller:     puller,
		Store:      store,
		Events:     evLog,
		Registry:   engReg,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewActivator: %v", err)
	}
	t.Cleanup(func() { _ = act.Close(context.Background()) })

	acctCtx := ports.WithAccount(ctx, acctID)
	payload, err := json.Marshal(map[string]any{
		"bot_id":              botID,
		"companion_device_id": deviceID,
		"fence":               1,
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	if res, err := act.ApplyActivate(acctCtx, ports.Command{
		AccountID: acctID,
		Type:      companion.CommandTypeBotActivate,
		Payload:   payload,
	}); err != nil || res.Rejected {
		t.Fatalf("ApplyActivate: res=%+v err=%v", res, err)
	}

	if _, err := act.RunMessage(acctCtx, companion.MessageRequest{
		AccountID: acctID,
		BotID:     botID,
		Text:      "Check routing mode.",
		MaxSteps:  3,
	}); err != nil {
		t.Fatalf("RunMessage: %v", err)
	}
	if !strings.Contains(capturedSys, "Routing mode: auto") || !strings.Contains(capturedSys, "Mode is auto for Muse Auto Bot.") {
		t.Fatalf("expected _default_selection cloud+auto to render routing_mode=auto, got:\n%s", capturedSys)
	}
}
