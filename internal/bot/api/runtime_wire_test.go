package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

func TestCR024_BuildAppRuntimeWiresAllToolsAndDynamicDrivers(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()

	a, err := app.New(ctx, app.Config{
		Env:        "test",
		DataDir:    dataDir,
		ListenAddr: "127.0.0.1:0",
		Registrars: []func(*app.App) error{
			eventlog.Wire,
		},
	})
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	rt := localapi.BuildAppRuntime(a, eventlog.FromApp(a))
	if rt == nil {
		t.Fatal("expected non-nil AppRuntime")
	}
	if rt.Policy == nil {
		t.Fatal("expected non-nil Policy")
	}
	if rt.Approvals == nil {
		t.Fatal("expected non-nil Approvals backed by SQLite")
	}
	if rt.Hydrator == nil {
		t.Fatal("expected non-nil Hydrator")
	}
	if rt.Tools == nil {
		t.Fatal("expected non-nil ToolRegistry")
	}

	specs := rt.Tools.Specs()
	names := make(map[string]bool, len(specs))
	for _, s := range specs {
		names[s.Name] = true
	}
	wantTools := []string{
		"kv_get", "kv_set",
		"calendar_now", "calendar_add",
		"routine_create",
		"board_list", "board_topic_create",
		"attach_file", "attachment_read",
		"memory_read", "memory_write",
		"web_search", "fetch_page",
	}
	for _, want := range wantTools {
		if !names[want] {
			t.Errorf("expected tool %q to be registered in BuildAppRuntime; registered=%v", want, names)
		}
	}

	// Fake driver resolves cleanly outside production.
	drv, resolved, err := rt.DriverResolver(ctx, engregistry.ModelRoles{
		Main: engregistry.ModelRef{Engine: "fake", Model: "fake-smart"},
	}, engregistry.RoleMain)
	if err != nil || drv == nil || resolved.Ref.Engine != "fake" {
		t.Fatalf("expected fake driver resolution, got drv=%v resolved=%+v err=%v", drv, resolved, err)
	}

	// Companion RegisterBaseTools omits memory_read/memory_write to avoid colliding with Activator's memory toolset.
	compReg := loop.NewToolRegistry()
	if err := rt.RegisterBaseTools(ctx, "01J000000000000000000BOT01", compReg); err != nil {
		t.Fatalf("RegisterBaseTools: %v", err)
	}
	for _, s := range compReg.Specs() {
		if s.Name == "memory_read" || s.Name == "memory_write" {
			t.Errorf("RegisterBaseTools should not register %q (companion registers its own memory toolset)", s.Name)
		}
	}
}

type fixedClock struct {
	ports.RealClock
	now time.Time
}

func (c fixedClock) Now() time.Time { return c.now }

func TestCR024_ApplyRuntimeContextInjectsClockKVCalendarOnce(t *testing.T) {
	fixedNow := time.Date(2026, 12, 13, 16, 30, 0, 0, time.UTC)
	endAt := time.Date(2026, 12, 14, 14, 30, 0, 0, time.UTC)
	run := &loop.Run{Soul: "You are Atlas."}
	snap := hydrate.FrozenSnapshot{
		LocalClock: &collab.LocalClock{Timezone: "America/New_York"},
		KVPinned: collab.KVPinned{
			Entries: []collab.KVEntry{{Namespace: "bot", Key: "project", Value: []byte("HuGo")}},
		},
		CalendarItems: []collab.CalendarItem{
			{
				Title:    "Standup",
				StartsAt: time.Date(2026, 12, 14, 14, 0, 0, 0, time.UTC),
				EndsAt:   &endAt,
			},
		},
	}

	clk := fixedClock{now: fixedNow}
	localapi.ApplyRuntimeContext(run, snap, clk)
	if !strings.Contains(run.Soul, "<runtime_context>") {
		t.Fatalf("expected <runtime_context> in Soul, got %q", run.Soul)
	}
	if !strings.Contains(run.Soul, "America/New_York") || !strings.Contains(run.Soul, "2026-12-13") {
		t.Fatalf("expected resolved NY date/tz in Soul, got %q", run.Soul)
	}
	if !strings.Contains(run.Soul, "bot/project: HuGo") || !strings.Contains(run.Soul, "Standup") {
		t.Fatalf("expected pinned KV and calendar in Soul, got %q", run.Soul)
	}

	// Idempotent: calling twice must not duplicate <runtime_context>.
	once := run.Soul
	localapi.ApplyRuntimeContext(run, snap, clk)
	if run.Soul != once {
		t.Fatalf("ApplyRuntimeContext duplicated context block")
	}

	// Verify extra registry takes priority in BuildAppDriverResolver.
	extra := engregistry.New()
	if err := extra.RegisterDriver("google", fake.New()); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}
	resolver := localapi.BuildAppDriverResolver(nil, extra)
	drv, resolved, err := resolver(context.Background(), engregistry.ModelRoles{
		Main: engregistry.ModelRef{Engine: "google", Model: "fake-smart"},
	}, engregistry.RoleMain)
	if err != nil || drv == nil || resolved.Ref.Engine != "google" || resolved.Ref.Model != "fake-smart" {
		t.Fatalf("extra registry override failed: drv=%v resolved=%+v err=%v", drv, resolved, err)
	}
}
