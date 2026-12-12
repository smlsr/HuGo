package xai

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

type wireChatRequest struct {
	Model           string             `json:"model"`
	Messages        []wireMessage      `json:"messages"`
	Tools           []wireTool         `json:"tools,omitempty"`
	MaxTokens       int                `json:"max_tokens,omitempty"`
	ReasoningEffort string             `json:"reasoning_effort,omitempty"`
	ResponseFormat  json.RawMessage    `json:"response_format,omitempty"`
	Stream          bool               `json:"stream"`
	StreamOptions   *wireStreamOptions `json:"stream_options,omitempty"`
}

type wireStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireContentPart struct {
	Type     string        `json:"type"`
	Text     string        `json:"text,omitempty"`
	ImageURL *wireImageURL `json:"image_url,omitempty"`
}

type wireImageURL struct {
	URL string `json:"url"`
}

type wireTool struct {
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type wireToolCall struct {
	Index    *int                 `json:"index,omitempty"`
	ID       string               `json:"id,omitempty"`
	Type     string               `json:"type,omitempty"`
	Function wireToolCallFunction `json:"function"`
}

type wireToolCallFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type wireStreamChunk struct {
	ID      string             `json:"id"`
	Model   string             `json:"model,omitempty"`
	Choices []wireStreamChoice `json:"choices"`
	Usage   *wireUsage         `json:"usage,omitempty"`
	Error   *wireAPIErrorBody  `json:"error,omitempty"`
}

type wireStreamChoice struct {
	Index        int             `json:"index"`
	Delta        wireStreamDelta `json:"delta"`
	FinishReason *string         `json:"finish_reason"`
}

type wireStreamDelta struct {
	Role             string         `json:"role,omitempty"`
	Content          string         `json:"content,omitempty"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []wireToolCall `json:"tool_calls,omitempty"`
}

type wireChatResponse struct {
	ID      string               `json:"id"`
	Model   string               `json:"model,omitempty"`
	Choices []wireResponseChoice `json:"choices"`
	Usage   *wireUsage           `json:"usage,omitempty"`
	Error   *wireAPIErrorBody    `json:"error,omitempty"`
}

type wireResponseChoice struct {
	Index        int                 `json:"index"`
	Message      wireResponseMessage `json:"message"`
	FinishReason string              `json:"finish_reason"`
}

type wireResponseMessage struct {
	Role             string         `json:"role"`
	Content          string         `json:"content"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []wireToolCall `json:"tool_calls,omitempty"`
}

type wireUsage struct {
	PromptTokens            int                          `json:"prompt_tokens"`
	CompletionTokens        int                          `json:"completion_tokens"`
	TotalTokens             int                          `json:"total_tokens"`
	PromptTokensDetails     *wirePromptTokensDetails     `json:"prompt_tokens_details,omitempty"`
	CompletionTokensDetails *wireCompletionTokensDetails `json:"completion_tokens_details,omitempty"`
}

type wirePromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

type wireCompletionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

type wireErrorEnvelope struct {
	Error *wireAPIErrorBody `json:"error,omitempty"`
}

type wireAPIErrorBody struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

// UsageDetails captures both the standard ports.TokenUsage and xAI's reasoning
// token breakdown from completion_tokens_details.reasoning_tokens.
type UsageDetails struct {
	Usage           ports.TokenUsage
	ReasoningTokens int
}

// mapReasoningEffort gates reasoning_effort by model capability. Models that do
// not support reasoning_effort (such as grok-4) omit the field so xAI never
// rejects the request with HTTP 400. On grok-3-mini, "medium" normalizes to
// "high" per xAI's supported enum ("low" | "high").
func mapReasoningEffort(modelID, effort string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(effort))
	if trimmed == "" {
		return "", nil
	}
	if !SupportsReasoningEffort(modelID) {
		return "", nil
	}
	switch trimmed {
	case "low":
		return "low", nil
	case "medium", "high":
		return "high", nil
	default:
		return "", fmt.Errorf("xai: unsupported reasoning_effort %q (expected low, medium, or high)", effort)
	}
}

