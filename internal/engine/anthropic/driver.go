// Package anthropic implements ports.Driver for the Anthropic Messages API
// using the official anthropic-sdk-go client with credentials sourced strictly
// from ports.Secrets.
package anthropic

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	sdk "github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	// DriverID is the canonical engine descriptor identifier for Anthropic.
	DriverID = "anthropic"

	// DefaultSecretRef is the default ports.Secrets reference for the user's
	// Anthropic API key.
	DefaultSecretRef = "keychain:engine/anthropic/api_key"

	instrumentationName = "github.com/hugo-ai/hugo/internal/engine/anthropic"
	defaultContextWin   = 200000
)

var defaultCatalog = []ports.ModelInfo{
	{
		ID:            "claude-sonnet-4-5-20250929",
		DisplayName:   "Claude Sonnet 4.5",
		Vision:        true,
		ToolCalls:     true,
		ContextWindow: 200000,
		InputPerMTok:  3.00,
		OutputPerMTok: 15.00,
	},
	{
		ID:            "claude-haiku-4-5-20251001",
		DisplayName:   "Claude Haiku 4.5",
		Vision:        true,
		ToolCalls:     true,
		ContextWindow: 200000,
		InputPerMTok:  1.00,
		OutputPerMTok: 5.00,
	},
	{
		ID:            "claude-opus-4-1-20250805",
		DisplayName:   "Claude Opus 4.1",
		Vision:        true,
		ToolCalls:     true,
		ContextWindow: 200000,
		InputPerMTok:  15.00,
		OutputPerMTok: 75.00,
	},
}

// Config configures an Anthropic API engine Driver.
type Config struct {
	// Secrets supplies the Anthropic API key at request time (required).
	Secrets ports.Secrets

	// SecretRef is the ports.Secrets locator for the API key
	// (defaults to DefaultSecretRef).
	SecretRef string

	// BaseURL optionally overrides the Anthropic API base URL (used for
	// recorded-HTTP tests and custom proxies).
	BaseURL string

	// HTTPClient optionally overrides the underlying HTTP client.
	HTTPClient *http.Client

	// Logger receives structured eng.eng_anthropic events (defaults to a
	// HUGO telemetry JSON logger).
	Logger *slog.Logger

	// MaxRetries configures SDK retry attempts (default 0 so callers receive
	// deterministic engine.RateLimitError with Retry-After).
	MaxRetries int

	// StaticModels optionally overrides the fallback and enrichment model catalog.
	StaticModels []ports.ModelInfo
}

// Driver implements ports.Driver against the Anthropic Messages API.
type Driver struct {
	secrets      ports.Secrets
	secretRef    string
	baseURL      string
	httpClient   *http.Client
	logger       *slog.Logger
	maxRetries   int
	staticModels []ports.ModelInfo
}

var _ ports.Driver = (*Driver)(nil)

// New constructs an Anthropic API ports.Driver.
func New(cfg Config) (*Driver, error) {
	if cfg.Secrets == nil {
		return nil, fmt.Errorf("%w: secrets port must not be nil", ports.ErrInvalidInput)
	}
	secretRef := strings.TrimSpace(cfg.SecretRef)
	if secretRef == "" {
		secretRef = DefaultSecretRef
	}
	if _, err := ports.ParseSecretRef(secretRef); err != nil {
		return nil, err
	}
	if cfg.MaxRetries < 0 {
		return nil, fmt.Errorf("%w: max_retries must be >= 0", ports.ErrInvalidInput)
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger("hugod", telemetry.WithDisableOTelLogBridge())
	}

	catalog := defaultCatalog
	if len(cfg.StaticModels) > 0 {
		catalog = cfg.StaticModels
	}
	copiedCatalog := make([]ports.ModelInfo, len(catalog))
	copy(copiedCatalog, catalog)

	return &Driver{
		secrets:      cfg.Secrets,
		secretRef:    secretRef,
		baseURL:      strings.TrimSpace(cfg.BaseURL),
		httpClient:   cfg.HTTPClient,
		logger:       logger,
		maxRetries:   cfg.MaxRetries,
		staticModels: copiedCatalog,
	}, nil
}

