// Package paste implements the HUGO paste-anything MCP server parser
// (ticket MCP-PASTE). It turns a pasted URL, `claude mcp add`,
// `claude mcp add-json`, `npx`/`uvx`/`docker run` command line, or
// `mcpServers` JSON block into one or more registry.ServerConfig drafts.
//
// Placeholders, shell variables, and sensitive literals are never stored in
// the resulting ServerConfig; they are returned as RequestedField entries so
// the caller can prompt for values and store them in the secret store.
package paste

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for MCP-PASTE.
	LogEvent = "mcp.mcp_paste"

	// MaxInputBytes caps pasted payload size to bound parser work.
	MaxInputBytes = 64 * 1024
)

var (
	// ErrEmptyInput reports blank or whitespace-only pasted text.
	ErrEmptyInput = fmt.Errorf("mcp paste: empty input: %w", ports.ErrInvalidInput)
	// ErrInputTooLarge reports pasted text exceeding MaxInputBytes.
	ErrInputTooLarge = fmt.Errorf("mcp paste: input exceeds %d bytes: %w", MaxInputBytes, ports.ErrInvalidInput)
	// ErrUnsupportedFormat reports pasted text that does not match any supported MCP format.
	ErrUnsupportedFormat = fmt.Errorf("mcp paste: unsupported format: %w", ports.ErrInvalidInput)
	// ErrUnsafeInput reports shell metacharacters, command substitution, or control bytes.
	ErrUnsafeInput = fmt.Errorf("mcp paste: unsafe shell syntax: %w", ports.ErrInvalidInput)
)

// InputKind classifies the detected format of a pasted MCP snippet.
type InputKind string

const (
	InputKindURL            InputKind = "url"
	InputKindClaudeAdd      InputKind = "claude_mcp_add"
	InputKindClaudeAddJSON  InputKind = "claude_mcp_add_json"
	InputKindCLI            InputKind = "cli"
	InputKindMCPServersJSON InputKind = "mcp_servers_json"
)

// FieldKind identifies where a requested field originates in a draft.
type FieldKind string

const (
	FieldKindEnv    FieldKind = "env"
	FieldKindHeader FieldKind = "header"
	FieldKindArg    FieldKind = "arg"
	FieldKindURL    FieldKind = "url"
)

// RequestedField describes a placeholder, shell variable, or sensitive literal
// omitted from ServerConfig so the UI/caller can prompt for it and store it
// in a secret backend instead of persisting plaintext.
type RequestedField struct {
	Name        string    `json:"name"`
	Kind        FieldKind `json:"kind"`
	Target      string    `json:"target"`
	Secret      bool      `json:"secret"`
	Required    bool      `json:"required"`
	Placeholder string    `json:"placeholder,omitempty"`
	Prefix      string    `json:"prefix,omitempty"`
	SecretRef   string    `json:"secret_ref,omitempty"`
	Reason      string    `json:"reason"`
}

// Draft pairs a parsed ServerConfig with any fields the user must supply before
// saving and validating the server.
type Draft struct {
	Config        registry.ServerConfig `json:"config"`
	MissingFields []RequestedField      `json:"missing_fields,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
}

// Result is the deterministic output of Parse.
type Result struct {
	Kind   InputKind `json:"kind"`
	Drafts []Draft   `json:"drafts"`
}

var (
	envAssignRe      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	envKeyRe         = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	headerKeyInvalid = regexp.MustCompile(`[\r\n\t :]`)
	bracedVarRe      = regexp.MustCompile(`\$\{(?:env:)?([A-Za-z_][A-Za-z0-9_]*)\}`)
	bareVarRe        = regexp.MustCompile(`\$([A-Za-z_][A-Za-z0-9_]*)`)
	anglePlaceRe     = regexp.MustCompile(`<([A-Za-z0-9_.-]{2,64})>`)
	mustachePlaceRe  = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]{1,64})\s*\}\}`)
	bracketPlaceRe   = regexp.MustCompile(`\[((?:YOUR|ENTER|INSERT|PUT|REPLACE|CHANGE)[A-Za-z0-9_.-]*)\]`)
	yourPlaceRe      = regexp.MustCompile(`(?i)^(?:your[_-][a-z0-9_-]+|replace[_-]?me|change[_-]?me|insert[_-][a-z0-9_-]+|enter[_-][a-z0-9_-]+|put[_-][a-z0-9_-]+|todo|xxx+|redacted|\.\.\.|sk-\.\.\.|ghp_\.\.\.|xox[abp]-\.\.\.)$`)
	nonSlugRe        = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// Parse parses a pasted MCP server definition into one or more ServerConfig
// drafts. It is pure, deterministic, and fails closed on malformed or unsafe
// input.
func Parse(raw string) (*Result, error) {
	return ParseWithLogger(raw, nil, "", "", "")
}

// ParseWithLogger parses raw and emits a structured mcp.mcp_paste log event
// when logger is non-nil. Raw input and secret literals are never logged.
func ParseWithLogger(raw string, logger *slog.Logger, accountID, botID, runID string) (*Result, error) {
	res, err := parseInternal(raw)
	if logger != nil {
		outcome := "ok"
		kind := ""
		draftCount := 0
		missingCount := 0
		if err != nil {
			outcome = "error"
		} else {
			kind = string(res.Kind)
			draftCount = len(res.Drafts)
			for _, d := range res.Drafts {
				missingCount += len(d.MissingFields)
			}
		}
		logger.Info(LogEvent,
			slog.String("account_id", accountID),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.String("outcome", outcome),
			slog.String("kind", kind),
			slog.Int("draft_count", draftCount),
			slog.Int("missing_field_count", missingCount),
		)
	}
	return res, err
}

