package hugoinference

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

type wireStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireChatCompletionRequest struct {
	Model           string             `json:"model"`
	Messages        []wireMessage      `json:"messages"`
	Tools           []wireTool         `json:"tools,omitempty"`
	MaxTokens       int                `json:"max_tokens,omitempty"`
	ReasoningEffort string             `json:"reasoning_effort,omitempty"`
	Stream          bool               `json:"stream"`
	StreamOptions   *wireStreamOptions `json:"stream_options,omitempty"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content,omitempty"`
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
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function wireFunctionCall `json:"function"`
}

type wireFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type wireChatCompletionChunk struct {
	ID      string                `json:"id"`
	Object  string                `json:"object"`
	Created int64                 `json:"created"`
	Model   string                `json:"model"`
	Choices []wireChatChunkChoice `json:"choices"`
	Usage   *wireUsage            `json:"usage,omitempty"`
}

type wireChatChunkChoice struct {
	Index        int            `json:"index"`
	Delta        wireChunkDelta `json:"delta"`
	FinishReason *string        `json:"finish_reason"`
}

type wireChunkDelta struct {
	Role             string              `json:"role,omitempty"`
	Content          string              `json:"content,omitempty"`
	ReasoningContent string              `json:"reasoning_content,omitempty"`
	Reasoning        string              `json:"reasoning,omitempty"`
	ToolCalls        []wireToolCallDelta `json:"tool_calls,omitempty"`
}

type wireToolCallDelta struct {
	Index    int                    `json:"index"`
	ID       string                 `json:"id,omitempty"`
	Type     string                 `json:"type,omitempty"`
	Function *wireFunctionCallDelta `json:"function,omitempty"`
}

type wireFunctionCallDelta struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type wireChatCompletionResponse struct {
	ID      string                   `json:"id"`
	Object  string                   `json:"object"`
	Created int64                    `json:"created"`
	Model   string                   `json:"model"`
	Choices []wireChatResponseChoice `json:"choices"`
	Usage   *wireUsage               `json:"usage,omitempty"`
}

type wireChatResponseChoice struct {
	Index        int                     `json:"index"`
	Message      wireChatResponseMessage `json:"message"`
	FinishReason string                  `json:"finish_reason"`
}

type wireChatResponseMessage struct {
	Role             string         `json:"role"`
	Content          *string        `json:"content"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []wireToolCall `json:"tool_calls,omitempty"`
}

type wireUsage struct {
	PromptTokens        int                     `json:"prompt_tokens"`
	CompletionTokens    int                     `json:"completion_tokens"`
	TotalTokens         int                     `json:"total_tokens"`
	PromptTokensDetails *wirePromptTokenDetails `json:"prompt_tokens_details,omitempty"`
}

type wirePromptTokenDetails struct {
	CachedTokens int `json:"cached_tokens,omitempty"`
}

type wireModelEntry struct {
	ID            string  `json:"id"`
	DisplayName   string  `json:"display_name,omitempty"`
	Vision        *bool   `json:"vision,omitempty"`
	ToolCalls     *bool   `json:"tool_calls,omitempty"`
	ContextWindow int     `json:"context_window,omitempty"`
	InputPerMTok  float64 `json:"input_per_mtok,omitempty"`
	OutputPerMTok float64 `json:"output_per_mtok,omitempty"`
}

type wireModelsEnvelope struct {
	Items      []wireModelEntry `json:"items"`
	Data       []wireModelEntry `json:"data"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

type wireErrorEnvelope struct {
	// RFC 9457 Problem JSON fields (hugo-cloud httpx.Problem).
	Code   string `json:"code,omitempty"`
	Title  string `json:"title,omitempty"`
	Detail string `json:"detail,omitempty"`
	// OpenAI-compatible error object.
	Error *struct {
		Code    string `json:"code,omitempty"`
		Type    string `json:"type,omitempty"`
		Message string `json:"message,omitempty"`
	} `json:"error,omitempty"`
}

func buildChatCompletionRequest(req ports.TurnRequest) (*wireChatCompletionRequest, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return nil, fmt.Errorf("hugoinference: model is required")
	}

	messages := make([]wireMessage, 0, len(req.Messages)+1)

	if sysText := joinTextBlocks(req.System); sysText != "" {
		messages = append(messages, wireMessage{
			Role:    "system",
			Content: sysText,
		})
	}

	for _, msg := range req.Messages {
		mapped, err := mapPortMessage(msg)
		if err != nil {
			return nil, err
		}
		messages = append(messages, mapped...)
	}

	var tools []wireTool
	if len(req.Tools) > 0 {
		tools = make([]wireTool, 0, len(req.Tools))
		for _, ts := range req.Tools {
			params := ts.InputSchema
			if len(bytes.TrimSpace(params)) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, wireTool{
				Type: "function",
				Function: wireToolFunction{
					Name:        ts.Name,
					Description: ts.Description,
					Parameters:  params,
				},
			})
		}
	}

	out := &wireChatCompletionRequest{
		Model:           model,
		Messages:        messages,
		Tools:           tools,
		MaxTokens:       req.MaxOut,
		ReasoningEffort: strings.TrimSpace(req.Effort),
		Stream:          true,
		StreamOptions:   &wireStreamOptions{IncludeUsage: true},
	}
	return out, nil
}