// Kind returns ports.KindAPI.
func (d *Driver) Kind() ports.Kind {
	return ports.KindAPI
}

// Describe returns static identity, credential fields, and capabilities for Anthropic.
func (d *Driver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          DriverID,
		DisplayName: "Anthropic",
		Kind:        ports.KindAPI,
		AuthFields: []ports.EngineAuthField{
			{
				Name:        "api_key",
				Label:       "Anthropic API Key",
				Secret:      true,
				Required:    true,
				EnvVar:      "ANTHROPIC_API_KEY",
				Description: "Anthropic API key stored in ports.Secrets.",
			},
		},
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			Vision:       true,
			Effort:       true,
			SystemPrompt: true,
		},
	}
}

// Models returns the Anthropic model catalog, querying GET /v1/models when a key
// is configured in ports.Secrets and enriching entries with known pricing and
// context-window metadata.
func (d *Driver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	client, apiKey, err := d.newClient(ctx)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return d.cloneStaticModels(), nil
		}
		return nil, err
	}

	page, err := client.Models.List(ctx, sdk.ModelListParams{})
	if err != nil {
		mapped := mapAPIError(err, apiKey)
		d.logOutcome(ctx, nil, "", outcomeForError(mapped), mapped)
		return nil, mapped
	}

	if page == nil || len(page.Data) == 0 {
		return d.cloneStaticModels(), nil
	}

	byID := make(map[string]ports.ModelInfo, len(d.staticModels))
	for _, m := range d.staticModels {
		byID[m.ID] = m
	}

	out := make([]ports.ModelInfo, 0, len(page.Data))
	for _, item := range page.Data {
		if item.ID == "" {
			continue
		}
		if known, ok := byID[item.ID]; ok {
			if item.DisplayName != "" {
				known.DisplayName = item.DisplayName
			}
			out = append(out, known)
			continue
		}
		out = append(out, ports.ModelInfo{
			ID:            item.ID,
			DisplayName:   item.DisplayName,
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: defaultContextWin,
		})
	}
	if len(out) == 0 {
		return d.cloneStaticModels(), nil
	}
	return out, nil
}

type streamBlockState struct {
	kind         string
	toolID       string
	toolName     string
	streamedArgs bool
}

