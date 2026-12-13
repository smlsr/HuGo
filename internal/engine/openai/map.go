package openai

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	maxOpenAIMetadataKeys   = 16
	maxOpenAIMetadataKeyLen = 64
	maxOpenAIMetadataValLen = 512
)

// buildResponseParams maps a HUGO ports.TurnRequest into an OpenAI Responses API request.
func buildResponseParams(req ports.TurnRequest) (responses.ResponseNewParams, error) {
	model := strings.TrimSpace(req.Model)
	if model == "" {
		return responses.ResponseNewParams{}, fmt.Errorf("openai: model must not be empty")
	}

	params := responses.ResponseNewParams{
		Model: shared.ResponsesModel(model),
	}

	stableInstructions, volatileSystem, hasCacheBreakpoint := splitSystemBlocks(req.System)
	if stableInstructions != "" {
		params.Instructions = param.NewOpt(stableInstructions)
	}
	if hasCacheBreakpoint && stableInstructions != "" {
		cacheKey := strings.TrimSpace(req.Metadata["prompt_cache_key"])
		if cacheKey == "" {
			sum := sha256.Sum256([]byte(stableInstructions))
			cacheKey = "hugo:" + hex.EncodeToString(sum[:8])
		}
		params.PromptCacheKey = param.NewOpt(cacheKey)
	}

	if req.MaxOut > 0 {
		params.MaxOutputTokens = param.NewOpt(int64(req.MaxOut))
	}

	if effort := strings.ToLower(strings.TrimSpace(req.Effort)); effort != "" {
		params.Reasoning = shared.ReasoningParam{
			Effort: shared.ReasoningEffort(effort),
		}
	}

	if md := sanitizeMetadata(req.Metadata); len(md) > 0 {
		params.Metadata = md
	}

	if len(req.Tools) > 0 {
		tools, err := mapTools(req.Tools)
		if err != nil {
			return responses.ResponseNewParams{}, err
		}
		params.Tools = tools
	}

	items, err := mapMessages(req.Messages)
	if err != nil {
		return responses.ResponseNewParams{}, err
	}
	if volatileSystem != "" {
		volatileItem := responses.ResponseInputItemParamOfMessage(volatileSystem, responses.EasyInputMessageRoleDeveloper)
		items = append(responses.ResponseInputParam{volatileItem}, items...)
	}
	params.Input = responses.ResponseNewParamsInputUnion{
		OfInputItemList: items,
	}

	return params, nil
}

func splitSystemBlocks(blocks []ports.ContentBlock) (stable, volatile string, hasBreakpoint bool) {
	splitIdx := -1
	for i, b := range blocks {
		if b.Kind == ports.BlockKindText && strings.EqualFold(strings.TrimSpace(b.CacheControl), "ephemeral") {
			splitIdx = i
		}
	}
	if splitIdx < 0 {
		return joinSystemBlocks(blocks), "", false
	}
	return joinSystemBlocks(blocks[:splitIdx+1]), joinSystemBlocks(blocks[splitIdx+1:]), true
}

func joinSystemBlocks(blocks []ports.ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		if b.Kind == ports.BlockKindText && strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func sanitizeMetadata(in map[string]string) shared.Metadata {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	out := make(shared.Metadata)
	for _, rawK := range keys {
		if len(out) >= maxOpenAIMetadataKeys {
			break
		}
		k := strings.TrimSpace(rawK)
		if k == "" || len(k) > maxOpenAIMetadataKeyLen || isSecretMetadataKey(k) {
			continue
		}
		v := in[rawK]
		if len(v) > maxOpenAIMetadataValLen {
			v = v[:maxOpenAIMetadataValLen]
		}
		out[k] = v
	}
	return out
}

func isSecretMetadataKey(key string) bool {
	low := strings.ToLower(key)
	for _, frag := range []string{"secret", "token", "password", "passwd", "api_key", "apikey", "authorization", "credential"} {
		if strings.Contains(low, frag) {
			return true
		}
	}
	return false
}

func mapTools(specs []ports.ToolSpec) ([]responses.ToolUnionParam, error) {
	out := make([]responses.ToolUnionParam, 0, len(specs))
	for _, spec := range specs {
		name := strings.TrimSpace(spec.Name)
		if name == "" {
			return nil, fmt.Errorf("openai: tool spec name must not be empty")
		}
		schema, err := parseToolSchema(spec.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("openai: tool %q input schema: %w", name, err)
		}
		fn := &responses.FunctionToolParam{
			Name:       name,
			Parameters: schema,
			// Strict: false preserves arbitrary MCP JSON Schemas unchanged per ports.ToolSpec.
			Strict: param.NewOpt(false),
		}
		if spec.Description != "" {
			fn.Description = param.NewOpt(spec.Description)
		}
		out = append(out, responses.ToolUnionParam{OfFunction: fn})
	}
	return out, nil
}

func parseToolSchema(raw json.RawMessage) (map[string]any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}, nil
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(trimmed), &schema); err != nil {
		return nil, err
	}
	if schema == nil {
		return map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		}, nil
	}
	return schema, nil
}

