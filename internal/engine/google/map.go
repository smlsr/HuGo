package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"google.golang.org/genai"
)

// mapTurnRequest converts a ports.TurnRequest into the model ID, conversation contents,
// and GenerateContentConfig expected by google.golang.org/genai.
func mapTurnRequest(req ports.TurnRequest) (string, []*genai.Content, *genai.GenerateContentConfig, error) {
	modelID := normalizeModelID(req.Model)
	if modelID == "" {
		return "", nil, nil, ErrMissingModel
	}

	var systemParts []*genai.Part
	for _, b := range req.System {
		if b.Kind == ports.BlockKindText && b.Text != "" {
			systemParts = append(systemParts, genai.NewPartFromText(b.Text))
		}
	}

	toolCallNames := make(map[string]string)
	var contents []*genai.Content

	for msgIdx, msg := range req.Messages {
		if msg.Role == ports.RoleSystem {
			for _, b := range msg.Blocks {
				if b.Kind == ports.BlockKindText && b.Text != "" {
					systemParts = append(systemParts, genai.NewPartFromText(b.Text))
				}
			}
			continue
		}

		role, parts, err := mapMessage(msg, toolCallNames)
		if err != nil {
			return "", nil, nil, fmt.Errorf("google engine: message[%d]: %w", msgIdx, err)
		}
		if len(parts) == 0 {
			continue
		}

		// Gemini requires alternating user/model turns; coalesce consecutive same-role messages
		// (for example multiple consecutive RoleTool results after parallel tool calls).
		if n := len(contents); n > 0 && contents[n-1].Role == role {
			contents[n-1].Parts = append(contents[n-1].Parts, parts...)
		} else {
			contents = append(contents, &genai.Content{
				Role:  role,
				Parts: parts,
			})
		}
	}

	autoContinue := false
	cfg := &genai.GenerateContentConfig{
		AutomaticContinuation: &autoContinue,
	}
	if len(systemParts) > 0 {
		cfg.SystemInstruction = &genai.Content{Parts: systemParts}
	}
	if req.MaxOut > math.MaxInt32 {
		return "", nil, nil, fmt.Errorf("google engine: max_out %d exceeds int32 limit", req.MaxOut)
	}
	if req.MaxOut > 0 {
		cfg.MaxOutputTokens = int32(req.MaxOut)
	}

	if tc, err := mapEffort(modelID, req.Effort); err != nil {
		return "", nil, nil, err
	} else if tc != nil {
		cfg.ThinkingConfig = tc
	}

	if len(req.Tools) > 0 {
		decls, err := mapToolSpecs(req.Tools)
		if err != nil {
			return "", nil, nil, err
		}
		cfg.Tools = []*genai.Tool{{FunctionDeclarations: decls}}
	}

	return modelID, contents, cfg, nil
}

func normalizeModelID(model string) string {
	trimmed := strings.TrimSpace(model)
	for {
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "cloud:"):
			trimmed = strings.TrimSpace(trimmed[len("cloud:"):])
		case strings.HasPrefix(lower, "local:"):
			trimmed = strings.TrimSpace(trimmed[len("local:"):])
		case strings.HasPrefix(lower, "google/"):
			trimmed = strings.TrimSpace(trimmed[len("google/"):])
		case strings.HasPrefix(lower, "vertex/"):
			trimmed = strings.TrimSpace(trimmed[len("vertex/"):])
		case strings.HasPrefix(lower, "models/"):
			trimmed = strings.TrimSpace(trimmed[len("models/"):])
		default:
			return trimmed
		}
	}
}

func mapMessage(msg ports.Message, toolCallNames map[string]string) (string, []*genai.Part, error) {
	var role string
	switch msg.Role {
	case ports.RoleUser, ports.RoleTool:
		role = genai.RoleUser
	case ports.RoleAssistant:
		role = genai.RoleModel
	default:
		return "", nil, fmt.Errorf("unsupported role %q", msg.Role)
	}

	parts := make([]*genai.Part, 0, len(msg.Blocks))
	for i, b := range msg.Blocks {
		part, err := mapContentBlock(b, toolCallNames)
		if err != nil {
			return "", nil, fmt.Errorf("block[%d]: %w", i, err)
		}
		if part != nil {
			parts = append(parts, part)
		}
	}
	return role, parts, nil
}