// Stream executes one Messages API turn, emitting incremental ports.Delta events
// on out (when non-nil) and closing out before returning on every code path.
func (d *Driver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
		return nil, err
	}

	ctx, span := otel.Tracer(instrumentationName).Start(ctx, "engine.anthropic.stream")
	defer span.End()
	span.SetAttributes(
		attribute.String("engine.id", DriverID),
		attribute.String("engine.model", req.Model),
		attribute.String("account_id", req.Metadata["account_id"]),
		attribute.String("bot_id", req.Metadata["bot_id"]),
		attribute.String("run_id", req.Metadata["run_id"]),
	)

	params, err := mapTurnRequest(req)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_request")
		d.logOutcome(ctx, req.Metadata, req.Model, "invalid_request", err)
		return nil, err
	}

	client, apiKey, err := d.newClient(ctx)
	if err != nil {
		mapped := err
		if errors.Is(err, ports.ErrNotFound) {
			mapped = fmt.Errorf("%w: missing anthropic api key", engine.ErrAuth)
		}
		span.RecordError(mapped)
		span.SetStatus(codes.Error, outcomeForError(mapped))
		d.logOutcome(ctx, req.Metadata, req.Model, outcomeForError(mapped), mapped)
		return nil, mapped
	}

	stream := client.Messages.NewStreaming(ctx, params)
	defer func() {
		_ = stream.Close()
	}()

	var (
		acc        sdk.Message
		startUsage sdk.Usage
		blocks     = make(map[int64]*streamBlockState)
	)

	for stream.Next() {
		if err := ctx.Err(); err != nil {
			span.SetStatus(codes.Error, "cancelled")
			d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
			return nil, err
		}

		ev := stream.Current()
		if err := acc.Accumulate(ev); err != nil {
			mapped := mapAPIError(err, apiKey)
			span.RecordError(mapped)
			span.SetStatus(codes.Error, "stream_accumulate_error")
			d.logOutcome(ctx, req.Metadata, req.Model, "error", mapped)
			return nil, mapped
		}

		switch variant := ev.AsAny().(type) {
		case sdk.MessageStartEvent:
			startUsage = variant.Message.Usage

		case sdk.ContentBlockStartEvent:
			idx := variant.Index
			switch cb := variant.ContentBlock.AsAny().(type) {
			case sdk.ToolUseBlock:
				blocks[idx] = &streamBlockState{
					kind:     "tool_use",
					toolID:   cb.ID,
					toolName: cb.Name,
				}
				if err := sendDelta(ctx, out, ports.Delta{
					Kind:       ports.DeltaToolCallStart,
					Index:      int(idx),
					ToolCallID: cb.ID,
					ToolName:   cb.Name,
				}); err != nil {
					span.SetStatus(codes.Error, "cancelled")
					d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
					return nil, err
				}
			case sdk.TextBlock:
				blocks[idx] = &streamBlockState{kind: "text"}
				if cb.Text != "" {
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:  ports.DeltaText,
						Index: int(idx),
						Text:  cb.Text,
					}); err != nil {
						span.SetStatus(codes.Error, "cancelled")
						d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
						return nil, err
					}
				}
			case sdk.ThinkingBlock:
				blocks[idx] = &streamBlockState{kind: "thinking"}
				if cb.Thinking != "" {
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:  ports.DeltaThinking,
						Index: int(idx),
						Text:  cb.Thinking,
					}); err != nil {
						span.SetStatus(codes.Error, "cancelled")
						d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
						return nil, err
					}
				}
			}

		case sdk.ContentBlockDeltaEvent:
			idx := variant.Index
			switch delta := variant.Delta.AsAny().(type) {
			case sdk.TextDelta:
				if delta.Text != "" {
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:  ports.DeltaText,
						Index: int(idx),
						Text:  delta.Text,
					}); err != nil {
						span.SetStatus(codes.Error, "cancelled")
						d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
						return nil, err
					}
				}
			case sdk.ThinkingDelta:
				if delta.Thinking != "" {
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:  ports.DeltaThinking,
						Index: int(idx),
						Text:  delta.Thinking,
					}); err != nil {
						span.SetStatus(codes.Error, "cancelled")
						d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
						return nil, err
					}
				}
			case sdk.InputJSONDelta:
				st := blocks[idx]
				if st != nil && st.kind == "tool_use" && delta.PartialJSON != "" {
					st.streamedArgs = true
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:           ports.DeltaToolCallArgs,
						Index:          int(idx),
						ToolCallID:     st.toolID,
						ToolName:       st.toolName,
						ArgumentsDelta: delta.PartialJSON,
					}); err != nil {
						span.SetStatus(codes.Error, "cancelled")
						d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
						return nil, err
					}
				}
			}

		case sdk.ContentBlockStopEvent:
			idx := variant.Index
			if st := blocks[idx]; st != nil && st.kind == "tool_use" {
				if !st.streamedArgs {
					if err := sendDelta(ctx, out, ports.Delta{
						Kind:           ports.DeltaToolCallArgs,
						Index:          int(idx),
						ToolCallID:     st.toolID,
						ToolName:       st.toolName,
						ArgumentsDelta: `{}`,
					}); err != nil {
						span.SetStatus(codes.Error, "cancelled")
						d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
						return nil, err
					}
				}
				if err := sendDelta(ctx, out, ports.Delta{
					Kind:       ports.DeltaToolCallEnd,
					Index:      int(idx),
					ToolCallID: st.toolID,
					ToolName:   st.toolName,
				}); err != nil {
					span.SetStatus(codes.Error, "cancelled")
					d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
					return nil, err
				}
			}
		}
	}

	if err := ctx.Err(); err != nil {
		span.SetStatus(codes.Error, "cancelled")
		d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
		return nil, err
	}

	if err := stream.Err(); err != nil {
		mapped := mapAPIError(err, apiKey)
		span.RecordError(mapped)
		span.SetStatus(codes.Error, outcomeForError(mapped))
		d.logOutcome(ctx, req.Metadata, req.Model, outcomeForError(mapped), mapped)
		return nil, mapped
	}

	finalMsg := mapMessage(&acc, req.Model, startUsage)
	usageCopy := finalMsg.Usage
	if err := sendDelta(ctx, out, ports.Delta{
		Kind:  ports.DeltaUsage,
		Usage: &usageCopy,
	}); err != nil {
		span.SetStatus(codes.Error, "cancelled")
		d.logOutcome(ctx, req.Metadata, req.Model, "cancelled", err)
		return nil, err
	}

	d.logger.InfoContext(
		ctx,
		"eng.eng_anthropic",
		slog.String("account_id", req.Metadata["account_id"]),
		slog.String("bot_id", req.Metadata["bot_id"]),
		slog.String("run_id", req.Metadata["run_id"]),
		slog.String("outcome", "ok"),
		slog.String("model", finalMsg.Model),
		slog.Int("input_tokens", finalMsg.Usage.InputTokens),
		slog.Int("output_tokens", finalMsg.Usage.OutputTokens),
	)

	return finalMsg, nil
}

