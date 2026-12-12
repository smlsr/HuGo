// Package hugoinference implements the ports.Driver adapter for HUGO Inference
// routed through hugo-cloud's OpenAI-compatible /api/v1/inference/* endpoints.
package hugoinference

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	// DriverID is the canonical EngineDescriptor.ID for the HUGO Inference driver.
	DriverID = "hugo"

	// DefaultBaseURL is the default hugo-cloud base URL used when Config.BaseURL is empty.
	DefaultBaseURL = "https://hugo.localtest.me"

	// DefaultContextWindow is applied when a catalog entry omits context_window.
	DefaultContextWindow = 128000

	// HeaderHugoRun carries the HUGO run identifier to hugo-cloud for usage metering.
	HeaderHugoRun = "X-Hugo-Run"

	inferencePathPrefix  = "/api/v1/inference"
	modelsSuffix         = "/models"
	chatCompletionsPath  = "/chat/completions"
	maxErrorBodyBytes    = 64 << 10 // 64 KiB
	maxJSONResponseBytes = 20 << 20 // 20 MiB
	maxSSELineBytes      = 4 << 20  // 4 MiB
	maxModelPages        = 20
)

// TokenFunc resolves the bearer token (device token or HUGO API key) per request.
type TokenFunc func(ctx context.Context) (string, error)

// Config configures the HUGO Inference ports.Driver.
type Config struct {
	// BaseURL is the hugo-cloud base URL (for example "https://hugo.localtest.me").
	// It may optionally include the "/api/v1/inference" path prefix.
	BaseURL string

	// Token is a static bearer token used when TokenProvider is nil.
	// Never logged or included in error messages.
	Token string

	// TokenProvider dynamically resolves the device or API bearer token per call.
	// When non-nil, it takes precedence over Token.
	TokenProvider TokenFunc

	// HTTPClient executes requests to hugo-cloud. When nil, a default client is used.
	HTTPClient *http.Client

	// Logger receives structured eng.eng_hugoinf outcome events. Optional.
	Logger *slog.Logger

	// DefaultContextWindow sets the fallback context window when a model entry
	// does not report one. Defaults to DefaultContextWindow (128000).
	DefaultContextWindow int

	// Now optionally overrides time.Now for parsing HTTP-date Retry-After headers in tests.
	Now func() time.Time
}

// Driver implements ports.Driver against hugo-cloud's /api/v1/inference/* endpoints.
type Driver struct {
	baseURL              string
	token                string
	tokenProvider        TokenFunc
	httpClient           *http.Client
	logger               *slog.Logger
	defaultContextWindow int
	now                  func() time.Time
}

var _ ports.Driver = (*Driver)(nil)