func parseInternal(raw string) (*Result, error) {
	if len(raw) > MaxInputBytes {
		return nil, ErrInputTooLarge
	}
	if strings.ContainsRune(raw, '\x00') {
		return nil, fmt.Errorf("%w: NUL byte not permitted", ErrUnsafeInput)
	}

	cleaned := stripMarkdownFence(strings.TrimSpace(raw))
	if cleaned == "" {
		return nil, ErrEmptyInput
	}

	// 1. JSON block (`{ ... }`).
	if strings.HasPrefix(cleaned, "{") {
		return parseJSONBlock(cleaned)
	}

	// Join backslash-newline line continuations for CLI / URL inputs.
	joined := joinLineContinuations(cleaned)
	if strings.ContainsAny(joined, "\r\n") {
		return nil, fmt.Errorf("%w: multi-line non-JSON input is not supported", ErrUnsafeInput)
	}
	joined = stripShellPrompt(joined)
	if joined == "" {
		return nil, ErrEmptyInput
	}

	// 2. Direct URL (single token starting with http:// or https://).
	if isSingleURLCandidate(joined) {
		return parseDirectURL(joined)
	}

	// 3. Tokenize shell-style line fail-closed.
	tokens, err := splitShellTokens(joined)
	if err != nil {
		return nil, err
	}
	if len(tokens) == 0 {
		return nil, ErrEmptyInput
	}

	// 4. `claude mcp add-json ...` or `claude mcp add ...`.
	if len(tokens) >= 3 && tokens[0] == "claude" && tokens[1] == "mcp" {
		switch tokens[2] {
		case "add-json":
			return parseClaudeAddJSON(tokens[3:])
		case "add":
			return parseClaudeAdd(tokens[3:])
		default:
			return nil, fmt.Errorf("%w: unsupported claude mcp subcommand %q", ErrUnsupportedFormat, tokens[2])
		}
	}

	// 5. Direct stdio CLI (`[ENV=VAL ...] npx|uvx|docker run ...`).
	return parseCLICommand(tokens)
}

func stripMarkdownFence(s string) string {
	if !strings.HasPrefix(s, "```") {
		return s
	}
	nl := strings.IndexByte(s, '\n')
	if nl < 0 {
		return s
	}
	rest := s[nl+1:]
	trimmed := strings.TrimRight(rest, " \t\r\n")
	if !strings.HasSuffix(trimmed, "```") {
		return s
	}
	body := strings.TrimSuffix(trimmed, "```")
	return strings.TrimSpace(body)
}

func joinLineContinuations(s string) string {
	s = strings.ReplaceAll(s, "\\\r\n", " ")
	s = strings.ReplaceAll(s, "\\\n", " ")
	return strings.TrimSpace(s)
}

func stripShellPrompt(s string) string {
	if strings.HasPrefix(s, "$ ") {
		return strings.TrimSpace(s[2:])
	}
	return s
}

