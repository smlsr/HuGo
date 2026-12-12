// Package acp implements ports.Driver for subscription-backed agent CLIs
// speaking the Agent Client Protocol (ACP, JSON-RPC 2.0 over stdio), behind a
// per-provider configuration flag (`engine.acp.<provider>.enabled`) and
// Linux bubblewrap process isolation.
package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

// JSON-RPC 2.0 wire envelopes for ACP over newline-delimited stdio.
type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (m rpcMessage) numericID() (int64, bool) {
	trimmed := strings.TrimSpace(string(m.ID))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal([]byte(trimmed), &id); err == nil {
		return id, true
	}
	var s string
	if err := json.Unmarshal([]byte(trimmed), &s); err == nil {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

// ACP handshake and session payload wire types.
type initializeParams struct {
	ProtocolVersion    int                `json:"protocolVersion"`
	ClientCapabilities clientCapabilities `json:"clientCapabilities"`
	ClientInfo         clientInfo         `json:"clientInfo"`
}

type clientCapabilities struct {
	FS       fsCapabilities `json:"fs"`
	Terminal bool           `json:"terminal"`
}

type fsCapabilities struct {
	ReadTextFile  bool `json:"readTextFile"`
	WriteTextFile bool `json:"writeTextFile"`
}

type clientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type sessionNewParams struct {
	CWD        string         `json:"cwd,omitempty"`
	Model      string         `json:"model,omitempty"`
	MCPServers []acpMCPServer `json:"mcpServers,omitempty"`
}

type acpMCPServer struct {
	Name    string          `json:"name"`
	Type    string          `json:"type"`
	URL     string          `json:"url"`
	Headers []acpHTTPHeader `json:"headers,omitempty"`
}

type acpHTTPHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type sessionNewResult struct {
	SessionID string `json:"sessionId"`
}

type sessionCancelParams struct {
	SessionID string `json:"sessionId"`
}

type sessionPromptParams struct {
	SessionID       string             `json:"sessionId"`
	Model           string             `json:"model,omitempty"`
	Effort          string             `json:"effort,omitempty"`
	MaxOutputTokens int                `json:"maxOutputTokens,omitempty"`
	System          []acpContentBlock  `json:"system,omitempty"`
	Messages        []acpPromptMessage `json:"messages,omitempty"`
	Prompt          []acpContentBlock  `json:"prompt,omitempty"`
	Metadata        map[string]string  `json:"metadata,omitempty"`
}

type acpPromptMessage struct {
	Role    string            `json:"role"`
	Content []acpContentBlock `json:"content,omitempty"`
}

type acpBlockAnnotations struct {
	Untrusted bool   `json:"untrusted,omitempty"`
	Source    string `json:"source,omitempty"`
}

type acpContentBlock struct {
	Type        string               `json:"type"`
	Text        string               `json:"text,omitempty"`
	MIMEType    string               `json:"mimeType,omitempty"`
	Data        string               `json:"data,omitempty"`
	URI         string               `json:"uri,omitempty"`
	ToolCallID  string               `json:"toolCallId,omitempty"`
	Name        string               `json:"name,omitempty"`
	Arguments   json.RawMessage      `json:"arguments,omitempty"`
	Content     string               `json:"content,omitempty"`
	IsError     bool                 `json:"isError,omitempty"`
	Annotations *acpBlockAnnotations `json:"annotations,omitempty"`
}

type sessionUpdateParams struct {
	SessionID string    `json:"sessionId,omitempty"`
	Update    acpUpdate `json:"update"`
}

type acpUpdate struct {
	SessionUpdate  string           `json:"sessionUpdate"`
	Content        *acpContentBlock `json:"content,omitempty"`
	Text           string           `json:"text,omitempty"`
	ToolCallID     string           `json:"toolCallId,omitempty"`
	Name           string           `json:"name,omitempty"`
	Title          string           `json:"title,omitempty"`
	Status         string           `json:"status,omitempty"`
	ArgumentsDelta string           `json:"argumentsDelta,omitempty"`
	RawInput       json.RawMessage  `json:"rawInput,omitempty"`
	Arguments      json.RawMessage  `json:"arguments,omitempty"`
	Usage          *acpUsage        `json:"usage,omitempty"`
}

type acpUsage struct {
	InputTokens       int `json:"inputTokens,omitempty"`
	OutputTokens      int `json:"outputTokens,omitempty"`
	CacheReadTokens   int `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens  int `json:"cacheWriteTokens,omitempty"`
	TotalTokens       int `json:"totalTokens,omitempty"`
	InputTokensSnake  int `json:"input_tokens,omitempty"`
	OutputTokensSnake int `json:"output_tokens,omitempty"`
	CacheReadSnake    int `json:"cache_read_tokens,omitempty"`
	CacheWriteSnake   int `json:"cache_write_tokens,omitempty"`
	TotalTokensSnake  int `json:"total_tokens,omitempty"`
}

func (u *acpUsage) toPorts() (ports.TokenUsage, bool) {
	if u == nil {
		return ports.TokenUsage{}, false
	}
	in := firstNonZero(u.InputTokens, u.InputTokensSnake)
	out := firstNonZero(u.OutputTokens, u.OutputTokensSnake)
	cr := firstNonZero(u.CacheReadTokens, u.CacheReadSnake)
	cw := firstNonZero(u.CacheWriteTokens, u.CacheWriteSnake)
	tot := firstNonZero(u.TotalTokens, u.TotalTokensSnake)
	if in == 0 && out == 0 && cr == 0 && cw == 0 && tot == 0 {
		return ports.TokenUsage{}, false
	}
	if tot < in+out {
		tot = in + out
	}
	return ports.TokenUsage{
		InputTokens:      in,
		OutputTokens:     out,
		CacheReadTokens:  cr,
		CacheWriteTokens: cw,
		TotalTokens:      tot,
	}, true
}

func firstNonZero(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

type sessionPromptResult struct {
	StopReason string    `json:"stopReason,omitempty"`
	Model      string    `json:"model,omitempty"`
	Usage      *acpUsage `json:"usage,omitempty"`
}

var allowedMetadataKeys = map[string]struct{}{
	"account_id":      {},
	"bot_id":          {},
	"run_id":          {},
	"conversation_id": {},
	"script":          {},
}

// mapTurnRequest translates a HUGO ports.TurnRequest into ACP session/prompt parameters.
func mapTurnRequest(sessionID, modelID string, req ports.TurnRequest) (sessionPromptParams, error) {
	params := sessionPromptParams{
		SessionID:       sessionID,
		Model:           modelID,
		Effort:          strings.TrimSpace(req.Effort),
		MaxOutputTokens: req.MaxOut,
	}

	if len(req.System) > 0 {
		params.System = make([]acpContentBlock, 0, len(req.System))
		for _, b := range req.System {
			mapped, err := mapContentBlock(b)
			if err != nil {
				return sessionPromptParams{}, err
			}
			params.System = append(params.System, mapped)
		}
	}

	if len(req.Messages) > 0 {
		params.Messages = make([]acpPromptMessage, 0, len(req.Messages))
		for _, m := range req.Messages {
			pm := acpPromptMessage{
				Role:    string(m.Role),
				Content: make([]acpContentBlock, 0, len(m.Blocks)),
			}
			for _, b := range m.Blocks {
				mapped, err := mapContentBlock(b)
				if err != nil {
					return sessionPromptParams{}, err
				}
				pm.Content = append(pm.Content, mapped)
			}
			params.Messages = append(params.Messages, pm)
		}
		// Populate top-level ACP prompt blocks from the latest message for agents
		// that consume session/prompt.params.prompt directly.
		last := params.Messages[len(params.Messages)-1]
		if len(last.Content) > 0 {
			params.Prompt = append([]acpContentBlock(nil), last.Content...)
		}
	}

	if len(req.Metadata) > 0 {
		filtered := make(map[string]string)
		for k, v := range req.Metadata {
			if _, ok := allowedMetadataKeys[k]; ok && v != "" {
				filtered[k] = v
			}
		}
		if len(filtered) > 0 {
			params.Metadata = filtered
		}
	}

	return params, nil
}

func mapContentBlock(b ports.ContentBlock) (acpContentBlock, error) {
	var ann *acpBlockAnnotations
	if b.Untrusted || b.Source != "" {
		ann = &acpBlockAnnotations{
			Untrusted: b.Untrusted,
			Source:    b.Source,
		}
	}

	switch b.Kind {
	case ports.BlockKindText:
		return acpContentBlock{
			Type:        "text",
			Text:        b.Text,
			Annotations: ann,
		}, nil

	case ports.BlockKindThinking:
		return acpContentBlock{
			Type:        "thinking",
			Text:        b.Text,
			Annotations: ann,
		}, nil

	case ports.BlockKindImage:
		mime := strings.TrimSpace(b.MediaType)
		if mime == "" {
			mime = "application/octet-stream"
		}
		out := acpContentBlock{
			Type:        "image",
			MIMEType:    mime,
			URI:         strings.TrimSpace(b.URL),
			Annotations: ann,
		}
		if len(b.Data) > 0 {
			out.Data = base64.StdEncoding.EncodeToString(b.Data)
		}
		if out.Data == "" && out.URI == "" {
			return acpContentBlock{}, errors.New("acp: image content block missing both data and url")
		}
		return out, nil

	case ports.BlockKindToolCall:
		if b.ToolCall == nil {
			return acpContentBlock{}, errors.New("acp: tool_call content block has nil tool_call")
		}
		args, err := normalizeJSONObject(b.ToolCall.Arguments)
		if err != nil {
			return acpContentBlock{}, fmt.Errorf("acp: tool_call %q arguments: %w", b.ToolCall.Name, err)
		}
		return acpContentBlock{
			Type:        "tool_call",
			ToolCallID:  b.ToolCall.ID,
			Name:        b.ToolCall.Name,
			Arguments:   args,
			Annotations: ann,
		}, nil

	case ports.BlockKindToolResult:
		if b.ToolOutput == nil {
			return acpContentBlock{}, errors.New("acp: tool_result content block has nil tool_output")
		}
		return acpContentBlock{
			Type:        "tool_result",
			ToolCallID:  b.ToolOutput.ToolCallID,
			Name:        b.ToolOutput.ToolName,
			Content:     b.ToolOutput.Content,
			IsError:     b.ToolOutput.IsError,
			Annotations: ann,
		}, nil

	default:
		return acpContentBlock{}, fmt.Errorf("acp: unsupported content block kind %q", b.Kind)
	}
}

func normalizeJSONObject(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage(`{}`), nil
	}
	if trimmed[0] == '"' {
		var inner string
		if err := json.Unmarshal([]byte(trimmed), &inner); err != nil {
			return nil, err
		}
		inner = strings.TrimSpace(inner)
		if inner == "" {
			return json.RawMessage(`{}`), nil
		}
		if !json.Valid([]byte(inner)) {
			return nil, errors.New("invalid JSON string arguments")
		}
		return json.RawMessage(inner), nil
	}
	if !json.Valid([]byte(trimmed)) {
		return nil, errors.New("invalid JSON arguments")
	}
	return json.RawMessage(trimmed), nil
}

type streamedToolState struct {
	index   int
	id      string
	name    string
	args    strings.Builder
	started bool
	ended   bool
}

// turnAssembler folds streamed ACP session/update notifications and captured
// MCP tool calls into conformance-strict ports.Delta values and a final Message.
type turnAssembler struct {
	model     string
	thinking  strings.Builder
	text      strings.Builder
	toolOrder []string
	tools     map[string]*streamedToolState
	usage     ports.TokenUsage
	hasUsage  bool
}

func newTurnAssembler(modelID string) *turnAssembler {
	return &turnAssembler{
		model: modelID,
		tools: make(map[string]*streamedToolState),
	}
}

func (a *turnAssembler) applyUpdate(upd acpUpdate) ([]ports.Delta, error) {
	switch strings.ToLower(strings.TrimSpace(upd.SessionUpdate)) {
	case "agent_message_chunk":
		chunk := upd.Text
		if chunk == "" && upd.Content != nil {
			chunk = upd.Content.Text
		}
		if chunk == "" {
			return nil, nil
		}
		a.text.WriteString(chunk)
		return []ports.Delta{{
			Kind: ports.DeltaText,
			Text: chunk,
		}}, nil

	case "agent_thought_chunk":
		chunk := upd.Text
		if chunk == "" && upd.Content != nil {
			chunk = upd.Content.Text
		}
		if chunk == "" {
			return nil, nil
		}
		a.thinking.WriteString(chunk)
		return []ports.Delta{{
			Kind: ports.DeltaThinking,
			Text: chunk,
		}}, nil

	case "tool_call", "tool_call_update":
		return a.applyToolUpdate(upd)

	case "usage_update":
		if u, ok := upd.Usage.toPorts(); ok {
			a.usage = u
			a.hasUsage = true
			uCopy := u
			return []ports.Delta{{
				Kind:  ports.DeltaUsage,
				Usage: &uCopy,
			}}, nil
		}
		return nil, nil

	default:
		return nil, nil
	}
}

func (a *turnAssembler) applyToolUpdate(upd acpUpdate) ([]ports.Delta, error) {
	id := strings.TrimSpace(upd.ToolCallID)
	if id == "" {
		id = fmt.Sprintf("acp_call_%d", len(a.toolOrder)+1)
	}
	name := strings.TrimSpace(upd.Name)
	if name == "" {
		name = strings.TrimSpace(upd.Title)
	}

	var deltas []ports.Delta
	st, exists := a.tools[id]
	if !exists {
		if name == "" {
			return nil, fmt.Errorf("acp: tool_call %q missing tool name", id)
		}
		st = &streamedToolState{
			index:   len(a.toolOrder),
			id:      id,
			name:    name,
			started: true,
		}
		a.tools[id] = st
		a.toolOrder = append(a.toolOrder, id)
		deltas = append(deltas, ports.Delta{
			Kind:       ports.DeltaToolCallStart,
			Index:      st.index,
			ToolCallID: st.id,
			ToolName:   st.name,
		})
	} else if st.name == "" && name != "" {
		st.name = name
	}

	if !st.ended {
		if upd.ArgumentsDelta != "" {
			st.args.WriteString(upd.ArgumentsDelta)
			deltas = append(deltas, ports.Delta{
				Kind:           ports.DeltaToolCallArgs,
				Index:          st.index,
				ToolCallID:     st.id,
				ToolName:       st.name,
				ArgumentsDelta: upd.ArgumentsDelta,
			})
		} else {
			raw := upd.RawInput
			if len(strings.TrimSpace(string(raw))) == 0 {
				raw = upd.Arguments
			}
			// Emit complete rawInput/arguments only when incremental chunks were not
			// already streamed for this call, preventing duplicate JSON concatenation.
			if len(strings.TrimSpace(string(raw))) > 0 && st.args.Len() == 0 {
				norm, err := normalizeJSONObject(raw)
				if err != nil {
					return nil, fmt.Errorf("acp: tool_call %q arguments: %w", st.name, err)
				}
				st.args.Write(norm)
				deltas = append(deltas, ports.Delta{
					Kind:           ports.DeltaToolCallArgs,
					Index:          st.index,
					ToolCallID:     st.id,
					ToolName:       st.name,
					ArgumentsDelta: string(norm),
				})
			}
		}

		if isTerminalToolStatus(upd.Status) {
			if st.args.Len() == 0 {
				st.args.WriteString("{}")
				deltas = append(deltas, ports.Delta{
					Kind:           ports.DeltaToolCallArgs,
					Index:          st.index,
					ToolCallID:     st.id,
					ToolName:       st.name,
					ArgumentsDelta: "{}",
				})
			}
			st.ended = true
			deltas = append(deltas, ports.Delta{
				Kind:       ports.DeltaToolCallEnd,
				Index:      st.index,
				ToolCallID: st.id,
				ToolName:   st.name,
			})
		}
	}

	return deltas, nil
}

// applyMCPToolCall records a tool call captured by the per-turn loopback MCP
// server, deduplicating against any tool call already streamed via session/update.
func (a *turnAssembler) applyMCPToolCall(ev mcpToolCallEvent) ([]ports.Delta, error) {
	id := strings.TrimSpace(ev.ID)
	name := strings.TrimSpace(ev.Name)
	if name == "" {
		return nil, errors.New("acp: mcp tool call missing name")
	}
	if id == "" {
		id = fmt.Sprintf("mcp_call_%d", len(a.toolOrder)+1)
	}
	if _, exists := a.tools[id]; exists {
		return nil, nil
	}

	normArgs, err := normalizeJSONObject(ev.Arguments)
	if err != nil {
		return nil, fmt.Errorf("acp: mcp tool call %q arguments: %w", name, err)
	}

	st := &streamedToolState{
		index:   len(a.toolOrder),
		id:      id,
		name:    name,
		started: true,
		ended:   true,
	}
	st.args.Write(normArgs)
	a.tools[id] = st
	a.toolOrder = append(a.toolOrder, id)

	return []ports.Delta{
		{
			Kind:       ports.DeltaToolCallStart,
			Index:      st.index,
			ToolCallID: st.id,
			ToolName:   st.name,
		},
		{
			Kind:           ports.DeltaToolCallArgs,
			Index:          st.index,
			ToolCallID:     st.id,
			ToolName:       st.name,
			ArgumentsDelta: string(normArgs),
		},
		{
			Kind:       ports.DeltaToolCallEnd,
			Index:      st.index,
			ToolCallID: st.id,
			ToolName:   st.name,
		},
	}, nil
}

func isTerminalToolStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed", "complete", "done", "deferred", "failed", "error":
		return true
	default:
		return false
	}
}

func (a *turnAssembler) finalize(res sessionPromptResult) ([]ports.Delta, *ports.Message, error) {
	if strings.EqualFold(strings.TrimSpace(res.StopReason), "cancelled") ||
		strings.EqualFold(strings.TrimSpace(res.StopReason), "canceled") {
		return nil, nil, context.Canceled
	}

	var trailing []ports.Delta

	// Ensure every started tool call has valid JSON args and a closing DeltaToolCallEnd.
	for _, id := range a.toolOrder {
		st := a.tools[id]
		if !st.ended {
			if st.args.Len() == 0 {
				st.args.WriteString("{}")
				trailing = append(trailing, ports.Delta{
					Kind:           ports.DeltaToolCallArgs,
					Index:          st.index,
					ToolCallID:     st.id,
					ToolName:       st.name,
					ArgumentsDelta: "{}",
				})
			}
			st.ended = true
			trailing = append(trailing, ports.Delta{
				Kind:       ports.DeltaToolCallEnd,
				Index:      st.index,
				ToolCallID: st.id,
				ToolName:   st.name,
			})
		}
	}

	var blocks []ports.ContentBlock
	if a.thinking.Len() > 0 {
		blocks = append(blocks, ports.ContentBlock{
			Kind: ports.BlockKindThinking,
			Text: a.thinking.String(),
		})
	}
	if a.text.Len() > 0 {
		blocks = append(blocks, ports.TextBlock(a.text.String()))
	}
	for _, id := range a.toolOrder {
		st := a.tools[id]
		normArgs, err := normalizeJSONObject(json.RawMessage(st.args.String()))
		if err != nil {
			return nil, nil, fmt.Errorf("acp: finalized tool call %q arguments: %w", st.name, err)
		}
		blocks = append(blocks, ports.ToolCallBlock(ports.ToolCall{
			ID:        st.id,
			Name:      st.name,
			Arguments: normArgs,
		}))
	}

	if u, ok := res.Usage.toPorts(); ok {
		a.usage = u
		a.hasUsage = true
	}
	if a.hasUsage {
		if a.usage.TotalTokens < a.usage.InputTokens+a.usage.OutputTokens {
			a.usage.TotalTokens = a.usage.InputTokens + a.usage.OutputTokens
		}
		uCopy := a.usage
		trailing = append(trailing, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &uCopy,
		})
	}

	stopReason := mapStopReason(res.StopReason, len(a.toolOrder) > 0)
	modelID := strings.TrimSpace(res.Model)
	if modelID == "" {
		modelID = a.model
	}

	msg := &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		Usage:      a.usage,
		StopReason: stopReason,
		Model:      modelID,
	}
	return trailing, msg, nil
}

func mapStopReason(raw string, hasToolCalls bool) ports.StopReason {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "tool_use", "tool_calls":
		return ports.StopReasonToolUse
	case "max_tokens", "length":
		return ports.StopReasonMaxTokens
	case "refusal", "blocked", "safety":
		return ports.StopReasonBlocked
	case "stop_sequence":
		return ports.StopReasonStopSequence
	case "end_turn", "stop", "":
		if hasToolCalls {
			return ports.StopReasonToolUse
		}
		return ports.StopReasonEndTurn
	default:
		if hasToolCalls {
			return ports.StopReasonToolUse
		}
		return ports.StopReasonEndTurn
	}
}

type rateLimitData struct {
	RetryAfterMS      int `json:"retryAfterMs,omitempty"`
	RetryAfterMSSnake int `json:"retry_after_ms,omitempty"`
	RetryAfterSec     int `json:"retryAfterSeconds,omitempty"`
	RetryAfterSecSnk  int `json:"retry_after_seconds,omitempty"`
}

// mapRPCError translates an ACP JSON-RPC error object into HUGO's shared engine
// sentinel errors without leaking credentials or PII.
func mapRPCError(e *rpcError) error {
	if e == nil {
		return nil
	}
	lower := strings.ToLower(e.Message)

	switch {
	case e.Code == -32001 || e.Code == 401 || e.Code == 403 ||
		strings.Contains(lower, "unauthenticated") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "not signed in") ||
		strings.Contains(lower, "invalid api key") ||
		strings.Contains(lower, "authentication"):
		return engine.ErrAuth

	case e.Code == -32029 || e.Code == 429 ||
		strings.Contains(lower, "rate limit") ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "too many requests"):
		var d rateLimitData
		if len(e.Data) > 0 {
			_ = json.Unmarshal(e.Data, &d)
		}
		var retry time.Duration
		if ms := firstNonZero(d.RetryAfterMS, d.RetryAfterMSSnake); ms > 0 {
			retry = time.Duration(ms) * time.Millisecond
		} else if sec := firstNonZero(d.RetryAfterSec, d.RetryAfterSecSnk); sec > 0 {
			retry = time.Duration(sec) * time.Second
		}
		return &engine.RateLimitError{
			RetryAfter: retry,
			Message:    telemetry.ScrubString(e.Message, false),
		}

	case e.Code == -32003 || strings.Contains(lower, "disabled"):
		return engine.ErrDisabled

	case e.Code == -32800 || strings.Contains(lower, "cancelled") || strings.Contains(lower, "canceled"):
		return context.Canceled

	default:
		return fmt.Errorf("acp: rpc error %d: %s", e.Code, telemetry.ScrubString(e.Message, false))
	}
}
