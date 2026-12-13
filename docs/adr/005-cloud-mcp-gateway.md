# ADR-005: Cloud MCP Gateway for Remote OAuth and Managed Browser MCP

- **Status:** Accepted
- **Date:** 2026-04-01
- **Spec references:** [`docs/spec/EXTENSIONS.md`](../spec/EXTENSIONS.md), [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F7, F15, F28), [`docs/spec/AUTH-TENANCY.md`](../spec/AUTH-TENANCY.md)

## Context

Bots call external MCP servers (SaaS connectors, Top-20 integrations, and managed cloud Browser MCP backends such as Browserbase and Kernel) from desktop hosts, mobile clients, web sessions, and ephemeral cloud companions. Storing third-party OAuth refresh tokens or managed cloud browser API keys on every client device increases blast radius, breaks unattended companion execution, and prevents centralized policy/SSRF/metering enforcement.

## Decision

Route remote OAuth MCP servers (`runs_on: gateway`) and Tier 3 managed cloud Browser MCP backends (`browserbase-mcp`, `kernel-mcp`, `custom-mcp-browser`) through **`hugo-cloud`'s MCP Gateway** (`/api/v1/mcp/gateway`, `internal/cloud/mcpgateway/`), while keeping local-only stdio/loopback MCP servers and Tier 2 local Browser MCP (`playwright-persistent-mcp`, opt-in `chrome-devtools-mcp`) strictly on the user's paired `hugod` host.

Key invariants:

1. **Envelope-encrypted credential custody:** OAuth tokens and BYOK provider keys are sealed with per-record AES-256-GCM DEKs wrapped under `KMS_KEY_TOKENS` / `KMS_KEY_DATA` (Cloud KMS in cloud, `vault.LocalKeyRing` locally) bound to `(account_id, server_id)` AAD. Plaintext credentials never reach the LLM, transcripts, event logs, or client UIs.
2. **Policy-first and SSRF-safe egress:** Every gateway tool call passes `policy.Decide` + pre-dispatch `audit_events` logging (`F2`), enforces HTTPS and SSRF/private-IP egress protection (rejecting RFC 1918 targets from cloud), and taints runs with untrusted external tool output (`tainted = true`).
3. **Offline-laptop VPN boundary (`CR-007`):** Internal corporate/VPN domains (`mode: local_only` or RFC 1918 / `.local` / `.internal`) never downgrade from local `hugod` to the Cloud MCP Gateway when the user's laptop is offline; they queue and notify (`queue_and_notify`) or fail closed (`ErrHostOfflineLocalOnly`).
4. **Accurate cloud vs. BYOK billing (`CR-012`):** Cloud stealth browser sessions backed by `platform_secret` meter as `hosted_by = hugo_cloud`, while sessions backed by tenant BYOK keys meter as `hosted_by = byok` (`billed_cost_micros = 0`).

## Consequences

- **Positive:** OAuth 2.1 PKCE callbacks (`/api/v1/mcp/oauth/callback`), token refresh, per-tool approval policies, and managed cloud browser failover work seamlessly across web, mobile, desktop, and 24/7 companions.
- **Positive:** Centralized KMS key rotation (`EnvelopeCipher.RewrapDEK`) rotates stored connector credentials without re-authenticating users.
- **Trade-off:** Local-only/corporate-network MCP servers still require an online paired `hugod` device and cannot be proxied through the cloud gateway.
