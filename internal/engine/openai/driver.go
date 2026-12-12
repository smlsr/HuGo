// Package openai implements ports.Driver against the OpenAI Responses API
// using the official github.com/openai/openai-go/v3 SDK.
package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	openaiSDK "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	// DriverID is the canonical engine identifier for the OpenAI API driver.
	DriverID = "openai"

	// DefaultBaseURL is the default OpenAI API v1 base URL.
	DefaultBaseURL = "https://api.openai.com/v1"
)

// Config configures an OpenAI API ports.Driver instance.
type Config struct {
	// APIKey supplies the OpenAI API key directly. Never logged or included in errors.
	APIKey string

	// APIKeyRef optionally references a secret in Secrets (for example "env:OPENAI_API_KEY"
	// or "keychain:openai/api_key") used when APIKey is empty.
	APIKeyRef string

	// Secrets resolves APIKeyRef when APIKey is empty.
	Secrets ports.Secrets

	// BaseURL overrides the OpenAI API endpoint (defaults to DefaultBaseURL).
	BaseURL string

	// Organization optionally sets the OpenAI-Organization header.
	Organization string

	// Project optionally sets the OpenAI-Project header.
	Project string

	// HTTPClient optionally overrides the HTTP client used by the SDK.
	HTTPClient *http.Client

	// Clock supplies current time for HTTP-date Retry-After parsing (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured eng.eng_openai events (defaults to a discard logger).
	Logger *slog.Logger

	// Models optionally overrides the static model catalog returned by Models().
	Models []ports.ModelInfo
}

// Driver implements ports.Driver against the OpenAI Responses API.
type Driver struct {
	apiKey       string
	apiKeyRef    string
	secrets      ports.Secrets
	baseURL      string
	organization string
	project      string
	httpClient   *http.Client
	clock        ports.Clock
	logger       *slog.Logger
	models       []ports.ModelInfo
}

var _ ports.Driver = (*Driver)(nil)

// DefaultModels returns the curated catalog of OpenAI Responses-capable models.
func DefaultModels() []ports.ModelInfo {
	return []ports.ModelInfo{
		{
			ID:            "gpt-4.1",
			DisplayName:   "GPT-4.1",
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: 1047576,
			InputPerMTok:  2.00,
			OutputPerMTok: 8.00,
		},
		{
			ID:            "gpt-4.1-mini",
			DisplayName:   "GPT-4.1 mini",
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: 1047576,
			InputPerMTok:  0.40,
			OutputPerMTok: 1.60,
		},
		{
			ID:            "gpt-4.1-nano",
			DisplayName:   "GPT-4.1 nano",
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: 1047576,
			InputPerMTok:  0.10,
			OutputPerMTok: 0.40,
		},
		{
			ID:            "o4-mini",
			DisplayName:   "o4-mini",
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: 200000,
			InputPerMTok:  1.10,
			OutputPerMTok: 4.40,
		},
		{
			ID:            "o3",
			DisplayName:   "o3",
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: 200000,
			InputPerMTok:  2.00,
			OutputPerMTok: 8.00,
		},
		{
			ID:            "gpt-4o",
			DisplayName:   "GPT-4o",
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: 128000,
			InputPerMTok:  2.50,
			OutputPerMTok: 10.00,
		},
		{
			ID:            "gpt-4o-mini",
			DisplayName:   "GPT-4o mini",
			Vision:        true,
			ToolCalls:     true,
			ContextWindow: 128000,
			InputPerMTok:  0.15,
			OutputPerMTok: 0.60,
		},
	}
}

// New constructs a new OpenAI Responses API Driver.
func New(cfg Config) *Driver {
	baseURL := strings.TrimSpace(cfg.BaseURL)
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	var models []ports.ModelInfo
	if len(cfg.Models) > 0 {
		models = make([]ports.ModelInfo, len(cfg.Models))
		copy(models, cfg.Models)
	} else {
		models = DefaultModels()
	}

	return &Driver{
		apiKey:       strings.TrimSpace(cfg.APIKey),
		apiKeyRef:    strings.TrimSpace(cfg.APIKeyRef),
		secrets:      cfg.Secrets,
		baseURL:      baseURL,
		organization: strings.TrimSpace(cfg.Organization),
		project:      strings.TrimSpace(cfg.Project),
		httpClient:   cfg.HTTPClient,
		clock:        clock,
		logger:       logger,
		models:       models,
	}
}

// Kind returns ports.KindAPI.
func (d *Driver) Kind() ports.Kind {
	return ports.KindAPI
}

