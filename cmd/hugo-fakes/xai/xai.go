// Package xai implements the deterministic xAI (Grok) HTTP double served by
// hugo-fakes under /fake/xai (CAP-ENG-GROK / D-050). It mirrors xAI's Chat
// Completions API: GET /v1/models, POST /v1/chat/completions with streaming
// SSE and non-streaming JSON responses, reasoning_content thinking deltas,
// prompt_tokens_details.cached_tokens, completion_tokens_details.reasoning_tokens,
// strict HTTP 400 rejection of reasoning_effort on models that do not accept it
// (such as grok-4), and ?error=401 / ?ratelimit=N fault injection.
package xai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	engxai "github.com/hugo-ai/hugo/internal/engine/xai"
)

const (
	maxRequestBodyBytes = 4 << 20
	maxDelayMS          = 5000
	defaultCreatedUnix  = 1700000000
)

// Handler serves deterministic xAI Grok Chat Completions & Models endpoints.
type Handler struct {
	reqCounter atomic.Int64
}

// NewHandler constructs a deterministic /fake/xai HTTP handler.
func NewHandler() *Handler {
	return &Handler{}
}

type chatCompletionRequest struct {
	Model           string          `json:"model"`
	Messages        []chatMessage   `json:"messages"`
	Tools           []chatTool      `json:"tools,omitempty"`
	Stream          bool            `json:"stream"`
	StreamOptions   *streamOptions  `json:"stream_options,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	ResponseFormat  json.RawMessage `json:"response_format,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type chatMessage struct {
	Role       string `json:"role"`
	Content    any    `json:"content"`
	ToolCallID string `json:"tool_call_id,omitempty"`
}

type chatTool struct {
	Type     string           `json:"type"`
	Function chatToolFunction `json:"function"`
}

type chatToolFunction struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type modelObject struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

type modelListResponse struct {
	Object string        `json:"object"`
	Data   []modelObject `json:"data"`
}

type usagePayload struct {
	PromptTokens            int                     `json:"prompt_tokens"`
	CompletionTokens        int                     `json:"completion_tokens"`
	TotalTokens             int                     `json:"total_tokens"`
	PromptTokensDetails     promptTokensDetails     `json:"prompt_tokens_details"`
	CompletionTokensDetails completionTokensDetails `json:"completion_tokens_details"`
}

type promptTokensDetails struct {
	TextTokens   int `json:"text_tokens"`
	AudioTokens  int `json:"audio_tokens"`
	ImageTokens  int `json:"image_tokens"`
	CachedTokens int `json:"cached_tokens"`
}

type completionTokensDetails struct {
	ReasoningTokens int `json:"reasoning_tokens"`
	AudioTokens     int `json:"audio_tokens"`
}

type streamChunk struct {
	ID      string         `json:"id"`
	Object  string         `json:"object"`
	Created int64          `json:"created"`
	Model   string         `json:"model"`
	Choices []streamChoice `json:"choices"`
	Usage   *usagePayload  `json:"usage,omitempty"`
}

type streamChoice struct {
	Index        int         `json:"index"`
	Delta        streamDelta `json:"delta"`
	FinishReason *string     `json:"finish_reason"`
}

