import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useNavigate, useSearch } from '@tanstack/react-router';
import {
  Button,
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
  ScreenState,
  StatusPill,
  type ScreenLifecycleState,
} from '../../components/ui';
import {
  extractSessionTokens,
  useApiClient,
  useSessionTokenStore,
} from '../../app/api';
import {
  sanitizeRedirectPath,
  useAuth,
  useOnlineStatus,
} from '../../app/auth';
import {
  buildProviderStartHref,
  buildReturnToPath,
  exchangeSsoCallback,
  sanitizeHandoffId,
  useChooseAccountMutation,
  usePublicAuthProvidersQuery,
  useSsoStartMutation,
  type ChooserChallenge,
  type PublicAuthProvider,
} from './queries';

export interface LoginRouteProps {
  /** Override search params in unit tests; defaults to TanStack Router search params. */
  initialRedirect?: string;
  initialHandoff?: string;
  initialCallbackCode?: string;
  initialCallbackState?: string;
  initialError?: string;
  /** Optional pre-populated chooser challenge (e.g. from test harness or SSR). */
  initialChooser?: ChooserChallenge;
  /** Intercepts full-page browser redirects to OIDC authorize URLs (testable without jsdom navigation errors). */
  onExternalRedirect?: (url: string) => void;
}

interface LoginSearchParams {
  redirect?: string;
  handoff?: string;
  code?: string;
  state?: string;
  error?: string;
}

function defaultExternalRedirect(url: string): void {
  if (typeof window !== 'undefined') {
    window.location.assign(url);
  }
}

/**
 * Unified, non-leaking auth error message (`AUTH-TENANCY.md` §4:
 * never reveal whether an email exists, which tenant owns it, or raw tokens).
 */
function formatUnifiedAuthError(rawErrorCode: string | undefined): string {
  if (!rawErrorCode) {
    return 'Sign-in could not be completed. Please try again or contact your workspace administrator.';
  }
  const normalized = rawErrorCode.trim().toLowerCase();
  if (normalized === 'cancelled' || normalized === 'access_denied') {
    return 'Sign-in was cancelled or refused by the identity provider. Please try again.';
  }
  return 'Sign-in could not be completed. Verify your account access or try again.';
}

