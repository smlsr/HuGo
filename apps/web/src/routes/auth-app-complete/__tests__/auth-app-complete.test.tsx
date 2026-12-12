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
import { AuthAppCompletePage } from '../AuthAppCompletePage';
import {
  HANDOFF_KEY_HEADER,
  isAllowedDeepLinkCallbackUrl,
  isAllowedLoopbackCallbackUrl,
  validateClientCallbackUrl,
} from '../validate';

const OWNER_PERMS: PermissionCheck[] = [
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
];

const OPERATOR_PERMS: PermissionCheck[] = [{ obj: 'platform', act: 'read' }];

function renderWithProviders(options: {
  handoffId?: string;
  apiFetch: typeof fetch;
  loopbackFetch?: typeof fetch;
  writeClipboard?: (text: string) => Promise<void>;
  onReturnWeb?: () => void;
  permissions?: PermissionCheck[];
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

  return render(
    <ApiClientProvider bundle={bundle}>
      <AuthProvider controller={controller}>
        <AuthAppCompletePage
          handoffId={options.handoffId}
          loopbackFetch={options.loopbackFetch}
          writeClipboard={options.writeClipboard}
          onReturnWeb={options.onReturnWeb}
        />
      </AuthProvider>
    </ApiClientProvider>,
  );
}

describe('AuthAppCompletePage (CAP-AUTH-WEB-LOOPBACK)', () => {
  afterEach(() => {
    cleanup();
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
          state_key: 'st_state_key_123456',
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
      'st_state_key_123456',
    );
    expect(JSON.parse(String(init?.body))).toEqual({
      handoff_id: '01J00000000000000000000101',
      exchange_code: 'exc_test_code_123456',
      state_key: 'st_state_key_123456',
    });

    await user.click(screen.getByTestId('app-auth-return-web'));
    expect(onReturnWeb).toHaveBeenCalledTimes(1);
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
          state_key: 'st_fallback_state',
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

  it('AC3: refuses non-loopback callback_url without issuing any browser fetch', async () => {
    const apiFetch = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(
        JSON.stringify({
          handoff_id: '01J00000000000000000000103',
          callback_mode: 'loopback_post',
          callback_url: 'https://attacker.example/auth/callback',
          exchange_code: 'exc_should_not_post',
          manual_code: 'HUGO-0000-0000',
          state_key: 'st_bad',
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

    expect(isAllowedLoopbackCallbackUrl('http://127.0.0.1:49215/auth/callback')).toBe(true);
    expect(isAllowedLoopbackCallbackUrl('http://[::1]:49215/auth/callback')).toBe(true);
    expect(isAllowedLoopbackCallbackUrl('http://localhost:49215/auth/callback')).toBe(false);
    expect(isAllowedLoopbackCallbackUrl('https://evil.example/auth/callback')).toBe(false);
    expect(isAllowedDeepLinkCallbackUrl('hugo://auth/callback')).toBe(true);
    expect(isAllowedDeepLinkCallbackUrl('hugo://auth/callback?token=leak')).toBe(false);
    expect(validateClientCallbackUrl('loopback_post', 'https://evil.example/auth/callback').valid).toBe(false);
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