func isSingleURLCandidate(s string) bool {
	if strings.ContainsAny(s, " \t\r\n") {
		return false
	}
	lower := strings.ToLower(s)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// splitShellTokens performs deterministic POSIX-like token splitting and
// rejects shell control operators, command substitution, and unterminated quotes.
func splitShellTokens(s string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false

	const (
		quoteNone   = 0
		quoteSingle = 1
		quoteDouble = 2
	)
	quote := quoteNone

	for i := 0; i < len(s); i++ {
		ch := s[i]

		switch quote {
		case quoteSingle:
			if ch == '\'' {
				quote = quoteNone
			} else {
				cur.WriteByte(ch)
			}
			continue

		case quoteDouble:
			if ch == '"' {
				quote = quoteNone
				continue
			}
			if ch == '`' {
				return nil, fmt.Errorf("%w: backtick command substitution is not permitted", ErrUnsafeInput)
			}
			if ch == '$' && i+1 < len(s) && s[i+1] == '(' {
				return nil, fmt.Errorf("%w: command substitution $(...) is not permitted", ErrUnsafeInput)
			}
			if ch == '\\' {
				if i+1 >= len(s) {
					return nil, fmt.Errorf("%w: trailing escape inside double quotes", ports.ErrInvalidInput)
				}
				next := s[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			cur.WriteByte(ch)
			continue
		}

		// Unquoted context.
		if ch == ' ' || ch == '\t' {
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		switch ch {
		case ';', '|', '&', '<', '>', '`', '(', ')':
			return nil, fmt.Errorf("%w: shell operator %q is not permitted", ErrUnsafeInput, string(ch))
		case '\'':
			quote = quoteSingle
			inToken = true
		case '"':
			quote = quoteDouble
			inToken = true
		case '\\':
			if i+1 >= len(s) {
				return nil, fmt.Errorf("%w: trailing backslash", ports.ErrInvalidInput)
			}
			cur.WriteByte(s[i+1])
			inToken = true
			i++
		default:
			if ch == '$' && i+1 < len(s) && s[i+1] == '(' {
				return nil, fmt.Errorf("%w: command substitution $(...) is not permitted", ErrUnsafeInput)
			}
			cur.WriteByte(ch)
			inToken = true
		}
	}

	if quote != quoteNone {
		return nil, fmt.Errorf("%w: unterminated quote", ports.ErrInvalidInput)
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// --- Direct URL parser ---

func parseDirectURL(rawURL string) (*Result, error) {
	draft, err := buildRemoteDraft("", rawURL, "", nil)
	if err != nil {
		return nil, err
	}
	return &Result{
		Kind:   InputKindURL,
		Drafts: []Draft{draft},
	}, nil
}

// --- JSON parsers ---

type jsonServerSpec struct {
	Name      string            `json:"name,omitempty"`
	Type      string            `json:"type,omitempty"`
	Transport string            `json:"transport,omitempty"`
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	URL       string            `json:"url,omitempty"`
	ServerURL string            `json:"serverUrl,omitempty"`
	HTTPURL   string            `json:"httpUrl,omitempty"`
	Headers   map[string]string `json:"headers,omitempty"`
	Disabled  bool              `json:"disabled,omitempty"`
}

func parseJSONBlock(raw string) (*Result, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON: %v", ports.ErrInvalidInput, err)
	}
	if len(top) == 0 {
		return nil, fmt.Errorf("%w: empty JSON object", ports.ErrInvalidInput)
	}

	// Standard `{ "mcpServers": { ... } }` or VS Code `{ "servers": { ... } }`.
	if serversRaw, ok := top["mcpServers"]; ok {
		return parseJSONServerMap(serversRaw)
	}
	if serversRaw, ok := top["servers"]; ok {
		return parseJSONServerMap(serversRaw)
	}

	// Single server object `{ "command": ..., "args": ... }` or `{ "url": ... }`.
	var spec jsonServerSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return nil, fmt.Errorf("%w: invalid server JSON: %v", ports.ErrInvalidInput, err)
	}
	draft, err := draftFromJSONSpec(spec.Name, spec)
	if err != nil {
		return nil, err
	}
	return &Result{
		Kind:   InputKindMCPServersJSON,
		Drafts: []Draft{draft},
	}, nil
}

func parseJSONServerMap(raw json.RawMessage) (*Result, error) {
	var entries map[string]jsonServerSpec
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("%w: invalid mcpServers map: %v", ports.ErrInvalidInput, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: mcpServers must contain at least one server", ports.ErrInvalidInput)
	}

	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)

	drafts := make([]Draft, 0, len(names))
	for _, name := range names {
		d, err := draftFromJSONSpec(name, entries[name])
		if err != nil {
			return nil, fmt.Errorf("server %q: %w", name, err)
		}
		drafts = append(drafts, d)
	}
	return &Result{
		Kind:   InputKindMCPServersJSON,
		Drafts: drafts,
	}, nil
}

func draftFromJSONSpec(name string, spec jsonServerSpec) (Draft, error) {
	endpoint := firstNonEmpty(spec.URL, spec.ServerURL, spec.HTTPURL)
	cmd := strings.TrimSpace(spec.Command)
	rawTransport := firstNonEmpty(spec.Transport, spec.Type)

	if cmd != "" && endpoint != "" {
		return Draft{}, fmt.Errorf("%w: server cannot specify both command and url", ports.ErrInvalidInput)
	}
	if cmd == "" && endpoint == "" {
		return Draft{}, fmt.Errorf("%w: server must specify either command or url", ports.ErrInvalidInput)
	}

	var draft Draft
	var err error
	if endpoint != "" {
		transport, tErr := normalizeTransport(rawTransport, endpoint, false)
		if tErr != nil {
			return Draft{}, tErr
		}
		if transport == registry.TransportStdio {
			return Draft{}, fmt.Errorf("%w: url server cannot use stdio transport", ports.ErrInvalidInput)
		}
		draft, err = buildRemoteDraft(name, endpoint, transport, spec.Headers)
	} else {
		transport, tErr := normalizeTransport(rawTransport, "", true)
		if tErr != nil {
			return Draft{}, tErr
		}
		if transport != registry.TransportStdio {
			return Draft{}, fmt.Errorf("%w: command server must use stdio transport", ports.ErrInvalidInput)
		}
		draft, err = buildStdioDraft(name, cmd, spec.Args, spec.Env)
	}
	if err != nil {
		return Draft{}, err
	}
	if spec.Disabled {
		draft.Config.Enabled = false
	}
	return draft, nil
}

// --- `claude mcp add-json` parser ---

func parseClaudeAddJSON(args []string) (*Result, error) {
	var positional []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "--":
			positional = append(positional, args[i+1:]...)
			i = len(args)
		case tok == "--scope" || tok == "-s":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%w: %s requires a value", ports.ErrInvalidInput, tok)
			}
			i++
		case strings.HasPrefix(tok, "--scope="):
			// accepted and mapped to account scope
		case strings.HasPrefix(tok, "-"):
			return nil, fmt.Errorf("%w: unsupported flag %q in claude mcp add-json", ports.ErrInvalidInput, tok)
		default:
			positional = append(positional, tok)
		}
	}
	if len(positional) != 2 {
		return nil, fmt.Errorf("%w: claude mcp add-json requires <name> <json>", ports.ErrInvalidInput)
	}
	name, jsonPayload := positional[0], positional[1]
	var spec jsonServerSpec
	if err := json.Unmarshal([]byte(jsonPayload), &spec); err != nil {
		return nil, fmt.Errorf("%w: invalid add-json payload: %v", ports.ErrInvalidInput, err)
	}
	draft, err := draftFromJSONSpec(name, spec)
	if err != nil {
		return nil, err
	}
	return &Result{
		Kind:   InputKindClaudeAddJSON,
		Drafts: []Draft{draft},
	}, nil
}

// --- `claude mcp add` parser ---

