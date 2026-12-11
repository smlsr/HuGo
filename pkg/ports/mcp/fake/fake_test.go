package fake_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/mcp/conformance"
	"github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

func TestAC1_FakeSessionToolsReturnsFourAnnotatedTools(t *testing.T) {
	s := fake.New()
	defer func() { _ = s.Close() }()

	tools, err := s.Tools(context.Background())
	if err != nil {
		t.Fatalf("Tools() error = %v", err)
	}
	if len(tools) != 4 {
		t.Fatalf("Tools() count = %d, want 4", len(tools))
	}

	want := map[string]struct {
		readOnly    bool
		destructive bool
		openWorld   bool
	}{
		"echo":        {readOnly: true, destructive: false, openWorld: false},
		"create_note": {readOnly: false, destructive: false, openWorld: false},
		"send_note":   {readOnly: false, destructive: false, openWorld: true},
		"big_result":  {readOnly: true, destructive: false, openWorld: false},
	}

	seen := make(map[string]bool, len(tools))
	for _, tool := range tools {
		seen[tool.Name] = true
		exp, ok := want[tool.Name]
		if !ok {
			t.Errorf("unexpected tool %q", tool.Name)
			continue
		}
		if tool.Annotations == nil {
			t.Errorf("tool %q has nil Annotations", tool.Name)
			continue
		}
		if tool.Annotations.Title == "" {
			t.Errorf("tool %q has empty Annotations.Title", tool.Name)
		}
		if tool.Annotations.ReadOnlyHint != exp.readOnly {
			t.Errorf("tool %q ReadOnlyHint = %v, want %v", tool.Name, tool.Annotations.ReadOnlyHint, exp.readOnly)
		}
		if tool.Annotations.IsDestructive() != exp.destructive {
			t.Errorf("tool %q IsDestructive() = %v, want %v", tool.Name, tool.Annotations.IsDestructive(), exp.destructive)
		}
		if tool.Annotations.IsOpenWorld() != exp.openWorld {
			t.Errorf("tool %q IsOpenWorld() = %v, want %v", tool.Name, tool.Annotations.IsOpenWorld(), exp.openWorld)
		}
		if len(tool.InputSchema) == 0 {
			t.Errorf("tool %q has empty InputSchema", tool.Name)
		}
	}

	for name := range want {
		if !seen[name] {
			t.Errorf("missing expected tool %q", name)
		}
	}

	// Mutating the returned slice or annotations must not corrupt session state.
	tools[0].Annotations.ReadOnlyHint = !tools[0].Annotations.ReadOnlyHint
	again, err := s.Tools(context.Background())
	if err != nil {
		t.Fatalf("second Tools() error = %v", err)
	}
	if again[0].Annotations.ReadOnlyHint == tools[0].Annotations.ReadOnlyHint {
		t.Errorf("Tools() did not return a defensive copy of Annotations")
	}
}

func TestAC2_CallUnknownToolReturnsErrUnknownTool(t *testing.T) {
	s := fake.New()
	defer func() { _ = s.Close() }()

	res, err := s.Call(context.Background(), "nonexistent_tool", map[string]any{"x": 1})
	if res != nil {
		t.Errorf("Call(unknown) result = %+v, want nil", res)
	}
	if !errors.Is(err, ports.ErrUnknownTool) {
		t.Fatalf("Call(unknown) error = %v, want errors.Is(ports.ErrUnknownTool)", err)
	}
}

