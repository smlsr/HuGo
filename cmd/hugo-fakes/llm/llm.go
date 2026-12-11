// Package llm implements the deterministic OpenAI-compatible LLM test double
// mounted at /fake/llm in hugo-fakes (docs/spec/FIXTURES.md). It shares the
// canonical YAML script catalog schema and PromptHash implementation with
// pkg/ports/engine/fake.
package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	defaultCreatedUnix   int64 = 1700000000
	defaultModelID             = "fake-fast"
	defaultFallbackReply       = "Deterministic fallback reply from hugo-fakes."
	maxRequestBodyBytes        = 4 << 20
)

// ToolCall mirrors the OpenAI chat completion tool call object.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall holds a tool function invocation name and JSON arguments string.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Usage mirrors the OpenAI token usage object.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// PromptHash computes the canonical lowercase hex SHA-256 key for a user prompt,
// matching pkg/ports/engine/fake.PromptHash (no whitespace trimming).
func PromptHash(prompt string) string {
	return enginefake.PromptHash(prompt)
}

// Handler serves /v1/models and /v1/chat/completions (both directly and with
// the /fake/llm prefix) backed by a canonical enginefake.Catalog.
type Handler struct {
	models   []string
	byHash   map[string]enginefake.Script
	byName   map[string]enginefake.Script
	fallback enginefake.ScriptStep
}

// NewHandlerFromDir loads every *.yaml / *.yml catalog file from dir/llm (or
// dir directly if it has no llm subdirectory) via pkg/ports/engine/fake.LoadDir.
func NewHandlerFromDir(dir string) (*Handler, error) {
	llmDir := dir
	if info, err := os.Stat(filepath.Join(dir, "llm")); err == nil && info.IsDir() {
		llmDir = filepath.Join(dir, "llm")
	}

	cat, err := enginefake.LoadDir(llmDir)
	if err != nil {
		return nil, fmt.Errorf("load llm fixtures from %q: %w", llmDir, err)
	}
	return NewHandler(cat), nil
}

// NewHandler builds a Handler from one or more enginefake.Catalog definitions.
func NewHandler(catalogs ...*enginefake.Catalog) *Handler {
	merged := &enginefake.Catalog{}
	for _, cat := range catalogs {
		merged.Merge(cat)
	}
	if len(merged.Models) == 0 {
		merged.Models = enginefake.DefaultCatalog().Models
	}

	models := make([]string, 0, len(merged.Models))
	for _, m := range merged.Models {
		if id := strings.TrimSpace(m.ID); id != "" {
			models = append(models, id)
		}
	}

	byHash := make(map[string]enginefake.Script, len(merged.Scripts))
	byName := make(map[string]enginefake.Script, len(merged.Scripts))
	for _, sc := range merged.Scripts {
		if sc.Name != "" {
			byName[sc.Name] = sc
		}
		if sc.Match.PromptSHA256 != "" {
			byHash[strings.ToLower(sc.Match.PromptSHA256)] = sc
		} else if sc.Match.Prompt != "" {
			byHash[PromptHash(sc.Match.Prompt)] = sc
		}
	}

	return &Handler{
		models: models,
		byHash: byHash,
		byName: byName,
		fallback: enginefake.ScriptStep{
			Text:       defaultFallbackReply,
			StopReason: ports.StopReasonEndTurn,
			Usage: &ports.TokenUsage{
				InputTokens:  enginefake.DefaultUsage.InputTokens,
				OutputTokens: enginefake.DefaultUsage.OutputTokens,
				TotalTokens:  enginefake.DefaultUsage.TotalTokens,
			},
		},
	}
}

// ServeHTTP dispatches /v1/models and /v1/chat/completions (with or without
// the /fake/llm prefix).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)

	path := strings.TrimPrefix(r.URL.Path, "/fake/llm")
	if path == "" {
		path = "/"
	}

	switch path {
	case "/v1/models":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeOpenAIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and HEAD are allowed on /v1/models")
			return
		}
		h.handleModels(w, r)
	case "/v1/chat/completions":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeOpenAIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed on /v1/chat/completions")
			return
		}
		h.handleChatCompletions(w, r)
	default:
		writeOpenAIError(w, http.StatusNotFound, "not_found", "unknown fake llm endpoint")
	}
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