func parseClaudeAdd(args []string) (*Result, error) {
	var (
		rawTransport string
		headers      = make(map[string]string)
		envVars      = make(map[string]string)
		positional   []string
		afterDash    []string
		sawDash      bool
	)

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if sawDash {
			afterDash = append(afterDash, tok)
			continue
		}
		switch {
		case tok == "--":
			sawDash = true
		case tok == "--transport" || tok == "-t":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%w: %s requires a value", ports.ErrInvalidInput, tok)
			}
			rawTransport = args[i+1]
			i++
		case strings.HasPrefix(tok, "--transport="):
			rawTransport = strings.TrimPrefix(tok, "--transport=")
		case tok == "--scope" || tok == "-s":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%w: %s requires a value", ports.ErrInvalidInput, tok)
			}
			i++
		case strings.HasPrefix(tok, "--scope="):
			// accepted
		case tok == "--header" || tok == "-H":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%w: %s requires a value", ports.ErrInvalidInput, tok)
			}
			k, v, err := splitHeaderPair(args[i+1])
			if err != nil {
				return nil, err
			}
			headers[k] = v
			i++
		case strings.HasPrefix(tok, "--header="):
			k, v, err := splitHeaderPair(strings.TrimPrefix(tok, "--header="))
			if err != nil {
				return nil, err
			}
			headers[k] = v
		case tok == "--env" || tok == "-e":
			if i+1 >= len(args) {
				return nil, fmt.Errorf("%w: %s requires a value", ports.ErrInvalidInput, tok)
			}
			k, v, err := splitEnvPair(args[i+1])
			if err != nil {
				return nil, err
			}
			envVars[k] = v
			i++
		case strings.HasPrefix(tok, "--env="):
			k, v, err := splitEnvPair(strings.TrimPrefix(tok, "--env="))
			if err != nil {
				return nil, err
			}
			envVars[k] = v
		case strings.HasPrefix(tok, "-"):
			// Once we already have <name> and <cmd> for stdio, trailing flags belong to the command.
			if len(positional) >= 2 && (rawTransport == "" || strings.EqualFold(rawTransport, "stdio")) && !isSingleURLCandidate(positional[1]) {
				positional = append(positional, tok)
			} else {
				return nil, fmt.Errorf("%w: unsupported flag %q in claude mcp add", ports.ErrInvalidInput, tok)
			}
		default:
			positional = append(positional, tok)
		}
	}

	if len(positional) < 1 {
		return nil, fmt.Errorf("%w: claude mcp add requires a server name", ports.ErrInvalidInput)
	}
	name := positional[0]

	var cmdAndArgs []string
	if len(positional) > 1 {
		cmdAndArgs = append(cmdAndArgs, positional[1:]...)
	}
	if len(afterDash) > 0 {
		cmdAndArgs = append(cmdAndArgs, afterDash...)
	}
	if len(cmdAndArgs) == 0 {
		return nil, fmt.Errorf("%w: claude mcp add requires a url or command", ports.ErrInvalidInput)
	}

	isRemote := false
	lowerT := strings.ToLower(strings.TrimSpace(rawTransport))
	switch lowerT {
	case "http", "streamable-http", "sse":
		isRemote = true
	case "stdio":
		isRemote = false
	case "":
		isRemote = isSingleURLCandidate(cmdAndArgs[0])
	default:
		return nil, fmt.Errorf("%w: unsupported transport %q", registry.ErrTransportUnsupported, rawTransport)
	}

	if isRemote {
		if len(cmdAndArgs) != 1 {
			return nil, fmt.Errorf("%w: remote claude mcp add expects exactly one url", ports.ErrInvalidInput)
		}
		if len(envVars) > 0 {
			return nil, fmt.Errorf("%w: remote claude mcp add does not accept --env", ports.ErrInvalidInput)
		}
		transport, err := normalizeTransport(rawTransport, cmdAndArgs[0], false)
		if err != nil {
			return nil, err
		}
		draft, err := buildRemoteDraft(name, cmdAndArgs[0], transport, headers)
		if err != nil {
			return nil, err
		}
		return &Result{
			Kind:   InputKindClaudeAdd,
			Drafts: []Draft{draft},
		}, nil
	}

	if len(headers) > 0 {
		return nil, fmt.Errorf("%w: stdio claude mcp add does not accept --header", ports.ErrInvalidInput)
	}
	draft, err := buildStdioDraft(name, cmdAndArgs[0], cmdAndArgs[1:], envVars)
	if err != nil {
		return nil, err
	}
	return &Result{
		Kind:   InputKindClaudeAdd,
		Drafts: []Draft{draft},
	}, nil
}

// --- Direct CLI (`npx`, `uvx`, `docker run`) parser ---

func parseCLICommand(tokens []string) (*Result, error) {
	envVars := make(map[string]string)
	idx := 0
	for idx < len(tokens) && envAssignRe.MatchString(tokens[idx]) {
		k, v, err := splitEnvPair(tokens[idx])
		if err != nil {
			return nil, err
		}
		envVars[k] = v
		idx++
	}
	if idx >= len(tokens) {
		return nil, fmt.Errorf("%w: missing command after env assignments", ErrUnsupportedFormat)
	}

	cmd := tokens[idx]
	rest := tokens[idx+1:]

	switch cmd {
	case "npx":
		if len(rest) == 0 {
			return nil, fmt.Errorf("%w: npx requires a package argument", ports.ErrInvalidInput)
		}
		name := deriveNameFromNpxArgs(rest)
		draft, err := buildStdioDraft(name, "npx", rest, envVars)
		if err != nil {
			return nil, err
		}
		return &Result{Kind: InputKindCLI, Drafts: []Draft{draft}}, nil

	case "uvx":
		if len(rest) == 0 {
			return nil, fmt.Errorf("%w: uvx requires a package argument", ports.ErrInvalidInput)
		}
		name := deriveNameFromUvxArgs(rest)
		draft, err := buildStdioDraft(name, "uvx", rest, envVars)
		if err != nil {
			return nil, err
		}
		return &Result{Kind: InputKindCLI, Drafts: []Draft{draft}}, nil

	case "docker":
		if len(rest) < 2 || rest[0] != "run" {
			return nil, fmt.Errorf("%w: only 'docker run ...' is supported", ErrUnsupportedFormat)
		}
		cleanedArgs, dockerEnv, err := extractDockerRunEnv(rest[1:])
		if err != nil {
			return nil, err
		}
		for k, v := range dockerEnv {
			envVars[k] = v
		}
		fullArgs := append([]string{"run"}, cleanedArgs...)
		name := deriveNameFromDockerArgs(cleanedArgs)
		draft, err := buildStdioDraft(name, "docker", fullArgs, envVars)
		if err != nil {
			return nil, err
		}
		return &Result{Kind: InputKindCLI, Drafts: []Draft{draft}}, nil

	default:
		return nil, fmt.Errorf("%w: unsupported command %q (expected npx, uvx, docker run, claude mcp add, URL, or JSON)", ErrUnsupportedFormat, cmd)
	}
}

