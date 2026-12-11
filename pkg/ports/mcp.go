// Package ports defines transport- and vendor-agnostic interfaces shared
// across HUGO services and tested via in-memory fakes.
package ports

import (
	"context"
	"encoding/json"
	"errors"
)

var (
	// ErrUnknownTool is returned by MCPSession.Call when the requested tool
	// is not advertised by the server.
	ErrUnknownTool = errors.New("ports: unknown MCP tool")

	// ErrUnknownResource is returned by MCPSession.ReadResource when the
	// requested resource URI does not exist on the server.
	ErrUnknownResource = errors.New("ports: unknown MCP resource")

	// ErrMCPSessionClosed is returned by MCPSession operations invoked after
	// Close has been called.
	ErrMCPSessionClosed = errors.New("ports: MCP session closed")
)

// ToolAnnotations carries optional behavioural hints advertised by an MCP tool.
// Per MCP conventions, nil DestructiveHint and OpenWorldHint default to true
// when ReadOnlyHint is false; policy defaults derive from these hints.
type ToolAnnotations struct {
	// Title is a human-readable display name for the tool.
	Title string `json:"title,omitempty"`
	// ReadOnlyHint indicates the tool does not modify its environment.
	ReadOnlyHint bool `json:"readOnlyHint,omitempty"`
	// DestructiveHint indicates the tool may perform destructive updates.
	// Nil means unspecified (defaults to true unless ReadOnlyHint is true).
	DestructiveHint *bool `json:"destructiveHint,omitempty"`
	// IdempotentHint indicates repeated calls with the same arguments have no
	// additional effect.
	IdempotentHint bool `json:"idempotentHint,omitempty"`
	// OpenWorldHint indicates the tool interacts with external entities beyond
	// a closed local domain. Nil means unspecified (defaults to true).
	OpenWorldHint *bool `json:"openWorldHint,omitempty"`
}

// IsDestructive reports whether the tool should be treated as destructive.
// Read-only tools are never destructive; otherwise nil defaults to true.
func (a *ToolAnnotations) IsDestructive() bool {
	if a == nil {
		return true
	}
	if a.ReadOnlyHint {
		return false
	}
	if a.DestructiveHint == nil {
		return true
	}
	return *a.DestructiveHint
}

// IsOpenWorld reports whether the tool should be treated as interacting with
// external entities. Nil annotations or a nil OpenWorldHint default to true.
func (a *ToolAnnotations) IsOpenWorld() bool {
	if a == nil || a.OpenWorldHint == nil {
		return true
	}
	return *a.OpenWorldHint
}

// MCPTool describes a single tool exposed by an MCP server.
type MCPTool struct {
	// Name is the unique tool identifier on the server.
	Name string `json:"name"`
	// Title is an optional human-readable title for the tool.
	Title string `json:"title,omitempty"`
	// Description explains what the tool does for the model and operator.
	Description string `json:"description,omitempty"`
	// InputSchema is the JSON Schema describing the tool's argument object.
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	// Annotations carries optional behavioural hints used by the policy layer.
	Annotations *ToolAnnotations `json:"annotations,omitempty"`
}

// MCPContent represents one content item in an MCPToolResult.
type MCPContent struct {
	// Type identifies the content kind (for example "text", "image", or "resource").
	Type string `json:"type"`
	// Text holds text content when Type is "text".
	Text string `json:"text,omitempty"`
	// Data holds raw binary payload when Type is "image" or binary content.
	Data []byte `json:"data,omitempty"`
	// MIMEType is the media type for Data or resource payloads.
	MIMEType string `json:"mimeType,omitempty"`
	// Resource holds an embedded resource when Type is "resource".
	Resource *MCPResourceContents `json:"resource,omitempty"`
}

// MCPToolResult is the outcome returned by MCPSession.Call.
type MCPToolResult struct {
	// Content holds the ordered content items returned by the tool.
	Content []MCPContent `json:"content,omitempty"`
	// StructuredContent holds an optional JSON object kept verbatim up to the
	// configured result-size limit.
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	// IsError indicates the tool completed but reported a domain-level error.
	IsError bool `json:"isError,omitempty"`
}

// MCPResource describes a readable resource advertised by an MCP server.
type MCPResource struct {
	// URI uniquely identifies the resource on the server.
	URI string `json:"uri"`
	// Name is a short identifier for the resource.
	Name string `json:"name"`
	// Title is an optional human-readable display title.
	Title string `json:"title,omitempty"`
	// Description describes the resource's contents.
	Description string `json:"description,omitempty"`
	// MIMEType is the media type of the resource if known.
	MIMEType string `json:"mimeType,omitempty"`
	// Size is the optional byte length of the resource.
	Size int64 `json:"size,omitempty"`
}

// MCPResourceContents holds the payload of a resource returned by ReadResource.
type MCPResourceContents struct {
	// URI identifies the resource whose contents are carried here.
	URI string `json:"uri"`
	// MIMEType is the media type of the contents.
	MIMEType string `json:"mimeType,omitempty"`
	// Text holds UTF-8 text content when the resource is textual.
	Text string `json:"text,omitempty"`
	// Blob holds raw bytes when the resource is binary.
	Blob []byte `json:"blob,omitempty"`
}

// MCPPromptArgument describes an argument accepted by an MCPPrompt.
type MCPPromptArgument struct {
	// Name is the argument key.
	Name string `json:"name"`
	// Description explains how the argument is used in the prompt template.
	Description string `json:"description,omitempty"`
	// Required reports whether callers must supply this argument.
	Required bool `json:"required,omitempty"`
}

// MCPPrompt describes a prompt template exposed by an MCP server.
type MCPPrompt struct {
	// Name is the unique prompt identifier (exposed as a slash command).
	Name string `json:"name"`
	// Title is an optional human-readable display title.
	Title string `json:"title,omitempty"`
	// Description explains what the prompt template produces.
	Description string `json:"description,omitempty"`
	// Arguments lists the template parameters accepted by the prompt.
	Arguments []MCPPromptArgument `json:"arguments,omitempty"`
}

// MCPSession is the transport-agnostic client session to a single MCP server.
// Implementations cover stdio, streamable HTTP, SSE and the cloud gateway;
// tests use the in-memory fake in pkg/ports/mcp/fake.
type MCPSession interface {
	// Tools returns the tools advertised by the server, including any annotations.
	Tools(ctx context.Context) ([]MCPTool, error)
	// Call invokes the named tool with JSON-compatible arguments.
	// Invoking a tool not advertised by the server returns ErrUnknownTool.
	Call(ctx context.Context, name string, args map[string]any) (*MCPToolResult, error)
	// Resources returns the resources exposed by the server.
	Resources(ctx context.Context) ([]MCPResource, error)
	// ReadResource returns the contents of the resource identified by uri.
	// Reading an unknown URI returns ErrUnknownResource.
	ReadResource(ctx context.Context, uri string) ([]MCPResourceContents, error)
	// Prompts returns the prompt templates exposed by the server.
	Prompts(ctx context.Context) ([]MCPPrompt, error)
	// Close terminates the session and releases underlying resources.
	Close() error
}
