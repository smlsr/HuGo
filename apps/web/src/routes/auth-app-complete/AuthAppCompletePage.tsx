import { useCallback, useEffect, useRef, useState } from 'react';
import type { components } from '@hugo/api-client-ts';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import { useApiClient } from '../../app/api';
import { useOnlineStatus, usePermissions } from '../../app/auth';
import {
  captureHandoffKeyFromFragment,
  clearHandoffKey,
  peekHandoffKey,
  takePendingHandoff,
} from './pendingHandoff';
import {
  DEEP_LINK_CALLBACK_URL,
  postToLoopback,
  validateClientCallbackUrl,
} from './validate';

type CompleteResponse = components['schemas']['AppAuthHandoffCompleteResponse'];

type CompleteOutcome =
  | { readonly kind: 'ok'; readonly data: CompleteResponse }
  | { readonly kind: 'err'; readonly detail: string }
  | { readonly kind: 'net' };

type DeliveryPhase =
  | 'idle'
  | 'completing'
  | 'posting'
  | 'delivered'
  | 'fallback'
  | 'error';

export interface AuthAppCompletePageProps {
  /** Handoff ULID from `/auth/app-complete?handoff=<id>`. */
  handoffId?: string;
  /** Optional explicit client `handoff_key` override (otherwise read from `#handoff_key` / `sessionStorage`). */
  handoffKey?: string;
  /** Optional tenant account override from the active chooser selection. */
  accountId?: string;
  /** Injectable fetch function for the browser-to-loopback POST (defaults to `globalThis.fetch`). */
  loopbackFetch?: typeof fetch;
  /** Injectable launcher for mobile `hugo://auth/callback?code=...&state=...` deep links. */
  openDeepLink?: (url: string) => void;
  /** Injectable clipboard writer (defaults to `navigator.clipboard.writeText`). */
  writeClipboard?: (text: string) => Promise<void>;
  /** Navigation handler for the "Return to HuGo Web" button. */
  onReturnWeb?: () => void;
}

function defaultWriteClipboard(text: string): Promise<void> {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    return navigator.clipboard.writeText(text);
  }
  return Promise.reject(new Error('Clipboard API unavailable'));
}

function defaultOpenDeepLink(url: string): void {
  if (typeof window !== 'undefined') {
    window.location.assign(url);
  }
}

function buildDeepLinkUrl(exchangeCode: string, stateKey: string): string {
  const url = new URL(DEEP_LINK_CALLBACK_URL);
  url.searchParams.set('code', exchangeCode);
  url.searchParams.set('state', stateKey);
  return url.toString();
}

function statusPillForPhase(
  phase: DeliveryPhase,
  online: boolean,
): { tone: 'ok' | 'warn' | 'error' | 'info'; label: string } {
  if (!online && phase !== 'delivered') {
    return { tone: 'warn', label: 'Offline' };
  }
  switch (phase) {
    case 'idle':
      return { tone: 'info', label: 'Missing handoff' };
    case 'completing':
      return { tone: 'info', label: 'Completing sign-in' };
    case 'posting':
      return { tone: 'info', label: 'Connecting to local app' };
    case 'delivered':
      return { tone: 'ok', label: 'Signed in' };
    case 'fallback':
      return { tone: 'warn', label: 'Manual code required' };
    case 'error':
      return { tone: 'error', label: 'Sign-in failed' };
    default: {
      const _exhaustive: never = phase;
      return _exhaustive;
    }
  }
}

