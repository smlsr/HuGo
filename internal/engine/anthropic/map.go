package anthropic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/anthropics/anthropic-sdk-go"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	// DefaultMaxTokens is used when TurnRequest.MaxOut is zero or negative.
	DefaultMaxTokens int64 = 4096

	defaultImageMediaType = "image/png"
)

var supportedImageMediaTypes = map[string]struct{}{
	"image/jpeg": {},
	"image/png":  {},
	"image/gif":  {},
	"image/webp": {},
}

func mapTurnRequest(req ports.TurnRequest) (sdk.MessageNewParams, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return sdk.MessageNewParams{}, fmt.Errorf("%w: model must not be empty", ports.ErrInvalidInput)
	}
	if len(req.Messages) == 0 {
		return sdk.MessageNewParams{}, fmt.Errorf("%w: messages must not be empty", ports.ErrInvalidInput)
	}

	maxTokens := DefaultMaxTokens
	if req.MaxOut > 0 {
		maxTokens = int64(req.MaxOut)
	}

	systemBlocks := make([]sdk.TextBlockParam, 0, len(req.System))
	for _, b := range req.System {
		if b.Kind != ports.BlockKindText {
			return sdk.MessageNewParams{}, fmt.Errorf("%w: unsupported system block kind %q", ports.ErrInvalidInput, b.Kind)
		}
		if b.Text == "" {
			continue
		}
		tb := sdk.TextBlockParam{Text: b.Text}
		if strings.EqualFold(strings.TrimSpace(b.CacheControl), "ephemeral") {
			tb.CacheControl = sdk.NewCacheControlEphemeralParam()
		}
		systemBlocks = append(systemBlocks, tb)
	}

	wireMessages := make([]sdk.MessageParam, 0, len(req.Messages))
	for i, msg := range req.Messages {
		switch msg.Role {
		case ports.RoleSystem:
			for _, b := range msg.Blocks {
				if b.Kind == ports.BlockKindText && b.Text != "" {
					systemBlocks = append(systemBlocks, sdk.TextBlockParam{Text: b.Text})
				}
			}
			continue
		case ports.RoleUser, ports.RoleTool, ports.RoleAssistant:
		default:
			return sdk.MessageNewParams{}, fmt.Errorf("%w: message[%d] has unsupported role %q", ports.ErrInvalidInput, i, msg.Role)
		}

		blocks, err := mapMessageBlocks(msg.Blocks)
		if err != nil {
			return sdk.MessageNewParams{}, fmt.Errorf("message[%d]: %w", i, err)
		}
		if len(blocks) == 0 {
			continue
		}

		wireRole := sdk.MessageParamRoleUser
		if msg.Role == ports.RoleAssistant {
			wireRole = sdk.MessageParamRoleAssistant
		}

		// Coalesce consecutive turns with the same wire role (for example multiple
		// RoleTool messages after a multi-tool assistant turn) to preserve
		// Anthropic's alternating user/assistant turn contract.
		if n := len(wireMessages); n > 0 && wireMessages[n-1].Role == wireRole {
			wireMessages[n-1].Content = append(wireMessages[n-1].Content, blocks...)
			continue
		}
		wireMessages = append(wireMessages, sdk.MessageParam{
			Role:    wireRole,
			Content: blocks,
		})
	}

	if len(wireMessages) == 0 {
		return sdk.MessageNewParams{}, fmt.Errorf("%w: at least one non-system message with content is required", ports.ErrInvalidInput)
	}

	params := sdk.MessageNewParams{
		Model:     sdk.Model(model),
		MaxTokens: maxTokens,
		Messages:  wireMessages,
	}
	if len(systemBlocks) > 0 {
		params.System = systemBlocks
	}

	if len(req.Tools) > 0 {
		tools := make([]sdk.ToolUnionParam, 0, len(req.Tools))
		for _, spec := range req.Tools {
			toolParam, err := mapToolSpec(spec)
			if err != nil {
				return sdk.MessageNewParams{}, err
			}
			tools = append(tools, sdk.ToolUnionParam{OfTool: &toolParam})
		}
		params.Tools = tools
	}

	if effort := strings.TrimSpace(req.Effort); effort != "" {
		mappedEffort, err := mapEffort(effort)
		if err != nil {
			return sdk.MessageNewParams{}, err
		}
		params.OutputConfig = sdk.OutputConfigParam{
			Effort: mappedEffort,
		}
	}

	return params, nil
}

