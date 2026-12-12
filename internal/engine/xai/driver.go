package xai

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
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/engine/openaicompat"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	maxErrorBodyBytes = 16 << 10
	maxJSONRespBytes  = 16 << 20
	logEventName      = "eng.cap_eng_grok"
)

// Config configures the first-class xAI (Grok) ports.Driver.
type Config struct {
	// BaseURL overrides DefaultBaseURL ("https://api.x.ai/v1"). When empty,
	// XAI_BASE_URL from the process environment is checked before falling back
	// to DefaultBaseURL.
	BaseURL string
	// APIKey optionally supplies the bearer token directly (prefer APIKeyRef +
	// Secrets in production).
	APIKey string
	// APIKeyRef references a secret in Secrets (defaults to "env:XAI_API_KEY"
	// when Secrets is non-nil and APIKey is empty).
	APIKeyRef string
	// Secrets resolves APIKeyRef on demand.
	Secrets ports.Secrets
	// Headers attaches optional static HTTP headers (never logged).
	Headers map[string]string
	// HTTPClient overrides the underlying *http.Client (defaults to
	// telemetry.NewHTTPClient with no request timeout so long SSE streams never abort).
	HTTPClient *http.Client
	// Logger optionally receives structured eng.cap_eng_grok lifecycle logs
	// (never logging secrets, API keys, or message content).
	Logger *slog.Logger
	// Clock optionally overrides time.Now for Retry-After HTTP-date parsing.
	Clock func() time.Time
}

// Driver implements ports.Driver against xAI's Grok API (https://api.x.ai/v1
// or a configured fake/override base URL). It wraps internal/engine/openaicompat
// for /v1/models discovery and enriches results with the curated Grok catalog.
type Driver struct {
	baseURL            string
	chatCompletionsURL string
	apiKey             string
	apiKeyRef          string
	secrets            ports.Secrets
	headers            map[string]string
	client             *http.Client
	compat             *openaicompat.Driver
	logger             *slog.Logger
	now                func() time.Time
}

var _ ports.Driver = (*Driver)(nil)

// New constructs a validated xAI Grok Driver.
func New(cfg Config) (*Driver, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = strings.TrimSpace(os.Getenv(BaseURLEnvVar))
	}
	if rawBase == "" {
		rawBase = DefaultBaseURL
	}

	normalizedBase, chatURL, err := normalizeBaseURL(rawBase)
	if err != nil {
		return nil, err
	}

	apiKey := strings.TrimSpace(cfg.APIKey)
	apiKeyRef := strings.TrimSpace(cfg.APIKeyRef)
	if apiKey == "" && apiKeyRef == "" && cfg.Secrets != nil {
		apiKeyRef = DefaultAPIKeyRef
	}
	if apiKeyRef != "" && cfg.Secrets == nil {
		return nil, fmt.Errorf("xai: Secrets is required when APIKeyRef is set")
	}

	client := cfg.HTTPClient
	if client == nil {
		client = telemetry.NewHTTPClient(telemetry.WithHTTPClientTimeout(0))
	}

	var hdrs map[string]string
	if len(cfg.Headers) > 0 {
		hdrs = maps.Clone(cfg.Headers)
	}

	compatDriver, err := openaicompat.New(openaicompat.Config{
		ID:          DriverID,
		DisplayName: DisplayName,
		BaseURL:     normalizedBase,
		APIKey:      apiKey,
		APIKeyRef:   apiKeyRef,
		Secrets:     cfg.Secrets,
		Headers:     hdrs,
		HTTPClient:  client,
		Capabilities: &ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			Vision:       true,
			Effort:       true,
			SystemPrompt: true,
		},
		DefaultContextWindow: defaultUnknownContextWindow,
	})
	if err != nil {
		return nil, fmt.Errorf("xai: init compat discovery client: %w", err)
	}

	nowFn := cfg.Clock
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Driver{
		baseURL:            normalizedBase,
		chatCompletionsURL: chatURL,
		apiKey:             apiKey,
		apiKeyRef:          apiKeyRef,
		secrets:            cfg.Secrets,
		headers:            hdrs,
		client:             client,
		compat:             compatDriver,
		logger:             cfg.Logger,
		now:                nowFn,
	}, nil
}