type streamDelta struct {
	Role             string           `json:"role,omitempty"`
	Content          string           `json:"content,omitempty"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	ToolCalls        []streamToolCall `json:"tool_calls,omitempty"`
}

type streamToolCall struct {
	Index    *int                   `json:"index,omitempty"`
	ID       string                 `json:"id,omitempty"`
	Type     string                 `json:"type,omitempty"`
	Function streamToolCallFunction `json:"function"`
}

type streamToolCallFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type completionResponse struct {
	ID      string             `json:"id"`
	Object  string             `json:"object"`
	Created int64              `json:"created"`
	Model   string             `json:"model"`
	Choices []completionChoice `json:"choices"`
	Usage   usagePayload       `json:"usage"`
}

type completionChoice struct {
	Index        int               `json:"index"`
	Message      completionMessage `json:"message"`
	FinishReason string            `json:"finish_reason"`
}

type completionMessage struct {
	Role             string           `json:"role"`
	Content          string           `json:"content"`
	ReasoningContent string           `json:"reasoning_content,omitempty"`
	ToolCalls        []streamToolCall `json:"tool_calls,omitempty"`
}

// ServeHTTP dispatches /v1/models and /v1/chat/completions (with or without
// the /fake/xai mount prefix).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)

	path := r.URL.Path
	if strings.HasPrefix(path, "/fake/xai") {
		path = strings.TrimPrefix(path, "/fake/xai")
		if path == "" {
			path = "/"
		}
	}

	if h.handleFaultInjection(w, r) {
		return
	}

	switch path {
	case "/v1/models":
		h.handleModels(w, r)
	case "/v1/chat/completions":
		h.handleChatCompletions(w, r)
	default:
		writeAPIError(w, http.StatusNotFound, "not_found", "invalid_request_error", "unknown xai fake endpoint")
	}
}

func (h *Handler) handleFaultInjection(w http.ResponseWriter, r *http.Request) bool {
	q := r.URL.Query()
	if rawErr := strings.TrimSpace(q.Get("error")); rawErr != "" {
		code, err := strconv.Atoi(rawErr)
		if err == nil {
			switch code {
			case http.StatusUnauthorized:
				writeAPIError(w, http.StatusUnauthorized, "invalid_api_key", "invalid_request_error", "Incorrect API key provided.")
				return true
			case http.StatusForbidden:
				writeAPIError(w, http.StatusForbidden, "permission_denied", "invalid_request_error", "API key lacks access to this resource.")
				return true
			case http.StatusTooManyRequests:
				retryAfter := parsePositiveInt(q.Get("retry_after"), 1)
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeAPIError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "rate_limit_error", "Rate limit exceeded for xAI API.")
				return true
			case http.StatusBadRequest:
				writeAPIError(w, http.StatusBadRequest, "invalid_argument", "invalid_request_error", "Injected bad request error.")
				return true
			}
		}
	}

	if rawRL := strings.TrimSpace(q.Get("ratelimit")); rawRL != "" {
		n, err := strconv.Atoi(rawRL)
		if err == nil && n > 0 {
			seq := h.reqCounter.Add(1)
			if seq%int64(n) == 0 {
				retryAfter := parsePositiveInt(q.Get("retry_after"), 1)
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				writeAPIError(w, http.StatusTooManyRequests, "rate_limit_exceeded", "rate_limit_error", "Rate limit exceeded for xAI API.")
				return true
			}
		}
	}
	return false
}

func (h *Handler) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "method not allowed")
		return
	}
	catalog := engxai.CuratedCatalog()
	data := make([]modelObject, 0, len(catalog))
	for _, spec := range catalog {
		data = append(data, modelObject{
			ID:      spec.Info.ID,
			Object:  "model",
			Created: defaultCreatedUnix,
			OwnedBy: "xai",
		})
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_ = json.NewEncoder(w).Encode(modelListResponse{
		Object: "list",
		Data:   data,
	})
}

func (h *Handler) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "invalid_request_error", "method not allowed")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes))
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "read_error", "invalid_request_error", "failed to read request body")
		return
	}

	var req chatCompletionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeAPIError(w, http.StatusBadRequest, "invalid_json", "invalid_request_error", "invalid JSON request body")
		return
	}

	modelID := engxai.NormalizeModelID(req.Model)
	if modelID == "" {
		modelID = "grok-4"
	}

	// Mirror xAI's real API: reasoning_effort is rejected with HTTP 400 on
	// grok-4 and every other model where reasoning_effort is unsupported.
	if strings.TrimSpace(req.ReasoningEffort) != "" {
		if !engxai.SupportsReasoningEffort(modelID) {
			writeAPIError(w, http.StatusBadRequest, "unsupported_parameter", "invalid_request_error",
				fmt.Sprintf("Model %s does not support parameter reasoning_effort.", modelID))
			return
		}
		eff := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
		if eff != "low" && eff != "high" {
			writeAPIError(w, http.StatusBadRequest, "invalid_parameter", "invalid_request_error",
				fmt.Sprintf("reasoning_effort must be 'low' or 'high' for %s.", modelID))
			return
		}
	}

	spec, hasSpec := engxai.LookupSpec(modelID)
	emitReasoning := !hasSpec || spec.ReasoningModel

	var reasoningChunks []string
	if emitReasoning {
		reasoningChunks = []string{
			"Analyzing the request carefully. ",
			"Preparing a deterministic Grok response.",
		}
	}

	wantToolCall := len(req.Tools) > 0 && !hasTrailingToolResult(req.Messages)
	var (
		textChunks   []string
		toolCallName string
		toolCallArgs string
		finishReason = "stop"
	)

	if wantToolCall {
		toolCallName, toolCallArgs = selectToolCall(req.Tools)
		textChunks = []string{"Invoking ", toolCallName, "."}
		finishReason = "tool_calls"
	} else if len(req.ResponseFormat) > 0 {
		textChunks = []string{`{"status":"ok",`, `"provider":"xai"}`}
	} else if hasTrailingToolResult(req.Messages) {
		textChunks = []string{"Tool completed ", "successfully via xAI Grok."}
	} else {
		textChunks = []string{"Hello ", "from xAI ", "Grok fake."}
	}

	reasoningTokens := 0
	if emitReasoning {
		reasoningTokens = 24
	}
	usage := usagePayload{
		PromptTokens:     120,
		CompletionTokens: 32,
		TotalTokens:      120 + 32 + reasoningTokens,
		PromptTokensDetails: promptTokensDetails{
			TextTokens:   120,
			CachedTokens: 40,
		},
		CompletionTokensDetails: completionTokensDetails{
			ReasoningTokens: reasoningTokens,
		},
	}

	if !req.Stream {
		msg := completionMessage{
			Role:             "assistant",
			Content:          strings.Join(textChunks, ""),
			ReasoningContent: strings.Join(reasoningChunks, ""),
		}
		if wantToolCall {
			msg.ToolCalls = []streamToolCall{{
				ID:   "call_xai_1",
				Type: "function",
				Function: streamToolCallFunction{
					Name:      toolCallName,
					Arguments: toolCallArgs,
				},
			}}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(completionResponse{
			ID:      "chatcmpl-xai-fake-1",
			Object:  "chat.completion",
			Created: defaultCreatedUnix,
			Model:   modelID,
			Choices: []completionChoice{{
				Index:        0,
				Message:      msg,
				FinishReason: finishReason,
			}},
			Usage: usage,
		})
		return
	}

	delay := parseDelay(r.URL.Query().Get("delay_ms"))
	flusher, _ := w.(http.Flusher)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	writeChunk := func(ch streamChunk) bool {
		if delay > 0 {
			select {
			case <-r.Context().Done():
				return false
			case <-time.After(delay):
			}
		}
		if r.Context().Err() != nil {
			return false
		}
		raw, err := json.Marshal(ch)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", raw); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	baseChunk := func(delta streamDelta, finish *string, u *usagePayload) streamChunk {
		ch := streamChunk{
			ID:      "chatcmpl-xai-fake-1",
			Object:  "chat.completion.chunk",
			Created: defaultCreatedUnix,
			Model:   modelID,
			Choices: []streamChoice{},
			Usage:   u,
		}
		if u == nil || finish != nil || delta.Role != "" || delta.Content != "" || delta.ReasoningContent != "" || len(delta.ToolCalls) > 0 {
			ch.Choices = []streamChoice{{
				Index:        0,
				Delta:        delta,
				FinishReason: finish,
			}}
		}
		return ch
	}

	if !writeChunk(baseChunk(streamDelta{Role: "assistant"}, nil, nil)) {
		return
	}
	for _, rc := range reasoningChunks {
		if !writeChunk(baseChunk(streamDelta{ReasoningContent: rc}, nil, nil)) {
			return
		}
	}
	for _, tc := range textChunks {
		if !writeChunk(baseChunk(streamDelta{Content: tc}, nil, nil)) {
			return
		}
	}
	if wantToolCall {
		idx := 0
		if !writeChunk(baseChunk(streamDelta{
			ToolCalls: []streamToolCall{{
				Index: &idx,
				ID:    "call_xai_1",
				Type:  "function",
				Function: streamToolCallFunction{
					Name: toolCallName,
				},
			}},
		}, nil, nil)) {
			return
		}
		mid := len(toolCallArgs) / 2
		parts := []string{toolCallArgs[:mid], toolCallArgs[mid:]}
		for _, part := range parts {
			if part == "" {
				continue
			}
			if !writeChunk(baseChunk(streamDelta{
				ToolCalls: []streamToolCall{{
					Index: &idx,
					Function: streamToolCallFunction{
						Arguments: part,
					},
				}},
			}, nil, nil)) {
				return
			}
		}
	}

	fr := finishReason
	if !writeChunk(baseChunk(streamDelta{}, &fr, nil)) {
		return
	}

	includeUsage := req.StreamOptions == nil || req.StreamOptions.IncludeUsage
	if includeUsage {
		u := usage
		if !writeChunk(baseChunk(streamDelta{}, nil, &u)) {
			return
		}
	}

	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func hasTrailingToolResult(msgs []chatMessage) bool {
	for i := len(msgs) - 1; i >= 0; i-- {
		role := strings.ToLower(strings.TrimSpace(msgs[i].Role))
		if role == "tool" {
			return true
		}
		if role == "user" {
			return false
		}
	}
	return false
}

func selectToolCall(tools []chatTool) (name, args string) {
	for _, t := range tools {
		if strings.EqualFold(strings.TrimSpace(t.Function.Name), "echo") {
			return t.Function.Name, `{"text":"hello"}`
		}
	}
	name = strings.TrimSpace(tools[0].Function.Name)
	if name == "" {
		name = "echo"
	}
	return name, `{"text":"hello"}`
}

func parsePositiveInt(raw string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n > 0 {
		return n
	}
	return fallback
}

func parseDelay(raw string) time.Duration {
	ms, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || ms <= 0 {
		return 0
	}
	if ms > maxDelayMS {
		ms = maxDelayMS
	}
	return time.Duration(ms) * time.Millisecond
}

func writeAPIError(w http.ResponseWriter, status int, code, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    code,
		},
	})
}