export function LoginRoute({
  initialRedirect,
  initialHandoff,
  initialCallbackCode,
  initialCallbackState,
  initialError,
  initialChooser,
  onExternalRedirect = defaultExternalRedirect,
}: LoginRouteProps = {}) {
  const api = useApiClient();
  const tokenStore = useSessionTokenStore();
  const auth = useAuth();
  const online = useOnlineStatus();
  const navigate = useNavigate();

  const routerSearch = useSearch({ strict: false }) as LoginSearchParams | undefined;

  const safeRedirect = useMemo(
    () => sanitizeRedirectPath(initialRedirect ?? routerSearch?.redirect),
    [initialRedirect, routerSearch?.redirect],
  );
  const safeHandoff = useMemo(
    () => sanitizeHandoffId(initialHandoff ?? routerSearch?.handoff),
    [initialHandoff, routerSearch?.handoff],
  );
  const callbackCode = initialCallbackCode ?? routerSearch?.code;
  const callbackState = initialCallbackState ?? routerSearch?.state;
  const urlError = initialError ?? routerSearch?.error;

  const returnTo = useMemo(
    () => buildReturnToPath({ handoff: safeHandoff, redirect: safeRedirect }),
    [safeHandoff, safeRedirect],
  );

  const providersQuery = usePublicAuthProvidersQuery(online);
  const ssoStartMutation = useSsoStartMutation();
  const chooseAccountMutation = useChooseAccountMutation();

  const [chooser, setChooser] = useState<ChooserChallenge | null>(initialChooser ?? null);
  const [callbackPending, setCallbackPending] = useState<boolean>(
    Boolean(callbackCode && callbackState),
  );
  const [authError, setAuthError] = useState<string | null>(
    urlError ? formatUnifiedAuthError(urlError) : null,
  );
  const [selectedIdp, setSelectedIdp] = useState<string | undefined>(undefined);
  const callbackProcessedRef = useRef<string | null>(null);

  // Redirect already-authenticated sessions straight to destination (or native app handoff).
  useEffect(() => {
    if (auth.status !== 'authenticated') {
      return;
    }
    if (safeHandoff) {
      onExternalRedirect(`/auth/app-complete?handoff=${encodeURIComponent(safeHandoff)}`);
      return;
    }
    void navigate({ to: safeRedirect ?? '/', replace: true });
  }, [auth.status, safeHandoff, safeRedirect, navigate, onExternalRedirect]);

  // Complete OIDC callback when redirected back with `code` + `state`.
  useEffect(() => {
    if (!callbackCode || !callbackState || !online) {
      return;
    }
    const key = `${callbackCode}:${callbackState}`;
    if (callbackProcessedRef.current === key) {
      return;
    }
    callbackProcessedRef.current = key;
    setCallbackPending(true);
    setAuthError(null);

    let cancelled = false;
    void exchangeSsoCallback(api, { code: callbackCode, state: callbackState })
      .then(async (outcome) => {
        if (cancelled) return;
        if (outcome.kind === 'chooser') {
          setChooser(outcome.challenge);
          setCallbackPending(false);
          return;
        }
        const tokens = extractSessionTokens(outcome.session);
        if (tokens) {
          tokenStore.setTokens(tokens);
        }
        await auth.refreshAuth();
        if (cancelled) return;
        setCallbackPending(false);
        if (safeHandoff) {
          onExternalRedirect(`/auth/app-complete?handoff=${encodeURIComponent(safeHandoff)}`);
        } else {
          void navigate({ to: safeRedirect ?? '/', replace: true });
        }
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setCallbackPending(false);
        setAuthError(
          err instanceof Error && err.message
            ? err.message
            : formatUnifiedAuthError(undefined),
        );
      });

    return () => {
      cancelled = true;
    };
  }, [
    api,
    auth,
    callbackCode,
    callbackState,
    navigate,
    onExternalRedirect,
    online,
    safeHandoff,
    safeRedirect,
    tokenStore,
  ]);

  const providers = useMemo(
    () => providersQuery.data?.providers ?? [],
    [providersQuery.data?.providers],
  );
  const endpointMissing = providersQuery.data?.endpointMissing === true;

  const googleProvider = useMemo<PublicAuthProvider | undefined>(
    () =>
      providers.find(
        (p) => p.provider_preset === 'google' || p.idp.toLowerCase() === 'google',
      ),
    [providers],
  );

  const enterpriseProviders = useMemo<PublicAuthProvider[]>(
    () =>
      providers.filter(
        (p) => p.provider_preset !== 'google' && p.idp.toLowerCase() !== 'google',
      ),
    [providers],
  );

  const activeEnterpriseProvider = useMemo<PublicAuthProvider | undefined>(() => {
    if (enterpriseProviders.length === 0) {
      return undefined;
    }
    if (selectedIdp) {
      const found = enterpriseProviders.find((p) => p.idp === selectedIdp);
      if (found) return found;
    }
    return enterpriseProviders[0];
  }, [enterpriseProviders, selectedIdp]);

  const handleSsoSignIn = useCallback(async () => {
    if (!online || ssoStartMutation.isPending) {
      return;
    }
    setAuthError(null);
    const idp = activeEnterpriseProvider?.idp ?? 'fake';
    const directHref = activeEnterpriseProvider?.start_url
      ? buildProviderStartHref(activeEnterpriseProvider.start_url, returnTo)
      : undefined;

    try {
      const result = await ssoStartMutation.mutateAsync({
        idp,
        redirect: returnTo,
      });
      onExternalRedirect(result.authorizeUrl);
    } catch (err: unknown) {
      if (directHref) {
        onExternalRedirect(directHref);
        return;
      }
      setAuthError(
        err instanceof Error && err.message
          ? err.message
          : formatUnifiedAuthError(undefined),
      );
    }
  }, [
    activeEnterpriseProvider,
    onExternalRedirect,
    online,
    returnTo,
    ssoStartMutation,
  ]);

  const handleGoogleSignIn = useCallback(() => {
    if (!online || !googleProvider) {
      return;
    }
    setAuthError(null);
    const href = buildProviderStartHref(googleProvider.start_url, returnTo);
    if (!href) {
      setAuthError('Google sign-in is misconfigured. Please contact your administrator.');
      return;
    }
    onExternalRedirect(href);
  }, [googleProvider, onExternalRedirect, online, returnTo]);

  const handlePickAccount = useCallback(
    async (accountId: string) => {
      if (!chooser || !online || chooseAccountMutation.isPending) {
        return;
      }
      setAuthError(null);
      try {
        const session = await chooseAccountMutation.mutateAsync({
          chooser_ticket: chooser.chooser_ticket,
          account_id: accountId,
        });
        const tokens = extractSessionTokens(session);
        if (tokens) {
          tokenStore.setTokens(tokens);
        }
        await auth.refreshAuth();
        if (safeHandoff) {
          onExternalRedirect(`/auth/app-complete?handoff=${encodeURIComponent(safeHandoff)}`);
        } else {
          void navigate({ to: safeRedirect ?? '/', replace: true });
        }
      } catch (err: unknown) {
        setAuthError(
          err instanceof Error && err.message
            ? err.message
            : 'Account selection could not be completed. Please try again.',
        );
      }
    },
    [
      auth,
      chooseAccountMutation,
      chooser,
      navigate,
      onExternalRedirect,
      online,
      safeHandoff,
      safeRedirect,
      tokenStore,
    ],
  );

  const handleRetry = useCallback(() => {
    setAuthError(null);
    setChooser(null);
    callbackProcessedRef.current = null;
    void providersQuery.refetch();
  }, [providersQuery]);

  const providersEmpty =
    !endpointMissing &&
    providersQuery.isSuccess &&
    providers.length === 0 &&
    !chooser;

  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online) {
    lifecycle = 'offline';
  } else if (callbackPending || (providersQuery.isPending && !chooser && !authError)) {
    lifecycle = 'loading';
  } else if (authError || providersQuery.isError) {
    lifecycle = 'error';
  } else if (providersEmpty) {
    lifecycle = 'empty';
  }

  const effectiveError =
    authError ??
    (providersQuery.error instanceof Error
      ? providersQuery.error.message
      : 'Unable to load sign-in providers. Please retry.');

  const statusTone =
    lifecycle === 'offline'
      ? 'warn'
      : lifecycle === 'error'
        ? 'error'
        : lifecycle === 'loading'
          ? 'info'
          : chooser
            ? 'info'
            : 'ok';

  const statusLabel =
    lifecycle === 'offline'
      ? 'Offline'
      : lifecycle === 'error'
        ? 'Sign-in error'
        : lifecycle === 'loading'
          ? callbackPending
            ? 'Completing sign-in'
            : 'Loading'
          : chooser
            ? 'Select workspace'
            : 'Ready to sign in';

  return (
    <main
      data-testid="screen-login"
      className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center gap-4 p-6"
    >
      <Card>
        <CardHeader>
          <div className="flex items-center justify-between gap-2">
            <CardTitle>Sign in to HUGO</CardTitle>
            <StatusPill
              data-testid="login-status-pill"
              tone={statusTone}
              label={statusLabel}
            />
          </div>
          <CardDescription>
            {safeHandoff
              ? 'Sign in to finish connecting your HUGO desktop or mobile app.'
              : 'Sign in with your workspace identity provider to continue.'}
          </CardDescription>
        </CardHeader>

        <CardContent className="space-y-4">
          {safeHandoff && (
            <div
              data-testid="login-handoff-banner"
              role="status"
              className="border px-3 py-2 text-xs"
              style={{
                backgroundColor: 'var(--hugo-status-info-surface)',
                borderColor: 'var(--hugo-status-info)',
                color: 'var(--hugo-ink-primary)',
                borderRadius: 'var(--hugo-radius-sm)',
              }}
            >
              App sign-in request active. After signing in you will return to your app.
            </div>
          )}

          <ScreenState
            state={lifecycle}
            emptyTitle="No sign-in providers configured"
            emptyDescription="Ask your workspace administrator to configure an OIDC identity provider."
            errorMessage={effectiveError}
            onRetry={handleRetry}
            retryTestId="login-error-retry"
          >
            {chooser ? (
              <div data-testid="login-account-chooser" className="space-y-3">
                <p
                  className="m-0 text-sm"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  Choose the workspace account you want to open:
                </p>
                <div className="space-y-2">
                  {chooser.accounts.map((account) => (
                    <Button
                      key={account.account_id}
                      data-testid="login-account-pick"
                      data-account-id={account.account_id}
                      variant="default"
                      className="w-full justify-between"
                      disabled={chooseAccountMutation.isPending || !online}
                      onClick={() => void handlePickAccount(account.account_id)}
                    >
                      <span>
                        {account.display_name || account.account_slug || account.account_id}
                      </span>
                      <span
                        className="font-mono text-xs"
                        style={{ color: 'var(--hugo-ink-muted)' }}
                      >
                        {account.account_slug || account.account_id}
                      </span>
                    </Button>
                  ))}
                </div>
              </div>
            ) : (
              <div className="space-y-3">
                {enterpriseProviders.length > 1 && (
                  <label className="block space-y-1 text-xs">
                    <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Identity provider
                    </span>
                    <select
                      data-testid="login-idp-select"
                      value={activeEnterpriseProvider?.idp ?? ''}
                      onChange={(e) => setSelectedIdp(e.target.value)}
                      className="hugo-focus-ring w-full border px-3 py-2 text-sm"
                      style={{
                        backgroundColor: 'var(--hugo-fill-control)',
                        borderColor: 'var(--hugo-fill-border-strong)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-md)',
                      }}
                    >
                      {enterpriseProviders.map((provider) => (
                        <option key={provider.idp} value={provider.idp}>
                          {provider.display_name}
                        </option>
                      ))}
                    </select>
                  </label>
                )}

                {(enterpriseProviders.length > 0 || endpointMissing) && (
                  <Button
                    data-testid="login-sso"
                    variant="primary"
                    className="w-full"
                    disabled={!online || ssoStartMutation.isPending}
                    onClick={() => void handleSsoSignIn()}
                  >
                    {ssoStartMutation.isPending
                      ? 'Redirecting to SSO…'
                      : activeEnterpriseProvider
                        ? `Sign in with ${activeEnterpriseProvider.display_name}`
                        : 'Sign in with SSO'}
                  </Button>
                )}

                {googleProvider && (
                  <Button
                    data-testid="login-google"
                    variant="outline"
                    className="w-full"
                    disabled={!online || ssoStartMutation.isPending}
                    onClick={handleGoogleSignIn}
                  >
                    {googleProvider.display_name || 'Continue with Google'}
                  </Button>
                )}
              </div>
            )}
          </ScreenState>
        </CardContent>

        <CardFooter className="justify-between text-xs">
          <span style={{ color: 'var(--hugo-ink-muted)' }}>
            Protected by OIDC PKCE
          </span>
          {chooser && (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                setChooser(null);
                setAuthError(null);
              }}
            >
              Back to sign in
            </Button>
          )}
        </CardFooter>
      </Card>
    </main>
  );
}