func (h *Handler) handleModels(w http.ResponseWriter, r *http.Request) {
	data := make([]modelObject, 0, len(h.models))
	for _, id := range h.models {
		data = append(data, modelObject{
			ID:      id,
			Object:  "model",
			Created: defaultCreatedUnix,
			OwnedBy: "hugo-fakes",
		})
	}
	resp := modelListResponse{
		Object: "list",
		Data:   data,
	}
	body, err := json.Marshal(resp)
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "internal_error", "failed to encode model list")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(append(body, '\n'))
}

type chatCompletionRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
	Stream   bool          `json:"stream"`
}

type chatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type contentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func extractMessageInfo(msg chatMessage) (text string, isToolResult bool) {
	if msg.Role == "tool" {
		return "", true
	}
	raw := strings.TrimSpace(string(msg.Content))
	if raw == "" || raw == "null" {
		return "", false
	}
	if strings.HasPrefix(raw, "\"") {
		var s string
		if err := json.Unmarshal(msg.Content, &s); err == nil {
			return s, false
		}
	}
	if strings.HasPrefix(raw, "[") {
		var parts []contentPart
		if err := json.Unmarshal(msg.Content, &parts); err == nil && len(parts) > 0 {
			allToolResults := true
			var texts []string
			for _, p := range parts {
				if p.Type != "tool_result" {
					allToolResults = false
				}
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			}
			if allToolResults {
				return "", true
			}
			return strings.Join(texts, "\n"), false
		}
	}
	return "", false
}

// resolveStep finds the last non-tool-result user message, resolves its script
// by exact PromptHash (prompt_sha256 or match.prompt) or script name, and
// selects the step indexed by contiguous tool-result groups after that user
// message. Unknown prompts return the deterministic fixed fallback.
func (h *Handler) resolveStep(messages []chatMessage) (step enginefake.ScriptStep, completionID string) {
	lastUserIdx := -1
	lastUserText := ""
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != "user" {
			continue
		}
		text, isTR := extractMessageInfo(messages[i])
		if isTR {
			continue
		}
		lastUserIdx = i
		lastUserText = text
		break
	}

	toolGroups := 0
	if lastUserIdx >= 0 {
		inGroup := false
		for i := lastUserIdx + 1; i < len(messages); i++ {
			_, isTR := extractMessageInfo(messages[i])
			if isTR {
				if !inGroup {
					toolGroups++
					inGroup = true
				}
			} else {
				inGroup = false
			}
		}
	}

	hash := PromptHash(lastUserText)
	short := hash[:12]

	sc, ok := h.byHash[hash]
	if !ok && lastUserText != "" {
		sc, ok = h.byName[lastUserText]
	}
	if !ok {
		return h.fallback, fmt.Sprintf("chatcmpl-hugo-fallback-%s", short)
	}

	steps := sc.NormalizedSteps()
	if len(steps) == 0 {
		return h.fallback, fmt.Sprintf("chatcmpl-hugo-fallback-%s", short)
	}

	stepIdx := toolGroups
	if stepIdx >= len(steps) {
		stepIdx = len(steps) - 1
	}
	return steps[stepIdx], fmt.Sprintf("chatcmpl-hugo-%s-%d", short, stepIdx)
}

type chatCompletionResponse struct {
	ID      string                 `json:"id"`
	Object  string                 `json:"object"`
	Created int64                  `json:"created"`
	Model   string                 `json:"model"`
	Choices []chatCompletionChoice `json:"choices"`
	Usage   *Usage                 `json:"usage,omitempty"`
}

type chatCompletionChoice struct {
	Index        int                   `json:"index"`
	Message      chatCompletionMessage `json:"message"`
	FinishReason string                `json:"finish_reason"`
}

type chatCompletionMessage struct {
	Role      string     `json:"role"`
	Content   *string    `json:"content"`
	ToolCalls []ToolCall `json:"tool_calls,omitempty"`
}

