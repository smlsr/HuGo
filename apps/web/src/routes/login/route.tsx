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
  isValidEmailAddress,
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
  const [ssoMode, setSsoMode] = useState(false);
  const [passwordError, setPasswordError] = useState<string | null>(null);
  const [resetModalOpen, setResetModalOpen] = useState(false);
  const [resetEmail, setResetEmail] = useState('');
  const [resetError, setResetError] = useState<string | null>(null);
  const [resetConfirmedEmail, setResetConfirmedEmail] = useState<string | null>(null);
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

  useEffect(() => {
    if (!resetModalOpen) {
      return;
    }
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setResetModalOpen(false);
        setResetError(null);
      }
    };
    window.addEventListener('keydown', handleKeyDown);
    return () => window.removeEventListener('keydown', handleKeyDown);
  }, [resetModalOpen]);

  const openResetModal = useCallback(() => {
    const trimmed = identifier.trim();
    setResetEmail(trimmed.includes('@') ? trimmed : '');
    setResetError(null);
    setResetConfirmedEmail(null);
    setResetModalOpen(true);
  }, [identifier]);

  const closeResetModal = useCallback(() => {
    setResetModalOpen(false);
    setResetError(null);
    setResetConfirmedEmail(null);
  }, []);

  const handleResetSubmit = useCallback(
    (e: React.FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const trimmed = resetEmail.trim();
      if (!isValidEmailAddress(trimmed)) {
        setResetError('Please enter a valid email address.');
        setResetConfirmedEmail(null);
        return;
      }
      setResetError(null);
      setResetConfirmedEmail(trimmed);
    },
    [resetEmail],
  );

  const handlePasswordSubmit = useCallback(
    async (e: React.FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const trimmedIdent = identifier.trim();
      if (!online || passwordLoginMutation.isPending) {
        return;
      }
      if (ssoMode) {
        if (!isValidEmailAddress(trimmedIdent)) {
          setPasswordError('Please enter a valid email address for SSO sign-in.');
          return;
        }
        const targetProvider = activeEnterpriseProvider ?? googleProvider;
        if (!targetProvider?.start_url) {
          setPasswordError(
            providersQuery.isPending
              ? 'Loading identity providers. Please try again in a moment.'
              : 'No SSO identity provider is configured for this workspace. Uncheck SSO Login to sign in with password or contact your administrator.',
          );
          return;
        }
        setPasswordError(null);
        setAuthError(null);
        const href = buildProviderStartHref(targetProvider.start_url, undefined, trimmedIdent);
        if (!href || !isSafeNavigationUrl(href)) {
          setPasswordError('Single sign-on is misconfigured. Please contact your administrator.');
          return;
        }
        stashLoginReturnPath(returnTo);
        onExternalRedirect(href);
        return;
      }
      if (trimmedIdent === '' || password === '') {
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
      activeEnterpriseProvider,
      auth,
      completePostLoginNavigation,
      googleProvider,
      identifier,
      onExternalRedirect,
      online,
      password,
      passwordLoginMutation,
      providersQuery.isPending,
      returnTo,
      ssoMode,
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
              : ssoMode
                ? 'Enter your email address to continue with SSO.'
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
                  noValidate
                  className="space-y-3"
                  onSubmit={(e) => void handlePasswordSubmit(e)}
                >
                  <label className="block space-y-1 text-xs">
                    <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                      {ssoMode ? 'Email' : 'Username or email'}
                    </span>
                    <Input
                      data-testid="login-identifier-input"
                      name={ssoMode ? 'email' : 'identifier'}
                      type={ssoMode ? 'email' : 'text'}
                      required={ssoMode}
                      autoComplete={ssoMode ? 'email' : 'username'}
                      placeholder={
                        ssoMode ? 'name@company.com' : 'owner or owner@acme.test'
                      }
                      value={identifier}
                      onChange={(e) => {
                        setIdentifier(e.target.value);
                        if (passwordError) setPasswordError(null);
                      }}
                      disabled={!online || passwordLoginMutation.isPending}
                    />
                  </label>

                  {!ssoMode && (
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
                  )}

                  <div className="flex items-center justify-between gap-2 pt-0.5 text-xs">
                    <label className="flex cursor-pointer items-center gap-2 select-none">
                      <input
                        type="checkbox"
                        data-testid="s01-sso-checkbox"
                        checked={ssoMode}
                        onChange={(e) => {
                          const next = e.target.checked;
                          setSsoMode(next);
                          setPasswordError(null);
                          if (next) {
                            setPassword('');
                          }
                        }}
                        disabled={!online || passwordLoginMutation.isPending}
                      />
                      <span style={{ color: 'var(--hugo-ink-secondary)' }}>
                        SSO Login
                      </span>
                    </label>

                    <button
                      type="button"
                      data-testid="s01-forgot-password-link"
                      onClick={openResetModal}
                      className="hugo-focus-ring cursor-pointer border-0 bg-transparent p-0 text-xs underline underline-offset-2"
                      style={{ color: 'var(--hugo-ink-secondary)' }}
                    >
                      Forgot password?
                    </button>
                  </div>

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
                      (!ssoMode && password === '')
                    }
                  >
                    {passwordLoginMutation.isPending
                      ? 'Signing in…'
                      : ssoMode
                        ? 'Continue with SSO'
                        : 'Sign in'}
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

      {resetModalOpen && (
        <div
          className="fixed inset-0 z-40 flex items-center justify-center p-4"
          style={{ backgroundColor: 'var(--hugo-surface-overlay)' }}
          onClick={(e) => {
            if (e.target === e.currentTarget) {
              closeResetModal();
            }
          }}
        >
          <div
            role="dialog"
            aria-modal="true"
            aria-labelledby="s01-reset-modal-title"
            data-testid="s01-reset-modal"
            className="w-full max-w-md border p-6 shadow-xl"
            style={{
              backgroundColor: 'var(--hugo-surface-elevated)',
              borderColor: 'var(--hugo-fill-border-strong)',
              borderRadius: 'var(--hugo-radius-xl)',
              color: 'var(--hugo-ink-primary)',
            }}
          >
            <h2
              id="s01-reset-modal-title"
              className="m-0 mb-2"
              style={{
                fontSize: 'var(--hugo-type-heading-size)',
                lineHeight: 'var(--hugo-type-heading-line-height)',
                fontWeight: 'var(--hugo-type-heading-weight)',
              }}
            >
              Reset password
            </h2>
            <p
              className="m-0 mb-4 text-sm"
              style={{ color: 'var(--hugo-ink-secondary)' }}
            >
              Enter your email address to confirm a password reset request.
            </p>

            <form
              noValidate
              className="space-y-4"
              onSubmit={handleResetSubmit}
            >
              <label className="block space-y-1 text-xs">
                <span style={{ color: 'var(--hugo-ink-secondary)' }}>Email</span>
                <Input
                  data-testid="s01-reset-email-input"
                  name="resetEmail"
                  type="email"
                  required
                  autoComplete="email"
                  placeholder="name@company.com"
                  value={resetEmail}
                  onChange={(e) => {
                    setResetEmail(e.target.value);
                    if (resetError) setResetError(null);
                    if (resetConfirmedEmail) setResetConfirmedEmail(null);
                  }}
                />
              </label>

              {resetError && (
                <div
                  data-testid="s01-reset-error"
                  role="alert"
                  className="border px-3 py-2 text-xs"
                  style={{
                    backgroundColor: 'var(--hugo-status-error-surface)',
                    borderColor: 'var(--hugo-status-error)',
                    color: 'var(--hugo-ink-primary)',
                    borderRadius: 'var(--hugo-radius-sm)',
                  }}
                >
                  {resetError}
                </div>
              )}

              {resetConfirmedEmail && (
                <div
                  data-testid="s01-reset-confirmation"
                  role="status"
                  className="border px-3 py-2 text-xs"
                  style={{
                    backgroundColor: 'var(--hugo-status-info-surface)',
                    borderColor: 'var(--hugo-status-info)',
                    color: 'var(--hugo-ink-primary)',
                    borderRadius: 'var(--hugo-radius-sm)',
                  }}
                >
                  Password reset confirmation noted for {resetConfirmedEmail}. Self-service password reset delivery is not enabled yet — contact your workspace administrator if you need immediate access.
                </div>
              )}

              <div className="flex items-center justify-end gap-2 pt-1">
                <Button
                  type="button"
                  variant="outline"
                  data-testid="s01-reset-cancel-btn"
                  onClick={closeResetModal}
                >
                  Cancel
                </Button>
                <Button
                  type="submit"
                  variant="primary"
                  data-testid="s01-reset-submit-btn"
                >
                  Reset
                </Button>
              </div>
            </form>
          </div>
        </div>
      )}
    </main>
  );
}
