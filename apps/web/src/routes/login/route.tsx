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
  Input,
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
  formatProviderButtonLabel,
  isSafeNavigationUrl,
  persistHandoffAndStripHash,
  sanitizeHandoffId,
  stashLoginReturnPath,
  takePendingLoginReturnPath,
  useChooseAccountMutation,
  usePasswordLoginMutation,
  usePublicAuthProvidersQuery,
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
  initialChooseAccount?: boolean;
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
  choose_account?: string;
}

function defaultExternalRedirect(url: string): void {
  if (typeof window !== 'undefined' && isSafeNavigationUrl(url)) {
    window.location.assign(url);
  }
}

function readWindowSearchParam(key: string): string | undefined {
  if (typeof window === 'undefined' || !window.location?.search) {
    return undefined;
  }
  const value = new URLSearchParams(window.location.search).get(key);
  return value !== null && value.trim() !== '' ? value : undefined;
}

function clearTransientLoginQueryParams(safeRedirect?: string, safeHandoff?: string): void {
  if (typeof window === 'undefined' || typeof window.history?.replaceState !== 'function') {
    return;
  }
  try {
    const params = new URLSearchParams();
    if (safeRedirect && safeRedirect !== '/') {
      params.set('redirect', safeRedirect);
    }
    if (safeHandoff) {
      params.set('handoff', safeHandoff);
    }
    const qs = params.toString();
    const cleanUrl = `${window.location.pathname}${qs ? `?${qs}` : ''}`;
    window.history.replaceState(window.history.state, '', cleanUrl);
  } catch {
    // Ignore history API restrictions.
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
  initialChooseAccount,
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
    () =>
      sanitizeRedirectPath(
        initialRedirect ?? routerSearch?.redirect ?? readWindowSearchParam('redirect'),
      ),
    [initialRedirect, routerSearch?.redirect],
  );
  const safeHandoff = useMemo(
    () =>
      sanitizeHandoffId(
        initialHandoff ?? routerSearch?.handoff ?? readWindowSearchParam('handoff'),
      ),
    [initialHandoff, routerSearch?.handoff],
  );
  const callbackCode =
    initialCallbackCode ?? routerSearch?.code ?? readWindowSearchParam('code');
  const callbackState =
    initialCallbackState ?? routerSearch?.state ?? readWindowSearchParam('state');
  const urlError =
    initialError ?? routerSearch?.error ?? readWindowSearchParam('error');
  const urlChooseAccount =
    initialChooseAccount === true ||
    routerSearch?.choose_account === '1' ||
    readWindowSearchParam('choose_account') === '1';

  const returnTo = useMemo(
    () => buildReturnToPath({ handoff: safeHandoff, redirect: safeRedirect }),
    [safeHandoff, safeRedirect],
  );

  const providersQuery = usePublicAuthProvidersQuery(online);
  const chooseAccountMutation = useChooseAccountMutation();
  const passwordLoginMutation = usePasswordLoginMutation();

  const [chooser, setChooser] = useState<ChooserChallenge | null>(initialChooser ?? null);
  const [cookieChooserDismissed, setCookieChooserDismissed] = useState(false);
  const [manualAccountId, setManualAccountId] = useState('');
  const [identifier, setIdentifier] = useState('');
  const [password, setPassword] = useState('');
  const [passwordError, setPasswordError] = useState<string | null>(null);
  const [callbackPending, setCallbackPending] = useState<boolean>(
    Boolean(callbackCode && callbackState),
  );
  const [authError, setAuthError] = useState<string | null>(
    urlError ? formatUnifiedAuthError(urlError) : null,
  );
  const [selectedIdp, setSelectedIdp] = useState<string | undefined>(undefined);
  const callbackProcessedRef = useRef<string | null>(null);
  const postLoginNavigatedRef = useRef(false);

  const showCookieChooser = !chooser && urlChooseAccount && !cookieChooserDismissed;
  const chooserVisible = chooser !== null || showCookieChooser;

  // Persist pending native-app handoff ULID (`hugo.app_auth.pending_handoff`) and
  // defensively strip any unexpected URL fragment on mount before any redirect.
  useEffect(() => {
    persistHandoffAndStripHash(safeHandoff);
  }, [safeHandoff]);

  const completePostLoginNavigation = useCallback(() => {
    if (postLoginNavigatedRef.current) {
      return;
    }
    postLoginNavigatedRef.current = true;
    const stashedReturnPath = takePendingLoginReturnPath();
    if (safeHandoff) {
      onExternalRedirect(`/auth/app-complete?handoff=${encodeURIComponent(safeHandoff)}`);
      return;
    }
    const targetPath = safeRedirect ?? stashedReturnPath ?? '/';
    if (targetPath.startsWith('/auth/app-complete')) {
      onExternalRedirect(targetPath);
      return;
    }
    try {
      const parsed = new URL(targetPath, 'http://localhost');
      const searchEntries = Object.fromEntries(parsed.searchParams.entries());
      const hashFragment = parsed.hash ? parsed.hash.slice(1) : undefined;
      void navigate({
        to: parsed.pathname,
        ...(Object.keys(searchEntries).length > 0 ? { search: searchEntries } : {}),
        ...(hashFragment ? { hash: hashFragment } : {}),
        replace: true,
      });
    } catch {
      void navigate({ to: '/', replace: true });
    }
  }, [navigate, onExternalRedirect, safeHandoff, safeRedirect]);

  // Redirect already-authenticated sessions straight to destination (or native app handoff).
  useEffect(() => {
    if (auth.status !== 'authenticated') {
      return;
    }
    completePostLoginNavigation();
  }, [auth.status, completePostLoginNavigation]);

  const { refreshAuth } = auth;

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
        const nextAuth = await refreshAuth();
        if (cancelled) return;
        setCallbackPending(false);
        if (nextAuth.status !== 'authenticated') {
          setAuthError(
            nextAuth.errorMessage ?? formatUnifiedAuthError(undefined),
          );
          return;
        }
        completePostLoginNavigation();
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
    refreshAuth,
    callbackCode,
    callbackState,
    completePostLoginNavigation,
    online,
    tokenStore,
  ]);

  const providers = useMemo(
    () => providersQuery.data?.providers ?? [],
    [providersQuery.data?.providers],
  );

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

  const hasAnySsoProvider = enterpriseProviders.length > 0 || Boolean(googleProvider);

  const handlePasswordSubmit = useCallback(
    async (e: React.FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const trimmedIdent = identifier.trim();
      if (!online || passwordLoginMutation.isPending || trimmedIdent === '' || password === '') {
        return;
      }
      setPasswordError(null);
      setAuthError(null);
      try {
        const outcome = await passwordLoginMutation.mutateAsync({
          identifier: trimmedIdent,
          password,
        });
        if (outcome.kind === 'chooser') {
          setChooser(outcome.challenge);
          setPassword('');
          return;
        }
        const tokens = extractSessionTokens(outcome.session);
        if (tokens) {
          tokenStore.setTokens(tokens);
        }
        const nextAuth = await auth.refreshAuth();
        if (nextAuth.status !== 'authenticated') {
          setPasswordError(
            nextAuth.errorMessage ?? formatUnifiedAuthError(undefined),
          );
          return;
        }
        setPassword('');
        completePostLoginNavigation();
      } catch (err: unknown) {
        setPasswordError(
          err instanceof Error && err.message
            ? err.message
            : 'Invalid username, email, or password.',
        );
      }
    },
    [
      auth,
      completePostLoginNavigation,
      identifier,
      online,
      password,
      passwordLoginMutation,
      tokenStore,
    ],
  );

  const handleSsoSignIn = useCallback(() => {
    if (!online || !activeEnterpriseProvider?.start_url) {
      return;
    }
    setAuthError(null);
    setPasswordError(null);
    const href = buildProviderStartHref(activeEnterpriseProvider.start_url);
    if (!href || !isSafeNavigationUrl(href)) {
      setAuthError('Single sign-on is misconfigured. Please contact your administrator.');
      return;
    }
    stashLoginReturnPath(returnTo);
    onExternalRedirect(href);
  }, [activeEnterpriseProvider, onExternalRedirect, online, returnTo]);

  const handleGoogleSignIn = useCallback(() => {
    if (!online || !googleProvider) {
      return;
    }
    setAuthError(null);
    setPasswordError(null);
    const href = buildProviderStartHref(googleProvider.start_url);
    if (!href || !isSafeNavigationUrl(href)) {
      setAuthError('Google sign-in is misconfigured. Please contact your administrator.');
      return;
    }
    stashLoginReturnPath(returnTo);
    onExternalRedirect(href);
  }, [googleProvider, onExternalRedirect, online, returnTo]);

  const handlePickAccount = useCallback(
    async (accountId: string) => {
      const trimmedAccountId = accountId.trim();
      if (!trimmedAccountId || !online || chooseAccountMutation.isPending) {
        return;
      }
      if (!chooser && !showCookieChooser) {
        return;
      }
      setAuthError(null);
      try {
        const body = chooser?.chooser_ticket
          ? { chooser_ticket: chooser.chooser_ticket, account_id: trimmedAccountId }
          : { account_id: trimmedAccountId };
        const session = await chooseAccountMutation.mutateAsync(body);
        const tokens = extractSessionTokens(session);
        if (tokens) {
          tokenStore.setTokens(tokens);
        }
        const nextAuth = await auth.refreshAuth();
        if (nextAuth.status !== 'authenticated') {
          setAuthError(
            nextAuth.errorMessage ??
              'Account selection could not establish a session. Please try again.',
          );
          return;
        }
        completePostLoginNavigation();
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
      showCookieChooser,
      completePostLoginNavigation,
      online,
      tokenStore,
    ],
  );

  const handleRetry = useCallback(() => {
    setAuthError(null);
    setPasswordError(null);
    setCallbackPending(false);
    setChooser(null);
    setCookieChooserDismissed(true);
    clearTransientLoginQueryParams(safeRedirect, safeHandoff);
    void refreshAuth();
    void providersQuery.refetch();
  }, [refreshAuth, providersQuery, safeRedirect, safeHandoff]);

  // First-party password sign-in is always available on S01, so 0 SSO providers
  // or a transient providers-list error must NEVER block or enter an empty state.
  let lifecycle: ScreenLifecycleState = 'ready';
  if (!online) {
    lifecycle = 'offline';
  } else if (callbackPending) {
    lifecycle = 'loading';
  } else if (authError) {
    lifecycle = 'error';
  }

  const effectiveError = authError ?? formatUnifiedAuthError(undefined);

  const statusTone =
    lifecycle === 'offline'
      ? 'warn'
      : lifecycle === 'error' || Boolean(passwordError)
        ? 'error'
        : lifecycle === 'loading' || passwordLoginMutation.isPending
          ? 'info'
          : chooserVisible
            ? 'info'
            : 'ok';

  const statusLabel =
    lifecycle === 'offline'
      ? 'Offline'
      : lifecycle === 'error' || Boolean(passwordError)
        ? 'Sign-in error'
        : lifecycle === 'loading'
          ? 'Completing sign-in'
          : passwordLoginMutation.isPending
            ? 'Signing in'
            : chooserVisible
              ? 'Select workspace'
              : 'Ready to sign in';

  return (
    <main
      data-testid="screen-login"
      className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center gap-6 p-6"
    >
      <div className="flex items-center justify-center">
        <img
          src="/hugo-lockup-dark.svg"
          alt="HuGo"
          data-testid="brand-lockup"
          className="h-11 w-auto"
        />
      </div>

      <Card>
        <CardHeader>
          <div className="mb-2 flex items-center gap-2">
            <img
              src="/hugo-lockup-dark.svg"
              alt="HuGo"
              data-testid="brand-lockup"
              className="h-9 w-auto"
            />
          </div>
          <div className="flex items-center justify-between gap-2">
            <CardTitle>Sign in to HuGo</CardTitle>
            <StatusPill
              data-testid="login-status-pill"
              tone={statusTone}
              label={statusLabel}
            />
          </div>
          <CardDescription>
            {safeHandoff
              ? 'Sign in to finish connecting your HuGo desktop or mobile app.'
              : 'Enter your username or email and password to continue.'}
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
            ) : showCookieChooser ? (
              <form
                data-testid="login-account-chooser"
                className="space-y-3"
                onSubmit={(e) => {
                  e.preventDefault();
                  void handlePickAccount(manualAccountId);
                }}
              >
                <p
                  className="m-0 text-sm"
                  style={{ color: 'var(--hugo-ink-secondary)' }}
                >
                  Multiple workspaces matched your sign-in. Enter the workspace account ID to continue:
                </p>
                <Input
                  data-testid="login-account-id-input"
                  aria-label="Workspace account ID"
                  placeholder="Account ID (e.g. acc_acme)"
                  value={manualAccountId}
                  onChange={(e) => setManualAccountId(e.target.value)}
                  disabled={chooseAccountMutation.isPending || !online}
                />
                <Button
                  type="submit"
                  data-testid="login-account-submit"
                  variant="primary"
                  className="w-full"
                  disabled={
                    chooseAccountMutation.isPending ||
                    !online ||
                    manualAccountId.trim() === ''
                  }
                >
                  {chooseAccountMutation.isPending ? 'Selecting workspace…' : 'Continue to workspace'}
                </Button>
              </form>
            ) : (
              <div className="space-y-4">
                <form
                  data-testid="login-password-form"
                  className="space-y-3"
                  onSubmit={(e) => void handlePasswordSubmit(e)}
                >
                  <label className="block space-y-1 text-xs">
                    <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Username or email
                    </span>
                    <Input
                      data-testid="login-identifier-input"
                      name="identifier"
                      type="text"
                      autoComplete="username"
                      placeholder="owner or owner@acme.test"
                      value={identifier}
                      onChange={(e) => {
                        setIdentifier(e.target.value);
                        if (passwordError) setPasswordError(null);
                      }}
                      disabled={!online || passwordLoginMutation.isPending}
                    />
                  </label>

                  <label className="block space-y-1 text-xs">
                    <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                      Password
                    </span>
                    <Input
                      data-testid="login-password-input"
                      name="password"
                      type="password"
                      autoComplete="current-password"
                      placeholder="Enter your password"
                      value={password}
                      onChange={(e) => {
                        setPassword(e.target.value);
                        if (passwordError) setPasswordError(null);
                      }}
                      disabled={!online || passwordLoginMutation.isPending}
                    />
                  </label>

                  {passwordError && (
                    <div
                      data-testid="login-password-error"
                      role="alert"
                      className="border px-3 py-2 text-xs"
                      style={{
                        backgroundColor: 'var(--hugo-status-error-surface)',
                        borderColor: 'var(--hugo-status-error)',
                        color: 'var(--hugo-ink-primary)',
                        borderRadius: 'var(--hugo-radius-sm)',
                      }}
                    >
                      {passwordError}
                    </div>
                  )}

                  <Button
                    type="submit"
                    data-testid="login-password-submit"
                    variant="primary"
                    className="w-full"
                    disabled={
                      !online ||
                      passwordLoginMutation.isPending ||
                      identifier.trim() === '' ||
                      password === ''
                    }
                  >
                    {passwordLoginMutation.isPending ? 'Signing in…' : 'Sign in'}
                  </Button>
                </form>

                {hasAnySsoProvider && (
                  <div data-testid="login-sso-section" className="space-y-3">
                    <div className="relative flex items-center py-1">
                      <div
                        className="flex-grow border-t"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      />
                      <span
                        className="mx-3 shrink-0 text-xs"
                        style={{ color: 'var(--hugo-ink-muted)' }}
                      >
                        Or continue with
                      </span>
                      <div
                        className="flex-grow border-t"
                        style={{ borderColor: 'var(--hugo-fill-border)' }}
                      />
                    </div>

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

                    {enterpriseProviders.length > 0 && (
                      <Button
                        data-testid="login-sso"
                        variant="outline"
                        className="w-full"
                        disabled={!online}
                        onClick={handleSsoSignIn}
                      >
                        {formatProviderButtonLabel(
                          activeEnterpriseProvider?.display_name,
                          'Sign in with SSO',
                        )}
                      </Button>
                    )}

                    {googleProvider && (
                      <Button
                        data-testid="login-google"
                        variant="outline"
                        className="w-full"
                        disabled={!online}
                        onClick={handleGoogleSignIn}
                      >
                        {formatProviderButtonLabel(
                          googleProvider.display_name,
                          'Continue with Google',
                        )}
                      </Button>
                    )}
                  </div>
                )}
              </div>
            )}
          </ScreenState>
        </CardContent>

        <CardFooter className="justify-between text-xs">
          <span style={{ color: 'var(--hugo-ink-muted)' }}>
            {hasAnySsoProvider ? 'Password & OIDC PKCE sign-in' : 'Protected password sign-in'}
          </span>
          {chooserVisible && (
            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                setChooser(null);
                setCookieChooserDismissed(true);
                setAuthError(null);
                setPasswordError(null);
                clearTransientLoginQueryParams(safeRedirect, safeHandoff);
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