// New constructs a validated HUGO Inference Driver.
func New(cfg Config) (*Driver, error) {
	rawBase := strings.TrimSpace(cfg.BaseURL)
	if rawBase == "" {
		rawBase = DefaultBaseURL
	}
	u, err := url.Parse(rawBase)
	if err != nil {
		return nil, fmt.Errorf("hugoinference: invalid base_url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("hugoinference: base_url scheme must be http or https")
	}
	if strings.TrimSpace(u.Host) == "" {
		return nil, fmt.Errorf("hugoinference: base_url must include a host")
	}
	if u.User != nil {
		return nil, fmt.Errorf("hugoinference: base_url must not contain embedded credentials")
	}

	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(u.Path, inferencePathPrefix) {
		u.Path += inferencePathPrefix
	}

	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{}
	}
	defaultCtx := cfg.DefaultContextWindow
	if defaultCtx <= 0 {
		defaultCtx = DefaultContextWindow
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Driver{
		baseURL:              u.String(),
		token:                cfg.Token,
		tokenProvider:        cfg.TokenProvider,
		httpClient:           client,
		logger:               cfg.Logger,
		defaultContextWindow: defaultCtx,
		now:                  nowFn,
	}, nil
}

// Kind returns ports.KindHugo.
func (d *Driver) Kind() ports.Kind {
	return ports.KindHugo
}

// Describe returns static metadata, credential inputs, and capabilities for HUGO Inference.
func (d *Driver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          DriverID,
		DisplayName: "HUGO Inference",
		Kind:        ports.KindHugo,
		AuthFields: []ports.EngineAuthField{
			{
				Name:        "device_token",
				Label:       "Device Token",
				Secret:      true,
				Required:    true,
				Description: "HUGO device or API bearer token used to authenticate against hugo-cloud.",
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

// Models fetches the inference model catalog from GET /api/v1/inference/models.
func (d *Driver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	token, err := d.resolveToken(ctx)
	if err != nil {
		return nil, err
	}

	var (
		all     []ports.ModelInfo
		cursor  string
		visited = make(map[string]struct{})
	)

	for page := 0; page < maxModelPages; page++ {
		endpoint := d.baseURL + modelsSuffix
		if cursor != "" {
			endpoint += "?cursor=" + url.QueryEscape(cursor)
		}

		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, fmt.Errorf("hugoinference: build models request: %w", err)
		}
		httpReq.Header.Set("Authorization", "Bearer "+token)
		httpReq.Header.Set("Accept", "application/json")

		resp, err := d.httpClient.Do(httpReq)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("hugoinference: models request failed: %w", err)
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
			_ = resp.Body.Close()
			return nil, mapHTTPError(resp.StatusCode, resp.Header, errBody, d.now())
		}

		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponseBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("hugoinference: read models response: %w", readErr)
		}
		if len(body) > maxJSONResponseBytes {
			return nil, fmt.Errorf("hugoinference: models response exceeds maximum size")
		}

		models, nextCursor, err := mapModelsResponse(body, d.defaultContextWindow)
		if err != nil {
			return nil, err
		}
		all = append(all, models...)

		nextCursor = strings.TrimSpace(nextCursor)
		if nextCursor == "" {
			break
		}
		if _, seen := visited[nextCursor]; seen {
			break
		}
		visited[nextCursor] = struct{}{}
		cursor = nextCursor
	}

	return all, nil
}

// Stream executes one model turn against POST /api/v1/inference/chat/completions,
// emitting incremental Delta events on out (when non-nil) and closing out before
// returning on every code path.
func (d *Driver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}

	if err := ctx.Err(); err != nil {
		d.logOutcome(ctx, req.Metadata, "canceled")
		return nil, err
	}

	token, err := d.resolveToken(ctx)
	if err != nil {
		d.logOutcome(ctx, req.Metadata, "auth_error")
		return nil, err
	}

	wireReq, err := buildChatCompletionRequest(req)
	if err != nil {
		d.logOutcome(ctx, req.Metadata, "invalid_request")
		return nil, err
	}
	payload, err := json.Marshal(wireReq)
	if err != nil {
		d.logOutcome(ctx, req.Metadata, "encode_error")
		return nil, fmt.Errorf("hugoinference: encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, d.baseURL+chatCompletionsPath, bytes.NewReader(payload))
	if err != nil {
		d.logOutcome(ctx, req.Metadata, "request_error")
		return nil, fmt.Errorf("hugoinference: build chat request: %w", err)
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	if runID := sanitizeHeaderValue(req.Metadata["run_id"]); runID != "" {
		httpReq.Header.Set(HeaderHugoRun, runID)
	}

	resp, err := d.httpClient.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			d.logOutcome(ctx, req.Metadata, "canceled")
			return nil, ctxErr
		}
		d.logOutcome(ctx, req.Metadata, "transport_error")
		return nil, fmt.Errorf("hugoinference: chat request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
		mapped := mapHTTPError(resp.StatusCode, resp.Header, errBody, d.now())
		outcome := "error"
		if errors.Is(mapped, engine.ErrNoCredit) {
			outcome = "insufficient_credit"
		} else if errors.Is(mapped, engine.ErrAuth) {
			outcome = "auth_error"
		} else if errors.Is(mapped, engine.ErrRateLimited) {
			outcome = "rate_limited"
		}
		d.logOutcome(ctx, req.Metadata, outcome)
		return nil, mapped
	}

	contentType := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if strings.HasPrefix(contentType, "application/json") {
		msg, err := d.readJSONResponse(ctx, resp.Body, req.Model, out)
		if err != nil {
			d.logOutcome(ctx, req.Metadata, outcomeForErr(err))
			return nil, err
		}
		d.logOutcome(ctx, req.Metadata, "ok")
		return msg, nil
	}

	msg, err := d.readSSEStream(ctx, resp.Body, req.Model, out)
	if err != nil {
		d.logOutcome(ctx, req.Metadata, outcomeForErr(err))
		return nil, err
	}
	d.logOutcome(ctx, req.Metadata, "ok")
	return msg, nil
}

func (d *Driver) resolveToken(ctx context.Context) (string, error) {
	if d.tokenProvider != nil {
		tok, err := d.tokenProvider(ctx)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return "", ctxErr
			}
			return "", fmt.Errorf("%w: token provider failed", engine.ErrAuth)
		}
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return "", fmt.Errorf("%w: empty device token", engine.ErrAuth)
		}
		return tok, nil
	}
	tok := strings.TrimSpace(d.token)
	if tok == "" {
		return "", fmt.Errorf("%w: missing device token", engine.ErrAuth)
	}
	return tok, nil
}

