package extras

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// MaxPromptResultBytes caps expanded MCP prompt text returned to a conversation (64 KiB).
	MaxPromptResultBytes = 64 * 1024

	// DefaultPromptHTTPTimeout bounds direct prompts/get JSON-RPC HTTP requests.
	DefaultPromptHTTPTimeout = 15 * time.Second
)

var (
	// ErrUnknownSlashCommand indicates no visible MCP prompt matches the requested slash command.
	ErrUnknownSlashCommand = fmt.Errorf("mcp extras: unknown slash command: %w", ports.ErrNotFound)

	// ErrAmbiguousSlashCommand indicates multiple visible MCP servers expose the same short prompt name.
	ErrAmbiguousSlashCommand = fmt.Errorf("mcp extras: ambiguous slash command; specify /<server>:<prompt>: %w", ports.ErrConflict)

	// ErrMissingPromptArgument indicates a required MCP prompt argument was omitted.
	ErrMissingPromptArgument = fmt.Errorf("mcp extras: missing required prompt argument: %w", ports.ErrInvalidInput)

	// ErrUnknownPromptArgument indicates an unrecognized named argument was supplied to a prompt.
	ErrUnknownPromptArgument = fmt.Errorf("mcp extras: unknown prompt argument: %w", ports.ErrInvalidInput)
)

// PromptMessage represents one message returned by an MCP server's prompts/get RPC.
type PromptMessage struct {
	Role    string           `json:"role"`
	Content ports.MCPContent `json:"content"`
}

// PromptResult is the structured outcome of an MCP prompts/get call.
type PromptResult struct {
	Description string          `json:"description,omitempty"`
	Messages    []PromptMessage `json:"messages,omitempty"`
}

// PromptGetterSession is an optional extension interface implemented by MCP
// sessions that support the MCP `prompts/get` JSON-RPC method directly.
type PromptGetterSession interface {
	GetPrompt(ctx context.Context, name string, args map[string]string) (*PromptResult, error)
}

// SlashCommand describes one MCP prompt exposed to a bot's chat composer as a slash command.
type SlashCommand struct {
	// Command is the canonical, collision-free slash command ("/<server>:<prompt>").
	Command string `json:"command"`
	// Alias is the short slash command ("/<prompt>") when unambiguous across the bot's visible servers.
	Alias string `json:"alias,omitempty"`
	// Ambiguous reports whether another visible server exposes the same short prompt name.
	Ambiguous bool `json:"ambiguous,omitempty"`
	// ServerID identifies the backing MCP server.
	ServerID string `json:"server_id"`
	// ServerName is the human-readable backing MCP server name.
	ServerName string `json:"server_name"`
	// Prompt carries the sanitized MCP prompt metadata and arguments.
	Prompt ports.MCPPrompt `json:"prompt"`
}

// SlashInvocation is the parsed representation of a chat message starting with "/".
type SlashInvocation struct {
	// RawCommand is the command token without the leading "/" (either "<server>:<prompt>" or "<prompt>").
	RawCommand string
	// ServerName is populated when the caller used "/<server>:<prompt>".
	ServerName string
	// PromptName is the prompt identifier after any "<server>:" prefix.
	PromptName string
	// NamedArgs holds explicit key=value pairs parsed from the command line.
	NamedArgs map[string]string
	// PositionalArgs holds positional tokens parsed from the command line.
	PositionalArgs []string
	// RawArgs is the unparsed argument tail following the command token.
	RawArgs string
}

// InvokedPrompt holds the resolved slash command, bound arguments, and untrusted
// conversation messages ready to feed into a bot turn.
type InvokedPrompt struct {
	Command     SlashCommand      `json:"command"`
	Arguments   map[string]string `json:"arguments,omitempty"`
	Description string            `json:"description,omitempty"`
	Messages    []ports.Message   `json:"messages"`
	Untrusted   bool              `json:"untrusted"`
	Source      string            `json:"source"`
}

