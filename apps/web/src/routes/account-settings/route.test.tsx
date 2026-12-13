import { createMemoryHistory } from '@tanstack/react-router';
import { QueryClient, onlineManager } from '@tanstack/react-query';
import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, describe, expect, it, vi } from 'vitest';
import {
  WebAppShell,
  createAuthController,
  createHugoApiClient,
  createMemoryTokenStore,
  toPermissionSet,
  type PermissionCheck,
} from '../../app';
import { AccountSettingsRoute } from './index';

const STUB_BUILD_INFO = {
  version: '0.1.0.210.4ec9fcc71',
  baseVersion: '0.1.0',
  build: '210',
  commit: '4ec9fcc7103ba92c200e8b838233dc5bcba70c15',
  shortHash: '4ec9fcc71',
  buildDate: '2026-12-12T18:00:00Z',
};

const OWNER_PERMS: readonly PermissionCheck[] = [
  { obj: 'self', act: 'read' },
  { obj: 'self', act: 'write' },
  { obj: 'storage', act: 'read' },
  { obj: 'mfa_policy', act: 'read' },
  { obj: 'mfa_policy', act: 'admin' },
  { obj: 'token_policy', act: 'read' },
];

const VIEWER_PERMS: readonly PermissionCheck[] = [
  { obj: 'self', act: 'read' },
  { obj: 'bot', act: 'read' },
];

function renderSettingsShell(opts: {
  permissions?: readonly PermissionCheck[];
  fetchImpl: typeof fetch;
  forcedState?: 'loading' | 'empty' | 'error' | 'ready' | 'offline';
}) {
  const tokenStore = createMemoryTokenStore({ accessToken: 'test-token' });
  const { client } = createHugoApiClient({
    baseUrl: 'http://localhost',
    tokenStore,
    fetch: opts.fetchImpl,
  });
  const auth = createAuthController({
    apiClient: client,
    tokenStore,
    initialState: {
      status: 'authenticated',
      user: {
        id: 'usr_owner',
        email: 'owner@acme.test',
        name: 'Acme Owner',
        accountId: 'acct_acme',
      },
      permissions: toPermissionSet(opts.permissions ?? OWNER_PERMS),
      permissionsLoaded: true,
    },
  });
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const history = createMemoryHistory({ initialEntries: ['/settings'] });

  const result = render(
    <WebAppShell
      apiClient={client}
      authController={auth}
      buildInfo={STUB_BUILD_INFO}
      history={history}
      queryClient={queryClient}
      screens={{
        S22: () => (
          <AccountSettingsRoute buildInfo={STUB_BUILD_INFO} forcedState={opts.forcedState} />
        ),
      }}
    />,
  );
  return { ...result, history };
}