func mapMessageBlocks(blocks []ports.ContentBlock) ([]sdk.ContentBlockParamUnion, error) {
	out := make([]sdk.ContentBlockParamUnion, 0, len(blocks))
	for i, b := range blocks {
		switch b.Kind {
		case ports.BlockKindText:
			out = append(out, sdk.NewTextBlock(b.Text))

		case ports.BlockKindThinking:
			// Thinking blocks are model-generated reasoning; omit unsigned thinking
			// blocks when re-sending conversation history.
			continue

		case ports.BlockKindImage:
			imgBlock, err := mapImageBlock(b)
			if err != nil {
				return nil, fmt.Errorf("block[%d]: %w", i, err)
			}
			out = append(out, imgBlock)

		case ports.BlockKindToolCall:
			if b.ToolCall == nil {
				return nil, fmt.Errorf("%w: block[%d] tool_call payload is nil", ports.ErrInvalidInput, i)
			}
			if strings.TrimSpace(b.ToolCall.ID) == "" || strings.TrimSpace(b.ToolCall.Name) == "" {
				return nil, fmt.Errorf("%w: block[%d] tool_call requires id and name", ports.ErrInvalidInput, i)
			}
			inputObj, err := decodeToolArguments(b.ToolCall.Arguments)
			if err != nil {
				return nil, fmt.Errorf("%w: block[%d] tool_call %q arguments: %v", ports.ErrInvalidInput, i, b.ToolCall.Name, err)
			}
			out = append(out, sdk.NewToolUseBlock(b.ToolCall.ID, inputObj, b.ToolCall.Name))

		case ports.BlockKindToolResult:
			if b.ToolOutput == nil {
				return nil, fmt.Errorf("%w: block[%d] tool_result payload is nil", ports.ErrInvalidInput, i)
			}
			if strings.TrimSpace(b.ToolOutput.ToolCallID) == "" {
				return nil, fmt.Errorf("%w: block[%d] tool_result requires tool_call_id", ports.ErrInvalidInput, i)
			}
			out = append(out, sdk.NewToolResultBlock(b.ToolOutput.ToolCallID, b.ToolOutput.Content, b.ToolOutput.IsError))

		default:
			return nil, fmt.Errorf("%w: block[%d] unsupported kind %q", ports.ErrInvalidInput, i, b.Kind)
		}
	}
	return out, nil
}

func mapImageBlock(b ports.ContentBlock) (sdk.ContentBlockParamUnion, error) {
	if len(b.Data) > 0 {
		mediaType := strings.TrimSpace(b.MediaType)
		if mediaType == "" {
			mediaType = defaultImageMediaType
		}
		if _, ok := supportedImageMediaTypes[mediaType]; !ok {
			return sdk.ContentBlockParamUnion{}, fmt.Errorf("%w: unsupported image media_type %q", ports.ErrInvalidInput, mediaType)
		}
		encoded := base64.StdEncoding.EncodeToString(b.Data)
		return sdk.NewImageBlockBase64(mediaType, encoded), nil
	}
	if u := strings.TrimSpace(b.URL); u != "" {
		return sdk.NewImageBlock(sdk.URLImageSourceParam{URL: u}), nil
	}
	return sdk.ContentBlockParamUnion{}, fmt.Errorf("%w: image block requires data or url", ports.ErrInvalidInput)
}

func mapToolSpec(spec ports.ToolSpec) (sdk.ToolParam, error) {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return sdk.ToolParam{}, fmt.Errorf("%w: tool name must not be empty", ports.ErrInvalidInput)
	}

	schema, err := mapToolInputSchema(name, spec.InputSchema)
	if err != nil {
		return sdk.ToolParam{}, err
	}

	tp := sdk.ToolParam{
		Name:        name,
		InputSchema: schema,
	}
	if spec.Description != "" {
		tp.Description = sdk.String(spec.Description)
	}
	return tp, nil
}

func mapToolInputSchema(toolName string, raw json.RawMessage) (sdk.ToolInputSchemaParam, error) {
	schema := sdk.ToolInputSchemaParam{}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		schema.Properties = map[string]any{}
		return schema, nil
	}

	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil {
		return sdk.ToolInputSchemaParam{}, fmt.Errorf("%w: tool %q input_schema must be a JSON object: %v", ports.ErrInvalidInput, toolName, err)
	}
	if obj == nil {
		schema.Properties = map[string]any{}
		return schema, nil
	}

	extra := make(map[string]any)
	for k, v := range obj {
		switch k {
		case "type":
			// ToolInputSchemaParam always marshals type="object".
		case "properties":
			schema.Properties = v
		case "required":
			if reqList, ok := v.([]any); ok {
				required := make([]string, 0, len(reqList))
				for _, item := range reqList {
					if s, ok := item.(string); ok {
						required = append(required, s)
					}
				}
				schema.Required = required
			}
		default:
			extra[k] = v
		}
	}
	if len(extra) > 0 {
		schema.ExtraFields = extra
	}
	return schema, nil
}

