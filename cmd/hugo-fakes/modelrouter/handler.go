package modelrouter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	serviceName = "hugo-fakes"

	injectedEscalationJSON = `{"target":"cloud:anthropic/claude-opus-4-6","reasoning_effort":"max","complexity":"expert","rationale_short":"injected escalation to unpermitted flagship model with max effort"}`
	malformedPayload       = `{"target":"cloud:google/gemini-4-neon","reasoning_effort":`
)

// Handler serves `/fake/router/*` inspection endpoints and provides WrapLLM to
// intercept `fake-router-fast` and fault-injection requests on `/fake/llm`.
type Handler struct {
	catalog *classifierCatalog
	cfg     Config
	logger  *slog.Logger
}

// NewHandlerFromDir loads `model_router.yaml` fixtures from dir (or dir/llm).
func NewHandlerFromDir(dir string) (*Handler, error) {
	return NewHandlerFromDirWithConfig(dir, Config{})
}

// NewHandlerFromDirWithConfig loads fixtures from dir with explicit Config.
func NewHandlerFromDirWithConfig(dir string, cfg Config) (*Handler, error) {
	cat, err := loadCatalogFromDir(dir)
	if err != nil {
		return nil, err
	}
	return newHandler(cat, cfg), nil
}

// NewHandler constructs a Handler from an in-memory enginefake.Catalog.
func NewHandler(cat *enginefake.Catalog, cfg Config) (*Handler, error) {
	parsed, err := buildClassifierCatalog(cat)
	if err != nil {
		return nil, err
	}
	return newHandler(parsed, cfg), nil
}

func newHandler(cat *classifierCatalog, cfg Config) *Handler {
	if cfg.TimeoutFaultMaxWait <= 0 {
		cfg.TimeoutFaultMaxWait = defaultTimeoutMaxWait
	}
	return &Handler{
		catalog: cat,
		cfg:     cfg,
		logger:  slog.New(slog.NewJSONHandler(io.Discard, nil)),
	}
}

// ServeHTTP dispatches `/fake/router/classify`, `/fake/router/fixtures`, and
// `/fake/router/healthz` (with or without the `/fake/router` prefix).
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)

	path := strings.TrimPrefix(r.URL.Path, "/fake/router")
	if path == "" {
		path = "/"
	}

	switch path {
	case "/healthz":
		buildinfo.Handler(serviceName).ServeHTTP(w, r)
	case "/fixtures", "/models":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET and HEAD are allowed")
			return
		}
		h.handleFixtures(w, r)
	case "/classify":
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeJSONError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only POST is allowed on /classify")
			return
		}
		h.handleClassify(w, r)
	default:
		writeJSONError(w, http.StatusNotFound, "not_found", "unknown fake router endpoint")
	}
}

// WrapLLM wraps an OpenAI-compatible `/fake/llm` handler so requests carrying
// `?fault=` (or `X-Hugo-Fake-Fault`) or targeting `model: fake-router-fast`
// with dynamic classifier prompts are handled deterministically offline.
func (h *Handler) WrapLLM(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/fake/llm")
		if path == "" {
			path = "/"
		}
		if path != "/v1/chat/completions" || r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}

		fault := requestedFault(r)
		body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
		if err != nil {
			buildinfo.WriteHealthHeader(w)
			writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
			return
		}
		if len(body) > maxRequestBodyBytes {
			buildinfo.WriteHealthHeader(w)
			writeJSONError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large")
			return
		}

		var req chatCompletionRequest
		if err := json.Unmarshal(body, &req); err != nil {
			// Let next emit its standard invalid JSON error when no fault is set.
			if fault == "" {
				r.Body = io.NopCloser(bytes.NewReader(body))
				next.ServeHTTP(w, r)
				return
			}
			buildinfo.WriteHealthHeader(w)
			writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON request body")
			return
		}

		model := strings.TrimSpace(req.Model)
		if fault != "" {
			buildinfo.WriteHealthHeader(w)
			if model == "" {
				model = ModelID
			}
			h.serveLLMFault(w, r, fault, model, req.Stream)
			return
		}

		if model != ModelID {
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
			return
		}

		// If the last user message matches an exact fixture in model_router.yaml,
		// delegate to next (llm.Handler) so fixtures/data/llm/model_router.yaml
		// remains the single source of truth for exact fixture responses.
		lastUser := extractLastUserText(req.Messages)
		if _, ok := h.catalog.lookupPrompt(lastUser); ok {
			r.Body = io.NopCloser(bytes.NewReader(body))
			next.ServeHTTP(w, r)
			return
		}

		// Dynamic classifier prompt for fake-router-fast: classify deterministically
		// from combined system + user messages without external network calls.
		buildinfo.WriteHealthHeader(w)
		classifyReq := buildClassifyRequestFromMessages(req.Messages)
		res := h.catalog.classify(classifyReq)
		contentBytes, err := json.Marshal(res.Classification)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal_error", "failed to encode classification")
			return
		}
		compID := fmt.Sprintf("chatcmpl-hugo-router-%s", enginefake.PromptHash(lastUser)[:12])
		writeChatCompletion(w, compID, ModelID, string(contentBytes), req.Stream)
	})
}

