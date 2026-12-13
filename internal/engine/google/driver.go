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
	"os"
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
	// DisplayName is the user-facing name for the Google Gemini engine driver.
	DisplayName = "Google Gemini"
	// DefaultAPIVersion is the Gemini API version used when Config.APIVersion is empty in google_ai_studio mode.
	DefaultAPIVersion = "v1beta"

	// BackendModeVertex selects Vertex AI using ADC / Workload Identity (zero static API key required).
	BackendModeVertex = "google_vertex"
	// BackendModeAIStudio selects Google AI Studio using a KMS/secret-backed GEMINI_API_KEY.
	BackendModeAIStudio = "google_ai_studio"

	// BackendModeEnvVar explicitly selects between google_vertex and google_ai_studio.
	BackendModeEnvVar = "GOOGLE_GEMINI_BACKEND_MODE"
	// VertexProjectEnvVar configures the GCP project ID for Vertex AI (default hugo-517401).
	VertexProjectEnvVar = "VERTEX_PROJECT_ID"
	// VertexRegionEnvVar configures the GCP region for Vertex AI (default us-central1).
	VertexRegionEnvVar = "VERTEX_REGION"
	// GeminiAPIKeyEnvVar holds the Google AI Studio API key when BackendModeAIStudio is active.
	GeminiAPIKeyEnvVar = "GEMINI_API_KEY"
	// DefaultAPIKeyRef is the default secret ref for google_ai_studio mode.
	DefaultAPIKeyRef = "env:GEMINI_API_KEY"

	// DefaultVertexProjectID is HuGo's managed GCP project for Vertex AI.
	DefaultVertexProjectID = "hugo-517401"
	// DefaultVertexRegion is HuGo's default GCP region for Vertex AI.
	DefaultVertexRegion = "us-central1"
)

// Config configures a Google Gemini ports.Driver supporting both explicit
// `google_vertex` (ADC / Workload Identity, zero static API key) and
// `google_ai_studio` (GEMINI_API_KEY) backend modes.
type Config struct {
	// BackendMode explicitly selects `google_vertex` or `google_ai_studio`.
	// When empty: uses `google_ai_studio` if APIKey is supplied, `google_vertex` if
	// VertexProjectID/VertexRegion is supplied, else GOOGLE_GEMINI_BACKEND_MODE.
	BackendMode string
	// VertexProjectID is the GCP project ID for `google_vertex` mode (default hugo-517401).
	VertexProjectID string
	// VertexRegion is the GCP region/location for `google_vertex` mode (default us-central1).
	VertexRegion string
	// VertexVerifier optionally verifies Vertex AI enablement and IAM readiness at startup
	// in `google_vertex` mode. Non-nil errors fail closed during New.
	VertexVerifier func(ctx context.Context, projectID, region string) error
	// APIKey is the Gemini API key (required for `google_ai_studio`, NOT required for `google_vertex`;
	// never logged or returned in errors).
	APIKey string
	// BaseURL optionally overrides the API endpoint (used for proxies, hugo-fakes, and recorded-HTTP tests).
	BaseURL string
	// APIVersion optionally overrides the API version (defaults to DefaultAPIVersion in google_ai_studio mode).
	APIVersion string
	// HTTPClient optionally supplies a custom HTTP client (cloned before wrapping transport).
	HTTPClient *http.Client
	// Logger optionally overrides the structured logger used for eng.eng_google events.
	Logger *slog.Logger
	// Models optionally supplies a static model catalog returned by Models instead of querying /models.
	Models []ports.ModelInfo
}

// Driver implements ports.Driver backed by Google Gemini (Vertex AI ADC or AI Studio API key).
type Driver struct {
	client          *genai.Client
	backendMode     string
	vertexProjectID string
	vertexRegion    string
	apiKey          string
	logger          *slog.Logger
	staticModels    []ports.ModelInfo
}

// Compile-time check that *Driver implements ports.Driver.
var _ ports.Driver = (*Driver)(nil)