func mapResponseFormat(modelID string, metadata map[string]string) (json.RawMessage, error) {
	if len(metadata) == 0 {
		return nil, nil
	}
	spec, ok := LookupSpec(modelID)
	structuredOK := !ok || spec.StructuredOutputs
	rawFormat := strings.TrimSpace(metadata["response_format"])
	rawSchema := strings.TrimSpace(metadata["response_schema"])
	if rawFormat == "" && rawSchema == "" {
		return nil, nil
	}
	if !structuredOK {
		return nil, fmt.Errorf("xai: model %q does not support structured outputs", modelID)
	}

	if strings.HasPrefix(rawFormat, "{") {
		if !json.Valid([]byte(rawFormat)) {
			return nil, fmt.Errorf("xai: invalid JSON in metadata response_format")
		}
		return json.RawMessage(rawFormat), nil
	}

	if strings.EqualFold(rawFormat, "json_object") {
		return json.RawMessage(`{"type":"json_object"}`), nil
	}

	if strings.EqualFold(rawFormat, "json_schema") || rawSchema != "" {
		if rawSchema == "" {
			return nil, fmt.Errorf("xai: metadata response_schema is required when response_format is json_schema")
		}
		if !json.Valid([]byte(rawSchema)) {
			return nil, fmt.Errorf("xai: invalid JSON in metadata response_schema")
		}
		name := strings.TrimSpace(metadata["response_schema_name"])
		if name == "" {
			name = "response"
		}
		strict := true
		if s := strings.TrimSpace(metadata["response_schema_strict"]); s != "" {
			parsed, err := strconv.ParseBool(s)
			if err != nil {
				return nil, fmt.Errorf("xai: invalid response_schema_strict %q: %w", s, err)
			}
			strict = parsed
		}
		payload := struct {
			Type       string `json:"type"`
			JSONSchema struct {
				Name   string          `json:"name"`
				Strict bool            `json:"strict"`
				Schema json.RawMessage `json:"schema"`
			} `json:"json_schema"`
		}{
			Type: "json_schema",
		}
		payload.JSONSchema.Name = name
		payload.JSONSchema.Strict = strict
		payload.JSONSchema.Schema = json.RawMessage(rawSchema)
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("xai: marshal response_format: %w", err)
		}
		return json.RawMessage(b), nil
	}

	return nil, fmt.Errorf("xai: unsupported response_format %q", rawFormat)
}

func mapTurnRequest(req ports.TurnRequest, stream bool) (wireChatRequest, error) {
	modelID := NormalizeModelID(req.Model)
	if modelID == "" {
		return wireChatRequest{}, fmt.Errorf("xai: model is required")
	}

	effort, err := mapReasoningEffort(modelID, req.Effort)
	if err != nil {
		return wireChatRequest{}, err
	}

	respFmt, err := mapResponseFormat(modelID, req.Metadata)
	if err != nil {
		return wireChatRequest{}, err
	}

	msgs := make([]wireMessage, 0, len(req.Messages)+1)
	if sys := strings.TrimSpace(joinTextBlocks(req.System)); sys != "" {
		msgs = append(msgs, wireMessage{
			Role:    "system",
			Content: sys,
		})
	}

	for i, m := range req.Messages {
		mapped, err := mapMessage(m)
		if err != nil {
			return wireChatRequest{}, fmt.Errorf("xai: message[%d]: %w", i, err)
		}
		msgs = append(msgs, mapped...)
	}

	if len(msgs) == 0 {
		return wireChatRequest{}, fmt.Errorf("xai: at least one message is required")
	}

	tools, err := mapTools(req.Tools)
	if err != nil {
		return wireChatRequest{}, err
	}

	wireReq := wireChatRequest{
		Model:           modelID,
		Messages:        msgs,
		Tools:           tools,
		MaxTokens:       req.MaxOut,
		ReasoningEffort: effort,
		ResponseFormat:  respFmt,
		Stream:          stream,
	}
	if stream {
		wireReq.StreamOptions = &wireStreamOptions{IncludeUsage: true}
	}
	return wireReq, nil
}