// extractDockerRunEnv moves `-e KEY=VAL` / `--env KEY=VAL` values out of docker
// args into the env map while keeping `-e KEY` in args so docker inherits the
// resolved secret from the child process environment without storing literals.
func extractDockerRunEnv(args []string) ([]string, map[string]string, error) {
	cleaned := make([]string, 0, len(args))
	envs := make(map[string]string)

	for i := 0; i < len(args); i++ {
		tok := args[i]
		switch {
		case tok == "-e" || tok == "--env":
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("%w: docker %s requires a value", ports.ErrInvalidInput, tok)
			}
			k, v, err := splitEnvPair(args[i+1])
			if err != nil {
				return nil, nil, err
			}
			envs[k] = v
			cleaned = append(cleaned, "-e", k)
			i++
		case strings.HasPrefix(tok, "--env="):
			k, v, err := splitEnvPair(strings.TrimPrefix(tok, "--env="))
			if err != nil {
				return nil, nil, err
			}
			envs[k] = v
			cleaned = append(cleaned, "-e", k)
		case strings.HasPrefix(tok, "-e") && len(tok) > 2:
			k, v, err := splitEnvPair(tok[2:])
			if err != nil {
				return nil, nil, err
			}
			envs[k] = v
			cleaned = append(cleaned, "-e", k)
		default:
			cleaned = append(cleaned, tok)
		}
	}
	return cleaned, envs, nil
}

// --- Draft builders & placeholder/secret sanitizers ---

func buildRemoteDraft(rawName, rawURL string, transport registry.Transport, rawHeaders map[string]string) (Draft, error) {
	trimmedURL := strings.TrimSpace(rawURL)
	if trimmedURL == "" || strings.ContainsAny(trimmedURL, "\r\n") {
		return Draft{}, fmt.Errorf("%w: invalid url", ports.ErrInvalidInput)
	}

	var missing []RequestedField
	var warnings []string

	// Split off query/fragment to check whether the URL base (scheme/host/path)
	// itself contains a placeholder, while letting query-param placeholders be
	// stripped individually without discarding the base URL.
	basePart := trimmedURL
	if qIdx := strings.IndexAny(basePart, "?#"); qIdx >= 0 {
		basePart = basePart[:qIdx]
	}

	if name, placeholder, ok := detectPlaceholder(basePart); ok {
		probe := replacePlaceholderForParse(trimmedURL)
		if _, err := parseHTTPURL(probe); err != nil {
			return Draft{}, err
		}
		serverName := sanitizeServerName(rawName, "remote-mcp")
		missing = append(missing, RequestedField{
			Name:        name,
			Kind:        FieldKindURL,
			Target:      "url",
			Secret:      isSecretHint(name, placeholder),
			Required:    true,
			Placeholder: placeholder,
			SecretRef:   suggestSecretRef(serverName, name),
			Reason:      placeholderReason(placeholder),
		})
		warnings = append(warnings, "URL contains a placeholder that must be replaced before connecting")
		trimmedURL = ""
	}

	var domain string
	var derivedName string
	if trimmedURL != "" {
		u, err := parseHTTPURL(trimmedURL)
		if err != nil {
			return Draft{}, err
		}
		domain = strings.ToLower(u.Hostname())
		derivedName = deriveNameFromURL(u)

		serverName := sanitizeServerName(rawName, derivedName)
		if u.User != nil {
			u.User = nil
			missing = append(missing, RequestedField{
				Name:      "URL_CREDENTIALS",
				Kind:      FieldKindURL,
				Target:    "url",
				Secret:    true,
				Required:  true,
				SecretRef: suggestSecretRef(serverName, "url-credentials"),
				Reason:    "url_userinfo",
			})
			warnings = append(warnings, "Embedded URL credentials were removed; supply them as a secret header instead")
		}

		if u.RawQuery != "" {
			q := u.Query()
			qKeys := make([]string, 0, len(q))
			for k := range q {
				qKeys = append(qKeys, k)
			}
			sort.Strings(qKeys)
			changed := false
			for _, k := range qKeys {
				vals := q[k]
				for _, v := range vals {
					if pName, pHint, ok := detectPlaceholder(v); ok {
						fieldName := pName
						if fieldName == "" {
							fieldName = k
						}
						missing = append(missing, RequestedField{
							Name:        fieldName,
							Kind:        FieldKindURL,
							Target:      "query." + k,
							Secret:      isSecretHint(k, pHint),
							Required:    true,
							Placeholder: pHint,
							SecretRef:   suggestSecretRef(serverName, fieldName),
							Reason:      placeholderReason(pHint),
						})
						q.Del(k)
						changed = true
						break
					}
					if isSensitiveKeyName(k) && v != "" {
						missing = append(missing, RequestedField{
							Name:      k,
							Kind:      FieldKindURL,
							Target:    "query." + k,
							Secret:    true,
							Required:  true,
							SecretRef: suggestSecretRef(serverName, k),
							Reason:    "sensitive_literal",
						})
						q.Del(k)
						changed = true
						break
					}
				}
			}
			if changed {
				u.RawQuery = q.Encode()
			}
		}
		trimmedURL = u.String()
	}

	serverName := sanitizeServerName(rawName, derivedName)
	if transport == "" {
		var err error
		transport, err = normalizeTransport("", trimmedURL, false)
		if err != nil {
			return Draft{}, err
		}
	}

	runsOn := registry.RunsOnGateway
	if isLoopbackHost(domain) {
		runsOn = registry.RunsOnHost
	}

	var cleanHeaders map[string]string
	if len(rawHeaders) > 0 {
		hKeys := make([]string, 0, len(rawHeaders))
		for k := range rawHeaders {
			hKeys = append(hKeys, k)
		}
		sort.Strings(hKeys)
		for _, k := range hKeys {
			v := rawHeaders[k]
			if strings.TrimSpace(k) == "" || headerKeyInvalid.MatchString(k) {
				return Draft{}, fmt.Errorf("%w: invalid header name %q", ports.ErrInvalidInput, k)
			}
			if strings.ContainsAny(v, "\r\n") {
				return Draft{}, fmt.Errorf("%w: header %q must not contain CR/LF", ports.ErrInvalidInput, k)
			}
			rf, keepVal := classifyHeaderValue(serverName, k, v)
			if rf != nil {
				missing = append(missing, *rf)
				continue
			}
			if cleanHeaders == nil {
				cleanHeaders = make(map[string]string)
			}
			cleanHeaders[k] = keepVal
		}
	}

	cfg := registry.ServerConfig{
		ID:        "draft-" + serverName,
		Name:      serverName,
		Transport: transport,
		URL:       trimmedURL,
		Headers:   cleanHeaders,
		RunsOn:    runsOn,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Health:    registry.HealthUnknown,
		Version:   1,
		Timeout:   registry.DefaultCallTimeout,
		Domain:    domain,
	}

	return Draft{
		Config:        cfg,
		MissingFields: missing,
		Warnings:      warnings,
	}, nil
}

