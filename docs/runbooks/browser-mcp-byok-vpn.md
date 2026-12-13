# Runbook: Browser MCP BYOK & Corporate VPN Routing (`CR-007`)

- **Audience:** Org admins, operators, and support engineers
- **Scope:** Managing all 4 Browser MCP backend families (`S34`), BYOK Browserbase/Kernel secret setup, local `chrome-devtools-mcp` tab revocation, and troubleshooting offline-laptop corporate VPN queues
- **Related specs:** [`docs/spec/DOMAIN-FLOWS.md`](../spec/DOMAIN-FLOWS.md) (F15), [`docs/spec/SCREENS.md`](../spec/SCREENS.md) (`S07`, `S34`), [`docs/user/browser-backends.md`](../user/browser-backends.md)

## Backend Families Reference

| Family | Backend IDs | Execution Location | Billing Scope (`CR-012`) |
| --- | --- | --- | --- |
| Tier 1 Stateless | `playwright-mcp` (and `box-chromedp`) | Local `hugod` or companion `hugo-boxd` | `hosted_by = local` (`$0` cloud) |
| Tier 2 Local Persistent | `playwright-persistent-mcp` | Paired local `hugod` (`0700` isolated profile) | `hosted_by = local` (`$0` cloud) |
| Tier 2 Local Opt-in DevTools | `chrome-devtools-mcp` | Paired local `hugod` (loopback/pipe only, explicit opt-in) | `hosted_by = local` (`$0` cloud) |
| Tier 3 Managed Cloud Stealth | `browserbase-mcp`, `kernel-mcp`, `custom-mcp-browser` | `hugo-cloud` MCP Gateway (`runs_on: gateway`) or direct HTTPS | `hugo_cloud` (platform secret) or `byok` (`$0` cloud) |

## 1. Configure or Rotate BYOK Keys for Browserbase / Kernel

1. Open `S34 Browser Backends & Routing` (`/portal/browser-backends` for org scope or `/browser-backends` for bot scope) as an `owner` or `admin` holding `browser_backend:admin`.
2. Click `browser-backend-add` (or edit an existing `browserbase-mcp` / `kernel-mcp` row), supply the API key/project credentials, and click `browser-backend-save`.
   - Secrets are envelope-encrypted under `KMS_KEY_DATA` bound to `(account_id, backend_id)` AAD and immediately cleared from the UI; plaintext values are never returned by read APIs or written to logs.
3. Click `browser-backend-test` to confirm connectivity and latency (`status` text badge + latency ms).
4. Verify billing attribution on `S23`: tenant-supplied BYOK runs record `hosted_by = byok`, `billed_cost_micros = 0`.

## 2. Emergency Revocation of Local Chrome DevTools MCP Tabs

`chrome-devtools-mcp` is disabled by default and restricted to loopback/pipe with strict tab/origin allowlists and a non-overridable sensitive-site blocklist. If an active local session needs immediate termination:

1. Open `S34` (`/browser-backends`) on the host and click `devtools-revoke-tabs` to drop every active tab consent immediately.
2. Disable the opt-in toggle (`devtools-optin-toggle`) until the origin allowlist is audited.
3. Inspect `S20 Activity and audit` (`/audit`) for `browser.route.selected` and pre-dispatch policy rows (origin only, never query tokens).

## 3. Troubleshooting Offline-Laptop Corporate VPN Queues

When a user's laptop (`hugod`) is offline and a bot attempts to reach an internal/VPN URL (RFC 1918, `.local`, `.internal`, or any domain matched by a `mode: local_only` rule such as `*.corp.acme.test`):

1. **Expected safety behavior:** HUGO **never downgrades** `local_only` or corporate-VPN domains to Tier 3 cloud stealth browsers. Instead it applies `queue_and_notify` (default) or fails closed with `ErrHostOfflineLocalOnly` (`fail_host_offline`).
2. Use `S34` `routing-preview-run` with the target URL and `host_online = false` to confirm which rule won (org `locked: true` rules outrank bot overrides).
3. To resolve a parked job:
   - Bring the user's paired laptop back online and confirm `hugod` reconnects via `S16 Devices` (`/devices`).
   - Only for **non-VPN, public** sites where org policy permits cloud stealth fallback, update the domain rule's `offline_fallback` to `fallback_cloud_stealth` (the UI blocks `fallback_cloud_stealth` on `local_only` rules).

## 4. Provider Live View Sign-In Handoff (`S07`)

If a Tier 3 session (`browserbase-mcp` / `kernel-mcp`) parks on login or MFA, `request_sign_in` stores a KMS-encrypted short-lived `live_view_url` (`handoff_mode: provider_live_view`). Direct the human approver to `S07 Live computer` (`/computers/:computerId/live`), complete sign-in in the sandboxed frame, and click `signin-finish` to resume with the same persistent `context_id`.