// ResolveBackendMode determines the active Gemini backend mode (`google_vertex` or `google_ai_studio`).
func ResolveBackendMode(explicit, apiKey, vertexProject, vertexRegion string) (string, error) {
	if m := strings.ToLower(strings.TrimSpace(explicit)); m != "" {
		if m != BackendModeVertex && m != BackendModeAIStudio {
			return "", fmt.Errorf("%w: unsupported google backend mode %q (expected %q or %q)", engine.ErrAuth, explicit, BackendModeVertex, BackendModeAIStudio)
		}
		return m, nil
	}
	if strings.TrimSpace(apiKey) != "" {
		return BackendModeAIStudio, nil
	}
	if strings.TrimSpace(vertexProject) != "" || strings.TrimSpace(vertexRegion) != "" {
		return BackendModeVertex, nil
	}
	if envMode := strings.ToLower(strings.TrimSpace(os.Getenv(BackendModeEnvVar))); envMode != "" {
		if envMode != BackendModeVertex && envMode != BackendModeAIStudio {
			return "", fmt.Errorf("%w: unsupported %s=%q", engine.ErrAuth, BackendModeEnvVar, envMode)
		}
		return envMode, nil
	}
	return BackendModeAIStudio, nil
}

// New constructs a Google Gemini Driver using google.golang.org/genai in either
// `google_vertex` (ADC, no static API key required) or `google_ai_studio` (API key) mode.
func New(ctx context.Context, cfg Config) (*Driver, error) {
	backendMode, err := ResolveBackendMode(cfg.BackendMode, cfg.APIKey, cfg.VertexProjectID, cfg.VertexRegion)
	if err != nil {
		return nil, err
	}

	apiKey := strings.TrimSpace(cfg.APIKey)
	baseURL := strings.TrimSpace(cfg.BaseURL)
	apiVersion := strings.TrimSpace(cfg.APIVersion)

	var (
		clientCfg       *genai.ClientConfig
		vertexProjectID string
		vertexRegion    string
	)

	switch backendMode {
	case BackendModeVertex:
		vertexProjectID = firstNonEmptyStr(cfg.VertexProjectID, os.Getenv(VertexProjectEnvVar), os.Getenv("GOOGLE_CLOUD_PROJECT"), DefaultVertexProjectID)
		vertexRegion = firstNonEmptyStr(cfg.VertexRegion, os.Getenv(VertexRegionEnvVar), os.Getenv("GOOGLE_CLOUD_LOCATION"), DefaultVertexRegion)

		if cfg.VertexVerifier != nil {
			if err := cfg.VertexVerifier(ctx, vertexProjectID, vertexRegion); err != nil {
				return nil, fmt.Errorf("%w: vertex ai readiness check failed for %s/%s: %v", engine.ErrAuth, vertexProjectID, vertexRegion, err)
			}
		}

		var httpClient *http.Client
		if cfg.HTTPClient != nil {
			httpClient = wrapHTTPClient(cfg.HTTPClient)
		} else if baseURL != "" {
			// Local fake or explicit proxy URL: use wrapped HTTP client without requiring live GCP metadata.
			httpClient = wrapHTTPClient(nil)
		}

		clientCfg = &genai.ClientConfig{
			Backend:    genai.BackendVertexAI,
			Project:    vertexProjectID,
			Location:   vertexRegion,
			HTTPClient: httpClient,
			HTTPOptions: genai.HTTPOptions{
				BaseURL:    baseURL,
				APIVersion: apiVersion,
			},
		}
		// Never retain or leak a static API key in google_vertex ADC mode.
		apiKey = ""

	case BackendModeAIStudio:
		if apiKey == "" {
			return nil, fmt.Errorf("%w: missing gemini api key", engine.ErrAuth)
		}
		if apiVersion == "" {
			apiVersion = DefaultAPIVersion
		}
		clientCfg = &genai.ClientConfig{
			APIKey:     apiKey,
			Backend:    genai.BackendGeminiAPI,
			HTTPClient: wrapHTTPClient(cfg.HTTPClient),
			HTTPOptions: genai.HTTPOptions{
				BaseURL:    baseURL,
				APIVersion: apiVersion,
			},
		}
	}

	if ctx != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("google engine: %w", ctx.Err())
	}

	client, err := genai.NewClient(ctx, clientCfg)
	if err != nil {
		return nil, classifyNewClientError(ctx, backendMode, vertexProjectID, vertexRegion, apiKey, err)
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
		client:          client,
		backendMode:     backendMode,
		vertexProjectID: vertexProjectID,
		vertexRegion:    vertexRegion,
		apiKey:          apiKey,
		logger:          logger,
		staticModels:    staticModels,
	}, nil
}