func (d *Driver) newClient(ctx context.Context) (sdk.Client, string, error) {
	rawKey, err := d.secrets.Get(ctx, d.secretRef)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return sdk.Client{}, "", err
		}
		return sdk.Client{}, "", fmt.Errorf("%w: failed to load anthropic api key", engine.ErrAuth)
	}
	apiKey := strings.TrimSpace(rawKey)
	if apiKey == "" {
		return sdk.Client{}, "", fmt.Errorf("%w: empty anthropic api key", engine.ErrAuth)
	}

	opts := []option.RequestOption{
		option.WithoutEnvironmentDefaults(),
		option.WithAPIKey(apiKey),
		option.WithMaxRetries(d.maxRetries),
	}
	if d.baseURL != "" {
		opts = append(opts, option.WithBaseURL(d.baseURL))
	}
	if d.httpClient != nil {
		opts = append(opts, option.WithHTTPClient(d.httpClient))
	}
	return sdk.NewClient(opts...), apiKey, nil
}

func (d *Driver) cloneStaticModels() []ports.ModelInfo {
	out := make([]ports.ModelInfo, len(d.staticModels))
	copy(out, d.staticModels)
	return out
}

func (d *Driver) logOutcome(ctx context.Context, metadata map[string]string, model string, outcome string, err error) {
	attrs := []any{
		slog.String("account_id", metadata["account_id"]),
		slog.String("bot_id", metadata["bot_id"]),
		slog.String("run_id", metadata["run_id"]),
		slog.String("outcome", outcome),
	}
	if model != "" {
		attrs = append(attrs, slog.String("model", model))
	}
	if err != nil {
		attrs = append(attrs, slog.String("error", err.Error()))
	}
	d.logger.WarnContext(ctx, "eng.eng_anthropic", attrs...)
}

func outcomeForError(err error) string {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	case errors.Is(err, engine.ErrAuth):
		return "auth_error"
	case errors.Is(err, engine.ErrRateLimited):
		return "rate_limited"
	default:
		return "error"
	}
}

func sendDelta(ctx context.Context, out chan<- ports.Delta, delta ports.Delta) error {
	if out == nil {
		return nil
	}
	select {
	case out <- delta:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