type chatCompletionChunk struct {
	ID      string                     `json:"id"`
	Object  string                     `json:"object"`
	Created int64                      `json:"created"`
	Model   string                     `json:"model"`
	Choices []chatCompletionChunkEntry `json:"choices"`
	Usage   *Usage                     `json:"usage,omitempty"`
}

type chatCompletionChunkEntry struct {
	Index        int        `json:"index"`
	Delta        chunkDelta `json:"delta"`
	FinishReason *string    `json:"finish_reason"`
}

type chunkDelta struct {
	Role      string          `json:"role,omitempty"`
	Content   string          `json:"content,omitempty"`
	ToolCalls []toolCallDelta `json:"tool_calls,omitempty"`
}

type toolCallDelta struct {
	Index    int                `json:"index"`
	ID       string             `json:"id,omitempty"`
	Type     string             `json:"type,omitempty"`
	Function *functionCallDelta `json:"function,omitempty"`
}

type functionCallDelta struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
}

func (h *Handler) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	if len(body) > maxRequestBodyBytes {
		writeOpenAIError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large")
		return
	}

	var req chatCompletionRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeOpenAIError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON request body")
		return
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		if len(h.models) > 0 {
			model = h.models[0]
		} else {
			model = defaultModelID
		}
	}

	step, compID := h.resolveStep(req.Messages)
	toolCalls, err := mapToolCalls(step.ToolCalls)
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "internal_error", err.Error())
		return
	}
	finishReason := mapFinishReason(step.StopReason, len(toolCalls) > 0)
	usage := mapUsage(step.Usage)

	if req.Stream {
		h.writeStreamResponse(w, compID, model, step, toolCalls, finishReason, usage)
		return
	}

	var contentPtr *string
	if step.Text != "" || len(toolCalls) == 0 {
		c := step.Text
		contentPtr = &c
	}

	resp := chatCompletionResponse{
		ID:      compID,
		Object:  "chat.completion",
		Created: defaultCreatedUnix,
		Model:   model,
		Choices: []chatCompletionChoice{
			{
				Index: 0,
				Message: chatCompletionMessage{
					Role:      "assistant",
					Content:   contentPtr,
					ToolCalls: toolCalls,
				},
				FinishReason: finishReason,
			},
		},
		Usage: usage,
	}

	out, err := json.Marshal(resp)
	if err != nil {
		writeOpenAIError(w, http.StatusInternalServerError, "internal_error", "failed to encode chat completion")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(out, '\n'))
}

func (h *Handler) writeStreamResponse(
	w http.ResponseWriter,
	compID, model string,
	step enginefake.ScriptStep,
	toolCalls []ToolCall,
	finishReason string,
	usage *Usage,
) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	emit := func(chunk chatCompletionChunk) {
		b, err := json.Marshal(chunk)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if canFlush {
			flusher.Flush()
		}
	}

	// 1. Assistant role delta.
	emit(chatCompletionChunk{
		ID:      compID,
		Object:  "chat.completion.chunk",
		Created: defaultCreatedUnix,
		Model:   model,
		Choices: []chatCompletionChunkEntry{
			{
				Index: 0,
				Delta: chunkDelta{Role: "assistant"},
			},
		},
	})

	// 2. Content deltas (honor explicit script deltas, else split deterministically by word).
	textChunks := step.Deltas
	if len(textChunks) == 0 && step.Text != "" {
		textChunks = splitStreamTokens(step.Text)
	}
	for _, part := range textChunks {
		emit(chatCompletionChunk{
			ID:      compID,
			Object:  "chat.completion.chunk",
			Created: defaultCreatedUnix,
			Model:   model,
			Choices: []chatCompletionChunkEntry{
				{
					Index: 0,
					Delta: chunkDelta{Content: part},
				},
			},
		})
	}

	// 3. Tool call deltas.
	for i, tc := range toolCalls {
		emit(chatCompletionChunk{
			ID:      compID,
			Object:  "chat.completion.chunk",
			Created: defaultCreatedUnix,
			Model:   model,
			Choices: []chatCompletionChunkEntry{
				{
					Index: 0,
					Delta: chunkDelta{
						ToolCalls: []toolCallDelta{
							{
								Index: i,
								ID:    tc.ID,
								Type:  tc.Type,
								Function: &functionCallDelta{
									Name:      tc.Function.Name,
									Arguments: "",
								},
							},
						},
					},
				},
			},
		})

		argChunks := step.ToolCalls[i].ArgumentChunks
		if len(argChunks) == 0 && tc.Function.Arguments != "" {
			argChunks = []string{tc.Function.Arguments}
		}
		for _, ac := range argChunks {
			emit(chatCompletionChunk{
				ID:      compID,
				Object:  "chat.completion.chunk",
				Created: defaultCreatedUnix,
				Model:   model,
				Choices: []chatCompletionChunkEntry{
					{
						Index: 0,
						Delta: chunkDelta{
							ToolCalls: []toolCallDelta{
								{
									Index: i,
									Function: &functionCallDelta{
										Arguments: ac,
									},
								},
							},
						},
					},
				},
			})
		}
	}

	// 4. Finish reason delta.
	fr := finishReason
	emit(chatCompletionChunk{
		ID:      compID,
		Object:  "chat.completion.chunk",
		Created: defaultCreatedUnix,
		Model:   model,
		Choices: []chatCompletionChunkEntry{
			{
				Index:        0,
				Delta:        chunkDelta{},
				FinishReason: &fr,
			},
		},
	})

	// 5. Final usage chunk (OpenAI stream_options format).
	if usage != nil {
		emit(chatCompletionChunk{
			ID:      compID,
			Object:  "chat.completion.chunk",
			Created: defaultCreatedUnix,
			Model:   model,
			Choices: []chatCompletionChunkEntry{},
			Usage:   usage,
		})
	}

	// 6. Terminal sentinel.
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if canFlush {
		flusher.Flush()
	}
}

