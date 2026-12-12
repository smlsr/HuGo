package openaicompat

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatCompletionRequest struct {
	Model           string         `json:"model"`
	Messages        []wireMessage  `json:"messages"`
	Tools           []wireTool     `json:"tools,omitempty"`
	Stream          bool           `json:"stream"`
	StreamOptions   *streamOptions `json:"stream_options,omitempty"`
	MaxTokens       int            `json:"max_tokens,omitempty"`
	ReasoningEffort string         `json:"reasoning_effort,omitempty"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	Name       string         `json:"name,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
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
	ID       string               `json:"id"`
	Type     string               `json:"type"`
	Function wireToolCallFunction `json:"function"`
}

type wireToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type modelListResponse struct {
	Object string      `json:"object"`
	Data   []wireModel `json:"data"`
}

type wireModel struct {
	ID                  string                 `json:"id"`
	Name                string                 `json:"name,omitempty"`
	DisplayName         string                 `json:"display_name,omitempty"`
	ContextLength       int                    `json:"context_length,omitempty"`
	ContextWindow       int                    `json:"context_window,omitempty"`
	MaxModelLen         int                    `json:"max_model_len,omitempty"`
	ToolCalls           *bool                  `json:"tool_calls,omitempty"`
	SupportsTools       *bool                  `json:"supports_tools,omitempty"`
	Vision              *bool                  `json:"vision,omitempty"`
	Capabilities        *wireModelCapabilities `json:"capabilities,omitempty"`
	SupportedParameters []string               `json:"supported_parameters,omitempty"`
	TopProvider         *wireTopProvider       `json:"top_provider,omitempty"`
	Pricing             *wireModelPricing      `json:"pricing,omitempty"`
}

type wireModelCapabilities struct {
	Tools  *bool `json:"tools,omitempty"`
	Vision *bool `json:"vision,omitempty"`
}

type wireTopProvider struct {
	ContextLength int `json:"context_length,omitempty"`
}

type wireModelPricing struct {
	Prompt     string `json:"prompt,omitempty"`
	Completion string `json:"completion,omitempty"`
}

type chatCompletionChunk struct {
	ID      string        `json:"id"`
	Object  string        `json:"object"`
	Created int64         `json:"created"`
	Model   string        `json:"model"`
	Choices []chunkChoice `json:"choices"`
	Usage   *wireUsage    `json:"usage,omitempty"`
}

type chunkChoice struct {
	Index        int        `json:"index"`
	Delta        chunkDelta `json:"delta"`
	FinishReason *string    `json:"finish_reason"`
}

type chunkDelta struct {
	Role             string              `json:"role,omitempty"`
	Content          string              `json:"content,omitempty"`
	Reasoning        string              `json:"reasoning,omitempty"`
	ReasoningContent string              `json:"reasoning_content,omitempty"`
	ToolCalls        []wireToolCallDelta `json:"tool_calls,omitempty"`
}

type wireToolCallDelta struct {
	Index    int                `json:"index"`
	ID       string             `json:"id,omitempty"`
	Type     string             `json:"type,omitempty"`
	Function *wireFunctionDelta `json:"function,omitempty"`
}

type wireFunctionDelta struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type chatCompletionResponse struct {
	ID      string                 `json:"id"`
	Object  string                 `json:"object"`
	Created int64                  `json:"created"`
	Model   string                 `json:"model"`
	Choices []chatCompletionChoice `json:"choices"`
	Usage   *wireUsage             `json:"usage,omitempty"`
}

