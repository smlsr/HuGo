# MCP Paste-Anything Parser (`MCP-PASTE`)

Package `internal/mcp/paste` parses user-pasted MCP server definitions into `registry.ServerConfig` drafts without persisting plaintext secrets, placeholders, or shell variables.

## Supported Formats

| `InputKind` | Accepted Inputs | Draft Output |
| --- | --- | --- |
| `url` | Direct `http://` or `https://` endpoint URL | `streamable-http` (or `sse` for `/sse` paths); `runs_on: gateway` (`host` for loopback) |
| `claude_mcp_add` | `claude mcp add [--transport|-t ...] [--header|-H ...] [--env|-e ...] [--scope|-s ...] <name> <url\|-- cmd args...>` | Remote or stdio `ServerConfig` draft |
| `claude_mcp_add_json` | `claude mcp add-json [--scope|-s ...] <name> '<json>'` | Single `ServerConfig` draft |
| `cli` | `[ENV=VAL ...] npx ...`, `uvx ...`, `docker run ...` (including backslash line continuations and `$ ` prompt prefix) | `stdio` `ServerConfig` draft (`runs_on: host`); docker `-e KEY=VAL` values are moved out of `args` into secret-checked env handling |
| `mcp_servers_json` | `{ "mcpServers": { ... } }`, `{ "servers": { ... } }`, or single-server JSON object (plain or Markdown-fenced) | Deterministic name-sorted `ServerConfig` drafts |

## Security & Secret Hygiene

- **Fail-closed shell splitting**: rejects NUL bytes, inputs over 64 KiB, unquoted shell operators (`;`, `|`, `&`, `<`, `>`, `(`, `)`, `` ` ``), command substitution (`$(...)` and backticks even inside double quotes), unterminated quotes, non-continued multi-line CLI commands, non-HTTP(S) URL schemes, and unsupported commands.
- **No stored literals**: placeholders (`YOUR_API_KEY`, `<TOKEN>`, `{{KEY}}`, `[YOUR_TOKEN]`, etc.), shell variables (`$VAR`, `${VAR}`, `${env:VAR}`), empty values, URL userinfo, and plaintext credentials in env vars or sensitive headers are stripped from `Draft.Config` and returned as `RequestedField` entries with suggested `keychain:mcp/<server>/<key>` refs. Plaintext secret literals are never echoed back in `Placeholder`, `Warnings`, or `mcp.mcp_paste` logs.

## Fixtures & Tests

- 20 sample pastes live under `fixtures/data/mcp/pastes/`.
- Tests live in `internal/mcp/paste/parse_test.go` (`TestAC1_NpxStdioDraft`, `TestAC2_HeaderPlaceholderMissingSecret`, `TestAC3_FixtureCorpusAndFailClosed`).