func buildStdioDraft(rawName, command string, rawArgs []string, rawEnv map[string]string) (Draft, error) {
	cmd := strings.TrimSpace(command)
	if cmd == "" || strings.ContainsAny(cmd, "\r\n") {
		return Draft{}, fmt.Errorf("%w: stdio command must be non-empty", ports.ErrInvalidInput)
	}
	serverName := sanitizeServerName(rawName, deriveNameFromCommand(cmd))

	var missing []RequestedField
	var cleanArgs []string
	if len(rawArgs) > 0 {
		cleanArgs = make([]string, 0, len(rawArgs))
		for i, arg := range rawArgs {
			if strings.ContainsAny(arg, "\r\n") {
				return Draft{}, fmt.Errorf("%w: arg %d must not contain CR/LF", ports.ErrInvalidInput, i)
			}
			// Check `--flag=VALUE` form for placeholders.
			if strings.HasPrefix(arg, "-") {
				if flag, val, hasEq := strings.Cut(arg, "="); hasEq {
					if pName, pHint, ok := detectPlaceholder(val); ok {
						fieldName := firstNonEmpty(pName, strings.TrimLeft(flag, "-"))
						missing = append(missing, RequestedField{
							Name:        fieldName,
							Kind:        FieldKindArg,
							Target:      flag,
							Secret:      isSecretHint(fieldName, pHint),
							Required:    true,
							Placeholder: pHint,
							SecretRef:   suggestSecretRef(serverName, fieldName),
							Reason:      placeholderReason(pHint),
						})
						continue
					}
				}
			}
			if pName, pHint, ok := detectPlaceholder(arg); ok {
				fieldName := firstNonEmpty(pName, fmt.Sprintf("ARG_%d", i))
				missing = append(missing, RequestedField{
					Name:        fieldName,
					Kind:        FieldKindArg,
					Target:      fmt.Sprintf("args[%d]", i),
					Secret:      isSecretHint(fieldName, pHint),
					Required:    true,
					Placeholder: pHint,
					SecretRef:   suggestSecretRef(serverName, fieldName),
					Reason:      placeholderReason(pHint),
				})
				continue
			}
			cleanArgs = append(cleanArgs, arg)
		}
	}

	var cleanEnv map[string]string
	if len(rawEnv) > 0 {
		keys := make([]string, 0, len(rawEnv))
		for k := range rawEnv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := rawEnv[k]
			if !envKeyRe.MatchString(k) {
				return Draft{}, fmt.Errorf("%w: invalid env key %q", ports.ErrInvalidInput, k)
			}
			if strings.ContainsAny(v, "\r\n") {
				return Draft{}, fmt.Errorf("%w: env %q must not contain CR/LF", ports.ErrInvalidInput, k)
			}
			rf, keepVal := classifyEnvValue(serverName, k, v)
			if rf != nil {
				missing = append(missing, *rf)
				continue
			}
			if cleanEnv == nil {
				cleanEnv = make(map[string]string)
			}
			cleanEnv[k] = keepVal
		}
	}

	cfg := registry.ServerConfig{
		ID:        "draft-" + serverName,
		Name:      serverName,
		Transport: registry.TransportStdio,
		Command:   cmd,
		Args:      cleanArgs,
		Env:       cleanEnv,
		RunsOn:    registry.RunsOnHost,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Health:    registry.HealthUnknown,
		Version:   1,
		Timeout:   registry.DefaultCallTimeout,
	}

	return Draft{
		Config:        cfg,
		MissingFields: missing,
	}, nil
}

// classifyEnvValue checks an env entry against ServerConfig's secret-ref-only
// invariant. Valid ports.SecretRef values are kept; placeholders, shell vars,
// empty values, and plaintext literals become RequestedField entries.
func classifyEnvValue(serverName, key, val string) (*RequestedField, string) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return &RequestedField{
			Name:      key,
			Kind:      FieldKindEnv,
			Target:    key,
			Secret:    true,
			Required:  true,
			SecretRef: suggestSecretRef(serverName, key),
			Reason:    "empty_value",
		}, ""
	}
	if _, err := ports.ParseSecretRef(trimmed); err == nil {
		return nil, trimmed
	}
	if _, pHint, ok := detectPlaceholder(trimmed); ok {
		return &RequestedField{
			Name:        key,
			Kind:        FieldKindEnv,
			Target:      key,
			Secret:      true,
			Required:    true,
			Placeholder: pHint,
			SecretRef:   suggestSecretRef(serverName, key),
			Reason:      placeholderReason(pHint),
		}, ""
	}
	// Plaintext literal: ServerConfig.Env only accepts SecretRefs, so never store
	// or echo the literal value.
	return &RequestedField{
		Name:      key,
		Kind:      FieldKindEnv,
		Target:    key,
		Secret:    true,
		Required:  true,
		SecretRef: suggestSecretRef(serverName, key),
		Reason:    "sensitive_literal",
	}, ""
}

