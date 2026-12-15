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
  { obj: 'account', act: 'read' },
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
  window.localStorage.removeItem('hugo.web_push.token_id');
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

  it('AC-R1-7-11: Preserves server MFA fields, gates account fetch on account:read, opens /storage, isolates browser web push token, and syncs TopBar theme', async () => {
    const user = userEvent.setup();
    const mfaPuts: Record<string, unknown>[] = [];
    const pushDeletes: string[] = [];
    const seenPaths: string[] = [];
    let hasThisBrowserToken = false;
    let mfaApplePolicy: Record<string, unknown> = {
      id: 'mfa_existing_apple',
      domain: 'apple.com',
      prefer_local_host_profile: true,
      has_vault_totp: true,
      vault_totp_secret_id: 'vsec_totp_apple',
      allow_mail_otp_match: true,
      allow_sms_otp_match: false,
      otp_sender_allowlist: ['noreply@apple.com'],
      otp_window_sec: 180,
      max_attempts: 5,
      updated_at: '2026-12-12T18:00:00Z',
    };

    const multiFetch = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      seenPaths.push(`${req.method} ${url.pathname}`);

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
          JSON.stringify({ id: 'acct_acme', name: 'Acme Robotics', slug: 'acme', plan_id: 'pro' }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/notifications/endpoints') {
        const items = [
          {
            push_token_id: 'pt_web_other_browser',
            device_name: 'Other Laptop',
            endpoint_kind: 'web',
            eligible_for_notifications: true,
            push_registered: true,
          },
          ...(hasThisBrowserToken
            ? [
                {
                  push_token_id: 'pt_web_this_browser',
                  device_name: 'Web Browser',
                  endpoint_kind: 'web',
                  eligible_for_notifications: true,
                  push_registered: true,
                },
              ]
            : []),
        ];
        return new Response(JSON.stringify({ items }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      if (url.pathname === '/api/v1/push/tokens' && req.method === 'POST') {
        hasThisBrowserToken = true;
        return new Response(
          JSON.stringify({
            id: 'pt_web_this_browser',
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
        pushDeletes.push(tokenId);
        if (tokenId === 'pt_web_this_browser') hasThisBrowserToken = false;
        return new Response(null, { status: 204 });
      }
      if (url.pathname === '/api/v1/storage/summary') {
        return new Response(
          JSON.stringify({
            device_id: 'dev_1',
            default_tier: 'cloud',
            cache_cap_bytes: 1024 * 1024 * 1024,
            total_bytes: 1024 * 1024 * 100,
            local_cache_bytes: 1024 * 1024 * 20,
            pinned_bytes: 0,
            evictable_bytes: 1024 * 1024 * 20,
            protect_auth_profiles: true,
            categories: [],
            updated_at: '2026-12-12T18:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/mfa/site-policies' && req.method === 'GET') {
        return new Response(
          JSON.stringify({
            items: [
              // Per-bot override on the same domain must NOT be hydrated into account-level defaults.
              {
                id: 'mfa_bot_override_apple',
                bot_id: 'bot_atlas',
                domain: 'apple.com',
                prefer_local_host_profile: false,
                has_vault_totp: false,
                allow_mail_otp_match: false,
                allow_sms_otp_match: true,
                otp_sender_allowlist: ['bot@apple.com'],
                otp_window_sec: 60,
                max_attempts: 2,
                updated_at: '2026-12-12T17:00:00Z',
              },
              mfaApplePolicy,
            ],
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url.pathname === '/api/v1/mfa/site-policies' && req.method === 'PUT') {
        const body = (await req.json()) as Record<string, unknown>;
        mfaPuts.push(body);
        const saved = {
          id: typeof body.id === 'string' ? body.id : 'mfa_new_policy',
          ...body,
          has_vault_totp: Boolean(body.vault_totp_secret_id),
          updated_at: '2026-12-12T18:05:00Z',
        };
        if (body.domain === 'apple.com') {
          mfaApplePolicy = saved;
        }
        return new Response(JSON.stringify(saved), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return new Response('{}', { status: 404 });
    });

    // 1. Viewer without account:read must NEVER call GET /api/v1/accounts/acct_acme (#8).
    const { unmount: unmountViewer } = renderSettingsShell({
      permissions: VIEWER_PERMS,
      fetchImpl: multiFetch,
    });
    expect(await screen.findByTestId('settings-account-card')).toBeInTheDocument();
    expect(seenPaths).not.toContain('GET /api/v1/accounts/acct_acme');
    unmountViewer();

    // 2. Owner verifies #7 (MFA merge), #10 (multi-browser push isolation), #11 (TopBar theme sync), #9 (/storage route).
    window.localStorage.setItem('hugo.web_push.token_id', 'pt_web_stale_revoked');
    const { history } = renderSettingsShell({ fetchImpl: multiFetch });

    // #10: Stale revoked local token ID is cleared without adopting pt_web_other_browser.
    expect(await screen.findByTestId('settings-push-status')).toHaveTextContent('Push off');
    await waitFor(() => {
      expect(window.localStorage.getItem('hugo.web_push.token_id')).toBeNull();
    });

    // Enable -> registers pt_web_this_browser; disable -> deletes ONLY pt_web_this_browser and stays Push off!
    await user.click(screen.getByTestId('settings-push-toggle'));
    await waitFor(() => {
      expect(screen.getByTestId('settings-push-status')).toHaveTextContent('Push enabled');
    });
    expect(window.localStorage.getItem('hugo.web_push.token_id')).toBe('pt_web_this_browser');

    await user.click(screen.getByTestId('settings-push-toggle'));
    await waitFor(() => {
      expect(screen.getByTestId('settings-push-status')).toHaveTextContent('Push off');
    });
    expect(pushDeletes).toEqual(['pt_web_this_browser']);

    // #7: MFA policy hydrated strictly from tenant-level row (!bot_id), preserves allowed schema fields ONLY
    // (no has_vault_totp / updated_at due to additionalProperties: false), and clears id when domain changes.
    const mailSwitch = screen.getByTestId('settings-mfa-mail-otp');
    await waitFor(() => expect(mailSwitch).toHaveAttribute('aria-checked', 'true'));
    await user.click(screen.getByTestId('settings-mfa-sms-otp'));
    await user.click(screen.getByTestId('settings-mfa-policy-save'));
    await waitFor(() => expect(mfaPuts).toHaveLength(1));
    expect(mfaPuts[0]).toEqual({
      id: 'mfa_existing_apple',
      domain: 'apple.com',
      prefer_local_host_profile: true,
      vault_totp_secret_id: 'vsec_totp_apple',
      allow_mail_otp_match: true,
      allow_sms_otp_match: true,
      otp_sender_allowlist: ['noreply@apple.com'],
      otp_window_sec: 180,
      max_attempts: 5,
    });
    expect(mfaPuts[0]).not.toHaveProperty('has_vault_totp');
    expect(mfaPuts[0]).not.toHaveProperty('updated_at');
    expect(mfaPuts[0]).not.toHaveProperty('bot_id');

    // Editing domain to a new host clears selectedMfaPolicyId and omits id so apple.com is not overwritten.
    const domainInput = screen.getByTestId('settings-mfa-domain');
    await user.clear(domainInput);
    await user.type(domainInput, 'github.com.');
    await user.click(screen.getByTestId('settings-mfa-policy-save'));
    await waitFor(() => expect(mfaPuts).toHaveLength(2));
    expect(mfaPuts[1]).toEqual({
      domain: 'github.com',
      prefer_local_host_profile: true,
      allow_mail_otp_match: true,
      allow_sms_otp_match: true,
    });
    expect(mfaPuts[1]).not.toHaveProperty('id');

    // Editing to an unconfigured domain resets lastHydratedPolicyKey so returning to apple.com re-hydrates server switches.
    await user.click(screen.getByTestId('settings-mfa-mail-otp'));
    expect(screen.getByTestId('settings-mfa-mail-otp')).toHaveAttribute('aria-checked', 'false');
    await user.clear(domainInput);
    await user.type(domainInput, 'apple.com');
    await waitFor(() => {
      expect(screen.getByTestId('settings-mfa-mail-otp')).toHaveAttribute('aria-checked', 'true');
    });

    // #11: TopBar shell-theme-toggle stays in lockstep with settings-theme-value.
    await user.click(screen.getByTestId('shell-theme-toggle'));
    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe('light');
      expect(screen.getByTestId('settings-theme-value')).toHaveTextContent('Light');
    });
    await user.click(screen.getByTestId('settings-theme'));
    await waitFor(() => {
      expect(document.documentElement.dataset.theme).toBe('high-contrast');
      expect(screen.getByTestId('shell-theme-toggle')).toHaveTextContent('High contrast');
    });

    // #9: settings-open-storage is cleanly disabled until S36 /storage lands in W17-WEB-08 (no dead 404 link).
    const storageBtn = screen.getByTestId('settings-open-storage');
    expect(storageBtn).toBeDisabled();
    expect(storageBtn).toHaveTextContent('Manage storage (coming soon)');
    expect(history.location.pathname).toBe('/settings');
  });

  it('AC-501: Given listNotificationEndpoints returns HTTP 501, /settings stays ready and degrades Web Push card to unavailable', async () => {
    const baseFetch = createHappyFetch();
    const fetch501 = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/notifications/endpoints') {
        return new Response(
          JSON.stringify({ title: 'Not Implemented', detail: 'Planned endpoint', status: 501 }),
          { status: 501, headers: { 'Content-Type': 'application/problem+json' } },
        );
      }
      return baseFetch(input);
    });

    renderSettingsShell({ fetchImpl: fetch501 });

    expect(await screen.findByTestId('settings-account-card')).toBeInTheDocument();
    expect(document.querySelector('[data-state="error"]')).not.toBeInTheDocument();
    expect(screen.getByTestId('settings-status-pill')).toHaveTextContent('Ready');
    expect(screen.getByTestId('settings-push-status')).toHaveTextContent('Push unavailable');
    expect(screen.getByTestId('settings-push-unavailable-note')).toBeInTheDocument();
    expect(screen.getByTestId('settings-push-toggle')).toBeDisabled();
  });

  it('AC-R2-MFA-ERR: Disables settings-mfa-policy-save when GET /api/v1/mfa/site-policies errors and enables after retry', async () => {
    const user = userEvent.setup();
    let mfaGetCalls = 0;
    const baseFetch = createHappyFetch();
    const fetchMfaErr = vi.fn(async (input: RequestInfo | URL): Promise<Response> => {
      const req = input instanceof Request ? input : new Request(String(input));
      const url = new URL(req.url, 'http://localhost');
      if (url.pathname === '/api/v1/mfa/site-policies' && req.method === 'GET') {
        mfaGetCalls += 1;
        if (mfaGetCalls === 1) {
          return new Response(
            JSON.stringify({ title: 'Internal Error', detail: 'MFA store down', status: 500 }),
            { status: 500, headers: { 'Content-Type': 'application/problem+json' } },
          );
        }
        return new Response(JSON.stringify({ items: [] }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return baseFetch(input);
    });

    renderSettingsShell({ fetchImpl: fetchMfaErr });

    expect(await screen.findByTestId('settings-mfa-error')).toBeInTheDocument();
    expect(screen.getByTestId('settings-mfa-policy-save')).toBeDisabled();

    await user.click(screen.getByTestId('settings-mfa-retry'));
    await waitFor(() => {
      expect(screen.queryByTestId('settings-mfa-error')).not.toBeInTheDocument();
      expect(screen.getByTestId('settings-mfa-policy-save')).toBeEnabled();
    });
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

  it('CR-051 AC1: Storage & MFA site-policy defaults renders active blue track on enabled toggles and toggles state cleanly', async () => {
    const user = userEvent.setup();
    const fetchImpl = createHappyFetch();
    renderSettingsShell({ fetchImpl });

    expect(await screen.findByTestId('settings-storage-mfa-card')).toBeInTheDocument();

    const preferLocal = screen.getByTestId('settings-mfa-prefer-local');
    const mailOtp = screen.getByTestId('settings-mfa-mail-otp');
    const smsOtp = screen.getByTestId('settings-mfa-sms-otp');

    // On initial load: Prefer local host browser profile is ON (active blue), Mail/SMS OTP are OFF (neutral slate).
    expect(preferLocal).toHaveAttribute('role', 'switch');
    expect(preferLocal).toHaveAttribute('aria-checked', 'true');
    expect(preferLocal).toHaveAttribute('data-state', 'checked');
    expect(preferLocal).toHaveAttribute('data-checked');
    expect(preferLocal).toHaveClass('hugo-switch-track', 'hugo-switch-track--checked', 'bg-[#2563eb]', 'border-[#3b82f6]');
    expect(preferLocal.style.backgroundColor).toBe('var(--hugo-switch-track-on, #2563EB)');
    expect(preferLocal.style.borderColor).toBe('var(--hugo-switch-border-on, #3B82F6)');
    expect(preferLocal.style.boxShadow).toBe('var(--hugo-switch-glow-on)');

    for (const offSwitch of [mailOtp, smsOtp]) {
      expect(offSwitch).toHaveAttribute('role', 'switch');
      expect(offSwitch).toHaveAttribute('aria-checked', 'false');
      expect(offSwitch).toHaveAttribute('data-state', 'unchecked');
      expect(offSwitch).toHaveAttribute('data-unchecked');
      expect(offSwitch).toHaveClass('hugo-switch-track', 'hugo-switch-track--unchecked');
      expect(offSwitch).not.toHaveClass('hugo-switch-track--checked', 'bg-[#2563eb]');
      expect(offSwitch.style.backgroundColor).toBe('var(--hugo-switch-track-off, var(--hugo-fill-control))');
      expect(offSwitch.style.boxShadow).toBe('none');
    }

    // Clicking Allow mail OTP match and Allow SMS OTP match enables active blue styling.
    await user.click(mailOtp);
    expect(mailOtp).toHaveAttribute('aria-checked', 'true');
    expect(mailOtp).toHaveAttribute('data-state', 'checked');
    expect(mailOtp).toHaveClass('hugo-switch-track--checked', 'bg-[#2563eb]');
    expect(mailOtp.style.backgroundColor).toBe('var(--hugo-switch-track-on, #2563EB)');

    await user.click(smsOtp);
    expect(smsOtp).toHaveAttribute('aria-checked', 'true');
    expect(smsOtp).toHaveAttribute('data-state', 'checked');
    expect(smsOtp).toHaveClass('hugo-switch-track--checked', 'bg-[#2563eb]');
    expect(smsOtp.style.backgroundColor).toBe('var(--hugo-switch-track-on, #2563EB)');

    // Clicking Prefer local host browser profile disables it and restores neutral slate track styling.
    await user.click(preferLocal);
    expect(preferLocal).toHaveAttribute('aria-checked', 'false');
    expect(preferLocal).toHaveAttribute('data-state', 'unchecked');
    expect(preferLocal).toHaveClass('hugo-switch-track--unchecked');
    expect(preferLocal).not.toHaveClass('hugo-switch-track--checked', 'bg-[#2563eb]');
    expect(preferLocal.style.backgroundColor).toBe('var(--hugo-switch-track-off, var(--hugo-fill-control))');

    // Primary Save MFA policy submit button uses HuGo primary accent styling while remaining enabled.
    const saveBtn = screen.getByTestId('settings-mfa-policy-save');
    expect(saveBtn).toBeEnabled();
    expect(saveBtn.style.backgroundColor).toBe('var(--hugo-bot-accent, var(--hugo-identity-indigo))');
  });
});
