// Package google implements the ports.Driver interface against the Google
// Gemini API using google.golang.org/genai.
package google

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"google.golang.org/genai"
)

const (
	// DriverID is the stable engine identifier reported by Driver.Describe.
	DriverID = "google"
	// DefaultAPIVersion is the Gemini API version used when Config.APIVersion is empty.
	DefaultAPIVersion = "v1beta"
)

// Config configures a Google Gemini API ports.Driver.
type Config struct {
	// APIKey is the user's Gemini API key (required; never logged or returned in errors).
	APIKey string
	// BaseURL optionally overrides the Gemini API endpoint (used for proxies and recorded-HTTP tests).
	BaseURL string
	// APIVersion optionally overrides the Gemini API version (defaults to DefaultAPIVersion).
	APIVersion string
	// HTTPClient optionally supplies a custom HTTP client (cloned before wrapping transport).
	HTTPClient *http.Client
	// Logger optionally overrides the structured logger used for eng.eng_google events.
	Logger *slog.Logger
	// Models optionally supplies a static model catalog returned by Models instead of querying /models.
	Models []ports.ModelInfo
}

// Driver implements ports.Driver backed by the Google Gemini API.
type Driver struct {
	client       *genai.Client
	apiKey       string
	logger       *slog.Logger
	staticModels []ports.ModelInfo
}

// Compile-time check that *Driver implements ports.Driver.
var _ ports.Driver = (*Driver)(nil)