// classifyHeaderValue checks a header entry. Valid secret refs and non-sensitive
// static headers are kept; placeholders, shell vars, and plaintext sensitive
// values are omitted from Config.Headers and returned as RequestedField.
func classifyHeaderValue(serverName, key, val string) (*RequestedField, string) {
	trimmed := strings.TrimSpace(val)
	sensitive := isSensitiveHeaderName(key)

	prefix, token := splitAuthScheme(key, trimmed)

	// Empty value (e.g. "Authorization: Bearer " or "X-Api-Key: ").
	if token == "" {
		if sensitive {
			return &RequestedField{
				Name:      key,
				Kind:      FieldKindHeader,
				Target:    key,
				Secret:    true,
				Required:  true,
				Prefix:    prefix,
				SecretRef: suggestSecretRef(serverName, key),
				Reason:    "empty_value",
			}, ""
		}
		return nil, trimmed
	}

	// Already a valid ports.SecretRef (bare or scheme-prefixed).
	if _, err := ports.ParseSecretRef(token); err == nil {
		return nil, prefix + token
	}

	// Placeholder or shell variable anywhere in value or token.
	if pName, pHint, ok := detectPlaceholder(token); ok {
		secret := sensitive || isSecretHint(key, pHint) || isSecretHint(pName, pHint)
		fieldName := key
		if pName != "" && !sensitive {
			fieldName = pName
		}
		return &RequestedField{
			Name:        fieldName,
			Kind:        FieldKindHeader,
			Target:      key,
			Secret:      secret,
			Required:    true,
			Placeholder: pHint,
			Prefix:      prefix,
			SecretRef:   suggestSecretRef(serverName, fieldName),
			Reason:      placeholderReason(pHint),
		}, ""
	}

	// Plaintext credential in a sensitive header: never store or echo the literal.
	if sensitive {
		return &RequestedField{
			Name:      key,
			Kind:      FieldKindHeader,
			Target:    key,
			Secret:    true,
			Required:  true,
			Prefix:    prefix,
			SecretRef: suggestSecretRef(serverName, key),
			Reason:    "sensitive_literal",
		}, ""
	}

	return nil, trimmed
}

// --- Placeholder & sensitivity detection ---

func detectPlaceholder(val string) (name string, hint string, ok bool) {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return "", "", false
	}
	if m := bracedVarRe.FindStringSubmatch(trimmed); m != nil {
		return m[1], m[0], true
	}
	if m := bareVarRe.FindStringSubmatch(trimmed); m != nil {
		return m[1], m[0], true
	}
	if m := anglePlaceRe.FindStringSubmatch(trimmed); m != nil {
		return m[1], m[0], true
	}
	if m := mustachePlaceRe.FindStringSubmatch(trimmed); m != nil {
		return m[1], m[0], true
	}
	if m := bracketPlaceRe.FindStringSubmatch(trimmed); m != nil {
		return m[1], m[0], true
	}
	if yourPlaceRe.MatchString(trimmed) {
		return trimmed, trimmed, true
	}
	return "", "", false
}

func placeholderReason(hint string) string {
	if strings.HasPrefix(hint, "$") {
		return "shell_var"
	}
	return "placeholder"
}

func replacePlaceholderForParse(raw string) string {
	s := bracedVarRe.ReplaceAllString(raw, "placeholder")
	s = bareVarRe.ReplaceAllString(s, "placeholder")
	s = anglePlaceRe.ReplaceAllString(s, "placeholder")
	s = mustachePlaceRe.ReplaceAllString(s, "placeholder")
	s = bracketPlaceRe.ReplaceAllString(s, "placeholder")
	return s
}

func isSensitiveHeaderName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "x-auth-token", "x-hugo-token":
		return true
	}
	return strings.HasSuffix(lower, "-key") ||
		strings.HasSuffix(lower, "-token") ||
		strings.HasSuffix(lower, "-secret") ||
		strings.HasSuffix(lower, "-password")
}

func isSensitiveKeyName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, needle := range []string{"key", "token", "secret", "pass", "auth", "cred", "bearer", "jwt"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func isSecretHint(name, placeholder string) bool {
	return isSensitiveKeyName(name) || isSensitiveKeyName(placeholder)
}

func splitAuthScheme(headerName, val string) (prefix, token string) {
	if !isSensitiveHeaderName(headerName) {
		return "", val
	}
	sp := strings.IndexByte(val, ' ')
	if sp < 0 {
		// Handle bare "Bearer" with trailing space already trimmed.
		switch strings.ToLower(val) {
		case "bearer", "token", "basic", "apikey":
			return val + " ", ""
		}
		return "", val
	}
	scheme := val[:sp]
	switch strings.ToLower(scheme) {
	case "bearer", "token", "basic", "apikey":
		return scheme + " ", strings.TrimSpace(val[sp+1:])
	default:
		lower := strings.ToLower(strings.TrimSpace(headerName))
		if lower == "authorization" || lower == "proxy-authorization" {
			return scheme + " ", strings.TrimSpace(val[sp+1:])
		}
		return "", val
	}
}

// --- Helpers ---

func parseHTTPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid url", ports.ErrInvalidInput)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%w: url scheme must be http or https, got %q", ports.ErrInvalidInput, u.Scheme)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%w: url must include host", ports.ErrInvalidInput)
	}
	return u, nil
}

func normalizeTransport(raw, endpoint string, isStdio bool) (registry.Transport, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		if isStdio {
			return registry.TransportStdio, nil
		}
		if u, err := url.Parse(endpoint); err == nil {
			cleanPath := strings.ToLower(strings.TrimSuffix(u.Path, "/"))
			if cleanPath == "/sse" || strings.HasSuffix(cleanPath, "/sse") {
				return registry.TransportSSE, nil
			}
		}
		return registry.TransportStreamableHTTP, nil
	case "stdio":
		return registry.TransportStdio, nil
	case "http", "streamable-http", "streamable_http":
		return registry.TransportStreamableHTTP, nil
	case "sse":
		return registry.TransportSSE, nil
	default:
		return "", fmt.Errorf("%w: %q", registry.ErrTransportUnsupported, raw)
	}
}

