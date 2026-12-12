// Package openaicompat implements ports.Driver for generic OpenAI-compatible
// Chat Completions endpoints such as Ollama, vLLM, LM Studio, and OpenRouter.
package openaicompat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"sort"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	defaultDriverID      = "openaicompat"
	defaultDisplayName   = "OpenAI-Compatible"
	defaultContextWindow = 128000
	maxErrorBodyBytes    = 16 << 10
	maxModelsBodyBytes   = 16 << 20
	maxJSONRespBytes     = 16 << 20
)

// Config configures a generic OpenAI-compatible ports.Driver.
type Config struct {
	// ID overrides the stable driver identifier (defaults to "openaicompat").
	ID string
	// DisplayName overrides the user-facing driver label (defaults to "OpenAI-Compatible").
	DisplayName string
	// BaseURL is the root URL of the OpenAI-compatible endpoint (required), e.g.
	// "http://localhost:11434", "http://localhost:8000/v1", or "https://openrouter.ai/api/v1".
	BaseURL string
	// APIKey optionally provides a bearer token directly. Prefer APIKeyRef + Secrets in production.
	APIKey string
	// APIKeyRef optionally references a secret in Secrets (e.g. "env:OPENROUTER_API_KEY").
	APIKeyRef string
	// Secrets resolves APIKeyRef when set.
	Secrets ports.Secrets
	// Headers optionally attaches static headers (e.g. OpenRouter HTTP-Referer / X-Title).
	Headers map[string]string
	// HTTPClient overrides the underlying *http.Client (defaults to telemetry.NewHTTPClient with no client timeout).
	HTTPClient *http.Client
	// Capabilities overrides the static driver capability advertisement.
	// Setting ToolCalls: false rejects turns with tools using engine.ErrNoToolSupport before streaming.
	Capabilities *ports.EngineCapabilities
	// DefaultContextWindow sets the fallback ContextWindow when /v1/models omits context length (defaults to 128000).
	DefaultContextWindow int
	// Logger optionally receives structured eng.eng_compat lifecycle logs (never logging secrets or content).
	Logger *slog.Logger
}

// Driver implements ports.Driver against any OpenAI-compatible Chat Completions endpoint.
type Driver struct {
	id                 string
	displayName        string
	modelsURL          string
	chatCompletionsURL string
	apiKey             string
	apiKeyRef          string
	secrets            ports.Secrets
	headers            map[string]string
	client             *http.Client
	capabilities       ports.EngineCapabilities
	defaultCtxWindow   int
	logger             *slog.Logger

	mu        sync.RWMutex
	modelCaps map[string]ports.ModelInfo
}

var _ ports.Driver = (*Driver)(nil)

// New constructs a validated OpenAI-compatible Driver.
func New(cfg Config) (*Driver, error) {
	modelsURL, chatURL, err := normalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(cfg.APIKeyRef) != "" && cfg.Secrets == nil && strings.TrimSpace(cfg.APIKey) == "" {
		return nil, fmt.Errorf("openaicompat: secrets store is required when api_key_ref is set")
	}

	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		id = defaultDriverID
	}
	displayName := strings.TrimSpace(cfg.DisplayName)
	if displayName == "" {
		displayName = defaultDisplayName
	}

	caps := ports.EngineCapabilities{
		Streaming:    true,
		ToolCalls:    true,
		Vision:       true,
		Effort:       false,
		SystemPrompt: true,
	}
	if cfg.Capabilities != nil {
		caps = *cfg.Capabilities
	}

	ctxWin := cfg.DefaultContextWindow
	if ctxWin <= 0 {
		ctxWin = defaultContextWindow
	}

	client := cfg.HTTPClient
	if client == nil {
		client = telemetry.NewHTTPClient(telemetry.WithHTTPClientTimeout(0))
	}

	var headers map[string]string
	if len(cfg.Headers) > 0 {
		headers = make(map[string]string, len(cfg.Headers))
		for k, v := range cfg.Headers {
			if tk := strings.TrimSpace(k); tk != "" {
				headers[tk] = v
			}
		}
	}

	return &Driver{
		id:                 id,
		displayName:        displayName,
		modelsURL:          modelsURL,
		chatCompletionsURL: chatURL,
		apiKey:             strings.TrimSpace(cfg.APIKey),
		apiKeyRef:          strings.TrimSpace(cfg.APIKeyRef),
		secrets:            cfg.Secrets,
		headers:            headers,
		client:             client,
		capabilities:       caps,
		defaultCtxWindow:   ctxWin,
		logger:             cfg.Logger,
		modelCaps:          make(map[string]ports.ModelInfo),
	}, nil
}