func TestAC3_FakeSessionConformanceAndFixtureBehavior(t *testing.T) {
	conformance.RunSessionSuite(t, func(t *testing.T) ports.MCPSession {
		return fake.New()
	})

	t.Run("FixtureToolsBehavior", func(t *testing.T) {
		s := fake.New()
		defer func() { _ = s.Close() }()
		ctx := context.Background()

		// create_note
		createRes, err := s.Call(ctx, "create_note", map[string]any{
			"title": "Standup",
			"body":  "Ship CON-PORTS-MCP",
		})
		if err != nil {
			t.Fatalf("Call(create_note) error = %v", err)
		}
		if len(createRes.StructuredContent) == 0 {
			t.Errorf("Call(create_note) expected non-empty StructuredContent")
		}
		if got := s.Notes(); len(got) != 1 || got[0].Title != "Standup" || got[0].Body != "Ship CON-PORTS-MCP" {
			t.Errorf("Notes() = %+v, want 1 note with Standup", got)
		}

		// send_note
		sendRes, err := s.Call(ctx, "send_note", map[string]any{
			"to":      "owner@acme.test",
			"subject": "Update",
			"body":    "Ready for review",
		})
		if err != nil {
			t.Fatalf("Call(send_note) error = %v", err)
		}
		if len(sendRes.StructuredContent) == 0 {
			t.Errorf("Call(send_note) expected non-empty StructuredContent")
		}
		if got := s.SentNotes(); len(got) != 1 || got[0].To != "owner@acme.test" {
			t.Errorf("SentNotes() = %+v, want 1 sent note to owner@acme.test", got)
		}

		// big_result returns exactly 200 KB with head and tail markers
		bigRes, err := s.Call(ctx, "big_result", nil)
		if err != nil {
			t.Fatalf("Call(big_result) error = %v", err)
		}
		if len(bigRes.Content) != 1 {
			t.Fatalf("Call(big_result) content count = %d, want 1", len(bigRes.Content))
		}
		payload := bigRes.Content[0].Text
		if len(payload) != fake.BigResultBytes {
			t.Errorf("big_result length = %d, want %d", len(payload), fake.BigResultBytes)
		}
		if !strings.HasPrefix(payload, "HEAD:") || !strings.HasSuffix(payload, ":TAIL") {
			t.Errorf("big_result missing HEAD:/:TAIL markers")
		}

		if got := s.Calls(); len(got) != 3 {
			t.Errorf("Calls() count = %d, want 3", len(got))
		}
	})

	t.Run("UnknownResourceAndClosedSessionAndCancel", func(t *testing.T) {
		s := fake.New()
		ctx := context.Background()

		if _, err := s.ReadResource(ctx, "hugo://missing"); !errors.Is(err, ports.ErrUnknownResource) {
			t.Errorf("ReadResource(missing) error = %v, want ErrUnknownResource", err)
		}

		canceledCtx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := s.Tools(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Errorf("Tools(canceled) error = %v, want context.Canceled", err)
		}
		if _, err := s.Call(canceledCtx, "echo", nil); !errors.Is(err, context.Canceled) {
			t.Errorf("Call(canceled) error = %v, want context.Canceled", err)
		}
		if _, err := s.Resources(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Errorf("Resources(canceled) error = %v, want context.Canceled", err)
		}
		if _, err := s.ReadResource(canceledCtx, fake.DefaultResourceURI); !errors.Is(err, context.Canceled) {
			t.Errorf("ReadResource(canceled) error = %v, want context.Canceled", err)
		}
		if _, err := s.Prompts(canceledCtx); !errors.Is(err, context.Canceled) {
			t.Errorf("Prompts(canceled) error = %v, want context.Canceled", err)
		}

		if err := s.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
		if _, err := s.Tools(ctx); !errors.Is(err, ports.ErrMCPSessionClosed) {
			t.Errorf("Tools(closed) error = %v, want ErrMCPSessionClosed", err)
		}
		if _, err := s.Call(ctx, "echo", nil); !errors.Is(err, ports.ErrMCPSessionClosed) {
			t.Errorf("Call(closed) error = %v, want ErrMCPSessionClosed", err)
		}
		if _, err := s.Resources(ctx); !errors.Is(err, ports.ErrMCPSessionClosed) {
			t.Errorf("Resources(closed) error = %v, want ErrMCPSessionClosed", err)
		}
		if _, err := s.ReadResource(ctx, fake.DefaultResourceURI); !errors.Is(err, ports.ErrMCPSessionClosed) {
			t.Errorf("ReadResource(closed) error = %v, want ErrMCPSessionClosed", err)
		}
		if _, err := s.Prompts(ctx); !errors.Is(err, ports.ErrMCPSessionClosed) {
			t.Errorf("Prompts(closed) error = %v, want ErrMCPSessionClosed", err)
		}
	})

	t.Run("ConcurrentCallsRaceSafe", func(t *testing.T) {
		s := fake.New()
		defer func() { _ = s.Close() }()
		ctx := context.Background()

		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := s.Tools(ctx); err != nil {
					t.Errorf("concurrent Tools() error = %v", err)
				}
				if _, err := s.Call(ctx, "create_note", map[string]any{"title": "t", "body": "b"}); err != nil {
					t.Errorf("concurrent Call(create_note) error = %v", err)
				}
				if _, err := s.ReadResource(ctx, fake.DefaultResourceURI); err != nil {
					t.Errorf("concurrent ReadResource() error = %v", err)
				}
			}()
		}
		wg.Wait()

		if got := len(s.Notes()); got != 8 {
			t.Errorf("Notes() count = %d, want 8", got)
		}
	})

	t.Run("ToolAnnotationsNilDefaults", func(t *testing.T) {
		var nilAnn *ports.ToolAnnotations
		if !nilAnn.IsDestructive() {
			t.Errorf("nil ToolAnnotations.IsDestructive() = false, want true")
		}
		if !nilAnn.IsOpenWorld() {
			t.Errorf("nil ToolAnnotations.IsOpenWorld() = false, want true")
		}
		ro := &ports.ToolAnnotations{ReadOnlyHint: true}
		if ro.IsDestructive() {
			t.Errorf("ReadOnly ToolAnnotations.IsDestructive() = true, want false")
		}
		empty := &ports.ToolAnnotations{}
		if !empty.IsDestructive() || !empty.IsOpenWorld() {
			t.Errorf("empty ToolAnnotations defaults: destructive=%v openWorld=%v, want true/true", empty.IsDestructive(), empty.IsOpenWorld())
		}
	})
}