func mapMessage(m ports.Message) ([]wireMessage, error) {
	role := ports.MessageRole(strings.ToLower(strings.TrimSpace(string(m.Role))))
	switch role {
	case ports.RoleSystem:
		return []wireMessage{{
			Role:    "system",
			Content: joinTextBlocks(m.Blocks),
		}}, nil

	case ports.RoleUser:
		return mapUserMessage(m.Blocks)

	case ports.RoleAssistant:
		return mapAssistantMessage(m.Blocks)

	case ports.RoleTool:
		return mapToolMessages(m.Blocks)

	default:
		return nil, fmt.Errorf("unsupported role %q", m.Role)
	}
}

func joinTextBlocks(blocks []ports.ContentBlock) string {
	var b strings.Builder
	for _, blk := range blocks {
		if blk.Kind == ports.BlockKindText {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

func mapUserMessage(blocks []ports.ContentBlock) ([]wireMessage, error) {
	var (
		out         []wireMessage
		hasImage    bool
		textOnly    strings.Builder
		parts       []wireContentPart
		toolResults []wireMessage
	)

	for _, blk := range blocks {
		switch blk.Kind {
		case ports.BlockKindText:
			textOnly.WriteString(blk.Text)
			parts = append(parts, wireContentPart{
				Type: "text",
				Text: blk.Text,
			})
		case ports.BlockKindImage:
			url, err := imageBlockToURL(blk)
			if err != nil {
				return nil, err
			}
			hasImage = true
			parts = append(parts, wireContentPart{
				Type:     "image_url",
				ImageURL: &wireImageURL{URL: url},
			})
		case ports.BlockKindToolResult:
			if blk.ToolOutput == nil || strings.TrimSpace(blk.ToolOutput.ToolCallID) == "" {
				return nil, fmt.Errorf("tool_result block missing tool_output.tool_call_id")
			}
			toolResults = append(toolResults, wireMessage{
				Role:       "tool",
				ToolCallID: blk.ToolOutput.ToolCallID,
				Content:    blk.ToolOutput.Content,
			})
		case ports.BlockKindThinking:
			// Thinking blocks belong to assistant history and are not echoed as user input.
		default:
			return nil, fmt.Errorf("unsupported user block kind %q", blk.Kind)
		}
	}

	out = append(out, toolResults...)
	if hasImage {
		out = append(out, wireMessage{
			Role:    "user",
			Content: parts,
		})
	} else if len(parts) > 0 || len(toolResults) == 0 {
		out = append(out, wireMessage{
			Role:    "user",
			Content: textOnly.String(),
		})
	}
	return out, nil
}

func mapAssistantMessage(blocks []ports.ContentBlock) ([]wireMessage, error) {
	var (
		text      strings.Builder
		toolCalls []wireToolCall
	)
	for _, blk := range blocks {
		switch blk.Kind {
		case ports.BlockKindText:
			text.WriteString(blk.Text)
		case ports.BlockKindThinking:
			// Reasoning traces are emitted to callers, not re-sent as prompt text.
		case ports.BlockKindToolCall:
			if blk.ToolCall == nil || strings.TrimSpace(blk.ToolCall.Name) == "" {
				return nil, fmt.Errorf("tool_call block missing tool_call.name")
			}
			args := strings.TrimSpace(string(blk.ToolCall.Arguments))
			if args == "" {
				args = "{}"
			}
			if !json.Valid([]byte(args)) {
				return nil, fmt.Errorf("tool_call %q has invalid JSON arguments", blk.ToolCall.Name)
			}
			toolCalls = append(toolCalls, wireToolCall{
				ID:   blk.ToolCall.ID,
				Type: "function",
				Function: wireToolCallFunction{
					Name:      blk.ToolCall.Name,
					Arguments: args,
				},
			})
		default:
			return nil, fmt.Errorf("unsupported assistant block kind %q", blk.Kind)
		}
	}

	wm := wireMessage{
		Role:      "assistant",
		ToolCalls: toolCalls,
	}
	if text.Len() > 0 || len(toolCalls) == 0 {
		wm.Content = text.String()
	}
	return []wireMessage{wm}, nil
}

func mapToolMessages(blocks []ports.ContentBlock) ([]wireMessage, error) {
	out := make([]wireMessage, 0, len(blocks))
	for _, blk := range blocks {
		if blk.Kind != ports.BlockKindToolResult {
			return nil, fmt.Errorf("tool role only accepts tool_result blocks, got %q", blk.Kind)
		}
		if blk.ToolOutput == nil || strings.TrimSpace(blk.ToolOutput.ToolCallID) == "" {
			return nil, fmt.Errorf("tool_result block missing tool_output.tool_call_id")
		}
		out = append(out, wireMessage{
			Role:       "tool",
			ToolCallID: blk.ToolOutput.ToolCallID,
			Content:    blk.ToolOutput.Content,
		})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("tool message has no tool_result blocks")
	}
	return out, nil
}

func imageBlockToURL(blk ports.ContentBlock) (string, error) {
	if len(blk.Data) > 0 {
		mt := strings.TrimSpace(blk.MediaType)
		if mt == "" {
			mt = "image/png"
		}
		return "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(blk.Data), nil
	}
	if u := strings.TrimSpace(blk.URL); u != "" {
		return u, nil
	}
	return "", fmt.Errorf("image block requires Data or URL")
}

func mapTools(specs []ports.ToolSpec) ([]wireTool, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	out := make([]wireTool, 0, len(specs))
	for i, t := range specs {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			return nil, fmt.Errorf("xai: tool[%d]: name is required", i)
		}
		params := t.InputSchema
		if len(strings.TrimSpace(string(params))) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		} else if !json.Valid(params) {
			return nil, fmt.Errorf("xai: tool %q: invalid input_schema JSON", name)
		}
		out = append(out, wireTool{
			Type: "function",
			Function: wireToolFunction{
				Name:        name,
				Description: t.Description,
				Parameters:  params,
			},
		})
	}
	return out, nil
}

// mapUsage converts xAI's wire usage payload into ports.TokenUsage plus the
// extracted reasoning token count.
//
// xAI bills reasoning tokens at the output token rate and reports
// completion_tokens_details.reasoning_tokens alongside completion_tokens.
// When total_tokens accounts for prompt + completion + reasoning (xAI's native
// separate-completion format) or is omitted, OutputTokens includes
// reasoning_tokens so billing and TotalTokens >= InputTokens + OutputTokens
// remain exact without double-counting when completion_tokens is already inclusive.
func mapUsage(u *wireUsage) UsageDetails {
	if u == nil {
		return UsageDetails{}
	}
	inTok := max(u.PromptTokens, 0)
	compTok := max(u.CompletionTokens, 0)
	totalTok := max(u.TotalTokens, 0)

	var cacheRead int
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		cacheRead = u.PromptTokensDetails.CachedTokens
	}

	var reasoningTok int
	if u.CompletionTokensDetails != nil && u.CompletionTokensDetails.ReasoningTokens > 0 {
		reasoningTok = u.CompletionTokensDetails.ReasoningTokens
	}

	outTok := compTok
	if reasoningTok > 0 && (totalTok == 0 || totalTok >= inTok+compTok+reasoningTok) {
		outTok = compTok + reasoningTok
	}
	if totalTok < inTok+outTok {
		totalTok = inTok + outTok
	}

	return UsageDetails{
		Usage: ports.TokenUsage{
			InputTokens:     inTok,
			OutputTokens:    outTok,
			CacheReadTokens: cacheRead,
			TotalTokens:     totalTok,
		},
		ReasoningTokens: reasoningTok,
	}
}