// PromptConfig configures a PromptCatalog.
type PromptConfig struct {
	// Sessions resolves visible MCP sessions per bot (required).
	Sessions SessionProvider
	// PromptGetters optionally overrides prompts/get execution per server name or server ID
	// when the underlying ports.MCPSession does not implement PromptGetterSession directly.
	PromptGetters map[string]PromptGetterSession
	// MaxResultBytes caps expanded prompt text (defaults to MaxPromptResultBytes).
	MaxResultBytes int
	// Telemetry supplies optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
	// Scrub optionally applies additional secret redaction to prompt metadata and output.
	Scrub func(string) string
}

// PromptCatalog discovers MCP prompts across granted servers, surfaces them as
// slash commands, parses chat slash invocations, and expands them as untrusted content.
type PromptCatalog struct {
	sessions       SessionProvider
	getters        map[string]PromptGetterSession
	maxResultBytes int
	tracer         trace.Tracer
	logger         *slog.Logger
	scrubFn        func(string) string
}

// NewPromptCatalog constructs a PromptCatalog from cfg.
func NewPromptCatalog(cfg PromptConfig) (*PromptCatalog, error) {
	if cfg.Sessions == nil {
		return nil, fmt.Errorf("%w: sessions provider is required", ports.ErrInvalidInput)
	}
	maxBytes := cfg.MaxResultBytes
	if maxBytes <= 0 {
		maxBytes = MaxPromptResultBytes
	}
	getters := make(map[string]PromptGetterSession, len(cfg.PromptGetters))
	for k, v := range cfg.PromptGetters {
		if trimmed := strings.TrimSpace(k); trimmed != "" && v != nil {
			getters[trimmed] = v
		}
	}
	tracer, logger := resolveTelemetry(cfg.Telemetry, "hugo.mcp.extras.prompts")
	return &PromptCatalog{
		sessions:       cfg.Sessions,
		getters:        getters,
		maxResultBytes: maxBytes,
		tracer:         tracer,
		logger:         logger,
		scrubFn:        cfg.Scrub,
	}, nil
}

// ListCommands discovers every MCP prompt visible to botID in the caller's tenant
// and returns deterministic slash-command entries with collision-safe aliases.
func (c *PromptCatalog) ListCommands(ctx context.Context, botID string) ([]SlashCommand, error) {
	ctx, span := c.tracer.Start(ctx, "mcp.extras.prompts.list")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	sessions, err := c.sessions.ListBotSessions(ctx, botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_sessions_failed")
		return nil, err
	}

	raw := make([]SlashCommand, 0)
	nameCounts := make(map[string]int)
	for _, s := range sessions {
		prompts, err := s.Session.Prompts(ctx)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "list_prompts_failed")
			return nil, fmt.Errorf("mcp extras: list prompts on %q: %w", s.ServerName, err)
		}
		for _, p := range prompts {
			pName := strings.TrimSpace(p.Name)
			if pName == "" {
				continue
			}
			sanitized := sanitizePrompt(p, c.scrubFn)
			cmd := fmt.Sprintf("/%s:%s", s.ServerName, pName)
			nameCounts[strings.ToLower(pName)]++
			raw = append(raw, SlashCommand{
				Command:    cmd,
				ServerID:   s.ServerID,
				ServerName: s.ServerName,
				Prompt:     sanitized,
			})
		}
	}

	for i := range raw {
		pName := raw[i].Prompt.Name
		if nameCounts[strings.ToLower(pName)] == 1 {
			raw[i].Alias = "/" + pName
		} else {
			raw[i].Ambiguous = true
		}
	}

	sort.Slice(raw, func(i, j int) bool {
		if raw[i].Command != raw[j].Command {
			return raw[i].Command < raw[j].Command
		}
		return raw[i].ServerID < raw[j].ServerID
	})

	logExtrasOutcome(ctx, c.logger, acct, botID, "", "prompts.list", "ok")
	return raw, nil
}