func mapPortMessage(msg ports.Message) ([]wireMessage, error) {
	switch msg.Role {
	case ports.RoleSystem:
		text := joinTextBlocks(msg.Blocks)
		if text == "" {
			return nil, nil
		}
		return []wireMessage{{Role: "system", Content: text}}, nil

	case ports.RoleTool:
		var out []wireMessage
		for _, b := range msg.Blocks {
			if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil {
				out = append(out, wireMessage{
					Role:       "tool",
					ToolCallID: b.ToolOutput.ToolCallID,
					Name:       b.ToolOutput.ToolName,
					Content:    b.ToolOutput.Content,
				})
			}
		}
		return out, nil

	case ports.RoleAssistant:
		var (
			textParts []string
			toolCalls []wireToolCall
		)
		for _, b := range msg.Blocks {
			switch b.Kind {
			case ports.BlockKindText:
				if b.Text != "" {
					textParts = append(textParts, b.Text)
				}
			case ports.BlockKindToolCall:
				if b.ToolCall != nil {
					toolCalls = append(toolCalls, wireToolCall{
						ID:   b.ToolCall.ID,
						Type: "function",
						Function: wireFunctionCall{
							Name:      b.ToolCall.Name,
							Arguments: normalizeArgsJSON(b.ToolCall.Arguments),
						},
					})
				}
			}
		}
		wm := wireMessage{
			Role:      "assistant",
			ToolCalls: toolCalls,
		}
		joined := strings.Join(textParts, "")
		if joined != "" || len(toolCalls) == 0 {
			wm.Content = joined
		}
		return []wireMessage{wm}, nil

	case ports.RoleUser:
		var (
			out        []wireMessage
			userBlocks []ports.ContentBlock
			hasImage   bool
		)
		for _, b := range msg.Blocks {
			if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil {
				out = append(out, wireMessage{
					Role:       "tool",
					ToolCallID: b.ToolOutput.ToolCallID,
					Name:       b.ToolOutput.ToolName,
					Content:    b.ToolOutput.Content,
				})
				continue
			}
			if b.Kind == ports.BlockKindImage {
				hasImage = true
			}
			userBlocks = append(userBlocks, b)
		}

		if len(userBlocks) == 0 {
			return out, nil
		}

		if !hasImage {
			out = append(out, wireMessage{
				Role:    "user",
				Content: joinTextBlocks(userBlocks),
			})
			return out, nil
		}

		parts := make([]wireContentPart, 0, len(userBlocks))
		for _, b := range userBlocks {
			switch b.Kind {
			case ports.BlockKindText:
				if b.Text != "" {
					parts = append(parts, wireContentPart{
						Type: "text",
						Text: b.Text,
					})
				}
			case ports.BlockKindImage:
				imgURL, err := mapImageURL(b)
				if err != nil {
					return nil, err
				}
				parts = append(parts, wireContentPart{
					Type:     "image_url",
					ImageURL: &wireImageURL{URL: imgURL},
				})
			}
		}
		out = append(out, wireMessage{
			Role:    "user",
			Content: parts,
		})
		return out, nil

	default:
		return nil, fmt.Errorf("hugoinference: unsupported message role %q", msg.Role)
	}
}

func mapImageURL(b ports.ContentBlock) (string, error) {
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
	return "", fmt.Errorf("hugoinference: image block requires data or url")
}