func mapStopReason(finish string, hasToolCalls bool) ports.StopReason {
	switch strings.ToLower(strings.TrimSpace(finish)) {
	case "tool_calls", "function_call":
		return ports.StopReasonToolUse
	case "stop":
		if hasToolCalls {
			return ports.StopReasonToolUse
		}
		return ports.StopReasonEndTurn
	case "length":
		return ports.StopReasonMaxTokens
	case "content_filter":
		return ports.StopReasonBlocked
	case "":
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

type toolCallBuilder struct {
	index   int
	id      string
	name    string
	args    strings.Builder
	started bool
	ended   bool
}

type streamAccumulator struct {
	model     string
	thinking  strings.Builder
	text      strings.Builder
	toolCalls map[int]*toolCallBuilder
	finishRaw string
	usage     UsageDetails
}

func newStreamAccumulator(model string) *streamAccumulator {
	return &streamAccumulator{
		model:     model,
		toolCalls: make(map[int]*toolCallBuilder),
	}
}

func (a *streamAccumulator) orderedToolCalls() []*toolCallBuilder {
	if len(a.toolCalls) == 0 {
		return nil
	}
	indices := make([]int, 0, len(a.toolCalls))
	for idx := range a.toolCalls {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	out := make([]*toolCallBuilder, 0, len(indices))
	for _, idx := range indices {
		out = append(out, a.toolCalls[idx])
	}
	return out
}

func (a *streamAccumulator) buildMessage() *ports.Message {
	blocks := make([]ports.ContentBlock, 0, 2+len(a.toolCalls))
	if a.thinking.Len() > 0 {
		blocks = append(blocks, ports.ContentBlock{
			Kind: ports.BlockKindThinking,
			Text: a.thinking.String(),
		})
	}
	if a.text.Len() > 0 {
		blocks = append(blocks, ports.ContentBlock{
			Kind: ports.BlockKindText,
			Text: a.text.String(),
		})
	}
	ordered := a.orderedToolCalls()
	for _, tc := range ordered {
		rawArgs := strings.TrimSpace(tc.args.String())
		if rawArgs == "" {
			rawArgs = "{}"
		}
		blocks = append(blocks, ports.ToolCallBlock(ports.ToolCall{
			ID:        tc.id,
			Name:      tc.name,
			Arguments: json.RawMessage(rawArgs),
		}))
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		StopReason: mapStopReason(a.finishRaw, len(ordered) > 0),
		Usage:      a.usage.Usage,
		Model:      a.model,
	}
}

func parseErrorMessage(body []byte) string {
	var env wireErrorEnvelope
	if err := json.Unmarshal(body, &env); err == nil && env.Error != nil && strings.TrimSpace(env.Error.Message) != "" {
		return strings.TrimSpace(env.Error.Message)
	}
	var direct wireAPIErrorBody
	if err := json.Unmarshal(body, &direct); err == nil && strings.TrimSpace(direct.Message) != "" {
		return strings.TrimSpace(direct.Message)
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 256 {
		s = s[:256] + "..."
	}
	return s
}

func scrubSensitive(s, apiKey string) string {
	if s == "" {
		return ""
	}
	out := s
	if apiKey != "" {
		out = strings.ReplaceAll(out, apiKey, "[REDACTED]")
	}
	return telemetry.ScrubString(out, true)
}

func parseRetryAfter(hdr http.Header, now time.Time) time.Duration {
	if hdr == nil {
		return 0
	}
	if ra := strings.TrimSpace(hdr.Get("Retry-After")); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil {
			if secs > 0 {
				return time.Duration(secs) * time.Second
			}
			return 0
		}
		if fsecs, err := strconv.ParseFloat(ra, 64); err == nil && !math.IsNaN(fsecs) && !math.IsInf(fsecs, 0) {
			if fsecs > 0 {
				return time.Duration(fsecs * float64(time.Second))
			}
			return 0
		}
		if t, err := http.ParseTime(ra); err == nil {
			if d := t.Sub(now); d > 0 {
				return d
			}
			return 0
		}
	}
	for _, key := range []string{"x-ratelimit-reset-requests", "x-ratelimit-reset-tokens"} {
		if raw := strings.TrimSpace(hdr.Get(key)); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				return d
			}
		}
	}
	return 0
}

func classifyHTTPError(status int, hdr http.Header, body []byte, apiKey string, now time.Time) error {
	msg := scrubSensitive(parseErrorMessage(body), apiKey)
	if msg == "" {
		msg = http.StatusText(status)
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("xai: HTTP %d: %s: %w", status, msg, engine.ErrAuth)
	case http.StatusPaymentRequired:
		return fmt.Errorf("xai: HTTP %d: %s: %w", status, msg, engine.ErrNoCredit)
	case http.StatusTooManyRequests:
		return &engine.RateLimitError{
			RetryAfter: parseRetryAfter(hdr, now),
			Message:    fmt.Sprintf("xai: HTTP 429: %s", msg),
		}
	default:
		return fmt.Errorf("xai: HTTP %d: %s", status, msg)
	}
}

func isAuthError(err error) bool {
	return errors.Is(err, engine.ErrAuth)
}