// ParseSlashCommand parses a user message that starts with "/". Non-slash inputs
// return (SlashInvocation{}, false, nil).
func ParseSlashCommand(input string) (SlashInvocation, bool, error) {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "/") {
		return SlashInvocation{}, false, nil
	}
	rest := trimmed[1:]
	if rest == "" || strings.HasPrefix(rest, "/") {
		return SlashInvocation{}, false, nil
	}

	// Split command token from argument tail on first whitespace.
	var cmdToken, argTail string
	if idx := strings.IndexAny(rest, " \t\r\n"); idx >= 0 {
		cmdToken = rest[:idx]
		argTail = strings.TrimSpace(rest[idx+1:])
	} else {
		cmdToken = rest
	}
	if cmdToken == "" {
		return SlashInvocation{}, false, nil
	}

	inv := SlashInvocation{
		RawCommand: cmdToken,
		PromptName: cmdToken,
		NamedArgs:  make(map[string]string),
		RawArgs:    argTail,
	}
	if srv, prm, hasColon := strings.Cut(cmdToken, ":"); hasColon {
		if strings.TrimSpace(srv) == "" || strings.TrimSpace(prm) == "" {
			return SlashInvocation{}, true, fmt.Errorf("%w: malformed slash command %q", ports.ErrInvalidInput, "/"+cmdToken)
		}
		inv.ServerName = srv
		inv.PromptName = prm
	}

	if argTail != "" {
		tokens, err := splitCommandArgs(argTail)
		if err != nil {
			return SlashInvocation{}, true, err
		}
		for _, tok := range tokens {
			if k, v, isKV := splitKeyValueToken(tok); isKV {
				inv.NamedArgs[k] = v
			} else {
				inv.PositionalArgs = append(inv.PositionalArgs, tok)
			}
		}
	}
	return inv, true, nil
}

// InvokeSlash parses input as a slash command, resolves it against botID's visible
// MCP prompts, validates and binds arguments, calls prompts/get (when supported) or
// expands the template deterministically, and returns untrusted conversation messages.
func (c *PromptCatalog) InvokeSlash(ctx context.Context, botID, input string) (InvokedPrompt, error) {
	inv, ok, err := ParseSlashCommand(input)
	if err != nil {
		return InvokedPrompt{}, err
	}
	if !ok {
		return InvokedPrompt{}, fmt.Errorf("%w: input is not a slash command", ports.ErrInvalidInput)
	}
	return c.Invoke(ctx, botID, inv)
}

// Invoke resolves a parsed SlashInvocation against botID's visible MCP prompts.
func (c *PromptCatalog) Invoke(ctx context.Context, botID string, inv SlashInvocation) (InvokedPrompt, error) {
	ctx, span := c.tracer.Start(ctx, "mcp.extras.prompts.invoke")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return InvokedPrompt{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return InvokedPrompt{}, err
	}
	cmds, err := c.ListCommands(ctx, botID)
	if err != nil {
		span.RecordError(err)
		return InvokedPrompt{}, err
	}

	matched, err := resolveSlashCommand(cmds, inv)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "resolve_failed")
		logExtrasOutcome(ctx, c.logger, acct, botID, "", "prompts.invoke", "resolve_failed")
		return InvokedPrompt{}, err
	}

	boundArgs, err := bindPromptArguments(matched.Prompt, inv)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_args")
		logExtrasOutcome(ctx, c.logger, acct, botID, "", "prompts.invoke", "invalid_args")
		return InvokedPrompt{}, err
	}

	srv, err := c.sessions.ResolveBotSession(ctx, botID, matched.ServerID)
	if err != nil {
		span.RecordError(err)
		return InvokedPrompt{}, err
	}

	var getter PromptGetterSession
	if pg, ok := srv.Session.(PromptGetterSession); ok {
		getter = pg
	} else if pg, ok := c.getters[srv.ServerID]; ok {
		getter = pg
	} else if pg, ok := c.getters[srv.ServerName]; ok {
		getter = pg
	}

	var promptRes *PromptResult
	if getter != nil {
		promptRes, err = getter.GetPrompt(ctx, matched.Prompt.Name, boundArgs)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "get_prompt_failed")
			logExtrasOutcome(ctx, c.logger, acct, botID, "", "prompts.invoke", "get_prompt_failed")
			return InvokedPrompt{}, fmt.Errorf("mcp extras: prompts/get %q on %q: %w", matched.Prompt.Name, matched.ServerName, err)
		}
	} else {
		promptRes = buildFallbackPromptResult(matched.Prompt, boundArgs)
	}

	source := "mcp:prompt:" + sanitizeLabelSegment(matched.ServerName)
	msgs := c.toUntrustedMessages(source, matched, promptRes)
	desc := matched.Prompt.Description
	if promptRes != nil && strings.TrimSpace(promptRes.Description) != "" {
		desc = sanitizeServerText(promptRes.Description, c.scrubFn, 1024)
	}

	logExtrasOutcome(ctx, c.logger, acct, botID, "", "prompts.invoke", "ok")
	return InvokedPrompt{
		Command:     matched,
		Arguments:   boundArgs,
		Description: desc,
		Messages:    msgs,
		Untrusted:   true,
		Source:      source,
	}, nil
}

