import { useEffect, useState } from 'react';
import type { components } from '@hugo/api-client-ts';
import { Button, Card, CardContent, CardHeader, CardTitle, StatusPill } from '../../components/ui';

type BrowserBackendKind = components['schemas']['BrowserBackendKind'];

export interface ProviderLiveViewFrameProps {
  /** Short-lived provider signed Live View URL (e.g. `/fake/browser-mcp/live-view/{token}`). */
  liveViewUrl: string;
  backendKind: BrowserBackendKind;
  /** ISO 8601 expiry timestamp for the signed Live View URL. */
  expiresAt?: string;
  takeoverActive?: boolean;
  onTakeover?: () => void;
  onHandback?: () => void;
  onSignInFinish?: () => void;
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
 * browser handoffs (`browserbase-mcp`, `kernel-mcp`). Renders a sandboxed
 * iframe with explicit backend badge, expiry countdown, and S07 takeover/sign-in hooks.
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
  const [nowMs, setNowMs] = useState(() => Date.now());
  const [localTakeover, setLocalTakeover] = useState(takeoverActive);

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

  const remaining = computeRemainingSeconds(expiresAt, nowMs);
  const expired = remaining !== null && remaining <= 0;
  const providerName = backendDisplayName(backendKind);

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
          {!localTakeover ? (
            <Button
              size="sm"
              variant="primary"
              data-testid="screen-takeover"
              disabled={expired}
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
          )}
          <Button
            size="sm"
            variant="primary"
            data-testid="signin-finish"
            disabled={expired}
            onClick={() => onSignInFinish?.()}
          >
            Finish sign-in
          </Button>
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
        ) : (
          <iframe
            title={`${providerName} Live View`}
            src={liveViewUrl}
            data-testid="provider-live-view-iframe"
            sandbox="allow-scripts allow-forms allow-same-origin"
            referrerPolicy="no-referrer"
            className="h-96 w-full border"
            style={{
              borderColor: 'var(--hugo-fill-border)',
              borderRadius: 'var(--hugo-radius-sm)',
              backgroundColor: 'var(--hugo-surface-canvas)',
            }}
          />
        )}
      </CardContent>
    </Card>
  );
}
