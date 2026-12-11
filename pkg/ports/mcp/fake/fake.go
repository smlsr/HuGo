// Package fake provides an in-memory implementation of ports.MCPSession
// exposing the same four tools, one resource and one prompt as the HUGO MCP
// fixture server (/fake/mcp).
package fake

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// BigResultBytes is the exact byte length (200 KB) returned by big_result.
	BigResultBytes = 200 * 1024

	// DefaultResourceURI is the URI of the fixture resource exposed by New.
	DefaultResourceURI = "hugo://fixtures/notes/welcome"

	// DefaultPromptName is the name of the fixture prompt exposed by New.
	DefaultPromptName = "summarize_notes"
)

// Note represents a note created via the create_note fixture tool.
type Note struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Body  string `json:"body"`
}

// SentNote represents a message recorded by the send_note fixture tool.
type SentNote struct {
	ID      string `json:"id"`
	To      string `json:"to"`
	Subject string `json:"subject,omitempty"`
	Body    string `json:"body"`
}

// CallRecord records one invocation of MCPSession.Call for test assertions.
type CallRecord struct {
	Tool string
	Args map[string]any
}

// Session is an in-memory ports.MCPSession with the four fixture tools
// (echo, create_note, send_note, big_result), one resource and one prompt.
// All methods are safe for concurrent use.
type Session struct {
	mu        sync.RWMutex
	closed    bool
	tools     []ports.MCPTool
	resources []ports.MCPResource
	contents  map[string][]ports.MCPResourceContents
	prompts   []ports.MCPPrompt
	notes     []Note
	sent      []SentNote
	calls     []CallRecord
}

var _ ports.MCPSession = (*Session)(nil)

// New returns a ready-to-use fake MCP session seeded with the four fixture
// tools (echo, create_note, send_note, big_result), one resource and one prompt.
func New() *Session {
	return &Session{
		tools:     defaultTools(),
		resources: defaultResources(),
		contents:  defaultResourceContents(),
		prompts:   defaultPrompts(),
	}
}

// Tools returns a defensive copy of the session's advertised tools.
func (s *Session) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}

	out := make([]ports.MCPTool, len(s.tools))
	for i, tool := range s.tools {
		out[i] = cloneTool(tool)
	}
	return out, nil
}

// Call invokes one of the fixture tools by name. Unknown tool names return
// ports.ErrUnknownTool.
func (s *Session) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}

	s.calls = append(s.calls, CallRecord{
		Tool: name,
		Args: cloneArgs(args),
	})

	switch name {
	case "echo":
		text := stringArg(args, "text")
		return &ports.MCPToolResult{
			Content: []ports.MCPContent{{Type: "text", Text: text}},
		}, nil

	case "create_note":
		note := Note{
			ID:    fmt.Sprintf("note-%d", len(s.notes)+1),
			Title: stringArg(args, "title"),
			Body:  stringArg(args, "body"),
		}
		s.notes = append(s.notes, note)
		structured, err := json.Marshal(note)
		if err != nil {
			return nil, fmt.Errorf("marshal note: %w", err)
		}
		return &ports.MCPToolResult{
			Content:           []ports.MCPContent{{Type: "text", Text: fmt.Sprintf("created %s: %s", note.ID, note.Title)}},
			StructuredContent: structured,
		}, nil

	case "send_note":
		sent := SentNote{
			ID:      fmt.Sprintf("sent-%d", len(s.sent)+1),
			To:      stringArg(args, "to"),
			Subject: stringArg(args, "subject"),
			Body:    stringArg(args, "body"),
		}
		s.sent = append(s.sent, sent)
		structured, err := json.Marshal(sent)
		if err != nil {
			return nil, fmt.Errorf("marshal sent note: %w", err)
		}
		return &ports.MCPToolResult{
			Content:           []ports.MCPContent{{Type: "text", Text: fmt.Sprintf("sent %s to %s", sent.ID, sent.To)}},
			StructuredContent: structured,
		}, nil

	case "big_result":
		return &ports.MCPToolResult{
			Content: []ports.MCPContent{{Type: "text", Text: buildBigResult()}},
		}, nil

	default:
		return nil, fmt.Errorf("%w: %s", ports.ErrUnknownTool, name)
	}
}

// Resources returns a defensive copy of the session's advertised resources.
func (s *Session) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}

	out := make([]ports.MCPResource, len(s.resources))
	copy(out, s.resources)
	return out, nil
}

// ReadResource returns the contents of the resource identified by uri, or
// ports.ErrUnknownResource if no such resource exists.
func (s *Session) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}

	items, ok := s.contents[uri]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ports.ErrUnknownResource, uri)
	}
	out := make([]ports.MCPResourceContents, len(items))
	for i, item := range items {
		out[i] = item
		if item.Blob != nil {
			out[i].Blob = append([]byte(nil), item.Blob...)
		}
	}
	return out, nil
}

// Prompts returns a defensive copy of the session's advertised prompt templates.
func (s *Session) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}

	out := make([]ports.MCPPrompt, len(s.prompts))
	for i, p := range s.prompts {
		out[i] = p
		if p.Arguments != nil {
			out[i].Arguments = append([]ports.MCPPromptArgument(nil), p.Arguments...)
		}
	}
	return out, nil
}