export function AuthAppCompletePage({
  handoffId,
  handoffKey,
  accountId,
  loopbackFetch = fetch,
  openDeepLink = defaultOpenDeepLink,
  writeClipboard = defaultWriteClipboard,
  onReturnWeb,
}: AuthAppCompletePageProps) {
  const api = useApiClient();
  const online = useOnlineStatus();
  const { permissionsLoaded, hasPermission } = usePermissions();

  const normalizedHandoffId = handoffId?.trim() ?? '';
  const canComplete = hasPermission('self', 'write');

  const [phase, setPhase] = useState<DeliveryPhase>(
    normalizedHandoffId ? 'completing' : 'idle',
  );
  const [completion, setCompletion] = useState<CompleteResponse | null>(null);
  const [deepLinkTarget, setDeepLinkTarget] = useState<string | null>(null);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [deliveryNotice, setDeliveryNotice] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);

  // Share one single-use completion promise across React StrictMode remounts
  // and guard delivery once handled so online/permission flips never re-POST.
  const inflightRef = useRef<{ id: string; promise: Promise<CompleteOutcome> } | null>(
    null,
  );
  const handledRef = useRef<string | null>(null);

  const handoffKeyRef = useRef<string | undefined>(
    handoffKey?.trim() || captureHandoffKeyFromFragment() || peekHandoffKey(),
  );

  useEffect(() => {
    // Clear any pending handoff persisted before login once the completion screen mounts.
    takePendingHandoff();
    const captured = handoffKey?.trim() || captureHandoffKeyFromFragment() || peekHandoffKey();
    if (captured) {
      handoffKeyRef.current = captured;
    }
  }, [handoffKey]);

  const deliverToLoopback = useCallback(
    async (data: CompleteResponse) => {
      const validation = validateClientCallbackUrl(
        data.callback_mode,
        data.callback_url,
      );
      if (!validation.valid) {
        setPhase('error');
        setErrorMessage(validation.reason);
        return;
      }

      if (data.callback_mode === 'manual_code') {
        setPhase('fallback');
        setDeliveryNotice(
          'Copy the one-time verification code below and paste it into the HuGo app or CLI.',
        );
        return;
      }

      if (data.callback_mode === 'deep_link') {
        const launchUrl = buildDeepLinkUrl(data.exchange_code, data.state);
        setDeepLinkTarget(launchUrl);
        openDeepLink(launchUrl);
        setPhase('delivered');
        setDeliveryNotice(
          'Signed in — you can return to HuGo. If the mobile app did not reopen automatically, tap Open HuGo app or enter the one-time code below.',
        );
        return;
      }

      setPhase('posting');
      setDeliveryNotice(null);
      try {
        await postToLoopback(
          validation.url,
          {
            handoff_id: data.handoff_id,
            exchange_code: data.exchange_code,
            state: data.state,
            handoff_key: handoffKeyRef.current ?? peekHandoffKey(),
          },
          loopbackFetch,
        );
        clearHandoffKey();
        setPhase('delivered');
        setDeliveryNotice('Signed in — you can return to HuGo.');
      } catch {
        setPhase('fallback');
        setDeliveryNotice(
          'Could not reach the local HuGo app on 127.0.0.1. Retry the local handoff or copy the one-time verification code below.',
        );
      }
    },
    [loopbackFetch, openDeepLink],
  );

  useEffect(() => {
    if (!normalizedHandoffId) {
      setPhase('idle');
      return;
    }
    if (!online || !permissionsLoaded || !canComplete) {
      return;
    }
    if (handledRef.current === normalizedHandoffId) {
      return;
    }

    if (inflightRef.current?.id !== normalizedHandoffId) {
      const promise: Promise<CompleteOutcome> = api
        .POST('/api/v1/auth/app/handoffs/{handoffId}/complete', {
          params: { path: { handoffId: normalizedHandoffId } },
          body: accountId ? { account_id: accountId } : {},
        })
        .then(
          (res): CompleteOutcome => {
            if (res.error || !res.data) {
              const problem = res.error as { detail?: string; code?: string } | undefined;
              return {
                kind: 'err',
                detail:
                  problem?.detail ??
                  'This app sign-in request has expired or was already used. Start sign-in again from the HuGo app.',
              };
            }
            return { kind: 'ok', data: res.data };
          },
          (): CompleteOutcome => ({ kind: 'net' }),
        );
      inflightRef.current = { id: normalizedHandoffId, promise };
    }

    let cancelled = false;
    setPhase('completing');
    setErrorMessage(null);

    void inflightRef.current.promise.then(async (outcome) => {
      if (cancelled || handledRef.current === normalizedHandoffId) {
        return;
      }
      handledRef.current = normalizedHandoffId;
      switch (outcome.kind) {
        case 'ok':
          setCompletion(outcome.data);
          await deliverToLoopback(outcome.data);
          break;
        case 'err':
          setPhase('error');
          setErrorMessage(outcome.detail);
          break;
        case 'net':
          setPhase('error');
          setErrorMessage(
            'Could not complete app sign-in. Check your connection and try again.',
          );
          break;
        default: {
          const _exhaustive: never = outcome;
          return _exhaustive;
        }
      }
    });

    return () => {
      cancelled = true;
    };
  }, [
    accountId,
    api,
    canComplete,
    deliverToLoopback,
    normalizedHandoffId,
    online,
    permissionsLoaded,
  ]);

  const handleRetryPost = () => {
    if (!completion) {
      return;
    }
    void deliverToLoopback(completion);
  };

  const handleOpenApp = () => {
    if (!deepLinkTarget) {
      return;
    }
    openDeepLink(deepLinkTarget);
  };

  const handleCopyCode = () => {
    if (!completion?.manual_code) {
      return;
    }
    void writeClipboard(completion.manual_code)
      .then(() => {
        setCopied(true);
      })
      .catch(() => {
        setCopied(false);
      });
  };

  const handleReturnWeb = () => {
    if (onReturnWeb) {
      onReturnWeb();
    } else if (typeof window !== 'undefined') {
      window.location.assign('/');
    }
  };

  const badge = statusPillForPhase(phase, online);

  if (permissionsLoaded && !canComplete) {
    return (
      <section
        data-testid="screen-auth-app-complete"
        className="mx-auto w-full max-w-lg space-y-4 p-6"
      >
        <Card>
          <CardHeader>
            <div className="flex items-center justify-between gap-2">
              <CardTitle>Complete HuGo App Sign-In</CardTitle>
              <StatusPill tone="error" label="Forbidden" />
            </div>
          </CardHeader>
          <CardContent className="space-y-4">
            <div data-testid="app-auth-status" role="alert">
              <ScreenState
                state="error"
                errorMessage="Your account does not have permission (self:write) to complete app sign-in handoffs."
              />
            </div>
            <Button
              variant="outline"
              data-testid="app-auth-return-web"
              onClick={handleReturnWeb}
            >
              Return to HuGo Web
            </Button>
          </CardContent>
        </Card>
      </section>
    );
  }

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online && phase !== 'delivered') {
    lifecycle = 'offline';
  } else if (!normalizedHandoffId) {
    lifecycle = 'empty';
  } else if (!permissionsLoaded || phase === 'completing' || phase === 'posting') {
    lifecycle = 'loading';
  } else if (phase === 'error') {
    lifecycle = 'error';
  }

  const showManualFallback =
    completion !== null &&
    (phase === 'fallback' ||
      (phase === 'delivered' && completion.callback_mode === 'deep_link'));

  return (
    <section
      data-testid="screen-auth-app-complete"
      className="mx-auto w-full max-w-lg space-y-4 p-6"
    >
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-2">
            <CardTitle>Complete HuGo App Sign-In</CardTitle>
            <StatusPill tone={badge.tone} label={badge.label} />
          </div>
          <CardDescription>
            Handoff your browser session securely to the local HuGo desktop, mobile, or CLI app using PKCE S256.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-4">
          <div data-testid="app-auth-status" role="status" aria-live="polite">
            <ScreenState
              state={lifecycle}
              emptyTitle="No pending app sign-in request"
              emptyDescription="Start sign-in from the HuGo desktop app, mobile app, or CLI to open this completion page."
              errorMessage={errorMessage ?? undefined}
            >
              <div className="space-y-4">
                {phase === 'delivered' && (
                  <p className="m-0 text-sm font-medium">
                    {deliveryNotice ?? 'Signed in — you can return to HuGo.'}
                  </p>
                )}

                {phase === 'fallback' && (
                  <p className="m-0 text-sm" style={{ color: 'var(--hugo-ink-secondary)' }}>
                    {deliveryNotice}
                  </p>
                )}

                {showManualFallback && completion && (
                  <div
                    className="space-y-3 rounded-md border p-4"
                    style={{
                      borderColor: 'var(--hugo-fill-border-strong)',
                      backgroundColor: 'var(--hugo-fill-subtle)',
                    }}
                  >
                    <div
                      className="text-xs font-semibold uppercase tracking-wide"
                      style={{ color: 'var(--hugo-ink-muted)' }}
                    >
                      One-time verification code
                    </div>
                    <code
                      data-testid="app-auth-manual-code"
                      className="block font-mono text-lg font-semibold tracking-wider"
                    >
                      {completion.manual_code}
                    </code>
                    <div className="flex flex-wrap items-center gap-2">
                      {completion.callback_mode === 'deep_link' && deepLinkTarget && (
                        <Button
                          variant="primary"
                          size="sm"
                          data-testid="app-auth-open-app"
                          onClick={handleOpenApp}
                        >
                          Open HuGo app
                        </Button>
                      )}
                      <Button
                        variant="outline"
                        size="sm"
                        data-testid="app-auth-copy-code"
                        onClick={handleCopyCode}
                      >
                        {copied ? 'Copied' : 'Copy code'}
                      </Button>
                      {completion.callback_mode === 'loopback_post' && (
                        <Button
                          variant="primary"
                          size="sm"
                          data-testid="app-auth-retry-post"
                          onClick={handleRetryPost}
                        >
                          Retry local handoff
                        </Button>
                      )}
                    </div>
                  </div>
                )}
              </div>
            </ScreenState>
          </div>

          <div className="flex flex-wrap items-center justify-end gap-2 pt-2">
            <Button
              variant="ghost"
              size="sm"
              data-testid="app-auth-return-web"
              onClick={handleReturnWeb}
            >
              Return to HuGo Web
            </Button>
          </div>
        </CardContent>
      </Card>
    </section>
  );
}
