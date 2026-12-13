import { useEffect, useMemo, useState } from 'react';
import type { components } from '@hugo/api-client-ts';
import { usePermissions } from '../../app/auth';
import { Button, Card, CardContent, CardHeader, CardTitle, StatusPill } from '../../components/ui';

type BrowserBackendKind = components['schemas']['BrowserBackendKind'];

export interface ProviderLiveViewFrameProps {
  /** Short-lived signed provider Live View URL (`https://...` or `http://...`). */
  liveViewUrl: string;
  backendKind: BrowserBackendKind;
  /** ISO 8601 expiry timestamp for the signed Live View URL. */
  expiresAt?: string;
  takeoverActive?: boolean;
  onTakeover?: () => void;
  onHandback?: () => void;
  onSignInFinish?: () => void;
}

export type LiveViewUrlValidationResult =
  | { readonly ok: true; readonly href: string; readonly isSameOrigin: boolean }
  | { readonly ok: false; readonly reason: string };

/**
 * Mirrors `internal/browser/live/takeover.go`'s `forbiddenQueryParams`.
 * Prevents credential-leaking Live View URLs from ever being framed.
 */
const FORBIDDEN_LIVE_VIEW_PARAMS = new Set([
  'api_key',
  'apikey',
  'api-key',
  'key',
  'secret',
  'client_secret',
  'password',
  'passwd',
  'pwd',
  'authorization',
  'auth',
  'access_token',
  'refresh_token',
  'bearer',
  'cookie',
  'session_secret',
  'bb_api_key',
  'x-bb-api-key',
  'kernel_api_key',
]);

/**
 * Validates that a signed provider Live View URL mirrors backend
 * `validateSafeHandoffURL` (`internal/browser/live/takeover.go`) and determines
 * whether it shares `window.location.origin`:
 * - Requires an absolute `http:` or `https:` URL with a non-empty host.
 * - Rejects embedded credentials (`username`/`password`).
 * - Rejects `/devtools/browser/` paths and forbidden query or fragment parameters.
 * - Allows same-origin URLs (e.g. `hugo-fakes` at `https://hugo.localtest.me/fake/...`),
 *   flagging `isSameOrigin: true` so the caller strips `allow-same-origin` from
 *   `sandbox` and prevents `allow-scripts` + `allow-same-origin` sandbox escape.
 */
export function validateLiveViewUrl(
  rawUrl: string,
  appOrigin?: string,
): LiveViewUrlValidationResult {
  const trimmed = rawUrl.trim();
  if (!trimmed) {
    return { ok: false, reason: 'Live View URL is missing.' };
  }

  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return { ok: false, reason: 'Live View URL must be an absolute http(s) URL with a host.' };
  }

  const protocol = parsed.protocol.toLowerCase();
  if ((protocol !== 'http:' && protocol !== 'https:') || !parsed.hostname) {
    return {
      ok: false,
      reason: `Unsupported Live View URL scheme "${parsed.protocol}" or missing host.`,
    };
  }

  if (parsed.username !== '' || parsed.password !== '') {
    return { ok: false, reason: 'Live View URL must not include embedded credentials.' };
  }

  if (parsed.pathname.toLowerCase().includes('/devtools/browser/')) {
    return { ok: false, reason: 'Live View URL must not expose raw CDP /devtools/browser/ paths.' };
  }

  for (const param of parsed.searchParams.keys()) {
    if (FORBIDDEN_LIVE_VIEW_PARAMS.has(param.trim().toLowerCase())) {
      return {
        ok: false,
        reason: `Live View URL contains forbidden query parameter "${param}".`,
      };
    }
  }

  if (parsed.hash && parsed.hash.length > 1) {
    const fragParams = new URLSearchParams(parsed.hash.slice(1));
    for (const param of fragParams.keys()) {
      if (FORBIDDEN_LIVE_VIEW_PARAMS.has(param.trim().toLowerCase())) {
        return {
          ok: false,
          reason: `Live View URL contains forbidden fragment parameter "${param}".`,
        };
      }
    }
  }

  const resolvedAppOrigin =
    appOrigin ??
    (typeof window !== 'undefined' && window.location?.origin && window.location.origin !== 'null'
      ? window.location.origin
      : undefined);

  const isSameOrigin = Boolean(resolvedAppOrigin && parsed.origin === resolvedAppOrigin);
  return { ok: true, href: parsed.href, isSameOrigin };
}

function backendDisplayName(kind: BrowserBackendKind): string {
  switch (kind) {
    case 'browserbase-mcp':
      return 'Browserbase';
    case 'kernel-mcp':
      return 'Kernel';
    case 'playwright-mcp':
      return 'Playwright MCP';
    case 'playwright-persistent-mcp':
      return 'Playwright Persistent';
    case 'chrome-devtools-mcp':
      return 'Chrome DevTools';
    case 'box-chromedp':
      return 'Companion ChromeDP';
    case 'custom-mcp-browser':
      return 'Custom MCP Browser';
    default: {
      const _exhaustive: never = kind;
      return _exhaustive;
    }
  }
}

function computeRemainingSeconds(expiresAt: string | undefined, nowMs: number): number | null {
  if (!expiresAt) {
    return null;
  }
  const target = Date.parse(expiresAt);
  if (Number.isNaN(target)) {
    return null;
  }
  return Math.max(0, Math.floor((target - nowMs) / 1000));
}