type toolCallAccum struct {
	index       int
	id          string
	name        string
	started     bool
	args        strings.Builder
	pendingArgs []string
}

func (d *Driver) readSSEStream(ctx context.Context, body io.Reader, fallbackModel string, out chan<- ports.Delta) (*ports.Message, error) {
	reader := bufio.NewReaderSize(body, 64<<10)

	var (
		responseModel = fallbackModel
		thinkingBuf   strings.Builder
		textBuf       strings.Builder
		toolCalls     = make(map[int]*toolCallAccum)
		finishReason  string
		finalUsage    ports.TokenUsage
		hasUsage      bool
	)

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		line, err := readBoundedLine(reader, maxSSELineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if line == "" {
					break
				}
			} else {
				if ctxErr := ctx.Err(); ctxErr != nil {
					return nil, ctxErr
				}
				return nil, fmt.Errorf("hugoinference: read stream: %w", err)
			}
		}

		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" || strings.HasPrefix(trimmed, ":") {
			if errors.Is(err, io.EOF) {
				break
			}
			continue
		}

		if !strings.HasPrefix(trimmed, "data:") {
			if errors.Is(err, io.EOF) {
				break
			}
			continue
		}

		data := strings.TrimPrefix(trimmed, "data:")
		data = strings.TrimPrefix(data, " ")
		if data == "" {
			if errors.Is(err, io.EOF) {
				break
			}
			continue
		}
		if data == "[DONE]" {
			break
		}

		var chunk wireChatCompletionChunk
		if unmarshalErr := json.Unmarshal([]byte(data), &chunk); unmarshalErr != nil {
			return nil, fmt.Errorf("hugoinference: decode stream chunk: %w", unmarshalErr)
		}

		if chunk.Model != "" {
			responseModel = chunk.Model
		}
		if chunk.Usage != nil {
			finalUsage = mapUsage(chunk.Usage)
			hasUsage = true
		}

		if len(chunk.Choices) > 0 {
			choice := chunk.Choices[0]
			delta := choice.Delta

			thinking := delta.ReasoningContent
			if thinking == "" {
				thinking = delta.Reasoning
			}
			if thinking != "" {
				thinkingBuf.WriteString(thinking)
				if sendErr := emitDelta(ctx, out, ports.Delta{
					Kind: ports.DeltaThinking,
					Text: thinking,
				}); sendErr != nil {
					return nil, sendErr
				}
			}

			if delta.Content != "" {
				textBuf.WriteString(delta.Content)
				if sendErr := emitDelta(ctx, out, ports.Delta{
					Kind: ports.DeltaText,
					Text: delta.Content,
				}); sendErr != nil {
					return nil, sendErr
				}
			}

			for _, tcd := range delta.ToolCalls {
				acc, ok := toolCalls[tcd.Index]
				if !ok {
					acc = &toolCallAccum{index: tcd.Index}
					toolCalls[tcd.Index] = acc
				}
				if tcd.ID != "" {
					acc.id = tcd.ID
				}
				if tcd.Function != nil && tcd.Function.Name != "" {
					acc.name = tcd.Function.Name
				}

				if !acc.started && acc.name != "" {
					if acc.id == "" {
						acc.id = fmt.Sprintf("call_%d", acc.index+1)
					}
					acc.started = true
					if sendErr := emitDelta(ctx, out, ports.Delta{
						Kind:       ports.DeltaToolCallStart,
						Index:      acc.index,
						ToolCallID: acc.id,
						ToolName:   acc.name,
					}); sendErr != nil {
						return nil, sendErr
					}
					for _, pa := range acc.pendingArgs {
						if sendErr := emitDelta(ctx, out, ports.Delta{
							Kind:           ports.DeltaToolCallArgs,
							Index:          acc.index,
							ToolCallID:     acc.id,
							ToolName:       acc.name,
							ArgumentsDelta: pa,
						}); sendErr != nil {
							return nil, sendErr
						}
					}
					acc.pendingArgs = nil
				}

				if tcd.Function != nil && tcd.Function.Arguments != "" {
					acc.args.WriteString(tcd.Function.Arguments)
					if acc.started {
						if sendErr := emitDelta(ctx, out, ports.Delta{
							Kind:           ports.DeltaToolCallArgs,
							Index:          acc.index,
							ToolCallID:     acc.id,
							ToolName:       acc.name,
							ArgumentsDelta: tcd.Function.Arguments,
						}); sendErr != nil {
							return nil, sendErr
						}
					} else {
						acc.pendingArgs = append(acc.pendingArgs, tcd.Function.Arguments)
					}
				}
			}

			if choice.FinishReason != nil && *choice.FinishReason != "" {
				finishReason = *choice.FinishReason
			}
		}

		if errors.Is(err, io.EOF) {
			break
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Finalize any accumulated tool calls in deterministic index order.
	indices := make([]int, 0, len(toolCalls))
	for idx := range toolCalls {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	finalCalls := make([]ports.ToolCall, 0, len(indices))
	for _, idx := range indices {
		acc := toolCalls[idx]
		if !acc.started {
			if acc.id == "" {
				acc.id = fmt.Sprintf("call_%d", acc.index+1)
			}
			acc.started = true
			if sendErr := emitDelta(ctx, out, ports.Delta{
				Kind:       ports.DeltaToolCallStart,
				Index:      acc.index,
				ToolCallID: acc.id,
				ToolName:   acc.name,
			}); sendErr != nil {
				return nil, sendErr
			}
			for _, pa := range acc.pendingArgs {
				if sendErr := emitDelta(ctx, out, ports.Delta{
					Kind:           ports.DeltaToolCallArgs,
					Index:          acc.index,
					ToolCallID:     acc.id,
					ToolName:       acc.name,
					ArgumentsDelta: pa,
				}); sendErr != nil {
					return nil, sendErr
				}
			}
			acc.pendingArgs = nil
		}

		rawArgs := strings.TrimSpace(acc.args.String())
		if rawArgs == "" {
			rawArgs = "{}"
			if sendErr := emitDelta(ctx, out, ports.Delta{
				Kind:           ports.DeltaToolCallArgs,
				Index:          acc.index,
				ToolCallID:     acc.id,
				ToolName:       acc.name,
				ArgumentsDelta: rawArgs,
			}); sendErr != nil {
				return nil, sendErr
			}
		}

		if sendErr := emitDelta(ctx, out, ports.Delta{
			Kind:       ports.DeltaToolCallEnd,
			Index:      acc.index,
			ToolCallID: acc.id,
			ToolName:   acc.name,
		}); sendErr != nil {
			return nil, sendErr
		}

		finalCalls = append(finalCalls, ports.ToolCall{
			ID:        acc.id,
			Name:      acc.name,
			Arguments: json.RawMessage(rawArgs),
		})
	}

	if hasUsage {
		u := finalUsage
		if sendErr := emitDelta(ctx, out, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &u,
		}); sendErr != nil {
			return nil, sendErr
		}
	}

	blocks := make([]ports.ContentBlock, 0, 2+len(finalCalls))
	if thinkingBuf.Len() > 0 {
		blocks = append(blocks, ports.ContentBlock{
			Kind: ports.BlockKindThinking,
			Text: thinkingBuf.String(),
		})
	}
	if textBuf.Len() > 0 {
		blocks = append(blocks, ports.TextBlock(textBuf.String()))
	}
	for _, tc := range finalCalls {
		blocks = append(blocks, ports.ToolCallBlock(tc))
	}

	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		Usage:      finalUsage,
		StopReason: mapFinishReason(finishReason, len(finalCalls) > 0),
		Model:      responseModel,
	}, nil
}