func mapMessages(messages []ports.Message) (responses.ResponseInputParam, error) {
	items := make(responses.ResponseInputParam, 0, len(messages))
	for _, msg := range messages {
		switch msg.Role {
		case ports.RoleSystem:
			if text := msg.Text(); text != "" {
				items = append(items, responses.ResponseInputItemParamOfMessage(text, responses.EasyInputMessageRoleDeveloper))
			}

		case ports.RoleUser:
			var content responses.ResponseInputMessageContentListParam
			var toolOutputs []responses.ResponseInputItemUnionParam

			for _, b := range msg.Blocks {
				switch b.Kind {
				case ports.BlockKindText:
					content = append(content, responses.ResponseInputContentParamOfInputText(b.Text))
				case ports.BlockKindImage:
					imgURL, err := imageBlockToURL(b)
					if err != nil {
						return nil, err
					}
					content = append(content, responses.ResponseInputContentUnionParam{
						OfInputImage: &responses.ResponseInputImageParam{
							Detail:   responses.ResponseInputImageDetailAuto,
							ImageURL: param.NewOpt(imgURL),
						},
					})
				case ports.BlockKindToolResult:
					if b.ToolOutput != nil {
						toolOutputs = append(toolOutputs, mapToolOutputItem(*b.ToolOutput))
					}
				}
			}

			if len(content) > 0 {
				items = append(items, responses.ResponseInputItemParamOfMessage(content, responses.EasyInputMessageRoleUser))
			}
			items = append(items, toolOutputs...)

		case ports.RoleAssistant:
			if text := msg.Text(); text != "" {
				items = append(items, responses.ResponseInputItemParamOfMessage(text, responses.EasyInputMessageRoleAssistant))
			}
			for _, b := range msg.Blocks {
				if b.Kind == ports.BlockKindToolCall && b.ToolCall != nil {
					args := normalizeToolArgsString(b.ToolCall.Arguments)
					items = append(items, responses.ResponseInputItemParamOfFunctionCall(args, b.ToolCall.ID, b.ToolCall.Name))
				}
			}

		case ports.RoleTool:
			for _, b := range msg.Blocks {
				if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil {
					items = append(items, mapToolOutputItem(*b.ToolOutput))
				}
			}
		}
	}
	return items, nil
}

func mapToolOutputItem(out ports.ToolOutput) responses.ResponseInputItemUnionParam {
	item := responses.ResponseInputItemParamOfFunctionCallOutput(out.Content)
	if item.OfFunctionCallOutput != nil {
		item.OfFunctionCallOutput.CallID = param.NewOpt(out.ToolCallID)
		if out.ToolName != "" {
			item.OfFunctionCallOutput.Name = param.NewOpt(out.ToolName)
		}
	}
	return item
}

func imageBlockToURL(b ports.ContentBlock) (string, error) {
	if u := strings.TrimSpace(b.URL); u != "" {
		return u, nil
	}
	if len(b.Data) > 0 {
		mt := strings.TrimSpace(b.MediaType)
		if mt == "" {
			mt = "image/png"
		}
		return fmt.Sprintf("data:%s;base64,%s", mt, base64.StdEncoding.EncodeToString(b.Data)), nil
	}
	return "", fmt.Errorf("openai: image content block requires URL or Data")
}

func normalizeToolArgsString(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	return trimmed
}

type streamedToolCall struct {
	itemID  string
	callID  string
	name    string
	index   int
	args    strings.Builder
	started bool
	ended   bool
}

type streamAccumulator struct {
	model         string
	text          strings.Builder
	thinking      strings.Builder
	toolOrder     []*streamedToolCall
	toolByItemID  map[string]*streamedToolCall
	toolByOutIdx  map[int64]*streamedToolCall
	usage         ports.TokenUsage
	usageEmitted  bool
	stopReason    ports.StopReason
	sawIncomplete bool
	incompleteWhy string
}

func newStreamAccumulator(model string) *streamAccumulator {
	return &streamAccumulator{
		model:        model,
		toolByItemID: make(map[string]*streamedToolCall),
		toolByOutIdx: make(map[int64]*streamedToolCall),
	}
}