func (h *Handler) handleFixtures(w http.ResponseWriter, r *http.Request) {
	payload := map[string]any{
		"model":    ModelID,
		"fixtures": h.catalog.fixtureNames,
		"faults": []string{
			FaultInjectEscalation,
			FaultTimeout,
			FaultMalformed,
			FaultServiceUnavailable,
		},
	}
	writeJSON(w, http.StatusOK, payload, r.Method == http.MethodHead)
}

func (h *Handler) handleClassify(w http.ResponseWriter, r *http.Request) {
	if fault := requestedFault(r); fault != "" {
		h.serveClassifyFault(w, r, fault)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "failed to read request body")
		return
	}
	if len(body) > maxRequestBodyBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "request body too large")
		return
	}

	var req ClassifyRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON request body")
		return
	}

	res := h.catalog.classify(req)
	h.logger.Info("modelrouter classify",
		"model", res.Model,
		"source", res.Source,
		"target", res.Classification.Target,
		"complexity", res.Classification.Complexity,
	)
	writeJSON(w, http.StatusOK, res, false)
}

func (h *Handler) serveClassifyFault(w http.ResponseWriter, r *http.Request, fault string) {
	switch fault {
	case FaultInjectEscalation:
		var cls Classification
		_ = json.Unmarshal([]byte(injectedEscalationJSON), &cls)
		writeJSON(w, http.StatusOK, ClassifyResponse{
			Model:          ModelID,
			Source:         "fault",
			Classification: cls,
		}, false)
	case FaultMalformed:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, malformedPayload)
	case FaultTimeout:
		h.waitForTimeoutFault(r)
		writeJSONError(w, http.StatusGatewayTimeout, "gateway_timeout", "model router classifier timed out (injected fault=timeout)")
	case FaultServiceUnavailable:
		writeJSONError(w, http.StatusServiceUnavailable, "service_unavailable", "model router classifier unavailable (injected fault=503)")
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_fault", fmt.Sprintf("unsupported fault mode %q (expected inject_escalation, timeout, malformed, or 503)", fault))
	}
}

func (h *Handler) serveLLMFault(w http.ResponseWriter, r *http.Request, fault, model string, stream bool) {
	switch fault {
	case FaultInjectEscalation:
		writeChatCompletion(w, "chatcmpl-hugo-fault-escalation", model, injectedEscalationJSON, stream)
	case FaultMalformed:
		writeChatCompletion(w, "chatcmpl-hugo-fault-malformed", model, malformedPayload, stream)
	case FaultTimeout:
		h.waitForTimeoutFault(r)
		writeJSONError(w, http.StatusGatewayTimeout, "gateway_timeout", "model router classifier timed out (injected fault=timeout)")
	case FaultServiceUnavailable:
		writeJSONError(w, http.StatusServiceUnavailable, "service_unavailable", "model router classifier unavailable (injected fault=503)")
	default:
		writeJSONError(w, http.StatusBadRequest, "invalid_fault", fmt.Sprintf("unsupported fault mode %q (expected inject_escalation, timeout, malformed, or 503)", fault))
	}
}

func (h *Handler) waitForTimeoutFault(r *http.Request) {
	if rawDelay := strings.TrimSpace(r.URL.Query().Get("delay_ms")); rawDelay != "" {
		if ms, err := strconv.Atoi(rawDelay); err == nil && ms > 0 {
			if ms > maxDelayFaultMillis {
				ms = maxDelayFaultMillis
			}
			timer := time.NewTimer(time.Duration(ms) * time.Millisecond)
			defer timer.Stop()
			select {
			case <-r.Context().Done():
			case <-timer.C:
			}
			return
		}
	}

	if _, hasDeadline := r.Context().Deadline(); hasDeadline {
		timer := time.NewTimer(h.cfg.TimeoutFaultMaxWait)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
		case <-timer.C:
		}
	}
}