func mapToolCalls(raw []enginefake.ScriptToolCall) ([]ToolCall, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make([]ToolCall, 0, len(raw))
	for i, tc := range raw {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", i+1)
		}
		args, err := normalizeArgumentsString(tc.Arguments)
		if err != nil {
			return nil, fmt.Errorf("tool call %q arguments: %w", tc.Name, err)
		}
		out = append(out, ToolCall{
			ID:   id,
			Type: "function",
			Function: FunctionCall{
				Name:      tc.Name,
				Arguments: args,
			},
		})
	}
	return out, nil
}

func normalizeArgumentsString(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}", nil
	}
	if trimmed[0] == '"' {
		var inner string
		if err := json.Unmarshal([]byte(trimmed), &inner); err != nil {
			return "", err
		}
		inner = strings.TrimSpace(inner)
		if inner == "" {
			return "{}", nil
		}
		if !json.Valid([]byte(inner)) {
			return "", fmt.Errorf("invalid JSON string %q", inner)
		}
		return inner, nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(trimmed)); err != nil {
		return "", fmt.Errorf("invalid JSON %q: %w", trimmed, err)
	}
	return compact.String(), nil
}

func mapFinishReason(sr ports.StopReason, hasToolCalls bool) string {
	switch sr {
	case ports.StopReasonToolUse:
		return "tool_calls"
	case ports.StopReasonEndTurn, ports.StopReasonStopSequence:
		return "stop"
	case ports.StopReasonMaxTokens:
		return "length"
	case ports.StopReasonBlocked:
		return "content_filter"
	case "":
		if hasToolCalls {
			return "tool_calls"
		}
		return "stop"
	default:
		return string(sr)
	}
}

func mapUsage(u *ports.TokenUsage) *Usage {
	if u == nil || (u.InputTokens == 0 && u.OutputTokens == 0 && u.TotalTokens == 0) {
		return &Usage{
			PromptTokens:     int(enginefake.DefaultUsage.InputTokens),
			CompletionTokens: int(enginefake.DefaultUsage.OutputTokens),
			TotalTokens:      int(enginefake.DefaultUsage.TotalTokens),
		}
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.InputTokens + u.OutputTokens
	}
	return &Usage{
		PromptTokens:     int(u.InputTokens),
		CompletionTokens: int(u.OutputTokens),
		TotalTokens:      int(total),
	}
}

func splitStreamTokens(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

func writeOpenAIError(w http.ResponseWriter, status int, errType, msg string) {
	payload := map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
			"code":    errType,
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, msg, status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
