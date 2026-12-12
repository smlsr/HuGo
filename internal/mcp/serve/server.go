// Package serve implements HUGO's stdio Model Context Protocol (MCP) server
// (`hugo mcp serve`). It exposes a strictly bounded, non-privileged tool set
// (list_bots, send_message, read_transcript, list_routines, run_routine) backed
// by generated OpenAPI and AsyncAPI types, explicitly excluding approvals,
// deletion, settings mutation, and credential/secret access.
package serve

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
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultProtocolVersion is the MCP JSON-RPC protocol version advertised
	// when the client does not specify one during initialize.
	DefaultProtocolVersion = "2025-03-26"

	// ServerName is the serverInfo.name reported during initialize.
	ServerName = "hugo"

	// MaxLineBytes bounds incoming JSON-RPC stdio frames.
	MaxLineBytes = 4 << 20 // 4 MiB

	// MaxResultBytes caps tool text responses to keep MCP replies bounded.
	MaxResultBytes = 64 * 1024 // 64 KiB

	maxHTTPBodyBytes = 8 << 20 // 8 MiB
)

// Exact allowed tool names exposed by `hugo mcp serve`.
// Approvals, deletions, settings mutations, and credentials/secrets are
// intentionally excluded from this set.
const (
	ToolListBots       = "list_bots"
	ToolSendMessage    = "send_message"
	ToolReadTranscript = "read_transcript"
	ToolListRoutines   = "list_routines"
	ToolRunRoutine     = "run_routine"
)

var ulidPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// Backend executes the five allowed HUGO operations for the MCP server.
// Production wires APIBackend (wrapping generated *gen.ClientWithResponses);
// tests may inject fakes or point APIBackend at a fake HTTP/Unix socket server.
type Backend interface {
	ListBots(ctx context.Context, limit int, cursor string) ([]gen.Bot, string, error)
	SendMessage(ctx context.Context, botRef, text, conversationID, idempotencyKey string) (SendMessageOutcome, error)
	ReadTranscript(ctx context.Context, conversationID string, limit int, cursor string) (json.RawMessage, error)
	ListRoutines(ctx context.Context, botRef string, limit int, cursor string) ([]gen.Routine, string, error)
	RunRoutine(ctx context.Context, routineID, idempotencyKey string) (json.RawMessage, error)
}

// SendMessageOutcome is the structured result returned by Backend.SendMessage.
type SendMessageOutcome struct {
	BotID          string `json:"bot_id"`
	ConversationID string `json:"conversation_id"`
	RunID          string `json:"run_id,omitempty"`
	Status         string `json:"status"`
	Reply          string `json:"reply,omitempty"`
	AccountID      string `json:"account_id,omitempty"`
}