// New constructs a Google Gemini API Driver using google.golang.org/genai.
func New(ctx context.Context, cfg Config) (*Driver, error) {
	apiKey := strings.TrimSpace(cfg.APIKey)
	if apiKey == "" {
		return nil, fmt.Errorf("%w: missing gemini api key", engine.ErrAuth)
	}

	apiVersion := strings.TrimSpace(cfg.APIVersion)
	if apiVersion == "" {
		apiVersion = DefaultAPIVersion
	}

	httpClient := wrapHTTPClient(cfg.HTTPClient)

	clientCfg := &genai.ClientConfig{
		APIKey:     apiKey,
		Backend:    genai.BackendGeminiAPI,
		HTTPClient: httpClient,
		HTTPOptions: genai.HTTPOptions{
			BaseURL:    strings.TrimSpace(cfg.BaseURL),
			APIVersion: apiVersion,
		},
	}

	client, err := genai.NewClient(ctx, clientCfg)
	if err != nil {
		return nil, mapProviderError(err, 0, apiKey)
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	var staticModels []ports.ModelInfo
	if len(cfg.Models) > 0 {
		staticModels = make([]ports.ModelInfo, len(cfg.Models))
		copy(staticModels, cfg.Models)
	}

	return &Driver{
		client:       client,
		apiKey:       apiKey,
		logger:       logger,
		staticModels: staticModels,
	}, nil
}

// Kind returns ports.KindAPI.
func (d *Driver) Kind() ports.Kind {
	return ports.KindAPI
}

// Describe returns static identity, credential fields, and capabilities for the Gemini API driver.
func (d *Driver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          DriverID,
		DisplayName: "Google Gemini",
		Kind:        ports.KindAPI,
		AuthFields: []ports.EngineAuthField{
			{
				Name:        "api_key",
				Label:       "Gemini API Key",
				Secret:      true,
				Required:    true,
				EnvVar:      "GEMINI_API_KEY",
				Description: "API key from Google AI Studio for direct Gemini API access.",
			},
			{
				Name:        "base_url",
				Label:       "Base URL",
				Secret:      false,
				Required:    false,
				Description: "Optional custom Gemini API base URL.",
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

// Models returns the catalog of Gemini models available to this driver.
func (d *Driver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(d.staticModels) > 0 {
		out := make([]ports.ModelInfo, len(d.staticModels))
		copy(out, d.staticModels)
		return out, nil
	}

	holder := &retryAfterHolder{}
	reqCtx := context.WithValue(ctx, retryAfterContextKey{}, holder)

	var models []ports.ModelInfo
	for m, err := range d.client.Models.All(reqCtx) {
		if err != nil {
			return nil, mapProviderError(err, holder.get(), d.apiKey)
		}
		if info, ok := mapModelInfo(m); ok {
			models = append(models, info)
		}
	}
	return models, nil
}

// Stream executes one Gemini generateContent streaming turn, emitting incremental
// deltas on out (when non-nil) and closing out before returning on every path.
func (d *Driver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	modelID, contents, genCfg, err := mapTurnRequest(req)
	if err != nil {
		return nil, err
	}

	holder := &retryAfterHolder{}
	reqCtx := context.WithValue(ctx, retryAfterContextKey{}, holder)

	var (
		thinkingBuf  strings.Builder
		textBuf      strings.Builder
		pendingCalls []ports.ToolCall
		usage        ports.TokenUsage
		hasUsage     bool
		finishReason genai.FinishReason
		blocked      bool
	)

	stream := d.client.Models.GenerateContentStream(reqCtx, modelID, contents, genCfg)
	for resp, streamErr := range stream {
		if err := ctx.Err(); err != nil {
			d.logOutcome(ctx, req, modelID, "cancelled")
			return nil, err
		}
		if streamErr != nil {
			d.logOutcome(ctx, req, modelID, "error")
			return nil, mapProviderError(streamErr, holder.get(), d.apiKey)
		}
		if resp == nil {
			continue
		}

		if resp.UsageMetadata != nil {
			usage = mapUsageMetadata(resp.UsageMetadata)
			hasUsage = true
		}

		if isBlockedPromptFeedback(resp.PromptFeedback) {
			blocked = true
			pendingCalls = nil
			continue
		}

		if len(resp.Candidates) == 0 || resp.Candidates[0] == nil {
			continue
		}

		cand := resp.Candidates[0]
		if cand.FinishReason != "" {
			finishReason = cand.FinishReason
			if isBlockedFinishReason(cand.FinishReason) {
				blocked = true
				pendingCalls = nil
			}
		}

		if blocked || cand.Content == nil {
			continue
		}

		for _, part := range cand.Content.Parts {
			if part == nil {
				continue
			}
			if part.Thought && part.Text != "" {
				thinkingBuf.WriteString(part.Text)
				if err := sendDelta(ctx, out, ports.Delta{
					Kind: ports.DeltaThinking,
					Text: part.Text,
				}); err != nil {
					d.logOutcome(ctx, req, modelID, "cancelled")
					return nil, err
				}
				continue
			}
			if !part.Thought && part.Text != "" {
				textBuf.WriteString(part.Text)
				if err := sendDelta(ctx, out, ports.Delta{
					Kind: ports.DeltaText,
					Text: part.Text,
				}); err != nil {
					d.logOutcome(ctx, req, modelID, "cancelled")
					return nil, err
				}
				continue
			}
			if part.FunctionCall != nil {
				if strings.TrimSpace(part.FunctionCall.Name) == "" {
					d.logOutcome(ctx, req, modelID, "error")
					return nil, errors.New("google engine: provider returned function call with empty name")
				}
				argsJSON, err := encodeToolArgsJSON(part.FunctionCall.Args)
				if err != nil {
					d.logOutcome(ctx, req, modelID, "error")
					return nil, fmt.Errorf("google engine: marshal tool call %q args: %w", part.FunctionCall.Name, err)
				}
				callID := strings.TrimSpace(part.FunctionCall.ID)
				if callID == "" {
					callID = fmt.Sprintf("call_%d", len(pendingCalls)+1)
				}
				pendingCalls = append(pendingCalls, ports.ToolCall{
					ID:        callID,
					Name:      part.FunctionCall.Name,
					Arguments: argsJSON,
				})
			}
		}
	}

	if err := ctx.Err(); err != nil {
		d.logOutcome(ctx, req, modelID, "cancelled")
		return nil, err
	}

	// Emit buffered tool-call deltas only when the turn was not safety-blocked so a
	// safety block never leaks partial tool calls on out or in the final message.
	if !blocked {
		for idx, call := range pendingCalls {
			if err := emitToolCallDeltas(ctx, out, idx, call); err != nil {
				d.logOutcome(ctx, req, modelID, "cancelled")
				return nil, err
			}
		}
	}

	if hasUsage {
		usageCopy := usage
		if err := sendDelta(ctx, out, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &usageCopy,
		}); err != nil {
			d.logOutcome(ctx, req, modelID, "cancelled")
			return nil, err
		}
	}

	var blocks []ports.ContentBlock
	if thinkingBuf.Len() > 0 {
		blocks = append(blocks, ports.ContentBlock{
			Kind: ports.BlockKindThinking,
			Text: thinkingBuf.String(),
		})
	}
	if textBuf.Len() > 0 {
		blocks = append(blocks, ports.TextBlock(textBuf.String()))
	}

	var stopReason ports.StopReason
	outcome := "ok"
	if blocked {
		stopReason = ports.StopReasonBlocked
		outcome = "blocked"
	} else {
		for _, call := range pendingCalls {
			blocks = append(blocks, ports.ToolCallBlock(call))
		}
		if len(pendingCalls) > 0 {
			stopReason = ports.StopReasonToolUse
		} else {
			stopReason = mapFinishReason(finishReason)
		}
	}

	d.logOutcome(ctx, req, modelID, outcome)

	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		Usage:      usage,
		StopReason: stopReason,
		Model:      modelID,
	}, nil
}

func emitToolCallDeltas(ctx context.Context, out chan<- ports.Delta, idx int, call ports.ToolCall) error {
	if err := sendDelta(ctx, out, ports.Delta{
		Kind:       ports.DeltaToolCallStart,
		Index:      idx,
		ToolCallID: call.ID,
		ToolName:   call.Name,
	}); err != nil {
		return err
	}

	argsStr := string(call.Arguments)
	if argsStr == "" || !json.Valid([]byte(argsStr)) {
		argsStr = "{}"
	}
	if err := sendDelta(ctx, out, ports.Delta{
		Kind:           ports.DeltaToolCallArgs,
		Index:          idx,
		ToolCallID:     call.ID,
		ToolName:       call.Name,
		ArgumentsDelta: argsStr,
	}); err != nil {
		return err
	}

	return sendDelta(ctx, out, ports.Delta{
		Kind:       ports.DeltaToolCallEnd,
		Index:      idx,
		ToolCallID: call.ID,
		ToolName:   call.Name,
	})
}

func sendDelta(ctx context.Context, out chan<- ports.Delta, delta ports.Delta) error {
	if out == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case out <- delta:
		return nil
	}
}

func (d *Driver) logOutcome(ctx context.Context, req ports.TurnRequest, modelID, outcome string) {
	if d.logger == nil {
		return
	}
	d.logger.InfoContext(ctx, "eng.eng_google",
		slog.String("account_id", req.Metadata["account_id"]),
		slog.String("bot_id", req.Metadata["bot_id"]),
		slog.String("run_id", req.Metadata["run_id"]),
		slog.String("model", modelID),
		slog.String("outcome", outcome),
	)
}

type retryAfterContextKey struct{}

type retryAfterHolder struct {
	mu  sync.Mutex
	val time.Duration
}

func (h *retryAfterHolder) set(d time.Duration) {
	h.mu.Lock()
	h.val = d
	h.mu.Unlock()
}

func (h *retryAfterHolder) get() time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.val
}

type retryAfterTransport struct {
	base http.RoundTripper
}

func (t *retryAfterTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp != nil && resp.StatusCode == http.StatusTooManyRequests {
		if holder, ok := req.Context().Value(retryAfterContextKey{}).(*retryAfterHolder); ok && holder != nil {
			if d := parseRetryAfterHeader(resp.Header.Get("Retry-After"), time.Now()); d > 0 {
				holder.set(d)
			}
		}
	}
	return resp, nil
}

func wrapHTTPClient(src *http.Client) *http.Client {
	if src == nil {
		return &http.Client{
			Transport: &retryAfterTransport{base: http.DefaultTransport},
		}
	}
	cp := *src
	base := cp.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cp.Transport = &retryAfterTransport{base: base}
	return &cp
}

// ErrMissingModel is returned when a TurnRequest has an empty Model field.
var ErrMissingModel = errors.New("google engine: model is required")