func (c *PromptCatalog) toUntrustedMessages(source string, cmd SlashCommand, res *PromptResult) []ports.Message {
	if res == nil || len(res.Messages) == 0 {
		fallbackText := fmt.Sprintf("MCP prompt /%s:%s returned no messages.", cmd.ServerName, cmd.Prompt.Name)
		return []ports.Message{{
			Role: ports.RoleUser,
			Blocks: []ports.ContentBlock{{
				Kind:      ports.BlockKindText,
				Text:      contextasm.WrapUntrusted(source, fallbackText),
				Untrusted: true,
				Source:    source,
			}},
		}}
	}

	remaining := c.maxResultBytes
	out := make([]ports.Message, 0, len(res.Messages))
	for _, pm := range res.Messages {
		role := ports.RoleUser
		if strings.EqualFold(strings.TrimSpace(pm.Role), "assistant") {
			role = ports.RoleAssistant
		}
		var block ports.ContentBlock
		switch strings.ToLower(strings.TrimSpace(pm.Content.Type)) {
		case "", "text":
			scrubbed := scrubText(pm.Content.Text, c.scrubFn)
			if len(scrubbed) > remaining {
				scrubbed = truncateUTF8(scrubbed, remaining)
				remaining = 0
			} else {
				remaining -= len(scrubbed)
			}
			block = ports.ContentBlock{
				Kind:      ports.BlockKindText,
				Text:      contextasm.WrapUntrusted(source, scrubbed),
				Untrusted: true,
				Source:    source,
			}
		case "image":
			if len(pm.Content.Data) > 0 && len(pm.Content.Data) <= DefaultMaxResourceBlobBytes {
				block = ports.ContentBlock{
					Kind:      ports.BlockKindImage,
					MediaType: strings.TrimSpace(pm.Content.MIMEType),
					Data:      append([]byte(nil), pm.Content.Data...),
					Untrusted: true,
					Source:    source,
				}
			} else {
				block = ports.ContentBlock{
					Kind:      ports.BlockKindText,
					Text:      contextasm.WrapUntrusted(source, fmt.Sprintf("[MCP prompt image omitted (%d bytes)]", len(pm.Content.Data))),
					Untrusted: true,
					Source:    source,
				}
			}
		case "resource":
			text := ""
			if pm.Content.Resource != nil {
				text = scrubText(pm.Content.Resource.Text, c.scrubFn)
				if text == "" {
					text = fmt.Sprintf("[embedded resource uri=%s mime=%s]",
						scrubText(pm.Content.Resource.URI, c.scrubFn),
						sanitizeServerText(pm.Content.Resource.MIMEType, c.scrubFn, 128))
				}
			}
			if len(text) > remaining {
				text = truncateUTF8(text, remaining)
				remaining = 0
			} else {
				remaining -= len(text)
			}
			block = ports.ContentBlock{
				Kind:      ports.BlockKindText,
				Text:      contextasm.WrapUntrusted(source, text),
				Untrusted: true,
				Source:    source,
			}
		default:
			scrubbed := scrubText(pm.Content.Text, c.scrubFn)
			if len(scrubbed) > remaining {
				scrubbed = truncateUTF8(scrubbed, remaining)
				remaining = 0
			} else {
				remaining -= len(scrubbed)
			}
			block = ports.ContentBlock{
				Kind:      ports.BlockKindText,
				Text:      contextasm.WrapUntrusted(source, scrubbed),
				Untrusted: true,
				Source:    source,
			}
		}

		out = append(out, ports.Message{
			Role:   role,
			Blocks: []ports.ContentBlock{block},
		})
	}
	return out
}