func (d *Driver) readJSONResponse(ctx context.Context, body io.Reader, fallbackModel string, out chan<- ports.Delta) (*ports.Message, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxJSONResponseBytes+1))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("hugoinference: read json response: %w", err)
	}
	if len(raw) > maxJSONResponseBytes {
		return nil, fmt.Errorf("hugoinference: json response exceeds maximum size")
	}

	var resp wireChatCompletionResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("hugoinference: decode json response: %w", err)
	}

	model := resp.Model
	if model == "" {
		model = fallbackModel
	}

	var (
		blocks       []ports.ContentBlock
		finishReason string
		hasToolCalls bool
	)

	if len(resp.Choices) > 0 {
		choice := resp.Choices[0]
		finishReason = choice.FinishReason

		if choice.Message.ReasoningContent != "" {
			blocks = append(blocks, ports.ContentBlock{
				Kind: ports.BlockKindThinking,
				Text: choice.Message.ReasoningContent,
			})
			if sendErr := emitDelta(ctx, out, ports.Delta{
				Kind: ports.DeltaThinking,
				Text: choice.Message.ReasoningContent,
			}); sendErr != nil {
				return nil, sendErr
			}
		}

		if choice.Message.Content != nil && *choice.Message.Content != "" {
			text := *choice.Message.Content
			blocks = append(blocks, ports.TextBlock(text))
			if sendErr := emitDelta(ctx, out, ports.Delta{
				Kind: ports.DeltaText,
				Text: text,
			}); sendErr != nil {
				return nil, sendErr
			}
		}

		for i, tc := range choice.Message.ToolCalls {
			hasToolCalls = true
			id := tc.ID
			if id == "" {
				id = fmt.Sprintf("call_%d", i+1)
			}
			args := strings.TrimSpace(tc.Function.Arguments)
			if args == "" {
				args = "{}"
			}
			if sendErr := emitDelta(ctx, out, ports.Delta{
				Kind:       ports.DeltaToolCallStart,
				Index:      i,
				ToolCallID: id,
				ToolName:   tc.Function.Name,
			}); sendErr != nil {
				return nil, sendErr
			}
			if sendErr := emitDelta(ctx, out, ports.Delta{
				Kind:           ports.DeltaToolCallArgs,
				Index:          i,
				ToolCallID:     id,
				ToolName:       tc.Function.Name,
				ArgumentsDelta: args,
			}); sendErr != nil {
				return nil, sendErr
			}
			if sendErr := emitDelta(ctx, out, ports.Delta{
				Kind:       ports.DeltaToolCallEnd,
				Index:      i,
				ToolCallID: id,
				ToolName:   tc.Function.Name,
			}); sendErr != nil {
				return nil, sendErr
			}
			blocks = append(blocks, ports.ToolCallBlock(ports.ToolCall{
				ID:        id,
				Name:      tc.Function.Name,
				Arguments: json.RawMessage(args),
			}))
		}
	}

	var usage ports.TokenUsage
	if resp.Usage != nil {
		usage = mapUsage(resp.Usage)
		u := usage
		if sendErr := emitDelta(ctx, out, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &u,
		}); sendErr != nil {
			return nil, sendErr
		}
	}

	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		Usage:      usage,
		StopReason: mapFinishReason(finishReason, hasToolCalls),
		Model:      model,
	}, nil
}