// Kind returns ports.KindCompat.
func (d *Driver) Kind() ports.Kind {
	return ports.KindCompat
}

// Describe returns static driver metadata, auth fields, and capabilities.
func (d *Driver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          d.id,
		DisplayName: d.displayName,
		Kind:        ports.KindCompat,
		AuthFields: []ports.EngineAuthField{
			{
				Name:        "base_url",
				Label:       "Base URL",
				Secret:      false,
				Required:    true,
				Description: "Root URL of the OpenAI-compatible endpoint (for example http://localhost:11434/v1).",
			},
			{
				Name:        "api_key",
				Label:       "API Key",
				Secret:      true,
				Required:    false,
				Description: "Optional bearer token for authenticated endpoints such as OpenRouter or secured vLLM.",
			},
		},
		Capabilities: d.capabilities,
	}
}

// Models fetches the model list from GET /v1/models and caches per-model capabilities.
func (d *Driver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	apiKey, err := d.resolveAPIKey(ctx)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, d.modelsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("openaicompat: build models request: %s", scrubSensitive(err.Error(), apiKey))
	}
	d.applyHeaders(httpReq, apiKey, "application/json")

	resp, err := d.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("openaicompat: models request failed: %s", scrubSensitive(err.Error(), apiKey))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return nil, mapHTTPError(resp.StatusCode, resp.Header, errBody, apiKey, false)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsBodyBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("openaicompat: read models response: %s", scrubSensitive(err.Error(), apiKey))
	}
	if len(body) > maxModelsBodyBytes {
		return nil, fmt.Errorf("openaicompat: models response exceeded %d bytes", maxModelsBodyBytes)
	}

	var parsed modelListResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("openaicompat: decode models response: %w", err)
	}

	models := make([]ports.ModelInfo, 0, len(parsed.Data))
	capsByID := make(map[string]ports.ModelInfo, len(parsed.Data))
	for _, wm := range parsed.Data {
		info := mapModelInfo(wm, d.capabilities, d.defaultCtxWindow)
		if info.ID == "" {
			continue
		}
		models = append(models, info)
		capsByID[info.ID] = info
	}

	d.mu.Lock()
	maps.Copy(d.modelCaps, capsByID)
	d.mu.Unlock()

	return models, nil
}

// Stream executes one Chat Completions streaming turn against the configured endpoint.
// Stream always closes out before returning whenever out is non-nil.
func (d *Driver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (finalMsg *ports.Message, retErr error) {
	if out != nil {
		defer close(out)
	}

	ctx, span := otel.Tracer(telemetry.InstrumentationName).Start(ctx, "engine.openaicompat.stream",
		trace.WithAttributes(
			attribute.String("engine.driver", d.id),
			attribute.String("engine.kind", string(ports.KindCompat)),
			attribute.String("engine.model", req.Model),
		),
	)
	defer func() {
		if retErr != nil {
			span.SetStatus(codes.Error, classifyOutcome(retErr))
		}
		span.End()
		d.logOutcome(ctx, req.Metadata, retErr)
	}()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if len(req.Tools) > 0 {
		if !d.capabilities.ToolCalls {
			return nil, engine.ErrNoToolSupport
		}
		if info, ok := d.cachedModel(req.Model); ok && !info.ToolCalls {
			return nil, engine.ErrNoToolSupport
		}
	}

	wireReq, err := mapTurnRequest(req)
	if err != nil {
		return nil, err
	}

	payload, err := json.Marshal(wireReq)
	if err != nil {
		return nil, fmt.Errorf("openaicompat: marshal request: %w", err)
	}

	apiKey, err := d.resolveAPIKey(ctx)
	if err != nil {
		return nil, err
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, d.chatCompletionsURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("openaicompat: build chat request: %s", scrubSensitive(err.Error(), apiKey))
	}
	d.applyHeaders(httpReq, apiKey, "text/event-stream")
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := d.client.Do(httpReq)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("openaicompat: stream request failed: %s", scrubSensitive(err.Error(), apiKey))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return nil, mapHTTPError(resp.StatusCode, resp.Header, errBody, apiKey, len(req.Tools) > 0)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "application/json") {
		return d.consumeJSONResponse(ctx, resp.Body, req.Model, out, apiKey)
	}
	return d.consumeSSEStream(ctx, resp.Body, req.Model, out, apiKey)
}