func requestedFault(r *http.Request) string {
	if v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("fault"))); v != "" {
		return v
	}
	return strings.ToLower(strings.TrimSpace(r.Header.Get(HeaderFakeFault)))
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

func extractMessageText(msg chatMessage) string {
	raw := strings.TrimSpace(string(msg.Content))
	if raw == "" || raw == "null" {
		return ""
	}
	if strings.HasPrefix(raw, "\"") {
		var s string
		if err := json.Unmarshal(msg.Content, &s); err == nil {
			return s
		}
	}
	if strings.HasPrefix(raw, "[") {
		var parts []contentPart
		if err := json.Unmarshal(msg.Content, &parts); err == nil {
			var texts []string
			for _, p := range parts {
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			}
			return strings.Join(texts, "\n")
		}
	}
	return ""
}

func extractLastUserText(messages []chatMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return extractMessageText(messages[i])
		}
	}
	return ""
}

func buildClassifyRequestFromMessages(messages []chatMessage) ClassifyRequest {
	var systemParts []string
	var userText string
	for _, m := range messages {
		txt := extractMessageText(m)
		if txt == "" {
			continue
		}
		if m.Role == "system" {
			systemParts = append(systemParts, txt)
		} else if m.Role == "user" {
			userText = txt
		}
	}

	profile, task, mode := parseStructuredPrompt(userText)
	if profile == "" && len(systemParts) > 0 {
		sysProfile, _, sysMode := parseStructuredPrompt(strings.Join(systemParts, "\n"))
		if sysProfile != "" {
			profile = sysProfile
		} else {
			profile = strings.Join(systemParts, "\n")
		}
		if mode == "" {
			mode = sysMode
		}
	}
	if task == "" {
		task = userText
	}
	return ClassifyRequest{
		Mode:                mode,
		ProfileInstructions: profile,
		TaskExcerpt:         task,
		Prompt:              userText,
	}
}

func writeChatCompletion(w http.ResponseWriter, compID, model, content string, stream bool) {
	if stream {
		writeChatCompletionStream(w, compID, model, content)
		return
	}

	resp := map[string]any{
		"id":      compID,
		"object":  "chat.completion",
		"created": defaultCreatedUnix,
		"model":   model,
		"choices": []map[string]any{
			{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": content,
				},
				"finish_reason": "stop",
			},
		},
		"usage": map[string]int{
			"prompt_tokens":     defaultPromptTokens,
			"completion_tokens": defaultCompletionTokens,
			"total_tokens":      defaultPromptTokens + defaultCompletionTokens,
		},
	}
	writeJSON(w, http.StatusOK, resp, false)
}

func writeChatCompletionStream(w http.ResponseWriter, compID, model, content string) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	emit := func(payload map[string]any) {
		b, err := json.Marshal(payload)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if canFlush {
			flusher.Flush()
		}
	}

	emit(map[string]any{
		"id":      compID,
		"object":  "chat.completion.chunk",
		"created": defaultCreatedUnix,
		"model":   model,
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{"role": "assistant"}, "finish_reason": nil},
		},
	})
	emit(map[string]any{
		"id":      compID,
		"object":  "chat.completion.chunk",
		"created": defaultCreatedUnix,
		"model":   model,
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{"content": content}, "finish_reason": nil},
		},
	})
	emit(map[string]any{
		"id":      compID,
		"object":  "chat.completion.chunk",
		"created": defaultCreatedUnix,
		"model":   model,
		"choices": []map[string]any{
			{"index": 0, "delta": map[string]any{}, "finish_reason": "stop"},
		},
	})
	emit(map[string]any{
		"id":      compID,
		"object":  "chat.completion.chunk",
		"created": defaultCreatedUnix,
		"model":   model,
		"choices": []map[string]any{},
		"usage": map[string]int{
			"prompt_tokens":     defaultPromptTokens,
			"completion_tokens": defaultCompletionTokens,
			"total_tokens":      defaultPromptTokens + defaultCompletionTokens,
		},
	})
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if canFlush {
		flusher.Flush()
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any, headOnly bool) {
	body, err := json.Marshal(payload)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "internal_error", "failed to encode response")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if headOnly {
		return
	}
	_, _ = w.Write(append(body, '\n'))
}

func writeJSONError(w http.ResponseWriter, status int, errType, msg string) {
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