func emitDelta(ctx context.Context, out chan<- ports.Delta, d ports.Delta) error {
	if out == nil {
		return ctx.Err()
	}
	select {
	case out <- d:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func readBoundedLine(r *bufio.Reader, maxBytes int) (string, error) {
	var buf bytes.Buffer
	for {
		chunk, isPrefix, err := r.ReadLine()
		if len(chunk) > 0 {
			if buf.Len()+len(chunk) > maxBytes {
				return "", fmt.Errorf("sse line exceeds %d bytes", maxBytes)
			}
			buf.Write(chunk)
		}
		if err != nil {
			return buf.String(), err
		}
		if !isPrefix {
			return buf.String(), nil
		}
	}
}

func sanitizeHeaderValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || strings.ContainsAny(v, "\r\n") {
		return ""
	}
	return v
}

func outcomeForErr(err error) string {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "canceled"
	}
	return "error"
}

func (d *Driver) logOutcome(ctx context.Context, meta map[string]string, outcome string) {
	if d.logger == nil {
		return
	}
	d.logger.InfoContext(ctx, "eng.eng_hugoinf",
		slog.String("account_id", meta["account_id"]),
		slog.String("bot_id", meta["bot_id"]),
		slog.String("run_id", meta["run_id"]),
		slog.String("outcome", outcome),
	)
}
