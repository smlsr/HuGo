# EXTENSIONS — skills, plugins, bot templates

## Skill folder
`SKILL.md` (YAML front matter `name` ≤ 80, `description` ≤ 2000; body with Inputs, Steps, How to check, Return, If something fails) · optional `manifest.json` (`id, version, triggerTerms[], requiredCapabilities[], sites[], actionKinds[], parameters` JSON Schema, `pace`) · optional `replay.yaml` (`version, start_url, steps[{id, do: click|type|select|upload|approve|expect, find[], value?, when?, expect?, no_retry?}]`) · `references/`, `assets/`. Canonical example: `examples/skills/linkedin-post/`. Scripts in imported or plugin skills are never executed.

## Plugin bundle
`plugin.json` (`$schema`, `name` 1–64 lowercase letters, digits, dots, hyphens; `version`; `description`; `author`; `license`; `keywords`) · `mcp.json` (`mcpServers{ name: {type: streamable-http|sse, url, headers?} }`) · `hugo.json` (`hugo: "1"`, `minHugoVersion`, `permissions{sites[], actionKinds[], stdioServers[{name, command, args, runsOn}], secrets[{name, label, help}]}`, `routines[]`, `botTemplates[]`, `policies[]`, `pageRules[]`) · `skills/<name>/` · `routines/*.yaml` · `bots/*.yaml` · `policies/*.cel.yaml`. Packed as `<name>-<version>.hugoplugin` (tar.zst) + `.sig` (Ed25519 over the canonical sha256 digest). Limits: 20 MB, no symlinks, no absolute paths, `${VAR}` placeholders rejected, remote endpoints public HTTPS only. Canonical example: `examples/plugins/acme-crm/`.

Runtime contract: nothing is enabled before consent on the install card; MCP servers are added disabled until tested; routines are added paused; an update asking for more permissions needs consent again; a revoked digest is refused and disabled on next sync.

## Bot template (also the export format)
`name, avatar, instructions, models{main, computer?, approval?, upkeep?}, computer{provider, size, placement}, approval_mode, grants{mcp[], skills[], builtin[]}, routines[{name, instruction, triggers[]}]`. Exports never contain secrets, tokens or connections.

## Policy rule file
`rules[{id, when: <CEL over action>, then: allow|ask|block, reason?}]`; `action` has `kind, tool, site, recipients, amount_usd, bot, origin, tainted`.

## HUGO as an MCP server (`MCP-SERVE`)
`hugo mcp serve` (`cmd/hugo/mcp.go`, `internal/mcp/serve/server.go`) runs a newline-delimited JSON-RPC 2.0 MCP stdio server (protocol `2025-03-26`, stamped `serverInfo.version` from `internal/buildinfo`, 4 MiB incoming frame cap, 64 KiB secret-scrubbed result cap) wired onto the `hugo` CLI root via `cmd/hugo/wire.go` (`--socket` / `--cloud` / `--token` targets, backed by generated `api/gen.ClientWithResponses` and `api/gen/events.gen.go`). It exposes strictly five non-destructive tools (`list_bots`, `send_message`, `read_transcript`, `list_routines`, `run_routine`, passing `Idempotency-Key` on mutations) and explicitly excludes approval answering, deletions, settings/config/policy mutations, and secret/credential access (rejecting any unlisted tool with JSON-RPC `-32602` / `ports.ErrUnknownTool`). Structured `mcp.mcp_serve` telemetry logs emit `account_id`, `bot_id`, `run_id`, and `outcome` without logging tokens, secrets, message content, or auth-refusal emails.