// BackendMode returns the active Gemini backend mode (`google_vertex` or `google_ai_studio`).
func (d *Driver) BackendMode() string {
	if d == nil {
		return ""
	}
	return d.backendMode
}

// VertexProjectID returns the active Vertex AI GCP project ID (empty in `google_ai_studio` mode).
func (d *Driver) VertexProjectID() string {
	if d == nil {
		return ""
	}
	return d.vertexProjectID
}

// VertexRegion returns the active Vertex AI GCP region (empty in `google_ai_studio` mode).
func (d *Driver) VertexRegion() string {
	if d == nil {
		return ""
	}
	return d.vertexRegion
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// Kind returns ports.KindAPI.
func (d *Driver) Kind() ports.Kind {
	return ports.KindAPI
}

func authFieldsForMode(mode string) []ports.EngineAuthField {
	if strings.EqualFold(strings.TrimSpace(mode), BackendModeVertex) {
		return []ports.EngineAuthField{
			{
				Name:        "google_backend_mode",
				Label:       "Gemini Backend Mode",
				Secret:      false,
				Required:    false,
				EnvVar:      BackendModeEnvVar,
				Description: "google_vertex (ADC, no static API key required) or google_ai_studio (GEMINI_API_KEY).",
			},
			{
				Name:        "vertex_project_id",
				Label:       "Vertex Project ID",
				Secret:      false,
				Required:    false,
				EnvVar:      VertexProjectEnvVar,
				Description: "GCP project ID for Vertex AI (default hugo-517401).",
			},
			{
				Name:        "vertex_region",
				Label:       "Vertex Region",
				Secret:      false,
				Required:    false,
				EnvVar:      VertexRegionEnvVar,
				Description: "GCP region for Vertex AI (default us-central1).",
			},
			{
				Name:        "base_url",
				Label:       "Base URL",
				Secret:      false,
				Required:    false,
				Description: "Optional custom Vertex AI endpoint base URL.",
			},
		}
	}
	return []ports.EngineAuthField{
		{
			Name:        "api_key",
			Label:       "Gemini API Key",
			Secret:      true,
			Required:    true,
			EnvVar:      GeminiAPIKeyEnvVar,
			Description: "API key from Google AI Studio for direct Gemini API access.",
		},
		{
			Name:        "base_url",
			Label:       "Base URL",
			Secret:      false,
			Required:    false,
			Description: "Optional custom Gemini API base URL.",
		},
	}
}

// Describe returns static identity, credential fields, and capabilities for the Gemini API driver.
func (d *Driver) Describe() ports.EngineDescriptor {
	mode := ""
	if d != nil {
		mode = d.backendMode
	}
	return ports.EngineDescriptor{
		ID:          DriverID,
		DisplayName: DisplayName,
		Kind:        ports.KindAPI,
		AuthFields:  authFieldsForMode(mode),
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

type sanitizedErr struct {
	msg   string
	cause error
}

func (e *sanitizedErr) Error() string { return e.msg }
func (e *sanitizedErr) Unwrap() error { return e.cause }

func classifyNewClientError(ctx context.Context, backendMode, vertexProjectID, vertexRegion, apiKey string, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return mapProviderError(err, 0, apiKey)
	}
	if ctx != nil && ctx.Err() != nil {
		return fmt.Errorf("google engine: %w", ctx.Err())
	}
	var apiErr genai.APIError
	if backendMode == BackendModeVertex && !errors.As(err, &apiErr) {
		return fmt.Errorf("%w: google_vertex ADC unavailable for %s/%s: %w",
			engine.ErrAuth, vertexProjectID, vertexRegion, &sanitizedErr{
				msg:   sanitizeProviderText(err.Error(), ""),
				cause: err,
			})
	}
	return mapProviderError(err, 0, apiKey)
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