func splitHeaderPair(raw string) (string, string, error) {
	k, v, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", fmt.Errorf("%w: header must be formatted as 'Name: value'", ports.ErrInvalidInput)
	}
	k = strings.TrimSpace(k)
	v = strings.TrimSpace(v)
	if k == "" || headerKeyInvalid.MatchString(k) {
		return "", "", fmt.Errorf("%w: invalid header name %q", ports.ErrInvalidInput, k)
	}
	return k, v, nil
}

func splitEnvPair(raw string) (string, string, error) {
	k, v, hasEq := strings.Cut(raw, "=")
	k = strings.TrimSpace(k)
	if !envKeyRe.MatchString(k) {
		return "", "", fmt.Errorf("%w: invalid env key %q", ports.ErrInvalidInput, k)
	}
	if !hasEq {
		return k, "", nil
	}
	return k, v, nil
}

func isLoopbackHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

func deriveNameFromURL(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "mcp.")
	host = strings.TrimPrefix(host, "api.")
	host = strings.TrimPrefix(host, "www.")
	if host == "" || host == "localhost" || host == "127.0.0.1" || host == "::1" {
		seg := strings.Trim(path.Base(u.Path), "/")
		if seg != "" && seg != "." && seg != "mcp" && seg != "sse" {
			return seg
		}
		return "local-mcp"
	}
	if dot := strings.IndexByte(host, '.'); dot > 0 {
		return host[:dot]
	}
	return host
}

func deriveNameFromNpxArgs(args []string) string {
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if a == "-p" || a == "--package" || a == "-c" || a == "--call" {
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return cleanPackageName(a)
	}
	return "npx-mcp"
}

func deriveNameFromUvxArgs(args []string) string {
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if a == "--from" || a == "--with" || a == "--python" || a == "-p" || a == "--index-url" {
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return cleanPackageName(a)
	}
	return "uvx-mcp"
}

func deriveNameFromDockerArgs(args []string) string {
	// Flags that consume a following argument in `docker run`.
	valueFlags := map[string]bool{
		"-e": true, "--env": true, "--env-file": true,
		"-v": true, "--volume": true, "--mount": true,
		"-p": true, "--publish": true, "--network": true,
		"--name": true, "-u": true, "--user": true,
		"-w": true, "--workdir": true, "--entrypoint": true,
		"--platform": true, "-m": true, "--memory": true,
		"--cpus": true, "--label": true, "-l": true,
	}
	skipNext := false
	for _, a := range args {
		if skipNext {
			skipNext = false
			continue
		}
		if valueFlags[a] {
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		// Image reference: strip @digest, :tag, and registry prefix.
		img := a
		if at := strings.IndexByte(img, '@'); at >= 0 {
			img = img[:at]
		}
		if colon := strings.LastIndexByte(img, ':'); colon > strings.LastIndexByte(img, '/') {
			img = img[:colon]
		}
		if slash := strings.LastIndexByte(img, '/'); slash >= 0 {
			img = img[slash+1:]
		}
		return cleanPackageName(img)
	}
	return "docker-mcp"
}

func deriveNameFromCommand(cmd string) string {
	base := path.Base(strings.ReplaceAll(cmd, "\\", "/"))
	return cleanPackageName(base)
}

func cleanPackageName(raw string) string {
	s := strings.TrimSpace(raw)
	// Strip npm scope (@scope/pkg).
	if strings.HasPrefix(s, "@") {
		if slash := strings.IndexByte(s, '/'); slash >= 0 && slash+1 < len(s) {
			s = s[slash+1:]
		}
	}
	// Strip version suffix (pkg@1.2.3 or pkg==1.2.3).
	if at := strings.IndexByte(s, '@'); at > 0 {
		s = s[:at]
	}
	if eq := strings.Index(s, "=="); eq > 0 {
		s = s[:eq]
	}
	for _, prefix := range []string{"mcp-server-", "server-", "mcp-"} {
		if strings.HasPrefix(strings.ToLower(s), prefix) && len(s) > len(prefix) {
			s = s[len(prefix):]
			break
		}
	}
	for _, suffix := range []string{"-mcp-server", "-mcp"} {
		if strings.HasSuffix(strings.ToLower(s), suffix) && len(s) > len(suffix) {
			s = s[:len(s)-len(suffix)]
			break
		}
	}
	return s
}

func sanitizeServerName(primary, fallback string) string {
	candidate := strings.TrimSpace(primary)
	if candidate == "" {
		candidate = strings.TrimSpace(fallback)
	}
	candidate = strings.ToLower(candidate)
	candidate = nonSlugRe.ReplaceAllString(candidate, "-")
	for strings.Contains(candidate, registry.NamespaceSeparator) {
		candidate = strings.ReplaceAll(candidate, registry.NamespaceSeparator, "-")
	}
	candidate = strings.Trim(candidate, "._-")
	if candidate == "" || !isAlnumASCII(candidate[0]) {
		candidate = "mcp-server"
	}
	if len(candidate) > registry.MaxServerNameLen {
		candidate = strings.TrimRight(candidate[:registry.MaxServerNameLen], "._-")
		if candidate == "" {
			candidate = "mcp-server"
		}
	}
	return candidate
}

func suggestSecretRef(serverName, fieldName string) string {
	key := strings.ToLower(strings.TrimSpace(fieldName))
	var b strings.Builder
	lastDash := false
	for _, r := range key {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "secret"
	}
	return "keychain:mcp/" + serverName + "/" + slug
}

func isAlnumASCII(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