function formatCountdown(seconds: number | null): string {
  if (seconds === null) {
    return 'Session active';
  }
  if (seconds <= 0) {
    return 'Expired';
  }
  const mins = Math.floor(seconds / 60);
  const secs = seconds % 60;
  return `${mins}:${secs.toString().padStart(2, '0')} remaining`;
}

/**
 * Reusable S07 Live Computer provider Live View component for managed cloud
 * browser handoffs (`browserbase-mcp`, `kernel-mcp`). Renders a validated
 * sandboxed iframe (omitting `allow-same-origin` whenever same-origin to
 * prevent `window.parent` sandbox escape), Casbin-gated (`sign_in:write`)
 * takeover/hand-back/finish controls, read-only interaction shield until
 * takeover is active, backend badge, and expiry countdown.
 */
export function ProviderLiveViewFrame({
  liveViewUrl,
  backendKind,
  expiresAt,
  takeoverActive = false,
  onTakeover,
  onHandback,
  onSignInFinish,
}: ProviderLiveViewFrameProps) {
  const perms = usePermissions();
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [localTakeover, setLocalTakeover] = useState(takeoverActive);

  // Exact OpenAPI x-authz contract: takeOverSignIn, finishSignIn, and cancelSignIn
  // all require `sign_in:write` (viewers hold only `sign_in:read`).
  const canSignInWrite = perms.permissionsLoaded && perms.hasPermission('sign_in', 'write');

  useEffect(() => {
    setLocalTakeover(takeoverActive);
  }, [takeoverActive]);

  useEffect(() => {
    if (!expiresAt) {
      return;
    }
    const timer = window.setInterval(() => setNowMs(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, [expiresAt]);

  const urlValidation = useMemo(() => validateLiveViewUrl(liveViewUrl), [liveViewUrl]);
  const remaining = computeRemainingSeconds(expiresAt, nowMs);
  const expired = remaining !== null && remaining <= 0;
  const providerName = backendDisplayName(backendKind);
  const effectiveTakeover = canSignInWrite && localTakeover && !expired && urlValidation.ok;
  const iframeSandbox =
    urlValidation.ok && urlValidation.isSameOrigin
      ? 'allow-scripts allow-forms'
      : 'allow-scripts allow-forms allow-same-origin';

  return (
    <Card data-testid="provider-live-view-frame">
      <CardHeader className="flex flex-wrap flex-row items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <CardTitle>Live View Handoff</CardTitle>
          <StatusPill
            tone="info"
            data-testid="provider-live-view-badge"
            label={`Backend: ${providerName}`}
          />
          <StatusPill
            tone={expired ? 'error' : 'ok'}
            data-testid="provider-live-view-countdown"
            label={formatCountdown(remaining)}
          />
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {canSignInWrite &&
            (!effectiveTakeover ? (
              <Button
                size="sm"
                variant="primary"
                data-testid="screen-takeover"
                disabled={expired || !urlValidation.ok}
                onClick={() => {
                  setLocalTakeover(true);
                  onTakeover?.();
                }}
              >
                Take over
              </Button>
            ) : (
              <Button
                size="sm"
                variant="outline"
                data-testid="screen-handback"
                onClick={() => {
                  setLocalTakeover(false);
                  onHandback?.();
                }}
              >
                Hand back
              </Button>
            ))}
          {canSignInWrite && (
            <Button
              size="sm"
              variant="primary"
              data-testid="signin-finish"
              disabled={expired || !urlValidation.ok}
              onClick={() => onSignInFinish?.()}
            >
              Finish sign-in
            </Button>
          )}
        </div>
      </CardHeader>
      <CardContent>
        {expired ? (
          <div
            role="alert"
            data-testid="provider-live-view-expired"
            className="border p-4 text-sm"
            style={{
              borderColor: 'var(--hugo-status-error)',
              borderRadius: 'var(--hugo-radius-sm)',
            }}
          >
            Live View URL expired. Request a new sign-in handoff from the bot.
          </div>
        ) : !urlValidation.ok ? (
          <div
            role="alert"
            data-testid="provider-live-view-invalid-url"
            className="border p-4 text-sm"
            style={{
              borderColor: 'var(--hugo-status-error)',
              borderRadius: 'var(--hugo-radius-sm)',
            }}
          >
            Blocked unsafe Live View URL: {urlValidation.reason}
          </div>
        ) : (
          <div className="relative">
            <iframe
              title={`${providerName} Live View`}
              src={urlValidation.href}
              data-testid="provider-live-view-iframe"
              data-interactive={effectiveTakeover ? 'true' : 'false'}
              tabIndex={effectiveTakeover ? 0 : -1}
              aria-hidden={!effectiveTakeover}
              sandbox={iframeSandbox}
              referrerPolicy="no-referrer"
              className="h-96 w-full border"
              style={{
                borderColor: 'var(--hugo-fill-border)',
                borderRadius: 'var(--hugo-radius-sm)',
                backgroundColor: 'var(--hugo-surface-canvas)',
                pointerEvents: effectiveTakeover ? 'auto' : 'none',
              }}
            />
            {!effectiveTakeover && (
              <div
                data-testid="provider-live-view-shield"
                aria-label="Read-only preview — click Take over to interact"
                className="absolute inset-0 z-10 flex items-end justify-end p-2"
                style={{ backgroundColor: 'transparent' }}
              >
                <StatusPill tone="info" label="Preview only — Take over to interact" />
              </div>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  );
}