// Close marks the session closed. Calling Close more than once is a no-op.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

// Notes returns a snapshot of notes created through create_note.
func (s *Session) Notes() []Note {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]Note(nil), s.notes...)
}

// SentNotes returns a snapshot of notes sent through send_note.
func (s *Session) SentNotes() []SentNote {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]SentNote(nil), s.sent...)
}

// Calls returns a snapshot of all tool calls recorded by the session.
func (s *Session) Calls() []CallRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]CallRecord, len(s.calls))
	for i, rec := range s.calls {
		out[i] = CallRecord{
			Tool: rec.Tool,
			Args: cloneArgs(rec.Args),
		}
	}
	return out
}

func boolPtr(v bool) *bool { return &v }

func defaultTools() []ports.MCPTool {
	return []ports.MCPTool{
		{
			Name:        "echo",
			Title:       "Echo",
			Description: "Echoes the supplied text back unchanged (read-only).",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "Echo",
				ReadOnlyHint:    true,
				DestructiveHint: boolPtr(false),
				IdempotentHint:  true,
				OpenWorldHint:   boolPtr(false),
			},
		},
		{
			Name:        "create_note",
			Title:       "Create Note",
			Description: "Creates a note in the fixture store (change).",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"title":{"type":"string"},"body":{"type":"string"}},"required":["title","body"]}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "Create Note",
				ReadOnlyHint:    false,
				DestructiveHint: boolPtr(false),
				IdempotentHint:  false,
				OpenWorldHint:   boolPtr(false),
			},
		},
		{
			Name:        "send_note",
			Title:       "Send Note",
			Description: "Sends a note to an external recipient (send).",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"},"subject":{"type":"string"},"body":{"type":"string"}},"required":["to","body"]}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "Send Note",
				ReadOnlyHint:    false,
				DestructiveHint: boolPtr(false),
				IdempotentHint:  false,
				OpenWorldHint:   boolPtr(true),
			},
		},
		{
			Name:        "big_result",
			Title:       "Big Result",
			Description: "Returns a deterministic 200 KB text payload for result-limit testing.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "Big Result",
				ReadOnlyHint:    true,
				DestructiveHint: boolPtr(false),
				IdempotentHint:  true,
				OpenWorldHint:   boolPtr(false),
			},
		},
	}
}

func defaultResources() []ports.MCPResource {
	text := defaultResourceText()
	return []ports.MCPResource{
		{
			URI:         DefaultResourceURI,
			Name:        "welcome-note",
			Title:       "Welcome Note",
			Description: "Fixture note resource for MCP resource listing and reads.",
			MIMEType:    "text/plain",
			Size:        int64(len(text)),
		},
	}
}

func defaultResourceText() string {
	return "Welcome to the HUGO MCP fixture server."
}

func defaultResourceContents() map[string][]ports.MCPResourceContents {
	return map[string][]ports.MCPResourceContents{
		DefaultResourceURI: {
			{
				URI:      DefaultResourceURI,
				MIMEType: "text/plain",
				Text:     defaultResourceText(),
			},
		},
	}
}

func defaultPrompts() []ports.MCPPrompt {
	return []ports.MCPPrompt{
		{
			Name:        DefaultPromptName,
			Title:       "Summarize Notes",
			Description: "Summarizes notes stored in the fixture MCP server.",
			Arguments: []ports.MCPPromptArgument{
				{
					Name:        "topic",
					Description: "Optional topic filter for the summary.",
					Required:    false,
				},
			},
		},
	}
}

func buildBigResult() string {
	const head = "HEAD:"
	const tail = ":TAIL"
	bodyLen := BigResultBytes - len(head) - len(tail)
	var b strings.Builder
	b.Grow(BigResultBytes)
	b.WriteString(head)
	const chunk = "0123456789abcdef"
	for b.Len()-len(head) < bodyLen {
		rem := bodyLen - (b.Len() - len(head))
		if rem >= len(chunk) {
			b.WriteString(chunk)
		} else {
			b.WriteString(chunk[:rem])
		}
	}
	b.WriteString(tail)
	return b.String()
}

func stringArg(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if ok {
		return s
	}
	return fmt.Sprint(v)
}

func cloneArgs(args map[string]any) map[string]any {
	if args == nil {
		return nil
	}
	cp := make(map[string]any, len(args))
	for k, v := range args {
		cp[k] = v
	}
	return cp
}

func cloneTool(t ports.MCPTool) ports.MCPTool {
	if t.InputSchema != nil {
		t.InputSchema = append(json.RawMessage(nil), t.InputSchema...)
	}
	if t.Annotations != nil {
		ann := *t.Annotations
		if ann.DestructiveHint != nil {
			v := *ann.DestructiveHint
			ann.DestructiveHint = &v
		}
		if ann.OpenWorldHint != nil {
			v := *ann.OpenWorldHint
			ann.OpenWorldHint = &v
		}
		t.Annotations = &ann
	}
	return t
}