func mapContentBlock(b ports.ContentBlock, toolCallNames map[string]string) (*genai.Part, error) {
	switch b.Kind {
	case ports.BlockKindText:
		if b.Text == "" {
			return nil, nil
		}
		return genai.NewPartFromText(b.Text), nil

	case ports.BlockKindThinking:
		if b.Text == "" {
			return nil, nil
		}
		return &genai.Part{Text: b.Text, Thought: true}, nil

	case ports.BlockKindImage:
		mimeType := strings.TrimSpace(b.MediaType)
		if mimeType == "" {
			mimeType = "image/png"
		}
		if len(b.Data) > 0 {
			return genai.NewPartFromBytes(b.Data, mimeType), nil
		}
		if strings.TrimSpace(b.URL) != "" {
			return genai.NewPartFromURI(strings.TrimSpace(b.URL), mimeType), nil
		}
		return nil, errors.New("image block requires data or url")

	case ports.BlockKindToolCall:
		if b.ToolCall == nil {
			return nil, errors.New("tool_call block missing payload")
		}
		if b.ToolCall.Name == "" {
			return nil, errors.New("tool_call block missing name")
		}
		args, err := decodeToolArgsObject(b.ToolCall.Arguments)
		if err != nil {
			return nil, fmt.Errorf("tool_call %q arguments: %w", b.ToolCall.Name, err)
		}
		if b.ToolCall.ID != "" {
			toolCallNames[b.ToolCall.ID] = b.ToolCall.Name
		}
		var thoughtSig []byte
		if sig := strings.TrimSpace(b.ToolCall.ThoughtSignature); sig != "" {
			if decoded, decErr := base64.StdEncoding.DecodeString(sig); decErr == nil {
				thoughtSig = decoded
			} else {
				thoughtSig = []byte(sig)
			}
		}
		return &genai.Part{
			FunctionCall: &genai.FunctionCall{
				ID:   b.ToolCall.ID,
				Name: b.ToolCall.Name,
				Args: args,
			},
			ThoughtSignature: thoughtSig,
		}, nil

	case ports.BlockKindToolResult:
		if b.ToolOutput == nil {
			return nil, errors.New("tool_result block missing payload")
		}
		name := strings.TrimSpace(b.ToolOutput.ToolName)
		if name == "" && b.ToolOutput.ToolCallID != "" {
			name = toolCallNames[b.ToolOutput.ToolCallID]
		}
		if name == "" {
			return nil, fmt.Errorf("tool_result for call %q missing tool_name", b.ToolOutput.ToolCallID)
		}
		resp := map[string]any{"output": b.ToolOutput.Content}
		if b.ToolOutput.IsError {
			resp = map[string]any{"error": b.ToolOutput.Content}
		}
		return &genai.Part{
			FunctionResponse: &genai.FunctionResponse{
				ID:       b.ToolOutput.ToolCallID,
				Name:     name,
				Response: resp,
			},
		}, nil

	default:
		return nil, fmt.Errorf("unsupported block kind %q", b.Kind)
	}
}

func decodeToolArgsObject(raw json.RawMessage) (map[string]any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(trimmed), &args); err != nil {
		return nil, err
	}
	if args == nil {
		return map[string]any{}, nil
	}
	return args, nil
}