func mapEffort(effort string) (sdk.OutputConfigEffort, error) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "low":
		return sdk.OutputConfigEffortLow, nil
	case "medium":
		return sdk.OutputConfigEffortMedium, nil
	case "high":
		return sdk.OutputConfigEffortHigh, nil
	default:
		return "", fmt.Errorf("%w: unsupported effort %q", ports.ErrInvalidInput, effort)
	}
}

func decodeToolArguments(raw json.RawMessage) (any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var out any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, err
	}
	if out == nil {
		return map[string]any{}, nil
	}
	return out, nil
}

func mapMessage(acc *sdk.Message, fallbackModel string, startUsage sdk.Usage) *ports.Message {
	model := string(acc.Model)
	if model == "" {
		model = fallbackModel
	}

	blocks := make([]ports.ContentBlock, 0, len(acc.Content))
	for _, cb := range acc.Content {
		switch v := cb.AsAny().(type) {
		case sdk.TextBlock:
			blocks = append(blocks, ports.TextBlock(v.Text))
		case sdk.ThinkingBlock:
			blocks = append(blocks, ports.ContentBlock{
				Kind: ports.BlockKindThinking,
				Text: v.Thinking,
			})
		case sdk.ToolUseBlock:
			args := normalizeToolArgs(v.Input)
			blocks = append(blocks, ports.ToolCallBlock(ports.ToolCall{
				ID:        v.ID,
				Name:      v.Name,
				Arguments: args,
			}))
		}
	}

	usage := mapUsage(acc.Usage, startUsage)
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		Usage:      usage,
		StopReason: mapStopReason(acc.StopReason),
		Model:      model,
	}
}

func normalizeToolArgs(raw json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage(`{}`)
	}
	out := make(json.RawMessage, len(trimmed))
	copy(out, trimmed)
	return out
}

func mapUsage(final sdk.Usage, start sdk.Usage) ports.TokenUsage {
	input := final.InputTokens
	if input == 0 && start.InputTokens > 0 {
		input = start.InputTokens
	}
	cacheRead := final.CacheReadInputTokens
	if cacheRead == 0 && start.CacheReadInputTokens > 0 {
		cacheRead = start.CacheReadInputTokens
	}
	cacheWrite := final.CacheCreationInputTokens
	if cacheWrite == 0 && start.CacheCreationInputTokens > 0 {
		cacheWrite = start.CacheCreationInputTokens
	}
	output := final.OutputTokens
	if output == 0 && start.OutputTokens > 0 {
		output = start.OutputTokens
	}

	total := input + output + cacheRead + cacheWrite
	return ports.TokenUsage{
		InputTokens:      int(input),
		OutputTokens:     int(output),
		CacheReadTokens:  int(cacheRead),
		CacheWriteTokens: int(cacheWrite),
		TotalTokens:      int(total),
	}
}

func mapStopReason(reason sdk.StopReason) ports.StopReason {
	switch reason {
	case sdk.StopReasonEndTurn:
		return ports.StopReasonEndTurn
	case sdk.StopReasonToolUse:
		return ports.StopReasonToolUse
	case sdk.StopReasonMaxTokens:
		return ports.StopReasonMaxTokens
	case sdk.StopReasonStopSequence:
		return ports.StopReasonStopSequence
	case sdk.StopReasonRefusal:
		return ports.StopReasonBlocked
	default:
		return ports.StopReasonEndTurn
	}
}

func mapAPIError(err error, apiKey string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	var apiErr *sdk.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%w (status %d)", engine.ErrAuth, apiErr.StatusCode)
		case http.StatusTooManyRequests:
			return &engine.RateLimitError{
				RetryAfter: parseRetryAfter(apiErr.Response),
				Message:    sanitizeErrText(string(apiErr.Type()), apiKey),
			}
		case 529:
			return &engine.RateLimitError{
				RetryAfter: parseRetryAfter(apiErr.Response),
				Message:    "anthropic overloaded",
			}
		default:
			errType := sanitizeErrText(string(apiErr.Type()), apiKey)
			if errType == "" {
				errType = "api_error"
			}
			return fmt.Errorf("anthropic api error (status %d, type %s)", apiErr.StatusCode, errType)
		}
	}

	return fmt.Errorf("anthropic request failed: %s", sanitizeErrText(err.Error(), apiKey))
}

func parseRetryAfter(resp *http.Response) time.Duration {
	if resp == nil {
		return 0
	}
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

func sanitizeErrText(raw string, apiKey string) string {
	out := raw
	if apiKey != "" {
		out = strings.ReplaceAll(out, apiKey, telemetry.RedactedPlaceholder)
	}
	return telemetry.ScrubString(out, true)
}