func (a *streamAccumulator) handleEvent(ev responses.ResponseStreamEventUnion) ([]ports.Delta, error) {
	switch ev.Type {
	case "response.output_text.delta":
		if ev.Delta == "" {
			return nil, nil
		}
		a.text.WriteString(ev.Delta)
		return []ports.Delta{{
			Kind:  ports.DeltaText,
			Index: int(ev.OutputIndex),
			Text:  ev.Delta,
		}}, nil

	case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
		if ev.Delta == "" {
			return nil, nil
		}
		a.thinking.WriteString(ev.Delta)
		return []ports.Delta{{
			Kind:  ports.DeltaThinking,
			Index: int(ev.OutputIndex),
			Text:  ev.Delta,
		}}, nil

	case "response.output_item.added":
		if ev.Item.Type != "function_call" {
			return nil, nil
		}
		fc := ev.Item.AsFunctionCall()
		st := a.ensureToolCall(fc.ID, fc.CallID, fc.Name, ev.OutputIndex)
		if !st.started {
			st.started = true
			return []ports.Delta{{
				Kind:       ports.DeltaToolCallStart,
				Index:      st.index,
				ToolCallID: st.callID,
				ToolName:   st.name,
			}}, nil
		}
		return nil, nil

	case "response.function_call_arguments.delta":
		st := a.lookupToolCall(ev.ItemID, ev.OutputIndex)
		if st == nil || ev.Delta == "" {
			return nil, nil
		}
		var out []ports.Delta
		if !st.started {
			st.started = true
			out = append(out, ports.Delta{
				Kind:       ports.DeltaToolCallStart,
				Index:      st.index,
				ToolCallID: st.callID,
				ToolName:   st.name,
			})
		}
		st.args.WriteString(ev.Delta)
		out = append(out, ports.Delta{
			Kind:           ports.DeltaToolCallArgs,
			Index:          st.index,
			ToolCallID:     st.callID,
			ToolName:       st.name,
			ArgumentsDelta: ev.Delta,
		})
		return out, nil

	case "response.function_call_arguments.done":
		st := a.lookupToolCall(ev.ItemID, ev.OutputIndex)
		if st == nil {
			return nil, nil
		}
		return a.finishToolCall(st, ev.Arguments), nil

	case "response.output_item.done":
		if ev.Item.Type != "function_call" {
			return nil, nil
		}
		fc := ev.Item.AsFunctionCall()
		st := a.ensureToolCall(fc.ID, fc.CallID, fc.Name, ev.OutputIndex)
		return a.finishToolCall(st, fc.Arguments), nil

	case "response.completed":
		return a.handleTerminalResponse(ev.Response, false), nil

	case "response.incomplete":
		a.sawIncomplete = true
		a.incompleteWhy = ev.Response.IncompleteDetails.Reason
		return a.handleTerminalResponse(ev.Response, true), nil

	case "response.failed":
		return nil, mapStreamFailure(string(ev.Response.Error.Code), ev.Response.Error.Message)

	case "error":
		errEv := ev.AsError()
		return nil, mapStreamFailure(errEv.Code, errEv.Message)

	default:
		return nil, nil
	}
}

func (a *streamAccumulator) ensureToolCall(itemID, callID, name string, outputIndex int64) *streamedToolCall {
	if st := a.lookupToolCall(itemID, outputIndex); st != nil {
		if st.callID == "" && callID != "" {
			st.callID = callID
		}
		if st.name == "" && name != "" {
			st.name = name
		}
		return st
	}
	resolvedCallID := strings.TrimSpace(callID)
	if resolvedCallID == "" {
		resolvedCallID = strings.TrimSpace(itemID)
	}
	if resolvedCallID == "" {
		resolvedCallID = fmt.Sprintf("call_%d", len(a.toolOrder)+1)
	}
	st := &streamedToolCall{
		itemID: itemID,
		callID: resolvedCallID,
		name:   name,
		index:  len(a.toolOrder),
	}
	a.toolOrder = append(a.toolOrder, st)
	if itemID != "" {
		a.toolByItemID[itemID] = st
	}
	a.toolByOutIdx[outputIndex] = st
	return st
}

func (a *streamAccumulator) lookupToolCall(itemID string, outputIndex int64) *streamedToolCall {
	if itemID != "" {
		if st, ok := a.toolByItemID[itemID]; ok {
			return st
		}
	}
	if st, ok := a.toolByOutIdx[outputIndex]; ok {
		return st
	}
	return nil
}

func (a *streamAccumulator) finishToolCall(st *streamedToolCall, finalArgs string) []ports.Delta {
	var out []ports.Delta
	if !st.started {
		st.started = true
		out = append(out, ports.Delta{
			Kind:       ports.DeltaToolCallStart,
			Index:      st.index,
			ToolCallID: st.callID,
			ToolName:   st.name,
		})
	}
	if st.args.Len() == 0 {
		args := strings.TrimSpace(finalArgs)
		if args == "" {
			args = "{}"
		}
		st.args.WriteString(args)
		out = append(out, ports.Delta{
			Kind:           ports.DeltaToolCallArgs,
			Index:          st.index,
			ToolCallID:     st.callID,
			ToolName:       st.name,
			ArgumentsDelta: args,
		})
	}
	if !st.ended {
		st.ended = true
		out = append(out, ports.Delta{
			Kind:       ports.DeltaToolCallEnd,
			Index:      st.index,
			ToolCallID: st.callID,
			ToolName:   st.name,
		})
	}
	return out
}