func encodeToolArgsJSON(args map[string]any) (json.RawMessage, error) {
	if len(args) == 0 {
		return json.RawMessage(`{}`), nil
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func mapToolSpecs(specs []ports.ToolSpec) ([]*genai.FunctionDeclaration, error) {
	decls := make([]*genai.FunctionDeclaration, 0, len(specs))
	for i, spec := range specs {
		if strings.TrimSpace(spec.Name) == "" {
			return nil, fmt.Errorf("google engine: tool[%d] missing name", i)
		}
		decl := &genai.FunctionDeclaration{
			Name:        spec.Name,
			Description: spec.Description,
		}
		trimmed := strings.TrimSpace(string(spec.InputSchema))
		if trimmed != "" && trimmed != "null" {
			var schema any
			if err := json.Unmarshal([]byte(trimmed), &schema); err != nil {
				return nil, fmt.Errorf("google engine: tool %q input_schema: %w", spec.Name, err)
			}
			decl.ParametersJsonSchema = sanitizeToolJSONSchema(schema, true)
		}
		decls = append(decls, decl)
	}
	return decls, nil
}

func sanitizeToolJSONSchema(raw any, isRoot bool) any {
	m, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch k {
		case "$schema", "$id", "$comment", "$vocabulary", "examples":
			continue
		case "properties":
			if props, ok := v.(map[string]any); ok {
				cp := make(map[string]any, len(props))
				for pk, pv := range props {
					cp[pk] = sanitizeToolJSONSchema(pv, false)
				}
				out[k] = cp
			}
		case "items", "not":
			out[k] = sanitizeToolJSONSchema(v, false)
		case "additionalProperties":
			if apMap, ok := v.(map[string]any); ok {
				out[k] = sanitizeToolJSONSchema(apMap, false)
			} else {
				out[k] = v
			}
		case "anyOf", "oneOf", "allOf", "prefixItems":
			if list, ok := v.([]any); ok {
				cp := make([]any, len(list))
				for i, item := range list {
					cp[i] = sanitizeToolJSONSchema(item, false)
				}
				out[k] = cp
			} else {
				out[k] = v
			}
		case "$defs", "definitions":
			if defs, ok := v.(map[string]any); ok {
				cp := make(map[string]any, len(defs))
				for dk, dv := range defs {
					cp[dk] = sanitizeToolJSONSchema(dv, false)
				}
				out[k] = cp
			}
		default:
			out[k] = cloneJSONValue(v)
		}
	}

	_, hasType := out["type"]
	_, hasProps := out["properties"]
	_, hasItems := out["items"]
	if !hasType {
		switch {
		case hasProps || isRoot:
			out["type"] = "object"
			hasType = true
		case hasItems:
			out["type"] = "array"
			hasType = true
		case !hasSchemaConstraint(out):
			out["anyOf"] = []any{
				map[string]any{"type": "string"},
				map[string]any{"type": "number"},
				map[string]any{"type": "boolean"},
				map[string]any{"type": "object", "additionalProperties": true},
				map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			}
		}
	}

	if typ, ok := out["type"].(string); ok && strings.EqualFold(typ, "array") && !hasItems {
		out["items"] = map[string]any{"type": "string"}
	}
	return out
}

func hasSchemaConstraint(m map[string]any) bool {
	for _, key := range []string{"type", "anyOf", "oneOf", "allOf", "enum", "const", "$ref", "not"} {
		if _, ok := m[key]; ok {
			return true
		}
	}
	return false
}

func cloneJSONValue(v any) any {
	switch tv := v.(type) {
	case map[string]any:
		cp := make(map[string]any, len(tv))
		for k, val := range tv {
			cp[k] = cloneJSONValue(val)
		}
		return cp
	case []any:
		cp := make([]any, len(tv))
		for i, val := range tv {
			cp[i] = cloneJSONValue(val)
		}
		return cp
	default:
		return v
	}
}

func int32Ptr(v int32) *int32 { return &v }

func mapEffort(modelID, effort string) (*genai.ThinkingConfig, error) {
	norm := strings.ToLower(strings.TrimSpace(effort))
	switch norm {
	case "", "auto", "none":
		return nil, nil
	case "low", "medium", "high", "max":
		if isGlobalGeminiModel(modelID) {
			lvl := genai.ThinkingLevelHigh
			switch norm {
			case "low":
				lvl = genai.ThinkingLevelLow
			case "medium":
				lvl = genai.ThinkingLevelMedium
			}
			return &genai.ThinkingConfig{
				IncludeThoughts: true,
				ThinkingLevel:   lvl,
			}, nil
		}
		budget := int32(8192)
		switch norm {
		case "low":
			budget = 1024
		case "medium":
			budget = 4096
		}
		return &genai.ThinkingConfig{
			IncludeThoughts: true,
			ThinkingBudget:  int32Ptr(budget),
		}, nil
	default:
		return nil, fmt.Errorf("google engine: unsupported effort %q", effort)
	}
}

func mapUsageMetadata(u *genai.GenerateContentResponseUsageMetadata) ports.TokenUsage {
	if u == nil {
		return ports.TokenUsage{}
	}
	inTok := int(u.PromptTokenCount + u.ToolUsePromptTokenCount)
	outTok := int(u.CandidatesTokenCount + u.ThoughtsTokenCount)
	total := int(u.TotalTokenCount)
	if sum := inTok + outTok; total < sum {
		total = sum
	}
	return ports.TokenUsage{
		InputTokens:     inTok,
		OutputTokens:    outTok,
		CacheReadTokens: int(u.CachedContentTokenCount),
		TotalTokens:     total,
	}
}

func isBlockedPromptFeedback(pf *genai.GenerateContentResponsePromptFeedback) bool {
	if pf == nil {
		return false
	}
	return pf.BlockReason != "" && pf.BlockReason != genai.BlockedReasonUnspecified
}

func isBlockedFinishReason(r genai.FinishReason) bool {
	switch r {
	case genai.FinishReasonSafety,
		genai.FinishReasonBlocklist,
		genai.FinishReasonProhibitedContent,
		genai.FinishReasonSPII,
		genai.FinishReasonImageSafety,
		genai.FinishReasonImageProhibitedContent,
		genai.FinishReasonModelArmor,
		genai.FinishReasonRecitation,
		genai.FinishReasonPupLimitedDisabled:
		return true
	default:
		return false
	}
}

func mapFinishReason(r genai.FinishReason) ports.StopReason {
	switch {
	case isBlockedFinishReason(r):
		return ports.StopReasonBlocked
	case r == genai.FinishReasonMaxTokens:
		return ports.StopReasonMaxTokens
	case r == genai.FinishReasonStop || r == "" || r == genai.FinishReasonUnspecified:
		return ports.StopReasonEndTurn
	default:
		return ports.StopReasonEndTurn
	}
}

func mapModelInfo(m *genai.Model) (ports.ModelInfo, bool) {
	if m == nil {
		return ports.ModelInfo{}, false
	}
	id := normalizeModelID(m.Name)
	if id == "" {
		return ports.ModelInfo{}, false
	}
	if len(m.SupportedActions) > 0 && !supportsGenerateContent(m.SupportedActions) {
		return ports.ModelInfo{}, false
	}

	ctxWindow := int(m.InputTokenLimit)
	if ctxWindow <= 0 {
		ctxWindow = 1048576
	}
	display := strings.TrimSpace(m.DisplayName)
	if display == "" {
		display = id
	}
	inPrice, outPrice := knownGeminiPricing(id)
	return ports.ModelInfo{
		ID:            id,
		DisplayName:   display,
		Vision:        true,
		ToolCalls:     true,
		ContextWindow: ctxWindow,
		InputPerMTok:  inPrice,
		OutputPerMTok: outPrice,
	}, true
}

func supportsGenerateContent(actions []string) bool {
	for _, a := range actions {
		if strings.EqualFold(strings.TrimSpace(a), "generateContent") ||
			strings.EqualFold(strings.TrimSpace(a), "streamGenerateContent") {
			return true
		}
	}
	return false
}

func knownGeminiPricing(modelID string) (inputPerMTok, outputPerMTok float64) {
	id := strings.ToLower(modelID)
	switch {
	case strings.HasPrefix(id, "gemini-3.1-pro"):
		return 2.00, 12.00
	case strings.HasPrefix(id, "gemini-3-flash"):
		return 0.50, 3.00
	case strings.HasPrefix(id, "gemini-2.5-pro"):
		return 1.25, 10.00
	case strings.HasPrefix(id, "gemini-2.5-flash-lite"):
		return 0.10, 0.40
	case strings.HasPrefix(id, "gemini-2.5-flash"):
		return 0.30, 2.50
	case strings.HasPrefix(id, "gemini-2.0-flash"):
		return 0.10, 0.40
	default:
		return 0, 0
	}
}

func sanitizeProviderText(s, apiKey string) string {
	out := telemetry.ScrubString(s, false)
	if apiKey != "" {
		out = strings.ReplaceAll(out, apiKey, telemetry.RedactedPlaceholder)
	}
	return out
}

func mapProviderError(err error, retryAfter time.Duration, apiKey string) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}

	var apiErr genai.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%w: gemini api status %d", engine.ErrAuth, apiErr.Code)
		case http.StatusTooManyRequests:
			return &engine.RateLimitError{
				RetryAfter: retryAfter,
				Message:    sanitizeProviderText(apiErr.Message, apiKey),
			}
		default:
			msg := sanitizeProviderText(apiErr.Message, apiKey)
			if msg == "" {
				return fmt.Errorf("google engine: gemini api status %d", apiErr.Code)
			}
			return fmt.Errorf("google engine: gemini api status %d: %s", apiErr.Code, msg)
		}
	}

	return fmt.Errorf("google engine: %s", sanitizeProviderText(err.Error(), apiKey))
}

func parseRetryAfterHeader(val string, now time.Time) time.Duration {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil {
		if secs <= 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}