type chatCompletionChoice struct {
	Index        int                   `json:"index"`
	Message      chatCompletionMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

type chatCompletionMessage struct {
	Role             string         `json:"role"`
	Content          *string        `json:"content"`
	Reasoning        string         `json:"reasoning,omitempty"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []wireToolCall `json:"tool_calls,omitempty"`
}

type wireUsage struct {
	PromptTokens        int                      `json:"prompt_tokens"`
	CompletionTokens    int                      `json:"completion_tokens"`
	TotalTokens         int                      `json:"total_tokens"`
	PromptTokensDetails *wirePromptTokensDetails `json:"prompt_tokens_details,omitempty"`
}

type wirePromptTokensDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type wireErrorEnvelope struct {
	Error *wireErrorDetail `json:"error,omitempty"`
}

type wireErrorDetail struct {
	Message string `json:"message,omitempty"`
	Type    string `json:"type,omitempty"`
	Code    any    `json:"code,omitempty"`
}

func normalizeBaseURL(raw string) (modelsURL, chatURL string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("openaicompat: base_url is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("openaicompat: invalid base_url")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", "", fmt.Errorf("openaicompat: base_url scheme must be http or https")
	}
	if u.Host == "" {
		return "", "", fmt.Errorf("openaicompat: base_url host is required")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", fmt.Errorf("openaicompat: base_url must not contain query or fragment")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	base := u.String()
	if strings.HasSuffix(u.Path, "/v1") {
		return base + "/models", base + "/chat/completions", nil
	}
	return base + "/v1/models", base + "/v1/chat/completions", nil
}

func mapTurnRequest(req ports.TurnRequest) (chatCompletionRequest, error) {
	if strings.TrimSpace(req.Model) == "" {
		return chatCompletionRequest{}, fmt.Errorf("openaicompat: model is required")
	}

	msgs := make([]wireMessage, 0, len(req.Messages)+1)
	if len(req.System) > 0 {
		sysText := joinTextBlocks(req.System)
		if sysText != "" {
			msgs = append(msgs, wireMessage{
				Role:    "system",
				Content: sysText,
			})
		}
	}

	for _, m := range req.Messages {
		mapped, err := mapMessage(m)
		if err != nil {
			return chatCompletionRequest{}, err
		}
		msgs = append(msgs, mapped...)
	}

	var tools []wireTool
	if len(req.Tools) > 0 {
		tools = make([]wireTool, 0, len(req.Tools))
		for _, spec := range req.Tools {
			if strings.TrimSpace(spec.Name) == "" {
				return chatCompletionRequest{}, fmt.Errorf("openaicompat: tool spec name is required")
			}
			params := spec.InputSchema
			if len(strings.TrimSpace(string(params))) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			} else if !json.Valid(params) {
				return chatCompletionRequest{}, fmt.Errorf("openaicompat: tool %q has invalid input_schema JSON", spec.Name)
			}
			tools = append(tools, wireTool{
				Type: "function",
				Function: wireToolFunction{
					Name:        spec.Name,
					Description: spec.Description,
					Parameters:  params,
				},
			})
		}
	}

	out := chatCompletionRequest{
		Model:    req.Model,
		Messages: msgs,
		Tools:    tools,
		Stream:   true,
		StreamOptions: &streamOptions{
			IncludeUsage: true,
		},
	}
	if req.MaxOut > 0 {
		out.MaxTokens = req.MaxOut
	}
	if effort := strings.TrimSpace(req.Effort); effort != "" {
		out.ReasoningEffort = effort
	}
	return out, nil
}

func mapMessage(m ports.Message) ([]wireMessage, error) {
	switch m.Role {
	case ports.RoleSystem:
		return []wireMessage{{
			Role:    "system",
			Content: joinTextBlocks(m.Blocks),
		}}, nil

	case ports.RoleTool:
		return mapToolResultBlocks(m.Blocks)

	case ports.RoleUser:
		if hasOnlyToolResults(m.Blocks) {
			return mapToolResultBlocks(m.Blocks)
		}
		return mapUserMessage(m.Blocks)

	case ports.RoleAssistant:
		return mapAssistantMessage(m.Blocks)

	default:
		return nil, fmt.Errorf("openaicompat: unsupported message role %q", m.Role)
	}
}

func hasOnlyToolResults(blocks []ports.ContentBlock) bool {
	if len(blocks) == 0 {
		return false
	}
	for _, b := range blocks {
		if b.Kind != ports.BlockKindToolResult {
			return false
		}
	}
	return true
}

func mapToolResultBlocks(blocks []ports.ContentBlock) ([]wireMessage, error) {
	var out []wireMessage
	for _, b := range blocks {
		if b.Kind != ports.BlockKindToolResult || b.ToolOutput == nil {
			continue
		}
		if strings.TrimSpace(b.ToolOutput.ToolCallID) == "" {
			return nil, fmt.Errorf("openaicompat: tool_result block missing tool_call_id")
		}
		out = append(out, wireMessage{
			Role:       "tool",
			ToolCallID: b.ToolOutput.ToolCallID,
			Name:       b.ToolOutput.ToolName,
			Content:    b.ToolOutput.Content,
		})
	}
	return out, nil
}

func mapUserMessage(blocks []ports.ContentBlock) ([]wireMessage, error) {
	hasImage := false
	for _, b := range blocks {
		if b.Kind == ports.BlockKindImage {
			hasImage = true
			break
		}
	}
	if !hasImage {
		return []wireMessage{{
			Role:    "user",
			Content: joinTextBlocks(blocks),
		}}, nil
	}

	parts := make([]wireContentPart, 0, len(blocks))
	for _, b := range blocks {
		switch b.Kind {
		case ports.BlockKindText:
			if b.Text != "" {
				parts = append(parts, wireContentPart{
					Type: "text",
					Text: b.Text,
				})
			}
		case ports.BlockKindImage:
			imgURL, err := imageBlockToURL(b)
			if err != nil {
				return nil, err
			}
			parts = append(parts, wireContentPart{
				Type:     "image_url",
				ImageURL: &wireImageURL{URL: imgURL},
			})
		}
	}
	return []wireMessage{{
		Role:    "user",
		Content: parts,
	}}, nil
}

func imageBlockToURL(b ports.ContentBlock) (string, error) {
	if len(b.Data) > 0 {
		mediaType := strings.TrimSpace(b.MediaType)
		if mediaType == "" {
			mediaType = "image/png"
		}
		return "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(b.Data), nil
	}
	if u := strings.TrimSpace(b.URL); u != "" {
		return u, nil
	}
	return "", fmt.Errorf("openaicompat: image block must include data or url")
}

func mapAssistantMessage(blocks []ports.ContentBlock) ([]wireMessage, error) {
	text := joinTextBlocks(blocks)
	var toolCalls []wireToolCall
	for _, b := range blocks {
		if b.Kind != ports.BlockKindToolCall || b.ToolCall == nil {
			continue
		}
		args := strings.TrimSpace(string(b.ToolCall.Arguments))
		if args == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			return nil, fmt.Errorf("openaicompat: assistant tool call %q has invalid JSON arguments", b.ToolCall.Name)
		}
		toolCalls = append(toolCalls, wireToolCall{
			ID:   b.ToolCall.ID,
			Type: "function",
			Function: wireToolCallFunction{
				Name:      b.ToolCall.Name,
				Arguments: args,
			},
		})
	}

	var content any
	if text != "" || len(toolCalls) == 0 {
		content = text
	}
	return []wireMessage{{
		Role:      "assistant",
		Content:   content,
		ToolCalls: toolCalls,
	}}, nil
}

func joinTextBlocks(blocks []ports.ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Kind == ports.BlockKindText && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func mapModelInfo(m wireModel, defaultCaps ports.EngineCapabilities, defaultCtx int) ports.ModelInfo {
	displayName := strings.TrimSpace(m.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(m.Name)
	}

	ctxWin := m.ContextWindow
	if ctxWin <= 0 {
		ctxWin = m.ContextLength
	}
	if ctxWin <= 0 {
		ctxWin = m.MaxModelLen
	}
	if ctxWin <= 0 && m.TopProvider != nil {
		ctxWin = m.TopProvider.ContextLength
	}
	if ctxWin <= 0 {
		ctxWin = defaultCtx
	}

	toolCalls := defaultCaps.ToolCalls
	switch {
	case m.ToolCalls != nil:
		toolCalls = *m.ToolCalls
	case m.SupportsTools != nil:
		toolCalls = *m.SupportsTools
	case m.Capabilities != nil && m.Capabilities.Tools != nil:
		toolCalls = *m.Capabilities.Tools
	case len(m.SupportedParameters) > 0:
		toolCalls = slices.Contains(m.SupportedParameters, "tools")
	}

	vision := defaultCaps.Vision
	switch {
	case m.Vision != nil:
		vision = *m.Vision
	case m.Capabilities != nil && m.Capabilities.Vision != nil:
		vision = *m.Capabilities.Vision
	}

	var inPerMTok, outPerMTok float64
	if m.Pricing != nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(m.Pricing.Prompt), 64); err == nil && v > 0 {
			inPerMTok = v * 1_000_000
		}
		if v, err := strconv.ParseFloat(strings.TrimSpace(m.Pricing.Completion), 64); err == nil && v > 0 {
			outPerMTok = v * 1_000_000
		}
	}

	return ports.ModelInfo{
		ID:            strings.TrimSpace(m.ID),
		DisplayName:   displayName,
		Vision:        vision,
		ToolCalls:     toolCalls,
		ContextWindow: ctxWin,
		InputPerMTok:  inPerMTok,
		OutputPerMTok: outPerMTok,
	}
}

func mapFinishReason(reason string, hasToolCalls bool) ports.StopReason {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "tool_calls", "function_call":
		return ports.StopReasonToolUse
	case "stop":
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

func mapUsage(u *wireUsage) ports.TokenUsage {
	if u == nil {
		return ports.TokenUsage{}
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	var cacheRead int
	if u.PromptTokensDetails != nil {
		cacheRead = u.PromptTokensDetails.CachedTokens
	}
	return ports.TokenUsage{
		InputTokens:     u.PromptTokens,
		OutputTokens:    u.CompletionTokens,
		CacheReadTokens: cacheRead,
		TotalTokens:     total,
	}
}

func parseRetryAfter(h http.Header) time.Duration {
	if h == nil {
		return 0
	}
	raw := strings.TrimSpace(h.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(raw); err == nil {
		d := time.Until(t)
		if d > 0 {
			return d
		}
	}
	return 0
}

func extractErrorMessage(body []byte, secret string) string {
	var env wireErrorEnvelope
	msg := ""
	if err := json.Unmarshal(body, &env); err == nil && env.Error != nil && strings.TrimSpace(env.Error.Message) != "" {
		msg = strings.TrimSpace(env.Error.Message)
	} else {
		msg = strings.TrimSpace(string(body))
	}
	return scrubSensitive(msg, secret)
}

func scrubSensitive(s, secret string) string {
	if s == "" {
		return ""
	}
	out := s
	if secret != "" {
		out = strings.ReplaceAll(out, secret, telemetry.RedactedPlaceholder)
	}
	return telemetry.ScrubString(out, true)
}

func isNoToolSupportError(status int, body []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnprocessableEntity && status != http.StatusNotImplemented {
		return false
	}
	low := strings.ToLower(string(body))
	if env := (wireErrorEnvelope{}); json.Unmarshal(body, &env) == nil && env.Error != nil {
		if code, ok := env.Error.Code.(string); ok {
			c := strings.ToLower(strings.TrimSpace(code))
			if c == "unsupported_tools" || c == "tools_not_supported" || c == "tool_use_not_supported" {
				return true
			}
		}
		if env.Error.Message != "" {
			low = strings.ToLower(env.Error.Message)
		}
	}
	patterns := []string{
		"does not support tools",
		"do not support tools",
		"tools are not supported",
		"tools is not supported",
		"tool calling is not supported",
		"tool calls are not supported",
		"tool_use is not supported",
		"function calling is not supported",
		"unsupported parameter: 'tools'",
		"unsupported parameter: \"tools\"",
		"auto tool choice requires",
	}
	for _, p := range patterns {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}