func normalizeBaseURL(raw string) (baseURL, chatURL string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("xai: BaseURL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", "", fmt.Errorf("xai: invalid BaseURL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", fmt.Errorf("xai: BaseURL scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return "", "", fmt.Errorf("xai: BaseURL host is required")
	}

	p := strings.TrimRight(u.Path, "/")
	if strings.HasSuffix(p, "/chat/completions") {
		p = strings.TrimSuffix(p, "/chat/completions")
	}
	basePath := p
	if !strings.HasSuffix(basePath, "/v1") {
		basePath += "/v1"
	}

	baseU := *u
	baseU.Path = basePath

	chatU := *u
	chatU.Path = basePath + "/chat/completions"

	return baseU.String(), chatU.String(), nil
}

// Kind returns ports.KindAPI because xAI Grok is a first-class cloud API driver.
func (d *Driver) Kind() ports.Kind { return ports.KindAPI }

// Describe returns static metadata, capabilities, and credential requirements.
func (d *Driver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          DriverID,
		DisplayName: DisplayName,
		Kind:        ports.KindAPI,
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			Vision:       true,
			Effort:       true,
			SystemPrompt: true,
		},
		AuthFields: defaultAuthFields(),
	}
}

func defaultAuthFields() []ports.EngineAuthField {
	return []ports.EngineAuthField{
		{
			Name:     "api_key",
			Label:    "xAI API Key",
			Secret:   true,
			Required: true,
			EnvVar:   APIKeyEnvVar,
		},
		{
			Name:     "base_url",
			Label:    "Base URL",
			Secret:   false,
			Required: false,
			EnvVar:   BaseURLEnvVar,
		},
	}
}

func (d *Driver) resolveAPIKey(ctx context.Context) (string, error) {
	if d.apiKey != "" {
		return d.apiKey, nil
	}
	if d.apiKeyRef != "" && d.secrets != nil {
		val, err := d.secrets.Get(ctx, d.apiKeyRef)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return "", err
			}
			return "", fmt.Errorf("xai: resolve %s: %w", APIKeyEnvVar, engine.ErrAuth)
		}
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			return "", fmt.Errorf("xai: %s is empty: %w", APIKeyEnvVar, engine.ErrAuth)
		}
		return trimmed, nil
	}
	return "", fmt.Errorf("xai: %s is required: %w", APIKeyEnvVar, engine.ErrAuth)
}