func resolveSlashCommand(cmds []SlashCommand, inv SlashInvocation) (SlashCommand, error) {
	if inv.ServerName != "" {
		for _, c := range cmds {
			if strings.EqualFold(c.ServerName, inv.ServerName) && strings.EqualFold(c.Prompt.Name, inv.PromptName) {
				return c, nil
			}
		}
		return SlashCommand{}, fmt.Errorf("%w: /%s:%s", ErrUnknownSlashCommand, inv.ServerName, inv.PromptName)
	}

	var matches []SlashCommand
	for _, c := range cmds {
		if strings.EqualFold(c.Prompt.Name, inv.PromptName) {
			matches = append(matches, c)
		}
	}
	switch len(matches) {
	case 0:
		return SlashCommand{}, fmt.Errorf("%w: /%s", ErrUnknownSlashCommand, inv.PromptName)
	case 1:
		return matches[0], nil
	default:
		names := make([]string, 0, len(matches))
		for _, m := range matches {
			names = append(names, m.Command)
		}
		return SlashCommand{}, fmt.Errorf("%w: /%s matches %s", ErrAmbiguousSlashCommand, inv.PromptName, strings.Join(names, ", "))
	}
}

func bindPromptArguments(prompt ports.MCPPrompt, inv SlashInvocation) (map[string]string, error) {
	bound := make(map[string]string)

	allowed := make(map[string]ports.MCPPromptArgument, len(prompt.Arguments))
	for _, arg := range prompt.Arguments {
		allowed[arg.Name] = arg
	}

	// 1. Bind explicit named arguments.
	for k, v := range inv.NamedArgs {
		if _, ok := allowed[k]; !ok {
			return nil, fmt.Errorf("%w: %q for prompt %q", ErrUnknownPromptArgument, k, prompt.Name)
		}
		bound[k] = v
	}

	// 2. Bind positional arguments in declared order across unbound arguments.
	if len(inv.PositionalArgs) > 0 {
		unbound := make([]ports.MCPPromptArgument, 0, len(prompt.Arguments))
		for _, arg := range prompt.Arguments {
			if _, already := bound[arg.Name]; !already {
				unbound = append(unbound, arg)
			}
		}
		if len(unbound) == 1 && len(inv.NamedArgs) == 0 && len(inv.PositionalArgs) > 1 {
			// Convenience for single-argument prompts: `/summarize_notes quarterly planning`
			bound[unbound[0].Name] = strings.Join(inv.PositionalArgs, " ")
		} else {
			if len(inv.PositionalArgs) > len(unbound) {
				return nil, fmt.Errorf("%w: too many positional arguments (%d) for prompt %q", ports.ErrInvalidInput, len(inv.PositionalArgs), prompt.Name)
			}
			for i, val := range inv.PositionalArgs {
				bound[unbound[i].Name] = val
			}
		}
	}

	// 3. Enforce required arguments.
	for _, arg := range prompt.Arguments {
		if arg.Required && strings.TrimSpace(bound[arg.Name]) == "" {
			return nil, fmt.Errorf("%w: %q for prompt %q", ErrMissingPromptArgument, arg.Name, prompt.Name)
		}
	}
	return bound, nil
}