// Describe returns static metadata, auth fields, and capabilities for the OpenAI driver.
func (d *Driver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          DriverID,
		DisplayName: "OpenAI",
		Kind:        ports.KindAPI,
		AuthFields: []ports.EngineAuthField{
			{
				Name:        "api_key",
				Label:       "OpenAI API Key",
				Secret:      true,
				Required:    true,
				EnvVar:      "OPENAI_API_KEY",
				Description: "User OpenAI API key stored in ports.Secrets.",
			},
			{
				Name:        "base_url",
				Label:       "Base URL",
				Secret:      false,
				Required:    false,
				EnvVar:      "OPENAI_BASE_URL",
				Description: "Optional override for the OpenAI API v1 base URL.",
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

// Models returns a copy of the available OpenAI model catalog.
func (d *Driver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]ports.ModelInfo, len(d.models))
	copy(out, d.models)
	return out, nil
}

// Stream executes one turn against the OpenAI Responses API, streaming incremental
// deltas on out (when non-nil) and always closing out before returning.
func (d *Driver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	apiKey, err := d.resolveAPIKey(ctx)
	if err != nil {
		d.logOutcome(ctx, req, "auth_error")
		return nil, err
	}

	modelID := strings.TrimSpace(req.Model)
	if modelID == "" && len(d.models) > 0 {
		modelID = d.models[0].ID
		req.Model = modelID
	}

	params, err := buildResponseParams(req)
	if err != nil {
		d.logOutcome(ctx, req, "invalid_request")
		return nil, err
	}

	// Disable SDK-internal retries so 429 + Retry-After surfaces immediately as
	// engine.RateLimitError for the caller's backoff policy.
	opts := []option.RequestOption{
		option.WithAPIKey(apiKey),
		option.WithBaseURL(d.baseURL),
		option.WithMaxRetries(0),
	}
	if d.httpClient != nil {
		opts = append(opts, option.WithHTTPClient(d.httpClient))
	}
	if d.organization != "" {
		opts = append(opts, option.WithOrganization(d.organization))
	}
	if d.project != "" {
		opts = append(opts, option.WithProject(d.project))
	}

	client := openaiSDK.NewClient(opts...)
	stream := client.Responses.NewStreaming(ctx, params)
	defer stream.Close()

	acc := newStreamAccumulator(modelID)

	for stream.Next() {
		if err := ctx.Err(); err != nil {
			d.logOutcome(ctx, req, "cancelled")
			return nil, err
		}

		deltas, evErr := acc.handleEvent(stream.Current())
		if evErr != nil {
			d.logOutcome(ctx, req, "error")
			return nil, evErr
		}

		for _, delta := range deltas {
			if err := emitDelta(ctx, out, delta); err != nil {
				d.logOutcome(ctx, req, "cancelled")
				return nil, err
			}
		}
	}

	if err := ctx.Err(); err != nil {
		d.logOutcome(ctx, req, "cancelled")
		return nil, err
	}

	if err := stream.Err(); err != nil {
		mapped := mapAPIError(ctx, err, d.clock)
		d.logOutcome(ctx, req, outcomeForError(mapped))
		return nil, mapped
	}

	trailing, msg := acc.finalize(modelID)
	for _, delta := range trailing {
		if err := emitDelta(ctx, out, delta); err != nil {
			d.logOutcome(ctx, req, "cancelled")
			return nil, err
		}
	}

	if err := ctx.Err(); err != nil {
		d.logOutcome(ctx, req, "cancelled")
		return nil, err
	}

	d.logOutcome(ctx, req, "ok")
	return msg, nil
}

func (d *Driver) resolveAPIKey(ctx context.Context) (string, error) {
	if d.apiKey != "" {
		return d.apiKey, nil
	}
	if d.secrets != nil && d.apiKeyRef != "" {
		val, err := d.secrets.Get(ctx, d.apiKeyRef)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", fmt.Errorf("%w: resolve openai api key", engine.ErrAuth)
		}
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			return trimmed, nil
		}
	}
	return "", fmt.Errorf("%w: missing openai api key", engine.ErrAuth)
}

func (d *Driver) logOutcome(ctx context.Context, req ports.TurnRequest, outcome string) {
	if d.logger == nil {
		return
	}
	d.logger.InfoContext(
		ctx,
		"eng.eng_openai",
		slog.String("account_id", req.Metadata["account_id"]),
		slog.String("bot_id", req.Metadata["bot_id"]),
		slog.String("run_id", req.Metadata["run_id"]),
		slog.String("outcome", outcome),
	)
}

func emitDelta(ctx context.Context, out chan<- ports.Delta, d ports.Delta) error {
	if out == nil {
		return ctx.Err()
	}
	// Check ctx before attempting the send so cancellation wins deterministically.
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

func mapAPIError(ctx context.Context, err error, clock ports.Clock) error {
	if err == nil {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	var apiErr *openaiSDK.Error
	if errors.As(err, &apiErr) {
		msg := telemetry.ScrubString(strings.TrimSpace(apiErr.Message), false)
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%w: status %d", engine.ErrAuth, apiErr.StatusCode)
		case http.StatusTooManyRequests:
			var hdr http.Header
			if apiErr.Response != nil {
				hdr = apiErr.Response.Header
			}
			now := time.Now()
			if clock != nil {
				now = clock.Now()
			}
			return &engine.RateLimitError{
				RetryAfter: parseRetryAfter(hdr, now),
				Message:    msg,
			}
		default:
			if msg != "" {
				return fmt.Errorf("openai: api error (status %d): %s", apiErr.StatusCode, msg)
			}
			return fmt.Errorf("openai: api error (status %d)", apiErr.StatusCode)
		}
	}

	return fmt.Errorf("openai: stream failed: %s", telemetry.ScrubString(err.Error(), false))
}

func parseRetryAfter(hdr http.Header, now time.Time) time.Duration {
	if hdr == nil {
		return 0
	}
	if raw := strings.TrimSpace(hdr.Get("Retry-After")); raw != "" {
		if secs, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(secs) && !math.IsInf(secs, 0) {
			if secs <= 0 {
				return 0
			}
			const maxRetrySeconds = 24 * 60 * 60
			if secs > maxRetrySeconds {
				secs = maxRetrySeconds
			}
			return time.Duration(math.Round(secs * float64(time.Second)))
		}
		if t, err := http.ParseTime(raw); err == nil {
			d := t.Sub(now)
			if d < 0 {
				return 0
			}
			return d
		}
	}
	for _, key := range []string{"X-Ratelimit-Reset-Requests", "X-Ratelimit-Reset-Tokens"} {
		if raw := strings.TrimSpace(hdr.Get(key)); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				return d
			}
		}
	}
	return 0
}

func outcomeForError(err error) string {
	switch {
	case errors.Is(err, engine.ErrAuth):
		return "auth_error"
	case errors.Is(err, engine.ErrRateLimited):
		return "rate_limited"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "cancelled"
	default:
		return "error"
	}
}