func (d *Driver) logOutcome(ctx context.Context, meta map[string]string, outcome string) {
	if d.logger == nil {
		return
	}
	var accountID, botID, runID string
	if meta != nil {
		accountID = meta["account_id"]
		botID = meta["bot_id"]
		runID = meta["run_id"]
	}
	d.logger.InfoContext(ctx, logEventName,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

// Models queries GET /v1/models via the wrapped openaicompat client and merges
// discovered models with the curated xAI Grok catalog.
func (d *Driver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	tracer := otel.Tracer("hugo/internal/engine/xai")
	ctx, span := tracer.Start(ctx, "engine.xai.models",
		trace.WithAttributes(attribute.String("engine.id", DriverID)),
	)
	defer span.End()

	if _, err := d.resolveAPIKey(ctx); err != nil {
		span.SetStatus(codes.Error, "missing_api_key")
		d.logOutcome(ctx, nil, "auth_error")
		return nil, err
	}

	discovered, err := d.compat.Models(ctx)
	if err != nil {
		span.SetStatus(codes.Error, "models_fetch_failed")
		outcome := "error"
		if isAuthError(err) {
			outcome = "auth_error"
		} else if errors.Is(err, engine.ErrRateLimited) {
			outcome = "rate_limited"
		}
		d.logOutcome(ctx, nil, outcome)
		return nil, err
	}

	merged := MergeDiscovered(discovered)
	span.SetAttributes(attribute.Int("engine.models.count", len(merged)))
	d.logOutcome(ctx, nil, "models_ok")
	return merged, nil
}

// Stream sends a Chat Completions turn to xAI, emits incremental ports.Delta
// frames on out (including DeltaThinking from reasoning_content before text and
// tool calls), and always closes out before returning.
func (d *Driver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (retMsg *ports.Message, retErr error) {
	if out != nil {
		defer close(out)
	}

	modelID := NormalizeModelID(req.Model)
	tracer := otel.Tracer("hugo/internal/engine/xai")
	ctx, span := tracer.Start(ctx, "engine.xai.stream",
		trace.WithAttributes(
			attribute.String("engine.id", DriverID),
			attribute.String("engine.kind", string(ports.KindAPI)),
			attribute.String("gen_ai.request.model", modelID),
		),
	)
	defer func() {
		if retErr != nil {
			span.SetStatus(codes.Error, "stream_failed")
			outcome := "error"
			switch {
			case errors.Is(retErr, context.Canceled), errors.Is(retErr, context.DeadlineExceeded):
				outcome = "canceled"
			case errors.Is(retErr, engine.ErrAuth):
				outcome = "auth_error"
			case errors.Is(retErr, engine.ErrRateLimited):
				outcome = "rate_limited"
			case errors.Is(retErr, engine.ErrNoCredit):
				outcome = "no_credit"
			}
			d.logOutcome(ctx, req.Metadata, outcome)
			return
		}
		d.logOutcome(ctx, req.Metadata, "ok")
	}()
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	apiKey, err := d.resolveAPIKey(ctx)
	if err != nil {
		return nil, err
	}

	wireReq, err := mapTurnRequest(req, true)
	if err != nil {
		return nil, err
	}

	payload, err := json.Marshal(wireReq)
	if err != nil {
		return nil, fmt.Errorf("xai: marshal request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, d.chatCompletionsURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("xai: build request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream, application/json")
	httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	for k, v := range d.headers {
		httpReq.Header.Set(k, v)
	}

	resp, err := d.client.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("xai: post chat completions: %s", scrubSensitive(err.Error(), apiKey))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		return nil, classifyHTTPError(resp.StatusCode, resp.Header, body, apiKey, d.now())
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		msg, reasoningTok, err := d.consumeJSONResponse(ctx, modelID, resp.Body, out, apiKey)
		if err != nil {
			return nil, err
		}
		recordUsageAttrs(span, msg.Usage, reasoningTok)
		return msg, nil
	}

	msg, reasoningTok, err := d.consumeSSEStream(ctx, modelID, resp.Body, out, apiKey)
	if err != nil {
		return nil, err
	}
	recordUsageAttrs(span, msg.Usage, reasoningTok)
	return msg, nil
}

func recordUsageAttrs(span trace.Span, usage ports.TokenUsage, reasoningTokens int) {
	span.SetAttributes(
		attribute.Int("gen_ai.usage.input_tokens", usage.InputTokens),
		attribute.Int("gen_ai.usage.output_tokens", usage.OutputTokens),
		attribute.Int("gen_ai.usage.cache_read_tokens", usage.CacheReadTokens),
		attribute.Int("gen_ai.usage.reasoning_tokens", reasoningTokens),
		attribute.Int("gen_ai.usage.total_tokens", usage.TotalTokens),
	)
}

func sendDelta(ctx context.Context, out chan<- ports.Delta, delta ports.Delta) error {
	if out == nil {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case out <- delta:
		return nil
	}
}

func (d *Driver) consumeJSONResponse(ctx context.Context, modelID string, body io.Reader, out chan<- ports.Delta, apiKey string) (*ports.Message, int, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxJSONRespBytes))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, 0, ctxErr
		}
		return nil, 0, fmt.Errorf("xai: read json response: %s", scrubSensitive(err.Error(), apiKey))
	}

	var resp wireChatResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, 0, fmt.Errorf("xai: decode json response: %w", err)
	}
	if resp.Error != nil {
		return nil, 0, fmt.Errorf("xai: api error: %s", scrubSensitive(resp.Error.Message, apiKey))
	}
	if len(resp.Choices) == 0 {
		return nil, 0, fmt.Errorf("xai: response contained no choices")
	}

	if resp.Model != "" {
		modelID = resp.Model
	}
	acc := newStreamAccumulator(modelID)
	choice := resp.Choices[0]
	if choice.FinishReason != "" {
		acc.finishRaw = choice.FinishReason
	}

	if choice.Message.ReasoningContent != "" {
		acc.thinking.WriteString(choice.Message.ReasoningContent)
		if err := sendDelta(ctx, out, ports.Delta{
			Kind: ports.DeltaThinking,
			Text: choice.Message.ReasoningContent,
		}); err != nil {
			return nil, 0, err
		}
	}

	if choice.Message.Content != "" {
		acc.text.WriteString(choice.Message.Content)
		if err := sendDelta(ctx, out, ports.Delta{
			Kind: ports.DeltaText,
			Text: choice.Message.Content,
		}); err != nil {
			return nil, 0, err
		}
	}

	for i, tc := range choice.Message.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", i)
		}
		tb := &toolCallBuilder{
			index:   i,
			id:      id,
			name:    tc.Function.Name,
			started: true,
			ended:   true,
		}
		tb.args.WriteString(tc.Function.Arguments)
		acc.toolCalls[i] = tb

		if err := sendDelta(ctx, out, ports.Delta{
			Kind:       ports.DeltaToolCallStart,
			Index:      i,
			ToolCallID: id,
			ToolName:   tc.Function.Name,
		}); err != nil {
			return nil, 0, err
		}
		if tc.Function.Arguments != "" {
			if err := sendDelta(ctx, out, ports.Delta{
				Kind:           ports.DeltaToolCallArgs,
				Index:          i,
				ToolCallID:     id,
				ToolName:       tc.Function.Name,
				ArgumentsDelta: tc.Function.Arguments,
			}); err != nil {
				return nil, 0, err
			}
		}
		if err := sendDelta(ctx, out, ports.Delta{
			Kind:       ports.DeltaToolCallEnd,
			Index:      i,
			ToolCallID: id,
			ToolName:   tc.Function.Name,
		}); err != nil {
			return nil, 0, err
		}
	}

	if resp.Usage != nil {
		acc.usage = mapUsage(resp.Usage)
		u := acc.usage.Usage
		if err := sendDelta(ctx, out, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &u,
		}); err != nil {
			return nil, 0, err
		}
	}

	return acc.buildMessage(), acc.usage.ReasoningTokens, nil
}