func joinTextBlocks(blocks []ports.ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Kind == ports.BlockKindText && b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func normalizeArgsJSON(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "{}"
	}
	return string(trimmed)
}

func mapModelsResponse(body []byte, defaultCtxWindow int) ([]ports.ModelInfo, string, error) {
	var env wireModelsEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, "", fmt.Errorf("hugoinference: decode models response: %w", err)
	}

	entries := env.Items
	if len(entries) == 0 && len(env.Data) > 0 {
		entries = env.Data
	}

	models := make([]ports.ModelInfo, 0, len(entries))
	for _, e := range entries {
		id := strings.TrimSpace(e.ID)
		if id == "" {
			continue
		}
		ctxWin := e.ContextWindow
		if ctxWin <= 0 {
			ctxWin = defaultCtxWindow
		}
		vision := false
		if e.Vision != nil {
			vision = *e.Vision
		}
		toolCalls := true
		if e.ToolCalls != nil {
			toolCalls = *e.ToolCalls
		}
		models = append(models, ports.ModelInfo{
			ID:            id,
			DisplayName:   e.DisplayName,
			Vision:        vision,
			ToolCalls:     toolCalls,
			ContextWindow: ctxWin,
			InputPerMTok:  e.InputPerMTok,
			OutputPerMTok: e.OutputPerMTok,
		})
	}

	return models, env.NextCursor, nil
}

func mapFinishReason(reason string, hasToolCalls bool) ports.StopReason {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "stop":
		return ports.StopReasonEndTurn
	case "tool_calls", "function_call":
		return ports.StopReasonToolUse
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
		return ports.StopReason(reason)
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
	var cached int
	if u.PromptTokensDetails != nil {
		cached = u.PromptTokensDetails.CachedTokens
	}
	return ports.TokenUsage{
		InputTokens:     u.PromptTokens,
		OutputTokens:    u.CompletionTokens,
		CacheReadTokens: cached,
		TotalTokens:     total,
	}
}

func mapHTTPError(status int, hdr http.Header, body []byte, now time.Time) error {
	code, detail := parseErrorBody(body)

	switch status {
	case http.StatusPaymentRequired:
		if detail != "" {
			return fmt.Errorf("%w: %s", engine.ErrNoCredit, detail)
		}
		return fmt.Errorf("%w: http 402", engine.ErrNoCredit)

	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: http %d", engine.ErrAuth, status)

	case http.StatusTooManyRequests:
		return &engine.RateLimitError{
			RetryAfter: parseRetryAfter(hdr.Get("Retry-After"), now),
			Message:    detail,
		}

	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		lowCode := strings.ToLower(code)
		lowDetail := strings.ToLower(detail)
		if lowCode == "no_tool_support" ||
			(strings.Contains(lowDetail, "tool") && strings.Contains(lowDetail, "not support")) {
			if detail != "" {
				return fmt.Errorf("%w: %s", engine.ErrNoToolSupport, detail)
			}
			return engine.ErrNoToolSupport
		}
	}

	if code != "" && detail != "" {
		return fmt.Errorf("hugoinference: http %d (%s): %s", status, code, detail)
	}
	if detail != "" {
		return fmt.Errorf("hugoinference: http %d: %s", status, detail)
	}
	return fmt.Errorf("hugoinference: http %d", status)
}

func parseErrorBody(body []byte) (code string, detail string) {
	if len(bytes.TrimSpace(body)) == 0 {
		return "", ""
	}
	var env wireErrorEnvelope
	if err := json.Unmarshal(body, &env); err == nil {
		code = strings.TrimSpace(env.Code)
		detail = strings.TrimSpace(env.Detail)
		if detail == "" {
			detail = strings.TrimSpace(env.Title)
		}
		if env.Error != nil {
			if code == "" {
				code = strings.TrimSpace(env.Error.Code)
			}
			if code == "" {
				code = strings.TrimSpace(env.Error.Type)
			}
			if msg := strings.TrimSpace(env.Error.Message); msg != "" {
				detail = msg
			}
		}
	}
	code = telemetry.ScrubString(code, true)
	detail = telemetry.ScrubString(detail, true)
	if len(detail) > 256 {
		detail = detail[:256]
	}
	return code, detail
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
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
		d := t.Sub(now)
		if d < 0 {
			return 0
		}
		return d
	}
	return 0
}
