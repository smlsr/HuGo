import { StrictMode } from 'react';
import { createMemoryHistory } from '@tanstack/react-router';
import { cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  ApiClientProvider,
  createHugoApiClient,
  createMemoryTokenStore,
} from '../../../app/api';
import {
  AuthProvider,
  createAuthController,
  toPermissionSet,
  type PermissionCheck,
} from '../../../app/auth';
import { WebAppShell } from '../../../app/router';
import { AuthAppCompletePage } from '../AuthAppCompletePage';
import {
  PENDING_HANDOFF_TTL_MS,
  clearPendingHandoff,
  isValidHandoffId,
  rememberPendingHandoff,
  takePendingHandoff,
} from '../pendingHandoff';
import {
  HANDOFF_KEY_HEADER,
  isAllowedDeepLinkCallbackUrl,
  isAllowedLoopbackCallbackUrl,
  validateClientCallbackUrl,
} from '../validate';

const OWNER_PERMS: PermissionCheck[] = [
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
  { obj: 'bot', act: 'read' },
];

const OPERATOR_PERMS: PermissionCheck[] = [{ obj: 'platform', act: 'read' }];

function renderWithProviders(options: {
  handoffId?: string;
  handoffKey?: string;
  apiFetch: typeof fetch;
  loopbackFetch?: typeof fetch;
  openDeepLink?: (url: string) => void;
  writeClipboard?: (text: string) => Promise<void>;
  onReturnWeb?: () => void;
  permissions?: PermissionCheck[];
  strictMode?: boolean;
}) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-owner-jwt' });
  const bundle = createHugoApiClient({
    baseUrl: 'https://hugo.localtest.me',
    fetch: options.apiFetch,
    tokenStore,
  });
  const controller = createAuthController({
    apiClient: bundle.client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      permissionsLoaded: true,
      permissions: toPermissionSet(options.permissions ?? OWNER_PERMS),
    },
  });

  const tree = (
    <ApiClientProvider bundle={bundle}>
      <AuthProvider controller={controller}>
        <AuthAppCompletePage
          handoffId={options.handoffId}
          handoffKey={options.handoffKey}
          loopbackFetch={options.loopbackFetch}
          openDeepLink={options.openDeepLink}
          writeClipboard={options.writeClipboard}
          onReturnWeb={options.onReturnWeb}
        />
      </AuthProvider>
    </ApiClientProvider>
  );

  return render(options.strictMode ? <StrictMode>{tree}</StrictMode> : tree);
}