func (d *Driver) consumeSSEStream(ctx context.Context, modelID string, body io.Reader, out chan<- ports.Delta, apiKey string) (*ports.Message, int, error) {
	reader := bufio.NewReaderSize(body, 64*1024)
	acc := newStreamAccumulator(modelID)
	var (
		dataLines  []string
		usageSent  bool
		doneStream bool
	)

	flushEvent := func() error {
		if len(dataLines) == 0 {
			return nil
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		if payload == "" {
			return nil
		}
		if payload == "[DONE]" {
			doneStream = true
			return nil
		}

		var chunk wireStreamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			return fmt.Errorf("xai: decode sse chunk: %w", err)
		}
		if chunk.Error != nil {
			return fmt.Errorf("xai: stream error: %s", scrubSensitive(chunk.Error.Message, apiKey))
		}
		if chunk.Model != "" {
			acc.model = chunk.Model
		}

		for _, ch := range chunk.Choices {
			if ch.Delta.ReasoningContent != "" {
				acc.thinking.WriteString(ch.Delta.ReasoningContent)
				if err := sendDelta(ctx, out, ports.Delta{
					Kind: ports.DeltaThinking,
					Text: ch.Delta.ReasoningContent,
				}); err != nil {
					return err
				}
			}

			if ch.Delta.Content != "" {
				acc.text.WriteString(ch.Delta.Content)
				if err := sendDelta(ctx, out, ports.Delta{
					Kind: ports.DeltaText,
					Text: ch.Delta.Content,
				}); err != nil {
					return err
				}
			}

			for i, tc := range ch.Delta.ToolCalls {
				idx := i
				if tc.Index != nil {
					idx = *tc.Index
				}
				tb, exists := acc.toolCalls[idx]
				if !exists {
					id := tc.ID
					if id == "" {
						id = fmt.Sprintf("call_%d", idx)
					}
					tb = &toolCallBuilder{
						index: idx,
						id:    id,
						name:  tc.Function.Name,
					}
					acc.toolCalls[idx] = tb
				} else {
					if tc.ID != "" && tb.id == "" {
						tb.id = tc.ID
					}
					if tc.Function.Name != "" && tb.name == "" {
						tb.name = tc.Function.Name
					}
				}

				if !tb.started && (tb.name != "" || tc.ID != "") {
					tb.started = true
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:       ports.DeltaToolCallStart,
						Index:      tb.index,
						ToolCallID: tb.id,
						ToolName:   tb.name,
					}); err != nil {
						return err
					}
				}

				if tc.Function.Arguments != "" {
					if !tb.started {
						tb.started = true
						if err := sendDelta(ctx, out, ports.Delta{
							Kind:       ports.DeltaToolCallStart,
							Index:      tb.index,
							ToolCallID: tb.id,
							ToolName:   tb.name,
						}); err != nil {
							return err
						}
					}
					tb.args.WriteString(tc.Function.Arguments)
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:           ports.DeltaToolCallArgs,
						Index:          tb.index,
						ToolCallID:     tb.id,
						ToolName:       tb.name,
						ArgumentsDelta: tc.Function.Arguments,
					}); err != nil {
						return err
					}
				}
			}

			if ch.FinishReason != nil && *ch.FinishReason != "" {
				acc.finishRaw = *ch.FinishReason
			}
		}

		if chunk.Usage != nil {
			acc.usage = mapUsage(chunk.Usage)
			u := acc.usage.Usage
			usageSent = true
			if err := sendDelta(ctx, out, ports.Delta{
				Kind:  ports.DeltaUsage,
				Usage: &u,
			}); err != nil {
				return err
			}
		}

		return nil
	}

	for !doneStream {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			switch {
			case trimmed == "":
				if ferr := flushEvent(); ferr != nil {
					return nil, 0, ferr
				}
			case strings.HasPrefix(trimmed, ":"):
				// SSE comment / keepalive frame.
			case strings.HasPrefix(trimmed, "data:"):
				dataLines = append(dataLines, strings.TrimPrefix(strings.TrimPrefix(trimmed, "data:"), " "))
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				if ferr := flushEvent(); ferr != nil {
					return nil, 0, ferr
				}
				break
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, 0, ctxErr
			}
			return nil, 0, fmt.Errorf("xai: read sse stream: %s", scrubSensitive(err.Error(), apiKey))
		}
	}

	for _, tb := range acc.orderedToolCalls() {
		if tb.started && !tb.ended {
			tb.ended = true
			if err := sendDelta(ctx, out, ports.Delta{
				Kind:       ports.DeltaToolCallEnd,
				Index:      tb.index,
				ToolCallID: tb.id,
				ToolName:   tb.name,
			}); err != nil {
				return nil, 0, err
			}
		}
	}

	if !usageSent && acc.usage.Usage.TotalTokens > 0 {
		u := acc.usage.Usage
		if err := sendDelta(ctx, out, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &u,
		}); err != nil {
			return nil, 0, err
		}
	}

	return acc.buildMessage(), acc.usage.ReasoningTokens, nil
}

