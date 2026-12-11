// Package conformance provides a shared contract test suite that every
// ports.MCPSession implementation (fake, stdio, HTTP, SSE, gateway) can run
// against the four-tool fixture server contract.
package conformance

import (
	"context"
	"errors"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// RunSessionSuite exercises the core ports.MCPSession contract against a
// session factory backed by the four-tool fixture server (echo, create_note,
// send_note, big_result).
func RunSessionSuite(t *testing.T, newSession func(t *testing.T) ports.MCPSession) {
	t.Helper()

	t.Run("ToolsListsFixtureSetWithAnnotations", func(t *testing.T) {
		s := newSession(t)
		defer func() { _ = s.Close() }()

		tools, err := s.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() unexpected error: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("Tools() returned %d tools, want 4", len(tools))
		}

		byName := make(map[string]ports.MCPTool, len(tools))
		for _, tool := range tools {
			if tool.Annotations == nil {
				t.Errorf("tool %q missing Annotations", tool.Name)
			}
			byName[tool.Name] = tool
		}

		for _, name := range []string{"echo", "create_note", "send_note", "big_result"} {
			if _, ok := byName[name]; !ok {
				t.Errorf("Tools() missing expected fixture tool %q", name)
			}
		}
		if echo := byName["echo"]; echo.Annotations == nil || !echo.Annotations.ReadOnlyHint {
			t.Errorf("tool echo should carry ReadOnlyHint=true, got %+v", echo.Annotations)
		}
	})

	t.Run("CallEchoReturnsText", func(t *testing.T) {
		s := newSession(t)
		defer func() { _ = s.Close() }()

		res, err := s.Call(context.Background(), "echo", map[string]any{"text": "hello hugo"})
		if err != nil {
			t.Fatalf("Call(echo) unexpected error: %v", err)
		}
		if res == nil || len(res.Content) == 0 || res.Content[0].Text != "hello hugo" {
			t.Fatalf("Call(echo) = %+v, want text %q", res, "hello hugo")
		}
	})

	t.Run("CallUnknownToolReturnsErrUnknownTool", func(t *testing.T) {
		s := newSession(t)
		defer func() { _ = s.Close() }()

		_, err := s.Call(context.Background(), "does_not_exist", nil)
		if !errors.Is(err, ports.ErrUnknownTool) {
			t.Fatalf("Call(unknown) error = %v, want errors.Is(ports.ErrUnknownTool)", err)
		}
	})

	t.Run("ResourcesAndReadResource", func(t *testing.T) {
		s := newSession(t)
		defer func() { _ = s.Close() }()

		resources, err := s.Resources(context.Background())
		if err != nil {
			t.Fatalf("Resources() unexpected error: %v", err)
		}
		if len(resources) < 1 {
			t.Fatalf("Resources() returned %d items, want >= 1", len(resources))
		}

		contents, err := s.ReadResource(context.Background(), resources[0].URI)
		if err != nil {
			t.Fatalf("ReadResource(%q) unexpected error: %v", resources[0].URI, err)
		}
		if len(contents) < 1 || contents[0].URI != resources[0].URI {
			t.Fatalf("ReadResource(%q) = %+v, want at least one item matching URI", resources[0].URI, contents)
		}
	})

	t.Run("PromptsListsAtLeastOne", func(t *testing.T) {
		s := newSession(t)
		defer func() { _ = s.Close() }()

		prompts, err := s.Prompts(context.Background())
		if err != nil {
			t.Fatalf("Prompts() unexpected error: %v", err)
		}
		if len(prompts) < 1 {
			t.Fatalf("Prompts() returned %d items, want >= 1", len(prompts))
		}
	})

	t.Run("CloseIsIdempotent", func(t *testing.T) {
		s := newSession(t)
		if err := s.Close(); err != nil {
			t.Fatalf("first Close() error: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("second Close() error: %v", err)
		}
	})
}