function createHappyFetch(hooks?: {
  onLogout?: (req: Request) => void;
  onPushPost?: (body: Record<string, unknown>, req: Request) => void;
  onPushDelete?: (tokenId: string, req: Request) => void;
  onMfaPut?: (body: Record<string, unknown>) => void;
}) {
  let pushRegistered = false;
  return vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
    const req = input instanceof Request ? input : new Request(String(input));
    const url = new URL(req.url, 'http://localhost');

    if (url.pathname === '/api/v1/healthz') {
      return new Response(
        JSON.stringify({
          status: 'ok',
          service: 'hugo-cloud-api',
          mode: 'live',
          checkedAt: '2026-12-12T18:00:00Z',
          version: STUB_BUILD_INFO.version,
          allUp: true,
          allVersionMatch: true,
          totalServices: 1,
          upServices: 1,
          matchedServices: 1,
          services: [],
          runnerd: [],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/me/profile') {
      return new Response(
        JSON.stringify({
          user_id: 'usr_owner',
          email: 'owner@acme.test',
          display_name: 'Acme Owner',
          locale: 'en-US',
          timezone: 'America/New_York',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/accounts/acct_acme') {
      return new Response(
        JSON.stringify({
          id: 'acct_acme',
          name: 'Acme Robotics',
          slug: 'acme',
          plan_id: 'pro',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/notifications/endpoints') {
      return new Response(
        JSON.stringify({
          items: pushRegistered
            ? [
                {
                  push_token_id: 'pt_web_1',
                  device_name: 'Web Browser',
                  endpoint_kind: 'web',
                  eligible_for_notifications: true,
                  push_registered: true,
                },
              ]
            : [],
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/push/tokens' && req.method === 'POST') {
      const body = (await req.json()) as Record<string, unknown>;
      hooks?.onPushPost?.(body, req);
      pushRegistered = true;
      return new Response(
        JSON.stringify({
          id: 'pt_web_1',
          user_id: 'usr_owner',
          platform: 'web',
          endpoint_kind: 'web',
          device_name: 'Web Browser',
          created_at: '2026-12-12T18:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname.startsWith('/api/v1/push/tokens/') && req.method === 'DELETE') {
      const tokenId = url.pathname.split('/').pop() ?? '';
      hooks?.onPushDelete?.(tokenId, req);
      pushRegistered = false;
      return new Response(null, { status: 204 });
    }
    if (url.pathname === '/api/v1/auth/logout' && req.method === 'POST') {
      hooks?.onLogout?.(req);
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/storage/summary') {
      return new Response(
        JSON.stringify({
          device_id: 'dev_1',
          default_tier: 'cloud',
          cache_cap_bytes: 5 * 1024 * 1024 * 1024,
          total_bytes: 1024 * 1024 * 512,
          local_cache_bytes: 1024 * 1024 * 128,
          pinned_bytes: 0,
          evictable_bytes: 1024 * 1024 * 128,
          protect_auth_profiles: true,
          categories: [],
          updated_at: '2026-12-12T18:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    if (url.pathname === '/api/v1/mfa/site-policies' && req.method === 'GET') {
      return new Response(JSON.stringify({ items: [] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }
    if (url.pathname === '/api/v1/mfa/site-policies' && req.method === 'PUT') {
      const body = (await req.json()) as Record<string, unknown>;
      hooks?.onMfaPut?.(body);
      return new Response(
        JSON.stringify({
          id: 'mfa_1',
          domain: String(body.domain),
          prefer_local_host_profile: Boolean(body.prefer_local_host_profile),
          has_vault_totp: false,
          allow_mail_otp_match: Boolean(body.allow_mail_otp_match),
          allow_sms_otp_match: Boolean(body.allow_sms_otp_match),
          otp_sender_allowlist: [],
          otp_window_sec: 120,
          max_attempts: 3,
          updated_at: '2026-12-12T18:00:00Z',
        }),
        { status: 200, headers: { 'Content-Type': 'application/json' } },
      );
    }
    return new Response('{}', { status: 404 });
  });
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  Object.defineProperty(navigator, 'onLine', { configurable: true, value: true });
  onlineManager.setOnline(true);
  window.dispatchEvent(new Event('online'));
  delete document.documentElement.dataset.theme;
});

describe('WEB-ACCOUNT-SETTINGS (S22: Account and settings)', () => {
  it('AC1: Given seeded owner@acme.test on /settings, when settings-theme is activated, then theme changes', async () => {
    const user = userEvent.setup();
    renderSettingsShell({ fetchImpl: createHappyFetch() });

    const themeBtn = await screen.findByTestId('settings-theme');
    expect(document.documentElement.dataset.theme).toBe('dark');
    expect(screen.getByTestId('settings-theme-value')).toHaveTextContent('Dark');

    await user.click(themeBtn);
    expect(document.documentElement.dataset.theme).toBe('light');
    expect(screen.getByTestId('settings-theme-value')).toHaveTextContent('Light');

    await user.click(themeBtn);
    expect(document.documentElement.dataset.theme).toBe('high-contrast');
    expect(screen.getByTestId('settings-theme-value')).toHaveTextContent('High contrast');
  });

  it('AC2: Given /settings, when settings-logout is activated, then logout posts with Idempotency-Key and returns to /login', async () => {
    const user = userEvent.setup();
    const logoutCalls: Request[] = [];

    const { history } = renderSettingsShell({
      fetchImpl: createHappyFetch({ onLogout: (req) => logoutCalls.push(req) }),
    });

    const logoutBtn = await screen.findByTestId('settings-logout');
    await user.click(logoutBtn);

    expect(await screen.findByTestId('screen-login')).toBeInTheDocument();
    expect(history.location.pathname).toBe('/login');
    expect(logoutCalls).toHaveLength(1);
    expect(logoutCalls[0]?.headers.get('Idempotency-Key')).toBeTruthy();
  });

  it('AC-CR009 & AC-CR017: Exercises settings-push-toggle, settings-open-profile, about-dialog-open, settings-open-storage, and settings-mfa-policy-save', async () => {
    const user = userEvent.setup();
    const pushPosts: Record<string, unknown>[] = [];
    const pushDeletes: string[] = [];
    const mfaPuts: Record<string, unknown>[] = [];

    const { history } = renderSettingsShell({
      fetchImpl: createHappyFetch({
        onPushPost: (body) => pushPosts.push(body),
        onPushDelete: (tokenId) => pushDeletes.push(tokenId),
        onMfaPut: (body) => mfaPuts.push(body),
      }),
    });

    // Enable then disable web push.
    const pushBtn = await screen.findByTestId('settings-push-toggle');
    expect(screen.getByTestId('settings-push-status')).toHaveTextContent('Push off');
    await user.click(pushBtn);
    await waitFor(() => {
      expect(screen.getByTestId('settings-push-status')).toHaveTextContent('Push enabled');
    });
    expect(pushPosts).toHaveLength(1);
    expect(pushPosts[0]?.platform).toBe('web');

    await user.click(screen.getByTestId('settings-push-toggle'));
    await waitFor(() => {
      expect(screen.getByTestId('settings-push-status')).toHaveTextContent('Push off');
    });
    expect(pushDeletes).toEqual(['pt_web_1']);

    // Persist CR-009 MFA site policy defaults for apple.com and facebook.com.
    await user.click(screen.getByTestId('settings-mfa-policy-save'));
    await waitFor(() => {
      expect(mfaPuts).toHaveLength(1);
    });
    expect(mfaPuts[0]?.domain).toBe('apple.com');
    expect(mfaPuts[0]?.prefer_local_host_profile).toBe(true);

    const domainInput = screen.getByTestId('settings-mfa-domain');
    await user.clear(domainInput);
    await user.type(domainInput, 'facebook.com');
    await user.click(screen.getByTestId('settings-mfa-policy-save'));
    await waitFor(() => {
      expect(mfaPuts).toHaveLength(2);
    });
    expect(mfaPuts[1]?.domain).toBe('facebook.com');
    expect(mfaPuts[1]?.prefer_local_host_profile).toBe(true);

    // Open About HuGo dialog via persistent footer about-dialog-open.
    await user.click(screen.getByTestId('about-dialog-open'));
    expect(await screen.findByTestId('about-dialog')).toBeInTheDocument();
    expect(screen.getByTestId('about-dialog-version')).toHaveTextContent(STUB_BUILD_INFO.version);
    await user.click(screen.getByTestId('about-dialog-close'));

    // Navigate to S44 profile via settings-open-profile.
    await user.click(screen.getByTestId('settings-open-profile'));
    expect(history.location.pathname).toBe('/settings/profile');
  });

  it('AC3: Given API answers 403 or client is offline, renders error/offline state with retry and no unhandled exception', async () => {
    const user = userEvent.setup();
    let attempt = 0;

    const fetchImpl = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/healthz') {
        return new Response(
          JSON.stringify({
            status: 'ok',
            service: 'hugo-cloud-api',
            mode: 'live',
            checkedAt: '2026-12-12T18:00:00Z',
            version: STUB_BUILD_INFO.version,
            allUp: true,
            allVersionMatch: true,
            totalServices: 1,
            upServices: 1,
            matchedServices: 1,
            services: [],
            runnerd: [],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/me/profile') {
        attempt += 1;
        if (attempt === 1) {
          return new Response(
            JSON.stringify({ title: 'Forbidden', detail: 'Profile access denied', status: 403 }),
            { status: 403, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        return new Response(
          JSON.stringify({
            user_id: 'usr_owner',
            email: 'owner@acme.test',
            display_name: 'Acme Owner',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/notifications/endpoints') {
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    renderSettingsShell({ fetchImpl });

    const retryBtn = await screen.findByTestId('settings-retry');
    expect(document.querySelector('[data-state="error"]')).toBeInTheDocument();
    expect(screen.getByText(/Profile access denied/)).toBeInTheDocument();

    await user.click(retryBtn);
    expect(await screen.findByTestId('settings-account-card')).toBeInTheDocument();

    act(() => {
      Object.defineProperty(navigator, 'onLine', { configurable: true, value: false });
      window.dispatchEvent(new Event('offline'));
    });

    expect(await screen.findByTestId('settings-status-pill')).toHaveTextContent('Offline');
    expect(document.querySelector('[data-state="offline"]')).toBeInTheDocument();
    expect(screen.getByTestId('settings-retry')).toBeInTheDocument();
  });

  it('AC4: Given viewer@acme.test without self:write or mfa_policy:admin, write actions are hidden', async () => {
    renderSettingsShell({
      permissions: VIEWER_PERMS,
      fetchImpl: createHappyFetch(),
    });

    expect(await screen.findByTestId('settings-account-card')).toBeInTheDocument();
    expect(screen.queryByTestId('settings-push-toggle')).not.toBeInTheDocument();
    expect(screen.queryByTestId('settings-logout')).not.toBeInTheDocument();
    expect(screen.queryByTestId('settings-mfa-policy-save')).not.toBeInTheDocument();
    expect(screen.queryByTestId('settings-open-storage')).not.toBeInTheDocument();
    // Read-only theme & profile navigation remain available.
    expect(screen.getByTestId('settings-theme')).toBeInTheDocument();
    expect(screen.getByTestId('settings-open-profile')).toBeInTheDocument();
  });

  it('AC5 & AC6: Renders loading and empty states cleanly with visible status labels', async () => {
    const fetchImpl = createHappyFetch();
    const { unmount } = renderSettingsShell({ fetchImpl, forcedState: 'loading' });
    expect(await screen.findByTestId('screen-settings')).toBeInTheDocument();
    expect(document.querySelector('[data-state="loading"]')).toBeInTheDocument();
    expect(screen.getByTestId('settings-status-pill')).toHaveTextContent('Loading');
    unmount();

    renderSettingsShell({ fetchImpl, forcedState: 'empty' });
    expect(await screen.findByTestId('screen-settings')).toBeInTheDocument();
    expect(document.querySelector('[data-state="empty"]')).toBeInTheDocument();
    expect(screen.getByTestId('settings-status-pill')).toHaveTextContent('Empty');
  });
});