type streamToolCall struct {
	index   int
	id      string
	name    string
	args    strings.Builder
	pending strings.Builder
	started bool
	ended   bool
}

func (d *Driver) consumeSSEStream(
	ctx context.Context,
	body io.Reader,
	reqModel string,
	out chan<- ports.Delta,
	apiKey string,
) (*ports.Message, error) {
	reader := bufio.NewReaderSize(body, 64*1024)

	modelName := reqModel
	var thinkingBuf strings.Builder
	var textBuf strings.Builder
	toolCalls := make(map[int]*streamToolCall)
	var finishReason string
	var usage ports.TokenUsage
	hasUsage := false
	chunkCount := 0

	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if trimmed != "" && !strings.HasPrefix(trimmed, ":") && strings.HasPrefix(trimmed, "data:") {
				data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if data == "[DONE]" {
					break
				}
				if data != "" {
					var chunk chatCompletionChunk
					if err := json.Unmarshal([]byte(data), &chunk); err != nil {
						return nil, fmt.Errorf("openaicompat: decode sse chunk: %w", err)
					}
					chunkCount++
					if chunk.Model != "" {
						modelName = chunk.Model
					}
					if chunk.Usage != nil {
						usage = mapUsage(chunk.Usage)
						hasUsage = true
					}
					for _, choice := range chunk.Choices {
						if choice.FinishReason != nil && *choice.FinishReason != "" {
							finishReason = *choice.FinishReason
						}
						reasoning := choice.Delta.ReasoningContent
						if reasoning == "" {
							reasoning = choice.Delta.Reasoning
						}
						if reasoning != "" {
							thinkingBuf.WriteString(reasoning)
							if err := emitDelta(ctx, out, ports.Delta{
								Kind: ports.DeltaThinking,
								Text: reasoning,
							}); err != nil {
								return nil, err
							}
						}
						if choice.Delta.Content != "" {
							textBuf.WriteString(choice.Delta.Content)
							if err := emitDelta(ctx, out, ports.Delta{
								Kind: ports.DeltaText,
								Text: choice.Delta.Content,
							}); err != nil {
								return nil, err
							}
						}
						for _, tc := range choice.Delta.ToolCalls {
							if err := handleToolCallDelta(ctx, out, toolCalls, tc); err != nil {
								return nil, err
							}
						}
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("openaicompat: read sse stream: %s", scrubSensitive(readErr.Error(), apiKey))
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if chunkCount == 0 {
		return nil, fmt.Errorf("openaicompat: empty sse stream")
	}

	return finalizeMessage(ctx, out, modelName, thinkingBuf.String(), textBuf.String(), toolCalls, finishReason, usage, hasUsage)
}

func handleToolCallDelta(
	ctx context.Context,
	out chan<- ports.Delta,
	toolCalls map[int]*streamToolCall,
	tc wireToolCallDelta,
) error {
	st, ok := toolCalls[tc.Index]
	if !ok {
		st = &streamToolCall{index: tc.Index}
		toolCalls[tc.Index] = st
	}
	if tc.ID != "" && st.id == "" {
		st.id = tc.ID
	}
	if tc.Function != nil && tc.Function.Name != "" && st.name == "" {
		st.name = tc.Function.Name
	}

	if !st.started && st.name != "" {
		if st.id == "" {
			st.id = fmt.Sprintf("call_%d", tc.Index+1)
		}
		if err := emitDelta(ctx, out, ports.Delta{
			Kind:       ports.DeltaToolCallStart,
			Index:      st.index,
			ToolCallID: st.id,
			ToolName:   st.name,
		}); err != nil {
			return err
		}
		st.started = true
		if st.pending.Len() > 0 {
			buffered := st.pending.String()
			st.pending.Reset()
			st.args.WriteString(buffered)
			if err := emitDelta(ctx, out, ports.Delta{
				Kind:           ports.DeltaToolCallArgs,
				Index:          st.index,
				ToolCallID:     st.id,
				ToolName:       st.name,
				ArgumentsDelta: buffered,
			}); err != nil {
				return err
			}
		}
	}

	if tc.Function != nil && tc.Function.Arguments != "" {
		if !st.started {
			st.pending.WriteString(tc.Function.Arguments)
			return nil
		}
		st.args.WriteString(tc.Function.Arguments)
		if err := emitDelta(ctx, out, ports.Delta{
			Kind:           ports.DeltaToolCallArgs,
			Index:          st.index,
			ToolCallID:     st.id,
			ToolName:       st.name,
			ArgumentsDelta: tc.Function.Arguments,
		}); err != nil {
			return err
		}
	}
	return nil
}

func finalizeMessage(
	ctx context.Context,
	out chan<- ports.Delta,
	modelName string,
	thinking string,
	text string,
	toolCalls map[int]*streamToolCall,
	finishReason string,
	usage ports.TokenUsage,
	hasUsage bool,
) (*ports.Message, error) {
	blocks := make([]ports.ContentBlock, 0, 2+len(toolCalls))
	if thinking != "" {
		blocks = append(blocks, ports.ContentBlock{
			Kind: ports.BlockKindThinking,
			Text: thinking,
		})
	}
	if text != "" {
		blocks = append(blocks, ports.TextBlock(text))
	}

	indices := make([]int, 0, len(toolCalls))
	for idx := range toolCalls {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	for _, idx := range indices {
		st := toolCalls[idx]
		if st.id == "" {
			st.id = fmt.Sprintf("call_%d", st.index+1)
		}
		if !st.started {
			if err := emitDelta(ctx, out, ports.Delta{
				Kind:       ports.DeltaToolCallStart,
				Index:      st.index,
				ToolCallID: st.id,
				ToolName:   st.name,
			}); err != nil {
				return nil, err
			}
			st.started = true
			if st.pending.Len() > 0 {
				buffered := st.pending.String()
				st.pending.Reset()
				st.args.WriteString(buffered)
				if err := emitDelta(ctx, out, ports.Delta{
					Kind:           ports.DeltaToolCallArgs,
					Index:          st.index,
					ToolCallID:     st.id,
					ToolName:       st.name,
					ArgumentsDelta: buffered,
				}); err != nil {
					return nil, err
				}
			}
		}

		rawArgs := strings.TrimSpace(st.args.String())
		if rawArgs == "" {
			rawArgs = "{}"
			if err := emitDelta(ctx, out, ports.Delta{
				Kind:           ports.DeltaToolCallArgs,
				Index:          st.index,
				ToolCallID:     st.id,
				ToolName:       st.name,
				ArgumentsDelta: rawArgs,
			}); err != nil {
				return nil, err
			}
		}
		if !json.Valid([]byte(rawArgs)) {
			return nil, fmt.Errorf("openaicompat: tool call %q produced invalid JSON arguments", st.name)
		}

		if !st.ended {
			if err := emitDelta(ctx, out, ports.Delta{
				Kind:       ports.DeltaToolCallEnd,
				Index:      st.index,
				ToolCallID: st.id,
				ToolName:   st.name,
			}); err != nil {
				return nil, err
			}
			st.ended = true
		}

		blocks = append(blocks, ports.ToolCallBlock(ports.ToolCall{
			ID:        st.id,
			Name:      st.name,
			Arguments: json.RawMessage(rawArgs),
		}))
	}

	if hasUsage {
		usageCopy := usage
		if err := emitDelta(ctx, out, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &usageCopy,
		}); err != nil {
			return nil, err
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		Usage:      usage,
		StopReason: mapFinishReason(finishReason, len(toolCalls) > 0),
		Model:      modelName,
	}, nil
}

func (d *Driver) consumeJSONResponse(
	ctx context.Context,
	body io.Reader,
	reqModel string,
	out chan<- ports.Delta,
	apiKey string,
) (*ports.Message, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxJSONRespBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("openaicompat: read json response: %s", scrubSensitive(err.Error(), apiKey))
	}
	if len(raw) > maxJSONRespBytes {
		return nil, fmt.Errorf("openaicompat: json response exceeded %d bytes", maxJSONRespBytes)
	}

	var parsed chatCompletionResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("openaicompat: decode json response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return nil, fmt.Errorf("openaicompat: response contained no choices")
	}

	choice := parsed.Choices[0]
	modelName := parsed.Model
	if modelName == "" {
		modelName = reqModel
	}

	reasoning := choice.Message.ReasoningContent
	if reasoning == "" {
		reasoning = choice.Message.Reasoning
	}
	if reasoning != "" {
		if err := emitDelta(ctx, out, ports.Delta{Kind: ports.DeltaThinking, Text: reasoning}); err != nil {
			return nil, err
		}
	}

	text := ""
	if choice.Message.Content != nil {
		text = *choice.Message.Content
	}
	if text != "" {
		if err := emitDelta(ctx, out, ports.Delta{Kind: ports.DeltaText, Text: text}); err != nil {
			return nil, err
		}
	}

	toolCalls := make(map[int]*streamToolCall, len(choice.Message.ToolCalls))
	for i, tc := range choice.Message.ToolCalls {
		if err := handleToolCallDelta(ctx, out, toolCalls, wireToolCallDelta{
			Index: i,
			ID:    tc.ID,
			Type:  tc.Type,
			Function: &wireFunctionDelta{
				Name:      tc.Function.Name,
				Arguments: tc.Function.Arguments,
			},
		}); err != nil {
			return nil, err
		}
	}

	usage := mapUsage(parsed.Usage)
	return finalizeMessage(ctx, out, modelName, reasoning, text, toolCalls, choice.FinishReason, usage, parsed.Usage != nil)
}

func (d *Driver) cachedModel(modelID string) (ports.ModelInfo, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	info, ok := d.modelCaps[modelID]
	return info, ok
}

func (d *Driver) resolveAPIKey(ctx context.Context) (string, error) {
	if d.apiKey != "" {
		return d.apiKey, nil
	}
	if d.apiKeyRef == "" {
		return "", nil
	}
	val, err := d.secrets.Get(ctx, d.apiKeyRef)
	if err != nil {
		return "", fmt.Errorf("openaicompat: resolve api_key secret: %w", err)
	}
	return strings.TrimSpace(val), nil
}

func (d *Driver) applyHeaders(req *http.Request, apiKey, accept string) {
	for k, v := range d.headers {
		req.Header.Set(k, v)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

func (d *Driver) logOutcome(ctx context.Context, meta map[string]string, err error) {
	if d.logger == nil {
		return
	}
	outcome := classifyOutcome(err)
	level := slog.LevelInfo
	if err != nil {
		level = slog.LevelWarn
	}
	d.logger.LogAttrs(ctx, level, "eng.eng_compat",
		slog.String("account_id", meta["account_id"]),
		slog.String("bot_id", meta["bot_id"]),
		slog.String("run_id", meta["run_id"]),
		slog.String("outcome", outcome),
	)
}

func classifyOutcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, engine.ErrAuth):
		return "auth_error"
	case errors.Is(err, engine.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, engine.ErrNoToolSupport):
		return "no_tool_support"
	case errors.Is(err, engine.ErrNoCredit):
		return "no_credit"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	default:
		return "error"
	}
}

func mapHTTPError(status int, header http.Header, body []byte, apiKey string, hasTools bool) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return engine.ErrAuth
	case http.StatusPaymentRequired:
		return engine.ErrNoCredit
	case http.StatusTooManyRequests:
		return &engine.RateLimitError{
			RetryAfter: parseRetryAfter(header),
			Message:    extractErrorMessage(body, apiKey),
		}
	}
	if hasTools && isNoToolSupportError(status, body) {
		return engine.ErrNoToolSupport
	}
	msg := extractErrorMessage(body, apiKey)
	if msg == "" {
		return fmt.Errorf("openaicompat: upstream returned HTTP %d", status)
	}
	return fmt.Errorf("openaicompat: upstream returned HTTP %d: %s", status, msg)
}

func emitDelta(ctx context.Context, out chan<- ports.Delta, d ports.Delta) error {
	if out == nil {
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case out <- d:
		return nil
	}
}
