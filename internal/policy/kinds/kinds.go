// Package kinds defines HUGO's ten policy action kinds and deterministic
// classification for tool and browser calls (docs/spec/DESIGN.md §15,
// docs/spec/DOMAIN-FLOWS.md F2).
package kinds

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Kind aliases ports.ActionKind so policy classification and policy evaluation
// share a single canonical set of ten action kinds without conversion.
type Kind = ports.ActionKind

const (
	KindRead       Kind = ports.ActionKindRead
	KindChange     Kind = ports.ActionKindChange
	KindSend       Kind = ports.ActionKindSend
	KindPublish    Kind = ports.ActionKindPublish
	KindDelete     Kind = ports.ActionKindDelete
	KindShare      Kind = ports.ActionKindShare
	KindPay        Kind = ports.ActionKindPay
	KindCredential Kind = ports.ActionKindCredentialChange
	KindSetting    Kind = ports.ActionKindAccountSetting
	KindExec       Kind = ports.ActionKindExec
)

var allKinds = []Kind{
	KindRead,
	KindChange,
	KindSend,
	KindPublish,
	KindDelete,
	KindShare,
	KindPay,
	KindCredential,
	KindSetting,
	KindExec,
}

// All returns a copy of all ten canonical action kinds.
func All() []Kind {
	return slices.Clone(allKinds)
}

// Valid reports whether k is one of the ten canonical action kinds.
func Valid(k Kind) bool {
	return slices.Contains(allKinds, k)
}

// Call describes a proposed tool invocation for policy classification.
// Classify inspects only structural metadata (Tool, argument names, and
// Annotations) and never inspects argument values or message body text.
type Call struct {
	// Tool is the registered tool name (built-in or MCP server__tool).
	Tool string
	// Arguments holds an optional raw JSON object whose keys (never values)
	// are extracted as argument names.
	Arguments json.RawMessage
	// ArgNames holds optional explicit argument names merged with Arguments keys.
	ArgNames []string
	// Annotations carries optional MCP or built-in behavioural hints.
	Annotations *ports.ToolAnnotations
}

// FromToolCall builds a classification Call from a ports.ToolCall and optional
// tool annotations.
func FromToolCall(tc ports.ToolCall, ann *ports.ToolAnnotations) Call {
	return Call{
		Tool:        tc.Name,
		Arguments:   tc.Arguments,
		Annotations: ann,
	}
}

// ArgumentNames returns the deduplicated, sorted argument names from ArgNames
// and JSON object keys in Arguments. String and primitive values in Arguments
// are never read or returned.
func (c Call) ArgumentNames() []string {
	seen := make(map[string]struct{}, len(c.ArgNames))
	names := make([]string, 0, len(c.ArgNames))
	add := func(name string) {
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}

	for _, name := range c.ArgNames {
		add(name)
	}

	if len(c.Arguments) > 0 {
		var decoded any
		if err := json.Unmarshal(c.Arguments, &decoded); err == nil {
			collectJSONKeys(decoded, add)
		}
	}

	slices.Sort(names)
	return names
}

func collectJSONKeys(v any, add func(string)) {
	switch node := v.(type) {
	case map[string]any:
		for k, val := range node {
			add(k)
			collectJSONKeys(val, add)
		}
	case []any:
		for _, elem := range node {
			collectJSONKeys(elem, add)
		}
	}
}

// PageInfo carries browser page context for policy classification.
type PageInfo struct {
	// URL is the current page address; only the path component (never query or
	// fragment) is read during classification.
	URL string
	// ButtonLabel is the accessible label of the targeted button or control.
	ButtonLabel string
	// FieldNames lists accessible names, labels, or input types of targeted fields.
	FieldNames []string
}

// Path returns the decoded URL path component with query string and fragment
// stripped so query parameters carrying tokens never classify a page as a
// credentials page.
func (p *PageInfo) Path() string {
	if p == nil {
		return ""
	}
	raw := strings.TrimSpace(p.URL)
	if raw == "" {
		return ""
	}
	// Strip query and fragment before parsing so malformed URLs cannot leak
	// query parameters or fragments into the path.
	if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
		raw = raw[:idx]
	}
	if raw == "" {
		return ""
	}
	if u, err := url.Parse(raw); err == nil {
		return u.Path
	}
	// Fallback for malformed percent-escapes or hosts: drop scheme+authority if present.
	if schemeIdx := strings.Index(raw, "://"); schemeIdx >= 0 {
		rest := raw[schemeIdx+3:]
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			return rest[slashIdx:]
		}
		return ""
	}
	return raw
}

// Button returns the targeted button label, or "" if p is nil.
func (p *PageInfo) Button() string {
	if p == nil {
		return ""
	}
	return p.ButtonLabel
}

// Fields returns the targeted field names, or nil if p is nil.
func (p *PageInfo) Fields() []string {
	if p == nil {
		return nil
	}
	return p.FieldNames
}

// Classify determines the ActionKind of a proposed tool call using only what
// the action IS (tool name, argument names, button label, field names, and URL
// path up to the path) and never the text it writes.
func Classify(call Call, page *PageInfo) Kind {
	if call.Annotations != nil && call.Annotations.ReadOnlyHint {
		return KindRead
	}

	argNames := call.ArgumentNames()
	button := page.Button()
	fields := page.Fields()
	path := page.Path()

	switch {
	case matchAny(payWords, collectCandidates(call.Tool, argNames, button)...):
		return KindPay
	case matchAny(credWords, collectCandidates(call.Tool, argNames, fields, path)...):
		return KindCredential
	case matchAny(deleteWords, collectCandidates(call.Tool, button)...):
		return KindDelete
	case matchAny(sendWords, collectCandidates(call.Tool, button)...):
		return KindSend
	case matchAny(publishWords, collectCandidates(call.Tool, button)...):
		return KindPublish
	case matchAny(shareWords, collectCandidates(call.Tool, button)...):
		return KindShare
	case matchAny(settingWords, collectCandidates(call.Tool, button, path)...):
		return KindSetting
	case matchAny(execWords, call.Tool):
		return KindExec
	default:
		return KindChange
	}
}

func collectCandidates(items ...any) []string {
	var out []string
	for _, item := range items {
		switch v := item.(type) {
		case string:
			if v != "" {
				out = append(out, v)
			}
		case []string:
			for _, s := range v {
				if s != "" {
					out = append(out, s)
				}
			}
		}
	}
	return out
}
