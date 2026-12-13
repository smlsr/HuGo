# Browser Backends, BYOK Stealth & Corporate VPN Routing (`CR-007`)

HUGO supports four Browser MCP backend families managed from `S34 Browser Backends & Routing` (`/browser-backends` for bot overrides and `/portal/browser-backends` for organization defaults).

## The 4 Browser MCP Backend Families

| Tier / Family | Backends | Best For | Where It Runs |
| --- | --- | --- | --- |
| **Tier 1 — Stateless Public** | `playwright-mcp` (and `box-chromedp`) | Fast public web research, docs scraping, accessibility-tree browsing with on-demand screenshots | Local `hugod` or companion `hugo-boxd` (`$0` cloud) |
| **Tier 2 — Local Persistent Profile** | `playwright-persistent-mcp` | Logged-in personal portals, corporate SSO, and internal VPN sites without touching your personal browser | Paired local `hugod` (`0700` isolated profile, `$0` cloud) |
| **Tier 2 — Opt-in Local DevTools** | `chrome-devtools-mcp` | Explicit opt-in debugging or attaching to allowlisted tabs on your workstation | Paired local `hugod` over loopback/pipe only (disabled by default; strict origin allowlist + sensitive-site blocklist) |
| **Tier 3 — Managed Cloud Stealth** | `browserbase-mcp`, `kernel-mcp`, `custom-mcp-browser` | 24/7 unattended companion bots navigating strict bot-protected websites with sticky residential proxies and persistent remote contexts | `hugo-cloud` MCP Gateway (`runs_on: gateway`) or direct HTTPS |

## Configuring Backends & BYOK Credentials (`S34`)

1. Open `/portal/browser-backends` as an `owner` or `admin` (`browser_backend:admin`).
2. Click `browser-backend-add` to configure a backend, or toggle an existing backend with `browser-backend-toggle`.
3. For **BYOK Browserbase or Kernel keys**, enter your credentials and click `browser-backend-save`:
   - Secrets are envelope-encrypted at rest (`KMS_KEY_DATA`) and never displayed again or logged.
   - BYOK sessions are tagged `hosted_by = byok` with `$0` HuGo Cloud billing (`CR-012`).
4. Click `browser-backend-test` to verify connectivity and latency with an accessible text status badge.
5. For local `chrome-devtools-mcp`, toggle `devtools-optin-toggle` only when needed and revoke every active tab consent immediately with `devtools-revoke-tabs`.

## Routing Rules & Offline-Laptop Corporate VPN Safety

Rules evaluate in strict priority order:

1. Org `locked: true` domain rules (cannot be weakened by bots)
2. Per-bot domain rules (ascending `priority`)
3. Org unlocked domain rules
4. Bot override default (`routing-scope-pick`)
5. Org default policy (`routing-mode-pick`: `auto`, `local_only`, `cloud_stateless`, `cloud_stealth`)

**Offline-Laptop Safety Invariant:** When your paired laptop (`hugod`) is offline, any domain matched by `mode: local_only` (for example Acme's seeded locked rule `*.corp.acme.test`) or any RFC 1918 / `.local` / `.internal` corporate VPN address **never downgrades to a cloud browser**. HUGO queues the step and notifies you (`queue_and_notify`) or fails closed (`fail_host_offline`). Use `routing-preview-run` in `S34` to test any URL under online or offline host states before saving (`routing-rule-save`).

## Live View Sign-In Takeover (`S07`)

When a Tier 3 cloud browser (`browserbase-mcp` or `kernel-mcp`) encounters login, MFA, or CAPTCHA, HUGO parks the run and sends an attention alert linking to `S07 Live computer` (`/computers/:computerId/live`). Complete sign-in inside the sandboxed provider Live View frame (`screen-takeover`) and click `signin-finish` so the bot resumes on the exact same persistent remote context.

For operator troubleshooting, see [Runbook: Browser MCP BYOK & Corporate VPN](../runbooks/browser-mcp-byok-vpn.md).