// AllowedTools returns a fresh copy of the exact bounded tool catalog exposed
// by `hugo mcp serve` in deterministic order.
func AllowedTools() []ports.MCPTool {
	notDestructive := false
	closedWorld := false

	return []ports.MCPTool{
		{
			Name:        ToolListBots,
			Title:       "List Bots",
			Description: "List HUGO bots visible to the current identity.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Maximum bots to return (1-200)"},"cursor":{"type":"string","description":"Pagination cursor"}},"additionalProperties":false}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "List Bots",
				ReadOnlyHint:    true,
				DestructiveHint: &notDestructive,
				IdempotentHint:  true,
				OpenWorldHint:   &closedWorld,
			},
		},
		{
			Name:        ToolSendMessage,
			Title:       "Send Message",
			Description: "Send a message to a HUGO bot (by ID or name) and return its reply.",
			InputSchema: json.RawMessage(`{"type":"object","required":["bot","text"],"properties":{"bot":{"type":"string","minLength":1,"description":"Bot ID or friendly name (e.g. atlas)"},"text":{"type":"string","minLength":1,"description":"Message text to send to the bot"},"conversation_id":{"type":"string","description":"Optional existing conversation ID"},"idempotency_key":{"type":"string","description":"Optional idempotency key for safe retries"}},"additionalProperties":false}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "Send Message",
				ReadOnlyHint:    false,
				DestructiveHint: &notDestructive,
				IdempotentHint:  false,
				OpenWorldHint:   &closedWorld,
			},
		},
		{
			Name:        ToolReadTranscript,
			Title:       "Read Transcript",
			Description: "Read messages from a HUGO bot conversation transcript.",
			InputSchema: json.RawMessage(`{"type":"object","required":["conversation_id"],"properties":{"conversation_id":{"type":"string","minLength":1,"description":"Conversation ID to read"},"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Maximum messages to return (1-200)"},"cursor":{"type":"string","description":"Pagination cursor"}},"additionalProperties":false}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "Read Transcript",
				ReadOnlyHint:    true,
				DestructiveHint: &notDestructive,
				IdempotentHint:  true,
				OpenWorldHint:   &closedWorld,
			},
		},
		{
			Name:        ToolListRoutines,
			Title:       "List Routines",
			Description: "List routines defined on a HUGO bot.",
			InputSchema: json.RawMessage(`{"type":"object","required":["bot"],"properties":{"bot":{"type":"string","minLength":1,"description":"Bot ID or friendly name"},"limit":{"type":"integer","minimum":1,"maximum":200,"description":"Maximum routines to return (1-200)"},"cursor":{"type":"string","description":"Pagination cursor"}},"additionalProperties":false}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "List Routines",
				ReadOnlyHint:    true,
				DestructiveHint: &notDestructive,
				IdempotentHint:  true,
				OpenWorldHint:   &closedWorld,
			},
		},
		{
			Name:        ToolRunRoutine,
			Title:       "Run Routine",
			Description: "Trigger an immediate run of a HUGO routine by ID.",
			InputSchema: json.RawMessage(`{"type":"object","required":["routine_id"],"properties":{"routine_id":{"type":"string","minLength":1,"description":"Routine ID to run now"},"idempotency_key":{"type":"string","description":"Optional idempotency key for safe retries"}},"additionalProperties":false}`),
			Annotations: &ports.ToolAnnotations{
				Title:           "Run Routine",
				ReadOnlyHint:    false,
				DestructiveHint: &notDestructive,
				IdempotentHint:  true,
				OpenWorldHint:   &closedWorld,
			},
		},
	}
}

// Option customizes a Server instance.
type Option func(*Server)

// WithLogger sets the structured slog.Logger used for mcp.mcp_serve events.
func WithLogger(logger *slog.Logger) Option {
	return func(s *Server) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// Server serves the MCP JSON-RPC 2.0 protocol over stdio (newline-delimited JSON).
type Server struct {
	backend Backend
	logger  *slog.Logger
	writeMu sync.Mutex
}

// NewServer constructs a stdio MCP server backed by backend.
func NewServer(backend Backend, opts ...Option) *Server {
	s := &Server{
		backend: backend,
		logger:  telemetry.NewLogger("hugo-mcp", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge()),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Serve reads newline-delimited JSON-RPC 2.0 frames from in and writes responses
// to out until EOF or ctx cancellation.
func (s *Server) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if s.backend == nil {
		return errors.New("mcp serve: backend is nil")
	}
	if in == nil || out == nil {
		return errors.New("mcp serve: stdio streams must not be nil")
	}

	s.emit(ctx, "", "", "", "serve_started")

	reader := bufio.NewReaderSize(in, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			s.emit(ctx, "", "", "", "serve_cancelled")
			return nil
		}

		line, tooLong, err := readBoundedLine(reader, MaxLineBytes)
		if tooLong {
			if wErr := s.writeResponse(out, rpcError(nil, -32600, "request exceeds maximum line size")); wErr != nil {
				return wErr
			}
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			s.emit(ctx, "", "", "", "serve_read_error")
			return fmt.Errorf("mcp serve: read stdin: %w", err)
		}

		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			if err := s.handleFrame(ctx, trimmed, out); err != nil {
				return err
			}
		}

		if errors.Is(err, io.EOF) {
			s.emit(ctx, "", "", "", "serve_eof")
			return nil
		}
	}
}

func readBoundedLine(r *bufio.Reader, maxBytes int) (line []byte, tooLong bool, err error) {
	for {
		frag, isPrefix, readErr := r.ReadLine()
		if len(frag) > 0 {
			if !tooLong {
				if len(line)+len(frag) > maxBytes {
					tooLong = true
					line = nil
				} else {
					line = append(line, frag...)
				}
			}
		}
		if readErr != nil {
			return line, tooLong, readErr
		}
		if !isPrefix {
			return line, tooLong, nil
		}
	}
}

func (s *Server) handleFrame(ctx context.Context, raw []byte, out io.Writer) error {
	if raw[0] == '[' {
		var batch []jsonRPCRequest
		if err := json.Unmarshal(raw, &batch); err != nil || len(batch) == 0 {
			return s.writeResponse(out, rpcError(nil, -32700, "parse error: invalid JSON-RPC batch"))
		}
		responses := make([]jsonRPCResponse, 0, len(batch))
		for _, req := range batch {
			if resp, ok := s.dispatch(ctx, req); ok {
				responses = append(responses, resp)
			}
		}
		if len(responses) == 0 {
			return nil
		}
		return s.writeJSONLine(out, responses)
	}

	var req jsonRPCRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return s.writeResponse(out, rpcError(nil, -32700, "parse error: invalid JSON"))
	}
	if resp, ok := s.dispatch(ctx, req); ok {
		return s.writeResponse(out, resp)
	}
	return nil
}

func (s *Server) dispatch(ctx context.Context, req jsonRPCRequest) (jsonRPCResponse, bool) {
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return rpcError(req.ID, -32600, "invalid JSON-RPC 2.0 request"), true
	}

	if req.Method == "notifications/initialized" || (strings.HasPrefix(req.Method, "notifications/") && isNotification(req.ID)) {
		return jsonRPCResponse{}, false
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		protoVer := strings.TrimSpace(params.ProtocolVersion)
		if protoVer == "" {
			protoVer = DefaultProtocolVersion
		}
		s.emit(ctx, "", "", "", "initialize_ok")
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protoVer,
				"capabilities": map[string]any{
					"tools": map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": buildinfo.FullVersion(),
				},
			},
		}, true

	case "ping":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, true

	case "tools/list":
		s.emit(ctx, "", "", "", "tools_list_ok")
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": AllowedTools()},
		}, true

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return rpcError(req.ID, -32602, "invalid params: tool name is required"), true
		}
		res, rpcErr := s.callTool(ctx, strings.TrimSpace(params.Name), params.Arguments)
		if rpcErr != nil {
			return jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   rpcErr,
			}, true
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}, true

	default:
		return rpcError(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method)), true
	}
}

func (s *Server) callTool(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, *jsonRPCError) {
	if args == nil {
		args = map[string]any{}
	}

	switch name {
	case ToolListBots:
		if err := rejectUnknownKeys(args, "limit", "cursor"); err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		limit, err := optionalLimit(args)
		if err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		cursor := optionalString(args, "cursor")
		items, nextCursor, err := s.backend.ListBots(ctx, limit, cursor)
		if err != nil {
			s.emit(ctx, "", "", "", "list_bots_error")
			return toolErrorResult(err), nil
		}
		payload := map[string]any{"items": items}
		if nextCursor != "" {
			payload["next_cursor"] = nextCursor
		}
		s.emit(ctx, "", "", "", "list_bots_ok")
		return jsonToolResult(payload), nil

	case ToolSendMessage:
		if err := rejectUnknownKeys(args, "bot", "text", "conversation_id", "idempotency_key"); err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		botRef := optionalString(args, "bot")
		text := optionalString(args, "text")
		if botRef == "" || text == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "send_message requires non-empty bot and text"}
		}
		convID := optionalString(args, "conversation_id")
		idemKey := optionalString(args, "idempotency_key")

		outcome, err := s.backend.SendMessage(ctx, botRef, text, convID, idemKey)
		if err != nil {
			s.emit(ctx, "", "", "", "send_message_error")
			return toolErrorResult(err), nil
		}
		s.emit(ctx, outcome.AccountID, outcome.BotID, outcome.RunID, "send_message_ok")

		display := outcome.Reply
		if display == "" {
			if outcome.Status == "queued" {
				display = fmt.Sprintf("Message queued (bot offline, conversation=%s).", outcome.ConversationID)
			} else {
				display = fmt.Sprintf("Message accepted (status=%s).", outcome.Status)
			}
		}
		display = boundToolText(display)
		structured, _ := json.Marshal(outcome)
		return &ports.MCPToolResult{
			Content: []ports.MCPContent{
				{Type: "text", Text: display},
			},
			StructuredContent: structured,
		}, nil

	case ToolReadTranscript:
		if err := rejectUnknownKeys(args, "conversation_id", "limit", "cursor"); err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		convID := optionalString(args, "conversation_id")
		if convID == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "read_transcript requires conversation_id"}
		}
		limit, err := optionalLimit(args)
		if err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		cursor := optionalString(args, "cursor")

		raw, err := s.backend.ReadTranscript(ctx, convID, limit, cursor)
		if err != nil {
			s.emit(ctx, "", "", "", "read_transcript_error")
			return toolErrorResult(err), nil
		}
		s.emit(ctx, "", "", "", "read_transcript_ok")
		return rawJSONToolResult(raw), nil

	case ToolListRoutines:
		if err := rejectUnknownKeys(args, "bot", "limit", "cursor"); err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		botRef := optionalString(args, "bot")
		if botRef == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "list_routines requires bot"}
		}
		limit, err := optionalLimit(args)
		if err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		cursor := optionalString(args, "cursor")

		items, nextCursor, err := s.backend.ListRoutines(ctx, botRef, limit, cursor)
		if err != nil {
			s.emit(ctx, "", "", "", "list_routines_error")
			return toolErrorResult(err), nil
		}
		payload := map[string]any{"items": items}
		if nextCursor != "" {
			payload["next_cursor"] = nextCursor
		}
		botID := ""
		if len(items) > 0 {
			botID = derefString(items[0].BotId)
		}
		s.emit(ctx, "", botID, "", "list_routines_ok")
		return jsonToolResult(payload), nil

	case ToolRunRoutine:
		if err := rejectUnknownKeys(args, "routine_id", "idempotency_key"); err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		routineID := optionalString(args, "routine_id")
		if routineID == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "run_routine requires routine_id"}
		}
		idemKey := optionalString(args, "idempotency_key")

		raw, err := s.backend.RunRoutine(ctx, routineID, idemKey)
		if err != nil {
			s.emit(ctx, "", "", "", "run_routine_error")
			return toolErrorResult(err), nil
		}
		s.emit(ctx, "", "", "", "run_routine_ok")
		return rawJSONToolResult(raw), nil

	default:
		s.emit(ctx, "", "", "", "tool_denied")
		return nil, &jsonRPCError{
			Code:    -32602,
			Message: fmt.Sprintf("%s: %s", ports.ErrUnknownTool.Error(), name),
		}
	}
}

func (s *Server) emit(ctx context.Context, accountID, botID, runID, outcome string) {
	s.logger.InfoContext(ctx, "mcp.mcp_serve",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func (s *Server) writeResponse(out io.Writer, resp jsonRPCResponse) error {
	return s.writeJSONLine(out, resp)
}

func (s *Server) writeJSONLine(out io.Writer, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, err = out.Write(raw)
	return err
}

func rpcError(id json.RawMessage, code int, message string) jsonRPCResponse {
	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &jsonRPCError{
			Code:    code,
			Message: telemetry.ScrubString(message, false),
		},
	}
}

func isNotification(id json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(id))
	return trimmed == "" || trimmed == "null"
}

func toolErrorResult(err error) *ports.MCPToolResult {
	msg := telemetry.ScrubString(err.Error(), true)
	return &ports.MCPToolResult{
		IsError: true,
		Content: []ports.MCPContent{
			{Type: "text", Text: boundToolText(msg)},
		},
	}
}

func jsonToolResult(v any) *ports.MCPToolResult {
	raw, err := json.Marshal(v)
	if err != nil {
		return toolErrorResult(err)
	}
	return rawJSONToolResult(raw)
}

func rawJSONToolResult(raw []byte) *ports.MCPToolResult {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	res := &ports.MCPToolResult{
		Content: []ports.MCPContent{
			{Type: "text", Text: boundToolText(string(trimmed))},
		},
	}
	if len(trimmed) <= MaxResultBytes && json.Valid(trimmed) {
		res.StructuredContent = json.RawMessage(trimmed)
	}
	return res
}

func boundToolText(s string) string {
	scrubbed := telemetry.ScrubString(s, false)
	if len(scrubbed) <= MaxResultBytes {
		return scrubbed
	}
	const suffix = "\n...[truncated]"
	limit := MaxResultBytes - len(suffix)
	if limit < 0 {
		limit = 0
	}
	cut := scrubbed[:limit]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut + suffix
}

func rejectUnknownKeys(args map[string]any, allowed ...string) error {
	set := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		set[k] = struct{}{}
	}
	for k := range args {
		if _, ok := set[k]; !ok {
			return fmt.Errorf("unexpected argument %q", k)
		}
	}
	return nil
}

func optionalString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func optionalLimit(args map[string]any) (int, error) {
	v, ok := args["limit"]
	if !ok || v == nil {
		return 0, nil
	}
	switch n := v.(type) {
	case float64:
		if n != float64(int(n)) || int(n) < 1 || int(n) > 200 {
			return 0, errors.New("limit must be an integer between 1 and 200")
		}
		return int(n), nil
	case int:
		if n < 1 || n > 200 {
			return 0, errors.New("limit must be an integer between 1 and 200")
		}
		return n, nil
	default:
		return 0, errors.New("limit must be an integer between 1 and 200")
	}
}

// APIBackend implements Backend on top of generated OpenAPI clients
// (*gen.ClientWithResponses) and generated AsyncAPI event envelopes.
type APIBackend struct {
	client       *gen.ClientWithResponses
	streamClient *gen.ClientWithResponses
	idemKeyFn    func() string
}

// NewAPIBackend builds a Backend backed by generated HUGO API clients.
func NewAPIBackend(client, streamClient *gen.ClientWithResponses, idemKeyFn func() string) *APIBackend {
	if streamClient == nil {
		streamClient = client
	}
	if idemKeyFn == nil {
		idemKeyFn = uuid.NewString
	}
	return &APIBackend{
		client:       client,
		streamClient: streamClient,
		idemKeyFn:    idemKeyFn,
	}
}

func (b *APIBackend) nextIdemKey(override string) gen.IdempotencyKey {
	if s := strings.TrimSpace(override); s != "" {
		return s
	}
	return b.idemKeyFn()
}

// ListBots calls GET /api/v1/bots.
func (b *APIBackend) ListBots(ctx context.Context, limit int, cursor string) ([]gen.Bot, string, error) {
	params := &gen.ListBotsParams{}
	if limit > 0 {
		l := gen.Limit(limit)
		params.Limit = &l
	}
	if cursor != "" {
		c := gen.Cursor(cursor)
		params.Cursor = &c
	}
	resp, err := b.client.ListBotsWithResponse(ctx, params)
	if err != nil {
		return nil, "", fmt.Errorf("list bots: %w", err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, "", formatAPIError("list bots", resp.StatusCode(), resp.Body)
	}
	items := resp.JSON200.Items
	if items == nil {
		items = []gen.Bot{}
	}
	return items, derefString(resp.JSON200.NextCursor), nil
}

// SendMessage resolves the bot, ensures a conversation, posts the user message,
// and streams run events until completion to collect the reply text.
func (b *APIBackend) SendMessage(ctx context.Context, botRef, text, conversationID, idempotencyKey string) (SendMessageOutcome, error) {
	botID, err := b.resolveBotID(ctx, botRef)
	if err != nil {
		return SendMessageOutcome{}, err
	}

	convID := strings.TrimSpace(conversationID)
	if convID == "" {
		createKey := b.nextIdemKey("")
		convResp, err := b.client.CreateConversationWithResponse(ctx, botID, &gen.CreateConversationParams{
			IdempotencyKey: &createKey,
		}, gen.CreateConversationJSONRequestBody{
			"kind": "direct",
		})
		if err != nil {
			return SendMessageOutcome{}, fmt.Errorf("create conversation: %w", err)
		}
		if convResp.StatusCode() == http.StatusOK && convResp.JSON200 != nil {
			convID = derefString(convResp.JSON200.Id)
		} else if convResp.StatusCode() == http.StatusCreated && len(convResp.Body) > 0 {
			var conv gen.Conversation
			if uErr := json.Unmarshal(convResp.Body, &conv); uErr == nil {
				convID = derefString(conv.Id)
			}
		}
		if convID == "" {
			if convResp.StatusCode() < 200 || convResp.StatusCode() >= 300 {
				return SendMessageOutcome{}, formatAPIError("create conversation", convResp.StatusCode(), convResp.Body)
			}
			return SendMessageOutcome{}, errors.New("create conversation returned empty id")
		}
	}

	sendKey := b.nextIdemKey(idempotencyKey)
	sendResp, err := b.client.SendMessageWithResponse(ctx, convID, &gen.SendMessageParams{
		IdempotencyKey: &sendKey,
	}, gen.SendMessageJSONRequestBody{
		"content": text,
		"blocks": []map[string]any{
			{"kind": "text", "text": text},
		},
	})
	if err != nil {
		return SendMessageOutcome{}, fmt.Errorf("send message: %w", err)
	}

	if sendResp.StatusCode() == http.StatusAccepted {
		return SendMessageOutcome{
			BotID:          botID,
			ConversationID: convID,
			Status:         "queued",
		}, nil
	}
	if sendResp.StatusCode() < 200 || sendResp.StatusCode() >= 300 {
		return SendMessageOutcome{}, formatAPIError("send message", sendResp.StatusCode(), sendResp.Body)
	}

	runID := extractRunID(sendResp.Body, sendResp.HTTPResponse)
	if runID == "" {
		fields := decodeJSONMap(sendResp.Body)
		if reply := firstStringField(fields, "text", "reply", "content"); reply != "" {
			return SendMessageOutcome{
				BotID:          botID,
				ConversationID: convID,
				Status:         "finished",
				Reply:          reply,
			}, nil
		}
		return SendMessageOutcome{}, errors.New("send message response missing run_id")
	}

	httpResp, err := b.streamClient.ClientInterface.StreamRunEvents(ctx, runID, nil, func(_ context.Context, req *http.Request) error {
		req.Header.Set("Accept", "text/event-stream, application/x-ndjson, application/json")
		return nil
	})
	if err != nil {
		return SendMessageOutcome{}, fmt.Errorf("stream run events: %w", err)
	}
	defer func() { _ = httpResp.Body.Close() }()

	if httpResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(httpResp.Body, 1<<20))
		return SendMessageOutcome{}, formatAPIError("stream run events", httpResp.StatusCode, body)
	}

	reply, accountID, status, err := collectRunStream(httpResp.Header.Get("Content-Type"), httpResp.Body, runID)
	if err != nil {
		return SendMessageOutcome{}, err
	}
	return SendMessageOutcome{
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
		Status:         status,
		Reply:          reply,
		AccountID:      accountID,
	}, nil
}

// ReadTranscript calls GET /api/v1/conversations/{conversationId}/messages.
func (b *APIBackend) ReadTranscript(ctx context.Context, conversationID string, limit int, cursor string) (json.RawMessage, error) {
	params := &gen.ListMessagesParams{}
	if limit > 0 {
		l := gen.Limit(limit)
		params.Limit = &l
	}
	if cursor != "" {
		c := gen.Cursor(cursor)
		params.Cursor = &c
	}
	resp, err := b.client.ListMessagesWithResponse(ctx, conversationID, params)
	if err != nil {
		return nil, fmt.Errorf("read transcript: %w", err)
	}
	if resp.StatusCode() != http.StatusOK {
		return nil, formatAPIError("read transcript", resp.StatusCode(), resp.Body)
	}
	trimmed := bytes.TrimSpace(resp.Body)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return json.RawMessage(`{"items":[]}`), nil
	}
	return json.RawMessage(trimmed), nil
}

// ListRoutines resolves botRef and calls GET /api/v1/bots/{botId}/routines.
func (b *APIBackend) ListRoutines(ctx context.Context, botRef string, limit int, cursor string) ([]gen.Routine, string, error) {
	botID, err := b.resolveBotID(ctx, botRef)
	if err != nil {
		return nil, "", err
	}
	params := &gen.ListRoutinesParams{}
	if limit > 0 {
		l := gen.Limit(limit)
		params.Limit = &l
	}
	if cursor != "" {
		c := gen.Cursor(cursor)
		params.Cursor = &c
	}
	resp, err := b.client.ListRoutinesWithResponse(ctx, botID, params)
	if err != nil {
		return nil, "", fmt.Errorf("list routines: %w", err)
	}
	if resp.StatusCode() != http.StatusOK || resp.JSON200 == nil {
		return nil, "", formatAPIError("list routines", resp.StatusCode(), resp.Body)
	}
	items := resp.JSON200.Items
	if items == nil {
		items = []gen.Routine{}
	}
	return items, derefString(resp.JSON200.NextCursor), nil
}

// RunRoutine calls POST /api/v1/routines/{routineId}/run with an Idempotency-Key.
func (b *APIBackend) RunRoutine(ctx context.Context, routineID, idempotencyKey string) (json.RawMessage, error) {
	idemKey := b.nextIdemKey(idempotencyKey)
	resp, err := b.client.RunRoutineNowWithResponse(ctx, routineID, &gen.RunRoutineNowParams{
		IdempotencyKey: &idemKey,
	}, gen.RunRoutineNowJSONRequestBody{})
	if err != nil {
		return nil, fmt.Errorf("run routine: %w", err)
	}
	if resp.StatusCode() < 200 || resp.StatusCode() >= 300 {
		return nil, formatAPIError("run routine", resp.StatusCode(), resp.Body)
	}
	trimmed := bytes.TrimSpace(resp.Body)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return json.RawMessage(`{"status":"triggered"}`), nil
	}
	return json.RawMessage(trimmed), nil
}

func (b *APIBackend) resolveBotID(ctx context.Context, ref string) (string, error) {
	if ulidPattern.MatchString(ref) {
		return ref, nil
	}
	items, _, err := b.ListBots(ctx, 200, "")
	if err != nil {
		return "", err
	}
	for _, bot := range items {
		if strings.EqualFold(derefString(bot.Name), ref) || derefString(bot.Id) == ref {
			if id := derefString(bot.Id); id != "" {
				return id, nil
			}
		}
	}
	return ref, nil
}

func collectRunStream(contentType string, r io.Reader, runID string) (reply, accountID, status string, err error) {
	ct := strings.ToLower(contentType)
	var deltaBuf strings.Builder
	var fallbackBuf strings.Builder
	status = "finished"

	applyFrame := func(raw []byte) (bool, error) {
		env, ev, decErr := gen.DecodeEventEnvelope(raw)
		if decErr != nil {
			return false, fmt.Errorf("decode stream event: %w", decErr)
		}
		if env.AccountID != "" {
			accountID = env.AccountID
		}
		switch e := ev.(type) {
		case *gen.RunDeltaEvent:
			if e.Text != "" {
				deltaBuf.WriteString(e.Text)
			}
		case *gen.MessageCreatedEvent:
			if strings.EqualFold(e.Role, "assistant") {
				for _, blk := range e.Blocks {
					if blk.Text != "" {
						fallbackBuf.WriteString(blk.Text)
					}
				}
			}
		case *gen.RunFinishedEvent:
			status = "finished"
			return true, nil
		case *gen.RunFailedEvent:
			msg := telemetry.ScrubString(strings.TrimSpace(e.ErrorMessage), false)
			if msg == "" {
				msg = strings.TrimSpace(e.ErrorCode)
			}
			if msg == "" {
				msg = "run failed"
			}
			return true, fmt.Errorf("run %s failed: %s", runID, msg)
		case *gen.RunCancelledEvent:
			return true, fmt.Errorf("run %s cancelled", runID)
		case *gen.RunInterruptedEvent:
			return true, fmt.Errorf("run %s interrupted", runID)
		}
		return false, nil
	}

	if strings.Contains(ct, "application/json") && !strings.Contains(ct, "ndjson") {
		raw, readErr := io.ReadAll(io.LimitReader(r, maxHTTPBodyBytes))
		if readErr != nil {
			return "", "", "", fmt.Errorf("read run events: %w", readErr)
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 {
			var frames []json.RawMessage
			if trimmed[0] == '[' {
				if err := json.Unmarshal(trimmed, &frames); err != nil {
					return "", "", "", fmt.Errorf("decode run events array: %w", err)
				}
			} else {
				var wrapper struct {
					Items []json.RawMessage `json:"items"`
				}
				if err := json.Unmarshal(trimmed, &wrapper); err == nil && len(wrapper.Items) > 0 {
					frames = wrapper.Items
				} else {
					frames = []json.RawMessage{trimmed}
				}
			}
			for _, frame := range frames {
				done, fErr := applyFrame(frame)
				if fErr != nil {
					return "", "", "", fErr
				}
				if done {
					break
				}
			}
		}
	} else {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		isSSE := strings.Contains(ct, "text/event-stream")
		var sseBuf []string

		flushSSE := func() (bool, error) {
			if len(sseBuf) == 0 {
				return false, nil
			}
			payload := strings.TrimSpace(strings.Join(sseBuf, "\n"))
			sseBuf = sseBuf[:0]
			if payload == "" || payload == "[DONE]" {
				return payload == "[DONE]", nil
			}
			return applyFrame([]byte(payload))
		}

		for scanner.Scan() {
			line := strings.TrimRight(scanner.Text(), "\r")
			if isSSE || strings.HasPrefix(line, "data:") || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") || strings.HasPrefix(line, ":") {
				isSSE = true
				if line == "" {
					done, fErr := flushSSE()
					if fErr != nil {
						return "", "", "", fErr
					}
					if done {
						break
					}
					continue
				}
				if strings.HasPrefix(line, ":") {
					continue
				}
				if strings.HasPrefix(line, "data:") {
					sseBuf = append(sseBuf, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
				}
				continue
			}

			trimmed := strings.TrimSpace(line)
			if trimmed == "" {
				continue
			}
			done, fErr := applyFrame([]byte(trimmed))
			if fErr != nil {
				return "", "", "", fErr
			}
			if done {
				break
			}
		}
		if sErr := scanner.Err(); sErr != nil {
			return "", "", "", fmt.Errorf("read run stream: %w", sErr)
		}
		if _, fErr := flushSSE(); fErr != nil {
			return "", "", "", fErr
		}
	}

	reply = deltaBuf.String()
	if reply == "" {
		reply = fallbackBuf.String()
	}
	return reply, accountID, status, nil
}

func extractRunID(body []byte, resp *http.Response) string {
	if resp != nil {
		if h := strings.TrimSpace(resp.Header.Get("X-Hugo-Run-Id")); h != "" {
			return h
		}
	}
	fields := decodeJSONMap(body)
	if id := firstStringField(fields, "run_id"); id != "" {
		return id
	}
	if nested, ok := fields["run"].(map[string]any); ok {
		if id := firstStringField(nested, "id", "run_id"); id != "" {
			return id
		}
	}
	return ""
}

func formatAPIError(op string, status int, body []byte) error {
	redactEmails := status == http.StatusUnauthorized || status == http.StatusForbidden
	if len(body) > 0 {
		var prob gen.Problem
		if err := json.Unmarshal(body, &prob); err == nil && (prob.Code != "" || prob.Title != "") {
			code := strings.TrimSpace(prob.Code)
			if code == "" {
				code = strings.TrimSpace(prob.Title)
			}
			detail := ""
			if prob.Detail != nil {
				detail = telemetry.ScrubString(strings.TrimSpace(*prob.Detail), redactEmails)
			}
			if detail != "" {
				return fmt.Errorf("%s failed (HTTP %d %s): %s", op, status, code, detail)
			}
			return fmt.Errorf("%s failed (HTTP %d %s)", op, status, code)
		}
	}
	return fmt.Errorf("%s failed (HTTP %d)", op, status)
}

func decodeJSONMap(body []byte) map[string]any {
	if len(body) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return nil
	}
	return m
}

func firstStringField(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