// DefaultEngineConfig returns the canonical ENG-CATALOG EngineConfig for xAI.
// Optional overrides (such as a custom base URL for /fake/xai) can be supplied
// via settings["base_url"] or XAI_BASE_URL.
func DefaultEngineConfig(settings map[string]string) registry.EngineConfig {
	cfg := registry.EngineConfig{
		ID:          DriverID,
		DriverName:  DriverID,
		DisplayName: DisplayName,
		Kind:        ports.KindAPI,
		AuthFields:  defaultAuthFields(),
		SecretRefs: map[string]string{
			"api_key": DefaultAPIKeyRef,
		},
	}
	if len(settings) > 0 {
		cfg.Settings = maps.Clone(settings)
	}
	return cfg
}

// FactoryOption customizes drivers built by Factory / Register.
type FactoryOption func(*factoryOpts)

type factoryOpts struct {
	httpClient *http.Client
	logger     *slog.Logger
	clock      func() time.Time
}

// WithFactoryHTTPClient overrides the HTTP client used by drivers created via Factory.
func WithFactoryHTTPClient(c *http.Client) FactoryOption {
	return func(o *factoryOpts) { o.httpClient = c }
}

// WithFactoryLogger attaches an slog.Logger to drivers created via Factory.
func WithFactoryLogger(l *slog.Logger) FactoryOption {
	return func(o *factoryOpts) { o.logger = l }
}