func buildFallbackPromptResult(prompt ports.MCPPrompt, args map[string]string) *PromptResult {
	var b strings.Builder
	title := prompt.Title
	if title == "" {
		title = prompt.Name
	}
	fmt.Fprintf(&b, "Prompt: %s", title)
	if prompt.Description != "" {
		fmt.Fprintf(&b, "\n%s", prompt.Description)
	}
	if len(args) > 0 {
		keys := make([]string, 0, len(args))
		for k := range args {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString("\nArguments:")
		for _, k := range keys {
			fmt.Fprintf(&b, "\n- %s: %s", k, args[k])
		}
	}
	return &PromptResult{
		Description: prompt.Description,
		Messages: []PromptMessage{{
			Role: "user",
			Content: ports.MCPContent{
				Type: "text",
				Text: b.String(),
			},
		}},
	}
}

func sanitizePrompt(p ports.MCPPrompt, scrubFn func(string) string) ports.MCPPrompt {
	out := ports.MCPPrompt{
		Name:        strings.TrimSpace(p.Name),
		Title:       sanitizeServerText(p.Title, scrubFn, 256),
		Description: sanitizeServerText(p.Description, scrubFn, 1024),
	}
	if len(p.Arguments) > 0 {
		out.Arguments = make([]ports.MCPPromptArgument, 0, len(p.Arguments))
		for _, a := range p.Arguments {
			name := strings.TrimSpace(a.Name)
			if name == "" {
				continue
			}
			out.Arguments = append(out.Arguments, ports.MCPPromptArgument{
				Name:        name,
				Description: sanitizeServerText(a.Description, scrubFn, 512),
				Required:    a.Required,
			})
		}
	}
	return out
}

func splitCommandArgs(s string) ([]string, error) {
	var (
		tokens  []string
		cur     strings.Builder
		inQuote rune
		escaped bool
		hasTok  bool
	)
	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			hasTok = true
			continue
		}
		if inQuote != 0 {
			if r == '\\' && inQuote == '"' {
				escaped = true
				continue
			}
			if r == inQuote {
				inQuote = 0
				continue
			}
			cur.WriteRune(r)
			hasTok = true
			continue
		}
		switch r {
		case '"', '\'':
			inQuote = r
			hasTok = true
		case ' ', '\t', '\r', '\n':
			if hasTok {
				tokens = append(tokens, cur.String())
				cur.Reset()
				hasTok = false
			}
		default:
			cur.WriteRune(r)
			hasTok = true
		}
	}
	if escaped || inQuote != 0 {
		return nil, fmt.Errorf("%w: unterminated quote in slash command arguments", ports.ErrInvalidInput)
	}
	if hasTok {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

func splitKeyValueToken(tok string) (key, val string, ok bool) {
	idx := strings.IndexByte(tok, '=')
	if idx <= 0 {
		return "", "", false
	}
	k := tok[:idx]
	for _, r := range k {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
			return "", "", false
		}
	}
	return k, tok[idx+1:], true
}

// HTTPPromptGetter invokes MCP `prompts/get` over Streamable HTTP JSON-RPC 2.0
// (for example against hugo-fakes `/fake/mcp` or any compliant HTTP MCP server).
type HTTPPromptGetter struct {
	endpoint string
	client   *http.Client
	headers  map[string]string
	reqID    atomic.Uint64
}

// NewHTTPPromptGetter constructs a PromptGetterSession targeting an MCP Streamable HTTP endpoint.
func NewHTTPPromptGetter(endpoint string, client *http.Client, headers map[string]string) (*HTTPPromptGetter, error) {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		return nil, fmt.Errorf("%w: prompt endpoint is required", ports.ErrInvalidInput)
	}
	if client == nil {
		client = &http.Client{Timeout: DefaultPromptHTTPTimeout}
	}
	hdrs := make(map[string]string, len(headers))
	for k, v := range headers {
		hdrs[k] = v
	}
	return &HTTPPromptGetter{
		endpoint: ep,
		client:   client,
		headers:  hdrs,
	}, nil
}

// GetPrompt executes an MCP JSON-RPC 2.0 `prompts/get` call against the configured HTTP endpoint.
func (g *HTTPPromptGetter) GetPrompt(ctx context.Context, name string, args map[string]string) (*PromptResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      g.reqID.Add(1),
		"method":  "prompts/get",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal prompts/get request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build prompts/get request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	for k, v := range g.headers {
		req.Header.Set(k, v)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("prompts/get request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("prompts/get returned http %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxPromptResultBytes*2+1))
	if err != nil {
		return nil, fmt.Errorf("read prompts/get response: %w", err)
	}
	if len(raw) > MaxPromptResultBytes*2 {
		return nil, fmt.Errorf("prompts/get response exceeds maximum size (%d bytes)", MaxPromptResultBytes*2)
	}
	var rpcResp struct {
		Result *PromptResult `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &rpcResp); err != nil {
		return nil, fmt.Errorf("decode prompts/get response: %w", err)
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("prompts/get rpc error (%d): %s", rpcResp.Error.Code, sanitizeServerText(rpcResp.Error.Message, nil, 256))
	}
	if rpcResp.Result == nil {
		return &PromptResult{}, nil
	}
	return rpcResp.Result, nil
}