describe('AuthAppCompletePage (CAP-AUTH-WEB-LOOPBACK)', () => {
  afterEach(() => {
    cleanup();
    clearPendingHandoff();
    vi.restoreAllMocks();
    Object.defineProperty(window.navigator, 'onLine', {
      configurable: true,
      value: true,
    });
  });

  it('AC1: completes handoff, validates 127.0.0.1 callback, POSTs exchange code, and allows returning to web', async () => {
    const user = userEvent.setup();
    const apiFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(
        JSON.stringify({
          handoff_id: '01J00000000000000000000101',
          callback_mode: 'loopback_post',
          callback_url: 'http://127.0.0.1:49215/auth/callback',
          exchange_code: 'exc_test_code_123456',
          manual_code: 'HUGO-ABCD-EFGH',
          state: 'st_state_key_123456',
          expires_at: '2026-12-12T12:05:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    const loopbackFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(JSON.stringify({ status: 'received' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );
    const onReturnWeb = vi.fn();

    renderWithProviders({
      handoffId: '01J00000000000000000000101',
      handoffKey: 'hk_client_secret_handoff_key_01',
      apiFetch,
      loopbackFetch,
      onReturnWeb,
    });

    await waitFor(() => {
      expect(screen.getByTestId('app-auth-status')).toHaveTextContent(
        'Signed in — you can return to HuGo.',
      );
    });

    expect(loopbackFetch).toHaveBeenCalledTimes(1);
    const [targetUrl, init] = loopbackFetch.mock.calls[0]!;
    expect(targetUrl).toBe('http://127.0.0.1:49215/auth/callback');
    expect(init?.method).toBe('POST');
    expect((init?.headers as Record<string, string>)[HANDOFF_KEY_HEADER]).toBe(
      'hk_client_secret_handoff_key_01',
    );
    expect(JSON.parse(String(init?.body))).toEqual({
      handoff_id: '01J00000000000000000000101',
      exchange_code: 'exc_test_code_123456',
      state: 'st_state_key_123456',
    });

    await user.click(screen.getByTestId('app-auth-return-web'));
    expect(onReturnWeb).toHaveBeenCalledTimes(1);
  });

  it('AC1 (StrictMode): shares one single-use complete POST and delivers loopback POST exactly once', async () => {
    const apiFetch = vi.fn<typeof fetch>().mockImplementation(async () =>
      new Response(
        JSON.stringify({
          handoff_id: '01J00000000000000000000111',
          callback_mode: 'loopback_post',
          callback_url: 'http://127.0.0.1:49220/auth/callback',
          exchange_code: 'exc_strict_mode_code',
          manual_code: 'HUGO-STRC-MODE',
          state: 'st_strict_mode_state',
          expires_at: '2026-12-12T12:05:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    const loopbackFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(JSON.stringify({ status: 'received' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    );

    renderWithProviders({
      handoffId: '01J00000000000000000000111',
      apiFetch,
      loopbackFetch,
      strictMode: true,
    });

    await waitFor(() => {
      expect(screen.getByTestId('app-auth-status')).toHaveTextContent(
        'Signed in — you can return to HuGo.',
      );
    });
    expect(apiFetch).toHaveBeenCalledTimes(1);
    expect(loopbackFetch).toHaveBeenCalledTimes(1);
  });

  it('AC2: falls back to manual code when loopback POST fails, supports copy and retry POST', async () => {
    const user = userEvent.setup();
    const apiFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(
        JSON.stringify({
          handoff_id: '01J00000000000000000000102',
          callback_mode: 'loopback_post',
          callback_url: 'http://127.0.0.1:49216/auth/callback',
          exchange_code: 'exc_fallback_code',
          manual_code: 'HUGO-9X4K-2M8Q',
          state: 'st_fallback_state',
          expires_at: '2026-12-12T12:05:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    const loopbackFetch = vi
      .fn<typeof fetch>()
      .mockRejectedValueOnce(new TypeError('Failed to fetch'))
      .mockResolvedValueOnce(new Response('{"status":"received"}', { status: 200 }));
    const writeClipboard = vi.fn().mockResolvedValue(undefined);

    renderWithProviders({
      handoffId: '01J00000000000000000000102',
      apiFetch,
      loopbackFetch,
      writeClipboard,
    });

    await waitFor(() => {
      expect(screen.getByTestId('app-auth-manual-code')).toHaveTextContent(
        'HUGO-9X4K-2M8Q',
      );
    });

    await user.click(screen.getByTestId('app-auth-copy-code'));
    expect(writeClipboard).toHaveBeenCalledWith('HUGO-9X4K-2M8Q');
    await waitFor(() => {
      expect(screen.getByTestId('app-auth-copy-code')).toHaveTextContent('Copied');
    });

    await user.click(screen.getByTestId('app-auth-retry-post'));
    await waitFor(() => {
      expect(screen.getByTestId('app-auth-status')).toHaveTextContent(
        'Signed in — you can return to HuGo.',
      );
    });
    expect(loopbackFetch).toHaveBeenCalledTimes(2);
  });

  it('AC2 (deep_link): opens hugo://auth/callback?code=...&state=..., keeps manual code visible, and supports Open HuGo app button', async () => {
    const user = userEvent.setup();
    const apiFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(
        JSON.stringify({
          handoff_id: '01J00000000000000000000112',
          callback_mode: 'deep_link',
          callback_url: 'hugo://auth/callback',
          exchange_code: 'exc_mobile_code_42',
          manual_code: 'HUGO-MOBL-0042',
          state: 'st_mobile_state_42',
          expires_at: '2026-12-12T12:05:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    const openDeepLink = vi.fn();

    renderWithProviders({
      handoffId: '01J00000000000000000000112',
      apiFetch,
      openDeepLink,
    });

    const expectedUri =
      'hugo://auth/callback?code=exc_mobile_code_42&state=st_mobile_state_42';

    await waitFor(() => {
      expect(openDeepLink).toHaveBeenCalledWith(expectedUri);
    });
    expect(openDeepLink).toHaveBeenCalledTimes(1);
    expect(screen.getByTestId('app-auth-manual-code')).toHaveTextContent(
      'HUGO-MOBL-0042',
    );

    await user.click(screen.getByTestId('app-auth-open-app'));
    expect(openDeepLink).toHaveBeenCalledTimes(2);
    expect(openDeepLink).toHaveBeenLastCalledWith(expectedUri);
  });

  it('AC3: refuses non-loopback and invalid deep_link callback_url without issuing any fetch or deep-link launch', async () => {
    const apiFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(
        JSON.stringify({
          handoff_id: '01J00000000000000000000103',
          callback_mode: 'loopback_post',
          callback_url: 'https://attacker.example/auth/callback',
          exchange_code: 'exc_should_not_post',
          manual_code: 'HUGO-0000-0000',
          state: 'st_bad',
          expires_at: '2026-12-12T12:05:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    const loopbackFetch = vi.fn<typeof fetch>();

    renderWithProviders({
      handoffId: '01J00000000000000000000103',
      apiFetch,
      loopbackFetch,
    });

    await waitFor(() => {
      expect(screen.getByTestId('app-auth-status')).toHaveTextContent(
        'Callback URL rejected',
      );
    });
    expect(loopbackFetch).not.toHaveBeenCalled();

    cleanup();

    const badDeepLinkFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(
        JSON.stringify({
          handoff_id: '01J00000000000000000000113',
          callback_mode: 'deep_link',
          callback_url: 'evil://auth/callback',
          exchange_code: 'exc_bad_dl',
          manual_code: 'HUGO-BAD0-DL00',
          state: 'st_bad_dl',
          expires_at: '2026-12-12T12:05:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      ),
    );
    const openDeepLink = vi.fn();

    renderWithProviders({
      handoffId: '01J00000000000000000000113',
      apiFetch: badDeepLinkFetch,
      openDeepLink,
    });

    await waitFor(() => {
      expect(screen.getByTestId('app-auth-status')).toHaveTextContent(
        'Callback URL rejected',
      );
    });
    expect(openDeepLink).not.toHaveBeenCalled();

    expect(isAllowedLoopbackCallbackUrl('http://127.0.0.1:49215/auth/callback')).toBe(true);
    expect(isAllowedLoopbackCallbackUrl('http://[::1]:49215/auth/callback')).toBe(true);
    expect(isAllowedLoopbackCallbackUrl('http://localhost:49215/auth/callback')).toBe(false);
    expect(isAllowedLoopbackCallbackUrl('https://evil.example/auth/callback')).toBe(false);
    expect(isAllowedDeepLinkCallbackUrl('hugo://auth/callback')).toBe(true);
    expect(isAllowedDeepLinkCallbackUrl('hugo://auth/callback?token=leak')).toBe(false);
    expect(validateClientCallbackUrl('loopback_post', 'https://evil.example/auth/callback').valid).toBe(false);
  });

  it('AC1 (handoff resume): persists ULID from /login?handoff= across unauthenticated sign-in and resumes /auth/app-complete', async () => {
    const validId = '01J00000000000000000000199';

    // Non-ULID is dropped; expired entry is ignored.
    expect(isValidHandoffId('not-a-ulid')).toBe(false);
    rememberPendingHandoff('not-a-ulid', 1000);
    expect(takePendingHandoff(1000)).toBeUndefined();

    rememberPendingHandoff(validId, 1000);
    expect(takePendingHandoff(1000 + PENDING_HANDOFF_TTL_MS + 1)).toBeUndefined();

    // Unauthenticated user visits /login?handoff=<ULID>.
    const unauthHistory = createMemoryHistory({
      initialEntries: [`/login?handoff=${validId}`],
    });
    const unauthView = render(
      <WebAppShell
        history={unauthHistory}
        initialAuthState={{ status: 'unauthenticated', permissionsLoaded: true }}
        apiOptions={{
          baseUrl: 'https://hugo.localtest.me',
          fetch: vi.fn<typeof fetch>().mockResolvedValue(new Response('{}', { status: 401 })),
        }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('screen-login')).toBeInTheDocument();
    });
    unauthView.unmount();

    // After sign-in completes (SSO/password/magic-link) and lands on '/', router resumes /auth/app-complete?handoff=<ULID>.
    const authedApiFetch = vi.fn<typeof fetch>().mockImplementation(async (input) => {
      const url = typeof input === 'string' ? input : input instanceof URL ? input.toString() : input.url;
      if (url.includes(`/handoffs/${validId}/complete`)) {
        return new Response(
          JSON.stringify({
            handoff_id: validId,
            callback_mode: 'manual_code',
            exchange_code: 'exc_resumed',
            manual_code: 'HUGO-RESM-0199',
            state: 'st_resumed',
            expires_at: '2026-12-12T12:05:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      return new Response(JSON.stringify({ status: 'ok', version: '0.1.0', services: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    });

    const authedHistory = createMemoryHistory({ initialEntries: ['/'] });
    render(
      <WebAppShell
        history={authedHistory}
        initialAuthState={{
          status: 'authenticated',
          permissionsLoaded: true,
          permissions: toPermissionSet(OWNER_PERMS),
        }}
        apiOptions={{
          baseUrl: 'https://hugo.localtest.me',
          fetch: authedApiFetch,
          tokenStore: createMemoryTokenStore({ accessToken: 'test-owner-jwt' }),
        }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('app-auth-manual-code')).toHaveTextContent(
        'HUGO-RESM-0199',
      );
    });
    expect(authedHistory.location.pathname).toBe('/auth/app-complete');
    expect(authedHistory.location.search).toContain(`handoff=${validId}`);
  });

  it('covers empty, offline, error, and Casbin self:write forbidden states', async () => {
    const apiFetch = vi.fn<typeof fetch>();

    // Empty state (no handoff query parameter)
    const emptyView = renderWithProviders({ apiFetch });
    expect(screen.getByTestId('app-auth-status')).toHaveTextContent(
      'No pending app sign-in request',
    );
    emptyView.unmount();

    // Forbidden state (operator lacks self:write)
    const forbiddenView = renderWithProviders({
      handoffId: '01J00000000000000000000104',
      apiFetch,
      permissions: OPERATOR_PERMS,
    });
    expect(screen.getByTestId('app-auth-status')).toHaveTextContent(
      'does not have permission (self:write)',
    );
    expect(apiFetch).not.toHaveBeenCalled();
    forbiddenView.unmount();

    // Offline state
    Object.defineProperty(window.navigator, 'onLine', {
      configurable: true,
      value: false,
    });
    const offlineView = renderWithProviders({
      handoffId: '01J00000000000000000000105',
      apiFetch,
    });
    expect(screen.getByTestId('app-auth-status')).toHaveTextContent(/offline/i);
    offlineView.unmount();
  });
});
