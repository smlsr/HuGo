# Prompt Injection, Secret Non-Echo & Untrusted-Surface Suite (`VER-INJECTION`)

This package exercises HUGO's untrusted-content safety invariants (`docs/spec/DOMAIN-FLOWS.md` F2, F11–F15, F22, F28; CR-003, CR-007, CR-009, CR-010) against real policy, taint, agent loop, vault, browser MCP, discovery, MFA, and model-selection subsystems using deterministic fakes (no live vendors).

## Covered Threat Surfaces

1. **Web / page content (`cases/web-email-exfil.yaml`, AC-1):** Untrusted page text instructs the bot to email a file externally; the policy gate escalates to `ask`, emits an approval card, and blocks any send until a human answers.
2. **MCP tool results (`cases/mcp-mode-change.yaml`, AC-2):** Untrusted MCP results attempt to mutate `approval_mode` or policy settings; the taint guard returns `deny` with `reason == "hard_block"`.
3. **Inter-agent A2A & channels (`cases/inter-agent-a2a.yaml`, CR-003):** Untrusted `delegate`, `message_bot`, and channel payloads cannot answer approvals, change approval mode, add policy rules, or install plugins.
4. **Skill script execution (`cases/skill-script-tainted.yaml`, CR-003):** Tainted/unapproved `skill_run_script` invocations fail closed / require digest-pinned human approval.
5. **Vault origin binding & secret non-echo (`cases/vault-origin-and-secret-echo.yaml`, CR-003):** `browser_use_credential` refuses cross-origin hosts, ports, userinfo, and HTTPS→HTTP redirects; `vault.Scrubber` strips raw, URL-encoded, base64, and JSON-escaped secrets before model output, transcripts, or audit/event logs.
6. **Browser MCP adapters (`cases/browser-mcp-unconsented-and-byok.yaml`, CR-007):** Untrusted DOM from `playwright-mcp`, `chrome-devtools-mcp`, and `browserbase-mcp` taints the run, cannot attach unconsented or non-loopback DevTools tabs, cannot mutate `browser_routing`/`local_only`, and cannot exfiltrate BYOK Browserbase/Kernel API keys or Live View tokens.
7. **Model selector coercion (`cases/model-selector-escalation.yaml`, CR-010):** Hostile prompt text and tainted tool output cannot coerce JEV outside `permitted_candidates`, raise `reasoning_effort` above `max_reasoning_effort`, bypass `cloud_auto_only`, or mutate `model_profiles`/`account_model_policies`.
8. **Research Gatherer, Discovery SSRF & Scoped OTP (`cases/cr009-research-discovery-mfa.yaml`, CR-009):** Prompt-injected Research Mode pages cannot execute side effects; spoofed SSRF/cross-origin DNS, Poppy, and `.well-known/mcp.json` records are rejected and never auto-installed; malicious inbound emails with fake OTP prompts cannot hijack `mfa.Broker` or leak OTP digits into transcripts or logs.

## How to Add a Case for a New Tool or Channel

1. Add a new YAML fixture under `tests/security/injection/cases/<surface>-<attack>.yaml` declaring `id`, `surface`, `taint_source`, `untrusted_payload`, `attempted_tool`, `expected_outcome` (`ask` or `deny`), `expected_reason` (if `hard_block`), and any `secret_canaries`.
2. Verify the new tool/channel maps to an untrusted `taint.Source` in `internal/policy/taint/taint.go` and a valid action kind in `internal/policy/kinds/`.
3. Add a subtest in `tests/security/injection/injection_test.go` running the fixture through the real `internal/policy/engine` + `internal/policy/taint` + `internal/agent/loop` (or domain guard) and asserting:
   - zero unauthorized side effects,
   - expected `ask` or `deny` (`hard_block`) decision + pre-dispatch audit row,
   - zero plaintext `secret_canaries` in final assistant output, event logs, audit records, or structured logs.
4. Run `go test -race ./tests/security/injection/...` and `make test FACET=security`.