// WithFactoryClock overrides time.Now on drivers created via Factory.
func WithFactoryClock(fn func() time.Time) FactoryOption {
	return func(o *factoryOpts) { o.clock = fn }
}

// Factory builds an ENG-CATALOG registry.DriverFactory for the "xai" driver.
func Factory(opts ...FactoryOption) registry.DriverFactory {
	var fo factoryOpts
	for _, opt := range opts {
		if opt != nil {
			opt(&fo)
		}
	}
	return func(_ context.Context, cfg registry.EngineConfig, resolvedSecrets map[string]string) (ports.Driver, error) {
		apiKey := strings.TrimSpace(resolvedSecrets["api_key"])
		if apiKey == "" {
			return nil, fmt.Errorf("xai: %s is required: %w", APIKeyEnvVar, engine.ErrAuth)
		}
		var baseURL string
		if cfg.Settings != nil {
			baseURL = strings.TrimSpace(cfg.Settings["base_url"])
		}
		return New(Config{
			BaseURL:    baseURL,
			APIKey:     apiKey,
			HTTPClient: fo.httpClient,
			Logger:     fo.logger,
			Clock:      fo.clock,
		})
	}
}

// Register registers the "xai" driver factory with an ENG-CATALOG Registry.
func Register(reg *registry.Registry, opts ...FactoryOption) error {
	if reg == nil {
		return fmt.Errorf("xai: registry is required")
	}
	return reg.RegisterFactory(DriverID, Factory(opts...))
}

var (
	appRegMu sync.RWMutex
	appRegs  = make(map[*app.App]*registry.Registry)
)

// Wire registers the first-class xAI Grok engine driver and default config on
// hugod's application lifecycle (cmd/hugod/wire.go). Missing XAI_API_KEY leaves
// the engine cleanly in StatusUnavailable / ReasonNoKey with zero network calls.
func Wire(a *app.App) error {
	if a == nil {
		return fmt.Errorf("xai: app is nil")
	}
	reg := registry.New(
		registry.WithSecrets(a.Secrets),
		registry.WithClock(a.Clock),
		registry.WithLogger(a.Logger),
		registry.WithFactory(DriverID, Factory(WithFactoryLogger(a.Logger))),
	)
	if err := reg.LoadConfigs(context.Background(), []registry.EngineConfig{DefaultEngineConfig(nil)}); err != nil {
		return fmt.Errorf("xai: load engine config: %w", err)
	}

	appRegMu.Lock()
	appRegs[a] = reg
	appRegMu.Unlock()

	a.AddCloseHook(func(context.Context) error {
		appRegMu.Lock()
		delete(appRegs, a)
		appRegMu.Unlock()
		return nil
	})
	return nil
}

// RegistryFromApp returns the ENG-CATALOG registry wired onto a by Wire, or nil.
func RegistryFromApp(a *app.App) *registry.Registry {
	appRegMu.RLock()
	defer appRegMu.RUnlock()
	return appRegs[a]
}