func (a *streamAccumulator) handleTerminalResponse(resp responses.Response, incomplete bool) []ports.Delta {
	if string(resp.Model) != "" {
		a.model = string(resp.Model)
	}
	u := mapUsage(resp.Usage)
	if u.InputTokens > 0 || u.OutputTokens > 0 || u.TotalTokens > 0 {
		a.usage = u
	}

	var out []ports.Delta
	for _, st := range a.toolOrder {
		out = append(out, a.finishToolCall(st, "")...)
	}

	if !a.usageEmitted && (a.usage.InputTokens > 0 || a.usage.OutputTokens > 0 || a.usage.TotalTokens > 0) {
		a.usageEmitted = true
		uCopy := a.usage
		out = append(out, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &uCopy,
		})
	}

	a.stopReason = deriveStopReason(len(a.toolOrder) > 0, incomplete, resp.IncompleteDetails.Reason)
	return out
}

func (a *streamAccumulator) finalize(fallbackModel string) ([]ports.Delta, *ports.Message) {
	var trailing []ports.Delta
	for _, st := range a.toolOrder {
		trailing = append(trailing, a.finishToolCall(st, "")...)
	}
	if !a.usageEmitted && (a.usage.InputTokens > 0 || a.usage.OutputTokens > 0 || a.usage.TotalTokens > 0) {
		a.usageEmitted = true
		uCopy := a.usage
		trailing = append(trailing, ports.Delta{
			Kind:  ports.DeltaUsage,
			Usage: &uCopy,
		})
	}

	var blocks []ports.ContentBlock
	if thinking := a.thinking.String(); thinking != "" {
		blocks = append(blocks, ports.ContentBlock{
			Kind: ports.BlockKindThinking,
			Text: thinking,
		})
	}
	if text := a.text.String(); text != "" {
		blocks = append(blocks, ports.TextBlock(text))
	}
	for _, st := range a.toolOrder {
		rawArgs := strings.TrimSpace(st.args.String())
		if rawArgs == "" || !json.Valid([]byte(rawArgs)) {
			rawArgs = "{}"
		}
		blocks = append(blocks, ports.ToolCallBlock(ports.ToolCall{
			ID:        st.callID,
			Name:      st.name,
			Arguments: json.RawMessage(rawArgs),
		}))
	}

	stopReason := a.stopReason
	if stopReason == "" {
		stopReason = deriveStopReason(len(a.toolOrder) > 0, a.sawIncomplete, a.incompleteWhy)
	}

	model := a.model
	if model == "" {
		model = fallbackModel
	}

	msg := &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     blocks,
		Usage:      a.usage,
		StopReason: stopReason,
		Model:      model,
	}
	return trailing, msg
}

func mapUsage(u responses.ResponseUsage) ports.TokenUsage {
	inTok := int(u.InputTokens)
	outTok := int(u.OutputTokens)
	total := int(u.TotalTokens)
	if total == 0 && (inTok > 0 || outTok > 0) {
		total = inTok + outTok
	}
	return ports.TokenUsage{
		InputTokens:     inTok,
		OutputTokens:    outTok,
		CacheReadTokens: int(u.InputTokensDetails.CachedTokens),
		TotalTokens:     total,
	}
}

func deriveStopReason(hasTools, incomplete bool, incompleteReason string) ports.StopReason {
	if hasTools {
		return ports.StopReasonToolUse
	}
	if incomplete {
		switch incompleteReason {
		case "max_output_tokens":
			return ports.StopReasonMaxTokens
		case "content_filter":
			return ports.StopReasonBlocked
		}
	}
	return ports.StopReasonEndTurn
}

func mapStreamFailure(code, message string) error {
	cleanMsg := telemetry.ScrubString(strings.TrimSpace(message), false)
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "rate_limit_exceeded":
		return &engine.RateLimitError{Message: cleanMsg}
	case "invalid_api_key", "authentication_error":
		return fmt.Errorf("%w: %s", engine.ErrAuth, code)
	default:
		if code != "" && cleanMsg != "" {
			return fmt.Errorf("openai: stream error (%s): %s", code, cleanMsg)
		}
		if cleanMsg != "" {
			return fmt.Errorf("openai: stream error: %s", cleanMsg)
		}
		return fmt.Errorf("openai: stream failed")
	}
}
